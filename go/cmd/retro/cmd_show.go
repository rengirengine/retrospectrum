package main

import (
	"fmt"
	"strconv"
	"time"

	"retrospectrum/internal/chart"
	"retrospectrum/internal/config"
	"retrospectrum/internal/storage"
)

const showUsage = `usage: retro show TARGET [options]

The heavy line shows the target's median round-trip time. Darker shading
means more pings had similar times. The line color indicates packet loss.
Each digit below the time axis shows the maximum number of pings lost in one
round near that time. For longer windows, the chart uses archived averages.
Each digit then shows the highest nearby average loss per round, rounded up.

options:
  --last SPAN        window length (default 3h), such as 90m, 2d, 1w or 1y
  --since TIME       set the start time, overriding --last. Examples include today,
                     yesterday, 14:00, 2d (two days ago), 2024-12-05 or "2024-12-05 14:00"
  --until TIME       set the end time (default now) using the same formats as --since
  --width N          columns of the plot (by default, the value of COLUMNS
                     minus 16, or 72)
  --height N         approximate number of rows (default 12)
  --color MODE       auto (the default), always or never. The auto mode uses
                     colors on a terminal if NO_COLOR is not set.
  --config FILE

Use retro export --format json for the measurements of the chart.`

type showOptions struct {
	configurationPath string
	targetQuery       string
	windowStart       time.Time
	windowEnd         time.Time
	widthColumns      int
	heightRows        int
	colorMode         chart.ColorMode
}

func runShow(invocation *invocation, arguments []string) int {
	options, problem := parseShowOptions(invocation, arguments)
	if problem != nil {
		return printUsageProblem(invocation, showUsage, problem)
	}
	configuration, target, status := openTarget(invocation, options.configurationPath, options.targetQuery)
	if status != exitSuccess {
		return status
	}
	series, err := readSeries(configuration, target, options.windowStart, options.windowEnd, options.widthColumns)
	if err != nil {
		return printSeriesFailure(invocation, err)
	}
	step, inProgress := findStepInProgress(configuration.DataFilePath(target), series, options.windowStart, options.windowEnd)
	if inProgress {
		fmt.Fprintf(invocation.stdout, "The latest round for %s ran at %s. Its measurement interval ends at %s. "+
			"The chart will show this interval after the first round following its end. "+
			"Run `retro status` to see the latest rounds.\n",
			target.Identifier, localClock(step.latestRoundUnixSeconds), localClock(step.stepEndUnixSeconds))
		return exitSuccess
	}
	return printSmokeChart(invocation, configuration, target, series, options)
}

func parseShowOptions(invocation *invocation, arguments []string) (showOptions, *usageProblem) {
	flagSet := newFlagSet("show")
	configurationPath := addConfigurationFlag(invocation, flagSet)
	window := addTimeWindowFlags(flagSet, "3h")
	widthColumns := flagSet.Int("width", 0, "")
	heightRows := flagSet.Int("height", 12, "")
	colorModeName := flagSet.String("color", "auto", "")
	positionals, problem := parseFlags(flagSet, arguments)
	if problem != nil {
		return showOptions{}, problem
	}
	if len(positionals) != 1 {
		return showOptions{}, targetCountProblem(invocation, "show", *configurationPath)
	}
	colorMode, known := parseColorMode(*colorModeName)
	if !known {
		return showOptions{}, choiceProblem("--color", *colorModeName, []string{"auto", "always", "never"})
	}
	windowStart, windowEnd, err := window.resolve(time.Now())
	if err != nil {
		return showOptions{}, newUsageProblem("%v", err)
	}
	options := showOptions{
		configurationPath: *configurationPath,
		targetQuery:       positionals[0],
		windowStart:       windowStart,
		windowEnd:         windowEnd,
		widthColumns:      chartWidthColumns(invocation, *widthColumns),
		heightRows:        *heightRows,
		colorMode:         colorMode,
	}
	return options, nil
}

// chartWidthColumns returns the value of --width when it is given.
// Otherwise, it returns the width of the terminal (COLUMNS) minus 16
// columns. These columns are for the latency labels on the left of the plot
// and for the latest median on its right, such as "20.6 ms". It returns 72
// if COLUMNS is missing or at most 30.
func chartWidthColumns(invocation *invocation, widthFlag int) int {
	if widthFlag > 0 {
		return widthFlag
	}
	terminalColumns, err := strconv.Atoi(invocation.environment("COLUMNS"))
	if err == nil && terminalColumns > 30 {
		return terminalColumns - 16
	}
	return 72
}

// parseColorMode reads the value of --color, which is auto, always or
// never.
func parseColorMode(name string) (chart.ColorMode, bool) {
	switch name {
	case "auto":
		return chart.ColorAutomatic, true
	case "always":
		return chart.ColorAlways, true
	case "never":
		return chart.ColorNever, true
	}
	return chart.ColorAutomatic, false
}

// printSmokeChart draws the target's smoke chart in the terminal.
func printSmokeChart(invocation *invocation, configuration *config.Configuration, target *config.TargetSection,
	series *storage.Series, options showOptions) int {
	terminalOptions := chart.TerminalOptions{
		Title:            smokeChartTitle(target),
		Host:             target.Host,
		ProbeName:        target.ProbeName,
		ProbeStepSeconds: probeStepSeconds(configuration, target),
		Width:            options.widthColumns,
		Height:           options.heightRows,
		Color:            options.colorMode,
		OutputIsTerminal: isTerminal(invocation.stdout),
	}
	err := chart.RenderTerminal(invocation.stdout, series, terminalOptions)
	if err != nil {
		return printFailure(invocation, "%v", err)
	}
	return exitSuccess
}

// smokeChartTitle returns the title of a target's smoke chart, which is its
// identifier, such as "Internet.Cloudflare". The title follows the
// identifier after a comma if the target has a title other than its name.
func smokeChartTitle(target *config.TargetSection) string {
	if target.Title != target.Name {
		return target.Identifier + ", " + target.Title
	}
	return target.Identifier
}

// probeStepSeconds returns the interval between the rounds of the target's
// probe, or 0 when the configuration does not define the probe.
func probeStepSeconds(configuration *config.Configuration, target *config.TargetSection) int64 {
	probe, known := configuration.Probes[target.ProbeName]
	if !known {
		return 0
	}
	return int64(probe.StepSeconds)
}
