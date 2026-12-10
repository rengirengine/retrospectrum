// Package storage stores the measurements of each target in a round-robin
// database file of its own, with the layout of SmokePing. The data sources
// are uptime, loss, median and ping1 to pingN, all of type GAUGE with a
// heartbeat of twice the step. The archives are those of the configuration.
package storage

import (
	"errors"
	"fmt"
	"math"
	"os"
	"slices"

	"retrospectrum/internal/config"
	"retrospectrum/internal/jsonnumber"
	"retrospectrum/internal/measure"
	"retrospectrum/internal/nanstats"
	"retrospectrum/internal/rrd"
)

// Layout contains the settings on which the format of the file of a target
// depends.
type Layout struct {
	StepSeconds   int64
	PingsPerRound int
	Archives      []config.Archive
}

// LayoutForProbe returns the layout of the files of the targets of a probe.
func LayoutForProbe(probe *config.ProbeInstance, database config.Database) Layout {
	layout := Layout{
		StepSeconds:   int64(probe.StepSeconds),
		PingsPerRound: probe.PingsPerRound,
		Archives:      database.Archives,
	}
	return layout
}

// Definition returns the rrd.Definition of a new file with this layout that
// starts at startUnixSeconds.
func (layout Layout) Definition(startUnixSeconds int64) (rrd.Definition, error) {
	heartbeatSeconds := 2 * layout.StepSeconds
	definition := rrd.Definition{StepSeconds: layout.StepSeconds, StartUnixSeconds: startUnixSeconds}
	for _, name := range measure.DataSourceNames(layout.PingsPerRound) {
		// All values are at least 0 and do not have a maximum. The exceptions
		// are uptime and loss. Uptime does not have a minimum either. Loss is
		// at most the number of pings of a round.
		dataSource := rrd.DataSource{
			Name:             name,
			HeartbeatSeconds: heartbeatSeconds,
			Minimum:          0,
			Maximum:          math.NaN(),
		}
		switch name {
		case "uptime":
			dataSource.Minimum = math.NaN()
		case "loss":
			dataSource.Maximum = float64(layout.PingsPerRound)
		}
		definition.DataSources = append(definition.DataSources, dataSource)
	}
	for _, archive := range layout.Archives {
		consolidationFunction, err := rrd.ParseConsolidationFunction(archive.ConsolidationFunction)
		if err != nil {
			return rrd.Definition{}, err
		}
		roundRobinArchive := rrd.Archive{
			ConsolidationFunction: consolidationFunction,
			XFilesFactor:          archive.XFilesFactor,
			StepsPerRow:           archive.StepsPerRow,
			Rows:                  archive.Rows,
		}
		definition.Archives = append(definition.Archives, roundRobinArchive)
	}
	return definition, nil
}

// EnsureDataFile creates the file if it does not exist yet, and otherwise
// checks that it matches the layout. It returns true if it created the file.
//
// firstRoundTimestampUnixSeconds is the timestamp of the round that is about
// to be recorded. It can differ from the time when the file is created. New
// files start at the last step boundary strictly before that timestamp. The
// first round is then stored in the step in which it was measured. A file
// that started at the time of the round would leave the part of the step
// before the round unknown. The round would be lost under the rules of
// rrdtool if that part were more than half of the step. SmokePing uses the
// same rules. Rounds that end exactly on a boundary are stored in the step
// that ends there.
func EnsureDataFile(path string, layout Layout, firstRoundTimestampUnixSeconds int64) (bool, error) {
	header, err := rrd.ReadHeader(path)
	if errors.Is(err, os.ErrNotExist) {
		err = createDataFile(path, layout, firstRoundTimestampUnixSeconds)
		if err != nil {
			return false, err
		}
		return true, nil
	}
	if err != nil {
		return false, err
	}
	err = checkDataFileLayout(path, header, layout)
	if err != nil {
		return false, err
	}
	return false, nil
}

// createDataFile creates the file of a target, starting at the last step
// boundary strictly before its first round.
func createDataFile(path string, layout Layout, firstRoundTimestampUnixSeconds int64) error {
	startUnixSeconds := floorToStep(firstRoundTimestampUnixSeconds-1, layout.StepSeconds)
	definition, err := layout.Definition(startUnixSeconds)
	if err != nil {
		return err
	}
	return rrd.Create(path, definition)
}

