package main

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"sort"
	"strings"
	"time"

	"retrospectrum/internal/config"
	"retrospectrum/internal/storage"
	"retrospectrum/internal/textfmt"
)

const reportUsage = `usage: retro report [options]

This command prints one line per measured target over a time window, worst
first. Each line contains the rounds with data, the statistics of the
rounds' median round-trip times (average, minimum, maximum and standard
deviation) and the packet loss (average and maximum).

options:
  --last SPAN     window ending now (default 24h)
  --since TIME    window start instead of --last, such as yesterday, today,
                  14:00, 2d (two days ago), 2024-12-05 or "2024-12-05 14:00"
  --until TIME    window end (default now), in the formats of --since
  --sort ORDER    worst (the default, by loss and then by median), name,
                  median, loss or jitter
  --json
  --config FILE`

type reportOptions struct {
	configurationPath string
	windowStart       time.Time
	windowEnd         time.Time
	windowIsLastSpan  bool
	sortOrder         reportSortOrder
	outputJSON        bool
}

// reportSortOrder is an ORDER of --sort, with its description for the
// first line of the report and the function that compares two lines.
type reportSortOrder struct {
	description string
	less        func(first, second reportLine) bool
}

// reportLine is one target's summary over the report's window.
type reportLine struct {
	TargetIdentifier string `json:"target_identifier"`
	ProbeName        string `json:"probe_name"`
	Host             string `json:"host"`
	DataFilePath     string `json:"data_file_path"`
	// MeasuredSinceUnixSeconds is the start of the first round of a target
	// that retrospectrum started to measure in the window. The rounds of
	// the line count from this time. It is nil for the other targets.
	MeasuredSinceUnixSeconds *int64 `json:"measured_since_unix_seconds"`
	RoundsInWindow           int    `json:"rounds_in_window"`
	RoundsWithData           int    `json:"rounds_with_data"`
	// The statistics of the medians and of the packet loss are fields of
	// the line itself in JSON because the struct is embedded. They appear
	// between rounds_with_data and problem.
	storage.SeriesStatistics
	Problem string `json:"problem"`
}

// reportDocument is the JSON document of `retro report --json`. Its keys
// are printed in alphabetical order, because its fields are declared in the
// alphabetical order of their JSON names.
type reportDocument struct {
	Targets                []reportLine `json:"targets"`
	WindowEndUnixSeconds   int64        `json:"window_end_unix_seconds"`
	WindowStartUnixSeconds int64        `json:"window_start_unix_seconds"`
}

func runReport(invocation *invocation, arguments []string) int {
	options, problem := parseReportOptions(invocation, arguments)
	if problem != nil {
		return printUsageProblem(invocation, reportUsage, problem)
	}
	configuration, err := loadConfiguration(invocation, options.configurationPath)
	if err != nil {
		return printConfigurationError(invocation, err)
	}
	lines, missing := summarizeMeasuredTargets(configuration, options.windowStart, options.windowEnd)
	sort.SliceStable(lines, func(i, j int) bool {
		return options.sortOrder.less(lines[i], lines[j])
	})
	if options.outputJSON {
		document := reportDocument{
			Targets:                lines,
			WindowEndUnixSeconds:   options.windowEnd.Unix(),
			WindowStartUnixSeconds: options.windowStart.Unix(),
		}
		return printJSON(invocation, document)
	}
	printReport(invocation, options, lines, missing)
	return exitSuccess
}

func parseReportOptions(invocation *invocation, arguments []string) (reportOptions, *usageProblem) {
	flagSet := newFlagSet("report")
	configurationPath := addConfigurationFlag(invocation, flagSet)
	window := addTimeWindowFlags(flagSet, "24h")
	sortOrderName := flagSet.String("sort", "worst", "")
	outputJSON := flagSet.Bool("json", false, "")
	problem := parseFlagsWithoutArguments(flagSet, arguments)
	if problem != nil {
		return reportOptions{}, problem
	}
	windowStart, windowEnd, err := window.resolve(time.Now())
	if err != nil {
		return reportOptions{}, newUsageProblem("%v", err)
	}
	sortOrder, known := findReportSortOrder(*sortOrderName)
	if !known {
		return reportOptions{}, choiceProblem("--sort", *sortOrderName, []string{"worst", "name", "median", "loss", "jitter"})
	}
	options := reportOptions{
		configurationPath: *configurationPath,
		windowStart:       windowStart,
		windowEnd:         windowEnd,
		windowIsLastSpan:  window.isLastSpan(),
		sortOrder:         sortOrder,
		outputJSON:        *outputJSON,
	}
	return options, nil
}

