package storage

import (
	"errors"
	"math"
	"path/filepath"
	"strings"
	"testing"

	"retrospectrum/internal/config"
	"retrospectrum/internal/rrd"
)

func layout(pings int) Layout {
	return Layout{StepSeconds: 300, PingsPerRound: pings, Archives: config.DefaultArchives}
}

func TestEnsureCreatesOnceAndRecordsRounds(t *testing.T) {
	path := filepath.Join(t.TempDir(), "Internet", "Cloudflare.sprrd")
	start := int64(1_700_000_100) // a multiple of 300, one step before the first round ends
	created, err := EnsureDataFile(path, layout(5), start+300)
	if err != nil || !created {
		t.Fatalf("first Ensure: created=%v err=%v", created, err)
	}
	if created, err = EnsureDataFile(path, layout(5), start+300); err != nil || created {
		t.Fatalf("second Ensure: created=%v err=%v", created, err)
	}
	nan := math.NaN()
	rounds := [][]float64{
		{0.010, 0.011, 0.012, 0.013, 0.014},
		{0.020, nan, 0.022, 0.021, nan},
		{nan, nan, nan, nan, nan},
	}
	for i, rtts := range rounds {
		summary, err := RecordRound(path, start+int64(i+1)*300, rtts, 5)
		if err != nil {
			t.Fatal(err)
		}
		if i == 1 && (summary.LostPings != 2 || summary.MedianSeconds != 0.021) {
			t.Fatalf("summary %+v", summary)
		}
	}
	series, err := ReadSeries(path, start-300, start+900, 300)
	if err != nil {
		t.Fatal(err)
	}
	if !math.IsNaN(series.MedianSeconds[0]) {
		t.Fatalf("the step before the first round was not measured, yet holds median %v", series.MedianSeconds[0])
	}
	series, err = ReadSeries(path, start, start+900, 300)
	if err != nil {
		t.Fatal(err)
	}
	if len(series.RowEndUnixSeconds) != 3 || series.RowEndUnixSeconds[0] != start+300 || series.PingsPerRound != 5 {
		t.Fatalf("series window: %+v", series.RowEndUnixSeconds)
	}
	wantMedian := []float64{0.012, 0.021, nan}
	wantLoss := []float64{0, 2, 5}
	for i := range wantMedian {
		if !same(series.MedianSeconds[i], wantMedian[i]) || series.LostPings[i] != wantLoss[i] {
			t.Fatalf("row %d: median %v loss %v", i, series.MedianSeconds[i], series.LostPings[i])
		}
	}
	// Row 2 has two lost pings out of five. Its smoke columns are centered,
	// with one unknown column on each side.
	if !math.IsNaN(series.PingColumnsSeconds[0][1]) || series.PingColumnsSeconds[1][1] != 0.020 || !math.IsNaN(series.PingColumnsSeconds[4][1]) {
		t.Fatalf("smoke columns of row 2: %v %v %v", series.PingColumnsSeconds[0][1], series.PingColumnsSeconds[1][1], series.PingColumnsSeconds[4][1])
	}
}

func same(a, b float64) bool { return a == b || math.IsNaN(a) && math.IsNaN(b) }

func TestFirstRoundEndingMidStepIsKept(t *testing.T) {
	// The first round ends 199 s into a step of 300 s. If the file started at
	// that moment, 199 seconds of the step, which is more than half, would be
	// unknown. Under the rules of rrdtool, the round would be lost in that
	// case. Because the file starts at the step boundary, the round is kept.
	// Its step is written when the next round is recorded.
	path := filepath.Join(t.TempDir(), "first.sprrd")
	if _, err := EnsureDataFile(path, layout(3), 1_700_000_299); err != nil {
		t.Fatal(err)
	}
	if _, err := RecordRound(path, 1_700_000_299, []float64{0.01, 0.02, 0.03}, 3); err != nil {
		t.Fatal(err)
	}
	if _, err := RecordRound(path, 1_700_000_599, []float64{0.01, 0.02, 0.03}, 3); err != nil {
		t.Fatal(err)
	}
	series, err := ReadSeries(path, 1_700_000_100, 1_700_000_400, 300)
	if err != nil {
		t.Fatal(err)
	}
	if len(series.MedianSeconds) != 1 || series.MedianSeconds[0] != 0.02 {
		t.Fatalf("first round lost: medians %v", series.MedianSeconds)
	}
}

