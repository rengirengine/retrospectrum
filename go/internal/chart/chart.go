// Package chart draws SmokePing's smoke charts in the terminal and as SVG
// files. Columns of terminal charts are shaded by the density of their
// pings. The median of each column is drawn over the shading in its loss
// color. SVG charts, meant for reports and for sharing, have SmokePing's
// gray bands and median lines. A row of digits under both plots counts the
// lost pings. A caption in sentences takes the place of a legend.
package chart

import (
	"math"
	"slices"
	"strconv"
	"time"

	"retrospectrum/internal/storage"
)

// ColorMode is the setting for the ANSI colors of the terminal chart.
type ColorMode int

const (
	// ColorAutomatic, the zero value, means that the chart is in color only
	// when the output is a terminal and the environment variable NO_COLOR
	// (https://no-color.org) is not set.
	ColorAutomatic ColorMode = iota
	ColorAlways
	ColorNever
)

// TerminalOptions are the options of RenderTerminal.
type TerminalOptions struct {
	Title string
	// Host is the address in the subtitle, such as "8.8.8.8".
	Host string
	// ProbeName and ProbeStepSeconds describe the probe in the caption, as
	// in "The probe sends 20 ICMP pings every 5 minutes." The caption does
	// not describe the probe when either of them is not set.
	ProbeName        string
	ProbeStepSeconds int64
	// Width is the number of plot columns. The default is 72.
	Width int
	// Height is the approximate number of plot rows. The default is 12.
	// The chart can have up to two rows more or fewer, so that each latency
	// tick falls on a row. However, it has at least one row for each
	// latency tick.
	Height int
	Color  ColorMode
	// Location is the time zone of the labels. The default is the local
	// time zone.
	Location *time.Location
	// OutputIsTerminal is true when the chart is written to a terminal. It
	// is used only with ColorAutomatic.
	OutputIsTerminal bool
}

// SVGOptions are the options of RenderSVG.
type SVGOptions struct {
	Title string
	// Host is the address in the subtitle, such as "8.8.8.8".
	Host string
	// ProbeName and ProbeStepSeconds describe the probe in the caption, as
	// in TerminalOptions.
	ProbeName        string
	ProbeStepSeconds int64
	// Width is the width of the plot in pixels. The default is 800.
	Width int
	// Height is the height of the plot in pixels. The default is 240.
	Height   int
	Location *time.Location
}

// ---------------------------------------------------------------- frame

// plotFrame contains the parts that the terminal chart and the SVG chart
// share, which are the window in the time zone of the labels and the scale
// of the latency axis.
type plotFrame struct {
	series *storage.Series
	// location is the time zone of the labels.
	location *time.Location
	// startTime and endTime are the start and the end of the window, in the
	// time zone of the labels.
	startTime time.Time
	endTime   time.Time
	// topMilliseconds is the latency at the top of the plot.
	topMilliseconds float64
	// tickIntervalMilliseconds is the latency from one tick to the next.
	tickIntervalMilliseconds float64
	// ticksMilliseconds are the latencies of the ticks, from 0 to the top
	// of the plot.
	ticksMilliseconds []float64
}

// newPlotFrame returns the frame of a series, with about tickCount ticks
// above 0 on its latency axis. The labels are in the local time zone if
// location is nil.
func newPlotFrame(series *storage.Series, location *time.Location, tickCount int) plotFrame {
	if location == nil {
		location = time.Local
	}
	topMilliseconds, tickIntervalMilliseconds := niceScale(latencyScaleMilliseconds(series), tickCount)
	frame := plotFrame{
		series:                   series,
		location:                 location,
		startTime:                time.Unix(series.StartUnixSeconds, 0).In(location),
		endTime:                  time.Unix(series.EndUnixSeconds, 0).In(location),
		topMilliseconds:          topMilliseconds,
		tickIntervalMilliseconds: tickIntervalMilliseconds,
	}
	for tick := 0.0; tick <= topMilliseconds*(1+1e-9); tick += tickIntervalMilliseconds {
		frame.ticksMilliseconds = append(frame.ticksMilliseconds, tick)
	}
	return frame
}

// describeWindow returns the window as it is written above both charts, in
// the style of the date command, for example "Tue Dec 8 14:45 to Wed Dec 9
// 14:45 +03". The date is written once if the window starts and ends on the
// same day. The year is added if the window starts and ends in different
// years or does not end in the current year.
func (frame plotFrame) describeWindow() string {
	dateLayout := "Mon Jan 2 15:04"
	if frame.startTime.Year() != frame.endTime.Year() || frame.endTime.Year() != time.Now().Year() {
		dateLayout = "Mon Jan 2 2006 15:04"
	}
	startYear, startMonth, startDay := frame.startTime.Date()
	endYear, endMonth, endDay := frame.endTime.Date()
	endLayout := dateLayout
	if startYear == endYear && startMonth == endMonth && startDay == endDay {
		endLayout = "15:04"
	}
	return frame.startTime.Format(dateLayout) + " to " + frame.endTime.Format(endLayout) + " " +
		frame.endTime.Format("MST")
}

