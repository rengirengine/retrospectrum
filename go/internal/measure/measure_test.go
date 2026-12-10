package measure

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"testing"
)

// num is a number in the fixture. In JSON, it is a number, null for unknown
// values, or the string "inf" for positive infinity.
type num struct{ v float64 }

func (n *num) UnmarshalJSON(b []byte) error {
	switch string(b) {
	case "null":
		n.v = math.NaN()
		return nil
	case `"inf"`:
		n.v = math.Inf(1)
		return nil
	}
	return json.Unmarshal(b, &n.v)
}

type vector struct {
	Name        string  `json:"name"`
	Pings       int     `json:"pings"`
	RTTs        []num   `json:"rtts"`
	Loss        int     `json:"loss"`
	LossPercent float64 `json:"loss_percent"`
	Median      num     `json:"median"`
	Update      []num   `json:"update"`
}

func loadVectors(t *testing.T) []vector {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "tests", "fixtures", "measure_vectors.json"))
	if err != nil {
		t.Fatal(err)
	}
	var f struct {
		Cases []vector `json:"cases"`
	}
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatal(err)
	}
	if len(f.Cases) < 10 {
		t.Fatalf("fixture has only %d cases", len(f.Cases))
	}
	return f.Cases
}

func same(a, b float64) bool { return a == b || math.IsNaN(a) && math.IsNaN(b) }

func TestSharedFixture(t *testing.T) {
	for _, c := range loadVectors(t) {
		t.Run(c.Name, func(t *testing.T) {
			rtts := make([]float64, len(c.RTTs))
			for i, r := range c.RTTs {
				rtts[i] = r.v
			}
			s := Summarize(rtts, c.Pings)
			if s.LostPings != c.Loss {
				t.Fatalf("loss %d want %d", s.LostPings, c.Loss)
			}
			if s.PacketLossPercent() != c.LossPercent {
				t.Fatalf("loss%% %v want %v", s.PacketLossPercent(), c.LossPercent)
			}
			if !same(s.MedianSeconds, c.Median.v) {
				t.Fatalf("median %v want %v", s.MedianSeconds, c.Median.v)
			}
			u := s.DataSourceValues()
			if len(u) != len(c.Update) || len(u) != c.Pings+3 {
				t.Fatalf("update has %d values, want %d", len(u), len(c.Update))
			}
			for i := range u {
				if !same(u[i], c.Update[i].v) {
					t.Fatalf("update[%d] (%s) = %v want %v; full %v", i, DataSourceNames(c.Pings)[i], u[i], c.Update[i].v, u)
				}
			}
		})
	}
}

func TestSummarizeDoesNotMutateInput(t *testing.T) {
	in := []float64{0.3, 0.1, math.NaN(), 0.2}
	cp := append([]float64(nil), in...)
	Summarize(in, 4)
	for i := range in {
		if !same(in[i], cp[i]) {
			t.Fatalf("input mutated: %v", in)
		}
	}
}

func TestDSNames(t *testing.T) {
	got := DataSourceNames(3)
	want := []string{"uptime", "loss", "median", "ping1", "ping2", "ping3"}
	if len(got) != len(want) {
		t.Fatalf("%v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("%v want %v", got, want)
		}
	}
}

func TestInvariantsRandomized(t *testing.T) {
	// For any input, the ping columns start with floor(loss/2) NaNs. They
	// contain pings minus loss known values in ascending order. The median
	// is NaN exactly when every ping is lost.
	seed := uint64(88172645463325252)
	next := func() uint64 { seed ^= seed << 13; seed ^= seed >> 7; seed ^= seed << 17; return seed }
	for iter := 0; iter < 20000; iter++ {
		pings := 1 + int(next()%40)
		n := int(next() % uint64(pings+5))
		rtts := make([]float64, n)
		for i := range rtts {
			switch next() % 6 {
			case 0:
				rtts[i] = math.NaN()
			case 1:
				rtts[i] = -1
			default:
				rtts[i] = float64(next()%1000) / 1000
			}
		}
		s := Summarize(rtts, pings)
		u := s.DataSourceValues()
		cols := u[3:]
		lower := 0
		for lower < len(cols) && math.IsNaN(cols[lower]) && s.LostPings < pings {
			lower++
		}
		if s.LostPings < pings && lower != s.LostPings/2 {
			t.Fatalf("lower NaN run %d, want %d (loss %d) %v", lower, s.LostPings/2, s.LostPings, cols)
		}
		known := 0
		prev := math.Inf(-1)
		for _, v := range cols {
			if !math.IsNaN(v) {
				known++
				if v < prev {
					t.Fatalf("not sorted: %v", cols)
				}
				prev = v
			}
		}
		if known != pings-s.LostPings || u[1] != float64(s.LostPings) {
			t.Fatalf("known %d loss %d pings %d", known, s.LostPings, pings)
		}
		if s.LostPings == pings != math.IsNaN(s.MedianSeconds) {
			t.Fatalf("median %v with loss %d/%d", s.MedianSeconds, s.LostPings, pings)
		}
	}
}
