#!/bin/sh
# This script installs Go in /usr/local/go for the Linux jobs of
# .gitlab-ci.yml. Their images contain Erlang/OTP and Elixir but not Go.
# The script installs GO_VERSION, for example go1.27.5. It installs the
# latest stable release when GO_VERSION is not set. That release is the
# first one that go.dev lists.
set -eu
version=${GO_VERSION:-$(curl -fsSL 'https://go.dev/VERSION?m=text' | head -n 1)}

case "$(uname -m)" in
x86_64) arch=amd64 ;;
aarch64 | arm64) arch=arm64 ;;
*)
  echo "the architecture $(uname -m) is not supported"
  exit 1
  ;;
esac

archive=$(mktemp)
curl -fsSL -o "$archive" "https://go.dev/dl/$version.linux-$arch.tar.gz"
rm -rf /usr/local/go
tar -C /usr/local -xzf "$archive"
rm -f "$archive"
/usr/local/go/bin/go version
