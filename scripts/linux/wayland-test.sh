#!/usr/bin/env bash
# Run in a private D-Bus session in the pinned Wayland CI image.
set -euo pipefail
cd "$(dirname "$0")/../.."
# shellcheck source=scripts/lib/linux-test-helpers.sh
source scripts/lib/linux-test-helpers.sh
linux_test_init_env
work=$(linux_test_mktemp_dir wl)
trap 'linux_cleanup_workdir "${work:-}"' EXIT
export XDG_RUNTIME_DIR="$work/runtime" WAYLAND_DISPLAY=ambi-ci
mkdir -m 700 "$XDG_RUNTIME_DIR"
unset DISPLAY WAYLAND_SOCKET
export AMBI_WINDOW_BACKEND=wayland AMBI_GUI_TESTS=1 AMBI_WAYLAND_TESTS=1 AMBI_E2E_STRICT_IDLE=1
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
  linux_strict_go_test --prefix wayland-test --log "$work/test.log" -- "$@"
}
start_weston() {
  local scale=$1
  shift
  weston --backend=headless --renderer=pixman --width=1280 --height=800 --scale="$scale" --refresh-rate=60000 "$@" \
    --no-config --idle-time=0 --socket="$WAYLAND_DISPLAY" --debug --debug-scopes=scene-graph \
    --log="$work/weston-$scale.log" &
  local weston_pid=$!
  linux_register_bg_pid "$weston_pid"
  if ! linux_wait_bg_ready "$weston_pid" 200 0.05 test -S "$XDG_RUNTIME_DIR/$WAYLAND_DISPLAY"; then
    echo "wayland-test: weston (scale=$scale) failed to become ready" >&2
    [[ -r $work/weston-$scale.log ]] && cat "$work/weston-$scale.log" >&2 || true
    return 1
  fi
  wayland-info | tee "$work/globals"
  grep -Eq "^interface: 'wp_fifo_manager_v1'," "$work/globals" || { echo 'wayland-test: Weston must advertise fifo-v1' >&2; return 1; }
}
start_weston 1 --fake-seat
AMBI_WAYLAND_CLIPBOARD_TEST=1 AMBI_WAYLAND_TEST_COMPOSITOR=weston \
  linux_strict_go_test --prefix wayland-test --log "$work/test.log" \
  --require TestWaylandCompositorClipboard \
  --require TestWaylandCompositorCursorTheme \
  --require TestWaylandCompositorGeometry \
  -- -timeout 30s -tags ambi_wayland_test \
  -run '^TestWaylandCompositor(Clipboard|CursorTheme|Geometry)$' ./internal/platform/wayland/
linux_stop_all_bg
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
if [[ ! -d e2e || ! -f e2e/hello_window_test.go || ! -f e2e/idle_window_test.go ]]; then
  echo "wayland-test: missing required e2e suite (e2e/, e2e/hello_window_test.go, e2e/idle_window_test.go)" >&2
  exit 1
fi
e2e_parts=(HelloInWindow IdleWindowZeroFrameAndZeroAlloc)
e2e_required=(
  TestHelloInWindow/agent
  TestHelloInWindow/default-cold-start
  TestIdleWindowZeroFrameAndZeroAlloc
  TestIdleWindowZeroFrameAndZeroAlloc/inline
  TestIdleWindowZeroFrameAndZeroAlloc/inline-redraw-control
  TestIdleWindowZeroFrameAndZeroAlloc/inline-alloc-control
  TestIdleWindowZeroFrameAndZeroAlloc/threaded
  TestIdleWindowZeroFrameAndZeroAlloc/threaded-redraw-control
  TestIdleWindowZeroFrameAndZeroAlloc/threaded-alloc-control
)
if [[ -f e2e/on_next_frame_test.go ]]; then
  e2e_parts+=(OnNextFrameInWindow)
  e2e_required+=(TestOnNextFrameInWindow)
fi
if [[ -f e2e/on_next_frame_wayland_test.go ]]; then
  e2e_parts+=(WaylandOnNextFrameInWindow)
  e2e_required+=(TestWaylandOnNextFrameInWindow)
fi
if [[ -f e2e/wayland_linux_test.go ]]; then
  e2e_parts+=('Wayland(Backpressure|DesktopServices)')
  e2e_required+=(TestWaylandBackpressure TestWaylandDesktopServices)
fi
if [[ -f e2e/wayland_tray_panel_linux_test.go ]]; then
  e2e_parts+=(WaylandTrayPanelReopen)
  e2e_required+=(TestWaylandTrayPanelReopen)
fi
e2e_run="^Test($(IFS='|'; echo "${e2e_parts[*]}"))$"
strict_test -timeout 10m -tags ambi_wayland_test -run "$e2e_run" ./e2e/
linux_test_require_pass "$work/test.log" wayland-test ${e2e_required[@]+"${e2e_required[@]}"}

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
  linux_stop_all_bg
  start_weston 2
  linux_strict_go_test --prefix wayland-test --log "$work/test.log" \
    --require TestWaylandOutputScale \
    -- -timeout 2m -tags ambi_wayland_test -run '^TestWaylandOutputScale$' ./e2e/
fi
