package main

// This file contains the commands that control retrospectrumd, namely
// start, stop, reload and status.

import (
	"errors"
	"flag"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"retrospectrum/internal/paths"
	"retrospectrum/internal/textfmt"
)

const startUsage = `usage: retro start [--config FILE] [--foreground [--daemon-log]] [--metrics-address IP:PORT]

This command starts retrospectrumd, the measuring daemon, with the
configuration. The daemon serves its API on the daemon socket (see retro
config paths). It writes its log to the daemon log. It rotates that file at
4 MiB into a single .1 copy.

This command asks launchd or systemd to start the daemon with the options
of the service when retro service install has installed the service. The
service manager then restarts the daemon after a failure. Give --config,
--metrics-address or --foreground to start the daemon without the service
manager.

The --foreground option keeps the daemon attached to this terminal. The
daemon then writes its log to the terminal. The --daemon-log option writes
that log and the messages of this command to the daemon log instead. The
daemon stays in the foreground, as launchd and systemd expect. retro service
install starts the daemon in this way at login on macOS.

The daemon also serves GET /metrics over TCP when --metrics-address is
given. Prometheus needs this address because it cannot scrape the daemon
socket. The daemon does not serve any other part of its API on this address.
Only this computer can scrape the metrics at 127.0.0.1:9375. Other computers
can also scrape them at 0.0.0.0:9375.`

const stopUsage = `usage: retro stop

This command asks the daemon to stop and waits until it has stopped.
launchd or systemd starts the daemon again at the next login when retro
service install has installed the service. Run retro service uninstall to
stop that as well.`

const reloadUsage = `usage: retro reload

This command sends the running daemon a request to read its configuration
file again. The daemon continues to measure with the previous configuration
if the new one has errors. This command then prints the errors. Use retro
config check to check the configuration without involving the daemon.`

const statusUsage = `usage: retro status [--json]

This command prints the status of the running daemon. The status contains the
last and next rounds of the probes, as well as the latest median, loss and
active alerts of each target.`

type startOptions struct {
	configurationPath string
	foreground        bool
	// toDaemonLog is true when the output is written to the daemon log. This
	// is the case in the background and with --foreground --daemon-log.
	toDaemonLog bool
	// metricsAddress is the TCP address given to --metrics-address, in the
	// form 127.0.0.1:9375 or [::1]:9375. It is empty when the daemon serves
	// GET /metrics only on its socket.
	metricsAddress string
	// givesDaemonOptions is true when --config or --metrics-address is
	// given. The daemon then starts without the installed service, whose
	// file contains its own options.
	givesDaemonOptions bool
}

func runStart(invocation *invocation, arguments []string) int {
	options, problem := parseStartOptions(invocation, arguments)
	if problem != nil {
		return printUsageProblem(invocation, startUsage, problem)
	}
	// The state directory contains the socket, the logs and the saved
	// alerts. It is created with mode 0700 because only this user should
	// read them.
	err := os.MkdirAll(invocation.paths.StateDirectory.Path, 0o700)
	if err != nil {
		return printFailure(invocation, "%v", err)
	}
	var daemonLog *os.File
	if options.toDaemonLog {
		daemonLog, err = openDaemonLog(invocation.paths.DaemonLogFile.Path)
		if err != nil {
			return printFailure(invocation, "%v", err)
		}
		// The daemon has its own descriptor of the log file. An error from
		// Close is not important, because the file is only appended to.
		defer daemonLog.Close()
	}
	if options.toDaemonLog && options.foreground {
		// launchd discards standard output and standard error. For this
		// reason, the messages of this command are written to the daemon
		// log as well.
		invocation = invocationWritingTo(invocation, daemonLog)
	}
	return startDaemon(invocation, options, daemonLog)
}

