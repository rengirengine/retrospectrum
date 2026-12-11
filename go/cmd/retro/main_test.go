package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"retrospectrum/internal/config"
	"retrospectrum/internal/storage"
	"retrospectrum/internal/textfmt"
)

type cliResult struct {
	stdout, stderr string
	exitCode       int
}

// runCLI runs the command in-process with an isolated home directory.
func runCLI(t *testing.T, home string, arguments ...string) cliResult {
	t.Helper()
	return runWithEnvironment(map[string]string{"HOME": home, "NO_COLOR": "1"}, arguments...)
}

// runWithEnvironment runs the command in-process. environment replaces the
// environment that the command reads through its invocation (see
// invocation for the exceptions).
func runWithEnvironment(environment map[string]string, arguments ...string) cliResult {
	var stdout, stderr bytes.Buffer
	exitCode := run(arguments, func(name string) string { return environment[name] }, strings.NewReader(""), &stdout, &stderr)
	return cliResult{stdout.String(), stderr.String(), exitCode}
}

// shortStateDirectory creates a state directory under /tmp, which is
// removed when the test ends. Unix socket paths may have at most 103 bytes
// on macOS. The daemon socket paths under t.TempDir() are longer.
func shortStateDirectory(t *testing.T) string {
	t.Helper()
	state, err := os.MkdirTemp("/tmp", "spd")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(state) })
	return state
}

func requireSuccess(t *testing.T, r cliResult) {
	t.Helper()
	if r.exitCode != 0 {
		t.Fatalf("exit code %d\nstdout:\n%s\nstderr:\n%s", r.exitCode, r.stdout, r.stderr)
	}
}

func requireContains(t *testing.T, text string, wants ...string) {
	t.Helper()
	for _, want := range wants {
		if !strings.Contains(text, want) {
			t.Fatalf("output lacks %q:\n%s", want, text)
		}
	}
}

func localTCPListener(t *testing.T) int {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	go func() {
		for {
			c, err := listener.Accept()
			if err != nil {
				return
			}
			c.Close()
		}
	}()
	return listener.Addr().(*net.TCPAddr).Port
}

// ---------------------------------------------------------------- basics

func TestUnknownCommandSuggestsTheIntendedOne(t *testing.T) {
	r := runCLI(t, t.TempDir(), "pnig", "1.1.1.1")
	if r.exitCode != 2 || !strings.Contains(r.stderr, `unknown command "pnig" (did you mean "ping"?)`) {
		t.Fatalf("%+v", r)
	}
}

func TestHelpListsEveryCommandWithASummary(t *testing.T) {
	r := runCLI(t, t.TempDir(), "help")
	requireSuccess(t, r)
	for _, command := range allCommands() {
		if command.hidden {
			if strings.Contains(r.stdout, command.summary) {
				t.Fatalf("the hidden command %s is listed:\n%s", command.name, r.stdout)
			}
			continue
		}
		requireContains(t, r.stdout, command.name, command.summary)
	}
	r = runCLI(t, t.TempDir(), "help", "show")
	requireSuccess(t, r)
	requireContains(t, r.stdout, "retro show TARGET", "--last")
	r = runCLI(t, t.TempDir(), "help", "config", "check")
	requireSuccess(t, r)
	requireContains(t, r.stdout, "usage: retro config check", "--strict")
	if r := runCLI(t, t.TempDir(), "help", "confg"); r.exitCode != 2 || !strings.Contains(r.stderr, `did you mean "config"?`) {
		t.Fatalf("help with a misspelled command: %+v", r)
	}
	// retro prints the overview of `retro help` when it is run without
	// arguments.
	if r := runCLI(t, t.TempDir()); r.exitCode != 0 || !strings.Contains(r.stdout, "Commands:") {
		t.Fatalf("no arguments: %+v", r)
	}
}

func TestVersionFlagIsTheVersionCommand(t *testing.T) {
	version := runCLI(t, t.TempDir(), "version")
	requireSuccess(t, version)
	flag := runCLI(t, t.TempDir(), "--version")
	requireSuccess(t, flag)
	if flag.stdout != version.stdout || !strings.HasPrefix(flag.stdout, "retro ") {
		t.Fatalf("--version printed %q, version printed %q", flag.stdout, version.stdout)
	}
}

