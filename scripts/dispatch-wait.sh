#!/usr/bin/env bash
# Compare how long scroll events wait between their NSEvent.timestamp and
# dispatch in a minimal AppKit view that uses no ambi package
# (internal/cmd/appkit-wait) and in ambi's window (input_wait_ms of the
# scroll-list load), on macOS arm64 (D1178 R4, D3522), and record where
# the main run loop is while they wait (D3523).
#
#   scripts/dispatch-wait.sh [inject|trackpad|profile|coalesce]
#
# inject (the default) runs unattended. Each of AMBI_DISPATCH_ROUNDS rounds
# (default 3) injects the scrolling loads' touchpad gestures into the probe
# in each of AMBI_DISPATCH_MODES (default "idle link work";
# TestDispatchWaitAppKit, AMBI_DISPATCH_PASSES gesture pairs, default 10)
# and then runs the scroll-list load once (scripts/load-matrix.sh,
# AMBI_LOAD_DURATION, default 20s), alternating so that a change in the
# machine's state reaches both. AMBI_DISPATCH_AMBI=0 leaves the load out.
# It moves the real cursor and runs only with AMBI_INJECT_CURSOR=1, in a
# booked real-window slot (D1170); the script does not set it.
#
# trackpad needs a person with a real touchpad and no injection: the probe
# opens for AMBI_DISPATCH_DURATION (default 20s) in each of
# AMBI_DISPATCH_MODES (default "idle link"), then the scroll-list load opens
# until its window is closed (at most AMBI_DISPATCH_AMBI_TIMEOUT seconds,
# default 300). The person scrolls in each window as the prompt on stderr
# says; the script asks nothing. The steps are those of
# docs/adr/草案-性能测量与剖析-派发等待M5复测提示词.md.
#
# profile runs unattended, as inject does and with AMBI_INJECT_CURSOR=1,
# and records the main run loop (internal/runlooptrace) in every run.
# It first runs TestGUIRunLoopTrace, which checks ambi's trace hooks in a
# hidden window. Then each of AMBI_DISPATCH_ROUNDS rounds (default 3)
# injects into the probe in each of AMBI_DISPATCH_MODES (default
# "link work metal") and runs the scroll-list load once with the render thread
# off and once with it on (AMBI_RENDER_THREAD=0 and 1, AMBI_RUNLOOP_TRACE=1).
# A last scroll-list run is sampled with sample(1) for
# AMBI_DISPATCH_SAMPLE seconds (default 5) of its measured interval; its
# figures are left out of the comparison, since sampling stops the process.
# report.md gives each trace's summary (appkit-wait -summarize-trace).
#
# coalesce runs unattended, as inject does and with AMBI_INJECT_CURSOR=1,
# and opens only the probe. Each of AMBI_DISPATCH_ROUNDS rounds (default 3)
# injects AMBI_DISPATCH_PASSES gesture pairs (default 20) into the probe in
# each of AMBI_DISPATCH_MODES (default "idle link", idle as the in-run
# reference) twice, once with AppKit's
# event coalescing on and once off (AMBI_DISPATCH_COALESCE, -coalesce),
# the order alternating by round, and records the run loop each time;
# host.txt gets the load before each run. It tells whether turning
# coalescing off undoes the wait for the display link frame (D3523).
#
# Everything goes to $AMBI_DISPATCH_OUT (default a new directory under
# ${TMPDIR:-/tmp}): host.txt (commit, machine, load at the start and end),
# each step's log, the probe's samples, the load runs, and report.md, the
# pooled probe summaries next to ambi's figures, which the script prints.
#
# Exit status: 0 when every step ran, whatever the figures say (they are
# for comparison, D3522); 1 on a usage error or when a step failed or timed
# out; 2 when the machine or the environment cannot run it.
set -euo pipefail
trap 'exit 130' INT
trap 'exit 143' TERM

cd "$(dirname "$0")/.."

