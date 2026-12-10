package rrd

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// ConsolidationFunction is the function that combines the primary data
// points of an archive row into one value. The value is the average, the
// minimum, the maximum or the last of the points. Do not reorder the
// constants, because their values are stored in files.
type ConsolidationFunction int

const (
	Average ConsolidationFunction = iota
	Minimum
	Maximum
	Last
)

// consolidationFunctionNames contains the names that rrdtool uses for the
// consolidation functions, in the order of the constants.
var consolidationFunctionNames = [...]string{"AVERAGE", "MIN", "MAX", "LAST"}

// String returns the name that rrdtool uses for the consolidation function.
func (consolidationFunction ConsolidationFunction) String() string {
	isKnown := consolidationFunction >= 0 && int(consolidationFunction) < len(consolidationFunctionNames)
	if isKnown {
		return consolidationFunctionNames[consolidationFunction]
	}
	return "CF(" + strconv.Itoa(int(consolidationFunction)) + ")"
}

// ParseConsolidationFunction parses the names AVERAGE, MIN, MAX and LAST
// regardless of letter case.
func ParseConsolidationFunction(text string) (ConsolidationFunction, error) {
	trimmed := strings.TrimSpace(text)
	for index, name := range consolidationFunctionNames {
		if strings.EqualFold(trimmed, name) {
			return ConsolidationFunction(index), nil
		}
	}
	return 0, fmt.Errorf("rrd: unsupported consolidation function %q (AVERAGE, MIN, MAX and LAST are supported)", text)
}

// DataSource is a GAUGE data source. Its updates contain its current value.
type DataSource struct {
	// Name consists of 1 to 19 characters from [a-zA-Z0-9_].
	Name string
	// HeartbeatSeconds is the longest interval between two updates for
	// which the value of the later update is used. The seconds of a longer
	// interval are unknown.
	HeartbeatSeconds int64
	// Values below Minimum or above Maximum are stored as unknown. Bounds
	// that are NaN are not checked.
	Minimum float64
	Maximum float64
}

// Archive is a round-robin archive, a ring of Rows rows. Each row is
// consolidated with ConsolidationFunction from StepsPerRow primary data
// points.
type Archive struct {
	ConsolidationFunction ConsolidationFunction
	// XFilesFactor is the share of the primary data points of a row that may
	// be unknown. It is at least 0 and less than 1. Rows are unknown when
	// more than XFilesFactor multiplied by StepsPerRow of their primary data
	// points are unknown.
	XFilesFactor float64
	StepsPerRow  int
	Rows         int
}

// Definition contains the parameters of a new database, as in rrdtool
// create.
type Definition struct {
	// StepSeconds is the duration of one primary data point.
	StepSeconds int64
	// StartUnixSeconds is the initial value of the time of the last update.
	// The first update must be later.
	StartUnixSeconds int64
	DataSources      []DataSource
	Archives         []Archive
}

// validate and Fetch return an error for sizes above these limits. The
// limits prevent hostile files or requests from exhausting the memory.
const (
	maximumStepSeconds = 1 << 31
	maximumStepsPerRow = 1 << 24
	maximumDataSources = 4096
	maximumArchives    = 1024
	// maximumCells is the largest total number of cells (rows multiplied by
	// data sources) over all archives.
	maximumCells = 1 << 27
	// maximumFetchedValues is the largest number of values (rows multiplied
	// by data sources) in one fetch.
	maximumFetchedValues = 1 << 24
)

// dataSourceNamePattern matches the data source names that rrdtool allows.
var dataSourceNamePattern = regexp.MustCompile(`^[a-zA-Z0-9_]{1,19}$`)

// validate returns an error about the first problem in the definition, or
// nil when there is none.
func (definition *Definition) validate() error {
	if definition.StepSeconds < 1 || definition.StepSeconds > maximumStepSeconds {
		return fmt.Errorf("rrd: step %d out of range (1 to %d seconds)", definition.StepSeconds, maximumStepSeconds)
	}
	if definition.StartUnixSeconds < 0 {
		return errors.New("rrd: start time must not be negative")
	}
	dataSourceCount := len(definition.DataSources)
	if dataSourceCount == 0 || dataSourceCount > maximumDataSources {
		return fmt.Errorf("rrd: the database must have between 1 and %d data sources (it has %d)",
			maximumDataSources, dataSourceCount)
	}
	archiveCount := len(definition.Archives)
	if archiveCount == 0 || archiveCount > maximumArchives {
		return fmt.Errorf("rrd: the database must have between 1 and %d round-robin archives (it has %d)",
			maximumArchives, archiveCount)
	}
	err := validateDataSources(definition.DataSources)
	if err != nil {
		return err
	}
	return validateArchives(definition.Archives, dataSourceCount)
}

// validateDataSources returns an error about the first data source that
// cannot be used.
func validateDataSources(dataSources []DataSource) error {
	isNameTaken := make(map[string]bool, len(dataSources))
	for _, dataSource := range dataSources {
		if !dataSourceNamePattern.MatchString(dataSource.Name) {
			return fmt.Errorf("rrd: invalid data source name %q (names have 1 to 19 characters from [a-zA-Z0-9_])",
				dataSource.Name)
		}
		if isNameTaken[dataSource.Name] {
			return fmt.Errorf("rrd: duplicate data source name %q", dataSource.Name)
		}
		isNameTaken[dataSource.Name] = true
		heartbeatSeconds := dataSource.HeartbeatSeconds
		if heartbeatSeconds < 1 || heartbeatSeconds > maximumStepSeconds*maximumStepsPerRow {
			return fmt.Errorf("rrd: data source %q: heartbeat %d out of range (1 to %d seconds)",
				dataSource.Name, heartbeatSeconds, int64(maximumStepSeconds*maximumStepsPerRow))
		}
		hasBothBounds := !isNaN(dataSource.Minimum) && !isNaN(dataSource.Maximum)
		if hasBothBounds && dataSource.Minimum > dataSource.Maximum {
			return fmt.Errorf("rrd: data source %q: min %v is greater than max %v",
				dataSource.Name, dataSource.Minimum, dataSource.Maximum)
		}
	}
	return nil
}

// validateArchives returns an error about the first archive that cannot be
// used, or an error when the archives together would be too large.
func validateArchives(archives []Archive, dataSourceCount int) error {
	cellCount := 0
	for index, archive := range archives {
		if archive.ConsolidationFunction < Average || archive.ConsolidationFunction > Last {
			return fmt.Errorf("rrd: archive %d: unsupported consolidation function %v",
				index, archive.ConsolidationFunction)
		}
		// This condition is also true for NaN, because all comparisons with
		// NaN are false.
		if !(archive.XFilesFactor >= 0 && archive.XFilesFactor < 1) {
			return fmt.Errorf("rrd: archive %d: xff %v must be at least 0 and less than 1", index, archive.XFilesFactor)
		}
		if archive.StepsPerRow < 1 || archive.StepsPerRow > maximumStepsPerRow {
			return fmt.Errorf("rrd: archive %d: steps %d out of range (1 to %d)",
				index, archive.StepsPerRow, maximumStepsPerRow)
		}
		if archive.Rows < 1 || archive.Rows > maximumCells {
			return fmt.Errorf("rrd: archive %d: rows %d out of range (1 to %d)", index, archive.Rows, maximumCells)
		}
		cellCount += archive.Rows * dataSourceCount
		if cellCount > maximumCells {
			return fmt.Errorf("rrd: database too large (more than %d cells)", maximumCells)
		}
	}
	return nil
}
