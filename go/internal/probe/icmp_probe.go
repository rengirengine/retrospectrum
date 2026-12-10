package probe

// ICMP and ICMPv6 send echo requests without an external program, in the
// same order and at the same intervals as fping -C.

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"os"
	"sync"
	"time"

	"retrospectrum/internal/icmp"
)

// maximumEchoRequestsPerRound is the largest number of echo requests in one
// round. Replies are matched to their requests by a 16-bit sequence
// number. Therefore, the limit is below 65536 by a safety margin.
const maximumEchoRequestsPerRound = 60000

// icmpProbeType returns the native ICMP probe type of one IP version. The
// type is ICMP for IPv4 and ICMPv6 for IPv6.
func icmpProbeType(name string, ipVersion int) probeType {
	return probeType{
		description: TypeDescription{
			Type:    name,
			Summary: fmt.Sprintf("Native ICMPv%d echo requests (pings) without an external program, sent as `fping -C` sends them.", ipVersion),
			Settings: []SettingDescription{
				{Name: "timeout", DefaultValue: "1.5", Unit: "seconds", Meaning: "seconds to wait for an echo reply before counting the ping as lost"},
				{Name: "hostinterval", DefaultValue: "1", Unit: "seconds", Meaning: "seconds between consecutive pings to the same target (fping -p)"},
				{Name: "mininterval", DefaultValue: "0.01", Unit: "seconds", Meaning: "minimum seconds between any two packets this probe sends (fping -i)"},
				{Name: "packetsize", DefaultValue: "56", Unit: "bytes", Meaning: "bytes of payload in each echo request (fping -b)"},
				{Name: "tos", DefaultValue: "0", Meaning: "IPv4 type-of-service or IPv6 traffic-class byte, from 0 to 255"},
				{Name: "sourceaddress", DefaultValue: "", Meaning: "local IP address to send from, selected by the system when empty"},
				{Name: "socket", DefaultValue: "automatic", Meaning: "kind of ICMP socket (automatic, unprivileged-datagram or raw)"},
			},
		},
		build: func(probeSettings Settings, targets []Target) (roundMeasurer, error) {
			return buildICMPProber(ipVersion, probeSettings, targets)
		},
	}
}

// icmpProber measures the rounds of one ICMP or ICMPv6 probe.
type icmpProber struct {
	targets       []Target
	ipVersion     int
	timeout       time.Duration
	hostInterval  time.Duration
	minInterval   time.Duration
	payloadBytes  int
	typeOfService int
	sourceAddress string
	socketKind    icmp.SocketKind
}

// buildICMPProber returns the prober of an ICMP probe after it checks the
// values of the probe's settings. The targets of ICMP probes do not have
// settings of their own.
func buildICMPProber(ipVersion int, probeSettings Settings, targets []Target) (roundMeasurer, error) {
	prober := &icmpProber{targets: targets, ipVersion: ipVersion}
	var err error
	prober.timeout, err = probeSettings.seconds("timeout", 1.5, 0.001, 60)
	if err != nil {
		return nil, err
	}
	prober.hostInterval, err = probeSettings.seconds("hostinterval", 1, 0.001, 3600)
	if err != nil {
		return nil, err
	}
	prober.minInterval, err = probeSettings.seconds("mininterval", 0.01, 0, 10)
	if err != nil {
		return nil, err
	}
	maximumPayloadBytes := 65507 // 65535 minus the IPv4 and ICMP headers
	if ipVersion == 6 {
		maximumPayloadBytes = 65527 // 65535 minus the ICMPv6 header (the IPv6 header is not counted)
	}
	prober.payloadBytes, err = probeSettings.integer("packetsize", 56, 0, maximumPayloadBytes)
	if err != nil {
		return nil, err
	}
	prober.typeOfService, err = probeSettings.integer("tos", 0, 0, 255)
	if err != nil {
		return nil, err
	}
	prober.sourceAddress = probeSettings.text("sourceaddress", "")
	if prober.sourceAddress != "" && net.ParseIP(prober.sourceAddress) == nil {
		return nil, newSettingError("sourceaddress", "setting sourceaddress = %q: not an IP address", prober.sourceAddress)
	}
	prober.socketKind, err = icmp.ParseSocketKind(probeSettings.text("socket", "automatic"))
	if err != nil {
		return nil, newSettingError("socket", "setting socket: %v", err)
	}
	err = checkGatewayIPVersion(ipVersion, targets)
	if err != nil {
		return nil, err
	}
	return prober, nil
}

