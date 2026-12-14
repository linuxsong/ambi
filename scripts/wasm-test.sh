#!/usr/bin/env bash
# Runs the tests of the packages applications are built from as js/wasm
# under Node (D1201). --list prints the selection without requiring Node.
# Other arguments go to go test. Exclude desktop cmd/ and e2e, and the
# internal test runner whose tests spawn Git and other real processes.
#
# When running the full suite without explicit -run/-skip filters, ./ui is
# compiled once and executed across 4 mutually exclusive, exhaustive Node
# shards so 4-core CI runners finish well within timeout without skipping any
# tests or reducing fuzz steps.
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

can_shard_ui=1
ui_flags=()
i=1
while [[ $i -le $# ]]; do
  arg=${!i}
  case $arg in
    -run|-run=*|-skip|-skip=*|-bench|-bench=*|-fuzz|-fuzz=*|-list|-list=*)
      can_shard_ui=0
      ;;
    -v|-short)
      ui_flags+=("-test.${arg#-}")
      ;;
    -count=*|-timeout=*)
      ui_flags+=("-test.${arg#-}")
      ;;
    -count|-timeout)
      next=$((i + 1))
      if [[ $next -le $# ]]; then
        ui_flags+=("-test.${arg#-}=${!next}")
        i=$next
      else
        can_shard_ui=0
      fi
      ;;
    -*)
      can_shard_ui=0
      ;;
    *)
      # Explicit package arguments disable implicit sharding.
      can_shard_ui=0
      ;;
  esac
  i=$((i + 1))
done

if [[ $can_shard_ui != 1 ]]; then
  set -f
  # Split the newline-delimited import paths from go list.
  # shellcheck disable=SC2086
  go test -exec "$PWD/scripts/wasm-exec.sh" "$@" $packages
  exit $?
fi

other_pkgs=$(printf '%s\n' "$packages" | grep -vxF github.com/linuxsong/ambi/ui)
set -f
# shellcheck disable=SC2086
go test -exec "$PWD/scripts/wasm-exec.sh" "$@" $other_pkgs

tmp=$(mktemp -d "${TMPDIR:-/tmp}/ambi-wasm-ui.XXXXXX")
cleanup() { rm -rf "$tmp"; }
trap cleanup EXIT

repo_root=$PWD
ui_bin="$tmp/ui.test"
go test -c -o "$ui_bin" github.com/linuxsong/ambi/ui

# 4 mathematically disjoint, exhaustive shards of github.com/linuxsong/ambi/ui:
#   1: Test[A-L]* (excluding TestIncrementalRandom*), Example*, Fuzz*
#   2: Test[^A-L]* and all TestIncrementalRandom* except TestIncrementalRandomChanges
#   3: TestIncrementalRandomChanges (inline seeds + all feature subtests, excluding /threaded)
#   4: TestIncrementalRandomChanges/threaded
run_ui_shard() {
  local name=$1 run_re=$2 skip_re=$3 log=$4
  local args=()
  if [[ ${#ui_flags[@]} -gt 0 ]]; then
    args=("${ui_flags[@]}")
  fi
  args+=("-test.run=$run_re")
  if [[ -n $skip_re ]]; then
    args+=("-test.skip=$skip_re")
  fi
  (cd "$repo_root/ui" && "$repo_root/scripts/wasm-exec.sh" "$ui_bin" "${args[@]}") >"$log" 2>&1
}

shard_names=(ui-a-l ui-m-z-and-random ui-random-changes-inline ui-random-changes-threaded)
shard_runs=(
  '^(Test[A-L]|Example|Fuzz)'
  '^Test([^A-L]|IncrementalRandom)'
  '^TestIncrementalRandomChanges$'
  '^TestIncrementalRandomChanges/threaded$'
)
shard_skips=(
  '^TestIncrementalRandom'
  '^TestIncrementalRandomChanges$'
  '^TestIncrementalRandomChanges/threaded$'
  ''
)

pids=()
logs=()
for idx in 0 1 2 3; do
  log="$tmp/${shard_names[$idx]}.log"
  logs+=("$log")
  run_ui_shard "${shard_names[$idx]}" "${shard_runs[$idx]}" "${shard_skips[$idx]}" "$log" &
  pids+=($!)
done

failed=0
for idx in 0 1 2 3; do
  if wait "${pids[$idx]}"; then
    echo "ok  	github.com/linuxsong/ambi/ui (${shard_names[$idx]})"
  else
    echo "FAIL	github.com/linuxsong/ambi/ui (${shard_names[$idx]})" >&2
    cat "${logs[$idx]}" >&2
    failed=1
  fi
done
exit "$failed"
