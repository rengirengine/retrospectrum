package config

// This file contains the code that builds the tree of *** Targets ***, with
// the values that sections inherit from their parent. Multihost targets are
// checked after the whole tree is built.

import (
	"fmt"
	"slices"
	"strings"

	"retrospectrum/internal/probe"
	"retrospectrum/internal/suggest"
)

// targetVariables are the variables of a target section that retrospectrum
// uses. targetIgnoredVariables are those that it accepts for compatibility
// but ignores. Target sections inherit targetInheritedVariables from their
// parent, together with the probe settings that may be set in a target.
var (
	targetVariables        = []string{"probe", "title", "host", "alerts", "alertee"}
	targetIgnoredVariables = []string{
		"menu", "remark", "hide", "note", "email", "slaves", "menuextra", "parents", "nomasterpoll", "rrdtool_host",
	}
	targetInheritedVariables = []string{"probe", "alerts", "alertee"}
)

func (builder *configurationBuilder) buildTargets() {
	section, exists := builder.sections["Targets"]
	if !exists {
		startOfFirstFile := Position{File: builder.raw.Files[0], Line: 1}
		builder.fail(startOfFirstFile, "the configuration does not contain the required *** Targets *** section")
		section = &rawNode{Name: "Targets"}
	}
	root := &TargetSection{Position: section.Position}
	builder.buildTarget(root, section, nil)
	// Any measured target in the tree can be a member of a multihost
	// target. Therefore, members are resolved after the whole tree is
	// built, in configuration order. The root is never measured and never
	// has members (see ignoreRootHost).
	for _, target := range builder.configuration.allTargets {
		builder.resolveMultihostMembers(target)
	}
}

// buildTarget completes a target section with the values of its raw
// section and the values it inherits from its parent. Then it checks the
// section and builds its subsections. parent is nil for the root.
func (builder *configurationBuilder) buildTarget(target *TargetSection, section *rawNode, parent *TargetSection) {
	target.Own = map[string]ResolvedValue{}
	target.Effective = map[string]ResolvedValue{}
	target.Parent = parent
	if parent != nil {
		target.Name = section.Name
		target.Position = section.Position
		target.Path = append(slices.Clone(parent.Path), section.Name)
		target.Identifier = strings.Join(target.Path, ".")
		builder.configuration.allTargets = append(builder.configuration.allTargets, target)
	}
	builder.noRows(section, target.sectionName())
	builder.readTargetVariables(target, section)
	if parent == nil {
		builder.ignoreRootHost(target)
	}
	builder.resolveTargetValues(target)
	copyTargetFields(target)
	builder.resolveTargetAlerts(target)
	builder.resolveTargetAlertee(target)
	builder.checkTargetProbe(target, section)
	for _, subsection := range section.Children {
		builder.buildTarget(&TargetSection{}, subsection, target)
	}
}

// readTargetVariables stores the variables written in a target section. It
// reports the variables that are ignored or unknown.
func (builder *configurationBuilder) readTargetVariables(target *TargetSection, section *rawNode) {
	for _, variable := range section.Variables {
		isKnown := slices.Contains(targetVariables, variable.Name) ||
			slices.Contains(builder.targetSettableSettings, variable.Name)
		if !isKnown {
			builder.reportUnusedTargetVariable(target, variable)
			continue
		}
		previous, isSetTwice := target.Own[variable.Name]
		if isSetTwice {
			builder.warn(variable.Position, "%s is set twice in this section (first at %v). The later value takes effect",
				variable.Name, previous.Position)
		}
		target.Own[variable.Name] = setHere(variable)
	}
}

// reportUnusedTargetVariable warns about the variable when SmokePing
// supports it but retrospectrum ignores it. Otherwise, it reports the
// variable as unknown.
func (builder *configurationBuilder) reportUnusedTargetVariable(target *TargetSection, variable rawVariable) {
	if slices.Contains(targetIgnoredVariables, variable.Name) {
		// SmokePing configurations can contain menu or remark in every
		// section. Therefore, only the first use of each name is reported.
		if !builder.reportedIgnoredTargetVariables[variable.Name] {
			builder.reportedIgnoredTargetVariables[variable.Name] = true
			builder.warn(variable.Position, "%q is accepted for compatibility but ignored (only its first use is reported)", variable.Name)
		}
		return
	}
	knownNames := slices.Concat(targetVariables, builder.targetSettableSettings)
	builder.unknownVariable(variable, target.sectionName(), knownNames)
}

// ignoreRootHost warns about a host in the root of *** Targets *** and
// removes it. retrospectrum measures only the targets in subsections,
// because the files and the alerts of a target are named after its
// identifier, which is empty for the root. Subsections do not inherit
// the host.
func (builder *configurationBuilder) ignoreRootHost(root *TargetSection) {
	host, hasHost := root.Own["host"]
	if !hasHost {
		return
	}
	builder.warn(host.Position, "host is ignored in the root of *** Targets ***, because retrospectrum measures only "+
		"the targets in subsections. Move the host into a subsection, such as `+ Home`")
	delete(root.Own, "host")
}

