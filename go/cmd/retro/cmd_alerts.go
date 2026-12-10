package main

// `retro alerts list` prints the configured alerts. The subcommands explain
// and test print an alert pattern in plain English and check a pattern
// against a history given on the command line, respectively. The subcommand
// send-test asks the daemon to send test messages to the recipients.

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"

	"retrospectrum/internal/alertpattern"
	"retrospectrum/internal/config"
	"retrospectrum/internal/textfmt"
)

const alertsUsage = `usage: retro alerts SUBCOMMAND [options]

subcommands:
  list [--config FILE]                     the alerts in plain English and the
                                           targets that use them
  explain [--type loss|rtt] PATTERN|NAME   a pattern (or a configured alert) in
                                           plain English
  test --pattern P --history H [--type T] [--complete-since-start]
                                           check a pattern against a history,
                                           oldest first, such as "0,5,U,20"
  send-test [ALERT]                        send a test message to the
                                           recipients of ALERT, or of all
                                           alerts, through the daemon

Thresholds in loss patterns are percentages of packet loss (>10%).
Thresholds in rtt patterns are median round-trip times in milliseconds
(>100). Patterns can also contain U for an unknown value, *N* for up to N
rounds with any value and ==S for the start of measuring. Patterns that
contain % are loss patterns. All other patterns are rtt patterns. The --type
option overrides this rule.`

const alertsListUsage = `usage: retro alerts list [--config FILE]

This command prints each configured alert with its pattern in plain
English, its recipients and the targets that use it.`

const alertsExplainUsage = `usage: retro alerts explain [--type loss|rtt] [--config FILE] PATTERN|NAME

This command prints a pattern, or the pattern of the configured alert NAME,
in plain English. Patterns that contain % are loss patterns. All other
patterns are rtt patterns. The --type option overrides this rule.`

const alertsTestUsage = `usage: retro alerts test --pattern P --history H [--type loss|rtt] [--complete-since-start]

This command checks whether the pattern P matches the history H. The
history lists the values of the rounds, oldest first, such as "0,5,U,20".
U is an unknown value. Add --complete-since-start when the history starts
with the first round after measuring started. Patterns that start with ==S
match only with this option.`

const alertsSendTestUsage = `usage: retro alerts send-test [ALERT]

This command asks the running daemon to send a test message to each
recipient of ALERT, or of all alerts. The recipients include the alertees
of the targets that use the alert. Desktop notifications and mail are
marked as tests. Programs receive the usual arguments of the alert. Their
environment variable RETROSPECTRUM_ALERT_TEST is set to 1. The command
prints the result of each delivery. Its exit status is 1 when a delivery
failed. Use it to check that notifications appear, that mail arrives and
that alert programs work.`

// alertsSubcommands returns the subcommands of `retro alerts`.
func alertsSubcommands() []command {
	return []command{
		{name: "list", usage: alertsListUsage, run: runAlertsList},
		{name: "explain", usage: alertsExplainUsage, run: runAlertsExplain},
		{name: "test", usage: alertsTestUsage, run: runAlertsTest},
		{name: "send-test", usage: alertsSendTestUsage, run: runAlertsSendTest},
	}
}

func runAlerts(invocation *invocation, arguments []string) int {
	return runSubcommand(invocation, "alerts", alertsUsage, alertsSubcommands(), arguments)
}

type alertsListOptions struct {
	configurationPath string
}

func runAlertsList(invocation *invocation, arguments []string) int {
	options, problem := parseAlertsListOptions(invocation, arguments)
	if problem != nil {
		return printUsageProblem(invocation, alertsListUsage, problem)
	}
	configuration, err := loadConfiguration(invocation, options.configurationPath)
	if err != nil {
		return printConfigurationError(invocation, err)
	}
	if len(configuration.Alerts.Order) == 0 {
		fmt.Fprintln(invocation.stdout, "The configuration does not contain any alerts.")
		return exitSuccess
	}
	for _, alertName := range configuration.Alerts.Order {
		alert := configuration.Alerts.Definitions[alertName]
		printAlert(invocation, alertName, alert, targetsUsingAlert(configuration, alertName))
	}
	return exitSuccess
}

