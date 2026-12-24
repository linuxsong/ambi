#!/usr/bin/env python3
"""Cross-browser WebGL2 GLSL ES 3.00 compilation, linking, and full reflection
gate for ADR-084 stage 5A-1.

Verifies all 7 generated shader programs across 4 engines with 0 SKIP:
1. Chromium (Metal)
2. Chromium (SwiftShader)
3. Firefox Nightly (isolated profile env)
4. WebKit
"""

from __future__ import annotations

import functools
import http.server
import json
import os
import socketserver
import sys
import tempfile
import threading
from pathlib import Path

from playwright.sync_api import sync_playwright

REPO_ROOT = Path(__file__).resolve().parents[2]
SHADERS_MJS = REPO_ROOT / "internal" / "gpu" / "browser" / "js" / "webgl2_shaders_gen.mjs"

INDEX_HTML = """<!doctype html>
<html>
<head><meta charset="utf-8"><link rel="icon" href="data:,"><title>ADR-084 Stage 5A-1 WebGL2 Shader Smoke</title></head>
<body>
<canvas id="c" width="64" height="64"></canvas>
<script type="module">
import { EXPECTED_WGSL_SHA256, PROGRAMS, sha256Hex } from "/webgl2_shaders_gen.mjs";

function compileShader(gl, type, source) {
  const sh = gl.createShader(type);
  gl.shaderSource(sh, source);
  gl.compileShader(sh);
  const ok = Boolean(gl.getShaderParameter(sh, gl.COMPILE_STATUS));
  const log = gl.getShaderInfoLog(sh) || "";
  return { shader: sh, ok, log };
}

function runAll() {
  const canvas = document.getElementById("c");
  const gl = canvas.getContext("webgl2", { antialias: false, preserveDrawingBuffer: true });
  if (!gl) {
    return { fatal: "webgl2 context unavailable" };
  }
  const dbg = gl.getExtension("WEBGL_debug_renderer_info");
  const renderer = dbg ? String(gl.getParameter(dbg.UNMASKED_RENDERER_WEBGL)) : "";
  const glRenderer = String(gl.getParameter(gl.RENDERER));
  const version = String(gl.getParameter(gl.VERSION));
  const glslVersion = String(gl.getParameter(gl.SHADING_LANGUAGE_VERSION));

  const nist = sha256Hex("abc");
  if (nist !== "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad") {
    return { fatal: "sha256Hex NIST vector mismatch: " + nist };
  }

  const keys = Object.keys(PROGRAMS).sort();
  if (keys.length !== 7) {
    return { fatal: "expected 7 programs, got " + keys.length };
  }

  const results = [];
  for (const key of keys) {
    const meta = PROGRAMS[key];
    const vs = compileShader(gl, gl.VERTEX_SHADER, meta.vertexGLSL);
    const fs = compileShader(gl, gl.FRAGMENT_SHADER, meta.fragmentGLSL);
    const entry = {
      key,
      vsOk: vs.ok,
      vsLog: vs.log,
      fsOk: fs.ok,
      fsLog: fs.log,
      linkOk: false,
      linkLog: "",
      errors: [],
    };
    if (!vs.ok || !fs.ok || vs.log !== "" || fs.log !== "") {
      if (vs.shader) gl.deleteShader(vs.shader);
      if (fs.shader) gl.deleteShader(fs.shader);
      results.push(entry);
      continue;
    }

    const prog = gl.createProgram();
    gl.attachShader(prog, vs.shader);
    gl.attachShader(prog, fs.shader);
    gl.linkProgram(prog);
    entry.linkOk = Boolean(gl.getProgramParameter(prog, gl.LINK_STATUS));
    entry.linkLog = gl.getProgramInfoLog(prog) || "";
    gl.deleteShader(vs.shader);
    gl.deleteShader(fs.shader);

    if (!entry.linkOk || entry.linkLog !== "") {
      gl.deleteProgram(prog);
      results.push(entry);
      continue;
    }

    // Enumerate default-block active uniforms.
    const wantUniforms = new Set([meta.fbFlipUniform]);
    for (const s of meta.samplers) {
      wantUniforms.add(s.uniformName);
    }
    const activeUniforms = new Set();
    const uCount = gl.getProgramParameter(prog, gl.ACTIVE_UNIFORMS);
    for (let i = 0; i < uCount; i++) {
      const info = gl.getActiveUniform(prog, i);
      const blockIdx = gl.getActiveUniforms(prog, [i], gl.UNIFORM_BLOCK_INDEX)[0];
      if (blockIdx === -1) {
        activeUniforms.add(info.name);
      }
    }
    for (const name of wantUniforms) {
      if (!activeUniforms.has(name)) {
        entry.errors.push("missing active uniform: " + name);
      }
    }
    for (const name of activeUniforms) {
      if (!wantUniforms.has(name)) {
        entry.errors.push("unexpected active uniform: " + name);
      }
    }

    // Enumerate active uniform blocks.
    const wantBlocks = new Map(meta.uniformBlocks.map((b) => [b.blockName, b]));
    const activeBlocks = new Set();
    const bCount = gl.getProgramParameter(prog, gl.ACTIVE_UNIFORM_BLOCKS);
    for (let i = 0; i < bCount; i++) {
      const name = gl.getActiveUniformBlockName(prog, i);
      activeBlocks.add(name);
      const spec = wantBlocks.get(name);
      if (!spec) {
        entry.errors.push("unexpected uniform block: " + name);
        continue;
      }
      const dataSize = gl.getActiveUniformBlockParameter(prog, i, gl.UNIFORM_BLOCK_DATA_SIZE);
      if (dataSize < spec.minByteSize) {
        entry.errors.push(`uniform block ${name} dataSize=${dataSize} < ${spec.minByteSize}`);
      }
      const idx = gl.getUniformBlockIndex(prog, name);
      if (idx === gl.INVALID_INDEX) {
        entry.errors.push("INVALID_INDEX for uniform block: " + name);
      } else {
        gl.uniformBlockBinding(prog, idx, spec.bindingPoint);
      }
    }
    for (const name of wantBlocks.keys()) {
      if (!activeBlocks.has(name)) {
        entry.errors.push("missing uniform block: " + name);
      }
    }

    // Enumerate active vertex attributes.
    const wantAttribs = new Map(meta.vertexAttribs.map((a) => [a.name, a]));
    const activeAttribs = new Set();
    const aCount = gl.getProgramParameter(prog, gl.ACTIVE_ATTRIBUTES);
    for (let i = 0; i < aCount; i++) {
      const info = gl.getActiveAttrib(prog, i);
      if (info.name.startsWith("gl_")) {
        continue;
      }
      activeAttribs.add(info.name);
      const spec = wantAttribs.get(info.name);
      if (!spec) {
        entry.errors.push("unexpected active attribute: " + info.name);
        continue;
      }
      const loc = gl.getAttribLocation(prog, info.name);
      if (loc !== spec.location) {
        entry.errors.push(`attribute ${info.name} location=${loc} != ${spec.location}`);
      }
    }
    for (const spec of meta.vertexAttribs) {
      const loc = gl.getAttribLocation(prog, spec.name);
      if (spec.usedInFragment) {
        if (!activeAttribs.has(spec.name) || loc !== spec.location) {
          entry.errors.push(`required attribute ${spec.name} missing or wrong location=${loc}`);
        }
      } else if (loc !== -1 && loc !== spec.location) {
        entry.errors.push(`unused attribute ${spec.name} unexpected location=${loc}`);
      }
    }

    const glErr = gl.getError();
    if (glErr !== gl.NO_ERROR) {
      entry.errors.push("gl.getError()=" + glErr);
    }
    gl.deleteProgram(prog);
    results.push(entry);
  }

  return {
    expectedWGSL: EXPECTED_WGSL_SHA256,
    renderer,
    glRenderer,
    version,
    glslVersion,
    results,
  };
}

globalThis.__smokeResult = runAll();
</script>
</body>
</html>
"""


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


