package chart

import (
	"fmt"
	"math"
	"regexp"
	"strings"
	"time"

	"retrospectrum/internal/storage"
	"retrospectrum/internal/textfmt"
)

// The captions under both charts describe the drawing in sentences,
// together with the statistics of the window, the probe and the number of
// rounds with data.

// unitSeparator keeps a number together with its unit when a caption is
// wrapped. It is written as a space.
const unitSeparator = "\x1f"

// numberPattern matches the numbers of a caption, with their units, so
// that the charts can write them more prominently than the words.
var numberPattern = regexp.MustCompile(`[0-9]+(?:[.,:][0-9]+)*(?: ms|%)?`)

// rowMedian is the median of a row of a series, with the end of the row.
type rowMedian struct {
	milliseconds float64
	endTime      time.Time
}

// windowSummary contains the statistics of a window that the captions
// describe.
type windowSummary struct {
	frame plotFrame
	// averageMedianMilliseconds and medianStandardDeviationMilliseconds are
	// the average and the standard deviation of the medians of the rows.
	averageMedianMilliseconds           float64
	medianStandardDeviationMilliseconds float64
	rowsWithMedian                      int
	// lowestMedian and highestMedian are the rows with the lowest and the
	// highest median. They are the earliest of several rows with the same
	// median.
	lowestMedian  rowMedian
	highestMedian rowMedian
	// lossPercent is the average share of lost pings, or NaN when the loss
	// is unknown for all rows.
	lossPercent    float64
	roundsWithData int
	roundsInWindow int
}

// newWindowSummary returns the statistics of the window of a frame.
func newWindowSummary(frame plotFrame) windowSummary {
	series := frame.series
	statistics := storage.SummarizeSeries(series)
	medians := statistics.MedianRoundTripTimeMilliseconds
	summary := windowSummary{
		frame:                               frame,
		averageMedianMilliseconds:           medians.Mean(),
		medianStandardDeviationMilliseconds: medians.PopulationStandardDeviation(),
		rowsWithMedian:                      medians.CountOfNumbers,
		lossPercent:                         statistics.PacketLossPercent.Mean(),
		roundsWithData:                      statistics.PacketLossPercent.CountOfNumbers,
		roundsInWindow:                      statistics.RoundsInWindow,
	}
	for rowIndex, medianSeconds := range series.MedianSeconds {
		if math.IsNaN(medianSeconds) {
			continue
		}
		median := rowMedian{
			milliseconds: medianSeconds * 1000,
			endTime:      time.Unix(series.RowEndUnixSeconds[rowIndex], 0).In(frame.location),
		}
		if summary.lowestMedian.endTime.IsZero() || median.milliseconds < summary.lowestMedian.milliseconds {
			summary.lowestMedian = median
		}
		if summary.highestMedian.endTime.IsZero() || median.milliseconds > summary.highestMedian.milliseconds {
			summary.highestMedian = median
		}
	}
	return summary
}

// describeMedian returns the sentences about the line of medians, such as
// "The line is the median round-trip time. It averaged 23.1 ms, with a
// standard deviation of 3.20 ms. It ranged from 19.6 ms at 06:40 to
// 33.9 ms at 21:40." It returns nothing when the window does not have a
// median.
func (summary windowSummary) describeMedian() []string {
	switch summary.rowsWithMedian {
	case 0:
		return nil
	case 1:
		sentence := fmt.Sprintf("It was %s at %s.",
			captionMilliseconds(summary.highestMedian.milliseconds), summary.describeMoment(summary.highestMedian.endTime))
		return []string{"The line is the median round-trip time.", sentence}
	}
	sentences := []string{
		"The line is the median round-trip time.",
		fmt.Sprintf("It averaged %s, with a standard deviation of %s.",
			captionMilliseconds(summary.averageMedianMilliseconds), captionMilliseconds(summary.medianStandardDeviationMilliseconds)),
	}
	if summary.highestMedian.milliseconds > summary.lowestMedian.milliseconds {
		sentence := fmt.Sprintf("It ranged from %s at %s to %s at %s.",
			captionMilliseconds(summary.lowestMedian.milliseconds), summary.describeLowestMoment(),
			captionMilliseconds(summary.highestMedian.milliseconds), summary.describeMoment(summary.highestMedian.endTime))
		sentences = append(sentences, sentence)
	}
	return sentences
}

