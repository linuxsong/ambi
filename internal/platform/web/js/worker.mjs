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
const MAX_LOCALE_PAYLOAD_BYTES = 4096;
const MAX_LOCALE_LANGUAGES = 32;
const MAX_LOCALE_TAG_BYTES = 128;
const MAX_LOCALE_SEP_BYTES = 16;
const MIN_TEXT_SCALE = 0.5;
const MAX_TEXT_SCALE = 4.0;
const MAX_SAFE_JS_INT_HI = 0x001fffff;
const MAX_SAFE_JS_INT = Number.MAX_SAFE_INTEGER;

const MAX_WORKER_FILES = 64;
const MAX_FILE_CHUNK_BYTES = 256 * 1024;
const FILE_ERR_NONE = 0;
const FILE_ERR_DATA_TOO_LARGE = 5;
const FILE_ERR_CLOSED = 6;
const FILE_ERR_IO = 7;

const OPEN_URL_ERR_NONE = 0;
const OPEN_URL_ERR_ABORTED = 1;
const OPEN_URL_ERR_UNAVAILABLE = 2;
const OPEN_URL_ERR_INVALID = 3;
const OPEN_URL_ERR_UNSUPPORTED = 4;

const MAX_AGENT_QUEUE_LEN = 256;
const MAX_AGENT_CLOSE_QUEUE_LEN = 64;
const MAX_AGENT_LINE_BYTES = 16 * 1024 * 1024;
const MAX_AGENT_SESSION_QUEUE_BYTES = 16 * 1024 * 1024;
const MAX_AGENT_QUEUE_BYTES = 64 * 1024 * 1024;
const MAX_AGENT_OUTBOUND_BYTES = 64 * 1024 * 1024;

const MAX_HOST_QUEUE_LEN = 256;
const MAX_HOST_QUEUE_BYTES = 256 * 1024;
const MAX_HOST_ID_BYTES = 256;
const MAX_HOST_URL_BYTES = 8192;
const MAX_HOST_MESSAGE_BYTES = MAX_TEXT_PAYLOAD_BYTES;
const HOST_EVENT_LOAD = 1;
const HOST_EVENT_MESSAGE = 4;
const HOST_EVENT_FOCUS_IN = 5;
const HOST_EVENT_FOCUS_OUT = 6;
const VALID_HOST_COMMANDS = new Set(["navigate", "postMessage", "close"]);
const VALID_HOST_EVENT_KINDS = new Set([HOST_EVENT_LOAD, HOST_EVENT_MESSAGE, HOST_EVENT_FOCUS_IN, HOST_EVENT_FOCUS_OUT]);

const GLYPH_STATUS_READY = 0;
const GLYPH_STATUS_NO_INK = 2;
const GLYPH_STATUS_TOO_LARGE = 3;
const GLYPH_STATUS_REJECTED = 4;
const GLYPH_MAX_DIMENSION = 1024;
const GLYPH_MAX_COORD = 1 << 20;
const GLYPH_INITIAL_PAD = 8;
const GLYPH_RETRY_PAD = 32;
const GLYPH_GENERIC_FAMILIES = new Map([
  ["serif", "serif"],
  ["sans-serif", "sans-serif"],
  ["monospace", "monospace"],
  ["cursive", "cursive"],
  ["fantasy", "fantasy"],
  ["system-ui", "system-ui"],
  ["ui-serif", "ui-serif"],
  ["ui-sans-serif", "ui-sans-serif"],
  ["ui-monospace", "ui-monospace"],
  ["ui-rounded", "ui-rounded"],
  ["emoji", "emoji"],
  ["math", "math"],
  ["fangsong", "fangsong"],
  ["-apple-system", "-apple-system"],
  ["blinkmacsystemfont", "BlinkMacSystemFont"],
]);
const GLYPH_LANG_FAMILIES = {
  hans: ["PingFang SC", "Hiragino Sans GB", "Microsoft YaHei UI", "Noto Sans CJK SC"],
  hant: ["PingFang TC", "Microsoft JhengHei UI", "Noto Sans CJK TC"],
  hk: ["PingFang HK", "Noto Sans CJK HK"],
  ja: ["Hiragino Kaku Gothic ProN", "Yu Gothic UI", "Noto Sans CJK JP"],
  ko: ["Apple SD Gothic Neo", "Malgun Gothic", "Noto Sans CJK KR"],
};
const GLYPH_EMOJI_FAMILIES = ["Apple Color Emoji", "Segoe UI Emoji", "Noto Color Emoji"];

function utf8ByteLength(str) {
  let bytes = 0;
  for (let i = 0; i < str.length; i += 1) {
    const code = str.charCodeAt(i);
    if (code < 0x80) {
      bytes += 1;
    } else if (code < 0x800) {
      bytes += 2;
    } else if (code >= 0xd800 && code <= 0xdbff) {
      if (i + 1 < str.length) {
        const next = str.charCodeAt(i + 1);
        if (next >= 0xdc00 && next <= 0xdfff) {
          bytes += 4;
          i += 1;
          continue;
        }
      }
      bytes += 3;
    } else {
      bytes += 3;
    }
  }
  return bytes;
}

function isUTF8WithinLimit(str, limit) {
  if (typeof str !== "string" || str.length > limit) return false;
  if (str.length * 3 <= limit) return true;
  return utf8ByteLength(str) <= limit;
}

function hasLoneSurrogate(str) {
  for (let i = 0; i < str.length; i += 1) {
    const code = str.charCodeAt(i);
    if (code >= 0xd800 && code <= 0xdbff) {
      if (i + 1 >= str.length) return true;
      const next = str.charCodeAt(i + 1);
      if (next < 0xdc00 || next > 0xdfff) return true;
      i += 1;
      continue;
    }
    if (code >= 0xdc00 && code <= 0xdfff) return true;
  }
  return false;
}

function isWellFormedUTF8WithinLimit(str, limit) {
  if (typeof str !== "string" || str.length > limit) return false;
  const wellFormed = typeof str.isWellFormed === "function" ? str.isWellFormed() : !hasLoneSurrogate(str);
  if (!wellFormed) return false;
  if (str.length * 3 <= limit) return true;
  return utf8ByteLength(str) <= limit;
}

const CLIP_RESULT_QUEUE_MAX = 64;
const CLIP_RESULT_QUEUE_MAX_BYTES = 112 * 1024 * 1024;
const CLIP_RESULT_PLACEHOLDER_EXTRA = 96;
const CLIP_RESULT_BURST_MAX = 4;
const PASTE_QUEUE_MAX = 4;
const PASTE_QUEUE_MAX_BYTES = 112 * 1024 * 1024;
const MAX_CLIP_IMAGE_BYTES = 64 * 1024 * 1024;
const MAX_CLIP_DATA_BYTES = 16 * 1024 * 1024;
const CLIP_PLACEHOLDER_BYTES = 64;

const CLIP_ERR_NONE = 0;
const CLIP_ERR_UNAVAILABLE = 1;
const CLIP_ERR_DATA_TOO_LARGE = 2;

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
const MSG_SYSTEM_PREFS = 11;
const MSG_LOCALE = 12;
const MSG_AX_ACTIVATE = 13;
const MSG_AX_ACTION = 14;
const MSG_AX_SET_VALUE = 15;
const MSG_DISPLAY = 16;
const LIFECYCLE_SUSPEND = 1;
const LIFECYCLE_RESUME = 2;
const LIFECYCLE_UNLOAD = 3;
const LIFECYCLE_PAYLOAD_SIZE = 8;

const KEY_HEADER_SIZE = 24;
const TEXT_PREEDIT_HEADER_SIZE = 24;
const TEXT_COMMIT_HEADER_SIZE = 24;
const TEXT_COMMIT_FLAG_FROM_COMPOSITION = 1;
const SYSTEM_PREFS_PAYLOAD_SIZE = 6;
const LOCALE_HEADER_SIZE = 16;
const AX_ACTIVATE_PAYLOAD_SIZE = 2;
const AX_ACTION_PAYLOAD_SIZE = 16;
const AX_SET_VALUE_HEADER_SIZE = 16;
const DISPLAY_PAYLOAD_SIZE = 12;
const DISPLAY_FLAGS_VALID_MASK = 0x01;
const MAX_COLOR_GAMUT = 2;
const MAX_AX_VALUE_BYTES = MAX_TEXT_PAYLOAD_BYTES;
const AX_ACTION_CLICK = 1;
const AX_ACTION_DECREMENT = 6;
const SYSTEM_PREFS_VALID_MASK = 0x1f;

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
const utf8Encoder = new TextEncoder();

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

function isValidSystemPrefsPacket(u8) {
  if (u8.byteLength !== SYSTEM_PREFS_PAYLOAD_SIZE || u8[0] !== MSG_SYSTEM_PREFS) {
    return false;
  }
  if ((u8[1] & ~SYSTEM_PREFS_VALID_MASK) !== 0) {
    return false;
  }
  const dv = new DataView(u8.buffer, u8.byteOffset, u8.byteLength);
  const scale = dv.getFloat32(2, true);
  return isFiniteRange(scale, MIN_TEXT_SCALE, MAX_TEXT_SCALE);
}

function isValidDisplayPacket(u8) {
  if (u8.byteLength !== DISPLAY_PAYLOAD_SIZE || u8[0] !== MSG_DISPLAY) {
    return false;
  }
  if ((u8[1] & ~DISPLAY_FLAGS_VALID_MASK) !== 0 || u8[2] > MAX_COLOR_GAMUT || u8[3] !== 0) {
    return false;
  }
  const dv = new DataView(u8.buffer, u8.byteOffset, u8.byteLength);
  const screenW = dv.getFloat32(4, true);
  const screenH = dv.getFloat32(8, true);
  return isFiniteRange(screenW, 0, MAX_LOGICAL) && isFiniteRange(screenH, 0, MAX_LOGICAL);
}

