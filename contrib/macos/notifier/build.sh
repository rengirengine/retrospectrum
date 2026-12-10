#!/bin/sh
# This script builds RetrospectrumNotifier.app in the directory of the first
# argument, for the architectures in ARCHS (by default, the architecture of
# this Mac). The second argument is the version for Info.plist.
#
# The app is signed with SIGNING_IDENTITY. The release workflow sets this
# variable to an identity such as "Developer ID Application: Name (TEAMID)".
# The app is signed ad hoc when the variable is not set. An ad hoc
# signature suffices on the Mac that built the app.
set -eu
out_directory=$1
version=${2:-0.9.0-dev}
source_directory=$(cd "$(dirname "$0")" && pwd)
app="$out_directory/RetrospectrumNotifier.app"
archs=${ARCHS:-$(uname -m)}

rm -rf "$app"
mkdir -p "$app/Contents/MacOS"
sed "s/VERSION/$version/g" "$source_directory/Info.plist" > "$app/Contents/Info.plist"

binaries=""
for arch in $archs; do
  xcrun swiftc -O -target "$arch-apple-macos11.0" -o "$app/Contents/MacOS/retrospectrum-notifier-$arch" \
    "$source_directory/main.swift"
  binaries="$binaries $app/Contents/MacOS/retrospectrum-notifier-$arch"
done
# lipo combines the binaries into one binary. The app runs on Apple silicon
# and on Intel Macs when ARCHS contains arm64 and x86_64.
# shellcheck disable=SC2086
lipo -create -output "$app/Contents/MacOS/retrospectrum-notifier" $binaries
# shellcheck disable=SC2086
rm -f $binaries

if [ -n "${SIGNING_IDENTITY:-}" ]; then
  # The hardened runtime and a timestamp are required for notarization.
  codesign --force --options runtime --timestamp --sign "$SIGNING_IDENTITY" "$app"
else
  codesign --force --sign - "$app"
fi
echo "built $app"
