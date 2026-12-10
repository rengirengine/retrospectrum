package suggest

import "testing"

func TestEditDistanceCountsATranspositionAsOneEdit(t *testing.T) {
	cases := []struct {
		first    string
		second   string
		distance int
	}{
		{first: "prot", second: "port", distance: 1},
		{first: "", second: "abc", distance: 3},
		{first: "kitten", second: "sitting", distance: 3},
	}
	for _, testCase := range cases {
		distance := EditDistance(testCase.first, testCase.second)
		if distance != testCase.distance {
			t.Errorf("EditDistance(%q, %q) = %d, want %d", testCase.first, testCase.second, distance, testCase.distance)
		}
	}
}

func TestDidYouMeanIgnoresCase(t *testing.T) {
	suggestion := DidYouMean("PING", []string{"ping"})
	if suggestion != ` (did you mean "ping"?)` {
		t.Fatalf("DidYouMean(PING) = %q", suggestion)
	}
}

func TestDidYouMeanNeedsADistanceBelowThreeAndBelowTheWordLength(t *testing.T) {
	cases := []struct {
		word       string
		candidates []string
		suggestion string
	}{
		{word: "ab", candidates: []string{"xy"}, suggestion: ""},
		{word: "confg", candidates: []string{"config"}, suggestion: ` (did you mean "config"?)`},
		{word: "probe.run_rnd", candidates: []string{"probe.run_round"}, suggestion: ` (did you mean "probe.run_round"?)`},
		{word: "zzzzzz", candidates: []string{"config"}, suggestion: ""},
		{word: "kitten", candidates: []string{"sitting"}, suggestion: ""},
		{word: "a", candidates: []string{"b"}, suggestion: ""},
	}
	for _, testCase := range cases {
		suggestion := DidYouMean(testCase.word, testCase.candidates)
		if suggestion != testCase.suggestion {
			t.Errorf("DidYouMean(%q, %q) = %q, want %q", testCase.word, testCase.candidates, suggestion, testCase.suggestion)
		}
	}
}

func TestDidYouMeanPrefersTheClosestAndThenTheFirstCandidate(t *testing.T) {
	closest := DidYouMean("timout", []string{"timer", "timeout"})
	if closest != ` (did you mean "timeout"?)` {
		t.Errorf("closest candidate: got %q", closest)
	}
	first := DidYouMean("cat", []string{"bat", "hat"})
	if first != ` (did you mean "bat"?)` {
		t.Errorf("equally close candidates: got %q", first)
	}
}
