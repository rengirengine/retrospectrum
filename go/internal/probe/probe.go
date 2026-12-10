// Package probe measures round-trip times. A round sends the configured
// number of pings to all targets of one probe. The result contains
// the round-trip time of each ping in seconds, or NaN when a reply to the
// ping did not arrive.
//
// The probe types other than ICMP and ICMPv6 have the names of SmokePing's
// probes. Therefore, users can use existing SmokePing configurations
// without changes.
//
//	ICMP, ICMPv6    native echo requests, without an external program
//	FPing, FPing6   the external fping program, invoked as in SmokePing
//	TCPPing         time to complete a TCP connection
//	DNS             time until the answer to a DNS query arrives
//	Curl            time to fetch a URL completely with Go's HTTP client
package probe

// This file contains the list of probe types and the code that measures a
// round with any of them.

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"retrospectrum/internal/suggest"
)

// MaximumPingsPerTarget is the largest number of pings to one target in one
// round.
const MaximumPingsPerTarget = 1000

// Target is one host to measure. Settings contains the target-level values of
// settings that may be set per target (for example "port" for TCPPing).
type Target struct {
	Identifier string
	Host       string
	Settings   Settings
}

// RoundRequest is the input of RunRound for one measurement round.
type RoundRequest struct {
	ProbeType      string
	PingsPerTarget int
	ProbeSettings  Settings
	Targets        []Target
}

// TargetRoundResult is the result of a round for one target.
type TargetRoundResult struct {
	TargetIdentifier string
	// ProbedAddress is the address that was measured. It is an IP address
	// for ICMP, host:port for TCPPing and DNS, and a URL for Curl. It is the
	// target's host for FPing, because fping resolves host names itself. The
	// exception is GatewayHost. Its address is passed to fping.
	// ProbedAddress is empty when ICMP or TCPPing could not resolve the
	// host, DNS could not resolve the server or Curl could not resolve
	// GatewayHost. ICMP also leaves it empty when the round would exceed its
	// limit of echo requests. It is the URL for Curl even when the request
	// failed.
	ProbedAddress string
	// RoundTripTimesSeconds has PingsPerTarget entries, in the order in
	// which the pings were sent. The entry of a ping is NaN when a valid
	// reply to it did not arrive within the timeout.
	RoundTripTimesSeconds []float64
	// ErrorMessage is the reason why pings were lost, such as a failed name
	// resolution or a refused connection. It is empty when such a reason is
	// not known, as with unanswered echo requests.
	ErrorMessage string
}

// RoundResult is the result of a whole round.
type RoundResult struct {
	ProbeType  string
	StartedAt  time.Time
	FinishedAt time.Time
	Targets    []TargetRoundResult
	// Notes contain details of how the round was measured, such as the kind
	// of ICMP socket that was used. `retro ping` prints them above its
	// table.
	Notes []string
}

// SettingDescription is the documentation of one setting of a probe type.
type SettingDescription struct {
	Name             string
	SettableOnTarget bool   // false when allowed only in the probe section
	DefaultValue     string // "" when the setting does not have a default
	Unit             string // "seconds", "bytes", or "" for values without a unit
	Meaning          string // the purpose of the setting
}

// TypeDescription is the documentation of a probe type.
type TypeDescription struct {
	Type     string
	Summary  string
	Settings []SettingDescription
}

// TargetSettingNames returns the names of the settings that may be set per
// target, in the order of Settings.
func (description TypeDescription) TargetSettingNames() []string {
	var names []string
	for _, setting := range description.Settings {
		if setting.SettableOnTarget {
			names = append(names, setting.Name)
		}
	}
	return names
}

// roundMeasurer measures the rounds of one probe. Each probe type has its
// own roundMeasurer. The measurer is built after the settings of the probe
// and of its targets have been checked. measureRound returns the results of
// the targets in their order, together with the notes of the round.
type roundMeasurer interface {
	measureRound(ctx context.Context, pingsPerTarget int) ([]TargetRoundResult, []string)
}

// probeType contains the documentation of one probe type and the function
// that builds the roundMeasurer of a probe of that type.
type probeType struct {
	description TypeDescription
	// build returns a ready roundMeasurer after it checks the values of the
	// settings of the probe and of its targets.
	build func(probeSettings Settings, targets []Target) (roundMeasurer, error)
}

// newMeasurer returns the roundMeasurer of a probe of this type. It checks
// the names of the settings of the probe and of its targets before build
// checks their values.
func (selectedType probeType) newMeasurer(probeSettings Settings, targets []Target) (roundMeasurer, error) {
	err := selectedType.description.checkSettingNames(probeSettings, targets)
	if err != nil {
		return nil, err
	}
	return selectedType.build(probeSettings, targets)
}

// allProbeTypes returns all probe types in the order of the table in the
// package documentation.
func allProbeTypes() []probeType {
	return []probeType{
		icmpProbeType("ICMP", 4),
		icmpProbeType("ICMPv6", 6),
		fpingProbeType("FPing", 4),
		fpingProbeType("FPing6", 6),
		tcpPingProbeType(),
		dnsProbeType(),
		curlProbeType(),
	}
}

// probeTypesByName is the table of probe types by name. It is read without
// a lock, because it never changes after the program starts.
var probeTypesByName = indexProbeTypesByName(allProbeTypes())

// indexProbeTypesByName builds the table of probe types by name.
func indexProbeTypesByName(probeTypes []probeType) map[string]probeType {
	typesByName := map[string]probeType{}
	for _, entry := range probeTypes {
		typesByName[entry.description.Type] = entry
	}
	return typesByName
}

