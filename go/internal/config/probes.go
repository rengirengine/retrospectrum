package config

// This file contains the code that builds the probe instances of
// *** Probes *** and the implicit instances of probe types that targets use
// without a section. Each instance is checked together with its targets
// after the targets are built.

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"retrospectrum/internal/probe"
	"retrospectrum/internal/suggest"
)

// probeSchedulingVariables are the variables of a probe section about when
// and how often the probe measures. All other variables of a probe section
// are probe settings.
var probeSchedulingVariables = []string{"step", "pings", "offset"}

// probeValues are the values of a probe section, split into its probe
// settings and its scheduling variables.
type probeValues struct {
	settings  map[string]ResolvedValue
	variables map[string]ResolvedValue
}

// newProbeValues returns the values of a probe section without variables.
func newProbeValues() probeValues {
	return probeValues{
		settings:  map[string]ResolvedValue{},
		variables: map[string]ResolvedValue{},
	}
}

func (builder *configurationBuilder) buildProbes() {
	section, exists := builder.sections["Probes"]
	if !exists {
		return
	}
	for _, variable := range section.Variables {
		builder.fail(variable.Position, "variable %q is directly under *** Probes *** (write it in a probe section such as + ICMP)",
			variable.Name)
	}
	builder.noRows(section, "Probes")
	for _, probeSection := range section.Children {
		builder.buildProbeSection(probeSection)
	}
}

// buildProbeSection builds the probe instance of a + section, or one
// instance per subprobe when the section has ++ subsections.
func (builder *configurationBuilder) buildProbeSection(section *rawNode) {
	if !probe.IsTypeName(section.Name) {
		builder.fail(section.Position, "unknown probe type %q%s (the known types are %s)",
			section.Name, suggest.DidYouMean(section.Name, probe.TypeNames()), strings.Join(probe.TypeNames(), ", "))
		return
	}
	builder.noRows(section, "Probes."+section.Name)
	values := readProbeValues(section, probeValues{}, "")
	if len(section.Children) == 0 {
		builder.addProbe(builder.newProbeInstance(section.Name, section.Name, section.Position, values))
		return
	}
	for _, subprobeSection := range section.Children {
		builder.noRows(subprobeSection, "Probes."+section.Name+"."+subprobeSection.Name)
		for _, deeperSection := range subprobeSection.Children {
			builder.fail(deeperSection.Position, "subprobes cannot have subprobes (%q)", deeperSection.Name)
		}
		subprobeValues := readProbeValues(subprobeSection, values, section.Name)
		builder.addProbe(builder.newProbeInstance(subprobeSection.Name, section.Name, subprobeSection.Position, subprobeValues))
		builder.probesWithSubprobes[section.Name] = append(builder.probesWithSubprobes[section.Name], subprobeSection.Name)
	}
}

// readProbeValues reads the values written in a probe section. Subprobes
// inherit the values of their parent section.
func readProbeValues(section *rawNode, parentValues probeValues, parentName string) probeValues {
	values := newProbeValues()
	for name, value := range parentValues.settings {
		values.settings[name] = inheritedFromProbeSection(value, parentName)
	}
	for name, value := range parentValues.variables {
		values.variables[name] = inheritedFromProbeSection(value, parentName)
	}
	for _, variable := range section.Variables {
		if slices.Contains(probeSchedulingVariables, variable.Name) {
			values.variables[variable.Name] = setHere(variable)
		} else {
			values.settings[variable.Name] = setHere(variable)
		}
	}
	return values
}

// inheritedFromProbeSection returns a value as a subprobe inherits it. A
// value that is set in the parent section is marked as inherited from that
// section.
func inheritedFromProbeSection(value ResolvedValue, sectionName string) ResolvedValue {
	if value.Origin == OriginSetHere {
		value.Origin = OriginInherited
		value.InheritedFrom = sectionName
	}
	return value
}

// newProbeInstance builds a probe instance from the values of its section.
// Step and pings are taken from *** Database *** if the section does not set
// them. The offset is taken from *** General *** if the section does not set
// it.
func (builder *configurationBuilder) newProbeInstance(name string, typeName string, position Position, values probeValues) *ProbeInstance {
	database := builder.configuration.Database
	instance := &ProbeInstance{
		Name:          name,
		Type:          typeName,
		StepSeconds:   database.StepSeconds,
		PingsPerRound: database.PingsPerRound,
		Offset:        builder.configuration.General.DefaultProbeOffset,
		Settings:      values.settings,
		Variables:     values.variables,
		Position:      position,
	}
	builder.resolveProbeStep(instance)
	builder.resolveProbePings(instance)
	builder.resolveProbeOffset(instance)
	return instance
}

// resolveProbeStep uses the step of the probe section, or else the step of
// *** Database ***, with its origin.
func (builder *configurationBuilder) resolveProbeStep(instance *ProbeInstance) {
	stepValue, isSet := instance.Variables["step"]
	if !isSet {
		instance.Variables["step"] = builder.inheritFromDatabase("step")
		return
	}
	stepSeconds, ok := builder.readStepSeconds(stepValue.Value, stepValue.Position)
	if ok {
		instance.StepSeconds = stepSeconds
	}
}

// resolveProbePings uses the pings of the probe section, or else the pings
// of *** Database ***, with their origin.
func (builder *configurationBuilder) resolveProbePings(instance *ProbeInstance) {
	pingsValue, isSet := instance.Variables["pings"]
	if !isSet {
		instance.Variables["pings"] = builder.inheritFromDatabase("pings")
		return
	}
	pingsPerRound, ok := builder.readPingsPerRound(pingsValue.Value, pingsValue.Position)
	if ok {
		instance.PingsPerRound = pingsPerRound
	}
}

