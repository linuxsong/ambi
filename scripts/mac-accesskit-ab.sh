#!/usr/bin/env bash
# Compare the external AX trees of the same Gallery build in both modes.
# Run from an Accessibility-trusted terminal in an unlocked desktop session.
#   scripts/mac-accesskit-ab.sh [output-directory]
set -euo pipefail
cd "$(dirname "$0")/.."
if [[ $(uname -s)/$(uname -m) != Darwin/arm64 ]]; then
  echo "mac-accesskit-ab: requires macOS arm64" >&2
  exit 2
fi
source scripts/lib/native-deps.sh

if [[ -n ${AMBI_WGPU_LIB:-} ]]; then
  if [[ ! -f $AMBI_WGPU_LIB ]]; then
    echo "mac-accesskit-ab: AMBI_WGPU_LIB=$AMBI_WGPU_LIB does not exist" >&2
    exit 1
  fi
  wgpu_lib=$AMBI_WGPU_LIB
else
  wgpu_lib=$(ambi_find_third_party wgpu darwin-arm64 wgpu/darwin-arm64/libwgpu_native.dylib || true)
fi
if [[ -z $wgpu_lib || ! -f $wgpu_lib ]]; then
  echo "mac-accesskit-ab: run scripts/fetch-wgpu.sh darwin-arm64 or set AMBI_WGPU_LIB" >&2
  exit 2
fi
AMBI_WGPU_LIB=$(ambi_resolve_file "$wgpu_lib")
export AMBI_WGPU_LIB

if [[ -n ${AMBI_ACCESSKIT_LIB:-} ]]; then
  if [[ ! -f $AMBI_ACCESSKIT_LIB ]]; then
    echo "mac-accesskit-ab: AMBI_ACCESSKIT_LIB=$AMBI_ACCESSKIT_LIB does not exist" >&2
    exit 1
  fi
  lib=$AMBI_ACCESSKIT_LIB
else
  lib=$(ambi_find_third_party accesskit darwin-arm64 accesskit/darwin-arm64/libaccesskit.dylib || true)
fi
if [[ -z $lib || ! -f $lib ]]; then
  echo "mac-accesskit-ab: run scripts/fetch-accesskit.sh darwin-arm64 or set AMBI_ACCESSKIT_LIB" >&2
  exit 2
fi
AMBI_ACCESSKIT_LIB=$(ambi_resolve_file "$lib")
export AMBI_ACCESSKIT_LIB
output=${1:-$(mktemp -d "${TMPDIR:-/tmp}/ambi-accesskit-ab.XXXXXX")}
mkdir -p "$output"
tmp=$(mktemp -d "${TMPDIR:-/tmp}/ambi-accesskit-ab-build.XXXXXX")
pid=
stop_gallery() {
  if [[ -n "$pid" ]]; then
    kill "$pid" 2>/dev/null || true
    wait "$pid" 2>/dev/null || true
    pid=
  fi
}
trap 'stop_gallery; rm -rf "$tmp"' EXIT
trap 'exit 1' INT TERM
swiftc -module-cache-path "$tmp/swift-cache" scripts/mac-ax-snapshot.swift -o "$tmp/ax"
go build -o "$tmp/gallery" ./examples/gallery

for mode in 0 1; do
  AMBI_ACCESSKIT="$mode" AMBI_ACCESSKIT_LIB="$AMBI_ACCESSKIT_LIB" AMBI_DARWIN_TEXT_ISLANDS=0 AMBI_AGENT= \
    "$tmp/gallery" >"$output/mode-$mode.log" 2>&1 &
  pid=$!
  "$tmp/ax" gallery "$pid" "$output/mode-$mode"
  stop_gallery
  if [[ "$mode" == 1 ]] && grep -q 'AccessKit unavailable' "$output/mode-$mode.log"; then
    cat "$output/mode-$mode.log" >&2
    exit 1
  fi
done
for page in controls-collapsed controls-expanded controls-popover-open forms collections list; do
  diff_status=0
  diff -u "$output/mode-0-$page.json" "$output/mode-1-$page.json" >"$output/$page.diff" || diff_status=$?
  if [[ "$diff_status" -gt 1 ]]; then exit "$diff_status"; fi
  if [[ "$diff_status" == 0 ]]; then
    echo "$page: identical"
  else
    echo "$page: differences in $output/$page.diff"
  fi
done
echo "AX captures: $output"
