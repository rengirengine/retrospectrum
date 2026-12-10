package probe

// FPing and FPing6 run the external fping program as SmokePing runs it.

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// fpingProbeType returns the probe type that runs the fping program over
// one IP version. The type is FPing for IPv4 and FPing6 for IPv6.
func fpingProbeType(name string, ipVersion int) probeType {
	summary := fmt.Sprintf("Runs the external fping program over IPv%d with SmokePing's arguments (`fping -C <pings> -q -B1 -r1%s ...`).",
		ipVersion, fpingIPVersionOption(ipVersion))
	return probeType{
		description: TypeDescription{
			Type:    name,
			Summary: summary,
			Settings: []SettingDescription{
				{Name: "binary", DefaultValue: "fping (from PATH)", Meaning: "path of the fping program"},
				{Name: "timeout", DefaultValue: "1.5", Unit: "seconds", Meaning: "seconds fping waits for each reply (fping -t)"},
				{Name: "hostinterval", DefaultValue: "1", Unit: "seconds", Meaning: "seconds between pings to the same target (fping -p)"},
				{Name: "mininterval", DefaultValue: "0.01", Unit: "seconds", Meaning: "minimum seconds between any two packets (fping -i)"},
				{Name: "packetsize", DefaultValue: "56", Unit: "bytes", Meaning: "bytes of payload per echo request (fping -b)"},
				{Name: "tos", DefaultValue: "0", Meaning: "type-of-service byte (fping -O), not passed when it is 0"},
				{Name: "sourceaddress", DefaultValue: "", Meaning: "local address to send from (fping -S), not passed when empty"},
				{Name: "blazemode", DefaultValue: "no", Meaning: "send one extra ping and discard the first (to prepare the ARP cache and the NAT state)"},
			},
		},
		build: func(probeSettings Settings, targets []Target) (roundMeasurer, error) {
			return buildFPingProber(ipVersion, probeSettings, targets)
		},
	}
}

// fpingIPVersionOption returns fping's command-line option for the IP
// version, as it is written in the summary of a probe type. It is " -6"
// for IPv6. It is empty for IPv4, because IPv4 is fping's default.
func fpingIPVersionOption(ipVersion int) string {
	if ipVersion == 6 {
		return " -6"
	}
	return ""
}

// fpingProber measures the rounds of one FPing or FPing6 probe.
type fpingProber struct {
	targets       []Target
	binary        string
	ipVersion     int
	timeout       time.Duration
	hostInterval  time.Duration
	minInterval   time.Duration
	payloadBytes  int
	typeOfService int
	sourceAddress string
	blazeMode     bool
}

// buildFPingProber returns the prober of an fping probe after it checks the
// values of the probe's settings. The targets of fping probes do not have
// settings of their own.
func buildFPingProber(ipVersion int, probeSettings Settings, targets []Target) (roundMeasurer, error) {
	prober := &fpingProber{targets: targets, ipVersion: ipVersion}
	var err error
	prober.binary, err = fpingBinary(probeSettings)
	if err != nil {
		return nil, err
	}
	prober.timeout, err = probeSettings.seconds("timeout", 1.5, 0.001, 60)
	if err != nil {
		return nil, err
	}
	prober.hostInterval, err = probeSettings.seconds("hostinterval", 1, 0.001, 3600)
	if err != nil {
		return nil, err
	}
	prober.minInterval, err = probeSettings.seconds("mininterval", 0.01, 0.001, 10)
	if err != nil {
		return nil, err
	}
	prober.payloadBytes, err = probeSettings.integer("packetsize", 56, 0, 65507)
	if err != nil {
		return nil, err
	}
	prober.typeOfService, err = probeSettings.integer("tos", 0, 0, 255)
	if err != nil {
		return nil, err
	}
	prober.sourceAddress = probeSettings.text("sourceaddress", "")
	prober.blazeMode, err = probeSettings.boolean("blazemode", false)
	if err != nil {
		return nil, err
	}
	err = checkGatewayIPVersion(ipVersion, targets)
	if err != nil {
		return nil, err
	}
	return prober, nil
}

