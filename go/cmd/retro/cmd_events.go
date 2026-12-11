package main

// `retro events` prints the events that the daemon recorded in its event
// log.

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"

	"retrospectrum/internal/config"
	"retrospectrum/internal/suggest"
)

const eventsUsage = `usage: retro events [--last SPAN] [--target TARGET] [--kind KIND] [--follow] [--json]

List recorded events, oldest first, including alerts, sleep periods,
daemon restarts and configuration reloads. You can read events even when
the daemon is stopped. When the log reaches 4 MiB, the daemon rotates it
to events.jsonl.1. The command reads that file before the current log.

options:
  --last SPAN      show events from the last SPAN (default 24h), such as 90m or 7d
  --target TARGET  only the events of this target, such as Internet.Quad9 or
                   Quad9
  --kind KIND      filter by event kind (alert_raised) or prefix (alert matches
                   alert_raised and alert_cleared). Repeat --kind or separate
                   values with commas
  --follow         keep running and print each new event when the daemon
                   records it, until you press Ctrl-C
  --json           a JSON document, or with --follow one JSON object per line

See docs/API.md for the full list of event kinds.`

// maximumEventLineBytes is the longest line of the event log that `retro
// events` can read. Its limit of 1 MiB is far longer than any event that
// the daemon writes.
const maximumEventLineBytes = 1024 * 1024

// followPollInterval is the time between two reads of the event log with
// --follow. It is a variable so that tests can shorten it.
var followPollInterval = time.Second

// eventKinds are the values of event_kind that the daemon records
// (docs/API.md). --kind accepts them, and the words before their
// underscores, such as alert.
var eventKinds = []string{
	"daemon_started", "daemon_stopped", "configuration_warning", "configuration_reloaded",
	"configuration_reload_failed", "data_file_created", "alert_raised", "alert_cleared", "alert_matched",
	"notification_failed", "round_failed", "round_overran", "rounds_skipped", "computer_woke",
	"round_not_used_for_alerts", "alerts_not_evaluated", "alert_state_not_restored", "alert_state_not_saved",
	"events_not_written", "worker_exited", "alert_tested",
}

// eventKindColumnWidth is the width of the kind column of `retro events`,
// the length of the longest kind in eventKinds.
var eventKindColumnWidth = len(slices.MaxFunc(eventKinds, func(first string, second string) int {
	return len(first) - len(second)
}))

type eventsOptions struct {
	lastSpan        string // as written after --last, such as "24h"
	lastSpanSeconds int64
	filter          eventFilter
	follow          bool
	outputJSON      bool
}

// eventFilter selects the events of --target and --kind. Its zero value
// selects all events.
type eventFilter struct {
	// targetQuery is the value of --target, or empty for the events of all
	// targets and the events without a target.
	targetQuery string
	// kinds are the values of --kind. An event matches a kind that is equal
	// to its event_kind, or that is followed by an underscore at the start
	// of its event_kind.
	kinds []string
}

// matches returns true if the filter selects the event.
func (filter eventFilter) matches(event map[string]any) bool {
	if filter.targetQuery != "" {
		targetIdentifier, _ := event["target_identifier"].(string)
		if targetIdentifier != filter.targetQuery && !strings.HasSuffix(targetIdentifier, "."+filter.targetQuery) {
			return false
		}
	}
	if len(filter.kinds) == 0 {
		return true
	}
	eventKind, _ := event["event_kind"].(string)
	return slices.ContainsFunc(filter.kinds, func(kind string) bool {
		return kindMatches(kind, eventKind)
	})
}

// kindMatches returns true if eventKind is kind or starts with kind and an
// underscore.
func kindMatches(kind string, eventKind string) bool {
	return eventKind == kind || strings.HasPrefix(eventKind, kind+"_")
}

// selectEvents returns the events that the filter selects.
func (filter eventFilter) selectEvents(events []map[string]any) []map[string]any {
	selected := []map[string]any{}
	for _, event := range events {
		if filter.matches(event) {
			selected = append(selected, event)
		}
	}
	return selected
}