mode=${1:-inject}
if [[ $# -gt 1 || ( $mode != inject && $mode != trackpad && $mode != profile && $mode != coalesce ) ]]; then
  echo "usage: scripts/dispatch-wait.sh [inject|trackpad|profile|coalesce]" >&2
  exit 1
fi
if [[ $(uname -s)-$(uname -m) != Darwin-arm64 ]]; then
  echo "dispatch-wait: macOS on arm64 only" >&2
  exit 2
fi
if [[ $mode != trackpad && ${AMBI_INJECT_CURSOR:-0} != 1 ]]; then
  echo "dispatch-wait: $mode moves the real cursor; set AMBI_INJECT_CURSOR=1 in a booked real-window slot" >&2
  exit 2
fi

out=${AMBI_DISPATCH_OUT:-$(mktemp -d "${TMPDIR:-/tmp}/ambi-dispatch.XXXXXX")}
mkdir -p "$out"
out=$(cd "$out" && pwd -P)
case $mode in
  inject) modes=${AMBI_DISPATCH_MODES:-idle link work} ;;
  trackpad) modes=${AMBI_DISPATCH_MODES:-idle link} ;;
  profile) modes=${AMBI_DISPATCH_MODES:-link work metal} ;;
  coalesce) modes=${AMBI_DISPATCH_MODES:-idle link} ;;
esac
rounds=${AMBI_DISPATCH_ROUNDS:-3}
with_ambi=${AMBI_DISPATCH_AMBI:-1}
if [[ $mode == coalesce ]]; then
  export AMBI_DISPATCH_PASSES=${AMBI_DISPATCH_PASSES:-20}
  with_ambi=0
fi
sample_secs=${AMBI_DISPATCH_SAMPLE:-5}
if [[ $mode == profile && $with_ambi != 1 ]]; then
  echo "dispatch-wait: profile runs ambi's window; it does not take AMBI_DISPATCH_AMBI=0" >&2
  exit 2
fi
duration=${AMBI_DISPATCH_DURATION:-20s}
if [[ ! $duration =~ ^[0-9]+s$ ]]; then
  echo "dispatch-wait: AMBI_DISPATCH_DURATION takes whole seconds, as 20s" >&2
  exit 2
fi

host_env() {
  echo "time: $(date '+%Y-%m-%dT%H:%M:%S%z')"
  echo "load: $(uptime | sed 's/.*load average[s]*: //')"
  echo "power: $(pmset -g batt 2>/dev/null | head -n 1 | sed "s/^Now drawing from //; s/'//g")"
  ps -Ao pcpu=,comm= -r 2>/dev/null | head -n 5 |
    awk '{ cpu = $1; $1 = ""; sub(/^ +/, ""); sub(/.*\//, ""); print "top: " cpu "% " $0 }' || true
}
{
  echo "mode: $mode"
  echo "commit: $(git rev-parse HEAD 2>/dev/null || echo unknown)$( [[ -n $(git status --porcelain --untracked-files=no 2>/dev/null) ]] && echo ' (modified)')"
  echo "machine: $(sysctl -n machdep.cpu.brand_string 2>/dev/null), $(sysctl -n hw.ncpu 2>/dev/null) CPUs, macOS $(sw_vers -productVersion 2>/dev/null)"
  echo "go: $(go env GOVERSION 2>/dev/null)"
  env | grep -E '^AMBI_(DISPATCH|LOAD|INJECT|RENDER|RUNLOOP)_' | sort || true
  echo "[start]"
  host_env
} >"$out/host.txt"

# limit runs a command for at most $1 seconds; macOS has no timeout(1).
limit() {
  local secs=$1
  shift
  perl -e 'alarm shift; exec @ARGV or die "exec: $!"' "$secs" "$@"
}

status=0
failed() {
  echo "dispatch-wait: $1 failed; see $2" >&2
  status=1
}

# Look for wgpu-native before the probe runs, so that a missing library
# does not cost the booked slot's probe half.
if [[ $with_ambi == 1 ]]; then
  if [[ -z ${AMBI_WGPU_LIB:-} ]]; then
    # shellcheck source=lib/native-deps.sh
    source scripts/lib/native-deps.sh
    if found=$(ambi_find_third_party wgpu darwin-arm64 wgpu/darwin-arm64/libwgpu_native.dylib "$PWD" 2>/dev/null); then
      export AMBI_WGPU_LIB=$found
    fi
  fi
  if [[ -z ${AMBI_WGPU_LIB:-} || ! -f $AMBI_WGPU_LIB ]]; then
    echo "dispatch-wait: wgpu-native not found; set AMBI_WGPU_LIB, or AMBI_DISPATCH_AMBI=0 to leave the load out" >&2
    exit 2
  fi
fi

probe=$out/appkit-wait
go build -o "$probe" ./internal/cmd/appkit-wait

