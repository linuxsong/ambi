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

import argparse
import base64
import contextlib
import functools
import hashlib
import http.server
import io
import json
import math
import os
import statistics
import struct
import subprocess
import sys
import tempfile
import threading
import time
import traceback
import zlib
from concurrent.futures import ProcessPoolExecutor
from pathlib import Path

from playwright.sync_api import sync_playwright

sys.dont_write_bytecode = True
os.environ.setdefault("PYTHONDONTWRITEBYTECODE", "1")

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


UNPACK_PROBE_HTML = """<!doctype html>
<html>
<head><meta charset="utf-8"><link rel="icon" href="data:,"><title>UNPACK_ROW_LENGTH Probe</title></head>
<body>
<canvas id="c" width="16" height="16"></canvas>
<script type="module">
import { createGPUExecutor } from "/gpu_executor.mjs";

function makeCmdWriter(mem, off) {
  let pos = off;
  const dv = () => new DataView(mem.buffer);
  const enc = new TextEncoder();
  return {
    reset() { pos = off; },
    len() { return pos - off; },
    u8(v) { dv().setUint8(pos, v); pos += 1; },
    u32(v) { dv().setUint32(pos, v, true); pos += 4; },
    u64(v) { dv().setUint32(pos, v >>> 0, true); dv().setUint32(pos + 4, Math.floor(v / 4294967296), true); pos += 8; },
    str(s) {
      const b = enc.encode(s);
      this.u32(b.length);
      new Uint8Array(mem.buffer, pos, b.length).set(b);
      pos += b.length;
    },
  };
}

async function run() {
  const mem = new WebAssembly.Memory({ initial: 2 });
  const canvas = document.getElementById("c");
  const texLog = [];
  const storeLog = [];
  const origTexSub = WebGL2RenderingContext.prototype.texSubImage2D;
  const origStore = WebGL2RenderingContext.prototype.pixelStorei;
  WebGL2RenderingContext.prototype.texSubImage2D = function(...args) {
    const src = args[args.length - 1];
    texLog.push({ sameMem: src && src.buffer === mem.buffer, byteLen: src ? src.byteLength : -1 });
    return origTexSub.apply(this, args);
  };
  WebGL2RenderingContext.prototype.pixelStorei = function(p, v) {
    if (p === this.UNPACK_ROW_LENGTH) storeLog.push(v);
    return origStore.call(this, p, v);
  };

  let resolveMap = null;
  let rejectMap = null;
  const exec = createGPUExecutor({
    canvases: new Map([[1, canvas]]),
    getWasmMemory: () => mem,
    forceWebGL2: true,
    preserveDrawingBuffer: true,
  });
  let mapBytes = null;
  const bpr = 64; // 16 px stride > 4 px tight row (16 B)
  const tightRow = 16;
  const total = 3 * bpr + tightRow; // tight last row (no trailing padding)
  try {
    await new Promise((resolve, reject) => {
      exec.open(1, {
        onSubmitDone() {},
        onAsyncResult(id, ok, payload) {
          if (id === 1) {
            if (ok) resolve();
            else reject(new Error(JSON.stringify(payload)));
          }
        },
        onDeviceEvent(kind, msg) {
          if (rejectMap) rejectMap(new Error(`device event ${kind}: ${msg}`));
        },
        onMapDone(id, copy, errMsg) {
          if (id !== 2) return;
          if (errMsg) {
            if (rejectMap) rejectMap(new Error("mapRead: " + errMsg));
          } else if (resolveMap) {
            resolveMap(copy);
          }
        },
      });
    });

    const cmd = makeCmdWriter(mem, 0);
    // tex=10 (4x4 RGBA8 CopySrc|CopyDst|TextureBinding|RenderAttachment=0x17), readback buf=20 (64 B MapRead|CopyDst=0x09)
    cmd.u8(2); cmd.u64(10); cmd.u32(2); cmd.u64(0x17); cmd.u32(4); cmd.u32(4); cmd.u32(1); cmd.str("strided");
    cmd.u8(1); cmd.u64(20); cmd.u64(64); cmd.u64(0x09); cmd.str("rb");
    let err = exec.flush(0, cmd.len(), 0, 0);
    if (err) throw new Error("create resources: " + err);

    const stagingOff = 4096;
    const metaOff = 8192;
    const src = new Uint8Array(mem.buffer, stagingOff, total);
    src.fill(0xcd);
    const want = new Uint8Array(64);
    for (let r = 0; r < 4; r += 1) {
      for (let c = 0; c < 4; c += 1) {
        const s = r * bpr + c * 4;
        const d = (r * 4 + c) * 4;
        const px = [r * 60 + c * 7, 25 + r * 30, 200 - c * 40, 255];
        src.set(px, s);
        want.set(px, d);
      }
    }
    const mdv = new DataView(mem.buffer, metaOff, 40);
    mdv.setUint32(0, 0, true); mdv.setUint32(4, 0, true); mdv.setUint32(8, 0, true);
    mdv.setUint32(12, bpr, true); mdv.setUint32(16, 4, true);
    mdv.setUint32(20, 4, true); mdv.setUint32(24, 4, true); mdv.setUint32(28, 1, true);
    mdv.setUint32(32, 0, true); mdv.setUint32(36, 0, true);

    err = exec.writeDirect(1, 10, 0, stagingOff, total, metaOff, 40);
    if (err) throw new Error("writeDirect: " + err);

    cmd.reset();
    cmd.u8(10); cmd.u64(30);
    cmd.u8(25); cmd.u64(30); cmd.u64(10); cmd.u32(0); cmd.u32(0); cmd.u32(0);
    cmd.u64(20); cmd.u64(0); cmd.u32(tightRow); cmd.u32(4); cmd.u32(4); cmd.u32(4); cmd.u32(1);
    cmd.u8(33); cmd.u64(31); cmd.u64(30);
    cmd.u8(34); cmd.u64(31); cmd.u64(1);
    err = exec.flush(0, cmd.len(), stagingOff, 0);
    if (err) throw new Error("copyToBuffer: " + err);

    mapBytes = await new Promise((resolve, reject) => {
      resolveMap = resolve;
      rejectMap = reject;
      exec.mapRead(2, 20, 0, 64);
    });
    const got = new Uint8Array(mapBytes);
    if (got.length !== want.length) throw new Error(`readback length ${got.length} != ${want.length}`);
    for (let i = 0; i < want.length; i += 1) {
      if (got[i] !== want[i]) {
        throw new Error(`pixel byte mismatch at ${i}: got ${got[i]} want ${want[i]}`);
      }
    }
    exec.dispose();
  } finally {
    WebGL2RenderingContext.prototype.texSubImage2D = origTexSub;
    WebGL2RenderingContext.prototype.pixelStorei = origStore;
  }
  return { texLog, storeLog, total, bytesMatched: mapBytes.byteLength };
}

window.__probeDone = false;
run().then((res) => { window.__probeResult = { ok: true, ...res }; window.__probeDone = true; })
  .catch((err) => { window.__probeResult = { ok: false, err: String(err && err.stack || err) }; window.__probeDone = true; });
</script>
</body>
</html>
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


BENCH_HTML = """<!doctype html>
<html>
<head>
<meta charset="utf-8">
<link rel="icon" href="data:,">
<title>FOLLOWUPS #100 WebGL2 Benchmark</title>
</head>
<body>
<canvas id="c" width="256" height="256"></canvas>
<script type="module">
const params = new URLSearchParams(location.search);
const variant = params.get("variant") || "a";
const mode = params.get("mode") || "time";
const draws = Number(params.get("draws") || "300");
const frames = Number(params.get("frames") || "30");
globalThis.__ambiBenchDone = false;
globalThis.__ambiBenchResult = null;
globalThis.__ambiBenchError = null;
const canvas = document.getElementById("c");
const offscreen = canvas.transferControlToOffscreen();
const worker = new Worker("/bench_worker.mjs", { type: "module" });
worker.onmessage = (ev) => {
  const msg = ev.data || {};
  if (msg.type === "result") {
    globalThis.__ambiBenchResult = msg.result;
    globalThis.__ambiBenchDone = true;
  } else if (msg.type === "error") {
    globalThis.__ambiBenchError = msg.error;
    globalThis.__ambiBenchDone = true;
  }
};
worker.onerror = (ev) => {
  globalThis.__ambiBenchError = ev.message || String(ev);
  globalThis.__ambiBenchDone = true;
};
worker.postMessage({ canvas: offscreen, variant, mode, draws, frames }, [offscreen]);
</script>
</body>
</html>
"""

BENCH_WORKER_MJS = """import * as shadersMod from "/webgl2_shaders_gen.mjs";

