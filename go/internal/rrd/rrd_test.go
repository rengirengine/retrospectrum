package rrd

import (
	"errors"
	"math"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

var nan = math.NaN()

func mustNew(t *testing.T, spec Definition) *Database {
	t.Helper()
	db, err := NewInMemoryDatabase(spec)
	if err != nil {
		t.Fatalf("NewInMemoryDatabase: %v", err)
	}
	return db
}

func mustUpdate(t *testing.T, db *Database, ts int64, vals ...float64) {
	t.Helper()
	if err := db.Update(ts, vals); err != nil {
		t.Fatalf("Update(%d, %v): %v", ts, vals, err)
	}
}

func approx(a, b float64) bool {
	if math.IsNaN(a) || math.IsNaN(b) {
		return math.IsNaN(a) && math.IsNaN(b)
	}
	if a == b {
		return true
	}
	return math.Abs(a-b) <= 1e-12*math.Max(math.Abs(a), math.Abs(b))
}

// column returns the values of the data source with the given name.
func column(t *testing.T, r *FetchResult, name string) []float64 {
	t.Helper()
	dataSourceIndex := slices.Index(r.DataSourceNames, name)
	if dataSourceIndex < 0 {
		t.Fatalf("no column %q in %v", name, r.DataSourceNames)
	}
	values := make([]float64, len(r.Rows))
	for rowIndex, row := range r.Rows {
		values[rowIndex] = row[dataSourceIndex]
	}
	return values
}

func expectSeries(t *testing.T, what string, got, want []float64) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("%s: %d rows %v, want %d rows %v", what, len(got), got, len(want), want)
	}
	for i := range want {
		if !approx(got[i], want[i]) {
			t.Fatalf("%s: row %d = %v want %v\n got  %v\n want %v", what, i, got[i], want[i], got, want)
		}
	}
}

func gauge(name string, hb int64) DataSource {
	return DataSource{Name: name, HeartbeatSeconds: hb, Minimum: nan, Maximum: nan}
}

// ---------------------------------------------------------------- validation

func TestSpecValidation(t *testing.T) {
	ok := Definition{StepSeconds: 300, StartUnixSeconds: 1000, DataSources: []DataSource{gauge("a", 600)}, Archives: []Archive{{ConsolidationFunction: Average, XFilesFactor: 0.5, StepsPerRow: 1, Rows: 10}}}
	if _, err := NewInMemoryDatabase(ok); err != nil {
		t.Fatalf("valid spec rejected: %v", err)
	}
	cases := []struct {
		name string
		mod  func(s *Definition)
		want string
	}{
		{"zero step", func(s *Definition) { s.StepSeconds = 0 }, "step"},
		{"negative start", func(s *Definition) { s.StartUnixSeconds = -1 }, "start"},
		{"no ds", func(s *Definition) { s.DataSources = nil }, "data source"},
		{"no rra", func(s *Definition) { s.Archives = nil }, "archive"},
		{"bad ds name", func(s *Definition) { s.DataSources[0].Name = "a-b" }, "name"},
		{"long ds name", func(s *Definition) { s.DataSources[0].Name = strings.Repeat("x", 20) }, "name"},
		{"dup ds", func(s *Definition) { s.DataSources = append(s.DataSources, gauge("a", 600)) }, "duplicate"},
		{"heartbeat", func(s *Definition) { s.DataSources[0].HeartbeatSeconds = 0 }, "heartbeat"},
		{"min>max", func(s *Definition) { s.DataSources[0].Minimum, s.DataSources[0].Maximum = 5, 1 }, "min"},
		{"xff high", func(s *Definition) { s.Archives[0].XFilesFactor = 1 }, "xff"},
		{"xff neg", func(s *Definition) { s.Archives[0].XFilesFactor = -0.1 }, "xff"},
		{"steps", func(s *Definition) { s.Archives[0].StepsPerRow = 0 }, "steps"},
		{"rows", func(s *Definition) { s.Archives[0].Rows = 0 }, "rows"},
		{"cf", func(s *Definition) { s.Archives[0].ConsolidationFunction = ConsolidationFunction(42) }, "consolidation"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s := ok
			s.DataSources = append([]DataSource(nil), ok.DataSources...)
			s.Archives = append([]Archive(nil), ok.Archives...)
			c.mod(&s)
			_, err := NewInMemoryDatabase(s)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("err = %v, want mention of %q", err, c.want)
			}
		})
	}
}

