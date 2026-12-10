//go:build darwin

package icmp

import "syscall"

// ipStripHeader is IP_STRIPHDR from <netinet/in.h>. macOS delivers ICMP
// datagrams without the IPv4 header if this option is set. x/net's icmp
// package sets the same option.
const ipStripHeader = 0x17

// prepareDatagramSocket sets IP_STRIPHDR on IPv4 sockets.
func prepareDatagramSocket(fileDescriptor int, ipVersion int) error {
	if ipVersion == 4 {
		// The error is ignored, because StripIPv4HeaderIfPresent also
		// removes the header if the option does not take effect.
		_ = syscall.SetsockoptInt(fileDescriptor, syscall.IPPROTO_IP, ipStripHeader, 1)
	}
	return nil
}
