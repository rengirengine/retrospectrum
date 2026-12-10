package config

// This file contains the types of a loaded configuration, including the
// origins of values and the positions where they were written.

import (
	"fmt"
	"os"
	"strings"

	"retrospectrum/internal/alertpattern"
	"retrospectrum/internal/probe"
)

// Position is the file and line where an item of the configuration was
// written. The zero Position is the position of a default. Defaults do not
// appear in any file.
type Position struct {
	File string
	Line int
}

func (position Position) String() string {
	if position.File == "" {
		return "(default)"
	}
	return fmt.Sprintf("%s:%d", position.File, position.Line)
}

// Origin is the source of an effective value.
type Origin int

const (
	OriginDefault   Origin = iota // a built-in default, not set anywhere
	OriginSetHere                 // set in this section
	OriginInherited               // inherited from another section
)

// ResolvedValue is one effective setting and its provenance.
type ResolvedValue struct {
	Value         string
	Origin        Origin
	Position      Position // where it was written, zero for defaults
	InheritedFrom string   // the section where it is set, when inherited ("*** Targets ***" for the top level)
	DefaultReason string   // the reason for this default, when Origin is OriginDefault
}

// describeOrigin returns the origin of the value as text, for example
// "set here (FILE:LINE)" or "inherited from SECTION (FILE:LINE)".
func (resolvedValue ResolvedValue) describeOrigin() string {
	switch resolvedValue.Origin {
	case OriginSetHere:
		return fmt.Sprintf("set here (%v)", resolvedValue.Position)
	case OriginInherited:
		return fmt.Sprintf("inherited from %s (%v)", resolvedValue.InheritedFrom, resolvedValue.Position)
	}
	if resolvedValue.DefaultReason != "" {
		return "default: " + resolvedValue.DefaultReason
	}
	return "default"
}

// Diagnostic is an error or warning at a position.
type Diagnostic struct {
	Position Position
	Message  string
}

// newDiagnostic returns a Diagnostic at position with a formatted message.
func newDiagnostic(position Position, format string, arguments ...any) Diagnostic {
	return Diagnostic{Position: position, Message: fmt.Sprintf(format, arguments...)}
}

func (diagnostic Diagnostic) String() string {
	if diagnostic.Position.File == "" {
		return diagnostic.Message
	}
	return diagnostic.Position.String() + ": " + diagnostic.Message
}

// WarningString returns the diagnostic as a warning, in the form
// "warning: file:line: message". retro prints all warnings in this form.
func (diagnostic Diagnostic) WarningString() string {
	return "warning: " + diagnostic.String()
}

// Error contains all problems found while a configuration was loaded.
type Error struct {
	Diagnostics []Diagnostic
}

// Error returns the problems, one per line.
func (configurationError *Error) Error() string {
	var lines []string
	for _, diagnostic := range configurationError.Diagnostics {
		lines = append(lines, diagnostic.String())
	}
	return strings.Join(lines, "\n")
}

// General is the content of the *** General *** section.
type General struct {
	DataDirectory   string // datadir, or LoadOptions.DefaultDataDirectory
	SendmailProgram string
	// DefaultProbeOffset is the offset variable, the time within the step
	// at which probe rounds start, such as "50%" or "random". Probes that
	// do not set an offset of their own use it.
	DefaultProbeOffset string
	Variables          map[string]ResolvedValue
}

// Archive is one row of the *** Database *** table.
type Archive struct {
	ConsolidationFunction string
	XFilesFactor          float64
	StepsPerRow           int
	Rows                  int
	Position              Position
}

// Database is the content of the *** Database *** section.
type Database struct {
	StepSeconds   int
	PingsPerRound int
	Archives      []Archive
	Variables     map[string]ResolvedValue // step and pings, with provenance
}

// ProbeInstance is a probe that targets can use. It is a section of
// *** Probes *** without subprobes, a subprobe, or an implicit instance of
// a probe type that the configuration uses without a section.
type ProbeInstance struct {
	Name          string // the name written in `probe = ...`
	Type          string // canonical probe type
	StepSeconds   int
	PingsPerRound int
	Offset        string                   // for example "50%" or "random"
	Settings      map[string]ResolvedValue // probe-level settings, with provenance
	Variables     map[string]ResolvedValue // step, pings and offset, with provenance
	Position      Position
	Implicit      bool // not declared in *** Probes ***, with the type's default settings
}

// AlertDefinition is one *** Alerts *** subsection.
type AlertDefinition struct {
	Name       string
	Type       alertpattern.Kind
	Pattern    *alertpattern.Pattern
	Comment    string
	Recipients string // the alert's `to`, or else the `to` of *** Alerts ***, as written
	// RecipientList is Recipients, parsed and checked.
	RecipientList []Recipient
	EdgeTrigger   bool
}

// Alerts is the content of the *** Alerts *** section.
type Alerts struct {
	Sender      string
	Definitions map[string]*AlertDefinition
	Order       []string
}

// TargetSection is a section of the *** Targets *** tree.
type TargetSection struct {
	Name       string // section name, empty for the root
	Identifier string // dot-separated path ("Internet.Cloudflare"), empty for the root
	Path       []string
	Parent     *TargetSection
	Position   Position
	// Own contains the variables written in this section. Effective also
	// contains the inherited values and the defaults. The values in both
	// maps include their origin.
	Own       map[string]ResolvedValue
	Effective map[string]ResolvedValue

	Host       string
	ProbeName  string
	Title      string
	AlertNames []string
	// AdditionalRecipients are the recipients in the alertee variable. They
	// are notified about the alerts of this target in addition to the
	// recipients of the alerts.
	AdditionalRecipients []Recipient
	MultihostMembers     []string // identifiers, when host is a list of other targets
}

// IsMeasured returns true if the section itself is measured. This is the
// case when it has a host that is not a list of other targets.
func (target *TargetSection) IsMeasured() bool {
	return target.Host != "" && len(target.MultihostMembers) == 0
}

// Configuration is a loaded and validated configuration.
type Configuration struct {
	General    General
	Database   Database
	Probes     map[string]*ProbeInstance
	Alerts     Alerts
	Warnings   []Diagnostic
	allTargets []*TargetSection // depth-first, root excluded
}

// LoadOptions are the options of Load and Parse.
type LoadOptions struct {
	// DefaultDataDirectory is used when *** General *** does not set
	// datadir.
	DefaultDataDirectory string
	// Strict makes unknown variables errors instead of warnings.
	Strict bool
	// ReadFile reads the configuration file and its @include files (default
	// os.ReadFile).
	ReadFile func(path string) ([]byte, error)
	// ValidateProbe checks the settings of a probe together with the
	// settings of its targets (default probe.ValidateSettings).
	ValidateProbe func(probeType string, probeSettings probe.Settings, targets []probe.Target) error
	// CheckProgram returns the reason why an alert program or the sendmail
	// program cannot run, such as "it does not exist", or nil when it can
	// run (default CheckProgramCanRun).
	CheckProgram func(path string) error
}

// withDefaults returns a copy of the options in which the functions that
// are not set are replaced by their defaults.
func (options LoadOptions) withDefaults() LoadOptions {
	if options.ReadFile == nil {
		options.ReadFile = os.ReadFile
	}
	if options.ValidateProbe == nil {
		options.ValidateProbe = probe.ValidateSettings
	}
	if options.CheckProgram == nil {
		options.CheckProgram = CheckProgramCanRun
	}
	return options
}
