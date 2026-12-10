// Package config loads SmokePing configuration files. The language and the
// meaning of the sections are the same as in SmokePing. Therefore, users can
// load existing files without changes.
//
// # Differences from SmokePing
//
//   - All sections except *** Targets *** are optional. Values that are not
//     written have defaults, such as the ICMP probe, a step of 300 seconds,
//     20 pings per round and SmokePing's default archives.
//   - Syntax errors and errors in @include lines are reported together.
//     All other errors are reported together once these are fixed. Each
//     error has its file:line. The errors of an undeclared probe contain
//     the name of the probe instead, unless they concern a target. Errors
//     about misspelled names contain a "did you mean" suggestion.
//   - Each effective value of a target is stored with its origin.
//     `retro config explain` prints where the value is set or that it is a
//     default.
package config

// Loading has two stages. parseRaw first reads the text into a tree of
// sections. Then configurationBuilder converts the tree to a Configuration.

import (
	"fmt"
	"strings"

	"retrospectrum/internal/suggest"
)

// Load reads and validates the configuration file at path.
func Load(path string, options LoadOptions) (*Configuration, error) {
	options = options.withDefaults()
	content, err := options.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("reading configuration: %w", err)
	}
	return Parse(path, content, options)
}

// Parse reads and validates configuration text. The name is the file name
// in positions. Relative @include paths are resolved from its directory.
func Parse(name string, content []byte, options LoadOptions) (*Configuration, error) {
	options = options.withDefaults()
	raw, err := parseRaw(name, content, options.ReadFile)
	if err != nil {
		return nil, err
	}
	// Each section is built after the sections it depends on. For example,
	// probes inherit their step and pings from *** Database ***. Targets
	// refer to probes and alerts by name.
	builder := newConfigurationBuilder(options, raw)
	builder.buildGeneral()
	builder.buildDatabase()
	builder.noteIgnoredSection("Presentation", "section Presentation is ignored, because retrospectrum does not have a web interface")
	builder.buildProbes()
	builder.buildAlerts()
	builder.noteIgnoredSection("Slaves", "section Slaves is ignored, because retrospectrum does not implement the master-slave mode")
	builder.buildTargets()
	builder.checkSendmailProgram()
	builder.validateProbes()
	if len(builder.errors) > 0 {
		return nil, builder.errorWithWarnings()
	}
	builder.configuration.Warnings = builder.warnings
	return builder.configuration, nil
}

// configurationBuilder converts the raw tree to a Configuration one section
// at a time. It collects all errors and warnings instead of stopping at the
// first one.
type configurationBuilder struct {
	options LoadOptions
	raw     *rawConfiguration
	// sections are the raw tree's top-level sections, by name.
	sections      map[string]*rawNode
	configuration *Configuration
	errors        []Diagnostic
	warnings      []Diagnostic
	// targetSettableSettings are the probe settings, of all probe types,
	// that may be set in a target. They are accepted in all target sections
	// and inherited down the target tree.
	targetSettableSettings []string
	// probesWithSubprobes contains the subprobe names of the
	// *** Probes *** sections that have subprobes, by section name. Targets
	// cannot use these sections directly.
	probesWithSubprobes map[string][]string
	// reportedProbeNames contains the probe names that were already
	// reported as errors. Each name is reported once instead of once per
	// target that inherits it.
	reportedProbeNames map[string]bool
	// reportedIgnoredTargetVariables contains the ignored target variables,
	// such as menu, that were already reported.
	reportedIgnoredTargetVariables map[string]bool
	// firstEmailRecipientPosition is the position of the first recipient
	// list with an email address, or nil when alerts are not sent by mail.
	firstEmailRecipientPosition *Position
}

// newConfigurationBuilder creates a builder for the configuration of the
// raw tree.
func newConfigurationBuilder(options LoadOptions, raw *rawConfiguration) *configurationBuilder {
	sections := map[string]*rawNode{}
	for _, section := range raw.Sections {
		sections[section.Name] = section
	}
	configuration := &Configuration{Probes: map[string]*ProbeInstance{}}
	return &configurationBuilder{
		options:                        options,
		raw:                            raw,
		sections:                       sections,
		configuration:                  configuration,
		targetSettableSettings:         allTargetSettableProbeSettings(),
		probesWithSubprobes:            map[string][]string{},
		reportedProbeNames:             map[string]bool{},
		reportedIgnoredTargetVariables: map[string]bool{},
	}
}

// errorWithWarnings returns all errors followed by all warnings, because
// errors are often caused by typos that are reported only as warnings.
// The warnings have the form of Diagnostic.WarningString.
func (builder *configurationBuilder) errorWithWarnings() *Error {
	var diagnostics []Diagnostic
	diagnostics = append(diagnostics, builder.errors...)
	for _, warning := range builder.warnings {
		diagnostics = append(diagnostics, Diagnostic{Message: warning.WarningString()})
	}
	return &Error{Diagnostics: diagnostics}
}

// fail records an error at position.
func (builder *configurationBuilder) fail(position Position, format string, arguments ...any) {
	builder.errors = append(builder.errors, newDiagnostic(position, format, arguments...))
}

// warn records a warning at position.
func (builder *configurationBuilder) warn(position Position, format string, arguments ...any) {
	builder.warnings = append(builder.warnings, newDiagnostic(position, format, arguments...))
}

// unknownVariable reports a variable that is not defined for its section
// as a warning, or as an error when LoadOptions.Strict is set.
func (builder *configurationBuilder) unknownVariable(variable rawVariable, sectionName string, knownNames []string) {
	suggestion := suggest.DidYouMean(variable.Name, knownNames)
	message := fmt.Sprintf("unknown variable %q in section %s%s", variable.Name, sectionName, suggestion)
	if builder.options.Strict {
		builder.fail(variable.Position, "%s", message)
		return
	}
	builder.warn(variable.Position, "%s (ignored)", message)
}

// noRows reports the table lines in a section that does not allow tables.
func (builder *configurationBuilder) noRows(node *rawNode, sectionName string) {
	for _, row := range node.Rows {
		builder.fail(row.Position, "unexpected line in section %s: %q is neither `name = value` nor a subsection",
			sectionName, strings.Join(row.Cells, " "))
	}
}

// noSubsections reports the subsections in a section that does not allow
// subsections.
func (builder *configurationBuilder) noSubsections(node *rawNode, sectionName string) {
	for _, child := range node.Children {
		builder.fail(child.Position, "section %s cannot have subsections (found %q)", sectionName, child.Name)
	}
}

// noteIgnoredSection records a warning with the reason why the named
// section is ignored, provided that the configuration contains it.
func (builder *configurationBuilder) noteIgnoredSection(sectionName string, why string) {
	section, exists := builder.sections[sectionName]
	if !exists {
		return
	}
	builder.warn(section.Position, "%s", why)
}

// setHere returns the value of a variable as set in its own section.
func setHere(variable rawVariable) ResolvedValue {
	return ResolvedValue{
		Value:    variable.Value,
		Origin:   OriginSetHere,
		Position: variable.Position,
	}
}

// isYes returns true if a yes-or-no value, such as edgetrigger, is
// "yes", "true", "on" or "1", ignoring case.
func isYes(text string) bool {
	switch strings.ToLower(strings.TrimSpace(text)) {
	case "yes", "true", "on", "1":
		return true
	}
	return false
}
