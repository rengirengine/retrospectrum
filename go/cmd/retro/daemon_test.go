package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"retrospectrum/internal/paths"
)

// fakeDaemon answers requests on the daemon socket as retrospectrumd does
// (elixir/lib/retrospectrumd/api.ex, docs/API.md). It also records the
// requests.
type fakeDaemon struct {
	environment    map[string]string
	socket         string
	statusDocument string // the answer to GET /v1/status
	mutex          sync.Mutex
	requests       []string
}

// fakeStatus is a status document without daemon_version, worker_version,
// metrics_address and active_alerts, which Retrospectrumd.Status.snapshot
// always writes. retro reads it as the status of an older daemon that
// serves GET /metrics only on its socket.
const fakeStatus = `{
  "daemon_process_id": 4242,
  "started_at_unix_seconds": 1700000000,
  "started_at_iso8601": "2023-11-14T22:13:20Z",
  "configuration_path": "/home/me/.config/retrospectrum/config",
  "measured_target_count": 2,
  "probes": [{"probe_name": "TCPPing", "probe_type": "TCPPing", "step_seconds": 300, "offset_seconds": 150,
    "pings_per_round": 20, "target_count": 2, "next_round_unix_seconds": 1700000450, "round_in_progress": false,
    "rounds_completed": 7, "last_round": null}],
  "targets": [
    {"target_identifier": "Internet.Cloudflare", "host": "1.1.1.1", "probe_name": "TCPPing",
     "last_round_unix_seconds": 1700000150, "last_round_iso8601": "2023-11-14T22:15:50Z",
     "median_round_trip_time_milliseconds": 12.34, "packet_loss_percent": 5, "probed_address": "1.1.1.1",
     "error_message": "", "active_alert_names": ["packetloss"]},
    {"target_identifier": "Internet.Fresh", "host": "9.9.9.9", "probe_name": "TCPPing",
     "last_round_unix_seconds": null, "last_round_iso8601": null, "median_round_trip_time_milliseconds": null,
     "packet_loss_percent": null, "probed_address": null, "error_message": null, "active_alert_names": []}
  ],
  "last_wake": {"woke_at_unix_seconds": 1700000100, "slept_seconds": 4320}
}`

// fakeStatusWithANeverMeasuredTarget is the status of a daemon whose only
// target has never been measured, on a computer that has not slept. All of
// its round fields are null.
const fakeStatusWithANeverMeasuredTarget = `{
  "daemon_process_id": 4242,
  "started_at_unix_seconds": 1700000000,
  "started_at_iso8601": "2023-11-14T22:13:20Z",
  "configuration_path": "/home/me/.config/retrospectrum/config",
  "measured_target_count": 1,
  "probes": [{"probe_name": "ICMP", "probe_type": "ICMP", "step_seconds": 300, "offset_seconds": 150,
    "pings_per_round": 20, "target_count": 1, "next_round_unix_seconds": 1700000150, "round_in_progress": false,
    "rounds_completed": 0, "last_round": null}],
  "targets": [
    {"target_identifier": "Internet.Fresh", "host": "9.9.9.9", "probe_name": "ICMP",
     "last_round_unix_seconds": null, "last_round_iso8601": null, "median_round_trip_time_milliseconds": null,
     "packet_loss_percent": null, "probed_address": null, "error_message": null, "active_alert_names": []}
  ],
  "last_wake": null
}`

// startFakeDaemon starts a fake daemon whose status is fakeStatus.
func startFakeDaemon(t *testing.T) *fakeDaemon {
	t.Helper()
	return startFakeDaemonAnswering(t, fakeStatus)
}

// startFakeDaemonAnswering starts a fake daemon whose status is
// statusDocument.
func startFakeDaemonAnswering(t *testing.T, statusDocument string) *fakeDaemon {
	t.Helper()
	d := newFakeDaemon(t, statusDocument)
	d.listen(t)
	return d
}

// newFakeDaemon prepares a fake daemon whose status is statusDocument. It
// does not listen on its socket until listen is called.
func newFakeDaemon(t *testing.T, statusDocument string) *fakeDaemon {
	t.Helper()
	state := shortStateDirectory(t)
	d := &fakeDaemon{
		environment:    map[string]string{"HOME": t.TempDir(), "NO_COLOR": "1", "XDG_STATE_HOME": state},
		socket:         filepath.Join(state, "retrospectrum", "retrospectrumd.sock"),
		statusDocument: statusDocument,
	}
	os.MkdirAll(filepath.Dir(d.socket), 0o700)
	return d
}

// listen serves the API of the fake daemon on its socket until the test
// ends or until a client stops the daemon.
func (d *fakeDaemon) listen(t *testing.T) {
	t.Helper()
	listener, err := net.Listen("unix", d.socket)
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		d.mutex.Lock()
		d.requests = append(d.requests, r.Method+" "+r.URL.Path)
		d.mutex.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch r.Method + " " + r.URL.Path {
		case "GET /v1/status":
			w.Write([]byte(d.statusDocument))
		case "POST /v1/reload":
			w.WriteHeader(http.StatusUnprocessableEntity)
			w.Write([]byte(`{"error_message": "config:3: unknown probe \"Nope\" (the daemon continues to measure with the previous configuration)"}`))
		case "POST /v1/alerts/test":
			body, _ := io.ReadAll(r.Body)
			if strings.Contains(string(body), `"dwn"`) {
				w.WriteHeader(http.StatusNotFound)
				w.Write([]byte(`{"error_message": "unknown alert \"dwn\" (did you mean \"down\"?)"}`))
				return
			}
			w.Write([]byte(fakeTestDeliveries))
		case "POST /v1/stop":
			w.WriteHeader(http.StatusAccepted)
			w.Write([]byte(`{"stopping": true}`))
			go listener.Close() // as with retrospectrumd, the socket is removed when the daemon stops
		default:
			w.WriteHeader(http.StatusNotFound)
			w.Write([]byte(`{"error_message": "unknown endpoint"}`))
		}
	})}
	go server.Serve(listener)
	t.Cleanup(func() { server.Close() })
}

