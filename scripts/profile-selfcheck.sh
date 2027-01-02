#!/usr/bin/env bash
# Self-check of the AMBI_PROFILE tooling (docs/adr/草案-性能测量与剖析.md,
# phase 1a, step 3):
#
#  1. symbols: the default build of an example links no profiling, frame
#     metrics, idle probe, runtime/pprof, flight recorder or run loop trace
#     code; the ambi_metrics builds do;
#  2. overhead: BenchmarkProfileOverhead alternates default test binaries
#     with ambi_metrics ones recording into a session (ADR-009 §2.9 style),
#     compared with benchstat. allocs/op can differ by one between runs at
#     30 frames; TestProfileRecordingAllocatesNothing checks exactly that
#     recording allocates nothing.
#
#   scripts/profile-selfcheck.sh [rounds]     default 10 rounds of 30 frames
#   SYMBOLS_ONLY=1 scripts/profile-selfcheck.sh
#   BENCHTIME=100x scripts/profile-selfcheck.sh 20
set -euo pipefail
cd "$(dirname "$0")/.."
if [[ ! -d examples/hello || ! -f core/profile_on.go || ! -f e2e/testdata/idleprobe/main.go ]]; then
  echo "profile-selfcheck: missing required files (examples/hello, core/profile_on.go, e2e/testdata/idleprobe/main.go)" >&2
  exit 1
fi
rounds=${1:-10}
work=$(mktemp -d "${TMPDIR:-/tmp}/ambi-profile-check.XXXXXX")
trap 'rm -rf "$work"' EXIT

core_forbidden='core\.\(\*profileSession\)|core\.processStartTime|core\.processInitTime|core\.filetimeToTime|core\.startupTimeline|core\.firstFrameStartupMetrics|core\.noteRunEnter|core\.\(\*startupTimeline\)|core\.\(\*App\)\.profile(AttachWindow|AttachStartup|Ready|WindowOpenStart)|core\.\(\*Window\)\.profileFirstSubmit|core\.captureFirstFrameMetrics|core\.anchorProcessStart|core\.appendStartupInfo|core\.frameMetrics|core\.\(\*Window\)\.metric|core\.idleProbe|idleprobe\.|gpu\.\(\*Surface\)\.RenderMeasured|gpu\.traceRenderPhase|runtime/pprof\.|runtime/trace\.\(\*FlightRecorder\)|runtime/metrics\.Read|darwin\.presentProbe|darwin\.\(\*presentProbeState\)|darwin\.initPresentProbe|darwin\.finishPresentProbe|darwin\.pinDiagnosticScreen|core\.\(\*inputMetrics\)|core\.(appendInputMetrics|earlierInput|sinceInput|pointerInputDiscrete)|core\.\(\*Window\)\.(beginInput|keyEventDiscrete)|core\.\(\*metricsState\)\.foldInput|platform\.(EventTimeFromAge|MillisAge|MillisEventTime)|darwin\.eventTime|linuxdesktop\.MonotonicEventTime|runlooptrace\.|darwin\.\(\*app\)\.traceRunLoop|core\.currentOSThreadID|darwin\.CurrentOSThreadID|core\.testAfterWallTimerClaim|core\.\(\*timerQueue\)\.(finishWallCallbackInFlight|hasWallCallbackInFlight)'
hello_default_forbidden='core/webview\.|darwin\.loadWebKit|darwin\.\(\*window\)\.makeWebHost|win32\.\(\*plat\)\.(startWebHost|createWebEnvironment)|linuxwpe\.\(\*Runtime\)\.newWebKitWebView|encoding/json\.(Marshal|MarshalIndent|Unmarshal|NewEncoder|NewDecoder)$|encoding/json\.\(\*Decoder\)\.Decode$|encoding/json/v2\.(Marshal|MarshalWrite|Unmarshal|UnmarshalRead|UnmarshalDecode)$|net/http|cldr'

go build -o "$work/hello.default" ./examples/hello
go build -tags ambi_metrics -o "$work/hello.metrics" ./examples/hello
go build -tags ambi_metrics -o "$work/idleprobe.metrics" ./e2e/testdata/idleprobe
go tool nm "$work/hello.default" >"$work/default.nm"
go tool nm "$work/hello.metrics" >"$work/metrics.nm"
go tool nm "$work/idleprobe.metrics" >"$work/idleprobe.nm"

if grep -E "$core_forbidden" "$work/default.nm"; then
  echo "profile-selfcheck: the default build links profiling or idle-probe code (above)" >&2
  exit 1