// describeLowestMoment returns the time of the lowest median. The day is
// written only once if the highest median is on the same day. It then
// follows the time of the highest median.
func (summary windowSummary) describeLowestMoment() string {
	lowestYear, lowestMonth, lowestDay := summary.lowestMedian.endTime.Date()
	highestYear, highestMonth, highestDay := summary.highestMedian.endTime.Date()
	if lowestYear == highestYear && lowestMonth == highestMonth && lowestDay == highestDay {
		return summary.lowestMedian.endTime.Format("15:04")
	}
	return summary.describeMoment(summary.lowestMedian.endTime)
}

// describeMoment returns a time in the window for a caption, such as
// "21:40", "21:40 on Friday" or "21:00 on Nov 23". The day is left out when
// the window lies within one day. describeMoment writes the date instead of
// the weekday for windows of a week or longer, because a weekday could
// occur twice in them.
func (summary windowSummary) describeMoment(moment time.Time) string {
	startTime := summary.frame.startTime
	endTime := summary.frame.endTime
	startYear, startMonth, startDay := startTime.Date()
	endYear, endMonth, endDay := endTime.Date()
	switch {
	case startYear == endYear && startMonth == endMonth && startDay == endDay:
		return moment.Format("15:04")
	case endTime.Sub(startTime) < 7*24*time.Hour:
		return moment.Format("15:04 on Monday")
	case startYear == endYear && endYear == time.Now().Year():
		return moment.Format("15:04 on Jan 2")
	}
	return moment.Format("15:04 on Jan 2, 2006")
}

// describeLoss returns the sentence about the share of lost pings, such as
// "1.0% of all pings were lost." It returns an empty string when the loss
// is unknown.
func (summary windowSummary) describeLoss() string {
	switch {
	case math.IsNaN(summary.lossPercent):
		return ""
	case summary.lossPercent == 0:
		return "All pings were answered."
	case summary.lossPercent >= 100:
		return "All pings were lost."
	case summary.lossPercent < 0.05:
		return "Less than 0.1% of all pings were lost."
	case summary.lossPercent > 99.95:
		return "More than 99.9% of all pings were lost."
	}
	return fmt.Sprintf("%.1f%% of all pings were lost.", summary.lossPercent)
}

// rowNames returns the singular and the plural name of the rows of the
// series. The names give the length of a row instead of rounds when the
// rows are averages of several rounds, as in coarser archives. The rows
// are called rounds if probeStepSeconds is 0.
func (summary windowSummary) rowNames(probeStepSeconds int64) (string, string) {
	rowSeconds := summary.frame.series.StepSeconds
	switch {
	case probeStepSeconds == 0 || rowSeconds <= probeStepSeconds:
		return "round", "rounds"
	case rowSeconds == 3600:
		return "hour", "hours"
	case rowSeconds == 86400:
		return "day", "days"
	}
	return "period of " + captionDuration(rowSeconds), "periods of " + captionDuration(rowSeconds)
}

// describeRounds returns the sentence about the rows with data, such as
// "All 288 rounds were measured." or "161 of 168 hours were measured."
func (summary windowSummary) describeRounds(probeStepSeconds int64) string {
	singularName, pluralName := summary.rowNames(probeStepSeconds)
	measured := summary.roundsWithData
	total := summary.roundsInWindow
	switch {
	case total == 1 && measured == 1:
		return "The " + singularName + " was measured."
	case total == 1:
		return "The " + singularName + " was not measured."
	case measured == total:
		return fmt.Sprintf("All %d %s were measured.", total, pluralName)
	case measured == 0:
		return fmt.Sprintf("The %d %s were not measured.", total, pluralName)
	case measured == 1:
		return fmt.Sprintf("1 of %d %s was measured.", total, pluralName)
	}
	return fmt.Sprintf("%d of %d %s were measured.", measured, total, pluralName)
}

