// Worker-side WebGPU executor implementing the frozen 10-method contract
// consumed by internal/gpu/browser (ADR-084 stage 1A).
// Hosts register globalThis.__ambiCreateGPUExecutor = () => createGPUExecutor({ canvases, getWasmMemory }).

const MAX_SAFE_INT = 9007199254740991;
const MAX_SAFE_HI = 0x1fffff;
const WRITE_TEXTURE_META_SIZE = 40;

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
const TEXTURE_USAGE_COPY_DST = 0x02;
const TEXTURE_USAGE_RENDER_ATTACHMENT = 0x10;

const TEXTURE_FORMAT = {
  [FORMAT_R8UNORM]: "r8unorm",
  [FORMAT_RGBA8UNORM]: "rgba8unorm",
  [FORMAT_BGRA8UNORM]: "bgra8unorm",
  [FORMAT_RGBA32FLOAT]: "rgba32float",
  [FORMAT_RGBA16FLOAT]: "rgba16float",
};

const ALPHA_MODE_OPAQUE = 1;

const COLOR_SPACE_SRGB = 0;
const COLOR_SPACE_DISPLAY_P3 = 1;
const COLOR_SPACE_EXTENDED_LINEAR_SRGB = 2;
const SYNC_CONFIG_REJECTED = 1;
const SYNC_CONFIG_RECOVERY_FAILED = 2;

const SURFACE_COLOR_SPACE = {
  [COLOR_SPACE_SRGB]: "srgb",
  [COLOR_SPACE_DISPLAY_P3]: "display-p3",
  [COLOR_SPACE_EXTENDED_LINEAR_SRGB]: "srgb-linear",
};

