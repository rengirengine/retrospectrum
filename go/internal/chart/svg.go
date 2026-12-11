package chart

import (
	"bufio"
	"fmt"
	"html"
	"io"
	"math"
	"strings"

	"retrospectrum/internal/storage"
)

// The SVG chart is set like the terminal chart, as a figure with a title, a
// subtitle, an open plot, a row of lost pings and a caption.

// These constants are the margins around the plot of SVG charts, in pixels.
// The right margin holds the label of the latest median.
const (
	svgLeftMarginPixels  = 44
	svgRightMarginPixels = 64
	svgTopMarginPixels   = 62
)

// These constants place the rows under the plot, in pixels. The text of
// the caption is wrapped at svgCaptionCharacters characters.
const (
	svgTimeLabelsOffsetPixels = 18
	svgRowPixels              = 18
	svgLineHeightPixels       = 17
	svgCaptionCharacters      = 112
	svgCharacterPixels        = 6
	svgLostPingColumnPixels   = 10
)

// smokeGray returns SmokePing's gray for a band of smoke. The pings of a
// round are sorted. The band between the low-th fastest and the low-th
// slowest ping has the gray level of SmokePing's formula
// int(190/half*(half-low))+50, where half is pingsPerRound divided by 2.
// The bands become darker from the outside toward the median.
func smokeGray(low int, pingsPerRound int) string {
	half := float64(pingsPerRound) / 2
	level := int(190/half*(half-float64(low))) + 50
	return fmt.Sprintf("#%02x%02x%02x", level, level, level)
}

// svgRenderer draws one SVG chart.
type svgRenderer struct {
	writer     *bufio.Writer
	frame      plotFrame
	summary    windowSummary
	options    SVGOptions
	plotWidth  int
	plotHeight int
	// spanSeconds is the length of the window.
	spanSeconds float64
	// marks are the marks of lost pings, in columns of
	// svgLostPingColumnPixels.
	marks []lostPingMark
	// captionLines are the lines of the caption. An empty line separates
	// its paragraphs.
	captionLines []string
}

// RenderSVG writes a standalone SVG smoke chart in SmokePing's style.
func RenderSVG(writer io.Writer, series *storage.Series, options SVGOptions) error {
	renderer := newSVGRenderer(writer, series, options)
	renderer.writeHeader()
	renderer.writeLatencyGrid()
	renderer.writeSmokeBands()
	renderer.writeMedians()
	renderer.writeTimeAxis()
	renderer.writeLostPings()
	renderer.writeCaption()
	fmt.Fprintln(renderer.writer, "</svg>")
	return renderer.writer.Flush()
}

// newSVGRenderer returns a renderer for the options, with defaults for the
// options that are not set.
func newSVGRenderer(writer io.Writer, series *storage.Series, options SVGOptions) *svgRenderer {
	frame := newPlotFrame(series, options.Location, 5)
	renderer := &svgRenderer{
		writer:      bufio.NewWriter(writer),
		frame:       frame,
		summary:     newWindowSummary(frame),
		options:     options,
		plotWidth:   sizeOrDefault(options.Width, 800),
		plotHeight:  sizeOrDefault(options.Height, 240),
		spanSeconds: float64(series.EndUnixSeconds - series.StartUnixSeconds),
	}
	columnCount := max(1, renderer.plotWidth/svgLostPingColumnPixels)
	renderer.marks = lostPingMarks(bucketIntoColumns(series, columnCount), series.PingsPerRound)
	// The sentence about the smoke describes SmokePing's bands, which are
	// drawn instead of the shades of the terminal chart.
	smoke := "The gray bands show the spread of ping times in each round. The darkest bands are closest to the median."
	paragraphs := renderer.summary.captionParagraphs(smoke, renderer.marks, true, options.ProbeName, options.ProbeStepSeconds)
	for index, sentences := range paragraphs {
		if index > 0 {
			renderer.captionLines = append(renderer.captionLines, "")
		}
		renderer.captionLines = append(renderer.captionLines, wrapCaption(sentences, svgCaptionCharacters)...)
	}
	return renderer
}

// plotBottom returns the vertical pixel position of the baseline.
func (renderer *svgRenderer) plotBottom() int {
	return svgTopMarginPixels + renderer.plotHeight
}

// lostPingsY returns the vertical pixel position of the row of lost pings.
func (renderer *svgRenderer) lostPingsY() int {
	return renderer.plotBottom() + svgTimeLabelsOffsetPixels + svgRowPixels
}

// captionY returns the vertical pixel position of the first line of the
// caption. The caption follows the row of lost pings, or the time labels
// when that row is left out.
func (renderer *svgRenderer) captionY() int {
	y := renderer.plotBottom() + svgTimeLabelsOffsetPixels + svgRowPixels + 8
	if hasMarks(renderer.marks) {
		y += svgRowPixels
	}
	return y
}