// floorToStep returns the last multiple of stepSeconds at or before
// unixSeconds, including for negative values of unixSeconds.
func floorToStep(unixSeconds int64, stepSeconds int64) int64 {
	secondsPastBoundary := ((unixSeconds % stepSeconds) + stepSeconds) % stepSeconds
	return unixSeconds - secondsPastBoundary
}

// checkDataFileLayout returns an error when the step or the data sources of
// an existing file differ from those of the layout. It never changes the
// file.
func checkDataFileLayout(path string, header rrd.Header, layout Layout) error {
	names := make([]string, 0, len(header.DataSources))
	for _, dataSource := range header.DataSources {
		names = append(names, dataSource.Name)
	}
	hasLayoutDataSources := slices.Equal(names, measure.DataSourceNames(layout.PingsPerRound))
	filePingsPerRound := len(header.DataSources) - measure.FirstPingDataSourceIndex
	switch {
	case header.StepSeconds != layout.StepSeconds:
		return fmt.Errorf("%s was created with a %d-second step, but a %d-second step is now configured. "+
			"One file cannot contain both. Move the file elsewhere to start a new history (it was not changed)",
			path, header.StepSeconds, layout.StepSeconds)
	case !hasLayoutDataSources && filePingsPerRound >= 1:
		return fmt.Errorf("%s was created for %d-ping rounds, but %d-ping rounds are now configured. "+
			"One file cannot contain both. Move the file elsewhere to start a new history (it was not changed)",
			path, filePingsPerRound, layout.PingsPerRound)
	case !hasLayoutDataSources:
		return fmt.Errorf("%s does not have SmokePing's data sources (uptime, loss, median and ping1 to pingN)", path)
	}
	return nil
}

// RecordRound stores the round-trip times of one round (in seconds, NaN for
// lost pings) at timestampUnixSeconds and returns the summary that it
// stored.
func RecordRound(path string, timestampUnixSeconds int64, roundTripTimesSeconds []float64,
	pingsPerRound int) (measure.Summary, error) {
	summary := measure.Summarize(roundTripTimesSeconds, pingsPerRound)
	err := rrd.Update(path, timestampUnixSeconds, summary.DataSourceValues())
	if errors.Is(err, rrd.ErrUpdateNotAfterLastUpdate) {
		return summary, fmt.Errorf("%s already has a round at or after %d (did the system clock move backward?): %w",
			path, timestampUnixSeconds, err)
	}
	return summary, err
}

// Series contains the consolidated (AVERAGE) measurements of a target over a
// window.
type Series struct {
	StartUnixSeconds int64
	EndUnixSeconds   int64
	// StepSeconds is the resolution of the archive that was read.
	StepSeconds int64
	// RowEndUnixSeconds contains the end times of the rows. Row index covers
	// the StepSeconds before RowEndUnixSeconds[index], including the end and
	// excluding the start.
	RowEndUnixSeconds []int64
	// MedianSeconds contains the median round-trip times of the rows, or NaN
	// where a median is unknown.
	MedianSeconds []float64
	// LostPings contains the numbers of lost pings per round of the rows, or
	// NaN where a number is unknown.
	LostPings []float64
	// PingColumnsSeconds contains one column for each ping of a round, with
	// one round-trip time per row, or NaN where it is unknown.
	PingColumnsSeconds [][]float64
	PingsPerRound      int
	// DataStartUnixSeconds is the start of the earliest step with data in
	// the file, estimated from the archives of the file. It is 0 when the
	// start is unknown, such as when the data is older than all archives or
	// when the file does not contain data. Rows that end at or before this
	// time precede the first round of the target. They are unknown because
	// the target was not measured yet.
	DataStartUnixSeconds int64
}

// RowsBeforeData returns the number of rows at the start of the series
// that end before the first round of the target.
func (series *Series) RowsBeforeData() int {
	count := 0
	for _, rowEndUnixSeconds := range series.RowEndUnixSeconds {
		if rowEndUnixSeconds > series.DataStartUnixSeconds {
			break
		}
		count++
	}
	return count
}

