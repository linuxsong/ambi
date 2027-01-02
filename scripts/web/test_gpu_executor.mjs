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
    scissorEnableCalls: [],
    colorMaskCalls: [],
    blendFuncCalls: [],
    viewportCalls: [],
    clearColorCalls: [],
    pixelStoreCalls: [],
    getErrorCalls: 0,
    currentProgram: null,
    useProgramCalls: [],
    createShaderCalls: 0,
    compileShaderCalls: 0,
    linkProgramCalls: 0,
    getShaderParamCalls: 0,
    compileStatusCalls: 0,
    getProgramParamCalls: 0,
    linkStatusCalls: 0,
    completionStatusCalls: 0,
    texSubImageCalls: 0,
    texSubImageLog: [],
    texStorageLog: [],
    drawCalls: 0,
    activeTextureCalls: 0,
    activeTextureLog: [],
    bindTextureCalls: 0,
    bindTextureLog: [],
    bindSamplerCalls: [],
    bindFramebufferCalls: 0,
    bindBufferCalls: 0,
    bindRangeCalls: [],
    attribPtrCalls: 0,
    attribDivisorCalls: 0,
    enableAttribCalls: 0,
    disableAttribCalls: 0,
    uniform1iCalls: 0,
    uniform2fCalls: 0,
    staticPassCalls: 0,
    unbindTexUnits: 0,
    preventedDefault: 0,
    finishCalls: 0,
    flushCalls: 0,
    opLog: [],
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
  let unpackRowLength = 0;
  let unpackSkipPixels = 0;
  let unpackSkipRows = 0;
  let unpackFlipY = false;
  let externalError = 0;
  let lost = Boolean(opts.initiallyLost);
  let loseOnExternalUpload = false;
  let loseOnBufferSubData = Boolean(opts.loseOnBufferSubData);
  let loseOnTexSubImage = Boolean(opts.loseOnTexSubImage);
  let loseAfterReadPixels = Boolean(opts.loseAfterReadPixels);
  let loseOnFlush = Boolean(opts.loseOnFlush);
  let loseOnFinish = Boolean(opts.loseOnFinish);
  let failCompile = Boolean(opts.failCompile);
  let failCompileVertex = Boolean(opts.failCompileVertex);
  let failCompileFragment = Boolean(opts.failCompileFragment);
  let failLink = Boolean(opts.failLink);
  let allComplete = opts.initialComplete !== undefined ? Boolean(opts.initialComplete) : true;
  const programComplete = new Map();
  const programFail = new Map();
  const throwOnceMap = new Map();
  const errQueue = (opts.errorQueue || []).slice();
  const listeners = new Map();
  let curArrayBuf = null;
  let curUniformBuf = null;
  let curActiveUnit = 0;
  const unitTex = [null, null, null, null];
  let boundFB = null;
  let readFB = null;
  let drawFB = null;
  const fboTex = new Map();
  const shaderStages = new WeakMap();
  const programOrder = [];
  const COMPLETION_STATUS_KHR = 0x91b1;

  function maybeThrowOnce(name) {
    if (!throwOnceMap.has(name)) return;
    const entry = throwOnceMap.get(name);
    if (entry.remaining <= 1) throwOnceMap.delete(name);
    else entry.remaining -= 1;
    throw new Error(entry.msg);
  }

  function currentTex() {
    return unitTex[curActiveUnit] || null;
  }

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
    RGBA16F: 0x881d,
    UNSIGNED_BYTE: 0x1401,
    FLOAT: 0x1406,
    HALF_FLOAT: 0x140b,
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
    UNPACK_ROW_LENGTH: 0x0cf2,
    UNPACK_SKIP_PIXELS: 0x0cf4,
    UNPACK_SKIP_ROWS: 0x0cf3,
    UNPACK_FLIP_Y_WEBGL: 0x9240,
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
    getExtension(n) {
      if (n === "WEBGL_debug_renderer_info") {
        return { UNMASKED_RENDERER_WEBGL: 0x9246, UNMASKED_VENDOR_WEBGL: 0x9245 };
      }
      if (n === "KHR_parallel_shader_compile") {
        if (opts.getExtensionThrowsForParallel) throw new Error("ext boom");
        return opts.parallelCompile ? { COMPLETION_STATUS_KHR } : null;
      }
      if (n === "EXT_color_buffer_float" || n === "EXT_color_buffer_half_float") {
        if (opts.getExtensionThrowsForFloat16) throw new Error("float16 ext boom");
        if (n === "EXT_color_buffer_float" && opts.float16Extension === "float") return {};
        if (n === "EXT_color_buffer_half_float" && opts.float16Extension === "half") return {};
      }
      return null;
    },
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
      maybeThrowOnce("bindBuffer");
      stats.bindBufferCalls += 1;
      if (t === gl.ARRAY_BUFFER) curArrayBuf = b;
      if (t === gl.UNIFORM_BUFFER) curUniformBuf = b;
    },
    bufferData(t, size) {
      maybeThrowOnce("bufferData");
      if (opts.bufferDataThrows) {
        throw new Error("bufferData boom");
      }
      const b = t === gl.ARRAY_BUFFER ? curArrayBuf : curUniformBuf;
      if (b) b.data = new Uint8Array(size);
    },
    bufferSubData(t, off, data) {
      stats.bufferSubData += 1;
      const bytes = data instanceof Uint8Array ? data : new Uint8Array(data.buffer, data.byteOffset, data.byteLength);
      const entry = { t, off, len: data.byteLength };
      if (opts.captureBufferSubData) entry.data = Uint8Array.from(bytes);
      stats.bufferSubDataLog.push(entry);
      const b = t === gl.ARRAY_BUFFER ? curArrayBuf : curUniformBuf;
      if (b && b.data.byteLength >= off + data.byteLength) {
        b.data.set(bytes, off);
      }
      if (loseOnBufferSubData) {
        loseOnBufferSubData = false;
        lost = true;
      }
    },
    bindBufferRange(t, bp, b, off, size) {
      maybeThrowOnce("bindBufferRange");
      stats.bindRangeCalls.push({ t, bp, id: b.id, off, size });
      curUniformBuf = b;
    },
    deleteBuffer(o) { stats.deletedBuffers += 1; live.buffers.delete(o); },
    createTexture() {
      const o = { id: nextID++, w: 0, h: 0, fmt: 0, pixels: null };
      live.textures.add(o);
      return o;
    },
    bindTexture(t, tx) {
      maybeThrowOnce("bindTexture");
      stats.bindTextureCalls += 1;
      stats.bindTextureLog.push({ unit: curActiveUnit, id: tx ? tx.id : null });
      if (tx === null) stats.unbindTexUnits += 1;
      unitTex[curActiveUnit] = tx;
    },
    texStorage2D(t, levels, ifmt, w, h) {
      if (opts.texStorageThrows) throw new Error("texStorage boom");
      const tx = currentTex();
      stats.texStorageLog.push({ unit: curActiveUnit, id: tx ? tx.id : null });
      tx.w = w; tx.h = h; tx.fmt = ifmt;
      tx.pixels = new Uint8Array(w * h * (ifmt === gl.RGBA16F ? 8 : 4));
    },
    texParameteri() {},
    pixelStorei(p, v) {
      if (p === gl.UNPACK_ALIGNMENT) maybeThrowOnce("pixelStoreUnpack");
      if (p === gl.UNPACK_ROW_LENGTH) {
        maybeThrowOnce("pixelStoreUnpackRowLength");
        unpackRowLength = v;
      }
      if (p === gl.UNPACK_SKIP_PIXELS) {
        maybeThrowOnce("pixelStoreUnpackSkipPixels");
        unpackSkipPixels = v;
      }
      if (p === gl.UNPACK_SKIP_ROWS) {
        maybeThrowOnce("pixelStoreUnpackSkipRows");
        unpackSkipRows = v;
      }
      if (p === gl.UNPACK_FLIP_Y_WEBGL) {
        maybeThrowOnce("pixelStoreUnpackFlipY");
        unpackFlipY = v;
      }
      if (p === gl.PACK_ALIGNMENT) maybeThrowOnce("pixelStorePack");
      stats.pixelStoreCalls.push([p, v]);
    },
    texSubImage2D(...args) {
      stats.texSubImageCalls += 1;
      const tx = currentTex();
      if (args.length === 7) {
        maybeThrowOnce("texSubImageExternal");
        const [t, lvl, ox, oy, fmt, type, src] = args;
        stats.texSubImageLog.push({
          unit: curActiveUnit, id: tx ? tx.id : null, external: true, argc: 7,
          t, lvl, ox, oy, fmt, type, src, unpackRowLength, unpackSkipPixels, unpackSkipRows, unpackFlipY,
        });
        if (externalError !== 0) {
          errQueue.push(externalError);
          externalError = 0;
        }
        if (loseOnExternalUpload) { lost = true; loseOnExternalUpload = false; }
        return;
      }
      const [t, lvl, ox, oy, w, h, fmt, type, src] = args;
      const entry = { unit: curActiveUnit, id: tx ? tx.id : null, unpackRowLength, type };
      if (src instanceof Uint8Array || src instanceof Float32Array || src instanceof Uint16Array) {
        Object.assign(entry, {
          buffer: src.buffer, byteOffset: src.byteOffset, byteLen: src.byteLength, arrayType: src.constructor.name,
        });
      } else {
        maybeThrowOnce("texSubImageExternal");
        Object.assign(entry, {
          external: true, argc: 9, t, lvl, ox, oy, w, h, fmt, src,
          unpackSkipPixels, unpackSkipRows, unpackFlipY,
        });
        stats.texSubImageLog.push(entry);
        if (externalError !== 0) {
          errQueue.push(externalError);
          externalError = 0;
        }
        if (loseOnExternalUpload) { lost = true; loseOnExternalUpload = false; }
        return;
      }
      stats.texSubImageLog.push(entry);
      const u8 = src instanceof Uint8Array ? src : new Uint8Array(src.buffer, src.byteOffset, src.byteLength);
      const isRGBA16Float = tx.fmt === gl.RGBA16F && type === gl.HALF_FLOAT;
      const bpp = fmt === gl.RED ? 1 : (isRGBA16Float ? 8 : (type === gl.FLOAT ? 16 : 4));
      const dstBPP = tx.fmt === gl.RGBA16F ? 8 : 4;
      const rowStride = unpackRowLength > 0 ? unpackRowLength * bpp : w * bpp;
      for (let r = 0; r < h; r += 1) {
        for (let c = 0; c < w; c += 1) {
          const d = ((oy + r) * tx.w + (ox + c)) * dstBPP;
          const s = r * rowStride + c * bpp;
          if (isRGBA16Float) {
            for (let b = 0; b < 8; b += 1) tx.pixels[d + b] = u8[s + b];
          } else {
            tx.pixels[d] = u8[s];
            tx.pixels[d + 1] = bpp >= 4 ? u8[s + 1] : 0;
            tx.pixels[d + 2] = bpp >= 4 ? u8[s + 2] : 0;
            tx.pixels[d + 3] = bpp >= 4 ? u8[s + 3] : 255;
          }
        }
      }
      if (opts.captureTexturePixels) entry.pixels = Uint8Array.from(tx.pixels);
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
    bindSampler(unit, s) {
      maybeThrowOnce("bindSampler");
      stats.bindSamplerCalls.push({ unit, s });
    },
    deleteSampler(o) { stats.deletedSamplers += 1; live.samplers.delete(o); },
    activeTexture(t) {
      const u = t - gl.TEXTURE0;
      if (u === 0) maybeThrowOnce("activeTexture0");
      maybeThrowOnce("activeTexture");
      stats.activeTextureCalls += 1;
      stats.activeTextureLog.push(u);
      curActiveUnit = u;
    },
    createFramebuffer() {
      const o = { id: nextID++ };
      live.fbos.add(o);
      return o;
    },
    bindFramebuffer(t, fb) {
      if (t === gl.FRAMEBUFFER) maybeThrowOnce("bindFramebuffer");
      if (t === gl.READ_FRAMEBUFFER) maybeThrowOnce("bindReadFramebuffer");
      if (t === gl.DRAW_FRAMEBUFFER) maybeThrowOnce("bindDrawFramebuffer");
      stats.bindFramebufferCalls += 1;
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
      stats.readPixelsCalls.push({ sx, sy, w, h, defaultFB: readFB === null, type });
      if (type === gl.FLOAT && opts.floatPixels) {
        dst.set(opts.floatPixels.subarray(0, dst.length));
        return;
      }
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
    viewport(...args) {
      maybeThrowOnce("viewport");
      stats.viewportCalls.push(args);
    },
    scissor(x, y, w, h) {
      maybeThrowOnce("scissor");
      stats.scissorCalls.push([x, y, w, h]);
    },
    enable(cap) {
      if (cap === gl.SCISSOR_TEST) {
        maybeThrowOnce("scissorEnable");
        stats.scissorEnableCalls.push(true);
      } else {
        maybeThrowOnce("staticPass");
        stats.staticPassCalls += 1;
      }
    },
    disable(cap) {
      if (cap === gl.SCISSOR_TEST) {
        maybeThrowOnce("scissorDisable");
        stats.scissorEnableCalls.push(false);
      } else {
        maybeThrowOnce("staticPass");
        stats.staticPassCalls += 1;
      }
    },
    colorMask(...args) {
      maybeThrowOnce("colorMask");
      stats.colorMaskCalls.push(args);
    },
    blendEquationSeparate() {
      maybeThrowOnce("staticPass");
      stats.staticPassCalls += 1;
    },
    blendFuncSeparate(...args) {
      maybeThrowOnce("blendFunc");
      stats.blendFuncCalls.push(args);
    },
    clearColor(...args) {
      maybeThrowOnce("clearColor");
      stats.clearColorCalls.push(args);
    },
    clear() {},
    createShader(stage) {
      stats.createShaderCalls += 1;
      if (opts.loseOnCreateShader) lost = true;
      if (opts.returnNullCreateShader) return null;
      if (opts.throwOnSecondCreateShader && stats.createShaderCalls === 2) {
        throw new Error("createShader2 boom");
      }
      const o = { id: nextID++, stage };
      shaderStages.set(o, stage);
      live.shaders.add(o);
      return o;
    },
    shaderSource() {},
    compileShader() { stats.compileShaderCalls += 1; },
    getShaderParameter(sh, pname) {
      stats.getShaderParamCalls += 1;
      if (pname === gl.COMPILE_STATUS) stats.compileStatusCalls += 1;
      stats.opLog.push("getShaderParameter");
      if (opts.loseOnCompileStatus) {
        lost = true;
        return false;
      }
      const stage = shaderStages.get(sh);
      if (failCompile) return false;
      if (failCompileVertex && stage === gl.VERTEX_SHADER) return false;
      if (failCompileFragment && stage === gl.FRAGMENT_SHADER) return false;
      return Boolean(sh);
    },
    getShaderInfoLog(sh) {
      if (opts.emptyInfoLog) return "";
      const stage = shaderStages.get(sh);
      if (failCompile || (failCompileVertex && stage === gl.VERTEX_SHADER) || (failCompileFragment && stage === gl.FRAGMENT_SHADER)) {
        return "compile boom";
      }
      return "";
    },
    deleteShader(o) { stats.deletedShaders += 1; live.shaders.delete(o); },
    createProgram() {
      if (opts.loseOnCreateProgram) lost = true;
      if (opts.returnNullCreateProgram) return null;
      const o = { id: nextID++ };
      live.programs.add(o);
      programOrder.push(o);
      return o;
    },
    attachShader() {},
    linkProgram() { stats.linkProgramCalls += 1; },
    getProgramParameter(p, pname) {
      stats.getProgramParamCalls += 1;
      if (pname === COMPLETION_STATUS_KHR) {
        maybeThrowOnce("completionStatus");
        stats.completionStatusCalls += 1;
        stats.opLog.push("completionStatus");
        return programComplete.has(p) ? programComplete.get(p) : allComplete;
      }
      if (pname === gl.LINK_STATUS) {
        maybeThrowOnce("linkStatus");
        stats.linkStatusCalls += 1;
        stats.opLog.push("linkStatus");
        if (opts.loseOnLinkStatus) {
          lost = true;
          return false;
        }
        if (programFail.has(p)) return !programFail.get(p);
        return !(failLink || failCompile || failCompileVertex || failCompileFragment);
      }
      return true;
    },
    getProgramInfoLog: () => (opts.emptyInfoLog ? "" : (failLink ? "link boom" : "")),
    deleteProgram(o) { stats.deletedPrograms += 1; live.programs.delete(o); },
    getUniformBlockIndex() {
      if (opts.loseOnGetUniformBlockIndex) {
        lost = true;
        return gl.INVALID_INDEX;
      }
      if (opts.returnInvalidBlockIndex) return gl.INVALID_INDEX;
      return 0;
    },
    uniformBlockBinding() {},
    useProgram(p) {
      maybeThrowOnce("useProgram");
      stats.currentProgram = p;
      stats.useProgramCalls.push(p ? p.id : null);
    },
    getUniformLocation() {
      if (opts.loseOnGetUniformLocation) {
        lost = true;
        return null;
      }
      if (opts.returnNullUniformLocation) return null;
      return { id: nextID++ };
    },
    uniform1i() {
      stats.uniform1iCalls += 1;
      if (opts.throwOnUniform1i) throw new Error("uniform1i boom");
    },
    uniform2f() { stats.uniform2fCalls += 1; },
    vertexAttribPointer() {
      maybeThrowOnce("vertexAttribPointer");
      stats.attribPtrCalls += 1;
    },
    vertexAttribDivisor() {
      maybeThrowOnce("vertexAttribDivisor");
      stats.attribDivisorCalls += 1;
    },
    enableVertexAttribArray() {
      maybeThrowOnce("enableAttrib");
      stats.enableAttribCalls += 1;
    },
    disableVertexAttribArray() {
      maybeThrowOnce("disableAttrib");
      stats.disableAttribCalls += 1;
    },
    drawArraysInstanced() { stats.drawCalls += 1; },
    flush() {
      stats.flushCalls += 1;
      stats.opLog.push("flush");
      if (loseOnFlush) {
        loseOnFlush = false;
        lost = true;
      }
    },
    finish() {
      stats.finishCalls += 1;
      stats.opLog.push("finish");
      if (loseOnFinish) {
        loseOnFinish = false;
        lost = true;
      }
    },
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
    programOrder,
    setLost(v) { lost = Boolean(v); },
    setLoseOnBufferSubData(v) { loseOnBufferSubData = Boolean(v); },
    setLoseOnTexSubImage(v) { loseOnTexSubImage = Boolean(v); },
    setLoseAfterReadPixels(v) { loseAfterReadPixels = Boolean(v); },
    setLoseOnFlush(v) { loseOnFlush = Boolean(v); },
    setLoseOnFinish(v) { loseOnFinish = Boolean(v); },
    setFailCompile(v) { failCompile = Boolean(v); },
    setFailCompileVertex(v) { failCompileVertex = Boolean(v); },
    setFailCompileFragment(v) { failCompileFragment = Boolean(v); },
    setFailLink(v) { failLink = Boolean(v); },
    setAllComplete(v) { allComplete = Boolean(v); },
    setProgramComplete(prog, v) { programComplete.set(prog, Boolean(v)); },
    setProgramFail(prog, v) { programFail.set(prog, Boolean(v)); },
    throwOnce(name, msg = `${name} boom`, count = 1) { throwOnceMap.set(name, { msg, remaining: count }); },
    getActiveUnit: () => curActiveUnit,
    getUnpackState: () => ({ unpackRowLength, unpackSkipPixels, unpackSkipRows, unpackFlipY }),
    setExternalError(code) { externalError = code; },
    loseOnNextExternalUpload() { loseOnExternalUpload = true; },
    findTexture: (id) => Array.from(live.textures).find((tx) => tx.id === id),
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
  writeU64(syncArgDV, 16, 0x10); syncArgDV.setUint32(24, 32, true); syncArgDV.setUint32(28, 16, true); syncArgDV.setUint32(32, 0, true);
  assert.equal(exec.syncCall(3, syncArgOff, 36, syncOutOff, 64), 0); // configure 32x16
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

  // C. Two-phase shader failure, link failure, and uniform1i throw cleanup (verified at finalize).
  const writeCreateAndDrawBad = (cmdW, targetBuf = 10, targetTex = 11) => {
    cmdW.reset();
    cmdW.u8(1); cmdW.u64(targetBuf); cmdW.u64(96); cmdW.u64(0x28); cmdW.str("vbo");
    cmdW.u8(2); cmdW.u64(targetTex); cmdW.u32(2); cmdW.u64(0x17); cmdW.u32(4); cmdW.u32(4); cmdW.u32(1); cmdW.str("rt");
    cmdW.u8(3); cmdW.u64(12); cmdW.u64(targetTex);
    cmdW.u8(10); cmdW.u64(13);
    cmdW.u8(26); cmdW.u64(14); cmdW.u64(13); cmdW.u64(12); cmdW.u8(0); cmdW.u8(0); cmdW.f64(0); cmdW.f64(0); cmdW.f64(0); cmdW.f64(1); cmdW.str("bp");
    cmdW.u8(27); cmdW.u64(14); cmdW.u64(2);
    cmdW.u8(29); cmdW.u64(14); cmdW.u32(0); cmdW.u64(targetBuf); cmdW.u64(0); cmdW.u64(-1);
    cmdW.u8(31); cmdW.u64(14); cmdW.u32(6); cmdW.u32(1); cmdW.u32(0); cmdW.u32(0);
    cmdW.u8(32); cmdW.u64(14);
    cmdW.u8(33); cmdW.u64(15); cmdW.u64(13);
    cmdW.u8(34); cmdW.u64(15); cmdW.u64(1);
  };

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
  assert.equal(lExec.flush(0, cmd.len, stagingOff, 0), "");
  assert.equal(badLink.stats.getShaderParamCalls, 0);
  assert.equal(badLink.stats.getProgramParamCalls, 0);
  writeCreateAndDrawBad(cmd);
  assert.match(lExec.flush(0, cmd.len, stagingOff, 0), /vertex shader compile failed/);
  assert.equal(badLink.stats.deletedShaders, 2);
  assert.equal(badLink.stats.currentProgram, null);
  assert.equal(badLink.liveCounts().programs, 0);
  assert.equal(badLink.liveCounts().shaders, 0);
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
  cmd.reset();
  cmd.u8(5); cmd.u64(1); cmd.str("ok"); cmd.str(shaderCode);
  cmd.u8(9); cmd.u64(2); cmd.u64(0); cmd.u64(1); cmd.u32(2); cmd.u8(1); cmd.u64(15); cmd.u64(96); cmd.u32(6);
  cmd.str("q"); cmd.str("vs_quad"); cmd.str("fs_quad");
  for (let i = 0; i < 6; i += 1) { cmd.u64(i * 16); cmd.u32(i); }
  assert.equal(lkExec.flush(0, cmd.len, stagingOff, 0), "");
  writeCreateAndDrawBad(cmd);
  assert.match(lkExec.flush(0, cmd.len, stagingOff, 0), /link failed/);
  assert.equal(linkBoom.stats.deletedPrograms, 1);
  assert.equal(linkBoom.stats.currentProgram, null);
  lkExec.dispose();
  assertAllGLObjectsFreed(linkBoom, "failLink");

  // finalizeProgram clears currentProgram when uniform1i throws after setProgram(prog),
  // and beginProgramCompileAndLink releases vs when the second createShader throws.
  const uniThrow = makeMockGL2({ throwOnUniform1i: true });
  const uExec = gl2ExecMod.createWebGL2Executor({
    canvases: new Map([[1, uniThrow.canvas]]),
    getWasmMemory: () => mem,
    shaders: shadersMod,
  });
  uExec.open(1, makeFakeCB().cb);
  await flushMicrotasks();
  cmd.reset();
  cmd.u8(5); cmd.u64(1); cmd.str("ok"); cmd.str(shaderCode);
  cmd.u8(9); cmd.u64(2); cmd.u64(0); cmd.u64(1); cmd.u32(2); cmd.u8(1); cmd.u64(15); cmd.u64(96); cmd.u32(6);
  cmd.str("q"); cmd.str("vs_quad"); cmd.str("fs_quad");
  for (let i = 0; i < 6; i += 1) { cmd.u64(i * 16); cmd.u32(i); }
  assert.equal(uExec.flush(0, cmd.len, stagingOff, 0), "");
  writeCreateAndDrawBad(cmd);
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
  cmd.reset();
  cmd.u8(5); cmd.u64(1); cmd.str("ok"); cmd.str(shaderCode);
  cmd.u8(9); cmd.u64(2); cmd.u64(0); cmd.u64(1); cmd.u32(2); cmd.u8(1); cmd.u64(15); cmd.u64(96); cmd.u32(6);
  cmd.str("q"); cmd.str("vs_quad"); cmd.str("fs_quad");
  for (let i = 0; i < 6; i += 1) { cmd.u64(i * 16); cmd.u32(i); }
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
  writeU64(syncArgDV, 16, 0x10); syncArgDV.setUint32(24, 16, true); syncArgDV.setUint32(28, 16, true); syncArgDV.setUint32(32, 0, true);
  assert.equal(sExec.syncCall(3, syncArgOff, 36, syncOutOff, 64), 0);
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

function encodeCreatePipeline(cmd, h, layoutH, modH, srcFactor, meta, format = 2) {
  const stride = meta.vertexAttribs[0].stride;
  cmd.u8(9);
  cmd.u64(h); cmd.u64(layoutH); cmd.u64(modH);
  cmd.u32(format); cmd.u8(srcFactor); cmd.u64(15); cmd.u64(stride); cmd.u32(meta.vertexAttribs.length);
  cmd.str(meta.key); cmd.str(meta.vertexEntry); cmd.str(meta.fragmentEntry);
  for (const attr of meta.vertexAttribs) {
    cmd.u64(attr.offset); cmd.u32(attr.location);
  }
}

async function testAsyncParallelCompileAndErrorRouting(gl2ExecMod, shadersMod) {
  const mem = { buffer: new ArrayBuffer(131072) };
  const cmd = makeCmdWriter(mem);
  const stagingOff = 65536;
  const wgslSrc = fs.readFileSync(path.join(REPO_ROOT, "internal/gpu/pipeline.go"), "utf8");
  const startTok = "const shaderSource = `";
  const sIdx = wgslSrc.indexOf(startTok) + startTok.length;
  const shaderCode = wgslSrc.slice(sIdx, wgslSrc.indexOf("`", sIdx));
  const keys = Object.keys(shadersMod.PROGRAMS);
  assert.equal(keys.length, 7);

  // 1. All 7 pipelines emit concurrently with 0 sync queries, then finalize with 7 LINK_STATUS and 0 COMPILE_STATUS.
  {
    const m = makeMockGL2({ parallelCompile: true, initialComplete: false });
    const fb = makeFakeCB();
    const e = gl2ExecMod.createWebGL2Executor({
      canvases: new Map([[1, m.canvas]]),
      getWasmMemory: () => mem,
      shaders: shadersMod,
    });
    e.open(1, fb.cb);
    await flushMicrotasks();
    cmd.reset();
    cmd.u8(5); cmd.u64(1); cmd.str("wgsl"); cmd.str(shaderCode);
    for (let i = 0; i < keys.length; i += 1) {
      encodeCreatePipeline(cmd, 10 + i, 0, 1, 1, shadersMod.PROGRAMS[keys[i]]);
    }
    // Duplicate key reuses the Linking programHost without recompiling.
    encodeCreatePipeline(cmd, 99, 0, 1, 1, shadersMod.PROGRAMS[keys[0]]);
    assert.equal(e.flush(0, cmd.len, stagingOff, 0), "");
    assert.equal(m.stats.compileShaderCalls, 14);
    assert.equal(m.stats.linkProgramCalls, 7);
    assert.equal(m.stats.getShaderParamCalls, 0);
    assert.equal(m.stats.getProgramParamCalls, 0);
    assert.equal(m.liveCounts().shaders, 14);
    assert.equal(m.liveCounts().programs, 7);

    // Submit empty command buffer while programs are still incomplete: poll sees false and does not finalize.
    cmd.reset();
    cmd.u8(10); cmd.u64(50);
    cmd.u8(33); cmd.u64(51); cmd.u64(50);
    cmd.u8(34); cmd.u64(51); cmd.u64(1);
    assert.equal(e.flush(0, cmd.len, stagingOff, 0), "");
    assert.equal(m.stats.linkStatusCalls, 0);
    assert.ok(m.stats.completionStatusCalls >= 7);

    // waitIdle must execute gl.finish() before finalizing pending programs.
    m.stats.opLog.length = 0;
    m.setAllComplete(true);
    e.waitIdle(7);
    await flushMicrotasks();
    assert.equal(fb.events.async.find((x) => x.id === 7).ok, true);
    assert.equal(m.stats.opLog[0], "finish");
    assert.equal(m.stats.linkStatusCalls, 7);
    assert.equal(m.stats.compileStatusCalls, 0);
    assert.equal(m.liveCounts().shaders, 0);
    assert.equal(m.liveCounts().programs, 7);
    e.dispose();
    assertAllGLObjectsFreed(m, "parallel_7_pipelines");
  }

  // 2. Unscoped poll discovers failure -> emits device:1 once; Release/WaitIdle/PushErrorScope do not duplicate,
  //    and subsequent draw still throws synchronously.
  {
    const m = makeMockGL2({ parallelCompile: true, initialComplete: true, failLink: true });
    const fb = makeFakeCB();
    const e = gl2ExecMod.createWebGL2Executor({
      canvases: new Map([[1, m.canvas]]),
      getWasmMemory: () => mem,
      shaders: shadersMod,
    });
    e.open(1, fb.cb);
    await flushMicrotasks();
    cmd.reset();
    cmd.u8(5); cmd.u64(1); cmd.str("wgsl"); cmd.str(shaderCode);
    encodeCreatePipeline(cmd, 10, 0, 1, 1, shadersMod.PROGRAMS["vs_quad:fs_quad"]);
    cmd.u8(1); cmd.u64(2); cmd.u64(96); cmd.u64(0x28); cmd.str("vbo");
    cmd.u8(2); cmd.u64(3); cmd.u32(2); cmd.u64(0x17); cmd.u32(4); cmd.u32(4); cmd.u32(1); cmd.str("rt");
    cmd.u8(3); cmd.u64(4); cmd.u64(3);
    assert.equal(e.flush(0, cmd.len, stagingOff, 0), "");

    // Empty submit triggers poll -> finalize -> handleProgramFailure("poll") -> 1 device:1.
    cmd.reset();
    cmd.u8(10); cmd.u64(20);
    cmd.u8(33); cmd.u64(21); cmd.u64(20);
    cmd.u8(34); cmd.u64(21); cmd.u64(1);
    assert.equal(e.flush(0, cmd.len, stagingOff, 0), "");
    assert.equal(fb.events.device.filter((d) => d.kind === 1).length, 1);
    assert.equal(m.liveCounts().programs, 0);
    assert.equal(m.liveCounts().shaders, 0);

    // WaitIdle and PushErrorScope do not double-report.
    e.waitIdle(2);
    await flushMicrotasks();
    assert.equal(fb.events.async.find((x) => x.id === 2).ok, true);
    assert.equal(e.pushErrorScope("validation"), "");
    e.popErrorScope(3);
    await flushMicrotasks();
    assert.equal(fb.events.async.find((x) => x.id === 3).ok, true);
    assert.equal(fb.events.device.filter((d) => d.kind === 1).length, 1);

    // Drawing the already-failed pipeline without a scope still throws synchronously.
    cmd.reset();
    cmd.u8(10); cmd.u64(30);
    cmd.u8(26); cmd.u64(31); cmd.u64(30); cmd.u64(4); cmd.u8(0); cmd.u8(0); cmd.f64(0); cmd.f64(0); cmd.f64(0); cmd.f64(1); cmd.str("p");
    cmd.u8(27); cmd.u64(31); cmd.u64(10);
    cmd.u8(29); cmd.u64(31); cmd.u32(0); cmd.u64(2); cmd.u64(0); cmd.u64(-1);
    cmd.u8(31); cmd.u64(31); cmd.u32(6); cmd.u32(1); cmd.u32(0); cmd.u32(0);
    cmd.u8(32); cmd.u64(31);
    cmd.u8(33); cmd.u64(32); cmd.u64(30);
    cmd.u8(34); cmd.u64(32); cmd.u64(2);
    assert.match(e.flush(0, cmd.len, stagingOff, 0), /link failed/);

    // Release already-failed pipeline does not duplicate device:1.
    cmd.reset();
    cmd.u8(19); cmd.u64(10);
    assert.equal(e.flush(0, cmd.len, stagingOff, 0), "");
    assert.equal(fb.events.device.filter((d) => d.kind === 1).length, 1);
    e.dispose();
    assertAllGLObjectsFreed(m, "poll_fail_once");
  }

  // 3. Active validation ErrorScope captures compile/link failure across draw & repeat draw & second scope;
  //    flush() returns "" and skips drawArraysInstanced without poisoning device.
  {
    const m = makeMockGL2({ parallelCompile: true, initialComplete: true, failLink: true });
    const fb = makeFakeCB();
    const e = gl2ExecMod.createWebGL2Executor({
      canvases: new Map([[1, m.canvas]]),
      getWasmMemory: () => mem,
      shaders: shadersMod,
    });
    e.open(1, fb.cb);
    await flushMicrotasks();
    assert.equal(e.pushErrorScope("validation"), "");
    cmd.reset();
    cmd.u8(5); cmd.u64(1); cmd.str("wgsl"); cmd.str(shaderCode);
    encodeCreatePipeline(cmd, 10, 0, 1, 1, shadersMod.PROGRAMS["vs_quad:fs_quad"]);
    cmd.u8(1); cmd.u64(2); cmd.u64(96); cmd.u64(0x28); cmd.str("vbo");
    cmd.u8(2); cmd.u64(3); cmd.u32(2); cmd.u64(0x17); cmd.u32(4); cmd.u32(4); cmd.u32(1); cmd.str("rt");
    cmd.u8(3); cmd.u64(4); cmd.u64(3);
    cmd.u8(10); cmd.u64(20);
    cmd.u8(26); cmd.u64(21); cmd.u64(20); cmd.u64(4); cmd.u8(0); cmd.u8(0); cmd.f64(0); cmd.f64(0); cmd.f64(0); cmd.f64(1); cmd.str("p");
    cmd.u8(27); cmd.u64(21); cmd.u64(10);
    cmd.u8(29); cmd.u64(21); cmd.u32(0); cmd.u64(2); cmd.u64(0); cmd.u64(-1);
    cmd.u8(31); cmd.u64(21); cmd.u32(6); cmd.u32(1); cmd.u32(0); cmd.u32(0);
    cmd.u8(31); cmd.u64(21); cmd.u32(6); cmd.u32(1); cmd.u32(0); cmd.u32(0); // repeated draw with appliedPipe===null
    cmd.u8(32); cmd.u64(21);
    cmd.u8(33); cmd.u64(22); cmd.u64(20);
    cmd.u8(34); cmd.u64(22); cmd.u64(1);
    assert.equal(e.flush(0, cmd.len, stagingOff, 0), "");
    assert.equal(m.stats.drawCalls, 0);
    assert.equal(fb.events.device.length, 0);
    e.popErrorScope(10);
    await flushMicrotasks();
    const s1 = fb.events.async.find((x) => x.id === 10);
    assert.equal(s1.ok, false);
    assert.match(s1.payload, /link failed/);

    // Second independent validation scope re-drawing the same bad pipeline also captures the error.
    assert.equal(e.pushErrorScope("validation"), "");
    cmd.reset();
    cmd.u8(10); cmd.u64(30);
    cmd.u8(26); cmd.u64(31); cmd.u64(30); cmd.u64(4); cmd.u8(0); cmd.u8(0); cmd.f64(0); cmd.f64(0); cmd.f64(0); cmd.f64(1); cmd.str("p2");
    cmd.u8(27); cmd.u64(31); cmd.u64(10);
    cmd.u8(31); cmd.u64(31); cmd.u32(6); cmd.u32(1); cmd.u32(0); cmd.u32(0);
    cmd.u8(32); cmd.u64(31);
    cmd.u8(33); cmd.u64(32); cmd.u64(30);
    cmd.u8(34); cmd.u64(32); cmd.u64(2);
    assert.equal(e.flush(0, cmd.len, stagingOff, 0), "");
    e.popErrorScope(11);
    await flushMicrotasks();
    assert.equal(fb.events.async.find((x) => x.id === 11).ok, false);
    assert.equal(fb.events.device.length, 0);
    e.dispose();
    assertAllGLObjectsFreed(m, "scope_capture_draw");
  }

  // 4. Unmatched OOM scope + pre-batch poll fail + same-batch draw: only 1 device:1, OOM scope stays ok.
  {
    const m = makeMockGL2({ parallelCompile: true, initialComplete: true, failLink: true });
    const fb = makeFakeCB();
    const e = gl2ExecMod.createWebGL2Executor({
      canvases: new Map([[1, m.canvas]]),
      getWasmMemory: () => mem,
      shaders: shadersMod,
    });
    e.open(1, fb.cb);
    await flushMicrotasks();
    assert.equal(e.pushErrorScope("out-of-memory"), "");
    cmd.reset();
    cmd.u8(5); cmd.u64(1); cmd.str("wgsl"); cmd.str(shaderCode);
    encodeCreatePipeline(cmd, 10, 0, 1, 1, shadersMod.PROGRAMS["vs_quad:fs_quad"]);
    cmd.u8(2); cmd.u64(3); cmd.u32(2); cmd.u64(0x17); cmd.u32(4); cmd.u32(4); cmd.u32(1); cmd.str("rt");
    cmd.u8(3); cmd.u64(4); cmd.u64(3);
    cmd.u8(10); cmd.u64(20);
    cmd.u8(26); cmd.u64(21); cmd.u64(20); cmd.u64(4); cmd.u8(0); cmd.u8(0); cmd.f64(0); cmd.f64(0); cmd.f64(0); cmd.f64(1); cmd.str("p");
    cmd.u8(27); cmd.u64(21); cmd.u64(10);
    cmd.u8(31); cmd.u64(21); cmd.u32(6); cmd.u32(1); cmd.u32(0); cmd.u32(0);
    cmd.u8(32); cmd.u64(21);
    cmd.u8(33); cmd.u64(22); cmd.u64(20);
    cmd.u8(34); cmd.u64(22); cmd.u64(1);
    assert.equal(e.flush(0, cmd.len, stagingOff, 0), "");
    assert.equal(fb.events.device.filter((d) => d.kind === 1).length, 1);
    e.popErrorScope(12);
    await flushMicrotasks();
    assert.equal(fb.events.async.find((x) => x.id === 12).ok, true);
    e.dispose();
    assertAllGLObjectsFreed(m, "oom_scope_single_uncaptured");
  }

  // 5. destroyHost unconditionally finalizes Linking pipeline before deleting (with & without scope, with & without ext).
  for (const useExt of [false, true]) {
    for (const withScope of [false, true]) {
      const m = makeMockGL2({ parallelCompile: useExt, initialComplete: false, failLink: true });
      const fb = makeFakeCB();
      const e = gl2ExecMod.createWebGL2Executor({
        canvases: new Map([[1, m.canvas]]),
        getWasmMemory: () => mem,
        shaders: shadersMod,
      });
      e.open(1, fb.cb);
      await flushMicrotasks();
      if (withScope) assert.equal(e.pushErrorScope("validation"), "");
      cmd.reset();
      cmd.u8(5); cmd.u64(1); cmd.str("wgsl"); cmd.str(shaderCode);
      encodeCreatePipeline(cmd, 10, 0, 1, 1, shadersMod.PROGRAMS["vs_quad:fs_quad"]);
      cmd.u8(19); cmd.u64(10); // immediate release while still Linking
      assert.equal(e.flush(0, cmd.len, stagingOff, 0), "");
      assert.equal(m.liveCounts().programs, 0);
      assert.equal(m.liveCounts().shaders, 0);
      if (withScope) {
        assert.equal(fb.events.device.length, 0);
        e.popErrorScope(20);
        await flushMicrotasks();
        assert.equal(fb.events.async.find((x) => x.id === 20).ok, false);
      } else {
        assert.equal(fb.events.device.filter((d) => d.kind === 1).length, 1);
      }
      e.dispose();
      assertAllGLObjectsFreed(m, `destroy_linking_ext${useExt}_scope${withScope}`);
    }
  }

  // 6. waitIdle with multiple bad pending pipelines settles all and throws first error (unscoped) or captures (scoped).
  {
    const m = makeMockGL2({ failCompileFragment: true });
    const fb = makeFakeCB();
    const e = gl2ExecMod.createWebGL2Executor({
      canvases: new Map([[1, m.canvas]]),
      getWasmMemory: () => mem,
      shaders: shadersMod,
    });
    e.open(1, fb.cb);
    await flushMicrotasks();
    cmd.reset();
    cmd.u8(5); cmd.u64(1); cmd.str("wgsl"); cmd.str(shaderCode);
    encodeCreatePipeline(cmd, 10, 0, 1, 1, shadersMod.PROGRAMS["vs_quad:fs_quad"]);
    encodeCreatePipeline(cmd, 11, 0, 1, 1, shadersMod.PROGRAMS["vs_shadow:fs_shadow"]);
    assert.equal(e.flush(0, cmd.len, stagingOff, 0), "");
    e.waitIdle(30);
    await flushMicrotasks();
    const r = fb.events.async.find((x) => x.id === 30);
    assert.equal(r.ok, false);
    assert.match(r.payload, /fragment shader compile failed/);
    assert.equal(m.liveCounts().shaders, 0);
    assert.equal(m.liveCounts().programs, 0);
    e.dispose();
    assertAllGLObjectsFreed(m, "waitIdle_multi_bad_unscoped");
  }
  {
    const m = makeMockGL2({ failLink: true });
    const fb = makeFakeCB();
    const e = gl2ExecMod.createWebGL2Executor({
      canvases: new Map([[1, m.canvas]]),
      getWasmMemory: () => mem,
      shaders: shadersMod,
    });
    e.open(1, fb.cb);
    await flushMicrotasks();
    assert.equal(e.pushErrorScope("validation"), "");
    cmd.reset();
    cmd.u8(5); cmd.u64(1); cmd.str("wgsl"); cmd.str(shaderCode);
    encodeCreatePipeline(cmd, 10, 0, 1, 1, shadersMod.PROGRAMS["vs_quad:fs_quad"]);
    assert.equal(e.flush(0, cmd.len, stagingOff, 0), "");
    e.waitIdle(31);
    await flushMicrotasks();
    assert.equal(fb.events.async.find((x) => x.id === 31).ok, true);
    e.popErrorScope(32);
    await flushMicrotasks();
    assert.equal(fb.events.async.find((x) => x.id === 32).ok, false);
    e.dispose();
    assertAllGLObjectsFreed(m, "waitIdle_bad_scoped");
  }

  // 7. pushErrorScope/popErrorScope finalize pending programs properly without leaking into the new scope.
  {
    const m = makeMockGL2({ failLink: true });
    const fb = makeFakeCB();
    const e = gl2ExecMod.createWebGL2Executor({
      canvases: new Map([[1, m.canvas]]),
      getWasmMemory: () => mem,
      shaders: shadersMod,
    });
    e.open(1, fb.cb);
    await flushMicrotasks();
    cmd.reset();
    cmd.u8(5); cmd.u64(1); cmd.str("wgsl"); cmd.str(shaderCode);
    encodeCreatePipeline(cmd, 10, 0, 1, 1, shadersMod.PROGRAMS["vs_quad:fs_quad"]);
    assert.equal(e.flush(0, cmd.len, stagingOff, 0), "");
    assert.equal(e.pushErrorScope("validation"), ""); // drains old bad pipeline to device:1
    assert.equal(fb.events.device.filter((d) => d.kind === 1).length, 1);
    e.popErrorScope(40);
    await flushMicrotasks();
    assert.equal(fb.events.async.find((x) => x.id === 40).ok, true);

    assert.equal(e.pushErrorScope("validation"), "");
    cmd.reset();
    encodeCreatePipeline(cmd, 11, 0, 1, 1, shadersMod.PROGRAMS["vs_shadow:fs_shadow"]);
    assert.equal(e.flush(0, cmd.len, stagingOff, 0), "");
    e.popErrorScope(41); // captures new bad pipeline in this scope
    await flushMicrotasks();
    assert.equal(fb.events.async.find((x) => x.id === 41).ok, false);
    assert.equal(fb.events.device.filter((d) => d.kind === 1).length, 1);
    e.dispose();
    assertAllGLObjectsFreed(m, "scope_push_pop_finalize");
  }

  // 8. finalizeProgram / beginProgramCompileAndLink null & invalid-resource & exception & context-lost matrix.
  const allocCases = [
    { name: "null_shader_alive", opts: { returnNullCreateShader: true }, match: /failed to allocate/ },
    { name: "null_prog_alive", opts: { returnNullCreateProgram: true }, match: /failed to allocate/ },
    { name: "null_shader_lost", opts: { returnNullCreateShader: true, loseOnCreateShader: true }, match: /context lost/, expectLost: true },
    { name: "null_prog_lost", opts: { returnNullCreateProgram: true, loseOnCreateProgram: true }, match: /context lost/, expectLost: true },
  ];
  for (const tc of allocCases) {
    const m = makeMockGL2(tc.opts);
    const fb = makeFakeCB();
    const e = gl2ExecMod.createWebGL2Executor({
      canvases: new Map([[1, m.canvas]]),
      getWasmMemory: () => mem,
      shaders: shadersMod,
    });
    e.open(1, fb.cb);
    await flushMicrotasks();
    cmd.reset();
    cmd.u8(5); cmd.u64(1); cmd.str("wgsl"); cmd.str(shaderCode);
    encodeCreatePipeline(cmd, 10, 0, 1, 1, shadersMod.PROGRAMS["vs_quad:fs_quad"]);
    assert.match(e.flush(0, cmd.len, stagingOff, 0), tc.match, tc.name);
    if (tc.expectLost) assert.equal(fb.events.device[0].kind, 2, tc.name);
    assert.equal(m.liveCounts().programs, 0, tc.name);
    assert.equal(m.liveCounts().shaders, 0, tc.name);
    e.dispose();
    assertAllGLObjectsFreed(m, tc.name);
  }

  const finCases = [
    { name: "invalid_block_alive", opts: { returnInvalidBlockIndex: true }, match: /missing uniform block/ },
    { name: "invalid_block_lost", opts: { loseOnGetUniformBlockIndex: true }, match: /context lost/, expectLost: true },
    { name: "null_sampler_loc_alive", opts: { returnNullUniformLocation: true }, match: /missing sampler uniform/ },
    { name: "null_sampler_loc_lost", opts: { loseOnGetUniformLocation: true }, match: /context lost/, expectLost: true },
    { name: "link_status_lost", opts: { loseOnLinkStatus: true }, match: /context lost/, expectLost: true },
    { name: "compile_status_lost", opts: { failLink: true, loseOnCompileStatus: true }, match: /context lost/, expectLost: true },
    { name: "vs_empty_log", opts: { failCompileVertex: true, emptyInfoLog: true }, match: /vertex shader compile failed/ },
    { name: "fs_empty_log", opts: { failCompileFragment: true, emptyInfoLog: true }, match: /fragment shader compile failed/ },
    { name: "link_empty_log", opts: { failLink: true, emptyInfoLog: true }, match: /program link failed/ },
  ];
  for (const tc of finCases) {
    const m = makeMockGL2(tc.opts);
    const fb = makeFakeCB();
    const e = gl2ExecMod.createWebGL2Executor({
      canvases: new Map([[1, m.canvas]]),
      getWasmMemory: () => mem,
      shaders: shadersMod,
    });
    e.open(1, fb.cb);
    await flushMicrotasks();
    cmd.reset();
    cmd.u8(5); cmd.u64(1); cmd.str("wgsl"); cmd.str(shaderCode);
    encodeCreatePipeline(cmd, 10, 0, 1, 1, shadersMod.PROGRAMS["vs_quad:fs_quad"]);
    assert.equal(e.flush(0, cmd.len, stagingOff, 0), "");
    e.waitIdle(60);
    await flushMicrotasks();
    const r = fb.events.async.find((x) => x.id === 60);
    assert.equal(r.ok, false, tc.name);
    assert.match(r.payload, tc.match, tc.name);
    if (tc.expectLost) assert.equal(fb.events.device[0].kind, 2, tc.name);
    assert.equal(m.liveCounts().programs, 0, tc.name);
    assert.equal(m.liveCounts().shaders, 0, tc.name);
    e.dispose();
    assertAllGLObjectsFreed(m, tc.name);
  }

  // completionStatus exception in poll + getExtension throwing for parallel compile + closeFence direct release of Linking.
  {
    const m = makeMockGL2({ parallelCompile: true, getExtensionThrowsForParallel: false, initialComplete: true });
    const fb = makeFakeCB();
    const e = gl2ExecMod.createWebGL2Executor({
      canvases: new Map([[1, m.canvas]]),
      getWasmMemory: () => mem,
      shaders: shadersMod,
    });
    e.open(1, fb.cb);
    await flushMicrotasks();
    cmd.reset();
    cmd.u8(5); cmd.u64(1); cmd.str("wgsl"); cmd.str(shaderCode);
    encodeCreatePipeline(cmd, 10, 0, 1, 1, shadersMod.PROGRAMS["vs_quad:fs_quad"]);
    assert.equal(e.flush(0, cmd.len, stagingOff, 0), "");
    m.throwOnce("completionStatus", "poll status boom");
    cmd.reset();
    cmd.u8(10); cmd.u64(20);
    cmd.u8(33); cmd.u64(21); cmd.u64(20);
    cmd.u8(34); cmd.u64(21); cmd.u64(1);
    assert.equal(e.flush(0, cmd.len, stagingOff, 0), "");
    assert.equal(fb.events.device.filter((d) => d.kind === 1).length, 1);
    e.dispose();
    assertAllGLObjectsFreed(m, "poll_completion_throw");
  }
  {
    const m = makeMockGL2({ parallelCompile: true, initialComplete: true });
    const fb = makeFakeCB();
    const e = gl2ExecMod.createWebGL2Executor({
      canvases: new Map([[1, m.canvas]]),
      getWasmMemory: () => mem,
      shaders: shadersMod,
    });
    e.open(1, fb.cb);
    await flushMicrotasks();
    cmd.reset();
    cmd.u8(5); cmd.u64(1); cmd.str("wgsl"); cmd.str(shaderCode);
    encodeCreatePipeline(cmd, 10, 0, 1, 1, shadersMod.PROGRAMS["vs_quad:fs_quad"]);
    assert.equal(e.flush(0, cmd.len, stagingOff, 0), "");
    m.setLost(false);
    const origGetPP = m.gl.getProgramParameter.bind(m.gl);
    m.gl.getProgramParameter = (p, pname) => {
      if (pname === 0x91b1) {
        m.setLost(true);
        throw new Error("poll lost boom");
      }
      return origGetPP(p, pname);
    };
    cmd.reset();
    cmd.u8(10); cmd.u64(20);
    cmd.u8(33); cmd.u64(21); cmd.u64(20);
    cmd.u8(34); cmd.u64(21); cmd.u64(1);
    assert.match(e.flush(0, cmd.len, stagingOff, 0), /WebGL2 context lost/);
    assert.equal(fb.events.device.filter((d) => d.kind === 2).length, 1);
    assert.equal(fb.events.device.filter((d) => d.kind === 1).length, 0);
    e.dispose();
    assertAllGLObjectsFreed(m, "poll_completion_throw_lost");
  }
  {
    const m = makeMockGL2({ getExtensionThrowsForParallel: true });
    const fb = makeFakeCB();
    const e = gl2ExecMod.createWebGL2Executor({
      canvases: new Map([[1, m.canvas]]),
      getWasmMemory: () => mem,
      shaders: shadersMod,
    });
    e.open(1, fb.cb);
    await flushMicrotasks();
    assert.equal(fb.events.async[0].ok, true);
    cmd.reset();
    cmd.u8(5); cmd.u64(1); cmd.str("wgsl"); cmd.str(shaderCode);
    encodeCreatePipeline(cmd, 10, 0, 1, 1, shadersMod.PROGRAMS["vs_quad:fs_quad"]);
    assert.equal(e.flush(0, cmd.len, stagingOff, 0), "");
    // Dispose without finalizing exercises closeFence direct cleanup of pendingPrograms + shaders.
    e.dispose();
    assertAllGLObjectsFreed(m, "close_pending_linking");
  }

  // Context lost reported via getError() inside finalizeProgram's drainGLErrorsIfScoped() on cold draw.
  {
    const m = makeMockGL2({ loseOnContextLostError: true });
    const fb = makeFakeCB();
    const e = gl2ExecMod.createWebGL2Executor({
      canvases: new Map([[1, m.canvas]]),
      getWasmMemory: () => mem,
      shaders: shadersMod,
    });
    e.open(1, fb.cb);
    await flushMicrotasks();
    // open() drains initial errorQueue, so push CONTEXT_LOST_WEBGL after open.
    assert.equal(e.pushErrorScope("validation"), "");
    cmd.reset();
    cmd.u8(2); cmd.u64(3); cmd.u32(2); cmd.u64(0x17); cmd.u32(2); cmd.u32(2); cmd.u32(1); cmd.str("rt");
    cmd.u8(3); cmd.u64(4); cmd.u64(3);
    cmd.u8(5); cmd.u64(1); cmd.str("wgsl"); cmd.str(shaderCode);
    encodeCreatePipeline(cmd, 10, 0, 1, 1, shadersMod.PROGRAMS["vs_quad:fs_quad"]);
    assert.equal(e.flush(0, cmd.len, stagingOff, 0), "");
    m.pushError(m.gl.CONTEXT_LOST_WEBGL);
    cmd.reset();
    cmd.u8(10); cmd.u64(20);
    cmd.u8(26); cmd.u64(21); cmd.u64(20); cmd.u64(4); cmd.u8(0); cmd.u8(0); cmd.f64(0); cmd.f64(0); cmd.f64(0); cmd.f64(1); cmd.str("cl");
    cmd.u8(27); cmd.u64(21); cmd.u64(10);
    cmd.u8(31); cmd.u64(21); cmd.u32(6); cmd.u32(1); cmd.u32(0); cmd.u32(0);
    cmd.u8(32); cmd.u64(21);
    cmd.u8(33); cmd.u64(22); cmd.u64(20);
    cmd.u8(34); cmd.u64(22); cmd.u64(1);
    assert.match(e.flush(0, cmd.len, stagingOff, 0), /WebGL2 context lost/);
    assert.equal(fb.events.device.filter((d) => d.kind === 2).length, 1);
    e.dispose();
    assertAllGLObjectsFreed(m, "cold_finalize_drain_lost");
  }

  // Early throw in execSubmit before a second prelinked bad pipeline's draw still reports device:1 in finally.
  {
    const m = makeMockGL2({ failLink: true });
    const fb = makeFakeCB();
    const e = gl2ExecMod.createWebGL2Executor({
      canvases: new Map([[1, m.canvas]]),
      getWasmMemory: () => mem,
      shaders: shadersMod,
    });
    e.open(1, fb.cb);
    await flushMicrotasks();
    cmd.reset();
    cmd.u8(2); cmd.u64(3); cmd.u32(2); cmd.u64(0x17); cmd.u32(2); cmd.u32(2); cmd.u32(1); cmd.str("rt");
    cmd.u8(3); cmd.u64(4); cmd.u64(3);
    cmd.u8(5); cmd.u64(1); cmd.str("wgsl"); cmd.str(shaderCode);
    encodeCreatePipeline(cmd, 10, 0, 1, 1, shadersMod.PROGRAMS["vs_quad:fs_quad"]);
    encodeCreatePipeline(cmd, 11, 0, 1, 1, shadersMod.PROGRAMS["vs_shadow:fs_shadow"]);
    assert.equal(e.flush(0, cmd.len, stagingOff, 0), "");
    cmd.reset();
    cmd.u8(10); cmd.u64(20);
    cmd.u8(26); cmd.u64(21); cmd.u64(20); cmd.u64(4); cmd.u8(0); cmd.u8(0); cmd.f64(0); cmd.f64(0); cmd.f64(0); cmd.f64(1); cmd.str("ep");
    cmd.u8(27); cmd.u64(21); cmd.u64(10);
    cmd.u8(31); cmd.u64(21); cmd.u32(6); cmd.u32(1); cmd.u32(0); cmd.u32(0); // throws on bad #1
    cmd.u8(27); cmd.u64(21); cmd.u64(11);
    cmd.u8(31); cmd.u64(21); cmd.u32(6); cmd.u32(1); cmd.u32(0); cmd.u32(0); // unreached bad #2
    cmd.u8(32); cmd.u64(21);
    cmd.u8(33); cmd.u64(22); cmd.u64(20);
    cmd.u8(34); cmd.u64(22); cmd.u64(1);
    assert.match(e.flush(0, cmd.len, stagingOff, 0), /link failed/);
    assert.equal(fb.events.device.filter((d) => d.kind === 1).length, 1);
    e.dispose();
    assertAllGLObjectsFreed(m, "prelink_early_throw_reports_unreached");
  }
}

async function testGLStateDedupAndInvalidation(gl2ExecMod, shadersMod) {
  const mem = { buffer: new ArrayBuffer(131072) };
  const cmd = makeCmdWriter(mem);
  const stagingOff = 65536;
  const stagingU8 = new Uint8Array(mem.buffer, stagingOff);
  const syncArgOff = 98304;
  const syncOutOff = 99328;
  const syncArgDV = new DataView(mem.buffer, syncArgOff, 64);
  const writeU64 = (dv, off, v) => { dv.setUint32(off, v >>> 0, true); dv.setUint32(off + 4, 0, true); };
  const wgslSrc = fs.readFileSync(path.join(REPO_ROOT, "internal/gpu/pipeline.go"), "utf8");
  const startTok = "const shaderSource = `";
  const sIdx = wgslSrc.indexOf(startTok) + startTok.length;
  const shaderCode = wgslSrc.slice(sIdx, wgslSrc.indexOf("`", sIdx));

  // 1. Steady-state draw dedup, uboSlots tuple discrimination (same glBuf diff offset/size), and Present flush gating.
  {
    const m = makeMockGL2();
    const fb = makeFakeCB();
    const e = gl2ExecMod.createWebGL2Executor({
      canvases: new Map([[1, m.canvas]]),
      getWasmMemory: () => mem,
      shaders: shadersMod,
    });
    e.open(1, fb.cb);
    await flushMicrotasks();
    writeU64(syncArgDV, 0, 100); writeU64(syncArgDV, 8, 1);
    assert.equal(e.syncCall(1, syncArgOff, 16, syncOutOff, 64), 0);
    writeU64(syncArgDV, 0, 100); syncArgDV.setUint32(8, 2, true); syncArgDV.setUint32(12, 1, true);
    writeU64(syncArgDV, 16, 0x10); syncArgDV.setUint32(24, 32, true); syncArgDV.setUint32(28, 32, true); syncArgDV.setUint32(32, 0, true);
    assert.equal(e.syncCall(3, syncArgOff, 36, syncOutOff, 64), 0);
    writeU64(syncArgDV, 0, 100); writeU64(syncArgDV, 8, 200);
    assert.equal(e.syncCall(5, syncArgOff, 16, syncOutOff, 64), 4);

    cmd.reset();
    cmd.u8(1); cmd.u64(1); cmd.u64(192); cmd.u64(0x28); cmd.str("vbo");
    cmd.u8(1); cmd.u64(2); cmd.u64(1024); cmd.u64(0x48); cmd.str("ubo");
    cmd.u8(2); cmd.u64(3); cmd.u32(4); cmd.u64(0x06); cmd.u32(2); cmd.u32(2); cmd.u32(1); cmd.str("mask");
    cmd.u8(3); cmd.u64(4); cmd.u64(3);
    cmd.u8(3); cmd.u64(5); cmd.u64(200);
    cmd.u8(5); cmd.u64(6); cmd.str("wgsl"); cmd.str(shaderCode);
    cmd.u8(6); cmd.u64(7); cmd.u32(2); cmd.str("g0");
    cmd.u32(0); cmd.u64(1); cmd.u8(1); cmd.u8(0); cmd.u8(0);
    cmd.u32(1); cmd.u64(2); cmd.u8(0); cmd.u8(2); cmd.u8(0);
    cmd.u8(7); cmd.u64(8); cmd.u32(1); cmd.str("l0"); cmd.u64(7);
    encodeCreatePipeline(cmd, 9, 8, 6, 1, shadersMod.PROGRAMS["vs_quad:fs_quad"]);
    cmd.u8(8); cmd.u64(10); cmd.u64(7); cmd.u32(2); cmd.str("bgA");
    cmd.u32(0); cmd.u64(2); cmd.u64(0); cmd.u64(256); cmd.u64(0); cmd.u64(0);
    cmd.u32(1); cmd.u64(0); cmd.u64(0); cmd.u64(0); cmd.u64(4); cmd.u64(0);
    cmd.u8(8); cmd.u64(11); cmd.u64(7); cmd.u32(2); cmd.str("bgDiffOff");
    cmd.u32(0); cmd.u64(2); cmd.u64(256); cmd.u64(256); cmd.u64(0); cmd.u64(0);
    cmd.u32(1); cmd.u64(0); cmd.u64(0); cmd.u64(0); cmd.u64(4); cmd.u64(0);
    cmd.u8(8); cmd.u64(12); cmd.u64(7); cmd.u32(2); cmd.str("bgDiffSize");
    cmd.u32(0); cmd.u64(2); cmd.u64(256); cmd.u64(512); cmd.u64(0); cmd.u64(0);
    cmd.u32(1); cmd.u64(0); cmd.u64(0); cmd.u64(0); cmd.u64(4); cmd.u64(0);
    cmd.u8(10); cmd.u64(20);
    cmd.u8(26); cmd.u64(21); cmd.u64(20); cmd.u64(5); cmd.u8(0); cmd.u8(0); cmd.f64(0); cmd.f64(0); cmd.f64(0); cmd.f64(1); cmd.str("p");
    cmd.u8(27); cmd.u64(21); cmd.u64(9);
    cmd.u8(28); cmd.u64(21); cmd.u32(0); cmd.u64(10);
    cmd.u8(29); cmd.u64(21); cmd.u32(0); cmd.u64(1); cmd.u64(0); cmd.u64(-1);
    cmd.u8(30); cmd.u64(21); cmd.u32(0); cmd.u32(0); cmd.u32(8); cmd.u32(8);
    cmd.u8(31); cmd.u64(21); cmd.u32(6); cmd.u32(1); cmd.u32(0); cmd.u32(0);
    cmd.u8(30); cmd.u64(21); cmd.u32(0); cmd.u32(0); cmd.u32(8); cmd.u32(8); // identical scissor dedup
    cmd.u8(31); cmd.u64(21); cmd.u32(6); cmd.u32(1); cmd.u32(0); cmd.u32(0); // identical draw dedup
    cmd.u8(28); cmd.u64(21); cmd.u32(0); cmd.u64(11); // same glBuf, diff offset -> must rebind
    cmd.u8(31); cmd.u64(21); cmd.u32(6); cmd.u32(1); cmd.u32(0); cmd.u32(0);
    cmd.u8(28); cmd.u64(21); cmd.u32(0); cmd.u64(12); // same glBuf, same offset, diff size -> must rebind
    cmd.u8(31); cmd.u64(21); cmd.u32(6); cmd.u32(1); cmd.u32(0); cmd.u32(0);
    cmd.u8(32); cmd.u64(21);
    cmd.u8(33); cmd.u64(22); cmd.u64(20);
    cmd.u8(34); cmd.u64(22); cmd.u64(1);
    assert.equal(e.flush(0, cmd.len, stagingOff, 0), "");
    assert.equal(m.stats.drawCalls, 4);
    assert.equal(m.stats.bindRangeCalls.length, 3);
    assert.equal(m.stats.blendFuncCalls.length, 1);
    assert.equal(m.stats.attribPtrCalls, 6);
    assert.equal(m.stats.attribDivisorCalls, 6);
    assert.equal(m.stats.scissorCalls.length, 1);
    assert.equal(m.stats.viewportCalls.length, 1);
    assert.equal(m.stats.staticPassCalls, 5);
    // Double Present after flush: first does 0 flush (execSubmit already flushed), second also does 0.
    const flushesAfterSubmit = m.stats.flushCalls;
    writeU64(syncArgDV, 0, 100);
    assert.equal(e.syncCall(6, syncArgOff, 8, syncOutOff, 64), 4);
    assert.equal(e.syncCall(6, syncArgOff, 8, syncOutOff, 64), 4);
    assert.equal(m.stats.flushCalls, flushesAfterSubmit);

    // Resize surface invalidates viewport cache so next pass re-emits viewport.
    writeU64(syncArgDV, 0, 100); syncArgDV.setUint32(8, 2, true); syncArgDV.setUint32(12, 1, true);
    writeU64(syncArgDV, 16, 0x10); syncArgDV.setUint32(24, 64, true); syncArgDV.setUint32(28, 32, true); syncArgDV.setUint32(32, 0, true);
    assert.equal(e.syncCall(3, syncArgOff, 36, syncOutOff, 64), 0);
    writeU64(syncArgDV, 0, 100); writeU64(syncArgDV, 8, 201);
    assert.equal(e.syncCall(5, syncArgOff, 16, syncOutOff, 64), 4);
    cmd.reset();
    cmd.u8(3); cmd.u64(202); cmd.u64(201);
    cmd.u8(10); cmd.u64(30);
    cmd.u8(26); cmd.u64(31); cmd.u64(30); cmd.u64(202); cmd.u8(0); cmd.u8(0); cmd.f64(0); cmd.f64(0); cmd.f64(0); cmd.f64(1); cmd.str("r");
    cmd.u8(32); cmd.u64(31);
    cmd.u8(33); cmd.u64(32); cmd.u64(30);
    cmd.u8(34); cmd.u64(32); cmd.u64(2);
    assert.equal(e.flush(0, cmd.len, stagingOff, 0), "");
    assert.deepEqual(m.stats.viewportCalls[1], [0, 0, 64, 32]);
    e.dispose();
    assertAllGLObjectsFreed(m, "state_dedup_and_viewport");
  }

  // 2. P1-3 regression: activeTexUnit === -1 sentinel after throw forces activeTexture(TEXTURE0)
  //    in both OP_CREATE_TEXTURE and uploadTexture2D instead of corrupting texture unit 1.
  {
    const m = makeMockGL2();
    const fb = makeFakeCB();
    const e = gl2ExecMod.createWebGL2Executor({
      canvases: new Map([[1, m.canvas]]),
      getWasmMemory: () => mem,
      shaders: shadersMod,
    });
    e.open(1, fb.cb);
    await flushMicrotasks();
    cmd.reset();
    cmd.u8(2); cmd.u64(1); cmd.u32(2); cmd.u64(0x17); cmd.u32(2); cmd.u32(2); cmd.u32(1); cmd.str("t1");
    assert.equal(e.flush(0, cmd.len, stagingOff, 0), "");

    stagingU8.set(new Uint8Array(16).fill(9), 0);
    const metaOff = 48000;
    const metaDV = new DataView(mem.buffer, metaOff, 40);
    metaDV.setUint32(0, 0, true); metaDV.setUint32(4, 0, true); metaDV.setUint32(8, 0, true);
    metaDV.setUint32(12, 8, true); metaDV.setUint32(16, 0, true);
    metaDV.setUint32(20, 2, true); metaDV.setUint32(24, 2, true); metaDV.setUint32(28, 1, true);
    writeU64(metaDV, 32, 0);
    // Draw vs_image:fs_image (binds unit 0 then unit 1) and fail activeTexture(TEXTURE0)
    // in resetGLPassState so real GL stays on unit 1 while glState.activeTexUnit === -1.
    cmd.reset();
    cmd.u8(1); cmd.u64(5); cmd.u64(96); cmd.u64(0x28); cmd.str("vbo");
    cmd.u8(2); cmd.u64(6); cmd.u32(2); cmd.u64(0x17); cmd.u32(2); cmd.u32(2); cmd.u32(1); cmd.str("img");
    cmd.u8(2); cmd.u64(7); cmd.u32(4); cmd.u64(0x06); cmd.u32(2); cmd.u32(2); cmd.u32(1); cmd.str("msk");
    cmd.u8(4); cmd.u64(8); cmd.u8(0); cmd.str("smp");
    cmd.u8(3); cmd.u64(9); cmd.u64(7);
    cmd.u8(3); cmd.u64(10); cmd.u64(6);
    cmd.u8(5); cmd.u64(11); cmd.str("wgsl"); cmd.str(shaderCode);
    cmd.u8(6); cmd.u64(12); cmd.u32(2); cmd.str("g0");
    cmd.u32(0); cmd.u64(1); cmd.u8(1); cmd.u8(0); cmd.u8(0);
    cmd.u32(1); cmd.u64(2); cmd.u8(0); cmd.u8(2); cmd.u8(0);
    cmd.u8(6); cmd.u64(13); cmd.u32(2); cmd.str("g1");
    cmd.u32(0); cmd.u64(2); cmd.u8(0); cmd.u8(2); cmd.u8(0);
    cmd.u32(1); cmd.u64(2); cmd.u8(0); cmd.u8(0); cmd.u8(1);
    cmd.u8(7); cmd.u64(14); cmd.u32(2); cmd.str("l"); cmd.u64(12); cmd.u64(13);
    cmd.u8(1); cmd.u64(15); cmd.u64(256); cmd.u64(0x48); cmd.str("ubo");
    cmd.u8(8); cmd.u64(16); cmd.u64(12); cmd.u32(2); cmd.str("bg0");
    cmd.u32(0); cmd.u64(15); cmd.u64(0); cmd.u64(256); cmd.u64(0); cmd.u64(0);
    cmd.u32(1); cmd.u64(0); cmd.u64(0); cmd.u64(0); cmd.u64(9); cmd.u64(0);
    cmd.u8(8); cmd.u64(17); cmd.u64(13); cmd.u32(2); cmd.str("bg1");
    cmd.u32(0); cmd.u64(0); cmd.u64(0); cmd.u64(0); cmd.u64(10); cmd.u64(0);
    cmd.u32(1); cmd.u64(0); cmd.u64(0); cmd.u64(0); cmd.u64(0); cmd.u64(8);
    encodeCreatePipeline(cmd, 18, 14, 11, 1, shadersMod.PROGRAMS["vs_image:fs_image"]);
    cmd.u8(10); cmd.u64(20);
    cmd.u8(26); cmd.u64(21); cmd.u64(20); cmd.u64(10); cmd.u8(0); cmd.u8(0); cmd.f64(0); cmd.f64(0); cmd.f64(0); cmd.f64(1); cmd.str("p");
    cmd.u8(27); cmd.u64(21); cmd.u64(18);
    cmd.u8(28); cmd.u64(21); cmd.u32(0); cmd.u64(16);
    cmd.u8(28); cmd.u64(21); cmd.u32(1); cmd.u64(17);
    cmd.u8(29); cmd.u64(21); cmd.u32(0); cmd.u64(5); cmd.u64(0); cmd.u64(-1);
    cmd.u8(31); cmd.u64(21); cmd.u32(6); cmd.u32(1); cmd.u32(0); cmd.u32(0);
    cmd.u8(32); cmd.u64(21);
    cmd.u8(33); cmd.u64(22); cmd.u64(20);
    cmd.u8(34); cmd.u64(22); cmd.u64(1);
    // Throw on activeTexture(TEXTURE0) during endPass + finally resetGLPassState so real GL stays parked
    // on unit 1 while glState.activeTexUnit is strictly left at sentinel -1!
    m.throwOnce("activeTexture0", "activeTex0 reset boom", 4);
    assert.equal(e.flush(0, cmd.len, stagingOff, 0), "");
    assert.equal(m.getActiveUnit(), 1);
    m.stats.activeTextureLog.length = 0;
    m.stats.texStorageLog.length = 0;
    m.stats.texSubImageLog.length = 0;
    // Now OP_CREATE_TEXTURE must force activeTexture(0) and allocate on unit 0!
    cmd.reset();
    cmd.u8(2); cmd.u64(30); cmd.u32(2); cmd.u64(0x17); cmd.u32(2); cmd.u32(2); cmd.u32(1); cmd.str("t_after_sentinel");
    assert.equal(e.flush(0, cmd.len, stagingOff, 0), "");
    assert.equal(m.stats.activeTextureLog[0], 0);
    assert.equal(m.stats.texStorageLog[0].unit, 0);

    // Repeat the draw to leave driver on unit 1 and glState.activeTexUnit === -1 before uploadTexture2D.
    cmd.reset();
    cmd.u8(10); cmd.u64(40);
    cmd.u8(26); cmd.u64(41); cmd.u64(40); cmd.u64(10); cmd.u8(0); cmd.u8(0); cmd.f64(0); cmd.f64(0); cmd.f64(0); cmd.f64(1); cmd.str("p2");
    cmd.u8(27); cmd.u64(41); cmd.u64(18);
    cmd.u8(28); cmd.u64(41); cmd.u32(0); cmd.u64(16);
    cmd.u8(28); cmd.u64(41); cmd.u32(1); cmd.u64(17);
    cmd.u8(29); cmd.u64(41); cmd.u32(0); cmd.u64(5); cmd.u64(0); cmd.u64(-1);
    cmd.u8(31); cmd.u64(41); cmd.u32(6); cmd.u32(1); cmd.u32(0); cmd.u32(0);
    cmd.u8(32); cmd.u64(41);
    cmd.u8(33); cmd.u64(42); cmd.u64(40);
    cmd.u8(34); cmd.u64(42); cmd.u64(2);
    m.throwOnce("activeTexture0", "activeTex0 reset boom 2", 4);
    assert.equal(e.flush(0, cmd.len, stagingOff, 0), "");
    assert.equal(m.getActiveUnit(), 1);
    m.stats.activeTextureLog.length = 0;
    m.stats.texSubImageLog.length = 0;
    assert.equal(e.writeDirect(1, 30, 0, stagingOff, 16, metaOff, 40), "");
    assert.equal(m.stats.activeTextureLog[0], 0);
    assert.equal(m.stats.texSubImageLog[0].unit, 0);
    // Now test WebGL2 UNPACK_ROW_LENGTH zero-copy strided uploads (RGBA8, RGBA32F),
    // non-multiple fallback, reset-to-0 after upload, and error-sentinel self-healing.
    const writeMeta = (off, x, y, z, w, h, d, lOff, bpr, rpi) => {
      const dv = new DataView(mem.buffer);
      dv.setUint32(off + 0, x, true);
      dv.setUint32(off + 4, y, true);
      dv.setUint32(off + 8, z, true);
      dv.setUint32(off + 12, bpr, true);
      dv.setUint32(off + 16, rpi, true);
      dv.setUint32(off + 20, w, true);
      dv.setUint32(off + 24, h, true);
      dv.setUint32(off + 28, d, true);
      writeU64(dv, off + 32, lOff);
    };
    const findTex = (id) => m.findTexture(id);
    cmd.reset();
    cmd.u8(2); cmd.u64(140); cmd.u32(2); cmd.u64(0x17); cmd.u32(5); cmd.u32(3); cmd.u32(1); cmd.str("rgba8_strided");
    cmd.u8(2); cmd.u64(141); cmd.u32(4); cmd.u64(0x06); cmd.u32(2); cmd.u32(2); cmd.u32(1); cmd.str("rgba32f_strided");
    assert.equal(e.flush(0, cmd.len, stagingOff, 0), "");

    // 1) RGBA8 horizontal tile: bpr=64 (16 px) > tightRow=20 (5 px), tight last row (no trailing padding).
    const srcU8 = new Uint8Array(mem.buffer, stagingOff, 2 * 64 + 5 * 4);
    srcU8.fill(0xee);
    for (let r = 0; r < 3; r += 1) {
      for (let c = 0; c < 5; c += 1) {
        const p = r * 64 + c * 4;
        srcU8[p + 0] = r * 50 + c;
        srcU8[p + 1] = 100 + c;
        srcU8[p + 2] = 200 + r;
        srcU8[p + 3] = 255;
      }
    }
    writeMeta(metaOff, 0, 0, 0, 5, 3, 1, 0, 64, 3);
    m.stats.texSubImageLog.length = 0;
    m.stats.pixelStoreCalls.length = 0;
    assert.equal(e.writeDirect(1, 140, 0, stagingOff, srcU8.byteLength, metaOff, 40), "");
    assert.equal(m.stats.texSubImageLog[0].buffer, mem.buffer, "RGBA8 strided upload must be zero-copy (no uploadScratch)");
    assert.equal(m.stats.texSubImageLog[0].unpackRowLength, 16);
    assert.equal(m.stats.texSubImageLog[0].byteLen, srcU8.byteLength);
    assert.deepEqual(m.stats.pixelStoreCalls.slice(-2), [[m.gl.UNPACK_ROW_LENGTH, 16], [m.gl.UNPACK_ROW_LENGTH, 0]]);
    const rgbaTex = findTex(m.stats.texSubImageLog[0].id);
    for (let r = 0; r < 3; r += 1) {
      for (let c = 0; c < 5; c += 1) {
        const d = (r * 5 + c) * 4;
        assert.deepEqual(Array.from(rgbaTex.pixels.subarray(d, d + 4)), [r * 50 + c, 100 + c, 200 + r, 255]);
      }
    }

    // 2) RGBA32F aligned strided upload: bpr=64 (4 px) > tightRow=32 (2 px).
    const f32Data = new Float32Array(mem.buffer, stagingOff, (64 + 32) / 4);
    f32Data.fill(0);
    f32Data[0] = 1; f32Data[4] = 2;
    f32Data[16] = 3; f32Data[20] = 4;
    writeMeta(metaOff, 0, 0, 0, 2, 2, 1, 0, 64, 2);
    m.stats.texSubImageLog.length = 0;
    m.stats.pixelStoreCalls.length = 0;
    assert.equal(e.writeDirect(1, 141, 0, stagingOff, 96, metaOff, 40), "");
    assert.equal(m.stats.texSubImageLog[0].buffer, mem.buffer, "RGBA32F aligned strided upload must be zero-copy");
    assert.equal(m.stats.texSubImageLog[0].unpackRowLength, 4);
    assert.deepEqual(m.stats.pixelStoreCalls.slice(-2), [[m.gl.UNPACK_ROW_LENGTH, 4], [m.gl.UNPACK_ROW_LENGTH, 0]]);

    // 3) Unaligned bpr (22 not divisible by bpp=4) falls back to scratch with UNPACK_ROW_LENGTH=0.
    const oddU8 = new Uint8Array(mem.buffer, stagingOff, 2 * 22 + 20);
    oddU8.fill(0x77);
    for (let r = 0; r < 3; r += 1) {
      for (let c = 0; c < 5; c += 1) {
        const p = r * 22 + c * 4;
        oddU8[p + 0] = r + 10;
        oddU8[p + 1] = c + 20;
        oddU8[p + 2] = 30;
        oddU8[p + 3] = 255;
      }
    }
    writeMeta(metaOff, 0, 0, 0, 5, 3, 1, 0, 22, 3);
    m.stats.texSubImageLog.length = 0;
    assert.equal(e.writeDirect(1, 140, 0, stagingOff, oddU8.byteLength, metaOff, 40), "");
    assert.notEqual(m.stats.texSubImageLog[0].buffer, mem.buffer, "unaligned bpr must fall back to uploadScratch");
    assert.equal(m.stats.texSubImageLog[0].unpackRowLength, 0);
    for (let r = 0; r < 3; r += 1) {
      for (let c = 0; c < 5; c += 1) {
        const d = (r * 5 + c) * 4;
        assert.deepEqual(Array.from(rgbaTex.pixels.subarray(d, d + 4)), [r + 10, c + 20, 30, 255]);
      }
    }

    // 4) h===1 strided RGBA8 uses tight zero-copy path without setting non-zero UNPACK_ROW_LENGTH.
    const oneRowU8 = new Uint8Array(mem.buffer, stagingOff, 5 * 4);
    for (let c = 0; c < 5; c += 1) {
      oneRowU8[c * 4 + 0] = 40 + c;
      oneRowU8[c * 4 + 1] = 50 + c;
      oneRowU8[c * 4 + 2] = 60 + c;
      oneRowU8[c * 4 + 3] = 255;
    }
    writeMeta(metaOff, 0, 0, 0, 5, 1, 1, 0, 64, 1);
    m.stats.texSubImageLog.length = 0;
    m.stats.pixelStoreCalls.length = 0;
    assert.equal(e.writeDirect(1, 140, 0, stagingOff, oneRowU8.byteLength, metaOff, 40), "");
    assert.equal(m.stats.texSubImageLog[0].buffer, mem.buffer, "h=1 strided upload must be zero-copy");
    assert.equal(m.stats.texSubImageLog[0].unpackRowLength, 0);
    assert.ok(!m.stats.pixelStoreCalls.some(([p, v]) => p === m.gl.UNPACK_ROW_LENGTH && v > 0));

    // 5) setUnpackRowLength exception sentinel self-heals on next upload (count=2 leaves sentinel -1 after finally).
    writeMeta(metaOff, 0, 0, 0, 5, 3, 1, 0, 64, 3);
    m.throwOnce("pixelStoreUnpackRowLength", "rowLength sentinel", 2);
    assert.match(e.writeDirect(1, 140, 0, stagingOff, srcU8.byteLength, metaOff, 40), /rowLength sentinel/);
    m.stats.pixelStoreCalls.length = 0;
    writeMeta(metaOff, 0, 0, 0, 5, 3, 1, 0, 20, 3);
    assert.equal(e.writeDirect(1, 140, 0, stagingOff, 5 * 3 * 4, metaOff, 40), "");
    assert.ok(m.stats.pixelStoreCalls.some(([p, v]) => p === m.gl.UNPACK_ROW_LENGTH && v === 0), "sentinel must restore UNPACK_ROW_LENGTH=0");

    e.dispose();
    assertAllGLObjectsFreed(m, "p1_3_active_tex_sentinel");
  }

  // 3. All setter exception sentinels recover cleanly, and resetGLPassState failures never block releaseHostSet.
  {
    const m = makeMockGL2();
    const fb = makeFakeCB();
    const e = gl2ExecMod.createWebGL2Executor({
      canvases: new Map([[1, m.canvas]]),
      getWasmMemory: () => mem,
      shaders: shadersMod,
    });
    e.open(1, fb.cb);
    await flushMicrotasks();
    cmd.reset();
    cmd.u8(1); cmd.u64(1); cmd.u64(192); cmd.u64(0x28); cmd.str("vbo");
    cmd.u8(1); cmd.u64(2); cmd.u64(256); cmd.u64(0x48); cmd.str("ubo");
    cmd.u8(2); cmd.u64(3); cmd.u32(2); cmd.u64(0x17); cmd.u32(4); cmd.u32(4); cmd.u32(1); cmd.str("rt");
    cmd.u8(2); cmd.u64(4); cmd.u32(4); cmd.u64(0x06); cmd.u32(2); cmd.u32(2); cmd.u32(1); cmd.str("msk");
    cmd.u8(3); cmd.u64(5); cmd.u64(3);
    cmd.u8(3); cmd.u64(6); cmd.u64(4);
    cmd.u8(5); cmd.u64(7); cmd.str("wgsl"); cmd.str(shaderCode);
    cmd.u8(6); cmd.u64(8); cmd.u32(2); cmd.str("g0");
    cmd.u32(0); cmd.u64(1); cmd.u8(1); cmd.u8(0); cmd.u8(0);
    cmd.u32(1); cmd.u64(2); cmd.u8(0); cmd.u8(2); cmd.u8(0);
    cmd.u8(7); cmd.u64(9); cmd.u32(1); cmd.str("l0"); cmd.u64(8);
    encodeCreatePipeline(cmd, 10, 9, 7, 1, shadersMod.PROGRAMS["vs_quad:fs_quad"]);
    cmd.u8(8); cmd.u64(11); cmd.u64(8); cmd.u32(2); cmd.str("bg0");
    cmd.u32(0); cmd.u64(2); cmd.u64(0); cmd.u64(256); cmd.u64(0); cmd.u64(0);
    cmd.u32(1); cmd.u64(0); cmd.u64(0); cmd.u64(0); cmd.u64(6); cmd.u64(0);
    assert.equal(e.flush(0, cmd.len, stagingOff, 0), "");

    const buildPass = (seq) => {
      cmd.reset();
      cmd.u8(10); cmd.u64(20);
      cmd.u8(26); cmd.u64(21); cmd.u64(20); cmd.u64(5); cmd.u8(0); cmd.u8(0); cmd.f64(0); cmd.f64(0); cmd.f64(0); cmd.f64(1); cmd.str("p");
      cmd.u8(27); cmd.u64(21); cmd.u64(10);
      cmd.u8(28); cmd.u64(21); cmd.u32(0); cmd.u64(11);
      cmd.u8(29); cmd.u64(21); cmd.u32(0); cmd.u64(1); cmd.u64(0); cmd.u64(-1);
      cmd.u8(30); cmd.u64(21); cmd.u32(0); cmd.u32(0); cmd.u32(2); cmd.u32(2);
      cmd.u8(31); cmd.u64(21); cmd.u32(6); cmd.u32(1); cmd.u32(0); cmd.u32(0);
      cmd.u8(32); cmd.u64(21);
      cmd.u8(33); cmd.u64(22); cmd.u64(20);
      cmd.u8(34); cmd.u64(22); cmd.u64(seq);
    };
    const setterFaults = [
      "bindFramebuffer", "viewport", "colorMask", "staticPass", "clearColor",
      "scissor", "scissorEnable", "useProgram", "blendFunc", "bindBufferRange",
      "bindTexture", "bindBuffer", "vertexAttribPointer", "vertexAttribDivisor",
    ];
    let seq = 1;
    for (const fault of setterFaults) {
      const fm = makeMockGL2();
      const fe = gl2ExecMod.createWebGL2Executor({
        canvases: new Map([[1, fm.canvas]]),
        getWasmMemory: () => mem,
        shaders: shadersMod,
      });
      fe.open(1, makeFakeCB().cb);
      await flushMicrotasks();
      cmd.reset();
      cmd.u8(1); cmd.u64(1); cmd.u64(192); cmd.u64(0x28); cmd.str("vbo");
      cmd.u8(1); cmd.u64(2); cmd.u64(256); cmd.u64(0x48); cmd.str("ubo");
      cmd.u8(2); cmd.u64(3); cmd.u32(2); cmd.u64(0x17); cmd.u32(4); cmd.u32(4); cmd.u32(1); cmd.str("rt");
      cmd.u8(2); cmd.u64(4); cmd.u32(4); cmd.u64(0x06); cmd.u32(2); cmd.u32(2); cmd.u32(1); cmd.str("msk");
      cmd.u8(3); cmd.u64(5); cmd.u64(3);
      cmd.u8(3); cmd.u64(6); cmd.u64(4);
      cmd.u8(5); cmd.u64(7); cmd.str("wgsl"); cmd.str(shaderCode);
      cmd.u8(6); cmd.u64(8); cmd.u32(2); cmd.str("g0");
      cmd.u32(0); cmd.u64(1); cmd.u8(1); cmd.u8(0); cmd.u8(0);
      cmd.u32(1); cmd.u64(2); cmd.u8(0); cmd.u8(2); cmd.u8(0);
      cmd.u8(7); cmd.u64(9); cmd.u32(1); cmd.str("l0"); cmd.u64(8);
      encodeCreatePipeline(cmd, 10, 9, 7, 1, shadersMod.PROGRAMS["vs_quad:fs_quad"]);
      cmd.u8(8); cmd.u64(11); cmd.u64(8); cmd.u32(2); cmd.str("bg0");
      cmd.u32(0); cmd.u64(2); cmd.u64(0); cmd.u64(256); cmd.u64(0); cmd.u64(0);
      cmd.u32(1); cmd.u64(0); cmd.u64(0); cmd.u64(0); cmd.u64(6); cmd.u64(0);
      assert.equal(fe.flush(0, cmd.len, stagingOff, 0), "");
      // Pre-finalize program before injecting useProgram/bindTexture/etc. faults so the fault hits
      // the draw-time setter rather than finalizeProgram's setup path.
      if (fault !== "bindFramebuffer" && fault !== "viewport" && fault !== "colorMask" && fault !== "staticPass" && fault !== "clearColor" && fault !== "scissor" && fault !== "scissorEnable") {
        fe.waitIdle(1);
        await flushMicrotasks();
      }
      const before = {
        viewport: fm.stats.viewportCalls.length,
        colorMask: fm.stats.colorMaskCalls.length,
        scissor: fm.stats.scissorCalls.length,
        blendFunc: fm.stats.blendFuncCalls.length,
        clearColor: fm.stats.clearColorCalls.length,
        useProgram: fm.stats.useProgramCalls.length,
        bindRange: fm.stats.bindRangeCalls.length,
        attribPtr: fm.stats.attribPtrCalls,
        attribDiv: fm.stats.attribDivisorCalls,
        staticPass: fm.stats.staticPassCalls,
      };
      fm.throwOnce(fault, `${fault} sentinel`);
      buildPass(seq++);
      assert.match(fe.flush(0, cmd.len, stagingOff, 0), new RegExp(`${fault} sentinel`), fault);
      const retryBefore = {
        viewport: fm.stats.viewportCalls.length,
        colorMask: fm.stats.colorMaskCalls.length,
        scissor: fm.stats.scissorCalls.length,
        blendFunc: fm.stats.blendFuncCalls.length,
        clearColor: fm.stats.clearColorCalls.length,
        useProgram: fm.stats.useProgramCalls.length,
        bindRange: fm.stats.bindRangeCalls.length,
        attribPtr: fm.stats.attribPtrCalls,
        attribDiv: fm.stats.attribDivisorCalls,
        staticPass: fm.stats.staticPassCalls,
      };
      buildPass(seq++);
      assert.equal(fe.flush(0, cmd.len, stagingOff, 0), "", `recovery after ${fault}`);
      if (fault === "viewport") assert.deepEqual(fm.stats.viewportCalls[retryBefore.viewport], [0, 0, 4, 4]);
      if (fault === "colorMask") {
        // resetGLPassState already re-emits colorMask(15) in the failing submit's finally block.
        assert.ok(fm.stats.colorMaskCalls.length > before.colorMask);
        assert.deepEqual(fm.stats.colorMaskCalls[fm.stats.colorMaskCalls.length - 1], [true, true, true, true]);
      }
      if (fault === "scissor") assert.deepEqual(fm.stats.scissorCalls[retryBefore.scissor], [0, 0, 2, 2]);
      if (fault === "blendFunc") assert.deepEqual(fm.stats.blendFuncCalls[retryBefore.blendFunc], [fm.gl.SRC_ALPHA, fm.gl.ONE_MINUS_SRC_ALPHA, fm.gl.ONE, fm.gl.ONE_MINUS_SRC_ALPHA]);
      if (fault === "clearColor") assert.deepEqual(fm.stats.clearColorCalls[retryBefore.clearColor], [0, 0, 0, 1]);
      if (fault === "useProgram") assert.ok(fm.stats.useProgramCalls.slice(retryBefore.useProgram).some((id) => id !== null));
      if (fault === "bindBufferRange") {
        const r = fm.stats.bindRangeCalls[retryBefore.bindRange];
        assert.equal(r.bp, 0);
        assert.equal(r.off, 0);
        assert.equal(r.size, 256);
      }
      if (fault === "vertexAttribPointer") assert.ok(fm.stats.attribPtrCalls > retryBefore.attribPtr);
      if (fault === "vertexAttribDivisor") assert.ok(fm.stats.attribDivisorCalls > retryBefore.attribDiv);
      if (fault === "staticPass") assert.equal(fm.stats.staticPassCalls - retryBefore.staticPass, 5);
      fe.dispose();
      assertAllGLObjectsFreed(fm, `fault_${fault}`);
    }
    // bindSampler sentinel fault using vs_image:fs_image (which binds a real non-null sampler on unit 1).
    {
      const sm = makeMockGL2();
      const se = gl2ExecMod.createWebGL2Executor({
        canvases: new Map([[1, sm.canvas]]),
        getWasmMemory: () => mem,
        shaders: shadersMod,
      });
      se.open(1, makeFakeCB().cb);
      await flushMicrotasks();
      cmd.reset();
      cmd.u8(1); cmd.u64(1); cmd.u64(96); cmd.u64(0x28); cmd.str("vbo");
      cmd.u8(1); cmd.u64(2); cmd.u64(256); cmd.u64(0x48); cmd.str("ubo");
      cmd.u8(2); cmd.u64(3); cmd.u32(2); cmd.u64(0x17); cmd.u32(2); cmd.u32(2); cmd.u32(1); cmd.str("img");
      cmd.u8(2); cmd.u64(4); cmd.u32(4); cmd.u64(0x06); cmd.u32(2); cmd.u32(2); cmd.u32(1); cmd.str("msk");
      cmd.u8(4); cmd.u64(5); cmd.u8(0); cmd.str("smp");
      cmd.u8(3); cmd.u64(6); cmd.u64(3);
      cmd.u8(3); cmd.u64(7); cmd.u64(4);
      cmd.u8(5); cmd.u64(8); cmd.str("wgsl"); cmd.str(shaderCode);
      cmd.u8(6); cmd.u64(9); cmd.u32(2); cmd.str("g0");
      cmd.u32(0); cmd.u64(1); cmd.u8(1); cmd.u8(0); cmd.u8(0);
      cmd.u32(1); cmd.u64(2); cmd.u8(0); cmd.u8(2); cmd.u8(0);
      cmd.u8(6); cmd.u64(10); cmd.u32(2); cmd.str("g1");
      cmd.u32(0); cmd.u64(2); cmd.u8(0); cmd.u8(2); cmd.u8(0);
      cmd.u32(1); cmd.u64(2); cmd.u8(0); cmd.u8(0); cmd.u8(1);
      cmd.u8(7); cmd.u64(11); cmd.u32(2); cmd.str("l"); cmd.u64(9); cmd.u64(10);
      cmd.u8(8); cmd.u64(12); cmd.u64(9); cmd.u32(2); cmd.str("bg0");
      cmd.u32(0); cmd.u64(2); cmd.u64(0); cmd.u64(256); cmd.u64(0); cmd.u64(0);
      cmd.u32(1); cmd.u64(0); cmd.u64(0); cmd.u64(0); cmd.u64(7); cmd.u64(0);
      cmd.u8(8); cmd.u64(13); cmd.u64(10); cmd.u32(2); cmd.str("bg1");
      cmd.u32(0); cmd.u64(0); cmd.u64(0); cmd.u64(0); cmd.u64(6); cmd.u64(0);
      cmd.u32(1); cmd.u64(0); cmd.u64(0); cmd.u64(0); cmd.u64(0); cmd.u64(5);
      encodeCreatePipeline(cmd, 14, 11, 8, 1, shadersMod.PROGRAMS["vs_image:fs_image"]);
      assert.equal(se.flush(0, cmd.len, stagingOff, 0), "");
      const imgPass = (s) => {
        cmd.reset();
        cmd.u8(10); cmd.u64(20);
        cmd.u8(26); cmd.u64(21); cmd.u64(20); cmd.u64(6); cmd.u8(0); cmd.u8(0); cmd.f64(0); cmd.f64(0); cmd.f64(0); cmd.f64(1); cmd.str("sp");
        cmd.u8(27); cmd.u64(21); cmd.u64(14);
        cmd.u8(28); cmd.u64(21); cmd.u32(0); cmd.u64(12);
        cmd.u8(28); cmd.u64(21); cmd.u32(1); cmd.u64(13);
        cmd.u8(29); cmd.u64(21); cmd.u32(0); cmd.u64(1); cmd.u64(0); cmd.u64(-1);
        cmd.u8(31); cmd.u64(21); cmd.u32(6); cmd.u32(1); cmd.u32(0); cmd.u32(0);
        cmd.u8(32); cmd.u64(21);
        cmd.u8(33); cmd.u64(22); cmd.u64(20);
        cmd.u8(34); cmd.u64(22); cmd.u64(s);
      };
      sm.throwOnce("bindSampler", "bindSampler sentinel");
      imgPass(1);
      assert.match(se.flush(0, cmd.len, stagingOff, 0), /bindSampler sentinel/);
      imgPass(2);
      assert.equal(se.flush(0, cmd.len, stagingOff, 0), "");
      se.dispose();
      assertAllGLObjectsFreed(sm, "fault_bindSampler");
    }

    // UNIFORM_BUFFER setBuffer sentinel reset & retry + enable/disable attrib 16-bit full resync.
    {
      const um = makeMockGL2();
      const ue = gl2ExecMod.createWebGL2Executor({
        canvases: new Map([[1, um.canvas]]),
        getWasmMemory: () => mem,
        shaders: shadersMod,
      });
      ue.open(1, makeFakeCB().cb);
      await flushMicrotasks();
      cmd.reset();
      cmd.u8(1); cmd.u64(1); cmd.u64(256); cmd.u64(0x48); cmd.str("ubo_err");
      assert.equal(ue.flush(0, cmd.len, stagingOff, 0), "");
      stagingU8.set([1, 2, 3, 4], 0);
      um.throwOnce("bindBuffer", "ubo bind sentinel");
      assert.match(ue.writeDirect(0, 1, 0, stagingOff, 4, 0, 0), /ubo bind sentinel/);
      const bindBefore = um.stats.bindBufferCalls;
      assert.equal(ue.writeDirect(0, 1, 0, stagingOff, 4, 0, 0), "");
      assert.ok(um.stats.bindBufferCalls > bindBefore);
      ue.dispose();
      assertAllGLObjectsFreed(um, "fault_ubo_set_buffer");
    }
    {
      const am = makeMockGL2();
      const ae = gl2ExecMod.createWebGL2Executor({
        canvases: new Map([[1, am.canvas]]),
        getWasmMemory: () => mem,
        shaders: shadersMod,
      });
      ae.open(1, makeFakeCB().cb);
      await flushMicrotasks();
      cmd.reset();
      cmd.u8(1); cmd.u64(1); cmd.u64(192); cmd.u64(0x28); cmd.str("vbo");
      cmd.u8(1); cmd.u64(2); cmd.u64(256); cmd.u64(0x48); cmd.str("ubo");
      cmd.u8(2); cmd.u64(3); cmd.u32(2); cmd.u64(0x17); cmd.u32(4); cmd.u32(4); cmd.u32(1); cmd.str("rt");
      cmd.u8(2); cmd.u64(4); cmd.u32(4); cmd.u64(0x06); cmd.u32(2); cmd.u32(2); cmd.u32(1); cmd.str("msk");
      cmd.u8(3); cmd.u64(5); cmd.u64(3);
      cmd.u8(3); cmd.u64(6); cmd.u64(4);
      cmd.u8(5); cmd.u64(7); cmd.str("wgsl"); cmd.str(shaderCode);
      cmd.u8(6); cmd.u64(8); cmd.u32(2); cmd.str("g0");
      cmd.u32(0); cmd.u64(1); cmd.u8(1); cmd.u8(0); cmd.u8(0);
      cmd.u32(1); cmd.u64(2); cmd.u8(0); cmd.u8(2); cmd.u8(0);
      cmd.u8(7); cmd.u64(9); cmd.u32(1); cmd.str("l0"); cmd.u64(8);
      encodeCreatePipeline(cmd, 10, 9, 7, 1, shadersMod.PROGRAMS["vs_quad:fs_quad"]); // 6 attrs (0x3f)
      encodeCreatePipeline(cmd, 12, 9, 7, 1, shadersMod.PROGRAMS["vs_shadow:fs_shadow"]); // 4 attrs (0x0f)
      cmd.u8(8); cmd.u64(11); cmd.u64(8); cmd.u32(2); cmd.str("bg0");
      cmd.u32(0); cmd.u64(2); cmd.u64(0); cmd.u64(256); cmd.u64(0); cmd.u64(0);
      cmd.u32(1); cmd.u64(0); cmd.u64(0); cmd.u64(0); cmd.u64(6); cmd.u64(0);
      assert.equal(ae.flush(0, cmd.len, stagingOff, 0), "");

      const drawPipe = (pipeH, s) => {
        cmd.reset();
        cmd.u8(10); cmd.u64(20);
        cmd.u8(26); cmd.u64(21); cmd.u64(20); cmd.u64(5); cmd.u8(0); cmd.u8(0); cmd.f64(0); cmd.f64(0); cmd.f64(0); cmd.f64(1); cmd.str("ap");
        cmd.u8(27); cmd.u64(21); cmd.u64(pipeH);
        cmd.u8(28); cmd.u64(21); cmd.u32(0); cmd.u64(11);
        cmd.u8(29); cmd.u64(21); cmd.u32(0); cmd.u64(1); cmd.u64(0); cmd.u64(-1);
        cmd.u8(31); cmd.u64(21); cmd.u32(6); cmd.u32(1); cmd.u32(0); cmd.u32(0);
        cmd.u8(32); cmd.u64(21);
        cmd.u8(33); cmd.u64(22); cmd.u64(20);
        cmd.u8(34); cmd.u64(22); cmd.u64(s);
      };
      // Fault on enableVertexAttribArray -> enabledAttribMask = -1 -> next draw resyncs all 16 bits (6 en, 10 dis).
      am.throwOnce("enableAttrib", "enableAttrib boom");
      drawPipe(10, 1);
      assert.match(ae.flush(0, cmd.len, stagingOff, 0), /enableAttrib boom/);
      am.stats.enableAttribCalls = 0;
      am.stats.disableAttribCalls = 0;
      drawPipe(10, 2);
      assert.equal(ae.flush(0, cmd.len, stagingOff, 0), "");
      assert.equal(am.stats.enableAttribCalls, 6);
      assert.equal(am.stats.disableAttribCalls, 10);

      // Fault on disableVertexAttribArray when switching 6 -> 4 attrs -> next draw resyncs all 16 bits (4 en, 12 dis).
      am.throwOnce("disableAttrib", "disableAttrib boom");
      drawPipe(12, 3);
      assert.match(ae.flush(0, cmd.len, stagingOff, 0), /disableAttrib boom/);
      am.stats.enableAttribCalls = 0;
      am.stats.disableAttribCalls = 0;
      drawPipe(12, 4);
      assert.equal(ae.flush(0, cmd.len, stagingOff, 0), "");
      assert.equal(am.stats.enableAttribCalls, 4);
      assert.equal(am.stats.disableAttribCalls, 12);
      ae.dispose();
      assertAllGLObjectsFreed(am, "attrib_mask_resync");
    }
    // Faults on scissorDisable, bindReadFramebuffer, bindDrawFramebuffer, pixelStoreUnpack, pixelStorePack.
    const metaOff = 48000;
    const metaDV = new DataView(mem.buffer, metaOff, 40);
    metaDV.setUint32(0, 0, true); metaDV.setUint32(4, 0, true); metaDV.setUint32(8, 0, true);
    metaDV.setUint32(12, 0, true); metaDV.setUint32(16, 0, true);
    metaDV.setUint32(20, 1, true); metaDV.setUint32(24, 1, true); metaDV.setUint32(28, 1, true);
    writeU64(metaDV, 32, 0);
    stagingU8.set([1, 2, 3, 4], 0);
    m.throwOnce("pixelStoreUnpack", "unpack sentinel");
    assert.match(e.writeDirect(1, 3, 0, stagingOff, 4, metaOff, 40), /unpack sentinel/);
    assert.equal(e.writeDirect(1, 3, 0, stagingOff, 4, metaOff, 40), "");

    cmd.reset();
    cmd.u8(2); cmd.u64(40); cmd.u32(2); cmd.u64(0x17); cmd.u32(4); cmd.u32(4); cmd.u32(1); cmd.str("dst");
    cmd.u8(10); cmd.u64(41);
    cmd.u8(24); cmd.u64(41); cmd.u64(3); cmd.u32(0); cmd.u32(0); cmd.u32(0); cmd.u64(40); cmd.u32(0); cmd.u32(0); cmd.u32(0); cmd.u32(2); cmd.u32(2); cmd.u32(1);
    cmd.u8(33); cmd.u64(42); cmd.u64(41);
    cmd.u8(34); cmd.u64(42); cmd.u64(seq++);
    m.throwOnce("bindReadFramebuffer", "readFB sentinel");
    assert.match(e.flush(0, cmd.len, stagingOff, 0), /readFB sentinel/);

    cmd.reset();
    cmd.u8(10); cmd.u64(43);
    cmd.u8(24); cmd.u64(43); cmd.u64(3); cmd.u32(0); cmd.u32(0); cmd.u32(0); cmd.u64(40); cmd.u32(0); cmd.u32(0); cmd.u32(0); cmd.u32(2); cmd.u32(2); cmd.u32(1);
    cmd.u8(33); cmd.u64(44); cmd.u64(43);
    cmd.u8(34); cmd.u64(44); cmd.u64(seq++);
    m.throwOnce("bindDrawFramebuffer", "drawFB sentinel");
    assert.match(e.flush(0, cmd.len, stagingOff, 0), /drawFB sentinel/);

    cmd.reset();
    cmd.u8(10); cmd.u64(45);
    cmd.u8(25); cmd.u64(45); cmd.u64(3); cmd.u32(0); cmd.u32(0); cmd.u32(0); cmd.u64(1); cmd.u64(0); cmd.u32(8); cmd.u32(1); cmd.u32(2); cmd.u32(1); cmd.u32(1);
    cmd.u8(33); cmd.u64(46); cmd.u64(45);
    cmd.u8(34); cmd.u64(46); cmd.u64(seq++);
    m.throwOnce("pixelStorePack", "pack sentinel");
    assert.match(e.flush(0, cmd.len, stagingOff, 0), /pack sentinel/);

    // Release root handles, trigger scissorDisable throw in resetGLPassState, verify heldObjects still released.
    cmd.reset();
    cmd.u8(2); cmd.u64(50); cmd.u32(2); cmd.u64(0x17); cmd.u32(2); cmd.u32(2); cmd.u32(1); cmd.str("tmp_rt");
    cmd.u8(3); cmd.u64(51); cmd.u64(50);
    cmd.u8(10); cmd.u64(52);
    cmd.u8(26); cmd.u64(53); cmd.u64(52); cmd.u64(51); cmd.u8(0); cmd.u8(0); cmd.f64(0); cmd.f64(0); cmd.f64(0); cmd.f64(1); cmd.str("t");
    cmd.u8(30); cmd.u64(53); cmd.u32(0); cmd.u32(0); cmd.u32(1); cmd.u32(1);
    cmd.u8(32); cmd.u64(53);
    cmd.u8(33); cmd.u64(54); cmd.u64(52);
    cmd.u8(12); cmd.u64(50);
    cmd.u8(13); cmd.u64(51);
    assert.equal(e.flush(0, cmd.len, stagingOff, 0), "");
    const texBefore = m.liveCounts().textures;
    m.throwOnce("scissorDisable", "scissorDisable boom");
    cmd.reset();
    cmd.u8(34); cmd.u64(54); cmd.u64(seq++);
    assert.equal(e.flush(0, cmd.len, stagingOff, 0), "");
    assert.equal(m.liveCounts().textures, texBefore - 1);
    e.dispose();
    assertAllGLObjectsFreed(m, "setter_sentinels_and_reset");
  }

  // 4. Incomplete FBO rollback + ensureScratchUBO bufferData throw + destroyHost invalidation of bound objects.
  {
    const m = makeMockGL2({ incompleteFBO: true });
    const e = gl2ExecMod.createWebGL2Executor({
      canvases: new Map([[1, m.canvas]]),
      getWasmMemory: () => mem,
      shaders: shadersMod,
    });
    e.open(1, makeFakeCB().cb);
    await flushMicrotasks();
    cmd.reset();
    cmd.u8(2); cmd.u64(1); cmd.u32(2); cmd.u64(0x17); cmd.u32(2); cmd.u32(2); cmd.u32(1); cmd.str("rt");
    cmd.u8(3); cmd.u64(2); cmd.u64(1);
    cmd.u8(10); cmd.u64(3);
    cmd.u8(26); cmd.u64(4); cmd.u64(3); cmd.u64(2); cmd.u8(0); cmd.u8(0); cmd.f64(0); cmd.f64(0); cmd.f64(0); cmd.f64(1); cmd.str("p");
    assert.match(e.flush(0, cmd.len, stagingOff, 0), /incomplete framebuffer/);
    assert.equal(m.liveCounts().fbos, 0);
    e.dispose();
    assertAllGLObjectsFreed(m, "incomplete_fbo");
  }
  {
    const m = makeMockGL2();
    const e = gl2ExecMod.createWebGL2Executor({
      canvases: new Map([[1, m.canvas]]),
      getWasmMemory: () => mem,
      shaders: shadersMod,
    });
    e.open(1, makeFakeCB().cb);
    await flushMicrotasks();
    cmd.reset();
    cmd.u8(1); cmd.u64(1); cmd.u64(96); cmd.u64(0x28); cmd.str("vbo");
    cmd.u8(1); cmd.u64(2); cmd.u64(1024); cmd.u64(0x48); cmd.str("ubo");
    cmd.u8(2); cmd.u64(3); cmd.u32(2); cmd.u64(0x17); cmd.u32(4); cmd.u32(4); cmd.u32(1); cmd.str("rt");
    cmd.u8(2); cmd.u64(4); cmd.u32(4); cmd.u64(0x06); cmd.u32(2); cmd.u32(2); cmd.u32(1); cmd.str("msk");
    cmd.u8(3); cmd.u64(5); cmd.u64(3);
    cmd.u8(3); cmd.u64(6); cmd.u64(4);
    cmd.u8(5); cmd.u64(7); cmd.str("wgsl"); cmd.str(shaderCode);
    cmd.u8(6); cmd.u64(8); cmd.u32(2); cmd.str("g0");
    cmd.u32(0); cmd.u64(1); cmd.u8(1); cmd.u8(0); cmd.u8(0);
    cmd.u32(1); cmd.u64(2); cmd.u8(0); cmd.u8(2); cmd.u8(0);
    cmd.u8(7); cmd.u64(9); cmd.u32(1); cmd.str("l0"); cmd.u64(8);
    encodeCreatePipeline(cmd, 10, 9, 7, 1, shadersMod.PROGRAMS["vs_quad:fs_quad"]);
    // Unaligned offset=16 triggers ensureScratchUBO; throw on bufferData, then grow scratch UBO to 512 on retry.
    cmd.u8(8); cmd.u64(11); cmd.u64(8); cmd.u32(2); cmd.str("bg_small");
    cmd.u32(0); cmd.u64(2); cmd.u64(16); cmd.u64(64); cmd.u64(0); cmd.u64(0);
    cmd.u32(1); cmd.u64(0); cmd.u64(0); cmd.u64(0); cmd.u64(6); cmd.u64(0);
    cmd.u8(8); cmd.u64(12); cmd.u64(8); cmd.u32(2); cmd.str("bg_grow");
    cmd.u32(0); cmd.u64(2); cmd.u64(16); cmd.u64(512); cmd.u64(0); cmd.u64(0);
    cmd.u32(1); cmd.u64(0); cmd.u64(0); cmd.u64(0); cmd.u64(6); cmd.u64(0);
    assert.equal(e.flush(0, cmd.len, stagingOff, 0), "");

    const submitScratch = (bgH, seq) => {
      cmd.reset();
      cmd.u8(10); cmd.u64(20);
      cmd.u8(26); cmd.u64(21); cmd.u64(20); cmd.u64(5); cmd.u8(0); cmd.u8(0); cmd.f64(0); cmd.f64(0); cmd.f64(0); cmd.f64(1); cmd.str("p");
      cmd.u8(27); cmd.u64(21); cmd.u64(10);
      cmd.u8(28); cmd.u64(21); cmd.u32(0); cmd.u64(bgH);
      cmd.u8(29); cmd.u64(21); cmd.u32(0); cmd.u64(1); cmd.u64(0); cmd.u64(-1);
      cmd.u8(31); cmd.u64(21); cmd.u32(6); cmd.u32(1); cmd.u32(0); cmd.u32(0);
      cmd.u8(32); cmd.u64(21);
      cmd.u8(33); cmd.u64(22); cmd.u64(20);
      cmd.u8(34); cmd.u64(22); cmd.u64(seq);
    };
    m.throwOnce("bufferData", "scratch grow boom");
    submitScratch(11, 1);
    assert.match(e.flush(0, cmd.len, stagingOff, 0), /scratch grow boom/);
    submitScratch(11, 2);
    assert.equal(e.flush(0, cmd.len, stagingOff, 0), "");
    const rangesAfterSmall = m.stats.bindRangeCalls.length;
    submitScratch(12, 3); // triggers scratch grow -> invalidates uboSlots -> must re-bindBufferRange with size>=512
    assert.equal(e.flush(0, cmd.len, stagingOff, 0), "");
    assert.equal(m.stats.bindRangeCalls.length, rangesAfterSmall + 1);
    assert.equal(m.stats.bindRangeCalls[m.stats.bindRangeCalls.length - 1].size, 512);
    e.dispose();
    assertAllGLObjectsFreed(m, "scratch_ubo_grow_invalidate");
  }

  // 5. destroyHost invalidates currently bound buffer, texture, fbo, sampler, and program mirrors.
  {
    const dm = makeMockGL2();
    const de = gl2ExecMod.createWebGL2Executor({
      canvases: new Map([[1, dm.canvas]]),
      getWasmMemory: () => mem,
      shaders: shadersMod,
    });
    de.open(1, makeFakeCB().cb);
    await flushMicrotasks();
    cmd.reset();
    cmd.u8(1); cmd.u64(1); cmd.u64(96); cmd.u64(0x28); cmd.str("vbo");
    cmd.u8(1); cmd.u64(2); cmd.u64(256); cmd.u64(0x48); cmd.str("ubo");
    cmd.u8(2); cmd.u64(3); cmd.u32(2); cmd.u64(0x17); cmd.u32(4); cmd.u32(4); cmd.u32(1); cmd.str("img");
    cmd.u8(2); cmd.u64(4); cmd.u32(4); cmd.u64(0x06); cmd.u32(2); cmd.u32(2); cmd.u32(1); cmd.str("msk");
    cmd.u8(4); cmd.u64(5); cmd.u8(0); cmd.str("smp");
    cmd.u8(3); cmd.u64(6); cmd.u64(3);
    cmd.u8(3); cmd.u64(7); cmd.u64(4);
    cmd.u8(5); cmd.u64(8); cmd.str("wgsl"); cmd.str(shaderCode);
    cmd.u8(6); cmd.u64(9); cmd.u32(2); cmd.str("g0");
    cmd.u32(0); cmd.u64(1); cmd.u8(1); cmd.u8(0); cmd.u8(0);
    cmd.u32(1); cmd.u64(2); cmd.u8(0); cmd.u8(2); cmd.u8(0);
    cmd.u8(6); cmd.u64(10); cmd.u32(2); cmd.str("g1");
    cmd.u32(0); cmd.u64(2); cmd.u8(0); cmd.u8(2); cmd.u8(0);
    cmd.u32(1); cmd.u64(2); cmd.u8(0); cmd.u8(0); cmd.u8(1);
    cmd.u8(7); cmd.u64(11); cmd.u32(2); cmd.str("l"); cmd.u64(9); cmd.u64(10);
    cmd.u8(8); cmd.u64(12); cmd.u64(9); cmd.u32(2); cmd.str("bg0");
    cmd.u32(0); cmd.u64(2); cmd.u64(0); cmd.u64(256); cmd.u64(0); cmd.u64(0);
    cmd.u32(1); cmd.u64(0); cmd.u64(0); cmd.u64(0); cmd.u64(7); cmd.u64(0);
    cmd.u8(8); cmd.u64(13); cmd.u64(10); cmd.u32(2); cmd.str("bg1");
    cmd.u32(0); cmd.u64(0); cmd.u64(0); cmd.u64(0); cmd.u64(6); cmd.u64(0);
    cmd.u32(1); cmd.u64(0); cmd.u64(0); cmd.u64(0); cmd.u64(0); cmd.u64(5);
    encodeCreatePipeline(cmd, 14, 11, 8, 1, shadersMod.PROGRAMS["vs_image:fs_image"]);
    cmd.u8(10); cmd.u64(20);
    cmd.u8(26); cmd.u64(21); cmd.u64(20); cmd.u64(6); cmd.u8(0); cmd.u8(0); cmd.f64(0); cmd.f64(0); cmd.f64(0); cmd.f64(1); cmd.str("dh");
    cmd.u8(27); cmd.u64(21); cmd.u64(14);
    cmd.u8(28); cmd.u64(21); cmd.u32(0); cmd.u64(12);
    cmd.u8(28); cmd.u64(21); cmd.u32(1); cmd.u64(13);
    cmd.u8(29); cmd.u64(21); cmd.u32(0); cmd.u64(1); cmd.u64(0); cmd.u64(-1);
    cmd.u8(31); cmd.u64(21); cmd.u32(6); cmd.u32(1); cmd.u32(0); cmd.u32(0);
    cmd.u8(32); cmd.u64(21);
    cmd.u8(33); cmd.u64(22); cmd.u64(20);
    cmd.u8(34); cmd.u64(22); cmd.u64(1);
    assert.equal(de.flush(0, cmd.len, stagingOff, 0), "");

    // Re-bind then release root handles with resetGLPassState partially blocked so objects stay
    // mirrored as bound when destroyHost runs.
    const bbBefore = dm.stats.bindBufferCalls;
    cmd.reset();
    cmd.u8(18); cmd.u64(12);
    cmd.u8(18); cmd.u64(13);
    cmd.u8(13); cmd.u64(6);
    cmd.u8(13); cmd.u64(7);
    cmd.u8(11); cmd.u64(2); // ubo still in glState.uniformBuffer & glState.uboSlots[0]
    cmd.u8(11); cmd.u64(1); // vbo still in glState.attribPtr[0..5]
    cmd.u8(12); cmd.u64(3); // img + fbo
    cmd.u8(12); cmd.u64(4); // msk
    cmd.u8(14); cmd.u64(5); // sampler
    cmd.u8(19); cmd.u64(14); // program
    assert.equal(de.flush(0, cmd.len, stagingOff, 0), "");
    assert.ok(dm.stats.bindBufferCalls > bbBefore);
    assert.equal(dm.liveCounts().buffers, 0);
    assert.equal(dm.liveCounts().textures, 0);
    assert.equal(dm.liveCounts().fbos, 0);
    assert.equal(dm.liveCounts().samplers, 0);
    assert.equal(dm.liveCounts().programs, 0);
    de.dispose();
    assertAllGLObjectsFreed(dm, "destroy_host_invalidate");
  }
}

async function testExtraByBindingSlowPaths(gl2ExecMod, shadersMod) {
  const mem = { buffer: new ArrayBuffer(131072) };
  const cmd = makeCmdWriter(mem);
  const stagingOff = 65536;
  const wgslSrc = fs.readFileSync(path.join(REPO_ROOT, "internal/gpu/pipeline.go"), "utf8");
  const startTok = "const shaderSource = `";
  const sIdx = wgslSrc.indexOf(startTok) + startTok.length;
  const shaderCode = wgslSrc.slice(sIdx, wgslSrc.indexOf("`", sIdx));

  const customShaders = {
    EXPECTED_WGSL_SHA256: shadersMod.EXPECTED_WGSL_SHA256,
    sha256Hex: shadersMod.sha256Hex,
    PROGRAMS: {
      "vs_extra:fs_extra": {
        key: "vs_extra:fs_extra",
        vertexEntry: "vs_extra",
        fragmentEntry: "fs_extra",
        vertexGLSL: "#version 300 es\nvoid main(){}",
        fragmentGLSL: "#version 300 es\nvoid main(){}",
        fbFlipUniform: "u_fb_flip",
        uniformBlocks: [
          { group: 0, binding: 15, blockName: "B15", bindingPoint: 0, minByteSize: 16 },
          { group: 0, binding: 16, blockName: "B16", bindingPoint: 1, minByteSize: 16 },
        ],
        samplers: [
          { group: 0, binding: 17, samplerGroup: -1, samplerBinding: -1, uniformName: "t17", textureUnit: 0, needsSampler: false },
        ],
        vertexAttribs: [
          { location: 0, offset: 0, stride: 16 },
        ],
      },
    },
  };

  const m = makeMockGL2();
  const fb = makeFakeCB();
  const e = gl2ExecMod.createWebGL2Executor({
    canvases: new Map([[1, m.canvas]]),
    getWasmMemory: () => mem,
    shaders: customShaders,
  });
  e.open(1, fb.cb);
  await flushMicrotasks();

  cmd.reset();
  cmd.u8(1); cmd.u64(1); cmd.u64(16); cmd.u64(0x28); cmd.str("vbo");
  cmd.u8(1); cmd.u64(2); cmd.u64(256); cmd.u64(0x48); cmd.str("ubo15");
  cmd.u8(1); cmd.u64(3); cmd.u64(256); cmd.u64(0x48); cmd.str("ubo16");
  cmd.u8(1); cmd.u64(11); cmd.u64(256); cmd.u64(0x48); cmd.str("ubo15_dup");
  cmd.u8(2); cmd.u64(4); cmd.u32(2); cmd.u64(0x17); cmd.u32(2); cmd.u32(2); cmd.u32(1); cmd.str("rt");
  cmd.u8(3); cmd.u64(5); cmd.u64(4);
  cmd.u8(5); cmd.u64(6); cmd.str("wgsl"); cmd.str(shaderCode);
  // BGL includes binding 15 (inline) + duplicate 15, binding 16 (extraByBinding) + duplicate 16, and binding 17.
  cmd.u8(6); cmd.u64(7); cmd.u32(5); cmd.str("g0");
  cmd.u32(15); cmd.u64(1); cmd.u8(1); cmd.u8(0); cmd.u8(0);
  cmd.u32(15); cmd.u64(1); cmd.u8(0); cmd.u8(0); cmd.u8(0); // duplicate must NOT overwrite first-wins (<16)
  cmd.u32(16); cmd.u64(1); cmd.u8(1); cmd.u8(0); cmd.u8(0);
  cmd.u32(16); cmd.u64(1); cmd.u8(0); cmd.u8(0); cmd.u8(0); // duplicate must NOT overwrite first-wins (>=16)
  cmd.u32(17); cmd.u64(2); cmd.u8(0); cmd.u8(2); cmd.u8(0);
  cmd.u8(7); cmd.u64(8); cmd.u32(1); cmd.str("l0"); cmd.u64(7);
  encodeCreatePipeline(cmd, 9, 8, 6, 1, customShaders.PROGRAMS["vs_extra:fs_extra"]);
  cmd.u8(8); cmd.u64(10); cmd.u64(7); cmd.u32(5); cmd.str("bg0");
  cmd.u32(15); cmd.u64(2); cmd.u64(0); cmd.u64(256); cmd.u64(0); cmd.u64(0);
  cmd.u32(15); cmd.u64(11); cmd.u64(0); cmd.u64(256); cmd.u64(0); cmd.u64(0); // duplicate ignored (first-wins <16)
  cmd.u32(16); cmd.u64(3); cmd.u64(0); cmd.u64(256); cmd.u64(0); cmd.u64(0);
  cmd.u32(16); cmd.u64(2); cmd.u64(0); cmd.u64(256); cmd.u64(0); cmd.u64(0); // duplicate ignored (first-wins >=16)
  cmd.u32(17); cmd.u64(0); cmd.u64(0); cmd.u64(0); cmd.u64(5); cmd.u64(0);
  cmd.u8(10); cmd.u64(20);
  cmd.u8(26); cmd.u64(21); cmd.u64(20); cmd.u64(5); cmd.u8(0); cmd.u8(0); cmd.f64(0); cmd.f64(0); cmd.f64(0); cmd.f64(1); cmd.str("p");
  cmd.u8(27); cmd.u64(21); cmd.u64(9);
  cmd.u8(28); cmd.u64(21); cmd.u32(0); cmd.u64(10);
  cmd.u8(29); cmd.u64(21); cmd.u32(0); cmd.u64(1); cmd.u64(0); cmd.u64(-1);
  cmd.u8(31); cmd.u64(21); cmd.u32(6); cmd.u32(1); cmd.u32(0); cmd.u32(0);
  cmd.u8(32); cmd.u64(21);
  cmd.u8(33); cmd.u64(22); cmd.u64(20);
  // Release bindGroup before submit to verify OP_RELEASE_BIND_GROUP preserves immutable binding indices.
  cmd.u8(18); cmd.u64(10);
  cmd.u8(34); cmd.u64(22); cmd.u64(1);
  assert.equal(e.flush(0, cmd.len, stagingOff, 0), "");
  assert.equal(m.stats.drawCalls, 1);
  assert.equal(m.stats.bindRangeCalls.length, 2);
  // First-wins check: bp 0 binds ubo15 (id 3), bp 1 binds ubo16 (id 4) — not duplicates ubo15_dup / ubo15.
  assert.equal(m.stats.bindRangeCalls[0].bp, 0);
  assert.equal(m.stats.bindRangeCalls[1].bp, 1);
  assert.notEqual(m.stats.bindRangeCalls[0].id, m.stats.bindRangeCalls[1].id);
  const firstBufID = m.stats.bindRangeCalls[0].id;
  assert.equal(m.stats.bindRangeCalls[1].id, firstBufID + 1);
  // Reverse order first-wins validation check (invalid bufType=0 before valid bufType=1) for both 15 and 16.
  cmd.reset();
  cmd.u8(6); cmd.u64(40); cmd.u32(4); cmd.str("g0_bad_first15");
  cmd.u32(15); cmd.u64(1); cmd.u8(0); cmd.u8(0); cmd.u8(0);
  cmd.u32(15); cmd.u64(1); cmd.u8(1); cmd.u8(0); cmd.u8(0);
  cmd.u32(16); cmd.u64(1); cmd.u8(1); cmd.u8(0); cmd.u8(0);
  cmd.u32(17); cmd.u64(2); cmd.u8(0); cmd.u8(2); cmd.u8(0);
  cmd.u8(7); cmd.u64(41); cmd.u32(1); cmd.str("l0_bad_first15"); cmd.u64(40);
  encodeCreatePipeline(cmd, 42, 41, 6, 1, customShaders.PROGRAMS["vs_extra:fs_extra"]);
  assert.match(e.flush(0, cmd.len, stagingOff, 0), /missing uniform binding \(0,15\)/);
  cmd.reset();
  cmd.u8(6); cmd.u64(50); cmd.u32(4); cmd.str("g0_bad_first16");
  cmd.u32(15); cmd.u64(1); cmd.u8(1); cmd.u8(0); cmd.u8(0);
  cmd.u32(16); cmd.u64(1); cmd.u8(0); cmd.u8(0); cmd.u8(0);
  cmd.u32(16); cmd.u64(1); cmd.u8(1); cmd.u8(0); cmd.u8(0);
  cmd.u32(17); cmd.u64(2); cmd.u8(0); cmd.u8(2); cmd.u8(0);
  cmd.u8(7); cmd.u64(51); cmd.u32(1); cmd.str("l0_bad_first16"); cmd.u64(50);
  encodeCreatePipeline(cmd, 52, 51, 6, 1, customShaders.PROGRAMS["vs_extra:fs_extra"]);
  assert.match(e.flush(0, cmd.len, stagingOff, 0), /missing uniform binding \(0,16\)/);
  // Missing >=16 binding when extraByBinding === null fails closed in validatePipelineMetadata.
  cmd.reset();
  cmd.u8(6); cmd.u64(30); cmd.u32(1); cmd.str("g0_only15");
  cmd.u32(15); cmd.u64(1); cmd.u8(1); cmd.u8(0); cmd.u8(0);
  cmd.u8(7); cmd.u64(31); cmd.u32(1); cmd.str("l0_only15"); cmd.u64(30);
  encodeCreatePipeline(cmd, 32, 31, 6, 1, customShaders.PROGRAMS["vs_extra:fs_extra"]);
  assert.match(e.flush(0, cmd.len, stagingOff, 0), /missing uniform binding/);
  e.dispose();
  assertAllGLObjectsFreed(m, "extra_by_binding");
}

async function testSurfaceColorSpaceContracts(gpuExecMod, gl2ExecMod, shadersMod) {
  const mem = new WebAssembly.Memory({ initial: 2 });
  const syncArgOff = 32768;
  const syncOutOff = 33024;
  const syncArgDV = new DataView(mem.buffer, syncArgOff, 64);
  const syncOutDV = new DataView(mem.buffer, syncOutOff, 128);
  const writeU64 = (dv, off, v) => {
    dv.setUint32(off, v >>> 0, true);
    dv.setUint32(off + 4, Math.floor(v / 0x100000000) >>> 0, true);
  };
  const writeConfigure = (surfH, fmt, alpha, usage, w, h, cs) => {
    writeU64(syncArgDV, 0, surfH);
    syncArgDV.setUint32(8, fmt, true);
    syncArgDV.setUint32(12, alpha, true);
    writeU64(syncArgDV, 16, usage);
    syncArgDV.setUint32(24, w, true);
    syncArgDV.setUint32(28, h, true);
    syncArgDV.setUint32(32, cs, true);
  };
  const makeFakeCB = () => {
    const async = [];
    return {
      async,
      cb: {
        onSubmitDone() {},
        onMapDone() {},
        onDeviceEvent() {},
        onAsyncResult(id, ok, payload) { async.push({ id, ok, payload }); },
      },
    };
  };
  const flushMicrotasks = () => new Promise((r) => setImmediate(r));

  // 1. WebGPU Display P3 switching, throw rollback (lastValidConfig), readback mismatch rollback,
  // and double failure (SYNC_CONFIG_RECOVERY_FAILED = 2).
  const prevNavDesc = Object.getOwnPropertyDescriptor(globalThis, "navigator");
  let mode = "ok";
  let widthWrites = 0;
  let heightWrites = 0;
  let _w = 0;
  let _h = 0;
  let activeCfg = null;
  let configured = false;
  let failRestore = false;
  let configureCalls = 0;
  const fakeCanvas = {
    get width() { return _w; },
    set width(v) { widthWrites += 1; _w = v; },
    get height() { return _h; },
    set height(v) { heightWrites += 1; _h = v; },
    getContext(kind) {
      if (kind !== "webgpu") return null;
      return {
        configure(cfg) {
          configureCalls += 1;
          if (mode === "throw_p3" && cfg.colorSpace === "display-p3") {
            // Simulate Gecko/WebKit/Blink wiping existing config before throwing.
            configured = false;
            activeCfg = null;
            throw new Error("display-p3 rejected");
          }
          if (failRestore && cfg.colorSpace === "srgb") {
            configured = false;
            activeCfg = null;
            throw new Error("restore failed");
          }
          configured = true;
          activeCfg = { ...cfg };
        },
        getConfiguration() {
          if (!configured || !activeCfg) return null;
          if (mode === "mismatch_p3" && activeCfg.colorSpace === "display-p3") {
            return { ...activeCfg, colorSpace: "srgb" };
          }
          return { ...activeCfg };
        },
        unconfigure() {
          configured = false;
          activeCfg = null;
        },
        getCurrentTexture() {
          if (!configured) throw new Error("not configured");
          return { createView: () => ({}) };
        },
      };
    },
  };
  const fakeGPU = {
    requestAdapter: async () => ({
      info: { device: "mock", architecture: "mock", description: "mock" },
      requestDevice: async () => ({
        limits: { maxTextureDimension2D: 8192 },
        queue: { onSubmittedWorkDone: async () => {}, submit() {} },
        addEventListener() {},
        removeEventListener() {},
        destroy() {},
      }),
    }),
    getPreferredCanvasFormat: () => "bgra8unorm",
  };
  Object.defineProperty(globalThis, "navigator", { value: { gpu: fakeGPU }, configurable: true });
  try {
    const exec = gpuExecMod.createGPUExecutor({
      canvases: new Map([[1, fakeCanvas]]),
      getWasmMemory: () => mem,
      supportsDisplayP3: true,
      supportsExtendedLinearSRGB: false,
    });
    const fb = makeFakeCB();
    exec.open(1, fb.cb);
    await flushMicrotasks();
    await flushMicrotasks();
    assert.equal(fb.async[0].ok, true);

    writeU64(syncArgDV, 0, 10); writeU64(syncArgDV, 8, 1);
    assert.equal(exec.syncCall(1, syncArgOff, 16, syncOutOff, 128), 0);

    // Capabilities encode 3 sections: [bgra8unorm][opaque][srgb, display-p3].
    writeU64(syncArgDV, 0, 10);
    const capsLen = exec.syncCall(2, syncArgOff, 8, syncOutOff, 128);
    assert.equal(capsLen, 28);
    assert.equal(syncOutDV.getUint32(16, true), 2);
    assert.equal(syncOutDV.getUint32(20, true), 0);
    assert.equal(syncOutDV.getUint32(24, true), 1);

    // Short 32B configure arg rejected.
    assert.ok(exec.syncCall(3, syncArgOff, 32, syncOutOff, 128) < 0);

    // Initial sRGB configure succeeds.
    writeConfigure(10, 3, 1, 0x10, 100, 80, 0);
    assert.equal(exec.syncCall(3, syncArgOff, 36, syncOutOff, 128), 0);
    assert.equal(activeCfg.colorSpace, "srgb");

    // Switching to Display P3 at unchanged size must not rewrite canvas.width/height.
    const ww = widthWrites;
    const hw = heightWrites;
    writeConfigure(10, 3, 1, 0x10, 100, 80, 1);
    assert.equal(exec.syncCall(3, syncArgOff, 36, syncOutOff, 128), 0);
    assert.equal(activeCfg.colorSpace, "display-p3");
    assert.equal(widthWrites, ww);
    assert.equal(heightWrites, hw);

    // Back to sRGB.
    writeConfigure(10, 3, 1, 0x10, 100, 80, 0);
    assert.equal(exec.syncCall(3, syncArgOff, 36, syncOutOff, 128), 0);
    assert.equal(activeCfg.colorSpace, "srgb");

    // Throw during Display P3 switch restores lastValidConfig and keeps next getCurrentTexture working.
    mode = "throw_p3";
    const beforeCalls = configureCalls;
    writeConfigure(10, 3, 1, 0x10, 100, 80, 1);
    const rejLen = exec.syncCall(3, syncArgOff, 36, syncOutOff, 128);
    assert.ok(rejLen >= 4, `expected non-fatal rejection code, got ${rejLen}`);
    assert.equal(syncOutDV.getUint32(0, true), 1); // SYNC_CONFIG_REJECTED
    assert.equal(configureCalls, beforeCalls + 2); // failed p3 + restored lastValidConfig
    assert.equal(configured, true);
    assert.equal(activeCfg.colorSpace, "srgb");
    writeU64(syncArgDV, 0, 10); writeU64(syncArgDV, 8, 99);
    assert.equal(exec.syncCall(5, syncArgOff, 16, syncOutOff, 128), 4);

    // Readback mismatch during Display P3 switch also restores lastValidConfig cleanly.
    mode = "mismatch_p3";
    writeConfigure(10, 3, 1, 0x10, 100, 80, 1);
    const misLen = exec.syncCall(3, syncArgOff, 36, syncOutOff, 128);
    assert.ok(misLen >= 4);
    assert.equal(syncOutDV.getUint32(0, true), 1); // SYNC_CONFIG_REJECTED
    assert.equal(configured, true);
    assert.equal(activeCfg.colorSpace, "srgb");

    // Double failure (new config throws AND restore fails) returns SYNC_CONFIG_RECOVERY_FAILED = 2.
    mode = "throw_p3";
    failRestore = true;
    writeConfigure(10, 3, 1, 0x10, 100, 80, 1);
    const recLen = exec.syncCall(3, syncArgOff, 36, syncOutOff, 128);
    assert.ok(recLen >= 4);
    assert.equal(syncOutDV.getUint32(0, true), 2); // SYNC_CONFIG_RECOVERY_FAILED
    assert.equal(configured, false);

    // After Defense 3 (configured=false, lastValidConfig!=null), unknown colorSpace returns 2,
    // and failing same-color retry/restore also returns 2 (never throws to poison Device).
    writeConfigure(10, 3, 1, 0x10, 100, 80, 2);
    const unkRecLen = exec.syncCall(3, syncArgOff, 36, syncOutOff, 128);
    assert.ok(unkRecLen >= 4);
    assert.equal(syncOutDV.getUint32(0, true), 2); // SYNC_CONFIG_RECOVERY_FAILED
    writeConfigure(10, 3, 1, 0x10, 100, 80, 0);
    const retryFailLen = exec.syncCall(3, syncArgOff, 36, syncOutOff, 128);
    assert.ok(retryFailLen >= 4);
    assert.equal(syncOutDV.getUint32(0, true), 2); // SYNC_CONFIG_RECOVERY_FAILED
    assert.equal(configured, false);

    // Restore works again once driver stops failing; then same-color resize failure rolls back size & config.
    failRestore = false;
    mode = "ok";
    writeConfigure(10, 3, 1, 0x10, 100, 80, 0);
    assert.equal(exec.syncCall(3, syncArgOff, 36, syncOutOff, 128), 0);
    assert.equal(configured, true);
    let failResize120 = true;
    const origCtxFn = fakeCanvas.getContext.bind(fakeCanvas);
    const innerCtx = origCtxFn("webgpu");
    const wrappedCanvas = {
      get width() { return fakeCanvas.width; },
      set width(v) { fakeCanvas.width = v; },
      get height() { return fakeCanvas.height; },
      set height(v) { fakeCanvas.height = v; },
      getContext(kind) {
        if (kind !== "webgpu") return null;
        return {
          ...innerCtx,
          configure(cfg) {
            if (failResize120 && fakeCanvas.width === 120 && fakeCanvas.height === 90) {
              configured = false;
              activeCfg = null;
              throw new Error("resize configure failed");
            }
            return innerCtx.configure(cfg);
          },
        };
      },
    };
    const execR = gpuExecMod.createGPUExecutor({
      canvases: new Map([[1, wrappedCanvas]]),
      getWasmMemory: () => mem,
      supportsDisplayP3: async () => true,
    });
    const fbR = makeFakeCB();
    execR.open(2, fbR.cb);
    await flushMicrotasks();
    await flushMicrotasks();
    assert.equal(fbR.async[0].ok, true);
    writeU64(syncArgDV, 0, 11); writeU64(syncArgDV, 8, 1);
    assert.equal(execR.syncCall(1, syncArgOff, 16, syncOutOff, 128), 0);
    // Unconfigured unknown colorSpace returns 1 without throwing.
    writeConfigure(11, 3, 1, 0x10, 100, 80, 2);
    const unkInitLen = execR.syncCall(3, syncArgOff, 36, syncOutOff, 128);
    assert.ok(unkInitLen >= 4);
    assert.equal(syncOutDV.getUint32(0, true), 1); // SYNC_CONFIG_REJECTED
    // Unconfigured deferred DisplayP3 failure restores canvas size and returns 1 (never throws).
    mode = "throw_p3";
    _w = 50; _h = 40;
    writeConfigure(11, 3, 1, 0x10, 120, 90, 1);
    const initP3Len = execR.syncCall(3, syncArgOff, 36, syncOutOff, 128);
    assert.ok(initP3Len >= 4);
    assert.equal(syncOutDV.getUint32(0, true), 1); // SYNC_CONFIG_REJECTED
    assert.equal(configured, false);
    assert.equal(_w, 50);
    assert.equal(_h, 40);
    // Initial sRGB failure still throws (negative code) for failConfigure compatibility.
    writeConfigure(11, 3, 1, 0x10, 120, 90, 0);
    assert.ok(execR.syncCall(3, syncArgOff, 36, syncOutOff, 128) < 0);
    // Valid initial sRGB, then same-color resize failure restores old 100x80 and lastValidConfig.
    mode = "ok";
    failResize120 = false;
    writeConfigure(11, 3, 1, 0x10, 100, 80, 0);
    assert.equal(execR.syncCall(3, syncArgOff, 36, syncOutOff, 128), 0);
    failResize120 = true;
    writeConfigure(11, 3, 1, 0x10, 120, 90, 0);
    const resFailLen = execR.syncCall(3, syncArgOff, 36, syncOutOff, 128);
    assert.ok(resFailLen >= 4);
    assert.equal(syncOutDV.getUint32(0, true), 1); // SYNC_CONFIG_REJECTED
    assert.equal(_w, 100);
    assert.equal(_h, 80);
    assert.equal(configured, true);
    assert.equal(activeCfg.colorSpace, "srgb");
    execR.dispose();

    exec.dispose();

    // Async OffscreenCanvas probe with pushErrorScope/popErrorScope isolation:
    // validation error degrades to [srgb] with zero uncapturederror events.
    const prevOffscreenDesc = Object.getOwnPropertyDescriptor(globalThis, "OffscreenCanvas");
    let probeScopeErr = { message: "invalid colorSpace" };
    let probeRejectExtended = false;
    let probeDropToneMode = false;
    let uncapturedCount = 0;
    let scopeBalance = 0;
    let devUncapturedListener = null;
    Object.defineProperty(globalThis, "OffscreenCanvas", {
      configurable: true,
      value: class FakeOffscreenCanvas {
        getContext(kind) {
          if (kind !== "webgpu") return null;
          let pCfg = null;
          return {
            configure(cfg) {
              if (probeRejectExtended && cfg.colorSpace === "srgb-linear") {
                throw new TypeError("srgb-linear not supported");
              }
              pCfg = { ...cfg };
              // Mirror W3C WebGPU: emit uncapturederror if no validation scope is active.
              if (probeScopeErr && scopeBalance === 0 && devUncapturedListener) {
                devUncapturedListener({ error: probeScopeErr });
              }
            },
            getConfiguration() {
              if (!pCfg) return null;
              if (probeDropToneMode && pCfg.colorSpace === "srgb-linear") {
                return { ...pCfg, toneMapping: { mode: "standard" } };
              }
              return { ...pCfg };
            },
            unconfigure() { pCfg = null; },
          };
        }
      },
    });
    const prevGPU = fakeGPU.requestAdapter;
    fakeGPU.requestAdapter = async () => ({
      info: { device: "mock", architecture: "mock", description: "mock" },
      requestDevice: async () => ({
        limits: { maxTextureDimension2D: 8192 },
        queue: { onSubmittedWorkDone: async () => {}, submit() {} },
        pushErrorScope() { scopeBalance += 1; },
        popErrorScope: async () => { scopeBalance -= 1; return probeScopeErr; },
        addEventListener(name, fn) {
          if (name === "uncapturederror") {
            devUncapturedListener = (ev) => {
              uncapturedCount += 1;
              fn(ev);
            };
          }
        },
        removeEventListener() {},
        destroy() {},
      }),
    });
    try {
      const execScopeErr = gpuExecMod.createGPUExecutor({
        canvases: new Map([[1, fakeCanvas]]),
        getWasmMemory: () => mem,
      });
      const fbSE = makeFakeCB();
      execScopeErr.open(3, fbSE.cb);
      await flushMicrotasks();
      await flushMicrotasks();
      assert.equal(fbSE.async[0].ok, true);
      assert.equal(scopeBalance, 0);
      assert.equal(uncapturedCount, 0);
      writeU64(syncArgDV, 0, 12); writeU64(syncArgDV, 8, 1);
      assert.equal(execScopeErr.syncCall(1, syncArgOff, 16, syncOutOff, 128), 0);
      writeU64(syncArgDV, 0, 12);
      assert.equal(execScopeErr.syncCall(2, syncArgOff, 8, syncOutOff, 128), 24);
      assert.equal(syncOutDV.getUint32(16, true), 1); // degraded to [srgb]
      execScopeErr.dispose();

      // Default Chromium without srgb-linear: P3 succeeds, extended linear sRGB rejected -> [bgra8][opaque][srgb, display-p3].
      probeScopeErr = null;
      probeRejectExtended = true;
      const execScopeNoHDR = gpuExecMod.createGPUExecutor({
        canvases: new Map([[1, fakeCanvas]]),
        getWasmMemory: () => mem,
      });
      const fbSO = makeFakeCB();
      execScopeNoHDR.open(4, fbSO.cb);
      await flushMicrotasks();
      await flushMicrotasks();
      assert.equal(fbSO.async[0].ok, true);
      assert.equal(scopeBalance, 0);
      writeU64(syncArgDV, 0, 13); writeU64(syncArgDV, 8, 1);
      assert.equal(execScopeNoHDR.syncCall(1, syncArgOff, 16, syncOutOff, 128), 0);
      writeU64(syncArgDV, 0, 13);
      assert.equal(execScopeNoHDR.syncCall(2, syncArgOff, 8, syncOutOff, 128), 28);
      assert.equal(syncOutDV.getUint32(0, true), 1); // [bgra8unorm]
      assert.equal(syncOutDV.getUint32(16, true), 2); // [srgb, display-p3]
      execScopeNoHDR.dispose();

      // If srgb-linear configures but toneMapping.mode stays "standard", HDR probe must degrade cleanly.
      probeRejectExtended = false;
      probeDropToneMode = true;
      const execToneDrop = gpuExecMod.createGPUExecutor({
        canvases: new Map([[1, fakeCanvas]]),
        getWasmMemory: () => mem,
      });
      const fbTD = makeFakeCB();
      execToneDrop.open(5, fbTD.cb);
      await flushMicrotasks();
      await flushMicrotasks();
      assert.equal(fbTD.async[0].ok, true);
      writeU64(syncArgDV, 0, 14); writeU64(syncArgDV, 8, 1);
      assert.equal(execToneDrop.syncCall(1, syncArgOff, 16, syncOutOff, 128), 0);
      writeU64(syncArgDV, 0, 14);
      assert.equal(execToneDrop.syncCall(2, syncArgOff, 8, syncOutOff, 128), 28);
      execToneDrop.dispose();

      // Real srgb-linear + toneMapping: "extended" probe succeeds -> [bgra8, rgba16f][opaque][srgb, display-p3, srgb-linear].
      probeDropToneMode = false;
      const execScopeHDR = gpuExecMod.createGPUExecutor({
        canvases: new Map([[1, fakeCanvas]]),
        getWasmMemory: () => mem,
      });
      const fbHDR = makeFakeCB();
      execScopeHDR.open(6, fbHDR.cb);
      await flushMicrotasks();
      await flushMicrotasks();
      assert.equal(fbHDR.async[0].ok, true);
      assert.equal(scopeBalance, 0);
      writeU64(syncArgDV, 0, 15); writeU64(syncArgDV, 8, 1);
      assert.equal(execScopeHDR.syncCall(1, syncArgOff, 16, syncOutOff, 128), 0);
      writeU64(syncArgDV, 0, 15);
      assert.equal(execScopeHDR.syncCall(2, syncArgOff, 8, syncOutOff, 128), 36);
      assert.equal(syncOutDV.getUint32(0, true), 2); // [bgra8unorm, rgba16float]
      assert.equal(syncOutDV.getUint32(4, true), 3); // FORMAT_BGRA8UNORM
      assert.equal(syncOutDV.getUint32(8, true), 5); // FORMAT_RGBA16FLOAT
      assert.equal(syncOutDV.getUint32(20, true), 3); // [srgb, display-p3, srgb-linear]
      assert.equal(syncOutDV.getUint32(32, true), 2); // COLOR_SPACE_EXTENDED_LINEAR_SRGB
      execScopeHDR.dispose();

      // Async supportsExtendedLinearSRGB function (throw -> false, resolve -> true, cancelOpen race).
      const execFnThrow = gpuExecMod.createGPUExecutor({
        canvases: new Map([[1, fakeCanvas]]),
        getWasmMemory: () => mem,
        supportsDisplayP3: false,
        supportsExtendedLinearSRGB: async () => { throw new Error("probe boom"); },
      });
      const fbFT = makeFakeCB();
      execFnThrow.open(7, fbFT.cb);
      await flushMicrotasks();
      await flushMicrotasks();
      assert.equal(fbFT.async[0].ok, true);
      writeU64(syncArgDV, 0, 16); writeU64(syncArgDV, 8, 1);
      assert.equal(execFnThrow.syncCall(1, syncArgOff, 16, syncOutOff, 128), 0);
      writeU64(syncArgDV, 0, 16);
      assert.equal(execFnThrow.syncCall(2, syncArgOff, 8, syncOutOff, 128), 24);
      // Unsupported HDR pair rejected non-fatally with zero configure calls.
      const cfgBeforeUnsup = configureCalls;
      writeConfigure(16, 5, 1, 0x10, 64, 64, 2);
      const unsupLen = execFnThrow.syncCall(3, syncArgOff, 36, syncOutOff, 128);
      assert.ok(unsupLen >= 4);
      assert.equal(syncOutDV.getUint32(0, true), 1); // SYNC_CONFIG_REJECTED
      assert.equal(configureCalls, cfgBeforeUnsup);
      execFnThrow.dispose();

      // cancelOpen while supportsExtendedLinearSRGB promise is pending stays silent.
      let resolvePendingHDR;
      const execRace = gpuExecMod.createGPUExecutor({
        canvases: new Map([[1, fakeCanvas]]),
        getWasmMemory: () => mem,
        supportsDisplayP3: false,
        supportsExtendedLinearSRGB: () => new Promise((r) => { resolvePendingHDR = r; }),
      });
      const fbRace = makeFakeCB();
      execRace.open(8, fbRace.cb);
      await flushMicrotasks();
      execRace.cancelOpen();
      resolvePendingHDR(true);
      await flushMicrotasks();
      assert.equal(fbRace.async.length, 0);

      // WebGPU HDR configure, toneMapping verification (extended <-> standard),
      // format/toneMapping mismatch rollback, and restore verification failure (code 2).
      let hdrCanvasMode = "ok";
      let hdrCfg = null;
      let hdrConfigured = false;
      let hdrRestoreMismatch = false;
      const hdrCanvas = {
        width: 0,
        height: 0,
        getContext(kind) {
          if (kind !== "webgpu") return null;
          return {
            configure(cfg) {
              hdrConfigured = true;
              hdrCfg = { ...cfg, toneMapping: cfg.toneMapping ? { ...cfg.toneMapping } : undefined };
            },
            getConfiguration() {
              if (!hdrConfigured || !hdrCfg) return null;
              if (hdrRestoreMismatch && hdrCfg.colorSpace === "srgb") {
                return { ...hdrCfg, toneMapping: { mode: "extended" } };
              }
              if (hdrCanvasMode === "bad_fmt_16f" && hdrCfg.format === "rgba16float") {
                return { ...hdrCfg, format: "bgra8unorm" };
              }
              if (hdrCanvasMode === "bad_fmt_8bit" && hdrCfg.format === "bgra8unorm") {
                return { ...hdrCfg, format: "rgba8unorm" };
              }
              if (hdrCanvasMode === "bad_tone_ext" && hdrCfg.colorSpace === "srgb-linear") {
                return { ...hdrCfg, toneMapping: { mode: "standard" } };
              }
              if (hdrCanvasMode === "bad_tone_std" && hdrCfg.colorSpace === "srgb") {
                return { ...hdrCfg, toneMapping: { mode: "extended" } };
              }
              return { ...hdrCfg };
            },
            unconfigure() {
              hdrConfigured = false;
              hdrCfg = null;
            },
            getCurrentTexture() {
              if (!hdrConfigured) throw new Error("not configured");
              return { createView: () => ({}) };
            },
          };
        },
      };
      const execHDR = gpuExecMod.createGPUExecutor({
        canvases: new Map([[1, hdrCanvas]]),
        getWasmMemory: () => mem,
        supportsDisplayP3: true,
        supportsExtendedLinearSRGB: async () => true,
      });
      const fbH = makeFakeCB();
      execHDR.open(9, fbH.cb);
      await flushMicrotasks();
      await flushMicrotasks();
      assert.equal(fbH.async[0].ok, true);
      writeU64(syncArgDV, 0, 17); writeU64(syncArgDV, 8, 1);
      assert.equal(execHDR.syncCall(1, syncArgOff, 16, syncOutOff, 128), 0);

      // Invalid pair (RGBA16Float, SRGB) rejected before configure.
      writeConfigure(17, 5, 1, 0x10, 100, 80, 0);
      assert.ok(execHDR.syncCall(3, syncArgOff, 36, syncOutOff, 128) >= 4);
      assert.equal(syncOutDV.getUint32(0, true), 1);

      // Initial sRGB sets toneMapping: { mode: "standard" }.
      writeConfigure(17, 3, 1, 0x10, 100, 80, 0);
      assert.equal(execHDR.syncCall(3, syncArgOff, 36, syncOutOff, 128), 0);
      assert.equal(hdrCfg.toneMapping.mode, "standard");

      // HDR format mismatch rolls back to sRGB.
      hdrCanvasMode = "bad_fmt_16f";
      writeConfigure(17, 5, 1, 0x10, 100, 80, 2);
      assert.ok(execHDR.syncCall(3, syncArgOff, 36, syncOutOff, 128) >= 4);
      assert.equal(syncOutDV.getUint32(0, true), 1);
      assert.equal(hdrCfg.colorSpace, "srgb");

      // HDR toneMapping mismatch rolls back to sRGB.
      hdrCanvasMode = "bad_tone_ext";
      writeConfigure(17, 5, 1, 0x10, 100, 80, 2);
      assert.ok(execHDR.syncCall(3, syncArgOff, 36, syncOutOff, 128) >= 4);
      assert.equal(syncOutDV.getUint32(0, true), 1);
      assert.equal(hdrCfg.colorSpace, "srgb");

      // HDR switch succeeds with format="rgba16float", colorSpace="srgb-linear", toneMapping.mode="extended".
      hdrCanvasMode = "ok";
      writeConfigure(17, 5, 1, 0x10, 100, 80, 2);
      assert.equal(execHDR.syncCall(3, syncArgOff, 36, syncOutOff, 128), 0);
      assert.equal(hdrCfg.format, "rgba16float");
      assert.equal(hdrCfg.colorSpace, "srgb-linear");
      assert.equal(hdrCfg.toneMapping.mode, "extended");

      // Switching back to 8-bit sRGB catches stale toneMapping:"extended" and rolls back to HDR.
      hdrCanvasMode = "bad_tone_std";
      writeConfigure(17, 3, 1, 0x10, 100, 80, 0);
      assert.ok(execHDR.syncCall(3, syncArgOff, 36, syncOutOff, 128) >= 4);
      assert.equal(syncOutDV.getUint32(0, true), 1);
      assert.equal(hdrCfg.colorSpace, "srgb-linear");
      assert.equal(hdrCfg.toneMapping.mode, "extended");

      // Switching back to 8-bit sRGB catches applied format mismatch and rolls back to HDR.
      hdrCanvasMode = "bad_fmt_8bit";
      writeConfigure(17, 3, 1, 0x10, 100, 80, 0);
      assert.ok(execHDR.syncCall(3, syncArgOff, 36, syncOutOff, 128) >= 4);
      assert.equal(syncOutDV.getUint32(0, true), 1);
      assert.equal(hdrCfg.format, "rgba16float");

      // Clean switch back to 8-bit sRGB sets toneMapping:"standard".
      hdrCanvasMode = "ok";
      writeConfigure(17, 3, 1, 0x10, 100, 80, 0);
      assert.equal(execHDR.syncCall(3, syncArgOff, 36, syncOutOff, 128), 0);
      assert.equal(hdrCfg.colorSpace, "srgb");
      assert.equal(hdrCfg.toneMapping.mode, "standard");

      // Failed HDR switch + failed restore verification returns SYNC_CONFIG_RECOVERY_FAILED (2)
      // and marks the surface unconfigured so CurrentTexture refuses to present mismatched pixels.
      hdrCanvasMode = "bad_tone_ext";
      hdrRestoreMismatch = true;
      writeConfigure(17, 5, 1, 0x10, 100, 80, 2);
      assert.ok(execHDR.syncCall(3, syncArgOff, 36, syncOutOff, 128) >= 4);
      assert.equal(syncOutDV.getUint32(0, true), 2);
      writeU64(syncArgDV, 0, 17); writeU64(syncArgDV, 8, 999);
      assert.ok(execHDR.syncCall(5, syncArgOff, 16, syncOutOff, 128) < 0);
      execHDR.dispose();
    } finally {
      fakeGPU.requestAdapter = prevGPU;
      if (prevOffscreenDesc) {
        Object.defineProperty(globalThis, "OffscreenCanvas", prevOffscreenDesc);
      } else {
        delete globalThis.OffscreenCanvas;
      }
    }
  } finally {
    if (prevNavDesc) {
      Object.defineProperty(globalThis, "navigator", prevNavDesc);
    } else {
      delete globalThis.navigator;
    }
  }

  // 2. WebGL2 drawingBufferColorSpace silent ignore returns non-fatal SYNC_CONFIG_REJECTED = 1.
  {
    const mock = makeMockGL2();
    let backingCS = "srgb";
    const ignoreP3 = true;
    Object.defineProperty(mock.gl, "drawingBufferColorSpace", {
      configurable: true,
      get() { return backingCS; },
      set(v) {
        if (ignoreP3 && v === "display-p3") return; // silent ignore per spec
        backingCS = v;
      },
    });
    const glExec = gl2ExecMod.createWebGL2Executor({
      canvases: new Map([[1, mock.canvas]]),
      getWasmMemory: () => mem,
      shaders: shadersMod,
    });
    const fb = makeFakeCB();
    glExec.open(1, fb.cb);
    await flushMicrotasks();
    writeU64(syncArgDV, 0, 20); writeU64(syncArgDV, 8, 1);
    assert.equal(glExec.syncCall(1, syncArgOff, 16, syncOutOff, 128), 0);

    // Probe detected silent ignore -> capabilities report only [srgb].
    writeU64(syncArgDV, 0, 20);
    const capsLen = glExec.syncCall(2, syncArgOff, 8, syncOutOff, 128);
    assert.equal(capsLen, 24);
    assert.equal(syncOutDV.getUint32(16, true), 1);
    assert.equal(syncOutDV.getUint32(20, true), 0);

    // Initial sRGB succeeds; attempted Display P3 returns non-fatal rejection (1) without mutating size.
    writeConfigure(20, 2, 1, 0x10, 64, 48, 0);
    assert.equal(glExec.syncCall(3, syncArgOff, 36, syncOutOff, 128), 0);
    writeConfigure(20, 2, 1, 0x10, 80, 60, 1);
    const rejLen = glExec.syncCall(3, syncArgOff, 36, syncOutOff, 128);
    assert.ok(rejLen >= 4);
    assert.equal(syncOutDV.getUint32(0, true), 1); // SYNC_CONFIG_REJECTED
    assert.equal(mock.canvas.width, 64);
    assert.equal(mock.canvas.height, 48);
    assert.equal(backingCS, "srgb");
    glExec.dispose();
  }

  // 3. WebGL2 with working display-p3 probes [srgb, display-p3] and switches cleanly.
  {
    const mock = makeMockGL2();
    let backingCS = "srgb";
    Object.defineProperty(mock.gl, "drawingBufferColorSpace", {
      configurable: true,
      get() { return backingCS; },
      set(v) { backingCS = v; },
    });
    const glExec = gl2ExecMod.createWebGL2Executor({
      canvases: new Map([[1, mock.canvas]]),
      getWasmMemory: () => mem,
      shaders: shadersMod,
    });
    const fb = makeFakeCB();
    glExec.open(1, fb.cb);
    await flushMicrotasks();
    writeU64(syncArgDV, 0, 30); writeU64(syncArgDV, 8, 1);
    assert.equal(glExec.syncCall(1, syncArgOff, 16, syncOutOff, 128), 0);
    assert.equal(backingCS, "srgb"); // probe restored srgb
    writeU64(syncArgDV, 0, 30);
    const capsLen = glExec.syncCall(2, syncArgOff, 8, syncOutOff, 128);
    assert.equal(capsLen, 28);
    assert.equal(syncOutDV.getUint32(16, true), 2);
    assert.equal(syncOutDV.getUint32(24, true), 1);
    writeConfigure(30, 2, 1, 0x10, 64, 48, 1);
    assert.equal(glExec.syncCall(3, syncArgOff, 36, syncOutOff, 128), 0);
    assert.equal(backingCS, "display-p3");
    // Invalid (format, colorSpace) pairs, RGBA16Float HDR, and BGRA8Unorm return non-fatal SYNC_CONFIG_REJECTED = 1.
    writeConfigure(30, 2, 1, 0x10, 64, 48, 2); // invalid pair: RGBA8 + ExtendedLinearSRGB
    assert.ok(glExec.syncCall(3, syncArgOff, 36, syncOutOff, 128) >= 4);
    assert.equal(syncOutDV.getUint32(0, true), 1);
    writeConfigure(30, 5, 1, 0x10, 64, 48, 0); // invalid pair: RGBA16F + SRGB
    assert.ok(glExec.syncCall(3, syncArgOff, 36, syncOutOff, 128) >= 4);
    assert.equal(syncOutDV.getUint32(0, true), 1);
    writeConfigure(30, 5, 1, 0x10, 64, 48, 2); // valid HDR pair unsupported by WebGL2
    assert.ok(glExec.syncCall(3, syncArgOff, 36, syncOutOff, 128) >= 4);
    assert.equal(syncOutDV.getUint32(0, true), 1);
    writeConfigure(30, 3, 1, 0x10, 64, 48, 0); // BGRA8 unsupported by WebGL2 surface
    assert.ok(glExec.syncCall(3, syncArgOff, 36, syncOutOff, 128) >= 4);
    assert.equal(syncOutDV.getUint32(0, true), 1);
    // Fatal structural errors still throw (negative code): unknown handle, bad alphaMode, out-of-range size.
    writeConfigure(9999, 2, 1, 0x10, 64, 48, 0);
    assert.ok(glExec.syncCall(3, syncArgOff, 36, syncOutOff, 128) < 0);
    writeConfigure(30, 2, 9, 0x10, 64, 48, 0);
    assert.ok(glExec.syncCall(3, syncArgOff, 36, syncOutOff, 128) < 0);
    writeConfigure(30, 2, 1, 0x10, 0, 48, 0);
    assert.ok(glExec.syncCall(3, syncArgOff, 36, syncOutOff, 128) < 0);
    glExec.dispose();
  }

  // 4. WebGL2 restore failure after rejected switch sets configured=false and returns SYNC_CONFIG_RECOVERY_FAILED = 2.
  {
    const mock = makeMockGL2();
    let backingCS = "srgb";
    let failRestore = false;
    Object.defineProperty(mock.gl, "drawingBufferColorSpace", {
      configurable: true,
      get() { return backingCS; },
      set(v) {
        if (v === "display-p3") {
          backingCS = "corrupted";
          throw new Error("p3 rejected");
        }
        if (failRestore && v === "srgb") {
          throw new Error("restore srgb rejected");
        }
        backingCS = v;
      },
    });
    const glExec = gl2ExecMod.createWebGL2Executor({
      canvases: new Map([[1, mock.canvas]]),
      getWasmMemory: () => mem,
      supportsDisplayP3: () => false,
      shaders: shadersMod,
    });
    const fb = makeFakeCB();
    glExec.open(1, fb.cb);
    await flushMicrotasks();
    writeU64(syncArgDV, 0, 40); writeU64(syncArgDV, 8, 1);
    assert.equal(glExec.syncCall(1, syncArgOff, 16, syncOutOff, 128), 0);
    writeU64(syncArgDV, 0, 40);
    assert.equal(glExec.syncCall(2, syncArgOff, 8, syncOutOff, 128), 24);
    assert.equal(syncOutDV.getUint32(16, true), 1);
    writeConfigure(40, 2, 1, 0x10, 64, 48, 0);
    assert.equal(glExec.syncCall(3, syncArgOff, 36, syncOutOff, 128), 0);
    failRestore = true;
    writeConfigure(40, 2, 1, 0x10, 64, 48, 1);
    const len = glExec.syncCall(3, syncArgOff, 36, syncOutOff, 128);
    assert.ok(len >= 4);
    assert.equal(syncOutDV.getUint32(0, true), 2); // SYNC_CONFIG_RECOVERY_FAILED
    assert.ok(glExec.syncCall(5, syncArgOff, 16, syncOutOff, 128) < 0); // configured became false
    glExec.dispose();
  }
}

async function testRGBA16FloatExecutors(gpuExecMod, gl2ExecMod, shadersMod) {
  const mem = { buffer: new ArrayBuffer(131072) };
  const cmd = makeCmdWriter(mem);
  const stagingOff = 65536;
  const previousNavigator = Object.getOwnPropertyDescriptor(globalThis, "navigator");
  let createdFormat = "";
  const webgpuDevice = {
    limits: { maxTextureDimension2D: 8192 },
    createTexture(desc) { createdFormat = desc.format; return { destroy() {} }; },
    destroy() {},
  };
  Object.defineProperty(globalThis, "navigator", {
    configurable: true,
    value: { gpu: { requestAdapter: async () => ({ info: {}, requestDevice: async () => webgpuDevice }) } },
  });
  try {
    const fb = makeFakeCB();
    const exec = gpuExecMod.createGPUExecutor({ getWasmMemory: () => mem, supportsDisplayP3: false });
    exec.open(1, fb.cb);
    await flushMicrotasks(10);
    assert.equal(fb.events.async[0].ok, true);
    assert.equal(fb.events.async[0].payload.rgba16FloatSupported, true);
    cmd.reset();
    cmd.u8(2); cmd.u64(1); cmd.u32(5); cmd.u64(0x11); cmd.u32(1); cmd.u32(1); cmd.u32(1); cmd.str("half");
    cmd.u8(12); cmd.u64(1);
    assert.equal(exec.flush(0, cmd.len, stagingOff, 0), "");
    assert.equal(createdFormat, "rgba16float");
    exec.dispose();
  } finally {
    if (previousNavigator) Object.defineProperty(globalThis, "navigator", previousNavigator);
    else delete globalThis.navigator;
  }

  const bitVectors = [
    [0x00000000, 0x80000000, 0x3f800000, 0xbf800000],
    [0x00000001, 0x80000001, 0x007fffff, 0x00800000],
    [0x33000000, 0x33000001, 0x34000000, 0x33800000],
    [0x3f801000, 0x3f803000, 0x3f801001, 0x3f800fff],
    [0x38800000, 0x387fc000, 0x477fe000, 0x477ff000],
    [0x47800000, 0x40000000, 0xbf000000, 0x3f000000],
    [0x7f800000, 0xff800000, 0x7fc00001, 0xff800001],
    [0xb3800000, 0xb3000000, 0x28800000, 0xa8800000],
  ];
  const expected = [
    [0x0000, 0x8000, 0x3c00, 0xbc00],
    [0x0000, 0x8000, 0x0000, 0x0000],
    [0x0000, 0x0001, 0x0002, 0x0001],
    [0x3c00, 0x3c02, 0x3c01, 0x3c00],
    [0x0400, 0x03ff, 0x7bff, 0x7c00],
    [0x7c00, 0x4000, 0xb800, 0x3800],
    [0x7c00, 0xfc00, 0x7e00, 0xfc01],
    [0x8001, 0x8000, 0x0000, 0x8000],
  ];
  const floatPixels = new Float32Array(32);
  const floatBits = new Uint32Array(floatPixels.buffer);
  floatBits.set(bitVectors.flat());

  const mock = makeMockGL2({ float16Extension: "float", floatPixels, captureTexturePixels: true, captureBufferSubData: true });
  const fb = makeFakeCB();
  const exec = gl2ExecMod.createWebGL2Executor({
    canvases: new Map([[1, mock.canvas]]),
    getWasmMemory: () => mem,
    shaders: shadersMod,
  });
  exec.open(1, fb.cb);
  await flushMicrotasks();
  assert.equal(fb.events.async[0].payload.rgba16FloatSupported, true);
  const wgslSrc = fs.readFileSync(path.join(REPO_ROOT, "internal/gpu/pipeline.go"), "utf8");
  const startTok = "const shaderSource = `";
  const shaderStart = wgslSrc.indexOf(startTok) + startTok.length;
  const shaderCode = wgslSrc.slice(shaderStart, wgslSrc.indexOf("`", shaderStart));
  cmd.reset();
  cmd.u8(2); cmd.u64(10); cmd.u32(5); cmd.u64(0x13); cmd.u32(8); cmd.u32(2); cmd.u32(1); cmd.str("half");
  new Uint16Array(mem.buffer, stagingOff + 2, 4).set([0, 0x8000, 0x3c00, 0x4000]);
  cmd.u8(23); cmd.u64(10); cmd.u32(0); cmd.u32(0); cmd.u32(0); cmd.u64(2); cmd.u32(0); cmd.u32(1); cmd.u32(1); cmd.u32(1); cmd.u32(1); cmd.u32(0); cmd.u32(10);
  new Uint16Array(mem.buffer, stagingOff + 16, 14).set([0xa0a0, 0xa1a1, 1, 2, 3, 4, 0xb0b0, 0xb1b1, 0xb2b2, 0xb3b3, 5, 6, 7, 8]);
  cmd.u8(23); cmd.u64(10); cmd.u32(0); cmd.u32(0); cmd.u32(0); cmd.u64(4); cmd.u32(16); cmd.u32(2); cmd.u32(1); cmd.u32(2); cmd.u32(1); cmd.u32(16); cmd.u32(28);
  const unaligned = new DataView(mem.buffer, stagingOff + 65, 8);
  unaligned.setUint16(0, 9, true); unaligned.setUint16(2, 10, true); unaligned.setUint16(4, 11, true); unaligned.setUint16(6, 12, true);
  const unalignedRow2 = new DataView(mem.buffer, stagingOff + 81, 8);
  unalignedRow2.setUint16(0, 13, true); unalignedRow2.setUint16(2, 14, true); unalignedRow2.setUint16(4, 15, true); unalignedRow2.setUint16(6, 16, true);
  cmd.u8(23); cmd.u64(10); cmd.u32(0); cmd.u32(0); cmd.u32(0); cmd.u64(0); cmd.u32(16); cmd.u32(2); cmd.u32(1); cmd.u32(2); cmd.u32(1); cmd.u32(65); cmd.u32(24);
  assert.equal(exec.flush(0, cmd.len, stagingOff, 128), "");
  assert.equal(mock.stats.texSubImageLog.length, 3);
  assert.ok(mock.stats.texSubImageLog.every((entry) => entry.arrayType === "Uint16Array" && entry.type === mock.gl.HALF_FLOAT));
  assert.ok(mock.stats.texSubImageLog.some((entry) => entry.unpackRowLength === 2));
  assert.deepEqual(mock.stats.texSubImageLog.map((entry) => entry.byteOffset), [stagingOff + 2, stagingOff + 20, 0]);
  assert.deepEqual(mock.stats.texSubImageLog.map((entry) => entry.byteLen), [8, 24, 16]);
  assert.equal(mock.findTexture(mock.stats.texSubImageLog[0].id).pixels.byteLength, 8 * 2 * 8);
  const uploadedPixel = (entry, row) => {
    const pixels = new DataView(entry.pixels.buffer, entry.pixels.byteOffset, entry.pixels.byteLength);
    return [0, 1, 2, 3].map((channel) => pixels.getUint16(row * 8 * 8 + channel * 2, true));
  };
  assert.deepEqual(uploadedPixel(mock.stats.texSubImageLog[0], 0), [0, 0x8000, 0x3c00, 0x4000]);
  assert.deepEqual(uploadedPixel(mock.stats.texSubImageLog[1], 0), [1, 2, 3, 4]);
  assert.deepEqual(uploadedPixel(mock.stats.texSubImageLog[1], 1), [5, 6, 7, 8]);
  assert.deepEqual(uploadedPixel(mock.stats.texSubImageLog[2], 0), [9, 10, 11, 12]);
  assert.deepEqual(uploadedPixel(mock.stats.texSubImageLog[2], 1), [13, 14, 15, 16]);

  cmd.reset();
  cmd.u8(5); cmd.u64(20); cmd.str("wgsl"); cmd.str(shaderCode);
  cmd.u8(6); cmd.u64(21); cmd.u32(2); cmd.str("g0");
  cmd.u32(0); cmd.u64(1); cmd.u8(1); cmd.u8(0); cmd.u8(0);
  cmd.u32(1); cmd.u64(2); cmd.u8(0); cmd.u8(2); cmd.u8(0);
  cmd.u8(7); cmd.u64(22); cmd.u32(1); cmd.str("l0"); cmd.u64(21);
  encodeCreatePipeline(cmd, 23, 22, 20, 1, shadersMod.PROGRAMS["vs_quad:fs_quad"], 5);
  assert.equal(exec.flush(0, cmd.len, stagingOff, 0), "");

  cmd.reset();
  cmd.u8(1); cmd.u64(30); cmd.u64(4096); cmd.u64(0x09); cmd.str("readback");
  cmd.u8(10); cmd.u64(31);
  cmd.u8(25); cmd.u64(31); cmd.u64(10); cmd.u32(0); cmd.u32(0); cmd.u32(0); cmd.u64(30); cmd.u64(0); cmd.u32(32); cmd.u32(2); cmd.u32(4); cmd.u32(2); cmd.u32(1);
  cmd.u8(33); cmd.u64(32); cmd.u64(31);
  cmd.u8(34); cmd.u64(32); cmd.u64(1);
  assert.equal(exec.flush(0, cmd.len, stagingOff, 0), "");
  exec.mapRead(7, 30, 0, 64);
  await flushMicrotasks();
  const readback = fb.events.maps.find((entry) => entry.id === 7);
  assert.ok(readback && !readback.err);
  const halfWords = new DataView(readback.data.buffer, readback.data.byteOffset, readback.data.byteLength);
  for (let i = 0; i < 32; i += 1) {
    assert.equal(halfWords.getUint16(i * 2, true), expected.flat()[i], `half conversion vector ${i}`);
  }
  assert.equal(mock.stats.readPixelsCalls.at(-1).type, mock.gl.FLOAT);

  floatBits.set([...bitVectors[3], ...bitVectors[4]], 0);
  const sentinel = 0xa5;
  new Uint8Array(mem.buffer, stagingOff, 64).fill(sentinel);
  cmd.reset();
  cmd.u8(1); cmd.u64(40); cmd.u64(64); cmd.u64(0x09); cmd.str("strided-readback");
  assert.equal(exec.flush(0, cmd.len, stagingOff, 0), "");
  assert.equal(exec.writeDirect(0, 40, 0, stagingOff, 64, 0, 0), "");
  cmd.reset();
  cmd.u8(10); cmd.u64(41);
  cmd.u8(25); cmd.u64(41); cmd.u64(10); cmd.u32(0); cmd.u32(0); cmd.u32(0); cmd.u64(40); cmd.u64(8); cmd.u32(24); cmd.u32(2); cmd.u32(1); cmd.u32(2); cmd.u32(1);
  cmd.u8(33); cmd.u64(42); cmd.u64(41);
  cmd.u8(34); cmd.u64(42); cmd.u64(2);
  assert.equal(exec.flush(0, cmd.len, stagingOff, 0), "");
  exec.mapRead(8, 40, 0, 40);
  await flushMicrotasks();
  const stridedReadback = fb.events.maps.find((entry) => entry.id === 8);
  assert.ok(stridedReadback && !stridedReadback.err);
  assert.deepEqual([...stridedReadback.data.subarray(0, 8)], new Array(8).fill(sentinel));
  assert.deepEqual([...stridedReadback.data.subarray(16, 32)], new Array(16).fill(sentinel));
  const stridedHalfWords = new DataView(stridedReadback.data.buffer, stridedReadback.data.byteOffset, stridedReadback.data.byteLength);
  for (let channel = 0; channel < 4; channel += 1) {
    assert.equal(stridedHalfWords.getUint16(8 + channel * 2, true), expected[3][channel], `readback row 0 channel ${channel}`);
    assert.equal(stridedHalfWords.getUint16(32 + channel * 2, true), expected[4][channel], `readback row 1 channel ${channel}`);
  }

  cmd.reset();
  cmd.u8(1); cmd.u64(43); cmd.u64(64); cmd.u64(0x48); cmd.str("uniform-readback");
  assert.equal(exec.flush(0, cmd.len, stagingOff, 0), "");
  assert.equal(exec.writeDirect(0, 43, 0, stagingOff, 64, 0, 0), "");
  cmd.reset();
  cmd.u8(10); cmd.u64(44);
  cmd.u8(25); cmd.u64(44); cmd.u64(10); cmd.u32(0); cmd.u32(0); cmd.u32(0); cmd.u64(43); cmd.u64(8); cmd.u32(24); cmd.u32(2); cmd.u32(1); cmd.u32(2); cmd.u32(1);
  cmd.u8(33); cmd.u64(45); cmd.u64(44);
  cmd.u8(34); cmd.u64(45); cmd.u64(3);
  assert.equal(exec.flush(0, cmd.len, stagingOff, 0), "");
  const uniformWrite = mock.stats.bufferSubDataLog.at(-1);
  assert.equal(uniformWrite.t, mock.gl.UNIFORM_BUFFER);
  assert.equal(uniformWrite.off, 8);
  assert.equal(uniformWrite.len, 32);
  const expectedUniformWrite = new Uint8Array(32).fill(sentinel);
  const expectedUniformView = new DataView(expectedUniformWrite.buffer);
  for (let channel = 0; channel < 4; channel += 1) {
    expectedUniformView.setUint16(channel * 2, expected[3][channel], true);
    expectedUniformView.setUint16(24 + channel * 2, expected[4][channel], true);
  }
  assert.deepEqual(uniformWrite.data, expectedUniformWrite);
  exec.dispose();
  assertAllGLObjectsFreed(mock, "RGBA16Float");

  for (const extension of ["half", null, "throw"]) {
    const negative = makeMockGL2({
      float16Extension: extension === "half" ? "half" : undefined,
      getExtensionThrowsForFloat16: extension === "throw",
    });
    const negativeCB = makeFakeCB();
    const negativeExec = gl2ExecMod.createWebGL2Executor({
      canvases: new Map([[1, negative.canvas]]),
      getWasmMemory: () => mem,
      shaders: shadersMod,
    });
    negativeExec.open(1, negativeCB.cb);
    await flushMicrotasks();
    assert.equal(negativeCB.events.async[0].ok, true);
    assert.equal(negativeCB.events.async[0].payload.rgba16FloatSupported, extension === "half");
    cmd.reset();
    cmd.u8(2); cmd.u64(1); cmd.u32(5); cmd.u64(0x11); cmd.u32(1); cmd.u32(1); cmd.u32(1); cmd.str("half");
    const createResult = negativeExec.flush(0, cmd.len, stagingOff, 0);
    if (extension === "half") assert.equal(createResult, "");
    else assert.match(createResult, /requires EXT_color_buffer_float/);
    negativeExec.dispose();
  }

  const noExtension = makeMockGL2();
  const noExtensionCB = makeFakeCB();
  const noExtensionExec = gl2ExecMod.createWebGL2Executor({
    canvases: new Map([[1, noExtension.canvas]]),
    getWasmMemory: () => mem,
    shaders: shadersMod,
  });
  noExtensionExec.open(1, noExtensionCB.cb);
  await flushMicrotasks();
  assert.equal(noExtensionCB.events.async[0].payload.rgba16FloatSupported, false);
  cmd.reset();
  cmd.u8(2); cmd.u64(1); cmd.u32(5); cmd.u64(0x01); cmd.u32(1); cmd.u32(1); cmd.u32(1); cmd.str("sampled-half");
  cmd.u8(1); cmd.u64(2); cmd.u64(256); cmd.u64(0x09); cmd.str("readback");
  cmd.u8(10); cmd.u64(3);
  cmd.u8(25); cmd.u64(3); cmd.u64(1); cmd.u32(0); cmd.u32(0); cmd.u32(0); cmd.u64(2); cmd.u64(0); cmd.u32(0); cmd.u32(0); cmd.u32(1); cmd.u32(1); cmd.u32(1);
  assert.match(noExtensionExec.flush(0, cmd.len, stagingOff, 0), /framebuffer requires/);
  cmd.reset();
  cmd.u8(5); cmd.u64(4); cmd.str("wgsl"); cmd.str(shaderCode);
  cmd.u8(6); cmd.u64(5); cmd.u32(2); cmd.str("g0");
  cmd.u32(0); cmd.u64(1); cmd.u8(1); cmd.u8(0); cmd.u8(0);
  cmd.u32(1); cmd.u64(2); cmd.u8(0); cmd.u8(2); cmd.u8(0);
  cmd.u8(7); cmd.u64(6); cmd.u32(1); cmd.str("l0"); cmd.u64(5);
  encodeCreatePipeline(cmd, 7, 6, 4, 1, shadersMod.PROGRAMS["vs_quad:fs_quad"], 5);
  assert.match(noExtensionExec.flush(0, cmd.len, stagingOff, 0), /pipeline requires/);
  noExtensionExec.dispose();
}

async function testExternalBitmapExecutors(gpuExecMod, gl2ExecMod, shadersMod) {
  const globalDescriptors = new Map();
  for (const name of ["self", "createImageBitmap", "navigator"]) {
    globalDescriptors.set(name, Object.getOwnPropertyDescriptor(globalThis, name));
  }
  const restoreGlobals = () => {
    for (const [name, descriptor] of globalDescriptors) {
      if (descriptor) Object.defineProperty(globalThis, name, descriptor);
      else delete globalThis[name];
    }
  };
  const mem = { buffer: new ArrayBuffer(4096) };
  const bytes = new Uint8Array(mem.buffer);
  bytes.set([0, 1, 2, 3, 4, 5, 6, 7, 8, 9], 0);
  bytes.set([9, 8], 32);
  const blobInputs = [];
  const closedBitmaps = [];
  const makeBitmap = (width = 4, height = 4) => ({
    width,
    height,
    close() { closedBitmaps.push(this); },
  });
  let bitmapFactory = async (blob, options) => {
    blobInputs.push({ bytes: new Uint8Array(await blob.arrayBuffer()), type: blob.type, options });
    return makeBitmap();
  };

  try {
    globalThis.self = globalThis;
    globalThis.createImageBitmap = (blob, options) => bitmapFactory(blob, options);
    const copyCalls = [];
    const submitCalls = [];
    let copyFailure = null;
    let reportDeviceLost;
    const deviceLost = new Promise((resolve) => { reportDeviceLost = resolve; });
    const deviceListeners = new Map();
    const createdTextures = [];
    const fakeTexture = (desc) => {
      const texture = {
        label: desc.label,
        usage: desc.usage,
        format: desc.format,
        width: desc.size.width,
        height: desc.size.height,
        depthOrArrayLayers: desc.size.depthOrArrayLayers,
        destroy() {},
      };
      createdTextures.push(texture);
      return texture;
    };
    const nativeTextureByLabel = (label) => createdTextures.find((texture) => texture.label === label);
    const fakeDevice = {
      lost: deviceLost,
      limits: { maxTextureDimension2D: 8192 },
      queue: {
        copyExternalImageToTexture(...args) {
          if (copyFailure) throw copyFailure;
          copyCalls.push(args);
        },
        onSubmittedWorkDone: async () => {},
        submit(commands) { submitCalls.push(commands); },
      },
      createTexture: fakeTexture,
      addEventListener(type, listener) { deviceListeners.set(type, listener); },
      removeEventListener() {},
      destroy() {},
    };
    const fakeGPU = {
      requestAdapter: async () => ({
        info: { device: "external-bitmap-mock" },
        requestDevice: async () => fakeDevice,
      }),
      getPreferredCanvasFormat: () => "bgra8unorm",
    };
    Object.defineProperty(globalThis, "navigator", { value: { gpu: fakeGPU }, configurable: true });

    const gpuFacade = gpuExecMod.createGPUExecutor({
      getWasmMemory: () => mem,
      supportsDisplayP3: false,
      forceWebGL2: false,
    });
    const gpuCB = makeFakeCB();
    gpuFacade.open(1, gpuCB.cb);
    await flushMicrotasks(12);
    assert.equal(gpuCB.events.async[0].ok, true);

    const decode = async (facade, callback, reqID, ops = []) => {
      facade.decodeExternalBitmap(reqID, 0, 10, ops, "image/png", { ignoreOrientation: false });
      await flushMicrotasks(12);
      return callback.events.async.find((event) => event.id === reqID);
    };

    const zeroOp = await decode(gpuFacade, gpuCB, 100);
    assert.equal(zeroOp.ok, true);
    assert.deepEqual([...blobInputs.at(-1).bytes], [0, 1, 2, 3, 4, 5, 6, 7, 8, 9]);
    assert.equal(blobInputs.at(-1).type, "image/png");
    assert.equal(blobInputs.at(-1).options.imageOrientation, "from-image");
    assert.equal(blobInputs.at(-1).options.premultiplyAlpha, "premultiply");
    assert.equal(blobInputs.at(-1).options.colorSpaceConversion, "none");
    assert.equal(gpuFacade.liveExternalBitmaps(), 1);

    const multiOp = await decode(gpuFacade, gpuCB, 101, [
      { start: 2, end: 4, replacementPtr: 32, replacementLen: 2 },
      { start: 6, end: 7, replacementPtr: 0, replacementLen: 0 },
    ]);
    assert.equal(multiOp.ok, true);
    assert.deepEqual([...blobInputs.at(-1).bytes], [0, 1, 9, 8, 4, 5, 7, 8, 9]);

    const badRepl = await decode(gpuFacade, gpuCB, 109, [
      { start: 2, end: 4, replacementPtr: 32, replacementLen: -1 },
    ]);
    assert.equal(badRepl.ok, false);
    assert.match(badRepl.payload.message, /replacement length/);

    let retryAttempts = 0;
    bitmapFactory = async (blob, options) => {
      retryAttempts += 1;
      blobInputs.push({ bytes: new Uint8Array(await blob.arrayBuffer()), type: blob.type, options });
      if (retryAttempts === 1) throw new TypeError("from-image unsupported");
      return makeBitmap();
    };
    const retried = await decode(gpuFacade, gpuCB, 102);
    assert.equal(retried.ok, true);
    assert.equal(retryAttempts, 2);
    assert.equal(blobInputs.at(-2).options.imageOrientation, "from-image");
    assert.equal("imageOrientation" in blobInputs.at(-1).options, false);

    let nativeRetryAttempts = 0;
    bitmapFactory = async (blob, options) => {
      nativeRetryAttempts += 1;
      blobInputs.push({ bytes: new Uint8Array(await blob.arrayBuffer()), type: blob.type, options });
      if (nativeRetryAttempts === 1) throw new Error("multi-part Wasm Blob is unusable");
      return makeBitmap();
    };
    const nativeRetried = await decode(gpuFacade, gpuCB, 105);
    assert.equal(nativeRetried.ok, true);
    assert.equal(nativeRetryAttempts, 2);
    assert.deepEqual([...blobInputs.at(-2).bytes], [...blobInputs.at(-1).bytes]);

    // Without a required rotation, dropping imageOrientation stays acceptable;
    // with one, an unsupported option must request the CPU fallback instead of
    // uploading an unrotated bitmap, and it must not retry from a native Blob.
    let strictAttempts = 0;
    bitmapFactory = async () => {
      strictAttempts += 1;
      throw new TypeError("from-image unsupported");
    };
    gpuFacade.decodeExternalBitmap(107, 0, 10, [], "image/jpeg", { preserveOrientation: true });
    await flushMicrotasks(12);
    const strict = gpuCB.events.async.find((event) => event.id === 107);
    assert.equal(strict.ok, false);
    assert.equal(strict.payload.fallback, true);
    assert.match(strict.payload.message, /imageOrientation: from-image/);
    assert.equal(strictAttempts, 1);

    bitmapFactory = async () => makeBitmap();
    const firstBitmap = zeroOp.payload.bitmap;
    const cmd = makeCmdWriter(mem);
    cmd.reset(128);
    cmd.u8(2); cmd.u64(10); cmd.u32(2); cmd.u64(0x16); cmd.u32(4); cmd.u32(4); cmd.u32(1); cmd.str("external");
    assert.equal(gpuFacade.flush(128, cmd.len - 128, 0, 0), "");
    assert.equal(gpuFacade.uploadExternalBitmap(firstBitmap, 10, 0, 0, 0, 0, 1, 1, 1, 0, 2, 3, 1), "");
    assert.equal(copyCalls.length, 1);
    assert.deepEqual(copyCalls[0][0].origin, [0, 0]);
    assert.equal(copyCalls[0][0].flipY, false);
    assert.deepEqual(copyCalls[0][1].origin, [1, 1, 0]);
    assert.equal(copyCalls[0][1].texture, nativeTextureByLabel("external"));
    assert.equal(copyCalls[0][1].colorSpace, "srgb");
    assert.equal(copyCalls[0][1].premultipliedAlpha, true);
    assert.deepEqual(copyCalls[0][2], [2, 3, 1]);
    // Every invalid copy is rejected locally: it must never reach the queue,
    // where it would raise an asynchronous uncaptured error and poison the device.
    cmd.reset(128);
    cmd.u8(2); cmd.u64(11); cmd.u32(2); cmd.u64(0x06); cmd.u32(4); cmd.u32(4); cmd.u32(1); cmd.str("no-render-attachment");
    cmd.u8(2); cmd.u64(12); cmd.u32(3); cmd.u64(0x16); cmd.u32(4); cmd.u32(4); cmd.u32(1); cmd.str("bgra");
    assert.equal(gpuFacade.flush(128, cmd.len - 128, 0, 0), "");
    const callsBeforeInvalid = copyCalls.length;
    const wgpuInvalid = [
      [[firstBitmap, 10, 0, 0, 0, 2, 1, 0, 0, 0, 1, 1, 1], /unsupported texture color space code: 2/],
      [[firstBitmap, 10, 0, 0, 0, 9, 1, 0, 0, 0, 1, 1, 1], /unsupported texture color space code: 9/],
      [[firstBitmap, 10, 0, 0, 0, 0, 0, 0, 0, 0, 1, 1, 1], /requires premultiplied alpha/],
      [[firstBitmap, 999, 0, 0, 0, 0, 1, 0, 0, 0, 1, 1, 1], /unknown texture handle/],
      [[firstBitmap, 11, 0, 0, 0, 0, 1, 0, 0, 0, 1, 1, 1], /lacks CopyDestination\|RenderAttachment usage/],
      [[firstBitmap, 12, 0, 0, 0, 0, 1, 0, 0, 0, 1, 1, 1], /must be rgba8unorm/],
      [[firstBitmap, 10, 0, 0, 0, 0, 1, 0, 0, 0, 1, 1, 2], /depth must be 1/],
      [[firstBitmap, 10, 0.5, 0, 0, 0, 1, 0, 0, 0, 1, 1, 1], /non-negative integers/],
      [[firstBitmap, 10, 0, 0, 0, 0, 1, -1, 0, 0, 1, 1, 1], /non-negative integers/],
      [[firstBitmap, 10, 3, 0, 0, 0, 1, 0, 0, 0, 2, 1, 1], /source rectangle out of bounds/],
      [[firstBitmap, 10, 5, 0, 0, 0, 1, 0, 0, 0, 0, 0, 1], /source rectangle out of bounds/],
      [[firstBitmap, 10, 0, 0, 0, 0, 1, 3, 0, 0, 2, 1, 1], /destination rectangle out of bounds/],
      [[firstBitmap, 10, 0, 0, 0, 0, 1, 5, 0, 0, 0, 0, 1], /destination rectangle out of bounds/],
      [[firstBitmap, 10, 0, 0, 0, 0, 1, 0, 0, 1, 1, 1, 1], /destination rectangle out of bounds/],
    ];
    for (const [args, pattern] of wgpuInvalid) {
      assert.match(gpuFacade.uploadExternalBitmap(...args), pattern);
    }
    assert.equal(gpuFacade.uploadExternalBitmap(firstBitmap, 10, 0, 0, 0, 0, 1, 0, 0, 0, 0, 0, 1), "", "valid zero-size WebGPU copy succeeds as a no-op");
    assert.equal(copyCalls.length, callsBeforeInvalid, "invalid and zero-size copies must not reach copyExternalImageToTexture");
    assert.equal(gpuCB.events.device.length, 0);
    copyFailure = new Error("non-fatal copy failure");
    assert.match(gpuFacade.uploadExternalBitmap(firstBitmap, 10, 0, 0, 0, 0, 1, 0, 0, 0, 1, 1, 1), /non-fatal copy failure/);
    copyFailure = null;
    assert.equal(gpuCB.events.device.length, 0);
    cmd.reset(128);
    cmd.u8(12); cmd.u64(10);
    assert.equal(gpuFacade.flush(128, cmd.len - 128, 0, 0), "");
    assert.ok(submitCalls.length > 0, "external WebGPU upload must arm the root write barrier");

    const retainedBeforeRelease = gpuFacade.liveExternalBitmaps();
    gpuFacade.releaseExternalBitmap(firstBitmap);
    gpuFacade.releaseExternalBitmap(firstBitmap);
    gpuFacade.releaseExternalBitmap(0);
    assert.equal(gpuFacade.liveExternalBitmaps(), retainedBeforeRelease - 1);

    let resolveCanceled;
    const canceledBitmap = makeBitmap();
    bitmapFactory = () => new Promise((resolve) => { resolveCanceled = resolve; });
    gpuFacade.decodeExternalBitmap(103, 0, 10, [], "image/png", {});
    gpuFacade.cancelDecodeBitmap(103);
    resolveCanceled(canceledBitmap);
    await flushMicrotasks(12);
    assert.equal(gpuCB.events.async.some((event) => event.id === 103), false);
    assert.equal(closedBitmaps.filter((bitmap) => bitmap === canceledBitmap).length, 1);

    // Direct closeExternalBitmaps() clears published bitmaps and cancels pending decodes.
    let resolveDirectClose;
    const directCloseBitmap = makeBitmap();
    bitmapFactory = () => new Promise((resolve) => { resolveDirectClose = resolve; });
    gpuFacade.decodeExternalBitmap(110, 0, 10, [], "image/png", {});
    assert.ok(gpuFacade.liveExternalBitmaps() > 0);
    gpuFacade.closeExternalBitmaps();
    assert.equal(gpuFacade.liveExternalBitmaps(), 0);
    resolveDirectClose(directCloseBitmap);
    await flushMicrotasks(12);
    assert.equal(closedBitmaps.filter((bitmap) => bitmap === directCloseBitmap).length, 1);
    assert.equal(gpuCB.events.async.some((event) => event.id === 110), false);

    // An uncaptured GPU error faults the Go device: in-flight and published
    // bitmaps must be closed just like for a lost device.
    bitmapFactory = async () => makeBitmap();
    assert.equal((await decode(gpuFacade, gpuCB, 111)).ok, true);
    let resolveInFlight;
    const inFlightBitmap = makeBitmap();
    bitmapFactory = () => new Promise((resolve) => { resolveInFlight = resolve; });
    gpuFacade.decodeExternalBitmap(108, 0, 10, [], "image/png", {});
    assert.ok(gpuFacade.liveExternalBitmaps() > 0);
    deviceListeners.get("uncapturederror")({ error: { message: "poisoned by uncaptured error" } });
    assert.equal(gpuFacade.liveExternalBitmaps(), 0);
    assert.ok(gpuCB.events.device.some((event) => event.kind === 1));
    resolveInFlight(inFlightBitmap);
    await flushMicrotasks(12);
    assert.equal(closedBitmaps.filter((bitmap) => bitmap === inFlightBitmap).length, 1);
    assert.equal(gpuCB.events.async.some((event) => event.id === 108), false);

    // Fresh kind === 2 device loss closes a live bitmap BEFORE dispose().
    bitmapFactory = async () => makeBitmap();
    assert.equal((await decode(gpuFacade, gpuCB, 112)).ok, true);
    assert.equal(gpuFacade.liveExternalBitmaps(), 1);
    reportDeviceLost({ message: "runtime device lost" });
    await flushMicrotasks(12);
    assert.equal(gpuFacade.liveExternalBitmaps(), 0);
    assert.ok(gpuCB.events.device.some((event) => event.kind === 2));

    let resolveAfterClose;
    const lateBitmap = makeBitmap();
    bitmapFactory = () => new Promise((resolve) => { resolveAfterClose = resolve; });
    gpuFacade.decodeExternalBitmap(104, 0, 10, [], "image/png", {});
    gpuFacade.dispose();
    resolveAfterClose(lateBitmap);
    await flushMicrotasks(12);
    assert.equal(closedBitmaps.filter((bitmap) => bitmap === lateBitmap).length, 1);
    assert.equal(gpuFacade.liveExternalBitmaps(), 0);

    const glMock = makeMockGL2();
    const glFacade = gpuExecMod.createGPUExecutor({
      canvases: new Map([[1, glMock.canvas]]),
      getWasmMemory: () => mem,
      forceWebGL2: true,
      loadWebGL2Executor: async () => gl2ExecMod,
      loadWebGL2Shaders: async () => shadersMod,
    });
    const glCB = makeFakeCB();
    glFacade.open(1, glCB.cb);
    await flushMicrotasks(12);
    assert.equal(glCB.events.async[0].ok, true);

    const previousFactory = bitmapFactory;
    delete globalThis.createImageBitmap;
    const unavailable = await decode(glFacade, glCB, 200);
    assert.equal(unavailable.ok, false);
    assert.equal(unavailable.payload.fallback, true);
    globalThis.createImageBitmap = (blob, options) => bitmapFactory(blob, options);
    bitmapFactory = previousFactory;

    bitmapFactory = async () => makeBitmap();
    const glDecoded = await decode(glFacade, glCB, 201);
    assert.equal(glDecoded.ok, true);
    const glBitmap = glDecoded.payload.bitmap;
    cmd.reset(128);
    cmd.u8(2); cmd.u64(20); cmd.u32(2); cmd.u64(0x16); cmd.u32(4); cmd.u32(4); cmd.u32(1); cmd.str("external-gl");
    assert.equal(glFacade.flush(128, cmd.len - 128, 0, 0), "");
    assert.equal(glFacade.uploadExternalBitmap(glBitmap, 20, 0, 0, 0, 0, 1, 0, 0, 0, 4, 4, 1), "");
    const fullUpload = glMock.stats.texSubImageLog.at(-1);
    assert.equal(fullUpload.external, true);
    assert.equal(fullUpload.argc, 7);
    assert.deepEqual(glMock.getUnpackState(), { unpackRowLength: 0, unpackSkipPixels: 0, unpackSkipRows: 0, unpackFlipY: false });

    assert.equal(glFacade.uploadExternalBitmap(glBitmap, 20, 1, 1, 0, 0, 1, 1, 1, 0, 2, 2, 1), "");
    const subUpload = glMock.stats.texSubImageLog.at(-1);
    assert.equal(subUpload.external, true);
    assert.equal(subUpload.argc, 9);
    assert.equal(subUpload.w, 2);
    assert.equal(subUpload.h, 2);
    assert.equal(subUpload.unpackRowLength, 4);
    assert.equal(subUpload.unpackSkipPixels, 1);
    assert.equal(subUpload.unpackSkipRows, 1);
    assert.equal(subUpload.unpackFlipY, false, "UNPACK_FLIP_Y_WEBGL is ignored for ImageBitmap and must stay untouched");
    assert.deepEqual(glMock.getUnpackState(), { unpackRowLength: 0, unpackSkipPixels: 0, unpackSkipRows: 0, unpackFlipY: false });

    cmd.reset(128);
    cmd.u8(2); cmd.u64(21); cmd.u32(2); cmd.u64(0x06); cmd.u32(4); cmd.u32(4); cmd.u32(1); cmd.str("external-gl-no-render-attachment");
    cmd.u8(2); cmd.u64(22); cmd.u32(2); cmd.u64(0x14); cmd.u32(4); cmd.u32(4); cmd.u32(1); cmd.str("external-gl-no-copy-dst");
    cmd.u8(2); cmd.u64(23); cmd.u32(3); cmd.u64(0x16); cmd.u32(4); cmd.u32(4); cmd.u32(1); cmd.str("external-gl-bgra");
    assert.equal(glFacade.flush(128, cmd.len - 128, 0, 0), "");

    const glUploadsBeforeInvalid = glMock.stats.texSubImageLog.length;
    const glInvalid = [
      [[glBitmap, 20, 0, 0, 1, 0, 1, 0, 0, 0, 4, 4, 1], /cannot flip Y/],
      [[glBitmap, 20, 0, 0, 0, 0, 0, 0, 0, 0, 4, 4, 1], /requires premultiplied alpha/],
      [[glBitmap, 20, 0, 0, 0, 2, 1, 0, 0, 0, 4, 4, 1], /unsupported texture color space code: 2/],
      [[glBitmap, 20, 0, 0, 0, 7, 1, 0, 0, 0, 4, 4, 1], /unsupported texture color space code: 7/],
      [[glBitmap, 21, 0, 0, 0, 0, 1, 0, 0, 0, 4, 4, 1], /lacks CopyDestination\|RenderAttachment usage/],
      [[glBitmap, 21, 0, 0, 0, 0, 1, 0, 0, 0, 0, 0, 1], /lacks CopyDestination\|RenderAttachment usage/],
      [[glBitmap, 22, 0, 0, 0, 0, 1, 0, 0, 0, 4, 4, 1], /lacks CopyDestination\|RenderAttachment usage/],
      [[glBitmap, 23, 0, 0, 0, 0, 1, 0, 0, 0, 4, 4, 1], /requires rgba8unorm/],
      [[glBitmap, 20, -1, 0, 0, 0, 1, 0, 0, 0, 2, 2, 1], /non-negative integers/],
      [[glBitmap, 20, 0, 0, 0, 0, 1, -1, 0, 0, 2, 2, 1], /non-negative integers/],
      [[glBitmap, 20, 0.5, 0, 0, 0, 1, 0, 0, 0, 2, 2, 1], /non-negative integers/],
      [[glBitmap, 20, 0, Number.NaN, 0, 0, 1, 0, 0, 0, 2, 2, 1], /non-negative integers/],
      [[glBitmap, 20, 0, 0, 0, 0, 1, 3, 0, 0, 2, 1, 1], /texture region out of bounds/],
      [[glBitmap, 20, 0, 0, 0, 0, 1, 5, 0, 0, 0, 0, 1], /texture region out of bounds/],
      [[glBitmap, 20, 3, 0, 0, 0, 1, 0, 0, 0, 2, 1, 1], /source rectangle out of bounds/],
      [[glBitmap, 20, 5, 0, 0, 0, 1, 0, 0, 0, 0, 0, 1], /source rectangle out of bounds/],
    ];
    for (const [args, pattern] of glInvalid) {
      assert.match(glFacade.uploadExternalBitmap(...args), pattern);
    }
    assert.equal(glFacade.uploadExternalBitmap(glBitmap, 20, 0, 0, 0, 0, 1, 0, 0, 0, 0, 0, 1), "", "valid zero-size copy succeeds as a no-op");
    assert.equal(glMock.stats.texSubImageLog.length, glUploadsBeforeInvalid, "rejected and zero-size GL uploads must not call texSubImage2D");
    assert.equal(glCB.events.device.length, 0, "rejected GL uploads are non-fatal");
    assert.equal(glFacade.uploadExternalBitmap(glBitmap, 20, 0, 0, 0, 1, 1, 0, 0, 0, 4, 4, 1), "", "Display P3 code is accepted");

    glMock.setExternalError(glMock.gl.INVALID_OPERATION);
    assert.match(glFacade.uploadExternalBitmap(glBitmap, 20, 0, 0, 0, 0, 1, 0, 0, 0, 4, 4, 1), /external upload error/);
    assert.equal(glCB.events.device.length, 0, "non-fatal external GL errors must not poison the device");
    glMock.throwOnce("texSubImageExternal", "external upload threw");
    assert.match(glFacade.uploadExternalBitmap(glBitmap, 20, 1, 1, 0, 0, 1, 0, 0, 0, 2, 2, 1), /external upload threw/);
    assert.deepEqual(glMock.getUnpackState(), { unpackRowLength: 0, unpackSkipPixels: 0, unpackSkipRows: 0, unpackFlipY: false });
    assert.equal(glCB.events.device.length, 0);

    glMock.throwOnce("pixelStoreUnpackSkipPixels", "skip pixels failed");
    assert.match(glFacade.uploadExternalBitmap(glBitmap, 20, 1, 1, 0, 0, 1, 0, 0, 0, 2, 2, 1), /skip pixels failed/);
    assert.deepEqual(glMock.getUnpackState(), { unpackRowLength: 0, unpackSkipPixels: 0, unpackSkipRows: 0, unpackFlipY: false });
    glMock.throwOnce("pixelStoreUnpackSkipRows", "skip rows failed");
    assert.match(glFacade.uploadExternalBitmap(glBitmap, 20, 1, 1, 0, 0, 1, 0, 0, 0, 2, 2, 1), /skip rows failed/);
    assert.deepEqual(glMock.getUnpackState(), { unpackRowLength: 0, unpackSkipPixels: 0, unpackSkipRows: 0, unpackFlipY: false });

    // If a prior finally failed and left dirty unpack state, the next fullImage
    // 7-arg upload repairs UNPACK_{ROW_LENGTH,SKIP_PIXELS,SKIP_ROWS} to 0.
    glMock.gl.pixelStorei(glMock.gl.UNPACK_SKIP_PIXELS, 2);
    glMock.throwOnce("pixelStoreUnpackSkipPixels", "dirty skip pixels", 2);
    assert.match(glFacade.uploadExternalBitmap(glBitmap, 20, 1, 1, 0, 0, 1, 0, 0, 0, 2, 2, 1), /dirty skip pixels/);
    assert.equal(glMock.getUnpackState().unpackSkipPixels, 2);
    assert.equal(glFacade.uploadExternalBitmap(glBitmap, 20, 0, 0, 0, 0, 1, 0, 0, 0, 4, 4, 1), "");
    assert.equal(glMock.stats.texSubImageLog.at(-1).argc, 7);
    assert.equal(glMock.stats.texSubImageLog.at(-1).unpackSkipPixels, 0);
    assert.deepEqual(glMock.getUnpackState(), { unpackRowLength: 0, unpackSkipPixels: 0, unpackSkipRows: 0, unpackFlipY: false });

    glMock.setExternalError(glMock.gl.CONTEXT_LOST_WEBGL);
    assert.match(glFacade.uploadExternalBitmap(glBitmap, 20, 0, 0, 0, 0, 1, 0, 0, 0, 4, 4, 1), /context lost/);
    assert.equal(glFacade.liveExternalBitmaps(), 0);
    glFacade.dispose();

    // An unscoped GL error is an uncaptured device error (kind 1): every
    // bitmap, including in-flight decodes, must be closed.
    const errMock = makeMockGL2();
    const errFacade = gpuExecMod.createGPUExecutor({
      canvases: new Map([[1, errMock.canvas]]),
      getWasmMemory: () => mem,
      forceWebGL2: true,
      loadWebGL2Executor: async () => gl2ExecMod,
      loadWebGL2Shaders: async () => shadersMod,
    });
    const errCB = makeFakeCB();
    errFacade.open(1, errCB.cb);
    await flushMicrotasks(12);
    bitmapFactory = async () => makeBitmap();
    const errDecoded = await decode(errFacade, errCB, 400);
    assert.equal(errDecoded.ok, true);
    cmd.reset(128);
    cmd.u8(2); cmd.u64(40); cmd.u32(2); cmd.u64(0x16); cmd.u32(4); cmd.u32(4); cmd.u32(1); cmd.str("external-gl-error");
    assert.equal(errFacade.flush(128, cmd.len - 128, 0, 0), "");
    let resolveGLInFlight;
    const glInFlight = makeBitmap();
    bitmapFactory = () => new Promise((resolve) => { resolveGLInFlight = resolve; });
    errFacade.decodeExternalBitmap(401, 0, 10, [], "image/png", {});
    errMock.pushError(errMock.gl.INVALID_OPERATION);
    errFacade.uploadExternalBitmap(errDecoded.payload.bitmap, 40, 0, 0, 0, 0, 1, 0, 0, 0, 4, 4, 1);
    assert.ok(errCB.events.device.some((event) => event.kind === 1), "unscoped GL error must surface as a device event");
    assert.equal(errFacade.liveExternalBitmaps(), 0);
    resolveGLInFlight(glInFlight);
    await flushMicrotasks(12);
    assert.equal(closedBitmaps.filter((bitmap) => bitmap === glInFlight).length, 1);
    assert.equal(errCB.events.async.some((event) => event.id === 401), false);
    errFacade.dispose();
    bitmapFactory = async () => makeBitmap();

    // The context can be lost during a texSubImage2D call (both 7-arg full and
    // 9-arg subrectangle, with or without a local GL error) or already be lost
    // before pre-validation; every exit must normalize to "WebGL2 context lost",
    // emit kind === 2, and close live bitmaps BEFORE dispose().
    for (const scenario of [
      { name: "7arg_clean_loss", args: (bm) => [bm, 30, 0, 0, 0, 0, 1, 0, 0, 0, 4, 4, 1], err: 0, preLost: false },
      { name: "7arg_error_plus_loss", args: (bm) => [bm, 30, 0, 0, 0, 0, 1, 0, 0, 0, 4, 4, 1], err: 0x0502, preLost: false },
      { name: "9arg_error_plus_loss", args: (bm) => [bm, 30, 1, 1, 0, 0, 1, 1, 1, 0, 2, 2, 1], err: 0x0502, preLost: false },
      { name: "prelost_invalid_flipy", args: (bm) => [bm, 30, 0, 0, 1, 0, 1, 0, 0, 0, 4, 4, 1], err: 0, preLost: true },
      { name: "prelost_invalid_cs", args: (bm) => [bm, 30, 0, 0, 0, 9, 1, 0, 0, 0, 4, 4, 1], err: 0, preLost: true },
    ]) {
      const lostMock = makeMockGL2();
      const lostFacade = gpuExecMod.createGPUExecutor({
        canvases: new Map([[1, lostMock.canvas]]),
        getWasmMemory: () => mem,
        forceWebGL2: true,
        loadWebGL2Executor: async () => gl2ExecMod,
        loadWebGL2Shaders: async () => shadersMod,
      });
      const lostCB = makeFakeCB();
      lostFacade.open(1, lostCB.cb);
      await flushMicrotasks(12);
      const lostDecoded = await decode(lostFacade, lostCB, 300);
      assert.equal(lostDecoded.ok, true, scenario.name);
      assert.equal(lostFacade.liveExternalBitmaps(), 1, scenario.name);
      cmd.reset(128);
      cmd.u8(2); cmd.u64(30); cmd.u32(2); cmd.u64(0x16); cmd.u32(4); cmd.u32(4); cmd.u32(1); cmd.str("external-gl-lost");
      assert.equal(lostFacade.flush(128, cmd.len - 128, 0, 0), "");
      if (scenario.preLost) {
        lostMock.setLost(true);
      } else {
        if (scenario.err) lostMock.setExternalError(scenario.err);
        lostMock.loseOnNextExternalUpload();
      }
      assert.match(lostFacade.uploadExternalBitmap(...scenario.args(lostDecoded.payload.bitmap)), /WebGL2 context lost/, scenario.name);
      assert.ok(lostCB.events.device.some((event) => event.kind === 2), `${scenario.name}: context lost must emit kind 2`);
      assert.equal(lostFacade.liveExternalBitmaps(), 0, `${scenario.name}: live bitmaps must close before dispose()`);
      lostFacade.dispose();
    }
  } finally {
    restoreGlobals();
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
  await testAsyncParallelCompileAndErrorRouting(gl2ExecMod, shadersMod);
  await testGLStateDedupAndInvalidation(gl2ExecMod, shadersMod);
  await testExtraByBindingSlowPaths(gl2ExecMod, shadersMod);
  await testSurfaceColorSpaceContracts(gpuExecMod, gl2ExecMod, shadersMod);
  await testRGBA16FloatExecutors(gpuExecMod, gl2ExecMod, shadersMod);
  await testExternalBitmapExecutors(gpuExecMod, gl2ExecMod, shadersMod);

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
    external_blob_zero_ops: assertHit(gpuCov, gpuSrc, "external:blob_zero_ops", "if (ops.length === 0) return [source];", "function decodeParts(bytes, dataPtr, dataLen, ops) {"),
    external_blob_unmodified_span: assertHit(gpuCov, gpuSrc, "external:blob_unmodified_span", "if (start > cursor) parts.push(source.subarray(cursor, start));", "function decodeParts(bytes, dataPtr, dataLen, ops) {"),
    external_blob_replacement: assertHit(gpuCov, gpuSrc, "external:blob_replacement", "parts.push(bytes.subarray(op.replacementPtr, op.replacementPtr + replacementLen));", "function decodeParts(bytes, dataPtr, dataLen, ops) {"),
    external_blob_bad_replacement_len: assertHit(gpuCov, gpuSrc, "external:blob_bad_replacement_len", 'throw new RangeError("invalid external image replacement length");', "function decodeParts(bytes, dataPtr, dataLen, ops) {"),
    external_close_external_bitmaps_method: assertHit(gpuCov, gpuSrc, "external:close_external_bitmaps_method", "closeExternalBitmaps() {\n      closeExternalBitmaps();", "export function createGPUExecutor(opts = {}) {", "closeExternalBitmaps();"),
    external_gpu_zero_extent_noop: assertHit(gpuCov, gpuSrc, "external:gpu_zero_extent_noop", 'if (w === 0 || h === 0) return "";', "uploadExternalBitmap(bm, texH, srcX, srcY, flipY, colorSpace, premultiply, dstX, dstY, dstZ, w, h, depth) {"),
    external_from_image_retry: assertHit(gpuCov, gpuSrc, "external:from_image_retry", "delete retryOptions.imageOrientation;", "async function createDecodedBitmap(blob, preserveOrientation) {"),
    external_native_blob_retry: assertHit(gpuCov, gpuSrc, "external:native_blob_retry", "const nativeBytes = await blob.arrayBuffer();", "async function runDecode(reqID, entry, blob, preserveOrientation) {"),
    external_cancel_closes_bitmap: assertHit(gpuCov, gpuSrc, "external:cancel_closes_bitmap", "if (bm) safeCall(() => bm.close());\n      return;", "function decodeResult(reqID, entry, ok, payload, bm) {"),
    external_success_publishes_id: assertHit(gpuCov, gpuSrc, "external:success_publishes_id", "externalBitmaps.set(bitmapID, bm);", "function decodeResult(reqID, entry, ok, payload, bm) {"),
    external_close_drains_bitmaps: assertHit(gpuCov, gpuSrc, "external:close_drains_bitmaps", "for (const bm of externalBitmaps.values()) safeCall(() => bm.close());", "function closeExternalBitmaps() {"),
    external_release_deletes_first: assertHit(gpuCov, gpuSrc, "external:release_deletes_first", "externalBitmaps.delete(bitmapID);\n      safeCall(() => bm.close());", "releaseExternalBitmap(bitmapID) {"),
    external_gpu_copy: assertHit(gpuCov, gpuSrc, "external:gpu_copy", "dev.queue.copyExternalImageToTexture(", "uploadExternalBitmap(bm, texH, srcX, srcY, flipY, colorSpace, premultiply, dstX, dstY, dstZ, w, h, depth) {"),
    external_gpu_write_barrier: assertHit(gpuCov, gpuSrc, "external:gpu_write_barrier", "markRootWritten(texH);", "uploadExternalBitmap(bm, texH, srcX, srcY, flipY, colorSpace, premultiply, dstX, dstY, dstZ, w, h, depth) {"),
    external_gpu_nonfatal_error: assertHit(gpuCov, gpuSrc, "external:gpu_nonfatal_error", "return errMessage(err);", "uploadExternalBitmap(bm, texH, srcX, srcY, flipY, colorSpace, premultiply, dstX, dstY, dstZ, w, h, depth) {"),
    external_orientation_preserve_fallback: assertHit(gpuCov, gpuSrc, "external:orientation_preserve_fallback", "if (preserveOrientation) throw new OrientationUnsupportedError();", "async function createDecodedBitmap(blob, preserveOrientation) {"),
    external_orientation_skip_native_retry: assertHit(gpuCov, gpuSrc, "external:orientation_skip_native_retry", "firstErr instanceof OrientationUnsupportedError) throw firstErr;", "async function runDecode(reqID, entry, blob, preserveOrientation) {"),
    external_orientation_fallback_payload: assertHit(gpuCov, gpuSrc, "external:orientation_fallback_payload", "const fallback = err instanceof OrientationUnsupportedError;", "async function runDecode(reqID, entry, blob, preserveOrientation) {"),
    external_uncaptured_closes_wgpu: assertHit(gpuCov, gpuSrc, "external:uncaptured_closes_wgpu", "\n            if (kind === 1 || kind === 2) closeExternalBitmaps();", "export function createGPUExecutor(opts = {}) {", "closeExternalBitmaps();"),
    external_uncaptured_closes_gl2: assertHit(gpuCov, gpuSrc, "external:uncaptured_closes_gl2", "\n          if (kind === 1 || kind === 2) closeExternalBitmaps();", "async function openWebGL2(gen, reqID, cb, primaryErr, reportGL2Err) {", "closeExternalBitmaps();"),
    external_copy_bad_color_space: assertHit(gpuCov, gpuSrc, "external:copy_bad_color_space", "if (!EXTERNAL_BITMAP_COLOR_SPACE[colorSpace]) return `unsupported texture color space code: ${colorSpace}`;", "function validateExternalCopy(tex, bm, srcX, srcY, colorSpace, premultiply, dstX, dstY, dstZ, w, h, depth) {"),
    external_copy_unpremultiplied: assertHit(gpuCov, gpuSrc, "external:copy_unpremultiplied", "if (!premultiply) return \"external bitmap upload requires premultiplied alpha\";", "function validateExternalCopy(tex, bm, srcX, srcY, colorSpace, premultiply, dstX, dstY, dstZ, w, h, depth) {"),
    external_copy_bad_usage: assertHit(gpuCov, gpuSrc, "external:copy_bad_usage", "return \"external bitmap destination lacks CopyDestination|RenderAttachment usage\";", "function validateExternalCopy(tex, bm, srcX, srcY, colorSpace, premultiply, dstX, dstY, dstZ, w, h, depth) {"),
    external_copy_bad_format: assertHit(gpuCov, gpuSrc, "external:copy_bad_format", "return \"external bitmap destination must be rgba8unorm\";", "function validateExternalCopy(tex, bm, srcX, srcY, colorSpace, premultiply, dstX, dstY, dstZ, w, h, depth) {"),
    external_copy_bad_depth: assertHit(gpuCov, gpuSrc, "external:copy_bad_depth", "return `external bitmap copy depth must be 1, got ${depth}`;", "function validateExternalCopy(tex, bm, srcX, srcY, colorSpace, premultiply, dstX, dstY, dstZ, w, h, depth) {"),
    external_copy_bad_integers: assertHit(gpuCov, gpuSrc, "external:copy_bad_integers", "return \"external bitmap copy coordinates must be non-negative integers\";", "function validateExternalCopy(tex, bm, srcX, srcY, colorSpace, premultiply, dstX, dstY, dstZ, w, h, depth) {"),
    external_copy_bad_source_rect: assertHit(gpuCov, gpuSrc, "external:copy_bad_source_rect", "return \"external bitmap source rectangle out of bounds\";", "function validateExternalCopy(tex, bm, srcX, srcY, colorSpace, premultiply, dstX, dstY, dstZ, w, h, depth) {"),
    external_copy_bad_destination_rect: assertHit(gpuCov, gpuSrc, "external:copy_bad_destination_rect", "return \"external bitmap destination rectangle out of bounds\";", "function validateExternalCopy(tex, bm, srcX, srcY, colorSpace, premultiply, dstX, dstY, dstZ, w, h, depth) {"),
    external_gl_reject_flip_y: assertHit(gl2Cov, gl2Src, "external:gl_reject_flip_y", 'errMsg = "webgl2: external bitmap upload cannot flip Y for ImageBitmap sources";', "uploadExternalBitmap(bm, texH, srcX, srcY, flipY, colorSpace, premultiply, dstX, dstY, dstZ, w, h, depth) {"),
    external_gl_reject_unpremultiplied: assertHit(gl2Cov, gl2Src, "external:gl_reject_unpremultiplied", 'errMsg = "webgl2: external bitmap upload requires premultiplied alpha";', "uploadExternalBitmap(bm, texH, srcX, srcY, flipY, colorSpace, premultiply, dstX, dstY, dstZ, w, h, depth) {"),
    external_gl_reject_color_space: assertHit(gl2Cov, gl2Src, "external:gl_reject_color_space", "errMsg = `unsupported texture color space code: ${colorSpace}`;", "uploadExternalBitmap(bm, texH, srcX, srcY, flipY, colorSpace, premultiply, dstX, dstY, dstZ, w, h, depth) {"),
    external_gl_lost_after_upload: assertHit(gl2Cov, gl2Src, "external:gl_lost_after_upload", 'errMsg = "WebGL2 context lost";', "uploadExternalBitmap(bm, texH, srcX, srcY, flipY, colorSpace, premultiply, dstX, dstY, dstZ, w, h, depth) {"),
    external_gl_full_unpack_reset: assertHit(gl2Cov, gl2Src, "external:gl_full_unpack_reset", "setUnpackRowLength(0);\n        setUnpackSkipPixels(0);\n        setUnpackSkipRows(0);", "function uploadExternalBitmapHost(tex, bm, srcX, srcY, dstX, dstY, dstZ, w, h, depth) {"),
    external_gl_reject_usage: assertHit(gl2Cov, gl2Src, "external:gl_reject_usage", "throw new Error(\"webgl2: external bitmap destination lacks CopyDestination|RenderAttachment usage\");", "function uploadExternalBitmapHost(tex, bm, srcX, srcY, dstX, dstY, dstZ, w, h, depth) {"),
    external_gl_reject_format: assertHit(gl2Cov, gl2Src, "external:gl_reject_format", "throw new Error(\"webgl2: external bitmap upload requires rgba8unorm\");", "function uploadExternalBitmapHost(tex, bm, srcX, srcY, dstX, dstY, dstZ, w, h, depth) {"),
    external_gl_reject_integers: assertHit(gl2Cov, gl2Src, "external:gl_reject_integers", "throw new RangeError(\"external bitmap copy coordinates must be non-negative integers\");", "function uploadExternalBitmapHost(tex, bm, srcX, srcY, dstX, dstY, dstZ, w, h, depth) {"),
    external_gl_reject_source_rect: assertHit(gl2Cov, gl2Src, "external:gl_reject_source_rect", "throw new RangeError(\"external bitmap source rectangle out of bounds\");", "function uploadExternalBitmapHost(tex, bm, srcX, srcY, dstX, dstY, dstZ, w, h, depth) {"),
    external_gl_zero_extent_noop: assertHit(gl2Cov, gl2Src, "external:gl_zero_extent_noop", "if (w === 0 || h === 0) return \"\";", "function uploadExternalBitmapHost(tex, bm, srcX, srcY, dstX, dstY, dstZ, w, h, depth) {"),
    external_gl_full_7arg: assertHit(gl2Cov, gl2Src, "external:gl_full_7arg", "gl.texSubImage2D(gl.TEXTURE_2D, 0, dstX, dstY, gl.RGBA, gl.UNSIGNED_BYTE, bm);", "function uploadExternalBitmapHost(tex, bm, srcX, srcY, dstX, dstY, dstZ, w, h, depth) {"),
    external_gl_subrect_9arg: assertHit(gl2Cov, gl2Src, "external:gl_subrect_9arg", "gl.texSubImage2D(gl.TEXTURE_2D, 0, dstX, dstY, w, h, gl.RGBA, gl.UNSIGNED_BYTE, bm);", "function uploadExternalBitmapHost(tex, bm, srcX, srcY, dstX, dstY, dstZ, w, h, depth) {"),
    external_gl_unpack_finally: assertHit(gl2Cov, gl2Src, "external:gl_unpack_finally", "safeCall(() => setUnpackSkipPixels(0));\n      safeCall(() => setUnpackSkipRows(0));", "function uploadExternalBitmapHost(tex, bm, srcX, srcY, dstX, dstY, dstZ, w, h, depth) {"),
    external_gl_nonfatal_error: assertHit(gl2Cov, gl2Src, "external:gl_nonfatal_error", 'if (firstError === "") firstError = `WebGL2 external upload error 0x${err.toString(16)}`;', "function takeExternalUploadError() {"),
    external_gl_context_lost: assertHit(gl2Cov, gl2Src, "external:gl_context_lost", 'markContextLost("WebGL2 context lost");\n        return "WebGL2 context lost";', "function takeExternalUploadError() {"),
    external_skip_pixels_sentinel: assertHit(gl2Cov, gl2Src, "external:skip_pixels_sentinel", "glState.unpackSkipPixels = -1;", "function setUnpackSkipPixels(pixels) {"),
    external_skip_rows_sentinel: assertHit(gl2Cov, gl2Src, "external:skip_rows_sentinel", "glState.unpackSkipRows = -1;", "function setUnpackSkipRows(rows) {"),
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
    gl2_index_extra_alloc: assertHit(gl2Cov, gl2Src, "gl2:index_extra_alloc", "if (extraByBinding === null) extraByBinding = new Map();", "function indexEntriesByBinding(entries) {"),
    gl2_index_extra_set: assertHit(gl2Cov, gl2Src, "gl2:index_extra_set", "if (!extraByBinding.has(b)) extraByBinding.set(b, entry);", "function indexEntriesByBinding(entries) {"),
    gl2_lookup_extra_slow: assertHit(gl2Cov, gl2Src, "gl2:lookup_extra_slow", "return indexed.extraByBinding ? indexed.extraByBinding.get(binding) : undefined;", "function lookupBinding(indexed, binding) {"),
    gl2_validate_extra_ubo: assertHit(gl2Cov, gl2Src, "gl2:validate_extra_ubo", "const match = lookupBinding(bgl, b.binding);", "function validatePipelineMetadata(meta, layoutEntry, format, srcFactor, arrayStride, attributes) {"),
    gl2_bind_extra_ubo: assertHit(gl2Cov, gl2Src, "gl2:bind_extra_ubo", "const entry = lookupBinding(bg, block.binding);", "function bindDrawResources(pipe, bindGroups, vertexBuf, firstInstance) {"),
    gl2_begin_null_lost: assertHit(gl2Cov, gl2Src, "gl2:begin_null_lost", 'if (!ensureGLAliveOrMarkLost()) {\n          throw new Error("WebGL2 context lost");\n        }', "function beginProgramCompileAndLink(meta) {", 'throw new Error("WebGL2 context lost");'),
    gl2_begin_null_alive: assertHit(gl2Cov, gl2Src, "gl2:begin_null_alive", "throw new Error(`failed to allocate WebGL2 shader/program objects (${meta.key})`);", "function beginProgramCompileAndLink(meta) {"),
    gl2_read_link_vs: assertHit(gl2Cov, gl2Src, "gl2:read_link_vs", "return `vertex shader compile failed (${ph.key}): ${gl.getShaderInfoLog(ph.vs) || \"\"}`;", "function readLinkFailureReason(ph) {"),
    gl2_read_link_fs: assertHit(gl2Cov, gl2Src, "gl2:read_link_fs", "return `fragment shader compile failed (${ph.key}): ${gl.getShaderInfoLog(ph.fs) || \"\"}`;", "function readLinkFailureReason(ph) {"),
    gl2_read_link_prog: assertHit(gl2Cov, gl2Src, "gl2:read_link_prog", "return `program link failed (${ph.key}): ${gl.getProgramInfoLog(ph.prog) || \"\"}`;", "function readLinkFailureReason(ph) {"),
    gl2_read_link_lost: assertHit(gl2Cov, gl2Src, "gl2:read_link_lost", "if (ph.vs && !gl.getShaderParameter(ph.vs, gl.COMPILE_STATUS)) {\n      if (!ensureGLAliveOrMarkLost()) return \"WebGL2 context lost\";", "function readLinkFailureReason(ph) {", 'return "WebGL2 context lost";'),
    gl2_finalize_ready_early: assertHit(gl2Cov, gl2Src, "gl2:finalize_ready_early", 'if (ph.linkState === "Ready") return true;', "function finalizeProgram(ph, opts = {}) {"),
    gl2_finalize_failed_early: assertHit(gl2Cov, gl2Src, "gl2:finalize_failed_early", 'if (ph.linkState === "Failed") return false;', "function finalizeProgram(ph, opts = {}) {"),
    gl2_finalize_invalid_block: assertHit(gl2Cov, gl2Src, "gl2:finalize_invalid_block", "`missing uniform block ${block.blockName} in ${ph.key}`;\n          cleanupFailedProgram(ph, msg);\n          return false;", "function finalizeProgram(ph, opts = {}) {"),
    gl2_finalize_null_sampler: assertHit(gl2Cov, gl2Src, "gl2:finalize_null_sampler", "`missing sampler uniform ${s.uniformName} in ${ph.key}`;\n          cleanupFailedProgram(ph, msg);\n          return false;", "function finalizeProgram(ph, opts = {}) {"),
    gl2_finalize_catch: assertHit(gl2Cov, gl2Src, "gl2:finalize_catch", "cleanupFailedProgram(ph, errMessage(err));\n      return false;", "function finalizeProgram(ph, opts = {}) {"),
    gl2_finalize_delete_shaders: assertHit(gl2Cov, gl2Src, "gl2:finalize_delete_shaders", "deleteProgramShaders(gl, ph);", "function finalizeProgram(ph, opts = {}) {"),
    gl2_handle_fail_scope_match: assertHit(gl2Cov, gl2Src, "gl2:handle_fail_scope_match", 'if (hasMatchingErrorScope("validation")) {\n        routeGLError("validation", msg);\n        return;\n      }', "function handleProgramFailure(ph, caller) {"),
    gl2_handle_fail_scope_nomatch: assertHit(gl2Cov, gl2Src, "gl2:handle_fail_scope_nomatch", '      if (!ph.uncapturedReported) {\n        ph.uncapturedReported = true;\n        routeGLError("validation", msg);\n      }\n      return;', "function handleProgramFailure(ph, caller) {"),
    gl2_handle_fail_draw_throw: assertHit(gl2Cov, gl2Src, "gl2:handle_fail_draw_throw", 'if (caller === "draw" || caller === "waitIdle") {\n      ph.uncapturedReported = true;\n      throw new Error(msg);\n    }', "function handleProgramFailure(ph, caller) {"),
    gl2_handle_fail_uncaptured: assertHit(gl2Cov, gl2Src, "gl2:handle_fail_uncaptured", 'if (!ph.uncapturedReported) {\n      ph.uncapturedReported = true;\n      routeGLError("validation", msg);\n    }', "function handleProgramFailure(ph, caller) {"),
    gl2_poll_throw: assertHit(gl2Cov, gl2Src, "gl2:poll_throw", "handleProgramFailure(ph, \"poll\");\n        if (!isGLAlive()) break;\n        continue;", "function pollCompletedPrograms() {"),
    gl2_poll_fail: assertHit(gl2Cov, gl2Src, "gl2:poll_fail", "if (!finalizeProgram(ph, { keepProgramBound: false })) {\n        handleProgramFailure(ph, \"poll\");", "function pollCompletedPrograms() {"),
    gl2_finalize_pending_first_err: assertHit(gl2Cov, gl2Src, "gl2:finalize_pending_first_err", "if (!firstErr) firstErr = err;", "function finalizePendingPrograms(caller) {"),
    gl2_destroy_linking: assertHit(gl2Cov, gl2Src, "gl2:destroy_linking", 'if (isGLAlive() && host.linkState === "Linking") {\n          if (!finalizeProgram(host, { keepProgramBound: false })) {\n            handleProgramFailure(host, "destroy");\n          }\n        }', "function destroyHost(host) {"),
    gl2_active_tex_sentinel: assertHit(gl2Cov, gl2Src, "gl2:active_tex_sentinel", "glState.activeTexUnit = -1;", "function setActiveTexture(unit) {"),
    gl2_upload_tex_unit_fallback: assertHit(gl2Cov, gl2Src, "gl2:upload_tex_unit_fallback", "const unit = glState.activeTexUnit >= 0 ? glState.activeTexUnit : 0;", "function uploadTexture2D(tex, data, ox, oy, oz, lOff, bpr, w, h, d) {"),
    gl2_create_tex_unit_fallback: assertHit(gl2Cov, gl2Src, "gl2:create_tex_unit_fallback", "const unit = glState.activeTexUnit >= 0 ? glState.activeTexUnit : 0;", "function execCreateOp(op, r) {"),
    gl2_set_prog_sentinel: assertHit(gl2Cov, gl2Src, "gl2:set_prog_sentinel", "glState.program = undefined;", "function setProgram(prog) {"),
    gl2_set_blend_sentinel: assertHit(gl2Cov, gl2Src, "gl2:set_blend_sentinel", "glState.blendSrcRGB = -1;", "function setBlendSrcFactor(glSrc) {"),
    gl2_init_static_sentinel: assertHit(gl2Cov, gl2Src, "gl2:init_static_sentinel", "glState.staticPassInitialized = false;", "function initStaticPassState() {"),
    gl2_set_colormask_sentinel: assertHit(gl2Cov, gl2Src, "gl2:set_colormask_sentinel", "glState.colorMask = -1;", "function setColorMask(mask) {"),
    gl2_set_scissor_en_sentinel: assertHit(gl2Cov, gl2Src, "gl2:set_scissor_en_sentinel", "glState.scissorEnabled = undefined;", "function setScissorEnabled(enabled) {"),
    gl2_set_scissor_rect_sentinel: assertHit(gl2Cov, gl2Src, "gl2:set_scissor_rect_sentinel", "glState.scissorX = -1;", "function setScissorRect(x, y, w, h) {"),
    gl2_set_viewport_sentinel: assertHit(gl2Cov, gl2Src, "gl2:set_viewport_sentinel", "glState.vpW = -1;", "function setViewport(w, h) {"),
    gl2_set_clear_sentinel: assertHit(gl2Cov, gl2Src, "gl2:set_clear_sentinel", "glState.clearR = Number.NaN;", "function setClearColor(r, g, b, a) {"),
    gl2_set_fb_sentinel: assertHit(gl2Cov, gl2Src, "gl2:set_fb_sentinel", "glState.readFB = undefined;\n      glState.drawFB = undefined;", "function setFramebuffer(fb) {"),
    gl2_set_readfb_sentinel: assertHit(gl2Cov, gl2Src, "gl2:set_readfb_sentinel", "glState.readFB = undefined;", "function setReadFramebuffer(fb) {"),
    gl2_set_drawfb_sentinel: assertHit(gl2Cov, gl2Src, "gl2:set_drawfb_sentinel", "glState.drawFB = undefined;", "function setDrawFramebuffer(fb) {"),
    gl2_bind_tex_sentinel: assertHit(gl2Cov, gl2Src, "gl2:bind_tex_sentinel", "glState.tex2D[unit] = undefined;", "function bindTexture2D(unit, glTex) {"),
    gl2_bind_sampler_sentinel: assertHit(gl2Cov, gl2Src, "gl2:bind_sampler_sentinel", "glState.samplers[unit] = undefined;", "function bindSampler(unit, glSampler) {"),
    gl2_set_buf_sentinel_array: assertHit(gl2Cov, gl2Src, "gl2:set_buf_sentinel_array", "if (isArray) glState.arrayBuffer = undefined;", "function setBuffer(target, glBuf) {"),
    gl2_set_buf_sentinel_uniform: assertHit(gl2Cov, gl2Src, "gl2:set_buf_sentinel_uniform", "else glState.uniformBuffer = undefined;", "function setBuffer(target, glBuf) {"),
    gl2_set_enabled_mask_resync: assertHit(gl2Cov, gl2Src, "gl2:set_enabled_mask_resync", "const diff = resync ? 0xffff : (glState.enabledAttribMask ^ wantMask);", "function setEnabledAttribMask(wantMask) {"),
    gl2_set_enabled_mask_sentinel: assertHit(gl2Cov, gl2Src, "gl2:set_enabled_mask_sentinel", "glState.enabledAttribMask = -1;", "function setEnabledAttribMask(wantMask) {"),
    gl2_prelink_drain_lost: assertHit(gl2Cov, gl2Src, "gl2:prelink_drain_lost", "if (!ensureGLAliveOrMarkLost()) {\n        throw new Error(\"WebGL2 context lost\");\n      }", "function prelinkSubmitPrograms(ops, failedOut) {"),
    gl2_prelink_finally_report: assertHit(gl2Cov, gl2Src, "gl2:prelink_finally_report", "if (!failedPrelinked[i].uncapturedReported) {\n          handleProgramFailure(failedPrelinked[i], \"poll\");\n        }", "function execSubmit(cmd, seq) {"),
    gl2_destroy_uniform_buf: assertHit(gl2Cov, gl2Src, "gl2:destroy_uniform_buf", "if (ctx && glState.uniformBuffer === host.glBuf) safeCall(() => setBuffer(ctx.UNIFORM_BUFFER, null));", "function destroyHost(host) {"),
    gl2_set_ubo_range_sentinel: assertHit(gl2Cov, gl2Src, "gl2:set_ubo_range_sentinel", "glState.uboSlots[slot] = undefined;", "function setUniformBufferRange(slot, glBuf, offset, size) {"),
    gl2_set_attrib_ptr_sentinel: assertHit(gl2Cov, gl2Src, "gl2:set_attrib_ptr_sentinel", "glState.attribPtr[loc] = undefined;", "function setVertexAttribPointer(loc, glBuf, stride, offset) {"),
    gl2_set_attrib_div_sentinel: assertHit(gl2Cov, gl2Src, "gl2:set_attrib_div_sentinel", "glState.divisorSetMask &= ~bit;", "function setVertexAttribDivisor1(loc) {"),
    gl2_set_unpack_sentinel: assertHit(gl2Cov, gl2Src, "gl2:set_unpack_sentinel", "glState.unpackAlign = -1;", "function setUnpackAlignment(align) {"),
    gl2_set_unpack_row_length_sentinel: assertHit(gl2Cov, gl2Src, "gl2:set_unpack_row_length_sentinel", "glState.unpackRowLength = -1;", "function setUnpackRowLength(rowLength) {"),
    gl2_upload_rgba8_row_length: assertHit(gl2Cov, gl2Src, "gl2:upload_rgba8_row_length", "rowLength = effBpr / spec.bpp;\n      uploadView = data.subarray(lOff, lOff + needBytes);", "function uploadTexture2D(tex, data, ox, oy, oz, lOff, bpr, w, h, d) {"),
    gl2_upload_rgba32f_row_length: assertHit(gl2Cov, gl2Src, "gl2:upload_rgba32f_row_length", "rowLength = effBpr / spec.bpp;\n        uploadView = new Float32Array(data.buffer, absOff, needBytes / 4);", "function uploadTexture2D(tex, data, ox, oy, oz, lOff, bpr, w, h, d) {"),
    gl2_upload_h1_tight: assertHit(gl2Cov, gl2Src, "gl2:upload_h1_tight", "else if (h === 1 || effBpr === tightRow) {\n      uploadView = data.subarray(lOff, lOff + tightTotal);", "function uploadTexture2D(tex, data, ox, oy, oz, lOff, bpr, w, h, d) {"),
    gl2_upload_unaligned_scratch: assertHit(gl2Cov, gl2Src, "gl2:upload_unaligned_scratch", "const dst = new Uint8Array(ensureUploadScratch(tightTotal), 0, tightTotal);\n      for (let row = 0; row < h; row += 1) {\n        const s = lOff + row * effBpr;", "function uploadTexture2D(tex, data, ox, oy, oz, lOff, bpr, w, h, d) {"),
    gl2_upload_row_length_reset: assertHit(gl2Cov, gl2Src, "gl2:upload_row_length_reset", "if (rowLength > 0 || glState.unpackRowLength !== 0) {\n        safeCall(() => setUnpackRowLength(0));\n      }", "function uploadTexture2D(tex, data, ox, oy, oz, lOff, bpr, w, h, d) {"),
    gl2_set_pack_sentinel: assertHit(gl2Cov, gl2Src, "gl2:set_pack_sentinel", "glState.packAlign = -1;", "function setPackAlignment(align) {"),
    gl2_ensure_scratch_invalidate: assertHit(gl2Cov, gl2Src, "gl2:ensure_scratch_invalidate", "invalidateUBOSlotsForBuffer(slot.glBuf);", "function ensureScratchUBO(bindingPoint, byteLen) {"),
    gl2_close_pending_programs: assertHit(gl2Cov, gl2Src, "gl2:close_pending_programs", "for (const host of pendingPrograms) seen.add(host);", "function closeFence() {"),
    gl2_wait_idle_finish_first: assertHit(gl2Cov, gl2Src, "gl2:wait_idle_finish_first", "finalizePendingPrograms(\"waitIdle\");", "waitIdle(reqID) {"),
    gl2_present_flush_gated: assertHit(gl2Cov, gl2Src, "gl2:present_flush_gated", "if (glState.hasUnflushedCommands) {\n      gl.flush();\n      glState.hasUnflushedCommands = false;\n    }", "function handleSyncPresent(argDV, outPtr, outCap) {"),
    gl2_apply_pipe_fail_return: assertHit(gl2Cov, gl2Src, "gl2:apply_pipe_fail_return", "handleProgramFailure(ph, \"draw\");\n      return false;", "function applyPipelineState(pipe, target) {"),
    gl2_submit_applied_pipe_null: assertHit(gl2Cov, gl2Src, "gl2:submit_applied_pipe_null", "if (curPipe !== appliedPipe && !applyPipelineState(curPipe, target)) {\n              appliedPipe = null;\n              break;\n            }", "function execSubmit(cmd, seq) {"),
    gl2_ext_throw_catch: assertHit(gl2Cov, gl2Src, "gl2:ext_throw_catch", "parallelCompileExt = null;\n    }", "function execOpen(reqID, cb) {"),
    gpu_cs_rollback_ok: assertHit(gpuCov, gpuSrc, "gpu:cs_rollback_ok", "surf.configured = true;\n      return writeSyncConfigRejection(outPtr, outCap, SYNC_CONFIG_REJECTED, applyErr);", "function handleSyncConfigureSurface(argDV, outPtr, outCap) {"),
    gpu_cs_recovery_failed: assertHit(gpuCov, gpuSrc, "gpu:cs_recovery_failed", "return writeSyncConfigRejection(\n        outPtr,\n        outCap,\n        SYNC_CONFIG_RECOVERY_FAILED,", "function handleSyncConfigureSurface(argDV, outPtr, outCap) {"),
    gpu_cs_init_p3_reject: assertHit(gpuCov, gpuSrc, "gpu:cs_init_p3_reject", 'if (wantCS !== "srgb") {\n        return writeSyncConfigRejection(outPtr, outCap, SYNC_CONFIG_REJECTED, applyErr);', "function handleSyncConfigureSurface(argDV, outPtr, outCap) {"),
    gpu_cs_probe_scope: assertHit(gpuCov, gpuSrc, "gpu:cs_probe_scope", "scopeErr = await dev.popErrorScope();", "async function probeCanvasConfigure(dev, cfg, checkApplied, gen) {"),
    gpu_hdr_probe_bool: assertHit(gpuCov, gpuSrc, "gpu:hdr_probe_bool", 'if (typeof supportsExtendedLinearSRGB === "boolean") {\n      return supportsExtendedLinearSRGB;', "async function probeExtendedLinearSRGB(dev, gen) {", "return supportsExtendedLinearSRGB;"),
    gpu_hdr_probe_fn: assertHit(gpuCov, gpuSrc, "gpu:hdr_probe_fn", "return Boolean(await supportsExtendedLinearSRGB(dev));", "async function probeExtendedLinearSRGB(dev, gen) {"),
    gpu_hdr_probe_fn_catch: assertHit(gpuCov, gpuSrc, "gpu:hdr_probe_fn_catch", "} catch {\n        return false;", "async function probeExtendedLinearSRGB(dev, gen) {", "return false;"),
    gpu_hdr_probe_canvas: assertHit(gpuCov, gpuSrc, "gpu:hdr_probe_canvas", 'applied.toneMapping.mode === "extended"', "async function probeExtendedLinearSRGB(dev, gen) {"),
    gpu_hdr_caps_append: assertHit(gpuCov, gpuSrc, "gpu:hdr_caps_append", "fmts.push(FORMAT_RGBA16FLOAT);", "function handleSyncSurfaceCaps(argDV, outPtr, outCap) {"),
    gpu_hdr_invalid_pair: assertHit(gpuCov, gpuSrc, "gpu:hdr_invalid_pair", "if (!wantCS || !isValidSurfaceColorPair(format, colorSpace)) {\n      const msg = `unsupported surface format/colorSpace pair: format=${format} colorSpace=${colorSpace}`;\n      return rejectSurfaceConfig(surf, outPtr, outCap, msg);", "function handleSyncConfigureSurface(argDV, outPtr, outCap) {", "return rejectSurfaceConfig(surf, outPtr, outCap, msg);"),
    gpu_hdr_unsupported_cap: assertHit(gpuCov, gpuSrc, "gpu:hdr_unsupported_cap", "if (!capSupported) {\n      const msg = `surface color space ${wantCS} is unsupported on this browser`;\n      return rejectSurfaceConfig(surf, outPtr, outCap, msg);", "function handleSyncConfigureSurface(argDV, outPtr, outCap) {", "return rejectSurfaceConfig(surf, outPtr, outCap, msg);"),
    gpu_hdr_tone_extended: assertHit(gpuCov, gpuSrc, "gpu:hdr_tone_extended", 'const wantToneMode = colorSpace === COLOR_SPACE_EXTENDED_LINEAR_SRGB ? "extended" : "standard";', "function handleSyncConfigureSurface(argDV, outPtr, outCap) {"),
    gpu_hdr_verify_fmt_16f: assertHit(gpuCov, gpuSrc, "gpu:hdr_verify_fmt_16f", 'if (wantFmt === "rgba16float") {\n      if (applied.format !== wantFmt) {\n        return `applied format ${String(applied.format)} != ${wantFmt}`;', "function verifyConfiguredSurface(ctx, wantFmt, wantCS, wantToneMode) {", "return `applied format ${String(applied.format)} != ${wantFmt}`;"),
    gpu_hdr_verify_fmt_8bit: assertHit(gpuCov, gpuSrc, "gpu:hdr_verify_fmt_8bit", "else if (applied.format !== undefined && applied.format !== wantFmt) {\n      return `applied format ${String(applied.format)} != ${wantFmt}`;", "function verifyConfiguredSurface(ctx, wantFmt, wantCS, wantToneMode) {", "return `applied format ${String(applied.format)} != ${wantFmt}`;"),
    gpu_hdr_verify_tone_ext: assertHit(gpuCov, gpuSrc, "gpu:hdr_verify_tone_ext", 'if (wantToneMode !== "standard") {\n      if (appliedToneMode !== wantToneMode) {\n        return `applied toneMapping.mode ${String(appliedToneMode)} != ${wantToneMode}`;', "function verifyConfiguredSurface(ctx, wantFmt, wantCS, wantToneMode) {", "return `applied toneMapping.mode ${String(appliedToneMode)} != ${wantToneMode}`;"),
    gpu_hdr_verify_tone_std: assertHit(gpuCov, gpuSrc, "gpu:hdr_verify_tone_std", 'else if (appliedToneMode !== undefined && appliedToneMode !== "standard") {\n      return `applied toneMapping.mode ${String(appliedToneMode)} != standard`;', "function verifyConfiguredSurface(ctx, wantFmt, wantCS, wantToneMode) {", "return `applied toneMapping.mode ${String(appliedToneMode)} != standard`;"),
    gpu_hdr_restore_verify_fail: assertHit(gpuCov, gpuSrc, "gpu:hdr_restore_verify_fail", 'if (restoreErr !== "") {\n        throw new Error(restoreErr);', "function handleSyncConfigureSurface(argDV, outPtr, outCap) {", "throw new Error(restoreErr);"),
    gl2_cs_readback_reject: assertHit(gl2Cov, gl2Src, "gl2:cs_readback_reject", "return writeSyncConfigRejection(outPtr, outCap, SYNC_CONFIG_REJECTED, csErr);", "function handleSyncConfigureSurface(argDV, outPtr, outCap) {"),
    gl2_cs_recovery_failed: assertHit(gl2Cov, gl2Src, "gl2:cs_recovery_failed", "surf.configured = false;\n          return writeSyncConfigRejection(outPtr, outCap, SYNC_CONFIG_RECOVERY_FAILED,", "function handleSyncConfigureSurface(argDV, outPtr, outCap) {"),
    gl2_hdr_invalid_pair: assertHit(gl2Cov, gl2Src, "gl2:hdr_invalid_pair", "if (!isValidSurfaceColorPair(format, colorSpace)) {\n      const msg = `invalid webgl2 surface format/colorSpace pair: format=${format} colorSpace=${colorSpace}`;\n      return writeSyncConfigRejection(outPtr, outCap, SYNC_CONFIG_REJECTED, msg);", "function handleSyncConfigureSurface(argDV, outPtr, outCap) {", "return writeSyncConfigRejection(outPtr, outCap, SYNC_CONFIG_REJECTED, msg);"),
    gl2_hdr_reject_rgba16f: assertHit(gl2Cov, gl2Src, "gl2:hdr_reject_rgba16f", '"webgl2 surface does not support rgba16float HDR presentation"', "function handleSyncConfigureSurface(argDV, outPtr, outCap) {"),
    gl2_hdr_reject_non_rgba8: assertHit(gl2Cov, gl2Src, "gl2:hdr_reject_non_rgba8", "`webgl2 surface supports only rgba8unorm, got format ${format}`", "function handleSyncConfigureSurface(argDV, outPtr, outCap) {"),
    gl2_cs_probe_p3: assertHit(gl2Cov, gl2Src, "gl2:cs_probe_p3", "return [COLOR_SPACE_SRGB, COLOR_SPACE_DISPLAY_P3];", "function probeWebGL2ColorSpaces(glCtx) {"),
    gl2_cs_probe_fn: assertHit(gl2Cov, gl2Src, "gl2:cs_probe_fn", 'if (typeof supportsDisplayP3 === "function") {', "function probeWebGL2ColorSpaces(glCtx) {"),
    gpu_rgba16float_map: assertHit(gpuCov, gpuSrc, "gpu:rgba16float_map", "const fmt = TEXTURE_FORMAT[code];", "function mapTextureFormat(code) {"),
    gl2_rgba16float_spec: assertHit(gl2Cov, gl2Src, "gl2:rgba16float_spec", "return { internalFormat: gl.RGBA16F, format: gl.RGBA, type: gl.HALF_FLOAT, bpp: 8 };", "function glTextureFormatSpec(gl, format) {"),
    gl2_rgba16float_open_capability: assertHit(gl2Cov, gl2Src, "gl2:rgba16float_open_capability", 'hasColorBufferFloat16 = Boolean(gl.getExtension("EXT_color_buffer_float") || gl.getExtension("EXT_color_buffer_half_float"));', "function execOpen(reqID, cb) {"),
    gl2_rgba16float_create_gate: assertHit(gl2Cov, gl2Src, "gl2:rgba16float_create_gate", 'throw new Error("webgl2: rgba16float texture requires EXT_color_buffer_float or EXT_color_buffer_half_float");', "function execCreateOp(op, r) {"),
    gl2_rgba16float_fbo_gate: assertHit(gl2Cov, gl2Src, "gl2:rgba16float_fbo_gate", 'throw new Error("webgl2: rgba16float framebuffer requires a color-buffer-float extension");', "function ensureTextureFBO(tex) {"),
    gl2_rgba16float_pipeline_gate: assertHit(gl2Cov, gl2Src, "gl2:rgba16float_pipeline_gate", 'throw new Error("webgl2: rgba16float pipeline requires a color-buffer-float extension");', "function execCreateRenderPipeline(r) {"),
    gl2_rgba16float_upload_direct: assertHit(gl2Cov, gl2Src, "gl2:rgba16float_upload_direct", "uploadView = new Uint16Array(data.buffer, absOff, tightTotal / 2);", "function uploadTexture2D(tex, data, ox, oy, oz, lOff, bpr, w, h, d) {"),
    gl2_rgba16float_upload_rows: assertHit(gl2Cov, gl2Src, "gl2:rgba16float_upload_rows", "uploadView = new Uint16Array(data.buffer, absOff, needBytes / 2);", "function uploadTexture2D(tex, data, ox, oy, oz, lOff, bpr, w, h, d) {"),
    gl2_rgba16float_upload_scratch: assertHit(gl2Cov, gl2Src, "gl2:rgba16float_upload_scratch", "uploadView = new Uint16Array(scratch, 0, tightTotal / 2);", "function uploadTexture2D(tex, data, ox, oy, oz, lOff, bpr, w, h, d) {"),
    gl2_rgba16float_read_float: assertHit(gl2Cov, gl2Src, "gl2:rgba16float_read_float", "gl.readPixels(op.sx, srcY, op.w, op.h, gl.RGBA, gl.FLOAT, floatPixels);", "function execCopyTexToBufReplay(op) {"),
    gl2_rgba16float_nan: assertHit(gl2Cov, gl2Src, "gl2:rgba16float_nan", "return sign | 0x7c00 | (payload === 0 ? 1 : payload);", "function f32ToF16(bits) {"),
    gl2_rgba16float_subnormal_round: assertHit(gl2Cov, gl2Src, "gl2:rgba16float_subnormal_round", "if (remainder > halfway || (remainder === halfway && (half & 1) !== 0)) half += 1;", "function f32ToF16(bits) {"),
    gl2_rgba16float_normal_round: assertHit(gl2Cov, gl2Src, "gl2:rgba16float_normal_round", "if (remainder > 0x1000 || (remainder === 0x1000 && (halfMantissa & 1) !== 0)) {", "function f32ToF16(bits) {"),
    gl2_rgba16float_round_carry: assertHit(gl2Cov, gl2Src, "gl2:rgba16float_round_carry", "if (halfMantissa === 0x400) {", "function f32ToF16(bits) {"),
    gl2_rgba16float_copy_bits: assertHit(gl2Cov, gl2Src, "gl2:rgba16float_copy_bits", "const half = f32ToF16(sourceBits[sourceOffset + i * 4 + channel]);", "function copyRGBA16FloatPixels(source, sourceOffset, destination, destinationOffset, pixelCount) {"),
  };
  console.log("V8_ASSERT_HIT_PASS", JSON.stringify(hitCounts));
  console.log("ALL NODE GPU/WEBGL2 EXECUTOR TESTS & V8 COVERAGE SELF-CHECKS PASSED");
}

main().catch((err) => {
  console.error(err);
  process.exit(1);
});
