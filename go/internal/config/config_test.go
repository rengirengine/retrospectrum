package config

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"retrospectrum/internal/probe"
)

func parse(t *testing.T, source string) *Configuration {
	t.Helper()
	c, err := Parse("test.conf", []byte(source), LoadOptions{DefaultDataDirectory: "/default/data"})
	if err != nil {
		t.Fatalf("Parse:\n%v", err)
	}
	return c
}

func parseError(t *testing.T, source string, options LoadOptions) error {
	t.Helper()
	if options.DefaultDataDirectory == "" {
		options.DefaultDataDirectory = "/default/data"
	}
	_, err := Parse("test.conf", []byte(source), options)
	if err == nil {
		t.Fatalf("expected an error for:\n%s", source)
	}
	return err
}

func target(t *testing.T, c *Configuration, identifier string) *TargetSection {
	t.Helper()
	ts, err := c.FindTarget(identifier)
	if err != nil {
		t.Fatal(err)
	}
	return ts
}

// ---------------------------------------------------------------- SmokePing's own example

func TestSmokePingDistributionConfigLoadsUnchanged(t *testing.T) {
	c, err := Load(filepath.Join("..", "..", "..", "tests", "fixtures", "smokeping-config.dist"), LoadOptions{DefaultDataDirectory: "/unused", ValidateProbe: acceptEveryProbe})
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if c.General.DataDirectory != "/var/lib/smokeping" || c.General.SendmailProgram != "/usr/sbin/sendmail" {
		t.Fatalf("General: %+v", c.General)
	}
	if c.Database.StepSeconds != 300 || c.Database.PingsPerRound != 20 {
		t.Fatalf("Database: step %d pings %d", c.Database.StepSeconds, c.Database.PingsPerRound)
	}
	want := []Archive{
		{"AVERAGE", 0.5, 1, 1008, Position{}}, {"AVERAGE", 0.5, 12, 4320, Position{}}, {"MIN", 0.5, 12, 4320, Position{}},
		{"MAX", 0.5, 12, 4320, Position{}}, {"AVERAGE", 0.5, 144, 720, Position{}}, {"MAX", 0.5, 144, 720, Position{}}, {"MIN", 0.5, 144, 720, Position{}},
	}
	if len(c.Database.Archives) != len(want) {
		t.Fatalf("archives %+v", c.Database.Archives)
	}
	for i, a := range c.Database.Archives {
		a.Position = Position{}
		if a != want[i] {
			t.Fatalf("archive %d = %+v, want %+v", i, a, want[i])
		}
	}
	if pos := c.Database.Archives[2].Position; pos.Line != 42 || !strings.HasSuffix(pos.File, "smokeping-config.dist") {
		t.Fatalf("archive position %v", pos)
	}
	fping := c.Probes["FPing"]
	if fping == nil || fping.Type != "FPing" || fping.Settings["binary"].Value != "/usr/sbin/fping" || fping.StepSeconds != 300 || fping.PingsPerRound != 20 {
		t.Fatalf("FPing probe: %+v", fping)
	}
	someloss := c.Alerts.Definitions["someloss"]
	if someloss == nil || someloss.Type != "loss" || someloss.Pattern.Source != ">0%,*12*,>0%,*12*,>0%" || someloss.Comment != "loss 3 times  in a row" {
		t.Fatalf("alert: %+v", someloss)
	}
	local := target(t, c, "Local.LocalMachine")
	if local.Host != "localhost" || local.ProbeName != "FPing" || local.Title != "This host" {
		t.Fatalf("Local.LocalMachine: %+v", local)
	}
	if probe := local.Effective["probe"]; probe.Origin != OriginInherited || probe.InheritedFrom != "*** Targets ***" || probe.Position.Line != 124 {
		t.Fatalf("probe provenance %+v", probe)
	}
	if measured := c.MeasuredTargets(); len(measured) != 1 || measured[0] != local {
		t.Fatalf("measured targets %v", measured)
	}
	if got := c.DataFilePath(local); got != "/var/lib/smokeping/Local/LocalMachine.sprrd" {
		t.Fatalf("data file %q", got)
	}
	var warnings []string
	for _, w := range c.Warnings {
		if strings.Contains(w.Message, "unknown") {
			t.Fatalf("SmokePing's own example must not produce unknown-variable warnings: %v", w)
		}
		warnings = append(warnings, w.String())
	}
	// The settings that retrospectrum ignores are reported. Although the
	// example sets menu in three sections of *** Targets ***, menu is
	// reported only once.
	joined := strings.Join(warnings, "\n")
	for _, want := range []string{
		`smokeping-config.dist:5: "mailhost" is accepted for compatibility but ignored`,
		`smokeping-config.dist:48: section Presentation is ignored, because retrospectrum does not have a web interface`,
		`smokeping-config.dist:128: "remark" is accepted for compatibility but ignored`,
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("missing %q in warnings:\n%s", want, joined)
		}
	}
	if count := strings.Count(joined, `"menu" is accepted for compatibility but ignored`); count != 1 {
		t.Fatalf("menu is reported %d times, want once:\n%s", count, joined)
	}
}

