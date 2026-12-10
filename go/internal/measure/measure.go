// Package measure converts one probe round to SmokePing's RRD update vector.
//
// The values are computed as in Smokeping::probes::base::rrdupdate_string.
// n is the number of valid samples.
//
//	loss    the number of pings minus n
//	median  sorted[n/2] (the upper median for an even n), or unknown when n
//	        is zero
//	pingK   the sorted samples, centered in the ping columns with
//	        floor(loss/2) unknown values below them and the remaining
//	        unknown values above them
//
// The Elixir daemon does not compute these values. It receives them from
// the worker. TestSharedFixture compares the results of this package with
// the expected values in tests/fixtures/measure_vectors.json.
package measure

import (
	"math"
	"slices"
	"strconv"
)

// These constants are the positions of the data sources in the file of a
// target and of their values in DataSourceValues.
const (
	LossDataSourceIndex      = 1
	MedianDataSourceIndex    = 2
	FirstPingDataSourceIndex = 3
)

// Summary is the outcome of one round for one target.
type Summary struct {
	// PingsPerRound is the configured number of pings.
	PingsPerRound int
	// LostPings is the number of pings without a valid reply.
	LostPings int
	// MedianSeconds is the median round-trip time. It is NaN when every ping
	// was lost.
	MedianSeconds float64
	// SortedRoundTripTimesSeconds are the valid round-trip times in
	// ascending order.
	SortedRoundTripTimesSeconds []float64
}

// Summarize returns the summary of the round in the first pingsPerRound
// entries of roundTripTimesSeconds. Entries that are negative or not finite
// are counted as lost pings. Missing entries are also counted as lost pings
// if roundTripTimesSeconds has fewer than pingsPerRound entries.
// roundTripTimesSeconds is not modified.
func Summarize(roundTripTimesSeconds []float64, pingsPerRound int) Summary {
	if pingsPerRound < 0 {
		pingsPerRound = 0
	}
	// Times after the configured number of pings are not part of the round.
	consideredTimes := roundTripTimesSeconds
	if len(consideredTimes) > pingsPerRound {
		consideredTimes = consideredTimes[:pingsPerRound]
	}
	sortedTimes := make([]float64, 0, len(consideredTimes))
	for _, roundTripTimeSeconds := range consideredTimes {
		if isValidRoundTripTime(roundTripTimeSeconds) {
			sortedTimes = append(sortedTimes, roundTripTimeSeconds)
		}
	}
	slices.Sort(sortedTimes)
	summary := Summary{
		PingsPerRound:               pingsPerRound,
		LostPings:                   pingsPerRound - len(sortedTimes),
		MedianSeconds:               math.NaN(),
		SortedRoundTripTimesSeconds: sortedTimes,
	}
	if len(sortedTimes) > 0 {
		summary.MedianSeconds = sortedTimes[len(sortedTimes)/2]
	}
	return summary
}

// isValidRoundTripTime returns true if roundTripTimeSeconds is the time of
// a reply. Such times are finite and not negative.
func isValidRoundTripTime(roundTripTimeSeconds float64) bool {
	// The first comparison is false for NaN, because all comparisons with
	// NaN are false.
	return roundTripTimeSeconds >= 0 && !math.IsInf(roundTripTimeSeconds, 1)
}

// PacketLossPercent returns the percentage of the pings of the round that
// were lost, or 0 for rounds without pings.
func (summary Summary) PacketLossPercent() float64 {
	if summary.PingsPerRound == 0 {
		return 0
	}
	return 100.0 * float64(summary.LostPings) / float64(summary.PingsPerRound)
}

// DataSourceValues returns the values of one update of the file of a
// target, in the order of DataSourceNames(summary.PingsPerRound). The values
// are uptime, loss and median, followed by the sorted round-trip times
// centered in the ping columns. Unknown values are NaN.
func (summary Summary) DataSourceValues() []float64 {
	valueCount := FirstPingDataSourceIndex + summary.PingsPerRound
	values := make([]float64, 0, valueCount)
	// Probes do not measure the target's uptime.
	unknownUptime := math.NaN()
	values = append(values, unknownUptime, float64(summary.LostPings), summary.MedianSeconds)
	// Half the lost pings, rounded down, are unknown values below the times.
	// The other lost pings are unknown values above them.
	unknownsBelow := summary.LostPings / 2
	for index := 0; index < unknownsBelow; index++ {
		values = append(values, math.NaN())
	}
	values = append(values, summary.SortedRoundTripTimesSeconds...)
	for len(values) < valueCount {
		values = append(values, math.NaN())
	}
	return values
}

// DataSourceNames returns the names of the data sources of the file of a
// target. The names are uptime, loss and median, followed by ping1 to pingN
// for pingsPerRound pings.
func DataSourceNames(pingsPerRound int) []string {
	names := make([]string, 0, FirstPingDataSourceIndex+pingsPerRound)
	names = append(names, "uptime", "loss", "median")
	for pingNumber := 1; pingNumber <= pingsPerRound; pingNumber++ {
		names = append(names, "ping"+strconv.Itoa(pingNumber))
	}
	return names
}
