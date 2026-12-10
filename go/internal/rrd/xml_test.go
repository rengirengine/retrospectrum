package rrd

import (
	"bytes"
	"errors"
	"io/fs"
	"math/rand"
	"path/filepath"
	"strings"
	"testing"
)

func randomDB(t *testing.T, seed int64) *Database {
	t.Helper()
	rng := rand.New(rand.NewSource(seed))
	spec := smokeSpec(int64(1000+rng.Intn(5000)), 1+rng.Intn(5))
	db := mustNew(t, spec)
	ts := spec.StartUnixSeconds
	for i := 0; i < 50+rng.Intn(400); i++ {
		ts += 1 + rng.Int63n(700)
		mustUpdate(t, db, ts, randomVals(rng, len(spec.DataSources))...)
	}
	return db
}

func TestXMLRoundTripIsExact(t *testing.T) {
	for seed := int64(0); seed < 25; seed++ {
		db := randomDB(t, seed)
		var a bytes.Buffer
		if err := db.WriteXML(&a, XMLOptions{ExactNumbers: true}); err != nil {
			t.Fatal(err)
		}
		back, err := ReadXML(bytes.NewReader(a.Bytes()))
		if err != nil {
			t.Fatalf("seed %d: %v", seed, err)
		}
		logicalEqual(t, "xml round trip", back, db)
		var b bytes.Buffer
		back.WriteXML(&b, XMLOptions{ExactNumbers: true})
		if !bytes.Equal(a.Bytes(), b.Bytes()) {
			t.Fatalf("seed %d: dump not stable across a round trip", seed)
		}
	}
}

func TestXMLLooksLikeRrdtoolDump(t *testing.T) {
	db := mustNew(t, Definition{StepSeconds: 300, StartUnixSeconds: 900, DataSources: []DataSource{{Name: "loss", HeartbeatSeconds: 600, Minimum: 0, Maximum: 20}}, Archives: []Archive{{Average, 0.5, 1, 3}}})
	mustUpdate(t, db, 1200, 1)
	mustUpdate(t, db, 1500, 2)
	var buf bytes.Buffer
	db.WriteXML(&buf, XMLOptions{})
	out := buf.String()
	for _, want := range []string{
		`<?xml version="1.0" encoding="utf-8"?>`,
		`<!DOCTYPE rrd SYSTEM "http://oss.oetiker.ch/rrdtool/rrdtool.dtd">`,
		"<version>0003</version>",
		"<step>300</step> <!-- Seconds -->",
		"<lastupdate>1500</lastupdate> <!-- 1970-01-01 00:25:00 UTC -->",
		"<name> loss </name>",
		"<type> GAUGE </type>",
		"<minimal_heartbeat>600</minimal_heartbeat>",
		"<min>0.0000000000e+00</min>",
		"<max>2.0000000000e+01</max>",
		"<last_ds>2</last_ds>",
		"<unknown_sec> 0 </unknown_sec>",
		"<cf>AVERAGE</cf>",
		"<pdp_per_row>1</pdp_per_row> <!-- 300 seconds -->",
		"<xff>5.0000000000e-01</xff>",
		// the rows, oldest first, with NaN in the row that was never written
		"<!-- 1970-01-01 00:15:00 UTC / 900 --> <row><v>NaN</v></row>",
		"<!-- 1970-01-01 00:20:00 UTC / 1200 --> <row><v>1.0000000000e+00</v></row>",
		"<!-- 1970-01-01 00:25:00 UTC / 1500 --> <row><v>2.0000000000e+00</v></row>",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("dump lacks %q\n%s", want, out)
		}
	}
}

