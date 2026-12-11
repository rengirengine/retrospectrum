package alertpattern

import (
	"math"
	"math/rand"
	"strings"
	"testing"
)

var U = math.NaN()

func mustParse(t *testing.T, kind Kind, text string) *Pattern {
	t.Helper()
	p, err := Parse(kind, text)
	if err != nil {
		t.Fatalf("Parse(%s, %q): %v", kind, text, err)
	}
	return p
}

func TestParseAcceptsSmokePingSyntax(t *testing.T) {
	for _, c := range []struct {
		kind Kind
		text string
	}{
		{KindPacketLossPercent, ">0%,*12*,>0%,*12*,>0%"},
		{KindPacketLossPercent, "==0%,==0%,==0%,==U,>0%,>0%,>0%"},
		{KindPacketLossPercent, "==S , >0% ,>0%"},
		{KindMedianRoundTripTimeMilliseconds, "<10,<10,<10,<10,<10,<100,>100,>100,>100"},
		{KindMedianRoundTripTimeMilliseconds, ">=12.5, <=3, !=U, ==U"},
		{KindPacketLossPercent, ">50%"},
	} {
		mustParse(t, c.kind, c.text)
	}
}

func TestParseRejectsWithPreciseMessages(t *testing.T) {
	for _, c := range []struct {
		kind       Kind
		text, want string
	}{
		{KindPacketLossPercent, ">0%,banana", `pattern element "banana"`},
		{KindPacketLossPercent, ">10", "thresholds in loss patterns are in percent (write >10%)"},
		{KindMedianRoundTripTimeMilliseconds, ">10%", "thresholds in rtt patterns are in milliseconds (write >10 without the percent sign)"},
		{KindPacketLossPercent, "", "empty pattern"},
		{KindPacketLossPercent, ">0%,,>0%", "empty element"},
		{KindPacketLossPercent, ">0%,==S", "==S (the start of measuring) is allowed only as the first element"},
		{KindPacketLossPercent, "!=S", "the start of measuring is written as ==S"},
		{KindPacketLossPercent, "*0*", "wildcard *0*"},
		{KindPacketLossPercent, "*12*", "must contain at least one element that is neither a wildcard nor ==S"},
		{KindPacketLossPercent, "<U", "U (unknown) can be used only with == and !="},
		{"jitter", ">1", `alert type "jitter" must be loss or rtt`},
	} {
		_, err := Parse(c.kind, c.text)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("Parse(%s, %q) error = %v, want %q", c.kind, c.text, err, c.want)
		}
	}
}

func TestMatchingSemantics(t *testing.T) {
	cases := []struct {
		kind     Kind
		pattern  string
		values   []float64
		complete bool
		want     bool
	}{
		// The last element is compared with the latest value.
		{KindPacketLossPercent, ">0%", []float64{0, 0, 5}, false, true},
		{KindPacketLossPercent, ">0%", []float64{5, 5, 0}, false, false},
		{KindPacketLossPercent, ">0%,>0%,>0%", []float64{5, 5}, true, false}, // too little history
		{KindPacketLossPercent, "==0%,==0%,==0%,==0%,>0%,>0%,>0%", []float64{0, 0, 0, 0, 5, 10, 15}, false, true},
		{KindPacketLossPercent, "==0%,==0%,==0%,==0%,>0%,>0%,>0%", []float64{0, 0, 0, 5, 5, 10, 15}, false, false},
		// Wildcards match from 0 to N values.
		{KindPacketLossPercent, ">0%,*2*,>0%", []float64{5, 5}, false, true},
		{KindPacketLossPercent, ">0%,*2*,>0%", []float64{5, 0, 0, 5}, false, true},
		{KindPacketLossPercent, ">0%,*2*,>0%", []float64{5, 0, 0, 0, 5}, false, false},
		{KindPacketLossPercent, ">0%,*12*,>0%,*12*,>0%", []float64{5, 0, 0, 0, 5, 0, 0, 0, 0, 0, 5}, false, true},
		// U is a value of its own. Comparisons with a number do not match it.
		{KindMedianRoundTripTimeMilliseconds, ">100", []float64{U}, false, false},
		{KindMedianRoundTripTimeMilliseconds, "==U", []float64{50, U}, false, true},
		{KindMedianRoundTripTimeMilliseconds, "!=U", []float64{U, 50}, false, true},
		{KindMedianRoundTripTimeMilliseconds, "<10,<10,>100", []float64{5, 7, 120}, false, true},
		{KindMedianRoundTripTimeMilliseconds, ">=100", []float64{100}, false, true},
		{KindMedianRoundTripTimeMilliseconds, "<=99.5", []float64{99.5}, false, true},
		// ==S matches only when the history is complete since the start.
		{KindPacketLossPercent, "==S,>0%,>0%", []float64{5, 5}, true, true},
		{KindPacketLossPercent, "==S,>0%,>0%", []float64{5, 5}, false, false},
		{KindPacketLossPercent, "==S,>0%,>0%", []float64{0, 5, 5}, true, false},
		{KindPacketLossPercent, "==S,*3*,>0%", []float64{0, 0, 5}, true, true},
	}
	for _, c := range cases {
		p := mustParse(t, c.kind, c.pattern)
		if got := p.Matches(History{Values: c.values, CompleteSinceStart: c.complete}); got != c.want {
			t.Errorf("%s %q on %v (complete %v): %v, want %v", c.kind, c.pattern, c.values, c.complete, got, c.want)
		}
	}
}

