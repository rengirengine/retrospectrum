#!/bin/sh
# This script packs the output of `make` into
# dist/retrospectrum-VERSION-OS-ARCH.tar.gz. The archive contains a
# directory of the same name with this layout. Users extract it with
# --strip-components 1 into a prefix such as ~/.local or /usr/local.
#
#   bin/retro
#   lib/retrospectrum/retrospectrumd              the daemon, with its own Erlang runtime
#   lib/retrospectrum/RetrospectrumNotifier.app   macOS only
#   share/retrospectrum/                          README, docs and the launchd and systemd files
#
# The archive does not require an installed Erlang, because the daemon's
# release contains the Erlang runtime of the build machine. However, it
# requires the C library of the build machine or a newer one. For this
# reason, the GitLab pipeline builds the Linux archives on Debian 11.
#
# The programs are signed with the hardened runtime on macOS (see
# sign-macos.sh). They are also notarized when NOTARY_KEY_PATH is set (see
# notarize-macos.sh). The script tests the archive after signing, because
# an incorrect signature or entitlement becomes apparent only when a program
# runs. All programs must run on the macOS version in MACOS_MINIMUM, such
# as 13.0, when it is set (see macos-minimum.sh).
set -eu
dist=${1:-dist}
version=${VERSION:-$(git describe --tags --always 2>/dev/null || echo 0.9.0-dev)}
script_directory=$(cd "$(dirname "$0")" && pwd)
# The script reads the platform in Go's notation from the output of retro
# version, for example (darwin/arm64, go1.25.0). uname -m prints different
# names, such as evbarm for arm64 on NetBSD.
platform=$(bin/retro version | sed -n 's|.*(\([a-z0-9]*\)/\([a-z0-9]*\), .*|\1 \2|p')
os=${platform% *}
arch=${platform#* }
if [ -z "$platform" ]; then
  echo "the output of bin/retro version does not contain a platform: $(bin/retro version)"
  exit 1
fi

name="retrospectrum-$version-$os-$arch"
staging="$dist/$name"
mkdir -p "$dist"
rm -rf "$staging" "$staging.tar.gz"
mkdir -p "$staging/bin" "$staging/lib/retrospectrum" "$staging/share/retrospectrum"
cp bin/retro "$staging/bin/retro"
# lib/retrospectrum/retrospectrumd is a symbolic link to the release in
# elixir/_build. The command cp -L copies the release itself into the
# archive.
cp -RL lib/retrospectrum/retrospectrumd "$staging/lib/retrospectrum/retrospectrumd"
if [ -d lib/retrospectrum/RetrospectrumNotifier.app ]; then
  cp -R lib/retrospectrum/RetrospectrumNotifier.app "$staging/lib/retrospectrum/"
fi
cp -R contrib/launchd contrib/systemd README.md docs "$staging/share/retrospectrum/"

if [ "$os" = darwin ]; then
  sh "$script_directory/sign-macos.sh" "$staging"
  sh "$script_directory/macos-minimum.sh" "$staging" "${MACOS_MINIMUM:-}"
fi

# The programs must run from the archive's layout, without an installed
# Erlang or Go.
"$staging/bin/retro" version
otp_release=$(RELEASE_TMP="${TMPDIR:-/tmp}" "$staging/lib/retrospectrum/retrospectrumd/bin/retrospectrumd" \
  eval 'IO.puts(:erlang.system_info(:otp_release))')
echo "the daemon runs on its own Erlang/OTP $otp_release"

if [ "$os" = darwin ] && [ -n "${NOTARY_KEY_PATH:-}" ]; then
  sh "$script_directory/notarize-macos.sh" "$staging"
fi

tar -C "$dist" -czf "$staging.tar.gz" "$name"
echo "packed $staging.tar.gz"
