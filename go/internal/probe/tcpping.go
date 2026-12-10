package probe

// TCPPing measures the time to complete a TCP connection.

import (
	"context"
	"fmt"
	"net"
	"strconv"
	"time"
)

// tcpPingProbeType returns the probe type that times TCP connections.
func tcpPingProbeType() probeType {
	pinger := perTargetPinger[tcpTargetSettings]{
		description: TypeDescription{
			Type:    "TCPPing",
			Summary: "Time to complete a TCP handshake (connect) to host:port, excluding the name resolution.",
			Settings: append(perTargetSettings("5"),
				SettingDescription{Name: "port", SettableOnTarget: true, DefaultValue: "80", Meaning: "TCP port to connect to"},
			),
		},
		method:              "TCP connect",
		parseTargetSettings: parseTCPTargetSettings,
		ping:                timeTCPConnection,
	}
	return pinger.probeType()
}

// tcpTargetSettings contains the checked settings of one target.
type tcpTargetSettings struct {
	timeout time.Duration
	port    int
}

// parseTCPTargetSettings reads the settings of one target.
func parseTCPTargetSettings(settings Settings) (tcpTargetSettings, error) {
	timeout, err := settings.seconds("timeout", 5, 0.001, 300)
	if err != nil {
		return tcpTargetSettings{}, err
	}
	port, err := settings.integer("port", 80, 1, 65535)
	if err != nil {
		return tcpTargetSettings{}, err
	}
	return tcpTargetSettings{timeout: timeout, port: port}, nil
}

// timeTCPConnection times one TCP connection to the host, from the start of
// the handshake until it completes. The host is resolved before the timing
// starts.
func timeTCPConnection(ctx context.Context, addresses *resolveCache, host string, settings tcpTargetSettings) (time.Duration, string, error) {
	address, err := addresses.resolve(ctx, host)
	if err != nil {
		return 0, "", err
	}
	hostAndPort := net.JoinHostPort(address.String(), strconv.Itoa(settings.port))
	dialer := net.Dialer{Timeout: settings.timeout}
	startedAt := time.Now()
	connection, err := dialer.DialContext(ctx, "tcp", hostAndPort)
	elapsed := time.Since(startedAt)
	if err != nil {
		return 0, hostAndPort, fmt.Errorf("connect to %s: %w", hostAndPort, err)
	}
	// The error from Close is ignored, because the connection was opened
	// only to time it.
	_ = connection.Close()
	return elapsed, hostAndPort, nil
}
