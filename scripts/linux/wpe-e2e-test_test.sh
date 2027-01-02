#!/usr/bin/env bash
# Run only the WPE preflight, with a fake dynamic loader and no display.
set -euo pipefail
cd "$(dirname "$0")/../.."
work=$(mktemp -d "${TMPDIR:-/tmp}/ambi-preflight.XXXXXX")
trap 'rm -rf "$work"' EXIT
for bin in weston Xvfb xdpyinfo dbus-run-session timeout; do
  ln -s /usr/bin/false "$work/$bin"
done
# Stop at the first post-preflight command, before enabling GUI tests.
cat >"$work/go" <<'GO'
#!/bin/sh
[ "$1 $2" = "env GOARCH" ] || exit 99
exit 70
GO
chmod +x "$work/go"
cat >"$work/ctypes.py" <<'PY'
import os

class CDLL:
    def __init__(self, name):
        with open(os.environ["OPENED"], "a") as log:
            print(name, file=log)
        if os.environ["FOUND"] not in (name, "*"):
            raise OSError(name)
        major, minor, micro = map(int, os.environ["VERSION"].split("."))
        if os.environ["MISSING"] != "display":
            self.wpe_display_get_default = lambda: 1
        self.webkit_get_major_version = lambda: major
        self.webkit_get_minor_version = lambda: minor
        if os.environ["MISSING"] != "version":
            self.webkit_get_micro_version = lambda: micro
PY
export PATH="$work:$PATH" PYTHONPATH="$work" OPENED="$work/opened"
check() {
  local rc=0
  : >"$OPENED"
  AMBI_WPE_LIB="$1" FOUND="$2" VERSION="$3" MISSING="$4" \
    "$BASH" scripts/linux/wpe-e2e-test.sh >"$work/out" 2>&1 || rc=$?
  if [[ $rc != "$5" || $(paste -sd, "$OPENED") != "$6" ]]; then
    echo "preflight $* returned $rc and opened:" >&2
    cat "$OPENED" "$work/out" >&2
    exit 1
  fi
  if [[ $rc == 2 ]]; then grep -q 'wpe-e2e-test:' "$work/out"; fi
}

a=libWPEWebKit-2.0.so.1
b=libWPEWebKit-2.0.so
check '' '*' 2.54.3 '' 70 "$a"
check '' "$b" 2.55.0 '' 70 "$a,$b"
check '' none 2.54.3 '' 2 "$a,$b"
check '/my lib/wpe.so' '/my lib/wpe.so' 2.54.3 '' 70 '/my lib/wpe.so'
check './relative/wpe.so' '*' 2.54.4 '' 70 "$PWD/./relative/wpe.so"
check '/missing' "$a" 2.55.0 '' 2 '/missing'
check '' '*' 2.54.2 '' 2 "$a"
check '' '*' 3.0.0 '' 2 "$a"
check '' '*' 2.53.99 '' 2 "$a"
check '' '*' 2.54.3 display 2 "$a"
check '' '*' 2.54.3 version 2 "$a"
echo "WPE preflight tests: ok"

# --- Full runner mock tests (bash 3.2 compatible) ---
# Exercise post-preflight fixture checks, dynamic Xvfb display allocation,
# deeply nested SKIP detection, required PASS assertions, background daemon
# early exit on crash, and per-step PASS/FAIL summary reporting.
setup_mock_repo() {
  local repo=$1
  local with_fixtures=${2:-1}
  mkdir -p "$repo/scripts/linux" "$repo/scripts/lib" \
    "$repo/third_party/wgpu/linux-amd64" \
    "$repo/third_party/accesskit/linux-amd64"
  cp scripts/linux/wpe-e2e-test.sh "$repo/scripts/linux/wpe-e2e-test.sh"
  cp scripts/lib/linux-test-helpers.sh "$repo/scripts/lib/linux-test-helpers.sh"
  chmod +x "$repo/scripts/linux/wpe-e2e-test.sh" "$repo/scripts/lib/linux-test-helpers.sh"
  : >"$repo/third_party/wgpu/linux-amd64/libwgpu_native.so"
  : >"$repo/third_party/accesskit/linux-amd64/libaccesskit.so"
  cat >"$repo/scripts/linux/wpe-atspi-test.py" <<'PY'
import os, sys
with open(os.environ["MOCK_CALL_LOG"], "a") as f:
    f.write("atspi " + " ".join(sys.argv[1:]) + "\n")
if os.environ.get("MOCK_ATSPI_FAIL") == "1":
    sys.exit(1)
PY
  if [[ $with_fixtures == 1 ]]; then
    mkdir -p "$repo/e2e/testdata/webview_composited" "$repo/e2e/testdata/webview_stage3"
  fi
}

