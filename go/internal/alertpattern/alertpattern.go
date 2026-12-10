// Package alertpattern parses SmokePing's alert patterns and matches them
// against the recent rounds of a target.
//
// Alert patterns are comma-separated lists of elements. The elements are
// compared in order with the most recent rounds of one target. The last
// element is compared with the latest round.
//
//	>0%,*12*,>0%,*12*,>0%    loss in three rounds, with gaps of at most 12 rounds
//	<10,<10,>100             median rtt rose from below 10 ms to above 100 ms
//
// Patterns consist of comparisons, wildcards and the start marker ==S.
//
//	<X  <=X  >X  >=X  ==X  !=X   a value compared with X (percent for loss, milliseconds for rtt)
//	==U  !=U                     an unknown or a known value, respectively
//	*N*                          up to N rounds with any value
//	==S                          the start of measuring (allowed only as the first element)
package alertpattern

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
)

// Kind is the quantity that patterns are compared with, either the packet
// loss of a round in percent or its median round-trip time in milliseconds.
// The values of Kind are the alert types loss and rtt, spelled as in the
// configuration.
type Kind string

const (
	KindPacketLossPercent               Kind = "loss"
	KindMedianRoundTripTimeMilliseconds Kind = "rtt"
)

// ParseKind returns the Kind of the alert type text, which must be loss or
// rtt.
func ParseKind(text string) (Kind, error) {
	kind := Kind(text)
	if kind != KindPacketLossPercent && kind != KindMedianRoundTripTimeMilliseconds {
		return "", fmt.Errorf("alert type %q must be loss or rtt", text)
	}
	return kind, nil
}

// Operator is the operator of a comparison element, such as <= in <=5,
// which matches rounds with a value of at most 5.
type Operator string

const (
	OperatorEqual    Operator = "=="
	OperatorNotEqual Operator = "!="
	OperatorBelow    Operator = "<"
	OperatorAtMost   Operator = "<="
	OperatorAbove    Operator = ">"
	OperatorAtLeast  Operator = ">="
)

// operatorsLongestFirst returns the operators in the order in which
// parseElement compares them with the start of an element. "<=" precedes
// "<". Therefore, "<=5" is not parsed as "<" followed by "=5".
func operatorsLongestFirst() []Operator {
	return []Operator{OperatorEqual, OperatorNotEqual, OperatorAtMost, OperatorAtLeast, OperatorBelow, OperatorAbove}
}

// maximumWildcardRounds is the largest N allowed in a *N* wildcard.
const maximumWildcardRounds = 10000

// Element is one comma-separated part of a pattern.
type Element struct {
	// Operator is empty for wildcards and ==S.
	Operator Operator
	// Threshold is in percent for loss patterns and in milliseconds for rtt
	// patterns.
	Threshold float64
	// ComparesUnknown is true for ==U and !=U.
	ComparesUnknown bool
	// IsStart is true for ==S.
	IsStart bool
	// WildcardMaximum is the N of a *N* wildcard. It is 0 for other
	// elements.
	WildcardMaximum int
}

// Pattern is a parsed alert pattern.
type Pattern struct {
	Kind     Kind
	Source   string
	Elements []Element
}

// History contains the recent values of one target, oldest first. The
// values are packet losses in percent or median round-trip times in
// milliseconds, depending on the kind of the pattern. Unknown values are
// NaN.
type History struct {
	Values []float64
	// CompleteSinceStart is true when Values starts with the first round
	// after measuring started. Patterns that start with ==S match only when
	// it is true.
	CompleteSinceStart bool
	// EarlierRoundsUnknown is true when rounds measured before the first
	// entry of Values are missing from the history, for example after the
	// computer slept. CouldMatchWithEarlierRounds reads it. Matches ignores
	// it.
	EarlierRoundsUnknown bool
}

