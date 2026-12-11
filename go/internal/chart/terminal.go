package chart

import (
	"bufio"
	"fmt"
	"io"
	"math"
	"os"
	"strings"
	"unicode/utf8"

	"retrospectrum/internal/storage"
	"retrospectrum/internal/textfmt"
)

// The terminal chart is set like a figure in a printed report. A title in
// bold and a subtitle in gray stand above the plot. The plot is open, with
// faint rules at the latency ticks and a baseline at 0 ms, but without a
// frame. The latest median is written at the end of the line. A row of
// digits under the times counts the lost pings in their loss colors. The
// line uses the same colors.

// These are the ANSI codes of the parts of the chart. The rules, the labels
// and the smoke are gray, so that the line stands out.
const (
	ansiBold      = "1"
	ansiGray      = "90"
	ansiFaintGray = "2;90"
)

// These are the symbols of the plot. The median is a heavy line, while the
// rules and the baseline are light lines. Consecutive medians thus form a
// line, as in SmokePing's charts.
const (
	medianSymbol       = '━'
	ruleSymbol         = '┈'
	baselineSymbol     = '─'
	baselineTickSymbol = '┬'
)

// captionWidth is the width of the lines of the caption. Lines of about 70
// characters are easier to read than lines across a wide terminal.
const captionWidth = 72

// smokeShade is a shade of the smoke, with the largest share of a column's
// pings that it stands for.
type smokeShade struct {
	symbol       rune
	maximumShare float64
	// ansiColor is the color of the shade. The lightest shade is faint, so
	// that single slow pings do not draw the eye away from the median.
	ansiColor string
}

// smokeShades returns the shades of the smoke, from the lightest to the
// darkest.
func smokeShades() []smokeShade {
	return []smokeShade{
		{symbol: '░', maximumShare: 0.10, ansiColor: ansiFaintGray},
		{symbol: '▒', maximumShare: 0.25, ansiColor: ansiGray},
		{symbol: '▓', maximumShare: 0.50, ansiColor: ansiGray},
		{symbol: '█', maximumShare: 1, ansiColor: ansiGray},
	}
}

// terminalCell is one character of the plot or of a row under it.
type terminalCell struct {
	symbol rune
	// ansiColor is an ANSI color code. It is empty for the default color.
	ansiColor string
}

// terminalLabel is a text with its ANSI color code.
type terminalLabel struct {
	text      string
	ansiColor string
}

// terminalRenderer draws one terminal chart.
type terminalRenderer struct {
	writer   *bufio.Writer
	frame    plotFrame
	summary  windowSummary
	options  TerminalOptions
	useColor bool
	// width is the number of plot columns.
	width int
	// rowCount is the number of plot rows. Row 0 is the bottom row, whose
	// middle is at 0 ms.
	rowCount int
	// rowsPerTick is the number of rows from one latency tick to the next.
	rowsPerTick int
	// rowMilliseconds is the latency from the middle of one row to the
	// middle of the next.
	rowMilliseconds float64
	// labelWidth is the width of the label column on the left of the plot.
	labelWidth int
	columns    []columnData
	ticks      []timeTick
	marks      []lostPingMark
	// endRow and endLabel place the latest median after the end of the
	// line. The label is empty when the window does not have a median.
	endRow   int
	endLabel terminalLabel
}

// RenderTerminal draws a smoke chart with Unicode block shading. The darker
// a cell, the larger the share of the column's pings at its latency. The
// median of each column is a heavy line in the loss color of the column's
// worst round. A digit under the times gives the lost pings of that round.
// Columns without data stay blank.
func RenderTerminal(writer io.Writer, series *storage.Series, options TerminalOptions) error {
	renderer := newTerminalRenderer(writer, series, options)
	renderer.writeHeader()
	renderer.writePlot()
	renderer.writeTimeLabels()
	renderer.writeLostPings()
	renderer.writeCaption()
	return renderer.writer.Flush()
}