// hasMarks returns true if a mark of lost pings is not empty.
func hasMarks(marks []lostPingMark) bool {
	for _, mark := range marks {
		if mark.text != "" {
			return true
		}
	}
	return false
}

// xOf returns the horizontal pixel position of a time.
func (renderer *svgRenderer) xOf(unixSeconds int64) float64 {
	fractionOfWindow := float64(unixSeconds-renderer.frame.series.StartUnixSeconds) / renderer.spanSeconds
	return float64(svgLeftMarginPixels) + fractionOfWindow*float64(renderer.plotWidth)
}

// yOf returns the vertical pixel position of a latency. Latencies above the
// top are drawn at the top.
func (renderer *svgRenderer) yOf(milliseconds float64) float64 {
	top := renderer.frame.topMilliseconds
	fractionOfTop := math.Min(milliseconds, top) / top
	return float64(svgTopMarginPixels) + float64(renderer.plotHeight)*(1-fractionOfTop)
}

// writeHeader writes the part of the document before the plot, from the
// opening svg element to the title and the subtitle.
func (renderer *svgRenderer) writeHeader() {
	totalWidth := svgLeftMarginPixels + renderer.plotWidth + svgRightMarginPixels
	totalHeight := renderer.captionY() + (len(renderer.captionLines)-1)*svgLineHeightPixels + 16
	fmt.Fprintf(renderer.writer,
		`<svg xmlns="http://www.w3.org/2000/svg" width="%d" height="%d" viewBox="0 0 %d %d">`+"\n",
		totalWidth, totalHeight, totalWidth, totalHeight)
	fmt.Fprint(renderer.writer,
		`<style>text{font-family:-apple-system,Helvetica,Arial,sans-serif;font-size:11px;fill:#333}`+
			`.title{font-size:15px;font-weight:600}.subtitle{font-size:12px;fill:#777}.quiet{fill:#888}`+
			`.day{font-weight:600}.caption{font-size:12px;fill:#777}.number{fill:#222}`+
			`.mark{font-size:10px;font-weight:600;text-anchor:middle}`+
			`.rule{stroke:#e4e4e4;stroke-width:1;stroke-dasharray:2 3}.baseline{stroke:#999;stroke-width:1}</style>`+"\n")
	fmt.Fprintf(renderer.writer, `<rect width="%d" height="%d" fill="#ffffff"/>`+"\n", totalWidth, totalHeight)
	fmt.Fprintf(renderer.writer, `<text class="title" x="%d" y="24">%s</text>`+"\n",
		svgLeftMarginPixels, html.EscapeString(renderer.options.Title))
	fmt.Fprintf(renderer.writer, `<text class="subtitle" x="%d" y="42">%s</text>`+"\n",
		svgLeftMarginPixels, html.EscapeString(strings.ReplaceAll(describeSubtitle(renderer.options.Host, renderer.frame), unitSeparator, " ")))
}

// writeLatencyGrid writes a latency label for each tick, a dashed rule at
// each tick above 0 ms and the baseline at 0 ms.
func (renderer *svgRenderer) writeLatencyGrid() {
	right := svgLeftMarginPixels + renderer.plotWidth
	for _, tick := range renderer.frame.ticksMilliseconds {
		class := "rule"
		if tick == 0 {
			class = "baseline"
		}
		fmt.Fprintf(renderer.writer, `<line class="%s" x1="%d" x2="%d" y1="%.1f" y2="%.1f"/>`,
			class, svgLeftMarginPixels, right, renderer.yOf(tick), renderer.yOf(tick))
		fmt.Fprintf(renderer.writer, `<text class="quiet" x="%d" y="%.1f" text-anchor="end">%s</text>`+"\n",
			svgLeftMarginPixels-8, renderer.yOf(tick)+4, renderer.frame.latencyLabel(tick))
	}
}

// writeSmokeBands writes SmokePing's gray bands from the outermost pair of
// pings inward, so that the narrower bands are drawn over the wider bands
// around them. The first band is between the fastest and the slowest ping,
// the second between the second fastest and the second slowest, and so on.
func (renderer *svgRenderer) writeSmokeBands() {
	low := 1
	high := renderer.frame.series.PingsPerRound
	for high > low {
		renderer.writeSmokeBand(low, high)
		low++
		high--
	}
}

// writeSmokeBand writes the band between the low-th and the high-th fastest
// ping (1-based) of each round, in the gray of the band.
func (renderer *svgRenderer) writeSmokeBand(low int, high int) {
	series := renderer.frame.series
	gray := smokeGray(low, series.PingsPerRound)
	for rowIndex, rowEndUnixSeconds := range series.RowEndUnixSeconds {
		lowSeconds := series.PingColumnsSeconds[low-1][rowIndex]
		highSeconds := series.PingColumnsSeconds[high-1][rowIndex]
		if math.IsNaN(lowSeconds) || math.IsNaN(highSeconds) {
			continue
		}
		leftX := renderer.xOf(rowEndUnixSeconds - series.StepSeconds)
		rightX := renderer.xOf(rowEndUnixSeconds)
		topY := renderer.yOf(highSeconds * 1000)
		bottomY := renderer.yOf(lowSeconds * 1000)
		fmt.Fprintf(renderer.writer, `<rect class="smoke" x="%.1f" y="%.1f" width="%.1f" height="%.1f" fill="%s"/>`+"\n",
			leftX, topY, rightX-leftX, math.Max(bottomY-topY, 0.5), gray)
	}
}

