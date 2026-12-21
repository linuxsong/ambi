#!/usr/bin/env bash
# Unattended presentation timing diagnostic. In default wgpu mode it finds the
# wgpu-native library read-only; in -backend metal mode (macOS arm64) it skips
# wgpu lookup and builds the workload with -tags ambi_metal_native.
#
#   scripts/present-diag.sh [-backend wgpu|metal] [-rounds 3] [-frames 1800] [-screen builtin] [-timeout 2m] [-out DIR] [-keep]
#
# See `scripts/present-diag.sh -h`. Under launchd, set
# ProcessType=Interactive in the job's plist; the workload also holds a
# latency-critical activity against App Nap.
set -euo pipefail
trap 'exit 130' INT
trap 'exit 143' TERM

cd "$(dirname "$0")/.."

backend="wgpu"
skip_wgpu=0
prev=""
for arg in "$@"; do
  if [[ -n $prev ]]; then
    if [[ $prev == "backend" ]]; then
      backend=$arg
    fi
    prev=""
    continue
  fi
  case $arg in
    --) break ;;
    -h | -help | --help) skip_wgpu=1 ;;
    -backend | --backend) prev="backend" ;;
    -backend=* | --backend=*) backend=${arg#*=} ;;
    -rounds | --rounds | -frames | --frames | -conditions | --conditions | -seed | --seed | -screen | --screen | -timeout | --timeout | -out | --out)
      prev="value"
      ;;
  esac
done
if [[ $skip_wgpu -eq 0 ]]; then
  if [[ $prev == "backend" ]]; then
    echo "present-diag: -backend requires an argument (wgpu or metal)" >&2
    exit 2
  fi
  case $backend in
    wgpu | metal) ;;
    *)
      echo "present-diag: unsupported backend '$backend' (expected wgpu or metal)" >&2
      exit 2
      ;;
  esac
fi

if [[ $skip_wgpu -eq 0 && $backend == "wgpu" ]]; then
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
fi

export AMBI_GPU_ERROR_DIALOG=${AMBI_GPU_ERROR_DIALOG:-0}
# Build the driver instead of `go run`: exec then gives it this PID, so
# SIGTERM reaches it (go run would die and leave it running) and its exit
# status (2, 130, 143) is not rewritten to 1. One binary per worktree.
state=${XDG_STATE_HOME:-$HOME/.local/state}/ambi-present-diag
worktree_id=$(printf '%s' "$PWD" | cksum | cut -d' ' -f1)
mkdir -p "$state"
go build -p=2 -o "$state/present-diag-$worktree_id" ./internal/cmd/present-diag
exec "$state/present-diag-$worktree_id" run "$@"
