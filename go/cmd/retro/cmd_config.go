package main

// This file contains `retro config` and its subcommands check, explain,
// paths and init.

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"retrospectrum/internal/config"
	"retrospectrum/internal/paths"
	"retrospectrum/internal/textfmt"
)

const configUsage = `usage: retro config SUBCOMMAND [options]

subcommands:
  check   [--config FILE] [--strict]  list the problems with their file:line
  explain [--config FILE] [TARGET...] print the effective settings of each
                                      TARGET (or of all targets) with their
                                      origins
  paths                               print the file paths and their reasons
  init    [--config FILE]             write a commented starter configuration

TARGET may be an identifier (Internet.Cloudflare), a path
(/Internet/Cloudflare) or the section name (Cloudflare) if that name is
unambiguous.`

const configCheckUsage = `usage: retro config check [--config FILE] [--strict]

This command reads the configuration and lists its problems with their
file and line. Warnings concern settings that retrospectrum ignores or
cannot verify, such as alert programs that do not exist yet. The --strict
option makes unknown variables errors instead of warnings. The exit status
is 1 when the configuration contains errors.`

const configExplainUsage = `usage: retro config explain [--config FILE] [TARGET...]

This command prints the effective settings of each TARGET, or of all
targets, with the file and line of each value. It also prints the settings
of the target's probe, its data file with the archives, and its alerts.

TARGET may be an identifier (Internet.Cloudflare), a path
(/Internet/Cloudflare) or the section name (Cloudflare) if that name is
unambiguous.`

const configPathsUsage = `usage: retro config paths

This command prints the paths of the files and directories that
retrospectrum uses. Each path is printed with its state and the reason why
retrospectrum chose it.`

const configInitUsage = `usage: retro config init [--config FILE]

This command writes a starter configuration with comments on its settings.
It does not overwrite an existing file.`

// configSubcommands returns the subcommands of `retro config`.
func configSubcommands() []command {
	return []command{
		{name: "check", usage: configCheckUsage, run: runConfigCheck},
		{name: "explain", usage: configExplainUsage, run: runConfigExplain},
		{name: "paths", usage: configPathsUsage, run: runConfigPaths},
		{name: "init", usage: configInitUsage, run: runConfigInit},
	}
}

func runConfig(invocation *invocation, arguments []string) int {
	return runSubcommand(invocation, "config", configUsage, configSubcommands(), arguments)
}

type configCheckOptions struct {
	configurationPath string
	strict            bool
}

func runConfigCheck(invocation *invocation, arguments []string) int {
	options, problem := parseConfigCheckOptions(invocation, arguments)
	if problem != nil {
		return printUsageProblem(invocation, configCheckUsage, problem)
	}
	loadOptions := config.LoadOptions{
		DefaultDataDirectory: invocation.paths.DataDirectory.Path,
		Strict:               options.strict,
	}
	configuration, err := config.Load(options.configurationPath, loadOptions)
	if errors.Is(err, os.ErrNotExist) {
		return printFailure(invocation, "%v", newMissingConfiguration(invocation, options.configurationPath))
	}
	if err != nil {
		return printConfigurationError(invocation, err)
	}
	printConfigurationCheck(invocation, options.configurationPath, configuration)
	return exitSuccess
}

func parseConfigCheckOptions(invocation *invocation, arguments []string) (configCheckOptions, *usageProblem) {
	flagSet := newFlagSet("config check")
	configurationPath := addConfigurationFlag(invocation, flagSet)
	strict := flagSet.Bool("strict", false, "")
	positionals, problem := parseFlags(flagSet, arguments)
	if problem == nil && len(positionals) > 0 {
		problem = newUsageProblem("config check does not take arguments, but got %q (give the file with --config FILE)", positionals)
	}
	if problem != nil {
		return configCheckOptions{}, problem
	}
	options := configCheckOptions{
		configurationPath: *configurationPath,
		strict:            *strict,
	}
	return options, nil
}

// printConfigurationCheck prints the warnings of the configuration,
// followed by a summary of what is measured and where the data is stored.
func printConfigurationCheck(invocation *invocation, configurationPath string, configuration *config.Configuration) {
	for _, warning := range configuration.Warnings {
		fmt.Fprintln(invocation.stdout, warning.WarningString())
	}
	fmt.Fprintf(invocation.stdout, "The configuration file %s is valid. It contains %s, %s in use and %s. The data is stored in %s.\n",
		configurationPath,
		plural(len(configuration.MeasuredTargets()), "measured target"),
		plural(countProbesInUse(configuration), "probe"),
		plural(len(configuration.Alerts.Definitions), "alert"),
		configuration.General.DataDirectory)
}

