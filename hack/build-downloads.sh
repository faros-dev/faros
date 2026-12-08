#!/usr/bin/env bash
# Builds the faros binaries a server hands out at /download/ for
# /install.sh, the way a release names them:
#
#   faros_<os>_<arch>.tar.gz   holding the one file `faros`
#   checksums.txt                SHA-256 of each archive, as sha256sum prints
#
#   OUT=build/downloads VERSION=v1.2.3 hack/build-downloads.sh
#
# Needs ui/dist (run `make ui` once). Point a server at the result with
# --downloads-dir. PLATFORMS narrows what is built, e.g. PLATFORMS=linux/amd64.
set -euo pipefail

cd "$(dirname "$0")/.."
OUT="${OUT:-build/downloads}"
VERSION="${VERSION:-dev}"
PLATFORMS="${PLATFORMS:-linux/amd64 linux/arm64 darwin/amd64 darwin/arm64}"

mkdir -p "$OUT"
OUT="$(cd "$OUT" && pwd)"
work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT

archives=()
for platform in $PLATFORMS; do
  os="${platform%/*}"
  arch="${platform#*/}"
  echo "building faros $VERSION for $os/$arch"
  CGO_ENABLED=0 GOOS="$os" GOARCH="$arch" go build -trimpath \
    -ldflags "-s -w -X github.com/faros-dev/faros/pkg/version.Version=$VERSION" \
    -o "$work/faros" ./cmd/faros
  archive="faros_${os}_${arch}.tar.gz"
  # COPYFILE_DISABLE keeps macOS's tar from adding its own metadata, which
  # other tars warn about.
  COPYFILE_DISABLE=1 tar -C "$work" -czf "$OUT/$archive" faros
  archives+=("$archive")
done

cd "$OUT"
if command -v sha256sum >/dev/null 2>&1; then
  sha256sum "${archives[@]}" > checksums.txt
else
  shasum -a 256 "${archives[@]}" > checksums.txt
fi
echo "wrote ${#archives[@]} archives and checksums.txt to $OUT"
