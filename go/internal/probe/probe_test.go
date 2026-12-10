package probe

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"retrospectrum/internal/icmp"
)

func run(t *testing.T, request RoundRequest) RoundResult {
	t.Helper()
	result, err := RunRound(context.Background(), request)
	if err != nil {
		t.Fatalf("RunRound: %v", err)
	}
	if len(result.Targets) != len(request.Targets) {
		t.Fatalf("%d results for %d targets", len(result.Targets), len(request.Targets))
	}
	return result
}

func countValid(rtts []float64) int {
	n := 0
	for _, v := range rtts {
		if !math.IsNaN(v) {
			n++
		}
	}
	return n
}

func requireAllValid(t *testing.T, r TargetRoundResult, maximumSeconds float64) {
	t.Helper()
	for i, v := range r.RoundTripTimesSeconds {
		if math.IsNaN(v) || v <= 0 || v > maximumSeconds {
			t.Fatalf("target %s ping %d: %v (all: %v, error %q)", r.TargetIdentifier, i, v, r.RoundTripTimesSeconds, r.ErrorMessage)
		}
	}
}

func requireAllLost(t *testing.T, r TargetRoundResult) {
	t.Helper()
	if n := countValid(r.RoundTripTimesSeconds); n != 0 {
		t.Fatalf("target %s: %d pings answered, want none: %v", r.TargetIdentifier, n, r.RoundTripTimesSeconds)
	}
}

// ---------------------------------------------------------------- framework

func TestUnknownProbeTypeSuggestsTheIntendedOne(t *testing.T) {
	_, err := RunRound(context.Background(), RoundRequest{ProbeType: "ICPM", PingsPerTarget: 1, Targets: []Target{{Identifier: "a", Host: "x"}}})
	if err == nil || !strings.Contains(err.Error(), `did you mean "ICMP"`) {
		t.Fatalf("err = %v", err)
	}
}

func TestSettingErrorsNameTheSetting(t *testing.T) {
	targets := []Target{{Identifier: "a", Host: "127.0.0.1"}}
	for _, c := range []struct {
		probe    string
		settings Settings
		target   Settings
		want     string
	}{
		{"ICMP", Settings{"tiemout": "1"}, nil, `setting "tiemout" does not exist for ICMP probes (did you mean "timeout"?)`},
		{"ICMP", Settings{"timeout": "soon"}, nil, `timeout = "soon": expected a number of seconds`},
		{"ICMP", Settings{"packetsize": "70000"}, nil, "packetsize = 70000: must be between"},
		{"ICMP", nil, Settings{"port": "80"}, `setting "port" does not exist for ICMP probes`},
		{"ICMP", Settings{"socket": "magic"}, nil, "unknown socket kind"},
		{"TCPPing", nil, Settings{"port": "http"}, `port = "http": expected a whole number`},
		{"DNS", Settings{"protocol": "quic"}, nil, "protocol"},
		{"DNS", nil, Settings{"lookup": "bad..name"}, "lookup"},
		{"Curl", Settings{"urlformat": "ftp://%host%/"}, nil, "urlformat"},
		{"Curl", nil, Settings{"insecure_ssl": "maybe"}, "insecure_ssl"},
		{"FPing", Settings{"binary": "/nonexistent/fping"}, nil, "/nonexistent/fping"},
	} {
		tt := append([]Target(nil), targets...)
		tt[0].Settings = c.target
		err := ValidateSettings(c.probe, c.settings, tt)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s %v %v: err = %v, want it to contain %q", c.probe, c.settings, c.target, err, c.want)
		}
	}
}

func TestUnknownSettingsAreReportedInAlphabeticalOrder(t *testing.T) {
	for attempt := 0; attempt < 20; attempt++ {
		err := ValidateSettings("ICMP", Settings{"zeta": "1", "alpha": "1"}, nil)
		if err == nil || !strings.Contains(err.Error(), `setting "alpha" does not exist for ICMP probes`) {
			t.Fatalf("attempt %d: err = %v, want it to be about alpha", attempt, err)
		}
	}
}

