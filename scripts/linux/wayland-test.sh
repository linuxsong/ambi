#!/usr/bin/env bash
# Run in a private D-Bus session in the pinned Wayland CI image.
set -euo pipefail
cd "$(dirname "$0")/../.."
# Containerized CI runs as root over a host-owned checkout, where `go build`
# VCS stamping fails with git dubious-ownership (exit 128).
if [[ ${GOFLAGS:-} != *-buildvcs=* ]]; then
  export GOFLAGS="${GOFLAGS:+$GOFLAGS }-buildvcs=false"
fi
work=$(mktemp -d)
weston_pid=
stop_weston() {
  if [[ -n $weston_pid ]]; then
    kill "$weston_pid" 2>/dev/null || true
    wait "$weston_pid" 2>/dev/null || true
    weston_pid=
  fi
}
cleanup() { stop_weston; rm -rf "$work"; }
trap cleanup EXIT
export XDG_RUNTIME_DIR="$work/runtime" WAYLAND_DISPLAY=ambi-ci
mkdir -m 700 "$XDG_RUNTIME_DIR"
unset DISPLAY WAYLAND_SOCKET
export AMBI_WINDOW_BACKEND=wayland AMBI_GUI_TESTS=1 AMBI_WAYLAND_TESTS=1 AMBI_E2E_STRICT_IDLE=1 AMBI_GPU_ERROR_DIALOG="${AMBI_GPU_ERROR_DIALOG:-0}"
icds=(/usr/share/vulkan/icd.d/lvp*json)
[[ -f ${icds[0]} ]]
export VK_DRIVER_FILES=${icds[0]}
# Mesa Vulkan Wayland WSI computes wp_commit_timer_v1 timestamps from
# CLOCK_MONOTONIC while Weston advertises CLOCK_MONOTONIC_RAW. When a VM host
# has a large offset (>50 ms) between those clocks, frames are scheduled far
# in the future and stall backpressure windows. Auto-disable WSI commit
# timestamping only when significant drift is measured; wp_fifo_v1 checks
# (get_fifo/set_barrier/wait_barrier) remain strictly enforced.
if [[ -z ${MESA_VK_WSI_DEBUG:-} ]]; then
  clock_drift_ms=$(python3 - <<'PY'
import time
mono = time.clock_gettime(time.CLOCK_MONOTONIC)
raw = time.clock_gettime(time.CLOCK_MONOTONIC_RAW)
print(f"{abs(mono - raw) * 1000.0:.2f}")
PY
)
  echo "wayland-test: |CLOCK_MONOTONIC - CLOCK_MONOTONIC_RAW| = ${clock_drift_ms} ms"
  if awk -v d="$clock_drift_ms" 'BEGIN { exit !(d > 50.0) }'; then
    echo "wayland-test: large VM clock drift (${clock_drift_ms} ms > 50 ms); setting MESA_VK_WSI_DEBUG=nowlts (wp_fifo_v1 remains strictly enforced)"
    export MESA_VK_WSI_DEBUG=nowlts
  fi
fi
dpkg-query -W weston mesa-vulkan-drivers libvulkan1 libwayland-client0 libwayland-bin wayland-protocols wayland-utils libxkbcommon0 vulkan-tools
uname -m
weston --version
strict_test() {
  go test -p 1 -count 1 -v "$@" 2>&1 | tee "$work/test.log"
  if grep -qE '^--- SKIP|^    --- SKIP|warning: no tests to run|\[no tests to run\]' "$work/test.log"; then
    echo "Required tests did not run" >&2
    return 1
  fi
}
start_weston() {
  local scale=$1
  shift
  weston --backend=headless --renderer=pixman --width=1280 --height=800 --scale="$scale" --refresh-rate=60000 "$@" \
    --no-config --idle-time=0 --socket="$WAYLAND_DISPLAY" --debug --debug-scopes=scene-graph \
    --log="$work/weston-$scale.log" &
  weston_pid=$!
  for _ in {1..200}; do
    [[ -S "$XDG_RUNTIME_DIR/$WAYLAND_DISPLAY" ]] && break
    if ! kill -0 "$weston_pid" 2>/dev/null; then cat "$work/weston-$scale.log"; return 1; fi
    sleep .05
  done
  wayland-info | tee "$work/globals"
  grep -Eq "^interface: 'wp_fifo_manager_v1'," "$work/globals" || { echo 'Weston must advertise fifo-v1' >&2; return 1; }
}
start_weston 1 --fake-seat
AMBI_WAYLAND_CLIPBOARD_TEST=1 AMBI_WAYLAND_TEST_COMPOSITOR=weston strict_test -timeout 30s -tags ambi_wayland_test \
  -run '^TestWaylandCompositor(Clipboard|CursorTheme|Geometry)$' ./internal/platform/wayland/
for req_test in TestWaylandCompositorClipboard TestWaylandCompositorCursorTheme TestWaylandCompositorGeometry; do
  grep -qE "^--- PASS: $req_test \\(" "$work/test.log" || { echo "Missing PASS for $req_test" >&2; exit 1; }
done
stop_weston
start_weston 1
vulkaninfo --summary
WAYLAND_DEBUG=client timeout 45 vkcube --wsi wayland --present_mode 2 --width 128 --height 128 --c 8 \
  >"$work/cube.out" 2>"$work/cube.protocol"
