package chart

import (
	"math"
	"slices"
	"strings"
	"testing"
	"time"

	"retrospectrum/internal/storage"
)

// plainSentences returns sentences with the unit separators written as
// spaces, as the charts write them.
func plainSentences(sentences []string) []string {
	var plain []string
	for _, sentence := range sentences {
		plain = append(plain, strings.ReplaceAll(sentence, unitSeparator, " "))
	}
	return plain
}

// summaryOfWindow returns the summary of a window without measurements.
func summaryOfWindow(start time.Time, end time.Time) windowSummary {
	series := &storage.Series{StartUnixSeconds: start.Unix(), EndUnixSeconds: end.Unix(), StepSeconds: 300, PingsPerRound: 20}
	return windowSummary{frame: newPlotFrame(series, start.Location(), 4)}
}

func TestCaptionDescribesTheMedians(t *testing.T) {
	// Seven rounds have a median of 15 ms, and three rounds have a median
	// of 33 ms. The first of each ends at 22:18 and at 23:03.
	summary := newWindowSummary(newPlotFrame(syntheticSeries(), time.UTC, 4))
	want := []string{
		"The line represents the median round-trip time.",
		"The recorded medians averaged 20.4 ms, with a standard deviation of 8.25 ms.",
		"The minimum was 15.0 ms at 22:18 and the maximum was 33.0 ms at 23:03.",
	}
	if got := plainSentences(summary.describeMedian()); !slices.Equal(got, want) {
		t.Errorf("describeMedian() = %q, want %q", got, want)
	}
	// The medians of a uniform series do not range.
	summary = newWindowSummary(newPlotFrame(uniformSeries(12, 300), time.UTC, 4))
	if got := plainSentences(summary.describeMedian()); len(got) != 2 || got[1] != "The recorded medians averaged 10.0 ms, with a standard deviation of 0.000 ms." {
		t.Errorf("describeMedian() of equal medians = %q", got)
	}
	summary = newWindowSummary(newPlotFrame(uniformSeries(1, 300), time.UTC, 4))
	if got := plainSentences(summary.describeMedian()); !slices.Equal(got, []string{"The line represents the median round-trip time.", "The only recorded median was 10.0 ms at 22:18."}) {
		t.Errorf("describeMedian() of one round = %q", got)
	}
	summary = windowSummary{}
	if got := summary.describeMedian(); got != nil {
		t.Errorf("describeMedian() without medians = %q, want nothing", got)
	}
}

func TestDescribeMoment(t *testing.T) {
	zone := time.FixedZone("+03", 3*3600)
	moment := time.Date(2023, time.December, 8, 21, 40, 0, 0, zone)
	year := time.Now().Year()
	for _, c := range []struct {
		start  time.Time
		end    time.Time
		moment time.Time
		want   string
	}{
		{start: moment.Add(-time.Hour), end: moment.Add(time.Hour), moment: moment, want: "21:40"},
		{start: moment.Add(-24 * time.Hour), end: moment.Add(3 * time.Hour), moment: moment, want: "21:40 on Friday"},
		{start: moment.AddDate(0, 0, -7), end: moment.Add(time.Hour), moment: moment, want: "21:40 on Dec 8, 2023"},
		{
			start:  time.Date(year, time.March, 1, 0, 0, 0, 0, zone),
			end:    time.Date(year, time.April, 1, 0, 0, 0, 0, zone),
			moment: time.Date(year, time.March, 23, 21, 0, 0, 0, zone),
			want:   "21:00 on Mar 23",
		},
	} {
		if got := summaryOfWindow(c.start, c.end).describeMoment(c.moment); got != c.want {
			t.Errorf("describeMoment() from %s to %s = %q, want %q", c.start, c.end, got, c.want)
		}
	}
}

func TestDescribeLoss(t *testing.T) {
	for _, c := range []struct {
		lossPercent float64
		want        string
	}{
		{lossPercent: math.NaN(), want: ""},
		{lossPercent: 0, want: "Every ping received a reply."},
		{lossPercent: 0.04, want: "Packet loss was less than 0.1%."},
		{lossPercent: 2.06, want: "Packet loss was 2.1%."},
		{lossPercent: 99.97, want: "Packet loss was more than 99.9%."},
		{lossPercent: 100, want: "All pings were lost."},
	} {
		if got := (windowSummary{lossPercent: c.lossPercent}).describeLoss(); got != c.want {
			t.Errorf("describeLoss() of %v%% = %q, want %q", c.lossPercent, got, c.want)
		}
	}
}

