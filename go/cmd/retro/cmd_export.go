package main

import (
	"bytes"
	"encoding/csv"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"retrospectrum/internal/chart"
	"retrospectrum/internal/config"
)

const exportUsage = `usage: retro export TARGET [--format csv|json|svg] [options]

This command writes the measurements of a target over a time window as CSV
or JSON, or draws them as an SVG chart in the style of SmokePing. The rows
before the first round of a new target are left out.

options:
  --format FORMAT  csv (one row per round), json or svg (a SmokePing-style chart).
                   The extension of --output sets the format when --format is
                   not given.
  --last SPAN      window ending now (default 24h)
  --since TIME     window start instead of --last, such as yesterday, today,
                   14:00, 2d (two days ago), 2024-12-05 or "2024-12-05 14:00"
  --until TIME     window end (default now), in the formats of --since
  --output FILE    write to FILE instead of standard output
  --config FILE`

type exportOptions struct {
	configurationPath string
	targetQuery       string
	format            string
	outputPath        string
	windowStart       time.Time
	windowEnd         time.Time
}

func runExport(invocation *invocation, arguments []string) int {
	options, problem := parseExportOptions(invocation, arguments)
	if problem != nil {
		return printUsageProblem(invocation, exportUsage, problem)
	}
	configuration, target, status := openTarget(invocation, options.configurationPath, options.targetQuery)
	if status != exitSuccess {
		return status
	}
	series, err := readSeries(configuration, target, options.windowStart, options.windowEnd, 1000)
	if err != nil {
		return printSeriesFailure(invocation, err)
	}
	var document bytes.Buffer
	switch options.format {
	case "csv":
		err = writeCSV(&document, newSeriesDocument(target, series))
	case "json":
		err = writeIndentedJSON(&document, newSeriesDocument(target, series))
	case "svg":
		err = chart.RenderSVG(&document, series, svgChartOptions(configuration, target))
	default:
		panic("invariant: parseExportOptions accepts only the formats in exportFormats, but the format is " + options.format)
	}
	if err != nil {
		return printFailure(invocation, "%v", err)
	}
	return writeExportedDocument(invocation, options, document.Bytes(), len(series.RowEndUnixSeconds)-series.RowsBeforeData())
}

func parseExportOptions(invocation *invocation, arguments []string) (exportOptions, *usageProblem) {
	flagSet := newFlagSet("export")
	configurationPath := addConfigurationFlag(invocation, flagSet)
	window := addTimeWindowFlags(flagSet, "24h")
	format := flagSet.String("format", "", "")
	outputPath := flagSet.String("output", "", "")
	positionals, problem := parseFlags(flagSet, arguments)
	if problem != nil {
		return exportOptions{}, problem
	}
	if len(positionals) != 1 {
		return exportOptions{}, targetCountProblem(invocation, "export", *configurationPath)
	}
	exportFormat := *format
	if exportFormat == "" {
		exportFormat = formatOfFileName(*outputPath)
	}
	if exportFormat == "" {
		return exportOptions{}, newUsageProblem("export requires --format csv, json or svg, or an --output file whose name ends in .csv, .json or .svg")
	}
	if !slices.Contains(exportFormats, exportFormat) {
		return exportOptions{}, choiceProblem("--format", exportFormat, exportFormats)
	}
	windowStart, windowEnd, err := window.resolve(time.Now())
	if err != nil {
		return exportOptions{}, newUsageProblem("%v", err)
	}
	options := exportOptions{
		configurationPath: *configurationPath,
		targetQuery:       positionals[0],
		format:            exportFormat,
		outputPath:        *outputPath,
		windowStart:       windowStart,
		windowEnd:         windowEnd,
	}
	return options, nil
}

// exportFormats are the values of --format.
var exportFormats = []string{"csv", "json", "svg"}

// formatOfFileName returns the export format that the extension of the
// file name stands for, or an empty string for other extensions.
func formatOfFileName(fileName string) string {
	extension := strings.TrimPrefix(strings.ToLower(filepath.Ext(fileName)), ".")
	if slices.Contains(exportFormats, extension) {
		return extension
	}
	return ""
}

// svgChartOptions returns the options of an exported chart. Its title, host
// and probe are those of the terminal chart of retro show.
func svgChartOptions(configuration *config.Configuration, target *config.TargetSection) chart.SVGOptions {
	options := chart.SVGOptions{
		Title:            smokeChartTitle(target),
		Host:             target.Host,
		ProbeName:        target.ProbeName,
		ProbeStepSeconds: probeStepSeconds(configuration, target),
	}
	return options
}

// writeExportedDocument writes the document to --output, or to standard
// output when --output is not given.
func writeExportedDocument(invocation *invocation, options exportOptions, document []byte, roundCount int) int {
	if options.outputPath == "" {
		_, err := invocation.stdout.Write(document)
		if err != nil {
			return printFailure(invocation, "%v", err)
		}
		return exitSuccess
	}
	err := os.WriteFile(options.outputPath, document, 0o644)
	if err != nil {
		return printFailure(invocation, "%v", err)
	}
	fmt.Fprintf(invocation.stderr, "The file %s was written (%s, format %s).\n", options.outputPath, plural(roundCount, "round"), options.format)
	return exitSuccess
}

// writeCSV writes the rounds of the document as CSV, with a header and one
// row per round. Unknown values are empty cells.
func writeCSV(writer io.Writer, document seriesDocument) error {
	csvWriter := csv.NewWriter(writer)
	// The results of Write are not checked, because Error returns the error
	// of a failed Write after Flush.
	_ = csvWriter.Write(csvHeader(document.PingsPerRound))
	for _, round := range document.Rounds {
		_ = csvWriter.Write(csvRow(round))
	}
	csvWriter.Flush()
	return csvWriter.Error()
}

func csvHeader(pingsPerRound int) []string {
	header := []string{
		"end_time_unix_seconds",
		"end_time_iso8601",
		"median_round_trip_time_milliseconds",
		"packet_loss_percent",
		"lost_pings",
	}
	for pingNumber := 1; pingNumber <= pingsPerRound; pingNumber++ {
		header = append(header, fmt.Sprintf("ping_%d_milliseconds", pingNumber))
	}
	return header
}

func csvRow(round roundDocument) []string {
	row := []string{
		strconv.FormatInt(round.EndUnixSeconds, 10),
		round.EndTimeISO8601,
		csvNumber(round.MedianRoundTripTimeMilliseconds),
		csvNumber(round.PacketLossPercent),
		csvNumber(round.LostPings),
	}
	for _, roundTripTimeMilliseconds := range round.RoundTripTimesMilliseconds {
		row = append(row, csvNumber(roundTripTimeMilliseconds))
	}
	return row
}

// csvNumber formats value with the fewest digits that parse to the same
// number, or returns an empty cell when the value is unknown (nil).
func csvNumber(value *float64) string {
	if value == nil {
		return ""
	}
	return strconv.FormatFloat(*value, 'f', -1, 64)
}
