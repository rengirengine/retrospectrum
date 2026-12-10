package icmp

import (
	"crypto/rand"
	"encoding/binary"
	"fmt"
	"net"
	"runtime"
	"time"
)

// SocketKind is the kind of ICMP socket that Listen opens.
type SocketKind int

const (
	// SocketKindAutomatic means an unprivileged datagram socket when one can
	// be opened, and a raw socket otherwise.
	SocketKindAutomatic SocketKind = iota
	// SocketKindUnprivilegedDatagram denotes the datagram sockets that
	// unprivileged users can open on macOS. Linux users can open them if
	// net.ipv4.ping_group_range includes their group.
	SocketKindUnprivilegedDatagram
	// SocketKindRaw denotes raw sockets, which only root or processes with
	// CAP_NET_RAW can open.
	SocketKindRaw
)

// String returns the kind's name, which ParseSocketKind accepts.
func (kind SocketKind) String() string {
	switch kind {
	case SocketKindAutomatic:
		return "automatic"
	case SocketKindUnprivilegedDatagram:
		return "unprivileged-datagram"
	case SocketKindRaw:
		return "raw"
	}
	return fmt.Sprintf("SocketKind(%d)", int(kind))
}

// ParseSocketKind is the inverse of String.
func ParseSocketKind(name string) (SocketKind, error) {
	socketKinds := []SocketKind{SocketKindAutomatic, SocketKindUnprivilegedDatagram, SocketKindRaw}
	for _, kind := range socketKinds {
		if kind.String() == name {
			return kind, nil
		}
	}
	return 0, fmt.Errorf("icmp: unknown socket kind %q (use automatic, unprivileged-datagram or raw)", name)
}

// ListenOptions contains the options for Listen.
type ListenOptions struct {
	// IPVersion is 4 or 6.
	IPVersion int
	// SocketKind is SocketKindAutomatic when not set.
	SocketKind SocketKind
	// SourceAddress is the local address to send from. Any address is used
	// if it is empty.
	SourceAddress string
	// TypeOfService is the IPv4 type-of-service byte or the IPv6 traffic
	// class. The socket keeps the system's default if it is 0.
	TypeOfService int
}

// Socket is an open ICMP echo socket.
type Socket struct {
	connection     net.PacketConn
	kind           SocketKind
	ipVersion      int
	echoIdentifier uint16
}

// Kind returns the kind of socket that was opened.
func (socket *Socket) Kind() SocketKind {
	return socket.kind
}

// EchoIdentifier returns the identifier of this socket's echo messages.
// The kernel assigns it for datagram sockets on Linux.
func (socket *Socket) EchoIdentifier() uint16 {
	return socket.echoIdentifier
}

func (socket *Socket) Close() error {
	return socket.connection.Close()
}

// Listen opens an ICMP echo socket.
func Listen(options ListenOptions) (*Socket, error) {
	if options.IPVersion != 4 && options.IPVersion != 6 {
		return nil, fmt.Errorf("icmp: IP version %d is neither 4 nor 6", options.IPVersion)
	}
	source, err := parseSourceAddress(options.SourceAddress, options.IPVersion)
	if err != nil {
		return nil, err
	}
	if options.TypeOfService < 0 || options.TypeOfService > 255 {
		return nil, fmt.Errorf("icmp: type of service %d is not between 0 and 255", options.TypeOfService)
	}
	socket, err := listenWithKind(options.SocketKind, options.IPVersion, source)
	if err != nil {
		return nil, err
	}
	if options.TypeOfService == 0 {
		return socket, nil
	}
	err = setTypeOfService(socket.connection, options.IPVersion, options.TypeOfService)
	if err != nil {
		// The error from Close is ignored, because the socket is not
		// returned to the caller.
		_ = socket.Close()
		return nil, fmt.Errorf("icmp: setting type of service %d: %w", options.TypeOfService, err)
	}
	return socket, nil
}

