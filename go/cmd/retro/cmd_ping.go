package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"slices"
	"strconv"
	"strings"

	"retrospectrum/internal/jsonnumber"
	"retrospectrum/internal/measure"
	"retrospectrum/internal/nanstats"
	"retrospectrum/internal/probe"
	"retrospectrum/internal/textfmt"
)

const pingUsage = `usage: retro ping [options] HOST...

This command measures each HOST now, in the same way as a SmokePing round.
It prints the packet loss together with the minimum, median, average,
maximum and standard deviation of the round-trip times. The HOST _gateway is
the router of the network that you are connected to. The exit status is 1
when a HOST did not answer any ping or could not be measured.

options:
  --count N           pings per host (default 5)
  --interval SECONDS  seconds between pings to the same host (default 1)
  --timeout SECONDS   seconds to wait for each reply (default set by the probe)
  --probe TYPE        ICMP (default), ICMPv6, TCPPing, DNS, Curl, FPing, FPing6
  --set NAME=VALUE    any probe setting (repeatable), such as --set port=443 or
                      --set urlformat=https://%host%/ (see retro probes TYPE)
  --json              machine-readable output

examples:
  retro ping 1.1.1.1 8.8.8.8
  retro ping _gateway 1.1.1.1
  retro ping --probe TCPPing --set port=443 example.org
  retro ping --probe Curl --set urlformat=https://%host%/ www.apple.com`

type pingOptions struct {
	hosts               []string
	pingsPerHost        int
	secondsBetweenPings float64
	timeoutSeconds      string   // as written after --timeout (the probe parses it)
	probeTypeName       string   // the spelling of the type, such as "TCPPing" for --probe tcpping
	settingAssignments  []string // NAME=VALUE, one for each --set
	outputJSON          bool
}

// pingResult contains the measurements of one host, for the table of
// `retro ping` and for its --json output.
type pingResult struct {
	Host                             string     `json:"host"`
	ProbedAddress                    string     `json:"probed_address"`
	PingsSent                        int        `json:"pings_sent"`
	PingsLost                        int        `json:"pings_lost"`
	PacketLossPercent                float64    `json:"packet_loss_percent"`
	MinimumRoundTripTimeMilliseconds *float64   `json:"minimum_round_trip_time_milliseconds"`
	MedianRoundTripTimeMilliseconds  *float64   `json:"median_round_trip_time_milliseconds"`
	AverageRoundTripTimeMilliseconds *float64   `json:"average_round_trip_time_milliseconds"`
	MaximumRoundTripTimeMilliseconds *float64   `json:"maximum_round_trip_time_milliseconds"`
	StandardDeviationMilliseconds    *float64   `json:"standard_deviation_milliseconds"`
	RoundTripTimesMilliseconds       []*float64 `json:"round_trip_times_milliseconds"`
	ErrorMessage                     string     `json:"error_message"`
}

// pingDocument is the JSON document of `retro ping --json`. Its keys are
// printed in alphabetical order, because its fields are declared in the
// alphabetical order of their JSON names.
type pingDocument struct {
	Notes     []string     `json:"notes"`
	ProbeType string       `json:"probe_type"`
	Targets   []pingResult `json:"targets"`
}

func runPing(invocation *invocation, arguments []string) int {
	options, problem := parsePingOptions(arguments)
	if problem != nil {
		return printUsageProblem(invocation, pingUsage, problem)
	}
	request, problem := newPingRoundRequest(options)
	if problem != nil {
		return printUsageProblem(invocation, pingUsage, problem)
	}
	if !options.outputJSON {
		fmt.Fprintf(invocation.stdout, "Measuring %s with %s, %s each, %g s apart...\n",
			plural(len(options.hosts), "host"), options.probeTypeName, plural(options.pingsPerHost, "ping"), options.secondsBetweenPings)
	}
	round, err := measureRound(request)
	if err != nil {
		return printFailure(invocation, "%v", err)
	}
	results := newPingResults(options, round)
	if options.outputJSON {
		document := pingDocument{
			Notes:     round.Notes,
			ProbeType: round.ProbeType,
			Targets:   results,
		}
		printStatus := printJSON(invocation, document)
		if printStatus != exitSuccess {
			return printStatus
		}
		return pingExitStatus(results)
	}
	printPingResults(invocation, round.Notes, results)
	return pingExitStatus(results)
}

