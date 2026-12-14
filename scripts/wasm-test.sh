#!/usr/bin/env bash
# Runs the tests of the packages applications are built from as js/wasm
# under Node (D1201). --list prints the selection without requiring Node.
# Other arguments go to go test. Exclude desktop cmd/ and e2e, and the
# internal test runner whose tests spawn Git and other real processes.
set -euo pipefail
cd "$(dirname "$0")/.."
export GOOS=js GOARCH=wasm
packages=$(go list ./agent/... ./chart/... ./examples/... ./internal/... ./ui/... |
  grep -vxF github.com/linuxsong/ambi/internal/cmd/ambi-test)
if [[ ${1:-} == --list ]]; then
  printf '%s\n' "$packages"
  exit 0
fi
command -v node >/dev/null || { echo "wasm-test: node is required"; exit 1; }
set -f
# Split the newline-delimited import paths from go list.
# shellcheck disable=SC2086
go test -exec "$PWD/scripts/wasm-exec.sh" "$@" $packages
