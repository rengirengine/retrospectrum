package rrd

import (
	"bytes"
	"encoding/json"
	"math"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
)

// TestElixirReferenceDifferential applies the same random updates, most of
// them between step boundaries, to this package and to
// tests/rrdref/rrdref.exs, which is an independent port of rrd_update.c from
// rrdtool. The archive rows and the PDP and CDP scratch values of both ports
// must be equal bit for bit.
func TestElixirReferenceDifferential(t *testing.T) {
	elixir, err := exec.LookPath("elixir")
	if err != nil {
		t.Skip("elixir not available")
	}
	script := filepath.Join("..", "..", "..", "tests", "rrdref", "rrdref.exs")
	if _, err := os.Stat(script); err != nil {
		t.Fatalf("reference model missing: %v", err)
	}

	rng := rand.New(rand.NewSource(271828))
	type scenario struct {
		Step    int64            `json:"step"`
		Start   int64            `json:"start"`
		DS      []map[string]any `json:"ds"`
		RRA     []map[string]any `json:"rra"`
		Updates [][2]any         `json:"updates"`
	}
	var scens []scenario
	var dbs []*Database
	for i := 0; i < 250; i++ {
		step := []int64{1, 7, 60, 300}[rng.Intn(4)]
		start := int64(rng.Intn(100000)) + 1
		spec := Definition{StepSeconds: step, StartUnixSeconds: start}
		sc := scenario{Step: step, Start: start}
		for d := 0; d < 1+rng.Intn(3); d++ {
			hb := step*int64(1+rng.Intn(3)) + int64(rng.Intn(int(step)+1))
			if rng.Intn(6) == 0 {
				hb = 1 + int64(rng.Intn(int(step)+1)) // heartbeat usually shorter than the step, at most one second longer
			}
			lo, hi := nan, nan
			if rng.Intn(3) == 0 {
				lo, hi = -5, 500
			}
			spec.DataSources = append(spec.DataSources, DataSource{Name: "d" + strconv.Itoa(d), HeartbeatSeconds: hb, Minimum: lo, Maximum: hi})
			sc.DS = append(sc.DS, map[string]any{"hb": hb, "min": hexf(lo), "max": hexf(hi)})
		}
		for r := 0; r < 1+rng.Intn(5); r++ {
			a := Archive{ConsolidationFunction: ConsolidationFunction(rng.Intn(4)), XFilesFactor: []float64{0, 0.3, 0.5, 0.99}[rng.Intn(4)], StepsPerRow: []int{1, 2, 3, 5, 12}[rng.Intn(5)], Rows: 3 + rng.Intn(200)}
			spec.Archives = append(spec.Archives, a)
			sc.RRA = append(sc.RRA, map[string]any{"cf": a.ConsolidationFunction.String(), "xff": hexf(a.XFilesFactor), "steps": a.StepsPerRow, "rows": a.Rows})
		}
		db := mustNew(t, spec)
		ts := start
		for u := 0; u < 1+rng.Intn(300); u++ {
			switch rng.Intn(10) {
			case 0:
				ts += 1 + int64(rng.Intn(int(5*step)+1)) // long gaps
			case 1:
				ts++ // sub-step updates
			default:
				ts += 1 + int64(rng.Intn(int(step)+1))
			}
			vals := make([]float64, len(spec.DataSources))
			hv := make([]string, len(spec.DataSources))
			for k := range vals {
				switch rng.Intn(9) {
				case 0:
					vals[k] = nan
				case 1:
					vals[k] = 1000 // out of range for data sources with bounds
				case 2:
					vals[k] = -rng.Float64() * 3
				default:
					vals[k] = rng.ExpFloat64() * 40
				}
				hv[k] = hexf(vals[k])
			}
			mustUpdate(t, db, ts, vals...)
			sc.Updates = append(sc.Updates, [2]any{ts, hv})
		}
		scens = append(scens, sc)
		dbs = append(dbs, db)
	}

	in, _ := json.Marshal(map[string]any{"scenarios": scens})
	cmd := exec.Command(elixir, script)
	cmd.Stdin = bytes.NewReader(in)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("reference model failed: %v\n%s", err, stderr.String())
	}
	var res struct {
		Results []struct {
			Last   int64              `json:"last"`
			PDP    []map[string]any   `json:"pdp"`
			CDP    [][]map[string]any `json:"cdp"`
			CurRow []int              `json:"cur_row"`
			Rows   [][][]string       `json:"rows"`
		} `json:"results"`
	}
	if err := json.Unmarshal(out, &res); err != nil {
		t.Fatalf("bad reference output: %v", err)
	}
	if len(res.Results) != len(dbs) {
		t.Fatalf("%d results for %d scenarios", len(res.Results), len(dbs))
	}
	for i, r := range res.Results {
		db := dbs[i]
		fail := func(format string, args ...any) {
			t.Helper()
			t.Fatalf("scenario %d (step %d start %d, %d updates): "+format,
				append([]any{i, scens[i].Step, scens[i].Start, len(scens[i].Updates)}, args...)...)
		}
		if r.Last != db.last {
			fail("last_update %d want %d", db.last, r.Last)
		}
		for d, p := range r.PDP {
			if db.pdp[d].unknownSec != int64(p["unk"].(float64)) || !sameBits(db.pdp[d].value, parseHex(t, p["val"].(string))) {
				fail("pdp[%d] = %+v want %v", d, db.pdp[d], p)
			}
		}
		for a := range r.CDP {
			if db.curRow[a] != r.CurRow[a] {
				fail("cur_row[%d] = %d want %d", a, db.curRow[a], r.CurRow[a])
			}
			for d, c := range r.CDP[a] {
				g := db.cdp[a][d]
				if !sameBits(g.value, parseHex(t, c["val"].(string))) || g.unknownPDPs != int64(c["unk"].(float64)) ||
					!sameBits(g.primary, parseHex(t, c["pri"].(string))) || !sameBits(g.secondary, parseHex(t, c["sec"].(string))) {
					fail("cdp[%d][%d] = %+v want %v", a, d, g, c)
				}
			}
			row := make([]float64, len(db.ds))
			for ri, want := range r.Rows[a] {
				if err := db.store.read(a, ri, row); err != nil {
					t.Fatal(err)
				}
				for d := range want {
					if !sameBits(row[d], parseHex(t, want[d])) {
						fail("archive %d (%s steps %d xff %v) row %d ds %d = %v want %v",
							a, db.rra[a].ConsolidationFunction, db.rra[a].StepsPerRow, db.rra[a].XFilesFactor, ri, d, row[d], parseHex(t, want[d]))
					}
				}
			}
		}
	}
}

func hexf(v float64) string {
	if math.IsNaN(v) {
		return "nan"
	}
	return strconv.FormatFloat(v, 'x', -1, 64)
}

func parseHex(t *testing.T, s string) float64 {
	t.Helper()
	v, err := strconv.ParseFloat(s, 64)
	if err != nil {
		t.Fatalf("bad float %q: %v", s, err)
	}
	return v
}

// sameBits returns true if a and b are both NaN or have the same bits. It
// treats negative zero and positive zero as different.
func sameBits(a, b float64) bool {
	if math.IsNaN(a) || math.IsNaN(b) {
		return math.IsNaN(a) && math.IsNaN(b)
	}
	return math.Float64bits(a) == math.Float64bits(b)
}