func TestDescribeProbe(t *testing.T) {
	summary := newWindowSummary(newPlotFrame(syntheticSeries(), time.UTC, 4))
	for _, c := range []struct {
		probeName        string
		probeStepSeconds int64
		want             []string
	}{
		{probeName: "FPing", probeStepSeconds: 300, want: []string{"The probe sends 10 FPing pings every 5 minutes.", "The chart has data for 11 of 12 rounds."}},
		{probeName: "", probeStepSeconds: 300, want: []string{"The chart has data for 11 of 12 rounds."}},
		{probeName: "FPing", probeStepSeconds: 0, want: []string{"The chart has data for 11 of 12 rounds."}},
	} {
		if got := plainSentences(summary.describeProbe(c.probeName, c.probeStepSeconds)); !slices.Equal(got, c.want) {
			t.Errorf("describeProbe(%q, %d) = %q, want %q", c.probeName, c.probeStepSeconds, got, c.want)
		}
	}
}

func TestDescribeRounds(t *testing.T) {
	summaryOfRows := func(rowSeconds int64, roundsWithData int, roundsInWindow int) windowSummary {
		frame := plotFrame{series: &storage.Series{StepSeconds: rowSeconds}}
		return windowSummary{frame: frame, roundsWithData: roundsWithData, roundsInWindow: roundsInWindow}
	}
	for _, c := range []struct {
		summary          windowSummary
		probeStepSeconds int64
		want             string
	}{
		{summary: summaryOfRows(300, 161, 168), probeStepSeconds: 300, want: "The chart has data for 161 of 168 rounds."},
		{summary: summaryOfRows(3600, 161, 168), probeStepSeconds: 300, want: "The chart has data for 161 of 168 hours."},
		{summary: summaryOfRows(43200, 161, 168), probeStepSeconds: 300, want: "The chart has data for 161 of 168 periods of 12 hours."},
		{summary: summaryOfRows(86400, 161, 168), probeStepSeconds: 300, want: "The chart has data for 161 of 168 days."},
		{summary: summaryOfRows(3600, 161, 168), probeStepSeconds: 0, want: "The chart has data for 161 of 168 rounds."},
		{summary: summaryOfRows(300, 168, 168), probeStepSeconds: 300, want: "The chart has data for all 168 rounds."},
		{summary: summaryOfRows(43200, 0, 2), probeStepSeconds: 300, want: "The chart has data for 0 of 2 periods of 12 hours."},
		{summary: summaryOfRows(300, 1, 1), probeStepSeconds: 300, want: "The chart has data for this round."},
		{summary: summaryOfRows(300, 1, 36), probeStepSeconds: 300, want: "The chart has data for 1 of 36 rounds."},
		{summary: summaryOfRows(43200, 0, 1), probeStepSeconds: 300, want: "The chart has no data for this period of 12 hours."},
		{summary: summaryOfRows(300, 0, 0), probeStepSeconds: 300, want: "There are no rounds in this window."},
	} {
		if got := plainSentences([]string{c.summary.describeRounds(c.probeStepSeconds)})[0]; got != c.want {
			t.Errorf("describeRounds(%d) of %d-second rows = %q, want %q",
				c.probeStepSeconds, c.summary.frame.series.StepSeconds, got, c.want)
		}
	}
}

// TestSubtitleKeepsTheWindowTogether checks that a subtitle that is too
// long for its line is wrapped before the window.
func TestSubtitleKeepsTheWindowTogether(t *testing.T) {
	start := time.Date(2023, time.November, 14, 22, 13, 0, 0, time.UTC)
	frame := summaryOfWindow(start, start.Add(time.Hour)).frame
	subtitle := describeSubtitle("8.8.8.8", frame)
	if got := wrapCaption([]string{subtitle}, 80); !slices.Equal(got, []string{"Round-trip times to 8.8.8.8 in ms, Tue Nov 14 2023 22:13 to 23:13 UTC"}) {
		t.Errorf("subtitle %q", got)
	}
	want := []string{"Round-trip times to 8.8.8.8 in ms,", "Tue Nov 14 2023 22:13 to 23:13 UTC"}
	if got := wrapCaption([]string{subtitle}, 50); !slices.Equal(got, want) {
		t.Errorf("wrapped subtitle %q, want %q", got, want)
	}
	if got := wrapCaption([]string{describeSubtitle("", frame)}, 80); !slices.Equal(got, []string{"Round-trip times in ms, Tue Nov 14 2023 22:13 to 23:13 UTC"}) {
		t.Errorf("subtitle without a host %q", got)
	}
}