func TestTCPPingChecksItsProbeSectionLikeDNSAndCurl(t *testing.T) {
	for _, probeType := range []string{"TCPPing", "DNS", "Curl"} {
		err := ValidateSettings(probeType, Settings{"timeout": "soon"}, nil)
		if err == nil {
			t.Errorf("%s without targets: an invalid timeout in the probe section is accepted", probeType)
		}
		err = ValidateSettings(probeType, Settings{"timeout": "soon"}, []Target{{Identifier: "a", Host: "127.0.0.1"}})
		var settingError *SettingError
		if !errors.As(err, &settingError) || settingError.TargetIdentifier != "" {
			t.Errorf("%s: err = %#v, want a setting error about the probe section, not about target a", probeType, err)
		}
	}
}

func TestRoundRequestValidation(t *testing.T) {
	for _, c := range []struct {
		request RoundRequest
		want    string
	}{
		{RoundRequest{ProbeType: "TCPPing", PingsPerTarget: 0, Targets: []Target{{Identifier: "a", Host: "x"}}}, "between 1 and 1000"},
		{RoundRequest{ProbeType: "TCPPing", PingsPerTarget: 1, Targets: []Target{{Identifier: "a", Host: "x"}, {Identifier: "a", Host: "y"}}}, "appears twice"},
		{RoundRequest{ProbeType: "TCPPing", PingsPerTarget: 1, Targets: []Target{{Identifier: "a", Host: " "}}}, "does not have a host"},
		{RoundRequest{ProbeType: "TCPPing", PingsPerTarget: 1, Targets: []Target{{Identifier: "", Host: "x"}}}, "empty identifier"},
	} {
		_, err := RunRound(context.Background(), c.request)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("err = %v, want %q", err, c.want)
		}
	}
}

func TestEveryProbeTypeIsDocumented(t *testing.T) {
	for _, want := range []string{"Curl", "DNS", "FPing", "FPing6", "ICMP", "ICMPv6", "TCPPing"} {
		d, err := DescribeType(want)
		if err != nil {
			t.Fatalf("%s: %v", want, err)
		}
		if d.Summary == "" || len(d.Settings) == 0 {
			t.Fatalf("%s is undocumented: %+v", want, d)
		}
		for _, s := range d.Settings {
			if s.Name == "" || s.Meaning == "" {
				t.Fatalf("%s: undocumented setting %+v", want, s)
			}
		}
	}
}

// ---------------------------------------------------------------- ICMP

func skipWithoutICMP(t *testing.T) {
	t.Helper()
	s, err := icmp.Listen(icmp.ListenOptions{IPVersion: 4})
	if err != nil {
		t.Skipf("no ICMP socket on this machine: %v", err)
	}
	s.Close()
}

func TestICMPLoopbackRound(t *testing.T) {
	skipWithoutICMP(t)
	result := run(t, RoundRequest{
		ProbeType: "ICMP", PingsPerTarget: 5,
		ProbeSettings: Settings{"hostinterval": "0.05", "timeout": "1"},
		// Both hosts resolve to 127.0.0.1, but the replies to the pings of each
		// target must still be counted for that target.
		Targets: []Target{{Identifier: "Local.One", Host: "127.0.0.1"}, {Identifier: "Local.Two", Host: "localhost"}},
	})
	for _, r := range result.Targets {
		requireAllValid(t, r, 0.2)
		if r.ProbedAddress != "127.0.0.1" {
			t.Fatalf("%s probed %q", r.TargetIdentifier, r.ProbedAddress)
		}
	}
	if !strings.Contains(strings.Join(result.Notes, " "), "socket") {
		t.Fatalf("notes do not say which socket was used: %v", result.Notes)
	}
	if took := result.FinishedAt.Sub(result.StartedAt); took < 4*50*time.Millisecond || took > 3*time.Second {
		t.Fatalf("5 pings 50ms apart took %v", took)
	}
}