// matchesByEnumeration is an independent oracle for Matches. It checks
// every assignment of lengths to the wildcards by comparing the elements
// with the values one by one.
func matchesByEnumeration(p *Pattern, h History) bool {
	var wildcardIndexes []int
	for i, e := range p.Elements {
		if e.WildcardMaximum > 0 {
			wildcardIndexes = append(wildcardIndexes, i)
		}
	}
	lengths := make([]int, len(p.Elements))
	var try func(w int) bool
	try = func(w int) bool {
		if w < len(wildcardIndexes) {
			for n := 0; n <= p.Elements[wildcardIndexes[w]].WildcardMaximum; n++ {
				lengths[wildcardIndexes[w]] = n
				if try(w + 1) {
					return true
				}
			}
			return false
		}
		total := 0
		for i, e := range p.Elements {
			if e.WildcardMaximum == 0 && !e.IsStart {
				lengths[i] = 1
			}
			if e.IsStart {
				lengths[i] = 0
			}
			total += lengths[i]
		}
		if total > len(h.Values) {
			return false
		}
		position := len(h.Values) - total
		if p.Elements[0].IsStart && !(h.CompleteSinceStart && position == 0) {
			return false
		}
		for i, e := range p.Elements {
			if e.WildcardMaximum == 0 && !e.IsStart {
				if !e.accepts(h.Values[position]) {
					return false
				}
			}
			position += lengths[i]
		}
		return true
	}
	return try(0)
}

func TestMatchingAgreesWithEnumerationOracle(t *testing.T) {
	rng := rand.New(rand.NewSource(13))
	pieces := []string{">0%", "==0%", "<20%", ">=50%", "==U", "!=U", "*1*", "*2*", "*3*"}
	for iteration := 0; iteration < 20000; iteration++ {
		var elements []string
		if rng.Intn(5) == 0 {
			elements = append(elements, "==S")
		}
		for n := 1 + rng.Intn(6); n > 0; n-- {
			elements = append(elements, pieces[rng.Intn(len(pieces))])
		}
		elements = append(elements, []string{">0%", "==0%", "<50%"}[rng.Intn(3)])
		p, err := Parse(KindPacketLossPercent, strings.Join(elements, ","))
		if err != nil {
			t.Fatal(err)
		}
		values := make([]float64, rng.Intn(12))
		for i := range values {
			values[i] = []float64{0, 5, 30, 60, 100, U}[rng.Intn(6)]
		}
		h := History{Values: values, CompleteSinceStart: rng.Intn(2) == 0}
		if got, want := p.Matches(h), matchesByEnumeration(p, h); got != want {
			t.Fatalf("%q on %v (complete %v): Matches = %v, oracle = %v", p.Source, values, h.CompleteSinceStart, got, want)
		}
	}
}

