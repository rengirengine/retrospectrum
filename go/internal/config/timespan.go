package config

// SmokePing configurations contain time spans such as "3h" or "10d".
// retrospectrum accepts the same spans on the command line, for example in
// `retro show --last 3h`.

import (
	"fmt"
	"strconv"
	"strings"
)

// maximumTimeSpanSeconds is the longest time span, 100 years.
const maximumTimeSpanSeconds = 100 * 365 * 86400

// ParseTimeSpan converts SmokePing time spans ("90", "45m", "3h", "10d",
// "2w", "1y") into seconds.
func ParseTimeSpan(text string) (int64, error) {
	span := strings.TrimSpace(text)
	if span == "" {
		return 0, fmt.Errorf("time span %q is empty", text)
	}
	numberText := span
	unitSeconds := int64(1) // numbers without a unit are in seconds
	lastCharacterSeconds, endsInUnit := timeSpanUnitSeconds(span[len(span)-1])
	if endsInUnit {
		numberText = span[:len(span)-1]
		unitSeconds = lastCharacterSeconds
	}
	number, err := strconv.ParseInt(numberText, 10, 64)
	if err != nil || number < 1 || number > maximumTimeSpanSeconds/unitSeconds {
		return 0, fmt.Errorf("time span %q: expected a positive number with an optional unit s, m, h, d, w or y (e.g. 3h, 10d)",
			text)
	}
	return number * unitSeconds, nil
}

// timeSpanUnitSeconds returns the number of seconds in a time span unit, or
// false for a character that is not a unit.
func timeSpanUnitSeconds(unit byte) (int64, bool) {
	switch unit {
	case 's':
		return 1, true
	case 'm':
		return 60, true
	case 'h':
		return 3600, true
	case 'd':
		return 86400, true
	case 'w':
		return 7 * 86400, true
	case 'y':
		return 365 * 86400, true
	}
	return 0, false
}
