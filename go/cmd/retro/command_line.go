package main

// This file contains the functions that parse the command line and print
// usage problems. It also contains the flags that several commands share,
// namely --config and the time window flags --last, --since and --until.

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"retrospectrum/internal/config"
	"retrospectrum/internal/suggest"
)

// newFlagSet creates the flag set of `retro COMMAND_NAME`. The flag set
// does not print anything itself. parseFlags converts its errors into usage
// problems, which printUsageProblem prints together with the usage of the
// command.
func newFlagSet(commandName string) *flag.FlagSet {
	flagSet := flag.NewFlagSet("retro "+commandName, flag.ContinueOnError)
	flagSet.SetOutput(io.Discard)
	flagSet.Usage = func() {}
	return flagSet
}

// usageProblem is a mistake on the command line. printUsageProblem prints
// its first line, the error message, above the synopsis of the command.
// helpRequested is true when --help appears among other flags. Only the
// usage is printed in that case, because that is not a mistake.
type usageProblem struct {
	firstLine     string
	helpRequested bool
}

func (problem *usageProblem) Error() string {
	return problem.firstLine
}

// newUsageProblem returns a usage problem whose first line is "retro: "
// followed by the formatted message.
func newUsageProblem(format string, arguments ...any) *usageProblem {
	return &usageProblem{firstLine: "retro: " + fmt.Sprintf(format, arguments...)}
}

// printUsageProblem prints the problem, the synopsis of the usage and the
// command that prints the whole usage to standard error. It returns
// exitUsage. The whole usage is not printed, because it would push the
// problem off the screen. It prints only the usage to standard output and
// returns exitSuccess if the problem is a request for help.
func printUsageProblem(invocation *invocation, usage string, problem *usageProblem) int {
	if problem.helpRequested {
		fmt.Fprintln(invocation.stdout, usage)
		return exitSuccess
	}
	synopsis := usageSynopsis(usage)
	fmt.Fprintf(invocation.stderr, "%s\n%s\nRun `retro help %s` for all options.\n", problem.firstLine, synopsis, usageCommandName(synopsis))
	return exitUsage
}

// printSubcommandProblem prints the problem and, after a blank line, the
// whole usage of the parent command to standard error. It returns
// exitUsage. The usage of a parent command is short, and its list of
// subcommands is the information that the user lacks.
func printSubcommandProblem(invocation *invocation, parentUsage string, problem *usageProblem) int {
	fmt.Fprintf(invocation.stderr, "%s\n\n%s\n", problem.firstLine, parentUsage)
	return exitUsage
}

// usageSynopsis returns the first paragraph of a usage, which contains the
// lines that start with "usage:".
func usageSynopsis(usage string) string {
	synopsis, _, _ := strings.Cut(usage, "\n\n")
	return synopsis
}

// usageCommandName returns the command in a synopsis, such as "show" for
// "usage: retro show TARGET [options]" or "config check" for
// "usage: retro config check [--config FILE]". The command ends before the
// first word that is not written in lowercase letters and dashes.
func usageCommandName(synopsis string) string {
	firstLine, _, _ := strings.Cut(synopsis, "\n")
	fields := strings.Fields(firstLine)
	var names []string
	for index := 2; index < len(fields); index++ {
		if !commandWordPattern.MatchString(fields[index]) {
			break
		}
		names = append(names, fields[index])
	}
	return strings.Join(names, " ")
}

// commandWordPattern matches the words of command names, such as
// "import-rrdtool".
var commandWordPattern = regexp.MustCompile(`^[a-z][a-z-]*$`)

// choiceProblem returns the usage problem of an option whose value is not
// one of its choices. The problem suggests the choice that the user
// probably meant.
func choiceProblem(optionName string, value string, choices []string) *usageProblem {
	return newUsageProblem("%s must be %s%s", optionName, joinWithConjunction(choices, "or"), suggest.DidYouMean(value, choices))
}

// joinWithConjunction joins the items with commas and puts the conjunction
// before the last item, as in "A, B and C" or "A, B or C".
func joinWithConjunction(items []string, conjunction string) string {
	if len(items) <= 1 {
		return strings.Join(items, "")
	}
	return strings.Join(items[:len(items)-1], ", ") + " " + conjunction + " " + items[len(items)-1]
}

