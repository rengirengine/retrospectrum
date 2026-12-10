package worker

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"
)

// client sends requests to a Server and reads its responses through
// in-memory pipes, as the daemon does through its Erlang port.
type client struct {
	t        *testing.T
	toServer *io.PipeWriter
	fromSrv  *io.PipeReader
	done     chan error
}

func startServer(t *testing.T) *client {
	t.Helper()
	requestsReader, requestsWriter := io.Pipe()
	responsesReader, responsesWriter := io.Pipe()
	server := NewServer(requestsReader, responsesWriter, io.Discard, "test-version")
	c := &client{t: t, toServer: requestsWriter, fromSrv: responsesReader, done: make(chan error, 1)}
	go func() {
		err := server.Serve(context.Background())
		responsesWriter.Close()
		c.done <- err
	}()
	t.Cleanup(func() { requestsWriter.Close() })
	return c
}

func (c *client) sendRaw(payload []byte) {
	c.t.Helper()
	var length [4]byte
	binary.BigEndian.PutUint32(length[:], uint32(len(payload)))
	if _, err := c.toServer.Write(append(length[:], payload...)); err != nil {
		c.t.Fatal(err)
	}
}

func (c *client) send(id uint64, operation string, arguments any) {
	c.t.Helper()
	payload, _ := json.Marshal(map[string]any{"request_id": id, "operation": operation, "arguments": arguments})
	c.sendRaw(payload)
}

type response struct {
	RequestID uint64          `json:"request_id"`
	Succeeded bool            `json:"succeeded"`
	Result    json.RawMessage `json:"result"`
	Error     *struct {
		Kind    string `json:"kind"`
		Message string `json:"message"`
	} `json:"error"`
}

func (c *client) receive() response {
	c.t.Helper()
	var length [4]byte
	if _, err := io.ReadFull(c.fromSrv, length[:]); err != nil {
		c.t.Fatalf("reading response length: %v", err)
	}
	payload := make([]byte, binary.BigEndian.Uint32(length[:]))
	if _, err := io.ReadFull(c.fromSrv, payload); err != nil {
		c.t.Fatal(err)
	}
	var r response
	if err := json.Unmarshal(payload, &r); err != nil {
		c.t.Fatalf("response is not JSON: %v: %s", err, payload)
	}
	return r
}

func (c *client) call(id uint64, operation string, arguments any, into any) response {
	c.t.Helper()
	c.send(id, operation, arguments)
	r := c.receive()
	if r.RequestID != id {
		c.t.Fatalf("response for request %d, expected %d", r.RequestID, id)
	}
	if into != nil && r.Succeeded {
		if err := json.Unmarshal(r.Result, into); err != nil {
			c.t.Fatalf("result of %s: %v: %s", operation, err, r.Result)
		}
	}
	return r
}

func TestDescribe(t *testing.T) {
	c := startServer(t)
	var d WorkerDescription
	r := c.call(1, "worker.describe", map[string]any{}, &d)
	if !r.Succeeded || d.WorkerVersion != "test-version" || d.OperatingSystem != runtime.GOOS || d.Architecture != runtime.GOARCH {
		t.Fatalf("describe: %+v %+v", r, d)
	}
}

func TestErrorsAreExplicitResponses(t *testing.T) {
	c := startServer(t)
	r := c.call(7, "probe.run_rnd", map[string]any{}, nil)
	if r.Succeeded || r.Error == nil || r.Error.Kind != "unknown_operation" || !strings.Contains(r.Error.Message, `did you mean "probe.run_round"`) {
		t.Fatalf("unknown operation: %+v", r.Error)
	}
	r = c.call(8, "probe.run_round", map[string]any{"probe_name": "ICMP"}, nil)
	if r.Succeeded || r.Error.Kind != "configuration_not_loaded" {
		t.Fatalf("round before configuration.load: %+v", r.Error)
	}
	r = c.call(9, "configuration.load", map[string]any{"configuration_paht": "/x"}, nil)
	if r.Succeeded || r.Error.Kind != "invalid_arguments" || !strings.Contains(r.Error.Message, "configuration_paht") {
		t.Fatalf("misspelled argument: %+v", r.Error)
	}
	c.sendRaw([]byte("{not json"))
	r = c.receive()
	if r.Succeeded || r.Error.Kind != "malformed_request" || r.RequestID != 0 {
		t.Fatalf("malformed frame: %+v", r)
	}
	// The worker continues to serve requests after errors.
	if r := c.call(10, "worker.describe", map[string]any{}, nil); !r.Succeeded {
		t.Fatal("worker stopped serving")
	}
}