# scroll_list runs the scroll-list load once into $1 (AMBI_LOAD_OUT),
# logging to $2; the remaining arguments are environment assignments.
scroll_list() {
  local dir=$1 log=$2
  shift 2
  env "$@" AMBI_LOAD_OUT="$dir" AMBI_LOAD_RUN='^TestLoadScrollList$' AMBI_LOAD_TIMEOUT=10m \
    scripts/load-matrix.sh local >"$log" 2>&1
}

# sample_main waits for the measured interval of the scroll-list run that
# records into $1 and samples its process; the trace file it keeps open
# tells which process that is.
sample_main() {
  local dir=$1 run pid
  for ((i = 0; i < 3000; i++)); do
    run=$(ls -d "$dir"/scroll-list-* 2>/dev/null | head -n 1 || true)
    if [[ -n $run && -f $run/phases.txt ]] && grep -q 'phase=measure ' "$run/phases.txt"; then
      pid=$(lsof -t "$run/runloop.trace" 2>/dev/null | head -n 1 || true)
      if [[ -z $pid ]]; then
        echo "dispatch-wait: no process holds $run/runloop.trace" >&2
        return 1
      fi
      sleep 1
      limit "$((sample_secs + 120))" sample "$pid" "$sample_secs" 1 -mayDie -file "$out/sample.txt" >"$out/sample.log" 2>&1
      return
    fi
    sleep 0.1
  done
  echo "dispatch-wait: the sampled run did not reach its measured interval in 300 s" >&2
  return 1
}

if [[ $mode == profile ]]; then
  echo "dispatch-wait: checking ambi's run loop trace hooks (TestGUIRunLoopTrace)" >&2
  if ! AMBI_GUI_TESTS=1 go test -count=1 -v -tags ambi_metrics -timeout 5m -run '^TestGUIRunLoopTrace$' \
    ./internal/platform/darwin >"$out/hooks.log" 2>&1 || ! grep -q -- '--- PASS: TestGUIRunLoopTrace' "$out/hooks.log"; then
    failed "the trace hook test" "$out/hooks.log"
  fi
  for ((r = 1; r <= rounds; r++)); do
    echo "dispatch-wait: round $r of $rounds: AppKit probe ($modes), traced" >&2
    if ! AMBI_GUI_TESTS=1 AMBI_DISPATCH_OUT="$out/appkit-$r" AMBI_DISPATCH_MODES="$modes" AMBI_DISPATCH_TRACE=1 \
      go test -count=1 -v -timeout 10m -run '^TestDispatchWaitAppKit$' ./e2e/ >"$out/appkit-$r.log" 2>&1; then
      failed "probe round $r" "$out/appkit-$r.log"
    fi
    for thread in 0 1; do
      name=inline
      [[ $thread == 1 ]] && name=threaded
      echo "dispatch-wait: round $r of $rounds: ambi scroll-list ($name), traced" >&2
      if ! scroll_list "$out/ambi-$name" "$out/ambi-$name-$r.log" AMBI_RENDER_THREAD=$thread AMBI_RUNLOOP_TRACE=1; then
        failed "scroll-list ($name) round $r" "$out/ambi-$name-$r.log"
      fi
    done
  done
  echo "dispatch-wait: ambi scroll-list, traced and sampled" >&2
  scroll_list "$out/ambi-sampled" "$out/ambi-sampled.log" AMBI_RENDER_THREAD=0 AMBI_RUNLOOP_TRACE=1 &
  load_pid=$!
  if ! sample_main "$out/ambi-sampled"; then
    failed "sampling" "$out/sample.log"
  fi
  if ! wait "$load_pid"; then
    failed "the sampled scroll-list run" "$out/ambi-sampled.log"
  fi
elif [[ $mode == coalesce ]]; then
  for ((r = 1; r <= rounds; r++)); do
    order="on off"
    ((r % 2 == 0)) && order="off on"
    for c in $order; do
      echo "dispatch-wait: round $r of $rounds: AppKit probe ($modes), coalescing $c, traced" >&2
      echo "[round $r, coalescing $c] load: $(uptime | sed 's/.*load average[s]*: //')" >>"$out/host.txt"
      if ! AMBI_GUI_TESTS=1 AMBI_DISPATCH_OUT="$out/coalesce-$c-$r" AMBI_DISPATCH_MODES="$modes" AMBI_DISPATCH_TRACE=1 \
        AMBI_DISPATCH_COALESCE=$c go test -count=1 -v -timeout 10m -run '^TestDispatchWaitAppKit$' ./e2e/ \
        >"$out/coalesce-$c-$r.log" 2>&1; then
        failed "probe round $r, coalescing $c" "$out/coalesce-$c-$r.log"
      fi
    done
  done
