# retrospectrumd's local API

retrospectrumd serves HTTP/1.1 on a Unix socket. Its default path is
`~/.local/state/retrospectrum/retrospectrumd.sock`. You can print the
path with `retro config paths`.

The daemon listens on the network only when you start it with a TCP
address for `GET /metrics` (see [GET /metrics](#get-metrics)). The Unix
socket has the mode 0600.

The commands `retro status`, `retro reload`, `retro stop` and
`retro alerts send-test` call this API. Other commands, such as `retro start`
and `retro report`, also read the status when the daemon runs. You can also call it with curl.

```sh
curl --unix-socket ~/.local/state/retrospectrum/retrospectrumd.sock http://retrospectrumd/v1/status
```

Responses are JSON, except for `/metrics`. Error responses contain an
`error_message` with a sentence about the error. The sentence also
contains the solution when possible. The daemon responds with `503` when
it is busy, for example with a reload. It also responds with `503` to
requests in progress while it restarts its processes after an exit of the
worker. New connections fail until the restart is complete. A request with
the wrong method receives `405` and an `Allow` header with the right
method.

## GET /v1/status

The response contains the state of the daemon, its probes and its
targets.

```json
{
  "daemon_process_id": 4242,
  "daemon_version": "0.9.0",
  "worker_version": "0.9.0",
  "started_at_unix_seconds": 1700000000,
  "started_at_iso8601": "2023-11-14T22:13:20Z",
  "configuration_path": "/Users/me/.config/retrospectrum/config",
  "metrics_address": "127.0.0.1:9375",
  "measured_target_count": 2,
  "probes": [
    {"probe_name": "ICMP", "probe_type": "ICMP", "step_seconds": 300, "offset_seconds": 150,
     "pings_per_round": 20, "target_count": 2, "next_round_unix_seconds": 1700002650,
     "round_in_progress": false, "rounds_completed": 7,
     "last_round": {"started_at_unix_seconds": 1700002350, "finished_at_unix_seconds": 1700002370,
                    "succeeded": true, "error_message": null}}
  ],
  "targets": [
    {"target_identifier": "Internet.Cloudflare", "host": "1.1.1.1", "probe_name": "ICMP",
     "last_round_unix_seconds": 1700002370, "last_round_iso8601": "2023-11-14T22:52:50Z",
     "median_round_trip_time_milliseconds": 12.34, "packet_loss_percent": 5,
     "probed_address": "1.1.1.1", "error_message": "", "active_alert_names": ["packetloss"],
     "active_alerts": [{"alert_name": "packetloss", "raised_at_unix_seconds": 1700002370,
                        "raised_at_iso8601": "2023-11-14T22:52:50Z"}]}
  ],
  "last_wake": {"woke_at_unix_seconds": 1700001020, "slept_seconds": 420}
}
```

Targets that have not been measured since the daemon or its worker last
started have `null` in their round fields. Likewise, `last_wake` is `null`
until the computer has slept since then. The probes also count
`rounds_completed` from that time. `metrics_address` is `null` unless the
daemon was started with `--metrics-address`.

`daemon_version` is the version of the running daemon. `worker_version` is
the version of its Go worker. Both remain the versions of the old programs
after an upgrade until the daemon restarts. Only an exit of the worker can
change `worker_version` earlier, because the daemon then starts the worker
again from the same path. Compare `worker_version` with the output of
`retro version` to find a daemon that still runs an old version.

`active_alerts` contains the active alerts of a target, sorted by name,
with the time of the round that raised them. The times are `null` for
alerts that were restored from the state file of an earlier version.
`active_alert_names` contains the same names and remains for older
clients. `started_at_unix_seconds` stays the same when the daemon
restarts its processes after an exit of the worker.

## POST /v1/reload

The daemon rereads the configuration file and restarts the probe runners
with the new configuration. The daemon keeps the alert histories and the
active alerts of the targets that remain in the configuration.

The daemon responds to a successful reload with `200` and a body of this
form.

```json
{"reloaded": true, "configuration_path": ..., "measured_target_count": 3, "probe_count": 1, "warnings": [...],
 "added_target_identifiers": ["Local.Again"], "removed_target_identifiers": []}
```

`added_target_identifiers` and `removed_target_identifiers` compare the
measured targets of the new configuration with those of the previous
one. Both lists are sorted. A reload clears the active alerts that the
new configuration no longer applies to their targets (see
[Events](#events)).

The daemon continues with the previous configuration and responds with
`422` when the new configuration contains errors.

```json
{"error_message": "/Users/me/.config/retrospectrum/config:12: unknown probe \"Nope\" (the daemon continues to measure with the previous configuration)"}
```

## POST /v1/alerts/test

The daemon sends a test notification to each recipient of the alerts
and responds when all deliveries have finished. `retro alerts send-test`
uses this endpoint. The body selects one alert by name. An empty body or
`{}` selects all alerts.

```json
{"alert_name": "packetloss"}
```

The recipients of an alert are its `to` list and the `alertee`
recipients of the targets that use it. Each recipient receives one
notification. The recipients in the `to` list receive the notification
of the first target that uses the alert. The `alertee` recipients of a
target receive the notification of that target. Alerts that are not used
by any target are not tested. The title of a test
notification starts with "Test of", as in "Test of packetloss for
Internet.Cloudflare". Alert programs receive the usual arguments and the
environment variable `RETROSPECTRUM_ALERT_TEST=1`.

The daemon responds with `200` and one entry for each delivery.

```json
{"deliveries": [
  {"alert_name": "packetloss", "target_identifier": "Internet.Cloudflare", "recipient": "notification",
   "recipient_kind": "desktop_notification", "succeeded": true, "error_message": null,
   "duration_milliseconds": 85},
  {"alert_name": "packetloss", "target_identifier": "Internet.Cloudflare", "recipient": "oncall@example.org",
   "recipient_kind": "email", "succeeded": false,
   "error_message": "/usr/sbin/sendmail exited with status 1 (set sendmail in *** General *** to the full path of a program such as msmtp)",
   "duration_milliseconds": 40}
]}
```

`recipient` is written as in the configuration: `notification`, an
email address, or `|` followed by the path of a program.
`recipient_kind` is `desktop_notification`, `email` or `program`. The
list is empty when the targets do not use any alert that has recipients. A delivery fails
when it does not finish within 90 seconds. The daemon runs at most 8
deliveries at a time. Therefore, the response can take several minutes
when many deliveries hang. `retro alerts send-test` waits up to 10
minutes for it.

The daemon responds with `404` when the configuration does not define
the alert, with `422` when the targets do not use it, and with `400` when the
body has another form.

```json
{"error_message": "unknown alert \"packetlos\" (did you mean \"packetloss\"?)"}
```

## POST /v1/stop

The daemon responds with `202` and `{"stopping": true}`. It records a
`daemon_stopped` event and removes its socket before it exits.

## GET /metrics

This endpoint returns the latest round of each target in the text format
of Prometheus. You can use it to keep the history in Prometheus and to
draw it in Grafana. The numbers are those of `/v1/status`, converted to the
base units of Prometheus (seconds and ratios in place of milliseconds and
percent).

```
# HELP retrospectrum_median_round_trip_time_seconds Median round-trip time in the latest round of the target.
# TYPE retrospectrum_median_round_trip_time_seconds gauge
retrospectrum_median_round_trip_time_seconds{target="Internet.Cloudflare"} 0.01234
# HELP retrospectrum_packet_loss_ratio Share of the pings that did not receive a reply in the latest round of the target.
# TYPE retrospectrum_packet_loss_ratio gauge
retrospectrum_packet_loss_ratio{target="Internet.Cloudflare"} 0.05
# HELP retrospectrum_last_round_timestamp_seconds Unix time of the latest round of the target.
# TYPE retrospectrum_last_round_timestamp_seconds gauge
retrospectrum_last_round_timestamp_seconds{target="Internet.Cloudflare"} 1700002370
# HELP retrospectrum_alert_active The value is 1 while the alert of the target is active.
# TYPE retrospectrum_alert_active gauge
retrospectrum_alert_active{target="Internet.Cloudflare",alert="packetloss"} 1
```

Unknown numbers, such as the median of a round in which all pings were
lost, do not have a sample. Targets that have not been measured since the
daemon or its worker last started have only the
`retrospectrum_alert_active` samples of the alerts that the daemon
restored. `retrospectrum_alert_active` has a sample
for each active alert and none for the other alerts.

Prometheus cannot scrape Unix sockets. For this reason, the daemon can
also serve `GET /metrics` on a TCP address. You pass the address to
`retro start`.

```sh
retro start --metrics-address 127.0.0.1:9375
```

The daemon cannot be stopped or reloaded through that address, because
it serves only `GET /metrics` there. Only a Prometheus server on the same
computer can scrape the address 127.0.0.1. Prometheus servers on other
computers can scrape the laptop as well if you deliberately choose
0.0.0.0.

`retro status` prints the address. Reloads do not change the address,
because it is an option of `retro start` and not a setting in the
configuration file. The service of `retro service install` receives the
option from that command (`retro service install --metrics-address
127.0.0.1:9375`). Add the option to the `retro start` command in the
LaunchAgent or the systemd unit of `contrib/` if you use one of them.

Then add one target to the scrape configuration of Prometheus.

```yaml
scrape_configs:
  - job_name: retrospectrum
    static_configs:
      - targets: ["127.0.0.1:9375"]
```

## Events

The daemon appends all events to
`~/.local/state/retrospectrum/events.jsonl`. The daemon renames the file
to `events.jsonl.1` and starts a new file when the file reaches 4 MiB.
`retro events` reads both files, even when the daemon is not running.
Events have the fields `occurred_at_unix_seconds`, `occurred_at_iso8601`,
`event_kind` and `description`. The `event_kind` is one of
`daemon_started`, `daemon_stopped`, `worker_exited`,
`configuration_warning`, `configuration_reloaded`,
`configuration_reload_failed`, `data_file_created`, `alert_raised`,
`alert_cleared`, `alert_matched`, `alert_tested`, `notification_failed`,
`round_failed`, `round_overran`, `rounds_skipped`, `computer_woke`,
`round_not_used_for_alerts`, `alerts_not_evaluated`,
`alert_state_not_restored`, `alert_state_not_saved` and
`events_not_written`.

The descriptions are written for people. They show times in the local
time zone with the offset from UTC, as in `2026-12-09 16:27:39 +03:00`,
and paths in the home directory with `~`. The error messages that a
description quotes from the worker or from a delivery keep full paths. The
other fields keep UTC and full paths.

Some kinds have additional fields.

* `alert_raised`, `alert_cleared` and `alert_matched` have
  `target_identifier`, `alert_name`, `recipients` and `recipient_count`.
  `recipients` contains the recipients as the configuration writes them.
  An `alert_cleared` event with `"reason": "removed_from_configuration"`
  records an active alert that a reload removed from its target. The
  recipients of an edge-triggered alert receive a cleared notification in
  that case. The daemon also records this event when it restores an alert
  that the configuration no longer applies to its target. It does not send
  a notification in that case. The `recipients` of the event are empty.
* `alert_tested` has `alert_name`, `target_identifier`, `recipient`,
  `recipient_kind`, `succeeded` and `error_message`, as in the response
  of `POST /v1/alerts/test`.
* `notification_failed` has `alert_name`, `target_identifier` and
  `recipient`.
* `worker_exited` has `exit_status`. The daemon then restarts the worker
  together with its probes and alerts.
* `daemon_stopped` has `reason`: `stopped` when the daemon exits,
  `worker_exited` or `process_restarted` when the daemon restarts its
  probes, and `internal_error` after an internal error.
* `configuration_reloaded` has the fields of the response of
  `POST /v1/reload`.
* `configuration_warning` records each warning of the configuration at
  the start and at each reload.
