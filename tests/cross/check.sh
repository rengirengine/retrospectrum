#!/usr/bin/env bash
# This script builds retro for all supported platforms and writes the
# binaries to the directory given as the first argument (dist by default).
# It also runs go vet and compiles the tests of all packages for each
# platform. In this way, platform-specific test code is compiled as well.
set -euo pipefail
platforms="${PLATFORMS:-darwin/arm64 darwin/amd64 linux/arm64 linux/amd64 openbsd/arm64 openbsd/amd64 freebsd/arm64 freebsd/amd64 netbsd/arm64 netbsd/amd64}"
mkdir -p "${1:-dist}"
out="$(cd "${1:-dist}" && pwd)" # an absolute path, because the script changes directory below
cd "$(dirname "$0")/../../go"
packages=$(go list ./...)
for platform in $platforms; do
  os=${platform%/*} arch=${platform#*/}
  printf '%-15s' "$os/$arch"
  CGO_ENABLED=0 GOOS=$os GOARCH=$arch go build -trimpath -o "$out/retro-$os-$arch" ./cmd/retro
  for package in $packages; do
    CGO_ENABLED=0 GOOS=$os GOARCH=$arch go test -c -o /dev/null "$package"
  done
  CGO_ENABLED=0 GOOS=$os GOARCH=$arch go vet ./...
  # internal/rrd rounds each product before adding it, as rrdtool does (see
  # rrd.go). The Go compiler can emit fused multiply-add instructions on
  # arm64, and on amd64 when GOAMD64 is v3 or higher. The data files would
  # differ between the architectures if the compiler emitted such an
  # instruction. This check fails when the assembly of internal/rrd
  # contains one. amd64 is checked at GOAMD64=v3, the lowest level at which
  # the compiler can fuse.
  case $arch in
    arm64) level='' fusedInstructions='FMADDD|FMSUBD|FNMADDD|FNMSUBD' ;;
    amd64) level=v3 fusedInstructions='VFMADD[0-9]+SD|VFMSUB[0-9]+SD|VFNMADD[0-9]+SD|VFNMSUB[0-9]+SD' ;;
    *) echo "the fused multiply-add instructions of $arch are unknown"; exit 1 ;;
  esac
  # The output of the compilation is stored first, because set -e ignores
  # a failure in a pipeline whose last command is grep ... || true.
  assembly=$(CGO_ENABLED=0 GOOS=$os GOARCH=$arch GOAMD64=${level:-v1} go build -gcflags='retrospectrum/internal/rrd=-S' -o /dev/null ./internal/rrd 2>&1)
  fused=$(grep -E "[[:space:]]($fusedInstructions)[[:space:]]" <<<"$assembly" || true)
  [[ -z $fused ]] || { echo "fused multiply-add in internal/rrd: $fused"; exit 1; }
  echo "binary, test binaries and vet ok"
done
