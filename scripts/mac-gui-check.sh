#!/usr/bin/env bash
# Real-window checks on macOS. Opens windows; run with the screen unlocked.
#   scripts/mac-gui-check.sh
# Exit 2 (attention) when wgpu-native is missing or the idle-window check was
# disturbed; set AMBI_E2E_STRICT_IDLE=1 to fail on the latter instead.
# AccessKit is optional on macOS: when a verified local libaccesskit.dylib is
# present (or AMBI_ACCESSKIT_LIB is set), the AccessKit comparison tests run as
# an extra step with AMBI_ACCESSKIT=1.
# Screenshots of the presented frames go to ${AMBI_E2E_SHOTS:-/tmp/ambi-e2e}.
set -euo pipefail
cd "$(dirname "$0")/.."
source scripts/lib/native-deps.sh

# Isolate the default run from any AMBI_ACCESSKIT setting in the outer shell.
unset AMBI_ACCESSKIT

if [[ -n ${AMBI_WGPU_LIB:-} ]]; then
  if [[ ! -f $AMBI_WGPU_LIB ]]; then
    echo "mac-gui-check: AMBI_WGPU_LIB=$AMBI_WGPU_LIB does not exist" >&2
    exit 1
  fi
  AMBI_WGPU_LIB=$(ambi_resolve_file "$AMBI_WGPU_LIB")
  export AMBI_WGPU_LIB
elif wgpu_library=$(ambi_ensure_third_party wgpu darwin-arm64 wgpu/darwin-arm64/libwgpu_native.dylib); then
  export AMBI_WGPU_LIB="$wgpu_library"
else
  echo "mac-gui-check: missing verified wgpu-native library; run scripts/fetch-wgpu.sh darwin-arm64 (or set AMBI_AUTO_FETCH=1 / AMBI_WGPU_LIB)" >&2
  exit 2
fi

accesskit_available=0
if [[ -n ${AMBI_ACCESSKIT_LIB:-} ]]; then
  if [[ ! -f $AMBI_ACCESSKIT_LIB ]]; then
    echo "mac-gui-check: AMBI_ACCESSKIT_LIB=$AMBI_ACCESSKIT_LIB does not exist" >&2
    exit 1
  fi
  AMBI_ACCESSKIT_LIB=$(ambi_resolve_file "$AMBI_ACCESSKIT_LIB")
  export AMBI_ACCESSKIT_LIB
  accesskit_available=1
elif accesskit_library=$(ambi_find_third_party accesskit darwin-arm64 accesskit/darwin-arm64/libaccesskit.dylib); then
  export AMBI_ACCESSKIT_LIB="$accesskit_library"
  accesskit_available=1
fi

export AMBI_GUI_TESTS=1 AMBI_REQUIRE_GPU=1 AMBI_GPU_ERROR_DIALOG="${AMBI_GPU_ERROR_DIALOG:-0}" AMBI_E2E_SHOTS=${AMBI_E2E_SHOTS:-/tmp/ambi-e2e}
# Reserve 2 for explicit attention below. In particular, a native Go test
# binary exits with 2 on an uncaught panic, including during -test.list.
tmp_bin_dir=$(mktemp -d)
trap 'rm -rf "$tmp_bin_dir"' EXIT
gpu_log="$tmp_bin_dir/gpu.log"
go test -count=1 -v ./internal/gpu/... 2>&1 | tee "$gpu_log" || exit 1
scripts/check-no-gpu-skip.sh "$gpu_log" || exit 1
if grep -E '^[[:space:]]*--- SKIP: ' "$gpu_log" | grep -vE '^[[:space:]]*--- SKIP: (TestNativeByValueABI|TestNativeStructLayout|TestLoadOverrideIsExclusive|TestLoadRejectsNonLibrary|TestLoadErrorCarriesLibraryStage)([[:space:]]|\(|$)'; then
  echo "mac-gui-check: unexpected skip in ./internal/gpu/..." >&2
  exit 1
