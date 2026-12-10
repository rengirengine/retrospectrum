package main

// This file contains the client of retrospectrumd. The client sends HTTP
// requests over the Unix socket of the daemon. The documents of
// docs/API.md are declared here as Go types, with the fields that retro
// reads or sends.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"time"
)

// daemonClient sends requests to the daemon over its Unix socket.
type daemonClient struct {
	socketPath string
	httpClient *http.Client
}

// newDaemonClient returns a client of the daemon that listens on
// socketPath. Requests fail when the daemon does not answer within 10
// seconds.
func newDaemonClient(socketPath string) *daemonClient {
	dialer := &net.Dialer{}
	transport := &http.Transport{
		// The network and the address in the URL of the request are ignored,
		// because the client always connects to the Unix socket of the
		// daemon.
		DialContext: func(ctx context.Context, network string, address string) (net.Conn, error) {
			return dialer.DialContext(ctx, "unix", socketPath)
		},
	}
	httpClient := &http.Client{
		Timeout:   10 * time.Second,
		Transport: transport,
	}
	return &daemonClient{
		socketPath: socketPath,
		httpClient: httpClient,
	}
}

// daemonRefusal is an answer of the daemon with an HTTP status of 300 or
// higher, which means that the daemon did not perform the request. The
// reason is in the error_message field of the answer.
type daemonRefusal struct {
	httpStatus   string // "422 Unprocessable Entity"
	errorMessage string // empty when the answer does not contain a reason
}

func (refusal *daemonRefusal) Error() string {
	if refusal.errorMessage == "" {
		return "the daemon answered " + refusal.httpStatus
	}
	return "the daemon answered " + refusal.httpStatus + ": " + refusal.errorMessage
}

// status requests the status of the daemon (GET /v1/status).
func (client *daemonClient) status() (daemonStatus, error) {
	var status daemonStatus
	err := client.request(http.MethodGet, "/v1/status", &status)
	return status, err
}

// statusDocument requests the status of the daemon and returns the whole
// answer, including the fields that daemonStatus does not declare.
// `retro status --json` prints this document with sorted keys, because the
// objects of the answer are decoded into maps.
func (client *daemonClient) statusDocument() (any, error) {
	var document any
	err := client.request(http.MethodGet, "/v1/status", &document)
	return document, err
}

// reload requests that the daemon read its configuration file again
// (POST /v1/reload).
func (client *daemonClient) reload() (reloadAnswer, error) {
	var answer reloadAnswer
	err := client.request(http.MethodPost, "/v1/reload", &answer)
	return answer, err
}

// testAlertsTimeout is the longest time that the daemon may take to send
// test messages. The daemon waits up to 90 seconds for each delivery and
// runs at most 8 deliveries at a time.
const testAlertsTimeout = 10 * time.Minute

// sendTestAlerts requests that the daemon send a test message to the
// recipients of the alert, or of all alerts when alertName is empty
// (POST /v1/alerts/test).
func (client *daemonClient) sendTestAlerts(alertName string) (testAlertsAnswer, error) {
	var answer testAlertsAnswer
	request := testAlertsRequest{AlertName: alertName}
	slowClient := *client
	slowHTTPClient := *client.httpClient
	slowHTTPClient.Timeout = testAlertsTimeout
	slowClient.httpClient = &slowHTTPClient
	err := slowClient.requestWithBody(http.MethodPost, "/v1/alerts/test", request, &answer)
	return answer, err
}

// stop requests that the daemon stop (POST /v1/stop). The daemon sends its
// answer before it stops. Its socket is removed after it has stopped.
func (client *daemonClient) stop() error {
	var answer struct{}
	return client.request(http.MethodPost, "/v1/stop", &answer)
}

// request sends a request without a body to the daemon and decodes its JSON
// answer into answer. The error is a *daemonRefusal if the HTTP status of
// the answer is 300 or higher.
func (client *daemonClient) request(method string, path string, answer any) error {
	return client.requestWithBody(method, path, nil, answer)
}

// requestWithBody sends a request whose body is requestDocument as JSON to
// the daemon, or without a body when requestDocument is nil. It decodes the
// JSON answer into answer. The error is a *daemonRefusal if the HTTP status
// of the answer is 300 or higher.
func (client *daemonClient) requestWithBody(method string, path string, requestDocument any, answer any) error {
	_, err := os.Stat(client.socketPath)
	if err != nil {
		return fmt.Errorf("the daemon socket %s does not exist (start the daemon with `retro start`)", client.socketPath)
	}
	var requestBody io.Reader
	if requestDocument != nil {
		encodedBody, err := json.Marshal(requestDocument)
		if err != nil {
			return fmt.Errorf("cannot encode the request %s %s: %w", method, path, err)
		}
		requestBody = bytes.NewReader(encodedBody)
	}
	httpRequest, err := http.NewRequest(method, "http://retrospectrumd"+path, requestBody)
	if err != nil {
		return fmt.Errorf("cannot create the request %s %s: %w", method, path, err)
	}
	if requestDocument != nil {
		httpRequest.Header.Set("Content-Type", "application/json")
	}
	response, err := client.httpClient.Do(httpRequest)
	if err != nil {
		return fmt.Errorf("the daemon does not answer on %s: %v", client.socketPath, err)
	}
	// An error from Close is not important, because the body is only read.
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		return fmt.Errorf("the daemon's answer (%s) is incomplete: %w", response.Status, err)
	}
	if !json.Valid(body) {
		return fmt.Errorf("the daemon answered %s with a body that is not JSON: %.200s", response.Status, body)
	}
	if response.StatusCode >= 300 {
		return newDaemonRefusal(response.Status, body)
	}
	err = json.Unmarshal(body, answer)
	if err != nil {
		return fmt.Errorf("the daemon answered %s with JSON that retro cannot decode (%v): %.200s", response.Status, err, body)
	}
	return nil
}