// pingExitStatus returns exitFailure when a host did not answer any ping,
// so that scripts can detect unreachable hosts. Hosts that could not be
// measured, such as names that cannot be resolved, lose all pings.
func pingExitStatus(results []pingResult) int {
	for _, result := range results {
		if result.PingsLost == result.PingsSent {
			return exitFailure
		}
	}
	return exitSuccess
}

func parsePingOptions(arguments []string) (pingOptions, *usageProblem) {
	flagSet := newFlagSet("ping")
	pingsPerHost := flagSet.Int("count", 5, "")
	secondsBetweenPings := flagSet.Float64("interval", 1, "")
	timeoutSeconds := flagSet.String("timeout", "", "")
	probeTypeName := flagSet.String("probe", "ICMP", "")
	outputJSON := flagSet.Bool("json", false, "")
	var settingAssignments stringList
	flagSet.Var(&settingAssignments, "set", "")
	hosts, problem := parseFlags(flagSet, arguments)
	if problem != nil {
		return pingOptions{}, problem
	}
	if len(hosts) == 0 {
		return pingOptions{}, newUsageProblem("ping requires at least one HOST")
	}
	if *pingsPerHost < 1 || *pingsPerHost > probe.MaximumPingsPerTarget {
		return pingOptions{}, newUsageProblem("--count %d must be between 1 and %d", *pingsPerHost, probe.MaximumPingsPerTarget)
	}
	canonicalProbeTypeName, problem := parseProbeTypeName(*probeTypeName)
	if problem != nil {
		return pingOptions{}, problem
	}
	options := pingOptions{
		hosts:               hosts,
		pingsPerHost:        *pingsPerHost,
		secondsBetweenPings: *secondsBetweenPings,
		timeoutSeconds:      *timeoutSeconds,
		probeTypeName:       canonicalProbeTypeName,
		settingAssignments:  settingAssignments,
		outputJSON:          *outputJSON,
	}
	return options, nil
}

// newPingRoundRequest returns the request for a round in which each host is
// a target. Settings given with --set are passed to the targets when they
// may be set on a target, and to the probe otherwise.
func newPingRoundRequest(options pingOptions) (probe.RoundRequest, *usageProblem) {
	probeSettings := probe.Settings{
		"hostinterval": strconv.FormatFloat(options.secondsBetweenPings, 'f', -1, 64),
	}
	if options.timeoutSeconds != "" {
		probeSettings["timeout"] = options.timeoutSeconds
	}
	targetSettings := probe.Settings{}
	targetSettingNames := describeKnownProbeType(options.probeTypeName).TargetSettingNames()
	for _, settingAssignment := range options.settingAssignments {
		name, value, found := strings.Cut(settingAssignment, "=")
		if !found {
			return probe.RoundRequest{}, newUsageProblem("--set %q must have the form NAME=VALUE", settingAssignment)
		}
		if slices.Contains(targetSettingNames, name) {
			targetSettings[name] = value
		} else {
			probeSettings[name] = value
		}
	}
	request := probe.RoundRequest{
		ProbeType:      options.probeTypeName,
		PingsPerTarget: options.pingsPerHost,
		ProbeSettings:  probeSettings,
	}
	for hostIndex, host := range options.hosts {
		// A host that is given twice becomes two separate targets, because
		// the identifier contains the index.
		target := probe.Target{
			Identifier: fmt.Sprintf("%d:%s", hostIndex, host),
			Host:       host,
			Settings:   targetSettings,
		}
		request.Targets = append(request.Targets, target)
	}
	err := probe.ValidateSettings(options.probeTypeName, probeSettings, request.Targets)
	if err != nil {
		return probe.RoundRequest{}, newUsageProblem("%v", err)
	}
	return request, nil
}

// measureRound measures the round and cancels it on an interrupt
// (Control-C).
func measureRound(request probe.RoundRequest) (probe.RoundResult, error) {
	interruptContext, stopListeningForInterrupt := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stopListeningForInterrupt()
	return probe.RunRound(interruptContext, request)
}

// newPingResults returns a result for each host, in the order of the hosts
// on the command line.
func newPingResults(options pingOptions, round probe.RoundResult) []pingResult {
	var results []pingResult
	for targetIndex, target := range round.Targets {
		results = append(results, newPingResult(options.hosts[targetIndex], options.pingsPerHost, target))
	}
	return results
}