// sizeOrDefault returns the size from an option, or defaultSize when the
// option is 0 (not set) or negative.
func sizeOrDefault(size int, defaultSize int) int {
	if size <= 0 {
		return defaultSize
	}
	return size
}

// ---------------------------------------------------------------- scale

// niceScale computes a round upper bound and tick interval (1, 2, 2.5 or 5
// times a power of ten) for values up to maximum, with about tickCount
// intervals. It returns the upper bound, then the interval.
func niceScale(maximum float64, tickCount int) (float64, float64) {
	// The maximum is replaced by 1 when it is NaN, zero, negative or
	// infinite.
	hasUsableMaximum := maximum > 0 && !math.IsInf(maximum, 1)
	if !hasUsableMaximum {
		maximum = 1
	}
	roughInterval := maximum / float64(tickCount)
	magnitude := math.Pow(10, math.Floor(math.Log10(roughInterval)))
	interval := 0.0
	for _, step := range []float64{1, 2, 2.5, 5, 10} {
		if step*magnitude >= roughInterval*(1-1e-9) {
			interval = step * magnitude
			break
		}
	}
	top := math.Ceil(maximum/interval-1e-9) * interval
	return top, interval
}

// latencyScaleMilliseconds returns the latency that niceScale rounds up to
// the top of the y-axis. It is 1.2 times the 95th percentile of the stored
// pings and medians. Most pings would be drawn in the bottom rows if the
// slowest ping were at the top and a few pings were slow. Pings above the
// top are drawn at the top of the plot.
func latencyScaleMilliseconds(series *storage.Series) float64 {
	var allMilliseconds []float64
	for _, pingColumn := range series.PingColumnsSeconds {
		for _, roundTripTimeSeconds := range pingColumn {
			if !math.IsNaN(roundTripTimeSeconds) {
				allMilliseconds = append(allMilliseconds, roundTripTimeSeconds*1000)
			}
		}
	}
	for _, medianSeconds := range series.MedianSeconds {
		if !math.IsNaN(medianSeconds) {
			allMilliseconds = append(allMilliseconds, medianSeconds*1000)
		}
	}
	if len(allMilliseconds) == 0 {
		return 1
	}
	slices.Sort(allMilliseconds)
	percentile95Index := int(math.Ceil(0.95*float64(len(allMilliseconds)))) - 1
	return 1.2 * allMilliseconds[percentile95Index]
}

// latencyLabel returns the label of a latency on the latency axis, such as
// "20" or "7.5". All labels have the decimals that the interval between two
// ticks needs, so that their decimal points are aligned.
func (frame plotFrame) latencyLabel(milliseconds float64) string {
	decimals := 0
	for decimals < 3 {
		scaledInterval := frame.tickIntervalMilliseconds * math.Pow(10, float64(decimals))
		if math.Abs(scaledInterval-math.Round(scaledInterval)) < 1e-6 {
			break
		}
		decimals++
	}
	return strconv.FormatFloat(milliseconds, 'f', decimals, 64)
}

// ---------------------------------------------------------------- loss colors

// color is one of SmokePing's loss colors.
type color struct {
	// hex is SmokePing's color, for SVG charts.
	hex string
	// ansi is the code of the nearest ANSI foreground color, for terminals.
	ansi string
}

// lossBucket is one of SmokePing's loss colors together with the rounds
// drawn in it. These are the rounds with more lost pings than the previous
// bucket and at most lostPings lost pings.
type lossBucket struct {
	lostPings int
	color     color
}

// lossBuckets returns SmokePing's default loss colors, sorted by the number
// of lost pings. SmokePing writes the buckets as a Perl hash literal with
// the keys 0, 1, 2, 3, 4, half the pings per round (rounded down) and the
// pings per round minus one. Perl overwrites an earlier key with an equal
// later key in such a literal. colorsByLostPings is filled in the same
// order to obtain the same buckets.
func lossBuckets(pingsPerRound int) []lossBucket {
	colorsByLostPings := map[int]color{
		0: {hex: "#26ff00", ansi: "32"}, // green
		1: {hex: "#00b8ff", ansi: "36"}, // cyan
		2: {hex: "#0059ff", ansi: "34"}, // blue
		3: {hex: "#5e00ff", ansi: "94"}, // violet
		4: {hex: "#7e00ff", ansi: "35"}, // purple
	}
	colorsByLostPings[pingsPerRound/2] = color{hex: "#dd00ff", ansi: "95"} // magenta
	colorsByLostPings[pingsPerRound-1] = color{hex: "#ff0000", ansi: "31"} // red
	buckets := make([]lossBucket, 0, len(colorsByLostPings))
	for lostPings, bucketColor := range colorsByLostPings {
		buckets = append(buckets, lossBucket{lostPings: lostPings, color: bucketColor})
	}
	slices.SortFunc(buckets, func(bucket lossBucket, otherBucket lossBucket) int {
		return bucket.lostPings - otherBucket.lostPings
	})
	return buckets
}

