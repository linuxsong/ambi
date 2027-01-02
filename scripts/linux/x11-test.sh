#!/usr/bin/env bash
# Run the real-X11 tests of internal/platform/x11 against a private Xorg
# (dummy video driver, XTEST, authenticated, no TCP).
# Debian/Ubuntu packages: xserver-xorg-core, xserver-xorg-video-dummy,
# xauth, x11-utils, libxtst6. Install openbox for a second pass of the
# title bar tests with a window manager. AMBI_X11_OPENBOX=0 skips that pass.
#
#   scripts/linux/x11-test.sh [go test flags...]        default: -v
#
# From macOS or Linux inside the IME container (private Xorg + Openbox):
#   scripts/linux/container-test.sh x11-wm
# Set AMBI_X11_GPU=1 to also run the wgpu/lavapipe surface smoke test
# (needs AMBI_WGPU_LIB or WGPU_NATIVE_LIB and a Vulkan ICD).
# Set AMBI_X11_ONLY_WM=1 to skip pass 1 and run only the Openbox WM tests.
set -euo pipefail
cd "$(dirname "$0")/../.."
# shellcheck source=scripts/lib/linux-test-helpers.sh
source scripts/lib/linux-test-helpers.sh
linux_test_init_env
if [[ ${AMBI_X11_ONLY_WM:-0} == 1 ]]; then
  if [[ ${AMBI_X11_OPENBOX:-1} == 0 ]]; then
    echo "x11-test: AMBI_X11_ONLY_WM=1 conflicts with AMBI_X11_OPENBOX=0" >&2
    exit 2
  fi
  if [[ -n ${AMBI_X11_PKGS:-} ]]; then
    echo "x11-test: AMBI_X11_ONLY_WM=1 conflicts with AMBI_X11_PKGS=$AMBI_X11_PKGS" >&2
    exit 1
  fi
fi
for tool in Xorg xauth xdpyinfo; do
  command -v "$tool" >/dev/null || { echo "x11-test: $tool not installed" >&2; exit 2; }
done

work=$(linux_test_mktemp_dir x11)
trap 'linux_cleanup_workdir "${work:-}"' EXIT

cat >"$work/xorg.conf" <<'EOF'
Section "ServerFlags"
    Option "AutoAddDevices" "false"
    Option "AutoEnableDevices" "false"
    Option "AutoAddGPU" "false"
    Option "DontVTSwitch" "true"
EndSection
Section "Device"
    Identifier "dummy-device"
    Driver "dummy"
    VideoRam 256000
EndSection
Section "Monitor"
    Identifier "dummy-monitor"
    HorizSync 5.0-1000.0
    VertRefresh 5.0-200.0
    Modeline "1024x768" 65.00 1024 1048 1184 1344 768 771 777 806 -hsync -vsync
EndSection
Section "Screen"
    Identifier "dummy-screen"
    Device "dummy-device"
    Monitor "dummy-monitor"
    DefaultDepth 24
    SubSection "Display"
        Depth 24
        Modes "1024x768"
    EndSubSection
EndSection
Section "ServerLayout"
    Identifier "dummy-layout"
    Screen "dummy-screen"
EndSection
EOF
mkdir "$work/empty"

display=$(alloc_x_display x11-test)
auth="$work/Xauthority"
touch "$auth"
xauth -q -f "$auth" add "$display" . "$(od -An -N16 -tx1 /dev/urandom | tr -d ' \n')"

Xorg "$display" -config "$work/xorg.conf" -configdir "$work/empty" -nolisten tcp -auth "$auth" \
  -noreset -novtswitch -sharevts -logfile "$work/xorg.log" >"$work/xorg.out" 2>&1 &
xpid=$!
linux_register_bg_pid "$xpid"
export DISPLAY=$display XAUTHORITY=$auth
if ! linux_wait_bg_ready "$xpid" 200 0.05 xdpyinfo; then
  echo "x11-test: private Xorg did not start" >&2
  [[ -r $work/xorg.out ]] && cat "$work/xorg.out" >&2 || true
  [[ -r $work/xorg.log ]] && cat "$work/xorg.log" >&2 || true
  exit 1
fi

export AMBI_X11_TESTS=1 CGO_ENABLED=0
unset AMBI_X11_TEST_WM
tags=()
if [[ ${AMBI_X11_GPU:-} == 1 ]]; then
  tags=(-tags ambigpu)
  export AMBI_WGPU_LIB=${AMBI_WGPU_LIB:-${WGPU_NATIVE_LIB:-}}
