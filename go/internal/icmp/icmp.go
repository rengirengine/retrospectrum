// Package icmp sends and receives ICMP echo messages ("pings") without an
// external program, on macOS, Linux, OpenBSD, FreeBSD and NetBSD.
//
// Sockets are either unprivileged datagram sockets or raw sockets. Callers
// use both kinds in the same way.
//
//   - All users can open unprivileged datagram sockets (SOCK_DGRAM with
//     IPPROTO_ICMP) on macOS. Linux allows them only for the users whose
//     group is in net.ipv4.ping_group_range. Linux replaces the echo
//     identifier with the socket's own identifier and delivers only the
//     replies with that identifier. macOS leaves the echo identifier
//     unchanged. macOS also prepends the IPv4 header to each received packet
//     unless IP_STRIPHDR is set.
//   - Only root and processes with CAP_NET_RAW can open raw sockets
//     (SOCK_RAW). Raw sockets receive all ICMP packets on the host.
//     Therefore, replies are filtered by their identifier. OpenBSD, FreeBSD
//     and NetBSD offer only raw sockets, because their kernels do not
//     support unprivileged ICMP sockets.
package icmp

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math/bits"
)

// These constants are the ICMP message types of echo requests and replies.
const (
	TypeEchoReplyIPv4   uint8 = 0
	TypeEchoRequestIPv4 uint8 = 8
	TypeEchoRequestIPv6 uint8 = 128
	TypeEchoReplyIPv6   uint8 = 129
)

// echoHeaderBytes is the size of the header before the payload of an echo
// message. The header contains the type, code, checksum, identifier and
// sequence number.
const echoHeaderBytes = 8

// minimumIPv4HeaderBytes is the size of an IPv4 header without options.
const minimumIPv4HeaderBytes = 20

// EchoMessage is an ICMP echo request or reply.
type EchoMessage struct {
	Type           uint8
	Code           uint8
	Identifier     uint16
	SequenceNumber uint16
	Payload        []byte
}

// isIPv6EchoType returns true if an ICMP message type is ICMPv6's echo
// request or reply.
func isIPv6EchoType(messageType uint8) bool {
	return messageType == TypeEchoRequestIPv6 || messageType == TypeEchoReplyIPv6
}

// Marshal encodes the message. It computes the checksum of ICMPv4 messages.
// It leaves the checksum of ICMPv6 messages zero for the kernel to compute.
// The ICMPv6 sum includes an IPv6 pseudo header that only the kernel can
// build.
func (message EchoMessage) Marshal() []byte {
	encoded := make([]byte, echoHeaderBytes+len(message.Payload))
	encoded[0] = message.Type
	encoded[1] = message.Code
	binary.BigEndian.PutUint16(encoded[4:], message.Identifier)
	binary.BigEndian.PutUint16(encoded[6:], message.SequenceNumber)
	copy(encoded[echoHeaderBytes:], message.Payload)
	if !isIPv6EchoType(message.Type) {
		binary.BigEndian.PutUint16(encoded[2:], InternetChecksum(encoded))
	}
	return encoded
}

// errNotEcho is the error of ParseEchoMessage for an ICMP message that is
// not an echo request or reply.
var errNotEcho = errors.New("icmp: not an echo request or reply")

// ParseEchoMessage decodes an ICMP echo request or reply for IP version 4
// or 6. ICMPv4 checksums are verified. ICMPv6 checksums are already
// verified by the kernel. The payload of the result is a slice of data, not
// a copy.
func ParseEchoMessage(data []byte, ipVersion int) (EchoMessage, error) {
	if ipVersion != 4 && ipVersion != 6 {
		return EchoMessage{}, fmt.Errorf("icmp: IP version %d is neither 4 nor 6", ipVersion)
	}
	if len(data) < echoHeaderBytes {
		return EchoMessage{}, fmt.Errorf("icmp: %d-byte message is shorter than the 8-byte header", len(data))
	}
	message := EchoMessage{
		Type:           data[0],
		Code:           data[1],
		Identifier:     binary.BigEndian.Uint16(data[4:]),
		SequenceNumber: binary.BigEndian.Uint16(data[6:]),
		Payload:        data[echoHeaderBytes:],
	}
	switch ipVersion {
	case 4:
		isIPv4Echo := message.Type == TypeEchoReplyIPv4 || message.Type == TypeEchoRequestIPv4
		if !isIPv4Echo {
			return EchoMessage{}, errNotEcho
		}
		if InternetChecksum(data) != 0 {
			return EchoMessage{}, errors.New("icmp: checksum mismatch")
		}
	case 6:
		if !isIPv6EchoType(message.Type) {
			return EchoMessage{}, errNotEcho
		}
	}
	return message, nil
}

// StripIPv4HeaderIfPresent removes a leading IPv4 header. Packets read from
// macOS datagram sockets without IP_STRIPHDR, and from some raw sockets,
// start with one. ICMP messages never start with a byte from 0x40 to 0x4f,
// because types 64 to 79 are unassigned. Therefore, packets whose first
// byte has the IP version 4 in its high nibble start with an IPv4 header.
func StripIPv4HeaderIfPresent(packet []byte) []byte {
	if len(packet) < minimumIPv4HeaderBytes {
		return packet
	}
	ipVersion := packet[0] >> 4
	if ipVersion != 4 {
		return packet
	}
	// The low nibble is the header's length in 32-bit words.
	headerBytes := int(packet[0]&0x0f) * 4
	if headerBytes < minimumIPv4HeaderBytes || headerBytes > len(packet) {
		return packet
	}
	return packet[headerBytes:]
}

// InternetChecksum returns the RFC 1071 checksum of data. The checksum is
// the one's complement of the one's complement sum of the big-endian 16-bit
// words of data. A final odd byte is padded with a zero byte.
func InternetChecksum(data []byte) uint16 {
	// The sum of little-endian 64-bit words with end-around carry equals the
	// byte-swapped sum of the 16-bit words, because 65536 is congruent to 1
	// modulo 65535. The swap is reversed at the end, as described in the
	// section "byte order independence" of RFC 1071.
	var sum uint64
	var carry uint64
	remaining := data
	for len(remaining) >= 8 {
		sum, carry = bits.Add64(sum, binary.LittleEndian.Uint64(remaining), carry)
		remaining = remaining[8:]
	}
	if len(remaining) > 0 {
		// The remaining one to seven bytes are read as a little-endian word
		// padded with zeros.
		var lastWord uint64
		for index := len(remaining) - 1; index >= 0; index-- {
			lastWord = lastWord<<8 | uint64(remaining[index])
		}
		sum, carry = bits.Add64(sum, lastWord, carry)
	}
	sum, carry = bits.Add64(sum, 0, carry)
	// Adding the carry cannot overflow, because the addition above produces
	// a carry only when it leaves sum at 0.
	sum += carry
	// Fold the sum to 16 bits, with end-around carries.
	sum = sum&0xffffffff + sum>>32
	sum = sum&0xffffffff + sum>>32
	sum = sum&0xffff + sum>>16
	sum = sum&0xffff + sum>>16
	folded := uint16(sum)
	byteSwapped := folded<<8 | folded>>8
	return ^byteSwapped
}