func TestLostPingMarks(t *testing.T) {
	for _, c := range []struct {
		highestLostPings float64
		pingsPerRound    int
		want             string
	}{
		{highestLostPings: 0, pingsPerRound: 20, want: ""},
		{highestLostPings: 0.2, pingsPerRound: 20, want: "1"},
		{highestLostPings: 3, pingsPerRound: 20, want: "3"},
		{highestLostPings: 9.5, pingsPerRound: 20, want: "+"},
		{highestLostPings: 19, pingsPerRound: 20, want: "+"},
		{highestLostPings: 19.5, pingsPerRound: 20, want: "×"},
		{highestLostPings: 5, pingsPerRound: 5, want: "×"},
	} {
		column := columnData{highestLostPings: c.highestLostPings, roundsWithKnownLoss: 1}
		if got := newLostPingMark(column, c.pingsPerRound).text; got != c.want {
			t.Errorf("mark of %v of %d pings lost = %q, want %q", c.highestLostPings, c.pingsPerRound, got, c.want)
		}
	}
	if got := newLostPingMark(columnData{}, 20).text; got != "" {
		t.Errorf("mark of a column without known loss = %q, want none", got)
	}
	// A round that fills five columns is marked under the middle one.
	marks := lostPingMarks(bucketIntoColumns(syntheticSeries(), 60), 10)
	var markedColumns []int
	for columnIndex, mark := range marks {
		if mark.text != "" {
			markedColumns = append(markedColumns, columnIndex)
		}
	}
	if !slices.Equal(markedColumns, []int{27, 47, 52, 57}) {
		t.Errorf("marks in columns %v, want 27 for round 5 and 47, 52 and 57 for rounds 9 to 11", markedColumns)
	}
}

func TestDescribeLostPingMarks(t *testing.T) {
	marksOf := func(texts ...string) []lostPingMark {
		var marks []lostPingMark
		for _, text := range texts {
			marks = append(marks, lostPingMark{text: text})
		}
		return marks
	}
	digits := "Each digit below the time axis shows the maximum number of pings lost in a single round near that time (out of 20)."
	for _, c := range []struct {
		marks         []lostPingMark
		pingsPerRound int
		rowName       string
		inColor       bool
		want          []string
	}{
		{marks: marksOf("", ""), pingsPerRound: 20, rowName: "round", want: nil},
		{marks: marksOf("", "3"), pingsPerRound: 20, rowName: "round", want: []string{digits}},
		{
			marks:         marksOf("+", "×"),
			pingsPerRound: 20,
			rowName:       "round",
			inColor:       true,
			want: []string{
				digits,
				"A plus sign represents 10 to 19 lost pings.",
				"A cross marks the maximum loss count (20 out of 20).",
				"Green indicates zero loss.",
				"Where pings were lost, the line matches the color of the loss marker below it.",
			},
		},
		{
			marks:         marksOf("+"),
			pingsPerRound: 11,
			rowName:       "round",
			want: []string{
				"Each digit below the time axis shows the maximum number of pings lost in a single round near that time (out of 11).",
				"A plus sign represents 10 lost pings.",
			},
		},
		{
			marks:         marksOf("", "2"),
			pingsPerRound: 20,
			rowName:       "hour",
			want: []string{
				"For each hour, loss is the average number of pings lost per round (out of 20).",
				"Each digit below the time axis shows the highest nearby average, rounded up.",
			},
		},
	} {
		if got := describeLostPingMarks(c.marks, c.pingsPerRound, c.rowName, c.inColor); !slices.Equal(got, c.want) {
			t.Errorf("describeLostPingMarks(%v, %q) = %q, want %q", c.marks, c.rowName, got, c.want)
		}
	}
}

func TestNumberPatternFindsNumbersWithTheirUnits(t *testing.T) {
	got := numberPattern.FindAllString("The minimum was 19.6 ms at 09:35. Packet loss was 1.0% across 20 rounds.", -1)
	want := []string{"19.6 ms", "09:35", "1.0%", "20"}
	if !slices.Equal(got, want) {
		t.Errorf("numbers %q, want %q", got, want)
	}
}

// A target that retrospectrum started to measure in the window has a
// sentence about its first round.
func TestDescribeDataStart(t *testing.T) {
	series := syntheticSeries()
	frame := newPlotFrame(series, time.UTC, 4)
	if got := newWindowSummary(frame).describeDataStart(); got != "" {
		t.Fatalf("a series without a known data start has the sentence %q", got)
	}
	series.DataStartUnixSeconds = series.RowEndUnixSeconds[2]
	got := newWindowSummary(newPlotFrame(series, time.UTC, 4)).describeDataStart()
	want := "Measurements for this target began at " + time.Unix(series.RowEndUnixSeconds[2], 0).UTC().Format("15:04") + "."
	if got != want {
		t.Fatalf("describeDataStart() = %q, want %q", got, want)
	}
}