// measureRound sends one echo request to each target in turn, at least
// mininterval apart. This sequence is repeated every hostinterval, with the
// same socket for the whole round. Replies are counted only when they match
// a request of this round and arrive within the timeout.
func (prober *icmpProber) measureRound(ctx context.Context, pingsPerTarget int) ([]TargetRoundResult, []string) {
	results := make([]TargetRoundResult, len(prober.targets))
	for targetIndex, target := range prober.targets {
		results[targetIndex] = TargetRoundResult{
			TargetIdentifier:      target.Identifier,
			RoundTripTimesSeconds: lostRoundTripTimes(pingsPerTarget),
		}
	}
	if len(prober.targets)*pingsPerTarget > maximumEchoRequestsPerRound {
		message := fmt.Sprintf("measuring %d targets with a ping count of %d exceeds the limit of %d echo requests per round (split the probe into subprobes)",
			len(prober.targets), pingsPerTarget, maximumEchoRequestsPerRound)
		for targetIndex := range results {
			results[targetIndex].ErrorMessage = message
		}
		return results, nil
	}
	addresses := resolveTargets(ctx, prober.targets, prober.ipVersion, results)
	listenOptions := icmp.ListenOptions{
		IPVersion:     prober.ipVersion,
		SocketKind:    prober.socketKind,
		SourceAddress: prober.sourceAddress,
		TypeOfService: prober.typeOfService,
	}
	socket, err := icmp.Listen(listenOptions)
	if err != nil {
		for targetIndex := range results {
			if addresses[targetIndex] != nil {
				results[targetIndex].ErrorMessage = err.Error()
			}
		}
		return results, []string{"could not open an ICMP socket: " + err.Error()}
	}
	defer socket.Close()
	note := fmt.Sprintf("ICMPv%d echo requests through the %s socket, with the echo identifier %d and %d-byte payloads",
		prober.ipVersion, socket.Kind(), socket.EchoIdentifier(), prober.payloadBytes)
	round := &icmpRound{
		prober:       prober,
		socket:       socket,
		addresses:    addresses,
		results:      results,
		token:        newRoundToken(),
		pendingPings: map[uint16]sentPing{},
	}
	stopReceiving := make(chan struct{})
	receiverDone := make(chan struct{})
	go round.receiveReplies(stopReceiving, receiverDone)
	lastSentAt := round.sendPings(ctx, pingsPerTarget)
	round.waitForReplies(ctx, lastSentAt.Add(prober.timeout))
	close(stopReceiving)
	<-receiverDone
	return results, []string{note}
}

// resolveTargets resolves the hosts of all targets in parallel, before any
// timing starts. The address of a target is nil if its host cannot be
// resolved. The ErrorMessage of its result then contains the reason.
func resolveTargets(ctx context.Context, targets []Target, ipVersion int, results []TargetRoundResult) []net.IP {
	addresses := make([]net.IP, len(targets))
	var waitGroup sync.WaitGroup
	for targetIndex, target := range targets {
		waitGroup.Add(1)
		go func(targetIndex int, host string) {
			defer waitGroup.Done()
			address, err := resolveHost(ctx, host, ipVersion)
			if err != nil {
				results[targetIndex].ErrorMessage = err.Error()
				return
			}
			addresses[targetIndex] = address
			results[targetIndex].ProbedAddress = address.String()
		}(targetIndex, target.Host)
	}
	waitGroup.Wait()
	return addresses
}

// icmpRound is the state of one round of an ICMP probe. It contains the
// echo requests that have been sent but not yet answered. It also contains
// the results. The time of each reply is written into the results.
type icmpRound struct {
	prober    *icmpProber
	socket    *icmp.Socket
	addresses []net.IP
	results   []TargetRoundResult
	// token is the start of the payload of each echo request of the round.
	token [8]byte
	// mutex is locked during each use of pendingPings. The sending and
	// receiving goroutines share pendingPings.
	mutex        sync.Mutex
	pendingPings map[uint16]sentPing
}

// sentPing is an echo request that has not been answered yet.
type sentPing struct {
	targetIndex int
	pingIndex   int
	sentAt      time.Time
}

// newRoundToken returns a random token for the start of the payload of each
// echo request of a round. Therefore, replies to another round are not
// accepted as replies of this round if packetsize is at least 8 bytes. The
// same holds for replies to another program that uses the same echo
// identifier on a raw socket. The token is zero if random bytes cannot be
// read. Replies are then matched only by sequence number and address.
func newRoundToken() [8]byte {
	var token [8]byte
	_, _ = rand.Read(token[:])
	return token
}

