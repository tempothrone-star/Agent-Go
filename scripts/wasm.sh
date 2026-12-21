#!/usr/bin/env bash
# Build the WASI modules and refresh their manifest digests.
set -euo pipefail
cd "$(dirname "$0")/.."

compiler=${WASM_COMPILER:-auto}
if [[ $compiler == auto ]]; then
  compiler=go
  if command -v tinygo >/dev/null; then compiler=tinygo; fi
fi
for src in modules/wasm/*/src; do
  dir=$(dirname "$src")
  artifact="$dir/module.wasm"
  echo "building $artifact with $compiler"
  (
    cd "$dir"
    case "$compiler" in
      tinygo) tinygo build -target wasi -no-debug -o module.wasm.tmp ./src ;;
      go) GOOS=wasip1 GOARCH=wasm go build -trimpath -ldflags "-s -w" -o module.wasm.tmp ./src ;;
      *) echo "WASM_COMPILER must be auto, go, or tinygo" >&2; exit 2 ;;
    esac
    hash=$(shasum -a 256 module.wasm.tmp | cut -d' ' -f1)
    sed -E "s/(\"sha256\": \")[0-9a-f]{64}(\")/\1${hash}\2/" manifest.json > manifest.json.tmp
    grep -Fq "$hash" manifest.json.tmp
    mv module.wasm.tmp module.wasm
    mv manifest.json.tmp manifest.json
  )
done