func TestOversizedFrameEndsTheSession(t *testing.T) {
	c := startServer(t)
	var length [4]byte
	binary.BigEndian.PutUint32(length[:], MaximumMessageBytes+1)
	c.toServer.Write(length[:])
	select {
	case err := <-c.done:
		if err == nil || !strings.Contains(err.Error(), "larger than") {
			t.Fatalf("Serve returned %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("oversized frame was not rejected")
	}
}

// writeConfig writes a configuration in which TCPPing measures connections
// to a local listener.
func writeConfig(t *testing.T, hostIntervalSeconds string) (path, dataDirectory string) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			conn.Close()
		}
	}()
	port := listener.Addr().(*net.TCPAddr).Port
	dir := t.TempDir()
	dataDirectory = filepath.Join(dir, "data")
	path = filepath.Join(dir, "config")
	config := fmt.Sprintf(`*** General ***
datadir = %s

*** Database ***
step = 60
pings = 3

*** Probes ***
+ TCPPing
hostinterval = %s
timeout = 1

*** Alerts ***
to = notification, |/usr/local/bin/page-me
+ anyloss
type = loss
pattern = >0%%

*** Targets ***
probe = TCPPing
port = %d
alerts = anyloss
+ Local
++ One
host = 127.0.0.1
++ Two
host = 127.0.0.1
alertee = oncall@example.org
`, dataDirectory, hostIntervalSeconds, port)
	os.WriteFile(path, []byte(config), 0o644)
	return path, dataDirectory
}

func TestFullRoundTripThroughTheProtocol(t *testing.T) {
	path, dataDirectory := writeConfig(t, "0.01")
	c := startServer(t)
	var loaded LoadedConfiguration
	r := c.call(1, "configuration.load", map[string]any{"configuration_path": path, "default_data_directory": "/unused"}, &loaded)
	if !r.Succeeded {
		t.Fatalf("configuration.load: %+v", r.Error)
	}
	if len(loaded.Probes) != 1 || loaded.Probes[0].ProbeName != "TCPPing" ||
		loaded.Probes[0].StepSeconds != 60 || loaded.Probes[0].PingsPerRound != 3 || len(loaded.Probes[0].TargetIdentifiers) != 2 {
		t.Fatalf("loaded: %+v", loaded)
	}
	if loaded.Probes[0].MeasuredBefore {
		t.Fatalf("a probe without data files must not count as measured before: %+v", loaded.Probes[0])
	}
	if len(loaded.Alerts) != 1 || loaded.Alerts[0].HistoryRoundsNeeded != 1 || !strings.Contains(loaded.Alerts[0].PatternExplanation, "packet loss above 0%") {
		t.Fatalf("alerts: %+v", loaded.Alerts)
	}
	wantRecipients := []LoadedRecipient{{RecipientKind: "desktop_notification"}, {RecipientKind: "program", ProgramPath: "/usr/local/bin/page-me"}}
	if !reflect.DeepEqual(loaded.Alerts[0].RecipientList, wantRecipients) {
		t.Fatalf("recipients: %+v", loaded.Alerts[0].RecipientList)
	}
	if want := []LoadedRecipient{{RecipientKind: "email", EmailAddress: "oncall@example.org"}}; !reflect.DeepEqual(loaded.Targets[1].AdditionalRecipients, want) ||
		len(loaded.Targets[0].AdditionalRecipients) != 0 || loaded.Targets[0].AdditionalRecipients == nil {
		t.Fatalf("alertee: %+v / %+v (an empty list must be [], not null)", loaded.Targets[0].AdditionalRecipients, loaded.Targets[1].AdditionalRecipients)
	}
	if loaded.Targets[0].TargetIdentifier != "Local.One" || loaded.Targets[0].AlertNames[0] != "anyloss" {
		t.Fatalf("targets: %+v", loaded.Targets)
	}

	var round RoundOutcome
	if r := c.call(2, "probe.run_round", map[string]any{"probe_name": "TCPPing"}, &round); !r.Succeeded {
		t.Fatalf("probe.run_round: %+v", r.Error)
	}
	if len(round.Targets) != 2 || round.Targets[0].PingsSent != 3 || round.Targets[0].PingsLost != 0 ||
		round.Targets[0].MedianRoundTripTimeMilliseconds == nil || len(round.Targets[0].RoundTripTimesSeconds) != 3 {
		t.Fatalf("round: %+v", round)
	}

	record := map[string]any{"probe_name": "TCPPing", "timestamp_unix_seconds": 1_700_000_060, "targets": []map[string]any{
		{"target_identifier": "Local.One", "round_trip_times_seconds": []any{0.001, 0.002, nil}},
		{"target_identifier": "Local.Two", "round_trip_times_seconds": []any{0.003, 0.003, 0.003}},
	}}
	var stored RecordOutcome
	if r := c.call(3, "storage.record_round", record, &stored); !r.Succeeded {
		t.Fatalf("storage.record_round: %+v", r.Error)
	}
	if len(stored.Targets) != 2 || !stored.Targets[0].CreatedNewFile || stored.Targets[0].ErrorMessage != "" || stored.Targets[0].PacketLossPercent != 100.0/3 ||
		stored.Targets[0].DataFilePath != filepath.Join(dataDirectory, "Local", "One.sprrd") {
		t.Fatalf("stored: %+v", stored)
	}
	// After the first stored round, the probe counts as measured before.
	var reloaded LoadedConfiguration
	if r := c.call(7, "configuration.load", map[string]any{"configuration_path": path, "default_data_directory": "/unused"}, &reloaded); !r.Succeeded || !reloaded.Probes[0].MeasuredBefore {
		t.Fatalf("after a stored round, measured_before must be true: %+v %+v", r, reloaded.Probes)
	}
	// When the same timestamp is recorded again, storing fails for each
	// target, although the operation itself succeeds.
	if r := c.call(4, "storage.record_round", record, &stored); !r.Succeeded || stored.Targets[1].ErrorMessage == "" {
		t.Fatalf("repeated timestamp: %+v %+v", r, stored)
	}

	var evaluated AlertEvaluations
	evaluate := map[string]any{"evaluations": []map[string]any{
		{"alert_name": "anyloss", "values": []any{0, 0, 33.3}, "complete_since_start": false},
		{"alert_name": "anyloss", "values": []any{33.3, nil}, "complete_since_start": false},
		{"alert_name": "anyloss", "values": []any{}, "complete_since_start": false, "earlier_rounds_unknown": true},
	}}
	if r := c.call(5, "alerts.evaluate", evaluate, &evaluated); !r.Succeeded {
		t.Fatalf("alerts.evaluate: %+v", r.Error)
	}
	if !evaluated.Evaluations[0].PatternMatches || evaluated.Evaluations[1].PatternMatches {
		t.Fatalf("evaluations: %+v", evaluated)
	}
	// The empty history after a gap could match with the unknown earlier
	// rounds, while the history [33.3, null] cannot match, whatever the
	// earlier rounds were.
	if !evaluated.Evaluations[0].PatternCouldMatchWithEarlierRounds || evaluated.Evaluations[1].PatternCouldMatchWithEarlierRounds ||
		evaluated.Evaluations[2].PatternMatches || !evaluated.Evaluations[2].PatternCouldMatchWithEarlierRounds {
		t.Fatalf("evaluations with earlier rounds: %+v", evaluated)
	}
	if r := c.call(6, "alerts.evaluate", map[string]any{"evaluations": []map[string]any{{"alert_name": "nope", "values": []any{}}}}, nil); r.Succeeded || r.Error.Kind != "invalid_arguments" {
		t.Fatalf("unknown alert: %+v", r)
	}
}