// newDaemonRefusal reads the reason for a refusal from the daemon's answer.
func newDaemonRefusal(httpStatus string, body []byte) *daemonRefusal {
	var answer errorAnswer
	// The error from Unmarshal is ignored because answers without a
	// readable reason are refusals as well, with an empty reason.
	_ = json.Unmarshal(body, &answer)
	return &daemonRefusal{
		httpStatus:   httpStatus,
		errorMessage: answer.ErrorMessage,
	}
}

// daemonStatus is the daemon's answer to GET /v1/status.
type daemonStatus struct {
	DaemonVersion string `json:"daemon_version"` // the version of retrospectrumd, empty for daemons older than 0.9.0
	// WorkerVersion is the version of the retro program that the daemon
	// runs as its worker. It is the version of the retro program that
	// started the daemon, and it is empty for daemons older than 0.9.0.
	WorkerVersion        string               `json:"worker_version"`
	DaemonProcessID      int                  `json:"daemon_process_id"`
	StartedAtUnixSeconds int64                `json:"started_at_unix_seconds"`
	ConfigurationPath    string               `json:"configuration_path"`
	MetricsAddress       *string              `json:"metrics_address"` // nil unless retro start was given --metrics-address
	MeasuredTargetCount  int                  `json:"measured_target_count"`
	Probes               []daemonProbeStatus  `json:"probes"`
	Targets              []daemonTargetStatus `json:"targets"`
	LastWake             *daemonWake          `json:"last_wake"` // nil until the computer has slept while the daemon was running
}

// daemonProbeStatus is one probe in the daemon's status.
type daemonProbeStatus struct {
	ProbeName            string           `json:"probe_name"`
	ProbeType            string           `json:"probe_type"`
	StepSeconds          int              `json:"step_seconds"`
	PingsPerRound        int              `json:"pings_per_round"`
	NextRoundUnixSeconds int64            `json:"next_round_unix_seconds"`
	RoundInProgress      bool             `json:"round_in_progress"`
	RoundsCompleted      int              `json:"rounds_completed"`
	LastRound            *daemonLastRound `json:"last_round"` // nil before the probe's first round
}

// daemonLastRound is the result of the last round of a probe.
type daemonLastRound struct {
	StartedAtUnixSeconds int64   `json:"started_at_unix_seconds"`
	Succeeded            bool    `json:"succeeded"`
	ErrorMessage         *string `json:"error_message"` // nil when the round succeeded
}

// daemonTargetStatus is one target in the daemon's status. The fields of
// the last round are nil until the first round of the target.
type daemonTargetStatus struct {
	TargetIdentifier                string   `json:"target_identifier"`
	ProbeName                       string   `json:"probe_name"`
	LastRoundUnixSeconds            *int64   `json:"last_round_unix_seconds"`
	MedianRoundTripTimeMilliseconds *float64 `json:"median_round_trip_time_milliseconds"`
	PacketLossPercent               *float64 `json:"packet_loss_percent"`
	ErrorMessage                    *string  `json:"error_message"`
	ActiveAlertNames                []string `json:"active_alert_names"`
	// ActiveAlerts contains the same alerts as ActiveAlertNames, together
	// with the time at which they were raised. Daemons older than 0.9.0
	// omit it.
	ActiveAlerts []daemonActiveAlert `json:"active_alerts"`
}

// daemonActiveAlert is an active alert of a target. The time is nil when
// the daemon does not know when the alert was raised.
type daemonActiveAlert struct {
	AlertName           string `json:"alert_name"`
	RaisedAtUnixSeconds *int64 `json:"raised_at_unix_seconds"`
}

// daemonWake is the last time the computer woke while the daemon was
// running, and how long it had slept before.
type daemonWake struct {
	WokeAtUnixSeconds int64 `json:"woke_at_unix_seconds"`
	SleptSeconds      int64 `json:"slept_seconds"`
}

// reloadAnswer is the daemon's answer to POST /v1/reload when it has
// reloaded its configuration.
type reloadAnswer struct {
	ConfigurationPath   string   `json:"configuration_path"`
	MeasuredTargetCount int      `json:"measured_target_count"`
	ProbeCount          int      `json:"probe_count"`
	Warnings            []string `json:"warnings"`
	// The targets that the reload added and removed. Daemons older than
	// 0.9.0 omit them.
	AddedTargetIdentifiers   []string `json:"added_target_identifiers"`
	RemovedTargetIdentifiers []string `json:"removed_target_identifiers"`
}

// errorAnswer is the body of the daemon's refusals.
type errorAnswer struct {
	ErrorMessage string `json:"error_message"`
}

// testAlertsRequest is the body of POST /v1/alerts/test. The daemon sends
// test messages for all alerts when AlertName is empty.
type testAlertsRequest struct {
	AlertName string `json:"alert_name,omitempty"`
}

// testAlertsAnswer is the daemon's answer to POST /v1/alerts/test.
type testAlertsAnswer struct {
	Deliveries []testDelivery `json:"deliveries"`
}

// testDelivery is the result of one test message to one recipient.
type testDelivery struct {
	AlertName            string  `json:"alert_name"`
	TargetIdentifier     string  `json:"target_identifier"`
	Recipient            string  `json:"recipient"`
	RecipientKind        string  `json:"recipient_kind"`
	Succeeded            bool    `json:"succeeded"`
	ErrorMessage         *string `json:"error_message"` // nil when the delivery succeeded
	DurationMilliseconds int64   `json:"duration_milliseconds"`
}