// acceptEveryProbe skips the validation of probes, because SmokePing's
// example configuration sets `binary = /usr/sbin/fping`, a path that does
// not exist on all test machines.
func acceptEveryProbe(probeType string, probeSettings probe.Settings, targets []probe.Target) error {
	return nil
}

// ---------------------------------------------------------------- defaults

func TestMinimalConfigIsJustTargets(t *testing.T) {
	c := parse(t, `
*** Targets ***
+ Internet
++ Cloudflare
host = 1.1.1.1
`)
	cf := target(t, c, "Internet.Cloudflare")
	if cf.ProbeName != "ICMP" || cf.Effective["probe"].Origin != OriginDefault {
		t.Fatalf("default probe: %q %+v", cf.ProbeName, cf.Effective["probe"])
	}
	if cf.Title != "Cloudflare" {
		t.Fatalf("the title defaults to the section name: %q", cf.Title)
	}
	icmp := c.Probes["ICMP"]
	if icmp == nil || !icmp.Implicit || icmp.StepSeconds != 300 || icmp.PingsPerRound != 20 {
		t.Fatalf("implicit ICMP probe: %+v", icmp)
	}
	if c.General.DataDirectory != "/default/data" {
		t.Fatalf("data directory %q", c.General.DataDirectory)
	}
	if !reflect.DeepEqual(c.Database.Archives, DefaultArchives) {
		t.Fatalf("default archives: %+v", c.Database)
	}
}

// ---------------------------------------------------------------- inheritance

const inheritanceConfig = `
*** Database ***
step = 60
pings = 5
AVERAGE 0.5 1 100

*** Probes ***
+ ICMP
+ TCPPing
+ DNS

*** Alerts ***
to = ops@example.org
from = retrospectrum@example.org
+ bigloss
type = loss
pattern = >50%
+ slow
type = rtt
pattern = >100
edgetrigger = yes

*** Targets ***
probe = ICMP
menu = Top
title = Root
alerts = bigloss

+ Web
menu = Web servers
probe = TCPPing
port = 8080
remark = not inherited

++ A
host = a.example
title = Server A

++ B
host = b.example
port = 443
alerts = slow, bigloss

+++ B1
host = b1.example

+ Dns
probe = DNS
lookup = example.org

++ Resolver
host = 192.0.2.53
`

func TestInheritanceFollowsSmokePingRules(t *testing.T) {
	c := parse(t, inheritanceConfig)
	a := target(t, c, "Web.A")
	if a.ProbeName != "TCPPing" || a.Effective["port"].Value != "8080" || a.Title != "Server A" {
		t.Fatalf("Web.A: probe %q port %+v title %q", a.ProbeName, a.Effective["port"], a.Title)
	}
	if !reflect.DeepEqual(a.AlertNames, []string{"bigloss"}) {
		t.Fatalf("Web.A alerts %v", a.AlertNames)
	}
	b1 := target(t, c, "Web.B.B1")
	if b1.Effective["port"].Value != "443" || b1.Effective["port"].InheritedFrom != "Web.B" || !reflect.DeepEqual(b1.AlertNames, []string{"slow", "bigloss"}) {
		t.Fatalf("Web.B.B1: port %+v alerts %v", b1.Effective["port"], b1.AlertNames)
	}
	web := target(t, c, "Web")
	if web.IsMeasured() || web.Title != "Web" {
		t.Fatalf("Web must be a group: %+v", web)
	}
	resolver := target(t, c, "Dns.Resolver")
	if resolver.ProbeName != "DNS" || resolver.Effective["lookup"].Value != "example.org" {
		t.Fatalf("Dns.Resolver: %+v", resolver.Effective)
	}
	if _, has := resolver.Effective["port"]; has {
		t.Fatal("TCPPing's port must not leak into a DNS target from another branch")
	}
	if got := c.Alerts.Definitions["slow"]; !got.EdgeTrigger || got.Type != "rtt" {
		t.Fatalf("slow: %+v", got)
	}
	var names []string
	for _, ts := range c.MeasuredTargets() {
		names = append(names, ts.Identifier)
	}
	if strings.Join(names, " ") != "Web.A Web.B Web.B.B1 Dns.Resolver" {
		t.Fatalf("measured targets in config order: %v", names)
	}
	if got := c.TargetsOfProbe("TCPPing"); len(got) != 3 {
		t.Fatalf("TCPPing targets: %d", len(got))
	}
}