fi
if grep -E "$hello_default_forbidden" "$work/default.nm"; then
  echo "profile-selfcheck: the default hello build links forbidden heavy subsystems (above)" >&2
  exit 1
fi
for sym in \
  'core\.\(\*profileSession\)\.writeFrame' \
  'core\.appendStartupInfo' \
  'core\.appendInputMetrics' \
  'core\.idleProbeNotePresent' \
  'idleprobe\.DispatchFirstPresent' \
  'gpu\.\(\*Surface\)\.RenderMeasured'; do
  if ! grep -qE "$sym" "$work/metrics.nm"; then
    echo "profile-selfcheck: the ambi_metrics hello build lacks required symbol ($sym)" >&2
    exit 1
  fi
done
for sym in \
  'core\.\(\*idleProbeController\)\.QueryAppState' \
  'idleprobe\.SnapshotNow'; do
  if ! grep -qE "$sym" "$work/idleprobe.nm"; then
    echo "profile-selfcheck: the ambi_metrics idleprobe build lacks required symbol ($sym)" >&2
    exit 1
  fi
done
for nm_file in "$work/default.nm" "$work/metrics.nm"; do
  for sym in 'core\.nextPresentationSubmitSeq' 'gpu\.\(\*renderPresentationGuard\)\.'; do
    if ! grep -qE "$sym" "$nm_file"; then
      echo "profile-selfcheck: $(basename "$nm_file") lacks presentation feedback symbol ($sym)" >&2
      exit 1
    fi
  done
done
case "$(uname -s)" in
  Darwin)
    for nm_file in "$work/default.nm" "$work/metrics.nm"; do
      for sym in 'darwin\.\(\*presentSlotPool\)' 'darwin\.\(\*layerBinder\)' 'darwin\.ensureMetalLayerSlots' 'darwin\.metalMediaClock'; do
        if ! grep -qE "$sym" "$nm_file"; then
          echo "profile-selfcheck: $(basename "$nm_file") lacks native presentation feedback symbol ($sym)" >&2
          exit 1
        fi
      done
    done
    if [[ $(uname -m) == arm64 ]]; then
      if ! grep -qE 'runlooptrace\.InterceptSendEvent' "$work/metrics.nm"; then
        echo "profile-selfcheck: the ambi_metrics build has no run loop trace (D3523)" >&2
        exit 1
      fi
      if ! grep -qE 'darwin\.CurrentOSThreadID' "$work/idleprobe.nm"; then
        echo "profile-selfcheck: the ambi_metrics idleprobe build lacks darwin.CurrentOSThreadID" >&2
        exit 1
      fi
    fi
    ;;
  Linux)
    for nm_file in "$work/default.nm" "$work/metrics.nm"; do
      if grep -qE 'wayland\.\(\*Platform\)' "$nm_file"; then
        if ! grep -qE 'wayland\.\(\*presentBinder\)' "$nm_file"; then
          echo "profile-selfcheck: $(basename "$nm_file") lacks wayland.(*presentBinder)" >&2
          exit 1
        fi
      fi
    done
    ;;
esac
echo "profile-selfcheck: symbols ok"
[[ -n ${SYMBOLS_ONLY:-} ]] && exit 0

max_overhead_pct=${AMBI_PROFILE_MAX_OVERHEAD_PCT:-10.0}
if ! awk -v v="$max_overhead_pct" 'BEGIN { x = v + 0; exit !(v ~ /^([0-9]+(\.[0-9]*)?|\.[0-9]+)([eE][+-]?[0-9]+)?$/ && x >= 0 && tolower(sprintf("%g", x)) !~ /inf|nan/) }'; then
  echo "profile-selfcheck: invalid AMBI_PROFILE_MAX_OVERHEAD_PCT=$max_overhead_pct" >&2
  exit 1
fi

go test -c -o "$work/default.test" ./core
go test -c -tags ambi_metrics -o "$work/metrics.test" ./core
for ((i = 1; i <= rounds; i++)); do
  for build in default metrics; do
    (cd core && "$work/$build.test" -test.run '^$' -test.bench '^BenchmarkProfileOverhead$' -test.benchmem \
      -test.benchtime="${BENCHTIME:-30x}" -test.count=1) >>"$work/$build"
  done
  echo "profile-selfcheck: round $i/$rounds"
done