const PIPELINE_KEYS = Object.keys(shadersMod.PROGRAMS);
const EXPECTED_PIPELINE_KEYS = [
  "vs_glyph:fs_atlas",
  "vs_glyph:fs_glyph",
  "vs_grad_mask:fs_grad_mask",
  "vs_image:fs_image",
  "vs_layer:fs_layer",
  "vs_quad:fs_quad",
  "vs_shadow:fs_shadow",
];
const TTFF_KEYS = ["vs_quad:fs_quad", "vs_glyph:fs_glyph"];
const COUNTED_GL_METHODS = new Set([
  "compileShader",
  "linkProgram",
  "getShaderParameter",
  "getProgramParameter",
  "getShaderInfoLog",
  "getProgramInfoLog",
  "getUniformBlockIndex",
  "uniformBlockBinding",
  "getUniformLocation",
  "uniform1i",
  "uniform2f",
  "createShader",
  "createProgram",
  "deleteShader",
  "deleteProgram",
  "useProgram",
  "blendFuncSeparate",
  "blendEquationSeparate",
  "colorMask",
  "enable",
  "disable",
  "scissor",
  "viewport",
  "clearColor",
  "clear",
  "bindFramebuffer",
  "bindBuffer",
  "bufferData",
  "bufferSubData",
  "bindBufferRange",
  "activeTexture",
  "bindTexture",
  "bindSampler",
  "texStorage2D",
  "texSubImage2D",
  "pixelStorei",
  "vertexAttribPointer",
  "vertexAttribDivisor",
  "enableVertexAttribArray",
  "disableVertexAttribArray",
  "drawArraysInstanced",
  "flush",
  "finish",
  "getError",
  "isContextLost",
]);

function makeCmdBuf(byteLen = 262144) {
  const buf = new ArrayBuffer(byteLen);
  const u8 = new Uint8Array(buf);
  const dv = new DataView(buf);
  const enc = new TextEncoder();
  let pos = 0;
  return {
    buf,
    u8,
    dv,
    reset() { pos = 0; },
    u8v(v) { dv.setUint8(pos++, v); },
    u32(v) { dv.setUint32(pos, v >>> 0, true); pos += 4; },
    u64(v) {
      if (v === -1) {
        dv.setUint32(pos, 0xffffffff, true);
        dv.setUint32(pos + 4, 0xffffffff, true);
      } else {
        dv.setUint32(pos, v >>> 0, true);
        dv.setUint32(pos + 4, Math.floor(v / 0x100000000), true);
      }
      pos += 8;
    },
    f64(v) { dv.setFloat64(pos, v, true); pos += 8; },
    str(s) {
      const b = enc.encode(s);
      this.u32(b.length);
      u8.set(b, pos);
      pos += b.length;
    },
    get len() { return pos; },
  };
}

function encodePipeline(cmd, h, layoutH, modH, srcFactor, meta) {
  const stride = meta.vertexAttribs[0].stride;
  cmd.u8v(9);
  cmd.u64(h); cmd.u64(layoutH); cmd.u64(modH);
  cmd.u32(2); cmd.u8v(srcFactor); cmd.u64(15); cmd.u64(stride); cmd.u32(meta.vertexAttribs.length);
  cmd.str(meta.key); cmd.str(meta.vertexEntry); cmd.str(meta.fragmentEntry);
  for (const attr of meta.vertexAttribs) {
    cmd.u64(attr.offset); cmd.u32(attr.location);
  }
}

function openExecutor(mod, canvas, memRef, preserve) {
  return new Promise((resolve, reject) => {
    const exec = mod.createWebGL2Executor({
      canvases: new Map([[1, canvas]]),
      getWasmMemory: () => memRef,
      preserveDrawingBuffer: preserve,
      shaders: shadersMod,
    });
    exec.open(1, {
      onSubmitDone() {},
      onMapDone() {},
      onDeviceEvent(kind, msg) {
        if (kind === 2) reject(new Error("device lost: " + msg));
      },
      onAsyncResult(id, ok, payload) {
        if (id === 1) {
          if (ok) resolve(exec);
          else reject(new Error(JSON.stringify(payload)));
        }
      },
    });
  });
}