function isValidBCP47Basic(s) {
  if (typeof s !== "string" || s.length === 0 || s.length > MAX_LOCALE_TAG_BYTES) {
    return false;
  }
  let segLen = 0;
  let segIdx = 0;
  for (let i = 0; i < s.length; i += 1) {
    const ch = s.charCodeAt(i);
    if (ch === 45) {
      if (segLen === 0) return false;
      segLen = 0;
      segIdx += 1;
      continue;
    }
    const isAlpha = (ch >= 65 && ch <= 90) || (ch >= 97 && ch <= 122);
    const isDigit = ch >= 48 && ch <= 57;
    if (segIdx === 0 && !isAlpha) return false;
    if (!isAlpha && !isDigit) return false;
    segLen += 1;
    if (segLen > 8) return false;
  }
  return segLen > 0;
}

function isValidLocaleSep(s) {
  if (typeof s !== "string") return false;
  if (utf8Encoder.encode(s).byteLength > MAX_LOCALE_SEP_BYTES) return false;
  for (const ch of s) {
    const cp = ch.codePointAt(0);
    if (cp < 0x20 || (cp >= 0x7f && cp < 0xa0)) return false;
  }
  return true;
}

function isValidGroupingWire(kind, count, repeatLast, u8, sizesOffset) {
  if (kind === 0 || kind === 1) {
    if (count !== 0 || repeatLast !== 0) return false;
    for (let i = 0; i < 8; i += 1) {
      if (u8[sizesOffset + i] !== 0) return false;
    }
    return true;
  }
  if (kind === 2) {
    if (count < 1 || count > 8) return false;
    for (let i = 0; i < count; i += 1) {
      const sz = u8[sizesOffset + i];
      if (sz < 1 || sz > 9) return false;
    }
    for (let i = count; i < 8; i += 1) {
      if (u8[sizesOffset + i] !== 0) return false;
    }
    return true;
  }
  return false;
}

function readLocaleLenStr(u8, pos, maxBytes) {
  if (u8.byteLength - pos < 2) return null;
  const dv = new DataView(u8.buffer, u8.byteOffset + pos, 2);
  const len = dv.getUint16(0, true);
  if (len > maxBytes || u8.byteLength - pos - 2 < len) return null;
  try {
    const str = utf8Decoder.decode(u8.subarray(pos + 2, pos + 2 + len));
    return { str, nextPos: pos + 2 + len };
  } catch {
    return null;
  }
}