func TestSubprobesReplaceTheirParent(t *testing.T) {
	c := parse(t, `
*** Database ***
step = 300
pings = 20

*** Probes ***
+ ICMP
packetsize = 100
++ ICMPFast
step = 60
++ ICMPBig
packetsize = 1000
pings = 10

*** Targets ***
probe = ICMPFast
+ A
host = 192.0.2.1
+ B
host = 192.0.2.2
probe = ICMPBig
`)
	if _, exists := c.Probes["ICMP"]; exists {
		t.Fatal("a probe with subprobes must not itself be usable")
	}
	fast, big := c.Probes["ICMPFast"], c.Probes["ICMPBig"]
	if fast.Type != "ICMP" || fast.StepSeconds != 60 || fast.PingsPerRound != 20 || fast.Settings["packetsize"].Value != "100" {
		t.Fatalf("ICMPFast: %+v", fast)
	}
	if fast.Settings["packetsize"].Origin != OriginInherited {
		t.Fatalf("packetsize provenance: %+v", fast.Settings["packetsize"])
	}
	if big.StepSeconds != 300 || big.PingsPerRound != 10 || big.Settings["packetsize"].Value != "1000" {
		t.Fatalf("ICMPBig: %+v", big)
	}
	err := parseError(t, `
*** Probes ***
+ ICMP
++ ICMPFast
*** Targets ***
probe = ICMP
+ A
host = x
`, LoadOptions{})
	if !strings.Contains(err.Error(), "ICMP has subprobes") || !strings.Contains(err.Error(), "ICMPFast") {
		t.Fatalf("err = %v", err)
	}
}

// ---------------------------------------------------------------- the language itself

func TestContinuationCommentsAndInlineHashes(t *testing.T) {
	c := parse(t, "*** Targets ***\n"+
		"  # an indented comment\n"+
		"+ A\n"+
		"host = 192.0.2.1\n"+
		"title = first part \\\n"+
		"         second part \\\n"+
		"third\n"+
		"+ B\n"+
		"host = 192.0.2.2\n"+
		"title = Rack #3 \t \n")
	if got := target(t, c, "A").Title; got != "first part second part third" {
		t.Fatalf("continued title %q", got)
	}
	if got := target(t, c, "B").Title; got != "Rack #3" {
		t.Fatalf("a # inside a value is part of the value: %q", got)
	}
}

