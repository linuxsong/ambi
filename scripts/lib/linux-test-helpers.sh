#!/usr/bin/env bash
# Shared bash 3.2 helpers for Linux display-backed test scripts
# (scripts/linux/{wayland-test,x11-test,wpe-e2e-test}.sh).
#
# Must remain compatible with macOS /bin/bash 3.2 under `set -euo pipefail`:
# no declare -A, local -n, ${var,,}/${var^^}, wait -n, mapfile/readarray, or |&;
# expand possibly-empty arrays as ${arr[@]+"${arr[@]}"}.

LINUX_TEST_EMPTY_RE='warning: no tests to run|\[no tests to run\]'
LINUX_TEST_SKIP_OR_EMPTY_RE="^[[:space:]]*--- SKIP:|${LINUX_TEST_EMPTY_RE}"

_LINUX_TEST_BG_PIDS=()
_LINUX_TEST_STEP_NAMES=()
_LINUX_TEST_STEP_STATUSES=()

# linux_test_init_env sets shared environment defaults for Linux test runners:
# suppresses GPU error dialogs unless overridden and ensures GOFLAGS includes
# -buildvcs=false (covering both `go test` and `go build` in containerized or
# cross-owner checkouts).
linux_test_init_env() {
  export AMBI_GPU_ERROR_DIALOG="${AMBI_GPU_ERROR_DIALOG:-0}"
  if [[ ${GOFLAGS:-} != *-buildvcs=* ]]; then
    export GOFLAGS="${GOFLAGS:+$GOFLAGS }-buildvcs=false"
  fi
}

# linux_test_mktemp_dir [tag] creates a BSD/GNU-compatible temporary directory
# under ${TMPDIR:-/tmp}/ambi-<tag>.XXXXXX.
linux_test_mktemp_dir() {
  local tag=${1:-linux}
  local base=${TMPDIR:-/tmp}
  base=${base%/}
  mktemp -d "${base:-/}/ambi-${tag}.XXXXXX"
}

# linux_test_escape_ere <literal> escapes POSIX ERE metacharacters.
linux_test_escape_ere() {
  printf '%s\n' "$1" | sed -e 's/[][\.^$*+?(){}|]/\\&/g'
}

# linux_test_check_no_empty <log_file> [prefix] [msg] fails if <log_file>
# indicates that `go test` matched zero tests.
linux_test_check_no_empty() {
  local log_file=$1
  local prefix=${2:-linux-test}
  local msg=${3:-}
  if [[ -z $msg ]]; then
    msg="no tests matched ($(basename -- "$log_file"))"
  fi
  if grep -qE "$LINUX_TEST_EMPTY_RE" "$log_file"; then
    echo "$prefix: $msg" >&2
    return 1
  fi
  return 0
}

# linux_test_check_no_skip <log_file> [prefix] [msg] fails if <log_file>
# contains any skipped test/subtest (at any indentation depth) or matched zero
# tests.
linux_test_check_no_skip() {
  local log_file=$1
  local prefix=${2:-linux-test}
  local msg=${3:-}
  if [[ -z $msg ]]; then
    msg="required tests skipped or did not run ($(basename -- "$log_file"))"
  fi
  if grep -qE "$LINUX_TEST_SKIP_OR_EMPTY_RE" "$log_file"; then
    echo "$prefix: $msg" >&2
    return 1
  fi
  return 0
}

# linux_test_require_pass <log_file> <prefix> [test_name...] asserts that every
# listed top-level or subtest name reported `--- PASS:` in <log_file>.
linux_test_require_pass() {
  local log_file=$1
  local prefix=$2
  shift 2
  local name="" escaped=""
  for name in "$@"; do
    escaped=$(linux_test_escape_ere "$name")
    if ! grep -qE "^[[:space:]]*--- PASS: ${escaped}([[:space:]]|\(|\$)" "$log_file"; then
      echo "$prefix: $name did not report PASS" >&2
      return 1
    fi
  done
  return 0
}

