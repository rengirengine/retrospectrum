// Package rrd implements round-robin databases with the update and
// consolidation semantics of rrdtool, for GAUGE data sources at a resolution
// of one second.
//
// The update path is a line-by-line port of rrd_update.c from rrdtool 1.4
// (update_pdp_prep, calculate_elapsed_steps, simple_update, process_pdp_st,
// update_all_cdp_prep, update_cdp, write_to_rras). The port keeps the
// documented quirks of the C code. Therefore, these databases contain the
// same numbers as the RRD files of SmokePing after the same samples.
// TestElixirReferenceDifferential compares the port bit for bit with
// tests/rrdref/rrdref.exs, a second port that was written independently in
// Elixir.
//
// Databases are stored in memory (NewInMemoryDatabase, ReadXML) or in files
// (Create, WriteDatabase, Update, Fetch, LoadDatabase). The types that define
// a database are declared in definition.go. Reading consolidated data is
// implemented in fetch.go. The file format is specified in fileformat.go.
// file.go contains the code that reads and writes the files.
package rrd

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
)

// The ported code consists of Database.Update, updateCDP, calculateCDPVal
// and the initialization in NewInMemoryDatabase (a port of rrd_create.c).
// The ported code and the fields of Database use the names of the C code.
// These names let readers compare the port with the C code line by line.
// The C names of the fields of pdpPrep and cdpPrep are in the comments on
// these fields. The parentheses in the glossary below contain the exported
// Go name, or the name in rrdtool where it differs.
//
//	ds              data sources (DataSource)
//	rra             round-robin archives (Archive)
//	pdp             primary data point, the value of a data source for one step
//	cdp             consolidated data point, the value of a data source in one
//	                archive row, computed from StepsPerRow primary data points
//	cf              consolidation function (ConsolidationFunction)
//	xff             x-files factor (Archive.XFilesFactor)
//	step            seconds per primary data point (Definition.StepSeconds)
//	last            time of the last update in Unix seconds (last_up)
//	curRow          per archive, the row written last (cur_row)
//	nds             number of data sources (ds_cnt)
//	t, vals         the time of the update in Unix seconds, and its values
//	interval        seconds since the last update
//	pdpNew          per data source, the value of the update multiplied by interval (pdp_new)
//	procPdpSt       start of the step that contains the last update (proc_pdp_st)
//	procPdpAge      seconds from procPdpSt to the last update (proc_pdp_age)
//	procPdpCnt      steps from the epoch to procPdpSt (proc_pdp_cnt)
//	occuPdpSt       start of the step that contains this update (occu_pdp_st)
//	occuPdpAge      seconds from occuPdpSt to this update (occu_pdp_age)
//	preInt          seconds of the interval before occuPdpSt (pre_int)
//	postInt         seconds of the interval after occuPdpSt (post_int)
//	elapsed         steps completed by this update (elapsed_pdp_st)
//	diffPdpSt       the elapsed steps in seconds (diff_pdp_st)
//	pdpTemp         per data source, the value of the steps completed (pdp_temp)
//	stepCnt         per archive, the rows completed by this update (rra_step_cnt)
//	cnt, pdpCnt     primary data points per row (pdp_cnt)
//	startPdpOffset  steps until the row in progress is complete (start_pdp_offset)
//	cum, cur        the row's value so far and the steps' value (cum_val, cur_val)
//	into            steps already in the next row (pdp_into_cdp_cnt)
//	unk             unknown primary data points of the row in progress (unkn_pdp_cnt)

// isNaN is math.IsNaN with the name of the C function isnan. The ported code
// then resembles the C code of rrdtool.
func isNaN(value float64) bool {
	return math.IsNaN(value)
}

// ifNaN returns value, or replacement when value is NaN.
func ifNaN(value float64, replacement float64) float64 {
	if isNaN(value) {
		return replacement
	}
	return value
}