// startDaemon starts the daemon after checking that it can start. daemonLog
// is nil when the output of the daemon is written to the terminal.
func startDaemon(invocation *invocation, options startOptions, daemonLog *os.File) int {
	client := newDaemonClient(invocation.paths.DaemonSocket.Path)
	_, err := client.status()
	if err == nil {
		return printFailure(invocation, "the daemon is already running with its API on %s (run `retro status` to see what it is doing)",
			invocation.paths.DaemonSocket.Path)
	}
	_, err = loadConfiguration(invocation, options.configurationPath)
	var missing *missingConfiguration
	if errors.As(err, &missing) {
		return printFailure(invocation, "the daemon was not started: %v", err)
	}
	if err != nil {
		fmt.Fprintf(invocation.stderr, "%v\nthe daemon was not started (fix the configuration first)\n", err)
		return exitFailure
	}
	err = paths.CheckSocketPath(invocation.paths.DaemonSocket.Path, runtime.GOOS)
	if err != nil {
		return printFailure(invocation, "the daemon was not started: %v", err)
	}
	err = checkDaemonProgramExists(invocation.paths.DaemonProgram)
	if err != nil {
		return printFailure(invocation, "%v", err)
	}
	if invocation.executable == "" {
		return printFailure(invocation, "cannot determine the path of this program (retrospectrumd runs it as its worker)")
	}
	if !options.foreground && !options.givesDaemonOptions {
		definition, installed := installedServiceDefinition(invocation)
		if installed {
			return startDaemonWithService(invocation, definition, client)
		}
	}
	if options.metricsAddress != "" {
		err = checkMetricsAddressIsFree(options.metricsAddress)
		if err != nil {
			return printFailure(invocation, "the daemon was not started: %v", err)
		}
	}
	daemonCommand := newDaemonCommand(invocation, options, invocation.executable, daemonLog)
	if options.foreground {
		return runDaemonInForeground(invocation, daemonCommand, daemonLog)
	}
	return startDaemonInBackground(invocation, daemonCommand, daemonLog, client)
}

// checkDaemonProgramExists returns an error when the daemon program does
// not exist at the path that `retro start` uses.
func checkDaemonProgramExists(daemonProgram paths.Location) error {
	_, err := os.Stat(daemonProgram.Path)
	if err != nil {
		return fmt.Errorf("retrospectrumd is not installed at %s (%s). Install it with `make && make install`, or set RETROSPECTRUMD",
			daemonProgram.Path, daemonProgram.ChosenBecause)
	}
	return nil
}

func parseStartOptions(invocation *invocation, arguments []string) (startOptions, *usageProblem) {
	flagSet := newFlagSet("start")
	configurationPath := addConfigurationFlag(invocation, flagSet)
	foreground := flagSet.Bool("foreground", false, "")
	daemonLog := flagSet.Bool("daemon-log", false, "")
	metricsAddress := flagSet.String("metrics-address", "", "")
	problem := parseFlagsWithoutArguments(flagSet, arguments)
	if problem != nil {
		return startOptions{}, problem
	}
	if *daemonLog && !*foreground {
		return startOptions{}, newUsageProblem("--daemon-log requires --foreground (the daemon always writes its log to the daemon log in the background)")
	}
	givesDaemonOptions := false
	flagSet.Visit(func(option *flag.Flag) {
		if option.Name == "config" || option.Name == "metrics-address" {
			givesDaemonOptions = true
		}
	})
	options := startOptions{
		configurationPath:  *configurationPath,
		foreground:         *foreground,
		toDaemonLog:        !*foreground || *daemonLog,
		givesDaemonOptions: givesDaemonOptions,
	}
	if *metricsAddress != "" {
		options.metricsAddress, problem = parseMetricsAddress(*metricsAddress)
		if problem != nil {
			return startOptions{}, problem
		}
	}
	return options, nil
}

// parseMetricsAddress checks the address given to --metrics-address and
// returns it in the form that the daemon reads, such as 127.0.0.1:9375 or
// [::1]:9375. Host names are rejected because the set of computers that can
// scrape the metrics depends on the IP address. Only this computer can
// scrape them at 127.0.0.1. Other computers can also scrape them at
// 0.0.0.0.
func parseMetricsAddress(address string) (string, *usageProblem) {
	host, portText, err := net.SplitHostPort(address)
	if err != nil {
		return "", newUsageProblem("--metrics-address %q is not an IP address with a port, such as 127.0.0.1:9375", address)
	}
	ipAddress := net.ParseIP(host)
	if ipAddress == nil {
		return "", newUsageProblem("--metrics-address %q requires an IP address instead of %q, such as 127.0.0.1 for this computer only or 0.0.0.0 for other computers as well",
			address, host)
	}
	port, err := strconv.Atoi(portText)
	if err != nil || port < 1 || port > 65535 {
		return "", newUsageProblem("--metrics-address %q requires a port from 1 to 65535", address)
	}
	return net.JoinHostPort(ipAddress.String(), strconv.Itoa(port)), nil
}

