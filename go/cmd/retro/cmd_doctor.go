package main

// `retro doctor` checks everything that retrospectrum depends on, one
// section at a time.

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"

	"retrospectrum/internal/config"
	"retrospectrum/internal/icmp"
	"retrospectrum/internal/paths"
)

const doctorUsage = `usage: retro doctor [--config FILE]

This command checks the platform, the paths, the configuration, the ICMP
sockets, fping, the delivery of alerts and the daemon. It prints how to fix
each problem that it knows a fix for. The exit status is 1 when a check
found a problem that must be fixed, which is marked with [!!].`

// doctorStatus is the result of a check.
type doctorStatus string

const (
	doctorOK      doctorStatus = "ok" // the check passed
	doctorAbsent  doctorStatus = "--" // missing or not running, which may be acceptable
	doctorProblem doctorStatus = "!!" // must be fixed
)

// doctorItem is one check, with its status and a description of what was
// found.
type doctorItem struct {
	status doctorStatus
	text   string
}

// doctorSection is one section of the report of `retro doctor`. Its notes
// are printed below its checks.
type doctorSection struct {
	title string
	items []doctorItem
	notes []string
}

// hasProblem returns true if a check of the section found a problem that
// must be fixed.
func (section doctorSection) hasProblem() bool {
	for _, item := range section.items {
		if item.status == doctorProblem {
			return true
		}
	}
	return false
}

type doctorOptions struct {
	configurationPath string
}

func runDoctor(invocation *invocation, arguments []string) int {
	options, problem := parseDoctorOptions(invocation, arguments)
	if problem != nil {
		return printUsageProblem(invocation, doctorUsage, problem)
	}
	// Each section is printed as soon as it is checked, because some checks
	// take several seconds.
	report := &doctorReport{invocation: invocation}
	report.print(checkPlatform())
	report.print(checkPaths(invocation, options.configurationPath))
	configurationSection, configuration := checkConfiguration(invocation, options.configurationPath)
	report.print(configurationSection)
	report.print(checkICMPSockets())
	report.print(checkFping(configuration))
	report.print(checkAlertDelivery(invocation, configuration))
	report.print(checkDaemon(invocation, options.configurationPath))
	if report.foundProblem {
		return exitFailure
	}
	return exitSuccess
}

// doctorReport prints the sections of `retro doctor` and records whether
// a check found a problem that must be fixed.
type doctorReport struct {
	invocation   *invocation
	foundProblem bool
}

// print prints the section, unless it does not contain checks.
func (report *doctorReport) print(section doctorSection) {
	if len(section.items) == 0 {
		return
	}
	printDoctorSection(report.invocation, section)
	report.foundProblem = report.foundProblem || section.hasProblem()
}

func parseDoctorOptions(invocation *invocation, arguments []string) (doctorOptions, *usageProblem) {
	flagSet := newFlagSet("doctor")
	configurationPath := addConfigurationFlag(invocation, flagSet)
	problem := parseFlagsWithoutArguments(flagSet, arguments)
	if problem != nil {
		return doctorOptions{}, problem
	}
	options := doctorOptions{
		configurationPath: *configurationPath,
	}
	return options, nil
}

// printDoctorSection prints a section under its title. The notes are
// aligned with the text of the checks above them.
func printDoctorSection(invocation *invocation, section doctorSection) {
	fmt.Fprintf(invocation.stdout, "\n%s\n", section.title)
	for _, item := range section.items {
		fmt.Fprintf(invocation.stdout, "  [%s] %s\n", item.status, item.text)
	}
	for _, note := range section.notes {
		fmt.Fprintf(invocation.stdout, "       %s\n", note)
	}
}

func checkPlatform() doctorSection {
	platform := doctorItem{
		status: doctorOK,
		text:   fmt.Sprintf("%s/%s, %s, retro %s", runtime.GOOS, runtime.GOARCH, runtime.Version(), version),
	}
	return doctorSection{
		title: "Platform",
		items: []doctorItem{platform},
	}
}