// Parse parses text as a pattern of the given kind.
func Parse(kind Kind, text string) (*Pattern, error) {
	_, err := ParseKind(string(kind))
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(text) == "" {
		return nil, errors.New("empty pattern")
	}
	pattern := &Pattern{Kind: kind, Source: text}
	for partIndex, writtenPart := range strings.Split(text, ",") {
		part := strings.TrimSpace(writtenPart)
		if part == "" {
			return nil, fmt.Errorf("empty element at position %d of pattern %q", partIndex+1, text)
		}
		element, err := parseElement(kind, part)
		if err != nil {
			return nil, err
		}
		if element.IsStart && partIndex != 0 {
			return nil, fmt.Errorf(
				"pattern element %q: ==S (the start of measuring) is allowed only as the first element", part)
		}
		pattern.Elements = append(pattern.Elements, element)
	}
	if pattern.comparisonCount() == 0 {
		return nil, fmt.Errorf("pattern %q must contain at least one element that is neither a wildcard nor ==S", text)
	}
	return pattern, nil
}

// comparisonCount returns the number of comparison elements. All elements
// except wildcards and ==S are comparisons.
func (pattern *Pattern) comparisonCount() int {
	count := 0
	for _, element := range pattern.Elements {
		if element.WildcardMaximum == 0 && !element.IsStart {
			count++
		}
	}
	return count
}

// parseElement parses one element of a pattern. The element is either a
// wildcard or an operator followed by a number, U or S.
func parseElement(kind Kind, part string) (Element, error) {
	isWildcard := strings.HasPrefix(part, "*") && strings.HasSuffix(part, "*") && len(part) >= 3
	if isWildcard {
		return parseWildcard(part)
	}
	for _, operator := range operatorsLongestFirst() {
		if strings.HasPrefix(part, string(operator)) {
			return parseComparison(kind, part, operator)
		}
	}
	return Element{}, fmt.Errorf(
		"pattern element %q is neither a comparison (>10%%, <=50, ==U), a wildcard (*12*) nor ==S", part)
}

// parseWildcard parses a *N* wildcard, which matches up to N rounds with
// any value.
func parseWildcard(part string) (Element, error) {
	maximumText := part[1 : len(part)-1]
	maximum, err := strconv.Atoi(maximumText)
	if err != nil || maximum < 1 || maximum > maximumWildcardRounds {
		reason := ""
		if err == nil && maximum == 0 {
			reason = " (wildcard *0* matches nothing)"
		}
		return Element{}, fmt.Errorf("pattern element %q: wildcard *%s* must be *N* with N between 1 and %d%s",
			part, maximumText, maximumWildcardRounds, reason)
	}
	return Element{WildcardMaximum: maximum}, nil
}

// parseComparison parses an element that starts with an operator. Such
// elements are ==S or comparisons with a number or with U (unknown).
func parseComparison(kind Kind, part string, operator Operator) (Element, error) {
	operand := strings.TrimSpace(part[len(operator):])
	switch operand {
	case "S":
		if operator != OperatorEqual {
			return Element{}, fmt.Errorf("pattern element %q: the start of measuring is written as ==S", part)
		}
		return Element{IsStart: true}, nil
	case "U":
		if operator != OperatorEqual && operator != OperatorNotEqual {
			return Element{}, fmt.Errorf("pattern element %q: U (unknown) can be used only with == and !=", part)
		}
		return Element{Operator: operator, ComparesUnknown: true}, nil
	}
	hasPercentSign := strings.HasSuffix(operand, "%")
	number := strings.TrimSuffix(operand, "%")
	threshold, err := strconv.ParseFloat(number, 64)
	if err != nil || math.IsNaN(threshold) || math.IsInf(threshold, 0) {
		return Element{}, fmt.Errorf("pattern element %q: %q is not a number", part, number)
	}
	if kind == KindPacketLossPercent && !hasPercentSign {
		return Element{}, fmt.Errorf("pattern element %q: thresholds in loss patterns are in percent (write %s%s%%)",
			part, operator, number)
	}
	if kind == KindMedianRoundTripTimeMilliseconds && hasPercentSign {
		return Element{}, fmt.Errorf(
			"pattern element %q: thresholds in rtt patterns are in milliseconds (write %s%s without the percent sign)",
			part, operator, number)
	}
	return Element{Operator: operator, Threshold: threshold}, nil
}