func TestIncludeAndDefine(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "sub"), 0o755)
	files := map[string]string{
		"main.conf":        "@define ANYCAST 1.1.1.1\n*** Targets ***\n@include sub/targets.conf\n",
		"sub/targets.conf": "+ Internet\n@include more.conf\n",
		"sub/more.conf":    "++ Cloudflare\nhost = ANYCAST\n",
	}
	for name, content := range files {
		os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644)
	}
	c, err := Load(filepath.Join(dir, "main.conf"), LoadOptions{DefaultDataDirectory: "/d"})
	if err != nil {
		t.Fatal(err)
	}
	cf := target(t, c, "Internet.Cloudflare")
	if cf.Host != "1.1.1.1" {
		t.Fatalf("@define not applied: %q", cf.Host)
	}
	if cf.Effective["host"].Position.File != filepath.Join(dir, "sub", "more.conf") || cf.Effective["host"].Position.Line != 2 {
		t.Fatalf("position inside an include: %+v", cf.Effective["host"].Position)
	}
	raw, err := parseRaw(filepath.Join(dir, "main.conf"), []byte(files["main.conf"]), os.ReadFile)
	if err != nil {
		t.Fatal(err)
	}
	if len(raw.Files) != 3 {
		t.Fatalf("files read: %v", raw.Files)
	}
	// Include cycles and missing files are reported at the line of the
	// @include directive.
	os.WriteFile(filepath.Join(dir, "loop.conf"), []byte("*** Targets ***\n@include loop2.conf\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "loop2.conf"), []byte("@include loop.conf\n"), 0o644)
	if _, err := Load(filepath.Join(dir, "loop.conf"), LoadOptions{}); err == nil || !strings.Contains(err.Error(), "includes itself") {
		t.Fatalf("include cycle: %v", err)
	}
	os.WriteFile(filepath.Join(dir, "missing.conf"), []byte("\n\n@include nowhere.conf\n"), 0o644)
	if _, err := Load(filepath.Join(dir, "missing.conf"), LoadOptions{}); err == nil || !strings.Contains(err.Error(), "missing.conf:3") {
		t.Fatalf("missing include: %v", err)
	}
}

func TestTableCellsWithQuotes(t *testing.T) {
	raw, err := parseRaw("test.conf", []byte(`
*** Presentation ***
+ detail
"Last 3 Hours"    3h
'Single quoted'   30h
"Say \"hi\""      1w
plain             1y
`), nil)
	if err != nil {
		t.Fatal(err)
	}
	rows := raw.Sections[0].Children[0].Rows
	var labels []string
	for _, row := range rows {
		labels = append(labels, row.Cells[0])
	}
	if strings.Join(labels, "|") != `Last 3 Hours|Single quoted|Say "hi"|plain` || rows[3].Cells[1] != "1y" {
		t.Fatalf("rows %+v", rows)
	}
}

// ---------------------------------------------------------------- errors

func TestErrorsPointAtTheLineAndSuggestFixes(t *testing.T) {
	cases := []struct {
		name, source, want string
	}{
		{"variable outside a section", "pings = 20\n", "test.conf:1: variable \"pings\" outside of any *** section ***"},
		{"unknown section", "*** Tragets ***\n", `test.conf:1: unknown section "Tragets" (did you mean "Targets"?)`},
		{"nesting jump", "*** Targets ***\n+ A\n+++ B\n", "test.conf:3: \"+++ B\" is nested 2 levels deeper than its parent"},
		{"dot in a name", "*** Targets ***\n+ Data.Center\n", `test.conf:2: section name "Data.Center" may only contain letters, digits, '-' and '_'`},
		{"duplicate sibling", "*** Targets ***\n+ A\nhost = 192.0.2.1\n+ A\n", `test.conf:4: section "A" already exists at test.conf:2`},
		{"unknown probe", "*** Targets ***\nprobe = IMCP\n+ A\nhost = x\n", `test.conf:2: unknown probe "IMCP" (did you mean "ICMP"?)`},
		{"unknown alert", "*** Targets ***\n+ A\nhost = x\nalerts = bigloss\n", `test.conf:4: unknown alert "bigloss"`},
		{"bad archive", "*** Database ***\nAVG 0.5 1 100\n*** Targets ***\n", `test.conf:2: consolidation function "AVG" must be AVERAGE, MIN, MAX or LAST`},
		{"bad xff", "*** Database ***\nAVERAGE 1.5 1 100\n*** Targets ***\n", "test.conf:2: xff 1.5 must be at least 0 and below 1"},
		{"bad step", "*** Database ***\nstep = five\n*** Targets ***\n", `test.conf:2: step = "five": expected a whole number of seconds`},
		{"unknown probe type", "*** Probes ***\n+ Nope\n*** Targets ***\n", `test.conf:2: unknown probe type "Nope"`},
		{"probe setting", "*** Probes ***\n+ ICMP\ntiemout = 3\n*** Targets ***\n", `setting "tiemout" does not exist for ICMP probes (did you mean "timeout"?)`},
		{"target setting", "*** Targets ***\nprobe = TCPPing\n+ A\nhost = x\nport = http\n", `test.conf:5: setting port = "http": expected a whole number`},
		{"multihost", "*** Targets ***\n+ M\nhost = /No/Such\n", `test.conf:3: multihost member "/No/Such" is not a measured target`},
		{"table in General", "*** General ***\nthis is not a variable\n", "test.conf:2: unexpected line in section General"},
		{"unterminated quote", "*** Presentation ***\n+ detail\n\"Last 3 Hours 3h\n", "test.conf:3: unterminated \" quote"},
		{"continuation at end", "*** Targets ***\nremark = text \\", "test.conf:2: line continuation (\\) at the end of the file"},
		{"pattern", "*** Alerts ***\nto = a@b\nfrom = c@d\n+ x\ntype = loss\npattern = >0%,banana\n*** Targets ***\n", `test.conf:6: pattern element "banana"`},
		{"alert type", "*** Alerts ***\nto = a@b\nfrom = c@d\n+ x\ntype = jitter\npattern = >1\n*** Targets ***\n", `test.conf:5: alert type "jitter" must be loss or rtt`},
		{"subsection in General", "*** General ***\n+ foo\n", "test.conf:2: section General cannot have subsections"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := parseError(t, c.source, LoadOptions{})
			if !strings.Contains(err.Error(), c.want) {
				t.Fatalf("error:\n%v\nwant it to contain:\n%s", err, c.want)
			}
		})
	}
}