// checkMetricsAddressIsFree listens briefly on the address of
// --metrics-address. The error is reported by this command instead of in
// the daemon log if another program uses the address or if the address does
// not belong to this computer.
func checkMetricsAddressIsFree(metricsAddress string) error {
	listener, err := net.Listen("tcp", metricsAddress)
	if err != nil {
		return fmt.Errorf("cannot serve GET /metrics on %s (--metrics-address): %w", metricsAddress, err)
	}
	return listener.Close()
}

// openDaemonLog opens the daemon log for appending. The daemon rotates the
// log by copying and truncating it (Retrospectrumd.DaemonLog). This rotation
// is correct only because all writes are appended at the current end of the
// file, including the writes after a truncation.
func openDaemonLog(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
}

// invocationWritingTo returns a copy of the invocation whose standard
// output and standard error are the file.
func invocationWritingTo(invocation *invocation, file *os.File) *invocation {
	redirected := *invocation
	redirected.stdout = file
	redirected.stderr = file
	return &redirected
}

// newDaemonCommand returns the command that runs `retrospectrumd start`.
// The daemon receives the environment of this program together with
// `RETROSPECTRUM_*` variables that contain the paths of the configuration,
// the default data directory, the socket, the event log, the state
// directory and the worker program. The daemon also receives the path of
// the daemon log when its output goes there. It needs the path to rotate
// the log. The path of the notifier app is passed when the app is installed
// on macOS. The address of --metrics-address is always passed.
func newDaemonCommand(invocation *invocation, options startOptions, workerProgram string, daemonLog *os.File) *exec.Cmd {
	stateDirectory := invocation.paths.StateDirectory.Path
	daemonCommand := exec.Command(invocation.paths.DaemonProgram.Path, "start")
	daemonCommand.Env = append(os.Environ(),
		"RETROSPECTRUM_CONFIG="+options.configurationPath,
		"RETROSPECTRUM_DEFAULT_DATA_DIRECTORY="+invocation.paths.DataDirectory.Path,
		"RETROSPECTRUM_DAEMON_SOCKET="+invocation.paths.DaemonSocket.Path,
		"RETROSPECTRUM_EVENT_LOG="+invocation.paths.EventLogFile.Path,
		"RETROSPECTRUM_STATE_DIRECTORY="+stateDirectory,
		"RETROSPECTRUM_WORKER_PROGRAM="+workerProgram,
		// The release writes its temporary files to RELEASE_TMP, whose
		// default is a directory inside the installation.
		"RELEASE_TMP="+stateDirectory,
		// The runtime writes its crash dump to the directory in which retro
		// start was run if this variable is not set.
		"ERL_CRASH_DUMP="+filepath.Join(stateDirectory, "erl_crash.dump"),
	)
	if daemonLog != nil {
		daemonCommand.Env = append(daemonCommand.Env, "RETROSPECTRUM_DAEMON_LOG="+invocation.paths.DaemonLogFile.Path)
	}
	notifierProgram := invocation.paths.NotifierProgram.Path
	if _, err := os.Stat(notifierProgram); err == nil && runtime.GOOS == "darwin" {
		daemonCommand.Env = append(daemonCommand.Env, "RETROSPECTRUM_NOTIFIER_PROGRAM="+notifierProgram)
	}
	// The variable is set even when the address is empty, which overrides
	// any RETROSPECTRUM_METRICS_ADDRESS in the environment of this program.
	// As a result, the daemon listens on TCP only when --metrics-address is
	// given.
	daemonCommand.Env = append(daemonCommand.Env, "RETROSPECTRUM_METRICS_ADDRESS="+options.metricsAddress)
	return daemonCommand
}

// runDaemonInForeground runs the daemon until it stops, attached to this
// terminal or, when daemonLog is not nil, with its output in the daemon
// log.
func runDaemonInForeground(invocation *invocation, daemonCommand *exec.Cmd, daemonLog *os.File) int {
	daemonCommand.Stdin = invocation.stdin
	daemonCommand.Stdout = invocation.stdout
	daemonCommand.Stderr = invocation.stderr
	if daemonLog != nil {
		// The daemon does not read from standard input, which is /dev/null
		// under launchd.
		daemonCommand.Stdin = nil
		daemonCommand.Stdout = daemonLog
		daemonCommand.Stderr = daemonLog
	}
	err := daemonCommand.Run()
	if err != nil {
		return printFailure(invocation, "retrospectrumd: %v", err)
	}
	return exitSuccess
}

