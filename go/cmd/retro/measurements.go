package main

// This file contains the functions that find a target and read its
// measurements. The commands show, report, export, dump and import-rrdtool
// use them.

import (
	"errors"
	"fmt"
	"math"
	"os"
	"slices"
	"strings"
	"time"

	"retrospectrum/internal/config"
	"retrospectrum/internal/storage"
)

// noMeasurementsYet is the error for a target that does not have a data
// file because it has never been measured, as is normal for new targets.
type noMeasurementsYet struct {
	TargetIdentifier string
	DataFilePath     string
}

func (problem *noMeasurementsYet) Error() string {
	return fmt.Sprintf("%s has not been measured yet (%s does not exist)", problem.TargetIdentifier, problem.DataFilePath)
}

// printSeriesFailure prints why the series of a target could not be read,
// and returns exitFailure. The message also contains the advice of
// measuringAdvice for a target that has never been measured.
func printSeriesFailure(invocation *invocation, err error) int {
	var notMeasuredYet *noMeasurementsYet
	if errors.As(err, &notMeasuredYet) {
		advice := measuringAdvice(invocation, []string{notMeasuredYet.TargetIdentifier})
		return printFailure(invocation, "%v. %s", err, advice)
	}
	return printFailure(invocation, "%v", err)
}

// measuringAdvice returns what the user can do about targets that have
// never been measured, as one or more sentences without a final period. It
// asks the daemon for its status. The advice is to start the daemon if it
// is not running. The advice for a running daemon contains the time at
// which it measures the targets next. The advice is to reload the
// configuration for targets that the running daemon does not measure.
func measuringAdvice(invocation *invocation, targetIdentifiers []string) string {
	client := newDaemonClient(invocation.paths.DaemonSocket.Path)
	status, err := client.status()
	if err != nil {
		return "Start measuring with `retro start`"
	}
	probeNames := map[string]bool{}
	var measuredByDaemon []string
	for _, target := range status.Targets {
		if slices.Contains(targetIdentifiers, target.TargetIdentifier) {
			probeNames[target.ProbeName] = true
			measuredByDaemon = append(measuredByDaemon, target.TargetIdentifier)
		}
	}
	var notMeasuredByDaemon []string
	for _, targetIdentifier := range targetIdentifiers {
		if !slices.Contains(measuredByDaemon, targetIdentifier) {
			notMeasuredByDaemon = append(notMeasuredByDaemon, targetIdentifier)
		}
	}
	var sentences []string
	if len(measuredByDaemon) > 0 {
		sentences = append(sentences, nextRoundAdvice(status, probeNames, referToTargets(measuredByDaemon, targetIdentifiers)))
	}
	if len(notMeasuredByDaemon) > 0 {
		sentences = append(sentences, fmt.Sprintf("The running daemon does not measure %s yet. "+
			"Load the changed configuration with `retro reload`", referToTargets(notMeasuredByDaemon, targetIdentifiers)))
	}
	return strings.Join(sentences, ". ")
}

// nextRoundAdvice returns the sentences of measuringAdvice for targets
// that the running daemon measures with the probes in probeNames.
// targetReference refers to these targets, as in "it" or "them".
func nextRoundAdvice(status daemonStatus, probeNames map[string]bool, targetReference string) string {
	var nextRoundUnixSeconds int64
	for _, probe := range status.Probes {
		if !probeNames[probe.ProbeName] {
			continue
		}
		if probe.RoundInProgress {
			return fmt.Sprintf("The daemon is measuring %s now (run `retro status` to see the result)", targetReference)
		}
		if nextRoundUnixSeconds == 0 || probe.NextRoundUnixSeconds < nextRoundUnixSeconds {
			nextRoundUnixSeconds = probe.NextRoundUnixSeconds
		}
	}
	return fmt.Sprintf("The daemon is running. The next round that measures %s starts at %s "+
		"(run `retro status` to see its result)", targetReference, localClock(nextRoundUnixSeconds))
}

// referToTargets returns "it" or "them" when targets contains all of
// allTargets, and the identifiers of targets otherwise.
func referToTargets(targets []string, allTargets []string) string {
	if len(targets) < len(allTargets) {
		return strings.Join(targets, ", ")
	}
	if len(targets) == 1 {
		return "it"
	}
	return "them"
}

// stepInProgress is the step that contains the latest round of a target,
// while the series of the target does not contain any data. The archives
// contain a step only after the first round that follows its end. Charts
// and reports of a new target are empty until then.
type stepInProgress struct {
	latestRoundUnixSeconds int64
	stepEndUnixSeconds     int64
}

// findStepInProgress returns the step that contains the latest round in
// the data file at path, and true, when the series does not contain any
// data, the latest round is in the window, and its step ends after the
// series. Otherwise, it returns false.
func findStepInProgress(path string, series *storage.Series, windowStart time.Time, windowEnd time.Time) (stepInProgress, bool) {
	for _, lostPings := range series.LostPings {
		if !math.IsNaN(lostPings) {
			return stepInProgress{}, false
		}
	}
	latestRoundUnixSeconds, err := storage.LatestRoundUnixSeconds(path)
	// A file whose header cannot be read is reported by the commands that
	// read its rows. Therefore, the error is not repeated here.
	if err != nil || latestRoundUnixSeconds < windowStart.Unix() || latestRoundUnixSeconds > windowEnd.Unix() {
		return stepInProgress{}, false
	}
	// A round that ends exactly on a boundary belongs to the step that ends
	// there.
	stepSeconds := series.StepSeconds
	stepEndUnixSeconds := (latestRoundUnixSeconds + stepSeconds - 1) / stepSeconds * stepSeconds
	if stepEndUnixSeconds <= series.EndUnixSeconds {
		return stepInProgress{}, false
	}
	step := stepInProgress{
		latestRoundUnixSeconds: latestRoundUnixSeconds,
		stepEndUnixSeconds:     stepEndUnixSeconds,
	}
	return step, true
}

// openTarget loads the configuration and finds the target given by query.
// openTarget prints the reason and returns the exit status for the command
// if either step fails. Otherwise, the status is exitSuccess.
func openTarget(invocation *invocation, configurationPath string, query string) (*config.Configuration, *config.TargetSection, int) {
	configuration, err := loadConfiguration(invocation, configurationPath)
	if err != nil {
		return nil, nil, printConfigurationError(invocation, err)
	}
	target, err := configuration.FindTarget(query)
	if err != nil {
		return nil, nil, printFailure(invocation, "%v", err)
	}
	return configuration, target, exitSuccess
}

// readSeries reads a measured target's series over the window, in about
// rowCount rows. The error is a *noMeasurementsYet if the target does not
// have a data file.
func readSeries(configuration *config.Configuration, target *config.TargetSection, start time.Time, end time.Time, rowCount int) (*storage.Series, error) {
	if !target.IsMeasured() {
		return nil, fmt.Errorf("%s is a group, not a measured target", target.Identifier)
	}
	path := configuration.DataFilePath(target)
	_, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, &noMeasurementsYet{TargetIdentifier: target.Identifier, DataFilePath: path}
	}
	resolutionSeconds := (end.Unix() - start.Unix()) / int64(max(rowCount, 1))
	return storage.ReadSeries(path, start.Unix(), end.Unix(), max(resolutionSeconds, 1))
}
