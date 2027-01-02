#!/usr/bin/env bash
# Real-window checks on macOS. Opens windows; run with the screen unlocked.
#   scripts/mac-gui-check.sh
# AMBI_MAC_GUI_SCOPE selects which slice runs (default all):
#   all     full suite (offscreen GPU + all darwin GUI + metrics + e2e)
#   hidden  offscreen GPU + AMBI_GUI_TEST_SCOPE=hidden darwin GUI + metrics
#           (no on-screen windows; safe to run concurrently with VMs/heavy work)
#   visible AMBI_GUI_TEST_SCOPE=visible darwin GUI + e2e (requires quiet desktop)
# Exit 2 (attention) when wgpu-native is missing (AMBI_MAC_WGPU=1) or the
# idle-window check was disturbed; set AMBI_E2E_STRICT_IDLE=1 to fail on the
# latter instead.
# AMBI_MAC_WGPU=0 runs the native Metal backend (-tags ambi_metal_native)
# without requiring libwgpu_native.dylib, clearing AMBI_WGPU_LIB and setting
# AMBI_GPU_TEST_BACKEND=native while skipping tests that strictly require wgpu.
# AccessKit is optional on macOS: when a verified local libaccesskit.dylib is
# present (or AMBI_ACCESSKIT_LIB is set), the AccessKit comparison tests run as
# an extra step with AMBI_ACCESSKIT=1.
# Screenshots of the presented frames go to ${AMBI_E2E_SHOTS:-/tmp/ambi-e2e}.
set -euo pipefail
cd "$(dirname "$0")/.."
source scripts/lib/native-deps.sh

# Isolate the default run from any AMBI_ACCESSKIT setting in the outer shell.
unset AMBI_ACCESSKIT

mac_wgpu=${AMBI_MAC_WGPU:-1}
case "$mac_wgpu" in
0 | 1) ;;
*)
  echo "mac-gui-check: AMBI_MAC_WGPU must be 0 or 1 (got $mac_wgpu)" >&2
  exit 1
  ;;
esac

mac_gui_scope=${AMBI_MAC_GUI_SCOPE:-all}
run_hidden=0
run_visible=0
case "$mac_gui_scope" in
all)
  run_hidden=1
  run_visible=1
  unset AMBI_GUI_TEST_SCOPE
  ;;
hidden)
  run_hidden=1
  export AMBI_GUI_TEST_SCOPE=hidden
  ;;
visible)
  run_visible=1
  export AMBI_GUI_TEST_SCOPE=visible
  ;;
*)
  echo "mac-gui-check: AMBI_MAC_GUI_SCOPE must be all, hidden, or visible (got $mac_gui_scope)" >&2
  exit 1
  ;;
esac

# Reserve 2 for explicit attention below. In particular, a native Go test
# binary exits with 2 on an uncaught panic, including during -test.list.
tmp_bin_dir=$(mktemp -d)
trap 'rm -rf "$tmp_bin_dir"' EXIT

if [[ $mac_wgpu == 1 ]]; then
  unset AMBI_GPU_TEST_BACKEND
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
else
  export AMBI_WGPU_LIB="$tmp_bin_dir/wgpu-disabled.dylib"
  export AMBI_GPU_TEST_BACKEND=native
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
gpu_log="$tmp_bin_dir/gpu.log"
if [[ $mac_wgpu == 1 ]]; then
  if ((run_hidden)); then
    go test -count=1 -v ./internal/gpu/... 2>&1 | tee "$gpu_log" || exit 1
    scripts/check-no-gpu-skip.sh "$gpu_log" || exit 1
    if grep -E '^[[:space:]]*--- SKIP: ' "$gpu_log" | grep -vE '^[[:space:]]*--- SKIP: (TestNativeByValueABI|TestNativeStructLayout|TestLoadOverrideIsExclusive|TestLoadRejectsNonLibrary|TestLoadErrorCarriesLibraryStage)([[:space:]]|\(|$)'; then
      echo "mac-gui-check: unexpected skip in ./internal/gpu/..." >&2
      exit 1
    fi
  fi
  bin="$tmp_bin_dir/darwin-gui.test"
  go test -c -o "$bin" ./internal/platform/darwin/ || exit 1
  darwin_metrics_tags=ambi_metrics
  e2e_tags=()