// `retro COMMAND --help` prints the usage of the command and exits
// successfully, including for commands that do not take other arguments
// and for subcommands.
func TestHelpFlagAfterEveryCommand(t *testing.T) {
	for _, command := range allCommands() {
		for _, helpFlag := range []string{"--help", "-h"} {
			r := runCLI(t, t.TempDir(), command.name, helpFlag)
			if r.exitCode != 0 || r.stdout != command.usage+"\n" || r.stderr != "" {
				t.Fatalf("retro %s %s: %+v", command.name, helpFlag, r)
			}
		}
	}
	r := runCLI(t, t.TempDir(), "show", "Cloudflare", "--last", "1h", "--help")
	if r.exitCode != 0 || !strings.Contains(r.stdout, "retro show TARGET") || r.stderr != "" {
		t.Fatalf("show with --help among other flags: %+v", r)
	}
	for _, command := range allCommands() {
		for _, subcommand := range command.subcommands {
			r = runCLI(t, t.TempDir(), command.name, subcommand.name, "--help")
			if r.exitCode != 0 || r.stdout != subcommand.usage+"\n" || !strings.HasPrefix(r.stdout, "usage: retro "+command.name) {
				t.Fatalf("retro %s %s --help: %+v", command.name, subcommand.name, r)
			}
		}
	}
}

func TestBadFlagNamesTheCommand(t *testing.T) {
	r := runCLI(t, t.TempDir(), "ping", "--cuont", "3", "x")
	if r.exitCode != 2 || !strings.Contains(r.stderr, "retro ping: unknown option --cuont (did you mean \"--count\"?)") {
		t.Fatalf("%+v", r)
	}
	// The usage problem is followed by the synopsis, without the whole
	// usage, so that the problem stays on the screen.
	requireContains(t, r.stderr, "usage: retro ping [options] HOST...", "Run `retro help ping` for all options.")
	if strings.Contains(r.stderr, "examples:") {
		t.Fatalf("the whole usage follows the problem:\n%s", r.stderr)
	}
	r = runCLI(t, t.TempDir(), "ping", "--count", "x", "y")
	if r.exitCode != 2 || !strings.Contains(r.stderr, `"x" is not a valid value for --count. Use a whole number`) {
		t.Fatalf("%+v", r)
	}
	r = runCLI(t, t.TempDir(), "show", "Cloudflare", "--last")
	if r.exitCode != 2 || !strings.Contains(r.stderr, "--last requires a value") {
		t.Fatalf("%+v", r)
	}
	r = runCLI(t, t.TempDir(), "report", "--sort", "wrost")
	if r.exitCode != 2 || !strings.Contains(r.stderr, `--sort must be worst, name, median, loss or jitter (did you mean "worst"?)`) {
		t.Fatalf("%+v", r)
	}
}

// TestCommandsWithoutArgumentsRejectThem checks that the commands without
// arguments exit with status 2 when they are given one, instead of
// ignoring it. It also checks `retro help` with words after a command or
// subcommand that does not have subcommands.
func TestCommandsWithoutArgumentsRejectThem(t *testing.T) {
	commandLines := map[string][]string{
		"config check does not take positional arguments (\"/etc/smokeping/config\"). Specify the file with --config FILE": {
			"config", "check", "/etc/smokeping/config"},
		"config paths does not take positional arguments":                       {"config", "paths", "extra"},
		"config init does not take positional arguments":                        {"config", "init", "extra"},
		"status does not take positional arguments":                             {"status", "Cloudflare"},
		"report does not take positional arguments":                             {"report", "Cloudflare"},
		"start does not take positional arguments":                              {"start", "extra"},
		"doctor does not take positional arguments":                             {"doctor", "extra"},
		"version does not take positional arguments":                            {"version", "extra"},
		"alerts list does not take positional arguments":                        {"alerts", "list", "extra"},
		"alerts test does not take positional arguments":                        {"alerts", "test", "--pattern", ">0%", "--history", "0%", "extra"},
		"completion targets does not take positional arguments":                 {"completion", "targets", "extra"},
		"stop does not take arguments":                                          {"stop", "extra"},
		"reload does not take arguments":                                        {"reload", "extra"},
		"events does not take positional arguments":                             {"events", "extra"},
		"service install does not take positional arguments":                    {"service", "install", "--dry-run", "extra"},
		"service uninstall does not take positional arguments":                  {"service", "uninstall", "--dry-run", "extra"},
		"worker does not take arguments":                                        {"worker", "extra"},
		"show does not have subcommands (run `retro help show`":                 {"help", "show", "x"},
		"config check does not have subcommands (run `retro help config check`": {"help", "config", "check", "x"},
	}
	for want, arguments := range commandLines {
		r := runCLI(t, t.TempDir(), arguments...)
		if r.exitCode != exitUsage || !strings.Contains(r.stderr, want) {
			t.Fatalf("retro %s: exit code %d, want %d with %q:\n%s", strings.Join(arguments, " "), r.exitCode, exitUsage, want, r.stderr)
		}
	}
}