// missingData lists the targets of a report without data. neverMeasured
// contains the targets without a data file. stepsInProgress contains the
// targets whose only rounds in the window are in a step that has not ended
// yet. latestStepEndUnixSeconds is the latest end of these steps.
type missingData struct {
	neverMeasured            []string
	stepsInProgress          []string
	latestStepEndUnixSeconds int64
}

// summarizeMeasuredTargets returns a line for each measured target, and the
// targets without data.
func summarizeMeasuredTargets(configuration *config.Configuration, start time.Time, end time.Time) ([]reportLine, missingData) {
	var lines []reportLine
	var missing missingData
	for _, target := range configuration.MeasuredTargets() {
		line, series, err := newReportLine(configuration, target, start, end)
		var notMeasuredYet *noMeasurementsYet
		if errors.As(err, &notMeasuredYet) {
			missing.neverMeasured = append(missing.neverMeasured, target.Identifier)
		}
		if err == nil {
			step, inProgress := findStepInProgress(line.DataFilePath, series, start, end)
			if inProgress {
				missing.stepsInProgress = append(missing.stepsInProgress, target.Identifier)
				missing.latestStepEndUnixSeconds = max(missing.latestStepEndUnixSeconds, step.stepEndUnixSeconds)
			}
		}
		lines = append(lines, line)
	}
	return lines, missing
}

// newReportLine summarizes one target over the window, and also returns the
// series of the target. newReportLine sets Problem to the error message and
// also returns the error if the series cannot be read.
func newReportLine(configuration *config.Configuration, target *config.TargetSection, start time.Time, end time.Time) (reportLine, *storage.Series, error) {
	line := reportLine{
		TargetIdentifier: target.Identifier,
		ProbeName:        target.ProbeName,
		Host:             target.Host,
		DataFilePath:     configuration.DataFilePath(target),
	}
	series, err := readSeries(configuration, target, start, end, 1000)
	if err != nil {
		line.Problem = err.Error()
		return line, nil, err
	}
	summary := storage.SummarizeSeries(series)
	if series.RowsBeforeData() > 0 {
		measuredSinceUnixSeconds := series.DataStartUnixSeconds
		line.MeasuredSinceUnixSeconds = &measuredSinceUnixSeconds
	}
	line.RoundsInWindow = summary.RoundsInWindow
	line.RoundsWithData = summary.PacketLossPercent.CountOfNumbers
	line.SeriesStatistics = summary.Statistics()
	if line.RoundsWithData == 0 {
		line.Problem = "the target does not have any data in this window"
	}
	return line, series, nil
}

// findReportSortOrder returns the order with the given name, and whether
// that order exists.
func findReportSortOrder(name string) (reportSortOrder, bool) {
	switch name {
	case "worst":
		return reportSortOrder{description: "worst first (packet loss, then median)", less: worstFirst}, true
	case "name":
		return reportSortOrder{description: "by name", less: byTargetIdentifier}, true
	case "median":
		return reportSortOrder{description: "highest median first", less: highestMedianFirst}, true
	case "loss":
		return reportSortOrder{description: "most packet loss first", less: mostPacketLossFirst}, true
	case "jitter":
		return reportSortOrder{description: "most jitter first", less: mostJitterFirst}, true
	}
	return reportSortOrder{}, false
}

// worstFirst orders the lines by average packet loss, then by average
// median, both highest first. Targets without data are placed first.
func worstFirst(first, second reportLine) bool {
	firstLoss := valueOr(first.PacketLossPercentAverage, 101)
	secondLoss := valueOr(second.PacketLossPercentAverage, 101)
	if firstLoss != secondLoss {
		return firstLoss > secondLoss
	}
	firstMedian := valueOr(first.MedianRoundTripTimeMillisecondsAverage, math.Inf(1))
	secondMedian := valueOr(second.MedianRoundTripTimeMillisecondsAverage, math.Inf(1))
	return firstMedian > secondMedian
}