else
  if ((run_hidden)); then
    mac_wgpu_gpu_skip='^(TestNativeDeviceLossProbe|TestConfigureAfterDeviceLoss|TestPresentAfterDeviceLoss|TestNativeAbandonedContextCloseAndRecreate|TestPresentAfterValidationError|TestSurfaceCurrentTextureDeviceLostBeforeNativeAcquire|TestReadbackDeterministicStressWGPU|TestSurfaceMetalLayer|TestContextWithCompatibleSurface|TestSurfacesAlternateClips|TestMetalMatchesWGPUOffscreenPixels|TestMetalMatchesWGPUMaxClipDepth32|TestMetalMatchesWGPUAtlasEviction|TestMetalMatchesWGPUBGRATargetFormat|TestGradMaskRenderMetalAndCrossBackend)$|^TestMetalMultiSlotAtlasImagesAndGlyphsConsistency$/^MatchesWGPU$|^TestGPUTiledImagePixelEquivalence$/^wgpunative_device_limit_matches_default_8192$|^TestOpenTestDeviceBackendSelection$/^wgpu_returns_surface_device$'
    go test -tags ambi_metal_native -count=1 -v -skip "$mac_wgpu_gpu_skip" ./internal/gpu ./internal/gpu/metalnative 2>&1 | tee "$gpu_log" || exit 1
    scripts/check-no-gpu-skip.sh "$gpu_log" || exit 1
    if grep -E '^[[:space:]]*--- SKIP: ' "$gpu_log"; then
      echo "mac-gui-check: unexpected skip in native ./internal/gpu ./internal/gpu/metalnative" >&2
      exit 1
    fi
  fi
  bin="$tmp_bin_dir/darwin-gui.test"
  go test -tags ambi_metal_native -c -o "$bin" ./internal/platform/darwin/ || exit 1
  darwin_metrics_tags=ambi_metrics,ambi_metal_native
  e2e_tags=(-tags ambi_metal_native)
fi
# Keep TestGUIAccessKitFallback in the default unset-env run so it runs
# without libaccesskit; run AccessKit-dependent tests only when available.
accesskit_list=$(
  "$bin" -test.list '^(TestGUIAccessKit.*|TestGUITrayPanelAccessKit)$' |
    grep -vx 'TestGUIAccessKitFallback' |
    paste -sd'|' -
) || exit 1
test -n "$accesskit_list"
accesskit_tests="^($accesskit_list)$"
darwin_skip="$accesskit_tests"
if [[ $mac_wgpu == 0 ]]; then
  darwin_skip="$darwin_skip|^(TestGUIGPUSmoke|TestGUIRenderThreadMetalProbe|TestWebViewSyncProbe)$|^TestGUIMetalLayerColorSpacePreservedAcrossGPUBackends$/^wgpunative$|^TestGUITrayPanel$/^GPURenderAndReopenLatencyAndHiddenZeroFrames$"
fi
darwin_log="$tmp_bin_dir/darwin.log"
(cd internal/platform/darwin && "$bin" -test.v -test.skip "$darwin_skip") 2>&1 | tee "$darwin_log" || exit 1
scripts/check-no-gpu-skip.sh "$darwin_log" || exit 1
if ((run_hidden)); then
  go test -tags "$darwin_metrics_tags" -count=1 ./internal/platform/darwin -run '^(TestAXExternalEventNotification|TestGUIAXExternalEventNotification)$' || exit 1
fi
if [[ $accesskit_available -eq 1 ]]; then
  darwin_ak_log="$tmp_bin_dir/darwin-accesskit.log"
  (cd internal/platform/darwin && AMBI_ACCESSKIT=1 "$bin" -test.v -test.run "$accesskit_tests") 2>&1 | tee "$darwin_ak_log" || exit 1
  scripts/check-no-gpu-skip.sh "$darwin_ak_log" || exit 1
  if ((run_hidden)); then
    AMBI_ACCESSKIT=1 go test -tags "$darwin_metrics_tags" -count=1 ./internal/platform/darwin -run '^TestAccessKitExternalEventNotification$' || exit 1
  fi