// ---------------------------------------------------------------- ping

func TestPingWithTCPPing(t *testing.T) {
	port := localTCPListener(t)
	r := runCLI(t, t.TempDir(), "ping", "--probe", "TCPPing", "--set", fmt.Sprintf("port=%d", port), "--count", "3", "--interval", "0.01", "127.0.0.1")
	requireSuccess(t, r)
	requireContains(t, r.stdout, "TCPPing", "127.0.0.1", "0/3", "median")
	// The median cell must be formatted by textfmt.Milliseconds, which
	// formats values below 1 ms with three decimals. Localhost times are
	// fractions of a millisecond, which would appear as 0.0 with one
	// decimal.
	var header, row []string
	for _, line := range strings.Split(r.stdout, "\n") {
		cells := regexp.MustCompile(`\s{2,}`).Split(strings.TrimSpace(line), -1)
		switch {
		case cells[0] == "host":
			header = cells
		case cells[0] == "127.0.0.1" && header != nil:
			row = cells
		}
	}
	for i, title := range header {
		if title == "median" && i < len(row) {
			value, err := strconv.ParseFloat(row[i], 64)
			if err != nil || row[i] != textfmt.Milliseconds(value) {
				t.Fatalf("median cell %q is not formatted like textfmt.Milliseconds(%v) = %q", row[i], value, textfmt.Milliseconds(value))
			}
			return
		}
	}
	t.Fatalf("no median column:\n%s", r.stdout)
}

func TestPingJSONUsesExplicitNames(t *testing.T) {
	port := localTCPListener(t)
	r := runCLI(t, t.TempDir(), "ping", "--json", "--probe", "TCPPing", "--set", fmt.Sprintf("port=%d", port), "--count", "4", "--interval", "0.01", "127.0.0.1", "no-such-host.invalid")
	// The exit status is 1 because one host could not be measured.
	if r.exitCode != exitFailure {
		t.Fatalf("exit code %d, want %d for a host that did not answer\n%s", r.exitCode, exitFailure, r.stderr)
	}
	var out struct {
		ProbeType string `json:"probe_type"`
		Targets   []struct {
			Host                            string     `json:"host"`
			PingsSent                       int        `json:"pings_sent"`
			PingsLost                       int        `json:"pings_lost"`
			PacketLossPercent               float64    `json:"packet_loss_percent"`
			MedianRoundTripTimeMilliseconds *float64   `json:"median_round_trip_time_milliseconds"`
			RoundTripTimesMilliseconds      []*float64 `json:"round_trip_times_milliseconds"`
			ErrorMessage                    string     `json:"error_message"`
		} `json:"targets"`
	}
	if err := json.Unmarshal([]byte(r.stdout), &out); err != nil {
		t.Fatalf("not JSON: %v\n%s", err, r.stdout)
	}
	if out.ProbeType != "TCPPing" || len(out.Targets) != 2 {
		t.Fatalf("%+v", out)
	}
	ok, bad := out.Targets[0], out.Targets[1]
	if ok.PingsSent != 4 || ok.PingsLost != 0 || ok.MedianRoundTripTimeMilliseconds == nil || len(ok.RoundTripTimesMilliseconds) != 4 {
		t.Fatalf("reachable target: %+v", ok)
	}
	if bad.PacketLossPercent != 100 || bad.MedianRoundTripTimeMilliseconds != nil || !strings.Contains(bad.ErrorMessage, "resolve") {
		t.Fatalf("unresolvable target: %+v", bad)
	}
}

