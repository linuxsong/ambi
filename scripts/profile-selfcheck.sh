#!/usr/bin/env bash
# Self-check of the AMBI_PROFILE tooling (docs/adr/草案-性能测量与剖析.md,
# phase 1a, step 3):
#
#  1. symbols: the default build of an example links no profiling, frame
#     metrics, runtime/pprof, flight recorder or run loop trace code; the
#     ambi_metrics build does;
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
if [[ ! -d examples/hello ]]; then
  echo "profile-selfcheck: skipping (examples/hello not present; restored in M1.7)"
  exit 0
fi
rounds=${1:-10}
work=$(mktemp -d "${TMPDIR:-/tmp}/ambi-profile-check.XXXXXX")
trap 'rm -rf "$work"' EXIT

forbidden='ui\.\(\*profileSession\)|ui\.processStartTime|ui\.processInitTime|ui\.filetimeToTime|ui\.startupTimeline|ui\.firstFrameStartupMetrics|ui\.noteRunEnter|ui\.\(\*startupTimeline\)|ui\.\(\*App\)\.profile(Window|AttachStartup|Ready|FirstWindowStart|FirstWindowEnd|ImageDecode)|ui\.\(\*windowRuntime\)\.profileFirstSubmit|ui\.captureFirstFrameMetrics|ui\.anchorProcessStart|ui\.appendStartupInfo|ui\.frameMetrics|ui\.nextMetricsSubmitID|ui\.\(\*windowRuntime\)\.metric|ui\.(\(\*renderMetricsReceipt\)|renderMetricsReceipt)\.presentTime|ui\.idleProbe|uibridge\.(RegisterIdleProbe|IdleProbe|RegisterViewBuilds|viewBuildsFunc)|gpu\.\(\*Surface\)\.RenderMeasured|gpu\.traceRenderPhase|runtime/pprof\.|runtime/trace\.\(\*FlightRecorder\)|runtime/metrics\.Read|darwin\.presentProbe|darwin\.\(\*presentProbeState\)|darwin\.initPresentProbe|darwin\.finishPresentProbe|darwin\.pinDiagnosticScreen|ui\.metricBeginSurfaceFrame|ui\.metricEndSurfaceFrame|ui\.renderMetricsSubmit\.|ui\.\(\*renderMetricsSubmit\)\.|ui\.renderMetricsReceipt\.|ui\.\(\*renderMetricsReceipt\)\.|ui\.\(\*inputMetrics\)|ui\.(appendInputMetrics|earlierInput|sinceInput|pointerInputDiscrete)|ui\.\(\*platformHandler\)\.NoteInputTime|ui\.\(\*windowRuntime\)\.(beginInput|keyInputDiscrete)|ui\.\(\*metricsState\)\.foldInput|platform\.(EventTimeFromAge|MillisAge|MillisEventTime)|darwin\.eventTime|linuxdesktop\.MonotonicEventTime|runlooptrace\.|darwin\.\(\*app\)\.traceRunLoop'
go build -o "$work/hello.default" ./examples/hello
go build -tags ambi_metrics -o "$work/hello.metrics" ./examples/hello
go tool nm "$work/hello.default" >"$work/default.nm"
go tool nm "$work/hello.metrics" >"$work/metrics.nm"
if grep -E "$forbidden" "$work/default.nm"; then
  echo "profile-selfcheck: the default build links profiling code (above)" >&2
  exit 1
fi
if ! grep -qE 'ui\.\(\*profileSession\)\.writeFrame' "$work/metrics.nm"; then
  echo "profile-selfcheck: the ambi_metrics build has no profiling session" >&2
  exit 1
fi
if ! grep -qE 'ui\.appendStartupInfo' "$work/metrics.nm"; then
  echo "profile-selfcheck: the ambi_metrics build has no startup breakdown" >&2
  exit 1
fi
if ! grep -qE 'ui\.idleProbeNotePresentReceipt' "$work/metrics.nm"; then
  echo "profile-selfcheck: the ambi_metrics build has no idle probe" >&2
  exit 1
fi
if ! grep -qE 'ui\.appendInputMetrics' "$work/metrics.nm"; then
  echo "profile-selfcheck: the ambi_metrics build has no input latency columns" >&2
  exit 1
fi
for nm_file in "$work/default.nm" "$work/metrics.nm"; do
  for sym in 'ui\.nextPresentationSubmitSeq' 'gpu\.\(\*renderPresentationGuard\)\.'; do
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
    if [[ $(uname -m) == arm64 ]] && ! grep -qE 'runlooptrace\.InterceptSendEvent' "$work/metrics.nm"; then
      echo "profile-selfcheck: the ambi_metrics build has no run loop trace (D3523)" >&2
      exit 1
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

go test -c -o "$work/default.test" ./ui
go test -c -tags ambi_metrics -o "$work/metrics.test" ./ui
for ((i = 1; i <= rounds; i++)); do
  for build in default metrics; do
    (cd ui && "$work/$build.test" -test.run '^$' -test.bench '^BenchmarkProfileOverhead$' -test.benchmem \
      -test.benchtime="${BENCHTIME:-30x}" -test.count=1) >>"$work/$build"
  done
  echo "profile-selfcheck: round $i/$rounds"
done
if command -v benchstat >/dev/null; then
  (cd "$work" && benchstat default metrics)
else
  (cd "$work" && go run golang.org/x/perf/cmd/benchstat@v0.0.0-20261009192801-be2c69fb417e default metrics) ||
    grep -h '^Benchmark' "$work/default" "$work/metrics"
fi
# The recording alone, per frame, with no frame work around it.
(cd ui && "$work/metrics.test" -test.run '^$' -test.bench '^BenchmarkProfileRecording$' -test.benchmem -test.count=5) | grep '^Benchmark'