// describeDataStart returns the sentence about the first round of a target
// that retrospectrum started to measure in the window, such as
// "retrospectrum started to measure this target at 16:20." It returns an
// empty string when the measurements started before the window.
func (summary windowSummary) describeDataStart() string {
	series := summary.frame.series
	if series.RowsBeforeData() == 0 {
		return ""
	}
	dataStart := time.Unix(series.DataStartUnixSeconds, 0).In(summary.frame.location)
	return "retrospectrum started to measure this target at " + summary.describeMoment(dataStart) + "."
}

// describeProbe returns the sentences about the probe and the rows with
// data, such as "The probe sends 20 ICMP pings every 5 minutes. All 288
// rounds were measured." The first sentence describes the probe as it is
// configured now. It is left out if the name or the step of the probe is
// not set.
func (summary windowSummary) describeProbe(probeName string, probeStepSeconds int64) []string {
	rounds := []string{summary.describeRounds(probeStepSeconds)}
	if dataStart := summary.describeDataStart(); dataStart != "" {
		rounds = append(rounds, dataStart)
	}
	if probeName == "" || probeStepSeconds <= 0 {
		return rounds
	}
	pingsPerRound := summary.frame.series.PingsPerRound
	pingWord := "pings"
	if pingsPerRound == 1 {
		pingWord = "ping"
	}
	probe := fmt.Sprintf("The probe sends %d %s %s every %s.", pingsPerRound, probeName, pingWord, captionDuration(probeStepSeconds))
	return append([]string{probe}, rounds...)
}

// captionParagraphs returns the sentences of the caption under a chart, in
// one or two paragraphs. The first paragraph describes the line and the
// smoke. It is left out when the window does not have a median. The last
// paragraph describes the lost pings and the probe. The sentence about the
// smoke differs between the charts. The sentences about the colors of the
// line are added for charts in color that mark lost pings.
func (summary windowSummary) captionParagraphs(smoke string, marks []lostPingMark, inColor bool, probeName string,
	probeStepSeconds int64) [][]string {
	var paragraphs [][]string
	if medianSentences := summary.describeMedian(); len(medianSentences) > 0 {
		paragraphs = append(paragraphs, append(medianSentences, smoke))
	}
	var lossSentences []string
	if loss := summary.describeLoss(); loss != "" {
		lossSentences = append(lossSentences, loss)
	}
	rowName, _ := summary.rowNames(probeStepSeconds)
	lossSentences = append(lossSentences, describeLostPingMarks(marks, summary.frame.series.PingsPerRound, rowName, inColor)...)
	lossSentences = append(lossSentences, summary.describeProbe(probeName, probeStepSeconds)...)
	return append(paragraphs, lossSentences)
}

// wrapCaption wraps the sentences of a caption at width. Numbers stay on
// the same line as their units.
func wrapCaption(sentences []string, width int) []string {
	lines := textfmt.Wrap(strings.Join(sentences, " "), width)
	for index, line := range lines {
		lines[index] = strings.ReplaceAll(line, unitSeparator, " ")
	}
	return lines
}

// describeSubtitle returns the line under the title of both charts, such as
// "Round-trip times to 8.8.8.8 in ms, Fri Dec 4 18:20 to Sat Dec 5 18:20
// UTC". The words of the window are joined by unitSeparator, so that
// wrapCaption moves the window to a line of its own when the subtitle is
// too long. The unit is kept with its preposition in the same way.
func describeSubtitle(host string, frame plotFrame) string {
	window := strings.ReplaceAll(frame.describeWindow(), " ", unitSeparator)
	if host == "" {
		return "Round-trip times in" + unitSeparator + "ms, " + window
	}
	return "Round-trip times to " + host + " in" + unitSeparator + "ms, " + window
}

// ---------------------------------------------------------------- lost pings

// lostPingMark is the mark of a column in the row of lost pings under both
// charts. Its text is the highest number of pings that a round of the
// column lost, as a digit. The text is a plus sign for 10 or more lost
// pings. It is a cross for a round that lost all of its pings. Columns
// without lost pings have a mark with empty text.
type lostPingMark struct {
	text  string
	color color
}