def verify_engine(name: str, browser, url: str, expect_renderer_substr: str | None) -> None:
    page = browser.new_page()
    errors: list[str] = []
    page.on("pageerror", lambda err: errors.append(f"pageerror: {err}"))
    page.on("console", lambda msg: errors.append(f"console.{msg.type}: {msg.text}") if msg.type == "error" else None)
    try:
        page.goto(url, wait_until="domcontentloaded")
        page.wait_for_function("() => globalThis.__smokeResult !== undefined", timeout=15000)
        res = page.evaluate("() => globalThis.__smokeResult")
    finally:
        page.close()

    if errors:
        raise AssertionError(f"[{name}] console/page errors: {errors}")
    if "fatal" in res:
        raise AssertionError(f"[{name}] fatal: {res['fatal']}")

    renderer_combined = f"{res.get('renderer', '')} | {res.get('glRenderer', '')}"
    print(f"[{name}] renderer={renderer_combined} version={res.get('version')} glsl={res.get('glslVersion')}", flush=True)
    if expect_renderer_substr and expect_renderer_substr not in renderer_combined:
        raise AssertionError(f"[{name}] expected renderer containing {expect_renderer_substr!r}, got {renderer_combined!r}")

    results = res.get("results", [])
    if len(results) != 7:
        raise AssertionError(f"[{name}] expected 7 program results, got {len(results)}")

    failures: list[str] = []
    for entry in results:
        key = entry["key"]
        if not entry["vsOk"] or entry["vsLog"] != "":
            failures.append(f"{key} VS failed/warned: ok={entry['vsOk']} log={entry['vsLog']!r}")
        if not entry["fsOk"] or entry["fsLog"] != "":
            failures.append(f"{key} FS failed/warned: ok={entry['fsOk']} log={entry['fsLog']!r}")
        if not entry["linkOk"] or entry["linkLog"] != "":
            failures.append(f"{key} link failed/warned: ok={entry['linkOk']} log={entry['linkLog']!r}")
        for err in entry.get("errors", []):
            failures.append(f"{key} reflection: {err}")

    if failures:
        raise AssertionError(f"[{name}] failures:\n  " + "\n  ".join(failures))
    print(f"[{name}] PASS 7/7 WebGL2 programs compiled, linked, empty infoLog, reflection matched", flush=True)


