#!/usr/bin/env bash
set -euo pipefail

mode="${1:-all}"
repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
cd "$repo_root"

run_node() {
  echo "[web-ci] running Node V8 runtime & GPU executor tests..."
  node scripts/web/test_js_runtime.mjs
  node scripts/web/test_gpu_executor.mjs
}

run_wasm() {
  echo "[web-ci] running js/wasm platform tests..."
  ./scripts/wasm-test.sh -count=1 ./internal/platform/web
  echo "[web-ci] running js/wasm text tests without the bundled Go fonts..."
  local out name
  if ! out="$(./scripts/wasm-test.sh -tags ambi_web_no_gofont -count=1 -v -run 'Test.*NoGoFont|TestWebGlyph' ./internal/text 2>&1)"; then
    printf '%s\n' "$out"
    return 1
  fi
  printf '%s\n' "$out"
  if grep -q -- '--- SKIP' <<<"$out"; then
    echo "[web-ci] text tests without the bundled Go fonts were skipped" >&2
    return 1
  fi
  for name in TestNoGoFontsEmptyTextSafe TestWebGlyphNoGoFontSafe TestWebGlyphNoGoFontLayout; do
    if ! grep -q -- "^--- PASS: ${name} " <<<"$out"; then
      echo "[web-ci] ${name} did not run" >&2
      return 1
    fi
  done
}

run_playwright() {
  local browsers="${AMBI_WEB_BROWSERS:-chromium,firefox,webkit}"
  echo "[web-ci] running Playwright smoke_platform.py --browsers=${browsers}..."
  python3 scripts/web/smoke_platform.py --browsers "$browsers"
  echo "[web-ci] running Playwright smoke_webglyph.py --browsers=${browsers}..."
  python3 scripts/web/smoke_webglyph.py --browsers "$browsers"
  run_webimage
}

run_webimage() {
  local browsers="${AMBI_WEB_BROWSERS:-chromium,firefox,webkit}"
  echo "[web-ci] running Playwright smoke_webimage.py --browsers=${browsers}..."
  python3 scripts/web/smoke_webimage.py --browsers "$browsers"
}

case "$mode" in
  node)
    run_node
    ;;
  wasm)
    run_wasm
    ;;
  playwright)
    run_playwright
    ;;
  webimage)
    run_webimage
    ;;
  all)
    run_node
    run_wasm
    run_playwright
    ;;
  *)
    echo "usage: scripts/web/ci_web_gate.sh [node|wasm|playwright|webimage|all]" >&2
    exit 2
    ;;
esac