func (d *fakeDaemon) run(t *testing.T, arguments ...string) cliResult {
	t.Helper()
	return runWithEnvironment(d.environment, arguments...)
}

func TestStatusShowsTargetsProbesAlertsAndSleep(t *testing.T) {
	d := startFakeDaemon(t)
	r := d.run(t, "status")
	requireSuccess(t, r)
	requireContains(t, r.stdout,
		"retrospectrumd (process 4242) has been running since", "/home/me/.config/retrospectrum/config",
		"TCPPing", "300 s", "7", // probe, step, rounds completed
		"Internet.Cloudflare", "12.3", "5.0", "packetloss",
		"Internet.Fresh", "not measured yet",
		"after 1 h 12 min of sleep")
	// Times are printed as local clock times, not in ISO 8601 with a Z.
	if strings.Contains(r.stdout, "T22:15:50Z") || !regexp.MustCompile(`\d\d:\d\d`).MatchString(r.stdout) {
		t.Fatalf("times should be local clock times:\n%s", r.stdout)
	}

	r = d.run(t, "status", "--json")
	requireSuccess(t, r)
	var document map[string]any
	if err := json.Unmarshal([]byte(r.stdout), &document); err != nil || document["daemon_process_id"] != float64(4242) {
		t.Fatalf("status --json must pass the daemon's document through: %v\n%s", err, r.stdout)
	}
}

func TestStatusShowsNeverMeasuredTargets(t *testing.T) {
	daemon := startFakeDaemonAnswering(t, fakeStatusWithANeverMeasuredTarget)
	result := daemon.run(t, "status")
	requireSuccess(t, result)
	var targetRow string
	for _, line := range strings.Split(result.stdout, "\n") {
		if strings.HasPrefix(line, "Internet.Fresh") {
			targetRow = line
		}
	}
	// The columns are target, last round, median ms, loss % and active
	// alerts. strings.Fields splits "not measured yet" into three words.
	wantedCells := []string{"Internet.Fresh", "not", "measured", "yet", "-", "-", "-"}
	if !slices.Equal(strings.Fields(targetRow), wantedCells) {
		t.Fatalf("the never measured target's row is %q, want the cells %q:\n%s", targetRow, wantedCells, result.stdout)
	}
	if strings.Contains(result.stdout, "last woke") {
		t.Fatalf("a computer that has not slept has no wake line:\n%s", result.stdout)
	}
}

// A target without measurements is reported with advice that depends on the
// daemon. The advice is to start the daemon while it is stopped. The advice
// for a running daemon contains the time of the round that measures the
// target next.
func TestNeverMeasuredTargetAdviceDependsOnTheDaemon(t *testing.T) {
	daemon := startFakeDaemonAnswering(t, fakeStatusWithANeverMeasuredTarget)
	writeConfig(t, daemon.environment["HOME"], "*** Targets ***\nprobe = ICMP\n+ Internet\n++ Fresh\nhost = 9.9.9.9\n++ Added\nhost = 8.8.8.8\n")
	nextRound := localClock(1700000150)

	result := daemon.run(t, "show", "Fresh")
	if result.exitCode != exitFailure {
		t.Fatalf("show of a target without data must fail: %+v", result)
	}
	requireContains(t, result.stderr, "Internet.Fresh has not been measured yet",
		"The daemon has it on its schedule. The next round starts at "+nextRound)
	if strings.Contains(result.stderr, "retro start") {
		t.Fatalf("while the daemon runs, the advice must not be to start it:\n%s", result.stderr)
	}

	result = daemon.run(t, "show", "Added")
	requireContains(t, result.stderr, "The running daemon does not measure it yet", "retro reload")

	result = daemon.run(t, "report")
	requireSuccess(t, result)
	// The report wraps its lines, which the comparison undoes.
	unwrapped := strings.Join(strings.Fields(result.stdout), " ")
	requireContains(t, unwrapped, "Not measured yet: Internet.Fresh, Internet.Added.",
		"The daemon has Internet.Fresh on its schedule. The next round starts at "+nextRound,
		"The running daemon does not measure Internet.Added yet. Load the changed configuration with `retro reload`.")

	daemon.statusDocument = strings.Replace(fakeStatusWithANeverMeasuredTarget,
		`"round_in_progress": false`, `"round_in_progress": true`, 1)
	result = daemon.run(t, "show", "Fresh")
	requireContains(t, result.stderr, "The daemon is measuring it now")

	stoppedHome := t.TempDir()
	writeConfig(t, stoppedHome, "*** Targets ***\nprobe = ICMP\n+ Internet\n++ Fresh\nhost = 9.9.9.9\n")
	result = runCLI(t, stoppedHome, "show", "Fresh")
	requireContains(t, result.stderr, "has not been measured yet", "Start measuring with `retro start`")
}

