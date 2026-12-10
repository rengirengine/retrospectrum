//go:build unix

package icmp

import (
	"errors"
	"fmt"
	"net"
	"os"
	"runtime"
	"syscall"
)

// listenUnprivilegedDatagram opens a SOCK_DGRAM socket with IPPROTO_ICMP or
// IPPROTO_ICMPV6, the "ping socket" that unprivileged users can open on
// macOS and Linux. The socket() call fails with EPROTONOSUPPORT on the
// BSDs.
func listenUnprivilegedDatagram(ipVersion int, source net.IP) (*Socket, error) {
	family := syscall.AF_INET
	protocol := syscall.IPPROTO_ICMP
	if ipVersion == 6 {
		family = syscall.AF_INET6
		protocol = syscall.IPPROTO_ICMPV6
	}
	fileDescriptor, err := syscall.Socket(family, syscall.SOCK_DGRAM, protocol)
	if err != nil {
		return nil, fmt.Errorf("unprivileged ICMP datagram socket: %w", err)
	}
	syscall.CloseOnExec(fileDescriptor)
	// The socket is bound explicitly to the source, or to the unspecified
	// address without a source. Linux then assigns the echo identifier
	// immediately. getsockname returns the identifier after the bind.
	err = syscall.Bind(fileDescriptor, bindAddress(ipVersion, source))
	if err != nil {
		// The error from Close is ignored, because the descriptor is not
		// returned to the caller.
		_ = syscall.Close(fileDescriptor)
		requestedAddress := "the unspecified address"
		if source != nil {
			requestedAddress = source.String()
		}
		return nil, fmt.Errorf("binding ICMP datagram socket to %s: %w", requestedAddress, err)
	}
	err = prepareDatagramSocket(fileDescriptor, ipVersion)
	if err != nil {
		// This error from Close is ignored for the same reason as above.
		_ = syscall.Close(fileDescriptor)
		return nil, err
	}
	file := os.NewFile(uintptr(fileDescriptor), "icmp-datagram")
	connection, err := net.FilePacketConn(file)
	// FilePacketConn duplicated the descriptor. This copy is not used again.
	_ = file.Close()
	if err != nil {
		return nil, fmt.Errorf("unprivileged ICMP datagram socket: %w", err)
	}
	socket := &Socket{
		connection:     connection,
		kind:           SocketKindUnprivilegedDatagram,
		ipVersion:      ipVersion,
		echoIdentifier: randomEchoIdentifier(),
	}
	if runtime.GOOS == "linux" {
		// Linux overwrites the identifier with the socket's "port". The
		// kernel delivers only the replies with that identifier.
		localAddress, isUDPAddress := connection.LocalAddr().(*net.UDPAddr)
		if isUDPAddress {
			socket.echoIdentifier = uint16(localAddress.Port)
		}
	}
	return socket, nil
}

// bindAddress returns the address to bind a datagram socket to. The address
// is source, or the unspecified address of the IP version if source is nil.
func bindAddress(ipVersion int, source net.IP) syscall.Sockaddr {
	if ipVersion == 4 {
		address := &syscall.SockaddrInet4{}
		if source != nil {
			copy(address.Addr[:], source.To4())
		}
		return address
	}
	address := &syscall.SockaddrInet6{}
	if source != nil {
		copy(address.Addr[:], source.To16())
	}
	return address
}

// setTypeOfService sets the IPv4 type-of-service byte, or the IPv6 traffic
// class, of the socket's packets.
func setTypeOfService(connection net.PacketConn, ipVersion int, typeOfService int) error {
	syscallConnection, hasFileDescriptor := connection.(syscall.Conn)
	if !hasFileDescriptor {
		return errors.New("socket does not provide a file descriptor")
	}
	rawConnection, err := syscallConnection.SyscallConn()
	if err != nil {
		return err
	}
	var optionErr error
	err = rawConnection.Control(func(fileDescriptor uintptr) {
		optionErr = setTypeOfServiceOption(int(fileDescriptor), ipVersion, typeOfService)
	})
	if err != nil {
		return err
	}
	return optionErr
}

// setTypeOfServiceOption sets IP_TOS on an IPv4 socket, or IPV6_TCLASS on
// an IPv6 socket.
func setTypeOfServiceOption(fileDescriptor int, ipVersion int, typeOfService int) error {
	if ipVersion == 4 {
		return syscall.SetsockoptInt(fileDescriptor, syscall.IPPROTO_IP, syscall.IP_TOS, typeOfService)
	}
	return syscall.SetsockoptInt(fileDescriptor, syscall.IPPROTO_IPV6, syscall.IPV6_TCLASS, typeOfService)
}