// eventsDocument is the JSON document of `retro events --json`. The events
// are the decoded lines of the event log without a fixed type, because
// their fields depend on the kind of event.
type eventsDocument struct {
	Events []map[string]any `json:"events"`
}

func runEvents(invocation *invocation, arguments []string) int {
	options, problem := parseEventsOptions(arguments)
	if problem != nil {
		return printUsageProblem(invocation, eventsUsage, problem)
	}
	eventLogPath := invocation.paths.EventLogFile.Path
	sinceUnixSeconds := time.Now().Add(-time.Duration(options.lastSpanSeconds) * time.Second).Unix()
	follower := &eventLogFollower{path: eventLogPath}
	defer follower.close()
	events, err := follower.readHistory(sinceUnixSeconds)
	missing := errors.Is(err, os.ErrNotExist)
	if err != nil && !missing {
		return printFailure(invocation, "%v", err)
	}
	events = options.filter.selectEvents(events)
	if options.follow {
		return followEvents(invocation, follower, events, options, nil)
	}
	if missing && !options.outputJSON {
		fmt.Fprintf(invocation.stdout, "No event log found at %s.\n", eventLogPath)
		return exitSuccess
	}
	if options.outputJSON {
		document := eventsDocument{
			Events: events,
		}
		return printJSON(invocation, document)
	}
	printEvents(invocation, events, options)
	return exitSuccess
}

func parseEventsOptions(arguments []string) (eventsOptions, *usageProblem) {
	flagSet := newFlagSet("events")
	lastSpan := flagSet.String("last", "24h", "")
	targetQuery := flagSet.String("target", "", "")
	var kinds stringList
	flagSet.Var(&kinds, "kind", "")
	follow := flagSet.Bool("follow", false, "")
	outputJSON := flagSet.Bool("json", false, "")
	positionals, problem := parseFlags(flagSet, arguments)
	if problem != nil {
		return eventsOptions{}, problem
	}
	if len(positionals) > 0 {
		return eventsOptions{}, newUsageProblem("events does not take positional arguments (%s). Use --target TARGET to filter by target", quotedArguments(positionals))
	}
	lastSpanSeconds, err := config.ParseTimeSpan(*lastSpan)
	if err != nil {
		return eventsOptions{}, newUsageProblem("%v", err)
	}
	var kindList []string
	for _, value := range kinds {
		for _, kind := range strings.Split(value, ",") {
			kind = strings.TrimSpace(kind)
			if kind == "" {
				continue
			}
			if !isKnownEventKind(kind) {
				return eventsOptions{}, newUsageProblem("unknown event kind %q%s", kind, suggest.DidYouMean(kind, eventKindSpellings()))
			}
			kindList = append(kindList, kind)
		}
	}
	options := eventsOptions{
		lastSpan:        *lastSpan,
		lastSpanSeconds: lastSpanSeconds,
		filter: eventFilter{
			targetQuery: *targetQuery,
			kinds:       kindList,
		},
		follow:     *follow,
		outputJSON: *outputJSON,
	}
	return options, nil
}

// eventKindSpellings returns the values of --kind that match events: the
// kinds and the words before their first underscores, such as alert.
func eventKindSpellings() []string {
	spellings := slices.Clone(eventKinds)
	for _, kind := range eventKinds {
		firstWord, _, _ := strings.Cut(kind, "_")
		if !slices.Contains(spellings, firstWord) {
			spellings = append(spellings, firstWord)
		}
	}
	return spellings
}

// isKnownEventKind returns true if the kind matches a kind in eventKinds.
func isKnownEventKind(kind string) bool {
	return slices.ContainsFunc(eventKinds, func(eventKind string) bool {
		return kindMatches(kind, eventKind)
	})
}

// rotatedEventLogPath is the path to which the daemon renames the event log
// before the log would grow beyond 4 MiB
// (Retrospectrumd.Events.rotated_path).
func rotatedEventLogPath(eventLogPath string) string {
	return eventLogPath + ".1"
}