func TestAllErrorsAreReportedAtOnce(t *testing.T) {
	err := parseError(t, "*** Database ***\nstep = x\npings = y\n*** Targets ***\nprobe = Nope\n", LoadOptions{})
	for _, want := range []string{"test.conf:2:", "test.conf:3:", "test.conf:5:"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("missing %s in\n%v", want, err)
		}
	}
}

func TestWarningsAccompanyErrors(t *testing.T) {
	err := parseError(t, "*** Targets ***\nprobe = IMCP\n+ Web\nhost = example.org\nprot = 80\n", LoadOptions{})
	for _, want := range []string{`test.conf:2: unknown probe "IMCP" (did you mean "ICMP"?)`, `warning: test.conf:5: unknown variable "prot" in section Targets Web (did you mean "port"?)`} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("missing %q in:\n%v", want, err)
		}
	}
}

func TestTableLinesInTargetSubsectionsAreErrors(t *testing.T) {
	err := parseError(t, "*** Targets ***\n+ A\nhost = 192.0.2.1\n++ B\nhost = 192.0.2.2\nstray line\n", LoadOptions{})
	want := `test.conf:6: unexpected line in section Targets A.B: "stray line"`
	if !strings.Contains(err.Error(), want) {
		t.Fatalf("missing %q in:\n%v", want, err)
	}
}

func TestHostInTheRootOfTargetsIsReported(t *testing.T) {
	c := parse(t, "*** Targets ***\nhost = 192.0.2.1\n+ A\nhost = 192.0.2.2\n")
	if len(c.Warnings) != 1 || !strings.HasPrefix(c.Warnings[0].String(), "test.conf:2: host is ignored in the root of *** Targets ***") {
		t.Fatalf("warnings: %v", c.Warnings)
	}
	if measured := c.MeasuredTargets(); len(measured) != 1 || measured[0].Identifier != "A" {
		t.Fatalf("only A is measured: %v", measured)
	}
}

func TestSettingsThatHaveNoEffectAreReported(t *testing.T) {
	// Broken rows in *** Presentation *** must not make the configuration
	// invalid, because retrospectrum does not use the section.
	c := parse(t, `*** General ***
mailuser = someone
mailpass = secret
*** Presentation ***
+ detail
"Broken row"
*** Alerts ***
to = ops@example.org
+ bigloss
type = loss
pattern = >50%
priority = 7
*** Targets ***
menu = Top
+ A
menu = A
hide = yes
host = 192.0.2.1
`)
	var messages []string
	for _, w := range c.Warnings {
		messages = append(messages, w.String())
	}
	joined := strings.Join(messages, "\n")
	for _, want := range []string{
		`test.conf:2: "mailuser" is accepted for compatibility but ignored`,
		`test.conf:3: "mailpass" is accepted for compatibility but ignored`,
		`test.conf:4: section Presentation is ignored`,
		`test.conf:12: priority is accepted for compatibility but ignored`,
		`test.conf:14: "menu" is accepted for compatibility but ignored`,
		`test.conf:17: "hide" is accepted for compatibility but ignored`,
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("missing %q in warnings:\n%s", want, joined)
		}
	}
	if strings.Contains(joined, "test.conf:16:") {
		t.Fatalf("the second menu must not be reported again:\n%s", joined)
	}
	if _, isEffective := target(t, c, "A").Effective["menu"]; isEffective {
		t.Fatal("an ignored variable must not appear among the effective values")
	}
}

