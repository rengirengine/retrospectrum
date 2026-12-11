package probe

// DNS measures the time until a DNS server answers a query.

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"time"
)

// dnsRecordType is the record type (QTYPE) in the question of a DNS query.
type dnsRecordType uint16

// These are the DNS record types that the probe can query.
const (
	dnsTypeA     dnsRecordType = 1
	dnsTypeNS    dnsRecordType = 2
	dnsTypeCNAME dnsRecordType = 5
	dnsTypeSOA   dnsRecordType = 6
	dnsTypePTR   dnsRecordType = 12
	dnsTypeMX    dnsRecordType = 15
	dnsTypeTXT   dnsRecordType = 16
	dnsTypeAAAA  dnsRecordType = 28
	dnsTypeSRV   dnsRecordType = 33
)

// dnsRecordTypeNames contains the allowed values of the recordtype setting.
// They appear in this order in the error message about a wrong value.
var dnsRecordTypeNames = []string{"A", "AAAA", "NS", "MX", "TXT", "SOA", "CNAME", "PTR", "SRV"}

// dnsRecordTypesByName is the table of record types by name.
var dnsRecordTypesByName = map[string]dnsRecordType{
	"A":     dnsTypeA,
	"NS":    dnsTypeNS,
	"CNAME": dnsTypeCNAME,
	"SOA":   dnsTypeSOA,
	"PTR":   dnsTypePTR,
	"MX":    dnsTypeMX,
	"TXT":   dnsTypeTXT,
	"AAAA":  dnsTypeAAAA,
	"SRV":   dnsTypeSRV,
}

// dnsResponseCode is the RCODE of a DNS response.
type dnsResponseCode byte

// dnsResponseCodeNoError is NOERROR, the response code when the server
// answered the query without an error.
const dnsResponseCodeNoError dnsResponseCode = 0

// dnsResponseCodeNames contains the names of the response codes that
// servers commonly return.
var dnsResponseCodeNames = map[dnsResponseCode]string{
	0: "NOERROR",
	1: "FORMERR",
	2: "SERVFAIL",
	3: "NXDOMAIN",
	4: "NOTIMP",
	5: "REFUSED",
}

// dnsHeaderBytes is the length of the header of a DNS message.
const dnsHeaderBytes = 12

// dnsProbeType returns the probe type that times DNS queries.
func dnsProbeType() probeType {
	pinger := perTargetPinger[dnsTargetSettings]{
		description: TypeDescription{
			Type:    "DNS",
			Summary: "Measures how long a DNS query takes. The target host handles the query unless you specify a different server.",
			Settings: append(perTargetSettings("5"),
				SettingDescription{Name: "lookup", SettableOnTarget: true, DefaultValue: ".", Meaning: "name to query"},
				SettingDescription{Name: "recordtype", SettableOnTarget: true, DefaultValue: "A", Meaning: "record type to query (A, AAAA, NS, MX, TXT, SOA, CNAME, PTR or SRV)"},
				SettingDescription{Name: "server", SettableOnTarget: true, DefaultValue: "", Meaning: "DNS server to query (the target's host when empty)"},
				SettingDescription{Name: "port", SettableOnTarget: true, DefaultValue: "53", Meaning: "DNS server port"},
				SettingDescription{Name: "protocol", SettableOnTarget: true, DefaultValue: "udp", Meaning: "udp or tcp (the tcp time includes opening the connection)"},
				SettingDescription{Name: "require_noerror", SettableOnTarget: true, DefaultValue: "no", Meaning: "count pings as lost when the response code is not NOERROR (for example NXDOMAIN or SERVFAIL)"},
			),
		},
		method:              "DNS queries",
		parseTargetSettings: parseDNSTargetSettings,
		ping:                timeDNSQuery,
	}
	return pinger.probeType()
}

// dnsTargetSettings contains the checked settings of one target.
type dnsTargetSettings struct {
	timeout        time.Duration
	lookup         string
	recordType     dnsRecordType
	server         string
	port           int
	protocol       string
	requireNoError bool
}

