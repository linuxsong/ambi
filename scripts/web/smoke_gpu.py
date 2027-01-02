#!/usr/bin/env python3
"""Zero-node_modules Playwright Chromium Module Worker + OffscreenCanvas WebGPU
smoke test for ADR-084 stages 1A and 5A-2.

Also verifies via server-side atomic request counters that WebGPU success
never requests /webgl2_executor.mjs or /webgl2_shaders_gen.mjs (with positive
controls confirming /gpu_executor.mjs, /worker.mjs, and /smoke.wasm are served).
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
WEBGL2_EXECUTOR_JS = REPO_ROOT / "internal" / "gpu" / "browser" / "js" / "webgl2_executor.mjs"
WEBGL2_SHADERS_JS = REPO_ROOT / "internal" / "gpu" / "browser" / "js" / "webgl2_shaders_gen.mjs"

INDEX_HTML = """<!doctype html>
<html>
<head><meta charset="utf-8"><link rel="icon" href="data:,"><title>ADR-084 WebGPU Smoke</title></head>
<body>
<canvas id="c" width="256" height="256"></canvas>
<script type="module">
const params = new URLSearchParams(location.search);
const hdrMode = params.get("hdr") === "1";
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
worker.postMessage({ canvas: offscreen, hdrMode }, [offscreen]);
</script>
</body>
</html>
"""

WORKER_MJS = """import { createGPUExecutor } from "/gpu_executor.mjs";

let activeCanvas = null;
const origLog = console.log.bind(console);
function emitLog(text) {
  postMessage({ type: "log", text });
  origLog(text);
}

function nearRGB(got, want, tol) {
  return (
    Math.abs(got[0] - want[0]) <= tol &&
    Math.abs(got[1] - want[1]) <= tol &&
    Math.abs(got[2] - want[2]) <= tol
  );
}

function sampleCanvas2D(srcCanvas, colorSpace) {
  const out = new OffscreenCanvas(256, 256);
  const ctx2d = out.getContext("2d", { colorSpace, willReadFrequently: true });
  ctx2d.drawImage(srcCanvas, 0, 0);
  const readPx = (x, y) => Array.from(ctx2d.getImageData(x, y, 1, 1, { colorSpace }).data.slice(0, 4));
  return {
    gray: readPx(64, 64),
    srgbRed: readPx(192, 64),
    p3Red: readPx(64, 192),
    hdrVal: readPx(192, 192),
  };
}

function verifyHDRFrame(canvas) {
  const ctx = canvas.getContext("webgpu");
  const cfg = ctx && typeof ctx.getConfiguration === "function" ? ctx.getConfiguration() : null;
  if (!cfg || cfg.format !== "rgba16float" || cfg.colorSpace !== "srgb-linear" || cfg.toneMapping?.mode !== "extended") {
    postMessage({ type: "err", text: "HDR getConfiguration mismatch: " + JSON.stringify(cfg) });
    return;
  }
  emitLog("SMOKE_STEP hdr_config_ok format=rgba16float colorSpace=srgb-linear toneMapping=extended PASS");

  const srgb = sampleCanvas2D(canvas, "srgb");
  if (!nearRGB(srgb.gray, [128, 128, 128], 2) || !nearRGB(srgb.srgbRed, [255, 0, 0], 2) || !nearRGB(srgb.hdrVal, [255, 188, 137], 2)) {
    postMessage({ type: "err", text: "HDR sRGB pixel mismatch: " + JSON.stringify(srgb) });
    return;
  }
  emitLog(`SMOKE_STEP hdr_pixels_srgb gray=${srgb.gray.slice(0,3)} red=${srgb.srgbRed.slice(0,3)} hdr=${srgb.hdrVal.slice(0,3)} PASS`);

  const p3 = sampleCanvas2D(canvas, "display-p3");
  if (!nearRGB(p3.srgbRed, [234, 51, 35], 3) || !nearRGB(p3.p3Red, [255, 0, 0], 3)) {
    postMessage({ type: "err", text: "HDR Display-P3 pixel mismatch: " + JSON.stringify(p3) });
    return;
  }
  emitLog(`SMOKE_STEP hdr_pixels_p3 srgbRed=${p3.srgbRed.slice(0,3)} p3Red=${p3.p3Red.slice(0,3)} PASS`);

  // Verify unclamped >1.0 HDR & negative-lobe P3 linear values in float16 storage when 2D float16 ImageData is exposed.
  const f16Canvas = new OffscreenCanvas(256, 256);
  const f16Ctx = f16Canvas.getContext("2d", { colorSpace: "srgb-linear", colorType: "float16", willReadFrequently: true });
  if (f16Ctx) {
    f16Ctx.drawImage(canvas, 0, 0);
    const hdrData = f16Ctx.getImageData(192, 192, 1, 1, { colorSpace: "srgb-linear", pixelFormat: "rgba-float16" }).data;
    const p3Data = f16Ctx.getImageData(64, 192, 1, 1, { colorSpace: "srgb-linear", pixelFormat: "rgba-float16" }).data;
    const grayData = f16Ctx.getImageData(64, 64, 1, 1, { colorSpace: "srgb-linear", pixelFormat: "rgba-float16" }).data;
    const hdrOK = Math.abs(hdrData[0] - 2.0) < 0.05 && Math.abs(hdrData[1] - 0.5) < 0.03 && Math.abs(hdrData[2] - 0.25) < 0.03;
    const p3OK = Math.abs(p3Data[0] - 1.225) < 0.05 && p3Data[1] < -0.02 && p3Data[2] < -0.01;
    const grayOK = Math.abs(grayData[0] - 0.214) < 0.02;
    if (!hdrOK || !p3OK || !grayOK) {
      postMessage({
        type: "err",
        text: `HDR float16 pixel mismatch: gray=[${grayData[0]},${grayData[1]},${grayData[2]}] p3=[${p3Data[0]},${p3Data[1]},${p3Data[2]}] hdr=[${hdrData[0]},${hdrData[1]},${hdrData[2]}]`,
      });
      return;
    }
    emitLog(`SMOKE_STEP hdr_pixels_float16 grayR=${grayData[0].toFixed(4)} p3RGB=${p3Data[0].toFixed(3)},${p3Data[1].toFixed(3)},${p3Data[2].toFixed(3)} hdrRGB=${hdrData[0].toFixed(3)},${hdrData[1].toFixed(3)},${hdrData[2].toFixed(3)} PASS`);
  }
}

