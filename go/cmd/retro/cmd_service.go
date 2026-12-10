package main

// This file contains `retro service` and its subcommands install and
// uninstall, which register the daemon with launchd on macOS and with
// systemd on Linux.

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
)

const serviceUsage = `usage: retro service install [--config FILE] [--metrics-address IP:PORT] [--dry-run]
       retro service uninstall [--dry-run]

These commands register retrospectrumd with the service manager of the
operating system. The service manager starts the daemon at login and
restarts it when it stops unexpectedly. The install subcommand writes a
LaunchAgent for launchd to ~/Library/LaunchAgents on macOS. It writes a user
unit for systemd to ~/.config/systemd/user on Linux, or to
$XDG_CONFIG_HOME/systemd/user when XDG_CONFIG_HOME is set. Other systems are
not supported.

The service runs this retro program with the absolute path of the
configuration file. It also receives PATH and the XDG, RETROSPECTRUMD and
RETROSPECTRUM_NOTIFIER variables of this shell. The daemon then finds the
same files and programs as your commands. Run install again after you move
retro or change these variables.

The install subcommand checks the configuration before it changes anything.
It stops a daemon that already runs outside the service manager, because
the service cannot start a second daemon. Run either subcommand with
--dry-run to print the file and the commands of the service manager
without changing anything.`

// serviceLabel is the name of the service in launchd and systemd.
const serviceLabel = "org.retrospectrum"

// systemdUnitName is the name of the user unit in systemd.
const systemdUnitName = "retrospectrum.service"

// serviceEnvironmentVariables are the variables that the service receives
// from the environment of `retro service install`, when they are set. They
// determine the paths that the daemon uses, as well as the programs that
// it finds in PATH, such as fping, notify-send and the programs that alert
// scripts call. The configuration path is passed with --config instead.
var serviceEnvironmentVariables = []string{
	"PATH",
	"XDG_CONFIG_HOME",
	"XDG_DATA_HOME",
	"XDG_STATE_HOME",
	"RETROSPECTRUMD",
	"RETROSPECTRUM_NOTIFIER",
}

// serviceSubcommands returns the subcommands of `retro service`.
func serviceSubcommands() []command {
	return []command{
		{name: "install", usage: serviceUsage, run: runServiceInstall},
		{name: "uninstall", usage: serviceUsage, run: runServiceUninstall},
	}
}

func runService(invocation *invocation, arguments []string) int {
	return runSubcommand(invocation, "service", serviceUsage, serviceSubcommands(), arguments)
}

// serviceInstallation contains the values from which the service file is
// written.
type serviceInstallation struct {
	operatingSystem   string
	homeDirectory     string
	userID            int
	executable        string
	configurationPath string
	metricsAddress    string
	// environment contains the values of serviceEnvironmentVariables that
	// are set, in the order of that list.
	environment []environmentVariable
}

type environmentVariable struct {
	name  string
	value string
}

// serviceDefinition contains the file and the commands with which retro
// service installs or removes the service on one operating system.
type serviceDefinition struct {
	managerName string // launchd or systemd
	filePath    string
	fileContent string
	// loadedCheck succeeds when the service manager runs the service.
	loadedCheck []string
	// loadCommands run after the file is written.
	loadCommands [][]string
	// startCommands start the daemon when the service manager has loaded
	// the service but the daemon does not run, as after `retro stop`.
	startCommands [][]string
	// unloadCommands stop the service before the file is replaced or
	// removed.
	unloadCommands [][]string
	// cleanupCommands run after the file is removed.
	cleanupCommands [][]string
	// logAdvice tells where the daemon's log is, as a sentence.
	logAdvice string
}

// newServiceDefinition returns the service definition for the operating
// system of the installation. It returns an error for operating systems
// without a supported service manager.
func newServiceDefinition(installation serviceInstallation, daemonLogPath string, environment func(string) string) (serviceDefinition, error) {
	switch installation.operatingSystem {
	case "darwin":
		return newLaunchdDefinition(installation, daemonLogPath), nil
	case "linux":
		return newSystemdDefinition(installation, environment), nil
	default:
		return serviceDefinition{}, fmt.Errorf("retro service does not support %s, because it uses launchd on macOS and systemd on Linux "+
			"(start the daemon with `retro start` from a script that runs at login)", installation.operatingSystem)
	}
}

