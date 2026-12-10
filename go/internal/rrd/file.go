package rrd

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"slices"
)

// readNewestHeader reads the preamble and both header copies of file. It
// returns the newest valid copy whose layout matches the slot size in the
// preamble and the size of the file.
func readNewestHeader(file *os.File, path string) (headerCopy, fileLayout, error) {
	fileInfo, err := file.Stat()
	if err != nil {
		return headerCopy{}, fileLayout{}, err
	}
	slotBytes, err := readPreamble(file, path, fileInfo.Size())
	if err != nil {
		return headerCopy{}, fileLayout{}, err
	}
	slots := make([]byte, 2*slotBytes)
	_, err = file.ReadAt(slots, preambleBytes)
	if err != nil {
		return headerCopy{}, fileLayout{}, fmt.Errorf("rrd: %s: %w", path, err)
	}
	candidates := validHeaderCopiesNewestFirst(slots, slotBytes)
	if len(candidates) == 0 {
		return headerCopy{}, fileLayout{}, fmt.Errorf("rrd: %s: corrupt header (both copies are invalid)", path)
	}
	// Valid copies must also match the preamble and the size of the file.
	var mismatch error
	for _, candidate := range candidates {
		layout := fileLayoutFor(candidate.database)
		if layout.slotBytes != slotBytes {
			mismatch = fmt.Errorf("rrd: %s: corrupt header (slot size %d instead of %d)",
				path, slotBytes, layout.slotBytes)
			continue
		}
		if fileInfo.Size() != layout.fileBytes {
			mismatch = fmt.Errorf("rrd: %s: file size %d differs from the %d bytes computed from its header",
				path, fileInfo.Size(), layout.fileBytes)
			continue
		}
		return candidate, layout, nil
	}
	return headerCopy{}, fileLayout{}, mismatch
}

// readPreamble checks the preamble of a file and returns the slot size that
// is stored in it.
func readPreamble(file *os.File, path string, fileBytes int64) (int64, error) {
	preamble := make([]byte, preambleBytes)
	_, readError := file.ReadAt(preamble, 0)
	if bytes.HasPrefix(preamble, []byte("RRD\x00")) {
		return 0, errorForRRDtoolFile(path)
	}
	isTooShort := errors.Is(readError, io.EOF) || errors.Is(readError, io.ErrUnexpectedEOF)
	if isTooShort {
		return 0, fmt.Errorf("rrd: %s: not a retrospectrum database (too short)", path)
	}
	if readError != nil {
		return 0, fmt.Errorf("rrd: %w", readError)
	}
	if string(preamble[:8]) != fileMagic {
		return 0, fmt.Errorf("rrd: %s: not a retrospectrum database", path)
	}
	version := binary.LittleEndian.Uint32(preamble[8:])
	if version != formatVersion {
		return 0, fmt.Errorf("rrd: %s: unsupported format version %d", path, version)
	}
	slotBytes := int64(binary.LittleEndian.Uint32(preamble[12:]))
	if slotBytes < slotHeaderBytes+bodyFixedBytes || preambleBytes+2*slotBytes > fileBytes {
		return 0, fmt.Errorf("rrd: %s: corrupt preamble, or the file is too small (%d bytes)", path, fileBytes)
	}
	return slotBytes, nil
}

// validHeaderCopiesNewestFirst decodes both slots and returns the copies
// that pass validation, with the newest first.
func validHeaderCopiesNewestFirst(slots []byte, slotBytes int64) []headerCopy {
	var copies []headerCopy
	for slotIndex := int64(0); slotIndex < 2; slotIndex++ {
		decoded, err := decodeSlot(slots[slotIndex*slotBytes : (slotIndex+1)*slotBytes])
		if err == nil {
			copies = append(copies, decoded)
		}
	}
	if len(copies) == 2 && copies[1].sequence > copies[0].sequence {
		slices.Reverse(copies)
	}
	return copies
}

// errorForRRDtoolFile returns the error for an rrdtool database file. Its
// message contains the commands that convert the file.
func errorForRRDtoolFile(path string) error {
	return fmt.Errorf("rrd: %s is an rrdtool database (convert it with `rrdtool dump %s > old.xml` and "+
		"`retro import-rrdtool old.xml --target TARGET`)", path, path)
}

