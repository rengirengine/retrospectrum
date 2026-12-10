package main

import (
	"fmt"

	"retrospectrum/internal/probe"
	"retrospectrum/internal/suggest"
	"retrospectrum/internal/textfmt"
)

const probesUsage = `usage: retro probes [TYPE]

This command lists the probe types. It lists the settings of TYPE instead
when TYPE is given. The line of each setting contains the place where it
may be set and its default with the unit. The meaning of the setting
follows below that line. TYPE may be written in any letter case, such as
tcpping.

Use a type in the configuration with "probe = TYPE" on a target. You can
also declare a named instance with its own settings in *** Probes ***.`

func runProbes(invocation *invocation, arguments []string) int {
	if len(arguments) > 1 {
		return printUsageProblem(invocation, probesUsage, newUsageProblem("probes takes at most one TYPE"))
	}
	if len(arguments) == 0 {
		printProbeTypes(invocation)
		return exitSuccess
	}
	typeName, problem := parseProbeTypeName(arguments[0])
	if problem != nil {
		return printUsageProblem(invocation, probesUsage, problem)
	}
	printProbeTypeSettings(invocation, describeKnownProbeType(typeName))
	return exitSuccess
}

// parseProbeTypeName reads the name of a probe type from the command line,
// ignoring letter case. It returns the name in the spelling of the type,
// such as "TCPPing" for tcpping.
func parseProbeTypeName(name string) (string, *usageProblem) {
	typeName, known := probe.CanonicalTypeNameIgnoringCase(name)
	if !known {
		suggestion := suggest.DidYouMean(name, probe.TypeNames())
		return "", newUsageProblem("unknown probe type %q%s", name, suggestion)
	}
	return typeName, nil
}

// printProbeTypes prints the probe types, each with a summary of what it
// measures.
func printProbeTypes(invocation *invocation) {
	fmt.Fprintln(invocation.stdout, "Use a probe type with \"probe = TYPE\" on a target, or declare an instance")
	fmt.Fprintln(invocation.stdout, "with its own settings in *** Probes ***.")
	fmt.Fprintln(invocation.stdout)
	for _, typeName := range probe.TypeNames() {
		summaryLines := textfmt.Wrap(describeKnownProbeType(typeName).Summary, 64)
		for lineIndex, summaryLine := range summaryLines {
			label := ""
			if lineIndex == 0 {
				label = typeName
			}
			fmt.Fprintf(invocation.stdout, "  %-10s %s\n", label, summaryLine)
		}
	}
	fmt.Fprintln(invocation.stdout, "\nRun `retro probes TYPE` for a type's settings.")
}

// printProbeTypeSettings prints the settings of a probe type, together with
// their defaults and meanings.
func printProbeTypeSettings(invocation *invocation, description probe.TypeDescription) {
	fmt.Fprintf(invocation.stdout, "%s: %s\n\nSettings:\n", description.Type, description.Summary)
	for _, setting := range description.Settings {
		fmt.Fprintf(invocation.stdout, "  %-16s %s, %s\n", setting.Name, whereSettingIsSet(setting), describeSettingDefault(setting))
		for _, meaningLine := range textfmt.Wrap(setting.Meaning, 58) {
			fmt.Fprintf(invocation.stdout, "  %-16s   %s\n", "", meaningLine)
		}
	}
	fmt.Fprintln(invocation.stdout, "\nProbe sections in *** Probes *** may also set step, pings and offset. Probes")
	fmt.Fprintln(invocation.stdout, "that do not set them use step and pings from *** Database *** and offset from")
	fmt.Fprintln(invocation.stdout, "*** General ***.")
}

// whereSettingIsSet returns where in the configuration a setting may be
// set.
func whereSettingIsSet(setting probe.SettingDescription) string {
	if setting.SettableOnTarget {
		return "set on the probe or on a target"
	}
	return "set on the probe only (in *** Probes ***)"
}

// describeSettingDefault returns the default of a setting with its unit,
// or "without a default" when the setting does not have one.
func describeSettingDefault(setting probe.SettingDescription) string {
	if setting.DefaultValue != "" {
		return "default " + textfmt.ValueWithUnit(setting.DefaultValue, setting.Unit)
	}
	if setting.Unit != "" {
		return "without a default, in " + setting.Unit
	}
	return "without a default"
}

// describeKnownProbeType returns the description of a probe type whose name
// is taken from probe.TypeNames or probe.CanonicalTypeNameIgnoringCase. A
// missing description is a bug in retrospectrum, because all of these types
// are described. In that case, describeKnownProbeType panics.
func describeKnownProbeType(typeName string) probe.TypeDescription {
	description, err := probe.DescribeType(typeName)
	if err != nil {
		panic(fmt.Sprintf("retro: the known probe type %q does not have a description: %v", typeName, err))
	}
	return description
}
