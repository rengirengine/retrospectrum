#!/bin/sh
# This script prints the oldest macOS version on which all programs in the
# directory of the first argument run. Each Mach-O file records the oldest
# macOS version that it was built for (minos). The script fails when a
# program requires a newer macOS than the version in the second argument,
# such as 13.0. This failure occurs when Homebrew's Erlang is copied into the
# archive, because Homebrew builds Erlang for the macOS version of the build
# machine.
set -eu
staging=$1
limit=${2:-}

find "$staging" -type f -perm -u+x | while read -r file; do
  minimum=$(xcrun vtool -show-build "$file" 2>/dev/null | awk '$1 == "minos" { print $2; exit }')
  if [ -n "$minimum" ]; then
    echo "$minimum $file"
  fi
done | awk -v limit="$limit" -v staging="$staging" '
  function number(version, parts) {
    split(version, parts, ".")
    return parts[1] * 10000 + parts[2] * 100 + parts[3]
  }
  {
    if (number($1) > number(newest)) newest = $1
    if (limit != "" && number($1) > number(limit)) {
      print substr($0, length($1) + 2) " needs macOS " $1 ", newer than " limit
      too_new = 1
    }
  }
  END {
    if (newest == "") { print staging " does not contain programs"; exit 1 }
    if (too_new) exit 1
    print "the programs in " staging " run on macOS " newest " or newer"
  }'
