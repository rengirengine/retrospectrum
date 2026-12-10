package main

// This file contains the document with the measurements of a target over a
// window. `retro export --format json` prints the document as JSON, while
// `retro export --format csv` writes its rounds as CSV rows.

import (
	"time"

	"retrospectrum/internal/config"
	"retrospectrum/internal/jsonnumber"
	"retrospectrum/internal/storage"
)

// seriesDocument is the JSON document of `retro export --format json`. Its
// keys are printed in alphabetical order, because its fields are declared
// in the alphabetical order of their JSON names.
type seriesDocument struct {
	// DataStartUnixSeconds is the start of the first round of a target that
	// retrospectrum started to measure in the window. The rounds start at
	// this time. It is nil for the other targets.
	DataStartUnixSeconds *int64          `json:"data_start_unix_seconds"`
	EndUnixSeconds       int64           `json:"end_unix_seconds"`
	Host                 string          `json:"host"`
	Note                 string          `json:"note"`
	PingsPerRound        int             `json:"pings_per_round"`
	ResolutionSeconds    int64           `json:"resolution_seconds"`
	Rounds               []roundDocument `json:"rounds"`
	StartUnixSeconds     int64           `json:"start_unix_seconds"`
	TargetIdentifier     string          `json:"target_identifier"`
}

// roundDocument is one row of a seriesDocument. Unknown values are nil,
// which is written as null in JSON.
type roundDocument struct {
	EndUnixSeconds                  int64      `json:"end_unix_seconds"`
	EndTimeISO8601                  string     `json:"end_time_iso8601"`
	MedianRoundTripTimeMilliseconds *float64   `json:"median_round_trip_time_milliseconds"`
	PacketLossPercent               *float64   `json:"packet_loss_percent"`
	LostPings                       *float64   `json:"lost_pings"`
	RoundTripTimesMilliseconds      []*float64 `json:"round_trip_times_milliseconds"`
}

// newSeriesDocument returns the document of the series. The rows before
// the first round of the target are left out, because the target was not
// measured yet.
func newSeriesDocument(target *config.TargetSection, series *storage.Series) seriesDocument {
	rounds := []roundDocument{}
	rowsBeforeData := series.RowsBeforeData()
	for rowIndex := rowsBeforeData; rowIndex < len(series.RowEndUnixSeconds); rowIndex++ {
		rounds = append(rounds, newRoundDocument(series, rowIndex))
	}
	var dataStartUnixSeconds *int64
	if rowsBeforeData > 0 {
		dataStart := series.DataStartUnixSeconds
		dataStartUnixSeconds = &dataStart
	}
	return seriesDocument{
		DataStartUnixSeconds: dataStartUnixSeconds,
		EndUnixSeconds:       series.EndUnixSeconds,
		Host:                 target.Host,
		Note:                 "Rounds are averages over resolution_seconds. The values of round_trip_times_milliseconds are SmokePing's sorted and centered ping columns.",
		PingsPerRound:        series.PingsPerRound,
		ResolutionSeconds:    series.StepSeconds,
		Rounds:               rounds,
		StartUnixSeconds:     series.StartUnixSeconds,
		TargetIdentifier:     target.Identifier,
	}
}

func newRoundDocument(series *storage.Series, rowIndex int) roundDocument {
	rowEndUnixSeconds := series.RowEndUnixSeconds[rowIndex]
	lostPings := series.LostPings[rowIndex]
	round := roundDocument{
		EndUnixSeconds:                  rowEndUnixSeconds,
		EndTimeISO8601:                  time.Unix(rowEndUnixSeconds, 0).Format(time.RFC3339),
		MedianRoundTripTimeMilliseconds: jsonnumber.NullWhenNotFinite(series.MedianSeconds[rowIndex] * 1000),
		PacketLossPercent:               jsonnumber.NullWhenNotFinite(100 * lostPings / float64(series.PingsPerRound)),
		LostPings:                       jsonnumber.NullWhenNotFinite(lostPings),
	}
	for pingIndex := range series.PingColumnsSeconds {
		roundTripTimeMilliseconds := series.PingColumnsSeconds[pingIndex][rowIndex] * 1000
		round.RoundTripTimesMilliseconds = append(round.RoundTripTimesMilliseconds, jsonnumber.NullWhenNotFinite(roundTripTimeMilliseconds))
	}
	return round
}
