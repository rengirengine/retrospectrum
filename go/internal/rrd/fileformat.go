package rrd

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"math"
)

// Database files consist of a preamble, two copies of the header in slots A
// and B, and the rows of the archives. All integers and floating-point
// numbers in the files are little-endian. Therefore, files written on arm64
// Macs are read in the same way on amd64 Linux computers.
//
//	preamble  16 bytes  magic "SPNGRRD\0", version u32, slotSize u32
//	slot A    slotSize  header copy (seq u64, crc32 u32, bodyLen u32, body)
//	slot B    slotSize  header copy
//	data      for each archive, Rows rows of len(DataSources) float64 values
//
// UpdateBatch writes the changed rows first. Then it writes the header, with
// seq increased by one, into the slot of the older copy. This order keeps at
// least one copy of the header valid after a crash or a torn write. The
// valid copy with the highest seq is used when the file is opened. An update
// can write its rows and then lose its header. Relative to the copy in use,
// the rows of that update are the oldest rows of the ring. Fetches of the
// oldest rows return the values of the lost update until later updates
// write these rows again.
//
// The body of a header copy contains step i64, last i64, nds u32, nrra u32
// and 8 reserved bytes, followed by the records below.
//
//	nds  x DS   name[32] heartbeat i64 min f64 max f64 reserved 8
//	nds  x PDP  lastDS[32] unknownSec i64 value f64
//	nrra x RRA  cf u32 steps u32 rows u32 reserved u32 xff f64 curRow u64
//	nrra x nds x CDP  value f64 unknownPDPs i64 primary f64 secondary f64
//
// The names are those of rrd.go and its glossary. nrra is the number of
// archives.
const (
	fileMagic     = "SPNGRRD\x00"
	formatVersion = 1
	preambleBytes = 16
	// slotHeaderBytes is the size of the fields before the body of a slot.
	slotHeaderBytes = 16
	// bodyFixedBytes is the size of the fixed fields of a body, before its
	// first record.
	bodyFixedBytes        = 32
	dataSourceRecordBytes = 64
	pdpRecordBytes        = 48
	archiveRecordBytes    = 32
	cdpRecordBytes        = 32
	// valueBytes is the size of one stored value, a float64.
	valueBytes = 8
)

// bodyBytes returns the size of a header body.
func bodyBytes(dataSourceCount int, archiveCount int) int {
	return bodyFixedBytes + dataSourceCount*(dataSourceRecordBytes+pdpRecordBytes) + archiveCount*archiveRecordBytes +
		archiveCount*dataSourceCount*cdpRecordBytes
}

// slotBytesFor returns the size of a header slot. A slot contains the slot
// header and the body. The size is rounded to the next multiple of 8 bytes.
// The data after the slots is then aligned to 8 bytes.
func slotBytesFor(dataSourceCount int, archiveCount int) int {
	return (slotHeaderBytes + bodyBytes(dataSourceCount, archiveCount) + 7) &^ 7
}

// fileLayout contains the positions of the parts of a database in its file.
type fileLayout struct {
	slotBytes int64
	// rowsOffset is the position of the first row of the first archive.
	rowsOffset int64
	// archiveOffsets contains the position of the first row of each archive.
	archiveOffsets []int64
	// fileBytes is the size of the file.
	fileBytes int64
}

// fileLayoutFor returns the layout of the file for db.
func fileLayoutFor(db *Database) fileLayout {
	layout := fileLayout{slotBytes: int64(slotBytesFor(len(db.ds), len(db.rra)))}
	layout.rowsOffset = preambleBytes + 2*layout.slotBytes
	offset := layout.rowsOffset
	for _, archive := range db.rra {
		layout.archiveOffsets = append(layout.archiveOffsets, offset)
		offset += int64(archive.Rows) * int64(len(db.ds)) * valueBytes
	}
	layout.fileBytes = offset
	return layout
}

// putName writes a name into a zeroed, fixed-size field.
func putName(field []byte, name string) {
	copy(field, name)
}

// getName reads a name from a fixed-size field. Names that are shorter than
// the field end at the first NUL byte.
func getName(field []byte) string {
	end := bytes.IndexByte(field, 0)
	if end < 0 {
		end = len(field)
	}
	return string(field[:end])
}