// newPingResult summarizes one host's pings.
func newPingResult(host string, pingsPerHost int, target probe.TargetRoundResult) pingResult {
	summary := measure.Summarize(target.RoundTripTimesSeconds, pingsPerHost)
	roundTripTimesMilliseconds := make([]float64, len(target.RoundTripTimesSeconds))
	for pingIndex, roundTripTimeSeconds := range target.RoundTripTimesSeconds {
		roundTripTimesMilliseconds[pingIndex] = roundTripTimeSeconds * 1000
	}
	statistics := nanstats.Summarize(roundTripTimesMilliseconds)
	result := pingResult{
		Host:                             host,
		ProbedAddress:                    target.ProbedAddress,
		PingsSent:                        pingsPerHost,
		PingsLost:                        summary.LostPings,
		PacketLossPercent:                summary.PacketLossPercent(),
		MinimumRoundTripTimeMilliseconds: jsonnumber.NullWhenNotFinite(statistics.Minimum),
		MedianRoundTripTimeMilliseconds:  jsonnumber.NullWhenNotFinite(summary.MedianSeconds * 1000),
		AverageRoundTripTimeMilliseconds: jsonnumber.NullWhenNotFinite(statistics.Mean()),
		MaximumRoundTripTimeMilliseconds: jsonnumber.NullWhenNotFinite(statistics.Maximum),
		StandardDeviationMilliseconds:    jsonnumber.NullWhenNotFinite(statistics.PopulationStandardDeviation()),
		ErrorMessage:                     target.ErrorMessage,
	}
	// The values are appended one by one so that the slice remains nil when
	// the host does not have any pings. In that case, its JSON value is
	// null.
	for _, roundTripTimeMilliseconds := range roundTripTimesMilliseconds {
		result.RoundTripTimesMilliseconds = append(result.RoundTripTimesMilliseconds, jsonnumber.NullWhenNotFinite(roundTripTimeMilliseconds))
	}
	return result
}

var pingColumns = []textfmt.Column{
	{Title: "host"},
	{Title: "address"},
	{Title: "lost", AlignRight: true},
	{Title: "min", AlignRight: true},
	{Title: "median", AlignRight: true},
	{Title: "avg", AlignRight: true},
	{Title: "max", AlignRight: true},
	{Title: "sd", AlignRight: true},
	{Title: "pings in order (- if lost)"},
}

// printPingResults prints a table with one row per host. The notes of the
// round are printed above the table, while the problems of the hosts are
// printed below it.
func printPingResults(invocation *invocation, notes []string, results []pingResult) {
	for _, note := range notes {
		fmt.Fprintf(invocation.stdout, "(%s)\n", note)
	}
	fmt.Fprintln(invocation.stdout)
	var rows [][]string
	for _, result := range results {
		rows = append(rows, pingRow(result))
	}
	textfmt.Table(invocation.stdout, pingColumns, rows)
	problems := pingProblems(results)
	if len(problems) > 0 {
		fmt.Fprintf(invocation.stdout, "\nproblems:\n%s\n", strings.Join(problems, "\n"))
	}
	fmt.Fprintln(invocation.stdout, "\nAll times are in milliseconds. The median of an even number of round-trip times is the upper "+
		"of the two middle values, as in SmokePing.")
}

func pingRow(result pingResult) []string {
	var roundTripTimes []string
	for _, roundTripTimeMilliseconds := range result.RoundTripTimesMilliseconds {
		roundTripTimes = append(roundTripTimes, millisecondsOrDash(roundTripTimeMilliseconds))
	}
	address := result.ProbedAddress
	if address == "" {
		address = "-"
	}
	return []string{
		result.Host,
		address,
		fmt.Sprintf("%d/%d", result.PingsLost, result.PingsSent),
		millisecondsOrDash(result.MinimumRoundTripTimeMilliseconds),
		millisecondsOrDash(result.MedianRoundTripTimeMilliseconds),
		millisecondsOrDash(result.AverageRoundTripTimeMilliseconds),
		millisecondsOrDash(result.MaximumRoundTripTimeMilliseconds),
		millisecondsOrDash(result.StandardDeviationMilliseconds),
		strings.Join(roundTripTimes, " "),
	}
}

// pingProblems returns the line "  HOST: PROBLEM" for each host that had a
// problem, in sorted order.
func pingProblems(results []pingResult) []string {
	var problems []string
	for _, result := range results {
		if result.ErrorMessage != "" {
			problems = append(problems, fmt.Sprintf("  %s: %s", result.Host, result.ErrorMessage))
		}
	}
	slices.Sort(problems)
	return problems
}