# linux_run_go_test_logged [options...] -- <go test args...>
# Runs `go test -p 1 -count=1` (optionally under `timeout`) and tees combined
# output to `--log`, checking both command and tee exit statuses.
# Options:
#   --prefix <prefix>    stderr log prefix (default: linux-test)
#   --log <path>         output log path (required)
#   --timeout <duration> wrap `go test` with `timeout <duration>`
#   --no-v               do not auto-prepend `-v`
linux_run_go_test_logged() {
  local prefix="linux-test"
  local log_file=""
  local timeout_dur=""
  local ensure_v=1
  while [[ $# -gt 0 ]]; do
    case "$1" in
      --prefix)
        prefix=${2:?linux_run_go_test_logged: --prefix requires a value}
        shift 2
        ;;
      --log)
        log_file=${2:?linux_run_go_test_logged: --log requires a value}
        shift 2
        ;;
      --timeout)
        timeout_dur=${2:?linux_run_go_test_logged: --timeout requires a value}
        shift 2
        ;;
      --no-v)
        ensure_v=0
        shift
        ;;
      --)
        shift
        break
        ;;
      *)
        echo "$prefix: linux_run_go_test_logged: unknown option $1" >&2
        return 2
        ;;
    esac
  done
  if [[ -z $log_file ]]; then
    echo "$prefix: linux_run_go_test_logged: --log is required" >&2
    return 2
  fi
  if [[ $# -eq 0 ]]; then
    echo "$prefix: linux_run_go_test_logged: missing go test arguments" >&2
    return 2
  fi

  local cmd=()
  if [[ -n $timeout_dur ]]; then
    cmd+=(timeout "$timeout_dur")
  fi
  cmd+=(go test -p 1 -count=1)
  if [[ $ensure_v == 1 ]]; then
    local has_v=0 arg=""
    for arg in "$@"; do
      if [[ $arg == -v || $arg == -test.v || $arg == -test.v=true ]]; then
        has_v=1
        break
      fi
    done
    if [[ $has_v == 0 ]]; then
      cmd+=(-v)
    fi
  fi
  cmd+=("$@")

  local pipe_status=()
  if "${cmd[@]}" 2>&1 | tee "$log_file"; then
    pipe_status=("${PIPESTATUS[@]}")
  else
    pipe_status=("${PIPESTATUS[@]}")
  fi
  local cmd_rc=${pipe_status[0]:-1}
  local tee_rc=${pipe_status[1]:-1}
  if [[ $cmd_rc -ne 0 ]]; then
    return "$cmd_rc"
  fi
  if [[ $tee_rc -ne 0 ]]; then
    echo "$prefix: tee failed writing $log_file (exit $tee_rc)" >&2
    return "$tee_rc"
  fi
  return 0
}

# linux_strict_go_test [options...] -- <go test args...>
# Runs `go test -p 1 -count=1` via linux_run_go_test_logged, fails on any
# skipped test/subtest (at any nesting depth) or zero-test run, and verifies
# every `--require <test_name>` reported `--- PASS:`.
# Options:
#   --prefix <prefix>     stderr log prefix (default: linux-test)
#   --log <path>          output log path (required)
#   --timeout <duration>  wrap `go test` with `timeout <duration>`
#   --require <name>      require `--- PASS: <name>` in log (repeatable)
#   --skip-msg <msg>      custom stderr message on SKIP / no-tests failure
#   --no-v                do not auto-prepend `-v`
linux_strict_go_test() {
  local prefix="linux-test"
  local log_file=""
  local timeout_dur=""
  local skip_msg=""
  local ensure_v=1
  local required=()
  while [[ $# -gt 0 ]]; do
    case "$1" in
      --prefix)
        prefix=${2:?linux_strict_go_test: --prefix requires a value}
        shift 2
        ;;
      --log)
        log_file=${2:?linux_strict_go_test: --log requires a value}
        shift 2
        ;;
      --timeout)
        timeout_dur=${2:?linux_strict_go_test: --timeout requires a value}
        shift 2
        ;;
      --require)
        required+=("${2:?linux_strict_go_test: --require requires a value}")
        shift 2
        ;;
      --skip-msg)
        skip_msg=${2:?linux_strict_go_test: --skip-msg requires a value}
        shift 2
        ;;
      --no-v)
        ensure_v=0
        shift
        ;;
      --)
        shift
        break
        ;;
      *)
        echo "$prefix: linux_strict_go_test: unknown option $1" >&2
        return 2
        ;;
    esac
  done

  local run_opts=(--prefix "$prefix" --log "$log_file")
  if [[ -n $timeout_dur ]]; then
    run_opts+=(--timeout "$timeout_dur")
  fi
  if [[ $ensure_v == 0 ]]; then
    run_opts+=(--no-v)
  fi

  linux_run_go_test_logged "${run_opts[@]}" -- "$@" || return $?
  linux_test_check_no_skip "$log_file" "$prefix" "$skip_msg" || return 1
  linux_test_require_pass "$log_file" "$prefix" ${required[@]+"${required[@]}"} || return 1
  return 0
}