// lostPingMarks returns the marks of the columns of a chart. A round that
// fills several columns is marked once, under the middle of these columns.
// Thus, each mark counts the pings of a different round.
func lostPingMarks(columns []columnData, pingsPerRound int) []lostPingMark {
	marks := make([]lostPingMark, len(columns))
	runStartIndex := 0
	for columnIndex := range columns {
		if columnIndex+1 < len(columns) && sameWorstRound(columns[columnIndex], columns[columnIndex+1]) {
			continue
		}
		// The columns from runStartIndex to columnIndex share their worst
		// round.
		middleIndex := (runStartIndex + columnIndex) / 2
		marks[middleIndex] = newLostPingMark(columns[middleIndex], pingsPerRound)
		runStartIndex = columnIndex + 1
	}
	return marks
}

// sameWorstRound returns true if two columns have the same round with the
// highest number of lost pings.
func sameWorstRound(column columnData, otherColumn columnData) bool {
	return column.roundsWithKnownLoss > 0 && otherColumn.roundsWithKnownLoss > 0 &&
		column.worstRowIndex == otherColumn.worstRowIndex
}

// newLostPingMark returns the mark of a column. Rows that are averages of
// several rounds can have a fraction of a lost ping, which is rounded up.
func newLostPingMark(column columnData, pingsPerRound int) lostPingMark {
	worstLostPings := column.worstLostPings()
	if math.IsNaN(worstLostPings) || worstLostPings <= 0 {
		return lostPingMark{}
	}
	mark := lostPingMark{color: lossColor(worstLostPings, pingsPerRound)}
	lostPings := int(math.Ceil(worstLostPings))
	switch {
	case lostPings >= pingsPerRound:
		mark.text = "×"
	case lostPings >= 10:
		mark.text = "+"
	default:
		mark.text = fmt.Sprint(lostPings)
	}
	return mark
}

// describeLostPingMarks returns the sentences about the row of lost pings,
// such as "Each digit below the times is the most pings that one round lost
// near that time, out of 20." rowName is the singular name of the rows of
// the series. The first sentence describes the digits as averages when the
// rows are averages of several rounds. The sentences about plus signs
// and crosses are left out when the marks do not contain them. The last two
// sentences relate the colors of the line to the marks, for charts in
// color.
func describeLostPingMarks(marks []lostPingMark, pingsPerRound int, rowName string, inColor bool) []string {
	var texts []string
	for _, mark := range marks {
		texts = append(texts, mark.text)
	}
	allTexts := strings.Join(texts, "")
	if allTexts == "" {
		return nil
	}
	digitSentence := fmt.Sprintf(
		"Each digit below the times is the most pings that one round lost near that time, out of %d.", pingsPerRound)
	if rowName != "round" {
		digitSentence = fmt.Sprintf("Each digit below the times is the average number of pings that a round lost "+
			"in the worst %s near that time, rounded up, out of %d.", rowName, pingsPerRound)
	}
	sentences := []string{digitSentence}
	if strings.Contains(allTexts, "+") && pingsPerRound > 11 {
		sentences = append(sentences, fmt.Sprintf("A plus sign means 10 to %d.", pingsPerRound-1))
	} else if strings.Contains(allTexts, "+") {
		sentences = append(sentences, "A plus sign means 10.")
	}
	if strings.Contains(allTexts, "×") {
		sentences = append(sentences, "A cross means that a round lost all of its pings.")
	}
	if inColor {
		sentences = append(sentences, "The line is green where the rounds did not lose pings.",
			"It has the color of the digit below it where pings were lost.")
	}
	return sentences
}

// ---------------------------------------------------------------- numbers

// millisecondsWithUnit formats a latency, such as "21.7 ms", or returns
// "-" when it is unknown.
func millisecondsWithUnit(milliseconds float64) string {
	if math.IsNaN(milliseconds) || math.IsInf(milliseconds, 0) {
		return "-"
	}
	return textfmt.Milliseconds(milliseconds) + " ms"
}

// captionMilliseconds formats a latency for a caption, with its unit kept
// on the line of the number.
func captionMilliseconds(milliseconds float64) string {
	return strings.ReplaceAll(millisecondsWithUnit(milliseconds), " ", unitSeparator)
}

// captionDuration formats a span of time for a caption, such as "5
// minutes", with its unit kept on the line of the number.
func captionDuration(seconds int64) string {
	return strings.ReplaceAll(textfmt.Duration(seconds), " ", unitSeparator)
}