// WorkingSocketKind opens an IPv4 socket of the kind and closes it again.
// The test shows whether this process may open such a socket. It returns
// the kind of the socket that was opened. SocketKindAutomatic yields
// SocketKindUnprivilegedDatagram or SocketKindRaw.
func WorkingSocketKind(kind SocketKind) (SocketKind, error) {
	socket, err := Listen(ListenOptions{IPVersion: 4, SocketKind: kind})
	if err != nil {
		return kind, err
	}
	// The error from Close is ignored, because the socket was opened only
	// as a test.
	_ = socket.Close()
	return socket.Kind(), nil
}

// parseSourceAddress parses the local address to send from. The address
// must belong to the IP version. parseSourceAddress returns nil (any
// address) for an empty sourceAddress.
func parseSourceAddress(sourceAddress string, ipVersion int) (net.IP, error) {
	if sourceAddress == "" {
		return nil, nil
	}
	source := net.ParseIP(sourceAddress)
	if source == nil {
		return nil, fmt.Errorf("icmp: source address %q is not an IP address", sourceAddress)
	}
	isIPv4Address := source.To4() != nil
	if isIPv4Address != (ipVersion == 4) {
		return nil, fmt.Errorf("icmp: source address %s is not an IPv%d address", source, ipVersion)
	}
	return source, nil
}

// listenWithKind opens a socket of the requested kind. It opens a raw
// socket for SocketKindAutomatic if an unprivileged datagram socket cannot
// be opened.
func listenWithKind(kind SocketKind, ipVersion int, source net.IP) (*Socket, error) {
	switch kind {
	case SocketKindUnprivilegedDatagram:
		return listenUnprivilegedDatagram(ipVersion, source)
	case SocketKindRaw:
		return listenRaw(ipVersion, source)
	case SocketKindAutomatic:
		datagramSocket, datagramErr := listenUnprivilegedDatagram(ipVersion, source)
		if datagramErr == nil {
			return datagramSocket, nil
		}
		rawSocket, rawErr := listenRaw(ipVersion, source)
		if rawErr != nil {
			return nil, fmt.Errorf("icmp: cannot open an unprivileged datagram socket (%w) or a raw socket (%w). %s",
				datagramErr, rawErr, PermissionHint())
		}
		return rawSocket, nil
	}
	return nil, fmt.Errorf("icmp: unknown socket kind %v", kind)
}

// PermissionHint returns advice for unprivileged users who cannot open ICMP
// sockets on this operating system.
func PermissionHint() string {
	switch runtime.GOOS {
	case "darwin":
		return "All users may open unprivileged ICMP datagram sockets on macOS. Check that security software does not block ICMP for this program."
	case "linux":
		return "Allow unprivileged ICMP sockets with `sudo sysctl -w net.ipv4.ping_group_range='0 2147483647'` (add the setting to /etc/sysctl.d to make it permanent), or allow raw sockets for retro with `sudo setcap cap_net_raw+ep $(command -v retro)`."
	case "openbsd":
		return "OpenBSD does not support unprivileged ICMP sockets. Run the daemon as root, or use the FPing probe (`pkg_add fping`)."
	case "freebsd":
		return "FreeBSD does not support unprivileged ICMP sockets. Run the daemon as root (also set allow.raw_sockets in a jail), or use the FPing probe (`pkg install fping`)."
	case "netbsd":
		return "NetBSD does not support unprivileged ICMP sockets. Run the daemon as root, or use the FPing probe (`pkgin install fping`)."
	}
	return "Run as root, or use the FPing probe."
}

// randomEchoIdentifier returns a random identifier for a socket's echo
// messages. The identifier is derived from the clock if random bytes cannot
// be read.
func randomEchoIdentifier() uint16 {
	var randomBytes [2]byte
	_, err := rand.Read(randomBytes[:])
	if err != nil {
		return uint16(time.Now().UnixNano())
	}
	return binary.BigEndian.Uint16(randomBytes[:])
}