// startDaemonInBackground starts the daemon in its own session, with its
// output in the daemon log, so that the daemon continues to run when this
// terminal is closed. Then it waits up to 20 seconds for an answer from the
// daemon. It stops waiting when the daemon exits before it answers, and
// prints the lines that the daemon wrote to its log.
func startDaemonInBackground(invocation *invocation, daemonCommand *exec.Cmd, daemonLog *os.File, client *daemonClient) int {
	logPath := invocation.paths.DaemonLogFile.Path
	logOffsetBytes := fileSizeBytes(daemonLog)
	daemonCommand.Stdout = daemonLog
	daemonCommand.Stderr = daemonLog
	daemonCommand.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	err := daemonCommand.Start()
	if err != nil {
		return printFailure(invocation, "starting %s: %v", invocation.paths.DaemonProgram.Path, err)
	}
	// The daemon runs in its own session. Wait returns only if it exits
	// while this command waits for its answer.
	daemonExited := make(chan error, 1)
	go func() {
		daemonExited <- daemonCommand.Wait()
	}()
	deadline := time.Now().Add(daemonStartSeconds * time.Second)
	for time.Now().Before(deadline) {
		status, err := client.status()
		if err == nil {
			fmt.Fprintf(invocation.stdout, "retrospectrumd is running (process %d), measuring %s. It writes its log to %s.\n",
				status.DaemonProcessID, plural(status.MeasuredTargetCount, "target"), logPath)
			printMetricsAddress(invocation, status)
			return exitSuccess
		}
		select {
		case exitError := <-daemonExited:
			return printEarlyExit(invocation, exitError, logPath, logOffsetBytes)
		case <-time.After(200 * time.Millisecond):
		}
	}
	return printFailure(invocation, "retrospectrumd did not answer within %d seconds (see its log in %s)", daemonStartSeconds, logPath)
}

// daemonStartSeconds is the longest time that `retro start` waits for the
// daemon to answer.
const daemonStartSeconds = 20

// startDaemonWithService asks the service manager to start the installed
// service and waits until the daemon answers.
func startDaemonWithService(invocation *invocation, definition serviceDefinition, client *daemonClient) int {
	err := startInstalledService(definition)
	if err != nil {
		return printFailure(invocation, "%s did not start the installed service: %v", definition.managerName, err)
	}
	deadline := time.Now().Add(daemonStartSeconds * time.Second)
	for time.Now().Before(deadline) {
		status, err := client.status()
		if err == nil {
			fmt.Fprintf(invocation.stdout, "%s started retrospectrumd (process %d) with the service file %s. It measures %s.\n",
				definition.managerName, status.DaemonProcessID, definition.filePath, plural(status.MeasuredTargetCount, "target"))
			printMetricsAddress(invocation, status)
			return exitSuccess
		}
		time.Sleep(200 * time.Millisecond)
	}
	return printFailure(invocation, "%s started the service, but retrospectrumd did not answer within %d seconds. %s",
		definition.managerName, daemonStartSeconds, definition.logAdvice)
}

// maximumEarlyExitLogLines is the largest number of log lines that
// `retro start` prints when the daemon exits during its start.
const maximumEarlyExitLogLines = 10

// printEarlyExit reports a daemon that exited before it answered. It prints
// the last lines that the daemon wrote to its log after logOffsetBytes,
// because they contain the reason.
func printEarlyExit(invocation *invocation, exitError error, logPath string, logOffsetBytes int64) int {
	exitDescription := "exited"
	if exitError != nil {
		exitDescription = exitError.Error()
	}
	fmt.Fprintf(invocation.stderr, "retro: retrospectrumd stopped during its start (%s).\n", exitDescription)
	lines := lastLogLines(logPath, logOffsetBytes, maximumEarlyExitLogLines)
	if len(lines) == 0 {
		fmt.Fprintf(invocation.stderr, "It did not write a reason to its log in %s.\n", logPath)
		return exitFailure
	}
	fmt.Fprintf(invocation.stderr, "It wrote these lines to its log in %s:\n", logPath)
	for _, line := range lines {
		fmt.Fprintf(invocation.stderr, "  %s\n", line)
	}
	return exitFailure
}

