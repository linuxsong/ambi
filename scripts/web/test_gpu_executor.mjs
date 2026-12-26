// Zero-dependency Node unit test + node:inspector precise V8 branch coverage
// gate for gpu_executor.mjs and webgl2_executor.mjs (ADR-084 stage 5A-2, D3612).
// Reuses the assertHit / findBalancedBlock / dead-inner-branch self-check
// algorithm from scripts/web/test_js_runtime.mjs:1260-1377.

import assert from "node:assert/strict";
import fs from "node:fs";
import inspector from "node:inspector";
import path from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const REPO_ROOT = path.resolve(__dirname, "../..");
const GPU_EXEC_PATH = path.join(REPO_ROOT, "internal/gpu/browser/js/gpu_executor.mjs");
const GL2_EXEC_PATH = path.join(REPO_ROOT, "internal/gpu/browser/js/webgl2_executor.mjs");
const SHADERS_PATH = path.join(REPO_ROOT, "internal/gpu/browser/js/webgl2_shaders_gen.mjs");

function findBalancedBlock(src, anchorIdx, anchorLen) {
  let openIdx = -1;
  if (src[anchorIdx + anchorLen - 1] === "{") {
    openIdx = anchorIdx + anchorLen - 1;
  } else {
    for (let i = anchorIdx; i < Math.min(src.length, anchorIdx + anchorLen + 4); i += 1) {
      if (src[i] === "{") {
        openIdx = i;
        break;
      }
    }
  }
  assert.ok(openIdx >= 0, `no opening brace found for anchor at ${anchorIdx}`);
  let depth = 0;
  for (let i = openIdx; i < src.length; i += 1) {
    const ch = src[i];
    if (ch === "{") depth += 1;
    else if (ch === "}") {
      depth -= 1;
      if (depth === 0) return [openIdx, i + 1];
    }
  }
  assert.fail(`unbalanced block starting at ${openIdx}`);
}

function flattenRanges(scriptCov) {
  const all = [];
  for (const fn of scriptCov.functions) {
    for (const r of fn.ranges) {
      if (r.endOffset > r.startOffset) all.push(r);
    }
  }
  return all;
}

function innermostCountAt(ranges, pos) {
  let best = null;
  let bestSpan = Infinity;
  for (const r of ranges) {
    if (r.startOffset <= pos && pos < r.endOffset) {
      const span = r.endOffset - r.startOffset;
      if (span <= bestSpan) {
        bestSpan = span;
        best = r;
      }
    }
  }
  return best ? best.count : 0;
}

function assertHit(scriptCov, fileSource, label, snippet, scopeAnchor, innerTarget = null) {
  const firstScope = fileSource.indexOf(scopeAnchor);
  assert.ok(firstScope >= 0, `scopeAnchor not found for ${label}: ${scopeAnchor}`);
  assert.equal(
    fileSource.indexOf(scopeAnchor, firstScope + 1),
    -1,
    `scopeAnchor is not globally unique for ${label}: ${scopeAnchor}`,
  );
  const [blockStart, blockEnd] = findBalancedBlock(fileSource, firstScope, scopeAnchor.length);
  const scopeText = fileSource.slice(blockStart, blockEnd);
  const relIdx = scopeText.indexOf(snippet);
  assert.ok(relIdx >= 0, `snippet not found in scope for ${label}: ${snippet}`);
  assert.equal(
    scopeText.indexOf(snippet, relIdx + 1),
    -1,
    `snippet is not unique in scope for ${label}: ${snippet}`,
  );

  let idx = blockStart + relIdx;
  let end = idx + snippet.length;
  if (innerTarget !== null) {
    const innerRel = snippet.indexOf(innerTarget);
    assert.ok(innerRel >= 0, `innerTarget not found in snippet for ${label}: ${innerTarget}`);
    idx += innerRel;
    end = idx + innerTarget.length;
  }

  const ranges = flattenRanges(scriptCov);
  const pts = new Set([idx, end]);
  for (const r of ranges) {
    if (r.startOffset > idx && r.startOffset < end) pts.add(r.startOffset);
    if (r.endOffset > idx && r.endOffset < end) pts.add(r.endOffset);
  }
  const sorted = [...pts].sort((a, b) => a - b);
  assert.ok(sorted.length >= 2, `empty coverage interval for ${label}`);

  let minCount = Infinity;
  for (let i = 0; i < sorted.length - 1; i += 1) {
    const segStart = sorted[i];
    const segEnd = sorted[i + 1];
    if (segEnd <= segStart) continue;
    const mid = Math.floor((segStart + segEnd) / 2);
    const c = innermostCountAt(ranges, mid);
    assert.ok(c > 0, `D3612 coverage miss for ${label} at [${segStart}, ${segEnd}) (innermost count=${c}): ${snippet}`);
    if (c < minCount) minCount = c;
  }
  assert.ok(Number.isFinite(minCount) && minCount > 0, `D3612 coverage miss for ${label}`);
  return minCount;
}

async function testAssertHitNegativeSelfCheck() {
  const src = `function synthetic(flag) { if (flag) { return 1; } return null; }`;
  const fakeCov = {
    functions: [{
      ranges: [
        { startOffset: 0, endOffset: src.length, count: 5 },
        { startOffset: src.indexOf("return null;"), endOffset: src.indexOf("return null;") + 12, count: 0 },
      ],
    }],
  };
  // Missing anchor fails.
  assert.throws(
    () => assertHit(fakeCov, src, "neg:missing_anchor", "return null;", "function missing() {"),
    /scopeAnchor not found/,
  );
  // Dead inner branch fails.
  assert.throws(
    () => assertHit(fakeCov, src, "neg:dead_fake", "return null;", "function synthetic(flag) {"),
    /D3612 coverage miss/,
  );
  // Non-unique anchor fails.
  const dupSrc = `function dup() { return 1; } function dup() { return 1; }`;
  assert.throws(
    () => assertHit(fakeCov, dupSrc, "neg:dup_anchor", "return 1;", "function dup() {"),
    /not globally unique/,
  );

  // Live V8 dead inner branch fails.
  const deadSrc = `export function liveDead(flag) { if (flag) { return 1; } return null; }\n`;
  const deadURL = "data:text/javascript;base64," + Buffer.from(deadSrc).toString("base64");
  const session = new inspector.Session();
  session.connect();
  const postIns = (m, p) => new Promise((res, rej) => session.post(m, p, (e, r) => (e ? rej(e) : res(r))));
  await postIns("Profiler.enable");
  await postIns("Profiler.startPreciseCoverage", { callCount: true, detailed: true });
  const deadMod = await import(deadURL);
  assert.equal(deadMod.liveDead(true), 1);
  const { result } = await postIns("Profiler.takePreciseCoverage");
  await postIns("Profiler.stopPreciseCoverage");
  session.disconnect();
  const deadCov = result.find((s) => s.url === deadURL);
  assert.ok(deadCov);
  assert.throws(
    () => assertHit(deadCov, deadSrc, "neg:v8_dead", "return null;", "export function liveDead(flag) {"),
    /D3612 coverage miss/,
  );
}

const flushMicrotasks = async (n = 6) => {
  for (let i = 0; i < n; i += 1) {
    await Promise.resolve();
  }
};

function makeCmdWriter(mem) {
  const buf = new Uint8Array(mem.buffer);
  const dv = new DataView(mem.buffer);
  let pos = 0;
  const enc = new TextEncoder();
  return {
    reset(off = 0) { pos = off; },
    u8(v) { dv.setUint8(pos++, v); },
    u32(v) { dv.setUint32(pos, v, true); pos += 4; },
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
      buf.set(b, pos);
      pos += b.length;
    },
    get len() { return pos; },
  };
}

