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
const MSG_SYSTEM_PREFS = 11;
const MSG_LOCALE = 12;
const MSG_AX_ACTIVATE = 13;
const MSG_AX_ACTION = 14;
const MSG_AX_SET_VALUE = 15;
const MSG_DISPLAY = 16;

const AX_ACTION_CLICK = 1;
const AX_ACTION_FOCUS = 2;
const MAX_AX_VALUE_BYTES = MAX_TEXT_PAYLOAD_BYTES;
const SLIDER_STEP_KEYS = new Set([
  "ArrowLeft",
  "ArrowRight",
  "ArrowUp",
  "ArrowDown",
  "Home",
  "End",
  "PageUp",
  "PageDown",
]);
const GLOBAL_ARIA_ATTRS = [
  "aria-atomic",
  "aria-braillelabel",
  "aria-brailleroledescription",
  "aria-busy",
  "aria-controls",
  "aria-current",
  "aria-describedby",
  "aria-description",
  "aria-details",
  "aria-disabled",
  "aria-dropeffect",
  "aria-errormessage",
  "aria-flowto",
  "aria-grabbed",
  "aria-haspopup",
  "aria-hidden",
  "aria-invalid",
  "aria-keyshortcuts",
  "aria-label",
  "aria-labelledby",
  "aria-live",
  "aria-modal",
  "aria-owns",
  "aria-relevant",
  "aria-roledescription",
  "aria-activedescendant",
  "aria-readonly",
  "aria-required",
];
let nextHostInstanceID = 0;

const KEY_HEADER_SIZE = 24;
const TEXT_PREEDIT_HEADER_SIZE = 24;
const TEXT_COMMIT_HEADER_SIZE = 24;
const TEXT_COMMIT_FLAG_FROM_COMPOSITION = 1;
const SYSTEM_PREFS_PAYLOAD_SIZE = 6;
const DISPLAY_PAYLOAD_SIZE = 12;
const DISPLAY_FLAG_HDR = 1 << 0;
const COLOR_GAMUT_SRGB = 0;
const COLOR_GAMUT_DISPLAY_P3 = 1;
const COLOR_GAMUT_REC2020 = 2;
const LOCALE_HEADER_SIZE = 16;
const MAX_LOCALE_PAYLOAD_BYTES = 4096;
const MAX_LOCALE_LANGUAGES = 32;
const MAX_LOCALE_TAG_BYTES = 128;
const MAX_LOCALE_SEP_BYTES = 16;

const CLIP_OPS_MAX = 96;
const CLIP_OPS_MAX_BYTES = 128 * 1024 * 1024;
const MAX_PASTE_QUEUE = 4;
const MAX_CLIP_IMAGE_BYTES = 64 * 1024 * 1024;
const MAX_CLIP_DATA_BYTES = 16 * 1024 * 1024;
const MAX_CUSTOM_FORMATS = 64;
const MAX_CUSTOM_KEY_BYTES = 255;

const CLIP_ERR_NONE = 0;
const CLIP_ERR_UNAVAILABLE = 1;
const CLIP_ERR_DATA_TOO_LARGE = 2;
const CLIP_ERR_UNSUPPORTED = 3;

const CLIP_FMT_TEXT = 1;
const CLIP_FMT_IMAGE = 2;
const CLIP_FMT_HTML = 4;
const CLIP_FMT_CUSTOM = 32;

const FILE_ERR_NONE = 0;
const FILE_ERR_USER_CANCEL = 1;
const FILE_ERR_ABORTED = 2;
const FILE_ERR_UNAVAILABLE = 3;
const FILE_ERR_DATA_TOO_LARGE = 5;
const FILE_ERR_CLOSED = 6;
const FILE_ERR_IO = 7;

const MAX_FALLBACK_QUOTA_BYTES = 128 * 1024 * 1024;
const MAX_PENDING_DOWNLOAD_SLOTS = 16;
const MAX_FILE_HANDLES = 64;
const MAX_FILE_NAME_BYTES = 255;

const MAX_WEBVIEW_HOSTS = 64;
const MAX_HOST_ID_BYTES = 256;
const MAX_HOST_URL_BYTES = 8192;
const MAX_HOST_MESSAGE_BYTES = MAX_TEXT_PAYLOAD_BYTES;
const MAX_HOST_ORDER = 100000;
const HOST_MODE_LIVE = 1;
const HOST_EVENT_LOAD = 1;
const HOST_EVENT_MESSAGE = 4;
const HOST_EVENT_FOCUS_IN = 5;
const HOST_EVENT_FOCUS_OUT = 6;

const OPEN_URL_ERR_NONE = 0;
const OPEN_URL_ERR_ABORTED = 1;
const OPEN_URL_ERR_UNAVAILABLE = 2;
const OPEN_URL_ERR_INVALID = 3;
// Code 4 is reserved for OpenURLErrUnsupported on the Go side.
const MAX_OPEN_URL_PENDING = 64;
const OPEN_URL_ALLOWED_SCHEMES = new Set(["http:", "https:", "mailto:", "tel:"]);

const MAX_AGENT_PENDING_CALLS = 256;
const MAX_AGENT_LINE_BYTES = 16 * 1024 * 1024;
const MAX_AGENT_OUTBOUND_BYTES = 64 * 1024 * 1024;
const MAX_AGENT_POST_QUEUE = 256;
const MAX_AGENT_POST_QUEUE_BYTES = MAX_AGENT_OUTBOUND_BYTES + 1024 * 1024;
const MAX_AGENT_CLOSE_POSTS = 64;
const AGENT_TOKEN_RE = /^[A-Za-z0-9_-]{32,128}$/;
const AGENT_PATH_RE = /^\/__ambi\/agent\/[A-Za-z0-9_-]+$/;
const AGENT_UINT_RE = /^[1-9][0-9]*$/;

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

