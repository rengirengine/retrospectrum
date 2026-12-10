package config

// The scheduling variables of a probe are step, pings and offset. The probe
// sends `pings` pings to each of its targets once per step, at offset within
// the step. The same rules apply to these variables in all sections where
// they may be written. Step and pings may be written in
// *** Database *** or in a probe section. Offset may be written in
// *** General *** or in a probe section.

import (
	"strconv"
	"strings"

	"retrospectrum/internal/probe"
)

// maximumStepSeconds is the longest step, about 34 years.
const maximumStepSeconds = 1 << 30

// readStepSeconds reads a step. A step is a whole number of seconds from 1
// to maximumStepSeconds. readStepSeconds reports the problem at position and
// returns false if the text is not a valid step.
func (builder *configurationBuilder) readStepSeconds(text string, position Position) (int, bool) {
	stepSeconds, err := strconv.Atoi(strings.TrimSpace(text))
	if err != nil || stepSeconds < 1 || stepSeconds > maximumStepSeconds {
		builder.fail(position, "step = %q: expected a whole number of seconds between 1 and %d", text, maximumStepSeconds)
		return 0, false
	}
	return stepSeconds, true
}

// readPingsPerRound reads the number of pings per round. The number must be
// whole and between 1 and probe.MaximumPingsPerTarget. readPingsPerRound
// reports the problem at position and returns false if the text is not such
// a number.
func (builder *configurationBuilder) readPingsPerRound(text string, position Position) (int, bool) {
	pingsPerRound, err := strconv.Atoi(strings.TrimSpace(text))
	if err != nil || pingsPerRound < 1 || pingsPerRound > probe.MaximumPingsPerTarget {
		builder.fail(position, "pings = %q: expected a whole number between 1 and %d", text, probe.MaximumPingsPerTarget)
		return 0, false
	}
	return pingsPerRound, true
}

// checkOffset reports a problem at position when offset is not valid.
func (builder *configurationBuilder) checkOffset(offset string, position Position) {
	if !validOffset(offset) {
		builder.fail(position, "offset = %q: expected a percentage of the step (\"50%%\") or \"random\"", offset)
	}
}

// validOffset returns true if offset is "random" or a percentage of the
// step from 0% to 100%.
func validOffset(offset string) bool {
	if offset == "random" {
		return true
	}
	percentText, isPercentage := strings.CutSuffix(offset, "%")
	if !isPercentage {
		return false
	}
	percent, err := strconv.Atoi(percentText)
	return err == nil && percent >= 0 && percent <= 100
}