func parseAlertsListOptions(invocation *invocation, arguments []string) (alertsListOptions, *usageProblem) {
	flagSet := newFlagSet("alerts list")
	configurationPath := addConfigurationFlag(invocation, flagSet)
	problem := parseFlagsWithoutArguments(flagSet, arguments)
	if problem != nil {
		return alertsListOptions{}, problem
	}
	options := alertsListOptions{
		configurationPath: *configurationPath,
	}
	return options, nil
}

// targetsUsingAlert returns the identifiers of the measured targets whose
// alerts setting contains alertName. The target appears twice in the list
// if its setting contains the alert twice.
func targetsUsingAlert(configuration *config.Configuration, alertName string) []string {
	var targetIdentifiers []string
	for _, target := range configuration.MeasuredTargets() {
		for _, targetAlertName := range target.AlertNames {
			if targetAlertName == alertName {
				targetIdentifiers = append(targetIdentifiers, target.Identifier)
			}
		}
	}
	return targetIdentifiers
}

// printAlert prints one alert for `retro alerts list`, together with its
// pattern in plain English and the targets that use the alert.
func printAlert(invocation *invocation, alertName string, alert *config.AlertDefinition, targetIdentifiers []string) {
	whenItNotifies := "in every matching round"
	if alert.EdgeTrigger {
		whenItNotifies = "when the pattern starts and when it stops matching (edgetrigger)"
	}
	fmt.Fprintf(invocation.stdout, "%s (%s): %s\n", alertName, alert.Type, alert.Pattern.Source)
	fmt.Fprintf(invocation.stdout, "  %s\n", alert.Pattern.Explain())
	if alert.Recipients == "" {
		fmt.Fprintln(invocation.stdout, "  recipients: none (only the alertees of its targets are notified)")
	} else {
		fmt.Fprintf(invocation.stdout, "  recipients: %s\n", alert.Recipients)
	}
	fmt.Fprintf(invocation.stdout, "  notifications: %s\n", whenItNotifies)
	fmt.Fprintf(invocation.stdout, "  targets: %s\n", strings.Join(targetIdentifiers, ", "))
}

type alertsExplainOptions struct {
	configurationPath  string
	patternType        string
	patternOrAlertName string
}

func runAlertsExplain(invocation *invocation, arguments []string) int {
	options, problem := parseAlertsExplainOptions(invocation, arguments)
	if problem != nil {
		return printUsageProblem(invocation, alertsExplainUsage, problem)
	}
	alert, found := findConfiguredAlert(invocation, options.configurationPath, options.patternOrAlertName)
	if found {
		fmt.Fprintf(invocation.stdout, "%s (%s): %s\n%s\n", alert.Name, alert.Type, alert.Pattern.Source, alert.Pattern.Explain())
		return exitSuccess
	}
	kind, inferredKindNote := patternKind(options.patternType, options.patternOrAlertName)
	pattern, err := alertpattern.Parse(kind, options.patternOrAlertName)
	if err != nil {
		return printFailure(invocation, "%v", err)
	}
	if inferredKindNote != "" {
		fmt.Fprintln(invocation.stdout, inferredKindNote)
	}
	fmt.Fprintln(invocation.stdout, pattern.Explain())
	return exitSuccess
}

func parseAlertsExplainOptions(invocation *invocation, arguments []string) (alertsExplainOptions, *usageProblem) {
	flagSet := newFlagSet("alerts explain")
	patternType := flagSet.String("type", "", "")
	configurationPath := addConfigurationFlag(invocation, flagSet)
	positionals, problem := parseFlags(flagSet, arguments)
	if problem != nil {
		return alertsExplainOptions{}, problem
	}
	if len(positionals) != 1 {
		return alertsExplainOptions{}, newUsageProblem("alerts explain requires one PATTERN or alert NAME")
	}
	options := alertsExplainOptions{
		configurationPath:  *configurationPath,
		patternType:        *patternType,
		patternOrAlertName: positionals[0],
	}
	return options, nil
}

// findConfiguredAlert returns the alert with the given name from the
// configuration at configurationPath. It ignores the error and does not
// return an alert if the configuration cannot be loaded. `retro alerts
// explain` also accepts patterns without a configuration.
func findConfiguredAlert(invocation *invocation, configurationPath string, name string) (*config.AlertDefinition, bool) {
	configuration, err := loadConfiguration(invocation, configurationPath)
	if err != nil {
		return nil, false
	}
	alert, found := configuration.Alerts.Definitions[name]
	return alert, found
}