func byTargetIdentifier(first, second reportLine) bool {
	return first.TargetIdentifier < second.TargetIdentifier
}

// highestMedianFirst orders the lines by average median, highest first.
// Targets without data are placed last.
func highestMedianFirst(first, second reportLine) bool {
	return valueOr(first.MedianRoundTripTimeMillisecondsAverage, -1) > valueOr(second.MedianRoundTripTimeMillisecondsAverage, -1)
}

// mostPacketLossFirst orders the lines by average packet loss, highest
// first. Targets without data are placed last.
func mostPacketLossFirst(first, second reportLine) bool {
	return valueOr(first.PacketLossPercentAverage, -1) > valueOr(second.PacketLossPercentAverage, -1)
}

// mostJitterFirst orders the lines by the standard deviation of the
// medians, highest first. Targets without data are placed last.
func mostJitterFirst(first, second reportLine) bool {
	return valueOr(first.MedianRoundTripTimeMillisecondsStandardDeviation, -1) >
		valueOr(second.MedianRoundTripTimeMillisecondsStandardDeviation, -1)
}

// valueOr returns the value, or fallback when it is unknown (nil).
func valueOr(value *float64, fallback float64) float64 {
	if value == nil {
		return fallback
	}
	return *value
}

var reportColumns = []textfmt.Column{
	{Title: "target"},
	{Title: "probe"},
	{Title: "rounds", AlignRight: true},
	{Title: "median ms", AlignRight: true},
	{Title: "lowest", AlignRight: true},
	{Title: "highest", AlignRight: true},
	{Title: "jitter", AlignRight: true},
	{Title: "loss %", AlignRight: true},
	{Title: "worst %", AlignRight: true},
}

// printReport prints the report as a table. It also lists the targets
// without a completed step in the window, the targets that were never
// measured and those whose data could not be read. These lists follow the
// table.
func printReport(invocation *invocation, options reportOptions, lines []reportLine, missing missingData) {
	window := describeWindow(options.windowStart, options.windowEnd, options.windowIsLastSpan)
	fmt.Fprintf(invocation.stdout, "%s, %s\n\n", window, options.sortOrder.description)
	rows, failures := reportRows(lines, missing)
	if len(rows) > 0 {
		textfmt.Table(invocation.stdout, reportColumns, rows)
		fmt.Fprintln(invocation.stdout, "\nThe rounds column contains the number of rounds with data and the number of rounds in the window.")
		fmt.Fprintln(invocation.stdout, "The median ms column contains the average of the rounds' medians. Lowest, highest and jitter are the")
		fmt.Fprintln(invocation.stdout, "minimum, the maximum and the standard deviation of these medians. Loss % is the average packet loss.")
		fmt.Fprintln(invocation.stdout, "Worst % is the packet loss of the worst round.")
		if newTargets := describeNewTargets(lines); newTargets != "" {
			for _, wrappedLine := range textfmt.Wrap(newTargets, 100) {
				fmt.Fprintln(invocation.stdout, wrappedLine)
			}
		}
	}
	if len(missing.stepsInProgress) > 0 {
		if len(rows) > 0 {
			fmt.Fprintln(invocation.stdout)
		}
		latestRounds := "Their latest rounds are in steps that end by "
		if len(missing.stepsInProgress) == 1 {
			latestRounds = "Its latest round is in the step that ends at "
		}
		message := "Waiting for a completed step in this window: " + strings.Join(missing.stepsInProgress, ", ") +
			". " + latestRounds + localClock(missing.latestStepEndUnixSeconds) +
			". The report contains a step after the first round that follows its end."
		for _, wrappedLine := range textfmt.Wrap(message, 100) {
			fmt.Fprintln(invocation.stdout, wrappedLine)
		}
	}
	if len(missing.neverMeasured) > 0 {
		if len(rows) > 0 || len(missing.stepsInProgress) > 0 {
			fmt.Fprintln(invocation.stdout)
		}
		message := "Not measured yet: " + strings.Join(missing.neverMeasured, ", ") + ". " +
			measuringAdvice(invocation, missing.neverMeasured) + "."
		for _, wrappedLine := range textfmt.Wrap(message, 100) {
			fmt.Fprintln(invocation.stdout, wrappedLine)
		}
	}
	for _, failure := range failures {
		fmt.Fprintf(invocation.stdout, "\nCould not read: %s\n", failure)
	}
	printCurrentProblems(invocation, options.windowEnd)
}

