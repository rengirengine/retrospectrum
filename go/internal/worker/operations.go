package worker

// This file contains the list of operations and their code.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"runtime"
	"strings"
	"time"

	"retrospectrum/internal/alertpattern"
	"retrospectrum/internal/config"
	"retrospectrum/internal/jsonnumber"
	"retrospectrum/internal/measure"
	"retrospectrum/internal/probe"
	"retrospectrum/internal/storage"
)

// operation is one operation of the protocol. Requests contain the name of
// the operation to run.
type operation struct {
	name string
	run  func(ctx context.Context, server *Server, rawArguments json.RawMessage) (any, *operationError)
}

// allOperations returns all operations, in the order in which they appear in
// the error message about an unknown operation.
func allOperations() []operation {
	return []operation{
		{name: "worker.describe", run: describe},
		{name: "configuration.load", run: loadConfiguration},
		{name: "probe.run_round", run: runRound},
		{name: "storage.record_round", run: recordRound},
		{name: "alerts.evaluate", run: evaluateAlerts},
	}
}

// findOperation returns the operation with this name, if there is one.
func findOperation(name string) (operation, bool) {
	for _, candidate := range allOperations() {
		if candidate.name == name {
			return candidate, true
		}
	}
	return operation{}, false
}

// operationNames returns the names of the operations in the order of
// allOperations.
func operationNames() []string {
	operations := allOperations()
	names := make([]string, 0, len(operations))
	for _, listed := range operations {
		names = append(names, listed.name)
	}
	return names
}

// describe returns the version of the worker and the platform it was built
// for. The daemon writes both into its daemon_started event.
func describe(_ context.Context, server *Server, rawArguments json.RawMessage) (any, *operationError) {
	var noArguments struct{}
	failure := decodeArguments(rawArguments, &noArguments)
	if failure != nil {
		return nil, failure
	}
	description := WorkerDescription{
		WorkerVersion:   server.version,
		OperatingSystem: runtime.GOOS,
		Architecture:    runtime.GOARCH,
	}
	return description, nil
}

// loadConfigurationArguments are the arguments of configuration.load.
type loadConfigurationArguments struct {
	ConfigurationPath    string `json:"configuration_path"`
	DefaultDataDirectory string `json:"default_data_directory"`
}

// loadConfiguration loads and checks a configuration file. Later operations
// use this configuration.
func loadConfiguration(_ context.Context, server *Server, rawArguments json.RawMessage) (any, *operationError) {
	var arguments loadConfigurationArguments
	failure := decodeArguments(rawArguments, &arguments)
	if failure != nil {
		return nil, failure
	}
	if arguments.ConfigurationPath == "" {
		return nil, newOperationError(KindInvalidArguments, "configuration_path is required")
	}
	options := config.LoadOptions{DefaultDataDirectory: arguments.DefaultDataDirectory}
	configuration, err := config.Load(arguments.ConfigurationPath, options)
	if err != nil {
		return nil, newOperationError(KindConfigurationInvalid, "%v", err)
	}
	server.replaceConfiguration(configuration)
	return newLoadedConfiguration(arguments.ConfigurationPath, configuration), nil
}

// newLoadedConfiguration builds the result of configuration.load.
func newLoadedConfiguration(configurationPath string, configuration *config.Configuration) LoadedConfiguration {
	loaded := LoadedConfiguration{
		ConfigurationPath: configurationPath,
		Warnings:          []string{},
		Alerts:            []LoadedAlert{},
		Mail: LoadedMailSettings{
			Sender:          configuration.Alerts.Sender,
			SendmailProgram: configuration.General.SendmailProgram,
		},
	}
	for _, warning := range configuration.Warnings {
		loaded.Warnings = append(loaded.Warnings, warning.String())
	}
	for _, probeName := range configuration.ProbeNames() {
		loaded.Probes = append(loaded.Probes, newLoadedProbe(configuration, probeName))
	}
	for _, target := range configuration.MeasuredTargets() {
		loaded.Targets = append(loaded.Targets, newLoadedTarget(target))
	}
	for _, alertName := range configuration.Alerts.Order {
		definition := configuration.Alerts.Definitions[alertName]
		loaded.Alerts = append(loaded.Alerts, newLoadedAlert(alertName, definition))
	}
	return loaded
}