// fileSizeBytes returns the size of the file, or 0 when the size is
// unknown.
func fileSizeBytes(file *os.File) int64 {
	information, err := file.Stat()
	if err != nil {
		return 0
	}
	return information.Size()
}

// lastLogLines returns at most maximumLines non-empty lines that were
// written to the log at path after offsetBytes. It returns nil when the
// log cannot be read, because the caller reports the failure without them.
func lastLogLines(path string, offsetBytes int64, maximumLines int) []string {
	content, err := os.ReadFile(path)
	if err != nil || offsetBytes > int64(len(content)) {
		return nil
	}
	var lines []string
	for _, line := range strings.Split(string(content[offsetBytes:]), "\n") {
		trimmed := strings.TrimRight(line, " \t\r")
		if trimmed != "" {
			lines = append(lines, trimmed)
		}
	}
	if len(lines) > maximumLines {
		lines = lines[len(lines)-maximumLines:]
	}
	return lines
}

func runStop(invocation *invocation, arguments []string) int {
	if len(arguments) > 0 {
		return printUsageProblem(invocation, stopUsage, newUsageProblem("stop does not take arguments"))
	}
	socketPath := invocation.paths.DaemonSocket.Path
	err := stopDaemonAndWait(newDaemonClient(socketPath), socketPath)
	if err != nil {
		return printFailure(invocation, "%v", err)
	}
	fmt.Fprintln(invocation.stdout, "retrospectrumd stopped.")
	definition, installed := installedServiceDefinition(invocation)
	if installed {
		fmt.Fprintf(invocation.stdout, "%s starts it again at the next login, because the service is installed. "+
			"Run `retro start` to start it now, or `retro service uninstall` to remove the service.\n", definition.managerName)
	}
	return exitSuccess
}

// daemonStopSeconds is the longest time that `retro stop` waits for the
// daemon to remove its socket.
const daemonStopSeconds = 15

// stopDaemonAndWait asks the daemon to stop and waits until it has removed
// its socket.
func stopDaemonAndWait(client *daemonClient, socketPath string) error {
	err := client.stop()
	if err != nil {
		return err
	}
	deadline := time.Now().Add(daemonStopSeconds * time.Second)
	for time.Now().Before(deadline) {
		_, err = os.Stat(socketPath)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		time.Sleep(200 * time.Millisecond)
	}
	return fmt.Errorf("retrospectrumd acknowledged the stop request but is still running after %d seconds", daemonStopSeconds)
}

func runReload(invocation *invocation, arguments []string) int {
	if len(arguments) > 0 {
		return printUsageProblem(invocation, reloadUsage, newUsageProblem("reload does not take arguments"))
	}
	answer, err := newDaemonClient(invocation.paths.DaemonSocket.Path).reload()
	var refusal *daemonRefusal
	if errors.As(err, &refusal) && refusal.errorMessage != "" {
		return printFailure(invocation, "the configuration was not reloaded: %s", refusal.errorMessage)
	}
	if err != nil {
		return printFailure(invocation, "%v", err)
	}
	fmt.Fprintf(invocation.stdout, "retrospectrumd reloaded %s. It now measures %s with %s.\n",
		answer.ConfigurationPath, plural(answer.MeasuredTargetCount, "target"), plural(answer.ProbeCount, "probe"))
	if len(answer.AddedTargetIdentifiers) > 0 {
		fmt.Fprintf(invocation.stdout, "Added: %s.\n", strings.Join(answer.AddedTargetIdentifiers, ", "))
	}
	if len(answer.RemovedTargetIdentifiers) > 0 {
		fmt.Fprintf(invocation.stdout, "Removed: %s.\n", strings.Join(answer.RemovedTargetIdentifiers, ", "))
	}
	for _, warning := range answer.Warnings {
		fmt.Fprintf(invocation.stdout, "warning: %s\n", warning)
	}
	return exitSuccess
}

type statusOptions struct {
	outputJSON bool
}

