package config

// This file contains the code that writes the text of
// `retro config explain`.

import (
	"fmt"
	"slices"
	"strings"

	"retrospectrum/internal/probe"
	"retrospectrum/internal/textfmt"
)

// Rows of an explanation are indented by two spaces. Each row contains a
// key and its value, followed by the origin of the value. The key and the
// value are padded to explanationKeyColumns and explanationValueColumns,
// respectively. The explanations of alerts are wrapped at
// explanationLineColumns.
const (
	explanationKeyColumns   = 16 // wide enough for the longest setting name, follow_redirects
	explanationValueColumns = 28
	explanationLineColumns  = 78
)

// explanationLeadingKeys are the keys that appear first in an explanation,
// in this order. The other keys follow, sorted by name.
var explanationLeadingKeys = []string{"host", "probe", "title", "alerts"}

// explanationWriter writes the headings and rows of an explanation.
type explanationWriter struct {
	text strings.Builder
}

// Explain returns a description of how a target is measured and stored,
// including the origin of each value.
func (configuration *Configuration) Explain(target *TargetSection) string {
	writer := &explanationWriter{}
	writer.writeTargetValues(target)
	if !target.IsMeasured() {
		writer.writeGroup(target)
		return writer.text.String()
	}
	// Parse returns an error when the probe of a measured target does not
	// exist.
	instance := configuration.Probes[target.ProbeName]
	writer.writeProbe(target, instance)
	writer.writeStorage(configuration.DataFilePath(target), configuration.Database.Archives, instance.StepSeconds)
	writer.writeAlerts(target, configuration.Alerts.Definitions)
	return writer.text.String()
}

// writef writes formatted text, such as a heading.
func (writer *explanationWriter) writef(format string, arguments ...any) {
	fmt.Fprintf(&writer.text, format, arguments...)
}

// writeRow writes a key and its value, followed by the origin of the
// value. Empty values are written as "(none)".
func (writer *explanationWriter) writeRow(key string, value string, origin string) {
	if value == "" {
		value = "(none)"
	}
	row := fmt.Sprintf("  %-*s %-*s %s", explanationKeyColumns, key, explanationValueColumns, value, origin)
	writer.text.WriteString(strings.TrimRight(row, " ") + "\n")
}

// writeTargetValues writes the target's heading, followed by the effective
// values of the target.
func (writer *explanationWriter) writeTargetValues(target *TargetSection) {
	writer.writef("Target %s  (%v)\n", target.Identifier, target.Position)
	var keys []string
	for key := range target.Effective {
		keys = append(keys, key)
	}
	slices.SortFunc(keys, compareExplanationKeys)
	for _, key := range keys {
		value := target.Effective[key]
		shownValue := value.Value
		// Only the names of existing alerts are shown.
		if key == "alerts" {
			shownValue = strings.Join(target.AlertNames, ", ")
		}
		writer.writeRow(key, shownValue, value.describeOrigin())
	}
}

// compareExplanationKeys orders the keys of an explanation. The leading
// keys come first, in their order, followed by the other keys in
// alphabetical order.
func compareExplanationKeys(key string, otherKey string) int {
	rank := slices.Index(explanationLeadingKeys, key)
	otherRank := slices.Index(explanationLeadingKeys, otherKey)
	isLeading := rank >= 0
	otherIsLeading := otherRank >= 0
	switch {
	case isLeading && otherIsLeading:
		return rank - otherRank
	case isLeading:
		return -1
	case otherIsLeading:
		return 1
	}
	return strings.Compare(key, otherKey)
}

// writeGroup writes the reason why a target is not measured.
func (writer *explanationWriter) writeGroup(target *TargetSection) {
	if len(target.MultihostMembers) > 0 {
		writer.writef("\nThis multihost group has no measurements of its own. Its member targets are %s.\n",
			strings.Join(target.MultihostMembers, ", "))
		return
	}
	writer.writef("\nThis section groups targets. Only targets with a host are measured.\n")
}

