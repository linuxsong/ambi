// Dedicated Worker ES module runtime for ADR-084 stage 2A-1.
// Zero static external imports so Node can import this module directly.

const MAX_MSG_BYTES = 64 * 1024;
const EDGE_QUEUE_MAX_BYTES = 256 * 1024;
const MAX_LOGICAL = 16384;
const MAX_SCALE = 16;
const MAX_PHYSICAL = 16384;

const MAX_INPUT_COORD = 1e6;
const MAX_INPUT_DELTA = 1e6;
const MAX_CONTACT_SIZE = 16384;
const MAX_TIMESTAMP_MS = 1e15;
const MAX_KEY_BYTES = 64;
const MAX_TEXT_PAYLOAD_BYTES = 61440;
const MAX_SAFE_JS_INT_HI = 0x001fffff;

const MSG_RESIZE = 1;
const MSG_POINTER = 2;
const MSG_SCROLL = 3;
const MSG_KEY = 4;
const MSG_FOCUS = 5;
const MSG_VISIBILITY = 6;
const MSG_APPEARANCE = 7;
const MSG_PAGE_LIFECYCLE = 8;
const MSG_TEXT_PREEDIT = 9;
const MSG_TEXT_COMMIT = 10;
const LIFECYCLE_SUSPEND = 1;
const LIFECYCLE_UNLOAD = 3;

const KEY_HEADER_SIZE = 24;
const TEXT_PREEDIT_HEADER_SIZE = 24;
const TEXT_COMMIT_HEADER_SIZE = 24;

const PTR_MOVE = 1;
const PTR_CANCEL = 5;
const PTR_FLAG_ERASER = 0x02;
const SCROLL_FLAG_PRECISE = 0x01;
const SCROLL_FLAG_PINCH = 0x02;
const SCROLL_END = 3;
const SCROLL_MOMENTUM_END = 5;
const KEY_FLAG_DOWN = 0x01;
const KEY_FLAG_COMPOSING = 0x10;
const KEY_FLAG_TEXT_BRIDGE_ACTIVE = 0x20;
const KEY_FLAGS_VALID_MASK = 0x3f;
const SYNC_POLICY_VALID_MASK = 0x01;

const utf8Decoder = new TextDecoder("utf-8", { fatal: true });

function safeCall(fn) {
  try {
    fn();
  } catch {
    // Cleanup paths must not abort teardown.
  }
}

function errMessage(err) {
  if (!err) return "unknown error";
  if (typeof err === "string") return err;
  return err.message ? String(err.message) : String(err);
}

function isValidBoolByte(b) {
  return b === 0 || b === 1;
}

function isFiniteRange(v, lo, hi) {
  return Number.isFinite(v) && v >= lo && v <= hi;
}

// readSafeU64 decodes a little-endian uint64 using two uint32 reads so values
// above Number.MAX_SAFE_INTEGER (2^53 - 1) are rejected without rounding.
function readSafeU64(dv, offset) {
  const lo = dv.getUint32(offset, true);
  const hi = dv.getUint32(offset + 4, true);
  if (hi > MAX_SAFE_JS_INT_HI) return -1;
  return hi * 0x100000000 + lo;
}

function validKeyBridgeFields(flags, keySeq, sessionGen) {
  if ((flags & KEY_FLAG_TEXT_BRIDGE_ACTIVE) !== 0) {
    return (
      (flags & KEY_FLAG_DOWN) !== 0 &&
      (flags & KEY_FLAG_COMPOSING) === 0 &&
      keySeq >= 1 &&
      sessionGen >= 1
    );
  }
  return keySeq === 0 && sessionGen === 0;
}

