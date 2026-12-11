#!/usr/bin/env bash
# This script tests bin/retro end to end, together with the retrospectrumd
# release that `make` links at lib/retrospectrum/retrospectrumd. The first
# argument can be the path of another retro binary, such as the one in an
# extracted release archive. The script runs the retro commands from config
# init to stop in a temporary home directory and checks their output.
# Meanwhile, the daemon measures ICMP round trips to 127.0.0.1 and to a host
# that does not exist.
set -euo pipefail

retro="$(cd "$(dirname "${1:-bin/retro}")" && pwd)/$(basename "${1:-bin/retro}")"
home="$(mktemp -d)"
state="$(mktemp -d /tmp/retro-e2e.XXXXXX)" # Unix socket paths have a short length limit
export HOME="$home" XDG_STATE_HOME="$state" NO_COLOR=1
unset XDG_CONFIG_HOME XDG_DATA_HOME RETROSPECTRUM_CONFIG RETROSPECTRUMD RETROSPECTRUM_NOTIFIER

pass=0
step() { printf '%-60s' "$1"; }
ok() { echo "ok"; pass=$((pass + 1)); }
fail() {
  echo "FAILED: $1"
  echo "--- daemon log:"; cat "$state/retrospectrum/retrospectrumd.log" 2>/dev/null || true
  exit 1
}
# output_contains PATTERN COMMAND... succeeds when COMMAND succeeds and a
# line of its output matches PATTERN. The function reads the whole output
# first. A pipe to grep -q could kill COMMAND with SIGPIPE after grep has
# found the line. pipefail would count that as a failure.
output_contains() {
  local pattern=$1
  shift
  local output
  output=$("$@") || return 1
  grep -q -- "$pattern" <<<"$output"
}
cleanup() {
  "$retro" stop >/dev/null 2>&1 || true
  rm -rf "$home" "$state"
}
trap cleanup EXIT

# metrics_port is the first port from 19375 upward on which nothing listens.
# The daemon serves GET /metrics on it after the restart with
# --metrics-address below. The test connects through bash's /dev/tcp,
# because curl is not installed on all systems where the test runs. Such a
# connection fails when nothing listens on the port, which the loop below
# uses to find a free port.
metrics_port=19375
while (exec 3<>"/dev/tcp/127.0.0.1/$metrics_port") 2>/dev/null; do
  metrics_port=$((metrics_port + 1))
done
# metrics_request REQUEST_LINE prints the response to a request without a
# body, such as "GET /metrics", on metrics_port.
metrics_request() {
  exec 3<>"/dev/tcp/127.0.0.1/$metrics_port"
  printf '%s HTTP/1.1\r\nHost: 127.0.0.1\r\n\r\n' "$1" >&3
  cat <&3
  exec 3<&-
}

if ! "$retro" ping --count 1 127.0.0.1 >/dev/null 2>&1; then
  echo "skipped: ICMP to 127.0.0.1 does not work for this user here (see: $retro doctor)"
  exit 0
fi

hook="$home/alert-hook"
# The hook writes one line per alert, with a vertical bar after each of its
# arguments. It writes each line with a single write, because two alert
# programs can run at the same time.
printf '#!/bin/sh\nline=$(printf "%%s|" "$@")\necho "$line" >> "%s/alerts.txt"\n' "$home" > "$hook"
chmod +x "$hook"

step "config init writes a starter configuration"
"$retro" config init >/dev/null || fail "config init"
ok

config="$home/.config/retrospectrum/config"
cat > "$config" <<CONFIG
*** Database ***
step = 2
pings = 2

*** Probes ***
+ ICMP
hostinterval = 0.2
timeout = 0.5

*** Alerts ***
to = |$hook
+ unreachable
type = loss
pattern = >50%
+ down
type = loss
pattern = >50%
edgetrigger = yes

*** Targets ***
probe = ICMP
alerts = unreachable,down
+ Local
++ Loopback
host = 127.0.0.1
++ Nowhere
host = no-such-host.invalid
CONFIG

step "config check accepts it"
output_contains "is valid. It contains" "$retro" config check || fail "config check"
ok

step "start launches retrospectrumd"
output_contains "retrospectrumd is running" "$retro" start || fail "start"
ok

step "start refuses a second daemon"
if "$retro" start 2>/dev/null; then fail "second start succeeded"; fi
ok

step "rounds are measured and shown by status"
for _ in $(seq 1 40); do
  if output_contains '"last_round_unix_seconds": [0-9]' "$retro" status --json; then break; fi
  sleep 0.5
done
output_contains "Local.Loopback" "$retro" status || fail "status"
output_contains '"last_round_unix_seconds": [0-9]' "$retro" status --json || fail "no round in 20 s"
ok

step "the daemon reports the version of its worker"
status_json=$("$retro" status --json)
daemon_version=$(sed -n 's/.*"daemon_version": "\([^"]*\)".*/\1/p' <<<"$status_json")
worker_version=$(sed -n 's/.*"worker_version": "\([^"]*\)".*/\1/p' <<<"$status_json")
[[ -n $daemon_version && $daemon_version == "$worker_version" ]] ||
  fail "the daemon is version '$daemon_version', but its worker is version '$worker_version'"
