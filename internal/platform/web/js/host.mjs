// Main-thread ES module host shell for ADR-084 stage 1B-2.
// Zero static external imports so Node can import this module directly.

const MIN_LOGICAL = 1;
const MAX_LOGICAL = 16384;
const MIN_SCALE = 0.25;
const MAX_SCALE = 16;
const MIN_PHYSICAL = 1;
const MAX_PHYSICAL = 16384;

const MAX_INPUT_COORD = 1e6;
const MAX_INPUT_DELTA = 1e6;
const MAX_CONTACT_SIZE = 16384;
const MAX_TIMESTAMP_MS = 1e15;
const MAX_KEY_BYTES = 64;
const SCROLL_LINE_PX = 40;
const SAFARI_GESTURE_DEDUP_MS = 80;

const MSG_RESIZE = 1;
const MSG_POINTER = 2;
const MSG_SCROLL = 3;
const MSG_KEY = 4;
const MSG_FOCUS = 5;
const MSG_VISIBILITY = 6;
const MSG_APPEARANCE = 7;
const MSG_PAGE_LIFECYCLE = 8;

const LIFECYCLE_SUSPEND = 1;
const LIFECYCLE_RESUME = 2;
const LIFECYCLE_UNLOAD = 3;

const PTR_MOVE = 1;
const PTR_DOWN = 2;
const PTR_UP = 3;
const PTR_LEAVE = 4;
const PTR_CANCEL = 5;

const PTR_MOUSE = 0;
const PTR_TOUCH = 1;
const PTR_PEN = 2;
const PTR_FLAG_ERASER = 0x02;

const SCROLL_NO_PHASE = 0;
const SCROLL_BEGIN = 1;
const SCROLL_UPDATE = 2;
const SCROLL_END = 3;
const SCROLL_FLAG_PRECISE = 0x01;
const SCROLL_FLAG_PINCH = 0x02;

const KEY_FLAG_DOWN = 0x01;
const KEY_FLAG_REPEAT = 0x02;
const KEY_FLAG_ALTGRAPH = 0x04;
const KEY_FLAG_ISMAC = 0x08;
const KEY_FLAG_COMPOSING = 0x10;

const MOD_SHIFT = 1;
const MOD_CTRL = 2;
const MOD_ALT = 4;
const MOD_CMD = 8;

const SYNC_POLICY_KEY_CAPTURE = 0x01;
const SYNC_POLICY_TEXT_INPUT_ACTIVE = 0x04;
const SYNC_POLICY_VALID_MASK = 0x05;

const FIXED_ALLOW_KEYS = new Set(["F5", "F6", "F11", "F12", "Escape", "Esc"]);
const BROWSER_KEEP_LETTERS = new Set(["r", "t", "w", "n", "l"]);
const ZOOM_KEYS = new Set(["+", "-", "=", "0"]);
const ZOOM_CODES = new Set(["Equal", "Minus", "Digit0", "NumpadAdd", "NumpadSubtract", "Numpad0"]);
const NAV_PREVENT_KEYS = new Set([
  "Tab",
  " ",
  "Spacebar",
  "ArrowLeft",
  "ArrowRight",
  "ArrowUp",
  "ArrowDown",
  "PageUp",
  "PageDown",
  "Home",
  "End",
  "Backspace",
]);
const APP_PREVENT_LETTERS = new Set(["s", "f", "p", "o", "a", "z", "y", "g", "k"]);
const textEncoder = new TextEncoder();

function clamp(v, lo, hi) {
  if (v < lo) return lo;
  if (v > hi) return hi;
  return v;
}

function clampFinite(v, lo, hi, fallback) {
  if (typeof v !== "number" || !Number.isFinite(v)) return fallback;
  return clamp(v, lo, hi);
}

function normalizeTwist(raw) {
  if (typeof raw !== "number" || !Number.isFinite(raw)) return 0;
  let t = Math.fround(((raw % 360) + 360) % 360);
  if (t >= 360) t = 0;
  return t;
}

function eventTimestampMs(ev) {
  if (!ev || typeof ev.timeStamp !== "number" || !Number.isFinite(ev.timeStamp) || ev.timeStamp <= 0) {
    return 0;
  }
  const origin = typeof performance !== "undefined" && Number.isFinite(performance.timeOrigin)
    ? performance.timeOrigin
    : 0;
  const ms = origin + ev.timeStamp;
  if (!Number.isFinite(ms) || ms <= 0 || ms > MAX_TIMESTAMP_MS) return 0;
  return ms;
}

function hasAltGraph(ev) {
  return Boolean(ev && typeof ev.getModifierState === "function" && ev.getModifierState("AltGraph"));
}

function modsFromEvent(ev) {
  if (!ev) return 0;
  let mods = 0;
  if (ev.shiftKey) mods |= MOD_SHIFT;
  if (ev.ctrlKey) mods |= MOD_CTRL;
  if (ev.altKey) mods |= MOD_ALT;
  if (ev.metaKey) mods |= MOD_CMD;
  if (hasAltGraph(ev)) {
    mods &= ~(MOD_CTRL | MOD_ALT);
  }
  return mods;
}

function pointerTypeCode(raw) {
  if (raw === "touch") return PTR_TOUCH;
  if (raw === "pen") return PTR_PEN;
  return PTR_MOUSE;
}

function pointerButtonCode(raw) {
  switch (raw) {
    case 0: return 1; // Primary
    case 1: return 3; // Middle
    case 2: return 2; // Secondary
    case 3: return 4; // Back
    case 4: return 5; // Forward
    default: return 0;
  }
}

function pointerButtonsMask(raw) {
  if (typeof raw !== "number" || !Number.isFinite(raw)) return 0;
  return Math.trunc(raw) & 0x1f;
}

function isEditableElement(target) {
  if (!target) return false;
  if (target.isContentEditable) return true;
  const tag = typeof target.tagName === "string" ? target.tagName.toUpperCase() : "";
  return tag === "INPUT" || tag === "TEXTAREA" || tag === "SELECT";
}