// newLoadedProbe returns the description of a probe in the result of
// configuration.load.
func newLoadedProbe(configuration *config.Configuration, probeName string) LoadedProbe {
	instance := configuration.Probes[probeName]
	loaded := LoadedProbe{
		ProbeName:         probeName,
		ProbeType:         instance.Type,
		StepSeconds:       instance.StepSeconds,
		PingsPerRound:     instance.PingsPerRound,
		Offset:            instance.Offset,
		TargetIdentifiers: []string{},
	}
	for _, target := range configuration.TargetsOfProbe(probeName) {
		loaded.TargetIdentifiers = append(loaded.TargetIdentifiers, target.Identifier)
		// A data file that cannot be examined for another reason counts as
		// existing, because the daemon then keeps the regular schedule.
		_, err := os.Stat(configuration.DataFilePath(target))
		if !errors.Is(err, os.ErrNotExist) {
			loaded.MeasuredBefore = true
		}
	}
	return loaded
}

// newLoadedTarget returns the description of a measured target in the
// result of configuration.load.
func newLoadedTarget(target *config.TargetSection) LoadedTarget {
	alertNames := target.AlertNames
	if alertNames == nil {
		alertNames = []string{}
	}
	loaded := LoadedTarget{
		TargetIdentifier:     target.Identifier,
		Host:                 target.Host,
		ProbeName:            target.ProbeName,
		AlertNames:           alertNames,
		AdditionalRecipients: newLoadedRecipients(target.AdditionalRecipients),
	}
	return loaded
}

// newLoadedAlert returns the description of an alert in the result of
// configuration.load.
func newLoadedAlert(alertName string, definition *config.AlertDefinition) LoadedAlert {
	loaded := LoadedAlert{
		AlertName:           alertName,
		AlertType:           string(definition.Type),
		Pattern:             definition.Pattern.Source,
		PatternExplanation:  definition.Pattern.Explain(),
		HistoryRoundsNeeded: definition.Pattern.HistoryRoundsNeeded(),
		RecipientList:       newLoadedRecipients(definition.RecipientList),
		EdgeTriggered:       definition.EdgeTrigger,
		Comment:             definition.Comment,
	}
	return loaded
}

// newLoadedRecipients returns the description of a list of recipients in the
// result of configuration.load. It returns an empty slice for an empty list
// of recipients. JSON encodes that slice as []. Nil slices would be encoded
// as null.
func newLoadedRecipients(recipients []config.Recipient) []LoadedRecipient {
	loaded := []LoadedRecipient{}
	for _, recipient := range recipients {
		loadedRecipient := LoadedRecipient{
			RecipientKind: string(recipient.Kind),
			EmailAddress:  recipient.EmailAddress,
			ProgramPath:   recipient.ProgramPath,
		}
		loaded = append(loaded, loadedRecipient)
	}
	return loaded
}

// runRoundArguments are the arguments of probe.run_round.
type runRoundArguments struct {
	ProbeName string `json:"probe_name"`
}

// runRound measures one round for all targets of a probe. It does not store
// the results.
func runRound(ctx context.Context, server *Server, rawArguments json.RawMessage) (any, *operationError) {
	var arguments runRoundArguments
	failure := decodeArguments(rawArguments, &arguments)
	if failure != nil {
		return nil, failure
	}
	configuration, failure := server.loadedConfiguration()
	if failure != nil {
		return nil, failure
	}
	instance, isConfigured := configuration.Probes[arguments.ProbeName]
	if !isConfigured {
		return nil, newOperationError(KindInvalidArguments, "the loaded configuration does not contain a probe %q (its probes are %s)",
			arguments.ProbeName, strings.Join(configuration.ProbeNames(), ", "))
	}
	request := configuration.RoundRequest(instance)
	outcome := RoundOutcome{
		ProbeName: arguments.ProbeName,
		ProbeType: instance.Type,
		Notes:     []string{},
		Targets:   []TargetOutcome{},
	}
	if len(request.Targets) == 0 {
		now := fractionalUnixSeconds(time.Now())
		outcome.RoundStartedAtUnixSeconds = now
		outcome.RoundFinishedAtUnixSeconds = now
		outcome.Notes = append(outcome.Notes, "the probe does not have any targets")
		return outcome, nil
	}
	// The round must finish within its step, because the next round starts
	// one step after this one.
	roundContext, cancel := context.WithTimeout(ctx, time.Duration(instance.StepSeconds)*time.Second)
	defer cancel()
	result, err := probe.RunRound(roundContext, request)
	if err != nil {
		return nil, newOperationError(KindRoundFailed, "%v", err)
	}
	outcome.ProbeType = result.ProbeType
	outcome.RoundStartedAtUnixSeconds = fractionalUnixSeconds(result.StartedAt)
	outcome.RoundFinishedAtUnixSeconds = fractionalUnixSeconds(result.FinishedAt)
	outcome.Notes = append(outcome.Notes, result.Notes...)
	for _, targetResult := range result.Targets {
		outcome.Targets = append(outcome.Targets, newTargetOutcome(targetResult, instance.PingsPerRound))
	}
	return outcome, nil
}