mock_bin="$work/mock-bin"
mkdir -p "$mock_bin"
fake_icd="$work/lvp_icd.json"
printf '{}\n' >"$fake_icd"
real_python3=$(python3 -c 'import sys; print(sys.executable)')

cat >"$mock_bin/timeout" <<'SH'
#!/usr/bin/env bash
shift
exec "$@"
SH
cat >"$mock_bin/dbus-run-session" <<'SH'
#!/usr/bin/env bash
if [[ ${1:-} == -- ]]; then shift; fi
exec "$@"
SH
cat >"$mock_bin/weston" <<SH
#!/usr/bin/env bash
printf 'weston %s\n' "\$*" >>"\$MOCK_CALL_LOG"
if [[ \${MOCK_WESTON_CRASH:-0} == 1 ]]; then
  echo "mock weston crashed immediately" >&2
  exit 1
fi
exec "$real_python3" -c '
import os, signal, socket, sys, time
signal.signal(signal.SIGTERM, lambda *_: sys.exit(0))
p = os.path.join(os.environ["XDG_RUNTIME_DIR"], os.environ["WAYLAND_DISPLAY"])
if os.path.exists(p):
    os.unlink(p)
s = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
s.bind(p)
s.listen(1)
time.sleep(30)
'
SH
cat >"$mock_bin/Xvfb" <<'SH'
#!/usr/bin/env bash
printf 'Xvfb %s\n' "$*" >>"$MOCK_CALL_LOG"
if [[ ${MOCK_XVFB_CRASH:-0} == 1 ]]; then
  echo "mock Xvfb crashed immediately" >&2
  exit 1
fi
: >"$MOCK_XVFB_READY"
exec sleep 30
SH
cat >"$mock_bin/xdpyinfo" <<'SH'
#!/usr/bin/env bash
printf 'xdpyinfo %s\n' "$*" >>"$MOCK_CALL_LOG"
if [[ ${MOCK_XVFB_CRASH:-0} == 1 || ! -f ${MOCK_XVFB_READY:-} ]]; then
  exit 1
fi
exit 0
SH
cat >"$mock_bin/go" <<'SH'
#!/usr/bin/env bash
if [[ ${1:-} == env && ${2:-} == GOARCH ]]; then
  echo amd64
  exit 0
fi
printf 'go GOFLAGS=[%s] DIALOG=[%s] %s\n' "${GOFLAGS:-}" "${AMBI_GPU_ERROR_DIALOG:-}" "$*" >>"$MOCK_CALL_LOG"
if [[ ${1:-} == build ]]; then
  out=""
  prev=""
  for a in "$@"; do
    if [[ $prev == -o ]]; then out=$a; fi
    prev=$a
  done
  printf '#!/usr/bin/env bash\nexit 0\n' >"$out"
  chmod +x "$out"
  exit 0
fi
if [[ ${1:-} == test ]]; then
  case "$*" in
    *"./internal/platform/linuxwpe"*)
      printf '%s' "${MOCK_UNIT_OUT:-}"
      exit "${MOCK_UNIT_RC:-0}"
      ;;
    *"TestGUIWebViewLinux(Composited|Fallback)"*)
      printf '%s' "${MOCK_WL_OUT:-}"
      exit "${MOCK_WL_RC:-0}"
      ;;
    *"TestGUIWebViewLinux"*)
      printf '%s' "${MOCK_X11_OUT:-}"
      exit "${MOCK_X11_RC:-0}"
      ;;
  esac