func TestReloadReportsTheDaemonsAnswer(t *testing.T) {
	d := startFakeDaemon(t)
	r := d.run(t, "reload")
	if r.exitCode != exitFailure || !strings.Contains(r.stderr, `unknown probe "Nope"`) || !strings.Contains(r.stderr, "previous configuration") {
		t.Fatalf("a refused reload is a failure with the daemon's reason: %+v", r)
	}
	if d.requests[len(d.requests)-1] != "POST /v1/reload" {
		t.Fatalf("requests %v", d.requests)
	}
}

func TestStopWaitsForTheSocketToGo(t *testing.T) {
	d := startFakeDaemon(t)
	r := d.run(t, "stop")
	requireSuccess(t, r)
	requireContains(t, r.stdout, "retrospectrumd stopped")
}

func TestEventsInLocalTime(t *testing.T) {
	d := startFakeDaemon(t)
	log := filepath.Join(d.environment["XDG_STATE_HOME"], "retrospectrum", "events.jsonl")
	now := `{"occurred_at_unix_seconds": %d, "occurred_at_iso8601": "x", "event_kind": "%s", "description": "%s"}`
	lines := []string{
		fmt.Sprintf(now, 1, "daemon_started", "long ago"),
		fmt.Sprintf(now, time.Now().Unix()-60, "computer_woke", "The computer was asleep for about 1 h, unless its clock was set forward or the daemon could not run."),
		"not json at all",
		fmt.Sprintf(now, time.Now().Unix()-30, "alert_raised", "The alert packetloss was raised. A (a.example) had a packet loss of 20% in the latest round."),
	}
	os.WriteFile(log, []byte(strings.Join(lines, "\n")+"\n"), 0o644)

	r := d.run(t, "events", "--last", "1h")
	requireSuccess(t, r)
	requireContains(t, r.stdout, "computer_woke", "The computer was asleep for about 1 h", "alert_raised", "The alert packetloss was raised.")
	if strings.Contains(r.stdout, "long ago") || strings.Contains(r.stdout, "occurred_at_iso8601") {
		t.Fatalf("only the last hour, in readable form:\n%s", r.stdout)
	}
	if !regexp.MustCompile(`(?m)^\d{4}-\d\d-\d\d \d\d:\d\d:\d\d  computer_woke`).MatchString(r.stdout) {
		t.Fatalf("events start with their local time:\n%s", r.stdout)
	}
}

// The older events are in events.jsonl.1 after a rotation. `retro events`
// prints them before the newer ones, even when the current log does not
// exist yet.
func TestEventsAcrossARotation(t *testing.T) {
	d := startFakeDaemon(t)
	log := filepath.Join(d.environment["XDG_STATE_HOME"], "retrospectrum", "events.jsonl")
	event := `{"occurred_at_unix_seconds": %d, "occurred_at_iso8601": "x", "event_kind": "%s", "description": "%s"}` + "\n"
	now := time.Now().Unix()
	os.WriteFile(log+".1", []byte(fmt.Sprintf(event, now-120, "computer_woke", "older")), 0o644)

	r := d.run(t, "events", "--last", "1h", "--json")
	requireSuccess(t, r)
	requireContains(t, r.stdout, "older")

	os.WriteFile(log, []byte(fmt.Sprintf(event, now-60, "alert_raised", "newer")), 0o644)
	r = d.run(t, "events", "--last", "1h")
	requireSuccess(t, r)
	older := strings.Index(r.stdout, "older")
	newer := strings.Index(r.stdout, "newer")
	if older < 0 || newer < 0 || older > newer {
		t.Fatalf("the rotated events come first:\n%s", r.stdout)
	}
}

