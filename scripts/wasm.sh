#!/usr/bin/env bash
# Build every modules/wasm/<name>/src into modules/wasm/<name>/module.wasm
# and refresh the manifest sha256. Works with TinyGo when available
# (preferred, small binaries), otherwise falls back to Go's wasip1 target.
set -euo pipefail
cd "$(dirname "$0")/.."

have_tinygo=0
command -v tinygo >/dev/null 2>&1 && have_tinygo=1

for src in modules/wasm/*/src; do
  dir="$(dirname "$src")"
  out="$dir/module.wasm"
  echo "building $out (tinygo=$have_tinygo)"
  if [ "$have_tinygo" = 1 ]; then
    tinygo build -target wasi -no-debug -o "$out" "$src"
  else
    (cd "$dir" && GOOS=wasip1 GOARCH=wasm go build -trimpath -ldflags "-s -w" -o module.wasm ./src)
  fi
  hash=$(sha256sum "$out" | cut -d' ' -f1)
  python3 - "$dir/manifest.json" "$hash" <<'PY'
import json, sys
path, sha = sys.argv[1], sys.argv[2]
m = json.load(open(path))
m["sha256"] = sha
json.dump(m, open(path, "w"), indent=2)
open(path, "a").write("\n")
print("sha256", path, sha)
PY
done
