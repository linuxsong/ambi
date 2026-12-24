// Dedicated Worker ES module runtime for ADR-084 stage 1B-1.
// Zero static external imports so Node can import this module directly.

const MAX_MSG_BYTES = 64 * 1024;
const EDGE_QUEUE_MAX_BYTES = 256 * 1024;
const MAX_LOGICAL = 16384;
const MAX_SCALE = 16;
const MAX_PHYSICAL = 16384;

const MSG_RESIZE = 1;
const MSG_APPEARANCE = 7;
const MSG_PAGE_LIFECYCLE = 8;
const LIFECYCLE_UNLOAD = 3;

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

function isValidAppearancePacket(u8) {
  return (
    u8.byteLength === 3 &&
    u8[0] === MSG_APPEARANCE &&
    isValidBoolByte(u8[1]) &&
    isValidBoolByte(u8[2])
  );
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

  // Four-slot inbox with single unified drain loop.
  let pendingResize = null;
  let pendingAppearance = null;
  let stickyUnload = null;
  const edgeQueue = [];
  let edgeQueueBytes = 0;
  let draining = false;
  let drainScheduled = false;

  function clearInbox() {
    pendingResize = null;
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
        } else if (pendingResize !== null) {
          next = pendingResize;
          pendingResize = null;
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

  function enqueueMessage(buf) {
    if (hostDisposed || terminalSent) return;
    const u8 = toUint8View(buf);
    if (!u8 || u8.byteLength < 1 || u8.byteLength > MAX_MSG_BYTES) return;

    if (u8.byteLength === 3 && u8[0] === MSG_PAGE_LIFECYCLE && u8[1] === LIFECYCLE_UNLOAD) {
      if (isValidBoolByte(u8[2])) stickyUnload = u8;
    } else if (u8.byteLength === 21 && u8[0] === MSG_RESIZE) {
      if (isValidResizePacket(u8)) pendingResize = u8;
    } else if (u8.byteLength === 3 && u8[0] === MSG_APPEARANCE) {
      if (isValidAppearancePacket(u8)) pendingAppearance = u8;
    } else {
      edgeQueue.push(u8);
      edgeQueueBytes += u8.byteLength;
      while (edgeQueueBytes > EDGE_QUEUE_MAX_BYTES && edgeQueue.length > 0) {
        const dropped = edgeQueue.shift();
        edgeQueueBytes -= dropped.byteLength;
      }
    }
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
        hasPendingResize: pendingResize !== null,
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
