package probe

// ICMP, TCPPing and DNS resolve host names with the code in this file
// before they start timing. Therefore, their round-trip times never include
// a name lookup.

import (
	"context"
	"fmt"
	"net"
	"sync"
	"time"
)

// resolveHost returns the address of host for one IP version. IP addresses
// of that version are returned unchanged. The result for a host name is the
// first address of that version that the resolver returns within 5
// seconds. The address of GatewayHost is read from the routing table
// instead.
func resolveHost(ctx context.Context, host string, ipVersion int) (net.IP, error) {
	literalAddress := net.ParseIP(host)
	if literalAddress != nil {
		isIPv4 := literalAddress.To4() != nil
		if isIPv4 != (ipVersion == 4) {
			return nil, fmt.Errorf("host %s is not an IPv%d address", host, ipVersion)
		}
		return literalAddress, nil
	}
	lookupContext, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if host == GatewayHost {
		return defaultGateway(lookupContext, ipVersion)
	}
	addresses, err := net.DefaultResolver.LookupIPAddr(lookupContext, host)
	if err != nil {
		return nil, fmt.Errorf("cannot resolve host %q: %w", host, err)
	}
	for _, address := range addresses {
		isIPv4 := address.IP.To4() != nil
		if isIPv4 == (ipVersion == 4) {
			return address.IP, nil
		}
	}
	if len(addresses) == 1 {
		return nil, fmt.Errorf("cannot resolve host %q to an IPv%d address (it has one address of the other IP version)", host, ipVersion)
	}
	return nil, fmt.Errorf("cannot resolve host %q to an IPv%d address (it has %d addresses of the other IP version)", host, ipVersion, len(addresses))
}

// resolveCache contains the addresses of the hosts that were resolved in
// one round. Each host is resolved only once per round. Hosts are resolved
// to their IPv4 address if they have one, and otherwise to their IPv6
// address. Failed lookups are stored as well. They are not repeated.
type resolveCache struct {
	// mutex is held during a lookup. The goroutines of targets with the same
	// host wait for the first lookup instead of repeating it.
	mutex         sync.Mutex
	addresses     map[string]net.IP
	resolveErrors map[string]error
}

// newResolveCache returns an empty cache for one round.
func newResolveCache() *resolveCache {
	return &resolveCache{addresses: map[string]net.IP{}, resolveErrors: map[string]error{}}
}

// resolve returns the address of host. The host is resolved only on the
// first call. Later calls return the stored address or error.
func (cache *resolveCache) resolve(ctx context.Context, host string) (net.IP, error) {
	cache.mutex.Lock()
	defer cache.mutex.Unlock()
	address, isResolved := cache.addresses[host]
	if isResolved {
		return address, nil
	}
	resolveError, hasFailed := cache.resolveErrors[host]
	if hasFailed {
		return nil, resolveError
	}
	address, err := resolveHost(ctx, host, 4)
	if err != nil {
		ipv6Address, ipv6Error := resolveHost(ctx, host, 6)
		if ipv6Error == nil {
			address = ipv6Address
			err = nil
		}
	}
	if err != nil {
		cache.resolveErrors[host] = err
		return nil, err
	}
	cache.addresses[host] = address
	return address, nil
}