// countProbesInUse counts the probes that measure at least one target.
func countProbesInUse(configuration *config.Configuration) int {
	probesInUse := 0
	for _, probeName := range configuration.ProbeNames() {
		if len(configuration.TargetsOfProbe(probeName)) > 0 {
			probesInUse++
		}
	}
	return probesInUse
}

// plural returns the count and the word, with an "s" added unless the
// count is 1, as in "1 probe" and "0 probes".
func plural(count int, word string) string {
	if count == 1 {
		return "1 " + word
	}
	return strconv.Itoa(count) + " " + word + "s"
}

type configExplainOptions struct {
	configurationPath string
	targetQueries     []string
}

func runConfigExplain(invocation *invocation, arguments []string) int {
	options, problem := parseConfigExplainOptions(invocation, arguments)
	if problem != nil {
		return printUsageProblem(invocation, configExplainUsage, problem)
	}
	configuration, err := loadConfiguration(invocation, options.configurationPath)
	if err != nil {
		return printConfigurationError(invocation, err)
	}
	if len(options.targetQueries) == 0 {
		printEveryTargetExplained(invocation, configuration)
		return exitSuccess
	}
	for _, targetQuery := range options.targetQueries {
		target, err := configuration.FindTarget(targetQuery)
		if err != nil {
			return printFailure(invocation, "%v", err)
		}
		fmt.Fprint(invocation.stdout, configuration.Explain(target))
	}
	return exitSuccess
}

func parseConfigExplainOptions(invocation *invocation, arguments []string) (configExplainOptions, *usageProblem) {
	flagSet := newFlagSet("config explain")
	configurationPath := addConfigurationFlag(invocation, flagSet)
	targetQueries, problem := parseFlags(flagSet, arguments)
	if problem != nil {
		return configExplainOptions{}, problem
	}
	options := configExplainOptions{
		configurationPath: *configurationPath,
		targetQueries:     targetQueries,
	}
	return options, nil
}

// printEveryTargetExplained prints the explanations of all measured
// targets, separated by a line.
func printEveryTargetExplained(invocation *invocation, configuration *config.Configuration) {
	for targetIndex, target := range configuration.MeasuredTargets() {
		if targetIndex > 0 {
			fmt.Fprintln(invocation.stdout, strings.Repeat("─", 72))
		}
		fmt.Fprint(invocation.stdout, configuration.Explain(target))
	}
}

// configPathsRow is one row of `retro config paths`.
type configPathsRow struct {
	what     string
	location paths.Location
	note     string // printed after the reason for the location
}

// runConfigPaths prints where retrospectrum reads and writes its files,
// together with the reason for each path.
func runConfigPaths(invocation *invocation, arguments []string) int {
	problem := parseFlagsWithoutArguments(newFlagSet("config paths"), arguments)
	if problem != nil {
		return printUsageProblem(invocation, configPathsUsage, problem)
	}
	pathsRows := []configPathsRow{
		{what: "configuration file", location: invocation.paths.ConfigurationFile},
		{
			what:     "data directory",
			location: invocation.paths.DataDirectory,
			note:     ", unless datadir is set in the configuration",
		},
		{what: "state directory", location: invocation.paths.StateDirectory},
		{what: "daemon socket", location: invocation.paths.DaemonSocket},
		{what: "daemon log", location: invocation.paths.DaemonLogFile},
		{what: "event log", location: invocation.paths.EventLogFile},
		{what: "daemon program", location: invocation.paths.DaemonProgram},
	}
	// The notifier app exists only on macOS. The daemon displays
	// notifications with notify-send on other systems.
	if runtime.GOOS == "darwin" {
		notifierRow := configPathsRow{
			what:     "notifier app",
			location: invocation.paths.NotifierProgram,
			note:     " (notifications appear as those of Script Editor without the app)",
		}
		pathsRows = append(pathsRows, notifierRow)
	}
	var rows [][]string
	for _, pathsRow := range pathsRows {
		row := []string{
			pathsRow.what,
			pathsRow.location.Path,
			existsOrMissing(pathsRow.location.Path),
			pathsRow.location.ChosenBecause + pathsRow.note,
		}
		rows = append(rows, row)
	}
	columns := []textfmt.Column{
		{Title: "what"},
		{Title: "path"},
		{Title: "state"},
		{Title: "chosen because"},
	}
	textfmt.Table(invocation.stdout, columns, rows)
	err := paths.CheckSocketPath(invocation.paths.DaemonSocket.Path, runtime.GOOS)
	if err != nil {
		fmt.Fprintf(invocation.stdout, "\nThe daemon cannot start: %v.\n", err)
	}
	return exitSuccess
}

