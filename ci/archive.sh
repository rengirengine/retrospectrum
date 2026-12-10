#!/bin/sh
# This script builds the release archive of this machine in dist/ with make
# release. Then it extracts the archive, as a user would install it, and
# runs the end-to-end test against the extracted programs. The archive jobs
# run it on Linux in the GitLab pipeline, and on macOS and in the BSD
# virtual machines in GitHub Actions. VERSION is the version without the
# tag's leading v, for example 0.9.0.
set -eu
: "${VERSION:?VERSION is not set}"

make release VERSION="$VERSION"

name=retrospectrum-$VERSION-$(uname -s | tr '[:upper:]' '[:lower:]')
check=$(mktemp -d)
tar -C "$check" -xzf dist/"$name"-*.tar.gz
bash tests/e2e/run.sh "$check"/"$name"-*/bin/retro
rm -rf "$check"
