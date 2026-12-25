#!/usr/bin/env python3
"""Cross-browser WebGL2 fallback executor 7-pipeline pixel-equivalence gate
for ADR-084 stage 5A-2 (0 SKIP).

Runs:
1. Chromium Metal WebGPU reference run (verifies 0 lazy /webgl2_* requests).
2. Four WebGL2 engines (chromium-metal, chromium-swiftshader, firefox-nightly,
   webkit) with preserveDrawingBuffer=true, comparing all 7 pipelines against
   pure-Go swrender reference pixels (RMSE / maxDiff), plus default-canvas
   4-quadrant + PushClip + rounded-clip screenshot checks.
3. Chromium Metal WebGPU vs WebGL2 pixel-by-pixel comparison (RMSE < 1.0, maxDiff <= 2).
4. Separate default-config page verifying preserveDrawingBuffer === false and
   antialias === false.
"""

from __future__ import annotations

import base64
import functools
import hashlib
import http.server
import json
import math
import os
import socketserver
import struct
import subprocess
import sys
import tempfile
import threading
import time
import zlib
from pathlib import Path

from playwright.sync_api import sync_playwright

REPO_ROOT = Path(__file__).resolve().parents[2]
EXECUTOR_JS = REPO_ROOT / "internal" / "gpu" / "browser" / "js" / "gpu_executor.mjs"
WEBGL2_EXECUTOR_JS = REPO_ROOT / "internal" / "gpu" / "browser" / "js" / "webgl2_executor.mjs"
WEBGL2_SHADERS_JS = REPO_ROOT / "internal" / "gpu" / "browser" / "js" / "webgl2_shaders_gen.mjs"

INDEX_HTML = """<!doctype html>
<html>
<head>
<meta charset="utf-8">
<link rel="icon" href="data:,">
<title>ADR-084 Stage 5A-2 WebGL2 Smoke</title>
<style>
html, body { margin: 0; padding: 0; background: #000; }
canvas { display: block; width: 256px; height: 256px; }
</style>
</head>
<body>
<canvas id="c" width="256" height="256"></canvas>
<script type="module">
const params = new URLSearchParams(location.search);
const backend = params.get("backend") || "";
const preserve = params.get("preserve") === "1";
const dump = params.get("dump") === "1";
const probeAttrs = params.get("probeAttrs") === "1";

globalThis.__ambiFrameDumps = [];
globalThis.__ambiLogs = [];
globalThis.__ambiErrors = [];
globalThis.__ambiGLAttrs = null;
globalThis.__ambiDone = false;
globalThis.__ambiExitCode = -1;

const canvas = document.getElementById("c");
const offscreen = canvas.transferControlToOffscreen();
const wq = new URLSearchParams();
if (backend) wq.set("backend", backend);
if (preserve) wq.set("preserve", "1");
if (dump) wq.set("dump", "1");
if (probeAttrs) wq.set("probeAttrs", "1");
const workerUrl = wq.toString() ? `/worker.mjs?${wq.toString()}` : "/worker.mjs";
const worker = new Worker(workerUrl, { type: "module" });
worker.onmessage = (ev) => {
  const msg = ev.data || {};
  if (msg.type === "log") {
    globalThis.__ambiLogs.push(msg.text);
  } else if (msg.type === "frameDump") {
    globalThis.__ambiFrameDumps.push(msg.line);
  } else if (msg.type === "glAttrs") {
    globalThis.__ambiGLAttrs = msg.attrs;
  } else if (msg.type === "err") {
    globalThis.__ambiErrors.push(msg.text);
  } else if (msg.type === "done") {
    globalThis.__ambiExitCode = msg.code;
    globalThis.__ambiDone = true;
  }
};
worker.onerror = (ev) => {
  globalThis.__ambiErrors.push(ev.message || String(ev));
  globalThis.__ambiExitCode = 1;
  globalThis.__ambiDone = true;
};
worker.postMessage({ canvas: offscreen, preserve, dump, probeAttrs }, [offscreen]);
</script>
</body>
</html>
"""

