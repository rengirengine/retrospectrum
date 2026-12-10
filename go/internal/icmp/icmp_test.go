package icmp

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"math/rand"
	"net"
	"os"
	"sync"
	"syscall"
	"testing"
	"time"
)

// ---------------------------------------------------------------- checksum

// internetChecksumFromRFC1071 is the plain algorithm of RFC 1071, which
// adds big-endian 16-bit words in a 32-bit accumulator. The tests compare
// InternetChecksum with it.
func internetChecksumFromRFC1071(data []byte) uint16 {
	var sum uint32
	for len(data) >= 2 {
		sum += uint32(data[0])<<8 | uint32(data[1])
		data = data[2:]
	}
	if len(data) == 1 {
		sum += uint32(data[0]) << 8
	}
	for sum>>16 != 0 {
		sum = sum&0xffff + sum>>16
	}
	return ^uint16(sum)
}

func TestInternetChecksumRFC1071Example(t *testing.T) {
	// In the example in section 3 of RFC 1071, the one's complement sum of
	// these bytes is ddf2.
	if got := InternetChecksum([]byte{0x00, 0x01, 0xf2, 0x03, 0xf4, 0xf5, 0xf6, 0xf7}); got != ^uint16(0xddf2) {
		t.Fatalf("InternetChecksum = %#04x, want %#04x", got, ^uint16(0xddf2))
	}
}

func TestInternetChecksumAgainstRFCAlgorithm(t *testing.T) {
	rng := rand.New(rand.NewSource(1071))
	buffer := make([]byte, 70000)
	for iteration := 0; iteration < 20000; iteration++ {
		length := rng.Intn(300)
		if iteration%50 == 0 {
			length = rng.Intn(69000)
		}
		offset := rng.Intn(17)
		data := buffer[offset : offset+length]
		switch iteration % 3 {
		case 0:
			rng.Read(data)
		case 1:
			for i := range data {
				data[i] = 0xff // to test end-around carries
			}
		default:
			for i := range data {
				data[i] = byte(0xf0 | rng.Intn(16))
			}
		}
		if got, want := InternetChecksum(data), internetChecksumFromRFC1071(data); got != want {
			t.Fatalf("length %d offset %d: %#04x, want %#04x", length, offset, got, want)
		}
	}
}

func TestEchoRequestChecksumVerifiesToZero(t *testing.T) {
	packet := EchoMessage{Type: TypeEchoRequestIPv4, Identifier: 0xbeef, SequenceNumber: 513, Payload: []byte("retrospectrum payload")}.Marshal()
	if len(packet) != 8+21 || packet[0] != 8 || packet[1] != 0 {
		t.Fatalf("header % x", packet[:8])
	}
	if binary.BigEndian.Uint16(packet[4:]) != 0xbeef || binary.BigEndian.Uint16(packet[6:]) != 513 {
		t.Fatalf("identifier/sequence % x", packet[4:8])
	}
	if InternetChecksum(packet) != 0 {
		t.Fatal("a receiver summing the packet must get 0")
	}
}

func FuzzInternetChecksum(f *testing.F) {
	f.Add([]byte{0x00, 0x01, 0xf2, 0x03, 0xf4, 0xf5, 0xf6, 0xf7})
	f.Fuzz(func(t *testing.T, data []byte) {
		if got, want := InternetChecksum(data), internetChecksumFromRFC1071(data); got != want {
			t.Fatalf("%#04x, want %#04x", got, want)
		}
	})
}

// ---------------------------------------------------------------- messages