function isCanvasKeyboardTarget(target, canvas, win, doc) {
  if (target == null) return true;
  if (isEditableElement(target)) return false;
  return (
    target === canvas ||
    target === win ||
    (doc != null && (target === doc.body || target === doc.documentElement))
  );
}

function detectIsMac(env, win) {
  if (typeof env.isMac === "boolean") return env.isMac;
  const nav = (win && win.navigator) || (typeof navigator !== "undefined" ? navigator : null);
  const label = String(nav?.userAgentData?.platform || nav?.platform || nav?.userAgent || "");
  return /mac/i.test(label);
}

export function isComposingKey(ev) {
  if (!ev) return false;
  return Boolean(
    ev.isComposing ||
    ev.key === "Process" ||
    ev.key === "Dead" ||
    ev.key === "Unidentified" ||
    ev.keyCode === 229,
  );
}

export function shortcutLetter(ev, isMac) {
  let rawKey = typeof ev?.key === "string" ? ev.key : "";
  if (rawKey === "Spacebar") rawKey = " ";
  const altGraph = hasAltGraph(ev);
  const altMod = Boolean(ev?.altKey && !altGraph);
  if (rawKey.length === 1) {
    const ch = rawKey.charCodeAt(0);
    if (ch >= 0x21 && ch <= 0x7e) {
      const isLetter = (ch >= 0x41 && ch <= 0x5a) || (ch >= 0x61 && ch <= 0x7a);
      if (isLetter) {
        if (!(isMac && altMod)) return rawKey.toLowerCase();
      } else if (!ev.shiftKey && !altMod && !altGraph) {
        return "";
      }
    }
  }
  const code = typeof ev?.code === "string" ? ev.code : "";
  if (code.length === 4 && code.startsWith("Key")) {
    const ch = code.charCodeAt(3);
    if (ch >= 0x41 && ch <= 0x5a) return code[3].toLowerCase();
  }
  return "";
}

function isBrowserKeepShortcut(ev, key, code, letter, mod, altMod, isMac) {
  if (FIXED_ALLOW_KEYS.has(key)) return true;
  if (mod && !ev.altKey && !altMod) {
    const isClipboard = ((letter === "c" || letter === "v" || letter === "x") && !ev.shiftKey) ||
      (letter === "v" && Boolean(ev.shiftKey));
    if (isClipboard) return true;
    if (BROWSER_KEEP_LETTERS.has(letter) || ZOOM_KEYS.has(key) || ZOOM_CODES.has(code)) {
      return true;
    }
  }
  if (!isMac && ev.ctrlKey && ev.shiftKey && !ev.altKey && !ev.metaKey) {
    return letter === "i" || letter === "j" || letter === "c";
  }
  if (isMac && ev.metaKey && ev.altKey && !ev.ctrlKey && !ev.shiftKey) {
    return letter === "i" || letter === "j" || letter === "c";
  }
  return false;
}

function isHistoryShortcut(ev, key, isMac) {
  if (!isMac) {
    return Boolean(ev.altKey && !ev.ctrlKey && !ev.metaKey && (key === "ArrowLeft" || key === "ArrowRight"));
  }
  return Boolean(
    ev.metaKey && !ev.ctrlKey && !ev.altKey && !ev.shiftKey &&
    (key === "ArrowLeft" || key === "ArrowRight" || key === "[" || key === "]"),
  );
}

export function shouldPreventKeyDefault(ev, syncPolicyBits, isMac) {
  if (!ev || isComposingKey(ev)) return false;
  if ((syncPolicyBits & SYNC_POLICY_KEY_CAPTURE) !== 0) return true;
  if ((syncPolicyBits & SYNC_POLICY_TEXT_INPUT_ACTIVE) !== 0) return false;

  const key = typeof ev.key === "string" ? ev.key : "";
  const code = typeof ev.code === "string" ? ev.code : "";
  const mods = modsFromEvent(ev);
  const mod = isMac ? (mods & MOD_CMD) !== 0 : (mods & MOD_CTRL) !== 0;
  const altMod = (mods & MOD_ALT) !== 0;
  const letter = shortcutLetter(ev, isMac);

  if (isBrowserKeepShortcut(ev, key, code, letter, mod, altMod, isMac)) return false;
  if (!mod && !altMod && !ev.altKey && NAV_PREVENT_KEYS.has(key)) return true;
  if (isHistoryShortcut(ev, key, isMac)) return true;
  if (mod && !ev.altKey && !altMod && APP_PREVENT_LETTERS.has(letter)) return true;
  return false;
}

export function normalizeGeometry(rawW, rawH, dpr) {
  if (!Number.isFinite(rawW) || !Number.isFinite(rawH) || rawW <= 0 || rawH <= 0) {
    return null;
  }
  const safeDpr = Number.isFinite(dpr) && dpr > 0 ? dpr : 1;
  const width = Math.fround(clamp(rawW, MIN_LOGICAL, MAX_LOGICAL));
  const height = Math.fround(clamp(rawH, MIN_LOGICAL, MAX_LOGICAL));
  const scale = Math.fround(clamp(safeDpr, MIN_SCALE, MAX_SCALE));
  const physWidth = clamp(Math.round(width * scale), MIN_PHYSICAL, MAX_PHYSICAL);
  const physHeight = clamp(Math.round(height * scale), MIN_PHYSICAL, MAX_PHYSICAL);
  return { width, height, scale, physWidth, physHeight };
}

function encodeResize(g) {
  const buf = new ArrayBuffer(21);
  const dv = new DataView(buf);
  dv.setUint8(0, MSG_RESIZE);
  dv.setFloat32(1, g.width, true);
  dv.setFloat32(5, g.height, true);
  dv.setFloat32(9, g.scale, true);
  dv.setUint32(13, g.physWidth, true);
  dv.setUint32(17, g.physHeight, true);
  return buf;
}