// newTerminalRenderer returns a renderer for the options, with defaults for
// the options that are not set. The renderer writes through a buffer, whose
// Flush at the end of RenderTerminal returns the first error of any write.
// The number of rows is a multiple of the rows between two latency ticks,
// plus one, so that each tick falls on the middle of a row.
func newTerminalRenderer(writer io.Writer, series *storage.Series, options TerminalOptions) *terminalRenderer {
	frame := newPlotFrame(series, options.Location, 4)
	width := sizeOrDefault(options.Width, 72)
	tickIntervals := max(1, len(frame.ticksMilliseconds)-1)
	requestedRows := sizeOrDefault(options.Height, 12)
	rowsPerTick := max(1, int(math.Round(float64(requestedRows-1)/float64(tickIntervals))))
	renderer := &terminalRenderer{
		writer:          bufio.NewWriter(writer),
		frame:           frame,
		summary:         newWindowSummary(frame),
		options:         options,
		useColor:        usesColor(options),
		width:           width,
		rowCount:        tickIntervals*rowsPerTick + 1,
		rowsPerTick:     rowsPerTick,
		rowMilliseconds: frame.tickIntervalMilliseconds / float64(rowsPerTick),
		columns:         bucketIntoColumns(series, width),
		ticks:           timeTicks(frame.startTime, frame.endTime, width),
	}
	renderer.marks = lostPingMarks(renderer.columns, series.PingsPerRound)
	renderer.endRow, renderer.endLabel = renderer.latestMedian()
	renderer.labelWidth = renderer.widestLabel()
	return renderer
}

// usesColor returns true if the chart is drawn in color, as specified for
// the values of ColorMode.
func usesColor(options TerminalOptions) bool {
	switch options.Color {
	case ColorAlways:
		return true
	case ColorAutomatic:
		return options.OutputIsTerminal && os.Getenv("NO_COLOR") == ""
	}
	return false
}

// widestLabel returns the width of the widest label of the label column.
func (renderer *terminalRenderer) widestLabel() int {
	widest := 0
	if hasMarks(renderer.marks) {
		widest = utf8.RuneCountInString("lost")
	}
	for row := 0; row < renderer.rowCount; row += renderer.rowsPerTick {
		widest = max(widest, utf8.RuneCountInString(renderer.latencyLabel(row)))
	}
	return widest
}

// figureWidth returns the width of the widest line of the plot, from the
// label column to the label of the latest median.
func (renderer *terminalRenderer) figureWidth() int {
	width := renderer.labelWidth + 1 + renderer.width
	if renderer.endLabel.text != "" {
		width += 1 + utf8.RuneCountInString(renderer.endLabel.text)
	}
	return width
}

// ---------------------------------------------------------------- lines

// paint colors text with an ANSI code when the chart is in color and
// neither the text nor the code is empty.
func (renderer *terminalRenderer) paint(text string, ansiCode string) string {
	if !renderer.useColor || ansiCode == "" || text == "" {
		return text
	}
	return "\x1b[" + ansiCode + "m" + text + "\x1b[0m"
}

// paintCells joins the symbols of cells, with one color code for each run
// of cells in the same color.
func (renderer *terminalRenderer) paintCells(cells []terminalCell) string {
	var builder strings.Builder
	runStart := 0
	for index := 1; index <= len(cells); index++ {
		if index < len(cells) && cells[index].ansiColor == cells[runStart].ansiColor {
			continue
		}
		var run strings.Builder
		for _, cell := range cells[runStart:index] {
			run.WriteRune(cell.symbol)
		}
		builder.WriteString(renderer.paint(run.String(), cells[runStart].ansiColor))
		runStart = index
	}
	return builder.String()
}

// writeLine writes a line that consists of a label, right-aligned in the
// label column, a space and the content. The content starts in the column
// of the first plot column. The line does not end with spaces.
func (renderer *terminalRenderer) writeLine(label string, content string) {
	padding := strings.Repeat(" ", max(0, renderer.labelWidth-utf8.RuneCountInString(label)))
	line := padding + renderer.paint(label, ansiGray) + " " + content
	fmt.Fprintln(renderer.writer, strings.TrimRight(line, " "))
}

// writeText writes text from the left edge of the chart, wrapped at width,
// in an ANSI color.
func (renderer *terminalRenderer) writeText(text string, width int, ansiCode string) {
	for _, line := range textfmt.Wrap(text, width) {
		fmt.Fprintln(renderer.writer, renderer.paint(line, ansiCode))
	}
}

// ---------------------------------------------------------------- header

