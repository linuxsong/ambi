// Worker-side WebGL2 fallback executor implementing the frozen 10-method
// contract consumed by internal/gpu/browser (ADR-084 stage 5A-2).
// Zero static external imports: generated shader metadata and sha256Hex are
// injected via createWebGL2Executor({ canvases, getWasmMemory, preserveDrawingBuffer, shaders }).

const MAX_SAFE_INT = 9007199254740991;
const MAX_SAFE_HI = 0x1fffff;
const WRITE_TEXTURE_META_SIZE = 40;
const MAX_GL_ERROR_DRAIN = 64;
const BINDING_INDEX_INLINE_CAP = 16;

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
const FORMAT_RGBA16FLOAT = 5;

const ALPHA_MODE_OPAQUE = 1;
const COLOR_SPACE_SRGB = 0;
const COLOR_SPACE_DISPLAY_P3 = 1;
const COLOR_SPACE_EXTENDED_LINEAR_SRGB = 2;
const SYNC_CONFIG_REJECTED = 1;
const SYNC_CONFIG_RECOVERY_FAILED = 2;
const COLOR_SPACE = {
  [COLOR_SPACE_SRGB]: "srgb",
  [COLOR_SPACE_DISPLAY_P3]: "display-p3",
};

function isValidSurfaceColorPair(format, colorSpace) {
  if (format === FORMAT_BGRA8UNORM || format === FORMAT_RGBA8UNORM) {
    return colorSpace === COLOR_SPACE_SRGB || colorSpace === COLOR_SPACE_DISPLAY_P3;
  }
  if (format === FORMAT_RGBA16FLOAT) {
    return colorSpace === COLOR_SPACE_EXTENDED_LINEAR_SRGB;
  }
  return false;
}
const SURFACE_STATUS_OPTIMAL = 1;
const SURFACE_STATUS_LOST = 5;

const BUFFER_USAGE_MAP_READ = 0x0001;
const BUFFER_USAGE_VERTEX = 0x0020;
const BUFFER_USAGE_UNIFORM = 0x0040;
const BUFFER_USAGE_STORAGE = 0x0080;
const TEXTURE_USAGE_COPY_DST = 0x02;
const TEXTURE_USAGE_RENDER_ATTACHMENT = 0x10;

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
    case FORMAT_RGBA16FLOAT:
      return 8;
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
    case FORMAT_RGBA16FLOAT:
      return { internalFormat: gl.RGBA16F, format: gl.RGBA, type: gl.HALF_FLOAT, bpp: 8 };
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

function indexEntriesByBinding(entries) {
  const byBinding = new Array(BINDING_INDEX_INLINE_CAP);
  let extraByBinding = null;
  for (let i = 0; i < entries.length; i += 1) {
    const entry = entries[i];
    const b = entry.binding;
    if (b < BINDING_INDEX_INLINE_CAP) {
      if (byBinding[b] === undefined) byBinding[b] = entry;
      continue;
    }
    if (extraByBinding === null) extraByBinding = new Map();
    if (!extraByBinding.has(b)) extraByBinding.set(b, entry);
  }
  return { byBinding, extraByBinding };
}

function lookupBinding(indexed, binding) {
  if (!indexed) return undefined;
  if (binding < BINDING_INDEX_INLINE_CAP) return indexed.byBinding[binding];
  return indexed.extraByBinding ? indexed.extraByBinding.get(binding) : undefined;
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
    const match = lookupBinding(bgl, b.binding);
    if (!match || match.bufType !== 1) {
      throw new Error(`pipeline layout missing uniform binding (${b.group},${b.binding}) for ${meta.key}`);
    }
  }
  for (const s of meta.samplers) {
    const texBgl = layoutEntry.layouts[s.group];
    const texMatch = lookupBinding(texBgl, s.binding);
    if (!texMatch || texMatch.texType === 0) {
      throw new Error(`pipeline layout missing texture binding (${s.group},${s.binding}) for ${meta.key}`);
    }
    if (!s.needsSampler) continue;
    const sampBgl = layoutEntry.layouts[s.samplerGroup];
    const sampMatch = lookupBinding(sampBgl, s.samplerBinding);
    if (!sampMatch || sampMatch.sampType !== 1) {
      throw new Error(`pipeline layout missing sampler binding (${s.samplerGroup},${s.samplerBinding}) for ${meta.key}`);
    }
  }
}

function f32ToF16(bits) {
  const sign = (bits >>> 16) & 0x8000;
  const exponent = (bits >>> 23) & 0xff;
  const mantissa = bits & 0x7fffff;
  if (exponent === 0xff) {
    if (mantissa === 0) return sign | 0x7c00;
    const payload = mantissa >>> 13;
    return sign | 0x7c00 | (payload === 0 ? 1 : payload);
  }

  const unbiasedExponent = exponent === 0 ? -126 : exponent - 127;
  if (unbiasedExponent > 15) return sign | 0x7c00;
  if (unbiasedExponent < -26) return sign;
  const significand = exponent === 0 ? mantissa : mantissa | 0x800000;
  if (unbiasedExponent < -14) {
    const shift = -1 - unbiasedExponent;
    let half = significand >> shift;
    const remainder = significand - (half << shift);
    const halfway = 1 << (shift - 1);
    if (remainder > halfway || (remainder === halfway && (half & 1) !== 0)) half += 1;
    return sign | half;
  }

  let halfExponent = unbiasedExponent + 15;
  let halfMantissa = mantissa >>> 13;
  const remainder = mantissa & 0x1fff;
  if (remainder > 0x1000 || (remainder === 0x1000 && (halfMantissa & 1) !== 0)) {
    halfMantissa += 1;
    if (halfMantissa === 0x400) {
      halfMantissa = 0;
      halfExponent += 1;
    }
  }
  if (halfExponent >= 31) return sign | 0x7c00;
  return sign | (halfExponent << 10) | halfMantissa;
}