// listenRaw opens a raw ICMP socket, which receives all ICMP packets on
// the host.
func listenRaw(ipVersion int, source net.IP) (*Socket, error) {
	network := "ip4:icmp"
	address := "0.0.0.0"
	if ipVersion == 6 {
		network = "ip6:ipv6-icmp"
		address = "::"
	}
	if source != nil {
		address = source.String()
	}
	connection, err := net.ListenPacket(network, address)
	if err != nil {
		// The error is wrapped with %w. Callers can then find the errno
		// inside the *net.OpError with errors.Is.
		return nil, fmt.Errorf("raw ICMP socket: %w", err)
	}
	socket := &Socket{
		connection:     connection,
		kind:           SocketKindRaw,
		ipVersion:      ipVersion,
		echoIdentifier: randomEchoIdentifier(),
	}
	return socket, nil
}

// SendEchoRequest sends one echo request with this socket's identifier.
func (socket *Socket) SendEchoRequest(destination net.IP, sequenceNumber uint16, payload []byte) error {
	messageType := TypeEchoRequestIPv4
	if socket.ipVersion == 6 {
		messageType = TypeEchoRequestIPv6
	}
	if socket.ipVersion == 4 && destination.To4() == nil {
		return fmt.Errorf("icmp: %s is not an IPv4 address", destination)
	}
	request := EchoMessage{
		Type:           messageType,
		Identifier:     socket.echoIdentifier,
		SequenceNumber: sequenceNumber,
		Payload:        payload,
	}
	// The connection of a datagram socket is a *net.UDPConn. Its WriteTo
	// accepts only a *net.UDPAddr. The connection of a raw socket is a
	// *net.IPConn. Its WriteTo accepts only a *net.IPAddr.
	var address net.Addr = &net.IPAddr{IP: destination}
	if socket.kind == SocketKindUnprivilegedDatagram {
		address = &net.UDPAddr{IP: destination}
	}
	_, err := socket.connection.WriteTo(request.Marshal(), address)
	return err
}

// EchoReply is an echo reply with the identifier of the Socket that
// received it.
type EchoReply struct {
	From           net.IP
	SequenceNumber uint16
	// Payload is a slice of the buffer passed to ReceiveEchoReply, not a
	// copy.
	Payload    []byte
	ReceivedAt time.Time
}

// ReceiveEchoReply waits until deadline for the next echo reply with this
// socket's identifier and skips all other packets. For example, raw
// sockets also receive the echo requests of this process and the replies
// to the pings of other programs. It returns an error for which
// os.IsTimeout is true if the deadline passes first.
func (socket *Socket) ReceiveEchoReply(buffer []byte, deadline time.Time) (EchoReply, error) {
	err := socket.connection.SetReadDeadline(deadline)
	if err != nil {
		return EchoReply{}, err
	}
	replyType := TypeEchoReplyIPv4
	if socket.ipVersion == 6 {
		replyType = TypeEchoReplyIPv6
	}
	for {
		byteCount, sender, err := socket.connection.ReadFrom(buffer)
		if err != nil {
			return EchoReply{}, err
		}
		receivedAt := time.Now()
		packet := buffer[:byteCount]
		if socket.ipVersion == 4 {
			packet = StripIPv4HeaderIfPresent(packet)
		}
		message, err := ParseEchoMessage(packet, socket.ipVersion)
		isReplyToThisSocket := err == nil && message.Type == replyType && message.Identifier == socket.echoIdentifier
		if !isReplyToThisSocket {
			continue
		}
		reply := EchoReply{
			From:           ipAddressOf(sender),
			SequenceNumber: message.SequenceNumber,
			Payload:        message.Payload,
			ReceivedAt:     receivedAt,
		}
		return reply, nil
	}
}

// ipAddressOf returns the IP address of a packet's sender. ReadFrom returns
// the sender as a *net.IPAddr on a raw socket and as a *net.UDPAddr on a
// datagram socket.
func ipAddressOf(sender net.Addr) net.IP {
	switch typedSender := sender.(type) {
	case *net.IPAddr:
		return typedSender.IP
	case *net.UDPAddr:
		return typedSender.IP
	}
	return nil
}