// IsTypeName returns true if a probe type has this name. Names in
// configuration files are case-sensitive, as in SmokePing.
func IsTypeName(name string) bool {
	_, exists := probeTypesByName[name]
	return exists
}

// CanonicalTypeNameIgnoringCase returns the probe type's own spelling of a
// name typed on a command line, such as TCPPing for "tcpping". The second
// result is false when a probe type with that name does not exist.
func CanonicalTypeNameIgnoringCase(name string) (string, bool) {
	for _, candidate := range TypeNames() {
		if strings.EqualFold(candidate, name) {
			return candidate, true
		}
	}
	return name, false
}

// lookupType returns the probe type with this name. The error message for
// an unknown name contains a suggestion and the list of known types.
func lookupType(name string) (probeType, error) {
	selectedType, exists := probeTypesByName[name]
	if !exists {
		typeNames := TypeNames()
		return probeType{}, fmt.Errorf("unknown probe type %q%s (the known types are %s)",
			name, suggest.DidYouMean(name, typeNames), strings.Join(typeNames, ", "))
	}
	return selectedType, nil
}

// TypeNames returns the names of the probe types in sorted order.
func TypeNames() []string {
	names := make([]string, 0, len(probeTypesByName))
	for name := range probeTypesByName {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

// DescribeType returns the documentation of a probe type.
func DescribeType(name string) (TypeDescription, error) {
	selectedType, err := lookupType(name)
	if err != nil {
		return TypeDescription{}, err
	}
	return selectedType.description, nil
}

// ValidateSettings checks the settings of a probe and of its targets
// without measuring anything. Errors about a single setting have the type
// *SettingError, which contains the name of the setting.
func ValidateSettings(probeTypeName string, probeSettings Settings, targets []Target) error {
	selectedType, err := lookupType(probeTypeName)
	if err != nil {
		return err
	}
	_, err = selectedType.newMeasurer(probeSettings, targets)
	return err
}

// RunRound measures one round. It returns an error only when the request
// or the settings are invalid. Failed pings have the time NaN in the
// result.
func RunRound(ctx context.Context, request RoundRequest) (RoundResult, error) {
	selectedType, err := lookupType(request.ProbeType)
	if err != nil {
		return RoundResult{}, err
	}
	err = checkRoundRequest(request)
	if err != nil {
		return RoundResult{}, err
	}
	measurer, err := selectedType.newMeasurer(request.ProbeSettings, request.Targets)
	if err != nil {
		return RoundResult{}, err
	}
	result := RoundResult{ProbeType: selectedType.description.Type, StartedAt: time.Now()}
	result.Targets, result.Notes = measurer.measureRound(ctx, request.PingsPerTarget)
	result.FinishedAt = time.Now()
	for _, targetResult := range result.Targets {
		// measureRound must return one time per ping. Any other count is a
		// bug in the probe type.
		timeCount := len(targetResult.RoundTripTimesSeconds)
		if timeCount != request.PingsPerTarget {
			panic(fmt.Sprintf("probe type %s must return one round-trip time per ping, but it returned %d for a ping count of %d",
				selectedType.description.Type, timeCount, request.PingsPerTarget))
		}
	}
	return result, nil
}

// checkRoundRequest checks a request before anything is sent. The number
// of pings must be between 1 and MaximumPingsPerTarget. Each target must
// have a host and an identifier that differs from the identifiers of the
// other targets.
func checkRoundRequest(request RoundRequest) error {
	if request.PingsPerTarget < 1 || request.PingsPerTarget > MaximumPingsPerTarget {
		return fmt.Errorf("the number of pings per target must be between 1 and %d (it is %d)", MaximumPingsPerTarget, request.PingsPerTarget)
	}
	seenIdentifiers := map[string]bool{}
	for _, target := range request.Targets {
		if target.Identifier == "" {
			return fmt.Errorf("probe %s has a target with an empty identifier", request.ProbeType)
		}
		if seenIdentifiers[target.Identifier] {
			return fmt.Errorf("target identifier %q appears twice in one round", target.Identifier)
		}
		seenIdentifiers[target.Identifier] = true
		if strings.TrimSpace(target.Host) == "" {
			return fmt.Errorf("target %q does not have a host", target.Identifier)
		}
	}
	return nil
}

// lostRoundTripTimes returns pingCount round-trip times that are all NaN,
// the value of a lost ping. The round-trip time of a successful ping
// replaces its NaN.
func lostRoundTripTimes(pingCount int) []float64 {
	roundTripTimesSeconds := make([]float64, pingCount)
	for index := range roundTripTimesSeconds {
		roundTripTimesSeconds[index] = math.NaN()
	}
	return roundTripTimesSeconds
}

// randomUint16 returns a random number for a DNS query ID or for the first
// ICMP sequence number of a round. The number is 0 if random bytes cannot
// be read. Stray replies are then only slightly more likely to be accepted
// as answers.
func randomUint16() uint16 {
	var randomBytes [2]byte
	_, _ = rand.Read(randomBytes[:])
	return binary.BigEndian.Uint16(randomBytes[:])
}

// sleepOrCancel waits for duration, or less when the round is canceled.
// The result is false when the round has been canceled.
func sleepOrCancel(ctx context.Context, duration time.Duration) bool {
	if duration <= 0 {
		return ctx.Err() == nil
	}
	timer := time.NewTimer(duration)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}