function isValidResizePacket(u8) {
  if (u8.byteLength !== 21 || u8[0] !== MSG_RESIZE) return false;
  const dv = new DataView(u8.buffer, u8.byteOffset, u8.byteLength);
  const w = dv.getFloat32(1, true);
  const h = dv.getFloat32(5, true);
  const scale = dv.getFloat32(9, true);
  const physW = dv.getUint32(13, true);
  const physH = dv.getUint32(17, true);
  return (
    Number.isFinite(w) && w > 0 && w <= MAX_LOGICAL &&
    Number.isFinite(h) && h > 0 && h <= MAX_LOGICAL &&
    Number.isFinite(scale) && scale > 0 && scale <= MAX_SCALE &&
    physW >= 1 && physW <= MAX_PHYSICAL &&
    physH >= 1 && physH <= MAX_PHYSICAL
  );
}

function isValidPointerPacket(u8) {
  if (u8.byteLength !== 52 || u8[0] !== MSG_POINTER) return false;
  const phase = u8[1];
  const pType = u8[2];
  const flags = u8[3];
  const button = u8[4];
  const buttons = u8[5];
  const mods = u8[6];
  const reserved = u8[7];
  if (
    phase < PTR_MOVE || phase > PTR_CANCEL ||
    pType > 2 ||
    (flags & ~PTR_FLAG_ERASER) !== 0 ||
    button > 5 ||
    (buttons & ~0x1f) !== 0 ||
    (mods & ~0x0f) !== 0 ||
    reserved !== 0
  ) {
    return false;
  }
  const dv = new DataView(u8.buffer, u8.byteOffset, u8.byteLength);
  const x = dv.getFloat32(12, true);
  const y = dv.getFloat32(16, true);
  const pressure = dv.getFloat32(20, true);
  const tiltX = dv.getFloat32(24, true);
  const tiltY = dv.getFloat32(28, true);
  const twist = dv.getFloat32(32, true);
  const contactW = dv.getFloat32(36, true);
  const contactH = dv.getFloat32(40, true);
  const tsMs = dv.getFloat64(44, true);
  return (
    isFiniteRange(x, -MAX_INPUT_COORD, MAX_INPUT_COORD) &&
    isFiniteRange(y, -MAX_INPUT_COORD, MAX_INPUT_COORD) &&
    isFiniteRange(pressure, 0, 1) &&
    isFiniteRange(tiltX, -90, 90) &&
    isFiniteRange(tiltY, -90, 90) &&
    Number.isFinite(twist) && twist >= 0 && twist < 360 &&
    isFiniteRange(contactW, 0, MAX_CONTACT_SIZE) &&
    isFiniteRange(contactH, 0, MAX_CONTACT_SIZE) &&
    isFiniteRange(tsMs, 0, MAX_TIMESTAMP_MS)
  );
}

function isValidScrollPacket(u8) {
  if (u8.byteLength !== 32 || u8[0] !== MSG_SCROLL) return false;
  const phase = u8[1];
  const flags = u8[2];
  const mods = u8[3];
  if (phase > SCROLL_MOMENTUM_END || (flags & ~0x03) !== 0 || (mods & ~0x0f) !== 0) {
    return false;
  }
  const dv = new DataView(u8.buffer, u8.byteOffset, u8.byteLength);
  const x = dv.getFloat32(4, true);
  const y = dv.getFloat32(8, true);
  const dx = dv.getFloat32(12, true);
  const dy = dv.getFloat32(16, true);
  const magnify = dv.getFloat32(20, true);
  const tsMs = dv.getFloat64(24, true);
  if (
    !isFiniteRange(x, -MAX_INPUT_COORD, MAX_INPUT_COORD) ||
    !isFiniteRange(y, -MAX_INPUT_COORD, MAX_INPUT_COORD) ||
    !isFiniteRange(dx, -MAX_INPUT_DELTA, MAX_INPUT_DELTA) ||
    !isFiniteRange(dy, -MAX_INPUT_DELTA, MAX_INPUT_DELTA) ||
    !Number.isFinite(magnify) ||
    !isFiniteRange(tsMs, 0, MAX_TIMESTAMP_MS)
  ) {
    return false;
  }
  if ((flags & SCROLL_FLAG_PINCH) !== 0) {
    return (
      phase <= SCROLL_END &&
      (flags & SCROLL_FLAG_PRECISE) !== 0 &&
      dx === 0 && dy === 0 &&
      magnify > -1 && magnify <= 10
    );
  }
  return magnify === 0;
}

