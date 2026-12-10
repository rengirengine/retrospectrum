#!/bin/sh
# This script signs all programs in the directory of the first argument.
# This directory is the staging directory of package.sh. Notarization
# requires each Mach-O file to be signed with a Developer ID, the hardened
# runtime and a secure timestamp. Otherwise, Gatekeeper blocks the daemon's
# Erlang runtime when the archive was downloaded with a browser.
#
# SIGNING_IDENTITY contains the signing identity, for example
# "Developer ID Application: Name (TEAMID)". The programs are signed ad hoc
# when it is not set. The ad hoc signature also uses the hardened runtime,
# so that a local `make release` tests the entitlements of the Erlang
# runtime as well.
set -eu
staging=$1
identity=${SIGNING_IDENTITY:--}
entitlements="$(cd "$(dirname "$0")" && pwd)/beam.entitlements"

# Secure timestamps require a real identity and Apple's timestamp server.
timestamp=--timestamp
if [ "$identity" = - ]; then
  timestamp=--timestamp=none
fi

sign() {
  codesign --force --options runtime "$timestamp" --sign "$identity" "$@"
}

# This loop skips the programs inside the notifier app, because the app is
# signed as a whole below.
find "$staging" -type f ! -path '*.app/*' | while read -r file; do
  if ! file -b "$file" | grep -q '^Mach-O'; then
    continue
  fi
  case $file in
  */beam.smp) sign --entitlements "$entitlements" "$file" ;;
  *) sign "$file" ;;
  esac
done

for app in "$staging"/lib/retrospectrum/*.app; do
  if [ -d "$app" ]; then
    sign "$app"
  fi
done

find "$staging" -type f ! -path '*.app/*' | while read -r file; do
  if file -b "$file" | grep -q '^Mach-O'; then
    codesign --verify --strict "$file"
  fi
done
echo "signed all programs in $staging as $identity"
