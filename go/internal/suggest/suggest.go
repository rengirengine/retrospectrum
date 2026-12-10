// Package suggest finds the words that users probably meant when they made
// a typo. The commands of retro, the configuration loader, the probes and
// the worker use it. Therefore, all "did you mean ...?" suggestions in
// retrospectrum are chosen by the same rule.
package suggest

import (
	"fmt"
	"strings"
)

// suggestionDistanceLimit is the limit for suggestions. Candidates are
// suggested only when the typed word can be transformed into them with
// fewer edits than this limit.
const suggestionDistanceLimit = 3

// DidYouMean returns ` (did you mean "CANDIDATE"?)` for the candidate
// closest to word, ignoring case. It returns an empty string if none of the
// candidates is close enough. Candidates are close enough when their edit
// distance to word is below suggestionDistanceLimit and below the length of
// word. The second limit prevents "corrections" of short words to unrelated
// ones. The first of several equally close candidates is chosen.
func DidYouMean(word string, candidates []string) string {
	lowerCaseWord := strings.ToLower(word)
	bestCandidate := ""
	bestDistance := suggestionDistanceLimit
	for _, candidate := range candidates {
		distance := EditDistance(lowerCaseWord, strings.ToLower(candidate))
		if distance < bestDistance && distance < len(word) {
			bestCandidate = candidate
			bestDistance = distance
		}
	}
	if bestCandidate == "" {
		return ""
	}
	return fmt.Sprintf(" (did you mean %q?)", bestCandidate)
}

// EditDistance returns the optimal-string-alignment distance between first
// and second. This distance is the smallest number of insertions,
// deletions, substitutions and swaps of two adjacent bytes that transform
// one string into the other, without further edits to a swapped pair.
// Swapped letters are among the most common typing mistakes ("prot" for
// "port"). Therefore, EditDistance counts a swap as one edit. The
// Levenshtein distance counts it as two.
func EditDistance(first, second string) int {
	distances := make([][]int, len(first)+1)
	for i := range distances {
		distances[i] = make([]int, len(second)+1)
		distances[i][0] = i
	}
	for j := 0; j <= len(second); j++ {
		distances[0][j] = j
	}
	for i := 1; i <= len(first); i++ {
		for j := 1; j <= len(second); j++ {
			substitutionCost := 1
			if first[i-1] == second[j-1] {
				substitutionCost = 0
			}
			deletion := distances[i-1][j] + 1
			insertion := distances[i][j-1] + 1
			substitution := distances[i-1][j-1] + substitutionCost
			distances[i][j] = min(deletion, insertion, substitution)
			isAdjacentSwap := i > 1 && j > 1 && first[i-1] == second[j-2] && first[i-2] == second[j-1]
			if isAdjacentSwap {
				distances[i][j] = min(distances[i][j], distances[i-2][j-2]+1)
			}
		}
	}
	return distances[len(first)][len(second)]
}
