package main

import (
	"strings"
	"testing"
	"time"
)

func TestMomentsMayBeRelativeToNow(t *testing.T) {
	now := time.Date(2024, 12, 5, 9, 30, 0, 0, time.Local)
	startOfToday := time.Date(2024, 12, 5, 0, 0, 0, 0, time.Local)
	tests := []struct {
		text string
		want time.Time
	}{
		{"now", now},
		{"today", startOfToday},
		{"yesterday", startOfToday.AddDate(0, 0, -1)},
		// A time of day is the latest such time that is not after now.
		{"08:00", time.Date(2024, 12, 5, 8, 0, 0, 0, time.Local)},
		{"14:00", time.Date(2024, 12, 4, 14, 0, 0, 0, time.Local)},
		{"09:30:00", now},
		{"2d", now.Add(-48 * time.Hour)},
		{"90m ago", now.Add(-90 * time.Minute)},
		// Numbers without a unit are Unix seconds, not spans.
		{"1733390000", time.Unix(1733390000, 0)},
		{"2024-12-01", time.Date(2024, 12, 1, 0, 0, 0, 0, time.Local)},
		{"2024-12-01 14:05", time.Date(2024, 12, 1, 14, 5, 0, 0, time.Local)},
	}
	for _, test := range tests {
		got, err := parseMoment(test.text, now)
		if err != nil {
			t.Errorf("parseMoment(%q): %v", test.text, err)
			continue
		}
		if !got.Equal(test.want) {
			t.Errorf("parseMoment(%q) = %v, want %v", test.text, got, test.want)
		}
	}
	_, err := parseMoment("last tuesday", now)
	if err == nil || !strings.Contains(err.Error(), "yesterday, 14:00") {
		t.Errorf("parseMoment of an unknown format: %v", err)
	}
}