type alertsTestOptions struct {
	patternType        string
	patternSource      string
	historyText        string
	completeSinceStart bool
}

func runAlertsTest(invocation *invocation, arguments []string) int {
	options, problem := parseAlertsTestOptions(arguments)
	if problem != nil {
		return printUsageProblem(invocation, alertsTestUsage, problem)
	}
	kind, inferredKindNote := patternKind(options.patternType, options.patternSource)
	pattern, err := alertpattern.Parse(kind, options.patternSource)
	if err != nil {
		return printFailure(invocation, "%v", err)
	}
	// Only the error of the pattern is printed if both the pattern and the
	// history are invalid. The history is parsed after the pattern.
	historyValues, problem := parseHistory(options.historyText)
	if problem != nil {
		return printUsageProblem(invocation, alertsTestUsage, problem)
	}
	if inferredKindNote != "" {
		fmt.Fprintln(invocation.stdout, inferredKindNote)
	}
	history := alertpattern.History{
		Values:             historyValues,
		CompleteSinceStart: options.completeSinceStart,
	}
	matches := "no"
	if pattern.Matches(history) {
		matches = "yes"
	}
	fmt.Fprintf(invocation.stdout, "%s\nhistory (oldest first): %s\nmatches: %s\n", pattern.Explain(), options.historyText, matches)
	return exitSuccess
}

func parseAlertsTestOptions(arguments []string) (alertsTestOptions, *usageProblem) {
	flagSet := newFlagSet("alerts test")
	patternType := flagSet.String("type", "", "")
	patternSource := flagSet.String("pattern", "", "")
	historyText := flagSet.String("history", "", "")
	completeSinceStart := flagSet.Bool("complete-since-start", false, "")
	problem := parseFlagsWithoutArguments(flagSet, arguments)
	if problem != nil {
		return alertsTestOptions{}, problem
	}
	if *patternSource == "" || *historyText == "" {
		return alertsTestOptions{}, newUsageProblem("alerts test requires --pattern and --history")
	}
	options := alertsTestOptions{
		patternType:        *patternType,
		patternSource:      *patternSource,
		historyText:        *historyText,
		completeSinceStart: *completeSinceStart,
	}
	return options, nil
}

// parseHistory reads the comma-separated values of --history, oldest
// first. The values are numbers, optionally followed by "%", or U for an
// unknown value.
func parseHistory(historyText string) ([]float64, *usageProblem) {
	var values []float64
	for _, field := range strings.Split(historyText, ",") {
		valueText := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(field), "%"))
		if strings.EqualFold(valueText, "U") {
			values = append(values, math.NaN())
			continue
		}
		value, err := strconv.ParseFloat(valueText, 64)
		if err != nil {
			return nil, newUsageProblem("history value %q is neither a number nor U", valueText)
		}
		values = append(values, value)
	}
	return values, nil
}

// patternKind returns the kind of a pattern, which is the value of --type
// when that flag is given. Otherwise, patterns that contain "%" are loss
// patterns. All other patterns are rtt patterns. In that case, patternKind
// also returns a note for the user about the inferred kind.
func patternKind(patternType string, patternSource string) (alertpattern.Kind, string) {
	if patternType != "" {
		return alertpattern.Kind(patternType), ""
	}
	if strings.Contains(patternSource, "%") {
		return alertpattern.KindPacketLossPercent, "(type loss, inferred because the pattern contains %)"
	}
	return alertpattern.KindMedianRoundTripTimeMilliseconds, "(type rtt, inferred because the pattern does not contain %)"
}