// resolveProbeOffset uses the offset of the probe section, or else the
// offset of *** General *** or the default of 50%, with its origin.
func (builder *configurationBuilder) resolveProbeOffset(instance *ProbeInstance) {
	offsetValue, isSet := instance.Variables["offset"]
	if isSet {
		builder.checkOffset(offsetValue.Value, offsetValue.Position)
		instance.Offset = offsetValue.Value
		return
	}
	generalOffset, isSetInGeneral := builder.configuration.General.Variables["offset"]
	if isSetInGeneral {
		instance.Variables["offset"] = ResolvedValue{
			Value:         generalOffset.Value,
			Origin:        OriginInherited,
			Position:      generalOffset.Position,
			InheritedFrom: "*** General ***",
		}
		return
	}
	instance.Variables["offset"] = ResolvedValue{
		Value:         instance.Offset,
		DefaultReason: "halfway through each step",
	}
}

// inheritFromDatabase returns the step or pings of a probe whose section
// does not set the variable. The value is inherited from *** Database ***
// when it is set there. Otherwise, it is the default of *** Database ***.
func (builder *configurationBuilder) inheritFromDatabase(variableName string) ResolvedValue {
	databaseValue := builder.configuration.Database.Variables[variableName]
	if databaseValue.Origin == OriginSetHere {
		return ResolvedValue{
			Value:         databaseValue.Value,
			Origin:        OriginInherited,
			Position:      databaseValue.Position,
			InheritedFrom: "*** Database ***",
		}
	}
	return ResolvedValue{
		Value:         databaseValue.Value,
		DefaultReason: databaseValue.DefaultReason + " (not set in *** Database *** or in the probe section)",
	}
}

// addProbe adds a probe instance unless an instance with the same name
// exists.
func (builder *configurationBuilder) addProbe(instance *ProbeInstance) {
	existing, exists := builder.configuration.Probes[instance.Name]
	if exists {
		builder.fail(instance.Position, "probe %q is already defined at %v", instance.Name, existing.Position)
		return
	}
	builder.configuration.Probes[instance.Name] = instance
}

// probeForTarget resolves `probe = name`. It creates an implicit instance
// for a probe type that is used without being declared. Names that cannot
// be used are reported once, regardless of how many targets use them as
// their probe.
func (builder *configurationBuilder) probeForTarget(probeName string, position Position) (*ProbeInstance, bool) {
	instance, exists := builder.configuration.Probes[probeName]
	if exists {
		return instance, true
	}
	if builder.reportedProbeNames[probeName] {
		return nil, false
	}
	builder.reportedProbeNames[probeName] = true
	subprobeNames, hasSubprobes := builder.probesWithSubprobes[probeName]
	if hasSubprobes {
		builder.fail(position, "probe %s has subprobes (targets must use one of them: %s)", probeName, strings.Join(subprobeNames, ", "))
		return nil, false
	}
	if probe.IsTypeName(probeName) {
		implicitInstance := builder.newProbeInstance(probeName, probeName, Position{}, newProbeValues())
		implicitInstance.Implicit = true
		builder.configuration.Probes[probeName] = implicitInstance
		return implicitInstance, true
	}
	candidates := slices.Concat(builder.configuration.ProbeNames(), probe.TypeNames())
	builder.fail(position, "unknown probe %q%s", probeName, suggest.DidYouMean(probeName, candidates))
	return nil, false
}

// validateProbes checks the instances together with their targets, in the
// order of the probe names.
func (builder *configurationBuilder) validateProbes() {
	for _, probeName := range builder.configuration.ProbeNames() {
		builder.validateProbe(builder.configuration.Probes[probeName])
	}
}

// validateProbe checks the round request of an instance. It reports a
// problem at the line of the setting that the problem is about.
func (builder *configurationBuilder) validateProbe(instance *ProbeInstance) {
	request := builder.configuration.RoundRequest(instance)
	err := builder.options.ValidateProbe(request.ProbeType, request.ProbeSettings, request.Targets)
	if err == nil {
		return
	}
	position := instance.Position
	message := err.Error()
	var settingError *probe.SettingError
	if errors.As(err, &settingError) {
		position = builder.settingErrorPosition(settingError, instance)
		message = settingError.Problem
	}
	// The name of the probe is added to the message if the problem does not
	// have a position in the file. The problems of an implicit probe do not
	// have a position unless they concern a target.
	if position.File == "" {
		message = fmt.Sprintf("probe %s: %s", instance.Name, message)
	}
	builder.fail(position, "%s", message)
}

// settingErrorPosition returns the position at which the setting of a
// problem is written. This is the position of the target's effective value
// for problems about a target. It is the position of the probe's value for
// other problems. The result is the position of the target's section or of
// the probe's section if the setting is not written in a file.
func (builder *configurationBuilder) settingErrorPosition(settingError *probe.SettingError, instance *ProbeInstance) Position {
	if settingError.TargetIdentifier == "" {
		probeValue, isSet := instance.Settings[settingError.SettingName]
		if isSet {
			return probeValue.Position
		}
		return instance.Position
	}
	for _, target := range builder.configuration.TargetsOfProbe(instance.Name) {
		if target.Identifier != settingError.TargetIdentifier {
			continue
		}
		targetValue, isSet := target.Effective[settingError.SettingName]
		if isSet && targetValue.Position.File != "" {
			return targetValue.Position
		}
		return target.Position
	}
	return instance.Position
}
