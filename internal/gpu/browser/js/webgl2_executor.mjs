// Worker-side WebGL2 fallback executor implementing the frozen 10-method
// contract consumed by internal/gpu/browser (ADR-084 stage 5A-2).
// Zero static external imports: generated shader metadata and sha256Hex are
// injected via createWebGL2Executor({ canvases, getWasmMemory, preserveDrawingBuffer, shaders }).

const MAX_SAFE_INT = 9007199254740991;
const MAX_SAFE_HI = 0x1fffff;
const WRITE_TEXTURE_META_SIZE = 40;
const MAX_GL_ERROR_DRAIN = 64;

const OP_CREATE_BUFFER = 1;
const OP_CREATE_TEXTURE = 2;
const OP_CREATE_TEXTURE_VIEW = 3;
const OP_CREATE_SAMPLER = 4;
const OP_CREATE_SHADER_MODULE = 5;
const OP_CREATE_BIND_GROUP_LAYOUT = 6;
const OP_CREATE_PIPELINE_LAYOUT = 7;
const OP_CREATE_BIND_GROUP = 8;
const OP_CREATE_RENDER_PIPELINE = 9;
const OP_CREATE_COMMAND_ENCODER = 10;
const OP_RELEASE_BUFFER = 11;
const OP_RELEASE_TEXTURE = 12;
const OP_RELEASE_TEXTURE_VIEW = 13;
const OP_RELEASE_SAMPLER = 14;
const OP_RELEASE_SHADER_MODULE = 15;
const OP_RELEASE_BIND_GROUP_LAYOUT = 16;
const OP_RELEASE_PIPELINE_LAYOUT = 17;
const OP_RELEASE_BIND_GROUP = 18;
const OP_RELEASE_RENDER_PIPELINE = 19;
const OP_RELEASE_COMMAND_ENCODER = 20;
const OP_RELEASE_COMMAND_BUFFER = 21;
const OP_WRITE_BUFFER = 22;
const OP_WRITE_TEXTURE = 23;
const OP_COPY_TEXTURE_TO_TEXTURE = 24;
const OP_COPY_TEXTURE_TO_BUFFER = 25;
const OP_BEGIN_RENDER_PASS = 26;
const OP_SET_PIPELINE = 27;
const OP_SET_BIND_GROUP = 28;
const OP_SET_VERTEX_BUFFER = 29;
const OP_SET_SCISSOR_RECT = 30;
const OP_DRAW = 31;
const OP_END_RENDER_PASS = 32;
const OP_FINISH = 33;
const OP_SUBMIT = 34;
const OP_FLUSH_WRITES = 35;

const SYNC_CREATE_SURFACE = 1;
const SYNC_SURFACE_CAPABILITIES = 2;
const SYNC_CONFIGURE_SURFACE = 3;
const SYNC_UNCONFIGURE_SURFACE = 4;
const SYNC_CURRENT_TEXTURE = 5;
const SYNC_PRESENT = 6;
const SYNC_RELEASE_SURFACE = 7;

const FORMAT_R8UNORM = 1;
const FORMAT_RGBA8UNORM = 2;
const FORMAT_BGRA8UNORM = 3;
const FORMAT_RGBA32FLOAT = 4;

const ALPHA_MODE_OPAQUE = 1;
const SURFACE_STATUS_OPTIMAL = 1;
const SURFACE_STATUS_LOST = 5;

const BUFFER_USAGE_MAP_READ = 0x0001;
const BUFFER_USAGE_VERTEX = 0x0020;
const BUFFER_USAGE_UNIFORM = 0x0040;
const BUFFER_USAGE_STORAGE = 0x0080;

const ADAPTER_TYPE_OTHER = 0;

const utf8Decoder = new TextDecoder("utf-8");
const utf8Encoder = new TextEncoder();

function errMessage(err) {
  if (!err) return "unknown error";
  if (typeof err === "string") return err;
  return err.message ? String(err.message) : String(err);
}

function safeCall(fn) {
  try {
    fn();
  } catch {
    // Cleanup paths must not abort teardown.
  }
}

function readSafeU64FromDV(dv, off) {
  const lo = dv.getUint32(off, true);
  const hi = dv.getUint32(off + 4, true);
  if (hi > MAX_SAFE_HI) {
    throw new RangeError(`u64 exceeds JS safe integer: hi=${hi} lo=${lo}`);
  }
  return hi * 0x100000000 + lo;
}

function formatBytesPerPixel(format) {
  switch (format) {
    case FORMAT_R8UNORM:
      return 1;
    case FORMAT_RGBA8UNORM:
    case FORMAT_BGRA8UNORM:
      return 4;
    case FORMAT_RGBA32FLOAT:
      return 16;
    default:
      throw new Error(`unsupported texture format code: ${format}`);
  }
}

function glTextureFormatSpec(gl, format) {
  switch (format) {
    case FORMAT_R8UNORM:
      return { internalFormat: gl.R8, format: gl.RED, type: gl.UNSIGNED_BYTE, bpp: 1 };
    case FORMAT_RGBA8UNORM:
    case FORMAT_BGRA8UNORM:
      return { internalFormat: gl.RGBA8, format: gl.RGBA, type: gl.UNSIGNED_BYTE, bpp: 4 };
    case FORMAT_RGBA32FLOAT:
      return { internalFormat: gl.RGBA32F, format: gl.RGBA, type: gl.FLOAT, bpp: 16 };
    default:
      throw new Error(`unsupported texture format code: ${format}`);
  }
}

function glBlendFactor(gl, code) {
  switch (code) {
    case 0:
      return gl.ONE;
    case 1:
      return gl.SRC_ALPHA;
    case 2:
      return gl.ONE_MINUS_SRC_ALPHA;
    default:
      throw new Error(`unsupported blend factor code: ${code}`);
  }
}

function checkBufferUsageAndTarget(gl, usage) {
  if ((usage & BUFFER_USAGE_STORAGE) !== 0) {
    throw new Error("webgl2: storage buffers are not supported");
  }
  const isVertex = (usage & BUFFER_USAGE_VERTEX) !== 0;
  const isUniform = (usage & BUFFER_USAGE_UNIFORM) !== 0;
  const isMapRead = (usage & BUFFER_USAGE_MAP_READ) !== 0;
  if (isVertex && isUniform) {
    throw new Error("webgl2: vertex+uniform combined buffer usage is not supported");
  }
  if (isMapRead && (isVertex || isUniform)) {
    throw new Error("webgl2: map_read combined with vertex/uniform buffer usage is not supported");
  }
  if (isUniform) return gl.UNIFORM_BUFFER;
  if (isVertex) return gl.ARRAY_BUFFER;
  return 0;
}

function effectiveBytesPerRow(bpr, w, h, bpp) {
  const rowBytes = w * bpp;
  if (bpr !== 0) {
    if (bpr < rowBytes) {
      throw new RangeError(`bytesPerRow ${bpr} smaller than row width ${rowBytes}`);
    }
    return bpr;
  }
  if (h <= 1) return rowBytes;
  throw new RangeError("bytesPerRow must be non-zero when height > 1");
}

function validateTextureRect(x, y, z, w, h, d, texW, texH) {
  if (z !== 0 || d !== 1) {
    throw new RangeError(`unsupported 3D/array texture region z=${z} d=${d}`);
  }
  if (x + w > texW || y + h > texH) {
    throw new RangeError(`texture region out of bounds: (${x},${y})+${w}x${h} > ${texW}x${texH}`);
  }
}

function computeBlitCoords(srcKind, srcH, sx, sy, dstKind, dstH, dx, dy, w, h) {
  const srcOff = srcKind === "offscreen";
  const dstOff = dstKind === "offscreen";
  if (srcOff && dstOff) {
    return [sx, sy, sx + w, sy + h, dx, dy, dx + w, dy + h];
  }
  if (!srcOff && !dstOff) {
    return [sx, srcH - (sy + h), sx + w, srcH - sy, dx, dstH - (dy + h), dx + w, dstH - dy];
  }
  if (srcOff && !dstOff) {
    return [sx, sy, sx + w, sy + h, dx, dstH - dy, dx + w, dstH - (dy + h)];
  }
  return [sx, srcH - (sy + h), sx + w, srcH - sy, dx, dy + h, dx + w, dy];
}

function copyPixelsBGRA8Swap(src, srcOff, dst, dstOff, pixelCount) {
  for (let i = 0; i < pixelCount; i += 1) {
    const s = srcOff + i * 4;
    const d = dstOff + i * 4;
    dst[d] = src[s + 2];
    dst[d + 1] = src[s + 1];
    dst[d + 2] = src[s];
    dst[d + 3] = src[s + 3];
  }
}

function validatePipelineMetadata(meta, layoutEntry, format, srcFactor, arrayStride, attributes) {
  if (format === FORMAT_RGBA32FLOAT) {
    throw new Error("webgl2: rgba32float is not a color-renderable pipeline format");
  }
  formatBytesPerPixel(format);
  if (srcFactor !== 0 && srcFactor !== 1 && srcFactor !== 2) {
    throw new Error(`unsupported blend factor code: ${srcFactor}`);
  }
  if (attributes.length !== meta.vertexAttribs.length) {
    throw new Error(`vertex attribute count mismatch for ${meta.key}: got ${attributes.length}, want ${meta.vertexAttribs.length}`);
  }
  for (let i = 0; i < attributes.length; i += 1) {
    const got = attributes[i];
    const want = meta.vertexAttribs[i];
    if (got.shaderLocation !== want.location || got.offset !== want.offset || arrayStride !== want.stride) {
      throw new Error(`vertex attribute layout mismatch for ${meta.key} at index ${i}`);
    }
  }
  if (!layoutEntry) return;
  for (const b of meta.uniformBlocks) {
    const bgl = layoutEntry.layouts[b.group];
    const match = bgl && bgl.entries.find((e) => e.binding === b.binding && e.bufType === 1);
    if (!match) {
      throw new Error(`pipeline layout missing uniform binding (${b.group},${b.binding}) for ${meta.key}`);
    }
  }
  for (const s of meta.samplers) {
    const texBgl = layoutEntry.layouts[s.group];
    const texMatch = texBgl && texBgl.entries.find((e) => e.binding === s.binding && e.texType !== 0);
    if (!texMatch) {
      throw new Error(`pipeline layout missing texture binding (${s.group},${s.binding}) for ${meta.key}`);
    }
    if (!s.needsSampler) continue;
    const sampBgl = layoutEntry.layouts[s.samplerGroup];
    const sampMatch = sampBgl && sampBgl.entries.find((e) => e.binding === s.samplerBinding && e.sampType === 1);
    if (!sampMatch) {
      throw new Error(`pipeline layout missing sampler binding (${s.samplerGroup},${s.samplerBinding}) for ${meta.key}`);
    }
  }
}