func TestICMPMixedReachability(t *testing.T) {
	skipWithoutICMP(t)
	result := run(t, RoundRequest{
		ProbeType: "ICMP", PingsPerTarget: 3,
		ProbeSettings: Settings{"hostinterval": "0.1", "timeout": "0.3"},
		Targets: []Target{
			{Identifier: "Up", Host: "127.0.0.1"},
			{Identifier: "Blackhole", Host: "192.0.2.1"}, // TEST-NET-1, never answers
			{Identifier: "Unresolvable", Host: "no-such-host.invalid"},
		},
	})
	requireAllValid(t, result.Targets[0], 0.2)
	if environmentAnswersEveryAddress() {
		t.Log("this machine's network answers ICMP for every address (sandbox); the timeout path for 192.0.2.1 is not exercised here")
	} else {
		requireAllLost(t, result.Targets[1])
	}
	requireAllLost(t, result.Targets[2])
	if !strings.Contains(result.Targets[2].ErrorMessage, "resolve") {
		t.Fatalf("unresolvable target error: %q", result.Targets[2].ErrorMessage)
	}
	// Only the round itself is timed, without environmentAnswersEveryAddress,
	// which opens and closes a second socket. On a machine whose default
	// route is a VPN tunnel, closing an ICMP socket that sent to an
	// unreachable address takes about a second.
	roundDuration := result.FinishedAt.Sub(result.StartedAt)
	if roundDuration > 3*time.Second {
		t.Fatalf("round with timeouts of 0.3s took %v", roundDuration)
	}
}

// environmentAnswersEveryAddress returns true if a reply arrives for an
// echo request to 192.0.2.1. Because that address is in TEST-NET-1, which
// is reserved for documentation, only sandboxes that fake echo replies
// answer it.
func environmentAnswersEveryAddress() bool {
	socket, err := icmp.Listen(icmp.ListenOptions{IPVersion: 4})
	if err != nil {
		return false
	}
	defer socket.Close()
	if socket.SendEchoRequest(net.IPv4(192, 0, 2, 1), 4242, []byte("is-anyone-there")) != nil {
		return false
	}
	deadline := time.Now().Add(500 * time.Millisecond)
	for {
		reply, err := socket.ReceiveEchoReply(make([]byte, 1500), deadline)
		if err != nil {
			return false
		}
		if reply.SequenceNumber == 4242 {
			return true
		}
	}
}

func TestICMPConcurrentRoundsDoNotMixReplies(t *testing.T) {
	skipWithoutICMP(t)
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			r := run(t, RoundRequest{ProbeType: "ICMP", PingsPerTarget: 10,
				ProbeSettings: Settings{"hostinterval": "0.02", "mininterval": "0.001", "timeout": "1"},
				Targets:       []Target{{Identifier: fmt.Sprint("t", i), Host: "127.0.0.1"}}})
			requireAllValid(t, r.Targets[0], 0.5)
		}(i)
	}
	wg.Wait()
}

func TestICMPLargePacketAndTypeOfService(t *testing.T) {
	skipWithoutICMP(t)
	r := run(t, RoundRequest{ProbeType: "ICMP", PingsPerTarget: 2,
		ProbeSettings: Settings{"packetsize": "1400", "tos": "16", "hostinterval": "0.05"},
		Targets:       []Target{{Identifier: "big", Host: "127.0.0.1"}}})
	requireAllValid(t, r.Targets[0], 0.5)
}

func TestICMPCancellationStopsTheRound(t *testing.T) {
	skipWithoutICMP(t)
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	started := time.Now()
	result, err := RunRound(ctx, RoundRequest{ProbeType: "ICMP", PingsPerTarget: 20,
		ProbeSettings: Settings{"hostinterval": "0.1"}, Targets: []Target{{Identifier: "x", Host: "127.0.0.1"}}})
	if err != nil {
		t.Fatal(err)
	}
	if took := time.Since(started); took > time.Second {
		t.Fatalf("cancelled round took %v", took)
	}
	if n := countValid(result.Targets[0].RoundTripTimesSeconds); n == 0 || n == 20 {
		t.Fatalf("%d of 20 pings answered after cancellation", n)
	}
}

// ---------------------------------------------------------------- FPing (fake binary)

const fakeFPing = `#!/bin/sh
printf '%s\n' "$@" > "$0.arguments"
cat "$0.stderr" >&2
[ -f "$0.sleep" ] && sleep "$(cat "$0.sleep")"
exit 1
`

