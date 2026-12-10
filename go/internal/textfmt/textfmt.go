// Package textfmt formats text for terminals, such as tables with
// right-aligned numbers and round-trip times with a suitable number of
// digits.
package textfmt

import (
	"io"
	"math"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Column is one column of a Table.
type Column struct {
	Title string
	// AlignRight is true for numbers and false for words.
	AlignRight bool
}

// Table writes a header line and the rows. Each column is as wide as its
// widest cell. Widths are measured in runes. Therefore, "µs" counts as two
// characters instead of three bytes. Columns are two spaces apart. Lines do not end
// with spaces. Rows with fewer cells than columns are completed with empty
// cells.
func Table(writer io.Writer, columns []Column, rows [][]string) error {
	titles := make([]string, len(columns))
	for columnIndex, column := range columns {
		titles[columnIndex] = column.Title
	}
	lines := append([][]string{titles}, rows...)
	widths := make([]int, len(columns))
	for _, line := range lines {
		for columnIndex := range columns {
			widths[columnIndex] = max(widths[columnIndex], utf8.RuneCountInString(cell(line, columnIndex)))
		}
	}
	var lineBuilder strings.Builder
	for _, line := range lines {
		for columnIndex, column := range columns {
			if columnIndex > 0 {
				lineBuilder.WriteString("  ")
			}
			text := cell(line, columnIndex)
			padding := strings.Repeat(" ", widths[columnIndex]-utf8.RuneCountInString(text))
			if column.AlignRight {
				lineBuilder.WriteString(padding + text)
			} else {
				lineBuilder.WriteString(text + padding)
			}
		}
		trimmed := strings.TrimRight(lineBuilder.String(), " ")
		lineBuilder.Reset()
		_, err := io.WriteString(writer, trimmed+"\n")
		if err != nil {
			return err
		}
	}
	return nil
}

// cell returns the cell of row in the column at columnIndex, or an empty
// string when the row does not have a cell there.
func cell(row []string, columnIndex int) string {
	if columnIndex < len(row) {
		return row[columnIndex]
	}
	return ""
}

// Wrap breaks text into lines of at most width runes, at whitespace. Words
// longer than width are placed on lines of their own without being cut.
func Wrap(text string, width int) []string {
	var lines []string
	line := ""
	for _, word := range strings.Fields(text) {
		lengthWithWord := utf8.RuneCountInString(line) + 1 + utf8.RuneCountInString(word)
		if line != "" && lengthWithWord > width {
			lines = append(lines, line)
			line = ""
		}
		if line != "" {
			line += " "
		}
		line += word
	}
	if line != "" {
		lines = append(lines, line)
	}
	return lines
}

// millisecondsPrecision is the number of decimals for round-trip times
// below belowMilliseconds.
type millisecondsPrecision struct {
	belowMilliseconds float64
	decimals          int
}

// Milliseconds formats a round-trip time in milliseconds, with three
// decimals below 1 ms ("0.052"), two below 10 ms ("1.23") and one at 10 ms
// and above ("12.3"). This precision distinguishes LAN times without adding
// noise to the times of slow links.
func Milliseconds(value float64) string {
	precisions := []millisecondsPrecision{
		{belowMilliseconds: 1, decimals: 3},
		{belowMilliseconds: 10, decimals: 2},
	}
	for _, precision := range precisions {
		text := strconv.FormatFloat(value, 'f', precision.decimals, 64)
		// The precision depends on the value after rounding. 0.9996 becomes
		// "1.000" with three decimals. That value is not below 1 ms.
		// Therefore, it is written as "1.00". The error of ParseFloat is
		// ignored, because ParseFloat accepts every output of FormatFloat,
		// including NaN and the infinities.
		writtenValue, _ := strconv.ParseFloat(text, 64)
		if math.Abs(writtenValue) < precision.belowMilliseconds {
			return text
		}
	}
	return strconv.FormatFloat(value, 'f', 1, 64)
}

// Duration formats a span of time in its largest fitting unit, with at
// most one decimal, for example "1.5 minutes" or "3.5 days". Days are used
// only for spans of at least two days, because "24 hours" is easier to read
// than "1 day".
func Duration(seconds int64) string {
	number, unit := durationParts(seconds)
	if number != "1" {
		unit += "s"
	}
	return number + " " + unit
}

// DurationAdjective formats a span as an adjective, such as "5-minute" or
// "1-hour".
func DurationAdjective(seconds int64) string {
	number, unit := durationParts(seconds)
	return number + "-" + unit
}

// durationUnit is a unit that Duration uses for spans.
type durationUnit struct {
	name    string
	seconds int64
	// fromSeconds is the shortest span written in this unit.
	fromSeconds int64
}

// durationParts returns the number and the unit of a span, as Duration
// writes them.
func durationParts(seconds int64) (string, string) {
	units := []durationUnit{
		{name: "day", seconds: 86400, fromSeconds: 2 * 86400},
		{name: "hour", seconds: 3600, fromSeconds: 3600},
		{name: "minute", seconds: 60, fromSeconds: 60},
	}
	for _, unit := range units {
		if seconds >= unit.fromSeconds {
			return oneDecimal(float64(seconds) / float64(unit.seconds)), unit.name
		}
	}
	return strconv.FormatInt(seconds, 10), "second"
}

// oneDecimal formats a number rounded to one decimal, without a trailing
// ".0".
func oneDecimal(number float64) string {
	return strconv.FormatFloat(math.Round(number*10)/10, 'f', -1, 64)
}

// ValueWithUnit appends a unit to a value, as in "1.5 seconds". The "s" at
// the end of the unit is removed if the value is 1 ("1 second"). The value
// is returned unchanged if it or the unit is empty.
func ValueWithUnit(value string, unit string) string {
	if value == "" || unit == "" {
		return value
	}
	if value == "1" {
		unit = strings.TrimSuffix(unit, "s")
	}
	return value + " " + unit
}