fi
exit 0
SH
chmod +x "$mock_bin"/*
ln -s "$real_python3" "$mock_bin/python3"

unit_pass=$'=== RUN   TestWPERenderPixelsAndHiDPI\n--- PASS: TestWPERenderPixelsAndHiDPI (0.01s)\nPASS\n'
wl_pass=$'=== RUN   TestGUIWebViewLinuxComposited\n--- PASS: TestGUIWebViewLinuxComposited (0.01s)\n=== RUN   TestGUIWebViewLinuxFallback\n--- PASS: TestGUIWebViewLinuxFallback (0.01s)\nPASS\n'
x11_pass=$'=== RUN   TestGUIWebViewLinuxComposited\n--- PASS: TestGUIWebViewLinuxComposited (0.01s)\n=== RUN   TestGUIWebViewLinuxFallback\n--- PASS: TestGUIWebViewLinuxFallback (0.01s)\n=== RUN   TestGUIWebViewLinuxPopupsAndInput\n--- PASS: TestGUIWebViewLinuxPopupsAndInput (0.01s)\nPASS\n'

# Restore original PATH (without preflight's failing stubs) before prepending mock_bin.
orig_path=${PATH#"$work":}

run_mock_wpe() {
  local repo=$1
  local out_file=$2
  local call_log=$3
  shift 3
  local xvfb_ready="$work/xvfb.ready"
  rm -f "$xvfb_ready"
  : >"$call_log"
  : >"$OPENED"
  local rc=0
  env \
    PATH="$mock_bin:$orig_path" \
    PYTHONPATH="$work" \
    TMPDIR="/tmp" \
    OPENED="$OPENED" \
    FOUND="*" \
    VERSION="2.54.3" \
    MISSING="" \
    VK_DRIVER_FILES="$fake_icd" \
    MOCK_CALL_LOG="$call_log" \
    MOCK_XVFB_READY="$xvfb_ready" \
    MOCK_UNIT_OUT="$unit_pass" \
    MOCK_WL_OUT="$wl_pass" \
    MOCK_X11_OUT="$x11_pass" \
    "$@" \
    "$BASH" "$repo/scripts/linux/wpe-e2e-test.sh" >"$out_file" 2>&1 || rc=$?
  return "$rc"
}

# 1. Missing e2e/testdata/webview_* fails cleanly after go env GOARCH.
repo_nofix="$work/repo-nofix"
setup_mock_repo "$repo_nofix" 0
rc=0
run_mock_wpe "$repo_nofix" "$work/nofix.out" "$work/nofix.calls" || rc=$?
if [[ $rc != 2 ]] || ! grep -q 'wpe-e2e-test: missing WebView fixture directory e2e/testdata/webview_composited' "$work/nofix.out"; then
  echo "missing-fixture case failed (rc=$rc):" >&2
  cat "$work/nofix.out" >&2
  exit 1
fi

# 2. Full 5-step PASS: dynamic Xvfb display, -p 1, GOFLAGS=-buildvcs=false, dialog=0, summary.
repo_ok="$work/repo-ok"
setup_mock_repo "$repo_ok" 1
# shellcheck source=scripts/lib/linux-test-helpers.sh
source scripts/lib/linux-test-helpers.sh
expected_disp=$(alloc_x_display wpe-test-check)
rc=0
run_mock_wpe "$repo_ok" "$work/ok.out" "$work/ok.calls" || rc=$?
if [[ $rc != 0 ]]; then
  echo "full-pass case failed (rc=$rc):" >&2
  cat "$work/ok.out" >&2
  exit 1
fi
grep -q "Xvfb $expected_disp " "$work/ok.calls" || { echo "expected dynamic Xvfb display $expected_disp:" >&2; cat "$work/ok.calls" >&2; exit 1; }
grep -q 'GOFLAGS=\[-buildvcs=false\] DIALOG=\[0\] test -p 1 -count=1 -v \./internal/platform/linuxwpe' "$work/ok.calls" || {
  echo "missing -p 1 / GOFLAGS / dialog default in go test:" >&2
  cat "$work/ok.calls" >&2
  exit 1
}
for want in \
  '=== wpe-e2e-test summary ===' \
  '\[1/5\] linuxwpe-integration: PASS' \
  '\[2/5\] wayland-atspi: PASS' \
  '\[3/5\] wayland-e2e: PASS' \
  '\[4/5\] x11-atspi: PASS' \
  '\[5/5\] x11-e2e: PASS' \
  'wpe-e2e-test: 5/5 passed, 0/5 failed'; do
  grep -qE "$want" "$work/ok.out" || { echo "full-pass summary missing $want:" >&2; cat "$work/ok.out" >&2; exit 1; }
done

# 3. Deeply nested SKIP (8+ spaces) fails its step while remaining steps run and summarize.
deep_skip_wl=$'=== RUN   TestGUIWebViewLinuxComposited\n        --- SKIP: TestGUIWebViewLinuxComposited/nested/leaf (0.00s)\n--- PASS: TestGUIWebViewLinuxComposited (0.01s)\n--- PASS: TestGUIWebViewLinuxFallback (0.01s)\nPASS\n'
rc=0
run_mock_wpe "$repo_ok" "$work/skip.out" "$work/skip.calls" MOCK_WL_OUT="$deep_skip_wl" || rc=$?
if [[ $rc != 1 ]]; then
  echo "deep-skip case rc=$rc want 1:" >&2
  cat "$work/skip.out" >&2
  exit 1
fi
for want in \
  'wpe-e2e-test: required tests skipped or did not run' \
  '\[1/5\] linuxwpe-integration: PASS' \
  '\[2/5\] wayland-atspi: PASS' \
  '\[3/5\] wayland-e2e: FAIL' \
  '\[4/5\] x11-atspi: PASS' \
  '\[5/5\] x11-e2e: PASS' \
  'wpe-e2e-test: 4/5 passed, 1/5 failed'; do
  grep -qE "$want" "$work/skip.out" || { echo "deep-skip summary missing $want:" >&2; cat "$work/skip.out" >&2; exit 1; }
done

# 4. Missing required PASS fails its step while remaining steps run and summarize.
miss_pass_x11=$'=== RUN   TestGUIWebViewLinuxComposited\n--- PASS: TestGUIWebViewLinuxComposited (0.01s)\n--- PASS: TestGUIWebViewLinuxFallback (0.01s)\nPASS\n'
rc=0
run_mock_wpe "$repo_ok" "$work/miss.out" "$work/miss.calls" MOCK_X11_OUT="$miss_pass_x11" || rc=$?
if [[ $rc != 1 ]]; then
  echo "missing-pass case rc=$rc want 1:" >&2
  cat "$work/miss.out" >&2
  exit 1
fi
for want in \
  'wpe-e2e-test: TestGUIWebViewLinuxPopupsAndInput did not report PASS' \
  '\[1/5\] linuxwpe-integration: PASS' \
  '\[3/5\] wayland-e2e: PASS' \
  '\[5/5\] x11-e2e: FAIL' \
  'wpe-e2e-test: 4/5 passed, 1/5 failed'; do
  grep -qE "$want" "$work/miss.out" || { echo "missing-pass summary missing $want:" >&2; cat "$work/miss.out" >&2; exit 1; }
done

# 5. Weston crash exits readiness wait early, still runs X11 steps, and prints full summary.
wl_t0=$("$real_python3" -c 'import time; print(time.monotonic())')
rc=0
run_mock_wpe "$repo_ok" "$work/wlcrash.out" "$work/wlcrash.calls" MOCK_WESTON_CRASH=1 || rc=$?
wl_t1=$("$real_python3" -c 'import time; print(time.monotonic())')
if [[ $rc != 1 ]] || ! "$real_python3" -c "import sys; sys.exit(0 if ($wl_t1 - $wl_t0) < 4.5 else 1)"; then
  echo "weston-crash case failed (rc=$rc elapsed=$( "$real_python3" -c "print(f'{$wl_t1 - $wl_t0:.2f}s')" )):" >&2
  cat "$work/wlcrash.out" >&2
  exit 1
fi
for want in \
  'wpe-e2e-test: weston failed to become ready' \
  '\[1/5\] linuxwpe-integration: PASS' \
  '\[2/5\] wayland-atspi: FAIL \(weston failed to start\)' \
  '\[3/5\] wayland-e2e: FAIL \(weston failed to start\)' \
  '\[4/5\] x11-atspi: PASS' \
  '\[5/5\] x11-e2e: PASS' \
  'wpe-e2e-test: 3/5 passed, 2/5 failed'; do
  grep -qE "$want" "$work/wlcrash.out" || { echo "weston-crash summary missing $want:" >&2; cat "$work/wlcrash.out" >&2; exit 1; }
done

# 6. Xvfb crash exits readiness wait early (well below the 100-poll ceiling) and prints full summary.
rc=0
run_mock_wpe "$repo_ok" "$work/xcrash.out" "$work/xcrash.calls" MOCK_XVFB_CRASH=1 || rc=$?
xdpy_probes=$(grep -c '^xdpyinfo ' "$work/xcrash.calls" || true)
if [[ $rc != 1 || $xdpy_probes -ge 20 ]]; then
  echo "xvfb-crash case failed (rc=$rc xdpyinfo_probes=$xdpy_probes):" >&2
  cat "$work/xcrash.out" >&2
  exit 1
fi
for want in \
  'wpe-e2e-test: Xvfb failed to become ready' \
  '\[1/5\] linuxwpe-integration: PASS' \
  '\[2/5\] wayland-atspi: PASS' \
  '\[3/5\] wayland-e2e: PASS' \
  '\[4/5\] x11-atspi: FAIL \(Xvfb failed to start\)' \
  '\[5/5\] x11-e2e: FAIL \(Xvfb failed to start\)' \
  'wpe-e2e-test: 3/5 passed, 2/5 failed'; do
  grep -qE "$want" "$work/xcrash.out" || { echo "xvfb-crash summary missing $want:" >&2; cat "$work/xcrash.out" >&2; exit 1; }
done

echo "WPE mock e2e tests: ok"