// existsOrMissing returns "exists" when there is a file or directory at
// path, and "missing" otherwise.
func existsOrMissing(path string) string {
	_, err := os.Stat(path)
	if err == nil {
		return "exists"
	}
	return "missing"
}

const starterConfiguration = `# retrospectrum configuration, in the format of SmokePing.
# Only the *** Targets *** section is required. "retro config explain"
# prints all settings of a target, together with the origin of each value.

*** Database ***
# retrospectrum starts a round of 20 pings to each target every 300 seconds.
step = 300
pings = 20

*** Alerts ***
# retrospectrum displays alerts as desktop notifications for the recipient
# "notification" (in Notification Center on macOS, with notify-send on
# other systems). You can also list email addresses or |/path/to/program,
# separated by commas.
to = notification

# An edge-triggered alert sends one notification when its pattern starts
# to match and one when it stops matching. An alert without edgetrigger
# sends a notification after each round in which its pattern matches.
+ packetloss
type = loss
pattern = >0%,*12*,>0%,*12*,>0%
edgetrigger = yes
comment = packet loss in three rounds with at most 12 rounds between them

+ latency
type = rtt
pattern = <100,<100,<100,>100,>100,>100
comment = median above 100 ms for three rounds, after three rounds below 100 ms

*** Targets ***
probe = ICMP
alerts = packetloss, latency

+ Local
title = Your own network

# _gateway is the router of the network that you are connected to, such as
# your Wi-Fi router. Its address is determined again in each round, because
# the router changes when you move to another network. The problem is in
# your own network rather than at your provider when pings to the gateway
# are lost together with pings to the other targets.
++ Gateway
host = _gateway

+ Internet
title = Public anycast resolvers

++ Cloudflare
host = 1.1.1.1

++ Google
host = 8.8.8.8

++ Quad9
host = 9.9.9.9

# The time to fetch a page includes the TLS handshake and is often longer
# than 100 ms. Therefore, these targets use only the packetloss alert.
+ Web
probe = Curl
urlformat = https://%host%/
title = Time to fetch a page over HTTPS
alerts = packetloss

++ Apple
host = www.apple.com
`

type configInitOptions struct {
	configurationPath string
}

func runConfigInit(invocation *invocation, arguments []string) int {
	options, problem := parseConfigInitOptions(invocation, arguments)
	if problem != nil {
		return printUsageProblem(invocation, configInitUsage, problem)
	}
	err := writeNewFile(options.configurationPath, starterConfiguration)
	if errors.Is(err, fs.ErrExist) {
		return printFailure(invocation, "%s already exists and was not overwritten (check it with `retro config check`)", options.configurationPath)
	}
	if err != nil {
		return printFailure(invocation, "%v", err)
	}
	fmt.Fprintf(invocation.stdout, "The starter configuration was written to %s.\nCheck it with `retro config check`. Then start the daemon with `retro start`.\n",
		options.configurationPath)
	return exitSuccess
}

// writeNewFile creates the parent directories and writes content to a new
// file at path. writeNewFile leaves an existing file at path unchanged and
// returns an fs.ErrExist error.
func writeNewFile(path string, content string) error {
	err := os.MkdirAll(filepath.Dir(path), 0o755)
	if err != nil {
		return err
	}
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	_, writeError := file.WriteString(content)
	closeError := file.Close()
	return errors.Join(writeError, closeError)
}

func parseConfigInitOptions(invocation *invocation, arguments []string) (configInitOptions, *usageProblem) {
	flagSet := newFlagSet("config init")
	configurationPath := addConfigurationFlag(invocation, flagSet)
	problem := parseFlagsWithoutArguments(flagSet, arguments)
	if problem != nil {
		return configInitOptions{}, problem
	}
	options := configInitOptions{
		configurationPath: *configurationPath,
	}
	return options, nil
}