# A global and a supported VkPresentMode do not establish that Mesa used FIFO.
grep -m1 -E '\{mesa [^}]+\}.*wp_fifo_manager_v1#[0-9]+\.get_fifo\(' "$work/cube.protocol"
grep -m1 -E '\{mesa [^}]+\}.*wp_fifo_v1#[0-9]+\.set_barrier\(' "$work/cube.protocol"
grep -m1 -E '\{mesa [^}]+\}.*wp_fifo_v1#[0-9]+\.wait_barrier\(' "$work/cube.protocol"
echo 'lavapipe/Wayland WSI: FIFO (VK_PRESENT_MODE_FIFO_KHR), set_barrier and wait_barrier observed'
strict_test ./internal/platform/wayland/ ./internal/platform/linuxdesktop/ ./internal/platform/sni/
strict_test -run '^Test(MatchVulkanDriver|Wayland|VulkanDriverPropertiesABI)' ./internal/gpu/wgpunative/
if [[ -d ui ]]; then
  strict_test -run '^Test(FrameClockResetPrediction|PresentationPermissionAgentFrame|MissingWaylandCallbackProgress|WaylandScaleReconfiguresAndPaintsExactBuffer|LinuxBackendSelection|RejectedWaylandDriverRoutesByBackend)$' ./ui/
else
  echo "wayland-test: skipping ./ui/ checks (ui/ not present during next transition)"
fi
if [[ -d e2e ]]; then
  e2e_parts=(HelloInWindow)
  if [[ -f e2e/idle_window_test.go ]]; then
    e2e_parts+=(IdleWindowZeroFrameAndZeroAlloc)
  fi
  if [[ -f e2e/on_next_frame_test.go ]]; then
    e2e_parts+=(OnNextFrameInWindow)
  fi
  if [[ -f e2e/on_next_frame_wayland_test.go ]]; then
    e2e_parts+=(WaylandOnNextFrameInWindow)
  fi
  if [[ -f e2e/wayland_linux_test.go ]]; then
    e2e_parts+=('Wayland(Backpressure|DesktopServices)')
  fi
  if [[ -f e2e/wayland_tray_panel_linux_test.go ]]; then
    e2e_parts+=(WaylandTrayPanelReopen)
  fi
  e2e_run="^Test($(IFS='|'; echo "${e2e_parts[*]}"))$"
  strict_test -timeout 10m -tags ambi_wayland_test -run "$e2e_run" ./e2e/
  for req_sub in agent default-cold-start; do
    grep -qE "^[[:space:]]*--- PASS: TestHelloInWindow/$req_sub([[:space:]]|\\(|$)" "$work/test.log" || { echo "Missing PASS for TestHelloInWindow/$req_sub" >&2; exit 1; }
  done
  if [[ -f e2e/idle_window_test.go ]]; then
    grep -qE '^--- PASS: TestIdleWindowZeroFrameAndZeroAlloc \(' "$work/test.log" || { echo "Missing PASS for TestIdleWindowZeroFrameAndZeroAlloc" >&2; exit 1; }
    for req_sub in inline inline-redraw-control inline-alloc-control; do
      grep -qE "^[[:space:]]*--- PASS: TestIdleWindowZeroFrameAndZeroAlloc/$req_sub([[:space:]]|\\(|$)" "$work/test.log" || { echo "Missing PASS for TestIdleWindowZeroFrameAndZeroAlloc/$req_sub" >&2; exit 1; }
    done
  fi
  if [[ -f e2e/on_next_frame_test.go ]]; then
    grep -qE '^--- PASS: TestOnNextFrameInWindow \(' "$work/test.log" || { echo "Missing PASS for TestOnNextFrameInWindow" >&2; exit 1; }
  fi
  if [[ -f e2e/on_next_frame_wayland_test.go ]]; then
    grep -qE '^--- PASS: TestWaylandOnNextFrameInWindow \(' "$work/test.log" || { echo "Missing PASS for TestWaylandOnNextFrameInWindow" >&2; exit 1; }
  fi
  if [[ -f e2e/wayland_linux_test.go ]]; then
    for req_test in TestWaylandBackpressure TestWaylandDesktopServices; do
      grep -qE "^--- PASS: $req_test \\(" "$work/test.log" || { echo "Missing PASS for $req_test" >&2; exit 1; }
    done
  fi
  if [[ -f e2e/wayland_tray_panel_linux_test.go ]]; then
    grep -qE '^--- PASS: TestWaylandTrayPanelReopen \(' "$work/test.log" || { echo "Missing PASS for TestWaylandTrayPanelReopen" >&2; exit 1; }
  fi

  if [[ -d e2e/testdata/wayland ]]; then
    # Use one binary, one Mesa driver and one output scale for both measurements.
    go build -tags ambi_metrics -o "$work/frame-bench" ./e2e/testdata/wayland
    AMBI_PROFILE="$work/wayland" timeout 120 "$work/frame-bench" -frames 512
    AMBI_WINDOW_BACKEND=x11 AMBI_PROFILE="$work/x11" xvfb-run -a -s '-screen 0 1280x800x24 -noreset' \
      timeout 120 "$work/frame-bench" -frames 512
    # Capture timing feedback separately to avoid charging tracing to produceFrame.
    timeout 120 python3 scripts/linux/wayland-frame-bench.py --trace "$work"
    python3 scripts/linux/wayland-frame-bench.py "$work"
  fi
  if [[ -f e2e/wayland_linux_test.go ]]; then
    stop_weston
    start_weston 2
    strict_test -timeout 2m -tags ambi_wayland_test -run '^TestWaylandOutputScale$' ./e2e/
  fi
else
  echo "wayland-test: skipping ./e2e/ and wayland frame-bench (e2e/ not present during next transition)"
fi
