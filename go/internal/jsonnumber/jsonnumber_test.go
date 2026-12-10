package jsonnumber

import (
	"encoding/json"
	"math"
	"testing"
)

func TestNullWhenNotFinite(t *testing.T) {
	for _, value := range []float64{math.NaN(), math.Inf(1), math.Inf(-1)} {
		if nullable := NullWhenNotFinite(value); nullable != nil {
			t.Errorf("NullWhenNotFinite(%v) = %v, want nil", value, *nullable)
		}
	}
	nullable := NullWhenNotFinite(1.5)
	if nullable == nil || *nullable != 1.5 {
		t.Fatalf("NullWhenNotFinite(1.5) = %v, want 1.5", nullable)
	}
}

func TestNullsWhenNotFinite(t *testing.T) {
	nullables := NullsWhenNotFinite([]float64{0.001, math.NaN()})
	encoded, err := json.Marshal(nullables)
	if err != nil {
		t.Fatal(err)
	}
	if string(encoded) != "[0.001,null]" {
		t.Fatalf("NullsWhenNotFinite([0.001, NaN]) encodes as %s, want [0.001,null]", encoded)
	}
}

func TestNullsWhenNotFiniteWritesNoValuesAsAnEmptyList(t *testing.T) {
	encoded, err := json.Marshal(NullsWhenNotFinite(nil))
	if err != nil {
		t.Fatal(err)
	}
	if string(encoded) != "[]" {
		t.Fatalf("NullsWhenNotFinite(nil) encodes as %s, want []", encoded)
	}
}

func TestNaNsWhenNull(t *testing.T) {
	known := 2.5
	numbers := NaNsWhenNull([]*float64{&known, nil})
	if len(numbers) != 2 || numbers[0] != 2.5 || !math.IsNaN(numbers[1]) {
		t.Fatalf("NaNsWhenNull([2.5, null]) = %v, want [2.5 NaN]", numbers)
	}
	if !math.IsNaN(NaNWhenNull(nil)) {
		t.Errorf("NaNWhenNull(nil) is not NaN")
	}
}