func TestParseEchoMessageRoundTripAndValidation(t *testing.T) {
	original := EchoMessage{Type: TypeEchoReplyIPv4, Identifier: 7, SequenceNumber: 65535, Payload: bytes.Repeat([]byte{0xab}, 1400)}
	parsed, err := ParseEchoMessage(original.Marshal(), 4)
	if err != nil {
		t.Fatal(err)
	}
	if parsed.Type != original.Type || parsed.Identifier != 7 || parsed.SequenceNumber != 65535 || !bytes.Equal(parsed.Payload, original.Payload) {
		t.Fatalf("round trip: %+v", parsed)
	}
	corrupted := original.Marshal()
	corrupted[10] ^= 1
	if _, err := ParseEchoMessage(corrupted, 4); err == nil {
		t.Fatal("IPv4 message with a wrong checksum accepted")
	}
	if _, err := ParseEchoMessage([]byte{0, 0, 0}, 4); err == nil {
		t.Fatal("message shorter than the 8-byte header accepted")
	}
	destinationUnreachable := EchoMessage{Type: 3}.Marshal()
	if _, err := ParseEchoMessage(destinationUnreachable, 4); err == nil {
		t.Fatal("non-echo message accepted")
	}
	// The kernel checks the ICMPv6 checksum, because the sum includes a
	// pseudo header that only the kernel can build. Therefore,
	// ParseEchoMessage must accept a v6 message with a wrong checksum.
	v6 := EchoMessage{Type: TypeEchoReplyIPv6, Identifier: 1, SequenceNumber: 2}.Marshal()
	v6[2], v6[3] = 0x12, 0x34
	if m, err := ParseEchoMessage(v6, 6); err != nil || m.Type != TypeEchoReplyIPv6 {
		t.Fatalf("v6: %v %+v", err, m)
	}
	if _, err := ParseEchoMessage(v6, 5); err == nil {
		t.Fatal("IP version 5 accepted")
	}
}

func TestStripIPv4HeaderIfPresent(t *testing.T) {
	message := EchoMessage{Type: TypeEchoReplyIPv4, Identifier: 1, SequenceNumber: 1, Payload: []byte("x")}.Marshal()
	for _, headerWords := range []int{5, 6, 15} {
		header := make([]byte, headerWords*4)
		header[0] = 0x40 | byte(headerWords)
		if got := StripIPv4HeaderIfPresent(append(header, message...)); !bytes.Equal(got, message) {
			t.Fatalf("IHL %d: % x", headerWords, got)
		}
	}
	if got := StripIPv4HeaderIfPresent(message); !bytes.Equal(got, message) {
		t.Fatal("stripped a message that had no IP header")
	}
	if got := StripIPv4HeaderIfPresent([]byte{0x4f, 0, 0}); len(got) != 3 {
		t.Fatal("stripped a header longer than the packet")
	}
}

// ---------------------------------------------------------------- sockets

func skipIfICMPSocketsAreNotPermitted(t *testing.T, err error) {
	t.Helper()
	if errors.Is(err, syscall.EACCES) || errors.Is(err, syscall.EPERM) || errors.Is(err, syscall.EPROTONOSUPPORT) {
		t.Skipf("ICMP socket not permitted on this machine: %v", err)
	}
	if err != nil {
		t.Fatal(err)
	}
}

// pingLoopbackOnce sends one echo request to 127.0.0.1 and returns the
// round-trip time of its reply. It stops the test when the ping fails.
// Therefore, it may only be called from the goroutine of the test.
func pingLoopbackOnce(t *testing.T, socket *Socket, sequence uint16) time.Duration {
	t.Helper()
	roundTripTime, err := pingLoopback(socket, sequence)
	if err != nil {
		t.Fatal(err)
	}
	return roundTripTime
}