func installFakeFPing(t *testing.T, stderr string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "fping")
	if err := os.WriteFile(path, []byte(fakeFPing), 0o755); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(path+".stderr", []byte(stderr), 0o644)
	return path
}

func TestFPingInvocationAndOutputParsing(t *testing.T) {
	fping := installFakeFPing(t, strings.Join([]string{
		"ICMP Host Unreachable from 10.0.0.1 for ICMP Echo sent to lossy.example",
		"good.example : 10.10 12.30 11.00",
		"lossy.example : 20.00 - 22.50",
		"down.example : - - -",
		"broken.example: Name or service not known",
		"",
	}, "\n"))
	result := run(t, RoundRequest{
		ProbeType: "FPing", PingsPerTarget: 3,
		ProbeSettings: Settings{"binary": fping, "packetsize": "100", "timeout": "1.5", "mininterval": "0.02", "hostinterval": "1", "sourceaddress": "10.9.8.7", "tos": "32"},
		Targets: []Target{
			{Identifier: "A", Host: "good.example"},
			{Identifier: "B", Host: "lossy.example"},
			{Identifier: "C", Host: "down.example"},
			{Identifier: "D", Host: "broken.example"},
			{Identifier: "E", Host: "good.example"}, // shares a host with A
		},
	})
	arguments, _ := os.ReadFile(fping + ".arguments")
	want := "-C\n3\n-q\n-B1\n-r1\n-i20\n-p1000\n-b100\n-t1500\n-S10.9.8.7\n-O32\ngood.example\nlossy.example\ndown.example\nbroken.example\n"
	if string(arguments) != want {
		t.Fatalf("fping arguments:\n%s\nwant:\n%s", arguments, want)
	}
	expect := func(i int, values ...float64) {
		t.Helper()
		got := result.Targets[i].RoundTripTimesSeconds
		for k, v := range values {
			if math.IsNaN(v) != math.IsNaN(got[k]) || (!math.IsNaN(v) && math.Abs(got[k]-v) > 1e-12) {
				t.Fatalf("target %d: %v, want %v", i, got, values)
			}
		}
	}
	nan := math.NaN()
	expect(0, 0.0101, 0.0123, 0.011)
	expect(1, 0.020, nan, 0.0225)
	expect(2, nan, nan, nan)
	expect(3, nan, nan, nan)
	expect(4, 0.0101, 0.0123, 0.011)
	if !strings.Contains(result.Targets[3].ErrorMessage, "Name or service not known") {
		t.Fatalf("fping's complaint about broken.example was not passed on: %q", result.Targets[3].ErrorMessage)
	}
}

func TestFPingBlazeModeDropsTheFirstPing(t *testing.T) {
	fping := installFakeFPing(t, "h.example : 99.00 1.00 2.00\n")
	result := run(t, RoundRequest{ProbeType: "FPing", PingsPerTarget: 2,
		ProbeSettings: Settings{"binary": fping, "blazemode": "yes"},
		Targets:       []Target{{Identifier: "H", Host: "h.example"}}})
	arguments, _ := os.ReadFile(fping + ".arguments")
	if !strings.HasPrefix(string(arguments), "-C\n3\n") {
		t.Fatalf("blaze mode must ask fping for one extra ping: %q", arguments)
	}
	if got := result.Targets[0].RoundTripTimesSeconds; got[0] != 0.001 || got[1] != 0.002 {
		t.Fatalf("got %v", got)
	}
}

func TestFPingThatHangsIsKilled(t *testing.T) {
	fping := installFakeFPing(t, "")
	os.WriteFile(fping+".sleep", []byte("30"), 0o644)
	started := time.Now()
	result := run(t, RoundRequest{ProbeType: "FPing", PingsPerTarget: 1,
		ProbeSettings: Settings{"binary": fping, "timeout": "0.2", "hostinterval": "0.1"},
		Targets:       []Target{{Identifier: "H", Host: "h.example"}}})
	if took := time.Since(started); took > 15*time.Second {
		t.Fatalf("hanging fping held the round for %v", took)
	}
	requireAllLost(t, result.Targets[0])
	if !strings.Contains(result.Targets[0].ErrorMessage, "killed") {
		t.Fatalf("error %q does not say fping was killed", result.Targets[0].ErrorMessage)
	}
}