func TestFirstRoundEndingExactlyOnABoundaryFillsTheStepItEnds(t *testing.T) {
	// EnsureDataFile receives the timestamp of the first round. Rounds that
	// end exactly on a boundary were measured in the step that ends there
	// and must be stored in that step. The test also checks that the step
	// before the start of the file stays unknown, and that the next round is
	// stored in the next step. The case occurs in practice, because rounds
	// start on boundaries. When rounds finish within their first second,
	// their timestamps are exactly on the boundary.
	boundary := int64(1_700_000_100) // a multiple of 300
	path := filepath.Join(t.TempDir(), "aligned.sprrd")
	if _, err := EnsureDataFile(path, layout(3), boundary); err != nil {
		t.Fatal(err)
	}
	if _, err := RecordRound(path, boundary, []float64{0.01, 0.02, 0.03}, 3); err != nil {
		t.Fatalf("first round at the timestamp given to Ensure: %v", err)
	}
	if _, err := RecordRound(path, boundary+300, []float64{0.04, 0.05, 0.06}, 3); err != nil {
		t.Fatal(err)
	}
	series, err := ReadSeries(path, boundary-600, boundary+300, 300)
	if err != nil {
		t.Fatal(err)
	}
	want := map[int64]float64{boundary - 300: math.NaN(), boundary: 0.02, boundary + 300: 0.05}
	for i, end := range series.RowEndUnixSeconds {
		if expected, ok := want[end]; ok && !same(series.MedianSeconds[i], expected) {
			t.Errorf("step ending %d: median %v, want %v", end, series.MedianSeconds[i], expected)
		}
		delete(want, end)
	}
	if len(want) != 0 {
		t.Fatalf("rows missing from the series: %v", want)
	}
}

func TestLayoutChangesAreRefusedWithAnExplanation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "x.sprrd")
	if _, err := EnsureDataFile(path, layout(20), 1_700_000_000); err != nil {
		t.Fatal(err)
	}
	_, err := EnsureDataFile(path, layout(10), 1_700_000_300)
	if err == nil || !strings.Contains(err.Error(), "created for 20-ping rounds") || !strings.Contains(err.Error(), "10-ping rounds are now configured") || !strings.Contains(err.Error(), "Move the file elsewhere") {
		t.Fatalf("pings change: %v", err)
	}
	other := layout(20)
	other.StepSeconds = 60
	_, err = EnsureDataFile(path, other, 1_700_000_300)
	if err == nil || !strings.Contains(err.Error(), "created with a 300-second step") {
		t.Fatalf("step change: %v", err)
	}
}

func TestRecordRoundRejectsOldTimestamps(t *testing.T) {
	path := filepath.Join(t.TempDir(), "x.sprrd")
	EnsureDataFile(path, layout(3), 1000)
	if _, err := RecordRound(path, 1300, []float64{0.1, 0.1, 0.1}, 3); err != nil {
		t.Fatal(err)
	}
	if _, err := RecordRound(path, 1300, []float64{0.1, 0.1, 0.1}, 3); err == nil || !strings.Contains(err.Error(), "already has a round at or after") {
		t.Fatalf("duplicate timestamp: %v", err)
	}
}

func TestSummarizeSeries(t *testing.T) {
	nan := math.NaN()
	s := &Series{
		StepSeconds:       300,
		RowEndUnixSeconds: []int64{300, 600, 900, 1200},
		MedianSeconds:     []float64{0.010, 0.030, nan, 0.020},
		LostPings:         []float64{0, 5, 20, nan},
		PingsPerRound:     20,
	}
	got := SummarizeSeries(s)
	if got.MedianRoundTripTimeMilliseconds.CountOfNumbers != 3 || got.RoundsInWindow != 4 {
		t.Fatalf("counts %+v", got)
	}
	if math.Abs(got.MedianRoundTripTimeMilliseconds.Mean()-20) > 1e-9 || got.MedianRoundTripTimeMilliseconds.Maximum != 30 {
		t.Fatalf("median summary %+v", got.MedianRoundTripTimeMilliseconds)
	}
	// Losses of 0, 5 and 20 out of 20 pings are 0, 25 and 100 percent, with
	// a mean of 41.67.
	if math.Abs(got.PacketLossPercent.Mean()-125.0/3) > 1e-9 || got.PacketLossPercent.Maximum != 100 {
		t.Fatalf("loss summary %+v", got.PacketLossPercent)
	}
}