func TestParseConsolidationFunction(t *testing.T) {
	for in, want := range map[string]ConsolidationFunction{"AVERAGE": Average, "MIN": Minimum, "MAX": Maximum, "LAST": Last, "average": Average} {
		got, err := ParseConsolidationFunction(in)
		if err != nil || got != want {
			t.Fatalf("ParseConsolidationFunction(%q) = %v, %v", in, got, err)
		}
		if strings.ToUpper(in) != got.String() {
			t.Fatalf("String() = %q", got.String())
		}
	}
	if _, err := ParseConsolidationFunction("HWPREDICT"); err == nil {
		t.Fatal("HWPREDICT must be rejected")
	}
}

// ---------------------------------------------------------------- update rules

func TestUpdateRejectsTimeTravelAndBadArity(t *testing.T) {
	db := mustNew(t, Definition{StepSeconds: 300, StartUnixSeconds: 1000, DataSources: []DataSource{gauge("a", 600), gauge("b", 600)}, Archives: []Archive{{Average, 0.5, 1, 10}}})
	if err := db.Update(1000, []float64{1, 2}); err == nil || !strings.Contains(err.Error(), "minimum one second step") {
		t.Fatalf("update at last_update must fail like rrdtool, got %v", err)
	}
	if err := db.Update(999, []float64{1, 2}); err == nil {
		t.Fatal("update in the past must fail")
	}
	if err := db.Update(1300, []float64{1}); err == nil || !strings.Contains(err.Error(), "the number of data sources (2)") {
		t.Fatalf("arity error: %v", err)
	}
	if db.LastUpdateUnixSeconds() != 1000 {
		t.Fatalf("failed updates must not move last_update, got %d", db.LastUpdateUnixSeconds())
	}
}

// TestGoldenAlignedConsolidation checks all consolidation functions and the
// xff with updates on step boundaries.
func TestGoldenAlignedConsolidation(t *testing.T) {
	db := mustNew(t, Definition{StepSeconds: 300, StartUnixSeconds: 900, DataSources: []DataSource{gauge("x", 600)}, Archives: []Archive{
		{Average, 0.5, 1, 20}, {Average, 0.5, 3, 20}, {Minimum, 0.5, 3, 20}, {Maximum, 0.5, 3, 20}, {Last, 0.5, 3, 20},
	}})
	for i, v := range []float64{1, 2, 3, nan, 5, 6, 7} {
		mustUpdate(t, db, 1200+int64(i)*300, v)
	}
	r, err := db.Fetch(Average, 900, 3000, 300)
	if err != nil {
		t.Fatal(err)
	}
	end := r.StartUnixSeconds + int64(len(r.Rows))*r.StepSeconds
	if r.StartUnixSeconds != 900 || end != 3000 || r.StepSeconds != 300 {
		t.Fatalf("fetch window %d..%d/%d", r.StartUnixSeconds, end, r.StepSeconds)
	}
	expectSeries(t, "AVERAGE/1", column(t, r, "x"), []float64{1, 2, 3, nan, 5, 6, 7})

	for _, c := range []struct {
		cf   ConsolidationFunction
		want []float64
	}{
		{Average, []float64{2, 5.5, nan}}, // CDPs that end at 1800, 2700 and 3600 (incomplete)
		{Minimum, []float64{1, 5, nan}},
		{Maximum, []float64{3, 6, nan}},
		{Last, []float64{3, 6, nan}},
	} {
		r, err := db.Fetch(c.cf, 900, 3600, 900)
		if err != nil {
			t.Fatal(err)
		}
		if r.StepSeconds != 900 {
			t.Fatalf("%v: picked step %d, want the 3-PDP archive", c.cf, r.StepSeconds)
		}
		expectSeries(t, c.cf.String()+"/3", column(t, r, "x"), c.want)
	}
}

// TestGoldenHeartbeat checks that the PDPs of a missed update within the
// heartbeat receive the next value, and that all PDPs of a gap longer than
// the heartbeat are unknown.
func TestGoldenHeartbeat(t *testing.T) {
	db := mustNew(t, Definition{StepSeconds: 300, StartUnixSeconds: 900, DataSources: []DataSource{gauge("x", 600)}, Archives: []Archive{{Average, 0.5, 1, 20}}})
	mustUpdate(t, db, 1200, 1)
	mustUpdate(t, db, 1800, 3) // 600 s is not longer than the heartbeat
	mustUpdate(t, db, 2700, 9) // 900 s is longer than the heartbeat
	mustUpdate(t, db, 3000, 10)
	r, _ := db.Fetch(Average, 900, 3000, 300)
	expectSeries(t, "heartbeat", column(t, r, "x"), []float64{1, 3, 3, nan, nan, nan, 10})
}