function isAgentUTF8WithinLimit(str, limit) {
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

function hasOpenURLControlChars(str) {
  for (let i = 0; i < str.length; i += 1) {
    const cp = str.charCodeAt(i);
    if (cp < 0x20 || (cp >= 0x7f && cp <= 0x9f)) return true;
  }
  return false;
}

function hasInvalidPercentEscape(str) {
  for (let i = 0; i < str.length; i += 1) {
    if (str.charCodeAt(i) !== 0x25) continue;
    if (i + 2 >= str.length || !isASCIIHexChar(str.charCodeAt(i + 1)) || !isASCIIHexChar(str.charCodeAt(i + 2))) {
      return true;
    }
  }
  return false;
}

function hasValidOpenURLAuthorityPort(authority) {
  const atIdx = authority.lastIndexOf("@");
  const hostPort = atIdx >= 0 ? authority.slice(atIdx + 1) : authority;
  if (hostPort.charCodeAt(0) === 0x5b) {
    const tail = hostPort.slice(hostPort.indexOf("]") + 1);
    return tail === "" || (tail.charCodeAt(0) === 0x3a && parseStrictPortJS(tail.slice(1)));
  }
  const colonIdx = hostPort.indexOf(":");
  return colonIdx < 0 || parseStrictPortJS(hostPort.slice(colonIdx + 1));
}

export function validateHostOpenURL(raw) {
  if (typeof raw !== "string" || raw === "" || !isWellFormedUTF8WithinLimit(raw, MAX_HOST_URL_BYTES)) {
    return null;
  }
  if (raw.trim() !== raw || hasOpenURLControlChars(raw) || hasInvalidPercentEscape(raw)) {
    return null;
  }
  let parsed;
  try {
    parsed = new URL(raw);
  } catch {
    return null;
  }
  const protocol = parsed.protocol.toLowerCase();
  if (!OPEN_URL_ALLOWED_SCHEMES.has(protocol)) {
    return null;
  }
  const rest = raw.slice(protocol.length);
  if (protocol === "http:" || protocol === "https:") {
    if (
      !rest.startsWith("//") ||
      parsed.hostname === "" ||
      parsed.hostname === "." ||
      parsed.hostname === ".." ||
      parsed.port === "0"
    ) {
      return null;
    }
    const afterSlashes = rest.slice(2);
    const authEnd = afterSlashes.search(/[/?#]/);
    const authority = authEnd < 0 ? afterSlashes : afterSlashes.slice(0, authEnd);
    if (authority === "" || authority.includes("\\") || !hasValidOpenURLAuthorityPort(authority)) {
      return null;
    }
    return { href: parsed.href, protocol };
  }
  if (rest.startsWith("/") || parsed.pathname.trim() === "") {
    return null;
  }
  return { href: parsed.href, protocol };
}

function makeAgentError(code, message) {
  const err = new Error(String(message || code || "agent error"));
  err.code = String(code || "failed");
  return err;
}

function normalizeAgentRelayConfig(raw) {
  if (!raw || typeof raw !== "object" || Array.isArray(raw)) return null;
  const events = raw.events;
  const message = raw.message;
  const token = raw.token;
  if (typeof events !== "string" || !AGENT_PATH_RE.test(events)) return null;
  if (typeof message !== "string" || !AGENT_PATH_RE.test(message)) return null;
  if (typeof token !== "string" || !AGENT_TOKEN_RE.test(token)) return null;
  return Object.freeze({ events, message, token });
}

export function resolveBundleAgentConfig(doc, env = {}) {
  if (env && env.agentBridge === false) {
    return Object.freeze({ enabled: false, relay: null });
  }
  let relay = normalizeAgentRelayConfig(env && env.agentRelay);
  if (!relay && doc && typeof doc.getElementById === "function") {
    const el = doc.getElementById("ambi-bundle-assets");
    const raw = el && typeof el.textContent === "string" ? el.textContent : "";
    if (raw) {
      try {
        const parsed = JSON.parse(raw);
        if (parsed && typeof parsed === "object" && !Array.isArray(parsed)) {
          relay = normalizeAgentRelayConfig(parsed.agent);
        }
      } catch {
        // Ignore malformed bundle metadata and keep the Agent bridge disabled.
      }
    }
  }
  const enabled = Boolean(relay) || Boolean(env && env.agentBridge === true);
  return Object.freeze({ enabled, relay });
}

function encodeAgentPostLine(session, line) {
  if (typeof line !== "string" || line.length === 0) return null;
  if ((line[0] === "{" || line[0] === "[") && !line.includes("\n") && !line.includes("\r")) {
    return `{"op":"line","session":${session},"payload":${line}}`;
  }
  try {
    return JSON.stringify({ op: "line", session, payload: JSON.parse(line) });
  } catch {
    return null;
  }
}

function createAgentBridge(deps) {
  const { win, config, baseURL, fetchImpl, createEventSource, postToWorker } = deps;
  const enabled = Boolean(config && config.enabled);
  const relay = config ? config.relay : null;

  let disposed = false;
  let suspended = false;
  let bridgeConnID = 0;
  let nextConnID = 0;
  let nextReqID = 0;
  let phase = enabled ? (relay ? "idle" : "local") : "disabled";
  let relayEpoch = 0;
  let eventSource = null;
  let postAbortCtrl = null;
  let postPumping = false;
  let normalPostCount = 0;
  let postQueueBytes = 0;
  let inFlightPostBytes = 0;
  let api = null;

  const pendingCalls = new Map();
  const remoteSessions = new Map();
  const connToRemote = new Map();
  const postQueue = [];
  const queuedCloseSessions = new Set();

  function allocConnID() {
    nextConnID += 1;
    return nextConnID;
  }

  function rejectAllPending(code, message) {
    if (pendingCalls.size === 0) return;
    const entries = Array.from(pendingCalls.values());
    pendingCalls.clear();
    const err = makeAgentError(code, message);
    for (let i = 0; i < entries.length; i += 1) {
      entries[i].reject(err);
    }
  }

  function closeLocalBridge(code, message) {
    if (bridgeConnID !== 0) {
      const oldID = bridgeConnID;
      bridgeConnID = 0;
      postToWorker({ type: "agentClose", connID: oldID });
    }
    rejectAllPending(code, message);
  }

  function ensureBridgeOpen() {
    if (bridgeConnID !== 0) return bridgeConnID;
    bridgeConnID = allocConnID();
    postToWorker({ type: "agentOpen", connID: bridgeConnID });
    return bridgeConnID;
  }

  function request(method, params) {
    if (!enabled || disposed) {
      return Promise.reject(makeAgentError("closed", "agent bridge closed"));
    }
    if (suspended) {
      return Promise.reject(makeAgentError("unavailable", "agent bridge suspended"));
    }
    if (typeof method !== "string" || method === "") {
      return Promise.reject(makeAgentError("bad_request", "agent method must be a non-empty string"));
    }
    if (pendingCalls.size >= MAX_AGENT_PENDING_CALLS) {
      return Promise.reject(makeAgentError("too_many_requests", "too many pending agent calls"));
    }
    nextReqID += 1;
    const id = nextReqID;
    const reqObj = params === undefined ? { id, method } : { id, method, params };
    let line;
    try {
      line = JSON.stringify(reqObj);
    } catch (err) {
      return Promise.reject(makeAgentError("bad_request", err && err.message ? err.message : "invalid params"));
    }
    // Re-check after stringify in case a custom toJSON re-entered request() or tore down the bridge.
    if (!enabled || disposed) {
      return Promise.reject(makeAgentError("closed", "agent bridge closed"));
    }
    if (suspended) {
      return Promise.reject(makeAgentError("unavailable", "agent bridge suspended"));
    }
    if (pendingCalls.size >= MAX_AGENT_PENDING_CALLS) {
      return Promise.reject(makeAgentError("too_many_requests", "too many pending agent calls"));
    }
    if (!isAgentUTF8WithinLimit(line, MAX_AGENT_LINE_BYTES)) {
      return Promise.reject(makeAgentError("bad_request", "agent request exceeds limit"));
    }
    const connID = ensureBridgeOpen();
    return new Promise((resolve, reject) => {
      pendingCalls.set(id, { resolve, reject });
      postToWorker({ type: "agentLine", connID, line });
    });
  }

  function closeAllRemoteSessions(notifyWorker) {
    if (remoteSessions.size === 0) return;
    const ids = Array.from(remoteSessions.values());
    remoteSessions.clear();
    connToRemote.clear();
    if (!notifyWorker) return;
    for (let i = 0; i < ids.length; i += 1) {
      postToWorker({ type: "agentClose", connID: ids[i] });
    }
  }

  function isRelayStopped() {
    return disposed || suspended || phase === "replaced" || phase === "closed";
  }

  function abortPendingPosts() {
    postQueue.length = 0;
    normalPostCount = 0;
    postQueueBytes = 0;
    inFlightPostBytes = 0;
    queuedCloseSessions.clear();
    if (postAbortCtrl) {
      const ctrl = postAbortCtrl;
      postAbortCtrl = null;
      try {
        ctrl.abort();
      } catch {
        // Ignore abort errors during suspend/dispose.
      }
    }
  }

  function removeQueuedPostsForSession(session) {
    let writeIdx = 0;
    for (let i = 0; i < postQueue.length; i += 1) {
      const item = postQueue[i];
      if (item.session === session) {
        if (item.isClose) {
          queuedCloseSessions.delete(session);
        } else {
          normalPostCount -= 1;
        }
        postQueueBytes -= item.bytes;
        if (postQueueBytes < 0) postQueueBytes = 0;
        continue;
      }
      postQueue[writeIdx] = item;
      writeIdx += 1;
    }
    postQueue.length = writeIdx;
  }

  function failRemoteSession(session) {
    dropRemoteBySession(session, true);
    enqueuePost(session, JSON.stringify({ op: "close", session }), true);
  }

  function reconnectRelay() {
    if (!relay || isRelayStopped()) return;
    closeEventSource();
    abortPendingPosts();
    closeAllRemoteSessions(true);
    connectRelay();
  }

  function enqueuePost(session, body, isClose) {
    if (!relay || isRelayStopped() || typeof fetchImpl !== "function") return;
    if (isClose) {
      if (queuedCloseSessions.has(session)) {
        return;
      }
      if (queuedCloseSessions.size >= MAX_AGENT_CLOSE_POSTS) {
        reconnectRelay();
        return;
      }
      queuedCloseSessions.add(session);
      postQueue.push({ session, body, isClose: true, bytes: 0 });
      if (!postPumping) pumpPostQueue();
      return;
    }
    const bytes = utf8ByteLength(body);
    const totalBytes = postQueueBytes + inFlightPostBytes;
    if (normalPostCount >= MAX_AGENT_POST_QUEUE || bytes > MAX_AGENT_POST_QUEUE_BYTES - totalBytes) {
      failRemoteSession(session);
      return;
    }
    postQueue.push({ session, body, isClose: false, bytes });
    normalPostCount += 1;
    postQueueBytes += bytes;
    if (!postPumping) pumpPostQueue();
  }

  function handlePostFailure(item) {
    if (item.isClose) {
      reconnectRelay();
    } else {
      failRemoteSession(item.session);
    }
  }

  async function pumpPostQueue() {
    if (postPumping) return;
    postPumping = true;
    try {
      while (postQueue.length > 0 && !isRelayStopped() && relay) {
        const item = postQueue.shift();
        if (item.isClose) {
          queuedCloseSessions.delete(item.session);
        } else {
          normalPostCount -= 1;
          postQueueBytes -= item.bytes;
          if (postQueueBytes < 0) postQueueBytes = 0;
        }
        inFlightPostBytes = item.bytes;
        const epoch = relayEpoch;
        const ctrl = typeof AbortController === "function" ? new AbortController() : null;
        postAbortCtrl = ctrl;
        try {
          const url = new URL(relay.message, baseURL).href;
          const opts = {
            method: "POST",
            headers: {
              "Content-Type": "application/json",
              "X-Ambi-Agent-Token": relay.token,
              "X-Ambi-Agent-Session": String(item.session),
            },
            body: item.body,
            credentials: "same-origin",
          };
          if (ctrl) opts.signal = ctrl.signal;
          const resp = await fetchImpl(url, opts);
          if (epoch !== relayEpoch || isRelayStopped() || (ctrl && ctrl.signal.aborted)) {
            break;
          }
          if (!resp || resp.ok === false) {
            handlePostFailure(item);
          }
        } catch {
          if (epoch !== relayEpoch || isRelayStopped() || (ctrl && ctrl.signal.aborted)) {
            break;
          }
          handlePostFailure(item);
        } finally {
          if (postAbortCtrl === ctrl && (ctrl !== null || epoch === relayEpoch)) {
            postAbortCtrl = null;
            inFlightPostBytes = 0;
          }
        }
      }
    } finally {
      postPumping = false;
      if (postQueue.length > 0 && !isRelayStopped() && relay) {
        pumpPostQueue();
      }
    }
  }

  function dropRemoteBySession(session, notifyWorker) {
    removeQueuedPostsForSession(session);
    const connID = remoteSessions.get(session);
    if (connID === undefined) return;
    remoteSessions.delete(session);
    connToRemote.delete(connID);
    if (notifyWorker) {
      postToWorker({ type: "agentClose", connID });
    }
  }

  function handleRemoteEvent(kind, rawData) {
    if (isRelayStopped() || typeof rawData !== "string") return;
    if (kind === "agent_line") {
      const nl = rawData.indexOf("\n");
      if (nl <= 0) return;
      const sessionStr = rawData.slice(0, nl);
      if (!AGENT_UINT_RE.test(sessionStr)) return;
      const session = Number(sessionStr);
      if (!Number.isSafeInteger(session) || session <= 0) return;
      const connID = remoteSessions.get(session);
      if (connID === undefined) return;
      const line = rawData.slice(nl + 1);
      if (!isAgentUTF8WithinLimit(line, MAX_AGENT_LINE_BYTES)) {
        failRemoteSession(session);
        return;
      }
      postToWorker({ type: "agentLine", connID, line });
      return;
    }
    let parsed;
    try {
      parsed = JSON.parse(rawData);
    } catch {
      return;
    }
    const session = parsed && parsed.session;
    if (!Number.isSafeInteger(session) || session <= 0) return;
    if (kind === "agent_open") {
      dropRemoteBySession(session, true);
      const connID = allocConnID();
      remoteSessions.set(session, connID);
      connToRemote.set(connID, session);
      postToWorker({ type: "agentOpen", connID });
      return;
    }
    if (kind === "agent_close") {
      dropRemoteBySession(session, true);
    }
  }

  function closeEventSource() {
    if (!eventSource) return;
    const es = eventSource;
    eventSource = null;
    es.onopen = null;
    es.onerror = null;
    try {
      es.close();
    } catch {
      // Ignore EventSource close errors.
    }
  }

  function connectRelay() {
    if (!relay || disposed || suspended || eventSource || typeof createEventSource !== "function") return;
    relayEpoch += 1;
    const url = new URL(relay.events, baseURL);
    url.searchParams.set("token", relay.token);
    const es = createEventSource(url.href);
    eventSource = es;
    phase = "connecting";
    es.onopen = () => {
      if (eventSource === es && !disposed && !suspended) {
        phase = "open";
      }
    };
    es.onerror = () => {
      if (eventSource !== es) return;
      relayEpoch += 1;
      closeAllRemoteSessions(true);
      abortPendingPosts();
      if (es.readyState === 2) {
        eventSource = null;
        if (!disposed && !suspended) phase = "closed";
      } else if (!disposed && !suspended) {
        phase = "connecting";
      }
    };
    es.addEventListener("agent_replaced", () => {
      if (eventSource !== es) return;
      relayEpoch += 1;
      if (!disposed && !suspended) {
        phase = "replaced";
      }
      closeEventSource();
      abortPendingPosts();
      closeAllRemoteSessions(true);
    });
    for (const kind of ["agent_open", "agent_line", "agent_close"]) {
      es.addEventListener(kind, (ev) => {
        if (eventSource !== es) return;
        handleRemoteEvent(kind, ev ? ev.data : "");
      });
    }
  }

  function handleLocalResponse(line) {
    let msg;
    try {
      msg = JSON.parse(line);
    } catch {
      closeLocalBridge("failed", "malformed agent response");
      return;
    }
    const id = msg && typeof msg.id === "number" && Number.isSafeInteger(msg.id) && msg.id > 0 ? msg.id : 0;
    const entry = id > 0 ? pendingCalls.get(id) : undefined;
    if (!entry) return;
    // Delete before settling so re-entrant calls inside .then/.catch see accurate capacity.
    pendingCalls.delete(id);
    if (msg.error && typeof msg.error === "object") {
      entry.reject(makeAgentError(msg.error.code, msg.error.message));
      return;
    }
    entry.resolve(msg.result);
  }

  function handleWorkerMessage(msg) {
    if (!enabled || disposed) return;
    const connID = msg.connID;
    if (!Number.isSafeInteger(connID) || connID <= 0) return;
    if (msg.type === "agentSend") {
      if (connID === bridgeConnID) {
        handleLocalResponse(msg.line);
        return;
      }
      const session = connToRemote.get(connID);
      if (session === undefined) return;
      if (!isAgentUTF8WithinLimit(msg.line, MAX_AGENT_OUTBOUND_BYTES)) {
        failRemoteSession(session);
        return;
      }
      const body = encodeAgentPostLine(session, msg.line);
      if (!body) {
        failRemoteSession(session);
        return;
      }
      enqueuePost(session, body, false);
      return;
    }
    if (msg.type === "agentClose") {
      if (connID === bridgeConnID) {
        bridgeConnID = 0;
        rejectAllPending("closed", "agent session closed");
        return;
      }
      const session = connToRemote.get(connID);
      if (session === undefined) return;
      remoteSessions.delete(session);
      connToRemote.delete(connID);
      enqueuePost(session, JSON.stringify({ op: "close", session }), true);
    }
  }

  function start() {
    if (!enabled || disposed) return;
    api = Object.freeze({
      call: request,
      request,
      close() {
        closeLocalBridge("closed", "agent session closed");
      },
      hello: (params) => request("hello", params),
      windows: (params) => request("windows", params),
      observe: (params) => request("observe", params),
      act: (params) => request("act", params),
      invoke: (params) => request("invoke", params),
      wait: (params) => request("wait", params),
      screenshot: (params) => request("screenshot", params),
    });
    if (win) {
      win.__ambiAgent = api;
    }
    if (relay) {
      connectRelay();
    }
  }

  function suspend() {
    if (!enabled || disposed || suspended) return;
    suspended = true;
    relayEpoch += 1;
    closeEventSource();
    abortPendingPosts();
    closeAllRemoteSessions(true);
    closeLocalBridge("unavailable", "agent bridge suspended");
    phase = "suspended";
  }

  function resume() {
    if (!enabled || disposed || !suspended) return;
    suspended = false;
    phase = relay ? "idle" : "local";
    if (relay) {
      connectRelay();
    }
  }

  function dispose() {
    if (disposed) return;
    disposed = true;
    relayEpoch += 1;
    closeEventSource();
    abortPendingPosts();
    closeAllRemoteSessions(true);
    closeLocalBridge("closed", "agent bridge closed");
    phase = "closed";
    if (win && api && win.__ambiAgent === api) {
      delete win.__ambiAgent;
    }
  }

  return {
    start,
    handleWorkerMessage,
    suspend,
    resume,
    dispose,
    getState() {
      return {
        enabled,
        phase,
        pendingCalls: pendingCalls.size,
        remoteSessions: remoteSessions.size,
      };
    },
  };
}
const OBJECT_URL_REVOKE_DELAY_MS = 10000;
const MIN_FSA_SUFFIX_LEN = 2;
const MAX_FSA_SUFFIX_LEN = 16;

const IMAGE_MIME_PRIORITY = ["image/png", "image/jpeg", "image/bmp", "image/tiff"];
const MEDIA_PREFS_QUERIES = [
  "(prefers-color-scheme: dark)",
  "(prefers-reduced-motion: reduce)",
  "(prefers-contrast: more)",
  "(forced-colors: active)",
  "(prefers-reduced-transparency: reduce)",
];
const DISPLAY_MEDIA_QUERIES = [
  "(color-gamut: p3)",
  "(color-gamut: rec2020)",
  "(dynamic-range: high)",
];
const RESERVED_CLIPBOARD_PREFIXES = ["public.", "com.apple.", "dyn.", "org.nspasteboard."];
const RESERVED_CLIPBOARD_KEYS = new Set([
  "text/plain", "text/html", "text/uri-list", "text/x-moz-url",
  "image/png", "image/jpeg", "image/bmp", "image/tiff",
  "image/webp", "image/gif", "image/svg+xml",
  "targets", "incr", "timestamp", "multiple", "clipboard", "primary", "secondary",
]);

const LIFECYCLE_SUSPEND = 1;
const LIFECYCLE_RESUME = 2;
const LIFECYCLE_UNLOAD = 3;
const LIFECYCLE_PAYLOAD_SIZE = 8;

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

function isFSASuffixCode(ch) {
  return (
    (ch >= 65 && ch <= 90) ||
    (ch >= 97 && ch <= 122) ||
    (ch >= 48 && ch <= 57) ||
    ch === 43 ||
    ch === 46
  );
}

// normalizeFSASuffix normalizes a suffix per WICG FSA rules: leading '.',
// total length in [2, 16], remaining bytes in [A-Za-z0-9+.], no trailing '.'.
export function normalizeFSASuffix(raw) {
  if (typeof raw !== "string" || raw.length === 0) return null;
  const s = raw.startsWith(".") ? raw : `.${raw}`;
  if (s.length < MIN_FSA_SUFFIX_LEN || s.length > MAX_FSA_SUFFIX_LEN || s.endsWith(".")) {
    return null;
  }
  for (let i = 1; i < s.length; i += 1) {
    if (!isFSASuffixCode(s.charCodeAt(i))) return null;
  }
  return s;
}

function isIllegalSaveChar(cp) {
  if (cp < 0x20 || cp === 0x7f) return true;
  return cp === 60 || cp === 62 || cp === 58 || cp === 34 || cp === 47 || cp === 92 || cp === 124 || cp === 63 || cp === 42;
}

function trimTrailingSpaceAndDot(s) {
  return s.replace(/[\s.]+$/u, "");
}

function hasFileExt(name) {
  const dot = name.lastIndexOf(".");
  return dot > 0 && dot < name.length - 1;
}

function firstValidFSASuffix(allowedSuffixes) {
  if (!Array.isArray(allowedSuffixes)) return "";
  for (let i = 0; i < allowedSuffixes.length; i += 1) {
    const norm = normalizeFSASuffix(allowedSuffixes[i]);
    if (norm) return norm;
  }
  return "";
}

// sanitizeSaveFileName applies the 6-step cross-platform save filename cleanup
// bounded strictly to 255 UTF-8 bytes (D2929).
export function sanitizeSaveFileName(raw, allowedSuffixes = []) {
  const input = typeof raw === "string" ? raw : "";
  const slash = Math.max(input.lastIndexOf("/"), input.lastIndexOf("\\"));
  const seg = slash >= 0 ? input.slice(slash + 1) : input;
  let cleaned = "";
  for (const ch of seg) {
    const cp = ch.codePointAt(0);
    if (!isIllegalSaveChar(cp)) cleaned += ch;
  }
  let name = trimTrailingSpaceAndDot(cleaned.trim());
  const firstSuffix = firstValidFSASuffix(allowedSuffixes);
  const suffixBudget = firstSuffix && !hasFileExt(name) ? textEncoder.encode(firstSuffix).byteLength : 0;
  name = trimTrailingSpaceAndDot(truncateUTF8Bytes(name, MAX_FILE_NAME_BYTES - suffixBudget));
  if (name === "" || name === "." || name === "..") {
    name = "download";
  }
  if (firstSuffix && !hasFileExt(name)) {
    const suffixLen = textEncoder.encode(firstSuffix).byteLength;
    if (textEncoder.encode(name).byteLength + suffixLen > MAX_FILE_NAME_BYTES) {
      name = trimTrailingSpaceAndDot(truncateUTF8Bytes(name, MAX_FILE_NAME_BYTES - suffixLen));
      if (name === "" || name === "." || name === "..") {
        name = "download";
      }
    }
    if (!hasFileExt(name) && textEncoder.encode(name + firstSuffix).byteLength <= MAX_FILE_NAME_BYTES) {
      name += firstSuffix;
    }
  }
  return name;
}

function isEscapeKey(ev) {
  return ev?.key === "Escape" || ev?.key === "Esc" || ev?.code === "Escape";
}

function relayEscapeKey(ev) {
  if (typeof ev?.code === "string" && ev.code !== "") {
    return ev.code;
  }
  return isEscapeKey(ev) ? "Escape" : "";
}

function isClipboardShortcut(ev, letter) {
  return ((letter === "c" || letter === "v" || letter === "x") && !ev.shiftKey) ||
    (letter === "v" && Boolean(ev.shiftKey));
}

function isNativePasteKey(ev, isMac) {
  if (!ev || ev.shiftKey || ev.altKey || hasAltGraph(ev)) return false;
  const mods = modsFromEvent(ev);
  const mod = isMac ? (mods & MOD_CMD) !== 0 : (mods & MOD_CTRL) !== 0;
  const otherMod = isMac ? (mods & MOD_CTRL) !== 0 : (mods & MOD_CMD) !== 0;
  if (!mod || otherMod) return false;
  return shortcutLetter(ev, isMac) === "v";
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

export function shouldPreventKeyDefault(ev, syncPolicyBits, isMac, bridgeActive = false, bridgeComposing = false, allowNativePaste = false) {
  if (!ev || isComposingKey(ev) || bridgeComposing) return false;
  if ((syncPolicyBits & SYNC_POLICY_KEY_CAPTURE) !== 0) return true;

  const key = typeof ev.key === "string" ? ev.key : "";
  const code = typeof ev.code === "string" ? ev.code : "";
  const mods = modsFromEvent(ev);
  const mod = isMac ? (mods & MOD_CMD) !== 0 : (mods & MOD_CTRL) !== 0;
  const altMod = (mods & MOD_ALT) !== 0;
  const letter = shortcutLetter(ev, isMac);

  // Intercept Mod+Shift+V (including Mod+Alt+Shift+V) at source so browsers
  // never synthesize a duplicate paste event; it routes through MsgKey.
  if (mod && ev.shiftKey && !hasAltGraph(ev) && letter === "v") {
    return true;
  }
  // Allow strict single-modifier Mod+V only under strict app paste focus.
  if (allowNativePaste && isNativePasteKey(ev, isMac)) {
    return false;
  }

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

// extractDevicePixelContentBox reads the latest matching ResizeObserver entry's
// authoritative devicePixelContentBoxSize. found is false when entries are
// absent or target another element, leaving any prior box untouched; found is
// true with box=null when the matching entry lacks valid positive dimensions.
function extractDevicePixelContentBox(entries, target) {
  if (!Array.isArray(entries) || entries.length === 0) {
    return { found: false, box: null };
  }
  let matched = null;
  for (let i = entries.length - 1; i >= 0; i -= 1) {
    const entry = entries[i];
    if (!entry) continue;
    if (entry.target !== undefined && entry.target !== target) continue;
    matched = entry;
    break;
  }
  if (!matched) {
    return { found: false, box: null };
  }
  const sizeList = matched.devicePixelContentBoxSize;
  const item = Array.isArray(sizeList) ? sizeList[0] : sizeList;
  const inlineSize = item ? item.inlineSize : NaN;
  const blockSize = item ? item.blockSize : NaN;
  if (!Number.isFinite(inlineSize) || !Number.isFinite(blockSize) || inlineSize <= 0 || blockSize <= 0) {
    return { found: true, box: null };
  }
  return {
    found: true,
    box: {
      physWidth: clamp(Math.round(inlineSize), MIN_PHYSICAL, MAX_PHYSICAL),
      physHeight: clamp(Math.round(blockSize), MIN_PHYSICAL, MAX_PHYSICAL),
    },
  };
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

function encodeTextCommit(sessionGen, originKeySeq, rawText, tsMs, fromComposition = false) {
  const truncated = truncateUTF8Bytes(rawText, MAX_TEXT_PAYLOAD_BYTES);
  if (truncated.length === 0) return null;
  const textBytes = textEncoder.encode(truncated);
  const buf = new ArrayBuffer(TEXT_COMMIT_HEADER_SIZE + textBytes.byteLength);
  const dv = new DataView(buf);
  dv.setUint8(0, MSG_TEXT_COMMIT);
  dv.setUint8(1, fromComposition ? TEXT_COMMIT_FLAG_FROM_COMPOSITION : 0);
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

export function encodeSystemPrefs(flags, textScale = 1.0) {
  const scale = typeof textScale === "number" && Number.isFinite(textScale) && textScale >= 0.5 && textScale <= 4.0
    ? textScale
    : 1.0;
  const buf = new ArrayBuffer(SYSTEM_PREFS_PAYLOAD_SIZE);
  const dv = new DataView(buf);
  dv.setUint8(0, MSG_SYSTEM_PREFS);
  dv.setUint8(1, Number(flags) & 0x1f);
  dv.setFloat32(2, scale, true);
  return buf;
}

function normalizeDisplayDim(raw) {
  if (typeof raw !== "number" || !Number.isFinite(raw) || raw <= 0) {
    return 0;
  }
  return Math.fround(Math.min(raw, MAX_LOGICAL));
}

export function encodeDisplay(hdr, colorGamut, screenW, screenH) {
  const gamut =
    colorGamut === COLOR_GAMUT_REC2020
      ? COLOR_GAMUT_REC2020
      : (colorGamut === COLOR_GAMUT_DISPLAY_P3 ? COLOR_GAMUT_DISPLAY_P3 : COLOR_GAMUT_SRGB);
  const buf = new ArrayBuffer(DISPLAY_PAYLOAD_SIZE);
  const dv = new DataView(buf);
  dv.setUint8(0, MSG_DISPLAY);
  dv.setUint8(1, hdr ? DISPLAY_FLAG_HDR : 0);
  dv.setUint8(2, gamut);
  dv.setUint8(3, 0);
  dv.setFloat32(4, normalizeDisplayDim(screenW), true);
  dv.setFloat32(8, normalizeDisplayDim(screenH), true);
  return buf;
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

function canonicalLocaleTag(raw, intlObj) {
  if (typeof raw !== "string" || raw.length === 0) return "";
  let tag = raw;
  if (intlObj && typeof intlObj.getCanonicalLocales === "function") {
    try {
      const res = intlObj.getCanonicalLocales(raw);
      if (!Array.isArray(res) || res.length === 0) return "";
      tag = String(res[0]);
    } catch {
      return "";
    }
  }
  if (textEncoder.encode(tag).byteLength > MAX_LOCALE_TAG_BYTES) return "";
  return isValidBCP47Basic(tag) ? tag : "";
}

function cleanLocaleSep(raw) {
  if (typeof raw !== "string" || raw.length === 0) return "";
  if (textEncoder.encode(raw).byteLength > MAX_LOCALE_SEP_BYTES) return "";
  for (const ch of raw) {
    const cp = ch.codePointAt(0);
    if (cp < 0x20 || (cp >= 0x7f && cp < 0xa0)) return "";
  }
  return raw;
}

function sampleHourCycle(intlObj, tag) {
  if (!intlObj || typeof intlObj.DateTimeFormat !== "function") return 0;
  try {
    const opts = new intlObj.DateTimeFormat(tag || undefined, { hour: "numeric" }).resolvedOptions();
    if (opts?.hourCycle === "h11" || opts?.hourCycle === "h12") return 12;
    if (opts?.hourCycle === "h23" || opts?.hourCycle === "h24") return 24;
    if (opts?.hour12 === true) return 12;
    if (opts?.hour12 === false) return 24;
  } catch {
    return 0;
  }
  return 0;
}

function sampleFirstWeekday(intlObj, tag) {
  if (!intlObj || typeof intlObj.Locale !== "function" || !tag) return 0;
  try {
    const loc = new intlObj.Locale(tag);
    const info = typeof loc.getWeekInfo === "function" ? loc.getWeekInfo() : loc.weekInfo;
    const firstDay = info?.firstDay;
    if (firstDay === 7) return 1; // ISO Sunday -> wire 1
    if (typeof firstDay === "number" && firstDay >= 1 && firstDay <= 6) return firstDay + 1;
  } catch {
    return 0;
  }
  return 0;
}

function deriveGroupingFromParts(parts) {
  let decimalSep = "";
  let groupingSep = "";
  const groupLens = [];
  let sawGroup = false;
  for (let i = 0; i < parts.length; i += 1) {
    const p = parts[i];
    if (p.type === "decimal") {
      decimalSep = cleanLocaleSep(p.value);
      break;
    }
    if (p.type === "group") {
      sawGroup = true;
      if (!groupingSep) groupingSep = cleanLocaleSep(p.value);
      continue;
    }
    if (p.type === "integer") {
      groupLens.push(p.value.length);
    }
  }
  if (!sawGroup) {
    return { decimalSep, groupingSep: "", kind: 1, count: 0, repeatLast: 0, sizes: [0, 0, 0, 0, 0, 0, 0, 0] };
  }
  if (groupLens.length < 2) {
    return { decimalSep, groupingSep, kind: 0, count: 0, repeatLast: 0, sizes: [0, 0, 0, 0, 0, 0, 0, 0] };
  }
  const rtl = groupLens.reverse();
  const msb = rtl[rtl.length - 1];
  const full = rtl.slice(0, rtl.length - 1);
  const last = full[full.length - 1];
  while (full.length > 1 && full[full.length - 1] === last && full[full.length - 2] === last) {
    full.pop();
  }
  if (full.length < 1 || full.length > 8 || full.some((n) => n < 1 || n > 9)) {
    return { decimalSep, groupingSep, kind: 0, count: 0, repeatLast: 0, sizes: [0, 0, 0, 0, 0, 0, 0, 0] };
  }
  const sizes = [0, 0, 0, 0, 0, 0, 0, 0];
  for (let i = 0; i < full.length; i += 1) {
    sizes[i] = full[i];
  }
  const repeatLast = msb <= last ? 1 : 0;
  return { decimalSep, groupingSep, kind: 2, count: full.length, repeatLast, sizes };
}

function sampleNumberPrefs(intlObj, tag) {
  const empty = { decimalSep: "", groupingSep: "", kind: 0, count: 0, repeatLast: 0, sizes: [0, 0, 0, 0, 0, 0, 0, 0] };
  if (!intlObj || typeof intlObj.NumberFormat !== "function") return empty;
  try {
    const nf = new intlObj.NumberFormat(tag || undefined);
    if (typeof nf.formatToParts !== "function") return empty;
    return deriveGroupingFromParts(nf.formatToParts(123456789.12));
  } catch {
    return empty;
  }
}

function isValidGroupingWire(kind, count, repeatLast, sizes) {
  if (!Array.isArray(sizes) || sizes.length < 8) return false;
  if (kind === 0 || kind === 1) {
    if (count !== 0 || repeatLast) return false;
    for (let i = 0; i < 8; i += 1) {
      if ((sizes[i] || 0) !== 0) return false;
    }
    return true;
  }
  if (kind === 2) {
    if (typeof count !== "number" || !Number.isInteger(count) || count < 1 || count > 8) return false;
    for (let i = 0; i < count; i += 1) {
      const sz = sizes[i];
      if (typeof sz !== "number" || !Number.isInteger(sz) || sz < 1 || sz > 9) return false;
    }
    for (let i = count; i < 8; i += 1) {
      if ((sizes[i] || 0) !== 0) return false;
    }
    return true;
  }
  return false;
}

export function encodeLocale(sample) {
  const opts = sample ?? {};
  const intlObj = opts.intl ?? (typeof Intl !== "undefined" ? Intl : null);
  const rawRegional = opts.regionalFormat ?? (() => {
    try {
      return typeof intlObj?.DateTimeFormat === "function"
        ? (new intlObj.DateTimeFormat().resolvedOptions?.().locale ?? "")
        : "";
    } catch {
      return "";
    }
  })();
  const regional = canonicalLocaleTag(rawRegional, intlObj);

  const rawLangs = Array.isArray(opts.languages) && opts.languages.length > 0
    ? opts.languages
    : (typeof opts.language === "string" && opts.language ? [opts.language] : []);
  const langs = [];
  const seen = new Set();
  for (let i = 0; i < rawLangs.length && langs.length < MAX_LOCALE_LANGUAGES; i += 1) {
    const tag = canonicalLocaleTag(rawLangs[i], intlObj);
    if (tag && !seen.has(tag)) {
      seen.add(tag);
      langs.push(tag);
    }
  }

  const num = opts.numberPrefs ?? sampleNumberPrefs(intlObj, regional);
  const decStr = cleanLocaleSep(num.decimalSep);
  const grpStr = cleanLocaleSep(num.groupingSep);
  const hourCycle = opts.hourCycle ?? sampleHourCycle(intlObj, regional);
  const firstWeekday = opts.firstWeekday ?? sampleFirstWeekday(intlObj, regional);
  const safeHourCycle = (hourCycle === 12 || hourCycle === 24) ? hourCycle : 0;
  const safeWeekday = (typeof firstWeekday === "number" && firstWeekday >= 1 && firstWeekday <= 7) ? firstWeekday : 0;
  const rawKind = num?.kind;
  const rawCount = num?.count ?? 0;
  const rawRepeat = Boolean(num?.repeatLast);
  const rawSizes = num?.sizes;
  const validNum = isValidGroupingWire(rawKind, rawCount, rawRepeat, rawSizes);
  const kind = validNum ? rawKind : 0;
  const count = kind === 2 ? rawCount : 0;
  const repeatLast = kind === 2 && rawRepeat ? 1 : 0;
  const sizes = kind === 2 ? rawSizes : [0, 0, 0, 0, 0, 0, 0, 0];

  const regBytes = textEncoder.encode(regional);
  const decBytes = textEncoder.encode(decStr);
  const grpBytes = textEncoder.encode(grpStr);
  let total = LOCALE_HEADER_SIZE + 2 + regBytes.byteLength + 2 + decBytes.byteLength + 2 + grpBytes.byteLength;
  const fitLangBytes = [];
  for (let i = 0; i < langs.length; i += 1) {
    const lb = textEncoder.encode(langs[i]);
    if (total + 2 + lb.byteLength > MAX_LOCALE_PAYLOAD_BYTES) break;
    total += 2 + lb.byteLength;
    fitLangBytes.push(lb);
  }

  const buf = new ArrayBuffer(total);
  const dv = new DataView(buf);
  const out = new Uint8Array(buf);
  dv.setUint8(0, MSG_LOCALE);
  dv.setUint8(1, safeHourCycle);
  dv.setUint8(2, safeWeekday);
  dv.setUint8(3, kind);
  dv.setUint8(4, count);
  dv.setUint8(5, repeatLast);
  for (let i = 0; i < 8; i += 1) dv.setUint8(6 + i, sizes[i] || 0);
  dv.setUint16(14, fitLangBytes.length, true);

  let pos = LOCALE_HEADER_SIZE;
  const writeStr = (bytes) => {
    dv.setUint16(pos, bytes.byteLength, true);
    pos += 2;
    out.set(bytes, pos);
    pos += bytes.byteLength;
  };
  writeStr(regBytes);
  writeStr(decBytes);
  writeStr(grpBytes);
  for (let i = 0; i < fitLangBytes.length; i += 1) {
    writeStr(fitLangBytes[i]);
  }
  return buf;
}

function sameByteArrays(a, b) {
  if (!a || !b || a.byteLength !== b.byteLength) return false;
  for (let i = 0; i < a.byteLength; i += 1) {
    if (a[i] !== b[i]) return false;
  }
  return true;
}

function parseURIListText(raw) {
  if (typeof raw !== "string" || raw.length === 0) return [];
  const out = [];
  let total = 0;
  const lines = raw.split(/\r?\n/);
  for (let i = 0; i < lines.length && out.length < 1024; i += 1) {
    const line = lines[i].trim();
    if (!line || line.startsWith("#")) continue;
    let hasCtrl = false;
    for (let j = 0; j < line.length; j += 1) {
      const c = line.charCodeAt(j);
      if (c < 0x20 || c === 0x7f) {
        hasCtrl = true;
        break;
      }
    }
    if (hasCtrl) continue;
    const m = /^([A-Za-z][A-Za-z0-9+.-]+):/.exec(line);
    if (!m || m[1].toLowerCase() === "file") continue;
    const bytes = textEncoder.encode(line).byteLength;
    if (total + bytes > MAX_CLIP_DATA_BYTES) break;
    total += bytes;
    out.push(line);
  }
  return out;
}

function validateCustomKeyJS(key) {
  if (typeof key !== "string" || key.length === 0 || key.length > MAX_CUSTOM_KEY_BYTES) return false;
  for (let i = 0; i < key.length; i += 1) {
    const c = key.charCodeAt(i);
    if (c < 0x21 || c > 0x7e) return false;
  }
  const lower = key.toLowerCase();
  for (let i = 0; i < RESERVED_CLIPBOARD_PREFIXES.length; i += 1) {
    if (lower.startsWith(RESERVED_CLIPBOARD_PREFIXES[i])) return false;
  }
  const base = lower.split(";", 1)[0];
  return !RESERVED_CLIPBOARD_KEYS.has(base);
}

function pickPasteImageFile(cd) {
  if (!cd) return null;
  let best = null;
  let bestRank = IMAGE_MIME_PRIORITY.length;
  const consider = (type, file) => {
    if (!file || typeof file.arrayBuffer !== "function") return;
    const norm = typeof type === "string" ? type.toLowerCase().split(";", 1)[0].trim() : "";
    const rank = IMAGE_MIME_PRIORITY.indexOf(norm);
    if (rank >= 0 && rank < bestRank) {
      bestRank = rank;
      best = { type: norm, file };
    }
  };
  if (cd.items && typeof cd.items.length === "number") {
    for (let i = 0; i < cd.items.length; i += 1) {
      const it = cd.items[i];
      if (it && it.kind === "file") {
        const f = typeof it.getAsFile === "function" ? it.getAsFile() : null;
        consider(it.type || f?.type, f);
      }
    }
  }
  if (!best && cd.files && typeof cd.files.length === "number") {
    for (let i = 0; i < cd.files.length; i += 1) {
      const f = cd.files[i];
      consider(f?.type, f);
    }
  }
  return best;
}

function encodePageLifecycle(phase, docVisible, recoveryEpoch = 0) {
  const buf = new ArrayBuffer(LIFECYCLE_PAYLOAD_SIZE);
  const dv = new DataView(buf);
  dv.setUint8(0, MSG_PAGE_LIFECYCLE);
  dv.setUint8(1, phase);
  dv.setUint8(2, docVisible ? 1 : 0);
  dv.setUint8(3, 0);
  dv.setUint32(4, recoveryEpoch >>> 0, true);
  return buf;
}

function encodeAXActivate(active) {
  const buf = new ArrayBuffer(2);
  const dv = new DataView(buf);
  dv.setUint8(0, MSG_AX_ACTIVATE);
  dv.setUint8(1, active ? 1 : 0);
  return buf;
}

function encodeAXAction(actionCode, nodeID, actionEpoch) {
  const buf = new ArrayBuffer(16);
  const dv = new DataView(buf);
  dv.setUint8(0, MSG_AX_ACTION);
  dv.setUint8(1, actionCode & 0xff);
  dv.setUint8(2, 0);
  dv.setUint8(3, 0);
  dv.setUint32(4, nodeID >>> 0, true);
  dv.setUint32(8, actionEpoch >>> 0, true);
  dv.setUint32(12, 0, true);
  return buf;
}

function encodeAXSetValue(nodeID, actionEpoch, rawValue) {
  const truncated = truncateUTF8Bytes(rawValue, MAX_AX_VALUE_BYTES);
  const valBytes = textEncoder.encode(truncated);
  const buf = new ArrayBuffer(16 + valBytes.byteLength);
  const dv = new DataView(buf);
  dv.setUint8(0, MSG_AX_SET_VALUE);
  dv.setUint8(1, 0);
  dv.setUint16(2, valBytes.byteLength, true);
  dv.setUint32(4, nodeID >>> 0, true);
  dv.setUint32(8, actionEpoch >>> 0, true);
  dv.setUint32(12, 0, true);
  new Uint8Array(buf).set(valBytes, 16);
  return buf;
}

function insertBeforeCompat(parent, node, ref) {
  if (!parent || !node) return;
  if (typeof parent.insertBefore === "function") {
    parent.insertBefore(node, ref ?? null);
    return;
  }
  if (typeof parent.appendChild === "function") {
    parent.appendChild(node);
  }
}

function removeAttrCompat(el, name) {
  if (!el) return;
  if (typeof el.removeAttribute === "function") {
    el.removeAttribute(name);
    return;
  }
  if (typeof el.setAttribute === "function") {
    el.setAttribute(name, "");
  }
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

function removeElementSafe(el) {
  if (el && typeof el.remove === "function") {
    try {
      el.remove();
    } catch {
      // Ignore teardown removal errors.
    }
  }
}

function removeChildNodeSafe(parent, child) {
  if (parent && typeof parent.removeChild === "function") {
    try {
      parent.removeChild(child);
      return;
    } catch {
      // Fall back to direct node removal when detached.
    }
  }
  removeElementSafe(child);
}

function clearElementChildren(el) {
  if (!el) return;
  while (el.firstChild && typeof el.removeChild === "function") {
    el.removeChild(el.firstChild);
  }
  if (Array.isArray(el.children) && el.children.length > 0) {
    for (let i = el.children.length - 1; i >= 0; i -= 1) {
      removeElementSafe(el.children[i]);
    }
    if (typeof el.removeChild !== "function") {
      el.children.length = 0;
    }
  }
}

function isRangeStepPrevented(ev, isMac) {
  if (!ev || !SLIDER_STEP_KEYS.has(ev.key)) return false;
  const key = typeof ev.key === "string" ? ev.key : "";
  const code = typeof ev.code === "string" ? ev.code : "";
  const mods = modsFromEvent(ev);
  const mod = isMac ? (mods & MOD_CMD) !== 0 : (mods & MOD_CTRL) !== 0;
  const altMod = (mods & MOD_ALT) !== 0;
  const letter = shortcutLetter(ev, isMac);
  return !isBrowserKeepShortcut(ev, key, code, letter, mod, altMod, isMac, true);
}

function resolveSharedParentContainer(getCanvas, getContainer, doc) {
  const c = getCanvas();
  return (c && c.parentNode) || getContainer() || (doc ? doc.body : null);
}

function isNodeWithin(node, container) {
  if (!node || !container) return false;
  if (node === container) return true;
  if (typeof container.contains === "function") return Boolean(container.contains(node));
  for (let cur = node.parentNode; cur; cur = cur.parentNode) {
    if (cur === container) return true;
  }
  return false;
}

function setAriaHiddenSafe(el, hidden, doc) {
  if (!el) return false;
  if (hidden) {
    if (doc && isNodeWithin(doc.activeElement, el)) return false;
    el.setAttribute("aria-hidden", "true");
    return true;
  }
  removeAttrCompat(el, "aria-hidden");
  return true;
}

function syncDirectTextNode(el, wantText, doc) {
  if (!el) return;
  const hasChildNodes = el.childNodes != null && typeof el.childNodes.length === "number";
  if (hasChildNodes && typeof doc?.createTextNode === "function") {
    const textNodes = [];
    for (let i = 0; i < el.childNodes.length; i += 1) {
      const cn = el.childNodes[i];
      if (cn && cn.nodeType === 3) textNodes.push(cn);
    }
    if (wantText === "") {
      for (let i = 0; i < textNodes.length; i += 1) {
        removeChildNodeSafe(el, textNodes[i]);
      }
      return;
    }
    if (textNodes.length > 0) {
      if (textNodes[0].nodeValue !== wantText) textNodes[0].nodeValue = wantText;
      for (let i = 1; i < textNodes.length; i += 1) {
        removeChildNodeSafe(el, textNodes[i]);
      }
      return;
    }
    insertBeforeCompat(el, doc.createTextNode(wantText), el.firstChild ?? null);
    return;
  }
  // Minimal fake-DOM fallback: only write textContent when no element children remain.
  if (!el.children || el.children.length === 0) {
    el.textContent = wantText;
  }
}

function samePublishedHost(a, b) {
  return a.id === b.id && a.gen === b.gen;
}

function makeFocusClaim(state, hostID = "", gen = 0, pending = false) {
  return { state, hostID, gen, pending };
}

function isNeutralFocusNode(el, doc) {
  return el == null || (doc != null && (el === doc.body || el === doc.documentElement));
}

function classifyFocusEvidence(el, ctx) {
  const { doc, canvas, hostBridge, textBridge, ariaBridge, hostNodes } = ctx;
  if (isNeutralFocusNode(el, doc)) {
    return { kind: "NEUTRAL", hostID: "", gen: 0 };
  }
  if (hostBridge?.isOwnNode(el)) {
    const entry = hostBridge.findEntryByElement(el);
    if (entry && !entry.closed && hostBridge.isEntryInteractive(entry)) {
      return { kind: "LIVE_HOST", hostID: entry.id, gen: entry.gen };
    }
    return { kind: "STALE_HOST", hostID: entry ? entry.id : "", gen: entry ? entry.gen : 0 };
  }
  if (hostNodes.has(el)) {
    return { kind: "STALE_HOST", hostID: "", gen: 0 };
  }
  if (el === canvas || textBridge?.isOwnNode(el) || ariaBridge?.isOwnNode(el)) {
    return { kind: "APP", hostID: "", gen: 0 };
  }
  // A detached node can no longer hold DOM focus; treat stale activeElement references as neutral.
  if (el.isConnected === false) {
    return { kind: "NEUTRAL", hostID: "", gen: 0 };
  }
  return { kind: "EXTERNAL", hostID: "", gen: 0 };
}

function reduceDOMEvidence(prevClaim, ev, ctx) {
  switch (ev.kind) {
    case "NEUTRAL":
      return prevClaim;
    case "EXTERNAL":
      return makeFocusClaim("EXTERNAL");
    case "LIVE_HOST":
      return makeFocusClaim("LIVE_HOST", ev.hostID, ev.gen, false);
    case "STALE_HOST": {
      if (prevClaim.state === "EXTERNAL") return prevClaim;
      if (prevClaim.state === "STALE_HOST" && prevClaim.pending) {
        const entry = ctx?.hostBridge?.getEntry(prevClaim.hostID, prevClaim.gen);
        if (
          entry &&
          !entry.closed &&
          entry.specFocus &&
          ctx.hostBridge.isEntryInteractiveIgnoringWindow(entry) &&
          (!ctx?.canArbitrate || !ctx.hostBridge.isEntryInteractive(entry))
        ) {
          return prevClaim;
        }
      }
      return makeFocusClaim("APP");
    }
    case "APP":
      return makeFocusClaim("APP");
    default:
      return prevClaim;
  }
}

function reduceProgrammaticFocus(prevClaim, ctx) {
  const { domEvidence, textBusy, hostBridge, canArbitrate } = ctx;
  // Do not persist sticky EXTERNAL solely from a programmatic probe without a real focus event;
  // planFocusCommit still suppresses .focus() and reports windowFocused=false while domIsExternal.
  if (domEvidence.kind === "EXTERNAL" || prevClaim.state === "EXTERNAL") {
    return prevClaim;
  }
  if (prevClaim.state === "LIVE_HOST") {
    const entry = hostBridge?.getEntry(prevClaim.hostID, prevClaim.gen);
    if (entry && !entry.closed && hostBridge.isEntryInteractive(entry)) {
      return prevClaim;
    }
    return makeFocusClaim("APP");
  }
  if (textBusy) {
    return makeFocusClaim("APP");
  }
  if (prevClaim.state === "STALE_HOST") {
    if (!prevClaim.pending) return makeFocusClaim("APP");
    const entry = hostBridge?.getEntry(prevClaim.hostID, prevClaim.gen);
    if (!entry || entry.closed || !entry.specFocus || !hostBridge.isEntryInteractiveIgnoringWindow(entry)) {
      return makeFocusClaim("APP");
    }
    return (canArbitrate && hostBridge.isEntryInteractive(entry))
      ? makeFocusClaim("LIVE_HOST", entry.id, entry.gen, false)
      : prevClaim;
  }
  return makeFocusClaim("APP");
}

function reducePageshowFocus(prevClaim, ctx) {
  const { domEvidence, hostBridge, canArbitrate } = ctx;
  if (domEvidence.kind !== "NEUTRAL") {
    return reduceDOMEvidence(prevClaim, domEvidence, ctx);
  }
  if (prevClaim.state === "EXTERNAL") {
    return makeFocusClaim("EXTERNAL");
  }
  if (prevClaim.state !== "LIVE_HOST" && prevClaim.state !== "STALE_HOST") {
    return makeFocusClaim("APP");
  }
  const entry = hostBridge?.getEntry(prevClaim.hostID, prevClaim.gen);
  // BFCache resume restores a neutral body only for the same (id, gen) with explicit specFocus.
  if (!entry || entry.closed || !entry.specFocus || !hostBridge.isEntryInteractiveIgnoringWindow(entry)) {
    return makeFocusClaim("APP");
  }
  return (canArbitrate && hostBridge.isEntryInteractive(entry))
    ? makeFocusClaim("LIVE_HOST", entry.id, entry.gen, false)
    : makeFocusClaim("STALE_HOST", entry.id, entry.gen, true);
}

function reduceHostFocusRequest(prevClaim, entry, ctx) {
  const { textBusy, canArbitrate, hostBridge, domIsExternal } = ctx;
  if (!entry || entry.closed) return prevClaim;
  if (prevClaim.state === "EXTERNAL" || domIsExternal) return prevClaim;
  if (textBusy) return prevClaim.state === "STALE_HOST" ? makeFocusClaim("APP") : prevClaim;
  if (!hostBridge?.isEntryInteractiveIgnoringWindow(entry)) return prevClaim;
  return (canArbitrate && hostBridge.isEntryInteractive(entry))
    ? makeFocusClaim("LIVE_HOST", entry.id, entry.gen, false)
    : makeFocusClaim("STALE_HOST", entry.id, entry.gen, true);
}

function reduceFocusClaim(prevClaim, action, ctx) {
  switch (action.type) {
    case "dom_evidence":
      return reduceDOMEvidence(prevClaim, action.evidence, ctx);
    case "claim_app":
      return makeFocusClaim("APP");
    case "text_bridge_activate":
      return prevClaim.state === "EXTERNAL" ? prevClaim : makeFocusClaim("APP");
    case "programmatic_focus":
      return reduceProgrammaticFocus(prevClaim, ctx);
    case "pageshow":
      return reducePageshowFocus(prevClaim, ctx);
    case "host_focus_request":
      return reduceHostFocusRequest(prevClaim, action.entry, ctx);
    case "host_revoke":
      if (
        (prevClaim.state === "LIVE_HOST" || prevClaim.state === "STALE_HOST") &&
        prevClaim.hostID === action.hostID &&
        prevClaim.gen === action.gen
      ) {
        return makeFocusClaim("APP");
      }
      return prevClaim;
    case "host_revoke_all":
      return (prevClaim.state === "LIVE_HOST" || prevClaim.state === "STALE_HOST")
        ? makeFocusClaim("APP")
        : prevClaim;
    case "host_suspend_hide": {
      if (prevClaim.state !== "LIVE_HOST") return prevClaim;
      const entry = ctx.hostBridge?.getEntry(prevClaim.hostID, prevClaim.gen);
      if (entry && !entry.closed && entry.specFocus) {
        return makeFocusClaim("STALE_HOST", entry.id, entry.gen, true);
      }
      return makeFocusClaim("APP");
    }
    default:
      return prevClaim;
  }
}

function resolveFocusTarget(claim, ctx) {
  const { canvas, textBridge, ariaBridge, hostBridge, domIsExternal, allowTakeover } = ctx;
  if (claim.state === "EXTERNAL" || (domIsExternal && !allowTakeover)) return { domTarget: null, wantHost: null };
  if (claim.state === "LIVE_HOST") {
    const entry = hostBridge?.getEntry(claim.hostID, claim.gen);
    if (entry && !entry.closed && hostBridge.isEntryInteractive(entry) && entry.iframe) {
      return { domTarget: entry.iframe, wantHost: { id: entry.id, gen: entry.gen } };
    }
    return { domTarget: null, wantHost: null };
  }
  if (claim.state !== "APP") return { domTarget: null, wantHost: null };
  const tb = textBridge;
  if (tb?.isActive()) return { domTarget: tb.preferredFocusNode(canvas), wantHost: null };
  const ariaTarget = ariaBridge?.getFocusableTarget();
  return { domTarget: ariaTarget || canvas, wantHost: null };
}

function planFocusCommit(claim, ctx) {
  const { canArbitrate, osWindowFocused, isStopped, pageSuspended, pageUnloading, domIsExternal, allowTakeover } = ctx;
  const resolved = resolveFocusTarget(claim, ctx);
  const blockedByDOMExternal = domIsExternal && !allowTakeover;
  const nextHost = (!isStopped && !pageSuspended && !pageUnloading && !blockedByDOMExternal && claim.state === "LIVE_HOST" && resolved.wantHost)
    ? resolved.wantHost
    : { id: "", gen: 0 };
  // Window focus event reflects OS focus + APP ownership (independent of canvasVisible so Hidden:true
  // and BFCache golden tests match existing init/blur/pageshow contract), while DOM .focus() stays gated by canArbitrate.
  const nextWindowFocused = !isStopped && !pageSuspended && !pageUnloading && !blockedByDOMExternal && osWindowFocused && claim.state === "APP";
  return {
    canArbitrate,
    domTarget: canArbitrate ? resolved.domTarget : null,
    wantHost: resolved.wantHost,
    nextHost,
    nextWindowFocused,
  };
}

function createFocusArbiter(deps) {
  const {
    doc,
    win,
    getCanvas,
    getTextBridge,
    getAriaBridge,
    getHostBridge,
    isStopped,
    isCanvasVisible,
    isPageSuspended,
    isPageUnloading,
    isOSWindowFocused,
    setOSWindowFocused,
    withInternalFocusTransfer,
    onWindowFocusLost,
    onStrictPasteTargetChange,
    onPublishHostFocus,
    onPublishWindowFocus,
    onDOMFocusObserved,
  } = deps;

  // Single SSOT for focus ownership across canvas, ARIA, TextBridge, HostWebView, and external DOM.
  let focusClaim = makeFocusClaim("APP");
  const hostNodes = new WeakSet();
  let publishedHost = { id: "", gen: 0 };
  let publishedWindowFocused = false;
  let txnDepth = 0;
  let activeTxn = null;

  function refreshOSWindowFocus() {
    if (typeof doc?.hasFocus === "function") {
      setOSWindowFocused?.(doc.hasFocus());
    }
  }

  function canApplyPresentation() {
    return !isStopped() && isCanvasVisible() && !isPageSuspended() && !isPageUnloading();
  }

  function canArbitrateFocus() {
    return canApplyPresentation() && isOSWindowFocused();
  }

  function isOwnNode(el) {
    if (!el) return false;
    return Boolean(getTextBridge()?.isOwnNode(el) || getAriaBridge()?.isOwnNode(el));
  }

  function isInteractiveNode(el) {
    if (!el) return false;
    return Boolean(getTextBridge()?.isOwnNode(el) || getAriaBridge()?.isInteractiveNode(el));
  }

  function buildCtx(allowTakeover = false) {
    const tb = getTextBridge();
    const base = {
      doc,
      canvas: getCanvas(),
      hostBridge: getHostBridge(),
      textBridge: tb,
      ariaBridge: getAriaBridge(),
      hostNodes,
      textBusy: Boolean(tb?.isActive() || tb?.isComposing()),
      canArbitrate: canArbitrateFocus(),
      osWindowFocused: Boolean(isOSWindowFocused()),
      isStopped: Boolean(isStopped()),
      pageSuspended: isPageSuspended(),
      pageUnloading: isPageUnloading(),
      allowTakeover: Boolean(allowTakeover),
    };
    base.domIsExternal = classifyFocusEvidence(doc ? doc.activeElement : null, base).kind === "EXTERNAL";
    return base;
  }

  function blurStaleHost(el) {
    if (!el || !hostNodes.has(el) || typeof el.blur !== "function") return;
    try {
      el.blur();
    } catch {
      // Ignore blur errors during hide, modal lock, or teardown.
    }
  }

  function flushDeferred(txn) {
    if (!txn) return;
    while (txn.afterBarrier.length > 0) {
      const tasks = txn.afterBarrier.splice(0, txn.afterBarrier.length);
      for (let i = 0; i < tasks.length; i += 1) {
        tasks[i]();
      }
    }
  }

  function observeDOMEvidence(el, ctx) {
    const ev = classifyFocusEvidence(el, ctx);
    onDOMFocusObserved?.(el, ev);
    return ev;
  }

  function blurActiveHostAndReconcile(activeEl, ctx) {
    let movedToOwner = false;
    withInternalFocusTransfer(() => {
      blurStaleHost(activeEl);
      const afterBlurEl = doc ? doc.activeElement : null;
      if (afterBlurEl === activeEl) return;
      const afterEv = observeDOMEvidence(afterBlurEl, ctx);
      if (afterEv.kind === "EXTERNAL" || afterEv.kind === "LIVE_HOST") {
        focusClaim = reduceDOMEvidence(focusClaim, afterEv, ctx);
        movedToOwner = true;
      }
    });
    return movedToOwner;
  }

  function runFocusBarrier(txn) {
    const ctx = buildCtx(txn.allowTakeover);
    let plan = planFocusCommit(focusClaim, ctx);
    const activeEl = doc ? doc.activeElement : null;
    const shouldBlurActiveHost = Boolean(txn.blurActiveHost && activeEl && hostNodes.has(activeEl));
    if (txn.observeOnly) {
      const blurred = shouldBlurActiveHost && blurActiveHostAndReconcile(activeEl, ctx);
      const hadDeferred = txn.afterBarrier.length > 0;
      flushDeferred(txn);
      if (blurred || hadDeferred) {
        plan = planFocusCommit(focusClaim, buildCtx(txn.allowTakeover));
      }
      return plan;
    }
    const target = plan.domTarget;
    if (!plan.canArbitrate || !target) {
      if (shouldBlurActiveHost && blurActiveHostAndReconcile(activeEl, ctx)) {
        plan = planFocusCommit(focusClaim, buildCtx(txn.allowTakeover));
      }
      flushDeferred(txn);
      return plan;
    }
    let abortedByBlur = false;
    if (activeEl !== target && typeof target.focus === "function") {
      if (activeEl && hostNodes.has(activeEl) && blurActiveHostAndReconcile(activeEl, ctx)) {
        abortedByBlur = true;
      } else {
        withInternalFocusTransfer(() => {
          if (!plan.wantHost) {
            removeAttrCompat(target, "aria-hidden");
          }
          target.focus({ preventScroll: true });
        });
      }
    }
    if (!abortedByBlur && plan.wantHost && doc && doc.activeElement !== target) {
      focusClaim = makeFocusClaim("STALE_HOST", plan.wantHost.id, plan.wantHost.gen, false);
    }
    flushDeferred(txn);
    return planFocusCommit(focusClaim, buildCtx(txn.allowTakeover));
  }

  function publishFocusCommit(txn, plan) {
    const activeEl = doc ? doc.activeElement : null;
    onStrictPasteTargetChange?.(activeEl);
    if (isPageSuspended()) return;
    if (!samePublishedHost(publishedHost, plan.nextHost)) {
      const prev = publishedHost;
      publishedHost = plan.nextHost;
      onPublishHostFocus?.(prev, publishedHost);
    }
    const nextWin = plan.nextWindowFocused;
    const changed = nextWin !== publishedWindowFocused;
    publishedWindowFocused = nextWin;
    if (!nextWin && changed) {
      onWindowFocusLost?.();
    }
    if ((changed || txn.forcePublish) && !isPageUnloading()) {
      onPublishWindowFocus?.(nextWin);
    }
  }

  function makeTxnHandle(txn) {
    const dispatch = (action) => {
      const ctx = buildCtx();
      if (action.type === "programmatic_focus") {
        ctx.domEvidence = classifyFocusEvidence(doc ? doc.activeElement : null, ctx);
      }
      focusClaim = reduceFocusClaim(focusClaim, action, ctx);
    };
    return {
      observeDOM(el) {
        const ctx = buildCtx();
        const evidence = observeDOMEvidence(el, ctx);
        focusClaim = reduceFocusClaim(focusClaim, { type: "dom_evidence", evidence }, ctx);
      },
      observePageshow() {
        const ctx = buildCtx();
        ctx.domEvidence = classifyFocusEvidence(doc ? doc.activeElement : null, ctx);
        focusClaim = reduceFocusClaim(focusClaim, { type: "pageshow" }, ctx);
      },
      claimApp() {
        txn.allowTakeover = true;
        dispatch({ type: "claim_app" });
      },
      claimTextBridgeActivate() {
        dispatch({ type: "text_bridge_activate" });
      },
      requestProgrammatic() {
        dispatch({ type: "programmatic_focus" });
      },
      requestHostFocus(entry) {
        dispatch({ type: "host_focus_request", entry });
      },
      revokeHost(hostID, gen) {
        dispatch({ type: "host_revoke", hostID, gen });
      },
      revokeAllHosts() {
        dispatch({ type: "host_revoke_all" });
      },
      suspendHideHost() {
        dispatch({ type: "host_suspend_hide" });
      },
      noteBlurActiveHost() {
        txn.blurActiveHost = true;
      },
      afterBarrier(fn) {
        if (typeof fn === "function") {
          txn.afterBarrier.push(fn);
        }
      },
      barrier() {
        return runFocusBarrier(txn);
      },
    };
  }

  function runFocusTxn(_reason, mutate, opts = {}) {
    if (isStopped()) return;
    const isRoot = txnDepth === 0;
    const txn = isRoot
      ? {
        forcePublish: Boolean(opts.forcePublish),
        observeOnly: Boolean(opts.observeOnly),
        allowTakeover: false,
        blurActiveHost: false,
        afterBarrier: [],
      }
      : activeTxn;
    if (opts.forcePublish) txn.forcePublish = true;
    activeTxn = txn;
    txnDepth += 1;
    const handle = makeTxnHandle(txn);
    let plan = null;
    let thrown = false;
    let savedErr;
    try {
      try {
        if (typeof mutate === "function") {
          mutate(handle);
        }
      } catch (err) {
        thrown = true;
        savedErr = err;
      } finally {
        if (isRoot) {
          plan = runFocusBarrier(txn);
        }
      }
    } finally {
      txnDepth -= 1;
      if (isRoot) {
        activeTxn = null;
      }
    }
    if (isRoot && plan) {
      publishFocusCommit(txn, plan);
    }
    if (thrown) {
      throw savedErr;
    }
  }

  function initFromDOM() {
    const ctx = buildCtx();
    const ev = observeDOMEvidence(doc ? doc.activeElement : null, ctx);
    if (ev.kind === "EXTERNAL") {
      focusClaim = makeFocusClaim("EXTERNAL");
    } else if (ev.kind === "LIVE_HOST") {
      focusClaim = makeFocusClaim("LIVE_HOST", ev.hostID, ev.gen, false);
    } else {
      focusClaim = makeFocusClaim("APP");
    }
    publishedWindowFocused = !ctx.isStopped && !ctx.pageSuspended && !ctx.pageUnloading && ctx.osWindowFocused && focusClaim.state === "APP";
    publishedHost = focusClaim.state === "LIVE_HOST" ? { id: focusClaim.hostID, gen: focusClaim.gen } : { id: "", gen: 0 };
    return publishedWindowFocused;
  }

  function noteSuspended() {
    const wasFocused = publishedWindowFocused;
    publishedWindowFocused = false;
    if (wasFocused) {
      onWindowFocusLost?.();
    }
  }

  function resetOnDetach() {
    focusClaim = makeFocusClaim("APP");
    publishedHost = { id: "", gen: 0 };
    publishedWindowFocused = false;
    txnDepth = 0;
    activeTxn = null;
  }

  function canAutoFocusTextBridge() {
    if (!canArbitrateFocus()) return false;
    const ctx = buildCtx();
    if (ctx.domIsExternal) return false;
    return focusClaim.state === "APP";
  }

  function isKeyboardTarget(target) {
    if (isInteractiveNode(target)) return true;
    return isCanvasKeyboardTarget(target, getCanvas(), win, doc, null);
  }

  function isPasteTarget(target) {
    if (target == null) return false;
    return target === getCanvas() || isInteractiveNode(target);
  }

  return {
    canApplyPresentation,
    canArbitrateFocus,
    refreshOSWindowFocus,
    isOwnNode,
    isInteractiveNode,
    registerHostNode: (el) => { if (el) hostNodes.add(el); },
    isRegisteredHostNode: (el) => Boolean(el && hostNodes.has(el)),
    getClaimState: () => focusClaim.state,
    getPublishedWindowFocused: () => publishedWindowFocused,
    getPublishedHostID: () => publishedHost.id,
    canAutoFocusTextBridge,
    runFocusTxn,
    initFromDOM,
    noteSuspended,
    resetOnDetach,
    isKeyboardTarget,
    isPasteTarget,
  };
}

function createAriaBridge(deps) {
  const {
    hostID,
    doc,
    getCanvas,
    getContainer,
    getTextBridge,
    readCanvasRect,
    getLastGeom,
    sendControl,
    focusArbiter,
    isStopped,
    isPageUnloading,
    isInternalFocusTransfer,
    setOSWindowFocused,
    recordSuppressedSentinelCode,
    onModalStateChange,
  } = deps;

  let ariaActive = false;
  let sentinelEl = null;
  let sentinelAbortCtrl = null;
  let ariaLayer = null;
  let layerAbortCtrl = null;
  let livePoliteEl = null;
  let liveAssertiveEl = null;
  let appliedPatchSeq = 0;
  let awaitingAXReset = false;
  let appliedFocusNodeID = 0;
  let appliedModalNodeID = 0;
  let appliedModalInertBypass = new Set();
  let appliedModalInteractive = new Set();
  let linkedAXNodeID = 0;
  let appliedTextLinkSeq = 0;
  let mirroredNodeID = 0;
  let suppressedPlaceholderID = 0;
  const mirroredAttrKeys = new Set();
  const ariaNodes = new Map();
  const elToNodeID = new WeakMap();
  const inertElements = new Set();
  const announceTimers = new Map();

  function lookupLiveRec(el) {
    if (!el) return null;
    const id = elToNodeID.get(el);
    if (id === undefined) return null;
    const rec = ariaNodes.get(id);
    return rec && rec.el === el ? rec : null;
  }

  function isAllowedByModal(id) {
    return appliedModalNodeID <= 0 || appliedModalInteractive.has(id);
  }

  function domID(nodeID) {
    return `ambi-ax-${hostID}-${nodeID}`;
  }

  function resolveParentContainer() {
    return resolveSharedParentContainer(getCanvas, getContainer, doc);
  }

  function applyFixedHiddenStyle(el) {
    el.style.position = "fixed";
    el.style.left = "0";
    el.style.top = "0";
    el.style.width = "1px";
    el.style.height = "1px";
    el.style.padding = "0";
    el.style.border = "0";
    el.style.margin = "0";
    el.style.opacity = "0";
    el.style.overflow = "hidden";
    el.style.pointerEvents = "none";
  }

  function clearAnnounceTimers() {
    for (const tid of announceTimers.values()) {
      clearTimeout(tid);
    }
    announceTimers.clear();
    if (livePoliteEl) livePoliteEl.textContent = "";
    if (liveAssertiveEl) liveAssertiveEl.textContent = "";
  }

  function clearInertSet() {
    for (const el of inertElements) {
      el.inert = false;
      removeAttrCompat(el, "aria-hidden");
    }
    inertElements.clear();
  }

  function clearLayerContent(emitModal = true) {
    clearInertSet();
    ariaNodes.clear();
    if (ariaLayer) {
      clearElementChildren(ariaLayer);
    }
    suppressedPlaceholderID = 0;
    appliedFocusNodeID = 0;
    appliedModalNodeID = 0;
    appliedModalInertBypass = new Set();
    appliedModalInteractive = new Set();
    if (emitModal) {
      emitModalState();
    }
  }

  function getModalState() {
    if (appliedModalNodeID <= 0) {
      return { active: false, rect: null };
    }
    const rec = ariaNodes.get(appliedModalNodeID);
    if (!rec) {
      return { active: false, rect: null };
    }
    return {
      active: true,
      rect: { x: rec.winX, y: rec.winY, w: Math.max(0, rec.w), h: Math.max(0, rec.h) },
    };
  }

  function emitModalState() {
    onModalStateChange?.(getModalState());
  }

  function syncLayerGeom() {
    if (!ariaLayer) return;
    const rect = readCanvasRect();
    const lg = getLastGeom();
    const w = rect.width > 0 ? rect.width : (lg ? lg.width : 0);
    const h = rect.height > 0 ? rect.height : (lg ? lg.height : 0);
    ariaLayer.style.left = `${rect.left}px`;
    ariaLayer.style.top = `${rect.top}px`;
    ariaLayer.style.width = `${w}px`;
    ariaLayer.style.height = `${h}px`;
  }

  function makeLiveSlot(role, politeness) {
    const el = doc.createElement("div");
    el.setAttribute("role", role);
    el.setAttribute("aria-live", politeness);
    el.setAttribute("aria-atomic", "true");
    applyFixedHiddenStyle(el);
    return el;
  }

  function resolveNodeRecFromEvent(ev) {
    let cur = ev?.target;
    while (cur && cur !== ariaLayer) {
      const rec = lookupLiveRec(cur);
      if (rec) return rec;
      cur = cur.parentNode;
    }
    return null;
  }

  function bindLayerListeners(signal) {
    if (!ariaLayer || typeof ariaLayer.addEventListener !== "function") return;
    ariaLayer.addEventListener("focusin", (ev) => {
      if (isInternalFocusTransfer() || !focusArbiter.canApplyPresentation()) return;
      if (typeof doc?.hasFocus === "function") setOSWindowFocused(doc.hasFocus());
      const rec = resolveNodeRecFromEvent(ev);
      if (!rec) return;
      if (!isAllowedByModal(rec.id)) {
        // Block bubbling to doc.focusin so inert modal ancestors cannot pollute paste target state.
        if (typeof ev?.stopPropagation === "function") ev.stopPropagation();
        focusArbiter.runFocusTxn("ariaModalFocusBlock", (txn) => {
          txn.observeDOM(rec.el);
        });
        return;
      }
      focusArbiter.runFocusTxn("ariaFocusin", (txn) => {
        txn.observeDOM(rec.el);
      }, { observeOnly: true });
      if (rec.actionEpoch > 0 && rec.focusable) {
        sendControl(encodeAXAction(AX_ACTION_FOCUS, rec.id, rec.actionEpoch));
      }
    }, { signal });
    ariaLayer.addEventListener("click", (ev) => {
      if (isInternalFocusTransfer() || !focusArbiter.canApplyPresentation()) return;
      if (typeof doc?.hasFocus === "function") setOSWindowFocused(doc.hasFocus());
      const rec = resolveNodeRecFromEvent(ev);
      if (!rec || rec.disabled || rec.actionEpoch <= 0 || !isAllowedByModal(rec.id)) return;
      sendControl(encodeAXAction(AX_ACTION_CLICK, rec.id, rec.actionEpoch));
    }, { signal });
    const onRangeWrite = (ev) => {
      if (isInternalFocusTransfer() || !focusArbiter.canApplyPresentation()) return;
      const rec = resolveNodeRecFromEvent(ev);
      if (!rec || !rec.useRangeInput || rec.disabled || rec.actionEpoch <= 0 || !isAllowedByModal(rec.id)) return;
      const val = String(rec.el.value ?? "");
      if (rec.lastRangeEpoch === rec.actionEpoch && rec.lastRangeValue === val) return;
      rec.lastRangeEpoch = rec.actionEpoch;
      rec.lastRangeValue = val;
      sendControl(encodeAXSetValue(rec.id, rec.actionEpoch, val));
    };
    ariaLayer.addEventListener("input", onRangeWrite, { signal });
    ariaLayer.addEventListener("change", onRangeWrite, { signal });
  }

  function ensureSentinel() {
    if (ariaActive || sentinelEl || isStopped() || isPageUnloading() || !doc || typeof doc.createElement !== "function") return;
    const c = getCanvas();
    const parent = resolveParentContainer();
    if (!c || !parent) return;
    const el = doc.createElement("button");
    el.type = "button";
    el.textContent = "Enable accessibility";
    el.setAttribute("aria-label", "Enable accessibility");
    el.className = "ambi-ax-sentinel";
    el.hidden = true;
    el.tabIndex = -1;
    applyFixedHiddenStyle(el);
    insertBeforeCompat(parent, el, c);

    const ctrl = new AbortController();
    const { signal } = ctrl;
    if (typeof el.addEventListener === "function") {
      el.addEventListener("keydown", (ev) => {
        if (!focusArbiter.canApplyPresentation() || isComposingKey(ev)) return;
        if (ev?.key !== "Enter" && ev?.key !== " " && ev?.key !== "Spacebar") return;
        if (typeof ev.preventDefault === "function") ev.preventDefault();
        if (typeof ev.stopPropagation === "function") ev.stopPropagation();
        const code = typeof ev.code === "string" ? ev.code : "";
        if (code !== "") recordSuppressedSentinelCode(code);
        activate();
      }, { signal });
      el.addEventListener("click", () => {
        if (!focusArbiter.canApplyPresentation()) return;
        activate();
      }, { signal });
    }
    sentinelEl = el;
    sentinelAbortCtrl = ctrl;
  }

  function removeSentinel() {
    if (sentinelAbortCtrl) {
      sentinelAbortCtrl.abort();
      sentinelAbortCtrl = null;
    }
    if (sentinelEl) {
      removeElementSafe(sentinelEl);
      sentinelEl = null;
    }
  }

  function activate() {
    if (ariaActive || !focusArbiter.canApplyPresentation()) return;
    if (!doc || typeof doc.createElement !== "function") return;
    ariaActive = true;

    const parent = resolveParentContainer();
    ariaLayer = doc.createElement("div");
    ariaLayer.className = "ambi-aria-layer";
    ariaLayer.style.position = "fixed";
    ariaLayer.style.pointerEvents = "none";
    ariaLayer.style.zIndex = "1";
    ariaLayer.style.overflow = "hidden";
    syncLayerGeom();

    // Live regions are external siblings of aria-layer so modal inert never silences Announce.
    livePoliteEl = makeLiveSlot("status", "polite");
    liveAssertiveEl = makeLiveSlot("alert", "assertive");
    if (parent && typeof parent.appendChild === "function") {
      parent.appendChild(ariaLayer);
      parent.appendChild(livePoliteEl);
      parent.appendChild(liveAssertiveEl);
    }

    layerAbortCtrl = new AbortController();
    bindLayerListeners(layerAbortCtrl.signal);
    sendControl(encodeAXActivate(true));

    if (typeof doc.hasFocus === "function") {
      setOSWindowFocused(doc.hasFocus());
    }
    // Remove sentinel AFTER moving focus inside the focus transaction so
    // removing a focused sentinel never fires a spurious focusout onto doc.body.
    focusArbiter.runFocusTxn("ariaActivate", (txn) => {
      txn.claimApp();
      txn.barrier();
      removeSentinel();
    });
  }

  function applyVisible(visible) {
    if (!ariaActive) {
      const show = Boolean(visible && focusArbiter.canApplyPresentation());
      if (show) ensureSentinel();
      if (!sentinelEl) return;
      sentinelEl.hidden = !show;
      sentinelEl.tabIndex = show ? 0 : -1;
      return;
    }
    if (!visible) {
      suspendClear();
    } else {
      syncLayerGeom();
    }
  }

  function createNodeElement(u) {
    const tag = u.useRangeInput ? "input" : "div";
    const el = doc.createElement(tag);
    el.style.position = "absolute";
    el.style.pointerEvents = "none";
    el.style.margin = "0";
    el.style.padding = "0";
    el.style.border = "0";
    if (u.useRangeInput) {
      el.type = "range";
      el.tabIndex = -1;
      el.setAttribute("tabindex", "-1");
    }
    return el;
  }

  function replaceElementInPlace(oldEl, newEl) {
    elToNodeID.delete(oldEl);
    if (typeof oldEl.replaceWith === "function") {
      oldEl.replaceWith(newEl);
      return;
    }
    const p = oldEl.parentNode;
    if (p) {
      insertBeforeCompat(p, newEl, oldEl);
    }
    removeElementSafe(oldEl);
  }

  function syncElementAttrs(el, u, prevAttrs) {
    el.id = domID(u.id);
    el.style.overflow = u.scroller ? "hidden" : "";
    if (u.role === "none") {
      el.setAttribute("role", "none");
      removeAttrCompat(el, "tabindex");
      for (const k of Object.keys(prevAttrs)) {
        removeAttrCompat(el, k);
      }
      for (let i = 0; i < GLOBAL_ARIA_ATTRS.length; i += 1) {
        removeAttrCompat(el, GLOBAL_ARIA_ATTRS[i]);
      }
      syncDirectTextNode(el, "", doc);
      return {};
    }
    if (u.role) {
      el.setAttribute("role", u.role);
    } else {
      removeAttrCompat(el, "role");
    }
    const nextAttrs = u.attrs && typeof u.attrs === "object" ? u.attrs : {};
    for (const k of Object.keys(prevAttrs)) {
      if (!(k in nextAttrs)) removeAttrCompat(el, k);
    }
    for (const [k, v] of Object.entries(nextAttrs)) {
      if (v !== "") el.setAttribute(k, String(v));
      else removeAttrCompat(el, k);
    }
    if (u.focusable) {
      el.tabIndex = -1;
      el.setAttribute("tabindex", "-1");
    } else {
      removeAttrCompat(el, "tabindex");
    }
    if (u.useRangeInput) {
      // Strict order: min -> max -> step("any") -> value prevents browser clamping bugs.
      el.min = String(u.rangeMin);
      el.max = String(u.rangeMax);
      el.step = "any";
      el.value = String(u.rangeValue);
    } else {
      const hasKids = Array.isArray(u.childIDs) && u.childIDs.length > 0;
      syncDirectTextNode(el, hasKids ? "" : (typeof u.text === "string" ? u.text : ""), doc);
    }
    return { ...nextAttrs };
  }

  function normalizeRelationIDs(raw) {
    if (!Array.isArray(raw)) {
      return [];
    }
    return raw;
  }

  function clearRelationAttrs(el) {
    removeAttrCompat(el, "aria-owns");
    removeAttrCompat(el, "aria-controls");
    removeAttrCompat(el, "aria-activedescendant");
    removeAttrCompat(el, "aria-labelledby");
    removeAttrCompat(el, "aria-describedby");
  }

  function syncLabelDescAttrs(el, labelledByIDs, describedByIDs, domIDFn) {
    if (labelledByIDs.length > 0) {
      el.setAttribute("aria-labelledby", labelledByIDs.map(domIDFn).join(" "));
    } else {
      removeAttrCompat(el, "aria-labelledby");
    }
    if (describedByIDs.length > 0) {
      el.setAttribute("aria-describedby", describedByIDs.map(domIDFn).join(" "));
    } else {
      removeAttrCompat(el, "aria-describedby");
    }
  }

  function syncRelationAttrs(rec) {
    if (rec.role === "none") {
      clearRelationAttrs(rec.el);
      return;
    }
    if (rec.ownsIDs.length > 0) {
      rec.el.setAttribute("aria-owns", rec.ownsIDs.map(domID).join(" "));
    } else {
      removeAttrCompat(rec.el, "aria-owns");
    }
    if (rec.controlsIDs.length > 0) {
      rec.el.setAttribute("aria-controls", rec.controlsIDs.map(domID).join(" "));
    } else {
      removeAttrCompat(rec.el, "aria-controls");
    }
    if (rec.activeDescID > 0) {
      rec.el.setAttribute("aria-activedescendant", domID(rec.activeDescID));
    } else {
      removeAttrCompat(rec.el, "aria-activedescendant");
    }
    syncLabelDescAttrs(rec.el, rec.labelledByIDs, rec.describedByIDs, domID);
  }

  function reorderChildren(parentEl, childIDs) {
    if (!parentEl || !Array.isArray(childIDs)) return;
    let ref = parentEl.firstChild ?? null;
    for (let i = 0; i < childIDs.length; i += 1) {
      const childRec = ariaNodes.get(childIDs[i]);
      if (!childRec) continue;
      if (childRec.el === ref) {
        ref = ref.nextSibling ?? null;
        continue;
      }
      insertBeforeCompat(parentEl, childRec.el, ref);
    }
  }

  function applyRelativeGeom(rec) {
    const parentRec = rec.parentID > 0 ? ariaNodes.get(rec.parentID) : null;
    const baseX = parentRec ? parentRec.winX : 0;
    const baseY = parentRec ? parentRec.winY : 0;
    rec.el.style.left = `${rec.winX - baseX}px`;
    rec.el.style.top = `${rec.winY - baseY}px`;
    rec.el.style.width = `${Math.max(0, rec.w)}px`;
    rec.el.style.height = `${Math.max(0, rec.h)}px`;
  }

  function addAncestors(set, nodeID) {
    let cur = nodeID;
    const seen = new Set();
    while (cur > 0 && !seen.has(cur)) {
      seen.add(cur);
      set.add(cur);
      const rec = ariaNodes.get(cur);
      if (!rec) break;
      cur = rec.parentID;
    }
  }

  function addSubtree(set, nodeID) {
    const stack = [nodeID];
    const seen = new Set();
    while (stack.length > 0) {
      const cur = stack.pop();
      if (seen.has(cur)) continue;
      seen.add(cur);
      set.add(cur);
      const rec = ariaNodes.get(cur);
      if (!rec) continue;
      for (let i = 0; i < rec.childIDs.length; i += 1) {
        stack.push(rec.childIDs[i]);
      }
    }
  }

  function computeModalSets(modalID) {
    const inertBypass = new Set();
    const interactive = new Set();
    if (modalID <= 0 || !ariaNodes.has(modalID)) {
      return { inertBypass, interactive };
    }
    addSubtree(interactive, modalID);
    addAncestors(inertBypass, modalID);
    const modalNodes = Array.from(interactive);
    for (let i = 0; i < modalNodes.length; i += 1) {
      const id = modalNodes[i];
      inertBypass.add(id);
      const rec = ariaNodes.get(id);
      if (!rec) continue;
      for (let j = 0; j < rec.ownsIDs.length; j += 1) {
        const oid = rec.ownsIDs[j];
        if (!ariaNodes.has(oid)) continue;
        addSubtree(interactive, oid);
        addSubtree(inertBypass, oid);
        addAncestors(inertBypass, oid);
      }
    }
    return { inertBypass, interactive };
  }

  function applyModalInert(containerEl, inertBypass) {
    const kids = containerEl?.children;
    if (!kids || typeof kids.length !== "number") return;
    for (let i = 0; i < kids.length; i += 1) {
      const childEl = kids[i];
      const cid = elToNodeID.get(childEl);
      if (cid === undefined) continue;
      if (!inertBypass.has(cid)) {
        childEl.inert = true;
        childEl.setAttribute("aria-hidden", "true");
        inertElements.add(childEl);
        continue;
      }
      applyModalInert(childEl, inertBypass);
    }
  }

  function applyTextLink(nodeID, linkSeq) {
    if (!isPositiveSafeInt(linkSeq)) return false;
    if (linkSeq < appliedTextLinkSeq) return false;
    appliedTextLinkSeq = linkSeq;
    linkedAXNodeID = isNonNegSafeInt(nodeID) ? nodeID : 0;
    return true;
  }

  function resolveHostTag(host) {
    const tbTag = getTextBridge?.()?.getEditHostTag();
    if (tbTag) return tbTag;
    if (host && typeof host.tagName === "string") return host.tagName.toLowerCase();
    return "";
  }

  function clearHostMirror(host, hostTag) {
    if (host) {
      removeAttrCompat(host, "role");
      for (const k of mirroredAttrKeys) {
        removeAttrCompat(host, k);
      }
      clearRelationAttrs(host);
      if (hostTag === "div") {
        syncDirectTextNode(host, "", doc);
      }
    }
    mirroredAttrKeys.clear();
    mirroredNodeID = 0;
  }

  function clearActiveHostMirror() {
    const host = getTextBridge?.()?.getEditHost() || null;
    if (host) {
      clearHostMirror(host, resolveHostTag(host));
      return;
    }
    mirroredAttrKeys.clear();
    mirroredNodeID = 0;
  }

  function restorePlaceholder(id) {
    if (id <= 0) return;
    const rec = ariaNodes.get(id);
    if (suppressedPlaceholderID === id) {
      suppressedPlaceholderID = 0;
    }
    if (!rec || !rec.el) return;
    if (!inertElements.has(rec.el)) {
      removeAttrCompat(rec.el, "aria-hidden");
    }
    if (rec.role === "none") {
      rec.el.setAttribute("role", "none");
      removeAttrCompat(rec.el, "tabindex");
      return;
    }
    if (rec.role) {
      rec.el.setAttribute("role", rec.role);
    } else {
      removeAttrCompat(rec.el, "role");
    }
    for (const [k, v] of Object.entries(rec.attrs)) {
      if (v !== "") rec.el.setAttribute(k, String(v));
      else removeAttrCompat(rec.el, k);
    }
    if (rec.focusable) {
      rec.el.tabIndex = -1;
      rec.el.setAttribute("tabindex", "-1");
    } else {
      removeAttrCompat(rec.el, "tabindex");
    }
    syncRelationAttrs(rec);
  }

  function suppressPlaceholder(rec) {
    if (!rec || !rec.el) return;
    const el = rec.el;
    removeAttrCompat(el, "tabindex");
    clearRelationAttrs(el);
    const hasKids = Array.isArray(rec.childIDs) && rec.childIDs.length > 0;
    if (!hasKids) {
      // Never write aria-hidden="true" while activeElement is still inside the placeholder.
      if (!setAriaHiddenSafe(el, true, doc)) {
        removeAttrCompat(el, "role");
        for (const k of Object.keys(rec.attrs)) {
          removeAttrCompat(el, k);
        }
      }
    } else {
      // Clear stale aria-hidden when a leaf placeholder becomes a container.
      if (!inertElements.has(el)) {
        setAriaHiddenSafe(el, false, doc);
      }
      removeAttrCompat(el, "role");
      for (const k of Object.keys(rec.attrs)) {
        removeAttrCompat(el, k);
      }
    }
    suppressedPlaceholderID = rec.id;
  }

  function applyMirroredRelation(host, attr, ids, nextKeys) {
    if (ids.length > 0) {
      host.setAttribute(attr, ids.map(domID).join(" "));
      nextKeys.add(attr);
    } else {
      removeAttrCompat(host, attr);
    }
  }

  function mirrorNodeToHost(host, hostTag, rec) {
    const nextKeys = new Set();
    // W3C ARIA in HTML 1.2: <textarea> only accepts role="textbox".
    if (hostTag === "textarea" && rec.role !== "textbox") {
      removeAttrCompat(host, "role");
    } else if (rec.role) {
      host.setAttribute("role", rec.role);
    } else {
      removeAttrCompat(host, "role");
    }
    for (const [k, v] of Object.entries(rec.attrs)) {
      if (v !== "") {
        host.setAttribute(k, String(v));
        nextKeys.add(k);
      } else {
        removeAttrCompat(host, k);
      }
    }
    let owns = rec.ownsIDs;
    let controls = rec.controlsIDs;
    const hasKids = Array.isArray(rec.childIDs) && rec.childIDs.length > 0;
    if ((rec.activeDescID > 0 || rec.role === "combobox") && owns.length === 0 && hasKids) {
      owns = rec.childIDs;
      if (rec.role === "combobox" && controls.length === 0) {
        controls = rec.childIDs;
      }
    }
    applyMirroredRelation(host, "aria-owns", owns, nextKeys);
    applyMirroredRelation(host, "aria-controls", controls, nextKeys);
    applyMirroredRelation(host, "aria-labelledby", rec.labelledByIDs, nextKeys);
    applyMirroredRelation(host, "aria-describedby", rec.describedByIDs, nextKeys);
    if (rec.activeDescID > 0) {
      host.setAttribute("aria-activedescendant", domID(rec.activeDescID));
      nextKeys.add("aria-activedescendant");
    } else {
      removeAttrCompat(host, "aria-activedescendant");
    }
    for (const oldKey of mirroredAttrKeys) {
      if (!nextKeys.has(oldKey)) {
        removeAttrCompat(host, oldKey);
      }
    }
    mirroredAttrKeys.clear();
    for (const k of nextKeys) {
      mirroredAttrKeys.add(k);
    }
    // Never write direct text nodes to <input>/<textarea> (state C empty-slot invariant).
    if (hostTag === "div") {
      if (rec.role === "combobox") {
        syncDirectTextNode(host, "", doc);
      } else if (!getTextBridge?.()?.isComposing()) {
        syncDirectTextNode(host, rec.text, doc);
      }
    }
    mirroredNodeID = rec.id;
  }

  function resolveLinkedRecord(overrideHost = undefined) {
    const tb = getTextBridge?.();
    const host = overrideHost !== undefined ? overrideHost : (tb?.getEditHost() || null);
    const hostTag = host ? resolveHostTag(host) : "";
    const rec = (ariaActive && host && linkedAXNodeID > 0 && isAllowedByModal(linkedAXNodeID))
      ? ariaNodes.get(linkedAXNodeID)
      : null;
    return { host, hostTag, rec };
  }

  function prepareEditHostMirror(overrideHost = undefined) {
    const { host, hostTag, rec } = resolveLinkedRecord(overrideHost);
    if (!rec || rec.role === "none") {
      if (suppressedPlaceholderID > 0) {
        restorePlaceholder(suppressedPlaceholderID);
      }
      if (host) {
        clearHostMirror(host, hostTag);
      } else {
        mirroredAttrKeys.clear();
        mirroredNodeID = 0;
      }
      return;
    }
    if (suppressedPlaceholderID > 0 && suppressedPlaceholderID !== rec.id) {
      restorePlaceholder(suppressedPlaceholderID);
    }
    mirrorNodeToHost(host, hostTag, rec);
  }

  function suppressLinkedPlaceholder(overrideHost = undefined) {
    const { rec } = resolveLinkedRecord(overrideHost);
    if (rec && rec.role !== "none") {
      suppressPlaceholder(rec);
    }
  }

  function reconcileEditHostMirror(overrideHost = undefined) {
    prepareEditHostMirror(overrideHost);
    suppressLinkedPlaceholder(overrideHost);
  }

  function onEditHostDeactivating(oldHost, oldHostTag = "") {
    if (suppressedPlaceholderID > 0) {
      restorePlaceholder(suppressedPlaceholderID);
    }
    if (oldHost) {
      const oldTag = oldHostTag || (typeof oldHost.tagName === "string" ? oldHost.tagName.toLowerCase() : "");
      clearHostMirror(oldHost, oldTag);
      return;
    }
    mirroredAttrKeys.clear();
    mirroredNodeID = 0;
  }

  function applyPatch(msg) {
    if (!ariaActive || !ariaLayer || !focusArbiter.canApplyPresentation()) return;
    if (!isPositiveSafeInt(msg?.patchSeq) || msg.patchSeq <= appliedPatchSeq) return;
    if (awaitingAXReset && !msg.fullReset) return;
    appliedPatchSeq = msg.patchSeq;
    if (msg.fullReset) awaitingAXReset = false;
    if (isPositiveSafeInt(msg.textBridgeLinkSeq)) {
      applyTextLink(msg.textBridgeNodeID, msg.textBridgeLinkSeq);
    }

    const upserts = Array.isArray(msg.upserts) ? msg.upserts : [];
    const removes = Array.isArray(msg.removes) ? msg.removes : [];

    focusArbiter.runFocusTxn("ariaApplyPatch", (txn) => {
      let hadOwnedAXFocus = Boolean(doc && focusArbiter.isOwnNode(doc.activeElement));
      if (msg.fullReset) {
        clearLayerContent(false);
      } else {
        clearInertSet();
      }
      const movedParents = new Set();
      const upsertedIDs = new Set();
      const rootChildren = [];

      // Step 1: upsert nodes, attach/order DOM, recompute relative CSS, compute orthogonal modal sets.
      for (let i = 0; i < upserts.length; i += 1) {
        const u = upserts[i];
        if (!u || !isPositiveSafeInt(u.id)) continue;
        const oldRec = ariaNodes.get(u.id);
        const wantTag = u.useRangeInput ? "input" : "div";
        let el = oldRec ? oldRec.el : null;
        if (!el) {
          el = createNodeElement(u);
        } else if (oldRec.tag !== wantTag) {
          if (doc && doc.activeElement === el) hadOwnedAXFocus = true;
          const nextEl = createNodeElement(u);
          replaceElementInPlace(el, nextEl);
          el = nextEl;
        }
        if (oldRec && (oldRec.winX !== u.winX || oldRec.winY !== u.winY)) {
          movedParents.add(u.id);
        }
        const savedAttrs = syncElementAttrs(el, u, oldRec ? oldRec.attrs : {});
        const actionEpoch = isNonNegSafeInt(u.actionEpoch) ? u.actionEpoch : 0;
        const rec = {
          id: u.id,
          parentID: isNonNegSafeInt(u.parentID) ? u.parentID : 0,
          tag: wantTag,
          role: typeof u.role === "string" ? u.role : "",
          text: typeof u.text === "string" ? u.text : "",
          el,
          winX: Number.isFinite(u.winX) ? u.winX : 0,
          winY: Number.isFinite(u.winY) ? u.winY : 0,
          w: Number.isFinite(u.w) ? u.w : 0,
          h: Number.isFinite(u.h) ? u.h : 0,
          actionEpoch,
          focusable: Boolean(u.focusable),
          disabled: Boolean(u.disabled),
          useRangeInput: Boolean(u.useRangeInput),
          lastRangeEpoch: u.useRangeInput ? actionEpoch : 0,
          lastRangeValue: u.useRangeInput ? String(el.value ?? "") : "",
          attrs: savedAttrs,
          childIDs: Array.isArray(u.childIDs) ? u.childIDs : [],
          ownsIDs: Array.isArray(u.ownsIDs) ? u.ownsIDs : [],
          controlsIDs: Array.isArray(u.controlsIDs) ? u.controlsIDs : [],
          activeDescID: isNonNegSafeInt(u.activeDescID) ? u.activeDescID : 0,
          labelledByIDs: normalizeRelationIDs(u.labelledByIDs),
          describedByIDs: normalizeRelationIDs(u.describedByIDs),
        };
        ariaNodes.set(rec.id, rec);
        elToNodeID.set(el, rec.id);
        upsertedIDs.add(rec.id);
        if (rec.parentID === 0) rootChildren.push(rec.id);
      }

      for (const id of upsertedIDs) {
        const rec = ariaNodes.get(id);
        if (rec && rec.childIDs.length > 0) {
          reorderChildren(rec.el, rec.childIDs);
        }
      }
      if (rootChildren.length > 0) {
        reorderChildren(ariaLayer, rootChildren);
      }

      const geomTargets = new Set(upsertedIDs);
      for (const pid of movedParents) {
        const pRec = ariaNodes.get(pid);
        if (!pRec) continue;
        for (let i = 0; i < pRec.childIDs.length; i += 1) {
          geomTargets.add(pRec.childIDs[i]);
        }
      }
      for (const id of geomTargets) {
        const rec = ariaNodes.get(id);
        if (rec) applyRelativeGeom(rec);
      }
      for (const id of upsertedIDs) {
        const rec = ariaNodes.get(id);
        if (rec) syncRelationAttrs(rec);
      }

      appliedFocusNodeID = isNonNegSafeInt(msg.focusNodeID) ? msg.focusNodeID : 0;
      const rawModalID = isNonNegSafeInt(msg.modalNodeID) ? msg.modalNodeID : 0;
      appliedModalNodeID = rawModalID > 0 && ariaNodes.has(rawModalID) ? rawModalID : 0;
      const { inertBypass, interactive } = computeModalSets(appliedModalNodeID);
      appliedModalInertBypass = inertBypass;
      appliedModalInteractive = interactive;
      emitModalState();

      // Mirror EditHost attributes before Step 2 moves focus, then suppress the
      // placeholder only after focus has left it to avoid Blocked aria-hidden warnings.
      prepareEditHostMirror();

      // Step 2: move focus using the precomputed interactive modal set before inert locks anything.
      if (hadOwnedAXFocus) {
        txn.claimApp();
      } else {
        txn.requestProgrammatic();
      }
      txn.barrier();
      suppressLinkedPlaceholder();

      // Step 3: apply new modal inert strictly inside aria-layer, then remove retired nodes.
      if (appliedModalNodeID > 0) {
        applyModalInert(ariaLayer, appliedModalInertBypass);
      }
      let removedLinked = false;
      for (let i = 0; i < removes.length; i += 1) {
        const rid = removes[i];
        if (rid === mirroredNodeID || rid === suppressedPlaceholderID || rid === linkedAXNodeID) {
          removedLinked = true;
        }
        const rec = ariaNodes.get(rid);
        if (!rec) continue;
        ariaNodes.delete(rid);
        inertElements.delete(rec.el);
        removeElementSafe(rec.el);
      }
      if (removedLinked) {
        reconcileEditHostMirror();
      }
    });
  }

  function clear(patchSeq, textBridgeLinkSeq = 0) {
    if (isStopped() || isPageUnloading()) return;
    if (!isPositiveSafeInt(patchSeq) || patchSeq <= appliedPatchSeq) return;
    appliedPatchSeq = patchSeq;
    awaitingAXReset = true;
    applyTextLink(0, textBridgeLinkSeq);
    clearAnnounceTimers();
    clearLayerContent();
    clearActiveHostMirror();
  }

  function suspendClear() {
    clearAnnounceTimers();
    clearLayerContent();
    clearActiveHostMirror();
    if (ariaActive) awaitingAXReset = true;
  }

  function announce(message, assertive) {
    if (!ariaActive || !focusArbiter.canApplyPresentation()) return;
    const slotKey = assertive ? "assertive" : "polite";
    const slotEl = assertive ? liveAssertiveEl : livePoliteEl;
    if (!slotEl) return;
    const text = truncateUTF8Bytes(String(message ?? ""), MAX_AX_VALUE_BYTES);
    if (text === "") return;
    const prevTimer = announceTimers.get(slotKey);
    if (prevTimer !== undefined) {
      clearTimeout(prevTimer);
      announceTimers.delete(slotKey);
    }
    slotEl.textContent = "";
    const tid = setTimeout(() => {
      announceTimers.delete(slotKey);
      if (ariaActive && focusArbiter.canApplyPresentation()) {
        slotEl.textContent = text;
      }
    }, 16);
    announceTimers.set(slotKey, tid);
  }

  function destroy(resetWatermarks) {
    removeSentinel();
    clearAnnounceTimers();
    clearLayerContent();
    clearActiveHostMirror();
    if (layerAbortCtrl) {
      layerAbortCtrl.abort();
      layerAbortCtrl = null;
    }
    removeElementSafe(ariaLayer);
    removeElementSafe(livePoliteEl);
    removeElementSafe(liveAssertiveEl);
    ariaLayer = null;
    livePoliteEl = null;
    liveAssertiveEl = null;
    if (resetWatermarks) {
      ariaActive = false;
      appliedPatchSeq = 0;
      awaitingAXReset = false;
      linkedAXNodeID = 0;
      appliedTextLinkSeq = 0;
    }
  }

  function getFocusableTarget() {
    if (!ariaActive || appliedFocusNodeID <= 0) return null;
    const rec = ariaNodes.get(appliedFocusNodeID);
    if (!rec || !rec.el || !rec.focusable || rec.el.inert) return null;
    if (rec.el.isConnected === false) return null;
    if (!isAllowedByModal(appliedFocusNodeID)) return null;
    return rec.el;
  }

  function isOwnNode(el) {
    // Unactivated sentinelEl is intentionally excluded so Tab/Shift+Tab traverse freely (WCAG 2.1.2).
    return lookupLiveRec(el) !== null;
  }

  function isInteractiveNode(el) {
    const rec = lookupLiveRec(el);
    return Boolean(rec && isAllowedByModal(rec.id));
  }

  function isRangeInputNode(el) {
    const rec = lookupLiveRec(el);
    return Boolean(rec && rec.useRangeInput);
  }

  return {
    ensureSentinel,
    activate,
    applyVisible,
    applyPatch,
    applyTextLink,
    prepareEditHostMirror,
    suppressLinkedPlaceholder,
    reconcileEditHostMirror,
    onEditHostDeactivating,
    clear,
    suspendClear,
    announce,
    syncLayerGeom,
    destroy,
    getFocusableTarget,
    isOwnNode,
    isInteractiveNode,
    isRangeInputNode,
    isActive: () => ariaActive,
    getNodeCount: () => ariaNodes.size,
    hasSentinel: () => sentinelEl !== null,
    getAnnounceTimersCount: () => announceTimers.size,
    getLinkedAXNodeID: () => linkedAXNodeID,
    getAppliedTextLinkSeq: () => appliedTextLinkSeq,
    getMirroredNodeID: () => mirroredNodeID,
    getSuppressedPlaceholderID: () => suppressedPlaceholderID,
    getModalState,
  };
}

function hasInvalidURLBytes(str) {
  for (let i = 0; i < str.length; i += 1) {
    const code = str.charCodeAt(i);
    if (code <= 0x20 || code === 0x7f || code === 0x5c) return true;
    if (code !== 0x25) continue;
    if (i + 2 >= str.length || !isASCIIHexChar(str.charCodeAt(i + 1)) || !isASCIIHexChar(str.charCodeAt(i + 2))) {
      return true;
    }
  }
  return false;
}

function isASCIIHexChar(code) {
  return (code >= 0x30 && code <= 0x39) || (code >= 0x41 && code <= 0x46) || (code >= 0x61 && code <= 0x66);
}

function isASCIIDigitChar(code) {
  return code >= 0x30 && code <= 0x39;
}

function isLDHCode(code) {
  return isASCIIDigitChar(code) || (code >= 0x41 && code <= 0x5a) || (code >= 0x61 && code <= 0x7a) || code === 0x2d;
}

function splitHostSchemeAuthority(raw) {
  const sep = raw.indexOf("://");
  if (sep <= 0) return null;
  const scheme = raw.slice(0, sep).toLowerCase();
  if (scheme !== "http" && scheme !== "https") return null;
  const rest = raw.slice(sep + 3);
  let end = rest.length;
  for (let i = 0; i < rest.length; i += 1) {
    const ch = rest[i];
    if (ch === "/" || ch === "?" || ch === "#") {
      end = i;
      break;
    }
  }
  const authority = rest.slice(0, end);
  if (authority === "") return null;
  for (let i = 0; i < authority.length; i += 1) {
    const code = authority.charCodeAt(i);
    if (code < 0x21 || code > 0x7e || code === 0x40 || code === 0x25 || code === 0x5c) {
      return null;
    }
  }
  return { scheme, authority };
}

function parseStrictPortJS(port) {
  if (port === "" || port.length > 5 || port.charCodeAt(0) === 0x30) return false;
  for (let i = 0; i < port.length; i += 1) {
    if (!isASCIIDigitChar(port.charCodeAt(i))) return false;
  }
  const n = Number(port);
  return Number.isInteger(n) && n >= 1 && n <= 65535;
}

function isNumericLastLabelJS(label) {
  if (label.length >= 2 && label[0] === "0" && (label[1] === "x" || label[1] === "X")) {
    for (let i = 2; i < label.length; i += 1) {
      if (!isASCIIHexChar(label.charCodeAt(i))) return false;
    }
    return true;
  }
  for (let i = 0; i < label.length; i += 1) {
    if (!isASCIIDigitChar(label.charCodeAt(i))) return false;
  }
  return true;
}

function parseCanonicalIPv4JS(host) {
  const parts = host.split(".");
  if (parts.length !== 4) return false;
  for (let i = 0; i < 4; i += 1) {
    const p = parts[i];
    if (p === "" || p.length > 3) return false;
    if (p.length > 1 && p.charCodeAt(0) === 0x30) return false;
    for (let j = 0; j < p.length; j += 1) {
      if (!isASCIIDigitChar(p.charCodeAt(j))) return false;
    }
    if (Number(p) > 255) return false;
  }
  return true;
}

function parseIPv6Hextets(inner) {
  if (inner.includes("%") || inner.includes(".") || !inner.includes(":")) return null;
  const dbl = inner.indexOf("::");
  let left = [];
  let right = [];
  if (dbl >= 0) {
    if (inner.indexOf("::", dbl + 2) >= 0) return null;
    const lStr = inner.slice(0, dbl);
    const rStr = inner.slice(dbl + 2);
    left = lStr === "" ? [] : lStr.split(":");
    right = rStr === "" ? [] : rStr.split(":");
    if (left.length + right.length >= 8) return null;
  } else {
    left = inner.split(":");
    if (left.length !== 8) return null;
  }
  const parsePart = (part) => {
    if (part === "" || part.length > 4) return -1;
    if (part.length > 1 && part[0] === "0") return -1;
    for (let i = 0; i < part.length; i += 1) {
      const c = part.charCodeAt(i);
      const ok = isASCIIDigitChar(c) || (c >= 0x61 && c <= 0x66);
      if (!ok) return -1;
    }
    return parseInt(part, 16);
  };
  const out = new Array(8).fill(0);
  for (let i = 0; i < left.length; i += 1) {
    const v = parsePart(left[i]);
    if (v < 0) return null;
    out[i] = v;
  }
  for (let i = 0; i < right.length; i += 1) {
    const v = parsePart(right[i]);
    if (v < 0) return null;
    out[8 - right.length + i] = v;
  }
  return out;
}

function formatCanonicalIPv6(groups) {
  let bestStart = -1;
  let bestLen = 0;
  let curStart = -1;
  for (let i = 0; i < 8; i += 1) {
    if (groups[i] === 0) {
      if (curStart < 0) curStart = i;
      const len = i - curStart + 1;
      if (len >= 2 && len > bestLen) {
        bestStart = curStart;
        bestLen = len;
      }
    } else {
      curStart = -1;
    }
  }
  if (bestStart < 0) return groups.map((g) => g.toString(16)).join(":");
  const head = groups.slice(0, bestStart).map((g) => g.toString(16)).join(":");
  const tail = groups.slice(bestStart + bestLen).map((g) => g.toString(16)).join(":");
  return `${head}::${tail}`;
}

function isValidCanonicalIPv6JS(inner) {
  const groups = parseIPv6Hextets(inner);
  if (!groups) return false;
  if (groups[0] === 0 && groups[1] === 0 && groups[2] === 0 && groups[3] === 0 && groups[4] === 0 && groups[5] === 0xffff) {
    return false;
  }
  return formatCanonicalIPv6(groups) === inner;
}

function isValidLDHHostJS(host) {
  if (host === "" || host.length > 253 || host.startsWith(".") || host.endsWith(".")) return false;
  const labels = host.split(".");
  for (let i = 0; i < labels.length; i += 1) {
    const lbl = labels[i];
    if (lbl === "" || lbl.length > 63 || lbl.startsWith("-") || lbl.endsWith("-")) return false;
    for (let j = 0; j < lbl.length; j += 1) {
      if (!isLDHCode(lbl.charCodeAt(j))) return false;
    }
    if (lbl.length >= 4 && lbl.slice(0, 4).toLowerCase() === "xn--") return false;
    if (i === labels.length - 1 && isNumericLastLabelJS(lbl)) return false;
  }
  return true;
}

function parseHostPortAuthorityJS(authority) {
  if (authority[0] === "[") {
    const closeIdx = authority.indexOf("]");
    if (closeIdx <= 1) return null;
    const inner = authority.slice(1, closeIdx);
    const tail = authority.slice(closeIdx + 1);
    let port = "";
    if (tail !== "") {
      if (tail[0] !== ":") return null;
      port = tail.slice(1);
      if (!parseStrictPortJS(port)) return null;
    }
    if (!isValidCanonicalIPv6JS(inner)) return null;
    return { canonHost: `[${inner}]`, port };
  }
  let rawHost = authority;
  let port = "";
  const colon = authority.indexOf(":");
  if (colon >= 0) {
    rawHost = authority.slice(0, colon);
    port = authority.slice(colon + 1);
    if (port.includes(":") || !parseStrictPortJS(port)) return null;
  }
  if (rawHost === "") return null;
  if (parseCanonicalIPv4JS(rawHost)) return { canonHost: rawHost, port };
  if (!isValidLDHHostJS(rawHost)) return null;
  return { canonHost: rawHost.toLowerCase(), port };
}

export function parseSafeWebViewURL(raw) {
  if (typeof raw !== "string" || raw === "" || !isWellFormedUTF8WithinLimit(raw, MAX_HOST_URL_BYTES) || hasInvalidURLBytes(raw)) {
    return null;
  }
  const parts = splitHostSchemeAuthority(raw);
  if (!parts) return null;
  const hp = parseHostPortAuthorityJS(parts.authority);
  if (!hp) return null;
  const canonPort = (parts.scheme === "http" && hp.port === "80") || (parts.scheme === "https" && hp.port === "443") ? "" : hp.port;
  const canonOrigin = canonPort === "" ? `${parts.scheme}://${hp.canonHost}` : `${parts.scheme}://${hp.canonHost}:${canonPort}`;
  let parsed;
  try {
    parsed = new URL(raw);
  } catch {
    return null;
  }
  if (
    parsed.protocol !== `${parts.scheme}:` ||
    parsed.username !== "" ||
    parsed.password !== "" ||
    parsed.hostname !== hp.canonHost ||
    parsed.port !== canonPort ||
    parsed.origin !== canonOrigin ||
    parsed.origin === "null"
  ) {
    return null;
  }
  return { url: raw, origin: canonOrigin };
}

function cleanHostFinite(v) {
  return typeof v === "number" && Number.isFinite(v) ? v : 0;
}

function cleanHostNonNeg(v) {
  const n = cleanHostFinite(v);
  return n < 0 ? 0 : n;
}

function isRectContained(inner, outer) {
  if (!inner || !outer || outer.w <= 0 || outer.h <= 0 || inner.w <= 0 || inner.h <= 0) {
    return false;
  }
  return (
    inner.x >= outer.x &&
    inner.y >= outer.y &&
    inner.x + inner.w <= outer.x + outer.w &&
    inner.y + inner.h <= outer.y + outer.h
  );
}

function formatHostClipPath(rect, clip) {
  if (rect.w <= 0 || rect.h <= 0 || clip.w <= 0 || clip.h <= 0) {
    return "none";
  }
  const top = Math.max(0, clip.y - rect.y);
  const left = Math.max(0, clip.x - rect.x);
  const right = Math.max(0, rect.x + rect.w - (clip.x + clip.w));
  const bottom = Math.max(0, rect.y + rect.h - (clip.y + clip.h));
  if (top === 0 && right === 0 && bottom === 0 && left === 0) {
    return "none";
  }
  return `inset(${top}px ${right}px ${bottom}px ${left}px)`;
}

function clampHostOrder(order) {
  const n = Math.trunc(cleanHostFinite(order));
  if (n < -MAX_HOST_ORDER) return -MAX_HOST_ORDER;
  return n > MAX_HOST_ORDER ? MAX_HOST_ORDER : n;
}

function createHostWebViewBridge(deps) {
  const {
    doc,
    win,
    getCanvas,
    getContainer,
    readCanvasRect,
    getLastGeom,
    isStopped,
    isPageUnloading,
    isCanvasVisible,
    isPageSuspended,
    getRecoveryEpoch = () => 0,
    focusArbiter,
    postToWorker,
    onChildDocFocus,
  } = deps;

  const webHosts = new Map();
  let hostLayer = null;
  let bridgeAbortCtrl = null;
  let modalState = { active: false, rect: null };
  let hostWindowVisible = true;
  let appliedSyncSeq = 0;
  let disposed = false;

  function emitHostEvent(payload) {
    if (disposed || isStopped() || isPageUnloading()) return;
    postToWorker({ type: "hostEvent", ...payload });
  }

  function ensureLayer() {
    if (hostLayer || disposed || !doc || typeof doc.createElement !== "function") return hostLayer;
    const parent = resolveSharedParentContainer(getCanvas, getContainer, doc);
    if (!parent || typeof parent.appendChild !== "function") return null;
    const layer = doc.createElement("div");
    layer.className = "ambi-host-layer";
    layer.style.position = "fixed";
    layer.style.pointerEvents = "none";
    layer.style.zIndex = "2";
    layer.style.overflow = "hidden";
    layer.style.isolation = "isolate";
    parent.appendChild(layer);
    hostLayer = layer;
    syncLayerGeom();
    if (win && typeof win.addEventListener === "function" && !bridgeAbortCtrl) {
      bridgeAbortCtrl = new AbortController();
      win.addEventListener("message", handleWindowMessage, { signal: bridgeAbortCtrl.signal });
    }
    return hostLayer;
  }

  function removeLayerIfEmpty() {
    if (webHosts.size > 0) return;
    if (bridgeAbortCtrl) {
      bridgeAbortCtrl.abort();
      bridgeAbortCtrl = null;
    }
    if (hostLayer) {
      removeElementSafe(hostLayer);
      hostLayer = null;
    }
  }

  function syncLayerGeom() {
    if (!hostLayer) return;
    const rect = readCanvasRect();
    const lg = getLastGeom();
    const w = rect.width > 0 ? rect.width : (lg ? lg.width : 0);
    const h = rect.height > 0 ? rect.height : (lg ? lg.height : 0);
    hostLayer.style.left = `${rect.left}px`;
    hostLayer.style.top = `${rect.top}px`;
    hostLayer.style.width = `${w}px`;
    hostLayer.style.height = `${h}px`;
  }

  function isEntryModalBlocked(entry) {
    if (!modalState.active) return false;
    return !isRectContained(entry.clip, modalState.rect);
  }

  function isEntryGeometryValid(entry) {
    return (
      !disposed &&
      !isStopped() &&
      !isPageUnloading() &&
      entry.specVisible &&
      entry.mode === HOST_MODE_LIVE &&
      !entry.cutoutHidden &&
      !isEntryModalBlocked(entry) &&
      entry.rect.w > 0 &&
      entry.rect.h > 0 &&
      entry.clip.w > 0 &&
      entry.clip.h > 0
    );
  }

  function isEntryEffectiveVisible(entry) {
    return (
      !isPageSuspended() &&
      isCanvasVisible() &&
      hostWindowVisible &&
      isEntryGeometryValid(entry)
    );
  }

  function isEntryInteractive(entry) {
    return isEntryEffectiveVisible(entry) && !entry.disabled;
  }

  function isEntryInteractiveIgnoringWindow(entry) {
    return isEntryGeometryValid(entry) && !entry.disabled;
  }

  function applyEntryGeometryStyle(iframe, entry) {
    iframe.style.position = "absolute";
    iframe.style.border = "0";
    iframe.style.margin = "0";
    iframe.style.padding = "0";
    iframe.style.left = `${entry.rect.x}px`;
    iframe.style.top = `${entry.rect.y}px`;
    iframe.style.width = `${entry.rect.w}px`;
    iframe.style.height = `${entry.rect.h}px`;
    iframe.style.zIndex = String(clampHostOrder(entry.order));
    iframe.style.clipPath = formatHostClipPath(entry.rect, entry.clip);
  }

  function applyEntryVisibilityStyle(iframe, vis, interactive) {
    iframe.style.visibility = vis ? "visible" : "hidden";
    iframe.style.pointerEvents = interactive ? "auto" : "none";
    iframe.tabIndex = interactive ? 0 : -1;
    if (interactive) {
      iframe.inert = false;
      removeAttrCompat(iframe, "aria-hidden");
      return;
    }
    // Avoid Blocked aria-hidden warnings when sticky WebKit blur leaves activeElement on iframe.
    if (!(doc && doc.activeElement === iframe)) {
      iframe.inert = true;
      iframe.setAttribute("aria-hidden", "true");
    }
  }

  function applyEntryStyleWithTxn(entry, txn) {
    const iframe = entry.iframe;
    if (!iframe || entry.closed) return;
    const vis = isEntryEffectiveVisible(entry);
    const interactive = isEntryInteractive(entry);
    applyEntryGeometryStyle(iframe, entry);
    if (interactive) {
      applyEntryVisibilityStyle(iframe, vis, true);
      return;
    }
    if (isPageSuspended() || isPageUnloading() || !txn) {
      applyEntryVisibilityStyle(iframe, vis, false);
      return;
    }
    if (isCanvasVisible() && hostWindowVisible) {
      txn.revokeHost(entry.id, entry.gen);
    } else {
      txn.suspendHideHost();
    }
    if (doc && doc.activeElement === iframe) {
      txn.noteBlurActiveHost();
      txn.afterBarrier(() => {
        if (!entry.closed && entry.iframe === iframe) {
          applyEntryVisibilityStyle(iframe, vis, false);
        }
      });
      return;
    }
    applyEntryVisibilityStyle(iframe, vis, false);
  }

  function findHostByElement(el) {
    if (!el) return null;
    for (const entry of webHosts.values()) {
      if (!entry.closed && entry.iframe === el) {
        return entry;
      }
    }
    return null;
  }

  function findHostByWindow(source) {
    if (source == null) return null;
    for (const entry of webHosts.values()) {
      if (!entry.closed && entry.iframe?.contentWindow === source) {
        return entry;
      }
    }
    return null;
  }

  function handleWindowMessage(ev) {
    if (disposed || isStopped() || isPageUnloading() || !ev) return;
    const entry = findHostByWindow(ev.source);
    if (!entry || entry.expectedOrigin === "") return;
    if (typeof ev.origin !== "string" || ev.origin === "null" || ev.origin !== entry.expectedOrigin) return;
    if (typeof ev.data !== "string" || !isWellFormedUTF8WithinLimit(ev.data, MAX_HOST_MESSAGE_BYTES)) return;
    emitHostEvent({
      hostID: entry.id,
      gen: entry.gen,
      kind: HOST_EVENT_MESSAGE,
      data: ev.data,
      origin: ev.origin,
    });
  }

  function destroyEntryDOM(entry) {
    if (!entry) return;
    if (entry.childAbortCtrl) {
      entry.childAbortCtrl.abort();
      entry.childAbortCtrl = null;
    }
    if (entry.abortCtrl) {
      entry.abortCtrl.abort();
      entry.abortCtrl = null;
    }
    if (entry.iframe) {
      removeElementSafe(entry.iframe);
      entry.iframe = null;
    }
  }

  function retireEntry(entry, txn) {
    if (!entry || entry.closed) return;
    const iframe = entry.iframe;
    entry.closed = true;
    if (txn) {
      txn.revokeHost(entry.id, entry.gen);
      if (iframe && doc && doc.activeElement === iframe) {
        txn.noteBlurActiveHost();
        txn.afterBarrier(() => {
          destroyEntryDOM(entry);
          removeLayerIfEmpty();
        });
        return;
      }
    }
    destroyEntryDOM(entry);
  }

  function createEntry(item) {
    const layer = ensureLayer();
    if (!layer) return null;
    // D4-a (v1 policy A): controlled iframes intentionally omit the sandbox attribute
    // for trusted same-app embeds. Untrusted content must use a distinct origin so SOP
    // isolates it from the host document.
    const iframe = doc.createElement("iframe");
    iframe.className = "ambi-host-webview";
    iframe.setAttribute("data-ambi-host-id", item.id);
    iframe.setAttribute("data-ambi-host-gen", String(item.gen));
    iframe.setAttribute("referrerpolicy", "no-referrer");
    focusArbiter.registerHostNode(iframe);
    const ctrl = new AbortController();
    const entry = {
      id: item.id,
      gen: item.gen,
      iframe,
      abortCtrl: ctrl,
      childAbortCtrl: null,
      rect: { x: 0, y: 0, w: 0, h: 0 },
      clip: { x: 0, y: 0, w: 0, h: 0 },
      order: 0,
      mode: HOST_MODE_LIVE,
      specVisible: false,
      specFocus: false,
      disabled: false,
      cutoutHidden: false,
      hasNavigated: false,
      lastNavURL: "",
      expectedOrigin: "",
      closed: false,
    };
    if (typeof iframe.addEventListener === "function") {
      let boundChildDoc = null;
      const clearChildFocus = () => {
        if (entry.childAbortCtrl) {
          entry.childAbortCtrl.abort();
          entry.childAbortCtrl = null;
        }
        boundChildDoc = null;
      };
      const bindChildFocus = () => {
        try {
          const cd = entry.iframe?.contentDocument;
          if (!cd || typeof cd.addEventListener !== "function") {
            clearChildFocus();
            return;
          }
          if (cd === boundChildDoc) return;
          clearChildFocus();
          boundChildDoc = cd;
          const childCtrl = new AbortController();
          entry.childAbortCtrl = childCtrl;
          cd.addEventListener("focus", () => {
            if (entry.closed || ctrl.signal.aborted || childCtrl.signal.aborted) return;
            if (doc?.activeElement === entry.iframe) {
              onChildDocFocus?.(entry.iframe);
            }
          }, { capture: true, signal: childCtrl.signal });
        } catch {
          clearChildFocus();
        }
      };
      iframe.addEventListener("load", () => {
        if (entry.closed || !entry.hasNavigated || ctrl.signal.aborted) return;
        let href = "";
        try {
          const rawHref = entry.iframe?.contentWindow?.location?.href;
          if (typeof rawHref === "string") href = rawHref;
        } catch {
          // D4-b (v1 policy A): cross-origin frame location is unreadable under SOP,
          // so load events fall back to lastNavURL (informational only, never used for
          // security or origin attribution).
          href = "";
        }
        if (href !== "" && href.toLowerCase().startsWith("about:")) return;
        bindChildFocus();
        emitHostEvent({ hostID: entry.id, gen: entry.gen, kind: HOST_EVENT_LOAD, url: href || entry.lastNavURL });
      }, { signal: ctrl.signal });
    }
    layer.appendChild(iframe);
    return entry;
  }

  function upsertEntry(item, txn) {
    if (!item || typeof item.id !== "string" || item.id === "" || !isWellFormedUTF8WithinLimit(item.id, MAX_HOST_ID_BYTES)) {
      return null;
    }
    if (!isPositiveSafeInt(item.gen)) return null;
    let entry = webHosts.get(item.id);
    if (entry && item.gen < entry.gen) return null;
    if (entry && item.gen > entry.gen) {
      webHosts.delete(item.id);
      retireEntry(entry, txn);
      entry = undefined;
    }
    const existed = Boolean(entry);
    const prevSpecFocus = existed ? entry.specFocus : false;
    const prevWantFocus = existed && isEntryInteractiveIgnoringWindow(entry) && prevSpecFocus;
    if (!entry) {
      if (webHosts.size >= MAX_WEBVIEW_HOSTS) return null;
      entry = createEntry(item);
      if (!entry) return null;
      webHosts.set(item.id, entry);
    }
    entry.rect = {
      x: cleanHostFinite(item.x),
      y: cleanHostFinite(item.y),
      w: cleanHostNonNeg(item.w),
      h: cleanHostNonNeg(item.h),
    };
    entry.clip = {
      x: cleanHostFinite(item.clipX),
      y: cleanHostFinite(item.clipY),
      w: cleanHostNonNeg(item.clipW),
      h: cleanHostNonNeg(item.clipH),
    };
    entry.order = clampHostOrder(item.order);
    entry.mode = cleanHostNonNeg(item.mode);
    entry.specVisible = Boolean(item.visible);
    entry.specFocus = Boolean(item.focus);
    entry.disabled = Boolean(item.disabled);
    entry.cutoutHidden = Boolean(item.cutoutHidden);
    applyEntryStyleWithTxn(entry, txn);
    if (existed && prevSpecFocus && !entry.specFocus) {
      txn.revokeHost(entry.id, entry.gen);
      return null;
    }
    const wantFocusNow = isEntryInteractiveIgnoringWindow(entry) && entry.specFocus;
    if (wantFocusNow && !prevWantFocus) {
      return entry;
    }
    return null;
  }

  function clearAllEntries(txn) {
    for (const entry of webHosts.values()) {
      retireEntry(entry, txn);
    }
    webHosts.clear();
    if (txn) {
      txn.revokeAllHosts();
      txn.afterBarrier(removeLayerIfEmpty);
      return;
    }
    removeLayerIfEmpty();
  }

  function applySync(patch) {
    if (disposed || isStopped() || isPageUnloading() || !patch || typeof patch !== "object") return;
    if (!isPositiveSafeInt(patch.syncSeq) || patch.syncSeq <= appliedSyncSeq) return;
    if (patch.recoveryEpoch !== undefined && !isValidRecoveryEpoch(patch.recoveryEpoch)) return;
    const patchEpoch = patch.recoveryEpoch === undefined ? 0 : patch.recoveryEpoch;
    const curEpoch = getRecoveryEpoch();
    appliedSyncSeq = patch.syncSeq;
    const prevHostWinVis = hostWindowVisible;
    if (!patch.clearAll && typeof patch.windowVisible === "boolean" && patchEpoch === curEpoch) {
      hostWindowVisible = patch.windowVisible;
    }
    const removes = Array.isArray(patch.removes) ? patch.removes : [];
    const upserts = Array.isArray(patch.upserts) ? patch.upserts : [];
    if (!patch.clearAll && removes.length === 0 && upserts.length === 0 && prevHostWinVis === hostWindowVisible) {
      return;
    }
    focusArbiter.refreshOSWindowFocus();
    focusArbiter.runFocusTxn("syncHosts", (txn) => {
      if (patch.clearAll) {
        clearAllEntries(txn);
        return;
      }
      for (let i = 0; i < removes.length; i += 1) {
        const rid = removes[i];
        const entry = typeof rid === "string" ? webHosts.get(rid) : undefined;
        if (!entry) continue;
        webHosts.delete(rid);
        retireEntry(entry, txn);
      }
      let lastFocusReq = null;
      for (let i = 0; i < upserts.length; i += 1) {
        const candidate = upsertEntry(upserts[i], txn);
        if (candidate) {
          lastFocusReq = candidate;
        }
      }
      if (prevHostWinVis !== hostWindowVisible) {
        applyAllStylesInTxn(txn);
        if (hostWindowVisible && isCanvasVisible() && !lastFocusReq) {
          txn.requestProgrammatic();
        }
      }
      if (lastFocusReq && !lastFocusReq.closed && isEntryInteractiveIgnoringWindow(lastFocusReq) && lastFocusReq.specFocus) {
        txn.requestHostFocus(lastFocusReq);
      }
      txn.afterBarrier(removeLayerIfEmpty);
    });
  }

  function canPostToEntry(entry, targetOrigin, data) {
    return (
      !entry.closed &&
      entry.expectedOrigin !== "" &&
      typeof targetOrigin === "string" &&
      targetOrigin !== "null" &&
      targetOrigin === entry.expectedOrigin &&
      typeof data === "string" &&
      isWellFormedUTF8WithinLimit(data, MAX_HOST_MESSAGE_BYTES) &&
      typeof entry.iframe?.contentWindow?.postMessage === "function"
    );
  }

  function applyCommand(msg) {
    if (disposed || isStopped() || isPageUnloading() || !msg || typeof msg !== "object") return;
    if (typeof msg.hostID !== "string" || !isPositiveSafeInt(msg.gen)) return;
    const entry = webHosts.get(msg.hostID);
    if (!entry || entry.closed || entry.gen !== msg.gen) return;
    switch (msg.cmd) {
      case "navigate": {
        const parsed = parseSafeWebViewURL(msg.url);
        if (!parsed || typeof msg.targetOrigin !== "string" || parsed.origin !== msg.targetOrigin) return;
        entry.hasNavigated = true;
        entry.lastNavURL = parsed.url;
        entry.expectedOrigin = parsed.origin;
        entry.iframe.src = parsed.url;
        break;
      }
      case "postMessage":
        if (!canPostToEntry(entry, msg.targetOrigin, msg.data)) return;
        entry.iframe.contentWindow.postMessage(msg.data, entry.expectedOrigin);
        break;
      case "close":
        focusArbiter.refreshOSWindowFocus();
        focusArbiter.runFocusTxn("hostClose", (txn) => {
          webHosts.delete(msg.hostID);
          retireEntry(entry, txn);
          txn.afterBarrier(removeLayerIfEmpty);
        });
        break;
      default:
        break;
    }
  }

  function applyAllStylesInTxn(txn) {
    for (const entry of webHosts.values()) {
      applyEntryStyleWithTxn(entry, txn);
    }
  }

  function refreshAllStyles() {
    if (isPageSuspended() || isPageUnloading() || isStopped() || disposed) {
      for (const entry of webHosts.values()) {
        applyEntryStyleWithTxn(entry, null);
      }
      return;
    }
    focusArbiter.runFocusTxn("refreshHostStyles", (txn) => {
      applyAllStylesInTxn(txn);
    });
  }

  function applyAllHiddenStyles() {
    for (const entry of webHosts.values()) {
      const iframe = entry.iframe;
      if (!iframe || entry.closed) continue;
      applyEntryGeometryStyle(iframe, entry);
      applyEntryVisibilityStyle(iframe, false, false);
    }
  }

  function prepareVisibilityChange(txn) {
    applyAllStylesInTxn(txn);
  }

  function setHostWindowVisible(visible) {
    hostWindowVisible = Boolean(visible);
  }

  function applyModalState(nextState) {
    const active = Boolean(nextState?.active);
    const rect = active && nextState?.rect ? { ...nextState.rect } : null;
    const sameRect =
      modalState.rect === rect ||
      (modalState.rect !== null && rect !== null &&
        modalState.rect.x === rect.x && modalState.rect.y === rect.y &&
        modalState.rect.w === rect.w && modalState.rect.h === rect.h);
    if (modalState.active === active && sameRect) return;
    modalState = { active, rect };
    focusArbiter.refreshOSWindowFocus();
    refreshAllStyles();
  }

  function emitHostFocusTransition(prev, next) {
    if (prev.id !== "") {
      emitHostEvent({ hostID: prev.id, gen: prev.gen, kind: HOST_EVENT_FOCUS_OUT, delta: 0 });
    }
    if (next.id !== "") {
      emitHostEvent({ hostID: next.id, gen: next.gen, kind: HOST_EVENT_FOCUS_IN });
    }
  }

  function disposeHosts() {
    if (disposed) return;
    disposed = true;
    clearAllEntries(null);
  }

  return {
    applySync,
    applyCommand,
    syncLayerGeom,
    refreshAllStyles,
    applyAllHiddenStyles,
    prepareVisibilityChange,
    setHostWindowVisible,
    applyModalState,
    emitHostFocusTransition,
    dispose: disposeHosts,
    findEntryByElement: findHostByElement,
    getEntry: (id, gen) => {
      const entry = webHosts.get(id);
      return entry && !entry.closed && entry.gen === gen ? entry : null;
    },
    isEntryInteractive,
    isEntryInteractiveIgnoringWindow,
    isOwnNode: (el) => findHostByElement(el) !== null,
    getCount: () => webHosts.size,
    hasLayer: () => hostLayer !== null,
  };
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

function applyEditHostStyles(el) {
  el.className = "ambi-edit-host";
  el.tabIndex = -1;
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
    runFocusTxn,
    shouldAutoFocus,
    canRestoreCanvasFocus,
    onBeforeFocusEditHost,
    onAfterFocusEditHost,
    onBeforeDeactivateEditHost,
    onCompositionEnd,
    onSessionChange,
    onPasteInvalidate,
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
  let activeHost = null;
  let editHostTag = "";
  let bridgeAbortCtrl = null;

  function abortSession() {
    if (bridgeAbortCtrl) {
      bridgeAbortCtrl.abort();
      bridgeAbortCtrl = null;
    }
    composing = false;
    suppressedComposingCodes.clear();
  }

  function isHostFocused(host) {
    return Boolean(
      host &&
      doc &&
      doc.activeElement === host &&
      (typeof doc.hasFocus !== "function" || doc.hasFocus())
    );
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

  function clearHostSlot(host, ec) {
    if (ec) {
      try {
        clearEditContextValue(ec);
      } catch {
        // Ignore value-clear errors on detached EditContext instances.
      }
    } else if (host) {
      host.value = "";
    }
  }

  function clearUnfocusedPlainInput(host, ec) {
    clearHostSlot(host, ec);
    clearPendingKey();
    onPasteInvalidate?.();
  }

  function clearRejectedCompositionEnd(host, ec, activeGen, ev) {
    clearHostSlot(host, ec);
    composing = false;
    clearPendingKey();
    onPasteInvalidate?.();
    onCompositionEnd?.();
    sendControl(encodeTextPreedit(activeGen, 0, "", eventTimestampMs(ev)));
  }

  function discardCompositionByReplacingHost(ev) {
    if (state !== BRIDGE_ACTIVE || !lastSnap) return;
    const snap = lastSnap;
    const activeGen = sessionGen;
    abortSession();
    clearPendingKey();
    onPasteInvalidate?.();
    if (backend === "editcontext") {
      activateEditContext(snap, false);
    } else {
      activateTextarea(snap, false);
    }
    onCompositionEnd?.();
    sendControl(encodeTextPreedit(activeGen, 0, "", eventTimestampMs(ev)));
  }

  function discardCompositionOnBlur(ev) {
    if (state !== BRIDGE_ACTIVE || !composing) return;
    discardCompositionByReplacingHost(ev);
  }

  function teardownDetachedHost(host, hostTag, ec) {
    if (ec) {
      try {
        clearEditContextValue(ec);
      } catch {
        // Ignore value-clear errors on detached EditContext instances.
      }
      if (host && host.editContext === ec) {
        try {
          host.editContext = null;
        } catch {
          // Ignore teardown errors on detached EditContext hosts.
        }
      }
      const c = getCanvas();
      if (c && c.editContext === ec) {
        try {
          c.editContext = null;
        } catch {
          // Ignore teardown errors on detached canvases.
        }
      }
    }
    if (!host) return;
    const tag = hostTag || (typeof host.tagName === "string" ? host.tagName.toLowerCase() : "");
    if (tag === "div") {
      syncDirectTextNode(host, "", doc);
    } else {
      host.value = "";
      host.disabled = true;
    }
    removeElementSafe(host);
  }

  function destroyEditHost(restoreFocus) {
    if (!activeHost && !editContext) return;
    const old = activeHost;
    const oldTag = editHostTag;
    const oldEC = editContext;
    const hadFocus = Boolean(old && doc && doc.activeElement === old);
    state = BRIDGE_OFF;
    activeHost = null;
    editHostTag = "";
    editContext = null;
    if (old) {
      onBeforeDeactivateEditHost?.(old, oldTag);
    }
    runFocusTxn("textBridgeDeactivate", (txn) => {
      if (restoreFocus && hadFocus && canRestoreCanvasFocus()) {
        txn.claimApp();
        txn.barrier();
      }
      teardownDetachedHost(old, oldTag, oldEC);
    }, { observeOnly: !restoreFocus });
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

  function positionEditHost(el, snap, useControl = false) {
    const rect = readCanvasRect();
    const { control, caret } = resolveBounds(snap);
    const box = useControl ? control : caret;
    const vw = Number.isFinite(win?.innerWidth) && win.innerWidth > 0 ? win.innerWidth : Math.max(1, box.x + box.w);
    const vh = Number.isFinite(win?.innerHeight) && win.innerHeight > 0 ? win.innerHeight : Math.max(1, box.y + box.h);
    let minX = 0;
    let minY = 0;
    let maxX = vw;
    let maxY = vh;
    if (useControl && rect.width > 0 && rect.height > 0) {
      minX = clamp(rect.left, 0, Math.max(0, vw - 1));
      minY = clamp(rect.top, 0, Math.max(0, vh - 1));
      maxX = clamp(rect.left + rect.width, minX, vw);
      maxY = clamp(rect.top + rect.height, minY, vh);
    }
    const left = clamp(box.x, minX, Math.max(minX, maxX - 1));
    const top = clamp(box.y, minY, Math.max(minY, maxY - 1));
    const width = Math.max(1, Math.min(box.x + box.w, maxX) - left);
    const height = Math.max(1, Math.min(box.y + box.h, maxY) - top);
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
      if (activeHost) {
        positionEditHost(activeHost, snap, true);
      }
      return;
    }
    if (backend === "textarea" && activeHost) {
      activeHost.enterKeyHint = snap.multiline ? "enter" : "done";
      positionEditHost(activeHost, snap, false);
    }
  }

  function deactivate(restoreCanvasFocus) {
    abortSession();
    clearPendingKey();
    state = BRIDGE_OFF;
    lastSnap = null;
    destroyEditHost(restoreCanvasFocus);
  }

  function mountAndSwapEditHost(nextHost, tag, snap, ec, ctrl, allowAutoFocus = true) {
    const oldHost = activeHost;
    const oldTag = editHostTag;
    const oldEC = editContext;
    const hadOldEditHostFocus = Boolean(oldHost && doc && doc.activeElement === oldHost);
    const shouldFocus = allowAutoFocus && shouldAutoFocus();
    const parent = resolveSharedParentContainer(getCanvas, getContainer, doc);
    if (parent && typeof parent.appendChild === "function") {
      parent.appendChild(nextHost);
    }
    setAriaHiddenSafe(nextHost, false, doc);
    bridgeAbortCtrl = ctrl;
    activeHost = nextHost;
    editHostTag = tag;
    editContext = ec;
    sessionGen = snap.sessionGen;
    state = BRIDGE_ACTIVE;
    lastSnap = { ...snap };
    if (ec) {
      nextHost.editContext = ec;
      updateBounds(snap);
    }
    // Synchronously mirror ARIA before moving focus, then suppress the
    // placeholder only after focus has been transferred off it.
    onBeforeFocusEditHost?.(nextHost);
    if (shouldFocus) {
      runFocusTxn("textBridgeActivate", (txn) => {
        if (hadOldEditHostFocus) {
          txn.claimApp();
        } else {
          txn.claimTextBridgeActivate();
        }
        txn.barrier();
        onAfterFocusEditHost?.(nextHost);
        if (oldHost || oldEC) {
          teardownDetachedHost(oldHost, oldTag, oldEC);
        }
      });
      return;
    }
    onAfterFocusEditHost?.(nextHost);
    if (oldHost || oldEC) {
      teardownDetachedHost(oldHost, oldTag, oldEC);
    }
  }

  function activateEditContext(snap, allowAutoFocus = true) {
    abortSession();
    clearPendingKey();

    if (!doc || typeof doc.createElement !== "function") {
      destroyEditHost(false);
      state = BRIDGE_OFF;
      lastSnap = null;
      return;
    }
    const nextHost = doc.createElement("div");
    applyEditHostStyles(nextHost);
    positionEditHost(nextHost, snap, true);

    const ec = new win.EditContext({ text: "", selectionStart: 0, selectionEnd: 0 });
    const ctrl = new AbortController();
    const { signal } = ctrl;
    const activeGen = snap.sessionGen;

    ec.addEventListener("compositionstart", (ev) => {
      if (signal.aborted || state !== BRIDGE_ACTIVE) return;
      if (!isHostFocused(nextHost)) {
        discardCompositionByReplacingHost(ev);
        return;
      }
      composing = true;
      clearPendingKey();
      onPasteInvalidate?.();
    }, { signal });

    ec.addEventListener("textupdate", (ev) => {
      if (signal.aborted || state !== BRIDGE_ACTIVE) return;
      if (!isHostFocused(nextHost)) {
        const hasCompRange = typeof ev?.compositionEnd === "number" && ev.compositionEnd > (ev?.compositionStart ?? 0);
        if (composing || hasCompRange) {
          discardCompositionByReplacingHost(ev);
          return;
        }
        clearUnfocusedPlainInput(nextHost, ec);
        return;
      }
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
      if (!isHostFocused(nextHost) || !composing) {
        clearRejectedCompositionEnd(nextHost, ec, activeGen, ev);
        return;
      }
      composing = false;
      onPasteInvalidate?.();
      onCompositionEnd?.();
      const finalText = String(ec.text ?? "");
      clearEditContextValue(ec);
      if (finalText.length > 0) {
        const buf = encodeTextCommit(activeGen, 0, finalText, eventTimestampMs(ev), true);
        if (buf) sendControl(buf);
        return;
      }
      sendControl(encodeTextPreedit(activeGen, 0, "", eventTimestampMs(ev)));
    }, { signal });

    mountAndSwapEditHost(nextHost, "div", snap, ec, ctrl, allowAutoFocus);
  }

  function activateTextarea(snap, allowAutoFocus = true) {
    abortSession();
    clearPendingKey();

    if (!doc || typeof doc.createElement !== "function") {
      destroyEditHost(false);
      state = BRIDGE_OFF;
      lastSnap = null;
      return;
    }
    const tag = snap.multiline ? "textarea" : "input";
    const nextHost = doc.createElement(tag);
    if (tag === "input") {
      nextHost.type = "text";
    }
    applyEditHostStyles(nextHost);
    // Soft-keyboard hint only; physical Enter always routes through Handler.Key.
    nextHost.enterKeyHint = snap.multiline ? "enter" : "done";
    positionEditHost(nextHost, snap, false);

    const ctrl = new AbortController();
    const { signal } = ctrl;
    const activeGen = snap.sessionGen;

    nextHost.addEventListener("beforeinput", (ev) => {
      if (signal.aborted || state !== BRIDGE_ACTIVE) return;
      const inputType = typeof ev?.inputType === "string" ? ev.inputType : "";
      if (!composing && !ev?.isComposing && inputType !== "" && !TEXTAREA_ALLOWED_INPUT_TYPES.has(inputType)) {
        if (typeof ev.preventDefault === "function") ev.preventDefault();
      }
    }, { signal });

    nextHost.addEventListener("compositionstart", (ev) => {
      if (signal.aborted || state !== BRIDGE_ACTIVE) return;
      if (!isHostFocused(nextHost)) {
        discardCompositionByReplacingHost(ev);
        return;
      }
      composing = true;
      clearPendingKey();
      onPasteInvalidate?.();
    }, { signal });

    nextHost.addEventListener("compositionupdate", (ev) => {
      if (signal.aborted || state !== BRIDGE_ACTIVE) return;
      if (!isHostFocused(nextHost)) {
        discardCompositionByReplacingHost(ev);
        return;
      }
      const raw = typeof ev?.data === "string" ? ev.data : String(nextHost.value ?? "");
      sendControl(encodeTextPreedit(activeGen, null, raw, eventTimestampMs(ev)));
    }, { signal });

    nextHost.addEventListener("compositionend", (ev) => {
      if (signal.aborted || state !== BRIDGE_ACTIVE) return;
      if (!isHostFocused(nextHost) || !composing) {
        clearRejectedCompositionEnd(nextHost, null, activeGen, ev);
        return;
      }
      composing = false;
      onPasteInvalidate?.();
      onCompositionEnd?.();
      const committed = String(nextHost.value ?? "");
      nextHost.value = "";
      if (committed.length > 0) {
        const buf = encodeTextCommit(activeGen, 0, committed, eventTimestampMs(ev), true);
        if (buf) sendControl(buf);
        return;
      }
      sendControl(encodeTextPreedit(activeGen, 0, "", eventTimestampMs(ev)));
    }, { signal });

    nextHost.addEventListener("input", (ev) => {
      if (signal.aborted || state !== BRIDGE_ACTIVE) return;
      if (!isHostFocused(nextHost)) {
        if (composing || ev?.isComposing) {
          discardCompositionByReplacingHost(ev);
          return;
        }
        clearUnfocusedPlainInput(nextHost, null);
        return;
      }
      const raw = String(nextHost.value ?? "");
      if (composing || ev?.isComposing) {
        const selEnd = typeof nextHost.selectionEnd === "number" ? nextHost.selectionEnd : null;
        sendControl(encodeTextPreedit(activeGen, selEnd, raw, eventTimestampMs(ev)));
        return;
      }
      if (raw.length === 0) return;
      const origin = consumePendingKey();
      nextHost.value = "";
      const buf = encodeTextCommit(activeGen, origin, raw, eventTimestampMs(ev));
      if (buf) sendControl(buf);
    }, { signal });

    mountAndSwapEditHost(nextHost, tag, snap, null, ctrl, allowAutoFocus);
  }

  function applySnapshot(snap) {
    if (!snap || typeof snap.sessionGen !== "number" || !Number.isSafeInteger(snap.sessionGen) || snap.sessionGen <= 0) {
      return;
    }
    if (snap.sessionGen < sessionGen) return;
    if (snap.sessionGen === sessionGen) {
      if (!snap.active) {
        if (state !== BRIDGE_OFF) {
          deactivate(true);
          onSessionChange?.();
        }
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
      onSessionChange?.();
      return;
    }
    if (backend === "editcontext") {
      activateEditContext(snap);
    } else {
      activateTextarea(snap);
    }
    onSessionChange?.();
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
    discardCompositionOnBlur,
    getSessionGen: () => sessionGen,
    hasEditHost: () => activeHost !== null,
    getEditHost: () => activeHost,
    getEditHostTag: () => editHostTag,
    isOwnNode: (el) => activeHost !== null && el === activeHost,
    preferredFocusNode: (fallbackCanvas) => (state === BRIDGE_ACTIVE && activeHost ? activeHost : fallbackCanvas),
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

export const DEFAULT_BUNDLE_ASSETS = Object.freeze({
  worker: "./worker.mjs",
  gpuExecutor: "./gpu_executor.mjs",
  webgl2Executor: "./webgl2_executor.mjs",
  webgl2Shaders: "./webgl2_shaders_gen.mjs",
  wasmExec: "./wasm_exec.js",
  appWasm: "./app.wasm",
});

const BUNDLE_ASSET_KEYS = Object.keys(DEFAULT_BUNDLE_ASSETS);
const SAFE_RELATIVE_ASSET_RE = /^\.\/[A-Za-z0-9][A-Za-z0-9._-]*$/;

function isSafeRelativeAsset(val) {
  return typeof val === "string" && !val.includes("..") && SAFE_RELATIVE_ASSET_RE.test(val);
}

export function resolveBundleAssets(doc) {
  const out = { ...DEFAULT_BUNDLE_ASSETS };
  if (!doc || typeof doc.getElementById !== "function") {
    return Object.freeze(out);
  }
  const el = doc.getElementById("ambi-bundle-assets");
  const raw = el && typeof el.textContent === "string" ? el.textContent : "";
  if (!raw) {
    return Object.freeze(out);
  }
  let parsed;
  try {
    parsed = JSON.parse(raw);
  } catch {
    // Fall back to default logical filenames on malformed JSON.
    return Object.freeze(out);
  }
  if (!parsed || typeof parsed !== "object" || Array.isArray(parsed)) {
    return Object.freeze(out);
  }
  for (let i = 0; i < BUNDLE_ASSET_KEYS.length; i += 1) {
    const key = BUNDLE_ASSET_KEYS[i];
    if (isSafeRelativeAsset(parsed[key])) {
      out[key] = parsed[key];
    }
  }
  return Object.freeze(out);
}

function resolveAssetURL(relPath, baseURL) {
  return new URL(relPath, baseURL).href;
}

function resolveForceWebGL2(env, win) {
  if (typeof env.forceWebGL2 === "boolean") return env.forceWebGL2;
  const search = typeof win?.location?.search === "string" ? win.location.search : "";
  if (!search) return false;
  return new URLSearchParams(search).get("backend") === "webgl2";
}

function bootErrMessage(err) {
  if (!err) return "unknown error";
  if (typeof err === "string") return err;
  return err.message ? String(err.message) : String(err);
}

export function createHostController(env = {}) {
  const hostID = (nextHostInstanceID += 1);
  const win = env.win ?? (typeof window !== "undefined" ? window : null);
  const doc = env.doc ?? (typeof document !== "undefined" ? document : null);
  const isMac = detectIsMac(env, win);
  const baseURL = env.baseURL ?? doc?.baseURI ?? win?.location?.href ?? import.meta.url;
  const fetchImpl =
    typeof env.fetch === "function"
      ? env.fetch
      : win
        ? (typeof win.fetch === "function" ? win.fetch.bind(win) : null)
        : (typeof globalThis.fetch === "function" ? globalThis.fetch.bind(globalThis) : null);
  const wasmImpl = env.WebAssembly ?? globalThis.WebAssembly;
  const createWorker =
    env.createWorker ??
    ((url) => new Worker(url, { type: "module" }));
  const createResizeObserver =
    env.createResizeObserver ??
    (typeof ResizeObserver !== "undefined" ? (cb) => new ResizeObserver(cb) : null);
  const createEventSource =
    typeof env.createEventSource === "function"
      ? env.createEventSource
      : (typeof EventSource !== "undefined" ? (url) => new EventSource(url) : null);
  const onTerminated = typeof env.onTerminated === "function" ? env.onTerminated : null;

  let fatalShown = false;
  let finalized = false;
  let wasmBootPhase = "idle";
  let wasmAbortCtrl = null;
  let lastGeom = null;
  let lastDevicePixelBox = null;
  let canvas = env.canvas ?? null;
  let container = env.container ?? (doc ? doc.body : null);
  let worker = null;
  let inputAbortCtrl = null;
  let resizeObserver = null;
  let mediaQueries = [];
  let displayMediaQueries = [];
  let lastSentPrefs = null;
  let lastSentLocale = null;
  let lastSentDisplay = null;
  let activeDpr = 0;
  let activeDprMql = null;
  let errorNode = null;

  // Main-thread input gating, unidirectional SyncPolicy(bit0), and FocusArbiter (SSOT rows 1, 2, 7, 8, 9).
  let canvasVisible = false;
  let osWindowFocused = false;
  let internalFocusTransfer = 0;
  let pageSuspended = false;
  let pageUnloading = false;
  let recoveryEpoch = 0;
  let syncPolicyBits = 0;
  let appliedPolicyGen = 0;
  let nextKeySeq = 0;
  let pendingKeySeq = 0;
  let pendingKeyCode = "";
  const activeCapturedPointers = new Map();
  const fallbackActivePointers = new Set();
  const physicalCtrlKeys = new Set();
  const suppressedPasteCodes = new Set();
  const suppressedRelayEscapeCodes = new Set();
  const suppressedSentinelCodes = new Set();
  let safariGestureActive = false;
  let safariLastScale = 1;
  let safariGestureEndedAt = 0;

  // Native paste and lossless serial clipboard queue state (SSOT rows 7, 8, 9).
  let pasteTargetEpoch = 0;
  let pasteSeq = 0;
  let lastStrictPasteTarget = null;
  const pasteQueue = [];
  let pasteReading = false;
  const clipOps = [];
  let clipOpsBytes = 0;
  let clipActiveCount = 0;
  let clipActiveBytes = 0;
  let clipRunning = false;
  let foregroundEpoch = 0;

  // Streaming file dialogs, relayBar, writers, global quota, and downloadBar (SSOT rows 6 & 7).
  let physicalChooserOpen = false;
  const pendingDialogs = new Map();
  let relayBar = null;
  const hostWriters = new Map();
  let fallbackQuotaBytes = 0;
  let downloadContainer = null;
  const downloadRecords = new Map();
  let nextDownloadID = 0;

  // Independent OpenURL relay state (never mixed with file pendingDialogs / relayBar).
  let openURLRelay = null;
  const openURLRelayQueue = [];
  let lastOpenURLReqID = 0;

  let textBridge = null;
  let ariaBridge = null;
  let focusArbiter = null;
  let agentBridge = null;
  let hostBridge = null;
  let focusSettleTimer = null;
  let focusSettleEpoch = 0;

  function clearFocusSettle() {
    focusSettleEpoch += 1;
    if (focusSettleTimer !== null) {
      const clr = typeof win?.clearTimeout === "function" ? win.clearTimeout.bind(win) : clearTimeout;
      clr(focusSettleTimer);
      focusSettleTimer = null;
    }
  }

  function scheduleFocusSettle() {
    clearFocusSettle();
    const epoch = focusSettleEpoch;
    const setT = typeof win?.setTimeout === "function" ? win.setTimeout.bind(win) : setTimeout;
    focusSettleTimer = setT(() => {
      focusSettleTimer = null;
      if (epoch !== focusSettleEpoch || finalized || fatalShown || pageSuspended) return;
      osWindowFocused = Boolean(doc && typeof doc.hasFocus === "function" ? doc.hasFocus() : false);
      focusArbiter?.runFocusTxn("focusSettle", (txn) => {
        txn.observeDOM(doc ? doc.activeElement : null);
      }, { observeOnly: true });
    }, 0);
  }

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

  function readWindowDPR() {
    return win && Number.isFinite(win.devicePixelRatio) && win.devicePixelRatio > 0
      ? win.devicePixelRatio
      : 1;
  }

  function sampleCanvasGeometry() {
    const dpr = win ? win.devicePixelRatio : 1;
    const rect = readCanvasRect();
    const geom = normalizeGeometry(rect.width, rect.height, dpr);
    if (geom === null) return null;
    if (
      lastDevicePixelBox !== null &&
      lastDevicePixelBox.width === geom.width &&
      lastDevicePixelBox.height === geom.height &&
      lastDevicePixelBox.scale === geom.scale
    ) {
      return {
        width: geom.width,
        height: geom.height,
        scale: geom.scale,
        physWidth: lastDevicePixelBox.physWidth,
        physHeight: lastDevicePixelBox.physHeight,
      };
    }
    return geom;
  }

  function updateDevicePixelBoxFromEntries(entries) {
    const parsed = extractDevicePixelContentBox(entries, canvas);
    if (!parsed.found) return;
    if (parsed.box === null) {
      lastDevicePixelBox = null;
      return;
    }
    const dpr = readWindowDPR();
    const rect = readCanvasRect();
    const geom = normalizeGeometry(rect.width, rect.height, dpr);
    if (geom === null) {
      lastDevicePixelBox = null;
      return;
    }
    lastDevicePixelBox = {
      dpr,
      width: geom.width,
      height: geom.height,
      scale: geom.scale,
      physWidth: parsed.box.physWidth,
      physHeight: parsed.box.physHeight,
    };
  }

  function observeCanvasDevicePixelBox(observer, target) {
    try {
      observer.observe(target, { box: "device-pixel-content-box" });
    } catch {
      lastDevicePixelBox = null;
      observer.observe(target);
    }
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

  function postWorkerStructured(msg, transfer = []) {
    if (finalized || fatalShown || !worker || !msg) return;
    if (transfer.length > 0) {
      worker.postMessage(msg, transfer);
      return;
    }
    worker.postMessage(msg);
  }

  function samplePrefsFlags() {
    let flags = 0;
    for (let i = 0; i < mediaQueries.length; i += 1) {
      if (mediaQueries[i]?.matches) flags |= 1 << i;
    }
    return flags;
  }

  function sendPrefsIfChanged(force = false) {
    if (finalized || fatalShown) return;
    const buf = encodeSystemPrefs(samplePrefsFlags(), 1.0);
    const u8 = new Uint8Array(buf);
    if (!force && lastSentPrefs && sameByteArrays(lastSentPrefs, u8)) {
      return;
    }
    lastSentPrefs = u8.slice();
    sendControl(buf);
  }

  function sampleCurrentLocaleBuffer() {
    const nav = (win && win.navigator) || (typeof navigator !== "undefined" ? navigator : null);
    const intlObj = (win && win.Intl) || (typeof Intl !== "undefined" ? Intl : null);
    return encodeLocale({
      intl: intlObj,
      languages: nav?.languages,
      language: nav?.language,
    });
  }

  function sendLocaleIfChanged(force = false) {
    if (finalized || fatalShown) return;
    const buf = sampleCurrentLocaleBuffer();
    const u8 = new Uint8Array(buf);
    if (!force && lastSentLocale && sameByteArrays(lastSentLocale, u8)) {
      return;
    }
    lastSentLocale = u8.slice();
    sendControl(buf);
  }

  function sampleCurrentDisplayBuffer() {
    const p3 = Boolean(displayMediaQueries[0]?.matches);
    const rec2020 = Boolean(displayMediaQueries[1]?.matches);
    const hdr = Boolean(displayMediaQueries[2]?.matches);
    const gamut = rec2020 ? COLOR_GAMUT_REC2020 : (p3 ? COLOR_GAMUT_DISPLAY_P3 : COLOR_GAMUT_SRGB);
    const scr = win?.screen;
    return encodeDisplay(hdr, gamut, scr?.width, scr?.height);
  }

  function sendDisplayIfChanged(force = false) {
    if (finalized || fatalShown) return;
    const buf = sampleCurrentDisplayBuffer();
    const u8 = new Uint8Array(buf);
    if (!force && lastSentDisplay && sameByteArrays(lastSentDisplay, u8)) {
      return;
    }
    lastSentDisplay = u8.slice();
    sendControl(buf);
  }

  function bumpPasteTargetEpoch() {
    pasteTargetEpoch += 1;
    pasteQueue.length = 0;
  }

  function bumpForegroundEpoch() {
    foregroundEpoch += 1;
  }

  function isStrictAppPasteTarget(el) {
    return focusArbiter ? focusArbiter.isPasteTarget(el) : (el != null && (el === canvas || Boolean(textBridge?.isOwnNode(el))));
  }

  function isWindowFocused() {
    return Boolean(focusArbiter?.getPublishedWindowFocused());
  }

  function isForegroundFocused() {
    if (finalized || fatalShown || !canvasVisible || pageSuspended || !isWindowFocused()) return false;
    if (doc && doc.visibilityState !== "visible") return false;
    if (doc && typeof doc.hasFocus === "function" && !doc.hasFocus()) return false;
    return true;
  }

  function hasStrictAppPasteFocus() {
    if (!canvasVisible || !isForegroundFocused()) return false;
    if ((syncPolicyBits & SYNC_POLICY_KEY_CAPTURE) !== 0) return false;
    return isStrictAppPasteTarget(doc ? doc.activeElement : null);
  }

  function hasStrictAppPasteSurface() {
    if (!canvasVisible || !isForegroundFocused()) return false;
    return isStrictAppPasteTarget(doc ? doc.activeElement : null);
  }

  function nextPasteSeq() {
    pasteSeq += 1;
    return pasteSeq;
  }

  function updateStrictPasteTarget(el) {
    const next = isStrictAppPasteTarget(el) ? el : null;
    if (next !== lastStrictPasteTarget) {
      lastStrictPasteTarget = next;
      bumpPasteTargetEpoch();
    }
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

  function clearSuppressedTransientKeys() {
    suppressedPasteCodes.clear();
    suppressedRelayEscapeCodes.clear();
    suppressedSentinelCodes.clear();
  }

  function isFileHostStopped() {
    return finalized || fatalShown || pageUnloading;
  }

  function fsaErrorCode(err) {
    return err && err.name === "QuotaExceededError" ? FILE_ERR_DATA_TOO_LARGE : FILE_ERR_IO;
  }

  function restoreFocusIfAllowed(wasInsideRemoved = false) {
    if (!focusArbiter || isFileHostStopped()) {
      return;
    }
    if (!wasInsideRemoved && !focusArbiter.canArbitrateFocus()) {
      return;
    }
    focusArbiter.runFocusTxn("restoreFocus", (txn) => {
      if (wasInsideRemoved) {
        txn.claimApp();
        return;
      }
      txn.requestProgrammatic();
    });
  }

  function restoreFocusIfOnBody() {
    if (doc && doc.activeElement === doc.body) {
      restoreFocusIfAllowed(false);
    }
  }

  function finishDialogFocus(rec, wasInsideInput = false) {
    const active = doc ? doc.activeElement : null;
    const onNeutralOrDetached = !doc || isNeutralFocusNode(active, doc) || active.isConnected === false;
    const shouldReclaim = Boolean(wasInsideInput || (rec.restoreFocusOnFinish && onNeutralOrDetached));
    if (shouldReclaim) {
      restoreFocusIfAllowed(true);
      return;
    }
    restoreFocusIfOnBody();
  }

  function replyFileDialog(reqID, kind, errCode, extra = {}) {
    if (isFileHostStopped()) return;
    postWorkerStructured({
      type: "fileDialogResult",
      reqID,
      kind,
      errCode,
      files: extra.files ?? [],
      saveName: extra.saveName ?? "",
      saveMIME: extra.saveMIME ?? "",
    });
  }

  function replyFileStatus(type, opID, errCode) {
    if (isFileHostStopped()) return;
    postWorkerStructured({ type, opID, errCode });
  }

  function shouldReclaimRelayFocus(barState, activeEl) {
    if (!barState) return false;
    if (isNodeWithin(activeEl, barState.el)) return true;
    const onNeutralOrDetached = !doc || isNeutralFocusNode(activeEl, doc) || activeEl.isConnected === false;
    return Boolean(barState.hadFocus && onNeutralOrDetached && focusArbiter?.getClaimState() === "EXTERNAL");
  }

  function unmountRelayBar(restoreFocus, reclaimIfInside = false) {
    if (!relayBar) return;
    const old = relayBar;
    relayBar = null;
    const shouldReclaim = shouldReclaimRelayFocus(old, doc ? doc.activeElement : null);
    if (old.abortCtrl) old.abortCtrl.abort();
    removeElementSafe(old.el);
    if (restoreFocus) {
      restoreFocusIfAllowed(shouldReclaim);
      return;
    }
    if (reclaimIfInside && shouldReclaim && focusArbiter && !isFileHostStopped()) {
      focusArbiter.runFocusTxn("unmountRelayBar", (txn) => {
        txn.claimApp();
      }, { observeOnly: true });
    }
  }

  function dismissRelayBar(errCode, restoreFocus = true) {
    if (!relayBar) return;
    const reqID = relayBar.reqID;
    const rec = pendingDialogs.get(reqID);
    pendingDialogs.delete(reqID);
    unmountRelayBar(restoreFocus, !restoreFocus);
    if (rec) {
      replyFileDialog(rec.reqID, rec.kind, errCode);
    }
  }

  function mountRelayBar(rec, labelText, retryThunk) {
    if (isFileHostStopped() || pageSuspended || rec.cancelMode !== "none") {
      pendingDialogs.delete(rec.reqID);
      if (!isFileHostStopped()) {
        replyFileDialog(rec.reqID, rec.kind, FILE_ERR_ABORTED);
        if (!pageSuspended && rec.cancelMode === "all") {
          restoreFocusIfOnBody();
        }
      }
      return;
    }
    if (!doc || typeof doc.createElement !== "function") {
      pendingDialogs.delete(rec.reqID);
      replyFileDialog(rec.reqID, rec.kind, FILE_ERR_UNAVAILABLE);
      return;
    }
    unmountRelayBar(false);
    rec.phase = "relay";
    const ctrl = new AbortController();
    const { signal } = ctrl;

    const bar = doc.createElement("div");
    const state = { reqID: rec.reqID, el: bar, abortCtrl: ctrl, retryThunk, hadFocus: false };
    bar.setAttribute("role", "dialog");
    bar.setAttribute("aria-label", labelText);
    bar.setAttribute("tabindex", "-1");
    bar.style.position = "fixed";
    bar.style.bottom = "16px";
    bar.style.right = "16px";
    bar.style.zIndex = "2147483646";
    bar.style.display = "flex";
    bar.style.gap = "8px";
    bar.style.padding = "8px 12px";
    bar.style.background = "#222";
    bar.style.color = "#fff";
    bar.style.borderRadius = "8px";

    const retryBtn = doc.createElement("button");
    retryBtn.type = "button";
    retryBtn.textContent = labelText;
    retryBtn.addEventListener("click", () => {
      if (signal.aborted || isFileHostStopped()) return;
      if (shouldReclaimRelayFocus(state, doc ? doc.activeElement : null)) {
        rec.restoreFocusOnFinish = true;
      }
      unmountRelayBar(false);
      retryThunk();
    }, { signal });

    const cancelBtn = doc.createElement("button");
    cancelBtn.type = "button";
    cancelBtn.textContent = "Cancel";
    cancelBtn.addEventListener("click", () => {
      if (signal.aborted) return;
      dismissRelayBar(FILE_ERR_USER_CANCEL);
    }, { signal });

    bar.appendChild(retryBtn);
    bar.appendChild(cancelBtn);
    const parent = container || doc.body;
    if (parent && typeof parent.appendChild === "function") {
      parent.appendChild(bar);
    }
    relayBar = state;
  }

  function buildFSATypes(fsaSuffixes) {
    if (!Array.isArray(fsaSuffixes) || fsaSuffixes.length === 0) return null;
    const list = [];
    for (let i = 0; i < fsaSuffixes.length; i += 1) {
      const norm = normalizeFSASuffix(fsaSuffixes[i]);
      if (norm !== null) list.push(norm);
    }
    if (list.length === 0) return null;
    return [{ description: "Files", accept: { "application/octet-stream": list } }];
  }

  function cleanupInputChooser(rec) {
    if (rec.inputAbort) {
      rec.inputAbort.abort();
      rec.inputAbort = null;
    }
    let wasInsideInput = false;
    if (rec.activeInput) {
      wasInsideInput = isNodeWithin(doc?.activeElement, rec.activeInput);
      removeElementSafe(rec.activeInput);
      rec.activeInput = null;
    }
    return wasInsideInput;
  }

  function finishNativeDialog(rec, errCode, extra = {}) {
    const wasInsideInput = cleanupInputChooser(rec);
    pendingDialogs.delete(rec.reqID);
    physicalChooserOpen = false;
    if (!isFileHostStopped()) {
      const canceled = rec.cancelMode === "all";
      const payload = canceled ? {} : extra;
      replyFileDialog(rec.reqID, rec.kind, canceled ? FILE_ERR_ABORTED : errCode, payload);
      finishDialogFocus(rec, wasInsideInput);
    }
  }

  function openInputElement(rec, fromUserGesture) {
    if (!doc || typeof doc.createElement !== "function") {
      pendingDialogs.delete(rec.reqID);
      replyFileDialog(rec.reqID, "open", FILE_ERR_UNAVAILABLE);
      return;
    }
    const input = doc.createElement("input");
    input.type = "file";
    input.multiple = Boolean(rec.opts.multiple);
    if (Array.isArray(rec.opts.acceptSuffixes) && rec.opts.acceptSuffixes.length > 0) {
      input.accept = rec.opts.acceptSuffixes.join(",");
    }
    // Fail closed when native cancel event is unavailable (D2929).
    if (!("oncancel" in input)) {
      pendingDialogs.delete(rec.reqID);
      replyFileDialog(rec.reqID, "open", FILE_ERR_UNAVAILABLE);
      return;
    }
    // Visually hidden connected element (never display:none).
    input.style.position = "fixed";
    input.style.left = "-9999px";
    input.style.top = "0";
    input.style.width = "1px";
    input.style.height = "1px";
    input.style.opacity = "0";
    input.style.pointerEvents = "none";
    const parent = container || doc.body;
    if (parent && typeof parent.appendChild === "function") {
      parent.appendChild(input);
    }

    if (!fromUserGesture && typeof input.showPicker !== "function") {
      // Older engines without showPicker() must enter via a user click gesture.
      removeElementSafe(input);
      if (!rec.retried) {
        rec.retried = true;
        mountRelayBar(rec, "Choose file...", () => openInputElement(rec, true));
        return;
      }
      pendingDialogs.delete(rec.reqID);
      replyFileDialog(rec.reqID, "open", FILE_ERR_UNAVAILABLE);
      return;
    }

    const ctrl = new AbortController();
    const { signal } = ctrl;
    rec.phase = "native";
    rec.activeInput = input;
    rec.inputAbort = ctrl;
    physicalChooserOpen = true;

    input.addEventListener("change", () => {
      if (signal.aborted) return;
      const files = input.files ? Array.from(input.files) : [];
      finishNativeDialog(rec, FILE_ERR_NONE, { files });
    }, { once: true, signal });

    input.addEventListener("cancel", () => {
      if (signal.aborted) return;
      finishNativeDialog(rec, FILE_ERR_USER_CANCEL);
    }, { once: true, signal });

    try {
      if (fromUserGesture) {
        input.click();
      } else {
        input.showPicker();
      }
    } catch {
      const wasInsideInput = cleanupInputChooser(rec);
      physicalChooserOpen = false;
      if (!fromUserGesture && !rec.retried) {
        rec.retried = true;
        mountRelayBar(rec, "Choose file...", () => openInputElement(rec, true));
        return;
      }
      pendingDialogs.delete(rec.reqID);
      replyFileDialog(rec.reqID, "open", FILE_ERR_UNAVAILABLE);
      finishDialogFocus(rec, wasInsideInput);
    }
  }

  async function openViaFSA(rec) {
    rec.phase = "native";
    physicalChooserOpen = true;
    try {
      const pickerOpts = { multiple: Boolean(rec.opts.multiple) };
      const types = buildFSATypes(rec.opts.fsaSuffixes);
      if (types) pickerOpts.types = types;
      const handles = await win.showOpenFilePicker(pickerOpts);
      if (rec.cancelMode === "all" || isFileHostStopped()) {
        finishNativeDialog(rec, FILE_ERR_ABORTED);
        return;
      }
      const files = await Promise.all(handles.map((h) => h.getFile()));
      if (rec.cancelMode === "all" || isFileHostStopped()) {
        finishNativeDialog(rec, FILE_ERR_ABORTED);
        return;
      }
      finishNativeDialog(rec, FILE_ERR_NONE, { files });
    } catch (err) {
      const wasInsideInput = cleanupInputChooser(rec);
      physicalChooserOpen = false;
      if (rec.cancelMode === "all" || isFileHostStopped()) {
        pendingDialogs.delete(rec.reqID);
        if (!isFileHostStopped()) replyFileDialog(rec.reqID, "open", FILE_ERR_ABORTED);
        finishDialogFocus(rec, wasInsideInput);
        return;
      }
      if (err && err.name === "AbortError") {
        pendingDialogs.delete(rec.reqID);
        replyFileDialog(rec.reqID, "open", FILE_ERR_USER_CANCEL);
        finishDialogFocus(rec, wasInsideInput);
        return;
      }
      if (err && err.name === "NotAllowedError" && !rec.retried) {
        rec.retried = true;
        mountRelayBar(rec, "Choose file...", () => { openViaFSA(rec); });
        return;
      }
      pendingDialogs.delete(rec.reqID);
      replyFileDialog(rec.reqID, "open", FILE_ERR_UNAVAILABLE);
      finishDialogFocus(rec, wasInsideInput);
    }
  }

  function startOpenFileDialog(msg) {
    if (isFileHostStopped() || pageSuspended) {
      replyFileDialog(msg.reqID, "open", FILE_ERR_ABORTED);
      return;
    }
    if (physicalChooserOpen || pendingDialogs.size > 0) {
      replyFileDialog(msg.reqID, "open", FILE_ERR_UNAVAILABLE);
      return;
    }
    const rec = {
      reqID: msg.reqID,
      kind: "open",
      opts: msg,
      cancelMode: "none",
      retried: false,
      phase: "init",
      activeInput: null,
      inputAbort: null,
      restoreFocusOnFinish: false,
    };
    pendingDialogs.set(rec.reqID, rec);
    if (typeof win?.showOpenFilePicker === "function" && msg.fsaLossless) {
      openViaFSA(rec);
      return;
    }
    openInputElement(rec, false);
  }

  function registerFallbackWriter(rec, suggestedName) {
    if (hostWriters.size >= MAX_FILE_HANDLES) {
      pendingDialogs.delete(rec.reqID);
      replyFileDialog(rec.reqID, "save", FILE_ERR_DATA_TOO_LARGE);
      return;
    }
    hostWriters.set(rec.reqID, {
      reqID: rec.reqID,
      mode: "fallback",
      handle: null,
      writable: null,
      chunks: [],
      bytes: 0,
      suggestedName,
      mimeType: "",
      state: "dialog_ok",
      chain: Promise.resolve(),
    });
    pendingDialogs.delete(rec.reqID);
    replyFileDialog(rec.reqID, "save", FILE_ERR_NONE, { saveName: suggestedName, saveMIME: "" });
  }

  async function saveViaFSA(rec, suggestedName) {
    rec.phase = "native";
    physicalChooserOpen = true;
    try {
      const pickerOpts = { suggestedName };
      if (rec.opts.fsaLossless) {
        const types = buildFSATypes(rec.opts.fsaSuffixes);
        if (types) pickerOpts.types = types;
      }
      const handle = await win.showSaveFilePicker(pickerOpts);
      if (rec.cancelMode === "all" || isFileHostStopped()) {
        finishNativeDialog(rec, FILE_ERR_ABORTED);
        return;
      }
      if (hostWriters.size >= MAX_FILE_HANDLES) {
        finishNativeDialog(rec, FILE_ERR_DATA_TOO_LARGE);
        return;
      }
      const saveName = typeof handle?.name === "string" && handle.name ? handle.name : suggestedName;
      hostWriters.set(rec.reqID, {
        reqID: rec.reqID,
        mode: "fsa",
        handle,
        writable: null,
        chunks: null,
        bytes: 0,
        suggestedName: saveName,
        mimeType: "",
        state: "dialog_ok",
        chain: Promise.resolve(),
      });
      finishNativeDialog(rec, FILE_ERR_NONE, { saveName, saveMIME: "" });
    } catch (err) {
      physicalChooserOpen = false;
      if (rec.cancelMode === "all" || isFileHostStopped()) {
        pendingDialogs.delete(rec.reqID);
        if (!isFileHostStopped()) replyFileDialog(rec.reqID, "save", FILE_ERR_ABORTED);
        finishDialogFocus(rec, false);
        return;
      }
      if (err && err.name === "AbortError") {
        pendingDialogs.delete(rec.reqID);
        replyFileDialog(rec.reqID, "save", FILE_ERR_USER_CANCEL);
        finishDialogFocus(rec, false);
        return;
      }
      if (err && err.name === "NotAllowedError" && !rec.retried) {
        rec.retried = true;
        mountRelayBar(rec, "Save file...", () => { saveViaFSA(rec, suggestedName); });
        return;
      }
      pendingDialogs.delete(rec.reqID);
      replyFileDialog(rec.reqID, "save", FILE_ERR_UNAVAILABLE);
      finishDialogFocus(rec, false);
    }
  }

  function startSaveFileDialog(msg) {
    if (isFileHostStopped() || pageSuspended) {
      replyFileDialog(msg.reqID, "save", FILE_ERR_ABORTED);
      return;
    }
    if (physicalChooserOpen || pendingDialogs.size > 0) {
      replyFileDialog(msg.reqID, "save", FILE_ERR_UNAVAILABLE);
      return;
    }
    const suggestedName = sanitizeSaveFileName(msg.suggestedName, msg.acceptSuffixes);
    const rec = {
      reqID: msg.reqID,
      kind: "save",
      opts: msg,
      cancelMode: "none",
      retried: false,
      phase: "init",
      activeInput: null,
      inputAbort: null,
      restoreFocusOnFinish: false,
    };
    pendingDialogs.set(rec.reqID, rec);
    if (typeof win?.showSaveFilePicker === "function") {
      saveViaFSA(rec, suggestedName);
      return;
    }
    registerFallbackWriter(rec, suggestedName);
  }

  function handleCancelFileDialog(reqID, relayOnly) {
    const rec = pendingDialogs.get(reqID);
    if (!rec) return;
    if (rec.phase === "relay") {
      dismissRelayBar(FILE_ERR_ABORTED, !relayOnly);
      return;
    }
    if (relayOnly) {
      if (rec.cancelMode === "none") rec.cancelMode = "relay";
      return;
    }
    rec.cancelMode = "all";
  }

  function releaseFallbackBytes(n) {
    fallbackQuotaBytes -= n;
    if (fallbackQuotaBytes < 0) fallbackQuotaBytes = 0;
  }

  function abortWriterRecord(rec) {
    if (!rec || rec.state === "aborted") return;
    rec.state = "aborted";
    hostWriters.delete(rec.reqID);
    if (rec.mode === "fsa") {
      if (rec.writable && typeof rec.writable.abort === "function") {
        try {
          Promise.resolve(rec.writable.abort()).catch(() => {});
        } catch {
          // Ignore synchronous abort failures.
        }
      }
      rec.writable = null;
      return;
    }
    if (rec.bytes > 0) {
      releaseFallbackBytes(rec.bytes);
      rec.bytes = 0;
    }
    rec.chunks = [];
  }

  function enqueueWriterOp(reqID, task) {
    const rec = hostWriters.get(reqID);
    if (!rec) {
      task(null);
      return;
    }
    rec.chain = rec.chain.then(() => task(rec), () => task(rec));
  }

  function handleFileWriteOpen(msg) {
    enqueueWriterOp(msg.reqID, async (rec) => {
      if (isFileHostStopped() || !rec || rec.state !== "dialog_ok") {
        replyFileStatus("fileWriteOpenResult", msg.opID, FILE_ERR_CLOSED);
        return;
      }
      rec.mimeType = typeof msg.mimeType === "string" ? msg.mimeType : "";
      if (rec.mode === "fallback") {
        rec.state = "open";
        rec.chunks = [];
        rec.bytes = 0;
        replyFileStatus("fileWriteOpenResult", msg.opID, FILE_ERR_NONE);
        return;
      }
      try {
        const writable = await rec.handle.createWritable();
        if (rec.state !== "dialog_ok" || isFileHostStopped()) {
          Promise.resolve(writable.abort?.()).catch(() => {});
          replyFileStatus("fileWriteOpenResult", msg.opID, FILE_ERR_CLOSED);
          return;
        }
        rec.writable = writable;
        rec.state = "open";
        replyFileStatus("fileWriteOpenResult", msg.opID, FILE_ERR_NONE);
      } catch (err) {
        abortWriterRecord(rec);
        replyFileStatus("fileWriteOpenResult", msg.opID, fsaErrorCode(err));
      }
    });
  }

  function handleFileWriteChunk(msg) {
    enqueueWriterOp(msg.reqID, async (rec) => {
      if (isFileHostStopped() || !rec || rec.state !== "open") {
        replyFileStatus("fileWriteChunkResult", msg.opID, FILE_ERR_CLOSED);
        return;
      }
      const bytes = msg.bytes instanceof Uint8Array ? msg.bytes : null;
      if (!bytes) {
        abortWriterRecord(rec);
        replyFileStatus("fileWriteChunkResult", msg.opID, FILE_ERR_IO);
        return;
      }
      if (rec.mode === "fallback") {
        if (fallbackQuotaBytes + bytes.byteLength > MAX_FALLBACK_QUOTA_BYTES) {
          abortWriterRecord(rec);
          replyFileStatus("fileWriteChunkResult", msg.opID, FILE_ERR_DATA_TOO_LARGE);
          return;
        }
        fallbackQuotaBytes += bytes.byteLength;
        rec.bytes += bytes.byteLength;
        rec.chunks.push(bytes);
        replyFileStatus("fileWriteChunkResult", msg.opID, FILE_ERR_NONE);
        return;
      }
      try {
        await rec.writable.write(bytes);
        if (isFileHostStopped()) {
          abortWriterRecord(rec);
          return;
        }
        replyFileStatus("fileWriteChunkResult", msg.opID, FILE_ERR_NONE);
      } catch (err) {
        abortWriterRecord(rec);
        replyFileStatus("fileWriteChunkResult", msg.opID, fsaErrorCode(err));
      }
    });
  }

  function urlAPI() {
    return win?.URL ?? (typeof URL !== "undefined" ? URL : null);
  }

  function cleanupDownloadRecord(dlID, restoreFocus) {
    const entry = downloadRecords.get(dlID);
    if (!entry) return;
    downloadRecords.delete(dlID);
    if (entry.revokeTimer !== null) {
      clearTimeout(entry.revokeTimer);
      entry.revokeTimer = null;
    }
    if (entry.abortCtrl) entry.abortCtrl.abort();
    const hadBar = entry.inBar;
    entry.inBar = false;
    const removeContainer = Boolean(downloadContainer && !hasActiveDownloadBar());
    const wasInsideRemoved = Boolean(
      isNodeWithin(doc?.activeElement, entry.el) ||
      (removeContainer && isNodeWithin(doc?.activeElement, downloadContainer)),
    );
    removeElementSafe(entry.el);
    entry.el = null;
    if (removeContainer) {
      removeElementSafe(downloadContainer);
      downloadContainer = null;
    }
    if (entry.url) {
      try {
        urlAPI()?.revokeObjectURL?.(entry.url);
      } catch {
        // Ignore revoke errors during teardown.
      }
      entry.url = "";
    }
    releaseFallbackBytes(entry.bytes);
    entry.bytes = 0;
    if (restoreFocus && hadBar) {
      restoreFocusIfAllowed(wasInsideRemoved);
    }
  }

  function hasActiveDownloadBar() {
    for (const entry of downloadRecords.values()) {
      if (entry.inBar) return true;
    }
    return false;
  }

  function countActiveDownloadBar() {
    let n = 0;
    for (const entry of downloadRecords.values()) {
      if (entry.inBar) n += 1;
    }
    return n;
  }

  function startRevokeTimer(entry) {
    if (entry.revokeTimer !== null) return;
    entry.started = true;
    entry.revokeTimer = setTimeout(() => {
      cleanupDownloadRecord(entry.id, false);
    }, OBJECT_URL_REVOKE_DELAY_MS);
  }

  function ensureDownloadContainer() {
    if (downloadContainer) return downloadContainer;
    const box = doc.createElement("div");
    box.setAttribute("role", "status");
    box.setAttribute("aria-live", "polite");
    box.style.position = "fixed";
    box.style.bottom = "16px";
    box.style.left = "16px";
    box.style.zIndex = "2147483645";
    box.style.display = "flex";
    box.style.flexDirection = "column";
    box.style.gap = "6px";
    const parent = container || doc.body;
    if (parent && typeof parent.appendChild === "function") {
      parent.appendChild(box);
    }
    downloadContainer = box;
    return box;
  }

  function commitFallbackDownload(rec) {
    if (downloadRecords.size >= MAX_PENDING_DOWNLOAD_SLOTS) {
      abortWriterRecord(rec);
      return FILE_ERR_UNAVAILABLE;
    }
    const BlobCtor = win?.Blob ?? (typeof Blob !== "undefined" ? Blob : null);
    const uAPI = urlAPI();
    if (!BlobCtor || typeof uAPI?.createObjectURL !== "function" || !doc || typeof doc.createElement !== "function") {
      abortWriterRecord(rec);
      return FILE_ERR_UNAVAILABLE;
    }
    let url = "";
    try {
      const blob = new BlobCtor(rec.chunks, { type: rec.mimeType || "application/octet-stream" });
      url = uAPI.createObjectURL(blob);
    } catch {
      abortWriterRecord(rec);
      return FILE_ERR_IO;
    }
    const bytes = rec.bytes;
    const fileName = rec.suggestedName;
    rec.chunks = [];
    rec.bytes = 0;
    rec.state = "committed";
    hostWriters.delete(rec.reqID);

    nextDownloadID += 1;
    const entry = {
      id: nextDownloadID,
      url,
      bytes,
      inBar: false,
      started: false,
      el: null,
      abortCtrl: null,
      revokeTimer: null,
    };
    downloadRecords.set(entry.id, entry);

    const isActive = Boolean(win?.navigator?.userActivation?.isActive);
    if (isActive) {
      const a = doc.createElement("a");
      a.href = url;
      a.download = fileName;
      a.style.display = "none";
      const parent = container || doc.body;
      parent?.appendChild?.(a);
      try {
        a.click();
      } catch {
        cleanupDownloadRecord(entry.id, false);
        return FILE_ERR_IO;
      } finally {
        removeElementSafe(a);
      }
      startRevokeTimer(entry);
      return FILE_ERR_NONE;
    }

    const ctrl = new AbortController();
    const { signal } = ctrl;
    const row = doc.createElement("div");
    row.style.display = "flex";
    row.style.gap = "8px";
    row.style.alignItems = "center";
    row.style.padding = "6px 10px";
    row.style.background = "#222";
    row.style.color = "#fff";
    row.style.borderRadius = "6px";

    const link = doc.createElement("a");
    link.href = url;
    link.download = fileName;
    link.textContent = `Download ${fileName}`;
    link.style.color = "#8cf";
    link.addEventListener("click", () => {
      if (signal.aborted) return;
      // Abort sibling listeners (including Dismiss) immediately so the 0ms
      // removal window cannot double-handle and prematurely revoke the URL.
      ctrl.abort();
      startRevokeTimer(entry);
      setTimeout(() => {
        if (!entry.inBar) return;
        entry.inBar = false;
        const removeContainer = Boolean(downloadContainer && !hasActiveDownloadBar());
        const wasInsideRemoved = Boolean(
          isNodeWithin(doc?.activeElement, entry.el) ||
          (removeContainer && isNodeWithin(doc?.activeElement, downloadContainer)),
        );
        removeElementSafe(entry.el);
        entry.el = null;
        if (removeContainer) {
          removeElementSafe(downloadContainer);
          downloadContainer = null;
        }
        restoreFocusIfAllowed(wasInsideRemoved);
      }, 0);
    }, { once: true, signal });

    const closeBtn = doc.createElement("button");
    closeBtn.type = "button";
    closeBtn.textContent = "Dismiss";
    closeBtn.addEventListener("click", () => {
      if (signal.aborted) return;
      cleanupDownloadRecord(entry.id, true);
    }, { once: true, signal });

    row.appendChild(link);
    row.appendChild(closeBtn);
    ensureDownloadContainer().appendChild(row);
    entry.inBar = true;
    entry.el = row;
    entry.abortCtrl = ctrl;
    return FILE_ERR_NONE;
  }

  function handleFileWriteCommit(msg) {
    enqueueWriterOp(msg.reqID, async (rec) => {
      if (isFileHostStopped() || !rec || rec.state !== "open") {
        replyFileStatus("fileWriteCommitResult", msg.opID, FILE_ERR_CLOSED);
        return;
      }
      if (rec.mode === "fallback") {
        const code = commitFallbackDownload(rec);
        replyFileStatus("fileWriteCommitResult", msg.opID, code);
        return;
      }
      rec.state = "committing";
      try {
        await rec.writable.close();
        rec.writable = null;
        rec.state = "committed";
        hostWriters.delete(rec.reqID);
        replyFileStatus("fileWriteCommitResult", msg.opID, FILE_ERR_NONE);
      } catch (err) {
        abortWriterRecord(rec);
        replyFileStatus("fileWriteCommitResult", msg.opID, fsaErrorCode(err));
      }
    });
  }

  function releaseAllFileResourcesSync() {
    unmountRelayBar(false);
    for (const rec of Array.from(pendingDialogs.values())) {
      rec.cancelMode = "all";
      cleanupInputChooser(rec);
      pendingDialogs.delete(rec.reqID);
    }
    physicalChooserOpen = false;
    for (const rec of Array.from(hostWriters.values())) {
      abortWriterRecord(rec);
    }
    for (const id of Array.from(downloadRecords.keys())) {
      cleanupDownloadRecord(id, false);
    }
    if (downloadContainer) {
      removeElementSafe(downloadContainer);
      downloadContainer = null;
    }
    fallbackQuotaBytes = 0;
  }

  function replyOpenURL(reqID, errCode) {
    if (isFileHostStopped()) return;
    postWorkerStructured({ type: "openURLResult", reqID, errCode });
  }

  function settleOpenURLItem(item, errCode) {
    if (!item || item.replied) return;
    item.replied = true;
    replyOpenURL(item.reqID, errCode);
  }

  function openValidatedURLDirect(validated) {
    if (validated.protocol === "http:" || validated.protocol === "https:") {
      if (!win || typeof win.open !== "function") {
        return OPEN_URL_ERR_UNAVAILABLE;
      }
      try {
        // WHATWG HTML: window.open with noopener/noreferrer always returns null
        // even on success, so never interpret a null return value as blocked.
        win.open(validated.href, "_blank", "noopener,noreferrer");
        return OPEN_URL_ERR_NONE;
      } catch {
        return OPEN_URL_ERR_UNAVAILABLE;
      }
    }
    if (!doc || typeof doc.createElement !== "function") {
      return OPEN_URL_ERR_UNAVAILABLE;
    }
    // Use a temporary <a target="_blank" rel="noopener noreferrer"> for mailto:/tel:
    // so browsers never fire top-level beforeunload (which target-less anchors do in
    // Chromium/Firefox) and Firefox avoids leaving blank tabs on mailto: (unlike window.open).
    const link = doc.createElement("a");
    link.href = validated.href;
    link.target = "_blank";
    link.rel = "noopener noreferrer";
    link.style.display = "none";
    const parent = container || doc.body;
    parent?.appendChild?.(link);
    try {
      link.click();
      return OPEN_URL_ERR_NONE;
    } catch {
      return OPEN_URL_ERR_UNAVAILABLE;
    } finally {
      removeElementSafe(link);
    }
  }

  function unmountOpenURLRelay(restoreFocus, reclaimIfInside = false) {
    if (!openURLRelay) return null;
    const old = openURLRelay;
    openURLRelay = null;
    const shouldReclaim = shouldReclaimRelayFocus(old, doc ? doc.activeElement : null);
    if (old.abortCtrl) old.abortCtrl.abort();
    removeElementSafe(old.el);
    if (restoreFocus) {
      restoreFocusIfAllowed(shouldReclaim);
    } else if (reclaimIfInside && shouldReclaim && focusArbiter && !isFileHostStopped()) {
      focusArbiter.runFocusTxn("unmountOpenURLRelay", (txn) => {
        txn.claimApp();
      }, { observeOnly: true });
    }
    return old;
  }

  function pumpOpenURLRelayQueue() {
    while (!openURLRelay && openURLRelayQueue.length > 0) {
      const next = openURLRelayQueue.shift();
      mountOpenURLRelay(next);
    }
  }

  function dismissOpenURLRelay(errCode, restoreFocus = true) {
    const old = unmountOpenURLRelay(restoreFocus, !restoreFocus);
    if (!old) return;
    settleOpenURLItem(old, errCode);
    if (!isFileHostStopped() && !pageSuspended) {
      pumpOpenURLRelayQueue();
    }
  }

  function mountOpenURLRelay(item) {
    if (isFileHostStopped() || pageSuspended) {
      settleOpenURLItem(item, OPEN_URL_ERR_ABORTED);
      return;
    }
    if (!doc || typeof doc.createElement !== "function") {
      settleOpenURLItem(item, OPEN_URL_ERR_UNAVAILABLE);
      return;
    }
    const ctrl = new AbortController();
    const { signal } = ctrl;

    const bar = doc.createElement("div");
    const state = {
      reqID: item.reqID,
      href: item.href,
      replied: item.replied,
      el: bar,
      abortCtrl: ctrl,
      hadFocus: false,
    };
    bar.className = "ambi-openurl-relay";
    bar.setAttribute("role", "dialog");
    bar.setAttribute("aria-label", "Open external link");
    bar.setAttribute("tabindex", "-1");
    bar.style.position = "fixed";
    bar.style.top = "16px";
    bar.style.right = "16px";
    bar.style.zIndex = "2147483646";
    bar.style.display = "flex";
    bar.style.alignItems = "center";
    bar.style.gap = "8px";
    bar.style.padding = "8px 12px";
    bar.style.background = "#222";
    bar.style.color = "#fff";
    bar.style.borderRadius = "8px";

    const link = doc.createElement("a");
    link.className = "ambi-openurl-link";
    link.href = item.href;
    link.target = "_blank";
    link.rel = "noopener noreferrer";
    link.textContent = "Open link";
    link.style.color = "#8cf";
    link.addEventListener("click", () => {
      if (signal.aborted || state.replied) return;
      unmountOpenURLRelay(true, false);
      settleOpenURLItem(state, OPEN_URL_ERR_NONE);
      if (!isFileHostStopped() && !pageSuspended) {
        pumpOpenURLRelayQueue();
      }
    }, { once: true, signal });

    const cancelBtn = doc.createElement("button");
    cancelBtn.type = "button";
    cancelBtn.textContent = "Cancel";
    cancelBtn.addEventListener("click", () => {
      if (signal.aborted || state.replied) return;
      dismissOpenURLRelay(OPEN_URL_ERR_ABORTED, true);
    }, { once: true, signal });

    bar.appendChild(link);
    bar.appendChild(cancelBtn);
    const parent = container || doc.body;
    if (!parent || typeof parent.appendChild !== "function") {
      ctrl.abort();
      settleOpenURLItem(item, OPEN_URL_ERR_UNAVAILABLE);
      return;
    }
    try {
      parent.appendChild(bar);
    } catch {
      ctrl.abort();
      settleOpenURLItem(item, OPEN_URL_ERR_UNAVAILABLE);
      return;
    }
    openURLRelay = state;
  }

  function handleOpenURL(msg) {
    if (!isPositiveSafeInt(msg.reqID) || !isValidRecoveryEpoch(msg.epoch)) return;
    if (msg.epoch !== recoveryEpoch) return;
    if (msg.reqID <= lastOpenURLReqID) return;
    lastOpenURLReqID = msg.reqID;
    if (isFileHostStopped() || pageSuspended) {
      replyOpenURL(msg.reqID, OPEN_URL_ERR_ABORTED);
      return;
    }
    const validated = validateHostOpenURL(msg.url);
    if (!validated) {
      replyOpenURL(msg.reqID, OPEN_URL_ERR_INVALID);
      return;
    }
    const userActivation = win?.navigator?.userActivation;
    if (!userActivation || Boolean(userActivation.isActive)) {
      replyOpenURL(msg.reqID, openValidatedURLDirect(validated));
      return;
    }
    const pendingTotal = (openURLRelay ? 1 : 0) + openURLRelayQueue.length;
    if (pendingTotal >= MAX_OPEN_URL_PENDING) {
      replyOpenURL(msg.reqID, OPEN_URL_ERR_UNAVAILABLE);
      return;
    }
    const item = { reqID: msg.reqID, href: validated.href, replied: false };
    if (openURLRelay) {
      openURLRelayQueue.push(item);
      return;
    }
    mountOpenURLRelay(item);
  }

  function handleCancelOpenURL(reqID) {
    if (!isPositiveSafeInt(reqID)) return;
    if (openURLRelay && openURLRelay.reqID === reqID) {
      dismissOpenURLRelay(OPEN_URL_ERR_ABORTED, true);
      return;
    }
    for (let i = 0; i < openURLRelayQueue.length; i += 1) {
      if (openURLRelayQueue[i].reqID === reqID) {
        const [removed] = openURLRelayQueue.splice(i, 1);
        settleOpenURLItem(removed, OPEN_URL_ERR_ABORTED);
        return;
      }
    }
  }

  function abortAllOpenURLOnSuspend() {
    const queued = openURLRelayQueue.splice(0, openURLRelayQueue.length);
    const active = unmountOpenURLRelay(false, true);
    if (active) {
      settleOpenURLItem(active, OPEN_URL_ERR_ABORTED);
    }
    for (let i = 0; i < queued.length; i += 1) {
      settleOpenURLItem(queued[i], OPEN_URL_ERR_ABORTED);
    }
  }

  function releaseAllOpenURLResourcesSync() {
    openURLRelayQueue.length = 0;
    unmountOpenURLRelay(false, false);
  }

  function canAcceptPointerOrWheel() {
    return !finalized && !fatalShown && canvasVisible && !pageSuspended;
  }

  function canHandleKeyboard(ev) {
    if (finalized || fatalShown || !canvasVisible || !isWindowFocused() || pageSuspended) {
      return false;
    }
    if (doc && doc.visibilityState !== "visible") return false;
    if (doc && typeof doc.hasFocus === "function" && !doc.hasFocus()) return false;
    if (ev && !(focusArbiter ? focusArbiter.isKeyboardTarget(ev.target) : isCanvasKeyboardTarget(ev.target, canvas, win, doc, (el) => Boolean(textBridge?.isOwnNode(el))))) {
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
    bumpPasteTargetEpoch();
  }

  function detachInputs() {
    activeDprMql = null;
    mediaQueries = [];
    displayMediaQueries = [];
    lastSentPrefs = null;
    lastSentLocale = null;
    lastSentDisplay = null;
    clearSuppressedTransientKeys();
    bumpPasteTargetEpoch();
    lastStrictPasteTarget = null;
    releaseAllPointersAndGestures();
    clearPendingKey();
    clearFocusSettle();
    // Tear down hosts before ARIA so clearing modal state never flashes a blocked iframe visible.
    hostBridge?.dispose();
    textBridge?.dispose();
    ariaBridge?.destroy(true);
    focusArbiter?.resetOnDetach();
    canvasVisible = false;
    osWindowFocused = false;
    pageSuspended = false;
    recoveryEpoch = 0;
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
    lastDevicePixelBox = null;
  }

  function finalize(code, errorMsg) {
    if (finalized) return;
    finalized = true;
    if (wasmBootPhase === "loading") {
      wasmBootPhase = "aborted";
      if (wasmAbortCtrl) {
        try {
          wasmAbortCtrl.abort();
        } catch {
          // Ignore abort errors during teardown.
        }
      }
    }
    wasmAbortCtrl = null;
    bumpForegroundEpoch();
    clipOps.length = 0;
    clipOpsBytes = 0;
    clipActiveCount = 0;
    clipActiveBytes = 0;
    releaseAllFileResourcesSync();
    releaseAllOpenURLResourcesSync();
    agentBridge?.dispose();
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
    releaseAllFileResourcesSync();
    releaseAllOpenURLResourcesSync();
    agentBridge?.dispose();
    hostBridge?.dispose();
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
    ariaBridge?.syncLayerGeom();
    hostBridge?.syncLayerGeom();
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
    if (typeof doc?.hasFocus === "function") {
      osWindowFocused = doc.hasFocus();
    }
    if (focusArbiter) {
      focusArbiter.runFocusTxn("pointerDown", (txn) => {
        txn.claimApp();
      });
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
    const kdCode = typeof ev?.code === "string" ? ev.code : "";
    if (kdCode !== "" && suppressedSentinelCodes.has(kdCode)) {
      if (ev?.repeat) {
        if (typeof ev.preventDefault === "function") ev.preventDefault();
        return;
      }
      suppressedSentinelCodes.delete(kdCode);
    }
    const composingEscape = isComposingKey(ev) || Boolean(textBridge?.isComposing());
    if (!isFileHostStopped() && !pageSuspended && !composingEscape) {
      const escKey = relayEscapeKey(ev);
      if (escKey !== "" && suppressedRelayEscapeCodes.has(escKey)) {
        if (ev?.repeat) {
          if (typeof ev.preventDefault === "function") ev.preventDefault();
          return;
        }
        // Prior keyup was lost; allow this fresh non-repeat press through.
        suppressedRelayEscapeCodes.delete(escKey);
      }
      if (isEscapeKey(ev) && (relayBar !== null || openURLRelay !== null)) {
        if (typeof ev.preventDefault === "function") ev.preventDefault();
        suppressedRelayEscapeCodes.add(escKey);
        if (openURLRelay !== null && (relayBar === null || isNodeWithin(doc?.activeElement, openURLRelay.el))) {
          dismissOpenURLRelay(OPEN_URL_ERR_ABORTED, true);
        } else {
          dismissRelayBar(FILE_ERR_USER_CANCEL);
        }
        return;
      }
    }
    if (!canHandleKeyboard(ev)) return;
    if (ariaBridge?.isRangeInputNode(ev?.target) && isRangeStepPrevented(ev, isMac)) {
      if (typeof ev.preventDefault === "function") ev.preventDefault();
    }
    const bridgeTarget = textBridge?.isActive() ? textBridge.preferredFocusNode(canvas) : null;
    const bridgeActive = Boolean(
      bridgeTarget &&
      (!doc || doc.activeElement === bridgeTarget) &&
      (ev?.target == null || ev.target === bridgeTarget),
    );
    const bridgeComposing = bridgeActive && Boolean(textBridge?.isComposing());
    const composingNow = isComposingKey(ev) || bridgeComposing;
    const code = typeof ev?.code === "string" ? ev.code : "";
    const strictPasteFocus = hasStrictAppPasteFocus();
    const nativePastePass = !composingNow && strictPasteFocus && isNativePasteKey(ev, isMac);
    if (!nativePastePass && code !== "") {
      suppressedPasteCodes.delete(code);
    }
    if (bridgeActive && composingNow) {
      textBridge.recordSuppressedCode(code);
      return;
    }
    textBridge?.consumeSuppressedCode(code);
    const prevent = shouldPreventKeyDefault(ev, syncPolicyBits, isMac, bridgeActive, bridgeComposing, strictPasteFocus);
    if (prevent && typeof ev.preventDefault === "function") {
      ev.preventDefault();
    }
    if (nativePastePass) {
      clearPendingKey();
      if (code !== "") {
        suppressedPasteCodes.add(code);
      }
      return;
    }
    const bridgeOwned = isBridgeOwnedKeyDown(ev, syncPolicyBits, isMac, bridgeActive, bridgeComposing);
    const bridgeMeta = bridgeOwned
      ? { keySeq: allocateKeySeq(), sessionGen: textBridge.getSessionGen() }
      : null;
    const buf = encodeKey(ev, true, isMac, bridgeMeta);
    if (!buf) return;
    if (bridgeMeta) {
      pendingKeySeq = bridgeMeta.keySeq;
      pendingKeyCode = code;
    } else if (!ISOLATED_MODIFIER_KEYS.has(typeof ev?.key === "string" ? ev.key : "")) {
      clearPendingKey();
    }
    sendControl(buf);
  }

  function handleKeyUp(ev) {
    trackPhysicalCtrl(ev, false);
    const upCode = typeof ev?.code === "string" ? ev.code : "";
    if (upCode !== "" && suppressedSentinelCodes.delete(upCode)) {
      return;
    }
    const escKey = relayEscapeKey(ev);
    if (escKey !== "" && suppressedRelayEscapeCodes.delete(escKey)) {
      return;
    }
    if (!canHandleKeyboard(ev)) return;
    const code = typeof ev?.code === "string" ? ev.code : "";
    if (pendingKeySeq !== 0 && code === pendingKeyCode) {
      clearPendingKey();
    }
    if (code !== "" && suppressedPasteCodes.delete(code)) {
      return;
    }
    if (textBridge?.consumeSuppressedCode(code)) {
      return;
    }
    sendControl(encodeKey(ev, false, isMac, null));
  }

  function toOwnUint8(rawBuf) {
    if (rawBuf instanceof ArrayBuffer) {
      return new Uint8Array(rawBuf);
    }
    if (ArrayBuffer.isView(rawBuf)) {
      const view = new Uint8Array(rawBuf.buffer, rawBuf.byteOffset, rawBuf.byteLength);
      return view.byteOffset === 0 && view.byteLength === view.buffer.byteLength ? view : view.slice();
    }
    return null;
  }

  function isPasteItemValid(item) {
    return (
      !finalized &&
      !fatalShown &&
      item.targetEpoch === pasteTargetEpoch &&
      item.policyGen === appliedPolicyGen &&
      hasStrictAppPasteFocus() &&
      !textBridge?.isComposing()
    );
  }

  async function readBoundedPasteImage(item) {
    try {
      if (typeof item.file.size === "number" && item.file.size > MAX_CLIP_IMAGE_BYTES) {
        return null;
      }
      const rawBuf = await item.file.arrayBuffer();
      if (!rawBuf || rawBuf.byteLength === 0 || rawBuf.byteLength > MAX_CLIP_IMAGE_BYTES) {
        return null;
      }
      const u8 = toOwnUint8(rawBuf);
      if (!u8) return null;
      return { imageType: item.imageType, imageBytes: u8, transfer: [u8.buffer] };
    } catch {
      // Ignore file read errors without wedging pasteQueue.
      return null;
    }
  }

  async function pumpPasteQueue() {
    if (pasteReading || pasteQueue.length === 0) return;
    pasteReading = true;
    try {
      while (pasteQueue.length > 0 && !finalized && !fatalShown) {
        const item = pasteQueue.shift();
        if (!isPasteItemValid(item)) continue;
        const img = await readBoundedPasteImage(item);
        if (!isPasteItemValid(item)) continue;
        if (!img && !item.hasText && item.text === "" && item.html === "" && item.urls.length === 0) {
          continue;
        }
        postWorkerStructured({
          type: "paste",
          seq: nextPasteSeq(),
          sessionGen: item.sessionGen,
          policyGen: item.policyGen,
          async: true,
          hasText: Boolean(item.hasText),
          text: item.text,
          html: item.html,
          urls: item.urls,
          imageType: img ? img.imageType : "",
          imageBytes: img ? img.imageBytes : null,
        }, img ? img.transfer : []);
      }
    } finally {
      pasteReading = false;
      if (pasteQueue.length > 0 && !finalized && !fatalShown) {
        pumpPasteQueue();
      }
    }
  }

  function handlePaste(ev) {
    if (!hasStrictAppPasteSurface()) return;
    if (isEditableElement(ev?.target) && !(focusArbiter ? focusArbiter.isInteractiveNode(ev.target) : textBridge?.isOwnNode(ev.target))) return;
    // Always preventDefault synchronously first so empty/blocked pastes cannot
    // mutate the hidden textarea slot.
    if (typeof ev?.preventDefault === "function") {
      ev.preventDefault();
    }
    if ((syncPolicyBits & SYNC_POLICY_KEY_CAPTURE) !== 0 || isComposingKey(ev) || textBridge?.isComposing()) {
      return;
    }
    const cd = ev?.clipboardData;
    if (!cd) return;
    let hasText = false;
    let text = "";
    let html = "";
    let urls = [];
    if (typeof cd.getData === "function") {
      const hasPlainType = Array.from(cd.types ?? []).includes("text/plain");
      const rawText = cd.getData("text/plain");
      if (typeof rawText === "string" && textEncoder.encode(rawText).byteLength <= MAX_CLIP_DATA_BYTES) {
        text = rawText;
        hasText = hasPlainType || rawText !== "";
      }
      const rawHTML = cd.getData("text/html");
      if (typeof rawHTML === "string" && textEncoder.encode(rawHTML).byteLength <= MAX_CLIP_DATA_BYTES) {
        html = rawHTML;
      }
      urls = parseURIListText(cd.getData("text/uri-list"));
    }
    const sessionGen = textBridge?.isActive() ? textBridge.getSessionGen() : 0;
    const policyGen = appliedPolicyGen;
    const picked = pickPasteImageFile(cd);
    if (!picked) {
      if (!hasText && text === "" && html === "" && urls.length === 0) return;
      // Non-image paste bypasses pasteQueue and posts synchronously (0ms).
      postWorkerStructured({
        type: "paste",
        seq: nextPasteSeq(),
        sessionGen,
        policyGen,
        async: false,
        hasText,
        text,
        html,
        urls,
        imageType: "",
        imageBytes: null,
      });
      return;
    }
    if (pasteQueue.length + (pasteReading ? 1 : 0) >= MAX_PASTE_QUEUE) {
      return;
    }
    pasteQueue.push({
      targetEpoch: pasteTargetEpoch,
      sessionGen,
      policyGen,
      hasText,
      text,
      html,
      urls,
      imageType: picked.type,
      file: picked.file,
    });
    pumpPasteQueue();
  }

  function replyWriteResult(writeGen, ok, writtenMask, errCode) {
    if (finalized) return;
    postWorkerStructured({
      type: "clipboardWriteResult",
      writeGen,
      ok: Boolean(ok),
      writtenMask: Number(writtenMask) & 0xff,
      errCode: Number(errCode) & 0xff,
    });
  }

  function replyReadResult(reqID, errCode, extra = {}, transfer = []) {
    if (finalized) return;
    postWorkerStructured({
      type: "clipboardReadResult",
      reqID,
      errCode: Number(errCode) & 0xff,
      hasText: Boolean(extra.hasText),
      text: extra.text ?? "",
      html: extra.html ?? "",
      imageType: extra.imageType ?? "",
      imageBytes: extra.imageBytes ?? null,
      customEntries: extra.customEntries ?? [],
    }, transfer);
  }

  function estimateWriteOpBytes(msg) {
    let total = 64;
    total += typeof msg.text === "string" ? textEncoder.encode(msg.text).byteLength : 0;
    total += typeof msg.html === "string" ? textEncoder.encode(msg.html).byteLength : 0;
    if (msg.pngBytes && typeof msg.pngBytes.byteLength === "number") total += msg.pngBytes.byteLength;
    if (Array.isArray(msg.customEntries)) {
      for (let i = 0; i < msg.customEntries.length; i += 1) {
        const b = msg.customEntries[i]?.bytes;
        if (b && typeof b.byteLength === "number") total += b.byteLength;
      }
    }
    return total;
  }

  function enqueueClipOp(op) {
    if (finalized) return;
    if (op.kind === "write" || op.kind === "clear") {
      if (!isForegroundFocused()) {
        replyWriteResult(op.id, false, 0, CLIP_ERR_UNAVAILABLE);
        return;
      }
    }
    if (clipOps.length + clipActiveCount >= CLIP_OPS_MAX || clipOpsBytes + clipActiveBytes + op.estBytes > CLIP_OPS_MAX_BYTES) {
      if (op.kind === "read") {
        replyReadResult(op.id, CLIP_ERR_DATA_TOO_LARGE);
      } else {
        replyWriteResult(op.id, false, 0, CLIP_ERR_DATA_TOO_LARGE);
      }
      return;
    }
    clipOps.push(op);
    clipOpsBytes += op.estBytes;
    pumpClipOps();
  }

  async function execClipWrite(op, replyOnce) {
    const clipboard = win?.navigator?.clipboard ?? (typeof navigator !== "undefined" ? navigator.clipboard : null);
    if (!clipboard || op.fgEpoch !== foregroundEpoch || !isForegroundFocused()) {
      replyOnce(false, 0, CLIP_ERR_UNAVAILABLE);
      return;
    }
    const msg = op.payload;
    const hasText = Boolean(msg.hasText);
    const text = typeof msg.text === "string" ? msg.text : "";
    const html = typeof msg.html === "string" ? msg.html : "";
    const pngBytes = msg.pngBytes && typeof msg.pngBytes.byteLength === "number" && msg.pngBytes.byteLength > 0 ? msg.pngBytes : null;
    const customEntries = Array.isArray(msg.customEntries) ? msg.customEntries : [];

    if (hasText && !html && !pngBytes && customEntries.length === 0) {
      if (typeof clipboard.writeText !== "function") {
        replyOnce(false, 0, CLIP_ERR_UNAVAILABLE);
        return;
      }
      await clipboard.writeText(text);
      replyOnce(true, CLIP_FMT_TEXT, CLIP_ERR_NONE);
      return;
    }

    const ItemCtor = win?.ClipboardItem ?? (typeof ClipboardItem !== "undefined" ? ClipboardItem : null);
    const BlobCtor = win?.Blob ?? (typeof Blob !== "undefined" ? Blob : null);
    if (typeof clipboard.write !== "function" || !ItemCtor || !BlobCtor) {
      replyOnce(false, 0, CLIP_ERR_UNAVAILABLE);
      return;
    }

    const itemMap = {};
    let writtenMask = 0;
    if (hasText) {
      itemMap["text/plain"] = new BlobCtor([text], { type: "text/plain" });
      writtenMask |= CLIP_FMT_TEXT;
    }
    if (html) {
      itemMap["text/html"] = new BlobCtor([html], { type: "text/html" });
      writtenMask |= CLIP_FMT_HTML;
    }
    if (pngBytes) {
      itemMap["image/png"] = new BlobCtor([pngBytes], { type: "image/png" });
      writtenMask |= CLIP_FMT_IMAGE;
    }
    for (let i = 0; i < customEntries.length; i += 1) {
      const entry = customEntries[i];
      if (!entry || !validateCustomKeyJS(entry.mime) || !entry.bytes || entry.bytes.byteLength === 0) continue;
      const webMime = `web ${entry.mime}`;
      if (typeof ItemCtor.supports === "function") {
        if (ItemCtor.supports(webMime)) {
          itemMap[webMime] = new BlobCtor([entry.bytes], { type: entry.mime });
          writtenMask |= CLIP_FMT_CUSTOM;
        }
      } else {
        itemMap[webMime] = new BlobCtor([entry.bytes], { type: entry.mime });
        writtenMask |= CLIP_FMT_CUSTOM;
      }
    }
    if (writtenMask === 0) {
      replyOnce(false, 0, CLIP_ERR_UNSUPPORTED);
      return;
    }
    if (op.fgEpoch !== foregroundEpoch || !isForegroundFocused()) {
      replyOnce(false, 0, CLIP_ERR_UNAVAILABLE);
      return;
    }
    await clipboard.write([new ItemCtor(itemMap)]);
    replyOnce(true, writtenMask, CLIP_ERR_NONE);
  }

  async function execClipClear(op, replyOnce) {
    const clipboard = win?.navigator?.clipboard ?? (typeof navigator !== "undefined" ? navigator.clipboard : null);
    if (!clipboard || typeof clipboard.writeText !== "function" || op.fgEpoch !== foregroundEpoch || !isForegroundFocused()) {
      replyOnce(false, 0, CLIP_ERR_UNAVAILABLE);
      return;
    }
    await clipboard.writeText("");
    replyOnce(true, 0, CLIP_ERR_NONE);
  }

  async function readTextBlobBounded(blob) {
    if (typeof blob.size === "number" && blob.size > MAX_CLIP_DATA_BYTES) {
      return { errCode: CLIP_ERR_DATA_TOO_LARGE };
    }
    const text = await blob.text();
    if (typeof text !== "string" || textEncoder.encode(text).byteLength > MAX_CLIP_DATA_BYTES) {
      return { errCode: CLIP_ERR_DATA_TOO_LARGE };
    }
    return { errCode: CLIP_ERR_NONE, text };
  }

  async function execClipRead(op, replyOnce) {
    const clipboard = win?.navigator?.clipboard ?? (typeof navigator !== "undefined" ? navigator.clipboard : null);
    if (!clipboard || typeof clipboard.read !== "function") {
      replyOnce(CLIP_ERR_UNAVAILABLE);
      return;
    }
    let items;
    try {
      items = await clipboard.read();
    } catch (err) {
      if (err && (err.name === "DataError" || err.name === "NotFoundError")) {
        replyOnce(CLIP_ERR_NONE);
        return;
      }
      // Never fall back to readText() after NotAllowedError to avoid double prompts.
      replyOnce(CLIP_ERR_UNAVAILABLE);
      return;
    }
    if (finalized) return;

    const wantMask = op.wantMask;
    let hasText = false;
    let text = "";
    let html = "";
    let imageType = "";
    let imageBytes = null;
    let bestImgRank = IMAGE_MIME_PRIORITY.length;
    const customEntries = [];
    let customTotal = 0;
    const transfer = [];

    for (let i = 0; i < (items?.length ?? 0); i += 1) {
      const item = items[i];
      const types = Array.isArray(item?.types) ? item.types : [];
      if ((wantMask & CLIP_FMT_TEXT) !== 0 && !hasText && types.includes("text/plain")) {
        const blob = await item.getType("text/plain");
        const res = await readTextBlobBounded(blob);
        if (res.errCode !== CLIP_ERR_NONE) {
          replyOnce(res.errCode);
          return;
        }
        text = res.text;
        hasText = true;
      }
      if ((wantMask & CLIP_FMT_HTML) !== 0 && html === "" && types.includes("text/html")) {
        const blob = await item.getType("text/html");
        const res = await readTextBlobBounded(blob);
        if (res.errCode !== CLIP_ERR_NONE) {
          replyOnce(res.errCode);
          return;
        }
        html = res.text;
      }
      if ((wantMask & CLIP_FMT_IMAGE) !== 0) {
        for (let r = 0; r < bestImgRank; r += 1) {
          const mime = IMAGE_MIME_PRIORITY[r];
          if (!types.includes(mime)) continue;
          const blob = await item.getType(mime);
          if (typeof blob.size === "number" && blob.size > MAX_CLIP_IMAGE_BYTES) {
            replyOnce(CLIP_ERR_DATA_TOO_LARGE);
            return;
          }
          const buf = await blob.arrayBuffer();
          if (!buf || buf.byteLength > MAX_CLIP_IMAGE_BYTES) {
            replyOnce(CLIP_ERR_DATA_TOO_LARGE);
            return;
          }
          const u8 = buf.byteLength > 0 ? toOwnUint8(buf) : null;
          if (u8) {
            bestImgRank = r;
            imageType = mime;
            imageBytes = u8;
          }
          break;
        }
      }
      if ((wantMask & CLIP_FMT_CUSTOM) !== 0) {
        for (let j = 0; j < types.length && customEntries.length < MAX_CUSTOM_FORMATS; j += 1) {
          const t = types[j];
          if (typeof t !== "string" || !t.startsWith("web ")) continue;
          const mime = t.slice(4);
          if (!validateCustomKeyJS(mime)) continue;
          const blob = await item.getType(t);
          if (typeof blob.size === "number" && blob.size > MAX_CLIP_DATA_BYTES) {
            replyOnce(CLIP_ERR_DATA_TOO_LARGE);
            return;
          }
          const buf = await blob.arrayBuffer();
          if (!buf || buf.byteLength > MAX_CLIP_DATA_BYTES || customTotal + buf.byteLength > MAX_CLIP_DATA_BYTES) {
            replyOnce(CLIP_ERR_DATA_TOO_LARGE);
            return;
          }
          const u8 = toOwnUint8(buf);
          if (!u8) continue;
          customTotal += u8.byteLength;
          customEntries.push({ mime, bytes: u8 });
          transfer.push(u8.buffer);
        }
      }
    }
    if (imageBytes) transfer.push(imageBytes.buffer);
    replyOnce(CLIP_ERR_NONE, { hasText, text, html, imageType, imageBytes, customEntries }, transfer);
  }

  async function runOneClipOp(op) {
    let replied = false;
    const replyWriteOnce = (ok, writtenMask, errCode) => {
      if (replied) return;
      replied = true;
      replyWriteResult(op.id, ok, writtenMask, errCode);
    };
    const replyReadOnce = (errCode, extra = {}, transfer = []) => {
      if (replied) return;
      replied = true;
      replyReadResult(op.id, errCode, extra, transfer);
    };
    try {
      if (op.kind === "write") {
        await execClipWrite(op, replyWriteOnce);
      } else if (op.kind === "clear") {
        await execClipClear(op, replyWriteOnce);
      } else if (op.kind === "read") {
        await execClipRead(op, replyReadOnce);
      }
    } catch {
      if (op.kind === "read") {
        replyReadOnce(CLIP_ERR_UNAVAILABLE);
      } else {
        replyWriteOnce(false, 0, CLIP_ERR_UNAVAILABLE);
      }
    }
  }

  async function pumpClipOps() {
    if (clipRunning) return;
    clipRunning = true;
    try {
      while (clipOps.length > 0 && !finalized) {
        const op = clipOps.shift();
        clipOpsBytes -= op.estBytes;
        if (clipOpsBytes < 0) clipOpsBytes = 0;
        clipActiveCount = 1;
        clipActiveBytes = op.estBytes;
        try {
          await runOneClipOp(op);
        } finally {
          clipActiveCount = 0;
          clipActiveBytes = 0;
        }
      }
    } finally {
      clipRunning = false;
      if (clipOps.length > 0 && !finalized) {
        pumpClipOps();
      }
    }
  }

  function handleCanvasMouseDown(ev) {
    if (!finalized && !fatalShown && canvasVisible && (focusArbiter ? focusArbiter.isInteractiveNode(doc?.activeElement) : textBridge?.isOwnNode(doc?.activeElement))) {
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
    const curDpr = readWindowDPR();
    activeDpr = curDpr;
    const mql = queryMedia(`(resolution: ${curDpr}dppx)`);
    activeDprMql = mql;
    if (!mql || typeof mql.addEventListener !== "function") return;
    mql.addEventListener(
      "change",
      () => {
        if (finalized || fatalShown || signal.aborted) return;
        const nextDpr = readWindowDPR();
        if (nextDpr !== activeDpr) {
          if (lastDevicePixelBox !== null && lastDevicePixelBox.dpr !== nextDpr) {
            lastDevicePixelBox = null;
          }
          handleResize();
        }
        sendDisplayIfChanged();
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
      clearFocusSettle();
      if (internalFocusTransfer > 0) return;
      focusArbiter?.runFocusTxn("winFocus", (txn) => {
        txn.requestProgrammatic();
        hostBridge?.prepareVisibilityChange(txn);
      });
      ariaBridge?.reconcileEditHostMirror();
      sendLocaleIfChanged();
    }, { signal });
    win.addEventListener("blur", (ev) => {
      if (internalFocusTransfer > 0) return;
      const stillHasFocus = Boolean(doc && typeof doc.hasFocus === "function" && doc.hasFocus());
      if (!stillHasFocus) {
        osWindowFocused = false;
        clearFocusSettle();
      }
      bumpForegroundEpoch();
      bumpPasteTargetEpoch();
      clearSuppressedTransientKeys();
      textBridge?.discardCompositionOnBlur(ev);
      focusArbiter?.runFocusTxn("winBlur", (txn) => {
        txn.observeDOM(doc ? doc.activeElement : null);
      }, { observeOnly: true });
      if (stillHasFocus && canvasVisible) {
        scheduleFocusSettle();
      }
    }, { signal });
    win.addEventListener("languagechange", () => {
      sendLocaleIfChanged();
    }, { signal });
    win.addEventListener(
      "pagehide",
      (ev) => {
        const persisted = Boolean(ev && ev.persisted);
        osWindowFocused = false;
        bumpForegroundEpoch();
        bumpPasteTargetEpoch();
        clearSuppressedTransientKeys();
        releaseAllPointersAndGestures();
        clearPendingKey();
        clearFocusSettle();
        if (persisted) {
          pageSuspended = true;
          const commitSuspend = () => {
            textBridge?.deactivate(false);
            focusArbiter?.noteSuspended();
            ariaBridge?.suspendClear();
            hostBridge?.refreshAllStyles();
            if (relayBar) {
              dismissRelayBar(FILE_ERR_ABORTED, false);
            }
            abortAllOpenURLOnSuspend();
            agentBridge?.suspend();
          };
          if (focusArbiter) {
            focusArbiter.runFocusTxn("pagehideSuspend", (txn) => {
              txn.noteBlurActiveHost();
              txn.afterBarrier(commitSuspend);
            }, { observeOnly: true });
          } else {
            commitSuspend();
          }
          sendControl(encodePageLifecycle(LIFECYCLE_SUSPEND, false, recoveryEpoch));
          return;
        }
        // Synchronous main-thread release; Worker/Go cleanup is best-effort on hard kill (D2929).
        // Set pageUnloading before deactivating textBridge so unload never emits a redundant encodeFocus(false),
        // and dispose hosts before ARIA so clearing modal state never flashes a blocked iframe visible.
        pageUnloading = true;
        textBridge?.deactivate(false);
        sendControl(encodePageLifecycle(LIFECYCLE_UNLOAD, false, recoveryEpoch));
        hostBridge?.dispose();
        ariaBridge?.destroy(false);
        agentBridge?.dispose();
        releaseAllFileResourcesSync();
        releaseAllOpenURLResourcesSync();
      },
      { signal },
    );
    win.addEventListener(
      "pageshow",
      (ev) => {
        if (!ev || !ev.persisted) return;
        pageSuspended = false;
        if (recoveryEpoch < 0xffffffff) {
          recoveryEpoch += 1;
        }
        osWindowFocused = Boolean(doc && (typeof doc.hasFocus === "function" ? doc.hasFocus() : true));
        const visible = Boolean(doc && doc.visibilityState === "visible");
        ariaBridge?.applyVisible(canvasVisible);
        ariaBridge?.syncLayerGeom();
        hostBridge?.setHostWindowVisible(canvasVisible && visible);
        hostBridge?.syncLayerGeom();
        agentBridge?.resume();
        sendControl(encodePageLifecycle(LIFECYCLE_RESUME, visible, recoveryEpoch));
        sendDisplayIfChanged();
        focusArbiter?.runFocusTxn("pageshow", (txn) => {
          hostBridge?.prepareVisibilityChange(txn);
          txn.observePageshow();
        }, { forcePublish: true });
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
      resizeObserver = createResizeObserver((entries) => {
        if (finalized || fatalShown) return;
        updateDevicePixelBoxFromEntries(entries);
        handleResize();
      });
      observeCanvasDevicePixelBox(resizeObserver, canvas);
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
          const targetEl = ev?.target !== undefined ? ev.target : (doc ? doc.activeElement : null);
          if (ev?.target === canvas) {
            focusArbiter?.runFocusTxn("focusin", (txn) => {
              txn.observeDOM(targetEl);
            });
            return;
          }
          focusArbiter?.runFocusTxn("focusin", (txn) => {
            txn.observeDOM(targetEl);
          }, { observeOnly: true });
        },
        { signal },
      );
      doc.addEventListener(
        "focusout",
        (ev) => {
          if (internalFocusTransfer > 0) return;
          if (textBridge?.isOwnNode(ev?.target)) {
            textBridge.discardCompositionOnBlur(ev);
          }
          focusArbiter?.runFocusTxn("focusout", (txn) => {
            const target = ev && ev.relatedTarget != null ? ev.relatedTarget : (doc ? doc.activeElement : null);
            txn.observeDOM(target);
          }, { observeOnly: true });
        },
        { signal },
      );
      doc.addEventListener(
        "visibilitychange",
        (ev) => {
          const visible = doc.visibilityState === "visible";
          if (!visible) {
            bumpForegroundEpoch();
            bumpPasteTargetEpoch();
            clearSuppressedTransientKeys();
            releaseAllPointersAndGestures();
            clearPendingKey();
            textBridge?.discardCompositionOnBlur(ev);
            textBridge?.clearComposingSuppression();
          } else {
            sendLocaleIfChanged();
            sendDisplayIfChanged();
          }
          sendControl(encodeVisibility(visible));
        },
        { signal },
      );
      doc.addEventListener("paste", handlePaste, { signal });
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

    const onPrefsChange = () => sendPrefsIfChanged();
    for (let i = 0; i < mediaQueries.length; i += 1) {
      const mql = mediaQueries[i];
      if (mql && typeof mql.addEventListener === "function") {
        mql.addEventListener("change", onPrefsChange, { signal });
      }
    }
    const onDisplayChange = () => sendDisplayIfChanged();
    for (let i = 0; i < displayMediaQueries.length; i += 1) {
      const mql = displayMediaQueries[i];
      if (mql && typeof mql.addEventListener === "function") {
        mql.addEventListener("change", onDisplayChange, { signal });
      }
    }
  }

  function applyVisible(visible) {
    if (fatalShown || !canvas) return;
    if (!visible) {
      canvasVisible = false;
      bumpForegroundEpoch();
      bumpPasteTargetEpoch();
      clearSuppressedTransientKeys();
      releaseAllPointersAndGestures();
      clearPendingKey();
      clearFocusSettle();
      if (doc && typeof doc.hasFocus === "function") {
        osWindowFocused = doc.hasFocus();
      }
      const commitHide = () => {
        textBridge?.deactivate(false);
        canvas.style.visibility = "hidden";
        canvas.style.pointerEvents = "none";
        ariaBridge?.applyVisible(false);
        hostBridge?.applyAllHiddenStyles();
      };
      if (focusArbiter) {
        focusArbiter.runFocusTxn("setVisibleFalse", (txn) => {
          txn.suspendHideHost();
          txn.noteBlurActiveHost();
          txn.afterBarrier(commitHide);
        }, { observeOnly: true });
      } else {
        commitHide();
      }
      return;
    }
    canvasVisible = true;
    canvas.style.visibility = "visible";
    canvas.style.pointerEvents = "auto";
    ariaBridge?.applyVisible(true);
    if (doc && typeof doc.hasFocus === "function") {
      osWindowFocused = doc.hasFocus();
    }
    if (focusArbiter) {
      focusArbiter.runFocusTxn("setVisibleTrue", (txn) => {
        hostBridge?.prepareVisibilityChange(txn);
        txn.requestProgrammatic();
      });
    } else {
      hostBridge?.refreshAllStyles();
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
        if (finalized || fatalShown || pageUnloading) break;
        if (focusArbiter && !focusArbiter.canApplyPresentation()) break;
        if (doc && typeof doc.hasFocus === "function") {
          osWindowFocused = doc.hasFocus();
        }
        if (!focusArbiter || !focusArbiter.canArbitrateFocus()) break;
        focusArbiter.runFocusTxn("cmdFocus", (txn) => {
          txn.requestProgrammatic();
        });
        break;
      }
      case "setSyncPolicy":
        if (!fatalShown) applySyncPolicy(msg.bits, msg.gen);
        break;
      case "setTextInput":
        if (!fatalShown && !(pageSuspended && msg.active)) {
          ariaBridge?.applyTextLink(msg.textBridgeNodeID, msg.textBridgeLinkSeq);
          textBridge?.applySnapshot(msg);
          ariaBridge?.reconcileEditHostMirror();
        }
        break;
      case "axApplyPatch":
        ariaBridge?.applyPatch(msg);
        break;
      case "axClear":
        ariaBridge?.clear(msg.patchSeq, msg.textBridgeLinkSeq);
        break;
      case "axAnnounce":
        ariaBridge?.announce(msg.message, Boolean(msg.assertive));
        break;
      case "syncHosts":
        hostBridge?.applySync(msg);
        break;
      case "hostCommand":
        hostBridge?.applyCommand(msg);
        break;
      case "writeClipboard":
        if (!fatalShown) {
          enqueueClipOp({
            kind: "write",
            id: msg.writeGen,
            payload: msg,
            estBytes: estimateWriteOpBytes(msg),
            fgEpoch: foregroundEpoch,
          });
        }
        break;
      case "clearClipboard":
        if (!fatalShown) {
          enqueueClipOp({
            kind: "clear",
            id: msg.writeGen,
            estBytes: 64,
            fgEpoch: foregroundEpoch,
          });
        }
        break;
      case "readClipboard":
        if (!fatalShown) {
          enqueueClipOp({
            kind: "read",
            id: msg.reqID,
            wantMask: Number(msg.wantMask) & 0xff,
            estBytes: 64,
            fgEpoch: foregroundEpoch,
          });
        }
        break;
      case "openFileDialog":
        if (!isFileHostStopped()) startOpenFileDialog(msg);
        break;
      case "saveFileDialog":
        if (!isFileHostStopped()) startSaveFileDialog(msg);
        break;
      case "cancelFileDialog":
        if (!isFileHostStopped()) handleCancelFileDialog(msg.reqID, Boolean(msg.relayOnly));
        break;
      case "fileWriteOpen":
        if (!isFileHostStopped()) handleFileWriteOpen(msg);
        break;
      case "fileWriteChunk":
        if (!isFileHostStopped()) handleFileWriteChunk(msg);
        break;
      case "fileWriteCommit":
        if (!isFileHostStopped()) handleFileWriteCommit(msg);
        break;
      case "fileWriteAbort":
        if (!isFileHostStopped()) abortWriterRecord(hostWriters.get(msg.reqID));
        break;
      case "openURL":
        if (!isFileHostStopped()) handleOpenURL(msg);
        break;
      case "cancelOpenURL":
        if (!isFileHostStopped()) handleCancelOpenURL(msg.reqID);
        break;
      case "agentSend":
      case "agentClose":
        agentBridge?.handleWorkerMessage(msg);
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
    el.style.writingMode = "horizontal-tb";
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
    focusArbiter = createFocusArbiter({
      doc,
      win,
      getCanvas: () => canvas,
      getTextBridge: () => textBridge,
      getAriaBridge: () => ariaBridge,
      getHostBridge: () => hostBridge,
      isStopped: () => finalized || fatalShown,
      isCanvasVisible: () => canvasVisible,
      isPageSuspended: () => pageSuspended,
      isPageUnloading: () => pageUnloading,
      isOSWindowFocused: () => osWindowFocused,
      setOSWindowFocused: (v) => { osWindowFocused = Boolean(v); },
      withInternalFocusTransfer,
      onWindowFocusLost: () => {
        bumpForegroundEpoch();
        bumpPasteTargetEpoch();
        clearSuppressedTransientKeys();
        releaseAllPointersAndGestures();
        clearPendingKey();
        textBridge?.clearComposingSuppression();
      },
      onStrictPasteTargetChange: (activeEl) => updateStrictPasteTarget(activeEl),
      onPublishHostFocus: (prev, next) => hostBridge?.emitHostFocusTransition(prev, next),
      onPublishWindowFocus: (focused) => sendControl(encodeFocus(focused)),
      onDOMFocusObserved: (el, ev) => {
        if (openURLRelay) {
          if (isNodeWithin(el, openURLRelay.el)) {
            openURLRelay.hadFocus = true;
          } else if (ev.kind !== "NEUTRAL") {
            openURLRelay.hadFocus = false;
          }
        }
        if (!relayBar) return;
        if (isNodeWithin(el, relayBar.el)) {
          relayBar.hadFocus = true;
        } else if (ev.kind !== "NEUTRAL") {
          relayBar.hadFocus = false;
        }
      },
    });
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
      runFocusTxn: (reason, mutate, opts) => focusArbiter.runFocusTxn(reason, mutate, opts),
      shouldAutoFocus: () => focusArbiter.canAutoFocusTextBridge(),
      canRestoreCanvasFocus: () => focusArbiter.canArbitrateFocus(),
      onBeforeFocusEditHost: (nextHost) => ariaBridge?.prepareEditHostMirror(nextHost),
      onAfterFocusEditHost: (nextHost) => ariaBridge?.suppressLinkedPlaceholder(nextHost),
      onBeforeDeactivateEditHost: (oldHost, oldTag) => ariaBridge?.onEditHostDeactivating(oldHost, oldTag),
      onCompositionEnd: () => ariaBridge?.reconcileEditHostMirror(),
      onSessionChange: () => {
        lastStrictPasteTarget = isStrictAppPasteTarget(doc ? doc.activeElement : null) ? doc.activeElement : null;
        bumpPasteTargetEpoch();
      },
      onPasteInvalidate: () => bumpPasteTargetEpoch(),
    });
    ariaBridge = createAriaBridge({
      hostID,
      doc,
      getCanvas: () => canvas,
      getContainer: () => container,
      getTextBridge: () => textBridge,
      readCanvasRect,
      getLastGeom: () => lastGeom,
      sendControl,
      focusArbiter,
      isStopped: () => finalized || fatalShown,
      isPageUnloading: () => pageUnloading,
      isInternalFocusTransfer: () => internalFocusTransfer > 0,
      setOSWindowFocused: (v) => { osWindowFocused = Boolean(v); },
      recordSuppressedSentinelCode: (code) => suppressedSentinelCodes.add(code),
      onModalStateChange: (state) => hostBridge?.applyModalState(state),
    });
    hostBridge = createHostWebViewBridge({
      doc,
      win,
      getCanvas: () => canvas,
      getContainer: () => container,
      readCanvasRect,
      getLastGeom: () => lastGeom,
      isStopped: () => finalized || fatalShown,
      isPageUnloading: () => pageUnloading,
      isCanvasVisible: () => canvasVisible,
      isPageSuspended: () => pageSuspended,
      getRecoveryEpoch: () => recoveryEpoch,
      focusArbiter,
      postToWorker: (msg) => {
        if (worker && !finalized && !fatalShown) {
          worker.postMessage(msg);
        }
      },
      onChildDocFocus: (iframeEl) => {
        if (internalFocusTransfer > 0) return;
        if (typeof doc?.hasFocus === "function") osWindowFocused = doc.hasFocus();
        focusArbiter.runFocusTxn("childDocFocus", (txn) => {
          txn.observeDOM(iframeEl);
        }, { observeOnly: true });
      },
    });
    ariaBridge.ensureSentinel();
    mediaQueries = MEDIA_PREFS_QUERIES.map((q) => queryMedia(q));
    const prefsBuf = encodeSystemPrefs(samplePrefsFlags(), 1.0);
    lastSentPrefs = new Uint8Array(prefsBuf).slice();
    const localeBuf = sampleCurrentLocaleBuffer();
    lastSentLocale = new Uint8Array(localeBuf).slice();
    displayMediaQueries = DISPLAY_MEDIA_QUERIES.map((q) => queryMedia(q));
    const displayBuf = sampleCurrentDisplayBuffer();
    lastSentDisplay = new Uint8Array(displayBuf).slice();

    const initGeom = sampleInitGeometry();
    lastGeom = initGeom;
    osWindowFocused = Boolean(doc && typeof doc.hasFocus === "function" && doc.hasFocus());
    const activeEl = doc ? doc.activeElement : null;
    lastStrictPasteTarget = isStrictAppPasteTarget(activeEl) ? activeEl : null;
    const focused = focusArbiter.initFromDOM();
    const initState = {
      width: initGeom.width,
      height: initGeom.height,
      scale: initGeom.scale,
      physWidth: initGeom.physWidth,
      physHeight: initGeom.physHeight,
      focused,
      docVisible: Boolean(doc && doc.visibilityState === "visible"),
      dark: Boolean(mediaQueries[0]?.matches),
      reducedMotion: Boolean(mediaQueries[1]?.matches),
      prefsPacket: new Uint8Array(prefsBuf),
      localePacket: new Uint8Array(localeBuf),
      displayPacket: new Uint8Array(displayBuf),
    };

    const bundleAssets = resolveBundleAssets(doc);
    const workerURL = resolveAssetURL(bundleAssets.worker, baseURL);
    const appWasmURL = resolveAssetURL(bundleAssets.appWasm, baseURL);
    const forceWebGL2 = resolveForceWebGL2(env, win);
    const canPrecompile = Boolean(fetchImpl && wasmImpl && typeof wasmImpl.compileStreaming === "function");

    const offscreen = canvas.transferControlToOffscreen();
    worker = createWorker(workerURL);
    worker.onmessage = handleWorkerMessage;
    worker.onerror = (ev) => {
      finalize(1, ev && ev.message ? String(ev.message) : "worker error");
    };
    worker.postMessage({
      type: "init",
      canvas: offscreen,
      state: initState,
      assets: bundleAssets,
      forceWebGL2,
      wasmPrecompile: canPrecompile,
    }, [offscreen]);
    startWasmBootstrap(worker, appWasmURL, canPrecompile);
    if (finalized || fatalShown) return;

    const agentConfig = resolveBundleAgentConfig(doc, env);
    if (agentConfig.enabled) {
      agentBridge = createAgentBridge({
        win,
        config: agentConfig,
        baseURL,
        fetchImpl,
        createEventSource,
        postToWorker: (msg) => {
          if (worker && !finalized && !fatalShown) {
            worker.postMessage(msg);
          }
        },
      });
      agentBridge.start();
    }

    bindInputs();
  }

  function handleWasmBootError(targetWorker, err) {
    if (wasmBootPhase !== "loading" || finalized || worker !== targetWorker) return;
    wasmBootPhase = "failed";
    const ctrl = wasmAbortCtrl;
    wasmAbortCtrl = null;
    if (ctrl) {
      try {
        ctrl.abort();
      } catch {
        // Ignore abort errors on failed wasm bootstrap.
      }
    }
    const errText = bootErrMessage(err);
    try {
      targetWorker.postMessage({ type: "wasmError", error: errText });
    } catch {
      finalize(1, errText);
    }
  }

  function startWasmBootstrap(targetWorker, appWasmURL, canPrecompile) {
    if (!canPrecompile) {
      wasmBootPhase = "fallback-worker";
      return;
    }
    wasmBootPhase = "loading";
    wasmAbortCtrl = new AbortController();
    let respPromise;
    try {
      // Match default no-cors/include semantics of <link rel="preload" as="fetch"> without crossorigin
      // to prevent WebKit 26.4 Origin-header cache mismatches; same-origin ./<file> returns basic 200.
      respPromise = fetchImpl(appWasmURL, {
        mode: "no-cors",
        credentials: "include",
        signal: wasmAbortCtrl.signal,
      });
    } catch (err) {
      handleWasmBootError(targetWorker, err);
      return;
    }
    if (respPromise && typeof respPromise.catch === "function") {
      respPromise.catch(() => {});
    }
    const checkedResp = Promise.resolve(respPromise).then((resp) => {
      if (!resp || resp.ok === false) {
        throw new Error(`failed to fetch app.wasm (HTTP ${resp ? resp.status : "unknown"})`);
      }
      return resp;
    });
    checkedResp.catch(() => {});
    let compilePromise;
    try {
      compilePromise = wasmImpl.compileStreaming(checkedResp);
    } catch (err) {
      handleWasmBootError(targetWorker, err);
      return;
    }
    compilePromise.then(
      (module) => {
        if (wasmBootPhase !== "loading" || finalized || worker !== targetWorker) return;
        wasmAbortCtrl = null;
        wasmBootPhase = "ready";
        try {
          targetWorker.postMessage({ type: "wasmReady", module });
        } catch {
          if (finalized || worker !== targetWorker) return;
          wasmBootPhase = "fallback-worker";
          try {
            targetWorker.postMessage({ type: "wasmFallback" });
          } catch (fallbackErr) {
            wasmBootPhase = "failed";
            finalize(1, bootErrMessage(fallbackErr));
          }
        }
      },
      (err) => {
        handleWasmBootError(targetWorker, err);
      },
    );
  }

  return {
    start,
    finalize,
    handleResize,
    getState() {
      return {
        fatalShown,
        finalized,
        wasmBootPhase,
        lastGeom,
        hasErrorNode: errorNode !== null,
        appliedPolicyGen,
        syncPolicyBits,
        canvasVisible,
        osWindowFocused,
        windowFocused: isWindowFocused(),
        focusClaimState: focusArbiter ? focusArbiter.getClaimState() : "APP",
        pageSuspended,
        recoveryEpoch,
        capturedCount: activeCapturedPointers.size,
        fallbackCount: fallbackActivePointers.size,
        textBridgeBackend: textBridge ? textBridge.backend : "",
        textBridgeActive: Boolean(textBridge?.isActive()),
        textBridgeSessionGen: textBridge ? textBridge.getSessionGen() : 0,
        textBridgeComposing: Boolean(textBridge?.isComposing()),
        hasEditHost: Boolean(textBridge?.hasEditHost()),
        editHostTag: textBridge ? textBridge.getEditHostTag() : "",
        pendingKeySeq,
        suppressedPasteCodesSize: suppressedPasteCodes.size,
        pasteTargetEpoch,
        pasteQueueLen: pasteQueue.length,
        foregroundEpoch,
        clipOpsLen: clipOps.length,
        clipOpsBytes,
        clipActiveCount,
        clipActiveBytes,
        physicalChooserOpen,
        hostWritersCount: hostWriters.size,
        fallbackBytes: fallbackQuotaBytes,
        pendingObjectURLs: downloadRecords.size,
        relayActive: relayBar !== null,
        openURLRelayActive: openURLRelay !== null,
        openURLRelayQueueLen: openURLRelayQueue.length,
        downloadBarActive: hasActiveDownloadBar(),
        downloadBarCount: countActiveDownloadBar(),
        ariaActive: Boolean(ariaBridge?.isActive()),
        ariaNodeCount: ariaBridge ? ariaBridge.getNodeCount() : 0,
        hasSentinel: Boolean(ariaBridge?.hasSentinel()),
        announceTimersCount: ariaBridge ? ariaBridge.getAnnounceTimersCount() : 0,
        agentEnabled: Boolean(agentBridge?.getState().enabled),
        agentPhase: agentBridge ? agentBridge.getState().phase : "disabled",
        agentPendingCalls: agentBridge ? agentBridge.getState().pendingCalls : 0,
        agentRemoteSessions: agentBridge ? agentBridge.getState().remoteSessions : 0,
        hostWebViewCount: hostBridge ? hostBridge.getCount() : 0,
        hasHostLayer: Boolean(hostBridge?.hasLayer()),
        hostFocusedID: focusArbiter ? focusArbiter.getPublishedHostID() : "",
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
