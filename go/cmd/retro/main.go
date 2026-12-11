// Command retro measures network latency using SmokePing's method. It sends a
// series of pings to each target in a round. It stores the median and the
// packet loss of these pings in round-robin archives, together with the
// individual ping times, which are drawn as "smoke" around the median in
// the charts.
//
// Run `retro help` for the list of commands.
package main

import (
	"fmt"
	"io"
	"os"

	"retrospectrum/internal/paths"
	"retrospectrum/internal/suggest"
)

// version is set at build time (-ldflags "-X main.version=...").
var version = "0.9.0-dev"

// invocation contains everything that commands may use. Commands read the
// environment through it. However, the programs that retro runs, such as
// the daemon, fping and systemctl, receive the environment of the process.
// exec.LookPath and exec.Command search the PATH of the process for fping,
// notify-send, launchctl and systemctl. The terminal chart of
// internal/chart reads NO_COLOR from the environment of the process.
type invocation struct {
	environment func(string) string
	stdin       io.Reader
	stdout      io.Writer
	stderr      io.Writer
	paths       paths.Paths
	// executable is the path of this retro program. It is empty on systems
	// that do not provide the path of the running program.
	executable string
}

// command is one `retro COMMAND`. The summary is the command's line in
// `retro help`. The usage text is printed by `retro help COMMAND` and by
// `retro COMMAND --help`. Its first paragraph is also printed below usage
// problems. Subcommands, such as check in `retro config check`, do not
// have a summary, because the usage text of their parent lists them.
// Hidden commands, such as worker, are left out of `retro help`, because
// only retrospectrumd runs them.
type command struct {
	name        string
	summary     string
	usage       string
	run         func(invocation *invocation, arguments []string) int
	subcommands []command
	hidden      bool
}

const (
	exitSuccess = 0
	exitFailure = 1 // the command ran and failed
	exitUsage   = 2 // the command line was invalid
)

const helpUsage = "usage: retro help [COMMAND [SUBCOMMAND]]"

// allCommands returns the commands in the order in which `retro help`
// prints them.
func allCommands() []command {
	return []command{
		{
			name:    "ping",
			summary: "measure latency to hosts without a configuration file",
			usage:   pingUsage,
			run:     runPing,
		},
		{
			name:    "show",
			summary: "draw a target's smoke chart in the terminal",
			usage:   showUsage,
			run:     runShow,
		},
		{
			name:    "report",
			summary: "summarize all targets over a time window, worst first",
			usage:   reportUsage,
			run:     runReport,
		},
		{
			name:    "export",
			summary: "write a target's measurements as CSV, JSON or an SVG chart",
			usage:   exportUsage,
			run:     runExport,
		},
		{
			name:        "config",
			summary:     "check, explain, locate or create the configuration",
			usage:       configUsage,
			run:         runConfig,
			subcommands: configSubcommands(),
		},
		{
			name:        "alerts",
			summary:     "list, explain or test alerts, or send a test message to their recipients",
			usage:       alertsUsage,
			run:         runAlerts,
			subcommands: alertsSubcommands(),
		},
		{
			name:    "probes",
			summary: "list probe types or show the settings for one type",
			usage:   probesUsage,
			run:     runProbes,
		},
		{
			name:    "start",
			summary: "start the measuring daemon (retrospectrumd) in the background",
			usage:   startUsage,
			run:     runStart,
		},
		{
			name:    "stop",
			summary: "stop the daemon",
			usage:   stopUsage,
			run:     runStop,
		},
		{
			name:    "reload",
			summary: "reload the daemon's configuration",
			usage:   reloadUsage,
			run:     runReload,
		},
		{
			name:    "status",
			summary: "show the daemon's latest rounds and active alerts",
			usage:   statusUsage,
			run:     runStatus,
		},
		{
			name:    "events",
			summary: "list recorded events, including alerts and periods of sleep",
			usage:   eventsUsage,
			run:     runEvents,
		},
		{
			name:        "service",
			summary:     "start the daemon at login with launchd or systemd",
			usage:       serviceUsage,
			run:         runService,
			subcommands: serviceSubcommands(),
		},
		{
			name:    "doctor",
			summary: "check the paths, configuration, probes, alert delivery and daemon",
			usage:   doctorUsage,
			run:     runDoctor,
		},
		{
			name:    "dump",
			summary: "write a target's database as rrdtool-compatible XML",
			usage:   dumpUsage,
			run:     runDump,
		},
		{
			name:    "import-rrdtool",
			summary: "import a target's history from a SmokePing database dump",
			usage:   importUsage,
			run:     runImport,
		},
		{
			name:    "worker",
			summary: "serve the worker protocol for retrospectrumd",
			usage:   workerUsage,
			run:     runWorker,
			hidden:  true,
		},
		{
			name:    "completion",
			summary: "print a script that completes commands and targets in bash, zsh or fish",
			usage:   completionUsage,
			run:     runCompletion,
		},
		{
			name:    "version",
			summary: "print version and platform",
			usage:   versionUsage,
			run:     runVersion,
		},
		{
			name:    "help",
			summary: "show this overview, or the details of one command",
			usage:   helpUsage,
			run:     runHelp,
		},
	}
}

func main() {
	os.Exit(run(os.Args[1:], os.Getenv, os.Stdin, os.Stdout, os.Stderr))
}