WORKER_MJS = """import { createGPUExecutor } from "/gpu_executor.mjs";

const origLog = console.log.bind(console);
console.log = (...args) => {
  const text = args.map((x) => (typeof x === "string" ? x : String(x))).join(" ");
  if (text.startsWith("AMBI_FRAME_DUMP ")) {
    postMessage({ type: "frameDump", line: text });
    return;
  }
  postMessage({ type: "log", text });
  origLog(...args);
};

async function start(canvas, preserve, dump, probeAttrs) {
  if (probeAttrs && typeof OffscreenCanvas === "function") {
    const origGetContext = OffscreenCanvas.prototype.getContext;
    OffscreenCanvas.prototype.getContext = function(kind, attrs) {
      if (kind === "webgl2") {
        postMessage({ type: "glAttrs", attrs: attrs ? { ...attrs } : null });
      }
      return origGetContext.call(this, kind, attrs);
    };
  }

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
      preserveDrawingBuffer: preserve,
    });

  const go = new globalThis.Go();
  if (dump) {
    go.env.AMBI_SMOKE_DUMP_PIXELS = "1";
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
  const data = ev.data || {};
  if (!data.canvas) return;
  start(data.canvas, Boolean(data.preserve), Boolean(data.dump), Boolean(data.probeAttrs)).catch((err) => {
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


def _firefox_env(tmp: Path) -> dict[str, str]:
    ff_app = tmp / "firefox-app-data"
    ff_local = tmp / "firefox-local-data"
    ff_app.mkdir(parents=True, exist_ok=True)
    ff_local.mkdir(parents=True, exist_ok=True)
    ff_env = dict(os.environ)
    ff_env["MOZ_APP_DATA"] = str(ff_app)
    ff_env["MOZ_LOCAL_APP_DATA"] = str(ff_local)
    return ff_env


def parse_dumps(lines: list[str]) -> dict[str, tuple[int, int, bytes]]:
    frames: dict[str, tuple[int, int, bytes]] = {}
    for line in lines:
        parts = line.split(" ", 5)
        if len(parts) != 6 or parts[0] != "AMBI_FRAME_DUMP":
            raise ValueError(f"malformed AMBI_FRAME_DUMP line: {line[:80]!r}")
        _, name, w_str, h_str, want_sha, b64 = parts
        w, h = int(w_str), int(h_str)
        raw = base64.b64decode(b64)
        if len(raw) != w * h * 4:
            raise ValueError(f"frame {name} byte len={len(raw)}, want {w * h * 4}")
        got_sha = hashlib.sha256(raw).hexdigest()
        if got_sha != want_sha:
            raise ValueError(f"frame {name} sha256 mismatch: {got_sha} != {want_sha}")
        frames[name] = (w, h, raw)
    return frames


def diff_stats(a: bytes, b: bytes) -> tuple[float, int]:
    if len(a) != len(b):
        raise ValueError(f"buffer length mismatch: {len(a)} != {len(b)}")
    sum_sq = 0
    max_d = 0
    for x, y in zip(a, b):
        d = abs(x - y)
        sum_sq += d * d
        if d > max_d:
            max_d = d
    return math.sqrt(sum_sq / len(a)), max_d


def decode_png_rgba(png_bytes: bytes) -> tuple[int, int, bytes]:
    if png_bytes[:8] != b"\x89PNG\r\n\x1a\n":
        raise ValueError("invalid PNG signature")
    pos = 8
    width = height = bit_depth = color_type = 0
    idat = bytearray()
    while pos < len(png_bytes):
        length = struct.unpack(">I", png_bytes[pos : pos + 4])[0]
        ctype = png_bytes[pos + 4 : pos + 8]
        data = png_bytes[pos + 8 : pos + 8 + length]
        pos += 12 + length
        if ctype == b"IHDR":
            width, height, bit_depth, color_type, _, _, _ = struct.unpack(">IIBBBBB", data)
        elif ctype == b"IDAT":
            idat.extend(data)
        elif ctype == b"IEND":
            break
    if bit_depth != 8 or color_type not in (2, 6):
        raise ValueError(f"unsupported PNG format bit_depth={bit_depth} color_type={color_type}")
    bpp = 4 if color_type == 6 else 3
    stride = width * bpp
    raw = zlib.decompress(bytes(idat))
    out = bytearray(width * height * 4)
    prev = bytearray(stride)
    in_pos = 0
    for y in range(height):
        flt = raw[in_pos]
        in_pos += 1
        row = bytearray(raw[in_pos : in_pos + stride])
        in_pos += stride
        if flt == 1:
            for i in range(bpp, stride):
                row[i] = (row[i] + row[i - bpp]) & 0xFF
        elif flt == 2:
            for i in range(stride):
                row[i] = (row[i] + prev[i]) & 0xFF
        elif flt == 3:
            for i in range(stride):
                left = row[i - bpp] if i >= bpp else 0
                up = prev[i]
                row[i] = (row[i] + ((left + up) >> 1)) & 0xFF
        elif flt == 4:
            for i in range(stride):
                a = row[i - bpp] if i >= bpp else 0
                b = prev[i]
                c = prev[i - bpp] if i >= bpp else 0
                p = a + b - c
                pa, pb, pc = abs(p - a), abs(p - b), abs(p - c)
                pr = a if (pa <= pb and pa <= pc) else (b if pb <= pc else c)
                row[i] = (row[i] + pr) & 0xFF
        elif flt != 0:
            raise ValueError(f"unsupported PNG filter {flt}")
        prev = row
        dst_off = y * width * 4
        if bpp == 4:
            out[dst_off : dst_off + width * 4] = row
        else:
            for x in range(width):
                out[dst_off + x * 4] = row[x * 3]
                out[dst_off + x * 4 + 1] = row[x * 3 + 1]
                out[dst_off + x * 4 + 2] = row[x * 3 + 2]
                out[dst_off + x * 4 + 3] = 255
    return width, height, bytes(out)


def verify_quad_clip_rgba(label: str, w: int, h: int, rgba: bytes) -> None:
    if w != 256 or h != 256:
        raise AssertionError(f"[{label}] canvas size {w}x{h}, want 256x256")
    checks = [
        ("tl_red_inside_clip", 40, 40, (255, 0, 0)),
        ("tl_red_outside_clip", 80, 80, (0, 0, 0)),
        ("tr_green", 192, 64, (0, 255, 0)),
        ("tr_inset_corner_cut", 146, 18, (0, 0, 0)),
        ("bl_blue", 64, 192, (0, 0, 255)),
        ("br_yellow_center", 192, 192, (255, 255, 0)),
        ("br_rounded_corner_cut", 146, 146, (0, 0, 0)),
    ]
    for name, x, y, (wr, wg, wb) in checks:
        off = (y * w + x) * 4
        gr, gg, gb = rgba[off], rgba[off + 1], rgba[off + 2]
        if abs(gr - wr) > 4 or abs(gg - wg) > 4 or abs(gb - wb) > 4:
            raise AssertionError(f"[{label}] screenshot {name} ({x},{y}) = ({gr},{gg},{gb}), want ({wr},{wg},{wb})")


def run_page(browser, url: str, capture_canvas: bool = False) -> dict:
    page = browser.new_page(viewport={"width": 300, "height": 300}, device_scale_factor=1)
    page_errors: list[str] = []
    console_errors: list[str] = []
    page.on("pageerror", lambda err: page_errors.append(str(err)))
    page.on("console", lambda msg: console_errors.append(msg.text) if msg.type == "error" else None)
    try:
        page.goto(url, wait_until="domcontentloaded")
        try:
            page.wait_for_function("() => globalThis.__ambiDone === true", timeout=150000)
        except Exception:
            partial = page.evaluate(
                """() => ({
                    logs: globalThis.__ambiLogs,
                    errors: globalThis.__ambiErrors,
                    dumps: (globalThis.__ambiFrameDumps || []).length,
                    glAttrs: globalThis.__ambiGLAttrs,
                })"""
            )
            print(f"[TIMEOUT_PARTIAL] url={url} partial={partial} pageErrors={page_errors} consoleErrors={console_errors}", file=sys.stderr, flush=True)
            raise
        res = page.evaluate(
            """() => ({
                exitCode: globalThis.__ambiExitCode,
                logs: globalThis.__ambiLogs,
                errors: globalThis.__ambiErrors,
                dumps: globalThis.__ambiFrameDumps,
                glAttrs: globalThis.__ambiGLAttrs,
            })"""
        )
        if capture_canvas:
            res["canvasPng"] = page.locator("#c").screenshot(type="png")
    finally:
        page.close()
    res["pageErrors"] = page_errors
    res["consoleErrors"] = console_errors
    return res


def check_common_smoke(label: str, res: dict) -> None:
    if res["pageErrors"] or res["consoleErrors"] or res["errors"]:
        raise AssertionError(
            f"[{label}] errors: page={res['pageErrors']} console={res['consoleErrors']} worker={res['errors']} logs={res['logs']}"
        )
    if res["exitCode"] != 0:
        raise AssertionError(f"[{label}] exitCode={res['exitCode']} logs={res['logs']}")
    joined = "\n".join(res["logs"])
    required = [
        "SMOKE_STEP readback_6_pipelines PASS",
        "SMOKE_STEP readback_quad_clip PASS",
        "SMOKE_STEP atlas_copy evictions=",
        "SMOKE_STEP steady_surface frames=6 flushes=6 PASS",
        "SMOKE_STEP default_surface_quad_clip PASS",
        "SMOKE_STEP validation_scope errors=0 PASS",
        "SMOKE_OK live_js_funcs=0",
    ]
    missing = [tok for tok in required if tok not in joined]
    if missing:
        raise AssertionError(f"[{label}] missing smoke markers: {missing}; logs={res['logs']}")


def main() -> int:
    wasm_exec_path = find_wasm_exec()
    with tempfile.TemporaryDirectory(prefix="ambi-webgl2-exec-smoke-") as tmp_str:
        tmp = Path(tmp_str)
        wasm_path = tmp / "smoke.wasm"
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

        hw_name = "chromium-metal" if sys.platform == "darwin" else "chromium-hw"
        hw_angle = "metal" if sys.platform == "darwin" else ("d3d11" if sys.platform == "win32" else "vulkan")
        summary: list[dict] = []
        webgpu_frames: dict[str, tuple[int, int, bytes]] = {}
        hw_webgl2_frames: dict[str, tuple[int, int, bytes]] = {}

        with socketserver.TCPServer(("127.0.0.1", 0), handler) as httpd:
            port = httpd.server_address[1]
            base_url = f"http://127.0.0.1:{port}/"
            thread = threading.Thread(target=httpd.serve_forever, daemon=True)
            thread.start()
            try:
                with sync_playwright() as p:
                    # 1. Chromium hardware WebGPU baseline + lazy-zero assertion.
                    with counts_lock:
                        counts.clear()
                    wg_browser = p.chromium.launch(
                        headless=True,
                        args=["--enable-unsafe-webgpu", f"--use-angle={hw_angle}"],
                    )
                    try:
                        wg_res = run_page(wg_browser, f"{base_url}?dump=1", capture_canvas=False)
                        check_common_smoke("webgpu-baseline", wg_res)
                        webgpu_frames = parse_dumps(wg_res["dumps"])
                        if len(webgpu_frames) != 6:
                            raise AssertionError(f"[webgpu-baseline] expected 6 frame dumps, got {sorted(webgpu_frames)}")
                        with counts_lock:
                            snap = dict(counts)
                        for neg in ("/webgl2_executor.mjs", "/webgl2_shaders_gen.mjs"):
                            if snap.get(neg, 0) != 0:
                                raise AssertionError(f"[webgpu-baseline] unexpected request to {neg}: {snap}")
                        print(f"[webgpu-baseline] PASS 6 dumps, 0 lazy WebGL2 requests, counts={snap}", flush=True)

                        # Independent default-attrs page (preserveDrawingBuffer omitted => false).
                        def_res = run_page(wg_browser, f"{base_url}?backend=webgl2&probeAttrs=1", capture_canvas=False)
                        check_common_smoke("webgl2-default-attrs", def_res)
                        da = def_res["glAttrs"]
                        if da != {
                            "alpha": False,
                            "antialias": False,
                            "depth": False,
                            "stencil": False,
                            "preserveDrawingBuffer": False,
                        }:
                            raise AssertionError(f"[webgl2-default-attrs] unexpected context attrs: {da}")
                        print(f"[webgl2-default-attrs] PASS attrs={da}", flush=True)
                    finally:
                        wg_browser.close()

                    # 2. Four WebGL2 engines with preserveDrawingBuffer=true.
                    engines = [
                        (hw_name, lambda: p.chromium.launch(
                            headless=True,
                            channel="chromium",
                            args=["--use-gl=angle", f"--use-angle={hw_angle}"],
                        )),
                        ("chromium-swiftshader", lambda: p.chromium.launch(
                            headless=True,
                            channel="chromium",
                            args=["--use-gl=angle", "--use-angle=swiftshader", "--enable-unsafe-swiftshader"],
                        )),
                        ("firefox-nightly", lambda: p.firefox.launch(
                            headless=True,
                            env=_firefox_env(tmp),
                        )),
                        ("webkit", lambda: p.webkit.launch(headless=True)),
                    ]
                    for name, launcher in engines:
                        t0 = time.monotonic()
                        browser = launcher()
                        try:
                            res = run_page(
                                browser,
                                f"{base_url}?backend=webgl2&preserve=1&dump=1&probeAttrs=1",
                                capture_canvas=True,
                            )
                        finally:
                            browser.close()
                        elapsed = time.monotonic() - t0
                        check_common_smoke(name, res)
                        attrs = res["glAttrs"]
                        if attrs != {
                            "alpha": False,
                            "antialias": False,
                            "depth": False,
                            "stencil": False,
                            "preserveDrawingBuffer": True,
                        }:
                            raise AssertionError(f"[{name}] unexpected context attrs: {attrs}")

                        frames = parse_dumps(res["dumps"])
                        if len(frames) != 6:
                            raise AssertionError(f"[{name}] expected 6 frame dumps, got {sorted(frames)}")

                        six_rmse, six_max = diff_stats(frames["six_gpu"][2], frames["six_sw"][2])
                        clip_rmse, clip_max = diff_stats(frames["quad_clip_gpu"][2], frames["quad_clip_sw"][2])
                        atlas_rmse, atlas_max = diff_stats(frames["atlas_gpu"][2], frames["atlas_sw"][2])
                        if six_rmse >= 8.0 or six_max > 7:
                            raise AssertionError(f"[{name}] six vs swrender exceeded threshold: RMSE={six_rmse:.3f} maxDiff={six_max}")
                        if clip_rmse >= 2.0 or clip_max > 2:
                            raise AssertionError(f"[{name}] quad_clip vs swrender exceeded threshold: RMSE={clip_rmse:.3f} maxDiff={clip_max}")
                        if atlas_rmse >= 2.0 or atlas_max > 2:
                            raise AssertionError(f"[{name}] atlas vs swrender exceeded threshold: RMSE={atlas_rmse:.3f} maxDiff={atlas_max}")

                        pw, ph, p_rgba = decode_png_rgba(res["canvasPng"])
                        verify_quad_clip_rgba(name, pw, ph, p_rgba)

                        entry = {
                            "engine": name,
                            "elapsed_s": round(elapsed, 2),
                            "six_vs_sw_rmse": round(six_rmse, 4),
                            "six_vs_sw_max": six_max,
                            "clip_vs_sw_rmse": round(clip_rmse, 4),
                            "clip_vs_sw_max": clip_max,
                            "atlas_vs_sw_rmse": round(atlas_rmse, 4),
                            "atlas_vs_sw_max": atlas_max,
                            "canvas_screenshot": "PASS",
                        }
                        summary.append(entry)
                        print(f"[{name}] PASS {json.dumps(entry)}", flush=True)
                        if name == hw_name:
                            hw_webgl2_frames = frames

                    # 3. Chromium Metal WebGPU <-> WebGL2 pixel equivalence.
                    for key in ("six_gpu", "quad_clip_gpu", "atlas_gpu"):
                        rmse, max_d = diff_stats(webgpu_frames[key][2], hw_webgl2_frames[key][2])
                        print(f"[metal-webgpu-vs-webgl2:{key}] RMSE={rmse:.4f} maxDiff={max_d}", flush=True)
                        if rmse >= 1.0 or max_d > 2:
                            raise AssertionError(
                                f"[metal-webgpu-vs-webgl2:{key}] exceeded threshold: RMSE={rmse:.4f} maxDiff={max_d}"
                            )
            finally:
                httpd.shutdown()
                thread.join(timeout=5)

    print(json.dumps({"status": "PASS", "engines": len(summary), "skipped": 0, "summary": summary}))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