fi
[[ $# -gt 0 ]] || set -- -v
if [[ ${AMBI_X11_ONLY_WM:-0} != 1 ]]; then
  # AMBI_X11_PKGS selects other packages, e.g. ./e2e with AMBI_GUI_TESTS=1.
  pass1_log="$work/x11-pass1.log"
  if [[ -n ${AMBI_X11_PKGS:-} ]]; then
    extra_pkgs=()
    had_noglob=0
    [[ $- == *f* ]] && had_noglob=1
    set -f
    # shellcheck disable=SC2206
    extra_pkgs=($AMBI_X11_PKGS)
    if [[ $had_noglob == 0 ]]; then
      set +f
    fi
    if [[ ${extra_pkgs+x} != x ]]; then
      echo "x11-test: AMBI_X11_PKGS resolved to no packages" >&2
      exit 1
    fi
    linux_strict_go_test --prefix x11-test --log "$pass1_log" \
      --skip-msg "required tests skipped in $AMBI_X11_PKGS" \
      -- ${tags[@]+"${tags[@]}"} "$@" ${extra_pkgs[@]+"${extra_pkgs[@]}"}
    exit 0
  fi
  linux_run_go_test_logged --prefix x11-test --log "$pass1_log" --no-v \
    -- ${tags[@]+"${tags[@]}"} "$@" ./internal/platform/x11/
  if [[ ${AMBI_X11_GPU:-0} == 1 && ${AMBI_GUI_TESTS:-0} == 1 ]]; then
    if [[ -f e2e/hello_window_test.go ]]; then
      AMBI_WINDOW_BACKEND=x11 AMBI_E2E_STRICT_IDLE=1 \
        linux_strict_go_test --prefix x11-test --log "$work/x11-hello.log" \
        --skip-msg "TestHelloInWindow reported SKIP or no tests" \
        --require TestHelloInWindow/agent \
        --require TestHelloInWindow/default-cold-start \
        -- ${tags[@]+"${tags[@]}"} -v -run '^TestHelloInWindow$' ./e2e/
    fi
    if [[ -f e2e/on_next_frame_test.go ]]; then
      AMBI_WINDOW_BACKEND=x11 AMBI_E2E_STRICT_IDLE=1 \
        linux_strict_go_test --prefix x11-test --log "$work/x11-on-next-frame.log" \
        --skip-msg "TestOnNextFrameInWindow did not report non-skipped PASS" \
        --require TestOnNextFrameInWindow \
        -- ${tags[@]+"${tags[@]}"} -v -run '^TestOnNextFrameInWindow$' ./e2e/
    fi
  fi
  linux_test_check_no_empty "$pass1_log" x11-test "no tests matched in ./internal/platform/x11/"
  if [[ ${AMBI_X11_STRICT:-0} == 1 ]]; then
    if [[ ${AMBI_X11_GPU:-0} == 1 ]]; then
      if grep -E '^[[:space:]]*--- SKIP:' "$pass1_log" | grep -vE '^--- SKIP: TestX11(TitleBar|Geometry)WithWM \('; then
        echo "x11-test: unexpected skipped tests in strict X11 pass" >&2
        exit 1
      fi
    else
      if grep -E '^[[:space:]]*--- SKIP:' "$pass1_log" | grep -vE '^--- SKIP: (TestX11(TitleBar|Geometry)WithWM|TestX11.*GPU|TestX11WGPU) \('; then
        echo "x11-test: unexpected skipped tests in strict X11 pass" >&2
        exit 1
      fi
    fi
  fi
fi

if [[ ${AMBI_X11_OPENBOX:-1} == 0 ]]; then
  if [[ ${AMBI_X11_STRICT:-0} == 1 ]]; then
    echo "x11-test: Openbox disabled under strict mode (TestX11TitleBarWithWM and TestX11GeometryWithWM not run)" >&2
    exit 2
  fi
  echo "x11-test: skipping window-manager tests (AMBI_X11_OPENBOX=0)"
  exit 0
fi
if ! command -v openbox >/dev/null; then
  echo "x11-test: openbox not installed; TestX11TitleBarWithWM and TestX11GeometryWithWM could not run" >&2
  exit 2
fi

# The empty <mouse> section clears all of Openbox's default mouse bindings.
# The default Client-context Press->Focus bindings install synchronous passive
# button grabs on client windows, and with XTest input the second click of a
# title-bar double click was lost in 34 of 210 runs (D3406). The tests
# decorate client-side and do not rely on click-to-focus, so no binding is
# needed. Only this Openbox pass (AMBI_X11_OPENBOX=1) uses this config.
cat >"$work/openbox.xml" <<'EOF'
<openbox_config xmlns="http://openbox.org/3.4/rc"><mouse></mouse></openbox_config>
EOF
openbox --config-file "$work/openbox.xml" >"$work/openbox.log" 2>&1 &
wmpid=$!
linux_register_bg_pid "$wmpid"
wm_ready() {
  xprop -root _NET_SUPPORTING_WM_CHECK 2>/dev/null | grep -q 'window id # 0x[1-9a-f]'
}
if ! linux_wait_bg_ready "$wmpid" 200 0.05 wm_ready; then
  echo "x11-test: Openbox did not publish its supporting window" >&2
  [[ -r $work/openbox.log ]] && cat "$work/openbox.log" >&2 || true
  exit 1
fi
echo "x11-test: testing client-side decorations with $(openbox --version | head -n 1)"
AMBI_X11_TEST_WM=1 \
  linux_strict_go_test --prefix x11-test --log "$work/x11-wm.log" \
  --skip-msg "WM test skipped under Openbox" \
  --require TestX11TitleBarWithWM \
  --require TestX11GeometryWithWM \
  -- ${tags[@]+"${tags[@]}"} "$@" -run '^TestX11(TitleBar|Geometry)WithWM$' ./internal/platform/x11/