// run is the whole program. main passes the real environment and standard
// streams to it, while the tests pass their own.
func run(arguments []string, environment func(string) string, stdin io.Reader, stdout io.Writer, stderr io.Writer) int {
	// os.Executable fails only on systems that do not provide the path of the
	// running program. In that case, the default path of the daemon program
	// is relative to the current directory. `retro config paths` prints this
	// relative path.
	executable, _ := os.Executable()
	invocation := &invocation{
		environment: environment,
		stdin:       stdin,
		stdout:      stdout,
		stderr:      stderr,
		paths:       paths.Resolve(environment, environment("HOME"), executable),
		executable:  executable,
	}
	if len(arguments) == 0 {
		return runHelp(invocation, nil)
	}
	commandName := arguments[0]
	commandArguments := arguments[1:]
	switch commandName {
	case "--help", "-h":
		commandName = "help"
	case "--version":
		commandName = "version"
	}
	command, found := findCommand(allCommands(), commandName)
	if !found {
		suggestion := suggest.DidYouMean(commandName, commandNames(allCommands()))
		fmt.Fprintf(stderr, "retro: unknown command %q%s. Run `retro help` for the list of commands\n", commandName, suggestion)
		return exitUsage
	}
	// Commands without flags, such as stop, would reject --help as an
	// unexpected argument. For this reason, run prints the usage of any
	// command whose only argument is --help or -h.
	if isHelpRequest(commandArguments) {
		fmt.Fprintln(stdout, command.usage)
		return exitSuccess
	}
	return command.run(invocation, commandArguments)
}

// isHelpRequest returns true if the only argument of a command is --help
// or -h.
func isHelpRequest(arguments []string) bool {
	return len(arguments) == 1 && (arguments[0] == "--help" || arguments[0] == "-h")
}

// findCommand returns the command with the given name, and whether commands
// contains it.
func findCommand(commands []command, name string) (command, bool) {
	for _, candidate := range commands {
		if candidate.name == name {
			return candidate, true
		}
	}
	return command{}, false
}

// commandNames returns the names of the commands, from which "did you
// mean" suggestions are chosen.
func commandNames(commands []command) []string {
	var names []string
	for _, command := range commands {
		names = append(names, command.name)
	}
	return names
}

// runSubcommand runs the subcommand of `retro PARENT` whose name is the
// first argument, and passes it the remaining arguments.
func runSubcommand(invocation *invocation, parentName string, parentUsage string, subcommands []command, arguments []string) int {
	if len(arguments) == 0 {
		return printSubcommandProblem(invocation, parentUsage, newUsageProblem("%s requires a subcommand", parentName))
	}
	subcommandName := arguments[0]
	if subcommandName == "--help" || subcommandName == "-h" {
		fmt.Fprintln(invocation.stdout, parentUsage)
		return exitSuccess
	}
	subcommand, found := findCommand(subcommands, subcommandName)
	if !found {
		suggestion := suggest.DidYouMean(subcommandName, commandNames(subcommands))
		return printSubcommandProblem(invocation, parentUsage, newUsageProblem("unknown %s subcommand %q%s", parentName, subcommandName, suggestion))
	}
	if isHelpRequest(arguments[1:]) {
		fmt.Fprintln(invocation.stdout, subcommand.usage)
		return exitSuccess
	}
	return subcommand.run(invocation, arguments[1:])
}

// runHelp prints the list of commands, or the usage of the command named
// in arguments.
func runHelp(invocation *invocation, arguments []string) int {
	if len(arguments) > 0 {
		return printCommandUsage(invocation, arguments)
	}
	fmt.Fprintf(invocation.stdout, "retro %s measures network latency using SmokePing's method.\n\nCommands:\n", version)
	for _, command := range allCommands() {
		if command.hidden {
			continue
		}
		fmt.Fprintf(invocation.stdout, "  %-15s %s\n", command.name, command.summary)
	}
	fmt.Fprintf(invocation.stdout, "\nRun `retro help COMMAND` to see how to use a command.\n")
	configurationFile := invocation.paths.ConfigurationFile
	fmt.Fprintf(invocation.stdout, "The default configuration is %s (%s). Use --config FILE to select another file.\n", configurationFile.Path, configurationFile.ChosenBecause)
	return exitSuccess
}

// printCommandUsage prints the usage of the command, or of its subcommand
// when names contains two words, as in `retro help config check`.
func printCommandUsage(invocation *invocation, names []string) int {
	command, found := findCommand(allCommands(), names[0])
	if !found {
		suggestion := suggest.DidYouMean(names[0], commandNames(allCommands()))
		fmt.Fprintf(invocation.stderr, "retro: unknown command %q%s. Run `retro help` for the list of commands\n", names[0], suggestion)
		return exitUsage
	}
	if len(names) == 1 {
		fmt.Fprintln(invocation.stdout, command.usage)
		return exitSuccess
	}
	if len(command.subcommands) == 0 {
		return printExtraHelpNames(invocation, command.name)
	}
	subcommand, found := findCommand(command.subcommands, names[1])
	if !found {
		suggestion := suggest.DidYouMean(names[1], commandNames(command.subcommands))
		fmt.Fprintf(invocation.stderr, "retro: unknown %s subcommand %q%s. Run `retro help %s` for the list of subcommands\n",
			command.name, names[1], suggestion, command.name)
		return exitUsage
	}
	if len(names) > 2 {
		return printExtraHelpNames(invocation, command.name+" "+subcommand.name)
	}
	fmt.Fprintln(invocation.stdout, subcommand.usage)
	return exitSuccess
}

// printExtraHelpNames reports that `retro help` got words after a command
// or subcommand that does not have subcommands.
func printExtraHelpNames(invocation *invocation, commandName string) int {
	fmt.Fprintf(invocation.stderr, "retro: %s does not have subcommands (run `retro help %s` for its usage)\n", commandName, commandName)
	return exitUsage
}
