# retrospectrum design

## Explicitness

* Quantities are written with their units, both in time windows such as
  `--last 90m` and in JSON field names such as
  `median_round_trip_time_milliseconds`. Numbers without units are easy
  to misread.
* Resolved settings, paths, socket kinds and errors are printed by the
  commands and returned by the API, so that you do not have to guess what
  the tool does.
* Error messages contain what failed and where. The message also
  contains the fix when it is known. Typos are reported as errors or as
  warnings, usually with a suggestion such as
  `unknown command "confg" (did you mean "config"?)`.

## Responsibilities

* Go is used for the configuration parser, the probes, the measurement
  calculations, the storage, the matching of alert patterns, the charts,
  the reports and the CLI.
* Elixir and OTP are used for the daemon `retrospectrumd`. The daemon
  schedules the rounds, supervises the Go worker, tracks the alert state
  over time, sends notifications, records events and serves the local
  JSON API.
* The daemon never measures anything itself. It starts `retro worker` as
  an Erlang port and sends requests to it. Therefore, all measurements and
  stored numbers are computed by the same Go code as in the CLI.

The [style guide](STYLE.md) contains the rules for writing the code.
Each construct has a single accepted form under these rules, with names
written in full.

## Architecture

```mermaid
flowchart TD
    cli["retro"]
    daemon["retrospectrumd"]
    worker["retro worker"]
    files["Target data files"]
    cli -->|"Local HTTP API"| daemon
    daemon -->|"Worker protocol"| worker
    worker -->|"Record rounds"| files
    cli -->|"Read history"| files
```

See [The local API](API.md) for the requests of the CLI and
[The worker protocol](PROTOCOL.md) for the operations of the worker.

| Source directory | What it contains |
|---|---|
| `go/cmd/retro` | the CLI, which also runs as the worker |
| `go/internal/config` | the SmokePing configuration language, with defaults and the origin of each value |
| `go/internal/probe` | ICMP (native), FPing (external), TCP, DNS and HTTP probes |
| `go/internal/icmp` | echo packets and the ICMP sockets of each operating system |
| `go/internal/measure` | the values stored for a round (rrdupdate_string semantics) |
| `go/internal/rrd` | round-robin database with rrdtool semantics, and rrdtool XML |
| `go/internal/nanstats` | NaN-aware statistics, in which NaN is a lost ping or a gap |
| `go/internal/alertpattern` | alert patterns, matched and explained in plain English |
| `go/internal/chart` | terminal smoke charts and SVG export |
| `go/internal/storage` | the data files of the targets |
| `go/internal/paths` | file locations (XDG) and the reason for each |
| `go/internal/textfmt` | text formatting for the terminal, such as tables and units |
| `go/internal/suggest` | "did you mean ...?" suggestions, identical in all commands |
| `go/internal/jsonnumber` | conversion between NaN in Go and null in JSON |
| `go/internal/worker` | the worker protocol |
| `elixir/` | retrospectrumd (OTP application without Hex dependencies) |

## The first round

The rounds of a probe start at a fixed offset within each step, as in
SmokePing. However, the daemon starts the first round immediately when
none of the probe's targets has a data file. Probes with existing data
files wait for their offset, so that a restart or a reload does not add
a round between the planned ones. The data file
of a target starts at the last step boundary before its first round. For
this reason, the first round is stored in its step under the rules of
rrdtool, wherever it falls in the step.

## Sleep detection

The daemon reads the monotonic clock and the wall clock every 5 seconds.
The monotonic clock of the Erlang runtime is CLOCK_UPTIME_RAW on macOS and
CLOCK_MONOTONIC on Linux. Both clocks stop while the computer sleeps. The
wall clock continues. The daemon records the difference as the length of a
sleep when the wall clock has advanced more than 15 seconds further than
the monotonic clock. Advancing the wall clock by more than 15 seconds
produces the same difference. The daemon records it as a sleep as well.

Erlang runtimes that were built with
`--enable-prefer-elapsed-monotonic-time-during-suspend` use a monotonic
clock that continues to count during a sleep, such as CLOCK_MONOTONIC on
macOS. The runtime also uses such a clock on some BSDs, where
CLOCK_MONOTONIC counts during a sleep. The monotonic clock and the wall
clock then advance by the same amount. However, the next reading is late,
because the daemon cannot run while the computer sleeps. For this reason,
the daemon also records readings that are more than 15 seconds late as
sleeps. The same happens when the daemon was stopped with SIGSTOP, or when
the computer was too busy to run it. These cases are gaps in the
measurements as well. The `daemon_started` event contains the name of the
runtime's monotonic clock.

The daemon records the `computer_woke` event after a sleep. It then
schedules the next round of each probe from the current time. Rounds that
are not used for alerts are recorded as `round_not_used_for_alerts`
events. The daemon empties the alert histories after waking, so that
patterns are never matched against rounds from both sides of the sleep.
Rounds measured in the first 60 s after waking are not used for alerts
either, because the network is often unavailable at that time.

The sleep watch notices a wake only at its next reading, up to 5 seconds
after the wake. A round can start in that time, or it can run while the
computer sleeps. Therefore, each probe runner also compares the two
clocks itself, with the same rule. It compares the readings at the start
of its timer and at the start of the round, and the readings at the
start and the end of the round. A round is not used for alerts when the
computer slept in either interval. A round that is running when the
daemon learns of a wake is not used for alerts either.