// currentProblemsWindow is the longest time between the end of a report's
// window and now for which the report shows the daemon's current problems.
const currentProblemsWindow = time.Hour

// printCurrentProblems prints the problems of the latest rounds of the
// running daemon, such as rounds that failed and hosts that cannot be
// resolved. It prints nothing when the daemon does not run, when it does
// not report problems, or when the window ended more than
// currentProblemsWindow ago.
func printCurrentProblems(invocation *invocation, windowEnd time.Time) {
	if time.Since(windowEnd) > currentProblemsWindow {
		return
	}
	status, err := newDaemonClient(invocation.paths.DaemonSocket.Path).status()
	if err != nil {
		return
	}
	problems := daemonProblems(status)
	if len(problems) == 0 {
		return
	}
	fmt.Fprintf(invocation.stdout, "\nThe daemon reports these problems in its latest rounds:\n%s\n", strings.Join(problems, "\n"))
}

// describeNewTargets returns the sentences about the targets that
// retrospectrum started to measure in the window, such as "retrospectrum
// started to measure Web.Apple at 16:20:00. Its rounds count from that
// time." It returns an empty string when the report does not contain such
// targets.
func describeNewTargets(lines []reportLine) string {
	var starts []string
	for _, line := range lines {
		if line.MeasuredSinceUnixSeconds != nil {
			starts = append(starts, line.TargetIdentifier+" at "+localClock(*line.MeasuredSinceUnixSeconds))
		}
	}
	switch len(starts) {
	case 0:
		return ""
	case 1:
		return "retrospectrum started to measure " + starts[0] + ". Its rounds count from that time."
	}
	return "retrospectrum started to measure " + joinWithConjunction(starts, "and") + ". Their rounds count from these times."
}

// reportRows returns the table rows, and the problems of the targets that
// do not have a row although they were measured before. Targets without
// data, which printReport lists below the table, do not have a row either.
func reportRows(lines []reportLine, missing missingData) ([][]string, []string) {
	var rows [][]string
	var failures []string
	for _, line := range lines {
		if slices.Contains(missing.stepsInProgress, line.TargetIdentifier) {
			continue
		}
		if line.Problem != "" && line.RoundsInWindow == 0 {
			if !slices.Contains(missing.neverMeasured, line.TargetIdentifier) {
				failures = append(failures, line.Problem)
			}
			continue
		}
		rows = append(rows, reportRow(line))
	}
	return rows, failures
}

func reportRow(line reportLine) []string {
	return []string{
		line.TargetIdentifier,
		line.ProbeName,
		fmt.Sprintf("%d of %d", line.RoundsWithData, line.RoundsInWindow),
		millisecondsOrDash(line.MedianRoundTripTimeMillisecondsAverage),
		millisecondsOrDash(line.MedianRoundTripTimeMillisecondsMinimum),
		millisecondsOrDash(line.MedianRoundTripTimeMillisecondsMaximum),
		millisecondsOrDash(line.MedianRoundTripTimeMillisecondsStandardDeviation),
		percentOrDash(line.PacketLossPercentAverage),
		percentOrDash(line.PacketLossPercentMaximum),
	}
}

// describeWindow returns the description of a report's window, such as
// "Last 24 hours (2024-12-04 18:00 to 2024-12-05 18:00 UTC)" for --last.
// The description is only the part in parentheses for --since and --until.
func describeWindow(start time.Time, end time.Time, isLastSpan bool) string {
	span := start.Format("2006-01-02 15:04") + " to " + end.Format("2006-01-02 15:04 MST")
	if isLastSpan {
		return "Last " + textfmt.Duration(end.Unix()-start.Unix()) + " (" + span + ")"
	}
	return span
}