benchstat_cmd_str=${AMBI_TEST_BENCHSTAT:-go run golang.org/x/perf/cmd/benchstat@v0.0.0-20261117185222-4febdb082b2c}
read -r -a benchstat_cmd <<<"$benchstat_cmd_str"
benchstat_out="$work/benchstat.txt"
"${benchstat_cmd[@]}" "default=$work/default" "metrics=$work/metrics" | tee "$benchstat_out"

LC_ALL=C awk -v max_pct="$max_overhead_pct" '
  function is_footnote(tok) {
    return (tok ~ /^(¹|²|³|⁰|⁴|⁵|⁶|⁷|⁸|⁹|\*)+$/)
  }
  {
    line = $0
    if (index(line, "│") > 0) {
      if (line ~ /│[[:space:]]*sec\/op[[:space:]]*│/) {
        in_sec = 1
        next
      }
      if (line ~ /│[[:space:]]*(B\/op|allocs\/op|.*\/op|.*\/s|bytes|s)[[:space:]]*│/) {
        in_sec = 0
        next
      }
    }
    if (line ~ /^[[:space:]]*$/) {
      in_sec = 0
      next
    }
    if (!in_sec) {
      next
    }
    trimmed = line
    sub(/^[[:space:]]+/, "", trimmed)
    if (trimmed !~ /^ProfileOverhead([\/-]|[[:space:]]|$)/) {
      next
    }
    matched++
    n = split(trimmed, f, /[[:space:]]+/)
    pidx = 0
    for (i = 2; i <= n; i++) {
      if (f[i] ~ /^\((p|n)=/) {
        pidx = i
        break
      }
    }
    if (pidx < 2) {
      printf "profile-selfcheck: unable to locate (p=/(n= clause in benchstat row: %s\n", trimmed >"/dev/stderr"
      bad = 1
      next
    }
    didx = pidx - 1
    while (didx >= 2 && is_footnote(f[didx])) {
      didx--
    }
    delta = f[didx]
    sub(/(¹|²|³|⁰|⁴|⁵|⁶|⁷|⁸|⁹)+$/, "", delta)
    if (delta == "~" || delta ~ /^0(\.0+)?%$/) {
      next
    }
    if (delta == "?") {
      printf "profile-selfcheck: inconclusive benchstat delta (?) in row: %s\n", trimmed >"/dev/stderr"
      bad = 1
      next
    }
    if (delta ~ /^-[0-9]+(\.[0-9]+)?%$/) {
      next
    }
    if (delta ~ /^\+[0-9]+(\.[0-9]+)?%$/) {
      val = delta
      sub(/^\+/, "", val)
      sub(/%$/, "", val)
      if (val + 0 > max_pct + 0) {
        printf "profile-selfcheck: ProfileOverhead delta %s exceeds limit +%s%%: %s\n", delta, max_pct, trimmed >"/dev/stderr"
        bad = 1
      }
      next
    }
    printf "profile-selfcheck: unrecognized benchstat delta %c%s%c in row: %s\n", 39, delta, 39, trimmed >"/dev/stderr"
    bad = 1
  }
  END {
    if (matched < 1) {
      print "profile-selfcheck: no ProfileOverhead rows found under │ sec/op │ section" >"/dev/stderr"
      exit 1
    }
    if (bad) {
      exit 1
    }
  }
' "$benchstat_out"

# The recording alone, per frame, with no frame work around it.
rec_out="$work/recording.txt"
(cd core && "$work/metrics.test" -test.run '^$' -test.bench '^BenchmarkProfileRecording$' -test.benchmem -test.count=5) >"$rec_out"
cat "$rec_out" | grep '^Benchmark' || true
awk '
  /^BenchmarkProfileRecording([\/-]|[[:space:]])/ {
    matched++
    found_alloc = 0
    for (i = 2; i <= NF; i++) {
      if ($i == "allocs/op") {
        found_alloc = 1
        if ($(i-1) != "0") {
          printf "profile-selfcheck: BenchmarkProfileRecording allocated %s allocs/op: %s\n", $(i-1), $0 >"/dev/stderr"
          bad = 1
        }
        break
      }
    }
    if (!found_alloc) {
      printf "profile-selfcheck: BenchmarkProfileRecording line missing allocs/op: %s\n", $0 >"/dev/stderr"
      bad = 1
    }
  }
  END {
    if (matched < 1) {
      print "profile-selfcheck: no BenchmarkProfileRecording output lines matched" >"/dev/stderr"
      exit 1
    }
    if (bad) {
      exit 1
    }
  }
' "$rec_out"