The timer of a probe runner can also expire before the sleep watch notices
the wake. The runner then records the rounds that were due during the
sleep as a `rounds_skipped` event.

## The default gateway

`_gateway` is not a DNS name. The probe reads the gateway of the default
route before each round. It reads it from /proc/net/route on Linux, and
from the output of `netstat -r -n -f inet` on macOS and the BSDs. This
command prints the IPv4 routing table with numeric addresses. The probe
selects the route that the kernel uses when there are several
default routes. The Linux kernel uses the route with the lowest metric.
The other systems use the first default route in the output of netstat.

The probe skips default routes without a gateway. VPNs usually add such a
route into their tunnel, in front of the default route of the Wi-Fi
network. Therefore, `_gateway` remains the router of the network that the
computer is connected to. Some VPNs block the traffic to that router. All
pings to the router are lost with such a VPN.

The probe determines only the IPv4 gateway. For this reason,
`retro config check` reports `host = _gateway` with ICMPv6 or FPing6 as an
error. The FPing and Curl probes pass the gateway's address to fping and
to Go's HTTP client in place of the name `_gateway`, because these
programs resolve host names themselves.

## Alert state

The `Alerts` process keeps the active alerts and the recent rounds of each
target that has alerts. The alert patterns are matched against these
rounds. The process writes both to `alerts.json` in the state directory
after each change, together with the time of the newest round per target.
It first writes the file as `alerts.json.new` and then renames it. Thus,
the previous file remains intact if the daemon crashes during the write.

The process restores the saved active alerts when the daemon starts, or
when the supervisor restarts `Alerts` after a crash of the worker. It
restores saved histories only if their newest round is at most two steps
plus 60 seconds old. Older histories start empty, as after a sleep,
because they contain a gap. Each saved alert also has the time of the
round that raised it. GET /v1/status shows this time. The cleared
notification states how long the alert was active. Files of earlier
versions lack it. Their alerts are restored with an unknown time. The
daemon records a damaged file as an `alert_state_not_restored` event. It
records an `alert_state_not_saved` event when the file cannot be written.
The process continues with the alert state in memory in both cases.

The history lacks the rounds from before a gap until it is full again.
Patterns that do not match the short history could still match with the
missing rounds. For example, `>0%,>0%,>0%` does not match a single round
with 5% loss. It would match if the two rounds before it had losses as
well. The worker determines this case too
(`pattern_could_match_with_earlier_rounds` in [PROTOCOL.md](PROTOCOL.md)).
It also tries starting positions of the pattern before the oldest known
round for this purpose. The active alert remains active if the pattern
could match. The pattern cannot match once all pings of a later round
are answered, whatever the earlier rounds were. The daemon then clears
the alert. Alerts that are not active are raised only on an actual
match.

A failed round of a probe starts the histories of its targets over, as a
sleep does. The round does not have values. A pattern such as `>0%,*2*,>0%`
must not match across it, because the rounds around it are not
consecutive. Unknown values would not suffice, because `*2*` matches
unknown values. Moreover, a round of unknown values in the middle of an
outage would clear an edge-triggered alert.

A reload can remove an alert from a target while the alert is active. The
daemon then clears the alert and records an `alert_cleared` event with the
reason `removed_from_configuration`. It also sends the cleared
notification of an edge-triggered alert to the recipients of the previous
configuration. Otherwise, alert programs that track raised alerts would
wait for it indefinitely. A restored alert that the configuration no
longer applies to its target is cleared in the same way. The daemon does
not send a notification in that case, because it does not know the
previous configuration.

## Logs

The daemon keeps an [event log](API.md#events) in the state directory.
The daemon logs the error once when the file cannot be written, for example
because the disk is full. It then counts the events that it could not
write. It writes an `events_not_written` event with that count before the
next event that it can write. A crash of the event log would restart the
whole daemon. All processes started after the event log are restarted as
well under the supervisor's rest_for_one strategy.

`retro start` opens the daemon log in append mode and passes it to the
daemon as its standard output and standard error. The daemon rotates the
log in the way of logrotate's copytruncate option, because it cannot
reopen its standard output under a new name. It copies the log to
`retrospectrumd.log.1` when the log reaches 4 MiB and truncates the
original afterward. The daemon that systemd starts writes its log to the
journal instead.

## Storage semantics

`internal/rrd` is a line-by-line port of the update path of rrdtool 1.4.
The port includes the PDP heartbeat, the rule for more than 50% unknown
data, xff, the consolidation functions AVERAGE, MIN, MAX and LAST, and
the primary and secondary fill-in rows. The rule for unknown data ignores
the interval before the boundary. We compare the port bit by bit with an
independent port in Elixir (tests/rrdref) on amd64 and arm64.

Every product is rounded before it is added, as in rrdtool. The Go
compiler would otherwise fuse the multiplication and the addition into an
FMA instruction on arm64, and on amd64 only when GOAMD64 is v3 or higher.
A Mac and a Linux server would then write different files for the same
measurements. `make cross` fails if the arm64 assembly of `internal/rrd`
contains a fused multiply-add.

Each data file is little-endian and contains two copies of the header,
each with a CRC. The two copies are written alternately. The database
remains readable after a torn write, because such a write can damage only
one copy.

[Documentation](README.md)