// targetCountProblem returns the usage problem of a command that requires
// exactly one TARGET. The problem names the measured targets when the
// configuration can be read.
func targetCountProblem(invocation *invocation, commandName string, configurationPath string) *usageProblem {
	configuration, err := loadConfiguration(invocation, configurationPath)
	if err != nil {
		return newUsageProblem("%s requires exactly one TARGET", commandName)
	}
	return newUsageProblem("%s requires exactly one TARGET (%s)", commandName, configuration.DescribeMeasuredTargets())
}

// parseFlags parses the flags in arguments and returns the positional
// arguments. Unlike flag.FlagSet.Parse, it also reads flags that follow
// positional arguments, as in `retro show Cloudflare --last 1h`. All
// arguments after "--" are positional. The first line of a flag error
// starts with the name of the flag set, as in
// "retro show: unknown option --nope".
func parseFlags(flagSet *flag.FlagSet, arguments []string) ([]string, *usageProblem) {
	flagArguments, argumentsAfterDoubleDash := splitAtDoubleDash(arguments)
	var positionals []string
	remaining := flagArguments
	for {
		err := flagSet.Parse(remaining)
		if errors.Is(err, flag.ErrHelp) {
			return nil, &usageProblem{firstLine: flagSet.Name() + ": help requested", helpRequested: true}
		}
		if err != nil {
			return nil, &usageProblem{firstLine: flagSet.Name() + ": " + describeFlagError(flagSet, err)}
		}
		if flagSet.NArg() == 0 {
			break
		}
		positionals = append(positionals, flagSet.Arg(0))
		remaining = flagSet.Args()[1:]
	}
	return append(positionals, argumentsAfterDoubleDash...), nil
}

// parseFlagsWithoutArguments parses the flags of a command that does not
// take arguments. It returns a usage problem when arguments remain after
// the flags.
func parseFlagsWithoutArguments(flagSet *flag.FlagSet, arguments []string) *usageProblem {
	positionals, problem := parseFlags(flagSet, arguments)
	if problem == nil && len(positionals) > 0 {
		commandName := strings.TrimPrefix(flagSet.Name(), "retro ")
		problem = newUsageProblem("%s does not take positional arguments. Remove %s", commandName, quotedArguments(positionals))
	}
	return problem
}

// quotedArguments keeps each argument recognizable, including empty strings
// and paths with spaces.
func quotedArguments(arguments []string) string {
	var quoted []string
	for _, argument := range arguments {
		quoted = append(quoted, strconv.Quote(argument))
	}
	return joinWithConjunction(quoted, "and")
}

// These variables match the errors of the flag package, whose messages
// name options with a single dash.
var (
	undefinedFlagPattern  = regexp.MustCompile(`^flag provided but not defined: -+(.*)$`)
	missingValuePattern   = regexp.MustCompile(`^flag needs an argument: -+(.*)$`)
	invalidValuePattern   = regexp.MustCompile(`^invalid (?:boolean )?value (".*") for (?:flag )?-+([^:]*): .*$`)
	invalidSyntaxFlagText = "bad flag syntax: "
)

// describeFlagError rewrites an error of the flag package as retro writes
// its messages. Options are written with two dashes. A misspelled option
// comes with the option that the user probably meant.
func describeFlagError(flagSet *flag.FlagSet, err error) string {
	message := err.Error()
	if match := undefinedFlagPattern.FindStringSubmatch(message); match != nil {
		var optionNames []string
		flagSet.VisitAll(func(definedFlag *flag.Flag) {
			optionNames = append(optionNames, "--"+definedFlag.Name)
		})
		return "unknown option --" + match[1] + suggest.DidYouMean("--"+match[1], optionNames)
	}
	if match := missingValuePattern.FindStringSubmatch(message); match != nil {
		return "--" + match[1] + " requires a value"
	}
	if match := invalidValuePattern.FindStringSubmatch(message); match != nil {
		description := fmt.Sprintf("%s is not a valid value for --%s", match[1], match[2])
		if expected := describeExpectedValue(flagSet.Lookup(match[2])); expected != "" {
			description += ". Use " + expected
		}
		return description
	}
	if strings.HasPrefix(message, invalidSyntaxFlagText) {
		return "cannot read the option " + strings.TrimPrefix(message, invalidSyntaxFlagText)
	}
	return message
}

