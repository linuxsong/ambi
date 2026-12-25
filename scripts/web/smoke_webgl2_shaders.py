#!/usr/bin/env python3
"""Cross-browser WebGL2 GLSL ES 3.00 compilation, linking, and full reflection
gate for ADR-084 stage 5A-1.

Verifies all 7 generated shader programs across 4 engines with 0 SKIP:
1. Chromium (hardware ANGLE backend: Metal on macOS, Vulkan on Linux)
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

function drainErrors(gl) {
  const errs = [];
  for (;;) {
    const err = gl.getError();
    if (err === gl.NO_ERROR) break;
    errs.push(err);
  }
  return errs;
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
    if (!meta.vertexGLSL.includes("u_fb_flip") || !meta.vertexGLSL.includes("void _ambi_vs_main() {")) {
      entry.errors.push("vertexGLSL missing single-exit u_fb_flip wrapper");
    }
    if (meta.fragmentGLSL.includes("gl_FragCoord")) {
      if (!meta.fragmentGLSL.includes("uniform vec2 u_fb_flip;") ||
          !meta.fragmentGLSL.includes("u_fb_flip.y + gl_FragCoord.y * u_fb_flip.x")) {
        entry.errors.push("fragmentGLSL references gl_FragCoord without uniform u_fb_flip rewrite");
      }
    }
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

    // Validate sampler textureUnit uniqueness and sampler binding consistency.
    const seenUnits = new Set();
    const wantUniformTypes = new Map([[meta.fbFlipUniform, gl.FLOAT_VEC2]]);
    for (const s of meta.samplers) {
      if (seenUnits.has(s.textureUnit)) {
        entry.errors.push(`duplicate textureUnit ${s.textureUnit} for ${s.uniformName}`);
      }
      seenUnits.add(s.textureUnit);
      if (s.needsSampler) {
        if (s.samplerGroup < 0 || s.samplerBinding < 0) {
          entry.errors.push(`sampler ${s.uniformName} missing samplerGroup/samplerBinding`);
        }
      } else if (s.samplerGroup !== -1 || s.samplerBinding !== -1) {
        entry.errors.push(`sampler ${s.uniformName} unexpected sampler binding (${s.samplerGroup},${s.samplerBinding})`);
      }
      wantUniformTypes.set(s.uniformName, gl.SAMPLER_2D);
    }

    // Enumerate default-block active uniforms and verify types and sizes.
    const activeUniforms = new Set();
    const blockUniformOffsets = new Map();
    const uCount = gl.getProgramParameter(prog, gl.ACTIVE_UNIFORMS);
    for (let i = 0; i < uCount; i++) {
      const info = gl.getActiveUniform(prog, i);
      const blockIdx = gl.getActiveUniforms(prog, [i], gl.UNIFORM_BLOCK_INDEX)[0];
      if (blockIdx === -1) {
        activeUniforms.add(info.name);
        const wantType = wantUniformTypes.get(info.name);
        if (wantType !== undefined && info.type !== wantType) {
          entry.errors.push(`uniform ${info.name} type=${info.type} != ${wantType}`);
        }
        if (info.size !== 1) {
          entry.errors.push(`uniform ${info.name} size=${info.size} != 1`);
        }
      } else {
        const blockName = gl.getActiveUniformBlockName(prog, blockIdx);
        const offset = gl.getActiveUniforms(prog, [i], gl.UNIFORM_OFFSET)[0];
        const fieldName = info.name.includes(".") ? info.name.split(".").pop() : info.name;
        blockUniformOffsets.set(`${blockName}.${fieldName}`, offset);
      }
    }
    for (const name of wantUniformTypes.keys()) {
      if (!activeUniforms.has(name)) {
        entry.errors.push("missing active uniform: " + name);
      }
    }
    for (const name of activeUniforms) {
      if (!wantUniformTypes.has(name)) {
        entry.errors.push("unexpected active uniform: " + name);
      }
    }

    // Enumerate active uniform blocks and verify dataSize and member offsets.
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
      const expectedFields = new Map(spec.fields.map((f) => [f.name, f.offset]));
      let matchedFields = 0;
      for (const [fKey, actualOffset] of blockUniformOffsets.entries()) {
        if (!fKey.startsWith(name + ".")) {
          continue;
        }
        const shortName = fKey.slice(name.length + 1);
        if (!expectedFields.has(shortName)) {
          entry.errors.push(`unexpected active uniform block field ${fKey}`);
          continue;
        }
        const wantOffset = expectedFields.get(shortName);
        if (actualOffset !== wantOffset) {
          entry.errors.push(`uniform field ${fKey} offset=${actualOffset} != ${wantOffset}`);
        }
        matchedFields++;
      }
      if (matchedFields === 0) {
        entry.errors.push(`uniform block ${name} matched 0 expected field offsets`);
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

    // Enumerate active vertex attributes and verify FLOAT_VEC4 type and locations.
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
      if (info.type !== gl.FLOAT_VEC4 || info.size !== 1) {
        entry.errors.push(`attribute ${info.name} type=${info.type} size=${info.size}, want FLOAT_VEC4[1]`);
      }
      const loc = gl.getAttribLocation(prog, info.name);
      if (loc !== spec.location) {
        entry.errors.push(`attribute ${info.name} location=${loc} != ${spec.location}`);
      }
    }
    for (const spec of meta.vertexAttribs) {
      const loc = gl.getAttribLocation(prog, spec.name);
      if (spec.location === 0) {
        if (!activeAttribs.has(spec.name) || loc !== 0) {
          entry.errors.push(`core attribute ${spec.name} at location 0 missing or wrong location=${loc}`);
        }
      } else if (loc !== -1 && loc !== spec.location) {
        entry.errors.push(`attribute ${spec.name} unexpected location=${loc}, want ${spec.location} or -1`);
      }
    }

    if (meta.fragmentOutputs.length !== 1 || meta.fragmentOutputs[0].location !== 0) {
      entry.errors.push("expected exactly 1 fragmentOutput at location 0");
    } else {
      const out = meta.fragmentOutputs[0];
      const fragLoc = gl.getFragDataLocation(prog, out.name);
      if (fragLoc !== out.location) {
        entry.errors.push(`fragment output ${out.name} location=${fragLoc} != ${out.location}`);
      }
    }

    const glErrs = drainErrors(gl);
    if (glErrs.length > 0) {
      entry.errors.push("gl.getError()=" + JSON.stringify(glErrs));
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


def check_renderer(
    name: str,
    renderer_combined: str,
    expect_renderer_substr: str | None,
    reject_substrs: tuple[str, ...] = (),
) -> str | None:
    if expect_renderer_substr and expect_renderer_substr not in renderer_combined:
        return f"[{name}] expected renderer containing {expect_renderer_substr!r}, got {renderer_combined!r}"
    lower = renderer_combined.lower()
    for bad in reject_substrs:
        if bad.lower() in lower:
            return f"[{name}] hardware engine fell back to software renderer matching {bad!r}: {renderer_combined!r}"
    return None


def verify_engine(
    name: str,
    browser,
    url: str,
    expect_renderer_substr: str | None,
    reject_substrs: tuple[str, ...] = (),
) -> str | None:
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
        return f"[{name}] console/page errors: {errors}"
    if "fatal" in res:
        return f"[{name}] fatal: {res['fatal']}"

    renderer_combined = f"{res.get('renderer', '')} | {res.get('glRenderer', '')}"
    print(f"[{name}] renderer={renderer_combined} version={res.get('version')} glsl={res.get('glslVersion')}", flush=True)
    if renderer_err := check_renderer(name, renderer_combined, expect_renderer_substr, reject_substrs):
        return renderer_err

    results = res.get("results", [])
    if len(results) != 7:
        return f"[{name}] expected 7 program results, got {len(results)}"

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
        return f"[{name}] failures:\n  " + "\n  ".join(failures)
    print(f"[{name}] PASS 7/7 WebGL2 programs compiled, linked, empty infoLog, reflection matched", flush=True)
    return None


def main() -> int:
    if not SHADERS_MJS.is_file():
        print(f"FAIL: missing {SHADERS_MJS}; run go generate ./internal/gpu/browser", file=sys.stderr)
        return 1

    hw_name = "chromium-metal" if sys.platform == "darwin" else "chromium-hw"
    hw_angle = "metal" if sys.platform == "darwin" else ("d3d11" if sys.platform == "win32" else "vulkan")
    hw_substr = "Metal" if sys.platform == "darwin" else None
    hw_reject = () if sys.platform == "darwin" else ("SwiftShader", "llvmpipe", "Software")

    routes = {
        "/": ("text/html; charset=utf-8", INDEX_HTML.encode("utf-8")),
        "/webgl2_shaders_gen.mjs": ("text/javascript; charset=utf-8", SHADERS_MJS.read_bytes()),
    }
    handler = functools.partial(QuietHandler, routes=routes)
    engine_failures: list[str] = []
    with tempfile.TemporaryDirectory(prefix="ambi-webgl2-smoke-") as tmp_str:
        tmp = Path(tmp_str)
        with socketserver.TCPServer(("127.0.0.1", 0), handler) as httpd:
            port = httpd.server_address[1]
            url = f"http://127.0.0.1:{port}/"
            thread = threading.Thread(target=httpd.serve_forever, daemon=True)
            thread.start()
            try:
                with sync_playwright() as p:
                    engines = [
                        (hw_name, lambda: p.chromium.launch(
                            headless=True,
                            channel="chromium",
                            args=["--use-gl=angle", f"--use-angle={hw_angle}"],
                        ), hw_substr, hw_reject),
                        ("chromium-swiftshader", lambda: p.chromium.launch(
                            headless=True,
                            channel="chromium",
                            args=["--use-gl=angle", "--use-angle=swiftshader", "--enable-unsafe-swiftshader"],
                        ), "SwiftShader", ()),
                        ("firefox-nightly", lambda: p.firefox.launch(
                            headless=True,
                            env=_firefox_env(tmp),
                        ), None, ()),
                        ("webkit", lambda: p.webkit.launch(headless=True), None, ()),
                    ]
                    for name, launcher, expect_substr, reject_substrs in engines:
                        try:
                            browser = launcher()
                        except Exception as exc:
                            engine_failures.append(f"[{name}] launch failed: {exc}")
                            continue
                        try:
                            err = verify_engine(name, browser, url, expect_substr, reject_substrs)
                            if err:
                                engine_failures.append(err)
                        finally:
                            browser.close()
            finally:
                httpd.shutdown()
                thread.join(timeout=5)

    if engine_failures:
        for msg in engine_failures:
            print(f"FAIL: {msg}", file=sys.stderr)
        return 1
    print(json.dumps({"status": "PASS", "engines": 4, "programsPerEngine": 7, "skipped": 0}))
    return 0


def _firefox_env(tmp: Path) -> dict[str, str]:
    ff_app = tmp / "firefox-app-data"
    ff_local = tmp / "firefox-local-data"
    ff_app.mkdir(parents=True, exist_ok=True)
    ff_local.mkdir(parents=True, exist_ok=True)
    ff_env = dict(os.environ)
    ff_env["MOZ_APP_DATA"] = str(ff_app)
    ff_env["MOZ_LOCAL_APP_DATA"] = str(ff_local)
    return ff_env


if __name__ == "__main__":
    raise SystemExit(main())