function setupScene(exec, mem, shaderCode, keys, draws = 300) {
  const cmdCap = Math.max(524288, draws * 160 + 65536);
  const cmd = makeCmdBuf(cmdCap);
  const memNeed = cmdCap + 131072;
  if (mem.buffer.byteLength < memNeed) {
    throw new Error(`bench memory buffer too small: ${mem.buffer.byteLength} < ${memNeed}`);
  }
  const origFlush = (n) => {
    const err = exec.flush(0, n, 0, 0);
    if (err) throw new Error("flush failed: " + err);
  };
  const syncArgOff = cmdCap;
  const syncOutOff = cmdCap + 4096;
  const dataOff = cmdCap + 8192;

  const memU8 = new Uint8Array(mem.buffer);
  const memDV = new DataView(mem.buffer);
  const flushCmd = () => {
    memU8.set(cmd.u8.subarray(0, cmd.len), 0);
    origFlush(cmd.len);
  };
  const setU64Mem = (off, v) => { memDV.setUint32(off, v >>> 0, true); memDV.setUint32(off + 4, 0, true); };

  setU64Mem(syncArgOff, 1); setU64Mem(syncArgOff + 8, 1);
  if (exec.syncCall(1, syncArgOff, 16, syncOutOff, 64) < 0) throw new Error("CreateSurface failed");
  setU64Mem(syncArgOff, 1);
  memDV.setUint32(syncArgOff + 8, 2, true);
  memDV.setUint32(syncArgOff + 12, 1, true);
  setU64Mem(syncArgOff + 16, 0x10);
  memDV.setUint32(syncArgOff + 24, 256, true);
  memDV.setUint32(syncArgOff + 28, 256, true);
  memDV.setUint32(syncArgOff + 32, 0, true);
  if (exec.syncCall(3, syncArgOff, 36, syncOutOff, 64) < 0) throw new Error("ConfigureSurface failed");

  cmd.reset();
  // Core resources: VBO(10), UBO(11), mask(12), r8(13), rgba(14), sampler(15), views(16,17,18), shader(20).
  cmd.u8v(1); cmd.u64(10); cmd.u64(4096); cmd.u64(0x28); cmd.str("vbo");
  cmd.u8v(1); cmd.u64(11); cmd.u64(256); cmd.u64(0x48); cmd.str("ubo");
  cmd.u8v(2); cmd.u64(12); cmd.u32(4); cmd.u64(0x06); cmd.u32(256); cmd.u32(1); cmd.u32(1); cmd.str("mask");
  cmd.u8v(2); cmd.u64(13); cmd.u32(1); cmd.u64(0x17); cmd.u32(16); cmd.u32(16); cmd.u32(1); cmd.str("r8");
  cmd.u8v(2); cmd.u64(14); cmd.u32(2); cmd.u64(0x17); cmd.u32(16); cmd.u32(16); cmd.u32(1); cmd.str("rgba");
  cmd.u8v(4); cmd.u64(15); cmd.u8v(0); cmd.str("samp");
  cmd.u8v(3); cmd.u64(16); cmd.u64(12);
  cmd.u8v(3); cmd.u64(17); cmd.u64(13);
  cmd.u8v(3); cmd.u64(18); cmd.u64(14);
  cmd.u8v(5); cmd.u64(20); cmd.str("wgsl"); cmd.str(shaderCode);
  // BGLs: g0_ubo_only(30), g0_ubo_mask(31), g1_tex_only(32), g1_tex_samp(33).
  cmd.u8v(6); cmd.u64(30); cmd.u32(1); cmd.str("g0_u");
  cmd.u32(0); cmd.u64(1); cmd.u8v(1); cmd.u8v(0); cmd.u8v(0);
  cmd.u8v(6); cmd.u64(31); cmd.u32(2); cmd.str("g0_um");
  cmd.u32(0); cmd.u64(1); cmd.u8v(1); cmd.u8v(0); cmd.u8v(0);
  cmd.u32(1); cmd.u64(2); cmd.u8v(0); cmd.u8v(2); cmd.u8v(0);
  cmd.u8v(6); cmd.u64(32); cmd.u32(1); cmd.str("g1_t");
  cmd.u32(0); cmd.u64(2); cmd.u8v(0); cmd.u8v(2); cmd.u8v(0);
  cmd.u8v(6); cmd.u64(33); cmd.u32(2); cmd.str("g1_ts");
  cmd.u32(0); cmd.u64(2); cmd.u8v(0); cmd.u8v(2); cmd.u8v(0);
  cmd.u32(1); cmd.u64(2); cmd.u8v(0); cmd.u8v(0); cmd.u8v(1);
  // Pipeline layouts: l_u(40), l_um(41), l_ut(42), l_umt(43), l_umts(44).
  cmd.u8v(7); cmd.u64(40); cmd.u32(1); cmd.str("l_u"); cmd.u64(30);
  cmd.u8v(7); cmd.u64(41); cmd.u32(1); cmd.str("l_um"); cmd.u64(31);
  cmd.u8v(7); cmd.u64(42); cmd.u32(2); cmd.str("l_ut"); cmd.u64(30); cmd.u64(32);
  cmd.u8v(7); cmd.u64(43); cmd.u32(2); cmd.str("l_umt"); cmd.u64(31); cmd.u64(32);
  cmd.u8v(7); cmd.u64(44); cmd.u32(2); cmd.str("l_umts"); cmd.u64(31); cmd.u64(33);
  // Bind groups: bg0_u(50), bg0_um(51), bg1_r8(52), bg1_rgba_samp(53).
  cmd.u8v(8); cmd.u64(50); cmd.u64(30); cmd.u32(1); cmd.str("bg0_u");
  cmd.u32(0); cmd.u64(11); cmd.u64(0); cmd.u64(256); cmd.u64(0); cmd.u64(0);
  cmd.u8v(8); cmd.u64(51); cmd.u64(31); cmd.u32(2); cmd.str("bg0_um");
  cmd.u32(0); cmd.u64(11); cmd.u64(0); cmd.u64(256); cmd.u64(0); cmd.u64(0);
  cmd.u32(1); cmd.u64(0); cmd.u64(0); cmd.u64(0); cmd.u64(16); cmd.u64(0);
  cmd.u8v(8); cmd.u64(52); cmd.u64(32); cmd.u32(1); cmd.str("bg1_r8");
  cmd.u32(0); cmd.u64(0); cmd.u64(0); cmd.u64(0); cmd.u64(17); cmd.u64(0);
  cmd.u8v(8); cmd.u64(53); cmd.u64(33); cmd.u32(2); cmd.str("bg1_rs");
  cmd.u32(0); cmd.u64(0); cmd.u64(0); cmd.u64(0); cmd.u64(18); cmd.u64(0);
  cmd.u32(1); cmd.u64(0); cmd.u64(0); cmd.u64(0); cmd.u64(0); cmd.u64(15);
  flushCmd();

  // Populate viewport UBO (256, 256, 0, 0) and a simple valid red quad instance in VBO.
  const uboF32 = new Float32Array(mem.buffer, dataOff, 4);
  uboF32[0] = 256; uboF32[1] = 256; uboF32[2] = 0; uboF32[3] = 0;
  let err = exec.writeDirect(0, 11, 0, dataOff, 16, 0, 0);
  if (err) throw new Error("writeDirect ubo failed: " + err);
  const vboF32 = new Float32Array(mem.buffer, dataOff + 256, 24);
  vboF32.set([4, 4, 32, 32, 1, 0, 0, 1, 0, 0, 0, 0, 0, 0, 0, 0, 0, -1, 0, 0, 0, 0, 0, 0]);
  err = exec.writeDirect(0, 10, 0, dataOff + 256, 96, 0, 0);
  if (err) throw new Error("writeDirect vbo failed: " + err);

  const pipelines = [];
  cmd.reset();
  for (let i = 0; i < keys.length; i += 1) {
    const key = keys[i];
    const meta = shadersMod.PROGRAMS[key];
    const hasMask = meta.samplers.some((s) => s.group === 0 && s.binding === 1);
    const hasG1 = meta.samplers.some((s) => s.group === 1);
    const hasSamp = meta.samplers.some((s) => s.needsSampler);
    let layoutH = 40;
    let bg0 = 50;
    let bg1 = 0;
    if (hasMask && !hasG1) { layoutH = 41; bg0 = 51; }
    else if (!hasMask && hasG1) { layoutH = 42; bg0 = 50; bg1 = 52; }
    else if (hasMask && hasG1 && !hasSamp) { layoutH = 43; bg0 = 51; bg1 = 52; }
    else if (hasMask && hasG1 && hasSamp) { layoutH = 44; bg0 = 51; bg1 = 53; }
    const pipeH = 100 + i;
    encodePipeline(cmd, pipeH, layoutH, 20, meta.premultiplied ? 0 : 1, meta);
    pipelines.push({ key, pipeH, bg0, bg1 });
  }
  return { exec, cmd, flushCmd, pipelines, syncArgOff, syncOutOff, memDV, setU64Mem };
}