function encodePointer(msg) {
  const buf = new ArrayBuffer(52);
  const dv = new DataView(buf);
  dv.setUint8(0, MSG_POINTER);
  dv.setUint8(1, msg.phase);
  dv.setUint8(2, msg.pType);
  dv.setUint8(3, msg.flags);
  dv.setUint8(4, msg.button);
  dv.setUint8(5, msg.buttons);
  dv.setUint8(6, msg.mods);
  dv.setUint8(7, 0);
  dv.setInt32(8, msg.pointerID | 0, true);
  dv.setFloat32(12, msg.x, true);
  dv.setFloat32(16, msg.y, true);
  dv.setFloat32(20, msg.pressure, true);
  dv.setFloat32(24, msg.tiltX, true);
  dv.setFloat32(28, msg.tiltY, true);
  dv.setFloat32(32, msg.twist, true);
  dv.setFloat32(36, msg.contactW, true);
  dv.setFloat32(40, msg.contactH, true);
  dv.setFloat64(44, msg.tsMs, true);
  return buf;
}

function encodeScroll(msg) {
  const buf = new ArrayBuffer(32);
  const dv = new DataView(buf);
  let flags = 0;
  if (msg.precise) flags |= SCROLL_FLAG_PRECISE;
  if (msg.pinch) flags |= SCROLL_FLAG_PINCH;
  dv.setUint8(0, MSG_SCROLL);
  dv.setUint8(1, msg.phase);
  dv.setUint8(2, flags);
  dv.setUint8(3, msg.mods);
  dv.setFloat32(4, msg.x, true);
  dv.setFloat32(8, msg.y, true);
  dv.setFloat32(12, msg.dx, true);
  dv.setFloat32(16, msg.dy, true);
  dv.setFloat32(20, msg.magnify, true);
  dv.setFloat64(24, msg.tsMs, true);
  return buf;
}

function encodeKey(ev, down, isMac) {
  const codeBytes = textEncoder.encode(typeof ev.code === "string" ? ev.code : "");
  const keyBytes = textEncoder.encode(typeof ev.key === "string" ? ev.key : "");
  if (codeBytes.byteLength > MAX_KEY_BYTES || keyBytes.byteLength > MAX_KEY_BYTES) {
    return null;
  }
  let flags = 0;
  if (down) flags |= KEY_FLAG_DOWN;
  if (ev.repeat) flags |= KEY_FLAG_REPEAT;
  if (hasAltGraph(ev)) flags |= KEY_FLAG_ALTGRAPH;
  if (isMac) flags |= KEY_FLAG_ISMAC;
  if (isComposingKey(ev)) flags |= KEY_FLAG_COMPOSING;

  const location = clampFinite(ev.location, 0, 3, 0) | 0;
  const total = 16 + codeBytes.byteLength + keyBytes.byteLength;
  const buf = new ArrayBuffer(total);
  const dv = new DataView(buf);
  dv.setUint8(0, MSG_KEY);
  dv.setUint8(1, flags);
  dv.setUint8(2, modsFromEvent(ev));
  dv.setUint8(3, location);
  dv.setUint8(4, codeBytes.byteLength);
  dv.setUint8(5, keyBytes.byteLength);
  dv.setUint16(6, 0, true);
  dv.setFloat64(8, eventTimestampMs(ev), true);
  const out = new Uint8Array(buf);
  out.set(codeBytes, 16);
  out.set(keyBytes, 16 + codeBytes.byteLength);
  return buf;
}

function encodeFocus(focused) {
  const buf = new ArrayBuffer(2);
  const dv = new DataView(buf);
  dv.setUint8(0, MSG_FOCUS);
  dv.setUint8(1, focused ? 1 : 0);
  return buf;
}

function encodeVisibility(docVisible) {
  const buf = new ArrayBuffer(2);
  const dv = new DataView(buf);
  dv.setUint8(0, MSG_VISIBILITY);
  dv.setUint8(1, docVisible ? 1 : 0);
  return buf;
}

function encodeAppearance(dark, reducedMotion) {
  const buf = new ArrayBuffer(3);
  const dv = new DataView(buf);
  dv.setUint8(0, MSG_APPEARANCE);
  dv.setUint8(1, dark ? 1 : 0);
  dv.setUint8(2, reducedMotion ? 1 : 0);
  return buf;
}

function encodePageLifecycle(phase, docVisible) {
  const buf = new ArrayBuffer(3);
  const dv = new DataView(buf);
  dv.setUint8(0, MSG_PAGE_LIFECYCLE);
  dv.setUint8(1, phase);
  dv.setUint8(2, docVisible ? 1 : 0);
  return buf;
}

function sameGeom(a, b) {
  return (
    a !== null &&
    b !== null &&
    a.width === b.width &&
    a.height === b.height &&
    a.scale === b.scale &&
    a.physWidth === b.physWidth &&
    a.physHeight === b.physHeight
  );
}