// encodeSlot serializes the header of db into a slot with the given sequence
// number.
func encodeSlot(db *Database, sequence uint64, slotBytes int) []byte {
	slot := make([]byte, slotBytes)
	binary.LittleEndian.PutUint64(slot[0:], sequence)
	binary.LittleEndian.PutUint32(slot[12:], uint32(bodyBytes(len(db.ds), len(db.rra))))
	body := slot[slotHeaderBytes:]
	binary.LittleEndian.PutUint64(body[0:], uint64(db.step))
	binary.LittleEndian.PutUint64(body[8:], uint64(db.last))
	binary.LittleEndian.PutUint32(body[16:], uint32(len(db.ds)))
	binary.LittleEndian.PutUint32(body[20:], uint32(len(db.rra)))
	record := body[bodyFixedBytes:]
	for _, dataSource := range db.ds {
		putName(record[0:32], dataSource.Name)
		binary.LittleEndian.PutUint64(record[32:], uint64(dataSource.HeartbeatSeconds))
		binary.LittleEndian.PutUint64(record[40:], math.Float64bits(dataSource.Minimum))
		binary.LittleEndian.PutUint64(record[48:], math.Float64bits(dataSource.Maximum))
		record = record[dataSourceRecordBytes:]
	}
	for _, prep := range db.pdp {
		putName(record[0:32], prep.lastDS)
		binary.LittleEndian.PutUint64(record[32:], uint64(prep.unknownSec))
		binary.LittleEndian.PutUint64(record[40:], math.Float64bits(prep.value))
		record = record[pdpRecordBytes:]
	}
	for archiveIndex, archive := range db.rra {
		binary.LittleEndian.PutUint32(record[0:], uint32(archive.ConsolidationFunction))
		binary.LittleEndian.PutUint32(record[4:], uint32(archive.StepsPerRow))
		binary.LittleEndian.PutUint32(record[8:], uint32(archive.Rows))
		binary.LittleEndian.PutUint64(record[16:], math.Float64bits(archive.XFilesFactor))
		binary.LittleEndian.PutUint64(record[24:], uint64(db.curRow[archiveIndex]))
		record = record[archiveRecordBytes:]
	}
	for archiveIndex := range db.rra {
		for _, prep := range db.cdp[archiveIndex] {
			binary.LittleEndian.PutUint64(record[0:], math.Float64bits(prep.value))
			binary.LittleEndian.PutUint64(record[8:], uint64(prep.unknownPDPs))
			binary.LittleEndian.PutUint64(record[16:], math.Float64bits(prep.primary))
			binary.LittleEndian.PutUint64(record[24:], math.Float64bits(prep.secondary))
			record = record[cdpRecordBytes:]
		}
	}
	binary.LittleEndian.PutUint32(slot[8:], slotCRC(slot))
	return slot
}

// slotCRC returns the checksum of a slot, computed over the body and over the
// fields of the slot header except the checksum itself.
func slotCRC(slot []byte) uint32 {
	bodyLength := int(binary.LittleEndian.Uint32(slot[12:]))
	checksum := crc32.NewIEEE()
	// The errors are discarded because the Write method of hash.Hash never
	// returns an error.
	_, _ = checksum.Write(slot[0:8])
	_, _ = checksum.Write(slot[12 : slotHeaderBytes+bodyLength])
	return checksum.Sum32()
}

var errCorruptHeaderCopy = errors.New("corrupt header copy")

// headerCopy is one decoded copy of the header of a file.
type headerCopy struct {
	// database contains the decoded header and scratch areas. Its row store
	// is nil until the caller sets one.
	database *Database
	sequence uint64
}

// decodeSlot parses and validates one header copy. It checks all sizes
// before it allocates anything.
func decodeSlot(slot []byte) (headerCopy, error) {
	if len(slot) < slotHeaderBytes+bodyFixedBytes {
		return headerCopy{}, errCorruptHeaderCopy
	}
	sequence := binary.LittleEndian.Uint64(slot[0:])
	bodyLength := int(binary.LittleEndian.Uint32(slot[12:]))
	if bodyLength < bodyFixedBytes || slotHeaderBytes+bodyLength > len(slot) {
		return headerCopy{}, errCorruptHeaderCopy
	}
	if binary.LittleEndian.Uint32(slot[8:]) != slotCRC(slot) {
		return headerCopy{}, errCorruptHeaderCopy
	}
	body := slot[slotHeaderBytes : slotHeaderBytes+bodyLength]
	dataSourceCount := int(binary.LittleEndian.Uint32(body[16:]))
	archiveCount := int(binary.LittleEndian.Uint32(body[20:]))
	hasPlausibleCounts := dataSourceCount >= 1 && dataSourceCount <= maximumDataSources &&
		archiveCount >= 1 && archiveCount <= maximumArchives
	if !hasPlausibleCounts || bodyBytes(dataSourceCount, archiveCount) != bodyLength {
		return headerCopy{}, errCorruptHeaderCopy
	}
	dataSourceRecords := body[bodyFixedBytes:]
	pdpRecords := dataSourceRecords[dataSourceCount*dataSourceRecordBytes:]
	archiveRecords := pdpRecords[dataSourceCount*pdpRecordBytes:]
	cdpRecords := archiveRecords[archiveCount*archiveRecordBytes:]
	definition := Definition{
		StepSeconds:      int64(binary.LittleEndian.Uint64(body[0:])),
		StartUnixSeconds: int64(binary.LittleEndian.Uint64(body[8:])),
		DataSources:      decodeDataSourceRecords(dataSourceRecords, dataSourceCount),
	}
	archives, currentRows, err := decodeArchiveRecords(archiveRecords, archiveCount)
	if err != nil {
		return headerCopy{}, err
	}
	definition.Archives = archives
	err = definition.validate()
	if err != nil {
		return headerCopy{}, fmt.Errorf("%w: %v", errCorruptHeaderCopy, err)
	}
	db := newDatabaseWithoutStore(definition)
	copy(db.curRow, currentRows)
	err = decodePDPRecords(pdpRecords, db.pdp)
	if err != nil {
		return headerCopy{}, err
	}
	err = decodeCDPRecords(cdpRecords, db.cdp)
	if err != nil {
		return headerCopy{}, err
	}
	return headerCopy{database: db, sequence: sequence}, nil
}