function isValidAppearancePacket(u8) {
  return (
    u8.byteLength === 3 &&
    u8[0] === MSG_APPEARANCE &&
    isValidBoolByte(u8[1]) &&
    isValidBoolByte(u8[2])
  );
}

function isValidKeyPacket(u8, pos) {
  if (u8.byteLength - pos < KEY_HEADER_SIZE) return 0;
  const flags = u8[pos + 1];
  const mods = u8[pos + 2];
  const location = u8[pos + 3];
  const codeLen = u8[pos + 4];
  const keyLen = u8[pos + 5];
  const dv = new DataView(u8.buffer, u8.byteOffset + pos, KEY_HEADER_SIZE);
  const keySeq = dv.getUint16(6, true);
  const tsMs = dv.getFloat64(8, true);
  const sessionGen = readSafeU64(dv, 16);
  if (
    codeLen > MAX_KEY_BYTES || keyLen > MAX_KEY_BYTES ||
    (flags & ~KEY_FLAGS_VALID_MASK) !== 0 ||
    (mods & ~0x0f) !== 0 ||
    location > 3 ||
    !validKeyBridgeFields(flags, keySeq, sessionGen) ||
    !isFiniteRange(tsMs, 0, MAX_TIMESTAMP_MS)
  ) {
    return 0;
  }
  const total = KEY_HEADER_SIZE + codeLen + keyLen;
  if (u8.byteLength - pos < total) return 0;
  try {
    utf8Decoder.decode(u8.subarray(pos + KEY_HEADER_SIZE, pos + KEY_HEADER_SIZE + codeLen));
    utf8Decoder.decode(u8.subarray(pos + KEY_HEADER_SIZE + codeLen, pos + total));
  } catch {
    return 0;
  }
  return total;
}

function isValidTextPreeditPacket(u8, pos) {
  if (u8.byteLength - pos < TEXT_PREEDIT_HEADER_SIZE) return 0;
  const reserved = u8[pos + 1];
  const dv = new DataView(u8.buffer, u8.byteOffset + pos, TEXT_PREEDIT_HEADER_SIZE);
  const textLen = dv.getUint16(2, true);
  const caretU16 = dv.getUint32(4, true);
  const sessionGen = readSafeU64(dv, 8);
  const tsMs = dv.getFloat64(16, true);
  if (
    reserved !== 0 ||
    textLen > MAX_TEXT_PAYLOAD_BYTES ||
    sessionGen < 1 ||
    !isFiniteRange(tsMs, 0, MAX_TIMESTAMP_MS) ||
    (textLen === 0 && caretU16 !== 0)
  ) {
    return 0;
  }
  const total = TEXT_PREEDIT_HEADER_SIZE + textLen;
  if (u8.byteLength - pos < total) return 0;
  let text = "";
  try {
    text = utf8Decoder.decode(u8.subarray(pos + TEXT_PREEDIT_HEADER_SIZE, pos + total));
  } catch {
    return 0;
  }
  if (caretU16 > text.length) return 0;
  return total;
}

