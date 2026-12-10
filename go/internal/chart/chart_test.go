package chart

import (
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	"retrospectrum/internal/storage"
)

var nan = math.NaN()

// syntheticSeries returns 12 rounds of 10 pings. All pings of round 5 were
// lost, while round 8 does not have any data. Rounds 9 to 11 have 30% loss
// and a higher latency.
func syntheticSeries() *storage.Series {
	const pings = 10
	s := &storage.Series{StartUnixSeconds: 1_700_000_000, EndUnixSeconds: 1_700_003_600, StepSeconds: 300, PingsPerRound: pings}
	s.PingColumnsSeconds = make([][]float64, pings)
	for round := 0; round < 12; round++ {
		s.RowEndUnixSeconds = append(s.RowEndUnixSeconds, s.StartUnixSeconds+int64(round+1)*300)
		base, lost := 0.010, 0
		switch {
		case round == 5:
			lost = pings
		case round == 8:
			lost = -1
		case round >= 9:
			base, lost = 0.030, 3
		}
		var values []float64
		for p := 0; p < pings; p++ {
			values = append(values, base+float64(p)*0.001)
		}
		switch {
		case lost == -1:
			s.MedianSeconds = append(s.MedianSeconds, nan)
			s.LostPings = append(s.LostPings, nan)
			for p := range s.PingColumnsSeconds {
				s.PingColumnsSeconds[p] = append(s.PingColumnsSeconds[p], nan)
			}
		case lost == pings:
			s.MedianSeconds = append(s.MedianSeconds, nan)
			s.LostPings = append(s.LostPings, float64(pings))
			for p := range s.PingColumnsSeconds {
				s.PingColumnsSeconds[p] = append(s.PingColumnsSeconds[p], nan)
			}
		default:
			kept := values[:pings-lost]
			s.MedianSeconds = append(s.MedianSeconds, kept[len(kept)/2])
			s.LostPings = append(s.LostPings, float64(lost))
			lower := lost / 2
			for p := range s.PingColumnsSeconds {
				v := nan
				if p >= lower && p-lower < len(kept) {
					v = kept[p-lower]
				}
				s.PingColumnsSeconds[p] = append(s.PingColumnsSeconds[p], v)
			}
		}
	}
	return s
}

func TestNiceTicks(t *testing.T) {
	for _, c := range []struct {
		maximum      float64
		wantTop      float64
		wantInterval float64
	}{
		{43.1, 50, 10}, {9.2, 10, 2}, {0.73, 0.8, 0.2}, {120, 125, 25}, {1, 1, 0.2}, {0, 1, 0.2},
	} {
		top, interval := niceScale(c.maximum, 5)
		if math.Abs(top-c.wantTop) > 1e-9 || math.Abs(interval-c.wantInterval) > 1e-9 {
			t.Errorf("niceScale(%v) = %v/%v, want %v/%v", c.maximum, top, interval, c.wantTop, c.wantInterval)
		}
	}
}

func TestLossColorsFollowSmokePing(t *testing.T) {
	for _, c := range []struct {
		lost, pings int
		want        string
	}{{0, 20, "#26ff00"}, {1, 20, "#00b8ff"}, {2, 20, "#0059ff"}, {3, 20, "#5e00ff"}, {4, 20, "#7e00ff"}, {5, 20, "#dd00ff"}, {10, 20, "#dd00ff"}, {11, 20, "#ff0000"}, {19, 20, "#ff0000"}} {
		if got := lossColor(float64(c.lost), c.pings).hex; got != c.want {
			t.Errorf("%d/%d lost: %s, want %s", c.lost, c.pings, got, c.want)
		}
	}
}

// uniformSeries returns roundCount rounds of 20 pings of 10 ms each, without
// loss, stepSeconds apart.
func uniformSeries(roundCount int, stepSeconds int64) *storage.Series {
	const pingsPerRound = 20
	series := &storage.Series{
		StartUnixSeconds:   1_700_000_000,
		EndUnixSeconds:     1_700_000_000 + int64(roundCount)*stepSeconds,
		StepSeconds:        stepSeconds,
		PingsPerRound:      pingsPerRound,
		PingColumnsSeconds: make([][]float64, pingsPerRound),
	}
	for round := 0; round < roundCount; round++ {
		series.RowEndUnixSeconds = append(series.RowEndUnixSeconds, series.StartUnixSeconds+int64(round+1)*stepSeconds)
		series.MedianSeconds = append(series.MedianSeconds, 0.010)
		series.LostPings = append(series.LostPings, 0)
		for ping := range series.PingColumnsSeconds {
			series.PingColumnsSeconds[ping] = append(series.PingColumnsSeconds[ping], 0.010)
		}
	}
	return series
}

