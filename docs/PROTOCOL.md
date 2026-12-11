# The worker protocol

`retro worker` serves this protocol on its standard input and output.
retrospectrumd starts it as an Erlang port. Other programs can use the
protocol as well to control retrospectrum.

The protocol does not have a version number, because `make install`
always installs the daemon together with the retro program that it runs
as its worker.

## Framing

Each message consists of a 4-byte big-endian length field, followed by
that many bytes of UTF-8 JSON. Requests are at most 64 MiB long. The
worker exits after a longer request, because it cannot read the stream
past it. Responses use the same length field.

The Go worker answers the requests that are still running when standard
input is closed. Then it exits.

## Requests and responses

Each request contains an operation and its arguments. For example, a
client can ask a new worker which version it is running. The examples
below show the JSON payloads after removing their length fields.

```json
{"request_id": 7, "operation": "worker.describe", "arguments": {}}
```

A worker built as version 0.9.0 on an arm64 Mac returns this response.

```json
{"request_id": 7, "succeeded": true, "result": {"worker_version": "0.9.0", "operating_system": "darwin", "architecture": "arm64"}}
```

`request_id` is an unsigned integer of your choice. You can send requests
concurrently and match the responses by their `request_id`. Wait for a
successful `configuration.load` response before asking the worker to
measure a round. A request for a round before then receives an error.

```json
{"request_id": 8, "operation": "probe.run_round", "arguments": {"probe_name": "ICMP"}}
```

```json
{"request_id": 8, "succeeded": false, "error": {"kind": "configuration_not_loaded", "message": "the worker has not loaded a configuration yet (send configuration.load first)"}}
```

The `kind` field of an error takes one of these values.

| kind                       | meaning                                                  |
|----------------------------|----------------------------------------------------------|
| `malformed_request`        | not JSON, or not a request object                        |
| `unknown_operation`        | the operation does not exist                             |
| `invalid_arguments`        | unknown or missing arguments, or names that do not exist |
| `configuration_not_loaded` | send `configuration.load` first                          |
| `configuration_invalid`    | the configuration contains errors                        |
| `round_failed`             | the probe cannot measure the round                       |
| `internal_error`           | a bug                                                    |

Even unknown fields in `arguments` cause an `invalid_arguments` error.

## Operations

Operations are named after their area and their action, such as
`storage.record_round`. Unknown values are `null` in all results, never 0
or NaN, except for two fields of `storage.record_round`.

### `worker.describe`

This operation does not take arguments. The result contains
`worker_version`, `operating_system` and `architecture`. The daemon writes
them into its `daemon_started` event.

### `configuration.load`

The arguments are `configuration_path` and `default_data_directory`. The
worker uses `default_data_directory` when `datadir` is not set in the
configuration. It loads the configuration for the operations below. The
worker continues to use the configuration that it loaded before if the
file contains errors.

The result contains `configuration_path` and `warnings`, as well as the
loaded probes, targets, alerts and mail settings.

* Each element of `probes` has `probe_name`, `probe_type`, `step_seconds`,
  `pings_per_round`, `offset` (a percentage of the step from "0%" to
  "100%", such as "50%", or "random"), `target_identifiers` and
  `measured_before`. `measured_before` is true when the data file of at
  least one of the targets exists. The daemon starts the first round of a
  probe immediately, instead of at the offset, when its targets have never
  been measured.
* Each element of `targets` has `target_identifier` (such as
  "Internet.Cloudflare"), `host`, `probe_name`, `alert_names` and
  `additional_recipients`. The additional recipients come from
  `alertee`.
* Each element of `alerts` has `alert_name`, `alert_type` ("loss" or
  "rtt"), `pattern`, `pattern_explanation` (in plain English),
  `history_rounds_needed`, `recipient_list`, `edge_triggered` and
  `comment`.
* `mail` has `sender` and `sendmail_program`.

Each recipient has three fields. For example, an email recipient is
represented as follows.

```json
{"recipient_kind": "email", "email_address": "oncall@example.org", "program_path": ""}
```

A `program` recipient has a `program_path` and an empty `email_address`.
A `desktop_notification` recipient has an empty string in both fields.

### `probe.run_round`

The only argument is `probe_name`. The worker measures one round for all
targets of the probe without storing it. The result contains
`probe_name`, `probe_type`, `round_started_at_unix_seconds`,
`round_finished_at_unix_seconds`, `notes` and `targets`. The notes
contain details such as the kind of ICMP socket that was used. Each
element of `targets` has `target_identifier`, `probed_address`,
`pings_sent`, `pings_lost`, `packet_loss_percent`,
`median_round_trip_time_milliseconds`, `round_trip_times_seconds` and
`error_message`. The round-trip times are in the order in which the pings
were sent, with `null` for lost pings.

### `storage.record_round`

The arguments are `probe_name`, `timestamp_unix_seconds` (the time at
which the round started) and `targets`, a list of objects with
`target_identifier` and `round_trip_times_seconds`. The worker stores the
round in the data file of each target. It creates the file at the target's
first round. The result contains `timestamp_unix_seconds` and `targets`.
Each element of `targets` has `target_identifier`, `data_file_path`,
`created_new_file`, `stored`, `pings_lost`, `packet_loss_percent`,
`median_round_trip_time_milliseconds` and `error_message`. `pings_lost`
and `packet_loss_percent` are 0 when the target does not belong to the
probe, or when its data file cannot be created or read or does not fit
the step or the pings per round of the probe. `stored` is false in these
cases. It is also false when the round cannot be written to the file.
`pings_lost`, `packet_loss_percent` and
`median_round_trip_time_milliseconds` then describe the round.
`error_message` contains the reason.

### `alerts.evaluate`

The only argument is `evaluations`, a list of objects with `alert_name`,
`values`, `complete_since_start` and `earlier_rounds_unknown`. `values`
contains the recent rounds, oldest first. The values of loss alerts are
packet loss in percent. The values of rtt alerts are medians in
milliseconds. Unknown values are `null`. `complete_since_start` is true
when `values` contains every round since the start of measuring, as
`==S` requires. `earlier_rounds_unknown` is true when rounds before the
oldest one in `values` were measured but are no longer known, as after a
gap in measuring. The field is false when it is omitted.

The result contains `evaluations` in the order of the request, each with
`alert_name`, `pattern_matches` and
`pattern_could_match_with_earlier_rounds`. The latter is true when the
pattern matches. It is also true when `earlier_rounds_unknown` is true and
the pattern would match for some values of the unknown rounds. The
daemon then does not clear an active alert (see
[DESIGN.md](DESIGN.md#alert-state)).

[Documentation](README.md)