fi
bin="$tmp_bin_dir/darwin-gui.test"
go test -c -o "$bin" ./internal/platform/darwin/ || exit 1
# Keep TestGUIAccessKitFallback in the default unset-env run so it runs
# without libaccesskit; run AccessKit-dependent tests only when available.
accesskit_list=$(
  "$bin" -test.list '^(TestGUIAccessKit.*|TestGUITrayPanelAccessKit)$' |
    grep -vx 'TestGUIAccessKitFallback' |
    paste -sd'|' -
) || exit 1
test -n "$accesskit_list"
accesskit_tests="^($accesskit_list)$"
darwin_log="$tmp_bin_dir/darwin.log"
(cd internal/platform/darwin && "$bin" -test.v -test.skip "$accesskit_tests") 2>&1 | tee "$darwin_log" || exit 1
scripts/check-no-gpu-skip.sh "$darwin_log" || exit 1
go test -tags ambi_metrics -count=1 ./internal/platform/darwin -run '^(TestAXExternalEventNotification|TestGUIAXExternalEventNotification)$' || exit 1
if [[ $accesskit_available -eq 1 ]]; then
  darwin_ak_log="$tmp_bin_dir/darwin-accesskit.log"
  (cd internal/platform/darwin && AMBI_ACCESSKIT=1 "$bin" -test.v -test.run "$accesskit_tests") 2>&1 | tee "$darwin_ak_log" || exit 1
  scripts/check-no-gpu-skip.sh "$darwin_ak_log" || exit 1
  AMBI_ACCESSKIT=1 go test -tags ambi_metrics -count=1 ./internal/platform/darwin -run '^TestAccessKitExternalEventNotification$' || exit 1
fi
# On a desktop, outside events can disturb the idle-window check; its subtests
# then skip, and this script reports attention (exit 2) instead of a pass.
# Run e2e (including idlecheck) under the default unset accessibility backend.
if [[ -d e2e || -n ${AMBI_MAC_GUI_FORCE_E2E:-} ]]; then
  e2e_log="$tmp_bin_dir/e2e.log"
  go test -count=1 -v ./e2e/ 2>&1 | tee "$e2e_log" || exit 1
  scripts/check-no-gpu-skip.sh "$e2e_log" || exit 1
  echo "screenshots: $AMBI_E2E_SHOTS"
  # Check unknown SKIPs before idle attention so they cannot be downgraded to exit 2.
  if grep -E '^[[:space:]]*--- SKIP: ' "$e2e_log" | grep -vE '^[[:space:]]*--- SKIP: (TestIdleWindowZeroFrameAndZeroAlloc/[^[:space:]()]+|TestOnNextFrameInWindow/[^[:space:]()]+|TestLoad[A-Za-z0-9_]*|TestInjectPointer/[^[:space:]()]+)([[:space:]]|\(|$)'; then
    echo "mac-gui-check: unexpected skip in ./e2e/" >&2
    exit 1
  fi
  idle_attention=0
  if grep -qE -- '^[[:space:]]*--- SKIP: (TestIdleWindowZeroFrameAndZeroAlloc/|TestOnNextFrameInWindow/)' "$e2e_log"; then
    echo "mac-gui-check: the idle-window check needs attention (see its SKIP lines)" >&2
    idle_attention=1
  fi
  for req_sub in inline threaded; do
    if ! grep -qE -- "^[[:space:]]*--- (PASS|SKIP): TestOnNextFrameInWindow/$req_sub([[:space:]]|\\(|$)" "$e2e_log"; then
      echo "mac-gui-check: missing TestOnNextFrameInWindow/$req_sub subtest result" >&2
      exit 1
    fi
  done
  if [[ $idle_attention -ne 0 ]]; then
    exit 2
  fi
else
  echo "mac-gui-check: skipping ./e2e/ (e2e/ not present during next transition)"
fi