function makeMockGL2(opts = {}) {
  const stats = {
    attrs: null,
    deletedBuffers: 0,
    deletedTextures: 0,
    deletedFBOs: 0,
    deletedSamplers: 0,
    deletedPrograms: 0,
    deletedShaders: 0,
    deletedVAOs: 0,
    createBufferCalls: 0,
    bufferSubData: 0,
    bufferSubDataLog: [],
    blitCalls: [],
    readPixelsCalls: [],
    scissorCalls: [],
    pixelStoreCalls: [],
    getErrorCalls: 0,
    currentProgram: null,
    useProgramCalls: [],
    createShaderCalls: 0,
    texSubImageCalls: 0,
    drawCalls: 0,
    bindSamplerCalls: [],
    bindRangeCalls: [],
    unbindTexUnits: 0,
    preventedDefault: 0,
    finishCalls: 0,
    flushCalls: 0,
  };
  const live = {
    buffers: new Set(),
    textures: new Set(),
    fbos: new Set(),
    samplers: new Set(),
    programs: new Set(),
    shaders: new Set(),
    vaos: new Set(),
  };
  let nextID = 1;
  let lost = Boolean(opts.initiallyLost);
  let loseOnBufferSubData = Boolean(opts.loseOnBufferSubData);
  let loseOnTexSubImage = Boolean(opts.loseOnTexSubImage);
  let loseAfterReadPixels = Boolean(opts.loseAfterReadPixels);
  let loseOnFlush = Boolean(opts.loseOnFlush);
  const errQueue = (opts.errorQueue || []).slice();
  const listeners = new Map();
  let curArrayBuf = null;
  let curUniformBuf = null;
  let curTex = null;
  let boundFB = null;
  let readFB = null;
  let drawFB = null;
  const fboTex = new Map();

  const gl = {
    NO_ERROR: 0,
    INVALID_OPERATION: 0x0502,
    OUT_OF_MEMORY: 0x0505,
    CONTEXT_LOST_WEBGL: 0x9242,
    ARRAY_BUFFER: 0x8892,
    UNIFORM_BUFFER: 0x8a11,
    DYNAMIC_DRAW: 0x88e8,
    TEXTURE_2D: 0x0de1,
    TEXTURE0: 0x84c0,
    TEXTURE_MIN_FILTER: 0x2801,
    TEXTURE_MAG_FILTER: 0x2800,
    TEXTURE_WRAP_S: 0x2802,
    TEXTURE_WRAP_T: 0x2803,
    NEAREST: 0x2600,
    LINEAR: 0x2601,
    CLAMP_TO_EDGE: 0x812f,
    R8: 0x8229,
    RED: 0x1903,
    RGBA8: 0x8058,
    RGBA: 0x1908,
    RGBA32F: 0x8814,
    UNSIGNED_BYTE: 0x1401,
    FLOAT: 0x1406,
    FRAMEBUFFER: 0x8d40,
    READ_FRAMEBUFFER: 0x8ca8,
    DRAW_FRAMEBUFFER: 0x8ca9,
    COLOR_ATTACHMENT0: 0x8ce0,
    FRAMEBUFFER_COMPLETE: 0x8cd5,
    COLOR_BUFFER_BIT: 0x4000,
    SCISSOR_TEST: 0x0c11,
    CULL_FACE: 0x0b44,
    DEPTH_TEST: 0x0b71,
    STENCIL_TEST: 0x0be2,
    BLEND: 0x0be3,
    FUNC_ADD: 0x8006,
    ONE: 1,
    SRC_ALPHA: 0x0302,
    ONE_MINUS_SRC_ALPHA: 0x0303,
    TRIANGLES: 4,
    VERTEX_SHADER: 0x8b31,
    FRAGMENT_SHADER: 0x8b30,
    COMPILE_STATUS: 0x8b81,
    LINK_STATUS: 0x8b82,
    INVALID_INDEX: 0xffffffff,
    MAX_TEXTURE_SIZE: 0x0d33,
    UNIFORM_BUFFER_OFFSET_ALIGNMENT: 0x8a34,
    RENDERER: 0x1f01,
    VERSION: 0x1f02,
    UNPACK_ALIGNMENT: 0x0cf5,
    PACK_ALIGNMENT: 0x0d05,

    isContextLost: () => lost,
    getError() {
      stats.getErrorCalls += 1;
      const code = errQueue.length > 0 ? errQueue.shift() : 0;
      if (code === gl.CONTEXT_LOST_WEBGL && opts.loseOnContextLostError) {
        lost = true;
      }
      return code;
    },
    getParameter(p) {
      if (p === gl.MAX_TEXTURE_SIZE) return 4096;
      if (p === gl.UNIFORM_BUFFER_OFFSET_ALIGNMENT) return 256;
      if (p === gl.RENDERER) return opts.software ? "SwiftShader" : "MockGL2";
      if (p === gl.VERSION) return "WebGL 2.0";
      if (p === 0x9246) return opts.software ? "SwiftShader" : "MockGL2";
      return "";
    },
    getExtension: (n) => (n === "WEBGL_debug_renderer_info" ? { UNMASKED_RENDERER_WEBGL: 0x9246, UNMASKED_VENDOR_WEBGL: 0x9245 } : null),
    createVertexArray() {
      const o = { id: nextID++ };
      live.vaos.add(o);
      return o;
    },
    bindVertexArray() {},
    deleteVertexArray(o) { stats.deletedVAOs += 1; live.vaos.delete(o); },
    createBuffer() {
      stats.createBufferCalls += 1;
      const o = { id: nextID++, data: new Uint8Array(0) };
      live.buffers.add(o);
      return o;
    },
    bindBuffer(t, b) {
      if (t === gl.ARRAY_BUFFER) curArrayBuf = b;
      if (t === gl.UNIFORM_BUFFER) curUniformBuf = b;
    },
    bufferData(t, size) {
      if (opts.bufferDataThrows) {
        throw new Error("bufferData boom");
      }
      const b = t === gl.ARRAY_BUFFER ? curArrayBuf : curUniformBuf;
      if (b) b.data = new Uint8Array(size);
    },
    bufferSubData(t, off, data) {
      stats.bufferSubData += 1;
      stats.bufferSubDataLog.push({ t, off, len: data.byteLength });
      const b = t === gl.ARRAY_BUFFER ? curArrayBuf : curUniformBuf;
      if (b && b.data.byteLength >= off + data.byteLength) {
        b.data.set(data instanceof Uint8Array ? data : new Uint8Array(data.buffer, data.byteOffset, data.byteLength), off);
      }
      if (loseOnBufferSubData) {
        loseOnBufferSubData = false;
        lost = true;
      }
    },
    bindBufferRange(t, bp, b, off, size) {
      stats.bindRangeCalls.push({ t, bp, id: b.id, off, size });
    },
    deleteBuffer(o) { stats.deletedBuffers += 1; live.buffers.delete(o); },
    createTexture() {
      const o = { id: nextID++, w: 0, h: 0, fmt: 0, pixels: null };
      live.textures.add(o);
      return o;
    },
    bindTexture(t, tx) {
      if (tx === null) stats.unbindTexUnits += 1;
      curTex = tx;
    },
    texStorage2D(t, levels, ifmt, w, h) {
      if (opts.texStorageThrows) throw new Error("texStorage boom");
      curTex.w = w; curTex.h = h; curTex.fmt = ifmt;
      curTex.pixels = new Uint8Array(w * h * 4);
    },
    texParameteri() {},
    pixelStorei(p, v) { stats.pixelStoreCalls.push([p, v]); },
    texSubImage2D(t, lvl, ox, oy, w, h, fmt, type, src) {
      stats.texSubImageCalls += 1;
      const u8 = src instanceof Uint8Array ? src : new Uint8Array(src.buffer, src.byteOffset, src.byteLength);
      const bpp = fmt === gl.RED ? 1 : (type === gl.FLOAT ? 16 : 4);
      for (let r = 0; r < h; r += 1) {
        for (let c = 0; c < w; c += 1) {
          const d = ((oy + r) * curTex.w + (ox + c)) * 4;
          const s = (r * w + c) * bpp;
          curTex.pixels[d] = u8[s];
          curTex.pixels[d + 1] = bpp >= 4 ? u8[s + 1] : 0;
          curTex.pixels[d + 2] = bpp >= 4 ? u8[s + 2] : 0;
          curTex.pixels[d + 3] = bpp >= 4 ? u8[s + 3] : 255;
        }
      }
      if (loseOnTexSubImage) {
        loseOnTexSubImage = false;
        lost = true;
      }
    },
    deleteTexture(o) { stats.deletedTextures += 1; live.textures.delete(o); },
    createSampler() {
      const o = { id: nextID++ };
      live.samplers.add(o);
      return o;
    },
    samplerParameteri() {
      if (opts.samplerParamThrows) throw new Error("samplerParam boom");
    },
    bindSampler(unit, s) { stats.bindSamplerCalls.push({ unit, s }); },
    deleteSampler(o) { stats.deletedSamplers += 1; live.samplers.delete(o); },
    activeTexture() {},
    createFramebuffer() {
      const o = { id: nextID++ };
      live.fbos.add(o);
      return o;
    },
    bindFramebuffer(t, fb) {
      if (t === gl.FRAMEBUFFER) { boundFB = fb; readFB = fb; drawFB = fb; }
      else if (t === gl.READ_FRAMEBUFFER) readFB = fb;
      else if (t === gl.DRAW_FRAMEBUFFER) drawFB = fb;
    },
    framebufferTexture2D(t, a, tt, tx) {
      if (boundFB) fboTex.set(boundFB.id, tx);
    },
    checkFramebufferStatus: () => (opts.incompleteFBO ? 0x8cd6 : gl.FRAMEBUFFER_COMPLETE),
    deleteFramebuffer(o) { stats.deletedFBOs += 1; live.fbos.delete(o); },
    blitFramebuffer(...args) { stats.blitCalls.push(args); },
    readPixels(sx, sy, w, h, fmt, type, dst) {
      stats.readPixelsCalls.push({ sx, sy, w, h, defaultFB: readFB === null });
      const tx = readFB ? fboTex.get(readFB.id) : null;
      for (let r = 0; r < h; r += 1) {
        for (let c = 0; c < w; c += 1) {
          const d = (r * w + c) * 4;
          if (tx && tx.pixels) {
            const s = ((sy + r) * tx.w + (sx + c)) * 4;
            dst[d] = tx.pixels[s];
            dst[d + 1] = tx.pixels[s + 1];
            dst[d + 2] = tx.pixels[s + 2];
            dst[d + 3] = tx.pixels[s + 3];
          } else {
            // Encode row index in R so Y-flip reversal is verified directly.
            dst[d] = sy + r;
            dst[d + 1] = sx + c;
            dst[d + 2] = 99;
            dst[d + 3] = 255;
          }
        }
      }
      if (loseAfterReadPixels) {
        loseAfterReadPixels = false;
        lost = true;
      }
    },
    viewport() {},
    scissor(x, y, w, h) { stats.scissorCalls.push([x, y, w, h]); },
    enable() {},
    disable() {},
    colorMask() {},
    blendEquationSeparate() {},
    blendFuncSeparate() {},
    clearColor() {},
    clear() {},
    createShader() {
      stats.createShaderCalls += 1;
      if (opts.throwOnSecondCreateShader && stats.createShaderCalls === 2) {
        throw new Error("createShader2 boom");
      }
      const o = { id: nextID++, kind: 0 };
      live.shaders.add(o);
      return o;
    },
    shaderSource() {},
    compileShader() {},
    getShaderParameter: (sh) => !(opts.failCompile && sh),
    getShaderInfoLog: () => (opts.failCompile ? "compile boom" : ""),
    deleteShader(o) { stats.deletedShaders += 1; live.shaders.delete(o); },
    createProgram() {
      const o = { id: nextID++ };
      live.programs.add(o);
      return o;
    },
    attachShader() {},
    linkProgram() {},
    getProgramParameter: () => !opts.failLink,
    getProgramInfoLog: () => (opts.failLink ? "link boom" : ""),
    deleteProgram(o) { stats.deletedPrograms += 1; live.programs.delete(o); },
    getUniformBlockIndex: () => 0,
    uniformBlockBinding() {},
    useProgram(p) {
      stats.currentProgram = p;
      stats.useProgramCalls.push(p ? p.id : null);
    },
    getUniformLocation: () => ({ id: nextID++ }),
    uniform1i() {
      if (opts.throwOnUniform1i) throw new Error("uniform1i boom");
    },
    uniform2f() {},
    vertexAttribPointer() {},
    vertexAttribDivisor() {},
    enableVertexAttribArray() {},
    disableVertexAttribArray() {},
    drawArraysInstanced() { stats.drawCalls += 1; },
    flush() {
      stats.flushCalls += 1;
      if (loseOnFlush) {
        loseOnFlush = false;
        lost = true;
      }
    },
    finish() { stats.finishCalls += 1; },
  };
  const canvas = {
    width: 1,
    height: 1,
    getContext(kind, attrs) {
      if (kind !== "webgl2") return null;
      stats.attrs = attrs ? { ...attrs } : null;
      return opts.noGL ? null : gl;
    },
    addEventListener(type, fn) {
      let s = listeners.get(type);
      if (!s) { s = new Set(); listeners.set(type, s); }
      s.add(fn);
    },
    removeEventListener(type, fn) {
      const s = listeners.get(type);
      if (s) s.delete(fn);
    },
  };
  return {
    gl,
    canvas,
    stats,
    setLost(v) { lost = Boolean(v); },
    setLoseOnBufferSubData(v) { loseOnBufferSubData = Boolean(v); },
    setLoseOnTexSubImage(v) { loseOnTexSubImage = Boolean(v); },
    setLoseAfterReadPixels(v) { loseAfterReadPixels = Boolean(v); },
    setLoseOnFlush(v) { loseOnFlush = Boolean(v); },
    liveCounts: () => ({
      buffers: live.buffers.size,
      textures: live.textures.size,
      fbos: live.fbos.size,
      samplers: live.samplers.size,
      programs: live.programs.size,
      shaders: live.shaders.size,
      vaos: live.vaos.size,
    }),
    pushError: (code) => errQueue.push(code),
    emitLost() {
      lost = true;
      for (const fn of [...(listeners.get("webglcontextlost") || [])]) {
        fn({ preventDefault() { stats.preventedDefault += 1; } });
      }
    },
    emitRestored() {
      lost = false;
      for (const fn of [...(listeners.get("webglcontextrestored") || [])]) fn({});
    },
  };
}

function assertAllGLObjectsFreed(mock, label) {
  assert.deepEqual(
    mock.liveCounts(),
    { buffers: 0, textures: 0, fbos: 0, samplers: 0, programs: 0, shaders: 0, vaos: 0 },
    `${label}: live GL objects leaked after dispose`,
  );
  assert.equal(mock.stats.currentProgram, null, `${label}: currentProgram not cleared after dispose`);
}

function makeFakeCB() {
  const events = { async: [], submits: [], maps: [], device: [] };
  return {
    events,
    cb: {
      onSubmitDone: (seq) => events.submits.push(seq),
      onMapDone: (id, data, err) => events.maps.push({ id, data, err }),
      onDeviceEvent: (kind, msg) => events.device.push({ kind, msg }),
      onAsyncResult: (id, ok, payload) => events.async.push({ id, ok, payload }),
    },
  };
}

