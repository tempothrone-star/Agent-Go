#!/usr/bin/env bash
# Collect upstream notices for the Go modules embedded in release binaries.
set -euo pipefail
cd "$(dirname "$0")/.."
output=${1:-dist}
notices="$output/licenses"
mkdir -p "$notices"
cp -f LICENSE "$notices/Agent-Go.txt"
cp -f "$(go env GOROOT)/LICENSE" "$notices/Go.txt"

shopt -s nullglob
{
  for binary in "$output"/agentgo-*; do
    if [[ -f $binary && $binary != *.sha256 ]]; then
      go version -m "$binary"
    fi
  done
} | awk '$1 == "dep" {print $2, $3}' | sort -u > "$notices/modules.txt"

while read -r module version; do
  root=$(go list -m -f '{{.Dir}}' "$module")
  if [[ -z $root ]]; then
    echo "Go module sources unavailable: $module $version" >&2
    exit 1
  fi
  destination="$notices/$module@$version"
  mkdir -p "$destination"
  for file in "$root"/LICENSE* "$root"/LICENCE* "$root"/COPYING* "$root"/NOTICE*; do
    if [[ -f $file ]]; then
      cp -f "$file" "$destination/"
    fi
  done
  if [[ -z $(ls -A "$destination") ]]; then
    if [[ -f $root/README.md ]] && grep -Eqi '^#+ license' "$root/README.md"; then
      cp -f "$root/README.md" "$destination/"
    else
      echo "Review upstream attribution for $module $version" >&2
    fi
  fi
done < "$notices/modules.txt"