// After a gap in measuring, the daemon leaves an alert unchanged while the
// pattern could still match with the unknown rounds before the gap. When
// the last element of the pattern does not accept the newest round, the
// pattern can never match. In that case, the daemon clears the alert at
// once.
func TestCouldMatchWithEarlierRounds(t *testing.T) {
	for _, c := range []struct {
		pattern              string
		values               []float64
		earlierRoundsUnknown bool
		want                 bool
	}{
		{">0%,*12*,>0%,*12*,>0%", []float64{5}, true, true},
		{">0%,*12*,>0%,*12*,>0%", []float64{5, 0, 5}, true, true},
		{">0%,*12*,>0%,*12*,>0%", []float64{5, 0}, true, false},
		{">0%,*12*,>0%,*12*,>0%", []float64{5}, false, false},
		{"==U,==U,==U", []float64{U}, true, true},
		{"==U,==U,==U", []float64{U, 0}, true, false},
		{"==U,==U,==U", []float64{}, true, true},
		{"==S,>0%", []float64{5}, true, false},
		{">0%", []float64{5}, false, true},
	} {
		p := mustParse(t, KindPacketLossPercent, c.pattern)
		h := History{Values: c.values, EarlierRoundsUnknown: c.earlierRoundsUnknown}
		if got := p.CouldMatchWithEarlierRounds(h); got != c.want {
			t.Errorf("%q on %v (earlier rounds unknown %v): CouldMatchWithEarlierRounds = %v, want %v",
				c.pattern, c.values, c.earlierRoundsUnknown, got, c.want)
		}
	}
}

// couldMatchByEnumeration prepends every combination of up to four rounds
// to the history, each round with one of the values that the test below
// uses in its histories. It returns true if the pattern matches one of
// these longer histories. Because wildcards may match zero rounds, the
// prefix requires at most one round per comparison. Four rounds are enough for
// the patterns of the test, which have at most four comparisons.
func couldMatchByEnumeration(p *Pattern, h History) bool {
	candidates := []float64{0, 5, 30, 60, 100, U}
	var try func(prefix []float64) bool
	try = func(prefix []float64) bool {
		values := append(append([]float64{}, prefix...), h.Values...)
		if p.Matches(History{Values: values, CompleteSinceStart: h.CompleteSinceStart && len(prefix) == 0}) {
			return true
		}
		if !h.EarlierRoundsUnknown || len(prefix) == 4 {
			return false
		}
		for _, candidate := range candidates {
			if try(append([]float64{candidate}, prefix...)) {
				return true
			}
		}
		return false
	}
	return try(nil)
}

func TestCouldMatchAgreesWithEnumerationOracle(t *testing.T) {
	rng := rand.New(rand.NewSource(17))
	pieces := []string{">0%", "==0%", "<20%", ">=50%", "==U", "!=U", "*1*", "*2*", "*3*"}
	for iteration := 0; iteration < 3000; iteration++ {
		var elements []string
		if rng.Intn(5) == 0 {
			elements = append(elements, "==S")
		}
		for n := 1 + rng.Intn(3); n > 0; n-- {
			elements = append(elements, pieces[rng.Intn(len(pieces))])
		}
		elements = append(elements, []string{">0%", "==0%", "<50%"}[rng.Intn(3)])
		p, err := Parse(KindPacketLossPercent, strings.Join(elements, ","))
		if err != nil {
			t.Fatal(err)
		}
		values := make([]float64, rng.Intn(6))
		for i := range values {
			values[i] = []float64{0, 5, 30, 60, 100, U}[rng.Intn(6)]
		}
		earlierRoundsUnknown := rng.Intn(3) != 0
		h := History{Values: values, CompleteSinceStart: !earlierRoundsUnknown && rng.Intn(2) == 0, EarlierRoundsUnknown: earlierRoundsUnknown}
		if got, want := p.CouldMatchWithEarlierRounds(h), couldMatchByEnumeration(p, h); got != want {
			t.Fatalf("%q on %v (earlier rounds unknown %v): CouldMatchWithEarlierRounds = %v, oracle = %v",
				p.Source, values, earlierRoundsUnknown, got, want)
		}
		if p.Matches(h) && !p.CouldMatchWithEarlierRounds(h) {
			t.Fatalf("%q on %v: matches, but CouldMatchWithEarlierRounds is false", p.Source, values)
		}
	}
}

