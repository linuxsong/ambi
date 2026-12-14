#!/usr/bin/env bash
# Unattended ADR-080 presentation timing diagnostic (section 10). Finds the
# wgpu-native library read-only, then hands over to the Go driver, which owns
# the workload processes, their time limits and the summaries:
#
#   scripts/present-diag.sh [-rounds 3] [-frames 1800] [-screen builtin] [-timeout 2m] [-out DIR] [-keep]
#
# See `scripts/present-diag.sh -h`. Under launchd, set
# ProcessType=Interactive in the job's plist; the workload also holds a
# latency-critical activity against App Nap.
set -euo pipefail
trap 'exit 130' INT
trap 'exit 143' TERM

cd "$(dirname "$0")/.."

if [[ -z ${AMBI_WGPU_LIB:-} ]]; then
  target="" lib=""
  case "$(uname -s)-$(uname -m)" in
    Darwin-arm64) target=darwin-arm64 lib=wgpu/darwin-arm64/libwgpu_native.dylib ;;
    Linux-x86_64) target=linux-amd64 lib=wgpu/linux-amd64/libwgpu_native.so ;;
    Linux-aarch64) target=linux-arm64 lib=wgpu/linux-arm64/libwgpu_native.so ;;
  esac
  if [[ -n $target ]]; then
    # shellcheck source=lib/native-deps.sh
    source scripts/lib/native-deps.sh
    if found=$(ambi_find_third_party wgpu "$target" "$lib" "$PWD" 2>/dev/null); then
      export AMBI_WGPU_LIB=$found
    fi
  fi
fi
if [[ -z ${AMBI_WGPU_LIB:-} || ! -f $AMBI_WGPU_LIB ]]; then
  echo "present-diag: wgpu-native not found; set AMBI_WGPU_LIB" >&2
  exit 1
fi

export AMBI_GPU_ERROR_DIALOG=${AMBI_GPU_ERROR_DIALOG:-0}
# Build the driver instead of `go run`: exec then gives it this PID, so
# SIGTERM reaches it (go run would die and leave it running) and its exit
# status (2, 130, 143) is not rewritten to 1. One binary per worktree.
state=${XDG_STATE_HOME:-$HOME/.local/state}/ambi-present-diag
worktree_id=$(printf '%s' "$PWD" | cksum | cut -d' ' -f1)
mkdir -p "$state"
go build -o "$state/present-diag-$worktree_id" ./internal/cmd/present-diag
exec "$state/present-diag-$worktree_id" run "$@"