// sendPings sends the echo requests of the round. It sends one request to
// each target in turn every hostinterval, at least mininterval apart. It
// stops early if the round is canceled. It returns the time at which it
// sent its last request.
func (round *icmpRound) sendPings(ctx context.Context, pingsPerTarget int) time.Time {
	sequenceNumber := randomUint16()
	var lastSentAt time.Time
	for pingIndex := 0; pingIndex < pingsPerTarget; pingIndex++ {
		pingStartedAt := time.Now()
		for targetIndex, address := range round.addresses {
			if address == nil {
				continue
			}
			if !sleepOrCancel(ctx, time.Until(lastSentAt.Add(round.prober.minInterval))) {
				return lastSentAt
			}
			round.sendEchoRequest(targetIndex, pingIndex, sequenceNumber)
			sequenceNumber++
			lastSentAt = time.Now()
		}
		isLastPing := pingIndex == pingsPerTarget-1
		if !isLastPing && !sleepOrCancel(ctx, time.Until(pingStartedAt.Add(round.prober.hostInterval))) {
			return lastSentAt
		}
	}
	return lastSentAt
}

// sendEchoRequest sends one echo request and records it as pending until
// its reply arrives. The payload starts with the round's token. The index
// of the target and the index of the ping follow it if there is room.
func (round *icmpRound) sendEchoRequest(targetIndex int, pingIndex int, sequenceNumber uint16) {
	payload := make([]byte, round.prober.payloadBytes)
	copy(payload, round.token[:])
	if len(payload) >= 16 {
		binary.BigEndian.PutUint32(payload[8:], uint32(targetIndex))
		binary.BigEndian.PutUint32(payload[12:], uint32(pingIndex))
	}
	round.mutex.Lock()
	round.pendingPings[sequenceNumber] = sentPing{targetIndex: targetIndex, pingIndex: pingIndex, sentAt: time.Now()}
	round.mutex.Unlock()
	err := round.socket.SendEchoRequest(round.addresses[targetIndex], sequenceNumber, payload)
	if err != nil {
		round.mutex.Lock()
		delete(round.pendingPings, sequenceNumber)
		round.mutex.Unlock()
		round.results[targetIndex].ErrorMessage = "sending echo request: " + err.Error()
	}
}

// receiveReplies reads echo replies and passes each one to recordReply,
// until stop is closed. It closes done when it returns.
func (round *icmpRound) receiveReplies(stop <-chan struct{}, done chan<- struct{}) {
	defer close(done)
	buffer := make([]byte, 65536)
	for {
		select {
		case <-stop:
			return
		default:
		}
		// The short deadline makes the loop check stop frequently.
		reply, err := round.socket.ReceiveEchoReply(buffer, time.Now().Add(20*time.Millisecond))
		if errors.Is(err, os.ErrDeadlineExceeded) {
			continue
		}
		if err != nil {
			// Other errors are treated as a broken socket. The requests that
			// have not been answered yet remain lost.
			return
		}
		round.recordReply(reply)
	}
}

// recordReply records the round-trip time of a reply to a pending echo
// request of this round, when the reply is from the address of the request
// and arrives within the timeout. Other replies are ignored.
func (round *icmpRound) recordReply(reply icmp.EchoReply) {
	round.mutex.Lock()
	defer round.mutex.Unlock()
	sent, isPending := round.pendingPings[reply.SequenceNumber]
	if !isPending {
		return
	}
	isForThisRound := payloadCarriesToken(reply.Payload, round.token[:])
	isFromTarget := reply.From.Equal(round.addresses[sent.targetIndex])
	if !isForThisRound || !isFromTarget {
		return
	}
	delete(round.pendingPings, reply.SequenceNumber)
	roundTripTime := reply.ReceivedAt.Sub(sent.sentAt)
	if roundTripTime <= round.prober.timeout {
		round.results[sent.targetIndex].RoundTripTimesSeconds[sent.pingIndex] = roundTripTime.Seconds()
	}
}

// waitForReplies waits until all echo requests have been answered or the
// deadline has passed. It returns earlier if the round is canceled.
func (round *icmpRound) waitForReplies(ctx context.Context, deadline time.Time) {
	for time.Now().Before(deadline) {
		if round.pendingPingCount() == 0 {
			return
		}
		if !sleepOrCancel(ctx, 2*time.Millisecond) {
			return
		}
	}
}

// pendingPingCount returns the number of echo requests that have not been
// answered yet.
func (round *icmpRound) pendingPingCount() int {
	round.mutex.Lock()
	defer round.mutex.Unlock()
	return len(round.pendingPings)
}

// payloadCarriesToken returns true if a reply's payload starts with the
// round's token. Payloads shorter than the token must contain the
// beginning of the token.
func payloadCarriesToken(payload []byte, token []byte) bool {
	comparedLength := min(len(token), len(payload))
	return bytes.Equal(payload[:comparedLength], token[:comparedLength])
}