// pingLoopback sends one echo request to 127.0.0.1 and returns the
// round-trip time of its reply. Other goroutines than the test's may call
// it, because it returns its problems instead of stopping the test.
func pingLoopback(socket *Socket, sequence uint16) (time.Duration, error) {
	payload := []byte{'s', 'p', 'n', 'g', byte(sequence >> 8), byte(sequence), 1, 2, 3}
	sentAt := time.Now()
	if err := socket.SendEchoRequest(net.IPv4(127, 0, 0, 1), sequence, payload); err != nil {
		return 0, fmt.Errorf("SendEchoRequest: %w", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		reply, err := socket.ReceiveEchoReply(make([]byte, 2000), deadline)
		if err != nil {
			return 0, fmt.Errorf("ReceiveEchoReply: %w", err)
		}
		if reply.SequenceNumber != sequence || !bytes.Equal(reply.Payload, payload) {
			continue // an older reply, or another prober's traffic on a raw socket
		}
		if !reply.From.Equal(net.IPv4(127, 0, 0, 1)) {
			return 0, fmt.Errorf("reply from %v", reply.From)
		}
		return reply.ReceivedAt.Sub(sentAt), nil
	}
}

func TestLoopbackWithUnprivilegedDatagramSocket(t *testing.T) {
	socket, err := Listen(ListenOptions{IPVersion: 4, SocketKind: SocketKindUnprivilegedDatagram})
	skipIfICMPSocketsAreNotPermitted(t, err)
	defer socket.Close()
	if socket.Kind() != SocketKindUnprivilegedDatagram {
		t.Fatalf("Kind() = %v", socket.Kind())
	}
	if rtt := pingLoopbackOnce(t, socket, 1); rtt <= 0 || rtt > time.Second {
		t.Fatalf("round-trip time %v", rtt)
	}
}

func TestLoopbackWithRawSocket(t *testing.T) {
	socket, err := Listen(ListenOptions{IPVersion: 4, SocketKind: SocketKindRaw})
	skipIfICMPSocketsAreNotPermitted(t, err)
	defer socket.Close()
	if rtt := pingLoopbackOnce(t, socket, 2); rtt <= 0 || rtt > time.Second {
		t.Fatalf("round-trip time %v", rtt)
	}
}

func TestAutomaticPrefersUnprivilegedDatagram(t *testing.T) {
	socket, err := Listen(ListenOptions{IPVersion: 4, SocketKind: SocketKindAutomatic})
	skipIfICMPSocketsAreNotPermitted(t, err)
	defer socket.Close()
	if probe, err := Listen(ListenOptions{IPVersion: 4, SocketKind: SocketKindUnprivilegedDatagram}); err == nil {
		probe.Close()
		if socket.Kind() != SocketKindUnprivilegedDatagram {
			t.Fatalf("automatic chose %v although datagram sockets work", socket.Kind())
		}
	}
	pingLoopbackOnce(t, socket, 3)
}

// TestConcurrentSocketsDoNotStealEachOthersReplies pings from up to two
// raw and two datagram sockets at the same time. Each socket must receive
// the replies to its own requests, although raw sockets receive all ICMP
// packets on the host. The goroutines report failures with t.Errorf,
// because t.Fatal may only be called from the goroutine of the test.
func TestConcurrentSocketsDoNotStealEachOthersReplies(t *testing.T) {
	var sockets []*Socket
	for _, kind := range []SocketKind{SocketKindRaw, SocketKindRaw, SocketKindUnprivilegedDatagram, SocketKindUnprivilegedDatagram} {
		if s, err := Listen(ListenOptions{IPVersion: 4, SocketKind: kind}); err == nil {
			sockets = append(sockets, s)
		}
	}
	if len(sockets) < 2 {
		t.Skip("need at least two ICMP sockets")
	}
	var wg sync.WaitGroup
	for i, s := range sockets {
		wg.Add(1)
		go func(i int, s *Socket) {
			defer wg.Done()
			defer s.Close()
			for n := 0; n < 25; n++ {
				if _, err := pingLoopback(s, uint16(1000*i+n)); err != nil {
					t.Errorf("socket %d (%v), ping %d: %v", i, s.Kind(), n, err)
					return
				}
			}
		}(i, s)
	}
	wg.Wait()
}

func TestListenRejectsInvalidOptions(t *testing.T) {
	if _, err := Listen(ListenOptions{IPVersion: 5}); err == nil {
		t.Fatal("IP version 5 accepted")
	}
	if _, err := Listen(ListenOptions{IPVersion: 4, SourceAddress: "not-an-ip"}); err == nil {
		t.Fatal("unparsable source address accepted")
	}
	if os.Getuid() == 0 {
		if _, err := Listen(ListenOptions{IPVersion: 4, SocketKind: SocketKindRaw, SourceAddress: "192.0.2.77"}); err == nil {
			t.Fatal("binding an address this host does not have must fail")
		}
	}
	if SocketKindUnprivilegedDatagram.String() != "unprivileged-datagram" || SocketKindRaw.String() != "raw" {
		t.Fatal("socket kind names changed")
	}
}
