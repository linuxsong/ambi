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
}

run_playwright() {
  local browsers="${AMBI_WEB_BROWSERS:-chromium,firefox,webkit}"
  echo "[web-ci] running Playwright smoke_platform.py --browsers=${browsers}..."
  python3 scripts/web/smoke_platform.py --browsers "$browsers"
  echo "[web-ci] running Playwright smoke_webglyph.py --browsers=${browsers}..."
  python3 scripts/web/smoke_webglyph.py --browsers "$browsers"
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
  all)
    run_node
    run_wasm
    run_playwright
    ;;
  *)
    echo "usage: scripts/web/ci_web_gate.sh [node|wasm|playwright|all]" >&2
    exit 2
    ;;
esac
