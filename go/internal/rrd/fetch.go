package rrd

import (
	"fmt"
	"math"
)

// FetchResult is a fetched time series. Rows[i] contains one value per data
// source, or NaN where the value is unknown. It covers the interval that
// begins i steps after StartUnixSeconds and lasts one step. The interval
// excludes its start and includes its end.
type FetchResult struct {
	StartUnixSeconds int64
	// StepSeconds is the duration of one row. It equals the resolution of
	// the archive that was read. It can differ from the requested
	// resolution.
	StepSeconds     int64
	DataSourceNames []string
	Rows            [][]float64
}

// floorMod returns dividend modulo divisor. The result is never negative for
// a positive divisor. (The remainder operator of Go returns a result with
// the sign of the dividend.)
func floorMod(dividend int64, divisor int64) int64 {
	remainder := dividend % divisor
	if remainder < 0 {
		remainder += divisor
	}
	return remainder
}

// Fetch returns consolidated data for the window after startUnixSeconds up
// to and including endUnixSeconds. The data is read from the archive that
// best matches resolutionSeconds, the requested duration of a row. The window is
// widened to the row boundaries of the archive.
func (db *Database) Fetch(consolidationFunction ConsolidationFunction, startUnixSeconds int64,
	endUnixSeconds int64, resolutionSeconds int64) (*FetchResult, error) {
	if startUnixSeconds >= endUnixSeconds {
		return nil, fmt.Errorf("rrd: fetch start %d must be before end %d", startUnixSeconds, endUnixSeconds)
	}
	if resolutionSeconds < 1 {
		resolutionSeconds = 1
	}
	archiveIndex, err := db.chooseArchive(consolidationFunction, startUnixSeconds, endUnixSeconds, resolutionSeconds)
	if err != nil {
		return nil, err
	}
	archiveStepSeconds := db.step * int64(db.rra[archiveIndex].StepsPerRow)
	windowStartUnixSeconds := startUnixSeconds - floorMod(startUnixSeconds, archiveStepSeconds)
	windowEndUnixSeconds := endUnixSeconds
	secondsPastRowEnd := floorMod(endUnixSeconds, archiveStepSeconds)
	if secondsPastRowEnd != 0 {
		windowEndUnixSeconds += archiveStepSeconds - secondsPastRowEnd
	}
	rowCount := (windowEndUnixSeconds - windowStartUnixSeconds) / archiveStepSeconds
	dataSourceCount := len(db.ds)
	if rowCount > maximumFetchedValues/int64(dataSourceCount) {
		if dataSourceCount == 1 {
			return nil, fmt.Errorf("rrd: fetch of %d rows with %d data source is too large (request a coarser step)",
				rowCount, dataSourceCount)
		}
		return nil, fmt.Errorf("rrd: fetch of %d rows with %d data sources is too large (request a coarser step)",
			rowCount, dataSourceCount)
	}
	result := &FetchResult{
		StartUnixSeconds: windowStartUnixSeconds,
		StepSeconds:      archiveStepSeconds,
		DataSourceNames:  db.DataSourceNames(),
		Rows:             make([][]float64, rowCount),
	}
	err = db.readWindowRows(result, archiveIndex)
	if err != nil {
		return nil, err
	}
	return result, nil
}

// readWindowRows fills the rows of result from an archive. Rows that are
// older than the oldest row of the archive, or newer than its newest row,
// are NaN.
func (db *Database) readWindowRows(result *FetchResult, archiveIndex int) error {
	dataSourceCount := len(db.ds)
	rows := int64(db.rra[archiveIndex].Rows)
	rowStepSeconds := result.StepSeconds
	newestRowEndUnixSeconds := db.last - floorMod(db.last, rowStepSeconds)
	oldestRowEndUnixSeconds := newestRowEndUnixSeconds - (rows-1)*rowStepSeconds
	values := make([]float64, len(result.Rows)*dataSourceCount)
	for rowIndex := int64(0); rowIndex < int64(len(result.Rows)); rowIndex++ {
		row := values[int(rowIndex)*dataSourceCount : int(rowIndex+1)*dataSourceCount]
		result.Rows[rowIndex] = row
		rowEndUnixSeconds := result.StartUnixSeconds + (rowIndex+1)*rowStepSeconds
		if rowEndUnixSeconds > newestRowEndUnixSeconds || rowEndUnixSeconds < oldestRowEndUnixSeconds {
			for index := range row {
				row[index] = math.NaN()
			}
			continue
		}
		rowsAfterIt := (newestRowEndUnixSeconds - rowEndUnixSeconds) / rowStepSeconds
		storedRowIndex := floorMod(int64(db.curRow[archiveIndex])-rowsAfterIt, rows)
		err := db.store.read(archiveIndex, int(storedRowIndex), row)
		if err != nil {
			return err
		}
	}
	return nil
}

// chooseArchive selects the archive to fetch from, as rrd_fetch does. Only
// archives with the requested consolidation function are candidates.
// chooseArchive selects the candidate with the resolution closest to the
// requested resolution among the candidates that cover the whole window. It
// selects the candidate that covers the largest part of the window if none
// of them covers the whole window. Ties go to the candidate with the closer
// resolution.
func (db *Database) chooseArchive(consolidationFunction ConsolidationFunction, startUnixSeconds int64,
	endUnixSeconds int64, resolutionSeconds int64) (int, error) {
	hasFullCandidate := false
	bestFullArchive := 0
	bestFullResolutionDifference := int64(0)
	hasPartialCandidate := false
	bestPartialArchive := 0
	bestPartialResolutionDifference := int64(0)
	bestPartialCoverageSeconds := int64(0)
	for archiveIndex, archive := range db.rra {
		if archive.ConsolidationFunction != consolidationFunction {
			continue
		}
		archiveStepSeconds := db.step * int64(archive.StepsPerRow)
		archiveEndUnixSeconds := db.last - floorMod(db.last, archiveStepSeconds)
		archiveStartUnixSeconds := archiveEndUnixSeconds - archiveStepSeconds*int64(archive.Rows)
		resolutionDifference := resolutionSeconds - archiveStepSeconds
		if resolutionDifference < 0 {
			resolutionDifference = -resolutionDifference
		}
		if archiveStartUnixSeconds <= startUnixSeconds {
			if !hasFullCandidate || bestFullResolutionDifference > resolutionDifference {
				hasFullCandidate = true
				bestFullResolutionDifference = resolutionDifference
				bestFullArchive = archiveIndex
			}
			continue
		}
		coverageSeconds := (endUnixSeconds - startUnixSeconds) - (archiveStartUnixSeconds - startUnixSeconds)
		coversMore := bestPartialCoverageSeconds < coverageSeconds
		coversAsMuchAtACloserResolution := bestPartialCoverageSeconds == coverageSeconds &&
			resolutionDifference < bestPartialResolutionDifference
		if !hasPartialCandidate || coversMore || coversAsMuchAtACloserResolution {
			hasPartialCandidate = true
			bestPartialCoverageSeconds = coverageSeconds
			bestPartialResolutionDifference = resolutionDifference
			bestPartialArchive = archiveIndex
		}
	}
	if hasFullCandidate {
		return bestFullArchive, nil
	}
	if hasPartialCandidate {
		return bestPartialArchive, nil
	}
	return 0, fmt.Errorf("rrd: the database does not have an archive with consolidation function %s",
		consolidationFunction)
}