// lossColor returns the color of a round with lostPings lost pings. It is
// the color of the first bucket with at least as many lost pings, or of the
// last bucket when there is none.
func lossColor(lostPings float64, pingsPerRound int) color {
	buckets := lossBuckets(pingsPerRound)
	for _, bucket := range buckets {
		if lostPings <= float64(bucket.lostPings) {
			return bucket.color
		}
	}
	return buckets[len(buckets)-1].color
}

// ---------------------------------------------------------------- columns

// columnData contains the measurements of the rounds in one column of a
// chart.
type columnData struct {
	pingsMilliseconds     []float64
	medianSumMilliseconds float64
	roundsWithMedian      int
	// highestLostPings is the highest number of lost pings of a round in
	// the column, and worstRowIndex is the index of that round in the
	// series. Both are valid when roundsWithKnownLoss is not 0.
	highestLostPings    float64
	worstRowIndex       int
	roundsWithKnownLoss int
}

// averageMedianMilliseconds returns the average of the medians in the
// column, or NaN when the column does not have a median.
func (column columnData) averageMedianMilliseconds() float64 {
	if column.roundsWithMedian == 0 {
		return math.NaN()
	}
	return column.medianSumMilliseconds / float64(column.roundsWithMedian)
}

// worstLostPings returns the highest number of lost pings of a round in
// the column, or NaN when the loss is unknown for all rounds of the column.
// The column is drawn in the loss color of this round, so that a single
// bad round is not hidden by the good rounds around it.
func (column columnData) worstLostPings() float64 {
	if column.roundsWithKnownLoss == 0 {
		return math.NaN()
	}
	return column.highestLostPings
}

// bucketIntoColumns assigns the rounds of the series to the columns of a
// chart. A round fills the columns whose middle it covers. Thus, a round
// that is longer than a column fills several columns, so that the chart
// does not have gaps between rounds. A shorter round belongs to the column
// that contains its own middle.
func bucketIntoColumns(series *storage.Series, columnCount int) []columnData {
	columns := make([]columnData, columnCount)
	columnSeconds := float64(series.EndUnixSeconds-series.StartUnixSeconds) / float64(columnCount)
	for rowIndex, rowEndUnixSeconds := range series.RowEndUnixSeconds {
		// The positions are counted in columns from the start of the window.
		startPosition := float64(rowEndUnixSeconds-series.StepSeconds-series.StartUnixSeconds) / columnSeconds
		endPosition := float64(rowEndUnixSeconds-series.StartUnixSeconds) / columnSeconds
		firstColumnIndex, lastColumnIndex := coveredColumns(startPosition, endPosition)
		for columnIndex := max(firstColumnIndex, 0); columnIndex <= min(lastColumnIndex, columnCount-1); columnIndex++ {
			columns[columnIndex].addRow(series, rowIndex)
		}
	}
	return columns
}

// coveredColumns returns the first and the last column of a round that
// starts at startPosition and ends at endPosition, both counted in columns.
// These are the columns whose middle is at or after the start and before
// the end. Both are the column that contains the middle of the round if the
// round does not cover the middle of a column.
func coveredColumns(startPosition float64, endPosition float64) (int, int) {
	firstColumnIndex := int(math.Ceil(startPosition - 0.5))
	lastColumnIndex := int(math.Ceil(endPosition-0.5)) - 1
	if lastColumnIndex < firstColumnIndex {
		middleColumnIndex := int(math.Floor((startPosition + endPosition) / 2))
		return middleColumnIndex, middleColumnIndex
	}
	return firstColumnIndex, lastColumnIndex
}

// addRow adds the measurements of a row of the series to the column.
func (column *columnData) addRow(series *storage.Series, rowIndex int) {
	medianSeconds := series.MedianSeconds[rowIndex]
	if !math.IsNaN(medianSeconds) {
		column.medianSumMilliseconds += medianSeconds * 1000
		column.roundsWithMedian++
	}
	lostPings := series.LostPings[rowIndex]
	if !math.IsNaN(lostPings) {
		if column.roundsWithKnownLoss == 0 || lostPings > column.highestLostPings {
			column.highestLostPings = lostPings
			column.worstRowIndex = rowIndex
		}
		column.roundsWithKnownLoss++
	}
	for _, pingColumn := range series.PingColumnsSeconds {
		roundTripTimeSeconds := pingColumn[rowIndex]
		if !math.IsNaN(roundTripTimeSeconds) {
			column.pingsMilliseconds = append(column.pingsMilliseconds, roundTripTimeSeconds*1000)
		}
	}
}