// ---------------------------------------------------------------- TCPPing

func TestTCPPingOpenAndClosedPorts(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	go func() {
		for {
			c, err := listener.Accept()
			if err != nil {
				return
			}
			c.Close()
		}
	}()
	openPort := listener.Addr().(*net.TCPAddr).Port
	closed, _ := net.Listen("tcp", "127.0.0.1:0")
	closedPort := closed.Addr().(*net.TCPAddr).Port
	closed.Close()

	result := run(t, RoundRequest{ProbeType: "TCPPing", PingsPerTarget: 4,
		ProbeSettings: Settings{"hostinterval": "0.01", "timeout": "1"},
		Targets: []Target{
			{Identifier: "Open", Host: "127.0.0.1", Settings: Settings{"port": fmt.Sprint(openPort)}},
			{Identifier: "Closed", Host: "127.0.0.1", Settings: Settings{"port": fmt.Sprint(closedPort)}},
		}})
	requireAllValid(t, result.Targets[0], 0.5)
	if want := fmt.Sprintf("127.0.0.1:%d", openPort); result.Targets[0].ProbedAddress != want {
		t.Fatalf("probed %q, want %q", result.Targets[0].ProbedAddress, want)
	}
	requireAllLost(t, result.Targets[1])
	if !strings.Contains(result.Targets[1].ErrorMessage, "refused") {
		t.Fatalf("closed port error: %q", result.Targets[1].ErrorMessage)
	}
}

// ---------------------------------------------------------------- DNS

// fakeDNSServer answers queries according to behave, which may return
// several datagrams (to test mismatched IDs) and a delay.
type fakeDNSServer struct {
	conn    net.PacketConn
	queries chan []byte
}

func startFakeDNSServer(t *testing.T, behave func(query []byte, n int) (replies [][]byte, delay time.Duration)) *fakeDNSServer {
	t.Helper()
	conn, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := &fakeDNSServer{conn: conn, queries: make(chan []byte, 100)}
	go func() {
		buf := make([]byte, 1500)
		for n := 0; ; n++ {
			size, from, err := conn.ReadFrom(buf)
			if err != nil {
				return
			}
			query := append([]byte(nil), buf[:size]...)
			s.queries <- query
			replies, delay := behave(query, n)
			go func() {
				time.Sleep(delay)
				for _, r := range replies {
					conn.WriteTo(r, from)
				}
			}()
		}
	}()
	t.Cleanup(func() { conn.Close() })
	return s
}

func (s *fakeDNSServer) port() string { return fmt.Sprint(s.conn.LocalAddr().(*net.UDPAddr).Port) }

// answer builds a response to query with the given rcode and id.
func answer(query []byte, id uint16, rcode byte) []byte {
	r := append([]byte(nil), query...)
	binary.BigEndian.PutUint16(r[0:], id)
	r[2] |= 0x80 // QR
	r[3] = (r[3] &^ 0x0f) | rcode
	return r
}

func TestDNSQueryEncoding(t *testing.T) {
	q, err := encodeDNSQuery(0x1234, "www.example.org.", dnsTypeA)
	if err != nil {
		t.Fatal(err)
	}
	want := []byte{0x12, 0x34, 0x01, 0x00, 0, 1, 0, 0, 0, 0, 0, 0,
		3, 'w', 'w', 'w', 7, 'e', 'x', 'a', 'm', 'p', 'l', 'e', 3, 'o', 'r', 'g', 0, 0, 1, 0, 1}
	if string(q) != string(want) {
		t.Fatalf("query % x\nwant  % x", q, want)
	}
	if root, _ := encodeDNSQuery(1, ".", dnsTypeNS); len(root) != 12+1+4 {
		t.Fatalf("root query length %d", len(root))
	}
	for _, bad := range []string{"a..b", strings.Repeat("x", 64) + ".com", strings.Repeat("abcdefghi.", 26) + "com", ""} {
		if _, err := encodeDNSQuery(1, bad, dnsTypeA); err == nil {
			t.Fatalf("invalid name %q accepted", bad)
		}
	}
}