function isValidTextCommitPacket(u8, pos) {
  if (u8.byteLength - pos < TEXT_COMMIT_HEADER_SIZE) return 0;
  const reserved = u8[pos + 1];
  const dv = new DataView(u8.buffer, u8.byteOffset + pos, TEXT_COMMIT_HEADER_SIZE);
  const textLen = dv.getUint16(2, true);
  const reserved2 = dv.getUint16(6, true);
  const sessionGen = readSafeU64(dv, 8);
  const tsMs = dv.getFloat64(16, true);
  if (
    reserved !== 0 || reserved2 !== 0 ||
    textLen < 1 || textLen > MAX_TEXT_PAYLOAD_BYTES ||
    sessionGen < 1 ||
    !isFiniteRange(tsMs, 0, MAX_TIMESTAMP_MS)
  ) {
    return 0;
  }
  const total = TEXT_COMMIT_HEADER_SIZE + textLen;
  if (u8.byteLength - pos < total) return 0;
  try {
    utf8Decoder.decode(u8.subarray(pos + TEXT_COMMIT_HEADER_SIZE, pos + total));
  } catch {
    return 0;
  }
  return total;
}

function isValidLifecyclePacket(u8, pos) {
  if (u8.byteLength - pos < 3) return false;
  const phase = u8[pos + 1];
  return phase >= LIFECYCLE_SUSPEND && phase <= LIFECYCLE_UNLOAD && isValidBoolByte(u8[pos + 2]);
}

function validateOneMessageSize(u8, pos) {
  const op = u8[pos];
  switch (op) {
    case MSG_RESIZE:
      return u8.byteLength - pos >= 21 && isValidResizePacket(u8.subarray(pos, pos + 21)) ? 21 : 0;
    case MSG_POINTER:
      return u8.byteLength - pos >= 52 && isValidPointerPacket(u8.subarray(pos, pos + 52)) ? 52 : 0;
    case MSG_SCROLL:
      return u8.byteLength - pos >= 32 && isValidScrollPacket(u8.subarray(pos, pos + 32)) ? 32 : 0;
    case MSG_KEY:
      return isValidKeyPacket(u8, pos);
    case MSG_FOCUS:
    case MSG_VISIBILITY:
      return u8.byteLength - pos >= 2 && isValidBoolByte(u8[pos + 1]) ? 2 : 0;
    case MSG_APPEARANCE:
      return u8.byteLength - pos >= 3 && isValidAppearancePacket(u8.subarray(pos, pos + 3)) ? 3 : 0;
    case MSG_PAGE_LIFECYCLE:
      return isValidLifecyclePacket(u8, pos) ? 3 : 0;
    case MSG_TEXT_PREEDIT:
      return isValidTextPreeditPacket(u8, pos);
    case MSG_TEXT_COMMIT:
      return isValidTextCommitPacket(u8, pos);
    default:
      return 0;
  }
}

function isValidControlBatch(u8) {
  let count = 0;
  let hasLifecycle = false;
  for (let pos = 0; pos < u8.byteLength;) {
    const op = u8[pos];
    const size = validateOneMessageSize(u8, pos);
    if (size === 0) return false;
    if (op === MSG_PAGE_LIFECYCLE) hasLifecycle = true;
    count += 1;
    pos += size;
  }
  return !(hasLifecycle && count > 1);
}

function isDroppableContinuous(u8) {
  if (u8.byteLength === 52 && u8[0] === MSG_POINTER) {
    return u8[1] === PTR_MOVE && u8[4] === 0 && u8[5] === 0 && u8[3] === 0;
  }
  if (u8.byteLength === 32 && u8[0] === MSG_SCROLL) {
    return u8[1] === 0 && (u8[2] & SCROLL_FLAG_PINCH) === 0;
  }
  return false;
}

function sameBytes(a, b, start, end) {
  for (let i = start; i < end; i += 1) {
    if (a[i] !== b[i]) return false;
  }
  return true;
}

function toUint8View(buf) {
  if (buf instanceof ArrayBuffer) return new Uint8Array(buf);
  if (ArrayBuffer.isView(buf)) {
    return new Uint8Array(buf.buffer, buf.byteOffset, buf.byteLength);
  }
  return null;
}