function submitFrame(ctx, seq, drawList, onBeforePresent = null) {
  const { exec, cmd, flushCmd, syncArgOff, syncOutOff, memDV, setU64Mem } = ctx;
  const base = 10000 + seq * 8;
  const texH = base;
  const viewH = base + 1;
  const encH = base + 2;
  const passH = base + 3;
  const cbH = base + 4;

  // Full presentation lifecycle: CurrentTexture -> view -> pass..draws..submit -> release -> Present.
  setU64Mem(syncArgOff, 1);
  setU64Mem(syncArgOff + 8, texH);
  if (exec.syncCall(5, syncArgOff, 16, syncOutOff, 64) !== 4 || memDV.getUint32(syncOutOff, true) !== 1) {
    throw new Error("CurrentTexture failed on frame " + seq);
  }

  cmd.reset();
  cmd.u8v(3); cmd.u64(viewH); cmd.u64(texH);
  cmd.u8v(10); cmd.u64(encH);
  cmd.u8v(26); cmd.u64(passH); cmd.u64(encH); cmd.u64(viewH);
  cmd.u8v(0); cmd.u8v(0); cmd.f64(0); cmd.f64(0); cmd.f64(0); cmd.f64(1); cmd.str("bench");
  for (let i = 0; i < drawList.length; i += 1) {
    const p = drawList[i];
    cmd.u8v(27); cmd.u64(passH); cmd.u64(p.pipeH);
    cmd.u8v(28); cmd.u64(passH); cmd.u32(0); cmd.u64(p.bg0);
    if (p.bg1 !== 0) {
      cmd.u8v(28); cmd.u64(passH); cmd.u32(1); cmd.u64(p.bg1);
    }
    cmd.u8v(29); cmd.u64(passH); cmd.u32(0); cmd.u64(10); cmd.u64(0); cmd.u64(-1);
    cmd.u8v(30); cmd.u64(passH); cmd.u32(0); cmd.u32(0); cmd.u32(256); cmd.u32(256);
    cmd.u8v(31); cmd.u64(passH); cmd.u32(6); cmd.u32(1); cmd.u32(0); cmd.u32(0);
  }
  cmd.u8v(32); cmd.u64(passH);
  cmd.u8v(33); cmd.u64(cbH); cmd.u64(encH);
  cmd.u8v(34); cmd.u64(cbH); cmd.u64(seq);
  cmd.u8v(21); cmd.u64(cbH);
  cmd.u8v(20); cmd.u64(encH);
  cmd.u8v(13); cmd.u64(viewH);
  cmd.u8v(12); cmd.u64(texH);
  flushCmd();

  if (onBeforePresent) onBeforePresent();

  setU64Mem(syncArgOff, 1);
  if (exec.syncCall(6, syncArgOff, 8, syncOutOff, 64) !== 4 || memDV.getUint32(syncOutOff, true) !== 1) {
    throw new Error("Present failed on frame " + seq);
  }
}

function statsSummary(arr) {
  const sorted = [...arr].sort((a, b) => a - b);
  const mid = Math.floor(sorted.length / 2);
  const median = sorted.length % 2 === 1 ? sorted[mid] : (sorted[mid - 1] + sorted[mid]) / 2;
  const p95Idx = Math.min(sorted.length - 1, Math.ceil(sorted.length * 0.95) - 1);
  return { median_ms: +median.toFixed(4), p95_ms: +sorted[p95Idx].toFixed(4) };
}