func TestDNSAnswersMismatchedIDsAndRcodes(t *testing.T) {
	server := startFakeDNSServer(t, func(q []byte, n int) ([][]byte, time.Duration) {
		id := binary.BigEndian.Uint16(q)
		switch {
		case strings.Contains(string(q), "nxdomain"):
			return [][]byte{answer(q, id, 3)}, 0
		case strings.Contains(string(q), "spoof"):
			// The reply with the wrong ID is sent first and must be ignored.
			return [][]byte{answer(q, id+1, 0), answer(q, id, 0)}, 30 * time.Millisecond
		case strings.Contains(string(q), "silent"):
			return nil, 0
		}
		return [][]byte{answer(q, id, 0)}, 0
	})
	base := Settings{"port": server.port(), "hostinterval": "0.01", "timeout": "0.4"}
	result := run(t, RoundRequest{ProbeType: "DNS", PingsPerTarget: 3, ProbeSettings: base,
		Targets: []Target{
			{Identifier: "Ok", Host: "127.0.0.1", Settings: Settings{"lookup": "ok.example"}},
			{Identifier: "Spoof", Host: "127.0.0.1", Settings: Settings{"lookup": "spoof.example"}},
			{Identifier: "NX", Host: "127.0.0.1", Settings: Settings{"lookup": "nxdomain.example"}},
			{Identifier: "NXStrict", Host: "127.0.0.1", Settings: Settings{"lookup": "nxdomain.example", "require_noerror": "yes"}},
			{Identifier: "Silent", Host: "127.0.0.1", Settings: Settings{"lookup": "silent.example"}},
		}})
	requireAllValid(t, result.Targets[0], 0.3)
	requireAllValid(t, result.Targets[1], 0.3)
	for _, v := range result.Targets[1].RoundTripTimesSeconds {
		if v < 0.025 {
			t.Fatalf("spoofed reply was accepted: rtt %v < 30ms delay", v)
		}
	}
	requireAllValid(t, result.Targets[2], 0.3)
	requireAllLost(t, result.Targets[3])
	if !strings.Contains(result.Targets[3].ErrorMessage, "NXDOMAIN") {
		t.Fatalf("require_noerror error: %q", result.Targets[3].ErrorMessage)
	}
	requireAllLost(t, result.Targets[4])
}

func TestDNSOverTCP(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	go func() {
		for {
			c, err := listener.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				var length [2]byte
				if _, err := c.Read(length[:]); err != nil {
					return
				}
				q := make([]byte, binary.BigEndian.Uint16(length[:]))
				if _, err := c.Read(q); err != nil {
					return
				}
				r := answer(q, binary.BigEndian.Uint16(q), 0)
				c.Write(append([]byte{byte(len(r) >> 8), byte(len(r))}, r...))
			}(c)
		}
	}()
	port := fmt.Sprint(listener.Addr().(*net.TCPAddr).Port)
	result := run(t, RoundRequest{ProbeType: "DNS", PingsPerTarget: 2,
		ProbeSettings: Settings{"protocol": "tcp", "port": port, "hostinterval": "0.01"},
		Targets:       []Target{{Identifier: "T", Host: "127.0.0.1", Settings: Settings{"lookup": "example.org"}}}})
	requireAllValid(t, result.Targets[0], 0.5)
}

// ---------------------------------------------------------------- Curl / HTTP

