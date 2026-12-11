package rrd

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// The subprocess of TestCrossProcessLockBlocksWriter holds a writer's lock
// until the parent closes its stdin.
func TestMain(m *testing.M) {
	if path := os.Getenv("RRD_TEST_HOLD_LOCK"); path != "" {
		err := withOpenFile(path, true, func(openedFile) error {
			fmt.Println("locked")
			_, err := io.Copy(io.Discard, os.Stdin)
			return err
		})
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func smokeSpec(start int64, pings int) Definition {
	ds := []DataSource{gauge("uptime", 600), {Name: "loss", HeartbeatSeconds: 600, Minimum: 0, Maximum: float64(pings)}, {Name: "median", HeartbeatSeconds: 600, Minimum: 0, Maximum: nan}}
	for i := 1; i <= pings; i++ {
		ds = append(ds, DataSource{Name: fmt.Sprintf("ping%d", i), HeartbeatSeconds: 600, Minimum: 0, Maximum: nan})
	}
	return Definition{StepSeconds: 300, StartUnixSeconds: start, DataSources: ds, Archives: []Archive{
		{Average, 0.5, 1, 50}, {Average, 0.5, 12, 20}, {Minimum, 0.5, 12, 20}, {Maximum, 0.5, 12, 20},
	}}
}

func randomVals(rng *rand.Rand, n int) []float64 {
	v := make([]float64, n)
	for i := range v {
		if rng.Intn(8) == 0 {
			v[i] = nan
		} else {
			v[i] = rng.Float64() * 0.2
		}
	}
	return v
}

// statesEqual compares all parts of two databases bit for bit.
func statesEqual(t *testing.T, what string, a, b *Database) {
	t.Helper()
	if a.step != b.step || a.last != b.last || len(a.ds) != len(b.ds) || len(a.rra) != len(b.rra) {
		t.Fatalf("%s: header differs: step %d/%d last %d/%d", what, a.step, b.step, a.last, b.last)
	}
	for i := range a.ds {
		x, y := a.ds[i], b.ds[i]
		if x.Name != y.Name || x.HeartbeatSeconds != y.HeartbeatSeconds || !sameBits(x.Minimum, y.Minimum) || !sameBits(x.Maximum, y.Maximum) {
			t.Fatalf("%s: ds %d differs %+v %+v", what, i, x, y)
		}
		p, q := a.pdp[i], b.pdp[i]
		if p.lastDS != q.lastDS || p.unknownSec != q.unknownSec || !sameBits(p.value, q.value) {
			t.Fatalf("%s: pdp %d differs %+v %+v", what, i, p, q)
		}
	}
	for r := range a.rra {
		if a.rra[r] != b.rra[r] || a.curRow[r] != b.curRow[r] {
			t.Fatalf("%s: rra %d differs %+v/%d %+v/%d", what, r, a.rra[r], a.curRow[r], b.rra[r], b.curRow[r])
		}
		for d := range a.ds {
			c, e := a.cdp[r][d], b.cdp[r][d]
			if !sameBits(c.value, e.value) || c.unknownPDPs != e.unknownPDPs || !sameBits(c.primary, e.primary) || !sameBits(c.secondary, e.secondary) {
				t.Fatalf("%s: cdp %d/%d differs %+v %+v", what, r, d, c, e)
			}
		}
		ra, rb := make([]float64, len(a.ds)), make([]float64, len(a.ds))
		for row := 0; row < a.rra[r].Rows; row++ {
			if err := a.store.read(r, row, ra); err != nil {
				t.Fatal(err)
			}
			if err := b.store.read(r, row, rb); err != nil {
				t.Fatal(err)
			}
			for d := range ra {
				if !sameBits(ra[d], rb[d]) {
					t.Fatalf("%s: archive %d row %d ds %d: %v vs %v", what, r, row, d, ra[d], rb[d])
				}
			}
		}
	}
}

func TestFileMatchesMemory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "Local", "Host.sprrd") // Create must create the parent directories
	spec := smokeSpec(1000, 5)
	if err := Create(path, spec); err != nil {
		t.Fatal(err)
	}
	mem := mustNew(t, spec)
	rng := rand.New(rand.NewSource(5))
	ts := int64(1000)
	for i := 0; i < 400; i++ {
		ts += 1 + rng.Int63n(500)
		v := randomVals(rng, len(spec.DataSources))
		errMem, errFile := mem.Update(ts, v), Update(path, ts, v)
		if (errMem == nil) != (errFile == nil) {
			t.Fatalf("update %d: memory %v, file %v", i, errMem, errFile)
		}
	}
	disk, err := LoadDatabase(path)
	if err != nil {
		t.Fatal(err)
	}
	statesEqual(t, "file vs memory", disk, mem)
	for _, cf := range []ConsolidationFunction{Average, Minimum, Maximum} {
		a, err1 := Fetch(path, cf, ts-20*3600, ts, 300)
		b, err2 := mem.Fetch(cf, ts-20*3600, ts, 300)
		if err1 != nil || err2 != nil {
			t.Fatal(err1, err2)
		}
		for i := range b.Rows {
			for d := range b.Rows[i] {
				if !sameBits(a.Rows[i][d], b.Rows[i][d]) {
					t.Fatalf("%v fetch differs at %d/%d", cf, i, d)
				}
			}
		}
	}
	info, err := ReadHeader(path)
	if err != nil || info.LastUpdateUnixSeconds != ts || len(info.DataSources) != 8 {
		t.Fatalf("ReadHeader %+v %v", info, err)
	}
}

func TestCreateRefusesExistingFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "x.sprrd")
	if err := Create(path, smokeSpec(1, 2)); err != nil {
		t.Fatal(err)
	}
	if err := Create(path, smokeSpec(1, 2)); err == nil || !strings.Contains(err.Error(), "exists") {
		t.Fatalf("second Create: %v", err)
	}
}

func TestUpdateBatchEqualsSequential(t *testing.T) {
	dir := t.TempDir()
	a, b := filepath.Join(dir, "a.sprrd"), filepath.Join(dir, "b.sprrd")
	spec := smokeSpec(5000, 3)
	for _, p := range []string{a, b} {
		if err := Create(p, spec); err != nil {
			t.Fatal(err)
		}
	}
	rng := rand.New(rand.NewSource(9))
	var batch []Sample
	ts := int64(5000)
	for i := 0; i < 100; i++ {
		ts += 50 + rng.Int63n(300)
		v := randomVals(rng, 6)
		batch = append(batch, Sample{TimestampUnixSeconds: ts, Values: v})
		if err := Update(a, ts, v); err != nil {
			t.Fatal(err)
		}
	}
	if err := UpdateBatch(b, batch); err != nil {
		t.Fatal(err)
	}
	da, _ := LoadDatabase(a)
	db, _ := LoadDatabase(b)
	statesEqual(t, "batch", da, db)
	// UpdateBatch must reject the whole batch when one of its samples is
	// invalid.
	if err := UpdateBatch(b, []Sample{{TimestampUnixSeconds: ts + 10, Values: make([]float64, 6)}, {TimestampUnixSeconds: ts + 5, Values: make([]float64, 6)}}); err == nil {
		t.Fatal("non-monotonic batch accepted")
	}
	if info, _ := ReadHeader(b); info.LastUpdateUnixSeconds != ts {
		t.Fatalf("rejected batch partially applied: last %d", info.LastUpdateUnixSeconds)
	}
}

func TestLoadRejectsForeignAndBrokenFiles(t *testing.T) {
	dir := t.TempDir()
	rrdtool := filepath.Join(dir, "old.rrd")
	os.WriteFile(rrdtool, append([]byte("RRD\x000003\x00\x00\x00"), make([]byte, 200)...), 0o644)
	if _, err := LoadDatabase(rrdtool); err == nil || !strings.Contains(err.Error(), "rrdtool dump") {
		t.Fatalf("rrdtool file: %v", err)
	}
	empty := filepath.Join(dir, "empty.sprrd")
	os.WriteFile(empty, nil, 0o644)
	if _, err := LoadDatabase(empty); err == nil {
		t.Fatal("empty file accepted")
	}
	junk := filepath.Join(dir, "junk.sprrd")
	os.WriteFile(junk, []byte(strings.Repeat("not a database ", 100)), 0o644)
	if _, err := LoadDatabase(junk); err == nil {
		t.Fatal("junk accepted")
	}
	if _, err := LoadDatabase(filepath.Join(dir, "missing.sprrd")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("missing file: %v", err)
	}
}