func TestReadSeriesLeavesOutTheStepStillInProgress(t *testing.T) {
	// Because rrdtool rounds the end of a window to the next step boundary,
	// windows that end now would include the step that is still in progress.
	// ReadSeries removes that step, which does not contain data yet and must
	// not count as a missing round.
	start := int64(1_700_000_100) // a multiple of 300
	path := filepath.Join(t.TempDir(), "now.sprrd")
	EnsureDataFile(path, layout(3), start+300)
	for ts := start + 300; ts <= start+900; ts += 300 {
		if _, err := RecordRound(path, ts, []float64{0.01, 0.02, 0.03}, 3); err != nil {
			t.Fatal(err)
		}
	}
	now := start + 900 + 121 // two minutes into the next step
	series, err := ReadSeries(path, now-900, now, 300)
	if err != nil {
		t.Fatal(err)
	}
	last := series.RowEndUnixSeconds[len(series.RowEndUnixSeconds)-1]
	if last != start+900 || series.EndUnixSeconds != start+900 {
		t.Fatalf("rows end at %d (series end %d); the step ending %d is still in progress", last, series.EndUnixSeconds, start+1200)
	}
	for i := range series.RowEndUnixSeconds {
		if math.IsNaN(series.MedianSeconds[i]) && series.RowEndUnixSeconds[i] > start {
			t.Fatalf("row ending %d has no data", series.RowEndUnixSeconds[i])
		}
	}
}

func TestARoundNotAfterTheLastOneSaysTheClockMayHaveGoneBack(t *testing.T) {
	path := filepath.Join(t.TempDir(), "target.rrd")
	archives := []config.Archive{{ConsolidationFunction: "AVERAGE", XFilesFactor: 0.5, StepsPerRow: 1, Rows: 10}}
	layout := Layout{StepSeconds: 300, PingsPerRound: 3, Archives: archives}
	if _, err := EnsureDataFile(path, layout, 1_700_000_100); err != nil {
		t.Fatal(err)
	}
	roundTripTimesSeconds := []float64{0.01, 0.02, 0.03}
	if _, err := RecordRound(path, 1_700_000_100, roundTripTimesSeconds, 3); err != nil {
		t.Fatal(err)
	}
	_, err := RecordRound(path, 1_700_000_100, roundTripTimesSeconds, 3)
	if !errors.Is(err, rrd.ErrUpdateNotAfterLastUpdate) || !strings.Contains(err.Error(), "(did the system clock move backward?)") {
		t.Fatalf("err = %v", err)
	}
}

// The rows of a window that precede the first round of a target do not
// count as missing rounds.
func TestRowsBeforeTheFirstRoundDoNotCount(t *testing.T) {
	start := int64(1_700_000_100) // a multiple of 300
	path := filepath.Join(t.TempDir(), "new.sprrd")
	EnsureDataFile(path, layout(3), start+300)
	for ts := start + 300; ts <= start+900; ts += 300 {
		if _, err := RecordRound(path, ts, []float64{0.01, 0.02, 0.03}, 3); err != nil {
			t.Fatal(err)
		}
	}
	// After a gap, the step of the first new round is unknown under the
	// rules of rrdtool, because the gap is longer than the heartbeat. The
	// round after it fills its step.
	for _, ts := range []int64{start + 1800, start + 2100} {
		if _, err := RecordRound(path, ts, []float64{0.01, 0.02, 0.03}, 3); err != nil {
			t.Fatal(err)
		}
	}
	series, err := ReadSeries(path, start-3600, start+2100, 300)
	if err != nil {
		t.Fatal(err)
	}
	if series.DataStartUnixSeconds != start {
		t.Fatalf("the data starts at %d, want %d", series.DataStartUnixSeconds, start)
	}
	summary := SummarizeSeries(series)
	// The window after the first round holds the seven steps that end from
	// start+300 to start+2100. Three of them are unknown.
	if summary.RoundsInWindow != 7 || summary.PacketLossPercent.CountOfNumbers != 4 {
		t.Fatalf("%d rounds in the window with %d measured, want 7 with 4 measured",
			summary.RoundsInWindow, summary.PacketLossPercent.CountOfNumbers)
	}
}

// When the archives do not contain the start of the data, all rows of a
// window count.
func TestRowsCountWhenTheDataIsOlderThanTheArchives(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.sprrd")
	small := Layout{StepSeconds: 300, PingsPerRound: 3, Archives: []config.Archive{
		{ConsolidationFunction: "AVERAGE", XFilesFactor: 0.5, StepsPerRow: 1, Rows: 4},
	}}
	start := int64(1_700_000_100)
	EnsureDataFile(path, small, start+300)
	for ts := start + 300; ts <= start+3000; ts += 300 {
		if _, err := RecordRound(path, ts, []float64{0.01, 0.02, 0.03}, 3); err != nil {
			t.Fatal(err)
		}
	}
	series, err := ReadSeries(path, start+1800, start+3000, 300)
	if err != nil {
		t.Fatal(err)
	}
	if series.DataStartUnixSeconds != 0 || series.RowsBeforeData() != 0 {
		t.Fatalf("the data starts before the archive, but DataStartUnixSeconds is %d", series.DataStartUnixSeconds)
	}
}