// errorAlreadyExists returns the error for an existing file that must not be
// overwritten. errors.Is(err, fs.ErrExist) is true for this error.
func errorAlreadyExists(path string) error {
	return fmt.Errorf("rrd: %s: %w", path, fs.ErrExist)
}

// fileStore reads and writes the rows of the archives in place in a database
// file.
type fileStore struct {
	file            *os.File
	layout          fileLayout
	dataSourceCount int
	// rowBuffer holds the bytes of a row while they are read from the file or
	// written to it.
	rowBuffer []byte
}

// rowOffset returns the position of a row of an archive in the file.
func (store *fileStore) rowOffset(archiveIndex int, rowIndex int) int64 {
	return store.layout.archiveOffsets[archiveIndex] + int64(rowIndex)*int64(store.dataSourceCount)*valueBytes
}

func (store *fileStore) read(archiveIndex int, rowIndex int, destination []float64) error {
	rowBytes := store.rowBuffer[:store.dataSourceCount*valueBytes]
	_, err := store.file.ReadAt(rowBytes, store.rowOffset(archiveIndex, rowIndex))
	if err != nil {
		return fmt.Errorf("rrd: reading row: %w", err)
	}
	for index := range destination[:store.dataSourceCount] {
		destination[index] = math.Float64frombits(binary.LittleEndian.Uint64(rowBytes[index*valueBytes:]))
	}
	return nil
}

func (store *fileStore) write(archiveIndex int, rowIndex int, source []float64) error {
	rowBytes := store.rowBuffer[:store.dataSourceCount*valueBytes]
	for index, value := range source[:store.dataSourceCount] {
		binary.LittleEndian.PutUint64(rowBytes[index*valueBytes:], math.Float64bits(value))
	}
	_, err := store.file.WriteAt(rowBytes, store.rowOffset(archiveIndex, rowIndex))
	if err != nil {
		return fmt.Errorf("rrd: writing row: %w", err)
	}
	return nil
}

// writeFileAtomically creates the parent directories and writes data to
// path. It publishes the file with a hard link if overwrite is false. It
// uses an exclusive create instead on a filesystem without hard links. Both
// methods fail with fs.ErrExist when a file exists at path. They do not
// change that file. Other processes cannot read a partial file, except
// while the exclusive create writes the data.
func writeFileAtomically(path string, data []byte, overwrite bool) error {
	directory := filepath.Dir(path)
	err := os.MkdirAll(directory, 0o755)
	if err != nil {
		return fmt.Errorf("rrd: %w", err)
	}
	if !overwrite {
		// The error is returned here, before anything is written. Another
		// process may create a file at path after this check. That file is
		// still kept, because publishWithoutOverwriting fails when path
		// exists.
		_, statError := os.Lstat(path)
		if statError == nil {
			return errorAlreadyExists(path)
		}
	}
	temporaryFile, err := os.CreateTemp(directory, ".sprrd-*")
	if err != nil {
		return fmt.Errorf("rrd: %w", err)
	}
	// The temporary name is not needed after the data is published, or after
	// the publication failed. Errors from Remove are ignored, because a
	// failed removal leaves at most a hidden temporary file in the directory.
	defer os.Remove(temporaryFile.Name())
	err = writeSyncAndClose(temporaryFile, data)
	if err != nil {
		return fmt.Errorf("rrd: writing %s: %w", path, err)
	}
	if overwrite {
		err = os.Rename(temporaryFile.Name(), path)
		if err != nil {
			return fmt.Errorf("rrd: %w", err)
		}
		return nil
	}
	return publishWithoutOverwriting(temporaryFile.Name(), path, data)
}