// pdpPrep is rrdtool's scratch area for the primary data point in
// progress. There is one for each data source.
type pdpPrep struct {
	lastDS     string  // last_ds, the last value as text ("U" for unknown), used only in XML dumps
	unknownSec int64   // PDP_unkn_sec_cnt, the unknown seconds of the step
	value      float64 // PDP_val, the sum of rate multiplied by seconds in the step so far
}

// cdpPrep is rrdtool's scratch area for the consolidated data point in
// progress. There is one for each archive and data source.
type cdpPrep struct {
	value       float64 // CDP_val, the value of the row so far
	unknownPDPs int64   // CDP_unkn_pdp_cnt, the unknown primary data points of the row so far
	primary     float64 // CDP_primary_val, written to the first completed row
	secondary   float64 // CDP_secondary_val, written to the further completed rows of a long gap
}

// rowStore stores the archives' rows, in memory or in a file.
type rowStore interface {
	// read copies a row of an archive into destination.
	read(archiveIndex int, rowIndex int, destination []float64) error
	// write copies source into a row of an archive.
	write(archiveIndex int, rowIndex int, source []float64) error
}

// Database is an open database. Its fields have rrdtool's names (see the
// glossary).
type Database struct {
	step   int64
	last   int64
	ds     []DataSource
	rra    []Archive
	pdp    []pdpPrep   // [data source]
	cdp    [][]cdpPrep // [archive][data source]
	curRow []int       // [archive]
	store  rowStore
}

// NewInMemoryDatabase creates an empty database in memory and initializes it
// as rrd_create does.
func NewInMemoryDatabase(definition Definition) (*Database, error) {
	if err := definition.validate(); err != nil {
		return nil, err
	}
	db := newDatabaseWithoutStore(definition)
	for i := range db.ds {
		db.pdp[i] = pdpPrep{lastDS: "U", unknownSec: db.last % db.step}
	}
	for r, a := range db.rra {
		for i := range db.ds {
			unk := ((db.last - db.pdp[i].unknownSec) % (db.step * int64(a.StepsPerRow))) / db.step
			db.cdp[r][i] = cdpPrep{value: math.NaN(), unknownPDPs: unk}
		}
		db.curRow[r] = a.Rows - 1
	}
	db.store = newMemStore(db.rra, len(db.ds))
	return db, nil
}

// newDatabaseWithoutStore allocates a database for a definition, with zero
// scratch areas and a nil row store. The caller sets both.
func newDatabaseWithoutStore(definition Definition) *Database {
	dataSourceCount := len(definition.DataSources)
	archiveCount := len(definition.Archives)
	db := &Database{
		step:   definition.StepSeconds,
		last:   definition.StartUnixSeconds,
		ds:     slices.Clone(definition.DataSources),
		rra:    slices.Clone(definition.Archives),
		pdp:    make([]pdpPrep, dataSourceCount),
		cdp:    make([][]cdpPrep, archiveCount),
		curRow: make([]int, archiveCount),
	}
	for archiveIndex := range db.cdp {
		db.cdp[archiveIndex] = make([]cdpPrep, dataSourceCount)
	}
	return db
}

// StepSeconds returns the duration of one primary data point in seconds.
func (db *Database) StepSeconds() int64 {
	return db.step
}

// LastUpdateUnixSeconds returns the time of the most recent update in Unix
// seconds.
func (db *Database) LastUpdateUnixSeconds() int64 {
	return db.last
}

// DataSourceNames returns the names of the data sources in the order of the
// definition.
func (db *Database) DataSourceNames() []string {
	names := make([]string, len(db.ds))
	for index, dataSource := range db.ds {
		names[index] = dataSource.Name
	}
	return names
}

// Header is the structure of a database, without its rows.
type Header struct {
	StepSeconds           int64
	LastUpdateUnixSeconds int64
	DataSources           []DataSource
	Archives              []Archive
}

