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
export AMBI_GPU_ERROR_DIALOG="${AMBI_GPU_ERROR_DIALOG:-0}"
cd "$(dirname "$0")/../.."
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

work=$(mktemp -d "${TMPDIR:-/tmp}/ambi-x11.XXXXXX")
xpid=
wmpid=
cleanup() {
  if [[ -n $wmpid ]]; then kill "$wmpid" 2>/dev/null || true; wait "$wmpid" 2>/dev/null || true; fi
  if [[ -n $xpid ]]; then kill "$xpid" 2>/dev/null || true; wait "$xpid" 2>/dev/null || true; fi
  rm -rf "$work"
}
trap cleanup EXIT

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

display=
for i in $(seq 90 199); do
  if [[ ! -e /tmp/.X$i-lock && ! -e /tmp/.X11-unix/X$i ]]; then display=:$i; break; fi
done
[[ -n $display ]] || { echo "x11-test: no free display number" >&2; exit 2; }
auth="$work/Xauthority"
touch "$auth"
xauth -q -f "$auth" add "$display" . "$(od -An -N16 -tx1 /dev/urandom | tr -d ' \n')"

Xorg "$display" -config "$work/xorg.conf" -configdir "$work/empty" -nolisten tcp -auth "$auth" \
  -noreset -novtswitch -sharevts -logfile "$work/xorg.log" >"$work/xorg.out" 2>&1 &
xpid=$!
export DISPLAY=$display XAUTHORITY=$auth
for _ in $(seq 1 200); do
  xdpyinfo >/dev/null 2>&1 && break
  kill -0 "$xpid" 2>/dev/null || break
  sleep 0.05
done
if ! xdpyinfo >/dev/null 2>&1; then
  echo "x11-test: private Xorg did not start" >&2
  cat "$work/xorg.out" "$work/xorg.log" >&2 || true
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
pkg_pattern_matches_e2e() {
  AMBI_PKG_PAT=$1 AMBI_PKG_MOD=$2 AMBI_PKG_PWD=$(pwd) AMBI_PKG_RPWD=$(pwd -P) awk '
  function clean_path(p, is_abs,    n, raw, i, seg, depth, parts, out) {
    n = split(p, raw, "/")
    depth = 0
    for (i = 1; i <= n; i++) {
      seg = raw[i]
      if (seg == "" || seg == ".") continue
      if (seg == "..") {
        if (depth > 0 && parts[depth] != "..") {
          depth--
        } else if (!is_abs) {
          parts[++depth] = ".."
        }
        continue
      }
      parts[++depth] = seg
    }
    if (depth == 0) return is_abs ? "/" : "."
    out = parts[1]
    for (i = 2; i <= depth; i++) out = out "/" parts[i]
    return is_abs ? "/" out : out
  }
  function pattern_to_re(norm,    trailing, re, len, i, c) {
    trailing = 0
    if (length(norm) >= 4 && substr(norm, length(norm) - 3) == "/...") {
      trailing = 1
      norm = substr(norm, 1, length(norm) - 4)
    }
    re = ""
    len = length(norm)
    for (i = 1; i <= len; ) {
      if (substr(norm, i, 3) == "...") {
        re = re ".*"
        i += 3
        continue
      }
      c = substr(norm, i, 1)
      if (index("\\^$.*+?()[]{}|", c) > 0) re = re "\\" c
      else re = re c
      i++
    }
    if (trailing) re = re "(/.*)?"
    return "^" re "$"
  }
  BEGIN {
    pat = ENVIRON["AMBI_PKG_PAT"]
    mod = ENVIRON["AMBI_PKG_MOD"]
    if (pat == "") exit 1
    is_abs = (substr(pat, 1, 1) == "/")
    if (!is_abs) {
      gsub(/\\/, "/", pat)
      if (substr(pat, 1, 1) == "/") is_abs = 1
    }
    is_local = (!is_abs && (pat == "." || pat == ".." || substr(pat, 1, 2) == "./" || substr(pat, 1, 3) == "../"))
    clean = clean_path(pat, is_abs)
    if (!is_abs && !is_local && (clean == "all" || clean == "work")) exit 0
    if (is_abs || is_local) {
      roots[1] = clean_path(ENVIRON["AMBI_PKG_PWD"], 1)
      roots[2] = clean_path(ENVIRON["AMBI_PKG_RPWD"], 1)
      for (r = 1; r <= 2; r++) {
        root = roots[r]
        if (root == "" || root == "/") continue
        if (is_local) {
          abs_pat = (clean == ".") ? root : clean_path(root "/" clean, 1)
        } else {
          abs_pat = clean
        }
        re = pattern_to_re(abs_pat)
        if ((root "/e2e") ~ re) exit 0
      }
      exit 1
    }
    re = pattern_to_re(clean)
    if ("e2e" ~ re) exit 0
    if (mod != "" && (mod "/e2e") ~ re) exit 0
    if ("github.com/linuxsong/ambi/e2e" ~ re) exit 0
    exit 1
  }'
}