export function createWorkerRuntime(deps = {}) {
  const post = deps.post ?? ((msg) => postMessage(msg));
  const requestRAFImpl = deps.requestRAF ?? ((cb) => requestAnimationFrame(cb));
  const cancelRAFImpl = deps.cancelRAF ?? ((id) => cancelAnimationFrame(id));
  const clearTimeoutImpl = deps.clearTimeout ?? ((id) => clearTimeout(id));
  const targetGlobal = deps.globalObj ?? globalThis;

  // Strictly orthogonal lifecycle flags:
  // - hostDisposed gates only the platform bridge, inbox, and rAF.
  // - terminalSent gates go._resume and host.showFatal.
  let hostDisposed = false;
  let terminalSent = false;

  let callbacks = null;
  let activeRafID = null;
  let initState = {};
  let wasmMemory = null;
  let go = null;

  const canvases = new Map();
  const activeGPUExecutors = new Set();

  // Single-order edgeQueue carries MsgResize together with input events so
  // Down -> Resize -> Up ordering is preserved. stickyUnload and
  // pendingAppearance remain dedicated snapshot slots.
  let pendingAppearance = null;
  let stickyUnload = null;
  const edgeQueue = [];
  let edgeQueueBytes = 0;
  let draining = false;
  let drainScheduled = false;

  function clearInbox() {
    pendingAppearance = null;
    stickyUnload = null;
    edgeQueue.length = 0;
    edgeQueueBytes = 0;
  }

  function localStop() {
    if (hostDisposed) return;
    hostDisposed = true;
    callbacks = null;
    clearInbox();
    if (activeRafID !== null) {
      const id = activeRafID;
      activeRafID = null;
      safeCall(() => cancelRAFImpl(id));
    }
  }

  function finishTerminal(code, errMsg) {
    if (terminalSent) return;
    terminalSent = true;
    localStop();

    if (activeGPUExecutors.size > 0) {
      const execs = Array.from(activeGPUExecutors);
      activeGPUExecutors.clear();
      for (let i = 0; i < execs.length; i += 1) {
        safeCall(() => execs[i].dispose());
      }
    }

    if (go && go._scheduledTimeouts && typeof go._scheduledTimeouts.values === "function") {
      const handles = Array.from(go._scheduledTimeouts.values());
      safeCall(() => go._scheduledTimeouts.clear());
      for (let i = 0; i < handles.length; i += 1) {
        safeCall(() => clearTimeoutImpl(handles[i]));
      }
    }

    if (go) {
      go.exited = true;
      safeCall(() => go._resolveExitPromise?.());
    }

    safeCall(() => post({
      type: "terminated",
      code: Number(code) || 0,
      error: String(errMsg || ""),
    }));
  }

  function drainInbox() {
    if (draining || hostDisposed || terminalSent || !callbacks) return;
    draining = true;
    try {
      while (!hostDisposed && !terminalSent && callbacks) {
        let next = null;
        if (stickyUnload !== null) {
          next = stickyUnload;
          clearInbox();
        } else if (pendingAppearance !== null) {
          next = pendingAppearance;
          pendingAppearance = null;
        } else if (edgeQueue.length > 0) {
          next = edgeQueue.shift();
          edgeQueueBytes -= next.byteLength;
        } else {
          break;
        }
        const cb = callbacks.onMessage;
        if (typeof cb === "function") {
          cb(next);
        }
      }
    } finally {
      draining = false;
    }
  }

  function scheduleDrain() {
    if (hostDisposed || terminalSent || !callbacks || draining || drainScheduled) return;
    drainScheduled = true;
    queueMicrotask(() => {
      drainScheduled = false;
      drainInbox();
    });
  }

  function tryCoalesceTail(u8) {
    if (edgeQueue.length === 0) return false;
    const tail = edgeQueue[edgeQueue.length - 1];
    if (tail.byteLength === 21 && tail[0] === MSG_RESIZE && u8.byteLength === 21 && u8[0] === MSG_RESIZE) {
      tail.set(u8);
      return true;
    }
    if (tail.byteLength === 52 && tail[0] === MSG_POINTER && u8.byteLength === 52 && u8[0] === MSG_POINTER) {
      return tryCoalescePointerMove(tail, u8);
    }
    if (tail.byteLength === 32 && tail[0] === MSG_SCROLL && u8.byteLength === 32 && u8[0] === MSG_SCROLL) {
      return tryCoalescePhaselessPinch(tail, u8);
    }
    if (tail[0] === MSG_TEXT_PREEDIT && u8[0] === MSG_TEXT_PREEDIT) {
      return tryCoalesceTextPreedit(tail, u8);
    }
    return false;
  }

  function tryCoalesceTextPreedit(tail, u8) {
    if (tail.byteLength < TEXT_PREEDIT_HEADER_SIZE || u8.byteLength < TEXT_PREEDIT_HEADER_SIZE) {
      return false;
    }
    const tdv = new DataView(tail.buffer, tail.byteOffset, TEXT_PREEDIT_HEADER_SIZE);
    const udv = new DataView(u8.buffer, u8.byteOffset, TEXT_PREEDIT_HEADER_SIZE);
    const tailLen = tdv.getUint16(2, true);
    const newLen = udv.getUint16(2, true);
    // Only coalesce standalone non-empty preedit updates of the same sessionGen
    // so Preedit("") end edges are never swallowed.
    if (
      tail.byteLength !== TEXT_PREEDIT_HEADER_SIZE + tailLen ||
      u8.byteLength !== TEXT_PREEDIT_HEADER_SIZE + newLen ||
      tailLen === 0 || newLen === 0 ||
      !sameBytes(tail, u8, 8, 16)
    ) {
      return false;
    }
    const nextBytes = edgeQueueBytes - tail.byteLength + u8.byteLength;
    if (nextBytes > EDGE_QUEUE_MAX_BYTES) {
      return false;
    }
    edgeQueue[edgeQueue.length - 1] = u8;
    edgeQueueBytes = nextBytes;
    return true;
  }

  function tryCoalescePointerMove(tail, u8) {
    if (u8[1] !== PTR_MOVE || tail[1] !== PTR_MOVE || u8[4] !== 0 || tail[4] !== 0) {
      return false;
    }
    if (
      tail[2] !== u8[2] ||
      tail[3] !== u8[3] ||
      tail[5] !== u8[5] ||
      tail[6] !== u8[6] ||
      !sameBytes(tail, u8, 8, 12)
    ) {
      return false;
    }
    const tdv = new DataView(tail.buffer, tail.byteOffset, tail.byteLength);
    const earliestTs = tdv.getFloat64(44, true);
    tail.set(u8);
    if (earliestTs > 0) {
      tdv.setFloat64(44, earliestTs, true);
    }
    return true;
  }

  function tryCoalescePhaselessPinch(tail, u8) {
    // Ordinary ScrollNoPhase wheels are never coalesced so per-notch routing
    // and opposite deltas remain intact.
    if (
      u8[1] !== 0 || tail[1] !== 0 ||
      (u8[2] & SCROLL_FLAG_PINCH) === 0 || (tail[2] & SCROLL_FLAG_PINCH) === 0
    ) {
      return false;
    }
    if (tail[2] !== u8[2] || tail[3] !== u8[3] || !sameBytes(tail, u8, 4, 12)) {
      return false;
    }
    const tdv = new DataView(tail.buffer, tail.byteOffset, tail.byteLength);
    const udv = new DataView(u8.buffer, u8.byteOffset, u8.byteLength);
    const combined = Math.fround((1 + tdv.getFloat32(20, true)) * (1 + udv.getFloat32(20, true)) - 1);
    if (combined === 0) {
      edgeQueue.pop();
      edgeQueueBytes -= 32;
      return true;
    }
    if (!(combined > -0.9 && combined <= 10)) {
      return false;
    }
    const earliestTs = tdv.getFloat64(24, true);
    tdv.setFloat32(20, combined, true);
    if (earliestTs === 0) {
      tdv.setFloat64(24, udv.getFloat64(24, true), true);
    }
    return true;
  }

  function enqueueMessage(buf) {
    if (hostDisposed || terminalSent) return;
    const u8 = toUint8View(buf);
    if (!u8 || u8.byteLength < 1 || u8.byteLength > MAX_MSG_BYTES) return;

    const op = u8[0];
    if (u8.byteLength === 3 && op === MSG_PAGE_LIFECYCLE && u8[1] === LIFECYCLE_UNLOAD) {
      if (isValidBoolByte(u8[2])) stickyUnload = u8;
      scheduleDrain();
      return;
    }
    if (u8.byteLength === 3 && op === MSG_APPEARANCE) {
      if (isValidAppearancePacket(u8)) pendingAppearance = u8;
      scheduleDrain();
      return;
    }
    if (!isValidControlBatch(u8)) return;

    if (tryCoalesceTail(u8)) {
      scheduleDrain();
      return;
    }
    if (edgeQueueBytes + u8.byteLength > EDGE_QUEUE_MAX_BYTES) {
      if (isDroppableContinuous(u8)) return;
      finishTerminal(1, "input queue overflow");
      return;
    }
    edgeQueue.push(u8);
    edgeQueueBytes += u8.byteLength;
    scheduleDrain();
  }

  const host = Object.freeze({
    attach(onMessage, onRAF) {
      if (hostDisposed || terminalSent) return;
      callbacks = { onMessage, onRAF };
      scheduleDrain();
    },
    initialState() {
      return { ...initState };
    },
    requestRAF(ticket) {
      if (hostDisposed || terminalSent || !callbacks) return;
      if (activeRafID !== null) {
        const old = activeRafID;
        activeRafID = null;
        safeCall(() => cancelRAFImpl(old));
      }
      activeRafID = requestRAFImpl((ts) => {
        activeRafID = null;
        if (hostDisposed || terminalSent || !callbacks) return;
        callbacks.onRAF?.(ticket, ts);
      });
    },
    cancelRAF() {
      if (hostDisposed) return;
      if (activeRafID !== null) {
        const id = activeRafID;
        activeRafID = null;
        safeCall(() => cancelRAFImpl(id));
      }
    },
    setTitle(title) {
      if (hostDisposed) return;
      post({ type: "setTitle", title: String(title ?? "") });
    },
    setCursor(cursor) {
      if (hostDisposed) return;
      post({ type: "setCursor", cursor: String(cursor ?? "default") });
    },
    setVisible(visible) {
      if (hostDisposed) return;
      post({ type: "setVisible", visible: Boolean(visible) });
    },
    focus() {
      if (hostDisposed) return;
      post({ type: "focus" });
    },
    setSyncPolicy(bits, gen) {
      if (hostDisposed) return;
      if (typeof gen !== "number" || !Number.isSafeInteger(gen) || gen <= 0) return;
      post({ type: "setSyncPolicy", bits: Number(bits) & SYNC_POLICY_VALID_MASK, gen });
    },
    setTextInput(snap) {
      if (hostDisposed || !snap || typeof snap !== "object") return;
      const sessionGen = snap.sessionGen;
      if (typeof sessionGen !== "number" || !Number.isSafeInteger(sessionGen) || sessionGen <= 0) return;
      const coords = [snap.x, snap.y, snap.w, snap.h, snap.caretX, snap.caretY, snap.caretH];
      if (!coords.every((v) => typeof v === "number" && Number.isFinite(v))) return;
      if (snap.w < 0 || snap.h < 0 || snap.caretH < 0) return;
      post({
        type: "setTextInput",
        active: Boolean(snap.active),
        multiline: Boolean(snap.multiline),
        sessionGen,
        x: snap.x,
        y: snap.y,
        w: snap.w,
        h: snap.h,
        caretX: snap.caretX,
        caretY: snap.caretY,
        caretH: snap.caretH,
      });
    },
    showFatal(title, message) {
      if (terminalSent) return;
      post({
        type: "showFatal",
        title: String(title ?? ""),
        message: String(message ?? ""),
      });
    },
    dispose() {
      localStop();
    },
  });

  function installGPUFactory(createGPUExecutor) {
    targetGlobal.__ambiCreateGPUExecutor = () => {
      const ex = createGPUExecutor({
        canvases,
        getWasmMemory: () => wasmMemory,
      });
      if (ex && typeof ex === "object") {
        activeGPUExecutors.add(ex);
        if (typeof ex.dispose === "function") {
          const origDispose = ex.dispose.bind(ex);
          ex.dispose = () => {
            activeGPUExecutors.delete(ex);
            return origDispose();
          };
        }
      }
      return ex;
    };
  }

  function wrapGoInstance(goInst) {
    go = goInst;
    const origExit = typeof go.exit === "function" ? go.exit.bind(go) : null;
    go.exit = (code) => {
      finishTerminal(code, "");
      if (origExit) origExit(code);
    };
    const origResume = go._resume.bind(go);
    go._resume = () => {
      // Never gate on hostDisposed: Go timers and cleanup after Platform.Run
      // returns must keep resuming until go.exit or a Wasm trap.
      if (terminalSent || go.exited) return;
      try {
        origResume();
      } catch (err) {
        finishTerminal(1, errMessage(err));
      }
    };
  }

  async function runInstance({ canvas, state, goInst, wasmInst, createGPUExecutor }) {
    canvases.set(1, canvas);
    initState = state ? { ...state } : {};
    wasmMemory = wasmInst && wasmInst.exports ? wasmInst.exports.mem : null;

    if (typeof createGPUExecutor === "function") {
      installGPUFactory(createGPUExecutor);
    }
    targetGlobal.__ambiPlatformHost = host;
    wrapGoInstance(goInst);

    try {
      await goInst.run(wasmInst);
    } catch (err) {
      finishTerminal(1, errMessage(err));
    } finally {
      finishTerminal(0, "");
    }
  }

  return {
    host,
    enqueueMessage,
    localStop,
    finishTerminal,
    runInstance,
    getState() {
      return {
        hostDisposed,
        terminalSent,
        edgeQueueBytes,
        edgeQueueLen: edgeQueue.length,
        hasPendingAppearance: pendingAppearance !== null,
        hasStickyUnload: stickyUnload !== null,
        activeGPUExecutorsSize: activeGPUExecutors.size,
      };
    },
  };
}

if (typeof WorkerGlobalScope !== "undefined" && self instanceof WorkerGlobalScope) {
  let runtime = null;
  let initialized = false;

  async function boot(canvas, state) {
    runtime = createWorkerRuntime();
    const [{ createGPUExecutor }] = await Promise.all([
      import(new URL("./gpu_executor.mjs", import.meta.url)),
      import(new URL("./wasm_exec.js", import.meta.url)),
    ]);
    const goInst = new globalThis.Go();
    const result = await WebAssembly.instantiateStreaming(
      fetch(new URL("./app.wasm", import.meta.url)),
      goInst.importObject,
    );
    await runtime.runInstance({
      canvas,
      state,
      goInst,
      wasmInst: result.instance,
      createGPUExecutor,
    });
  }

  self.onmessage = (ev) => {
    const data = ev && ev.data;
    if (!initialized && data && data.type === "init" && data.canvas) {
      initialized = true;
      boot(data.canvas, data.state).catch((err) => {
        if (runtime) {
          runtime.finishTerminal(1, errMessage(err));
        } else {
          postMessage({ type: "terminated", code: 1, error: errMessage(err) });
        }
      });
      return;
    }
    if (runtime) {
      runtime.enqueueMessage(data);
    }
  };
}