func TestHistoryNeeded(t *testing.T) {
	if n := mustParse(t, KindPacketLossPercent, ">0%,*12*,>0%,*12*,>0%").HistoryRoundsNeeded(); n != 27 {
		t.Fatalf("HistoryNeeded = %d, want 3 + 2*12", n)
	}
	if n := mustParse(t, KindPacketLossPercent, "==S,>0%").HistoryRoundsNeeded(); n != 1 {
		t.Fatalf("HistoryNeeded = %d", n)
	}
}

func TestExplainInPlainEnglish(t *testing.T) {
	for _, c := range []struct {
		kind        Kind
		pattern     string
		mustContain []string
	}{
		{KindPacketLossPercent, ">0%,*12*,>0%,*12*,>0%", []string{"From oldest to newest", "packet loss above 0%", "up to 12 rounds with any value", "the latest round"}},
		{KindMedianRoundTripTimeMilliseconds, "<10,==U,>=100", []string{"a median round-trip time below 10 ms", "an unknown median (all pings were lost or data is missing)", "a median round-trip time of at least 100 ms"}},
		{KindPacketLossPercent, "==S,==0%", []string{"since measurements began", "0% packet loss"}},
		{KindMedianRoundTripTimeMilliseconds, ">100", []string{"The pattern matches when the latest round has a median round-trip time above 100 ms."}},
		// Repeated conditions are described once, with their count.
		{KindMedianRoundTripTimeMilliseconds, "<100,<100,<100,>100,>100,>100", []string{
			"From oldest to newest, a match requires 3 rounds with a median round-trip time below 100 ms, then 3 rounds with a median round-trip time above 100 ms. The sequence must end with the latest round."}},
		{KindPacketLossPercent, ">5%,>5%,*3*,<1%", []string{"2 rounds with packet loss above 5%, then up to 3 rounds with any value, then a round with packet loss below 1%. The sequence must end with the latest round."}},
		{KindPacketLossPercent, ">0%,>0%,>0%", []string{"The pattern matches when the 3 most recent rounds have packet loss above 0%."}},
		{KindPacketLossPercent, "==S,>10%,>10%", []string{"The pattern matches when the 2 rounds since measurements began have packet loss above 10%."}},
		{KindPacketLossPercent, "==S,*3*,>0%", []string{"From oldest to newest, a match requires up to 3 rounds with any value, then a round with packet loss above 0%. The sequence must cover every round since measurements began."}},
		{KindPacketLossPercent, "==S,==0%", []string{"The pattern matches when the only round since measurements began has 0% packet loss."}},
	} {
		text := mustParse(t, c.kind, c.pattern).Explain()
		for _, want := range c.mustContain {
			if !strings.Contains(text, want) {
				t.Errorf("Explain(%q) = %q, missing %q", c.pattern, text, want)
			}
		}
	}
}

func FuzzParse(f *testing.F) {
	f.Add(">0%,*12*,>0%")
	f.Add("==S,<10")
	f.Fuzz(func(t *testing.T, text string) {
		for _, kind := range []Kind{KindPacketLossPercent, KindMedianRoundTripTimeMilliseconds} {
			p, err := Parse(kind, text)
			if err != nil {
				continue
			}
			_ = p.Explain()
			h := History{Values: []float64{0, 5, U, 100}, CompleteSinceStart: true}
			if p.Matches(h) != matchesByEnumeration(p, h) {
				t.Fatalf("%q disagrees with the oracle", text)
			}
		}
	})
}
