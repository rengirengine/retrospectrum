// Package nanstats summarizes float64 series in which NaN represents a
// missing value, such as a lost ping or a gap in stored data. Summaries
// contain the count, the sum, the sum of squares, the minimum and the
// maximum of the values that are not NaN.
package nanstats

import "math"

// Summary contains statistics of the values in a series that are not NaN.
type Summary struct {
	// CountOfNumbers is the number of entries that are not NaN. Infinities
	// are counted.
	CountOfNumbers int
	// Sum is 0 when CountOfNumbers is 0.
	Sum float64
	// SumOfSquares is 0 when CountOfNumbers is 0.
	SumOfSquares float64
	// Minimum is positive infinity when CountOfNumbers is 0.
	Minimum float64
	// Maximum is negative infinity when CountOfNumbers is 0.
	Maximum float64
}

// Mean returns Sum divided by CountOfNumbers, or NaN for an empty summary.
func (summary Summary) Mean() float64 {
	if summary.CountOfNumbers == 0 {
		return math.NaN()
	}
	return summary.Sum / float64(summary.CountOfNumbers)
}

// PopulationStandardDeviation returns the standard deviation of the numbers
// (dividing by N, as rrdtool's STDEV does), or NaN for an empty summary.
// The computed variance of nearly constant data can be slightly negative
// because of rounding. Such variances are clamped to zero.
func (summary Summary) PopulationStandardDeviation() float64 {
	if summary.CountOfNumbers == 0 {
		return math.NaN()
	}
	mean := summary.Sum / float64(summary.CountOfNumbers)
	variance := summary.SumOfSquares/float64(summary.CountOfNumbers) - mean*mean
	if variance < 0 {
		variance = 0
	}
	return math.Sqrt(variance)
}

// Summarize returns the Summary of the numbers in values. Infinities are
// counted as numbers. All NaN bit patterns are skipped.
func Summarize(values []float64) Summary {
	summary := Summary{Minimum: math.Inf(1), Maximum: math.Inf(-1)}
	for _, value := range values {
		if math.IsNaN(value) {
			continue
		}
		summary.CountOfNumbers++
		summary.Sum += value
		summary.SumOfSquares += value * value
		summary.Minimum = lowerOf(summary.Minimum, value)
		summary.Maximum = higherOf(summary.Maximum, value)
	}
	return summary
}

// lowerOf returns candidate when it is lower than current. Otherwise, it
// returns current.
func lowerOf(current float64, candidate float64) float64 {
	if candidate < current {
		return candidate
	}
	return current
}

// higherOf returns candidate when it is higher than current. Otherwise, it
// returns current.
func higherOf(current float64, candidate float64) float64 {
	if candidate > current {
		return candidate
	}
	return current
}