func TestProbeSettingsThatATargetCannotSetAreReported(t *testing.T) {
	c := parse(t, `*** Targets ***
+ A
host = 192.0.2.1
timeout = 3
urlformat = https://%host%/
`)
	var messages []string
	for _, w := range c.Warnings {
		messages = append(messages, w.String())
	}
	joined := strings.Join(messages, "\n")
	for _, want := range []string{
		`test.conf:4: timeout is ignored here, because probe ICMP (ICMP) of target A allows timeout only in its probe section`,
		`test.conf:5: urlformat is ignored here, because probe ICMP (ICMP) of target A does not have a urlformat setting`,
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("missing %q in warnings:\n%s", want, joined)
		}
	}
}

func TestUnknownVariablesWarnOrFail(t *testing.T) {
	source := "*** General ***\nfrobnicate = 1\nsyslogfacility = local0\n*** Targets ***\n"
	c := parse(t, source)
	var messages []string
	for _, w := range c.Warnings {
		messages = append(messages, w.String())
	}
	joined := strings.Join(messages, "\n")
	if !strings.Contains(joined, `test.conf:2: unknown variable "frobnicate" in section General`) {
		t.Fatalf("warnings: %s", joined)
	}
	if !strings.Contains(joined, `test.conf:3: "syslogfacility" is accepted for compatibility but ignored`) {
		t.Fatalf("warnings: %s", joined)
	}
	err := parseError(t, source, LoadOptions{Strict: true})
	if !strings.Contains(err.Error(), "frobnicate") {
		t.Fatalf("strict: %v", err)
	}
}

// ---------------------------------------------------------------- step and pings

func TestStepAndPingsFollowOneRuleInDatabaseAndProbeSections(t *testing.T) {
	cases := []struct {
		name   string
		source string
		want   string
	}{
		{
			name:   "database step above 2^30",
			source: "*** Database ***\nstep = 1073741825\n*** Targets ***\n",
			want:   `test.conf:2: step = "1073741825": expected a whole number of seconds between 1 and 1073741824`,
		},
		{
			name:   "probe step above 2^30",
			source: "*** Probes ***\n+ ICMP\nstep = 1073741825\n*** Targets ***\n",
			want:   `test.conf:3: step = "1073741825": expected a whole number of seconds between 1 and 1073741824`,
		},
		{
			name:   "database pings above 1000",
			source: "*** Database ***\npings = 1001\n*** Targets ***\n",
			want:   `test.conf:2: pings = "1001": expected a whole number between 1 and 1000`,
		},
		{
			name:   "probe pings above 1000",
			source: "*** Probes ***\n+ ICMP\npings = 1001\n*** Targets ***\n",
			want:   `test.conf:3: pings = "1001": expected a whole number between 1 and 1000`,
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			err := parseError(t, testCase.source, LoadOptions{})
			if !strings.Contains(err.Error(), testCase.want) {
				t.Fatalf("error:\n%v\nwant it to contain:\n%s", err, testCase.want)
			}
		})
	}
}

func TestLongestStepAndMostPingsAreAccepted(t *testing.T) {
	configuration := parse(t, "*** Database ***\nstep = 1073741824\npings = 1000\n"+
		"*** Probes ***\n+ ICMP\nstep = 1073741824\npings = 1000\n*** Targets ***\n")
	database := configuration.Database
	if database.StepSeconds != 1<<30 || database.PingsPerRound != 1000 {
		t.Fatalf("database: step %d seconds, %d pings", database.StepSeconds, database.PingsPerRound)
	}
	instance := configuration.Probes["ICMP"]
	if instance.StepSeconds != 1<<30 || instance.PingsPerRound != 1000 {
		t.Fatalf("probe: step %d seconds, %d pings", instance.StepSeconds, instance.PingsPerRound)
	}
}

// ---------------------------------------------------------------- lookups

