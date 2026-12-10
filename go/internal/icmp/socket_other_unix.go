//go:build unix && !darwin

package icmp

// prepareDatagramSocket does nothing, because datagram sockets on Linux are
// usable without additional socket options. It is never called on OpenBSD,
// FreeBSD and NetBSD. The socket() call before it fails there.
func prepareDatagramSocket(fileDescriptor int, ipVersion int) error {
	return nil
}
