package nanstats

import (
	"math"
	"testing"
)

func TestEmptyInputAndAllNaN(t *testing.T) {
	allNaN := make([]float64, 37)
	for i := range allNaN {
		allNaN[i] = math.NaN()
	}
	for _, values := range [][]float64{nil, {}, {math.NaN()}, allNaN} {
		s := Summarize(values)
		if s.CountOfNumbers != 0 || s.Sum != 0 || s.SumOfSquares != 0 || !math.IsInf(s.Minimum, 1) || !math.IsInf(s.Maximum, -1) {
			t.Fatalf("Summarize(%d values) = %+v, want the empty summary", len(values), s)
		}
		if !math.IsNaN(s.Mean()) || !math.IsNaN(s.PopulationStandardDeviation()) {
			t.Fatal("mean and standard deviation of nothing must be NaN")
		}
	}
}

func TestKnownValues(t *testing.T) {
	// The values are round-trip times in seconds, with two lost pings.
	values := []float64{0.010, math.NaN(), 0.012, 0.011, math.NaN(), 0.013, 0.009, 0.011, 0.010}
	s := Summarize(values)
	if s.CountOfNumbers != 7 || s.Minimum != 0.009 || s.Maximum != 0.013 {
		t.Fatalf("got %+v", s)
	}
	if math.Abs(s.Mean()-0.076/7) > 1e-15 {
		t.Fatalf("Mean %v", s.Mean())
	}
}

func TestInfinitiesAreNumbersNotGaps(t *testing.T) {
	s := Summarize([]float64{1, math.Inf(1), 2, math.NaN(), 3, 4, 5, 6, 7})
	if s.CountOfNumbers != 8 || !math.IsInf(s.Maximum, 1) || s.Minimum != 1 || !math.IsInf(s.Sum, 1) {
		t.Fatalf("+Inf: %+v", s)
	}
	s = Summarize([]float64{math.Inf(-1), 1, math.Inf(1), 2, 3, 4, 5, 6, 7, 8, 9})
	if s.CountOfNumbers != 11 || !math.IsInf(s.Minimum, -1) || !math.IsInf(s.Maximum, 1) || !math.IsNaN(s.Sum) {
		t.Fatalf("-Inf and +Inf: %+v (Sum must be NaN because Inf + -Inf is undefined)", s)
	}
}

func TestEveryNaNBitPatternIsSkipped(t *testing.T) {
	signalling := math.Float64frombits(0x7ff0000000000001)
	negativeQuiet := math.Float64frombits(0xfff8000000000000)
	payload := math.Float64frombits(0x7ff8dead0000beef)
	s := Summarize([]float64{signalling, 2, negativeQuiet, 4, payload})
	if s.CountOfNumbers != 2 || s.Sum != 6 || s.SumOfSquares != 20 || s.Minimum != 2 || s.Maximum != 4 {
		t.Fatalf("got %+v", s)
	}
}

func TestStandardDeviationNeverNegativeForConstantInput(t *testing.T) {
	for _, constant := range []float64{0.1, 1e-3, 123.456, 1e8} {
		values := make([]float64, 1001)
		for i := range values {
			values[i] = constant
		}
		sd := Summarize(values).PopulationStandardDeviation()
		if math.IsNaN(sd) || sd < 0 || sd > constant*1e-6 {
			t.Fatalf("standard deviation of constant %v is %v", constant, sd)
		}
	}
}