// readHistory pins the current file before reading its predecessor. If the
// daemon replaces it in the meantime, retry with the two retained logs.
// Keep the current descriptor and any unfinished line for the first poll.
func (follower *eventLogFollower) readHistory(sinceUnixSeconds int64) ([]map[string]any, error) {
	for {
		current, err := os.Open(follower.path)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		follower.file = current
		events, err := readPreviousEvents(rotatedEventLogPath(follower.path), sinceUnixSeconds)
		previousMissing := errors.Is(err, os.ErrNotExist)
		if err != nil && !previousMissing {
			return nil, err
		}
		changed, err := follower.rotated()
		if err != nil {
			return nil, err
		}
		if changed {
			follower.close()
			continue
		}
		if current == nil {
			if previousMissing {
				return nil, os.ErrNotExist
			}
			return events, nil
		}
		currentEvents, partialLine, err := readEvents(current, sinceUnixSeconds)
		follower.partialLine = partialLine
		return append(events, currentEvents...), err
	}
}

func readPreviousEvents(path string, sinceUnixSeconds int64) ([]map[string]any, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	events, _, err := readEvents(file, sinceUnixSeconds)
	return events, err
}

// readEvents reads complete JSON lines and returns any unfinished last line.
func readEvents(eventLog *os.File, sinceUnixSeconds int64) ([]map[string]any, []byte, error) {
	var events []map[string]any
	lineNumber := 0
	reader := bufio.NewReader(eventLog)
	for {
		line, err := reader.ReadBytes('\n')
		lineNumber++
		if errors.Is(err, io.EOF) {
			return events, line, nil
		}
		if err != nil {
			return nil, nil, fmt.Errorf("reading %s: %w", eventLog.Name(), err)
		}
		if len(line) > maximumEventLineBytes {
			return nil, nil, fmt.Errorf("reading %s: line %d is longer than %d bytes", eventLog.Name(), lineNumber, maximumEventLineBytes)
		}
		event, isEvent := decodeEvent(line)
		if !isEvent || eventOccurredBefore(event, sinceUnixSeconds) {
			continue
		}
		events = append(events, event)
	}
}

// decodeEvent decodes one line of the event log. It returns false for
// lines that are not JSON objects.
func decodeEvent(line []byte) (map[string]any, bool) {
	var event map[string]any
	err := json.Unmarshal(line, &event)
	return event, err == nil && event != nil
}

// followEvents prints the events, and then each event that the daemon
// appends to the event log, until stop is closed. A nil stop channel is
// never closed. In that case, the command runs until it is interrupted.
func followEvents(invocation *invocation, follower *eventLogFollower, events []map[string]any,
	options eventsOptions, stop <-chan struct{}) int {
	for _, event := range events {
		printFollowedEvent(invocation, event, options.outputJSON)
	}
	if !options.outputJSON {
		fmt.Fprintf(invocation.stdout, "Waiting for new events in %s. Press Ctrl-C to stop.\n", follower.path)
	}
	ticker := time.NewTicker(followPollInterval)
	defer ticker.Stop()
	for {
		newEvents, err := follower.readNewEvents()
		if err != nil {
			return printFailure(invocation, "%v", err)
		}
		for _, event := range options.filter.selectEvents(newEvents) {
			printFollowedEvent(invocation, event, options.outputJSON)
		}
		select {
		case <-stop:
			return exitSuccess
		case <-ticker.C:
		}
	}
}

// printFollowedEvent prints one event of --follow, as a line of text or as
// one line of JSON.
func printFollowedEvent(invocation *invocation, event map[string]any, outputJSON bool) {
	if !outputJSON {
		printEvent(invocation, event)
		return
	}
	line, err := json.Marshal(event)
	if err != nil {
		// The event can be encoded again, because it was decoded from JSON.
		panic("invariant: an event of the event log cannot be encoded as JSON: " + err.Error())
	}
	fmt.Fprintf(invocation.stdout, "%s\n", line)
}

// eventLogFollower reads the lines that the daemon appends to the event
// log. It keeps the log open, so that it can read the rest of a log that
// the daemon renamed during a rotation.
type eventLogFollower struct {
	path        string
	file        *os.File // nil until the log exists
	partialLine []byte   // the start of a line that the daemon is still writing
}