// checkPaths checks the configuration file, the state directory and the
// length of the daemon socket path. The configuration file is the one that
// --config names, when the option is given.
func checkPaths(invocation *invocation, configurationPath string) doctorSection {
	configurationFile := invocation.paths.ConfigurationFile
	configurationAdvice := "create it with `retro config init`"
	if configurationPath != configurationFile.Path {
		configurationFile = paths.Location{Path: configurationPath, ChosenBecause: "--config is given"}
		configurationAdvice = "create it with `retro config init --config " + configurationPath + "`"
	}
	section := doctorSection{
		title: "Paths",
		items: []doctorItem{
			checkPath("configuration", configurationFile, configurationAdvice),
			checkPath("state directory", invocation.paths.StateDirectory, "create it with `retro start`"),
		},
	}
	err := paths.CheckSocketPath(invocation.paths.DaemonSocket.Path, runtime.GOOS)
	if err != nil {
		section.items = append(section.items, doctorItem{status: doctorProblem, text: err.Error()})
	}
	return section
}

// checkPath checks whether something exists at the location. The text of
// the item also contains the reason why the location was chosen, and the
// advice when nothing exists there.
func checkPath(name string, location paths.Location, adviceWhenMissing string) doctorItem {
	_, err := os.Stat(location.Path)
	if err != nil {
		return doctorItem{
			status: doctorAbsent,
			text:   fmt.Sprintf("%s: %s (%s) does not exist yet. You can %s", name, location.Path, location.ChosenBecause, adviceWhenMissing),
		}
	}
	return doctorItem{
		status: doctorOK,
		text:   fmt.Sprintf("%s: %s (%s)", name, location.Path, location.ChosenBecause),
	}
}

// checkConfiguration loads the configuration. It returns the section and
// the configuration, which is nil when it cannot be loaded. The warnings
// of the configuration are the notes of the section.
func checkConfiguration(invocation *invocation, configurationPath string) (doctorSection, *config.Configuration) {
	section := doctorSection{
		title: "Configuration",
	}
	configuration, err := loadConfiguration(invocation, configurationPath)
	if err != nil {
		// Configuration errors contain one line per problem. These lines
		// are indented under the check.
		problems := doctorItem{
			status: doctorProblem,
			text:   strings.ReplaceAll(err.Error(), "\n", "\n       "),
		}
		section.items = append(section.items, problems)
		return section, nil
	}
	summary := doctorItem{
		status: doctorOK,
		text: fmt.Sprintf("%s: %s, %s, data in %s",
			configurationPath, plural(len(configuration.MeasuredTargets()), "measured target"), plural(len(configuration.Warnings), "warning"),
			configuration.General.DataDirectory),
	}
	section.items = append(section.items, summary)
	for _, warning := range configuration.Warnings {
		section.notes = append(section.notes, warning.WarningString())
	}
	err = checkWritableDirectory(configuration.General.DataDirectory)
	if err != nil {
		notWritable := doctorItem{
			status: doctorProblem,
			text:   fmt.Sprintf("data directory %s is not writable: %v", configuration.General.DataDirectory, err),
		}
		section.items = append(section.items, notWritable)
	}
	return section, configuration
}

// checkWritableDirectory creates the directory if it is missing. It creates
// and removes a temporary file in the directory to check that the directory
// is writable.
func checkWritableDirectory(directory string) error {
	err := os.MkdirAll(directory, 0o755)
	if err != nil {
		return err
	}
	testFile, err := os.CreateTemp(directory, ".write-check-*")
	if err != nil {
		return err
	}
	closeError := testFile.Close()
	removeError := os.Remove(testFile.Name())
	return errors.Join(closeError, removeError)
}

func checkICMPSockets() doctorSection {
	section := doctorSection{
		title: "ICMP (native ICMP and ICMPv6 probes)",
		items: []doctorItem{
			checkICMPSocketKind(icmp.SocketKindUnprivilegedDatagram),
			checkICMPSocketKind(icmp.SocketKindRaw),
		},
	}
	_, err := icmp.WorkingSocketKind(icmp.SocketKindAutomatic)
	if err != nil {
		noSocket := doctorItem{
			status: doctorProblem,
			text:   "cannot open any ICMP socket. " + icmp.PermissionHint(),
		}
		section.items = append(section.items, noSocket)
	}
	return section
}

// checkICMPSocketKind checks whether an IPv4 ICMP socket of the kind can
// be opened.
func checkICMPSocketKind(socketKind icmp.SocketKind) doctorItem {
	_, err := icmp.WorkingSocketKind(socketKind)
	if err != nil {
		return doctorItem{
			status: doctorAbsent,
			text:   fmt.Sprintf("%s socket: %v", socketKind, err),
		}
	}
	return doctorItem{
		status: doctorOK,
		text:   fmt.Sprintf("%s socket can be opened", socketKind),
	}
}