func TestFindTargetAcceptsFriendlySpellings(t *testing.T) {
	c := parse(t, inheritanceConfig)
	for _, query := range []string{"Web.B.B1", "/Web/B/B1", "Web/B/B1", "B1", "b1", "web.b.b1"} {
		if got, err := c.FindTarget(query); err != nil || got.Identifier != "Web.B.B1" {
			t.Fatalf("FindTarget(%q) = %v, %v", query, got, err)
		}
	}
	if _, err := c.FindTarget("B11"); err == nil || !strings.Contains(err.Error(), `(did you mean "B1"?)`) {
		t.Fatalf("a typo in the name of a target must be corrected: %v", err)
	}
	if _, err := c.FindTarget("Web.B.B11"); err == nil || !strings.Contains(err.Error(), `(did you mean "Web.B.B1"?)`) {
		t.Fatalf("a typo in the identifier of a target must be corrected: %v", err)
	}
	if _, err := c.FindTarget("Nope"); err == nil || !strings.Contains(err.Error(), "unknown target") {
		t.Fatalf("missing target: %v", err)
	}
	// Only Web.B has the name "B", although "B" is also a prefix of B1.
	if got, err := c.FindTarget("B"); err != nil || got.Identifier != "Web.B" {
		t.Fatalf("FindTarget(B) = %v, %v", got, err)
	}
}

func TestExplainShowsEveryValueAndItsOrigin(t *testing.T) {
	c := parse(t, inheritanceConfig)
	text := c.Explain(target(t, c, "Web.B.B1"))
	for _, want := range []string{
		"Web.B.B1",
		"host", "b1.example", "set here (test.conf:45)",
		"probe", "TCPPing", "inherited from Web (test.conf:31)",
		"port", "443", "inherited from Web.B (test.conf:41)",
		"alerts", "slow, bigloss",
		"timeout", "5", "default of probe type TCPPing",
		"step", "60 seconds", "inherited from *** Database *** (test.conf:3)",
		"data file", "/default/data/Web/B/B1.sprrd",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("explanation lacks %q:\n%s", want, text)
		}
	}
}

// ---------------------------------------------------------------- the raw grammar

func FuzzRawGrammarRoundTrip(f *testing.F) {
	seed, _ := os.ReadFile(filepath.Join("..", "..", "..", "tests", "fixtures", "smokeping-config.dist"))
	f.Add(string(seed))
	f.Add(inheritanceConfig)
	f.Add("*** Presentation ***\n+ detail\n\"a = b\" '+x' \"\" @y #z\n")
	f.Fuzz(func(t *testing.T, source string) {
		load := func(string) ([]byte, error) { return nil, os.ErrNotExist }
		first, err := parseRaw("fuzz.conf", []byte(source), load)
		if err != nil {
			return
		}
		formatted := first.format()
		second, err := parseRaw("fuzz.conf", []byte(formatted), load)
		if err != nil {
			t.Fatalf("own output does not parse: %v\n--- output:\n%s", err, formatted)
		}
		if !first.equalIgnoringPositions(second) {
			t.Fatalf("round trip changed the tree\n--- formatted:\n%s", formatted)
		}
		// The full configuration layer must never panic either.
		Parse("fuzz.conf", []byte(source), LoadOptions{DefaultDataDirectory: "/d", ReadFile: load})
	})
}