// daemonArguments returns the arguments of retro with which the service
// runs the daemon in the foreground.
func (installation serviceInstallation) daemonArguments(extraArguments ...string) []string {
	arguments := []string{installation.executable, "start", "--foreground"}
	arguments = append(arguments, extraArguments...)
	arguments = append(arguments, "--config", installation.configurationPath)
	if installation.metricsAddress != "" {
		arguments = append(arguments, "--metrics-address", installation.metricsAddress)
	}
	return arguments
}

func newLaunchdDefinition(installation serviceInstallation, daemonLogPath string) serviceDefinition {
	domain := "gui/" + strconv.Itoa(installation.userID)
	filePath := filepath.Join(installation.homeDirectory, "Library", "LaunchAgents", serviceLabel+".plist")
	return serviceDefinition{
		managerName:     "launchd",
		filePath:        filePath,
		fileContent:     launchdPropertyList(installation),
		loadedCheck:     []string{"launchctl", "print", domain + "/" + serviceLabel},
		loadCommands:    [][]string{{"launchctl", "bootstrap", domain, filePath}},
		startCommands:   [][]string{{"launchctl", "kickstart", domain + "/" + serviceLabel}},
		unloadCommands:  [][]string{{"launchctl", "bootout", domain + "/" + serviceLabel}},
		cleanupCommands: [][]string{},
		logAdvice:       "The daemon writes its log to " + daemonLogPath + ".",
	}
}

