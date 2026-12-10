#!/usr/bin/env bash
# This script runs each Go fuzz target for FUZZTIME (10s by default). The
# minimization of a failing input is limited to 10 seconds as well, so that
# bugs are reported without a long delay.
set -euo pipefail
fuzztime="${FUZZTIME:-10s}"
cd "$(dirname "$0")/../go"
# The lists are assigned to variables first, because set -e ignores a
# failing command substitution in the list of a for loop. A package that
# does not compile then stops the script.
packages=$(go list ./...)
for package in $packages; do
  tests=$(go test -list '^Fuzz' "$package")
  for target in $(grep '^Fuzz' <<<"$tests" || true); do
    echo "== $package $target ($fuzztime)"
    go test -run '^$' -fuzz "^${target}\$" -fuzztime "$fuzztime" -fuzzminimizetime 10s "$package"
  done
done