// newTargetOutcome returns the description of one target in the result of
// probe.run_round.
func newTargetOutcome(targetResult probe.TargetRoundResult, pingsPerRound int) TargetOutcome {
	summary := measure.Summarize(targetResult.RoundTripTimesSeconds, pingsPerRound)
	outcome := TargetOutcome{
		TargetIdentifier:                targetResult.TargetIdentifier,
		ProbedAddress:                   targetResult.ProbedAddress,
		PingsSent:                       pingsPerRound,
		PingsLost:                       summary.LostPings,
		PacketLossPercent:               summary.PacketLossPercent(),
		MedianRoundTripTimeMilliseconds: jsonnumber.NullWhenNotFinite(summary.MedianSeconds * 1000),
		RoundTripTimesSeconds:           jsonnumber.NullsWhenNotFinite(targetResult.RoundTripTimesSeconds),
		ErrorMessage:                    targetResult.ErrorMessage,
	}
	return outcome
}

// fractionalUnixSeconds returns a time in Unix seconds, including the
// fraction of a second.
func fractionalUnixSeconds(moment time.Time) float64 {
	return float64(moment.UnixNano()) / 1e9
}

// recordRoundArguments are the arguments of storage.record_round.
type recordRoundArguments struct {
	ProbeName            string                `json:"probe_name"`
	TimestampUnixSeconds int64                 `json:"timestamp_unix_seconds"`
	Targets              []recordedTargetTimes `json:"targets"`
}

// recordedTargetTimes contains the round-trip times of one target to
// store, with null for lost pings.
type recordedTargetTimes struct {
	TargetIdentifier      string     `json:"target_identifier"`
	RoundTripTimesSeconds []*float64 `json:"round_trip_times_seconds"`
}

// recordRound stores the round-trip times of one round for the targets of a
// probe. It creates the files that do not exist yet.
func recordRound(_ context.Context, server *Server, rawArguments json.RawMessage) (any, *operationError) {
	var arguments recordRoundArguments
	failure := decodeArguments(rawArguments, &arguments)
	if failure != nil {
		return nil, failure
	}
	configuration, failure := server.loadedConfiguration()
	if failure != nil {
		return nil, failure
	}
	instance, isConfigured := configuration.Probes[arguments.ProbeName]
	if !isConfigured {
		return nil, newOperationError(KindInvalidArguments, "the loaded configuration does not contain a probe %q", arguments.ProbeName)
	}
	if arguments.TimestampUnixSeconds <= 0 {
		return nil, newOperationError(KindInvalidArguments, "timestamp_unix_seconds must be a positive Unix time")
	}
	layout := storage.LayoutForProbe(instance, configuration.Database)
	outcome := RecordOutcome{TimestampUnixSeconds: arguments.TimestampUnixSeconds, Targets: []StoredOutcome{}}
	for _, targetTimes := range arguments.Targets {
		stored := storeTargetRound(configuration, arguments.ProbeName, arguments.TimestampUnixSeconds, layout, targetTimes)
		outcome.Targets = append(outcome.Targets, stored)
	}
	return outcome, nil
}