async function testFacade(gpuExecMod, gl2ExecMod, shadersMod) {
  const noop = () => {};
  const stubExec = (onOpen, extra = {}) => ({
    calls: [],
    open(id, cb) { this.calls.push("open"); onOpen(id, cb, this); },
    cancelOpen() { this.calls.push("cancelOpen"); },
    flush() { return ""; },
    writeDirect() { return ""; },
    syncCall() { return 0; },
    mapRead: noop,
    waitIdle: noop,
    pushErrorScope() { return ""; },
    popErrorScope: noop,
    dispose() { this.calls.push("dispose"); },
    ...extra,
  });

  // 1. WebGPU success loads zero lazy WebGL2 modules.
  let gl2Loads = 0;
  let shLoads = 0;
  const f1 = makeFakeCB();
  const okFacade = gpuExecMod.createGPUExecutor({
    canvases: new Map(),
    getWasmMemory: () => null,
    forceWebGL2: false,
    loadWebGL2Executor: async () => { gl2Loads += 1; return gl2ExecMod; },
    loadWebGL2Shaders: async () => { shLoads += 1; return shadersMod; },
    createWebGPU: () => stubExec((id, cb) => cb.onAsyncResult(id, true, { name: "MockGPU" })),
  });
  // Before open: all 7 runtime methods return exact non-open contract values.
  assert.ok(okFacade.flush(0, 0, 0, 0) !== "");
  assert.ok(okFacade.writeDirect(0, 1, 0, 0, 0, 0, 0) !== "");
  assert.ok(okFacade.pushErrorScope("validation") !== "");
  assert.equal(okFacade.syncCall(1, 0, 0, 0, 0), -1);
  okFacade.mapRead(1, 1, 0, 4);
  okFacade.waitIdle(1);
  okFacade.popErrorScope(1);

  okFacade.open(1, f1.cb);
  assert.equal(f1.events.async[0].ok, true);
  assert.equal(gl2Loads, 0);
  assert.equal(shLoads, 0);
  assert.equal(okFacade.flush(0, 0, 0, 0), "");
  assert.equal(okFacade.writeDirect(0, 1, 0, 0, 0, 0, 0), "");
  assert.equal(okFacade.pushErrorScope("validation"), "");
  assert.equal(okFacade.syncCall(1, 0, 0, 0, 0), 0);
  okFacade.mapRead(1, 1, 0, 4);
  okFacade.waitIdle(1);
  okFacade.popErrorScope(1);
  // Duplicate open transitions to closed.
  okFacade.open(2, f1.cb);
  assert.equal(f1.events.async[1].ok, false);
  okFacade.dispose();

  // 1b. Runtime onAsyncResult(ok=false) from popErrorScope/waitIdle must pass through without closing facade.
  let savedCB;
  const f1b = makeFakeCB();
  const rtFacade = gpuExecMod.createGPUExecutor({
    canvases: new Map(),
    getWasmMemory: () => null,
    forceWebGL2: false,
    loadWebGL2Executor: async () => { gl2Loads += 1; return gl2ExecMod; },
    loadWebGL2Shaders: async () => { shLoads += 1; return shadersMod; },
    createWebGPU: () => stubExec((id, cb) => { savedCB = cb; cb.onAsyncResult(id, true, { name: "MockGPU" }); }),
  });
  rtFacade.open(1, f1b.cb);
  savedCB.onAsyncResult(99, false, "validation oops");
  assert.equal(f1b.events.async[1].id, 99);
  assert.equal(f1b.events.async[1].ok, false);
  assert.equal(rtFacade.flush(0, 0, 0, 0), "");
  assert.equal(gl2Loads, 0);
  rtFacade.dispose();

  // 2. Auto-fallback: old WebGPU synchronously canceled & disposed before parallel lazy imports.
  const mock = makeMockGL2();
  let webgpuExecRef;
  const order = [];
  const f2 = makeFakeCB();
  const fbFacade = gpuExecMod.createGPUExecutor({
    canvases: new Map([[1, mock.canvas]]),
    getWasmMemory: () => null,
    forceWebGL2: false,
    loadWebGL2Executor: async () => { order.push("loadExec"); return gl2ExecMod; },
    loadWebGL2Shaders: async () => { order.push("loadShaders"); return shadersMod; },
    createWebGPU: () => {
      webgpuExecRef = stubExec((id, cb) => {
        cb.onAsyncResult(id, false, { stage: "adapter", noAdapter: true, message: "no webgpu" });
      });
      return webgpuExecRef;
    },
  });
  fbFacade.open(1, f2.cb);
  await flushMicrotasks(12);
  assert.deepEqual(webgpuExecRef.calls, ["open", "cancelOpen", "dispose"]);
  assert.deepEqual(order, ["loadExec", "loadShaders"]);
  assert.equal(f2.events.async[0].ok, true);
  assert.equal(f2.events.async[0].payload.backend, "webgl2");
  fbFacade.dispose();

  // 3. Auto-fallback double failure preserves WebGPU {stage, noAdapter}.
  const f3 = makeFakeCB();
  const wgpuErr = { stage: "adapter", noAdapter: true, message: "primary missing" };
  const dualFail = gpuExecMod.createGPUExecutor({
    canvases: new Map(),
    getWasmMemory: () => null,
    forceWebGL2: false,
    loadWebGL2Executor: async () => { throw new Error("import boom"); },
    loadWebGL2Shaders: async () => shadersMod,
    createWebGPU: () => stubExec((id, cb) => cb.onAsyncResult(id, false, wgpuErr)),
  });
  dualFail.open(1, f3.cb);
  await flushMicrotasks();
  assert.deepEqual(f3.events.async[0].payload, wgpuErr);

  // Invalid module exports fallback preserves WebGPU error.
  const f3b = makeFakeCB();
  const badExport = gpuExecMod.createGPUExecutor({
    canvases: new Map(),
    getWasmMemory: () => null,
    forceWebGL2: false,
    loadWebGL2Executor: async () => ({}),
    loadWebGL2Shaders: async () => shadersMod,
    createWebGPU: () => stubExec((id, cb) => cb.onAsyncResult(id, false, wgpuErr)),
  });
  badExport.open(1, f3b.cb);
  await flushMicrotasks();
  assert.deepEqual(f3b.events.async[0].payload, wgpuErr);

  // gl2.open failure under auto-fallback preserves WebGPU error; forceWebGL2 reports gl2 error.
  const noGL = makeMockGL2({ noGL: true });
  const f3c = makeFakeCB();
  const gl2FailAuto = gpuExecMod.createGPUExecutor({
    canvases: new Map([[1, noGL.canvas]]),
    getWasmMemory: () => null,
    forceWebGL2: false,
    loadWebGL2Executor: async () => gl2ExecMod,
    loadWebGL2Shaders: async () => shadersMod,
    createWebGPU: () => stubExec((id, cb) => cb.onAsyncResult(id, false, wgpuErr)),
  });
  gl2FailAuto.open(1, f3c.cb);
  await flushMicrotasks();
  assert.deepEqual(f3c.events.async[0].payload, wgpuErr);

  const prevLoc = globalThis.location;
  globalThis.location = { search: "?backend=webgl2" };
  try {
    const f4 = makeFakeCB();
    const forced = gpuExecMod.createGPUExecutor({
      canvases: new Map([[1, noGL.canvas]]),
      getWasmMemory: () => null,
      loadWebGL2Executor: async () => gl2ExecMod,
      loadWebGL2Shaders: async () => shadersMod,
    });
    forced.open(1, f4.cb);
    await flushMicrotasks();
    assert.equal(f4.events.async[0].ok, false);
    assert.equal(f4.events.async[0].payload.stage, "adapter");
    assert.equal(f4.events.async[0].payload.noAdapter, true);
  } finally {
    globalThis.location = prevLoc;
  }

  // Opening-phase WebGPU onDeviceEvent(2) passes through and immediately closes facade.
  const f5 = makeFakeCB();
  let lostGPU;
  const lostFacade = gpuExecMod.createGPUExecutor({
    canvases: new Map(),
    getWasmMemory: () => null,
    forceWebGL2: false,
    createWebGPU: () => {
      lostGPU = stubExec((id, cb) => {
        cb.onDeviceEvent(2, "lost during open");
        cb.onAsyncResult(id, true, {});
      });
      return lostGPU;
    },
  });
  lostFacade.open(1, f5.cb);
  assert.equal(f5.events.device.length, 1);
  assert.equal(f5.events.device[0].kind, 2);
  assert.equal(f5.events.async.length, 0);
  assert.deepEqual(lostGPU.calls, ["open", "cancelOpen", "dispose"]);

  // Late import after cancelOpen is dropped cleanly.
  let resolveLate;
  const f6 = makeFakeCB();
  const lateFacade = gpuExecMod.createGPUExecutor({
    canvases: new Map(),
    getWasmMemory: () => null,
    forceWebGL2: true,
    loadWebGL2Executor: () => new Promise((r) => { resolveLate = r; }),
    loadWebGL2Shaders: async () => shadersMod,
  });
  lateFacade.open(1, f6.cb);
  lateFacade.cancelOpen();
  resolveLate(gl2ExecMod);
  await flushMicrotasks();
  assert.equal(f6.events.async.length, 0);

  // Sync throw from createWebGPU returns device error without crashing.
  const f7 = makeFakeCB();
  const wgpuThrow = gpuExecMod.createGPUExecutor({
    canvases: new Map(),
    getWasmMemory: () => null,
    forceWebGL2: false,
    createWebGPU: () => { throw new Error("wgpu ctor boom"); },
  });
  wgpuThrow.open(1, f7.cb);
  assert.equal(f7.events.async[0].ok, false);
  assert.equal(f7.events.async[0].payload.stage, "device");
  assert.match(f7.events.async[0].payload.message, /wgpu ctor boom/);

  // Sync throw from createWebGL2Executor: forceWebGL2 reports device error; auto-fallback preserves primaryErr.
  const f8 = makeFakeCB();
  const gl2ThrowMod = { createWebGL2Executor: () => { throw new Error("gl2 ctor boom"); } };
  const gl2ThrowForced = gpuExecMod.createGPUExecutor({
    canvases: new Map(),
    getWasmMemory: () => null,
    forceWebGL2: true,
    loadWebGL2Executor: async () => gl2ThrowMod,
    loadWebGL2Shaders: async () => shadersMod,
  });
  gl2ThrowForced.open(1, f8.cb);
  await flushMicrotasks();
  assert.equal(f8.events.async[0].ok, false);
  assert.equal(f8.events.async[0].payload.stage, "device");
  assert.match(f8.events.async[0].payload.message, /gl2 ctor boom/);

  const f9 = makeFakeCB();
  const gl2ThrowAuto = gpuExecMod.createGPUExecutor({
    canvases: new Map(),
    getWasmMemory: () => null,
    forceWebGL2: false,
    loadWebGL2Executor: async () => gl2ThrowMod,
    loadWebGL2Shaders: async () => shadersMod,
    createWebGPU: () => stubExec((id, cb) => cb.onAsyncResult(id, false, wgpuErr)),
  });
  gl2ThrowAuto.open(1, f9.cb);
  await flushMicrotasks();
  assert.deepEqual(f9.events.async[0].payload, wgpuErr);
}