// ReadSeries reads the window from startUnixSeconds to endUnixSeconds at
// approximately resolutionSeconds per row. The series contains the rows of
// the archive that end within the window.
func ReadSeries(path string, startUnixSeconds, endUnixSeconds, resolutionSeconds int64) (*Series, error) {
	fetched, err := rrd.Fetch(path, rrd.Average, startUnixSeconds, endUnixSeconds, resolutionSeconds)
	if err != nil {
		return nil, err
	}
	pingsPerRound := len(fetched.DataSourceNames) - measure.FirstPingDataSourceIndex
	hasSmokePingDataSources := pingsPerRound >= 1 &&
		fetched.DataSourceNames[measure.LossDataSourceIndex] == "loss" &&
		fetched.DataSourceNames[measure.MedianDataSourceIndex] == "median"
	if !hasSmokePingDataSources {
		return nil, fmt.Errorf("%s does not have SmokePing's data sources", path)
	}
	// rrd.Fetch rounds an end that is not on a step boundary up to the next
	// boundary. Rows that end after the requested end belong to a step that
	// is still in progress. They are removed. Otherwise, they would count as
	// missing rounds.
	rows := fetched.Rows
	for len(rows) > 0 && fetched.StartUnixSeconds+int64(len(rows))*fetched.StepSeconds > endUnixSeconds {
		rows = rows[:len(rows)-1]
	}
	series := &Series{
		StartUnixSeconds:   fetched.StartUnixSeconds,
		EndUnixSeconds:     fetched.StartUnixSeconds + int64(len(rows))*fetched.StepSeconds,
		StepSeconds:        fetched.StepSeconds,
		MedianSeconds:      make([]float64, len(rows)),
		LostPings:          make([]float64, len(rows)),
		PingColumnsSeconds: make([][]float64, pingsPerRound),
		PingsPerRound:      pingsPerRound,
	}
	for pingIndex := range series.PingColumnsSeconds {
		series.PingColumnsSeconds[pingIndex] = make([]float64, len(rows))
	}
	series.DataStartUnixSeconds, err = dataStartUnixSeconds(path)
	if err != nil {
		return nil, err
	}
	for rowIndex, row := range rows {
		rowEndUnixSeconds := fetched.StartUnixSeconds + int64(rowIndex+1)*fetched.StepSeconds
		series.RowEndUnixSeconds = append(series.RowEndUnixSeconds, rowEndUnixSeconds)
		series.LostPings[rowIndex] = row[measure.LossDataSourceIndex]
		series.MedianSeconds[rowIndex] = row[measure.MedianDataSourceIndex]
		for pingIndex := 0; pingIndex < pingsPerRound; pingIndex++ {
			series.PingColumnsSeconds[pingIndex][rowIndex] = row[measure.FirstPingDataSourceIndex+pingIndex]
		}
	}
	return series, nil
}

// dataStartUnixSeconds returns the start of the earliest step with data in
// the file at path, estimated from its AVERAGE archives. It returns 0 when
// the start is unknown.
//
// The start of the first row with data of an AVERAGE archive is a bound
// for the start of the data when rows without data precede it in that
// archive. The bound is valid only if the archives do not contain data
// that ends at or before it. Otherwise, the rows before it were an
// interruption of the measurements. The finest valid bound is the largest
// one. Coarser archives give less precise bounds, because their rows are
// longer.
func dataStartUnixSeconds(path string) (int64, error) {
	header, err := rrd.ReadHeader(path)
	if err != nil {
		return 0, err
	}
	var bounds []int64
	earliestDataEndUnixSeconds := int64(math.MaxInt64)
	for _, archive := range header.Archives {
		if archive.ConsolidationFunction != rrd.Average {
			continue
		}
		rowSeconds := header.StepSeconds * int64(archive.StepsPerRow)
		lastRowEndUnixSeconds := floorToStep(header.LastUpdateUnixSeconds, rowSeconds)
		firstRowStartUnixSeconds := lastRowEndUnixSeconds - int64(archive.Rows)*rowSeconds
		fetched, err := rrd.Fetch(path, rrd.Average, firstRowStartUnixSeconds, lastRowEndUnixSeconds, rowSeconds)
		if err != nil {
			return 0, err
		}
		for rowIndex, row := range fetched.Rows {
			if math.IsNaN(row[measure.LossDataSourceIndex]) {
				continue
			}
			rowEndUnixSeconds := fetched.StartUnixSeconds + int64(rowIndex+1)*fetched.StepSeconds
			earliestDataEndUnixSeconds = min(earliestDataEndUnixSeconds, rowEndUnixSeconds)
			if rowIndex > 0 {
				bounds = append(bounds, rowEndUnixSeconds-fetched.StepSeconds)
			}
			break
		}
	}
	dataStart := int64(0)
	for _, bound := range bounds {
		if bound < earliestDataEndUnixSeconds {
			dataStart = max(dataStart, bound)
		}
	}
	return dataStart, nil
}