function compileAndLinkProgram(gl, meta) {
  let vs = null;
  let fs = null;
  let prog = null;
  try {
    vs = gl.createShader(gl.VERTEX_SHADER);
    fs = gl.createShader(gl.FRAGMENT_SHADER);
    gl.shaderSource(vs, meta.vertexGLSL);
    gl.compileShader(vs);
    if (!gl.getShaderParameter(vs, gl.COMPILE_STATUS)) {
      throw new Error(`vertex shader compile failed (${meta.key}): ${gl.getShaderInfoLog(vs) || ""}`);
    }
    gl.shaderSource(fs, meta.fragmentGLSL);
    gl.compileShader(fs);
    if (!gl.getShaderParameter(fs, gl.COMPILE_STATUS)) {
      throw new Error(`fragment shader compile failed (${meta.key}): ${gl.getShaderInfoLog(fs) || ""}`);
    }
    prog = gl.createProgram();
    gl.attachShader(prog, vs);
    gl.attachShader(prog, fs);
    gl.linkProgram(prog);
    if (!gl.getProgramParameter(prog, gl.LINK_STATUS)) {
      throw new Error(`program link failed (${meta.key}): ${gl.getProgramInfoLog(prog) || ""}`);
    }
    for (const block of meta.uniformBlocks) {
      const idx = gl.getUniformBlockIndex(prog, block.blockName);
      if (idx === gl.INVALID_INDEX) {
        throw new Error(`missing uniform block ${block.blockName} in ${meta.key}`);
      }
      gl.uniformBlockBinding(prog, idx, block.bindingPoint);
    }
    gl.useProgram(prog);
    for (const s of meta.samplers) {
      const loc = gl.getUniformLocation(prog, s.uniformName);
      if (loc === null) {
        throw new Error(`missing sampler uniform ${s.uniformName} in ${meta.key}`);
      }
      gl.uniform1i(loc, s.textureUnit);
    }
    gl.useProgram(null);
    const uFBFlipLoc = gl.getUniformLocation(prog, meta.fbFlipUniform);
    const out = prog;
    prog = null;
    return { out, uFBFlipLoc };
  } finally {
    safeCall(() => gl.useProgram(null));
    safeCall(() => { if (vs) gl.deleteShader(vs); });
    safeCall(() => { if (fs) gl.deleteShader(fs); });
    safeCall(() => { if (prog) gl.deleteProgram(prog); });
  }
}

class CmdReader {
  constructor(dv, u8, start, end) {
    this.dv = dv;
    this.u8 = u8;
    this.pos = start;
    this.end = end;
  }

  require(n) {
    if (this.pos + n > this.end) {
      throw new RangeError(`command buffer truncated at ${this.pos} (need ${n}, end ${this.end})`);
    }
  }

  u8Val() {
    this.require(1);
    return this.dv.getUint8(this.pos++);
  }

  u32() {
    this.require(4);
    const v = this.dv.getUint32(this.pos, true);
    this.pos += 4;
    return v;
  }

  f64() {
    this.require(8);
    const v = this.dv.getFloat64(this.pos, true);
    this.pos += 8;
    return v;
  }

  u64() {
    this.require(8);
    const lo = this.dv.getUint32(this.pos, true);
    const hi = this.dv.getUint32(this.pos + 4, true);
    this.pos += 8;
    if (hi > MAX_SAFE_HI) {
      throw new RangeError(`u64 exceeds JS safe integer: hi=${hi} lo=${lo}`);
    }
    return hi * 0x100000000 + lo;
  }

  u64OrWholeSize() {
    this.require(8);
    const lo = this.dv.getUint32(this.pos, true);
    const hi = this.dv.getUint32(this.pos + 4, true);
    this.pos += 8;
    if (lo === 0xffffffff && hi === 0xffffffff) {
      return -1;
    }
    if (hi > MAX_SAFE_HI) {
      throw new RangeError(`u64 exceeds JS safe integer: hi=${hi} lo=${lo}`);
    }
    return hi * 0x100000000 + lo;
  }

  str() {
    const n = this.u32();
    if (n === 0) return "";
    this.require(n);
    const s = utf8Decoder.decode(this.u8.subarray(this.pos, this.pos + n));
    this.pos += n;
    return s;
  }
}