function isValidLocalePacket(u8, pos) {
  const rem = u8.byteLength - pos;
  if (rem < LOCALE_HEADER_SIZE) return 0;
  const kind = u8[pos + 3];
  const count = u8[pos + 4];
  const repeatLast = u8[pos + 5];
  const hourCycle = u8[pos + 1];
  const firstWeekday = u8[pos + 2];
  const dv = new DataView(u8.buffer, u8.byteOffset + pos, LOCALE_HEADER_SIZE);
  const langCount = dv.getUint16(14, true);
  if (
    (hourCycle !== 0 && hourCycle !== 12 && hourCycle !== 24) ||
    firstWeekday > 7 ||
    !isValidBoolByte(repeatLast) ||
    !isValidGroupingWire(kind, count, repeatLast, u8, pos + 6) ||
    langCount > MAX_LOCALE_LANGUAGES
  ) {
    return 0;
  }
  let cur = pos + LOCALE_HEADER_SIZE;
  const reg = readLocaleLenStr(u8, cur, MAX_LOCALE_TAG_BYTES);
  if (!reg || (reg.str !== "" && !isValidBCP47Basic(reg.str))) return 0;
  cur = reg.nextPos;
  const dec = readLocaleLenStr(u8, cur, MAX_LOCALE_SEP_BYTES);
  if (!dec || !isValidLocaleSep(dec.str)) return 0;
  cur = dec.nextPos;
  const grp = readLocaleLenStr(u8, cur, MAX_LOCALE_SEP_BYTES);
  if (!grp || !isValidLocaleSep(grp.str)) return 0;
  cur = grp.nextPos;
  for (let i = 0; i < langCount; i += 1) {
    const lang = readLocaleLenStr(u8, cur, MAX_LOCALE_TAG_BYTES);
    if (!lang || !isValidBCP47Basic(lang.str)) return 0;
    cur = lang.nextPos;
  }
  const total = cur - pos;
  if (total > MAX_LOCALE_PAYLOAD_BYTES) return 0;
  return total;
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
  const flags = u8[pos + 1];
  const dv = new DataView(u8.buffer, u8.byteOffset + pos, TEXT_COMMIT_HEADER_SIZE);
  const textLen = dv.getUint16(2, true);
  const reserved2 = dv.getUint16(6, true);
  const sessionGen = readSafeU64(dv, 8);
  const tsMs = dv.getFloat64(16, true);
  if (
    (flags & ~TEXT_COMMIT_FLAG_FROM_COMPOSITION) !== 0 || reserved2 !== 0 ||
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
  if (u8.byteLength - pos < LIFECYCLE_PAYLOAD_SIZE) return false;
  const phase = u8[pos + 1];
  if (phase < LIFECYCLE_SUSPEND || phase > LIFECYCLE_UNLOAD) return false;
  if (!isValidBoolByte(u8[pos + 2]) || u8[pos + 3] !== 0) return false;
  if (phase === LIFECYCLE_RESUME) {
    const dv = new DataView(u8.buffer, u8.byteOffset + pos, LIFECYCLE_PAYLOAD_SIZE);
    if (dv.getUint32(4, true) < 1) return false;
  }
  return true;
}

function isValidAXActivatePacket(u8, pos) {
  if (u8.byteLength - pos < AX_ACTIVATE_PAYLOAD_SIZE) return 0;
  return isValidBoolByte(u8[pos + 1]) ? AX_ACTIVATE_PAYLOAD_SIZE : 0;
}

function isValidAXActionPacket(u8, pos) {
  if (u8.byteLength - pos < AX_ACTION_PAYLOAD_SIZE) return 0;
  const code = u8[pos + 1];
  if (code < AX_ACTION_CLICK || code > AX_ACTION_DECREMENT || u8[pos + 2] !== 0 || u8[pos + 3] !== 0) {
    return 0;
  }
  const dv = new DataView(u8.buffer, u8.byteOffset + pos, AX_ACTION_PAYLOAD_SIZE);
  const nodeID = dv.getUint32(4, true);
  const epoch = dv.getUint32(8, true);
  const reserved = dv.getUint32(12, true);
  if (nodeID < 1 || epoch < 1 || reserved !== 0) return 0;
  return AX_ACTION_PAYLOAD_SIZE;
}

function isValidAXSetValuePacket(u8, pos) {
  const rem = u8.byteLength - pos;
  if (rem < AX_SET_VALUE_HEADER_SIZE) return 0;
  if (u8[pos + 1] !== 0) return 0;
  const dv = new DataView(u8.buffer, u8.byteOffset + pos, AX_SET_VALUE_HEADER_SIZE);
  const valLen = dv.getUint16(2, true);
  const nodeID = dv.getUint32(4, true);
  const epoch = dv.getUint32(8, true);
  const reserved = dv.getUint32(12, true);
  if (valLen > MAX_AX_VALUE_BYTES || nodeID < 1 || epoch < 1 || reserved !== 0) {
    return 0;
  }
  const total = AX_SET_VALUE_HEADER_SIZE + valLen;
  if (rem < total) return 0;
  try {
    utf8Decoder.decode(u8.subarray(pos + AX_SET_VALUE_HEADER_SIZE, pos + total));
  } catch {
    return 0;
  }
  return total;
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
      return isValidLifecyclePacket(u8, pos) ? LIFECYCLE_PAYLOAD_SIZE : 0;
    case MSG_TEXT_PREEDIT:
      return isValidTextPreeditPacket(u8, pos);
    case MSG_TEXT_COMMIT:
      return isValidTextCommitPacket(u8, pos);
    case MSG_SYSTEM_PREFS:
      return u8.byteLength - pos >= SYSTEM_PREFS_PAYLOAD_SIZE &&
        isValidSystemPrefsPacket(u8.subarray(pos, pos + SYSTEM_PREFS_PAYLOAD_SIZE))
        ? SYSTEM_PREFS_PAYLOAD_SIZE
        : 0;
    case MSG_LOCALE:
      return isValidLocalePacket(u8, pos);
    case MSG_AX_ACTIVATE:
      return isValidAXActivatePacket(u8, pos);
    case MSG_AX_ACTION:
      return isValidAXActionPacket(u8, pos);
    case MSG_AX_SET_VALUE:
      return isValidAXSetValuePacket(u8, pos);
    case MSG_DISPLAY:
      return u8.byteLength - pos >= DISPLAY_PAYLOAD_SIZE &&
        isValidDisplayPacket(u8.subarray(pos, pos + DISPLAY_PAYLOAD_SIZE))
        ? DISPLAY_PAYLOAD_SIZE
        : 0;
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

function isPositiveSafeInt(v) {
  return typeof v === "number" && Number.isSafeInteger(v) && v >= 1;
}

function isNonNegSafeInt(v) {
  return typeof v === "number" && Number.isSafeInteger(v) && v >= 0;
}

function isValidRecoveryEpoch(v) {
  return isNonNegSafeInt(v) && v <= 0xffffffff;
}

function estimateStringBytes(s) {
  return typeof s === "string" ? utf8Encoder.encode(s).byteLength : 0;
}

function estimatePasteBytes(msg) {
  let total = estimateStringBytes(msg.text) + estimateStringBytes(msg.html);
  if (Array.isArray(msg.urls)) {
    for (let i = 0; i < msg.urls.length; i += 1) {
      total += estimateStringBytes(msg.urls[i]);
    }
  }
  const img = msg.imageBytes;
  if (img && typeof img.byteLength === "number" && img.byteLength > 0) {
    total += img.byteLength;
  }
  if (total === 0 && msg.hasText === true) {
    return CLIP_PLACEHOLDER_BYTES;
  }
  return total;
}

function estimateReadResultBytes(msg) {
  let total = estimateStringBytes(msg.text) + estimateStringBytes(msg.html);
  if (msg.imageBytes && typeof msg.imageBytes.byteLength === "number") {
    total += msg.imageBytes.byteLength;
  }
  if (Array.isArray(msg.customEntries)) {
    for (let i = 0; i < msg.customEntries.length; i += 1) {
      const b = msg.customEntries[i]?.bytes;
      if (b && typeof b.byteLength === "number") total += b.byteLength;
    }
  }
  return Math.max(CLIP_PLACEHOLDER_BYTES, total);
}

function isValidStandaloneUint8(view, wasmMemory) {
  const ab = view.buffer;
  return (
    ab instanceof ArrayBuffer &&
    ab !== wasmMemory?.buffer &&
    view.byteOffset === 0 &&
    view.byteLength === ab.byteLength
  );
}

function toIndependentUint8(raw, wasmMemory, transferSet) {
  const view = toUint8View(raw);
  if (!view || view.byteLength === 0) return null;
  let out = view;
  if (!isValidStandaloneUint8(view, wasmMemory)) {
    out = view.slice();
  }
  if (out.buffer instanceof ArrayBuffer && out.buffer !== wasmMemory?.buffer) {
    transferSet.add(out.buffer);
  }
  return out;
}

function glyphRejectedResult() {
  return { status: GLYPH_STATUS_REJECTED };
}

function glyphFiniteNumber(value) {
  return typeof value === "number" && Number.isFinite(value);
}

function glyphCSSFamily(family) {
  const canonical = GLYPH_GENERIC_FAMILIES.get(family.toLowerCase());
  if (canonical) return canonical;
  let escaped = "";
  for (let i = 0; i < family.length; i += 1) {
    const code = family.charCodeAt(i);
    const ch = family[i];
    if (code === 0) {
      escaped += "\ufffd";
    } else if (code < 32 || code === 127) {
      escaped += `\\${code.toString(16)} `;
    } else if (ch === "\\" || ch === '"') {
      escaped += `\\${ch}`;
    } else {
      escaped += ch;
    }
  }
  return `"${escaped}"`;
}

function glyphLanguageKey(lang) {
  const normalized = lang.toLowerCase();
  if (normalized === "zh-hk" || normalized.startsWith("zh-hk-")) return "hk";
  if (normalized === "zh-hant" || normalized.startsWith("zh-hant-") || normalized === "zh-tw" || normalized.startsWith("zh-tw-")) return "hant";
  if (normalized === "ja" || normalized.startsWith("ja-")) return "ja";
  if (normalized === "ko" || normalized.startsWith("ko-")) return "ko";
  if (normalized === "zh" || normalized.startsWith("zh-")) return "hans";
  return "";
}

function glyphDecimal(value) {
  const raw = String(value);
  if (!raw.includes("e")) return raw;
  const [mantissa, exponentText] = raw.split("e");
  const digits = mantissa.replace(".", "");
  return `0.${"0".repeat(-Number(exponentText) - 1)}${digits}`;
}

function glyphFont(request) {
  const style = request.style;
  const families = [];
  const seen = new Set();
  const append = (family) => {
    if (typeof family !== "string" || family.length === 0) return;
    const cssFamily = glyphCSSFamily(family);
    if (seen.has(cssFamily)) return;
    seen.add(cssFamily);
    families.push(cssFamily);
  };
  for (const family of style.fontStack) append(family);
  for (const family of GLYPH_LANG_FAMILIES[glyphLanguageKey(style.lang)] ?? []) append(family);
  if (request.colorMode === 1) {
    for (const family of GLYPH_EMOJI_FAMILIES) append(family);
  }
  append("sans-serif");
  const weight = style.weight === 0 ? 400 : Math.min(1000, Math.max(1, Math.round(style.weight)));
  const size = glyphDecimal(style.sizePx);
  return `${style.italic ? "italic " : ""}${weight} ${size}px ${families.join(", ")}`;
}

function glyphStringOffsets(text, clusterStarts) {
  if (!Array.isArray(clusterStarts) || clusterStarts.length === 0 || clusterStarts[0] !== 0) return null;
  const byteToString = new Map([[0, 0]]);
  let byteOffset = 0;
  let stringOffset = 0;
  for (const ch of text) {
    byteOffset += utf8ByteLength(ch);
    stringOffset += ch.length;
    byteToString.set(byteOffset, stringOffset);
  }
  const offsets = [0];
  for (let i = 1; i < clusterStarts.length; i += 1) {
    const start = clusterStarts[i];
    if (!Number.isSafeInteger(start) || start <= clusterStarts[i - 1] || start >= byteOffset || !byteToString.has(start)) return null;
    offsets.push(byteToString.get(start));
  }
  return offsets;
}

function normalizeGlyphRequest(request) {
  if (!request || typeof request !== "object" || typeof request.text !== "string" || request.text.length === 0) return null;
  const style = request.style;
  if (!style || !Array.isArray(style.fontStack) || !glyphFiniteNumber(style.sizePx) || style.sizePx <= 0 || style.sizePx > GLYPH_MAX_COORD) return null;
  if (!Number.isFinite(style.weight) || style.weight < 0 || typeof style.lang !== "string") return null;
  if (request.colorMode !== 0 && request.colorMode !== 1) return null;
  const offsets = glyphStringOffsets(request.text, request.clusterStarts);
  if (!offsets) return null;
  return { request, style, offsets };
}

function configureGlyphContext(context, normalized, langSupported) {
  const { request, style } = normalized;
  context.setTransform(1, 0, 0, 1, 0, 0);
  context.font = glyphFont(request);
  if (langSupported) context.lang = style.lang;
  context.textBaseline = "alphabetic";
  context.textAlign = "left";
  context.direction = request.rightToLeft ? "rtl" : "ltr";
  context.fillStyle = "#000000";
  context.globalAlpha = 1;
  context.globalCompositeOperation = "source-over";
  context.shadowColor = "rgba(0,0,0,0)";
  context.shadowBlur = 0;
  context.shadowOffsetX = 0;
  context.shadowOffsetY = 0;
  context.filter = "none";
  context.imageSmoothingEnabled = false;
}

function readGlyphMetrics(context, text, sizePx) {
  const measured = context.measureText(text);
  const fields = ["actualBoundingBoxLeft", "actualBoundingBoxRight", "actualBoundingBoxAscent", "actualBoundingBoxDescent", "width"];
  for (const field of fields) {
    if (!glyphFiniteNumber(measured[field])) return null;
  }
  if (measured.width < 0 || measured.width > GLYPH_MAX_COORD) return null;
  let ascent = measured.fontBoundingBoxAscent;
  let descent = measured.fontBoundingBoxDescent;
  if (!glyphFiniteNumber(ascent) || !glyphFiniteNumber(descent) || ascent < 0 || descent < 0 || (ascent === 0 && descent === 0)) {
    ascent = Math.max(measured.actualBoundingBoxAscent, 0.8 * sizePx);
    descent = Math.max(measured.actualBoundingBoxDescent, 0.2 * sizePx);
  }
  return {
    advance: measured.width,
    left: measured.actualBoundingBoxLeft,
    right: measured.actualBoundingBoxRight,
    actualAscent: measured.actualBoundingBoxAscent,
    actualDescent: measured.actualBoundingBoxDescent,
    ascent,
    descent,
  };
}

function measureGlyphPrefixes(context, text, offsets, advance) {
  if (offsets.length === 1) return [0, advance];
  const prefixes = [0];
  for (let i = 1; i < offsets.length; i += 1) {
    const width = context.measureText(text.slice(0, offsets[i])).width;
    if (!glyphFiniteNumber(width)) return null;
    prefixes.push(Math.min(advance, Math.max(prefixes[i - 1], width)));
  }
  prefixes.push(advance);
  return prefixes;
}

function glyphLayout(metrics, pad) {
  const drawX = Math.ceil(Math.max(0, metrics.left)) + pad;
  const drawY = Math.ceil(Math.max(0, metrics.actualAscent)) + pad;
  return {
    drawX,
    drawY,
    width: drawX + Math.ceil(Math.max(metrics.advance, metrics.right)) + pad,
    height: drawY + Math.ceil(Math.max(0, metrics.actualDescent)) + pad,
  };
}

function findGlyphInk(data, width, height) {
  let minX = width;
  let minY = height;
  let maxX = -1;
  let maxY = -1;
  for (let y = 0; y < height; y += 1) {
    for (let x = 0; x < width; x += 1) {
      if (data[(y * width + x) * 4 + 3] === 0) continue;
      minX = Math.min(minX, x);
      minY = Math.min(minY, y);
      maxX = Math.max(maxX, x);
      maxY = Math.max(maxY, y);
    }
  }
  if (maxX < 0) return null;
  return { minX, minY, maxX, maxY };
}

function drawGlyph(canvas, context, normalized, metrics, pad, langSupported) {
  const layout = glyphLayout(metrics, pad);
  if (layout.width > GLYPH_MAX_DIMENSION || layout.height > GLYPH_MAX_DIMENSION) return { tooLarge: true };
  canvas.width = layout.width;
  canvas.height = layout.height;
  configureGlyphContext(context, normalized, langSupported);
  context.fillText(normalized.request.text, layout.drawX, layout.drawY);
  const image = context.getImageData(0, 0, layout.width, layout.height);
  const ink = findGlyphInk(image.data, layout.width, layout.height);
  return { image, ink, layout, tooLarge: false };
}

function packGlyphPixels(image, ink, colorMode) {
  const width = ink.maxX - ink.minX + 1;
  const height = ink.maxY - ink.minY + 1;
  const bytesPerPixel = colorMode === 1 ? 4 : 1;
  const pixels = new Uint8Array(width * height * bytesPerPixel);
  for (let y = 0; y < height; y += 1) {
    for (let x = 0; x < width; x += 1) {
      const source = ((ink.minY + y) * image.width + ink.minX + x) * 4;
      const alpha = image.data[source + 3];
      if (colorMode === 0) {
        pixels[y * width + x] = alpha;
        continue;
      }
      const target = (y * width + x) * 4;
      for (let channel = 0; channel < 3; channel += 1) {
        pixels[target + channel] = alpha === 0 ? 0 : Math.floor((image.data[source + channel] * alpha + 127) / 255);
      }
      pixels[target + 3] = alpha;
    }
  }
  return { pixels, width, height };
}

export function createGlyphEngine(deps = {}) {
  const targetGlobal = deps.globalObj ?? globalThis;
  const Canvas = Object.prototype.hasOwnProperty.call(deps, "OffscreenCanvas") ? deps.OffscreenCanvas : targetGlobal.OffscreenCanvas;
  let capability = "unavailable";
  let canvas = null;
  let context = null;
  let langSupported = false;
  let canvasesCreated = 0;
  let redraws = 0;

  if (typeof Canvas === "function") {
    try {
      canvas = new Canvas(1, 1);
      canvasesCreated += 1;
      context = canvas.getContext("2d", { willReadFrequently: true, colorSpace: "srgb" });
      if (context) {
        const probe = context.measureText("");
        const validProbe = ["actualBoundingBoxLeft", "actualBoundingBoxRight", "actualBoundingBoxAscent", "actualBoundingBoxDescent"]
          .every((field) => glyphFiniteNumber(probe[field]));
        if (validProbe) {
          langSupported = "lang" in context;
          capability = "ready";
        }
      }
    } catch {
      if (canvas) {
        safeCall(() => { canvas.width = 0; });
        safeCall(() => { canvas.height = 0; });
      }
      canvas = null;
      context = null;
    }
  }

  function rasterize(request) {
    if (capability !== "ready") return glyphRejectedResult();
    try {
      const normalized = normalizeGlyphRequest(request);
      if (!normalized) return glyphRejectedResult();
      configureGlyphContext(context, normalized, langSupported);
      const metrics = readGlyphMetrics(context, request.text, normalized.style.sizePx);
      if (!metrics) return glyphRejectedResult();
      const prefixes = measureGlyphPrefixes(context, request.text, normalized.offsets, metrics.advance);
      if (!prefixes) return glyphRejectedResult();
      const base = {
        ascent: metrics.ascent,
        descent: metrics.descent,
        advance: metrics.advance,
        clusterPrefixes: prefixes,
        color: request.colorMode === 1,
      };
      let drawn = drawGlyph(canvas, context, normalized, metrics, GLYPH_INITIAL_PAD, langSupported);
      if (drawn.tooLarge) return { status: GLYPH_STATUS_TOO_LARGE };
      const touching = drawn.ink && (drawn.ink.minX === 0 || drawn.ink.minY === 0 || drawn.ink.maxX === drawn.layout.width - 1 || drawn.ink.maxY === drawn.layout.height - 1);
      if (touching) {
        redraws += 1;
        drawn = drawGlyph(canvas, context, normalized, metrics, GLYPH_RETRY_PAD, langSupported);
        if (drawn.tooLarge) return { status: GLYPH_STATUS_TOO_LARGE };
      }
      if (!drawn.ink) return { ...base, status: GLYPH_STATUS_NO_INK, pixels: new Uint8Array(0), width: 0, height: 0 };
      const packed = packGlyphPixels(drawn.image, drawn.ink, request.colorMode);
      return {
        ...base,
        ...packed,
        bearingX: drawn.ink.minX - drawn.layout.drawX,
        bearingY: drawn.layout.drawY - drawn.ink.minY,
        status: GLYPH_STATUS_READY,
      };
    } catch {
      return glyphRejectedResult();
    }
  }

  function dispose() {
    if (capability === "closed") return;
    capability = "closed";
    const oldCanvas = canvas;
    canvas = null;
    context = null;
    if (oldCanvas) {
      safeCall(() => { oldCanvas.width = 0; });
      safeCall(() => { oldCanvas.height = 0; });
    }
  }

  return {
    capability: () => capability,
    rasterize,
    dispose,
    getState: () => ({
      capability,
      canvasesCreated,
      canvasWidth: canvas?.width ?? 0,
      canvasHeight: canvas?.height ?? 0,
      redraws,
      langSupported,
    }),
  };
}

export function createWorkerRuntime(deps = {}) {
  const post = deps.post ?? ((msg, transfer) => (transfer && transfer.length > 0 ? postMessage(msg, transfer) : postMessage(msg)));
  const requestRAFImpl = deps.requestRAF ?? ((cb) => requestAnimationFrame(cb));
  const cancelRAFImpl = deps.cancelRAF ?? ((id) => cancelAnimationFrame(id));
  const clearTimeoutImpl = deps.clearTimeout ?? ((id) => clearTimeout(id));
  const targetGlobal = deps.globalObj ?? globalThis;
  const glyphEngine = createGlyphEngine({ globalObj: targetGlobal, ...(Object.prototype.hasOwnProperty.call(deps, "OffscreenCanvas") ? { OffscreenCanvas: deps.OffscreenCanvas } : {}) });

  // Strictly orthogonal lifecycle flags:
  // - hostDisposed gates only the platform bridge, inbox, and rAF.
  // - terminalSent gates go._resume and host.showFatal.
  let hostDisposed = false;
  let terminalSent = false;

  let callbacks = null;
  let clipboardHandler = null;
  let fileHandler = null;
  let openURLHandler = null;
  let agentHandler = null;
  let hostHandler = null;
  let fileAbortAllSent = false;
  let activeRafID = null;
  let initState = {};
  let wasmMemory = null;
  let go = null;

  const canvases = new Map();
  const activeGPUExecutors = new Set();
  const workerFiles = new Map();
  let nextWorkerFileID = 0;
  let workerFilesBeforeStop = 0;
  let sampledFilesBeforeStop = false;

  // Single-order edgeQueue carries { kind: "ctrl", u8 } and { kind: "paste", msg, bytes }
  // so TextCommit -> Paste -> Key ordering is preserved under independent quotas.
  let pendingPrefs = null;
  let pendingAppearance = null;
  let pendingLocale = null;
  let pendingDisplay = null;
  let stickyUnload = null;
  const clipResultQueue = [];
  let normalClipResultCount = 0;
  let clipResultBytes = 0;
  let clipResultBurst = 0;
  const edgeQueue = [];
  let edgeQueueBytes = 0;
  let pasteQueueCount = 0;
  let pasteQueueBytes = 0;
  const agentQueue = [];
  let agentNormalCount = 0;
  let agentCloseCount = 0;
  let agentQueueBytes = 0;
  const agentSessionBytes = new Map();
  const agentCloseSet = new Set();
  let hostEventQueueCount = 0;
  let hostEventQueueBytes = 0;
  let draining = false;
  let drainScheduled = false;

  function postWithTransfer(msg, transfer) {
    if (transfer && transfer.length > 0) {
      post(msg, transfer);
      return;
    }
    post(msg);
  }

  function clearInbox() {
    pendingPrefs = null;
    pendingAppearance = null;
    pendingLocale = null;
    pendingDisplay = null;
    stickyUnload = null;
    clipResultQueue.length = 0;
    normalClipResultCount = 0;
    clipResultBytes = 0;
    clipResultBurst = 0;
    edgeQueue.length = 0;
    edgeQueueBytes = 0;
    pasteQueueCount = 0;
    pasteQueueBytes = 0;
    agentQueue.length = 0;
    agentNormalCount = 0;
    agentCloseCount = 0;
    agentQueueBytes = 0;
    agentSessionBytes.clear();
    agentCloseSet.clear();
    hostEventQueueCount = 0;
    hostEventQueueBytes = 0;
  }

  function localStop() {
    if (hostDisposed) return;
    if (!sampledFilesBeforeStop) {
      workerFilesBeforeStop = workerFiles.size;
      sampledFilesBeforeStop = true;
    }
    hostDisposed = true;
    glyphEngine.dispose();
    callbacks = null;
    clipboardHandler = null;
    fileHandler = null;
    openURLHandler = null;
    agentHandler = null;
    hostHandler = null;
    workerFiles.clear();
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
    openURLHandler = null;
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
      workerFilesBeforeStop: sampledFilesBeforeStop ? workerFilesBeforeStop : workerFiles.size,
    }));
  }

  function hasOtherReadyWork() {
    return (
      pendingPrefs !== null ||
      pendingAppearance !== null ||
      pendingLocale !== null ||
      pendingDisplay !== null ||
      (agentQueue.length > 0 && agentHandler !== null) ||
      (edgeQueue.length > 0 && (
        edgeQueue[0].kind === "ctrl" ||
        (edgeQueue[0].kind === "paste" && clipboardHandler !== null) ||
        (edgeQueue[0].kind === "hostEvent" && hostHandler !== null)
      ))
    );
  }

  function shiftClipResult() {
    const entry = clipResultQueue.shift();
    if (!entry.placeholder) {
      normalClipResultCount -= 1;
      clipResultBytes -= entry.bytes;
      if (clipResultBytes < 0) clipResultBytes = 0;
    }
    return entry.msg;
  }

  function drainInbox() {
    if (draining || hostDisposed || terminalSent || !callbacks) return;
    draining = true;
    try {
      while (!hostDisposed && !terminalSent && callbacks) {
        if (stickyUnload !== null) {
          const next = stickyUnload;
          clearInbox();
          if (typeof callbacks.onMessage === "function") callbacks.onMessage(next);
          if (!fileAbortAllSent && !hostDisposed && !terminalSent && typeof fileHandler === "function") {
            fileAbortAllSent = true;
            fileHandler({ type: "fileAbortAll" });
          }
          continue;
        }
        const otherReady = hasOtherReadyWork();
        if (
          clipResultQueue.length > 0 &&
          clipboardHandler !== null &&
          (clipResultBurst < CLIP_RESULT_BURST_MAX || !otherReady)
        ) {
          clipResultBurst = otherReady ? clipResultBurst + 1 : 0;
          const res = shiftClipResult();
          clipboardHandler(res);
          continue;
        }
        if (pendingPrefs !== null) {
          const next = pendingPrefs;
          pendingPrefs = null;
          clipResultBurst = 0;
          if (typeof callbacks.onMessage === "function") callbacks.onMessage(next);
          continue;
        }
        if (pendingAppearance !== null) {
          const next = pendingAppearance;
          pendingAppearance = null;
          clipResultBurst = 0;
          if (typeof callbacks.onMessage === "function") callbacks.onMessage(next);
          continue;
        }
        if (pendingLocale !== null) {
          const next = pendingLocale;
          pendingLocale = null;
          clipResultBurst = 0;
          if (typeof callbacks.onMessage === "function") callbacks.onMessage(next);
          continue;
        }
        if (pendingDisplay !== null) {
          const next = pendingDisplay;
          pendingDisplay = null;
          clipResultBurst = 0;
          if (typeof callbacks.onMessage === "function") callbacks.onMessage(next);
          continue;
        }
        if (agentQueue.length > 0 && agentHandler !== null) {
          const item = agentQueue.shift();
          if (item.isClose) {
            agentCloseCount -= 1;
            agentCloseSet.delete(item.msg.connID);
          } else {
            agentNormalCount -= 1;
            subAgentSessionBytes(item.msg.connID, item.bytes);
          }
          clipResultBurst = 0;
          agentHandler(item.msg);
          continue;
        }
        if (edgeQueue.length === 0) {
          break;
        }
        if (edgeQueue[0].kind === "paste" && clipboardHandler === null) {
          break;
        }
        if (edgeQueue[0].kind === "hostEvent" && hostHandler === null) {
          break;
        }
        const item = edgeQueue.shift();
        clipResultBurst = 0;
        if (item.kind === "paste") {
          pasteQueueCount -= 1;
          pasteQueueBytes -= item.bytes;
          if (pasteQueueBytes < 0) pasteQueueBytes = 0;
          clipboardHandler(item.msg);
        } else if (item.kind === "hostEvent") {
          hostEventQueueCount -= 1;
          hostEventQueueBytes -= item.bytes;
          if (hostEventQueueBytes < 0) hostEventQueueBytes = 0;
          hostHandler(item.msg);
        } else {
          edgeQueueBytes -= item.u8.byteLength;
          if (typeof callbacks.onMessage === "function") callbacks.onMessage(item.u8);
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
    const entry = edgeQueue[edgeQueue.length - 1];
    if (entry.kind !== "ctrl") return false;
    const tail = entry.u8;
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
    edgeQueue[edgeQueue.length - 1] = { kind: "ctrl", u8 };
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
    if (u8.byteLength === LIFECYCLE_PAYLOAD_SIZE && op === MSG_PAGE_LIFECYCLE && u8[1] === LIFECYCLE_UNLOAD) {
      if (isValidLifecyclePacket(u8, 0)) stickyUnload = u8;
      scheduleDrain();
      return;
    }
    if (u8.byteLength === SYSTEM_PREFS_PAYLOAD_SIZE && op === MSG_SYSTEM_PREFS) {
      if (isValidSystemPrefsPacket(u8)) {
        pendingPrefs = u8.slice();
        pendingAppearance = null;
      }
      scheduleDrain();
      return;
    }
    if (u8.byteLength === 3 && op === MSG_APPEARANCE) {
      if (isValidAppearancePacket(u8)) {
        if (pendingPrefs !== null) {
          pendingPrefs[1] = (pendingPrefs[1] & ~0x03) | (u8[1] ? 1 : 0) | (u8[2] ? 2 : 0);
        } else {
          pendingAppearance = u8;
        }
      }
      scheduleDrain();
      return;
    }
    if (op === MSG_LOCALE && u8.byteLength <= MAX_LOCALE_PAYLOAD_BYTES && isValidLocalePacket(u8, 0) === u8.byteLength) {
      pendingLocale = u8;
      scheduleDrain();
      return;
    }
    if (u8.byteLength === DISPLAY_PAYLOAD_SIZE && op === MSG_DISPLAY) {
      if (isValidDisplayPacket(u8)) {
        pendingDisplay = u8.slice();
      }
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
    edgeQueue.push({ kind: "ctrl", u8 });
    edgeQueueBytes += u8.byteLength;
    scheduleDrain();
  }

  function pushClipResult(msg, bytes, placeholder) {
    if (clipResultQueue.length >= CLIP_RESULT_QUEUE_MAX + CLIP_RESULT_PLACEHOLDER_EXTRA) {
      return;
    }
    clipResultQueue.push({ msg, bytes, placeholder });
    if (!placeholder) {
      normalClipResultCount += 1;
      clipResultBytes += bytes;
    }
  }

  function enqueueClipResultPlaceholder(isRead, id, errCode) {
    if (isRead) {
      pushClipResult({
        type: "clipboardReadResult",
        reqID: id,
        errCode,
        hasText: false,
        text: "",
        html: "",
        imageType: "",
        imageBytes: null,
        customEntries: [],
      }, CLIP_PLACEHOLDER_BYTES, true);
      return;
    }
    pushClipResult({
      type: "clipboardWriteResult",
      writeGen: id,
      ok: false,
      writtenMask: 0,
      errCode,
    }, CLIP_PLACEHOLDER_BYTES, true);
  }

  function enqueueStructuredMessage(data) {
    if (hostDisposed || terminalSent || !data || typeof data !== "object") return;
    if (data.type === "paste") {
      if (
        !isPositiveSafeInt(data.seq) ||
        !isNonNegSafeInt(data.sessionGen) ||
        !isNonNegSafeInt(data.policyGen) ||
        typeof data.async !== "boolean"
      ) {
        return;
      }
      if (data.hasText !== undefined && typeof data.hasText !== "boolean") {
        return;
      }
      const bytes = estimatePasteBytes(data);
      if (bytes <= 0 || bytes > PASTE_QUEUE_MAX_BYTES || pasteQueueCount >= PASTE_QUEUE_MAX || pasteQueueBytes + bytes > PASTE_QUEUE_MAX_BYTES) {
        return;
      }
      edgeQueue.push({ kind: "paste", msg: data, bytes });
      pasteQueueCount += 1;
      pasteQueueBytes += bytes;
      scheduleDrain();
      return;
    }
    if (data.type === "clipboardWriteResult") {
      if (!isPositiveSafeInt(data.writeGen)) return;
      const valid = typeof data.ok === "boolean" && isNonNegSafeInt(data.writtenMask);
      if (!valid || normalClipResultCount >= CLIP_RESULT_QUEUE_MAX || clipResultBytes + CLIP_PLACEHOLDER_BYTES > CLIP_RESULT_QUEUE_MAX_BYTES) {
        enqueueClipResultPlaceholder(false, data.writeGen, valid ? CLIP_ERR_DATA_TOO_LARGE : CLIP_ERR_UNAVAILABLE);
      } else {
        pushClipResult(data, CLIP_PLACEHOLDER_BYTES, false);
      }
      scheduleDrain();
      return;
    }
    if (data.type === "clipboardReadResult") {
      if (!isPositiveSafeInt(data.reqID)) return;
      const estBytes = estimateReadResultBytes(data);
      const validErr = isNonNegSafeInt(data.errCode);
      const validHasText = data.hasText === undefined || typeof data.hasText === "boolean";
      const imgLen = data.imageBytes && typeof data.imageBytes.byteLength === "number" ? data.imageBytes.byteLength : 0;
      const valid = validErr && validHasText && estBytes <= CLIP_RESULT_QUEUE_MAX_BYTES && imgLen <= MAX_CLIP_IMAGE_BYTES;
      if (!valid || normalClipResultCount >= CLIP_RESULT_QUEUE_MAX || clipResultBytes + estBytes > CLIP_RESULT_QUEUE_MAX_BYTES) {
        enqueueClipResultPlaceholder(true, data.reqID, (validErr && validHasText) ? CLIP_ERR_DATA_TOO_LARGE : CLIP_ERR_UNAVAILABLE);
      } else {
        pushClipResult(data, estBytes, false);
      }
      scheduleDrain();
      return;
    }
    if (data.type === "fileDialogResult") {
      handleInboundFileDialogResult(data);
      return;
    }
    if (data.type === "openURLResult") {
      if (typeof openURLHandler !== "function" || !isPositiveSafeInt(data.reqID) || !isNonNegSafeInt(data.errCode)) {
        return;
      }
      openURLHandler({ type: "openURLResult", reqID: data.reqID, errCode: data.errCode });
      return;
    }
    if (
      data.type === "fileWriteOpenResult" ||
      data.type === "fileWriteChunkResult" ||
      data.type === "fileWriteCommitResult"
    ) {
      if (typeof fileHandler !== "function" || !isPositiveSafeInt(data.opID) || !isNonNegSafeInt(data.errCode)) {
        return;
      }
      fileHandler({ type: data.type, opID: data.opID, errCode: data.errCode });
      return;
    }
    if (data.type === "agentOpen" || data.type === "agentLine" || data.type === "agentClose") {
      enqueueAgentMessage(data);
      return;
    }
    if (data.type === "hostEvent") {
      enqueueHostEvent(data);
    }
  }

  function enqueueHostEvent(data) {
    if (
      typeof data.hostID !== "string" ||
      data.hostID === "" ||
      !isWellFormedUTF8WithinLimit(data.hostID, MAX_HOST_ID_BYTES) ||
      !isPositiveSafeInt(data.gen) ||
      typeof data.kind !== "number" ||
      !VALID_HOST_EVENT_KINDS.has(data.kind)
    ) {
      return;
    }
    const url = typeof data.url === "string" ? data.url : "";
    const msgData = typeof data.data === "string" ? data.data : "";
    const origin = typeof data.origin === "string" ? data.origin : "";
    const delta = data.delta === undefined ? 0 : data.delta;
    if (
      !isWellFormedUTF8WithinLimit(url, MAX_HOST_URL_BYTES) ||
      !isWellFormedUTF8WithinLimit(msgData, MAX_HOST_MESSAGE_BYTES) ||
      !isWellFormedUTF8WithinLimit(origin, MAX_HOST_URL_BYTES) ||
      (delta !== -1 && delta !== 0 && delta !== 1)
    ) {
      return;
    }
    const bytes = utf8ByteLength(data.hostID) + utf8ByteLength(url) + utf8ByteLength(msgData) + utf8ByteLength(origin) + 32;
    if (hostEventQueueCount >= MAX_HOST_QUEUE_LEN || bytes > MAX_HOST_QUEUE_BYTES - hostEventQueueBytes) {
      return;
    }
    edgeQueue.push({
      kind: "hostEvent",
      msg: { type: "hostEvent", hostID: data.hostID, gen: data.gen, kind: data.kind, url, data: msgData, origin, delta },
      bytes,
    });
    hostEventQueueCount += 1;
    hostEventQueueBytes += bytes;
    scheduleDrain();
  }

  function subAgentSessionBytes(connID, bytes) {
    if (bytes <= 0) return;
    agentQueueBytes -= bytes;
    if (agentQueueBytes < 0) agentQueueBytes = 0;
    const prev = agentSessionBytes.get(connID) || 0;
    const next = prev - bytes;
    if (next <= 0) {
      agentSessionBytes.delete(connID);
    } else {
      agentSessionBytes.set(connID, next);
    }
  }

  function pushAgentClose(connID) {
    if (agentCloseSet.has(connID) || agentCloseCount >= MAX_AGENT_CLOSE_QUEUE_LEN) {
      return;
    }
    agentCloseSet.add(connID);
    agentCloseCount += 1;
    agentQueue.push({ msg: { type: "agentClose", connID }, isClose: true, bytes: 0 });
    scheduleDrain();
  }

  function dropQueuedAgentSession(connID) {
    let sawOpen = false;
    let writeIdx = 0;
    for (let i = 0; i < agentQueue.length; i += 1) {
      const entry = agentQueue[i];
      if (entry.msg.connID === connID) {
        if (entry.msg.type === "agentOpen") sawOpen = true;
        if (entry.isClose) {
          agentCloseCount -= 1;
          agentCloseSet.delete(connID);
        } else {
          agentNormalCount -= 1;
          subAgentSessionBytes(connID, entry.bytes);
        }
        continue;
      }
      agentQueue[writeIdx] = entry;
      writeIdx += 1;
    }
    agentQueue.length = writeIdx;
    return sawOpen;
  }

  function enqueueAgentMessage(data) {
    if (!isPositiveSafeInt(data.connID)) return;
    const connID = data.connID;
    if (data.type === "agentClose") {
      if (agentHandler === null && dropQueuedAgentSession(connID)) {
        return;
      }
      pushAgentClose(connID);
      return;
    }
    let bytes = 0;
    if (data.type === "agentLine") {
      if (typeof data.line !== "string" || data.line.length > MAX_AGENT_LINE_BYTES) {
        failClosedAgentSession(connID);
        return;
      }
      bytes = utf8ByteLength(data.line);
      if (bytes > MAX_AGENT_LINE_BYTES) {
        failClosedAgentSession(connID);
        return;
      }
    }
    const sessBytes = agentSessionBytes.get(connID) || 0;
    if (
      agentNormalCount >= MAX_AGENT_QUEUE_LEN ||
      bytes > MAX_AGENT_SESSION_QUEUE_BYTES - sessBytes ||
      bytes > MAX_AGENT_QUEUE_BYTES - agentQueueBytes
    ) {
      failClosedAgentSession(connID);
      return;
    }
    const msg = data.type === "agentLine"
      ? { type: "agentLine", connID, line: data.line }
      : { type: "agentOpen", connID };
    agentQueue.push({ msg, isClose: false, bytes });
    agentNormalCount += 1;
    if (bytes > 0) {
      agentQueueBytes += bytes;
      agentSessionBytes.set(connID, sessBytes + bytes);
    }
    scheduleDrain();
  }

  function failClosedAgentSession(connID) {
    dropQueuedAgentSession(connID);
    if (agentHandler !== null) {
      pushAgentClose(connID);
    }
    post({ type: "agentClose", connID });
  }

  function handleInboundFileDialogResult(data) {
    if (typeof fileHandler !== "function" || !isPositiveSafeInt(data.reqID) || !isNonNegSafeInt(data.errCode)) {
      return;
    }
    if (data.kind === "save") {
      fileHandler({
        type: "fileDialogResult",
        reqID: data.reqID,
        kind: "save",
        errCode: data.errCode,
        saveName: typeof data.saveName === "string" ? data.saveName : "",
        saveMIME: typeof data.saveMIME === "string" ? data.saveMIME : "",
      });
      return;
    }
    if (data.kind !== "open") return;
    if (data.errCode !== FILE_ERR_NONE) {
      fileHandler({ type: "fileDialogResult", reqID: data.reqID, kind: "open", errCode: data.errCode, files: [] });
      return;
    }
    const rawFiles = Array.isArray(data.files) ? data.files : [];
    if (
      rawFiles.length > MAX_WORKER_FILES - workerFiles.size ||
      nextWorkerFileID > MAX_SAFE_JS_INT - rawFiles.length
    ) {
      fileHandler({
        type: "fileDialogResult",
        reqID: data.reqID,
        kind: "open",
        errCode: FILE_ERR_DATA_TOO_LARGE,
        files: [],
      });
      return;
    }
    const metas = [];
    for (let i = 0; i < rawFiles.length; i += 1) {
      const f = rawFiles[i];
      if (!f || typeof f.slice !== "function") continue;
      nextWorkerFileID += 1;
      const fid = nextWorkerFileID;
      workerFiles.set(fid, f);
      metas.push({
        workerFileID: fid,
        name: typeof f.name === "string" ? f.name : "",
        mimeType: typeof f.type === "string" ? f.type : "",
        size: isNonNegSafeInt(f.size) ? f.size : -1,
      });
    }
    fileHandler({
      type: "fileDialogResult",
      reqID: data.reqID,
      kind: "open",
      errCode: FILE_ERR_NONE,
      files: metas,
    });
  }

  function dispatchFileReadAsync(opID, workerFileID, offset, maxBytes) {
    const file = workerFiles.get(workerFileID);
    const emit = (payload) => {
      if (hostDisposed || terminalSent || typeof fileHandler !== "function") return;
      fileHandler(payload);
    };
    if (!file) {
      queueMicrotask(() => emit({ type: "fileReadResult", opID, errCode: FILE_ERR_CLOSED }));
      return;
    }
    const clamped = Math.min(maxBytes, MAX_FILE_CHUNK_BYTES);
    const fileSize = typeof file.size === "number" && Number.isFinite(file.size) ? file.size : -1;
    if (fileSize >= 0 && offset >= fileSize) {
      queueMicrotask(() => emit({ type: "fileReadResult", opID, errCode: FILE_ERR_NONE, data: new Uint8Array(0) }));
      return;
    }
    Promise.resolve()
      .then(() => file.slice(offset, offset + clamped).arrayBuffer())
      .then((buf) => {
        const u8 = new Uint8Array(buf);
        emit({ type: "fileReadResult", opID, errCode: FILE_ERR_NONE, data: u8 });
      })
      .catch(() => {
        emit({ type: "fileReadResult", opID, errCode: FILE_ERR_IO });
      });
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
    axApplyPatch(patch) {
      if (hostDisposed || !patch || typeof patch !== "object") return;
      if (!isPositiveSafeInt(patch.patchSeq)) return;
      post({
        type: "axApplyPatch",
        patchSeq: patch.patchSeq,
        fullReset: Boolean(patch.fullReset),
        focusNodeID: isNonNegSafeInt(patch.focusNodeID) ? patch.focusNodeID : 0,
        modalNodeID: isNonNegSafeInt(patch.modalNodeID) ? patch.modalNodeID : 0,
        textBridgeNodeID: isNonNegSafeInt(patch.textBridgeNodeID) ? patch.textBridgeNodeID : 0,
        textBridgeLinkSeq: isNonNegSafeInt(patch.textBridgeLinkSeq) ? patch.textBridgeLinkSeq : 0,
        upserts: Array.isArray(patch.upserts) ? patch.upserts : [],
        removes: Array.isArray(patch.removes) ? patch.removes : [],
      });
    },
    axClear(patchSeq, textBridgeLinkSeq = 0) {
      if (hostDisposed || !isPositiveSafeInt(patchSeq)) return;
      post({
        type: "axClear",
        patchSeq,
        textBridgeLinkSeq: isNonNegSafeInt(textBridgeLinkSeq) ? textBridgeLinkSeq : 0,
      });
    },
    axAnnounce(message, assertive) {
      if (hostDisposed) return;
      post({ type: "axAnnounce", message: String(message ?? ""), assertive: Boolean(assertive) });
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
        textBridgeNodeID: isNonNegSafeInt(snap.textBridgeNodeID) ? snap.textBridgeNodeID : 0,
        textBridgeLinkSeq: isNonNegSafeInt(snap.textBridgeLinkSeq) ? snap.textBridgeLinkSeq : 0,
        x: snap.x,
        y: snap.y,
        w: snap.w,
        h: snap.h,
        caretX: snap.caretX,
        caretY: snap.caretY,
        caretH: snap.caretH,
      });
    },
    setClipboardHandler(fn) {
      if (hostDisposed || terminalSent) return;
      clipboardHandler = typeof fn === "function" ? fn : null;
      scheduleDrain();
    },
    writeClipboard(writeGen, payload) {
      if (hostDisposed || !isPositiveSafeInt(writeGen) || !payload || typeof payload !== "object") return;
      const transferSet = new Set();
      const pngBytes = toIndependentUint8(payload.pngBytes, wasmMemory, transferSet);
      const customEntries = [];
      if (Array.isArray(payload.customEntries)) {
        for (let i = 0; i < payload.customEntries.length; i += 1) {
          const entry = payload.customEntries[i];
          if (!entry || typeof entry.mime !== "string") continue;
          const bytes = toIndependentUint8(entry.bytes, wasmMemory, transferSet);
          if (bytes) {
            customEntries.push({ mime: entry.mime, bytes });
          }
        }
      }
      postWithTransfer({
        type: "writeClipboard",
        writeGen,
        hasText: Boolean(payload.hasText),
        text: typeof payload.text === "string" ? payload.text : "",
        html: typeof payload.html === "string" ? payload.html : "",
        pngBytes,
        customEntries,
      }, Array.from(transferSet));
    },
    clearClipboard(writeGen) {
      if (hostDisposed || !isPositiveSafeInt(writeGen)) return;
      post({ type: "clearClipboard", writeGen });
    },
    readClipboard(reqID, wantMask) {
      if (hostDisposed || !isPositiveSafeInt(reqID)) return;
      post({ type: "readClipboard", reqID, wantMask: Number(wantMask) & 0xff });
    },
    setFileHandler(fn) {
      if (hostDisposed || terminalSent) return;
      fileHandler = typeof fn === "function" ? fn : null;
    },
    openFileDialog(reqID, opts) {
      if (hostDisposed || terminalSent || !isPositiveSafeInt(reqID) || !opts || typeof opts !== "object") {
        return false;
      }
      post({
        type: "openFileDialog",
        reqID,
        multiple: Boolean(opts.multiple),
        acceptSuffixes: Array.isArray(opts.acceptSuffixes) ? opts.acceptSuffixes.filter((s) => typeof s === "string") : [],
        fsaSuffixes: Array.isArray(opts.fsaSuffixes) ? opts.fsaSuffixes.filter((s) => typeof s === "string") : [],
        fsaLossless: Boolean(opts.fsaLossless),
      });
      return true;
    },
    saveFileDialog(reqID, opts) {
      if (hostDisposed || terminalSent || !isPositiveSafeInt(reqID) || !opts || typeof opts !== "object") {
        return false;
      }
      post({
        type: "saveFileDialog",
        reqID,
        suggestedName: typeof opts.suggestedName === "string" ? opts.suggestedName : "",
        acceptSuffixes: Array.isArray(opts.acceptSuffixes) ? opts.acceptSuffixes.filter((s) => typeof s === "string") : [],
        fsaSuffixes: Array.isArray(opts.fsaSuffixes) ? opts.fsaSuffixes.filter((s) => typeof s === "string") : [],
        fsaLossless: Boolean(opts.fsaLossless),
      });
      return true;
    },
    cancelFileDialog(reqID, relayOnly) {
      if (hostDisposed || !isPositiveSafeInt(reqID)) return;
      post({ type: "cancelFileDialog", reqID, relayOnly: Boolean(relayOnly) });
    },
    fileReadChunk(opID, workerFileID, offset, maxBytes) {
      if (
        hostDisposed || terminalSent ||
        !isPositiveSafeInt(opID) || !isPositiveSafeInt(workerFileID) ||
        !isNonNegSafeInt(offset) || !isNonNegSafeInt(maxBytes)
      ) {
        return false;
      }
      dispatchFileReadAsync(opID, workerFileID, offset, maxBytes);
      return true;
    },
    fileRelease(workerFileID) {
      if (!isPositiveSafeInt(workerFileID)) return;
      workerFiles.delete(workerFileID);
    },
    fileWriteOpen(opID, reqID, suggestedName, mimeType) {
      if (hostDisposed || terminalSent || !isPositiveSafeInt(opID) || !isPositiveSafeInt(reqID)) {
        return false;
      }
      post({
        type: "fileWriteOpen",
        opID,
        reqID,
        suggestedName: typeof suggestedName === "string" ? suggestedName : "",
        mimeType: typeof mimeType === "string" ? mimeType : "",
      });
      return true;
    },
    fileWriteChunk(opID, reqID, rawBytes) {
      if (hostDisposed || terminalSent || !isPositiveSafeInt(opID) || !isPositiveSafeInt(reqID)) {
        return false;
      }
      const transferSet = new Set();
      const bytes = toIndependentUint8(rawBytes, wasmMemory, transferSet);
      if (!bytes) return false;
      postWithTransfer({ type: "fileWriteChunk", opID, reqID, bytes }, Array.from(transferSet));
      return true;
    },
    fileWriteCommit(opID, reqID) {
      if (hostDisposed || terminalSent || !isPositiveSafeInt(opID) || !isPositiveSafeInt(reqID)) {
        return false;
      }
      post({ type: "fileWriteCommit", opID, reqID });
      return true;
    },
    fileWriteAbort(reqID) {
      if (!isPositiveSafeInt(reqID)) return;
      post({ type: "fileWriteAbort", reqID });
    },
    setAgentHandler(fn) {
      if (hostDisposed || terminalSent) return;
      agentHandler = typeof fn === "function" ? fn : null;
      scheduleDrain();
    },
    agentSend(connID, line) {
      if (hostDisposed || terminalSent || !isPositiveSafeInt(connID)) return false;
      if (!isUTF8WithinLimit(line, MAX_AGENT_OUTBOUND_BYTES)) return false;
      post({ type: "agentSend", connID, line });
      return true;
    },
    agentClose(connID) {
      if (hostDisposed || !isPositiveSafeInt(connID)) return;
      dropQueuedAgentSession(connID);
      post({ type: "agentClose", connID });
    },
    setHostHandler(fn) {
      if (hostDisposed || terminalSent) return;
      hostHandler = typeof fn === "function" ? fn : null;
      scheduleDrain();
    },
    setOpenURLHandler(fn) {
      if (hostDisposed || terminalSent) return;
      openURLHandler = typeof fn === "function" ? fn : null;
    },
    openURL(reqID, url) {
      if (
        hostDisposed ||
        terminalSent ||
        !isPositiveSafeInt(reqID) ||
        typeof url !== "string" ||
        url === "" ||
        !isWellFormedUTF8WithinLimit(url, MAX_HOST_URL_BYTES)
      ) {
        return false;
      }
      post({ type: "openURL", reqID, url });
      return true;
    },
    cancelOpenURL(reqID) {
      if (hostDisposed || !isPositiveSafeInt(reqID)) return;
      post({ type: "cancelOpenURL", reqID });
    },
    syncHosts(patch) {
      if (hostDisposed || terminalSent || !patch || typeof patch !== "object") return;
      if (!isPositiveSafeInt(patch.syncSeq)) return;
      if (patch.recoveryEpoch !== undefined && !isValidRecoveryEpoch(patch.recoveryEpoch)) return;
      post({
        type: "syncHosts",
        syncSeq: patch.syncSeq,
        clearAll: Boolean(patch.clearAll),
        ...(typeof patch.windowVisible === "boolean" ? { windowVisible: patch.windowVisible } : {}),
        ...(patch.recoveryEpoch !== undefined ? { recoveryEpoch: patch.recoveryEpoch } : {}),
        upserts: Array.isArray(patch.upserts) ? patch.upserts : [],
        removes: Array.isArray(patch.removes) ? patch.removes : [],
      });
    },
    hostCommand(cmd) {
      if (hostDisposed || terminalSent || !cmd || typeof cmd !== "object") return;
      if (
        typeof cmd.hostID !== "string" ||
        cmd.hostID === "" ||
        !isWellFormedUTF8WithinLimit(cmd.hostID, MAX_HOST_ID_BYTES) ||
        !isPositiveSafeInt(cmd.gen) ||
        !VALID_HOST_COMMANDS.has(cmd.cmd)
      ) {
        return;
      }
      const cmdURL = typeof cmd.url === "string" ? cmd.url : "";
      const cmdOrigin = typeof cmd.targetOrigin === "string" ? cmd.targetOrigin : "";
      const cmdData = typeof cmd.data === "string" ? cmd.data : "";
      if (
        !isWellFormedUTF8WithinLimit(cmdURL, MAX_HOST_URL_BYTES) ||
        !isWellFormedUTF8WithinLimit(cmdOrigin, MAX_HOST_URL_BYTES) ||
        !isWellFormedUTF8WithinLimit(cmdData, MAX_HOST_MESSAGE_BYTES)
      ) {
        return;
      }
      post({
        type: "hostCommand",
        hostID: cmd.hostID,
        gen: cmd.gen,
        cmd: cmd.cmd,
        url: cmdURL,
        targetOrigin: cmdOrigin,
        data: cmdData,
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
    webGlyphCapability() {
      return glyphEngine.capability();
    },
    webGlyphRasterize(request) {
      if (hostDisposed || terminalSent) return glyphRejectedResult();
      return glyphEngine.rasterize(request);
    },
  });

  function installGPUFactory(createGPUExecutor, assets, forceWebGL2) {
    targetGlobal.__ambiCreateGPUExecutor = () => {
      const opts = {
        canvases,
        getWasmMemory: () => wasmMemory,
      };
      if (assets && typeof assets === "object") {
        if (typeof assets.webgl2Executor === "string" && assets.webgl2Executor !== "") {
          opts.loadWebGL2Executor = () => import(assets.webgl2Executor);
        }
        if (typeof assets.webgl2Shaders === "string" && assets.webgl2Shaders !== "") {
          opts.loadWebGL2Shaders = () => import(assets.webgl2Shaders);
        }
      }
      if (typeof forceWebGL2 === "boolean") {
        opts.forceWebGL2 = forceWebGL2;
      }
      const ex = createGPUExecutor(opts);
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

  async function runInstance({ canvas, state, goInst, wasmInst, createGPUExecutor, assets, forceWebGL2 }) {
    canvases.set(1, canvas);
    initState = state ? { ...state } : {};
    wasmMemory = wasmInst && wasmInst.exports ? wasmInst.exports.mem : null;

    if (typeof createGPUExecutor === "function") {
      installGPUFactory(createGPUExecutor, assets, forceWebGL2);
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
    enqueueStructuredMessage,
    localStop,
    finishTerminal,
    runInstance,
    getState() {
      return {
        hostDisposed,
        terminalSent,
        edgeQueueBytes,
        edgeQueueLen: edgeQueue.length,
        pasteQueueCount,
        pasteQueueBytes,
        clipResultLen: clipResultQueue.length,
        normalClipResultCount,
        clipResultBytes,
        hasPendingPrefs: pendingPrefs !== null,
        hasPendingAppearance: pendingAppearance !== null,
        hasPendingLocale: pendingLocale !== null,
        hasPendingDisplay: pendingDisplay !== null,
        hasStickyUnload: stickyUnload !== null,
        activeGPUExecutorsSize: activeGPUExecutors.size,
        workerFilesCount: workerFiles.size,
        workerFilesBeforeStop,
        agentQueueLen: agentQueue.length,
        hostEventQueueLen: hostEventQueueCount,
        hasOpenURLHandler: openURLHandler !== null,
        glyph: glyphEngine.getState(),
      };
    },
  };
}

const DEFAULT_WORKER_ASSETS = Object.freeze({
  gpuExecutor: "./gpu_executor.mjs",
  webgl2Executor: "./webgl2_executor.mjs",
  webgl2Shaders: "./webgl2_shaders_gen.mjs",
  wasmExec: "./wasm_exec.js",
  appWasm: "./app.wasm",
});

const WORKER_ASSET_KEYS = Object.keys(DEFAULT_WORKER_ASSETS);
const SAFE_RELATIVE_ASSET_RE = /^\.\/[A-Za-z0-9][A-Za-z0-9._-]*$/;

function isSafeRelativeAsset(val) {
  return typeof val === "string" && !val.includes("..") && SAFE_RELATIVE_ASSET_RE.test(val);
}

function isWasmModule(val) {
  return typeof WebAssembly !== "undefined" &&
    typeof WebAssembly.Module === "function" &&
    val instanceof WebAssembly.Module;
}

export function normalizeWorkerAssets(rawAssets, baseURL = import.meta.url) {
  const src = rawAssets && typeof rawAssets === "object" && !Array.isArray(rawAssets) ? rawAssets : {};
  const resolved = {};
  for (let i = 0; i < WORKER_ASSET_KEYS.length; i += 1) {
    const key = WORKER_ASSET_KEYS[i];
    const rel = isSafeRelativeAsset(src[key]) ? src[key] : DEFAULT_WORKER_ASSETS[key];
    resolved[key] = new URL(rel, baseURL).href;
  }
  return Object.freeze(resolved);
}

export function createWasmBootstrapGate() {
  let settled = false;
  let resolveGate;
  const promise = new Promise((resolve) => {
    resolveGate = resolve;
  });
  function settle(result) {
    if (settled) return false;
    settled = true;
    resolveGate(result);
    return true;
  }
  return {
    promise,
    isSettled: () => settled,
    resolveModule(module) {
      if (!isWasmModule(module)) {
        return settle({ kind: "error", error: "invalid WebAssembly.Module" });
      }
      return settle({ kind: "module", module });
    },
    fallback() {
      return settle({ kind: "fallback" });
    },
    fail(error) {
      return settle({ kind: "error", error: errMessage(error) });
    },
    abort() {
      return settle({ kind: "aborted" });
    },
  };
}

export async function compileWasmInWorker(url, signal, deps = {}) {
  const fetchFn =
    deps.fetch !== undefined
      ? deps.fetch
      : (typeof globalThis.fetch === "function" ? globalThis.fetch.bind(globalThis) : null);
  const wasmObj = deps.WebAssembly ?? globalThis.WebAssembly;
  if (typeof fetchFn !== "function") {
    throw new Error("fetch unavailable in worker");
  }
  // Match default no-cors/include semantics of <link rel="preload" as="fetch"> without crossorigin
  // to avoid WebKit 26.4 Origin-header mismatches while staying same-origin (basic 200).
  const fetchOpts = { mode: "no-cors", credentials: "include" };
  if (signal) fetchOpts.signal = signal;
  const respPromise = fetchFn(url, fetchOpts);
  if (respPromise && typeof respPromise.catch === "function") {
    respPromise.catch(() => {});
  }
  if (wasmObj && typeof wasmObj.compileStreaming === "function") {
    const checkedResp = Promise.resolve(respPromise).then((resp) => {
      if (!resp || resp.ok === false) {
        throw new Error(`failed to fetch app.wasm (HTTP ${resp ? resp.status : "unknown"})`);
      }
      return resp;
    });
    checkedResp.catch(() => {});
    return wasmObj.compileStreaming(checkedResp);
  }
  // Only fall back to arrayBuffer + compile when compileStreaming is unavailable;
  // never re-fetch on a compileStreaming failure.
  const resp = await respPromise;
  if (!resp || resp.ok === false) {
    throw new Error(`failed to fetch app.wasm (HTTP ${resp ? resp.status : "unknown"})`);
  }
  const bytes = await resp.arrayBuffer();
  return wasmObj.compile(bytes);
}

export async function bootWorkerRuntime({
  canvas,
  state,
  assets,
  forceWebGL2,
  wasmGate,
  signal,
  deps = {},
}) {
  const rt = deps.runtime ?? createWorkerRuntime(deps.runtimeDeps);
  const importMod = deps.importModule ?? ((u) => import(u));
  const compileWasm = deps.compileWasm ?? ((url, sig) => compileWasmInWorker(url, sig));
  const createGo = deps.createGo ?? (() => new globalThis.Go());
  const instantiate = deps.instantiate ?? ((mod, imp) => WebAssembly.instantiate(mod, imp));

  const wasmModulePromise = wasmGate.promise.then((gateResult) => {
    if (gateResult.kind === "module") return gateResult.module;
    if (gateResult.kind === "fallback") return compileWasm(assets.appWasm, signal);
    if (gateResult.kind === "aborted") {
      const err = new Error("wasm bootstrap aborted");
      err.name = "AbortError";
      throw err;
    }
    throw new Error(gateResult.error || "wasm bootstrap failed");
  });

  const [gpuMod, , wasmModule] = await Promise.all([
    importMod(assets.gpuExecutor),
    importMod(assets.wasmExec),
    wasmModulePromise,
  ]);
  if (signal?.aborted) {
    const err = new Error("wasm bootstrap aborted");
    err.name = "AbortError";
    throw err;
  }
  const goInst = createGo();
  const wasmInst = await instantiate(wasmModule, goInst.importObject);
  await rt.runInstance({
    canvas,
    state,
    goInst,
    wasmInst,
    createGPUExecutor: gpuMod.createGPUExecutor,
    assets,
    forceWebGL2,
  });
  return rt;
}

if (typeof WorkerGlobalScope !== "undefined" && self instanceof WorkerGlobalScope) {
  let runtime = null;
  let initialized = false;
  let wasmGate = null;
  let wasmAbortCtrl = null;

  self.onmessage = (ev) => {
    const data = ev && ev.data;
    if (!initialized && data && data.type === "init" && data.canvas) {
      initialized = true;
      runtime = createWorkerRuntime();
      wasmGate = createWasmBootstrapGate();
      wasmAbortCtrl = new AbortController();
      const assets = normalizeWorkerAssets(data.assets, import.meta.url);
      const forceWebGL2 = typeof data.forceWebGL2 === "boolean" ? data.forceWebGL2 : undefined;
      if (data.wasmPrecompile !== true) {
        wasmGate.fallback();
      }
      bootWorkerRuntime({
        canvas: data.canvas,
        state: data.state,
        assets,
        forceWebGL2,
        wasmGate,
        signal: wasmAbortCtrl.signal,
        deps: { runtime },
      }).catch((err) => {
        if (wasmAbortCtrl) {
          try {
            wasmAbortCtrl.abort();
          } catch {
            // Ignore abort errors during worker boot teardown.
          }
        }
        if (runtime) {
          runtime.finishTerminal(1, errMessage(err));
        } else {
          postMessage({ type: "terminated", code: 1, error: errMessage(err) });
        }
      });
      return;
    }
    if (data && typeof data === "object" && wasmGate) {
      if (data.type === "wasmReady") {
        wasmGate.resolveModule(data.module);
        return;
      }
      if (data.type === "wasmFallback") {
        wasmGate.fallback();
        return;
      }
      if (data.type === "wasmError") {
        wasmGate.fail(data.error);
        return;
      }
    }
    if (runtime) {
      if (
        data &&
        typeof data === "object" &&
        (
          data.type === "paste" ||
          data.type === "clipboardWriteResult" ||
          data.type === "clipboardReadResult" ||
          data.type === "fileDialogResult" ||
          data.type === "fileWriteOpenResult" ||
          data.type === "fileWriteChunkResult" ||
          data.type === "fileWriteCommitResult" ||
          data.type === "openURLResult" ||
          data.type === "agentOpen" ||
          data.type === "agentLine" ||
          data.type === "agentClose" ||
          data.type === "hostEvent"
        )
      ) {
        runtime.enqueueStructuredMessage(data);
        return;
      }
      runtime.enqueueMessage(data);
    }
  };
}