// TestColumnsCoverEveryRound checks that columns do not stay empty between
// rounds that are longer than a column, and that rounds that are shorter
// than a column are counted once.
func TestColumnsCoverEveryRound(t *testing.T) {
	for _, c := range []struct{ roundCount, columnCount int }{
		{roundCount: 36, columnCount: 80},
		{roundCount: 36, columnCount: 68},
		{roundCount: 7, columnCount: 100},
		{roundCount: 12, columnCount: 12},
		{roundCount: 288, columnCount: 100},
		{roundCount: 288, columnCount: 98},
	} {
		columns := bucketIntoColumns(uniformSeries(c.roundCount, 300), c.columnCount)
		countedRounds := 0
		for index, column := range columns {
			roundsInColumn := column.roundsWithKnownLoss
			if roundsInColumn == 0 || (c.roundCount <= c.columnCount && roundsInColumn != 1) {
				t.Fatalf("%d rounds in %d columns: column %d has %d rounds", c.roundCount, c.columnCount, index, roundsInColumn)
			}
			countedRounds += roundsInColumn
		}
		if c.roundCount >= c.columnCount && countedRounds != c.roundCount {
			t.Fatalf("%d rounds in %d columns: %d rounds counted", c.roundCount, c.columnCount, countedRounds)
		}
	}
}

func TestDescribeWindow(t *testing.T) {
	frameOfWindow := func(start time.Time, end time.Time) plotFrame {
		series := &storage.Series{StartUnixSeconds: start.Unix(), EndUnixSeconds: end.Unix(), StepSeconds: 300, PingsPerRound: 20}
		return newPlotFrame(series, start.Location(), 4)
	}
	zone := time.FixedZone("+03", 3*3600)
	for _, c := range []struct {
		start time.Time
		end   time.Time
		want  string
	}{
		{
			start: time.Date(2023, time.November, 14, 22, 13, 0, 0, time.UTC),
			end:   time.Date(2023, time.November, 14, 23, 13, 0, 0, time.UTC),
			want:  "Tue Nov 14 2023 22:13 to 23:13 UTC",
		},
		{
			start: time.Date(2023, time.December, 8, 14, 45, 0, 0, zone),
			end:   time.Date(2023, time.December, 9, 14, 45, 0, 0, zone),
			want:  "Fri Dec 8 2023 14:45 to Sat Dec 9 2023 14:45 +03",
		},
	} {
		if got := frameOfWindow(c.start, c.end).describeWindow(); got != c.want {
			t.Errorf("describeWindow() = %q, want %q", got, c.want)
		}
	}
	// The year is left out for windows in the current year.
	year := time.Now().Year()
	window := frameOfWindow(time.Date(year, time.June, 1, 10, 0, 0, 0, zone), time.Date(year, time.June, 2, 10, 0, 0, 0, zone)).describeWindow()
	if strings.Contains(window, fmt.Sprint(year)) || !strings.HasSuffix(window, "Jun 2 10:00 +03") {
		t.Errorf("describeWindow() = %q, want a window without the year", window)
	}
}

func TestLatencyLabelsAlignTheirDecimals(t *testing.T) {
	for _, c := range []struct {
		intervalMilliseconds float64
		milliseconds         float64
		want                 string
	}{
		{intervalMilliseconds: 10, milliseconds: 20, want: "20"},
		{intervalMilliseconds: 2.5, milliseconds: 10, want: "10.0"},
		{intervalMilliseconds: 2.5, milliseconds: 7.5, want: "7.5"},
		{intervalMilliseconds: 0.25, milliseconds: 1, want: "1.00"},
	} {
		frame := plotFrame{tickIntervalMilliseconds: c.intervalMilliseconds}
		if got := frame.latencyLabel(c.milliseconds); got != c.want {
			t.Errorf("latencyLabel(%v) with ticks %v apart = %q, want %q", c.milliseconds, c.intervalMilliseconds, got, c.want)
		}
	}
}