func TestExplainSpeaksInUnitsAndPlainWords(t *testing.T) {
	c := parse(t, `*** Database ***
step = 300
pings = 20

*** Alerts ***
to = notification
+ latency
type = rtt
pattern = <100,<100,>100,>100

*** Targets ***
probe = ICMP
alerts = latency
+ Home
host = 192.0.2.1
`)
	text := c.Explain(target(t, c, "Home"))
	for _, want := range []string{
		"inherited from *** Targets *** (test.conf:12)", // where the user wrote it, not "(root)"
		"1.5 seconds",                        // ICMP timeout, with its unit
		"56 bytes",                           // packetsize
		"(none)",                             // sourceaddress is empty by default
		"default: halfway through each step", // offset, not set anywhere
		"every round, kept 3.5 days",         // AVERAGE 0.5 1 1008
		"1-hour averages, kept 180 days",     // AVERAGE 0.5 12 4320
		"12-hour maximums, kept 360 days",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("explanation lacks %q", want)
		}
	}
	// The explanation of the alert appears on its own lines below the
	// pattern.
	if !regexp.MustCompile(`\n  latency +<100,<100,>100,>100\n {19}The pattern matches when the most recent rounds`).MatchString(text) {
		t.Errorf("alert layout")
	}
	// The value column is aligned in all rows, including the row of the
	// longest setting name.
	for _, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(line, "  ") && !strings.HasPrefix(line, "   ") && len(line) > 19 && line[18] != ' ' {
			t.Errorf("misaligned row %q", line)
		}
	}
	if strings.Contains(text, "(root)") || strings.Contains(text, " \n") {
		t.Errorf("explanation has jargon or trailing spaces")
	}
	if t.Failed() {
		t.Logf("explanation:\n%s", text)
	}

	c = parse(t, "*** General ***\noffset = random\n*** Targets ***\nprobe = ICMP\n+ A\nhost = a.example\n")
	if text := c.Explain(target(t, c, "A")); !strings.Contains(text, "random") || !strings.Contains(text, "inherited from *** General *** (test.conf:2)") {
		t.Errorf("offset from *** General ***:\n%s", text)
	}
}

func TestRecipientsAreCheckedWhenTheConfigurationLoads(t *testing.T) {
	c := parse(t, `*** Alerts ***
to = notification, ops@example.org, |/usr/local/bin/page-me
+ down
type = loss
pattern = >99%

*** Targets ***
probe = ICMP
alerts = down
+ A
host = a.example
alertee = |/usr/local/bin/extra, oncall@example.org
`)
	want := []Recipient{
		{Kind: RecipientDesktopNotification},
		{Kind: RecipientEmail, EmailAddress: "ops@example.org"},
		{Kind: RecipientProgram, ProgramPath: "/usr/local/bin/page-me"},
	}
	if got := c.Alerts.Definitions["down"].RecipientList; !reflect.DeepEqual(got, want) {
		t.Errorf("alert recipients %+v", got)
	}
	wantExtra := []Recipient{{Kind: RecipientProgram, ProgramPath: "/usr/local/bin/extra"}, {Kind: RecipientEmail, EmailAddress: "oncall@example.org"}}
	if got := target(t, c, "A").AdditionalRecipients; !reflect.DeepEqual(got, wantExtra) {
		t.Errorf("alertee %+v", got)
	}

	for _, c := range []struct{ to, wants string }{
		{"notifcation", `did you mean "notification"`},
		{"|page-me", "absolute path"},
		{"ops@", "not a recipient"},
		{"notification,,ops@example.org", "empty recipient"},
	} {
		source := "*** Alerts ***\nto = " + c.to + "\n+ down\ntype = loss\npattern = >99%\n*** Targets ***\nprobe = ICMP\n+ A\nhost = a\n"
		_, err := Parse("test.conf", []byte(source), LoadOptions{DefaultDataDirectory: "/d"})
		if err == nil || !strings.Contains(err.Error(), "test.conf:2") || !strings.Contains(err.Error(), c.wants) {
			t.Errorf("to = %s: %v", c.to, err)
		}
	}
}

// Alert programs and the sendmail program that cannot run are reported as
// warnings, because they may be installed after the check.
func TestProgramsThatCannotRunAreWarnings(t *testing.T) {
	source := `*** Alerts ***
to = |/opt/page-me, ops@example.org
+ loss
type = loss
pattern = >0%

*** Targets ***
probe = ICMP
alerts = loss
alertee = |/usr/local/bin/also-missing
+ A
host = 1.1.1.1
`
	options := LoadOptions{
		DefaultDataDirectory: "/default/data",
		CheckProgram: func(path string) error {
			return errors.New("it does not exist")
		},
	}
	c, err := Parse("test.conf", []byte(source), options)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	var warnings []string
	for _, warning := range c.Warnings {
		warnings = append(warnings, warning.String())
	}
	text := strings.Join(warnings, "\n")
	for _, want := range []string{
		"test.conf:2: the alert program /opt/page-me cannot run, because it does not exist",
		"test.conf:10: the alert program /usr/local/bin/also-missing cannot run, because it does not exist",
		"test.conf:2: alert mail cannot be sent, because the sendmail program /usr/sbin/sendmail cannot run: it does not exist",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("warnings lack %q:\n%s", want, text)
		}
	}
}