# alloc_x_display [prefix] finds an unused X11 display in 90..199 and prints
# `:<n>`. Exits 2 if all candidate display numbers are occupied.
alloc_x_display() {
  local prefix=${1:-linux-test}
  local i=90
  while (( i <= 199 )); do
    if [[ ! -e "/tmp/.X${i}-lock" && ! -e "/tmp/.X11-unix/X${i}" ]]; then
      printf ':%d\n' "$i"
      return 0
    fi
    i=$((i + 1))
  done
  echo "$prefix: no free display number" >&2
  return 2
}

# linux_register_bg_pid <pid> tracks a background daemon PID for LIFO teardown.
linux_register_bg_pid() {
  local pid=${1:-}
  if [[ -n $pid ]]; then
    _LINUX_TEST_BG_PIDS+=("$pid")
  fi
}

# linux_stop_bg_pid <pid> sends SIGTERM and waits for <pid> to exit.
linux_stop_bg_pid() {
  local pid=${1:-}
  if [[ -n $pid ]]; then
    kill "$pid" 2>/dev/null || true
    wait "$pid" 2>/dev/null || true
  fi
}

# linux_stop_all_bg terminates all tracked background PIDs in reverse startup
# order (LIFO) and clears the tracking list.
linux_stop_all_bg() {
  local count=0
  if [[ ${_LINUX_TEST_BG_PIDS+x} == x ]]; then
    count=${#_LINUX_TEST_BG_PIDS[@]}
  fi
  local i=$((count - 1))
  while (( i >= 0 )); do
    linux_stop_bg_pid "${_LINUX_TEST_BG_PIDS[$i]}"
    i=$((i - 1))
  done
  _LINUX_TEST_BG_PIDS=()
}

# linux_cleanup_workdir [work_dir] stops all tracked background processes and
# removes <work_dir> when non-empty. Intended for EXIT traps.
linux_cleanup_workdir() {
  local work_dir=${1:-}
  linux_stop_all_bg
  if [[ -n $work_dir ]]; then
    rm -rf "$work_dir"
  fi
}

# linux_wait_bg_ready <pid> <attempts> <interval_sec> <probe_cmd> [args...]
# Polls `<probe_cmd> [args...]` up to <attempts> times, sleeping <interval_sec>
# between polls. Returns 1 immediately if <pid> exits before becoming ready.
linux_wait_bg_ready() {
  local pid=$1
  local attempts=$2
  local interval=$3
  shift 3
  local i=0
  while (( i < attempts )); do
    if "$@" >/dev/null 2>&1; then
      kill -0 "$pid" 2>/dev/null && return 0
      return 1
    fi
    kill -0 "$pid" 2>/dev/null || break
    sleep "$interval"
    i=$((i + 1))
  done
  kill -0 "$pid" 2>/dev/null && "$@" >/dev/null 2>&1
}

# linux_test_record_step <name> <status> records a step outcome for summary
# output (typically PASS or FAIL with optional detail).
linux_test_record_step() {
  _LINUX_TEST_STEP_NAMES+=("$1")
  _LINUX_TEST_STEP_STATUSES+=("$2")
}

# linux_test_print_summary [prefix] prints a per-step PASS/FAIL summary table.
linux_test_print_summary() {
  local prefix=${1:-linux-test}
  local total=0
  if [[ ${_LINUX_TEST_STEP_NAMES+x} == x ]]; then
    total=${#_LINUX_TEST_STEP_NAMES[@]}
  fi
  local passed=0 failed=0 i=0 name="" status=""
  echo "=== ${prefix} summary ==="
  while (( i < total )); do
    name=${_LINUX_TEST_STEP_NAMES[$i]}
    status=${_LINUX_TEST_STEP_STATUSES[$i]}
    printf '  [%d/%d] %s: %s\n' "$((i + 1))" "$total" "$name" "$status"
    if [[ $status == PASS ]]; then
      passed=$((passed + 1))
    else
      failed=$((failed + 1))
    fi
    i=$((i + 1))
  done
  printf '%s: %d/%d passed, %d/%d failed\n' "$prefix" "$passed" "$total" "$failed" "$total"
}