// runAlertsSendTest asks the daemon to deliver a test message to the
// recipients of one alert or of all alerts, and prints the deliveries.
func runAlertsSendTest(invocation *invocation, arguments []string) int {
	positionals, problem := parseFlags(newFlagSet("alerts send-test"), arguments)
	if problem != nil {
		return printUsageProblem(invocation, alertsSendTestUsage, problem)
	}
	if len(positionals) > 1 {
		return printUsageProblem(invocation, alertsSendTestUsage, newUsageProblem("alerts send-test accepts at most one ALERT"))
	}
	alertName := ""
	if len(positionals) == 1 {
		alertName = positionals[0]
	}
	// Programs and mail may take many seconds. The note goes to standard
	// error, so that the output stays the same as without it.
	fmt.Fprintln(invocation.stderr, "retro asks retrospectrumd to send the test messages. Each program or mail can take up to 90 seconds.")
	answer, err := newDaemonClient(invocation.paths.DaemonSocket.Path).sendTestAlerts(alertName)
	var refusal *daemonRefusal
	if errors.As(err, &refusal) && refusal.errorMessage != "" {
		return printFailure(invocation, "the test messages were not sent: %s", refusal.errorMessage)
	}
	if err != nil {
		return printFailure(invocation, "%v", err)
	}
	if len(answer.Deliveries) == 0 && alertName != "" {
		fmt.Fprintf(invocation.stdout, "Neither the alert %s nor the targets that use it have recipients.\n", alertName)
		return exitSuccess
	}
	if len(answer.Deliveries) == 0 {
		fmt.Fprintln(invocation.stdout, "The targets of the daemon do not use alerts with recipients.")
		return exitSuccess
	}
	return printTestDeliveries(invocation, answer.Deliveries)
}

var testDeliveryColumns = []textfmt.Column{
	{Title: "alert"},
	{Title: "target"},
	{Title: "recipient"},
	{Title: "result"},
}

// printTestDeliveries prints one row per delivery and the errors of the
// failed deliveries below the table. It returns exitFailure when a
// delivery failed.
func printTestDeliveries(invocation *invocation, deliveries []testDelivery) int {
	var rows [][]string
	var problems []string
	for _, delivery := range deliveries {
		result := fmt.Sprintf("delivered in %s s", strconv.FormatFloat(float64(delivery.DurationMilliseconds)/1000, 'f', 1, 64))
		if !delivery.Succeeded {
			result = "failed"
			message := "the daemon did not report a reason"
			if delivery.ErrorMessage != nil && *delivery.ErrorMessage != "" {
				message = *delivery.ErrorMessage
			}
			problems = append(problems, fmt.Sprintf("  %s: %s", delivery.Recipient, message))
		}
		rows = append(rows, []string{delivery.AlertName, delivery.TargetIdentifier, delivery.Recipient, result})
	}
	failedCount := len(problems)
	fmt.Fprintf(invocation.stdout, "retrospectrumd sent %s. %s\n\n", plural(len(deliveries), "test message"),
		describeDeliveryOutcome(len(deliveries), failedCount))
	textfmt.Table(invocation.stdout, testDeliveryColumns, rows)
	if failedCount == 0 {
		fmt.Fprintf(invocation.stdout, "\nCheck that %s.\n", describeDeliveryChecks(deliveries))
		return exitSuccess
	}
	fmt.Fprintf(invocation.stdout, "\nproblems:\n%s\n", strings.Join(problems, "\n"))
	return exitFailure
}

// describeDeliveryOutcome returns the sentence about the outcome of the
// deliveries, such as "All of them were delivered."
func describeDeliveryOutcome(sentCount int, failedCount int) string {
	switch {
	case sentCount == 1 && failedCount == 0:
		return "It was delivered."
	case sentCount == 1:
		return "It was not delivered."
	case failedCount == 0:
		return "All of them were delivered."
	case failedCount == sentCount:
		return "None of them were delivered."
	}
	return fmt.Sprintf("%d of them could not be delivered.", failedCount)
}

// describeDeliveryChecks returns what the user should check after the
// deliveries, such as "the notifications appeared and the mail arrived".
func describeDeliveryChecks(deliveries []testDelivery) string {
	checks := map[string]string{
		"desktop_notification": "the notifications appeared",
		"email":                "the mail arrived",
		"program":              "the alert programs did what you expect",
	}
	var sentences []string
	for _, kind := range []string{"desktop_notification", "email", "program"} {
		usesKind := slices.ContainsFunc(deliveries, func(delivery testDelivery) bool {
			return delivery.RecipientKind == kind
		})
		if usesKind {
			sentences = append(sentences, checks[kind])
		}
	}
	if len(sentences) == 0 {
		return "the test messages arrived"
	}
	return joinWithConjunction(sentences, "and")
}
