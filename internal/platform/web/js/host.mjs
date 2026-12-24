// Main-thread ES module host shell for ADR-084 stage 1B-1.
// Zero static external imports so Node can import this module directly.

const MIN_LOGICAL = 1;
const MAX_LOGICAL = 16384;
const MIN_SCALE = 0.25;
const MAX_SCALE = 16;
const MIN_PHYSICAL = 1;
const MAX_PHYSICAL = 16384;

const MSG_RESIZE = 1;
const MSG_FOCUS = 5;
const MSG_VISIBILITY = 6;
const MSG_APPEARANCE = 7;
const MSG_PAGE_LIFECYCLE = 8;

const LIFECYCLE_SUSPEND = 1;
const LIFECYCLE_RESUME = 2;
const LIFECYCLE_UNLOAD = 3;

function clamp(v, lo, hi) {
  if (v < lo) return lo;
  if (v > hi) return hi;
  return v;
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

  function queryMedia(query) {
    if (!win || typeof win.matchMedia !== "function") return null;
    try {
      return win.matchMedia(query);
    } catch {
      return null;
    }
  }

  function sampleCanvasGeometry() {
    const dpr = win ? win.devicePixelRatio : 1;
    if (canvas && typeof canvas.getBoundingClientRect === "function") {
      const rect = canvas.getBoundingClientRect();
      const g = normalizeGeometry(rect.width, rect.height, dpr);
      if (g !== null) return g;
    }
    return null;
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
    if (finalized || fatalShown || !worker) return;
    worker.postMessage(buf, [buf]);
  }

  function detachInputs() {
    activeDprMql = null;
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

  function bindInputs() {
    inputAbortCtrl = new AbortController();
    const { signal } = inputAbortCtrl;

    if (createResizeObserver && canvas) {
      resizeObserver = createResizeObserver(() => handleResize());
      resizeObserver.observe(canvas);
    }
    watchDPR(signal);

    if (win && typeof win.addEventListener === "function") {
      win.addEventListener("focus", () => sendControl(encodeFocus(true)), { signal });
      win.addEventListener("blur", () => sendControl(encodeFocus(false)), { signal });
      win.addEventListener(
        "pagehide",
        (ev) => {
          const phase = ev && ev.persisted ? LIFECYCLE_SUSPEND : LIFECYCLE_UNLOAD;
          sendControl(encodePageLifecycle(phase, false));
        },
        { signal },
      );
      win.addEventListener(
        "pageshow",
        (ev) => {
          if (ev && ev.persisted) {
            const visible = Boolean(doc && doc.visibilityState === "visible");
            sendControl(encodePageLifecycle(LIFECYCLE_RESUME, visible));
          }
        },
        { signal },
      );
    }

    if (doc && typeof doc.addEventListener === "function") {
      doc.addEventListener(
        "visibilitychange",
        () => sendControl(encodeVisibility(doc.visibilityState === "visible")),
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

  function ensureCanvas() {
    if (canvas) return canvas;
    canvas = doc.createElement("canvas");
    canvas.setAttribute("tabindex", "0");
    canvas.style.display = "block";
    canvas.style.width = "100%";
    canvas.style.height = "100%";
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
    const initState = {
      width: initGeom.width,
      height: initGeom.height,
      scale: initGeom.scale,
      physWidth: initGeom.physWidth,
      physHeight: initGeom.physHeight,
      focused: Boolean(doc && typeof doc.hasFocus === "function" && doc.hasFocus()),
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