// storeTargetRound stores the round-trip times of one target. The error is
// written to the outcome of the target if the target does not belong to the
// probe or the round cannot be stored in its file. The operation itself
// still succeeds.
func storeTargetRound(configuration *config.Configuration, probeName string, timestampUnixSeconds int64,
	layout storage.Layout, targetTimes recordedTargetTimes) StoredOutcome {
	stored := StoredOutcome{TargetIdentifier: targetTimes.TargetIdentifier}
	target, err := configuration.FindTarget(targetTimes.TargetIdentifier)
	isProbeTarget := err == nil && target.Identifier == targetTimes.TargetIdentifier &&
		target.ProbeName == probeName && target.IsMeasured()
	if !isProbeTarget {
		stored.ErrorMessage = fmt.Sprintf("%q is not a target of probe %s", targetTimes.TargetIdentifier, probeName)
		return stored
	}
	stored.DataFilePath = configuration.DataFilePath(target)
	createdNewFile, err := storage.EnsureDataFile(stored.DataFilePath, layout, timestampUnixSeconds)
	stored.CreatedNewFile = createdNewFile
	if err != nil {
		stored.ErrorMessage = err.Error()
		return stored
	}
	roundTripTimesSeconds := jsonnumber.NaNsWhenNull(targetTimes.RoundTripTimesSeconds)
	summary, err := storage.RecordRound(stored.DataFilePath, timestampUnixSeconds, roundTripTimesSeconds,
		layout.PingsPerRound)
	stored.PingsLost = summary.LostPings
	stored.PacketLossPercent = summary.PacketLossPercent()
	stored.MedianRoundTripTimeMilliseconds = jsonnumber.NullWhenNotFinite(summary.MedianSeconds * 1000)
	if err != nil {
		stored.ErrorMessage = err.Error()
		return stored
	}
	stored.Stored = true
	return stored
}

// evaluateAlertsArguments are the arguments of alerts.evaluate.
type evaluateAlertsArguments struct {
	Evaluations []alertEvaluationRequest `json:"evaluations"`
}

// alertEvaluationRequest contains the name of an alert and the history to
// compare its pattern with. The values are loss percentages or median
// milliseconds, oldest first, with null where a value is unknown.
// EarlierRoundsUnknown is false when the daemon omits it.
type alertEvaluationRequest struct {
	AlertName            string     `json:"alert_name"`
	Values               []*float64 `json:"values"`
	CompleteSinceStart   bool       `json:"complete_since_start"`
	EarlierRoundsUnknown bool       `json:"earlier_rounds_unknown"`
}

// evaluateAlerts compares alert patterns with the histories that the
// daemon stores.
func evaluateAlerts(_ context.Context, server *Server, rawArguments json.RawMessage) (any, *operationError) {
	var arguments evaluateAlertsArguments
	failure := decodeArguments(rawArguments, &arguments)
	if failure != nil {
		return nil, failure
	}
	configuration, failure := server.loadedConfiguration()
	if failure != nil {
		return nil, failure
	}
	evaluations := AlertEvaluations{Evaluations: []AlertEvaluation{}}
	for _, evaluationRequest := range arguments.Evaluations {
		definition, isConfigured := configuration.Alerts.Definitions[evaluationRequest.AlertName]
		if !isConfigured {
			return nil, newOperationError(KindInvalidArguments, "the loaded configuration does not contain an alert %q (its alerts are %s)",
				evaluationRequest.AlertName, strings.Join(configuration.Alerts.Order, ", "))
		}
		history := alertpattern.History{
			Values:               jsonnumber.NaNsWhenNull(evaluationRequest.Values),
			CompleteSinceStart:   evaluationRequest.CompleteSinceStart,
			EarlierRoundsUnknown: evaluationRequest.EarlierRoundsUnknown,
		}
		evaluation := AlertEvaluation{
			AlertName:                          evaluationRequest.AlertName,
			PatternMatches:                     definition.Pattern.Matches(history),
			PatternCouldMatchWithEarlierRounds: definition.Pattern.CouldMatchWithEarlierRounds(history),
		}
		evaluations.Evaluations = append(evaluations.Evaluations, evaluation)
	}
	return evaluations, nil
}