func runStatus(invocation *invocation, arguments []string) int {
	options, problem := parseStatusOptions(arguments)
	if problem != nil {
		return printUsageProblem(invocation, statusUsage, problem)
	}
	client := newDaemonClient(invocation.paths.DaemonSocket.Path)
	if options.outputJSON {
		document, err := client.statusDocument()
		if err != nil {
			return printFailure(invocation, "%v", err)
		}
		return printJSON(invocation, document)
	}
	status, err := client.status()
	if err != nil {
		return printFailure(invocation, "%v", err)
	}
	printDaemonStatus(invocation, status)
	return exitSuccess
}

func parseStatusOptions(arguments []string) (statusOptions, *usageProblem) {
	flagSet := newFlagSet("status")
	outputJSON := flagSet.Bool("json", false, "")
	problem := parseFlagsWithoutArguments(flagSet, arguments)
	if problem != nil {
		return statusOptions{}, problem
	}
	options := statusOptions{
		outputJSON: *outputJSON,
	}
	return options, nil
}

var daemonProbeColumns = []textfmt.Column{
	{Title: "probe"},
	{Title: "type"},
	{Title: "step", AlignRight: true},
	{Title: "pings", AlignRight: true},
	{Title: "next round"},
	{Title: "rounds done", AlignRight: true},
}

var daemonTargetColumns = []textfmt.Column{
	{Title: "target"},
	{Title: "last round"},
	{Title: "median ms", AlignRight: true},
	{Title: "loss %", AlignRight: true},
	{Title: "active alerts"},
}

// printDaemonStatus prints the daemon's status for `retro status`, with a
// table of the probes and a table of the targets. The line about the last
// wake is printed only when the computer has slept while the daemon was
// running.
func printDaemonStatus(invocation *invocation, status daemonStatus) {
	fmt.Fprintf(invocation.stdout, "%s (process %d) has been running since %s with the configuration %s.\n",
		daemonName(status), status.DaemonProcessID, localClock(status.StartedAtUnixSeconds), status.ConfigurationPath)
	printVersionMismatch(invocation, status)
	printMetricsAddress(invocation, status)
	if status.LastWake != nil {
		fmt.Fprintf(invocation.stdout, "The computer last woke at %s after it slept for %s.\n",
			localClock(status.LastWake.WokeAtUnixSeconds), describeSleep(status.LastWake.SleptSeconds))
	}
	var probeRows [][]string
	for _, probe := range status.Probes {
		probeRows = append(probeRows, daemonProbeRow(probe))
	}
	fmt.Fprintln(invocation.stdout)
	textfmt.Table(invocation.stdout, daemonProbeColumns, probeRows)
	var targetRows [][]string
	for _, target := range status.Targets {
		targetRows = append(targetRows, daemonTargetRow(target))
	}
	fmt.Fprintln(invocation.stdout)
	textfmt.Table(invocation.stdout, daemonTargetColumns, targetRows)
	problems := daemonProblems(status)
	if len(problems) > 0 {
		fmt.Fprintf(invocation.stdout, "\nproblems:\n%s\n", strings.Join(problems, "\n"))
	}
}

// daemonName returns "retrospectrumd" followed by the version of the daemon
// when the daemon reports it.
func daemonName(status daemonStatus) string {
	if status.DaemonVersion == "" {
		return "retrospectrumd"
	}
	return "retrospectrumd " + status.DaemonVersion
}

// printVersionMismatch prints a line when the daemon runs the worker of
// another retro program version than this one, as after an upgrade.
func printVersionMismatch(invocation *invocation, status daemonStatus) {
	problem := describeVersionMismatch(status)
	if problem != "" {
		fmt.Fprintln(invocation.stdout, problem)
	}
}

// describeVersionMismatch returns a sentence when the daemon runs the
// worker of another retro program version than this one, and an empty
// string otherwise.
func describeVersionMismatch(status daemonStatus) string {
	if status.WorkerVersion == "" || status.WorkerVersion == version {
		return ""
	}
	return fmt.Sprintf("The daemon was started by retro %s, but this retro program is version %s. "+
		"Restart the daemon with `retro stop` and `retro start` to use version %s.", status.WorkerVersion, version, version)
}

