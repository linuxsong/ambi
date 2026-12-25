// Main-thread ES module host shell for ADR-084 stage 2A-1.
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
const MAX_TEXT_PAYLOAD_BYTES = 61440;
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
const MSG_TEXT_PREEDIT = 9;
const MSG_TEXT_COMMIT = 10;

const KEY_HEADER_SIZE = 24;
const TEXT_PREEDIT_HEADER_SIZE = 24;
const TEXT_COMMIT_HEADER_SIZE = 24;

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
const KEY_FLAG_TEXT_BRIDGE_ACTIVE = 0x20;

const MOD_SHIFT = 1;
const MOD_CTRL = 2;
const MOD_ALT = 4;
const MOD_CMD = 8;

const SYNC_POLICY_KEY_CAPTURE = 0x01;
const SYNC_POLICY_VALID_MASK = 0x01;

const BRIDGE_OFF = 0;
const BRIDGE_ACTIVE = 1;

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
const BRIDGE_CONTROL_KEYS = new Set([
  "Tab",
  "ArrowLeft",
  "ArrowRight",
  "ArrowUp",
  "ArrowDown",
  "Left",
  "Right",
  "Up",
  "Down",
  "Home",
  "End",
  "PageUp",
  "PageDown",
  "Backspace",
  "Delete",
  "Del",
  "Insert",
  "Enter",
]);
const TEXTAREA_ALLOWED_INPUT_TYPES = new Set([
  "insertText",
  "insertCompositionText",
  "insertReplacementText",
  "insertFromComposition",
  "deleteCompositionText",
  "insertFromDictation",
]);
const ISOLATED_MODIFIER_KEYS = new Set(["Shift", "Control", "Alt", "Meta", "AltGraph"]);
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

