package rrd

import (
	"encoding/binary"
	"testing"
)

// forgeRows returns a copy of a database file in which both header copies
// have `rows` rows for the first archive, with valid checksums. The false
// row count can be detected only by validation or by the check of the file
// size.
func forgeRows(file []byte, rows int) []byte {
	slotBytes := int(binary.LittleEndian.Uint32(file[12:16]))
	forged := append([]byte(nil), file...)
	for slotIndex := 0; slotIndex < 2; slotIndex++ {
		offset := preambleBytes + slotIndex*slotBytes
		decoded, err := decodeSlot(file[offset : offset+slotBytes])
		if err != nil {
			panic(err)
		}
		decoded.database.rra[0].Rows = rows
		copy(forged[offset:offset+slotBytes], encodeSlot(decoded.database, decoded.sequence, slotBytes))
	}
	return forged
}

// logicalEqual compares two databases as statesEqual does, but with the rows
// of each archive in chronological order. The positions of the rows in the
// ring may differ, because restoring a dump places the newest row at the end
// of the ring, as rrdtool does.
func logicalEqual(t *testing.T, what string, first *Database, second *Database) {
	t.Helper()
	statesEqual(t, what, rotatedToNewestLast(t, first), rotatedToNewestLast(t, second))
}

// rotatedToNewestLast returns a copy of db with its rows in memory, where the
// newest row of each archive is the last row.
func rotatedToNewestLast(t *testing.T, db *Database) *Database {
	t.Helper()
	rotated := *db
	rotated.curRow = make([]int, len(db.curRow))
	store := &memStore{dataSourceCount: len(db.ds), rowsByArchive: make([][]float64, len(db.rra))}
	row := make([]float64, len(db.ds))
	for archiveIndex, archive := range db.rra {
		for oldestFirstIndex := 0; oldestFirstIndex < archive.Rows; oldestFirstIndex++ {
			rowIndex := (db.curRow[archiveIndex] + 1 + oldestFirstIndex) % archive.Rows
			err := db.store.read(archiveIndex, rowIndex, row)
			if err != nil {
				t.Fatal(err)
			}
			store.rowsByArchive[archiveIndex] = append(store.rowsByArchive[archiveIndex], row...)
		}
		rotated.curRow[archiveIndex] = archive.Rows - 1
	}
	rotated.store = store
	return &rotated
}
