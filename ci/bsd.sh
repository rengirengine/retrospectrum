#!/bin/sh
# This script runs the tests in the FreeBSD, OpenBSD and NetBSD virtual
# machines of .github/workflows/bsd.yml. The script first installs Go,
# Erlang, Elixir and bash, because each run starts with a new machine. The
# test scripts require these tools. All of them come from the system's
# packages, except Elixir on FreeBSD. Then the script runs the same tests
# as on Linux and macOS, using the system's own make. The ICMP tests can use
# raw sockets, because the tests run as root.
#
# The script builds and tests the release archive for release.yml instead
# when its argument is archive (see archive.sh).
set -eu

case "$(uname -s)" in
FreeBSD)
  # The default Erlang of FreeBSD (lang/erlang) is OTP 26. However, the
  # daemon requires OTP 27 or newer for :json. Therefore, the script
  # installs erlang-runtime28. Its programs are in
  # /usr/local/lib/erlang28/bin. The script downloads the official
  # precompiled Elixir for OTP 28 instead of the elixir package, because
  # that package depends on the default Erlang.
  pkg install -y go bash unzip erlang-runtime28
  fetch -o /tmp/elixir.zip https://github.com/elixir-lang/elixir/releases/download/v1.19.0/elixir-otp-28.zip
  mkdir -p /usr/local/elixir
  unzip -q -o /tmp/elixir.zip -d /usr/local/elixir
  PATH=/usr/local/elixir/bin:/usr/local/lib/erlang28/bin:$PATH
  ;;
OpenBSD)
  pkg_add -I go bash elixir
  # Elixir pulls in Erlang. Its unversioned tools live in the OTP bin directory.
  for dir in /usr/local/lib/erlang[0-9]*/bin; do
    if [ -x "$dir/erl" ]; then
      PATH=$dir:$PATH
      break
    fi
  done
  ;;
NetBSD)
  /usr/sbin/pkg_add go bash elixir
  # pkgsrc installs each Go version in a directory of its own, such as
  # /usr/pkg/go124.
  PATH=/usr/pkg/bin:$PATH
  for dir in /usr/pkg/go1*/bin; do
    if [ -d "$dir" ]; then PATH=$dir:$PATH; fi
  done
  ;;
*)
  echo "the system $(uname -s) is not supported"
  exit 1
  ;;
esac

# Elixir prints a warning when the locale does not use UTF-8.
LC_ALL=en_US.UTF-8
export PATH LC_ALL

uname -a
go version
erl -noshell -eval 'io:format("Erlang/OTP ~s~n", [erlang:system_info(otp_release)]), halt().'
elixir --version | tail -n 1

if [ "${1:-test}" = archive ]; then
  sh ci/archive.sh
else
  make test
  make e2e
fi