// daemonProblems returns the errors of the targets' latest rounds and of
// the probes' failed rounds, one line each.
func daemonProblems(status daemonStatus) []string {
	var problems []string
	for _, probe := range status.Probes {
		if probe.LastRound == nil || probe.LastRound.Succeeded {
			continue
		}
		message := "the daemon did not report a reason"
		if probe.LastRound.ErrorMessage != nil && *probe.LastRound.ErrorMessage != "" {
			message = *probe.LastRound.ErrorMessage
		}
		problems = append(problems, fmt.Sprintf("  probe %s: the round that started at %s failed: %s",
			probe.ProbeName, localClock(probe.LastRound.StartedAtUnixSeconds), message))
	}
	for _, target := range status.Targets {
		if target.ErrorMessage != nil && *target.ErrorMessage != "" {
			problems = append(problems, fmt.Sprintf("  %s: %s", target.TargetIdentifier, *target.ErrorMessage))
		}
	}
	return problems
}

// printMetricsAddress prints the TCP address of GET /metrics. It does not
// print anything when the daemon serves the metrics only on its socket.
func printMetricsAddress(invocation *invocation, status daemonStatus) {
	if status.MetricsAddress == nil {
		return
	}
	fmt.Fprintf(invocation.stdout, "It also serves GET /metrics on %s.\n", *status.MetricsAddress)
}

func daemonProbeRow(probe daemonProbeStatus) []string {
	nextRound := localClock(probe.NextRoundUnixSeconds)
	if probe.RoundInProgress {
		nextRound = "measuring now"
	}
	return []string{
		probe.ProbeName,
		probe.ProbeType,
		strconv.Itoa(probe.StepSeconds) + " s",
		strconv.Itoa(probe.PingsPerRound),
		nextRound,
		strconv.Itoa(probe.RoundsCompleted),
	}
}

func daemonTargetRow(target daemonTargetStatus) []string {
	lastRound := "not measured yet"
	if target.LastRoundUnixSeconds != nil {
		lastRound = localClock(*target.LastRoundUnixSeconds)
	}
	return []string{
		target.TargetIdentifier,
		lastRound,
		millisecondsOrDash(target.MedianRoundTripTimeMilliseconds),
		percentOrDash(target.PacketLossPercent),
		describeActiveAlerts(target),
	}
}

// describeActiveAlerts lists the active alerts of a target with the time at
// which each alert was raised, as in "packetloss since 16:27:39". It
// returns "-" when the target does not have active alerts.
func describeActiveAlerts(target daemonTargetStatus) string {
	if len(target.ActiveAlerts) == 0 {
		if len(target.ActiveAlertNames) == 0 {
			return "-"
		}
		return strings.Join(target.ActiveAlertNames, ", ")
	}
	var descriptions []string
	for _, alert := range target.ActiveAlerts {
		description := alert.AlertName
		if alert.RaisedAtUnixSeconds != nil {
			description += " since " + localClock(*alert.RaisedAtUnixSeconds)
		}
		descriptions = append(descriptions, description)
	}
	return strings.Join(descriptions, ", ")
}

// localClock formats a Unix time in local time. It returns only the time of
// day for moments of today. It returns the date and the time for other
// days.
func localClock(unixSeconds int64) string {
	moment := time.Unix(unixSeconds, 0).Local()
	momentYear, momentMonth, momentDay := moment.Date()
	todayYear, todayMonth, todayDay := time.Now().Date()
	if momentYear == todayYear && momentMonth == todayMonth && momentDay == todayDay {
		return moment.Format("15:04:05")
	}
	return moment.Format("2006-01-02 15:04")
}

// describeSleep formats a number of seconds in the style of the daemon's
// events, such as "3 min 20 s" or "1 h 12 min".
func describeSleep(sleptSeconds int64) string {
	if sleptSeconds < 60 {
		return fmt.Sprintf("%d s", sleptSeconds)
	}
	if sleptSeconds < 3600 {
		return joinTwoUnits(sleptSeconds/60, "min", sleptSeconds%60, "s")
	}
	return joinTwoUnits(sleptSeconds/3600, "h", sleptSeconds%3600/60, "min")
}

// joinTwoUnits returns "3 min 20 s", or "3 min" when the smaller part is 0.
func joinTwoUnits(larger int64, largerUnit string, smaller int64, smallerUnit string) string {
	if smaller == 0 {
		return fmt.Sprintf("%d %s", larger, largerUnit)
	}
	return fmt.Sprintf("%d %s %d %s", larger, largerUnit, smaller, smallerUnit)
}