// accepts returns true if value satisfies the comparison element.
// Unknown values are NaN. They satisfy ==U and none of the other elements.
func (element Element) accepts(value float64) bool {
	isUnknown := math.IsNaN(value)
	if element.ComparesUnknown {
		return isUnknown == (element.Operator == OperatorEqual)
	}
	if isUnknown {
		return false
	}
	switch element.Operator {
	case OperatorEqual:
		return value == element.Threshold
	case OperatorNotEqual:
		return value != element.Threshold
	case OperatorBelow:
		return value < element.Threshold
	case OperatorAtMost:
		return value <= element.Threshold
	case OperatorAbove:
		return value > element.Threshold
	case OperatorAtLeast:
		return value >= element.Threshold
	}
	return false
}

// HistoryRoundsNeeded returns the largest number of rounds that a match of
// the pattern can cover. A match covers one round per comparison and up to
// N rounds per *N* wildcard. The daemon keeps at least this many rounds of
// history for the targets that have the alert.
func (pattern *Pattern) HistoryRoundsNeeded() int {
	rounds := 0
	for _, element := range pattern.Elements {
		switch {
		case element.WildcardMaximum > 0:
			rounds += element.WildcardMaximum
		case !element.IsStart:
			rounds++
		}
	}
	return rounds
}

// fitDecision is the result of fits for one element and one value position,
// as patternMatcher stores it. It is fitNotDecidedYet until fits has
// computed it.
type fitDecision byte

const (
	fitNotDecidedYet fitDecision = iota
	fitDoesNotFit
	fitFits
)

// patternMatcher searches a history for a match of a pattern. It stores the
// results of fits. The search would otherwise take time exponential in the
// number of wildcards.
type patternMatcher struct {
	elements []Element
	values   []float64
	// firstMatchingElement is 1 when the pattern starts with ==S and 0
	// otherwise. The ==S element does not match a value itself.
	firstMatchingElement int
	completeSinceStart   bool
	// earlierRoundsUnknown is true when comparisons may match the unknown
	// rounds before the first value.
	earlierRoundsUnknown bool
	// decisions[elementIndex][valueIndex+1] holds the result of
	// fits(elementIndex, valueIndex). The second index is shifted by one
	// because valueIndex is -1 for the position before the first value.
	decisions [][]fitDecision
}

// Matches returns true if the pattern matches the latest values of
// history.
func (pattern *Pattern) Matches(history History) bool {
	matcher := pattern.newMatcher(history, false)
	return matcher.fits(len(pattern.Elements)-1, len(history.Values)-1)
}

// CouldMatchWithEarlierRounds returns true if the pattern would match the
// latest values of history for some values of the unknown rounds before
// them. A pattern may fail to match the short history after a gap in
// measuring. It may still have matched with the missing rounds. The daemon
// neither raises nor clears the alert in that case. The result is true
// whenever Matches returns true. Both methods return the same result when
// history.EarlierRoundsUnknown is false.
func (pattern *Pattern) CouldMatchWithEarlierRounds(history History) bool {
	matcher := pattern.newMatcher(history, history.EarlierRoundsUnknown)
	return matcher.fits(len(pattern.Elements)-1, len(history.Values)-1)
}