// rrdtoolDump is a dump in the format that rrdtool 1.4 writes on Linux with
// the printf of glibc. It contains the quirks of real files, such as the
// DOCTYPE, comments between the elements, padded names and "-nan".
const rrdtoolDump = `<?xml version="1.0" encoding="utf-8"?>
<!DOCTYPE rrd SYSTEM "http://oss.oetiker.ch/rrdtool/rrdtool.dtd">
<!-- Round Robin Database Dump -->
<rrd>
	<version>0003</version>
	<step>300</step> <!-- Seconds -->
	<lastupdate>1699999900</lastupdate> <!-- 2023-11-14 22:11:40 UTC -->

	<ds>
		<name> loss </name>
		<type> GAUGE </type>
		<minimal_heartbeat>600</minimal_heartbeat>
		<min>0.0000000000e+00</min>
		<max>2.0000000000e+01</max>

		<!-- PDP Status -->
		<last_ds>1</last_ds>
		<value>1.0000000000e+02</value>
		<unknown_sec> 0 </unknown_sec>
	</ds>

	<ds>
		<name> median </name>
		<type> GAUGE </type>
		<minimal_heartbeat>600</minimal_heartbeat>
		<min>0.0000000000e+00</min>
		<max> NaN </max>

		<!-- PDP Status -->
		<last_ds>U</last_ds>
		<value>-nan</value>
		<unknown_sec> 100 </unknown_sec>
	</ds>

	<!-- Round Robin Archives -->
	<rra>
		<cf>AVERAGE</cf>
		<pdp_per_row>1</pdp_per_row> <!-- 300 seconds -->

		<params>
		<xff>5.0000000000e-01</xff>
		</params>
		<cdp_prep>
			<ds>
			<primary_value>1.0000000000e+00</primary_value>
			<secondary_value>nan</secondary_value>
			<value>NaN</value>
			<unknown_datapoints>0</unknown_datapoints>
			</ds>
			<ds>
			<primary_value>1.2000000000e-02</primary_value>
			<secondary_value>1.2000000000e-02</secondary_value>
			<value>NaN</value>
			<unknown_datapoints>0</unknown_datapoints>
			</ds>
		</cdp_prep>
		<database>
			<!-- 2023-11-14 21:55:00 UTC / 1699998900 --> <row><v>NaN</v><v>NaN</v></row>
			<!-- 2023-11-14 22:00:00 UTC / 1699999200 --> <row><v>0.0000000000e+00</v><v>1.1000000000e-02</v></row>
			<!-- 2023-11-14 22:05:00 UTC / 1699999500 --> <row><v>2.0000000000e+00</v><v>-nan</v></row>
			<!-- 2023-11-14 22:10:00 UTC / 1699999800 --> <row><v>1.0000000000e+00</v><v>1.2000000000e-02</v></row>
		</database>
	</rra>
</rrd>
`

func TestReadXMLFromRrdtool(t *testing.T) {
	db, err := ReadXML(strings.NewReader(rrdtoolDump))
	if err != nil {
		t.Fatal(err)
	}
	if db.StepSeconds() != 300 || db.LastUpdateUnixSeconds() != 1699999900 || strings.Join(db.DataSourceNames(), ",") != "loss,median" {
		t.Fatalf("header: step %d last %d ds %v", db.StepSeconds(), db.LastUpdateUnixSeconds(), db.DataSourceNames())
	}
	if db.ds[0].Maximum != 20 || !isNaN(db.ds[1].Maximum) || db.pdp[1].unknownSec != 100 || !isNaN(db.pdp[1].value) || db.pdp[0].lastDS != "1" {
		t.Fatalf("ds/pdp: %+v %+v", db.ds, db.pdp)
	}
	r, err := db.Fetch(Average, 1699998900, 1699999800, 300)
	if err != nil {
		t.Fatal(err)
	}
	expectSeries(t, "loss", column(t, r, "loss"), []float64{0, 2, 1})
	expectSeries(t, "median", column(t, r, "median"), []float64{0.011, nan, 0.012})
	// The PDP scratch area of the dump is used by the next update. The loss
	// is the sum of the 100 loss-seconds in the dump and 3 multiplied by 200
	// new loss-seconds, divided by 300 seconds. For the median, the 100
	// unknown seconds of the dump are excluded.
	mustUpdate(t, db, 1700000100, 3, 0.013)
	r, _ = db.Fetch(Average, 1699999800, 1700000100, 300)
	if v := r.Rows[0][0]; !approx(v, (100+3*200)/300.0) {
		t.Fatalf("continued loss %v", v)
	}
	if v := r.Rows[0][1]; !approx(v, 0.013) {
		t.Fatalf("continued median %v", v)
	}
}