// resolveTargetValues computes the effective values of a target. The values
// inherited from its parent are overridden by the values written in its own
// section. Then a default is added for a missing probe. Targets below the
// root also receive a default for a missing title.
func (builder *configurationBuilder) resolveTargetValues(target *TargetSection) {
	if target.Parent != nil {
		for name, value := range target.Parent.Effective {
			isInherited := slices.Contains(targetInheritedVariables, name) ||
				slices.Contains(builder.targetSettableSettings, name)
			if isInherited {
				target.Effective[name] = inheritedFromTarget(value, target.Parent)
			}
		}
	}
	for name, value := range target.Own {
		target.Effective[name] = value
	}
	_, hasProbe := target.Effective["probe"]
	if !hasProbe {
		target.Effective["probe"] = ResolvedValue{
			Value:         "ICMP",
			DefaultReason: "the native ICMP probe, because a probe is not set in this section or its parents",
		}
	}
	if target.Parent == nil {
		return
	}
	_, hasTitle := target.Effective["title"]
	if !hasTitle {
		target.Effective["title"] = ResolvedValue{
			Value:         target.Name,
			DefaultReason: "the section name",
		}
	}
}

// inheritedFromTarget returns a value as a target inherits it. A value that
// is set in the parent's section is marked as inherited from the parent.
func inheritedFromTarget(value ResolvedValue, parent *TargetSection) ResolvedValue {
	if value.Origin == OriginSetHere {
		value.Origin = OriginInherited
		value.InheritedFrom = parent.displayName()
	}
	return value
}

// copyTargetFields copies the most frequently used values into fields of
// the target.
func copyTargetFields(target *TargetSection) {
	target.Host = target.Effective["host"].Value
	target.ProbeName = target.Effective["probe"].Value
	target.Title = target.Effective["title"].Value
}

// resolveTargetAlerts reads the target's alerts into AlertNames. It skips
// names that are not alerts and reports them in the section where they are
// written.
func (builder *configurationBuilder) resolveTargetAlerts(target *TargetSection) {
	alertsValue, hasAlerts := target.Effective["alerts"]
	if !hasAlerts {
		return
	}
	alerts := builder.configuration.Alerts
	for _, alertName := range strings.FieldsFunc(alertsValue.Value, isAlertNameSeparator) {
		_, isDefined := alerts.Definitions[alertName]
		if isDefined {
			target.AlertNames = append(target.AlertNames, alertName)
			continue
		}
		if alertsValue.Origin == OriginSetHere {
			builder.fail(alertsValue.Position, "unknown alert %q%s", alertName, suggest.DidYouMean(alertName, alerts.Order))
		}
	}
}

// isAlertNameSeparator returns true if character is a comma, a space or a
// tab, the characters that separate the names in a target's alerts.
func isAlertNameSeparator(character rune) bool {
	return character == ',' || character == ' ' || character == '\t'
}

// resolveTargetAlertee checks the alertee written in a target's section. It
// reads the target's effective alertee, written or inherited, into
// AdditionalRecipients.
func (builder *configurationBuilder) resolveTargetAlertee(target *TargetSection) {
	ownAlertee, writesAlertee := target.Own["alertee"]
	if writesAlertee {
		// The alertee is checked only in the section where it is written,
		// not in the targets that inherit it.
		recipients, err := ParseRecipients(ownAlertee.Value)
		if err != nil {
			builder.fail(ownAlertee.Position, "alertee = %q: %v", ownAlertee.Value, err)
		}
		builder.checkRecipientPrograms(recipients, ownAlertee.Position)
	}
	alertee, hasAlertee := target.Effective["alertee"]
	if hasAlertee {
		// The error is ignored. Invalid alertee values have already been
		// reported where they are written, either above or in the section of
		// an ancestor.
		target.AdditionalRecipients, _ = ParseRecipients(alertee.Value)
	}
}

// checkTargetProbe checks the probe written in a target's section. It also
// checks the effective probe of a measured target, written or inherited.
// Then it checks the probe settings written in the section of that target.
func (builder *configurationBuilder) checkTargetProbe(target *TargetSection, section *rawNode) {
	ownProbe, writesProbe := target.Own["probe"]
	if writesProbe {
		// The probe is checked even in sections where nothing is measured.
		// This check finds typos.
		builder.probeForTarget(ownProbe.Value, ownProbe.Position)
	}
	isMeasuredHost := target.Host != "" && !strings.HasPrefix(target.Host, "/")
	if !isMeasuredHost {
		return
	}
	// The default probe does not have a position. Problems with it are
	// reported at the target's section.
	probePosition := target.Effective["probe"].Position
	if probePosition.File == "" {
		probePosition = target.Position
	}
	instance, found := builder.probeForTarget(target.ProbeName, probePosition)
	if !found {
		return
	}
	builder.warnAboutSettingsWithoutEffect(target, section, instance)
}