if [[ ${AMBI_X11_ONLY_WM:-0} != 1 ]]; then
  # AMBI_X11_PKGS selects other packages, e.g. ./e2e with AMBI_GUI_TESTS=1.
  pkgs_include_e2e=0
  if [[ -n ${AMBI_X11_PKGS:-} ]]; then
    x11_module=""
    if [[ -f go.mod ]]; then
      x11_module=$(awk '/^module[[:space:]]+/ {print $2; exit}' go.mod)
    fi
    x11_module=${x11_module:-github.com/linuxsong/ambi}
    for pkg_tok in $AMBI_X11_PKGS; do
      if pkg_pattern_matches_e2e "$pkg_tok" "$x11_module"; then
        pkgs_include_e2e=1
      fi
    done
    if ((!pkgs_include_e2e)) && [[ -f go.mod ]]; then
      # shellcheck disable=SC2086
      x11_list=$(go list ${tags[@]+"${tags[@]}"} -- $AMBI_X11_PKGS 2>/dev/null || true)
      if grep -Fqx -- "$x11_module/e2e" <<<"$x11_list"; then
        pkgs_include_e2e=1
      fi
    fi
  fi
  if ((pkgs_include_e2e)); then
    if [[ ! -d e2e || ! -f e2e/hello_window_test.go || ! -f e2e/idle_window_test.go ]]; then
      echo "x11-test: missing required e2e suite (e2e/, e2e/hello_window_test.go, e2e/idle_window_test.go)" >&2
      exit 1
    fi
  fi
  has_run_filter=0
  has_verbose=0
  strip_matching_quotes() {
    local v=$1
    if [[ ${#v} -ge 2 && $v == \"*\" ]]; then
      v=${v#\"}
      v=${v%\"}
    elif [[ ${#v} -ge 2 && $v == \'*\' ]]; then
      v=${v#\'}
      v=${v%\'}
    fi
    printf '%s' "$v"
  }
  scan_test_flags() {
    local unquote=$1
    shift
    local expect_run_val=0 tok val
    for tok in "$@"; do
      if ((unquote)); then
        tok=$(strip_matching_quotes "$tok")
      fi
      if ((expect_run_val)); then
        val=$tok
        if ((unquote)); then
          val=$(strip_matching_quotes "$val")
        fi
        if [[ -n $val ]]; then
          has_run_filter=1
        else
          has_run_filter=0
        fi
        expect_run_val=0
        continue
      fi
      case "$tok" in
        --)
          break
          ;;
        -run|--run|-test.run|--test.run)
          expect_run_val=1
          ;;
        -run=*|--run=*|-test.run=*|--test.run=*)
          val=${tok#*=}
          if ((unquote)); then
            val=$(strip_matching_quotes "$val")
          fi
          if [[ -n $val ]]; then
            has_run_filter=1
          else
            has_run_filter=0
          fi
          ;;
        -v|--v|-v=true|--v=true|-test.v|--test.v|-test.v=true|--test.v=true)
          has_verbose=1
          ;;
      esac
    done
    if ((expect_run_val)); then
      has_run_filter=0
    fi
  }
  if [[ -n ${GOFLAGS:-} ]]; then
    set -f
    # shellcheck disable=SC2206
    gf_tokens=($GOFLAGS)
    set +f
    scan_test_flags 1 ${gf_tokens[@]+"${gf_tokens[@]}"}
  fi
  scan_test_flags 0 "$@"
  extra_pass1_args=()
  if ((pkgs_include_e2e && !has_run_filter && !has_verbose)); then
    extra_pass1_args=(-v)
  fi
  pass1_log="$work/x11-pass1.log"
  # shellcheck disable=SC2086
  if ! go test -p 1 -count=1 ${tags[@]+"${tags[@]}"} ${extra_pass1_args[@]+"${extra_pass1_args[@]}"} "$@" ${AMBI_X11_PKGS:-./internal/platform/x11/} 2>&1 | tee "$pass1_log"; then
    exit 1
  fi
  if [[ -n ${AMBI_X11_PKGS:-} ]]; then
    if grep -qE '^--- SKIP|^    --- SKIP|warning: no tests to run|\[no tests to run\]' "$pass1_log"; then
      echo "x11-test: required tests skipped in $AMBI_X11_PKGS" >&2
      exit 1
    fi
    if ((pkgs_include_e2e && !has_run_filter)); then
      for req_sub in agent default-cold-start; do
        if ! grep -qE "^[[:space:]]*--- PASS: TestHelloInWindow/$req_sub([[:space:]]|\\(|$)" "$pass1_log"; then
          echo "x11-test: TestHelloInWindow/$req_sub did not report PASS" >&2
          exit 1
        fi
      done
      if ! grep -qE '^--- PASS: TestIdleWindowZeroFrameAndZeroAlloc \(' "$pass1_log"; then
        echo "x11-test: TestIdleWindowZeroFrameAndZeroAlloc did not report PASS" >&2
        exit 1
      fi
      for req_sub in inline inline-redraw-control inline-alloc-control; do
        if ! grep -qE "^[[:space:]]*--- PASS: TestIdleWindowZeroFrameAndZeroAlloc/$req_sub([[:space:]]|\\(|$)" "$pass1_log"; then
          echo "x11-test: TestIdleWindowZeroFrameAndZeroAlloc/$req_sub did not report PASS" >&2
          exit 1
        fi
      done
    fi
    exit 0
  fi
  if [[ ${AMBI_X11_GPU:-0} == 1 && ${AMBI_GUI_TESTS:-0} == 1 ]]; then
    if [[ ! -d e2e || ! -f e2e/hello_window_test.go || ! -f e2e/idle_window_test.go ]]; then
      echo "x11-test: missing required e2e suite (e2e/, e2e/hello_window_test.go, e2e/idle_window_test.go)" >&2
      exit 1
    fi
    hello_log="$work/x11-hello.log"
    if ! AMBI_WINDOW_BACKEND=x11 AMBI_E2E_STRICT_IDLE=1 go test -p 1 -count=1 ${tags[@]+"${tags[@]}"} -v -run '^TestHelloInWindow$' ./e2e/ 2>&1 | tee "$hello_log"; then
      exit 1
    fi
    if grep -qE '^[[:space:]]*--- SKIP:|warning: no tests to run|\[no tests to run\]' "$hello_log"; then
      echo "x11-test: TestHelloInWindow reported SKIP or no tests" >&2
      exit 1
    fi
    for req_sub in agent default-cold-start; do
      if ! grep -qE "^[[:space:]]*--- PASS: TestHelloInWindow/$req_sub([[:space:]]|\\(|$)" "$hello_log"; then
        echo "x11-test: TestHelloInWindow/$req_sub did not report PASS" >&2
        exit 1
      fi
    done
    idle_log="$work/x11-idle.log"
    if ! AMBI_WINDOW_BACKEND=x11 AMBI_E2E_STRICT_IDLE=1 go test -p 1 -count=1 ${tags[@]+"${tags[@]}"} -v -run '^TestIdleWindowZeroFrameAndZeroAlloc$' ./e2e/ 2>&1 | tee "$idle_log"; then
      exit 1
    fi
    if grep -qE '^[[:space:]]*--- SKIP:|warning: no tests to run|\[no tests to run\]' "$idle_log"; then
      echo "x11-test: TestIdleWindowZeroFrameAndZeroAlloc reported SKIP or no tests" >&2
      exit 1
    fi
    if ! grep -qE '^--- PASS: TestIdleWindowZeroFrameAndZeroAlloc \(' "$idle_log"; then
      echo "x11-test: TestIdleWindowZeroFrameAndZeroAlloc did not report PASS" >&2
      exit 1
    fi
    for req_sub in inline inline-redraw-control inline-alloc-control; do
      if ! grep -qE "^[[:space:]]*--- PASS: TestIdleWindowZeroFrameAndZeroAlloc/$req_sub([[:space:]]|\\(|$)" "$idle_log"; then
        echo "x11-test: TestIdleWindowZeroFrameAndZeroAlloc/$req_sub did not report PASS" >&2
        exit 1
      fi
    done
    if [[ -f e2e/on_next_frame_test.go ]]; then
      onf_log="$work/x11-on-next-frame.log"
      if ! AMBI_WINDOW_BACKEND=x11 AMBI_E2E_STRICT_IDLE=1 go test -p 1 -count=1 ${tags[@]+"${tags[@]}"} -v -run '^TestOnNextFrameInWindow$' ./e2e/ 2>&1 | tee "$onf_log"; then
        exit 1
      fi
      if grep -qE '^--- SKIP|^    --- SKIP|warning: no tests to run|\[no tests to run\]' "$onf_log" ||
        ! grep -qE '^--- PASS: TestOnNextFrameInWindow \(' "$onf_log"; then
        echo "x11-test: TestOnNextFrameInWindow did not report non-skipped PASS" >&2
        exit 1
      fi
    fi
  fi
  if grep -qE 'warning: no tests to run|\[no tests to run\]' "$pass1_log"; then
    echo "x11-test: no tests matched in ./internal/platform/x11/" >&2
    exit 1
  fi
  if [[ ${AMBI_X11_STRICT:-0} == 1 ]]; then
    if [[ ${AMBI_X11_GPU:-0} == 1 ]]; then
      if grep -E '^--- SKIP' "$pass1_log" | grep -vE '^--- SKIP: TestX11(TitleBar|Geometry)WithWM \('; then
        echo "x11-test: unexpected skipped tests in strict X11 pass" >&2
        exit 1
      fi
    else
      if grep -E '^--- SKIP' "$pass1_log" | grep -vE '^--- SKIP: (TestX11(TitleBar|Geometry)WithWM|TestX11.*GPU|TestX11WGPU) \('; then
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
wm_ready() {
  xprop -root _NET_SUPPORTING_WM_CHECK 2>/dev/null | grep -q 'window id # 0x[1-9a-f]'
}
for _ in $(seq 1 200); do
  wm_ready && break
  kill -0 "$wmpid" 2>/dev/null || break
  sleep 0.05
done
if ! wm_ready; then
  echo "x11-test: Openbox did not publish its supporting window" >&2
  cat "$work/openbox.log" >&2
  exit 1
fi
echo "x11-test: testing client-side decorations with $(openbox --version | head -n 1)"
wm_log="$work/x11-wm.log"
wm_args=("$@")
has_v=0
for a in "${wm_args[@]}"; do
  if [[ $a == -v || $a == -test.v || $a == -test.v=true ]]; then
    has_v=1
    break
  fi
done
if (( ! has_v )); then
  wm_args=(-v "${wm_args[@]}")
fi
if ! AMBI_X11_TEST_WM=1 go test -p 1 -count=1 ${tags[@]+"${tags[@]}"} "${wm_args[@]}" -run '^TestX11(TitleBar|Geometry)WithWM$' ./internal/platform/x11/ 2>&1 | tee "$wm_log"; then
  exit 1
fi
if grep -qE '^--- SKIP|^    --- SKIP|warning: no tests to run|\[no tests to run\]' "$wm_log"; then
  echo "x11-test: WM test skipped under Openbox" >&2
  exit 1
fi
for wm_test in TestX11TitleBarWithWM TestX11GeometryWithWM; do
  if ! grep -qE "^--- PASS: $wm_test \\(" "$wm_log"; then
    echo "x11-test: $wm_test did not report PASS under Openbox" >&2
    exit 1
  fi
done