func TestReadXMLRejectsWhatItCannotRepresent(t *testing.T) {
	cases := map[string]struct{ mod func(string) string }{
		"COUNTER":   {func(s string) string { return strings.Replace(s, "<type> GAUGE </type>", "<type> COUNTER </type>", 1) }},
		"HWPREDICT": {func(s string) string { return strings.Replace(s, "<cf>AVERAGE</cf>", "<cf>HWPREDICT</cf>", 1) }},
		"row width": {func(s string) string {
			return strings.Replace(s, "<row><v>NaN</v><v>NaN</v></row>", "<row><v>NaN</v></row>", 1)
		}},
		"number": {func(s string) string { return strings.Replace(s, "<v>2.0000000000e+00</v>", "<v>two</v>", 1) }},
		"step":   {func(s string) string { return strings.Replace(s, "<step>300</step>", "", 1) }},
		"cdp_prep count": {func(s string) string {
			i := strings.Index(s, "<cdp_prep>")
			j := i + strings.Index(s[i:], "</ds>") + len("</ds>")
			k := j + strings.Index(s[j:], "</ds>") + len("</ds>")
			return s[:j] + s[k:]
		}},
		"cdp number": {func(s string) string {
			return strings.Replace(s, "<primary_value>1.2000000000e-02</primary_value>", "<primary_value>oops</primary_value>", 1)
		}},
		"garbage": {func(string) string { return "<rrd><step>" }},
		"no rows": {func(s string) string { return s[:strings.Index(s, "<database>")] + "<database></database></rra></rrd>" }},
	}
	for name, c := range cases {
		in := c.mod(rrdtoolDump)
		if in == rrdtoolDump {
			t.Fatalf("%s: mutation did not apply", name)
		}
		if _, err := ReadXML(strings.NewReader(in)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestDumpAndRestoreFiles(t *testing.T) {
	dir := t.TempDir()
	src, dst := filepath.Join(dir, "a.sprrd"), filepath.Join(dir, "b.sprrd")
	db := randomDB(t, 99)
	if err := WriteDatabase(src, db, false); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := DumpXML(src, &buf, XMLOptions{ExactNumbers: true}); err != nil {
		t.Fatal(err)
	}
	restored, err := ReadXML(bytes.NewReader(buf.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	if err := WriteDatabase(dst, restored, false); err != nil {
		t.Fatal(err)
	}
	if err := WriteDatabase(dst, restored, false); !errors.Is(err, fs.ErrExist) {
		t.Fatalf("restore over an existing file without overwrite: %v", err)
	}
	if err := WriteDatabase(dst, restored, true); err != nil {
		t.Fatal(err)
	}
	got, err := LoadDatabase(dst)
	if err != nil {
		t.Fatal(err)
	}
	logicalEqual(t, "restore", got, db)
}

func FuzzReadXML(f *testing.F) {
	f.Add([]byte(rrdtoolDump))
	f.Add([]byte("<rrd><step>1</step></rrd>"))
	f.Fuzz(func(t *testing.T, data []byte) {
		db, err := ReadXML(bytes.NewReader(data))
		if err != nil {
			return
		}
		var a bytes.Buffer
		if err := db.WriteXML(&a, XMLOptions{ExactNumbers: true}); err != nil {
			t.Fatal(err)
		}
		back, err := ReadXML(bytes.NewReader(a.Bytes()))
		if err != nil {
			t.Fatalf("own dump unreadable: %v", err)
		}
		logicalEqual(t, "fuzz round trip", back, db)
	})
}