// fpingBinary returns the path of the fping program to run. The path is
// the value of the binary setting. That value must be an executable file.
// The result is the fping program in PATH if binary is not set.
func fpingBinary(probeSettings Settings) (string, error) {
	binary, isSet := probeSettings["binary"]
	if !isSet {
		path, err := exec.LookPath("fping")
		if err != nil {
			return "", newSettingError("binary", "fping is not in PATH. Install it (brew install fping, apt install fping, pkg_add fping on OpenBSD, pkg install fping on FreeBSD or pkgin install fping on NetBSD), set binary = /path/to/fping, or use the native ICMP probe")
		}
		return path, nil
	}
	fileInfo, err := os.Stat(binary)
	if err != nil || fileInfo.IsDir() || fileInfo.Mode()&0o111 == 0 {
		return "", newSettingError("binary", "setting binary = %q: not an executable file", binary)
	}
	return binary, nil
}

// wholeMilliseconds formats a duration as a whole number of milliseconds,
// the unit of fping's time options. Fractions of a millisecond are dropped.
func wholeMilliseconds(duration time.Duration) string {
	return strconv.FormatInt(duration.Milliseconds(), 10)
}

// arguments returns the command-line arguments that SmokePing's FPing
// probe passes to fping.
func (prober *fpingProber) arguments(pingsPerTarget int, hosts []string) []string {
	pingCount := pingsPerTarget
	if prober.blazeMode {
		// Blaze mode adds one ping. Its time is discarded.
		pingCount++
	}
	fpingArguments := []string{
		"-C", strconv.Itoa(pingCount),
		"-q",
		"-B1",
		"-r1",
		"-i" + wholeMilliseconds(prober.minInterval),
		"-p" + wholeMilliseconds(prober.hostInterval),
		"-b" + strconv.Itoa(prober.payloadBytes),
		"-t" + wholeMilliseconds(prober.timeout),
	}
	if prober.sourceAddress != "" {
		fpingArguments = append(fpingArguments, "-S"+prober.sourceAddress)
	}
	if prober.typeOfService != 0 {
		fpingArguments = append(fpingArguments, "-O"+strconv.Itoa(prober.typeOfService))
	}
	if prober.ipVersion == 6 {
		fpingArguments = append(fpingArguments, "-6")
	}
	return append(fpingArguments, hosts...)
}

// fpingSummaryLine matches a line such as "host : 10.1 - 12.3". fping -C -q
// writes such a line to stderr for each host.
var fpingSummaryLine = regexp.MustCompile(`^(\S+)\s*:\s*(.*)$`)

// measureRound runs fping once for all targets of the round. Targets with
// the same host have the same times, because each host is passed to fping
// only once.
func (prober *fpingProber) measureRound(ctx context.Context, pingsPerTarget int) ([]TargetRoundResult, []string) {
	results := make([]TargetRoundResult, len(prober.targets))
	var hosts []string
	targetIndexesByHost := map[string][]int{}
	for targetIndex, target := range prober.targets {
		results[targetIndex] = TargetRoundResult{
			TargetIdentifier:      target.Identifier,
			ProbedAddress:         target.Host,
			RoundTripTimesSeconds: lostRoundTripTimes(pingsPerTarget),
		}
		host := target.Host
		if host == GatewayHost {
			// fping cannot resolve _gateway itself. Therefore, the gateway's
			// address is passed to it.
			address, err := resolveHost(ctx, host, prober.ipVersion)
			if err != nil {
				results[targetIndex].ErrorMessage = err.Error()
				continue
			}
			host = address.String()
			results[targetIndex].ProbedAddress = host
		}
		_, isListed := targetIndexesByHost[host]
		if !isListed {
			hosts = append(hosts, host)
		}
		targetIndexesByHost[host] = append(targetIndexesByHost[host], targetIndex)
	}
	fpingArguments := prober.arguments(pingsPerTarget, hosts)
	notes := []string{fmt.Sprintf("ran %s %s", prober.binary, strings.Join(fpingArguments, " "))}
	timeLimit := time.Duration(pingsPerTarget+1)*prober.hostInterval + prober.timeout + 5*time.Second
	outcome := prober.runFPing(ctx, fpingArguments, timeLimit)
	if outcome.timedOut {
		message := fmt.Sprintf("fping did not finish within %v and was killed", timeLimit)
		for targetIndex := range results {
			results[targetIndex].ErrorMessage = message
		}
		return results, append(notes, message)
	}
	answeredHosts := prober.recordTimes(outcome.standardError, targetIndexesByHost, results)
	for _, host := range hosts {
		if answeredHosts[host] {
			continue
		}
		message := "fping did not report a result for " + host
		if outcome.exitError != nil {
			message = fmt.Sprintf("%s (%v)", message, outcome.exitError)
		}
		for _, targetIndex := range targetIndexesByHost[host] {
			if results[targetIndex].ErrorMessage == "" {
				results[targetIndex].ErrorMessage = message
			}
		}
	}
	return results, notes
}