// writeProbe writes the target's probe, with its step, pings and offset,
// followed by all settings of its type.
func (writer *explanationWriter) writeProbe(target *TargetSection, instance *ProbeInstance) {
	declaration := "declared at " + instance.Position.String()
	if instance.Implicit {
		declaration = "using type defaults because it has no entry in *** Probes ***"
	}
	writer.writef("\nProbe %s (type %s, %s)\n", instance.Name, instance.Type, declaration)
	stepValue := instance.Variables["step"]
	pingsValue := instance.Variables["pings"]
	offsetValue := instance.Variables["offset"]
	writer.writeRow("step", stepValue.Value+" seconds", stepValue.describeOrigin())
	writer.writeRow("pings", pingsValue.Value+" per round", pingsValue.describeOrigin())
	writer.writeRow("offset", instance.Offset, offsetValue.describeOrigin())
	for _, setting := range describeKnownProbeType(instance.Type).Settings {
		writer.writeProbeSetting(target, instance, setting)
	}
}

// writeProbeSetting writes the value of one setting of the target's probe.
// The value is the target's effective value if the setting may be set in a
// target and the target has such a value. Otherwise, it is the value in the
// probe section. The default of the probe type applies if the probe section
// does not set the setting either.
func (writer *explanationWriter) writeProbeSetting(target *TargetSection, instance *ProbeInstance, setting probe.SettingDescription) {
	targetValue, isSetForTarget := target.Effective[setting.Name]
	if isSetForTarget && setting.SettableOnTarget {
		shownValue := textfmt.ValueWithUnit(targetValue.Value, setting.Unit)
		writer.writeRow(setting.Name, shownValue, "target setting (see above)")
		return
	}
	probeValue, isSetForProbe := instance.Settings[setting.Name]
	if isSetForProbe {
		shownValue := textfmt.ValueWithUnit(probeValue.Value, setting.Unit)
		writer.writeRow(setting.Name, shownValue, probeValue.describeOrigin()+" in the probe section")
		return
	}
	shownValue := textfmt.ValueWithUnit(setting.DefaultValue, setting.Unit)
	writer.writeRow(setting.Name, shownValue, "default of probe type "+instance.Type)
}

// writeStorage writes the path of the file in which the target's
// measurements are stored, followed by descriptions of the archives.
func (writer *explanationWriter) writeStorage(dataFilePath string, archives []Archive, stepSeconds int) {
	writer.writef("\nStorage\n")
	writer.writeRow("data file", dataFilePath, "")
	for _, archive := range archives {
		origin := "SmokePing's default"
		if archive.Position.File != "" {
			origin = archive.Position.String()
		}
		archiveLine := fmt.Sprintf("%s %g %d %d",
			archive.ConsolidationFunction, archive.XFilesFactor, archive.StepsPerRow, archive.Rows)
		writer.writeRow("archive", archiveLine, describeArchive(archive, int64(stepSeconds))+" ("+origin+")")
	}
}

// writeAlerts writes the pattern of each alert of the target, followed by
// an explanation of what the pattern matches.
func (writer *explanationWriter) writeAlerts(target *TargetSection, definitions map[string]*AlertDefinition) {
	if len(target.AlertNames) == 0 {
		return
	}
	writer.writef("\nAlerts\n")
	indent := strings.Repeat(" ", 2+explanationKeyColumns+1)
	for _, alertName := range target.AlertNames {
		definition := definitions[alertName]
		writer.writef("  %-*s %s\n", explanationKeyColumns, alertName, definition.Pattern.Source)
		for _, line := range textfmt.Wrap(definition.Pattern.Explain(), explanationLineColumns-len(indent)) {
			writer.writef("%s%s\n", indent, line)
		}
	}
}

// describeArchive returns a description of the values stored in an
// archive, such as "every round, kept 3.5 days" or "1-hour averages, kept
// 180 days".
func describeArchive(archive Archive, stepSeconds int64) string {
	rowSeconds := stepSeconds * int64(archive.StepsPerRow)
	kept := "kept " + textfmt.Duration(rowSeconds*int64(archive.Rows))
	if archive.StepsPerRow == 1 {
		return "every round, " + kept
	}
	noun := consolidatedValuesNoun(archive.ConsolidationFunction)
	return fmt.Sprintf("%s %s, %s", textfmt.DurationAdjective(rowSeconds), noun, kept)
}

// consolidatedValuesNoun returns the noun for the values stored in an
// archive with the given consolidation function.
func consolidatedValuesNoun(consolidationFunction string) string {
	switch consolidationFunction {
	case "AVERAGE":
		return "averages"
	case "MIN":
		return "minimums"
	case "MAX":
		return "maximums"
	case "LAST":
		return "last values"
	}
	panic("invariant: parseArchive accepts only AVERAGE, MIN, MAX and LAST, but the consolidation function is " + consolidationFunction)
}
