#!/usr/bin/env bash
# This script captures the output of the command line for a golden
# comparison.
#
#   tests/golden/capture.sh BINARY OUTPUT_DIRECTORY
#
# The script runs deterministic retro commands with BINARY and writes one
# file per command to OUTPUT_DIRECTORY. Each file contains the command's
# standard output, a "--- stderr" line, its standard error and a
# "--- exit N" line. The files are numbered in the order in which the
# commands run. Their names contain the command line. To compare two builds,
# compare their output directories with `diff -r`. When a change does not
# alter anything that users see, the directories are identical.
#
# The binary runs as /tmp/retrospectrum-golden/bin/retro in the directory
# /tmp/retrospectrum-golden, with HOME=/tmp/retrospectrum-golden/home,
# TZ=UTC, NO_COLOR=1, COLUMNS=100 and PATH=/usr/bin:/bin:/usr/sbin:/sbin.
# These settings are fixed because the outputs contain paths, times and
# wrapped text, as well as whether fping is installed. The script removes
# the XDG_* and RETROSPECTRUM* variables of the calling shell from the
# environment.
#
# record_rounds.exs stores the measurements, a fixed history, through the
# worker protocol. The commands that read them use the fixed window
# --since 1764950400 --until 1764964800, which contains that history.
#
# The script captures only commands whose output is the same in each run.

set -euo pipefail

if [ "$#" -ne 2 ]; then
  echo "usage: tests/golden/capture.sh BINARY OUTPUT_DIRECTORY" >&2
  exit 2
fi

binary=$1
output_directory=$2
script_directory=$(cd "$(dirname "$0")" && pwd)
repository_directory=$(cd "$script_directory/../.." && pwd)
# record_rounds.exs runs with the caller's PATH, because elixir must find erl.
caller_path=$PATH
elixir=$(command -v elixir) || {
  echo "capture.sh: storing the known history requires elixir (tests/golden/record_rounds.exs)" >&2
  exit 2
}
root=/tmp/retrospectrum-golden
retro=$root/bin/retro
window=(--since 1764950400 --until 1764964800)

# To avoid deleting other files, the script stops when the directory
# contains files that it did not write. Otherwise, it deletes only its own
# numbered files.
mkdir -p "$output_directory"
output_directory=$(cd "$output_directory" && pwd)
if [ -n "$(find "$output_directory" -mindepth 1 ! -name '[0-9][0-9][0-9]-*' -print -quit)" ]; then
  echo "capture.sh: $output_directory contains files that this script did not write (use an empty or new directory)" >&2
  exit 2
fi
find "$output_directory" -mindepth 1 -name '[0-9][0-9][0-9]-*' -delete

rm -rf "$root"
mkdir -p "$root/bin" "$root/home" "$root/tests/fixtures"
cp "$binary" "$retro"
cp "$repository_directory/tests/fixtures/smokeping-config.dist" "$root/tests/fixtures/"

for variable in $(compgen -e); do
  case "$variable" in
    XDG_* | RETROSPECTRUM*) unset "$variable" ;;
  esac
done
export HOME=$root/home
export TZ=UTC
export NO_COLOR=1
export COLUMNS=100
export PATH=/usr/bin:/bin:/usr/sbin:/sbin
cd "$root"

command_count=0
output_file=

# start_output_file ARGUMENTS... sets output_file to the next numbered
# file, with the command line in its name.
start_output_file() {
  command_count=$((command_count + 1))
  local slug
  slug=$(printf '%s ' "$@" | tr -c 'A-Za-z0-9.=-' '_' | sed -e 's/__*/_/g' -e 's/^_//' -e 's/_$//' | cut -c 1-60)
  output_file=$(printf '%s/%03d-%s' "$output_directory" "$command_count" "${slug:-no-arguments}")
}