// launchdPropertyList returns the LaunchAgent of the daemon. The agent runs
// in the login session, because desktop notifications can appear only from
// a process in that session. The daemon runs with --daemon-log. It writes
// its log to the daemon log in the state directory and rotates it.
func launchdPropertyList(installation serviceInstallation) string {
	var document strings.Builder
	document.WriteString(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<!-- retro service install wrote this file. Remove it with retro service uninstall. -->
<plist version="1.0">
<dict>
  <key>Label</key>
  <string>` + serviceLabel + `</string>
  <key>ProgramArguments</key>
  <array>
`)
	for _, argument := range installation.daemonArguments("--daemon-log") {
		document.WriteString("    <string>" + escapeXML(argument) + "</string>\n")
	}
	document.WriteString("  </array>\n")
	if len(installation.environment) > 0 {
		document.WriteString("  <key>EnvironmentVariables</key>\n  <dict>\n")
		for _, variable := range installation.environment {
			document.WriteString("    <key>" + escapeXML(variable.name) + "</key>\n")
			document.WriteString("    <string>" + escapeXML(variable.value) + "</string>\n")
		}
		document.WriteString("  </dict>\n")
	}
	document.WriteString(`  <key>RunAtLoad</key>
  <true/>
  <key>KeepAlive</key>
  <dict>
    <key>SuccessfulExit</key>
    <false/>
  </dict>
  <key>ProcessType</key>
  <string>Background</string>
</dict>
</plist>
`)
	return document.String()
}

// escapeXML returns text with the characters that XML reserves escaped.
func escapeXML(text string) string {
	var escaped bytes.Buffer
	// xml.EscapeText returns only the errors of the writer, and writes to a
	// bytes.Buffer do not fail.
	_ = xml.EscapeText(&escaped, []byte(text))
	return escaped.String()
}

func newSystemdDefinition(installation serviceInstallation, environment func(string) string) serviceDefinition {
	configurationHome := environment("XDG_CONFIG_HOME")
	if configurationHome == "" {
		configurationHome = filepath.Join(installation.homeDirectory, ".config")
	}
	return serviceDefinition{
		managerName: "systemd",
		filePath:    filepath.Join(configurationHome, "systemd", "user", systemdUnitName),
		fileContent: systemdUnit(installation),
		loadedCheck: []string{"systemctl", "--user", "is-active", "--quiet", systemdUnitName},
		loadCommands: [][]string{
			{"systemctl", "--user", "daemon-reload"},
			{"systemctl", "--user", "enable", "--now", systemdUnitName},
		},
		startCommands:   [][]string{{"systemctl", "--user", "start", systemdUnitName}},
		unloadCommands:  [][]string{{"systemctl", "--user", "disable", "--now", systemdUnitName}},
		cleanupCommands: [][]string{{"systemctl", "--user", "daemon-reload"}},
		logAdvice:       "Read the daemon's log with `journalctl --user -u retrospectrum`.",
	}
}

// systemdUnit returns the user unit of the daemon. The daemon runs without
// --daemon-log. It writes its log to standard output. systemd passes that
// output to the journal.
func systemdUnit(installation serviceInstallation) string {
	var unit strings.Builder
	unit.WriteString(`# retro service install wrote this file. Remove it with retro service uninstall.
[Unit]
Description=retrospectrum measuring daemon

[Service]
`)
	unit.WriteString("ExecStart=" + systemdCommandLine(installation.daemonArguments()) + "\n")
	unit.WriteString("ExecReload=" + systemdCommandLine([]string{installation.executable, "reload"}) + "\n")
	for _, variable := range installation.environment {
		unit.WriteString("Environment=" + quoteForSystemd(variable.name+"="+variable.value, false) + "\n")
	}
	unit.WriteString(`Restart=on-failure
RestartSec=10

[Install]
WantedBy=default.target
`)
	return unit.String()
}

// systemdCommandLine returns the arguments as the command line of an
// ExecStart setting, with each argument quoted.
func systemdCommandLine(arguments []string) string {
	var quoted []string
	for _, argument := range arguments {
		quoted = append(quoted, quoteForSystemd(argument, true))
	}
	return strings.Join(quoted, " ")
}

// quoteForSystemd returns text in double quotes for a unit file. systemd
// replaces specifiers such as %h in all settings. It also replaces
// variables such as $HOME in command lines. Both are escaped, so that the
// text reaches the daemon unchanged.
func quoteForSystemd(text string, inCommandLine bool) string {
	escaped := strings.ReplaceAll(text, `\`, `\\`)
	escaped = strings.ReplaceAll(escaped, `"`, `\"`)
	escaped = strings.ReplaceAll(escaped, "%", "%%")
	if inCommandLine {
		escaped = strings.ReplaceAll(escaped, "$", "$$")
	}
	return `"` + escaped + `"`
}

type serviceInstallOptions struct {
	configurationPath string
	metricsAddress    string
	dryRun            bool
}

func runServiceInstall(invocation *invocation, arguments []string) int {
	options, problem := parseServiceInstallOptions(invocation, arguments)
	if problem != nil {
		return printUsageProblem(invocation, serviceUsage, problem)
	}
	configurationPath, err := filepath.Abs(options.configurationPath)
	if err != nil {
		return printFailure(invocation, "cannot determine the absolute path of %s: %v", options.configurationPath, err)
	}
	_, err = loadConfiguration(invocation, configurationPath)
	if err != nil {
		fmt.Fprintf(invocation.stderr, "%v\nthe service was not installed (fix the configuration first)\n", err)
		return exitFailure
	}
	err = checkDaemonProgramExists(invocation.paths.DaemonProgram)
	if err != nil {
		return printFailure(invocation, "%v", err)
	}
	if invocation.executable == "" {
		return printFailure(invocation, "cannot determine the path of this program, which the service would run")
	}
	installation := newServiceInstallation(invocation, configurationPath, options.metricsAddress)
	definition, err := newServiceDefinition(installation, invocation.paths.DaemonLogFile.Path, invocation.environment)
	if err != nil {
		return printFailure(invocation, "%v", err)
	}
	if options.dryRun {
		printServiceDryRun(invocation, definition, "write", definition.loadCommands)
		return exitSuccess
	}
	loaded := runServiceCommand(definition.loadedCheck) == nil
	client := newDaemonClient(invocation.paths.DaemonSocket.Path)
	_, err = client.status()
	if err == nil && !loaded {
		// The daemon that runs outside the service would keep the service
		// from starting a second daemon.
		err = stopDaemonAndWait(client, invocation.paths.DaemonSocket.Path)
		if err != nil {
			return printFailure(invocation, "cannot stop the daemon that runs outside %s, so that %s can run it: %v", definition.managerName,
				definition.managerName, err)
		}
		fmt.Fprintf(invocation.stdout, "retro stopped the daemon that ran outside %s, so that %s can run it.\n", definition.managerName,
			definition.managerName)
	}
	if loaded {
		err = runServiceCommands(definition.unloadCommands)
		if err != nil {
			return printFailure(invocation, "cannot stop the installed service: %v", err)
		}
	}
	err = os.MkdirAll(filepath.Dir(definition.filePath), 0o755)
	if err != nil {
		return printFailure(invocation, "%v", err)
	}
	err = os.WriteFile(definition.filePath, []byte(definition.fileContent), 0o644)
	if err != nil {
		return printFailure(invocation, "%v", err)
	}
	err = runServiceCommands(definition.loadCommands)
	if err != nil {
		return printFailure(invocation, "%s did not start the service in %s: %v", definition.managerName, definition.filePath, err)
	}
	fmt.Fprintf(invocation.stdout, "%s started the daemon with the service file %s.\n", definition.managerName, definition.filePath)
	fmt.Fprintf(invocation.stdout, "It also starts the daemon at login and restarts it when it stops unexpectedly. %s\n", definition.logAdvice)
	fmt.Fprintln(invocation.stdout, "Run `retro status` to see the first rounds. Run `retro service uninstall` to remove the service.")
	return exitSuccess
}

func parseServiceInstallOptions(invocation *invocation, arguments []string) (serviceInstallOptions, *usageProblem) {
	flagSet := newFlagSet("service install")
	configurationPath := addConfigurationFlag(invocation, flagSet)
	metricsAddress := flagSet.String("metrics-address", "", "")
	dryRun := flagSet.Bool("dry-run", false, "")
	problem := parseFlagsWithoutArguments(flagSet, arguments)
	if problem != nil {
		return serviceInstallOptions{}, problem
	}
	options := serviceInstallOptions{
		configurationPath: *configurationPath,
		dryRun:            *dryRun,
	}
	if *metricsAddress != "" {
		options.metricsAddress, problem = parseMetricsAddress(*metricsAddress)
		if problem != nil {
			return serviceInstallOptions{}, problem
		}
	}
	return options, nil
}

// newServiceInstallation collects the values of the service file from the
// invocation.
func newServiceInstallation(invocation *invocation, configurationPath string, metricsAddress string) serviceInstallation {
	installation := serviceInstallation{
		operatingSystem:   runtime.GOOS,
		homeDirectory:     invocation.environment("HOME"),
		userID:            os.Getuid(),
		executable:        invocation.executable,
		configurationPath: configurationPath,
		metricsAddress:    metricsAddress,
	}
	for _, name := range serviceEnvironmentVariables {
		value := invocation.environment(name)
		if value != "" {
			installation.environment = append(installation.environment, environmentVariable{name: name, value: value})
		}
	}
	return installation
}

func runServiceUninstall(invocation *invocation, arguments []string) int {
	flagSet := newFlagSet("service uninstall")
	dryRun := flagSet.Bool("dry-run", false, "")
	problem := parseFlagsWithoutArguments(flagSet, arguments)
	if problem != nil {
		return printUsageProblem(invocation, serviceUsage, problem)
	}
	installation := newServiceInstallation(invocation, "", "")
	definition, err := newServiceDefinition(installation, invocation.paths.DaemonLogFile.Path, invocation.environment)
	if err != nil {
		return printFailure(invocation, "%v", err)
	}
	if *dryRun {
		printServiceDryRun(invocation, definition, "remove", definition.cleanupCommands)
		return exitSuccess
	}
	loaded := runServiceCommand(definition.loadedCheck) == nil
	_, err = os.Stat(definition.filePath)
	fileExists := err == nil
	if !loaded && !fileExists {
		fmt.Fprintf(invocation.stdout, "The service is not installed, because %s does not exist.\n", definition.filePath)
		return exitSuccess
	}
	err = runServiceCommands(definition.unloadCommands)
	// The service manager may report that the service is unknown if the
	// file exists without a loaded service. In that case, removing the file
	// is enough.
	if err != nil && loaded {
		return printFailure(invocation, "cannot stop the service: %v", err)
	}
	err = os.Remove(definition.filePath)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return printFailure(invocation, "%v", err)
	}
	err = runServiceCommands(definition.cleanupCommands)
	if err != nil {
		return printFailure(invocation, "%v", err)
	}
	if loaded {
		fmt.Fprintf(invocation.stdout, "%s stopped the daemon. The service file %s was removed.\n", definition.managerName, definition.filePath)
	} else {
		fmt.Fprintf(invocation.stdout, "The service file %s was removed. %s did not run the service.\n", definition.filePath, definition.managerName)
	}
	fmt.Fprintln(invocation.stdout, "Run `retro start` to start the daemon by hand.")
	return exitSuccess
}