// warnAboutSettingsWithoutEffect warns about the probe settings written in
// a target's section that the target's probe does not allow in a target
// section, in the order in which they are written. It warns once about a
// setting that is written twice, at the position of the value that is used.
func (builder *configurationBuilder) warnAboutSettingsWithoutEffect(target *TargetSection, section *rawNode, instance *ProbeInstance) {
	acceptedSettings := targetSettableProbeSettings(instance.Type)
	for _, variable := range section.Variables {
		isProbeSetting := slices.Contains(builder.targetSettableSettings, variable.Name) &&
			!slices.Contains(targetVariables, variable.Name)
		if !isProbeSetting || slices.Contains(acceptedSettings, variable.Name) {
			continue
		}
		isWinningValue := target.Own[variable.Name].Position == variable.Position
		if !isWinningValue {
			continue
		}
		if probeTypeHasSetting(instance.Type, variable.Name) {
			builder.warn(variable.Position, "%s is ignored here, because probe %s (%s) of target %s allows %s only in its probe section",
				variable.Name, instance.Name, instance.Type, target.Identifier, variable.Name)
			continue
		}
		builder.warn(variable.Position, "%s is ignored here, because probe %s (%s) of target %s does not have a %s setting",
			variable.Name, instance.Name, instance.Type, target.Identifier, variable.Name)
	}
}

// probeTypeHasSetting reports whether a probe type has a setting, either in
// its probe section or in target sections.
func probeTypeHasSetting(typeName string, settingName string) bool {
	for _, setting := range describeKnownProbeType(typeName).Settings {
		if setting.Name == settingName {
			return true
		}
	}
	return false
}

// resolveMultihostMembers reads a host that is a list of other targets
// ("/Internet/Google /Internet/Cloudflare") into their identifiers.
func (builder *configurationBuilder) resolveMultihostMembers(target *TargetSection) {
	if !strings.HasPrefix(target.Host, "/") {
		return
	}
	hostValue := target.Effective["host"]
	for _, member := range strings.Fields(target.Host) {
		identifier := strings.ReplaceAll(strings.Trim(member, "/"), "/", ".")
		if !builder.isMeasuredTarget(identifier) {
			builder.fail(hostValue.Position, "multihost member %q is not a measured target", member)
			continue
		}
		target.MultihostMembers = append(target.MultihostMembers, identifier)
	}
}

// isMeasuredTarget returns true if identifier belongs to a target that is
// measured itself. Multihost targets whose members are not resolved yet
// count as measured.
func (builder *configurationBuilder) isMeasuredTarget(identifier string) bool {
	for _, candidate := range builder.configuration.allTargets {
		if candidate.Identifier == identifier && candidate.IsMeasured() {
			return true
		}
	}
	return false
}

// sectionName returns the name of a target section in messages about its
// lines, such as "Targets" for the root or "Targets Internet.Quad9".
func (target *TargetSection) sectionName() string {
	if target.Identifier == "" {
		return "Targets"
	}
	return "Targets " + target.Identifier
}

// displayName returns the name of a target section in messages. The name is
// the identifier, or *** Targets *** for the root.
func (target *TargetSection) displayName() string {
	if target.Identifier == "" {
		return "*** Targets ***"
	}
	return target.Identifier
}

// targetSettableProbeSettings returns the settings of a probe type that may
// be set in a target section. Targets inherit these settings from their
// parent.
func targetSettableProbeSettings(typeName string) []string {
	return describeKnownProbeType(typeName).TargetSettingNames()
}

// describeKnownProbeType returns the description of a probe type. Callers
// pass the type of a probe instance or a name from probe.TypeNames. Both are
// known probe types, because Parse creates probe instances only for known
// types.
func describeKnownProbeType(typeName string) probe.TypeDescription {
	description, err := probe.DescribeType(typeName)
	if err != nil {
		panic(fmt.Sprintf("invariant: Parse creates probe instances only for known probe types, but the probe type is %q", typeName))
	}
	return description
}

// allTargetSettableProbeSettings returns the sorted names of the probe
// settings that may be set in a target for any probe type.
func allTargetSettableProbeSettings() []string {
	var names []string
	for _, typeName := range probe.TypeNames() {
		for _, settingName := range targetSettableProbeSettings(typeName) {
			if !slices.Contains(names, settingName) {
				names = append(names, settingName)
			}
		}
	}
	slices.Sort(names)
	return names
}