elif [[ $mode == inject ]]; then
  for ((r = 1; r <= rounds; r++)); do
    echo "dispatch-wait: round $r of $rounds: AppKit probe ($modes)" >&2
    if ! AMBI_GUI_TESTS=1 AMBI_DISPATCH_OUT="$out/appkit-$r" AMBI_DISPATCH_MODES="$modes" \
      go test -count=1 -v -timeout 10m -run '^TestDispatchWaitAppKit$' ./e2e/ >"$out/appkit-$r.log" 2>&1; then
      failed "probe round $r" "$out/appkit-$r.log"
    fi
    if [[ $with_ambi == 1 ]]; then
      echo "dispatch-wait: round $r of $rounds: ambi scroll-list" >&2
      if ! AMBI_LOAD_OUT="$out/ambi" AMBI_LOAD_RUN='^TestLoadScrollList$' AMBI_LOAD_TIMEOUT=10m \
        scripts/load-matrix.sh local >"$out/ambi-$r.log" 2>&1; then
        failed "scroll-list round $r" "$out/ambi-$r.log"
      fi
    fi
  done
else
  for m in $modes; do
    echo "dispatch-wait: the appkit-wait window ($m) is open for $duration: scroll in it with two fingers, down and up, without pausing" >&2
    if ! limit "$(( ${duration%s} + 60 ))" "$probe" -mode "$m" -duration "$duration" -out "$out/trackpad-appkit/$m" </dev/null >"$out/trackpad-appkit-$m.log" 2>&1; then
      failed "probe ($m)" "$out/trackpad-appkit-$m.log"
    fi
  done
  if [[ $with_ambi == 1 ]]; then
    go build -tags ambi_metrics -o "$out/load" ./internal/cmd/load
    echo "dispatch-wait: the scroll-list window opens: scroll in it with two fingers as in the probe for about $duration, then close it (⌘W)" >&2
    if ! AMBI_PROFILE="$out/trackpad-ambi" limit "${AMBI_DISPATCH_AMBI_TIMEOUT:-300}" "$out/load" -load scroll-list \
      </dev/null >"$out/trackpad-ambi.log" 2>&1; then
      failed "scroll-list" "$out/trackpad-ambi.log"
    fi
  fi
fi

{
  echo "[end]"
  host_env
} >>"$out/host.txt"