async function testWebGL2FullBranches(gpuExecMod, gl2ExecMod, shadersMod) {
  const mem = { buffer: new ArrayBuffer(65536) };
  const cmd = makeCmdWriter(mem);
  const stagingOff = 32768;
  const stagingU8 = new Uint8Array(mem.buffer, stagingOff);
  const syncArgOff = 49152;
  const syncOutOff = 50176;
  const syncArgDV = new DataView(mem.buffer, syncArgOff, 64);
  const writeU64 = (dv, off, v) => { dv.setUint32(off, v >>> 0, true); dv.setUint32(off + 4, 0, true); };

  // A. Compile/link failure cleans up shader & program without caching.
  const badCompile = makeMockGL2({ failCompile: true });
  const cExec = gl2ExecMod.createWebGL2Executor({
    canvases: new Map([[1, badCompile.canvas]]),
    getWasmMemory: () => mem,
    shaders: shadersMod,
  });
  const fc = makeFakeCB();
  cExec.open(1, fc.cb);
  await flushMicrotasks();
  cmd.reset();
  cmd.u8(5); cmd.u64(1); cmd.str("m"); cmd.str(""); // unverified shaderModule
  cmd.u8(9); cmd.u64(2); cmd.u64(0); cmd.u64(1); cmd.u32(2); cmd.u8(1); cmd.u64(15); cmd.u64(96); cmd.u32(0); cmd.str("p"); cmd.str("vs_quad"); cmd.str("fs_quad");
  assert.match(cExec.flush(0, cmd.len, stagingOff, 0), /SHA-256/);
  cExec.dispose();

  // B. Main full-path exercise covering all 10 SSOT rows.
  const mock = makeMockGL2({ software: true });
  const exec = gl2ExecMod.createWebGL2Executor({
    canvases: new Map([[1, mock.canvas]]),
    getWasmMemory: () => mem,
    preserveDrawingBuffer: true,
    shaders: shadersMod,
  });
  const fb = makeFakeCB();
  exec.open(1, fb.cb);
  await flushMicrotasks();
  assert.equal(fb.events.async[0].ok, true);
  assert.deepEqual(mock.stats.attrs, {
    alpha: false, antialias: false, depth: false, stencil: false, preserveDrawingBuffer: true,
  });
  assert.equal(fb.events.async[0].payload.software, true);

  // Surface 5-state lifecycle.
  writeU64(syncArgDV, 0, 100); writeU64(syncArgDV, 8, 1);
  assert.equal(exec.syncCall(1, syncArgOff, 16, syncOutOff, 64), 0); // create
  assert.ok(exec.syncCall(5, syncArgOff, 16, syncOutOff, 64) < 0); // unconfigured CurrentTexture fails
  writeU64(syncArgDV, 0, 100); syncArgDV.setUint32(8, 2, true); syncArgDV.setUint32(12, 1, true);
  writeU64(syncArgDV, 16, 0x10); syncArgDV.setUint32(24, 32, true); syncArgDV.setUint32(28, 16, true);
  assert.equal(exec.syncCall(3, syncArgOff, 32, syncOutOff, 64), 0); // configure 32x16
  writeU64(syncArgDV, 0, 100); writeU64(syncArgDV, 8, 200);
  assert.equal(exec.syncCall(5, syncArgOff, 16, syncOutOff, 64), 4); // defaultTexture handle=200

  // Create defaultTexture view (201) and verify bindGroup rejects it.
  cmd.reset();
  cmd.u8(3); cmd.u64(201); cmd.u64(200); // view on defaultTexture
  cmd.u8(6); cmd.u64(300); cmd.u32(1); cmd.str("bgl"); cmd.u32(0); cmd.u64(2); cmd.u8(0); cmd.u8(1); cmd.u8(0);
  cmd.u8(8); cmd.u64(301); cmd.u64(300); cmd.u32(1); cmd.str("bg"); cmd.u32(0); cmd.u64(0); cmd.u64(0); cmd.u64(0); cmd.u64(201); cmd.u64(0);
  assert.match(exec.flush(0, cmd.len, stagingOff, 0), /default surface texture/);

  // Create textures: RGBA8 (10,11), BGRA8 (12), R8 (13), RGBA32F (14).
  cmd.reset();
  cmd.u8(2); cmd.u64(10); cmd.u32(2); cmd.u64(0x17); cmd.u32(4); cmd.u32(4); cmd.u32(1); cmd.str("rgba_a");
  cmd.u8(2); cmd.u64(11); cmd.u32(2); cmd.u64(0x17); cmd.u32(4); cmd.u32(4); cmd.u32(1); cmd.str("rgba_b");
  cmd.u8(2); cmd.u64(12); cmd.u32(3); cmd.u64(0x17); cmd.u32(2); cmd.u32(2); cmd.u32(1); cmd.str("bgra");
  cmd.u8(2); cmd.u64(13); cmd.u32(1); cmd.u64(0x17); cmd.u32(2); cmd.u32(1); cmd.u32(1); cmd.str("r8");
  cmd.u8(2); cmd.u64(14); cmd.u32(4); cmd.u64(0x06); cmd.u32(2); cmd.u32(2); cmd.u32(1); cmd.str("f32");
  // Upload RGBA8 padded, BGRA8 swap, R8 tight, RGBA32F unaligned offset.
  stagingU8.set(new Uint8Array(40).fill(7), 0);
  cmd.u8(23); cmd.u64(10); cmd.u32(0); cmd.u32(0); cmd.u32(0); cmd.u64(0); cmd.u32(20); cmd.u32(2); cmd.u32(2); cmd.u32(2); cmd.u32(1); cmd.u32(0); cmd.u32(40);
  stagingU8.set([1, 2, 3, 255, 4, 5, 6, 255, 7, 8, 9, 255, 10, 11, 12, 255], 64);
  cmd.u8(23); cmd.u64(12); cmd.u32(0); cmd.u32(0); cmd.u32(0); cmd.u64(0); cmd.u32(8); cmd.u32(2); cmd.u32(2); cmd.u32(2); cmd.u32(1); cmd.u32(64); cmd.u32(16);
  stagingU8.set([111, 222], 96);
  cmd.u8(23); cmd.u64(13); cmd.u32(0); cmd.u32(0); cmd.u32(0); cmd.u64(0); cmd.u32(0); cmd.u32(1); cmd.u32(2); cmd.u32(1); cmd.u32(1); cmd.u32(96); cmd.u32(2);
  stagingU8.set(new Uint8Array(64), 129); // unaligned +1 for RGBA32F scratch path
  cmd.u8(23); cmd.u64(14); cmd.u32(0); cmd.u32(0); cmd.u32(0); cmd.u64(1); cmd.u32(32); cmd.u32(2); cmd.u32(2); cmd.u32(2); cmd.u32(1); cmd.u32(128); cmd.u32(65);
  assert.equal(exec.flush(0, cmd.len, stagingOff, 512), "");

  // Buffers: uniform (20, size=512), vertex (21, size=256), copy/map (22, size=256).
  cmd.reset();
  cmd.u8(1); cmd.u64(20); cmd.u64(512); cmd.u64(0x48); cmd.str("ubo");
  cmd.u8(1); cmd.u64(21); cmd.u64(256); cmd.u64(0x28); cmd.str("vbo");
  cmd.u8(1); cmd.u64(22); cmd.u64(256); cmd.u64(0x09); cmd.str("rb");
  // Self-copy fail-closed on texture 10.
  cmd.u8(10); cmd.u64(40);
  cmd.u8(24); cmd.u64(40); cmd.u64(10); cmd.u32(0); cmd.u32(0); cmd.u32(0); cmd.u64(10); cmd.u32(0); cmd.u32(0); cmd.u32(0); cmd.u32(2); cmd.u32(2); cmd.u32(1);
  assert.match(exec.flush(0, cmd.len, stagingOff, 512), /self-copy/);

  // 4 blit combinations + 3 readback format branches + CopyTextureToBuffer syncing glTarget!=0 (buf 21).
  cmd.reset();
  cmd.u8(24); cmd.u64(40); cmd.u64(10); cmd.u32(0); cmd.u32(0); cmd.u32(0); cmd.u64(11); cmd.u32(1); cmd.u32(1); cmd.u32(0); cmd.u32(2); cmd.u32(2); cmd.u32(1); // off->off
  cmd.u8(24); cmd.u64(40); cmd.u64(10); cmd.u32(0); cmd.u32(0); cmd.u32(0); cmd.u64(200); cmd.u32(0); cmd.u32(0); cmd.u32(0); cmd.u32(2); cmd.u32(2); cmd.u32(1); // off->def
  cmd.u8(24); cmd.u64(40); cmd.u64(200); cmd.u32(0); cmd.u32(0); cmd.u32(0); cmd.u64(11); cmd.u32(0); cmd.u32(0); cmd.u32(0); cmd.u32(2); cmd.u32(2); cmd.u32(1); // def->off
  // Readback RGBA8 (off->buf21 syncing bufferSubData), BGRA8 (off->buf22), R8 (off->buf22), Default->buf22.
  cmd.u8(25); cmd.u64(40); cmd.u64(10); cmd.u32(0); cmd.u32(0); cmd.u32(0); cmd.u64(21); cmd.u64(0); cmd.u32(8); cmd.u32(2); cmd.u32(2); cmd.u32(2); cmd.u32(1);
  cmd.u8(25); cmd.u64(40); cmd.u64(12); cmd.u32(0); cmd.u32(0); cmd.u32(0); cmd.u64(22); cmd.u64(0); cmd.u32(8); cmd.u32(2); cmd.u32(2); cmd.u32(2); cmd.u32(1);
  cmd.u8(25); cmd.u64(40); cmd.u64(13); cmd.u32(0); cmd.u32(0); cmd.u32(0); cmd.u64(22); cmd.u64(32); cmd.u32(0); cmd.u32(1); cmd.u32(2); cmd.u32(1); cmd.u32(1);
  cmd.u8(25); cmd.u64(40); cmd.u64(200); cmd.u32(0); cmd.u32(0); cmd.u32(0); cmd.u64(22); cmd.u64(64); cmd.u32(8); cmd.u32(2); cmd.u32(2); cmd.u32(2); cmd.u32(1);
  cmd.u8(33); cmd.u64(41); cmd.u64(40); // finish
  cmd.u8(34); cmd.u64(41); cmd.u64(1);  // submit seq=1
  assert.equal(exec.flush(0, cmd.len, stagingOff, 512), "");
  assert.equal(mock.stats.blitCalls.length, 3);
  assert.deepEqual(mock.stats.blitCalls[0].slice(0, 8), [0, 0, 2, 2, 1, 1, 3, 3]);
  assert.deepEqual(mock.stats.blitCalls[1].slice(0, 8), [0, 0, 2, 2, 0, 16, 2, 14]);
  assert.deepEqual(mock.stats.blitCalls[2].slice(0, 8), [0, 14, 2, 16, 0, 2, 2, 0]);
  assert.equal(mock.stats.blitCalls[0][8], mock.gl.COLOR_BUFFER_BIT);
  assert.equal(mock.stats.blitCalls[0][9], mock.gl.NEAREST);
  assert.ok(mock.stats.bufferSubData >= 1);

  // Verify default->default blit branch via computeBlitCoords using a second default handle fails self-copy,
  // and verify duplicate submit fails closed.
  cmd.reset();
  cmd.u8(34); cmd.u64(41); cmd.u64(2);
  assert.match(exec.flush(0, cmd.len, stagingOff, 0), /already submitted/);

  // MapRead on buf 22 verifies BGRA8 swap + R8 extract + Default FB Y-flip reversal.
  exec.mapRead(7, 22, 0, -1);
  await flushMicrotasks();
  const rbData = fb.events.maps[0].data;
  assert.deepEqual([...rbData.slice(0, 16)], [1, 2, 3, 255, 4, 5, 6, 255, 7, 8, 9, 255, 10, 11, 12, 255]);
  assert.deepEqual([...rbData.slice(32, 34)], [111, 222]);
  // Default FB height=16, sy=0, h=2 -> GL readPixels at y=14 returns rows 14 and 15 -> reversed => row0=15, row1=14!
  assert.equal(rbData[64], 15);
  assert.equal(rbData[72], 14);

  // Exercise unaligned UBO scratch + firstInstance != 0 + duplicate endPass + release encoder with active pass.
  const wgslSrc = fs.readFileSync(path.join(REPO_ROOT, "internal/gpu/pipeline.go"), "utf8");
  const startTok = "const shaderSource = `";
  const sIdx = wgslSrc.indexOf(startTok) + startTok.length;
  const eIdx = wgslSrc.indexOf("`", sIdx);
  const shaderCode = wgslSrc.slice(sIdx, eIdx);
  cmd.reset();
  cmd.u8(5); cmd.u64(50); cmd.str("wgsl"); cmd.str(shaderCode);
  cmd.u8(3); cmd.u64(51); cmd.u64(14); // mask_tex RGBA32F view
  cmd.u8(6); cmd.u64(52); cmd.u32(2); cmd.str("g0");
  cmd.u32(0); cmd.u64(1); cmd.u8(1); cmd.u8(0); cmd.u8(0);
  cmd.u32(1); cmd.u64(2); cmd.u8(0); cmd.u8(2); cmd.u8(0);
  cmd.u8(7); cmd.u64(53); cmd.u32(1); cmd.str("l0"); cmd.u64(52);
  cmd.u8(9); cmd.u64(54); cmd.u64(53); cmd.u64(50); cmd.u32(2); cmd.u8(1); cmd.u64(15); cmd.u64(96); cmd.u32(6);
  cmd.str("quad"); cmd.str("vs_quad"); cmd.str("fs_quad");
  for (let i = 0; i < 6; i += 1) { cmd.u64(i * 16); cmd.u32(i); }
  cmd.u8(8); cmd.u64(55); cmd.u64(52); cmd.u32(2); cmd.str("bg0");
  cmd.u32(0); cmd.u64(20); cmd.u64(16); cmd.u64(16); cmd.u64(0); cmd.u64(0); // unaligned offset=16
  cmd.u32(1); cmd.u64(0); cmd.u64(0); cmd.u64(0); cmd.u64(51); cmd.u64(0);
  cmd.u8(10); cmd.u64(60);
  cmd.u8(26); cmd.u64(61); cmd.u64(60); cmd.u64(201); cmd.u8(0); cmd.u8(0); cmd.f64(0); cmd.f64(0); cmd.f64(0); cmd.f64(1); cmd.str("pass");
  cmd.u8(27); cmd.u64(61); cmd.u64(54);
  cmd.u8(28); cmd.u64(61); cmd.u32(0); cmd.u64(55);
  cmd.u8(29); cmd.u64(61); cmd.u32(0); cmd.u64(21); cmd.u64(0); cmd.u64(-1);
  cmd.u8(30); cmd.u64(61); cmd.u32(1); cmd.u32(2); cmd.u32(4); cmd.u32(5);
  cmd.u8(31); cmd.u64(61); cmd.u32(6); cmd.u32(1); cmd.u32(0); cmd.u32(1); // firstInstance=1
  cmd.u8(32); cmd.u64(61);
  cmd.u8(32); cmd.u64(61); // duplicate endPass no-op
  // Offscreen FBO scissor covers the non-flipped branch of applyScissorForTarget.
  cmd.u8(3); cmd.u64(63); cmd.u64(10);
  cmd.u8(26); cmd.u64(64); cmd.u64(60); cmd.u64(63); cmd.u8(0); cmd.u8(0); cmd.f64(0); cmd.f64(0); cmd.f64(0); cmd.f64(1); cmd.str("offpass");
  cmd.u8(30); cmd.u64(64); cmd.u32(0); cmd.u32(1); cmd.u32(2); cmd.u32(2);
  cmd.u8(32); cmd.u64(64);
  cmd.u8(33); cmd.u64(62); cmd.u64(60);
  cmd.u8(34); cmd.u64(62); cmd.u64(3);
  cmd.u8(35); // OP_FLUSH_WRITES no-op
  // Release encoder with active pass cleans up pass handle.
  cmd.u8(10); cmd.u64(70);
  cmd.u8(26); cmd.u64(71); cmd.u64(70); cmd.u64(201); cmd.u8(0); cmd.u8(0); cmd.f64(0); cmd.f64(0); cmd.f64(0); cmd.f64(1); cmd.str("leak");
  cmd.u8(20); cmd.u64(70);
  assert.equal(exec.flush(0, cmd.len, stagingOff, 0), "");
  assert.equal(mock.stats.drawCalls, 1);
  assert.equal(mock.stats.currentProgram, null);
  assert.deepEqual(mock.stats.scissorCalls[0], [1, 16 - (2 + 5), 4, 5]);
  assert.ok(mock.stats.bindRangeCalls.some((x) => x.off === 0 && x.size >= 256)); // scratch UBO used
  assert.ok(mock.stats.unbindTexUnits >= 2);
  assert.ok(mock.stats.pixelStoreCalls.some(([p, v]) => p === mock.gl.UNPACK_ALIGNMENT && v === 1));
  assert.ok(mock.stats.pixelStoreCalls.some(([p, v]) => p === mock.gl.PACK_ALIGNMENT && v === 1));

  // Present increments configureEpoch -> old defaultTexture handle 200 becomes stale.
  writeU64(syncArgDV, 0, 100);
  assert.equal(exec.syncCall(6, syncArgOff, 8, syncOutOff, 64), 4);
  cmd.reset();
  cmd.u8(10); cmd.u64(80);
  cmd.u8(26); cmd.u64(81); cmd.u64(80); cmd.u64(201); cmd.u8(0); cmd.u8(0); cmd.f64(0); cmd.f64(0); cmd.f64(0); cmd.f64(1); cmd.str("stale");
  assert.match(exec.flush(0, cmd.len, stagingOff, 0), /stale or unconfigured/);

  // Error scope: OOM, validation, unmatched event, empty pop, and CONTEXT_LOST_WEBGL.
  assert.equal(exec.pushErrorScope("out-of-memory"), "");
  mock.pushError(mock.gl.OUT_OF_MEMORY);
  exec.popErrorScope(10);
  await flushMicrotasks();
  assert.equal(fb.events.async.find((x) => x.id === 10).ok, false);
  mock.pushError(mock.gl.INVALID_OPERATION);
  assert.equal(exec.pushErrorScope("validation"), ""); // drains unmatched error -> device event 1
  assert.ok(fb.events.device.some((e) => e.kind === 1));
  exec.popErrorScope(11);
  await flushMicrotasks();
  assert.equal(fb.events.async.find((x) => x.id === 11).ok, true);

  // Exercise facade runtime onAsyncResult(ok=false) passthrough for WebGL2 delegate.
  const fgl2rt = makeFakeCB();
  const gl2RtMock = makeMockGL2();
  const gl2RtFacade = gpuExecMod.createGPUExecutor({
    canvases: new Map([[1, gl2RtMock.canvas]]),
    getWasmMemory: () => mem,
    forceWebGL2: true,
    loadWebGL2Executor: async () => gl2ExecMod,
    loadWebGL2Shaders: async () => shadersMod,
  });
  gl2RtFacade.open(1, fgl2rt.cb);
  await flushMicrotasks();
  gl2RtFacade.popErrorScope(42);
  await flushMicrotasks();
  assert.equal(fgl2rt.events.async.find((x) => x.id === 42).ok, false);
  assert.equal(gl2RtFacade.flush(0, 0, 0, 0), "");
  gl2RtFacade.dispose();

  // Runtime context loss + restore + waitIdle fails cleanly without advancing CompletedSeq.
  await flushMicrotasks();
  const submitsBeforeLost = fb.events.submits.length;
  mock.emitLost();
  mock.emitLost();
  mock.emitRestored();
  assert.ok(mock.stats.preventedDefault >= 1);
  assert.equal(fb.events.device.filter((e) => e.kind === 2).length, 1);
  exec.waitIdle(12);
  await flushMicrotasks();
  assert.equal(fb.events.async.find((x) => x.id === 12).ok, false);
  assert.equal(fb.events.submits.length, submitsBeforeLost);

  exec.dispose();
  assertAllGLObjectsFreed(mock, "main");

  // C. compileAndLinkProgram shader failure and link failure cleanup.
  const badLink = makeMockGL2({ failCompile: true });
  const lExec = gl2ExecMod.createWebGL2Executor({
    canvases: new Map([[1, badLink.canvas]]),
    getWasmMemory: () => mem,
    shaders: shadersMod,
  });
  const fl = makeFakeCB();
  lExec.open(1, fl.cb);
  await flushMicrotasks();
  cmd.reset();
  cmd.u8(5); cmd.u64(1); cmd.str("ok"); cmd.str(shaderCode);
  cmd.u8(9); cmd.u64(2); cmd.u64(0); cmd.u64(1); cmd.u32(2); cmd.u8(1); cmd.u64(15); cmd.u64(96); cmd.u32(6);
  cmd.str("q"); cmd.str("vs_quad"); cmd.str("fs_quad");
  for (let i = 0; i < 6; i += 1) { cmd.u64(i * 16); cmd.u32(i); }
  assert.match(lExec.flush(0, cmd.len, stagingOff, 0), /compile failed/);
  assert.equal(badLink.stats.deletedShaders, 2);
  assert.equal(badLink.stats.currentProgram, null);
  lExec.dispose();
  assertAllGLObjectsFreed(badLink, "badCompile");

  const linkBoom = makeMockGL2({ failLink: true });
  const lkExec = gl2ExecMod.createWebGL2Executor({
    canvases: new Map([[1, linkBoom.canvas]]),
    getWasmMemory: () => mem,
    shaders: shadersMod,
  });
  const flk = makeFakeCB();
  lkExec.open(1, flk.cb);
  await flushMicrotasks();
  assert.match(lkExec.flush(0, cmd.len, stagingOff, 0), /link failed/);
  assert.equal(linkBoom.stats.deletedPrograms, 1);
  assert.equal(linkBoom.stats.currentProgram, null);
  lkExec.dispose();
  assertAllGLObjectsFreed(linkBoom, "failLink");

  // R2 P2: compileAndLinkProgram finally clears currentProgram when uniform1i throws after useProgram(prog),
  // and releases vs when the second createShader throws (verified before dispose()).
  const uniThrow = makeMockGL2({ throwOnUniform1i: true });
  const uExec = gl2ExecMod.createWebGL2Executor({
    canvases: new Map([[1, uniThrow.canvas]]),
    getWasmMemory: () => mem,
    shaders: shadersMod,
  });
  uExec.open(1, makeFakeCB().cb);
  await flushMicrotasks();
  assert.match(uExec.flush(0, cmd.len, stagingOff, 0), /uniform1i boom/);
  assert.ok(uniThrow.stats.useProgramCalls.some((id) => id !== null));
  assert.equal(uniThrow.stats.currentProgram, null);
  assert.equal(uniThrow.liveCounts().programs, 0);
  assert.equal(uniThrow.liveCounts().shaders, 0);
  uExec.dispose();
  assertAllGLObjectsFreed(uniThrow, "uniform1iThrow");

  const sh2Throw = makeMockGL2({ throwOnSecondCreateShader: true });
  const sh2Exec = gl2ExecMod.createWebGL2Executor({
    canvases: new Map([[1, sh2Throw.canvas]]),
    getWasmMemory: () => mem,
    shaders: shadersMod,
  });
  sh2Exec.open(1, makeFakeCB().cb);
  await flushMicrotasks();
  assert.match(sh2Exec.flush(0, cmd.len, stagingOff, 0), /createShader2 boom/);
  assert.equal(sh2Throw.stats.deletedShaders, 1);
  assert.equal(sh2Throw.liveCounts().shaders, 0);
  sh2Exec.dispose();
  assertAllGLObjectsFreed(sh2Throw, "secondCreateShaderThrow");

  // R2 P2: OP_CREATE_TEXTURE and OP_CREATE_SAMPLER rollback without leaking (verified before dispose()).
  const texThrow = makeMockGL2({ texStorageThrows: true });
  const ttExec = gl2ExecMod.createWebGL2Executor({
    canvases: new Map([[1, texThrow.canvas]]),
    getWasmMemory: () => mem,
    shaders: shadersMod,
  });
  ttExec.open(1, makeFakeCB().cb);
  await flushMicrotasks();
  cmd.reset();
  cmd.u8(2); cmd.u64(1); cmd.u32(2); cmd.u64(0x17); cmd.u32(4); cmd.u32(4); cmd.u32(1); cmd.str("texboom");
  assert.match(ttExec.flush(0, cmd.len, stagingOff, 0), /texStorage boom/);
  assert.equal(texThrow.stats.deletedTextures, 1);
  assert.equal(texThrow.liveCounts().textures, 0);
  ttExec.dispose();
  assertAllGLObjectsFreed(texThrow, "texThrow");

  const sampThrow = makeMockGL2({ samplerParamThrows: true });
  const stExec = gl2ExecMod.createWebGL2Executor({
    canvases: new Map([[1, sampThrow.canvas]]),
    getWasmMemory: () => mem,
    shaders: shadersMod,
  });
  stExec.open(1, makeFakeCB().cb);
  await flushMicrotasks();
  cmd.reset();
  cmd.u8(4); cmd.u64(1); cmd.u8(0); cmd.str("sampboom");
  assert.match(stExec.flush(0, cmd.len, stagingOff, 0), /samplerParam boom/);
  assert.equal(sampThrow.stats.deletedSamplers, 1);
  assert.equal(sampThrow.liveCounts().samplers, 0);
  stExec.dispose();
  assertAllGLObjectsFreed(sampThrow, "sampThrow");

  // D. R1/R2 Regression 1: steady-state unscoped draw pass performs zero gl.getError() calls (with positive control).
  const steadyMock = makeMockGL2();
  const sExec = gl2ExecMod.createWebGL2Executor({
    canvases: new Map([[1, steadyMock.canvas]]),
    getWasmMemory: () => mem,
    shaders: shadersMod,
  });
  const fsCB = makeFakeCB();
  sExec.open(1, fsCB.cb);
  await flushMicrotasks();
  writeU64(syncArgDV, 0, 100); writeU64(syncArgDV, 8, 1);
  assert.equal(sExec.syncCall(1, syncArgOff, 16, syncOutOff, 64), 0);
  writeU64(syncArgDV, 0, 100); syncArgDV.setUint32(8, 2, true); syncArgDV.setUint32(12, 1, true);
  writeU64(syncArgDV, 16, 0x10); syncArgDV.setUint32(24, 16, true); syncArgDV.setUint32(28, 16, true);
  assert.equal(sExec.syncCall(3, syncArgOff, 32, syncOutOff, 64), 0);
  writeU64(syncArgDV, 0, 100); writeU64(syncArgDV, 8, 200);
  assert.equal(sExec.syncCall(5, syncArgOff, 16, syncOutOff, 64), 4);
  steadyMock.stats.getErrorCalls = 0;

  cmd.reset();
  cmd.u8(1); cmd.u64(1); cmd.u64(96); cmd.u64(0x28); cmd.str("vbo");
  cmd.u8(1); cmd.u64(11); cmd.u64(256); cmd.u64(0x48); cmd.str("ubo");
  cmd.u8(2); cmd.u64(2); cmd.u32(2); cmd.u64(0x17); cmd.u32(4); cmd.u32(4); cmd.u32(1); cmd.str("t0");
  cmd.u8(2); cmd.u64(3); cmd.u32(2); cmd.u64(0x17); cmd.u32(4); cmd.u32(4); cmd.u32(1); cmd.str("t1");
  cmd.u8(2); cmd.u64(12); cmd.u32(4); cmd.u64(0x06); cmd.u32(2); cmd.u32(2); cmd.u32(1); cmd.str("mask");
  cmd.u8(4); cmd.u64(4); cmd.u8(0); cmd.str("s");
  cmd.u8(5); cmd.u64(5); cmd.str("wgsl"); cmd.str(shaderCode);
  cmd.u8(3); cmd.u64(13); cmd.u64(12);
  cmd.u8(6); cmd.u64(14); cmd.u32(2); cmd.str("g0");
  cmd.u32(0); cmd.u64(1); cmd.u8(1); cmd.u8(0); cmd.u8(0);
  cmd.u32(1); cmd.u64(2); cmd.u8(0); cmd.u8(2); cmd.u8(0);
  cmd.u8(7); cmd.u64(15); cmd.u32(1); cmd.str("l0"); cmd.u64(14);
  cmd.u8(9); cmd.u64(6); cmd.u64(15); cmd.u64(5); cmd.u32(2); cmd.u8(1); cmd.u64(15); cmd.u64(96); cmd.u32(6);
  cmd.str("p"); cmd.str("vs_quad"); cmd.str("fs_quad");
  for (let i = 0; i < 6; i += 1) { cmd.u64(i * 16); cmd.u32(i); }
  cmd.u8(8); cmd.u64(16); cmd.u64(14); cmd.u32(2); cmd.str("bg0");
  cmd.u32(0); cmd.u64(11); cmd.u64(0); cmd.u64(256); cmd.u64(0); cmd.u64(0);
  cmd.u32(1); cmd.u64(0); cmd.u64(0); cmd.u64(0); cmd.u64(13); cmd.u64(0);
  cmd.u8(3); cmd.u64(7); cmd.u64(200);
  cmd.u8(10); cmd.u64(8);
  cmd.u8(24); cmd.u64(8); cmd.u64(2); cmd.u32(0); cmd.u32(0); cmd.u32(0); cmd.u64(3); cmd.u32(0); cmd.u32(0); cmd.u32(0); cmd.u32(2); cmd.u32(2); cmd.u32(1);
  cmd.u8(26); cmd.u64(9); cmd.u64(8); cmd.u64(7); cmd.u8(0); cmd.u8(0); cmd.f64(0); cmd.f64(0); cmd.f64(0); cmd.f64(1); cmd.str("pass");
  cmd.u8(27); cmd.u64(9); cmd.u64(6);
  cmd.u8(28); cmd.u64(9); cmd.u32(0); cmd.u64(16);
  cmd.u8(29); cmd.u64(9); cmd.u32(0); cmd.u64(1); cmd.u64(0); cmd.u64(-1);
  cmd.u8(30); cmd.u64(9); cmd.u32(0); cmd.u32(0); cmd.u32(8); cmd.u32(8);
  cmd.u8(31); cmd.u64(9); cmd.u32(6); cmd.u32(1); cmd.u32(0); cmd.u32(0);
  cmd.u8(32); cmd.u64(9);
  cmd.u8(33); cmd.u64(10); cmd.u64(8);
  cmd.u8(34); cmd.u64(10); cmd.u64(1);
  assert.equal(sExec.flush(0, cmd.len, stagingOff, 0), "");
  assert.equal(steadyMock.stats.drawCalls, 1);
  // writeDirect buffer & texture.
  stagingU8.set([1, 2, 3, 4], 0);
  assert.equal(sExec.writeDirect(0, 1, 0, stagingOff, 4, 0, 0), "");
  const metaOff = 48000;
  const metaDV = new DataView(mem.buffer, metaOff, 40);
  metaDV.setUint32(0, 0, true); metaDV.setUint32(4, 0, true); metaDV.setUint32(8, 0, true);
  metaDV.setUint32(12, 0, true); metaDV.setUint32(16, 0, true);
  metaDV.setUint32(20, 1, true); metaDV.setUint32(24, 1, true); metaDV.setUint32(28, 1, true);
  writeU64(metaDV, 32, 0);
  assert.equal(sExec.writeDirect(1, 2, 0, stagingOff, 4, metaOff, 40), "");
  // Present.
  writeU64(syncArgDV, 0, 100);
  assert.equal(sExec.syncCall(6, syncArgOff, 8, syncOutOff, 64), 4);
  assert.equal(steadyMock.stats.getErrorCalls, 0, "unscoped steady-state path must not call gl.getError()");

  // Positive control: inside an active error scope, writeDirect drains and captures GL errors.
  assert.equal(sExec.pushErrorScope("validation"), "");
  steadyMock.stats.getErrorCalls = 0;
  steadyMock.pushError(steadyMock.gl.INVALID_OPERATION);
  assert.equal(sExec.writeDirect(0, 1, 0, stagingOff, 4, 0, 0), "");
  assert.ok(steadyMock.stats.getErrorCalls >= 1);
  sExec.popErrorScope(20);
  await flushMicrotasks();
  assert.equal(fsCB.events.async.find((x) => x.id === 20).ok, false);
  sExec.dispose();
  assertAllGLObjectsFreed(steadyMock, "steady");

  // E. R1 Regression 2: CONTEXT_LOST_WEBGL during execOpen drainGLErrors (facade + direct).
  const openLostFacadeMock = makeMockGL2({ errorQueue: [0x9242], loseOnContextLostError: true });
  const folf = makeFakeCB();
  const openLostFacade = gpuExecMod.createGPUExecutor({
    canvases: new Map([[1, openLostFacadeMock.canvas]]),
    getWasmMemory: () => mem,
    forceWebGL2: true,
    loadWebGL2Executor: async () => gl2ExecMod,
    loadWebGL2Shaders: async () => shadersMod,
  });
  openLostFacade.open(1, folf.cb);
  await flushMicrotasks();
  assert.equal(folf.events.device.filter((e) => e.kind === 2).length, 1);
  assert.equal(folf.events.async.length, 0);
  assertAllGLObjectsFreed(openLostFacadeMock, "openLostFacade");

  const openLostDirectMock = makeMockGL2({ errorQueue: [0x9242], loseOnContextLostError: true });
  const fold = makeFakeCB();
  const openLostDirect = gl2ExecMod.createWebGL2Executor({
    canvases: new Map([[1, openLostDirectMock.canvas]]),
    getWasmMemory: () => mem,
    shaders: shadersMod,
  });
  openLostDirect.open(1, fold.cb);
  await flushMicrotasks();
  assert.equal(fold.events.device.filter((e) => e.kind === 2).length, 1);
  assert.equal(fold.events.async.length, 1);
  assert.equal(fold.events.async[0].ok, false);
  openLostDirect.dispose();
  assertAllGLObjectsFreed(openLostDirectMock, "openLostDirect");

  // F. R1 Regression 3: mid-batch loss in [OP_WRITE_BUFFER, OP_CREATE_BUFFER] aborts before op 2.
  const midBatchMock = makeMockGL2();
  const fmb = makeFakeCB();
  const mbExec = gl2ExecMod.createWebGL2Executor({
    canvases: new Map([[1, midBatchMock.canvas]]),
    getWasmMemory: () => mem,
    shaders: shadersMod,
  });
  mbExec.open(1, fmb.cb);
  await flushMicrotasks();
  cmd.reset();
  cmd.u8(1); cmd.u64(1); cmd.u64(64); cmd.u64(0x28); cmd.str("vbo");
  assert.equal(mbExec.flush(0, cmd.len, stagingOff, 0), "");
  const bufCreatesBefore = midBatchMock.stats.createBufferCalls;
  midBatchMock.setLoseOnBufferSubData(true);
  cmd.reset();
  stagingU8.set([1, 2, 3, 4], 0);
  cmd.u8(22); cmd.u64(1); cmd.u64(0); cmd.u32(0); cmd.u32(4);
  cmd.u8(1); cmd.u64(999); cmd.u64(64); cmd.u64(0x28); cmd.str("never");
  assert.match(mbExec.flush(0, cmd.len, stagingOff, 4), /WebGL2 context lost/);
  assert.equal(midBatchMock.stats.createBufferCalls, bufCreatesBefore);
  assert.equal(fmb.events.device.filter((e) => e.kind === 2).length, 1);
  mbExec.dispose();
  assertAllGLObjectsFreed(midBatchMock, "midBatch");

  // G. R1/R2 Regression 4: readPixels loss aborts before overwriting cpuData/bufferSubData,
  // and heldObjects are released by execSubmit finally BEFORE dispose().
  const rpLostMock = makeMockGL2();
  const frp = makeFakeCB();
  const rpExec = gl2ExecMod.createWebGL2Executor({
    canvases: new Map([[1, rpLostMock.canvas]]),
    getWasmMemory: () => mem,
    shaders: shadersMod,
  });
  rpExec.open(1, frp.cb);
  await flushMicrotasks();
  cmd.reset();
  cmd.u8(2); cmd.u64(10); cmd.u32(2); cmd.u64(0x17); cmd.u32(2); cmd.u32(2); cmd.u32(1); cmd.str("src");
  cmd.u8(1); cmd.u64(20); cmd.u64(64); cmd.u64(0x28); cmd.str("dst"); // glTarget!=0
  cmd.u8(10); cmd.u64(30);
  cmd.u8(25); cmd.u64(30); cmd.u64(10); cmd.u32(0); cmd.u32(0); cmd.u32(0); cmd.u64(20); cmd.u64(0); cmd.u32(8); cmd.u32(1); cmd.u32(2); cmd.u32(1); cmd.u32(1);
  cmd.u8(33); cmd.u64(31); cmd.u64(30);
  // Release root handles before submit so only cmd.heldObjects retains tex 10 & buf 20.
  cmd.u8(12); cmd.u64(10);
  cmd.u8(11); cmd.u64(20);
  cmd.u8(20); cmd.u64(30);
  assert.equal(rpExec.flush(0, cmd.len, stagingOff, 0), "");
  assert.equal(rpLostMock.liveCounts().textures, 1);
  assert.equal(rpLostMock.liveCounts().buffers, 1);
  const subDataBeforeRP = rpLostMock.stats.bufferSubData;
  rpLostMock.setLoseAfterReadPixels(true);
  cmd.reset();
  cmd.u8(34); cmd.u64(31); cmd.u64(1);
  assert.match(rpExec.flush(0, cmd.len, stagingOff, 0), /WebGL2 context lost/);
  assert.equal(rpLostMock.stats.bufferSubData, subDataBeforeRP);
  assert.equal(frp.events.device.filter((e) => e.kind === 2).length, 1);
  assert.equal(rpLostMock.liveCounts().textures, 0);
  assert.equal(rpLostMock.liveCounts().buffers, 0);
  assert.equal(rpLostMock.liveCounts().fbos, 0);
  rpExec.dispose();
  assertAllGLObjectsFreed(rpLostMock, "readPixelsLost");

  // H. R1 Regression 5: OP_CREATE_BUFFER bufferData throw deletes glBuf without leaking.
  const bufThrowMock = makeMockGL2({ bufferDataThrows: true });
  const fbt = makeFakeCB();
  const btExec = gl2ExecMod.createWebGL2Executor({
    canvases: new Map([[1, bufThrowMock.canvas]]),
    getWasmMemory: () => mem,
    shaders: shadersMod,
  });
  btExec.open(1, fbt.cb);
  await flushMicrotasks();
  cmd.reset();
  cmd.u8(1); cmd.u64(1); cmd.u64(64); cmd.u64(0x28); cmd.str("boom");
  assert.match(btExec.flush(0, cmd.len, stagingOff, 0), /bufferData boom/);
  assert.equal(bufThrowMock.stats.deletedBuffers, 1);
  assert.equal(bufThrowMock.liveCounts().buffers, 0);
  btExec.dispose();
  assertAllGLObjectsFreed(bufThrowMock, "bufThrow");

  // I. R1 Regression 6: silent loss detected on waitIdle / popErrorScope / mapRead emits onDeviceEvent(2) first.
  for (const kind of ["waitIdle", "popErrorScope", "mapRead"]) {
    const order = [];
    const m = makeMockGL2();
    const cb = {
      onSubmitDone: (seq) => order.push(`submit:${seq}`),
      onMapDone: (id) => order.push(`map:${id}`),
      onDeviceEvent: (evKind) => order.push(`device:${evKind}`),
      onAsyncResult: (id, ok) => order.push(`async:${id}:${ok}`),
    };
    const e = gl2ExecMod.createWebGL2Executor({
      canvases: new Map([[1, m.canvas]]),
      getWasmMemory: () => mem,
      shaders: shadersMod,
    });
    e.open(1, cb);
    await flushMicrotasks();
    order.length = 0;
    if (kind === "mapRead") {
      cmd.reset();
      cmd.u8(1); cmd.u64(1); cmd.u64(16); cmd.u64(0x09); cmd.str("mr");
      assert.equal(e.flush(0, cmd.len, stagingOff, 0), "");
    } else if (kind === "popErrorScope") {
      assert.equal(e.pushErrorScope("validation"), "");
    }
    m.setLost(true);
    if (kind === "waitIdle") e.waitIdle(55);
    else if (kind === "popErrorScope") e.popErrorScope(55);
    else e.mapRead(55, 1, 0, 8);
    await flushMicrotasks();
    assert.equal(order[0], "device:2", `${kind}: device:2 must fire before reply, got ${order}`);
    assert.ok(order.length >= 2, `${kind}: missing reply after device:2`);
    e.dispose();
    assertAllGLObjectsFreed(m, `silent_${kind}`);
  }

  // J. R1 Regression 7: Fail-Closed guards (requireTextureRef, MAP_READ usage, loadOp/storeOp, canvas lookup, post-flush loss).
  const guardCanvases = new Map();
  const guardMock = makeMockGL2();
  guardCanvases.set(1, guardMock.canvas);
  const fg = makeFakeCB();
  const gExec = gl2ExecMod.createWebGL2Executor({
    canvases: guardCanvases,
    getWasmMemory: () => mem,
    shaders: shadersMod,
  });
  gExec.open(1, fg.cb);
  await flushMicrotasks();
  // Create a non-texture buffer (handle 1) and pass it to view/copy/readback.
  cmd.reset();
  cmd.u8(1); cmd.u64(1); cmd.u64(64); cmd.u64(0x28); cmd.str("not_tex");
  cmd.u8(10); cmd.u64(2);
  assert.equal(gExec.flush(0, cmd.len, stagingOff, 0), "");
  cmd.reset();
  cmd.u8(3); cmd.u64(3); cmd.u64(1); // view on buffer
  assert.match(gExec.flush(0, cmd.len, stagingOff, 0), /invalid view texture handle/);
  cmd.reset();
  cmd.u8(24); cmd.u64(2); cmd.u64(1); cmd.u32(0); cmd.u32(0); cmd.u32(0); cmd.u64(1); cmd.u32(0); cmd.u32(0); cmd.u32(0); cmd.u32(1); cmd.u32(1); cmd.u32(1);
  assert.match(gExec.flush(0, cmd.len, stagingOff, 0), /invalid copy source texture handle/);
  cmd.reset();
  cmd.u8(25); cmd.u64(2); cmd.u64(1); cmd.u32(0); cmd.u32(0); cmd.u32(0); cmd.u64(1); cmd.u64(0); cmd.u32(0); cmd.u32(1); cmd.u32(1); cmd.u32(1); cmd.u32(1);
  assert.match(gExec.flush(0, cmd.len, stagingOff, 0), /invalid readback source texture handle/);
  // mapRead without MAP_READ usage fails closed.
  gExec.mapRead(77, 1, 0, 4);
  await flushMicrotasks();
  assert.match(fg.events.maps.find((m) => m.id === 77).err, /not readable/);
  // Invalid loadOp and storeOp fail closed.
  cmd.reset();
  cmd.u8(26); cmd.u64(4); cmd.u64(2); cmd.u64(0); cmd.u8(1); cmd.u8(0); cmd.f64(0); cmd.f64(0); cmd.f64(0); cmd.f64(1); cmd.str("badload");
  assert.match(gExec.flush(0, cmd.len, stagingOff, 0), /unsupported loadOp code/);
  cmd.reset();
  cmd.u8(26); cmd.u64(4); cmd.u64(2); cmd.u64(0); cmd.u8(0); cmd.u8(1); cmd.f64(0); cmd.f64(0); cmd.f64(0); cmd.f64(1); cmd.str("badstore");
  assert.match(gExec.flush(0, cmd.len, stagingOff, 0), /unsupported storeOp code/);
  // handleSyncCreateSurface rejects missing lookupCanvas(1) instead of falling back to glCanvas.
  guardCanvases.delete(1);
  writeU64(syncArgDV, 0, 100); writeU64(syncArgDV, 8, 1);
  assert.ok(gExec.syncCall(1, syncArgOff, 16, syncOutOff, 64) < 0);
  // Post gl.flush() context loss in execSubmit throws and emits device:2.
  cmd.reset();
  cmd.u8(33); cmd.u64(5); cmd.u64(2);
  cmd.u8(34); cmd.u64(5); cmd.u64(1);
  guardMock.setLoseOnFlush(true);
  assert.match(gExec.flush(0, cmd.len, stagingOff, 0), /WebGL2 context lost/);
  assert.equal(fg.events.device.filter((e) => e.kind === 2).length, 1);
  gExec.dispose();
  assertAllGLObjectsFreed(guardMock, "guards");

  // K. R2 P1 Regression 1: [INVALID_OPERATION, CONTEXT_LOST_WEBGL] co-drain emits kind=2 before kind=1.
  {
    const order = [];
    const m = makeMockGL2();
    const e = gl2ExecMod.createWebGL2Executor({
      canvases: new Map([[1, m.canvas]]),
      getWasmMemory: () => mem,
      shaders: shadersMod,
    });
    e.open(1, {
      onSubmitDone() {},
      onMapDone() {},
      onDeviceEvent: (kind) => order.push(`device:${kind}`),
      onAsyncResult() {},
    });
    await flushMicrotasks();
    m.pushError(m.gl.INVALID_OPERATION);
    m.pushError(m.gl.CONTEXT_LOST_WEBGL);
    assert.match(e.pushErrorScope("validation"), /WebGL2 context lost/);
    assert.deepEqual(order, ["device:2", "device:1"]);
    e.dispose();
    assertAllGLObjectsFreed(m, "r2_codrain");
  }

  // L. R2 P1 Regression 2: writeDirect buffer and texture paths detect loss after write and emit device:2.
  for (const kind of ["buffer", "texture"]) {
    const order = [];
    const m = makeMockGL2();
    const e = gl2ExecMod.createWebGL2Executor({
      canvases: new Map([[1, m.canvas]]),
      getWasmMemory: () => mem,
      shaders: shadersMod,
    });
    e.open(1, {
      onSubmitDone() {},
      onMapDone() {},
      onDeviceEvent: (evKind) => order.push(`device:${evKind}`),
      onAsyncResult() {},
    });
    await flushMicrotasks();
    cmd.reset();
    cmd.u8(1); cmd.u64(1); cmd.u64(64); cmd.u64(0x28); cmd.str("wd_buf");
    cmd.u8(2); cmd.u64(2); cmd.u32(2); cmd.u64(0x17); cmd.u32(2); cmd.u32(2); cmd.u32(1); cmd.str("wd_tex");
    assert.equal(e.flush(0, cmd.len, stagingOff, 0), "");
    stagingU8.set([1, 2, 3, 4], 0);
    if (kind === "buffer") {
      m.setLoseOnBufferSubData(true);
      assert.match(e.writeDirect(0, 1, 0, stagingOff, 4, 0, 0), /WebGL2 context lost/);
    } else {
      m.setLoseOnTexSubImage(true);
      const wdMetaOff = 48000;
      const wdMetaDV = new DataView(mem.buffer, wdMetaOff, 40);
      wdMetaDV.setUint32(0, 0, true); wdMetaDV.setUint32(4, 0, true); wdMetaDV.setUint32(8, 0, true);
      wdMetaDV.setUint32(12, 0, true); wdMetaDV.setUint32(16, 0, true);
      wdMetaDV.setUint32(20, 1, true); wdMetaDV.setUint32(24, 1, true); wdMetaDV.setUint32(28, 1, true);
      writeU64(wdMetaDV, 32, 0);
      assert.match(e.writeDirect(1, 2, 0, stagingOff, 4, wdMetaOff, 40), /WebGL2 context lost/);
    }
    assert.deepEqual(order, ["device:2"], `writeDirect(${kind}) must emit device:2`);
    e.dispose();
    assertAllGLObjectsFreed(m, `r2_writeDirect_${kind}`);
  }

  // M. R2 P1 Regression 4: execOpen initial drain emits kind=1 whose callback reentrantly calls dispose();
  // microtask must bail cleanly with zero TypeError and zero second onAsyncResult.
  {
    const m = makeMockGL2({ errorQueue: [0x0502] });
    const events = { device: [], async: [] };
    const e = gl2ExecMod.createWebGL2Executor({
      canvases: new Map([[1, m.canvas]]),
      getWasmMemory: () => mem,
      shaders: shadersMod,
    });
    e.open(1, {
      onSubmitDone() {},
      onMapDone() {},
      onDeviceEvent(kind, msg) {
        events.device.push({ kind, msg });
        if (kind === 1) e.dispose();
      },
      onAsyncResult(id, ok, payload) {
        events.async.push({ id, ok, payload });
      },
    });
    await flushMicrotasks();
    assert.equal(events.device.length, 1);
    assert.equal(events.device[0].kind, 1);
    assert.equal(events.async.length, 0);
    assertAllGLObjectsFreed(m, "r2_open_reentrant_dispose");
  }
}