function isCanvasKeyboardTarget(target, canvas, win, doc, isOwnTextNode = null) {
  if (isOwnTextNode && isOwnTextNode(target)) return true;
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

export function isPlainPrintableKey(ev, isMac) {
  let k = typeof ev?.key === "string" ? ev.key : "";
  if (k === "Spacebar") k = " ";
  if (k.length === 0) return false;
  const cp = k.codePointAt(0);
  if (cp === undefined || k.length !== (cp > 0xffff ? 2 : 1)) return false;
  if ((cp >= 0xd800 && cp <= 0xdfff) || cp < 0x20 || (cp >= 0x7f && cp < 0xa0)) {
    return false;
  }
  const mods = modsFromEvent(ev);
  const mask = isMac ? (MOD_CTRL | MOD_CMD) : (MOD_CTRL | MOD_ALT | MOD_CMD);
  return (mods & mask) === 0;
}

export function truncateUTF8Bytes(raw, maxBytes) {
  const s = typeof raw === "string" ? raw : String(raw ?? "");
  if (maxBytes <= 0 || s.length === 0) return "";
  if (s.length * 3 <= maxBytes) return s;
  let used = 0;
  let out = "";
  for (const ch of s) {
    const cp = ch.codePointAt(0);
    const bytes = cp <= 0x7f ? 1 : cp <= 0x7ff ? 2 : cp <= 0xffff ? 3 : 4;
    if (used + bytes > maxBytes) break;
    used += bytes;
    out += ch;
  }
  return out;
}

function isClipboardShortcut(ev, letter) {
  return ((letter === "c" || letter === "v" || letter === "x") && !ev.shiftKey) ||
    (letter === "v" && Boolean(ev.shiftKey));
}

function isBrowserKeepShortcut(ev, key, code, letter, mod, altMod, isMac, allowClipboard = true) {
  if (FIXED_ALLOW_KEYS.has(key)) return true;
  if (mod && !ev.altKey && !altMod) {
    if (allowClipboard && isClipboardShortcut(ev, letter)) return true;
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

export function shouldPreventKeyDefault(ev, syncPolicyBits, isMac, bridgeActive = false, bridgeComposing = false) {
  if (!ev || isComposingKey(ev) || bridgeComposing) return false;
  if ((syncPolicyBits & SYNC_POLICY_KEY_CAPTURE) !== 0) return true;

  const key = typeof ev.key === "string" ? ev.key : "";
  const code = typeof ev.code === "string" ? ev.code : "";
  const mods = modsFromEvent(ev);
  const mod = isMac ? (mods & MOD_CMD) !== 0 : (mods & MOD_CTRL) !== 0;
  const altMod = (mods & MOD_ALT) !== 0;
  const letter = shortcutLetter(ev, isMac);

  if (!bridgeActive) {
    if (isBrowserKeepShortcut(ev, key, code, letter, mod, altMod, isMac, true)) return false;
    if (!mod && !altMod && !ev.altKey && NAV_PREVENT_KEYS.has(key)) return true;
    if (isHistoryShortcut(ev, key, isMac)) return true;
    if (mod && !ev.altKey && !altMod && APP_PREVENT_LETTERS.has(letter)) return true;
    return false;
  }

  if (isBrowserKeepShortcut(ev, key, code, letter, mod, altMod, isMac, false)) return false;
  if (BRIDGE_CONTROL_KEYS.has(key) || code === "NumpadEnter") return true;
  if (mod && !ev.altKey && !altMod && isClipboardShortcut(ev, letter)) return true;
  const cmdMask = isMac ? (MOD_CTRL | MOD_CMD) : (MOD_CTRL | MOD_ALT | MOD_CMD);
  return (mods & cmdMask) !== 0;
}

function isBridgeOwnedKeyDown(ev, syncPolicyBits, isMac, bridgeActive, bridgeComposing) {
  if (!bridgeActive || bridgeComposing || isComposingKey(ev)) return false;
  if ((syncPolicyBits & SYNC_POLICY_KEY_CAPTURE) !== 0) return false;
  if (shouldPreventKeyDefault(ev, syncPolicyBits, isMac, true, false)) return false;
  return isPlainPrintableKey(ev, isMac);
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

function writeSafeU64(dv, offset, value) {
  const lo = value >>> 0;
  const hi = Math.floor(value / 0x100000000);
  dv.setUint32(offset, lo, true);
  dv.setUint32(offset + 4, hi, true);
}

function encodeKey(ev, down, isMac, bridgeMeta = null) {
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

  let keySeq = 0;
  let sessionGen = 0;
  if (bridgeMeta && down && (flags & KEY_FLAG_COMPOSING) === 0 && bridgeMeta.keySeq >= 1 && bridgeMeta.sessionGen >= 1) {
    flags |= KEY_FLAG_TEXT_BRIDGE_ACTIVE;
    keySeq = bridgeMeta.keySeq & 0xffff;
    sessionGen = bridgeMeta.sessionGen;
  }

  const location = clampFinite(ev.location, 0, 3, 0) | 0;
  const total = KEY_HEADER_SIZE + codeBytes.byteLength + keyBytes.byteLength;
  const buf = new ArrayBuffer(total);
  const dv = new DataView(buf);
  dv.setUint8(0, MSG_KEY);
  dv.setUint8(1, flags);
  dv.setUint8(2, modsFromEvent(ev));
  dv.setUint8(3, location);
  dv.setUint8(4, codeBytes.byteLength);
  dv.setUint8(5, keyBytes.byteLength);
  dv.setUint16(6, keySeq, true);
  dv.setFloat64(8, eventTimestampMs(ev), true);
  writeSafeU64(dv, 16, sessionGen);
  const out = new Uint8Array(buf);
  out.set(codeBytes, KEY_HEADER_SIZE);
  out.set(keyBytes, KEY_HEADER_SIZE + codeBytes.byteLength);
  return buf;
}

function encodeTextPreedit(sessionGen, rawCaretU16, rawText, tsMs) {
  const truncated = truncateUTF8Bytes(rawText, MAX_TEXT_PAYLOAD_BYTES);
  let caretU16 = truncated.length === 0
    ? 0
    : (clampFinite(rawCaretU16, 0, truncated.length, truncated.length) | 0);
  if (truncated.length > 0 && caretU16 > 0 && caretU16 < truncated.length) {
    const ch = truncated.charCodeAt(caretU16);
    if (ch >= 0xdc00 && ch <= 0xdfff) caretU16 -= 1;
  }
  const textBytes = textEncoder.encode(truncated);
  const buf = new ArrayBuffer(TEXT_PREEDIT_HEADER_SIZE + textBytes.byteLength);
  const dv = new DataView(buf);
  dv.setUint8(0, MSG_TEXT_PREEDIT);
  dv.setUint8(1, 0);
  dv.setUint16(2, textBytes.byteLength, true);
  dv.setUint32(4, caretU16, true);
  writeSafeU64(dv, 8, sessionGen);
  dv.setFloat64(16, tsMs, true);
  new Uint8Array(buf).set(textBytes, TEXT_PREEDIT_HEADER_SIZE);
  return buf;
}

function encodeTextCommit(sessionGen, originKeySeq, rawText, tsMs) {
  const truncated = truncateUTF8Bytes(rawText, MAX_TEXT_PAYLOAD_BYTES);
  if (truncated.length === 0) return null;
  const textBytes = textEncoder.encode(truncated);
  const buf = new ArrayBuffer(TEXT_COMMIT_HEADER_SIZE + textBytes.byteLength);
  const dv = new DataView(buf);
  dv.setUint8(0, MSG_TEXT_COMMIT);
  dv.setUint8(1, 0);
  dv.setUint16(2, textBytes.byteLength, true);
  dv.setUint16(4, originKeySeq & 0xffff, true);
  dv.setUint16(6, 0, true);
  writeSafeU64(dv, 8, sessionGen);
  dv.setFloat64(16, tsMs, true);
  new Uint8Array(buf).set(textBytes, TEXT_COMMIT_HEADER_SIZE);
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

function makeDOMRect(win, x, y, w, h) {
  if (win && typeof win.DOMRect === "function") {
    return new win.DOMRect(x, y, w, h);
  }
  return { x, y, width: w, height: h };
}

function applyTextareaStyles(el) {
  el.setAttribute("aria-hidden", "true");
  el.setAttribute("tabindex", "-1");
  el.setAttribute("autocapitalize", "off");
  el.setAttribute("autocomplete", "off");
  el.setAttribute("autocorrect", "off");
  el.setAttribute("spellcheck", "false");
  el.style.position = "fixed";
  el.style.opacity = "0";
  el.style.pointerEvents = "none";
  el.style.margin = "0";
  el.style.padding = "0";
  el.style.border = "0";
  el.style.outline = "none";
  el.style.resize = "none";
  el.style.overflow = "hidden";
  el.style.background = "transparent";
  el.style.color = "transparent";
  el.style.caretColor = "transparent";
  el.style.fontSize = "16px";
  el.style.zIndex = "0";
}

function createTextBridge(deps) {
  const {
    win,
    doc,
    getCanvas,
    getContainer,
    readCanvasRect,
    forceTextarea,
    sendControl,
    clearPendingKey,
    consumePendingKey,
    withInternalFocusTransfer,
    shouldAutoFocus,
    canRestoreCanvasFocus,
  } = deps;

  const canvas0 = getCanvas();
  const backend = (!forceTextarea && win && typeof win.EditContext === "function" && canvas0 && "editContext" in canvas0)
    ? "editcontext"
    : "textarea";

  // SSOT row 5: rebuilt per sessionGen with a dedicated AbortController.
  let state = BRIDGE_OFF;
  let sessionGen = 0;
  let composing = false;
  let lastSnap = null;
  const suppressedComposingCodes = new Set();
  let editContext = null;
  let textarea = null;
  let bridgeAbortCtrl = null;

  function abortSession() {
    if (bridgeAbortCtrl) {
      bridgeAbortCtrl.abort();
      bridgeAbortCtrl = null;
    }
    composing = false;
    suppressedComposingCodes.clear();
  }

  function clearEditContextValue(ec) {
    const raw = String(ec.text ?? "");
    if (raw.length > 0 && typeof ec.updateText === "function") {
      ec.updateText(0, raw.length, "");
    }
    if (typeof ec.updateSelection === "function") {
      ec.updateSelection(0, 0);
    }
  }

  function destroyEditContext() {
    if (!editContext) return;
    const old = editContext;
    editContext = null;
    const c = getCanvas();
    try {
      clearEditContextValue(old);
    } catch {
      // Ignore value-clear errors on detached EditContext instances.
    }
    if (c && c.editContext === old) {
      try {
        c.editContext = null;
      } catch {
        // Ignore teardown errors on detached canvases.
      }
    }
  }

  function destroyTextarea(restoreCanvasFocus) {
    if (!textarea) return;
    const old = textarea;
    textarea = null;
    const c = getCanvas();
    const hadFocus = Boolean(doc && doc.activeElement === old);
    withInternalFocusTransfer(() => {
      if (restoreCanvasFocus && hadFocus && canRestoreCanvasFocus() && c && typeof c.focus === "function") {
        c.focus({ preventScroll: true });
      }
      old.value = "";
      old.disabled = true;
      if (typeof old.remove === "function") {
        old.remove();
      }
    });
  }

  function resolveBounds(snap) {
    const rect = readCanvasRect();
    const useCaret = snap.caretH > 0;
    const x = rect.left + (useCaret ? snap.caretX : snap.x);
    const y = rect.top + (useCaret ? snap.caretY : snap.y);
    const w = useCaret ? 1 : Math.max(1, snap.w);
    const h = Math.max(1, useCaret ? snap.caretH : snap.h);
    return {
      control: { x: rect.left + snap.x, y: rect.top + snap.y, w: Math.max(1, snap.w), h: Math.max(1, snap.h) },
      caret: { x, y, w, h },
    };
  }

  function positionTextarea(el, snap) {
    const { caret } = resolveBounds(snap);
    const vw = Number.isFinite(win?.innerWidth) && win.innerWidth > 0 ? win.innerWidth : Math.max(1, caret.x + caret.w);
    const vh = Number.isFinite(win?.innerHeight) && win.innerHeight > 0 ? win.innerHeight : Math.max(1, caret.y + caret.h);
    const left = clamp(caret.x, 0, Math.max(0, vw - 1));
    const top = clamp(caret.y, 0, Math.max(0, vh - 1));
    const width = Math.max(1, Math.min(caret.w, Math.max(1, vw - left)));
    const height = Math.max(1, Math.min(caret.h, Math.max(1, vh - top)));
    el.style.left = `${left}px`;
    el.style.top = `${top}px`;
    el.style.width = `${width}px`;
    el.style.height = `${height}px`;
  }

  function updateBounds(snap) {
    if (state !== BRIDGE_ACTIVE || !snap) return;
    if (backend === "editcontext" && editContext) {
      const { control, caret } = resolveBounds(snap);
      if (typeof editContext.updateControlBounds === "function") {
        editContext.updateControlBounds(makeDOMRect(win, control.x, control.y, control.w, control.h));
      }
      if (typeof editContext.updateSelectionBounds === "function") {
        editContext.updateSelectionBounds(makeDOMRect(win, caret.x, caret.y, caret.w, caret.h));
      }
      return;
    }
    if (backend === "textarea" && textarea) {
      textarea.enterKeyHint = snap.multiline ? "enter" : "done";
      positionTextarea(textarea, snap);
    }
  }

  function deactivate(restoreCanvasFocus) {
    abortSession();
    clearPendingKey();
    state = BRIDGE_OFF;
    lastSnap = null;
    if (backend === "editcontext") {
      destroyEditContext();
      return;
    }
    destroyTextarea(restoreCanvasFocus);
  }

  function activateEditContext(snap) {
    abortSession();
    clearPendingKey();
    destroyEditContext();

    const c = getCanvas();
    if (!c) {
      state = BRIDGE_OFF;
      lastSnap = null;
      return;
    }
    const ec = new win.EditContext({ text: "", selectionStart: 0, selectionEnd: 0 });
    const ctrl = new AbortController();
    const { signal } = ctrl;
    const activeGen = snap.sessionGen;

    ec.addEventListener("compositionstart", () => {
      if (signal.aborted || state !== BRIDGE_ACTIVE) return;
      composing = true;
      clearPendingKey();
    }, { signal });

    ec.addEventListener("textupdate", (ev) => {
      if (signal.aborted || state !== BRIDGE_ACTIVE) return;
      const raw = String(ec.text ?? "");
      if (composing) {
        const selEnd = typeof ev?.selectionEnd === "number" ? ev.selectionEnd : null;
        sendControl(encodeTextPreedit(activeGen, selEnd, raw, eventTimestampMs(ev)));
        return;
      }
      if (raw.length === 0) return;
      const origin = consumePendingKey();
      clearEditContextValue(ec);
      const buf = encodeTextCommit(activeGen, origin, raw, eventTimestampMs(ev));
      if (buf) sendControl(buf);
    }, { signal });

    ec.addEventListener("compositionend", (ev) => {
      if (signal.aborted || state !== BRIDGE_ACTIVE) return;
      composing = false;
      const finalText = String(ec.text ?? "");
      clearEditContextValue(ec);
      if (finalText.length > 0) {
        const buf = encodeTextCommit(activeGen, 0, finalText, eventTimestampMs(ev));
        if (buf) sendControl(buf);
        return;
      }
      sendControl(encodeTextPreedit(activeGen, 0, "", eventTimestampMs(ev)));
    }, { signal });

    // Sample focus ownership before replacing EditContext so transitions stay
    // aligned with the active app-owned node.
    const shouldFocus = shouldAutoFocus();
    bridgeAbortCtrl = ctrl;
    editContext = ec;
    sessionGen = activeGen;
    state = BRIDGE_ACTIVE;
    lastSnap = { ...snap };
    c.editContext = ec;
    updateBounds(snap);

    if (shouldFocus && doc?.activeElement !== c && typeof c.focus === "function") {
      withInternalFocusTransfer(() => c.focus({ preventScroll: true }));
    }
  }

  function activateTextarea(snap) {
    abortSession();
    clearPendingKey();

    if (!doc || typeof doc.createElement !== "function") {
      destroyTextarea(false);
      state = BRIDGE_OFF;
      lastSnap = null;
      return;
    }
    const oldTa = textarea;
    const nextTa = doc.createElement("textarea");
    applyTextareaStyles(nextTa);
    // Soft-keyboard hint only; physical Enter always routes through Handler.Key.
    nextTa.enterKeyHint = snap.multiline ? "enter" : "done";
    positionTextarea(nextTa, snap);
    const parent = getContainer() || doc.body;
    if (parent && typeof parent.appendChild === "function") {
      parent.appendChild(nextTa);
    }

    const ctrl = new AbortController();
    const { signal } = ctrl;
    const activeGen = snap.sessionGen;

    nextTa.addEventListener("beforeinput", (ev) => {
      if (signal.aborted || state !== BRIDGE_ACTIVE) return;
      const inputType = typeof ev?.inputType === "string" ? ev.inputType : "";
      if (!composing && !ev?.isComposing && inputType !== "" && !TEXTAREA_ALLOWED_INPUT_TYPES.has(inputType)) {
        if (typeof ev.preventDefault === "function") ev.preventDefault();
      }
    }, { signal });

    nextTa.addEventListener("compositionstart", () => {
      if (signal.aborted || state !== BRIDGE_ACTIVE) return;
      composing = true;
      clearPendingKey();
    }, { signal });

    nextTa.addEventListener("compositionupdate", (ev) => {
      if (signal.aborted || state !== BRIDGE_ACTIVE) return;
      const raw = typeof ev?.data === "string" ? ev.data : String(nextTa.value ?? "");
      sendControl(encodeTextPreedit(activeGen, null, raw, eventTimestampMs(ev)));
    }, { signal });

    nextTa.addEventListener("compositionend", (ev) => {
      if (signal.aborted || state !== BRIDGE_ACTIVE) return;
      composing = false;
      const committed = String(nextTa.value ?? "");
      nextTa.value = "";
      if (committed.length > 0) {
        const buf = encodeTextCommit(activeGen, 0, committed, eventTimestampMs(ev));
        if (buf) sendControl(buf);
        return;
      }
      sendControl(encodeTextPreedit(activeGen, 0, "", eventTimestampMs(ev)));
    }, { signal });

    nextTa.addEventListener("input", (ev) => {
      if (signal.aborted || state !== BRIDGE_ACTIVE) return;
      const raw = String(nextTa.value ?? "");
      if (composing || ev?.isComposing) {
        const selEnd = typeof nextTa.selectionEnd === "number" ? nextTa.selectionEnd : null;
        sendControl(encodeTextPreedit(activeGen, selEnd, raw, eventTimestampMs(ev)));
        return;
      }
      if (raw.length === 0) return;
      const origin = consumePendingKey();
      nextTa.value = "";
      const buf = encodeTextCommit(activeGen, origin, raw, eventTimestampMs(ev));
      if (buf) sendControl(buf);
    }, { signal });

    // Sample focus ownership while textarea still points to oldTa so switching
    // sessionGen preserves focus instead of mistaking oldTa for an external node.
    const shouldFocus = shouldAutoFocus();
    bridgeAbortCtrl = ctrl;
    textarea = nextTa;
    sessionGen = activeGen;
    state = BRIDGE_ACTIVE;
    lastSnap = { ...snap };

    // Focus the new slot before disabling/removing the old slot to avoid a
    // transient focusout bounce onto document.body.
    withInternalFocusTransfer(() => {
      if (shouldFocus && typeof nextTa.focus === "function") {
        nextTa.focus({ preventScroll: true });
      }
      if (oldTa) {
        oldTa.value = "";
        oldTa.disabled = true;
        if (typeof oldTa.remove === "function") {
          oldTa.remove();
        }
      }
    });
  }

  function applySnapshot(snap) {
    if (!snap || typeof snap.sessionGen !== "number" || !Number.isSafeInteger(snap.sessionGen) || snap.sessionGen <= 0) {
      return;
    }
    if (snap.sessionGen < sessionGen) return;
    if (snap.sessionGen === sessionGen) {
      if (!snap.active) {
        if (state !== BRIDGE_OFF) deactivate(true);
        return;
      }
      if (state === BRIDGE_ACTIVE) {
        lastSnap = { ...snap };
        updateBounds(snap);
      }
      return;
    }
    if (!snap.active) {
      sessionGen = snap.sessionGen;
      deactivate(true);
      return;
    }
    if (backend === "editcontext") {
      activateEditContext(snap);
      return;
    }
    activateTextarea(snap);
  }

  return {
    backend,
    applySnapshot,
    deactivate,
    dispose() {
      deactivate(false);
    },
    refreshBounds() {
      if (state === BRIDGE_ACTIVE && lastSnap !== null) {
        updateBounds(lastSnap);
      }
    },
    isActive: () => state === BRIDGE_ACTIVE,
    isComposing: () => composing,
    getSessionGen: () => sessionGen,
    hasTextarea: () => textarea !== null,
    isOwnNode: (el) => textarea !== null && el === textarea,
    preferredFocusNode: (fallbackCanvas) => (state === BRIDGE_ACTIVE && backend === "textarea" && textarea ? textarea : fallbackCanvas),
    recordSuppressedCode(code) {
      if (typeof code === "string" && code !== "") {
        suppressedComposingCodes.add(code);
      }
    },
    consumeSuppressedCode(code) {
      if (typeof code !== "string" || code === "") return false;
      return suppressedComposingCodes.delete(code);
    },
    clearComposingSuppression() {
      suppressedComposingCodes.clear();
    },
  };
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

  // Main-thread input gating, unidirectional SyncPolicy(bit0), and FocusArbiter (SSOT rows 2, 3, 4).
  let canvasVisible = false;
  let osWindowFocused = false;
  let windowFocused = false;
  let internalFocusTransfer = 0;
  let pageSuspended = false;
  let syncPolicyBits = 0;
  let appliedPolicyGen = 0;
  let nextKeySeq = 0;
  let pendingKeySeq = 0;
  let pendingKeyCode = "";
  const activeCapturedPointers = new Map();
  const fallbackActivePointers = new Set();
  const physicalCtrlKeys = new Set();
  let safariGestureActive = false;
  let safariLastScale = 1;
  let safariGestureEndedAt = 0;

  let textBridge = null;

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

  function clearPendingKey() {
    pendingKeySeq = 0;
    pendingKeyCode = "";
  }

  function allocateKeySeq() {
    nextKeySeq = nextKeySeq >= 65535 ? 1 : nextKeySeq + 1;
    return nextKeySeq;
  }

  function consumePendingKey() {
    const seq = pendingKeySeq;
    clearPendingKey();
    return seq;
  }

  function withInternalFocusTransfer(fn) {
    internalFocusTransfer += 1;
    try {
      fn();
    } finally {
      internalFocusTransfer -= 1;
    }
  }

  function isAppOwnedFocusTarget(el) {
    if (el == null || el === canvas) return true;
    if (textBridge && textBridge.isOwnNode(el)) return true;
    return doc != null && (el === doc.body || el === doc.documentElement);
  }

  function syncFocusState(overrideTarget = undefined, forceEmit = false) {
    if (finalized || fatalShown) return;
    const activeEl = overrideTarget !== undefined ? overrideTarget : (doc ? doc.activeElement : null);
    const nextFocused = osWindowFocused && isAppOwnedFocusTarget(activeEl);
    const changed = nextFocused !== windowFocused;
    windowFocused = nextFocused;
    if (!nextFocused && changed) {
      releaseAllPointersAndGestures();
      clearPendingKey();
      textBridge?.clearComposingSuppression();
    }
    if (changed || forceEmit) {
      sendControl(encodeFocus(nextFocused));
    }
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
    if (ev && !isCanvasKeyboardTarget(ev.target, canvas, win, doc, (el) => Boolean(textBridge?.isOwnNode(el)))) {
      return false;
    }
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
    clearPendingKey();
    textBridge?.dispose();
    canvasVisible = false;
    osWindowFocused = false;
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
    textBridge?.refreshBounds();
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
    clearPendingKey();
    const target = textBridge ? textBridge.preferredFocusNode(canvas) : canvas;
    if (doc && doc.activeElement !== target && target && typeof target.focus === "function") {
      target.focus({ preventScroll: true });
      if (typeof doc.hasFocus === "function") {
        osWindowFocused = doc.hasFocus();
      }
      syncFocusState();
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
    const bridgeTarget = textBridge?.isActive() ? textBridge.preferredFocusNode(canvas) : null;
    const bridgeActive = Boolean(
      bridgeTarget &&
      (!doc || doc.activeElement === bridgeTarget) &&
      (ev?.target == null || ev.target === bridgeTarget),
    );
    const bridgeComposing = bridgeActive && Boolean(textBridge?.isComposing());
    const composingNow = isComposingKey(ev) || bridgeComposing;
    if (bridgeActive && composingNow) {
      textBridge.recordSuppressedCode(ev?.code);
      return;
    }
    textBridge?.consumeSuppressedCode(ev?.code);
    const prevent = shouldPreventKeyDefault(ev, syncPolicyBits, isMac, bridgeActive, bridgeComposing);
    if (prevent && typeof ev.preventDefault === "function") {
      ev.preventDefault();
    }
    const bridgeOwned = isBridgeOwnedKeyDown(ev, syncPolicyBits, isMac, bridgeActive, bridgeComposing);
    const bridgeMeta = bridgeOwned
      ? { keySeq: allocateKeySeq(), sessionGen: textBridge.getSessionGen() }
      : null;
    const buf = encodeKey(ev, true, isMac, bridgeMeta);
    if (!buf) return;
    if (bridgeMeta) {
      pendingKeySeq = bridgeMeta.keySeq;
      pendingKeyCode = typeof ev?.code === "string" ? ev.code : "";
    } else if (!ISOLATED_MODIFIER_KEYS.has(typeof ev?.key === "string" ? ev.key : "")) {
      clearPendingKey();
    }
    sendControl(buf);
  }

  function handleKeyUp(ev) {
    trackPhysicalCtrl(ev, false);
    if (!canHandleKeyboard(ev)) return;
    const code = typeof ev?.code === "string" ? ev.code : "";
    if (pendingKeySeq !== 0 && code === pendingKeyCode) {
      clearPendingKey();
    }
    if (textBridge?.consumeSuppressedCode(code)) {
      return;
    }
    sendControl(encodeKey(ev, false, isMac, null));
  }

  function handleCanvasMouseDown(ev) {
    if (!finalized && !fatalShown && canvasVisible && textBridge?.isOwnNode(doc?.activeElement)) {
      if (typeof ev?.preventDefault === "function") ev.preventDefault();
      return;
    }
    handleAuxMouseDefault(ev);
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
    canvas.addEventListener("pointerdown", handlePointerDown, { signal });
    canvas.addEventListener("pointermove", handlePointerMove, { signal });
    canvas.addEventListener("pointerup", handlePointerUp, { signal });
    canvas.addEventListener("pointercancel", handlePointerCancel, { signal });
    canvas.addEventListener("pointerleave", handlePointerLeave, { signal });
    canvas.addEventListener("lostpointercapture", handleLostPointerCapture, { signal });
    canvas.addEventListener("mousedown", handleCanvasMouseDown, { signal });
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
      osWindowFocused = true;
      syncFocusState();
    }, { signal });
    win.addEventListener("blur", () => {
      osWindowFocused = false;
      syncFocusState();
    }, { signal });
    win.addEventListener(
      "pagehide",
      (ev) => {
        const persisted = Boolean(ev && ev.persisted);
        if (persisted) pageSuspended = true;
        osWindowFocused = false;
        windowFocused = false;
        releaseAllPointersAndGestures();
        clearPendingKey();
        textBridge?.deactivate(false);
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
        osWindowFocused = Boolean(doc && (typeof doc.hasFocus === "function" ? doc.hasFocus() : true));
        const visible = Boolean(doc && doc.visibilityState === "visible");
        sendControl(encodePageLifecycle(LIFECYCLE_RESUME, visible));
        syncFocusState(undefined, true);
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
        "focusin",
        (ev) => {
          if (internalFocusTransfer > 0) return;
          if (typeof doc.hasFocus === "function") osWindowFocused = doc.hasFocus();
          if (!finalized && !fatalShown && canvasVisible && osWindowFocused && ev?.target === canvas && textBridge?.isActive()) {
            const preferred = textBridge.preferredFocusNode(canvas);
            if (preferred && preferred !== canvas && typeof preferred.focus === "function") {
              withInternalFocusTransfer(() => preferred.focus({ preventScroll: true }));
              syncFocusState(preferred);
              return;
            }
          }
          syncFocusState(ev?.target !== undefined ? ev.target : undefined);
        },
        { signal },
      );
      doc.addEventListener(
        "focusout",
        (ev) => {
          if (internalFocusTransfer > 0) return;
          if (ev && ev.relatedTarget != null) {
            syncFocusState(ev.relatedTarget);
            return;
          }
          syncFocusState();
        },
        { signal },
      );
      doc.addEventListener(
        "visibilitychange",
        () => {
          const visible = doc.visibilityState === "visible";
          if (!visible) {
            releaseAllPointersAndGestures();
            clearPendingKey();
            textBridge?.clearComposingSuppression();
          }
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
    if (!visible) {
      releaseAllPointersAndGestures();
      clearPendingKey();
      textBridge?.deactivate(false);
    }
    canvas.style.visibility = visible ? "visible" : "hidden";
    canvas.style.pointerEvents = visible ? "auto" : "none";
    if (visible) {
      if (doc && typeof doc.hasFocus === "function") {
        osWindowFocused = doc.hasFocus();
      }
      syncFocusState();
    }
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
      case "focus": {
        const target = textBridge ? textBridge.preferredFocusNode(canvas) : canvas;
        if (!fatalShown && target && typeof target.focus === "function") {
          target.focus({ preventScroll: true });
          if (doc && typeof doc.hasFocus === "function") {
            osWindowFocused = doc.hasFocus();
          }
          syncFocusState();
        }
        break;
      }
      case "setSyncPolicy":
        if (!fatalShown) applySyncPolicy(msg.bits, msg.gen);
        break;
      case "setTextInput":
        if (!fatalShown && !(pageSuspended && msg.active)) textBridge?.applySnapshot(msg);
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
    textBridge = createTextBridge({
      win,
      doc,
      getCanvas: () => canvas,
      getContainer: () => container,
      readCanvasRect,
      forceTextarea: Boolean(env.forceTextarea),
      sendControl,
      clearPendingKey,
      consumePendingKey,
      withInternalFocusTransfer,
      shouldAutoFocus: () => !finalized && !fatalShown && canvasVisible && osWindowFocused && isAppOwnedFocusTarget(doc ? doc.activeElement : null),
      canRestoreCanvasFocus: () => !finalized && !fatalShown && canvasVisible && osWindowFocused,
    });
    darkMql = queryMedia("(prefers-color-scheme: dark)");
    motionMql = queryMedia("(prefers-reduced-motion: reduce)");

    const initGeom = sampleInitGeometry();
    lastGeom = initGeom;
    osWindowFocused = Boolean(doc && typeof doc.hasFocus === "function" && doc.hasFocus());
    const focused = osWindowFocused && isAppOwnedFocusTarget(doc ? doc.activeElement : null);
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
        osWindowFocused,
        windowFocused,
        pageSuspended,
        capturedCount: activeCapturedPointers.size,
        fallbackCount: fallbackActivePointers.size,
        textBridgeBackend: textBridge ? textBridge.backend : "",
        textBridgeActive: Boolean(textBridge?.isActive()),
        textBridgeSessionGen: textBridge ? textBridge.getSessionGen() : 0,
        textBridgeComposing: Boolean(textBridge?.isComposing()),
        hasTextarea: Boolean(textBridge?.hasTextarea()),
        pendingKeySeq,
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