// newMatcher prepares the search for a match of the pattern in history.
func (pattern *Pattern) newMatcher(history History, earlierRoundsUnknown bool) *patternMatcher {
	firstMatchingElement := 0
	if pattern.Elements[0].IsStart {
		firstMatchingElement = 1
	}
	decisions := make([][]fitDecision, len(pattern.Elements))
	for elementIndex := range decisions {
		decisions[elementIndex] = make([]fitDecision, len(history.Values)+1)
	}
	matcher := &patternMatcher{
		elements:             pattern.Elements,
		values:               history.Values,
		firstMatchingElement: firstMatchingElement,
		completeSinceStart:   history.CompleteSinceStart,
		earlierRoundsUnknown: earlierRoundsUnknown,
		decisions:            decisions,
	}
	return matcher
}

// fits returns true if the elements up to elementIndex can end exactly at
// the value at valueIndex. Comparisons match one value each. *N* wildcards
// match up to N values.
func (matcher *patternMatcher) fits(elementIndex int, valueIndex int) bool {
	if elementIndex < matcher.firstMatchingElement {
		return matcher.mayStartAfter(valueIndex)
	}
	if valueIndex == -1 && matcher.earlierRoundsUnknown {
		// The elements up to elementIndex can match the unknown rounds
		// before the first value. Patterns that start with ==S cannot,
		// because measuring started before those rounds.
		return matcher.firstMatchingElement == 0
	}
	decision := matcher.decisions[elementIndex][valueIndex+1]
	if decision != fitNotDecidedYet {
		return decision == fitFits
	}
	elementFits := matcher.elementFits(elementIndex, valueIndex)
	if elementFits {
		matcher.decisions[elementIndex][valueIndex+1] = fitFits
	} else {
		matcher.decisions[elementIndex][valueIndex+1] = fitDoesNotFit
	}
	return elementFits
}

// mayStartAfter returns true if a match may start directly after
// valueIndex. Matches may start after any position unless the pattern starts
// with ==S. A match of a pattern with ==S must start before the first value.
// The history must also be complete since measuring started.
func (matcher *patternMatcher) mayStartAfter(valueIndex int) bool {
	if matcher.firstMatchingElement == 1 {
		return valueIndex == -1 && matcher.completeSinceStart
	}
	return true
}

// elementFits returns true if the element at elementIndex can end at
// valueIndex while the elements before it end directly before it begins.
func (matcher *patternMatcher) elementFits(elementIndex int, valueIndex int) bool {
	element := matcher.elements[elementIndex]
	if element.WildcardMaximum == 0 {
		return valueIndex >= 0 && element.accepts(matcher.values[valueIndex]) && matcher.fits(elementIndex-1, valueIndex-1)
	}
	for skippedRounds := 0; skippedRounds <= element.WildcardMaximum && valueIndex-skippedRounds >= -1; skippedRounds++ {
		if matcher.fits(elementIndex-1, valueIndex-skippedRounds) {
			return true
		}
	}
	return false
}

// formatNumber formats a threshold with the fewest digits from which
// strconv.ParseFloat returns the same number.
func formatNumber(number float64) string {
	return strconv.FormatFloat(number, 'f', -1, 64)
}

// describe returns a description of the rounds that the element matches,
// such as "a round with packet loss above 5%".
func (element Element) describe(kind Kind) string {
	switch {
	case element.WildcardMaximum == 1:
		return "up to 1 round with any value"
	case element.WildcardMaximum > 1:
		return fmt.Sprintf("up to %d rounds with any value", element.WildcardMaximum)
	case element.ComparesUnknown:
		return element.describeUnknownComparison(kind)
	}
	threshold := formatNumber(element.Threshold)
	if kind == KindMedianRoundTripTimeMilliseconds {
		return "a round with a median round-trip time " + element.Operator.inWords() + " " + threshold + " ms"
	}
	if element.Operator == OperatorEqual && element.Threshold == 0 {
		return "a round with 0% packet loss"
	}
	return "a round with packet loss " + element.Operator.inWords() + " " + threshold + "%"
}