async function main() {
  await testAssertHitNegativeSelfCheck();

  const gpuURL = pathToFileURL(GPU_EXEC_PATH).href;
  const gl2URL = pathToFileURL(GL2_EXEC_PATH).href;
  const shURL = pathToFileURL(SHADERS_PATH).href;
  const gpuSrc = fs.readFileSync(GPU_EXEC_PATH, "utf8");
  const gl2Src = fs.readFileSync(GL2_EXEC_PATH, "utf8");

  const session = new inspector.Session();
  session.connect();
  const postIns = (m, p) => new Promise((res, rej) => session.post(m, p, (e, r) => (e ? rej(e) : res(r))));
  await postIns("Profiler.enable");
  await postIns("Profiler.startPreciseCoverage", { callCount: true, detailed: true });

  const [gpuExecMod, gl2ExecMod, shadersMod] = await Promise.all([
    import(gpuURL),
    import(gl2URL),
    import(shURL),
  ]);
  await testFacade(gpuExecMod, gl2ExecMod, shadersMod);
  await testWebGL2FullBranches(gpuExecMod, gl2ExecMod, shadersMod);

  const { result } = await postIns("Profiler.takePreciseCoverage");
  await postIns("Profiler.stopPreciseCoverage");
  session.disconnect();

  const gpuCov = result.find((s) => s.url === gpuURL);
  const gl2Cov = result.find((s) => s.url === gl2URL);
  assert.ok(gpuCov, "missing V8 coverage for gpu_executor.mjs");
  assert.ok(gl2Cov, "missing V8 coverage for webgl2_executor.mjs");

  const hitCounts = {
    facade_active_delegate: assertHit(gpuCov, gpuSrc, "facade:active_delegate", 'return phase === "open" ? delegate : null;', "function activeDelegate() {"),
    facade_non_open_flush: assertHit(gpuCov, gpuSrc, "facade:non_open_flush", "flush(cmdPtr, cmdLen, stagingPtr, stagingLen) {\n      const target = activeDelegate();\n      if (!target) return NOT_OPEN_ERR;", "export function createGPUExecutor(opts = {}) {", "return NOT_OPEN_ERR;"),
    facade_non_open_sync: assertHit(gpuCov, gpuSrc, "facade:non_open_sync", "const target = activeDelegate();\n      if (!target) return -1;", "export function createGPUExecutor(opts = {}) {", "return -1;"),
    facade_runtime_async_passthrough_wgpu: assertHit(gpuCov, gpuSrc, "facade:wgpu_runtime_async", "if (phase !== \"opening\") {\n              safeCall(() => cb.onAsyncResult(rID, ok, payload));", "export function createGPUExecutor(opts = {}) {", "safeCall(() => cb.onAsyncResult(rID, ok, payload));"),
    facade_runtime_async_passthrough_gl2: assertHit(gpuCov, gpuSrc, "facade:gl2_runtime_async", "if (phase !== \"opening\") {\n            safeCall(() => cb.onAsyncResult(rID, ok, payload));", "async function openWebGL2(gen, reqID, cb, primaryErr, reportGL2Err) {", "safeCall(() => cb.onAsyncResult(rID, ok, payload));"),
    facade_force_query: assertHit(gpuCov, gpuSrc, "facade:force_query", 'return new URLSearchParams(search).get("backend") === "webgl2";', "function queryForcesWebGL2() {"),
    facade_auto_fallback_primary_err: assertHit(gpuCov, gpuSrc, "facade:dual_fail_primary", "const payload = reportGL2Err\n        ? { stage: \"adapter\", noAdapter: true, message: errMessage(err) }\n        : primaryErr;\n      safeCall(() => cb.onAsyncResult(reqID, false, payload));", "async function openWebGL2(gen, reqID, cb, primaryErr, reportGL2Err) {", "safeCall(() => cb.onAsyncResult(reqID, false, payload));"),
    facade_gl2_sync_throw: assertHit(gpuCov, gpuSrc, "facade:gl2_sync_throw", "const payload = reportGL2Err\n        ? { stage: \"device\", noAdapter: false, message: errMessage(err) }\n        : primaryErr;", "async function openWebGL2(gen, reqID, cb, primaryErr, reportGL2Err) {"),
    facade_wgpu_sync_throw: assertHit(gpuCov, gpuSrc, "facade:wgpu_sync_throw", 'safeCall(() => cb.onAsyncResult(reqID, false, { stage: "device", noAdapter: false, message: errMessage(err) }));', "export function createGPUExecutor(opts = {}) {"),
    facade_opening_lost: assertHit(gpuCov, gpuSrc, "facade:opening_lost", "if (kind === 2 && phase === \"opening\") {\n              closeFacade();\n            }", "export function createGPUExecutor(opts = {}) {", "closeFacade();"),
    gl2_ensure_alive_mark_lost: assertHit(gl2Cov, gl2Src, "gl2:ensure_alive_mark_lost", 'if (!closed && gl !== null) markContextLost("WebGL2 context lost");', "function ensureGLAliveOrMarkLost() {"),
    gl2_flush_pending_events: assertHit(gl2Cov, gl2Src, "gl2:flush_pending_events", "safeCall(() => callbacks.onDeviceEvent(ev.kind, ev.msg));", "function flushPendingEvents(gen = generation) {"),
    gl2_mark_lost: assertHit(gl2Cov, gl2Src, "gl2:mark_lost", "pendingDeviceEvents.unshift({ kind: 2, msg: reason });", "function markContextLost(reason = \"WebGL2 context lost\") {"),
    gl2_drain_if_scoped: assertHit(gl2Cov, gl2Src, "gl2:drain_if_scoped", "if (errorScopeStack.length > 0) drainGLErrors();", "function drainGLErrorsIfScoped() {"),
    gl2_require_tex_ref_err: assertHit(gl2Cov, gl2Src, "gl2:require_tex_ref_err", "throw new Error(`invalid ${role} texture handle: ${handle}`);", "function requireTextureRef(handle, role) {"),
    gl2_create_buf_cleanup: assertHit(gl2Cov, gl2Src, "gl2:create_buf_cleanup", "if (glBuf) safeCall(() => gl.deleteBuffer(glBuf));", "function execCreateOp(op, r) {"),
    gl2_create_tex_cleanup: assertHit(gl2Cov, gl2Src, "gl2:create_tex_cleanup", "if (glTex) safeCall(() => gl.deleteTexture(glTex));", "function execCreateOp(op, r) {"),
    gl2_create_sampler_cleanup: assertHit(gl2Cov, gl2Src, "gl2:create_sampler_cleanup", "if (glSampler) safeCall(() => gl.deleteSampler(glSampler));", "function execCreateOp(op, r) {"),
    gl2_copy_buf_lost_abort: assertHit(gl2Cov, gl2Src, "gl2:copy_buf_lost_abort", 'throw new Error("WebGL2 context lost");', "function execCopyTexToBufReplay(op) {"),
    gl2_submit_post_flush_lost: assertHit(gl2Cov, gl2Src, "gl2:submit_post_flush_lost", 'throw new Error("WebGL2 context lost");', "function execSubmit(cmd, seq) {"),
    gl2_write_direct_post_lost: assertHit(gl2Cov, gl2Src, "gl2:write_direct_post_lost", 'if (errMsg === "" && !ensureGLAliveOrMarkLost()) {\n          throw new Error("WebGL2 context lost");', "writeDirect(kind, handle, offsetOrMip, dataPtr, dataLen, metaPtr, metaLen) {", 'throw new Error("WebGL2 context lost");'),
    gl2_push_scope_post_drain_lost: assertHit(gl2Cov, gl2Src, "gl2:push_scope_post_drain_lost", 'if (!ensureGLAliveOrMarkLost()) throw new Error("WebGL2 context lost");', "pushErrorScope(filter) {", 'throw new Error("WebGL2 context lost");'),
    gl2_open_post_drain_lost: assertHit(gl2Cov, gl2Src, "gl2:open_post_drain_lost", 'settle(false, { stage: "device", noAdapter: false, message: "WebGL2 context lost during open" });\n      return;', "function execOpen(reqID, cb) {"),
    gl2_open_post_flush_live_guard: assertHit(gl2Cov, gl2Src, "gl2:open_post_flush_live_guard", "flushPendingEvents(gen);\n      if (!isLive(gen)) return;", "function execOpen(reqID, cb) {", "if (!isLive(gen)) return;"),
    gl2_map_read_usage_guard: assertHit(gl2Cov, gl2Src, "gl2:map_read_usage_guard", "if (host.state !== \"Live\" || (host.usage & BUFFER_USAGE_MAP_READ) === 0) {\n          settle(null, `buffer ${bufHandle} is not readable`);", "mapRead(reqID, bufHandle, offset, size) {", "settle(null, `buffer ${bufHandle} is not readable`);"),
    gl2_load_op_guard: assertHit(gl2Cov, gl2Src, "gl2:load_op_guard", "throw new Error(`unsupported loadOp code: ${loadOp}`);", "function execQueueOrPassOp(op, r, stagingPtr, stagingLen) {"),
    gl2_store_op_guard: assertHit(gl2Cov, gl2Src, "gl2:store_op_guard", "throw new Error(`unsupported storeOp code: ${storeOp}`);", "function execQueueOrPassOp(op, r, stagingPtr, stagingLen) {"),
    gl2_scissor_default: assertHit(gl2Cov, gl2Src, "gl2:scissor_default", 'const glY = target.kind === "default" ? target.height - (y + h) : y;', "function applyScissorForTarget(target, x, y, w, h) {"),
    gl2_blit_off_def: assertHit(gl2Cov, gl2Src, "gl2:blit_off_def", "return [sx, sy, sx + w, sy + h, dx, dstH - dy, dx + w, dstH - (dy + h)];", "function computeBlitCoords(srcKind, srcH, sx, sy, dstKind, dstH, dx, dy, w, h) {"),
    gl2_blit_def_off: assertHit(gl2Cov, gl2Src, "gl2:blit_def_off", "return [sx, srcH - (sy + h), sx + w, srcH - sy, dx, dy + h, dx + w, dy];", "function computeBlitCoords(srcKind, srcH, sx, sy, dstKind, dstH, dx, dy, w, h) {"),
    gl2_bgra_swap: assertHit(gl2Cov, gl2Src, "gl2:bgra_swap", "dst[d] = src[s + 2];", "function copyPixelsBGRA8Swap(src, srcOff, dst, dstOff, pixelCount) {"),
    gl2_readback_r8: assertHit(gl2Cov, gl2Src, "gl2:readback_r8", "dst.cpuData[dstOff + x] = scratch[srcOff + x * 4];", "function execCopyTexToBufReplay(op) {"),
    gl2_readback_sync_gl: assertHit(gl2Cov, gl2Src, "gl2:readback_sync_gl", "gl.bufferSubData(dst.glTarget, op.lOff, dst.cpuData.subarray(op.lOff, op.lOff + totalBytes));", "function execCopyTexToBufReplay(op) {"),
    gl2_scratch_ubo: assertHit(gl2Cov, gl2Src, "gl2:scratch_ubo", "const scratch = ensureScratchUBO(block.bindingPoint, effSize);", "function bindDrawResources(pipe, bindGroups, vertexBuf, firstInstance) {"),
    gl2_compile_cleanup: assertHit(gl2Cov, gl2Src, "gl2:compile_cleanup", "safeCall(() => { if (vs) gl.deleteShader(vs); });", "function compileAndLinkProgram(gl, meta) {"),
  };
  console.log("V8_ASSERT_HIT_PASS", JSON.stringify(hitCounts));
  console.log("ALL NODE GPU/WEBGL2 EXECUTOR TESTS & V8 COVERAGE SELF-CHECKS PASSED");
}

main().catch((err) => {
  console.error(err);
  process.exit(1);
});