// parseDNSTargetSettings reads the settings of one target.
func parseDNSTargetSettings(settings Settings) (dnsTargetSettings, error) {
	timeout, err := settings.seconds("timeout", 5, 0.001, 300)
	if err != nil {
		return dnsTargetSettings{}, err
	}
	lookup := settings.text("lookup", ".")
	_, err = encodeDNSQuery(0, lookup, dnsTypeA)
	if err != nil {
		return dnsTargetSettings{}, newSettingError("lookup", "setting lookup = %q: %v", lookup, err)
	}
	recordTypeName, err := settings.choice("recordtype", "A", dnsRecordTypeNames)
	if err != nil {
		return dnsTargetSettings{}, err
	}
	port, err := settings.integer("port", 53, 1, 65535)
	if err != nil {
		return dnsTargetSettings{}, err
	}
	protocol, err := settings.choice("protocol", "udp", []string{"udp", "tcp"})
	if err != nil {
		return dnsTargetSettings{}, err
	}
	requireNoError, err := settings.boolean("require_noerror", false)
	if err != nil {
		return dnsTargetSettings{}, err
	}
	targetSettings := dnsTargetSettings{
		timeout:        timeout,
		lookup:         lookup,
		recordType:     dnsRecordTypesByName[recordTypeName],
		server:         settings.text("server", ""),
		port:           port,
		protocol:       protocol,
		requireNoError: requireNoError,
	}
	return targetSettings, nil
}

// timeDNSQuery times one query to the DNS server. The server is the value
// of the server setting. The host itself is the server if that setting is
// empty.
func timeDNSQuery(ctx context.Context, serverAddresses *resolveCache, host string, settings dnsTargetSettings) (time.Duration, string, error) {
	serverHost := settings.server
	if serverHost == "" {
		serverHost = host
	}
	serverAddress, err := serverAddresses.resolve(ctx, serverHost)
	if err != nil {
		return 0, "", err
	}
	hostAndPort := net.JoinHostPort(serverAddress.String(), strconv.Itoa(settings.port))
	roundTripTime, responseCode, err := queryDNS(ctx, settings, hostAndPort)
	if err != nil {
		return 0, hostAndPort, err
	}
	if settings.requireNoError && responseCode != dnsResponseCodeNoError {
		return 0, hostAndPort, fmt.Errorf("server %s answered %s for %s (require_noerror = yes)",
			hostAndPort, dnsResponseCodeName(responseCode), settings.lookup)
	}
	return roundTripTime, hostAndPort, nil
}

// dnsResponseCodeName returns the name of a response code, or its number
// when the code does not have a name.
func dnsResponseCodeName(responseCode dnsResponseCode) string {
	name, isNamed := dnsResponseCodeNames[responseCode]
	if isNamed {
		return name
	}
	return "RCODE " + strconv.Itoa(int(responseCode))
}

// queryDNS sends one query to the server at address, over UDP or TCP
// according to the protocol setting. It returns the time that the answer
// took, together with its response code.
func queryDNS(ctx context.Context, targetSettings dnsTargetSettings, address string) (time.Duration, dnsResponseCode, error) {
	queryID := randomUint16()
	query, err := encodeDNSQuery(queryID, targetSettings.lookup, targetSettings.recordType)
	if err != nil {
		return 0, 0, err
	}
	if targetSettings.protocol == "tcp" {
		return queryDNSOverTCP(ctx, address, query, queryID, targetSettings.timeout)
	}
	return queryDNSOverUDP(ctx, address, query, queryID, targetSettings.timeout)
}