fi
# On a desktop, outside events can disturb the idle-window check; its subtests
# then skip, and this script reports attention (exit 2) instead of a pass.
# Run e2e (including idlecheck) under the default unset accessibility backend.
if ((run_visible)); then
  if [[ -d e2e || -n ${AMBI_MAC_GUI_FORCE_E2E:-} ]]; then
    e2e_log="$tmp_bin_dir/e2e.log"
    go test ${e2e_tags[@]+"${e2e_tags[@]}"} -count=1 -v ./e2e/ 2>&1 | tee "$e2e_log" || exit 1
    scripts/check-no-gpu-skip.sh "$e2e_log" || exit 1
    echo "screenshots: $AMBI_E2E_SHOTS"
    allowed_skip_parts=('TestLoad[A-Za-z0-9_]*' 'TestInjectPointer/[^[:space:]()]+')
    if [[ -f e2e/idle_window_test.go ]]; then
      allowed_skip_parts+=('TestIdleWindowZeroFrameAndZeroAlloc/[^[:space:]()]+')
    fi
    if [[ -f e2e/on_next_frame_test.go ]]; then
      allowed_skip_parts+=('TestOnNextFrameInWindow/[^[:space:]()]+')
    fi
    allowed_skip_re="^[[:space:]]*--- SKIP: ($(IFS='|'; echo "${allowed_skip_parts[*]}"))([[:space:]]|\\(|$)"
    # Check unknown SKIPs before idle attention so they cannot be downgraded to exit 2.
    # TestHelloInWindow skips are never allowed and always fail here with exit 1.
    if grep -E '^[[:space:]]*--- SKIP: ' "$e2e_log" | grep -vE "$allowed_skip_re"; then
      echo "mac-gui-check: unexpected skip in ./e2e/" >&2
      exit 1
    fi
    for req_sub in agent default-cold-start; do
      if ! grep -qE -- "^[[:space:]]*--- PASS: TestHelloInWindow/$req_sub([[:space:]]|\\(|$)" "$e2e_log"; then
        echo "mac-gui-check: missing TestHelloInWindow/$req_sub PASS result" >&2
        exit 1
      fi
    done
    idle_attention=0
    if [[ -f e2e/idle_window_test.go ]]; then
      for req_sub in inline inline-redraw-control inline-alloc-control; do
        if ! grep -qE -- "^[[:space:]]*--- (PASS|SKIP): TestIdleWindowZeroFrameAndZeroAlloc/$req_sub([[:space:]]|\\(|$)" "$e2e_log"; then
          echo "mac-gui-check: missing TestIdleWindowZeroFrameAndZeroAlloc/$req_sub subtest result" >&2
          exit 1
        fi
      done
      if grep -qE -- '^[[:space:]]*--- SKIP: TestIdleWindowZeroFrameAndZeroAlloc/' "$e2e_log"; then
        idle_attention=1
      fi
    fi
    if [[ -f e2e/on_next_frame_test.go ]]; then
      for req_sub in inline threaded; do
        if ! grep -qE -- "^[[:space:]]*--- (PASS|SKIP): TestOnNextFrameInWindow/$req_sub([[:space:]]|\\(|$)" "$e2e_log"; then
          echo "mac-gui-check: missing TestOnNextFrameInWindow/$req_sub subtest result" >&2
          exit 1
        fi
      done
      if grep -qE -- '^[[:space:]]*--- SKIP: TestOnNextFrameInWindow/' "$e2e_log"; then
        idle_attention=1
      fi
    fi
    if [[ $idle_attention -ne 0 ]]; then
      echo "mac-gui-check: the idle-window check needs attention (see its SKIP lines)" >&2
      exit 2
    fi
  else
    echo "mac-gui-check: skipping ./e2e/ (e2e/ not present during next transition)"
  fi
fi