func TestHTTPMeasuresTheWholeResponse(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/slow-body":
			w.Write([]byte("first half "))
			w.(http.Flusher).Flush()
			time.Sleep(60 * time.Millisecond)
			w.Write([]byte("hello world"))
		case "/redirect":
			http.Redirect(w, r, "/slow-body", http.StatusFound)
		case "/hang":
			time.Sleep(2 * time.Second)
		default:
			w.Write([]byte("hello"))
		}
	}))
	defer server.Close()
	host := strings.TrimPrefix(server.URL, "http://")
	result := run(t, RoundRequest{ProbeType: "Curl", PingsPerTarget: 2,
		ProbeSettings: Settings{"hostinterval": "0.01", "timeout": "1"},
		Targets: []Target{
			{Identifier: "Body", Host: host, Settings: Settings{"urlformat": "http://%host%/slow-body", "expect": "hello world"}},
			{Identifier: "Missing", Host: host, Settings: Settings{"expect": "goodbye"}},
			{Identifier: "Hang", Host: host, Settings: Settings{"urlformat": "http://%host%/hang", "timeout": "0.2"}},
			{Identifier: "NoFollow", Host: host, Settings: Settings{"urlformat": "http://%host%/redirect", "expect": "hello world"}},
			{Identifier: "Follow", Host: host, Settings: Settings{"urlformat": "http://%host%/redirect", "expect": "hello world", "follow_redirects": "yes"}},
		}})
	requireAllValid(t, result.Targets[0], 0.9)
	for _, v := range result.Targets[0].RoundTripTimesSeconds {
		if v < 0.055 {
			t.Fatalf("measured %v, but the body takes 60ms to arrive", v)
		}
	}
	if result.Targets[0].ProbedAddress != server.URL+"/slow-body" {
		t.Fatalf("probed %q", result.Targets[0].ProbedAddress)
	}
	requireAllLost(t, result.Targets[1])
	if !strings.Contains(result.Targets[1].ErrorMessage, "goodbye") {
		t.Fatalf("expect error: %q", result.Targets[1].ErrorMessage)
	}
	requireAllLost(t, result.Targets[2])
	requireAllLost(t, result.Targets[3])
	requireAllValid(t, result.Targets[4], 0.9)
}

func TestHTTPSCertificateChecking(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("secure")) }))
	defer server.Close()
	host := strings.TrimPrefix(server.URL, "https://")
	result := run(t, RoundRequest{ProbeType: "Curl", PingsPerTarget: 1,
		ProbeSettings: Settings{"urlformat": "https://%host%/", "timeout": "1"},
		Targets: []Target{
			{Identifier: "Strict", Host: host},
			{Identifier: "Insecure", Host: host, Settings: Settings{"insecure_ssl": "yes"}},
		}})
	requireAllLost(t, result.Targets[0])
	if !strings.Contains(result.Targets[0].ErrorMessage, "certificate") {
		t.Fatalf("TLS error not explained: %q", result.Targets[0].ErrorMessage)
	}
	requireAllValid(t, result.Targets[1], 0.9)
}

// ---------------------------------------------------------------- the gateway

func TestGatewayFromTheRoutingTableOfLinux(t *testing.T) {
	// The addresses are in the byte order of a little-endian computer, as
	// on all platforms for which retrospectrum is built.
	table := strings.Join([]string{
		"Iface\tDestination\tGateway \tFlags\tRefCnt\tUse\tMetric\tMask\t\tMTU\tWindow\tIRTT",
		"tun0\t00000000\t00000000\t0001\t0\t0\t50\t00000000\t0\t0\t0",
		"wlan0\t00000000\t0102A8C0\t0003\t0\t0\t600\t00000000\t0\t0\t0",
		"eth0\t00000000\t010010AC\t0003\t0\t0\t100\t00000000\t0\t0\t0",
		"eth0\t000010AC\t00000000\t0001\t0\t0\t100\t0000FFFF\t0\t0\t0",
		"",
	}, "\n")
	if got := gatewayFromProcNetRoute(table); !got.Equal(net.IPv4(172, 16, 0, 1)) {
		t.Fatalf("got %v, want 172.16.0.1, the gateway of the default route with the lowest metric", got)
	}
	if got := gatewayFromProcNetRoute(strings.Join(strings.Split(table, "\n")[:2], "\n")); got != nil {
		t.Fatalf("got %v from a table whose only default route has no gateway", got)
	}
}