function copyRGBA16FloatPixels(source, sourceOffset, destination, destinationOffset, pixelCount) {
  const output = new DataView(destination.buffer, destination.byteOffset, destination.byteLength);
  const sourceBits = new Uint32Array(source.buffer, source.byteOffset, source.length);
  for (let i = 0; i < pixelCount; i += 1) {
    for (let channel = 0; channel < 4; channel += 1) {
      const half = f32ToF16(sourceBits[sourceOffset + i * 4 + channel]);
      output.setUint16(destinationOffset + i * 8 + channel * 2, half, true);
    }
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

export function createWebGL2Executor({ canvases, getWasmMemory, preserveDrawingBuffer = false, supportsDisplayP3, shaders } = {}) {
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
  let hasColorBufferFloat16 = false;

  let jsSubmittedSeq = 0;
  let completedSeq = 0;
  let lastNotifiedSeq = 0;

  let vao = null;
  let parallelCompileExt = null;
  let uploadScratch = new ArrayBuffer(0);
  let readbackScratch = new Uint8Array(0);
  const scratchUBOs = new Map();
  const errorScopeStack = [];
  const pendingDeviceEvents = [];
  const pendingPrograms = new Set();

  const resources = new Map();
  const programCache = new Map();
  const surfaces = new Map();
  const activeCanvasIDs = new Set();

  function createInitialGLState() {
    return {
      program: null,
      blendSrcRGB: -1,
      staticPassInitialized: false,
      colorMask: -1,
      scissorEnabled: false,
      scissorX: -1,
      scissorY: -1,
      scissorW: -1,
      scissorH: -1,
      vpW: -1,
      vpH: -1,
      clearR: Number.NaN,
      clearG: Number.NaN,
      clearB: Number.NaN,
      clearA: Number.NaN,
      readFB: null,
      drawFB: null,
      activeTexUnit: 0,
      tex2D: [null, null],
      samplers: [null, null],
      arrayBuffer: null,
      uniformBuffer: null,
      uboSlots: [],
      attribPtr: new Array(16).fill(null),
      divisorSetMask: 0,
      enabledAttribMask: 0,
      unpackAlign: 4,
      unpackRowLength: 0,
      unpackSkipPixels: 0,
      unpackSkipRows: 0,
      packAlign: 4,
      hasUnflushedCommands: false,
    };
  }

  let glState = createInitialGLState();

  function resetGLStateCache() {
    glState = createInitialGLState();
  }

  function invalidateUBOSlotsForBuffer(glBuf) {
    for (let i = 0; i < glState.uboSlots.length; i += 1) {
      const cur = glState.uboSlots[i];
      if (cur && cur.glBuf === glBuf) glState.uboSlots[i] = undefined;
    }
  }

  function invalidateBufferMirror(glBuf) {
    invalidateUBOSlotsForBuffer(glBuf);
    for (let loc = 0; loc < 16; loc += 1) {
      const ap = glState.attribPtr[loc];
      if (ap && ap.glBuf === glBuf) glState.attribPtr[loc] = null;
    }
  }

  function setProgram(prog) {
    if (glState.program === prog) return;
    try {
      gl.useProgram(prog);
      glState.program = prog;
    } catch (err) {
      glState.program = undefined;
      throw err;
    }
  }

  function setBlendSrcFactor(glSrc) {
    if (glState.blendSrcRGB === glSrc) return;
    try {
      gl.blendFuncSeparate(glSrc, gl.ONE_MINUS_SRC_ALPHA, gl.ONE, gl.ONE_MINUS_SRC_ALPHA);
      glState.blendSrcRGB = glSrc;
    } catch (err) {
      glState.blendSrcRGB = -1;
      throw err;
    }
  }

  function initStaticPassState() {
    if (glState.staticPassInitialized) return;
    try {
      gl.disable(gl.CULL_FACE);
      gl.disable(gl.DEPTH_TEST);
      gl.disable(gl.STENCIL_TEST);
      gl.enable(gl.BLEND);
      gl.blendEquationSeparate(gl.FUNC_ADD, gl.FUNC_ADD);
      glState.staticPassInitialized = true;
    } catch (err) {
      glState.staticPassInitialized = false;
      throw err;
    }
  }

  function setColorMask(mask) {
    const m = Number(mask) & 15;
    if (glState.colorMask === m) return;
    try {
      gl.colorMask((m & 1) !== 0, (m & 2) !== 0, (m & 4) !== 0, (m & 8) !== 0);
      glState.colorMask = m;
    } catch (err) {
      glState.colorMask = -1;
      throw err;
    }
  }

  function setScissorEnabled(enabled) {
    if (glState.scissorEnabled === enabled) return;
    try {
      if (enabled) gl.enable(gl.SCISSOR_TEST);
      else gl.disable(gl.SCISSOR_TEST);
      glState.scissorEnabled = enabled;
    } catch (err) {
      glState.scissorEnabled = undefined;
      throw err;
    }
  }

  function setScissorRect(x, y, w, h) {
    if (glState.scissorX === x && glState.scissorY === y && glState.scissorW === w && glState.scissorH === h) {
      return;
    }
    try {
      gl.scissor(x, y, w, h);
      glState.scissorX = x;
      glState.scissorY = y;
      glState.scissorW = w;
      glState.scissorH = h;
    } catch (err) {
      glState.scissorX = -1;
      glState.scissorY = -1;
      glState.scissorW = -1;
      glState.scissorH = -1;
      throw err;
    }
  }

  function setViewport(w, h) {
    if (glState.vpW === w && glState.vpH === h) return;
    try {
      gl.viewport(0, 0, w, h);
      glState.vpW = w;
      glState.vpH = h;
    } catch (err) {
      glState.vpW = -1;
      glState.vpH = -1;
      throw err;
    }
  }

  function setClearColor(r, g, b, a) {
    if (glState.clearR === r && glState.clearG === g && glState.clearB === b && glState.clearA === a) {
      return;
    }
    try {
      gl.clearColor(r, g, b, a);
      glState.clearR = r;
      glState.clearG = g;
      glState.clearB = b;
      glState.clearA = a;
    } catch (err) {
      glState.clearR = Number.NaN;
      glState.clearG = Number.NaN;
      glState.clearB = Number.NaN;
      glState.clearA = Number.NaN;
      throw err;
    }
  }

  function setFramebuffer(fb) {
    if (glState.readFB === fb && glState.drawFB === fb) return;
    try {
      gl.bindFramebuffer(gl.FRAMEBUFFER, fb);
      glState.readFB = fb;
      glState.drawFB = fb;
    } catch (err) {
      glState.readFB = undefined;
      glState.drawFB = undefined;
      throw err;
    }
  }

  function setReadFramebuffer(fb) {
    if (glState.readFB === fb) return;
    try {
      gl.bindFramebuffer(gl.READ_FRAMEBUFFER, fb);
      glState.readFB = fb;
    } catch (err) {
      glState.readFB = undefined;
      throw err;
    }
  }

  function setDrawFramebuffer(fb) {
    if (glState.drawFB === fb) return;
    try {
      gl.bindFramebuffer(gl.DRAW_FRAMEBUFFER, fb);
      glState.drawFB = fb;
    } catch (err) {
      glState.drawFB = undefined;
      throw err;
    }
  }

  function setActiveTexture(unit) {
    if (glState.activeTexUnit === unit) return;
    try {
      gl.activeTexture(gl.TEXTURE0 + unit);
      glState.activeTexUnit = unit;
    } catch (err) {
      glState.activeTexUnit = -1;
      throw err;
    }
  }

  function bindTexture2D(unit, glTex) {
    if (glState.tex2D[unit] === glTex) return;
    try {
      setActiveTexture(unit);
      gl.bindTexture(gl.TEXTURE_2D, glTex);
      glState.tex2D[unit] = glTex;
    } catch (err) {
      glState.tex2D[unit] = undefined;
      throw err;
    }
  }

  function bindSampler(unit, glSampler) {
    if (glState.samplers[unit] === glSampler) return;
    try {
      gl.bindSampler(unit, glSampler);
      glState.samplers[unit] = glSampler;
    } catch (err) {
      glState.samplers[unit] = undefined;
      throw err;
    }
  }

  function setBuffer(target, glBuf) {
    const isArray = target === gl.ARRAY_BUFFER;
    if (isArray ? glState.arrayBuffer === glBuf : glState.uniformBuffer === glBuf) return;
    try {
      gl.bindBuffer(target, glBuf);
      if (isArray) glState.arrayBuffer = glBuf;
      else glState.uniformBuffer = glBuf;
    } catch (err) {
      if (isArray) glState.arrayBuffer = undefined;
      else glState.uniformBuffer = undefined;
      throw err;
    }
  }

  function setUniformBufferRange(slot, glBuf, offset, size) {
    const prev = glState.uboSlots[slot];
    if (prev && prev.glBuf === glBuf && prev.offset === offset && prev.size === size) {
      return;
    }
    try {
      gl.bindBufferRange(gl.UNIFORM_BUFFER, slot, glBuf, offset, size);
      glState.uboSlots[slot] = { glBuf, offset, size };
      glState.uniformBuffer = glBuf;
    } catch (err) {
      glState.uboSlots[slot] = undefined;
      glState.uniformBuffer = undefined;
      throw err;
    }
  }

  function setVertexAttribPointer(loc, glBuf, stride, offset) {
    const prev = glState.attribPtr[loc];
    if (prev && prev.glBuf === glBuf && prev.stride === stride && prev.offset === offset) {
      return;
    }
    try {
      gl.vertexAttribPointer(loc, 4, gl.FLOAT, false, stride, offset);
      glState.attribPtr[loc] = { glBuf, stride, offset };
    } catch (err) {
      glState.attribPtr[loc] = undefined;
      throw err;
    }
  }

  function setVertexAttribDivisor1(loc) {
    const bit = 1 << loc;
    if ((glState.divisorSetMask & bit) !== 0) return;
    try {
      gl.vertexAttribDivisor(loc, 1);
      glState.divisorSetMask |= bit;
    } catch (err) {
      glState.divisorSetMask &= ~bit;
      throw err;
    }
  }

  function setEnabledAttribMask(wantMask) {
    const resync = glState.enabledAttribMask === -1;
    if (!resync && glState.enabledAttribMask === wantMask) return;
    const diff = resync ? 0xffff : (glState.enabledAttribMask ^ wantMask);
    try {
      let nextMask = resync ? 0 : glState.enabledAttribMask;
      for (let loc = 0; loc < 16; loc += 1) {
        const bit = 1 << loc;
        if ((diff & bit) === 0) continue;
        if ((wantMask & bit) !== 0) {
          gl.enableVertexAttribArray(loc);
          nextMask |= bit;
        } else {
          gl.disableVertexAttribArray(loc);
          nextMask &= ~bit;
        }
      }
      glState.enabledAttribMask = nextMask;
    } catch (err) {
      glState.enabledAttribMask = -1;
      throw err;
    }
  }

  function setUnpackAlignment(align) {
    if (glState.unpackAlign === align) return;
    try {
      gl.pixelStorei(gl.UNPACK_ALIGNMENT, align);
      glState.unpackAlign = align;
    } catch (err) {
      glState.unpackAlign = -1;
      throw err;
    }
  }

  function setUnpackRowLength(rowLength) {
    if (glState.unpackRowLength === rowLength) return;
    try {
      gl.pixelStorei(gl.UNPACK_ROW_LENGTH, rowLength);
      glState.unpackRowLength = rowLength;
    } catch (err) {
      glState.unpackRowLength = -1;
      throw err;
    }
  }

  function setUnpackSkipPixels(pixels) {
    if (glState.unpackSkipPixels === pixels) return;
    try {
      gl.pixelStorei(gl.UNPACK_SKIP_PIXELS, pixels);
      glState.unpackSkipPixels = pixels;
    } catch (err) {
      glState.unpackSkipPixels = -1;
      throw err;
    }
  }

  function setUnpackSkipRows(rows) {
    if (glState.unpackSkipRows === rows) return;
    try {
      gl.pixelStorei(gl.UNPACK_SKIP_ROWS, rows);
      glState.unpackSkipRows = rows;
    } catch (err) {
      glState.unpackSkipRows = -1;
      throw err;
    }
  }

  function setPackAlignment(align) {
    if (glState.packAlign === align) return;
    try {
      gl.pixelStorei(gl.PACK_ALIGNMENT, align);
      glState.packAlign = align;
    } catch (err) {
      glState.packAlign = -1;
      throw err;
    }
  }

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
    resetGLStateCache();
    if (isLive(generation)) {
      pendingDeviceEvents.unshift({ kind: 2, msg: reason });
    }
  }

  function hasMatchingErrorScope(filter) {
    for (let i = errorScopeStack.length - 1; i >= 0; i -= 1) {
      if (errorScopeStack[i].filter === filter) return true;
    }
    return false;
  }

  function deleteProgramShaders(ctx, ph) {
    if (ph.vs) {
      if (ctx) safeCall(() => ctx.deleteShader(ph.vs));
      ph.vs = null;
    }
    if (ph.fs) {
      if (ctx) safeCall(() => ctx.deleteShader(ph.fs));
      ph.fs = null;
    }
  }

  function cleanupFailedProgram(ph, reason) {
    ph.linkState = "Failed";
    ph.linkError = reason;
    pendingPrograms.delete(ph);
    if (programCache.get(ph.key) === ph) programCache.delete(ph.key);
    const ctx = gl;
    if (ph.prog && glState.program === ph.prog) {
      safeCall(() => setProgram(null));
    }
    deleteProgramShaders(ctx, ph);
    if (ph.prog) {
      if (ctx) safeCall(() => ctx.deleteProgram(ph.prog));
      ph.prog = null;
    }
    ph.uFBFlipLoc = null;
  }

  // Single authoritative routing point for shader compile/link failures (D2930).
  function handleProgramFailure(ph, caller) {
    if (!ensureGLAliveOrMarkLost()) {
      if (caller === "draw" || caller === "waitIdle") {
        throw new Error("WebGL2 context lost");
      }
      return;
    }
    const msg = ph.linkError || `program failed (${ph.key})`;
    if (errorScopeStack.length > 0) {
      if (hasMatchingErrorScope("validation")) {
        routeGLError("validation", msg);
        return;
      }
      if (!ph.uncapturedReported) {
        ph.uncapturedReported = true;
        routeGLError("validation", msg);
      }
      return;
    }
    if (caller === "draw" || caller === "waitIdle") {
      ph.uncapturedReported = true;
      throw new Error(msg);
    }
    if (!ph.uncapturedReported) {
      ph.uncapturedReported = true;
      routeGLError("validation", msg);
    }
  }

  function beginProgramCompileAndLink(meta) {
    let vs = null;
    let fs = null;
    let prog = null;
    try {
      vs = gl.createShader(gl.VERTEX_SHADER);
      fs = gl.createShader(gl.FRAGMENT_SHADER);
      prog = gl.createProgram();
      if (!vs || !fs || !prog) {
        if (!ensureGLAliveOrMarkLost()) {
          throw new Error("WebGL2 context lost");
        }
        throw new Error(`failed to allocate WebGL2 shader/program objects (${meta.key})`);
      }
      gl.shaderSource(vs, meta.vertexGLSL);
      gl.compileShader(vs);
      gl.shaderSource(fs, meta.fragmentGLSL);
      gl.compileShader(fs);
      gl.attachShader(prog, vs);
      gl.attachShader(prog, fs);
      gl.linkProgram(prog);
      glState.hasUnflushedCommands = true;
      const ph = {
        hostKind: "program",
        key: meta.key,
        vs,
        fs,
        prog,
        uFBFlipLoc: null,
        lastFlipX: Number.NaN,
        lastFlipY: Number.NaN,
        meta,
        refCount: 0,
        state: "Live",
        linkState: "Linking",
        linkError: "",
        uncapturedReported: false,
      };
      vs = null;
      fs = null;
      prog = null;
      programCache.set(meta.key, ph);
      pendingPrograms.add(ph);
      return ph;
    } catch (err) {
      if (vs) safeCall(() => gl.deleteShader(vs));
      if (fs) safeCall(() => gl.deleteShader(fs));
      if (prog) safeCall(() => gl.deleteProgram(prog));
      throw err;
    }
  }

  function readLinkFailureReason(ph) {
    if (!ensureGLAliveOrMarkLost()) return "WebGL2 context lost";
    if (ph.vs && !gl.getShaderParameter(ph.vs, gl.COMPILE_STATUS)) {
      if (!ensureGLAliveOrMarkLost()) return "WebGL2 context lost";
      return `vertex shader compile failed (${ph.key}): ${gl.getShaderInfoLog(ph.vs) || ""}`;
    }
    if (ph.fs && !gl.getShaderParameter(ph.fs, gl.COMPILE_STATUS)) {
      if (!ensureGLAliveOrMarkLost()) return "WebGL2 context lost";
      return `fragment shader compile failed (${ph.key}): ${gl.getShaderInfoLog(ph.fs) || ""}`;
    }
    return `program link failed (${ph.key}): ${gl.getProgramInfoLog(ph.prog) || ""}`;
  }

  function finalizeProgram(ph, opts = {}) {
    if (!ph) return false;
    if (ph.linkState === "Ready") return true;
    if (ph.linkState === "Failed") return false;
    pendingPrograms.delete(ph);
    const keepBound = Boolean(opts.keepProgramBound);
    try {
      const linked = gl.getProgramParameter(ph.prog, gl.LINK_STATUS);
      if (!linked) {
        cleanupFailedProgram(ph, readLinkFailureReason(ph));
        return false;
      }
      for (const block of ph.meta.uniformBlocks) {
        const idx = gl.getUniformBlockIndex(ph.prog, block.blockName);
        if (idx === gl.INVALID_INDEX) {
          const msg = !ensureGLAliveOrMarkLost()
            ? "WebGL2 context lost"
            : `missing uniform block ${block.blockName} in ${ph.key}`;
          cleanupFailedProgram(ph, msg);
          return false;
        }
        gl.uniformBlockBinding(ph.prog, idx, block.bindingPoint);
      }
      setProgram(ph.prog);
      for (const s of ph.meta.samplers) {
        const loc = gl.getUniformLocation(ph.prog, s.uniformName);
        if (loc === null) {
          const msg = !ensureGLAliveOrMarkLost()
            ? "WebGL2 context lost"
            : `missing sampler uniform ${s.uniformName} in ${ph.key}`;
          cleanupFailedProgram(ph, msg);
          return false;
        }
        gl.uniform1i(loc, s.textureUnit);
      }
      ph.uFBFlipLoc = gl.getUniformLocation(ph.prog, ph.meta.fbFlipUniform);
      ph.linkState = "Ready";
      if (!keepBound) setProgram(null);
      drainGLErrorsIfScoped();
      return true;
    } catch (err) {
      ensureGLAliveOrMarkLost();
      cleanupFailedProgram(ph, errMessage(err));
      return false;
    } finally {
      deleteProgramShaders(gl, ph);
    }
  }

  function pollCompletedPrograms() {
    if (!parallelCompileExt || pendingPrograms.size === 0 || !isGLAlive()) return;
    const ext = parallelCompileExt;
    for (const ph of [...pendingPrograms]) {
      if (!ensureGLAliveOrMarkLost()) break;
      let complete = false;
      try {
        complete = Boolean(gl.getProgramParameter(ph.prog, ext.COMPLETION_STATUS_KHR));
      } catch (err) {
        ensureGLAliveOrMarkLost();
        cleanupFailedProgram(ph, errMessage(err));
        handleProgramFailure(ph, "poll");
        if (!isGLAlive()) break;
        continue;
      }
      if (!complete) continue;
      if (!finalizeProgram(ph, { keepProgramBound: false })) {
        handleProgramFailure(ph, "poll");
        if (!isGLAlive()) break;
      }
    }
  }

  function finalizePendingPrograms(caller) {
    if (pendingPrograms.size === 0 || !isGLAlive()) return;
    let firstErr = null;
    for (const ph of [...pendingPrograms]) {
      if (!ensureGLAliveOrMarkLost()) {
        if (caller === "waitIdle") throw new Error("WebGL2 context lost");
        break;
      }
      if (finalizeProgram(ph, { keepProgramBound: false })) continue;
      try {
        handleProgramFailure(ph, caller);
      } catch (err) {
        if (!isGLAlive()) throw err;
        if (!firstErr) firstErr = err;
      }
      if (!isGLAlive()) {
        if (caller === "waitIdle") throw new Error("WebGL2 context lost");
        break;
      }
    }
    if (firstErr) throw firstErr;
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

  function takeExternalUploadError() {
    if (!gl || lostState === "lost") return "WebGL2 context lost";
    let firstError = "";
    for (let i = 0; i < MAX_GL_ERROR_DRAIN; i += 1) {
      const err = gl.getError();
      if (err === gl.NO_ERROR) break;
      if (err === gl.CONTEXT_LOST_WEBGL) {
        markContextLost("WebGL2 context lost");
        return "WebGL2 context lost";
      }
      if (firstError === "") firstError = `WebGL2 external upload error 0x${err.toString(16)}`;
    }
    return firstError;
  }

  function uploadExternalBitmapHost(tex, bm, srcX, srcY, dstX, dstY, dstZ, w, h, depth) {
    const needUsage = TEXTURE_USAGE_COPY_DST | TEXTURE_USAGE_RENDER_ATTACHMENT;
    if ((tex.usage & needUsage) !== needUsage) {
      throw new Error("webgl2: external bitmap destination lacks CopyDestination|RenderAttachment usage");
    }
    if (tex.format !== FORMAT_RGBA8UNORM) throw new Error("webgl2: external bitmap upload requires rgba8unorm");
    const isCount = (n) => Number.isSafeInteger(n) && n >= 0;
    if (![srcX, srcY, dstX, dstY, dstZ, w, h].every(isCount)) {
      throw new RangeError("external bitmap copy coordinates must be non-negative integers");
    }
    validateTextureRect(dstX, dstY, dstZ, w, h, depth, tex.width, tex.height);
    if (srcX + w > bm.width || srcY + h > bm.height) {
      throw new RangeError("external bitmap source rectangle out of bounds");
    }
    if (w === 0 || h === 0) return "";
    const fullImage = srcX === 0 && srcY === 0 && w === bm.width && h === bm.height;
    const unit = glState.activeTexUnit >= 0 ? glState.activeTexUnit : 0;
    let uploadError = "";
    try {
      setActiveTexture(unit);
      bindTexture2D(unit, tex.glTex);
      setUnpackAlignment(1);
      if (fullImage) {
        setUnpackRowLength(0);
        setUnpackSkipPixels(0);
        setUnpackSkipRows(0);
        gl.texSubImage2D(gl.TEXTURE_2D, 0, dstX, dstY, gl.RGBA, gl.UNSIGNED_BYTE, bm);
      } else {
        setUnpackRowLength(bm.width);
        setUnpackSkipPixels(srcX);
        setUnpackSkipRows(srcY);
        gl.texSubImage2D(gl.TEXTURE_2D, 0, dstX, dstY, w, h, gl.RGBA, gl.UNSIGNED_BYTE, bm);
      }
      uploadError = takeExternalUploadError();
      if (uploadError === "") glState.hasUnflushedCommands = true;
    } finally {
      safeCall(() => setUnpackRowLength(0));
      safeCall(() => setUnpackSkipPixels(0));
      safeCall(() => setUnpackSkipRows(0));
      safeCall(() => bindTexture2D(unit, null));
    }
    return uploadError;
  }

  function destroyHost(host) {
    if (!host || host.state === "Destroyed") return;
    host.state = "Destroyed";
    const ctx = gl;
    switch (host.hostKind) {
      case "buffer":
        if (host.glBuf) {
          if (ctx && glState.arrayBuffer === host.glBuf) safeCall(() => setBuffer(ctx.ARRAY_BUFFER, null));
          if (ctx && glState.uniformBuffer === host.glBuf) safeCall(() => setBuffer(ctx.UNIFORM_BUFFER, null));
          invalidateBufferMirror(host.glBuf);
          if (ctx) safeCall(() => ctx.deleteBuffer(host.glBuf));
        }
        host.glBuf = null;
        host.cpuData = null;
        break;
      case "texture":
        if (host.fbo) {
          if (ctx && glState.readFB === host.fbo) safeCall(() => setReadFramebuffer(null));
          if (ctx && glState.drawFB === host.fbo) safeCall(() => setDrawFramebuffer(null));
          if (ctx) safeCall(() => ctx.deleteFramebuffer(host.fbo));
        }
        host.fbo = null;
        if (host.glTex) {
          for (let u = 0; u < glState.tex2D.length; u += 1) {
            if (ctx && glState.tex2D[u] === host.glTex) safeCall(() => bindTexture2D(u, null));
          }
          if (ctx) safeCall(() => ctx.deleteTexture(host.glTex));
        }
        host.glTex = null;
        break;
      case "sampler":
        if (host.glSampler) {
          for (let u = 0; u < glState.samplers.length; u += 1) {
            if (ctx && glState.samplers[u] === host.glSampler) safeCall(() => bindSampler(u, null));
          }
          if (ctx) safeCall(() => ctx.deleteSampler(host.glSampler));
        }
        host.glSampler = null;
        break;
      case "program":
        // Always finalize in-flight linking before teardown so compile/link errors
        // are routed identically regardless of KHR_parallel_shader_compile (D2930).
        if (isGLAlive() && host.linkState === "Linking") {
          if (!finalizeProgram(host, { keepProgramBound: false })) {
            handleProgramFailure(host, "destroy");
          }
        }
        pendingPrograms.delete(host);
        if (programCache.get(host.key) === host) programCache.delete(host.key);
        if (ctx && host.prog && glState.program === host.prog) safeCall(() => setProgram(null));
        deleteProgramShaders(ctx, host);
        if (ctx && host.prog) safeCall(() => ctx.deleteProgram(host.prog));
        host.prog = null;
        host.uFBFlipLoc = null;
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
      const nextCap = Math.max(byteLen, 256);
      invalidateUBOSlotsForBuffer(slot.glBuf);
      try {
        setBuffer(gl.UNIFORM_BUFFER, slot.glBuf);
        gl.bufferData(gl.UNIFORM_BUFFER, nextCap, gl.DYNAMIC_DRAW);
        glState.hasUnflushedCommands = true;
        slot.cap = nextCap;
      } finally {
        safeCall(() => setBuffer(gl.UNIFORM_BUFFER, null));
      }
    }
    return slot;
  }

  function ensureTextureFBO(tex) {
    if (tex.format === FORMAT_RGBA32FLOAT) {
      throw new Error("webgl2: rgba32float textures cannot be attached to framebuffers");
    }
    if (tex.format === FORMAT_RGBA16FLOAT && !hasColorBufferFloat16) {
      throw new Error("webgl2: rgba16float framebuffer requires a color-buffer-float extension");
    }
    if (tex.fbo) return tex.fbo;
    const fbo = gl.createFramebuffer();
    try {
      setFramebuffer(fbo);
      gl.framebufferTexture2D(gl.FRAMEBUFFER, gl.COLOR_ATTACHMENT0, gl.TEXTURE_2D, tex.glTex, 0);
      const status = gl.checkFramebufferStatus(gl.FRAMEBUFFER);
      if (status !== gl.FRAMEBUFFER_COMPLETE) {
        throw new Error(`webgl2: incomplete framebuffer status 0x${status.toString(16)}`);
      }
    } catch (err) {
      safeCall(() => gl.deleteFramebuffer(fbo));
      throw err;
    } finally {
      safeCall(() => setFramebuffer(null));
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
    setScissorRect(x, glY, w, h);
    setScissorEnabled(true);
  }

  function resetGLPassState() {
    if (!gl || lostState === "lost") return;
    safeCall(() => setProgram(null));
    safeCall(() => setScissorEnabled(false));
    safeCall(() => setColorMask(15));
    safeCall(() => setReadFramebuffer(null));
    safeCall(() => setDrawFramebuffer(null));
    for (let u = 0; u < glState.tex2D.length; u += 1) {
      safeCall(() => bindTexture2D(u, null));
    }
    for (let u = 0; u < glState.samplers.length; u += 1) {
      safeCall(() => bindSampler(u, null));
    }
    safeCall(() => setActiveTexture(0));
    safeCall(() => setBuffer(gl.ARRAY_BUFFER, null));
  }

  function closeFence() {
    closed = true;
    generation += 1;
    openReqID = 0;
    const cleanup = restoreCleanup;
    restoreCleanup = null;
    hasColorBufferFloat16 = false;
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
    for (const host of pendingPrograms) seen.add(host);
    resources.clear();
    programCache.clear();
    pendingPrograms.clear();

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
      if (host.hostKind === "program") {
        deleteProgramShaders(prevGL, host);
        if (host.prog) safeCall(() => prevGL.deleteProgram(host.prog));
      }
      host.glBuf = null;
      host.cpuData = null;
      host.fbo = null;
      host.glTex = null;
      host.glSampler = null;
      host.prog = null;
      host.uFBFlipLoc = null;
    }

    if (prevGL) {
      if (vao) safeCall(() => prevGL.deleteVertexArray(vao));
      for (const slot of scratchUBOs.values()) {
        if (slot.glBuf) safeCall(() => prevGL.deleteBuffer(slot.glBuf));
      }
    }
    vao = null;
    parallelCompileExt = null;
    resetGLStateCache();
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

  function writeSyncConfigRejection(outPtr, outCap, status, msg) {
    if (outCap < 4 || outPtr === 0 || !viewDV || !viewU8) {
      return writeSyncError(outPtr, outCap, msg);
    }
    viewDV.setUint32(outPtr, status, true);
    const bytes = utf8Encoder.encode(String(msg || ""));
    const n = Math.min(bytes.length, outCap - 4);
    if (n > 0) {
      viewU8.set(bytes.subarray(0, n), outPtr + 4);
    }
    return 4 + n;
  }

  function probeWebGL2ColorSpaces(glCtx) {
    if (typeof supportsDisplayP3 === "boolean") {
      return supportsDisplayP3 ? [COLOR_SPACE_SRGB, COLOR_SPACE_DISPLAY_P3] : [COLOR_SPACE_SRGB];
    }
    if (typeof supportsDisplayP3 === "function") {
      try {
        return supportsDisplayP3(glCtx) ? [COLOR_SPACE_SRGB, COLOR_SPACE_DISPLAY_P3] : [COLOR_SPACE_SRGB];
      } catch {
        return [COLOR_SPACE_SRGB];
      }
    }
    if (!glCtx || !("drawingBufferColorSpace" in glCtx)) {
      return [COLOR_SPACE_SRGB];
    }
    const prev = glCtx.drawingBufferColorSpace || "srgb";
    try {
      glCtx.drawingBufferColorSpace = "display-p3";
      if (glCtx.drawingBufferColorSpace === "display-p3") {
        return [COLOR_SPACE_SRGB, COLOR_SPACE_DISPLAY_P3];
      }
    } catch {
      // Unsupported drawingBufferColorSpace degrades cleanly to sRGB.
    } finally {
      try {
        if (glCtx.drawingBufferColorSpace !== prev) {
          glCtx.drawingBufferColorSpace = prev;
        }
      } catch {
        // Ignore restore errors during read-only capability probing.
      }
    }
    return [COLOR_SPACE_SRGB];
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
    surfaces.set(surfH, {
      canvasID,
      canvas,
      configured: false,
      configureEpoch: 1,
      colorSpace: "srgb",
      probedColorSpaces: probeWebGL2ColorSpaces(gl),
    });
    activeCanvasIDs.add(canvasID);
    return 0;
  }

  function handleSyncSurfaceCaps(argDV, outPtr, outCap) {
    if (argDV.byteLength < 8) throw new RangeError("SurfaceCapabilities arg too short");
    const surfH = readSafeU64FromDV(argDV, 0);
    const surf = surfaces.get(surfH);
    if (!surf) throw new Error(`unknown surface handle: ${surfH}`);
    const colorSpaces = surf.probedColorSpaces || [COLOR_SPACE_SRGB];
    const totalBytes = 16 + 4 + colorSpaces.length * 4;
    if (totalBytes > outCap) throw new RangeError("SurfaceCapabilities output buffer too small");
    viewDV.setUint32(outPtr, 1, true);
    viewDV.setUint32(outPtr + 4, FORMAT_RGBA8UNORM, true);
    viewDV.setUint32(outPtr + 8, 1, true);
    viewDV.setUint32(outPtr + 12, ALPHA_MODE_OPAQUE, true);
    viewDV.setUint32(outPtr + 16, colorSpaces.length, true);
    for (let i = 0; i < colorSpaces.length; i += 1) {
      viewDV.setUint32(outPtr + 20 + i * 4, colorSpaces[i], true);
    }
    return totalBytes;
  }

  function handleSyncConfigureSurface(argDV, outPtr, outCap) {
    if (argDV.byteLength < 36) throw new RangeError("ConfigureSurface arg too short");
    requireGL();
    const surfH = readSafeU64FromDV(argDV, 0);
    const format = argDV.getUint32(8, true);
    const alphaMode = argDV.getUint32(12, true);
    const width = argDV.getUint32(24, true);
    const height = argDV.getUint32(28, true);
    const colorSpace = argDV.getUint32(32, true);
    const surf = surfaces.get(surfH);
    if (!surf) throw new Error(`unknown surface handle: ${surfH}`);
    if (alphaMode !== 0 && alphaMode !== ALPHA_MODE_OPAQUE) {
      throw new Error(`webgl2 surface supports only opaque alpha mode, got ${alphaMode}`);
    }
    if (width === 0 || height === 0 || width > maxTexDim || height > maxTexDim) {
      throw new RangeError(`invalid surface dimensions: ${width}x${height}`);
    }
    if (!isValidSurfaceColorPair(format, colorSpace)) {
      const msg = `invalid webgl2 surface format/colorSpace pair: format=${format} colorSpace=${colorSpace}`;
      return writeSyncConfigRejection(outPtr, outCap, SYNC_CONFIG_REJECTED, msg);
    }
    if (format !== FORMAT_RGBA8UNORM) {
      const msg = format === FORMAT_RGBA16FLOAT
        ? "webgl2 surface does not support rgba16float HDR presentation"
        : `webgl2 surface supports only rgba8unorm, got format ${format}`;
      return writeSyncConfigRejection(outPtr, outCap, SYNC_CONFIG_REJECTED, msg);
    }
    const wantCS = COLOR_SPACE[colorSpace];
    const hasCSProp = "drawingBufferColorSpace" in gl;
    if (!hasCSProp && wantCS !== "srgb") {
      return writeSyncConfigRejection(outPtr, outCap, SYNC_CONFIG_REJECTED, "drawingBufferColorSpace is unavailable");
    }
    if (hasCSProp && (wantCS !== surf.colorSpace || !surf.configured)) {
      const prevCS = gl.drawingBufferColorSpace || "srgb";
      let csErr = "";
      try {
        gl.drawingBufferColorSpace = wantCS;
        if (gl.drawingBufferColorSpace !== wantCS) {
          csErr = `drawingBufferColorSpace stayed ${String(gl.drawingBufferColorSpace)} (want ${wantCS})`;
        }
      } catch (err) {
        csErr = errMessage(err);
      }
      if (csErr !== "") {
        let restoreErr = "";
        try {
          if (gl.drawingBufferColorSpace !== prevCS) {
            gl.drawingBufferColorSpace = prevCS;
          }
          if (gl.drawingBufferColorSpace !== prevCS) {
            restoreErr = `drawingBufferColorSpace restore stayed ${String(gl.drawingBufferColorSpace)} (want ${prevCS})`;
          }
        } catch (err) {
          restoreErr = errMessage(err);
        }
        if (restoreErr !== "") {
          surf.configured = false;
          return writeSyncConfigRejection(outPtr, outCap, SYNC_CONFIG_RECOVERY_FAILED, `${csErr}; restore failed: ${restoreErr}`);
        }
        return writeSyncConfigRejection(outPtr, outCap, SYNC_CONFIG_REJECTED, csErr);
      }
    }
    if (surf.canvas.width !== width || surf.canvas.height !== height) {
      surf.canvas.width = width;
      surf.canvas.height = height;
      glState.vpW = -1;
      glState.vpH = -1;
    }
    surf.colorSpace = wantCS;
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
    if (glState.hasUnflushedCommands) {
      gl.flush();
      glState.hasUnflushedCommands = false;
    }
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
    let rowLength = 0;

    if (tex.format === FORMAT_BGRA8UNORM) {
      const dst = new Uint8Array(ensureUploadScratch(tightTotal), 0, tightTotal);
      for (let row = 0; row < h; row += 1) {
        copyPixelsBGRA8Swap(data, lOff + row * effBpr, dst, row * tightRow, w);
      }
      uploadView = dst;
    } else if (tex.format === FORMAT_RGBA32FLOAT) {
      const absOff = data.byteOffset + lOff;
      if ((h === 1 || effBpr === tightRow) && (absOff & 3) === 0) {
        uploadView = new Float32Array(data.buffer, absOff, tightTotal / 4);
      } else if (effBpr % spec.bpp === 0 && effBpr / spec.bpp <= 0x7fffffff && (absOff & 3) === 0) {
        rowLength = effBpr / spec.bpp;
        uploadView = new Float32Array(data.buffer, absOff, needBytes / 4);
      } else {
        const scratch = ensureUploadScratch(tightTotal);
        const dstBytes = new Uint8Array(scratch, 0, tightTotal);
        for (let row = 0; row < h; row += 1) {
          const s = lOff + row * effBpr;
          dstBytes.set(data.subarray(s, s + tightRow), row * tightRow);
        }
        uploadView = new Float32Array(scratch, 0, tightTotal / 4);
      }
    } else if (tex.format === FORMAT_RGBA16FLOAT) {
      const absOff = data.byteOffset + lOff;
      if ((h === 1 || effBpr === tightRow) && (absOff & 1) === 0) {
        uploadView = new Uint16Array(data.buffer, absOff, tightTotal / 2);
      } else if (effBpr % spec.bpp === 0 && effBpr / spec.bpp <= 0x7fffffff && (absOff & 1) === 0) {
        rowLength = effBpr / spec.bpp;
        uploadView = new Uint16Array(data.buffer, absOff, needBytes / 2);
      } else {
        const scratch = ensureUploadScratch(tightTotal);
        const dstBytes = new Uint8Array(scratch, 0, tightTotal);
        for (let row = 0; row < h; row += 1) {
          const s = lOff + row * effBpr;
          dstBytes.set(data.subarray(s, s + tightRow), row * tightRow);
        }
        uploadView = new Uint16Array(scratch, 0, tightTotal / 2);
      }
    } else if (h === 1 || effBpr === tightRow) {
      uploadView = data.subarray(lOff, lOff + tightTotal);
    } else if (effBpr % spec.bpp === 0 && effBpr / spec.bpp <= 0x7fffffff) {
      rowLength = effBpr / spec.bpp;
      uploadView = data.subarray(lOff, lOff + needBytes);
    } else {
      const dst = new Uint8Array(ensureUploadScratch(tightTotal), 0, tightTotal);
      for (let row = 0; row < h; row += 1) {
        const s = lOff + row * effBpr;
        dst.set(data.subarray(s, s + tightRow), row * tightRow);
      }
      uploadView = dst;
    }

    const unit = glState.activeTexUnit >= 0 ? glState.activeTexUnit : 0;
    try {
      setActiveTexture(unit);
      bindTexture2D(unit, tex.glTex);
      setUnpackAlignment(1);
      setUnpackRowLength(rowLength);
      gl.texSubImage2D(gl.TEXTURE_2D, 0, ox, oy, w, h, spec.format, spec.type, uploadView);
      glState.hasUnflushedCommands = true;
    } finally {
      if (rowLength > 0 || glState.unpackRowLength !== 0) {
        safeCall(() => setUnpackRowLength(0));
      }
      safeCall(() => bindTexture2D(unit, null));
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
      try {
        setBuffer(host.glTarget, host.glBuf);
        gl.bufferSubData(host.glTarget, offset, data);
        glState.hasUnflushedCommands = true;
      } finally {
        safeCall(() => setBuffer(host.glTarget, null));
      }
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
    const { byBinding, extraByBinding } = indexEntriesByBinding(entries);
    resources.set(h, { kind: "bindGroupLayout", label, entries, byBinding, extraByBinding });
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
    const { byBinding, extraByBinding } = indexEntriesByBinding(entries);
    resources.set(h, { kind: "bindGroup", label, entries, byBinding, extraByBinding, hosts });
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
    if (format === FORMAT_RGBA16FLOAT && !hasColorBufferFloat16) {
      throw new Error("webgl2: rgba16float pipeline requires a color-buffer-float extension");
    }
    const glSrcFactor = glBlendFactor(gl, srcFactor);

    let programHost = programCache.get(key);
    if (!programHost) {
      programHost = beginProgramCompileAndLink(meta);
    }
    retainHost(programHost);
    resources.set(h, {
      kind: "renderPipeline",
      label,
      programHost,
      format,
      srcFactor,
      glSrcFactor,
      writeMask,
      arrayStride,
      attributes,
    });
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
            setBuffer(glTarget, glBuf);
            gl.bufferData(glTarget, size, gl.DYNAMIC_DRAW);
            glState.hasUnflushedCommands = true;
          } catch (err) {
            if (glBuf) safeCall(() => gl.deleteBuffer(glBuf));
            throw err;
          } finally {
            safeCall(() => setBuffer(glTarget, null));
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
        if (format === FORMAT_RGBA16FLOAT && (usage & TEXTURE_USAGE_RENDER_ATTACHMENT) !== 0 && !hasColorBufferFloat16) {
          throw new Error("webgl2: rgba16float texture requires EXT_color_buffer_float or EXT_color_buffer_half_float");
        }
        const spec = glTextureFormatSpec(gl, format);
        const unit = glState.activeTexUnit >= 0 ? glState.activeTexUnit : 0;
        let glTex = null;
        try {
          glTex = gl.createTexture();
          setActiveTexture(unit);
          bindTexture2D(unit, glTex);
          gl.texStorage2D(gl.TEXTURE_2D, 1, spec.internalFormat, width, height);
          glState.hasUnflushedCommands = true;
          gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_MIN_FILTER, gl.NEAREST);
          gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_MAG_FILTER, gl.NEAREST);
          gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_WRAP_S, gl.CLAMP_TO_EDGE);
          gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_WRAP_T, gl.CLAMP_TO_EDGE);
        } catch (err) {
          if (glTex) safeCall(() => gl.deleteTexture(glTex));
          throw err;
        } finally {
          safeCall(() => bindTexture2D(unit, null));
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
      setScissorEnabled(false);
      setColorMask(15);
      setReadFramebuffer(readFB);
      setDrawFramebuffer(drawFB);
      gl.blitFramebuffer(
        coords[0], coords[1], coords[2], coords[3],
        coords[4], coords[5], coords[6], coords[7],
        gl.COLOR_BUFFER_BIT, gl.NEAREST,
      );
      glState.hasUnflushedCommands = true;
    } finally {
      safeCall(() => setReadFramebuffer(null));
      safeCall(() => setDrawFramebuffer(null));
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
    const isRGBA16Float = srcTarget.format === FORMAT_RGBA16FLOAT;
    const scratchBytes = op.w * op.h * (isRGBA16Float ? 16 : 4);
    const scratch = ensureReadbackScratch(scratchBytes).subarray(0, scratchBytes);
    try {
      setReadFramebuffer(readFB);
      setPackAlignment(1);
      if (isRGBA16Float) {
        const floatPixels = new Float32Array(scratch.buffer, scratch.byteOffset, op.w * op.h * 4);
        gl.readPixels(op.sx, srcY, op.w, op.h, gl.RGBA, gl.FLOAT, floatPixels);
      } else {
        gl.readPixels(op.sx, srcY, op.w, op.h, gl.RGBA, gl.UNSIGNED_BYTE, scratch);
      }
    } finally {
      safeCall(() => setReadFramebuffer(null));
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
      if (isRGBA16Float) {
        const floatPixels = new Float32Array(scratch.buffer, scratch.byteOffset, op.w * op.h * 4);
        copyRGBA16FloatPixels(floatPixels, srcOff, dst.cpuData, dstOff, op.w);
      } else if (srcTarget.format === FORMAT_RGBA8UNORM) {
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
      try {
        setBuffer(dst.glTarget, dst.glBuf);
        gl.bufferSubData(dst.glTarget, op.lOff, dst.cpuData.subarray(op.lOff, op.lOff + totalBytes));
        glState.hasUnflushedCommands = true;
      } finally {
        safeCall(() => setBuffer(dst.glTarget, null));
      }
    }
  }

  function prelinkSubmitPrograms(ops, failedOut) {
    let scanPipe = null;
    for (let i = 0; i < ops.length; i += 1) {
      const op = ops[i];
      if (op.kind === "beginPass" || op.kind === "endPass") {
        scanPipe = null;
        continue;
      }
      if (op.kind === "setPipeline") {
        scanPipe = op.pipe;
        continue;
      }
      if (op.kind !== "draw" || !scanPipe || op.vertexCount === 0 || op.instanceCount === 0) {
        continue;
      }
      const ph = scanPipe.programHost;
      if (ph.linkState !== "Linking") continue;
      if (!finalizeProgram(ph, { keepProgramBound: false })) {
        failedOut.push(ph);
        continue;
      }
      if (!ensureGLAliveOrMarkLost()) {
        throw new Error("WebGL2 context lost");
      }
    }
  }

  function applyPipelineState(pipe, target) {
    const ph = pipe.programHost;
    if (!finalizeProgram(ph, { keepProgramBound: true })) {
      handleProgramFailure(ph, "draw");
      return false;
    }
    setProgram(ph.prog);
    const flipX = target.kind === "default" ? -1.0 : 1.0;
    const flipY = target.kind === "default" ? target.height : 0.0;
    if (ph.uFBFlipLoc !== null && (ph.lastFlipX !== flipX || ph.lastFlipY !== flipY)) {
      gl.uniform2f(ph.uFBFlipLoc, flipX, flipY);
      ph.lastFlipX = flipX;
      ph.lastFlipY = flipY;
    }
    setBlendSrcFactor(pipe.glSrcFactor);
    setColorMask(pipe.writeMask);
    return true;
  }

  function bindDrawResources(pipe, bindGroups, vertexBuf, firstInstance) {
    const meta = pipe.programHost.meta;
    for (const block of meta.uniformBlocks) {
      const bg = bindGroups[block.group];
      const entry = lookupBinding(bg, block.binding);
      if (!entry || entry.kind !== "buffer") {
        throw new Error(`missing uniform buffer binding (${block.group},${block.binding})`);
      }
      const host = entry.host;
      if (host.state === "Destroyed") throw new Error("uniform buffer destroyed");
      const effSize = entry.size === -1 ? host.size - entry.offset : entry.size;
      if (entry.offset < 0 || effSize < block.minByteSize || entry.offset + effSize > host.size) {
        throw new RangeError(`uniform buffer range out of bounds for ${block.blockName}`);
      }
      if (host.glTarget === gl.UNIFORM_BUFFER && (entry.offset % uboAlign) === 0) {
        setUniformBufferRange(block.bindingPoint, host.glBuf, entry.offset, effSize);
      } else {
        const scratch = ensureScratchUBO(block.bindingPoint, effSize);
        try {
          setBuffer(gl.UNIFORM_BUFFER, scratch.glBuf);
          gl.bufferSubData(gl.UNIFORM_BUFFER, 0, host.cpuData.subarray(entry.offset, entry.offset + effSize));
          glState.hasUnflushedCommands = true;
        } finally {
          safeCall(() => setBuffer(gl.UNIFORM_BUFFER, null));
        }
        setUniformBufferRange(block.bindingPoint, scratch.glBuf, 0, scratch.cap);
      }
    }

    for (const s of meta.samplers) {
      const texBG = bindGroups[s.group];
      const texEntry = lookupBinding(texBG, s.binding);
      if (!texEntry || texEntry.kind !== "texture") {
        throw new Error(`missing texture binding (${s.group},${s.binding})`);
      }
      if (texEntry.host.state === "Destroyed") throw new Error("bound texture destroyed");
      bindTexture2D(s.textureUnit, texEntry.host.glTex);
      if (s.needsSampler) {
        const sampBG = bindGroups[s.samplerGroup];
        const sampEntry = lookupBinding(sampBG, s.samplerBinding);
        if (!sampEntry || sampEntry.kind !== "sampler" || sampEntry.host.state === "Destroyed") {
          throw new Error(`missing sampler binding (${s.samplerGroup},${s.samplerBinding})`);
        }
        bindSampler(s.textureUnit, sampEntry.host.glSampler);
      } else {
        bindSampler(s.textureUnit, null);
      }
    }

    let wantMask = 0;
    if (pipe.attributes.length > 0) {
      if (!vertexBuf || vertexBuf.host.state === "Destroyed" || vertexBuf.host.glTarget !== gl.ARRAY_BUFFER) {
        throw new Error("missing or invalid vertex buffer at slot 0");
      }
      const stride = pipe.arrayStride;
      const baseOff = vertexBuf.offset + firstInstance * stride;
      setBuffer(gl.ARRAY_BUFFER, vertexBuf.host.glBuf);
      for (const attr of pipe.attributes) {
        const loc = attr.shaderLocation;
        wantMask |= 1 << loc;
        setVertexAttribPointer(loc, vertexBuf.host.glBuf, stride, baseOff + attr.offset);
        setVertexAttribDivisor1(loc);
      }
    }
    setEnabledAttribMask(wantMask);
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
    let appliedPipe = null;
    let curBindGroups = [];
    let curVB = null;
    const failedPrelinked = [];

    try {
      pollCompletedPrograms();
      // Finalize all Linking programs drawn in this batch before any draw call is queued:
      // on synchronous drivers such as ANGLE/SwiftShader, calling LINK_STATUS after an
      // unflushed draw forces an implicit pipeline drain (+35 ms per newly drawn program).
      prelinkSubmitPrograms(ops, failedPrelinked);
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
            appliedPipe = null;
            curBindGroups = [];
            curVB = null;
            setFramebuffer(fb);
            setScissorEnabled(false);
            setViewport(target.width, target.height);
            setColorMask(15);
            initStaticPassState();
            if (op.loadOp === 0) {
              setClearColor(op.cr, op.cg, op.cb, op.ca);
              gl.clear(gl.COLOR_BUFFER_BIT);
              glState.hasUnflushedCommands = true;
            }
            break;
          }
          case "setPipeline":
            if (!target) throw new Error("setPipeline outside active render pass");
            curPipe = op.pipe;
            break;
          case "setBindGroup":
            curBindGroups[op.index] = op.group;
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
            if (curPipe !== appliedPipe && !applyPipelineState(curPipe, target)) {
              appliedPipe = null;
              break;
            }
            appliedPipe = curPipe;
            bindDrawResources(curPipe, curBindGroups, curVB, op.firstInstance);
            gl.drawArraysInstanced(gl.TRIANGLES, op.firstVertex, op.vertexCount, op.instanceCount);
            glState.hasUnflushedCommands = true;
            break;
          case "endPass":
            target = null;
            curPipe = null;
            appliedPipe = null;
            curBindGroups = [];
            curVB = null;
            resetGLPassState();
            break;
          default:
            throw new Error(`unknown recorded op: ${op.kind}`);
        }
      }
      pollCompletedPrograms();
      // Keep execSubmit's unconditional flush so post-flush context loss is detected promptly.
      gl.flush();
      glState.hasUnflushedCommands = false;
      drainGLErrorsIfScoped();
      if (!ensureGLAliveOrMarkLost()) {
        throw new Error("WebGL2 context lost");
      }
    } finally {
      for (let i = 0; i < failedPrelinked.length; i += 1) {
        if (!failedPrelinked[i].uncapturedReported) {
          handleProgramFailure(failedPrelinked[i], "poll");
        }
      }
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
        pass.ownerEnc.ops.push({ kind: "setBindGroup", index, group });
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
    try {
      parallelCompileExt = gl.getExtension("KHR_parallel_shader_compile") || null;
    } catch {
      parallelCompileExt = null;
    }
    try {
      hasColorBufferFloat16 = Boolean(gl.getExtension("EXT_color_buffer_float") || gl.getExtension("EXT_color_buffer_half_float"));
    } catch {
      hasColorBufferFloat16 = false;
    }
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
        rgba16FloatSupported: hasColorBufferFloat16,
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
            code = handleSyncConfigureSurface(argDV, outPtr, outCap);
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
        glState.hasUnflushedCommands = false;
        if (!ensureGLAliveOrMarkLost()) {
          throw new Error("WebGL2 context lost");
        }
        finalizePendingPrograms("waitIdle");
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
        finalizePendingPrograms("scope");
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
      finalizePendingPrograms("scope");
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

    uploadExternalBitmap(bm, texH, srcX, srcY, flipY, colorSpace, premultiply, dstX, dstY, dstZ, w, h, depth) {
      const gen = generation;
      let errMsg = "";
      try {
        // Per the WebGL spec, UNPACK_FLIP_Y_WEBGL and UNPACK_PREMULTIPLY_ALPHA_WEBGL
        // are ignored for ImageBitmap sources, so the requested semantics cannot
        // be honored. Reject them locally instead of uploading different pixels.
        if (!COLOR_SPACE[colorSpace]) {
          errMsg = `unsupported texture color space code: ${colorSpace}`;
        } else if (Boolean(flipY)) {
          errMsg = "webgl2: external bitmap upload cannot flip Y for ImageBitmap sources";
        } else if (!premultiply) {
          errMsg = "webgl2: external bitmap upload requires premultiplied alpha";
        } else {
          requireGL();
          const tex = requireEntry(texH, "texture").host;
          drainGLErrors();
          if (!ensureGLAliveOrMarkLost()) throw new Error("WebGL2 context lost");
          errMsg = uploadExternalBitmapHost(tex, bm, srcX, srcY, dstX, dstY, dstZ, w, h, depth);
        }
      } catch (err) {
        errMsg = errMessage(err);
      } finally {
        if (!ensureGLAliveOrMarkLost()) errMsg = "WebGL2 context lost";
        flushPendingEvents(gen);
      }
      return errMsg;
    },

    dispose() {
      closeFence();
    },
  };
}