// checkFping lists the binary settings of the FPing and FPing6 probes that
// have targets. It also lists the fping in PATH, which these probes run
// when binary is not set. checkFping does not treat a missing fping as a
// problem. Configurations whose probes cannot find fping do not load. The
// configuration check reports that problem.
func checkFping(configuration *config.Configuration) doctorSection {
	section := doctorSection{
		title: "fping (FPing and FPing6 probes)",
	}
	for _, probeName := range fpingProbeNames(configuration) {
		binary := configuration.Probes[probeName].Settings["binary"].Value
		if binary != "" {
			section.items = append(section.items, doctorItem{status: doctorOK, text: fmt.Sprintf("%s (binary of probe %s)", binary, probeName)})
		}
	}
	fpingPath, err := exec.LookPath("fping")
	if err == nil {
		section.items = append(section.items, doctorItem{status: doctorOK, text: fpingPath})
		return section
	}
	if len(section.items) == 0 {
		missing := doctorItem{
			status: doctorAbsent,
			text:   "fping is not in PATH (only the FPing and FPing6 probes require it)",
		}
		section.items = append(section.items, missing)
	}
	return section
}

// fpingProbeNames returns the names of the probes that run fping and have
// targets. It returns nil when the configuration is nil.
func fpingProbeNames(configuration *config.Configuration) []string {
	if configuration == nil {
		return nil
	}
	var names []string
	for _, probeName := range configuration.ProbeNames() {
		instance := configuration.Probes[probeName]
		usesFping := instance.Type == "FPing" || instance.Type == "FPing6"
		if usesFping && len(configuration.TargetsOfProbe(probeName)) > 0 {
			names = append(names, probeName)
		}
	}
	return names
}

// checkAlertDelivery checks the programs that deliver the alerts of the
// configuration. It returns a section without checks when the alerts do
// not have recipients.
func checkAlertDelivery(invocation *invocation, configuration *config.Configuration) doctorSection {
	section := doctorSection{
		title: "Alert delivery",
	}
	if configuration == nil {
		return section
	}
	sendsMail := false
	for _, recipient := range configuration.AlertRecipients() {
		switch recipient.Kind {
		case config.RecipientDesktopNotification:
			section.items = append(section.items, checkDesktopNotifications(invocation))
		case config.RecipientEmail:
			sendsMail = true
		case config.RecipientProgram:
			section.items = append(section.items, checkAlertProgram(recipient.ProgramPath))
		}
	}
	if sendsMail {
		section.items = append(section.items, checkSendmail(configuration.General.SendmailProgram))
	}
	if len(section.items) > 0 {
		section.notes = append(section.notes, "Run `retro alerts send-test` to send a test message to each recipient.")
	}
	return section
}

// checkDesktopNotifications checks the program that shows desktop
// notifications. This program is the notifier app or osascript on macOS.
// It is notify-send on other systems.
func checkDesktopNotifications(invocation *invocation) doctorItem {
	if runtime.GOOS == "darwin" {
		return checkNotifierInstalled(invocation.paths.NotifierProgram)
	}
	notifySendPath, err := exec.LookPath("notify-send")
	if err != nil {
		return doctorItem{
			status: doctorProblem,
			text: "desktop notifications cannot appear, because notify-send is not installed. Install libnotify-bin on Debian and Ubuntu, " +
				"or libnotify on other systems",
		}
	}
	return doctorItem{
		status: doctorOK,
		text:   "desktop notifications: " + notifySendPath,
	}
}

// checkNotifierInstalled checks whether the notifier app exists at the path
// that `retro start` passes to the daemon on macOS.
func checkNotifierInstalled(notifierProgram paths.Location) doctorItem {
	_, err := os.Stat(notifierProgram.Path)
	if err != nil {
		return doctorItem{
			status: doctorAbsent,
			text: fmt.Sprintf("desktop notifications: the notifier app is not installed at %s (%s). Notifications appear as those "+
				"of Script Editor without the app. `make install` builds the app if Xcode's command line tools are installed",
				notifierProgram.Path, notifierProgram.ChosenBecause),
		}
	}
	return doctorItem{
		status: doctorOK,
		text: "desktop notifications: the notifier app is installed at " + notifierProgram.Path + ". macOS shows its notifications " +
			"only if you allow them in System Settings > Notifications > Retrospectrum",
	}
}