// printServiceDryRun prints what install or uninstall would do. fileAction
// is "write" or "remove". commands are the commands that would run after
// the file action.
func printServiceDryRun(invocation *invocation, definition serviceDefinition, fileAction string, commands [][]string) {
	fmt.Fprintf(invocation.stdout, "retro would first stop the service if %s runs it:\n", definition.managerName)
	for _, command := range definition.unloadCommands {
		fmt.Fprintf(invocation.stdout, "  %s\n", strings.Join(command, " "))
	}
	if fileAction == "write" {
		fmt.Fprintf(invocation.stdout, "It would write %s with this content:\n\n%s\n", definition.filePath, definition.fileContent)
	} else {
		fmt.Fprintf(invocation.stdout, "It would remove %s.\n", definition.filePath)
	}
	if len(commands) > 0 {
		fmt.Fprintln(invocation.stdout, "Then it would run these commands:")
		for _, command := range commands {
			fmt.Fprintf(invocation.stdout, "  %s\n", strings.Join(command, " "))
		}
	}
}

// runServiceCommands runs the commands in order and stops at the first
// failure.
func runServiceCommands(commands [][]string) error {
	for _, command := range commands {
		err := runServiceCommand(command)
		if err != nil {
			return err
		}
	}
	return nil
}

// installedServiceDefinition returns the service definition of this
// system, and true if `retro service install` has written its file.
func installedServiceDefinition(invocation *invocation) (serviceDefinition, bool) {
	installation := newServiceInstallation(invocation, "", "")
	definition, err := newServiceDefinition(installation, invocation.paths.DaemonLogFile.Path, invocation.environment)
	if err != nil {
		return serviceDefinition{}, false
	}
	_, err = os.Stat(definition.filePath)
	return definition, err == nil
}

// startInstalledService asks the service manager to start the daemon, so
// that the service manager restarts the daemon after a failure. It loads
// the service if the service manager has not loaded it.
func startInstalledService(definition serviceDefinition) error {
	if runServiceCommand(definition.loadedCheck) == nil {
		return runServiceCommands(definition.startCommands)
	}
	return runServiceCommands(definition.loadCommands)
}

// runServiceCommand runs a command of the service manager. The error
// contains the command and its output if the command fails. It is a
// variable so that tests can replace the service manager.
var runServiceCommand = runServiceManagerCommand

func runServiceManagerCommand(command []string) error {
	output, err := exec.Command(command[0], command[1:]...).CombinedOutput()
	if err != nil {
		trimmedOutput := strings.TrimSpace(string(output))
		if trimmedOutput == "" {
			return fmt.Errorf("%s: %w", strings.Join(command, " "), err)
		}
		return fmt.Errorf("%s: %w: %s", strings.Join(command, " "), err, trimmedOutput)
	}
	return nil
}
