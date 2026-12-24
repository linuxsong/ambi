#!/usr/bin/env python3
"""Zero-node_modules Playwright Chromium Module Worker + OffscreenCanvas WebGPU
smoke test for ADR-084 stage 1A.
"""

from __future__ import annotations

import functools
import http.server
import os
import socketserver
import subprocess
import sys
import tempfile
import threading
from pathlib import Path

from playwright.sync_api import sync_playwright

REPO_ROOT = Path(__file__).resolve().parents[2]
EXECUTOR_JS = REPO_ROOT / "internal" / "gpu" / "browser" / "js" / "gpu_executor.mjs"

INDEX_HTML = """<!doctype html>
<html>
<head><meta charset="utf-8"><title>ADR-084 Stage 1A WebGPU Smoke</title></head>
<body>
<canvas id="c" width="256" height="256"></canvas>
<script type="module">
const canvas = document.getElementById("c");
const offscreen = canvas.transferControlToOffscreen();
const worker = new Worker("/worker.mjs", { type: "module" });
worker.onmessage = (ev) => {
  const msg = ev.data || {};
  if (msg.type === "log") {
    console.log(msg.text);
  } else if (msg.type === "err") {
    console.error("WORKER_ERR " + msg.text);
  } else if (msg.type === "done") {
    console.log("WORKER_DONE code=" + msg.code);
  }
};
worker.onerror = (ev) => {
  console.error("WORKER_ONERROR " + (ev.message || String(ev)));
};
worker.postMessage({ canvas: offscreen }, [offscreen]);
</script>
</body>
</html>
"""

WORKER_MJS = """import { createGPUExecutor } from "/gpu_executor.mjs";

const origLog = console.log.bind(console);
console.log = (...args) => {
  const text = args.map((x) => (typeof x === "string" ? x : String(x))).join(" ");
  postMessage({ type: "log", text });
  origLog(...args);
};

async function start(canvas) {
  const wasmExecResp = await fetch("/wasm_exec.js");
  if (!wasmExecResp.ok) throw new Error("failed to fetch wasm_exec.js");
  const wasmExecCode = await wasmExecResp.text();
  (0, eval)(wasmExecCode);

  const canvases = new Map([[1, canvas]]);
  let wasmMemory = null;
  globalThis.__ambiCreateGPUExecutor = () =>
    createGPUExecutor({
      canvases,
      getWasmMemory: () => wasmMemory,
    });

  const go = new globalThis.Go();
  let doneSent = false;
  const finish = (code) => {
    if (doneSent) return;
    doneSent = true;
    postMessage({ type: "done", code });
  };
  const exitOrig = go.exit.bind(go);
  go.exit = (code) => {
    finish(code);
    exitOrig(code);
  };
  const result = await WebAssembly.instantiateStreaming(fetch("/smoke.wasm"), go.importObject);
  wasmMemory = result.instance.exports.mem;
  await go.run(result.instance);
  finish(0);
}

onmessage = (ev) => {
  const canvas = ev.data && ev.data.canvas;
  if (!canvas) return;
  start(canvas).catch((err) => {
    postMessage({ type: "err", text: err && err.stack ? err.stack : String(err) });
    postMessage({ type: "done", code: 1 });
  });
};
"""


def find_wasm_exec() -> Path:
    goroot = subprocess.check_output(["go", "env", "GOROOT"], text=True).strip()
    p = Path(goroot) / "lib" / "wasm" / "wasm_exec.js"
    if not p.is_file():
        raise FileNotFoundError(f"wasm_exec.js not found at {p}")
    return p


def build_smoke_wasm(out_path: Path) -> None:
    env = os.environ.copy()
    env["GOOS"] = "js"
    env["GOARCH"] = "wasm"
    subprocess.check_call(
        ["go", "build", "-o", str(out_path), "./internal/cmd/web-gpu-smoke"],
        cwd=str(REPO_ROOT),
        env=env,
    )