// headerSlots returns the byte offsets and the sequence numbers of both
// header slots.
func headerSlots(t *testing.T, path string) (offs [2]int64, seqs [2]uint64) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	slotSize := int64(binary.LittleEndian.Uint32(b[12:16]))
	for i := 0; i < 2; i++ {
		offs[i] = 16 + int64(i)*slotSize
		seqs[i] = binary.LittleEndian.Uint64(b[offs[i]:])
	}
	return
}

func flipByte(t *testing.T, path string, off int64) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	b := make([]byte, 1)
	f.ReadAt(b, off)
	b[0] ^= 0x5a
	f.WriteAt(b, off)
}

// TestTornHeaderFallsBackToPreviousSlot checks that the database file remains
// usable after a torn or corrupted header write, because the previous header
// slot is still valid. After the lost update is applied again, the file must
// have exactly the state of the in-memory database that received the same
// updates.
func TestTornHeaderFallsBackToPreviousSlot(t *testing.T) {
	path := filepath.Join(t.TempDir(), "x.sprrd")
	spec := smokeSpec(1000, 4)
	Create(path, spec)
	before := mustNew(t, spec)
	after := mustNew(t, spec)
	rng := rand.New(rand.NewSource(77))
	ts := int64(1000)
	var last []float64
	for i := 0; i < 60; i++ {
		ts += 300
		last = randomVals(rng, 7)
		if i < 59 {
			mustUpdate(t, before, ts, last...)
		}
		mustUpdate(t, after, ts, last...)
		if err := Update(path, ts, last); err != nil {
			t.Fatal(err)
		}
	}
	offs, seqs := headerSlots(t, path)
	newest := 0
	if seqs[1] > seqs[0] {
		newest = 1
	}
	flipByte(t, path, offs[newest]+40) // a byte in the body of the newest slot

	got, err := LoadDatabase(path)
	if err != nil {
		t.Fatalf("Load after torn header: %v", err)
	}
	if got.last != before.last {
		t.Fatalf("recovered last_update %d, want previous %d", got.last, before.last)
	}
	// Repeat the update whose header was lost.
	if err := Update(path, ts, last); err != nil {
		t.Fatalf("replay: %v", err)
	}
	got, _ = LoadDatabase(path)
	statesEqual(t, "after replay", got, after)

	// With both slots corrupt, the file cannot be loaded.
	offs, _ = headerSlots(t, path)
	flipByte(t, path, offs[0]+40)
	flipByte(t, path, offs[1]+40)
	if _, err := LoadDatabase(path); err == nil || !strings.Contains(err.Error(), "corrupt") {
		t.Fatalf("both slots corrupt: %v", err)
	}
}

func TestTruncatedDataRegionIsRejected(t *testing.T) {
	path := filepath.Join(t.TempDir(), "x.sprrd")
	Create(path, smokeSpec(1000, 3))
	st, _ := os.Stat(path)
	os.Truncate(path, st.Size()-8)
	if _, err := LoadDatabase(path); err == nil || !strings.Contains(err.Error(), "size") {
		t.Fatalf("truncated file: %v", err)
	}
	if err := Update(path, 2000, make([]float64, 6)); err == nil {
		t.Fatal("update of truncated file accepted")
	}
}

// TestConcurrentReadersSeeConsistentState checks that readers with a shared
// lock never read a half-applied update. With a step of 1 second and one
// update per second, the row that ends at time T contains exactly T.
// Therefore, torn reads return different values.
func TestConcurrentReadersSeeConsistentState(t *testing.T) {
	path := filepath.Join(t.TempDir(), "c.sprrd")
	if err := Create(path, Definition{StepSeconds: 1, StartUnixSeconds: 1000, DataSources: []DataSource{gauge("t", 2)}, Archives: []Archive{{Average, 0.5, 1, 64}}}); err != nil {
		t.Fatal(err)
	}
	const updates = 400
	done := make(chan struct{})
	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for r := 0; r < 4; r++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-done:
					return
				default:
				}
				res, err := Fetch(path, Average, 1000, 1000+updates, 1)
				if err != nil {
					errs <- err
					return
				}
				for i, row := range res.Rows {
					end := res.StartUnixSeconds + int64(i+1)*res.StepSeconds
					if v := row[0]; !math.IsNaN(v) && v != float64(end) {
						errs <- fmt.Errorf("row ending %d holds %v", end, v)
						return
					}
				}
			}
		}()
	}
	for i := int64(1); i <= updates; i++ {
		if err := Update(path, 1000+i, []float64{float64(1000 + i)}); err != nil {
			t.Fatal(err)
		}
	}
	close(done)
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
}