export function createHostController(env = {}) {
  const win = env.win ?? (typeof window !== "undefined" ? window : null);
  const doc = env.doc ?? (typeof document !== "undefined" ? document : null);
  const isMac = detectIsMac(env, win);
  const createWorker =
    env.createWorker ??
    (() => new Worker(new URL("./worker.mjs", import.meta.url), { type: "module" }));
  const createResizeObserver =
    env.createResizeObserver ??
    (typeof ResizeObserver !== "undefined" ? (cb) => new ResizeObserver(cb) : null);
  const onTerminated = typeof env.onTerminated === "function" ? env.onTerminated : null;

  let fatalShown = false;
  let finalized = false;
  let lastGeom = null;
  let canvas = env.canvas ?? null;
  let container = env.container ?? (doc ? doc.body : null);
  let worker = null;
  let inputAbortCtrl = null;
  let resizeObserver = null;
  let darkMql = null;
  let motionMql = null;
  let activeDpr = 0;
  let activeDprMql = null;
  let errorNode = null;

  // Main-thread input gating, unidirectional SyncPolicy copy, and capture state (SSOT row 8).
  let canvasVisible = false;
  let windowFocused = false;
  let pageSuspended = false;
  let syncPolicyBits = 0;
  let appliedPolicyGen = 0;
  const activeCapturedPointers = new Map();
  const fallbackActivePointers = new Set();
  const physicalCtrlKeys = new Set();
  let safariGestureActive = false;
  let safariLastScale = 1;
  let safariGestureEndedAt = 0;

  function queryMedia(query) {
    if (!win || typeof win.matchMedia !== "function") return null;
    try {
      return win.matchMedia(query);
    } catch {
      return null;
    }
  }

  function readCanvasRect() {
    if (canvas && typeof canvas.getBoundingClientRect === "function") {
      const r = canvas.getBoundingClientRect();
      return {
        left: typeof r?.left === "number" && Number.isFinite(r.left) ? r.left : 0,
        top: typeof r?.top === "number" && Number.isFinite(r.top) ? r.top : 0,
        width: typeof r?.width === "number" && Number.isFinite(r.width) ? r.width : 0,
        height: typeof r?.height === "number" && Number.isFinite(r.height) ? r.height : 0,
      };
    }
    return { left: 0, top: 0, width: 0, height: 0 };
  }

  function sampleCanvasGeometry() {
    const dpr = win ? win.devicePixelRatio : 1;
    const rect = readCanvasRect();
    return normalizeGeometry(rect.width, rect.height, dpr);
  }

  function sampleInitGeometry() {
    const fromCanvas = sampleCanvasGeometry();
    if (fromCanvas !== null) return fromCanvas;
    const dpr = win ? win.devicePixelRatio : 1;
    const fromWin = win ? normalizeGeometry(win.innerWidth, win.innerHeight, dpr) : null;
    if (fromWin !== null) return fromWin;
    return normalizeGeometry(1, 1, 1);
  }

  function sendControl(buf) {
    if (finalized || fatalShown || !worker || !buf) return;
    worker.postMessage(buf, [buf]);
  }

  function canAcceptPointerOrWheel() {
    return !finalized && !fatalShown && canvasVisible && !pageSuspended;
  }

  function canHandleKeyboard(ev) {
    if (finalized || fatalShown || !canvasVisible || !windowFocused || pageSuspended) {
      return false;
    }
    if (doc && doc.visibilityState !== "visible") return false;
    if (doc && typeof doc.hasFocus === "function" && !doc.hasFocus()) return false;
    if (ev && !isCanvasKeyboardTarget(ev.target, canvas, win, doc)) return false;
    return true;
  }

  function releaseAllPointersAndGestures() {
    const capturedIDs = Array.from(activeCapturedPointers.keys());
    activeCapturedPointers.clear();
    fallbackActivePointers.clear();
    physicalCtrlKeys.clear();
    safariGestureActive = false;
    safariLastScale = 1;
    safariGestureEndedAt = 0;
    if (canvas && typeof canvas.releasePointerCapture === "function") {
      for (let i = 0; i < capturedIDs.length; i += 1) {
        try {
          canvas.releasePointerCapture(capturedIDs[i]);
        } catch {
          // Ignore stale capture release errors during teardown.
        }
      }
    }
  }

  function applySyncPolicy(bits, gen) {
    if (typeof gen !== "number" || !Number.isSafeInteger(gen) || gen <= appliedPolicyGen) {
      return;
    }
    appliedPolicyGen = gen;
    syncPolicyBits = Number(bits) & SYNC_POLICY_VALID_MASK;
  }

  function detachInputs() {
    activeDprMql = null;
    releaseAllPointersAndGestures();
    canvasVisible = false;
    windowFocused = false;
    pageSuspended = false;
    syncPolicyBits = 0;
    if (inputAbortCtrl) {
      inputAbortCtrl.abort();
      inputAbortCtrl = null;
    }
    if (resizeObserver) {
      try {
        resizeObserver.disconnect();
      } catch {
        // Ignore observer teardown errors.
      }
      resizeObserver = null;
    }
  }

  function finalize(code, errorMsg) {
    if (finalized) return;
    finalized = true;
    detachInputs();
    if (worker) {
      const w = worker;
      worker = null;
      w.onmessage = null;
      w.onerror = null;
      try {
        w.terminate();
      } catch {
        // Ignore worker termination errors.
      }
    }
    if (onTerminated) {
      onTerminated({ code, error: errorMsg, fatalShown });
    }
  }

  function mountFatal(title, message) {
    if (fatalShown) return;
    fatalShown = true;
    detachInputs();
    if (canvas) {
      canvas.style.visibility = "hidden";
      canvas.style.pointerEvents = "none";
      if (typeof canvas.remove === "function") {
        canvas.remove();
      }
    }
    if (!doc || typeof doc.createElement !== "function") return;
    const root = doc.createElement("div");
    root.setAttribute("role", "alert");
    root.setAttribute("aria-live", "assertive");
    root.setAttribute("tabindex", "-1");
    root.style.boxSizing = "border-box";
    root.style.padding = "24px";
    root.style.fontFamily = "system-ui, sans-serif";
    root.style.maxWidth = "640px";
    root.style.margin = "48px auto";

    const heading = doc.createElement("h1");
    heading.textContent = String(title ?? "Error");
    const body = doc.createElement("p");
    body.textContent = String(message ?? "");
    root.appendChild(heading);
    root.appendChild(body);

    const target = container || doc.body;
    if (target && typeof target.appendChild === "function") {
      target.appendChild(root);
    }
    errorNode = root;
    if (typeof root.focus === "function") {
      root.focus({ preventScroll: true });
    }
  }

  function handleResize() {
    if (finalized || fatalShown) return;
    const next = sampleCanvasGeometry();
    if (next === null || sameGeom(lastGeom, next)) return;
    lastGeom = next;
    sendControl(encodeResize(next));
  }

  function isOutsideCanvas(x, y, rect) {
    const w = rect.width > 0 ? rect.width : (lastGeom ? lastGeom.width : 0);
    const h = rect.height > 0 ? rect.height : (lastGeom ? lastGeom.height : 0);
    if (w <= 0 || h <= 0) return false;
    return x < 0 || y < 0 || x >= w || y >= h;
  }

  function buildPointerMessage(ev, phase, rect, override = null) {
    const pType = override ? override.pType : pointerTypeCode(ev.pointerType);
    const x = override
      ? override.x
      : clampFinite((Number(ev.clientX) || 0) - rect.left, -MAX_INPUT_COORD, MAX_INPUT_COORD, 0);
    const y = override
      ? override.y
      : clampFinite((Number(ev.clientY) || 0) - rect.top, -MAX_INPUT_COORD, MAX_INPUT_COORD, 0);
    const rawButtons = override ? 0 : (typeof ev.buttons === "number" && Number.isFinite(ev.buttons) ? Math.trunc(ev.buttons) : 0);
    const rawButton = override ? -1 : ev.button;
    const isEraser = !override && pType === PTR_PEN && (rawButton === 5 || (rawButtons & 32) !== 0);
    let buttons = pointerButtonsMask(rawButtons);
    if (!override && pType === PTR_PEN && (rawButtons & 32) !== 0) {
      buttons |= 1;
    }
    const wantsButton = phase === PTR_DOWN || phase === PTR_UP || (phase === PTR_MOVE && buttons !== 0);
    let button = 0;
    if (wantsButton) {
      button = (!override && pType === PTR_PEN && rawButton === 5) ? 1 : pointerButtonCode(rawButton);
    }
    const isMouse = pType === PTR_MOUSE;
    return {
      phase,
      pType,
      flags: isEraser ? PTR_FLAG_ERASER : 0,
      button,
      buttons,
      mods: modsFromEvent(ev),
      pointerID: override ? override.pointerID : (Number(ev.pointerId) || 0) | 0,
      x,
      y,
      pressure: (override || isMouse) ? 0 : clampFinite(ev.pressure, 0, 1, 0),
      tiltX: override ? 0 : clampFinite(ev.tiltX, -90, 90, 0),
      tiltY: override ? 0 : clampFinite(ev.tiltY, -90, 90, 0),
      twist: override ? 0 : normalizeTwist(ev.twist),
      contactW: (override || isMouse) ? 0 : clampFinite(ev.width, 0, MAX_CONTACT_SIZE, 0),
      contactH: (override || isMouse) ? 0 : clampFinite(ev.height, 0, MAX_CONTACT_SIZE, 0),
      tsMs: eventTimestampMs(ev),
    };
  }

  function handlePointerDown(ev) {
    if (!canAcceptPointerOrWheel()) return;
    if (doc && doc.activeElement !== canvas && canvas && typeof canvas.focus === "function") {
      canvas.focus({ preventScroll: true });
    }
    handleResize();
    const rect = readCanvasRect();
    const msg = buildPointerMessage(ev, PTR_DOWN, rect);
    const id = msg.pointerID;
    if (canvas && typeof canvas.setPointerCapture === "function") {
      try {
        canvas.setPointerCapture(id);
        activeCapturedPointers.set(id, { pointerType: msg.pType, x: msg.x, y: msg.y });
        fallbackActivePointers.delete(id);
      } catch {
        fallbackActivePointers.add(id);
      }
    } else {
      fallbackActivePointers.add(id);
    }
    sendControl(encodePointer(msg));
  }

  function handlePointerMove(ev) {
    if (!canAcceptPointerOrWheel()) return;
    handleResize();
    const rect = readCanvasRect();
    const msg = buildPointerMessage(ev, PTR_MOVE, rect);
    const id = msg.pointerID;
    const cap = activeCapturedPointers.get(id);
    if (cap) {
      cap.x = msg.x;
      cap.y = msg.y;
    }
    let emitLeave = false;
    if (fallbackActivePointers.has(id) && msg.pType !== PTR_TOUCH && msg.buttons === 0) {
      fallbackActivePointers.delete(id);
      emitLeave = isOutsideCanvas(msg.x, msg.y, rect);
    }
    sendControl(encodePointer(msg));
    if (emitLeave) {
      sendControl(encodePointer(buildPointerMessage(ev, PTR_LEAVE, rect)));
    }
  }

  function handlePointerUp(ev) {
    if (!canAcceptPointerOrWheel()) return;
    handleResize();
    const rect = readCanvasRect();
    const msg = buildPointerMessage(ev, PTR_UP, rect);
    const id = msg.pointerID;
    const isFinalUp = msg.buttons === 0 || msg.pType === PTR_TOUCH;
    activeCapturedPointers.delete(id);
    if (isFinalUp) {
      fallbackActivePointers.delete(id);
      if (canvas && typeof canvas.releasePointerCapture === "function") {
        try {
          canvas.releasePointerCapture(id);
        } catch {
          // Ignore already-released capture.
        }
      }
    } else {
      fallbackActivePointers.add(id);
    }
    sendControl(encodePointer(msg));
    if (isFinalUp && msg.pType !== PTR_TOUCH && isOutsideCanvas(msg.x, msg.y, rect)) {
      sendControl(encodePointer(buildPointerMessage(ev, PTR_LEAVE, rect)));
    }
  }

  function handlePointerCancel(ev) {
    if (!canAcceptPointerOrWheel()) return;
    handleResize();
    const rect = readCanvasRect();
    const msg = buildPointerMessage(ev, PTR_CANCEL, rect);
    activeCapturedPointers.delete(msg.pointerID);
    fallbackActivePointers.delete(msg.pointerID);
    sendControl(encodePointer(msg));
  }

  function handleLostPointerCapture(ev) {
    const id = (Number(ev?.pointerId) || 0) | 0;
    const entry = activeCapturedPointers.get(id);
    if (!entry) return;
    activeCapturedPointers.delete(id);
    handleResize();
    const rect = readCanvasRect();
    const override = { pointerID: id, pType: entry.pointerType, x: entry.x, y: entry.y };
    sendControl(encodePointer(buildPointerMessage(ev, PTR_CANCEL, rect, override)));
    if (entry.pointerType === PTR_MOUSE && isOutsideCanvas(entry.x, entry.y, rect)) {
      sendControl(encodePointer(buildPointerMessage(ev, PTR_LEAVE, rect, override)));
    }
  }

  function handlePointerLeave(ev) {
    if (!canAcceptPointerOrWheel()) return;
    const id = (Number(ev?.pointerId) || 0) | 0;
    if (activeCapturedPointers.has(id) || fallbackActivePointers.has(id)) return;
    handleResize();
    const rect = readCanvasRect();
    sendControl(encodePointer(buildPointerMessage(ev, PTR_LEAVE, rect)));
  }

  function handleWheel(ev) {
    if (!canAcceptPointerOrWheel()) return;
    if (typeof ev.preventDefault === "function") ev.preventDefault();
    handleResize();
    const rect = readCanvasRect();
    const x = clampFinite((Number(ev.clientX) || 0) - rect.left, -MAX_INPUT_COORD, MAX_INPUT_COORD, 0);
    const y = clampFinite((Number(ev.clientY) || 0) - rect.top, -MAX_INPUT_COORD, MAX_INPUT_COORD, 0);
    let unitX = 1;
    let unitY = 1;
    if (ev.deltaMode === 1) {
      unitX = SCROLL_LINE_PX;
      unitY = SCROLL_LINE_PX;
    } else if (ev.deltaMode === 2) {
      unitX = Math.max(1, (lastGeom ? lastGeom.width : rect.width) || 400);
      unitY = Math.max(1, (lastGeom ? lastGeom.height : rect.height) || 400);
    }
    const dx = clampFinite((Number(ev.deltaX) || 0) * unitX, -MAX_INPUT_DELTA, MAX_INPUT_DELTA, 0);
    const dy = clampFinite((Number(ev.deltaY) || 0) * unitY, -MAX_INPUT_DELTA, MAX_INPUT_DELTA, 0);
    const tsMs = eventTimestampMs(ev);

    if (!ev.ctrlKey && physicalCtrlKeys.size > 0) {
      physicalCtrlKeys.clear();
    }
    if (ev.ctrlKey && !hasAltGraph(ev) && physicalCtrlKeys.size === 0) {
      const sinceEnd = Number(ev.timeStamp) - safariGestureEndedAt;
      if (safariGestureActive || (safariGestureEndedAt > 0 && sinceEnd >= 0 && sinceEnd <= SAFARI_GESTURE_DEDUP_MS)) {
        return;
      }
      const expArg = clampFinite(-dy * 0.01, -10, 10, 0);
      const magnify = clampFinite(Math.exp(expArg) - 1, -0.9, 10, 0);
      if (magnify === 0) return;
      sendControl(encodeScroll({
        phase: SCROLL_NO_PHASE,
        precise: true,
        pinch: true,
        mods: modsFromEvent(ev) & ~MOD_CTRL,
        x,
        y,
        dx: 0,
        dy: 0,
        magnify,
        tsMs,
      }));
      return;
    }

    if (dx === 0 && dy === 0) return;
    sendControl(encodeScroll({
      phase: SCROLL_NO_PHASE,
      precise: false,
      pinch: false,
      mods: modsFromEvent(ev),
      x,
      y,
      dx,
      dy,
      magnify: 0,
      tsMs,
    }));
  }

  function handleGestureStart(ev) {
    if (!canAcceptPointerOrWheel()) return;
    if (typeof ev.preventDefault === "function") ev.preventDefault();
    handleResize();
    const rect = readCanvasRect();
    safariGestureEndedAt = 0;
    safariGestureActive = true;
    safariLastScale = typeof ev.scale === "number" && Number.isFinite(ev.scale) && ev.scale > 0 ? ev.scale : 1;
    sendControl(encodeScroll({
      phase: SCROLL_BEGIN,
      precise: true,
      pinch: true,
      mods: modsFromEvent(ev),
      x: clampFinite((Number(ev.clientX) || 0) - rect.left, -MAX_INPUT_COORD, MAX_INPUT_COORD, 0),
      y: clampFinite((Number(ev.clientY) || 0) - rect.top, -MAX_INPUT_COORD, MAX_INPUT_COORD, 0),
      dx: 0,
      dy: 0,
      magnify: 0,
      tsMs: eventTimestampMs(ev),
    }));
  }

  function handleGestureChange(ev) {
    if (!canAcceptPointerOrWheel()) return;
    if (typeof ev.preventDefault === "function") ev.preventDefault();
    if (!safariGestureActive || typeof ev.scale !== "number" || !Number.isFinite(ev.scale) || ev.scale <= 0) {
      return;
    }
    const magnify = clampFinite(ev.scale / safariLastScale - 1, -0.9, 10, 0);
    if (magnify === 0) return;
    safariLastScale = ev.scale;
    handleResize();
    const rect = readCanvasRect();
    sendControl(encodeScroll({
      phase: SCROLL_UPDATE,
      precise: true,
      pinch: true,
      mods: modsFromEvent(ev),
      x: clampFinite((Number(ev.clientX) || 0) - rect.left, -MAX_INPUT_COORD, MAX_INPUT_COORD, 0),
      y: clampFinite((Number(ev.clientY) || 0) - rect.top, -MAX_INPUT_COORD, MAX_INPUT_COORD, 0),
      dx: 0,
      dy: 0,
      magnify,
      tsMs: eventTimestampMs(ev),
    }));
  }

  function handleGestureEnd(ev) {
    if (!canAcceptPointerOrWheel()) return;
    if (typeof ev.preventDefault === "function") ev.preventDefault();
    if (!safariGestureActive) return;
    safariGestureActive = false;
    safariGestureEndedAt = typeof ev.timeStamp === "number" && Number.isFinite(ev.timeStamp) ? ev.timeStamp : 0;
    handleResize();
    const rect = readCanvasRect();
    sendControl(encodeScroll({
      phase: SCROLL_END,
      precise: true,
      pinch: true,
      mods: modsFromEvent(ev),
      x: clampFinite((Number(ev.clientX) || 0) - rect.left, -MAX_INPUT_COORD, MAX_INPUT_COORD, 0),
      y: clampFinite((Number(ev.clientY) || 0) - rect.top, -MAX_INPUT_COORD, MAX_INPUT_COORD, 0),
      dx: 0,
      dy: 0,
      magnify: 0,
      tsMs: eventTimestampMs(ev),
    }));
  }

  function trackPhysicalCtrl(ev, down) {
    const code = typeof ev?.code === "string" ? ev.code : "";
    const isCtrlKey = ev?.key === "Control" || code === "ControlLeft" || code === "ControlRight";
    if (isCtrlKey) {
      if (down) {
        physicalCtrlKeys.add(code || "Control");
      } else {
        physicalCtrlKeys.delete(code || "Control");
        if (!ev?.ctrlKey) physicalCtrlKeys.clear();
      }
      return;
    }
    if (!ev?.ctrlKey && physicalCtrlKeys.size > 0) {
      physicalCtrlKeys.clear();
    }
  }

  function handleKeyDown(ev) {
    trackPhysicalCtrl(ev, true);
    if (!canHandleKeyboard(ev)) return;
    if (shouldPreventKeyDefault(ev, syncPolicyBits, isMac) && typeof ev.preventDefault === "function") {
      ev.preventDefault();
    }
    sendControl(encodeKey(ev, true, isMac));
  }

  function handleKeyUp(ev) {
    trackPhysicalCtrl(ev, false);
    if (!canHandleKeyboard(ev)) return;
    sendControl(encodeKey(ev, false, isMac));
  }

  function handleAuxMouseDefault(ev) {
    if (!finalized && !fatalShown && canvasVisible && (ev?.button === 1 || ev?.button === 3 || ev?.button === 4)) {
      if (typeof ev.preventDefault === "function") ev.preventDefault();
    }
  }

  function watchDPR(signal) {
    if (finalized || fatalShown || !signal || signal.aborted) return;
    const curDpr = win && Number.isFinite(win.devicePixelRatio) && win.devicePixelRatio > 0
      ? win.devicePixelRatio
      : 1;
    activeDpr = curDpr;
    const mql = queryMedia(`(resolution: ${curDpr}dppx)`);
    activeDprMql = mql;
    if (!mql || typeof mql.addEventListener !== "function") return;
    mql.addEventListener(
      "change",
      () => {
        if (finalized || fatalShown || signal.aborted) return;
        const nextDpr = win && Number.isFinite(win.devicePixelRatio) && win.devicePixelRatio > 0
          ? win.devicePixelRatio
          : 1;
        if (nextDpr !== activeDpr) {
          handleResize();
        }
        watchDPR(signal);
      },
      { once: true, signal },
    );
  }

  function bindCanvasInputs(signal) {
    if (!canvas || typeof canvas.addEventListener !== "function") return;
    canvas.addEventListener("focus", () => {
      if (finalized || fatalShown) return;
      const hasDocFocus = typeof doc?.hasFocus === "function" ? doc.hasFocus() : true;
      if (hasDocFocus && !windowFocused) {
        windowFocused = true;
        sendControl(encodeFocus(true));
      }
    }, { signal });
    canvas.addEventListener("pointerdown", handlePointerDown, { signal });
    canvas.addEventListener("pointermove", handlePointerMove, { signal });
    canvas.addEventListener("pointerup", handlePointerUp, { signal });
    canvas.addEventListener("pointercancel", handlePointerCancel, { signal });
    canvas.addEventListener("pointerleave", handlePointerLeave, { signal });
    canvas.addEventListener("lostpointercapture", handleLostPointerCapture, { signal });
    canvas.addEventListener("mousedown", handleAuxMouseDefault, { signal });
    canvas.addEventListener("auxclick", handleAuxMouseDefault, { signal });
    canvas.addEventListener("wheel", handleWheel, { passive: false, signal });
    canvas.addEventListener("gesturestart", handleGestureStart, { passive: false, signal });
    canvas.addEventListener("gesturechange", handleGestureChange, { passive: false, signal });
    canvas.addEventListener("gestureend", handleGestureEnd, { passive: false, signal });
    canvas.addEventListener("contextmenu", (ev) => {
      if (!finalized && !fatalShown && canvasVisible && typeof ev?.preventDefault === "function") {
        ev.preventDefault();
      }
    }, { signal });
  }

  function bindWindowInputs(signal) {
    if (!win || typeof win.addEventListener !== "function") return;
    win.addEventListener("focus", () => {
      windowFocused = true;
      sendControl(encodeFocus(true));
    }, { signal });
    win.addEventListener("blur", () => {
      windowFocused = false;
      releaseAllPointersAndGestures();
      sendControl(encodeFocus(false));
    }, { signal });
    win.addEventListener(
      "pagehide",
      (ev) => {
        const persisted = Boolean(ev && ev.persisted);
        if (persisted) pageSuspended = true;
        windowFocused = false;
        releaseAllPointersAndGestures();
        const phase = persisted ? LIFECYCLE_SUSPEND : LIFECYCLE_UNLOAD;
        sendControl(encodePageLifecycle(phase, false));
      },
      { signal },
    );
    win.addEventListener(
      "pageshow",
      (ev) => {
        if (!ev || !ev.persisted) return;
        pageSuspended = false;
        const focusedNow = Boolean(doc && (typeof doc.hasFocus === "function" ? doc.hasFocus() : true));
        windowFocused = focusedNow;
        const visible = Boolean(doc && doc.visibilityState === "visible");
        sendControl(encodePageLifecycle(LIFECYCLE_RESUME, visible));
        sendControl(encodeFocus(focusedNow));
      },
      { signal },
    );
    win.addEventListener("keydown", handleKeyDown, { signal });
    win.addEventListener("keyup", handleKeyUp, { signal });
    win.addEventListener("pointermove", (ev) => {
      if (ev && fallbackActivePointers.has((Number(ev.pointerId) || 0) | 0) && ev.target !== canvas) {
        handlePointerMove(ev);
      }
    }, { signal });
    win.addEventListener("pointerup", (ev) => {
      if (ev && fallbackActivePointers.has((Number(ev.pointerId) || 0) | 0) && ev.target !== canvas) {
        handlePointerUp(ev);
      }
    }, { signal });
    win.addEventListener("pointercancel", (ev) => {
      if (ev && fallbackActivePointers.has((Number(ev.pointerId) || 0) | 0) && ev.target !== canvas) {
        handlePointerCancel(ev);
      }
    }, { signal });
  }

  function bindInputs() {
    inputAbortCtrl = new AbortController();
    const { signal } = inputAbortCtrl;

    if (createResizeObserver && canvas) {
      resizeObserver = createResizeObserver(() => handleResize());
      resizeObserver.observe(canvas);
    }
    watchDPR(signal);
    bindCanvasInputs(signal);
    bindWindowInputs(signal);

    if (doc && typeof doc.addEventListener === "function") {
      doc.addEventListener(
        "visibilitychange",
        () => {
          const visible = doc.visibilityState === "visible";
          if (!visible) releaseAllPointersAndGestures();
          sendControl(encodeVisibility(visible));
        },
        { signal },
      );
      doc.addEventListener(
        "selectstart",
        (ev) => {
          if ((activeCapturedPointers.size > 0 || fallbackActivePointers.size > 0) && typeof ev?.preventDefault === "function") {
            ev.preventDefault();
          }
        },
        { signal },
      );
    }

    const sendAppearance = () => {
      sendControl(
        encodeAppearance(Boolean(darkMql?.matches), Boolean(motionMql?.matches)),
      );
    };
    if (darkMql && typeof darkMql.addEventListener === "function") {
      darkMql.addEventListener("change", sendAppearance, { signal });
    }
    if (motionMql && typeof motionMql.addEventListener === "function") {
      motionMql.addEventListener("change", sendAppearance, { signal });
    }
  }

  function applyVisible(visible) {
    if (fatalShown || !canvas) return;
    canvasVisible = visible;
    if (!visible) releaseAllPointersAndGestures();
    canvas.style.visibility = visible ? "visible" : "hidden";
    canvas.style.pointerEvents = visible ? "auto" : "none";
  }

  function handleWorkerMessage(ev) {
    const msg = ev && ev.data ? ev.data : {};
    switch (msg.type) {
      case "setTitle":
        if (!fatalShown && doc) doc.title = String(msg.title ?? "");
        break;
      case "setCursor":
        if (!fatalShown && canvas) canvas.style.cursor = String(msg.cursor ?? "default");
        break;
      case "setVisible":
        applyVisible(Boolean(msg.visible));
        break;
      case "focus":
        if (!fatalShown && canvas && typeof canvas.focus === "function") {
          canvas.focus({ preventScroll: true });
        }
        break;
      case "setSyncPolicy":
        if (!fatalShown) applySyncPolicy(msg.bits, msg.gen);
        break;
      case "showFatal":
        mountFatal(msg.title, msg.message);
        break;
      case "terminated":
        finalize(Number(msg.code) || 0, String(msg.error ?? ""));
        break;
      default:
        break;
    }
  }

  function applyCanvasInputStyles(el) {
    el.style.touchAction = "none";
    el.style.userSelect = "none";
    el.style.webkitUserSelect = "none";
  }

  function ensureCanvas() {
    if (canvas) {
      applyCanvasInputStyles(canvas);
      if (typeof canvas.getAttribute === "function" && canvas.getAttribute("tabindex") == null) {
        canvas.setAttribute("tabindex", "0");
      }
      return canvas;
    }
    canvas = doc.createElement("canvas");
    canvas.setAttribute("tabindex", "0");
    canvas.style.display = "block";
    canvas.style.width = "100%";
    canvas.style.height = "100%";
    applyCanvasInputStyles(canvas);
    // Hidden initially to prevent Hidden:true first-paint flicker while keeping layout bounds measurable.
    canvas.style.visibility = "hidden";
    canvas.style.pointerEvents = "none";
    const target = container || doc.body;
    if (target && typeof target.appendChild === "function") {
      target.appendChild(canvas);
    }
    return canvas;
  }

  function start() {
    ensureCanvas();
    darkMql = queryMedia("(prefers-color-scheme: dark)");
    motionMql = queryMedia("(prefers-reduced-motion: reduce)");

    const initGeom = sampleInitGeometry();
    lastGeom = initGeom;
    const focused = Boolean(doc && typeof doc.hasFocus === "function" && doc.hasFocus());
    windowFocused = focused;
    const initState = {
      width: initGeom.width,
      height: initGeom.height,
      scale: initGeom.scale,
      physWidth: initGeom.physWidth,
      physHeight: initGeom.physHeight,
      focused,
      docVisible: Boolean(doc && doc.visibilityState === "visible"),
      dark: Boolean(darkMql?.matches),
      reducedMotion: Boolean(motionMql?.matches),
    };

    const offscreen = canvas.transferControlToOffscreen();
    worker = createWorker();
    worker.onmessage = handleWorkerMessage;
    worker.onerror = (ev) => {
      finalize(1, ev && ev.message ? String(ev.message) : "worker error");
    };
    worker.postMessage({ type: "init", canvas: offscreen, state: initState }, [offscreen]);

    bindInputs();
  }

  return {
    start,
    finalize,
    handleResize,
    getState() {
      return {
        fatalShown,
        finalized,
        lastGeom,
        hasErrorNode: errorNode !== null,
        appliedPolicyGen,
        syncPolicyBits,
        canvasVisible,
        windowFocused,
        pageSuspended,
        capturedCount: activeCapturedPointers.size,
        fallbackCount: fallbackActivePointers.size,
      };
    },
  };
}

if (typeof window !== "undefined" && typeof document !== "undefined") {
  const boot = () => {
    const ctrl = createHostController();
    globalThis.__ambiHostController = ctrl;
    ctrl.start();
  };
  if (document.readyState === "loading") {
    document.addEventListener("DOMContentLoaded", boot, { once: true });
  } else {
    boot();
  }
}