func TestRequestsRunConcurrently(t *testing.T) {
	// With 3 pings 0.2 s apart, a round takes more than 0.4 s.
	path, _ := writeConfig(t, "0.2")
	c := startServer(t)
	if r := c.call(1, "configuration.load", map[string]any{"configuration_path": path}, nil); !r.Succeeded {
		t.Fatal(r.Error)
	}
	c.send(2, "probe.run_round", map[string]any{"probe_name": "TCPPing"})
	c.send(3, "worker.describe", map[string]any{})
	first, second := c.receive(), c.receive()
	if first.RequestID != 3 || second.RequestID != 2 || !second.Succeeded {
		t.Fatalf("responses in order %d, %d; the quick describe must overtake the slow round", first.RequestID, second.RequestID)
	}
}

// A round that the probe cannot measure fails with round_failed. In this
// test, the fping program disappears after the configuration is loaded.
func TestRoundsThatCannotBeMeasuredFailWithRoundFailed(t *testing.T) {
	directory := t.TempDir()
	fping := filepath.Join(directory, "fping")
	os.WriteFile(fping, []byte("#!/bin/sh\n"), 0o755)
	path := filepath.Join(directory, "config")
	os.WriteFile(path, []byte(fmt.Sprintf("*** Probes ***\n+ FPing\nbinary = %s\n*** Targets ***\nprobe = FPing\n+ A\nhost = 127.0.0.1\n", fping)), 0o644)
	c := startServer(t)
	if r := c.call(1, "configuration.load", map[string]any{"configuration_path": path, "default_data_directory": directory}, nil); !r.Succeeded {
		t.Fatalf("configuration.load: %+v", r.Error)
	}
	os.Remove(fping)
	r := c.call(2, "probe.run_round", map[string]any{"probe_name": "FPing"}, nil)
	if r.Succeeded || r.Error.Kind != "round_failed" || !strings.Contains(r.Error.Message, "not an executable file") {
		t.Fatalf("probe.run_round: %+v %+v", r, r.Error)
	}
}