func TestCrossProcessLockBlocksWriter(t *testing.T) {
	path := filepath.Join(t.TempDir(), "l.sprrd")
	if err := Create(path, smokeSpec(1000, 1)); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^$")
	cmd.Env = append(os.Environ(), "RRD_TEST_HOLD_LOCK="+path)
	cmd.Stderr = os.Stderr
	release, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		release.Close()
		if err := cmd.Wait(); err != nil {
			t.Error(err)
		}
	}()
	if line, err := bufio.NewReader(out).ReadString('\n'); err != nil || line != "locked\n" {
		t.Fatalf("waiting for the child's lock: %q, %v", line, err)
	}

	started := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		close(started)
		done <- Update(path, 1300, make([]float64, 4))
	}()
	<-started
	select {
	case err := <-done:
		t.Fatalf("Update returned while the child held the lock: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	if err := release.Close(); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestHostileHeaderDoesNotAllocate(t *testing.T) {
	path := filepath.Join(t.TempDir(), "h.sprrd")
	Create(path, smokeSpec(1000, 1))
	b, _ := os.ReadFile(path)
	// Both header copies have a false row count with valid checksums. The
	// plausible count must be detected by the check of the file size, while
	// the absurd count must be detected by validation. The claimed size must
	// not be allocated in either case.
	for _, c := range []struct {
		rows int
		want string
	}{{1 << 20, "size"}, {1<<31 - 1, "corrupt"}} {
		p := filepath.Join(t.TempDir(), "forged.sprrd")
		os.WriteFile(p, forgeRows(b, c.rows), 0o644)
		if _, err := LoadDatabase(p); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Fatalf("rows=%d: err %v, want mention of %q", c.rows, err, c.want)
		}
	}
	// When only one copy is false, the correct copy is used.
	slotSize := int(binary.LittleEndian.Uint32(b[12:16]))
	half := append([]byte(nil), b...)
	copy(half[preambleBytes:preambleBytes+slotSize], forgeRows(b, 1<<20)[preambleBytes:preambleBytes+slotSize])
	p := filepath.Join(t.TempDir(), "half.sprrd")
	os.WriteFile(p, half, 0o644)
	db, err := LoadDatabase(p)
	if err != nil {
		t.Fatalf("honest copy not used: %v", err)
	}
	if db.rra[0].Rows != 50 {
		t.Fatalf("loaded the lying copy: rows %d", db.rra[0].Rows)
	}
}

func FuzzLoad(f *testing.F) {
	dir := f.TempDir()
	p := filepath.Join(dir, "seed.sprrd")
	Create(p, smokeSpec(1000, 2))
	Update(p, 1300, []float64{1, 0, 0.1, 0.1, 0.2})
	seed, _ := os.ReadFile(p)
	f.Add(seed)
	f.Add([]byte("SPNGRRD\x00"))
	f.Fuzz(func(t *testing.T, data []byte) {
		path := filepath.Join(t.TempDir(), "f.sprrd")
		if err := os.WriteFile(path, data, 0o644); err != nil {
			t.Skip()
		}
		db, err := LoadDatabase(path)
		if err != nil {
			return
		}
		// These calls must not panic, because databases that LoadDatabase
		// accepts must be usable. Their results are not checked.
		_ = db.Header()
		_, _ = db.Fetch(Average, 0, db.last, db.step)
	})
}

func TestWriteSyncAndCloseReportsAFailedWrite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "opened-for-reading")
	if err := os.WriteFile(path, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	// Because the file is opened only for reading, writes to it fail, as they
	// would on a full disk.
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := writeSyncAndClose(file, []byte("rows")); err == nil {
		t.Fatal("writeSyncAndClose returned no error for a write that failed")
	}
}