func TestGatewayFromTheNetstatOfMacOSAndTheBSDs(t *testing.T) {
	// This is the routing table of a Mac whose VPN has added a default
	// route into its tunnel, in front of the default route of the Wi-Fi.
	macOSWithVPN := strings.Join([]string{
		"Routing tables",
		"",
		"Internet:",
		"Destination        Gateway            Flags               Netif Expire",
		"default            link#23            UCSg                utun4",
		"default            192.168.1.1        UGScIg                en0",
		"10.2.0.1/32        link#23            UCS                 utun4",
		"127                127.0.0.1          UCS                   lo0",
		"",
	}, "\n")
	if got := gatewayFromNetstatRoutes(macOSWithVPN); !got.Equal(net.IPv4(192, 168, 1, 1)) {
		t.Fatalf("got %v, want 192.168.1.1, the router of the Wi-Fi behind the VPN", got)
	}
	openBSD := strings.Join([]string{
		"Routing tables",
		"",
		"Internet:",
		"Destination        Gateway            Flags   Refs      Use   Mtu  Prio Iface",
		"default            10.0.2.2           UGS        5      151     -     8 em0",
		"10.0.2/24          10.0.2.15          UCn        1        0     -     4 em0",
		"",
	}, "\n")
	if got := gatewayFromNetstatRoutes(openBSD); !got.Equal(net.IPv4(10, 0, 2, 2)) {
		t.Fatalf("got %v, want 10.0.2.2", got)
	}
	withoutNetwork := "Routing tables\n\nInternet:\nDestination        Gateway            Flags               Netif Expire\n" +
		"127.0.0.1          127.0.0.1          UH                    lo0\n"
	if got := gatewayFromNetstatRoutes(withoutNetwork); got != nil {
		t.Fatalf("got %v from a table without a default route", got)
	}
}

// Only the IPv4 gateway is determined. Configurations with _gateway on an
// IPv6 probe are rejected when they are loaded, with an error about the
// target, instead of failing in every round.
func TestGatewayHostOnAnIPv6ProbeIsASettingError(t *testing.T) {
	gatewayTarget := []Target{{Identifier: "Local.Gateway", Host: GatewayHost}}
	for _, probeType := range []string{"ICMPv6", "FPing6"} {
		probeSettings := Settings{}
		if probeType == "FPing6" {
			probeSettings["binary"] = installFakeFPing(t, "")
		}
		err := ValidateSettings(probeType, probeSettings, gatewayTarget)
		var settingError *SettingError
		if !errors.As(err, &settingError) || settingError.SettingName != "host" || settingError.TargetIdentifier != "Local.Gateway" {
			t.Fatalf("%s with host %s: %v, want an error about the host of Local.Gateway", probeType, GatewayHost, err)
		}
		if !strings.Contains(err.Error(), "only for IPv4") {
			t.Fatalf("%s with host %s: %v", probeType, GatewayHost, err)
		}
	}
	if err := ValidateSettings("ICMP", Settings{}, gatewayTarget); err != nil {
		t.Fatalf("ICMP with host %s: %v", GatewayHost, err)
	}
}

func TestGatewayHostOnThisComputer(t *testing.T) {
	_, err := resolveHost(context.Background(), GatewayHost, 6)
	if err == nil || !strings.Contains(err.Error(), "only for IPv4") {
		t.Fatalf("an IPv6 lookup of %s: %v", GatewayHost, err)
	}
	address, err := resolveHost(context.Background(), GatewayHost, 4)
	if err != nil && strings.Contains(err.Error(), "does not have a default gateway") {
		t.Skipf("this computer is not connected to a network: %v", err)
	}
	if err != nil || address.To4() == nil {
		t.Fatalf("%s is %v, %v", GatewayHost, address, err)
	}
}

func TestFPingGetsTheAddressOfTheGateway(t *testing.T) {
	fping := installFakeFPing(t, "")
	run(t, RoundRequest{ProbeType: "FPing", PingsPerTarget: 1,
		ProbeSettings: Settings{"binary": fping},
		Targets:       []Target{{Identifier: "Gateway", Host: GatewayHost}}})
	arguments, _ := os.ReadFile(fping + ".arguments")
	if strings.Contains(string(arguments), GatewayHost) {
		t.Fatalf("fping cannot look up %s itself, but got it in its arguments:\n%s", GatewayHost, arguments)
	}
}

func TestHTTPURLFormatBracketsIPv6Hosts(t *testing.T) {
	if got := expandURLFormat("http://%host%:8080/x", "2001:db8::1"); got != "http://[2001:db8::1]:8080/x" {
		t.Fatalf("got %q", got)
	}
	if got := expandURLFormat("https://%host%/", "example.org"); got != "https://example.org/" {
		t.Fatalf("got %q", got)
	}
}