// readNewEvents returns the events that were appended since the last call.
// It switches to a new log after a rotation, when the old one has been
// read to its end.
func (follower *eventLogFollower) readNewEvents() ([]map[string]any, error) {
	if follower.file == nil {
		file, err := os.Open(follower.path)
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		follower.file = file
	}
	// Check before reading so an append and rename just after EOF cannot
	// hide the last event. The next poll will drain the renamed log.
	rotated, err := follower.rotated()
	if err != nil {
		return nil, err
	}
	events, err := follower.readToEnd()
	if err != nil {
		return nil, err
	}
	if !rotated {
		return events, nil
	}
	// The daemon renamed the file that is open, and the remaining lines of
	// that file have been read. The next lines are in the new log.
	follower.close()
	follower.partialLine = nil
	newEvents, err := follower.readNewEvents()
	return append(events, newEvents...), err
}

// readToEnd reads newly appended bytes, keeping any unfinished line.
func (follower *eventLogFollower) readToEnd() ([]map[string]any, error) {
	data, err := io.ReadAll(follower.file)
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", follower.path, err)
	}
	data = append(follower.partialLine, data...)
	lastNewline := bytes.LastIndexByte(data, '\n')
	follower.partialLine = slices.Clone(data[lastNewline+1:])
	var events []map[string]any
	for _, line := range bytes.Split(data[:lastNewline+1], []byte("\n")) {
		if event, isEvent := decodeEvent(line); isEvent {
			events = append(events, event)
		}
	}
	return events, nil
}

// rotated returns true if the path of the event log no longer refers to
// the open file.
func (follower *eventLogFollower) rotated() (bool, error) {
	pathInfo, err := os.Stat(follower.path)
	if errors.Is(err, os.ErrNotExist) {
		return follower.file != nil, nil
	}
	if err != nil {
		return false, err
	}
	if follower.file == nil {
		return true, nil
	}
	openInfo, err := follower.file.Stat()
	if err != nil {
		return false, err
	}
	return !os.SameFile(openInfo, pathInfo), nil
}

func (follower *eventLogFollower) close() {
	if follower.file != nil {
		// An error from Close is not important, because the log is only read.
		follower.file.Close()
		follower.file = nil
	}
}

// eventUnixSeconds returns when the event occurred, and whether the event
// has a time.
func eventUnixSeconds(event map[string]any) (int64, bool) {
	occurredAtUnixSeconds, isNumber := event["occurred_at_unix_seconds"].(float64)
	return int64(occurredAtUnixSeconds), isNumber
}

// eventOccurredBefore returns true if the event has a time that is before
// sinceUnixSeconds.
func eventOccurredBefore(event map[string]any, sinceUnixSeconds int64) bool {
	occurredAtUnixSeconds, hasTime := eventUnixSeconds(event)
	return hasTime && occurredAtUnixSeconds < sinceUnixSeconds
}

// printEvents prints one line for each event, or a note when the last span
// does not contain any events.
func printEvents(invocation *invocation, events []map[string]any, options eventsOptions) {
	for _, event := range events {
		printEvent(invocation, event)
	}
	if len(events) > 0 {
		return
	}
	if options.filter.targetQuery != "" || len(options.filter.kinds) > 0 {
		fmt.Fprintf(invocation.stdout, "No events matched your filters in the last %s.\n", options.lastSpan)
		return
	}
	fmt.Fprintf(invocation.stdout, "No events in the log for the last %s.\n", options.lastSpan)
}

// printEvent prints the time, the kind and the description of the event on
// one line.
func printEvent(invocation *invocation, event map[string]any) {
	fmt.Fprintf(invocation.stdout, "%s  %-*v %v\n", eventLocalTime(event), eventKindColumnWidth, event["event_kind"], event["description"])
}

// eventLocalTime formats the time of the event in local time, or returns
// "-" when the event does not have a time.
func eventLocalTime(event map[string]any) string {
	occurredAtUnixSeconds, hasTime := eventUnixSeconds(event)
	if !hasTime {
		return "-"
	}
	return time.Unix(occurredAtUnixSeconds, 0).Local().Format("2006-01-02 15:04:05")
}