// decodeDataSourceRecords reads count data source records.
func decodeDataSourceRecords(records []byte, count int) []DataSource {
	dataSources := make([]DataSource, 0, count)
	for index := 0; index < count; index++ {
		record := records[index*dataSourceRecordBytes:]
		dataSource := DataSource{
			Name:             getName(record[0:32]),
			HeartbeatSeconds: int64(binary.LittleEndian.Uint64(record[32:])),
			Minimum:          math.Float64frombits(binary.LittleEndian.Uint64(record[40:])),
			Maximum:          math.Float64frombits(binary.LittleEndian.Uint64(record[48:])),
		}
		dataSources = append(dataSources, dataSource)
	}
	return dataSources
}

// decodeArchiveRecords reads count archive records. It returns the
// archives together with the row written last in each archive.
func decodeArchiveRecords(records []byte, count int) ([]Archive, []int, error) {
	archives := make([]Archive, 0, count)
	currentRows := make([]int, count)
	for index := 0; index < count; index++ {
		record := records[index*archiveRecordBytes:]
		archive := Archive{
			ConsolidationFunction: ConsolidationFunction(binary.LittleEndian.Uint32(record[0:])),
			StepsPerRow:           int(binary.LittleEndian.Uint32(record[4:])),
			Rows:                  int(binary.LittleEndian.Uint32(record[8:])),
			XFilesFactor:          math.Float64frombits(binary.LittleEndian.Uint64(record[16:])),
		}
		currentRow := binary.LittleEndian.Uint64(record[24:])
		if currentRow >= uint64(archive.Rows) {
			return nil, nil, errCorruptHeaderCopy
		}
		archives = append(archives, archive)
		currentRows[index] = int(currentRow)
	}
	return archives, currentRows, nil
}

// decodePDPRecords reads one primary data point record per data source
// into preps.
func decodePDPRecords(records []byte, preps []pdpPrep) error {
	for index := range preps {
		record := records[index*pdpRecordBytes:]
		prep := pdpPrep{
			lastDS:     getName(record[0:32]),
			unknownSec: int64(binary.LittleEndian.Uint64(record[32:])),
			value:      math.Float64frombits(binary.LittleEndian.Uint64(record[40:])),
		}
		if prep.unknownSec < 0 {
			return errCorruptHeaderCopy
		}
		preps[index] = prep
	}
	return nil
}

// decodeCDPRecords reads one consolidated data point record per archive
// and data source into preps.
func decodeCDPRecords(records []byte, preps [][]cdpPrep) error {
	for archiveIndex := range preps {
		for dataSourceIndex := range preps[archiveIndex] {
			prep := cdpPrep{
				value:       math.Float64frombits(binary.LittleEndian.Uint64(records[0:])),
				unknownPDPs: int64(binary.LittleEndian.Uint64(records[8:])),
				primary:     math.Float64frombits(binary.LittleEndian.Uint64(records[16:])),
				secondary:   math.Float64frombits(binary.LittleEndian.Uint64(records[24:])),
			}
			if prep.unknownPDPs < 0 {
				return errCorruptHeaderCopy
			}
			preps[archiveIndex][dataSourceIndex] = prep
			records = records[cdpRecordBytes:]
		}
	}
	return nil
}

// encodeFile serializes a whole database into the bytes of a file, with both
// header copies at sequence number 0.
func encodeFile(db *Database) ([]byte, error) {
	layout := fileLayoutFor(db)
	encoded := make([]byte, layout.fileBytes)
	copy(encoded, fileMagic)
	binary.LittleEndian.PutUint32(encoded[8:], formatVersion)
	binary.LittleEndian.PutUint32(encoded[12:], uint32(layout.slotBytes))
	slot := encodeSlot(db, 0, int(layout.slotBytes))
	copy(encoded[preambleBytes:], slot)
	copy(encoded[preambleBytes+layout.slotBytes:], slot)
	dataSourceCount := len(db.ds)
	row := make([]float64, dataSourceCount)
	for archiveIndex, archive := range db.rra {
		for rowIndex := 0; rowIndex < archive.Rows; rowIndex++ {
			err := db.store.read(archiveIndex, rowIndex, row)
			if err != nil {
				return nil, err
			}
			rowOffset := layout.archiveOffsets[archiveIndex] + int64(rowIndex*dataSourceCount*valueBytes)
			for valueIndex, value := range row {
				binary.LittleEndian.PutUint64(encoded[rowOffset+int64(valueIndex*valueBytes):], math.Float64bits(value))
			}
		}
	}
	return encoded, nil
}