// checkAlertProgram checks whether an alert program can run.
func checkAlertProgram(programPath string) doctorItem {
	err := config.CheckProgramCanRun(programPath)
	if err != nil {
		return doctorItem{
			status: doctorProblem,
			text:   fmt.Sprintf("alert program %s cannot run, because %v", programPath, err),
		}
	}
	return doctorItem{
		status: doctorOK,
		text:   "alert program " + programPath,
	}
}

// checkSendmail checks the program that sends alert mail. The sendmail
// program of macOS hands the mail to Postfix, which keeps it in a local
// queue unless a relay host is configured.
func checkSendmail(sendmailProgram string) doctorItem {
	program := sendmailProgram
	if program == "" {
		program = config.DefaultSendmailProgram
	}
	err := config.CheckProgramCanRun(program)
	if err != nil {
		return doctorItem{
			status: doctorProblem,
			text: fmt.Sprintf("alert mail cannot be sent, because the sendmail program %s cannot run: %v. "+
				"Set sendmail in *** General *** to the full path of a program such as msmtp", program, err),
		}
	}
	if runtime.GOOS == "darwin" && program == config.DefaultSendmailProgram {
		return doctorItem{
			status: doctorAbsent,
			text: "alert mail: /usr/sbin/sendmail on macOS keeps mail in a local queue unless Postfix has a relay host. " +
				"Set sendmail in *** General *** to the full path of a program such as msmtp to deliver the mail through your provider",
		}
	}
	return doctorItem{
		status: doctorOK,
		text:   "alert mail: " + program,
	}
}

func checkDaemon(invocation *invocation, configurationPath string) doctorSection {
	section := doctorSection{
		title: "Daemon (retrospectrumd)",
		items: []doctorItem{
			checkDaemonInstalled(invocation.paths.DaemonProgram),
		},
	}
	section.items = append(section.items, checkDaemonRunning(invocation.paths.DaemonSocket.Path, configurationPath)...)
	if item, supported := checkServiceInstalled(invocation); supported {
		section.items = append(section.items, item)
	}
	return section
}

// checkDaemonInstalled checks whether the daemon program exists at the path
// that `retro start` uses.
func checkDaemonInstalled(daemonProgram paths.Location) doctorItem {
	err := checkDaemonProgramExists(daemonProgram)
	if err != nil {
		return doctorItem{
			status: doctorAbsent,
			text:   err.Error(),
		}
	}
	return doctorItem{
		status: doctorOK,
		text:   "installed at " + daemonProgram.Path,
	}
}

// checkDaemonRunning checks whether the daemon answers on its socket. It
// also checks that the daemon has the version of this retro program and
// that it uses the configuration that doctor checked.
func checkDaemonRunning(socketPath string, configurationPath string) []doctorItem {
	status, err := newDaemonClient(socketPath).status()
	if err != nil {
		return []doctorItem{{status: doctorAbsent, text: "not running: " + err.Error()}}
	}
	text := fmt.Sprintf("running, API on %s (process %d)", socketPath, status.DaemonProcessID)
	if status.MetricsAddress != nil {
		text += ", GET /metrics also on " + *status.MetricsAddress
	}
	items := []doctorItem{{status: doctorOK, text: text}}
	if mismatch := describeVersionMismatch(status); mismatch != "" {
		items = append(items, doctorItem{status: doctorProblem, text: mismatch})
	}
	if status.ConfigurationPath != configurationPath {
		items = append(items, doctorItem{
			status: doctorAbsent,
			text:   fmt.Sprintf("the daemon uses the configuration %s, while doctor checked %s", status.ConfigurationPath, configurationPath),
		})
	}
	return items
}

// checkServiceInstalled checks whether `retro service install` has
// installed the service. It returns false on systems without a supported
// service manager.
func checkServiceInstalled(invocation *invocation) (doctorItem, bool) {
	installation := newServiceInstallation(invocation, "", "")
	definition, err := newServiceDefinition(installation, invocation.paths.DaemonLogFile.Path, invocation.environment)
	if err != nil {
		return doctorItem{}, false
	}
	_, err = os.Stat(definition.filePath)
	if err != nil {
		return doctorItem{
			status: doctorAbsent,
			text:   fmt.Sprintf("%s does not start the daemon at login (install the service with `retro service install`)", definition.managerName),
		}, true
	}
	return doctorItem{
		status: doctorOK,
		text:   fmt.Sprintf("%s starts the daemon at login with %s", definition.managerName, definition.filePath),
	}, true
}