// writeHeader writes the title in bold and the subtitle in gray under it,
// such as "Round-trip times to 8.8.8.8 in ms, Fri Dec 4 18:20 to Sat Dec 5
// 18:20 UTC".
func (renderer *terminalRenderer) writeHeader() {
	if renderer.options.Title != "" {
		renderer.writeText(renderer.options.Title, renderer.figureWidth(), ansiBold)
	}
	for _, line := range wrapCaption([]string{describeSubtitle(renderer.options.Host, renderer.frame)}, renderer.figureWidth()) {
		fmt.Fprintln(renderer.writer, renderer.paint(line, ansiGray))
	}
	fmt.Fprintln(renderer.writer)
}

// ---------------------------------------------------------------- plot

// writePlot writes the rows of the plot, top first, with the latency labels
// on their left. The latest median is written after the end of its row.
func (renderer *terminalRenderer) writePlot() {
	grid := renderer.plotGrid()
	for row := renderer.rowCount - 1; row >= 0; row-- {
		label := ""
		if row%renderer.rowsPerTick == 0 {
			label = renderer.latencyLabel(row)
		}
		content := renderer.paintCells(grid[row])
		if row == renderer.endRow && renderer.endLabel.text != "" {
			content += " " + renderer.paint(renderer.endLabel.text, renderer.endLabel.ansiColor)
		}
		renderer.writeLine(label, content)
	}
}

// latencyLabel returns the label of a row, such as "20" or "7.5".
func (renderer *terminalRenderer) latencyLabel(row int) string {
	return renderer.frame.latencyLabel(float64(row) * renderer.rowMilliseconds)
}

// rowOf returns the plot row whose middle is nearest to a latency, counted
// from the bottom. Latencies above the top are in the top row.
func (renderer *terminalRenderer) rowOf(milliseconds float64) int {
	row := int(math.Round(milliseconds / renderer.rowMilliseconds))
	return max(0, min(renderer.rowCount-1, row))
}

// plotGrid returns the cells of the plot, with the row counted from the
// bottom as the first index. The rules and the baseline are drawn first.
// The smoke and the medians are drawn over them.
func (renderer *terminalRenderer) plotGrid() [][]terminalCell {
	grid := make([][]terminalCell, renderer.rowCount)
	for row := range grid {
		grid[row] = renderer.emptyRow(row)
	}
	pingsPerRound := renderer.frame.series.PingsPerRound
	for columnIndex, column := range renderer.columns {
		if len(column.pingsMilliseconds) == 0 {
			continue
		}
		renderer.shadeColumn(grid, columnIndex, column)
		medianMilliseconds := column.averageMedianMilliseconds()
		if !math.IsNaN(medianMilliseconds) {
			medianColor := lossColor(column.worstLostPings(), pingsPerRound)
			grid[renderer.rowOf(medianMilliseconds)][columnIndex] = terminalCell{symbol: medianSymbol, ansiColor: medianColor.ansi}
		}
	}
	return grid
}

// emptyRow returns a row of the plot without data. Row 0 is the baseline,
// with a tick at each time tick. The other rows of latency ticks have a
// faint rule, and the rows between them are blank.
func (renderer *terminalRenderer) emptyRow(row int) []terminalCell {
	cells := make([]terminalCell, renderer.width)
	cell := terminalCell{symbol: ' '}
	switch {
	case row == 0:
		cell = terminalCell{symbol: baselineSymbol, ansiColor: ansiGray}
	case row%renderer.rowsPerTick == 0:
		cell = terminalCell{symbol: ruleSymbol, ansiColor: ansiFaintGray}
	}
	for columnIndex := range cells {
		cells[columnIndex] = cell
	}
	if row == 0 {
		for _, tick := range renderer.ticks {
			cells[tick.column] = terminalCell{symbol: baselineTickSymbol, ansiColor: ansiGray}
		}
	}
	return cells
}

// shadeColumn shades each row of a column by the share of the column's
// pings at the row's latency. The larger the share, the darker the shade.
func (renderer *terminalRenderer) shadeColumn(grid [][]terminalCell, columnIndex int, column columnData) {
	pingsPerRow := make([]int, renderer.rowCount)
	for _, milliseconds := range column.pingsMilliseconds {
		pingsPerRow[renderer.rowOf(milliseconds)]++
	}
	for row, pingCount := range pingsPerRow {
		if pingCount == 0 {
			continue
		}
		share := float64(pingCount) / float64(len(column.pingsMilliseconds))
		shade := shadeForShare(share)
		grid[row][columnIndex] = terminalCell{symbol: shade.symbol, ansiColor: shade.ansiColor}
	}
}