// describeExpectedValue returns the kind of value that a flag requires,
// such as "a whole number", or an empty string when the kind is unknown.
func describeExpectedValue(definedFlag *flag.Flag) string {
	if definedFlag == nil {
		return ""
	}
	getter, ok := definedFlag.Value.(flag.Getter)
	if !ok {
		return ""
	}
	switch getter.Get().(type) {
	case int, int64, uint, uint64:
		return "a whole number"
	case float64:
		return "a number"
	case bool:
		return "true or false"
	}
	return ""
}

// splitAtDoubleDash returns the arguments before the first "--" and the
// arguments after it.
func splitAtDoubleDash(arguments []string) ([]string, []string) {
	for index, argument := range arguments {
		if argument == "--" {
			return arguments[:index], arguments[index+1:]
		}
	}
	return arguments, nil
}

// stringList is a flag that may be given several times.
type stringList []string

func (list *stringList) String() string {
	return strings.Join(*list, ",")
}

func (list *stringList) Set(value string) error {
	*list = append(*list, value)
	return nil
}

// addConfigurationFlag adds --config. Its default is the configuration file
// that `retro config paths` prints.
func addConfigurationFlag(invocation *invocation, flagSet *flag.FlagSet) *string {
	return flagSet.String("config", invocation.paths.ConfigurationFile.Path, "")
}

// loadConfiguration reads the configuration file at path. The error message
// contains a hint to run `retro config init` if the file does not exist.
func loadConfiguration(invocation *invocation, path string) (*config.Configuration, error) {
	options := config.LoadOptions{DefaultDataDirectory: invocation.paths.DataDirectory.Path}
	configuration, err := config.Load(path, options)
	if errors.Is(err, os.ErrNotExist) {
		return nil, newMissingConfiguration(invocation, path)
	}
	return configuration, err
}

// missingConfiguration is the error of loadConfiguration when the
// configuration file does not exist. It is printed with the "retro: "
// prefix, unlike the errors in a configuration. The exceptions are retro
// service install and retro doctor, which print it in the same way as
// those errors.
type missingConfiguration struct {
	path          string
	isDefaultPath bool // path is the one that retro uses without --config
}

func newMissingConfiguration(invocation *invocation, path string) *missingConfiguration {
	return &missingConfiguration{path: path, isDefaultPath: path == invocation.paths.ConfigurationFile.Path}
}

func (missing *missingConfiguration) Error() string {
	if missing.isDefaultPath {
		return fmt.Sprintf("configuration file %s does not exist. Run `retro config init` to create it or use --config FILE to select an existing file", missing.path)
	}
	return fmt.Sprintf("configuration file %s does not exist. Create it with `retro config init --config %s`",
		missing.path, missing.path)
}

// timeWindow contains the --last, --since and --until flags of the commands
// that read measurements.
type timeWindow struct {
	lastSpan *string
	since    *string
	until    *string
}

// addTimeWindowFlags adds --last (by default defaultLastSpan), --since and
// --until.
func addTimeWindowFlags(flagSet *flag.FlagSet, defaultLastSpan string) timeWindow {
	return timeWindow{
		lastSpan: flagSet.String("last", defaultLastSpan, ""),
		since:    flagSet.String("since", "", ""),
		until:    flagSet.String("until", "", ""),
	}
}

// isLastSpan returns true if neither --since nor --until was given. In that
// case, the window is the --last span that ends now.
func (window timeWindow) isLastSpan() bool {
	return *window.since == "" && *window.until == ""
}

// resolve returns the start and the end of the window. The end is --until,
// or now. The start is --since, or the end minus --last.
func (window timeWindow) resolve(now time.Time) (time.Time, time.Time, error) {
	end := now
	if *window.until != "" {
		until, err := parseMoment(*window.until, now)
		if err != nil {
			return time.Time{}, time.Time{}, err
		}
		end = until
	}
	start, err := window.resolveStart(end, now)
	if err != nil {
		return time.Time{}, time.Time{}, err
	}
	if !start.Before(end) {
		return time.Time{}, time.Time{}, fmt.Errorf("the window start %s is not before its end %s",
			start.Format(time.RFC3339), end.Format(time.RFC3339))
	}
	return start, end, nil
}