def main() -> int:
    if not SHADERS_MJS.is_file():
        print(f"FAIL: missing {SHADERS_MJS}; run go generate ./internal/gpu/browser", file=sys.stderr)
        return 1

    routes = {
        "/": ("text/html; charset=utf-8", INDEX_HTML.encode("utf-8")),
        "/webgl2_shaders_gen.mjs": ("text/javascript; charset=utf-8", SHADERS_MJS.read_bytes()),
    }
    handler = functools.partial(QuietHandler, routes=routes)
    with tempfile.TemporaryDirectory(prefix="ambi-webgl2-smoke-") as tmp_str:
        tmp = Path(tmp_str)
        with socketserver.TCPServer(("127.0.0.1", 0), handler) as httpd:
            port = httpd.server_address[1]
            url = f"http://127.0.0.1:{port}/"
            thread = threading.Thread(target=httpd.serve_forever, daemon=True)
            thread.start()
            try:
                with sync_playwright() as p:
                    # 1. Chromium (Metal)
                    metal = p.chromium.launch(
                        headless=True,
                        channel="chromium",
                        args=["--use-gl=angle", "--use-angle=metal"],
                    )
                    try:
                        verify_engine("chromium-metal", metal, url, "Metal")
                    finally:
                        metal.close()

                    # 2. Chromium (SwiftShader)
                    swift = p.chromium.launch(
                        headless=True,
                        channel="chromium",
                        args=["--use-gl=angle", "--use-angle=swiftshader", "--enable-unsafe-swiftshader"],
                    )
                    try:
                        verify_engine("chromium-swiftshader", swift, url, "SwiftShader")
                    finally:
                        swift.close()

                    # 3. Firefox Nightly (isolated profile data dirs)
                    ff_app = tmp / "firefox-app-data"
                    ff_local = tmp / "firefox-local-data"
                    ff_app.mkdir(parents=True, exist_ok=True)
                    ff_local.mkdir(parents=True, exist_ok=True)
                    ff_env = dict(os.environ)
                    ff_env["MOZ_APP_DATA"] = str(ff_app)
                    ff_env["MOZ_LOCAL_APP_DATA"] = str(ff_local)
                    firefox = p.firefox.launch(headless=True, env=ff_env)
                    try:
                        verify_engine("firefox-nightly", firefox, url, None)
                    finally:
                        firefox.close()

                    # 4. WebKit
                    webkit = p.webkit.launch(headless=True)
                    try:
                        verify_engine("webkit", webkit, url, None)
                    finally:
                        webkit.close()
            finally:
                httpd.shutdown()

    print(json.dumps({"status": "PASS", "engines": 4, "programsPerEngine": 7, "skipped": 0}))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