// Header returns a copy of the header.
func (db *Database) Header() Header {
	header := Header{
		StepSeconds:           db.step,
		LastUpdateUnixSeconds: db.last,
		DataSources:           slices.Clone(db.ds),
		Archives:              slices.Clone(db.rra),
	}
	return header
}

// formatLastDS returns the text of the value of an update for last_ds.
// Unknown values become "U". Known values are written in their shortest
// decimal form.
func formatLastDS(value float64) string {
	if isNaN(value) {
		return "U"
	}
	return strconv.FormatFloat(value, 'g', -1, 64)
}

// ErrUpdateNotAfterLastUpdate is wrapped by the error that Update returns
// when the time of an update is not later than the last update. The message
// of that error contains "illegal attempt to update", as in rrdtool.
var ErrUpdateNotAfterLastUpdate = errors.New("minimum one second step")

// Update records vals (one value per data source, NaN for an unknown value)
// at time t in Unix seconds. The time must be later than the last update.
// The local variables have the names of rrdtool (see the glossary at the
// top of this file).
func (db *Database) Update(t int64, vals []float64) error {
	if len(vals) != len(db.ds) {
		return fmt.Errorf("rrd: update: the number of values (%d) differs from the number of data sources (%d)",
			len(vals), len(db.ds))
	}
	if t <= db.last {
		return fmt.Errorf("rrd: illegal attempt to update using time %d when last update time is %d (%w)",
			t, db.last, ErrUpdateNotAfterLastUpdate)
	}
	nds := len(db.ds)
	interval := float64(t - db.last)

	// update_pdp_prep multiplies the GAUGE values by the interval. The
	// product is unknown when the interval is longer than the heartbeat, or
	// when the rate is outside the minimum and maximum of the data source.
	pdpNew := make([]float64, nds)
	for i := range db.ds {
		d := &db.ds[i]
		v := vals[i]
		if !isNaN(v) && float64(d.HeartbeatSeconds) >= interval {
			pdpNew[i] = v * interval
			rate := pdpNew[i] / interval
			if !isNaN(rate) && ((!isNaN(d.Maximum) && rate > d.Maximum) || (!isNaN(d.Minimum) && rate < d.Minimum)) {
				pdpNew[i] = math.NaN()
			}
		} else {
			pdpNew[i] = math.NaN()
		}
		db.pdp[i].lastDS = formatLastDS(v)
	}

	// calculate_elapsed_steps
	step := db.step
	procPdpAge := db.last % step
	procPdpSt := db.last - procPdpAge
	occuPdpAge := t % step
	occuPdpSt := t - occuPdpAge
	var preInt, postInt float64
	if occuPdpSt > procPdpSt {
		preInt = float64(occuPdpSt - db.last)
		postInt = float64(occuPdpAge)
	} else {
		preInt = interval
		postInt = 0
	}
	procPdpCnt := procPdpSt / step
	elapsed := (occuPdpSt - procPdpSt) / step

	if elapsed == 0 {
		// simple_update
		for i := range db.ds {
			p := &db.pdp[i]
			switch {
			case isNaN(pdpNew[i]):
				p.unknownSec += int64(math.Floor(interval))
			case isNaN(p.value):
				p.value = pdpNew[i]
			default:
				p.value += pdpNew[i]
			}
		}
		db.last = t
		return nil
	}

	// process_all_pdp_st and process_pdp_st
	pdpTemp := make([]float64, nds)
	diffPdpSt := elapsed * step
	for i := range db.ds {
		p := &db.pdp[i]
		preUnknown := 0.0
		if isNaN(pdpNew[i]) {
			preUnknown = preInt
		} else {
			if isNaN(p.value) {
				p.value = 0
			}
			p.value += float64(pdpNew[i] / interval * preInt) // see roundedProduct
		}
		// preUnknown is intentionally excluded from the test of the unknown
		// seconds, as in rrdtool. It is still subtracted in the division
		// below.
		if interval > float64(db.ds[i].HeartbeatSeconds) || float64(step)/2.0 < float64(p.unknownSec) {
			pdpTemp[i] = math.NaN()
		} else {
			pdpTemp[i] = p.value / (float64(diffPdpSt-p.unknownSec) - preUnknown)
		}
		if isNaN(pdpNew[i]) {
			p.unknownSec = int64(math.Floor(postInt))
			p.value = math.NaN()
		} else {
			p.unknownSec = 0
			p.value = pdpNew[i] / interval * postInt
		}
	}

	// update_all_cdp_prep
	stepCnt := make([]int64, len(db.rra))
	for r, a := range db.rra {
		cnt := int64(a.StepsPerRow)
		startPdpOffset := cnt - procPdpCnt%cnt
		if startPdpOffset <= elapsed {
			stepCnt[r] = (elapsed-startPdpOffset)/cnt + 1
		}
		for i := range db.ds {
			c := &db.cdp[r][i]
			if cnt > 1 {
				updateCDP(c, a.ConsolidationFunction, pdpTemp[i], stepCnt[r], elapsed, startPdpOffset, cnt, a.XFilesFactor)
				continue
			}
			// reset_cdp sets the primary and the secondary value of rows with
			// one primary data point if elapsed is greater than 2.
			// update_aberrant_cdps sets the primary value if elapsed is 1 or 2.
			// It also sets the secondary value on a second pass if elapsed is 2.
			c.primary = pdpTemp[i]
			if elapsed >= 2 {
				c.secondary = pdpTemp[i]
			}
		}
	}

	// write_to_rras writes the primary value to the first row completed in
	// an archive, and the secondary "fill-in" value to the further rows of a
	// long gap. Only the last Rows of the completed rows are written if an
	// update completes more rows than the archive has. The later rows would
	// overwrite the earlier ones.
	row := make([]float64, nds)
	for r, a := range db.rra {
		n := stepCnt[r]
		if n == 0 {
			continue
		}
		rows := int64(a.Rows)
		k := int64(0)
		if n > rows {
			k = n - rows
		}
		for ; k < n; k++ {
			for i := range db.ds {
				if k == 0 {
					row[i] = db.cdp[r][i].primary
				} else {
					row[i] = db.cdp[r][i].secondary
				}
			}
			if err := db.store.write(r, int((int64(db.curRow[r])+1+k)%rows), row); err != nil {
				return err
			}
		}
		db.curRow[r] = int((int64(db.curRow[r]) + n) % rows)
	}
	db.last = t
	return nil
}