function verifySDRFallback(canvas) {
  const ctx = canvas.getContext("webgpu");
  const cfg = ctx && typeof ctx.getConfiguration === "function" ? ctx.getConfiguration() : null;
  if (!cfg || cfg.format === "rgba16float" || cfg.colorSpace !== "srgb" || cfg.toneMapping?.mode !== "standard") {
    postMessage({ type: "err", text: "HDR->SDR fallback getConfiguration mismatch: " + JSON.stringify(cfg) });
    return;
  }
  emitLog(`SMOKE_STEP hdr_fallback_srgb_ok format=${cfg.format} colorSpace=${cfg.colorSpace} toneMapping=${cfg.toneMapping.mode} PASS`);
}

console.log = (...args) => {
  const text = args.map((x) => (typeof x === "string" ? x : String(x))).join(" ");
  emitLog(text);
  if (activeCanvas && text === "SMOKE_STEP hdr_frame_ready") {
    verifyHDRFrame(activeCanvas);
  } else if (activeCanvas && text === "SMOKE_STEP hdr_fallback_srgb_ready") {
    verifySDRFallback(activeCanvas);
  }
};

async function start(canvas, hdrMode) {
  activeCanvas = canvas;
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
  if (hdrMode) {
    go.env = { ...go.env, AMBI_SMOKE_HDR_MODE: "1" };
  }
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
  start(canvas, Boolean(ev.data && ev.data.hdrMode)).catch((err) => {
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


class CountingHandler(http.server.BaseHTTPRequestHandler):
    def __init__(self, *args, routes=None, counts=None, counts_lock=None, **kwargs):
        self.routes = routes or {}
        self.counts = counts
        self.counts_lock = counts_lock
        super().__init__(*args, **kwargs)

    def do_GET(self):
        path = self.path.split("?", 1)[0]
        if self.counts is not None and self.counts_lock is not None:
            with self.counts_lock:
                self.counts[path] = self.counts.get(path, 0) + 1
        entry = self.routes.get(path)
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


def run_browser_phase(port: int, hdr_mode: bool, counts: dict[str, int], counts_lock: threading.Lock) -> int:
    logs: list[str] = []
    errors: list[str] = []
    done_event = threading.Event()
    exit_code = [-1]
    tag = "hdr" if hdr_mode else "default"

    def handle_console(msg):
        text = msg.text
        print(f"[browser:{tag}:{msg.type}] {text}", flush=True)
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
        if hdr_mode:
            launch_args.append("--enable-experimental-web-platform-features")
        browser = p.chromium.launch(headless=True, args=launch_args)
        try:
            page = browser.new_page()
            page.on("console", handle_console)
            page.on("pageerror", lambda err: errors.append(str(err)))
            url = f"http://127.0.0.1:{port}/?hdr=1" if hdr_mode else f"http://127.0.0.1:{port}/"
            page.goto(url, wait_until="domcontentloaded")
            finished = False
            for _ in range(450):
                if done_event.is_set():
                    finished = True
                    break
                page.wait_for_timeout(100)
        finally:
            browser.close()

    required = [
        "SMOKE_STEP readback_6_pipelines PASS",
        "SMOKE_STEP readback_quad_clip PASS",
        "SMOKE_STEP atlas_copy evictions=",
        "SMOKE_STEP steady_surface frames=6 flushes=6 PASS",
        "SMOKE_STEP default_surface_quad_clip PASS",
        "SMOKE_STEP validation_scope errors=0 PASS",
        "SMOKE_OK live_js_funcs=0",
    ]
    if hdr_mode:
        required.extend([
            "SMOKE_STEP hdr_config_ok format=rgba16float colorSpace=srgb-linear toneMapping=extended PASS",
            "SMOKE_STEP hdr_pixels_srgb ",
            "SMOKE_STEP hdr_pixels_p3 ",
            "SMOKE_STEP hdr_pixels_float16 ",
            "SMOKE_STEP hdr_fallback_srgb_ok ",
        ])
    else:
        required.append("SMOKE_STEP hdr_default_rejected PASS")

    joined = "\n".join(logs)
    if not finished:
        print(f"FAIL [{tag}]: timed out waiting for worker completion", file=sys.stderr)
        return 1
    if exit_code[0] != 0:
        print(f"FAIL [{tag}]: worker exited with code {exit_code[0]}", file=sys.stderr)
        return 1
    if "SMOKE_FAIL" in joined:
        print(f"FAIL [{tag}]: SMOKE_FAIL reported", file=sys.stderr)
        return 1
    if errors:
        print(f"FAIL [{tag}]: browser console/page errors: {errors}", file=sys.stderr)
        return 1
    missing = [tok for tok in required if tok not in joined]
    if missing:
        print(f"FAIL [{tag}]: missing required smoke markers: {missing}", file=sys.stderr)
        return 1
    with counts_lock:
        snap = dict(counts)
    print(f"HTTP_COUNTS [{tag}] {snap}", flush=True)
    for pos in ("/gpu_executor.mjs", "/worker.mjs", "/smoke.wasm"):
        if snap.get(pos, 0) < 1:
            print(f"FAIL [{tag}]: positive control {pos} count={snap.get(pos, 0)}, want >= 1", file=sys.stderr)
            return 1
    for neg in ("/webgl2_executor.mjs", "/webgl2_shaders_gen.mjs"):
        if snap.get(neg, 0) != 0:
            print(f"FAIL [{tag}]: lazy WebGL2 asset {neg} requested on WebGPU path: count={snap.get(neg, 0)}", file=sys.stderr)
            return 1
    return 0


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
            "/webgl2_executor.mjs": ("text/javascript; charset=utf-8", WEBGL2_EXECUTOR_JS.read_bytes()),
            "/webgl2_shaders_gen.mjs": ("text/javascript; charset=utf-8", WEBGL2_SHADERS_JS.read_bytes()),
            "/wasm_exec.js": ("text/javascript; charset=utf-8", wasm_exec_path.read_bytes()),
            "/smoke.wasm": ("application/wasm", wasm_path.read_bytes()),
        }
        counts: dict[str, int] = {}
        counts_lock = threading.Lock()
        handler = functools.partial(CountingHandler, routes=routes, counts=counts, counts_lock=counts_lock)
        with socketserver.TCPServer(("127.0.0.1", 0), handler) as httpd:
            port = httpd.server_address[1]
            thread = threading.Thread(target=httpd.serve_forever, daemon=True)
            thread.start()
            try:
                if run_browser_phase(port, hdr_mode=False, counts=counts, counts_lock=counts_lock) != 0:
                    return 1
                if run_browser_phase(port, hdr_mode=True, counts=counts, counts_lock=counts_lock) != 0:
                    return 1
            finally:
                httpd.shutdown()
            print("ALL PLAYWRIGHT 7-PIPELINE + HDR WEBGPU SMOKE ASSERTIONS PASSED (0 SKIP, 0 WEBGL2 REQUESTS)", flush=True)
            return 0


if __name__ == "__main__":
    raise SystemExit(main())