// TestGoldenMisalignedRrdtoolArithmetic checks the arithmetic of rrdtool for
// updates between step boundaries, including its quirk in the test for more
// than half a step of unknown time. The unknown time before the step
// boundary is excluded from that test. Therefore, the two PDPs that the
// unknown update at 2200 completes both receive the average of the known
// seconds from 1500 to 1700, which is 30.
func TestGoldenMisalignedRrdtoolArithmetic(t *testing.T) {
	db := mustNew(t, Definition{StepSeconds: 300, StartUnixSeconds: 1000, DataSources: []DataSource{gauge("x", 600)}, Archives: []Archive{{Average, 0.5, 1, 100}, {Average, 0.5, 3, 100}}})
	mustUpdate(t, db, 1100, 10)
	mustUpdate(t, db, 1300, 20)
	mustUpdate(t, db, 1700, 30)
	mustUpdate(t, db, 2200, nan)
	mustUpdate(t, db, 2500, 40)
	mustUpdate(t, db, 3100, 50)
	mustUpdate(t, db, 3800, 60) // 700 s is longer than the heartbeat of 600 s

	p1500 := 8000.0
	p1500 /= 300 // (20*100 + 30*200) / 300
	p3000 := 29000.0
	p3000 /= 600 // (40*100 + 50*500) / 600, spread over two PDPs
	r, err := db.Fetch(Average, 900, 3600, 300)
	if err != nil {
		t.Fatal(err)
	}
	expectSeries(t, "PDPs", column(t, r, "x"), []float64{15, p1500, 30, 30, 40, p3000, p3000, nan, nan})

	c1 := 15.0
	c1 += p1500
	c1 = (c1 + 30) / 3
	c2 := (30.0 + 40 + p3000) / 3
	r, err = db.Fetch(Average, 900, 3600, 900)
	if err != nil {
		t.Fatal(err)
	}
	expectSeries(t, "CDPs", column(t, r, "x"), []float64{c1, c2, nan})
	if db.LastUpdateUnixSeconds() != 3800 {
		t.Fatalf("last update %d", db.LastUpdateUnixSeconds())
	}
}

func TestXFFBoundaries(t *testing.T) {
	// The rows have 4 PDPs, of which at most 2 may be unknown when the xff is
	// 0.5.
	db := mustNew(t, Definition{StepSeconds: 60, StartUnixSeconds: 240, DataSources: []DataSource{gauge("x", 60)}, Archives: []Archive{
		{Average, 0.5, 4, 10}, {Maximum, 0.5, 4, 10}, {Average, 0, 4, 10}, {Last, 0.5, 4, 10},
	}})
	seq := []float64{
		1, nan, 3, nan, // with 2 unknown PDPs, the row is 2 for AVERAGE, 3 for MAX, NaN for AVERAGE with xff 0, and NaN for LAST, whose last PDP is unknown
		nan, nan, nan, 8, // with 3 unknown PDPs, the row is NaN in all archives, because the xff also applies to LAST
		4, 4, 4, 4, // complete
	}
	for i, v := range seq {
		mustUpdate(t, db, 300+int64(i)*60, v)
	}
	get := func(cf ConsolidationFunction, xff float64) []float64 {
		for i, a := range db.rra {
			if a.ConsolidationFunction == cf && a.XFilesFactor == xff {
				return db.readArchive(t, i, 3)
			}
		}
		t.Fatalf("no archive %v %v", cf, xff)
		return nil
	}
	expectSeries(t, "AVERAGE xff .5", get(Average, 0.5), []float64{2, nan, 4})
	expectSeries(t, "MAX xff .5", get(Maximum, 0.5), []float64{3, nan, 4})
	expectSeries(t, "AVERAGE xff 0", get(Average, 0), []float64{nan, nan, 4})
	expectSeries(t, "LAST xff .5", get(Last, 0.5), []float64{nan, nan, 4})
}