const EXTERNAL_BITMAP_COLOR_SPACE = {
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

const BLEND_FACTOR = {
  0: "one",
  1: "src-alpha",
  2: "one-minus-src-alpha",
};

const BUFFER_BINDING_TYPE = {
  1: "uniform",
  2: "read-only-storage",
};

const TEXTURE_SAMPLE_TYPE = {
  1: "float",
  2: "unfilterable-float",
};

const SAMPLER_BINDING_TYPE = {
  1: "filtering",
};

const LOAD_OP = { 0: "clear" };
const STORE_OP = { 0: "store" };
const SURFACE_STATUS_OPTIMAL = 1;

const MAP_READ_FLAG = 0x0001;
const ADAPTER_TYPE_OTHER = 0;
const ADAPTER_TYPE_SOFTWARE = 4;

const utf8Decoder = new TextDecoder("utf-8");
const utf8Encoder = new TextEncoder();

function mapTextureFormat(code) {
  const fmt = TEXTURE_FORMAT[code];
  if (!fmt) {
    throw new Error(`unsupported texture format code: ${code}`);
  }
  return fmt;
}

function mapAlphaMode(code) {
  if (code === 0 || code === ALPHA_MODE_OPAQUE) {
    return "opaque";
  }
  throw new Error(`unsupported alpha mode code: ${code}`);
}

function mapBlendFactor(code) {
  const factor = BLEND_FACTOR[code];
  if (!factor) {
    throw new Error(`unsupported blend factor code: ${code}`);
  }
  return factor;
}

function buildDataLayout(offset, bytesPerRow, rowsPerImage) {
  const layout = { offset };
  if (bytesPerRow !== 0) {
    layout.bytesPerRow = bytesPerRow;
  }
  if (rowsPerImage !== 0) {
    layout.rowsPerImage = rowsPerImage;
  }
  return layout;
}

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

function createWebGPUExecutor({ canvases, getWasmMemory, supportsDisplayP3, supportsExtendedLinearSRGB }) {
  let cachedBuf = null;
  let viewU8 = null;
  let viewDV = null;

  let closed = false;
  let generation = 0;
  let callbacks = null;
  let device = null;
  let onUncaptured = null;
  let preferredFormat = "bgra8unorm";
  let supportedColorSpaces = [COLOR_SPACE_SRGB];
  let extendedLinearSRGBSupported = false;

  let jsSubmittedSeq = 0;
  let completedSeq = 0;
  let lastNotifiedSeq = 0;
  let jsBarrierSeq = 0;
  let jsBarrierDone = 0;

  const resources = new Map();
  const pendingReclaim = new Set();
  const pendingWriteRoots = new Set();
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

  function requireDevice() {
    if (closed || device === null) {
      throw new Error("gpu executor is closed or not open");
    }
    return device;
  }

  // validateExternalCopy returns a non-empty message when an external bitmap
  // copy would be rejected by WebGPU validation.
  function validateExternalCopy(tex, bm, srcX, srcY, colorSpace, premultiply, dstX, dstY, dstZ, w, h, depth) {
    if (!EXTERNAL_BITMAP_COLOR_SPACE[colorSpace]) return `unsupported texture color space code: ${colorSpace}`;
    if (!premultiply) return "external bitmap upload requires premultiplied alpha";
    // Read the native texture so canvas-owned and created textures are judged
    // by exactly what WebGPU validation will see.
    const native = tex.obj;
    const needUsage = TEXTURE_USAGE_COPY_DST | TEXTURE_USAGE_RENDER_ATTACHMENT;
    if ((native.usage & needUsage) !== needUsage) return "external bitmap destination lacks CopyDestination|RenderAttachment usage";
    if (native.format !== TEXTURE_FORMAT[FORMAT_RGBA8UNORM]) return "external bitmap destination must be rgba8unorm";
    if (depth !== 1) return `external bitmap copy depth must be 1, got ${depth}`;
    const isCount = (n) => Number.isSafeInteger(n) && n >= 0;
    if (![srcX, srcY, dstX, dstY, dstZ, w, h].every(isCount)) return "external bitmap copy coordinates must be non-negative integers";
    if (srcX + w > bm.width || srcY + h > bm.height) return "external bitmap source rectangle out of bounds";
    if (dstX + w > native.width || dstY + h > native.height || dstZ + depth > native.depthOrArrayLayers) return "external bitmap destination rectangle out of bounds";
    return "";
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

  function addRootHandle(dstSet, rootH) {
    if (dstSet.has(rootH)) return;
    const root = resources.get(rootH);
    if (!root || !root.destroyable) return;
    dstSet.add(rootH);
    root.refCount += 1;
  }

  function retainRoots(dstSet, handles) {
    for (let i = 0; i < handles.length; i += 1) {
      const h = handles[i];
      if (!h) continue;
      const entry = resources.get(h);
      if (!entry) continue;
      if (entry.destroyable) {
        addRootHandle(dstSet, h);
        continue;
      }
      if (!entry.rootDeps || entry.rootDeps.size === 0) continue;
      for (const rootH of entry.rootDeps) {
        addRootHandle(dstSet, rootH);
      }
    }
  }

  function releaseRoots(set) {
    if (!set || set.size === 0) return;
    for (const h of set) {
      const entry = resources.get(h);
      if (!entry || !entry.destroyable) continue;
      entry.refCount -= 1;
      reclaim(h);
    }
  }

  function trackQueueCompletion(gen, submitSeq, barrierSeq) {
    let promise;
    try {
      promise = Promise.resolve(device.queue.onSubmittedWorkDone());
    } catch (err) {
      if (isLive(gen)) {
        callbacks.onDeviceEvent(1, errMessage(err));
      }
      return;
    }
    promise.then(() => {
      if (!isLive(gen)) return;
      if (submitSeq > completedSeq) {
        completedSeq = submitSeq;
      }
      if (barrierSeq > jsBarrierDone) {
        jsBarrierDone = barrierSeq;
      }
      reclaimPending();
      if (completedSeq > lastNotifiedSeq) {
        lastNotifiedSeq = completedSeq;
        callbacks.onSubmitDone(completedSeq);
      }
    }, (err) => {
      if (!isLive(gen)) return;
      callbacks.onDeviceEvent(1, errMessage(err));
    }).catch((err) => {
      if (!isLive(gen)) return;
      callbacks.onDeviceEvent(1, errMessage(err));
    });
  }

  function flushWriteBarrier() {
    if (closed || device === null || pendingWriteRoots.size === 0) return;
    const gen = generation;
    device.queue.submit([]);
    const bSeq = jsBarrierSeq + 1;
    jsBarrierSeq = bSeq;
    pendingWriteRoots.clear();
    trackQueueCompletion(gen, 0, bSeq);
  }

  function reclaim(h) {
    const entry = resources.get(h);
    if (!entry || !entry.destroyable) return;
    if (entry.refCount !== 0 || entry.state !== "Live") {
      if (entry.callerReleased && entry.state !== "Destroyed") {
        pendingReclaim.add(h);
      }
      return;
    }
    if (pendingWriteRoots.has(h)) {
      flushWriteBarrier();
    }
    if (completedSeq >= entry.lastUsedSeq && jsBarrierDone >= entry.writeBarrierSeq) {
      safeCall(() => entry.obj.destroy());
      entry.state = "Destroyed";
      pendingReclaim.delete(h);
      resources.delete(h);
      return;
    }
    pendingReclaim.add(h);
  }

  function reclaimPending() {
    if (pendingReclaim.size === 0) return;
    const snapshot = Array.from(pendingReclaim);
    for (let i = 0; i < snapshot.length; i += 1) {
      reclaim(snapshot[i]);
    }
  }

  function markRootWritten(h) {
    const entry = resources.get(h);
    if (!entry || !entry.destroyable) return;
    entry.writeBarrierSeq = jsBarrierSeq + 1;
    pendingWriteRoots.add(h);
  }

  function endActivePassOnEncoder(enc) {
    if (!enc || enc.activePass === 0) return;
    const passH = enc.activePass;
    enc.activePass = 0;
    const pass = resources.get(passH);
    resources.delete(passH);
    if (pass) {
      safeCall(() => pass.obj.end());
    }
  }

  function releaseRootHandle(h, expectedKind) {
    const entry = resources.get(h);
    if (!entry) return;
    if (expectedKind && entry.kind !== expectedKind) return;
    if (entry.canvasOwned) {
      resources.delete(h);
      return;
    }
    if (!entry.destroyable) {
      if (entry.rootDeps) {
        releaseRoots(entry.rootDeps);
        entry.rootDeps.clear();
      }
      resources.delete(h);
      return;
    }
    if (entry.callerReleased) return;
    entry.callerReleased = true;
    entry.refCount -= 1;
    reclaim(h);
  }

  function closeFence() {
    closed = true;
    generation += 1;
    const dev = device;
    device = null;
    const listener = onUncaptured;
    onUncaptured = null;
    callbacks = null;

    for (const surf of surfaces.values()) {
      if (surf.configured) {
        safeCall(() => surf.ctx.unconfigure());
      }
    }
    surfaces.clear();
    activeCanvasIDs.clear();
    pendingWriteRoots.clear();
    pendingReclaim.clear();
    resources.clear();

    if (dev) {
      if (listener && typeof dev.removeEventListener === "function") {
        safeCall(() => dev.removeEventListener("uncapturederror", listener));
      }
      safeCall(() => dev.destroy());
    }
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

  async function probeCanvasConfigure(dev, cfg, checkApplied, gen) {
    if (typeof OffscreenCanvas !== "function") {
      return false;
    }
    const useScope = typeof dev.pushErrorScope === "function" && typeof dev.popErrorScope === "function";
    let scopePushed = false;
    let probeCtx = null;
    let syncOK = false;
    try {
      const probeCanvas = new OffscreenCanvas(1, 1);
      probeCtx = probeCanvas.getContext("webgpu");
      if (probeCtx && typeof probeCtx.configure === "function" && typeof probeCtx.getConfiguration === "function") {
        if (useScope) {
          dev.pushErrorScope("validation");
          scopePushed = true;
        }
        probeCtx.configure(cfg);
        syncOK = Boolean(checkApplied(probeCtx.getConfiguration()));
      }
    } catch {
      syncOK = false;
    } finally {
      if (probeCtx && typeof probeCtx.unconfigure === "function") {
        safeCall(() => probeCtx.unconfigure());
      }
    }
    let scopeErr = null;
    if (scopePushed) {
      try {
        scopeErr = await dev.popErrorScope();
      } catch (err) {
        scopeErr = err;
      }
    }
    if (!isLive(gen)) {
      return false;
    }
    return syncOK && scopeErr == null;
  }

  async function probeSupportedColorSpaces(dev, fmt, gen) {
    let p3OK = false;
    if (typeof supportsDisplayP3 === "boolean") {
      p3OK = supportsDisplayP3;
    } else if (typeof supportsDisplayP3 === "function") {
      try {
        p3OK = Boolean(await supportsDisplayP3(dev, fmt));
      } catch {
        p3OK = false;
      }
    } else {
      p3OK = await probeCanvasConfigure(
        dev,
        { device: dev, format: fmt, alphaMode: "opaque", colorSpace: "display-p3" },
        (applied) => applied && applied.colorSpace === "display-p3",
        gen,
      );
    }
    if (!isLive(gen)) {
      return [COLOR_SPACE_SRGB];
    }
    return p3OK ? [COLOR_SPACE_SRGB, COLOR_SPACE_DISPLAY_P3] : [COLOR_SPACE_SRGB];
  }

  async function probeExtendedLinearSRGB(dev, gen) {
    if (typeof supportsExtendedLinearSRGB === "boolean") {
      return supportsExtendedLinearSRGB;
    }
    if (typeof supportsExtendedLinearSRGB === "function") {
      try {
        return Boolean(await supportsExtendedLinearSRGB(dev));
      } catch {
        return false;
      }
    }
    return probeCanvasConfigure(
      dev,
      {
        device: dev,
        format: "rgba16float",
        colorSpace: "srgb-linear",
        alphaMode: "opaque",
        toneMapping: { mode: "extended" },
      },
      (applied) => (
        applied &&
        applied.format === "rgba16float" &&
        applied.colorSpace === "srgb-linear" &&
        applied.toneMapping &&
        applied.toneMapping.mode === "extended"
      ),
      gen,
    );
  }

  function lookupCanvas(canvasID) {
    if (!canvases) return null;
    if (typeof canvases.get === "function") return canvases.get(canvasID) || null;
    return canvases[canvasID] || null;
  }

  function handleSyncCreateSurface(argDV) {
    requireDevice();
    if (argDV.byteLength < 16) throw new RangeError("CreateSurface arg too short");
    const surfH = readSafeU64FromDV(argDV, 0);
    const canvasID = readSafeU64FromDV(argDV, 8);
    if (canvasID < 1 || canvasID > MAX_SAFE_INT) {
      throw new RangeError(`invalid canvasID: ${canvasID}`);
    }
    if (activeCanvasIDs.has(canvasID)) {
      throw new Error(`canvasID ${canvasID} already has an active surface`);
    }
    const canvas = lookupCanvas(canvasID);
    if (!canvas) {
      throw new Error(`canvasID ${canvasID} not found`);
    }
    const ctx = canvas.getContext("webgpu");
    if (!ctx) {
      throw new Error(`webgpu context unavailable for canvasID ${canvasID}`);
    }
    surfaces.set(surfH, {
      canvasID,
      canvas,
      ctx,
      configured: false,
      lastValidConfig: null,
    });
    activeCanvasIDs.add(canvasID);
    return 0;
  }

  function handleSyncSurfaceCaps(argDV, outPtr, outCap) {
    if (argDV.byteLength < 8) throw new RangeError("SurfaceCapabilities arg too short");
    const surfH = readSafeU64FromDV(argDV, 0);
    if (!surfaces.has(surfH)) {
      throw new Error(`unknown surface handle: ${surfH}`);
    }
    let fmts;
    if (preferredFormat === "bgra8unorm") {
      fmts = [FORMAT_BGRA8UNORM];
    } else if (preferredFormat === "rgba8unorm") {
      fmts = [FORMAT_RGBA8UNORM];
    } else {
      fmts = [FORMAT_BGRA8UNORM, FORMAT_RGBA8UNORM];
    }
    if (extendedLinearSRGBSupported) {
      fmts.push(FORMAT_RGBA16FLOAT);
    }
    const alphas = [ALPHA_MODE_OPAQUE];
    const colorSpaces = extendedLinearSRGBSupported
      ? [...supportedColorSpaces, COLOR_SPACE_EXTENDED_LINEAR_SRGB]
      : supportedColorSpaces;
    const totalBytes = 4 + fmts.length * 4 + 4 + alphas.length * 4 + 4 + colorSpaces.length * 4;
    if (totalBytes > outCap) {
      throw new RangeError("SurfaceCapabilities output buffer too small");
    }
    let pos = outPtr;
    viewDV.setUint32(pos, fmts.length, true);
    pos += 4;
    for (let i = 0; i < fmts.length; i += 1) {
      viewDV.setUint32(pos, fmts[i], true);
      pos += 4;
    }
    viewDV.setUint32(pos, alphas.length, true);
    pos += 4;
    for (let i = 0; i < alphas.length; i += 1) {
      viewDV.setUint32(pos, alphas[i], true);
      pos += 4;
    }
    viewDV.setUint32(pos, colorSpaces.length, true);
    pos += 4;
    for (let i = 0; i < colorSpaces.length; i += 1) {
      viewDV.setUint32(pos, colorSpaces[i], true);
      pos += 4;
    }
    return totalBytes;
  }

  function rejectSurfaceConfig(surf, outPtr, outCap, msg) {
    const status = surf.lastValidConfig !== null && !surf.configured
      ? SYNC_CONFIG_RECOVERY_FAILED
      : SYNC_CONFIG_REJECTED;
    return writeSyncConfigRejection(outPtr, outCap, status, msg);
  }

  function verifyConfiguredSurface(ctx, wantFmt, wantCS, wantToneMode) {
    if (typeof ctx.getConfiguration !== "function") {
      return wantCS === "srgb" && wantToneMode === "standard"
        ? ""
        : "WebGPU getConfiguration unavailable to verify surface configuration";
    }
    const applied = ctx.getConfiguration();
    if (!applied) {
      return "getConfiguration returned null after configure";
    }
    if (wantFmt === "rgba16float") {
      if (applied.format !== wantFmt) {
        return `applied format ${String(applied.format)} != ${wantFmt}`;
      }
    } else if (applied.format !== undefined && applied.format !== wantFmt) {
      return `applied format ${String(applied.format)} != ${wantFmt}`;
    }
    if (wantCS !== "srgb") {
      if (applied.colorSpace !== wantCS) {
        return `applied colorSpace ${String(applied.colorSpace)} != ${wantCS}`;
      }
    } else if (applied.colorSpace !== undefined && applied.colorSpace !== "srgb") {
      return `applied colorSpace ${String(applied.colorSpace)} != srgb`;
    }
    const appliedToneMode = applied.toneMapping ? applied.toneMapping.mode : undefined;
    if (wantToneMode !== "standard") {
      if (appliedToneMode !== wantToneMode) {
        return `applied toneMapping.mode ${String(appliedToneMode)} != ${wantToneMode}`;
      }
    } else if (appliedToneMode !== undefined && appliedToneMode !== "standard") {
      return `applied toneMapping.mode ${String(appliedToneMode)} != standard`;
    }
    return "";
  }

  function handleSyncConfigureSurface(argDV, outPtr, outCap) {
    if (argDV.byteLength < 36) throw new RangeError("ConfigureSurface arg too short");
    const dev = requireDevice();
    const surfH = readSafeU64FromDV(argDV, 0);
    const format = argDV.getUint32(8, true);
    const alphaMode = argDV.getUint32(12, true);
    const usage = readSafeU64FromDV(argDV, 16);
    const width = argDV.getUint32(24, true);
    const height = argDV.getUint32(28, true);
    const colorSpace = argDV.getUint32(32, true);
    const surf = surfaces.get(surfH);
    if (!surf) {
      throw new Error(`unknown surface handle: ${surfH}`);
    }
    const alphaStr = mapAlphaMode(alphaMode);
    const wantCS = SURFACE_COLOR_SPACE[colorSpace];
    if (!wantCS || !isValidSurfaceColorPair(format, colorSpace)) {
      const msg = `unsupported surface format/colorSpace pair: format=${format} colorSpace=${colorSpace}`;
      return rejectSurfaceConfig(surf, outPtr, outCap, msg);
    }
    const capSupported = colorSpace === COLOR_SPACE_EXTENDED_LINEAR_SRGB
      ? extendedLinearSRGBSupported
      : supportedColorSpaces.includes(colorSpace);
    if (!capSupported) {
      const msg = `surface color space ${wantCS} is unsupported on this browser`;
      return rejectSurfaceConfig(surf, outPtr, outCap, msg);
    }
    const fmtStr = mapTextureFormat(format);
    const wantToneMode = colorSpace === COLOR_SPACE_EXTENDED_LINEAR_SRGB ? "extended" : "standard";
    const newCfg = {
      device: dev,
      format: fmtStr,
      usage,
      alphaMode: alphaStr,
      colorSpace: wantCS,
      toneMapping: { mode: wantToneMode },
    };

    const prevW = surf.canvas.width;
    const prevH = surf.canvas.height;
    const sizeChanged = prevW !== width || prevH !== height;
    if (sizeChanged) {
      surf.canvas.width = width;
      surf.canvas.height = height;
    }

    let applyErr = "";
    try {
      surf.ctx.configure(newCfg);
      applyErr = verifyConfiguredSurface(surf.ctx, fmtStr, wantCS, wantToneMode);
    } catch (err) {
      applyErr = errMessage(err);
    }
    if (applyErr === "") {
      surf.lastValidConfig = { ...newCfg, toneMapping: { ...newCfg.toneMapping } };
      surf.configured = true;
      return 0;
    }
    if (sizeChanged && (surf.canvas.width !== prevW || surf.canvas.height !== prevH)) {
      surf.canvas.width = prevW;
      surf.canvas.height = prevH;
    }
    if (surf.lastValidConfig === null) {
      surf.configured = false;
      if (wantCS !== "srgb") {
        return writeSyncConfigRejection(outPtr, outCap, SYNC_CONFIG_REJECTED, applyErr);
      }
      throw new Error(applyErr);
    }
    try {
      surf.ctx.configure(surf.lastValidConfig);
      const restoreErr = verifyConfiguredSurface(
        surf.ctx,
        surf.lastValidConfig.format,
        surf.lastValidConfig.colorSpace,
        surf.lastValidConfig.toneMapping.mode,
      );
      if (restoreErr !== "") {
        throw new Error(restoreErr);
      }
      surf.configured = true;
      return writeSyncConfigRejection(outPtr, outCap, SYNC_CONFIG_REJECTED, applyErr);
    } catch (restoreErr) {
      surf.configured = false;
      return writeSyncConfigRejection(
        outPtr,
        outCap,
        SYNC_CONFIG_RECOVERY_FAILED,
        `${applyErr}; restore failed: ${errMessage(restoreErr)}`,
      );
    }
  }

  function handleSyncUnconfigureSurface(argDV) {
    if (argDV.byteLength < 8) throw new RangeError("UnconfigureSurface arg too short");
    const surfH = readSafeU64FromDV(argDV, 0);
    const surf = surfaces.get(surfH);
    if (!surf) return 0;
    if (surf.configured) {
      safeCall(() => surf.ctx.unconfigure());
    }
    surf.configured = false;
    surf.lastValidConfig = null;
    return 0;
  }

  function handleSyncCurrentTexture(argDV, outPtr, outCap) {
    if (argDV.byteLength < 16) throw new RangeError("CurrentTexture arg too short");
    requireDevice();
    const surfH = readSafeU64FromDV(argDV, 0);
    const texH = readSafeU64FromDV(argDV, 8);
    const surf = surfaces.get(surfH);
    if (!surf || !surf.configured) {
      throw new Error("surface is not configured");
    }
    if (outCap < 4) {
      throw new RangeError("CurrentTexture output buffer too small");
    }
    const tex = surf.ctx.getCurrentTexture();
    resources.set(texH, { obj: tex, kind: "texture", destroyable: false, canvasOwned: true });
    viewDV.setUint32(outPtr, SURFACE_STATUS_OPTIMAL, true);
    return 4;
  }

  function handleSyncPresent(argDV, outPtr, outCap) {
    if (argDV.byteLength < 8) throw new RangeError("Present arg too short");
    requireDevice();
    const surfH = readSafeU64FromDV(argDV, 0);
    const surf = surfaces.get(surfH);
    if (!surf || !surf.configured) {
      throw new Error("surface is not configured");
    }
    if (outCap < 4) {
      throw new RangeError("Present output buffer too small");
    }
    viewDV.setUint32(outPtr, SURFACE_STATUS_OPTIMAL, true);
    return 4;
  }

  function handleSyncReleaseSurface(argDV) {
    if (argDV.byteLength < 8) throw new RangeError("ReleaseSurface arg too short");
    const surfH = readSafeU64FromDV(argDV, 0);
    const surf = surfaces.get(surfH);
    if (!surf) return 0;
    if (surf.configured) {
      safeCall(() => surf.ctx.unconfigure());
      surf.configured = false;
    }
    surf.lastValidConfig = null;
    surfaces.delete(surfH);
    activeCanvasIDs.delete(surf.canvasID);
    return 0;
  }

  function readSafeU64FromDV(dv, off) {
    const lo = dv.getUint32(off, true);
    const hi = dv.getUint32(off + 4, true);
    if (hi > MAX_SAFE_HI) {
      throw new RangeError(`u64 exceeds JS safe integer: hi=${hi} lo=${lo}`);
    }
    return hi * 0x100000000 + lo;
  }

  function execCreateBindGroupLayout(r, dev) {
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
      const desc = { binding, visibility };
      if (bufType !== 0) {
        const type = BUFFER_BINDING_TYPE[bufType];
        if (!type) throw new Error(`unsupported buffer binding type: ${bufType}`);
        desc.buffer = { type };
      }
      if (texType !== 0) {
        const sampleType = TEXTURE_SAMPLE_TYPE[texType];
        if (!sampleType) throw new Error(`unsupported texture sample type: ${texType}`);
        desc.texture = { sampleType };
      }
      if (sampType !== 0) {
        const type = SAMPLER_BINDING_TYPE[sampType];
        if (!type) throw new Error(`unsupported sampler binding type: ${sampType}`);
        desc.sampler = { type };
      }
      entries.push(desc);
    }
    const obj = dev.createBindGroupLayout({ label, entries });
    resources.set(h, { obj, kind: "bindGroupLayout", destroyable: false });
  }

  function execCreatePipelineLayout(r, dev) {
    const h = r.u64();
    const count = r.u32();
    const label = r.str();
    const bindGroupLayouts = [];
    for (let i = 0; i < count; i += 1) {
      bindGroupLayouts.push(requireEntry(r.u64(), "bindGroupLayout").obj);
    }
    const obj = dev.createPipelineLayout({ label, bindGroupLayouts });
    resources.set(h, { obj, kind: "pipelineLayout", destroyable: false });
  }

  function execCreateBindGroup(r, dev) {
    const h = r.u64();
    const layoutH = r.u64();
    const count = r.u32();
    const label = r.str();
    const layout = requireEntry(layoutH, "bindGroupLayout").obj;
    const entries = [];
    const deps = new Set();
    const depHandles = [];
    for (let i = 0; i < count; i += 1) {
      const binding = r.u32();
      const bufH = r.u64();
      const offset = r.u64();
      const size = r.u64OrWholeSize();
      const viewH = r.u64();
      const sampH = r.u64();
      let resource;
      if (bufH !== 0) {
        const res = { buffer: requireEntry(bufH, "buffer").obj, offset };
        if (size !== -1) res.size = size;
        resource = res;
        depHandles.push(bufH);
      } else if (viewH !== 0) {
        resource = requireEntry(viewH, "textureView").obj;
        depHandles.push(viewH);
      } else {
        resource = requireEntry(sampH, "sampler").obj;
      }
      entries.push({ binding, resource });
    }
    const obj = dev.createBindGroup({ label, layout, entries });
    retainRoots(deps, depHandles);
    resources.set(h, { obj, kind: "bindGroup", destroyable: false, rootDeps: deps });
  }

  function execCreateRenderPipeline(r, dev) {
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
      const offset = r.u64();
      const shaderLocation = r.u32();
      attributes.push({ format: "float32x4", offset, shaderLocation });
    }
    const vertex = {
      module: requireEntry(moduleH, "shaderModule").obj,
      entryPoint: vertexEntry,
    };
    if (arrayStride !== 0 || attributes.length > 0) {
      vertex.buffers = [{ arrayStride, stepMode: "instance", attributes }];
    }
    const obj = dev.createRenderPipeline({
      label,
      layout: layoutH === 0 ? "auto" : requireEntry(layoutH, "pipelineLayout").obj,
      vertex,
      fragment: {
        module: requireEntry(moduleH, "shaderModule").obj,
        entryPoint: fragmentEntry,
        targets: [{
          format: mapTextureFormat(format),
          writeMask,
          blend: {
            color: { srcFactor: mapBlendFactor(srcFactor), dstFactor: "one-minus-src-alpha", operation: "add" },
            alpha: { srcFactor: "one", dstFactor: "one-minus-src-alpha", operation: "add" },
          },
        }],
      },
      primitive: { topology: "triangle-list" },
    });
    resources.set(h, { obj, kind: "renderPipeline", destroyable: false });
  }

  function execCreateOp(op, r, dev) {
    switch (op) {
      case OP_CREATE_BUFFER: {
        const h = r.u64();
        const size = r.u64();
        const usage = r.u64();
        const label = r.str();
        const obj = dev.createBuffer({ label, size, usage });
        resources.set(h, {
          obj, kind: "buffer", destroyable: true, canvasOwned: false,
          refCount: 1, callerReleased: false, state: "Live",
          lastUsedSeq: 0, writeBarrierSeq: 0,
        });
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
        const obj = dev.createTexture({
          label,
          format: mapTextureFormat(format),
          usage,
          size: { width, height, depthOrArrayLayers: depth },
        });
        resources.set(h, {
          obj, kind: "texture", destroyable: true, canvasOwned: false,
          refCount: 1, callerReleased: false, state: "Live",
          lastUsedSeq: 0, writeBarrierSeq: 0,
        });
        return true;
      }
      case OP_CREATE_TEXTURE_VIEW: {
        const h = r.u64();
        const texH = r.u64();
        const tex = requireEntry(texH, "texture");
        const obj = tex.obj.createView();
        const deps = new Set();
        retainRoots(deps, [texH]);
        resources.set(h, { obj, kind: "textureView", destroyable: false, rootDeps: deps });
        return true;
      }
      case OP_CREATE_SAMPLER: {
        const h = r.u64();
        const nearest = r.u8Val() !== 0;
        const label = r.str();
        const filter = nearest ? "nearest" : "linear";
        const obj = dev.createSampler({
          label,
          magFilter: filter,
          minFilter: filter,
          mipmapFilter: "nearest",
          addressModeU: "clamp-to-edge",
          addressModeV: "clamp-to-edge",
        });
        resources.set(h, { obj, kind: "sampler", destroyable: false });
        return true;
      }
      case OP_CREATE_SHADER_MODULE: {
        const h = r.u64();
        const label = r.str();
        const code = r.str();
        const obj = dev.createShaderModule({ label, code });
        resources.set(h, { obj, kind: "shaderModule", destroyable: false });
        return true;
      }
      case OP_CREATE_BIND_GROUP_LAYOUT:
        execCreateBindGroupLayout(r, dev);
        return true;
      case OP_CREATE_PIPELINE_LAYOUT:
        execCreatePipelineLayout(r, dev);
        return true;
      case OP_CREATE_BIND_GROUP:
        execCreateBindGroup(r, dev);
        return true;
      case OP_CREATE_RENDER_PIPELINE:
        execCreateRenderPipeline(r, dev);
        return true;
      case OP_CREATE_COMMAND_ENCODER: {
        const h = r.u64();
        const obj = dev.createCommandEncoder();
        resources.set(h, { obj, kind: "commandEncoder", destroyable: false, rootDeps: new Set(), activePass: 0 });
        return true;
      }
      default:
        return false;
    }
  }

  function execReleaseOp(op, r) {
    switch (op) {
      case OP_RELEASE_BUFFER:
        releaseRootHandle(r.u64(), "buffer");
        return true;
      case OP_RELEASE_TEXTURE:
        releaseRootHandle(r.u64(), "texture");
        return true;
      case OP_RELEASE_TEXTURE_VIEW:
        releaseRootHandle(r.u64(), "textureView");
        return true;
      case OP_RELEASE_SAMPLER:
        resources.delete(r.u64());
        return true;
      case OP_RELEASE_SHADER_MODULE:
        resources.delete(r.u64());
        return true;
      case OP_RELEASE_BIND_GROUP_LAYOUT:
        resources.delete(r.u64());
        return true;
      case OP_RELEASE_PIPELINE_LAYOUT:
        resources.delete(r.u64());
        return true;
      case OP_RELEASE_BIND_GROUP:
        releaseRootHandle(r.u64(), "bindGroup");
        return true;
      case OP_RELEASE_RENDER_PIPELINE:
        resources.delete(r.u64());
        return true;
      case OP_RELEASE_COMMAND_ENCODER: {
        const h = r.u64();
        const enc = resources.get(h);
        if (!enc) return true;
        endActivePassOnEncoder(enc);
        releaseRoots(enc.rootDeps);
        enc.rootDeps.clear();
        resources.delete(h);
        return true;
      }
      case OP_RELEASE_COMMAND_BUFFER:
        releaseRootHandle(r.u64(), "commandBuffer");
        return true;
      default:
        return false;
    }
  }

  function execQueueOrPassOp(op, r, dev, stagingPtr, stagingLen) {
    switch (op) {
      case OP_WRITE_BUFFER: {
        const bufH = r.u64();
        const offset = r.u64();
        const sOff = r.u32();
        const dLen = r.u32();
        if (sOff + dLen > stagingLen) throw new RangeError("staging slice out of range");
        const buf = requireEntry(bufH, "buffer");
        const data = dLen === 0 ? new Uint8Array(0) : viewU8.subarray(stagingPtr + sOff, stagingPtr + sOff + dLen);
        dev.queue.writeBuffer(buf.obj, offset, data);
        markRootWritten(bufH);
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
        if (sOff + dLen > stagingLen) throw new RangeError("staging slice out of range");
        const tex = requireEntry(texH, "texture");
        const data = dLen === 0 ? new Uint8Array(0) : viewU8.subarray(stagingPtr + sOff, stagingPtr + sOff + dLen);
        dev.queue.writeTexture(
          { texture: tex.obj, origin: { x: ox, y: oy, z: oz } },
          data,
          buildDataLayout(lOff, bpr, rpi),
          { width: w, height: h, depthOrArrayLayers: d },
        );
        markRootWritten(texH);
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
        const src = requireEntry(srcH, "texture");
        const dst = requireEntry(dstH, "texture");
        retainRoots(enc.rootDeps, [srcH, dstH]);
        enc.obj.copyTextureToTexture(
          { texture: src.obj, origin: { x: sx, y: sy, z: sz } },
          { texture: dst.obj, origin: { x: dx, y: dy, z: dz } },
          { width: w, height: h, depthOrArrayLayers: d },
        );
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
        const enc = requireEntry(encH, "commandEncoder");
        const src = requireEntry(srcH, "texture");
        const dst = requireEntry(dstH, "buffer");
        retainRoots(enc.rootDeps, [srcH, dstH]);
        enc.obj.copyTextureToBuffer(
          { texture: src.obj, origin: { x: sx, y: sy, z: sz } },
          { buffer: dst.obj, ...buildDataLayout(lOff, bpr, rpi) },
          { width: w, height: h, depthOrArrayLayers: d },
        );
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
        const label = r.str();
        const enc = requireEntry(encH, "commandEncoder");
        const view = requireEntry(viewH, "textureView");
        retainRoots(enc.rootDeps, [viewH]);
        const loadOpName = LOAD_OP[loadOp];
        if (!loadOpName) throw new Error(`unsupported loadOp code: ${loadOp}`);
        const storeOpName = STORE_OP[storeOp];
        if (!storeOpName) throw new Error(`unsupported storeOp code: ${storeOp}`);
        const pass = enc.obj.beginRenderPass({
          label,
          colorAttachments: [{
            view: view.obj,
            loadOp: loadOpName,
            storeOp: storeOpName,
            clearValue: { r: cr, g: cg, b: cb, a: ca },
          }],
        });
        enc.activePass = passH;
        resources.set(passH, { obj: pass, kind: "renderPass", destroyable: false, ownerEnc: encH });
        return true;
      }
      case OP_SET_PIPELINE: {
        const pass = requireEntry(r.u64(), "renderPass");
        const pipe = requireEntry(r.u64(), "renderPipeline");
        pass.obj.setPipeline(pipe.obj);
        return true;
      }
      case OP_SET_BIND_GROUP: {
        const pass = requireEntry(r.u64(), "renderPass");
        const index = r.u32();
        const groupH = r.u64();
        const group = requireEntry(groupH, "bindGroup");
        const enc = resources.get(pass.ownerEnc);
        if (enc) retainRoots(enc.rootDeps, [groupH]);
        pass.obj.setBindGroup(index, group.obj);
        return true;
      }
      case OP_SET_VERTEX_BUFFER: {
        const pass = requireEntry(r.u64(), "renderPass");
        const slot = r.u32();
        const bufH = r.u64();
        const offset = r.u64();
        const size = r.u64OrWholeSize();
        const buf = requireEntry(bufH, "buffer");
        const enc = resources.get(pass.ownerEnc);
        if (enc) retainRoots(enc.rootDeps, [bufH]);
        if (size === -1) {
          pass.obj.setVertexBuffer(slot, buf.obj, offset);
        } else {
          pass.obj.setVertexBuffer(slot, buf.obj, offset, size);
        }
        return true;
      }
      case OP_SET_SCISSOR_RECT: {
        const pass = requireEntry(r.u64(), "renderPass");
        const x = r.u32();
        const y = r.u32();
        const w = r.u32();
        const h = r.u32();
        pass.obj.setScissorRect(x, y, w, h);
        return true;
      }
      case OP_DRAW: {
        const pass = requireEntry(r.u64(), "renderPass");
        const vc = r.u32();
        const ic = r.u32();
        const fv = r.u32();
        const fi = r.u32();
        pass.obj.draw(vc, ic, fv, fi);
        return true;
      }
      case OP_END_RENDER_PASS: {
        const passH = r.u64();
        const pass = resources.get(passH);
        if (!pass) return true;
        const enc = resources.get(pass.ownerEnc);
        try {
          pass.obj.end();
        } finally {
          if (enc && enc.activePass === passH) enc.activePass = 0;
          resources.delete(passH);
        }
        return true;
      }
      case OP_FINISH: {
        const cmdH = r.u64();
        const encH = r.u64();
        const enc = requireEntry(encH, "commandEncoder");
        endActivePassOnEncoder(enc);
        const obj = enc.obj.finish();
        const deps = enc.rootDeps;
        enc.rootDeps = new Set();
        resources.set(cmdH, { obj, kind: "commandBuffer", destroyable: false, rootDeps: deps });
        return true;
      }
      case OP_SUBMIT: {
        const cmdH = r.u64();
        const seq = r.u64();
        const cmd = requireEntry(cmdH, "commandBuffer");
        const gen = generation;
        dev.queue.submit([cmd.obj]);
        if (seq > jsSubmittedSeq) jsSubmittedSeq = seq;
        for (const rootH of cmd.rootDeps) {
          const root = resources.get(rootH);
          if (root && root.destroyable && seq > root.lastUsedSeq) {
            root.lastUsedSeq = seq;
          }
        }
        let bSeq = 0;
        if (pendingWriteRoots.size > 0) {
          bSeq = jsBarrierSeq + 1;
          jsBarrierSeq = bSeq;
          pendingWriteRoots.clear();
        }
        releaseRoots(cmd.rootDeps);
        cmd.rootDeps.clear();
        trackQueueCompletion(gen, seq, bSeq);
        return true;
      }
      case OP_FLUSH_WRITES:
        flushWriteBarrier();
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
    const gen = generation;
    let settled = false;
    const settle = (ok, payload) => {
      if (settled || !isLive(gen)) return;
      settled = true;
      cb.onAsyncResult(reqID, ok, payload);
    };
    const gpu = typeof navigator !== "undefined" ? navigator.gpu : null;
    if (!gpu || typeof gpu.requestAdapter !== "function") {
      settle(false, { stage: "adapter", noAdapter: true, message: "WebGPU is unavailable" });
      return;
    }
    Promise.resolve().then(async () => {
      let adapter;
      try {
        adapter = await gpu.requestAdapter();
      } catch (err) {
        settle(false, { stage: "adapter", noAdapter: false, message: errMessage(err) });
        return;
      }
      if (!isLive(gen)) return;
      if (!adapter) {
        settle(false, { stage: "adapter", noAdapter: true, message: "no usable GPU adapter" });
        return;
      }
      let dev;
      try {
        dev = await adapter.requestDevice();
      } catch (err) {
        settle(false, { stage: "device", noAdapter: false, message: errMessage(err) });
        return;
      }
      if (!isLive(gen)) {
        safeCall(() => dev.destroy());
        return;
      }
      device = dev;
      onUncaptured = (ev) => {
        if (!isLive(gen)) return;
        const msg = ev && ev.error ? errMessage(ev.error) : "uncaptured GPU error";
        callbacks.onDeviceEvent(1, msg);
      };
      if (typeof dev.addEventListener === "function") {
        dev.addEventListener("uncapturederror", onUncaptured);
      }
      if (dev.lost) {
        Promise.resolve(dev.lost).then((info) => {
          if (!isLive(gen)) return;
          callbacks.onDeviceEvent(2, info && info.message ? String(info.message) : "device lost");
        }, (err) => {
          if (!isLive(gen)) return;
          callbacks.onDeviceEvent(2, errMessage(err));
        }).catch((err) => {
          if (!isLive(gen)) return;
          callbacks.onDeviceEvent(2, errMessage(err));
        });
      }
      if (typeof gpu.getPreferredCanvasFormat === "function") {
        safeCall(() => { preferredFormat = gpu.getPreferredCanvasFormat() || "bgra8unorm"; });
      }
      const probedColorSpaces = await probeSupportedColorSpaces(dev, preferredFormat, gen);
      if (!isLive(gen)) return;
      const probedExtended = await probeExtendedLinearSRGB(dev, gen);
      if (!isLive(gen)) return;
      supportedColorSpaces = probedColorSpaces;
      extendedLinearSRGBSupported = probedExtended;
      let info = adapter.info || null;
      if (!info && typeof adapter.requestAdapterInfo === "function") {
        try {
          info = await adapter.requestAdapterInfo();
        } catch {
          info = null;
        }
        if (!isLive(gen)) return;
      }
      const isFallback = Boolean(adapter.isFallbackAdapter || (info && info.isFallbackAdapter));
      const maxDim = dev.limits && dev.limits.maxTextureDimension2D ? dev.limits.maxTextureDimension2D : 8192;
      settle(true, {
        name: info && info.device ? String(info.device) : "",
        driver: info && info.architecture ? String(info.architecture) : "",
        description: info && info.description ? String(info.description) : "",
        vendorID: 0,
        deviceID: 0,
        maxTextureDimension2D: maxDim,
        adapterType: isFallback ? ADAPTER_TYPE_SOFTWARE : ADAPTER_TYPE_OTHER,
        software: isFallback,
        preferredFormat,
        rgba16FloatSupported: true,
      });
    }).catch((err) => {
      settle(false, { stage: "device", noAdapter: false, message: errMessage(err) });
    });
  }

  return {
    open(reqID, cb) {
      try {
        execOpen(reqID, cb);
      } catch (err) {
        safeCall(() => cb.onAsyncResult(reqID, false, { stage: "device", noAdapter: false, message: errMessage(err) }));
      }
    },

    cancelOpen() {
      closeFence();
    },

    flush(cmdPtr, cmdLen, stagingPtr, stagingLen) {
      try {
        const dev = requireDevice();
        if (cmdLen === 0) return "";
        refreshMemory();
        if (!viewDV || !viewU8) return "wasm memory unavailable";
        const reader = new CmdReader(viewDV, viewU8, cmdPtr, cmdPtr + cmdLen);
        while (reader.pos < reader.end) {
          const op = reader.u8Val();
          if (execCreateOp(op, reader, dev)) continue;
          if (execReleaseOp(op, reader)) continue;
          if (execQueueOrPassOp(op, reader, dev, stagingPtr, stagingLen)) continue;
          throw new Error(`unknown command opcode: ${op}`);
        }
        return "";
      } catch (err) {
        return errMessage(err);
      }
    },

    writeDirect(kind, handle, offsetOrMip, dataPtr, dataLen, metaPtr, metaLen) {
      try {
        const dev = requireDevice();
        refreshMemory();
        if (!viewU8 || !viewDV) return "wasm memory unavailable";
        const data = dataLen === 0 ? new Uint8Array(0) : viewU8.subarray(dataPtr, dataPtr + dataLen);
        if (kind === 0) {
          if (offsetOrMip < 0 || offsetOrMip > MAX_SAFE_INT) {
            return `offset exceeds JS safe integer: ${offsetOrMip}`;
          }
          const buf = requireEntry(handle, "buffer");
          dev.queue.writeBuffer(buf.obj, offsetOrMip, data);
          markRootWritten(handle);
          return "";
        }
        if (kind === 1) {
          if (metaLen !== WRITE_TEXTURE_META_SIZE) {
            return `invalid writeDirect texture metadata length: ${metaLen}`;
          }
          const tex = requireEntry(handle, "texture");
          const ox = viewDV.getUint32(metaPtr, true);
          const oy = viewDV.getUint32(metaPtr + 4, true);
          const oz = viewDV.getUint32(metaPtr + 8, true);
          const bpr = viewDV.getUint32(metaPtr + 12, true);
          const rpi = viewDV.getUint32(metaPtr + 16, true);
          const w = viewDV.getUint32(metaPtr + 20, true);
          const h = viewDV.getUint32(metaPtr + 24, true);
          const d = viewDV.getUint32(metaPtr + 28, true);
          const lOff = readSafeU64FromDV(viewDV, metaPtr + 32);
          dev.queue.writeTexture(
            { texture: tex.obj, origin: { x: ox, y: oy, z: oz } },
            data,
            buildDataLayout(lOff, bpr, rpi),
            { width: w, height: h, depthOrArrayLayers: d },
          );
          markRootWritten(handle);
          return "";
        }
        return `unknown writeDirect kind: ${kind}`;
      } catch (err) {
        return errMessage(err);
      }
    },

    syncCall(op, argPtr, argLen, outPtr, outCap) {
      try {
        refreshMemory();
        if (!viewDV || !viewU8) return -1;
        const argDV = argLen === 0 ? new DataView(cachedBuf, 0, 0) : new DataView(cachedBuf, argPtr, argLen);
        switch (op) {
          case SYNC_CREATE_SURFACE:
            return handleSyncCreateSurface(argDV);
          case SYNC_SURFACE_CAPABILITIES:
            return handleSyncSurfaceCaps(argDV, outPtr, outCap);
          case SYNC_CONFIGURE_SURFACE:
            return handleSyncConfigureSurface(argDV, outPtr, outCap);
          case SYNC_UNCONFIGURE_SURFACE:
            return handleSyncUnconfigureSurface(argDV);
          case SYNC_CURRENT_TEXTURE:
            return handleSyncCurrentTexture(argDV, outPtr, outCap);
          case SYNC_PRESENT:
            return handleSyncPresent(argDV, outPtr, outCap);
          case SYNC_RELEASE_SURFACE:
            return handleSyncReleaseSurface(argDV);
          default:
            return writeSyncError(outPtr, outCap, `unknown syncCall op: ${op}`);
        }
      } catch (err) {
        return writeSyncError(outPtr, outCap, errMessage(err));
      }
    },

    mapRead(reqID, bufHandle, offset, size) {
      const gen = generation;
      let settled = false;
      const settle = (copy, err) => {
        if (settled || !isLive(gen)) return;
        settled = true;
        callbacks.onMapDone(reqID, copy, err ? errMessage(err) : "");
      };
      try {
        requireDevice();
        const entry = requireEntry(bufHandle, "buffer");
        if (!entry.destroyable || entry.callerReleased || entry.state !== "Live") {
          settle(null, new Error(`buffer ${bufHandle} is not readable`));
          return;
        }
        const bufSize = entry.obj.size;
        if (offset < 0 || offset > MAX_SAFE_INT || offset > bufSize) {
          settle(null, new RangeError(`mapRead offset out of range: ${offset}`));
          return;
        }
        const effSize = size === -1 ? bufSize - offset : size;
        if (effSize < 0 || effSize > MAX_SAFE_INT || offset + effSize > bufSize) {
          settle(null, new RangeError(`mapRead size out of range: ${effSize}`));
          return;
        }
        if (entry.writeBarrierSeq > jsBarrierDone) {
          flushWriteBarrier();
        }
        entry.state = "Mapping";
        Promise.resolve(entry.obj.mapAsync(MAP_READ_FLAG, offset, effSize)).then(() => {
          let copy = null;
          let mapErr = null;
          try {
            if (isLive(gen)) {
              copy = new Uint8Array(entry.obj.getMappedRange(offset, effSize)).slice();
            }
          } catch (err) {
            mapErr = err;
          } finally {
            safeCall(() => entry.obj.unmap());
            entry.state = "Live";
            if (entry.writeBarrierSeq > jsBarrierDone) {
              entry.writeBarrierSeq = jsBarrierDone;
            }
            reclaim(bufHandle);
          }
          if (!isLive(gen)) return;
          settle(copy, mapErr);
        }, (err) => {
          if (entry.state === "Mapping") {
            entry.state = "Live";
          }
          reclaim(bufHandle);
          if (!isLive(gen)) return;
          settle(null, err);
        }).catch((err) => {
          if (entry.state === "Mapping") {
            entry.state = "Live";
          }
          reclaim(bufHandle);
          if (!isLive(gen)) return;
          settle(null, err);
        });
      } catch (err) {
        const entry = resources.get(bufHandle);
        if (entry && entry.state === "Mapping") {
          entry.state = "Live";
          reclaim(bufHandle);
        }
        settle(null, err);
      }
    },

    waitIdle(reqID) {
      const gen = generation;
      let settled = false;
      const settle = (ok, errMsg) => {
        if (settled || !isLive(gen)) return;
        settled = true;
        callbacks.onAsyncResult(reqID, ok, errMsg || "");
      };
      try {
        const dev = requireDevice();
        flushWriteBarrier();
        const targetSeq = jsSubmittedSeq;
        const targetBarrier = jsBarrierSeq;
        Promise.resolve(dev.queue.onSubmittedWorkDone()).then(() => {
          if (!isLive(gen)) return;
          if (targetSeq > completedSeq) completedSeq = targetSeq;
          if (targetBarrier > jsBarrierDone) jsBarrierDone = targetBarrier;
          reclaimPending();
          if (completedSeq > lastNotifiedSeq) {
            lastNotifiedSeq = completedSeq;
            callbacks.onSubmitDone(completedSeq);
          }
          if (!isLive(gen)) return;
          settle(true, "");
        }, (err) => {
          settle(false, errMessage(err));
        }).catch((err) => {
          settle(false, errMessage(err));
        });
      } catch (err) {
        settle(false, errMessage(err));
      }
    },

    pushErrorScope(filter) {
      try {
        const dev = requireDevice();
        dev.pushErrorScope(filter);
        return "";
      } catch (err) {
        return errMessage(err);
      }
    },

    popErrorScope(reqID) {
      const gen = generation;
      let settled = false;
      const settle = (ok, msg) => {
        if (settled || !isLive(gen)) return;
        settled = true;
        callbacks.onAsyncResult(reqID, ok, msg || "");
      };
      try {
        const dev = requireDevice();
        Promise.resolve(dev.popErrorScope()).then((gpuErr) => {
          if (!gpuErr) {
            settle(true, "");
            return;
          }
          settle(false, errMessage(gpuErr));
        }, (err) => {
          settle(false, errMessage(err));
        }).catch((err) => {
          settle(false, errMessage(err));
        });
      } catch (err) {
        settle(false, errMessage(err));
      }
    },

    uploadExternalBitmap(bm, texH, srcX, srcY, flipY, colorSpace, premultiply, dstX, dstY, dstZ, w, h, depth) {
      try {
        const dev = requireDevice();
        const tex = requireEntry(texH, "texture");
        // Validate every copy precondition locally: an invalid
        // copyExternalImageToTexture call would instead raise an asynchronous
        // uncaptured GPU error and poison the shared device.
        const invalid = validateExternalCopy(tex, bm, srcX, srcY, colorSpace, premultiply, dstX, dstY, dstZ, w, h, depth);
        if (invalid !== "") return invalid;
        if (w === 0 || h === 0) return "";
        dev.queue.copyExternalImageToTexture(
          { source: bm, origin: [srcX, srcY], flipY: Boolean(flipY) },
          {
            texture: tex.obj,
            origin: [dstX, dstY, dstZ],
            // createImageBitmap's non-converting decode produces an sRGB-tagged
            // bitmap. Preserve its texels here; fs_image owns source-P3 mapping.
            colorSpace: "srgb",
            premultipliedAlpha: true,
          },
          [w, h, depth],
        );
        markRootWritten(texH);
        return "";
      } catch (err) {
        return errMessage(err);
      }
    },

    dispose() {
      closeFence();
    },
  };
}

const NOT_OPEN_ERR = "gpu executor is closed or not open";

function defaultDynamicImport(relPath) {
  if (typeof import.meta.url !== "string" || (!import.meta.url.startsWith("http") && !import.meta.url.startsWith("file:"))) {
    return Promise.reject(new Error(`cannot dynamically import ${relPath} from ${import.meta.url}`));
  }
  return import(new URL(relPath, import.meta.url).href);
}

function queryForcesWebGL2() {
  const search = typeof globalThis.location?.search === "string" ? globalThis.location.search : "";
  if (!search) return false;
  return new URLSearchParams(search).get("backend") === "webgl2";
}

export function createGPUExecutor(opts = {}) {
  const {
    canvases,
    getWasmMemory,
    preserveDrawingBuffer = false,
    supportsDisplayP3,
    supportsExtendedLinearSRGB,
    forceWebGL2 = queryForcesWebGL2(),
    loadWebGL2Executor = () => defaultDynamicImport("./webgl2_executor.mjs"),
    loadWebGL2Shaders = () => defaultDynamicImport("./webgl2_shaders_gen.mjs"),
    createWebGPU = createWebGPUExecutor,
  } = opts;

  let phase = "idle";
  let facadeGen = 0;
  let delegate = null;
  let callbacks = null;
  let nextExternalBitmapID = 1;
  const externalBitmaps = new Map();
  const pendingDecodes = new Map();

  function isFacadeLive(gen) {
    return phase !== "closed" && gen === facadeGen;
  }

  function activeDelegate() {
    return phase === "open" ? delegate : null;
  }

  function closeExternalBitmaps() {
    for (const entry of pendingDecodes.values()) entry.canceled = true;
    pendingDecodes.clear();
    for (const bm of externalBitmaps.values()) safeCall(() => bm.close());
    externalBitmaps.clear();
  }

  function closeFacade() {
    phase = "closed";
    facadeGen += 1;
    callbacks = null;
    closeExternalBitmaps();
    const old = delegate;
    delegate = null;
    if (old) {
      safeCall(() => old.cancelOpen());
      safeCall(() => old.dispose());
    }
  }

  function decodeResult(reqID, entry, ok, payload, bm) {
    if (pendingDecodes.get(reqID) === entry) pendingDecodes.delete(reqID);
    if (!isFacadeLive(entry.gen) || entry.canceled || callbacks === null) {
      if (bm) safeCall(() => bm.close());
      return;
    }
    if (!ok) {
      safeCall(() => callbacks.onAsyncResult(reqID, false, payload));
      return;
    }
    const bitmapID = nextExternalBitmapID++;
    externalBitmaps.set(bitmapID, bm);
    safeCall(() => callbacks.onAsyncResult(reqID, true, {
      bitmap: bitmapID,
      width: bm.width,
      height: bm.height,
    }));
  }

  function decodeParts(bytes, dataPtr, dataLen, ops) {
    if (!Number.isSafeInteger(dataPtr) || !Number.isSafeInteger(dataLen) || dataPtr < 0 || dataLen < 0 || dataPtr + dataLen > bytes.length) {
      throw new RangeError("external image byte range out of bounds");
    }
    const source = bytes.subarray(dataPtr, dataPtr + dataLen);
    if (ops.length === 0) return [source];
    const parts = [];
    let cursor = 0;
    for (const op of ops) {
      const start = Number(op.start);
      const end = Number(op.end);
      if (!Number.isSafeInteger(start) || !Number.isSafeInteger(end) || start < cursor || end <= start || end > dataLen) {
        throw new RangeError("invalid external image patch operation");
      }
      if (start > cursor) parts.push(source.subarray(cursor, start));
      const replacementLen = op.replacementLen === undefined ? 0 : Number(op.replacementLen);
      if (!Number.isSafeInteger(replacementLen) || replacementLen < 0) {
        throw new RangeError("invalid external image replacement length");
      }
      if (replacementLen > 0) {
        if (replacementLen !== end - start) throw new RangeError("external image replacement length mismatch");
        if (!Number.isSafeInteger(op.replacementPtr) || op.replacementPtr < 0 || op.replacementPtr + replacementLen > bytes.length) {
          throw new RangeError("external image replacement range out of bounds");
        }
        parts.push(bytes.subarray(op.replacementPtr, op.replacementPtr + replacementLen));
      }
      cursor = end;
    }
    if (cursor < dataLen) parts.push(source.subarray(cursor));
    return parts;
  }

  async function createDecodedBitmap(blob, preserveOrientation) {
    const options = {
      imageOrientation: "from-image",
      premultiplyAlpha: "premultiply",
      colorSpaceConversion: "none",
    };
    try {
      return await self.createImageBitmap(blob, options);
    } catch (err) {
      if (!err || err.name !== "TypeError") throw err;
      // Dropping imageOrientation would upload an unrotated bitmap for an
      // image that needs rotation; let the caller decode on the CPU instead.
      if (preserveOrientation) throw new OrientationUnsupportedError();
      const retryOptions = { ...options };
      delete retryOptions.imageOrientation;
      return await self.createImageBitmap(blob, retryOptions);
    }
  }

  class OrientationUnsupportedError extends Error {
    constructor() {
      super("browser does not support imageOrientation: from-image");
      this.name = "OrientationUnsupportedError";
    }
  }

  async function runDecode(reqID, entry, blob, preserveOrientation) {
    let bm = null;
    try {
      try {
        bm = await createDecodedBitmap(blob, preserveOrientation);
      } catch (firstErr) {
        if (!isFacadeLive(entry.gen) || entry.canceled || firstErr instanceof OrientationUnsupportedError) throw firstErr;
        // Firefox can reject a multi-part Blob backed by Wasm memory even when
        // its bytes are valid. Retry from native-owned Blob storage; this copy
        // never round-trips encoded pixels through the Go heap.
        const nativeBytes = await blob.arrayBuffer();
        if (!isFacadeLive(entry.gen) || entry.canceled) throw firstErr;
        const nativeBlob = new Blob([nativeBytes], { type: blob.type });
        bm = await createDecodedBitmap(nativeBlob, preserveOrientation);
      }
      decodeResult(reqID, entry, true, null, bm);
    } catch (err) {
      if (bm) safeCall(() => bm.close());
      const fallback = err instanceof OrientationUnsupportedError;
      decodeResult(reqID, entry, false, { fallback, message: errMessage(err) }, null);
    }
  }

  async function openWebGL2(gen, reqID, cb, primaryErr, reportGL2Err) {
    let execMod;
    let shadersMod;
    try {
      [execMod, shadersMod] = await Promise.all([loadWebGL2Executor(), loadWebGL2Shaders()]);
    } catch (err) {
      if (!isFacadeLive(gen)) return;
      closeFacade();
      const payload = reportGL2Err
        ? { stage: "adapter", noAdapter: true, message: errMessage(err) }
        : primaryErr;
      safeCall(() => cb.onAsyncResult(reqID, false, payload));
      return;
    }
    if (!isFacadeLive(gen)) return;
    if (!execMod || typeof execMod.createWebGL2Executor !== "function" || !shadersMod || !shadersMod.PROGRAMS) {
      closeFacade();
      const payload = reportGL2Err
        ? { stage: "device", noAdapter: false, message: "invalid webgl2 module exports" }
        : primaryErr;
      safeCall(() => cb.onAsyncResult(reqID, false, payload));
      return;
    }
    let gl2;
    try {
      gl2 = execMod.createWebGL2Executor({
        canvases,
        getWasmMemory,
        preserveDrawingBuffer: Boolean(preserveDrawingBuffer),
        supportsDisplayP3,
        shaders: shadersMod,
      });
      delegate = gl2;
      gl2.open(reqID, {
        onSubmitDone(seq) {
          if (!isFacadeLive(gen)) return;
          cb.onSubmitDone(seq);
        },
        onMapDone(rID, data, err) {
          if (!isFacadeLive(gen)) return;
          cb.onMapDone(rID, data, err);
        },
        onDeviceEvent(kind, msg) {
          if (!isFacadeLive(gen)) return;
          if (kind === 1 || kind === 2) closeExternalBitmaps();
          safeCall(() => cb.onDeviceEvent(kind, msg));
          if (kind === 2 && phase === "opening") {
            closeFacade();
          }
        },
        onAsyncResult(rID, ok, payload) {
          if (!isFacadeLive(gen)) return;
          if (phase !== "opening") {
            safeCall(() => cb.onAsyncResult(rID, ok, payload));
            return;
          }
          if (ok) {
            phase = "open";
            safeCall(() => cb.onAsyncResult(rID, true, payload));
            return;
          }
          closeFacade();
          safeCall(() => cb.onAsyncResult(rID, false, reportGL2Err ? payload : primaryErr));
        },
      });
    } catch (err) {
      if (!isFacadeLive(gen)) return;
      closeFacade();
      const payload = reportGL2Err
        ? { stage: "device", noAdapter: false, message: errMessage(err) }
        : primaryErr;
      safeCall(() => cb.onAsyncResult(reqID, false, payload));
    }
  }

  return {
    open(reqID, cb) {
      if (phase !== "idle") {
        closeFacade();
        safeCall(() => cb.onAsyncResult(reqID, false, { stage: "device", noAdapter: false, message: "executor already opened or closed" }));
        return;
      }
      phase = "opening";
      callbacks = cb;
      const gen = facadeGen;
      if (forceWebGL2) {
        openWebGL2(gen, reqID, cb, null, true);
        return;
      }
      let gpuExec;
      try {
        gpuExec = createWebGPU({ canvases, getWasmMemory, supportsDisplayP3, supportsExtendedLinearSRGB });
        delegate = gpuExec;
        gpuExec.open(reqID, {
          onSubmitDone(seq) {
            if (!isFacadeLive(gen)) return;
            cb.onSubmitDone(seq);
          },
          onMapDone(rID, data, err) {
            if (!isFacadeLive(gen)) return;
            cb.onMapDone(rID, data, err);
          },
          onDeviceEvent(kind, msg) {
            if (!isFacadeLive(gen)) return;
            if (kind === 1 || kind === 2) closeExternalBitmaps();
            safeCall(() => cb.onDeviceEvent(kind, msg));
            if (kind === 2 && phase === "opening") {
              closeFacade();
            }
          },
          onAsyncResult(rID, ok, payload) {
            if (!isFacadeLive(gen)) return;
            if (phase !== "opening") {
              safeCall(() => cb.onAsyncResult(rID, ok, payload));
              return;
            }
            if (ok) {
              phase = "open";
              safeCall(() => cb.onAsyncResult(rID, true, payload));
              return;
            }
            const old = delegate;
            delegate = null;
            if (old) {
              safeCall(() => old.cancelOpen());
              safeCall(() => old.dispose());
            }
            openWebGL2(gen, rID, cb, payload, false);
          },
        });
      } catch (err) {
        if (!isFacadeLive(gen)) return;
        closeFacade();
        safeCall(() => cb.onAsyncResult(reqID, false, { stage: "device", noAdapter: false, message: errMessage(err) }));
      }
    },

    cancelOpen() {
      closeFacade();
    },

    flush(cmdPtr, cmdLen, stagingPtr, stagingLen) {
      const target = activeDelegate();
      if (!target) return NOT_OPEN_ERR;
      return target.flush(cmdPtr, cmdLen, stagingPtr, stagingLen);
    },

    writeDirect(kind, handle, offsetOrMip, dataPtr, dataLen, metaPtr, metaLen) {
      const target = activeDelegate();
      if (!target) return NOT_OPEN_ERR;
      return target.writeDirect(kind, handle, offsetOrMip, dataPtr, dataLen, metaPtr, metaLen);
    },

    syncCall(op, argPtr, argLen, outPtr, outCap) {
      const target = activeDelegate();
      if (!target) return -1;
      return target.syncCall(op, argPtr, argLen, outPtr, outCap);
    },

    mapRead(reqID, bufHandle, offset, size) {
      const target = activeDelegate();
      if (!target) return;
      target.mapRead(reqID, bufHandle, offset, size);
    },

    waitIdle(reqID) {
      const target = activeDelegate();
      if (!target) return;
      target.waitIdle(reqID);
    },

    pushErrorScope(filter) {
      const target = activeDelegate();
      if (!target) return NOT_OPEN_ERR;
      return target.pushErrorScope(filter);
    },

    popErrorScope(reqID) {
      const target = activeDelegate();
      if (!target) return;
      target.popErrorScope(reqID);
    },

    decodeExternalBitmap(reqID, dataPtr, dataLen, ops, mime, options) {
      const target = activeDelegate();
      if (!target || callbacks === null) return;
      const entry = { gen: facadeGen, canceled: false };
      pendingDecodes.set(reqID, entry);
      if (typeof self.createImageBitmap !== "function") {
        pendingDecodes.delete(reqID);
        safeCall(() => callbacks.onAsyncResult(reqID, false, {
          fallback: true,
          message: "createImageBitmap unavailable",
        }));
        return;
      }
      let blob;
      try {
        const mem = typeof getWasmMemory === "function" ? getWasmMemory() : null;
        const buf = mem ? mem.buffer : null;
        if (!buf) throw new Error("wasm memory unavailable");
        const viewU8 = new Uint8Array(buf);
        const parts = decodeParts(viewU8, dataPtr, dataLen, ops || []);
        blob = new Blob(parts, { type: mime });
      } catch (err) {
        pendingDecodes.delete(reqID);
        safeCall(() => callbacks.onAsyncResult(reqID, false, { fallback: false, message: errMessage(err) }));
        return;
      }
      runDecode(reqID, entry, blob, Boolean(options && options.preserveOrientation));
    },

    cancelDecodeBitmap(reqID) {
      const entry = pendingDecodes.get(reqID);
      if (!entry) return;
      entry.canceled = true;
      pendingDecodes.delete(reqID);
    },

    uploadExternalBitmap(bitmapID, texH, srcX, srcY, flipY, colorSpace, premultiply, dstX, dstY, dstZ, w, h, depth) {
      const target = activeDelegate();
      if (!target) return NOT_OPEN_ERR;
      const bm = externalBitmaps.get(bitmapID);
      if (!bm) return `unknown external bitmap: ${bitmapID}`;
      return target.uploadExternalBitmap(
        bm, texH, srcX, srcY, flipY, colorSpace, premultiply,
        dstX, dstY, dstZ, w, h, depth,
      );
    },

    releaseExternalBitmap(bitmapID) {
      if (!bitmapID) return;
      const bm = externalBitmaps.get(bitmapID);
      if (!bm) return;
      externalBitmaps.delete(bitmapID);
      safeCall(() => bm.close());
    },

    closeExternalBitmaps() {
      closeExternalBitmaps();
    },

    liveExternalBitmaps() {
      return externalBitmaps.size;
    },

    dispose() {
      closeFacade();
    },
  };
}