# finish_output_file EXIT_STATUS writes the captured standard output,
# standard error and EXIT_STATUS into output_file.
finish_output_file() {
  local exit_status=$1
  {
    cat "$root/stdout"
    echo "--- stderr"
    cat "$root/stderr"
    echo "--- exit $exit_status"
  } >"$output_file"
  rm "$root/stdout" "$root/stderr"
}

# capture ARGUMENTS... runs retro with ARGUMENTS and records its output in
# the next numbered file.
capture() {
  start_output_file "$@"
  local exit_status=0
  "$retro" "$@" </dev/null >"$root/stdout" 2>"$root/stderr" || exit_status=$?
  finish_output_file "$exit_status"
}

# capture_with_standard_output_in FILE ARGUMENTS... runs retro with
# ARGUMENTS and writes its standard output to FILE instead.
capture_with_standard_output_in() {
  local destination=$1
  shift
  start_output_file "$@" ">" "$destination"
  local exit_status=0
  "$retro" "$@" </dev/null >"$destination" 2>"$root/stderr" || exit_status=$?
  : >"$root/stdout"
  finish_output_file "$exit_status"
}

# capture_file FILE records FILE's content.
capture_file() {
  start_output_file cat "$1"
  local exit_status=0
  cat "$1" >"$root/stdout" 2>"$root/stderr" || exit_status=$?
  finish_output_file "$exit_status"
}

# ---- help and usage
capture
capture help
for command_name in ping show report export config alerts probes start stop reload status events \
  doctor dump import-rrdtool worker version help; do
  capture help "$command_name"
done
capture confg
capture version

# ---- configuration
capture config
capture config nope
capture config init
capture config paths
capture config check
capture config check --strict
capture config explain
capture config explain Cloudflare
capture config explain Nope
capture config check --config tests/fixtures/smokeping-config.dist
capture config explain --config tests/fixtures/smokeping-config.dist

# ---- probe types
capture probes
capture probes tcpping
capture probes ICMP
capture probes FPing
capture probes DNS
capture probes Curl
capture probes Nope

# ---- alerts
capture alerts
capture alerts list
capture alerts explain packetloss
capture alerts explain '>0%,*12*,>0%'
capture alerts explain --type rtt '<10,<10,>100'
capture alerts explain '==S,>10%'
capture alerts explain '>x%'
capture alerts test --pattern '>0%,*2*,>0%' --history '0,5,U,0,20'
capture alerts test --pattern '>0%,*2*,>0%' --history '0,5,U,0,20' --complete-since-start
capture alerts test --pattern '>0%' --history 'a'

# ---- a known history of measurements, followed by the commands that read it
PATH=$caller_path "$elixir" "$script_directory/record_rounds.exs" "$retro" \
  "$HOME/.config/retrospectrum/config" "$HOME/.local/share/retrospectrum"

capture show Cloudflare "${window[@]}"
capture show Cloudflare "${window[@]}" --color always
capture show Cloudflare "${window[@]}" --width 40 --height 6
capture show Internet
capture show Nope
capture show Quad9
capture show

for sort_order in worst name median loss jitter nope; do
  capture report "${window[@]}" --sort "$sort_order"
done
capture report "${window[@]}" --json

for format in csv json svg; do
  capture export Cloudflare --format "$format" "${window[@]}"
done
capture export Cloudflare --format svg "${window[@]}" --output "$root/chart.svg"
capture_file "$root/chart.svg"
capture export Cloudflare

# ---- rrdtool dumps
capture dump Cloudflare
capture dump --exact Cloudflare
capture_with_standard_output_in "$root/cloudflare.xml" dump Cloudflare
capture import-rrdtool "$root/cloudflare.xml" --target Quad9
capture dump Quad9
capture import-rrdtool "$root/cloudflare.xml" --target Quad9

# ---- the daemon, which is not running here
capture events
capture events --json
capture status
capture stop
capture reload
capture start

# ---- ping, only with command lines that fail before any measurement
capture ping
capture ping --count 0 x
capture ping --probe Nope x
capture ping --set bad x

# ---- worker and doctor
capture worker extra
capture doctor