async function runBench({ canvas, variant, mode, draws, frames }) {
  const mod = await import(variant === "a" ? "/exec_a.mjs" : "/exec_b.mjs");
  const shaderResp = await fetch("/shader_source.wgsl");
  if (!shaderResp.ok) throw new Error("failed to fetch /shader_source.wgsl");
  const shaderCode = await shaderResp.text();
  const sha = shadersMod.sha256Hex(shaderCode);
  if (sha !== shadersMod.EXPECTED_WGSL_SHA256) {
    throw new Error(`shader SHA-256 mismatch: ${sha} != ${shadersMod.EXPECTED_WGSL_SHA256}`);
  }

  let glRaw = null;
  const counts = {};
  const bump = (k) => { counts[k] = (counts[k] || 0) + 1; };
  const origGetContext = OffscreenCanvas.prototype.getContext;
  if (mode === "count") {
    OffscreenCanvas.prototype.getContext = function(kind, attrs) {
      const ctx = origGetContext.call(this, kind, attrs);
      if (kind !== "webgl2" || !ctx) return ctx;
      glRaw = ctx;
      return new Proxy(ctx, {
        get(target, prop) {
          const val = Reflect.get(target, prop, target);
          if (typeof val !== "function") return val;
          return (...args) => {
            if (prop === "getShaderParameter" && args[1] === target.COMPILE_STATUS) bump("compileStatus");
            if (prop === "getProgramParameter" && args[1] === target.LINK_STATUS) bump("linkStatus");
            if (prop === "getProgramParameter" && args[1] === 0x91b1) bump("completionStatus");
            if (COUNTED_GL_METHODS.has(prop)) {
              bump(prop);
            }
            return val.apply(target, args);
          };
        },
      });
    };
  } else {
    OffscreenCanvas.prototype.getContext = function(kind, attrs) {
      const ctx = origGetContext.call(this, kind, attrs);
      if (kind === "webgl2" && ctx) glRaw = ctx;
      return ctx;
    };
  }

  const memBytes = Math.max(1048576, draws * 160 + 262144);
  const mem = { buffer: new ArrayBuffer(memBytes) };
  const exec = await openExecutor(mod, canvas, mem, false);

  // Isolated cold-start 2-pipeline TTFF mode (never loads or compiles the other 5 pipelines).
  if (mode === "ttff") {
    const ctx2 = setupScene(exec, mem, shaderCode, TTFF_KEYS, draws);
    const t2 = performance.now();
    ctx2.flushCmd();
    submitFrame(ctx2, 1, ctx2.pipelines);
    const ttff2NoFinishMs = performance.now() - t2;
    glRaw.finish();
    const ttff2WithFinishMs = performance.now() - t2;
    exec.dispose();
    return {
      variant,
      mode,
      pipelines: TTFF_KEYS.length,
      ttff_2_no_finish_ms: +ttff2NoFinishMs.toFixed(4),
      ttff_2_with_finish_ms: +ttff2WithFinishMs.toFixed(4),
    };
  }

  const ctx7 = setupScene(exec, mem, shaderCode, PIPELINE_KEYS, draws);
  const resetCounts = () => { for (const k of Object.keys(counts)) delete counts[k]; };
  const snapCounts = () => ({ ...counts });

  if (mode === "count") {
    const sortedKeys = [...PIPELINE_KEYS].sort();
    if (sortedKeys.length !== EXPECTED_PIPELINE_KEYS.length || sortedKeys.some((k, i) => k !== EXPECTED_PIPELINE_KEYS[i])) {
      throw new Error("unexpected pipeline keys: " + JSON.stringify(sortedKeys));
    }

    resetCounts();
    ctx7.flushCmd();
    submitFrame(ctx7, 1, ctx7.pipelines);
    glRaw.finish();
    const coldCounts = snapCounts();
    if ((coldCounts.drawArraysInstanced || 0) < EXPECTED_PIPELINE_KEYS.length) {
      throw new Error("expected >=1 draw per pipeline, got " + JSON.stringify(coldCounts));
    }

    const steadyList = [];
    for (let i = 0; i < draws; i += 1) {
      steadyList.push(ctx7.pipelines[i % ctx7.pipelines.length]);
    }
    resetCounts();
    submitFrame(ctx7, 2, steadyList);
    const steadyCounts = snapCounts();

    // Sentinel pixel check (vs_quad red rect at top-left [4..36, 4..36] and black background).
    const quadPipe = ctx7.pipelines.find((p) => p.key === "vs_quad:fs_quad");
    const fgPx = new Uint8Array(4);
    const bgPx = new Uint8Array(4);
    submitFrame(ctx7, 3, [quadPipe], () => {
      glRaw.finish();
      glRaw.readPixels(20, 256 - 20 - 1, 1, 1, glRaw.RGBA, glRaw.UNSIGNED_BYTE, fgPx);
      glRaw.readPixels(200, 50, 1, 1, glRaw.RGBA, glRaw.UNSIGNED_BYTE, bgPx);
    });
    if (fgPx[0] < 200 || fgPx[1] > 16 || fgPx[2] > 16 || fgPx[3] !== 255) {
      throw new Error("sentinel foreground pixel mismatch: " + Array.from(fgPx).join(","));
    }
    if (bgPx[0] > 16 || bgPx[1] > 16 || bgPx[2] > 16 || bgPx[3] !== 255) {
      throw new Error("sentinel background pixel mismatch: " + Array.from(bgPx).join(","));
    }

    // Drain GL errors outside the counted windows and assert NO_ERROR.
    const glErrs = [];
    for (let i = 0; i < 64; i += 1) {
      const code = glRaw.getError();
      if (code === glRaw.NO_ERROR) break;
      glErrs.push("0x" + code.toString(16));
    }
    if (glErrs.length > 0) {
      throw new Error("non-zero GL errors in count pass: " + glErrs.join(","));
    }

    exec.dispose();
    return {
      variant,
      mode,
      pipelines: EXPECTED_PIPELINE_KEYS.length,
      pipeline_keys: sortedKeys,
      draws,
      sentinel_pixel_ok: true,
      gl_error: "NO_ERROR",
      cold_counts: coldCounts,
      steady_counts: steadyCounts,
    };
  }

  // Timing mode (zero Proxy overhead, full presentation lifecycle per frame).
  const tCold0 = performance.now();
  ctx7.flushCmd();
  submitFrame(ctx7, 1, ctx7.pipelines);
  const coldNoFinishMs = performance.now() - tCold0;
  glRaw.finish();
  const coldWithFinishMs = performance.now() - tCold0;

  // Warmup.
  const steadyList = [];
  for (let i = 0; i < draws; i += 1) {
    steadyList.push(ctx7.pipelines[i % ctx7.pipelines.length]);
  }
  for (let w = 0; w < 3; w += 1) {
    submitFrame(ctx7, 10 + w, steadyList);
  }
  glRaw.finish();

  const frameNoFinish = [];
  const frameWithFinish = [];
  for (let f = 0; f < frames; f += 1) {
    const t0 = performance.now();
    submitFrame(ctx7, 100 + f, steadyList);
    const dtNo = performance.now() - t0;
    glRaw.finish();
    const dtWith = performance.now() - t0;
    frameNoFinish.push(dtNo);
    frameWithFinish.push(dtWith);
  }
  exec.dispose();

  return {
    variant,
    mode,
    draws,
    frames,
    cold_7_no_finish_ms: +coldNoFinishMs.toFixed(4),
    cold_7_with_finish_ms: +coldWithFinishMs.toFixed(4),
    steady_no_finish: statsSummary(frameNoFinish),
    steady_with_finish: statsSummary(frameWithFinish),
  };
}

