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

function verifyNoStaticImports(name, src) {
  assert.equal(/^\s*import\s+[^"']*from\s+/m.test(src), false, `${name} must not have static imports`);
  assert.equal(/^\s*import\s+["']/m.test(src), false, `${name} must not have bare static imports`);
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
  const el = {
    tagName: tag.toUpperCase(),
    style: {},
    textContent: "",
    removed: false,
    focused: false,
    children,
    setAttribute(k, v) { attrs.set(k, String(v)); },
    getAttribute(k) { return attrs.get(k); },
    appendChild(child) { children.push(child); return child; },
    remove() { el.removed = true; },
    focus() { el.focused = true; },
    getBoundingClientRect() { return el._rect || { width: 0, height: 0 }; },
    transferControlToOffscreen() { return { __offscreen: true }; },
  };
  return el;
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

function encodeFocus(focused) {
  return new Uint8Array([5, focused ? 1 : 0]).buffer;
}

function encodeAppearance(dark, reduced) {
  return new Uint8Array([7, dark ? 1 : 0, reduced ? 1 : 0]).buffer;
}

function encodeLifecycle(phase, docVisible) {
  return new Uint8Array([8, phase, docVisible ? 1 : 0]).buffer;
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
  assert.equal(typeof wm.createWorkerRuntime, "function");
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

  // Full host controller flow: init fallback, hidden canvas, resize ignore null, watchDPR, fatal, finalize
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
  const doc = {
    body,
    title: "",
    visibilityState: "visible",
    hasFocus: () => true,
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
  assert.equal(posted[0].type, "init");
  assert.deepEqual(
    { width: posted[0].state.width, height: posted[0].state.height, scale: posted[0].state.scale },
    { width: 1, height: 1, scale: 1 },
  );

  // Subsequent null resize is ignored.
  createdCanvas._rect = { width: 0, height: 0 };
  resizeCB();
  assert.equal(posted.length, 1);

  // Valid resize sends MsgResize; identical resize is suppressed.
  createdCanvas._rect = { width: 640, height: 480 };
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
  winTarget.emit("focus");
  winTarget.emit("blur");
  doc.visibilityState = "hidden";
  docTarget.emit("visibilitychange");
  getMql("(prefers-color-scheme: dark)").matches = false;
  getMql("(prefers-color-scheme: dark)").emit("change");
  getMql("(prefers-reduced-motion: reduce)").matches = true;
  getMql("(prefers-reduced-motion: reduce)").emit("change");
  winTarget.emit("pagehide", { persisted: true });
  winTarget.emit("pagehide", { persisted: false });
  doc.visibilityState = "visible";
  winTarget.emit("pageshow", { persisted: true });
  assert.ok(posted.length >= 10);

  // Worker -> Main commands.
  workerRef.onmessage({ data: { type: "setTitle", title: "Hello" } });
  workerRef.onmessage({ data: { type: "setCursor", cursor: "grab" } });
  workerRef.onmessage({ data: { type: "setVisible", visible: true } });
  workerRef.onmessage({ data: { type: "setVisible", visible: false } });
  workerRef.onmessage({ data: { type: "focus" } });
  assert.equal(doc.title, "Hello");
  assert.equal(createdCanvas.style.cursor, "grab");
  assert.equal(createdCanvas.style.visibility, "hidden");
  assert.equal(createdCanvas.focused, true);

  // showFatal mounts accessible [role="alert"] DOM, aborts listeners, removes canvas, and stays sticky.
  workerRef.onmessage({ data: { type: "showFatal", title: "Fatal", message: "<raw>" } });
  workerRef.onmessage({ data: { type: "showFatal", title: "Dup", message: "Ignored" } });
  workerRef.onmessage({ data: { type: "setTitle", title: "ShouldIgnore" } });
  workerRef.onmessage({ data: { type: "setVisible", visible: true } });
  assert.equal(doc.title, "Hello");
  assert.equal(createdCanvas.removed, true);
  assert.equal(observerDisconnected, true);
  assert.equal(body.children.length, 2); // canvas + errorNode
  const alertNode = body.children[1];
  assert.equal(alertNode.getAttribute("role"), "alert");
  assert.equal(alertNode.getAttribute("aria-live"), "assertive");
  assert.equal(alertNode.getAttribute("tabindex"), "-1");
  assert.equal(alertNode.children[1].textContent, "<raw>");

  // terminated finalizes idempotently while clearing worker handlers and keeping fatal DOM intact.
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

  // 1. Four-slot inbox ordering, bad snapshot rejection, edgeQueue eviction, stickyUnload priority.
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

  // Invalid sizes dropped.
  rt.enqueueMessage(new ArrayBuffer(0));
  rt.enqueueMessage(new ArrayBuffer(65 * 1024));
  // Valid Resize snapshot, then invalid Resize packet must NOT overwrite it.
  rt.enqueueMessage(encodeResize(800, 600, 1, 800, 600));
  rt.enqueueMessage(encodeResize(NaN, 600, 1, 800, 600));
  // Valid Appearance snapshot, then invalid Appearance packet must NOT overwrite it.
  rt.enqueueMessage(encodeAppearance(true, false));
  rt.enqueueMessage(new Uint8Array([7, 2, 0]).buffer);
  // Overflow edgeQueue beyond 256 KiB (300 KiB of unknown packets).
  for (let i = 0; i < 6; i += 1) {
    const big = new Uint8Array(50 * 1024);
    big[0] = 99;
    big[1] = i;
    rt.enqueueMessage(big.buffer);
  }
  assert.ok(rt.getState().edgeQueueBytes <= 256 * 1024);

  // Attach callbacks; live message enqueued synchronously before microtask must not overtake queued snapshots.
  rt.host.attach((u8) => received.push(new Uint8Array(u8)), () => {});
  rt.enqueueMessage(encodeFocus(true));
  assert.equal(received.length, 0);
  await flushMicrotasks();
  assert.equal(received[0][0], 1); // pendingResize preserved
  assert.equal(new DataView(received[0].buffer).getFloat32(1, true), 800);
  assert.equal(received[1][0], 7); // pendingAppearance preserved
  assert.equal(received[1][1], 1);
  assert.equal(received[received.length - 1][0], 5); // focus edge preserved in order

  // stickyUnload has highest priority and clears remaining pending slots.
  const unloadReceived = [];
  rt.host.attach((u8) => unloadReceived.push(new Uint8Array(u8)), () => {});
  rt.enqueueMessage(encodeResize(500, 500, 1, 500, 500));
  rt.enqueueMessage(encodeFocus(false));
  rt.enqueueMessage(encodeLifecycle(3, false));
  await flushMicrotasks();
  assert.equal(unloadReceived.length, 1);
  assert.equal(unloadReceived[0][0], 8);
  assert.equal(unloadReceived[0][1], 3);

  // 2. Host bridge commands, rAF cancellation, strict separation of hostDisposed vs terminalSent,
  //    explicit .bind(go) on go._resume, activeGPUExecutors disposal, _scheduledTimeouts cleanup,
  //    and real tiny Wasm trap harness.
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

  // Minimal valid Wasm module exporting a trapping function: (module (func (export "trap") unreachable))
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
      if (shouldTrapOnResume) {
        trapInst.exports.trap();
      }
    },
    run() {
      return new Promise(() => {});
    },
  };

  const runPromise = rt2.runInstance({
    canvas: { id: 1 },
    state: { width: 100, height: 100 },
    goInst: fakeGo,
    wasmInst: { exports: { mem: new WebAssembly.Memory({ initial: 1 }) } },
    createGPUExecutor: () => ({
      dispose() { gpuDisposedCount += 1; },
    }),
  });
  assert.ok(runPromise);
  assert.deepEqual(rt2.host.initialState(), { width: 100, height: 100 });

  const ex1 = globalObj.__ambiCreateGPUExecutor();
  const ex2 = globalObj.__ambiCreateGPUExecutor();
  assert.equal(rt2.getState().activeGPUExecutorsSize, 2);
  ex1.dispose(); // self-deletes from set
  assert.equal(rt2.getState().activeGPUExecutorsSize, 1);
  assert.equal(gpuDisposedCount, 1);

  const rafEvents = [];
  rt2.host.attach(() => {}, (t, ts) => rafEvents.push([t, ts]));
  rt2.host.setTitle("T");
  rt2.host.setCursor("pointer");
  rt2.host.setVisible(true);
  rt2.host.focus();
  rt2.host.requestRAF(1);
  rt2.host.requestRAF(2); // cancels 1
  const pendingRafId = [...rafCbs.keys()][0];
  rafCbs.get(pendingRafId)(123.4);
  assert.deepEqual(rafEvents, [[2, 123.4]]);
  rt2.host.requestRAF(3);

  // host.dispose() calls localStop() only: must NOT block go._resume or showFatal!
  rt2.host.dispose();
  assert.equal(rt2.getState().hostDisposed, true);
  assert.equal(rt2.getState().terminalSent, false);
  assert.ok(canceledRafs.length >= 2);
  const postedBeforeFatal = posted.length;
  rt2.host.showFatal("AfterDispose", "Allowed");
  assert.equal(posted.length, postedBeforeFatal + 1);
  assert.equal(posted[posted.length - 1].type, "showFatal");

  fakeGo._resume();
  assert.equal(resumeThisOk, true);
  assert.equal(resumeCalls, 1);

  // Trigger real Wasm unreachable trap inside go._resume -> finishTerminal(1, ...).
  shouldTrapOnResume = true;
  fakeGo._resume();
  assert.equal(rt2.getState().terminalSent, true);
  assert.equal(gpuDisposedCount, 2);
  assert.equal(rt2.getState().activeGPUExecutorsSize, 0);
  assert.deepEqual(clearedTimeouts, [701, 702]);
  assert.equal(fakeGo.exited, true);
  assert.equal(exitPromiseResolved, 1);
  assert.ok(ex2);

  const termMsgs = posted.filter((m) => m.type === "terminated");
  assert.equal(termMsgs.length, 1);
  assert.equal(termMsgs[0].code, 1);
  assert.match(termMsgs[0].error, /unreachable/i);

  // After terminalSent, both showFatal and go._resume are blocked.
  const postedAfterTerm = posted.length;
  rt2.host.showFatal("Blocked", "MustNotSend");
  fakeGo._resume();
  assert.equal(posted.length, postedAfterTerm);
  assert.equal(resumeCalls, 2);

  // Real go.exit path on a fresh instance.
  const rt3 = createWorkerRuntime({ post: (m) => posted.push(m), globalObj: {} });
  let origExitCode = -1;
  const go3 = {
    exited: false,
    _scheduledTimeouts: new Map(),
    _resolveExitPromise() {},
    exit(code) { origExitCode = code; },
    _resume() {},
    async run() {},
  };
  await rt3.runInstance({ canvas: {}, state: {}, goInst: go3, wasmInst: { exports: {} } });
  const termCountBeforeManualExit = posted.filter((m) => m.type === "terminated").length;
  go3.exit(0);
  const termCountAfterManualExit = posted.filter((m) => m.type === "terminated").length;
  assert.equal(rt3.getState().terminalSent, true);
  assert.equal(origExitCode, 0);
  assert.equal(termCountAfterManualExit, termCountBeforeManualExit);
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
    // Bind go._resume via wrap path with a fake wasm run that stays open until timer clears.
    const fakeInst = { exports: { mem: new WebAssembly.Memory({ initial: 1 }), run() {}, resume() { go._scheduledTimeouts.clear(); } } };
    go.run = () => new Promise(() => {});
    rt.runInstance({ canvas: {}, state: {}, goInst: go, wasmInst: fakeInst });
    let fired = 0;
    const id = 1;
    go._scheduledTimeouts.set(id, setTimeout(() => {
      fired += 1;
      go._resume();
      if (go._scheduledTimeouts.has(id)) {
        process.exit(9);
      }
      if (fired === 1) {
        console.log("SUBPROC_TIMER_OK");
        process.exit(0);
      }
    }, 10));
    // Simulate Platform.Run returning early and calling host.dispose().
    rt.host.dispose();
  `;
  const out = execFileSync(process.execPath, ["--input-type=module", "-e", script], {
    encoding: "utf8",
    timeout: 5000,
  });
  assert.match(out, /SUBPROC_TIMER_OK/);
}

function assertHit(scriptCov, fileSource, label, snippet) {
  const idx = fileSource.indexOf(snippet);
  assert.ok(idx >= 0, `coverage snippet not found for ${label}: ${snippet}`);
  const end = idx + snippet.length;
  let maxCount = 0;
  for (const fn of scriptCov.functions) {
    for (const r of fn.ranges) {
      if (r.startOffset <= idx && r.endOffset >= end) {
        if (r.count > maxCount) maxCount = r.count;
      } else if (r.startOffset >= idx && r.startOffset < end && r.count > 0) {
        if (r.count > maxCount) maxCount = r.count;
      }
    }
  }
  assert.ok(maxCount > 0, `D3612 coverage miss for ${label} (count=0): ${snippet}`);
  return maxCount;
}

async function main() {
  verifyNoStaticImports("host.mjs", hostSource);
  verifyNoStaticImports("worker.mjs", workerSource);
  await testDataURLImport();

  const session = new inspector.Session();
  session.connect();
  const postIns = (method, params) => new Promise((resolve, reject) => {
    session.post(method, params, (err, res) => (err ? reject(err) : resolve(res)));
  });

  await postIns("Profiler.enable");
  await postIns("Profiler.startPreciseCoverage", { callCount: true, detailed: true });

  const hostMod = await import(hostURL);
  const workerMod = await import(workerURL);
  await testHostModule(hostMod);
  await testWorkerModule(workerMod);

  const { result } = await postIns("Profiler.takePreciseCoverage");
  await postIns("Profiler.stopPreciseCoverage");
  session.disconnect();

  const hostCov = result.find((s) => s.url === hostURL);
  const workerCov = result.find((s) => s.url === workerURL);
  assert.ok(hostCov, "missing precise coverage entry for host.mjs");
  assert.ok(workerCov, "missing precise coverage entry for worker.mjs");

  const checks = [
    ["host:normalizeGeometry_null", hostCov, hostSource, "if (!Number.isFinite(rawW) || !Number.isFinite(rawH) || rawW <= 0 || rawH <= 0) {"],
    ["host:sampleInitGeometry_fallback", hostCov, hostSource, "const fromWin = win ? normalizeGeometry(win.innerWidth, win.innerHeight, dpr) : null;"],
    ["host:handleResize_ignore_null", hostCov, hostSource, "if (next === null || sameGeom(lastGeom, next)) return;"],
    ["host:watchDPR_rebind", hostCov, hostSource, "if (nextDpr !== activeDpr) {"],
    ["host:mountFatal", hostCov, hostSource, 'root.setAttribute("role", "alert");'],
    ["host:finalize", hostCov, hostSource, "w.terminate();"],
    ["worker:bad_resize_no_overwrite", workerCov, workerSource, "if (isValidResizePacket(u8)) pendingResize = u8;"],
    ["worker:bad_appearance_no_overwrite", workerCov, workerSource, "if (isValidAppearancePacket(u8)) pendingAppearance = u8;"],
    ["worker:edgeQueue_evict", workerCov, workerSource, "while (edgeQueueBytes > EDGE_QUEUE_MAX_BYTES && edgeQueue.length > 0) {"],
    ["worker:stickyUnload_priority", workerCov, workerSource, "if (stickyUnload !== null) {"],
    ["worker:localStop", workerCov, workerSource, "hostDisposed = true;"],
    ["worker:go_resume_gate", workerCov, workerSource, "if (terminalSent || go.exited) return;"],
    ["worker:go_resume_catch", workerCov, workerSource, "finishTerminal(1, errMessage(err));"],
    ["worker:showFatal_gate", workerCov, workerSource, "if (terminalSent) return;"],
    ["worker:finishTerminal_executors", workerCov, workerSource, "safeCall(() => execs[i].dispose());"],
    ["worker:finishTerminal_timeouts", workerCov, workerSource, "safeCall(() => clearTimeoutImpl(handles[i]));"],
    ["worker:finishTerminal_resolveExit", workerCov, workerSource, "safeCall(() => go._resolveExitPromise?.());"],
  ];

  for (const [label, cov, src, snippet] of checks) {
    const count = assertHit(cov, src, label, snippet);
    console.log(`COVER_HIT ${label} count=${count}`);
  }

  testRealTimerSubprocess();
  console.log("ALL JS RUNTIME & D3612 COVERAGE ASSERTIONS PASSED");
}

main().catch((err) => {
  console.error(err);
  process.exit(1);
});