class QuietHandler(http.server.BaseHTTPRequestHandler):
    def __init__(self, *args, routes=None, **kwargs):
        self.routes = routes or {}
        super().__init__(*args, **kwargs)

    def do_GET(self):
        entry = self.routes.get(self.path)
        if entry is None:
            self.send_response(404)
            self.end_headers()
            return
        content_type, data = entry
        self.send_response(200)
        self.send_header("Content-Type", content_type)
        self.send_header("Content-Length", str(len(data)))
        self.send_header("Cache-Control", "no-store")
        self.end_headers()
        self.wfile.write(data)

    def log_message(self, format, *args):  # noqa: A002
        return


def main() -> int:
    wasm_exec_path = find_wasm_exec()
    with tempfile.TemporaryDirectory(prefix="ambi-web-gpu-smoke-") as tmp:
        wasm_path = Path(tmp) / "smoke.wasm"
        print("Building internal/cmd/web-gpu-smoke (js/wasm)...", flush=True)
        build_smoke_wasm(wasm_path)
        routes = {
            "/": ("text/html; charset=utf-8", INDEX_HTML.encode("utf-8")),
            "/worker.mjs": ("text/javascript; charset=utf-8", WORKER_MJS.encode("utf-8")),
            "/gpu_executor.mjs": ("text/javascript; charset=utf-8", EXECUTOR_JS.read_bytes()),
            "/wasm_exec.js": ("text/javascript; charset=utf-8", wasm_exec_path.read_bytes()),
            "/smoke.wasm": ("application/wasm", wasm_path.read_bytes()),
        }
        handler = functools.partial(QuietHandler, routes=routes)
        with socketserver.TCPServer(("127.0.0.1", 0), handler) as httpd:
            port = httpd.server_address[1]
            thread = threading.Thread(target=httpd.serve_forever, daemon=True)
            thread.start()
            logs: list[str] = []
            errors: list[str] = []
            done_event = threading.Event()
            exit_code = [-1]

            def handle_console(msg):
                text = msg.text
                print(f"[browser:{msg.type}] {text}", flush=True)
                logs.append(text)
                if msg.type == "error":
                    errors.append(text)
                if text.startswith("WORKER_DONE code="):
                    try:
                        exit_code[0] = int(text.split("=", 1)[1].strip())
                    except ValueError:
                        exit_code[0] = 1
                    done_event.set()

            with sync_playwright() as p:
                launch_args = ["--enable-unsafe-webgpu"]
                if sys.platform == "darwin":
                    launch_args.append("--use-angle=metal")
                browser = p.chromium.launch(headless=True, args=launch_args)
                try:
                    page = browser.new_page()
                    page.on("console", handle_console)
                    page.on("pageerror", lambda err: errors.append(str(err)))
                    page.goto(f"http://127.0.0.1:{port}/", wait_until="domcontentloaded")
                    finished = False
                    for _ in range(450):
                        if done_event.is_set():
                            finished = True
                            break
                        page.wait_for_timeout(100)
                finally:
                    browser.close()
            httpd.shutdown()

            required = [
                "SMOKE_STEP readback_6_pipelines PASS",
                "SMOKE_STEP atlas_copy evictions=",
                "SMOKE_STEP steady_surface frames=6 flushes=6 PASS",
                "SMOKE_STEP validation_scope errors=0 PASS",
                "SMOKE_OK live_js_funcs=0",
            ]
            joined = "\n".join(logs)
            if not finished:
                print("FAIL: timed out waiting for worker completion", file=sys.stderr)
                return 1
            if exit_code[0] != 0:
                print(f"FAIL: worker exited with code {exit_code[0]}", file=sys.stderr)
                return 1
            if "SMOKE_FAIL" in joined:
                print("FAIL: SMOKE_FAIL reported", file=sys.stderr)
                return 1
            if errors:
                print(f"FAIL: browser console/page errors: {errors}", file=sys.stderr)
                return 1
            missing = [tok for tok in required if tok not in joined]
            if missing:
                print(f"FAIL: missing required smoke markers: {missing}", file=sys.stderr)
                return 1
            print("ALL PLAYWRIGHT 7-PIPELINE WEBGPU SMOKE ASSERTIONS PASSED (0 SKIP)", flush=True)
            return 0


if __name__ == "__main__":
    raise SystemExit(main())