func TestMinMaxRangeMakesValuesUnknown(t *testing.T) {
	db := mustNew(t, Definition{StepSeconds: 10, StartUnixSeconds: 100, DataSources: []DataSource{{Name: "x", HeartbeatSeconds: 20, Minimum: 0, Maximum: 100}}, Archives: []Archive{{Average, 0.5, 1, 10}}})
	for i, v := range []float64{50, 150, -1, 100, 0} {
		mustUpdate(t, db, 110+int64(i)*10, v)
	}
	r, _ := db.Fetch(Average, 100, 150, 10)
	expectSeries(t, "range", column(t, r, "x"), []float64{50, nan, nan, 100, 0})
}

func TestRingBufferWrapAndLongGap(t *testing.T) {
	db := mustNew(t, Definition{StepSeconds: 10, StartUnixSeconds: 0, DataSources: []DataSource{gauge("x", 1000)}, Archives: []Archive{{Average, 0.5, 1, 5}}})
	for i := 1; i <= 12; i++ {
		mustUpdate(t, db, int64(i)*10, float64(i))
	}
	r, _ := db.Fetch(Average, 0, 120, 10)
	expectSeries(t, "wrapped", column(t, r, "x"), []float64{nan, nan, nan, nan, nan, nan, nan, 8, 9, 10, 11, 12})
	// After a gap of 20 steps within the long heartbeat, the whole ring is
	// rewritten.
	mustUpdate(t, db, 320, 99)
	r, _ = db.Fetch(Average, 270, 320, 10)
	expectSeries(t, "after gap", column(t, r, "x"), []float64{99, 99, 99, 99, 99})
	if got := db.curRow[0]; got != (4+12+20)%5 { // initial row 4, 12 updates, 20 gap rows
		t.Fatalf("cur_row %d", got)
	}
}

func TestFetchWindowAlignmentAndFuture(t *testing.T) {
	db := mustNew(t, Definition{StepSeconds: 300, StartUnixSeconds: 900, DataSources: []DataSource{gauge("x", 600)}, Archives: []Archive{{Average, 0.5, 1, 20}}})
	for i := int64(1); i <= 4; i++ {
		mustUpdate(t, db, 900+i*300, float64(i))
	}
	r, err := db.Fetch(Average, 1000, 1950, 300) // both ends misaligned
	if err != nil {
		t.Fatal(err)
	}
	end := r.StartUnixSeconds + int64(len(r.Rows))*r.StepSeconds
	if r.StartUnixSeconds != 900 || end != 2100 {
		t.Fatalf("aligned window %d..%d, want 900..2100", r.StartUnixSeconds, end)
	}
	expectSeries(t, "aligned", column(t, r, "x"), []float64{1, 2, 3, 4})
	r, _ = db.Fetch(Average, 1800, 3000, 300) // ends in the future
	expectSeries(t, "future", column(t, r, "x"), []float64{4, nan, nan, nan})
	if _, err := db.Fetch(Average, 2000, 1000, 300); err == nil {
		t.Fatal("start after end must fail")
	}
	if _, err := db.Fetch(Maximum, 0, 1000, 300); err == nil {
		t.Fatal("fetching a CF without an archive must fail")
	}
	// Fetch must return an error for a huge window at a fine resolution
	// without allocating the rows.
	if _, err := db.Fetch(Average, 0, 1<<40, 1); err == nil || !strings.Contains(err.Error(), "too large") {
		t.Fatalf("huge fetch: %v", err)
	}
}

func TestFetchArchiveSelection(t *testing.T) {
	// These are the archives of the default database of SmokePing, with 1008
	// rows of 5 minutes for AVERAGE, and with 4320 rows of 1 hour and 720 rows
	// of 12 hours for AVERAGE, MIN and MAX.
	db := mustNew(t, Definition{StepSeconds: 300, StartUnixSeconds: 0, DataSources: []DataSource{gauge("x", 600)}, Archives: []Archive{
		{Average, 0.5, 1, 1008}, {Average, 0.5, 12, 4320}, {Minimum, 0.5, 12, 4320},
		{Maximum, 0.5, 12, 4320}, {Average, 0.5, 144, 720}, {Maximum, 0.5, 144, 720}, {Minimum, 0.5, 144, 720},
	}})
	now := int64(400 * 86400)
	mustUpdate(t, db, now, 1)
	pick := func(cf ConsolidationFunction, rangeSec, width int64) int64 {
		r, err := db.Fetch(cf, now-rangeSec, now, rangeSec/width)
		if err != nil {
			t.Fatal(err)
		}
		return r.StepSeconds
	}
	for _, c := range []struct {
		name         string
		cf           ConsolidationFunction
		rng, width   int64
		wantStepSecs int64
	}{
		{"3 hours", Average, 3 * 3600, 600, 300},
		{"30 hours", Average, 30 * 3600, 600, 300},
		{"10 days needs the hourly archive", Average, 10 * 86400, 600, 3600},
		{"360 days uses 12h rows", Average, 360 * 86400, 600, 43200},
		{"400 days: best partial coverage", Average, 400 * 86400, 600, 43200},
		{"MAX over 3 hours has no 5min MAX: hourly", Maximum, 3 * 3600, 600, 3600},
	} {
		if got := pick(c.cf, c.rng, c.width); got != c.wantStepSecs {
			t.Errorf("%s: step %d want %d", c.name, got, c.wantStepSecs)
		}
	}
}

