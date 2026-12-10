package worker

// This file contains the types of the results of the operations, in the
// form that the daemon reads. The protocol does not have a version number,
// because `make install` always installs the daemon together with the retro
// program that it runs as its worker. Developers who change one of these
// types must change the decoder of the daemon in
// elixir/lib/retrospectrumd/protocol/ in the same commit.

// WorkerDescription is the result of worker.describe.
type WorkerDescription struct {
	WorkerVersion   string `json:"worker_version"`
	OperatingSystem string `json:"operating_system"`
	Architecture    string `json:"architecture"`
}

// LoadedConfiguration is the result of configuration.load. It contains the
// information required for scheduling rounds and tracking alerts in the
// daemon.
type LoadedConfiguration struct {
	ConfigurationPath string             `json:"configuration_path"`
	Warnings          []string           `json:"warnings"`
	Probes            []LoadedProbe      `json:"probes"`
	Targets           []LoadedTarget     `json:"targets"`
	Alerts            []LoadedAlert      `json:"alerts"`
	Mail              LoadedMailSettings `json:"mail"`
}

// LoadedProbe is a probe of the loaded configuration, with the targets it
// measures.
type LoadedProbe struct {
	ProbeName         string   `json:"probe_name"`
	ProbeType         string   `json:"probe_type"`
	StepSeconds       int      `json:"step_seconds"`
	PingsPerRound     int      `json:"pings_per_round"`
	Offset            string   `json:"offset"`
	TargetIdentifiers []string `json:"target_identifiers"`
	// MeasuredBefore is true when the data file of at least one target of
	// the probe exists. The daemon measures the first round of a probe that
	// was not measured before immediately, instead of at the probe's offset
	// in the step.
	MeasuredBefore bool `json:"measured_before"`
}

// LoadedTarget is a measured target of the loaded configuration.
type LoadedTarget struct {
	TargetIdentifier string   `json:"target_identifier"`
	Host             string   `json:"host"`
	ProbeName        string   `json:"probe_name"`
	AlertNames       []string `json:"alert_names"`
	// AdditionalRecipients are the recipients from the alertee setting of
	// the target. They are notified about the alerts of this target in
	// addition to the recipients of each alert.
	AdditionalRecipients []LoadedRecipient `json:"additional_recipients"`
}

// LoadedRecipient is one recipient of an alert, such as an email address or
// a program that the daemon runs with SmokePing's arguments.
type LoadedRecipient struct {
	// RecipientKind is desktop_notification, email or program.
	RecipientKind string `json:"recipient_kind"`
	// EmailAddress is set for email recipients.
	EmailAddress string `json:"email_address"`
	// ProgramPath is set for program recipients.
	ProgramPath string `json:"program_path"`
}

// LoadedAlert is an alert of the loaded configuration.
type LoadedAlert struct {
	AlertName           string `json:"alert_name"`
	AlertType           string `json:"alert_type"`
	Pattern             string `json:"pattern"`
	PatternExplanation  string `json:"pattern_explanation"`
	HistoryRoundsNeeded int    `json:"history_rounds_needed"`
	// RecipientList contains the parsed recipients of the `to` setting of
	// the alert.
	RecipientList []LoadedRecipient `json:"recipient_list"`
	EdgeTriggered bool              `json:"edge_triggered"`
	Comment       string            `json:"comment"`
}

// LoadedMailSettings are the settings for sending alert email. The daemon
// runs the sendmail program and writes the sender into the From header of
// the message.
type LoadedMailSettings struct {
	Sender          string `json:"sender"`
	SendmailProgram string `json:"sendmail_program"`
}

// RoundOutcome is the result of probe.run_round.
type RoundOutcome struct {
	ProbeName                  string          `json:"probe_name"`
	ProbeType                  string          `json:"probe_type"`
	RoundStartedAtUnixSeconds  float64         `json:"round_started_at_unix_seconds"`
	RoundFinishedAtUnixSeconds float64         `json:"round_finished_at_unix_seconds"`
	Notes                      []string        `json:"notes"`
	Targets                    []TargetOutcome `json:"targets"`
}

// TargetOutcome contains the measurements of one target in a round. Lost
// pings and unknown medians are null.
type TargetOutcome struct {
	TargetIdentifier                string     `json:"target_identifier"`
	ProbedAddress                   string     `json:"probed_address"`
	PingsSent                       int        `json:"pings_sent"`
	PingsLost                       int        `json:"pings_lost"`
	PacketLossPercent               float64    `json:"packet_loss_percent"`
	MedianRoundTripTimeMilliseconds *float64   `json:"median_round_trip_time_milliseconds"`
	RoundTripTimesSeconds           []*float64 `json:"round_trip_times_seconds"`
	ErrorMessage                    string     `json:"error_message"`
}

// RecordOutcome is the result of storage.record_round.
type RecordOutcome struct {
	TimestampUnixSeconds int64           `json:"timestamp_unix_seconds"`
	Targets              []StoredOutcome `json:"targets"`
}

// StoredOutcome is the result of storing the round of one target.
type StoredOutcome struct {
	TargetIdentifier                string   `json:"target_identifier"`
	DataFilePath                    string   `json:"data_file_path"`
	CreatedNewFile                  bool     `json:"created_new_file"`
	Stored                          bool     `json:"stored"`
	PingsLost                       int      `json:"pings_lost"`
	PacketLossPercent               float64  `json:"packet_loss_percent"`
	MedianRoundTripTimeMilliseconds *float64 `json:"median_round_trip_time_milliseconds"`
	ErrorMessage                    string   `json:"error_message"`
}

// AlertEvaluations is the result of alerts.evaluate.
type AlertEvaluations struct {
	Evaluations []AlertEvaluation `json:"evaluations"`
}

// AlertEvaluation is the result for one alert. PatternMatches is true when
// the pattern of the alert matches its history.
// PatternCouldMatchWithEarlierRounds is the result of
// [alertpattern.Pattern.CouldMatchWithEarlierRounds]. It is also true when
// the pattern would match with some values of the unknown rounds before the
// history.
type AlertEvaluation struct {
	AlertName                          string `json:"alert_name"`
	PatternMatches                     bool   `json:"pattern_matches"`
	PatternCouldMatchWithEarlierRounds bool   `json:"pattern_could_match_with_earlier_rounds"`
}
