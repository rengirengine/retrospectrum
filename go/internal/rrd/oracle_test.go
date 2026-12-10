package rrd

import (
	"math"
	"math/rand"
	"testing"
)

// TestAlignedOracleProperty compares Update with a model that does not use
// the internals of rrdtool. The model is sufficient because all updates are
// on PDP boundaries. In the model, each PDP covered by an update has the
// value of the update, unless that value is unknown or out of range, or the
// interval of the update is longer than the heartbeat. PDPs that ended
// before the database was created are unknown. Rows are NaN if more than xff
// multiplied by StepsPerRow of their PDPs are unknown. Otherwise, rows
// contain the average, minimum or maximum of their known PDPs, or their last
// PDP for LAST.
func TestAlignedOracleProperty(t *testing.T) {
	rng := rand.New(rand.NewSource(1999))
	for iter := 0; iter < 400; iter++ {
		step := []int64{1, 10, 60, 300}[rng.Intn(4)]
		hb := step * []int64{1, 2, 3}[rng.Intn(3)]
		lo, hi := nan, nan
		if rng.Intn(2) == 0 {
			lo, hi = 0, 1000
		}
		startIdx := int64(1 + rng.Intn(40))
		var rras []Archive
		for n := 1 + rng.Intn(5); n > 0; n-- {
			rras = append(rras, Archive{
				ConsolidationFunction: ConsolidationFunction(rng.Intn(4)),
				XFilesFactor:          []float64{0, 0.25, 0.5, 0.75, 0.9}[rng.Intn(5)],
				StepsPerRow:           []int{1, 2, 3, 4, 6, 12}[rng.Intn(6)],
				Rows:                  2000,
			})
		}
		db := mustNew(t, Definition{StepSeconds: step, StartUnixSeconds: startIdx * step, DataSources: []DataSource{{Name: "v", HeartbeatSeconds: hb, Minimum: lo, Maximum: hi}}, Archives: rras})

		pdp := map[int64]float64{} // value by PDP end index
		cur := startIdx
		for u := 0; u < 250; u++ {
			gap := int64(1)
			if rng.Intn(4) == 0 {
				gap += int64(rng.Intn(4))
			}
			next := cur + gap
			v := rng.Float64()*900 + 50
			switch rng.Intn(12) {
			case 0:
				v = nan
			case 1:
				v = 1e6 // out of range when the data source has bounds
			}
			mustUpdate(t, db, next*step, v)
			val := v
			if gap*step > hb || math.IsNaN(v) || (!math.IsNaN(hi) && v > hi) {
				val = nan
			}
			for k := cur + 1; k <= next; k++ {
				pdp[k] = val
			}
			cur = next
		}

		for ri, a := range rras {
			S := int64(a.StepsPerRow)
			first := (startIdx/S + 1) * S // first row boundary strictly after creation
			var want []float64
			for K := first; K <= cur; K += S {
				var known []float64
				unknown := 0
				for k := K - S + 1; k <= K; k++ {
					v, ok := pdp[k]
					if !ok || math.IsNaN(v) {
						unknown++
						continue
					}
					known = append(known, v)
				}
				if float64(unknown) > float64(S)*a.XFilesFactor {
					want = append(want, nan)
					continue
				}
				switch a.ConsolidationFunction {
				case Average:
					s := 0.0
					for _, v := range known {
						s += v
					}
					want = append(want, s/float64(len(known)))
				case Minimum:
					m := math.Inf(1)
					for _, v := range known {
						m = math.Min(m, v)
					}
					want = append(want, m)
				case Maximum:
					m := math.Inf(-1)
					for _, v := range known {
						m = math.Max(m, v)
					}
					want = append(want, m)
				case Last:
					v, ok := pdp[K]
					if !ok {
						v = nan
					}
					want = append(want, v)
				}
			}
			got := db.readArchive(t, ri, len(want))
			for i := range want {
				if !approxRel(got[i], want[i], 1e-9) {
					t.Fatalf("iter %d archive %d (%v xff %v steps %d, step %d hb %d start %d): row %d = %v want %v",
						iter, ri, a.ConsolidationFunction, a.XFilesFactor, a.StepsPerRow, step, hb, startIdx*step, i, got[i], want[i])
				}
			}
		}
	}
}

func approxRel(a, b, tol float64) bool {
	if math.IsNaN(a) || math.IsNaN(b) {
		return math.IsNaN(a) && math.IsNaN(b)
	}
	return math.Abs(a-b) <= tol*math.Max(1, math.Max(math.Abs(a), math.Abs(b)))
}