// LatestRoundUnixSeconds returns the time of the latest round in the data
// file at path.
func LatestRoundUnixSeconds(path string) (int64, error) {
	header, err := rrd.ReadHeader(path)
	if err != nil {
		return 0, err
	}
	return header.LastUpdateUnixSeconds, nil
}

// SeriesSummary is a summary of a series for reports.
type SeriesSummary struct {
	// RoundsInWindow is the number of rows in the series after the first
	// round of the target.
	RoundsInWindow int
	// MedianRoundTripTimeMilliseconds is the summary of the medians of the
	// rows.
	MedianRoundTripTimeMilliseconds nanstats.Summary
	// PacketLossPercent is the summary of the loss of the rows.
	PacketLossPercent nanstats.Summary
}

// SummarizeSeries summarizes a series in milliseconds and percent.
func SummarizeSeries(series *Series) SeriesSummary {
	mediansMilliseconds := make([]float64, len(series.MedianSeconds))
	for rowIndex, medianSeconds := range series.MedianSeconds {
		mediansMilliseconds[rowIndex] = medianSeconds * 1000
	}
	lossPercents := make([]float64, len(series.LostPings))
	for rowIndex, lostPings := range series.LostPings {
		lossPercents[rowIndex] = 100 * lostPings / float64(series.PingsPerRound)
	}
	summary := SeriesSummary{
		RoundsInWindow:                  len(series.RowEndUnixSeconds) - series.RowsBeforeData(),
		MedianRoundTripTimeMilliseconds: nanstats.Summarize(mediansMilliseconds),
		PacketLossPercent:               nanstats.Summarize(lossPercents),
	}
	return summary
}

// SeriesStatistics contains the statistics of a series as they are written
// in JSON documents, for the medians of the rounds in milliseconds and for
// their packet loss in percent. Values are null when the series does not
// contain known values to summarize.
type SeriesStatistics struct {
	MedianRoundTripTimeMillisecondsAverage           *float64 `json:"median_round_trip_time_milliseconds_average"`
	MedianRoundTripTimeMillisecondsMinimum           *float64 `json:"median_round_trip_time_milliseconds_minimum"`
	MedianRoundTripTimeMillisecondsMaximum           *float64 `json:"median_round_trip_time_milliseconds_maximum"`
	MedianRoundTripTimeMillisecondsStandardDeviation *float64 `json:"median_round_trip_time_milliseconds_standard_deviation"`
	PacketLossPercentAverage                         *float64 `json:"packet_loss_percent_average"`
	PacketLossPercentMaximum                         *float64 `json:"packet_loss_percent_maximum"`
}

// Statistics returns the statistics of the summary as they are written in
// JSON documents.
func (summary SeriesSummary) Statistics() SeriesStatistics {
	medians := summary.MedianRoundTripTimeMilliseconds
	losses := summary.PacketLossPercent
	statistics := SeriesStatistics{
		MedianRoundTripTimeMillisecondsAverage:           jsonnumber.NullWhenNotFinite(medians.Mean()),
		MedianRoundTripTimeMillisecondsMinimum:           jsonnumber.NullWhenNotFinite(medians.Minimum),
		MedianRoundTripTimeMillisecondsMaximum:           jsonnumber.NullWhenNotFinite(medians.Maximum),
		MedianRoundTripTimeMillisecondsStandardDeviation: jsonnumber.NullWhenNotFinite(medians.PopulationStandardDeviation()),
		PacketLossPercentAverage:                         jsonnumber.NullWhenNotFinite(losses.Mean()),
		PacketLossPercentMaximum:                         jsonnumber.NullWhenNotFinite(losses.Maximum),
	}
	return statistics
}
