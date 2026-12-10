// Package jsonnumber converts numbers between Go and JSON. Unknown values
// are NaN in Go and null in JSON. The JSON syntax does not include NaN or
// infinity. Therefore, retrospectrum writes unknown numbers as null in all
// documents, never as 0.
package jsonnumber

import "math"

// NullWhenNotFinite returns nil for NaN and for positive or negative
// infinity. It returns a pointer to value for other values.
func NullWhenNotFinite(value float64) *float64 {
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return nil
	}
	return &value
}

// NullsWhenNotFinite converts each value with NullWhenNotFinite. The result
// for an empty or nil slice is an empty list. encoding/json encodes it as
// [] instead of null.
func NullsWhenNotFinite(values []float64) []*float64 {
	nullableValues := make([]*float64, len(values))
	for index, value := range values {
		nullableValues[index] = NullWhenNotFinite(value)
	}
	return nullableValues
}

// NaNWhenNull returns NaN for a JSON null (nil) and the number otherwise.
func NaNWhenNull(value *float64) float64 {
	if value == nil {
		return math.NaN()
	}
	return *value
}

// NaNsWhenNull converts the values with NaNWhenNull.
func NaNsWhenNull(values []*float64) []float64 {
	numbers := make([]float64, len(values))
	for index, value := range values {
		numbers[index] = NaNWhenNull(value)
	}
	return numbers
}
