#!/usr/bin/env bash
# Runs the tests of cross-platform packages as js/wasm under Node (D1201).
# --list prints the selection without requiring Node. Other arguments go to
# go test. Dynamically discovers packages via `go list ./...`, excluding
# desktop cmd/, e2e/, scripts/, and internal/cmd/ambi-test (whose tests spawn
# Git and other real processes).
set -euo pipefail
cd "$(dirname "$0")/.."
export GOOS=js GOARCH=wasm
packages=$(go list ./... |
  grep -vE '^github\.com/linuxsong/ambi/(cmd|e2e|scripts)(/|$)|^github\.com/linuxsong/ambi/internal/cmd/ambi-test$')
if [[ ${1:-} == --list ]]; then
  printf '%s\n' "$packages"
  exit 0
fi
command -v node >/dev/null || { echo "wasm-test: node is required"; exit 1; }
if [[ -z $packages ]]; then
  echo "wasm-test: no packages selected" >&2
  exit 1
fi
set -f
# Split the newline-delimited import paths from go list.
# shellcheck disable=SC2086
go test -exec "$PWD/scripts/wasm-exec.sh" "$@" $packages