func (window timeWindow) resolveStart(end time.Time, now time.Time) (time.Time, error) {
	if *window.since != "" {
		return parseMoment(*window.since, now)
	}
	lastSpanSeconds, err := config.ParseTimeSpan(*window.lastSpan)
	if err != nil {
		return time.Time{}, err
	}
	return end.Add(-time.Duration(lastSpanSeconds) * time.Second), nil
}

// momentLayouts are the time formats that may be given to --since and
// --until, in addition to the words and spans that parseMoment accepts.
// Times without a time zone are interpreted as local time.
var momentLayouts = []string{time.RFC3339, "2006-01-02T15:04", "2006-01-02 15:04", "2006-01-02 15:04:05", "2006-01-02"}

// clockLayouts are the formats of a time of day without a date, such as
// 14:00.
var clockLayouts = []string{"15:04", "15:04:05"}

// momentFormats describes the formats of --since and --until in usage
// problems.
const momentFormats = `now, today, yesterday, 14:00, a span before now such as 2d or "2d ago", ` +
	`2024-12-05, "2024-12-05 14:00", RFC 3339 or Unix seconds`

// parseMoment reads the time given to --since or --until. Besides the
// formats of momentLayouts, it accepts:
//
//   - now, and today or yesterday for the start of these days;
//   - a time of day such as 14:00, which is the latest such time that is
//     not after now;
//   - a time span with a unit, such as 2d or "2d ago", which is that long
//     before now;
//   - Unix seconds.
func parseMoment(text string, now time.Time) (time.Time, error) {
	localNow := now.In(time.Local)
	startOfToday := time.Date(localNow.Year(), localNow.Month(), localNow.Day(), 0, 0, 0, 0, time.Local)
	switch text {
	case "now":
		return now, nil
	case "today":
		return startOfToday, nil
	case "yesterday":
		return startOfToday.AddDate(0, 0, -1), nil
	}
	if unixSeconds, err := strconv.ParseInt(text, 10, 64); err == nil {
		return time.Unix(unixSeconds, 0), nil
	}
	if moment, isClockTime := parseClockTime(text, startOfToday); isClockTime {
		if moment.After(now) {
			moment = moment.AddDate(0, 0, -1)
		}
		return moment, nil
	}
	if spanSeconds, isSpan := parseSpanBeforeNow(text); isSpan {
		return now.Add(-time.Duration(spanSeconds) * time.Second), nil
	}
	for _, layout := range momentLayouts {
		if moment, err := time.ParseInLocation(layout, text, time.Local); err == nil {
			return moment, nil
		}
	}
	return time.Time{}, fmt.Errorf("cannot read the time %q (use %s)", text, momentFormats)
}

// parseClockTime reads a time of day such as 14:00 and returns that time
// on the day that starts at startOfDay. The second result is false when
// the text is not a time of day.
func parseClockTime(text string, startOfDay time.Time) (time.Time, bool) {
	for _, layout := range clockLayouts {
		clock, err := time.Parse(layout, text)
		if err == nil {
			moment := time.Date(startOfDay.Year(), startOfDay.Month(), startOfDay.Day(),
				clock.Hour(), clock.Minute(), clock.Second(), 0, time.Local)
			return moment, true
		}
	}
	return time.Time{}, false
}

// parseSpanBeforeNow reads a time span with a unit, such as 2d or
// "2d ago", and returns its seconds. The second result is false when the
// text is not such a span. Numbers without a unit are Unix seconds, not
// spans.
func parseSpanBeforeNow(text string) (int64, bool) {
	span := strings.TrimSuffix(text, " ago")
	if span == "" || span[len(span)-1] >= '0' && span[len(span)-1] <= '9' {
		return 0, false
	}
	spanSeconds, err := config.ParseTimeSpan(span)
	if err != nil {
		return 0, false
	}
	return spanSeconds, true
}
