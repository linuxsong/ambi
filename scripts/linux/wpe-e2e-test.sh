#!/usr/bin/env bash
# Unattended Linux WPEPlatform 2.54.3+ WebView verification runner (ADR-090).
# Runs:
#   1. Real WPE 2.54.3+ integration suite (internal/platform/linuxwpe).
#   2. Wayland (Weston headless) AccessKit + WPE AT-SPI coexistence and real-window e2e.
#   3. X11 (Xvfb) AccessKit + WPE AT-SPI coexistence and real-window popup/input/composited e2e.
#
# Requires: WPE WebKit 2.x (>= 2.54.3), weston, Xvfb, xdpyinfo, dbus-run-session,
# at-spi2-core, python3-gi/Atspi, lavapipe Vulkan ICD, wgpu-native, and AccessKit.
set -euo pipefail
cd "$(dirname "$0")/../.."

for tool in go weston Xvfb xdpyinfo dbus-run-session python3 timeout; do
  command -v "$tool" >/dev/null || { echo "wpe-e2e-test: $tool not installed" >&2; exit 2; }
done

# Keep a relative override valid when go test changes into a package directory.
if [[ ${AMBI_WPE_LIB:-} == */* && $AMBI_WPE_LIB != /* ]]; then
  export AMBI_WPE_LIB="$PWD/$AMBI_WPE_LIB"
fi
python3 - <<'PY' || exit 2
import ctypes
import os

# Match linuxwpe: only a failed dlopen permits trying the next SONAME.
override = os.environ.get("AMBI_WPE_LIB")
candidates = [override] if override else ["libWPEWebKit-2.0.so.1", "libWPEWebKit-2.0.so"]
errors = []
for name in candidates:
    try:
        lib = ctypes.CDLL(name)
        break
    except OSError as err:
        errors.append(str(err))
else:
    raise SystemExit("wpe-e2e-test: cannot load WPEPlatform: " + "; ".join(errors))

try:
    getattr(lib, "wpe_display_get_default")
    version = (lib.webkit_get_major_version(), lib.webkit_get_minor_version(), lib.webkit_get_micro_version())
except AttributeError as err:
    raise SystemExit(f"wpe-e2e-test: {name} lacks a required WPEPlatform symbol: {err}")
if version[0] != 2 or version < (2, 54, 3):
    found = ".".join(map(str, version))
    raise SystemExit(f"wpe-e2e-test: {name} has version {found}, need WPEPlatform 2.x >= 2.54.3")
PY

arch=$(go env GOARCH)
export AMBI_WGPU_LIB=${AMBI_WGPU_LIB:-$PWD/third_party/wgpu/linux-$arch/libwgpu_native.so}
accesskit=${AMBI_ACCESSKIT_LIB:-$PWD/third_party/accesskit/linux-$arch/libaccesskit.so}
[[ -r $AMBI_WGPU_LIB ]] || { echo "wpe-e2e-test: missing wgpu library at $AMBI_WGPU_LIB" >&2; exit 2; }
[[ -r $accesskit ]] || { echo "wpe-e2e-test: missing AccessKit library at $accesskit" >&2; exit 2; }

icds=(/usr/share/vulkan/icd.d/lvp_icd*.json)
[[ ${#icds[@]} -ge 1 && -r ${icds[0]} ]] || { echo "wpe-e2e-test: lavapipe ICD not found" >&2; exit 2; }
export VK_DRIVER_FILES=${icds[0]} VK_ICD_FILENAMES=${icds[0]}
export CGO_ENABLED=0 GSETTINGS_BACKEND=memory AMBI_GUI_TESTS=1 AMBI_WPE_GUI_STRICT=1

work=$(mktemp -d)
bg_pid=
stop_bg() {
  if [[ -n $bg_pid ]]; then
    kill "$bg_pid" 2>/dev/null || true
    wait "$bg_pid" 2>/dev/null || true
    bg_pid=
  fi
}
cleanup() { stop_bg; rm -rf "$work"; }
trap cleanup EXIT

mkdir -p "$work/bins"
go build -buildvcs=false -o "$work/bins/e2e_testdata_webview_composited" ./e2e/testdata/webview_composited
go build -buildvcs=false -o "$work/bins/e2e_testdata_webview_stage3" ./e2e/testdata/webview_stage3
export AMBI_E2E_BIN="$work/bins"

strict_wpe_go_test() {
  local log_name=$1
  shift
  if ! "$@" 2>&1 | tee "$work/$log_name"; then
    return 1
  fi
  if grep -qE '^--- SKIP|^    --- SKIP|warning: no tests to run|\[no tests to run\]' "$work/$log_name"; then
    echo "wpe-e2e-test: required tests skipped ($log_name)" >&2
    return 1
  fi
}

rc=0
echo "=== [1/5] internal/platform/linuxwpe real WPE integration suite ==="
strict_wpe_go_test wpe-unit.log timeout 300s go test -v -count=1 ./internal/platform/linuxwpe || rc=1

echo "=== [2/5] Wayland (Weston headless) AT-SPI + AccessKit coexistence ==="
export XDG_RUNTIME_DIR="$work/wl" WAYLAND_DISPLAY="ambi-wpe-e2e"
mkdir -m 700 -p "$XDG_RUNTIME_DIR"
unset DISPLAY WAYLAND_SOCKET
weston --backend=headless --renderer=pixman --width=800 --height=600 --scale=1 \
  --refresh-rate=60000 --fake-seat --no-config --idle-time=0 \
  --socket="$WAYLAND_DISPLAY" --log="$work/weston.log" &
bg_pid=$!
for _ in $(seq 1 100); do [[ -S "$XDG_RUNTIME_DIR/$WAYLAND_DISPLAY" ]] && break; sleep 0.05; done
if [[ ! -S "$XDG_RUNTIME_DIR/$WAYLAND_DISPLAY" ]]; then
  echo "wpe-e2e-test: weston failed to become ready ($XDG_RUNTIME_DIR/$WAYLAND_DISPLAY)" >&2
  cat "$work/weston.log" >&2 || true
  exit 1
fi
timeout 45s dbus-run-session -- python3 -u scripts/linux/wpe-atspi-test.py \
  --backend wayland "$work/bins/e2e_testdata_webview_stage3" "$accesskit" || rc=1

echo "=== [3/5] Wayland (Weston headless) real-window composited & fallback e2e ==="
AMBI_WINDOW_BACKEND=wayland strict_wpe_go_test wpe-wl-e2e.log timeout 60s go test -v -count=1 \
  -run '^TestGUIWebViewLinux(Composited|Fallback)$' ./e2e || rc=1
stop_bg

echo "=== [4/5] X11 (Xvfb) AT-SPI + AccessKit coexistence ==="
unset WAYLAND_DISPLAY WAYLAND_SOCKET
display=":97"
Xvfb "$display" -screen 0 800x600x24 -noreset >"$work/xvfb.log" 2>&1 &
bg_pid=$!
export DISPLAY="$display"
for _ in $(seq 1 100); do xdpyinfo -display "$display" >/dev/null 2>&1 && break; sleep 0.05; done
if ! xdpyinfo -display "$display" >/dev/null 2>&1; then
  echo "wpe-e2e-test: Xvfb failed to become ready ($display)" >&2
  cat "$work/xvfb.log" >&2 || true
  exit 1
fi
timeout 45s dbus-run-session -- python3 -u scripts/linux/wpe-atspi-test.py \
  --backend x11 "$work/bins/e2e_testdata_webview_stage3" "$accesskit" || rc=1

echo "=== [5/5] X11 (Xvfb) real-window composited, fallback, <select>, context-menu & input e2e ==="
AMBI_WINDOW_BACKEND=x11 strict_wpe_go_test wpe-x11-e2e.log timeout 60s go test -v -count=1 \
  -run '^TestGUIWebViewLinux' ./e2e || rc=1
stop_bg

exit "$rc"
