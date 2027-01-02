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
# shellcheck source=scripts/lib/linux-test-helpers.sh
source scripts/lib/linux-test-helpers.sh
linux_test_init_env
export AMBI_WGPU_LIB=${AMBI_WGPU_LIB:-$PWD/third_party/wgpu/linux-$arch/libwgpu_native.so}
accesskit=${AMBI_ACCESSKIT_LIB:-$PWD/third_party/accesskit/linux-$arch/libaccesskit.so}
[[ -r $AMBI_WGPU_LIB ]] || { echo "wpe-e2e-test: missing wgpu library at $AMBI_WGPU_LIB" >&2; exit 2; }
[[ -r $accesskit ]] || { echo "wpe-e2e-test: missing AccessKit library at $accesskit" >&2; exit 2; }

if [[ -z ${VK_DRIVER_FILES:-} ]]; then
  icds=(/usr/share/vulkan/icd.d/lvp_icd*.json)
  [[ ${icds+x} == x && -r ${icds[0]} ]] || { echo "wpe-e2e-test: lavapipe ICD not found" >&2; exit 2; }
  export VK_DRIVER_FILES=${icds[0]}
elif [[ ! -r $VK_DRIVER_FILES ]]; then
  echo "wpe-e2e-test: lavapipe ICD not readable at $VK_DRIVER_FILES" >&2
  exit 2
fi
export VK_ICD_FILENAMES=${VK_ICD_FILENAMES:-$VK_DRIVER_FILES}

for fixture_dir in e2e/testdata/webview_composited e2e/testdata/webview_stage3; do
  if [[ ! -d $fixture_dir ]]; then
    echo "wpe-e2e-test: missing WebView fixture directory $fixture_dir" >&2
    exit 2
  fi
done
export CGO_ENABLED=0 GSETTINGS_BACKEND=memory AMBI_GUI_TESTS=1 AMBI_WPE_GUI_STRICT=1

work=$(linux_test_mktemp_dir wpe)
trap 'linux_cleanup_workdir "${work:-}"' EXIT

mkdir -p "$work/bins"
go build -o "$work/bins/e2e_testdata_webview_composited" ./e2e/testdata/webview_composited
go build -o "$work/bins/e2e_testdata_webview_stage3" ./e2e/testdata/webview_stage3
export AMBI_E2E_BIN="$work/bins"

rc=0
echo "=== [1/5] internal/platform/linuxwpe real WPE integration suite ==="
if linux_strict_go_test --prefix wpe-e2e-test --log "$work/wpe-unit.log" \
  --timeout 300s \
  --require TestWPERenderPixelsAndHiDPI \
  -- ./internal/platform/linuxwpe; then
  linux_test_record_step "linuxwpe-integration" "PASS"
else
  linux_test_record_step "linuxwpe-integration" "FAIL"
  rc=1
fi

export XDG_RUNTIME_DIR="$work/wl" WAYLAND_DISPLAY="ambi-wpe-e2e"
mkdir -m 700 -p "$XDG_RUNTIME_DIR"
unset DISPLAY WAYLAND_SOCKET
weston --backend=headless --renderer=pixman --width=800 --height=600 --scale=1 \
  --refresh-rate=60000 --fake-seat --no-config --idle-time=0 \
  --socket="$WAYLAND_DISPLAY" --log="$work/weston.log" &
bg_pid=$!
linux_register_bg_pid "$bg_pid"
if ! linux_wait_bg_ready "$bg_pid" 100 0.05 test -S "$XDG_RUNTIME_DIR/$WAYLAND_DISPLAY"; then
  echo "wpe-e2e-test: weston failed to become ready ($XDG_RUNTIME_DIR/$WAYLAND_DISPLAY)" >&2
  [[ -r $work/weston.log ]] && cat "$work/weston.log" >&2 || true
  linux_stop_all_bg
  linux_test_record_step "wayland-atspi" "FAIL (weston failed to start)"
  linux_test_record_step "wayland-e2e" "FAIL (weston failed to start)"
  rc=1
else
  echo "=== [2/5] Wayland (Weston headless) AT-SPI + AccessKit coexistence ==="
  if timeout 45s dbus-run-session -- python3 -u scripts/linux/wpe-atspi-test.py \
    --backend wayland "$work/bins/e2e_testdata_webview_stage3" "$accesskit"; then
    linux_test_record_step "wayland-atspi" "PASS"
  else
    linux_test_record_step "wayland-atspi" "FAIL"
    rc=1
  fi

  echo "=== [3/5] Wayland (Weston headless) real-window composited & fallback e2e ==="
  if AMBI_WINDOW_BACKEND=wayland linux_strict_go_test --prefix wpe-e2e-test \
    --log "$work/wpe-wl-e2e.log" --timeout 60s \
    --require TestGUIWebViewLinuxComposited \
    --require TestGUIWebViewLinuxFallback \
    -- -run '^TestGUIWebViewLinux(Composited|Fallback)$' ./e2e; then
    linux_test_record_step "wayland-e2e" "PASS"
  else
    linux_test_record_step "wayland-e2e" "FAIL"
    rc=1
  fi
  linux_stop_all_bg
fi

unset WAYLAND_DISPLAY WAYLAND_SOCKET
display=""
if ! display=$(alloc_x_display wpe-e2e-test); then
  linux_test_record_step "x11-atspi" "FAIL (no free X11 display)"
  linux_test_record_step "x11-e2e" "FAIL (no free X11 display)"
  rc=1
else
  Xvfb "$display" -screen 0 800x600x24 -noreset >"$work/xvfb.log" 2>&1 &
  bg_pid=$!
  linux_register_bg_pid "$bg_pid"
  export DISPLAY="$display"
  if ! linux_wait_bg_ready "$bg_pid" 100 0.05 xdpyinfo -display "$display"; then
    echo "wpe-e2e-test: Xvfb failed to become ready ($display)" >&2
    [[ -r $work/xvfb.log ]] && cat "$work/xvfb.log" >&2 || true
    linux_stop_all_bg
    linux_test_record_step "x11-atspi" "FAIL (Xvfb failed to start)"
    linux_test_record_step "x11-e2e" "FAIL (Xvfb failed to start)"
    rc=1
  else
    echo "=== [4/5] X11 (Xvfb) AT-SPI + AccessKit coexistence ==="
    if timeout 45s dbus-run-session -- python3 -u scripts/linux/wpe-atspi-test.py \
      --backend x11 "$work/bins/e2e_testdata_webview_stage3" "$accesskit"; then
      linux_test_record_step "x11-atspi" "PASS"
    else
      linux_test_record_step "x11-atspi" "FAIL"
      rc=1
    fi

    echo "=== [5/5] X11 (Xvfb) real-window composited, fallback, <select>, context-menu & input e2e ==="
    if AMBI_WINDOW_BACKEND=x11 linux_strict_go_test --prefix wpe-e2e-test \
      --log "$work/wpe-x11-e2e.log" --timeout 60s \
      --require TestGUIWebViewLinuxComposited \
      --require TestGUIWebViewLinuxFallback \
      --require TestGUIWebViewLinuxPopupsAndInput \
      -- -run '^TestGUIWebViewLinux' ./e2e; then
      linux_test_record_step "x11-e2e" "PASS"
    else
      linux_test_record_step "x11-e2e" "FAIL"
      rc=1
    fi
    linux_stop_all_bg
  fi
fi

linux_test_print_summary wpe-e2e-test
exit "$rc"