// A FIFO holds the previous-file read open until the test has rotated the
// current file. The two retained files must then be read as a pair.
func TestEventsRotationWhileReadingHistory(t *testing.T) {
	log := filepath.Join(t.TempDir(), "events.jsonl")
	previous := rotatedEventLogPath(log)
	if err := syscall.Mkfifo(previous, 0o600); err != nil {
		t.Fatal(err)
	}
	writeEventLog(t, log, [3]string{"alert_raised", "A", "middle"})
	follower := &eventLogFollower{path: log}
	type result struct {
		events []map[string]any
		err    error
	}
	done := make(chan result, 1)
	go func() {
		defer follower.close()
		events, err := follower.readHistory(0)
		done <- result{events, err}
	}()

	writer, err := os.OpenFile(previous, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	if err := os.Rename(log, previous); err != nil {
		t.Fatal(err)
	}
	writeEventLog(t, log, [3]string{"alert_cleared", "A", "last"})
	if _, err := fmt.Fprintln(writer, `{"description":"first"}`); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	got := <-done
	if got.err != nil || len(got.events) != 2 || got.events[0]["description"] != "middle" || got.events[1]["description"] != "last" {
		t.Fatalf("want middle then last after rotation, got %v (%v)", got.events, got.err)
	}
}

// ---------------------------------------------------------------- the metrics address

func TestStatusShowsTheMetricsAddress(t *testing.T) {
	statusWithMetricsAddress := strings.Replace(fakeStatus, `"measured_target_count"`,
		`"metrics_address": "127.0.0.1:9375", "measured_target_count"`, 1)
	daemon := startFakeDaemonAnswering(t, statusWithMetricsAddress)
	result := daemon.run(t, "status")
	requireSuccess(t, result)
	requireContains(t, result.stdout, "since", "\nIt also serves GET /metrics on 127.0.0.1:9375.\n")

	daemon = startFakeDaemon(t)
	result = daemon.run(t, "status")
	requireSuccess(t, result)
	if strings.Contains(result.stdout, "/metrics") {
		t.Fatalf("a daemon without a metrics address has no line about it:\n%s", result.stdout)
	}
}

func TestMetricsAddressIsAnIPAddressWithAPort(t *testing.T) {
	addresses := map[string]string{
		"127.0.0.1:9375":          "127.0.0.1:9375",
		"0.0.0.0:9375":            "0.0.0.0:9375",
		"[::1]:9375":              "[::1]:9375",
		"[0:0:0:0:0:0:0:1]:9375":  "[::1]:9375",
		"[::ffff:127.0.0.1]:9375": "127.0.0.1:9375",
	}
	for address, want := range addresses {
		got, problem := parseMetricsAddress(address)
		if problem != nil || got != want {
			t.Fatalf("--metrics-address %s: got %q, %v, want %q", address, got, problem, want)
		}
	}
	problems := map[string]string{
		"localhost:9375":     `Replace "localhost" with an IP address, such as 127.0.0.1 for local access`,
		":9375":              `Replace "" with an IP address`,
		"9375":               "Use an IP address and port, such as 127.0.0.1:9375",
		"127.0.0.1":          "Use an IP address and port",
		"127.0.0.1:0":        "requires a port from 1 to 65535",
		"127.0.0.1:65536":    "requires a port from 1 to 65535",
		"[fe80::1%en0]:9375": `Replace "fe80::1%en0" with an IP address`,
	}
	for address, want := range problems {
		result := runCLI(t, t.TempDir(), "start", "--metrics-address", address)
		if result.exitCode != exitUsage || !strings.Contains(result.stderr, want) {
			t.Fatalf("--metrics-address %s: exit code %d, want %d with %q:\n%s", address, result.exitCode, exitUsage, want, result.stderr)
		}
	}
}

// The daemon reads its metrics address from RETROSPECTRUM_METRICS_ADDRESS.
// It may open a TCP port only because of --metrics-address, even when the
// shell has this variable in its environment.
func TestTheDaemonGetsTheMetricsAddressOnlyFromTheOption(t *testing.T) {
	t.Setenv("RETROSPECTRUM_METRICS_ADDRESS", "0.0.0.0:9375")
	home := t.TempDir()
	environment := func(name string) string {
		if name == "HOME" {
			return home
		}
		return ""
	}
	invocation := &invocation{environment: environment, paths: paths.Resolve(environment, home, "/usr/local/bin/retro")}

	daemonCommand := newDaemonCommand(invocation, startOptions{configurationPath: "/c"}, "/w", nil)
	if got := lastValueOf(daemonCommand.Env, "RETROSPECTRUM_METRICS_ADDRESS"); got != "" {
		t.Fatalf("without --metrics-address, the daemon gets the address %q", got)
	}
	options := startOptions{configurationPath: "/c", metricsAddress: "127.0.0.1:9375"}
	daemonCommand = newDaemonCommand(invocation, options, "/w", nil)
	if got := lastValueOf(daemonCommand.Env, "RETROSPECTRUM_METRICS_ADDRESS"); got != "127.0.0.1:9375" {
		t.Fatalf("with --metrics-address 127.0.0.1:9375, the daemon gets the address %q", got)
	}
}

// lastValueOf returns the value of the variable in an environment. As in
// exec.Cmd, the last value is used when the variable is listed twice.
func lastValueOf(environment []string, name string) string {
	value := ""
	for _, variable := range environment {
		variableName, variableValue, _ := strings.Cut(variable, "=")
		if variableName == name {
			value = variableValue
		}
	}
	return value
}

func TestStartRefusesAMetricsAddressInUse(t *testing.T) {
	home := t.TempDir()
	configurationPath := filepath.Join(home, "config")
	os.WriteFile(configurationPath, []byte("*** Targets ***\nprobe = ICMP\n+ Loopback\nhost = 127.0.0.1\n"), 0o644)
	daemonProgram := filepath.Join(home, "retrospectrumd")
	os.WriteFile(daemonProgram, []byte("#!/bin/sh\ntouch \"$0.started\"\n"), 0o755)
	environment := map[string]string{"HOME": home, "NO_COLOR": "1", "XDG_STATE_HOME": shortStateDirectory(t), "RETROSPECTRUMD": daemonProgram}
	busyPort := localTCPListener(t)

	result := runWithEnvironment(environment, "start", "--config", configurationPath, "--metrics-address", fmt.Sprintf("127.0.0.1:%d", busyPort))
	if result.exitCode != exitFailure {
		t.Fatalf("exit code %d, want %d\nstdout:\n%s\nstderr:\n%s", result.exitCode, exitFailure, result.stdout, result.stderr)
	}
	requireContains(t, result.stderr, fmt.Sprintf("cannot serve GET /metrics on 127.0.0.1:%d (--metrics-address)", busyPort),
		"address already in use", "the daemon was not started")
	if _, err := os.Stat(daemonProgram + ".started"); err == nil {
		t.Fatalf("the daemon was started although its metrics address is in use")
	}
}

// A daemon that exits during its start is reported at once, with the lines
// that it wrote to its log.
func TestStartReportsADaemonThatExitsDuringItsStart(t *testing.T) {
	home := t.TempDir()
	configurationPath := filepath.Join(home, "config")
	os.WriteFile(configurationPath, []byte("*** Targets ***\nprobe = ICMP\n+ Loopback\nhost = 127.0.0.1\n"), 0o644)
	daemonProgram := filepath.Join(home, "retrospectrumd")
	os.WriteFile(daemonProgram, []byte("#!/bin/sh\necho 'retrospectrumd: cannot listen on the socket' >&2\nexit 1\n"), 0o755)
	environment := map[string]string{"HOME": home, "NO_COLOR": "1", "XDG_STATE_HOME": shortStateDirectory(t), "RETROSPECTRUMD": daemonProgram}

	started := time.Now()
	result := runWithEnvironment(environment, "start", "--config", configurationPath)
	if result.exitCode != exitFailure {
		t.Fatalf("exit code %d, want %d\nstdout:\n%s\nstderr:\n%s", result.exitCode, exitFailure, result.stdout, result.stderr)
	}
	if elapsed := time.Since(started); elapsed > 10*time.Second {
		t.Fatalf("retro start waited %v for a daemon that had exited", elapsed)
	}
	requireContains(t, result.stderr, "exited during startup (exit status 1)", "retrospectrumd: cannot listen on the socket")
}

func TestStartRefusesASocketPathThatIsTooLong(t *testing.T) {
	home := t.TempDir()
	configurationPath := filepath.Join(home, "config")
	os.WriteFile(configurationPath, []byte("*** Targets ***\nprobe = ICMP\n+ Loopback\nhost = 127.0.0.1\n"), 0o644)
	daemonProgram := filepath.Join(home, "retrospectrumd")
	os.WriteFile(daemonProgram, []byte("#!/bin/sh\ntouch \"$0.started\"\n"), 0o755)
	state := filepath.Join(home, strings.Repeat("s", 120))
	environment := map[string]string{"HOME": home, "NO_COLOR": "1", "XDG_STATE_HOME": state, "RETROSPECTRUMD": daemonProgram}

	result := runWithEnvironment(environment, "start", "--config", configurationPath)
	if result.exitCode != exitFailure {
		t.Fatalf("exit code %d, want %d\nstderr:\n%s", result.exitCode, exitFailure, result.stderr)
	}
	requireContains(t, result.stderr, "the daemon was not started", "XDG_STATE_HOME")
	if _, err := os.Stat(daemonProgram + ".started"); err == nil {
		t.Fatalf("the daemon was started although its socket path is too long")
	}
}

const fakeStatusWithProblems = `{
  "daemon_version": "0.9.0-dev",
  "worker_version": "0.1.0-old",
  "daemon_process_id": 4242,
  "started_at_unix_seconds": 1700000000,
  "started_at_iso8601": "2023-11-14T22:13:20Z",
  "configuration_path": "/home/me/.config/retrospectrum/config",
  "measured_target_count": 2,
  "probes": [{"probe_name": "Curl", "probe_type": "Curl", "step_seconds": 300, "offset_seconds": 150,
    "pings_per_round": 20, "target_count": 1, "next_round_unix_seconds": 1700000450, "round_in_progress": false,
    "rounds_completed": 3, "last_round": {"started_at_unix_seconds": 1700000150, "finished_at_unix_seconds": 1700000160,
    "succeeded": false, "error_message": "the worker stopped"}}],
  "targets": [
    {"target_identifier": "Tcp.Closed", "host": "127.0.0.1", "probe_name": "TCPPing",
     "last_round_unix_seconds": 1700000170, "last_round_iso8601": "2023-11-14T22:16:10Z",
     "median_round_trip_time_milliseconds": null, "packet_loss_percent": 100, "probed_address": "127.0.0.1:1",
     "error_message": "20 of 20 pings failed (last error: connection refused)", "active_alert_names": ["packetloss"],
     "active_alerts": [{"alert_name": "packetloss", "raised_at_unix_seconds": 1700000170, "raised_at_iso8601": "2023-11-14T22:16:10Z"}]}
  ],
  "last_wake": null
}`

// retro status prints the errors that the daemon reports for targets and
// probes, the time at which each active alert was raised, and a daemon
// that runs another version than retro.
func TestStatusShowsProblemsAlertTimesAndAnOldDaemon(t *testing.T) {
	d := startFakeDaemonAnswering(t, fakeStatusWithProblems)
	r := d.run(t, "status")
	requireSuccess(t, r)
	requireContains(t, r.stdout,
		"retrospectrumd 0.9.0-dev (process 4242)",
		"The daemon is using worker version 0.1.0-old. This copy of retro is version "+version,
		"packetloss since "+localClock(1700000170),
		"problems:",
		"  probe Curl: the round that started at "+localClock(1700000150)+" failed: the worker stopped",
		"  Tcp.Closed: 20 of 20 pings failed (last error: connection refused)")

	// retro report shows the same problems below the table.
	writeConfig(t, d.environment["HOME"], fmt.Sprintf(exampleConfig, 9))
	r = d.run(t, "report")
	requireSuccess(t, r)
	requireContains(t, r.stdout,
		"The daemon reports these problems in its latest rounds:",
		"  Tcp.Closed: 20 of 20 pings failed (last error: connection refused)")
	r = d.run(t, "report", "--since", "2023-11-14", "--until", "2023-11-15")
	requireSuccess(t, r)
	if strings.Contains(r.stdout, "problems") {
		t.Fatalf("a report of an old window shows the current problems:\n%s", r.stdout)
	}
}

// writeEventLog writes events as the lines of an event log. Each event is
// a kind, a target identifier (or "") and a description.
func writeEventLog(t *testing.T, path string, events ...[3]string) {
	t.Helper()
	var lines []string
	for _, event := range events {
		line := map[string]any{
			"occurred_at_unix_seconds": time.Now().Unix() - 60,
			"occurred_at_iso8601":      "x",
			"event_kind":               event[0],
			"description":              event[2],
		}
		if event[1] != "" {
			line["target_identifier"] = event[1]
		}
		encoded, _ := json.Marshal(line)
		lines = append(lines, string(encoded))
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	file.WriteString(strings.Join(lines, "\n") + "\n")
}

func TestEventsFilters(t *testing.T) {
	d := startFakeDaemon(t)
	log := filepath.Join(d.environment["XDG_STATE_HOME"], "retrospectrum", "events.jsonl")
	writeEventLog(t, log,
		[3]string{"daemon_started", "", "The daemon started."},
		[3]string{"alert_raised", "Internet.Quad9", "Quad9 raised."},
		[3]string{"alert_cleared", "Local.Gateway", "Gateway cleared."},
		[3]string{"alert_state_not_saved", "", "Not saved."})

	r := d.run(t, "events", "--target", "Quad9")
	requireSuccess(t, r)
	if !strings.Contains(r.stdout, "Quad9 raised.") || strings.Contains(r.stdout, "Gateway") || strings.Contains(r.stdout, "daemon_started") {
		t.Fatalf("--target Quad9:\n%s", r.stdout)
	}
	r = d.run(t, "events", "--kind", "alert_raised,alert_cleared")
	requireSuccess(t, r)
	if !strings.Contains(r.stdout, "Quad9 raised.") || !strings.Contains(r.stdout, "Gateway cleared.") || strings.Contains(r.stdout, "Not saved.") {
		t.Fatalf("--kind alert_raised,alert_cleared:\n%s", r.stdout)
	}
	// A kind matches the kinds that start with it and an underscore.
	r = d.run(t, "events", "--kind", "alert", "--kind", "daemon")
	requireSuccess(t, r)
	requireContains(t, r.stdout, "Quad9 raised.", "Gateway cleared.", "Not saved.", "The daemon started.")
	r = d.run(t, "events", "--kind", "alrt")
	if r.exitCode != exitUsage || !strings.Contains(r.stderr, `did you mean "alert"?`) {
		t.Fatalf("misspelled kind prefix: %+v", r)
	}
	r = d.run(t, "events", "--kind", "alert_rasied")
	if r.exitCode != exitUsage || !strings.Contains(r.stderr, `did you mean "alert_raised"?`) {
		t.Fatalf("misspelled kind: %+v", r)
	}
	r = d.run(t, "events", "--target", "Nowhere")
	requireSuccess(t, r)
	requireContains(t, r.stdout, "No events matched your filters")
}

// synchronizedBuffer is a bytes.Buffer that a goroutine may write while
// the test reads it.
type synchronizedBuffer struct {
	mutex  sync.Mutex
	buffer bytes.Buffer
}

func (b *synchronizedBuffer) Write(data []byte) (int, error) {
	b.mutex.Lock()
	defer b.mutex.Unlock()
	return b.buffer.Write(data)
}

func (b *synchronizedBuffer) String() string {
	b.mutex.Lock()
	defer b.mutex.Unlock()
	return b.buffer.String()
}

// waitForOutput waits until the output contains text.
func waitForOutput(t *testing.T, output *synchronizedBuffer, text string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !strings.Contains(output.String(), text) {
		if time.Now().After(deadline) {
			t.Fatalf("the output lacks %q:\n%s", text, output.String())
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// --follow prints the events that the daemon appends, also after it
// rotates the log, and only those that match the filter.
func TestEventsFollowTheLogAcrossARotation(t *testing.T) {
	previousInterval := followPollInterval
	followPollInterval = 10 * time.Millisecond
	t.Cleanup(func() { followPollInterval = previousInterval })
	directory := t.TempDir()
	log := filepath.Join(directory, "events.jsonl")
	writeEventLog(t, log, [3]string{"daemon_started", "", "Old event."})
	follower := &eventLogFollower{path: log}
	t.Cleanup(follower.close)
	events, err := follower.readHistory(0)
	if err != nil || len(events) != 1 {
		t.Fatalf("readHistory: %v %v", events, err)
	}

	output := &synchronizedBuffer{}
	invocation := &invocation{stdout: output, stderr: output}
	options := eventsOptions{filter: eventFilter{kinds: []string{"alert"}}}
	stop := make(chan struct{})
	finished := make(chan int)
	go func() {
		finished <- followEvents(invocation, follower, nil, options, stop)
	}()
	t.Cleanup(func() {
		close(stop)
		if code := <-finished; code != exitSuccess {
			t.Errorf("exit code %d:\n%s", code, output.String())
		}
	})
	waitForOutput(t, output, "Waiting for new events")
	writeEventLog(t, log, [3]string{"alert_raised", "A", "Raised before the rotation."}, [3]string{"round_failed", "", "Not an alert."})
	waitForOutput(t, output, "Raised before the rotation.")
	// The daemon writes one more line to the old log, renames it and
	// starts a new one.
	writeEventLog(t, log, [3]string{"alert_cleared", "A", "Cleared in the old log."})
	if err := os.Rename(log, log+".1"); err != nil {
		t.Fatal(err)
	}
	writeEventLog(t, log, [3]string{"alert_raised", "B", "Raised in the new log."})
	waitForOutput(t, output, "Raised in the new log.")
	text := output.String()
	requireContains(t, text, "Cleared in the old log.")
	if strings.Contains(text, "Old event.") || strings.Contains(text, "Not an alert.") {
		t.Fatalf("--follow printed old or unselected events:\n%s", text)
	}
	if strings.Index(text, "Cleared in the old log.") > strings.Index(text, "Raised in the new log.") {
		t.Fatalf("the events are out of order:\n%s", text)
	}
}

// The daemon can append and rotate after the history read, before the
// first follow poll. Both the old tail and the new head must print once.
func TestEventsRotationBeforeFirstFollowPoll(t *testing.T) {
	log := filepath.Join(t.TempDir(), "events.jsonl")
	writeEventLog(t, log, [3]string{"alert_raised", "A", "history"})
	follower := &eventLogFollower{path: log}
	defer follower.close()
	history, err := follower.readHistory(0)
	if err != nil || len(history) != 1 {
		t.Fatalf("readHistory: %v %v", history, err)
	}
	writeEventLog(t, log, [3]string{"alert_cleared", "A", "old tail"})
	if err := os.Rename(log, rotatedEventLogPath(log)); err != nil {
		t.Fatal(err)
	}
	writeEventLog(t, log, [3]string{"alert_raised", "B", "new head"})
	events, err := follower.readNewEvents()
	if err != nil || len(events) != 2 || events[0]["description"] != "old tail" || events[1]["description"] != "new head" {
		t.Fatalf("want old tail then new head, got %v (%v)", events, err)
	}
	events, err = follower.readNewEvents()
	if err != nil || len(events) != 0 {
		t.Fatalf("unexpected events on the next poll: %v (%v)", events, err)
	}
}

// The daemon may still be writing the last line of the log when --follow
// starts. --follow prints that event once the daemon has finished the line.
func TestEventsFollowAnEventThatIsBeingWritten(t *testing.T) {
	previousInterval := followPollInterval
	followPollInterval = 10 * time.Millisecond
	t.Cleanup(func() { followPollInterval = previousInterval })
	log := filepath.Join(t.TempDir(), "events.jsonl")
	complete := fmt.Sprintf(`{"occurred_at_unix_seconds": %d, "event_kind": "alert_raised", "description": "Finished later."}`, time.Now().Unix())
	os.WriteFile(log, []byte(complete[:20]), 0o644)
	follower := &eventLogFollower{path: log}
	t.Cleanup(follower.close)
	events, err := follower.readHistory(0)
	if err != nil || len(events) != 0 || string(follower.partialLine) != complete[:20] {
		t.Fatalf("readHistory: %v, partial line %q, error %v", events, follower.partialLine, err)
	}

	output := &synchronizedBuffer{}
	invocation := &invocation{stdout: output, stderr: output}
	stop := make(chan struct{})
	finished := make(chan int)
	go func() {
		finished <- followEvents(invocation, follower, events, eventsOptions{}, stop)
	}()
	t.Cleanup(func() {
		close(stop)
		if code := <-finished; code != exitSuccess {
			t.Errorf("exit code %d:\n%s", code, output.String())
		}
	})
	waitForOutput(t, output, "Waiting for new events")
	os.WriteFile(log, []byte(complete+"\n"), 0o644)
	waitForOutput(t, output, "Finished later.")
}

// --json prints an empty list when the event log does not exist yet.
func TestEventsJSONWithoutAnEventLog(t *testing.T) {
	d := startFakeDaemon(t)
	r := d.run(t, "events", "--json")
	requireSuccess(t, r)
	var document eventsDocument
	if err := json.Unmarshal([]byte(r.stdout), &document); err != nil || document.Events == nil || len(document.Events) != 0 {
		t.Fatalf("want an empty JSON list of events, got %v:\n%s", err, r.stdout)
	}
}

// The kind column is as wide as the longest kind of event.
func TestEventsAlignTheLongestKind(t *testing.T) {
	output := &bytes.Buffer{}
	invocation := &invocation{stdout: output, stderr: output}
	printEvent(invocation, map[string]any{"event_kind": "configuration_reload_failed", "description": "Long."})
	printEvent(invocation, map[string]any{"event_kind": "alert_raised", "description": "Short."})
	lines := strings.Split(strings.TrimSpace(output.String()), "\n")
	if strings.Index(lines[0], "Long.") != strings.Index(lines[1], "Short.") {
		t.Fatalf("the descriptions are not aligned:\n%s", output.String())
	}
}

// fakeServiceManager replaces launchctl and systemctl for one test. The
// service is not loaded until a load command runs. Load and start commands
// start the fake daemon.
type fakeServiceManager struct {
	daemon   *fakeDaemon
	loaded   bool
	commands []string
}

func installFakeServiceManager(t *testing.T, d *fakeDaemon) *fakeServiceManager {
	manager := &fakeServiceManager{daemon: d}
	previousRunner := runServiceCommand
	runServiceCommand = func(command []string) error {
		line := strings.Join(command, " ")
		manager.commands = append(manager.commands, line)
		switch {
		case strings.Contains(line, " print ") || strings.Contains(line, " is-active "):
			if !manager.loaded {
				return errors.New("the service is not loaded")
			}
		case strings.Contains(line, " bootstrap ") || strings.Contains(line, " enable --now ") ||
			strings.Contains(line, " kickstart ") || strings.Contains(line, " start "):
			manager.loaded = true
			d.listen(t)
		case strings.Contains(line, " bootout ") || strings.Contains(line, " disable --now "):
			manager.loaded = false
		}
		return nil
	}
	t.Cleanup(func() { runServiceCommand = previousRunner })
	return manager
}

// retro start asks the service manager to start the daemon when the service
// is installed. retro stop then prints that the service starts the daemon
// again. retro service install stops a daemon that runs outside the
// service.
func TestStartAndStopUseTheInstalledService(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("retro service supports only launchd and systemd")
	}
	d := newFakeDaemon(t, fakeStatus)
	home := d.environment["HOME"]
	writeConfig(t, home, fmt.Sprintf(exampleConfig, 9))
	daemonProgram := filepath.Join(home, "retrospectrumd")
	os.WriteFile(daemonProgram, []byte("#!/bin/sh\nexit 1\n"), 0o755)
	d.environment["RETROSPECTRUMD"] = daemonProgram
	manager := installFakeServiceManager(t, d)
	environment := func(name string) string { return d.environment[name] }
	installation := newServiceInstallation(&invocation{environment: environment}, "", "")
	definition, err := newServiceDefinition(installation, "", environment)
	if err != nil {
		t.Fatal(err)
	}
	os.MkdirAll(filepath.Dir(definition.filePath), 0o755)
	os.WriteFile(definition.filePath, []byte("installed\n"), 0o644)

	r := d.run(t, "start")
	requireSuccess(t, r)
	requireContains(t, r.stdout, definition.managerName+" started retrospectrumd (process 4242) with the service file "+definition.filePath)
	if !manager.loaded {
		t.Fatalf("the service was not started: %q", manager.commands)
	}
	r = d.run(t, "stop")
	requireSuccess(t, r)
	requireContains(t, r.stdout, "retrospectrumd stopped.", definition.managerName+" starts it again at the next login")

	// A daemon that runs outside the service is stopped before the service
	// is installed.
	manager.loaded = false
	d.listen(t)
	r = d.run(t, "service", "install")
	requireSuccess(t, r)
	requireContains(t, r.stdout, "Stopped the standalone daemon so "+definition.managerName+" can start the service.")
	if !slices.Contains(d.requests, "POST /v1/stop") || !manager.loaded {
		t.Fatalf("requests %q, service commands %q", d.requests, manager.commands)
	}

	// retro start does not use the service when --config is given.
	manager.commands = nil
	d.run(t, "start", "--config", filepath.Join(home, ".config", "retrospectrum", "config"))
	if slices.ContainsFunc(manager.commands, func(command string) bool { return strings.Contains(command, "start") }) {
		t.Fatalf("retro start --config used the service: %q", manager.commands)
	}
}

const fakeTestDeliveries = `{"deliveries": [
  {"alert_name": "down", "target_identifier": "Internet.Quad9", "recipient": "notification",
   "recipient_kind": "desktop_notification", "succeeded": true, "error_message": null, "duration_milliseconds": 120},
  {"alert_name": "down", "target_identifier": "Internet.Quad9", "recipient": "|/opt/page-me",
   "recipient_kind": "program", "succeeded": false, "error_message": "the program exited with status 2", "duration_milliseconds": 40}
]}`

func TestAlertsSendTestPrintsEachDelivery(t *testing.T) {
	d := startFakeDaemon(t)
	r := d.run(t, "alerts", "send-test")
	if r.exitCode != exitFailure {
		t.Fatalf("exit code %d, want %d for a failed delivery:\n%s%s", r.exitCode, exitFailure, r.stdout, r.stderr)
	}
	requireContains(t, r.stdout,
		"Sent 1 of 2 test alerts.",
		"notification", "delivered in 0.1 s",
		"problems:", "  |/opt/page-me: the program exited with status 2")
	if got := describeDeliveryChecks([]testDelivery{{RecipientKind: "desktop_notification"}, {RecipientKind: "program"}}); got != "the notifications appeared and the alert programs ran as expected" {
		t.Fatalf("describeDeliveryChecks = %q", got)
	}
	r = d.run(t, "alerts", "send-test", "dwn")
	if r.exitCode != exitFailure || !strings.Contains(r.stderr, `retro: couldn't send test alerts: unknown alert "dwn" (did you mean "down"?)`) {
		t.Fatalf("unknown alert: %+v", r)
	}
}
