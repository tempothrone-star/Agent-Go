#!/usr/bin/env bash
# Build and checksum release binaries with pinned module dependencies.
set -euo pipefail
cd "$(dirname "$0")/.."
output=${AGENTGO_DIST:-dist}
mkdir -p "$output"
if (( $# == 0 )); then
  set -- linux/amd64 linux/arm64 windows/amd64 windows/arm64 darwin/amd64 darwin/arm64
fi
for target in "$@"; do
  os=${target%/*}
  arch=${target#*/}
  name="agentgo-$os-$arch"
  if [[ $os == windows ]]; then name+=.exe; fi
  CGO_ENABLED=0 GOOS="$os" GOARCH="$arch" go build -mod=readonly -trimpath \
    -buildvcs=false -ldflags="-s -w" -o "$output/$name" ./cmd/agentgo
  (cd "$output" && shasum -a 256 "$name" > "$name.sha256")
done