// queryDNSOverTCP times a query over TCP, from the start of the connection
// until the whole answer has been read. The whole exchange must complete
// within timeout.
func queryDNSOverTCP(ctx context.Context, address string, query []byte, queryID uint16,
	timeout time.Duration) (time.Duration, dnsResponseCode, error) {
	startedAt := time.Now()
	deadline := startedAt.Add(timeout)
	dialer := net.Dialer{Deadline: deadline}
	connection, err := dialer.DialContext(ctx, "tcp", address)
	if err != nil {
		return 0, 0, fmt.Errorf("connect to %s: %w", address, err)
	}
	defer connection.Close()
	err = connection.SetDeadline(deadline)
	if err != nil {
		return 0, 0, err
	}
	// A length precedes each DNS message over TCP.
	message := binary.BigEndian.AppendUint16(nil, uint16(len(query)))
	message = append(message, query...)
	_, err = connection.Write(message)
	if err != nil {
		return 0, 0, err
	}
	var lengthBytes [2]byte
	_, err = io.ReadFull(connection, lengthBytes[:])
	if err != nil {
		return 0, 0, fmt.Errorf("server %s did not answer: %w", address, err)
	}
	response := make([]byte, binary.BigEndian.Uint16(lengthBytes[:]))
	_, err = io.ReadFull(connection, response)
	if err != nil {
		return 0, 0, fmt.Errorf("server %s sent an incomplete answer: %w", address, err)
	}
	elapsed := time.Since(startedAt)
	responseCode, err := checkDNSResponse(response, queryID)
	return elapsed, responseCode, err
}

// queryDNSOverUDP sends the query and waits until timeout for the response
// with its query ID. Other messages that arrive, such as late answers or
// spoofing attempts, are ignored.
func queryDNSOverUDP(ctx context.Context, address string, query []byte, queryID uint16,
	timeout time.Duration) (time.Duration, dnsResponseCode, error) {
	deadline := time.Now().Add(timeout)
	var dialer net.Dialer
	connection, err := dialer.DialContext(ctx, "udp", address)
	if err != nil {
		return 0, 0, err
	}
	defer connection.Close()
	err = connection.SetDeadline(deadline)
	if err != nil {
		return 0, 0, err
	}
	startedAt := time.Now()
	_, err = connection.Write(query)
	if err != nil {
		return 0, 0, err
	}
	buffer := make([]byte, 65535)
	for {
		byteCount, err := connection.Read(buffer)
		if err != nil {
			return 0, 0, fmt.Errorf("server %s did not answer within %v: %w", address, timeout, err)
		}
		elapsed := time.Since(startedAt)
		responseCode, err := checkDNSResponse(buffer[:byteCount], queryID)
		if err == nil {
			return elapsed, responseCode, nil
		}
		// Messages that are not the answer to this query are ignored.
	}
}

// checkDNSResponse checks that a message is the response to the query with
// queryID. It returns the response code of the message.
func checkDNSResponse(response []byte, queryID uint16) (dnsResponseCode, error) {
	if len(response) < dnsHeaderBytes {
		return 0, errors.New("DNS response shorter than its 12-byte header")
	}
	if binary.BigEndian.Uint16(response) != queryID {
		return 0, errors.New("DNS response for another query ID")
	}
	isResponse := response[2]&0x80 != 0 // the QR bit
	if !isResponse {
		return 0, errors.New("DNS message is not a response")
	}
	return dnsResponseCode(response[3] & 0x0f), nil // the low four bits
}

// encodeDNSQuery builds a recursive query for one question of class IN.
func encodeDNSQuery(queryID uint16, name string, recordType dnsRecordType) ([]byte, error) {
	if name == "" {
		return nil, errors.New("empty name (use \".\" for the root)")
	}
	message := make([]byte, dnsHeaderBytes, dnsHeaderBytes+len(name)+6)
	binary.BigEndian.PutUint16(message[0:], queryID)
	binary.BigEndian.PutUint16(message[2:], 0x0100) // recursion desired
	binary.BigEndian.PutUint16(message[4:], 1)      // one question
	if name != "." {
		for _, label := range strings.Split(strings.TrimSuffix(name, "."), ".") {
			if label == "" {
				return nil, errors.New("empty label (two consecutive dots)")
			}
			if len(label) > 63 {
				return nil, fmt.Errorf("label %q is longer than 63 bytes", label)
			}
			message = append(message, byte(len(label)))
			message = append(message, label...)
		}
	}
	message = append(message, 0)
	if len(message)-dnsHeaderBytes > 255 {
		return nil, errors.New("name is longer than 255 bytes")
	}
	message = binary.BigEndian.AppendUint16(message, uint16(recordType))
	message = binary.BigEndian.AppendUint16(message, 1) // class IN
	return message, nil
}