# trace_summaries summarizes each trace under $1, a run's phases.txt
# giving its measured interval when there is one.
trace_summaries() {
  local t dir found=0
  if [[ $# == 0 ]]; then
    echo "没有运行循环记录"
    return
  fi
  while IFS= read -r t; do
    found=1
    dir=$(dirname "$t")
    echo '```'
    if [[ -f $dir/phases.txt ]]; then
      "$probe" -summarize-trace -phases "$dir/phases.txt" "$t" || true
    else
      "$probe" -summarize-trace "$t" || true
    fi
    echo '```'
  done < <(find "$@" -name runloop.trace 2>/dev/null | sort)
  [[ $found == 1 ]] || echo "没有运行循环记录"
}

# input_wait prints the continuous-input line of the load runs under $1.
input_wait() {
  if [[ -f $1/matrix.md ]]; then
    echo "连续输入一行（测量区间内，$(ls -d "$1"/scroll-list-* 2>/dev/null | wc -l | tr -d ' ') 次运行合并）："
    echo
    grep -F 'scroll-list' "$1/matrix.md" | grep -F '派发等待' || echo "matrix.md 没有派发等待的备注"
  else
    echo "没有 matrix.md"
  fi
}

# The report pools the probe's runs by mode and puts ambi's figures after.
if [[ $mode == profile ]]; then
{
  echo "# 主线程运行循环剖析（D3523）"
  echo
  echo "钩子检查（TestGUIRunLoopTrace）：$(grep -o -- '--- [A-Z]*: TestGUIRunLoopTrace' "$out/hooks.log" 2>/dev/null || echo '没有结果')"
  for m in $modes; do
    echo
    echo "## AppKit 探针（$m）"
    echo
    echo '```'
    files=$(ls "$out"/appkit-*/"$m"/samples.csv 2>/dev/null || true)
    if [[ -n $files ]]; then
      # shellcheck disable=SC2086 # one argument per file
      "$probe" -summarize -mode "$m" $files || true
    else
      echo "appkit-wait: mode=$m: no samples"
    fi
    echo '```'
    echo
    # shellcheck disable=SC2046 # one argument per round directory
    trace_summaries $(ls -d "$out"/appkit-*/"$m" 2>/dev/null)
  done
  for name in inline threaded; do
    echo
    echo "## ambi scroll-list（渲染线程 $name）"
    echo
    input_wait "$out/ambi-$name"
    echo
    trace_summaries "$out/ambi-$name"
  done
  echo
  echo "## 采样（sample(1)，${sample_secs} s，测量区间内）"
  echo
  echo "全文在 $out/sample.txt；这次运行的派发等待受采样影响，不计入对照。"
  echo
  trace_summaries "$out/ambi-sampled"
  echo
  echo '```'
  # The main thread's call tree, up to 200 lines; the next thread's
  # header or a blank line ends it.
  awk 'on && (/^ *$/ || /^ +[0-9]+ Thread_/) { exit }
    /DispatchQueue_1: com.apple.main-thread/ { on = 1 }
    on && n < 200 { print; n++ }' "$out/sample.txt" 2>/dev/null || true
  echo '```'
  echo
  echo "## 主机"
  echo
  echo '```'
  cat "$out/host.txt"
  echo '```'
} >"$out/report.md"
elif [[ $mode == coalesce ]]; then
{
  echo "# 事件合并开关对照（D3523）"
  echo
  echo "每轮开、关各跑一次，顺序按轮交替；关的一组每次运行都核对了探针读回的 coalescing=false。"
  for c in on off; do
    for m in $modes; do
      echo
      echo "## AppKit 探针（$m，coalescing $c）"
      echo
      echo '```'
      grep -h '^appkit-wait: screen ' "$out"/coalesce-"$c"-*/"$m"/summary.txt 2>/dev/null || true
      files=$(ls "$out"/coalesce-"$c"-*/"$m"/samples.csv 2>/dev/null || true)
      if [[ -n $files ]]; then
        # shellcheck disable=SC2086 # one argument per file
        "$probe" -summarize -mode "$m" $files || true
      else
        echo "appkit-wait: mode=$m: no samples"
      fi
      echo '```'
      echo
      # shellcheck disable=SC2046 # one argument per round directory
      trace_summaries $(ls -d "$out"/coalesce-"$c"-*/"$m" 2>/dev/null)
    done
  done
  echo
  echo "## 主机"
  echo
  echo '```'
  cat "$out/host.txt"
  echo '```'
} >"$out/report.md"
else
{
  echo "# 派发等待对照（D3522，$mode）"
  echo
  echo "## AppKit 探针：NSEvent.timestamp 到 scrollWheel:"
  for m in $modes; do
    if [[ $mode == inject ]]; then
      files=$(ls "$out"/appkit-*/"$m"/samples.csv 2>/dev/null || true)
    else
      files=$(ls "$out/trackpad-appkit/$m/samples.csv" 2>/dev/null || true)
    fi
    echo
    echo '```'
    if [[ -n $files ]]; then
      # shellcheck disable=SC2086 # one argument per file
      "$probe" -summarize -mode "$m" $files || true
    else
      echo "appkit-wait: mode=$m: no samples"
    fi
    echo '```'
  done
  echo
  echo "## ambi scroll-list：input_wait_ms"
  echo
  if [[ $mode == inject && -f $out/ambi/matrix.md ]]; then
    input_wait "$out/ambi"
  elif [[ $mode == trackpad && -f $out/trackpad-ambi/run.txt ]]; then
    go run ./internal/cmd/profile-summary "$out/trackpad-ambi" >"$out/trackpad-ambi.md" 2>&1 || true
    echo "整次运行（含开窗与停顿）："
    echo
    grep -o 'Event to dispatch (input_wait_ms): [^.]*\.[0-9]* ms, P95 [0-9.]* ms' "$out/trackpad-ambi.md" || echo "profile-summary 没有 input_wait_ms 的读数"
  else
    echo "没有 ambi 的运行"
  fi
  echo
  echo "## 主机"
  echo
  echo '```'
  cat "$out/host.txt"
  echo '```'
} >"$out/report.md"
fi
cat "$out/report.md"
echo "dispatch-wait: everything in $out" >&2
exit "$status"