// fpingOutcome is the result of a run of fping.
type fpingOutcome struct {
	// standardError is everything that fping wrote to stderr. fping writes
	// its times there with -C -q.
	standardError string
	// exitError is nil when fping exited with status 0.
	exitError error
	// timedOut is true when fping ran longer than the time limit of the
	// round and was killed.
	timedOut bool
}

// runFPing runs fping in its own process group. Killing the group after
// timeLimit then also kills all processes that fping started. runFPing
// stops waiting for fping's output one second after the kill.
func (prober *fpingProber) runFPing(ctx context.Context, fpingArguments []string, timeLimit time.Duration) fpingOutcome {
	runContext, cancel := context.WithTimeout(ctx, timeLimit)
	defer cancel()
	command := exec.CommandContext(runContext, prober.binary, fpingArguments...)
	command.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	command.Cancel = func() error {
		return syscall.Kill(-command.Process.Pid, syscall.SIGKILL)
	}
	command.WaitDelay = time.Second
	var standardError bytes.Buffer
	command.Stderr = &standardError
	exitError := command.Run()
	outcome := fpingOutcome{
		standardError: standardError.String(),
		exitError:     exitError,
		timedOut:      errors.Is(runContext.Err(), context.DeadlineExceeded),
	}
	return outcome
}

// recordTimes copies the times in fping's summary lines, such as
// "host : 10.1 - 12.3", into the results of the targets of each host. It
// returns the hosts for which it read times. Lines about a host without
// times contain a message from fping. That message becomes the error
// message of the host's targets.
func (prober *fpingProber) recordTimes(standardError string, targetIndexesByHost map[string][]int,
	results []TargetRoundResult) map[string]bool {
	answeredHosts := map[string]bool{}
	for _, line := range strings.Split(standardError, "\n") {
		match := fpingSummaryLine.FindStringSubmatch(strings.TrimSpace(line))
		if match == nil {
			continue
		}
		host := match[1]
		targetIndexes, isKnown := targetIndexesByHost[host]
		if !isKnown {
			continue
		}
		roundTripTimesSeconds, isSummary := parseFPingTimes(strings.Fields(match[2]))
		if !isSummary {
			for _, targetIndex := range targetIndexes {
				results[targetIndex].ErrorMessage = "fping: " + strings.TrimSpace(line)
			}
			continue
		}
		if prober.blazeMode && len(roundTripTimesSeconds) > 0 {
			// The first ping is sent only to prepare the ARP cache and the
			// NAT state.
			roundTripTimesSeconds = roundTripTimesSeconds[1:]
		}
		answeredHosts[host] = true
		for _, targetIndex := range targetIndexes {
			// copy writes at most one time per ping of the round. The
			// remaining pings stay lost if fping reported fewer times.
			copy(results[targetIndex].RoundTripTimesSeconds, roundTripTimesSeconds)
		}
	}
	return answeredHosts
}

// parseFPingTimes converts fping's times, such as "10.1 - 12.3", from
// milliseconds to seconds. Lost pings appear as "-" in fping's output and
// as NaN in the result. It returns false when the fields contain a message
// instead of times.
func parseFPingTimes(fields []string) ([]float64, bool) {
	if len(fields) == 0 {
		return nil, false
	}
	roundTripTimesSeconds := make([]float64, len(fields))
	for index, field := range fields {
		if field == "-" {
			roundTripTimesSeconds[index] = math.NaN()
			continue
		}
		milliseconds, err := strconv.ParseFloat(field, 64)
		if err != nil || milliseconds < 0 {
			return nil, false
		}
		roundTripTimesSeconds[index] = milliseconds / 1000
	}
	return roundTripTimesSeconds, true
}