// publishWithoutOverwriting makes the written temporary file available as
// path, unless path exists. It uses a hard link. The hard link can fail for
// another reason, for example on a filesystem without hard links.
// publishWithoutOverwriting then writes data again into a file that it
// creates exclusively.
func publishWithoutOverwriting(temporaryPath string, path string, data []byte) error {
	err := os.Link(temporaryPath, path)
	if err == nil {
		return nil
	}
	if errors.Is(err, fs.ErrExist) {
		return errorAlreadyExists(path)
	}
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if errors.Is(err, fs.ErrExist) {
		return errorAlreadyExists(path)
	}
	if err != nil {
		return fmt.Errorf("rrd: %w", err)
	}
	err = writeSyncAndClose(file, data)
	if err != nil {
		// The partial file must not remain at path. The write error is still
		// the error to report if removing it fails.
		_ = os.Remove(path)
		return fmt.Errorf("rrd: writing %s: %w", path, err)
	}
	return nil
}

// writeSyncAndClose writes data to a new file and closes the file after
// flushing it to the disk. It returns the first error. Therefore, failed
// writes (on a full disk, for example) are never published as complete
// files.
func writeSyncAndClose(file *os.File, data []byte) error {
	_, writeError := file.Write(data)
	if writeError != nil {
		// The error from Close is ignored, because the failed write is the
		// error to report. The caller removes the file.
		_ = file.Close()
		return writeError
	}
	syncError := file.Sync()
	closeError := file.Close()
	if syncError != nil {
		return syncError
	}
	return closeError
}

// Create writes a new, empty database file and creates the parent
// directories. Create does not change an existing file at path. It returns
// an error that matches fs.ErrExist instead.
func Create(path string, definition Definition) error {
	db, err := NewInMemoryDatabase(definition)
	if err != nil {
		return err
	}
	return WriteDatabase(path, db, false)
}

// WriteDatabase writes db (header and rows) to the file at path and creates
// the parent directories. WriteDatabase does not change an existing file if
// overwrite is false. It returns an error that matches fs.ErrExist instead.
func WriteDatabase(path string, db *Database, overwrite bool) error {
	encoded, err := encodeFile(db)
	if err != nil {
		return err
	}
	return writeFileAtomically(path, encoded, overwrite)
}

// openedFile is a database file that withOpenFile has opened and locked.
type openedFile struct {
	file *os.File
	// header is the newest valid header copy of the file. The row store of
	// its database is a fileStore that reads and writes file.
	header headerCopy
	layout fileLayout
}

// withOpenFile calls use with the newest header of the database file at
// path, while the file is open and locked. The lock is exclusive for
// writing and shared for reading.
func withOpenFile(path string, forWriting bool, use func(opened openedFile) error) error {
	openFlag := os.O_RDONLY
	if forWriting {
		openFlag = os.O_RDWR
	}
	file, err := os.OpenFile(path, openFlag, 0)
	if err != nil {
		return fmt.Errorf("rrd: %w", err)
	}
	// Errors from Close are ignored. All writes use WriteAt. Its errors have
	// already been returned.
	defer file.Close()
	err = lockFile(file, forWriting)
	if err != nil {
		return fmt.Errorf("rrd: locking %s: %w", path, err)
	}
	defer unlockFile(file)
	header, layout, err := readNewestHeader(file, path)
	if err != nil {
		return err
	}
	header.database.store = &fileStore{
		file:            file,
		layout:          layout,
		dataSourceCount: len(header.database.ds),
		rowBuffer:       make([]byte, len(header.database.ds)*valueBytes),
	}
	return use(openedFile{file: file, header: header, layout: layout})
}

// Sample is one update for UpdateBatch, with a time and one value per data
// source. Unknown values are NaN.
type Sample struct {
	TimestampUnixSeconds int64
	Values               []float64
}

// Update applies one update to the database file at path.
func Update(path string, timestampUnixSeconds int64, values []float64) error {
	samples := []Sample{{TimestampUnixSeconds: timestampUnixSeconds, Values: values}}
	return UpdateBatch(path, samples)
}