// updateCDP is update_cdp from rrdtool, with initialize_cdp_val and
// initialize_carry_over written inline. The separate function
// calculateCDPVal is the port of calculate_cdp_val.
func updateCDP(c *cdpPrep, cf ConsolidationFunction, pdpTemp float64, rraStepCnt, elapsed, startPdpOffset,
	pdpCnt int64, xff float64) {
	if rraStepCnt == 0 {
		if isNaN(pdpTemp) {
			c.unknownPDPs += elapsed
			return
		}
		c.value = calculateCDPVal(c.value, pdpTemp, elapsed, cf)
		return
	}
	if isNaN(pdpTemp) {
		c.unknownPDPs += startPdpOffset
		c.secondary = math.NaN()
	} else {
		c.secondary = pdpTemp
	}
	if float64(c.unknownPDPs) > float64(pdpCnt)*xff {
		c.primary = math.NaN()
	} else {
		switch cf {
		case Average:
			cum, cur := ifNaN(c.value, 0), ifNaN(pdpTemp, 0)
			c.primary = (cum + float64(cur*float64(startPdpOffset))) / float64(pdpCnt-c.unknownPDPs) // see roundedProduct
		case Maximum:
			cum, cur := ifNaN(c.value, math.Inf(-1)), ifNaN(pdpTemp, math.Inf(-1))
			if cur > cum {
				c.primary = cur
			} else {
				c.primary = cum
			}
		case Minimum:
			cum, cur := ifNaN(c.value, math.Inf(1)), ifNaN(pdpTemp, math.Inf(1))
			if cur < cum {
				c.primary = cur
			} else {
				c.primary = cum
			}
		default:
			c.primary = pdpTemp
		}
	}
	into := (elapsed - startPdpOffset) % pdpCnt
	switch {
	case into == 0 || isNaN(pdpTemp):
		switch cf {
		case Maximum:
			c.value = math.Inf(-1)
		case Minimum:
			c.value = math.Inf(1)
		case Average:
			c.value = 0
		default:
			c.value = math.NaN()
		}
	case cf == Average:
		c.value = pdpTemp * float64(into)
	default:
		c.value = pdpTemp
	}
	if isNaN(pdpTemp) {
		c.unknownPDPs = into
	} else {
		c.unknownPDPs = 0
	}
}