ok

step "the alert program runs for the host that does not exist"
unreachable='^unreachable|Local\.Nowhere|loss: 100%|'
for _ in $(seq 1 40); do grep -q "$unreachable" "$home/alerts.txt" 2>/dev/null && break; sleep 0.5; done
grep -q "$unreachable" "$home/alerts.txt" || fail "alert program: $(cat "$home/alerts.txt" 2>/dev/null)"
ok

step "the edge-triggered alert is raised once"
nowhere_raised='^down|Local\.Nowhere|.*|no-such-host\.invalid|1|$'
for _ in $(seq 1 40); do grep -q "$nowhere_raised" "$home/alerts.txt" && break; sleep 0.5; done
[[ $(grep -c "$nowhere_raised" "$home/alerts.txt") == 1 ]] ||
  fail "raised alerts: $(grep "^down|" "$home/alerts.txt")"
ok

step "the state directory is private and keeps the active alert"
[[ $(ls -ld "$state/retrospectrum" | cut -c1-10) == drwx------ ]] || fail "$(ls -ld "$state/retrospectrum")"
for _ in $(seq 1 20); do
  grep -Eq '"alert_name": ?"down"' "$state/retrospectrum/alerts.json" 2>/dev/null && break
  sleep 0.5
done
grep -Eq '"alert_name": ?"down"' "$state/retrospectrum/alerts.json" || fail "alerts.json: $(cat "$state/retrospectrum/alerts.json")"
ok

step "events lists the start and the alert"
output_contains "daemon_started" "$retro" events || fail "events: daemon_started"
output_contains "alert_matched" "$retro" events || fail "events: alert_matched"
ok

step "show draws the measured target"
sleep 3
output_contains "Local.Loopback" "$retro" show Loopback --last 10m --width 40 || fail "show"
ok

step "report has data for the loopback"
output_contains '"rounds_with_data": [1-9]' "$retro" report --last 10m --json || fail "report"
ok

step "reload takes a changed configuration"
printf '++ Again\nhost = 127.0.0.1\n' >> "$config"
output_contains "3 targets" "$retro" reload || fail "reload"
ok

step "the active alert is not raised again after a restart"
"$retro" stop >/dev/null || fail "stop before the restart"
"$retro" start --metrics-address "127.0.0.1:$metrics_port" >"$home/start.out" || fail "start after the stop"
started=$(date +%s)
for _ in $(seq 1 40); do
  round=$("$retro" status --json | sed -n 's/.*"last_round_unix_seconds": \([0-9]*\).*/\1/p' | sort -n | tail -1)
  [[ -n "$round" && "$round" -gt $((started + 4)) ]] && break
  sleep 0.5
done
[[ -n "$round" && "$round" -gt $((started + 4)) ]] || fail "no rounds after the restart"
[[ $(grep -c "$nowhere_raised" "$home/alerts.txt") == 1 ]] || fail "raised again: $(grep "^down|" "$home/alerts.txt")"
if output_contains "alert_state_not_restored" "$retro" events; then fail "the alert state was not restored"; fi
ok

step "the metrics address serves GET /metrics and nothing else"
grep -q "It also serves GET /metrics on 127.0.0.1:$metrics_port\." "$home/start.out" || fail "start: $(cat "$home/start.out")"
output_contains "It also serves GET /metrics on 127.0.0.1:$metrics_port\." "$retro" status || fail "status"
metrics=$(metrics_request "GET /metrics") || fail "GET /metrics on port $metrics_port"
grep -q '^retrospectrum_packet_loss_ratio{target="Local.Nowhere"} 1.0' <<<"$metrics" || fail "metrics: $metrics"
refusal=$(metrics_request "POST /v1/stop") || fail "POST /v1/stop on port $metrics_port"
grep -q "^HTTP/1.1 404 Not Found" <<<"$refusal" || fail "POST /v1/stop: $refusal"
"$retro" status >/dev/null || fail "the daemon stopped after a POST /v1/stop on the metrics address"
ok

step "stop stops it and removes the socket"
output_contains "retrospectrumd stopped" "$retro" stop || fail "stop"
[[ ! -e "$state/retrospectrum/retrospectrumd.sock" ]] || fail "socket left behind"
if "$retro" status >/dev/null 2>&1; then fail "status after stop"; fi
ok

step "start --foreground --daemon-log writes only to the log"
log="$state/retrospectrum/retrospectrumd.log"
rm -f "$log"
"$retro" start --foreground --daemon-log </dev/null >"$home/foreground.out" 2>&1 &
foreground=$!
for _ in $(seq 1 40); do "$retro" status >/dev/null 2>&1 && break; sleep 0.5; done
"$retro" status >/dev/null 2>&1 || fail "no daemon in the foreground: $(cat "$home/foreground.out")"
[[ -s "$log" ]] || fail "nothing in $log"
[[ ! -s "$home/foreground.out" ]] || fail "output outside the log: $(cat "$home/foreground.out")"
"$retro" stop >/dev/null || fail "stop of the foreground daemon"
wait "$foreground" || fail "the foreground start exited with $?"
ok

echo "end to end: $pass checks passed"