// UpdateBatch applies several updates to the database file at path under one
// lock. It validates the whole batch first and rejects it if any sample is
// invalid.
func UpdateBatch(path string, samples []Sample) error {
	return withOpenFile(path, true, func(opened openedFile) error {
		db := opened.header.database
		err := checkSamples(path, db, samples)
		if err != nil {
			return err
		}
		for _, sample := range samples {
			err = db.Update(sample.TimestampUnixSeconds, sample.Values)
			if err != nil {
				return err
			}
		}
		// The new header is written into the slot of the older copy. That
		// slot is A for an even sequence number and B for an odd one.
		nextSequence := opened.header.sequence + 1
		slot := encodeSlot(db, nextSequence, int(opened.layout.slotBytes))
		slotOffset := preambleBytes + int64(nextSequence%2)*opened.layout.slotBytes
		_, err = opened.file.WriteAt(slot, slotOffset)
		if err != nil {
			return fmt.Errorf("rrd: %s: writing header: %w", path, err)
		}
		return nil
	})
}

// checkSamples returns an error for the first sample that has the wrong
// number of values or is not later than the update before it.
func checkSamples(path string, db *Database, samples []Sample) error {
	lastUpdateUnixSeconds := db.last
	for sampleIndex, sample := range samples {
		if len(sample.Values) != len(db.ds) {
			return fmt.Errorf("rrd: %s: sample %d: the number of values (%d) differs from "+
				"the number of data sources (%d)", path, sampleIndex, len(sample.Values), len(db.ds))
		}
		if sample.TimestampUnixSeconds <= lastUpdateUnixSeconds {
			return fmt.Errorf("rrd: %s: illegal attempt to update using time %d when last update time is %d (%w)",
				path, sample.TimestampUnixSeconds, lastUpdateUnixSeconds, ErrUpdateNotAfterLastUpdate)
		}
		lastUpdateUnixSeconds = sample.TimestampUnixSeconds
	}
	return nil
}

// Fetch reads consolidated data from the database file at path (see
// Database.Fetch).
func Fetch(path string, consolidationFunction ConsolidationFunction, startUnixSeconds int64,
	endUnixSeconds int64, resolutionSeconds int64) (*FetchResult, error) {
	var result *FetchResult
	err := withOpenFile(path, false, func(opened openedFile) error {
		db := opened.header.database
		fetched, err := db.Fetch(consolidationFunction, startUnixSeconds, endUnixSeconds, resolutionSeconds)
		result = fetched
		return err
	})
	return result, err
}

// ReadHeader returns the header of the database file at path.
func ReadHeader(path string) (Header, error) {
	var header Header
	err := withOpenFile(path, false, func(opened openedFile) error {
		header = opened.header.database.Header()
		return nil
	})
	return header, err
}

// LoadDatabase reads a whole database file into memory.
func LoadDatabase(path string) (*Database, error) {
	var loaded *Database
	err := withOpenFile(path, false, func(opened openedFile) error {
		store, err := readAllRows(opened)
		if err != nil {
			return fmt.Errorf("rrd: %s: %w", path, err)
		}
		opened.header.database.store = store
		loaded = opened.header.database
		return nil
	})
	return loaded, err
}

// readAllRows copies the rows of all archives from an opened file into
// memory.
func readAllRows(opened openedFile) (*memStore, error) {
	db := opened.header.database
	layout := opened.layout
	rowBytes := make([]byte, layout.fileBytes-layout.rowsOffset)
	_, err := opened.file.ReadAt(rowBytes, layout.rowsOffset)
	// io.EOF is not expected, because the size of the file matched its
	// header when it was opened. The rows after the end of the file are read
	// as zero if it occurs.
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	dataSourceCount := len(db.ds)
	store := &memStore{dataSourceCount: dataSourceCount, rowsByArchive: make([][]float64, len(db.rra))}
	offset := 0
	for archiveIndex, archive := range db.rra {
		values := make([]float64, archive.Rows*dataSourceCount)
		for index := range values {
			values[index] = math.Float64frombits(binary.LittleEndian.Uint64(rowBytes[offset:]))
			offset += valueBytes
		}
		store.rowsByArchive[archiveIndex] = values
	}
	return store, nil
}

// DumpXML writes the database file at path to writer as XML in the format of
// `rrdtool dump`.
func DumpXML(path string, writer io.Writer, options XMLOptions) error {
	db, err := LoadDatabase(path)
	if err != nil {
		return err
	}
	return db.WriteXML(writer, options)
}