onmessage = (ev) => {
  const data = ev.data || {};
  if (!data.canvas) return;
  runBench(data)
    .then((result) => postMessage({ type: "result", result }))
    .catch((err) => postMessage({ type: "error", error: err && err.stack ? err.stack : String(err) }));
};
"""


def extract_shader_source() -> str:
    pipeline_go = REPO_ROOT / "internal" / "gpu" / "pipeline.go"
    src = pipeline_go.read_text(encoding="utf-8")
    marker = "const shaderSource = `"
    start = src.index(marker) + len(marker)
    end = src.index("`", start)
    return src[start:end]


def launch_persistent_engine(p, engine: str, user_data_dir: Path, tmp: Path):
    hw_angle = "metal" if sys.platform == "darwin" else ("d3d11" if sys.platform == "win32" else "vulkan")
    if engine in ("chromium-metal", "chromium-hw"):
        return p.chromium.launch_persistent_context(
            str(user_data_dir),
            headless=True,
            channel="chromium",
            args=["--use-gl=angle", f"--use-angle={hw_angle}", "--disable-gpu-shader-disk-cache"],
            viewport={"width": 300, "height": 300},
            device_scale_factor=1,
        )
    if engine == "chromium-swiftshader":
        return p.chromium.launch_persistent_context(
            str(user_data_dir),
            headless=True,
            channel="chromium",
            args=[
                "--use-gl=angle",
                "--use-angle=swiftshader",
                "--enable-unsafe-swiftshader",
                "--disable-gpu-shader-disk-cache",
            ],
            viewport={"width": 300, "height": 300},
            device_scale_factor=1,
        )
    if engine == "firefox-nightly":
        return p.firefox.launch_persistent_context(
            str(user_data_dir),
            headless=True,
            env=_firefox_env(user_data_dir),
            viewport={"width": 300, "height": 300},
            device_scale_factor=1,
        )
    if engine == "webkit":
        return p.webkit.launch_persistent_context(
            str(user_data_dir),
            headless=True,
            viewport={"width": 300, "height": 300},
            device_scale_factor=1,
        )
    raise ValueError(f"unsupported bench engine: {engine}")


def run_bench_once(p, engine: str, url: str, tmp: Path) -> dict:
    with tempfile.TemporaryDirectory(prefix=f"ambi-bench-{engine}-") as prof_dir:
        ctx = launch_persistent_engine(p, engine, Path(prof_dir), tmp)
        page = ctx.pages[0] if ctx.pages else ctx.new_page()
        page_errors: list[str] = []
        page.on("pageerror", lambda err: page_errors.append(str(err)))
        try:
            page.goto(url, wait_until="domcontentloaded")
            page.wait_for_function("() => globalThis.__ambiBenchDone === true", timeout=150000)
            err = page.evaluate("() => globalThis.__ambiBenchError")
            if err or page_errors:
                raise RuntimeError(f"bench failed ({engine} {url}): worker={err} page={page_errors}")
            return page.evaluate("() => globalThis.__ambiBenchResult")
        finally:
            ctx.close()


def pct_delta(base: float, cand: float) -> float:
    if base == 0:
        return 0.0
    return round(((cand - base) / base) * 100.0, 2)


def run_bench_mode(args: argparse.Namespace) -> int:
    if bool(args.baseline_executor) == bool(args.baseline_ref):
        raise SystemExit("--bench requires exactly one of --baseline-executor or --baseline-ref")
    hw_name = "chromium-metal" if sys.platform == "darwin" else "chromium-hw"
    engines = [e.strip() for e in args.engines.split(",") if e.strip()] if args.engines else [hw_name, "chromium-swiftshader"]
    shader_source = extract_shader_source()

    with tempfile.TemporaryDirectory(prefix="ambi-webgl2-bench-") as tmp_str:
        tmp = Path(tmp_str)
        if args.baseline_executor:
            baseline_bytes = Path(args.baseline_executor).read_bytes()
            baseline_label = args.baseline_executor
        else:
            baseline_bytes = subprocess.check_output(
                ["git", "show", f"{args.baseline_ref}:internal/gpu/browser/js/webgl2_executor.mjs"],
                cwd=str(REPO_ROOT),
            )
            baseline_label = args.baseline_ref

        routes = {
            "/bench": ("text/html; charset=utf-8", BENCH_HTML.encode("utf-8")),
            "/bench_worker.mjs": ("text/javascript; charset=utf-8", BENCH_WORKER_MJS.encode("utf-8")),
            "/webgl2_shaders_gen.mjs": ("text/javascript; charset=utf-8", WEBGL2_SHADERS_JS.read_bytes()),
            "/shader_source.wgsl": ("text/plain; charset=utf-8", shader_source.encode("utf-8")),
            "/exec_a.mjs": ("text/javascript; charset=utf-8", baseline_bytes),
            "/exec_b.mjs": ("text/javascript; charset=utf-8", WEBGL2_EXECUTOR_JS.read_bytes()),
        }
        handler = functools.partial(CountingHandler, routes=routes)
        report: dict = {
            "baseline": baseline_label,
            "candidate": str(WEBGL2_EXECUTOR_JS),
            "rounds": args.rounds,
            "draws": args.draws,
            "frames": args.frames,
            "engines": {},
        }

        with http.server.HTTPServer(("127.0.0.1", 0), handler) as httpd:
            port = httpd.server_address[1]
            base_url = f"http://127.0.0.1:{port}/bench"
            thread = threading.Thread(target=httpd.serve_forever, daemon=True)
            thread.start()
            try:
                with sync_playwright() as p:
                    for engine in engines:
                        # Pass 1: Proxy call-count verification (A and B separately).
                        cnt_a = run_bench_once(p, engine, f"{base_url}?variant=a&mode=count&draws={args.draws}&frames={args.frames}", tmp)
                        cnt_b = run_bench_once(p, engine, f"{base_url}?variant=b&mode=count&draws={args.draws}&frames={args.frames}", tmp)
                        # Pass 2: Clean alternating A-B-A-B timing rounds (zero Proxy).
                        samples: dict[str, list[dict]] = {"a": [], "b": []}
                        ttff_samples: dict[str, list[dict]] = {"a": [], "b": []}
                        for r in range(args.rounds):
                            order = ("a", "b") if r % 2 == 0 else ("b", "a")
                            for v in order:
                                res = run_bench_once(p, engine, f"{base_url}?variant={v}&mode=time&draws={args.draws}&frames={args.frames}", tmp)
                                samples[v].append(res)
                            for v in order:
                                tres = run_bench_once(p, engine, f"{base_url}?variant={v}&mode=ttff&draws={args.draws}&frames={args.frames}", tmp)
                                ttff_samples[v].append(tres)

                        def med(src: dict[str, list[dict]], v: str, key: str, sub: str | None = None) -> float:
                            vals = [s[key][sub] if sub else s[key] for s in src[v]]
                            return round(statistics.median(vals), 4)

                        summary = {
                            "counts": {"baseline": cnt_a, "candidate": cnt_b},
                            "cold_7_no_finish_ms": {
                                "baseline": med(samples, "a", "cold_7_no_finish_ms"),
                                "candidate": med(samples, "b", "cold_7_no_finish_ms"),
                                "delta_pct": pct_delta(med(samples, "a", "cold_7_no_finish_ms"), med(samples, "b", "cold_7_no_finish_ms")),
                            },
                            "cold_7_with_finish_ms": {
                                "baseline": med(samples, "a", "cold_7_with_finish_ms"),
                                "candidate": med(samples, "b", "cold_7_with_finish_ms"),
                                "delta_pct": pct_delta(med(samples, "a", "cold_7_with_finish_ms"), med(samples, "b", "cold_7_with_finish_ms")),
                            },
                            "ttff_2_no_finish_ms": {
                                "baseline": med(ttff_samples, "a", "ttff_2_no_finish_ms"),
                                "candidate": med(ttff_samples, "b", "ttff_2_no_finish_ms"),
                                "delta_pct": pct_delta(med(ttff_samples, "a", "ttff_2_no_finish_ms"), med(ttff_samples, "b", "ttff_2_no_finish_ms")),
                            },
                            "ttff_2_with_finish_ms": {
                                "baseline": med(ttff_samples, "a", "ttff_2_with_finish_ms"),
                                "candidate": med(ttff_samples, "b", "ttff_2_with_finish_ms"),
                                "delta_pct": pct_delta(med(ttff_samples, "a", "ttff_2_with_finish_ms"), med(ttff_samples, "b", "ttff_2_with_finish_ms")),
                            },
                            "steady_no_finish_median_ms": {
                                "baseline": med(samples, "a", "steady_no_finish", "median_ms"),
                                "candidate": med(samples, "b", "steady_no_finish", "median_ms"),
                                "delta_pct": pct_delta(med(samples, "a", "steady_no_finish", "median_ms"), med(samples, "b", "steady_no_finish", "median_ms")),
                            },
                            "steady_no_finish_p95_ms": {
                                "baseline": med(samples, "a", "steady_no_finish", "p95_ms"),
                                "candidate": med(samples, "b", "steady_no_finish", "p95_ms"),
                                "delta_pct": pct_delta(med(samples, "a", "steady_no_finish", "p95_ms"), med(samples, "b", "steady_no_finish", "p95_ms")),
                            },
                            "steady_with_finish_median_ms": {
                                "baseline": med(samples, "a", "steady_with_finish", "median_ms"),
                                "candidate": med(samples, "b", "steady_with_finish", "median_ms"),
                                "delta_pct": pct_delta(med(samples, "a", "steady_with_finish", "median_ms"), med(samples, "b", "steady_with_finish", "median_ms")),
                            },
                            "steady_with_finish_p95_ms": {
                                "baseline": med(samples, "a", "steady_with_finish", "p95_ms"),
                                "candidate": med(samples, "b", "steady_with_finish", "p95_ms"),
                                "delta_pct": pct_delta(med(samples, "a", "steady_with_finish", "p95_ms"), med(samples, "b", "steady_with_finish", "p95_ms")),
                            },
                            "raw_samples": samples,
                            "raw_ttff_samples": ttff_samples,
                        }
                        report["engines"][engine] = summary
                        print(f"[bench:{engine}] {json.dumps(summary)}", flush=True)
            finally:
                httpd.shutdown()
                thread.join(timeout=5)

    text = json.dumps(report, indent=2)
    if args.output:
        Path(args.output).write_text(text + "\n", encoding="utf-8")
    print(text)
    return 0


def _default_workers(cap: int) -> int:
    return min(cap, max(1, (os.cpu_count() or 2) // 2))


def parse_args() -> argparse.Namespace:
    parser = argparse.ArgumentParser(description="WebGL2 fallback executor smoke gate and A/B benchmark")
    parser.add_argument("--bench", action="store_true", help="Run alternating A/B browser benchmark")
    parser.add_argument("--baseline-executor", default="", help="Path to baseline webgl2_executor.mjs")
    parser.add_argument("--baseline-ref", default="", help="Git ref supplying baseline webgl2_executor.mjs")
    parser.add_argument("--engines", default="", help="Comma-separated engine names for --bench")
    parser.add_argument("--rounds", type=int, default=4, help="Alternating A/B rounds (default: 4)")
    parser.add_argument("--draws", type=int, default=300, help="Steady-state draws per frame (default: 300)")
    parser.add_argument("--frames", type=int, default=30, help="Measured frames per round (default: 30)")
    parser.add_argument("--output", default="", help="Optional JSON output path for --bench")
    parser.add_argument(
        "--workers",
        type=int,
        default=_default_workers(5),
        help="Concurrent smoke worker processes (1 for serial; default min(5, max(1, cpu//2)); ignored in --bench)",
    )
    return parser.parse_args()


def run_unpack_row_length_probe(browser, probe_url: str, label: str) -> dict:
    ctx = browser.new_context(viewport={"width": 64, "height": 64})
    page = ctx.new_page()
    errors: list[str] = []
    page.on("pageerror", lambda e: errors.append(str(e)))
    try:
        page.goto(probe_url, wait_until="load", timeout=15000)
        page.wait_for_function("() => window.__probeDone === true", timeout=15000)
        res = page.evaluate("() => window.__probeResult")
    finally:
        ctx.close()
    if errors:
        raise AssertionError(f"[{label}] unpack_probe page errors: {errors}")
    if not res or not res.get("ok"):
        raise AssertionError(f"[{label}] unpack_probe failed: {res}")
    tex_log = res["texLog"]
    store_log = res["storeLog"]
    if len(tex_log) != 1 or not tex_log[0]["sameMem"] or tex_log[0]["byteLen"] != res["total"]:
        raise AssertionError(f"[{label}] unpack_probe expected zero-copy texSubImage2D from wasm memory, got {tex_log}")
    if store_log != [16, 0]:
        raise AssertionError(f"[{label}] unpack_probe expected UNPACK_ROW_LENGTH [16, 0], got {store_log}")
    if res["bytesMatched"] != 64:
        raise AssertionError(f"[{label}] unpack_probe bytesMatched={res['bytesMatched']}, want 64")
    return res


def _run_webgl2_smoke_worker(task: tuple[str, str, str, str, str, str]) -> dict:
    name, url, def_url, hw_name, hw_angle, worker_tmp_str = task
    worker_tmp = Path(worker_tmp_str)
    worker_tmp.mkdir(parents=True, exist_ok=True)
    buf = io.StringIO()
    err_tb = ""
    entry = None
    frames = None
    try:
        with contextlib.redirect_stdout(buf):
            with sync_playwright() as p:
                if name == "baseline":
                    wg_browser = p.chromium.launch(
                        headless=True,
                        args=["--enable-unsafe-webgpu", f"--use-angle={hw_angle}"],
                    )
                    try:
                        wg_res = run_page(wg_browser, f"{url}?dump=1", capture_canvas=False)
                        check_common_smoke("webgpu-baseline", wg_res)
                        frames = parse_dumps(wg_res["dumps"])
                        if len(frames) != 6:
                            raise AssertionError(f"[webgpu-baseline] expected 6 frame dumps, got {sorted(frames)}")

                        # Independent default-attrs page (preserveDrawingBuffer omitted => false);
                        # served from webgl2_httpd so baseline_httpd tracks only the WebGPU run.
                        def_res = run_page(wg_browser, f"{def_url}?backend=webgl2&probeAttrs=1", capture_canvas=False)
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
                else:
                    t0 = time.monotonic()
                    if name == hw_name:
                        browser = p.chromium.launch(
                            headless=True,
                            channel="chromium",
                            args=["--use-gl=angle", f"--use-angle={hw_angle}"],
                        )
                    elif name == "chromium-swiftshader":
                        browser = p.chromium.launch(
                            headless=True,
                            channel="chromium",
                            args=["--use-gl=angle", "--use-angle=swiftshader", "--enable-unsafe-swiftshader"],
                        )
                    elif name == "firefox-nightly":
                        browser = p.firefox.launch(
                            headless=True,
                            env=_firefox_env(worker_tmp),
                        )
                    elif name == "webkit":
                        browser = p.webkit.launch(headless=True)
                    else:
                        raise ValueError(f"unknown webgl2 worker: {name}")
                    try:
                        res = run_page(
                            browser,
                            f"{url}?backend=webgl2&preserve=1&dump=1&probeAttrs=1",
                            capture_canvas=True,
                        )
                        probe = run_unpack_row_length_probe(browser, f"{url}unpack_probe.html", name)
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

                    parsed = parse_dumps(res["dumps"])
                    if len(parsed) != 6:
                        raise AssertionError(f"[{name}] expected 6 frame dumps, got {sorted(parsed)}")

                    six_rmse, six_max = diff_stats(parsed["six_gpu"][2], parsed["six_sw"][2])
                    clip_rmse, clip_max = diff_stats(parsed["quad_clip_gpu"][2], parsed["quad_clip_sw"][2])
                    atlas_rmse, atlas_max = diff_stats(parsed["atlas_gpu"][2], parsed["atlas_sw"][2])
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
                        "unpack_row_length_zero_copy": probe["storeLog"],
                    }
                    print(f"[{name}] PASS {json.dumps(entry)}", flush=True)
                    if name == hw_name:
                        frames = parsed
    except BaseException:
        err_tb = traceback.format_exc()
    return {"name": name, "stdout": buf.getvalue(), "entry": entry, "frames": frames, "error": err_tb}


def main() -> int:
    args = parse_args()
    if args.bench:
        return run_bench_mode(args)
    if args.workers < 1:
        raise SystemExit(f"invalid --workers={args.workers}; must be >= 1")
    wasm_exec_path = find_wasm_exec()
    with tempfile.TemporaryDirectory(prefix="ambi-webgl2-exec-smoke-") as tmp_str:
        tmp = Path(tmp_str)
        wasm_path = tmp / "smoke.wasm"
        print(f"Building internal/cmd/web-gpu-smoke (js/wasm)... (workers={args.workers})", flush=True)
        build_smoke_wasm(wasm_path)

        routes = {
            "/": ("text/html; charset=utf-8", INDEX_HTML.encode("utf-8")),
            "/unpack_probe.html": ("text/html; charset=utf-8", UNPACK_PROBE_HTML.encode("utf-8")),
            "/worker.mjs": ("text/javascript; charset=utf-8", WORKER_MJS.encode("utf-8")),
            "/gpu_executor.mjs": ("text/javascript; charset=utf-8", EXECUTOR_JS.read_bytes()),
            "/webgl2_executor.mjs": ("text/javascript; charset=utf-8", WEBGL2_EXECUTOR_JS.read_bytes()),
            "/webgl2_shaders_gen.mjs": ("text/javascript; charset=utf-8", WEBGL2_SHADERS_JS.read_bytes()),
            "/wasm_exec.js": ("text/javascript; charset=utf-8", wasm_exec_path.read_bytes()),
            "/smoke.wasm": ("application/wasm", wasm_path.read_bytes()),
        }
        # Physically isolate the WebGPU baseline port so concurrent WebGL2 workers
        # can never contaminate the 0 lazy /webgl2_* request count assertion.
        baseline_counts: dict[str, int] = {}
        baseline_counts_lock = threading.Lock()
        baseline_handler = functools.partial(
            CountingHandler, routes=routes, counts=baseline_counts, counts_lock=baseline_counts_lock
        )
        webgl2_handler = functools.partial(CountingHandler, routes=routes, counts=None, counts_lock=None)

        hw_name = "chromium-metal" if sys.platform == "darwin" else "chromium-hw"
        hw_angle = "metal" if sys.platform == "darwin" else ("d3d11" if sys.platform == "win32" else "vulkan")
        summary: list[dict] = []
        webgpu_frames: dict[str, tuple[int, int, bytes]] = {}
        hw_webgl2_frames: dict[str, tuple[int, int, bytes]] = {}

        with (
            http.server.ThreadingHTTPServer(("127.0.0.1", 0), baseline_handler) as baseline_httpd,
            http.server.ThreadingHTTPServer(("127.0.0.1", 0), webgl2_handler) as webgl2_httpd,
        ):
            baseline_url = f"http://127.0.0.1:{baseline_httpd.server_address[1]}/"
            webgl2_url = f"http://127.0.0.1:{webgl2_httpd.server_address[1]}/"
            baseline_thread = threading.Thread(target=baseline_httpd.serve_forever, daemon=True)
            webgl2_thread = threading.Thread(target=webgl2_httpd.serve_forever, daemon=True)
            baseline_thread.start()
            webgl2_thread.start()
            try:
                tasks = [
                    ("baseline", baseline_url, webgl2_url, hw_name, hw_angle, str(tmp / "worker-baseline")),
                    (hw_name, webgl2_url, webgl2_url, hw_name, hw_angle, str(tmp / f"worker-{hw_name}")),
                    ("chromium-swiftshader", webgl2_url, webgl2_url, hw_name, hw_angle, str(tmp / "worker-chromium-swiftshader")),
                    ("firefox-nightly", webgl2_url, webgl2_url, hw_name, hw_angle, str(tmp / "worker-firefox-nightly")),
                    ("webkit", webgl2_url, webgl2_url, hw_name, hw_angle, str(tmp / "worker-webkit")),
                ]
                if args.workers == 1:
                    results = [_run_webgl2_smoke_worker(t) for t in tasks]
                else:
                    with ProcessPoolExecutor(max_workers=min(args.workers, len(tasks))) as pool:
                        results = list(pool.map(_run_webgl2_smoke_worker, tasks))

                with baseline_counts_lock:
                    snap = dict(baseline_counts)

                failed = False
                for res in results:
                    if res["name"] == "baseline" and not res["error"]:
                        for neg in ("/webgl2_executor.mjs", "/webgl2_shaders_gen.mjs"):
                            if snap.get(neg, 0) != 0:
                                raise AssertionError(f"[webgpu-baseline] unexpected request to {neg}: {snap}")
                        print(f"[webgpu-baseline] PASS 6 dumps, 0 lazy WebGL2 requests, counts={snap}", flush=True)
                    if res["stdout"]:
                        sys.stdout.write(res["stdout"])
                        sys.stdout.flush()
                    if res["error"]:
                        sys.stderr.write(f"[worker:{res['name']}] FAILED:\n{res['error']}\n")
                        sys.stderr.flush()
                        failed = True
                    elif res["name"] == "baseline":
                        webgpu_frames = res["frames"]
                    else:
                        summary.append(res["entry"])
                        if res["name"] == hw_name:
                            hw_webgl2_frames = res["frames"]
                if failed:
                    raise SystemExit(1)

                # 3. Chromium Metal WebGPU <-> WebGL2 pixel equivalence.
                for key in ("six_gpu", "quad_clip_gpu", "atlas_gpu"):
                    rmse, max_d = diff_stats(webgpu_frames[key][2], hw_webgl2_frames[key][2])
                    print(f"[metal-webgpu-vs-webgl2:{key}] RMSE={rmse:.4f} maxDiff={max_d}", flush=True)
                    if rmse >= 1.0 or max_d > 2:
                        raise AssertionError(
                            f"[metal-webgpu-vs-webgl2:{key}] exceeded threshold: RMSE={rmse:.4f} maxDiff={max_d}"
                        )
            finally:
                baseline_httpd.shutdown()
                webgl2_httpd.shutdown()
                baseline_thread.join(timeout=5)
                webgl2_thread.join(timeout=5)

    print(json.dumps({"status": "PASS", "engines": len(summary), "skipped": 0, "summary": summary}))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
