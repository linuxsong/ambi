#!/usr/bin/env node
// Zero-dependency D3612 JS precise coverage gate for internal/platform/web/js/{host,worker}.mjs
// Uses Node built-in node:inspector without adding any counters to production JS.

import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import fs from "node:fs";
import inspector from "node:inspector";
import path from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const repoRoot = path.resolve(__dirname, "../..");
const hostPath = path.join(repoRoot, "internal/platform/web/js/host.mjs");
const workerPath = path.join(repoRoot, "internal/platform/web/js/worker.mjs");
const hostURL = pathToFileURL(hostPath).href;
const workerURL = pathToFileURL(workerPath).href;
const hostSource = fs.readFileSync(hostPath, "utf8");
const workerSource = fs.readFileSync(workerPath, "utf8");

const STATIC_IMPORT_RE = /^\s*import(?:\s+[\s\S]*?\s+from\s*|\s*)["']/m;
const STATIC_EXPORT_FROM_RE = /^\s*export(?:\s+[\s\S]*?\s+from\s*|\s*\*\s*from\s*)["']/m;

function verifyNoStaticImports(name, src) {
  assert.equal(STATIC_IMPORT_RE.test(src), false, `${name} must not have static imports`);
  assert.equal(STATIC_EXPORT_FROM_RE.test(src), false, `${name} must not have static re-exports`);
}

function testVerifyNoStaticImportsSelfCheck() {
  for (const bad of [
    `import x from "./a.mjs";`,
    `import"./a.mjs";`,
    `import'./a.mjs';`,
    `export { x } from"./a.mjs";`,
    `export*from"./a.mjs";`,
  ]) {
    assert.throws(() => verifyNoStaticImports("bad.mjs", bad), `${bad} should be rejected`);
  }
  verifyNoStaticImports("ok.mjs", `const x = await import("./a.mjs");\nexport function f() { return x; }\n`);
}

function makeFakeTarget() {
  const listeners = new Map();
  return {
    addEventListener(type, fn, opts) {
      if (!listeners.has(type)) listeners.set(type, []);
      const entry = { fn, once: Boolean(opts && opts.once), signal: opts && opts.signal };
      listeners.get(type).push(entry);
      if (entry.signal) {
        entry.signal.addEventListener("abort", () => {
          const arr = listeners.get(type) || [];
          listeners.set(type, arr.filter((x) => x !== entry));
        }, { once: true });
      }
    },
    emit(type, ev = {}) {
      const arr = [...(listeners.get(type) || [])];
      for (const entry of arr) {
        if (entry.once) {
          const cur = listeners.get(type) || [];
          listeners.set(type, cur.filter((x) => x !== entry));
        }
        entry.fn(ev);
      }
    },
    listenerCount(type) {
      return (listeners.get(type) || []).length;
    },
  };
}

function makeFakeElement(tag) {
  const attrs = new Map();
  const children = [];
  const target = makeFakeTarget();
  const captured = new Set();
  const el = {
    tagName: tag.toUpperCase(),
    style: {},
    textContent: "",
    removed: false,
    focused: false,
    children,
    throwCapture: false,
    setAttribute(k, v) { attrs.set(k, String(v)); },
    getAttribute(k) { return attrs.get(k); },
    hasAttribute(k) { return attrs.has(k); },
    removeAttribute(k) { attrs.delete(k); },
    appendChild(child) {
      if (child && typeof child === "object") child.parentNode = el;
      children.push(child);
      return child;
    },
    remove() { el.removed = true; },
    focus() { el.focused = true; },
    setPointerCapture(id) {
      if (el.throwCapture) throw new Error("capture denied");
      captured.add(id);
    },
    releasePointerCapture(id) { captured.delete(id); },
    hasCaptured(id) { return captured.has(id); },
    getBoundingClientRect() { return el._rect || { left: 0, top: 0, width: 0, height: 0 }; },
    transferControlToOffscreen() { return { __offscreen: true }; },
    addEventListener: target.addEventListener.bind(target),
    emit: target.emit.bind(target),
    listenerCount: target.listenerCount.bind(target),
  };
  return el;
}

function makePreventableEvent(extra = {}) {
  const ev = {
    defaultPrevented: false,
    preventDefault() { ev.defaultPrevented = true; },
    ...extra,
  };
  return ev;
}

function encodeResize(w, h, scale, physW, physH) {
  const buf = new ArrayBuffer(21);
  const dv = new DataView(buf);
  dv.setUint8(0, 1);
  dv.setFloat32(1, w, true);
  dv.setFloat32(5, h, true);
  dv.setFloat32(9, scale, true);
  dv.setUint32(13, physW, true);
  dv.setUint32(17, physH, true);
  return buf;
}

function encodePointer(opts = {}) {
  const buf = new ArrayBuffer(52);
  const dv = new DataView(buf);
  dv.setUint8(0, 2);
  dv.setUint8(1, opts.phase ?? 1);
  dv.setUint8(2, opts.pType ?? 0);
  dv.setUint8(3, opts.flags ?? 0);
  dv.setUint8(4, opts.button ?? 0);
  dv.setUint8(5, opts.buttons ?? 0);
  dv.setUint8(6, opts.mods ?? 0);
  dv.setUint8(7, opts.reserved ?? 0);
  dv.setInt32(8, opts.pointerID ?? 0, true);
  dv.setFloat32(12, opts.x ?? 0, true);
  dv.setFloat32(16, opts.y ?? 0, true);
  dv.setFloat32(20, opts.pressure ?? 0, true);
  dv.setFloat32(24, opts.tiltX ?? 0, true);
  dv.setFloat32(28, opts.tiltY ?? 0, true);
  dv.setFloat32(32, opts.twist ?? 0, true);
  dv.setFloat32(36, opts.contactW ?? 0, true);
  dv.setFloat32(40, opts.contactH ?? 0, true);
  dv.setFloat64(44, opts.tsMs ?? 0, true);
  return buf;
}

function encodeScroll(opts = {}) {
  const buf = new ArrayBuffer(32);
  const dv = new DataView(buf);
  dv.setUint8(0, 3);
  dv.setUint8(1, opts.phase ?? 0);
  dv.setUint8(2, opts.flags ?? 0);
  dv.setUint8(3, opts.mods ?? 0);
  dv.setFloat32(4, opts.x ?? 0, true);
  dv.setFloat32(8, opts.y ?? 0, true);
  dv.setFloat32(12, opts.dx ?? 0, true);
  dv.setFloat32(16, opts.dy ?? 0, true);
  dv.setFloat32(20, opts.magnify ?? 0, true);
  dv.setFloat64(24, opts.tsMs ?? 0, true);
  return buf;
}

function encodeFocus(focused) {
  return new Uint8Array([5, focused ? 1 : 0]).buffer;
}

function encodeValidKeyBatch64KB() {
  // 1024 x 64-byte valid MsgKey records (24 header + 40 code bytes + 0 key bytes) = 65536 B exact.
  const buf = new Uint8Array(64 * 1024);
  for (let i = 0; i < 1024; i += 1) {
    const off = i * 64;
    buf[off] = 4; // MsgKey
    buf[off + 1] = 1; // down
    buf[off + 4] = 40; // codeLen
    buf[off + 5] = 0; // keyLen
    buf.fill(0x41, off + 24, off + 64); // 'A'
  }
  return buf.buffer;
}

function writeSafeU64LE(dv, off, value) {
  dv.setUint32(off, value >>> 0, true);
  dv.setUint32(off + 4, Math.floor(value / 0x100000000), true);
}

function encodeTextPreeditPacket(sessionGen, caretU16, text, tsMs = 0) {
  const textBytes = new TextEncoder().encode(text);
  const buf = new Uint8Array(24 + textBytes.byteLength);
  const dv = new DataView(buf.buffer);
  dv.setUint8(0, 9);
  dv.setUint8(1, 0);
  dv.setUint16(2, textBytes.byteLength, true);
  dv.setUint32(4, caretU16, true);
  writeSafeU64LE(dv, 8, sessionGen);
  dv.setFloat64(16, tsMs, true);
  buf.set(textBytes, 24);
  return buf.buffer;
}

function encodeTextCommitPacket(sessionGen, originKeySeq, text, tsMs = 0) {
  const textBytes = new TextEncoder().encode(text);
  const buf = new Uint8Array(24 + textBytes.byteLength);
  const dv = new DataView(buf.buffer);
  dv.setUint8(0, 10);
  dv.setUint8(1, 0);
  dv.setUint16(2, textBytes.byteLength, true);
  dv.setUint16(4, originKeySeq, true);
  dv.setUint16(6, 0, true);
  writeSafeU64LE(dv, 8, sessionGen);
  dv.setFloat64(16, tsMs, true);
  buf.set(textBytes, 24);
  return buf.buffer;
}

function encodeAppearance(dark, reduced) {
  return new Uint8Array([7, dark ? 1 : 0, reduced ? 1 : 0]).buffer;
}

function encodeLifecycle(phase, docVisible, recoveryEpoch = 0) {
  const buf = new ArrayBuffer(8);
  const dv = new DataView(buf);
  dv.setUint8(0, 8);
  dv.setUint8(1, phase);
  dv.setUint8(2, docVisible ? 1 : 0);
  dv.setUint8(3, 0);
  dv.setUint32(4, recoveryEpoch >>> 0, true);
  return buf;
}

async function flushMicrotasks(n = 4) {
  for (let i = 0; i < n; i += 1) {
    await new Promise((resolve) => queueMicrotask(resolve));
  }
}

async function testDataURLImport() {
  const hostData = "data:text/javascript;base64," + Buffer.from(hostSource).toString("base64");
  const workerData = "data:text/javascript;base64," + Buffer.from(workerSource).toString("base64");
  const hm = await import(hostData);
  const wm = await import(workerData);
  assert.equal(typeof hm.normalizeGeometry, "function");
  assert.equal(typeof hm.createHostController, "function");
  assert.equal(typeof hm.shouldPreventKeyDefault, "function");
  assert.equal(typeof hm.shortcutLetter, "function");
  assert.equal(typeof hm.isComposingKey, "function");
  assert.equal(typeof hm.isPlainPrintableKey, "function");
  assert.equal(typeof hm.truncateUTF8Bytes, "function");
  assert.equal(typeof wm.createWorkerRuntime, "function");
  assert.equal(typeof wm.createGlyphEngine, "function");
}

function testKeyboardSharedVectors(mod) {
  const { isComposingKey, shortcutLetter, shouldPreventKeyDefault, isPlainPrintableKey, truncateUTF8Bytes } = mod;

  // Composing short-circuits even when SyncPolicyKeyCapture is active.
  for (const ev of [
    { isComposing: true, key: "a", code: "KeyA" },
    { key: "Process", code: "KeyA" },
    { key: "Dead", code: "Quote" },
    { key: "Unidentified", code: "KeyA" },
    { key: "a", code: "KeyA", keyCode: 229 },
  ]) {
    assert.equal(isComposingKey(ev), true);
    assert.equal(shouldPreventKeyDefault(ev, 0x01, false), false);
    assert.equal(shouldPreventKeyDefault(ev, 0x01, true), false);
  }

  // KeyCapture intercepts all non-composing keys; bit 0x04 is no longer part of SyncPolicy.
  assert.equal(shouldPreventKeyDefault({ key: "F5", code: "F5" }, 0x01, false), true);
  assert.equal(shouldPreventKeyDefault({ key: "F6", code: "F6" }, 0x01, true), true);
  assert.equal(shouldPreventKeyDefault({ key: "a", code: "KeyA" }, 0, false, true, false), false);
  assert.equal(shouldPreventKeyDefault({ key: "a", code: "KeyA" }, 0, false, true, true), false);

  // Active TextBridge mode: clipboard/navigation/edit keys prevented; DevTools (incl. macOS Cmd+Option+I/J/C) allowed.
  assert.equal(shouldPreventKeyDefault({ key: "F6", code: "F6" }, 0, false, true, false), false);
  assert.equal(shouldPreventKeyDefault({ key: "I", code: "KeyI", metaKey: true, altKey: true }, 0, true, true, false), false);
  assert.equal(shouldPreventKeyDefault({ key: "J", code: "KeyJ", metaKey: true, altKey: true }, 0, true, true, false), false);
  assert.equal(shouldPreventKeyDefault({ key: "C", code: "KeyC", metaKey: true, altKey: true }, 0, true, true, false), false);
  for (const nav of ["Tab", "ArrowLeft", "ArrowRight", "ArrowUp", "ArrowDown", "Left", "Right", "Up", "Down", "Home", "End", "PageUp", "PageDown", "Backspace", "Delete", "Del", "Insert", "Enter"]) {
    assert.equal(shouldPreventKeyDefault({ key: nav, code: nav }, 0, false, true, false), true, nav);
  }
  assert.equal(shouldPreventKeyDefault({ key: "Enter", code: "NumpadEnter" }, 0, false, true, false), true);
  assert.equal(shouldPreventKeyDefault({ key: "c", code: "KeyC", ctrlKey: true }, 0, false, true, false), true);
  assert.equal(shouldPreventKeyDefault({ key: "V", code: "KeyV", metaKey: true, shiftKey: true }, 0, true, true, false), true);
  assert.equal(shouldPreventKeyDefault({ key: " ", code: "Space" }, 0, false, true, false), false);
  assert.equal(shouldPreventKeyDefault({ key: "ß", code: "KeyS", altKey: true }, 0, true, true, false), false);
  assert.equal(shouldPreventKeyDefault({ key: "s", code: "KeyS", altKey: true }, 0, false, true, false), true);

  // isPlainPrintableKey vectors (mirroring keys.go keyText + textInputCandidate).
  assert.equal(isPlainPrintableKey({ key: "a" }, false), true);
  assert.equal(isPlainPrintableKey({ key: "Spacebar" }, false), true);
  assert.equal(isPlainPrintableKey({ key: "你" }, false), true);
  assert.equal(isPlainPrintableKey({ key: "😀" }, false), true);
  assert.equal(isPlainPrintableKey({ key: "ß", altKey: true }, true), true);
  assert.equal(isPlainPrintableKey({ key: "ß", altKey: true }, false), false);
  assert.equal(isPlainPrintableKey({ key: "@", ctrlKey: true, altKey: true, getModifierState: (k) => k === "AltGraph" }, false), true);
  assert.equal(isPlainPrintableKey({ key: "a", ctrlKey: true }, false), false);
  assert.equal(isPlainPrintableKey({ key: "a", metaKey: true }, true), false);
  assert.equal(isPlainPrintableKey({ key: "" }, false), false);
  assert.equal(isPlainPrintableKey({ key: "Enter" }, false), false);
  assert.equal(isPlainPrintableKey({ key: "\x7f" }, false), false);
  assert.equal(isPlainPrintableKey({ key: "\u0080" }, false), false);
  assert.equal(isPlainPrintableKey({ key: "\ud83d" }, false), false);
  assert.equal(isPlainPrintableKey({ key: "ab" }, false), false);

  // truncateUTF8Bytes preserves whole UTF-8 code points including 4-byte emoji.
  assert.equal(truncateUTF8Bytes("", 10), "");
  assert.equal(truncateUTF8Bytes("abc", 10), "abc");
  assert.equal(truncateUTF8Bytes("ééé", 5), "éé");
  assert.equal(truncateUTF8Bytes("你你", 5), "你");
  assert.equal(truncateUTF8Bytes("a😀b", 4), "a");
  assert.equal(truncateUTF8Bytes("a😀b", 5), "a😀");
  assert.equal(truncateUTF8Bytes("😀".repeat(20000), 61440).length, 15360 * 2);

  // Dvorak unshifted Mod+; on physical KeyZ must NOT map to "z" or trigger Mod+Z preventDefault.
  const dvorakSemi = { key: ";", code: "KeyZ", ctrlKey: true, metaKey: false, altKey: false, shiftKey: false };
  assert.equal(shortcutLetter(dvorakSemi, false), "");
  assert.equal(shouldPreventKeyDefault(dvorakSemi, 0, false), false);

  // Shifted punctuation and non-Latin fall back to ev.code KeyA..KeyZ.
  assert.equal(shortcutLetter({ key: "я", code: "KeyZ", ctrlKey: true }, false), "z");
  assert.equal(shouldPreventKeyDefault({ key: "я", code: "KeyZ", ctrlKey: true }, 0, false), true);
  assert.equal(shortcutLetter({ key: "ß", code: "KeyS", altKey: true }, true), "s");
  assert.equal(shortcutLetter({ key: "A", code: "KeyA", shiftKey: true }, false), "a");
  assert.equal(shortcutLetter({ key: "Spacebar", code: "Space" }, false), "");

  // Browser keep vs app prevent vectors (both isMac=false and isMac=true).
  assert.equal(shouldPreventKeyDefault({ key: "F6", code: "F6" }, 0, false), false);
  assert.equal(shouldPreventKeyDefault({ key: "F1", code: "F1" }, 0, false), false);
  assert.equal(shouldPreventKeyDefault({ key: "F3", code: "F3" }, 0, false), false);
  assert.equal(shouldPreventKeyDefault({ key: "F7", code: "F7" }, 0, false), false);
  assert.equal(shouldPreventKeyDefault({ key: "v", code: "KeyV", ctrlKey: true }, 0, false), false);
  assert.equal(shouldPreventKeyDefault({ key: "V", code: "KeyV", ctrlKey: true, shiftKey: true }, 0, false), true);
  assert.equal(shouldPreventKeyDefault({ key: "V", code: "KeyV", metaKey: true, shiftKey: true }, 0, true), true);
  assert.equal(shouldPreventKeyDefault({ key: "V", code: "KeyV", metaKey: true, altKey: true, shiftKey: true }, 0, true), true);
  assert.equal(shouldPreventKeyDefault({ key: "v", code: "KeyV", metaKey: true }, 0, true, true, false, true), false);
  assert.equal(shouldPreventKeyDefault({ key: "v", code: "KeyV", metaKey: true }, 0, true, true, false, false), true);
  assert.equal(shouldPreventKeyDefault({ key: "Z", code: "KeyZ", ctrlKey: true, shiftKey: true }, 0, false), true);
  assert.equal(shouldPreventKeyDefault({ key: "Z", code: "KeyZ", metaKey: true, shiftKey: true }, 0, true), true);
  assert.equal(shouldPreventKeyDefault({ key: "I", code: "KeyI", ctrlKey: true, shiftKey: true }, 0, false), false);
  assert.equal(shouldPreventKeyDefault({ key: "I", code: "KeyI", metaKey: true, altKey: true }, 0, true), false);
  assert.equal(shouldPreventKeyDefault({ key: "+", code: "Equal", ctrlKey: true }, 0, false), false);
  assert.equal(shouldPreventKeyDefault({ key: " ", code: "Space" }, 0, false), true);
  assert.equal(shouldPreventKeyDefault({ key: "ArrowLeft", code: "ArrowLeft", altKey: true }, 0, false), true);
  assert.equal(shouldPreventKeyDefault({ key: "[", code: "BracketLeft", metaKey: true }, 0, true), true);
  assert.equal(shouldPreventKeyDefault({ key: "s", code: "KeyS", metaKey: true }, 0, true), true);
  assert.equal(shouldPreventKeyDefault({ key: "q", code: "KeyQ" }, 0, false), false);

  // AltGraph strips Ctrl+Alt so AltGr+Q ("@") never misfires as Ctrl+Q or Alt+Q.
  const altGrEv = {
    key: "@",
    code: "KeyQ",
    ctrlKey: true,
    altKey: true,
    shiftKey: false,
    metaKey: false,
    getModifierState: (k) => k === "AltGraph",
  };
  assert.equal(shortcutLetter(altGrEv, false), "q");
  assert.equal(shouldPreventKeyDefault(altGrEv, 0, false), false);
  assert.equal(shouldPreventKeyDefault({ ...altGrEv, key: "s", code: "KeyS" }, 0, false), false);
}

async function testHostModule(mod) {
  const { normalizeGeometry, createHostController } = mod;

  // normalizeGeometry edge cases
  assert.equal(normalizeGeometry(NaN, 100, 1), null);
  assert.equal(normalizeGeometry(100, 0, 1), null);
  assert.equal(normalizeGeometry(-5, 100, 1), null);
  assert.deepEqual(normalizeGeometry(0.25, 20000, -1), {
    width: Math.fround(1),
    height: Math.fround(16384),
    scale: Math.fround(1),
    physWidth: 1,
    physHeight: 16384,
  });
  assert.deepEqual(normalizeGeometry(300, 200, 32), {
    width: Math.fround(300),
    height: Math.fround(200),
    scale: Math.fround(16),
    physWidth: 4800,
    physHeight: 3200,
  });

  const winTarget = makeFakeTarget();
  const docTarget = makeFakeTarget();
  const mqlMap = new Map();
  const getMql = (q) => {
    if (!mqlMap.has(q)) {
      const t = makeFakeTarget();
      t.matches = q.includes("dark");
      mqlMap.set(q, t);
    }
    return mqlMap.get(q);
  };
  const win = {
    innerWidth: 0,
    innerHeight: 0,
    devicePixelRatio: 1,
    matchMedia: getMql,
    addEventListener: winTarget.addEventListener.bind(winTarget),
  };
  const body = makeFakeElement("body");
  let createdCanvas = null;
  let docFocused = true;
  const doc = {
    body,
    title: "",
    activeElement: null,
    visibilityState: "visible",
    hasFocus: () => docFocused,
    addEventListener: docTarget.addEventListener.bind(docTarget),
    createElement(tag) {
      const el = makeFakeElement(tag);
      if (tag === "canvas") createdCanvas = el;
      return el;
    },
  };

  let resizeCB = null;
  let observerDisconnected = false;
  const posted = [];
  let terminatedCount = 0;
  let workerRef = null;
  const termEvents = [];

  const ctrl = createHostController({
    win,
    doc,
    container: body,
    isMac: false,
    onTerminated: (ev) => termEvents.push(ev),
    createResizeObserver: (cb) => {
      resizeCB = cb;
      return {
        observe() {},
        disconnect() { observerDisconnected = true; },
      };
    },
    createWorker: () => {
      workerRef = {
        onmessage: null,
        onerror: null,
        postMessage(data) { posted.push(data); },
        terminate() { terminatedCount += 1; },
      };
      return workerRef;
    },
  });

  ctrl.start();
  assert.ok(createdCanvas);
  assert.equal(createdCanvas.style.visibility, "hidden");
  assert.equal(createdCanvas.style.pointerEvents, "none");
  assert.equal(createdCanvas.style.touchAction, "none");
  assert.equal(createdCanvas.style.userSelect, "none");
  assert.equal(posted[0].type, "init");
  assert.deepEqual(
    { width: posted[0].state.width, height: posted[0].state.height, scale: posted[0].state.scale },
    { width: 1, height: 1, scale: 1 },
  );

  // Subsequent null resize is ignored.
  createdCanvas._rect = { left: 0, top: 0, width: 0, height: 0 };
  resizeCB();
  assert.equal(posted.length, 1);

  // Valid resize sends MsgResize; identical resize is suppressed.
  createdCanvas._rect = { left: 10, top: 20, width: 640, height: 480 };
  resizeCB();
  resizeCB();
  assert.equal(posted.length, 2);
  assert.equal(new Uint8Array(posted[1])[0], 1);

  // watchDPR pure DPR change triggers handleResize and rebinds to new dppx.
  win.devicePixelRatio = 2;
  getMql("(resolution: 1dppx)").emit("change");
  assert.equal(posted.length, 3);
  const dprDV = new DataView(posted[2]);
  assert.equal(dprDV.getFloat32(9, true), 2);
  assert.equal(dprDV.getUint32(13, true), 1280);
  assert.ok(getMql("(resolution: 2dppx)").listenerCount("change") === 1);

  // Focus, blur, visibility, appearance, pagehide(persisted/unload), pageshow(persisted).
  const markEvents = posted.length;
  winTarget.emit("focus");
  docFocused = false;
  winTarget.emit("blur");
  doc.visibilityState = "hidden";
  docTarget.emit("visibilitychange");
  getMql("(prefers-color-scheme: dark)").matches = false;
  getMql("(prefers-color-scheme: dark)").emit("change");
  getMql("(prefers-reduced-motion: reduce)").matches = true;
  getMql("(prefers-reduced-motion: reduce)").emit("change");
  winTarget.emit("pagehide", { persisted: true });
  doc.visibilityState = "visible";
  docFocused = true;
  winTarget.emit("pageshow", { persisted: true });

  const decoded = posted.slice(markEvents).map((buf) => Array.from(new Uint8Array(buf)));
  assert.deepEqual(decoded, [
    [5, 0],                // focus false (initial focus=true deduplicated)
    [6, 0],                // visibility false
    [11, 0, 0, 0, 128, 63], // system prefs dark=false reduced=false scale=1.0
    [11, 2, 0, 0, 128, 63], // system prefs dark=false reduced=true scale=1.0
    [8, 1, 0, 0, 0, 0, 0, 0], // pagehide persisted=true -> suspend (epoch 0)
    [8, 2, 1, 0, 1, 0, 0, 0], // pageshow persisted=true -> resume visible=true (epoch 1)
    [5, 1],                // pageshow focusedNow changed false -> true
  ]);

  // Worker -> Main commands including monotonic setSyncPolicy (0x01 mask only).
  workerRef.onmessage({ data: { type: "setTitle", title: "Hello" } });
  workerRef.onmessage({ data: { type: "setCursor", cursor: "grab" } });
  workerRef.onmessage({ data: { type: "setVisible", visible: true } });
  workerRef.onmessage({ data: { type: "setSyncPolicy", bits: 0x05, gen: 2 } });
  workerRef.onmessage({ data: { type: "setSyncPolicy", bits: 0x00, gen: 1 } }); // stale ignored
  assert.equal(ctrl.getState().appliedPolicyGen, 2);
  assert.equal(ctrl.getState().syncPolicyBits, 0x01);
  workerRef.onmessage({ data: { type: "setSyncPolicy", bits: 0x01, gen: 3 } });
  // Blur and setVisible(false) must NEVER clear sticky syncPolicyBits (A1).
  docFocused = false;
  winTarget.emit("blur");
  workerRef.onmessage({ data: { type: "setVisible", visible: false } });
  assert.equal(ctrl.getState().syncPolicyBits, 0x01);
  // applyVisible(true) resamples doc.hasFocus() and restores windowFocused.
  docFocused = true;
  const beforeVisFocus = posted.length;
  workerRef.onmessage({ data: { type: "setVisible", visible: true } });
  assert.equal(ctrl.getState().windowFocused, true);
  assert.deepEqual(Array.from(new Uint8Array(posted[beforeVisFocus])), [5, 1]);
  workerRef.onmessage({ data: { type: "focus" } });
  // FocusArbiter: focusout to external element drops windowFocused; focusin onto canvas restores it.
  docFocused = true;
  const externalInput = makeFakeElement("input");
  const beforeExtOut = posted.length;
  docTarget.emit("focusout", { target: createdCanvas, relatedTarget: externalInput });
  assert.equal(ctrl.getState().windowFocused, false);
  assert.deepEqual(Array.from(new Uint8Array(posted[beforeExtOut])), [5, 0]);
  const beforeCanvasFocus = posted.length;
  docTarget.emit("focusin", { target: createdCanvas });
  assert.equal(ctrl.getState().windowFocused, true);
  assert.deepEqual(Array.from(new Uint8Array(posted[beforeCanvasFocus])), [5, 1]);
  docTarget.emit("focusin", {}); // exercises ev?.target === undefined fallback
  assert.equal(ctrl.getState().windowFocused, true);
  docTarget.emit("focusout", { target: createdCanvas, relatedTarget: null });
  assert.equal(ctrl.getState().windowFocused, true);

  assert.equal(doc.title, "Hello");
  assert.equal(createdCanvas.style.cursor, "grab");
  assert.equal(createdCanvas.focused, true);

  // Sync handleResize runs BEFORE coordinate input packet.
  const beforeResizeInput = posted.length;
  createdCanvas._rect = { left: 10, top: 20, width: 700, height: 480 };
  createdCanvas.emit("pointermove", { pointerId: 1, pointerType: "mouse", clientX: 50, clientY: 60, buttons: 0, timeStamp: 100 });
  assert.equal(new Uint8Array(posted[beforeResizeInput])[0], 1); // MsgResize first
  assert.equal(new Uint8Array(posted[beforeResizeInput + 1])[0], 2); // MsgPointer second

  // Normal capture + geometry change before lostpointercapture: Resize -> Cancel -> Leave.
  createdCanvas.emit("pointerdown", { pointerId: 10, pointerType: "mouse", button: 0, buttons: 1, clientX: 20, clientY: 30, timeStamp: 105 });
  assert.equal(createdCanvas.hasCaptured(10), true);
  const selEv = makePreventableEvent();
  docTarget.emit("selectstart", selEv);
  assert.equal(selEv.defaultPrevented, true);
  createdCanvas.emit("pointermove", { pointerId: 10, pointerType: "mouse", buttons: 1, clientX: 900, clientY: 30, timeStamp: 106 });
  createdCanvas._rect = { left: 10, top: 20, width: 720, height: 480 };
  const beforeLost = posted.length;
  createdCanvas.emit("lostpointercapture", { pointerId: 10, timeStamp: 107 });
  assert.equal(new Uint8Array(posted[beforeLost])[0], 1); // MsgResize first
  assert.equal(new Uint8Array(posted[beforeLost + 1])[0], 2);
  assert.equal(new Uint8Array(posted[beforeLost + 1])[1], 5); // Cancel
  assert.equal(new Uint8Array(posted[beforeLost + 2])[1], 4); // Leave
  createdCanvas._rect = { left: 10, top: 20, width: 700, height: 480 };

  // Pen eraser DOM folding (button=5, buttons=32 -> Primary + PTR_FLAG_ERASER) and mouse pressure/contact zeroing.
  const beforeMouse = posted.length;
  createdCanvas.emit("pointermove", { pointerId: 1, pointerType: "mouse", button: -1, buttons: 0, clientX: 20, clientY: 30, pressure: 0.5, width: 12, height: 14, timeStamp: 108 });
  assert.equal(new Uint8Array(posted[beforeMouse])[0], 1); // MsgResize after restoring rect width=700
  const mDV = new DataView(posted[beforeMouse + 1]);
  assert.equal(mDV.getFloat32(20, true), 0); // mouse pressure zeroed
  assert.equal(mDV.getFloat32(36, true), 0); // mouse contactW zeroed
  assert.equal(mDV.getFloat32(40, true), 0); // mouse contactH zeroed

  const beforeEraser = posted.length;
  createdCanvas.emit("pointerdown", { pointerId: 30, pointerType: "pen", button: 5, buttons: 32, clientX: 30, clientY: 40, pressure: 0.6, timeStamp: 108.1 });
  createdCanvas.emit("pointermove", { pointerId: 30, pointerType: "pen", button: -1, buttons: 32, clientX: 35, clientY: 45, pressure: 0.7, timeStamp: 108.2 });
  createdCanvas.emit("pointerup", { pointerId: 30, pointerType: "pen", button: 5, buttons: 0, clientX: 35, clientY: 45, pressure: 0, timeStamp: 108.3 });
  const eDownDV = new DataView(posted[beforeEraser]);
  const eMoveDV = new DataView(posted[beforeEraser + 1]);
  const eUpDV = new DataView(posted[beforeEraser + 2]);
  assert.deepEqual([eDownDV.getUint8(3), eDownDV.getUint8(4), eDownDV.getUint8(5)], [0x02, 1, 1]);
  assert.deepEqual([eMoveDV.getUint8(3), eMoveDV.getUint8(4), eMoveDV.getUint8(5)], [0x02, 0, 1]);
  assert.deepEqual([eUpDV.getUint8(3), eUpDV.getUint8(4), eUpDV.getUint8(5)], [0x02, 1, 0]);

  // Fallback capture when setPointerCapture throws, multi-button up keeps fallback, move(buttons=0) cleans + leaves.
  createdCanvas.throwCapture = true;
  createdCanvas.emit("pointerdown", { pointerId: 20, pointerType: "mouse", button: 0, buttons: 1, clientX: 30, clientY: 40, timeStamp: 110 });
  assert.equal(ctrl.getState().fallbackCount, 1);
  // Window fallback receives non-canvas move and non-final up (buttons still 1).
  winTarget.emit("pointermove", { pointerId: 20, pointerType: "mouse", buttons: 3, clientX: 80, clientY: 90, target: body, timeStamp: 111 });
  winTarget.emit("pointerup", { pointerId: 20, pointerType: "mouse", button: 2, buttons: 1, clientX: 80, clientY: 90, target: body, timeStamp: 112 });
  assert.equal(ctrl.getState().fallbackCount, 1);
  // Move outside with buttons=0 clears fallback and emits Leave.
  const beforeClean = posted.length;
  winTarget.emit("pointermove", { pointerId: 20, pointerType: "mouse", buttons: 0, clientX: 900, clientY: 90, target: body, timeStamp: 113 });
  assert.equal(ctrl.getState().fallbackCount, 0);
  assert.equal(new Uint8Array(posted[beforeClean])[1], 1); // Move
  assert.equal(new Uint8Array(posted[beforeClean + 1])[1], 4); // Leave
  createdCanvas.throwCapture = false;

  // Final pointerup outside canvas releases capture and emits Leave.
  createdCanvas.emit("pointerdown", { pointerId: 21, pointerType: "mouse", button: 0, buttons: 1, clientX: 30, clientY: 40, timeStamp: 114 });
  const beforeFinalUp = posted.length;
  createdCanvas.emit("pointerup", { pointerId: 21, pointerType: "mouse", button: 0, buttons: 0, clientX: 900, clientY: 40, timeStamp: 115 });
  assert.equal(new Uint8Array(posted[beforeFinalUp])[1], 3); // Up
  assert.equal(new Uint8Array(posted[beforeFinalUp + 1])[1], 4); // Leave

  // mousedown/auxclick prevent middle & side buttons; contextmenu prevented on canvas.
  for (const btn of [1, 3, 4]) {
    const md = makePreventableEvent({ button: btn });
    const ax = makePreventableEvent({ button: btn });
    createdCanvas.emit("mousedown", md);
    createdCanvas.emit("auxclick", ax);
    assert.equal(md.defaultPrevented, true);
    assert.equal(ax.defaultPrevented, true);
  }
  const cm = makePreventableEvent();
  createdCanvas.emit("contextmenu", cm);
  assert.equal(cm.defaultPrevented, true);

  // Wheel 2A: pinch (ctrlKey without physical Control) vs physical Ctrl+wheel vs ordinary wheel.
  const pinchEv = makePreventableEvent({ deltaMode: 0, deltaX: 0, deltaY: -100, ctrlKey: true, clientX: 50, clientY: 60, timeStamp: 200 });
  const beforePinch = posted.length;
  createdCanvas.emit("wheel", pinchEv);
  assert.equal(pinchEv.defaultPrevented, true);
  const pinchDV = new DataView(posted[beforePinch]);
  assert.equal(pinchDV.getUint8(0), 3);
  assert.equal(pinchDV.getUint8(1), 0); // ScrollNoPhase (C1)
  assert.equal(pinchDV.getUint8(2), 0x03); // precise + pinch
  assert.equal(pinchDV.getUint8(3), 0); // ModCtrl stripped

  // Physical Control down -> wheel sends ordinary Scroll with ModCtrl and precise=false.
  const ctrlDown = makePreventableEvent({ key: "Control", code: "ControlLeft", ctrlKey: true, timeStamp: 205 });
  winTarget.emit("keydown", ctrlDown);
  const beforeCtrlWheel = posted.length;
  const ctrlWheelEv = makePreventableEvent({ deltaMode: 1, deltaX: 0, deltaY: 1, ctrlKey: true, clientX: 50, clientY: 60, timeStamp: 210 });
  createdCanvas.emit("wheel", ctrlWheelEv);
  const cwDV = new DataView(posted[beforeCtrlWheel]);
  assert.equal(cwDV.getUint8(2), 0); // precise=false, pinch=false
  assert.equal(cwDV.getUint8(3), 0x02); // ModCtrl preserved
  assert.equal(cwDV.getFloat32(16, true), 40); // 1 line * 40 px

  // Page-mode wheel uses axis-specific width/height and heals stale physicalCtrlKeys on !ctrlKey.
  const beforePageWheel = posted.length;
  createdCanvas.emit("wheel", makePreventableEvent({ deltaMode: 2, deltaX: 1, deltaY: 1, ctrlKey: false, clientX: 50, clientY: 60, timeStamp: 211 }));
  const pwDV = new DataView(posted[beforePageWheel]);
  assert.equal(pwDV.getFloat32(12, true), 700);
  assert.equal(pwDV.getFloat32(16, true), 480);

  // AltGr+wheel must NOT be misclassified as trackpad pinch.
  const beforeAltGrWheel = posted.length;
  createdCanvas.emit("wheel", makePreventableEvent({
    deltaMode: 0, deltaX: 0, deltaY: -100, ctrlKey: true, altKey: true,
    getModifierState: (k) => k === "AltGraph", clientX: 50, clientY: 60, timeStamp: 212,
  }));
  const agwDV = new DataView(posted[beforeAltGrWheel]);
  assert.equal(agwDV.getUint8(2), 0); // ordinary Scroll, NOT pinch
  assert.equal(agwDV.getUint8(3), 0); // AltGr stripped

  winTarget.emit("keyup", makePreventableEvent({ key: "Control", code: "ControlLeft", ctrlKey: false, timeStamp: 215 }));

  // Keyboard gating: hidden doc, unfocused doc, and external <button> must not be intercepted.
  const externalBtn = makeFakeElement("button");
  const btnEv = makePreventableEvent({ key: " ", code: "Space", target: externalBtn, timeStamp: 216 });
  winTarget.emit("keydown", btnEv);
  assert.equal(btnEv.defaultPrevented, false);

  doc.visibilityState = "hidden";
  const hiddenEv = makePreventableEvent({ key: " ", code: "Space", timeStamp: 217 });
  winTarget.emit("keydown", hiddenEv);
  assert.equal(hiddenEv.defaultPrevented, false);
  doc.visibilityState = "visible";

  docFocused = false;
  const unfocusEv = makePreventableEvent({ key: " ", code: "Space", timeStamp: 218 });
  winTarget.emit("keydown", unfocusEv);
  assert.equal(unfocusEv.defaultPrevented, false);
  docFocused = true;

  // pageshow(persisted=true) without prior blur must unconditionally emit MsgFocus(false) when unfocused.
  winTarget.emit("pagehide", { persisted: true });
  winTarget.emit("focus"); // windowFocused=true before second suspend without blur
  docFocused = false;
  const beforeBfUnfocused = posted.length;
  winTarget.emit("pagehide", { persisted: true });
  winTarget.emit("pageshow", { persisted: true });
  assert.deepEqual(
    posted.slice(beforeBfUnfocused).map((b) => Array.from(new Uint8Array(b))),
    [[8, 1, 0, 0, 1, 0, 0, 0], [8, 2, 1, 0, 2, 0, 0, 0], [5, 0]],
  );
  docFocused = true;
  winTarget.emit("focus");

  // Key > 64 UTF-8 bytes dropped without truncation.
  const beforeBigKey = posted.length;
  winTarget.emit("keydown", makePreventableEvent({ key: "a".repeat(65), code: "KeyA", timeStamp: 220 }));
  assert.equal(posted.length, beforeBigKey);

  // Safari gesturestart/change/end: orphan change/end ignored, scale<=0 ignored, Begin/End sent, 80ms wheel dedup.
  const beforeGesture = posted.length;
  createdCanvas.emit("gesturechange", makePreventableEvent({ scale: 1.5, timeStamp: 300 }));
  createdCanvas.emit("gestureend", makePreventableEvent({ scale: 1.5, timeStamp: 301 }));
  assert.equal(posted.length, beforeGesture); // orphans dropped
  createdCanvas.emit("gesturestart", makePreventableEvent({ scale: 1.0, clientX: 20, clientY: 30, timeStamp: 310 }));
  createdCanvas.emit("gesturechange", makePreventableEvent({ scale: 0, clientX: 20, clientY: 30, timeStamp: 311 }));
  createdCanvas.emit("gesturechange", makePreventableEvent({ scale: 1.25, clientX: 20, clientY: 30, timeStamp: 312 }));
  createdCanvas.emit("gestureend", makePreventableEvent({ scale: 1.25, clientX: 20, clientY: 30, timeStamp: 320 }));
  assert.equal(posted.length - beforeGesture, 3);
  assert.equal(new Uint8Array(posted[beforeGesture])[1], 1); // Begin
  assert.equal(new Uint8Array(posted[beforeGesture + 1])[1], 2); // Update
  assert.equal(new Uint8Array(posted[beforeGesture + 2])[1], 3); // End
  // Wheel with ctrlKey within 80ms after gestureend is deduplicated.
  const beforeDedup = posted.length;
  createdCanvas.emit("wheel", makePreventableEvent({ deltaY: -50, ctrlKey: true, timeStamp: 350 }));
  assert.equal(posted.length, beforeDedup);

  // Non-persisted pagehide emits LIFECYCLE_UNLOAD, tears down ARIA sentinel, and blocks focus commands.
  const beforeUnload = posted.length;
  winTarget.emit("pagehide", { persisted: false });
  assert.deepEqual(Array.from(new Uint8Array(posted[beforeUnload])), [8, 3, 0, 0, 2, 0, 0, 0]);
  createdCanvas.focused = false;
  workerRef.onmessage({ data: { type: "focus" } });
  assert.equal(createdCanvas.focused, false);

  // showFatal mounts accessible [role="alert"] DOM, aborts listeners, removes canvas, and stays sticky.
  workerRef.onmessage({ data: { type: "showFatal", title: "Fatal", message: "<raw>" } });
  workerRef.onmessage({ data: { type: "showFatal", title: "Dup", message: "Ignored" } });
  workerRef.onmessage({ data: { type: "setTitle", title: "ShouldIgnore" } });
  workerRef.onmessage({ data: { type: "setVisible", visible: true } });
  assert.equal(doc.title, "Hello");
  assert.equal(createdCanvas.removed, true);
  assert.equal(observerDisconnected, true);
  assert.equal(ctrl.getState().syncPolicyBits, 0);
  assert.equal(body.children.filter((el) => el.removed).length, 2);
  const aliveChildren = body.children.filter((el) => !el.removed);
  assert.equal(aliveChildren.length, 1);
  const alertNode = aliveChildren[0];
  assert.equal(alertNode.getAttribute("role"), "alert");
  assert.equal(alertNode.getAttribute("aria-live"), "assertive");
  assert.equal(alertNode.getAttribute("tabindex"), "-1");
  assert.equal(alertNode.children[1].textContent, "<raw>");

  const savedOnMsg = workerRef.onmessage;
  savedOnMsg({ data: { type: "terminated", code: 0, error: "" } });
  assert.equal(workerRef.onmessage, null);
  assert.equal(workerRef.onerror, null);
  savedOnMsg({ data: { type: "terminated", code: 1, error: "dup" } });
  assert.equal(terminatedCount, 1);
  assert.equal(termEvents.length, 1);
  assert.equal(termEvents[0].fatalShown, true);
  assert.equal(ctrl.getState().finalized, true);
  assert.equal(ctrl.getState().hasErrorNode, true);

  // Verify innerWidth/innerHeight fallback branch when canvas rect is empty.
  const win2 = { innerWidth: 400, innerHeight: 300, devicePixelRatio: 1, matchMedia: () => null, addEventListener() {} };
  const posted2 = [];
  const ctrl2 = createHostController({
    win: win2,
    doc: { body: makeFakeElement("body"), visibilityState: "visible", hasFocus: () => false, createElement: makeFakeElement },
    createResizeObserver: null,
    createWorker: () => ({ onmessage: null, onerror: null, postMessage(d) { posted2.push(d); }, terminate() {} }),
  });
  ctrl2.start();
  assert.equal(posted2[0].state.width, 400);
  assert.equal(posted2[0].state.height, 300);
  ctrl2.finalize(0, "");
}

async function testWorkerModule(mod) {
  const { createWorkerRuntime } = mod;
  const posted = [];
  let rafSeq = 0;
  const rafCbs = new Map();
  const canceledRafs = [];
  const clearedTimeouts = [];
  const received = [];

  const rt = createWorkerRuntime({
    post: (msg) => posted.push(msg),
    requestRAF: (cb) => {
      rafSeq += 1;
      rafCbs.set(rafSeq, cb);
      return rafSeq;
    },
    cancelRAF: (id) => {
      canceledRafs.push(id);
      rafCbs.delete(id);
    },
    clearTimeout: (id) => clearedTimeouts.push(id),
    globalObj: {},
  });

  // Invalid sizes dropped; malformed Resize/Pointer/Scroll do NOT overwrite valid tail.
  rt.enqueueMessage(new ArrayBuffer(0));
  rt.enqueueMessage(new ArrayBuffer(65 * 1024));
  rt.enqueueMessage(encodePointer({ phase: 2, pType: 0, button: 1, buttons: 1, x: 1, y: 2, tsMs: 10 }));
  rt.enqueueMessage(encodeResize(800, 600, 1, 800, 600));
  rt.enqueueMessage(encodeResize(NaN, 600, 1, 800, 600)); // rejected
  rt.enqueueMessage(encodeResize(900, 600, 1, 900, 600)); // coalesced in place
  rt.enqueueMessage(encodePointer({ phase: 3, pType: 0, button: 1, buttons: 0, x: 3, y: 4, tsMs: 12 }));
  rt.enqueueMessage(encodeAppearance(true, false));
  rt.enqueueMessage(new Uint8Array([7, 2, 0]).buffer); // rejected

  // Attach callbacks and drain: Appearance snapshot first, then Down -> Resize(900) -> Up in single order!
  rt.host.attach((u8) => received.push(new Uint8Array(u8)), () => {});
  rt.enqueueMessage(encodeFocus(true));
  await flushMicrotasks();
  assert.equal(received[0][0], 7); // pendingAppearance
  assert.equal(received[1][0], 2); // Down
  assert.equal(received[1][1], 2);
  assert.equal(received[2][0], 1); // Resize(900) preserved between Down and Up
  assert.equal(new DataView(received[2].buffer).getFloat32(1, true), 900);
  assert.equal(received[3][0], 2); // Up
  assert.equal(received[3][1], 3);
  assert.equal(received[4][0], 5); // Focus

  // Continuous PointerMove coalesces preserving earliest valid tsMs, works on subarray view;
  // malformed PointerMove does not overwrite valid tail; buttons change does not coalesce.
  const moveRecv = [];
  rt.host.attach((u8) => moveRecv.push(new Uint8Array(u8)), () => {});
  const padded = new Uint8Array(64);
  padded.set(new Uint8Array(encodePointer({ phase: 1, x: 10, y: 20, tsMs: 100 })), 4);
  rt.enqueueMessage(padded.subarray(4, 56));
  rt.enqueueMessage(encodePointer({ phase: 1, x: 10, y: 20, pressure: 2.0, tsMs: 999 })); // invalid dropped
  rt.enqueueMessage(encodePointer({ phase: 1, x: 30, y: 40, tsMs: 150 })); // coalesced, keeps ts=100
  rt.enqueueMessage(encodePointer({ phase: 1, buttons: 1, x: 31, y: 41, tsMs: 160 })); // buttons differ -> no coalesce
  await flushMicrotasks();
  assert.equal(moveRecv.length, 2);
  const m0dv = new DataView(moveRecv[0].buffer);
  assert.equal(m0dv.getFloat32(12, true), 30);
  assert.equal(m0dv.getFloat64(44, true), 100);
  assert.equal(moveRecv[1][5], 1);

  // Ordinary ScrollNoPhase never coalesces (+40 / -40 stay separate);
  // invalid Scroll packet rejected; phaseless Pinch combines multiplicatively and cancels at 0.
  const scrollRecv = [];
  rt.host.attach((u8) => scrollRecv.push(new Uint8Array(u8)), () => {});
  rt.enqueueMessage(encodeScroll({ phase: 0, flags: 0, dy: 40, tsMs: 10 }));
  rt.enqueueMessage(encodeScroll({ phase: 0, flags: 0, dy: -40, tsMs: 11 }));
  rt.enqueueMessage(encodeScroll({ phase: 0, flags: 0x03, magnify: 0.25, x: 5, y: 6, tsMs: 20 }));
  rt.enqueueMessage(encodeScroll({ phase: 0, flags: 0x03, magnify: 20, x: 5, y: 6, tsMs: 21 })); // invalid dropped
  rt.enqueueMessage(encodeScroll({ phase: 0, flags: 0x03, magnify: 0.2, x: 5, y: 6, tsMs: 22 })); // combines to 0.5
  rt.enqueueMessage(encodeScroll({ phase: 0, flags: 0x03, magnify: 0.1, x: 7, y: 8, tsMs: 30 })); // different x,y
  rt.enqueueMessage(encodeScroll({ phase: 0, flags: 0x03, magnify: 1.0, x: 1, y: 1, tsMs: 40 }));
  rt.enqueueMessage(encodeScroll({ phase: 0, flags: 0x03, magnify: -0.5, x: 1, y: 1, tsMs: 41 })); // cancels out exactly (2 * 0.5 - 1 === 0)
  await flushMicrotasks();
  assert.equal(scrollRecv.length, 4);
  assert.equal(new DataView(scrollRecv[0].buffer).getFloat32(16, true), 40);
  assert.equal(new DataView(scrollRecv[1].buffer).getFloat32(16, true), -40);
  const p2dv = new DataView(scrollRecv[2].buffer);
  assert.ok(Math.abs(p2dv.getFloat32(20, true) - 0.5) < 1e-6);
  assert.equal(p2dv.getFloat64(24, true), 20);
  assert.equal(new DataView(scrollRecv[3].buffer).getFloat32(4, true), 7);

  // Malformed 4 x 64 KiB packets (invalid MsgKey UTF-8, bad flags, unknown op 99, mixed lifecycle)
  // must NEVER occupy edgeQueueBytes or trigger overflow termination.
  const rtBad = createWorkerRuntime({ post: () => {}, globalObj: {} });
  for (let i = 0; i < 4; i += 1) {
    const bad = new Uint8Array(64 * 1024);
    bad[0] = i === 0 ? 99 : 4; // unknown op 99 and malformed MsgKey
    bad[1] = 0xff; // invalid flags on MsgKey
    rtBad.enqueueMessage(bad.buffer);
  }
  const badUtf8Key = new Uint8Array(25);
  badUtf8Key[0] = 4;
  badUtf8Key[4] = 1;
  badUtf8Key[24] = 0xff;
  rtBad.enqueueMessage(badUtf8Key.buffer);
  rtBad.enqueueMessage(new Uint8Array([5, 1, 8, 1, 0, 0, 0, 0, 0, 0]).buffer); // mixed MsgPageLifecycle batch
  rtBad.enqueueMessage(new Uint8Array([8, 1, 0]).buffer); // legacy 3-byte MsgPageLifecycle rejected
  rtBad.enqueueMessage(new Uint8Array([8, 1, 0, 1, 0, 0, 0, 0]).buffer); // non-zero reserved byte rejected
  rtBad.enqueueMessage(new Uint8Array([8, 2, 1, 0, 0, 0, 0, 0]).buffer); // LIFECYCLE_RESUME epoch=0 rejected
  rtBad.enqueueMessage(new Uint8Array([5, 1, 99]).buffer); // valid Focus(true) + invalid op 99 -> atomic reject
  // Valid flags/mods/location/UTF-8 MsgKey with non-zero keySeq without bridge flag must be rejected.
  const badReservedKey = new Uint8Array(24 + 4 + 1);
  badReservedKey[0] = 4;
  badReservedKey[1] = 1;
  badReservedKey[4] = 4;
  badReservedKey[5] = 1;
  badReservedKey[6] = 1; // non-zero keySeq without KeyFlagTextBridgeActive
  badReservedKey.set(new TextEncoder().encode("KeyA"), 24);
  badReservedKey.set(new TextEncoder().encode("a"), 28);
  rtBad.enqueueMessage(badReservedKey.buffer);
  // Bridge flag without down, with composing, zero keySeq, zero gen, or gen > 2^53-1 must all fail.
  for (const [flags, seq, hi] of [
    [0x20, 1, 0], // missing down
    [0x31, 1, 0], // composing set
    [0x21, 0, 0], // zero keySeq
    [0x21, 1, 0], // zero sessionGen (lo set to 0 below)
    [0x21, 1, 0x00200000], // > MAX_SAFE_INTEGER
  ]) {
    const b = new Uint8Array(24);
    const dv = new DataView(b.buffer);
    dv.setUint8(0, 4);
    dv.setUint8(1, flags);
    dv.setUint16(6, seq, true);
    dv.setUint32(16, 0, true);
    dv.setUint32(20, hi, true);
    rtBad.enqueueMessage(b.buffer);
  }
  // Malformed MsgTextPreedit & MsgTextCommit packets rejected without polluting queue.
  rtBad.enqueueMessage(new Uint8Array([9, 0]).buffer); // truncated header
  rtBad.enqueueMessage(encodeTextPreeditPacket(0, 0, "a")); // zero sessionGen
  const unsafePre = new Uint8Array(encodeTextPreeditPacket(1, 0, "a"));
  new DataView(unsafePre.buffer).setUint32(12, 0x00200000, true); // > 2^53 - 1
  rtBad.enqueueMessage(unsafePre.buffer);
  rtBad.enqueueMessage(encodeTextPreeditPacket(1, 1, "")); // empty with non-zero caret
  rtBad.enqueueMessage(encodeTextPreeditPacket(1, 5, "a")); // caret out of bounds
  const badUtf8Pre = new Uint8Array(encodeTextPreeditPacket(1, 0, "a"));
  badUtf8Pre[24] = 0xff;
  rtBad.enqueueMessage(badUtf8Pre.buffer);
  rtBad.enqueueMessage(new Uint8Array([10, 0]).buffer); // truncated commit header
  rtBad.enqueueMessage(encodeTextCommitPacket(1, 0, "")); // empty commit
  const badUtf8Com = new Uint8Array(encodeTextCommitPacket(1, 0, "a"));
  badUtf8Com[24] = 0xff;
  rtBad.enqueueMessage(badUtf8Com.buffer);
  const badResCom = new Uint8Array(encodeTextCommitPacket(1, 0, "a"));
  badResCom[6] = 1; // reserved2
  rtBad.enqueueMessage(badResCom.buffer);
  // Commit > 61440 bytes and unsafe sessionGen > 2^53 - 1 must be rejected.
  const overCom = new Uint8Array(24 + 61441);
  const ocdv = new DataView(overCom.buffer);
  ocdv.setUint8(0, 10);
  ocdv.setUint16(2, 61441, true);
  writeSafeU64LE(ocdv, 8, 1);
  rtBad.enqueueMessage(overCom.buffer);
  const unsafeCom = new Uint8Array(encodeTextCommitPacket(1, 0, "a"));
  new DataView(unsafeCom.buffer).setUint32(12, 0x00200000, true);
  rtBad.enqueueMessage(unsafeCom.buffer);
  assert.equal(rtBad.getState().edgeQueueBytes, 0);
  assert.equal(rtBad.getState().terminalSent, false);
  const badOkRecv = [];
  rtBad.host.attach((u8) => badOkRecv.push(new Uint8Array(u8)), () => {});
  // Heterogeneous valid batch: Resize + Pointer + Scroll + multibyte UTF-8 Key + Preedit + Commit + Focus + Visibility + Appearance.
  const utf8KeyCode = new TextEncoder().encode("KeyA");
  const utf8KeyText = new TextEncoder().encode("你");
  const validKey = new Uint8Array(24 + utf8KeyCode.byteLength + utf8KeyText.byteLength);
  const vkdv = new DataView(validKey.buffer);
  validKey[0] = 4;
  validKey[1] = 0x21; // down + KeyFlagTextBridgeActive
  validKey[4] = utf8KeyCode.byteLength;
  validKey[5] = utf8KeyText.byteLength;
  vkdv.setUint16(6, 7, true);
  writeSafeU64LE(vkdv, 16, 3);
  validKey.set(utf8KeyCode, 24);
  validKey.set(utf8KeyText, 24 + utf8KeyCode.byteLength);
  const heteroParts = [
    new Uint8Array(encodeResize(400, 300, 1, 400, 300)),
    new Uint8Array(encodePointer({ phase: 1, x: 2, y: 3, tsMs: 5 })),
    new Uint8Array(encodeScroll({ phase: 0, dy: 10, tsMs: 6 })),
    validKey,
    new Uint8Array(encodeTextPreeditPacket(3, 1, "你")),
    new Uint8Array(encodeTextCommitPacket(3, 7, "好")),
    new Uint8Array(encodeFocus(true)),
    new Uint8Array([6, 1]),
    new Uint8Array(encodeAppearance(false, true)),
  ];
  const heteroTotal = heteroParts.reduce((n, p) => n + p.byteLength, 0);
  const heteroBuf = new Uint8Array(heteroTotal);
  let heteroOff = 0;
  for (const part of heteroParts) {
    heteroBuf.set(part, heteroOff);
    heteroOff += part.byteLength;
  }
  rtBad.enqueueMessage(heteroBuf.buffer);
  await flushMicrotasks();
  assert.equal(badOkRecv.length, 1);
  assert.equal(badOkRecv[0].byteLength, heteroTotal);

  // Full queue (exact 256 KiB of VALID MsgKey batches) drops pure hover Move and ordinary Scroll.
  const rtDrop = createWorkerRuntime({ post: () => {}, globalObj: {} });
  for (let i = 0; i < 4; i += 1) {
    rtDrop.enqueueMessage(encodeValidKeyBatch64KB());
  }
  const bytesBeforeDrop = rtDrop.getState().edgeQueueBytes;
  assert.equal(bytesBeforeDrop, 256 * 1024);
  rtDrop.enqueueMessage(encodePointer({ phase: 1, button: 0, buttons: 0, flags: 0, x: 1 }));
  rtDrop.enqueueMessage(encodeScroll({ phase: 0, flags: 0, dy: 20 }));
  assert.equal(rtDrop.getState().edgeQueueBytes, bytesBeforeDrop);
  assert.equal(rtDrop.getState().terminalSent, false);

  // Full queue fails closed for Pinch, button-held Move, and discrete edges.
  for (const [label, buf] of [
    ["pinch", encodeScroll({ phase: 0, flags: 0x03, magnify: 0.1 })],
    ["held_move", encodePointer({ phase: 1, buttons: 1, x: 2 })],
    ["down_edge", encodePointer({ phase: 2, button: 1, buttons: 1, x: 2 })],
  ]) {
    const termPosts = [];
    const rtOv = createWorkerRuntime({ post: (m) => termPosts.push(m), globalObj: {} });
    for (let i = 0; i < 4; i += 1) {
      rtOv.enqueueMessage(encodeValidKeyBatch64KB());
    }
    rtOv.enqueueMessage(buf);
    assert.equal(rtOv.getState().terminalSent, true, `${label} must fail closed`);
    assert.equal(termPosts[0].error, "input queue overflow", `${label} overflow message`);
  }

  // Malformed stickyUnload (legacy 3B, bad bool, non-zero reserved) must not clear queue.
  const unloadReceived = [];
  rt.host.attach((u8) => unloadReceived.push(new Uint8Array(u8)), () => {});
  rt.enqueueMessage(encodeResize(500, 500, 1, 500, 500));
  rt.enqueueMessage(new Uint8Array([8, 3, 0]).buffer);
  rt.enqueueMessage(new Uint8Array([8, 3, 2, 0, 0, 0, 0, 0]).buffer);
  rt.enqueueMessage(new Uint8Array([8, 3, 0, 1, 0, 0, 0, 0]).buffer);
  await flushMicrotasks();
  assert.equal(unloadReceived.length, 1);
  assert.equal(unloadReceived[0][0], 1);

  // Valid stickyUnload has highest priority and clears remaining slots.
  const unloadReceived2 = [];
  rt.host.attach((u8) => unloadReceived2.push(new Uint8Array(u8)), () => {});
  rt.enqueueMessage(encodeResize(500, 500, 1, 500, 500));
  rt.enqueueMessage(encodeFocus(false));
  rt.enqueueMessage(encodeLifecycle(3, false, 0));
  rt.enqueueMessage(new Uint8Array([8, 3, 2, 0, 0, 0, 0, 0]).buffer);
  await flushMicrotasks();
  assert.equal(unloadReceived2.length, 1);
  assert.deepEqual(Array.from(unloadReceived2[0]), [8, 3, 0, 0, 0, 0, 0, 0]);

  // Coalescing variable-length MsgTextPreedit tracks exact edgeQueueBytes,
  // never swallows Preedit(""), never crosses sessionGen, and refuses growth past 256 KiB.
  const preRecv = [];
  const rtPre = createWorkerRuntime({ post: () => {}, globalObj: {} });
  rtPre.enqueueMessage(encodeTextPreeditPacket(1, 1, "n"));
  rtPre.enqueueMessage(encodeTextPreeditPacket(1, 2, "ni"));
  const bytesAfterCoalesce = rtPre.getState().edgeQueueBytes;
  assert.equal(bytesAfterCoalesce, 24 + 2);
  rtPre.enqueueMessage(encodeTextPreeditPacket(2, 1, "a")); // different sessionGen -> no coalesce
  rtPre.enqueueMessage(encodeTextPreeditPacket(2, 0, "")); // empty end edge -> never coalesce
  rtPre.enqueueMessage(encodeTextPreeditPacket(2, 1, "b"));
  rtPre.enqueueMessage(encodeTextCommitPacket(2, 0, "好")); // commit never coalesced
  rtPre.host.attach((u8) => preRecv.push(new Uint8Array(u8)), () => {});
  await flushMicrotasks();
  assert.equal(preRecv.length, 5);
  assert.equal(preRecv[0].byteLength, 26); // coalesced "ni"

  // Coalesce overflow check: 4 x 60 KiB commits/preedits leave room, then expanding tail past 256 KiB fails closed.
  const ovPosts = [];
  const rtPreOv = createWorkerRuntime({ post: (m) => ovPosts.push(m), globalObj: {} });
  for (let i = 0; i < 4; i += 1) {
    rtPreOv.enqueueMessage(encodeTextCommitPacket(1, 0, "a".repeat(60000)));
  }
  rtPreOv.enqueueMessage(encodeTextPreeditPacket(1, 1, "x"));
  rtPreOv.enqueueMessage(encodeTextPreeditPacket(1, 50000, "x".repeat(50000)));
  assert.equal(rtPreOv.getState().terminalSent, true);
  assert.equal(ovPosts[0].error, "input queue overflow");

  // 2. Host bridge commands (12 methods including setSyncPolicy & setTextInput), rAF, hostDisposed vs terminalSent, Wasm trap.
  const globalObj = {};
  const rt2 = createWorkerRuntime({
    post: (msg) => posted.push(msg),
    requestRAF: (cb) => {
      rafSeq += 1;
      rafCbs.set(rafSeq, cb);
      return rafSeq;
    },
    cancelRAF: (id) => {
      canceledRafs.push(id);
      rafCbs.delete(id);
    },
    clearTimeout: (id) => clearedTimeouts.push(id),
    globalObj,
  });

  const trapWasm = new Uint8Array([
    0x00, 0x61, 0x73, 0x6d, 0x01, 0x00, 0x00, 0x00,
    0x01, 0x04, 0x01, 0x60, 0x00, 0x00,
    0x03, 0x02, 0x01, 0x00,
    0x07, 0x08, 0x01, 0x04, 0x74, 0x72, 0x61, 0x70, 0x00, 0x00,
    0x0a, 0x05, 0x01, 0x03, 0x00, 0x00, 0x0b,
  ]);
  const { instance: trapInst } = await WebAssembly.instantiate(trapWasm, {});

  let resumeThisOk = false;
  let resumeCalls = 0;
  let gpuDisposedCount = 0;
  let exitPromiseResolved = 0;
  let shouldTrapOnResume = false;
  const fakeGo = {
    exited: false,
    _scheduledTimeouts: new Map([[1, 701], [2, 702]]),
    _resolveExitPromise() { exitPromiseResolved += 1; },
    exit() {},
    _resume() {
      if (this !== fakeGo) throw new Error("this !== go");
      resumeThisOk = true;
      resumeCalls += 1;
      if (shouldTrapOnResume) trapInst.exports.trap();
    },
    run() { return new Promise(() => {}); },
  };

  void rt2.runInstance({
    canvas: { id: 1 },
    state: { width: 100, height: 100 },
    goInst: fakeGo,
    wasmInst: { exports: { mem: new WebAssembly.Memory({ initial: 1 }) } },
    createGPUExecutor: () => ({ dispose() { gpuDisposedCount += 1; } }),
  });
  assert.equal(Object.keys(rt2.host).length, 40);
  const ex1 = globalObj.__ambiCreateGPUExecutor();
  const ex2 = globalObj.__ambiCreateGPUExecutor();
  assert.equal(rt2.getState().activeGPUExecutorsSize, 2);
  ex1.dispose();
  assert.equal(rt2.getState().activeGPUExecutorsSize, 1);

  const rafEvents = [];
  rt2.host.attach(() => {}, (t, ts) => rafEvents.push([t, ts]));
  rt2.host.setTitle("T");
  rt2.host.setCursor("pointer");
  rt2.host.setVisible(true);
  rt2.host.focus();
  rt2.host.setSyncPolicy(0x05, 1);
  rt2.host.setSyncPolicy(0x01, 0); // invalid gen ignored
  assert.deepEqual(posted[posted.length - 1], { type: "setSyncPolicy", bits: 0x01, gen: 1 });
  rt2.host.setTextInput({ active: true, multiline: true, sessionGen: 0, x: 0, y: 0, w: 10, h: 10, caretX: 0, caretY: 0, caretH: 0 }); // invalid gen ignored
  rt2.host.setTextInput({ active: true, multiline: true, sessionGen: 2, x: NaN, y: 0, w: 10, h: 10, caretX: 0, caretY: 0, caretH: 0 }); // non-finite ignored
  rt2.host.setTextInput({ active: true, multiline: true, sessionGen: 2, x: 0, y: 0, w: -1, h: 10, caretX: 0, caretY: 0, caretH: 0 }); // negative width ignored
  rt2.host.setTextInput({ active: true, multiline: true, sessionGen: 2, x: -5, y: 10, w: 100, h: 30, caretX: 4, caretY: 12, caretH: 18 });
  assert.deepEqual(posted[posted.length - 1], {
    type: "setTextInput", active: true, multiline: true, sessionGen: 2, textBridgeNodeID: 0, textBridgeLinkSeq: 0, x: -5, y: 10, w: 100, h: 30, caretX: 4, caretY: 12, caretH: 18,
  });
  rt2.host.requestRAF(1);
  rt2.host.requestRAF(2);
  const pendingRafId = [...rafCbs.keys()][0];
  rafCbs.get(pendingRafId)(123.4);
  assert.deepEqual(rafEvents, [[2, 123.4]]);
  rt2.host.requestRAF(3);

  rt2.host.dispose();
  assert.equal(rt2.getState().hostDisposed, true);
  assert.equal(rt2.getState().terminalSent, false);
  const postedBeforeFatal = posted.length;
  rt2.host.showFatal("AfterDispose", "Allowed");
  assert.equal(posted.length, postedBeforeFatal + 1);
  fakeGo._resume();
  assert.equal(resumeThisOk, true);
  shouldTrapOnResume = true;
  fakeGo._resume();
  assert.equal(rt2.getState().terminalSent, true);
  assert.equal(gpuDisposedCount, 2);
  assert.deepEqual(clearedTimeouts, [701, 702]);
  assert.equal(exitPromiseResolved, 1);
  assert.ok(ex2);

  const termMsgs = posted.filter((m) => m.type === "terminated");
  assert.equal(termMsgs.length, 1);
  assert.equal(termMsgs[0].code, 1);
  assert.match(termMsgs[0].error, /unreachable/i);

  const postedAfterTerm = posted.length;
  rt2.host.showFatal("Blocked", "MustNotSend");
  fakeGo._resume();
  assert.equal(posted.length, postedAfterTerm);
  assert.equal(resumeCalls, 2);

  const rt3 = createWorkerRuntime({ post: (m) => posted.push(m), globalObj: {} });
  let origExitCode = -1;
  const go3 = {
    exited: false,
    _scheduledTimeouts: new Map(),
    _resolveExitPromise() {},
    exit(code) { origExitCode = code; },
    _resume() {},
    run() { return new Promise(() => {}); },
  };
  const termCountBeforeGo3 = posted.filter((m) => m.type === "terminated").length;
  void rt3.runInstance({ canvas: {}, state: {}, goInst: go3, wasmInst: { exports: {} } });
  go3.exit(0);
  const termCountAfterGo3 = posted.filter((m) => m.type === "terminated").length;
  assert.equal(origExitCode, 0);
  assert.equal(termCountAfterGo3, termCountBeforeGo3 + 1);
  go3.exit(2);
  assert.equal(posted.filter((m) => m.type === "terminated").length, termCountAfterGo3);
}

async function testPrefsLocalePasteClipboard2A2a(hostMod, workerMod) {
  const { createHostController, encodeSystemPrefs, encodeLocale } = hostMod;
  const { createWorkerRuntime } = workerMod;

  // Shared Go<->JS golden byte vectors (mirrored in internal/platform/web/protocol_test.go).
  assert.deepEqual(
    Array.from(new Uint8Array(encodeSystemPrefs(0x0d, 1.5))),
    [11, 13, 0, 0, 192, 63],
  );
  const goldenLocBuf = encodeLocale({
    intl: { getCanonicalLocales: (t) => [t] },
    regionalFormat: "en-IN",
    hourCycle: 24,
    firstWeekday: 1,
    numberPrefs: { decimalSep: ".", groupingSep: ",", kind: 2, count: 2, repeatLast: true, sizes: [3, 2, 0, 0, 0, 0, 0, 0] },
    languages: ["en-IN", "hi-IN"],
  });
  assert.deepEqual(Array.from(new Uint8Array(goldenLocBuf)), [
    12, 24, 1, 2, 2, 1, 3, 2, 0, 0, 0, 0, 0, 0, 2, 0,
    5, 0, 101, 110, 45, 73, 78,
    1, 0, 46,
    1, 0, 44,
    5, 0, 101, 110, 45, 73, 78,
    5, 0, 104, 105, 45, 73, 78,
  ]);
  // Invalid explicit numberPrefs degrades to NumberGroupingUnset (kind=0).
  const badNumLoc = encodeLocale({
    intl: { getCanonicalLocales: (t) => [t] },
    regionalFormat: "en-US",
    numberPrefs: { decimalSep: ".", groupingSep: ",", kind: 2, count: 1, repeatLast: false, sizes: [3, 9, 0, 0, 0, 0, 0, 0] },
    languages: ["en-US"],
  });
  assert.equal(new DataView(badNumLoc).getUint8(3), 0);

  // 1. encodeLocale: { hour: "numeric" }, getWeekInfo ?? weekInfo, ISO weekday,
  //    en-IN 123456789.12 grouping, scalar hard caps, langCount 32/33, 4096 B trim.
  const fakeIntl = {
    getCanonicalLocales: (tag) => {
      if (tag === "bad_tag") throw new RangeError("bad tag");
      return [tag];
    },
    DateTimeFormat: class {
      constructor(_tag, opts) { this.opts = opts; }
      resolvedOptions() {
        return { locale: "en-IN", hourCycle: this.opts?.hour === "numeric" ? "h23" : undefined };
      }
    },
    Locale: class {
      constructor() { this.weekInfo = { firstDay: 7 }; } // ISO Sunday -> wire 1
    },
    NumberFormat: class {
      formatToParts() {
        return [
          { type: "integer", value: "12" },
          { type: "group", value: "," },
          { type: "integer", value: "34" },
          { type: "group", value: "," },
          { type: "integer", value: "56" },
          { type: "group", value: "," },
          { type: "integer", value: "789" },
          { type: "decimal", value: "." },
          { type: "fraction", value: "12" },
        ];
      }
    },
  };
  const locBuf = encodeLocale({
    intl: fakeIntl,
    languages: ["en-IN", "bad_tag", "hi-IN", ...Array.from({ length: 35 }, (_, i) => `en-x-t${i}`)],
  });
  const locDV = new DataView(locBuf);
  assert.equal(locDV.getUint8(0), 12);
  assert.equal(locDV.getUint8(1), 24);
  assert.equal(locDV.getUint8(2), 1); // Sunday
  assert.equal(locDV.getUint8(3), 2); // Pattern
  assert.equal(locDV.getUint8(4), 2); // count=2
  assert.equal(locDV.getUint8(5), 1); // repeatLast=1
  assert.equal(locDV.getUint8(6), 3);
  assert.equal(locDV.getUint8(7), 2);
  assert.equal(locDV.getUint16(14, true), 32); // capped at 32

  // 4096 B trim + scalar hard caps (129B tag, 17B sep).
  const longTag = "en-abcdefg1-abcdefg1-abcdefg1-abcdefg1-abcdefg1-abcdefg1-abcdefg1-abcdefg1-abcdefg1-abcdefg1-abcdefg1-abcdefg1-abcdefg1-abcd";
  const trimmedBuf = encodeLocale({
    intl: { getCanonicalLocales: (t) => [t] },
    regionalFormat: "a".repeat(129),
    numberPrefs: { decimalSep: ".".repeat(17), groupingSep: ",", kind: 1, count: 0, repeatLast: 0, sizes: [0, 0, 0, 0, 0, 0, 0, 0] },
    languages: Array.from({ length: 32 }, (_, i) => `${longTag}-${String(i).padStart(2, "0")}`),
  });
  assert.ok(trimmedBuf.byteLength <= 4096);
  const trDV = new DataView(trimmedBuf);
  assert.equal(trDV.getUint16(16, true), 0); // 129B regional cleared
  assert.equal(trDV.getUint16(18, true), 0); // 17B decimalSep cleared
  assert.equal(trDV.getUint16(14, true), 31); // 32 * 129 + 23 > 4096 -> trimmed to 31

  // 2. Host controller: strict paste focus, Mod+V vs Mod+Shift+V, macOS missing keyup cleanup,
  //    sync non-image paste (async:false), async image pasteQueue (<=4, >64MiB skip, error catch, epoch abort),
  //    lossless clipOps FIFO (cap 96, foregroundEpoch TOCTOU, empty DataError, NotAllowedError no readText, UTF-8 16MiB cap).
  const winTarget = makeFakeTarget();
  const docTarget = makeFakeTarget();
  const posted = [];
  const clipCalls = [];
  let readMode = "ok";
  let readTextCalls = 0;
  let resolveSlowWrite = null;
  let docFocused = true;
  let currentLocale = "en-US";
  const mqlMap = new Map();
  const getMql = (q) => {
    if (!mqlMap.has(q)) {
      const t = makeFakeTarget();
      t.matches = false;
      mqlMap.set(q, t);
    }
    return mqlMap.get(q);
  };
  const fakeClipboard = {
    writeText(s) {
      clipCalls.push(["writeText", s]);
      if (s === "slow") {
        return new Promise((resolve) => { resolveSlowWrite = resolve; });
      }
      if (s === "deny") return Promise.reject(new DOMException("denied", "NotAllowedError"));
      return Promise.resolve();
    },
    write(items) {
      clipCalls.push(["write", items.length]);
      return Promise.resolve();
    },
    read() {
      clipCalls.push(["read"]);
      if (readMode === "empty") return Promise.reject({ name: "DataError" });
      if (readMode === "deny") return Promise.reject({ name: "NotAllowedError" });
      if (readMode === "empty-plain") {
        return Promise.resolve([{
          types: ["text/plain"],
          getType: async () => ({ size: 0, text: async () => "" }),
        }]);
      }
      if (readMode === "huge-utf8") {
        return Promise.resolve([{
          types: ["text/plain"],
          getType: async () => ({ size: 100, text: async () => "你".repeat(6000000) }),
        }]);
      }
      return Promise.resolve([{
        types: ["text/plain", "text/html", "image/png", "web application/x-demo"],
        getType: async (t) => {
          if (t === "text/plain") return { size: 2, text: async () => "ok" };
          if (t === "text/html") return { size: 8, text: async () => "<b>o</b>" };
          if (t === "image/png") return { size: 3, arrayBuffer: async () => new Uint8Array([1, 2, 3]).buffer };
          return { size: 2, arrayBuffer: async () => new Uint8Array([4, 5]).buffer };
        },
      }]);
    },
    readText() {
      readTextCalls += 1;
      return Promise.resolve("should-not-call");
    },
  };
  class FakeBlob {
    constructor(parts, opts) { this.parts = parts; this.type = opts?.type || ""; }
  }
  class FakeClipboardItem {
    constructor(data) { this.data = data; }
    static supports() { return true; }
  }
  const win = {
    innerWidth: 400,
    innerHeight: 300,
    devicePixelRatio: 1,
    navigator: { clipboard: fakeClipboard, languages: [currentLocale] },
    Intl: {
      DateTimeFormat: class { resolvedOptions() { return { locale: currentLocale }; } },
      getCanonicalLocales: (t) => [t],
    },
    Blob: FakeBlob,
    ClipboardItem: FakeClipboardItem,
    matchMedia: getMql,
    addEventListener: winTarget.addEventListener.bind(winTarget),
  };
  const body = makeFakeElement("body");
  let canvas = null;
  const doc = {
    body,
    title: "",
    activeElement: null,
    visibilityState: "visible",
    hasFocus: () => docFocused,
    addEventListener: docTarget.addEventListener.bind(docTarget),
    createElement(tag) {
      const el = makeFakeElement(tag);
      if (tag === "canvas") canvas = el;
      return el;
    },
  };
  let workerRef = null;
  const ctrl = createHostController({
    win,
    doc,
    container: body,
    isMac: true,
    createResizeObserver: null,
    createWorker: () => {
      workerRef = {
        onmessage: null,
        onerror: null,
        postMessage(data) { posted.push(data); },
        terminate() {},
      };
      return workerRef;
    },
  });
  ctrl.start();
  assert.ok(posted[0].state.prefsPacket instanceof Uint8Array);
  assert.ok(posted[0].state.localePacket instanceof Uint8Array);
  workerRef.onmessage({ data: { type: "setVisible", visible: true } });

  // Strict paste focus: doc.body must NOT suppress Mod+V (no black-hole swallow).
  doc.activeElement = body;
  const beforeBodyModV = posted.length;
  winTarget.emit("keydown", makePreventableEvent({ key: "v", code: "KeyV", metaKey: true, target: body, timeStamp: 1 }));
  assert.equal(posted.length, beforeBodyModV + 1); // MsgKey sent!

  // Focused canvas: Mod+V passes through (no MsgKey), suppresses paired keyup,
  // and non-paste keydown clears stale code if macOS skipped keyup.
  doc.activeElement = canvas;
  docTarget.emit("focusin", { target: canvas });
  const beforeCanvasModV = posted.length;
  const modV = makePreventableEvent({ key: "v", code: "KeyV", metaKey: true, target: canvas, timeStamp: 2 });
  winTarget.emit("keydown", modV);
  assert.equal(modV.defaultPrevented, false);
  assert.equal(posted.length, beforeCanvasModV);
  assert.equal(ctrl.getState().suppressedPasteCodesSize, 1);
  // Paired keyup consumed.
  winTarget.emit("keyup", makePreventableEvent({ key: "v", code: "KeyV", metaKey: true, target: canvas, timeStamp: 3 }));
  assert.equal(ctrl.getState().suppressedPasteCodesSize, 0);
  assert.equal(posted.length, beforeCanvasModV);
  // Missing keyup cleaned by next non-paste keydown on same code.
  winTarget.emit("keydown", makePreventableEvent({ key: "v", code: "KeyV", metaKey: true, target: canvas, timeStamp: 4 }));
  assert.equal(ctrl.getState().suppressedPasteCodesSize, 1);
  winTarget.emit("keydown", makePreventableEvent({ key: "v", code: "KeyV", target: canvas, timeStamp: 5 }));
  assert.equal(ctrl.getState().suppressedPasteCodesSize, 0);
  assert.equal(posted.length, beforeCanvasModV + 1);

  // Mod+Shift+V prevented at source and routed as MsgKey.
  const modShiftV = makePreventableEvent({ key: "V", code: "KeyV", metaKey: true, shiftKey: true, target: canvas, timeStamp: 6 });
  winTarget.emit("keydown", modShiftV);
  assert.equal(modShiftV.defaultPrevented, true);

  // Non-image synthetic ClipboardEvent (isTrusted=false, target=BODY) -> 0ms sync async:false.
  const beforeSyncPaste = posted.length;
  const syncPasteEv = makePreventableEvent({
    isTrusted: false,
    target: body,
    clipboardData: {
      types: ["text/plain", "text/html", "text/uri-list"],
      getData: (t) => (t === "text/plain" ? "hello" : t === "text/html" ? "<b>h</b>" : t === "text/uri-list" ? "https://example.com\nfile:///etc/passwd\n#comment" : ""),
      items: [],
      files: [],
    },
  });
  docTarget.emit("paste", syncPasteEv);
  assert.equal(syncPasteEv.defaultPrevented, true);
  assert.equal(posted[beforeSyncPaste].type, "paste");
  assert.equal(posted[beforeSyncPaste].async, false);
  assert.equal(posted[beforeSyncPaste].hasText, true);
  assert.deepEqual(posted[beforeSyncPaste].urls, ["https://example.com"]);

  // Empty text/plain sync paste carries hasText: true and text: "".
  const beforeEmptySyncPaste = posted.length;
  const emptySyncPasteEv = makePreventableEvent({
    isTrusted: false,
    target: body,
    clipboardData: {
      types: ["text/plain"],
      getData: () => "",
      items: [],
      files: [],
    },
  });
  docTarget.emit("paste", emptySyncPasteEv);
  assert.equal(posted[beforeEmptySyncPaste].type, "paste");
  assert.equal(posted[beforeEmptySyncPaste].async, false);
  assert.equal(posted[beforeEmptySyncPaste].hasText, true);
  assert.equal(posted[beforeEmptySyncPaste].text, "");

  // Async pasteQueue with empty text/plain + failed image read still posts hasText: true.
  const beforeEmptyQueuePaste = posted.length;
  const failFile = { size: 2, type: "image/png", arrayBuffer: () => Promise.reject(new Error("empty-plain-img-fail")) };
  docTarget.emit("paste", makePreventableEvent({
    isTrusted: false,
    target: canvas,
    clipboardData: {
      types: ["text/plain"],
      getData: () => "",
      items: [{ kind: "file", type: "image/png", getAsFile: () => failFile }],
      files: [failFile],
    },
  }));
  await new Promise((r) => setTimeout(r, 15));
  const emptyQueueMsg = posted.slice(beforeEmptyQueuePaste).find((m) => m.type === "paste" && m.async === true);
  assert.ok(emptyQueueMsg, "expected async paste message for empty text/plain");
  assert.equal(emptyQueueMsg.hasText, true);
  assert.equal(emptyQueueMsg.text, "");

  // Async image pasteQueue: cap 4 (5th dropped), oversized >64MiB skipped, arrayBuffer error caught without wedging.
  let releaseImg1 = null;
  const imgPasteEv = (file) => makePreventableEvent({
    isTrusted: false,
    target: canvas,
    clipboardData: {
      getData: () => "",
      items: [{ kind: "file", type: "image/png", getAsFile: () => file }],
      files: [file],
    },
  });
  docTarget.emit("paste", imgPasteEv({ size: 2, type: "image/png", arrayBuffer: () => new Promise((r) => { releaseImg1 = () => r(new Uint8Array([9, 9]).buffer); }) }));
  docTarget.emit("paste", imgPasteEv({ size: 65 * 1024 * 1024, type: "image/png", arrayBuffer: () => { throw new Error("must not allocate"); } }));
  docTarget.emit("paste", imgPasteEv({ size: 1, type: "image/png", arrayBuffer: () => Promise.reject(new Error("boom")) }));
  docTarget.emit("paste", imgPasteEv({ size: 2, type: "image/png", arrayBuffer: async () => new Uint8Array([7, 8]).buffer }));
  docTarget.emit("paste", imgPasteEv({ size: 2, type: "image/png", arrayBuffer: async () => new Uint8Array([6, 6]).buffer }));
  docTarget.emit("paste", imgPasteEv({ size: 2, type: "image/png", arrayBuffer: async () => new Uint8Array([5, 5]).buffer })); // exceeds cap 4
  releaseImg1();
  await new Promise((r) => setTimeout(r, 20));
  const asyncPastes = posted.filter((m) => m.type === "paste" && m.async === true);
  assert.equal(asyncPastes.length, 3); // 1 empty-plain queue paste + items 1 and 4 from batch above.

  // Focus loss (doc.hasFocus()=false without blur event) during item 1 aborts
  // item 2 before arrayBuffer() is called and drains pasteQueue cleanly.
  let releaseAborted = null;
  let item2ReadCalls = 0;
  docTarget.emit("paste", imgPasteEv({ size: 2, type: "image/png", arrayBuffer: () => new Promise((r) => { releaseAborted = () => r(new Uint8Array([1, 1]).buffer); }) }));
  docTarget.emit("paste", imgPasteEv({ size: 2, type: "image/png", arrayBuffer: async () => { item2ReadCalls += 1; return new Uint8Array([2, 2]).buffer; } }));
  docFocused = false;
  releaseAborted();
  await new Promise((r) => setTimeout(r, 10));
  assert.equal(item2ReadCalls, 0);
  assert.equal(ctrl.getState().pasteQueueLen, 0);
  assert.equal(posted.filter((m) => m.type === "paste" && m.async === true).length, 3);
  docFocused = true;
  winTarget.emit("focus");
  doc.activeElement = canvas;
  docTarget.emit("focusin", { target: canvas });

  // Pending async image paste aborted by compositionstart, compositionstart->compositionend, and setSyncPolicy (P1-6).
  class FakeEditContext {
    constructor() { this._t = makeFakeTarget(); this.text = ""; }
    addEventListener(type, fn, opts) { this._t.addEventListener(type, fn, opts); }
    emit(type, ev) { this._t.emit(type, ev); }
    updateText() {}
    updateSelection() {}
    updateControlBounds() {}
    updateSelectionBounds() {}
  }
  win.EditContext = FakeEditContext;
  canvas.editContext = null;
  const imePosted = [];
  let imeWorkerRef = null;
  const imeWinTarget = makeFakeTarget();
  const imeDocTarget = makeFakeTarget();
  let imeCanvas = null;
  const imeWin = {
    ...win,
    addEventListener: imeWinTarget.addEventListener.bind(imeWinTarget),
  };
  let imeEditHost = null;
  const imeDoc = {
    ...doc,
    activeElement: null,
    addEventListener: imeDocTarget.addEventListener.bind(imeDocTarget),
    createElement(tag) {
      const el = makeFakeElement(tag);
      if (tag === "canvas") {
        el.editContext = null;
        imeCanvas = el;
      } else if (tag === "div") {
        el.editContext = null;
        el.focus = () => { el.focused = true; imeDoc.activeElement = el; };
        imeEditHost = el;
      }
      return el;
    },
  };
  const imeHost = createHostController({
    win: imeWin,
    doc: imeDoc,
    container: makeFakeElement("body"),
    isMac: true,
    createResizeObserver: null,
    createWorker: () => {
      imeWorkerRef = { onmessage: null, onerror: null, postMessage(d) { imePosted.push(d); }, terminate() {} };
      return imeWorkerRef;
    },
  });
  imeHost.start();
  imeWorkerRef.onmessage({ data: { type: "setVisible", visible: true } });
  imeDoc.activeElement = imeCanvas;
  imeDocTarget.emit("focusin", { target: imeCanvas });
  imeWorkerRef.onmessage({ data: { type: "setTextInput", active: true, multiline: false, sessionGen: 1, x: 0, y: 0, w: 100, h: 20, caretX: 0, caretY: 0, caretH: 16 } });
  assert.equal(imeCanvas.editContext, null);
  const ecInst = imeEditHost.editContext;
  assert.equal(imeDoc.activeElement, imeEditHost);
  for (const mode of ["compstart", "compstart-end", "policy"]) {
    let rel = null;
    imeDocTarget.emit("paste", makePreventableEvent({
      isTrusted: false,
      target: imeEditHost,
      clipboardData: {
        getData: () => "",
        items: [{ kind: "file", type: "image/png", getAsFile: () => ({ size: 2, type: "image/png", arrayBuffer: () => new Promise((r) => { rel = () => r(new Uint8Array([3, 3]).buffer); }) }) }],
        files: [],
      },
    }));
    if (mode === "compstart") {
      ecInst.emit("compositionstart", {});
    } else if (mode === "compstart-end") {
      ecInst.emit("compositionend", {});
    } else {
      imeWorkerRef.onmessage({ data: { type: "setSyncPolicy", bits: 0, gen: 1 } });
    }
    rel();
    await new Promise((r) => setTimeout(r, 10));
    if (mode === "compstart") ecInst.emit("compositionend", {});
  }
  assert.equal(imePosted.filter((m) => m.type === "paste").length, 0);

  // Switching target A -> B while A is awaiting image read drops A and still delivers B.
  let relOldA = null;
  imeDocTarget.emit("paste", makePreventableEvent({
    isTrusted: false,
    target: imeEditHost,
    clipboardData: {
      getData: () => "",
      items: [{ kind: "file", type: "image/png", getAsFile: () => ({ size: 2, type: "image/png", arrayBuffer: () => new Promise((r) => { relOldA = () => r(new Uint8Array([4, 4]).buffer); }) }) }],
      files: [],
    },
  }));
  imeWorkerRef.onmessage({ data: { type: "setTextInput", active: true, multiline: false, sessionGen: 2, x: 0, y: 0, w: 100, h: 20, caretX: 0, caretY: 0, caretH: 16 } });
  imeDocTarget.emit("paste", makePreventableEvent({
    isTrusted: false,
    target: imeEditHost,
    clipboardData: {
      getData: () => "",
      items: [{ kind: "file", type: "image/png", getAsFile: () => ({ size: 2, type: "image/png", arrayBuffer: async () => new Uint8Array([8, 9]).buffer }) }],
      files: [],
    },
  }));
  relOldA();
  await new Promise((r) => setTimeout(r, 10));
  const imePastes = imePosted.filter((m) => m.type === "paste");
  assert.equal(imePastes.length, 1);
  assert.equal(imePastes[0].sessionGen, 2);
  assert.deepEqual([...imePastes[0].imageBytes], [8, 9]);
  imeHost.finalize(0, "");
  delete win.EditContext;

  // Lossless clipOps FIFO: slow write followed by blur cancels second write via foregroundEpoch TOCTOU.
  const beforeClip = posted.length;
  workerRef.onmessage({ data: { type: "writeClipboard", writeGen: 1, hasText: true, text: "slow", html: "", pngBytes: null, customEntries: [] } });
  workerRef.onmessage({ data: { type: "writeClipboard", writeGen: 2, hasText: true, text: "stale-after-blur", html: "<b>x</b>", pngBytes: null, customEntries: [] } });
  winTarget.emit("blur");
  resolveSlowWrite();
  await new Promise((r) => setTimeout(r, 10));
  const wr1 = posted.slice(beforeClip).find((m) => m.type === "clipboardWriteResult" && m.writeGen === 1);
  const wr2 = posted.slice(beforeClip).find((m) => m.type === "clipboardWriteResult" && m.writeGen === 2);
  assert.equal(wr1.ok, true);
  assert.equal(wr2.ok, false); // TOCTOU blocked!
  winTarget.emit("focus");

  // Also trigger blur inside ClipboardItem.supports to hit the secondary pre-write TOCTOU check.
  const origSupports = FakeClipboardItem.supports;
  FakeClipboardItem.supports = () => {
    winTarget.emit("blur");
    return true;
  };
  workerRef.onmessage({ data: { type: "writeClipboard", writeGen: 9, hasText: true, text: "toctou2", html: "<b>x</b>", pngBytes: null, customEntries: [{ mime: "application/x-demo", bytes: new Uint8Array([1]) }] } });
  await new Promise((r) => setTimeout(r, 10));
  FakeClipboardItem.supports = origSupports;
  const wr9 = posted.find((m) => m.type === "clipboardWriteResult" && m.writeGen === 9);
  assert.equal(wr9.ok, false);
  winTarget.emit("focus");

  // Full ClipboardItem write + clear + read modes (ok / empty DataError / deny NotAllowedError / huge-utf8).
  workerRef.onmessage({ data: { type: "writeClipboard", writeGen: 3, hasText: true, text: "hi", html: "<b>hi</b>", pngBytes: new Uint8Array([1, 2]), customEntries: [{ mime: "application/x-demo", bytes: new Uint8Array([3]) }] } });
  workerRef.onmessage({ data: { type: "clearClipboard", writeGen: 4 } });
  workerRef.onmessage({ data: { type: "readClipboard", reqID: 1, wantMask: 0x3f } });
  await new Promise((r) => setTimeout(r, 15));
  readMode = "empty";
  workerRef.onmessage({ data: { type: "readClipboard", reqID: 2, wantMask: 1 } });
  await new Promise((r) => setTimeout(r, 10));
  readMode = "deny";
  workerRef.onmessage({ data: { type: "readClipboard", reqID: 3, wantMask: 1 } });
  await new Promise((r) => setTimeout(r, 10));
  assert.equal(readTextCalls, 0); // never fell back to readText!
  readMode = "huge-utf8";
  workerRef.onmessage({ data: { type: "readClipboard", reqID: 4, wantMask: 1 } });
  await new Promise((r) => setTimeout(r, 15));
  readMode = "empty-plain";
  workerRef.onmessage({ data: { type: "readClipboard", reqID: 5, wantMask: 1 } });
  await new Promise((r) => setTimeout(r, 15));
  const r2 = posted.find((m) => m.type === "clipboardReadResult" && m.reqID === 2);
  const r3 = posted.find((m) => m.type === "clipboardReadResult" && m.reqID === 3);
  const r4 = posted.find((m) => m.type === "clipboardReadResult" && m.reqID === 4);
  const r5 = posted.find((m) => m.type === "clipboardReadResult" && m.reqID === 5);
  assert.equal(r2.errCode, 0);
  assert.equal(r2.hasText, false);
  assert.equal(r3.errCode, 1);
  assert.equal(r4.errCode, 2);
  assert.equal(r5.errCode, 0);
  assert.equal(r5.hasText, true);
  assert.equal(r5.text, "");

  // clipOps cap 96 rejects overflow with ClipErrDataTooLarge.
  readMode = "ok";
  workerRef.onmessage({ data: { type: "writeClipboard", writeGen: 10, hasText: true, text: "slow", html: "", pngBytes: null, customEntries: [] } });
  for (let i = 0; i < 98; i += 1) {
    workerRef.onmessage({ data: { type: "readClipboard", reqID: 100 + i, wantMask: 1 } });
  }
  const overRead = posted.find((m) => m.type === "clipboardReadResult" && m.reqID === 197);
  assert.equal(overRead.errCode, 2);
  resolveSlowWrite();
  await new Promise((r) => setTimeout(r, 20));

  // clipOps active+queued 128 MiB accounting: 80 MiB active blocks second 80 MiB until settled (P1-7).
  const big80 = new Uint8Array(80 * 1024 * 1024);
  let resolveBigWrite = null;
  const origWrite = fakeClipboard.write;
  fakeClipboard.write = () => new Promise((resolve) => { resolveBigWrite = resolve; });
  workerRef.onmessage({ data: { type: "writeClipboard", writeGen: 20, hasText: false, text: "", html: "", pngBytes: big80, customEntries: [] } });
  assert.equal(ctrl.getState().clipActiveBytes > 80 * 1024 * 1024, true);
  workerRef.onmessage({ data: { type: "writeClipboard", writeGen: 21, hasText: false, text: "", html: "", pngBytes: big80, customEntries: [] } });
  const wr21 = posted.find((m) => m.type === "clipboardWriteResult" && m.writeGen === 21);
  assert.equal(wr21.ok, false);
  assert.equal(wr21.errCode, 2);
  resolveBigWrite();
  await new Promise((r) => setTimeout(r, 15));
  assert.equal(ctrl.getState().clipActiveCount, 0);
  assert.equal(ctrl.getState().clipActiveBytes, 0);
  workerRef.onmessage({ data: { type: "writeClipboard", writeGen: 22, hasText: false, text: "", html: "", pngBytes: big80, customEntries: [] } });
  resolveBigWrite();
  await new Promise((r) => setTimeout(r, 15));
  assert.equal(posted.find((m) => m.type === "clipboardWriteResult" && m.writeGen === 22).ok, true);
  fakeClipboard.write = origWrite;

  // Blob constructor / ClipboardItem.supports throw must reply CLIP_ERR_UNAVAILABLE once and keep pumping.
  win.Blob = class { constructor() { throw new Error("blob boom"); } };
  workerRef.onmessage({ data: { type: "writeClipboard", writeGen: 23, hasText: true, text: "a", html: "<b>a</b>", pngBytes: null, customEntries: [] } });
  await new Promise((r) => setTimeout(r, 10));
  const wr23 = posted.find((m) => m.type === "clipboardWriteResult" && m.writeGen === 23);
  assert.equal(wr23.ok, false);
  assert.equal(wr23.errCode, 1);
  win.Blob = FakeBlob;

  let throwSupportsOnce = true;
  FakeClipboardItem.supports = () => {
    if (throwSupportsOnce) {
      throwSupportsOnce = false;
      throw new Error("supports boom");
    }
    return true;
  };
  workerRef.onmessage({ data: { type: "writeClipboard", writeGen: 25, hasText: true, text: "s", html: "", pngBytes: null, customEntries: [{ mime: "application/x-demo", bytes: new Uint8Array([1]) }] } });
  workerRef.onmessage({ data: { type: "writeClipboard", writeGen: 26, hasText: true, text: "ok", html: "", pngBytes: null, customEntries: [{ mime: "application/x-demo", bytes: new Uint8Array([2]) }] } });
  await new Promise((r) => setTimeout(r, 15));
  FakeClipboardItem.supports = origSupports;
  const wr25All = posted.filter((m) => m.type === "clipboardWriteResult" && m.writeGen === 25);
  assert.equal(wr25All.length, 1);
  assert.equal(wr25All[0].ok, false);
  assert.equal(wr25All[0].errCode, 1);
  assert.equal(posted.find((m) => m.type === "clipboardWriteResult" && m.writeGen === 26).ok, true);
  assert.equal(ctrl.getState().clipActiveCount, 0);
  assert.equal(ctrl.getState().clipActiveBytes, 0);

  // setVisible(false) immediately rejects new clipboard writes.
  workerRef.onmessage({ data: { type: "setVisible", visible: false } });
  workerRef.onmessage({ data: { type: "writeClipboard", writeGen: 24, hasText: true, text: "hidden", html: "", pngBytes: null, customEntries: [] } });
  const wr24 = posted.find((m) => m.type === "clipboardWriteResult" && m.writeGen === 24);
  assert.equal(wr24.ok, false);
  assert.equal(wr24.errCode, 1);
  workerRef.onmessage({ data: { type: "setVisible", visible: true } });

  // LocaleWatcher triggers on languagechange / focus / visibilitychange(visible) only when bytes change.
  const beforeLang = posted.length;
  currentLocale = "fr-FR";
  win.navigator.languages = ["fr-FR"];
  winTarget.emit("languagechange");
  winTarget.emit("languagechange"); // duplicate suppressed
  assert.equal(posted.slice(beforeLang).filter((m) => m instanceof ArrayBuffer && new Uint8Array(m)[0] === 12).length, 1);
  currentLocale = "es-ES";
  win.navigator.languages = ["es-ES"];
  winTarget.emit("focus");
  assert.equal(posted.slice(beforeLang).filter((m) => m instanceof ArrayBuffer && new Uint8Array(m)[0] === 12).length, 2);
  currentLocale = "de-DE";
  win.navigator.languages = ["de-DE"];
  doc.visibilityState = "visible";
  docTarget.emit("visibilitychange");
  assert.equal(posted.slice(beforeLang).filter((m) => m instanceof ArrayBuffer && new Uint8Array(m)[0] === 12).length, 3);

  ctrl.finalize(0, "");
  assert.equal(docTarget.listenerCount("paste"), 0);

  // 3. Worker: pendingPrefs merges MsgAppearance(7), edgeQueue[0]=paste blocks until setClipboardHandler,
  //    K=4 clipResult fairness, clipResultQueue overload placeholder, Transferable validation.
  const wPosted = [];
  const rt = createWorkerRuntime({
    post: (msg, transfer) => wPosted.push({ msg, transfer }),
    globalObj: {},
  });
  const prefsRecv = [];
  const clipRecv = [];
  rt.enqueueMessage(encodeSystemPrefs(0x1f, 1.0)); // dark+motion+hc+fc+rt
  rt.enqueueMessage(encodeAppearance(true, true));   // covers true ternary branches
  rt.enqueueMessage(encodeAppearance(false, false)); // merges bit0..1, keeps bit2..4 (0x1c)
  rt.enqueueMessage(encodeLocale({ regionalFormat: "en-US", languages: ["en-US"] }));
  rt.enqueueStructuredMessage({ type: "paste", seq: 1, sessionGen: 0, policyGen: 0, async: false, text: "p", html: "", urls: [], imageType: "", imageBytes: null });
  rt.enqueueMessage(encodeFocus(true));
  rt.host.attach((u8) => prefsRecv.push(new Uint8Array(u8)), () => {});
  await flushMicrotasks();
  assert.equal(prefsRecv[0][0], 11);
  assert.equal(prefsRecv[0][1], 0x1c); // bit2..4 preserved!
  assert.equal(prefsRecv[1][0], 12);
  // edgeQueue[0] is paste -> Focus(true) MUST wait behind paste until setClipboardHandler!
  assert.equal(prefsRecv.length, 2);
  rt.host.setClipboardHandler((m) => clipRecv.push(m));
  await flushMicrotasks();
  assert.equal(clipRecv[0].type, "paste");
  assert.equal(prefsRecv[2][0], 5); // Focus delivered strictly after paste!

  // Empty text paste with hasText: true is accounted with CLIP_PLACEHOLDER_BYTES;
  // invalid non-boolean hasText on paste is dropped; invalid non-boolean hasText on clipboardReadResult degrades to placeholder.
  rt.enqueueStructuredMessage({ type: "paste", seq: 2, sessionGen: 0, policyGen: 0, async: false, hasText: "bad", text: "drop" });
  rt.enqueueStructuredMessage({ type: "paste", seq: 3, sessionGen: 0, policyGen: 0, async: false, hasText: true, text: "", html: "", urls: [], imageType: "", imageBytes: null });
  await flushMicrotasks();
  assert.equal(clipRecv.some((m) => m.type === "paste" && m.seq === 2), false);
  const emptyPasteRecv = clipRecv.find((m) => m.type === "paste" && m.seq === 3);
  assert.ok(emptyPasteRecv && emptyPasteRecv.hasText === true && emptyPasteRecv.text === "");

  // Overload placeholder on clipResultQueue (64 normal + 1 overflow).
  for (let i = 0; i < 64; i += 1) {
    rt.enqueueStructuredMessage({ type: "clipboardReadResult", reqID: i + 1, errCode: 0, text: "x" });
  }
  rt.enqueueStructuredMessage({ type: "clipboardReadResult", reqID: 999, errCode: 0, text: "overflow" });
  rt.enqueueStructuredMessage({ type: "clipboardReadResult", reqID: 1000, errCode: "bad" });
  rt.enqueueStructuredMessage({ type: "clipboardReadResult", reqID: 1001, errCode: 0, hasText: "bad", text: "x" });
  await flushMicrotasks();
  const r999 = clipRecv.find((m) => m.reqID === 999);
  const r1000 = clipRecv.find((m) => m.reqID === 1000);
  const r1001 = clipRecv.find((m) => m.reqID === 1001);
  assert.equal(r999.errCode, 2);
  assert.equal(r1000.errCode, 1);
  assert.equal(r1001.errCode, 1);
  assert.equal(r1001.hasText, false);

  // Transferable: real WebAssembly.Memory backing buffer and subarray view MUST be copied before transfer.
  const wMemPosts = [];
  const wasmMem = new WebAssembly.Memory({ initial: 1 });
  const rtMem = createWorkerRuntime({
    post: (msg, transfer) => wMemPosts.push({ msg, transfer }),
    globalObj: {},
  });
  void rtMem.runInstance({
    canvas: {},
    state: {},
    goInst: { exited: false, _scheduledTimeouts: new Map(), _resolveExitPromise() {}, exit() {}, _resume() {}, run() { return new Promise(() => {}); } },
    wasmInst: { exports: { mem: wasmMem } },
  });
  const memView = new Uint8Array(wasmMem.buffer, 0, 8);
  memView.set([1, 2, 3, 4, 5, 6, 7, 8]);
  const backing = new Uint8Array([10, 20, 30, 40]);
  const sub = backing.subarray(1, 3);
  rtMem.host.writeClipboard(1, { hasText: true, text: "t", html: "", pngBytes: memView, customEntries: [{ mime: "application/x-t", bytes: sub }] });
  rtMem.host.clearClipboard(2);
  rtMem.host.readClipboard(3, 1);
  const wWrite = wMemPosts.find((x) => x.msg.type === "writeClipboard");
  assert.equal(wWrite.transfer.length, 2);
  assert.notEqual(wWrite.transfer[0], wasmMem.buffer);
  assert.notEqual(wWrite.transfer[1], backing.buffer);
  assert.equal(wWrite.transfer[0].byteLength, 8);
  assert.equal(wWrite.transfer[1].byteLength, 2);

  // Worker K=4 fairness: 6 clipResults + 1 pendingPrefs must yield to pendingPrefs after 4 clipResults.
  const fairOrder = [];
  const rtFair = createWorkerRuntime({ post: () => {}, globalObj: {} });
  rtFair.enqueueMessage(encodeSystemPrefs(0x01, 1.0));
  for (let i = 0; i < 6; i += 1) {
    rtFair.enqueueStructuredMessage({ type: "clipboardReadResult", reqID: i + 1, errCode: 0, text: "f" });
  }
  rtFair.host.setClipboardHandler((m) => fairOrder.push(`clip:${m.reqID}`));
  rtFair.host.attach((u8) => fairOrder.push(`ctrl:${new Uint8Array(u8)[0]}`), () => {});
  await flushMicrotasks();
  assert.equal(fairOrder[4], "ctrl:11");
  assert.equal(fairOrder.length, 7);
}

function testRealTimerSubprocess() {
  const goroot = execFileSync("go", ["env", "GOROOT"], { encoding: "utf8" }).trim();
  const wasmExecPath = path.join(goroot, "lib/wasm/wasm_exec.js");
  const script = `
    import { pathToFileURL } from "node:url";
    await import(${JSON.stringify(pathToFileURL(wasmExecPath).href)});
    const { createWorkerRuntime } = await import(${JSON.stringify(workerURL)});
    const go = new globalThis.Go();
    const posted = [];
    const rt = createWorkerRuntime({ post: (m) => posted.push(m), globalObj: {} });
    let resumeCalled = 0;
    const fakeInst = {
      exports: {
        mem: new WebAssembly.Memory({ initial: 1 }),
        run() {},
        resume() {
          resumeCalled += 1;
          go._scheduledTimeouts.clear();
        },
      },
    };
    go._inst = fakeInst;
    go.run = () => new Promise(() => {});
    rt.runInstance({ canvas: {}, state: {}, goInst: go, wasmInst: fakeInst });
    const id = 1;
    go._scheduledTimeouts.set(id, setTimeout(() => {
      go._resume();
      const st = rt.getState();
      if (
        resumeCalled !== 1 ||
        !st.hostDisposed ||
        st.terminalSent ||
        go.exited ||
        posted.length !== 0 ||
        go._scheduledTimeouts.has(id)
      ) {
        console.error("BAD_STATE", { resumeCalled, st, exited: go.exited, postedLen: posted.length });
        process.exit(9);
      }
      console.log("SUBPROC_TIMER_OK");
      process.exit(0);
    }, 10));
    rt.host.dispose();
  `;
  const out = execFileSync(process.execPath, ["--input-type=module", "-e", script], {
    encoding: "utf8",
    timeout: 5000,
  });
  assert.match(out, /SUBPROC_TIMER_OK/);

  const trapScript = `
    import { pathToFileURL } from "node:url";
    await import(${JSON.stringify(pathToFileURL(wasmExecPath).href)});
    const { createWorkerRuntime } = await import(${JSON.stringify(workerURL)});
    const go = new globalThis.Go();
    const posted = [];
    const rt = createWorkerRuntime({ post: (m) => posted.push(m), globalObj: {} });
    const fakeInst = {
      exports: {
        mem: new WebAssembly.Memory({ initial: 1 }),
        run() {},
        resume() { throw new Error("synthetic resume trap"); },
      },
    };
    go._inst = fakeInst;
    go.run = () => new Promise(() => {});
    rt.runInstance({ canvas: {}, state: {}, goInst: go, wasmInst: fakeInst });
    go._scheduledTimeouts.set(1, setTimeout(() => {
      go._resume();
      const st = rt.getState();
      if (st.terminalSent && posted.length === 1 && posted[0].code === 1) {
        process.exit(42);
      }
      console.log("SUBPROC_TIMER_OK");
      process.exit(0);
    }, 10));
    rt.host.dispose();
  `;
  let failedAsExpected = false;
  try {
    execFileSync(process.execPath, ["--input-type=module", "-e", trapScript], {
      encoding: "utf8",
      timeout: 5000,
      stdio: ["ignore", "pipe", "pipe"],
    });
  } catch (err) {
    failedAsExpected = err.status === 42 && !String(err.stdout || "").includes("SUBPROC_TIMER_OK");
  }
  assert.equal(failedAsExpected, true, "negative control subprocess must exit 42 without SUBPROC_TIMER_OK");
}

function findBalancedBlock(src, anchorIdx, anchorLen) {
  const openIdx =
    anchorLen > 0 && src[anchorIdx + anchorLen - 1] === "{"
      ? anchorIdx + anchorLen - 1
      : src.indexOf("{", anchorIdx);
  assert.ok(openIdx >= 0 && openIdx <= anchorIdx + anchorLen + 4, `no opening brace for scope at ${anchorIdx}`);
  let depth = 0;
  for (let i = openIdx; i < src.length; i += 1) {
    const ch = src[i];
    if (ch === "{") depth += 1;
    else if (ch === "}") {
      depth -= 1;
      if (depth === 0) return [openIdx, i + 1];
    }
  }
  assert.fail(`unbalanced block starting at ${openIdx}`);
}

function flattenRanges(scriptCov) {
  const all = [];
  for (const fn of scriptCov.functions) {
    for (const r of fn.ranges) {
      if (r.endOffset > r.startOffset) all.push(r);
    }
  }
  return all;
}

function innermostCountAt(ranges, pos) {
  let best = null;
  let bestSpan = Infinity;
  for (const r of ranges) {
    if (r.startOffset <= pos && pos < r.endOffset) {
      const span = r.endOffset - r.startOffset;
      if (span <= bestSpan) {
        bestSpan = span;
        best = r;
      }
    }
  }
  return best ? best.count : 0;
}

function assertHit(scriptCov, fileSource, label, snippet, scopeAnchor, innerTarget = null) {
  const firstScope = fileSource.indexOf(scopeAnchor);
  assert.ok(firstScope >= 0, `scopeAnchor not found for ${label}: ${scopeAnchor}`);
  assert.equal(
    fileSource.indexOf(scopeAnchor, firstScope + 1),
    -1,
    `scopeAnchor is not globally unique for ${label}: ${scopeAnchor}`,
  );
  const [blockStart, blockEnd] = findBalancedBlock(fileSource, firstScope, scopeAnchor.length);
  const scopeText = fileSource.slice(blockStart, blockEnd);
  const relIdx = scopeText.indexOf(snippet);
  assert.ok(relIdx >= 0, `snippet not found in scope for ${label}: ${snippet}`);
  assert.equal(
    scopeText.indexOf(snippet, relIdx + 1),
    -1,
    `snippet is not unique in scope for ${label}: ${snippet}`,
  );

  let idx = blockStart + relIdx;
  let end = idx + snippet.length;
  if (innerTarget !== null) {
    const innerRel = snippet.indexOf(innerTarget);
    assert.ok(innerRel >= 0, `innerTarget not found in snippet for ${label}: ${innerTarget}`);
    idx += innerRel;
    end = idx + innerTarget.length;
  }

  const ranges = flattenRanges(scriptCov);
  const pts = new Set([idx, end]);
  for (const r of ranges) {
    if (r.startOffset > idx && r.startOffset < end) pts.add(r.startOffset);
    if (r.endOffset > idx && r.endOffset < end) pts.add(r.endOffset);
  }
  const sorted = [...pts].sort((a, b) => a - b);
  assert.ok(sorted.length >= 2, `empty coverage interval for ${label}`);

  let minCount = Infinity;
  for (let i = 0; i < sorted.length - 1; i += 1) {
    const segStart = sorted[i];
    const segEnd = sorted[i + 1];
    if (segEnd <= segStart) continue;
    const mid = Math.floor((segStart + segEnd) / 2);
    const c = innermostCountAt(ranges, mid);
    assert.ok(c > 0, `D3612 coverage miss for ${label} at [${segStart}, ${segEnd}) (innermost count=${c}): ${snippet}`);
    if (c < minCount) minCount = c;
  }
  assert.ok(Number.isFinite(minCount) && minCount > 0, `D3612 coverage miss for ${label}`);
  return minCount;
}

const useExternalV8Cov = Boolean(process.env.NODE_V8_COVERAGE);

async function testAssertHitRejectsDeadInnerBranch() {
  const src = `function synthetic(flag) { if (flag) { return 1; } return null; }`;
  const fakeCov = {
    functions: [{
      ranges: [
        { startOffset: 0, endOffset: src.length, count: 5 },
        { startOffset: src.indexOf("return null;"), endOffset: src.indexOf("return null;") + 12, count: 0 },
      ],
    }],
  };
  assert.throws(
    () => assertHit(fakeCov, src, "synthetic:dead_branch", "return null;", "function synthetic(flag) {"),
    /D3612 coverage miss/,
  );

  if (useExternalV8Cov) return;
  const deadSrc = `export function liveDead(flag) { if (flag) { return 1; } return null; }\n`;
  const deadURL = "data:text/javascript;base64," + Buffer.from(deadSrc).toString("base64");
  const session = new inspector.Session();
  session.connect();
  const postIns = (m, p) => new Promise((res, rej) => session.post(m, p, (e, r) => (e ? rej(e) : res(r))));
  await postIns("Profiler.enable");
  await postIns("Profiler.startPreciseCoverage", { callCount: true, detailed: true });
  const deadMod = await import(deadURL);
  assert.equal(deadMod.liveDead(true), 1);
  const { result } = await postIns("Profiler.takePreciseCoverage");
  await postIns("Profiler.stopPreciseCoverage");
  session.disconnect();
  const deadCov = result.find((s) => s.url === deadURL);
  assert.ok(deadCov, "missing coverage entry for synthetic V8 negative test");
  assert.throws(
    () => assertHit(deadCov, deadSrc, "v8:dead_branch", "return null;", "export function liveDead(flag) {"),
    /D3612 coverage miss/,
  );
}

async function testTextBridgeDualPaths(mod) {
  const { createHostController } = mod;

  // Path A: Chromium EditContext backend.
  class FakeDOMRect {
    constructor(x, y, width, height) {
      this.x = x;
      this.y = y;
      this.width = width;
      this.height = height;
    }
  }
  const createdECs = [];
  const createdHosts = [];
  class FakeEditContext {
    constructor(init = {}) {
      this.text = init.text ?? "";
      this.selectionStart = init.selectionStart ?? 0;
      this.selectionEnd = init.selectionEnd ?? 0;
      this.controlBounds = null;
      this.selectionBounds = null;
      this._target = makeFakeTarget();
      createdECs.push(this);
    }
    updateText(start, end, text) {
      this.text = this.text.slice(0, start) + text + this.text.slice(end);
    }
    updateSelection(start, end) {
      this.selectionStart = start;
      this.selectionEnd = end;
    }
    updateControlBounds(rect) { this.controlBounds = rect; }
    updateSelectionBounds(rect) { this.selectionBounds = rect; }
    addEventListener(type, fn, opts) { this._target.addEventListener(type, fn, opts); }
    emit(type, ev = {}) { this._target.emit(type, ev); }
  }

  const winTarget = makeFakeTarget();
  const docTarget = makeFakeTarget();
  const body1 = makeFakeElement("body");
  const canvas = makeFakeElement("canvas");
  canvas._rect = { left: 10, top: 20, width: 640, height: 480 };
  canvas.editContext = null;
  canvas.focus = () => { canvas.focused = true; doc.activeElement = canvas; };
  body1.appendChild(canvas);
  const doc = {
    body: body1,
    activeElement: canvas,
    visibilityState: "visible",
    hasFocus: () => true,
    addEventListener: docTarget.addEventListener.bind(docTarget),
    createElement(tag) {
      const el = makeFakeElement(tag);
      if (tag === "div") {
        el.editContext = null;
        el.focus = () => { el.focused = true; doc.activeElement = el; };
        createdHosts.push(el);
      }
      return el;
    },
  };
  const win = {
    innerWidth: 640,
    innerHeight: 480,
    devicePixelRatio: 1,
    DOMRect: FakeDOMRect,
    EditContext: FakeEditContext,
    matchMedia: () => null,
    addEventListener: winTarget.addEventListener.bind(winTarget),
  };
  const posted = [];
  let workerRef = null;
  const ctrl = createHostController({
    win, doc, canvas, container: body1, isMac: true, createResizeObserver: null,
    createWorker: () => {
      workerRef = { onmessage: null, onerror: null, postMessage(d) { posted.push(d); }, terminate() {} };
      return workerRef;
    },
  });
  ctrl.start();
  assert.equal(ctrl.getState().textBridgeBackend, "editcontext");
  workerRef.onmessage({ data: { type: "setVisible", visible: true } });

  // Stale gen <= 0 ignored; active gen=1 attaches EditContext to sibling <div> (canvas.editContext stays null).
  workerRef.onmessage({ data: { type: "setTextInput", active: true, multiline: false, sessionGen: 0, x: 0, y: 0, w: 10, h: 10, caretX: 0, caretY: 0, caretH: 0 } });
  workerRef.onmessage({ data: { type: "setTextInput", active: true, multiline: false, sessionGen: 1, x: 5, y: 6, w: 100, h: 30, caretX: 0, caretY: 0, caretH: 0 } });
  assert.equal(createdECs.length, 1);
  const ecHost1 = createdHosts[0];
  assert.equal(canvas.editContext, null);
  assert.equal(ecHost1.editContext, createdECs[0]);
  assert.equal(ecHost1.parentNode, canvas.parentNode);
  assert.equal(ecHost1.className, "ambi-edit-host");
  assert.equal(ecHost1.hasAttribute("aria-hidden"), false);
  assert.equal(doc.activeElement, ecHost1);
  assert.ok(createdECs[0].controlBounds instanceof FakeDOMRect);
  assert.equal(createdECs[0].selectionBounds.width, 100); // CaretH <= 0 falls back to field rect
  assert.equal(ecHost1.style.left, "15px");
  assert.equal(ecHost1.style.width, "100px");

  // Same-gen caret update refreshes DOMRect selectionBounds to caret while keeping
  // State B sibling host CSS aligned with the textbox control rect (P1-2).
  workerRef.onmessage({ data: { type: "setTextInput", active: true, multiline: false, sessionGen: 1, x: 5, y: 6, w: 100, h: 30, caretX: 12, caretY: 8, caretH: 18 } });
  assert.equal(createdECs.length, 1);
  assert.equal(createdECs[0].selectionBounds.x, 22);
  assert.equal(createdECs[0].selectionBounds.width, 1);
  assert.equal(ecHost1.style.left, "15px");
  assert.equal(ecHost1.style.width, "100px");

  // R2 P2-1 & R3 P2-2: negative control coordinates clip strictly to the canvas visible rect,
  // and completely off-screen canvases clamp cleanly inside the viewport without out-of-bounds origins.
  canvas._rect = { left: 10, top: 20, width: 640, height: 480 };
  workerRef.onmessage({ data: { type: "setTextInput", active: true, multiline: false, sessionGen: 1, x: -15, y: -10, w: 100, h: 30, caretX: 5, caretY: 5, caretH: 18 } });
  assert.equal(ecHost1.style.left, "10px");
  assert.equal(ecHost1.style.top, "20px");
  assert.equal(ecHost1.style.width, "85px");
  assert.equal(ecHost1.style.height, "20px");
  canvas._rect = { left: 800, top: 600, width: 400, height: 300 };
  workerRef.onmessage({ data: { type: "setTextInput", active: true, multiline: false, sessionGen: 1, x: 5, y: 6, w: 100, h: 30, caretX: 12, caretY: 8, caretH: 18 } });
  assert.equal(ecHost1.style.left, "639px");
  assert.equal(ecHost1.style.top, "479px");
  assert.equal(ecHost1.style.width, "1px");
  assert.equal(ecHost1.style.height, "1px");
  canvas._rect = { left: -500, top: -400, width: 200, height: 200 };
  workerRef.onmessage({ data: { type: "setTextInput", active: true, multiline: false, sessionGen: 1, x: 5, y: 6, w: 100, h: 30, caretX: 12, caretY: 8, caretH: 18 } });
  assert.equal(ecHost1.style.left, "0px");
  assert.equal(ecHost1.style.top, "0px");
  assert.equal(ecHost1.style.width, "1px");
  assert.equal(ecHost1.style.height, "1px");

  // Restore positive control rect for subsequent bounds/resize assertions.
  canvas._rect = { left: 10, top: 20, width: 640, height: 480 };
  workerRef.onmessage({ data: { type: "setTextInput", active: true, multiline: false, sessionGen: 1, x: 5, y: 6, w: 100, h: 30, caretX: 12, caretY: 8, caretH: 18 } });
  // Resize refreshes bounds using single-direction lastSnap cache.
  canvas._rect = { left: 20, top: 30, width: 700, height: 480 };
  ctrl.handleResize();
  assert.equal(createdECs[0].selectionBounds.x, 32);
  assert.equal(ecHost1.style.left, "25px");
  assert.equal(ecHost1.style.width, "100px");

  // Composition: start -> textupdate (including surrogate mid-clamp & 60 KiB cap) -> commit -> cancel.
  const ec1 = createdECs[0];
  const beforeComp = posted.length;
  ec1.emit("compositionstart", {});
  ec1.text = "你😀";
  ec1.emit("textupdate", { selectionEnd: 2, timeStamp: 10 }); // mid-surrogate clamps to 1
  const preDV = new DataView(posted[beforeComp]);
  assert.equal(preDV.getUint8(0), 9);
  assert.equal(preDV.getUint32(4, true), 1);
  ec1.text = "你好";
  ec1.emit("compositionend", { timeStamp: 12 });
  assert.equal(ec1.text, "");
  assert.equal(new Uint8Array(posted[beforeComp + 1])[0], 10);
  ec1.emit("compositionstart", {});
  ec1.text = "";
  ec1.emit("compositionend", { timeStamp: 14 });
  assert.equal(new Uint8Array(posted[beforeComp + 2])[0], 9);

  // Composing keydown records physical code and suppresses trailing non-composing keyup.
  const beforeCompKey = posted.length;
  winTarget.emit("keydown", makePreventableEvent({ key: "Enter", code: "Enter", keyCode: 229, target: ecHost1, timeStamp: 20 }));
  assert.equal(posted.length, beforeCompKey);
  winTarget.emit("keyup", makePreventableEvent({ key: "Enter", code: "Enter", keyCode: 13, target: ecHost1, timeStamp: 21 }));
  assert.equal(posted.length, beforeCompKey);

  // If a composing keyup was dropped, a subsequent non-composing keydown on the
  // same physical code invalidates the stale suppression entry so keyup passes.
  winTarget.emit("keydown", makePreventableEvent({ key: "Enter", code: "Enter", keyCode: 229, target: ecHost1, timeStamp: 22 }));
  const beforeFreshEnter = posted.length;
  winTarget.emit("keydown", makePreventableEvent({ key: "Enter", code: "Enter", keyCode: 13, target: ecHost1, timeStamp: 23 }));
  winTarget.emit("keyup", makePreventableEvent({ key: "Enter", code: "Enter", keyCode: 13, target: ecHost1, timeStamp: 24 }));
  assert.equal(posted.length - beforeFreshEnter, 2);

  // 60 KiB preedit truncation clamps selectionEnd onto a valid UTF-16 codepoint boundary.
  const beforeBigPre = posted.length;
  ec1.emit("compositionstart", {});
  ec1.text = "😀".repeat(20000);
  ec1.emit("textupdate", { selectionEnd: 50000, timeStamp: 24.5 });
  const bigPreDV = new DataView(posted[beforeBigPre]);
  assert.equal(bigPreDV.getUint16(2, true), 61440);
  assert.equal(bigPreDV.getUint32(4, true), 30720);
  ec1.emit("compositionend", { timeStamp: 24.6 });

  // Non-composing bridge key pairs keySeq with textupdate commit and clears empty slot.
  // Empty non-composing textupdate must not consume pendingKeySeq.
  const beforePlain = posted.length;
  winTarget.emit("keydown", makePreventableEvent({ key: "a", code: "KeyA", target: ecHost1, timeStamp: 25 }));
  const keyDV = new DataView(posted[beforePlain]);
  const seq = keyDV.getUint16(6, true);
  assert.equal(keyDV.getUint8(1) & 0x20, 0x20);
  assert.ok(seq >= 1);
  ec1.text = "";
  ec1.emit("textupdate", { timeStamp: 25.5 });
  assert.equal(ctrl.getState().pendingKeySeq, seq);
  ec1.text = "a";
  ec1.emit("textupdate", { timeStamp: 26 });
  const comDV = new DataView(posted[beforePlain + 1]);
  assert.equal(comDV.getUint8(0), 10);
  assert.equal(comDV.getUint16(4, true), seq);
  assert.equal(ec1.text, "");

  // When activeElement drifts to doc.body while EditContext stays active, keydown must
  // NOT emit KEY_FLAG_TEXT_BRIDGE_ACTIVE and Space must still preventDefault().
  doc.activeElement = doc.body;
  const beforeBodyKey = posted.length;
  winTarget.emit("keydown", makePreventableEvent({ key: "a", code: "KeyA", target: doc.body, timeStamp: 26.2 }));
  const bodyADv = new DataView(posted[beforeBodyKey]);
  assert.equal(bodyADv.getUint8(1) & 0x20, 0);
  assert.equal(bodyADv.getUint16(6, true), 0);
  const bodySpace = makePreventableEvent({ key: " ", code: "Space", target: doc.body, timeStamp: 26.3 });
  winTarget.emit("keydown", bodySpace);
  assert.equal(bodySpace.defaultPrevented, true);
  doc.activeElement = ecHost1;

  // pendingKeySeq cleanup boundaries:
  // - unrelated named keyup does not clear pendingKeySeq
  // - isolated modifier keydown does not clear pendingKeySeq
  // - non-modifier non-bridge keydown clears pendingKeySeq
  // - empty-code keyup clears empty-code pendingKeySeq
  winTarget.emit("keydown", makePreventableEvent({ key: "b", code: "KeyB", target: ecHost1, timeStamp: 27 }));
  const pendingB = ctrl.getState().pendingKeySeq;
  assert.ok(pendingB >= 1);
  winTarget.emit("keyup", makePreventableEvent({ key: "z", code: "KeyZ", target: ecHost1, timeStamp: 27.1 }));
  assert.equal(ctrl.getState().pendingKeySeq, pendingB);
  winTarget.emit("keydown", makePreventableEvent({ key: "Shift", code: "ShiftLeft", shiftKey: true, target: ecHost1, timeStamp: 27.2 }));
  assert.equal(ctrl.getState().pendingKeySeq, pendingB);
  winTarget.emit("keydown", makePreventableEvent({ key: "ArrowLeft", code: "ArrowLeft", target: ecHost1, timeStamp: 27.3 }));
  assert.equal(ctrl.getState().pendingKeySeq, 0);
  winTarget.emit("keydown", makePreventableEvent({ key: "c", code: "", target: ecHost1, timeStamp: 27.4 }));
  assert.ok(ctrl.getState().pendingKeySeq >= 1);
  winTarget.emit("keyup", makePreventableEvent({ key: "c", code: "", target: ecHost1, timeStamp: 27.5 }));
  assert.equal(ctrl.getState().pendingKeySeq, 0);

  // nextKeySeq wraps cleanly from 65535 -> 1 (never 0).
  let prevSeq = ctrl.getState().pendingKeySeq;
  for (let i = 0; i < 65536; i += 1) {
    winTarget.emit("keydown", makePreventableEvent({ key: "a", code: "KeyA", target: ecHost1, timeStamp: 28 }));
    const curSeq = ctrl.getState().pendingKeySeq;
    assert.ok(curSeq >= 1 && curSeq <= 65535);
    if (prevSeq === 65535) {
      assert.equal(curSeq, 1);
      break;
    }
    prevSeq = curSeq;
  }
  assert.equal(prevSeq, 65535);

  // Cross-sessionGen rebuild clears old EditContext plaintext/selection, aborts listeners, and creates a new host.
  ec1.text = "secret-ec1";
  ec1.selectionStart = 3;
  ec1.selectionEnd = 6;
  workerRef.onmessage({ data: { type: "setTextInput", active: true, multiline: true, sessionGen: 2, x: 1, y: 2, w: 50, h: 40, caretX: 1, caretY: 2, caretH: 20 } });
  assert.equal(createdECs.length, 2);
  assert.equal(ec1.text, "");
  assert.equal(ec1.selectionStart, 0);
  assert.equal(ec1.selectionEnd, 0);
  assert.equal(ecHost1.editContext, null);
  assert.equal(ecHost1.removed, true);
  assert.equal(doc.activeElement, createdHosts[1]);
  const beforeOldEv = posted.length;
  ec1.text = "stale";
  ec1.emit("compositionend", { timeStamp: 30 });
  assert.equal(posted.length, beforeOldEv);

  // pageSuspended ignores active setTextInput snapshots.
  winTarget.emit("pagehide", { persisted: true });
  assert.equal(createdHosts[1].editContext, null);
  assert.equal(createdECs[1].text, "");
  workerRef.onmessage({ data: { type: "setTextInput", active: true, multiline: false, sessionGen: 4, x: 0, y: 0, w: 10, h: 10, caretX: 0, caretY: 0, caretH: 0 } });
  assert.equal(ctrl.getState().hasEditHost, false);
  winTarget.emit("pageshow", { persisted: true });

  // Reactivate on gen=3, put text, then deactivate clears text/selection and removes host; stale gen < 3 ignored.
  workerRef.onmessage({ data: { type: "setTextInput", active: true, multiline: true, sessionGen: 3, x: 1, y: 2, w: 50, h: 40, caretX: 1, caretY: 2, caretH: 20 } });
  const ec3 = createdECs[2];
  const ecHost3 = createdHosts[2];
  ec3.text = "bye-secret";
  ec3.selectionStart = 2;
  ec3.selectionEnd = 5;
  workerRef.onmessage({ data: { type: "setTextInput", active: true, multiline: true, sessionGen: 1, x: 0, y: 0, w: 10, h: 10, caretX: 0, caretY: 0, caretH: 0 } });
  assert.equal(ctrl.getState().textBridgeSessionGen, 3);
  workerRef.onmessage({ data: { type: "setTextInput", active: false, multiline: false, sessionGen: 4, x: 0, y: 0, w: 0, h: 0, caretX: 0, caretY: 0, caretH: 0 } });
  assert.equal(ecHost3.editContext, null);
  assert.equal(ecHost3.removed, true);
  assert.equal(ec3.text, "");
  assert.equal(ec3.selectionStart, 0);
  assert.equal(ec3.selectionEnd, 0);
  assert.equal(ctrl.getState().textBridgeActive, false);
  assert.equal(ctrl.getState().hasEditHost, false);
  ctrl.finalize(0, "");

  // Path B: State C-2 (<input type="text"> single-line / <textarea> multiline) rebuilt per sessionGen with AbortController and allowlist.
  const body2 = makeFakeElement("body");
  const canvas2 = makeFakeElement("canvas");
  canvas2._rect = { left: 0, top: 0, width: 640, height: 480 };
  body2.appendChild(canvas2);
  const doc2Target = makeFakeTarget();
  const win2Target = makeFakeTarget();
  const createdC2 = [];
  const doc2 = {
    body: body2,
    activeElement: canvas2,
    visibilityState: "visible",
    hasFocus: () => true,
    addEventListener: doc2Target.addEventListener.bind(doc2Target),
    createElement(tag) {
      const el = makeFakeElement(tag);
      if (tag === "textarea" || tag === "input") {
        el.value = "";
        el.disabled = false;
        el.focus = () => { el.focused = true; doc2.activeElement = el; };
        createdC2.push(el);
      }
      return el;
    },
  };
  canvas2.focus = () => { canvas2.focused = true; doc2.activeElement = canvas2; };
  const win2 = {
    innerWidth: 640, innerHeight: 480, devicePixelRatio: 1,
    EditContext: FakeEditContext,
    matchMedia: () => null,
    addEventListener: win2Target.addEventListener.bind(win2Target),
  };
  const posted2 = [];
  let worker2 = null;
  const ctrl2 = createHostController({
    win: win2, doc: doc2, canvas: canvas2, container: body2, isMac: false, forceTextarea: true, createResizeObserver: null,
    createWorker: () => {
      worker2 = { onmessage: null, onerror: null, postMessage(d) { posted2.push(d); }, terminate() {} };
      return worker2;
    },
  });
  ctrl2.start();
  assert.equal(ctrl2.getState().textBridgeBackend, "textarea");
  worker2.onmessage({ data: { type: "setVisible", visible: true } });
  worker2.onmessage({ data: { type: "setTextInput", active: true, multiline: false, sessionGen: 1, x: 10, y: 15, w: 120, h: 32, caretX: 12, caretY: 18, caretH: 20 } });
  const ta1 = createdC2[0];
  assert.equal(ta1.tagName, "INPUT");
  assert.equal(ta1.type, "text");
  assert.equal(ta1.hasAttribute("aria-hidden"), false);
  assert.equal(doc2.activeElement, ta1);
  assert.equal(ctrl2.getState().hasEditHost, true);
  assert.equal(ctrl2.getState().editHostTag, "input");
  assert.equal(ta1.enterKeyHint, "done");

  // canvas mousedown and pointerdown while editHost focused do not steal focus.
  const md = makePreventableEvent({ button: 0 });
  canvas2.emit("mousedown", md);
  assert.equal(md.defaultPrevented, true);
  canvas2.emit("pointerdown", { pointerId: 1, pointerType: "mouse", button: 0, buttons: 1, clientX: 20, clientY: 20, timeStamp: 5 });
  assert.equal(doc2.activeElement, ta1);
  canvas2.emit("pointerup", { pointerId: 1, pointerType: "mouse", button: 0, buttons: 0, clientX: 20, clientY: 20, timeStamp: 6 });

  // When activeElement drifts to body2 while editHost stays active, keydown must
  // NOT emit KEY_FLAG_TEXT_BRIDGE_ACTIVE and Space must preventDefault().
  doc2.activeElement = body2;
  const beforeBodyTA = posted2.length;
  win2Target.emit("keydown", makePreventableEvent({ key: "a", code: "KeyA", target: body2, timeStamp: 6.2 }));
  assert.equal(new DataView(posted2[beforeBodyTA]).getUint8(1) & 0x20, 0);
  const bodySpaceTA = makePreventableEvent({ key: " ", code: "Space", target: body2, timeStamp: 6.3 });
  win2Target.emit("keydown", bodySpaceTA);
  assert.equal(bodySpaceTA.defaultPrevented, true);

  // focusin(target: canvas2) while editHost bridge is active redirects focus back to ta1.
  doc2.activeElement = canvas2;
  doc2Target.emit("focusin", { target: canvas2 });
  assert.equal(doc2.activeElement, ta1);

  // beforeinput allowlist: all 6 allowed types + empty inputType pass; deleteContentBackward prevented when !composing.
  for (const okType of [
    "",
    "insertText",
    "insertCompositionText",
    "insertReplacementText",
    "insertFromComposition",
    "deleteCompositionText",
    "insertFromDictation",
  ]) {
    const allowBI = makePreventableEvent({ inputType: okType, isComposing: false });
    ta1.emit("beforeinput", allowBI);
    assert.equal(allowBI.defaultPrevented, false, `inputType=${okType}`);
  }
  const blockBI = makePreventableEvent({ inputType: "deleteContentBackward", isComposing: false });
  ta1.emit("beforeinput", blockBI);
  assert.equal(blockBI.defaultPrevented, true);

  // Composition on editHost never writes value during compositionupdate; composing input syncs mid-caret.
  const beforeTA = posted2.length;
  ta1.emit("compositionstart", {});
  ta1.emit("compositionupdate", { data: "zhong", timeStamp: 10 });
  assert.equal(new Uint8Array(posted2[beforeTA])[0], 9);
  ta1.value = "nihao";
  ta1.selectionEnd = 2;
  ta1.emit("input", { isComposing: true, inputType: "insertCompositionText", timeStamp: 10.5 });
  const midPreDV = new DataView(posted2[beforeTA + 1]);
  assert.equal(midPreDV.getUint8(0), 9);
  assert.equal(midPreDV.getUint32(4, true), 2);
  ta1.value = "中";
  ta1.emit("compositionend", { timeStamp: 11 });
  assert.equal(ta1.value, "");
  assert.equal(new Uint8Array(posted2[beforeTA + 2])[0], 10);
  ta1.emit("compositionstart", {});
  ta1.value = "";
  ta1.emit("compositionend", { timeStamp: 12 });
  assert.equal(new Uint8Array(posted2[beforeTA + 3])[0], 9);

  // Non-composing input pairs pendingKeySeq and clears ta.value.
  const beforeTAInput = posted2.length;
  win2Target.emit("keydown", makePreventableEvent({ key: "x", code: "KeyX", target: ta1, timeStamp: 15 }));
  ta1.value = "x";
  ta1.emit("input", { isComposing: false, timeStamp: 16 });
  assert.equal(ta1.value, "");
  assert.equal(new Uint8Array(posted2[beforeTAInput + 1])[0], 10);

  // Cross-sessionGen rebuild focuses ta2 (<textarea>, multiline enterKeyHint="enter") before disabling/removing ta1; ta1 late events ignored.
  worker2.onmessage({ data: { type: "setTextInput", active: true, multiline: true, sessionGen: 2, x: 5, y: 5, w: 80, h: 40, caretX: 5, caretY: 5, caretH: 20 } });
  const ta2 = createdC2[1];
  assert.equal(ta2.tagName, "TEXTAREA");
  assert.equal(doc2.activeElement, ta2);
  assert.equal(ctrl2.getState().editHostTag, "textarea");
  assert.equal(ta2.enterKeyHint, "enter");
  assert.equal(ta1.disabled, true);
  assert.equal(ta1.removed, true);
  const beforeLate = posted2.length;
  ta1.value = "ghost";
  ta1.emit("input", { isComposing: false, timeStamp: 20 });
  assert.equal(posted2.length, beforeLate);

  // Deactivate restores focus to canvas and removes editHost.
  worker2.onmessage({ data: { type: "setTextInput", active: false, multiline: false, sessionGen: 2, x: 0, y: 0, w: 0, h: 0, caretX: 0, caretY: 0, caretH: 0 } });
  assert.equal(ta2.removed, true);
  assert.equal(doc2.activeElement, canvas2);
  assert.equal(ctrl2.getState().hasEditHost, false);
  assert.equal(ctrl2.getState().editHostTag, "");
  ctrl2.finalize(0, "");
}

async function testFilesAndVisibility2A2b(hostMod, workerMod) {
  const { createHostController, normalizeFSASuffix, sanitizeSaveFileName } = hostMod;
  const { createWorkerRuntime } = workerMod;

  // 1. WICG FSA suffix & 6-step sanitizeSaveFileName vectors.
  assert.equal(normalizeFSASuffix(""), null);
  assert.equal(normalizeFSASuffix("."), null);
  assert.equal(normalizeFSASuffix("a"), ".a");
  assert.equal(normalizeFSASuffix(".txt"), ".txt");
  assert.equal(normalizeFSASuffix("." + "x".repeat(15)), "." + "x".repeat(15));
  assert.equal(normalizeFSASuffix("." + "x".repeat(16)), null);
  assert.equal(normalizeFSASuffix(".foo-bar"), null);
  assert.equal(normalizeFSASuffix(".foo."), null);
  assert.equal(sanitizeSaveFileName("", [".foo-bar", ".txt"]), "download.txt");
  assert.equal(sanitizeSaveFileName("C:\\dir/sub\\my:file*?. . ", [".log"]), "myfile.log");
  assert.equal(sanitizeSaveFileName("你".repeat(84), [".txt"]), "你".repeat(83) + ".txt");
  assert.equal(Buffer.byteLength(sanitizeSaveFileName("a".repeat(250) + "  .  b", [".txt"])), 254);
  assert.equal(sanitizeSaveFileName("a".repeat(255) + ".txt", [".txt"]), "a".repeat(251) + ".txt");
  assert.equal(sanitizeSaveFileName("你".repeat(85) + ".txt", [".txt"]), "你".repeat(83) + ".txt");

  const makeFileHarness = (opts = {}) => {
    const winTarget = makeFakeTarget();
    const docTarget = makeFakeTarget();
    const createdElements = [];
    const posted = [];
    const revoked = [];
    let urlSeq = 0;
    let fakeNow = 100;
    let timers = [];
    const worker = {
      onmessage: null,
      onerror: null,
      postMessage(msg) { posted.push(msg); },
      terminate() {},
    };
    const canvas = makeFakeElement("canvas");
    canvas._rect = { left: 0, top: 0, width: 640, height: 480 };
    const body = makeFakeElement("body");
    const doc = {
      visibilityState: "visible",
      activeElement: canvas,
      body,
      documentElement: body,
      title: "",
      hasFocus: () => true,
      createElement(tag) {
        const el = makeFakeElement(tag);
        el.clicked = 0;
        el.click = () => {
          el.clicked += 1;
          if (opts.onElClick) opts.onElClick(el);
          el.emit("click", {});
        };
        if (tag === "input") {
          if (opts.hasOnCancel !== false) el.oncancel = null;
          if (opts.hasShowPicker !== false) {
            el.showPicker = () => {
              el.showPickerCalled = true;
              if (opts.throwShowPicker) throw new Error("picker blocked");
              if (opts.onShowPicker) opts.onShowPicker(el);
            };
          }
          el.files = opts.inputFiles || [];
        }
        createdElements.push(el);
        return el;
      },
      addEventListener: docTarget.addEventListener.bind(docTarget),
      emit: docTarget.emit.bind(docTarget),
    };
    const win = {
      devicePixelRatio: 1,
      innerWidth: 640,
      innerHeight: 480,
      navigator: { userActivation: { isActive: Boolean(opts.userActive) } },
      URL: {
        createObjectURL(blob) {
          urlSeq += 1;
          const u = `blob:test/${urlSeq}:${blob.size}`;
          return u;
        },
        revokeObjectURL(u) { revoked.push(u); },
      },
      Blob: globalThis.Blob,
      addEventListener: winTarget.addEventListener.bind(winTarget),
      emit: winTarget.emit.bind(winTarget),
      matchMedia: () => ({ matches: false, addEventListener() {} }),
      ...(opts.winExtra || {}),
    };
    const origSetTimeout = globalThis.setTimeout;
    const origClearTimeout = globalThis.clearTimeout;
    if (opts.mockTimers) {
      globalThis.setTimeout = (fn, delay) => {
        const entry = { id: timers.length + 1, fn, delay, cleared: false };
        timers.push(entry);
        return entry.id;
      };
      globalThis.clearTimeout = (id) => {
        const entry = timers.find((t) => t.id === id);
        if (entry) entry.cleared = true;
      };
    }
    const ctrl = createHostController({
      win,
      doc,
      canvas,
      container: body,
      createWorker: () => worker,
      createResizeObserver: () => ({ observe() {}, disconnect() {} }),
    });
    ctrl.start();
    worker.onmessage({ data: { type: "setVisible", visible: true } });
    return {
      ctrl, win, doc, canvas, body, worker, winTarget, docTarget, createdElements, posted, revoked, timers,
      restoreTimers() {
        globalThis.setTimeout = origSetTimeout;
        globalThis.clearTimeout = origClearTimeout;
      },
      flushTimeouts(exactDelay) {
        const pending = timers.filter((t) => !t.cleared && t.delay === exactDelay);
        for (const t of pending) {
          t.cleared = true;
          t.fn();
        }
      },
      lastFileMsg(kind) {
        for (let i = posted.length - 1; i >= 0; i -= 1) {
          if (posted[i]?.type === kind) return posted[i];
        }
        return null;
      },
    };
  };

  // 2. No showPicker() -> immediate relayBar without blind .click(); click retries synchronously.
  {
    let clickedInRetry = false;
    const h = makeFileHarness({
      hasShowPicker: false,
      onElClick: (el) => { if (el.tagName === "INPUT") clickedInRetry = true; },
    });
    h.worker.onmessage({ data: { type: "openFileDialog", reqID: 1, multiple: true, acceptSuffixes: [".txt"], fsaSuffixes: [], fsaLossless: false } });
    assert.equal(h.ctrl.getState().relayActive, true);
    assert.equal(h.ctrl.getState().physicalChooserOpen, false);
    assert.equal(clickedInRetry, false);
    const inputPlaceholder = h.createdElements.find((e) => e.tagName === "INPUT");
    assert.equal(inputPlaceholder.removed, true);
    const retryBtn = h.createdElements.find((e) => e.tagName === "BUTTON" && e.textContent === "Choose file...");
    retryBtn.click();
    assert.equal(clickedInRetry, true);
    assert.equal(h.ctrl.getState().physicalChooserOpen, true);
    const retryInput = h.createdElements.filter((e) => e.tagName === "INPUT")[1];
    retryInput.emit("cancel", {});
    assert.equal(h.ctrl.getState().physicalChooserOpen, false);
    assert.equal(h.lastFileMsg("fileDialogResult").errCode, 1);
    h.ctrl.finalize(0, "");
  }

  // 3. showPicker() throws -> removes orphan <input>, mounts relayBar; Escape closes relayBar while IME composing Escape passes through.
  {
    const h = makeFileHarness({ throwShowPicker: true });
    h.worker.onmessage({ data: { type: "openFileDialog", reqID: 2, multiple: false, acceptSuffixes: [], fsaSuffixes: [], fsaLossless: false } });
    const orphan = h.createdElements.find((e) => e.tagName === "INPUT");
    assert.equal(orphan.removed, true);
    assert.equal(h.ctrl.getState().relayActive, true);
    assert.equal(h.ctrl.getState().physicalChooserOpen, false);
    // Composing Escape must NOT dismiss relayBar!
    h.winTarget.emit("keydown", makePreventableEvent({ key: "Escape", code: "Escape", isComposing: true }));
    assert.equal(h.ctrl.getState().relayActive, true);
    // Non-composing Escape dismisses relayBar and suppresses matching keyup.
    const escDown = makePreventableEvent({ key: "Escape", code: "Escape" });
    h.winTarget.emit("keydown", escDown);
    assert.equal(escDown.defaultPrevented, true);
    assert.equal(h.ctrl.getState().relayActive, false);
    assert.equal(h.lastFileMsg("fileDialogResult").errCode, 1);
    // Repeat Escape while key is still held must stay suppressed and never leak to app.
    const beforeRepeat = h.posted.length;
    const escRepeat = makePreventableEvent({ key: "Escape", code: "Escape", repeat: true });
    h.winTarget.emit("keydown", escRepeat);
    assert.equal(escRepeat.defaultPrevented, true);
    assert.equal(h.posted.length, beforeRepeat);
    const beforeUp = h.posted.length;
    h.winTarget.emit("keyup", makePreventableEvent({ key: "Escape", code: "Escape" }));
    assert.equal(h.posted.length, beforeUp);
    // Lost keyup: a fresh non-repeat Escape clears stale suppression and passes through.
    h.worker.onmessage({ data: { type: "openFileDialog", reqID: 21, multiple: false, acceptSuffixes: [], fsaSuffixes: [], fsaLossless: false } });
    h.winTarget.emit("keydown", makePreventableEvent({ key: "Escape", code: "Escape" }));
    assert.equal(h.ctrl.getState().relayActive, false);
    const beforeFresh = h.posted.length;
    h.winTarget.emit("keydown", makePreventableEvent({ key: "Escape", code: "Escape", repeat: false }));
    assert.equal(h.posted.length > beforeFresh, true);
    // Composing Escape while relayBar is mounted must NOT close relayBar and must suppress matching keyup via textBridge.
    h.worker.onmessage({ data: { type: "setTextInput", active: true, multiline: false, sessionGen: 1, x: 0, y: 0, w: 100, h: 24, caretX: 0, caretY: 0, caretH: 20 } });
    const ta = h.createdElements.find((e) => e.tagName === "INPUT" && e.className === "ambi-edit-host");
    assert.ok(ta, "expected active edit host for composing Escape test");
    h.doc.activeElement = ta;
    h.worker.onmessage({ data: { type: "openFileDialog", reqID: 22, multiple: false, acceptSuffixes: [], fsaSuffixes: [], fsaLossless: false } });
    assert.equal(h.ctrl.getState().relayActive, true);
    const beforeCompDown = h.posted.length;
    h.winTarget.emit("keydown", makePreventableEvent({ key: "Escape", code: "Escape", keyCode: 229, target: ta }));
    assert.equal(h.ctrl.getState().relayActive, true);
    assert.equal(h.posted.length, beforeCompDown);
    const beforeCompUp = h.posted.length;
    h.winTarget.emit("keyup", makePreventableEvent({ key: "Escape", code: "Escape", target: ta }));
    assert.equal(h.posted.length, beforeCompUp);
    // setVisible(false) clears suppressedRelayEscapeCodes.
    h.winTarget.emit("keydown", makePreventableEvent({ key: "Escape", code: "Escape", target: ta }));
    h.worker.onmessage({ data: { type: "setVisible", visible: false } });
    h.doc.activeElement = h.canvas;
    h.worker.onmessage({ data: { type: "setVisible", visible: true } });
    const beforeAfterVis = h.posted.length;
    h.winTarget.emit("keydown", makePreventableEvent({ key: "Escape", code: "Escape", repeat: true }));
    assert.equal(h.posted.length, beforeAfterVis + 1);
    h.ctrl.finalize(0, "");
  }

  // 3b. FOLLOWUPS #109 micro-edge regressions:
  //     - synthetic Escape without ev.code uses symmetric relayEscapeKey() lookup/delete
  //     - relayBar retry click throwing synchronously restores focus if landed on doc.body
  //     - mountRelayBar source-level guard aborts on pageSuspended / cancelMode="relay" / monotonic "all"
  //     - hostWriters cap (64) aligns both fallback and FSA paths to FILE_ERR_DATA_TOO_LARGE (5)
  {
    const h = makeFileHarness({ hasShowPicker: false });
    h.worker.onmessage({ data: { type: "openFileDialog", reqID: 201, multiple: false, acceptSuffixes: [], fsaSuffixes: [], fsaLossless: false } });
    assert.equal(h.ctrl.getState().relayActive, true);
    const synDown = makePreventableEvent({ key: "Escape", code: "" });
    delete synDown.code;
    h.winTarget.emit("keydown", synDown);
    assert.equal(synDown.defaultPrevented, true);
    assert.equal(h.ctrl.getState().relayActive, false);
    assert.equal(h.lastFileMsg("fileDialogResult").errCode, 1);
    const beforeSynRepeat = h.posted.length;
    const synRepeat = makePreventableEvent({ key: "Escape", repeat: true });
    delete synRepeat.code;
    h.winTarget.emit("keydown", synRepeat);
    assert.equal(synRepeat.defaultPrevented, true);
    assert.equal(h.posted.length, beforeSynRepeat);
    const beforeSynUp = h.posted.length;
    const synUp = makePreventableEvent({ key: "Escape" });
    delete synUp.code;
    h.winTarget.emit("keyup", synUp);
    assert.equal(h.posted.length, beforeSynUp);
    // Lost keyup: fresh non-repeat synthetic Escape clears stale entry and passes through.
    h.worker.onmessage({ data: { type: "openFileDialog", reqID: 202, multiple: false, acceptSuffixes: [], fsaSuffixes: [], fsaLossless: false } });
    h.winTarget.emit("keydown", { key: "Escape", preventDefault() {} });
    const beforeSynFresh = h.posted.length;
    h.winTarget.emit("keydown", makePreventableEvent({ key: "Escape", repeat: false }));
    assert.equal(h.posted.length, beforeSynFresh + 1);
    h.ctrl.finalize(0, "");
  }
  {
    const h = makeFileHarness({
      hasShowPicker: false,
      onElClick(el) {
        if (el.tagName === "BUTTON") {
          h.doc.activeElement = h.doc.body;
          h.canvas.focused = false;
        }
        if (el.tagName === "INPUT") {
          throw new Error("retry click blocked");
        }
      },
    });
    h.canvas.focus = () => { h.canvas.focused = true; h.doc.activeElement = h.canvas; };
    h.worker.onmessage({ data: { type: "openFileDialog", reqID: 203, multiple: false, acceptSuffixes: [], fsaSuffixes: [], fsaLossless: false } });
    const retryBtn = h.createdElements.find((e) => e.tagName === "BUTTON" && e.textContent === "Choose file...");
    retryBtn.click();
    assert.equal(h.lastFileMsg("fileDialogResult").errCode, 3);
    assert.equal(h.doc.activeElement, h.canvas);
    assert.equal(h.canvas.focused, true);
    h.ctrl.finalize(0, "");
  }
  {
    // pageSuspended before FSA NotAllowedError aborts mountRelayBar without mounting or stealing focus.
    let rejectOpen = null;
    const hSusp = makeFileHarness({
      winExtra: {
        showOpenFilePicker: () => new Promise((_, rej) => { rejectOpen = rej; }),
      },
    });
    hSusp.worker.onmessage({ data: { type: "openFileDialog", reqID: 204, multiple: false, acceptSuffixes: [], fsaSuffixes: [], fsaLossless: true } });
    hSusp.doc.activeElement = hSusp.doc.body;
    hSusp.canvas.focused = false;
    hSusp.winTarget.emit("pagehide", { persisted: true });
    rejectOpen(Object.assign(new Error("no activation"), { name: "NotAllowedError" }));
    await new Promise((r) => setImmediate(r));
    assert.equal(hSusp.ctrl.getState().relayActive, false);
    assert.equal(hSusp.lastFileMsg("fileDialogResult").errCode, 2);
    assert.equal(hSusp.canvas.focused, false);
    hSusp.ctrl.finalize(0, "");

    // cancelFileDialog(relayOnly=true) before FSA NotAllowedError aborts mountRelayBar without stealing focus.
    let rejectRelay = null;
    const hRelay = makeFileHarness({
      winExtra: {
        showOpenFilePicker: () => new Promise((_, rej) => { rejectRelay = rej; }),
      },
    });
    hRelay.worker.onmessage({ data: { type: "openFileDialog", reqID: 205, multiple: false, acceptSuffixes: [], fsaSuffixes: [], fsaLossless: true } });
    hRelay.doc.activeElement = hRelay.doc.body;
    hRelay.canvas.focused = false;
    hRelay.worker.onmessage({ data: { type: "cancelFileDialog", reqID: 205, relayOnly: true } });
    rejectRelay(Object.assign(new Error("no activation"), { name: "NotAllowedError" }));
    await new Promise((r) => setImmediate(r));
    assert.equal(hRelay.ctrl.getState().relayActive, false);
    assert.equal(hRelay.lastFileMsg("fileDialogResult").errCode, 2);
    assert.equal(hRelay.canvas.focused, false);
    hRelay.ctrl.finalize(0, "");

    // Monotonic cancelMode: "all" followed by relayOnly=true never downgrades; mountRelayBar restores focus.
    let rejectAll = null;
    const hAll = makeFileHarness({
      winExtra: {
        showSaveFilePicker: () => new Promise((_, rej) => { rejectAll = rej; }),
      },
    });
    hAll.canvas.focus = () => { hAll.canvas.focused = true; hAll.doc.activeElement = hAll.canvas; };
    hAll.worker.onmessage({ data: { type: "saveFileDialog", reqID: 206, suggestedName: "m.bin", acceptSuffixes: [], fsaSuffixes: [], fsaLossless: true } });
    hAll.doc.activeElement = hAll.doc.body;
    hAll.canvas.focused = false;
    hAll.worker.onmessage({ data: { type: "cancelFileDialog", reqID: 206, relayOnly: false } });
    hAll.worker.onmessage({ data: { type: "cancelFileDialog", reqID: 206, relayOnly: true } });
    rejectAll(Object.assign(new Error("no activation"), { name: "NotAllowedError" }));
    await new Promise((r) => setImmediate(r));
    assert.equal(hAll.ctrl.getState().relayActive, false);
    assert.equal(hAll.lastFileMsg("fileDialogResult").errCode, 2);
    assert.equal(hAll.doc.activeElement, hAll.canvas);
    assert.equal(hAll.canvas.focused, true);
    hAll.ctrl.finalize(0, "");
  }
  {
    // hostWriters cap (64): both fallback and FSA return FILE_ERR_DATA_TOO_LARGE (5).
    const hFb = makeFileHarness({});
    for (let i = 0; i < 64; i += 1) {
      hFb.worker.onmessage({ data: { type: "saveFileDialog", reqID: 300 + i, suggestedName: `fb${i}.bin`, acceptSuffixes: [], fsaSuffixes: [], fsaLossless: false } });
      assert.equal(hFb.lastFileMsg("fileDialogResult").errCode, 0);
    }
    assert.equal(hFb.ctrl.getState().hostWritersCount, 64);
    hFb.worker.onmessage({ data: { type: "saveFileDialog", reqID: 399, suggestedName: "fb65.bin", acceptSuffixes: [], fsaSuffixes: [], fsaLossless: false } });
    assert.equal(hFb.lastFileMsg("fileDialogResult").errCode, 5);
    hFb.ctrl.finalize(0, "");

    const hFsa = makeFileHarness({
      winExtra: {
        showSaveFilePicker: async (opts) => ({
          name: opts.suggestedName,
          createWritable: async () => ({ write: async () => {}, close: async () => {}, abort: async () => {} }),
        }),
      },
    });
    for (let i = 0; i < 64; i += 1) {
      hFsa.worker.onmessage({ data: { type: "saveFileDialog", reqID: 400 + i, suggestedName: `fsa${i}.bin`, acceptSuffixes: [], fsaSuffixes: [], fsaLossless: true } });
      await new Promise((r) => setImmediate(r));
      assert.equal(hFsa.lastFileMsg("fileDialogResult").errCode, 0);
    }
    assert.equal(hFsa.ctrl.getState().hostWritersCount, 64);
    hFsa.worker.onmessage({ data: { type: "saveFileDialog", reqID: 499, suggestedName: "fsa65.bin", acceptSuffixes: [], fsaSuffixes: [], fsaLossless: true } });
    await new Promise((r) => setImmediate(r));
    assert.equal(hFsa.lastFileMsg("fileDialogResult").errCode, 5);
    hFsa.ctrl.finalize(0, "");
  }

  // 4. Missing oncancel fails closed with FILE_ERR_UNAVAILABLE (3); cancelFileDialog relayOnly vs canceled native absorption.
  {
    const h = makeFileHarness({ hasOnCancel: false });
    h.worker.onmessage({ data: { type: "openFileDialog", reqID: 3, multiple: false, acceptSuffixes: [], fsaSuffixes: [], fsaLossless: false } });
    assert.equal(h.lastFileMsg("fileDialogResult").errCode, 3);
    assert.equal(h.ctrl.getState().physicalChooserOpen, false);
    h.ctrl.finalize(0, "");

    const h2 = makeFileHarness({});
    h2.worker.onmessage({ data: { type: "openFileDialog", reqID: 4, multiple: false, acceptSuffixes: [], fsaSuffixes: [], fsaLossless: false } });
    assert.equal(h2.ctrl.getState().physicalChooserOpen, true);
    // relayOnly=true does not cancel native chooser.
    h2.worker.onmessage({ data: { type: "cancelFileDialog", reqID: 4, relayOnly: true } });
    assert.equal(h2.ctrl.getState().physicalChooserOpen, true);
    // relayOnly=false marks canceled=true without clearing physicalChooserOpen early.
    h2.worker.onmessage({ data: { type: "cancelFileDialog", reqID: 4, relayOnly: false } });
    assert.equal(h2.ctrl.getState().physicalChooserOpen, true);
    const inp = h2.createdElements.find((e) => e.tagName === "INPUT");
    inp.files = [new Blob(["late"], { type: "text/plain" })];
    inp.emit("change", {});
    assert.equal(h2.ctrl.getState().physicalChooserOpen, false);
    assert.equal(h2.lastFileMsg("fileDialogResult").errCode, 2);
    h2.ctrl.finalize(0, "");

    // cancelFileDialog on relayBar immediately unmounts and replies aborted (2) without stealing focus when relayOnly=true.
    const h3 = makeFileHarness({ hasShowPicker: false });
    h3.worker.onmessage({ data: { type: "openFileDialog", reqID: 5, multiple: false, acceptSuffixes: [], fsaSuffixes: [], fsaLossless: false } });
    h3.canvas.focused = false;
    h3.worker.onmessage({ data: { type: "cancelFileDialog", reqID: 5, relayOnly: true } });
    assert.equal(h3.ctrl.getState().relayActive, false);
    assert.equal(h3.canvas.focused, false);
    assert.equal(h3.lastFileMsg("fileDialogResult").errCode, 2);
    h3.ctrl.finalize(0, "");
  }

  // 5. FSA open/save: AbortError, SecurityError, NotAllowedError -> relayBar retry, fsaLossless=false omits types.
  {
    let openCall = 0;
    let lastOpenOpts = null;
    let savedOpts = null;
    const h = makeFileHarness({
      winExtra: {
        async showOpenFilePicker(opts) {
          lastOpenOpts = opts;
          openCall += 1;
          if (openCall === 1) throw Object.assign(new Error("no activation"), { name: "NotAllowedError" });
          if (openCall === 2) throw Object.assign(new Error("user cancel"), { name: "AbortError" });
          throw Object.assign(new Error("sec"), { name: "SecurityError" });
        },
        async showSaveFilePicker(opts) {
          savedOpts = opts;
          throw Object.assign(new Error("cancel"), { name: "AbortError" });
        },
      },
    });
    h.worker.onmessage({ data: { type: "openFileDialog", reqID: 10, multiple: false, acceptSuffixes: ["txt", ".MD"], fsaSuffixes: ["txt", ".MD"], fsaLossless: true } });
    await new Promise((r) => setImmediate(r));
    assert.deepEqual(lastOpenOpts.types[0].accept["application/octet-stream"], [".txt", ".MD"]);
    assert.equal(h.ctrl.getState().relayActive, true);
    const retryBtn = h.createdElements.find((e) => e.tagName === "BUTTON" && e.textContent === "Choose file...");
    retryBtn.click();
    await new Promise((r) => setImmediate(r));
    assert.equal(h.lastFileMsg("fileDialogResult").errCode, 1);

    h.worker.onmessage({ data: { type: "openFileDialog", reqID: 11, multiple: false, acceptSuffixes: [".txt"], fsaSuffixes: [".txt"], fsaLossless: true } });
    await new Promise((r) => setImmediate(r));
    assert.equal(h.lastFileMsg("fileDialogResult").errCode, 3);

    h.worker.onmessage({ data: { type: "saveFileDialog", reqID: 12, suggestedName: "doc.txt", acceptSuffixes: [".foo-bar"], fsaSuffixes: [], fsaLossless: false } });
    await new Promise((r) => setImmediate(r));
    assert.equal("types" in savedOpts, false);
    assert.equal(h.lastFileMsg("fileDialogResult").errCode, 1);

    h.worker.onmessage({ data: { type: "saveFileDialog", reqID: 13, suggestedName: "doc.txt", acceptSuffixes: ["txt", ".MD"], fsaSuffixes: ["txt", ".MD"], fsaLossless: true } });
    await new Promise((r) => setImmediate(r));
    assert.equal(Array.isArray(savedOpts.types), true);
    assert.deepEqual(savedOpts.types[0].accept["application/octet-stream"], [".txt", ".MD"]);
    assert.equal(h.lastFileMsg("fileDialogResult").errCode, 1);
    h.ctrl.finalize(0, "");
  }

  // 5b. R1 regressions: openViaFSA getFile() canceled drops files; pagehide(persisted=false)
  //     blocks late picker/getFile/createWritable resolves (and aborts late writable) + worker writes;
  //     fallback createObjectURL & active a.click errors roll back with FILE_ERR_IO;
  //     FSA QuotaExceededError on write/close maps to FILE_ERR_DATA_TOO_LARGE (5).
  {
    let resolveGetFile = null;
    const h = makeFileHarness({
      winExtra: {
        async showOpenFilePicker() {
          return [{ name: "late.bin", getFile: () => new Promise((r) => { resolveGetFile = r; }) }];
        },
      },
    });
    h.worker.onmessage({ data: { type: "openFileDialog", reqID: 14, multiple: false, acceptSuffixes: [], fsaSuffixes: [], fsaLossless: true } });
    await new Promise((r) => setImmediate(r));
    h.worker.onmessage({ data: { type: "cancelFileDialog", reqID: 14, relayOnly: false } });
    resolveGetFile(new Blob(["secret"]));
    await new Promise((r) => setImmediate(r));
    const canceledMsg = h.lastFileMsg("fileDialogResult");
    assert.equal(canceledMsg.errCode, 2);
    assert.equal(canceledMsg.files.length, 0);
    h.ctrl.finalize(0, "");
  }
  {
    let resolveSavePicker = null;
    let resolveOpenPicker = null;
    let resolveCreateWritable = null;
    let lateWritableAborted = 0;
    const h = makeFileHarness({
      winExtra: {
        showOpenFilePicker: () => new Promise((r) => { resolveOpenPicker = r; }),
        showSaveFilePicker: () => new Promise((r) => { resolveSavePicker = r; }),
      },
    });
    // Case A: pagehide(persisted=false) while showOpenFilePicker pending.
    h.worker.onmessage({ data: { type: "openFileDialog", reqID: 15, multiple: false, acceptSuffixes: [], fsaSuffixes: [], fsaLossless: true } });
    h.winTarget.emit("pagehide", { persisted: false });
    const postedAfterUnloadA = h.posted.length;
    resolveOpenPicker([{ name: "x", getFile: async () => new Blob(["x"]) }]);
    await new Promise((r) => setImmediate(r));
    assert.equal(h.posted.length, postedAfterUnloadA);
    assert.equal(h.ctrl.getState().hostWritersCount, 0);
    h.ctrl.finalize(0, "");

    // Case B: pagehide(persisted=false) while showSaveFilePicker pending.
    const hB = makeFileHarness({
      winExtra: {
        showSaveFilePicker: () => new Promise((r) => { resolveSavePicker = r; }),
      },
    });
    hB.worker.onmessage({ data: { type: "saveFileDialog", reqID: 16, suggestedName: "s.bin", acceptSuffixes: [], fsaSuffixes: [], fsaLossless: true } });
    hB.winTarget.emit("pagehide", { persisted: false });
    const postedAfterUnloadB = hB.posted.length;
    resolveSavePicker({ name: "s.bin", createWritable: async () => ({ write: async () => {}, close: async () => {}, abort: async () => {} }) });
    await new Promise((r) => setImmediate(r));
    assert.equal(hB.posted.length, postedAfterUnloadB);
    assert.equal(hB.ctrl.getState().hostWritersCount, 0);
    hB.ctrl.finalize(0, "");

    // Case C: pagehide(persisted=false) while createWritable() pending must abort late writable and ignore inbound fileWrite*.
    const hC = makeFileHarness({
      winExtra: {
        showSaveFilePicker: async () => ({
          name: "w.bin",
          createWritable: () => new Promise((r) => { resolveCreateWritable = r; }),
        }),
      },
    });
    hC.worker.onmessage({ data: { type: "saveFileDialog", reqID: 17, suggestedName: "w.bin", acceptSuffixes: [], fsaSuffixes: [], fsaLossless: true } });
    await new Promise((r) => setImmediate(r));
    hC.worker.onmessage({ data: { type: "fileWriteOpen", opID: 170, reqID: 17, suggestedName: "w.bin", mimeType: "" } });
    await new Promise((r) => setImmediate(r));
    hC.winTarget.emit("pagehide", { persisted: false });
    const postedAfterUnloadC = hC.posted.length;
    hC.worker.onmessage({ data: { type: "fileWriteChunk", opID: 171, reqID: 17, bytes: new Uint8Array([1]) } });
    hC.worker.onmessage({ data: { type: "fileWriteCommit", opID: 172, reqID: 17 } });
    resolveCreateWritable({
      write: async () => {},
      close: async () => {},
      abort: async () => { lateWritableAborted += 1; },
    });
    await new Promise((r) => setImmediate(r));
    assert.equal(lateWritableAborted, 1);
    assert.equal(hC.posted.length, postedAfterUnloadC);
    assert.equal(hC.ctrl.getState().hostWritersCount, 0);
    hC.ctrl.finalize(0, "");
  }
  {
    // Fallback createObjectURL throws -> FILE_ERR_IO (7) & quota rolled back.
    const hURL = makeFileHarness({ userActive: true });
    hURL.win.URL.createObjectURL = () => { throw new Error("oom"); };
    hURL.worker.onmessage({ data: { type: "saveFileDialog", reqID: 18, suggestedName: "u.bin", acceptSuffixes: [], fsaSuffixes: [], fsaLossless: true } });
    hURL.worker.onmessage({ data: { type: "fileWriteOpen", opID: 180, reqID: 18, suggestedName: "u.bin", mimeType: "" } });
    hURL.worker.onmessage({ data: { type: "fileWriteChunk", opID: 181, reqID: 18, bytes: new Uint8Array(16) } });
    hURL.worker.onmessage({ data: { type: "fileWriteCommit", opID: 182, reqID: 18 } });
    for (let k = 0; k < 20 && hURL.lastFileMsg("fileWriteCommitResult")?.opID !== 182; k += 1) {
      await new Promise((r) => setImmediate(r));
    }
    assert.equal(hURL.lastFileMsg("fileWriteCommitResult").errCode, 7);
    assert.equal(hURL.ctrl.getState().fallbackBytes, 0);
    assert.equal(hURL.ctrl.getState().pendingObjectURLs, 0);
    hURL.ctrl.finalize(0, "");

    // Active a.click() throws -> cleanupDownloadRecord + FILE_ERR_IO (7).
    const hClick = makeFileHarness({
      userActive: true,
      onElClick: (el) => { if (el.tagName === "A") throw new Error("click denied"); },
    });
    hClick.worker.onmessage({ data: { type: "saveFileDialog", reqID: 19, suggestedName: "c.bin", acceptSuffixes: [], fsaSuffixes: [], fsaLossless: true } });
    hClick.worker.onmessage({ data: { type: "fileWriteOpen", opID: 190, reqID: 19, suggestedName: "c.bin", mimeType: "" } });
    hClick.worker.onmessage({ data: { type: "fileWriteChunk", opID: 191, reqID: 19, bytes: new Uint8Array(12) } });
    hClick.worker.onmessage({ data: { type: "fileWriteCommit", opID: 192, reqID: 19 } });
    for (let k = 0; k < 20 && hClick.lastFileMsg("fileWriteCommitResult")?.opID !== 192; k += 1) {
      await new Promise((r) => setImmediate(r));
    }
    assert.equal(hClick.lastFileMsg("fileWriteCommitResult").errCode, 7);
    assert.equal(hClick.ctrl.getState().fallbackBytes, 0);
    assert.equal(hClick.ctrl.getState().pendingObjectURLs, 0);
    assert.equal(hClick.revoked.length, 1);
    hClick.ctrl.finalize(0, "");

    // FSA write & close QuotaExceededError -> FILE_ERR_DATA_TOO_LARGE (5), other errors -> FILE_ERR_IO (7).
    let failMode = "write";
    const hQuota = makeFileHarness({
      winExtra: {
        showSaveFilePicker: async () => ({
          name: "q.bin",
          createWritable: async () => ({
            write: async () => {
              if (failMode === "write") throw Object.assign(new Error("q"), { name: "QuotaExceededError" });
              if (failMode === "io") throw new Error("disk error");
            },
            close: async () => { if (failMode === "close") throw Object.assign(new Error("q"), { name: "QuotaExceededError" }); },
            abort: async () => {},
          }),
        }),
      },
    });
    hQuota.worker.onmessage({ data: { type: "saveFileDialog", reqID: 23, suggestedName: "q.bin", acceptSuffixes: [], fsaSuffixes: [], fsaLossless: true } });
    await new Promise((r) => setImmediate(r));
    hQuota.worker.onmessage({ data: { type: "fileWriteOpen", opID: 230, reqID: 23, suggestedName: "q.bin", mimeType: "" } });
    hQuota.worker.onmessage({ data: { type: "fileWriteChunk", opID: 231, reqID: 23, bytes: new Uint8Array(4) } });
    for (let k = 0; k < 20 && hQuota.lastFileMsg("fileWriteChunkResult")?.opID !== 231; k += 1) {
      await new Promise((r) => setImmediate(r));
    }
    assert.equal(hQuota.lastFileMsg("fileWriteChunkResult").errCode, 5);

    failMode = "close";
    hQuota.worker.onmessage({ data: { type: "saveFileDialog", reqID: 24, suggestedName: "q2.bin", acceptSuffixes: [], fsaSuffixes: [], fsaLossless: true } });
    await new Promise((r) => setImmediate(r));
    hQuota.worker.onmessage({ data: { type: "fileWriteOpen", opID: 240, reqID: 24, suggestedName: "q2.bin", mimeType: "" } });
    hQuota.worker.onmessage({ data: { type: "fileWriteChunk", opID: 241, reqID: 24, bytes: new Uint8Array(4) } });
    hQuota.worker.onmessage({ data: { type: "fileWriteCommit", opID: 242, reqID: 24 } });
    for (let k = 0; k < 20 && hQuota.lastFileMsg("fileWriteCommitResult")?.opID !== 242; k += 1) {
      await new Promise((r) => setImmediate(r));
    }
    assert.equal(hQuota.lastFileMsg("fileWriteCommitResult").errCode, 5);

    failMode = "io";
    hQuota.worker.onmessage({ data: { type: "saveFileDialog", reqID: 25, suggestedName: "q3.bin", acceptSuffixes: [], fsaSuffixes: [], fsaLossless: true } });
    await new Promise((r) => setImmediate(r));
    hQuota.worker.onmessage({ data: { type: "fileWriteOpen", opID: 250, reqID: 25, suggestedName: "q3.bin", mimeType: "" } });
    hQuota.worker.onmessage({ data: { type: "fileWriteChunk", opID: 251, reqID: 25, bytes: new Uint8Array(4) } });
    for (let k = 0; k < 20 && hQuota.lastFileMsg("fileWriteChunkResult")?.opID !== 251; k += 1) {
      await new Promise((r) => setImmediate(r));
    }
    assert.equal(hQuota.lastFileMsg("fileWriteChunkResult").errCode, 7);
    hQuota.ctrl.finalize(0, "");
  }

  // 6. Global 128 MiB quota rollback, 16-slot shared downloadRecords cap, 10s timer starts ONLY after click,
  //    pagehide(persisted=true) keeps started URL, pagehide(persisted=false) & mountFatal release synchronously without focus steal.
  {
    const h = makeFileHarness({ userActive: false, mockTimers: true });
    try {
      // Quota overflow: write 128 MiB + 1 byte -> FILE_ERR_DATA_TOO_LARGE (5) & quota cleared to 0.
      h.worker.onmessage({ data: { type: "saveFileDialog", reqID: 20, suggestedName: "big.bin", acceptSuffixes: [".bin"], fsaSuffixes: [".bin"], fsaLossless: true } });
      h.worker.onmessage({ data: { type: "fileWriteOpen", opID: 1, reqID: 20, suggestedName: "big.bin", mimeType: "" } });
      await new Promise((r) => setImmediate(r));
      const oneMiB = new Uint8Array(1024 * 1024);
      for (let i = 0; i < 128; i += 1) {
        h.worker.onmessage({ data: { type: "fileWriteChunk", opID: 10 + i, reqID: 20, bytes: oneMiB } });
      }
      h.worker.onmessage({ data: { type: "fileWriteChunk", opID: 200, reqID: 20, bytes: new Uint8Array(1) } });
      for (let k = 0; k < 20 && h.lastFileMsg("fileWriteChunkResult")?.opID !== 200; k += 1) {
        await new Promise((r) => setImmediate(r));
      }
      assert.equal(h.ctrl.getState().fallbackBytes, 0);
      assert.equal(h.lastFileMsg("fileWriteChunkResult").errCode, 5);

      // 16-slot cap: 16 inactive download bars succeed without starting any 10s timer; 17th fails with FILE_ERR_UNAVAILABLE (3).
      for (let i = 0; i < 16; i += 1) {
        const rid = 30 + i;
        h.worker.onmessage({ data: { type: "saveFileDialog", reqID: rid, suggestedName: `f${i}.bin`, acceptSuffixes: [".bin"], fsaSuffixes: [".bin"], fsaLossless: true } });
        h.worker.onmessage({ data: { type: "fileWriteOpen", opID: 300 + i, reqID: rid, suggestedName: `f${i}.bin`, mimeType: "" } });
        h.worker.onmessage({ data: { type: "fileWriteChunk", opID: 400 + i, reqID: rid, bytes: new Uint8Array([1, 2, 3, 4]) } });
        h.worker.onmessage({ data: { type: "fileWriteCommit", opID: 500 + i, reqID: rid } });
      }
      for (let k = 0; k < 20 && h.ctrl.getState().pendingObjectURLs < 16; k += 1) {
        await new Promise((r) => setImmediate(r));
      }
      assert.equal(h.ctrl.getState().pendingObjectURLs, 16);
      assert.equal(h.ctrl.getState().downloadBarCount, 16);
      assert.equal(h.timers.filter((t) => t.delay === 10000).length, 0);

      // 17th commit fails and rolls back its quota.
      h.worker.onmessage({ data: { type: "saveFileDialog", reqID: 99, suggestedName: "overflow.bin", acceptSuffixes: [".bin"], fsaSuffixes: [".bin"], fsaLossless: true } });
      h.worker.onmessage({ data: { type: "fileWriteOpen", opID: 600, reqID: 99, suggestedName: "overflow.bin", mimeType: "" } });
      h.worker.onmessage({ data: { type: "fileWriteChunk", opID: 601, reqID: 99, bytes: new Uint8Array(8) } });
      h.worker.onmessage({ data: { type: "fileWriteCommit", opID: 602, reqID: 99 } });
      for (let k = 0; k < 20 && h.lastFileMsg("fileWriteCommitResult")?.opID !== 602; k += 1) {
        await new Promise((r) => setImmediate(r));
      }
      assert.equal(h.lastFileMsg("fileWriteCommitResult").errCode, 3);
      assert.equal(h.ctrl.getState().fallbackBytes, 64);

      // Clicking entry 0 starts 10s timer WITHOUT doubling slot count; sibling Dismiss is aborted immediately;
      // setTimeout(0) removes bar only.
      const firstLink = h.createdElements.find((e) => e.tagName === "A" && e.textContent === "Download f0.bin");
      const firstDismiss = h.createdElements.find((e) => e.tagName === "BUTTON" && e.textContent === "Dismiss");
      firstLink.click();
      firstDismiss.click();
      assert.equal(h.ctrl.getState().pendingObjectURLs, 16);
      assert.equal(h.timers.filter((t) => t.delay === 10000 && !t.cleared).length, 1);
      h.flushTimeouts(0);
      assert.equal(h.ctrl.getState().downloadBarCount, 15);
      assert.equal(h.ctrl.getState().pendingObjectURLs, 16);
      h.flushTimeouts(10000);
      assert.equal(h.ctrl.getState().pendingObjectURLs, 15);
      assert.equal(h.ctrl.getState().fallbackBytes, 60);
    } finally {
      h.restoreTimers();
    }
    h.ctrl.finalize(0, "");
  }

  // Separate clean test for 10s timer only-after-click + pagehide(persisted=true/false) + mountFatal no-focus-steal.
  {
    const h = makeFileHarness({ userActive: true, hasShowPicker: false });
    h.worker.onmessage({ data: { type: "saveFileDialog", reqID: 70, suggestedName: "auto.bin", acceptSuffixes: [".bin"], fsaSuffixes: [".bin"], fsaLossless: true } });
    h.worker.onmessage({ data: { type: "fileWriteOpen", opID: 700, reqID: 70, suggestedName: "auto.bin", mimeType: "" } });
    h.worker.onmessage({ data: { type: "fileWriteChunk", opID: 701, reqID: 70, bytes: new Uint8Array(10) } });
    h.worker.onmessage({ data: { type: "fileWriteCommit", opID: 702, reqID: 70 } });
    await new Promise((r) => setImmediate(r));
    assert.equal(h.ctrl.getState().pendingObjectURLs, 1);
    assert.equal(h.ctrl.getState().downloadBarActive, false);
    h.worker.onmessage({ data: { type: "openFileDialog", reqID: 71, multiple: false, acceptSuffixes: [], fsaSuffixes: [], fsaLossless: false } });
    assert.equal(h.ctrl.getState().relayActive, true);
    // pagehide(persisted=true) MUST dismiss relayBar (aborted=2) while NOT revoking started download ObjectURL.
    h.winTarget.emit("pagehide", { persisted: true });
    assert.equal(h.ctrl.getState().relayActive, false);
    assert.equal(h.lastFileMsg("fileDialogResult").errCode, 2);
    assert.equal(h.revoked.length, 0);
    // pagehide(persisted=false) MUST synchronously revoke ObjectURL and release quota.
    h.winTarget.emit("pagehide", { persisted: false });
    assert.equal(h.revoked.length, 1);
    assert.equal(h.ctrl.getState().fallbackBytes, 0);
    assert.equal(h.ctrl.getState().pendingObjectURLs, 0);
    h.ctrl.finalize(0, "");
  }
  {
    const h = makeFileHarness({ hasShowPicker: false });
    h.worker.onmessage({ data: { type: "openFileDialog", reqID: 80, multiple: false, acceptSuffixes: [], fsaSuffixes: [], fsaLossless: false } });
    assert.equal(h.ctrl.getState().relayActive, true);
    h.canvas.focused = false;
    const beforeFatal = h.posted.length;
    h.worker.onmessage({ data: { type: "showFatal", title: "Boom", message: "Err" } });
    assert.equal(h.ctrl.getState().relayActive, false);
    assert.equal(h.canvas.focused, false);
    assert.equal(h.posted.length, beforeFatal);
    h.ctrl.finalize(0, "");
  }

  // 7. Worker runtime: workerFiles cap=64/65, async fileReadChunk, EOF, toIndependentUint8,
  //    stickyUnload single fileAbortAll, workerFilesBeforeStop sampling, zero callback on localStop/finishTerminal.
  {
    const posted = [];
    const fileEvents = [];
    let msgCount = 0;
    const wasmBuf = new ArrayBuffer(64);
    const rt = createWorkerRuntime({
      post(msg) { posted.push(msg); },
      requestRAF: () => 1,
      cancelRAF() {},
      clearTimeout() {},
    });
    const fakeGo = { _resume() {}, exit() {}, _resolveExitPromise() {} };
    const fakeWasm = { exports: { mem: { buffer: wasmBuf } } };
    rt.host.setFileHandler((ev) => fileEvents.push(ev));
    rt.host.attach(() => { msgCount += 1; }, () => {});
    // Open 64 files ok, 65th batch rejected with FILE_ERR_DATA_TOO_LARGE (5).
    const makeFakeFile = (name, bytes) => ({
      name,
      type: "application/octet-stream",
      size: bytes.byteLength,
      slice(a, b) {
        return { arrayBuffer: async () => bytes.slice(a, b).buffer };
      },
    });
    const files64 = Array.from({ length: 64 }, (_, i) => makeFakeFile(`f${i}`, new Uint8Array([i])));
    rt.enqueueStructuredMessage({ type: "fileDialogResult", reqID: 1, kind: "open", errCode: 0, files: files64 });
    assert.equal(rt.getState().workerFilesCount, 64);
    assert.equal(fileEvents.at(-1).files.length, 64);
    rt.enqueueStructuredMessage({ type: "fileDialogResult", reqID: 2, kind: "open", errCode: 0, files: [makeFakeFile("overflow", new Uint8Array([9]))] });
    assert.equal(rt.getState().workerFilesCount, 64);
    assert.equal(fileEvents.at(-1).errCode, 5);

    // Async read + EOF + closed handle.
    assert.equal(rt.host.fileReadChunk(1, 1, 0, 10), true);
    assert.equal(rt.host.fileReadChunk(2, 1, 1, 10), true);
    assert.equal(rt.host.fileReadChunk(3, 999, 0, 10), true);
    await new Promise((r) => setImmediate(r));
    assert.equal(fileEvents.find((e) => e.opID === 1).data.byteLength, 1);
    assert.equal(fileEvents.find((e) => e.opID === 2).data.byteLength, 0);
    assert.equal(fileEvents.find((e) => e.opID === 3).errCode, 6);

    // fileWriteChunk copies out of wasmMemory.buffer (never transfers wasmMemory.buffer).
    await rt.runInstance({
      canvas: {},
      state: {},
      goInst: { ...fakeGo, async run() {
        const view = new Uint8Array(wasmBuf, 0, 8);
        view.set([1, 2, 3, 4, 5, 6, 7, 8]);
        assert.equal(rt.host.fileWriteChunk(9, 1, view), true);
        assert.equal(wasmBuf.byteLength, 64);
        // Trigger stickyUnload -> single fileAbortAll.
        rt.enqueueMessage(new Uint8Array([8, 3, 0, 0, 0, 0, 0, 0]));
        await Promise.resolve();
        // Verify workerFilesBeforeStop samples before clearing.
        assert.equal(rt.getState().workerFilesCount, 64);
      } },
      wasmInst: fakeWasm,
    });
    assert.equal(fileEvents.filter((e) => e.type === "fileAbortAll").length, 1);
    assert.equal(msgCount >= 1, true);
    const term = posted.find((m) => m.type === "terminated");
    assert.equal(term.workerFilesBeforeStop, 64);
    assert.equal(rt.getState().workerFilesCount, 0);
  }
  {
    // Verify fileRelease drops count to 0 so workerFilesBeforeStop === 0 on clean exit.
    const posted = [];
    const fileEvents = [];
    const rt = createWorkerRuntime({ post: (m) => posted.push(m), requestRAF: () => 1, cancelRAF() {}, clearTimeout() {} });
    rt.host.setFileHandler((ev) => fileEvents.push(ev));
    rt.enqueueStructuredMessage({
      type: "fileDialogResult",
      reqID: 1,
      kind: "open",
      errCode: 0,
      files: [{ name: "a", type: "", size: 1, slice: () => ({ arrayBuffer: async () => new ArrayBuffer(1) }) }],
    });
    rt.host.fileRelease(1);
    assert.equal(rt.getState().workerFilesCount, 0);
    rt.localStop();
    rt.finishTerminal(0, "");
    assert.equal(posted.find((m) => m.type === "terminated").workerFilesBeforeStop, 0);
    assert.equal(fileEvents.filter((e) => e.type === "fileAbortAll").length, 0);
  }
}

async function testAriaLayerAndFocusArbiter4A1(hostMod, workerMod) {
  const { createHostController } = hostMod;
  const { createWorkerRuntime } = workerMod;

  let docFocused = true;
  const winTarget = makeFakeTarget();
  const docTarget = makeFakeTarget();
  const doc = {
    body: null,
    documentElement: null,
    activeElement: null,
    visibilityState: "visible",
    hasFocus: () => docFocused,
    addEventListener: docTarget.addEventListener.bind(docTarget),
    createElement(tag) { return makeRichEl(tag, doc); },
    createTextNode(text) { return makeTextNode(text); },
  };
  doc.body = makeRichEl("body", doc);
  doc.documentElement = makeRichEl("html", doc);
  doc.body.isConnected = true;
  const canvas = makeRichEl("canvas", doc);
  canvas._rect = { left: 10, top: 20, width: 400, height: 300 };
  doc.body.appendChild(canvas);
  doc.activeElement = canvas;
  const externalInput = makeRichEl("input", doc);
  doc.body.appendChild(externalInput);

  const win = {
    innerWidth: 800,
    innerHeight: 600,
    devicePixelRatio: 1,
    matchMedia: () => null,
    addEventListener: winTarget.addEventListener.bind(winTarget),
  };
  const posted = [];
  let workerRef = null;
  const ctrl = createHostController({
    win, doc, canvas, container: doc.body, isMac: false, forceTextarea: true, createResizeObserver: null,
    createWorker: () => {
      workerRef = { onmessage: null, onerror: null, postMessage(d) { posted.push(d); }, terminate() {} };
      return workerRef;
    },
  });
  ctrl.start();

  // 1. Sentinel is inserted strictly before <canvas> and stays hidden/tabIndex=-1 until visible.
  assert.equal(ctrl.getState().hasSentinel, true);
  assert.equal(ctrl.getState().ariaActive, false);
  const sentinel = doc.body.children[0];
  assert.equal(sentinel.className, "ambi-ax-sentinel");
  assert.equal(doc.body.children[1], canvas);
  assert.equal(sentinel.hidden, true);
  assert.equal(sentinel.tabIndex, -1);
  // focus on sentinel must NOT activate accessibility.
  sentinel.emit("focus", {});
  assert.equal(ctrl.getState().ariaActive, false);

  // applyVisible(true) restores sentinel.hidden=false & tabIndex=0; applyVisible(false) hides it.
  workerRef.onmessage({ data: { type: "setVisible", visible: true } });
  assert.equal(sentinel.hidden, false);
  assert.equal(sentinel.tabIndex, 0);
  workerRef.onmessage({ data: { type: "setVisible", visible: false } });
  assert.equal(sentinel.hidden, true);
  assert.equal(sentinel.tabIndex, -1);
  workerRef.onmessage({ data: { type: "setVisible", visible: true } });
  assert.equal(sentinel.tabIndex, 0);

  // P0-1: Unactivated sentinel must allow Tab/Shift+Tab freely (not own node, no MsgFocus(true)).
  const sentTab = makePreventableEvent({ key: "Tab", code: "Tab", target: sentinel });
  winTarget.emit("keydown", sentTab);
  assert.equal(sentTab.defaultPrevented, false);
  const sentShiftTab = makePreventableEvent({ key: "Tab", code: "Tab", shiftKey: true, target: sentinel });
  winTarget.emit("keydown", sentShiftTab);
  assert.equal(sentShiftTab.defaultPrevented, false);
  doc.activeElement = sentinel;
  docTarget.emit("focusin", { target: sentinel });
  assert.equal(ctrl.getState().windowFocused, false);

  // Activate via Enter keydown (prevents default, suppresses paired keyup, removes sentinel after focus transfer).
  const beforeAct = posted.length;
  const enterEv = makePreventableEvent({ key: "Enter", code: "Enter", stopped: false, stopPropagation() { enterEv.stopped = true; } });
  sentinel.emit("keydown", enterEv);
  assert.equal(enterEv.defaultPrevented, true);
  assert.equal(enterEv.stopped, true);
  assert.equal(ctrl.getState().ariaActive, true);
  assert.equal(ctrl.getState().hasSentinel, false);
  assert.deepEqual(Array.from(new Uint8Array(posted[beforeAct])), [13, 1]);
  assert.equal(doc.activeElement, canvas);
  const beforeKeyup = posted.length;
  winTarget.emit("keyup", makePreventableEvent({ key: "Enter", code: "Enter" }));
  assert.equal(posted.length, beforeKeyup);

  // aria-layer and external sibling live regions (polite/assertive outside aria-layer).
  const ariaLayer = doc.body.children.find((c) => c.className === "ambi-aria-layer");
  const livePolite = doc.body.children.find((c) => c.getAttribute("aria-live") === "polite");
  const liveAssertive = doc.body.children.find((c) => c.getAttribute("aria-live") === "assertive");
  assert.ok(ariaLayer && livePolite && liveAssertive);
  assert.equal(ariaLayer.children.includes(livePolite), false);
  assert.equal(ariaLayer.children.includes(liveAssertive), false);

  // 2. Patch 1 (fullReset=true): parent container + child + modal + cross-subtree popup + slider + role=none wrapper.
  workerRef.onmessage({
    data: {
      type: "axApplyPatch",
      patchSeq: 1,
      fullReset: true,
      focusNodeID: 2,
      modalNodeID: 10,
      upserts: [
        { id: 1, parentID: 0, tag: "div", role: "", winX: 10, winY: 20, w: 300, h: 200, actionEpoch: 1, attrs: {}, childIDs: [10, 20, 30, 40], ownsIDs: [], controlsIDs: [], activeDescID: 0 },
        { id: 10, parentID: 1, tag: "div", role: "dialog", winX: 50, winY: 60, w: 200, h: 120, actionEpoch: 1, isModal: true, attrs: { "aria-modal": "true" }, childIDs: [2], ownsIDs: [], controlsIDs: [], activeDescID: 0 },
        { id: 2, parentID: 10, tag: "div", role: "combobox", winX: 70, winY: 80, w: 100, h: 30, actionEpoch: 1, focusable: true, attrs: { "aria-label": "Pick" }, childIDs: [], ownsIDs: [20], controlsIDs: [20], activeDescID: 21 },
        { id: 20, parentID: 1, tag: "div", role: "listbox", winX: 70, winY: 120, w: 100, h: 60, actionEpoch: 1, attrs: {}, childIDs: [21], ownsIDs: [], controlsIDs: [], activeDescID: 0 },
        { id: 21, parentID: 20, tag: "div", role: "option", winX: 70, winY: 120, w: 100, h: 30, actionEpoch: 1, attrs: { "aria-label": "Opt2" }, childIDs: [], ownsIDs: [], controlsIDs: [], activeDescID: 0 },
        { id: 30, parentID: 1, tag: "input", role: "slider", winX: 10, winY: 20, w: 100, h: 20, actionEpoch: 1, focusable: true, useRangeInput: true, rangeMin: 0, rangeMax: 200, rangeValue: 150, attrs: {}, childIDs: [], ownsIDs: [], controlsIDs: [], activeDescID: 0 },
        { id: 40, parentID: 1, tag: "div", role: "none", winX: 10, winY: 20, w: 10, h: 10, actionEpoch: 1, focusable: true, attrs: { "aria-label": "Strip" }, childIDs: [], ownsIDs: [], controlsIDs: [], activeDescID: 0 },
      ],
      removes: [],
    },
  });
  assert.equal(ctrl.getState().ariaNodeCount, 7);
  const cbEl = doc.activeElement;
  assert.equal(cbEl.getAttribute("role"), "combobox");
  assert.equal(cbEl.style.position, "absolute"); // P1-3
  assert.equal(cbEl.style.left, "20px"); // 70 - 50
  assert.equal(cbEl.style.top, "20px");  // 80 - 60
  const popupEl = ariaLayer.children[0].children.find((e) => e.getAttribute("role") === "listbox");
  const sliderEl = ariaLayer.children[0].children.find((e) => e.tagName === "INPUT");
  const noneEl = ariaLayer.children[0].children.find((e) => e.getAttribute("role") === "none");
  assert.equal(popupEl.inert, false);
  assert.equal(sliderEl.inert, true);
  // P1-5 / P1-6: Modal ancestor (id=1, inertBypass only, NOT interactive) must NOT emit focus/click actions,
  // stops focusin propagation, redirects focus back into modal, and is excluded from keyboard/paste targets.
  const beforeAncAct = posted.length;
  let ancFocusStopped = false;
  const ancEl = ariaLayer.children[0];
  doc.activeElement = ancEl;
  ariaLayer.emit("focusin", { target: ancEl, stopPropagation() { ancFocusStopped = true; } });
  ariaLayer.emit("click", { target: ancEl });
  assert.equal(ancFocusStopped, true);
  assert.equal(doc.activeElement, cbEl);
  assert.equal(posted.length, beforeAncAct);
  const ancKeyEv = makePreventableEvent({ key: "ArrowDown", code: "ArrowDown", target: ancEl });
  winTarget.emit("keydown", ancKeyEv);
  assert.equal(ancKeyEv.defaultPrevented, false);
  doc.activeElement = ancEl;
  const ancPasteEv = makePreventableEvent({
    target: ancEl,
    clipboardData: { getData: (t) => (t === "text/plain" ? "blocked" : "") },
  });
  docTarget.emit("paste", ancPasteEv);
  assert.equal(ancPasteEv.defaultPrevented, false);
  doc.activeElement = cbEl;
  assert.deepEqual(sliderEl._setOrder, ["min", "max", "step:any", "value"]);
  assert.equal(sliderEl.value, "150");
  assert.equal(noneEl.hasAttribute("tabindex"), false);
  assert.equal(noneEl.hasAttribute("aria-label"), false);

  // P1-5: Modal-outside sliderEl must NOT dispatch input/change while modal is active.
  const beforeBlockedRange = posted.length;
  sliderEl.value = "175";
  ariaLayer.emit("input", { target: sliderEl });
  ariaLayer.emit("change", { target: sliderEl });
  assert.equal(posted.length, beforeBlockedRange);

  // Unfocused visible state still accepts incremental patch (parent move recomputes existing child left/top!) and Announce.
  docFocused = false;
  winTarget.emit("blur");
  workerRef.onmessage({
    data: {
      type: "axApplyPatch",
      patchSeq: 2,
      fullReset: false,
      focusNodeID: 30,
      modalNodeID: 0,
      upserts: [
        { id: 10, parentID: 1, tag: "div", role: "dialog", winX: 80, winY: 100, w: 200, h: 120, actionEpoch: 1, isModal: false, attrs: {}, childIDs: [2], ownsIDs: [], controlsIDs: [], activeDescID: 0 },
      ],
      removes: [],
    },
  });
  // Existing direct child cbEl (not in upserts!) must have recomputed relative coords: 70-80=-10, 80-100=-20.
  assert.equal(cbEl.style.left, "-10px");
  assert.equal(cbEl.style.top, "-20px");
  assert.equal(sliderEl.inert, false);

  // P2-2: range input + change dedup on same (actionEpoch, value) once modal is dismissed.
  const beforeRangeVal = posted.length;
  sliderEl.value = "180";
  ariaLayer.emit("input", { target: sliderEl });
  ariaLayer.emit("change", { target: sliderEl });
  assert.equal(posted.length - beforeRangeVal, 1);
  assert.equal(new Uint8Array(posted[beforeRangeVal])[0], 15);

  // Double-announce clears then schedules timer; external live region survives modal inert.
  workerRef.onmessage({ data: { type: "axAnnounce", message: "First", assertive: true } });
  workerRef.onmessage({ data: { type: "axAnnounce", message: "Second", assertive: true } });
  assert.equal(ctrl.getState().announceTimersCount, 1);

  // reconcileFocus must NOT steal external input focus on win.focus.
  doc.activeElement = externalInput;
  docFocused = true;
  winTarget.emit("focus");
  assert.equal(doc.activeElement, externalInput);

  // Return focus to body, win.focus reconciles focus to ariaTarget (sliderEl) and syncs focus state.
  doc.activeElement = doc.body;
  winTarget.emit("focus");
  assert.equal(doc.activeElement, sliderEl);

  // Range step keys prevented on focused interactive <input type="range"> while browser keep shortcut (Ctrl+R) passes.
  const arrowEv = makePreventableEvent({ key: "ArrowRight", code: "ArrowRight", target: sliderEl, shiftKey: true });
  winTarget.emit("keydown", arrowEv);
  assert.equal(arrowEv.defaultPrevented, true);
  const keepEv = makePreventableEvent({ key: "r", code: "KeyR", target: sliderEl, ctrlKey: true });
  winTarget.emit("keydown", keepEv);
  assert.equal(keepEv.defaultPrevented, false);

  // P2-4: Paste targeting focused range input inside aria-layer is NOT swallowed by isEditableElement.
  const beforePaste = posted.length;
  const pasteEv = makePreventableEvent({
    target: sliderEl,
    clipboardData: { getData: (t) => (t === "text/plain" ? "pasted" : "") },
  });
  docTarget.emit("paste", pasteEv);
  assert.equal(pasteEv.defaultPrevented, true);
  assert.equal(posted.length, beforePaste + 1);
  assert.equal(posted[beforePaste]?.type, "paste");
  assert.equal(posted[beforePaste]?.text, "pasted");

  // TextBridge priority: activating TextBridge preempts ariaTarget; deactivating returns focus to sliderEl via getRestoreFocusTarget.
  workerRef.onmessage({ data: { type: "setTextInput", active: true, multiline: false, sessionGen: 1, x: 0, y: 0, w: 80, h: 24, caretX: 0, caretY: 0, caretH: 18 } });
  assert.equal(doc.activeElement.tagName, "INPUT");
  assert.equal(doc.activeElement.className, "ambi-edit-host");
  workerRef.onmessage({ data: { type: "setTextInput", active: false, multiline: false, sessionGen: 1, x: 0, y: 0, w: 0, h: 0, caretX: 0, caretY: 0, caretH: 0 } });
  assert.equal(doc.activeElement, sliderEl);

  // fullReset=true clears stale nodes & inertElements before rebuilding.
  workerRef.onmessage({
    data: {
      type: "axApplyPatch",
      patchSeq: 3,
      fullReset: true,
      focusNodeID: 99,
      modalNodeID: 0,
      upserts: [
        { id: 99, parentID: 0, tag: "div", role: "button", winX: 0, winY: 0, w: 50, h: 20, actionEpoch: 2, focusable: true, attrs: { "aria-label": "NewBtn" }, childIDs: [], ownsIDs: [], controlsIDs: [], activeDescID: 0 },
      ],
      removes: [],
    },
  });
  assert.equal(ctrl.getState().ariaNodeCount, 1);
  assert.equal(ariaLayer.children.length, 1);
  const newBtn = ariaLayer.children[0];
  assert.equal(doc.activeElement, newBtn);
  const beforeClick = posted.length;
  ariaLayer.emit("click", { target: newBtn });
  assert.equal(new Uint8Array(posted[beforeClick])[0], 14);
  assert.equal(new Uint8Array(posted[beforeClick])[1], 1);

  // axClear advances watermark, clears DOM/timers, keeps awaitingAXReset=true until fullReset=true.
  workerRef.onmessage({ data: { type: "axClear", patchSeq: 4 } });
  assert.equal(ctrl.getState().ariaNodeCount, 0);
  assert.equal(ctrl.getState().announceTimersCount, 0);
  workerRef.onmessage({
    data: {
      type: "axApplyPatch", patchSeq: 5, fullReset: false, focusNodeID: 0, modalNodeID: 0,
      upserts: [{ id: 100, parentID: 0, tag: "div", role: "button", winX: 0, winY: 0, w: 10, h: 10, actionEpoch: 1, attrs: {}, childIDs: [], ownsIDs: [], controlsIDs: [], activeDescID: 0 }],
      removes: [],
    },
  });
  assert.equal(ctrl.getState().ariaNodeCount, 0); // rejected while awaitingAXReset!
  workerRef.onmessage({
    data: {
      type: "axApplyPatch", patchSeq: 6, fullReset: true, focusNodeID: 0, modalNodeID: 0,
      upserts: [{ id: 100, parentID: 0, tag: "div", role: "button", winX: 0, winY: 0, w: 10, h: 10, actionEpoch: 1, attrs: {}, childIDs: [], ownsIDs: [], controlsIDs: [], activeDescID: 0 }],
      removes: [],
    },
  });
  assert.equal(ctrl.getState().ariaNodeCount, 1);

  // P0-2 / P1-4 / P2-6: direct Text node updates without clobbering child DOM, Secure empty wipes text,
  // role="none" strips prevAttrs + global ARIA + Text node, scroller sets overflow:hidden, and non-fullReset tag swap preserves focus.
  workerRef.onmessage({
    data: {
      type: "axApplyPatch", patchSeq: 7, fullReset: false, focusNodeID: 100, modalNodeID: 0,
      upserts: [
        { id: 100, parentID: 0, tag: "div", role: "textbox", text: "secret-pw", scroller: true, winX: 0, winY: 0, w: 80, h: 24, actionEpoch: 2, focusable: true, attrs: { "aria-label": "Pwd", "aria-haspopup": "listbox", "aria-details": "d1" }, childIDs: [], ownsIDs: [], controlsIDs: [], activeDescID: 0 },
      ],
      removes: [],
    },
  });
  const tfNode = ariaLayer.children[0];
  assert.equal(tfNode.style.overflow, "hidden");
  assert.equal(tfNode.childNodes.filter((n) => n.nodeType === 3)[0]?.nodeValue, "secret-pw");
  // Switch to Secure empty text -> direct Text node removed cleanly.
  workerRef.onmessage({
    data: {
      type: "axApplyPatch", patchSeq: 8, fullReset: false, focusNodeID: 100, modalNodeID: 0,
      upserts: [
        { id: 100, parentID: 0, tag: "div", role: "textbox", text: "", winX: 0, winY: 0, w: 80, h: 24, actionEpoch: 3, focusable: true, attrs: { "aria-roledescription": "password" }, childIDs: [], ownsIDs: [], controlsIDs: [], activeDescID: 0 },
      ],
      removes: [],
    },
  });
  assert.equal(tfNode.childNodes.filter((n) => n.nodeType === 3).length, 0);
  // Restore text then promote to parent with child element; child DOM survives.
  workerRef.onmessage({
    data: {
      type: "axApplyPatch", patchSeq: 9, fullReset: false, focusNodeID: 100, modalNodeID: 0,
      upserts: [
        { id: 100, parentID: 0, tag: "div", role: "none", text: "stale", winX: 0, winY: 0, w: 80, h: 24, actionEpoch: 4, focusable: false, attrs: { "aria-label": "X" }, childIDs: [101], ownsIDs: [], controlsIDs: [], activeDescID: 0 },
        { id: 101, parentID: 100, tag: "div", role: "button", text: "Child", winX: 0, winY: 0, w: 40, h: 20, actionEpoch: 1, focusable: true, attrs: {}, childIDs: [], ownsIDs: [], controlsIDs: [], activeDescID: 0 },
      ],
      removes: [],
    },
  });
  assert.equal(tfNode.hasAttribute("aria-haspopup"), false);
  assert.equal(tfNode.hasAttribute("aria-details"), false);
  assert.equal(tfNode.hasAttribute("aria-roledescription"), false);
  assert.equal(tfNode.childNodes.filter((n) => n.nodeType === 3).length, 0);
  assert.equal(tfNode.children.length, 1);

  // P0-2 / P2-3: Clearing direct Text on a node that already holds a focused child DOM keeps child and focus intact.
  const childDom = tfNode.children[0];
  doc.activeElement = childDom;
  tfNode.insertBefore(doc.createTextNode("StaleLeafText"), childDom);
  assert.equal(tfNode.childNodes.filter((n) => n.nodeType === 3)[0]?.nodeValue, "StaleLeafText");
  workerRef.onmessage({
    data: {
      type: "axApplyPatch", patchSeq: 10, fullReset: false, focusNodeID: 101, modalNodeID: 0,
      upserts: [
        { id: 100, parentID: 0, tag: "div", role: "group", text: "IgnoredWithChild", winX: 0, winY: 0, w: 80, h: 24, actionEpoch: 5, focusable: false, attrs: {}, childIDs: [101], ownsIDs: [], controlsIDs: [], activeDescID: 0 },
      ],
      removes: [],
    },
  });
  assert.equal(tfNode.childNodes.filter((n) => n.nodeType === 3).length, 0);
  assert.equal(tfNode.children[0], childDom);
  assert.equal(doc.activeElement, childDom);

  // Non-fullReset tag swap (div -> input[type=range]) preserves app focus on swapped element.
  workerRef.onmessage({
    data: {
      type: "axApplyPatch", patchSeq: 11, fullReset: false, focusNodeID: 101, modalNodeID: 0,
      upserts: [
        { id: 101, parentID: 100, tag: "input", role: "slider", winX: 0, winY: 0, w: 60, h: 20, actionEpoch: 2, focusable: true, useRangeInput: true, rangeMin: 0, rangeMax: 10, rangeValue: 3, attrs: {}, childIDs: [], ownsIDs: [], controlsIDs: [], activeDescID: 0 },
      ],
      removes: [],
    },
  });
  assert.equal(doc.activeElement.tagName, "INPUT");

  // P1-6 small P2: case "focus" ignores unfocused window and never lies when focus() is a no-op.
  docFocused = false;
  let focusNoopCalls = 0;
  const origFocusFn = doc.activeElement.focus;
  doc.activeElement.focus = () => { focusNoopCalls += 1; };
  workerRef.onmessage({ data: { type: "focus" } });
  assert.equal(focusNoopCalls, 0);
  docFocused = true;
  doc.activeElement = externalInput;
  const beforeNoopFocus = posted.length;
  workerRef.onmessage({ data: { type: "focus" } });
  assert.equal(ctrl.getState().windowFocused, false);
  assert.equal(posted.slice(beforeNoopFocus).some((b) => new Uint8Array(b)[0] === 5 && new Uint8Array(b)[1] === 1), false);
  if (origFocusFn) {
    tfNode.children[0].focus = origFocusFn;
  }

  // P1-6 small P2: file relay cleanup never steals focus from unactivated sentinel.
  const doc2Target = makeFakeTarget();
  const win2Target = makeFakeTarget();
  const body2 = makeRichEl("body", null);
  const canvas2 = makeRichEl("canvas", null);
  body2.appendChild(canvas2);
  let doc2Focused = true;
  const doc2 = {
    body: body2,
    documentElement: body2,
    activeElement: body2,
    visibilityState: "visible",
    hasFocus: () => doc2Focused,
    createElement: (t) => makeRichEl(t, doc2),
    createTextNode: (txt) => ({ nodeType: 3, nodeValue: String(txt), parentNode: null, isConnected: true, remove() { if (this.parentNode) this.parentNode.removeChild(this); } }),
    addEventListener: doc2Target.addEventListener,
    removeEventListener: doc2Target.removeEventListener,
  };
  body2.ownerDocument = doc2;
  canvas2.ownerDocument = doc2;
  let worker2 = null;
  const ctrl2 = createHostController({
    win: {
      innerWidth: 200, innerHeight: 200, devicePixelRatio: 1,
      matchMedia: () => null, addEventListener: win2Target.addEventListener, removeEventListener: win2Target.removeEventListener,
    },
    doc: doc2, canvas: canvas2, container: body2,
    createResizeObserver: null,
    createWorker: () => { worker2 = { onmessage: null, onerror: null, postMessage() {}, terminate() {} }; return worker2; },
  });
  ctrl2.start();
  worker2.onmessage({ data: { type: "setVisible", visible: true } });
  const sentinel2 = body2.children.find((e) => e.className === "ambi-ax-sentinel");
  assert.ok(sentinel2);
  doc2.activeElement = sentinel2;
  worker2.onmessage({ data: { type: "openFileDialog", reqID: 91, multiple: false, accept: [] } });
  worker2.onmessage({ data: { type: "cancelFileDialog", reqID: 91 } });
  assert.equal(doc2.activeElement, sentinel2);
  ctrl2.finalize(0, "");

  // pagehide(persisted=true) -> pageshow(persisted=true) restores layer geom cleanly.
  winTarget.emit("pagehide", { persisted: true });
  assert.equal(ctrl.getState().ariaNodeCount, 0);
  winTarget.emit("pageshow", { persisted: true });

  // pagehide(persisted=false) destroys all DOM and blocks sentinel recreation on subsequent setVisible(true).
  winTarget.emit("pagehide", { persisted: false });
  assert.equal(ctrl.getState().ariaNodeCount, 0);
  workerRef.onmessage({ data: { type: "setVisible", visible: true } });
  assert.equal(ctrl.getState().hasSentinel, false);
  ctrl.finalize(0, "");

  // Worker 3 new AX opcodes validation & non-coalescing + host methods.
  const wMsgs = [];
  const wPosts = [];
  const rt = createWorkerRuntime({ post: (m) => wPosts.push(m) });
  rt.host.attach((m) => wMsgs.push(Array.from(new Uint8Array(m))), () => {});
  rt.enqueueMessage(new Uint8Array([13, 1]).buffer);
  rt.enqueueMessage(new Uint8Array([13, 2]).buffer); // invalid bool dropped
  const actBuf = new ArrayBuffer(16);
  const actDV = new DataView(actBuf);
  actDV.setUint8(0, 14); actDV.setUint8(1, 2); actDV.setUint32(4, 5, true); actDV.setUint32(8, 3, true);
  rt.enqueueMessage(actBuf);
  const svBuf = new ArrayBuffer(18);
  const svDV = new DataView(svBuf);
  svDV.setUint8(0, 15); svDV.setUint16(2, 2, true); svDV.setUint32(4, 5, true); svDV.setUint32(8, 3, true);
  svDV.setUint8(16, 0x34); svDV.setUint8(17, 0x32);
  rt.enqueueMessage(svBuf);
  await new Promise((r) => queueMicrotask(r));
  assert.equal(wMsgs.length, 3);
  assert.equal(wMsgs[0][0], 13);
  assert.equal(wMsgs[1][0], 14);
  assert.equal(wMsgs[2][0], 15);
  rt.host.axApplyPatch({ patchSeq: 1, fullReset: true, focusNodeID: 0, modalNodeID: 0, textBridgeNodeID: 7, textBridgeLinkSeq: 3, upserts: [], removes: [] });
  rt.host.axClear(2, 4);
  rt.host.axAnnounce("hello", true);
  assert.equal(wPosts.some((m) => m.type === "axApplyPatch" && m.textBridgeNodeID === 7 && m.textBridgeLinkSeq === 3), true);
  assert.equal(wPosts.some((m) => m.type === "axClear" && m.patchSeq === 2 && m.textBridgeLinkSeq === 4), true);
  assert.equal(wPosts.some((m) => m.type === "axAnnounce" && m.assertive === true), true);
  rt.localStop();
}

async function testTextBridgeAriaIsolation4A2(hostMod) {
  const { createHostController } = hostMod;
  let ariaHiddenViolations = 0;
  let activeDocRef = null;
  const makeRichEl = (tag) => {
    const attrs = new Map();
    const target = makeFakeTarget();
    const el = {
      tagName: tag.toUpperCase(),
      nodeType: 1,
      style: {},
      className: "",
      value: "",
      disabled: false,
      inert: false,
      parentNode: null,
      childNodes: [],
      children: [],
      get firstChild() { return el.childNodes[0] ?? null; },
      get nextSibling() {
        if (!el.parentNode) return null;
        const idx = el.parentNode.childNodes.indexOf(el);
        return idx >= 0 ? (el.parentNode.childNodes[idx + 1] ?? null) : null;
      },
      setAttribute(k, v) {
        if (k === "aria-hidden" && String(v) === "true" && activeDocRef?.activeElement) {
          for (let cur = activeDocRef.activeElement; cur; cur = cur.parentNode) {
            if (cur === el) {
              ariaHiddenViolations += 1;
              break;
            }
          }
        }
        attrs.set(k, String(v));
      },
      getAttribute(k) { return attrs.get(k); },
      hasAttribute(k) { return attrs.has(k); },
      removeAttribute(k) { attrs.delete(k); },
      appendChild(child) {
        el.insertBefore(child, null);
        return child;
      },
      insertBefore(child, ref) {
        if (child.parentNode && typeof child.parentNode.removeChild === "function") {
          child.parentNode.removeChild(child);
        }
        child.parentNode = el;
        const refIdx = ref ? el.childNodes.indexOf(ref) : -1;
        if (refIdx >= 0) el.childNodes.splice(refIdx, 0, child);
        else el.childNodes.push(child);
        if (child.nodeType === 1) {
          const eIdx = ref && ref.nodeType === 1 ? el.children.indexOf(ref) : -1;
          if (eIdx >= 0) el.children.splice(eIdx, 0, child);
          else el.children.push(child);
        }
        return child;
      },
      removeChild(child) {
        if (activeDocRef?.activeElement && activeDocRef.body) {
          for (let cur = activeDocRef.activeElement; cur; cur = cur.parentNode) {
            if (cur === child) {
              activeDocRef.activeElement = activeDocRef.body;
              break;
            }
          }
        }
        const idx = el.childNodes.indexOf(child);
        if (idx >= 0) el.childNodes.splice(idx, 1);
        const eIdx = el.children.indexOf(child);
        if (eIdx >= 0) el.children.splice(eIdx, 1);
        child.parentNode = null;
      },
      remove() {
        if (el.parentNode && typeof el.parentNode.removeChild === "function") {
          el.parentNode.removeChild(el);
        } else if (activeDocRef?.activeElement === el && activeDocRef.body) {
          activeDocRef.activeElement = activeDocRef.body;
        }
        el.removed = true;
      },
      getBoundingClientRect() { return { left: 0, top: 0, width: 640, height: 480 }; },
      transferControlToOffscreen() { return { __offscreen: true }; },
      addEventListener: target.addEventListener.bind(target),
      emit: target.emit.bind(target),
    };
    return el;
  };
  const makeTextNode = (v) => ({
    nodeType: 3,
    nodeValue: v,
    parentNode: null,
    remove() {
      if (this.parentNode) this.parentNode.removeChild(this);
    },
  });

  // Scenario A: State B (EditContext) sibling <div> mirroring, leaf->parent aria-hidden strip,
  // combobox unhighlighted child aria-owns/controls bridge, composition defer + cancel flush,
  // OS blur doc.hasFocus()===false violation clearing, removes & axClear mirror teardown.
  class FakeEC {
    constructor() { this.text = ""; this._t = makeFakeTarget(); }
    addEventListener(type, fn, opts) { this._t.addEventListener(type, fn, opts); }
    emit(type, ev = {}) { this._t.emit(type, ev); }
    updateText(s, e, t) { this.text = this.text.slice(0, s) + t + this.text.slice(e); }
    updateSelection() {}
    updateControlBounds() {}
    updateSelectionBounds() {}
  }
  const winT = makeFakeTarget();
  const docT = makeFakeTarget();
  const outer = makeRichEl("div");
  const wrapper = makeRichEl("div");
  outer.appendChild(wrapper);
  const canvas = makeRichEl("canvas");
  canvas.editContext = null;
  wrapper.appendChild(canvas);
  const posted = [];
  let workerRef = null;
  let osFocused = true;
  const createdHosts = [];
  const doc = {
    body: outer,
    activeElement: canvas,
    visibilityState: "visible",
    hasFocus: () => osFocused,
    addEventListener: docT.addEventListener.bind(docT),
    createTextNode: makeTextNode,
    createElement(tag) {
      const el = makeRichEl(tag);
      el.focus = () => { el.focused = true; doc.activeElement = el; };
      if (el.tagName === "DIV" || el.tagName === "INPUT" || el.tagName === "TEXTAREA") createdHosts.push(el);
      return el;
    },
  };
  activeDocRef = doc;
  canvas.focus = () => { canvas.focused = true; doc.activeElement = canvas; };
  const win = {
    innerWidth: 640, innerHeight: 480, devicePixelRatio: 1,
    EditContext: FakeEC,
    matchMedia: () => null,
    addEventListener: winT.addEventListener.bind(winT),
  };
  const ctrl = createHostController({
    win, doc, canvas, container: outer, isMac: true, createResizeObserver: null,
    createWorker: () => {
      workerRef = { onmessage: null, onerror: null, postMessage(d) { posted.push(d); }, terminate() {} };
      return workerRef;
    },
  });
  ctrl.start();
  workerRef.onmessage({ data: { type: "setVisible", visible: true } });
  const sentinel = wrapper.children.find((e) => e.className === "ambi-ax-sentinel");
  assert.ok(sentinel, "sentinel must share canvas.parentNode");
  sentinel.emit("click", {});
  const ariaLayer = wrapper.children.find((e) => e.className === "ambi-aria-layer");
  assert.ok(ariaLayer);

  // Full patch creates leaf textbox #10.
  workerRef.onmessage({
    data: {
      type: "axApplyPatch", patchSeq: 1, fullReset: true, focusNodeID: 10, modalNodeID: 0,
      textBridgeNodeID: 0, textBridgeLinkSeq: 0,
      upserts: [{ id: 10, parentID: 0, tag: "div", role: "textbox", text: "Hello", winX: 1, winY: 2, w: 80, h: 24, actionEpoch: 1, focusable: true, attrs: { "aria-label": "Name" }, childIDs: [], ownsIDs: [], controlsIDs: [], activeDescID: 0 }],
      removes: [],
    },
  });
  // Activate State B linked to #10 with linkSeq=1.
  workerRef.onmessage({
    data: { type: "setTextInput", active: true, multiline: false, sessionGen: 1, textBridgeNodeID: 10, textBridgeLinkSeq: 1, x: 1, y: 2, w: 80, h: 24, caretX: 1, caretY: 2, caretH: 18 },
  });
  const getEditHost = () => wrapper.children.find((e) => e.className === "ambi-edit-host");
  let editHost = getEditHost();
  assert.ok(editHost && editHost.tagName === "DIV");
  assert.equal(canvas.editContext, null);
  assert.equal(editHost.parentNode, ariaLayer.parentNode);
  assert.equal(editHost.getAttribute("role"), "textbox");
  assert.equal(editHost.getAttribute("aria-label"), "Name");
  assert.equal(editHost.style.left, "1px");
  assert.equal(editHost.style.width, "80px");
  assert.equal(editHost.style.height, "24px");
  assert.equal(editHost.childNodes.filter((n) => n.nodeType === 3)[0]?.nodeValue, "Hello");
  const placeholder10 = ariaLayer.children[0];
  assert.equal(placeholder10.getAttribute("aria-hidden"), "true");
  assert.equal(placeholder10.hasAttribute("tabindex"), false);
  assert.equal(ariaHiddenViolations, 0, "aria-hidden=true set while activeElement was inside placeholder");

  // Reject stale linkSeq=0 / <=0 and late linkSeq=0.
  workerRef.onmessage({ data: { type: "setTextInput", active: true, multiline: false, sessionGen: 1, textBridgeNodeID: 99, textBridgeLinkSeq: 0, x: 1, y: 2, w: 80, h: 24, caretX: 1, caretY: 2, caretH: 18 } });
  assert.equal(editHost.getAttribute("aria-label"), "Name");

  // During composition, patch text is deferred; Esc cancel compositionend flushes deferred text immediately.
  let ec = editHost.editContext;
  ec.emit("compositionstart", {});
  workerRef.onmessage({
    data: {
      type: "axApplyPatch", patchSeq: 2, fullReset: false, focusNodeID: 10, modalNodeID: 0,
      textBridgeNodeID: 10, textBridgeLinkSeq: 1,
      upserts: [{ id: 10, parentID: 0, tag: "div", role: "textbox", text: "Deferred", winX: 1, winY: 2, w: 80, h: 24, actionEpoch: 2, focusable: true, attrs: { "aria-label": "Name" }, childIDs: [], ownsIDs: [], controlsIDs: [], activeDescID: 0 }],
      removes: [],
    },
  });
  assert.equal(editHost.childNodes.filter((n) => n.nodeType === 3)[0]?.nodeValue, "Hello");
  ec.text = "";
  ec.emit("compositionend", { timeStamp: 5 });
  assert.equal(editHost.childNodes.filter((n) => n.nodeType === 3)[0]?.nodeValue, "Deferred");

  // R3: Silent win.blur while composing physically replaces the editHost without stealing focus,
  // aborts the old EditContext (dropping late compositionend), flushes deferred text to the new host,
  // and lets post-refocus input without keydown commit immediately (no lockup).
  ec.emit("compositionstart", {});
  const oldWinBlurHost = editHost;
  const oldWinBlurEC = ec;
  const beforeWinBlur = posted.length;
  osFocused = false;
  winT.emit("blur", { timeStamp: 5.2 });
  editHost = getEditHost();
  ec = editHost.editContext;
  assert.notEqual(editHost, oldWinBlurHost);
  assert.equal(oldWinBlurHost.removed, true);
  assert.equal(doc.activeElement, doc.body); // HTML Focus Fixup Rule; never steals focus back
  assert.equal(editHost.childNodes.filter((n) => n.nodeType === 3)[0]?.nodeValue, "Deferred");
  assert.equal(new Uint8Array(posted[beforeWinBlur])[0], 9);
  assert.equal(new DataView(posted[beforeWinBlur]).getUint16(2, true), 0);
  // Late compositionend on aborted EditContext must drop silently.
  const beforeLateOldEC = posted.length;
  oldWinBlurEC.text = "late-after-win-blur";
  oldWinBlurEC.emit("compositionend", { timeStamp: 5.3 });
  assert.equal(posted.length, beforeLateOldEC);
  // Refocus without keydown: orphan !composing compositionend never commits; plain/dictation input commits cleanly.
  osFocused = true;
  doc.activeElement = editHost;
  const beforeOrphanEC = posted.length;
  ec.text = "orphan-end";
  ec.emit("compositionend", { timeStamp: 5.4 });
  assert.equal(ec.text, "");
  assert.equal(new Uint8Array(posted[beforeOrphanEC])[0], 9);
  assert.equal(new DataView(posted[beforeOrphanEC]).getUint16(2, true), 0);
  const beforeDictationEC = posted.length;
  ec.text = "你好";
  ec.emit("textupdate", { timeStamp: 5.5 });
  assert.equal(new Uint8Array(posted[beforeDictationEC])[0], 10);

  // Same-document focusout to canvas while composing triggers replace without truncating doc.focusout or stealing focus.
  let sawDocFocusout = 0;
  docT.addEventListener("focusout", () => { sawDocFocusout += 1; });
  ec.emit("compositionstart", {});
  const oldFocusoutHost = editHost;
  const oldFocusoutEC = ec;
  const beforeFocusout = posted.length;
  doc.activeElement = canvas;
  docT.emit("focusout", { target: oldFocusoutHost, relatedTarget: canvas, timeStamp: 5.6 });
  editHost = getEditHost();
  ec = editHost.editContext;
  assert.equal(sawDocFocusout, 1);
  assert.notEqual(editHost, oldFocusoutHost);
  assert.equal(oldFocusoutHost.removed, true);
  assert.equal(doc.activeElement, canvas);
  assert.equal(new Uint8Array(posted[beforeFocusout])[0], 9);
  assert.equal(new DataView(posted[beforeFocusout]).getUint16(2, true), 0);
  const beforeOldFocusoutEnd = posted.length;
  oldFocusoutEC.text = "late-focusout";
  oldFocusoutEC.emit("compositionend", { timeStamp: 5.7 });
  assert.equal(posted.length, beforeOldFocusoutEnd);

  // visibilitychange hidden while composing also discards by replacing host.
  doc.activeElement = editHost;
  ec.emit("compositionstart", {});
  const oldHiddenHost = editHost;
  const beforeHidden = posted.length;
  doc.visibilityState = "hidden";
  docT.emit("visibilitychange", { timeStamp: 5.8 });
  editHost = getEditHost();
  ec = editHost.editContext;
  assert.notEqual(editHost, oldHiddenHost);
  assert.equal(new Uint8Array(posted[beforeHidden])[0], 9);
  assert.equal(new DataView(posted[beforeHidden]).getUint16(2, true), 0);
  doc.visibilityState = "visible";
  docT.emit("visibilitychange", { timeStamp: 5.85 });

  // Unfocused compositionstart and unfocused textupdate with composition range replace the host;
  // unfocused plain textupdate clears slot in place without replacing the host.
  osFocused = false;
  const beforeBlurPlainTU = posted.length;
  const hostBeforePlainTU = editHost;
  ec.text = "plain-blur";
  ec.emit("textupdate", { timeStamp: 5.9 });
  assert.equal(getEditHost(), hostBeforePlainTU);
  assert.equal(ec.text, "");
  assert.equal(posted.length, beforeBlurPlainTU);

  const hostBeforeCompRange = editHost;
  const beforeBlurCompRange = posted.length;
  ec.text = "range-blur";
  ec.emit("textupdate", { compositionStart: 0, compositionEnd: 5, timeStamp: 6.0 });
  editHost = getEditHost();
  ec = editHost.editContext;
  assert.notEqual(editHost, hostBeforeCompRange);
  assert.equal(new Uint8Array(posted[beforeBlurCompRange])[0], 9);
  assert.equal(new DataView(posted[beforeBlurCompRange]).getUint16(2, true), 0);

  const hostBeforeBlurStart = editHost;
  const beforeBlurStart = posted.length;
  ec.emit("compositionstart", { timeStamp: 6.1 });
  editHost = getEditHost();
  ec = editHost.editContext;
  assert.notEqual(editHost, hostBeforeBlurStart);
  assert.equal(new Uint8Array(posted[beforeBlurStart])[0], 9);
  assert.equal(new DataView(posted[beforeBlurStart]).getUint16(2, true), 0);
  osFocused = true;
  doc.activeElement = editHost;

  // Normal plain commit resumes cleanly on the fresh host.
  const beforeResumeEC = posted.length;
  ec.text = "Z";
  ec.emit("textupdate", { timeStamp: 6.5 });
  assert.equal(new Uint8Array(posted[beforeResumeEC])[0], 10);

  // Transition #10 from leaf to parent combobox with child listbox #11 (unhighlighted: activeDescID=0).
  // Clears stale aria-hidden on placeholder #10 and bridges aria-owns/aria-controls on editHost.
  workerRef.onmessage({
    data: {
      type: "axApplyPatch", patchSeq: 3, fullReset: false, focusNodeID: 10, modalNodeID: 0,
      textBridgeNodeID: 10, textBridgeLinkSeq: 2,
      upserts: [
        { id: 10, parentID: 0, tag: "div", role: "combobox", text: "IgnoredCombo", winX: 1, winY: 2, w: 80, h: 24, actionEpoch: 3, focusable: true, attrs: { "aria-label": "Combo", "aria-autocomplete": "list" }, childIDs: [11], ownsIDs: [], controlsIDs: [], activeDescID: 0 },
        { id: 11, parentID: 10, tag: "div", role: "listbox", text: "", winX: 1, winY: 28, w: 80, h: 60, actionEpoch: 1, focusable: false, attrs: {}, childIDs: [], ownsIDs: [], controlsIDs: [], activeDescID: 0 },
      ],
      removes: [],
    },
  });
  editHost = getEditHost();
  assert.equal(placeholder10.hasAttribute("aria-hidden"), false);
  assert.equal(placeholder10.hasAttribute("role"), false);
  assert.equal(editHost.getAttribute("role"), "combobox");
  assert.equal(editHost.getAttribute("aria-owns").includes("11"), true);
  assert.equal(editHost.getAttribute("aria-controls").includes("11"), true);
  assert.equal(editHost.childNodes.filter((n) => n.nodeType === 3).length, 0);

  // Removing linked node #10 in Step 3 revokes activeHost mirror immediately.
  workerRef.onmessage({
    data: {
      type: "axApplyPatch", patchSeq: 4, fullReset: false, focusNodeID: 0, modalNodeID: 0,
      textBridgeNodeID: 10, textBridgeLinkSeq: 2,
      upserts: [],
      removes: [10],
    },
  });
  assert.equal(editHost.hasAttribute("role"), false);
  assert.equal(editHost.hasAttribute("aria-owns"), false);

  // Late linkSeq=1 rejected after linkSeq=2.
  workerRef.onmessage({ data: { type: "setTextInput", active: true, multiline: false, sessionGen: 1, textBridgeNodeID: 11, textBridgeLinkSeq: 1, x: 1, y: 2, w: 80, h: 24, caretX: 1, caretY: 2, caretH: 18 } });
  // Re-populate node #12 then axClear(5, 3) wipes mirror and rejects stale linkSeq=2.
  workerRef.onmessage({
    data: {
      type: "axApplyPatch", patchSeq: 5, fullReset: true, focusNodeID: 12, modalNodeID: 0,
      textBridgeNodeID: 12, textBridgeLinkSeq: 3,
      upserts: [{ id: 12, parentID: 0, tag: "div", role: "textbox", text: "Live", winX: 1, winY: 2, w: 80, h: 24, actionEpoch: 1, focusable: true, attrs: { "aria-label": "L12" }, childIDs: [], ownsIDs: [], controlsIDs: [], activeDescID: 0 }],
      removes: [],
    },
  });
  assert.equal(editHost.getAttribute("aria-label"), "L12");
  workerRef.onmessage({ data: { type: "axClear", patchSeq: 6, textBridgeLinkSeq: 4 } });
  assert.equal(editHost.hasAttribute("aria-label"), false);
  assert.equal(editHost.childNodes.filter((n) => n.nodeType === 3).length, 0);

  // Deactivating editHost restores placeholder without aria-hidden violation.
  workerRef.onmessage({
    data: {
      type: "axApplyPatch", patchSeq: 7, fullReset: true, focusNodeID: 13, modalNodeID: 0,
      textBridgeNodeID: 13, textBridgeLinkSeq: 5,
      upserts: [{ id: 13, parentID: 0, tag: "div", role: "textbox", text: "P13", winX: 1, winY: 2, w: 80, h: 24, actionEpoch: 1, focusable: true, attrs: { "aria-label": "Restore" }, childIDs: [], ownsIDs: [], controlsIDs: [], activeDescID: 0 }],
      removes: [],
    },
  });
  const ph13 = ariaLayer.children[0];
  assert.equal(ph13.getAttribute("aria-hidden"), "true");
  workerRef.onmessage({ data: { type: "setTextInput", active: false, multiline: false, sessionGen: 2, textBridgeNodeID: 0, textBridgeLinkSeq: 6, x: 0, y: 0, w: 0, h: 0, caretX: 0, caretY: 0, caretH: 0 } });
  assert.equal(ph13.hasAttribute("aria-hidden"), false);
  assert.equal(ph13.getAttribute("aria-label"), "Restore");
  assert.equal(ph13.getAttribute("tabindex"), "-1");
  // R1 P1-1: when window is blurred (shouldAutoFocus()==false) and focus sits on the leaf placeholder,
  // activation/patch degrades by stripping role/attrs without setting aria-hidden="true";
  // win.focus moves focus off the placeholder and retroactively applies aria-hidden="true".
  workerRef.onmessage({
    data: {
      type: "axApplyPatch", patchSeq: 8, fullReset: true, focusNodeID: 14, modalNodeID: 0,
      textBridgeNodeID: 0, textBridgeLinkSeq: 6,
      upserts: [{ id: 14, parentID: 0, tag: "div", role: "textbox", text: "P14", winX: 1, winY: 2, w: 80, h: 24, actionEpoch: 1, focusable: true, attrs: { "aria-label": "Unfocused" }, childIDs: [], ownsIDs: [], controlsIDs: [], activeDescID: 0 }],
      removes: [],
    },
  });
  const ph14 = ariaLayer.children[0];
  doc.activeElement = ph14;
  osFocused = false;
  winT.emit("blur");
  workerRef.onmessage({
    data: { type: "setTextInput", active: true, multiline: false, sessionGen: 3, textBridgeNodeID: 14, textBridgeLinkSeq: 7, x: 1, y: 2, w: 80, h: 24, caretX: 1, caretY: 2, caretH: 18 },
  });
  assert.equal(doc.activeElement, ph14);
  assert.equal(ph14.hasAttribute("aria-hidden"), false);
  assert.equal(ph14.hasAttribute("role"), false);
  assert.equal(ariaHiddenViolations, 0);
  osFocused = true;
  winT.emit("focus");
  assert.notEqual(doc.activeElement, ph14);
  assert.equal(ph14.getAttribute("aria-hidden"), "true");
  assert.equal(ariaHiddenViolations, 0);
  ctrl.finalize(0, "");

  // Scenario B: State C-2 multiline <textarea> omits role when rec.role !== "textbox" & never writes text node.
  const cWinT = makeFakeTarget();
  const cDocT = makeFakeTarget();
  const cBody = makeRichEl("body");
  const cCanvas = makeRichEl("canvas");
  cBody.appendChild(cCanvas);
  let cOSFocused = true;
  let cWorker = null;
  const cPosted = [];
  const cDoc = {
    body: cBody,
    activeElement: cCanvas,
    visibilityState: "visible",
    hasFocus: () => cOSFocused,
    addEventListener: cDocT.addEventListener.bind(cDocT),
    createTextNode: makeTextNode,
    createElement(tag) {
      const el = makeRichEl(tag);
      el.focus = () => { el.focused = true; cDoc.activeElement = el; };
      return el;
    },
  };
  cCanvas.focus = () => { cCanvas.focused = true; cDoc.activeElement = cCanvas; };
  const cCtrl = createHostController({
    win: { innerWidth: 640, innerHeight: 480, devicePixelRatio: 1, matchMedia: () => null, addEventListener: cWinT.addEventListener.bind(cWinT) },
    doc: cDoc, canvas: cCanvas, container: cBody, isMac: false, forceTextarea: true, createResizeObserver: null,
    createWorker: () => {
      cWorker = { onmessage: null, onerror: null, postMessage(d) { cPosted.push(d); }, terminate() {} };
      return cWorker;
    },
  });
  activeDocRef = cDoc;
  cCtrl.start();
  cWorker.onmessage({ data: { type: "setVisible", visible: true } });
  cBody.children.find((e) => e.className === "ambi-ax-sentinel").emit("click", {});
  cWorker.onmessage({
    data: {
      type: "axApplyPatch", patchSeq: 1, fullReset: true, focusNodeID: 20, modalNodeID: 0,
      textBridgeNodeID: 20, textBridgeLinkSeq: 1,
      upserts: [{ id: 20, parentID: 0, tag: "div", role: "combobox", text: "NoLeak", winX: 1, winY: 2, w: 80, h: 40, actionEpoch: 1, focusable: true, attrs: { "aria-label": "TA-Combo" }, childIDs: [], ownsIDs: [], controlsIDs: [], activeDescID: 0 }],
      removes: [],
    },
  });
  cWorker.onmessage({ data: { type: "setTextInput", active: true, multiline: true, sessionGen: 1, textBridgeNodeID: 20, textBridgeLinkSeq: 1, x: 1, y: 2, w: 80, h: 40, caretX: 1, caretY: 2, caretH: 20 } });
  const getCHost = () => cBody.children.find((e) => e.className === "ambi-edit-host");
  let cTA = getCHost();
  assert.equal(cTA.tagName, "TEXTAREA");
  assert.equal(cTA.hasAttribute("role"), false); // W3C ARIA in HTML 1.2
  assert.equal(cTA.value, "");
  assert.equal(cTA.childNodes.length, 0);

  // R3: Blur/focusout during native composition physically replaces <textarea>,
  // drops late compositionend on old host, rejects orphan !composing compositionend,
  // and lets post-refocus plain input without keydown commit immediately.
  cTA.emit("compositionstart", {});
  const oldCUpdHost = cTA;
  cOSFocused = false;
  const beforeCBlurCompUpd = cPosted.length;
  cTA.value = "drop-upd";
  cTA.emit("compositionupdate", { data: "drop-upd", timeStamp: 9 });
  cTA = getCHost();
  assert.notEqual(cTA, oldCUpdHost);
  assert.equal(oldCUpdHost.removed, true);
  assert.equal(new Uint8Array(cPosted[beforeCBlurCompUpd])[0], 9);
  assert.equal(new DataView(cPosted[beforeCBlurCompUpd]).getUint16(2, true), 0);
  const beforeCLateOld = cPosted.length;
  oldCUpdHost.value = "late-old-c";
  oldCUpdHost.emit("compositionend", { timeStamp: 9.1 });
  assert.equal(cPosted.length, beforeCLateOld);

  // Unfocused compositionstart replaces the host.
  const hostBeforeCStart = cTA;
  const beforeCBlurStart = cPosted.length;
  cTA.emit("compositionstart", { timeStamp: 9.2 });
  cTA = getCHost();
  assert.notEqual(cTA, hostBeforeCStart);
  assert.equal(new Uint8Array(cPosted[beforeCBlurStart])[0], 9);
  assert.equal(new DataView(cPosted[beforeCBlurStart]).getUint16(2, true), 0);

  // Unfocused plain input clears slot without replacing host; orphan !composing compositionend never commits.
  const hostBeforeCPlain = cTA;
  const beforeCPlain = cPosted.length;
  cTA.value = "drop";
  cTA.emit("input", { isComposing: false, timeStamp: 9.3 });
  assert.equal(getCHost(), hostBeforeCPlain);
  assert.equal(cTA.value, "");
  assert.equal(cPosted.length, beforeCPlain);

  cOSFocused = true;
  cDoc.activeElement = cTA;
  const beforeCOrphan = cPosted.length;
  cTA.value = "orphan-c";
  cTA.emit("compositionend", { timeStamp: 9.4 });
  assert.equal(cTA.value, "");
  assert.equal(new Uint8Array(cPosted[beforeCOrphan])[0], 9);
  assert.equal(new DataView(cPosted[beforeCOrphan]).getUint16(2, true), 0);

  // Normal plain commit resumes without keydown.
  const beforeCResume = cPosted.length;
  cTA.value = "Q";
  cTA.emit("input", { isComposing: false, timeStamp: 9.45 });
  assert.equal(new Uint8Array(cPosted[beforeCResume])[0], 10);

  // Unfocused input(isComposing:true) replaces host.
  const hostBeforeCCompIn = cTA;
  cOSFocused = false;
  const beforeCBlurCompIn = cPosted.length;
  cTA.value = "drop-in";
  cTA.emit("input", { isComposing: true, timeStamp: 9.5 });
  cTA = getCHost();
  assert.notEqual(cTA, hostBeforeCCompIn);
  assert.equal(new Uint8Array(cPosted[beforeCBlurCompIn])[0], 9);
  assert.equal(new DataView(cPosted[beforeCBlurCompIn]).getUint16(2, true), 0);

  // Silent win.blur and same-doc focusout while composing on C-2 also replace without stealing focus.
  cOSFocused = true;
  cDoc.activeElement = cTA;
  cTA.emit("compositionstart", {});
  const hostBeforeCFocusout = cTA;
  cDoc.activeElement = cCanvas;
  cDocT.emit("focusout", { target: hostBeforeCFocusout, relatedTarget: cCanvas, timeStamp: 10 });
  cTA = getCHost();
  assert.notEqual(cTA, hostBeforeCFocusout);
  assert.equal(cDoc.activeElement, cCanvas);

  cDoc.activeElement = cTA;
  cTA.emit("compositionstart", {});
  const hostBeforeCWinBlur = cTA;
  cOSFocused = false;
  cWinT.emit("blur", { timeStamp: 10.5 });
  cTA = getCHost();
  assert.notEqual(cTA, hostBeforeCWinBlur);
  assert.equal(cDoc.activeElement, cBody);
  assert.equal(ariaHiddenViolations, 0);
  cCtrl.finalize(0, "");

  // FOLLOWUPS #118: out-of-order visibilitychange(visible) before pageshow(persisted=true)
  // drops active setTextInput while pageSuspended=true, then repush after pageshow mounts
  // EditHost with the same sessionGen and mirrors the linked AX node.
  const bWinT = makeFakeTarget();
  const bDocT = makeFakeTarget();
  const bBody = makeRichEl("body");
  const bCanvas = makeRichEl("canvas");
  bCanvas._rect = { left: 0, top: 0, width: 400, height: 300 };
  bBody.appendChild(bCanvas);
  const bPosted = [];
  const bWorker = { onmessage: null, onerror: null, postMessage(m) { bPosted.push(m); }, terminate() {} };
  const bDoc = {
    body: bBody,
    documentElement: bBody,
    activeElement: bCanvas,
    visibilityState: "visible",
    hasFocus: () => true,
    createElement(tag) {
      const el = makeRichEl(tag);
      el.focus = () => { el.focused = true; bDoc.activeElement = el; };
      return el;
    },
    addEventListener: bDocT.addEventListener.bind(bDocT),
    emit: bDocT.emit.bind(bDocT),
  };
  activeDocRef = bDoc;
  const bWin = {
    devicePixelRatio: 1,
    innerWidth: 400,
    innerHeight: 300,
    addEventListener: bWinT.addEventListener.bind(bWinT),
    emit: bWinT.emit.bind(bWinT),
    matchMedia: () => ({ matches: false, addEventListener() {} }),
  };
  const bCtrl = createHostController({
    win: bWin,
    doc: bDoc,
    canvas: bCanvas,
    container: bBody,
    createWorker: () => bWorker,
    createResizeObserver: () => ({ observe() {}, disconnect() {} }),
  });
  bCtrl.start();
  bWorker.onmessage({ data: { type: "setVisible", visible: true } });
  bBody.children.find((e) => e.className === "ambi-ax-sentinel").emit("click", {});
  const bfPatch = (seq, linkSeq) => ({
    type: "axApplyPatch",
    patchSeq: seq,
    fullReset: true,
    focusNodeID: 2,
    modalNodeID: 0,
    textBridgeNodeID: 2,
    textBridgeLinkSeq: linkSeq,
    upserts: [
      { id: 1, parentID: 0, tag: "div", role: "application", winX: 0, winY: 0, w: 400, h: 300, attrs: {}, childIDs: [2] },
      { id: 2, parentID: 1, tag: "input", role: "textbox", winX: 10, winY: 20, w: 120, h: 28, focusable: true, attrs: { "aria-label": "BF Field" } },
    ],
    removes: [],
  });
  bWorker.onmessage({ data: bfPatch(1, 1) });
  bWorker.onmessage({ data: { type: "setTextInput", active: true, multiline: false, sessionGen: 1, textBridgeNodeID: 2, textBridgeLinkSeq: 1, x: 10, y: 20, w: 120, h: 28, caretX: 14, caretY: 22, caretH: 18 } });
  assert.equal(bCtrl.getState().hasEditHost, true);

  bWinT.emit("pagehide", { persisted: true });
  bWorker.onmessage({ data: { type: "setTextInput", active: false, multiline: false, sessionGen: 2, textBridgeNodeID: 0, textBridgeLinkSeq: 2, x: 0, y: 0, w: 0, h: 0, caretX: 0, caretY: 0, caretH: 0 } });
  bWorker.onmessage({ data: { type: "axClear", patchSeq: 2, textBridgeLinkSeq: 2 } });

  // Early visibilitychange(visible) before pageshow(persisted=true): active setTextInput dropped.
  bDoc.visibilityState = "visible";
  bDocT.emit("visibilitychange", {});
  bWorker.onmessage({ data: { type: "setTextInput", active: true, multiline: false, sessionGen: 3, textBridgeNodeID: 0, textBridgeLinkSeq: 2, x: 10, y: 20, w: 120, h: 28, caretX: 14, caretY: 22, caretH: 18 } });
  assert.equal(bCtrl.getState().hasEditHost, false);
  assert.equal(bCtrl.getState().textBridgeSessionGen, 2);

  // pageshow(persisted=true) clears pageSuspended; worker sends fullReset patch then repushed setTextInput(gen=3).
  bWinT.emit("pageshow", { persisted: true });
  bWorker.onmessage({ data: bfPatch(3, 3) });
  bWorker.onmessage({ data: { type: "setTextInput", active: true, multiline: false, sessionGen: 3, textBridgeNodeID: 2, textBridgeLinkSeq: 3, x: 10, y: 20, w: 120, h: 28, caretX: 14, caretY: 22, caretH: 18 } });
  const bHost = bBody.children.find((e) => e.className === "ambi-edit-host");
  assert.ok(bHost, "expected EditHost mounted after BFCache repush");
  assert.equal(bCtrl.getState().textBridgeActive, true);
  assert.equal(bCtrl.getState().textBridgeSessionGen, 3);
  assert.equal(bHost.getAttribute("aria-label"), "BF Field");
  assert.equal(ariaHiddenViolations, 0);
  bCtrl.finalize(0, "");
}

// Full DOM fake supporting parentNode, insertBefore, removeChild, firstChild, nextSibling, replaceWith, removeAttribute, isConnected, inert.
function makeRichEl(tag, ownerDoc) {
  const attrs = new Map();
  const children = [];
  const childNodes = [];
  const target = makeFakeTarget();
  const setOrderLog = [];
  let minV = "";
  let maxV = "";
  let stepV = "";
  let valV = "";
  const el = {
    nodeType: 1,
    tagName: tag.toUpperCase(),
    nodeName: tag.toUpperCase(),
    type: "",
    id: "",
    className: "",
    hidden: false,
    inert: false,
    tabIndex: 0,
    textContent: "",
    style: {},
    parentNode: null,
    children,
    childNodes,
    removed: false,
    focused: false,
    isConnected: true,
    _setOrder: setOrderLog,
    get firstChild() { return childNodes[0] ?? null; },
    get nextSibling() {
      if (!el.parentNode) return null;
      const idx = el.parentNode.childNodes.indexOf(el);
      return idx >= 0 ? (el.parentNode.childNodes[idx + 1] ?? null) : null;
    },
    get min() { return minV; },
    set min(v) { minV = String(v); setOrderLog.push("min"); },
    get max() { return maxV; },
    set max(v) { maxV = String(v); setOrderLog.push("max"); },
    get step() { return stepV; },
    set step(v) { stepV = String(v); setOrderLog.push("step:" + v); },
    get value() { return valV; },
    set value(v) { valV = String(v); setOrderLog.push("value"); },
    setAttribute(k, v) { attrs.set(k, String(v)); },
    getAttribute(k) { return attrs.get(k); },
    removeAttribute(k) { attrs.delete(k); },
    hasAttribute(k) { return attrs.has(k); },
    appendChild(child) {
      if (child.parentNode && child.parentNode !== el) {
        child.parentNode.removeChild(child);
      }
      const nIdx = childNodes.indexOf(child);
      if (nIdx >= 0) childNodes.splice(nIdx, 1);
      childNodes.push(child);
      if (child.nodeType === 1) {
        const idx = children.indexOf(child);
        if (idx >= 0) children.splice(idx, 1);
        children.push(child);
      }
      child.parentNode = el;
      child.isConnected = el.isConnected;
      return child;
    },
    insertBefore(child, ref) {
      if (child.parentNode) {
        child.parentNode.removeChild(child);
      }
      const nRefIdx = ref ? childNodes.indexOf(ref) : -1;
      if (nRefIdx >= 0) childNodes.splice(nRefIdx, 0, child);
      else childNodes.push(child);
      if (child.nodeType === 1) {
        const refElIdx = ref && ref.nodeType === 1 ? children.indexOf(ref) : -1;
        if (refElIdx >= 0) children.splice(refElIdx, 0, child);
        else children.push(child);
      }
      child.parentNode = el;
      child.isConnected = el.isConnected;
      return child;
    },
    removeChild(child) {
      const nIdx = childNodes.indexOf(child);
      if (nIdx >= 0) childNodes.splice(nIdx, 1);
      if (child.nodeType === 1) {
        const idx = children.indexOf(child);
        if (idx >= 0) children.splice(idx, 1);
      }
      if (child.parentNode === el) child.parentNode = null;
      child.isConnected = false;
      return child;
    },
    replaceWith(next) {
      if (el.parentNode) {
        el.parentNode.insertBefore(next, el);
        el.parentNode.removeChild(el);
      }
      el.removed = true;
    },
    remove() {
      if (el.parentNode) el.parentNode.removeChild(el);
      el.removed = true;
      el.isConnected = false;
    },
    focus() {
      el.focused = true;
      if (ownerDoc) ownerDoc.activeElement = el;
    },
    getBoundingClientRect() { return el._rect || { left: 0, top: 0, width: 0, height: 0 }; },
    transferControlToOffscreen() { return { __offscreen: true }; },
    addEventListener: target.addEventListener.bind(target),
    emit: target.emit.bind(target),
    listenerCount: target.listenerCount.bind(target),
  };
  return el;
}

function makeTextNode(text) {
  const tn = {
    nodeType: 3,
    nodeValue: String(text),
    parentNode: null,
    isConnected: true,
    remove() {
      if (tn.parentNode) tn.parentNode.removeChild(tn);
      tn.isConnected = false;
    },
  };
  return tn;
}

async function testHostRelationProjection(mod) {
  const { createHostController } = mod;
  const winT = makeFakeTarget();
  const docT = makeFakeTarget();
  const body = makeRichEl("body");
  const canvas = makeRichEl("canvas");
  body.appendChild(canvas);
  let workerRef = null;
  const doc = {
    body,
    activeElement: canvas,
    visibilityState: "visible",
    hasFocus: () => true,
    addEventListener: docT.addEventListener.bind(docT),
    createTextNode: makeTextNode,
    createElement(tag) {
      const el = makeRichEl(tag);
      el.focus = () => { el.focused = true; doc.activeElement = el; };
      return el;
    },
  };
  canvas.focus = () => { canvas.focused = true; doc.activeElement = canvas; };
  const ctrl = createHostController({
    win: { innerWidth: 640, innerHeight: 480, devicePixelRatio: 1, matchMedia: () => null, addEventListener: winT.addEventListener.bind(winT) },
    doc, canvas, container: body, isMac: false, forceTextarea: true, createResizeObserver: null,
    createWorker: () => {
      workerRef = { onmessage: null, onerror: null, postMessage() {}, terminate() {} };
      return workerRef;
    },
  });
  ctrl.start();
  workerRef.onmessage({ data: { type: "setVisible", visible: true } });
  body.children.find((e) => e.className === "ambi-ax-sentinel").emit("click", {});
  const ariaLayer = body.children.find((e) => e.className === "ambi-aria-layer");
  assert.ok(ariaLayer, "missing ariaLayer for relation projection test");

  // Step 1: non-array omitted fields + array relation IDs write aria-labelledby/aria-describedby.
  workerRef.onmessage({
    data: {
      type: "axApplyPatch", patchSeq: 1, fullReset: true, focusNodeID: 10, modalNodeID: 0,
      textBridgeNodeID: 0, textBridgeLinkSeq: 0,
      upserts: [
        { id: 2, parentID: 0, tag: "div", role: "", text: "Username", winX: 0, winY: 0, w: 40, h: 16, actionEpoch: 0, focusable: false, attrs: {}, childIDs: [], ownsIDs: [], controlsIDs: [], activeDescID: 0 },
        { id: 3, parentID: 0, tag: "div", role: "", text: "Required", winX: 0, winY: 20, w: 40, h: 16, actionEpoch: 0, focusable: false, attrs: {}, childIDs: [], ownsIDs: [], controlsIDs: [], activeDescID: 0 },
        { id: 10, parentID: 0, tag: "div", role: "textbox", text: "", winX: 0, winY: 40, w: 120, h: 24, actionEpoch: 1, focusable: true, attrs: {}, childIDs: [], ownsIDs: [], controlsIDs: [], activeDescID: 0, labelledByIDs: [2], describedByIDs: [3] },
      ],
      removes: [],
    },
  });
  const el2 = ariaLayer.children[0];
  const el3 = ariaLayer.children[1];
  const el10 = ariaLayer.children[2];
  assert.equal(el10.getAttribute("aria-labelledby"), el2.id);
  assert.equal(el10.getAttribute("aria-describedby"), el3.id);

  // Step 2: editHost mirrors relation attrs & suppressPlaceholder clears placeholder attrs.
  workerRef.onmessage({
    data: { type: "setTextInput", active: true, multiline: false, sessionGen: 1, textBridgeNodeID: 10, textBridgeLinkSeq: 1, x: 0, y: 40, w: 120, h: 24, caretX: 0, caretY: 40, caretH: 18 },
  });
  const editHost = body.children.find((e) => e.tagName === "TEXTAREA" || e.tagName === "INPUT");
  assert.ok(editHost, "missing editHost in relation projection test");
  assert.equal(editHost.getAttribute("aria-labelledby"), el2.id);
  assert.equal(editHost.getAttribute("aria-describedby"), el3.id);
  assert.equal(el10.hasAttribute("aria-labelledby"), false);
  assert.equal(el10.hasAttribute("aria-describedby"), false);

  // Dynamic clear on linked editHost removes mirrored relation attrs.
  workerRef.onmessage({
    data: {
      type: "axApplyPatch", patchSeq: 2, fullReset: false, focusNodeID: 10, modalNodeID: 0,
      textBridgeNodeID: 10, textBridgeLinkSeq: 1,
      upserts: [
        { id: 10, parentID: 0, tag: "div", role: "textbox", text: "", winX: 0, winY: 40, w: 120, h: 24, actionEpoch: 1, focusable: true, attrs: {}, childIDs: [], ownsIDs: [], controlsIDs: [], activeDescID: 0, labelledByIDs: [], describedByIDs: [] },
      ],
      removes: [],
    },
  });
  assert.equal(editHost.hasAttribute("aria-labelledby"), false);
  assert.equal(editHost.hasAttribute("aria-describedby"), false);

  // Re-bind then deactivate editHost -> clearHostMirror clears host, restorePlaceholder restores el10.
  workerRef.onmessage({
    data: {
      type: "axApplyPatch", patchSeq: 3, fullReset: false, focusNodeID: 10, modalNodeID: 0,
      textBridgeNodeID: 10, textBridgeLinkSeq: 1,
      upserts: [
        { id: 10, parentID: 0, tag: "div", role: "textbox", text: "", winX: 0, winY: 40, w: 120, h: 24, actionEpoch: 1, focusable: true, attrs: {}, childIDs: [], ownsIDs: [], controlsIDs: [], activeDescID: 0, labelledByIDs: [2], describedByIDs: [3] },
      ],
      removes: [],
    },
  });
  assert.equal(editHost.getAttribute("aria-labelledby"), el2.id);
  workerRef.onmessage({ data: { type: "setTextInput", active: false, multiline: false, sessionGen: 2, textBridgeNodeID: 0, textBridgeLinkSeq: 2, x: 0, y: 0, w: 0, h: 0, caretX: 0, caretY: 0, caretH: 0 } });
  assert.equal(editHost.hasAttribute("aria-labelledby"), false);
  assert.equal(editHost.hasAttribute("aria-describedby"), false);
  assert.equal(el10.getAttribute("aria-labelledby"), el2.id);
  assert.equal(el10.getAttribute("aria-describedby"), el3.id);

  // Step 3: empty arrays clear attrs; role="none" strips all 5 relation attrs via clearRelationAttrs.
  workerRef.onmessage({
    data: {
      type: "axApplyPatch", patchSeq: 4, fullReset: false, focusNodeID: 10, modalNodeID: 0,
      textBridgeNodeID: 0, textBridgeLinkSeq: 2,
      upserts: [
        { id: 10, parentID: 0, tag: "div", role: "textbox", text: "", winX: 0, winY: 40, w: 120, h: 24, actionEpoch: 1, focusable: true, attrs: {}, childIDs: [], ownsIDs: [], controlsIDs: [], activeDescID: 0, labelledByIDs: [], describedByIDs: [] },
      ],
      removes: [],
    },
  });
  assert.equal(el10.hasAttribute("aria-labelledby"), false);
  assert.equal(el10.hasAttribute("aria-describedby"), false);

  workerRef.onmessage({
    data: {
      type: "axApplyPatch", patchSeq: 5, fullReset: false, focusNodeID: 10, modalNodeID: 0,
      textBridgeNodeID: 0, textBridgeLinkSeq: 2,
      upserts: [
        { id: 10, parentID: 0, tag: "div", role: "textbox", text: "", winX: 0, winY: 40, w: 120, h: 24, actionEpoch: 1, focusable: true, attrs: {}, childIDs: [2], ownsIDs: [2], controlsIDs: [2], activeDescID: 2, labelledByIDs: [2], describedByIDs: [3] },
      ],
      removes: [],
    },
  });
  assert.equal(el10.getAttribute("aria-labelledby"), el2.id);
  workerRef.onmessage({
    data: {
      type: "axApplyPatch", patchSeq: 6, fullReset: false, focusNodeID: 0, modalNodeID: 0,
      textBridgeNodeID: 0, textBridgeLinkSeq: 2,
      upserts: [
        { id: 10, parentID: 0, tag: "div", role: "none", text: "", winX: 0, winY: 40, w: 120, h: 24, actionEpoch: 1, focusable: false, attrs: {}, childIDs: [], ownsIDs: [], controlsIDs: [], activeDescID: 0, labelledByIDs: [], describedByIDs: [] },
      ],
      removes: [],
    },
  });
  for (const attr of ["aria-owns", "aria-controls", "aria-activedescendant", "aria-labelledby", "aria-describedby"]) {
    assert.equal(el10.hasAttribute(attr), false, `role=none kept ${attr}`);
  }
  ctrl.finalize(0, "");
}

async function testWebCacheAndParallelBoot5B2(hostMod, workerMod) {
  const { resolveBundleAssets, DEFAULT_BUNDLE_ASSETS, createHostController } = hostMod;
  const {
    normalizeWorkerAssets,
    createWasmBootstrapGate,
    compileWasmInWorker,
    bootWorkerRuntime,
    createWorkerRuntime,
  } = workerMod;

  // Minimal valid WebAssembly module (magic + version 1).
  const minimalWasm = new Uint8Array([0x00, 0x61, 0x73, 0x6d, 0x01, 0x00, 0x00, 0x00]);
  const realModule = await WebAssembly.compile(minimalWasm);

  // 1. resolveBundleAssets: valid, partial fallback, malformed JSON, traversal/absolute URLs, frozen.
  assert.deepEqual(resolveBundleAssets(null), DEFAULT_BUNDLE_ASSETS);
  assert.deepEqual(resolveBundleAssets({}), DEFAULT_BUNDLE_ASSETS);
  assert.equal(Object.isFrozen(resolveBundleAssets(null)), true);
  const makeAssetDoc = (text) => ({ getElementById: (id) => (id === "ambi-bundle-assets" ? { textContent: text } : null) });
  assert.deepEqual(resolveBundleAssets(makeAssetDoc("{bad")), DEFAULT_BUNDLE_ASSETS);
  assert.deepEqual(resolveBundleAssets(makeAssetDoc("[]")), DEFAULT_BUNDLE_ASSETS);
  assert.deepEqual(
    resolveBundleAssets(makeAssetDoc(JSON.stringify({
      worker: "./worker.0123456789abcdef.mjs",
      gpuExecutor: "./../evil.mjs",
      webgl2Executor: "https://evil.example/gl2.mjs",
      webgl2Shaders: "./sub/shaders.mjs",
      wasmExec: "./foo..bar.js",
      appWasm: "./app.fedcba9876543210.wasm",
    }))),
    {
      worker: "./worker.0123456789abcdef.mjs",
      gpuExecutor: "./gpu_executor.mjs",
      webgl2Executor: "./webgl2_executor.mjs",
      webgl2Shaders: "./webgl2_shaders_gen.mjs",
      wasmExec: "./wasm_exec.js",
      appWasm: "./app.fedcba9876543210.wasm",
    },
  );

  // 2. Host with win present and NO win.fetch must NOT fall back to globalThis.fetch.
  const origGlobalFetch = globalThis.fetch;
  globalThis.fetch = () => {
    throw new Error("globalThis.fetch must not be called when env.win lacks win.fetch");
  };
  try {
    const postedNoFetch = [];
    const seenWorkerURLs = [];
    const ctrlNoFetch = createHostController({
      win: { innerWidth: 640, innerHeight: 480, devicePixelRatio: 1, matchMedia: () => null, addEventListener() {} },
      doc: {
        body: makeFakeElement("body"),
        visibilityState: "visible",
        hasFocus: () => true,
        createElement: makeFakeElement,
        getElementById: (id) => (id === "ambi-bundle-assets" ? { textContent: JSON.stringify({ worker: "./worker.aaaaaaaaaaaaaaaa.mjs", appWasm: "./app.bbbbbbbbbbbbbbbb.wasm" }) } : null),
      },
      baseURL: "http://127.0.0.1:9999/",
      createResizeObserver: null,
      createWorker: (url) => {
        seenWorkerURLs.push(url);
        return { onmessage: null, onerror: null, postMessage: (m) => postedNoFetch.push(m), terminate() {} };
      },
    });
    ctrlNoFetch.start();
    assert.deepEqual(seenWorkerURLs, ["http://127.0.0.1:9999/worker.aaaaaaaaaaaaaaaa.mjs"]);
    assert.equal(postedNoFetch.length, 1);
    assert.equal(postedNoFetch[0].wasmPrecompile, false);
    assert.equal(ctrlNoFetch.getState().wasmBootPhase, "fallback-worker");
    ctrlNoFetch.finalize(0, "");
    assert.equal(ctrlNoFetch.getState().wasmBootPhase, "fallback-worker");
  } finally {
    globalThis.fetch = origGlobalFetch;
  }

  // 3. Helper to build minimal host harness with win.fetch and controllable WebAssembly.compileStreaming.
  function makeHostHarness({ search = "", fetchFn, compileStreamingFn, postHook, terminateFn }) {
    const posted = [];
    const workerURLs = [];
    const terminated = [];
    const workerObj = {
      onmessage: null,
      onerror: null,
      postMessage(msg) {
        if (postHook) postHook(msg, workerObj);
        posted.push(msg);
      },
      terminate() {
        if (terminateFn) terminateFn();
      },
    };
    const win = {
      innerWidth: 661,
      innerHeight: 480,
      devicePixelRatio: 1,
      location: { href: "http://127.0.0.1:8080/" + search, search },
      matchMedia: () => null,
      addEventListener() {},
      fetch: fetchFn,
    };
    const doc = {
      body: makeFakeElement("body"),
      baseURI: "http://127.0.0.1:8080/",
      visibilityState: "visible",
      hasFocus: () => true,
      createElement: makeFakeElement,
      getElementById: (id) => (id === "ambi-bundle-assets" ? {
        textContent: JSON.stringify({
          worker: "./worker.1111111111111111.mjs",
          gpuExecutor: "./gpu_executor.2222222222222222.mjs",
          webgl2Executor: "./webgl2_executor.3333333333333333.mjs",
          webgl2Shaders: "./webgl2_shaders_gen.4444444444444444.mjs",
          wasmExec: "./wasm_exec.5555555555555555.js",
          appWasm: "./app.6666666666666666.wasm",
        }),
      } : null),
    };
    const ctrl = createHostController({
      win,
      doc,
      createResizeObserver: null,
      WebAssembly: { compileStreaming: compileStreamingFn },
      onTerminated: (ev) => terminated.push(ev),
      createWorker: (url) => {
        workerURLs.push(url);
        return workerObj;
      },
    });
    return { ctrl, posted, workerURLs, terminated, win, workerObj };
  }

  // 3a. Happy path: same-tick fetch bound to win, forceWebGL2 parsed from search, wasmReady sent.
  let boundThisOK = false;
  let capturedFetchArgs = null;
  const hOK = makeHostHarness({
    search: "?backend=webgl2",
    fetchFn(url, opts) {
      boundThisOK = this === hOK.win;
      capturedFetchArgs = { url, opts };
      return Promise.resolve({ ok: true, status: 200 });
    },
    compileStreamingFn: async (respPromise) => {
      await respPromise;
      return realModule;
    },
  });
  hOK.ctrl.start();
  assert.equal(boundThisOK, true);
  assert.deepEqual(hOK.workerURLs, ["http://127.0.0.1:8080/worker.1111111111111111.mjs"]);
  assert.equal(capturedFetchArgs.url, "http://127.0.0.1:8080/app.6666666666666666.wasm");
  assert.equal(capturedFetchArgs.opts.mode, "no-cors");
  assert.equal(capturedFetchArgs.opts.credentials, "include");
  assert.equal(hOK.posted[0].forceWebGL2, true);
  assert.equal(hOK.posted[0].wasmPrecompile, true);
  assert.equal(hOK.ctrl.getState().wasmBootPhase, "loading");
  await flushMicrotasks(8);
  assert.equal(hOK.ctrl.getState().wasmBootPhase, "ready");
  assert.equal(hOK.posted[1].type, "wasmReady");
  assert.equal(hOK.posted[1].module, realModule);
  hOK.ctrl.finalize(0, "");
  assert.equal(hOK.ctrl.getState().wasmBootPhase, "ready");

  // 3b. postMessage(wasmReady) throws DataCloneError -> fallback-worker + wasmFallback.
  const hClone = makeHostHarness({
    fetchFn: () => Promise.resolve({ ok: true, status: 200 }),
    compileStreamingFn: async (p) => { await p; return realModule; },
    postHook(msg) {
      if (msg.type === "wasmReady") {
        throw Object.assign(new Error("cannot clone module"), { name: "DataCloneError" });
      }
    },
  });
  hClone.ctrl.start();
  await flushMicrotasks(8);
  assert.equal(hClone.ctrl.getState().wasmBootPhase, "fallback-worker");
  assert.equal(hClone.posted[1].type, "wasmFallback");
  hClone.ctrl.finalize(0, "");

  // 3c. postMessage(wasmReady) and postMessage(wasmFallback) both throw -> failed + finalize(1).
  const hCloneFail = makeHostHarness({
    fetchFn: () => Promise.resolve({ ok: true, status: 200 }),
    compileStreamingFn: async (p) => { await p; return realModule; },
    postHook(msg) {
      if (msg.type === "wasmReady") throw new Error("clone fail");
      if (msg.type === "wasmFallback") throw new Error("fallback post fail");
    },
  });
  hCloneFail.ctrl.start();
  await flushMicrotasks(8);
  assert.equal(hCloneFail.ctrl.getState().wasmBootPhase, "failed");
  assert.equal(hCloneFail.terminated.length, 1);
  assert.equal(hCloneFail.terminated[0].code, 1);
  assert.match(hCloneFail.terminated[0].error, /fallback post fail/);

  // 3d. compileStreaming rejects (including HTTP 404) -> failed + wasmError; respPromise rejection swallowed.
  const h404 = makeHostHarness({
    fetchFn: () => Promise.resolve({ ok: false, status: 404 }),
    compileStreamingFn: async (p) => { await p; return realModule; },
  });
  h404.ctrl.start();
  await flushMicrotasks(8);
  assert.equal(h404.ctrl.getState().wasmBootPhase, "failed");
  assert.equal(h404.posted[1].type, "wasmError");
  assert.match(h404.posted[1].error, /HTTP 404/);
  h404.ctrl.finalize(1, "done");

  // 3e. Synchronous fetch throw + throwing wasmError postMessage -> finalize(1, errText).
  const hSyncFetchErr = makeHostHarness({
    fetchFn: () => { throw new Error("sync fetch boom"); },
    compileStreamingFn: async () => realModule,
    postHook(msg) {
      if (msg.type === "wasmError") throw new Error("worker dead");
    },
  });
  hSyncFetchErr.ctrl.start();
  assert.equal(hSyncFetchErr.ctrl.getState().wasmBootPhase, "failed");
  assert.equal(hSyncFetchErr.terminated.length, 1);
  assert.match(hSyncFetchErr.terminated[0].error, /sync fetch boom/);

  // 3f. Synchronous compileStreaming throw -> failed + wasmError.
  const hSyncCompileErr = makeHostHarness({
    fetchFn: () => Promise.reject(new Error("network fail")),
    compileStreamingFn: () => { throw new Error("sync compile boom"); },
  });
  hSyncCompileErr.ctrl.start();
  await flushMicrotasks(4);
  assert.equal(hSyncCompileErr.ctrl.getState().wasmBootPhase, "failed");
  assert.equal(hSyncCompileErr.posted[1].type, "wasmError");
  assert.match(hSyncCompileErr.posted[1].error, /sync compile boom/);
  hSyncCompileErr.ctrl.finalize(1, "done");

  // 3g. finalize() while loading transitions to aborted and fires AbortSignal.
  let abortSignal = null;
  let rejectPendingFetch = null;
  const hAbort = makeHostHarness({
    fetchFn: (_url, opts) => new Promise((_resolve, reject) => {
      abortSignal = opts.signal;
      rejectPendingFetch = reject;
    }),
    compileStreamingFn: async (p) => { await p; return realModule; },
  });
  hAbort.ctrl.start();
  assert.equal(hAbort.ctrl.getState().wasmBootPhase, "loading");
  hAbort.ctrl.finalize(0, "cancel");
  assert.equal(hAbort.ctrl.getState().wasmBootPhase, "aborted");
  assert.equal(abortSignal.aborted, true);
  rejectPendingFetch(Object.assign(new Error("aborted"), { name: "AbortError" }));
  await flushMicrotasks(6);
  assert.equal(hAbort.posted.length, 1);

  // 4. normalizeWorkerAssets validates relative safe paths and resolves against baseURL.
  assert.deepEqual(
    normalizeWorkerAssets(
      { gpuExecutor: "./gpu_executor.aaaaaaaaaaaaaaaa.mjs", appWasm: "../bad.wasm" },
      "http://127.0.0.1:8080/worker.mjs",
    ),
    {
      gpuExecutor: "http://127.0.0.1:8080/gpu_executor.aaaaaaaaaaaaaaaa.mjs",
      webgl2Executor: "http://127.0.0.1:8080/webgl2_executor.mjs",
      webgl2Shaders: "http://127.0.0.1:8080/webgl2_shaders_gen.mjs",
      wasmExec: "http://127.0.0.1:8080/wasm_exec.js",
      appWasm: "http://127.0.0.1:8080/app.wasm",
    },
  );

  // 5. createWasmBootstrapGate: valid module, invalid module, fallback, fail, abort, idempotence.
  const gMod = createWasmBootstrapGate();
  assert.equal(gMod.resolveModule(realModule), true);
  assert.equal(gMod.fallback(), false);
  assert.deepEqual(await gMod.promise, { kind: "module", module: realModule });

  const gBad = createWasmBootstrapGate();
  assert.equal(gBad.resolveModule({ not: "a module" }), true);
  assert.deepEqual(await gBad.promise, { kind: "error", error: "invalid WebAssembly.Module" });

  const gFb = createWasmBootstrapGate();
  gFb.fallback();
  assert.deepEqual(await gFb.promise, { kind: "fallback" });

  const gErr = createWasmBootstrapGate();
  gErr.fail(new Error("boom"));
  assert.deepEqual(await gErr.promise, { kind: "error", error: "boom" });

  const gAbort = createWasmBootstrapGate();
  gAbort.abort();
  assert.deepEqual(await gAbort.promise, { kind: "aborted" });

  // 6. compileWasmInWorker: streaming ok, streaming failure never refetches, absent compileStreaming uses arrayBuffer.
  let fCount = 0;
  let seenWorkerFetchOpts = null;
  const fakeSig = new AbortController().signal;
  const mStream = await compileWasmInWorker("http://127.0.0.1:8080/app.wasm", fakeSig, {
    fetch: (url, opts) => {
      fCount += 1;
      seenWorkerFetchOpts = opts;
      return Promise.resolve({ ok: true, status: 200 });
    },
    WebAssembly: {
      compileStreaming: async (p) => { await p; return realModule; },
      compile: () => { throw new Error("compile must not be called when compileStreaming exists"); },
    },
  });
  assert.equal(mStream, realModule);
  assert.equal(fCount, 1);
  assert.equal(seenWorkerFetchOpts.mode, "no-cors");
  assert.equal(seenWorkerFetchOpts.credentials, "include");
  assert.equal(seenWorkerFetchOpts.signal, fakeSig);

  fCount = 0;
  await assert.rejects(
    () => compileWasmInWorker("http://127.0.0.1:8080/app.wasm", null, {
      fetch: () => { fCount += 1; return Promise.resolve({ ok: true, status: 200 }); },
      WebAssembly: {
        compileStreaming: async (p) => { await p; throw new Error("bad mime"); },
        compile: () => { throw new Error("must not fallback after compileStreaming failure"); },
      },
    }),
    /bad mime/,
  );
  assert.equal(fCount, 1);

  fCount = 0;
  await assert.rejects(
    () => compileWasmInWorker("http://127.0.0.1:8080/app.wasm", null, {
      fetch: () => { fCount += 1; return Promise.resolve({ ok: false, status: 500 }); },
      WebAssembly: { compileStreaming: async (p) => { await p; return realModule; } },
    }),
    /HTTP 500/,
  );
  assert.equal(fCount, 1);

  fCount = 0;
  const mBuf = await compileWasmInWorker("http://127.0.0.1:8080/app.wasm", null, {
    fetch: () => {
      fCount += 1;
      return Promise.resolve({ ok: true, status: 200, arrayBuffer: async () => minimalWasm.buffer });
    },
    WebAssembly: { compile: (bytes) => WebAssembly.compile(bytes) },
  });
  assert.ok(mBuf instanceof WebAssembly.Module);
  assert.equal(fCount, 1);

  fCount = 0;
  await assert.rejects(
    () => compileWasmInWorker("http://127.0.0.1:8080/app.wasm", null, {
      fetch: () => { fCount += 1; return Promise.resolve({ ok: false, status: 403 }); },
      WebAssembly: { compile: (bytes) => WebAssembly.compile(bytes) },
    }),
    /HTTP 403/,
  );
  assert.equal(fCount, 1);

  // 6b. Default globalThis.fetch must stay bound to globalThis; explicit deps.fetch: null fails closed.
  const origWorkerGlobalFetch = globalThis.fetch;
  let workerBoundThisOK = false;
  globalThis.fetch = function workerFetchProbe() {
    workerBoundThisOK = this === globalThis;
    return Promise.resolve({ ok: true, status: 200 });
  };
  try {
    const mDefault = await compileWasmInWorker("http://127.0.0.1:8080/app.wasm", null, {
      WebAssembly: { compileStreaming: async (p) => { await p; return realModule; } },
    });
    assert.equal(mDefault, realModule);
    assert.equal(workerBoundThisOK, true);
  } finally {
    globalThis.fetch = origWorkerGlobalFetch;
  }
  await assert.rejects(
    () => compileWasmInWorker("http://127.0.0.1:8080/app.wasm", null, { fetch: null }),
    /fetch unavailable in worker/,
  );

  // 7. bootWorkerRuntime: parallel imports + gate module/fallback/aborted/error + WebAssembly.instantiate direct instance.
  const startedURLs = [];
  const deferredImports = new Map();
  const workerAssets = normalizeWorkerAssets(
    {
      gpuExecutor: "./gpu_executor.1111111111111111.mjs",
      webgl2Executor: "./webgl2_executor.2222222222222222.mjs",
      webgl2Shaders: "./webgl2_shaders_gen.3333333333333333.mjs",
      wasmExec: "./wasm_exec.4444444444444444.js",
      appWasm: "./app.5555555555555555.wasm",
    },
    "http://127.0.0.1:8080/worker.mjs",
  );
  let capturedGPUOpts = null;
  let runReceivedInst = null;
  const expectedInstance = await WebAssembly.instantiate(realModule, {});
  const targetGlobal = {};
  const rtBoot = createWorkerRuntime({ post: () => {}, globalObj: targetGlobal });
  const gateMod = createWasmBootstrapGate();
  const bootP = bootWorkerRuntime({
    canvas: {},
    state: {},
    assets: workerAssets,
    forceWebGL2: true,
    wasmGate: gateMod,
    deps: {
      runtime: rtBoot,
      importModule: (u) => {
        startedURLs.push(u);
        return new Promise((resolve) => {
          deferredImports.set(u, resolve);
        });
      },
      createGo: () => ({
        importObject: {},
        _resume() {},
        run: async (inst) => {
          runReceivedInst = inst;
          targetGlobal.__ambiCreateGPUExecutor();
        },
      }),
      instantiate: async (mod) => {
        assert.equal(mod, realModule);
        return expectedInstance;
      },
    },
  });
  await flushMicrotasks(2);
  assert.deepEqual(startedURLs, [workerAssets.gpuExecutor, workerAssets.wasmExec]);
  deferredImports.get(workerAssets.gpuExecutor)({
    createGPUExecutor: (opts) => {
      capturedGPUOpts = opts;
      return { dispose() {} };
    },
  });
  deferredImports.get(workerAssets.wasmExec)({});
  gateMod.resolveModule(realModule);
  await bootP;
  assert.equal(runReceivedInst, expectedInstance);
  assert.equal(capturedGPUOpts.forceWebGL2, true);
  assert.equal(typeof capturedGPUOpts.loadWebGL2Executor, "function");
  assert.equal(typeof capturedGPUOpts.loadWebGL2Shaders, "function");

  const gateFb = createWasmBootstrapGate();
  let compiledURL = "";
  gateFb.fallback();
  await bootWorkerRuntime({
    canvas: {},
    state: {},
    assets: workerAssets,
    wasmGate: gateFb,
    deps: {
      runtime: createWorkerRuntime({ post: () => {}, globalObj: {} }),
      importModule: async () => ({ createGPUExecutor: () => ({ dispose() {} }) }),
      compileWasm: async (url) => { compiledURL = url; return realModule; },
      createGo: () => ({ importObject: {}, _resume() {}, run: async () => {} }),
      instantiate: async (mod, imp) => await WebAssembly.instantiate(mod, imp),
    },
  });
  assert.equal(compiledURL, workerAssets.appWasm);

  const gateAb = createWasmBootstrapGate();
  gateAb.abort();
  await assert.rejects(
    () => bootWorkerRuntime({
      canvas: {},
      state: {},
      assets: workerAssets,
      wasmGate: gateAb,
      deps: {
        runtime: createWorkerRuntime({ post: () => {}, globalObj: {} }),
        importModule: async () => ({}),
      },
    }),
    /wasm bootstrap aborted/,
  );

  const gateEr = createWasmBootstrapGate();
  gateEr.fail("gate boom");
  await assert.rejects(
    () => bootWorkerRuntime({
      canvas: {},
      state: {},
      assets: workerAssets,
      wasmGate: gateEr,
      deps: {
        runtime: createWorkerRuntime({ post: () => {}, globalObj: {} }),
        importModule: async () => ({}),
      },
    }),
    /gate boom/,
  );

  const acPost = new AbortController();
  const gateSig = createWasmBootstrapGate();
  gateSig.resolveModule(realModule);
  await assert.rejects(
    () => bootWorkerRuntime({
      canvas: {},
      state: {},
      assets: workerAssets,
      wasmGate: gateSig,
      signal: acPost.signal,
      deps: {
        runtime: createWorkerRuntime({ post: () => {}, globalObj: {} }),
        importModule: async () => { acPost.abort(); return {}; },
      },
    }),
    /wasm bootstrap aborted/,
  );
}

async function testAgentBridge4B1(hostMod, workerMod) {
  const { createHostController, resolveBundleAgentConfig } = hostMod;
  const { createWorkerRuntime } = workerMod;

  // 1. Default disabled; query parameters cannot enable; malformed JSON stays disabled.
  const token = "a".repeat(64);
  const badDoc = { getElementById: () => ({ textContent: "{not-json" }) };
  assert.deepEqual(resolveBundleAgentConfig(badDoc, {}), { enabled: false, relay: null });
  assert.deepEqual(resolveBundleAgentConfig(null, { agentBridge: false }), { enabled: false, relay: null });
  const badRelayDoc = {
    getElementById: () => ({
      textContent: JSON.stringify({ agent: { events: "/evil", message: "/__ambi/agent/message", token } }),
    }),
  };
  assert.deepEqual(resolveBundleAgentConfig(badRelayDoc, {}), { enabled: false, relay: null });
  const validRelayDoc = {
    getElementById: () => ({
      textContent: JSON.stringify({
        agent: { events: "/__ambi/agent/events", message: "/__ambi/agent/message", token },
      }),
    }),
  };
  assert.equal(resolveBundleAgentConfig(validRelayDoc, {}).enabled, true);

  function makeAgentHarness(envExtra = {}) {
    const winTarget = makeFakeTarget();
    const docTarget = makeFakeTarget();
    const canvas = makeFakeElement("canvas");
    const body = makeFakeElement("body");
    const postedToWorker = [];
    let workerRef = null;
    const sources = [];
    const fetchCalls = [];
    const win = {
      location: { href: "http://127.0.0.1:4123/", search: "?agent=1&ambi_agent=1" },
      devicePixelRatio: 1,
      innerWidth: 640,
      innerHeight: 480,
      matchMedia: () => ({ matches: false, addEventListener() {}, removeEventListener() {} }),
      addEventListener: winTarget.addEventListener.bind(winTarget),
    };
    const doc = {
      baseURI: "http://127.0.0.1:4123/",
      visibilityState: "visible",
      body,
      activeElement: canvas,
      hasFocus: () => true,
      createElement: (tag) => makeFakeElement(tag),
      getElementById: envExtra.getElementById ?? (() => null),
      addEventListener: docTarget.addEventListener.bind(docTarget),
    };
    const ctrl = createHostController({
      win,
      doc,
      canvas,
      container: body,
      baseURL: "http://127.0.0.1:4123/",
      createWorker: () => {
        workerRef = {
          onmessage: null,
          onerror: null,
          postMessage(msg) { postedToWorker.push(msg); },
          terminate() {},
        };
        return workerRef;
      },
      createResizeObserver: () => ({ observe() {}, disconnect() {} }),
      createEventSource: (url) => {
        const esTarget = makeFakeTarget();
        const es = {
          url,
          readyState: 0,
          onopen: null,
          onerror: null,
          closed: false,
          addEventListener: esTarget.addEventListener.bind(esTarget),
          emitEvent(type, data) { esTarget.emit(type, { data }); },
          close() { es.closed = true; es.readyState = 2; },
        };
        sources.push(es);
        return es;
      },
      fetch: envExtra.fetch ?? (async (url, opts) => {
        fetchCalls.push({ url, opts });
        return { ok: true, status: 204 };
      }),
      WebAssembly: {},
      ...envExtra,
    });
    ctrl.start();
    return { ctrl, win, winTarget, canvas, postedToWorker, getWorker: () => workerRef, sources, fetchCalls };
  }

  // 2. Disabled by default even with ?agent=1&ambi_agent=1 query parameters.
  const disabledH = makeAgentHarness();
  assert.equal(typeof disabledH.win.__ambiAgent, "undefined");
  assert.equal(disabledH.sources.length, 0);
  assert.equal(disabledH.ctrl.getState().agentEnabled, false);
  disabledH.ctrl.finalize(0, "");

  // 3. Enabled local bridge: frozen API, concurrent out-of-order match, error .code, re-entrant call, cap 256, teardown.
  const localH = makeAgentHarness({ agentBridge: true });
  const api = localH.win.__ambiAgent;
  assert.ok(api && Object.isFrozen(api));

  const p1 = api.hello({ seq: 1 });
  const p2 = api.call("error", { seq: 2 });
  const p3 = api.request("windows");
  const lines = localH.postedToWorker.filter((m) => m.type === "agentLine");
  assert.equal(lines.length, 3);
  const req1 = JSON.parse(lines[0].line);
  const req2 = JSON.parse(lines[1].line);
  const req3 = JSON.parse(lines[2].line);
  assert.equal(typeof req1.id, "number");
  assert.equal(Number.isSafeInteger(req1.id), true);
  assert.equal(typeof req2.id, "number");
  assert.equal(typeof req3.id, "number");
  const connID = lines[0].connID;

  // Respond out-of-order: req2 error first, then req1 success with re-entrant call inside .then().
  localH.getWorker().onmessage({
    data: { type: "agentSend", connID, line: JSON.stringify({ id: req2.id, error: { code: "bad_request", message: "boom" } }) },
  });
  await assert.rejects(() => p2, (err) => err && err.code === "bad_request" && err.message === "boom");

  let reentrantPromise = null;
  const p1Done = p1.then((res) => {
    reentrantPromise = api.observe();
    return res;
  });
  localH.getWorker().onmessage({
    data: { type: "agentSend", connID, line: JSON.stringify({ id: req1.id, result: { protocol: "ambi.agent/2" } }) },
  });
  assert.deepEqual(await p1Done, { protocol: "ambi.agent/2" });
  assert.ok(reentrantPromise);

  // Fill remaining slots to test MAX_AGENT_PENDING_CALLS === 256 (p3 + reentrantPromise = 2 pending).
  const fillers = [];
  for (let i = 0; i < 254; i += 1) fillers.push(api.wait());
  await assert.rejects(() => api.act(), (err) => err && err.code === "too_many_requests");
  api.close();
  await assert.rejects(() => p3, (err) => err && err.code === "closed");
  await assert.rejects(() => reentrantPromise, (err) => err && err.code === "closed");
  await Promise.all(fillers.map((fp) => fp.catch((e) => assert.equal(e.code, "closed"))));

  // Teardown rejects pending call and deletes win.__ambiAgent.
  const pendOnTeardown = api.screenshot();
  localH.ctrl.finalize(0, "");
  await assert.rejects(() => pendOnTeardown, (err) => err && err.code === "closed");
  assert.equal(typeof localH.win.__ambiAgent, "undefined");

  // Re-entrant toJSON() filling pendingCalls past cap is rejected on post-stringify re-check.
  const reentH = makeAgentHarness({ agentBridge: true });
  const rApi = reentH.win.__ambiAgent;
  const rFillers = [];
  const tricky = {
    toJSON() {
      for (let i = 0; i < 256; i += 1) {
        rFillers.push(rApi.wait());
      }
      return { ok: true };
    },
  };
  await assert.rejects(() => rApi.observe(tricky), (err) => err && err.code === "too_many_requests");
  reentH.ctrl.finalize(0, "");
  await Promise.all(rFillers.map((fp) => fp.catch((e) => assert.equal(e.code, "closed"))));

  // 4. SSE + POST relay end-to-end + BFCache suspend/resume reconnect + ordered POST queue.
  const relayH = makeAgentHarness({
    getElementById: validRelayDoc.getElementById,
  });
  assert.equal(relayH.sources.length, 1);
  const es1 = relayH.sources[0];
  assert.ok(es1.url.includes(`/__ambi/agent/events?token=${token}`));
  es1.readyState = 1;
  es1.onopen();
  assert.equal(relayH.ctrl.getState().agentPhase, "open");

  es1.emitEvent("agent_open", JSON.stringify({ session: 7 }));
  const openMsg = relayH.postedToWorker.find((m) => m.type === "agentOpen");
  assert.ok(openMsg);
  es1.emitEvent("agent_line", '7\n{"id":1,"method":"hello"}');
  assert.ok(relayH.postedToWorker.some((m) => m.type === "agentLine" && m.connID === openMsg.connID && m.line === '{"id":1,"method":"hello"}'));

  // Invalid connID=0 worker message is ignored safely.
  relayH.getWorker().onmessage({ data: { type: "agentSend", connID: 0, line: '{"id":1}' } });

  relayH.getWorker().onmessage({
    data: { type: "agentSend", connID: openMsg.connID, line: '{"id":1,"result":{"ok":true}}' },
  });
  relayH.getWorker().onmessage({
    data: { type: "agentClose", connID: openMsg.connID },
  });
  await flushMicrotasks(12);
  assert.equal(relayH.fetchCalls.length, 2);
  assert.equal(relayH.fetchCalls[0].opts.headers["X-Ambi-Agent-Token"], token);
  assert.equal(relayH.fetchCalls[0].opts.headers["X-Ambi-Agent-Session"], "7");
  assert.equal(relayH.fetchCalls[0].opts.body, '{"op":"line","session":7,"payload":{"id":1,"result":{"ok":true}}}');
  assert.equal(JSON.parse(relayH.fetchCalls[1].opts.body).op, "close");

  // BFCache suspend closes EventSource; pageshow reconnects cleanly.
  es1.emitEvent("agent_open", JSON.stringify({ session: 8 }));
  relayH.winTarget.emit("pagehide", { persisted: true });
  assert.equal(es1.closed, true);
  assert.equal(relayH.ctrl.getState().agentPhase, "suspended");
  assert.equal(relayH.ctrl.getState().agentRemoteSessions, 0);
  relayH.winTarget.emit("pageshow", { persisted: true });
  assert.equal(relayH.sources.length, 2);
  const es2 = relayH.sources[1];
  es2.readyState = 1;
  es2.onopen();
  assert.equal(relayH.ctrl.getState().agentPhase, "open");
  // onerror while retrying updates phase back to connecting.
  es2.readyState = 0;
  es2.onerror();
  assert.equal(relayH.ctrl.getState().agentPhase, "connecting");
  es2.readyState = 1;
  es2.onopen();
  // agent_replaced stops reconnection permanently.
  es2.emitEvent("agent_replaced", "{}");
  assert.equal(es2.closed, true);
  assert.equal(relayH.ctrl.getState().agentPhase, "replaced");
  relayH.ctrl.finalize(0, "");
  assert.equal(typeof relayH.win.__ambiAgent, "undefined");

  // In-flight POST aborted by agent_replaced must NOT resurrect EventSource or start new fetch.
  let repReject = null;
  let repFetches = 0;
  const repH = makeAgentHarness({
    getElementById: validRelayDoc.getElementById,
    fetch: (_url, opts) => new Promise((_resolve, reject) => {
      repFetches += 1;
      opts.signal.addEventListener("abort", () => reject(new Error("aborted")));
      repReject = () => reject(new Error("late"));
    }),
  });
  const rEs = repH.sources[0];
  rEs.readyState = 1;
  rEs.onopen();
  rEs.emitEvent("agent_open", JSON.stringify({ session: 11 }));
  const rOpen = repH.postedToWorker.find((m) => m.type === "agentOpen");
  repH.getWorker().onmessage({ data: { type: "agentSend", connID: rOpen.connID, line: '{"id":1,"result":1}' } });
  rEs.emitEvent("agent_replaced", "{}");
  if (repReject) repReject();
  await flushMicrotasks(16);
  assert.equal(repH.ctrl.getState().agentPhase, "replaced");
  assert.equal(repH.sources.length, 1);
  assert.equal(repFetches, 1);
  repH.ctrl.finalize(0, "");

  // In-flight POST that resolves late (after agent_replaced) must exit at the post-await epoch guard without failing/reconnecting.
  let lateResolve = null;
  let lateFetches = 0;
  const lateH = makeAgentHarness({
    getElementById: validRelayDoc.getElementById,
    fetch: () => new Promise((resolve) => {
      lateFetches += 1;
      lateResolve = () => resolve({ ok: false, status: 500 });
    }),
  });
  const lEs = lateH.sources[0];
  lEs.readyState = 1;
  lEs.onopen();
  lEs.emitEvent("agent_open", JSON.stringify({ session: 14 }));
  const lOpen = lateH.postedToWorker.find((m) => m.type === "agentOpen");
  lateH.getWorker().onmessage({ data: { type: "agentSend", connID: lOpen.connID, line: '{"id":1,"result":1}' } });
  lateH.getWorker().onmessage({ data: { type: "agentSend", connID: lOpen.connID, line: '{"id":2,"result":2}' } });
  lEs.emitEvent("agent_replaced", "{}");
  if (lateResolve) lateResolve();
  await flushMicrotasks(16);
  assert.equal(lateH.ctrl.getState().agentPhase, "replaced");
  assert.equal(lateH.sources.length, 1);
  assert.equal(lateFetches, 1);
  lateH.ctrl.finalize(0, "");

  // suspend -> resume with old-generation in-flight POST aborted must not disrupt new EventSource.
  let srFetches = 0;
  const srH = makeAgentHarness({
    getElementById: validRelayDoc.getElementById,
    fetch: (_url, opts) => new Promise((resolve, reject) => {
      srFetches += 1;
      if (srFetches === 1) {
        opts.signal.addEventListener("abort", () => reject(new Error("aborted")));
        return;
      }
      resolve({ ok: true, status: 204 });
    }),
  });
  const srEs1 = srH.sources[0];
  srEs1.readyState = 1;
  srEs1.onopen();
  srEs1.emitEvent("agent_open", JSON.stringify({ session: 12 }));
  const srOpen1 = srH.postedToWorker.find((m) => m.type === "agentOpen");
  srH.getWorker().onmessage({ data: { type: "agentSend", connID: srOpen1.connID, line: '{"id":1,"result":1}' } });
  srH.winTarget.emit("pagehide", { persisted: true });
  srH.winTarget.emit("pageshow", { persisted: true });
  const srEs2 = srH.sources[1];
  srEs2.readyState = 1;
  srEs2.onopen();
  await flushMicrotasks(12);
  assert.equal(srH.sources.length, 2);
  assert.equal(srH.ctrl.getState().agentPhase, "open");
  srH.ctrl.finalize(0, "");

  // Host postQueue byte budget (65 MiB): 63 MiB fits, +3 MiB overflows and sends close.
  const capPosts = [];
  const capH = makeAgentHarness({
    getElementById: validRelayDoc.getElementById,
    fetch: async (_url, opts) => {
      capPosts.push(JSON.parse(opts.body));
      return { ok: true, status: 204 };
    },
  });
  const cEs = capH.sources[0];
  cEs.readyState = 1;
  cEs.onopen();
  cEs.emitEvent("agent_open", JSON.stringify({ session: 13 }));
  const cOpen = capH.postedToWorker.find((m) => m.type === "agentOpen");
  const big63 = `{"id":1,"r":"${"x".repeat(63 * 1024 * 1024)}"}`;
  const big3 = `{"id":2,"r":"${"y".repeat(3 * 1024 * 1024)}"}`;
  capH.getWorker().onmessage({ data: { type: "agentSend", connID: cOpen.connID, line: big63 } });
  capH.getWorker().onmessage({ data: { type: "agentSend", connID: cOpen.connID, line: big3 } });
  await flushMicrotasks(16);
  assert.equal(capPosts.some((p) => p.op === "close" && p.session === 13), true);
  capH.ctrl.finalize(0, "");

  // P1-3: abortPendingPosts() must reset inFlightPostBytes so suspend/resume does not permanently leak budget.
  let infStep = 0;
  let infReject1 = null;
  const infPosts = [];
  const infH = makeAgentHarness({
    getElementById: validRelayDoc.getElementById,
    fetch: (_url, opts) => {
      infStep += 1;
      const parsed = JSON.parse(opts.body);
      infPosts.push(parsed);
      if (infStep === 1) {
        return new Promise((_resolve, reject) => {
          opts.signal.addEventListener("abort", () => reject(new Error("aborted")));
          infReject1 = () => reject(new Error("late"));
        });
      }
      return Promise.resolve({ ok: true, status: 204 });
    },
  });
  const infEs1 = infH.sources[0];
  infEs1.readyState = 1;
  infEs1.onopen();
  infEs1.emitEvent("agent_open", JSON.stringify({ session: 20 }));
  const infOpen1 = infH.postedToWorker.find((m) => m.type === "agentOpen");
  const big60 = `{"id":1,"r":"${"a".repeat(60 * 1024 * 1024)}"}`;
  infH.getWorker().onmessage({ data: { type: "agentSend", connID: infOpen1.connID, line: big60 } });
  infH.winTarget.emit("pagehide", { persisted: true });
  infH.winTarget.emit("pageshow", { persisted: true });
  if (infReject1) infReject1();
  const infEs2 = infH.sources[1];
  infEs2.readyState = 1;
  infEs2.onopen();
  infEs2.emitEvent("agent_open", JSON.stringify({ session: 21 }));
  const infOpen2 = infH.postedToWorker.find((m) => m.type === "agentOpen" && m.connID !== infOpen1.connID);
  const big10 = `{"id":2,"r":"${"b".repeat(10 * 1024 * 1024)}"}`;
  infH.getWorker().onmessage({ data: { type: "agentSend", connID: infOpen2.connID, line: big10 } });
  await flushMicrotasks(16);
  assert.equal(infPosts.length, 2);
  assert.equal(infPosts[1].op, "line");
  assert.equal(infPosts[1].session, 21);
  infH.ctrl.finalize(0, "");

  // P1-3 (no AbortController): stale epoch finally must not clear active generation's inFlightPostBytes.
  const origAC = globalThis.AbortController;
  let noAcStep = 0;
  let noAcResolve1 = null;
  const noAcPosts = [];
  const noAcH = makeAgentHarness({
    getElementById: validRelayDoc.getElementById,
    fetch: (_url, opts) => {
      noAcStep += 1;
      noAcPosts.push(JSON.parse(opts.body));
      if (noAcStep === 1) {
        return new Promise((resolve) => { noAcResolve1 = () => resolve({ ok: true, status: 204 }); });
      }
      if (noAcStep === 2) {
        return new Promise(() => {});
      }
      return Promise.resolve({ ok: true, status: 204 });
    },
  });
  globalThis.AbortController = undefined;
  try {
    const naEs1 = noAcH.sources[0];
    naEs1.readyState = 1;
    naEs1.onopen();
    naEs1.emitEvent("agent_open", JSON.stringify({ session: 22 }));
    const naOpen1 = noAcH.postedToWorker.find((m) => m.type === "agentOpen");
    noAcH.getWorker().onmessage({ data: { type: "agentSend", connID: naOpen1.connID, line: '{"id":1,"r":"old"}' } });
    noAcH.winTarget.emit("pagehide", { persisted: true });
    noAcH.winTarget.emit("pageshow", { persisted: true });
    const naEs2 = noAcH.sources[1];
    naEs2.readyState = 1;
    naEs2.onopen();
    naEs2.emitEvent("agent_open", JSON.stringify({ session: 23 }));
    const naOpen2 = noAcH.postedToWorker.find((m) => m.type === "agentOpen" && m.connID !== naOpen1.connID);
    noAcH.getWorker().onmessage({ data: { type: "agentSend", connID: naOpen2.connID, line: big10 } });
    // Now settle stale epoch-1 fetch; epoch-2 inFlightPostBytes (10 MiB) must stay intact.
    if (noAcResolve1) noAcResolve1();
    await flushMicrotasks(12);
    const big56 = `{"id":3,"r":"${"c".repeat(56 * 1024 * 1024)}"}`;
    noAcH.getWorker().onmessage({ data: { type: "agentSend", connID: naOpen2.connID, line: big56 } });
    await flushMicrotasks(12);
    // 10 MiB in-flight + 56 MiB > 65 MiB -> close queued instead of accepting 56 MiB.
    assert.equal(noAcH.postedToWorker.some((m) => m.type === "agentClose" && m.connID === naOpen2.connID), true);
    noAcH.ctrl.finalize(0, "");
  } finally {
    globalThis.AbortController = origAC;
  }

  // P2-5: exceeding MAX_AGENT_CLOSE_POSTS (64) queued closes triggers reconnectRelay() instead of dropping silently.
  const ccH = makeAgentHarness({
    getElementById: validRelayDoc.getElementById,
    fetch: () => new Promise(() => {}),
  });
  const ccEs1 = ccH.sources[0];
  ccEs1.readyState = 1;
  ccEs1.onopen();
  // Hold fetch in-flight with session 100 close, queue 64 more unique closes (sessions 101..164), then 165 triggers reconnect.
  for (let s = 100; s <= 164; s += 1) {
    ccEs1.emitEvent("agent_open", JSON.stringify({ session: s }));
    const op = ccH.postedToWorker.findLast((m) => m.type === "agentOpen");
    ccH.getWorker().onmessage({ data: { type: "agentClose", connID: op.connID } });
  }
  assert.equal(ccH.sources.length, 1);
  ccEs1.emitEvent("agent_open", JSON.stringify({ session: 165 }));
  const op165 = ccH.postedToWorker.findLast((m) => m.type === "agentOpen");
  ccH.getWorker().onmessage({ data: { type: "agentClose", connID: op165.connID } });
  assert.equal(ccH.sources.length, 2);
  assert.equal(ccEs1.closed, true);
  ccH.ctrl.finalize(0, "");

  // POST failure sends close to relay; close POST failure triggers reconnectRelay().
  let failStep = 0;
  const failH = makeAgentHarness({
    getElementById: validRelayDoc.getElementById,
    fetch: async (_url, opts) => {
      failStep += 1;
      const body = JSON.parse(opts.body);
      if (failStep === 1) {
        assert.equal(body.op, "line");
        return { ok: false, status: 413 };
      }
      assert.equal(body.op, "close");
      return { ok: false, status: 500 };
    },
  });
  const fEs1 = failH.sources[0];
  fEs1.readyState = 1;
  fEs1.onopen();
  fEs1.emitEvent("agent_open", JSON.stringify({ session: 9 }));
  const fOpen = failH.postedToWorker.find((m) => m.type === "agentOpen");
  failH.getWorker().onmessage({ data: { type: "agentSend", connID: fOpen.connID, line: '{"id":1,"result":1}' } });
  failH.getWorker().onmessage({ data: { type: "agentSend", connID: fOpen.connID, line: '{"id":2,"result":2}' } });
  await flushMicrotasks(20);
  assert.equal(failH.sources.length, 2);
  assert.equal(fEs1.closed, true);
  failH.ctrl.finalize(0, "");

  // 5. Worker runtime: pre-handler buffering, drop-before-dispatch close, oversized/cap/byte-budget fail-closed, Go close cleanup.
  const workerPosted = [];
  const wAgentEvents = [];
  const rt = createWorkerRuntime({ post: (m) => workerPosted.push(m), globalObj: {} });
  rt.host.attach(() => {}, () => {});

  // Queue open+line+close for conn 1 before handler attaches -> dropped cleanly.
  rt.enqueueStructuredMessage({ type: "agentOpen", connID: 1 });
  rt.enqueueStructuredMessage({ type: "agentLine", connID: 1, line: "{}" });
  rt.enqueueStructuredMessage({ type: "agentClose", connID: 1 });
  assert.equal(rt.getState().agentQueueLen, 0);

  // Oversized inbound line before handler attaches drops queued conn 2 and posts agentClose.
  rt.enqueueStructuredMessage({ type: "agentOpen", connID: 2 });
  rt.enqueueStructuredMessage({ type: "agentLine", connID: 2, line: "a".repeat(16 * 1024 * 1024 + 1) });
  assert.equal(rt.getState().agentQueueLen, 0);
  assert.deepEqual(workerPosted.at(-1), { type: "agentClose", connID: 2 });

  // Per-session byte budget (16 MiB): two 9 MiB lines fail closed.
  const nineM = "m".repeat(9 * 1024 * 1024);
  rt.enqueueStructuredMessage({ type: "agentOpen", connID: 5 });
  rt.enqueueStructuredMessage({ type: "agentLine", connID: 5, line: nineM });
  rt.enqueueStructuredMessage({ type: "agentLine", connID: 5, line: nineM });
  assert.equal(rt.getState().agentQueueLen, 0);
  assert.deepEqual(workerPosted.at(-1), { type: "agentClose", connID: 5 });

  // Queue cap (256) before handler attaches drops queued conn 3 cleanly and posts agentClose.
  for (let i = 0; i < 256; i += 1) {
    rt.enqueueStructuredMessage({ type: "agentLine", connID: 3, line: "{}" });
  }
  rt.enqueueStructuredMessage({ type: "agentLine", connID: 3, line: "{}" });
  assert.equal(rt.getState().agentQueueLen, 0);
  assert.deepEqual(workerPosted.at(-1), { type: "agentClose", connID: 3 });

  // Go-initiated host.agentClose clears queued entries for that conn.
  rt.enqueueStructuredMessage({ type: "agentOpen", connID: 6 });
  rt.enqueueStructuredMessage({ type: "agentLine", connID: 6, line: "{}" });
  rt.host.agentClose(6);
  assert.equal(rt.getState().agentQueueLen, 0);

  // With handler attached, fail-closed drops queued items AND delivers agentClose to Go.
  rt.host.setAgentHandler((msg) => wAgentEvents.push(msg));
  rt.enqueueStructuredMessage({ type: "agentOpen", connID: 4 });
  rt.enqueueStructuredMessage({ type: "agentLine", connID: 4, line: "b".repeat(16 * 1024 * 1024 + 1) });
  await flushMicrotasks(8);
  assert.deepEqual(wAgentEvents, [{ type: "agentClose", connID: 4 }]);
  assert.deepEqual(workerPosted.at(-1), { type: "agentClose", connID: 4 });
  assert.equal(rt.host.agentSend(4, '{"ok":true}'), true);
  assert.deepEqual(workerPosted.at(-1), { type: "agentSend", connID: 4, line: '{"ok":true}' });
  assert.equal(rt.host.agentSend(4, "x".repeat(64 * 1024 * 1024 + 1)), false);
  rt.host.agentClose(4);
  assert.deepEqual(workerPosted.at(-1), { type: "agentClose", connID: 4 });
  rt.host.dispose();
}

async function testResizeObserverDevicePixelContentBox(hostMod) {
  const { createHostController } = hostMod;
  const makeFixture = ({ throwOnBoxOption = false } = {}) => {
    const mqlMap = new Map();
    const getMql = (q) => {
      if (!mqlMap.has(q)) {
        const listeners = new Map();
        mqlMap.set(q, {
          matches: false,
          addEventListener(type, fn, opts) {
            if (!listeners.has(type)) listeners.set(type, []);
            listeners.get(type).push({ fn, once: Boolean(opts?.once) });
          },
          removeEventListener() {},
          emit(type) {
            const list = listeners.get(type) ?? [];
            listeners.set(type, list.filter((x) => !x.once));
            for (const x of list) x.fn({});
          },
        });
      }
      return mqlMap.get(q);
    };
    const canvas = {
      style: {},
      _rect: { left: 0.4, top: 0, width: 300.4, height: 200.4 },
      setAttribute() {},
      removeAttribute() {},
      addEventListener() {},
      getBoundingClientRect() { return this._rect; },
      transferControlToOffscreen() { return { id: "offscreen" }; },
      focus() {},
    };
    const body = { appendChild() {}, removeChild() {} };
    const doc = {
      visibilityState: "visible",
      body,
      activeElement: canvas,
      hasFocus: () => true,
      createElement: () => ({ style: {}, setAttribute() {}, appendChild() {}, focus() {} }),
      addEventListener() {},
      querySelector: () => null,
    };
    const win = {
      innerWidth: 300,
      innerHeight: 200,
      devicePixelRatio: 1.25,
      matchMedia: getMql,
      addEventListener() {},
    };
    const observeCalls = [];
    const posted = [];
    let resizeCB = null;
    let disconnected = false;
    const ctrl = createHostController({
      win,
      doc,
      canvas,
      container: body,
      isMac: false,
      createResizeObserver: (cb) => {
        resizeCB = cb;
        return {
          observe(target, opts) {
            observeCalls.push({ target, opts });
            if (throwOnBoxOption && opts && opts.box === "device-pixel-content-box") {
              throw new TypeError("unsupported box option");
            }
          },
          disconnect() { disconnected = true; },
        };
      },
      createWorker: () => ({
        onmessage: null,
        onerror: null,
        postMessage(data) { posted.push(data); },
        terminate() {},
      }),
    });
    ctrl.start();
    const decodeLastResize = () => {
      const dv = new DataView(posted.at(-1));
      return {
        type: dv.getUint8(0),
        width: dv.getFloat32(1, true),
        height: dv.getFloat32(5, true),
        scale: dv.getFloat32(9, true),
        physWidth: dv.getUint32(13, true),
        physHeight: dv.getUint32(17, true),
      };
    };
    return { ctrl, win, canvas, getMql, observeCalls, posted, getResizeCB: () => resizeCB, isDisconnected: () => disconnected, decodeLastResize };
  };

  // 1. Authoritative devicePixelContentBoxSize with +-1 px subpixel offset.
  const fx = makeFixture();
  assert.equal(fx.canvas.style.writingMode, "horizontal-tb");
  assert.equal(fx.observeCalls.length, 1);
  assert.deepEqual(fx.observeCalls[0].opts, { box: "device-pixel-content-box" });
  // Initial Math.round(Math.fround(300.4) * 1.25) = 375, Math.round(Math.fround(200.4) * 1.25) = 250.
  assert.equal(fx.posted[0].state.physWidth, 375);
  assert.equal(fx.posted[0].state.physHeight, 250);

  // Ignore entry targeting another element; keep last matching entry.
  fx.getResizeCB()([
    { target: { other: true }, devicePixelContentBoxSize: [{ inlineSize: 999, blockSize: 888 }] },
  ]);
  assert.equal(fx.posted.length, 1);

  fx.getResizeCB()([
    { target: fx.canvas, devicePixelContentBoxSize: [{ inlineSize: 374, blockSize: 249 }] },
    { target: fx.canvas, devicePixelContentBoxSize: [{ inlineSize: 376, blockSize: 251 }] },
    { target: { other: true }, devicePixelContentBoxSize: [{ inlineSize: 777, blockSize: 666 }] },
  ]);
  assert.equal(fx.posted.length, 2);
  assert.deepEqual(fx.decodeLastResize(), {
    type: 1,
    width: Math.fround(300.4),
    height: Math.fround(200.4),
    scale: 1.25,
    physWidth: 376,
    physHeight: 251,
  });

  // Same CSS size and DPR, shifting subpixel offset back by -1 px reports again.
  fx.getResizeCB()([
    { target: fx.canvas, devicePixelContentBoxSize: [{ inlineSize: 375, blockSize: 250 }] },
  ]);
  assert.equal(fx.posted.length, 3);
  assert.equal(fx.decodeLastResize().physWidth, 375);
  assert.equal(fx.decodeLastResize().physHeight, 250);

  // Invalid devicePixelContentBoxSize clears cached box and falls back safely.
  fx.getResizeCB()([
    { target: fx.canvas, devicePixelContentBoxSize: [{ inlineSize: 376, blockSize: 251 }] },
  ]);
  assert.equal(fx.posted.length, 4);
  assert.equal(fx.decodeLastResize().physWidth, 376);
  fx.getResizeCB()([
    { target: fx.canvas, devicePixelContentBoxSize: [{ inlineSize: 0, blockSize: NaN }] },
  ]);
  assert.equal(fx.posted.length, 5);
  assert.equal(fx.decodeLastResize().physWidth, 375);
  assert.equal(fx.decodeLastResize().physHeight, 250);

  // Zero canvas rect with valid entry clears cached box cleanly.
  fx.canvas._rect = { left: 0, top: 0, width: 0, height: 0 };
  fx.getResizeCB()([
    { target: fx.canvas, devicePixelContentBoxSize: [{ inlineSize: 100, blockSize: 100 }] },
  ]);
  assert.equal(fx.posted.length, 5);

  // DPR change arriving before ResizeObserver must not reuse a stale box.
  fx.canvas._rect = { left: 0, top: 0, width: 300, height: 200 };
  fx.getResizeCB()([
    { target: fx.canvas, devicePixelContentBoxSize: [{ inlineSize: 374, blockSize: 249 }] },
  ]);
  assert.equal(fx.posted.length, 6);
  assert.equal(fx.decodeLastResize().physWidth, 374);
  fx.win.devicePixelRatio = 2;
  fx.getMql("(resolution: 1.25dppx)").emit("change");
  assert.equal(fx.posted.length, 7);
  assert.equal(fx.decodeLastResize().scale, 2);
  assert.equal(fx.decodeLastResize().physWidth, 600);
  assert.equal(fx.decodeLastResize().physHeight, 400);

  // ResizeObserver arriving before watchDPR must preserve the authoritative +-1 px box
  // and must not regress to Math.round(css*dpr) or emit a duplicate resize packet.
  fx.win.devicePixelRatio = 1.5;
  fx.getResizeCB()([
    { target: fx.canvas, devicePixelContentBoxSize: [{ inlineSize: 451, blockSize: 299 }] },
  ]);
  assert.equal(fx.posted.length, 8);
  assert.deepEqual(fx.decodeLastResize(), {
    type: 1,
    width: 300,
    height: 200,
    scale: 1.5,
    physWidth: 451,
    physHeight: 299,
  });
  fx.getMql("(resolution: 2dppx)").emit("change");
  assert.equal(fx.posted.length, 8);
  assert.equal(fx.decodeLastResize().physWidth, 451);
  assert.equal(fx.decodeLastResize().physHeight, 299);

  // Teardown disconnects observer and late callbacks exit before touching DOM or posting.
  fx.ctrl.finalize(0, "");
  assert.equal(fx.isDisconnected(), true);
  let rectReadsAfterFinalize = 0;
  fx.canvas.getBoundingClientRect = () => {
    rectReadsAfterFinalize += 1;
    return fx.canvas._rect;
  };
  fx.getResizeCB()([
    { target: fx.canvas, devicePixelContentBoxSize: [{ inlineSize: 601, blockSize: 400 }] },
  ]);
  assert.equal(rectReadsAfterFinalize, 0);
  assert.equal(fx.posted.length, 8);

  // 2. Old browser throwing on { box: "device-pixel-content-box" } falls back to observe(canvas).
  const fb = makeFixture({ throwOnBoxOption: true });
  assert.equal(fb.observeCalls.length, 2);
  assert.deepEqual(fb.observeCalls[0].opts, { box: "device-pixel-content-box" });
  assert.equal(fb.observeCalls[1].opts, undefined);
  fb.canvas._rect = { left: 0, top: 0, width: 400, height: 300 };
  fb.getResizeCB()([{ target: fb.canvas }]);
  assert.equal(fb.posted.length, 2);
  assert.equal(fb.decodeLastResize().physWidth, 500);
  assert.equal(fb.decodeLastResize().physHeight, 375);
  fb.ctrl.finalize(0, "");
  assert.equal(fb.isDisconnected(), true);
}

async function testHostWebView3C1(hostMod, workerMod) {
  const { createHostController, parseSafeWebViewURL } = hostMod;
  const { createWorkerRuntime } = workerMod;

  // 1. Isomorphic URL/origin golden vectors (strictly aligned with hostwebview_state_test.go).
  const okURLVectors = [
    ["http://Example.COM:80/a?b=1", "http://example.com"],
    ["https://example.com:443/path", "https://example.com"],
    ["http://127.0.0.1:8080/child.html", "http://127.0.0.1:8080"],
    ["http://[::1]:80/test", "http://[::1]"],
    ["https://[::1]:8443/test", "https://[::1]:8443"],
    ["https://[2001:db8::1]/doc", "https://[2001:db8::1]"],
    ["https://example.com/文档?q=你好#节", "https://example.com"],
    ["http://sub-1.example.com/a%20b?c=%E4%BD%A0", "http://sub-1.example.com"],
  ];
  for (const [raw, wantOrigin] of okURLVectors) {
    assert.deepEqual(parseSafeWebViewURL(raw), { url: raw, origin: wantOrigin }, `expected ok URL: ${raw}`);
  }
  const badURLVectors = [
    "",
    "javascript:alert(1)",
    "vbscript:msgbox(1)",
    "file:///etc/passwd",
    "data:text/html,hi",
    "blob:https://example.com/123",
    "about:blank",
    "http:/example.com",
    "http:example.com",
    "https:///nohost",
    "https://",
    "https://user:pass@example.com/",
    "https://exa%6dple.com/",
    "https://example.com\\path",
    "https://example.com/%ZZ",
    "https://example.com/%2",
    "https://example.com/\nbad",
    "https://example.com/ bad",
    "http://[::ffff:127.0.0.1]/",
    "http://[::ffff:7f00:1]/",
    "http://[2001:0db8::1]/",
    "http://[2001:DB8::1]/",
    "http://[fe80::1%25eth0]/",
    "http://[]/",
    "http://[::1]extra/",
    "http://[::1/",
    "http://0x/",
    "http://0x7f000001/",
    "http://127.1/",
    "http://0177.0.0.1/",
    "http://2130706433/",
    "http://foo.123/",
    "http://foo.0x1a/",
    "http://foo.09/",
    "http://127.0.0.1:0/",
    "http://127.0.0.1:0080/",
    "http://127.0.0.1:/",
    "http://127.0.0.1:65536/",
    "http://127.0.0.1:abc/",
    "http://127.0.0.1:80:90/",
    "http://:80/",
    "http://xn--bcher-kva.example/",
    "http://-bad.example/",
    "http://bad-.example/",
    "http://a..b.example/",
    "http://.example/",
    "http://example./",
    "http://a_b.example/",
    "https://example.com/\uD800",
    "https://example.com/a\uDC00b",
    "not a url",
  ];
  for (const raw of badURLVectors) {
    assert.equal(parseSafeWebViewURL(raw), null, `expected rejected URL: ${raw}`);
  }

  // 2. Host controller + HostWebView + FocusArbiter + aria-layer modal integration.
  const winTarget = makeFakeTarget();
  const docTarget = makeFakeTarget();
  const canvas = makeFakeElement("canvas");
  canvas._rect = { left: 10, top: 20, width: 640, height: 480 };
  const body = makeFakeElement("body");
  const postedToWorker = [];
  let workerRef = null;
  const iframes = [];
  let docHasFocus = true;

  const timers = new Map();
  let nextTimerID = 1;
  let clearedTimers = 0;
  let blurReenterWinFocus = false;
  let stickyBlurIframe = false;
  let winFocusReconcileCalls = 0;

  const win = {
    location: { href: "http://127.0.0.1:4123/", search: "" },
    devicePixelRatio: 1,
    innerWidth: 640,
    innerHeight: 480,
    matchMedia: () => ({ matches: false, addEventListener() {}, removeEventListener() {} }),
    addEventListener: winTarget.addEventListener.bind(winTarget),
    setTimeout(fn) {
      const id = nextTimerID++;
      timers.set(id, fn);
      return id;
    },
    clearTimeout(id) {
      if (timers.delete(id)) clearedTimers += 1;
    },
  };
  const origCanvasFocus = canvas.focus.bind(canvas);
  canvas.focus = () => {
    origCanvasFocus();
    doc.activeElement = canvas;
    winFocusReconcileCalls += 1;
  };
  const doc = {
    baseURI: "http://127.0.0.1:4123/",
    visibilityState: "visible",
    body,
    activeElement: canvas,
    hasFocus: () => docHasFocus,
    createElement(tag) {
      const el = makeFakeElement(tag);
      if (tag === "iframe") {
        const sent = [];
        const childDocTarget = makeFakeTarget();
        el._sent = sent;
        el._childDocTarget = childDocTarget;
        el.contentDocument = {
          addEventListener: childDocTarget.addEventListener.bind(childDocTarget),
          emit: childDocTarget.emit.bind(childDocTarget),
        };
        el.contentWindow = {
          location: { href: "http://127.0.0.1:4123/child.html" },
          postMessage(data, targetOrigin) { sent.push({ data, targetOrigin }); },
        };
        el.blur = () => {
          if (blurReenterWinFocus) {
            winTarget.emit("focus");
          }
          if (!stickyBlurIframe && doc.activeElement === el) {
            doc.activeElement = body;
          }
        };
        const origFocus = el.focus.bind(el);
        el.focus = () => { origFocus(); doc.activeElement = el; };
        const origAdd = el.addEventListener.bind(el);
        el._signals = [];
        el.addEventListener = (type, fn, opts) => {
          if (opts?.signal) el._signals.push(opts.signal);
          return origAdd(type, fn, opts);
        };
        iframes.push(el);
      }
      return el;
    },
    getElementById: () => null,
    addEventListener: docTarget.addEventListener.bind(docTarget),
  };

  const ctrl = createHostController({
    win,
    doc,
    canvas,
    container: body,
    baseURL: "http://127.0.0.1:4123/",
    createWorker: () => {
      workerRef = {
        onmessage: null,
        onerror: null,
        postMessage(msg) { postedToWorker.push(msg); },
        terminate() {},
      };
      return workerRef;
    },
  });
  ctrl.start();
  const emitFromWorker = (data) => workerRef.onmessage({ data });
  const hostEvents = () => postedToWorker.filter((m) => m && m.type === "hostEvent");

  emitFromWorker({ type: "setVisible", visible: true });

  // Stale/invalid sync ignored; valid sync mounts iframe with clip-path inset.
  emitFromWorker({ type: "syncHosts", syncSeq: 0, upserts: [], removes: [] });
  emitFromWorker({
    type: "syncHosts",
    syncSeq: 1,
    upserts: [
      { id: "", gen: 1 },
      { id: "bad-gen", gen: 0 },
      {
        id: "wv1", gen: 1,
        x: 20, y: 30, w: 200, h: 120,
        clipX: 30, clipY: 40, clipW: 160, clipH: 90,
        order: -5, mode: 1, visible: true, disabled: false, cutoutHidden: false, focus: true,
      },
    ],
    removes: [],
  });
  // Stale syncSeq ignored.
  emitFromWorker({ type: "syncHosts", syncSeq: 1, clearAll: true });
  assert.equal(ctrl.getState().hostWebViewCount, 1);
  assert.equal(ctrl.getState().hasHostLayer, true);
  assert.equal(winTarget.listenerCount("message"), 1);
  const f1 = iframes[0];
  assert.equal(f1.style.clipPath, "inset(10px 30px 20px 10px)");
  assert.equal(f1.style.zIndex, "-5");
  assert.equal(f1.style.visibility, "visible");
  assert.equal(f1.style.pointerEvents, "auto");
  assert.equal(f1.inert, false);
  assert.equal(f1.focused, true);
  assert.equal(ctrl.getState().hostFocusedID, "wv1");
  assert.equal(hostEvents().length, 1);
  assert.equal(hostEvents()[0].kind, 5);

  // Load before navigate is ignored.
  const evBeforePreLoad = hostEvents().length;
  f1.emit("load");
  assert.equal(hostEvents().length, evBeforePreLoad);

  // Invalid navigate URL and mismatched targetOrigin are atomically rejected.
  emitFromWorker({ type: "hostCommand", hostID: "wv1", gen: 1, cmd: "navigate", url: "javascript:alert(1)", targetOrigin: "http://127.0.0.1:4123" });
  assert.equal(f1.src, undefined);
  emitFromWorker({ type: "hostCommand", hostID: "wv1", gen: 1, cmd: "navigate", url: "http://127.0.0.1:4123/child.html", targetOrigin: "http://evil.example" });
  assert.equal(f1.src, undefined);
  emitFromWorker({ type: "hostCommand", hostID: "wv1", gen: 1, cmd: "postMessage", targetOrigin: "http://127.0.0.1:4123", data: "early" });
  assert.equal(f1._sent.length, 0);
  emitFromWorker({ type: "hostCommand", hostID: "wv1", gen: 1, cmd: "navigate", url: "http://127.0.0.1:4123/child.html", targetOrigin: "http://127.0.0.1:4123" });
  assert.equal(f1.src, "http://127.0.0.1:4123/child.html");
  // Initial about:blank load is filtered; real child load emits and binds child focus capture.
  f1.contentWindow.location.href = "about:blank";
  f1.emit("load");
  assert.equal(hostEvents().length, evBeforePreLoad);
  f1.contentWindow.location.href = "http://127.0.0.1:4123/child.html";
  f1.emit("load");
  assert.equal(hostEvents().at(-1).kind, 1);
  assert.equal(hostEvents().at(-1).url, "http://127.0.0.1:4123/child.html");

  // Re-navigation swaps contentDocument and aborts the previous child focus listener;
  // crossing to an opaque/cross-origin frame also aborts the old listener.
  const oldChildTarget = f1._childDocTarget;
  assert.equal(oldChildTarget.listenerCount("focus"), 1);
  const newChildTarget = makeFakeTarget();
  f1.contentDocument = {
    addEventListener: newChildTarget.addEventListener.bind(newChildTarget),
    emit: newChildTarget.emit.bind(newChildTarget),
  };
  f1.emit("load");
  assert.equal(oldChildTarget.listenerCount("focus"), 0);
  assert.equal(newChildTarget.listenerCount("focus"), 1);
  Object.defineProperty(f1, "contentDocument", {
    configurable: true,
    get() { throw new Error("cross-origin"); },
  });
  f1.emit("load");
  assert.equal(newChildTarget.listenerCount("focus"), 0);
  Object.defineProperty(f1, "contentDocument", {
    configurable: true,
    writable: true,
    value: {
      addEventListener: newChildTarget.addEventListener.bind(newChildTarget),
      emit: newChildTarget.emit.bind(newChildTarget),
    },
  });
  f1.emit("load");
  assert.equal(newChildTarget.listenerCount("focus"), 1);

  // Same-origin child document capture focus notifies host (Gecko/Firefox path).
  doc.activeElement = canvas;
  docTarget.emit("focusin", { target: canvas });
  assert.equal(ctrl.getState().hostFocusedID, "");
  assert.equal(hostEvents().at(-1).kind, 6);
  doc.activeElement = f1;
  f1.contentDocument.emit("focus");
  assert.equal(ctrl.getState().hostFocusedID, "wv1");
  assert.equal(hostEvents().at(-1).kind, 5);
  doc.activeElement = canvas;
  docTarget.emit("focusin", { target: canvas });
  assert.equal(ctrl.getState().hostFocusedID, "");
  assert.equal(hostEvents().at(-1).kind, 6);

  // Cross-origin location getter throws -> falls back to lastNavURL.
  Object.defineProperty(f1.contentWindow, "location", {
    configurable: true,
    get() { throw new Error("cross-origin"); },
  });
  f1.emit("load");
  assert.equal(hostEvents().at(-1).url, "http://127.0.0.1:4123/child.html");

  // PostMessage outbound & inbound strict origin/source validation.
  emitFromWorker({ type: "hostCommand", hostID: "wv1", gen: 99, cmd: "postMessage", targetOrigin: "http://127.0.0.1:4123", data: "stale-gen" });
  emitFromWorker({ type: "hostCommand", hostID: "wv1", gen: 1, cmd: "postMessage", targetOrigin: "http://evil.example", data: "wrong-origin" });
  emitFromWorker({ type: "hostCommand", hostID: "wv1", gen: 1, cmd: "postMessage", targetOrigin: "http://127.0.0.1:4123", data: "A\uD800B" });
  emitFromWorker({ type: "hostCommand", hostID: "wv1", gen: 1, cmd: "postMessage", targetOrigin: "http://127.0.0.1:4123", data: "ping" });
  emitFromWorker({ type: "hostCommand", hostID: "wv1", gen: 1, cmd: "unknown" });
  assert.deepEqual(f1._sent, [{ data: "ping", targetOrigin: "http://127.0.0.1:4123" }]);

  const evBefore = hostEvents().length;
  winTarget.emit("message", { source: {}, origin: "http://127.0.0.1:4123", data: "spoof-src" });
  winTarget.emit("message", { source: f1.contentWindow, origin: "null", data: "null-orig" });
  winTarget.emit("message", { source: f1.contentWindow, origin: "http://evil.example", data: "bad-orig" });
  winTarget.emit("message", { source: f1.contentWindow, origin: "http://127.0.0.1:4123", data: { nonString: true } });
  winTarget.emit("message", { source: f1.contentWindow, origin: "http://127.0.0.1:4123", data: "A\uD800B" });
  winTarget.emit("message", { source: f1.contentWindow, origin: "http://127.0.0.1:4123", data: "pong" });
  assert.equal(hostEvents().length, evBefore + 1);
  assert.equal(hostEvents().at(-1).kind, 4);
  assert.equal(hostEvents().at(-1).data, "pong");

  // Golden focus test 1: win.blur while doc.hasFocus()===true and activeElement===BODY (Firefox Bug 1545573)
  // keeps osWindowFocused=true and settles via setTimeout(0).
  docHasFocus = true;
  doc.activeElement = body;
  winTarget.emit("blur");
  assert.equal(ctrl.getState().osWindowFocused, true);
  assert.equal(timers.size, 1);
  doc.activeElement = f1;
  const settleFn = Array.from(timers.values())[0];
  timers.clear();
  settleFn();
  assert.equal(ctrl.getState().hostFocusedID, "wv1");
  assert.equal(hostEvents().at(-1).kind, 5);

  // FocusArbiter must NOT steal focus back on win.focus while iframe holds focus.
  winTarget.emit("focus");
  assert.equal(doc.activeElement, f1);
  assert.equal(ctrl.getState().hostFocusedID, "wv1");

  // Golden focus test 2: focus level true -> false releases focus even while iframe stays interactive.
  blurReenterWinFocus = true;
  const callsBeforeRelease = winFocusReconcileCalls;
  emitFromWorker({
    type: "syncHosts",
    syncSeq: 2,
    upserts: [{
      id: "wv1", gen: 1,
      x: 20, y: 30, w: 200, h: 120,
      clipX: 30, clipY: 40, clipW: 160, clipH: 90,
      order: -5, mode: 1, visible: true, disabled: false, cutoutHidden: false, focus: false,
    }],
    removes: [],
  });
  blurReenterWinFocus = false;
  assert.equal(ctrl.getState().hostFocusedID, "");
  assert.equal(doc.activeElement, canvas);
  // Only the outer transaction reconciled focus (re-entrant win.focus was masked by internalFocusTransfer).
  assert.equal(winFocusReconcileCalls, callsBeforeRelease + 1);

  // Golden focus test 3: legacy WebKit Bug 312086 where blur() leaves activeElement===iframe;
  // modal open outside entry.clip hides iframe AND forcibly reclaims focus back to canvas.
  doc.activeElement = f1;
  docTarget.emit("focusin", { target: f1 });
  assert.equal(ctrl.getState().hostFocusedID, "wv1");
  const sentinel = body.children.find((c) => c.className === "ambi-ax-sentinel");
  if (sentinel) sentinel.emit("click");
  stickyBlurIframe = true;
  emitFromWorker({
    type: "axApplyPatch",
    patchSeq: 2,
    fullReset: true,
    focusNodeID: 0,
    modalNodeID: 1,
    textBridgeNodeID: 0,
    textBridgeLinkSeq: 0,
    upserts: [{ id: 1, parentID: 0, tag: "div", role: "dialog", text: "", winX: 400, winY: 300, w: 150, h: 100, focusable: true, disabled: false, isModal: true, attrs: {}, childIDs: [] }],
    removes: [],
  });
  stickyBlurIframe = false;
  assert.equal(f1.style.visibility, "hidden");
  assert.equal(f1.inert, true);
  assert.equal(f1.style.pointerEvents, "none");
  assert.equal(f1.getAttribute("aria-hidden"), "true");
  assert.equal(ctrl.getState().hostFocusedID, "");
  assert.equal(doc.activeElement, canvas);

  // Golden focus test 4: modal covering entry.clip (even when full rect exceeds modal) restores visibility.
  emitFromWorker({
    type: "axApplyPatch",
    patchSeq: 3,
    fullReset: false,
    focusNodeID: 0,
    modalNodeID: 1,
    textBridgeNodeID: 0,
    textBridgeLinkSeq: 0,
    upserts: [{ id: 1, parentID: 0, tag: "div", role: "dialog", text: "", winX: 30, winY: 40, w: 160, h: 90, focusable: true, disabled: false, isModal: true, attrs: {}, childIDs: [] }],
    removes: [],
  });
  assert.equal(f1.style.visibility, "visible");
  assert.equal(f1.inert, false);
  assert.equal(f1.style.pointerEvents, "auto");

  // Modal clears -> restored.
  emitFromWorker({ type: "axClear", patchSeq: 4, textBridgeLinkSeq: 0 });
  assert.equal(f1.inert, false);

  // Older gen upsert ignored; higher gen destroys old iframe (aborting signal) and creates new one.
  emitFromWorker({
    type: "syncHosts",
    syncSeq: 3,
    upserts: [{ id: "wv1", gen: 0, x: 0, y: 0, w: 10, h: 10, clipX: 0, clipY: 0, clipW: 10, clipH: 10, order: 0, mode: 1, visible: true, focus: false }],
    removes: [],
  });
  emitFromWorker({
    type: "syncHosts",
    syncSeq: 4,
    upserts: [{ id: "wv1", gen: 2, x: 0, y: 0, w: 100, h: 80, clipX: 0, clipY: 0, clipW: 100, clipH: 80, order: 1, mode: 1, visible: true, focus: false }],
    removes: [],
  });
  assert.equal(f1.removed, true);
  assert.equal(f1._signals[0].aborted, true);
  assert.equal(iframes.length, 2);
  const f2 = iframes[1];
  assert.equal(f2.style.clipPath, "none");

  // Delayed visibility: focus:true declared while hidden takes focus once becoming visible
  // and immediately updates hostFocusedID without waiting for focusin.
  emitFromWorker({
    type: "syncHosts",
    syncSeq: 5,
    upserts: [{ id: "wv1", gen: 2, x: 0, y: 0, w: 100, h: 80, clipX: 0, clipY: 0, clipW: 100, clipH: 80, order: 1, mode: 3, visible: false, focus: true }],
    removes: [],
  });
  assert.notEqual(doc.activeElement, f2);
  emitFromWorker({
    type: "syncHosts",
    syncSeq: 6,
    upserts: [{ id: "wv1", gen: 2, x: 0, y: 0, w: 100, h: 80, clipX: 0, clipY: 0, clipW: 100, clipH: 80, order: 1, mode: 1, visible: true, focus: true }],
    removes: [],
  });
  assert.equal(doc.activeElement, f2);
  assert.equal(ctrl.getState().hostFocusedID, "wv1");

  // Same-frame two-host focus transfer (both orders) must NOT bounce through canvas.
  const callsBeforeSwap = winFocusReconcileCalls;
  emitFromWorker({
    type: "syncHosts",
    syncSeq: 7,
    upserts: [
      { id: "wv1", gen: 2, x: 0, y: 0, w: 100, h: 80, clipX: 0, clipY: 0, clipW: 100, clipH: 80, order: 1, mode: 1, visible: true, focus: false },
      { id: "wvB", gen: 3, x: 120, y: 0, w: 100, h: 80, clipX: 120, clipY: 0, clipW: 100, clipH: 80, order: 2, mode: 1, visible: true, focus: true },
    ],
    removes: [],
  });
  const fB = iframes.at(-1);
  assert.equal(doc.activeElement, fB);
  assert.equal(ctrl.getState().hostFocusedID, "wvB");
  assert.equal(winFocusReconcileCalls, callsBeforeSwap);
  // Reverse order: new focus target listed before released host.
  emitFromWorker({
    type: "syncHosts",
    syncSeq: 8,
    upserts: [
      { id: "wv1", gen: 2, x: 0, y: 0, w: 100, h: 80, clipX: 0, clipY: 0, clipW: 100, clipH: 80, order: 1, mode: 1, visible: true, focus: true },
      { id: "wvB", gen: 3, x: 120, y: 0, w: 100, h: 80, clipX: 120, clipY: 0, clipW: 100, clipH: 80, order: 2, mode: 1, visible: true, focus: false },
    ],
    removes: [],
  });
  assert.equal(doc.activeElement, f2);
  assert.equal(ctrl.getState().hostFocusedID, "wv1");
  assert.equal(winFocusReconcileCalls, callsBeforeSwap);

  // Narrowed ignoreHostEl: releasing wv1 while wvB holds DOM focus must NOT steal wvB's focus.
  doc.activeElement = fB;
  docTarget.emit("focusin", { target: fB });
  emitFromWorker({
    type: "syncHosts",
    syncSeq: 9,
    upserts: [
      { id: "wv1", gen: 2, x: 0, y: 0, w: 100, h: 80, clipX: 0, clipY: 0, clipW: 100, clipH: 80, order: 1, mode: 3, visible: false, focus: false },
    ],
    removes: [],
  });
  assert.equal(doc.activeElement, fB);
  assert.equal(ctrl.getState().hostFocusedID, "wvB");

  // Full-capacity (64) same-frame remove-before-add succeeds.
  const fullUpserts = [];
  for (let i = 0; i < 64; i += 1) {
    fullUpserts.push({ id: `cap-${i}`, gen: 10 + i, x: 0, y: 0, w: 10, h: 10, clipX: 0, clipY: 0, clipW: 10, clipH: 10, order: 0, mode: 1, visible: true, focus: false });
  }
  emitFromWorker({ type: "syncHosts", syncSeq: 10, upserts: fullUpserts, removes: ["wv1", "wvB"] });
  assert.equal(ctrl.getState().hostWebViewCount, 64);
  emitFromWorker({
    type: "syncHosts",
    syncSeq: 11,
    upserts: [{ id: "cap-64", gen: 99, x: 0, y: 0, w: 10, h: 10, clipX: 0, clipY: 0, clipW: 10, clipH: 10, order: 0, mode: 1, visible: true, focus: false }],
    removes: ["cap-0"],
  });
  assert.equal(ctrl.getState().hostWebViewCount, 64);
  emitFromWorker({ type: "syncHosts", syncSeq: 12, clearAll: true });
  assert.equal(ctrl.getState().hostWebViewCount, 0);

  // R2 P1-1 / P2: no spurious encodeFocus(true) on hide, pagehide(persisted), or background OS window,
  // and no transient visibility flash of a modal-blocked iframe during suspendClear.
  emitFromWorker({
    type: "syncHosts",
    syncSeq: 13,
    upserts: [{ id: "wv2", gen: 200, x: 0, y: 0, w: 50, h: 50, clipX: 0, clipY: 0, clipW: 50, clipH: 50, order: 0, mode: 1, visible: true, focus: true }],
    removes: [],
  });
  const fLast = iframes.at(-1);
  // Install modal outside wv2 so wv2 is modal-blocked.
  emitFromWorker({
    type: "axApplyPatch",
    patchSeq: 5,
    fullReset: true,
    focusNodeID: 0,
    modalNodeID: 1,
    textBridgeNodeID: 0,
    textBridgeLinkSeq: 0,
    upserts: [{ id: 1, parentID: 0, tag: "div", role: "dialog", text: "", winX: 400, winY: 300, w: 150, h: 100, focusable: true, disabled: false, isModal: true, attrs: {}, childIDs: [] }],
    removes: [],
  });
  assert.equal(fLast.style.visibility, "hidden");
  const focusTrueCount = () => postedToWorker.filter((m) => m instanceof ArrayBuffer && new Uint8Array(m)[0] === 5 && new Uint8Array(m)[1] === 1).length;
  const fTrueBeforeSuspend = focusTrueCount();
  let visFlashedTrue = false;
  let lastVisVal = fLast.style.visibility;
  Object.defineProperty(fLast.style, "visibility", {
    configurable: true,
    get() { return lastVisVal; },
    set(v) {
      if (v === "visible") visFlashedTrue = true;
      lastVisVal = v;
    },
  });
  winTarget.emit("pagehide", { persisted: true });
  assert.equal(visFlashedTrue, false, "modal-blocked iframe must never flash visible on pagehide(persisted)");
  assert.equal(focusTrueCount(), fTrueBeforeSuspend);
  delete fLast.style.visibility;
  fLast.style.visibility = lastVisVal;
  winTarget.emit("pageshow", { persisted: true });
  assert.equal(fLast.style.visibility, "visible");

  // Re-focus wv2 while OS window is unfocused -> hide/close must NOT emit encodeFocus(true).
  doc.activeElement = fLast;
  docTarget.emit("focusin", { target: fLast });
  docHasFocus = false;
  const fTrueBeforeHide = focusTrueCount();
  emitFromWorker({ type: "setVisible", visible: false });
  assert.equal(fLast.style.visibility, "hidden");
  assert.equal(focusTrueCount(), fTrueBeforeHide);
  emitFromWorker({ type: "setVisible", visible: true });
  docHasFocus = true;
  assert.equal(fLast.style.visibility, "visible");
  // Close while background OS window must NOT emit encodeFocus(true).
  doc.activeElement = fLast;
  docTarget.emit("focusin", { target: fLast });
  docHasFocus = false;
  const fTrueBeforeClose = focusTrueCount();
  emitFromWorker({ type: "hostCommand", hostID: "wv2", gen: 200, cmd: "close" });
  assert.equal(focusTrueCount(), fTrueBeforeClose);
  docHasFocus = true;
  assert.equal(fLast.removed, true);
  assert.equal(fLast._signals[0].aborted, true);
  assert.equal(ctrl.getState().hostWebViewCount, 0);
  assert.equal(ctrl.getState().hasHostLayer, false);
  assert.equal(winTarget.listenerCount("message"), 0);

  // Schedule a settle timer then finalize -> clearTimeout must run.
  docHasFocus = true;
  doc.activeElement = body;
  winTarget.emit("blur");
  assert.equal(timers.size, 1);
  const clearedBefore = clearedTimers;
  ctrl.finalize(0, "");
  assert.equal(timers.size, 0);
  assert.equal(clearedTimers, clearedBefore + 1);

  // 3. Worker runtime hostEvent in main edgeQueue (strict FIFO + byte quota + count quota).
  const posted = [];
  const rt = createWorkerRuntime({ post: (m) => posted.push(m) });
  const gotHostEvents = [];
  const gotCtrl = [];
  rt.host.attach((buf) => gotCtrl.push(buf[0]), () => {});
  rt.host.syncHosts({ syncSeq: 0 });
  rt.host.syncHosts({ syncSeq: 1, clearAll: false, upserts: [{ id: "wv1", gen: 1 }], removes: [] });
  rt.host.hostCommand({ hostID: "", gen: 1, cmd: "navigate" });
  rt.host.hostCommand({ hostID: "wv1", gen: 1, cmd: "navigate", url: "http://127.0.0.1:4123/a" });
  assert.equal(posted.filter((m) => m.type === "syncHosts").length, 1);
  assert.equal(posted.filter((m) => m.type === "hostCommand").length, 1);

  // Enqueue hostEvent BEFORE control message without hostHandler -> FIFO barrier holds control message behind it.
  // Lone surrogates are rejected in both hostCommand and enqueueHostEvent.
  rt.host.hostCommand({ hostID: "wv1", gen: 1, cmd: "postMessage", targetOrigin: "http://127.0.0.1:4123", data: "A\uD800B" });
  assert.equal(posted.filter((m) => m.type === "hostCommand").length, 1);
  rt.enqueueStructuredMessage({ type: "hostEvent", hostID: "", gen: 1, kind: 1 });
  rt.enqueueStructuredMessage({ type: "hostEvent", hostID: "wv1", gen: 1, kind: 1, delta: 9 });
  rt.enqueueStructuredMessage({ type: "hostEvent", hostID: "wv1", gen: 1, kind: 4, data: "A\uD800B", origin: "http://127.0.0.1:4123" });
  rt.enqueueStructuredMessage({ type: "hostEvent", hostID: "wv1", gen: 1, kind: 4, data: "ok", origin: "http://127.0.0.1:4123" });
  rt.enqueueMessage(new Uint8Array([5, 1]).buffer);
  await Promise.resolve();
  assert.equal(gotHostEvents.length, 0);
  assert.equal(gotCtrl.length, 0);
  rt.host.setHostHandler((ev) => gotHostEvents.push(ev));
  await Promise.resolve();
  assert.equal(gotHostEvents.length, 1);
  assert.equal(gotHostEvents[0].data, "ok");
  assert.equal(gotCtrl.length, 1);

  // Byte quota test: 5 x 60 KiB events -> stops at 4 (<= 256 KiB).
  const big = "z".repeat(60 * 1024);
  for (let i = 0; i < 5; i += 1) {
    rt.enqueueStructuredMessage({ type: "hostEvent", hostID: "wv1", gen: 1, kind: 4, data: big, origin: "http://127.0.0.1:4123" });
  }
  assert.equal(rt.getState().hostEventQueueLen, 4);
  rt.localStop();
  assert.equal(rt.getState().hostEventQueueLen, 0);

  // Count quota test (256 max).
  const rt2 = createWorkerRuntime({ post: () => {} });
  rt2.host.attach(() => {}, () => {});
  for (let i = 0; i < 270; i += 1) {
    rt2.enqueueStructuredMessage({ type: "hostEvent", hostID: "wv1", gen: 1, kind: 5 });
  }
  assert.equal(rt2.getState().hostEventQueueLen, 256);
  rt2.localStop();
  assert.equal(rt2.getState().hostEventQueueLen, 0);
}

async function testHostFocusResetR3(hostMod, workerMod) {
  const { createHostController } = hostMod;
  const { createWorkerRuntime } = workerMod;

  function makeR3Harness(opts = {}) {
    const winTarget = makeFakeTarget();
    const docTarget = makeFakeTarget();
    const body = makeRichEl("body", null);
    const canvas = makeRichEl("canvas", null);
    canvas._rect = { left: 0, top: 0, width: 640, height: 480 };
    const extInput = makeRichEl("input", null);
    body.appendChild(canvas);
    body.appendChild(extInput);
    const posted = [];
    const iframes = [];
    const timers = new Map();
    let nextTimer = 1;
    let docHasFocus = true;
    let stickyBlur = false;
    let workerRef = null;
    let ariaHiddenViolations = 0;
    let canvasFocusCalls = 0;
    let totalFocusCalls = 0;
    let lastIframeFocusCalls = 0;

    const trackFocus = (el, onFocus) => {
      const orig = typeof el.focus === "function" ? el.focus.bind(el) : () => {};
      el.focus = () => {
        totalFocusCalls += 1;
        if (onFocus) onFocus();
        orig();
        doc.activeElement = el;
      };
    };

    const doc = {
      baseURI: "http://127.0.0.1:4123/",
      visibilityState: "visible",
      body,
      documentElement: body,
      activeElement: canvas,
      hasFocus: () => docHasFocus,
      addEventListener: docTarget.addEventListener.bind(docTarget),
      removeEventListener: () => {},
      createTextNode: (t) => makeTextNode(t),
      createElement(tag) {
        const el = makeRichEl(tag, doc);
        const origSetAttr = el.setAttribute.bind(el);
        el.setAttribute = (k, v) => {
          if (k === "aria-hidden" && v === "true" && docHasFocus && isNodeWithinForTest(doc.activeElement, el)) {
            ariaHiddenViolations += 1;
          }
          return origSetAttr(k, v);
        };
        if (tag === "iframe") {
          const childTarget = makeFakeTarget();
          el._childTarget = childTarget;
          el.contentDocument = {
            addEventListener: childTarget.addEventListener.bind(childTarget),
            emit: childTarget.emit.bind(childTarget),
          };
          el.contentWindow = {
            location: { href: "http://127.0.0.1:4123/sub.html" },
            postMessage() {},
          };
          el.blur = () => {
            if (!stickyBlur && doc.activeElement === el) {
              doc.activeElement = body;
            }
          };
          trackFocus(el, () => { lastIframeFocusCalls += 1; });
          iframes.push(el);
        } else {
          trackFocus(el);
        }
        return el;
      },
      getElementById: () => null,
    };
    body.ownerDocument = doc;
    canvas.ownerDocument = doc;
    extInput.ownerDocument = doc;
    trackFocus(canvas, () => { canvasFocusCalls += 1; });
    trackFocus(extInput);

    function isNodeWithinForTest(node, container) {
      for (let cur = node; cur; cur = cur.parentNode) {
        if (cur === container) return true;
      }
      return false;
    }

    const win = {
      location: { href: "http://127.0.0.1:4123/", search: "" },
      devicePixelRatio: 1,
      innerWidth: 640,
      innerHeight: 480,
      matchMedia: () => ({ matches: false, addEventListener() {}, removeEventListener() {} }),
      addEventListener: winTarget.addEventListener.bind(winTarget),
      setTimeout(fn) {
        const id = nextTimer++;
        timers.set(id, fn);
        return id;
      },
      clearTimeout(id) { timers.delete(id); },
    };

    const ctrl = createHostController({
      win, doc, canvas, container: body,
      baseURL: "http://127.0.0.1:4123/",
      forceTextarea: Boolean(opts.forceTextarea),
      createResizeObserver: null,
      createWorker: () => {
        workerRef = { onmessage: null, onerror: null, postMessage(m) { posted.push(m); }, terminate() {} };
        return workerRef;
      },
    });
    ctrl.start();
    const emit = (data) => workerRef.onmessage({ data });
    emit({ type: "setVisible", visible: true });

    const hostEvents = () => posted.filter((m) => m && m.type === "hostEvent");
    const focusMsgs = () => posted.filter((m) => m instanceof ArrayBuffer && new Uint8Array(m)[0] === 5).map((m) => new Uint8Array(m)[1]);
    return {
      ctrl, doc, body, canvas, extInput, win, winTarget, docTarget, iframes, timers, posted, emit, hostEvents, focusMsgs,
      setDocHasFocus: (v) => { docHasFocus = v; },
      setStickyBlur: (v) => { stickyBlur = v; },
      getFocusCounts: () => ({ total: totalFocusCalls, canvas: canvasFocusCalls, iframe: lastIframeFocusCalls }),
      getAriaHiddenViolations: () => ariaHiddenViolations,
      hostSpec: (id, gen, extra = {}) => ({
        id, gen, x: 10, y: 10, w: 120, h: 80, clipX: 10, clipY: 10, clipW: 120, clipH: 80,
        order: 0, mode: 1, visible: true, disabled: false, cutoutHidden: false, focus: false, ...extra,
      }),
    };
  }

  // (1) LIVE_HOST -> canvas via real focusin(canvas): single FOCUS_OUT + encodeFocus(true), never bounces back.
  {
    const h = makeR3Harness();
    h.emit({ type: "syncHosts", syncSeq: 1, upserts: [h.hostSpec("wv1", 1, { focus: true })], removes: [] });
    const f1 = h.iframes[0];
    assert.equal(h.doc.activeElement, f1);
    assert.equal(h.ctrl.getState().focusClaimState, "LIVE_HOST");
    const evMark = h.hostEvents().length;
    const fMark = h.focusMsgs().length;
    h.doc.activeElement = h.canvas;
    h.docTarget.emit("focusin", { target: h.canvas });
    assert.equal(h.ctrl.getState().focusClaimState, "APP");
    assert.deepEqual(h.hostEvents().slice(evMark).map((e) => e.kind), [6]);
    assert.deepEqual(h.focusMsgs().slice(fMark), [1]);
    h.winTarget.emit("focus");
    h.emit({ type: "setVisible", visible: true });
    assert.equal(h.doc.activeElement, h.canvas);
    h.ctrl.finalize(0, "");
  }

  // (2) Window.Activate() (type:"focus") while LIVE_HOST holds focus must NOT steal focus.
  {
    const h = makeR3Harness();
    h.emit({ type: "syncHosts", syncSeq: 1, upserts: [h.hostSpec("wv1", 1, { focus: true })], removes: [] });
    const f1 = h.iframes[0];
    const cBefore = h.getFocusCounts().total;
    const fMark = h.focusMsgs().length;
    h.emit({ type: "focus" });
    assert.equal(h.doc.activeElement, f1);
    assert.equal(h.ctrl.getState().hostFocusedID, "wv1");
    assert.equal(h.getFocusCounts().total, cBefore);
    assert.equal(h.focusMsgs().slice(fMark).includes(1), false);
    h.ctrl.finalize(0, "");
  }

  // (3) Sticky EXTERNAL blocks all 4 programmatic entries (both on extInput and after neutral body).
  {
    const h = makeR3Harness();
    h.emit({ type: "syncHosts", syncSeq: 1, upserts: [h.hostSpec("wv1", 1)], removes: [] });
    h.doc.activeElement = h.extInput;
    h.docTarget.emit("focusin", { target: h.extInput });
    assert.equal(h.ctrl.getState().focusClaimState, "EXTERNAL");
    const runFourEntries = (seq) => {
      const cBefore = h.getFocusCounts().total;
      const fMark = h.focusMsgs().length;
      h.winTarget.emit("focus");
      h.emit({ type: "setVisible", visible: true });
      h.emit({ type: "focus" });
      h.emit({ type: "syncHosts", syncSeq: seq, upserts: [h.hostSpec("wv1", 1, { focus: true })], removes: [] });
      assert.equal(h.getFocusCounts().total, cBefore);
      assert.equal(h.focusMsgs().slice(fMark).includes(1), false);
      assert.equal(h.ctrl.getState().focusClaimState, "EXTERNAL");
    };
    runFourEntries(2);
    h.doc.activeElement = h.body; // neutral while EXTERNAL remains sticky
    runFourEntries(3);
    // Explicit user click on canvas exits sticky EXTERNAL.
    h.canvas.emit("pointerdown", { pointerId: 1, pointerType: "mouse", button: 0, buttons: 1, clientX: 5, clientY: 5 });
    assert.equal(h.ctrl.getState().focusClaimState, "APP");
    assert.equal(h.doc.activeElement, h.canvas);
    h.ctrl.finalize(0, "");
  }

  // (4) Background Focus=true builds STALE_HOST pending; win.focus fulfills it; 4 revocations clear it.
  {
    const h = makeR3Harness();
    h.setDocHasFocus(false);
    h.winTarget.emit("blur");
    h.emit({ type: "syncHosts", syncSeq: 1, upserts: [h.hostSpec("wv1", 1, { focus: true })], removes: [] });
    assert.equal(h.ctrl.getState().focusClaimState, "STALE_HOST");
    assert.equal(h.ctrl.getState().hostFocusedID, "");
    assert.equal(h.focusMsgs().at(-1), 0);
    h.setDocHasFocus(true);
    h.winTarget.emit("focus");
    assert.equal(h.ctrl.getState().focusClaimState, "LIVE_HOST");
    assert.equal(h.doc.activeElement, h.iframes[0]);
    assert.equal(h.ctrl.getState().hostFocusedID, "wv1");

    const checkRevoke = (label, revokeFn) => {
      h.doc.activeElement = h.canvas;
      h.docTarget.emit("focusin", { target: h.canvas });
      h.setDocHasFocus(false);
      h.winTarget.emit("blur");
      revokeFn();
      const evMark = h.hostEvents().length;
      h.setDocHasFocus(true);
      h.winTarget.emit("focus");
      assert.equal(h.ctrl.getState().focusClaimState, "APP", label);
      assert.equal(h.doc.activeElement, h.canvas, label);
      assert.equal(h.hostEvents().slice(evMark).some((e) => e.kind === 5), false, label);
    };
    checkRevoke("focus_false", () => {
      h.emit({ type: "syncHosts", syncSeq: 2, upserts: [h.hostSpec("wv1", 1, { focus: false })], removes: [] });
      h.emit({ type: "syncHosts", syncSeq: 3, upserts: [h.hostSpec("wv1", 1, { focus: true })], removes: [] });
      assert.equal(h.ctrl.getState().focusClaimState, "STALE_HOST");
      h.emit({ type: "syncHosts", syncSeq: 4, upserts: [h.hostSpec("wv1", 1, { focus: false })], removes: [] });
    });
    checkRevoke("removes", () => {
      h.emit({ type: "syncHosts", syncSeq: 5, upserts: [h.hostSpec("wv1", 1, { focus: true })], removes: [] });
      h.emit({ type: "syncHosts", syncSeq: 6, upserts: [], removes: ["wv1"] });
    });
    checkRevoke("gen_replace", () => {
      h.emit({ type: "syncHosts", syncSeq: 7, upserts: [h.hostSpec("wv2", 2, { focus: true })], removes: [] });
      h.emit({ type: "syncHosts", syncSeq: 8, upserts: [h.hostSpec("wv2", 3, { focus: false })], removes: [] });
    });
    checkRevoke("cmd_close", () => {
      h.emit({ type: "syncHosts", syncSeq: 9, upserts: [h.hostSpec("wv2", 3, { focus: true })], removes: [] });
      h.emit({ type: "hostCommand", hostID: "wv2", gen: 3, cmd: "close" });
    });
    h.ctrl.finalize(0, "");
  }

  // (5) BFCache pagehide(persisted=true) keeps claim with no FOCUS_OUT; pageshow restores only same (id,gen)&&specFocus.
  {
    const h = makeR3Harness();
    h.emit({ type: "syncHosts", syncSeq: 1, upserts: [h.hostSpec("wv1", 1, { focus: true })], removes: [] });
    const f1 = h.iframes[0];
    const evBeforeSuspend = h.hostEvents().length;
    h.winTarget.emit("pagehide", { persisted: true });
    assert.equal(h.hostEvents().slice(evBeforeSuspend).some((e) => e.kind === 6), false);
    h.doc.activeElement = h.body; // neutral body on resume
    h.winTarget.emit("pageshow", { persisted: true });
    assert.equal(h.doc.activeElement, f1);
    assert.equal(h.ctrl.getState().focusClaimState, "LIVE_HOST");
    assert.equal(h.hostEvents().slice(evBeforeSuspend).length, 0);

    // Pure historical click (specFocus=false) must NOT blindly reclaim focus on neutral pageshow.
    h.emit({ type: "syncHosts", syncSeq: 2, upserts: [h.hostSpec("wv1", 1, { focus: false })], removes: [] });
    h.doc.activeElement = f1;
    h.docTarget.emit("focusin", { target: f1 });
    assert.equal(h.ctrl.getState().focusClaimState, "LIVE_HOST");
    const evBeforeClickSuspend = h.hostEvents().length;
    h.winTarget.emit("pagehide", { persisted: true });
    assert.equal(h.hostEvents().slice(evBeforeClickSuspend).some((e) => e.kind === 6), false);
    h.doc.activeElement = h.body;
    h.winTarget.emit("pageshow", { persisted: true });
    assert.equal(h.ctrl.getState().focusClaimState, "APP");
    assert.equal(h.doc.activeElement, h.canvas);
    assert.deepEqual(h.hostEvents().slice(evBeforeClickSuspend).map((e) => e.kind), [6]);

    // External DOM focus wins on pageshow.
    h.emit({ type: "syncHosts", syncSeq: 3, upserts: [h.hostSpec("wv1", 1, { focus: true })], removes: [] });
    h.winTarget.emit("pagehide", { persisted: true });
    h.doc.activeElement = h.extInput;
    const cBefore = h.getFocusCounts().total;
    h.winTarget.emit("pageshow", { persisted: true });
    assert.equal(h.ctrl.getState().focusClaimState, "EXTERNAL");
    assert.equal(h.getFocusCounts().total, cBefore);
    h.ctrl.finalize(0, "");
  }

  // (6) applyVisible(false) cancels pending focusSettleTimer and late callback emits no encodeFocus(true).
  {
    const h = makeR3Harness();
    h.setDocHasFocus(true);
    h.doc.activeElement = h.body;
    h.winTarget.emit("blur");
    assert.equal(h.timers.size, 1);
    const staleCb = Array.from(h.timers.values())[0];
    const fMark = h.focusMsgs().length;
    h.emit({ type: "setVisible", visible: false });
    assert.equal(h.timers.size, 0);
    staleCb();
    assert.equal(h.focusMsgs().slice(fMark).includes(1), false);
    h.ctrl.finalize(0, "");
  }

  // (7) Multi-host batch release & same-frame swap publish once at transaction exit without canvas bounce.
  {
    const h = makeR3Harness();
    h.emit({ type: "syncHosts", syncSeq: 1, upserts: [h.hostSpec("wA", 1, { focus: true }), h.hostSpec("wB", 2)], removes: [] });
    const cBefore = h.getFocusCounts().canvas;
    const evMark = h.hostEvents().length;
    h.emit({ type: "syncHosts", syncSeq: 2, upserts: [h.hostSpec("wA", 1, { focus: false }), h.hostSpec("wB", 2, { focus: true })], removes: [] });
    assert.equal(h.getFocusCounts().canvas, cBefore);
    assert.deepEqual(h.hostEvents().slice(evMark).map((e) => [e.hostID, e.kind]), [["wA", 6], ["wB", 5]]);
    // clearAll releases once.
    const evMark2 = h.hostEvents().length;
    h.emit({ type: "syncHosts", syncSeq: 3, clearAll: true });
    assert.deepEqual(h.hostEvents().slice(evMark2).map((e) => [e.hostID, e.kind]), [["wB", 6]]);
    h.ctrl.finalize(0, "");
  }

  // (8) Background Focus=false + sticky WebKit blur() + foreground win.focus with modal keeps ariaHiddenViolations===0.
  {
    const h = makeR3Harness();
    const sentinel = h.body.children.find((c) => c.className === "ambi-ax-sentinel");
    sentinel.emit("click");
    h.emit({ type: "syncHosts", syncSeq: 1, upserts: [h.hostSpec("wv1", 1, { focus: true })], removes: [] });
    const f1 = h.iframes[0];
    h.setStickyBlur(true);
    h.setDocHasFocus(false);
    h.winTarget.emit("blur");
    h.emit({ type: "syncHosts", syncSeq: 2, upserts: [h.hostSpec("wv1", 1, { focus: false })], removes: [] });
    h.setDocHasFocus(true);
    h.winTarget.emit("focus");
    assert.equal(h.doc.activeElement, h.canvas);
    assert.equal(h.ctrl.getState().focusClaimState, "APP");
    h.doc.activeElement = f1;
    h.docTarget.emit("focusin", { target: f1 });
    h.emit({
      type: "axApplyPatch", patchSeq: 1, fullReset: true, focusNodeID: 0, modalNodeID: 1,
      textBridgeNodeID: 0, textBridgeLinkSeq: 0,
      upserts: [{ id: 1, parentID: 0, tag: "div", role: "dialog", text: "", winX: 400, winY: 300, w: 150, h: 100, focusable: true, disabled: false, isModal: true, attrs: {}, childIDs: [] }],
      removes: [],
    });
    assert.equal(h.doc.activeElement, h.canvas);
    assert.equal(h.getAriaHiddenViolations(), 0);
    h.ctrl.finalize(0, "");
  }

  // (9) ariaBridge fullReset + pagehide(!persisted) + detachInputs produce zero transient visible flashes.
  {
    const h = makeR3Harness();
    const sentinel = h.body.children.find((c) => c.className === "ambi-ax-sentinel");
    sentinel.emit("click");
    h.emit({ type: "syncHosts", syncSeq: 1, upserts: [h.hostSpec("wv1", 1)], removes: [] });
    const f1 = h.iframes[0];
    const modalPatch = (seq) => ({
      type: "axApplyPatch", patchSeq: seq, fullReset: true, focusNodeID: 0, modalNodeID: 1,
      textBridgeNodeID: 0, textBridgeLinkSeq: 0,
      upserts: [{ id: 1, parentID: 0, tag: "div", role: "dialog", text: "", winX: 400, winY: 300, w: 150, h: 100, focusable: true, disabled: false, isModal: true, attrs: {}, childIDs: [] }],
      removes: [],
    });
    h.emit(modalPatch(1));
    assert.equal(f1.style.visibility, "hidden");
    let visFlashedTrue = false;
    let visVal = f1.style.visibility;
    Object.defineProperty(f1.style, "visibility", {
      configurable: true,
      get() { return visVal; },
      set(v) { if (v === "visible") visFlashedTrue = true; visVal = v; },
    });
    h.emit(modalPatch(2));
    h.winTarget.emit("pagehide", { persisted: false });
    h.ctrl.finalize(0, "");
    assert.equal(visFlashedTrue, false);
  }

  // (10) Active/composing TextBridge resists programmatic Host focus; real click into iframe replaces editHost.
  {
    const h = makeR3Harness({ forceTextarea: true });
    h.emit({ type: "syncHosts", syncSeq: 1, upserts: [h.hostSpec("wv1", 1)], removes: [] });
    const f1 = h.iframes[0];
    h.emit({ type: "setTextInput", active: true, multiline: false, sessionGen: 1, x: 0, y: 0, w: 80, h: 24, caretX: 0, caretY: 0, caretH: 18 });
    const oldTA = h.body.children.find((c) => c.className === "ambi-edit-host");
    assert.ok(oldTA && h.doc.activeElement === oldTA);
    oldTA.emit("compositionstart", {});
    const evMark = h.hostEvents().length;
    h.emit({ type: "syncHosts", syncSeq: 2, upserts: [h.hostSpec("wv1", 1, { focus: true })], removes: [] });
    assert.equal(h.doc.activeElement, oldTA);
    assert.equal(h.ctrl.getState().focusClaimState, "APP");
    assert.equal(h.hostEvents().slice(evMark).length, 0);
    // Real user click into iframe fires focusout(relatedTarget: f1): replaces editHost, cancels preedit, enters LIVE_HOST.
    const preeditMark = h.posted.length;
    h.doc.activeElement = f1;
    h.docTarget.emit("focusout", { target: oldTA, relatedTarget: f1, timeStamp: 12 });
    const newTA = h.body.children.find((c) => c.className === "ambi-edit-host");
    assert.notEqual(newTA, oldTA);
    assert.equal(oldTA.removed, true);
    assert.equal(h.doc.activeElement, f1);
    assert.equal(h.ctrl.getState().focusClaimState, "LIVE_HOST");
    assert.equal(h.posted.slice(preeditMark).some((m) => m instanceof ArrayBuffer && new Uint8Array(m)[0] === 9 && new DataView(m).getUint16(2, true) === 0), true);
    h.ctrl.finalize(0, "");
  }

  // (11) Child doc capture refreshes osWindowFocused; focusout(relatedTarget=null) stays APP; oversize early-exit.
  {
    const h = makeR3Harness();
    h.emit({ type: "syncHosts", syncSeq: 1, upserts: [h.hostSpec("wv1", 1)], removes: [] });
    const f1 = h.iframes[0];
    h.emit({ type: "hostCommand", hostID: "wv1", gen: 1, cmd: "navigate", url: "http://127.0.0.1:4123/sub.html", targetOrigin: "http://127.0.0.1:4123" });
    f1.emit("load");
    h.setDocHasFocus(false);
    h.winTarget.emit("blur");
    assert.equal(h.ctrl.getState().osWindowFocused, false);
    h.setDocHasFocus(true);
    h.doc.activeElement = f1;
    f1.contentDocument.emit("focus");
    assert.equal(h.ctrl.getState().osWindowFocused, true);
    assert.equal(h.ctrl.getState().focusClaimState, "LIVE_HOST");
    // focusout(relatedTarget=null) with body must NOT classify as EXTERNAL; focusin({}) falls back to doc.activeElement.
    h.doc.activeElement = h.canvas;
    h.docTarget.emit("focusin", { target: h.canvas });
    h.doc.activeElement = h.body;
    h.docTarget.emit("focusout", { target: h.canvas, relatedTarget: null });
    assert.equal(h.ctrl.getState().focusClaimState, "APP");
    h.docTarget.emit("focusin", {});
    assert.equal(h.ctrl.getState().focusClaimState, "APP");
    // Oversized strings hit O(1) length early-exit in both host.mjs and worker.mjs.
    h.emit({ type: "hostCommand", hostID: "wv1", gen: 1, cmd: "postMessage", targetOrigin: "http://127.0.0.1:4123", data: "x".repeat(65 * 1024) });
    h.ctrl.finalize(0, "");

    const rt = createWorkerRuntime({ post: () => {} });
    rt.host.attach(() => {}, () => {});
    rt.enqueueStructuredMessage({ type: "hostEvent", hostID: "wv1", gen: 1, kind: 4, data: "y".repeat(65 * 1024), origin: "http://127.0.0.1:4123" });
    assert.equal(rt.getState().hostEventQueueLen, 0);
    rt.localStop();
  }

  // R4 cases moved into testHostFocusResetR4(makeR3Harness) to keep functions concise.
  await testHostFocusResetR4(makeR3Harness);
  await testHostFocusResetR6(makeR3Harness, workerMod);
  await testBFCacheRecoveryEpochAndP2(makeR3Harness, workerMod);
}

async function testHostFocusResetR4(makeR3Harness) {
  // R4 (1): TextBridge active -> real click iframe enters LIVE_HOST -> Window.Activate / axApplyPatch keep LIVE_HOST;
  // active TextBridge + sticky EXTERNAL on neutral body + Focus=true keeps EXTERNAL; focusin(canvas) redirects to editHost.
  {
    const h = makeR3Harness({ forceTextarea: true });
    const sentinel = h.body.children.find((c) => c.className === "ambi-ax-sentinel");
    sentinel.emit("click");
    h.emit({ type: "syncHosts", syncSeq: 1, upserts: [h.hostSpec("wv1", 1)], removes: [] });
    const f1 = h.iframes[0];
    h.emit({ type: "setTextInput", active: true, multiline: false, sessionGen: 1, x: 0, y: 0, w: 80, h: 24, caretX: 0, caretY: 0, caretH: 18 });
    const ta = h.body.children.find((c) => c.className === "ambi-edit-host");
    assert.equal(h.doc.activeElement, ta);
    // Behavioral guard for host:focusin_redirect_textarea: real focusin(canvas) while TextBridge active MUST redirect to editHost.
    h.doc.activeElement = h.canvas;
    h.docTarget.emit("focusin", { target: h.canvas });
    assert.equal(h.doc.activeElement, ta);

    // Real click into iframe enters LIVE_HOST; Window.Activate & axApplyPatch must NOT steal focus back to editHost.
    h.doc.activeElement = f1;
    h.docTarget.emit("focusout", { target: ta, relatedTarget: f1, timeStamp: 20 });
    assert.equal(h.ctrl.getState().focusClaimState, "LIVE_HOST");
    assert.equal(h.doc.activeElement, f1);
    h.emit({ type: "focus" });
    h.emit({
      type: "axApplyPatch", patchSeq: 1, fullReset: true, focusNodeID: 1, modalNodeID: 0,
      textBridgeNodeID: 0, textBridgeLinkSeq: 0,
      upserts: [{ id: 1, parentID: 0, tag: "div", role: "button", text: "B", winX: 0, winY: 0, w: 40, h: 20, actionEpoch: 1, focusable: true, attrs: {}, childIDs: [] }],
      removes: [],
    });
    assert.equal(h.ctrl.getState().focusClaimState, "LIVE_HOST");
    assert.equal(h.doc.activeElement, f1);

    // Sticky EXTERNAL on neutral body with active TextBridge resists Focus=true.
    h.doc.activeElement = h.extInput;
    h.docTarget.emit("focusin", { target: h.extInput });
    assert.equal(h.ctrl.getState().focusClaimState, "EXTERNAL");
    h.doc.activeElement = h.body;
    const cBefore = h.getFocusCounts().total;
    h.emit({ type: "syncHosts", syncSeq: 2, upserts: [h.hostSpec("wv1", 1, { focus: true })], removes: [] });
    assert.equal(h.ctrl.getState().focusClaimState, "EXTERNAL");
    assert.equal(h.getFocusCounts().total, cBefore);
    h.ctrl.finalize(0, "");
  }

  // R4 (2): AT ariaFocusin moving between two allowed interactive ARIA nodes must NOT pull focus back to old node.
  {
    const h = makeR3Harness();
    const sentinel = h.body.children.find((c) => c.className === "ambi-ax-sentinel");
    sentinel.emit("click");
    h.emit({
      type: "axApplyPatch", patchSeq: 1, fullReset: true, focusNodeID: 1, modalNodeID: 0,
      textBridgeNodeID: 0, textBridgeLinkSeq: 0,
      upserts: [
        { id: 1, parentID: 0, tag: "div", role: "button", text: "First", winX: 0, winY: 0, w: 50, h: 20, actionEpoch: 1, focusable: true, attrs: {}, childIDs: [] },
        { id: 2, parentID: 0, tag: "div", role: "button", text: "Second", winX: 60, winY: 0, w: 50, h: 20, actionEpoch: 1, focusable: true, attrs: {}, childIDs: [] },
      ],
      removes: [],
    });
    const ariaLayer = h.body.children.find((c) => c.className === "ambi-aria-layer");
    const [btn1, btn2] = ariaLayer.children;
    assert.equal(h.doc.activeElement, btn1);
    h.doc.activeElement = btn2;
    ariaLayer.emit("focusin", { target: btn2 });
    assert.equal(h.doc.activeElement, btn2);
    assert.equal(h.posted.some((m) => m instanceof ArrayBuffer && new Uint8Array(m)[0] === 14 && new Uint8Array(m)[1] === 2 && new DataView(m).getUint32(4, true) === 2), true, "ariaFocusin must emit AX_ACTION_FOCUS for btn2");
    h.ctrl.finalize(0, "");
  }

  // R4 (3): iframe.focus() synchronously firing win.blur / onChildDocFocus stays single root txn with zero extra epoch/timer pollution
  // compared against a clean baseline without reentrant events; pageshow emits encodeFocus once; docHasFocus=false child focus keeps osWindowFocused=false.
  {
    const hBase = makeR3Harness();
    hBase.emit({ type: "syncHosts", syncSeq: 1, upserts: [hBase.hostSpec("wv1", 1)], removes: [] });
    hBase.emit({ type: "hostCommand", hostID: "wv1", gen: 1, cmd: "navigate", url: "http://127.0.0.1:4123/sub.html", targetOrigin: "http://127.0.0.1:4123" });
    hBase.iframes[0].emit("load");
    const baseBefore = hBase.ctrl.getState();
    hBase.emit({ type: "syncHosts", syncSeq: 2, upserts: [hBase.hostSpec("wv1", 1, { focus: true })], removes: [] });
    const baseAfter = hBase.ctrl.getState();
    const baseFgDelta = baseAfter.foregroundEpoch - baseBefore.foregroundEpoch;
    const basePasteDelta = baseAfter.pasteTargetEpoch - baseBefore.pasteTargetEpoch;
    hBase.ctrl.finalize(0, "");

    const h = makeR3Harness();
    h.emit({ type: "syncHosts", syncSeq: 1, upserts: [h.hostSpec("wv1", 1)], removes: [] });
    const f1 = h.iframes[0];
    h.emit({ type: "hostCommand", hostID: "wv1", gen: 1, cmd: "navigate", url: "http://127.0.0.1:4123/sub.html", targetOrigin: "http://127.0.0.1:4123" });
    f1.emit("load");
    const origFocus = f1.focus.bind(f1);
    f1.focus = () => {
      origFocus();
      h.winTarget.emit("blur");
      f1.contentDocument.emit("focus");
    };
    const stBefore = h.ctrl.getState();
    const evMark = h.hostEvents().length;
    h.emit({ type: "syncHosts", syncSeq: 2, upserts: [h.hostSpec("wv1", 1, { focus: true })], removes: [] });
    const stAfter = h.ctrl.getState();
    assert.equal(stAfter.focusClaimState, "LIVE_HOST");
    assert.equal(stAfter.osWindowFocused, true);
    assert.equal(stAfter.foregroundEpoch - stBefore.foregroundEpoch, baseFgDelta);
    assert.equal(stAfter.pasteTargetEpoch - stBefore.pasteTargetEpoch, basePasteDelta);
    assert.equal(h.timers.size, 0);
    assert.deepEqual(h.hostEvents().slice(evMark).map((e) => e.kind), [5]);
    const fMark = h.focusMsgs().length;
    h.winTarget.emit("pagehide", { persisted: true });
    h.winTarget.emit("pageshow", { persisted: true });
    assert.equal(h.focusMsgs().slice(fMark).length, 1);
    // Child doc focus while docHasFocus=false must keep osWindowFocused=false.
    h.setDocHasFocus(false);
    h.winTarget.emit("blur");
    h.doc.activeElement = f1;
    f1.contentDocument.emit("focus");
    assert.equal(h.ctrl.getState().osWindowFocused, false);
    h.ctrl.finalize(0, "");
  }

  // R4 (4): Background unfocused, canArbitrate && !target (sticky EXTERNAL), applyVisible(false) with docHasFocus=true + sticky blur,
  // and pagehide(persisted=true) all hide active/sticky iframe with ariaHiddenViolations === 0.
  {
    const h = makeR3Harness();
    h.emit({ type: "syncHosts", syncSeq: 1, upserts: [h.hostSpec("wv1", 1, { focus: true })], removes: [] });
    const f1 = h.iframes[0];
    h.setStickyBlur(true);
    // Foreground applyVisible(false) with specFocus=true and sticky blur leaves no aria-hidden violation.
    h.emit({ type: "setVisible", visible: false });
    assert.equal(h.getAriaHiddenViolations(), 0);
    assert.equal(f1.style.visibility, "hidden");
    assert.equal(f1.hasAttribute("aria-hidden"), false);
    h.emit({ type: "setVisible", visible: true });
    assert.equal(h.ctrl.getState().focusClaimState, "LIVE_HOST");
    // BFCache pagehide(persisted=true) with sticky blur leaves no aria-hidden violation.
    h.winTarget.emit("pagehide", { persisted: true });
    assert.equal(h.getAriaHiddenViolations(), 0);
    h.winTarget.emit("pageshow", { persisted: true });
    // Background unfocused hide keeps ariaHiddenViolations === 0.
    h.setDocHasFocus(false);
    h.winTarget.emit("blur");
    h.emit({ type: "setVisible", visible: false });
    assert.equal(h.getAriaHiddenViolations(), 0);
    h.emit({ type: "setVisible", visible: true });
    h.setDocHasFocus(true);
    h.winTarget.emit("focus");
    // canArbitrate && !target (sticky EXTERNAL while iframe removed/hidden).
    h.doc.activeElement = h.extInput;
    h.docTarget.emit("focusin", { target: h.extInput });
    h.emit({ type: "syncHosts", syncSeq: 2, upserts: [h.hostSpec("wv1", 1, { visible: false })], removes: [] });
    assert.equal(h.ctrl.getState().focusClaimState, "EXTERNAL");
    assert.equal(h.getAriaHiddenViolations(), 0);
    h.ctrl.finalize(0, "");
  }

  // R5 (3): applyVisible(false) with active TextBridge/ariaBtn calls zero .focus();
  // sticky iframe hide -> win.blur -> show preserves STALE_HOST.pending;
  // blurStaleHost moving focus synchronously to EXTERNAL aborts target.focus();
  // throwing mutator still commits barrier/publish before rethrowing original error.
  {
    const h = makeR3Harness({ forceTextarea: true });
    const sentinel = h.body.children.find((c) => c.className === "ambi-ax-sentinel");
    sentinel.emit("click");
    h.emit({
      type: "axApplyPatch", patchSeq: 1, fullReset: true, focusNodeID: 1, modalNodeID: 0,
      textBridgeNodeID: 0, textBridgeLinkSeq: 0,
      upserts: [{ id: 1, parentID: 0, tag: "div", role: "button", text: "A", winX: 0, winY: 0, w: 40, h: 20, actionEpoch: 1, focusable: true, attrs: {}, childIDs: [] }],
      removes: [],
    });
    h.emit({ type: "setTextInput", active: true, multiline: false, sessionGen: 1, x: 0, y: 0, w: 80, h: 24, caretX: 0, caretY: 0, caretH: 18 });
    const cBeforeHide = h.getFocusCounts().total;
    h.emit({ type: "setVisible", visible: false });
    assert.equal(h.getFocusCounts().total, cBeforeHide, "applyVisible(false) must never call .focus() on canvas or ARIA");
    h.emit({ type: "setVisible", visible: true });

    // Sticky iframe hide -> win.blur -> show preserves STALE_HOST.pending and restores LIVE_HOST.
    h.emit({ type: "syncHosts", syncSeq: 1, upserts: [h.hostSpec("wv1", 1, { focus: true })], removes: [] });
    const f1 = h.iframes[0];
    h.setStickyBlur(true);
    h.emit({ type: "setVisible", visible: false });
    assert.equal(h.ctrl.getState().focusClaimState, "STALE_HOST");
    h.setDocHasFocus(false);
    h.winTarget.emit("blur");
    assert.equal(h.ctrl.getState().focusClaimState, "STALE_HOST");
    h.setDocHasFocus(true);
    h.winTarget.emit("focus");
    assert.equal(h.ctrl.getState().focusClaimState, "STALE_HOST");
    h.emit({ type: "setVisible", visible: true });
    assert.equal(h.ctrl.getState().focusClaimState, "LIVE_HOST");
    assert.equal(h.doc.activeElement, f1);

    // blurStaleHost moving focus synchronously to externalInput aborts subsequent canvas.focus().
    h.setStickyBlur(false);
    f1.blur = () => { h.doc.activeElement = h.extInput; };
    const cBeforeAbort = h.getFocusCounts().canvas;
    h.emit({ type: "syncHosts", syncSeq: 2, upserts: [h.hostSpec("wv1", 1, { focus: false })], removes: [] });
    assert.equal(h.doc.activeElement, h.extInput);
    assert.equal(h.ctrl.getState().focusClaimState, "EXTERNAL");
    assert.equal(h.getFocusCounts().canvas, cBeforeAbort);

    // Mutator throwing inside runFocusTxn still commits barrier/publish before rethrowing original error.
    h.ctrl.finalize(0, "");
    const hThrow = makeR3Harness();
    hThrow.emit({ type: "syncHosts", syncSeq: 1, upserts: [hThrow.hostSpec("wv1", 1, { focus: true })], removes: [] });
    assert.equal(hThrow.ctrl.getState().focusClaimState, "LIVE_HOST");
    // Shift activeElement off ft without firing focusin so retireEntry runs destroyEntryDOM synchronously inside mutate.
    hThrow.doc.activeElement = hThrow.body;
    const boom = new Error("modal-throw");
    const origCreateElement = hThrow.doc.createElement.bind(hThrow.doc);
    hThrow.doc.createElement = (tag) => {
      if (tag === "iframe") throw boom;
      return origCreateElement(tag);
    };
    const evMarkThrow = hThrow.hostEvents().length;
    const fMarkThrow = hThrow.focusMsgs().length;
    let sawThrow = null;
    try {
      hThrow.emit({ type: "syncHosts", syncSeq: 2, upserts: [hThrow.hostSpec("wv2", 1)], removes: ["wv1"] });
    } catch (err) {
      sawThrow = err;
    }
    hThrow.doc.createElement = origCreateElement;
    assert.equal(sawThrow, boom, "runFocusTxn must rethrow the original mutator error");
    assert.equal(hThrow.ctrl.getState().focusClaimState, "APP");
    assert.equal(hThrow.doc.activeElement, hThrow.canvas);
    assert.deepEqual(hThrow.hostEvents().slice(evMarkThrow).map((e) => e.kind), [6]);
    assert.equal(hThrow.focusMsgs().slice(fMarkThrow).at(-1), 1);
    hThrow.ctrl.finalize(0, "");
  }

  // R4 (5) + R5 (1): win.focus while canvasVisible=false preserves STALE_HOST.pending;
  // real Window.Hide() -> syncHosts(windowVisible:false) -> win.focus -> Window.Activate() restores LIVE_HOST with zero canvas bounce;
  // BFCache pagehide -> syncHosts(windowVisible:false) -> pageshow keeps specVisible intact and restores LIVE_HOST.
  {
    const h = makeR3Harness();
    h.emit({ type: "syncHosts", syncSeq: 1, windowVisible: true, upserts: [h.hostSpec("wv1", 1, { focus: true })], removes: [] });
    const f1 = h.iframes[0];
    // Real Window.Hide() sequence: setVisible(false) followed by lightweight windowVisible:false patch (empty upserts).
    h.emit({ type: "setVisible", visible: false });
    h.emit({ type: "syncHosts", syncSeq: 2, windowVisible: false, upserts: [], removes: [] });
    assert.equal(h.ctrl.getState().focusClaimState, "STALE_HOST");
    assert.equal(f1.style.visibility, "hidden");
    h.winTarget.emit("focus");
    assert.equal(h.ctrl.getState().focusClaimState, "STALE_HOST");
    const cBefore = h.getFocusCounts().canvas;
    // Real Window.Activate() sequence: lightweight windowVisible:true patch arrives BEFORE setVisible(true).
    h.emit({ type: "syncHosts", syncSeq: 3, windowVisible: true, upserts: [], removes: [] });
    h.emit({ type: "setVisible", visible: true });
    assert.equal(h.doc.activeElement, f1);
    assert.equal(h.ctrl.getState().focusClaimState, "LIVE_HOST");
    assert.equal(f1.style.visibility, "visible");
    assert.equal(h.getFocusCounts().canvas, cBefore);

    // BFCache pagehide -> lightweight windowVisible:false patch -> pageshow restores LIVE_HOST cleanly.
    h.winTarget.emit("pagehide", { persisted: true });
    h.emit({ type: "syncHosts", syncSeq: 4, windowVisible: false, upserts: [], removes: [] });
    h.doc.activeElement = h.body;
    h.winTarget.emit("pageshow", { persisted: true });
    assert.equal(h.ctrl.getState().focusClaimState, "LIVE_HOST");
    assert.equal(h.doc.activeElement, f1);
    assert.equal(f1.style.visibility, "visible");
    h.ctrl.finalize(0, "");
  }

  // R4 (6): relayBar, downloadBar, and <input type="file"> keep focus during overlay Tab without preemption,
  // and closing/finishing restores focus to canvas when focus was inside the removed element.
  {
    const h = makeR3Harness();
    const sentinel = h.body.children.find((c) => c.className === "ambi-ax-sentinel");
    sentinel.emit("click");
    // relayBar
    const origCreate = h.doc.createElement.bind(h.doc);
    let lastFileInput = null;
    h.doc.createElement = (tag) => {
      const el = origCreate(tag);
      if (tag === "input") {
        el.oncancel = null;
        el.showPicker = () => { lastFileInput = el; el.focus(); };
      }
      return el;
    };
    h.emit({ type: "openFileDialog", reqID: 501, multiple: false, acceptSuffixes: [] });
    assert.ok(lastFileInput);
    assert.equal(h.doc.activeElement, lastFileInput);
    lastFileInput.emit("cancel");
    assert.equal(h.doc.activeElement, h.canvas);

    // Mount relayBar (simulate missing showPicker on next open).
    h.doc.createElement = (tag) => {
      const el = origCreate(tag);
      if (tag === "input") {
        el.oncancel = null;
      }
      return el;
    };
    h.emit({ type: "openFileDialog", reqID: 502, multiple: false, acceptSuffixes: [] });
    const bar = h.body.children.find((c) => c.getAttribute("role") === "dialog");
    assert.ok(bar);
    const retryBtn = bar.children[0];
    h.doc.activeElement = retryBtn;
    h.docTarget.emit("focusin", { target: retryBtn });
    h.winTarget.emit("focus");
    h.emit({
      type: "axApplyPatch", patchSeq: 1, fullReset: true, focusNodeID: 0, modalNodeID: 0,
      textBridgeNodeID: 0, textBridgeLinkSeq: 0,
      upserts: [{ id: 1, parentID: 0, tag: "div", role: "button", text: "X", winX: 0, winY: 0, w: 20, h: 20, actionEpoch: 1, focusable: true, attrs: {}, childIDs: [] }],
      removes: [],
    });
    assert.equal(h.doc.activeElement, retryBtn, "relayBar button must NOT lose focus while mounted");
    bar.children[1].emit("click"); // Cancel closes relayBar and restores canvas focus.
    assert.equal(h.doc.activeElement, h.canvas);

    // relayBar Retry -> openViaFSA (no <input>) restores canvas focus when closing back onto neutral body.
    h.doc.createElement = origCreate;
    let pickerCalls = 0;
    let resolvePicker;
    h.win.showOpenFilePicker = () => {
      pickerCalls += 1;
      if (pickerCalls === 1) {
        const err = new Error("needs gesture");
        err.name = "NotAllowedError";
        return Promise.reject(err);
      }
      return new Promise((res) => { resolvePicker = res; });
    };
    h.emit({ type: "openFileDialog", reqID: 504, multiple: false, fsaLossless: true, acceptSuffixes: [] });
    await new Promise((r) => setImmediate(r));
    const fsaBar = h.body.children.find((c) => c.getAttribute("role") === "dialog");
    assert.ok(fsaBar, "FSA NotAllowedError must mount relayBar");
    const fsaRetry = fsaBar.children[0];
    h.doc.activeElement = fsaRetry;
    h.docTarget.emit("focusin", { target: fsaRetry });
    assert.equal(h.ctrl.getState().focusClaimState, "EXTERNAL");
    fsaRetry.emit("click");
    h.doc.activeElement = h.body; // Browser resets activeElement to body after relayBar removal.
    resolvePicker([{ getFile: async () => ({ name: "r.bin", size: 1, type: "" }) }]);
    await new Promise((r) => setImmediate(r));
    assert.equal(h.doc.activeElement, h.canvas);
    assert.equal(h.ctrl.getState().focusClaimState, "APP");

    // FSA AbortError + detached activeElement (isConnected=false) releases sticky EXTERNAL.
    pickerCalls = 0;
    h.win.showOpenFilePicker = () => {
      pickerCalls += 1;
      if (pickerCalls === 1) {
        const err = new Error("needs gesture");
        err.name = "NotAllowedError";
        return Promise.reject(err);
      }
      return new Promise((_res, rej) => { resolvePicker = rej; });
    };
    h.emit({ type: "openFileDialog", reqID: 505, multiple: false, fsaLossless: true, acceptSuffixes: [] });
    await new Promise((r) => setImmediate(r));
    const abortBar = h.body.children.find((c) => c.getAttribute("role") === "dialog");
    assert.ok(abortBar);
    const abortRetry = abortBar.children[0];
    h.doc.activeElement = abortRetry;
    h.docTarget.emit("focusin", { target: abortRetry });
    abortRetry.emit("click");
    h.doc.activeElement = { isConnected: false }; // Detached element before picker rejects.
    const abortErr = new Error("canceled");
    abortErr.name = "AbortError";
    resolvePicker(abortErr);
    await new Promise((r) => setImmediate(r));
    assert.equal(h.ctrl.getState().focusClaimState, "APP");
    assert.equal(h.doc.activeElement, h.canvas);

    // OS-blur before picker returns clears sticky EXTERNAL without calling .focus().
    pickerCalls = 0;
    h.win.showOpenFilePicker = () => {
      pickerCalls += 1;
      if (pickerCalls === 1) {
        const err = new Error("needs gesture");
        err.name = "NotAllowedError";
        return Promise.reject(err);
      }
      return new Promise((res) => { resolvePicker = res; });
    };
    h.emit({ type: "openFileDialog", reqID: 506, multiple: false, fsaLossless: true, acceptSuffixes: [] });
    await new Promise((r) => setImmediate(r));
    const blurBar = h.body.children.find((c) => c.getAttribute("role") === "dialog");
    assert.ok(blurBar);
    const blurRetry = blurBar.children[0];
    h.doc.activeElement = blurRetry;
    h.docTarget.emit("focusin", { target: blurRetry });
    blurRetry.emit("click");
    h.doc.activeElement = h.body;
    h.setDocHasFocus(false);
    h.winTarget.emit("blur");
    const cBeforeBlurPick = h.getFocusCounts().total;
    resolvePicker([{ getFile: async () => ({ name: "b.bin", size: 1, type: "" }) }]);
    await new Promise((r) => setImmediate(r));
    assert.equal(h.ctrl.getState().focusClaimState, "APP");
    assert.equal(h.getFocusCounts().total, cBeforeBlurPick);
    h.setDocHasFocus(true);
    h.winTarget.emit("focus");
    assert.equal(h.doc.activeElement, h.canvas);

    // pagehide(persisted=true) dismissing focused relayBar clears sticky EXTERNAL without calling .focus().
    pickerCalls = 0;
    h.win.showOpenFilePicker = () => {
      const err = new Error("needs gesture");
      err.name = "NotAllowedError";
      return Promise.reject(err);
    };
    h.emit({ type: "openFileDialog", reqID: 507, multiple: false, fsaLossless: true, acceptSuffixes: [] });
    await new Promise((r) => setImmediate(r));
    const suspBar = h.body.children.find((c) => c.getAttribute("role") === "dialog");
    assert.ok(suspBar);
    h.doc.activeElement = suspBar.children[0];
    h.docTarget.emit("focusin", { target: suspBar.children[0] });
    assert.equal(h.ctrl.getState().focusClaimState, "EXTERNAL");
    const cBeforeSuspBar = h.getFocusCounts().total;
    h.winTarget.emit("pagehide", { persisted: true });
    assert.equal(h.ctrl.getState().focusClaimState, "APP");
    assert.equal(h.getFocusCounts().total, cBeforeSuspBar);
    h.doc.activeElement = h.body;
    h.winTarget.emit("pageshow", { persisted: true });
    assert.equal(h.doc.activeElement, h.canvas);
    delete h.win.showOpenFilePicker;

    // downloadBar (inactive fallback): saveFileDialog -> write -> commit -> assert dlBox && dlRow;
    // button keeps focus during win.focus, Dismiss and link click (setTimeout(0)) both restore canvas focus.
    h.doc.createElement = origCreate;
    h.win.Blob = Blob;
    h.win.URL = { createObjectURL: () => "blob:dl-test", revokeObjectURL() {} };
    h.win.navigator = { userActivation: { isActive: false } };
    h.emit({ type: "saveFileDialog", reqID: 503, suggestedName: "dl.bin", acceptSuffixes: [] });
    h.emit({ type: "fileWriteOpen", reqID: 503, opID: 1, mimeType: "application/octet-stream" });
    h.emit({ type: "fileWriteChunk", reqID: 503, opID: 2, bytes: new Uint8Array([1, 2, 3]) });
    h.emit({ type: "fileWriteCommit", reqID: 503, opID: 3 });
    await new Promise((r) => setImmediate(r));
    const dlBox = h.body.children.find((c) => c.getAttribute("role") === "status" && c.children.length > 0);
    const dlRow = dlBox ? dlBox.children[0] : null;
    assert.ok(dlBox && dlRow, "saveFileDialog fallback commit must mount downloadBar");
    const dismissBtn = dlRow.children[1];
    h.doc.activeElement = dismissBtn;
    h.docTarget.emit("focusin", { target: dismissBtn });
    h.winTarget.emit("focus");
    assert.equal(h.doc.activeElement, dismissBtn, "downloadBar button must NOT lose focus while mounted");
    dismissBtn.emit("click");
    assert.equal(h.doc.activeElement, h.canvas);
    // Second downloadBar verifying link click setTimeout(0) focus restoration.
    h.emit({ type: "saveFileDialog", reqID: 508, suggestedName: "dl2.bin", acceptSuffixes: [] });
    h.emit({ type: "fileWriteOpen", reqID: 508, opID: 4, mimeType: "application/octet-stream" });
    h.emit({ type: "fileWriteChunk", reqID: 508, opID: 5, bytes: new Uint8Array([4, 5]) });
    h.emit({ type: "fileWriteCommit", reqID: 508, opID: 6 });
    await new Promise((r) => setImmediate(r));
    const dlBox2 = h.body.children.find((c) => c.getAttribute("role") === "status" && c.children.length > 0);
    const dlRow2 = dlBox2 ? dlBox2.children[0] : null;
    assert.ok(dlBox2 && dlRow2);
    const dlLink = dlRow2.children[0];
    h.doc.activeElement = dlLink;
    h.docTarget.emit("focusin", { target: dlLink });
    dlLink.emit("click");
    await new Promise((r) => setTimeout(r, 20));
    assert.equal(h.doc.activeElement, h.canvas);
    h.ctrl.finalize(0, "");
  }

  // R4 (7): pageshow with gen replaced during suspend does not restore old (id,gen); wB -> wA reverse swap + exact focusMsgs count;
  // pagehide(persisted=false) with active TextBridge emits no extra encodeFocus(false).
  {
    const h = makeR3Harness({ forceTextarea: true });
    h.emit({ type: "syncHosts", syncSeq: 1, upserts: [h.hostSpec("wA", 1, { focus: true }), h.hostSpec("wB", 2)], removes: [] });
    const [fA, fB] = h.iframes;
    h.emit({ type: "syncHosts", syncSeq: 2, upserts: [h.hostSpec("wA", 1, { focus: false }), h.hostSpec("wB", 2, { focus: true })], removes: [] });
    assert.equal(h.doc.activeElement, fB);
    const evRev = h.hostEvents().length;
    const fRev = h.focusMsgs().length;
    h.emit({ type: "syncHosts", syncSeq: 3, upserts: [h.hostSpec("wA", 1, { focus: true }), h.hostSpec("wB", 2, { focus: false })], removes: [] });
    assert.equal(h.doc.activeElement, fA);
    assert.deepEqual(h.hostEvents().slice(evRev).map((e) => [e.hostID, e.kind]), [["wB", 6], ["wA", 5]]);
    assert.equal(h.focusMsgs().slice(fRev).length, 0);

    // Replace gen while suspended -> neutral pageshow must NOT restore old (wA, 1).
    h.winTarget.emit("pagehide", { persisted: true });
    h.emit({ type: "syncHosts", syncSeq: 4, upserts: [h.hostSpec("wA", 9, { focus: false })], removes: [] });
    h.doc.activeElement = h.body;
    h.winTarget.emit("pageshow", { persisted: true });
    assert.equal(h.ctrl.getState().focusClaimState, "APP");
    assert.equal(h.doc.activeElement, h.canvas);

    // Unload with active TextBridge must emit no redundant encodeFocus(false).
    h.emit({ type: "setTextInput", active: true, multiline: false, sessionGen: 1, x: 0, y: 0, w: 80, h: 24, caretX: 0, caretY: 0, caretH: 18 });
    const fBeforeUnload = h.focusMsgs().length;
    h.winTarget.emit("pagehide", { persisted: false });
    assert.equal(h.focusMsgs().slice(fBeforeUnload).includes(0), false);
    h.ctrl.finalize(0, "");
  }
}

async function testHostFocusResetR6(makeR3Harness, workerMod) {
  const { createWorkerRuntime } = workerMod;

  // R6 P0-1: worker.mjs -> host.mjs end-to-end windowVisible forwarding (false hides, omit preserves, true restores after BFCache).
  {
    const h = makeR3Harness();
    const rt = createWorkerRuntime({ post: (m) => h.emit(m) });
    rt.host.attach(() => {}, () => {});
    rt.host.syncHosts({ syncSeq: 1, windowVisible: true, upserts: [h.hostSpec("wv1", 1, { focus: true })], removes: [] });
    const f1 = h.iframes[0];
    assert.equal(f1.style.visibility, "visible");
    assert.equal(h.ctrl.getState().focusClaimState, "LIVE_HOST");
    // Hide via worker runtime -> host must receive windowVisible:false and enter STALE_HOST.
    rt.host.syncHosts({ syncSeq: 2, windowVisible: false, upserts: [], removes: [] });
    assert.equal(f1.style.visibility, "hidden");
    assert.equal(h.ctrl.getState().focusClaimState, "STALE_HOST");
    // Direct worker restore without pagehide/pageshow must restore LIVE_HOST immediately.
    rt.host.syncHosts({ syncSeq: 3, windowVisible: true, upserts: [], removes: [] });
    assert.equal(f1.style.visibility, "visible");
    assert.equal(h.ctrl.getState().focusClaimState, "LIVE_HOST");
    assert.equal(h.doc.activeElement, f1);
    // Re-hide; omitted windowVisible keeps hostWindowVisible=false.
    rt.host.syncHosts({ syncSeq: 4, windowVisible: false, upserts: [], removes: [] });
    assert.equal(f1.style.visibility, "hidden");
    assert.equal(h.ctrl.getState().focusClaimState, "STALE_HOST");
    rt.host.syncHosts({ syncSeq: 5, upserts: [h.hostSpec("wv1", 1, { focus: true })], removes: [] });
    assert.equal(f1.style.visibility, "hidden");
    assert.equal(h.ctrl.getState().focusClaimState, "STALE_HOST");
    // BFCache cycle followed by windowVisible:true from worker restores LIVE_HOST.
    h.winTarget.emit("pagehide", { persisted: true });
    h.winTarget.emit("pageshow", { persisted: true });
    rt.host.syncHosts({ syncSeq: 6, windowVisible: true, recoveryEpoch: 1, upserts: [], removes: [] });
    assert.equal(f1.style.visibility, "visible");
    assert.equal(h.ctrl.getState().focusClaimState, "LIVE_HOST");
    assert.equal(h.doc.activeElement, f1);
    rt.localStop();
    h.ctrl.finalize(0, "");
  }

  // R6 P1-1: hostWindowVisible=false && canArbitrate=true must NOT promote LIVE_HOST or clear sticky STALE_HOST.pending.
  {
    const h = makeR3Harness();
    h.emit({ type: "syncHosts", syncSeq: 1, windowVisible: false, upserts: [h.hostSpec("wv1", 1, { focus: true })], removes: [] });
    const f1 = h.iframes[0];
    assert.equal(f1.style.visibility, "hidden");
    assert.notEqual(h.doc.activeElement, f1);
    assert.equal(h.ctrl.getState().focusClaimState, "STALE_HOST");
    // Programmatic focus (win.focus) while hostWindowVisible=false keeps STALE_HOST.pending.
    h.winTarget.emit("focus");
    assert.equal(h.ctrl.getState().focusClaimState, "STALE_HOST");
    // Sticky DOM focus evidence on non-interactive iframe (STALE_HOST) preserves pending STALE_HOST.
    h.doc.activeElement = f1;
    h.docTarget.emit("focusin", { target: f1 });
    assert.equal(h.ctrl.getState().focusClaimState, "STALE_HOST");
    // Once windowVisible turns true, LIVE_HOST is restored and focused cleanly.
    h.emit({ type: "syncHosts", syncSeq: 2, windowVisible: true, upserts: [], removes: [] });
    assert.equal(h.ctrl.getState().focusClaimState, "LIVE_HOST");
    assert.equal(h.doc.activeElement, f1);
    assert.equal(f1.style.visibility, "visible");
    h.ctrl.finalize(0, "");
  }

  // R6 P1-2: Hide -> pagehide(persisted=true) -> pageshow(visible) -> visibilitychange(hidden/visible) -> Activate.
  {
    const h = makeR3Harness();
    h.emit({ type: "syncHosts", syncSeq: 1, windowVisible: true, upserts: [h.hostSpec("wv1", 1, { focus: true })], removes: [] });
    const f1 = h.iframes[0];
    h.emit({ type: "setVisible", visible: false });
    h.emit({ type: "syncHosts", syncSeq: 2, windowVisible: false, upserts: [], removes: [] });
    assert.equal(f1.style.visibility, "hidden");
    assert.equal(h.ctrl.getState().focusClaimState, "STALE_HOST");
    h.winTarget.emit("pagehide", { persisted: true });
    h.doc.visibilityState = "visible";
    h.winTarget.emit("pageshow", { persisted: true });
    assert.equal(f1.style.visibility, "hidden", "pageshow while canvasVisible=false must keep hostWindowVisible=false");
    assert.equal(h.ctrl.getState().focusClaimState, "STALE_HOST");
    h.doc.visibilityState = "hidden";
    h.docTarget.emit("visibilitychange");
    assert.equal(f1.style.visibility, "hidden");
    assert.equal(h.ctrl.getState().focusClaimState, "STALE_HOST");
    h.doc.visibilityState = "visible";
    h.docTarget.emit("visibilitychange");
    assert.equal(f1.style.visibility, "hidden");
    assert.equal(h.ctrl.getState().focusClaimState, "STALE_HOST");
    // Calling setVisible(true) before syncHosts(windowVisible:true) must keep iframe hidden and STALE_HOST.
    h.emit({ type: "setVisible", visible: true });
    assert.equal(f1.style.visibility, "hidden", "setVisible(true) before windowVisible:true must remain hidden");
    assert.equal(h.ctrl.getState().focusClaimState, "STALE_HOST");
    h.emit({ type: "syncHosts", syncSeq: 3, windowVisible: true, recoveryEpoch: 1, upserts: [], removes: [] });
    assert.equal(f1.style.visibility, "visible");
    assert.equal(h.ctrl.getState().focusClaimState, "LIVE_HOST");
    assert.equal(h.doc.activeElement, f1);
    h.ctrl.finalize(0, "");
  }

  // R6 P1-3 + R7 single-source relayBar.hadFocus lifecycle (counterexamples A, B, C).
  {
    const h = makeR3Harness();
    const origCreate = h.doc.createElement.bind(h.doc);
    h.doc.createElement = (tag) => {
      const el = origCreate(tag);
      if (tag === "input") el.oncancel = null;
      return el;
    };
    const mountRelay = (reqID) => {
      h.emit({ type: "openFileDialog", reqID, multiple: false, acceptSuffixes: [] });
      const bar = h.body.children.find((c) => c.getAttribute("role") === "dialog");
      assert.ok(bar);
      return bar;
    };
    // Happy path: relayBar focused -> retreats to neutral body -> Escape reclaims APP.
    const bar1 = mountRelay(601);
    const retry1 = bar1.children[0];
    h.doc.activeElement = retry1;
    h.docTarget.emit("focusin", { target: retry1 });
    assert.equal(h.ctrl.getState().focusClaimState, "EXTERNAL");
    h.doc.activeElement = h.body;
    h.winTarget.emit("keydown", { key: "Escape", code: "Escape", target: h.body, preventDefault() {} });
    assert.equal(h.ctrl.getState().focusClaimState, "APP");
    assert.equal(h.doc.activeElement, h.canvas);

    // Direct external move before Escape must NOT steal focus.
    const bar2 = mountRelay(602);
    h.doc.activeElement = bar2.children[0];
    h.docTarget.emit("focusin", { target: bar2.children[0] });
    assert.equal(h.ctrl.getState().focusClaimState, "EXTERNAL");
    h.doc.activeElement = h.extInput;
    h.docTarget.emit("focusin", { target: h.extInput });
    const cBeforeEsc = h.getFocusCounts().canvas;
    h.winTarget.emit("keydown", { key: "Escape", code: "Escape", target: h.extInput, preventDefault() {} });
    assert.equal(h.ctrl.getState().focusClaimState, "EXTERNAL");
    assert.equal(h.doc.activeElement, h.extInput);
    assert.equal(h.getFocusCounts().canvas, cBeforeEsc);

    // Counterexample A: relayBar -> extInput -> neutral body -> Escape / Window.Hide / pagehide(persisted=true) all keep EXTERNAL.
    for (const [reqID, dismissFn] of [
      [603, () => h.winTarget.emit("keydown", { key: "Escape", code: "Escape", target: h.body, preventDefault() {} })],
      [604, () => {
        h.emit({ type: "setVisible", visible: false });
        h.emit({ type: "cancelFileDialog", reqID: 604, relayOnly: true });
        h.emit({ type: "setVisible", visible: true });
      }],
      [605, () => {
        h.winTarget.emit("pagehide", { persisted: true });
        h.winTarget.emit("pageshow", { persisted: true });
      }],
    ]) {
      const bar = mountRelay(reqID);
      h.doc.activeElement = bar.children[0];
      h.docTarget.emit("focusin", { target: bar.children[0] });
      h.doc.activeElement = h.extInput;
      h.docTarget.emit("focusin", { target: h.extInput });
      h.doc.activeElement = h.body;
      const cBeforeA = h.getFocusCounts().canvas;
      dismissFn();
      assert.equal(h.ctrl.getState().focusClaimState, "EXTERNAL", `counterexample A reqID=${reqID}`);
      assert.equal(h.getFocusCounts().canvas, cBeforeA, `counterexample A no canvas.focus reqID=${reqID}`);
    }

    // Counterexample B: relayBar -> HostWebView (LIVE_HOST) -> cancel / Window.Hide() preserves LIVE_HOST / STALE_HOST.pending.
    h.doc.activeElement = h.canvas;
    h.docTarget.emit("focusin", { target: h.canvas });
    h.emit({ type: "syncHosts", syncSeq: 1, windowVisible: true, upserts: [h.hostSpec("wv1", 1, { focus: true })], removes: [] });
    const f1 = h.iframes[0];
    const barB1 = mountRelay(606);
    h.doc.activeElement = barB1.children[0];
    h.docTarget.emit("focusin", { target: barB1.children[0] });
    h.doc.activeElement = f1;
    h.docTarget.emit("focusin", { target: f1 });
    assert.equal(h.ctrl.getState().focusClaimState, "LIVE_HOST");
    h.emit({ type: "cancelFileDialog", reqID: 606, relayOnly: true });
    assert.equal(h.ctrl.getState().focusClaimState, "LIVE_HOST");
    assert.equal(h.doc.activeElement, f1);

    const barB2 = mountRelay(607);
    h.doc.activeElement = barB2.children[0];
    h.docTarget.emit("focusin", { target: barB2.children[0] });
    h.doc.activeElement = f1;
    h.docTarget.emit("focusin", { target: f1 });
    assert.equal(h.ctrl.getState().focusClaimState, "LIVE_HOST");
    h.emit({ type: "setVisible", visible: false });
    h.emit({ type: "cancelFileDialog", reqID: 607, relayOnly: true });
    assert.equal(h.ctrl.getState().focusClaimState, "STALE_HOST");
    h.emit({ type: "setVisible", visible: true });
    assert.equal(h.ctrl.getState().focusClaimState, "LIVE_HOST");
    assert.equal(h.doc.activeElement, f1);

    // Counterexample C: relayBar hadFocus -> blurActiveHostAndReconcile moves focus synchronously to extInput (no doc focusin)
    // -> neutral body -> Escape unmount keeps EXTERNAL and never calls claimApp()/canvas.focus().
    const barC = mountRelay(608);
    h.doc.activeElement = barC.children[0];
    h.docTarget.emit("focusin", { target: barC.children[0] });
    assert.equal(h.ctrl.getState().focusClaimState, "EXTERNAL");
    f1.blur = () => { h.doc.activeElement = h.extInput; };
    h.doc.activeElement = f1;
    h.emit({ type: "setVisible", visible: false });
    assert.equal(h.doc.activeElement, h.extInput);
    h.emit({ type: "setVisible", visible: true });
    h.doc.activeElement = h.body;
    const cBeforeC = h.getFocusCounts().canvas;
    h.winTarget.emit("keydown", { key: "Escape", code: "Escape", target: h.body, preventDefault() {} });
    assert.equal(h.ctrl.getState().focusClaimState, "EXTERNAL");
    assert.equal(h.getFocusCounts().canvas, cBeforeC);
    h.ctrl.finalize(0, "");
  }

  // R6 P2-1 + R7 discrimination: verify host.mjs runFocusTxn wrapper forwards opts and textBridge.deactivate(false)
  // keeps observeOnly:true with zero canvas.focus() while canvasVisible=true, pageUnloading=false, osWindowFocused=true.
  {
    const wrapperMatch = hostSource.match(/runFocusTxn:\s*(\([^)]*\)\s*=>\s*focusArbiter\.runFocusTxn\([^)]*\)),/);
    assert.ok(wrapperMatch, "must locate createTextBridge runFocusTxn wrapper in host.mjs");
    const wrappedSource = `${hostSource}\nexport { createFocusArbiter as __r7CreateFocusArbiter, createTextBridge as __r7CreateTextBridge };`;
    const wrappedMod = await import(`data:text/javascript;base64,${Buffer.from(wrappedSource, "utf8").toString("base64")}`);
    const body = makeRichEl("body", null);
    const canvas = makeRichEl("canvas", null);
    let canvasFocusCalls = 0;
    const origCanvasFocus = canvas.focus.bind(canvas);
    canvas.focus = () => { canvasFocusCalls += 1; origCanvasFocus(); doc.activeElement = canvas; };
    const doc = {
      visibilityState: "visible",
      body,
      documentElement: body,
      activeElement: canvas,
      hasFocus: () => true,
      createElement: (tag) => {
        const el = makeRichEl(tag, doc);
        const orig = el.focus.bind(el);
        el.focus = () => { orig(); doc.activeElement = el; };
        return el;
      },
      createTextNode: (t) => makeTextNode(t),
    };
    body.ownerDocument = doc;
    canvas.ownerDocument = doc;
    body.appendChild(canvas);
    const win = { innerWidth: 640, innerHeight: 480, devicePixelRatio: 1, matchMedia: () => ({ matches: false }) };
    const recordedTxns = [];
    let tb = null;
    const rawArbiter = wrappedMod.__r7CreateFocusArbiter({
      doc, win, getCanvas: () => canvas, getTextBridge: () => tb,
      getAriaBridge: () => null, getHostBridge: () => null,
      isStopped: () => false, isCanvasVisible: () => true,
      isPageSuspended: () => false, isPageUnloading: () => false,
      isOSWindowFocused: () => true, setOSWindowFocused() {},
      withInternalFocusTransfer: (fn) => fn(),
    });
    const focusArbiter = {
      ...rawArbiter,
      runFocusTxn: (reason, mutate, opts) => {
        recordedTxns.push({ reason, observeOnly: opts?.observeOnly });
        return rawArbiter.runFocusTxn(reason, mutate, opts);
      },
    };
    const forwardedRunFocusTxn = new Function("focusArbiter", `return (${wrapperMatch[1]});`)(focusArbiter);
    tb = wrappedMod.__r7CreateTextBridge({
      win, doc, getCanvas: () => canvas, getContainer: () => body,
      readCanvasRect: () => ({ left: 0, top: 0, width: 640, height: 480 }),
      forceTextarea: true, sendControl() {}, clearPendingKey() {}, consumePendingKey: () => 0,
      runFocusTxn: forwardedRunFocusTxn,
      shouldAutoFocus: () => true, canRestoreCanvasFocus: () => true,
    });
    tb.applySnapshot({ active: true, multiline: false, sessionGen: 1, x: 0, y: 0, w: 80, h: 24, caretX: 0, caretY: 0, caretH: 18 });
    recordedTxns.length = 0;
    const beforeFalse = canvasFocusCalls;
    tb.deactivate(false);
    assert.deepEqual(recordedTxns, [{ reason: "textBridgeDeactivate", observeOnly: true }]);
    assert.equal(canvasFocusCalls, beforeFalse, "deactivate(false) in active arbitrable state must not call canvas.focus()");
    // Contrast: deactivate(true) passes observeOnly:false and restores canvas focus.
    tb.applySnapshot({ active: true, multiline: false, sessionGen: 2, x: 0, y: 0, w: 80, h: 24, caretX: 0, caretY: 0, caretH: 18 });
    recordedTxns.length = 0;
    const beforeTrue = canvasFocusCalls;
    tb.deactivate(true);
    assert.deepEqual(recordedTxns, [{ reason: "textBridgeDeactivate", observeOnly: false }]);
    assert.equal(canvasFocusCalls, beforeTrue + 1, "deactivate(true) must restore canvas focus");
  }

  // R7 P2: applyVisible(false) sets canvasVisible=false before blur() so synchronous f1.blur() -> f2 never enters LIVE_HOST,
  // while DOM hiding still runs strictly after blur().
  {
    const h = makeR3Harness();
    h.emit({ type: "syncHosts", syncSeq: 1, windowVisible: true, upserts: [h.hostSpec("wv1", 1, { focus: true }), h.hostSpec("wv2", 2)], removes: [] });
    const [f1, f2] = h.iframes;
    const hideOrder = [];
    let f2VisAtBlur = "";
    let f1Vis = f1.style.visibility;
    Object.defineProperty(f1.style, "visibility", {
      configurable: true,
      get: () => f1Vis,
      set: (v) => {
        if (v === "hidden") hideOrder.push("hide-f1");
        f1Vis = v;
      },
    });
    f1.blur = () => {
      hideOrder.push("blur");
      f2VisAtBlur = f2.style.visibility;
      h.doc.activeElement = f2;
    };
    h.emit({ type: "setVisible", visible: false });
    assert.equal(hideOrder[0], "blur", "blur() must execute before DOM hide");
    assert.ok(hideOrder.indexOf("hide-f1") > 0, "DOM hide must follow blur()");
    assert.equal(f2VisAtBlur, "visible", "f2 DOM visibility must still be visible during blur()");
    assert.equal(h.ctrl.getState().focusClaimState, "STALE_HOST", "sync blur onto f2 during hide must not become LIVE_HOST");
    assert.equal(h.getAriaHiddenViolations(), 0);
    assert.equal(f1.style.visibility, "hidden");
    assert.equal(f2.style.visibility, "hidden");
    h.ctrl.finalize(0, "");
  }

  // R6 P2-2: setVisible(false) triggering iframe.blur() synchronously onto externalInput reconciles EXTERNAL immediately.
  {
    const h = makeR3Harness();
    h.emit({ type: "syncHosts", syncSeq: 1, windowVisible: true, upserts: [h.hostSpec("wv1", 1, { focus: true })], removes: [] });
    const f1 = h.iframes[0];
    f1.blur = () => { h.doc.activeElement = h.extInput; };
    const evMark = h.hostEvents().length;
    const cBefore = h.getFocusCounts().canvas;
    h.emit({ type: "setVisible", visible: false });
    assert.equal(h.doc.activeElement, h.extInput);
    assert.equal(h.ctrl.getState().focusClaimState, "EXTERNAL");
    assert.equal(h.getFocusCounts().canvas, cBefore);
    assert.deepEqual(h.hostEvents().slice(evMark).map((e) => e.kind), [6]);
    h.ctrl.finalize(0, "");
  }

  // R6 P2-3: clearAll:true with windowVisible:false must not overwrite hostWindowVisible for subsequent hosts.
  {
    const h = makeR3Harness();
    h.emit({ type: "syncHosts", syncSeq: 1, windowVisible: true, upserts: [h.hostSpec("wv1", 1, { focus: true })], removes: [] });
    h.emit({ type: "syncHosts", syncSeq: 2, clearAll: true, windowVisible: false, upserts: [], removes: [] });
    assert.equal(h.ctrl.getState().focusClaimState, "APP");
    h.emit({ type: "syncHosts", syncSeq: 3, upserts: [h.hostSpec("wv2", 1, { focus: true })], removes: [] });
    const f2 = h.iframes[1];
    assert.equal(f2.style.visibility, "visible");
    assert.equal(h.ctrl.getState().focusClaimState, "LIVE_HOST");
    assert.equal(h.doc.activeElement, f2);
    h.ctrl.finalize(0, "");
  }
}

async function testBFCacheRecoveryEpochAndP2(makeR3Harness, workerMod) {
  const { createWorkerRuntime } = workerMod;

  // (1) Stale-epoch late syncHosts(windowVisible:false, recoveryEpoch:0) and implicit-0 (undefined)
  // after pageshow(persisted=true) must NOT re-hide iframe or run focus txn, while advancing appliedSyncSeq;
  // current-epoch syncHosts(windowVisible:false, recoveryEpoch:1) still takes effect (11-step drift fix).
  {
    const h = makeR3Harness();
    h.emit({ type: "syncHosts", syncSeq: 1, windowVisible: true, recoveryEpoch: 0, upserts: [h.hostSpec("wv1", 1, { focus: true })], removes: [] });
    const f1 = h.iframes[0];
    assert.equal(h.ctrl.getState().recoveryEpoch, 0);
    assert.equal(f1.style.visibility, "visible");
    assert.equal(h.ctrl.getState().focusClaimState, "LIVE_HOST");

    h.winTarget.emit("pagehide", { persisted: true });
    h.doc.activeElement = h.body;
    h.winTarget.emit("pageshow", { persisted: true });
    assert.equal(h.ctrl.getState().recoveryEpoch, 1);
    assert.equal(f1.style.visibility, "visible");
    assert.equal(h.ctrl.getState().focusClaimState, "LIVE_HOST");
    assert.equal(h.doc.activeElement, f1);

    let hasFocusCalls = 0;
    const origHasFocus = h.doc.hasFocus;
    h.doc.hasFocus = () => { hasFocusCalls += 1; return origHasFocus(); };
    const focusBefore = h.getFocusCounts().total;
    const hostEvBefore = h.hostEvents().length;

    // Late stale-epoch (0) and omitted-epoch (treated as 0) pure visibility patches must early-return cleanly.
    h.emit({ type: "syncHosts", syncSeq: 2, windowVisible: false, recoveryEpoch: 0, upserts: [], removes: [] });
    h.emit({ type: "syncHosts", syncSeq: 3, windowVisible: false, upserts: [], removes: [] });
    assert.equal(f1.style.visibility, "visible");
    assert.equal(h.ctrl.getState().focusClaimState, "LIVE_HOST");
    assert.equal(h.doc.activeElement, f1);
    assert.equal(hasFocusCalls, 0, "pure stale-epoch patch must exit before refreshOSWindowFocus/runFocusTxn");
    assert.equal(h.getFocusCounts().total, focusBefore);
    assert.equal(h.hostEvents().length, hostEvBefore);

    // appliedSyncSeq advanced to 3, so replaying syncSeq=2 even with epoch=1 is ignored.
    h.emit({ type: "syncHosts", syncSeq: 2, windowVisible: false, recoveryEpoch: 1, upserts: [], removes: [] });
    assert.equal(f1.style.visibility, "visible");

    // Current-epoch (1) windowVisible:false patch (e.g. Go Hide reconciliation) takes effect immediately.
    h.emit({ type: "syncHosts", syncSeq: 4, windowVisible: false, recoveryEpoch: 1, upserts: [], removes: [] });
    assert.equal(f1.style.visibility, "hidden");
    assert.equal(h.ctrl.getState().focusClaimState, "STALE_HOST");
    assert.ok(hasFocusCalls > 0);
    h.ctrl.finalize(0, "");
  }

  // (2) Mixed stale-epoch patch (Q3=80%): must apply upserts/removes/clearAll normally while ignoring stale windowVisible.
  {
    const h = makeR3Harness();
    h.emit({ type: "syncHosts", syncSeq: 1, windowVisible: true, recoveryEpoch: 0, upserts: [h.hostSpec("wv1", 1, { focus: true })], removes: [] });
    h.winTarget.emit("pagehide", { persisted: true });
    h.doc.activeElement = h.body;
    h.winTarget.emit("pageshow", { persisted: true });
    assert.equal(h.ctrl.getState().recoveryEpoch, 1);

    h.emit({
      type: "syncHosts",
      syncSeq: 2,
      windowVisible: false,
      recoveryEpoch: 0,
      upserts: [h.hostSpec("wv2", 2, { focus: false })],
      removes: ["wv1"],
    });
    assert.equal(h.ctrl.getState().hostWebViewCount, 1);
    const f2 = h.iframes[1];
    assert.equal(f2.style.visibility, "visible", "stale windowVisible:false must not hide upserted host");

    // Stale clearAll still clears entries without corrupting hostWindowVisible.
    h.emit({ type: "syncHosts", syncSeq: 3, clearAll: true, windowVisible: false, recoveryEpoch: 0, upserts: [], removes: [] });
    assert.equal(h.ctrl.getState().hostWebViewCount, 0);
    h.emit({ type: "syncHosts", syncSeq: 4, recoveryEpoch: 1, upserts: [h.hostSpec("wv3", 3, { focus: true })], removes: [] });
    assert.equal(h.iframes[2].style.visibility, "visible");
    h.ctrl.finalize(0, "");
  }

  // (3) Invalid recoveryEpoch rejected by both worker.mjs and host.mjs without advancing appliedSyncSeq.
  {
    const forwarded = [];
    const rt = createWorkerRuntime({ post: (m) => forwarded.push(m) });
    rt.host.attach(() => {}, () => {});
    for (const bad of [-1, 1.5, Number.NaN, 0x100000000, "1", null]) {
      rt.host.syncHosts({ syncSeq: 1, windowVisible: true, recoveryEpoch: bad, upserts: [], removes: [] });
    }
    assert.equal(forwarded.filter((m) => m.type === "syncHosts").length, 0);
    rt.host.syncHosts({ syncSeq: 1, windowVisible: true, recoveryEpoch: 0, upserts: [], removes: [] });
    rt.host.syncHosts({ syncSeq: 2, windowVisible: false, recoveryEpoch: 0xffffffff, upserts: [], removes: [] });
    const sent = forwarded.filter((m) => m.type === "syncHosts");
    assert.equal(sent.length, 2);
    assert.equal(sent[0].recoveryEpoch, 0);
    assert.equal(sent[1].recoveryEpoch, 0xffffffff);
    rt.localStop();

    const h = makeR3Harness();
    for (const bad of [-1, 1.5, Number.NaN, 0x100000000, "1", null]) {
      h.emit({ type: "syncHosts", syncSeq: 1, windowVisible: true, recoveryEpoch: bad, upserts: [h.hostSpec("wv1", 1)], removes: [] });
    }
    assert.equal(h.ctrl.getState().hostWebViewCount, 0);
    // Because invalid patches were rejected before advancing appliedSyncSeq, syncSeq=1 still succeeds.
    h.emit({ type: "syncHosts", syncSeq: 1, windowVisible: true, recoveryEpoch: 0, upserts: [h.hostSpec("wv1", 1)], removes: [] });
    assert.equal(h.ctrl.getState().hostWebViewCount, 1);
    h.ctrl.finalize(0, "");
  }

  // (4) recoveryEpoch progression across repeated BFCache cycles, max uint32 lifecycle packet validation, and detachInputs reset.
  {
    const h = makeR3Harness();
    const lcPackets = () => h.posted.filter((m) => m instanceof ArrayBuffer && new Uint8Array(m)[0] === 8).map((m) => Array.from(new Uint8Array(m)));
    h.winTarget.emit("pagehide", { persisted: true });
    h.winTarget.emit("pageshow", { persisted: true });
    assert.equal(h.ctrl.getState().recoveryEpoch, 1);
    h.winTarget.emit("pagehide", { persisted: true });
    h.winTarget.emit("pageshow", { persisted: true });
    assert.equal(h.ctrl.getState().recoveryEpoch, 2);
    assert.deepEqual(lcPackets(), [
      [8, 1, 0, 0, 0, 0, 0, 0],
      [8, 2, 1, 0, 1, 0, 0, 0],
      [8, 1, 0, 0, 1, 0, 0, 0],
      [8, 2, 1, 0, 2, 0, 0, 0],
    ]);
    h.ctrl.finalize(0, "");
    assert.equal(h.ctrl.getState().recoveryEpoch, 0, "detachInputs must reset recoveryEpoch to 0");

    // Verify worker.mjs accepts max uint32 LIFECYCLE_RESUME packet.
    const recv = [];
    const rt = createWorkerRuntime({ post: () => {} });
    rt.host.attach((u8) => recv.push(Array.from(u8)), () => {});
    rt.enqueueMessage(encodeLifecycle(2, true, 0xffffffff));
    await flushMicrotasks();
    assert.deepEqual(recv, [[8, 2, 1, 0, 0xff, 0xff, 0xff, 0xff]]);
    rt.localStop();
  }

  // (5) Item 3 P2-A: pagehide(persisted=true) sets pageSuspended=true before runFocusTxn("pagehideSuspend")
  // so synchronous f1.blur() -> f2 never enters LIVE_HOST(f2), while f1.blur() -> extInput still becomes EXTERNAL.
  {
    const h = makeR3Harness();
    h.emit({ type: "syncHosts", syncSeq: 1, windowVisible: true, upserts: [h.hostSpec("wv1", 1, { focus: true }), h.hostSpec("wv2", 2)], removes: [] });
    const [f1, f2] = h.iframes;
    let suspendedDuringBlur = false;
    let f2VisDuringBlur = "";
    f1.blur = () => {
      suspendedDuringBlur = h.ctrl.getState().pageSuspended;
      f2VisDuringBlur = f2.style.visibility;
      h.doc.activeElement = f2;
    };
    h.winTarget.emit("pagehide", { persisted: true });
    assert.equal(suspendedDuringBlur, true, "pageSuspended must already be true when f1.blur() runs");
    assert.equal(f2VisDuringBlur, "visible", "DOM hide must still run after blur()");
    assert.equal(h.getAriaHiddenViolations(), 0);
    assert.equal(f1.style.visibility, "hidden");
    assert.equal(f2.style.visibility, "hidden");
    // pageshow on neutral body restores original wv1 (f1), proving focusClaim was never hijacked to wv2 (f2).
    h.doc.activeElement = h.body;
    h.winTarget.emit("pageshow", { persisted: true });
    assert.equal(h.ctrl.getState().focusClaimState, "LIVE_HOST");
    assert.equal(h.doc.activeElement, f1);
    assert.equal(h.ctrl.getState().hostFocusedID, "wv1");

    // Contrast: synchronous blur onto externalInput during pagehide(persisted=true) still reconciles EXTERNAL.
    f1.blur = () => { h.doc.activeElement = h.extInput; };
    h.winTarget.emit("pagehide", { persisted: true });
    assert.equal(h.ctrl.getState().focusClaimState, "EXTERNAL");
    h.ctrl.finalize(0, "");
  }

  // (6) Item 3 P2-B: flushDeferred(txn) drains tasks enqueued reentrantly by nested runFocusTxn inside afterBarrier.
  {
    const wrappedSource = `${hostSource}\nexport { createFocusArbiter as __w114CreateFocusArbiter };`;
    const wrappedMod = await import(`data:text/javascript;base64,${Buffer.from(wrappedSource, "utf8").toString("base64")}`);
    const body = makeRichEl("body", null);
    const canvas = makeRichEl("canvas", null);
    const doc = { visibilityState: "visible", body, documentElement: body, activeElement: canvas, hasFocus: () => true };
    body.ownerDocument = doc;
    canvas.ownerDocument = doc;
    body.appendChild(canvas);
    const win = { innerWidth: 640, innerHeight: 480, devicePixelRatio: 1 };
    const arbiter = wrappedMod.__w114CreateFocusArbiter({
      doc, win, getCanvas: () => canvas, getTextBridge: () => null,
      getAriaBridge: () => null, getHostBridge: () => null,
      isStopped: () => false, isCanvasVisible: () => true,
      isPageSuspended: () => false, isPageUnloading: () => false,
      isOSWindowFocused: () => true, setOSWindowFocused() {},
      withInternalFocusTransfer: (fn) => fn(),
    });
    const order = [];
    arbiter.runFocusTxn("outer", (txn) => {
      txn.afterBarrier(() => {
        order.push("first");
        arbiter.runFocusTxn("nested1", (inner1) => {
          inner1.afterBarrier(() => {
            order.push("nested1");
            arbiter.runFocusTxn("nested2", (inner2) => {
              inner2.afterBarrier(() => {
                order.push("nested2");
              });
            });
          });
        });
      });
    });
    assert.deepEqual(order, ["first", "nested1", "nested2"]);
  }
}

function makeGlyphTestRequest(overrides = {}) {
  const style = {
    fontStack: ["serif"],
    sizePx: 16,
    weight: 400,
    italic: false,
    lang: "",
    dpr: 1,
    ...(overrides.style ?? {}),
  };
  return {
    style,
    text: "A",
    clusterStarts: [0],
    rightToLeft: false,
    colorMode: 0,
    ...overrides,
    style,
  };
}

function makeFakeGlyphCanvas(options = {}) {
  const instances = [];

  class FakeGlyphContext {
    constructor(canvas) {
      this.canvas = canvas;
      this.measurements = [];
      this.fillCalls = [];
      if (options.langSupported !== false) this.lang = "";
      this.reset();
    }

    reset() {
      this.font = "";
      this.textBaseline = "";
      this.textAlign = "";
      this.direction = "";
      this.fillStyle = "";
      this.globalAlpha = 0;
      this.globalCompositeOperation = "destination-over";
      this.shadowColor = "#ff0000";
      this.shadowBlur = 9;
      this.shadowOffsetX = 7;
      this.shadowOffsetY = -7;
      this.filter = "blur(2px)";
      this.imageSmoothingEnabled = true;
      this.transforms = [];
    }

    setTransform(...args) {
      this.transforms.push(args);
    }

    measureText(text) {
      if (options.probeThrow && text === "") throw new Error("probe failed");
      if (options.measureThrow && text !== "") throw new Error("measure failed");
      this.measurements.push(text);
      const custom = options.metrics?.(text, this) ?? {};
      return {
        actualBoundingBoxLeft: -1,
        actualBoundingBoxRight: Math.max(1, text.length * 10 + 1),
        actualBoundingBoxAscent: 12,
        actualBoundingBoxDescent: 4,
        fontBoundingBoxAscent: 14,
        fontBoundingBoxDescent: 5,
        width: text.length * 10,
        ...custom,
      };
    }

    fillText(text, x, y) {
      if (options.fillThrow) throw new Error("fill failed");
      this.fillCalls.push({
        text,
        x,
        y,
        font: this.font,
        lang: this.lang,
        textBaseline: this.textBaseline,
        textAlign: this.textAlign,
        direction: this.direction,
        fillStyle: this.fillStyle,
        globalAlpha: this.globalAlpha,
        globalCompositeOperation: this.globalCompositeOperation,
        shadowColor: this.shadowColor,
        shadowBlur: this.shadowBlur,
        shadowOffsetX: this.shadowOffsetX,
        shadowOffsetY: this.shadowOffsetY,
        filter: this.filter,
        imageSmoothingEnabled: this.imageSmoothingEnabled,
        transforms: this.transforms.map((args) => [...args]),
      });
    }

    getImageData(x, y, width, height) {
      if (options.imageThrow) throw new Error("readback failed");
      const data = new Uint8ClampedArray(width * height * 4);
      const setPixel = (px, py, rgba) => {
        if (px < 0 || py < 0 || px >= width || py >= height) return;
        data.set(rgba, (py * width + px) * 4);
      };
      const fill = this.fillCalls[this.fillCalls.length - 1];
      if (options.paint) {
        options.paint({ data, width, height, fill, drawIndex: this.fillCalls.length, setPixel });
      } else if (!options.noInk && fill) {
        setPixel(fill.x - 1, fill.y - 12, [200, 100, 50, 128]);
      }
      return { data, width, height };
    }
  }

  class FakeGlyphCanvas {
    constructor(width, height) {
      if (options.constructorThrow) throw new Error("canvas denied");
      this._width = width;
      this._height = height;
      this.context = null;
      instances.push(this);
    }

    get width() { return this._width; }
    set width(value) {
      if (options.zeroWidthThrow && value === 0) throw new Error("width reset failed");
      this._width = value;
      this.context?.reset();
    }
    get height() { return this._height; }
    set height(value) {
      this._height = value;
      this.context?.reset();
    }

    getContext(kind, contextOptions) {
      this.contextKind = kind;
      this.contextOptions = contextOptions;
      if (options.contextThrow) throw new Error("context denied");
      if (options.nullContext) return null;
      this.context = new FakeGlyphContext(this);
      if (options.invalidProbe) {
        const originalMeasure = this.context.measureText.bind(this.context);
        this.context.measureText = (text) => {
          const measured = originalMeasure(text);
          if (text === "") measured.actualBoundingBoxLeft = NaN;
          return measured;
        };
      }
      return this.context;
    }
  }

  return { Canvas: FakeGlyphCanvas, instances };
}

function testWorkerGlyph(mod) {
  const { createGlyphEngine, createWorkerRuntime } = mod;

  for (const Canvas of [null, undefined, 1]) {
    const engine = createGlyphEngine({ OffscreenCanvas: Canvas });
    assert.equal(engine.capability(), "unavailable");
    assert.equal(engine.rasterize(makeGlyphTestRequest()).status, 4);
    engine.dispose();
    assert.equal(engine.capability(), "closed");
  }
  for (const options of [{ invalidProbe: true }, { nullContext: true }, { contextThrow: true }, { probeThrow: true }, { constructorThrow: true }]) {
    const fixture = makeFakeGlyphCanvas(options);
    const engine = createGlyphEngine({ OffscreenCanvas: fixture.Canvas });
    assert.equal(engine.capability(), "unavailable");
    assert.equal(engine.rasterize(makeGlyphTestRequest()).status, 4);
    if (options.contextThrow || options.probeThrow) {
      assert.equal(fixture.instances[0].width, 0);
      assert.equal(fixture.instances[0].height, 0);
    }
    engine.dispose();
  }

  const monoFixture = makeFakeGlyphCanvas();
  const monoEngine = createGlyphEngine({ OffscreenCanvas: monoFixture.Canvas });
  assert.equal(monoEngine.capability(), "ready");
  assert.equal(monoFixture.instances.length, 1);
  assert.equal(monoFixture.instances[0].contextKind, "2d");
  assert.deepEqual(monoFixture.instances[0].contextOptions, { willReadFrequently: true, colorSpace: "srgb" });
  const mono = monoEngine.rasterize(makeGlyphTestRequest());
  assert.equal(mono.status, 0);
  assert.deepEqual([...mono.pixels], [128]);
  assert.equal(mono.width, 1);
  assert.equal(mono.height, 1);
  assert.equal(mono.bearingX, -1);
  assert.equal(mono.bearingY, 12);
  assert.equal(mono.ascent, 14);
  assert.equal(mono.descent, 5);
  assert.equal(mono.advance, 10);
  assert.deepEqual(mono.clusterPrefixes, [0, 10]);
  assert.equal(mono.color, false);
  const initialFill = monoFixture.instances[0].context.fillCalls[0];
  assert.equal(initialFill.globalCompositeOperation, "source-over");
  assert.equal(initialFill.shadowColor, "rgba(0,0,0,0)");
  assert.equal(initialFill.shadowBlur, 0);
  assert.equal(initialFill.shadowOffsetX, 0);
  assert.equal(initialFill.shadowOffsetY, 0);
  assert.equal(initialFill.filter, "none");
  assert.equal(initialFill.imageSmoothingEnabled, false);
  let fill = monoFixture.instances[0].context.fillCalls.at(-1);
  assert.equal(fill.textBaseline, "alphabetic");
  assert.equal(fill.textAlign, "left");
  assert.equal(fill.direction, "ltr");
  assert.equal(fill.fillStyle, "#000000");
  assert.equal(fill.globalAlpha, 1);
  assert.deepEqual(fill.transforms, [[1, 0, 0, 1, 0, 0]]);
  monoEngine.rasterize(makeGlyphTestRequest());
  assert.equal(monoFixture.instances.length, 1, "rasterization must reuse the sole scratch canvas");

  const prefixFixture = makeFakeGlyphCanvas({
    metrics(text) {
      const widths = { ABCD: 40, A: 5, AB: 50, ABC: 15 };
      return text in widths ? { width: widths[text], actualBoundingBoxRight: widths[text] + 1 } : {};
    },
  });
  const prefixEngine = createGlyphEngine({ OffscreenCanvas: prefixFixture.Canvas });
  const prefixed = prefixEngine.rasterize(makeGlyphTestRequest({ text: "ABCD", clusterStarts: [0, 1, 2, 3] }));
  assert.equal(prefixed.status, 0);
  assert.deepEqual(prefixed.clusterPrefixes, [0, 5, 40, 40, 40]);
  assert.deepEqual(prefixFixture.instances[0].context.measurements, ["", "ABCD", "A", "AB", "ABC"]);
  const proxyFixture = makeFakeGlyphCanvas();
  const proxyEngine = createGlyphEngine({ OffscreenCanvas: proxyFixture.Canvas });
  const proxyClusters = proxyEngine.rasterize(makeGlyphTestRequest({ text: "😀A", clusterStarts: [0, 4] }));
  assert.equal(proxyClusters.status, 0);
  assert.deepEqual(proxyClusters.clusterPrefixes, [0, 20, 30]);
  assert.deepEqual(proxyFixture.instances[0].context.measurements, ["", "😀A", "😀"]);
  const badPrefixFixture = makeFakeGlyphCanvas({
    metrics(text) { return text === "A" ? { width: NaN } : {}; },
  });
  const badPrefixEngine = createGlyphEngine({ OffscreenCanvas: badPrefixFixture.Canvas });
  assert.equal(badPrefixEngine.rasterize(makeGlyphTestRequest({ text: "AB", clusterStarts: [0, 1] })).status, 4);

  const colorFixture = makeFakeGlyphCanvas({
    paint({ fill, setPixel }) {
      setPixel(fill.x, fill.y, [200, 100, 50, 128]);
      setPixel(fill.x + 1, fill.y, [255, 255, 255, 0]);
      setPixel(fill.x + 2, fill.y, [1, 2, 3, 255]);
    },
  });
  const colorEngine = createGlyphEngine({ OffscreenCanvas: colorFixture.Canvas });
  const color = colorEngine.rasterize(makeGlyphTestRequest({ colorMode: 1 }));
  assert.equal(color.status, 0);
  assert.equal(color.color, true);
  assert.equal(color.width, 3);
  assert.deepEqual([...color.pixels], [100, 50, 25, 128, 0, 0, 0, 0, 1, 2, 3, 255]);
  assert.ok(colorFixture.instances[0].context.fillCalls.at(-1).font.includes("Apple Color Emoji"));

  const noInkFixture = makeFakeGlyphCanvas({
    noInk: true,
    metrics(text) {
      if (text === "") return {};
      return {
        actualBoundingBoxAscent: 1,
        actualBoundingBoxDescent: 2,
        fontBoundingBoxAscent: 0,
        fontBoundingBoxDescent: 0,
      };
    },
  });
  const noInkEngine = createGlyphEngine({ OffscreenCanvas: noInkFixture.Canvas });
  const noInk = noInkEngine.rasterize(makeGlyphTestRequest({ style: { sizePx: 20 } }));
  assert.equal(noInk.status, 2);
  assert.equal(noInk.width, 0);
  assert.equal(noInk.height, 0);
  assert.equal(noInk.pixels.byteLength, 0);
  assert.equal(noInk.ascent, 16);
  assert.equal(noInk.descent, 4);
  assert.deepEqual(noInk.clusterPrefixes, [0, 10]);

  const retryFixture = makeFakeGlyphCanvas({
    paint({ fill, drawIndex, setPixel }) {
      if (drawIndex % 2 === 1) setPixel(0, 0, [1, 2, 3, 255]);
      else setPixel(fill.x, fill.y, [1, 2, 3, 255]);
    },
  });
  const retryEngine = createGlyphEngine({ OffscreenCanvas: retryFixture.Canvas });
  assert.equal(retryEngine.rasterize(makeGlyphTestRequest()).status, 0);
  assert.equal(retryFixture.instances[0].context.fillCalls.length, 2);
  assert.equal(retryEngine.getState().redraws, 1);
  const retriedFill = retryFixture.instances[0].context.fillCalls[1];
  assert.equal(retriedFill.globalCompositeOperation, "source-over");
  assert.equal(retriedFill.shadowColor, "rgba(0,0,0,0)");
  assert.equal(retriedFill.shadowBlur, 0);
  assert.equal(retriedFill.shadowOffsetX, 0);
  assert.equal(retriedFill.shadowOffsetY, 0);
  assert.equal(retriedFill.filter, "none");
  assert.equal(retriedFill.imageSmoothingEnabled, false);
  retryEngine.rasterize(makeGlyphTestRequest());
  assert.equal(retryFixture.instances.length, 1);
  assert.equal(retryEngine.getState().redraws, 2);

  const clippedFixture = makeFakeGlyphCanvas({
    paint({ setPixel }) { setPixel(0, 0, [1, 2, 3, 255]); },
  });
  const clippedEngine = createGlyphEngine({ OffscreenCanvas: clippedFixture.Canvas });
  assert.equal(clippedEngine.rasterize(makeGlyphTestRequest()).status, 0);
  assert.equal(clippedFixture.instances[0].context.fillCalls.length, 2, "boundary growth retries exactly once");

  const largeFixture = makeFakeGlyphCanvas({
    metrics(text) { return text === "" ? {} : { width: 1020, actualBoundingBoxRight: 1020 }; },
  });
  const largeEngine = createGlyphEngine({ OffscreenCanvas: largeFixture.Canvas });
  assert.equal(largeEngine.rasterize(makeGlyphTestRequest()).status, 3);
  assert.equal(largeFixture.instances[0].context.fillCalls.length, 0);
  const retryLargeFixture = makeFakeGlyphCanvas({
    metrics(text) { return text === "" ? {} : { width: 990, actualBoundingBoxRight: 990 }; },
    paint({ setPixel }) { setPixel(0, 0, [1, 2, 3, 255]); },
  });
  const retryLargeEngine = createGlyphEngine({ OffscreenCanvas: retryLargeFixture.Canvas });
  assert.equal(retryLargeEngine.rasterize(makeGlyphTestRequest()).status, 3);
  assert.equal(retryLargeFixture.instances[0].context.fillCalls.length, 1);

  const badMetricsFixture = makeFakeGlyphCanvas({
    metrics(text) {
      if (text === "A") return { width: NaN };
      if (text === "B") return { width: -1 };
      if (text === "C") return { width: (1 << 20) + 1 };
      if (text === "D") return { actualBoundingBoxLeft: Infinity };
      return {};
    },
  });
  const badMetricsEngine = createGlyphEngine({ OffscreenCanvas: badMetricsFixture.Canvas });
  for (const text of ["A", "B", "C", "D"]) {
    assert.equal(badMetricsEngine.rasterize(makeGlyphTestRequest({ text })).status, 4);
  }
  for (const options of [{ measureThrow: true }, { fillThrow: true }, { imageThrow: true }]) {
    const fixture = makeFakeGlyphCanvas(options);
    const engine = createGlyphEngine({ OffscreenCanvas: fixture.Canvas });
    assert.equal(engine.rasterize(makeGlyphTestRequest()).status, 4);
  }

  const invalidEngine = createGlyphEngine({ OffscreenCanvas: makeFakeGlyphCanvas().Canvas });
  const invalidRequests = [
    null,
    makeGlyphTestRequest({ text: "" }),
    makeGlyphTestRequest({ style: { fontStack: null } }),
    makeGlyphTestRequest({ style: { sizePx: 0 } }),
    makeGlyphTestRequest({ style: { weight: -1 } }),
    makeGlyphTestRequest({ colorMode: 2 }),
    makeGlyphTestRequest({ clusterStarts: [] }),
    makeGlyphTestRequest({ text: "AB", clusterStarts: [1, 0] }),
    makeGlyphTestRequest({ text: "é", clusterStarts: [0, 1] }),
  ];
  for (const request of invalidRequests) assert.equal(invalidEngine.rasterize(request).status, 4);

  const font = colorEngine.rasterize(makeGlyphTestRequest({
    colorMode: 1,
    style: {
      fontStack: ["inherit", "A\"B\\C\u0001\u0000", "", "serif", "BlinkMacSystemFont", 42],
      weight: 0,
      italic: true,
      lang: "zh-Hant",
    },
  }));
  assert.equal(font.status, 0);
  fill = colorFixture.instances[0].context.fillCalls.at(-1);
  assert.ok(fill.font.startsWith("italic 400 16px "));
  assert.ok(fill.font.includes('"inherit"'));
  assert.ok(fill.font.includes('A\\"B\\\\C\\1 \ufffd'));
  assert.ok(fill.font.includes(", serif, BlinkMacSystemFont,"));
  assert.ok(fill.font.includes("PingFang TC"));
  assert.equal(fill.lang, "zh-Hant");
  assert.equal(monoEngine.rasterize(makeGlyphTestRequest({
    style: {
      fontStack: ["SERIF", "serif", "blinkmacsystemfont", "BlinkMacSystemFont", "inherit", "initial", "unset", "revert", "revert-layer", "default"],
    },
  })).status, 0);
  fill = monoFixture.instances[0].context.fillCalls.at(-1);
  assert.equal(fill.font, '400 16px serif, BlinkMacSystemFont, "inherit", "initial", "unset", "revert", "revert-layer", "default", sans-serif');
  const clampedFont = colorEngine.rasterize(makeGlyphTestRequest({ style: { weight: 2000 } }));
  assert.equal(clampedFont.status, 0);
  assert.ok(colorFixture.instances[0].context.fillCalls.at(-1).font.startsWith("1000 16px "));
  const tinyFont = colorEngine.rasterize(makeGlyphTestRequest({ style: { sizePx: 1e-25 } }));
  assert.equal(tinyFont.status, 0);
  const tinySize = colorFixture.instances[0].context.fillCalls.at(-1).font.split(" ")[1];
  assert.equal(tinySize.includes("e"), false);
  assert.notEqual(tinySize, "0px");
  assert.ok(tinySize.endsWith("1px"));

  for (const [lang, family] of [
    ["zh-Hans", "PingFang SC"],
    ["zh-Hant", "PingFang TC"],
    ["zh-HK", "PingFang HK"],
    ["ja", "Hiragino Kaku Gothic ProN"],
    ["ko", "Apple SD Gothic Neo"],
  ]) {
    assert.equal(monoEngine.rasterize(makeGlyphTestRequest({ style: { lang } })).status, 0);
    fill = monoFixture.instances[0].context.fillCalls.at(-1);
    assert.ok(fill.font.includes(family));
    assert.equal(fill.lang, lang);
  }
  assert.equal(monoEngine.rasterize(makeGlyphTestRequest({ rightToLeft: true, style: { fontStack: [], lang: "en-US" } })).status, 0);
  fill = monoFixture.instances[0].context.fillCalls.at(-1);
  assert.equal(fill.direction, "rtl");
  assert.ok(fill.font.endsWith("sans-serif"));
  const noLangFixture = makeFakeGlyphCanvas({ langSupported: false });
  const noLangEngine = createGlyphEngine({ OffscreenCanvas: noLangFixture.Canvas });
  assert.equal(noLangEngine.getState().langSupported, false);
  assert.equal(noLangEngine.rasterize(makeGlyphTestRequest({ style: { lang: "zh-HK" } })).status, 0);
  assert.ok(noLangFixture.instances[0].context.fillCalls.at(-1).font.includes("PingFang HK"));
  assert.equal("lang" in noLangFixture.instances[0].context, false);

  const disposeFixture = makeFakeGlyphCanvas();
  const disposeEngine = createGlyphEngine({ OffscreenCanvas: disposeFixture.Canvas });
  const disposedCanvas = disposeFixture.instances[0];
  disposeEngine.dispose();
  assert.equal(disposedCanvas.width, 0);
  assert.equal(disposedCanvas.height, 0);
  assert.equal(disposeEngine.capability(), "closed");
  assert.equal(disposeEngine.getState().canvasWidth, 0);
  assert.equal(disposeEngine.rasterize(makeGlyphTestRequest()).status, 4);
  disposeEngine.dispose();
  const partialDisposeFixture = makeFakeGlyphCanvas({ zeroWidthThrow: true });
  const partialDisposeEngine = createGlyphEngine({ OffscreenCanvas: partialDisposeFixture.Canvas });
  partialDisposeEngine.dispose();
  assert.equal(partialDisposeFixture.instances[0].height, 0);

  const runtimeFixture = makeFakeGlyphCanvas();
  const runtime = createWorkerRuntime({ post() {}, globalObj: {}, OffscreenCanvas: runtimeFixture.Canvas });
  assert.equal(runtime.host.webGlyphCapability(), "ready");
  assert.equal(runtime.host.webGlyphRasterize(makeGlyphTestRequest()).status, 0);
  runtime.localStop();
  assert.equal(runtime.getState().glyph.capability, "closed");
  assert.equal(runtime.getState().glyph.canvasWidth, 0);
  assert.equal(runtime.host.webGlyphCapability(), "closed");
  assert.equal(runtime.host.webGlyphRasterize(makeGlyphTestRequest()).status, 4);
  runtime.localStop();
  monoEngine.dispose();
  colorEngine.dispose();
  prefixEngine.dispose();
  proxyEngine.dispose();
  badPrefixEngine.dispose();
  noInkEngine.dispose();
  retryEngine.dispose();
  clippedEngine.dispose();
  largeEngine.dispose();
  retryLargeEngine.dispose();
  badMetricsEngine.dispose();
  invalidEngine.dispose();
  noLangEngine.dispose();
}

async function testDisplayProtocolHostAndWorker(hostMod, workerMod) {
  const { createHostController, encodeDisplay } = hostMod;
  const { createWorkerRuntime } = workerMod;

  // 1. Shared Go<->JS golden byte vector (mirrored in internal/platform/web/protocol_test.go).
  assert.deepEqual(
    Array.from(new Uint8Array(encodeDisplay(true, 1, 1440, 900))),
    [16, 1, 1, 0, 0, 0, 180, 68, 0, 0, 97, 68],
  );
  // Gamut clamping, NaN/Inf/negative -> 0, and > MAX_LOGICAL clamp to 16384.
  const normDV = new DataView(encodeDisplay(false, 99, Number.NaN, -10));
  assert.equal(normDV.getUint8(0), 16);
  assert.equal(normDV.getUint8(1), 0);
  assert.equal(normDV.getUint8(2), 0);
  assert.equal(normDV.getUint8(3), 0);
  assert.equal(normDV.getFloat32(4, true), 0);
  assert.equal(normDV.getFloat32(8, true), 0);
  const clampDV = new DataView(encodeDisplay(true, 2, 99999, 20000));
  assert.equal(clampDV.getUint8(2), 2);
  assert.equal(clampDV.getFloat32(4, true), 16384);
  assert.equal(clampDV.getFloat32(8, true), 16384);

  // 2. Host controller: initState.displayPacket, 3 display media queries (rec2020 > p3 > srgb),
  //    12B byte dedup, watchDPR resample, visibilitychange(visible) resample, pageshow(persisted)
  //    resample, and AbortController cleanup on detachInputs().
  const winTarget = makeFakeTarget();
  const docTarget = makeFakeTarget();
  const posted = [];
  const mqlMap = new Map();
  const getMql = (q) => {
    if (!mqlMap.has(q)) {
      const t = makeFakeTarget();
      t.matches = false;
      mqlMap.set(q, t);
    }
    return mqlMap.get(q);
  };
  getMql("(color-gamut: p3)").matches = true;
  getMql("(color-gamut: rec2020)").matches = false;
  getMql("(dynamic-range: high)").matches = true;

  const screenState = { width: 1440, height: 900 };
  const win = {
    innerWidth: 800,
    innerHeight: 600,
    devicePixelRatio: 2,
    screen: screenState,
    navigator: { languages: ["en-US"] },
    Intl: { DateTimeFormat: class { resolvedOptions() { return { locale: "en-US" }; } }, getCanonicalLocales: (t) => [t] },
    matchMedia: getMql,
    addEventListener: winTarget.addEventListener.bind(winTarget),
  };
  const body = makeFakeElement("body");
  const doc = {
    body,
    title: "",
    activeElement: null,
    visibilityState: "visible",
    hasFocus: () => true,
    addEventListener: docTarget.addEventListener.bind(docTarget),
    createElement: (tag) => makeFakeElement(tag),
  };
  let workerRef = null;
  const ctrl = createHostController({
    win,
    doc,
    container: body,
    createResizeObserver: null,
    createWorker: () => {
      workerRef = {
        onmessage: null,
        onerror: null,
        postMessage(data) { posted.push(data); },
        terminate() {},
      };
      return workerRef;
    },
  });
  ctrl.start();

  // Initial state carries exact 12B displayPacket.
  assert.ok(posted[0].state.displayPacket instanceof Uint8Array);
  assert.deepEqual(
    Array.from(posted[0].state.displayPacket),
    [16, 1, 1, 0, 0, 0, 180, 68, 0, 0, 97, 68],
  );
  const displayMsgs = () => posted
    .filter((m) => m instanceof ArrayBuffer && m.byteLength === 12 && new Uint8Array(m)[0] === 16)
    .map((m) => new DataView(m));

  // Unchanged media query event is deduplicated (0 sent).
  getMql("(color-gamut: p3)").emit("change", {});
  assert.equal(displayMsgs().length, 0);

  // Switching rec2020=true takes precedence over p3=true.
  getMql("(color-gamut: rec2020)").matches = true;
  getMql("(color-gamut: rec2020)").emit("change", {});
  assert.equal(displayMsgs().length, 1);
  assert.equal(displayMsgs()[0].getUint8(2), 2); // Rec2020
  assert.equal(displayMsgs()[0].getUint8(1), 1); // HDR

  // Duplicate change after rec2020=true sends nothing.
  getMql("(dynamic-range: high)").emit("change", {});
  assert.equal(displayMsgs().length, 1);

  // watchDPR change resamples screen dimensions and emits MsgDisplay.
  win.devicePixelRatio = 1;
  screenState.width = 1920;
  screenState.height = 1080;
  getMql("(resolution: 2dppx)").emit("change", {});
  assert.equal(displayMsgs().length, 2);
  assert.equal(displayMsgs()[1].getFloat32(4, true), 1920);
  assert.equal(displayMsgs()[1].getFloat32(8, true), 1080);

  // visibilitychange(visible) resamples display properties.
  doc.visibilityState = "hidden";
  docTarget.emit("visibilitychange", {});
  getMql("(dynamic-range: high)").matches = false;
  getMql("(color-gamut: rec2020)").matches = false;
  getMql("(color-gamut: p3)").matches = false;
  doc.visibilityState = "visible";
  docTarget.emit("visibilitychange", {});
  assert.equal(displayMsgs().length, 3);
  assert.equal(displayMsgs()[2].getUint8(1), 0); // SDR
  assert.equal(displayMsgs()[2].getUint8(2), 0); // SRGB

  // pageshow(persisted=true) resamples display properties when changed (and dedups when unchanged).
  const countBeforePageshow = displayMsgs().length;
  winTarget.emit("pageshow", { persisted: true });
  assert.equal(displayMsgs().length, countBeforePageshow);
  screenState.width = 2560;
  screenState.height = 1440;
  winTarget.emit("pageshow", { persisted: true });
  assert.equal(displayMsgs().length, countBeforePageshow + 1);
  assert.equal(displayMsgs()[countBeforePageshow].getFloat32(4, true), 2560);

  // Finalize/detachInputs aborts displayMediaQueries listeners cleanly.
  const countBeforeStop = displayMsgs().length;
  ctrl.finalize(0, "");
  getMql("(dynamic-range: high)").matches = true;
  getMql("(dynamic-range: high)").emit("change", {});
  assert.equal(displayMsgs().length, countBeforeStop);

  // 3. Worker runtime: isValidDisplayPacket validation, pendingDisplay overwrite slot
  //    (zero edgeQueue quota), batch validation, drainInbox delivery, and clearInbox cleanup.
  const delivered = [];
  const rt = createWorkerRuntime({ postMessage() {} });
  const valid1 = new Uint8Array(encodeDisplay(true, 1, 1440, 900));
  const valid2 = new Uint8Array(encodeDisplay(false, 2, 3840, 2160));
  rt.enqueueMessage(valid1.buffer.slice(0));
  assert.equal(rt.getState().hasPendingDisplay, true);
  assert.equal(rt.getState().edgeQueueBytes, 0); // does not consume edgeQueue quota

  // Invalid 12B MsgDisplay packets must be rejected without overwriting valid pendingDisplay.
  const badFlags = valid1.slice(); badFlags[1] = 0x02;
  const badGamut = valid1.slice(); badGamut[2] = 3;
  const badRes = valid1.slice(); badRes[3] = 1;
  const badW = valid1.slice(); new DataView(badW.buffer).setFloat32(4, -1, true);
  const badH = valid1.slice(); new DataView(badH.buffer).setFloat32(8, Number.NaN, true);
  const badMax = valid1.slice(); new DataView(badMax.buffer).setFloat32(4, 20000, true);
  const trunc = valid1.slice(0, 11);
  for (const bad of [badFlags, badGamut, badRes, badW, badH, badMax, trunc]) {
    rt.enqueueMessage(bad.buffer.slice(0));
  }
  assert.equal(rt.getState().hasPendingDisplay, true);
  assert.equal(rt.getState().edgeQueueBytes, 0);

  // Overwrite pendingDisplay with newer valid packet.
  rt.enqueueMessage(valid2.buffer.slice(0));
  rt.host.attach((u8) => delivered.push(Array.from(u8)), () => {});
  await flushMicrotasks();
  assert.equal(rt.getState().hasPendingDisplay, false);
  assert.equal(delivered.length, 1);
  assert.deepEqual(delivered[0], Array.from(valid2));

  // Combined control batch containing MsgDisplay (exercises validateOneMessageSize case MSG_DISPLAY).
  const batch = new Uint8Array(2 + 12);
  batch[0] = 5; batch[1] = 1; // MsgFocus(true)
  batch.set(valid1, 2);
  rt.enqueueMessage(batch.buffer);
  // Truncated MsgDisplay inside batch rejected cleanly.
  const badBatch = new Uint8Array(2 + 6);
  badBatch[0] = 5; badBatch[1] = 1;
  badBatch[2] = 16;
  rt.enqueueMessage(badBatch.buffer);
  await flushMicrotasks();
  assert.equal(delivered.length, 2);
  assert.deepEqual(delivered[1], Array.from(batch));

  // clearInbox via localStop clears pendingDisplay.
  const rtStop = createWorkerRuntime({ postMessage() {} });
  rtStop.enqueueMessage(valid1.buffer.slice(0));
  assert.equal(rtStop.getState().hasPendingDisplay, true);
  rtStop.localStop();
  assert.equal(rtStop.getState().hasPendingDisplay, false);
}

async function testOpenURLProtocolAndRelay(hostMod, workerMod) {
  const { createHostController, validateHostOpenURL } = hostMod;
  const { createWorkerRuntime } = workerMod;

  // 1. Host URL allowlist deep validation (validateHostOpenURL).
  const okCases = [
    ["http://127.0.0.1:8080/target", "http:"],
    ["https://example.com/a?b=1#c", "https:"],
    ["https://user:pass@example.com:8080/auth", "https:"],
    ["HTTPS://[::1]:8443/v6", "https:"],
    ["http://[2001:db8::1]/index", "http:"],
    ["mailto:user@example.com?subject=hi", "mailto:"],
    ["tel:+1-555-0100", "tel:"],
    ["https://example.com/" + "a".repeat(8192 - "https://example.com/".length), "https:"],
  ];
  for (const [raw, wantProto] of okCases) {
    const parsed = validateHostOpenURL(raw);
    assert.ok(parsed, `expected valid URL: ${raw}`);
    assert.equal(parsed.protocol, wantProto);
  }
  const badCases = [
    "",
    null,
    123,
    " https://example.com",
    "https://example.com/\x00bad",
    "https://example.com/\u0085bad",
    "https://example.com/\uD800lone",
    "https://example.com/" + "a".repeat(8192),
    "not a url",
    "file:///etc/passwd",
    "javascript:alert(1)",
    "data:text/html,<h1>x</h1>",
    "blob:https://example.com/id",
    "about:blank",
    "vbscript:msgbox(1)",
    "filesystem:https://example.com/temporary/a",
    "slack://open",
    "https:example.com",
    "https:///path-only",
    "https://evil.com\\@good.com/",
    "https://example.com:0/path",
    "https://example.com:080/path",
    "https://example.com:/path",
    "https://example.com:65536/path",
    "https://example.com:8a/path",
    "https://example.com:80:90/path",
    "https://:8080/path",
    "https://./path",
    "https://../path",
    "https://exa%25mple.com/",
    "https://exa%C2%85mple.com/",
    "https://exa%01mple.com/",
    "https://example.com/%zz",
    "https://example.com/%2",
    "https://[::1]:0/path",
    "https://[::1]:/path",
    "https://[::1]bad/path",
    "https://[fe80::1%25en0]/path",
    "mailto:",
    "mailto://user@example.com",
    "mailto:/user@example.com",
    "mailto:?subject=hi",
    "tel:",
    "tel://+15550100",
    "tel:/123",
  ];
  for (const raw of badCases) {
    assert.equal(validateHostOpenURL(raw), null, `expected rejected URL: ${String(raw)}`);
  }

  // 2. Worker runtime: openURL / cancelOpenURL / setOpenURLHandler / openURLResult / localStop / finishTerminal.
  {
    const posted = [];
    const received = [];
    const rt = createWorkerRuntime({ post(msg) { posted.push(msg); } });
    assert.equal(rt.getState().hasOpenURLHandler, false);

    // Inbound openURLResult without handler is safely dropped.
    rt.enqueueStructuredMessage({ type: "openURLResult", reqID: 1, errCode: 0 });
    rt.host.setOpenURLHandler(null);
    assert.equal(rt.getState().hasOpenURLHandler, false);
    rt.host.setOpenURLHandler((msg) => received.push(msg));
    assert.equal(rt.getState().hasOpenURLHandler, true);

    // Invalid reqID, epoch, or url rejected cleanly.
    assert.equal(rt.host.openURL(0, "https://example.com", 0), false);
    assert.equal(rt.host.openURL(-1, "https://example.com", 0), false);
    assert.equal(rt.host.openURL(Number.MAX_SAFE_INTEGER + 1, "https://example.com", 0), false);
    assert.equal(rt.host.openURL(1, "https://example.com", -1), false);
    assert.equal(rt.host.openURL(1, "https://example.com", 0x100000000), false);
    assert.equal(rt.host.openURL(1, "https://example.com"), false);
    assert.equal(rt.host.openURL(1, "", 0), false);
    assert.equal(rt.host.openURL(1, "https://example.com/\uD800", 0), false);
    assert.equal(rt.host.openURL(1, "https://example.com/" + "x".repeat(8192), 0), false);
    rt.host.cancelOpenURL(0);
    assert.equal(posted.length, 0);

    // Valid openURL (with epoch) and cancelOpenURL forwarded.
    assert.equal(rt.host.openURL(7, "https://example.com/ok", 2), true);
    rt.host.cancelOpenURL(7);
    assert.deepEqual(posted, [
      { type: "openURL", reqID: 7, url: "https://example.com/ok", epoch: 2 },
      { type: "cancelOpenURL", reqID: 7 },
    ]);

    // Inbound openURLResult validation and dispatch.
    rt.enqueueStructuredMessage({ type: "openURLResult", reqID: 0, errCode: 0 });
    rt.enqueueStructuredMessage({ type: "openURLResult", reqID: 7, errCode: -1 });
    rt.enqueueStructuredMessage({ type: "openURLResult", reqID: 7, errCode: 0 });
    assert.deepEqual(received, [{ type: "openURLResult", reqID: 7, errCode: 0 }]);

    // localStop clears openURLHandler immediately and blocks subsequent dispatches.
    rt.localStop();
    assert.equal(rt.getState().hasOpenURLHandler, false);
    assert.equal(rt.host.openURL(8, "https://example.com/after-stop", 0), false);
    rt.host.cancelOpenURL(8);
    rt.host.setOpenURLHandler(() => {});
    assert.equal(rt.getState().hasOpenURLHandler, false);

    // finishTerminal also clears openURLHandler even when called directly.
    const rtTerm = createWorkerRuntime({ post() {} });
    rtTerm.host.setOpenURLHandler(() => {});
    assert.equal(rtTerm.getState().hasOpenURLHandler, true);
    rtTerm.finishTerminal(0, "");
    assert.equal(rtTerm.getState().hasOpenURLHandler, false);
  }

  // Helper to construct a host controller harness with configurable userActivation and win.open.
  const makeOpenURLHarness = (opts = {}) => {
    const winTarget = makeFakeTarget();
    const docTarget = makeFakeTarget();
    const createdElements = [];
    const posted = [];
    const openedCalls = [];
    const worker = {
      onmessage: null,
      onerror: null,
      postMessage(msg) { posted.push(msg); },
      terminate() {},
    };
    const canvas = makeFakeElement("canvas");
    canvas._rect = { left: 0, top: 0, width: 640, height: 480 };
    canvas.focus = () => {
      canvas.focused = true;
      doc.activeElement = canvas;
    };
    const body = makeFakeElement("body");
    if (opts.noParentAppend) {
      body.appendChild = undefined;
    } else if (opts.throwOnRelayAppend) {
      const origAppend = body.appendChild.bind(body);
      body.appendChild = (child) => {
        if (child && child.className === "ambi-openurl-relay") {
          throw new Error("append failed");
        }
        return origAppend(child);
      };
    }
    const doc = {
      visibilityState: "visible",
      activeElement: canvas,
      body,
      documentElement: body,
      title: "",
      hasFocus: () => true,
      createElement: opts.noCreateElement
        ? undefined
        : (tag) => {
            const el = makeFakeElement(tag);
            el.clicked = 0;
            el.click = () => {
              el.clicked += 1;
              if (opts.onElClick) opts.onElClick(el);
              el.emit("click", {});
            };
            if (tag === "input") {
              el.oncancel = null;
            }
            createdElements.push(el);
            return el;
          },
      addEventListener: docTarget.addEventListener.bind(docTarget),
      emit: docTarget.emit.bind(docTarget),
    };
    const nav = opts.noUserActivation
      ? {}
      : { userActivation: { isActive: Boolean(opts.userActive) } };
    const win = {
      devicePixelRatio: 1,
      innerWidth: 640,
      innerHeight: 480,
      navigator: nav,
      open: opts.noWinOpen
        ? undefined
        : (u, target, features) => {
            openedCalls.push({ url: u, target, features });
            if (opts.throwOnOpen) throw new Error("open failed");
            // Return null to mirror WHATWG noopener/noreferrer contract.
            return null;
          },
      addEventListener: winTarget.addEventListener.bind(winTarget),
      emit: winTarget.emit.bind(winTarget),
      matchMedia: () => ({ matches: false, addEventListener() {} }),
    };
    const ctrl = createHostController({
      win,
      doc,
      canvas,
      container: body,
      createWorker: () => worker,
      createResizeObserver: () => ({ observe() {}, disconnect() {} }),
    });
    ctrl.start();
    worker.onmessage({ data: { type: "setVisible", visible: true } });
    return {
      ctrl, win, doc, canvas, body, worker, winTarget, docTarget, createdElements, posted, openedCalls,
      openURLResults(reqID) {
        return posted.filter((m) => m && m.type === "openURLResult" && (reqID === undefined || m.reqID === reqID));
      },
    };
  };

  // 3. Direct path: missing userActivation API and isActive===true; null return from window.open is OK;
  //    mailto/tel use temporary <a target="_blank" rel="noopener noreferrer">; exceptions map to UNAVAILABLE;
  //    invalid URLs map to INVALID without calling window.open; duplicate reqID ignored idempotently.
  {
    const hNoAPI = makeOpenURLHarness({ noUserActivation: true });
    hNoAPI.worker.onmessage({ data: { type: "openURL", reqID: 1, url: "https://example.com/no-api", epoch: 0 } });
    assert.deepEqual(hNoAPI.openedCalls, [
      { url: "https://example.com/no-api", target: "_blank", features: "noopener,noreferrer" },
    ]);
    assert.deepEqual(hNoAPI.openURLResults(1), [{ type: "openURLResult", reqID: 1, errCode: 0 }]);
    assert.equal(hNoAPI.ctrl.getState().openURLRelayActive, false);
    // Duplicate reqID and invalid reqID/epoch ignored without calling win.open or replying twice.
    hNoAPI.worker.onmessage({ data: { type: "openURL", reqID: 1, url: "https://example.com/dup", epoch: 0 } });
    hNoAPI.worker.onmessage({ data: { type: "openURL", reqID: 0, url: "https://example.com", epoch: 0 } });
    hNoAPI.worker.onmessage({ data: { type: "openURL", reqID: 2, url: "https://example.com", epoch: -1 } });
    hNoAPI.worker.onmessage({ data: { type: "openURL", reqID: 2, url: "javascript:alert(1)", epoch: 0 } });
    assert.equal(hNoAPI.openedCalls.length, 1);
    assert.deepEqual(hNoAPI.openURLResults(1), [{ type: "openURLResult", reqID: 1, errCode: 0 }]);
    assert.deepEqual(hNoAPI.openURLResults(2), [{ type: "openURLResult", reqID: 2, errCode: 3 }]);
    hNoAPI.ctrl.finalize(0, "");
  }
  {
    const hActive = makeOpenURLHarness({ userActive: true });
    hActive.worker.onmessage({ data: { type: "openURL", reqID: 10, url: "http://127.0.0.1:8080/ok", epoch: 0 } });
    assert.deepEqual(hActive.openURLResults(10), [{ type: "openURLResult", reqID: 10, errCode: 0 }]);

    hActive.worker.onmessage({ data: { type: "openURL", reqID: 11, url: "mailto:user@example.com?subject=hi", epoch: 0 } });
    hActive.worker.onmessage({ data: { type: "openURL", reqID: 12, url: "tel:+1-555-0100", epoch: 0 } });
    const anchors = hActive.createdElements.filter((e) => e.tagName === "A");
    assert.equal(anchors.length, 2);
    for (const a of anchors) {
      assert.equal(a.target, "_blank");
      assert.equal(a.rel, "noopener noreferrer");
      assert.equal(a.clicked, 1);
      assert.equal(a.removed, true);
    }
    assert.deepEqual(hActive.openURLResults(11), [{ type: "openURLResult", reqID: 11, errCode: 0 }]);
    assert.deepEqual(hActive.openURLResults(12), [{ type: "openURLResult", reqID: 12, errCode: 0 }]);
    hActive.ctrl.finalize(0, "");
  }
  {
    const hThrow = makeOpenURLHarness({ userActive: true, throwOnOpen: true, onElClick(el) { if (el.tagName === "A") throw new Error("anchor click failed"); } });
    hThrow.worker.onmessage({ data: { type: "openURL", reqID: 20, url: "https://example.com/throw", epoch: 0 } });
    hThrow.worker.onmessage({ data: { type: "openURL", reqID: 21, url: "mailto:a@b.com", epoch: 0 } });
    assert.deepEqual(hThrow.openURLResults(20), [{ type: "openURLResult", reqID: 20, errCode: 2 }]);
    assert.deepEqual(hThrow.openURLResults(21), [{ type: "openURLResult", reqID: 21, errCode: 2 }]);
    hThrow.ctrl.finalize(0, "");
  }
  {
    const hMissing = makeOpenURLHarness({ userActive: true, noWinOpen: true, noCreateElement: true });
    hMissing.worker.onmessage({ data: { type: "openURL", reqID: 22, url: "https://example.com/no-open", epoch: 0 } });
    hMissing.worker.onmessage({ data: { type: "openURL", reqID: 23, url: "mailto:a@b.com", epoch: 0 } });
    assert.deepEqual(hMissing.openURLResults(22), [{ type: "openURLResult", reqID: 22, errCode: 2 }]);
    assert.deepEqual(hMissing.openURLResults(23), [{ type: "openURLResult", reqID: 23, errCode: 2 }]);
    hMissing.ctrl.finalize(0, "");
  }
  {
    const hNoDocRelay = makeOpenURLHarness({ userActive: false, noCreateElement: true });
    hNoDocRelay.worker.onmessage({ data: { type: "openURL", reqID: 24, url: "https://example.com/no-doc-relay", epoch: 0 } });
    assert.deepEqual(hNoDocRelay.openURLResults(24), [{ type: "openURLResult", reqID: 24, errCode: 2 }]);
    hNoDocRelay.ctrl.finalize(0, "");

    const hNoParentAppend = makeOpenURLHarness({ userActive: false, noParentAppend: true });
    hNoParentAppend.worker.onmessage({ data: { type: "openURL", reqID: 25, url: "https://example.com/no-parent-append", epoch: 0 } });
    assert.deepEqual(hNoParentAppend.openURLResults(25), [{ type: "openURLResult", reqID: 25, errCode: 2 }]);
    assert.equal(hNoParentAppend.ctrl.getState().openURLRelayActive, false);
    hNoParentAppend.ctrl.finalize(0, "");

    const hAppendThrow = makeOpenURLHarness({ userActive: false, throwOnRelayAppend: true });
    hAppendThrow.worker.onmessage({ data: { type: "openURL", reqID: 26, url: "https://example.com/append-throw", epoch: 0 } });
    assert.deepEqual(hAppendThrow.openURLResults(26), [{ type: "openURLResult", reqID: 26, errCode: 2 }]);
    assert.equal(hAppendThrow.ctrl.getState().openURLRelayActive, false);
    hAppendThrow.ctrl.finalize(0, "");
  }

  // 4. Route B independent openURLRelay (!isActive):
  //    - Real <a href target="_blank" rel="noopener noreferrer">Open link</a> + Cancel button
  //    - Strictly isolated from file pendingDialogs / relayBar (can coexist cleanly)
  //    - Duplicate reqID idempotency, stale recoveryEpoch rejection across BFCache,
  //      Escape (with IME composing guard & coexistence priority), cancelOpenURL (active & queued),
  //      64 cap, FocusArbiter focus restoration & external preservation.
  {
    const h = makeOpenURLHarness({ userActive: false });

    // Mount file relayBar first (no showPicker on fake input), then mount openURLRelay alongside it.
    h.worker.onmessage({ data: { type: "openFileDialog", reqID: 1, multiple: false, acceptSuffixes: [], fsaSuffixes: [], fsaLossless: false } });
    assert.equal(h.ctrl.getState().relayActive, true);

    h.worker.onmessage({ data: { type: "openURL", reqID: 101, url: "https://example.com/relay-1", epoch: 0 } });
    // Duplicate reqID 101 must NOT enqueue a second slot or emit duplicate results.
    h.worker.onmessage({ data: { type: "openURL", reqID: 101, url: "https://example.com/relay-1-dup", epoch: 0 } });
    assert.equal(h.ctrl.getState().relayActive, true);
    assert.equal(h.ctrl.getState().openURLRelayActive, true);
    assert.equal(h.ctrl.getState().openURLRelayQueueLen, 0);

    const relayDiv = h.createdElements.find((e) => e.className === "ambi-openurl-relay");
    assert.ok(relayDiv, "expected independent ambi-openurl-relay element");
    assert.equal(relayDiv.getAttribute("role"), "dialog");
    const linkEl = relayDiv.children.find((c) => c.tagName === "A");
    const cancelBtn = relayDiv.children.find((c) => c.tagName === "BUTTON" && c.textContent === "Cancel");
    assert.ok(linkEl && cancelBtn);
    assert.equal(linkEl.href, "https://example.com/relay-1");
    assert.equal(linkEl.target, "_blank");
    assert.equal(linkEl.rel, "noopener noreferrer");
    assert.equal(linkEl.textContent, "Open link");

    // Focus inside openURLRelay -> Escape dismisses ONLY openURLRelay, leaving file relayBar intact.
    h.doc.activeElement = linkEl;
    h.docTarget.emit("focusin", { target: linkEl });
    // Composing Escape must NOT dismiss openURLRelay.
    h.winTarget.emit("keydown", makePreventableEvent({ key: "Escape", code: "Escape", isComposing: true }));
    assert.equal(h.ctrl.getState().openURLRelayActive, true);
    // Real Escape dismisses openURLRelay, replies ABORTED (1), restores canvas focus, keeps file relayBar.
    const escEv = makePreventableEvent({ key: "Escape", code: "Escape" });
    h.winTarget.emit("keydown", escEv);
    assert.equal(escEv.defaultPrevented, true);
    assert.equal(h.ctrl.getState().openURLRelayActive, false);
    assert.equal(h.ctrl.getState().relayActive, true);
    assert.equal(h.doc.activeElement, h.canvas);
    assert.deepEqual(h.openURLResults(101), [{ type: "openURLResult", reqID: 101, errCode: 1 }]);
    h.winTarget.emit("keyup", makePreventableEvent({ key: "Escape", code: "Escape" }));

    // Next Escape dismisses file relayBar.
    h.winTarget.emit("keydown", makePreventableEvent({ key: "Escape", code: "Escape" }));
    assert.equal(h.ctrl.getState().relayActive, false);
    h.winTarget.emit("keyup", makePreventableEvent({ key: "Escape", code: "Escape" }));

    // Clicking <a> settles OK (0) strictly once, restores focus, and advances queued item.
    h.worker.onmessage({ data: { type: "openURL", reqID: 102, url: "https://example.com/relay-2", epoch: 0 } });
    h.worker.onmessage({ data: { type: "openURL", reqID: 103, url: "https://example.com/relay-3", epoch: 0 } });
    h.worker.onmessage({ data: { type: "openURL", reqID: 104, url: "https://example.com/relay-4", epoch: 0 } });
    assert.equal(h.ctrl.getState().openURLRelayActive, true);
    assert.equal(h.ctrl.getState().openURLRelayQueueLen, 2);

    // cancelOpenURL on queued item (reqID 103) is idempotent and does not touch active 102.
    h.worker.onmessage({ data: { type: "cancelOpenURL", reqID: 0 } }); // invalid ignored
    h.worker.onmessage({ data: { type: "cancelOpenURL", reqID: 103 } });
    h.worker.onmessage({ data: { type: "cancelOpenURL", reqID: 103 } });
    assert.deepEqual(h.openURLResults(103), [{ type: "openURLResult", reqID: 103, errCode: 1 }]);
    assert.equal(h.ctrl.getState().openURLRelayActive, true);
    assert.equal(h.ctrl.getState().openURLRelayQueueLen, 1);

    const relay2 = h.createdElements.filter((e) => e.className === "ambi-openurl-relay").at(-1);
    const link2 = relay2.children.find((c) => c.tagName === "A");
    const cancel2 = relay2.children.find((c) => c.tagName === "BUTTON");
    h.doc.activeElement = link2;
    h.docTarget.emit("focusin", { target: link2 });
    link2.click();
    // Repeated clicks on removed link / cancel must NOT emit duplicate openURLResult.
    link2.click();
    cancel2.click();
    assert.deepEqual(h.openURLResults(102), [{ type: "openURLResult", reqID: 102, errCode: 0 }]);
    assert.equal(relay2.removed, true);
    // Queue pumped reqID 104 automatically.
    assert.equal(h.ctrl.getState().openURLRelayActive, true);
    assert.equal(h.ctrl.getState().openURLRelayQueueLen, 0);

    // Cancel button on reqID 104 settles ABORTED (1) once and reclaims focus when hadFocus dropped to body.
    const relay4 = h.createdElements.filter((e) => e.className === "ambi-openurl-relay").at(-1);
    const cancel4 = relay4.children.find((c) => c.tagName === "BUTTON");
    h.doc.activeElement = cancel4;
    h.docTarget.emit("focusin", { target: cancel4 });
    h.doc.activeElement = h.doc.body;
    h.canvas.focused = false;
    cancel4.click();
    cancel4.click();
    assert.deepEqual(h.openURLResults(104), [{ type: "openURLResult", reqID: 104, errCode: 1 }]);
    assert.equal(h.ctrl.getState().openURLRelayActive, false);
    assert.equal(h.doc.activeElement, h.canvas);

    // External DOM focus preservation: if focus is on an unrelated external input and
    // openURLRelay was never focused (hadFocus=false), cancelOpenURL must NOT steal focus.
    const extInput = makeFakeElement("input");
    h.body.appendChild(extInput);
    h.worker.onmessage({ data: { type: "openURL", reqID: 105, url: "https://example.com/relay-5", epoch: 0 } });
    h.doc.activeElement = extInput;
    h.docTarget.emit("focusin", { target: extInput });
    h.canvas.focused = false;
    h.worker.onmessage({ data: { type: "cancelOpenURL", reqID: 105 } });
    h.worker.onmessage({ data: { type: "cancelOpenURL", reqID: 105 } });
    assert.deepEqual(h.openURLResults(105), [{ type: "openURLResult", reqID: 105, errCode: 1 }]);
    assert.equal(h.doc.activeElement, extInput);
    assert.equal(h.canvas.focused, false);

    // Pending capacity cap (64) rejects 65th with UNAVAILABLE (2).
    for (let i = 0; i < 64; i += 1) {
      h.worker.onmessage({ data: { type: "openURL", reqID: 200 + i, url: `https://example.com/q/${i}`, epoch: 0 } });
    }
    assert.equal(h.ctrl.getState().openURLRelayActive, true);
    assert.equal(h.ctrl.getState().openURLRelayQueueLen, 63);
    h.worker.onmessage({ data: { type: "openURL", reqID: 300, url: "https://example.com/overflow", epoch: 0 } });
    assert.deepEqual(h.openURLResults(300), [{ type: "openURLResult", reqID: 300, errCode: 2 }]);

    // BFCache pagehide(persisted=true) aborts active + all 63 queued items with ABORTED (1),
    // does not steal focus, rejects current-epoch requests while suspended, and pageshow increments
    // recoveryEpoch so stale-epoch requests arriving after resume are silently dropped without
    // mounting a ghost relay bar or advancing lastOpenURLReqID.
    const relayBeforeSuspend = h.createdElements.filter((e) => e.className === "ambi-openurl-relay").at(-1);
    const linkBeforeSuspend = relayBeforeSuspend.children.find((c) => c.tagName === "A");
    h.doc.activeElement = linkBeforeSuspend;
    h.docTarget.emit("focusin", { target: linkBeforeSuspend });
    h.winTarget.emit("pagehide", { persisted: true });
    assert.equal(h.ctrl.getState().openURLRelayActive, false);
    assert.equal(h.ctrl.getState().openURLRelayQueueLen, 0);
    for (let i = 0; i < 64; i += 1) {
      assert.deepEqual(h.openURLResults(200 + i), [{ type: "openURLResult", reqID: 200 + i, errCode: 1 }]);
    }
    h.worker.onmessage({ data: { type: "openURL", reqID: 301, url: "https://example.com/during-suspend", epoch: 0 } });
    assert.deepEqual(h.openURLResults(301), [{ type: "openURLResult", reqID: 301, errCode: 1 }]);
    assert.equal(h.ctrl.getState().openURLRelayActive, false);

    // Resume via pageshow(persisted=true) advances recoveryEpoch to 1.
    h.winTarget.emit("pageshow", { persisted: true });
    assert.equal(h.ctrl.getState().recoveryEpoch, 1);
    // Late stale-epoch (epoch=0) request with higher reqID=999 must be dropped silently
    // (no ghost relay bar, no openURLResult, and must not advance lastOpenURLReqID).
    h.worker.onmessage({ data: { type: "openURL", reqID: 999, url: "https://example.com/stale-epoch", epoch: 0 } });
    assert.equal(h.ctrl.getState().openURLRelayActive, false);
    assert.deepEqual(h.openURLResults(999), []);
    // Fresh epoch=1 request with reqID=302 still mounts normally.
    h.worker.onmessage({ data: { type: "openURL", reqID: 302, url: "https://example.com/after-resume", epoch: 1 } });
    assert.equal(h.ctrl.getState().openURLRelayActive, true);

    // finalize() unmounts relay synchronously with zero extra openURLResult.
    const beforeFinalize = h.openURLResults().length;
    h.ctrl.finalize(0, "");
    assert.equal(h.ctrl.getState().openURLRelayActive, false);
    assert.equal(h.openURLResults().length, beforeFinalize);
  }

  // 5. mountFatal() and hard pagehide(persisted=false) unmount openURLRelay synchronously with zero replies.
  {
    const hFatal = makeOpenURLHarness({ userActive: false });
    hFatal.worker.onmessage({ data: { type: "openURL", reqID: 401, url: "https://example.com/fatal", epoch: 0 } });
    assert.equal(hFatal.ctrl.getState().openURLRelayActive, true);
    const beforeFatal = hFatal.openURLResults().length;
    hFatal.worker.onmessage({ data: { type: "showFatal", title: "Err", message: "boom" } });
    assert.equal(hFatal.ctrl.getState().openURLRelayActive, false);
    assert.equal(hFatal.openURLResults().length, beforeFatal);
    hFatal.ctrl.finalize(0, "");

    const hUnload = makeOpenURLHarness({ userActive: false });
    hUnload.worker.onmessage({ data: { type: "openURL", reqID: 402, url: "https://example.com/unload", epoch: 0 } });
    assert.equal(hUnload.ctrl.getState().openURLRelayActive, true);
    const beforeUnload = hUnload.openURLResults().length;
    hUnload.winTarget.emit("pagehide", { persisted: false });
    assert.equal(hUnload.ctrl.getState().openURLRelayActive, false);
    assert.equal(hUnload.openURLResults().length, beforeUnload);
    hUnload.ctrl.finalize(0, "");
  }
}

async function main() {
  testVerifyNoStaticImportsSelfCheck();
  verifyNoStaticImports("host.mjs", hostSource);
  verifyNoStaticImports("worker.mjs", workerSource);
  await testDataURLImport();
  await testAssertHitRejectsDeadInnerBranch();

  let session = null;
  let postIns = null;
  if (!useExternalV8Cov) {
    session = new inspector.Session();
    session.connect();
    postIns = (method, params) => new Promise((resolve, reject) => {
      session.post(method, params, (err, res) => (err ? reject(err) : resolve(res)));
    });
    await postIns("Profiler.enable");
    await postIns("Profiler.startPreciseCoverage", { callCount: true, detailed: true });
  }

  const hostMod = await import(hostURL);
  const workerMod = await import(workerURL);
  testKeyboardSharedVectors(hostMod);
  await testHostModule(hostMod);
  await testResizeObserverDevicePixelContentBox(hostMod);
  await testTextBridgeDualPaths(hostMod);
  await testWorkerModule(workerMod);
  testWorkerGlyph(workerMod);
  await testPrefsLocalePasteClipboard2A2a(hostMod, workerMod);
  await testFilesAndVisibility2A2b(hostMod, workerMod);
  await testAriaLayerAndFocusArbiter4A1(hostMod, workerMod);
  await testTextBridgeAriaIsolation4A2(hostMod);
  await testHostRelationProjection(hostMod);
  await testWebCacheAndParallelBoot5B2(hostMod, workerMod);
  await testAgentBridge4B1(hostMod, workerMod);
  await testHostWebView3C1(hostMod, workerMod);
  await testHostFocusResetR3(hostMod, workerMod);
  await testDisplayProtocolHostAndWorker(hostMod, workerMod);
  await testOpenURLProtocolAndRelay(hostMod, workerMod);

  if (useExternalV8Cov) {
    testRealTimerSubprocess();
    console.log("ALL JS RUNTIME ASSERTIONS PASSED (EXTERNAL V8 COVERAGE MODE)");
    return;
  }

  const { result } = await postIns("Profiler.takePreciseCoverage");
  await postIns("Profiler.stopPreciseCoverage");
  session.disconnect();

  const hostCov = result.find((s) => s.url === hostURL);
  const workerCov = result.find((s) => s.url === workerURL);
  assert.ok(hostCov, "missing precise coverage entry for host.mjs");
  assert.ok(workerCov, "missing precise coverage entry for worker.mjs");

  const checks = [
    // Retained 1B-1 checks (18 segments).
    ["host:normalizeGeometry_null", hostCov, hostSource, "return null;", "export function normalizeGeometry(rawW, rawH, dpr) {"],
    ["host:sampleInitGeometry_fallback", hostCov, hostSource, "if (fromWin !== null) return fromWin;", "function sampleInitGeometry() {", "return fromWin;"],
    ["host:handleResize_ignore_null", hostCov, hostSource, "if (next === null || sameGeom(lastGeom, next)) return;", "function handleResize() {", "return;"],
    ["host:watchDPR_rebind", hostCov, hostSource, "handleResize();", "function watchDPR(signal) {"],
    ["host:mountFatal", hostCov, hostSource, 'root.setAttribute("role", "alert");', "function mountFatal(title, message) {"],
    ["host:finalize", hostCov, hostSource, "w.terminate();", "function finalize(code, errorMsg) {"],
    ["worker:stickyUnload_valid", workerCov, workerSource, "stickyUnload = u8;", "function enqueueMessage(buf) {"],
    ["worker:bad_resize_rejected", workerCov, workerSource, "return u8.byteLength - pos >= 21 && isValidResizePacket(u8.subarray(pos, pos + 21)) ? 21 : 0;", "function validateOneMessageSize(u8, pos) {", "0;"],
    ["worker:bad_appearance_no_overwrite", workerCov, workerSource, "pendingAppearance = u8;", "function enqueueMessage(buf) {"],
    ["worker:stickyUnload_priority", workerCov, workerSource, "next = stickyUnload;", "function drainInbox() {"],
    ["worker:localStop", workerCov, workerSource, "hostDisposed = true;", "function localStop() {"],
    ["worker:go_resume_gate", workerCov, workerSource, "if (terminalSent || go.exited) return;", "function wrapGoInstance(goInst) {", "return;"],
    ["worker:go_resume_catch", workerCov, workerSource, "finishTerminal(1, errMessage(err));", "function wrapGoInstance(goInst) {"],
    ["worker:showFatal_early_return", workerCov, workerSource, "if (terminalSent) return;", "showFatal(title, message) {", "return;"],
    ["worker:showFatal_post", workerCov, workerSource, 'type: "showFatal",', "showFatal(title, message) {"],
    ["worker:finishTerminal_executors", workerCov, workerSource, "safeCall(() => execs[i].dispose());", "function finishTerminal(code, errMsg) {"],
    ["worker:finishTerminal_timeouts", workerCov, workerSource, "safeCall(() => clearTimeoutImpl(handles[i]));", "function finishTerminal(code, errMsg) {"],
    ["worker:finishTerminal_resolveExit", workerCov, workerSource, "safeCall(() => go._resolveExitPromise?.());", "function finishTerminal(code, errMsg) {"],

    // New 1B-2 checks.
    ["host:applySyncPolicy_stale_return", hostCov, hostSource, "if (typeof gen !== \"number\" || !Number.isSafeInteger(gen) || gen <= appliedPolicyGen) {\n      return;\n    }", "function applySyncPolicy(bits, gen) {", "return;"],
    ["host:shortcutLetter_dvorak_empty", hostCov, hostSource, "} else if (!ev.shiftKey && !altMod && !altGraph) {\n        return \"\";", "export function shortcutLetter(ev, isMac) {", 'return "";'],
    ["host:shouldPrevent_composing", hostCov, hostSource, "if (!ev || isComposingKey(ev) || bridgeComposing) return false;", "export function shouldPreventKeyDefault(ev, syncPolicyBits, isMac, bridgeActive = false, bridgeComposing = false, allowNativePaste = false) {", "return false;"],
    ["host:shouldPrevent_keyCapture", hostCov, hostSource, "if ((syncPolicyBits & SYNC_POLICY_KEY_CAPTURE) !== 0) return true;", "export function shouldPreventKeyDefault(ev, syncPolicyBits, isMac, bridgeActive = false, bridgeComposing = false, allowNativePaste = false) {", "return true;"],
    ["host:pointer_fallback_catch", hostCov, hostSource, "} catch {\n        fallbackActivePointers.add(id);", "function handlePointerDown(ev) {", "fallbackActivePointers.add(id);"],
    ["host:pointer_fallback_clean_move", hostCov, hostSource, "fallbackActivePointers.delete(id);\n      emitLeave = isOutsideCanvas(msg.x, msg.y, rect);", "function handlePointerMove(ev) {"],
    ["host:pointer_lost_capture_leave", hostCov, hostSource, "sendControl(encodePointer(buildPointerMessage(ev, PTR_LEAVE, rect, override)));", "function handleLostPointerCapture(ev) {"],
    ["host:pointer_lost_capture_resize", hostCov, hostSource, "handleResize();", "function handleLostPointerCapture(ev) {"],
    ["host:pointer_pen_eraser_buttons", hostCov, hostSource, "buttons |= 1;", "function buildPointerMessage(ev, phase, rect, override = null) {"],
    ["host:pointer_mouse_zero_pressure", hostCov, hostSource, "const isMouse = pType === PTR_MOUSE;", "function buildPointerMessage(ev, phase, rect, override = null) {"],
    ["host:canHandleKeyboard_hidden", hostCov, hostSource, 'if (doc && doc.visibilityState !== "visible") return false;', "function canHandleKeyboard(ev) {", "return false;"],
    ["host:canHandleKeyboard_unfocused", hostCov, hostSource, 'if (doc && typeof doc.hasFocus === "function" && !doc.hasFocus()) return false;', "function canHandleKeyboard(ev) {", "return false;"],
    ["host:canHandleKeyboard_external", hostCov, hostSource, "if (ev && !(focusArbiter ? focusArbiter.isKeyboardTarget(ev.target) : isCanvasKeyboardTarget(ev.target, canvas, win, doc, (el) => Boolean(textBridge?.isOwnNode(el))))) {\n      return false;\n    }", "function canHandleKeyboard(ev) {", "return false;"],
    ["host:wheel_page_split_axes", hostCov, hostSource, "unitX = Math.max(1, (lastGeom ? lastGeom.width : rect.width) || 400);", "function handleWheel(ev) {", "unitX = Math.max(1,"],
    ["host:wheel_heal_ctrl_keys", hostCov, hostSource, "physicalCtrlKeys.clear();", "function handleWheel(ev) {"],
    ["host:aux_mouse_prevent", hostCov, hostSource, "if (typeof ev.preventDefault === \"function\") ev.preventDefault();", "function handleAuxMouseDefault(ev) {"],
    ["host:wheel_pinch_dedup", hostCov, hostSource, "if (safariGestureActive || (safariGestureEndedAt > 0 && sinceEnd >= 0 && sinceEnd <= SAFARI_GESTURE_DEDUP_MS)) {\n        return;\n      }", "function handleWheel(ev) {", "return;"],
    ["host:wheel_pinch_send", hostCov, hostSource, "pinch: true,", "function handleWheel(ev) {"],
    ["host:wheel_ctrl_physical_scroll", hostCov, hostSource, "pinch: false,", "function handleWheel(ev) {"],
    ["host:safari_gesture_begin", hostCov, hostSource, "safariGestureActive = true;", "function handleGestureStart(ev) {"],
    ["host:safari_gesture_orphan", hostCov, hostSource, "if (!safariGestureActive || typeof ev.scale !== \"number\" || !Number.isFinite(ev.scale) || ev.scale <= 0) {\n      return;\n    }", "function handleGestureChange(ev) {", "return;"],
    ["host:safari_gesture_end", hostCov, hostSource, "safariGestureActive = false;", "function handleGestureEnd(ev) {"],
    ["host:encodeKey_drop_over64", hostCov, hostSource, "if (codeBytes.byteLength > MAX_KEY_BYTES || keyBytes.byteLength > MAX_KEY_BYTES) {\n    return null;\n  }", "function encodeKey(ev, down, isMac, bridgeMeta = null) {", "return null;"],
    ["host:bfcache_pageshow_focus", hostCov, hostSource, "txn.observePageshow();", "function bindWindowInputs(signal) {"],
    ["host:focus_arbiter_focusin", hostCov, hostSource, "const targetEl = ev?.target !== undefined ? ev.target : (doc ? doc.activeElement : null);", "function bindInputs() {", "doc.activeElement"],
    ["host:focus_arbiter_focusout_related", hostCov, hostSource, "const target = ev && ev.relatedTarget != null ? ev.relatedTarget : (doc ? doc.activeElement : null);", "function bindInputs() {", "ev.relatedTarget"],
    ["host:isPlainPrintableKey_emoji_guard", hostCov, hostSource, "if (cp === undefined || k.length !== (cp > 0xffff ? 2 : 1)) return false;", "export function isPlainPrintableKey(ev, isMac) {", "return false;"],
    ["host:truncateUTF8Bytes_loop", hostCov, hostSource, "if (used + bytes > maxBytes) break;", "export function truncateUTF8Bytes(raw, maxBytes) {", "break;"],
    ["host:editcontext_textupdate_preedit", hostCov, hostSource, "sendControl(encodeTextPreedit(activeGen, selEnd, raw, eventTimestampMs(ev)));", "function activateEditContext(snap, allowAutoFocus = true) {"],
    ["host:editcontext_textupdate_empty_return", hostCov, hostSource, "if (raw.length === 0) return;", "function activateEditContext(snap, allowAutoFocus = true) {", "return;"],
    ["host:editcontext_textupdate_commit", hostCov, hostSource, "const origin = consumePendingKey();", "function activateEditContext(snap, allowAutoFocus = true) {"],
    ["host:editcontext_compend_cancel", hostCov, hostSource, "sendControl(encodeTextPreedit(activeGen, 0, \"\", eventTimestampMs(ev)));", "function activateEditContext(snap, allowAutoFocus = true) {"],
    ["host:destroyEditContext_clear", hostCov, hostSource, "clearEditContextValue(ec);", "function teardownDetachedHost(host, hostTag, ec) {"],
    ["host:destroyEditContext_unbind", hostCov, hostSource, "host.editContext = null;", "function teardownDetachedHost(host, hostTag, ec) {"],
    ["host:handleKeyDown_bridgeTarget_check", hostCov, hostSource, "const bridgeTarget = textBridge?.isActive() ? textBridge.preferredFocusNode(canvas) : null;", "function handleKeyDown(ev) {"],
    ["host:focusin_redirect_textarea", hostCov, hostSource, "if (ev?.target === canvas) {\n            focusArbiter?.runFocusTxn(\"focusin\", (txn) => {\n              txn.observeDOM(targetEl);\n            });\n            return;\n          }", "function bindInputs() {", "txn.observeDOM(targetEl);"],
    ["host:handleKeyDown_clear_suppressed", hostCov, hostSource, "textBridge?.consumeSuppressedCode(code);", "function handleKeyDown(ev) {"],
    ["host:handleKeyDown_clear_pending", hostCov, hostSource, '} else if (!ISOLATED_MODIFIER_KEYS.has(typeof ev?.key === "string" ? ev.key : "")) {\n      clearPendingKey();\n    }', "function handleKeyDown(ev) {", "clearPendingKey();"],
    ["host:textarea_beforeinput_block", hostCov, hostSource, "if (typeof ev.preventDefault === \"function\") ev.preventDefault();", "function activateTextarea(snap, allowAutoFocus = true) {"],
    ["host:textarea_compupdate_preedit", hostCov, hostSource, "sendControl(encodeTextPreedit(activeGen, null, raw, eventTimestampMs(ev)));", "function activateTextarea(snap, allowAutoFocus = true) {"],
    ["host:textarea_compend_cancel", hostCov, hostSource, "sendControl(encodeTextPreedit(activeGen, 0, \"\", eventTimestampMs(ev)));", "function activateTextarea(snap, allowAutoFocus = true) {"],
    ["host:textarea_input_composing_preedit", hostCov, hostSource, "sendControl(encodeTextPreedit(activeGen, selEnd, raw, eventTimestampMs(ev)));", "function activateTextarea(snap, allowAutoFocus = true) {"],
    ["host:textarea_input_commit", hostCov, hostSource, "const origin = consumePendingKey();", "function activateTextarea(snap, allowAutoFocus = true) {"],
    ["host:textarea_mousedown_no_steal", hostCov, hostSource, "if (typeof ev?.preventDefault === \"function\") ev.preventDefault();", "function handleCanvasMouseDown(ev) {"],
    ["host:composing_suppressed_keyup", hostCov, hostSource, "if (textBridge?.consumeSuppressedCode(code)) {\n      return;\n    }", "function handleKeyUp(ev) {", "return;"],
    ["worker:readSafeU64_reject_unsafe", workerCov, workerSource, "if (hi > MAX_SAFE_JS_INT_HI) return -1;", "function readSafeU64(dv, offset) {", "return -1;"],
    ["worker:preedit_coalesce_overflow", workerCov, workerSource, "if (nextBytes > EDGE_QUEUE_MAX_BYTES) {\n      return false;\n    }", "function tryCoalesceTextPreedit(tail, u8) {", "return false;"],
    ["worker:preedit_coalesce_ok", workerCov, workerSource, 'edgeQueue[edgeQueue.length - 1] = { kind: "ctrl", u8 };', "function tryCoalesceTextPreedit(tail, u8) {"],
    ["worker:setTextInput_post", workerCov, workerSource, 'type: "setTextInput",', "setTextInput(snap) {"],
    ["worker:coalesce_resize", workerCov, workerSource, "tail.set(u8);\n      return true;", "function tryCoalesceTail(u8) {"],
    ["worker:coalesce_move_keep_ts", workerCov, workerSource, "if (earliestTs > 0) {\n      tdv.setFloat64(44, earliestTs, true);", "function tryCoalescePointerMove(tail, u8) {"],
    ["worker:coalesce_pinch_cancel", workerCov, workerSource, "edgeQueue.pop();\n      edgeQueueBytes -= 32;", "function tryCoalescePhaselessPinch(tail, u8) {"],
    ["worker:coalesce_pinch_combine", workerCov, workerSource, "tdv.setFloat32(20, combined, true);", "function tryCoalescePhaselessPinch(tail, u8) {"],
    ["worker:overflow_drop_continuous", workerCov, workerSource, "if (isDroppableContinuous(u8)) return;", "function enqueueMessage(buf) {", "return;"],
    ["worker:overflow_fail_closed", workerCov, workerSource, 'finishTerminal(1, "input queue overflow");', "function enqueueMessage(buf) {"],
    ["worker:bad_pointer_drop", workerCov, workerSource, "return u8.byteLength - pos >= 52 && isValidPointerPacket(u8.subarray(pos, pos + 52)) ? 52 : 0;", "function validateOneMessageSize(u8, pos) {", "0;"],
    ["worker:bad_scroll_drop", workerCov, workerSource, "return u8.byteLength - pos >= 32 && isValidScrollPacket(u8.subarray(pos, pos + 32)) ? 32 : 0;", "function validateOneMessageSize(u8, pos) {", "0;"],
    ["worker:bad_key_utf8_drop", workerCov, workerSource, "} catch {\n    return 0;", "function isValidKeyPacket(u8, pos) {", "return 0;"],
    ["worker:bad_batch_rejected", workerCov, workerSource, "if (!isValidControlBatch(u8)) return;", "function enqueueMessage(buf) {", "return;"],
    ["worker:bad_lifecycle_mixed", workerCov, workerSource, "return !(hasLifecycle && count > 1);", "function isValidControlBatch(u8) {"],
    ["worker:unknown_op_drop", workerCov, workerSource, "default:\n      return 0;", "function validateOneMessageSize(u8, pos) {", "return 0;"],
    ["worker:setSyncPolicy_post", workerCov, workerSource, 'type: "setSyncPolicy",', "setSyncPolicy(bits, gen) {"],

    // New 2A-2a checks (D3612 precise coverage).
    ["host:shouldPrevent_mod_shift_v", hostCov, hostSource, "if (mod && ev.shiftKey && !hasAltGraph(ev) && letter === \"v\") {\n    return true;\n  }", "export function shouldPreventKeyDefault(ev, syncPolicyBits, isMac, bridgeActive = false, bridgeComposing = false, allowNativePaste = false) {", "return true;"],
    ["host:shouldPrevent_native_paste", hostCov, hostSource, "if (allowNativePaste && isNativePasteKey(ev, isMac)) {\n    return false;\n  }", "export function shouldPreventKeyDefault(ev, syncPolicyBits, isMac, bridgeActive = false, bridgeComposing = false, allowNativePaste = false) {", "return false;"],
    ["host:keydown_native_paste_suppress", hostCov, hostSource, "suppressedPasteCodes.add(code);", "function handleKeyDown(ev) {"],
    ["host:keydown_clear_stale_paste_code", hostCov, hostSource, "suppressedPasteCodes.delete(code);", "function handleKeyDown(ev) {"],
    ["host:keyup_consume_paste_code", hostCov, hostSource, "if (code !== \"\" && suppressedPasteCodes.delete(code)) {\n      return;\n    }", "function handleKeyUp(ev) {", "return;"],
    ["host:paste_sync_non_image", hostCov, hostSource, "async: false,", "function handlePaste(ev) {"],
    ["host:paste_async_queue_full", hostCov, hostSource, "if (pasteQueue.length + (pasteReading ? 1 : 0) >= MAX_PASTE_QUEUE) {\n      return;\n    }", "function handlePaste(ev) {", "return;"],
    ["host:paste_oversized_file_skip", hostCov, hostSource, "if (typeof item.file.size === \"number\" && item.file.size > MAX_CLIP_IMAGE_BYTES) {\n        return null;\n      }", "async function readBoundedPasteImage(item) {", "return null;"],
    ["host:paste_file_error_catch", hostCov, hostSource, "// Ignore file read errors without wedging pasteQueue.\n      return null;", "async function readBoundedPasteImage(item) {", "return null;"],
    ["host:paste_epoch_abort_pre", hostCov, hostSource, "const item = pasteQueue.shift();\n        if (!isPasteItemValid(item)) continue;", "async function pumpPasteQueue() {", "continue;"],
    ["host:paste_epoch_abort_post", hostCov, hostSource, "const img = await readBoundedPasteImage(item);\n        if (!isPasteItemValid(item)) continue;", "async function pumpPasteQueue() {", "continue;"],
    ["host:clip_ops_cap_reject", hostCov, hostSource, "replyReadResult(op.id, CLIP_ERR_DATA_TOO_LARGE);", "function enqueueClipOp(op) {"],
    ["host:clip_write_cap_reject", hostCov, hostSource, "replyWriteResult(op.id, false, 0, CLIP_ERR_DATA_TOO_LARGE);", "function enqueueClipOp(op) {"],
    ["host:clip_write_toctou_abort", hostCov, hostSource, "if (op.fgEpoch !== foregroundEpoch || !isForegroundFocused()) {\n      replyOnce(false, 0, CLIP_ERR_UNAVAILABLE);\n      return;\n    }", "async function execClipWrite(op, replyOnce) {"],
    ["host:clip_run_one_catch", hostCov, hostSource, "replyWriteOnce(false, 0, CLIP_ERR_UNAVAILABLE);", "async function runOneClipOp(op) {"],
    ["host:clip_read_empty_clipboard", hostCov, hostSource, "if (err && (err.name === \"DataError\" || err.name === \"NotFoundError\")) {\n        replyOnce(CLIP_ERR_NONE);\n        return;\n      }", "async function execClipRead(op, replyOnce) {"],
    ["host:clip_read_not_allowed_no_fallback", hostCov, hostSource, "// Never fall back to readText() after NotAllowedError to avoid double prompts.\n      replyOnce(CLIP_ERR_UNAVAILABLE);\n      return;", "async function execClipRead(op, replyOnce) {"],
    ["host:clip_read_utf8_cap", hostCov, hostSource, "if (typeof text !== \"string\" || textEncoder.encode(text).byteLength > MAX_CLIP_DATA_BYTES) {\n      return { errCode: CLIP_ERR_DATA_TOO_LARGE };\n    }", "async function readTextBlobBounded(blob) {", "return { errCode: CLIP_ERR_DATA_TOO_LARGE };"],
    ["host:locale_weekinfo_fallback", hostCov, hostSource, "const info = typeof loc.getWeekInfo === \"function\" ? loc.getWeekInfo() : loc.weekInfo;", "function sampleFirstWeekday(intlObj, tag) {"],
    ["host:locale_grouping_en_in", hostCov, hostSource, "while (full.length > 1 && full[full.length - 1] === last && full[full.length - 2] === last) {", "function deriveGroupingFromParts(parts) {"],
    ["host:locale_invalid_grouping_fallback", hostCov, hostSource, "const kind = validNum ? rawKind : 0;", "export function encodeLocale(sample) {", "0"],
    ["host:locale_trim_4096", hostCov, hostSource, "if (total + 2 + lb.byteLength > MAX_LOCALE_PAYLOAD_BYTES) break;", "export function encodeLocale(sample) {", "break;"],
    ["worker:prefs_merge_appearance", workerCov, workerSource, "pendingPrefs[1] = (pendingPrefs[1] & ~0x03) | (u8[1] ? 1 : 0) | (u8[2] ? 2 : 0);", "function enqueueMessage(buf) {"],
    ["worker:paste_waits_clip_handler", workerCov, workerSource, "if (edgeQueue[0].kind === \"paste\" && clipboardHandler === null) {\n          break;\n        }", "function drainInbox() {", "break;"],
    ["worker:fairness_k4_yield", workerCov, workerSource, "clipResultBurst = otherReady ? clipResultBurst + 1 : 0;", "function drainInbox() {"],
    ["worker:clip_result_overload_placeholder", workerCov, workerSource, "enqueueClipResultPlaceholder(true, data.reqID, (validErr && validHasText) ? CLIP_ERR_DATA_TOO_LARGE : CLIP_ERR_UNAVAILABLE);", "function enqueueStructuredMessage(data) {"],

    // New M1.6c-1b checks (D3612 precise coverage).
    ["host:paste_empty_plain_has_text", hostCov, hostSource, "async: false,\n        hasText,", "function handlePaste(ev) {"],
    ["host:paste_queue_empty_plain_has_text", hostCov, hostSource, "hasText: Boolean(item.hasText),", "async function pumpPasteQueue() {"],
    ["host:clip_read_empty_plain_has_text", hostCov, hostSource, "text = res.text;\n        hasText = true;", "async function execClipRead(op, replyOnce) {"],
    ["worker:estimate_paste_empty_has_text", workerCov, workerSource, "if (total === 0 && msg.hasText === true) {\n    return CLIP_PLACEHOLDER_BYTES;\n  }", "function estimatePasteBytes(msg) {", "return CLIP_PLACEHOLDER_BYTES;"],
    ["worker:paste_invalid_has_text_drop", workerCov, workerSource, "if (data.hasText !== undefined && typeof data.hasText !== \"boolean\") {\n        return;\n      }", "function enqueueStructuredMessage(data) {", "return;"],
    ["worker:clip_read_invalid_has_text_placeholder", workerCov, workerSource, "enqueueClipResultPlaceholder(true, data.reqID, (validErr && validHasText) ? CLIP_ERR_DATA_TOO_LARGE : CLIP_ERR_UNAVAILABLE);", "function enqueueStructuredMessage(data) {", "CLIP_ERR_UNAVAILABLE"],
    ["worker:transfer_independent_copy", workerCov, workerSource, "if (!isValidStandaloneUint8(view, wasmMemory)) {\n    out = view.slice();\n  }", "function toIndependentUint8(raw, wasmMemory, transferSet) {"],
    ["worker:writeClipboard_post", workerCov, workerSource, 'type: "writeClipboard",', "writeClipboard(writeGen, payload) {"],
    ["worker:clearClipboard_post", workerCov, workerSource, 'type: "clearClipboard",', "clearClipboard(writeGen) {"],
    ["worker:readClipboard_post", workerCov, workerSource, 'type: "readClipboard",', "readClipboard(reqID, wantMask) {"],

    // New 2A-2b checks (D3612 precise coverage).
    ["host:normalizeFSASuffix_invalid", hostCov, hostSource, "if (s.length < MIN_FSA_SUFFIX_LEN || s.length > MAX_FSA_SUFFIX_LEN || s.endsWith(\".\")) {\n    return null;\n  }", "export function normalizeFSASuffix(raw) {", "return null;"],
    ["host:sanitizeSaveFileName_fallback", hostCov, hostSource, 'if (name === "" || name === "." || name === "..") {\n    name = "download";\n  }\n  if (firstSuffix', "export function sanitizeSaveFileName(raw, allowedSuffixes = []) {", 'name = "download";'],
    ["host:sanitizeSaveFileName_retruncate", hostCov, hostSource, "name = trimTrailingSpaceAndDot(truncateUTF8Bytes(name, MAX_FILE_NAME_BYTES - suffixLen));", "export function sanitizeSaveFileName(raw, allowedSuffixes = []) {"],
    ["host:relayBar_escape_compose_guard", hostCov, hostSource, "const composingEscape = isComposingKey(ev) || Boolean(textBridge?.isComposing());", "function handleKeyDown(ev) {"],
    ["host:relay_escape_repeat_suppress", hostCov, hostSource, "if (ev?.repeat) {\n          if (typeof ev.preventDefault === \"function\") ev.preventDefault();\n          return;\n        }", "function handleKeyDown(ev) {", "return;"],
    ["host:relay_escape_stale_clear", hostCov, hostSource, "suppressedRelayEscapeCodes.delete(escKey);", "function handleKeyDown(ev) {"],
    ["host:relayBar_escape_dismiss", hostCov, hostSource, "dismissRelayBar(FILE_ERR_USER_CANCEL);", "function handleKeyDown(ev) {"],
    ["host:relayBar_keyup_suppress", hostCov, hostSource, "if (escKey !== \"\" && suppressedRelayEscapeCodes.delete(escKey)) {\n      return;\n    }", "function handleKeyUp(ev) {", "return;"],
    ["host:input_no_oncancel_failclosed", hostCov, hostSource, 'if (!("oncancel" in input)) {\n      pendingDialogs.delete(rec.reqID);\n      replyFileDialog(rec.reqID, "open", FILE_ERR_UNAVAILABLE);\n      return;\n    }', "function openInputElement(rec, fromUserGesture) {"],
    ["host:input_no_showPicker_relay", hostCov, hostSource, "removeElementSafe(input);\n      if (!rec.retried) {\n        rec.retried = true;\n        mountRelayBar(rec, \"Choose file...\", () => openInputElement(rec, true));", "function openInputElement(rec, fromUserGesture) {", 'mountRelayBar(rec, "Choose file...", () => openInputElement(rec, true));'],
    ["host:input_showPicker_catch_relay", hostCov, hostSource, "cleanupInputChooser(rec);\n      physicalChooserOpen = false;", "function openInputElement(rec, fromUserGesture) {"],
    ["host:fsa_open_not_allowed_relay", hostCov, hostSource, 'mountRelayBar(rec, "Choose file...", () => { openViaFSA(rec); });', "async function openViaFSA(rec) {"],
    ["host:openViaFSA_getFile_canceled", hostCov, hostSource, "const files = await Promise.all(handles.map((h) => h.getFile()));\n      if (rec.cancelMode === \"all\" || isFileHostStopped()) {\n        finishNativeDialog(rec, FILE_ERR_ABORTED);\n        return;\n      }", "async function openViaFSA(rec) {", "finishNativeDialog(rec, FILE_ERR_ABORTED);"],
    ["host:fsa_save_omit_types", hostCov, hostSource, "if (types) pickerOpts.types = types;", "async function saveViaFSA(rec, suggestedName) {", "pickerOpts.types = types;"],
    ["host:fsa_error_quota_exceeded", hostCov, hostSource, 'return err && err.name === "QuotaExceededError" ? FILE_ERR_DATA_TOO_LARGE : FILE_ERR_IO;', "function fsaErrorCode(err) {", "FILE_ERR_DATA_TOO_LARGE"],
    ["host:fsa_error_io_fallback", hostCov, hostSource, 'return err && err.name === "QuotaExceededError" ? FILE_ERR_DATA_TOO_LARGE : FILE_ERR_IO;', "function fsaErrorCode(err) {", "FILE_ERR_IO"],
    ["host:pageUnloading_blocks_write_open", hostCov, hostSource, "Promise.resolve(writable.abort?.()).catch(() => {});", "function handleFileWriteOpen(msg) {", "writable.abort?.()"],
    ["host:fallback_createObjectURL_catch", hostCov, hostSource, "} catch {\n      abortWriterRecord(rec);\n      return FILE_ERR_IO;\n    }", "function commitFallbackDownload(rec) {", "return FILE_ERR_IO;"],
    ["host:fallback_active_click_catch", hostCov, hostSource, "cleanupDownloadRecord(entry.id, false);\n        return FILE_ERR_IO;", "function commitFallbackDownload(rec) {", "return FILE_ERR_IO;"],
    ["host:downloadBar_click_abort_siblings", hostCov, hostSource, "ctrl.abort();", "function commitFallbackDownload(rec) {"],
    ["host:cancelFileDialog_relay", hostCov, hostSource, "if (rec.phase === \"relay\") {\n      dismissRelayBar(FILE_ERR_ABORTED, !relayOnly);\n      return;\n    }", "function handleCancelFileDialog(reqID, relayOnly) {"],
    ["host:cancelFileDialog_relayOnly_ignore", hostCov, hostSource, "if (relayOnly) {\n      if (rec.cancelMode === \"none\") rec.cancelMode = \"relay\";\n      return;\n    }", "function handleCancelFileDialog(reqID, relayOnly) {", "return;"],
    ["host:fallback_quota_exceeded", hostCov, hostSource, 'replyFileStatus("fileWriteChunkResult", msg.opID, FILE_ERR_DATA_TOO_LARGE);', "function handleFileWriteChunk(msg) {"],
    ["host:download_slots_cap", hostCov, hostSource, "if (downloadRecords.size >= MAX_PENDING_DOWNLOAD_SLOTS) {\n      abortWriterRecord(rec);\n      return FILE_ERR_UNAVAILABLE;\n    }", "function commitFallbackDownload(rec) {", "return FILE_ERR_UNAVAILABLE;"],
    ["host:download_active_click", hostCov, hostSource, "a.click();", "function commitFallbackDownload(rec) {"],
    ["host:download_inactive_bar", hostCov, hostSource, "link.textContent = `Download ${fileName}`;", "function commitFallbackDownload(rec) {"],
    ["host:pagehide_persisted_keep_url", hostCov, hostSource, "if (relayBar) {\n              dismissRelayBar(FILE_ERR_ABORTED, false);\n            }", "function bindWindowInputs(signal) {", "dismissRelayBar(FILE_ERR_ABORTED, false);"],
    ["host:pagehide_unload_sync_release", hostCov, hostSource, "releaseAllFileResourcesSync();", "function bindWindowInputs(signal) {"],
    ["worker:workerFiles_sample_before_stop", workerCov, workerSource, "workerFilesBeforeStop = workerFiles.size;", "function localStop() {"],
    ["worker:stickyUnload_single_abortAll", workerCov, workerSource, 'fileHandler({ type: "fileAbortAll" });', "function drainInbox() {"],
    ["worker:workerFiles_cap_reject", workerCov, workerSource, "errCode: FILE_ERR_DATA_TOO_LARGE,", "function handleInboundFileDialogResult(data) {"],
    ["worker:fileReadChunk_eof", workerCov, workerSource, 'queueMicrotask(() => emit({ type: "fileReadResult", opID, errCode: FILE_ERR_NONE, data: new Uint8Array(0) }));', "function dispatchFileReadAsync(opID, workerFileID, offset, maxBytes) {"],
    ["worker:fileReadChunk_closed", workerCov, workerSource, 'queueMicrotask(() => emit({ type: "fileReadResult", opID, errCode: FILE_ERR_CLOSED }));', "function dispatchFileReadAsync(opID, workerFileID, offset, maxBytes) {"],
    ["worker:fileWriteChunk_independent_copy", workerCov, workerSource, "const bytes = toIndependentUint8(rawBytes, wasmMemory, transferSet);", "fileWriteChunk(opID, reqID, rawBytes) {"],

    // New 4A-1 checks (D3612 precise coverage).
    ["host:sentinel_insert_before", hostCov, hostSource, "insertBeforeCompat(parent, el, c);", "function ensureSentinel() {"],
    ["host:sentinel_apply_visible_show", hostCov, hostSource, "sentinelEl.tabIndex = show ? 0 : -1;", "function applyVisible(visible) {\n    if (!ariaActive) {"],
    ["host:sentinel_enter_suppress_keyup", hostCov, hostSource, "if (code !== \"\") recordSuppressedSentinelCode(code);", "function ensureSentinel() {"],
    ["host:focus_arbiter_external_guard", hostCov, hostSource, "if (domEvidence.kind === \"EXTERNAL\" || prevClaim.state === \"EXTERNAL\") {\n    return prevClaim;\n  }", "function reduceProgrammaticFocus(prevClaim, ctx) {", "return prevClaim;"],
    ["host:focus_arbiter_sync_after_move", hostCov, hostSource, "publishFocusCommit(txn, plan);", "function runFocusTxn(_reason, mutate, opts = {}) {"],
    ["host:aria_full_reset_clear", hostCov, hostSource, "if (msg.fullReset) {\n        clearLayerContent(false);\n      } else {", "function applyPatch(msg) {", "clearLayerContent(false);"],
    ["host:aria_moved_parents_geom", hostCov, hostSource, "movedParents.add(u.id);", "function applyPatch(msg) {"],
    ["host:aria_awaiting_reset_reject", hostCov, hostSource, "if (awaitingAXReset && !msg.fullReset) return;", "function applyPatch(msg) {", "return;"],
    ["host:aria_modal_inert_lock", hostCov, hostSource, "inertElements.add(childEl);", "function applyModalInert(containerEl, inertBypass) {"],
    ["host:aria_range_order_set", hostCov, hostSource, 'el.step = "any";', "function syncElementAttrs(el, u, prevAttrs) {"],
    ["host:aria_role_none_strip", hostCov, hostSource, 'removeAttrCompat(el, "tabindex");\n      for (const k of Object.keys(prevAttrs)) {', "function syncElementAttrs(el, u, prevAttrs) {"],
    ["host:aria_direct_text_update", hostCov, hostSource, "insertBeforeCompat(el, doc.createTextNode(wantText), el.firstChild ?? null);", "function syncDirectTextNode(el, wantText, doc) {"],
    ["host:aria_direct_text_clear", hostCov, hostSource, "if (wantText === \"\") {\n      for (let i = 0; i < textNodes.length; i += 1) {\n        removeChildNodeSafe(el, textNodes[i]);\n      }", "function syncDirectTextNode(el, wantText, doc) {", "removeChildNodeSafe(el, textNodes[i]);"],
    ["host:modal_ancestor_focusin_stop_prop", hostCov, hostSource, "if (typeof ev?.stopPropagation === \"function\") ev.stopPropagation();", "function bindLayerListeners(signal) {", "ev.stopPropagation();"],
    ["host:focus_cmd_gate_no_lie", hostCov, hostSource, "if (!focusArbiter || !focusArbiter.canArbitrateFocus()) break;", "case \"focus\": {", "break;"],
    ["host:restore_focus_reconcile", hostCov, hostSource, "if (wasInsideRemoved) {\n        txn.claimApp();\n        return;\n      }\n      txn.requestProgrammatic();", "function restoreFocusIfAllowed(wasInsideRemoved = false) {", "txn.claimApp();"],
    ["host:aria_range_dedup", hostCov, hostSource, "if (rec.lastRangeEpoch === rec.actionEpoch && rec.lastRangeValue === val) return;", "function bindLayerListeners(signal) {", "return;"],
    ["host:range_step_prevented", hostCov, hostSource, "if (ariaBridge?.isRangeInputNode(ev?.target) && isRangeStepPrevented(ev, isMac)) {\n      if (typeof ev.preventDefault === \"function\") ev.preventDefault();\n    }", "function handleKeyDown(ev) {", "ev.preventDefault()"],
    ["host:aria_modal_delegate_block", hostCov, hostSource, "if (!rec || rec.disabled || rec.actionEpoch <= 0 || !isAllowedByModal(rec.id)) return;", "function bindLayerListeners(signal) {", "return;"],
    ["host:textbridge_restore_target", hostCov, hostSource, "txn.claimApp();\n        txn.barrier();", "function destroyEditHost(restoreFocus) {"],
    ["host:aria_clear_keeps_awaiting", hostCov, hostSource, "awaitingAXReset = true;", "function clear(patchSeq, textBridgeLinkSeq = 0) {"],
    ["worker:ax_activate_valid", workerCov, workerSource, "return isValidBoolByte(u8[pos + 1]) ? AX_ACTIVATE_PAYLOAD_SIZE : 0;", "function isValidAXActivatePacket(u8, pos) {"],
    ["worker:ax_action_valid", workerCov, workerSource, "return AX_ACTION_PAYLOAD_SIZE;", "function isValidAXActionPacket(u8, pos) {"],
    ["worker:ax_set_value_valid", workerCov, workerSource, "return total;", "function isValidAXSetValuePacket(u8, pos) {"],
    ["worker:ax_apply_patch_post", workerCov, workerSource, 'type: "axApplyPatch",', "axApplyPatch(patch) {"],
    ["worker:ax_clear_post", workerCov, workerSource, 'type: "axClear",', "axClear(patchSeq, textBridgeLinkSeq = 0) {"],
    ["worker:ax_announce_post", workerCov, workerSource, 'type: "axAnnounce",', "axAnnounce(message, assertive) {"],

    // New 4A-2 checks (33 anchors, D3612 precise coverage including R1 & R3 physical host-replacement fixes).
    ["host:4a2_shared_parent_container", hostCov, hostSource, "const c = getCanvas();\n  return (c && c.parentNode)", "function resolveSharedParentContainer(getCanvas, getContainer, doc) {", "return (c && c.parentNode)"],
    ["host:4a2_focus_target_strip_hidden", hostCov, hostSource, 'removeAttrCompat(target, "aria-hidden");', "function runFocusBarrier(txn) {"],
    ["host:4a2_before_focus_hook", hostCov, hostSource, "onBeforeFocusEditHost?.(nextHost);", "function mountAndSwapEditHost(nextHost, tag, snap, ec, ctrl, allowAutoFocus = true) {"],
    ["host:4a2_after_focus_hook", hostCov, hostSource, "txn.barrier();\n        onAfterFocusEditHost?.(nextHost);", "function mountAndSwapEditHost(nextHost, tag, snap, ec, ctrl, allowAutoFocus = true) {", "onAfterFocusEditHost?.(nextHost);"],
    ["host:4a2_before_deactivate_hook", hostCov, hostSource, "onBeforeDeactivateEditHost?.(old, oldTag);", "function destroyEditHost(restoreFocus) {"],
    ["host:4a2_ec_host_bounds_sync", hostCov, hostSource, "if (activeHost) {\n        positionEditHost(activeHost, snap, true);\n      }", "function updateBounds(snap) {"],
    ["host:4a2_ec_control_clip_canvas", hostCov, hostSource, "if (useControl && rect.width > 0 && rect.height > 0) {\n      minX = clamp(rect.left, 0, Math.max(0, vw - 1));", "function positionEditHost(el, snap, useControl = false) {", "minX = clamp(rect.left, 0, Math.max(0, vw - 1));"],
    ["host:4a2_clear_unfocused_plain", hostCov, hostSource, "clearHostSlot(host, ec);\n    clearPendingKey();", "function clearUnfocusedPlainInput(host, ec) {"],
    ["host:4a2_clear_rejected_compend", hostCov, hostSource, "composing = false;\n    clearPendingKey();\n    onPasteInvalidate?.();\n    onCompositionEnd?.();\n    sendControl(encodeTextPreedit(activeGen, 0, \"\", eventTimestampMs(ev)));", "function clearRejectedCompositionEnd(host, ec, activeGen, ev) {"],
    ["host:4a2_discard_replace_host", hostCov, hostSource, "abortSession();\n    clearPendingKey();\n    onPasteInvalidate?.();", "function discardCompositionByReplacingHost(ev) {"],
    ["host:4a2_discard_on_blur_win", hostCov, hostSource, "clearSuppressedTransientKeys();\n      textBridge?.discardCompositionOnBlur(ev);\n      focusArbiter?.runFocusTxn(\"winBlur\"", "function bindWindowInputs(signal) {", "textBridge?.discardCompositionOnBlur(ev);"],
    ["host:4a2_discard_on_blur_focusout", hostCov, hostSource, "if (textBridge?.isOwnNode(ev?.target)) {\n            textBridge.discardCompositionOnBlur(ev);\n          }", "function bindInputs() {", "textBridge.discardCompositionOnBlur(ev);"],
    ["host:4a2_discard_on_blur_hidden", hostCov, hostSource, "textBridge?.discardCompositionOnBlur(ev);\n            textBridge?.clearComposingSuppression();", "function bindInputs() {", "textBridge?.discardCompositionOnBlur(ev);"],
    ["host:4a2_ec_compstart_blur_replace", hostCov, hostSource, "if (!isHostFocused(nextHost)) {\n        discardCompositionByReplacingHost(ev);\n        return;\n      }\n      composing = true;", "function activateEditContext(snap, allowAutoFocus = true) {", "discardCompositionByReplacingHost(ev);"],
    ["host:4a2_ec_textupdate_blur_replace", hostCov, hostSource, "if (composing || hasCompRange) {\n          discardCompositionByReplacingHost(ev);\n          return;\n        }", "function activateEditContext(snap, allowAutoFocus = true) {", "discardCompositionByReplacingHost(ev);"],
    ["host:4a2_ec_textupdate_blur_plain", hostCov, hostSource, "clearUnfocusedPlainInput(nextHost, ec);\n        return;", "function activateEditContext(snap, allowAutoFocus = true) {", "clearUnfocusedPlainInput(nextHost, ec);"],
    ["host:4a2_ec_compend_reject_orphan", hostCov, hostSource, "if (!isHostFocused(nextHost) || !composing) {\n        clearRejectedCompositionEnd(nextHost, ec, activeGen, ev);\n        return;\n      }", "function activateEditContext(snap, allowAutoFocus = true) {", "clearRejectedCompositionEnd(nextHost, ec, activeGen, ev);"],
    ["host:4a2_c2_compstart_blur_replace", hostCov, hostSource, "if (!isHostFocused(nextHost)) {\n        discardCompositionByReplacingHost(ev);\n        return;\n      }\n      composing = true;", "function activateTextarea(snap, allowAutoFocus = true) {", "discardCompositionByReplacingHost(ev);"],
    ["host:4a2_c2_compupdate_blur_replace", hostCov, hostSource, "if (!isHostFocused(nextHost)) {\n        discardCompositionByReplacingHost(ev);\n        return;\n      }\n      const raw = typeof ev?.data === \"string\"", "function activateTextarea(snap, allowAutoFocus = true) {", "discardCompositionByReplacingHost(ev);"],
    ["host:4a2_c2_input_blur_replace", hostCov, hostSource, "if (composing || ev?.isComposing) {\n          discardCompositionByReplacingHost(ev);\n          return;\n        }", "function activateTextarea(snap, allowAutoFocus = true) {", "discardCompositionByReplacingHost(ev);"],
    ["host:4a2_c2_input_blur_plain", hostCov, hostSource, "clearUnfocusedPlainInput(nextHost, null);\n        return;", "function activateTextarea(snap, allowAutoFocus = true) {", "clearUnfocusedPlainInput(nextHost, null);"],
    ["host:4a2_c2_compend_reject_orphan", hostCov, hostSource, "if (!isHostFocused(nextHost) || !composing) {\n        clearRejectedCompositionEnd(nextHost, null, activeGen, ev);\n        return;\n      }", "function activateTextarea(snap, allowAutoFocus = true) {", "clearRejectedCompositionEnd(nextHost, null, activeGen, ev);"],
    ["host:4a2_apply_text_link_reject_invalid", hostCov, hostSource, "if (!isPositiveSafeInt(linkSeq)) return false;", "function applyTextLink(nodeID, linkSeq) {"],
    ["host:4a2_apply_text_link_reject_stale", hostCov, hostSource, "if (linkSeq < appliedTextLinkSeq) return false;", "function applyTextLink(nodeID, linkSeq) {", "return false;"],
    ["host:4a2_suppress_degrade_focused_leaf", hostCov, hostSource, 'if (!setAriaHiddenSafe(el, true, doc)) {\n        removeAttrCompat(el, "role");', "function suppressPlaceholder(rec) {", 'removeAttrCompat(el, "role");'],
    ["host:4a2_set_aria_hidden_safe_block", hostCov, hostSource, "if (doc && isNodeWithin(doc.activeElement, el)) return false;", "function setAriaHiddenSafe(el, hidden, doc) {", "return false;"],
    ["host:4a2_leaf_to_parent_clear_hidden", hostCov, hostSource, 'setAriaHiddenSafe(el, false, doc);\n      }\n      removeAttrCompat(el, "role");', "function suppressPlaceholder(rec) {"],
    ["host:4a2_combobox_child_owns_bridge", hostCov, hostSource, 'if ((rec.activeDescID > 0 || rec.role === "combobox") && owns.length === 0 && hasKids) {\n      owns = rec.childIDs;', "function mirrorNodeToHost(host, hostTag, rec) {", "owns = rec.childIDs;"],
    ["host:4a2_apply_patch_two_phase_suppress", hostCov, hostSource, "prepareEditHostMirror();", "function applyPatch(msg) {"],
    ["host:4a2_apply_patch_post_focus_suppress", hostCov, hostSource, "suppressLinkedPlaceholder();", "function applyPatch(msg) {"],
    ["host:4a2_removes_reconcile_mirror", hostCov, hostSource, "if (removedLinked) {\n        reconcileEditHostMirror();\n      }", "function applyPatch(msg) {"],
    ["host:4a2_ax_clear_teardown_mirror", hostCov, hostSource, "clearActiveHostMirror();", "function clear(patchSeq, textBridgeLinkSeq = 0) {"],
    ["host:4a2_textarea_omit_non_textbox_role", hostCov, hostSource, 'if (hostTag === "textarea" && rec.role !== "textbox") {\n      removeAttrCompat(host, "role");', "function mirrorNodeToHost(host, hostTag, rec) {"],
    ["host:4a2_ec_compend_flush_deferred", hostCov, hostSource, "onCompositionEnd?.();", "function activateEditContext(snap, allowAutoFocus = true) {"],
    // 38b relation projection checks.
    ["host:38b_norm_rel_non_array", hostCov, hostSource, "return [];", "function normalizeRelationIDs(raw) {"],
    ["host:38b_norm_rel_array", hostCov, hostSource, "return raw;", "function normalizeRelationIDs(raw) {"],
    ["host:38b_clear_rel_attrs", hostCov, hostSource, 'removeAttrCompat(el, "aria-describedby");', "function clearRelationAttrs(el) {"],
    ["host:38b_sync_lbl_set", hostCov, hostSource, 'el.setAttribute("aria-labelledby", labelledByIDs.map(domIDFn).join(" "));', "function syncLabelDescAttrs(el, labelledByIDs, describedByIDs, domIDFn) {"],
    ["host:38b_sync_lbl_rm", hostCov, hostSource, 'removeAttrCompat(el, "aria-labelledby");', "function syncLabelDescAttrs(el, labelledByIDs, describedByIDs, domIDFn) {"],
    ["host:38b_sync_desc_set", hostCov, hostSource, 'el.setAttribute("aria-describedby", describedByIDs.map(domIDFn).join(" "));', "function syncLabelDescAttrs(el, labelledByIDs, describedByIDs, domIDFn) {"],
    ["host:38b_sync_desc_rm", hostCov, hostSource, 'removeAttrCompat(el, "aria-describedby");', "function syncLabelDescAttrs(el, labelledByIDs, describedByIDs, domIDFn) {"],

    // New 5B-2 checks (D3612 precise coverage).
    ["host:5b2_resolve_bundle_assets_valid", hostCov, hostSource, "out[key] = parsed[key];", "export function resolveBundleAssets(doc) {"],
    ["host:5b2_resolve_bundle_assets_catch", hostCov, hostSource, "// Fall back to default logical filenames on malformed JSON.", "export function resolveBundleAssets(doc) {"],
    ["host:5b2_no_precompile_fallback", hostCov, hostSource, 'wasmBootPhase = "fallback-worker";\n      return;', "function startWasmBootstrap(targetWorker, appWasmURL, canPrecompile) {"],
    ["host:5b2_wasm_ready_post", hostCov, hostSource, 'targetWorker.postMessage({ type: "wasmReady", module });', "function startWasmBootstrap(targetWorker, appWasmURL, canPrecompile) {"],
    ["host:5b2_wasm_ready_dataclone_fallback", hostCov, hostSource, 'targetWorker.postMessage({ type: "wasmFallback" });', "function startWasmBootstrap(targetWorker, appWasmURL, canPrecompile) {"],
    ["host:5b2_wasm_fallback_post_fail", hostCov, hostSource, "finalize(1, bootErrMessage(fallbackErr));", "function startWasmBootstrap(targetWorker, appWasmURL, canPrecompile) {"],
    ["host:5b2_wasm_error_finalize_fallback", hostCov, hostSource, "finalize(1, errText);", "function handleWasmBootError(targetWorker, err) {"],
    ["host:5b2_finalize_abort_loading", hostCov, hostSource, 'wasmBootPhase = "aborted";', "function finalize(code, errorMsg) {"],
    ["worker:5b2_normalize_assets", workerCov, workerSource, "resolved[key] = new URL(rel, baseURL).href;", "export function normalizeWorkerAssets(rawAssets, baseURL = import.meta.url) {"],
    ["worker:5b2_gate_invalid_module", workerCov, workerSource, 'return settle({ kind: "error", error: "invalid WebAssembly.Module" });', "export function createWasmBootstrapGate() {"],
    ["worker:5b2_gate_module", workerCov, workerSource, 'return settle({ kind: "module", module });', "export function createWasmBootstrapGate() {"],
    ["worker:5b2_compile_streaming", workerCov, workerSource, "return wasmObj.compileStreaming(checkedResp);", "export async function compileWasmInWorker(url, signal, deps = {}) {"],
    ["worker:5b2_compile_arraybuffer_fallback", workerCov, workerSource, "return wasmObj.compile(bytes);", "export async function compileWasmInWorker(url, signal, deps = {}) {"],
    ["worker:5b2_boot_fallback_branch", workerCov, workerSource, 'if (gateResult.kind === "fallback") return compileWasm(assets.appWasm, signal);', "  deps = {},\n}) {"],
    ["worker:5b2_boot_abort_branch", workerCov, workerSource, 'if (gateResult.kind === "aborted") {', "  deps = {},\n}) {"],
    ["worker:5b2_boot_post_import_abort", workerCov, workerSource, "if (signal?.aborted) {", "  deps = {},\n}) {"],
    ["worker:5b2_install_gpu_force_webgl2", workerCov, workerSource, "opts.forceWebGL2 = forceWebGL2;", "function installGPUFactory(createGPUExecutor, assets, forceWebGL2) {"],

    // Wave 4-4A checks (FOLLOWUPS #118 + #109, D3612 precise coverage).
    ["host:bfcache_early_visibility_repush_mount", hostCov, hostSource, "ariaBridge?.applyTextLink(msg.textBridgeNodeID, msg.textBridgeLinkSeq);\n          textBridge?.applySnapshot(msg);\n          ariaBridge?.reconcileEditHostMirror();", "function handleWorkerMessage(ev) {"],
    ["host:relayBar_abort_pageSuspended", hostCov, hostSource, "if (isFileHostStopped() || pageSuspended || rec.cancelMode !== \"none\") {\n      pendingDialogs.delete(rec.reqID);\n      if (!isFileHostStopped()) {\n        replyFileDialog(rec.reqID, rec.kind, FILE_ERR_ABORTED);\n        if (!pageSuspended && rec.cancelMode === \"all\") {\n          restoreFocusIfOnBody();\n        }\n      }\n      return;\n    }", "function mountRelayBar(rec, labelText, retryThunk) {", "pendingDialogs.delete(rec.reqID);"],
    ["host:relayBar_abort_cancelMode_relay", hostCov, hostSource, "if (rec.cancelMode === \"none\") rec.cancelMode = \"relay\";", "function handleCancelFileDialog(reqID, relayOnly) {", 'rec.cancelMode = "relay";'],
    ["host:fallback_writer_cap_data_too_large", hostCov, hostSource, "replyFileDialog(rec.reqID, \"save\", FILE_ERR_DATA_TOO_LARGE);", "function registerFallbackWriter(rec, suggestedName) {"],
    ["host:fsa_writer_cap_data_too_large", hostCov, hostSource, "finishNativeDialog(rec, FILE_ERR_DATA_TOO_LARGE);", "async function saveViaFSA(rec, suggestedName) {"],
    ["host:relayBar_synthetic_escape_no_code", hostCov, hostSource, "return isEscapeKey(ev) ? \"Escape\" : \"\";", "function relayEscapeKey(ev) {", '"Escape"'],
    ["host:relayBar_retry_click_throw_restore_focus", hostCov, hostSource, "replyFileDialog(rec.reqID, \"open\", FILE_ERR_UNAVAILABLE);\n      finishDialogFocus(rec, wasInsideInput);", "function openInputElement(rec, fromUserGesture) {", "finishDialogFocus(rec, wasInsideInput);"],

    // Wave 4-4B checks (ADR-084 Stage 4B-1, D2933 / D3612 precise coverage).
    ["host:agent_disabled_default", hostCov, hostSource, "return Object.freeze({ enabled: false, relay: null });", "export function resolveBundleAgentConfig(doc, env = {}) {"],
    ["host:agent_resolve_malformed_json", hostCov, hostSource, "// Ignore malformed bundle metadata and keep the Agent bridge disabled.", "export function resolveBundleAgentConfig(doc, env = {}) {"],
    ["host:agent_bridge_call_resolve", hostCov, hostSource, "entry.resolve(msg.result);", "function handleLocalResponse(line) {"],
    ["host:agent_bridge_error_reject", hostCov, hostSource, "entry.reject(makeAgentError(msg.error.code, msg.error.message));", "function handleLocalResponse(line) {"],
    ["host:agent_bridge_inflight_cap", hostCov, hostSource, "if (pendingCalls.size >= MAX_AGENT_PENDING_CALLS) {\n      return Promise.reject(makeAgentError(\"too_many_requests\", \"too many pending agent calls\"));\n    }\n    nextReqID += 1;", "function request(method, params) {", "too_many_requests"],
    ["host:agent_bridge_tojson_recheck_cap", hostCov, hostSource, "if (pendingCalls.size >= MAX_AGENT_PENDING_CALLS) {\n      return Promise.reject(makeAgentError(\"too_many_requests\", \"too many pending agent calls\"));\n    }\n    if (!isAgentUTF8WithinLimit(line, MAX_AGENT_LINE_BYTES))", "function request(method, params) {", "too_many_requests"],
    ["host:agent_bridge_teardown_reject", hostCov, hostSource, "delete win.__ambiAgent;", "function dispose() {"],
    ["host:agent_ws_bfcache_suspend_reconnect", hostCov, hostSource, 'phase = "suspended";', "function suspend() {"],
    ["host:agent_relay_post_line", hostCov, hostSource, "const body = encodeAgentPostLine(session, msg.line);", "function handleWorkerMessage(msg) {"],
    ["host:agent_replaced_stops_reconnect", hostCov, hostSource, 'phase = "replaced";', "function connectRelay() {"],
    ["host:agent_post_fail_closes_remote", hostCov, hostSource, "failRemoteSession(item.session);", "function handlePostFailure(item) {"],
    ["host:agent_close_post_fail_reconnects", hostCov, hostSource, "reconnectRelay();", "function handlePostFailure(item) {"],
    ["host:agent_post_byte_cap", hostCov, hostSource, "bytes > MAX_AGENT_POST_QUEUE_BYTES - totalBytes", "function enqueuePost(session, body, isClose) {"],
    ["host:agent_epoch_abort_guard_try", hostCov, hostSource, "const resp = await fetchImpl(url, opts);\n          if (epoch !== relayEpoch || isRelayStopped() || (ctrl && ctrl.signal.aborted)) {\n            break;", "async function pumpPostQueue() {", "break;"],
    ["host:agent_epoch_abort_guard_catch", hostCov, hostSource, "} catch {\n          if (epoch !== relayEpoch || isRelayStopped() || (ctrl && ctrl.signal.aborted)) {\n            break;", "async function pumpPostQueue() {", "break;"],
    ["host:agent_abort_resets_inflight_bytes", hostCov, hostSource, "postQueueBytes = 0;\n    inFlightPostBytes = 0;", "function abortPendingPosts() {"],
    ["host:agent_close_cap_reconnects", hostCov, hostSource, "if (queuedCloseSessions.size >= MAX_AGENT_CLOSE_POSTS) {\n        reconnectRelay();\n        return;\n      }", "function enqueuePost(session, body, isClose) {", "reconnectRelay();"],
    ["host:agent_finally_epoch_guard", hostCov, hostSource, "if (postAbortCtrl === ctrl && (ctrl !== null || epoch === relayEpoch)) {\n            postAbortCtrl = null;\n            inFlightPostBytes = 0;\n          }", "async function pumpPostQueue() {", "inFlightPostBytes = 0;"],
    ["host:agent_invalid_conn_id_ignore", hostCov, hostSource, "if (!Number.isSafeInteger(connID) || connID <= 0) return;", "function handleWorkerMessage(msg) {"],
    ["worker:agent_session_relay", workerCov, workerSource, "agentHandler(item.msg);", "function drainInbox() {"],
    ["worker:agent_drop_queued_close", workerCov, workerSource, "if (agentHandler === null && dropQueuedAgentSession(connID)) {", "function enqueueAgentMessage(data) {"],
    ["worker:agent_line_limit_close", workerCov, workerSource, "if (typeof data.line !== \"string\" || data.line.length > MAX_AGENT_LINE_BYTES) {", "function enqueueAgentMessage(data) {"],
    ["worker:agent_queue_cap_close", workerCov, workerSource, "bytes > MAX_AGENT_SESSION_QUEUE_BYTES - sessBytes", "function enqueueAgentMessage(data) {"],
    ["worker:agent_fail_closed_notify_go", workerCov, workerSource, "pushAgentClose(connID);", "function failClosedAgentSession(connID) {"],
    ["worker:agent_go_close_drops_queue", workerCov, workerSource, "dropQueuedAgentSession(connID);", "agentClose(connID) {"],

    // Wave 5 W5-3 checks (ADR-137 Stage 1B-1, ResizeObserver device-pixel-content-box).
    ["host:ro_extract_miss_target", hostCov, hostSource, "if (!matched) {\n    return { found: false, box: null };\n  }", "function extractDevicePixelContentBox(entries, target) {"],
    ["host:ro_extract_invalid_size", hostCov, hostSource, "return { found: true, box: null };", "function extractDevicePixelContentBox(entries, target) {"],
    ["host:ro_extract_valid_box", hostCov, hostSource, "physWidth: clamp(Math.round(inlineSize), MIN_PHYSICAL, MAX_PHYSICAL),", "function extractDevicePixelContentBox(entries, target) {"],
    ["host:ro_sample_uses_box", hostCov, hostSource, "physWidth: lastDevicePixelBox.physWidth,", "function sampleCanvasGeometry() {"],
    ["host:ro_update_zero_geom_clear", hostCov, hostSource, "if (geom === null) {\n      lastDevicePixelBox = null;\n      return;\n    }", "function updateDevicePixelBoxFromEntries(entries) {"],
    ["host:ro_observe_fallback_catch", hostCov, hostSource, "lastDevicePixelBox = null;\n      observer.observe(target);", "function observeCanvasDevicePixelBox(observer, target) {"],
    ["host:ro_watchdpr_clear_stale", hostCov, hostSource, "if (lastDevicePixelBox !== null && lastDevicePixelBox.dpr !== nextDpr) {\n            lastDevicePixelBox = null;\n          }", "function watchDPR(signal) {"],
    ["host:ro_cb_stopped_return", hostCov, hostSource, "if (finalized || fatalShown) return;\n        updateDevicePixelBoxFromEntries(entries);", "function bindInputs() {"],

    // Wave 7 W7-4 checks (ADR-084 Stage 3C-1 R1, Web HostWebView controlled iframe).
    ["host:3c1_parse_url_reject_ipv6", hostCov, hostSource, "if (groups[0] === 0 && groups[1] === 0 && groups[2] === 0 && groups[3] === 0 && groups[4] === 0 && groups[5] === 0xffff) {\n    return false;\n  }", "function isValidCanonicalIPv6JS(inner) {", "return false;"],
    ["host:3c1_parse_url_ok", hostCov, hostSource, "return { url: raw, origin: canonOrigin };", "export function parseSafeWebViewURL(raw) {"],
    ["host:3c1_focus_arbiter_skip_host", hostCov, hostSource, "if (entry && !entry.closed && hostBridge.isEntryInteractive(entry)) {\n      return prevClaim;\n    }", "function reduceProgrammaticFocus(prevClaim, ctx) {", "return prevClaim;"],
    ["host:3c1_well_formed_reject", hostCov, hostSource, "if (!wellFormed) return false;", "function isWellFormedUTF8WithinLimit(str, limit) {", "return false;"],
    ["host:3c1_child_clear_on_catch", hostCov, hostSource, "} catch {\n          clearChildFocus();", "function createEntry(item) {"],
    ["host:3c1_apply_sync_phase2_enter", hostCov, hostSource, "txn.requestHostFocus(lastFocusReq);", "function applySync(patch) {"],
    ["host:3c1_release_guard_inactive", hostCov, hostSource, "if (isPageSuspended() || isPageUnloading() || !txn) {\n      applyEntryVisibilityStyle(iframe, vis, false);\n      return;\n    }", "function applyEntryStyleWithTxn(entry, txn) {", "applyEntryVisibilityStyle(iframe, vis, false);"],
    ["worker:3c1_well_formed_reject", workerCov, workerSource, "if (!wellFormed) return false;", "function isWellFormedUTF8WithinLimit(str, limit) {", "return false;"],
    ["host:r3_well_formed_len_early_exit", hostCov, hostSource, "if (typeof str !== \"string\" || str.length > limit) return false;", "function isWellFormedUTF8WithinLimit(str, limit) {", "return false;"],
    ["worker:r3_well_formed_len_early_exit", workerCov, workerSource, "if (typeof str !== \"string\" || str.length > limit) return false;", "function isWellFormedUTF8WithinLimit(str, limit) {", "return false;"],
    ["host:r3_pageshow_neutral_restore", hostCov, hostSource, "return (canArbitrate && hostBridge.isEntryInteractive(entry))\n    ? makeFocusClaim(\"LIVE_HOST\", entry.id, entry.gen, false)", "function reducePageshowFocus(prevClaim, ctx) {"],
    ["host:r3_host_pending_set", hostCov, hostSource, ": makeFocusClaim(\"STALE_HOST\", entry.id, entry.gen, true);", "function reduceHostFocusRequest(prevClaim, entry, ctx) {"],
    ["host:r3_observe_only_skip_focus", hostCov, hostSource, "if (txn.observeOnly) {\n      const blurred = shouldBlurActiveHost && blurActiveHostAndReconcile(activeEl, ctx);\n      const hadDeferred = txn.afterBarrier.length > 0;\n      flushDeferred(txn);\n      if (blurred || hadDeferred) {\n        plan = planFocusCommit(focusClaim, buildCtx(txn.allowTakeover));\n      }\n      return plan;\n    }", "function runFocusBarrier(txn) {", "flushDeferred(txn);"],
    ["host:3c1_focus_settle_fire", hostCov, hostSource, "osWindowFocused = Boolean(doc && typeof doc.hasFocus === \"function\" ? doc.hasFocus() : false);\n      focusArbiter?.runFocusTxn(\"focusSettle\"", "function scheduleFocusSettle() {", "runFocusTxn(\"focusSettle\""],
    ["host:3c1_focus_settle_clear", hostCov, hostSource, "clr(focusSettleTimer);", "function clearFocusSettle() {"],
    ["host:3c1_win_focus_internal_skip", hostCov, hostSource, "clearFocusSettle();\n      if (internalFocusTransfer > 0) return;", "function bindWindowInputs(signal) {", "return;"],
    ["host:r5_win_blur_internal_skip", hostCov, hostSource, 'win.addEventListener("blur", (ev) => {\n      if (internalFocusTransfer > 0) return;', "function bindWindowInputs(signal) {", "return;"],
    ["host:r5_detached_not_external", hostCov, hostSource, 'if (el.isConnected === false) {\n    return { kind: "NEUTRAL", hostID: "", gen: 0 };', "function classifyFocusEvidence(el, ctx) {", 'return { kind: "NEUTRAL", hostID: "", gen: 0 };'],
    ["host:r5_child_doc_internal_skip", hostCov, hostSource, "onChildDocFocus: (iframeEl) => {\n        if (internalFocusTransfer > 0) return;", "hostBridge = createHostWebViewBridge({", "return;"],
    ["host:r5_observe_only_blur_host", hostCov, hostSource, "if (txn.observeOnly) {\n      const blurred = shouldBlurActiveHost && blurActiveHostAndReconcile(activeEl, ctx);\n      const hadDeferred = txn.afterBarrier.length > 0;\n      flushDeferred(txn);\n      if (blurred || hadDeferred) {\n        plan = planFocusCommit(focusClaim, buildCtx(txn.allowTakeover));\n      }", "function runFocusBarrier(txn) {", "plan = planFocusCommit(focusClaim, buildCtx(txn.allowTakeover));"],
    ["host:r6_stale_host_preserve_noninteractive", hostCov, hostSource, "(!ctx?.canArbitrate || !ctx.hostBridge.isEntryInteractive(entry))\n        ) {\n          return prevClaim;", "function reduceDOMEvidence(prevClaim, ev, ctx) {", "return prevClaim;"],
    ["host:r6_pageshow_keep_hidden_window", hostCov, hostSource, "hostBridge?.setHostWindowVisible(canvasVisible && visible);", "function bindWindowInputs(signal) {"],
    ["host:r7_dom_focus_observed_clear", hostCov, hostSource, "if (isNodeWithin(el, relayBar.el)) {\n          relayBar.hadFocus = true;\n        } else if (ev.kind !== \"NEUTRAL\") {\n          relayBar.hadFocus = false;\n        }", "onDOMFocusObserved: (el, ev) => {", "relayBar.hadFocus = false;"],
    ["host:r7_relay_should_reclaim", hostCov, hostSource, "return Boolean(barState.hadFocus && onNeutralOrDetached && focusArbiter?.getClaimState() === \"EXTERNAL\");", "function shouldReclaimRelayFocus(barState, activeEl) {"],
    ["host:r7_observe_only_replan", hostCov, hostSource, "if (blurred || hadDeferred) {\n        plan = planFocusCommit(focusClaim, buildCtx(txn.allowTakeover));\n      }", "function runFocusBarrier(txn) {", "plan = planFocusCommit(focusClaim, buildCtx(txn.allowTakeover));"],
    ["host:r6_blur_reconcile_helper", hostCov, hostSource, "focusClaim = reduceDOMEvidence(focusClaim, afterEv, ctx);\n        movedToOwner = true;", "function blurActiveHostAndReconcile(activeEl, ctx) {"],
    ["host:r6_textbridge_run_focus_opts", hostCov, hostSource, "runFocusTxn: (reason, mutate, opts) => focusArbiter.runFocusTxn(reason, mutate, opts),", "textBridge = createTextBridge({"],
    ["host:3c1_aria_emit_modal_state", hostCov, hostSource, "onModalStateChange?.(getModalState());", "function emitModalState() {"],
    ["host:3c1_clip_inset", hostCov, hostSource, "return `inset(${top}px ${right}px ${bottom}px ${left}px)`;", "function formatHostClipPath(rect, clip) {"],
    ["host:3c1_remove_layer_empty", hostCov, hostSource, "removeElementSafe(hostLayer);\n      hostLayer = null;", "function removeLayerIfEmpty() {"],
    ["host:3c1_modal_block_clip", hostCov, hostSource, "return !isRectContained(entry.clip, modalState.rect);", "function isEntryModalBlocked(entry) {"],
    ["host:3c1_capture_clear_focus_blur", hostCov, hostSource, "if (!plan.canArbitrate || !target) {\n      if (shouldBlurActiveHost && blurActiveHostAndReconcile(activeEl, ctx)) {", "function runFocusBarrier(txn) {", "blurActiveHostAndReconcile(activeEl, ctx)"],
    ["host:3c1_message_forward", hostCov, hostSource, "kind: HOST_EVENT_MESSAGE,", "function handleWindowMessage(ev) {"],
    ["host:3c1_load_about_filter", hostCov, hostSource, 'if (href !== "" && href.toLowerCase().startsWith("about:")) return;', "function createEntry(item) {"],
    ["host:3c1_load_cross_origin_fallback", hostCov, hostSource, "security or origin attribution).\n          href = \"\";", "function createEntry(item) {", 'href = "";'],
    ["host:3c1_child_doc_focus_capture", hostCov, hostSource, "onChildDocFocus?.(entry.iframe);", "function createEntry(item) {"],
    ["host:3c1_child_abort_rebind", hostCov, hostSource, "entry.childAbortCtrl.abort();", "function createEntry(item) {"],
    ["host:3c1_upsert_replace_gen", hostCov, hostSource, "if (entry && item.gen > entry.gen) {", "function upsertEntry(item, txn) {"],
    ["host:3c1_focus_falling_edge", hostCov, hostSource, "if (existed && prevSpecFocus && !entry.specFocus) {", "function upsertEntry(item, txn) {"],
    ["host:3c1_apply_sync_clear_all", hostCov, hostSource, "clearAllEntries(txn);", "function applySync(patch) {"],
    ["host:3c1_cmd_navigate_origin_check", hostCov, hostSource, 'if (!parsed || typeof msg.targetOrigin !== "string" || parsed.origin !== msg.targetOrigin) return;', "function applyCommand(msg) {"],
    ["host:3c1_cmd_navigate", hostCov, hostSource, "entry.iframe.src = parsed.url;", "function applyCommand(msg) {"],
    ["host:3c1_cmd_post_message", hostCov, hostSource, "entry.iframe.contentWindow.postMessage(msg.data, entry.expectedOrigin);", "function applyCommand(msg) {"],
    ["host:3c1_cmd_close", hostCov, hostSource, 'case "close":', "function applyCommand(msg) {"],
    ["host:3c1_reconcile_focus_in", hostCov, hostSource, "emitHostEvent({ hostID: next.id, gen: next.gen, kind: HOST_EVENT_FOCUS_IN });", "function emitHostFocusTransition(prev, next) {"],
    ["host:3c1_reconcile_focus_out", hostCov, hostSource, "emitHostEvent({ hostID: prev.id, gen: prev.gen, kind: HOST_EVENT_FOCUS_OUT, delta: 0 });", "function emitHostFocusTransition(prev, next) {"],
    ["host:3c1_worker_msg_dispatch", hostCov, hostSource, 'case "syncHosts":\n        hostBridge?.applySync(msg);', "function handleWorkerMessage(ev) {"],
    ["worker:3c1_drain_host_event", workerCov, workerSource, "hostHandler(item.msg);", "function drainInbox() {"],
    ["worker:3c1_enqueue_host_event", workerCov, workerSource, "hostEventQueueCount += 1;", "function enqueueHostEvent(data) {"],
    ["worker:3c1_enqueue_host_cap_drop", workerCov, workerSource, "if (hostEventQueueCount >= MAX_HOST_QUEUE_LEN || bytes > MAX_HOST_QUEUE_BYTES - hostEventQueueBytes) {\n      return;\n    }", "function enqueueHostEvent(data) {", "return;"],
    ["worker:3c1_host_sync_post", workerCov, workerSource, 'type: "syncHosts",', "syncHosts(patch) {"],
    ["worker:r6_sync_window_visible", workerCov, workerSource, '...(typeof patch.windowVisible === "boolean" ? { windowVisible: patch.windowVisible } : {}),', "syncHosts(patch) {"],
    // Wave 11 W11-4 checks (FOLLOWUPS #147 Item 2 & 3: BFCache recoveryEpoch + P2-A/P2-B).
    ["worker:w11_4_lifecycle_bad_reserved", workerCov, workerSource, "if (!isValidBoolByte(u8[pos + 2]) || u8[pos + 3] !== 0) return false;", "function isValidLifecyclePacket(u8, pos) {", "return false;"],
    ["worker:w11_4_lifecycle_resume_zero_epoch", workerCov, workerSource, "if (dv.getUint32(4, true) < 1) return false;", "function isValidLifecyclePacket(u8, pos) {", "return false;"],
    ["worker:w11_4_sync_invalid_epoch_reject", workerCov, workerSource, "if (patch.recoveryEpoch !== undefined && !isValidRecoveryEpoch(patch.recoveryEpoch)) return;", "syncHosts(patch) {", "return;"],
    ["worker:w11_4_sync_forward_epoch", workerCov, workerSource, "...(patch.recoveryEpoch !== undefined ? { recoveryEpoch: patch.recoveryEpoch } : {}),", "syncHosts(patch) {"],
    ["host:w11_4_apply_sync_invalid_epoch_reject", hostCov, hostSource, "if (patch.recoveryEpoch !== undefined && !isValidRecoveryEpoch(patch.recoveryEpoch)) return;", "function applySync(patch) {", "return;"],
    ["host:w11_4_apply_sync_stale_noop_return", hostCov, hostSource, "if (!patch.clearAll && removes.length === 0 && upserts.length === 0 && prevHostWinVis === hostWindowVisible) {\n      return;\n    }", "function applySync(patch) {", "return;"],
    ["host:w11_4_pageshow_epoch_inc", hostCov, hostSource, "if (recoveryEpoch < 0xffffffff) {\n          recoveryEpoch += 1;\n        }", "function bindWindowInputs(signal) {", "recoveryEpoch += 1;"],
    ["host:w11_4_pagehide_suspend_before_txn", hostCov, hostSource, "if (persisted) {\n          pageSuspended = true;", "function bindWindowInputs(signal) {", "pageSuspended = true;"],
    ["host:w11_4_flush_deferred_loop", hostCov, hostSource, "while (txn.afterBarrier.length > 0) {\n      const tasks = txn.afterBarrier.splice(0, txn.afterBarrier.length);", "function flushDeferred(txn) {", "txn.afterBarrier.splice(0, txn.afterBarrier.length);"],
    ["worker:3c1_host_cmd_post", workerCov, workerSource, 'type: "hostCommand",', "hostCommand(cmd) {"],
    ["worker:glyph_css_generic", workerCov, workerSource, "if (canonical) return canonical;", "function glyphCSSFamily(family) {"],
    ["worker:glyph_css_nul", workerCov, workerSource, 'escaped += "\\ufffd";', "function glyphCSSFamily(family) {"],
    ["worker:glyph_css_control", workerCov, workerSource, 'escaped += `\\\\${code.toString(16)} `;', "function glyphCSSFamily(family) {"],
    ["worker:glyph_css_escape", workerCov, workerSource, 'escaped += `\\\\${ch}`;', "function glyphCSSFamily(family) {"],
    ["worker:glyph_css_literal", workerCov, workerSource, "escaped += ch;", "function glyphCSSFamily(family) {"],
    ["worker:glyph_lang_hk", workerCov, workerSource, 'return "hk";', "function glyphLanguageKey(lang) {"],
    ["worker:glyph_lang_hant", workerCov, workerSource, 'return "hant";', "function glyphLanguageKey(lang) {"],
    ["worker:glyph_lang_ja", workerCov, workerSource, 'return "ja";', "function glyphLanguageKey(lang) {"],
    ["worker:glyph_lang_ko", workerCov, workerSource, 'return "ko";', "function glyphLanguageKey(lang) {"],
    ["worker:glyph_lang_hans", workerCov, workerSource, 'return "hans";', "function glyphLanguageKey(lang) {"],
    ["worker:glyph_decimal_exponent", workerCov, workerSource, 'return `0.${"0".repeat(-Number(exponentText) - 1)}${digits}`;', "function glyphDecimal(value) {"],
    ["worker:glyph_font_skip_family", workerCov, workerSource, "if (typeof family !== \"string\" || family.length === 0) return;", "function glyphFont(request) {"],
    ["worker:glyph_font_dedup", workerCov, workerSource, "if (seen.has(cssFamily)) return;", "function glyphFont(request) {"],
    ["worker:glyph_font_emoji", workerCov, workerSource, "for (const family of GLYPH_EMOJI_FAMILIES) append(family);", "function glyphFont(request) {"],
    ["worker:glyph_offsets_initial_invalid", workerCov, workerSource, "if (!Array.isArray(clusterStarts) || clusterStarts.length === 0 || clusterStarts[0] !== 0) return null;", "function glyphStringOffsets(text, clusterStarts) {"],
    ["worker:glyph_offsets_invalid", workerCov, workerSource, "if (!Number.isSafeInteger(start) || start <= clusterStarts[i - 1] || start >= byteOffset || !byteToString.has(start)) return null;", "function glyphStringOffsets(text, clusterStarts) {"],
    ["worker:glyph_context_lang", workerCov, workerSource, "if (langSupported) context.lang = style.lang;", "function configureGlyphContext(context, normalized, langSupported) {"],
    ["worker:glyph_metrics_nonfinite", workerCov, workerSource, "if (!glyphFiniteNumber(measured[field])) return null;", "function readGlyphMetrics(context, text, sizePx) {"],
    ["worker:glyph_metrics_width_invalid", workerCov, workerSource, "if (measured.width < 0 || measured.width > GLYPH_MAX_COORD) return null;", "function readGlyphMetrics(context, text, sizePx) {"],
    ["worker:glyph_metrics_fallback", workerCov, workerSource, "ascent = Math.max(measured.actualBoundingBoxAscent, 0.8 * sizePx);", "function readGlyphMetrics(context, text, sizePx) {"],
    ["worker:glyph_prefix_single", workerCov, workerSource, "if (offsets.length === 1) return [0, advance];", "function measureGlyphPrefixes(context, text, offsets, advance) {"],
    ["worker:glyph_prefix_invalid", workerCov, workerSource, "if (!glyphFiniteNumber(width)) return null;", "function measureGlyphPrefixes(context, text, offsets, advance) {"],
    ["worker:glyph_prefix_clamp", workerCov, workerSource, "prefixes.push(Math.min(advance, Math.max(prefixes[i - 1], width)));", "function measureGlyphPrefixes(context, text, offsets, advance) {"],
    ["worker:glyph_scan_no_ink", workerCov, workerSource, "if (maxX < 0) return null;", "function findGlyphInk(data, width, height) {"],
    ["worker:glyph_draw_too_large", workerCov, workerSource, "if (layout.width > GLYPH_MAX_DIMENSION || layout.height > GLYPH_MAX_DIMENSION) return { tooLarge: true };", "function drawGlyph(canvas, context, normalized, metrics, pad, langSupported) {"],
    ["worker:glyph_pack_mono", workerCov, workerSource, "pixels[y * width + x] = alpha;", "function packGlyphPixels(image, ink, colorMode) {"],
    ["worker:glyph_pack_color", workerCov, workerSource, "pixels[target + channel] = alpha === 0 ? 0 : Math.floor((image.data[source + channel] * alpha + 127) / 255);", "function packGlyphPixels(image, ink, colorMode) {"],
    ["worker:glyph_probe_options", workerCov, workerSource, 'context = canvas.getContext("2d", { willReadFrequently: true, colorSpace: "srgb" });', "export function createGlyphEngine(deps = {}) {"],
    ["worker:glyph_probe_ready", workerCov, workerSource, 'capability = "ready";', "export function createGlyphEngine(deps = {}) {"],
    ["worker:glyph_probe_catch", workerCov, workerSource, "} catch {\n      if (canvas) {", "export function createGlyphEngine(deps = {}) {"],
    ["worker:glyph_probe_zero_width", workerCov, workerSource, "safeCall(() => { canvas.width = 0; });", "export function createGlyphEngine(deps = {}) {"],
    ["worker:glyph_probe_zero_height", workerCov, workerSource, "safeCall(() => { canvas.height = 0; });", "export function createGlyphEngine(deps = {}) {"],
    ["worker:glyph_closed_rejected", workerCov, workerSource, 'if (capability !== "ready") return glyphRejectedResult();', "function rasterize(request) {"],
    ["worker:glyph_request_rejected", workerCov, workerSource, "if (!normalized) return glyphRejectedResult();", "function rasterize(request) {"],
    ["worker:glyph_metrics_rejected", workerCov, workerSource, "if (!metrics) return glyphRejectedResult();", "function rasterize(request) {"],
    ["worker:glyph_prefix_rejected", workerCov, workerSource, "if (!prefixes) return glyphRejectedResult();", "function rasterize(request) {"],
    ["worker:glyph_initial_too_large", workerCov, workerSource, "let drawn = drawGlyph(canvas, context, normalized, metrics, GLYPH_INITIAL_PAD, langSupported);\n      if (drawn.tooLarge) return { status: GLYPH_STATUS_TOO_LARGE };", "function rasterize(request) {"],
    ["worker:glyph_boundary_retry", workerCov, workerSource, "redraws += 1;", "function rasterize(request) {"],
    ["worker:glyph_retry_too_large", workerCov, workerSource, "drawn = drawGlyph(canvas, context, normalized, metrics, GLYPH_RETRY_PAD, langSupported);\n        if (drawn.tooLarge) return { status: GLYPH_STATUS_TOO_LARGE };", "function rasterize(request) {"],
    ["worker:glyph_no_ink_result", workerCov, workerSource, "if (!drawn.ink) return { ...base, status: GLYPH_STATUS_NO_INK, pixels: new Uint8Array(0), width: 0, height: 0 };", "function rasterize(request) {"],
    ["worker:glyph_ready_result", workerCov, workerSource, "bearingX: drawn.ink.minX - drawn.layout.drawX,", "function rasterize(request) {"],
    ["worker:glyph_rasterize_catch", workerCov, workerSource, "} catch {\n      return glyphRejectedResult();\n    }", "function rasterize(request) {"],
    ["worker:glyph_dispose_closed_return", workerCov, workerSource, 'if (capability === "closed") return;', "  function dispose() {\n    if (capability === \"closed\") return;"],
    ["worker:glyph_dispose_width", workerCov, workerSource, "safeCall(() => { oldCanvas.width = 0; });", "  function dispose() {\n    if (capability === \"closed\") return;"],
    ["worker:glyph_dispose_height", workerCov, workerSource, "safeCall(() => { oldCanvas.height = 0; });", "  function dispose() {\n    if (capability === \"closed\") return;"],
    ["worker:glyph_runtime_state", workerCov, workerSource, "glyph: glyphEngine.getState(),", "    getState() {"],
    ["worker:glyph_host_capability", workerCov, workerSource, "return glyphEngine.capability();", "    webGlyphCapability() {"],
    ["worker:glyph_host_disposed", workerCov, workerSource, "if (hostDisposed || terminalSent) return glyphRejectedResult();", "    webGlyphRasterize(request) {"],

    // Stage 4D-web DisplayManager & MsgDisplay checks (D3612 precise coverage).
    ["host:display_normalize_zero", hostCov, hostSource, "return 0;", "function normalizeDisplayDim(raw) {"],
    ["host:display_normalize_clamp", hostCov, hostSource, "return Math.fround(Math.min(raw, MAX_LOGICAL));", "function normalizeDisplayDim(raw) {"],
    ["host:display_encode", hostCov, hostSource, "dv.setUint8(0, MSG_DISPLAY);", "export function encodeDisplay(hdr, colorGamut, screenW, screenH) {"],
    ["host:display_sample_gamut", hostCov, hostSource, "const gamut = rec2020 ? COLOR_GAMUT_REC2020 : (p3 ? COLOR_GAMUT_DISPLAY_P3 : COLOR_GAMUT_SRGB);", "function sampleCurrentDisplayBuffer() {"],
    ["host:display_send_dedup", hostCov, hostSource, "if (!force && lastSentDisplay && sameByteArrays(lastSentDisplay, u8)) {\n      return;", "function sendDisplayIfChanged(force = false) {", "return;"],
    ["host:display_send_emit", hostCov, hostSource, "lastSentDisplay = u8.slice();\n    sendControl(buf);", "function sendDisplayIfChanged(force = false) {"],
    ["host:display_mql_change", hostCov, hostSource, "const onDisplayChange = () => sendDisplayIfChanged();", "function bindInputs() {"],
    ["host:display_dpr_resample", hostCov, hostSource, "sendDisplayIfChanged();\n        watchDPR(signal);", "function watchDPR(signal) {", "sendDisplayIfChanged();"],
    ["host:display_pageshow_resample", hostCov, hostSource, "sendControl(encodePageLifecycle(LIFECYCLE_RESUME, visible, recoveryEpoch));\n        sendDisplayIfChanged();", "function bindWindowInputs(signal) {", "sendDisplayIfChanged();"],
    ["host:display_visible_resample", hostCov, hostSource, "sendLocaleIfChanged();\n            sendDisplayIfChanged();", "function bindInputs() {", "sendDisplayIfChanged();"],
    ["host:display_detach_clear", hostCov, hostSource, "displayMediaQueries = [];", "function detachInputs() {"],
    ["worker:display_valid_header_fail", workerCov, workerSource, "if ((u8[1] & ~DISPLAY_FLAGS_VALID_MASK) !== 0 || u8[2] > MAX_COLOR_GAMUT || u8[3] !== 0) {\n    return false;", "function isValidDisplayPacket(u8) {", "return false;"],
    ["worker:display_valid_dims", workerCov, workerSource, "return isFiniteRange(screenW, 0, MAX_LOGICAL) && isFiniteRange(screenH, 0, MAX_LOGICAL);", "function isValidDisplayPacket(u8) {"],
    ["worker:display_batch_validate", workerCov, workerSource, "case MSG_DISPLAY:\n      return u8.byteLength - pos >= DISPLAY_PAYLOAD_SIZE &&", "function validateOneMessageSize(u8, pos) {"],
    ["worker:display_enqueue_slot", workerCov, workerSource, "pendingDisplay = u8.slice();", "function enqueueMessage(buf) {"],
    ["worker:display_drain_slot", workerCov, workerSource, "if (pendingDisplay !== null) {\n          const next = pendingDisplay;", "function drainInbox() {", "const next = pendingDisplay;"],
    ["worker:display_clear_inbox", workerCov, workerSource, "pendingDisplay = null;", "function clearInbox() {"],

    // OpenURL protocol & independent relay bar checks (D3612 precise coverage).
    ["host:openurl_validate_control_reject", hostCov, hostSource, "if (cp < 0x20 || (cp >= 0x7f && cp <= 0x9f)) return true;", "function hasOpenURLControlChars(str) {", "return true;"],
    ["host:openurl_validate_bad_percent", hostCov, hostSource, "if (i + 2 >= str.length || !isASCIIHexChar(str.charCodeAt(i + 1)) || !isASCIIHexChar(str.charCodeAt(i + 2))) {\n      return true;", "function hasInvalidPercentEscape(str) {", "return true;"],
    ["host:openurl_validate_authority_port", hostCov, hostSource, "return colonIdx < 0 || parseStrictPortJS(hostPort.slice(colonIdx + 1));", "function hasValidOpenURLAuthorityPort(authority) {"],
    ["host:openurl_validate_http_ok", hostCov, hostSource, "if (authority === \"\" || authority.includes(\"\\\\\") || !hasValidOpenURLAuthorityPort(authority)) {\n      return null;\n    }\n    return { href: parsed.href, protocol };", "export function validateHostOpenURL(raw) {", "return { href: parsed.href, protocol };"],
    ["host:openurl_validate_opaque_ok", hostCov, hostSource, "if (rest.startsWith(\"/\") || parsed.pathname.trim() === \"\") {\n    return null;\n  }\n  return { href: parsed.href, protocol };", "export function validateHostOpenURL(raw) {", "return { href: parsed.href, protocol };"],
    ["host:openurl_validate_opaque_reject", hostCov, hostSource, "if (rest.startsWith(\"/\") || parsed.pathname.trim() === \"\") {\n    return null;\n  }", "export function validateHostOpenURL(raw) {", "return null;"],
    ["host:openurl_direct_win_open", hostCov, hostSource, "win.open(validated.href, \"_blank\", \"noopener,noreferrer\");", "function openValidatedURLDirect(validated) {"],
    ["host:openurl_direct_win_open_catch", hostCov, hostSource, "} catch {\n        return OPEN_URL_ERR_UNAVAILABLE;\n      }\n    }", "function openValidatedURLDirect(validated) {", "return OPEN_URL_ERR_UNAVAILABLE;"],
    ["host:openurl_direct_anchor_click", hostCov, hostSource, "link.click();\n      return OPEN_URL_ERR_NONE;", "function openValidatedURLDirect(validated) {"],
    ["host:openurl_direct_anchor_catch", hostCov, hostSource, "} catch {\n      return OPEN_URL_ERR_UNAVAILABLE;\n    } finally {", "function openValidatedURLDirect(validated) {", "return OPEN_URL_ERR_UNAVAILABLE;"],
    ["host:openurl_relay_no_parent_reject", hostCov, hostSource, "if (!parent || typeof parent.appendChild !== \"function\") {\n      ctrl.abort();\n      settleOpenURLItem(item, OPEN_URL_ERR_UNAVAILABLE);\n      return;\n    }", "function mountOpenURLRelay(item) {", "settleOpenURLItem(item, OPEN_URL_ERR_UNAVAILABLE);"],
    ["host:openurl_relay_append_catch", hostCov, hostSource, "try {\n      parent.appendChild(bar);\n    } catch {\n      ctrl.abort();\n      settleOpenURLItem(item, OPEN_URL_ERR_UNAVAILABLE);\n      return;\n    }", "function mountOpenURLRelay(item) {", "settleOpenURLItem(item, OPEN_URL_ERR_UNAVAILABLE);"],
    ["host:openurl_relay_mount", hostCov, hostSource, "openURLRelay = state;", "function mountOpenURLRelay(item) {"],
    ["host:openurl_relay_link_click", hostCov, hostSource, "settleOpenURLItem(state, OPEN_URL_ERR_NONE);", "function mountOpenURLRelay(item) {"],
    ["host:openurl_relay_cancel_click", hostCov, hostSource, "dismissOpenURLRelay(OPEN_URL_ERR_ABORTED, true);", "function mountOpenURLRelay(item) {"],
    ["host:openurl_relay_escape_dismiss", hostCov, hostSource, "dismissOpenURLRelay(OPEN_URL_ERR_ABORTED, true);", "function handleKeyDown(ev) {"],
    ["host:openurl_stale_epoch_drop", hostCov, hostSource, "if (msg.epoch !== recoveryEpoch) return;", "function handleOpenURL(msg) {", "return;"],
    ["host:openurl_duplicate_reqid_drop", hostCov, hostSource, "if (msg.reqID <= lastOpenURLReqID) return;", "function handleOpenURL(msg) {", "return;"],
    ["host:openurl_relay_queue_push", hostCov, hostSource, "openURLRelayQueue.push(item);", "function handleOpenURL(msg) {"],
    ["host:openurl_relay_cap_reject", hostCov, hostSource, "if (pendingTotal >= MAX_OPEN_URL_PENDING) {\n      replyOpenURL(msg.reqID, OPEN_URL_ERR_UNAVAILABLE);", "function handleOpenURL(msg) {", "replyOpenURL(msg.reqID, OPEN_URL_ERR_UNAVAILABLE);"],
    ["host:openurl_cancel_active", hostCov, hostSource, "if (openURLRelay && openURLRelay.reqID === reqID) {\n      dismissOpenURLRelay(OPEN_URL_ERR_ABORTED, true);", "function handleCancelOpenURL(reqID) {", "dismissOpenURLRelay(OPEN_URL_ERR_ABORTED, true);"],
    ["host:openurl_cancel_queued", hostCov, hostSource, "const [removed] = openURLRelayQueue.splice(i, 1);", "function handleCancelOpenURL(reqID) {"],
    ["host:openurl_suspend_abort", hostCov, hostSource, "abortAllOpenURLOnSuspend();", "function bindWindowInputs(signal) {"],
    ["host:openurl_unmount_reclaim_observe", hostCov, hostSource, "focusArbiter.runFocusTxn(\"unmountOpenURLRelay\", (txn) => {\n        txn.claimApp();", "function unmountOpenURLRelay(restoreFocus, reclaimIfInside = false) {", "txn.claimApp();"],
    ["host:openurl_dom_focus_observed", hostCov, hostSource, "openURLRelay.hadFocus = true;", "onDOMFocusObserved: (el, ev) => {"],
    ["host:openurl_release_sync_finalize", hostCov, hostSource, "releaseAllOpenURLResourcesSync();", "function finalize(code, errorMsg) {"],
    ["host:openurl_release_sync_fatal", hostCov, hostSource, "releaseAllOpenURLResourcesSync();", "function mountFatal(title, message) {"],
    ["host:openurl_release_sync_unload", hostCov, hostSource, "releaseAllOpenURLResourcesSync();", "function bindWindowInputs(signal) {"],
    ["worker:openurl_set_handler", workerCov, workerSource, "openURLHandler = typeof fn === \"function\" ? fn : null;", "setOpenURLHandler(fn) {"],
    ["worker:openurl_post", workerCov, workerSource, "post({ type: \"openURL\", reqID, url, epoch });", "openURL(reqID, url, epoch) {"],
    ["worker:openurl_cancel_post", workerCov, workerSource, "post({ type: \"cancelOpenURL\", reqID });", "cancelOpenURL(reqID) {"],
    ["worker:openurl_result_dispatch", workerCov, workerSource, "openURLHandler({ type: \"openURLResult\", reqID: data.reqID, errCode: data.errCode });", "function enqueueStructuredMessage(data) {"],
    ["worker:openurl_local_stop_clear", workerCov, workerSource, "openURLHandler = null;", "function localStop() {"],
    ["worker:openurl_terminal_clear", workerCov, workerSource, "openURLHandler = null;", "function finishTerminal(code, errMsg) {"],
  ];

  for (const [label, cov, src, snippet, scopeAnchor, innerTarget] of checks) {
    const count = assertHit(cov, src, label, snippet, scopeAnchor, innerTarget ?? null);
    console.log(`COVER_HIT ${label} count=${count}`);
  }

  testRealTimerSubprocess();
  console.log("ALL JS RUNTIME & D3612 COVERAGE ASSERTIONS PASSED");
}

main().catch((err) => {
  console.error(err);
  process.exit(1);
});