// ---------------------------------------------------------------- config

func writeConfig(t *testing.T, home, body string) string {
	t.Helper()
	path := filepath.Join(home, ".config", "retrospectrum", "config")
	os.MkdirAll(filepath.Dir(path), 0o755)
	os.WriteFile(path, []byte(body), 0o644)
	return path
}

const exampleConfig = `*** Database ***
step = 300
pings = 5

*** Alerts ***
to = notification
+ someloss
type = loss
pattern = >0%%,*2*,>0%%

*** Targets ***
probe = TCPPing
port = %d
+ Internet
++ Cloudflare
host = 127.0.0.1
alerts = someloss
++ Quad9
host = 127.0.0.1
`

func TestConfigCheckExplainAndPaths(t *testing.T) {
	home := t.TempDir()
	writeConfig(t, home, fmt.Sprintf(exampleConfig, 9))
	r := runCLI(t, home, "config", "check")
	requireSuccess(t, r)
	requireContains(t, r.stdout, "is valid", "2 measured targets", "1 probe", "1 alert")

	r = runCLI(t, home, "config", "explain", "cloudflare")
	requireSuccess(t, r)
	requireContains(t, r.stdout, "Target Internet.Cloudflare", "inherited from *** Targets ***", "default of probe type TCPPing")

	r = runCLI(t, home, "config", "paths")
	requireSuccess(t, r)
	requireContains(t, r.stdout, filepath.Join(home, ".config", "retrospectrum", "config"), "the XDG default", "retrospectrumd.sock")

	// Warnings have the same form whether the configuration is valid or
	// not.
	writeConfig(t, home, "*** Targets ***\nmenu = Top\n+ A\nhost = 192.0.2.1\n")
	r = runCLI(t, home, "config", "check")
	requireSuccess(t, r)
	requireContains(t, r.stdout, "warning: "+filepath.Join(home, ".config", "retrospectrum", "config")+`:2: "menu" is accepted`)
	writeConfig(t, home, "*** Targets ***\nmenu = Top\nprobe = IMCP\n+ A\nhost = 192.0.2.1\n")
	r = runCLI(t, home, "config", "check")
	requireContains(t, r.stderr, "warning: "+filepath.Join(home, ".config", "retrospectrum", "config")+`:2: "menu" is accepted`)

	writeConfig(t, home, "*** Targets ***\nprobe = IMCP\n+ A\nhost = 192.0.2.1\n")
	r = runCLI(t, home, "config", "check")
	if r.exitCode != 1 || !strings.Contains(r.stderr, `config:2: unknown probe "IMCP" (did you mean "ICMP"?)`) {
		t.Fatalf("%+v", r)
	}
}

func TestConfigInitWritesAStarterAndRefusesToOverwrite(t *testing.T) {
	home := t.TempDir()
	r := runCLI(t, home, "config", "init")
	requireSuccess(t, r)
	path := filepath.Join(home, ".config", "retrospectrum", "config")
	requireContains(t, r.stdout, path)
	starter, err := config.Load(path, config.LoadOptions{DefaultDataDirectory: "/d"})
	if err != nil {
		t.Fatalf("starter config is invalid: %v", err)
	}
	// The starter configuration is the first configuration that users see.
	// For this reason, loading it must not produce warnings, not even about
	// an ignored setting. It must also pass --strict, which turns unknown
	// variables into errors.
	if len(starter.Warnings) > 0 {
		t.Fatalf("the starter config has warnings: %v", starter.Warnings)
	}
	if r := runCLI(t, home, "config", "check", "--strict"); r.exitCode != 0 || strings.Contains(r.stdout, "warning") {
		t.Fatalf("config check --strict of the starter: %+v", r)
	}
	if r := runCLI(t, home, "config", "init"); r.exitCode != 1 || !strings.Contains(r.stderr, "already exists") {
		t.Fatalf("second init: %+v", r)
	}
	customPath := filepath.Join(home, "alternate config")
	r = runCLI(t, home, "config", "init", "--config", customPath)
	requireSuccess(t, r)
	requireContains(t, r.stdout, customPath, "same --config argument", "retro config check", "retro start")
}

