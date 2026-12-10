package config

// This file contains the queries on a loaded configuration, such as the
// targets of a probe or the target with a given name.

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"retrospectrum/internal/probe"
	"retrospectrum/internal/suggest"
)

// MeasuredTargets returns the measured targets in configuration order.
func (configuration *Configuration) MeasuredTargets() []*TargetSection {
	var measuredTargets []*TargetSection
	for _, target := range configuration.allTargets {
		if target.IsMeasured() {
			measuredTargets = append(measuredTargets, target)
		}
	}
	return measuredTargets
}

// TargetsOfProbe returns the measured targets whose probe is probeName.
func (configuration *Configuration) TargetsOfProbe(probeName string) []*TargetSection {
	var targets []*TargetSection
	for _, target := range configuration.MeasuredTargets() {
		if target.ProbeName == probeName {
			targets = append(targets, target)
		}
	}
	return targets
}

// RoundRequest returns the request for a round of a probe instance. The
// request contains the settings of the probe and all targets of the probe,
// each with the settings that may be set in a target of the probe's type.
// Parse checks the instances with this request. The worker measures rounds
// with the same request. Therefore, rounds are always measured with checked
// settings.
func (configuration *Configuration) RoundRequest(instance *ProbeInstance) probe.RoundRequest {
	request := probe.RoundRequest{
		ProbeType:      instance.Type,
		PingsPerTarget: instance.PingsPerRound,
		ProbeSettings:  probe.Settings{},
	}
	for name, value := range instance.Settings {
		request.ProbeSettings[name] = value.Value
	}
	targetSettingNames := targetSettableProbeSettings(instance.Type)
	for _, target := range configuration.TargetsOfProbe(instance.Name) {
		targetSettings := probe.Settings{}
		for _, name := range targetSettingNames {
			value, isSet := target.Effective[name]
			if isSet {
				targetSettings[name] = value.Value
			}
		}
		requestTarget := probe.Target{
			Identifier: target.Identifier,
			Host:       target.Host,
			Settings:   targetSettings,
		}
		request.Targets = append(request.Targets, requestTarget)
	}
	return request
}

// ProbeNames returns the sorted names of the probe instances that are
// declared or in use.
func (configuration *Configuration) ProbeNames() []string {
	var names []string
	for name := range configuration.Probes {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

// DataFilePath returns the path of the file in which a target's
// measurements are stored.
func (configuration *Configuration) DataFilePath(target *TargetSection) string {
	pathElements := []string{configuration.General.DataDirectory}
	pathElements = append(pathElements, target.Path...)
	return filepath.Join(pathElements...) + ".sprrd"
}

// FindTarget finds a target by its identifier ("Internet.Cloudflare"), its
// path ("/Internet/Cloudflare" or "Internet/Cloudflare") or its own name
// ("Cloudflare"). The own name must be unambiguous. FindTarget ignores case
// if an exact match does not exist.
func (configuration *Configuration) FindTarget(query string) (*TargetSection, error) {
	identifier := strings.Trim(strings.ReplaceAll(strings.TrimSpace(query), "/", "."), ".")
	// Only the first matcher that matches any target is used. Therefore, the
	// matchers are in order from the most exact to the least exact.
	matchers := []targetMatcher{
		identifierMatchesExactly,
		identifierMatchesIgnoringCase,
		nameMatchesExactly,
		nameMatchesIgnoringCase,
	}
	for _, matches := range matchers {
		found := configuration.targetsMatching(matches, identifier)
		if len(found) == 1 {
			return found[0], nil
		}
		if len(found) > 1 {
			return nil, fmt.Errorf("%q matches several targets (%s)", query, strings.Join(targetIdentifiers(found), ", "))
		}
	}
	suggestion := suggest.DidYouMean(identifier, configuration.targetSpellings())
	if suggestion != "" {
		return nil, fmt.Errorf("unknown target %q%s", query, suggestion)
	}
	return nil, fmt.Errorf("unknown target %q (%s)", query, configuration.DescribeMeasuredTargets())
}

// targetSpellings returns the identifiers of all targets, together with
// the names that identify a single target. FindTarget suggests one of them
// after a typo.
func (configuration *Configuration) targetSpellings() []string {
	targetsByName := map[string]int{}
	for _, target := range configuration.allTargets {
		targetsByName[target.Name]++
	}
	spellings := targetIdentifiers(configuration.allTargets)
	for _, target := range configuration.allTargets {
		if targetsByName[target.Name] == 1 {
			spellings = append(spellings, target.Name)
		}
	}
	return spellings
}

// DescribeMeasuredTargets returns a phrase that names the measured targets,
// such as "the measured targets are Internet.Cloudflare and Internet.Google".
// It returns a hint to run the command that lists the targets instead if
// the configuration contains more than 12 measured targets.
func (configuration *Configuration) DescribeMeasuredTargets() string {
	identifiers := targetIdentifiers(configuration.MeasuredTargets())
	switch {
	case len(identifiers) == 0:
		return "the configuration does not contain measured targets"
	case len(identifiers) == 1:
		return "the measured target is " + identifiers[0]
	case len(identifiers) > 12:
		return "run `retro config explain` to see all targets"
	}
	return "the measured targets are " + strings.Join(identifiers[:len(identifiers)-1], ", ") + " and " + identifiers[len(identifiers)-1]
}

// targetMatcher is a function that returns true if a target matches the
// identifier in a query of FindTarget.
type targetMatcher func(target *TargetSection, identifier string) bool

func identifierMatchesExactly(target *TargetSection, identifier string) bool {
	return target.Identifier == identifier
}

func identifierMatchesIgnoringCase(target *TargetSection, identifier string) bool {
	return strings.EqualFold(target.Identifier, identifier)
}

func nameMatchesExactly(target *TargetSection, identifier string) bool {
	return target.Name == identifier
}

func nameMatchesIgnoringCase(target *TargetSection, identifier string) bool {
	return strings.EqualFold(target.Name, identifier)
}

// targetsMatching returns the targets for which matches returns true, in
// configuration order.
func (configuration *Configuration) targetsMatching(matches targetMatcher, identifier string) []*TargetSection {
	var found []*TargetSection
	for _, target := range configuration.allTargets {
		if matches(target, identifier) {
			found = append(found, target)
		}
	}
	return found
}

func targetIdentifiers(targets []*TargetSection) []string {
	var identifiers []string
	for _, target := range targets {
		identifiers = append(identifiers, target.Identifier)
	}
	return identifiers
}

// AlertRecipients returns the distinct recipients of the alerts of the
// measured targets, including the recipients in alertee, in the order of
// their first use.
func (configuration *Configuration) AlertRecipients() []Recipient {
	var recipients []Recipient
	for _, target := range configuration.MeasuredTargets() {
		for _, alertName := range target.AlertNames {
			if definition, found := configuration.Alerts.Definitions[alertName]; found {
				recipients = appendNewRecipients(recipients, definition.RecipientList)
			}
		}
		if len(target.AlertNames) > 0 {
			recipients = appendNewRecipients(recipients, target.AdditionalRecipients)
		}
	}
	return recipients
}

// appendNewRecipients appends the candidates that recipients does not
// contain yet.
func appendNewRecipients(recipients []Recipient, candidates []Recipient) []Recipient {
	for _, candidate := range candidates {
		if !slices.Contains(recipients, candidate) {
			recipients = append(recipients, candidate)
		}
	}
	return recipients
}
