package textfmt

import (
	"reflect"
	"strings"
	"testing"
)

func TestTableAlignsWordsLeftAndNumbersRight(t *testing.T) {
	var b strings.Builder
	columns := []Column{{Title: "target"}, {Title: "median ms", AlignRight: true}, {Title: "probe"}}
	rows := [][]string{{"Internet.Cloudflare", "12.0", "ICMP"}, {"Web.Apple", "123.4", "HTTP"}}
	if err := Table(&b, columns, rows); err != nil {
		t.Fatal(err)
	}
	want := "target               median ms  probe\n" +
		"Internet.Cloudflare       12.0  ICMP\n" +
		"Web.Apple                123.4  HTTP\n"
	if b.String() != want {
		t.Fatalf("got:\n%s\nwant:\n%s", b.String(), want)
	}
}

func TestTableCountsRunesAndNeverLeavesTrailingSpaces(t *testing.T) {
	var b strings.Builder
	columns := []Column{{Title: "unit"}, {Title: "note"}}
	// "µs" has two runes but three bytes. The short row lacks its last cell.
	Table(&b, columns, [][]string{{"µs", "micro"}, {"milliseconds"}})
	lines := strings.Split(strings.TrimSuffix(b.String(), "\n"), "\n")
	if lines[1] != "µs            micro" {
		t.Errorf("rune-counted padding: %q", lines[1])
	}
	for _, line := range lines {
		if strings.HasSuffix(line, " ") {
			t.Errorf("trailing space in %q", line)
		}
	}
}

func TestWrap(t *testing.T) {
	for _, c := range []struct {
		text  string
		width int
		want  []string
	}{
		{"aaa bbb ccc", 7, []string{"aaa bbb", "ccc"}},
		{"  spaced   out  ", 20, []string{"spaced out"}},
		{"a verylongword b", 5, []string{"a", "verylongword", "b"}}, // the long word is not cut
		{"", 10, nil},
		{"ünïcödé wörds", 7, []string{"ünïcödé", "wörds"}},
	} {
		if got := Wrap(c.text, c.width); !reflect.DeepEqual(got, c.want) {
			t.Errorf("Wrap(%q, %d) = %q, want %q", c.text, c.width, got, c.want)
		}
	}
}

func TestMilliseconds(t *testing.T) {
	// The expected texts have enough digits to distinguish LAN times,
	// without noise on slow links.
	for value, want := range map[float64]string{
		0.0523: "0.052", 0.9996: "1.00", 1.234: "1.23", 9.996: "10.0", 12.34: "12.3", 123.45: "123.5", 0: "0.000",
	} {
		if got := Milliseconds(value); got != want {
			t.Errorf("Milliseconds(%v) = %q, want %q", value, got, want)
		}
	}
}

func TestDuration(t *testing.T) {
	// Days are used only for spans of at least two days.
	for seconds, want := range map[int64]string{
		1: "1 second", 45: "45 seconds", 90: "1.5 minutes", 3600: "1 hour", 7200: "2 hours",
		86400: "24 hours", 172800: "2 days", 302400: "3.5 days", 604800: "7 days", 15552000: "180 days",
	} {
		if got := Duration(seconds); got != want {
			t.Errorf("Duration(%d) = %q, want %q", seconds, got, want)
		}
	}
	for seconds, want := range map[int64]string{300: "5-minute", 3600: "1-hour", 43200: "12-hour", 86400: "24-hour"} {
		if got := DurationAdjective(seconds); got != want {
			t.Errorf("DurationAdjective(%d) = %q, want %q", seconds, got, want)
		}
	}
}

func TestValueWithUnit(t *testing.T) {
	for _, c := range [][3]string{
		{"1.5", "seconds", "1.5 seconds"}, {"1", "seconds", "1 second"}, {"56", "bytes", "56 bytes"},
		{"automatic", "", "automatic"}, {"", "seconds", ""},
	} {
		if got := ValueWithUnit(c[0], c[1]); got != c[2] {
			t.Errorf("ValueWithUnit(%q, %q) = %q, want %q", c[0], c[1], got, c[2])
		}
	}
}