export function createWebGL2Executor({ canvases, getWasmMemory, preserveDrawingBuffer = false, shaders } = {}) {
  let cachedBuf = null;
  let viewU8 = null;
  let viewDV = null;

  let generation = 0;
  let closed = false;
  let callbacks = null;
  let openReqID = 0;
  let gl = null;
  let glCanvas = null;
  let lostState = "ok";
  let restoreCleanup = null;
  let maxTexDim = 4096;
  let uboAlign = 256;

  let jsSubmittedSeq = 0;
  let completedSeq = 0;
  let lastNotifiedSeq = 0;

  let vao = null;
  let enabledAttribMask = 0;
  let uploadScratch = new ArrayBuffer(0);
  let readbackScratch = new Uint8Array(0);
  const scratchUBOs = new Map();
  const errorScopeStack = [];
  const pendingDeviceEvents = [];

  const resources = new Map();
  const programCache = new Map();
  const surfaces = new Map();
  const activeCanvasIDs = new Set();

  function refreshMemory() {
    const mem = typeof getWasmMemory === "function" ? getWasmMemory() : null;
    const buf = mem ? mem.buffer : null;
    if (buf !== cachedBuf) {
      cachedBuf = buf;
      viewU8 = buf ? new Uint8Array(buf) : null;
      viewDV = buf ? new DataView(buf) : null;
    }
  }

  function isLive(gen) {
    return !closed && gen === generation && callbacks !== null;
  }

  function isGLAlive() {
    return !closed && lostState === "ok" && gl !== null && !gl.isContextLost();
  }

  function ensureGLAliveOrMarkLost() {
    if (isGLAlive()) return true;
    if (!closed && gl !== null) markContextLost("WebGL2 context lost");
    return false;
  }

  function flushPendingEvents(gen = generation) {
    if (pendingDeviceEvents.length === 0) return;
    const batch = pendingDeviceEvents.splice(0, pendingDeviceEvents.length);
    for (let i = 0; i < batch.length; i += 1) {
      if (!isLive(gen)) return;
      const ev = batch[i];
      safeCall(() => callbacks.onDeviceEvent(ev.kind, ev.msg));
    }
  }

  function requireGL() {
    if (closed || gl === null) {
      throw new Error("webgl2 executor is closed or not open");
    }
    if (!ensureGLAliveOrMarkLost()) {
      throw new Error("WebGL2 context lost");
    }
    return gl;
  }

  function requireTextureRef(handle, role) {
    const entry = resources.get(handle);
    if (!entry || (entry.kind !== "texture" && entry.kind !== "defaultTexture")) {
      throw new Error(`invalid ${role} texture handle: ${handle}`);
    }
    if (entry.kind === "defaultTexture") {
      return { kind: "defaultTexture", surfaceID: entry.surfaceID, configureEpoch: entry.configureEpoch };
    }
    return entry.host;
  }

  function lookupCanvas(canvasID) {
    if (!canvases) return null;
    if (typeof canvases.get === "function") return canvases.get(canvasID) || null;
    return canvases[canvasID] || null;
  }

  function requireEntry(handle, expectedKind) {
    const entry = resources.get(handle);
    if (!entry) {
      throw new Error(`unknown ${expectedKind || "resource"} handle: ${handle}`);
    }
    if (expectedKind && entry.kind !== expectedKind) {
      throw new Error(`handle ${handle} kind mismatch: got ${entry.kind}, want ${expectedKind}`);
    }
    return entry;
  }

  function requireShaders() {
    if (!shaders || !shaders.PROGRAMS || typeof shaders.sha256Hex !== "function") {
      throw new Error("webgl2 shader bundle is missing");
    }
    return shaders;
  }

  function markContextLost(reason = "WebGL2 context lost") {
    if (lostState === "lost") return;
    lostState = "lost";
    if (isLive(generation)) {
      pendingDeviceEvents.unshift({ kind: 2, msg: reason });
    }
  }

  function routeGLError(filter, msg) {
    for (let i = errorScopeStack.length - 1; i >= 0; i -= 1) {
      const scope = errorScopeStack[i];
      if (scope.filter !== filter) continue;
      if (scope.firstError === "") scope.firstError = msg;
      return;
    }
    if (isLive(generation)) {
      pendingDeviceEvents.push({ kind: 1, msg });
    }
  }

  function drainGLErrorsIfScoped() {
    if (errorScopeStack.length > 0) drainGLErrors();
  }

  function drainGLErrors() {
    if (!gl || lostState === "lost") return;
    for (let i = 0; i < MAX_GL_ERROR_DRAIN; i += 1) {
      const err = gl.getError();
      if (err === gl.NO_ERROR) break;
      if (err === gl.CONTEXT_LOST_WEBGL) {
        markContextLost("WebGL2 context lost");
        break;
      }
      const filter = err === gl.OUT_OF_MEMORY ? "out-of-memory" : "validation";
      routeGLError(filter, `WebGL2 error 0x${err.toString(16)}`);
    }
  }

  function destroyHost(host) {
    if (!host || host.state === "Destroyed") return;
    host.state = "Destroyed";
    const ctx = gl;
    switch (host.hostKind) {
      case "buffer":
        if (ctx && host.glBuf) safeCall(() => ctx.deleteBuffer(host.glBuf));
        host.glBuf = null;
        host.cpuData = null;
        break;
      case "texture":
        if (ctx && host.fbo) safeCall(() => ctx.deleteFramebuffer(host.fbo));
        host.fbo = null;
        if (ctx && host.glTex) safeCall(() => ctx.deleteTexture(host.glTex));
        host.glTex = null;
        break;
      case "sampler":
        if (ctx && host.glSampler) safeCall(() => ctx.deleteSampler(host.glSampler));
        host.glSampler = null;
        break;
      case "program":
        if (programCache.get(host.key) === host) programCache.delete(host.key);
        if (ctx && host.prog) safeCall(() => ctx.deleteProgram(host.prog));
        host.prog = null;
        break;
      default:
        break;
    }
  }

  function reclaimHost(host) {
    if (!host || host.state === "Destroyed") return;
    if (host.refCount === 0 && host.state !== "Mapping") {
      destroyHost(host);
    }
  }

  function retainHost(host) {
    if (!host || host.state === "Destroyed") return;
    host.refCount += 1;
  }

  function releaseHost(host) {
    if (!host || host.state === "Destroyed") return;
    if (host.refCount > 0) host.refCount -= 1;
    reclaimHost(host);
  }

  function retainHostInto(set, host) {
    if (!host || host.state === "Destroyed" || set.has(host)) return;
    set.add(host);
    host.refCount += 1;
  }

  function releaseHostSet(set) {
    if (!set || set.size === 0) return;
    for (const host of set) {
      releaseHost(host);
    }
    set.clear();
  }

  function ensureUploadScratch(byteLen) {
    if (uploadScratch.byteLength < byteLen) {
      uploadScratch = new ArrayBuffer(Math.max(byteLen, 4096));
    }
    return uploadScratch;
  }

  function ensureReadbackScratch(byteLen) {
    if (readbackScratch.byteLength < byteLen) {
      readbackScratch = new Uint8Array(Math.max(byteLen, 4096));
    }
    return readbackScratch;
  }

  function ensureScratchUBO(bindingPoint, byteLen) {
    let slot = scratchUBOs.get(bindingPoint);
    if (!slot) {
      slot = { glBuf: gl.createBuffer(), cap: 0 };
      scratchUBOs.set(bindingPoint, slot);
    }
    if (slot.cap < byteLen) {
      slot.cap = Math.max(byteLen, 256);
      gl.bindBuffer(gl.UNIFORM_BUFFER, slot.glBuf);
      gl.bufferData(gl.UNIFORM_BUFFER, slot.cap, gl.DYNAMIC_DRAW);
      gl.bindBuffer(gl.UNIFORM_BUFFER, null);
    }
    return slot;
  }

  function ensureTextureFBO(tex) {
    if (tex.format === FORMAT_RGBA32FLOAT) {
      throw new Error("webgl2: rgba32float textures cannot be attached to framebuffers");
    }
    if (tex.fbo) return tex.fbo;
    const fbo = gl.createFramebuffer();
    gl.bindFramebuffer(gl.FRAMEBUFFER, fbo);
    gl.framebufferTexture2D(gl.FRAMEBUFFER, gl.COLOR_ATTACHMENT0, gl.TEXTURE_2D, tex.glTex, 0);
    const status = gl.checkFramebufferStatus(gl.FRAMEBUFFER);
    gl.bindFramebuffer(gl.FRAMEBUFFER, null);
    if (status !== gl.FRAMEBUFFER_COMPLETE) {
      safeCall(() => gl.deleteFramebuffer(fbo));
      throw new Error(`webgl2: incomplete framebuffer status 0x${status.toString(16)}`);
    }
    tex.fbo = fbo;
    return fbo;
  }

  function resolveTextureTarget(ref) {
    if (!ref) {
      throw new Error("null texture target");
    }
    if (ref.kind === "defaultTexture") {
      const surf = surfaces.get(ref.surfaceID);
      if (!surf || !surf.configured || surf.configureEpoch !== ref.configureEpoch) {
        throw new Error(`stale or unconfigured surface texture for surface ${ref.surfaceID}`);
      }
      return {
        kind: "default",
        surfaceID: ref.surfaceID,
        fb: null,
        tex: null,
        width: surf.canvas.width,
        height: surf.canvas.height,
        format: FORMAT_RGBA8UNORM,
      };
    }
    const tex = ref.kind === "texture" ? ref.host : ref;
    if (!tex || tex.hostKind !== "texture" || tex.state === "Destroyed") {
      throw new Error("texture is destroyed or invalid");
    }
    return {
      kind: "offscreen",
      surfaceID: 0,
      fb: null,
      tex,
      width: tex.width,
      height: tex.height,
      format: tex.format,
    };
  }

  function applyScissorForTarget(target, x, y, w, h) {
    if (x + w > target.width || y + h > target.height) {
      throw new RangeError(`scissor rect (${x},${y})+${w}x${h} exceeds target ${target.width}x${target.height}`);
    }
    const glY = target.kind === "default" ? target.height - (y + h) : y;
    gl.scissor(x, glY, w, h);
    gl.enable(gl.SCISSOR_TEST);
  }

  function resetGLPassState() {
    if (!gl || lostState === "lost") return;
    safeCall(() => gl.useProgram(null));
    gl.disable(gl.SCISSOR_TEST);
    gl.colorMask(true, true, true, true);
    gl.bindFramebuffer(gl.READ_FRAMEBUFFER, null);
    gl.bindFramebuffer(gl.DRAW_FRAMEBUFFER, null);
    for (let u = 0; u < 2; u += 1) {
      gl.activeTexture(gl.TEXTURE0 + u);
      gl.bindTexture(gl.TEXTURE_2D, null);
      gl.bindSampler(u, null);
    }
    gl.activeTexture(gl.TEXTURE0);
    gl.bindBuffer(gl.ARRAY_BUFFER, null);
  }

  function closeFence() {
    closed = true;
    generation += 1;
    openReqID = 0;
    const cleanup = restoreCleanup;
    restoreCleanup = null;
    if (cleanup) safeCall(cleanup);

    const ctx = gl;
    gl = null;
    glCanvas = null;
    callbacks = null;
    errorScopeStack.length = 0;
    pendingDeviceEvents.length = 0;
    surfaces.clear();
    activeCanvasIDs.clear();

    if (ctx) {
      safeCall(() => ctx.useProgram(null));
    }

    const seen = new Set();
    for (const entry of resources.values()) {
      if (entry.host) seen.add(entry.host);
      if (entry.programHost) seen.add(entry.programHost);
      if (entry.hosts) {
        for (const h of entry.hosts) seen.add(h);
      }
      if (entry.heldObjects) {
        for (const h of entry.heldObjects) seen.add(h);
      }
      if (entry.target && entry.target.hostKind === "texture") seen.add(entry.target);
    }
    for (const host of programCache.values()) seen.add(host);
    resources.clear();
    programCache.clear();

    const prevGL = ctx;
    for (const host of seen) {
      host.state = "Destroyed";
      host.refCount = 0;
      if (!prevGL) continue;
      if (host.hostKind === "buffer" && host.glBuf) safeCall(() => prevGL.deleteBuffer(host.glBuf));
      if (host.hostKind === "texture") {
        if (host.fbo) safeCall(() => prevGL.deleteFramebuffer(host.fbo));
        if (host.glTex) safeCall(() => prevGL.deleteTexture(host.glTex));
      }
      if (host.hostKind === "sampler" && host.glSampler) safeCall(() => prevGL.deleteSampler(host.glSampler));
      if (host.hostKind === "program" && host.prog) safeCall(() => prevGL.deleteProgram(host.prog));
      host.glBuf = null;
      host.cpuData = null;
      host.fbo = null;
      host.glTex = null;
      host.glSampler = null;
      host.prog = null;
    }

    if (prevGL) {
      if (vao) safeCall(() => prevGL.deleteVertexArray(vao));
      for (const slot of scratchUBOs.values()) {
        if (slot.glBuf) safeCall(() => prevGL.deleteBuffer(slot.glBuf));
      }
    }
    vao = null;
    enabledAttribMask = 0;
    scratchUBOs.clear();
    uploadScratch = new ArrayBuffer(0);
    readbackScratch = new Uint8Array(0);
  }

  function writeSyncError(outPtr, outCap, msg) {
    const bytes = utf8Encoder.encode(String(msg || ""));
    if (outPtr !== 0 && outCap > 0 && viewU8) {
      const n = Math.min(bytes.length, outCap);
      viewU8.set(bytes.subarray(0, n), outPtr);
    }
    return -(bytes.length + 1);
  }

  function writeSyncStatus(outPtr, outCap, status) {
    if (outCap < 4) throw new RangeError("sync status output buffer too small");
    viewDV.setUint32(outPtr, status, true);
    return 4;
  }

  function handleSyncCreateSurface(argDV) {
    requireGL();
    if (argDV.byteLength < 16) throw new RangeError("CreateSurface arg too short");
    const surfH = readSafeU64FromDV(argDV, 0);
    const canvasID = readSafeU64FromDV(argDV, 8);
    if (canvasID !== 1) {
      throw new RangeError(`webgl2 supports only primary canvasID=1, got ${canvasID}`);
    }
    if (activeCanvasIDs.has(canvasID)) {
      throw new Error(`canvasID ${canvasID} already has an active surface`);
    }
    const canvas = lookupCanvas(canvasID);
    if (!canvas || canvas !== glCanvas) {
      throw new Error(`webgl2 canvasID ${canvasID} does not match bound GL canvas`);
    }
    surfaces.set(surfH, { canvasID, canvas, configured: false, configureEpoch: 1 });
    activeCanvasIDs.add(canvasID);
    return 0;
  }

  function handleSyncSurfaceCaps(argDV, outPtr, outCap) {
    if (argDV.byteLength < 8) throw new RangeError("SurfaceCapabilities arg too short");
    const surfH = readSafeU64FromDV(argDV, 0);
    if (!surfaces.has(surfH)) throw new Error(`unknown surface handle: ${surfH}`);
    const totalBytes = 16;
    if (totalBytes > outCap) throw new RangeError("SurfaceCapabilities output buffer too small");
    viewDV.setUint32(outPtr, 1, true);
    viewDV.setUint32(outPtr + 4, FORMAT_RGBA8UNORM, true);
    viewDV.setUint32(outPtr + 8, 1, true);
    viewDV.setUint32(outPtr + 12, ALPHA_MODE_OPAQUE, true);
    return totalBytes;
  }

  function handleSyncConfigureSurface(argDV) {
    if (argDV.byteLength < 32) throw new RangeError("ConfigureSurface arg too short");
    requireGL();
    const surfH = readSafeU64FromDV(argDV, 0);
    const format = argDV.getUint32(8, true);
    const alphaMode = argDV.getUint32(12, true);
    const width = argDV.getUint32(24, true);
    const height = argDV.getUint32(28, true);
    const surf = surfaces.get(surfH);
    if (!surf) throw new Error(`unknown surface handle: ${surfH}`);
    if (format !== FORMAT_RGBA8UNORM) {
      throw new Error(`webgl2 surface supports only rgba8unorm, got format ${format}`);
    }
    if (alphaMode !== 0 && alphaMode !== ALPHA_MODE_OPAQUE) {
      throw new Error(`webgl2 surface supports only opaque alpha mode, got ${alphaMode}`);
    }
    if (width === 0 || height === 0 || width > maxTexDim || height > maxTexDim) {
      throw new RangeError(`invalid surface dimensions: ${width}x${height}`);
    }
    if (surf.canvas.width !== width || surf.canvas.height !== height) {
      surf.canvas.width = width;
      surf.canvas.height = height;
    }
    surf.configured = true;
    surf.configureEpoch += 1;
    return 0;
  }

  function handleSyncUnconfigureSurface(argDV) {
    if (argDV.byteLength < 8) throw new RangeError("UnconfigureSurface arg too short");
    const surfH = readSafeU64FromDV(argDV, 0);
    const surf = surfaces.get(surfH);
    if (!surf) return 0;
    surf.configured = false;
    surf.configureEpoch += 1;
    return 0;
  }

  function handleSyncCurrentTexture(argDV, outPtr, outCap) {
    if (argDV.byteLength < 16) throw new RangeError("CurrentTexture arg too short");
    if (closed || gl === null) throw new Error("webgl2 executor is closed or not open");
    const surfH = readSafeU64FromDV(argDV, 0);
    const texH = readSafeU64FromDV(argDV, 8);
    const surf = surfaces.get(surfH);
    if (!surf || !surf.configured) {
      throw new Error("surface is not configured");
    }
    if (!ensureGLAliveOrMarkLost()) {
      return writeSyncStatus(outPtr, outCap, SURFACE_STATUS_LOST);
    }
    resources.set(texH, { kind: "defaultTexture", surfaceID: surfH, configureEpoch: surf.configureEpoch });
    return writeSyncStatus(outPtr, outCap, SURFACE_STATUS_OPTIMAL);
  }

  function handleSyncPresent(argDV, outPtr, outCap) {
    if (argDV.byteLength < 8) throw new RangeError("Present arg too short");
    if (closed || gl === null) throw new Error("webgl2 executor is closed or not open");
    const surfH = readSafeU64FromDV(argDV, 0);
    const surf = surfaces.get(surfH);
    if (!surf || !surf.configured) {
      throw new Error("surface is not configured");
    }
    if (!ensureGLAliveOrMarkLost()) {
      return writeSyncStatus(outPtr, outCap, SURFACE_STATUS_LOST);
    }
    gl.flush();
    drainGLErrorsIfScoped();
    if (!ensureGLAliveOrMarkLost()) {
      return writeSyncStatus(outPtr, outCap, SURFACE_STATUS_LOST);
    }
    surf.configureEpoch += 1;
    return writeSyncStatus(outPtr, outCap, SURFACE_STATUS_OPTIMAL);
  }

  function handleSyncReleaseSurface(argDV) {
    if (argDV.byteLength < 8) throw new RangeError("ReleaseSurface arg too short");
    const surfH = readSafeU64FromDV(argDV, 0);
    const surf = surfaces.get(surfH);
    if (!surf) return 0;
    surf.configured = false;
    surf.configureEpoch += 1;
    surfaces.delete(surfH);
    activeCanvasIDs.delete(surf.canvasID);
    return 0;
  }

  function uploadTexture2D(tex, data, ox, oy, oz, lOff, bpr, w, h, d) {
    if (w === 0 || h === 0) return;
    validateTextureRect(ox, oy, oz, w, h, d, tex.width, tex.height);
    const spec = glTextureFormatSpec(gl, tex.format);
    const effBpr = effectiveBytesPerRow(bpr, w, h, spec.bpp);
    const needBytes = (h - 1) * effBpr + w * spec.bpp;
    if (lOff + needBytes > data.byteLength) {
      throw new RangeError(`writeTexture data truncated: need ${lOff + needBytes}, got ${data.byteLength}`);
    }
    const tightRow = w * spec.bpp;
    const tightTotal = tightRow * h;
    let uploadView;

    if (tex.format === FORMAT_BGRA8UNORM) {
      const dst = new Uint8Array(ensureUploadScratch(tightTotal), 0, tightTotal);
      for (let row = 0; row < h; row += 1) {
        copyPixelsBGRA8Swap(data, lOff + row * effBpr, dst, row * tightRow, w);
      }
      uploadView = dst;
    } else if (tex.format === FORMAT_RGBA32FLOAT) {
      const absOff = data.byteOffset + lOff;
      if (effBpr === tightRow && (absOff & 3) === 0) {
        uploadView = new Float32Array(data.buffer, absOff, tightTotal / 4);
      } else {
        const scratch = ensureUploadScratch(tightTotal);
        const dstBytes = new Uint8Array(scratch, 0, tightTotal);
        for (let row = 0; row < h; row += 1) {
          const s = lOff + row * effBpr;
          dstBytes.set(data.subarray(s, s + tightRow), row * tightRow);
        }
        uploadView = new Float32Array(scratch, 0, tightTotal / 4);
      }
    } else if (effBpr === tightRow) {
      uploadView = data.subarray(lOff, lOff + tightTotal);
    } else {
      const dst = new Uint8Array(ensureUploadScratch(tightTotal), 0, tightTotal);
      for (let row = 0; row < h; row += 1) {
        const s = lOff + row * effBpr;
        dst.set(data.subarray(s, s + tightRow), row * tightRow);
      }
      uploadView = dst;
    }

    gl.bindTexture(gl.TEXTURE_2D, tex.glTex);
    try {
      gl.pixelStorei(gl.UNPACK_ALIGNMENT, 1);
      gl.texSubImage2D(gl.TEXTURE_2D, 0, ox, oy, w, h, spec.format, spec.type, uploadView);
    } finally {
      gl.bindTexture(gl.TEXTURE_2D, null);
    }
    drainGLErrorsIfScoped();
  }

  function writeBufferHost(host, offset, data) {
    if (host.state !== "Live") {
      throw new Error(`cannot write buffer in state ${host.state}`);
    }
    if (offset < 0 || offset > MAX_SAFE_INT || offset + data.byteLength > host.size) {
      throw new RangeError(`writeBuffer out of bounds: offset=${offset} len=${data.byteLength} size=${host.size}`);
    }
    if (data.byteLength === 0) return;
    host.cpuData.set(data, offset);
    if (host.glTarget !== 0) {
      gl.bindBuffer(host.glTarget, host.glBuf);
      gl.bufferSubData(host.glTarget, offset, data);
      gl.bindBuffer(host.glTarget, null);
      drainGLErrorsIfScoped();
    }
  }

  function execCreateBindGroupLayout(r) {
    const h = r.u64();
    const count = r.u32();
    const label = r.str();
    const entries = [];
    for (let i = 0; i < count; i += 1) {
      const binding = r.u32();
      const visibility = r.u64();
      const bufType = r.u8Val();
      const texType = r.u8Val();
      const sampType = r.u8Val();
      entries.push({ binding, visibility, bufType, texType, sampType });
    }
    resources.set(h, { kind: "bindGroupLayout", label, entries });
  }

  function execCreatePipelineLayout(r) {
    const h = r.u64();
    const count = r.u32();
    const label = r.str();
    const layouts = [];
    for (let i = 0; i < count; i += 1) {
      layouts.push(requireEntry(r.u64(), "bindGroupLayout"));
    }
    resources.set(h, { kind: "pipelineLayout", label, layouts });
  }

  function execCreateBindGroup(r) {
    const h = r.u64();
    const layoutH = r.u64();
    const count = r.u32();
    const label = r.str();
    requireEntry(layoutH, "bindGroupLayout");

    const entries = [];
    const toRetain = [];
    for (let i = 0; i < count; i += 1) {
      const binding = r.u32();
      const bufH = r.u64();
      const offset = r.u64();
      const size = r.u64OrWholeSize();
      const viewH = r.u64();
      const sampH = r.u64();
      const chosen = (bufH !== 0 ? 1 : 0) + (viewH !== 0 ? 1 : 0) + (sampH !== 0 ? 1 : 0);
      if (chosen !== 1) {
        throw new Error(`bindGroup entry ${binding} must specify exactly one resource`);
      }
      if (bufH !== 0) {
        const bufEntry = requireEntry(bufH, "buffer");
        entries.push({ binding, kind: "buffer", host: bufEntry.host, offset, size });
        toRetain.push(bufEntry.host);
      } else if (viewH !== 0) {
        const viewEntry = requireEntry(viewH, "textureView");
        if (viewEntry.target.kind === "defaultTexture") {
          throw new Error("webgl2: default surface texture view cannot be bound in a bindGroup");
        }
        entries.push({ binding, kind: "texture", host: viewEntry.target });
        toRetain.push(viewEntry.target);
      } else {
        const sampEntry = requireEntry(sampH, "sampler");
        entries.push({ binding, kind: "sampler", host: sampEntry.host });
        toRetain.push(sampEntry.host);
      }
    }

    const hosts = new Set();
    for (const host of toRetain) retainHostInto(hosts, host);
    resources.set(h, { kind: "bindGroup", label, entries, hosts });
  }

  function execCreateRenderPipeline(r) {
    const h = r.u64();
    const layoutH = r.u64();
    const moduleH = r.u64();
    const format = r.u32();
    const srcFactor = r.u8Val();
    const writeMask = r.u64();
    const arrayStride = r.u64();
    const attrCount = r.u32();
    const label = r.str();
    const vertexEntry = r.str();
    const fragmentEntry = r.str();
    const attributes = [];
    for (let i = 0; i < attrCount; i += 1) {
      attributes.push({ offset: r.u64(), shaderLocation: r.u32() });
    }

    const shaderMod = requireEntry(moduleH, "shaderModule");
    if (!shaderMod.verified) {
      throw new Error("webgl2: shader module failed WGSL SHA-256 verification");
    }
    const layoutEntry = layoutH === 0 ? null : requireEntry(layoutH, "pipelineLayout");
    const shaderBundle = requireShaders();
    const key = `${vertexEntry}:${fragmentEntry}`;
    const meta = shaderBundle.PROGRAMS[key];
    if (!meta) {
      throw new Error(`webgl2: unknown pipeline program key ${key}`);
    }
    validatePipelineMetadata(meta, layoutEntry, format, srcFactor, arrayStride, attributes);

    let programHost = programCache.get(key);
    if (!programHost) {
      const compiled = compileAndLinkProgram(gl, meta);
      programHost = {
        hostKind: "program",
        key,
        prog: compiled.out,
        uFBFlipLoc: compiled.uFBFlipLoc,
        lastFlipX: Number.NaN,
        lastFlipY: Number.NaN,
        meta,
        refCount: 0,
        state: "Live",
      };
      programCache.set(key, programHost);
    }
    retainHost(programHost);
    resources.set(h, {
      kind: "renderPipeline",
      label,
      programHost,
      format,
      srcFactor,
      writeMask,
      arrayStride,
      attributes,
    });
    drainGLErrorsIfScoped();
  }

  function execCreateOp(op, r) {
    switch (op) {
      case OP_CREATE_BUFFER: {
        const h = r.u64();
        const size = r.u64();
        const usage = r.u64();
        const label = r.str();
        const glTarget = checkBufferUsageAndTarget(gl, usage);
        const cpuData = new Uint8Array(size);
        let glBuf = null;
        if (glTarget !== 0) {
          try {
            glBuf = gl.createBuffer();
            gl.bindBuffer(glTarget, glBuf);
            gl.bufferData(glTarget, size, gl.DYNAMIC_DRAW);
          } catch (err) {
            if (glBuf) safeCall(() => gl.deleteBuffer(glBuf));
            throw err;
          } finally {
            safeCall(() => gl.bindBuffer(glTarget, null));
          }
        }
        const host = {
          hostKind: "buffer",
          label,
          size,
          usage,
          glTarget,
          glBuf,
          cpuData,
          refCount: 1,
          state: "Live",
        };
        resources.set(h, { kind: "buffer", host });
        drainGLErrorsIfScoped();
        return true;
      }
      case OP_CREATE_TEXTURE: {
        const h = r.u64();
        const format = r.u32();
        const usage = r.u64();
        const width = r.u32();
        const height = r.u32();
        const depth = r.u32();
        const label = r.str();
        if (depth !== 1 || width === 0 || height === 0 || width > maxTexDim || height > maxTexDim) {
          throw new RangeError(`invalid texture extent ${width}x${height}x${depth}`);
        }
        const spec = glTextureFormatSpec(gl, format);
        let glTex = null;
        try {
          glTex = gl.createTexture();
          gl.bindTexture(gl.TEXTURE_2D, glTex);
          gl.texStorage2D(gl.TEXTURE_2D, 1, spec.internalFormat, width, height);
          gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_MIN_FILTER, gl.NEAREST);
          gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_MAG_FILTER, gl.NEAREST);
          gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_WRAP_S, gl.CLAMP_TO_EDGE);
          gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_WRAP_T, gl.CLAMP_TO_EDGE);
        } catch (err) {
          if (glTex) safeCall(() => gl.deleteTexture(glTex));
          throw err;
        } finally {
          safeCall(() => gl.bindTexture(gl.TEXTURE_2D, null));
        }
        const host = {
          hostKind: "texture",
          label,
          format,
          usage,
          width,
          height,
          glTex,
          fbo: null,
          refCount: 1,
          state: "Live",
        };
        resources.set(h, { kind: "texture", host });
        drainGLErrorsIfScoped();
        return true;
      }
      case OP_CREATE_TEXTURE_VIEW: {
        const h = r.u64();
        const texH = r.u64();
        const target = requireTextureRef(texH, "view");
        if (target.kind === "defaultTexture") {
          resources.set(h, { kind: "textureView", target });
        } else {
          if (target.state === "Destroyed") throw new Error(`texture ${texH} is destroyed`);
          retainHost(target);
          resources.set(h, { kind: "textureView", target });
        }
        return true;
      }
      case OP_CREATE_SAMPLER: {
        const h = r.u64();
        const nearest = r.u8Val() !== 0;
        const label = r.str();
        let glSampler = null;
        try {
          glSampler = gl.createSampler();
          const filter = nearest ? gl.NEAREST : gl.LINEAR;
          gl.samplerParameteri(glSampler, gl.TEXTURE_MAG_FILTER, filter);
          gl.samplerParameteri(glSampler, gl.TEXTURE_MIN_FILTER, filter);
          gl.samplerParameteri(glSampler, gl.TEXTURE_WRAP_S, gl.CLAMP_TO_EDGE);
          gl.samplerParameteri(glSampler, gl.TEXTURE_WRAP_T, gl.CLAMP_TO_EDGE);
        } catch (err) {
          if (glSampler) safeCall(() => gl.deleteSampler(glSampler));
          throw err;
        }
        const host = { hostKind: "sampler", label, glSampler, refCount: 1, state: "Live" };
        resources.set(h, { kind: "sampler", host });
        drainGLErrorsIfScoped();
        return true;
      }
      case OP_CREATE_SHADER_MODULE: {
        const h = r.u64();
        const label = r.str();
        const code = r.str();
        const shaderBundle = requireShaders();
        const verified = shaderBundle.sha256Hex(code) === shaderBundle.EXPECTED_WGSL_SHA256;
        resources.set(h, { kind: "shaderModule", label, verified });
        return true;
      }
      case OP_CREATE_BIND_GROUP_LAYOUT:
        execCreateBindGroupLayout(r);
        return true;
      case OP_CREATE_PIPELINE_LAYOUT:
        execCreatePipelineLayout(r);
        return true;
      case OP_CREATE_BIND_GROUP:
        execCreateBindGroup(r);
        return true;
      case OP_CREATE_RENDER_PIPELINE:
        execCreateRenderPipeline(r);
        return true;
      case OP_CREATE_COMMAND_ENCODER: {
        const h = r.u64();
        resources.set(h, { kind: "commandEncoder", ops: [], activePassHandle: 0, heldObjects: new Set() });
        return true;
      }
      default:
        return false;
    }
  }

  function execReleaseOp(op, r) {
    switch (op) {
      case OP_RELEASE_BUFFER: {
        const h = r.u64();
        const entry = resources.get(h);
        if (!entry || entry.kind !== "buffer") return true;
        resources.delete(h);
        releaseHost(entry.host);
        return true;
      }
      case OP_RELEASE_TEXTURE: {
        const h = r.u64();
        const entry = resources.get(h);
        if (!entry) return true;
        if (entry.kind === "defaultTexture") {
          resources.delete(h);
          return true;
        }
        if (entry.kind !== "texture") return true;
        resources.delete(h);
        releaseHost(entry.host);
        return true;
      }
      case OP_RELEASE_TEXTURE_VIEW: {
        const h = r.u64();
        const entry = resources.get(h);
        if (!entry || entry.kind !== "textureView") return true;
        resources.delete(h);
        if (entry.target && entry.target.hostKind === "texture") {
          releaseHost(entry.target);
        }
        return true;
      }
      case OP_RELEASE_SAMPLER: {
        const h = r.u64();
        const entry = resources.get(h);
        if (!entry || entry.kind !== "sampler") return true;
        resources.delete(h);
        releaseHost(entry.host);
        return true;
      }
      case OP_RELEASE_SHADER_MODULE:
      case OP_RELEASE_BIND_GROUP_LAYOUT:
      case OP_RELEASE_PIPELINE_LAYOUT:
        resources.delete(r.u64());
        return true;
      case OP_RELEASE_BIND_GROUP: {
        const h = r.u64();
        const entry = resources.get(h);
        if (!entry || entry.kind !== "bindGroup") return true;
        resources.delete(h);
        releaseHostSet(entry.hosts);
        return true;
      }
      case OP_RELEASE_RENDER_PIPELINE: {
        const h = r.u64();
        const entry = resources.get(h);
        if (!entry || entry.kind !== "renderPipeline") return true;
        resources.delete(h);
        releaseHost(entry.programHost);
        return true;
      }
      case OP_RELEASE_COMMAND_ENCODER: {
        const h = r.u64();
        const entry = resources.get(h);
        if (!entry || entry.kind !== "commandEncoder") return true;
        if (entry.activePassHandle !== 0) {
          resources.delete(entry.activePassHandle);
          entry.activePassHandle = 0;
        }
        resources.delete(h);
        if (entry.heldObjects) releaseHostSet(entry.heldObjects);
        entry.ops = null;
        entry.heldObjects = null;
        return true;
      }
      case OP_RELEASE_COMMAND_BUFFER: {
        const h = r.u64();
        const entry = resources.get(h);
        if (!entry || entry.kind !== "commandBuffer") return true;
        resources.delete(h);
        if (entry.heldObjects) releaseHostSet(entry.heldObjects);
        entry.ops = null;
        entry.heldObjects = null;
        return true;
      }
      default:
        return false;
    }
  }

  function execCopyTexToTexReplay(op) {
    const srcTarget = resolveTextureTarget(op.srcRef);
    const dstTarget = resolveTextureTarget(op.dstRef);
    if (srcTarget.format !== dstTarget.format) {
      throw new Error("webgl2: CopyTextureToTexture format mismatch at replay");
    }
    const readFB = srcTarget.kind === "offscreen" ? ensureTextureFBO(srcTarget.tex) : null;
    const drawFB = dstTarget.kind === "offscreen" ? ensureTextureFBO(dstTarget.tex) : null;
    const coords = computeBlitCoords(
      srcTarget.kind, srcTarget.height, op.sx, op.sy,
      dstTarget.kind, dstTarget.height, op.dx, op.dy,
      op.w, op.h,
    );
    try {
      gl.disable(gl.SCISSOR_TEST);
      gl.colorMask(true, true, true, true);
      gl.bindFramebuffer(gl.READ_FRAMEBUFFER, readFB);
      gl.bindFramebuffer(gl.DRAW_FRAMEBUFFER, drawFB);
      gl.blitFramebuffer(
        coords[0], coords[1], coords[2], coords[3],
        coords[4], coords[5], coords[6], coords[7],
        gl.COLOR_BUFFER_BIT, gl.NEAREST,
      );
    } finally {
      gl.bindFramebuffer(gl.READ_FRAMEBUFFER, null);
      gl.bindFramebuffer(gl.DRAW_FRAMEBUFFER, null);
    }
    drainGLErrorsIfScoped();
  }

  function execCopyTexToBufReplay(op) {
    const srcTarget = resolveTextureTarget(op.srcRef);
    if (srcTarget.format === FORMAT_RGBA32FLOAT) {
      throw new Error("webgl2: CopyTextureToBuffer does not support rgba32float");
    }
    const dst = op.dstHost;
    if (dst.state !== "Live") {
      throw new Error(`webgl2: CopyTextureToBuffer target buffer is in state ${dst.state}`);
    }
    const totalBytes = op.h === 0 ? 0 : (op.h - 1) * op.effBpr + op.w * op.bpp;
    if (op.lOff + totalBytes > dst.size) {
      throw new RangeError("webgl2: CopyTextureToBuffer exceeds destination buffer size");
    }
    if (op.w === 0 || op.h === 0) return;

    const readFB = srcTarget.kind === "offscreen" ? ensureTextureFBO(srcTarget.tex) : null;
    const srcY = srcTarget.kind === "default" ? srcTarget.height - (op.sy + op.h) : op.sy;
    const scratchBytes = op.w * op.h * 4;
    const scratch = ensureReadbackScratch(scratchBytes).subarray(0, scratchBytes);
    try {
      gl.bindFramebuffer(gl.READ_FRAMEBUFFER, readFB);
      gl.pixelStorei(gl.PACK_ALIGNMENT, 1);
      gl.readPixels(op.sx, srcY, op.w, op.h, gl.RGBA, gl.UNSIGNED_BYTE, scratch);
    } finally {
      gl.bindFramebuffer(gl.READ_FRAMEBUFFER, null);
    }
    drainGLErrors();
    if (!ensureGLAliveOrMarkLost()) {
      throw new Error("WebGL2 context lost");
    }
    const isDefault = srcTarget.kind === "default";
    for (let row = 0; row < op.h; row += 1) {
      const srcRow = isDefault ? (op.h - 1 - row) : row;
      const srcOff = srcRow * op.w * 4;
      const dstOff = op.lOff + row * op.effBpr;
      if (srcTarget.format === FORMAT_RGBA8UNORM) {
        dst.cpuData.set(scratch.subarray(srcOff, srcOff + op.w * 4), dstOff);
      } else if (srcTarget.format === FORMAT_BGRA8UNORM) {
        copyPixelsBGRA8Swap(scratch, srcOff, dst.cpuData, dstOff, op.w);
      } else {
        for (let x = 0; x < op.w; x += 1) {
          dst.cpuData[dstOff + x] = scratch[srcOff + x * 4];
        }
      }
    }
    if (dst.glTarget !== 0) {
      gl.bindBuffer(dst.glTarget, dst.glBuf);
      gl.bufferSubData(dst.glTarget, op.lOff, dst.cpuData.subarray(op.lOff, op.lOff + totalBytes));
      gl.bindBuffer(dst.glTarget, null);
    }
  }

  function applyPipelineState(pipe, target) {
    const ph = pipe.programHost;
    gl.useProgram(ph.prog);
    const flipX = target.kind === "default" ? -1.0 : 1.0;
    const flipY = target.kind === "default" ? target.height : 0.0;
    if (ph.uFBFlipLoc !== null && (ph.lastFlipX !== flipX || ph.lastFlipY !== flipY)) {
      gl.uniform2f(ph.uFBFlipLoc, flipX, flipY);
      ph.lastFlipX = flipX;
      ph.lastFlipY = flipY;
    }
    gl.blendFuncSeparate(glBlendFactor(gl, pipe.srcFactor), gl.ONE_MINUS_SRC_ALPHA, gl.ONE, gl.ONE_MINUS_SRC_ALPHA);
    const m = pipe.writeMask;
    gl.colorMask((m & 1) !== 0, (m & 2) !== 0, (m & 4) !== 0, (m & 8) !== 0);
  }

  function bindDrawResources(pipe, bindGroups, vertexBuf, firstInstance) {
    const meta = pipe.programHost.meta;
    for (const block of meta.uniformBlocks) {
      const bg = bindGroups[block.group];
      const entry = bg && bg.find((e) => e.binding === block.binding && e.kind === "buffer");
      if (!entry) throw new Error(`missing uniform buffer binding (${block.group},${block.binding})`);
      const host = entry.host;
      if (host.state === "Destroyed") throw new Error("uniform buffer destroyed");
      const effSize = entry.size === -1 ? host.size - entry.offset : entry.size;
      if (entry.offset < 0 || effSize < block.minByteSize || entry.offset + effSize > host.size) {
        throw new RangeError(`uniform buffer range out of bounds for ${block.blockName}`);
      }
      if (host.glTarget === gl.UNIFORM_BUFFER && (entry.offset % uboAlign) === 0) {
        gl.bindBufferRange(gl.UNIFORM_BUFFER, block.bindingPoint, host.glBuf, entry.offset, effSize);
      } else {
        const scratch = ensureScratchUBO(block.bindingPoint, effSize);
        gl.bindBuffer(gl.UNIFORM_BUFFER, scratch.glBuf);
        gl.bufferSubData(gl.UNIFORM_BUFFER, 0, host.cpuData.subarray(entry.offset, entry.offset + effSize));
        gl.bindBuffer(gl.UNIFORM_BUFFER, null);
        gl.bindBufferRange(gl.UNIFORM_BUFFER, block.bindingPoint, scratch.glBuf, 0, scratch.cap);
      }
    }

    for (const s of meta.samplers) {
      const texBG = bindGroups[s.group];
      const texEntry = texBG && texBG.find((e) => e.binding === s.binding && e.kind === "texture");
      if (!texEntry) throw new Error(`missing texture binding (${s.group},${s.binding})`);
      if (texEntry.host.state === "Destroyed") throw new Error("bound texture destroyed");
      gl.activeTexture(gl.TEXTURE0 + s.textureUnit);
      gl.bindTexture(gl.TEXTURE_2D, texEntry.host.glTex);
      if (s.needsSampler) {
        const sampBG = bindGroups[s.samplerGroup];
        const sampEntry = sampBG && sampBG.find((e) => e.binding === s.samplerBinding && e.kind === "sampler");
        if (!sampEntry || sampEntry.host.state === "Destroyed") {
          throw new Error(`missing sampler binding (${s.samplerGroup},${s.samplerBinding})`);
        }
        gl.bindSampler(s.textureUnit, sampEntry.host.glSampler);
      } else {
        gl.bindSampler(s.textureUnit, null);
      }
    }

    let wantMask = 0;
    if (pipe.attributes.length > 0) {
      if (!vertexBuf || vertexBuf.host.state === "Destroyed" || vertexBuf.host.glTarget !== gl.ARRAY_BUFFER) {
        throw new Error("missing or invalid vertex buffer at slot 0");
      }
      const stride = pipe.arrayStride;
      const baseOff = vertexBuf.offset + firstInstance * stride;
      gl.bindBuffer(gl.ARRAY_BUFFER, vertexBuf.host.glBuf);
      for (const attr of pipe.attributes) {
        const loc = attr.shaderLocation;
        wantMask |= 1 << loc;
        gl.vertexAttribPointer(loc, 4, gl.FLOAT, false, stride, baseOff + attr.offset);
        gl.vertexAttribDivisor(loc, 1);
      }
    }
    const diff = enabledAttribMask ^ wantMask;
    if (diff !== 0) {
      for (let loc = 0; loc < 16; loc += 1) {
        const bit = 1 << loc;
        if ((diff & bit) === 0) continue;
        if ((wantMask & bit) !== 0) gl.enableVertexAttribArray(loc);
        else gl.disableVertexAttribArray(loc);
      }
      enabledAttribMask = wantMask;
    }
  }

  function execSubmit(cmd, seq) {
    if (cmd.consumed) {
      throw new Error("webgl2: command buffer already submitted");
    }
    cmd.consumed = true;
    const ops = cmd.ops;
    const held = cmd.heldObjects;

    let target = null;
    let curPipe = null;
    let curBindGroups = [];
    let curVB = null;

    try {
      for (let i = 0; i < ops.length; i += 1) {
        requireGL();
        const op = ops[i];
        switch (op.kind) {
          case "copyTexToTex":
            execCopyTexToTexReplay(op);
            break;
          case "copyTexToBuf":
            execCopyTexToBufReplay(op);
            break;
          case "beginPass": {
            target = resolveTextureTarget(op.targetRef);
            const fb = target.kind === "offscreen" ? ensureTextureFBO(target.tex) : null;
            target.fb = fb;
            curPipe = null;
            curBindGroups = [];
            curVB = null;
            gl.bindFramebuffer(gl.FRAMEBUFFER, fb);
            gl.disable(gl.SCISSOR_TEST);
            gl.viewport(0, 0, target.width, target.height);
            gl.colorMask(true, true, true, true);
            gl.disable(gl.CULL_FACE);
            gl.disable(gl.DEPTH_TEST);
            gl.disable(gl.STENCIL_TEST);
            gl.enable(gl.BLEND);
            gl.blendEquationSeparate(gl.FUNC_ADD, gl.FUNC_ADD);
            if (op.loadOp === 0) {
              gl.clearColor(op.cr, op.cg, op.cb, op.ca);
              gl.clear(gl.COLOR_BUFFER_BIT);
            }
            break;
          }
          case "setPipeline":
            curPipe = op.pipe;
            if (!target) throw new Error("setPipeline outside active render pass");
            applyPipelineState(curPipe, target);
            break;
          case "setBindGroup":
            curBindGroups[op.index] = op.entries;
            break;
          case "setVB":
            if (op.slot === 0) curVB = op;
            break;
          case "setScissor":
            if (!target) throw new Error("setScissor outside active render pass");
            applyScissorForTarget(target, op.x, op.y, op.w, op.h);
            break;
          case "draw":
            if (!target || !curPipe) throw new Error("draw without active pass or pipeline");
            if (op.vertexCount === 0 || op.instanceCount === 0) break;
            bindDrawResources(curPipe, curBindGroups, curVB, op.firstInstance);
            gl.drawArraysInstanced(gl.TRIANGLES, op.firstVertex, op.vertexCount, op.instanceCount);
            break;
          case "endPass":
            target = null;
            curPipe = null;
            curBindGroups = [];
            curVB = null;
            resetGLPassState();
            break;
          default:
            throw new Error(`unknown recorded op: ${op.kind}`);
        }
      }
      gl.flush();
      drainGLErrorsIfScoped();
      if (!ensureGLAliveOrMarkLost()) {
        throw new Error("WebGL2 context lost");
      }
    } finally {
      resetGLPassState();
      if (held) releaseHostSet(held);
      cmd.ops = null;
      cmd.heldObjects = null;
    }

    if (seq > jsSubmittedSeq) jsSubmittedSeq = seq;
    const gen = generation;
    const targetSeq = seq;
    Promise.resolve().then(() => {
      if (!isLive(gen)) return;
      if (!ensureGLAliveOrMarkLost()) {
        flushPendingEvents(gen);
        return;
      }
      if (targetSeq > completedSeq) completedSeq = targetSeq;
      if (completedSeq > lastNotifiedSeq) {
        lastNotifiedSeq = completedSeq;
        callbacks.onSubmitDone(completedSeq);
      }
    });
  }

  function execQueueOrPassOp(op, r, stagingPtr, stagingLen) {
    switch (op) {
      case OP_WRITE_BUFFER: {
        const bufH = r.u64();
        const offset = r.u64();
        const sOff = r.u32();
        const dLen = r.u32();
        if (sOff + dLen > stagingLen) throw new RangeError("staging slice out of range");
        const buf = requireEntry(bufH, "buffer");
        const data = dLen === 0 ? new Uint8Array(0) : viewU8.subarray(stagingPtr + sOff, stagingPtr + sOff + dLen);
        writeBufferHost(buf.host, offset, data);
        return true;
      }
      case OP_WRITE_TEXTURE: {
        const texH = r.u64();
        const ox = r.u32();
        const oy = r.u32();
        const oz = r.u32();
        const lOff = r.u64();
        const bpr = r.u32();
        const rpi = r.u32();
        const w = r.u32();
        const h = r.u32();
        const d = r.u32();
        const sOff = r.u32();
        const dLen = r.u32();
        void rpi;
        if (sOff + dLen > stagingLen) throw new RangeError("staging slice out of range");
        const tex = requireEntry(texH, "texture");
        const data = dLen === 0 ? new Uint8Array(0) : viewU8.subarray(stagingPtr + sOff, stagingPtr + sOff + dLen);
        uploadTexture2D(tex.host, data, ox, oy, oz, lOff, bpr, w, h, d);
        return true;
      }
      case OP_COPY_TEXTURE_TO_TEXTURE: {
        const encH = r.u64();
        const srcH = r.u64();
        const sx = r.u32();
        const sy = r.u32();
        const sz = r.u32();
        const dstH = r.u64();
        const dx = r.u32();
        const dy = r.u32();
        const dz = r.u32();
        const w = r.u32();
        const h = r.u32();
        const d = r.u32();
        const enc = requireEntry(encH, "commandEncoder");
        if (enc.ops === null || enc.activePassHandle !== 0) {
          throw new Error("commandEncoder is finished or has an active render pass");
        }
        const srcRef = requireTextureRef(srcH, "copy source");
        const dstRef = requireTextureRef(dstH, "copy destination");
        const srcTarget = resolveTextureTarget(srcRef);
        const dstTarget = resolveTextureTarget(dstRef);
        if (srcTarget.format !== dstTarget.format) {
          throw new Error("webgl2: CopyTextureToTexture format mismatch");
        }
        if (srcTarget.kind === "offscreen" && dstTarget.kind === "offscreen" && srcTarget.tex === dstTarget.tex) {
          throw new Error("webgl2: self-copy on the same texture is not supported");
        }
        if (srcTarget.kind === "default" && dstTarget.kind === "default" && srcTarget.surfaceID === dstTarget.surfaceID) {
          throw new Error("webgl2: self-copy on the same surface texture is not supported");
        }
        validateTextureRect(sx, sy, sz, w, h, d, srcTarget.width, srcTarget.height);
        validateTextureRect(dx, dy, dz, w, h, d, dstTarget.width, dstTarget.height);
        if (srcTarget.kind === "offscreen") ensureTextureFBO(srcTarget.tex);
        if (dstTarget.kind === "offscreen") ensureTextureFBO(dstTarget.tex);

        if (srcTarget.kind === "offscreen") retainHostInto(enc.heldObjects, srcTarget.tex);
        if (dstTarget.kind === "offscreen") retainHostInto(enc.heldObjects, dstTarget.tex);
        enc.ops.push({ kind: "copyTexToTex", srcRef, sx, sy, dstRef, dx, dy, w, h });
        return true;
      }
      case OP_COPY_TEXTURE_TO_BUFFER: {
        const encH = r.u64();
        const srcH = r.u64();
        const sx = r.u32();
        const sy = r.u32();
        const sz = r.u32();
        const dstH = r.u64();
        const lOff = r.u64();
        const bpr = r.u32();
        const rpi = r.u32();
        const w = r.u32();
        const h = r.u32();
        const d = r.u32();
        void rpi;
        const enc = requireEntry(encH, "commandEncoder");
        if (enc.ops === null || enc.activePassHandle !== 0) {
          throw new Error("commandEncoder is finished or has an active render pass");
        }
        const srcRef = requireTextureRef(srcH, "readback source");
        const dstEntry = requireEntry(dstH, "buffer");
        if (dstEntry.host.state !== "Live") {
          throw new Error(`readback destination buffer is in state ${dstEntry.host.state}`);
        }
        const srcTarget = resolveTextureTarget(srcRef);
        if (srcTarget.format === FORMAT_RGBA32FLOAT) {
          throw new Error("webgl2: CopyTextureToBuffer does not support rgba32float");
        }
        validateTextureRect(sx, sy, sz, w, h, d, srcTarget.width, srcTarget.height);
        const bpp = formatBytesPerPixel(srcTarget.format);
        const effBpr = effectiveBytesPerRow(bpr, w, h, bpp);
        const totalBytes = h === 0 ? 0 : (h - 1) * effBpr + w * bpp;
        if (lOff + totalBytes > dstEntry.host.size) {
          throw new RangeError("CopyTextureToBuffer exceeds destination buffer size");
        }
        if (srcTarget.kind === "offscreen") {
          ensureTextureFBO(srcTarget.tex);
          retainHostInto(enc.heldObjects, srcTarget.tex);
        }
        retainHostInto(enc.heldObjects, dstEntry.host);
        enc.ops.push({ kind: "copyTexToBuf", srcRef, sx, sy, dstHost: dstEntry.host, lOff, effBpr, bpp, w, h });
        return true;
      }
      case OP_BEGIN_RENDER_PASS: {
        const passH = r.u64();
        const encH = r.u64();
        const viewH = r.u64();
        const loadOp = r.u8Val();
        const storeOp = r.u8Val();
        const cr = r.f64();
        const cg = r.f64();
        const cb = r.f64();
        const ca = r.f64();
        r.str();
        if (loadOp !== 0) {
          throw new Error(`unsupported loadOp code: ${loadOp}`);
        }
        if (storeOp !== 0) {
          throw new Error(`unsupported storeOp code: ${storeOp}`);
        }
        const enc = requireEntry(encH, "commandEncoder");
        if (enc.ops === null || enc.activePassHandle !== 0) {
          throw new Error("commandEncoder is finished or already has an active render pass");
        }
        const view = requireEntry(viewH, "textureView");
        const target = resolveTextureTarget(view.target);
        if (target.kind === "offscreen") {
          ensureTextureFBO(target.tex);
          retainHostInto(enc.heldObjects, target.tex);
        }
        const targetRef = target.kind === "default"
          ? { kind: "defaultTexture", surfaceID: view.target.surfaceID, configureEpoch: view.target.configureEpoch }
          : target.tex;
        enc.activePassHandle = passH;
        resources.set(passH, { kind: "renderPass", ownerEnc: enc });
        enc.ops.push({ kind: "beginPass", targetRef, loadOp, cr, cg, cb, ca });
        return true;
      }
      case OP_SET_PIPELINE: {
        const pass = requireEntry(r.u64(), "renderPass");
        const pipe = requireEntry(r.u64(), "renderPipeline");
        retainHostInto(pass.ownerEnc.heldObjects, pipe.programHost);
        pass.ownerEnc.ops.push({ kind: "setPipeline", pipe });
        return true;
      }
      case OP_SET_BIND_GROUP: {
        const pass = requireEntry(r.u64(), "renderPass");
        const index = r.u32();
        const groupH = r.u64();
        const group = requireEntry(groupH, "bindGroup");
        for (const host of group.hosts) retainHostInto(pass.ownerEnc.heldObjects, host);
        pass.ownerEnc.ops.push({ kind: "setBindGroup", index, entries: group.entries });
        return true;
      }
      case OP_SET_VERTEX_BUFFER: {
        const pass = requireEntry(r.u64(), "renderPass");
        const slot = r.u32();
        const bufH = r.u64();
        const offset = r.u64();
        const size = r.u64OrWholeSize();
        const buf = requireEntry(bufH, "buffer");
        retainHostInto(pass.ownerEnc.heldObjects, buf.host);
        pass.ownerEnc.ops.push({ kind: "setVB", slot, host: buf.host, offset, size });
        return true;
      }
      case OP_SET_SCISSOR_RECT: {
        const pass = requireEntry(r.u64(), "renderPass");
        pass.ownerEnc.ops.push({ kind: "setScissor", x: r.u32(), y: r.u32(), w: r.u32(), h: r.u32() });
        return true;
      }
      case OP_DRAW: {
        const pass = requireEntry(r.u64(), "renderPass");
        pass.ownerEnc.ops.push({
          kind: "draw",
          vertexCount: r.u32(),
          instanceCount: r.u32(),
          firstVertex: r.u32(),
          firstInstance: r.u32(),
        });
        return true;
      }
      case OP_END_RENDER_PASS: {
        const passH = r.u64();
        const pass = resources.get(passH);
        if (!pass || pass.kind !== "renderPass") return true;
        const enc = pass.ownerEnc;
        resources.delete(passH);
        if (enc && enc.activePassHandle === passH) {
          enc.activePassHandle = 0;
          if (enc.ops !== null) enc.ops.push({ kind: "endPass" });
        }
        return true;
      }
      case OP_FINISH: {
        const cmdH = r.u64();
        const encH = r.u64();
        const enc = requireEntry(encH, "commandEncoder");
        if (enc.activePassHandle !== 0 || enc.ops === null) {
          throw new Error("cannot finish commandEncoder with active pass or already finished");
        }
        const ops = enc.ops;
        const heldObjects = enc.heldObjects;
        enc.ops = null;
        enc.heldObjects = null;
        resources.set(cmdH, { kind: "commandBuffer", ops, heldObjects, consumed: false });
        return true;
      }
      case OP_SUBMIT: {
        const cmdH = r.u64();
        const seq = r.u64();
        const cmd = requireEntry(cmdH, "commandBuffer");
        execSubmit(cmd, seq);
        return true;
      }
      case OP_FLUSH_WRITES:
        // No-op on WebGL2: FIFO bufferSubData/texSubImage2D writes are already
        // ordered ahead of subsequent draws, and jsSubmittedSeq must not advance.
        return true;
      default:
        return false;
    }
  }

  function execOpen(reqID, cb) {
    if (closed) {
      safeCall(() => cb.onAsyncResult(reqID, false, { stage: "device", noAdapter: false, message: "executor closed" }));
      return;
    }
    callbacks = cb;
    openReqID = reqID;
    const gen = generation;
    let settled = false;
    const settle = (ok, payload) => {
      if (settled || !isLive(gen)) return;
      settled = true;
      if (openReqID === reqID) openReqID = 0;
      cb.onAsyncResult(reqID, ok, payload);
    };

    const canvas = lookupCanvas(1) || (typeof OffscreenCanvas === "function" ? new OffscreenCanvas(1, 1) : null);
    if (!canvas || typeof canvas.getContext !== "function") {
      settle(false, { stage: "adapter", noAdapter: true, message: "WebGL2 canvas is unavailable" });
      return;
    }

    const ctxAttrs = {
      alpha: false,
      antialias: false,
      depth: false,
      stencil: false,
      preserveDrawingBuffer: Boolean(preserveDrawingBuffer),
    };
    const ctx = canvas.getContext("webgl2", ctxAttrs);
    if (!ctx) {
      settle(false, { stage: "adapter", noAdapter: true, message: "WebGL2 is unavailable" });
      return;
    }
    if (ctx.isContextLost()) {
      settle(false, { stage: "device", noAdapter: false, message: "WebGL2 context is already lost" });
      return;
    }

    gl = ctx;
    glCanvas = canvas;
    lostState = "ok";

    const onLost = (ev) => {
      if (!isLive(gen)) return;
      if (ev && typeof ev.preventDefault === "function") ev.preventDefault();
      markContextLost("WebGL2 context lost");
      flushPendingEvents(gen);
    };
    const onRestored = () => {
      // Device-lost events are terminal for this Go Device instance; listener
      // remains attached until closeFence so restored notifications never throw.
    };
    if (typeof canvas.addEventListener === "function") {
      canvas.addEventListener("webglcontextlost", onLost);
      canvas.addEventListener("webglcontextrestored", onRestored);
      restoreCleanup = () => {
        if (typeof canvas.removeEventListener === "function") {
          canvas.removeEventListener("webglcontextlost", onLost);
          canvas.removeEventListener("webglcontextrestored", onRestored);
        }
      };
    }

    vao = gl.createVertexArray();
    gl.bindVertexArray(vao);
    maxTexDim = gl.getParameter(gl.MAX_TEXTURE_SIZE) || 4096;
    uboAlign = gl.getParameter(gl.UNIFORM_BUFFER_OFFSET_ALIGNMENT) || 256;
    drainGLErrors();
    if (!ensureGLAliveOrMarkLost()) {
      flushPendingEvents(gen);
      settle(false, { stage: "device", noAdapter: false, message: "WebGL2 context lost during open" });
      return;
    }

    const dbg = gl.getExtension("WEBGL_debug_renderer_info");
    const renderer = dbg ? String(gl.getParameter(dbg.UNMASKED_RENDERER_WEBGL) || "") : String(gl.getParameter(gl.RENDERER) || "");
    const vendor = dbg ? String(gl.getParameter(dbg.UNMASKED_VENDOR_WEBGL) || "") : "";
    const version = String(gl.getParameter(gl.VERSION) || "WebGL 2.0");
    const software = /swiftshader|llvmpipe|software/i.test(renderer);

    Promise.resolve().then(() => {
      if (!isLive(gen)) return;
      if (!ensureGLAliveOrMarkLost()) {
        flushPendingEvents(gen);
        settle(false, { stage: "device", noAdapter: false, message: "WebGL2 context lost during open" });
        return;
      }
      flushPendingEvents(gen);
      if (!isLive(gen)) return;
      settle(true, {
        name: renderer,
        driver: vendor,
        description: version,
        vendorID: 0,
        deviceID: 0,
        maxTextureDimension2D: maxTexDim,
        adapterType: software ? 4 : ADAPTER_TYPE_OTHER,
        software,
        preferredFormat: "rgba8unorm",
        backend: "webgl2",
      });
    });
  }

  return {
    open(reqID, cb) {
      const gen = generation;
      try {
        execOpen(reqID, cb);
      } catch (err) {
        const stillOpen = !closed;
        flushPendingEvents(gen);
        const shouldReply = stillOpen && isLive(gen);
        closeFence();
        if (shouldReply) {
          safeCall(() => cb.onAsyncResult(reqID, false, { stage: "device", noAdapter: false, message: errMessage(err) }));
        }
      }
    },

    cancelOpen() {
      closeFence();
    },

    flush(cmdPtr, cmdLen, stagingPtr, stagingLen) {
      const gen = generation;
      let errMsg = "";
      try {
        requireGL();
        if (cmdLen === 0) return "";
        refreshMemory();
        if (!viewDV || !viewU8) return "wasm memory unavailable";
        const reader = new CmdReader(viewDV, viewU8, cmdPtr, cmdPtr + cmdLen);
        while (reader.pos < reader.end) {
          requireGL();
          const op = reader.u8Val();
          if (execCreateOp(op, reader)) continue;
          if (execReleaseOp(op, reader)) continue;
          if (execQueueOrPassOp(op, reader, stagingPtr, stagingLen)) continue;
          throw new Error(`unknown command opcode: ${op}`);
        }
        if (!ensureGLAliveOrMarkLost()) {
          throw new Error("WebGL2 context lost");
        }
      } catch (err) {
        ensureGLAliveOrMarkLost();
        errMsg = errMessage(err);
      } finally {
        flushPendingEvents(gen);
      }
      return errMsg;
    },

    writeDirect(kind, handle, offsetOrMip, dataPtr, dataLen, metaPtr, metaLen) {
      const gen = generation;
      let errMsg = "";
      try {
        requireGL();
        refreshMemory();
        if (!viewU8 || !viewDV) return "wasm memory unavailable";
        const data = dataLen === 0 ? new Uint8Array(0) : viewU8.subarray(dataPtr, dataPtr + dataLen);
        if (kind === 0) {
          if (offsetOrMip < 0 || offsetOrMip > MAX_SAFE_INT) {
            return `offset exceeds JS safe integer: ${offsetOrMip}`;
          }
          const buf = requireEntry(handle, "buffer");
          writeBufferHost(buf.host, offsetOrMip, data);
        } else if (kind === 1) {
          if (metaLen !== WRITE_TEXTURE_META_SIZE) {
            return `invalid writeDirect texture metadata length: ${metaLen}`;
          }
          const tex = requireEntry(handle, "texture");
          const ox = viewDV.getUint32(metaPtr, true);
          const oy = viewDV.getUint32(metaPtr + 4, true);
          const oz = viewDV.getUint32(metaPtr + 8, true);
          const bpr = viewDV.getUint32(metaPtr + 12, true);
          const w = viewDV.getUint32(metaPtr + 20, true);
          const h = viewDV.getUint32(metaPtr + 24, true);
          const d = viewDV.getUint32(metaPtr + 28, true);
          const lOff = readSafeU64FromDV(viewDV, metaPtr + 32);
          uploadTexture2D(tex.host, data, ox, oy, oz, lOff, bpr, w, h, d);
        } else {
          errMsg = `unknown writeDirect kind: ${kind}`;
        }
        if (errMsg === "" && !ensureGLAliveOrMarkLost()) {
          throw new Error("WebGL2 context lost");
        }
      } catch (err) {
        ensureGLAliveOrMarkLost();
        errMsg = errMessage(err);
      } finally {
        flushPendingEvents(gen);
      }
      return errMsg;
    },

    syncCall(op, argPtr, argLen, outPtr, outCap) {
      const gen = generation;
      let code = -1;
      try {
        refreshMemory();
        if (!viewDV || !viewU8) return -1;
        const argDV = argLen === 0 ? new DataView(cachedBuf, 0, 0) : new DataView(cachedBuf, argPtr, argLen);
        switch (op) {
          case SYNC_CREATE_SURFACE:
            code = handleSyncCreateSurface(argDV);
            break;
          case SYNC_SURFACE_CAPABILITIES:
            code = handleSyncSurfaceCaps(argDV, outPtr, outCap);
            break;
          case SYNC_CONFIGURE_SURFACE:
            code = handleSyncConfigureSurface(argDV);
            break;
          case SYNC_UNCONFIGURE_SURFACE:
            code = handleSyncUnconfigureSurface(argDV);
            break;
          case SYNC_CURRENT_TEXTURE:
            code = handleSyncCurrentTexture(argDV, outPtr, outCap);
            break;
          case SYNC_PRESENT:
            code = handleSyncPresent(argDV, outPtr, outCap);
            break;
          case SYNC_RELEASE_SURFACE:
            code = handleSyncReleaseSurface(argDV);
            break;
          default:
            code = writeSyncError(outPtr, outCap, `unknown syncCall op: ${op}`);
            break;
        }
      } catch (err) {
        code = writeSyncError(outPtr, outCap, errMessage(err));
      } finally {
        flushPendingEvents(gen);
      }
      return code;
    },

    mapRead(reqID, bufHandle, offset, size) {
      const gen = generation;
      let settled = false;
      const settle = (copy, errMsg) => {
        if (settled || !isLive(gen)) return;
        settled = true;
        callbacks.onMapDone(reqID, copy, errMsg || "");
      };
      try {
        requireGL();
        const entry = requireEntry(bufHandle, "buffer");
        const host = entry.host;
        if (host.state !== "Live" || (host.usage & BUFFER_USAGE_MAP_READ) === 0) {
          settle(null, `buffer ${bufHandle} is not readable`);
          return;
        }
        if (offset < 0 || offset > MAX_SAFE_INT || offset > host.size) {
          settle(null, `mapRead offset out of range: ${offset}`);
          return;
        }
        const effSize = size === -1 ? host.size - offset : size;
        if (effSize < 0 || effSize > MAX_SAFE_INT || offset + effSize > host.size) {
          settle(null, `mapRead size out of range: ${effSize}`);
          return;
        }
        host.state = "Mapping";
        Promise.resolve().then(() => {
          let copy = null;
          let errMsg = "";
          try {
            if (!isLive(gen)) return;
            if (!ensureGLAliveOrMarkLost()) {
              errMsg = "WebGL2 context lost";
            } else {
              copy = host.cpuData.slice(offset, offset + effSize);
            }
          } finally {
            if (host.state === "Mapping") host.state = "Live";
            reclaimHost(host);
          }
          if (!isLive(gen)) return;
          flushPendingEvents(gen);
          settle(copy, errMsg);
        });
      } catch (err) {
        ensureGLAliveOrMarkLost();
        flushPendingEvents(gen);
        settle(null, errMessage(err));
      }
    },

    waitIdle(reqID) {
      const gen = generation;
      const settle = (ok, msg) => {
        if (!isLive(gen)) return;
        callbacks.onAsyncResult(reqID, ok, msg || "");
      };
      if (!ensureGLAliveOrMarkLost()) {
        Promise.resolve().then(() => {
          flushPendingEvents(gen);
          settle(false, "WebGL2 context lost or closed");
        });
        return;
      }
      try {
        gl.finish();
        drainGLErrors();
      } catch (err) {
        ensureGLAliveOrMarkLost();
        Promise.resolve().then(() => {
          flushPendingEvents(gen);
          settle(false, errMessage(err));
        });
        return;
      }
      const targetSeq = jsSubmittedSeq;
      Promise.resolve().then(() => {
        if (!isLive(gen)) return;
        if (!ensureGLAliveOrMarkLost()) {
          flushPendingEvents(gen);
          settle(false, "WebGL2 context lost");
          return;
        }
        if (targetSeq > completedSeq) completedSeq = targetSeq;
        if (completedSeq > lastNotifiedSeq) {
          lastNotifiedSeq = completedSeq;
          callbacks.onSubmitDone(completedSeq);
        }
        if (!isLive(gen)) return;
        flushPendingEvents(gen);
        settle(true, "");
      });
    },

    pushErrorScope(filter) {
      const gen = generation;
      let errMsg = "";
      try {
        requireGL();
        if (filter !== "validation" && filter !== "out-of-memory" && filter !== "internal") {
          return `unsupported error scope filter: ${filter}`;
        }
        drainGLErrors();
        if (!ensureGLAliveOrMarkLost()) throw new Error("WebGL2 context lost");
        errorScopeStack.push({ filter, firstError: "" });
      } catch (err) {
        ensureGLAliveOrMarkLost();
        errMsg = errMessage(err);
      } finally {
        flushPendingEvents(gen);
      }
      return errMsg;
    },

    popErrorScope(reqID) {
      const gen = generation;
      const settle = (ok, msg) => {
        if (!isLive(gen)) return;
        callbacks.onAsyncResult(reqID, ok, msg || "");
      };
      if (!ensureGLAliveOrMarkLost()) {
        Promise.resolve().then(() => {
          flushPendingEvents(gen);
          settle(false, "WebGL2 context lost or closed");
        });
        return;
      }
      drainGLErrors();
      if (!ensureGLAliveOrMarkLost()) {
        Promise.resolve().then(() => {
          flushPendingEvents(gen);
          settle(false, "WebGL2 context lost");
        });
        return;
      }
      if (errorScopeStack.length === 0) {
        Promise.resolve().then(() => {
          flushPendingEvents(gen);
          settle(false, "error scope stack is empty");
        });
        return;
      }
      const scope = errorScopeStack.pop();
      Promise.resolve().then(() => {
        if (!isLive(gen)) return;
        if (!ensureGLAliveOrMarkLost()) {
          flushPendingEvents(gen);
          settle(false, "WebGL2 context lost");
          return;
        }
        flushPendingEvents(gen);
        settle(scope.firstError === "", scope.firstError);
      });
    },

    dispose() {
      closeFence();
    },
  };
}
