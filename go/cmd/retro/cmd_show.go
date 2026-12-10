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

This command draws the target's smoke chart in the terminal. The shade of a
cell is the share of the period's pings at that latency. The median is drawn
as a heavy line. Its color depends on the packet loss. Each digit under the
times is the number of pings that the worst round near that time lost. Long
windows are read from an archive whose rows are averages of several rounds.
Their digits are the worst average per round, rounded up. A caption in
sentences takes the place of a legend.

options:
  --last SPAN        window ending now (default 3h), such as 90m, 2d, 1w or 1y
  --since TIME       window start instead of --last, such as yesterday, today,
                     14:00, 2d (two days ago), 2024-12-05 or "2024-12-05 14:00"
  --until TIME       window end (default now), in the formats of --since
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
		fmt.Fprintf(invocation.stdout, "%s does not have a completed step in this window yet. Its latest round ran at %s. That round is "+
			"in the step that ends at %s. The chart contains that step after the first round that follows this time "+
			"(run `retro status` to see the latest rounds).\n",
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
