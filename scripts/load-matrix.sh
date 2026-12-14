#!/usr/bin/env bash
# Run the representative loads in real windows and judge them against the
# performance goals (docs/adr/草案-性能测量与剖析.md §6 1b, D1170, D1171).
#
#   scripts/load-matrix.sh [local|linux]
#
# local (the default) runs the e2e load tests on this machine and opens
# windows; linux runs them in the Linux container on X11 under Xvfb, whose
# figures are for reference only. The run directories go to $AMBI_LOAD_OUT
# (default a new directory under ${TMPDIR:-/tmp}), the matrix to
# $AMBI_LOAD_OUT/matrix.md, followed by host.txt: the commit, the machine,
# its power source, and its load and busiest processes at the start and
# end, for judging whether other work shared the machine (D1177).
# AMBI_LOAD_DURATION sets the measured duration
# (default 20s), AMBI_LOAD_RUN the tests (default ^TestLoad) and
# AMBI_LOAD_STARTUPS the launches of each startup example (default 20; the
# matrix needs 10). AMBI_LOAD_LONGRUN=1 adds the longrun load for
# AMBI_LOAD_LONGRUN_DURATION (default 30m), which the memory item needs;
# it runs only locally (D1177). AMBI_LOAD_TIMEOUT overrides the go test
# timeout (default 60m, 120m with the longrun). On macOS the scrolling
# and hover loads move the real cursor and run only with
# AMBI_INJECT_CURSOR=1 (D1170); without it they are skipped and the matrix
# reports them as untested. The script does not set it.
#
# For Windows, run AMBI_LOAD_TESTS=1 scripts/windows/vm-test.sh ./e2e and
# pass the loads directory of its test artifacts to
# go run ./internal/cmd/profile-summary -matrix.
#
# Exit status: 0 when the loads ran, whatever the matrix says (it is a
# report); 1 when a load test failed or the matrix could not be read; 2 when
# wgpu-native or the container is unavailable.
set -euo pipefail
trap 'exit 130' INT
trap 'exit 143' TERM

cd "$(dirname "$0")/.."

target=${1:-local}
if [[ $# -gt 1 || ( $target != local && $target != linux ) ]]; then
  echo "usage: scripts/load-matrix.sh [local|linux]" >&2
  exit 1
fi

out=${AMBI_LOAD_OUT:-$(mktemp -d "${TMPDIR:-/tmp}/ambi-loads.XXXXXX")}
mkdir -p "$out"
out=$(cd "$out" && pwd -P)
export AMBI_LOAD_OUT=$out AMBI_LOAD_DURATION=${AMBI_LOAD_DURATION:-20s} AMBI_LOAD_RUN=${AMBI_LOAD_RUN:-^TestLoad}

# host_env records what the run directories cannot: the machine, its power
# source, its load and the busiest processes, which tell whether other work
# shared the machine (D1177). Every command is optional.
top_lines() {
  awk '{ cpu = $1; $1 = ""; sub(/^ +/, ""); sub(/.*\//, ""); print "top: " cpu "% " $0 }'
}
host_env() {
  echo "time: $(date '+%Y-%m-%dT%H:%M:%S%z')"
  echo "load: $(uptime | sed 's/.*load average[s]*: //')"
  if [[ $(uname -s) == Darwin ]]; then
    echo "power: $(pmset -g batt 2>/dev/null | head -n 1 | sed "s/^Now drawing from //; s/'//g")"
    ps -Ao pcpu=,comm= -r 2>/dev/null | head -n 5 | top_lines || true
  else
    ps -eo pcpu=,comm= --sort=-pcpu 2>/dev/null | head -n 5 | top_lines || true
  fi
}

{
  echo "target: $target"
  echo "commit: $(git rev-parse HEAD 2>/dev/null || echo unknown)$( [[ -n $(git status --porcelain --untracked-files=no 2>/dev/null) ]] && echo ' (modified)')"
  echo "uname: $(uname -srm)"
  if [[ $(uname -s) == Darwin ]]; then
    echo "machine: $(sysctl -n machdep.cpu.brand_string 2>/dev/null), $(sysctl -n hw.ncpu 2>/dev/null) CPUs, macOS $(sw_vers -productVersion 2>/dev/null)"
  fi
  echo "go: $(go env GOVERSION 2>/dev/null)"
  env | grep -E '^AMBI_(LOAD|INJECT)_' | sort || true
  echo "[start]"
  host_env
} >"$out/host.txt"

status=0
if [[ $target == local ]]; then
  if [[ -z ${AMBI_WGPU_LIB:-} ]]; then
    platform="" lib=""
    case "$(uname -s)-$(uname -m)" in
      Darwin-arm64) platform=darwin-arm64 lib=wgpu/darwin-arm64/libwgpu_native.dylib ;;
      Linux-x86_64) platform=linux-amd64 lib=wgpu/linux-amd64/libwgpu_native.so ;;
      Linux-aarch64) platform=linux-arm64 lib=wgpu/linux-arm64/libwgpu_native.so ;;
    esac
    if [[ -n $platform ]]; then
      # shellcheck source=lib/native-deps.sh
      source scripts/lib/native-deps.sh
      if found=$(ambi_find_third_party wgpu "$platform" "$lib" "$PWD" 2>/dev/null); then
        export AMBI_WGPU_LIB=$found
      fi
    fi
  fi
  if [[ -z ${AMBI_WGPU_LIB:-} || ! -f $AMBI_WGPU_LIB ]]; then
    echo "load-matrix: wgpu-native not found; set AMBI_WGPU_LIB" >&2
    exit 2
  fi
  if [[ $(uname -s) == Darwin && ${AMBI_INJECT_CURSOR:-0} != 1 ]]; then
    echo "load-matrix: AMBI_INJECT_CURSOR is not 1; the scrolling and hover loads, which move the real cursor, are skipped" >&2
  fi
  timeout=${AMBI_LOAD_TIMEOUT:-60m}
  if [[ -z ${AMBI_LOAD_TIMEOUT:-} && ${AMBI_LOAD_LONGRUN:-0} == 1 ]]; then
    timeout=120m
  fi
  AMBI_GUI_TESTS=1 AMBI_LOAD_TESTS=1 AMBI_GPU_ERROR_DIALOG=${AMBI_GPU_ERROR_DIALOG:-0} \
    go test -p 1 -count=1 -v -timeout "$timeout" -run "$AMBI_LOAD_RUN" ./e2e/ || status=1
else
  if [[ ${AMBI_LOAD_LONGRUN:-0} == 1 ]]; then
    echo "load-matrix: the longrun load runs only locally; the container run skips it" >&2
  fi
  scripts/linux/container-test.sh loads || status=$?
  if (( status == 2 )); then
    exit 2
  fi
fi

{
  echo "[end]"
  host_env
} >>"$out/host.txt"

if ! go run ./internal/cmd/profile-summary -matrix "$out" >"$out/matrix.md"; then
  exit 1
fi
printf '\n## 主机\n\n```\n%s\n```\n' "$(cat "$out/host.txt")" >>"$out/matrix.md"
cat "$out/matrix.md"
echo "load-matrix: runs and matrix in $out"
exit "$status"