// ---------------------------------------------------------------- show, report, export

// populate stores 12 rounds (the last hour) for both example targets.
func populate(t *testing.T, home string) {
	t.Helper()
	writeConfig(t, home, fmt.Sprintf(exampleConfig, 9))
	c, err := config.Load(filepath.Join(home, ".config", "retrospectrum", "config"), config.LoadOptions{DefaultDataDirectory: filepath.Join(home, ".local", "share", "retrospectrum")})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().Truncate(300 * time.Second)
	start := now.Add(-time.Hour)
	for _, target := range c.MeasuredTargets() {
		path := c.DataFilePath(target)
		layout := storage.LayoutForProbe(c.Probes[target.ProbeName], c.Database)
		if _, err := storage.EnsureDataFile(path, layout, start.Unix()+300); err != nil { // the first round's timestamp
			t.Fatal(err)
		}
		for round := 1; round <= 12; round++ {
			base := 0.010
			if target.Name == "Quad9" {
				base = 0.025
			}
			rtts := []float64{base, base + 0.001, base + 0.002, base + 0.003, base + 0.004}
			if target.Name == "Quad9" && round%4 == 0 {
				rtts[4] = math.NaN()
			}
			if _, err := storage.RecordRound(path, start.Unix()+int64(round)*300, rtts, 5); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func TestShowReportAndExport(t *testing.T) {
	home := t.TempDir()
	populate(t, home)

	r := runCLI(t, home, "show", "Cloudflare", "--last", "1h", "--width", "24", "--height", "6", "--color", "never")
	requireSuccess(t, r)
	// The words of the caption are compared with single spaces, because the
	// caption is wrapped.
	words := strings.Join(strings.Fields(r.stdout), " ")
	requireContains(t, words, "Internet.Cloudflare Round-trip times to 127.0.0.1 in ms,", "The recorded medians averaged 12.0 ms",
		"Every ping received a reply.", "The probe sends 5 TCPPing pings every 5 minutes.")
	if strings.Contains(r.stdout, "·") {
		t.Fatalf("the chart must not contain middle dots:\n%s", r.stdout)
	}

	r = runCLI(t, home, "report", "--last", "2h")
	requireSuccess(t, r)
	requireContains(t, r.stdout, "Internet.Cloudflare", "Internet.Quad9", "12.0", "27.0")
	if strings.Index(r.stdout, "Internet.Quad9") > strings.Index(r.stdout, "Internet.Cloudflare") {
		t.Fatalf("worst target (with loss) must come first:\n%s", r.stdout)
	}
	r = runCLI(t, home, "report", "--last", "2h", "--json")
	requireSuccess(t, r)
	var report struct {
		Targets []struct {
			TargetIdentifier                       string  `json:"target_identifier"`
			MedianRoundTripTimeMillisecondsAverage float64 `json:"median_round_trip_time_milliseconds_average"`
			PacketLossPercentAverage               float64 `json:"packet_loss_percent_average"`
			RoundsWithData                         int     `json:"rounds_with_data"`
		} `json:"targets"`
	}
	if err := json.Unmarshal([]byte(r.stdout), &report); err != nil {
		t.Fatalf("report JSON: %v\n%s", err, r.stdout)
	}
	if len(report.Targets) != 2 || math.Abs(report.Targets[1].MedianRoundTripTimeMillisecondsAverage-12) > 1e-9 || report.Targets[0].PacketLossPercentAverage != 5 {
		t.Fatalf("report: %+v", report)
	}

	r = runCLI(t, home, "export", "Quad9", "--format", "csv", "--last", "1h")
	requireSuccess(t, r)
	lines := strings.Split(strings.TrimSpace(r.stdout), "\n")
	if !strings.HasPrefix(lines[0], "end_time_unix_seconds,end_time_iso8601,median_round_trip_time_milliseconds,packet_loss_percent,lost_pings,ping_1_milliseconds") || len(lines) < 12 {
		t.Fatalf("csv:\n%s", r.stdout)
	}
	svg := filepath.Join(home, "quad9.svg")
	// The extension of the output file sets the format.
	r = runCLI(t, home, "export", "Quad9", "--last", "1h", "--output", svg)
	requireSuccess(t, r)
	requireContains(t, r.stderr, "in SVG format.")
	svgData, _ := os.ReadFile(svg)
	if !bytes.HasPrefix(svgData, []byte("<svg")) {
		t.Fatalf("svg file: %.60q", svgData)
	}
	requireContains(t, string(svgData), "Internet.Quad9", "TCPPing pings every")
	if r := runCLI(t, home, "show", "Nope"); r.exitCode != 1 || !strings.Contains(r.stderr, "unknown target") {
		t.Fatalf("unknown target: %+v", r)
	}
	if r := runCLI(t, home, "show", "Quad99"); r.exitCode != 1 || !strings.Contains(r.stderr, `(did you mean "Quad9"?)`) {
		t.Fatalf("misspelled target: %+v", r)
	}
	if r := runCLI(t, home, "show"); r.exitCode != 2 || !strings.Contains(r.stderr, "Internet.Quad9") {
		t.Fatalf("show without a target must name the targets: %+v", r)
	}
	if r := runCLI(t, home, "export", "Quad9", "--output", "quad9.txt"); r.exitCode != 2 || !strings.Contains(r.stderr, "export requires --format") {
		t.Fatalf("export without a format: %+v", r)
	}
}

// ---------------------------------------------------------------- alerts, doctor, data

func TestAlertsExplainAndTest(t *testing.T) {
	home := t.TempDir()
	r := runCLI(t, home, "alerts", "explain", "--type", "loss", ">0%,*12*,>0%")
	requireSuccess(t, r)
	requireContains(t, r.stdout, "packet loss above 0%", "up to 12 rounds with any value")

	r = runCLI(t, home, "alerts", "test", "--type", "rtt", "--pattern", "<10,>100", "--history", "5, 120")
	requireSuccess(t, r)
	requireContains(t, r.stdout, "The pattern matches this history.")
	r = runCLI(t, home, "alerts", "test", "--type", "rtt", "--pattern", "<10,>100", "--history", "120,U")
	requireSuccess(t, r)
	requireContains(t, r.stdout, "The pattern does not match this history.")

	writeConfig(t, home, fmt.Sprintf(exampleConfig, 9))
	r = runCLI(t, home, "alerts", "list")
	requireSuccess(t, r)
	requireContains(t, r.stdout, "someloss", ">0%,*2*,>0%", "Internet.Cloudflare", "notifications: in every matching round")

	// An alert without recipients notifies the alertees of its targets.
	writeConfig(t, home, "*** Alerts ***\n+ quiet\ntype = loss\npattern = >0%\nedgetrigger = yes\n"+
		"*** Targets ***\n+ A\nhost = 192.0.2.1\nalerts = quiet\nalertee = notification\n")
	r = runCLI(t, home, "alerts", "list")
	requireSuccess(t, r)
	requireContains(t, r.stdout, "recipients: only recipients listed in each target's alertee setting", "notifications: when the pattern starts")
}

// runCLIWithShortState runs retro with a state directory under /tmp
// (shortStateDirectory).
func runCLIWithShortState(t *testing.T, home string, arguments ...string) cliResult {
	t.Helper()
	environment := map[string]string{"HOME": home, "NO_COLOR": "1", "XDG_STATE_HOME": shortStateDirectory(t)}
	return runWithEnvironment(environment, arguments...)
}

func TestDoctorReportsEverySection(t *testing.T) {
	home := t.TempDir()
	writeConfig(t, home, fmt.Sprintf(exampleConfig, 9))
	r := runCLIWithShortState(t, home, "doctor")
	requireContains(t, r.stdout, "Platform", "Paths", "Configuration", "ICMP", "fping", "Alert delivery", "Daemon")
	// The exit status is compared with the marks, because test computers
	// differ in whether they have fping, ICMP sockets and notify-send.
	wantExitCode := exitSuccess
	if strings.Contains(r.stdout, "[!!]") {
		wantExitCode = exitFailure
	}
	if r.exitCode != wantExitCode {
		t.Fatalf("exit code %d, want %d:\n%s", r.exitCode, wantExitCode, r.stdout)
	}
}

// TestDoctorAcceptsTheBinaryOfAnFPingProbe checks that the fping check
// lists the binary setting of a probe and does not report a problem when
// fping is not in PATH.
func TestDoctorAcceptsTheBinaryOfAnFPingProbe(t *testing.T) {
	binary := filepath.Join(t.TempDir(), "fping")
	err := os.WriteFile(binary, []byte("#!/bin/sh\n"), 0o755)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", t.TempDir())
	content := fmt.Sprintf("*** Database ***\nstep = 300\npings = 5\n\n*** Probes ***\n+ FPing\nbinary = %s\n\n"+
		"*** Targets ***\nprobe = FPing\n+ A\nhost = 127.0.0.1\n", binary)
	configuration, err := config.Parse("test.conf", []byte(content), config.LoadOptions{DefaultDataDirectory: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	section := checkFping(configuration)
	want := doctorItem{status: doctorOK, text: binary + " (binary of probe FPing)"}
	if len(section.items) != 1 || section.items[0] != want {
		t.Fatalf("items %+v, want only %+v", section.items, want)
	}
	section = checkFping(nil)
	if len(section.items) != 1 || section.items[0].status != doctorAbsent {
		t.Fatalf("items without a configuration: %+v", section.items)
	}
}

func TestDoctorFailsOnProblemsThatMustBeFixed(t *testing.T) {
	home := t.TempDir()
	writeConfig(t, home, strings.Replace(fmt.Sprintf(exampleConfig, 9), "to = notification", "to = |/no/such/alert-program", 1))
	r := runCLI(t, home, "doctor")
	if r.exitCode != exitFailure {
		t.Fatalf("exit code %d, want %d:\n%s", r.exitCode, exitFailure, r.stdout)
	}
	requireContains(t, r.stdout,
		"[!!] cannot run alert program /no/such/alert-program: it does not exist",
		"retro alerts send-test")
}

func TestImportRrdtoolDumpAndDump(t *testing.T) {
	home := t.TempDir()
	populate(t, home)
	r := runCLI(t, home, "dump", "Quad9")
	requireSuccess(t, r)
	requireContains(t, r.stdout, "<name> median </name>", "<step>300</step>")
	dumpFile := filepath.Join(home, "old.xml")
	os.WriteFile(dumpFile, []byte(r.stdout), 0o644)

	r = runCLI(t, home, "import-rrdtool", dumpFile, "--target", "Cloudflare")
	if r.exitCode != 1 || !strings.Contains(r.stderr, "already has data") {
		t.Fatalf("import over existing data must be refused: %+v", r)
	}
	r = runCLI(t, home, "import-rrdtool", dumpFile, "--target", "Cloudflare", "--overwrite")
	requireSuccess(t, r)
	r = runCLI(t, home, "report", "--last", "2h", "--json")
	requireContains(t, r.stdout, `"packet_loss_percent_average": 5`)
}

func TestReportKeepsProblemsOutOfTheTable(t *testing.T) {
	home := t.TempDir()
	populate(t, home)
	// The third target, Fresh, does not have measurements yet.
	config := filepath.Join(home, ".config", "retrospectrum", "config")
	body, _ := os.ReadFile(config)
	os.WriteFile(config, append(body, []byte("++ Fresh\nhost = 127.0.0.1\n")...), 0o644)

	r := runCLI(t, home, "report", "--last", "2h")
	requireSuccess(t, r)
	lines := strings.Split(r.stdout, "\n")
	header := -1
	for i, line := range lines {
		if strings.HasPrefix(line, "target") {
			header = i
		}
		if strings.HasSuffix(line, " ") || len(line) > 110 {
			t.Errorf("line %d is too wide or has trailing spaces: %q", i, line)
		}
	}
	if header < 0 || !strings.HasPrefix(lines[header+1], "Internet.Quad9 ") || !strings.HasPrefix(lines[header+2], "Internet.Cloudflare ") {
		t.Fatalf("table rows must start with the target name, worst first:\n%s", r.stdout)
	}
	requireContains(t, r.stdout, "Not measured yet: Internet.Fresh", "retro start")
	if strings.Count(r.stdout, "Internet.Fresh") != 1 {
		t.Fatalf("a target without data belongs below the table, once:\n%s", r.stdout)
	}
}

func TestProbesListsTypesAndTheirSettings(t *testing.T) {
	home := t.TempDir()
	r := runCLI(t, home, "probes")
	requireSuccess(t, r)
	requireContains(t, r.stdout, "ICMP", "ICMPv6", "FPing", "TCPPing", "DNS", "Curl", "retro probes TYPE")

	r = runCLI(t, home, "probes", "tcpping") // letter case is ignored on the command line
	requireSuccess(t, r)
	requireContains(t, r.stdout, "TCPPing:", "Measures how long a TCP handshake takes",
		"port", "default 80", "TCP port to connect to",
		"timeout", "seconds", "on the probe or on a target",
		"forks", "on the probe only")

	r = runCLI(t, home, "probes", "TCPPong")
	if r.exitCode != exitUsage || !strings.Contains(r.stderr, `did you mean "TCPPing"`) {
		t.Fatalf("unknown type: %+v", r)
	}
	r = runCLI(t, home, "ping", "--probe", "tcpping", "--set", "port=9", "--count", "1", "127.0.0.1")
	requireContains(t, r.stdout, "with TCPPing")
}

// A target with a single round does not have a completed step yet. show and
// report explain this instead of printing an empty chart or a row without
// numbers.
func TestFirstStepInProgressIsExplained(t *testing.T) {
	home := t.TempDir()
	writeConfig(t, home, fmt.Sprintf(exampleConfig, 9))
	c, err := config.Load(filepath.Join(home, ".config", "retrospectrum", "config"), config.LoadOptions{DefaultDataDirectory: filepath.Join(home, ".local", "share", "retrospectrum")})
	if err != nil {
		t.Fatal(err)
	}
	// The round must not end exactly on a boundary, because such a round
	// completes its step.
	roundUnixSeconds := time.Now().Unix() - 1
	if roundUnixSeconds%300 == 0 {
		roundUnixSeconds--
	}
	target, err := c.FindTarget("Cloudflare")
	if err != nil {
		t.Fatal(err)
	}
	path := c.DataFilePath(target)
	layout := storage.LayoutForProbe(c.Probes[target.ProbeName], c.Database)
	if _, err := storage.EnsureDataFile(path, layout, roundUnixSeconds); err != nil {
		t.Fatal(err)
	}
	if _, err := storage.RecordRound(path, roundUnixSeconds, []float64{0.01, 0.01, 0.01, 0.01, 0.01}, 5); err != nil {
		t.Fatal(err)
	}
	stepEnd := localClock((roundUnixSeconds + 299) / 300 * 300)

	r := runCLI(t, home, "show", "Cloudflare")
	requireSuccess(t, r)
	requireContains(t, r.stdout, "The latest round for Internet.Cloudflare ran at ",
		"Its measurement interval ends at "+stepEnd)
	if strings.Contains(r.stdout, "┤") {
		t.Fatalf("an empty chart must not be drawn:\n%s", r.stdout)
	}

	r = runCLI(t, home, "report")
	requireSuccess(t, r)
	unwrapped := strings.Join(strings.Fields(r.stdout), " ")
	requireContains(t, unwrapped, "Waiting for the first complete interval for Internet.Cloudflare.",
		"Its latest measurement interval ends at "+stepEnd, "Not measured yet: Internet.Quad9.")
	if strings.Count(r.stdout, "Internet.Cloudflare") != 1 || strings.Contains(r.stdout, "avg median") {
		t.Fatalf("a target without a completed step belongs below the table, once:\n%s", r.stdout)
	}

	// An older window does not contain the latest round. Its chart is drawn
	// as usual.
	r = runCLI(t, home, "show", "Cloudflare", "--since", "2020-01-01 00:00", "--until", "2020-01-02 00:00")
	if strings.Contains(r.stdout, "Its measurement interval ends at") {
		t.Fatalf("a window before the latest round has nothing in progress:\n%s", r.stdout)
	}
}