// shadeForShare returns the shade for a share of a column's pings.
func shadeForShare(share float64) smokeShade {
	shades := smokeShades()
	for _, shade := range shades {
		if share <= shade.maximumShare {
			return shade
		}
	}
	return shades[len(shades)-1]
}

// latestMedian returns the row and the label of the median of the last
// column with a median, which is written after the end of the line. The
// label is empty if the window does not have a median.
func (renderer *terminalRenderer) latestMedian() (int, terminalLabel) {
	pingsPerRound := renderer.frame.series.PingsPerRound
	for columnIndex := len(renderer.columns) - 1; columnIndex >= 0; columnIndex-- {
		column := renderer.columns[columnIndex]
		medianMilliseconds := column.averageMedianMilliseconds()
		if math.IsNaN(medianMilliseconds) {
			continue
		}
		label := terminalLabel{
			text:      millisecondsWithUnit(medianMilliseconds),
			ansiColor: lossColor(column.worstLostPings(), pingsPerRound).ansi,
		}
		return renderer.rowOf(medianMilliseconds), label
	}
	return -1, terminalLabel{}
}

// ---------------------------------------------------------------- under the plot

// writeTimeLabels writes the label of each time tick under the baseline,
// centered on its tick. A label is left out when it would be too close to
// the label before it. The labels of new days, months or years are written
// in the default color, while the other labels are gray.
func (renderer *terminalRenderer) writeTimeLabels() {
	cells := make([]terminalCell, renderer.width)
	for columnIndex := range cells {
		cells[columnIndex] = terminalCell{symbol: ' '}
	}
	previousEnd := -2
	for _, tick := range renderer.ticks {
		text := []rune(tick.label)
		start := max(0, min(renderer.width-len(text), tick.column-len(text)/2))
		if start < previousEnd+2 || len(text) > renderer.width {
			continue
		}
		ansiColor := ansiGray
		if tick.startsLongerUnit {
			ansiColor = ""
		}
		for index, symbol := range text {
			cells[start+index] = terminalCell{symbol: symbol, ansiColor: ansiColor}
		}
		previousEnd = start + len(text)
	}
	renderer.writeLine("", renderer.paintCells(cells))
}

// writeLostPings writes the row of lost pings under the times, with the
// mark of each column in its loss color. The row is left out when the
// rounds of the window did not lose pings.
func (renderer *terminalRenderer) writeLostPings() {
	if !hasMarks(renderer.marks) {
		return
	}
	cells := make([]terminalCell, renderer.width)
	for columnIndex, mark := range renderer.marks {
		cells[columnIndex] = terminalCell{symbol: ' '}
		if mark.text != "" {
			symbol, _ := utf8.DecodeRuneInString(mark.text)
			cells[columnIndex] = terminalCell{symbol: symbol, ansiColor: mark.color.ansi}
		}
	}
	renderer.writeLine("lost", renderer.paintCells(cells))
}

// writeCaption writes the caption under the chart in gray, with its numbers
// in the default color. The caption describes the line, the smoke and the
// lost pings, together with the statistics of the window and the probe.
func (renderer *terminalRenderer) writeCaption() {
	smoke := "The smoke around the line shows the spread of ping times. Darker areas indicate more pings with similar times."
	paragraphs := renderer.summary.captionParagraphs(smoke, renderer.marks, renderer.useColor,
		renderer.options.ProbeName, renderer.options.ProbeStepSeconds)
	for _, sentences := range paragraphs {
		fmt.Fprintln(renderer.writer)
		for _, line := range wrapCaption(sentences, min(captionWidth, renderer.figureWidth())) {
			fmt.Fprintln(renderer.writer, renderer.paintCaptionLine(line))
		}
	}
}

// paintCaptionLine paints a line of the caption gray, except for its
// numbers.
func (renderer *terminalRenderer) paintCaptionLine(line string) string {
	var builder strings.Builder
	position := 0
	for _, match := range numberPattern.FindAllStringIndex(line, -1) {
		builder.WriteString(renderer.paint(line[position:match[0]], ansiGray))
		builder.WriteString(line[match[0]:match[1]])
		position = match[1]
	}
	builder.WriteString(renderer.paint(line[position:], ansiGray))
	return builder.String()
}