func TestStartPDPsBeforeCreationCountAsUnknown(t *testing.T) {
	// The database is created 2 PDPs into a row of 3 PDPs. Therefore, the
	// first CDP has 2 unknown PDPs, which is more than 0.5 multiplied by 3.
	// It must be NaN, although its last PDP is known.
	db := mustNew(t, Definition{StepSeconds: 100, StartUnixSeconds: 200, DataSources: []DataSource{gauge("x", 200)}, Archives: []Archive{{Average, 0.5, 3, 10}, {Average, 0.7, 3, 10}}})
	mustUpdate(t, db, 300, 5)
	mustUpdate(t, db, 400, 6)
	mustUpdate(t, db, 500, 7)
	mustUpdate(t, db, 600, 8)
	expectSeries(t, "xff 0.5", db.readArchive(t, 0, 2), []float64{nan, 7})
	expectSeries(t, "xff 0.7", db.readArchive(t, 1, 2), []float64{5, 7})
}

func TestDataSourceNamesAndHeader(t *testing.T) {
	db := mustNew(t, Definition{StepSeconds: 300, StartUnixSeconds: 1, DataSources: []DataSource{gauge("uptime", 600), gauge("loss", 600), gauge("median", 600)}, Archives: []Archive{{Average, 0.5, 1, 10}}})
	got := strings.Join(db.DataSourceNames(), ",")
	if got != "uptime,loss,median" {
		t.Fatalf("DataSourceNames %q", got)
	}
	in := db.Header()
	if in.StepSeconds != 300 || in.LastUpdateUnixSeconds != 1 || len(in.DataSources) != 3 || len(in.Archives) != 1 || in.Archives[0].Rows != 10 {
		t.Fatalf("Header %+v", in)
	}
}

// readArchive returns the values of data source 0 in the newest n rows of
// archive i, oldest first.
func (db *Database) readArchive(t *testing.T, i, n int) []float64 {
	t.Helper()
	out := make([]float64, n)
	row := make([]float64, len(db.ds))
	rows := db.rra[i].Rows
	for k := 0; k < n; k++ {
		idx := ((db.curRow[i]-(n-1-k))%rows + rows) % rows
		if err := db.store.read(i, idx, row); err != nil {
			t.Fatal(err)
		}
		out[k] = row[0]
	}
	return out
}

func TestUpdatesNotAfterTheLastOneAreErrUpdateNotAfterLastUpdate(t *testing.T) {
	spec := Definition{StepSeconds: 300, StartUnixSeconds: 1000, DataSources: []DataSource{gauge("a", 600), gauge("b", 600)}, Archives: []Archive{{Average, 0.5, 1, 10}}}
	db := mustNew(t, spec)
	err := db.Update(1000, []float64{1, 2})
	if !errors.Is(err, ErrUpdateNotAfterLastUpdate) || !strings.HasSuffix(err.Error(), "(minimum one second step)") {
		t.Fatalf("in memory: err = %v", err)
	}
	path := filepath.Join(t.TempDir(), "target.rrd")
	if err := Create(path, spec); err != nil {
		t.Fatal(err)
	}
	if err := Update(path, 1300, []float64{1, 2}); err != nil {
		t.Fatal(err)
	}
	err = Update(path, 1300, []float64{1, 2})
	if !errors.Is(err, ErrUpdateNotAfterLastUpdate) || !strings.HasSuffix(err.Error(), "(minimum one second step)") {
		t.Fatalf("in a file: err = %v", err)
	}
}
