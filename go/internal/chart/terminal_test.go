package chart

import (
	"bytes"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

// terminalFigure is a terminal chart without colors, split into its parts.
type terminalFigure struct {
	// header contains the lines of the title and the subtitle.
	header []string
	// plotLines are the rows of the plot as they were written, top first,
	// and plot contains their cells, without the labels.
	plotLines []string
	plot      [][]rune
	// rowLines are the lines with a label column, which are the rows of the
	// plot, the times and the lost pings.
	rowLines []string
	// contentColumn is the column of the first plot column in a line.
	contentColumn int
	times         []rune
	lost          []rune
	// captionLines are the lines of the caption, and caption is their
	// words, joined by single spaces.
	captionLines []string
	caption      string
}

// parseTerminalFigure splits a terminal chart of width plot columns into
// its parts. The plot ends with the baseline, which starts with '─' or '┬'.
func parseTerminalFigure(t *testing.T, text string, width int) terminalFigure {
	t.Helper()
	lines := strings.Split(strings.TrimRight(text, "\n"), "\n")
	var figure terminalFigure
	index := 0
	for ; index < len(lines) && lines[index] != ""; index++ {
		figure.header = append(figure.header, lines[index])
	}
	baselineIndex := slices.IndexFunc(lines, func(line string) bool { return strings.ContainsAny(line, "─┬") })
	if baselineIndex < 0 || baselineIndex+1 >= len(lines) {
		t.Fatalf("chart without a baseline and times:\n%s", text)
	}
	figure.contentColumn = slices.IndexFunc([]rune(lines[baselineIndex]), func(r rune) bool { return r == '─' || r == '┬' })
	cells := func(line string) []rune {
		runes := []rune(line + strings.Repeat(" ", figure.contentColumn+width))
		return runes[figure.contentColumn : figure.contentColumn+width]
	}
	for _, line := range lines[index+1 : baselineIndex+1] {
		figure.plotLines = append(figure.plotLines, line)
		figure.plot = append(figure.plot, cells(line))
	}
	figure.times = cells(lines[baselineIndex+1])
	index = baselineIndex + 2
	if index < len(lines) && strings.HasPrefix(strings.TrimSpace(lines[index]), "lost") {
		figure.lost = cells(lines[index])
		index++
	}
	figure.rowLines = lines[len(figure.header)+1 : index]
	figure.captionLines = lines[index:]
	figure.caption = strings.Join(strings.Fields(strings.Join(figure.captionLines, " ")), " ")
	return figure
}

// plotColumn returns the cells of a plot column, top first.
func (figure terminalFigure) plotColumn(columnIndex int) []rune {
	var cells []rune
	for _, row := range figure.plot {
		cells = append(cells, row[columnIndex])
	}
	return cells
}

func TestTerminalChartShapes(t *testing.T) {
	var out bytes.Buffer
	options := TerminalOptions{
		Title:            "Internet.Cloudflare",
		Host:             "1.1.1.1",
		ProbeName:        "FPing",
		ProbeStepSeconds: 300,
		Width:            12,
		Height:           8,
		Color:            ColorNever,
		Location:         time.UTC,
	}
	if err := RenderTerminal(&out, syntheticSeries(), options); err != nil {
		t.Fatal(err)
	}
	text := out.String()
	figure := parseTerminalFigure(t, text, 12)
	subtitle := strings.Join(figure.header[1:], " ")
	if figure.header[0] != "Internet.Cloudflare" ||
		subtitle != "Round-trip times to 1.1.1.1 in ms, Tue Nov 14 2023 22:13 to 23:13 UTC" {
		t.Fatalf("header %q", figure.header)
	}
	// The chart has up to two rows more or fewer than the 8 requested rows.
	if len(figure.plot) < 6 || len(figure.plot) > 10 {
		t.Fatalf("%d plot rows:\n%s", len(figure.plot), text)
	}
	// Columns 5 (all pings lost) and 8 (no data) contain only the rules
	// and the baseline.
	for _, columnIndex := range []int{5, 8} {
		if cells := figure.plotColumn(columnIndex); strings.Trim(string(cells), " ┈─┬") != "" {
			t.Fatalf("column %d = %q, want an empty column", columnIndex, string(cells))
		}
	}
	low, high := slices.Index(figure.plotColumn(0), '━'), slices.Index(figure.plotColumn(11), '━')
	if low < 0 || high < 0 || high >= low {
		t.Fatalf("median of the slow rounds must be drawn higher: rows %d (15 ms) and %d (33 ms)\n%s", low, high, text)
	}
	if !strings.HasSuffix(figure.plotLines[high], "━ 33.0 ms") {
		t.Fatalf("the line of the latest median %q must end with its label", figure.plotLines[high])
	}
	if !strings.Contains(string(figure.times), "23:00") {
		t.Fatalf("times %q lack 23:00", string(figure.times))
	}
	if got := string(figure.lost); got != "     ×   333" {
		t.Fatalf("lost pings %q, want a cross for round 5 and 3 for rounds 9 to 11", got)
	}
	for _, want := range []string{
		"The line represents the median round-trip time. The recorded medians averaged 20.4 ms, with a standard deviation of 8.25 ms. " +
			"The minimum was 15.0 ms at 22:18 and the maximum was 33.0 ms at 23:03. The smoke around the line shows the spread of ping times. " +
			"Darker areas indicate more pings with similar times.",
		"Packet loss was 17.3%. Each digit below the time axis shows the maximum number of pings lost in a single round near that time (out of 10). " +
			"A cross marks the maximum loss count (10 out of 10). The probe sends 10 FPing pings every 5 minutes. The chart has data for 11 of 12 rounds.",
	} {
		if !strings.Contains(figure.caption, want) {
			t.Errorf("caption lacks %q:\n%s", want, figure.caption)
		}
	}
	if strings.Contains(strings.ToLower(figure.caption), "green") {
		t.Errorf("the caption of a chart without colors must not mention them:\n%s", figure.caption)
	}
	if strings.Contains(text, "·") {
		t.Fatalf("the chart must not contain middle dots:\n%s", text)
	}
	if strings.Contains(text, "\x1b[") {
		t.Fatal("ColorNever must not emit escape codes")
	}
}

// TestTerminalChartLayout checks that the labels of the plot rows, the
// times and the lost pings are right-aligned in one label column, and that
// the lines of the figure and of the caption stay within their widths.
func TestTerminalChartLayout(t *testing.T) {
	var out bytes.Buffer
	options := TerminalOptions{
		Title:            "Internet.Cloudflare",
		Host:             "1.1.1.1",
		ProbeName:        "FPing",
		ProbeStepSeconds: 300,
		Width:            72,
		Color:            ColorNever,
		Location:         time.UTC,
	}
	if err := RenderTerminal(&out, syntheticSeries(), options); err != nil {
		t.Fatal(err)
	}
	text := out.String()
	figure := parseTerminalFigure(t, text, 72)
	// The label column is as wide as "lost". The latest median, "33.0 ms",
	// follows the plot after a space.
	const contentColumn = 5
	const figureWidth = contentColumn + 72 + 1 + 7
	if figure.contentColumn != contentColumn {
		t.Fatalf("the plot starts in column %d, want %d:\n%s", figure.contentColumn, contentColumn, text)
	}
	labelPattern := regexp.MustCompile(`^ *([0-9.]+|lost)? $`)
	for _, line := range figure.rowLines {
		runes := []rune(line)
		if len(runes) > figureWidth || (len(runes) > contentColumn && !labelPattern.MatchString(string(runes[:contentColumn]))) {
			t.Errorf("line %q: want a right-aligned label and at most %d columns", line, figureWidth)
		}
	}
	for _, line := range append(slices.Clone(figure.header), figure.captionLines...) {
		if len([]rune(line)) > captionWidth || strings.HasPrefix(line, " ") {
			t.Errorf("line %q: want at most %d columns from the left edge", line, captionWidth)
		}
	}
}

func TestTerminalColorFollowsNoColorConvention(t *testing.T) {
	var colored, plain bytes.Buffer
	RenderTerminal(&colored, syntheticSeries(), TerminalOptions{Width: 12, Height: 6, Color: ColorAlways, Location: time.UTC})
	if !strings.Contains(colored.String(), "\x1b[32m") || !strings.Contains(colored.String(), "\x1b[0m") {
		t.Fatal("ColorAlways must color the loss-free median green")
	}
	words := strings.Fields(regexp.MustCompile("\x1b\\[[0-9;]*m").ReplaceAllString(colored.String(), ""))
	if !strings.Contains(strings.Join(words, " "), "Green indicates zero loss.") {
		t.Fatalf("the caption of a chart in color must explain the colors:\n%s", colored.String())
	}
	t.Setenv("NO_COLOR", "1")
	RenderTerminal(&plain, syntheticSeries(), TerminalOptions{Width: 12, Height: 6, Color: ColorAutomatic, Location: time.UTC, OutputIsTerminal: true})
	if strings.Contains(plain.String(), "\x1b[") {
		t.Fatal("NO_COLOR must win over automatic coloring")
	}
}

// TestCaptionNumbersStandOut checks that the words of a caption are gray,
// while its numbers are in the default color.
func TestCaptionNumbersStandOut(t *testing.T) {
	renderer := &terminalRenderer{useColor: true}
	got := renderer.paintCaptionLine("The minimum was 19.6 ms at 09:35.")
	want := "\x1b[90mThe minimum was \x1b[0m19.6 ms\x1b[90m at \x1b[0m09:35\x1b[90m.\x1b[0m"
	if got != want {
		t.Fatalf("paintCaptionLine() = %q, want %q", got, want)
	}
}
