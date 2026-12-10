package probe

// Targets with the host _gateway measure the default gateway. The gateway
// is usually the Wi-Fi router. Lost pings to both the gateway and targets
// on the internet indicate a problem in the local network rather than at
// the internet provider. This file contains the code that determines the
// gateway.

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
)

// GatewayHost is the host name of the default gateway. systemd uses the
// same name for the same purpose. Its address is determined again in each
// round, because laptops move from network to network.
const GatewayHost = "_gateway"

// gatewayIPv6Problem is the reason why IPv6 probes cannot measure
// GatewayHost.
const gatewayIPv6Problem = "the address of the host " + GatewayHost + " is determined only for IPv4 (measure the gateway with an IPv4 probe such as ICMP)"

// defaultGateway returns the IPv4 address of the default gateway. The
// routing table is read from /proc/net/route on Linux, and from the output
// of netstat on other systems.
//
// VPNs often add a default route without a gateway into their tunnel, in
// front of the default route of the network that the computer is connected
// to. Default routes without a gateway are skipped on all platforms.
// Therefore, _gateway remains the router of that network.
func defaultGateway(ctx context.Context, ipVersion int) (net.IP, error) {
	if ipVersion != 4 {
		return nil, errors.New(gatewayIPv6Problem)
	}
	var gateway net.IP
	var err error
	switch runtime.GOOS {
	case "linux":
		gateway, err = gatewayFromLinuxRoutingTable()
	default:
		gateway, err = gatewayFromNetstat(ctx)
	}
	if err != nil {
		return nil, err
	}
	if gateway == nil {
		return nil, errors.New("the computer does not have a default gateway (is it connected to a network?)")
	}
	return gateway, nil
}

// checkGatewayIPVersion returns an error when a target of an IPv6 probe
// has the host GatewayHost. The address of GatewayHost is determined only
// for IPv4. The error concerns the host setting of the target. Therefore,
// `retro config check` reports it at the line of `host = _gateway`.
func checkGatewayIPVersion(ipVersion int, targets []Target) error {
	if ipVersion == 4 {
		return nil
	}
	for _, target := range targets {
		if target.Host == GatewayHost {
			return forTarget(target.Identifier, newSettingError("host", "%s", gatewayIPv6Problem))
		}
	}
	return nil
}

// gatewayFromLinuxRoutingTable returns the gateway of the default route in
// /proc/net/route, or nil when there is none.
func gatewayFromLinuxRoutingTable() (net.IP, error) {
	table, err := os.ReadFile("/proc/net/route")
	if err != nil {
		return nil, fmt.Errorf("reading the routing table for host %s: %w", GatewayHost, err)
	}
	return gatewayFromProcNetRoute(string(table)), nil
}

// gatewayFromProcNetRoute returns the gateway of the default route in
// /proc/net/route, or nil when there is none. The file contains the
// addresses as hexadecimal numbers in the byte order of the computer. The
// kernel uses the default route with the lowest metric.
func gatewayFromProcNetRoute(table string) net.IP {
	var gateway net.IP
	lowestMetric := 0
	for _, line := range strings.Split(table, "\n") {
		// The columns are Iface, Destination, Gateway, Flags, RefCnt, Use,
		// Metric and Mask, followed by a few more.
		fields := strings.Fields(line)
		isDefaultRoute := len(fields) >= 8 && fields[1] == "00000000" && fields[7] == "00000000"
		if !isDefaultRoute {
			continue
		}
		address, addressError := strconv.ParseUint(fields[2], 16, 32)
		metric, metricError := strconv.Atoi(fields[6])
		// Default routes into a VPN tunnel may lack a gateway. A missing
		// gateway is written as 00000000.
		if addressError != nil || metricError != nil || address == 0 {
			continue
		}
		if gateway == nil || metric < lowestMetric {
			gateway = net.IP(binary.NativeEndian.AppendUint32(nil, uint32(address)))
			lowestMetric = metric
		}
	}
	return gateway
}

// gatewayFromNetstat returns the gateway of the default route in the IPv4
// routing table of macOS and the BSDs, or nil when there is none.
func gatewayFromNetstat(ctx context.Context) (net.IP, error) {
	netstatProgram := "/usr/bin/netstat"
	if runtime.GOOS == "darwin" {
		netstatProgram = "/usr/sbin/netstat"
	}
	output, err := exec.CommandContext(ctx, netstatProgram, "-r", "-n", "-f", "inet").Output()
	if err != nil {
		return nil, fmt.Errorf("reading the routing table for host %s with %s -r -n -f inet: %w", GatewayHost, netstatProgram, err)
	}
	return gatewayFromNetstatRoutes(string(output)), nil
}

// gatewayFromNetstatRoutes returns the gateway of the first default route
// in the output of `netstat -r -n -f inet` that has an IPv4 address as its
// gateway, or nil when there is none. netstat lists the default route that
// the kernel uses before the others. Routes into a VPN tunnel are skipped,
// because their gateway is an interface such as link#23 instead of an
// address.
func gatewayFromNetstatRoutes(output string) net.IP {
	for _, line := range strings.Split(output, "\n") {
		// The columns are Destination, Gateway and Flags, followed by a few
		// more that differ between macOS and the BSDs.
		fields := strings.Fields(line)
		isDefaultRoute := len(fields) >= 2 && fields[0] == "default"
		if !isDefaultRoute {
			continue
		}
		gateway := net.ParseIP(fields[1]).To4()
		if gateway != nil {
			return gateway
		}
	}
	return nil
}