// describeUnknownComparison is the part of describe for ==U and !=U.
func (element Element) describeUnknownComparison(kind Kind) string {
	matchesUnknown := element.Operator == OperatorEqual
	switch {
	case kind == KindPacketLossPercent && matchesUnknown:
		return "a round with unknown packet loss"
	case kind == KindPacketLossPercent:
		return "a round with known packet loss"
	case matchesUnknown:
		return "a round with an unknown median (all pings were lost or data is missing)"
	}
	return "a round with a known median"
}

// inWords returns the words for the operator between a quantity and a
// threshold, such as "of at most" in "packet loss of at most 5%".
func (operator Operator) inWords() string {
	switch operator {
	case OperatorEqual:
		return "of exactly"
	case OperatorNotEqual:
		return "other than"
	case OperatorBelow:
		return "below"
	case OperatorAtMost:
		return "of at most"
	case OperatorAbove:
		return "above"
	case OperatorAtLeast:
		return "of at least"
	}
	// Parse does not accept other operators.
	return string(operator)
}

// Explain returns a description of the pattern in plain English.
func (pattern *Pattern) Explain() string {
	elements := pattern.Elements
	oneRoundFormat := "The pattern matches when the latest round has %s."
	equalRoundsFormat := "The pattern matches when the %d most recent rounds have %s."
	differentRoundsFormat := "The pattern matches when the most recent rounds, from oldest to newest, are %s."
	if elements[0].IsStart {
		elements = elements[1:]
		oneRoundFormat = "The pattern matches when the only round since measuring started has %s."
		equalRoundsFormat = "The pattern matches when the %d rounds since measuring started have %s."
		differentRoundsFormat = "The pattern matches when the rounds since measuring started, " +
			"from oldest to newest, are %s."
	}
	runs := describedRuns(elements, pattern.Kind)
	// Wildcards form runs of their own. Parse requires at least one
	// comparison. Therefore, a pattern with a single run consists of
	// comparisons.
	if len(runs) == 1 {
		condition := strings.TrimPrefix(runs[0].description, "a round with ")
		if runs[0].count == 1 {
			return fmt.Sprintf(oneRoundFormat, condition)
		}
		return fmt.Sprintf(equalRoundsFormat, runs[0].count, condition)
	}
	var phrases []string
	for runIndex, run := range runs {
		isLastRun := runIndex == len(runs)-1
		phrases = append(phrases, run.phrase(isLastRun))
	}
	return fmt.Sprintf(differentRoundsFormat, strings.Join(phrases, ", then "))
}

// describedRun is a sequence of elements with the same description. Explain
// writes the description once together with the count ("3 rounds with ...").
type describedRun struct {
	description string
	count       int
	isWildcard  bool
}

// describedRuns groups the descriptions of the elements into runs.
// Wildcards always form runs of their own.
func describedRuns(elements []Element, kind Kind) []describedRun {
	var runs []describedRun
	for _, element := range elements {
		description := element.describe(kind)
		isWildcard := element.WildcardMaximum > 0
		lastRunIndex := len(runs) - 1
		continuesLastRun := lastRunIndex >= 0 && !isWildcard && !runs[lastRunIndex].isWildcard &&
			runs[lastRunIndex].description == description
		if continuesLastRun {
			runs[lastRunIndex].count++
			continue
		}
		runs = append(runs, describedRun{description: description, count: 1, isWildcard: isWildcard})
	}
	return runs
}

// phrase returns the text of a run for Explain. The text of the last run
// contains "the latest round" if the run is a comparison. Such a run is the
// latest round or ends with it.
func (run describedRun) phrase(isLastRun bool) string {
	switch {
	case run.isWildcard:
		return run.description
	case run.count > 1:
		countedPhrase := fmt.Sprintf("%d rounds with %s", run.count, strings.TrimPrefix(run.description, "a round with "))
		if isLastRun {
			countedPhrase += ", ending with the latest round"
		}
		return countedPhrase
	case isLastRun:
		return strings.Replace(run.description, "a round with", "the latest round with", 1)
	}
	return run.description
}
