#!/bin/sh
# This script builds Erlang/OTP from source for the macOS release archives
# and installs the precompiled Elixir for that Erlang. The daemon's release
# contains this Erlang runtime. Homebrew's Erlang does not start on macOS
# versions older than the runner's, because Homebrew builds it for the
# runner's version. The script builds Erlang for MACOSX_DEPLOYMENT_TARGET
# instead. Its value is the oldest macOS version that Go supports.
#
#   sh ci/macos-erlang.sh PREFIX
#
# The build installs erl in PREFIX/bin. The elixir and mix commands are in
# PREFIX/elixir/bin. The workflow release.yml caches PREFIX, because the
# build takes about ten minutes.
set -eu
prefix=$1
otp_version=${OTP_VERSION:-28.5.0.6}
elixir_version=${ELIXIR_VERSION:-1.19.6}
MACOSX_DEPLOYMENT_TARGET=${MACOSX_DEPLOYMENT_TARGET:-13.0}
export MACOSX_DEPLOYMENT_TARGET

work=$(mktemp -d)
curl -fsSL "https://github.com/erlang/otp/releases/download/OTP-$otp_version/otp_src_$otp_version.tar.gz" |
  tar -C "$work" -xz
cd "$work/otp_src_$otp_version"
# mix requires the crypto application. This application is linked against
# Homebrew's OpenSSL. The OpenSSL is not copied into the archive, because
# the daemon's release does not include crypto.
./configure --prefix="$prefix" --with-ssl="$(brew --prefix openssl@3)" \
  --without-javac --without-wx --without-odbc >/dev/null
make -j"$(sysctl -n hw.ncpu)" >/dev/null
make install >/dev/null

curl -fsSL -o "$work/elixir.zip" \
  "https://github.com/elixir-lang/elixir/releases/download/v$elixir_version/elixir-otp-${otp_version%%.*}.zip"
rm -rf "$prefix/elixir"
mkdir -p "$prefix/elixir"
unzip -q "$work/elixir.zip" -d "$prefix/elixir"
cd /
rm -rf "$work"
"$prefix/bin/erl" -noshell -eval 'io:format("Erlang/OTP ~s for macOS ~s or newer~n", [erlang:system_info(otp_release), os:getenv("MACOSX_DEPLOYMENT_TARGET")]), halt().'