// roundedProduct is the name of this note about the conversions that are
// marked with "see roundedProduct". rrdtool multiplies and then adds in
// several places. The port rounds the product before the addition there,
// written as float64(a*b) + c. The Go compiler may otherwise fuse the
// multiplication and the addition into one FMA instruction. An FMA
// instruction rounds only once. The compiler fuses them on arm64, and on
// amd64 only when GOAMD64 is v3 or higher. Therefore, Macs with arm64
// processors and Linux servers with amd64 processors would write different
// files from the same measurements. The last bits on arm64 would also differ
// from those of rrdtool and of the Elixir reference.
// TestElixirReferenceDifferential compares the results with the Elixir
// reference on both architectures. In addition, tests/cross/check.sh
// verifies that the arm64 assembly of this package does not contain a fused
// multiply-add instruction.

// calculateCDPVal is calculate_cdp_val from rrdtool. It returns the value of
// the row in progress, cdpVal, after elapsed steps of value pdpTemp are
// added to the row.
func calculateCDPVal(cdpVal, pdpTemp float64, elapsed int64, cf ConsolidationFunction) float64 {
	if isNaN(cdpVal) {
		if cf == Average {
			pdpTemp *= float64(elapsed)
		}
		return pdpTemp
	}
	switch cf {
	case Average:
		return cdpVal + float64(pdpTemp*float64(elapsed)) // see roundedProduct
	case Minimum:
		if pdpTemp < cdpVal {
			return pdpTemp
		}
		return cdpVal
	case Maximum:
		if pdpTemp > cdpVal {
			return pdpTemp
		}
		return cdpVal
	}
	return pdpTemp
}

// memStore stores the rows of all archives in memory.
type memStore struct {
	dataSourceCount int
	// rowsByArchive[archiveIndex] contains the rows of that archive, one
	// after another.
	rowsByArchive [][]float64
}

// newMemStore returns an in-memory store whose rows are all unknown.
func newMemStore(archives []Archive, dataSourceCount int) *memStore {
	store := &memStore{dataSourceCount: dataSourceCount, rowsByArchive: make([][]float64, len(archives))}
	for archiveIndex, archive := range archives {
		rows := make([]float64, archive.Rows*dataSourceCount)
		for index := range rows {
			rows[index] = math.NaN()
		}
		store.rowsByArchive[archiveIndex] = rows
	}
	return store
}

func (store *memStore) read(archiveIndex int, rowIndex int, destination []float64) error {
	rows := store.rowsByArchive[archiveIndex]
	copy(destination, rows[rowIndex*store.dataSourceCount:(rowIndex+1)*store.dataSourceCount])
	return nil
}

func (store *memStore) write(archiveIndex int, rowIndex int, source []float64) error {
	rows := store.rowsByArchive[archiveIndex]
	copy(rows[rowIndex*store.dataSourceCount:(rowIndex+1)*store.dataSourceCount], source)
	return nil
}