// writeMedians writes the median of each round as a line in its loss color,
// and the latest median as a label on the right of the plot.
func (renderer *svgRenderer) writeMedians() {
	series := renderer.frame.series
	latestMedianMilliseconds := math.NaN()
	for rowIndex, rowEndUnixSeconds := range series.RowEndUnixSeconds {
		medianSeconds := series.MedianSeconds[rowIndex]
		if math.IsNaN(medianSeconds) {
			continue
		}
		leftX := renderer.xOf(rowEndUnixSeconds - series.StepSeconds)
		rightX := renderer.xOf(rowEndUnixSeconds)
		medianY := renderer.yOf(medianSeconds * 1000)
		fmt.Fprintf(renderer.writer,
			`<line class="median" x1="%.1f" x2="%.1f" y1="%.1f" y2="%.1f" stroke="%s" stroke-width="2"/>`+"\n",
			leftX, rightX, medianY, medianY, lossColor(series.LostPings[rowIndex], series.PingsPerRound).hex)
		latestMedianMilliseconds = medianSeconds * 1000
	}
	if !math.IsNaN(latestMedianMilliseconds) {
		fmt.Fprintf(renderer.writer, `<text x="%d" y="%.1f">%s</text>`+"\n",
			svgLeftMarginPixels+renderer.plotWidth+6, renderer.yOf(latestMedianMilliseconds)+4,
			millisecondsWithUnit(latestMedianMilliseconds))
	}
}

// writeTimeAxis writes a tick under the baseline and a label for each time
// tick. The ticks fall on round times, as in the terminal chart. The labels
// of new days, months or years are bold.
func (renderer *svgRenderer) writeTimeAxis() {
	bottom := renderer.plotBottom()
	ticks := timeTicks(renderer.frame.startTime, renderer.frame.endTime, renderer.plotWidth/svgCharacterPixels)
	for _, tick := range ticks {
		x := renderer.xOf(tick.moment.Unix())
		class := "quiet"
		if tick.startsLongerUnit {
			class = "day"
		}
		fmt.Fprintf(renderer.writer, `<line class="baseline" x1="%.1f" x2="%.1f" y1="%d" y2="%d"/>`,
			x, x, bottom, bottom+4)
		fmt.Fprintf(renderer.writer, `<text class="%s" x="%.1f" y="%d" text-anchor="middle">%s</text>`+"\n",
			class, x, bottom+svgTimeLabelsOffsetPixels, html.EscapeString(tick.label))
	}
}

// writeLostPings writes the row of lost pings under the time labels, with
// each mark in its loss color. The row is left out when the rounds of the
// window did not lose pings.
func (renderer *svgRenderer) writeLostPings() {
	if !hasMarks(renderer.marks) {
		return
	}
	y := renderer.lostPingsY()
	fmt.Fprintf(renderer.writer, `<text class="quiet" x="%d" y="%d" text-anchor="end">lost</text>`+"\n",
		svgLeftMarginPixels-8, y)
	columnPixels := float64(renderer.plotWidth) / float64(len(renderer.marks))
	for columnIndex, mark := range renderer.marks {
		if mark.text == "" {
			continue
		}
		x := float64(svgLeftMarginPixels) + (float64(columnIndex)+0.5)*columnPixels
		fmt.Fprintf(renderer.writer, `<text class="mark" x="%.1f" y="%d" fill="%s" style="fill:%s">%s</text>`,
			x, y, mark.color.hex, mark.color.hex, html.EscapeString(mark.text))
	}
	fmt.Fprintln(renderer.writer)
}

// writeCaption writes the lines of the caption in gray, with its numbers in
// a darker gray.
func (renderer *svgRenderer) writeCaption() {
	y := renderer.captionY()
	for _, line := range renderer.captionLines {
		fmt.Fprintf(renderer.writer, `<text class="caption" x="%d" y="%d">`, svgLeftMarginPixels, y)
		position := 0
		for _, match := range numberPattern.FindAllStringIndex(line, -1) {
			fmt.Fprintf(renderer.writer, `%s<tspan class="number">%s</tspan>`,
				html.EscapeString(line[position:match[0]]), html.EscapeString(line[match[0]:match[1]]))
			position = match[1]
		}
		fmt.Fprintf(renderer.writer, "%s</text>\n", html.EscapeString(line[position:]))
		y += svgLineHeightPixels
	}
}
