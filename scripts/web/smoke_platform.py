#!/usr/bin/env python3
"""End-to-end Playwright cross-browser acceptance test for ADR-084 stage 2A-1.

Runs:
  1. Chromium Session A (hardware Metal WebGPU + 1B-1 + stageInput1B2 + 5.2s idle + Quit)
  2. Chromium Session B (width=641 ShowFatalMessage error page)
  3. Chromium -tags ambi_metrics bundle (real Event.Time + FrameInfo.Target isolation)
  4. Chromium Session D (width=645 EditContext IME, FocusArbiter, Secure, multiline, 60 KiB cap)
  5. Chromium Session D (separate instance with --disable-blink-features=EditContext for real CDP textarea IME)
  6. Firefox Nightly Session C + Session D (synthetic DOM IME boundary; no CDP)
  7. WebKit Session C + Session D (synthetic DOM IME boundary; no CDP)
"""

from __future__ import annotations

import argparse
import contextlib
import hashlib
import http.client
import http.server
import io
import json
import os
import re
import shutil
import socket
import subprocess
import sys
import tempfile
import threading
import time
import traceback
from concurrent.futures import ProcessPoolExecutor
from pathlib import Path
from urllib.parse import urlparse

from playwright.sync_api import sync_playwright

sys.dont_write_bytecode = True
os.environ.setdefault("PYTHONDONTWRITEBYTECODE", "1")

REPO_ROOT = Path(__file__).resolve().parents[2]
ALLOW_SOFTWARE_GPU = os.environ.get("AMBI_WEB_ALLOW_SOFTWARE_GPU") == "1"

WORKER_PROBE_PREAMBLE = """
(() => {
  const __probe = {
    rafCalls: 0,
    timeoutCalls: 0,
    intervalCalls: 0,
    pendingRaf: new Set(),
    pendingTimeouts: new Set(),
    pendingIntervals: new Set(),
  };
  const origRAF = self.requestAnimationFrame ? self.requestAnimationFrame.bind(self) : null;
  const origCAF = self.cancelAnimationFrame ? self.cancelAnimationFrame.bind(self) : null;
  if (origRAF) {
    self.requestAnimationFrame = (cb) => {
      __probe.rafCalls += 1;
      const id = origRAF((ts) => {
        __probe.pendingRaf.delete(id);
        cb(ts);
      });
      __probe.pendingRaf.add(id);
      return id;
    };
  }
  if (origCAF) {
    self.cancelAnimationFrame = (id) => {
      __probe.pendingRaf.delete(id);
      return origCAF(id);
    };
  }
  const origST = self.setTimeout.bind(self);
  const origCT = self.clearTimeout.bind(self);
  const timeoutMeta = new Map();
  self.setTimeout = (fn, delay, ...args) => {
    __probe.timeoutCalls += 1;
    const token = origST((...a) => {
      __probe.pendingTimeouts.delete(token);
      timeoutMeta.delete(token);
      if (typeof fn === "function") fn(...a);
    }, delay, ...args);
    __probe.pendingTimeouts.add(token);
    timeoutMeta.set(token, { delay, stack: String(new Error().stack || "").split("\\n").slice(1, 5).join(" | ") });
    return token;
  };
  self.clearTimeout = (id) => {
    __probe.pendingTimeouts.delete(id);
    timeoutMeta.delete(id);
    return origCT(id);
  };
  const origSI = self.setInterval.bind(self);
  const origCI = self.clearInterval.bind(self);
  self.setInterval = (fn, delay, ...args) => {
    __probe.intervalCalls += 1;
    const id = origSI(fn, delay, ...args);
    __probe.pendingIntervals.add(id);
    return id;
  };
  self.clearInterval = (id) => {
    __probe.pendingIntervals.delete(id);
    return origCI(id);
  };
  const snapshot = () => ({
    rafCalls: __probe.rafCalls,
    timeoutCalls: __probe.timeoutCalls,
    intervalCalls: __probe.intervalCalls,
    pendingRaf: __probe.pendingRaf.size,
    pendingTimeouts: __probe.pendingTimeouts.size,
    pendingIntervals: __probe.pendingIntervals.size,
    pendingTimeoutMeta: Array.from(timeoutMeta.values()),
  });
  self.addEventListener("message", (ev) => {
    const d = ev && ev.data;
    if (!d || typeof d !== "object" || !d.__probeCmd) return;
    ev.stopImmediatePropagation();
    if (d.__probeCmd === "stats") {
      self.postMessage({ type: "__probe_stats__", stats: snapshot() });
      return;
    }
    if (d.__probeCmd === "positiveControl") {
      const t = self.setTimeout(() => {}, 10);
      const iv = self.setInterval(() => {}, 50);
      self.clearInterval(iv);
      if (origRAF) {
        const r = self.requestAnimationFrame(() => {});
        self.cancelAnimationFrame(r);
      }
      self.clearTimeout(t);
      self.postMessage({ type: "__probe_stats__", stats: snapshot() });
    }
  });
})();
"""

MAIN_PROBE_INIT = """
(() => {
  window.__supportsLongTask = Boolean(
    typeof PerformanceObserver !== "undefined" &&
    Array.isArray(PerformanceObserver.supportedEntryTypes) &&
    PerformanceObserver.supportedEntryTypes.includes("longtask")
  );
  window.__longTasks = 0;
  if (window.__supportsLongTask) {
    try {
      const po = new PerformanceObserver((list) => {
        window.__longTasks += list.getEntries().length;
      });
      po.observe({ type: "longtask", buffered: true });
    } catch {
      window.__supportsLongTask = false;
    }
  }
  window.__mainStallProbe = (() => {
    let timer = null;
    let running = false;
    let last = 0;
    let threshold = 70;
    let stalls = 0;
    let maxLagMs = 0;
    function tick() {
      if (!running) return;
      const now = performance.now();
      const lag = now - last - 10;
      if (lag > maxLagMs) maxLagMs = lag;
      if (lag >= threshold) stalls += 1;
      last = now;
      timer = setTimeout(tick, 10);
    }
    return {
      start(ms = 70) {
        this.stop();
        threshold = ms;
        stalls = 0;
        maxLagMs = 0;
        running = true;
        last = performance.now();
        timer = setTimeout(tick, 10);
      },
      stop() {
        running = false;
        if (timer !== null) {
          clearTimeout(timer);
          timer = null;
        }
        return { stalls, maxLagMs: Math.round(maxLagMs * 100) / 100 };
      },
      isRunning() {
        return running;
      },
    };
  })();

  window.__workerStats = null;
  window.__activeWorker = null;
  window.__terminatedEvents = [];
  window.__workerTerminateCalls = 0;
  window.__focusEvents = [];
  window.__visEvents = [];
  window.__keyDefaults = [];
  window.__mouseDefaults = [];
  window.addEventListener("blur", (ev) => window.__focusEvents.push(["blur", document.hasFocus(), Boolean(ev.isTrusted)]));
  window.addEventListener("focus", (ev) => window.__focusEvents.push(["focus", document.hasFocus(), Boolean(ev.isTrusted)]));
  document.addEventListener("visibilitychange", (ev) => window.__visEvents.push([document.visibilityState, Boolean(ev.isTrusted)]));
  window.addEventListener("keydown", (ev) => {
    setTimeout(() => {
      window.__keyDefaults.push({ key: ev.key, code: ev.code, prevented: ev.defaultPrevented, trusted: Boolean(ev.isTrusted) });
    }, 0);
  });
  window.addEventListener("contextmenu", (ev) => {
    window.__mouseDefaults.push({ type: "contextmenu", btn: ev.button, prevented: ev.defaultPrevented });
  });
  window.addEventListener("mousedown", (ev) => {
    if (ev.button === 1 || ev.button === 3 || ev.button === 4) {
      window.__mouseDefaults.push({ type: "mousedown", btn: ev.button, prevented: ev.defaultPrevented });
    }
  });
  window.addEventListener("auxclick", (ev) => {
    if (ev.button === 1 || ev.button === 3 || ev.button === 4) {
      window.__mouseDefaults.push({ type: "auxclick", btn: ev.button, prevented: ev.defaultPrevented });
    }
  });

  const origTerminate = Worker.prototype.terminate;
  Worker.prototype.terminate = function(...args) {
    window.__workerTerminateCalls += 1;
    return origTerminate.apply(this, args);
  };

  const OrigWorker = window.Worker;
  window.Worker = function(...args) {
    const w = new OrigWorker(...args);
    window.__activeWorker = w;
    w.addEventListener("message", (ev) => {
      const d = ev && ev.data;
      if (d && d.type === "__probe_stats__") {
        window.__workerStats = d.stats;
        ev.stopImmediatePropagation();
        return;
      }
      if (d && d.type === "terminated") {
        window.__terminatedEvents.push({ code: d.code, error: d.error, workerFilesBeforeStop: d.workerFilesBeforeStop });
        console.log("PROBE_WORKER_TERMINATED code=" + d.code + " error=" + d.error + " workerFilesBeforeStop=" + d.workerFilesBeforeStop);
      }
    });
    w.addEventListener("error", (ev) => {
      console.error("PROBE_WORKER_ERROR " + (ev && ev.message ? ev.message : String(ev)));
    });
    return w;
  };
  window.Worker.prototype = OrigWorker.prototype;
})();
"""


def wait_for_marker(page, logs: list[str], marker: str, timeout_ms: int = 20000, since: int = 0) -> str:
    deadline = time.monotonic() + timeout_ms / 1000.0
    while time.monotonic() < deadline:
        for line in logs[since:]:
            if marker in line:
                return line
        page.wait_for_timeout(50)
    raise AssertionError(f"timed out waiting for marker {marker!r} (since={since}); logs={logs}")


def wait_for_js_value(page, expr: str, expected, label: str, desc: str, timeout_ms: int = 5000, poll_ms: int = 25):
    deadline = time.monotonic() + timeout_ms / 1000.0
    last = None
    while True:
        last = page.evaluate(expr)
        if last == expected:
            return last
        if time.monotonic() >= deadline:
            raise AssertionError(f"[{label}] timed out waiting for {desc}: expected={expected!r}, last={last!r}")
        page.wait_for_timeout(poll_ms)


def wait_for_js_predicate(page, expr: str, pred, label: str, desc: str, timeout_ms: int = 5000, poll_ms: int = 25):
    deadline = time.monotonic() + timeout_ms / 1000.0
    last = None
    while True:
        last = page.evaluate(expr)
        if pred(last):
            return last
        if time.monotonic() >= deadline:
            raise AssertionError(f"[{label}] timed out waiting for {desc}: last={last!r}")
        page.wait_for_timeout(poll_ms)


def wait_for_terminated(page, timeout_ms: int = 10000) -> tuple[list[dict], int]:
    deadline = time.monotonic() + timeout_ms / 1000.0
    while time.monotonic() < deadline:
        events = page.evaluate("() => window.__terminatedEvents")
        calls = page.evaluate("() => window.__workerTerminateCalls")
        if events and calls >= 1:
            return events, calls
        page.wait_for_timeout(25)
    events = page.evaluate("() => window.__terminatedEvents")
    calls = page.evaluate("() => window.__workerTerminateCalls")
    raise AssertionError(f"timed out waiting for terminated + worker.terminate(); events={events} calls={calls}")


def request_worker_stats(page, cmd: str = "stats") -> dict:
    page.evaluate("window.__workerStats = null")
    page.evaluate(f"window.__activeWorker.postMessage({{ __probeCmd: {cmd!r} }})")
    deadline = time.monotonic() + 5.0
    while time.monotonic() < deadline:
        stats = page.evaluate("window.__workerStats")
        if stats is not None:
            return stats
        page.wait_for_timeout(20)
    raise AssertionError(f"timed out waiting for worker probe response ({cmd})")


def build_ambi_web_and_bundles(tmp: Path) -> tuple[Path, Path, Path]:
    bin_path = tmp / "ambi-web"
    bundle_dir = tmp / "dist"
    metrics_wasm = tmp / "smoke_metrics.wasm"
    metrics_dir = tmp / "dist-metrics"
    subprocess.check_call(
        ["go", "build", "-o", str(bin_path), "./internal/cmd/ambi-web"],
        cwd=str(REPO_ROOT),
    )
    subprocess.check_call(
        [
            str(bin_path),
            "build",
            "-pkg", "./internal/cmd/web-platform-smoke",
            "-out", str(bundle_dir),
            "-title", "ADR-084 1B-2 Smoke",
        ],
        cwd=str(REPO_ROOT),
    )
    env = os.environ.copy()
    env["GOOS"] = "js"
    env["GOARCH"] = "wasm"
    subprocess.check_call(
        ["go", "build", "-tags", "ambi_metrics", "-o", str(metrics_wasm), "./internal/cmd/web-platform-smoke"],
        cwd=str(REPO_ROOT),
        env=env,
    )
    subprocess.check_call(
        [
            str(bin_path),
            "build",
            "-wasm", str(metrics_wasm),
            "-out", str(metrics_dir),
            "-title", "ADR-084 1B-2 Metrics Smoke",
        ],
        cwd=str(REPO_ROOT),
    )
    return bin_path, bundle_dir, metrics_dir


def start_server(bin_path: Path, bundle_dir: Path) -> tuple[subprocess.Popen, str]:
    proc = subprocess.Popen(
        [str(bin_path), "serve", "-dir", str(bundle_dir), "-addr", "127.0.0.1:0"],
        stdout=subprocess.PIPE,
        stderr=subprocess.PIPE,
        text=True,
        cwd=str(REPO_ROOT),
    )
    assert proc.stdout is not None
    line = proc.stdout.readline().strip()
    if not line.startswith("AMBI_WEB_URL="):
        stderr = proc.stderr.read() if proc.stderr else ""
        proc.kill()
        raise RuntimeError(f"ambi-web serve failed to report URL: {line!r} stderr={stderr!r}")
    return proc, line.split("=", 1)[1]


def install_routes(context, allowed_host: str, blocked_urls: list[str], inject_worker_probe: bool) -> None:
    def handle_route(route):
        url = route.request.url
        parsed = urlparse(url)
        if parsed.scheme in ("http", "https", "ws", "wss") and parsed.hostname != allowed_host:
            blocked_urls.append(url)
            route.abort()
            return
        if parsed.hostname == allowed_host and parsed.path == "/openurl-target.html":
            body = (
                "<!doctype html><html><head><meta charset='utf-8'><title>OpenURL Target</title></head>"
                "<body id='openurl-target'><span id='openurl-target-text'>OPENURL_TARGET_OK</span>"
                "<script>window.__openerNull = (window.opener === null);</script>"
                "</body></html>"
            )
            route.fulfill(
                status=200,
                headers={"content-type": "text/html; charset=utf-8", "cache-control": "no-store"},
                body=body,
            )
            return
        if parsed.hostname == allowed_host and parsed.path == "/host-webview-child.html":
            body = (
                "<!doctype html><html><head><meta charset='utf-8'></head>"
                "<body style='margin:0;background:#eef'>"
                "<input id='child-input' value='child-ready' />"
                "<script>"
                "window.addEventListener('message', (ev) => {"
                "  if (ev.source === window.parent && ev.origin === window.location.origin) {"
                "    if (ev.data === 'trigger-hide') { window.parent.postMessage('cmd:hide', window.location.origin); return; }"
                "    if (ev.data === 'trigger-modal') { window.parent.postMessage('cmd:modal', window.location.origin); return; }"
                "    window.parent.postMessage('echo:' + ev.data, window.location.origin);"
                "  }"
                "});"
                "</script></body></html>"
            )
            route.fulfill(
                status=200,
                headers={"content-type": "text/html; charset=utf-8", "cache-control": "no-store"},
                body=body,
            )
            return
        if inject_worker_probe and parsed.path.endswith("/worker.mjs"):
            resp = route.fetch()
            body = resp.text()
            headers = dict(resp.headers)
            headers["content-type"] = "text/javascript; charset=utf-8"
            headers["cache-control"] = "no-store"
            headers.pop("content-length", None)
            route.fulfill(status=resp.status, headers=headers, body=WORKER_PROBE_PREAMBLE + "\n" + body)
            return
        route.continue_()

    context.route("**/*", handle_route)


def check_metrics_age(line: str, label: str) -> None:
    m = re.search(r"hasTime=(true|false) ageMs=([-0-9.]+)", line)
    assert m is not None, f"missing time metrics in {label}: {line}"
    assert m.group(1) == "true", f"expected hasTime=true in {label}: {line}"
    age = float(m.group(2))
    assert -2.0 <= age <= 60000.0, f"ageMs out of range [{-2}, 60000] in {label}: {age} ({line})"


def drive_input_1b2_stage(page, context, cdp, logs: list[str], expect_metrics: bool) -> None:
    wait_for_marker(page, logs, "SMOKE_PHASE input_1b2_ready")

    # 1. Pointer down/move/up + middle/side button + contextmenu prevention.
    ptr_mark = len(logs)
    page.mouse.move(120, 140)
    page.mouse.down(button="left")
    page.mouse.move(160, 180)
    page.mouse.up(button="left")
    down_line = wait_for_marker(page, logs, "SMOKE_PTR phase=2 type=0 primary=true btn=1 btns=1 id=0", since=ptr_mark)
    up_line = wait_for_marker(page, logs, "SMOKE_PTR phase=3 type=0 primary=true btn=1 btns=0 id=0", since=ptr_mark)
    if expect_metrics:
        check_metrics_age(down_line, "ptr_down")
        check_metrics_age(up_line, "ptr_up")

    # 1b. Drag inside canvas to outside canvas and release: strictly assert Move(btns=1) < Up(btns=0) < Leave.
    drag_mark = len(logs)
    page.mouse.move(100, 100)
    page.mouse.down(button="left")
    page.mouse.move(900, 100)
    page.mouse.up(button="left")
    move_line = wait_for_marker(page, logs, "SMOKE_PTR phase=1 type=0 primary=true btn=0 btns=1 id=0", since=drag_mark)
    move_idx = logs.index(move_line, drag_mark)
    up_line = wait_for_marker(page, logs, "SMOKE_PTR phase=3 type=0 primary=true btn=1 btns=0 id=0", since=move_idx + 1)
    up_idx = logs.index(up_line, move_idx + 1)
    leave_line = wait_for_marker(page, logs, "SMOKE_PTR phase=4 type=0 primary=true btn=0 btns=0 id=0", since=up_idx + 1)
    leave_idx = logs.index(leave_line, up_idx + 1)
    assert move_idx < up_idx < leave_idx, (move_idx, up_idx, leave_idx)
    page.mouse.move(160, 180)

    page.evaluate("""() => {
      window.__mouseDefaults = [];
      const c = document.querySelector('canvas');
      c.dispatchEvent(new MouseEvent('mousedown', { button: 1, bubbles: true, cancelable: true }));
      c.dispatchEvent(new MouseEvent('auxclick', { button: 3, bubbles: true, cancelable: true }));
      c.dispatchEvent(new MouseEvent('contextmenu', { button: 2, bubbles: true, cancelable: true }));
    }""")
    mouse_defs = page.evaluate("() => window.__mouseDefaults")
    assert any(d["type"] == "mousedown" and d["btn"] == 1 and d["prevented"] for d in mouse_defs), mouse_defs
    assert any(d["type"] == "auxclick" and d["btn"] == 3 and d["prevented"] for d in mouse_defs), mouse_defs
    assert any(d["type"] == "contextmenu" and d["prevented"] for d in mouse_defs), mouse_defs

    # 2. Ordinary wheel: Precise=false, Pinch=false, parsed DY>0.
    scroll_mark = len(logs)
    page.mouse.wheel(0, 120)
    wheel_line = wait_for_marker(page, logs, "SMOKE_SCROLL phase=0 precise=false pinch=false mods=0", since=scroll_mark)
    m_dy = re.search(r"dy=([-0-9.]+)", wheel_line)
    assert m_dy is not None and float(m_dy.group(1)) > 0, f"expected dy > 0 in {wheel_line}"
    if expect_metrics:
        check_metrics_age(wheel_line, "wheel")

    # 3. Chromium CDP pinch (ctrlKey modifier WITHOUT physical Control keydown): Pinch=true, Precise=true, mods=0, magnify>0.
    pinch_mark = len(logs)
    cdp.send("Input.dispatchMouseEvent", {
        "type": "mouseWheel",
        "x": 150,
        "y": 150,
        "deltaX": 0,
        "deltaY": -100,
        "modifiers": 2,  # Ctrl
    })
    pinch_line = wait_for_marker(page, logs, "SMOKE_SCROLL phase=0 precise=true pinch=true mods=0", since=pinch_mark)
    m_mag = re.search(r"magnify=([-0-9.]+)", pinch_line)
    assert m_mag is not None and float(m_mag.group(1)) > 0, f"expected magnify > 0 in {pinch_line}"
    if expect_metrics:
        check_metrics_age(pinch_line, "pinch")

    # 4. Physical Control + wheel: ordinary Scroll with ModCtrl=2 and Precise=false.
    ctrl_wheel_mark = len(logs)
    page.keyboard.down("Control")
    page.mouse.wheel(0, 60)
    page.keyboard.up("Control")
    cw_line = wait_for_marker(page, logs, "SMOKE_SCROLL phase=0 precise=false pinch=false mods=2", since=ctrl_wheel_mark)
    if expect_metrics:
        check_metrics_age(cw_line, "ctrl_wheel")

    # 5. Keyboard: Space, Shift+A, F6 allowed, Mod+S prevented, Mod+V allowed.
    mod_key = "Meta" if sys.platform == "darwin" else "Control"
    key_mark = len(logs)
    page.evaluate("() => { window.__keyDefaults = []; }")
    page.keyboard.press("Space")
    page.keyboard.down("Shift")
    page.keyboard.press("KeyA")
    page.keyboard.up("Shift")
    page.keyboard.press("F6")
    page.keyboard.down(mod_key)
    page.keyboard.press("KeyS")
    page.keyboard.press("KeyV")
    page.keyboard.up(mod_key)

    space_line = wait_for_marker(page, logs, 'SMOKE_KEY down=true key="space" text=" "', since=key_mark)
    wait_for_marker(page, logs, 'SMOKE_TEXT text=" "', since=key_mark)
    wait_for_marker(page, logs, 'SMOKE_KEY down=true key="a" text="A"', since=key_mark)
    wait_for_marker(page, logs, 'SMOKE_TEXT text="A"', since=key_mark)
    wait_for_marker(page, logs, 'SMOKE_KEY down=true key="f6"', since=key_mark)
    if expect_metrics:
        check_metrics_age(space_line, "key_space")

    page.wait_for_timeout(50)
    key_defs = page.evaluate("() => window.__keyDefaults")
    assert any(d["key"] == " " and d["prevented"] is True for d in key_defs), f"Space not prevented: {key_defs}"
    assert any(d["key"] == "F6" and d["prevented"] is False for d in key_defs), f"F6 should be allowed: {key_defs}"
    assert any(d["code"] == "KeyS" and d["prevented"] is True for d in key_defs), f"Mod+S not prevented: {key_defs}"
    assert any(d["code"] == "KeyV" and d["prevented"] is False for d in key_defs), f"Mod+V should be allowed: {key_defs}"

    # 6. SetKeyCapture(true) via F8, wait appliedPolicyGen, verify sticky across real blur->focus, verify F6 prevented, release via F9.
    gen_before = page.evaluate("() => window.__ambiHostController.getState().appliedPolicyGen")
    page.keyboard.press("F8")
    wait_for_marker(page, logs, "SMOKE_POLICY capture=true", since=key_mark)
    page.wait_for_function(
        f"() => {{ const s = window.__ambiHostController.getState(); return s.appliedPolicyGen > {gen_before} && s.syncPolicyBits === 1; }}",
        timeout=5000,
    )
    gen_captured = page.evaluate("() => window.__ambiHostController.getState().appliedPolicyGen")

    # Blur -> Focus must actually occur before asserting sticky syncPolicyBits === 1 (A1).
    a1_focus_mark = len(logs)
    aux = context.new_page()
    aux.goto("about:blank")
    cdp.send("Emulation.setFocusEmulationEnabled", {"enabled": False})
    aux.bring_to_front()
    page.wait_for_timeout(80)
    page.bring_to_front()
    cdp.send("Emulation.setFocusEmulationEnabled", {"enabled": True})
    page.wait_for_timeout(80)
    aux.close()
    wait_for_marker(page, logs, "SMOKE_FOCUS focused=false", since=a1_focus_mark)
    wait_for_marker(page, logs, "SMOKE_FOCUS focused=true", since=a1_focus_mark)
    assert page.evaluate("() => window.__ambiHostController.getState().syncPolicyBits") == 1, "A1 failed across blur->focus"

    page.evaluate("() => { window.__keyDefaults = []; }")
    page.keyboard.press("F6")
    page.wait_for_timeout(50)
    cap_defs = page.evaluate("() => window.__keyDefaults")
    assert any(d["key"] == "F6" and d["prevented"] is True for d in cap_defs), f"F6 not captured: {cap_defs}"

    # Request one frame via F10 to assert FrameInfo.Target stays valid after input timestamps.
    frame_mark = len(logs)
    page.keyboard.press("F10")
    wait_for_marker(page, logs, "SMOKE_PHASE input_frame_target_ok targetZero=false", since=frame_mark)

    # Release key capture via F9 and transition to stageIdleThenQuit.
    page.keyboard.press("F9")
    wait_for_marker(page, logs, "SMOKE_POLICY capture=false", since=key_mark)
    wait_for_marker(page, logs, "SMOKE_PHASE input_1b2_done", since=key_mark)
    page.wait_for_function(
        f"() => {{ const s = window.__ambiHostController.getState(); return s.appliedPolicyGen > {gen_captured} && s.syncPolicyBits === 0; }}",
        timeout=5000,
    )


def run_session_a(browser, url: str, expect_metrics: bool = False) -> tuple[str, str, str]:
    parsed = urlparse(url)
    blocked_urls: list[str] = []
    logs: list[str] = []
    errors: list[str] = []
    allow_probe_error = [False]
    probe_errors: list[str] = []
    tag = "AM" if expect_metrics else "A"

    init_h = 481 if ALLOW_SOFTWARE_GPU else 480
    context = browser.new_context(viewport={"width": 640, "height": init_h})
    context.add_init_script(MAIN_PROBE_INIT)
    install_routes(context, parsed.hostname or "127.0.0.1", blocked_urls, inject_worker_probe=True)
    page = context.new_page()

    def on_console(msg):
        logs.append(msg.text)
        print(f"[{tag}:{msg.type}] {msg.text}", flush=True)
        if msg.type == "error":
            if allow_probe_error[0] and "Failed to load resource: net::ERR_FAILED" in msg.text:
                probe_errors.append(msg.text)
            else:
                errors.append(msg.text)

    page.on("console", on_console)
    page.on("pageerror", lambda err: (errors.append(str(err)), print(f"[{tag}:pageerror] {err}", flush=True)))

    page.goto(url, wait_until="domcontentloaded")
    allow_probe_error[0] = True
    try:
        probe_blocked = page.evaluate("""async () => {
          try { await fetch("https://example.invalid/blocked-probe"); return false; }
          catch { return true; }
        }""")
        page.wait_for_timeout(50)
    finally:
        allow_probe_error[0] = False
    assert probe_blocked is True, "external URL block positive control failed"
    assert any("example.invalid" in u for u in blocked_urls), f"missing blocked URL record: {blocked_urls}"

    wait_for_marker(page, logs, "SMOKE_PHASE hidden_created")
    adapter_line = wait_for_marker(page, logs, "SMOKE_ADAPTER ")
    if not ALLOW_SOFTWARE_GPU:
        assert "software=false" in adapter_line, f"expected hardware adapter, got {adapter_line}"
    canvas_vis = page.evaluate("() => getComputedStyle(document.querySelector('canvas')).visibility")
    assert canvas_vis == "hidden", f"expected Hidden:true canvas hidden initially, got {canvas_vis}"
    assert page.title() == "Ambi Smoke Hidden", f"unexpected initial title: {page.title()!r}"
    initial_cursor = page.evaluate("() => document.querySelector('canvas').style.cursor")
    assert initial_cursor == "pointer", f"unexpected initial cursor: {initial_cursor!r}"
    assert not any("SMOKE_FOCUS " in ln for ln in logs), f"unexpected FocusChanged while hidden: {logs}"

    page.set_viewport_size({"width": 700, "height": 500})
    wait_for_marker(page, logs, "SMOKE_PHASE active_rendered w=700 h=500")
    assert any("SMOKE_HIDE_OCCLUDED occluded=false" in ln for ln in logs)
    assert any("SMOKE_VIS visible=false" in ln for ln in logs)
    assert any("SMOKE_VIS visible=true" in ln for ln in logs)
    assert page.evaluate("() => getComputedStyle(document.querySelector('canvas')).visibility") == "visible"
    assert page.title() == "Ambi Smoke Active"
    assert page.evaluate("() => document.querySelector('canvas').style.cursor") == "grab"

    cdp = context.new_cdp_session(page)
    focus_mark = len(logs)
    focus_ev_mark = page.evaluate("() => window.__focusEvents.length")
    cdp.send("Emulation.setFocusEmulationEnabled", {"enabled": True})
    aux_page = context.new_page()
    aux_page.goto("about:blank")
    page.wait_for_timeout(100)
    cdp.send("Emulation.setFocusEmulationEnabled", {"enabled": False})
    aux_page.bring_to_front()
    page.wait_for_timeout(100)
    page.bring_to_front()
    cdp.send("Emulation.setFocusEmulationEnabled", {"enabled": True})
    page.wait_for_timeout(100)
    aux_page.close()

    wait_for_marker(page, logs, "SMOKE_FOCUS focused=false", since=focus_mark)
    wait_for_marker(page, logs, "SMOKE_FOCUS focused=true", since=focus_mark)
    new_focus_evs = page.evaluate(f"() => window.__focusEvents.slice({focus_ev_mark})")
    assert any(ev[0] == "blur" and ev[1] is False and ev[2] is True for ev in new_focus_evs), new_focus_evs
    assert any(ev[0] == "focus" and ev[1] is True and ev[2] is True for ev in new_focus_evs), new_focus_evs

    cdp.send("Emulation.setDeviceMetricsOverride", {
        "width": 700, "height": 500, "deviceScaleFactor": 2, "mobile": False,
    })
    wait_for_marker(page, logs, "SMOKE_PHASE dpr_resized w=700 h=500 scale=2.00 physW=1400 physH=1000")

    vis_ev_mark = page.evaluate("() => window.__visEvents.length")
    bg_page = context.new_page()
    bg_page.goto("about:blank")
    bg_page.bring_to_front()
    page.wait_for_timeout(200)
    new_vis_evs = page.evaluate(f"() => window.__visEvents.slice({vis_ev_mark})")
    saw_trusted_hidden = any(ev[0] == "hidden" and ev[1] is True for ev in new_vis_evs)
    page.bring_to_front()
    visibility_trigger = "browser_trusted" if saw_trusted_hidden else "synthetic_dom_in_browser"

    got_resume = False
    if saw_trusted_hidden:
        try:
            wait_for_marker(page, logs, "SMOKE_PHASE resume_frame contentLost=true resetPred=true vis_delta=0 occluded=false", timeout_ms=2000)
            got_resume = True
        except AssertionError:
            visibility_trigger = "synthetic_dom_in_browser"
    if not got_resume:
        page.evaluate("""() => {
          Object.defineProperty(document, 'visibilityState', { configurable: true, get: () => 'hidden' });
          document.dispatchEvent(new Event('visibilitychange'));
          Object.defineProperty(document, 'visibilityState', { configurable: true, get: () => 'visible' });
          document.dispatchEvent(new Event('visibilitychange'));
        }""")
        wait_for_marker(page, logs, "SMOKE_PHASE resume_frame contentLost=true resetPred=true vis_delta=0 occluded=false")
    bg_page.close()

    cdp.send("Emulation.setEmulatedMedia", {
        "features": [
            {"name": "prefers-color-scheme", "value": "dark"},
            {"name": "prefers-reduced-motion", "value": "reduce"},
        ]
    })
    wait_for_marker(page, logs, "SMOKE_PHASE appearance dark=true motion=1")

    # Stage 1B-2 input tests (after appearance, before 5.2s idle).
    drive_input_1b2_stage(page, context, cdp, logs, expect_metrics=expect_metrics)

    # Metrics-only bundle finishes early without repeating the 5.2s idle window.
    if expect_metrics:
        cdp.send("Emulation.setDeviceMetricsOverride", {
            "width": 642, "height": 480, "deviceScaleFactor": 1, "mobile": False,
        })
        wait_for_marker(page, logs, "SMOKE_OK platform_live_js_funcs=0 gpu_live_js_funcs=0")
        term_events, term_calls = wait_for_terminated(page)
        assert len(term_events) == 1 and term_events[0]["code"] == 0 and term_calls >= 1
        assert not errors, f"Metrics session errors: {errors}"
        context.close()
        return "skipped", "skipped", visibility_trigger

    lt_before = page.evaluate("() => window.__longTasks")
    page.evaluate("() => new Promise((resolve) => setTimeout(() => { const t0 = performance.now(); while (performance.now() - t0 < 85) {} setTimeout(resolve, 100); }, 0))")
    page.wait_for_timeout(100)
    lt_after_pos = page.evaluate("() => window.__longTasks")
    assert lt_after_pos > lt_before, f"longtask positive control failed: {lt_before} -> {lt_after_pos}"

    stats_before_pos = request_worker_stats(page, "stats")
    stats_after_pos = request_worker_stats(page, "positiveControl")
    assert stats_after_pos["rafCalls"] > stats_before_pos["rafCalls"], "worker rAF positive control failed"
    assert stats_after_pos["timeoutCalls"] > stats_before_pos["timeoutCalls"], "worker setTimeout positive control failed"
    assert stats_after_pos["intervalCalls"] > stats_before_pos["intervalCalls"], "worker setInterval positive control failed"
    frames_before_idle = sum(1 for ln in logs if ln.startswith("SMOKE_FRAME "))
    assert frames_before_idle > 0, "Go Frame positive control failed"

    page.wait_for_timeout(150)
    idle_start = request_worker_stats(page, "stats")
    for k in ("pendingRaf", "pendingTimeouts", "pendingIntervals"):
        assert idle_start[k] == 0, f"5.2s idle start handle not zero for {k}={idle_start[k]}: {idle_start}"
    idle_lt_start = page.evaluate("() => window.__longTasks")
    idle_frames_start = sum(1 for ln in logs if ln.startswith("SMOKE_FRAME "))
    page.wait_for_timeout(5200)
    idle_end = request_worker_stats(page, "stats")
    idle_lt_end = page.evaluate("() => window.__longTasks")
    idle_frames_end = sum(1 for ln in logs if ln.startswith("SMOKE_FRAME "))

    idle_report = {
        "raf_delta": idle_end["rafCalls"] - idle_start["rafCalls"],
        "timeout_delta": idle_end["timeoutCalls"] - idle_start["timeoutCalls"],
        "interval_delta": idle_end["intervalCalls"] - idle_start["intervalCalls"],
        "go_frame_delta": idle_frames_end - idle_frames_start,
        "longtask_delta": idle_lt_end - idle_lt_start,
        "pending_raf": idle_end["pendingRaf"],
        "pending_timeouts": idle_end["pendingTimeouts"],
        "pending_intervals": idle_end["pendingIntervals"],
    }
    print(f"IDLE_5_2S_REPORT {json.dumps(idle_report)}", flush=True)
    for key, val in idle_report.items():
        assert val == 0, f"5.2s idle check failed for {key}={val}: {idle_report}"

    cdp.send("Emulation.setDeviceMetricsOverride", {
        "width": 642, "height": 480, "deviceScaleFactor": 1, "mobile": False,
    })
    wait_for_marker(page, logs, "SMOKE_PHASE liveness_ok")
    wait_for_marker(page, logs, "SMOKE_PHASE second_win_after_close_unsupported")
    wait_for_marker(page, logs, "SMOKE_PHASE gpu_closed live_js_funcs=0")
    wait_for_marker(page, logs, "SMOKE_OK platform_live_js_funcs=0 gpu_live_js_funcs=0")
    wait_for_marker(page, logs, "SMOKE_EXIT_AFTER_TIMER_OK")

    term_events, term_calls = wait_for_terminated(page)
    assert len(term_events) == 1 and term_events[0]["code"] == 0 and term_events[0]["error"] == "", term_events
    assert term_calls >= 1, term_calls
    assert not any("SMOKE_CLOSE_REQUESTED" in ln for ln in logs), logs

    bfcache_verified = "node_fallback"
    try:
        persisted = page.evaluate("""() => new Promise((resolve) => {
          window.addEventListener('pagehide', (ev) => resolve(Boolean(ev.persisted)), { once: true });
          setTimeout(() => resolve(false), 500);
          window.location.href = 'about:blank';
        })""")
        if persisted:
            bfcache_verified = "browser"
    except Exception:
        bfcache_verified = "node_fallback"

    assert not any("SMOKE_FAIL" in ln for ln in logs), logs
    assert not errors, f"Session A browser errors: {errors}"
    context.close()
    return bfcache_verified, "unit", visibility_trigger


def run_session_b(browser, url: str) -> None:
    parsed = urlparse(url)
    blocked_urls: list[str] = []
    logs: list[str] = []
    errors: list[str] = []
    dialogs: list[str] = []

    context = browser.new_context(viewport={"width": 641, "height": 480})
    context.add_init_script(MAIN_PROBE_INIT)
    install_routes(context, parsed.hostname or "127.0.0.1", blocked_urls, inject_worker_probe=False)
    page = context.new_page()
    page.on("dialog", lambda d: (dialogs.append(d.message), d.dismiss()))
    page.on("console", lambda msg: (
        logs.append(msg.text),
        print(f"[B:{msg.type}] {msg.text}", flush=True),
        errors.append(msg.text) if msg.type == "error" else None,
    ))
    page.on("pageerror", lambda err: (errors.append(str(err)), print(f"[B:pageerror] {err}", flush=True)))

    page.goto(url, wait_until="domcontentloaded")
    wait_for_marker(page, logs, "SMOKE_SESSION_B_START")
    wait_for_marker(page, logs, "SMOKE_SESSION_B_FATAL live_js_funcs=0")
    wait_for_marker(page, logs, "SMOKE_SESSION_B_DONE")
    term_events, term_calls = wait_for_terminated(page)
    assert len(term_events) == 1 and term_events[0]["code"] == 0 and term_calls >= 1

    page.wait_for_timeout(300)
    alert = page.locator('[role="alert"]')
    assert alert.count() == 1
    text = alert.inner_text()
    assert "Fatal Smoke Title" in text and "Fatal body <escaped>" in text
    assert page.locator("canvas").count() == 0
    assert not dialogs
    assert not any("SMOKE_FAIL" in ln for ln in logs)
    assert not errors, f"Session B browser errors: {errors}"
    context.close()


def run_session_c(browser, browser_name: str, url: str) -> None:
    parsed = urlparse(url)
    blocked_urls: list[str] = []
    logs: list[str] = []
    errors: list[str] = []

    context = browser.new_context(viewport={"width": 643, "height": 480})
    context.add_init_script(MAIN_PROBE_INIT)
    install_routes(context, parsed.hostname or "127.0.0.1", blocked_urls, inject_worker_probe=False)
    page = context.new_page()
    page.on("console", lambda msg: (
        logs.append(msg.text),
        print(f"[C-{browser_name}:{msg.type}] {msg.text}", flush=True),
        errors.append(msg.text) if msg.type == "error" else None,
    ))
    page.on("pageerror", lambda err: (errors.append(str(err)), print(f"[C-{browser_name}:pageerror] {err}", flush=True)))

    page.goto(url, wait_until="domcontentloaded")
    wait_for_marker(page, logs, "SMOKE_SESSION_C_READY")
    page.wait_for_function("() => window.__ambiHostController.getState().canvasVisible === true", timeout=5000)

    # Click inside canvas to ensure focus, then exercise pointer, wheel, keys, and sticky SetKeyCapture.
    page.mouse.click(120, 120)
    wait_for_marker(page, logs, "SMOKE_PTR phase=2 type=0 primary=true btn=1 btns=1")
    wait_for_marker(page, logs, "SMOKE_PTR phase=3 type=0 primary=true btn=1 btns=0")

    scroll_mark = len(logs)
    page.mouse.wheel(0, 100)
    wait_for_marker(page, logs, "SMOKE_SCROLL phase=0 precise=false pinch=false mods=0", since=scroll_mark)

    key_mark = len(logs)
    page.evaluate("() => { window.__keyDefaults = []; }")
    page.keyboard.press("Space")
    page.keyboard.down("Shift")
    page.keyboard.press("KeyA")
    page.keyboard.up("Shift")
    page.keyboard.press("F6")
    wait_for_marker(page, logs, 'SMOKE_KEY down=true key="space" text=" "', since=key_mark)
    wait_for_marker(page, logs, 'SMOKE_KEY down=true key="a" text="A"', since=key_mark)
    wait_for_marker(page, logs, 'SMOKE_KEY down=true key="f6"', since=key_mark)
    page.wait_for_timeout(50)
    c_defs = page.evaluate("() => window.__keyDefaults")
    assert any(d["key"] == " " and d["prevented"] is True for d in c_defs), f"({browser_name}) Space not prevented: {c_defs}"
    assert any(d["key"] == "F6" and d["prevented"] is False for d in c_defs), f"({browser_name}) F6 should be allowed: {c_defs}"

    # SetKeyCapture roundtrip via F8 / F9 and verify F6 is captured while active.
    gen_before = page.evaluate("() => window.__ambiHostController.getState().appliedPolicyGen")
    page.keyboard.press("F8")
    wait_for_marker(page, logs, "SMOKE_POLICY capture=true", since=key_mark)
    page.wait_for_function(
        f"() => {{ const s = window.__ambiHostController.getState(); return s.appliedPolicyGen > {gen_before} && s.syncPolicyBits === 1; }}",
        timeout=5000,
    )
    gen_cap = page.evaluate("() => window.__ambiHostController.getState().appliedPolicyGen")
    page.evaluate("() => { window.__keyDefaults = []; }")
    page.keyboard.press("F6")
    page.wait_for_timeout(50)
    c_cap_defs = page.evaluate("() => window.__keyDefaults")
    assert any(d["key"] == "F6" and d["prevented"] is True for d in c_cap_defs), f"({browser_name}) F6 not captured: {c_cap_defs}"
    page.keyboard.press("F9")
    wait_for_marker(page, logs, "SMOKE_POLICY capture=false", since=key_mark)
    page.wait_for_function(
        f"() => {{ const s = window.__ambiHostController.getState(); return s.appliedPolicyGen > {gen_cap} && s.syncPolicyBits === 0; }}",
        timeout=5000,
    )

    page.set_viewport_size({"width": 644, "height": 480})
    wait_for_marker(page, logs, "SMOKE_C_CLOSED live_js_funcs=")
    wait_for_marker(page, logs, "SMOKE_C_OK platform_live_js_funcs=0")
    term_events, term_calls = wait_for_terminated(page)
    assert len(term_events) == 1 and term_events[0]["code"] == 0 and term_calls >= 1
    assert not any("SMOKE_FAIL" in ln for ln in logs), logs
    assert not errors, f"Session C ({browser_name}) errors: {errors}"
    context.close()
    print(f"SESSION_C_PASS browser={browser_name}", flush=True)


def run_session_d_ime(browser, label: str, url: str, expect_backend: str, use_cdp: bool = False, hide_edit_context: bool = False) -> None:
    parsed = urlparse(url)
    blocked_urls: list[str] = []
    logs: list[str] = []
    errors: list[str] = []

    context = browser.new_context(viewport={"width": 645, "height": 480})
    context.add_init_script(MAIN_PROBE_INIT)
    if hide_edit_context:
        context.add_init_script("""(() => {
          window.__editContextBeforeHide = typeof window.EditContext;
          Object.defineProperty(window, 'EditContext', { value: undefined, configurable: true, writable: true });
        })();""")
    install_routes(context, parsed.hostname or "127.0.0.1", blocked_urls, inject_worker_probe=False)
    page = context.new_page()
    cdp = context.new_cdp_session(page) if use_cdp else None
    page.on("console", lambda msg: (
        logs.append(msg.text),
        print(f"[D-{label}:{msg.type}] {msg.text}", flush=True),
        errors.append(msg.text) if msg.type == "error" else None,
    ))
    page.on("pageerror", lambda err: (errors.append(str(err)), print(f"[D-{label}:pageerror] {err}", flush=True)))

    page.goto(url, wait_until="domcontentloaded")
    wait_for_marker(page, logs, "SMOKE_SESSION_D_READY")
    page.wait_for_function(
        "() => { const s = window.__ambiHostController.getState(); return s.canvasVisible && s.textBridgeActive && s.textBridgeSessionGen >= 1; }",
        timeout=5000,
    )

    state0 = page.evaluate("() => window.__ambiHostController.getState()")
    assert state0["textBridgeBackend"] == expect_backend, f"({label}) backend={state0['textBridgeBackend']} want={expect_backend}"
    if hide_edit_context:
        before_hide = page.evaluate("() => window.__editContextBeforeHide")
        after_hide = page.evaluate("() => typeof window.EditContext")
        assert before_hide in ("function", "undefined") and after_hide == "undefined", (before_hide, after_hide)
        print(f"[D-{label}] editContext_before_hide={before_hide} after_hide={after_hide}", flush=True)
    if expect_backend == "editcontext":
        assert page.evaluate("() => document.querySelector('canvas').editContext === null") is True
        assert page.evaluate("() => { const h = document.querySelector('.ambi-edit-host'); return Boolean(h && h.tagName === 'DIV' && h.editContext && !h.hasAttribute('aria-hidden')); }") is True
        assert page.evaluate("() => document.querySelectorAll('textarea, input').length") == 0
    else:
        assert page.evaluate("() => document.querySelectorAll('.ambi-edit-host').length") == 1
        assert page.evaluate("() => { const h = document.querySelector('.ambi-edit-host'); return Boolean(h && h.tagName === 'INPUT' && h.type === 'text' && !h.hasAttribute('aria-hidden')); }") is True
        assert page.evaluate("() => document.activeElement?.className === 'ambi-edit-host' && document.activeElement?.tagName === 'INPUT'") is True
        # Clicking canvas must not steal focus from the hidden edit host; wait for
        # PointerUp FIFO roundtrip before reading activeElement.
        click_mark = len(logs)
        page.mouse.click(100, 100)
        wait_for_marker(page, logs, "SMOKE_PTR phase=3", since=click_mark)
        assert page.evaluate("() => document.activeElement?.className === 'ambi-edit-host' && document.activeElement?.tagName === 'INPUT'") is True, f"({label}) canvas click stole focus"

    # 1. Chinese composition (including mid-composition caret) -> commit and cancel.
    mark = len(logs)
    if use_cdp:
        assert cdp is not None
        cdp.send("Input.imeSetComposition", {"text": "nihao", "selectionStart": 2, "selectionEnd": 2})
        wait_for_marker(page, logs, 'SMOKE_PREEDIT text="nihao" caret=2', since=mark)
        cdp.send("Input.insertText", {"text": "你好"})
        wait_for_marker(page, logs, 'SMOKE_TEXT text="你好" bytes=6', since=mark)

        cancel_mark = len(logs)
        cdp.send("Input.imeSetComposition", {"text": "zhong", "selectionStart": 5, "selectionEnd": 5})
        wait_for_marker(page, logs, 'SMOKE_PREEDIT text="zhong" caret=5', since=cancel_mark)
        cdp.send("Input.imeSetComposition", {"text": "", "selectionStart": 0, "selectionEnd": 0})
        wait_for_marker(page, logs, 'SMOKE_PREEDIT text="" caret=0', since=cancel_mark)
    else:
        # Firefox/WebKit lack CDP Input.imeSetComposition; dispatch standard DOM
        # CompositionEvent + InputEvent(isComposing=true) in browser event order.
        page.evaluate("""() => {
          const eh = document.querySelector('.ambi-edit-host');
          eh.focus();
          eh.dispatchEvent(new CompositionEvent('compositionstart', { bubbles: true, data: '' }));
          eh.dispatchEvent(new CompositionEvent('compositionupdate', { bubbles: true, data: 'ni' }));
          eh.value = 'nihao';
          eh.setSelectionRange(2, 2);
          eh.dispatchEvent(new InputEvent('input', { bubbles: true, inputType: 'insertCompositionText', isComposing: true }));
          eh.value = '你好';
          eh.dispatchEvent(new CompositionEvent('compositionend', { bubbles: true, data: '你好' }));
        }""")
        wait_for_marker(page, logs, 'SMOKE_PREEDIT text="nihao" caret=2', since=mark)
        wait_for_marker(page, logs, 'SMOKE_TEXT text="你好" bytes=6', since=mark)

        cancel_mark = len(logs)
        page.evaluate("""() => {
          const eh = document.querySelector('.ambi-edit-host');
          eh.dispatchEvent(new CompositionEvent('compositionstart', { bubbles: true, data: '' }));
          eh.dispatchEvent(new CompositionEvent('compositionupdate', { bubbles: true, data: 'zhong' }));
          eh.value = '';
          eh.dispatchEvent(new CompositionEvent('compositionend', { bubbles: true, data: '' }));
        }""")
        wait_for_marker(page, logs, 'SMOKE_PREEDIT text="zhong" caret=5', since=cancel_mark)
        wait_for_marker(page, logs, 'SMOKE_PREEDIT text="" caret=0', since=cancel_mark)

    # Composing keydown (keyCode=229) suppresses trailing non-composing keyup on C-2 backends.
    sup_mark = None
    if expect_backend == "textarea":
        sup_mark = len(logs)
        page.evaluate("""() => {
          const eh = document.querySelector('.ambi-edit-host');
          const kd = new KeyboardEvent('keydown', { key: 'Enter', code: 'Enter', keyCode: 229, bubbles: true });
          if (kd.keyCode !== 229) {
            Object.defineProperty(kd, 'keyCode', { value: 229 });
          }
          if (kd.keyCode !== 229) {
            throw new Error('failed to construct keyCode=229 KeyboardEvent: ' + kd.keyCode);
          }
          eh.dispatchEvent(kd);
          eh.dispatchEvent(new KeyboardEvent('keyup', { key: 'Enter', code: 'Enter', keyCode: 13, bubbles: true }));
        }""")

    # 2. Plain single key typing produces exactly one SMOKE_TEXT (and drains any prior FIFO events).
    plain_mark = len(logs)
    page.keyboard.type("a")
    wait_for_marker(page, logs, 'SMOKE_TEXT text="a" bytes=1', since=plain_mark)
    if sup_mark is not None:
        assert not any('SMOKE_KEY down=false key="enter"' in ln for ln in logs[sup_mark:]), f"({label}) orphan keyup leaked: {logs[sup_mark:]}"

    # 3. Handler.Key() returning true suppresses Text delivery via [8]uint16 ring;
    #    F7 / F2 serve as strict FIFO drain barriers for steps 2 and 3.
    con_mark = len(logs)
    page.keyboard.press("F7")
    wait_for_marker(page, logs, "SMOKE_D_CONSUME_ARMED", since=con_mark)
    a_texts = [ln for ln in logs[plain_mark:] if 'SMOKE_TEXT text="a"' in ln]
    assert len(a_texts) == 1, f"({label}) double-typed 'a': {a_texts}"

    page.keyboard.type("x")
    wait_for_marker(page, logs, 'SMOKE_D_CONSUMED key="x"', since=con_mark)

    # 4. Field switch (F2) rebuilds sessionGen (and clears old EditContext plaintext/selection).
    # Populate old EditContext without starting an active composition (composing keys are
    # intentionally swallowed in handleKeyDown), verify it is non-empty, then switch via F2.
    if expect_backend == "editcontext":
        pre_ec1 = page.evaluate("""() => {
          const ec = document.querySelector('.ambi-edit-host').editContext;
          ec.updateText(0, ec.text.length, 'oldpre');
          ec.updateSelection(3, 6);
          window.__oldEC1 = ec;
          return { text: ec.text, start: ec.selectionStart, end: ec.selectionEnd };
        }""")
        assert pre_ec1 == {"text": "oldpre", "start": 3, "end": 6}, pre_ec1
    gen_before = page.evaluate("() => window.__ambiHostController.getState().textBridgeSessionGen")
    sw_mark = len(logs)
    page.keyboard.press("F2")
    wait_for_marker(page, logs, "SMOKE_D_FIELD id=fieldB", since=sw_mark)
    assert not any('SMOKE_TEXT text="x"' in ln for ln in logs[con_mark:]), f"({label}) consumed key leaked Text: {logs[con_mark:]}"
    page.wait_for_function(f"() => window.__ambiHostController.getState().textBridgeSessionGen > {gen_before}", timeout=5000)
    if expect_backend == "editcontext":
        old_ec1 = page.evaluate("() => ({ text: window.__oldEC1.text, start: window.__oldEC1.selectionStart, end: window.__oldEC1.selectionEnd })")
        assert old_ec1 == {"text": "", "start": 0, "end": 0}, f"({label}) old EditContext not cleared on rebuild: {old_ec1}"
    else:
        assert page.evaluate("() => { const h = document.querySelector('.ambi-edit-host'); return h?.tagName === 'TEXTAREA' && h?.enterKeyHint === 'enter'; }") is True

    # 4b. Multiline fieldB preserves '\n' from TextBridge commit, while physical Enter
    #     still routes solely through Handler.Key("enter") without emitting Text("\n").
    ml_mark = len(logs)
    if use_cdp:
        assert cdp is not None
        cdp.send("Input.insertText", {"text": "行1\n行2"})
    else:
        page.evaluate("""() => {
          const eh = document.querySelector('.ambi-edit-host');
          eh.focus();
          eh.value = '行1\\n行2';
          eh.dispatchEvent(new InputEvent('input', { bubbles: true, inputType: 'insertText' }));
        }""")
    wait_for_marker(page, logs, 'SMOKE_TEXT text="行1\\n行2" bytes=9', since=ml_mark)
    enter_mark = len(logs)
    page.keyboard.press("Enter")
    wait_for_marker(page, logs, 'SMOKE_KEY down=true key="enter"', since=enter_mark)

    # Switch to Secure (F3): drains Enter FIFO barrier and clears old EditContext plaintext/selection.
    if expect_backend == "editcontext":
        pre_ec2 = page.evaluate("""() => {
          const ec = document.querySelector('.ambi-edit-host').editContext;
          ec.updateText(0, ec.text.length, 'secpre');
          ec.updateSelection(2, 4);
          window.__oldEC2 = ec;
          return { text: ec.text, start: ec.selectionStart, end: ec.selectionEnd };
        }""")
        assert pre_ec2 == {"text": "secpre", "start": 2, "end": 4}, pre_ec2
    sec_mark = len(logs)
    page.keyboard.press("F3")
    wait_for_marker(page, logs, "SMOKE_D_FIELD id=secure", since=sec_mark)
    assert not any('SMOKE_TEXT text="\\n"' in ln for ln in logs[enter_mark:]), f"({label}) physical Enter leaked Text newline: {logs[enter_mark:]}"
    page.wait_for_function("() => !window.__ambiHostController.getState().textBridgeActive", timeout=5000)
    if expect_backend == "editcontext":
        assert page.evaluate("() => document.querySelector('canvas').editContext === null && document.querySelectorAll('.ambi-edit-host').length === 0") is True
        old_ec2 = page.evaluate("() => ({ text: window.__oldEC2.text, start: window.__oldEC2.selectionStart, end: window.__oldEC2.selectionEnd })")
        assert old_ec2 == {"text": "", "start": 0, "end": 0}, f"({label}) old EditContext not cleared on Secure: {old_ec2}"
    else:
        assert page.evaluate("() => document.querySelectorAll('.ambi-edit-host').length") == 0
    page.keyboard.type("p")
    wait_for_marker(page, logs, 'SMOKE_TEXT text="p" bytes=1', since=sec_mark)

    # 5. Switch back to fieldA (F1), verify external focus loss & click-canvas auto-revive.
    f1_mark = len(logs)
    page.keyboard.press("F1")
    wait_for_marker(page, logs, "SMOKE_D_FIELD id=fieldA", since=f1_mark)
    page.wait_for_function("() => window.__ambiHostController.getState().textBridgeActive", timeout=5000)

    foc_mark = len(logs)
    page.evaluate("""() => {
      const btn = document.createElement('button');
      btn.id = 'ext-focus-btn';
      btn.textContent = 'External';
      document.body.appendChild(btn);
      btn.focus();
    }""")
    wait_for_marker(page, logs, "SMOKE_FOCUS focused=false", since=foc_mark)
    page.wait_for_function("() => !window.__ambiHostController.getState().textBridgeActive", timeout=5000)
    page.evaluate("() => document.getElementById('ext-focus-btn').remove()")
    page.mouse.click(120, 120)
    wait_for_marker(page, logs, "SMOKE_FOCUS focused=true", since=foc_mark)
    page.wait_for_function("() => window.__ambiHostController.getState().textBridgeActive", timeout=5000)

    # 6. >60 KiB non-human UTF-8 commit truncates cleanly at codepoint boundary <= 61440 bytes.
    big_mark = len(logs)
    if use_cdp:
        assert cdp is not None
        cdp.send("Input.insertText", {"text": "你" * 21000})
    else:
        page.evaluate("""() => {
          const eh = document.querySelector('.ambi-edit-host');
          eh.focus();
          eh.value = '你'.repeat(21000);
          eh.dispatchEvent(new InputEvent('input', { bubbles: true, inputType: 'insertText' }));
        }""")
    big_line = wait_for_marker(page, logs, "SMOKE_TEXT_LONG ", since=big_mark)
    assert "bytes=61440 validUTF8=true" in big_line, f"({label}) unexpected 60 KiB truncation: {big_line}"

    # 7. Hide() (646) -> Activate() (647) auto-revives; Close() (648) destroys DOM & leaks 0 js.Func.
    hid_mark = len(logs)
    page.set_viewport_size({"width": 646, "height": 480})
    wait_for_marker(page, logs, "SMOKE_D_HIDDEN", since=hid_mark)
    page.wait_for_function("() => !window.__ambiHostController.getState().textBridgeActive", timeout=5000)
    act_mark = len(logs)
    page.set_viewport_size({"width": 647, "height": 480})
    wait_for_marker(page, logs, "SMOKE_D_ACTIVATED", since=act_mark)
    page.wait_for_function("() => window.__ambiHostController.getState().textBridgeActive", timeout=5000)

    page.set_viewport_size({"width": 648, "height": 480})
    wait_for_marker(page, logs, "SMOKE_D_CLOSED live_js_funcs=")
    wait_for_marker(page, logs, "SMOKE_C_OK platform_live_js_funcs=0")
    term_events, term_calls = wait_for_terminated(page)
    assert len(term_events) == 1 and term_events[0]["code"] == 0 and term_calls >= 1
    assert page.evaluate("() => document.querySelectorAll('.ambi-edit-host').length") == 0
    assert page.evaluate("() => !document.querySelector('canvas')?.editContext") is True
    assert not any("Blocked aria-hidden" in ln for ln in logs), f"({label}) Blocked aria-hidden warning: {logs}"
    assert not any("SMOKE_FAIL" in ln for ln in logs), logs
    assert not errors, f"Session D ({label}) errors: {errors}"
    context.close()
    print(f"SESSION_D_IME_PASS label={label} backend={expect_backend}", flush=True)


def read_macos_pasteboard_change_count() -> int | None:
    if sys.platform != "darwin":
        return None
    out = subprocess.check_output(
        [
            "osascript",
            "-l",
            "JavaScript",
            "-e",
            'ObjC.import("AppKit"); String($.NSPasteboard.generalPasteboard.changeCount)',
        ],
        timeout=5,
        text=True,
    ).strip()
    if not out.lstrip("-").isdigit():
        raise RuntimeError(f"failed to parse NSPasteboard.changeCount: {out!r}")
    return int(out)


def dispatch_synthetic_paste(page, target_expr: str, text: str, html: str = "") -> None:
    page.evaluate(
        """({ targetExpr, text, html }) => {
          const dt = new DataTransfer();
          dt.setData('text/plain', text);
          if (html) dt.setData('text/html', html);
          const ev = new ClipboardEvent('paste', { bubbles: true, cancelable: true, clipboardData: dt });
          // Firefox ignores ClipboardEventInit.clipboardData and synthesizes an empty one.
          if (ev.clipboardData !== dt) {
            Object.defineProperty(ev, 'clipboardData', { value: dt });
          }
          const target = targetExpr === 'body' ? document.body : document.querySelector(targetExpr);
          target.dispatchEvent(ev);
        }""",
        {"targetExpr": target_expr, "text": text, "html": html},
    )


def run_session_e_2a2a(browser, label: str, url: str, granted_clipboard: bool, block_native_clipboard: bool = False, use_cdp_media: bool = False) -> None:
    parsed = urlparse(url)
    blocked_urls: list[str] = []
    logs: list[str] = []
    errors: list[str] = []
    mod_key = "Meta" if sys.platform == "darwin" else "Control"

    ctx_kwargs: dict = {"viewport": {"width": 649, "height": 480}}
    if granted_clipboard:
        ctx_kwargs["permissions"] = ["clipboard-read", "clipboard-write"]
    context = browser.new_context(**ctx_kwargs)
    context.add_init_script(MAIN_PROBE_INIT)
    if block_native_clipboard:
        # Block native clipboard writes/reads inside this context:
        #   - WebKit headless otherwise mutates the host macOS NSPasteboard.
        #   - Playwright's Firefox enables asyncClipboard testing bypass, so
        #     explicitly injecting NotAllowedError verifies denied rollback.
        context.add_init_script("""(() => {
          const deny = () => Promise.reject(new DOMException('Denied in isolated smoke', 'NotAllowedError'));
          const mockClip = { write: deny, writeText: deny, read: deny, readText: deny };
          try {
            Object.defineProperty(navigator, 'clipboard', { value: mockClip, configurable: true });
          } catch {}
        })();""")
    install_routes(context, parsed.hostname or "127.0.0.1", blocked_urls, inject_worker_probe=False)
    page = context.new_page()
    cdp = context.new_cdp_session(page) if use_cdp_media else None
    page.on("console", lambda msg: (
        logs.append(msg.text),
        print(f"[E-{label}:{msg.type}] {msg.text}", flush=True),
        errors.append(msg.text) if msg.type == "error" else None,
    ))
    page.on("pageerror", lambda err: (errors.append(str(err)), print(f"[E-{label}:pageerror] {err}", flush=True)))

    page.goto(url, wait_until="domcontentloaded")
    ready_line = wait_for_marker(page, logs, "SMOKE_SESSION_E_READY")
    assert "scale=1.00 blink=-1ns dbl=500ms drag=4.0 fka=true hasFka=false" in ready_line, ready_line
    assert 'dispID="web-screen" winDispID="web-screen" dispCount=1 dispScale=1.00 dispHeadroom=1.0 dispNits=0.0' in ready_line, ready_line
    page.wait_for_function("() => window.__ambiHostController.getState().canvasVisible === true", timeout=5000)
    page.mouse.click(120, 120)
    wait_for_marker(page, logs, "SMOKE_FOCUS focused=true")

    if use_cdp_media and cdp is not None:
        # HighContrast + ForcedColors must fire WatchSystemPreferences ONLY (0 WatchAppearance).
        appear_before = sum(1 for ln in logs if "SMOKE_E_APPEAR " in ln)
        prefs_mark = len(logs)
        cdp.send("Emulation.setEmulatedMedia", {
            "features": [
                {"name": "prefers-contrast", "value": "more"},
                {"name": "forced-colors", "value": "active"},
            ]
        })
        wait_for_marker(page, logs, "SMOKE_E_PREFS ", since=prefs_mark)
        hc_line = wait_for_marker(page, logs, "hc=true fc=true", since=prefs_mark)
        assert hc_line, logs[prefs_mark:]
        assert sum(1 for ln in logs if "SMOKE_E_APPEAR " in ln) == appear_before, f"({label}) HC/FC fired WatchAppearance: {logs[prefs_mark:]}"

        # DisplayManager WatchDisplays via DPR change (scale 1 -> 2 -> 1).
        disp_mark = len(logs)
        cdp.send("Emulation.setDeviceMetricsOverride", {
            "width": 649,
            "height": 480,
            "deviceScaleFactor": 2,
            "mobile": False,
        })
        disp_line = wait_for_marker(page, logs, 'SMOKE_E_DISPLAY id="web-screen"', since=disp_mark)
        assert 'name="Browser Display" primary=true hasBounds=false hasWork=false' in disp_line and "scale=2.00" in disp_line and "headroom=1.0 nits=0.0" in disp_line, disp_line
        disp_back_mark = len(logs)
        cdp.send("Emulation.clearDeviceMetricsOverride")
        wait_for_marker(page, logs, 'SMOKE_E_DISPLAY id="web-screen"', since=disp_back_mark)
        wait_for_marker(page, logs, "scale=1.00", since=disp_back_mark)
    else:
        dark_mark = len(logs)
        page.emulate_media(color_scheme="dark", reduced_motion="reduce")
        wait_for_marker(page, logs, "SMOKE_E_APPEAR dark=true motion=1", since=dark_mark)
        wait_for_marker(page, logs, "SMOKE_E_PREFS dark=true motion=1", since=dark_mark)

    if granted_clipboard:
        # Full real 4-format ClipboardItem write -> owns -> read -> clear -> Plan D PendingImage.
        w4_mark = len(logs)
        page.keyboard.press("F4")
        wait_for_marker(page, logs, "SMOKE_E_WRITE_4FMT err=<nil>", since=w4_mark)
        page.wait_for_timeout(150)
        st_mark = len(logs)
        page.keyboard.press("F8")
        st_line = wait_for_marker(page, logs, "SMOKE_E_STATUS ", since=st_mark)
        assert "owns=true" in st_line and 'text="smoke-4fmt" ok=true' in st_line, st_line

        r4_mark = len(logs)
        page.keyboard.press("F6")
        r4_line = wait_for_marker(page, logs, "SMOKE_E_READ ", since=r4_mark)
        assert 'text="smoke-4fmt"' in r4_line and 'html="<b>smoke</b>"' in r4_line and 'imgType="image/png"' in r4_line and "customLen=3" in r4_line and "err=<nil>" in r4_line, r4_line

        # Real Mod+V on non-editing canvas (with real 4-format PNG), EditContext/textarea field, and Secure password field.
        p_canvas_mark = len(logs)
        page.keyboard.down(mod_key)
        page.keyboard.press("KeyV")
        page.keyboard.up(mod_key)
        real_pv = wait_for_marker(page, logs, 'SMOKE_E_PASTE text="smoke-4fmt"', since=p_canvas_mark)
        m_pv = re.search(r'imgType="image/png" imgBytes=(\d+)', real_pv)
        assert m_pv is not None and int(m_pv.group(1)) > 0, real_pv
        dispatch_synthetic_paste(page, "canvas", "smoke-sec-canvas", "<i>c</i>")
        wait_for_marker(page, logs, 'SMOKE_E_PASTE text="smoke-sec-canvas" html="<i>c</i>"', since=p_canvas_mark)

        f1_mark = len(logs)
        page.keyboard.press("F1")
        wait_for_marker(page, logs, "SMOKE_E_FIELD id=eField", since=f1_mark)
        page.wait_for_function("() => window.__ambiHostController.getState().textBridgeActive === true", timeout=5000)
        active_sel = ".ambi-edit-host" if page.evaluate("() => document.querySelectorAll('.ambi-edit-host').length > 0") else "canvas"
        dispatch_synthetic_paste(page, active_sel, "smoke-ime-paste")
        wait_for_marker(page, logs, 'SMOKE_E_PASTE text="smoke-ime-paste"', since=f1_mark)

        f2_mark = len(logs)
        page.keyboard.press("F2")
        wait_for_marker(page, logs, "SMOKE_E_FIELD id=eSecure", since=f2_mark)
        page.wait_for_function("() => window.__ambiHostController.getState().textBridgeActive === false", timeout=5000)
        dispatch_synthetic_paste(page, "canvas", "smoke-secure-sync")
        wait_for_marker(page, logs, 'SMOKE_E_PASTE text="smoke-secure-sync"', since=f2_mark)

        f3_mark = len(logs)
        page.keyboard.press("F3")
        wait_for_marker(page, logs, "SMOKE_E_FIELD id=none", since=f3_mark)

        # Plan D unready PendingImage -> combined single write after 40ms.
        pd_mark = len(logs)
        page.keyboard.press("F5")
        wait_for_marker(page, logs, "SMOKE_E_WRITE_PLAND err=<nil>", since=pd_mark)
        page.wait_for_timeout(200)
        rp_mark = len(logs)
        page.keyboard.press("F6")
        rp_line = wait_for_marker(page, logs, "SMOKE_E_READ ", since=rp_mark)
        assert 'text="smoke-pland"' in rp_line and 'imgType="image/png"' in rp_line and "err=<nil>" in rp_line, rp_line
        m_img = re.search(r"imgLen=(\d+)", rp_line)
        assert m_img is not None and int(m_img.group(1)) > 0, rp_line

        # ClearClipboard revokes confirmed ownership.
        cl_mark = len(logs)
        page.keyboard.press("F7")
        wait_for_marker(page, logs, "SMOKE_E_CLEAR err=<nil>", since=cl_mark)
        page.wait_for_timeout(120)
        sc_mark = len(logs)
        page.keyboard.press("F8")
        sc_line = wait_for_marker(page, logs, "SMOKE_E_STATUS ", since=sc_mark)
        assert "owns=false fmt=0" in sc_line and "ok=false" in sc_line, sc_line
    else:
        # Denied/ungranted path (Firefox isolated virtual clipboard & WebKit blocked mock):
        # verify rejected write rolls back ownership and ReadClipboardData -> ErrUnavailable.
        w_mark = len(logs)
        page.keyboard.press("F9")
        wait_for_marker(page, logs, "SMOKE_E_WRITE_TEXT err=<nil>", since=w_mark)
        page.wait_for_timeout(150)
        st_mark = len(logs)
        page.keyboard.press("F8")
        st_line = wait_for_marker(page, logs, "SMOKE_E_STATUS ", since=st_mark)
        assert "owns=false" in st_line, f"({label}) ungranted write claimed ownership: {st_line}"

        rd_mark = len(logs)
        page.keyboard.press("F6")
        rd_line = wait_for_marker(page, logs, "SMOKE_E_READ ", since=rd_mark)
        assert "err=platform: unavailable" in rd_line, f"({label}) expected ErrUnavailable: {rd_line}"

        # Isolated synthetic paste on non-editing canvas (Firefox target=BODY) and textarea.
        pc_mark = len(logs)
        dispatch_synthetic_paste(page, "body", f"syn-{label}-body")
        wait_for_marker(page, logs, f'SMOKE_E_PASTE text="syn-{label}-body"', since=pc_mark)
        f1_mark = len(logs)
        page.keyboard.press("F1")
        wait_for_marker(page, logs, "SMOKE_E_FIELD id=eField", since=f1_mark)
        page.wait_for_function("() => window.__ambiHostController.getState().textBridgeActive === true", timeout=5000)
        pt_mark = len(logs)
        dispatch_synthetic_paste(page, ".ambi-edit-host", f"syn-{label}-ta")
        wait_for_marker(page, logs, f'SMOKE_E_PASTE text="syn-{label}-ta"', since=pt_mark)
        f3_mark = len(logs)
        page.keyboard.press("F3")
        wait_for_marker(page, logs, "SMOKE_E_FIELD id=none", since=f3_mark)

    # Real Mod+V emits zero duplicate MsgKey(v); Mod+Shift+V routes through MsgKey with 0 PasteData.
    mv_mark = len(logs)
    page.keyboard.down(mod_key)
    page.keyboard.press("KeyV")
    page.keyboard.up(mod_key)
    page.wait_for_timeout(80)
    assert not any('SMOKE_KEY down=true key="v"' in ln for ln in logs[mv_mark:]), f"({label}) Mod+V leaked duplicate MsgKey: {logs[mv_mark:]}"

    msv_mark = len(logs)
    page.evaluate("() => { window.__keyDefaults = []; }")
    page.keyboard.down(mod_key)
    page.keyboard.down("Shift")
    page.keyboard.press("KeyV")
    page.keyboard.up("Shift")
    page.keyboard.up(mod_key)
    wait_for_marker(page, logs, 'SMOKE_KEY down=true key="v"', since=msv_mark)
    page.wait_for_timeout(80)
    assert not any("SMOKE_E_PASTE " in ln for ln in logs[msv_mark:]), f"({label}) Mod+Shift+V leaked PasteData: {logs[msv_mark:]}"
    msv_defs = page.evaluate("() => window.__keyDefaults")
    assert any(d["code"] == "KeyV" and d["prevented"] is True for d in msv_defs), f"({label}) Mod+Shift+V not prevented at source: {msv_defs}"

    page.set_viewport_size({"width": 650, "height": 480})
    closed_line = wait_for_marker(page, logs, "SMOKE_E_CLOSED live_js_funcs=")
    assert 'winDispAfterClose=""' in closed_line, closed_line
    wait_for_marker(page, logs, "SMOKE_C_OK platform_live_js_funcs=0")
    term_events, term_calls = wait_for_terminated(page)
    assert len(term_events) == 1 and term_events[0]["code"] == 0 and term_calls >= 1
    assert not any("SMOKE_FAIL" in ln for ln in logs), logs
    assert not errors, f"Session E ({label}) errors: {errors}"
    context.close()
    print(f"SESSION_E_2A2A_PASS label={label} granted={granted_clipboard}", flush=True)


def fnv1a_32(data: bytes) -> int:
    h = 0x811C9DC5
    for b in data:
        h ^= b
        h = (h * 0x01000193) & 0xFFFFFFFF
    return h


def assert_host_clean_zero(page, label: str) -> None:
    st = page.evaluate("() => window.__ambiHostController.getState()")
    assert st["hostWritersCount"] == 0, f"({label}) hostWritersCount != 0: {st}"
    assert st["fallbackBytes"] == 0, f"({label}) fallbackBytes != 0: {st}"
    assert st["pendingObjectURLs"] == 0, f"({label}) pendingObjectURLs != 0: {st}"
    assert st["relayActive"] is False, f"({label}) relayActive != false: {st}"
    assert st["downloadBarActive"] is False, f"({label}) downloadBarActive != false: {st}"


def dismiss_leftover_input_if_open(page) -> None:
    page.wait_for_timeout(120)
    page.evaluate("""() => {
      const inputs = document.querySelectorAll('input[type="file"]');
      for (const el of inputs) {
        el.dispatchEvent(new Event('cancel'));
      }
    }""")
    page.wait_for_function("() => !window.__ambiHostController.getState().physicalChooserOpen", timeout=5000)


def choose_open_files(page, mode: str, key: str, paths: list[str]) -> None:
    if mode == "webkit":
        # WebKit showPicker() bypasses Playwright expect_file_chooser(); attach directly to DOM input.
        page.keyboard.press(key)
        page.wait_for_selector('input[type="file"]', state="attached", timeout=5000)
        page.locator('input[type="file"]').set_input_files(paths)
        return
    with page.expect_file_chooser(timeout=5000) as fc_info:
        page.keyboard.press(key)
    fc_info.value.set_files(paths)


def run_session_f_2a2b(browser, label: str, url: str, mode: str, tmp: Path) -> None:
    """Run ADR-084 stage 2A-2b streaming file dialogs & visibility/unload checks.

    Modes:
      - "chromium-fallback": hide showOpenFilePicker/showSaveFilePicker; test <input> + Blob fallback.
      - "chromium-fsa": inject spec-shaped FSA mock (AbortError, SecurityError, NotAllowedError -> relay, write fail abort).
      - "firefox": native <input> + Blob fallback + inactive downloadBar.
      - "webkit": native <input> via locator('input[type="file"]').set_input_files + true inactive downloadBar.
    """
    parsed = urlparse(url)
    blocked_urls: list[str] = []
    logs: list[str] = []
    errors: list[str] = []

    f1_bytes = bytes((i * 13 + 5) & 0xFF for i in range(520 * 1024))
    f2_bytes = bytes((i * 29 + 9) & 0xFF for i in range(19))
    f1_path = tmp / f"open1-{label}.bin"
    f2_path = tmp / f"open2-{label}.bin"
    f1_path.write_bytes(f1_bytes)
    f2_path.write_bytes(f2_bytes)
    f1_fnv = f"{fnv1a_32(f1_bytes):08x}"
    f2_fnv = f"{fnv1a_32(f2_bytes):08x}"

    save_expected = bytes((i * 31 + 17 + 7) & 0xFF for i in range(520 * 1024))
    save_expected_fnv = f"{fnv1a_32(save_expected):08x}"

    ctx_kwargs: dict = {"viewport": {"width": 651, "height": 480}, "accept_downloads": True}
    context = browser.new_context(**ctx_kwargs)
    context.add_init_script(MAIN_PROBE_INIT)

    if mode == "chromium-fallback":
        context.add_init_script("""(() => {
          Object.defineProperty(window, 'showOpenFilePicker', { value: undefined, configurable: true });
          Object.defineProperty(window, 'showSaveFilePicker', { value: undefined, configurable: true });
        })();""")
    elif mode == "chromium-fsa":
        context.add_init_script("""(() => {
          window.__fsaOpenCount = 0;
          window.__fsaSaveWrites = [];
          window.__fsaAborted = 0;
          window.__fsaQuotaFailNext = false;
          window.__fsaQuotaFailCloseNext = false;
          window.showOpenFilePicker = async (opts) => {
            window.__fsaOpenCount += 1;
            const n = window.__fsaOpenCount;
            if (n === 1) {
              const payload = new Uint8Array(520 * 1024);
              for (let i = 0; i < payload.length; i += 1) payload[i] = (i * 13 + 5) & 0xff;
              const f = new File([payload], 'fsa-open.bin', { type: 'application/octet-stream' });
              return [{ name: f.name, async getFile() { return f; } }];
            }
            if (n === 2) {
              throw Object.assign(new Error('user canceled'), { name: 'AbortError' });
            }
            if (n === 3) {
              throw Object.assign(new Error('blocked'), { name: 'SecurityError' });
            }
            if (n === 4 || n === 7) {
              throw Object.assign(new Error('needs gesture'), { name: 'NotAllowedError' });
            }
            const f2 = new File([new Uint8Array([1, 2, 3, 4])], 'relay-ok.bin', { type: 'application/octet-stream' });
            return [{ name: f2.name, async getFile() { return f2; } }];
          };
          window.showSaveFilePicker = async (opts) => {
            const chunks = [];
            return {
              name: opts?.suggestedName || 'fsa-save.bin',
              async createWritable() {
                return {
                  async write(data) {
                    if (window.__fsaQuotaFailNext) {
                      window.__fsaQuotaFailNext = false;
                      throw Object.assign(new Error('quota'), { name: 'QuotaExceededError' });
                    }
                    chunks.push(new Uint8Array(data));
                  },
                  async close() {
                    if (window.__fsaQuotaFailCloseNext) {
                      window.__fsaQuotaFailCloseNext = false;
                      throw Object.assign(new Error('quota'), { name: 'QuotaExceededError' });
                    }
                    const total = chunks.reduce((a, b) => a + b.byteLength, 0);
                    const merged = new Uint8Array(total);
                    let off = 0;
                    for (const c of chunks) { merged.set(c, off); off += c.byteLength; }
                    window.__fsaSaveWrites.push(merged);
                  },
                  async abort() {
                    window.__fsaAborted += 1;
                    chunks.length = 0;
                  },
                };
              },
            };
          };
        })();""")

    install_routes(context, parsed.hostname or "127.0.0.1", blocked_urls, inject_worker_probe=True)
    page = context.new_page()
    page.on("console", lambda msg: (
        logs.append(msg.text),
        print(f"[F-{label}:{msg.type}] {msg.text}", flush=True),
        errors.append(msg.text) if msg.type == "error" else None,
    ))
    page.on("pageerror", lambda err: (errors.append(str(err)), print(f"[F-{label}:pageerror] {err}", flush=True)))

    page.goto(url, wait_until="domcontentloaded")
    wait_for_marker(page, logs, "SMOKE_SESSION_F_READY")
    page.wait_for_function("() => window.__ambiHostController.getState().canvasVisible === true", timeout=5000)
    page.mouse.click(120, 120)
    wait_for_marker(page, logs, "SMOKE_FOCUS focused=true")

    # 1. ctx cancel, Directories fail-closed, concurrent mutex.
    m = len(logs)
    page.keyboard.press("F3")
    wait_for_marker(page, logs, "SMOKE_F_CTX_CANCEL err=platform: operation canceled", since=m)
    # Firefox/WebKit keep canceled native <input> open until user cancels it; never clear physicalChooserOpen early.
    dismiss_leftover_input_if_open(page)
    m = len(logs)
    page.keyboard.press("F4")
    wait_for_marker(page, logs, "SMOKE_F_DIRS err=platform: unsupported", since=m)
    m = len(logs)
    page.keyboard.press("F5")
    wait_for_marker(page, logs, "SMOKE_F_CONCURRENT_SECOND err=platform: unavailable", since=m)
    # Headless browsers may auto-fire native input cancel -> (nil, nil) before 'q' runs.
    page.wait_for_timeout(120)
    if not any("SMOKE_F_CONCURRENT_FIRST " in ln for ln in logs[m:]):
        page.keyboard.press("q")
    first_line = wait_for_marker(page, logs, "SMOKE_F_CONCURRENT_FIRST ", since=m)
    assert ("err=<nil>" in first_line) or ("err=platform: operation canceled" in first_line), first_line
    dismiss_leftover_input_if_open(page)

    if mode == "chromium-fsa":
        # Reset mock counter after f3/f5 probe calls so FSA sequence checks start cleanly at 1.
        page.evaluate("() => { window.__fsaOpenCount = 0; }")
        # Open via FSA mock (520 KiB cross-chunk read + second OpenRead verify).
        m = len(logs)
        page.keyboard.press("F1")
        wait_for_marker(page, logs, f'SMOKE_F_OPEN_FILE idx=0 name="fsa-open.bin" size=532480 read=532480 fnv={f1_fnv} err=<nil>', since=m)
        wait_for_marker(page, logs, f"SMOKE_F_REREAD_OK read=532480 fnv={f1_fnv} match=true err=<nil>", since=m)
        wait_for_marker(page, logs, "SMOKE_F_OPEN_DONE count=1", since=m)

        # AbortError -> (nil, nil), SecurityError -> ErrUnavailable.
        m = len(logs)
        page.keyboard.press("F1")
        wait_for_marker(page, logs, "SMOKE_F_OPEN_CANCELED", since=m)
        m = len(logs)
        page.keyboard.press("F1")
        wait_for_marker(page, logs, "SMOKE_F_OPEN_ERR err=platform: unavailable", since=m)

        # NotAllowedError -> relayBar -> user click retry succeeds!
        m = len(logs)
        page.keyboard.press("F1")
        page.wait_for_function("() => window.__ambiHostController.getState().relayActive === true", timeout=5000)
        page.get_by_role("button", name="Choose file...").click()
        wait_for_marker(page, logs, 'SMOKE_F_OPEN_FILE idx=0 name="relay-ok.bin"', since=m)
        wait_for_marker(page, logs, "SMOKE_F_OPEN_DONE count=1", since=m)

        # Save 520 KiB via FSA mock and verify exact byte length and FNV-1a 32-bit hash.
        m = len(logs)
        page.keyboard.press("F2")
        wait_for_marker(page, logs, f"SMOKE_F_SAVE_DONE seq=1 name=\"smoke-save.bin\" bytes=532480 written=532480 fnv={save_expected_fnv} writeErr=<nil> closeErr=<nil>", since=m)
        saved_meta = page.evaluate("""() => {
          const data = window.__fsaSaveWrites[0];
          let h = 0x811c9dc5;
          for (let i = 0; i < data.byteLength; i += 1) {
            h ^= data[i];
            h = Math.imul(h, 0x01000193) >>> 0;
          }
          return { len: data.byteLength, fnv: h.toString(16).padStart(8, '0') };
        }""")
        assert saved_meta == {"len": 520 * 1024, "fnv": save_expected_fnv}, saved_meta

        # Simulated QuotaExceededError on writable.write and writable.close map to ErrDataTooLarge and abort commit.
        quota_msg = "platform: payload exceeds size or item count limit"
        page.evaluate("() => { window.__fsaQuotaFailNext = true; }")
        m = len(logs)
        page.keyboard.press("F2")
        q_line = wait_for_marker(page, logs, "SMOKE_F_SAVE_DONE seq=2", since=m)
        assert f"writeErr={quota_msg}" in q_line and f"closeErr={quota_msg}" in q_line, q_line
        page.evaluate("() => { window.__fsaQuotaFailCloseNext = true; }")
        m = len(logs)
        page.keyboard.press("F2")
        qc_line = wait_for_marker(page, logs, "SMOKE_F_SAVE_DONE seq=3", since=m)
        assert f"writeErr=<nil> closeErr={quota_msg}" in qc_line, qc_line
        assert page.evaluate("() => window.__fsaAborted >= 2") is True
        assert page.evaluate("() => window.__fsaSaveWrites.length === 1") is True

        # Keep handle open across hidden/visible check via F8 (n=6 -> returns relay-ok.bin).
        m = len(logs)
        page.keyboard.press("F8")
        wait_for_marker(page, logs, "SMOKE_F_KEPT_READY", since=m)
    else:
        # Native <input type="file"> fallback (chromium-fallback, firefox, webkit).
        m = len(logs)
        choose_open_files(page, mode, "F1", [str(f1_path), str(f2_path)])
        wait_for_marker(page, logs, f'SMOKE_F_OPEN_FILE idx=0 name="{f1_path.name}" size=532480 read=532480 fnv={f1_fnv} err=<nil>', since=m)
        wait_for_marker(page, logs, f"SMOKE_F_REREAD_OK read=532480 fnv={f1_fnv} match=true err=<nil>", since=m)
        wait_for_marker(page, logs, f'SMOKE_F_OPEN_FILE idx=1 name="{f2_path.name}" size=19 read=19 fnv={f2_fnv} err=<nil>', since=m)
        wait_for_marker(page, logs, "SMOKE_F_OPEN_DONE count=2", since=m)

        # Save 520 KiB via Blob <a download> (active gesture from F2) and verify exact downloaded bytes.
        m = len(logs)
        with page.expect_download(timeout=10000) as dl_f2_info:
            page.keyboard.press("F2")
        wait_for_marker(page, logs, f"SMOKE_F_SAVE_DONE seq=1 name=\"smoke-save.bin\" bytes=532480 written=532480 fnv={save_expected_fnv} writeErr=<nil> closeErr=<nil>", since=m)
        dl_f2_path = dl_f2_info.value.path()
        assert dl_f2_path is not None and Path(dl_f2_path).read_bytes() == save_expected, f"({label}) F2 smoke-save.bin byte mismatch"

        # Wait >5s with NO page.evaluate()/input so transient user activation naturally expires
        # (Playwright's page.evaluate activates userGesture in Chromium/Firefox/WebKit).
        page.wait_for_timeout(5500)

        # True inactive saves via non-activation viewport resize (654, 655):
        # strictly assert BOTH downloadBar items appear without overwriting each other.
        m = len(logs)
        page.set_viewport_size({"width": 654, "height": 480})
        wait_for_marker(page, logs, 'SMOKE_F_SAVE_DONE seq=2 name="inactive-654.bin"', since=m)
        m2 = len(logs)
        page.set_viewport_size({"width": 655, "height": 480})
        wait_for_marker(page, logs, 'SMOKE_F_SAVE_DONE seq=3 name="inactive-655.bin"', since=m2)
        page.wait_for_timeout(150)
        bar_cnt = page.evaluate("() => window.__ambiHostController.getState().downloadBarCount")
        assert bar_cnt == 2, f"({label}) expected 2 concurrent inactive downloadBar entries, got {bar_cnt}"
        expected_654 = bytes((i * 31 + 2 * 17 + 7) & 0xFF for i in range(4096))
        with page.expect_download() as dl1_info:
            page.locator('a[download="inactive-654.bin"]').click()
        dl1_path = dl1_info.value.path()
        assert dl1_path is not None and Path(dl1_path).read_bytes() == expected_654, f"({label}) inactive-654.bin mismatch"
        page.wait_for_function("() => window.__ambiHostController.getState().downloadBarCount === 1", timeout=5000)
        page.get_by_role("button", name="Dismiss").click()
        page.wait_for_function("() => window.__ambiHostController.getState().downloadBarCount === 0", timeout=5000)
        print(f"[F-{label}] INACTIVE_DOWNLOAD_BAR_2_VERIFIED", flush=True)

        # Wait for 10s revokeObjectURL timer to expire naturally so pre-exit runtime counters reach 0.
        page.wait_for_function(
            "() => { const s = window.__ambiHostController.getState(); return s.fallbackBytes === 0 && s.pendingObjectURLs === 0; }",
            timeout=15000,
        )

        # Keep handle open across hidden/visible check via F8.
        m = len(logs)
        choose_open_files(page, mode, "F8", [str(f2_path)])
        wait_for_marker(page, logs, "SMOKE_F_KEPT_READY", since=m)

    # 2. Cross-engine visibility occlusion: hidden 300ms RequestFrame() -> 0 rAF + Occluded()==true + handle alive -> resume 1 frame.
    page.evaluate("""() => {
      Object.defineProperty(document, 'visibilityState', { configurable: true, get: () => 'hidden' });
      document.dispatchEvent(new Event('visibilitychange'));
    }""")
    page.wait_for_timeout(80)
    stats_h0 = request_worker_stats(page, "stats")
    m_occ = len(logs)
    page.set_viewport_size({"width": 653, "height": 480})
    wait_for_marker(page, logs, "SMOKE_F_STATUS occluded=true", since=m_occ)
    page.wait_for_timeout(300)
    stats_h1 = request_worker_stats(page, "stats")
    assert stats_h1["rafCalls"] == stats_h0["rafCalls"], f"({label}) rAF fired while hidden: {stats_h0} -> {stats_h1}"

    m_res = len(logs)
    page.evaluate("""() => {
      Object.defineProperty(document, 'visibilityState', { configurable: true, get: () => 'visible' });
      document.dispatchEvent(new Event('visibilitychange'));
    }""")
    wait_for_marker(page, logs, "SMOKE_F_RESUME_FRAME contentLost=true resetPred=true vis_delta=0 occluded=false", since=m_res)
    page.wait_for_timeout(120)
    res_frames = [ln for ln in logs[m_res:] if "SMOKE_F_RESUME_FRAME " in ln]
    assert len(res_frames) == 1, f"({label}) expected exactly 1 resume frame, got {res_frames}"

    # Verify kept read-only handle survived occlusion, then close it explicitly before pre-exit checks.
    page.mouse.click(120, 120)
    m_st = len(logs)
    page.keyboard.press("F9")
    wait_for_marker(page, logs, "SMOKE_F_STATUS occluded=false", since=m_st)
    kept_line = [ln for ln in logs[m_st:] if "SMOKE_F_STATUS occluded=false" in ln][0]
    assert "keptOK=true" in kept_line, f"({label}) read handle lost across occlusion: {kept_line}"
    m_cl = len(logs)
    page.keyboard.press("F12")
    wait_for_marker(page, logs, "SMOKE_F_KEPT_CLOSED", since=m_cl)

    if mode == "chromium-fsa":
        # Trigger NotAllowedError (n=7) -> relayBar, then verify Hide() (F6) dismisses
        # the unclicked relayBar cleanly with ErrCanceled (zero focus steal).
        m_relay = len(logs)
        page.keyboard.press("F1")
        page.wait_for_function("() => window.__ambiHostController.getState().relayActive === true", timeout=5000)
        page.keyboard.press("F6")
        wait_for_marker(page, logs, "SMOKE_F_HIDDEN", since=m_relay)
        wait_for_marker(page, logs, "SMOKE_F_OPEN_ERR err=platform: operation canceled", since=m_relay)
        assert page.evaluate("() => window.__ambiHostController.getState().relayActive") is False
        assert page.evaluate("() => window.__ambiHostController.getState().canvasVisible") is False

    # 3. Two-phase exit zero-counter verification:
    #    Phase 1: BEFORE triggering exit (width=652), verify runtime counters and worker pending handles are already 0.
    page.wait_for_timeout(100)
    pre_exit_stats = request_worker_stats(page, "stats")
    for k in ("pendingRaf", "pendingTimeouts", "pendingIntervals"):
        assert pre_exit_stats[k] == 0, f"({label}:pre-exit) worker {k} != 0: {pre_exit_stats}"
    assert_host_clean_zero(page, f"{label}:pre-exit")

    #    Phase 2: Trigger exit (width=652) and verify workerFilesBeforeStop == 0 and LiveJSFuncs == 0.
    page.set_viewport_size({"width": 652, "height": 480})
    wait_for_marker(page, logs, "SMOKE_F_BEFORE_EXIT live_js_funcs=")
    wait_for_marker(page, logs, "SMOKE_F_CLOSED live_js_funcs=")
    wait_for_marker(page, logs, "SMOKE_C_OK platform_live_js_funcs=0")
    term_events, term_calls = wait_for_terminated(page)
    assert len(term_events) == 1 and term_events[0]["code"] == 0 and term_calls >= 1, term_events
    assert term_events[0].get("workerFilesBeforeStop") == 0, f"({label}) workerFilesBeforeStop != 0: {term_events[0]}"
    assert_host_clean_zero(page, f"{label}:post-exit")
    assert not any("SMOKE_FAIL" in ln for ln in logs), logs
    assert not errors, f"Session F ({label}) errors: {errors}"
    context.close()
    print(f"SESSION_F_2A2B_PASS label={label} mode={mode}", flush=True)


def run_session_g1_aria(browser, label: str, url: str, expect_backend: str, use_cdp: bool = False, hide_edit_context: bool = False) -> None:
    """Run ADR-084 stage 4A-1 end-to-end ARIA layer, sentinel, modal, live region, and FocusArbiter checks."""
    logs: list[str] = []
    errors: list[str] = []
    context = browser.new_context(viewport={"width": 657, "height": 480})
    if hide_edit_context:
        context.add_init_script("""(() => {
          Object.defineProperty(window, 'EditContext', { value: undefined, configurable: true, writable: true });
        })();""")
    context.add_init_script(MAIN_PROBE_INIT)
    page = context.new_page()
    page.on("console", lambda msg: logs.append(msg.text))
    page.on("pageerror", lambda err: errors.append(str(err)))
    page.goto(url, wait_until="load")
    wait_for_marker(page, logs, "SMOKE_SESSION_G1_READY")

    # 1. Sentinel is Tab-reachable strictly before <canvas>; focus alone does NOT activate.
    sentinel_info = page.evaluate("""() => {
      const s = document.querySelector('button.ambi-ax-sentinel');
      const c = document.querySelector('canvas');
      if (!s || !c) return null;
      const kids = Array.from(c.parentNode.children);
      return {
        hidden: s.hidden,
        tabIndex: s.tabIndex,
        beforeCanvas: kids.indexOf(s) < kids.indexOf(c),
        text: s.textContent,
      };
    }""")
    assert sentinel_info and sentinel_info["hidden"] is False and sentinel_info["tabIndex"] == 0 and sentinel_info["beforeCanvas"], sentinel_info
    # Real Tab enters sentinel from a preceding control, Tab leaves onto <canvas>, Shift+Tab leaves back (no WCAG 2.1.2 trap).
    page.evaluate("""() => {
      const s = document.querySelector('button.ambi-ax-sentinel');
      const pre = document.createElement('button');
      pre.id = 'pre-sentinel-probe';
      pre.type = 'button';
      pre.tabIndex = 0;
      pre.textContent = 'Pre';
      s.parentNode.insertBefore(pre, s);
      pre.focus();
    }""")
    page.keyboard.press("Tab")
    act1 = page.evaluate("() => ({ tag: document.activeElement?.tagName, cls: document.activeElement?.className, id: document.activeElement?.id })")
    assert act1["cls"] == "ambi-ax-sentinel", act1
    page.wait_for_timeout(60)
    assert page.evaluate("() => window.__ambiHostController.getState().ariaActive") is False
    page.keyboard.press("Shift+Tab")
    act_back = page.evaluate("() => ({ tag: document.activeElement?.tagName, cls: document.activeElement?.className, id: document.activeElement?.id })")
    assert act_back["id"] == "pre-sentinel-probe", act_back
    page.keyboard.press("Tab")
    act_re = page.evaluate("() => ({ tag: document.activeElement?.tagName, cls: document.activeElement?.className, id: document.activeElement?.id })")
    assert act_re["cls"] == "ambi-ax-sentinel", act_re
    page.keyboard.press("Tab")
    act2 = page.evaluate("() => ({ tag: document.activeElement?.tagName, cls: document.activeElement?.className, id: document.activeElement?.id })")
    assert act2["tag"] == "CANVAS", act2
    page.evaluate("() => { document.getElementById('pre-sentinel-probe')?.focus(); }")
    page.keyboard.press("Tab")
    act3 = page.evaluate("() => ({ tag: document.activeElement?.tagName, cls: document.activeElement?.className, id: document.activeElement?.id })")
    assert act3["cls"] == "ambi-ax-sentinel", act3
    page.evaluate("() => { document.getElementById('pre-sentinel-probe')?.remove(); }")

    # Activate via Enter keydown on sentinel.
    m_act = len(logs)
    page.keyboard.press("Enter")
    wait_for_marker(page, logs, "SMOKE_G1_PUB_CHANGED active=true", since=m_act)
    page.wait_for_function("() => document.querySelectorAll('.ambi-aria-layer [role=\"button\"]').length === 1", timeout=5000)

    # 2. Representative roles: toggle button aria-pressed, grid + dataList role="none" + aux group kept, slider range input, and real rects.
    dom_check = page.evaluate("""() => {
      const layer = document.querySelector('.ambi-aria-layer');
      const btn = layer.querySelector('[role="button"]');
      const grid = layer.querySelector('[role="grid"]');
      const dlist = layer.querySelector('[role="none"]');
      const aux = layer.querySelector('[role="group"]');
      const slider = layer.querySelector('input[type="range"]');
      const livePolite = document.querySelector('[aria-live="polite"]');
      const liveAssertive = document.querySelector('[aria-live="assertive"]');
      const lr = layer.getBoundingClientRect();
      const br = btn?.getBoundingClientRect();
      return {
        btnPressed: btn?.getAttribute('aria-pressed'),
        btnHasChecked: btn?.hasAttribute('aria-checked'),
        gridRowCount: grid?.getAttribute('aria-rowcount'),
        hasNone: Boolean(dlist) && !dlist.hasAttribute('tabindex') && !dlist.hasAttribute('aria-label'),
        auxLabel: aux?.getAttribute('aria-label'),
        sliderMin: slider?.min,
        sliderMax: slider?.max,
        sliderStep: slider?.step,
        sliderVal: slider?.value,
        liveExternal: Boolean(livePolite && liveAssertive && !layer.contains(livePolite) && !layer.contains(liveAssertive)),
        btnRectRel: br ? [Math.round(br.left - lr.left), Math.round(br.top - lr.top), Math.round(br.width), Math.round(br.height)] : null,
      };
    }""")
    assert dom_check["btnPressed"] == "false" and dom_check["btnHasChecked"] is False, dom_check
    assert dom_check["gridRowCount"] == "11" and dom_check["hasNone"] is True and dom_check["auxLabel"] == "Summary", dom_check
    assert dom_check["sliderMin"] == "0" and dom_check["sliderMax"] == "100" and dom_check["sliderStep"] == "any" and dom_check["sliderVal"] == "42", dom_check
    assert dom_check["liveExternal"] is True, dom_check
    assert dom_check["btnRectRel"] == [20, 20, 120, 36], dom_check

    # 3. Modal + cross-subtree popup listbox (opt2) + assertive Announce not silenced by modal inert.
    m_mod = len(logs)
    page.keyboard.press("F2")
    wait_for_marker(page, logs, "SMOKE_G1_MODAL open=true", since=m_mod)
    wait_for_marker(page, logs, "SMOKE_G1_ANNOUNCE res=2", since=m_mod)
    page.wait_for_function("() => document.querySelector('.ambi-aria-layer [role=\"dialog\"]') !== null", timeout=5000)
    page.wait_for_function("() => document.querySelector('[aria-live=\"assertive\"]')?.textContent === 'Modal Alert'", timeout=5000)
    mod_check = page.evaluate("""() => {
      const layer = document.querySelector('.ambi-aria-layer');
      const btn = layer.querySelector('[role="button"]');
      const cb = layer.querySelector('[role="combobox"]');
      const pop = layer.querySelector('[role="listbox"]');
      const opts = pop ? Array.from(pop.querySelectorAll('[role="option"]')) : [];
      const opt2 = opts.find((e) => e.getAttribute('aria-label') === 'Opt2');
      const assertive = document.querySelector('[aria-live="assertive"]');
      const lr = layer.getBoundingClientRect();
      const cbr = cb?.getBoundingClientRect();
      const popr = pop?.getBoundingClientRect();
      return {
        btnInert: Boolean(btn?.inert),
        popInert: Boolean(pop?.inert),
        cbOwnsPop: Boolean(cb && pop && cb.getAttribute('aria-owns') === pop.id),
        cbControlsPop: Boolean(cb && pop && cb.getAttribute('aria-controls') === pop.id),
        opt2Exists: Boolean(opt2),
        liveText: assertive?.textContent || "",
        cbRectRel: cbr ? [Math.round(cbr.left - lr.left), Math.round(cbr.top - lr.top)] : null,
        popRectRel: popr ? [Math.round(popr.left - lr.left), Math.round(popr.top - lr.top)] : null,
      };
    }""")
    assert mod_check["btnInert"] is True and mod_check["popInert"] is False, mod_check
    assert mod_check["cbOwnsPop"] is True and mod_check["cbControlsPop"] is True, mod_check
    assert mod_check["opt2Exists"] is True and mod_check["liveText"] == "Modal Alert", mod_check
    assert mod_check["cbRectRel"] == [10, 10] and mod_check["popRectRel"] == [220, 200], mod_check

    m_opt = len(logs)
    page.evaluate("""() => {
      const opts = Array.from(document.querySelectorAll('.ambi-aria-layer [role="option"]'));
      const opt2 = opts.find((e) => e.getAttribute('aria-label') === 'Opt2');
      opt2.click();
    }""")
    wait_for_marker(page, logs, "SMOKE_G1_ACTION id=opt2 action=select", since=m_opt)

    # 4. TextBridge priority over aria-layer with Chinese IME commit, then focus falls back to Toggle G1 button.
    m_tf = len(logs)
    page.keyboard.press("F3")
    wait_for_marker(page, logs, "SMOKE_G1_TEXT open=true", since=m_tf)
    page.wait_for_function("() => window.__ambiHostController.getState().textBridgeActive === true", timeout=5000)
    assert page.evaluate("() => window.__ambiHostController.getState().textBridgeBackend") == expect_backend
    m_ime = len(logs)
    if use_cdp:
        cdp = context.new_cdp_session(page)
        cdp.send("Input.imeSetComposition", {"text": "你好", "selectionStart": 2, "selectionEnd": 2})
        wait_for_marker(page, logs, 'SMOKE_PREEDIT text="你好"', since=m_ime)
        cdp.send("Input.insertText", {"text": "你好"})
        wait_for_marker(page, logs, 'SMOKE_TEXT text="你好"', since=m_ime)
    else:
        assert page.evaluate("() => document.activeElement?.className === 'ambi-edit-host' && document.activeElement?.tagName === 'INPUT'") is True
        page.evaluate("""() => {
          const eh = document.querySelector('.ambi-edit-host');
          eh.dispatchEvent(new CompositionEvent('compositionstart', { bubbles: true, data: '' }));
          eh.dispatchEvent(new CompositionEvent('compositionupdate', { bubbles: true, data: '你好' }));
          eh.value = '你好';
          eh.dispatchEvent(new CompositionEvent('compositionend', { bubbles: true, data: '你好' }));
        }""")
        wait_for_marker(page, logs, 'SMOKE_TEXT text="你好"', since=m_ime)

    m_close_tf = len(logs)
    page.keyboard.press("F4")
    wait_for_marker(page, logs, "SMOKE_G1_TEXT open=false", since=m_close_tf)
    page.wait_for_function("() => document.activeElement?.getAttribute('aria-label') === 'Toggle G1'", timeout=5000)

    # 5. Virtual scrolling burst reports 0 stalls using explicit capability branching and positive control (F7 avoids browser reload).
    supports_longtask = page.evaluate("() => Boolean(window.__supportsLongTask)")
    if supports_longtask:
        pc0 = page.evaluate("() => window.__longTasks || 0")
        page.evaluate("() => { setTimeout(() => { const t = performance.now(); while (performance.now() - t < 85) {} }, 0); }")
        page.wait_for_timeout(120)
        pos_delta = page.evaluate("(b) => (window.__longTasks || 0) - b", pc0)
        assert pos_delta >= 1, f"({label}) longtask positive control failed: delta={pos_delta}"
        page.wait_for_timeout(80)
        base_lt = page.evaluate("() => window.__longTasks || 0")
        m_scr = len(logs)
        page.keyboard.press("F7")
        wait_for_marker(page, logs, "SMOKE_G1_SCROLL_DONE steps=20", since=m_scr)
        page.wait_for_timeout(120)
        scroll_delta = page.evaluate("(b) => (window.__longTasks || 0) - b", base_lt)
        assert scroll_delta == 0, f"({label}) long tasks detected during virtual scroll: delta={scroll_delta}"
        print(f"SMOKE_G1_STALL_CHECK label={label} probe_mode=longtask pos_delta={pos_delta} scroll_delta={scroll_delta}", flush=True)
    else:
        page.evaluate("() => window.__mainStallProbe.start(70)")
        page.wait_for_timeout(25)
        page.evaluate("() => { const t = performance.now(); while (performance.now() - t < 110) {} }")
        page.wait_for_timeout(30)
        pos_res = page.evaluate("() => window.__mainStallProbe.stop()")
        assert pos_res["stalls"] >= 1 and pos_res["maxLagMs"] >= 70, f"({label}) timer_lag positive control failed: {pos_res}"
        page.wait_for_timeout(50)
        page.evaluate("() => window.__mainStallProbe.start(70)")
        m_scr = len(logs)
        page.keyboard.press("F7")
        wait_for_marker(page, logs, "SMOKE_G1_SCROLL_DONE steps=20", since=m_scr)
        page.wait_for_timeout(120)
        scr_res = page.evaluate("() => window.__mainStallProbe.stop()")
        assert scr_res["stalls"] == 0, f"({label}) main-thread stall detected during virtual scroll: {scr_res}"
        print(
            f"SMOKE_G1_STALL_CHECK label={label} probe_mode=timer_lag "
            f"pos_stalls={pos_res['stalls']} pos_max_lag_ms={pos_res['maxLagMs']} scroll_max_lag_ms={scr_res['maxLagMs']}",
            flush=True,
        )

    # 6. Exit clean zero check (including ARIA layer and live regions detached from DOM).
    page.set_viewport_size({"width": 658, "height": 480})
    wait_for_marker(page, logs, "SMOKE_G1_BEFORE_EXIT live_js_funcs=")
    wait_for_marker(page, logs, "SMOKE_G1_CLOSED live_js_funcs=")
    wait_for_marker(page, logs, "SMOKE_C_OK platform_live_js_funcs=0")
    term_events, term_calls = wait_for_terminated(page)
    assert len(term_events) == 1 and term_events[0]["code"] == 0 and term_calls >= 1, term_events
    assert_host_clean_zero(page, f"{label}:post-exit")
    st = page.evaluate("() => window.__ambiHostController.getState()")
    assert st["ariaNodeCount"] == 0 and st["announceTimersCount"] == 0 and st["hasSentinel"] is False, st
    dom_clean = page.evaluate("""() => ({
      layer: Boolean(document.querySelector('.ambi-aria-layer')),
      polite: Boolean(document.querySelector('[aria-live="polite"]')),
      assertive: Boolean(document.querySelector('[aria-live="assertive"]')),
      ariaActive: Boolean(window.__ambiHostController.getState().ariaActive),
      probeRunning: Boolean(window.__mainStallProbe.isRunning()),
    })""")
    assert dom_clean == {
        "layer": False,
        "polite": False,
        "assertive": False,
        "ariaActive": False,
        "probeRunning": False,
    }, dom_clean
    assert not any("Blocked aria-hidden" in ln for ln in logs), f"({label}) Blocked aria-hidden warning: {logs}"
    assert not any("SMOKE_FAIL" in ln for ln in logs), logs
    assert not errors, f"Session G-1 ({label}) errors: {errors}"
    context.close()
    print(f"SESSION_G1_ARIA_PASS label={label} backend={expect_backend}", flush=True)


def run_session_g2_aria_bridge(browser, label: str, url: str, expect_backend: str, use_cdp: bool = False, hide_edit_context: bool = False) -> None:
    """Run ADR-084 stage 4A-2 TextBridge x aria-layer physical isolation acceptance (6 scenarios, 0 SKIP)."""
    logs: list[str] = []
    errors: list[str] = []
    context = browser.new_context(viewport={"width": 659, "height": 480})
    if hide_edit_context:
        context.add_init_script("""(() => {
          Object.defineProperty(window, 'EditContext', { value: undefined, configurable: true, writable: true });
        })();""")
    context.add_init_script(MAIN_PROBE_INIT)
    page = context.new_page()
    cdp = context.new_cdp_session(page) if use_cdp else None
    page.on("console", lambda msg: logs.append(msg.text))
    page.on("pageerror", lambda err: errors.append(str(err)))
    page.goto(url, wait_until="load")
    wait_for_marker(page, logs, "SMOKE_SESSION_G2_READY")

    # Activate accessibility via sentinel button.
    m_act = len(logs)
    page.evaluate("() => document.querySelector('button.ambi-ax-sentinel').click()")
    wait_for_marker(page, logs, "SMOKE_G1_PUB_CHANGED active=true", since=m_act)
    page.wait_for_function("() => document.querySelectorAll('.ambi-aria-layer [role=\"button\"]').length === 1", timeout=5000)

    # Scenario 1 & 2: Single-line g2-tf mirrors onto sibling editHost, suppresses placeholder,
    # state B holds direct text node (ec.text empty), state C-2 uses <input type="text"> with empty slot.
    m_f1 = len(logs)
    page.keyboard.press("F1")
    wait_for_marker(page, logs, "SMOKE_G2_STATE mode=single", since=m_f1)
    page.wait_for_function(
        "() => { const h = document.querySelector('.ambi-edit-host'); return Boolean(h && h.getAttribute('aria-label') === 'G2 Field'); }",
        timeout=5000,
    )
    s1 = page.evaluate("""() => {
      const layer = document.querySelector('.ambi-aria-layer');
      const host = document.querySelector('.ambi-edit-host');
      const canvas = document.querySelector('canvas');
      const ph = layer.querySelector('[aria-label="G2 Field"]');
      const lr = layer.getBoundingClientRect();
      const hr = host.getBoundingClientRect();
      const textNodes = Array.from(host.childNodes).filter((n) => n.nodeType === 3).map((n) => n.nodeValue);
      return {
        sameParent: Boolean(layer && host && layer.parentNode === host.parentNode),
        canvasECNull: canvas.editContext == null,
        hostTag: host.tagName,
        hostType: host.type || "",
        hostRole: host.getAttribute('role'),
        hostAriaHidden: host.hasAttribute('aria-hidden'),
        hostValue: host.value ?? "",
        hostECNull: host.editContext == null,
        hostECText: host.editContext ? host.editContext.text : "",
        hostTextNodes: textNodes,
        hostRectRel: [Math.round(hr.left - lr.left), Math.round(hr.top - lr.top), Math.round(hr.width), Math.round(hr.height)],
        phHidden: ph ? ph.getAttribute('aria-hidden') : null,
        phHasTabindex: ph ? ph.hasAttribute('tabindex') : null,
        activeIsHost: document.activeElement === host,
      };
    }""")
    assert s1["sameParent"] is True and s1["canvasECNull"] is True and s1["hostAriaHidden"] is False and s1["activeIsHost"] is True, s1
    assert s1["hostRole"] == "textbox" and s1["phHidden"] == "true" and s1["phHasTabindex"] is False, s1
    if expect_backend == "editcontext":
        assert s1["hostTag"] == "DIV" and s1["hostECNull"] is False and s1["hostECText"] == "" and s1["hostTextNodes"] == ["hello"], s1
        assert s1["hostRectRel"] == [20, 70, 200, 32], s1
    else:
        assert s1["hostTag"] == "INPUT" and s1["hostType"] == "text" and s1["hostValue"] == "" and s1["hostTextNodes"] == [], s1

    # Scenario 3: State B defers patch text during active composition and flushes immediately on cancel;
    # State C keeps empty slot invariant throughout composition and cancel.
    m_def = len(logs)
    if use_cdp:
        assert cdp is not None
        cdp.send("Input.imeSetComposition", {"text": "nihao", "selectionStart": 2, "selectionEnd": 2})
        wait_for_marker(page, logs, 'SMOKE_PREEDIT text="nihao"', since=m_def)
        wait_for_marker(page, logs, 'SMOKE_G2_DEFERRED_PATCH value="Updated"', since=m_def)
        page.wait_for_timeout(80)
        if expect_backend == "editcontext":
            during = page.evaluate("() => Array.from(document.querySelector('.ambi-edit-host').childNodes).filter((n) => n.nodeType === 3).map((n) => n.nodeValue)")
            assert during == ["hello"], f"({label}) state B did not defer patch text during composition: {during}"
        cdp.send("Input.imeSetComposition", {"text": "", "selectionStart": 0, "selectionEnd": 0})
        wait_for_marker(page, logs, 'SMOKE_PREEDIT text="" caret=0', since=m_def)
        if expect_backend == "editcontext":
            page.wait_for_function(
                "() => Array.from(document.querySelector('.ambi-edit-host').childNodes).filter((n) => n.nodeType === 3).map((n) => n.nodeValue).join('') === 'Updated'",
                timeout=5000,
            )
        else:
            c_after = page.evaluate("() => { const h = document.querySelector('.ambi-edit-host'); return { val: h.value, nodes: h.childNodes.length }; }")
            assert c_after == {"val": "", "nodes": 0}, c_after
    else:
        page.evaluate("""() => {
          const eh = document.querySelector('.ambi-edit-host');
          eh.focus();
          eh.dispatchEvent(new CompositionEvent('compositionstart', { bubbles: true, data: '' }));
          eh.dispatchEvent(new CompositionEvent('compositionupdate', { bubbles: true, data: 'ni' }));
          eh.value = 'nihao';
          eh.setSelectionRange(2, 2);
          eh.dispatchEvent(new InputEvent('input', { bubbles: true, inputType: 'insertCompositionText', isComposing: true }));
        }""")
        wait_for_marker(page, logs, 'SMOKE_PREEDIT text="nihao"', since=m_def)
        wait_for_marker(page, logs, 'SMOKE_G2_DEFERRED_PATCH value="Updated"', since=m_def)
        page.wait_for_timeout(80)
        page.evaluate("""() => {
          const eh = document.querySelector('.ambi-edit-host');
          eh.value = '';
          eh.dispatchEvent(new CompositionEvent('compositionend', { bubbles: true, data: '' }));
        }""")
        wait_for_marker(page, logs, 'SMOKE_PREEDIT text="" caret=0', since=m_def)
        c_after = page.evaluate("() => { const h = document.querySelector('.ambi-edit-host'); return { val: h.value, nodes: h.childNodes.length }; }")
        assert c_after == {"val": "", "nodes": 0}, c_after

    # Scenario 4: Multiline g2-ml swaps C-2 host to <textarea> and restores previous g2-tf placeholder losslessly.
    m_f2 = len(logs)
    page.keyboard.press("F2")
    wait_for_marker(page, logs, "SMOKE_G2_STATE mode=multiline", since=m_f2)
    page.wait_for_function(
        "() => { const h = document.querySelector('.ambi-edit-host'); return Boolean(h && h.getAttribute('aria-label') === 'G2 Multiline'); }",
        timeout=5000,
    )
    s4 = page.evaluate("""() => {
      const layer = document.querySelector('.ambi-aria-layer');
      const host = document.querySelector('.ambi-edit-host');
      const prev = layer.querySelector('[aria-label="G2 Field"]');
      return {
        hostTag: host.tagName,
        enterKeyHint: host.enterKeyHint || "",
        prevHidden: prev ? prev.hasAttribute('aria-hidden') : null,
        prevTabindex: prev ? prev.getAttribute('tabindex') : null,
      };
    }""")
    assert s4["prevHidden"] is False and s4["prevTabindex"] == "-1", s4
    if expect_backend == "textarea":
        assert s4["hostTag"] == "TEXTAREA" and s4["enterKeyHint"] == "enter", s4

    # Scenario 5: Editable combobox with child listbox bridges aria-owns/aria-controls without highlight;
    # multiline combobox on C-2 <textarea> omits role (W3C ARIA in HTML 1.2); Secure (state D) creates 0 editHosts.
    m_f3 = len(logs)
    page.keyboard.press("F3")
    wait_for_marker(page, logs, "SMOKE_G2_STATE mode=combo", since=m_f3)
    page.wait_for_function(
        "() => { const h = document.querySelector('.ambi-edit-host'); return Boolean(h && h.getAttribute('aria-label') === 'G2 Combo'); }",
        timeout=5000,
    )
    s5 = page.evaluate("""() => {
      const layer = document.querySelector('.ambi-aria-layer');
      const host = document.querySelector('.ambi-edit-host');
      const pop = layer.querySelector('[role="listbox"]');
      const ph = pop ? pop.parentNode : null;
      return {
        hostTag: host.tagName,
        hostRole: host.getAttribute('role'),
        autocomplete: host.getAttribute('aria-autocomplete'),
        ownsPop: Boolean(pop && host.getAttribute('aria-owns') === pop.id),
        controlsPop: Boolean(pop && host.getAttribute('aria-controls') === pop.id),
        phHidden: ph ? ph.hasAttribute('aria-hidden') : null,
        phRole: ph ? ph.getAttribute('role') : null,
      };
    }""")
    assert s5["autocomplete"] == "list" and s5["ownsPop"] is True and s5["controlsPop"] is True, s5
    assert s5["phHidden"] is False and s5["phRole"] is None and s5["hostRole"] == "combobox", s5

    m_f8 = len(logs)
    page.keyboard.press("F8")
    wait_for_marker(page, logs, "SMOKE_G2_STATE mode=combo-ml", since=m_f8)
    if expect_backend == "textarea":
        page.wait_for_function("() => document.querySelector('.ambi-edit-host')?.tagName === 'TEXTAREA'", timeout=5000)
        assert page.evaluate("() => document.querySelector('.ambi-edit-host').hasAttribute('role')") is False

    m_f5 = len(logs)
    page.keyboard.press("F5")
    wait_for_marker(page, logs, "SMOKE_G2_STATE mode=secure", since=m_f5)
    page.wait_for_function("() => !window.__ambiHostController.getState().textBridgeActive", timeout=5000)
    assert page.evaluate("() => document.querySelectorAll('.ambi-edit-host').length === 0 && document.querySelector('canvas').editContext == null") is True
    sec_info = page.evaluate("""() => {
      const sec = document.querySelector('.ambi-aria-layer [aria-label="G2 Secret"]');
      return sec ? { role: sec.getAttribute('role'), desc: sec.getAttribute('aria-roledescription'), hasRO: sec.hasAttribute('aria-readonly') } : null;
    }""")
    assert sec_info == {"role": "textbox", "desc": "password", "hasRO": False}, sec_info

    # Scenario 6: Return to State A restores focus to aria-layer button, slider AXSetValue works via D4640 canSetValue, exit clean zero.
    m_f4 = len(logs)
    page.keyboard.press("F4")
    wait_for_marker(page, logs, "SMOKE_G2_STATE mode=off", since=m_f4)
    page.wait_for_function("() => document.activeElement?.getAttribute('aria-label') === 'G2 Btn'", timeout=5000)

    m_sv = len(logs)
    page.evaluate("""() => {
      const s = document.querySelector('.ambi-aria-layer input[type="range"]');
      s.value = '75';
      s.dispatchEvent(new Event('input', { bubbles: true }));
    }""")
    wait_for_marker(page, logs, 'SMOKE_G2_SET_VALUE id=g2-slider value="75"', since=m_sv)

    page.set_viewport_size({"width": 660, "height": 480})
    wait_for_marker(page, logs, "SMOKE_G2_BEFORE_EXIT live_js_funcs=")
    wait_for_marker(page, logs, "SMOKE_G2_CLOSED live_js_funcs=")
    wait_for_marker(page, logs, "SMOKE_C_OK platform_live_js_funcs=0")
    term_events, term_calls = wait_for_terminated(page)
    assert len(term_events) == 1 and term_events[0]["code"] == 0 and term_calls >= 1, term_events
    assert_host_clean_zero(page, f"{label}:g2-post-exit")
    dom_clean = page.evaluate("""() => ({
      layer: Boolean(document.querySelector('.ambi-aria-layer')),
      editHost: Boolean(document.querySelector('.ambi-edit-host')),
      polite: Boolean(document.querySelector('[aria-live="polite"]')),
      assertive: Boolean(document.querySelector('[aria-live="assertive"]')),
      ariaActive: Boolean(window.__ambiHostController.getState().ariaActive),
    })""")
    assert dom_clean == {
        "layer": False,
        "editHost": False,
        "polite": False,
        "assertive": False,
        "ariaActive": False,
    }, dom_clean
    assert not any("Blocked aria-hidden" in ln for ln in logs), f"({label}) Blocked aria-hidden warning: {logs}"
    assert not any("SMOKE_FAIL" in ln for ln in logs), logs
    assert not errors, f"Session G-2 ({label}) errors: {errors}"
    context.close()
    print(f"SESSION_G2_PASS label={label} backend={expect_backend} scenarios=6", flush=True)


class CountingProxyServer:
    """Zero-mutation transparent HTTP reverse proxy that counts requests without context.route."""

    _HOP_BY_HOP = frozenset({
        "connection",
        "keep-alive",
        "proxy-authenticate",
        "proxy-authorization",
        "te",
        "trailer",
        "transfer-encoding",
        "upgrade",
        "date",
        "server",
    })

    def __init__(self, upstream_url: str) -> None:
        parsed = urlparse(upstream_url)
        assert parsed.hostname and parsed.port, f"invalid upstream URL: {upstream_url}"
        self.upstream_host = parsed.hostname
        self.upstream_port = parsed.port
        self.lock = threading.Lock()
        self.counts: dict[str, int] = {}
        self.records: list[dict[str, str | int]] = []
        proxy = self

        class Handler(http.server.BaseHTTPRequestHandler):
            protocol_version = "HTTP/1.1"

            def log_message(self, format: str, *args) -> None:  # noqa: A002
                return

            def _forward(self, method: str) -> None:
                parsed_req = urlparse(self.path)
                req_path = parsed_req.path or "/"
                fwd_headers = {}
                for k, v in self.headers.items():
                    kl = k.lower()
                    if kl in proxy._HOP_BY_HOP or kl == "host":
                        continue
                    fwd_headers[k] = v
                fwd_headers["Connection"] = "close"
                conn = http.client.HTTPConnection(proxy.upstream_host, proxy.upstream_port, timeout=15)
                try:
                    conn.request(method, self.path, headers=fwd_headers)
                    resp = conn.getresponse()
                    body = b"" if method == "HEAD" or resp.status == 304 else resp.read()
                    resp_headers = list(resp.getheaders())
                    status = resp.status
                finally:
                    conn.close()

                hdr_map = {k.lower(): v for k, v in resp_headers}
                with proxy.lock:
                    proxy.counts[req_path] = proxy.counts.get(req_path, 0) + 1
                    proxy.records.append({
                        "method": method,
                        "path": req_path,
                        "status": status,
                        "cache_control": hdr_map.get("cache-control", ""),
                        "etag": hdr_map.get("etag", ""),
                        "content_encoding": hdr_map.get("content-encoding", ""),
                        "vary": hdr_map.get("vary", ""),
                    })

                self.send_response(status)
                has_cl = False
                for k, v in resp_headers:
                    kl = k.lower()
                    if kl in proxy._HOP_BY_HOP:
                        continue
                    if kl == "content-length":
                        has_cl = True
                    self.send_header(k, v)
                if not has_cl and status != 304:
                    self.send_header("Content-Length", str(len(body)))
                self.send_header("Connection", "close")
                self.end_headers()
                if method != "HEAD" and status != 304 and body:
                    self.wfile.write(body)

            def do_GET(self) -> None:  # noqa: N802
                self._forward("GET")

            def do_HEAD(self) -> None:  # noqa: N802
                self._forward("HEAD")

        self.server = http.server.ThreadingHTTPServer(("127.0.0.1", 0), Handler)
        self.port = self.server.server_address[1]
        self.url = f"http://127.0.0.1:{self.port}/"
        self.thread = threading.Thread(target=self.server.serve_forever, daemon=True)

    def start(self) -> None:
        self.thread.start()

    def close(self) -> None:
        self.server.shutdown()
        self.server.server_close()
        self.thread.join(timeout=5)

    def reset(self) -> None:
        with self.lock:
            self.counts.clear()
            self.records.clear()

    def snapshot(self) -> tuple[dict[str, int], list[dict[str, str | int]]]:
        with self.lock:
            return dict(self.counts), list(self.records)


def build_prod_bundle(bin_path: Path, tmp: Path) -> Path:
    prod_dir = tmp / "dist-prod"
    subprocess.check_call(
        [
            str(bin_path),
            "build",
            "-mode=prod",
            "-wasm-opt=off",
            "-pkg", "./internal/cmd/web-platform-smoke",
            "-out", str(prod_dir),
            "-title", "ADR-084 5B-2 Prod Smoke",
        ],
        cwd=str(REPO_ROOT),
    )
    return prod_dir


def start_server_with_mode(bin_path: Path, bundle_dir: Path, mode: str) -> tuple[subprocess.Popen, str]:
    proc = subprocess.Popen(
        [str(bin_path), "serve", "-mode", mode, "-dir", str(bundle_dir), "-addr", "127.0.0.1:0"],
        stdout=subprocess.PIPE,
        stderr=subprocess.PIPE,
        text=True,
        cwd=str(REPO_ROOT),
    )
    assert proc.stdout is not None
    line = proc.stdout.readline().strip()
    if not line.startswith("AMBI_WEB_URL="):
        stderr = proc.stderr.read() if proc.stderr else ""
        proc.kill()
        raise RuntimeError(f"ambi-web serve ({mode}) failed to report URL: {line!r} stderr={stderr!r}")
    return proc, line.split("=", 1)[1]


def _http_get_raw(port: int, path: str, headers: dict[str, str] | None = None) -> tuple[int, dict[str, str]]:
    conn = http.client.HTTPConnection("127.0.0.1", port, timeout=10)
    try:
        conn.request("GET", path, headers=headers or {})
        resp = conn.getresponse()
        resp.read()
        return resp.status, {k.lower(): v for k, v in resp.getheaders()}
    finally:
        conn.close()


def _parse_bundle_assets_from_manifest(prod_dir: Path) -> dict[str, str]:
    manifest = json.loads((prod_dir / "bundle-manifest.json").read_text(encoding="utf-8"))
    assert manifest["mode"] == "prod", manifest
    out: dict[str, str] = {}
    for entry in manifest["assets"]:
        out[entry["name"]] = entry["file"]
    return out


def _drive_session_h_once(browser, target_url: str, tag: str) -> tuple[str, str, list[str], list[str]]:
    logs: list[str] = []
    warnings: list[str] = []
    errors: list[str] = []
    context = browser.new_context(viewport={"width": 661, "height": 480})
    context.add_init_script(MAIN_PROBE_INIT)
    page = context.new_page()

    def on_console(msg):
        logs.append(msg.text)
        if msg.type == "warning":
            warnings.append(msg.text)
        elif msg.type == "error":
            errors.append(msg.text)

    page.on("console", on_console)
    page.on("pageerror", lambda err: errors.append(str(err)))
    page.goto(target_url, wait_until="domcontentloaded")
    gpu_line = wait_for_marker(page, logs, "SMOKE_5B2_GPU_READY ", timeout_ms=25000)
    wasm_phase = page.evaluate("() => window.__ambiHostController.getState().wasmBootPhase")
    page.set_viewport_size({"width": 662, "height": 480})
    closed_line = wait_for_marker(page, logs, "SMOKE_H_CLOSED ")
    assert "gpu_live_js_funcs=0" in closed_line, f"[{tag}] expected gpu_live_js_funcs=0: {closed_line}"
    wait_for_marker(page, logs, "SMOKE_OK platform_live_js_funcs=0 gpu_live_js_funcs=0")
    term_events, term_calls = wait_for_terminated(page)
    assert len(term_events) == 1 and term_events[0]["code"] == 0 and term_calls >= 1, (tag, term_events)
    real_errors = [e for e in errors if not ("status of 404" in e)]
    assert not real_errors, f"[{tag}] browser errors: {errors}"
    context.close()
    return gpu_line, wasm_phase, warnings, logs


def run_session_h_5b2_prod_startup(selected: set[str], bin_path: Path, prod_dir: Path, dev_url: str) -> None:
    """Verify ADR-084 5B-2 startup parallelism, immutable cache, and ModeDev count via zero-route transparent proxies."""
    asset_map = _parse_bundle_assets_from_manifest(prod_dir)
    core_names = ["host.mjs", "worker.mjs", "gpu_executor.mjs", "wasm_exec.js", "app.wasm"]
    gl2_names = ["webgl2_executor.mjs", "webgl2_shaders_gen.mjs"]
    core_paths = ["/" + asset_map[n] for n in core_names]
    gl2_paths = ["/" + asset_map[n] for n in gl2_names]
    app_path = "/" + asset_map["app.wasm"]

    prod_proc, prod_upstream = start_server_with_mode(bin_path, prod_dir, "prod")
    prod_proxy = CountingProxyServer(prod_upstream)
    dev_proxy = CountingProxyServer(dev_url)
    prod_proxy.start()
    dev_proxy.start()
    try:
        # HTTP contract probes: unhashed paths and manifest return 404; hashed asset returns immutable + 304 on ETag.
        for bad_path in ("/app.wasm", "/host.mjs", "/bundle-manifest.json"):
            st, _ = _http_get_raw(prod_proxy.port, bad_path)
            assert st == 404, f"prod {bad_path} expected 404, got {st}"
        root_st, root_hdr = _http_get_raw(prod_proxy.port, "/")
        assert root_st == 200 and root_hdr.get("cache-control") == "public, no-cache", (root_st, root_hdr)
        app_st, app_hdr = _http_get_raw(prod_proxy.port, app_path)
        assert app_st == 200 and app_hdr.get("cache-control") == "public, max-age=31536000, immutable", (app_st, app_hdr)
        etag = app_hdr.get("etag", "")
        assert etag.startswith('"') and etag.endswith('"'), f"expected strong ETag, got {etag!r}"
        not_mod_st, _ = _http_get_raw(prod_proxy.port, app_path, {"If-None-Match": etag})
        assert not_mod_st == 304, f"expected 304 for matching strong ETag, got {not_mod_st}"

        def check_browser(b_name: str, launcher) -> None:
            browser = launcher()
            try:
                # 1. ModeProd cold start + same-context reload (no context.route).
                prod_proxy.reset()
                logs: list[str] = []
                warnings: list[str] = []
                errors: list[str] = []
                context = browser.new_context(viewport={"width": 661, "height": 480})
                context.add_init_script(MAIN_PROBE_INIT)
                page = context.new_page()

                def on_console(msg):
                    logs.append(msg.text)
                    if msg.type == "warning":
                        warnings.append(msg.text)
                    elif msg.type == "error":
                        errors.append(msg.text)

                page.on("console", on_console)
                page.on("pageerror", lambda err: errors.append(str(err)))
                page.goto(prod_proxy.url, wait_until="domcontentloaded")
                gpu_line = wait_for_marker(page, logs, "SMOKE_5B2_GPU_READY ", timeout_ms=25000)
                prod_phase = page.evaluate("() => window.__ambiHostController.getState().wasmBootPhase")
                assert prod_phase == "ready", f"[5B2:{b_name}:prod] unexpected wasmBootPhase={prod_phase!r}"
                page.set_viewport_size({"width": 662, "height": 480})
                closed_line = wait_for_marker(page, logs, "SMOKE_H_CLOSED ")
                assert "gpu_live_js_funcs=0" in closed_line, f"[5B2:{b_name}:prod] {closed_line}"
                wait_for_marker(page, logs, "SMOKE_OK platform_live_js_funcs=0 gpu_live_js_funcs=0")
                term_events, term_calls = wait_for_terminated(page)
                assert len(term_events) == 1 and term_events[0]["code"] == 0 and term_calls >= 1

                counts, records = prod_proxy.snapshot()
                unexpected_404s = [r for r in records if r["status"] == 404 and r["path"] != "/favicon.ico"]
                assert not unexpected_404s, f"[5B2:{b_name}:prod] unexpected 404 responses: {unexpected_404s}"
                for pth in core_paths:
                    assert counts.get(pth, 0) == 1, f"[5B2:{b_name}:prod] {pth} count={counts.get(pth, 0)}, want 1; counts={counts}"
                if b_name == "chromium":
                    if ALLOW_SOFTWARE_GPU and "backend=webgl2" in gpu_line:
                        for pth in gl2_paths:
                            assert counts.get(pth, 0) == 1, f"[5B2:chromium:sw-webgl2] {pth} count={counts.get(pth, 0)}, want 1"
                    else:
                        assert "backend=webgpu" in gpu_line, f"[5B2:chromium] expected webgpu, got {gpu_line}"
                        for pth in gl2_paths:
                            assert counts.get(pth, 0) == 0, f"[5B2:chromium:webgpu] {pth} count={counts.get(pth, 0)}, want 0"
                else:
                    assert "backend=webgl2" in gpu_line, f"[5B2:{b_name}] expected webgl2 fallback, got {gpu_line}"
                    for pth in gl2_paths:
                        assert counts.get(pth, 0) == 1, f"[5B2:{b_name}:webgl2] {pth} count={counts.get(pth, 0)}, want 1"
                for rec in records:
                    if rec["path"] in core_paths or rec["path"] in gl2_paths:
                        assert rec["status"] == 200 and rec["cache_control"] == "public, max-age=31536000, immutable", rec
                        assert str(rec["etag"]).startswith('"') and str(rec["etag"]).endswith('"'), rec

                # Same-context reload must hit immutable cache with 0 additional app.<h16>.wasm requests.
                before_reload_app = counts.get(app_path, 0)
                reload_mark = len(logs)
                page.set_viewport_size({"width": 661, "height": 480})
                page.reload(wait_until="domcontentloaded")
                wait_for_marker(page, logs, "SMOKE_5B2_GPU_READY ", timeout_ms=25000, since=reload_mark)
                page.set_viewport_size({"width": 662, "height": 480})
                wait_for_marker(page, logs, "SMOKE_OK platform_live_js_funcs=0 gpu_live_js_funcs=0", since=reload_mark)
                reload_term_events, reload_term_calls = wait_for_terminated(page)
                assert len(reload_term_events) == 1 and reload_term_events[0]["code"] == 0 and reload_term_calls >= 1, (b_name, reload_term_events)
                counts_after, records_after = prod_proxy.snapshot()
                unexpected_404s_after = [r for r in records_after if r["status"] == 404 and r["path"] != "/favicon.ico"]
                assert not unexpected_404s_after, f"[5B2:{b_name}:reload] unexpected 404 responses: {unexpected_404s_after}"
                reload_delta = counts_after.get(app_path, 0) - before_reload_app
                assert reload_delta == 0, f"[5B2:{b_name}:reload] app.wasm delta={reload_delta}, want 0"
                preload_warns = [w for w in warnings if "preload" in w.lower()]
                assert not preload_warns, f"[5B2:{b_name}] preload warnings: {preload_warns}"
                real_errors = [e for e in errors if not ("status of 404" in e)]
                assert not real_errors, f"[5B2:{b_name}] prod errors: {errors}"
                context.close()

                # 2. Chromium explicit ?backend=webgl2 forces both WebGL2 hashed assets == 1.
                if b_name == "chromium":
                    prod_proxy.reset()
                    gl2_line, gl2_phase, gl2_warns, _ = _drive_session_h_once(
                        browser, prod_proxy.url + "?backend=webgl2", "5B2:chromium:webgl2",
                    )
                    assert "backend=webgl2" in gl2_line, f"[5B2:chromium:webgl2] got {gl2_line}"
                    assert gl2_phase == "ready", f"[5B2:chromium:webgl2] unexpected wasmBootPhase={gl2_phase!r}"
                    gl2_counts, gl2_records = prod_proxy.snapshot()
                    assert not [r for r in gl2_records if r["status"] == 404 and r["path"] != "/favicon.ico"], gl2_records
                    for pth in core_paths + gl2_paths:
                        assert gl2_counts.get(pth, 0) == 1, f"[5B2:chromium:webgl2] {pth} count={gl2_counts.get(pth, 0)}, want 1"
                    assert not [w for w in gl2_warns if "preload" in w.lower()], gl2_warns
                    print(f"SESSION_H_5B2_WEBGL2_FORCED browser=chromium wasmBootPhase={gl2_phase} {gl2_line}", flush=True)

                # 3. ModeDev lightweight single-fetch check (no-store, count == 1, linked to Q1).
                dev_proxy.reset()
                dev_line, dev_phase, _, _ = _drive_session_h_once(browser, dev_proxy.url, f"5B2:{b_name}:dev")
                assert dev_phase == "ready", f"[5B2:{b_name}:dev] unexpected wasmBootPhase={dev_phase!r}"
                dev_counts, dev_records = dev_proxy.snapshot()
                assert not [r for r in dev_records if r["status"] == 404 and r["path"] != "/favicon.ico"], dev_records
                assert dev_counts.get("/app.wasm", 0) == 1, f"[5B2:{b_name}:dev] /app.wasm count={dev_counts.get('/app.wasm', 0)}, want 1; counts={dev_counts}"
                dev_app_recs = [r for r in dev_records if r["path"] == "/app.wasm"]
                assert dev_app_recs and dev_app_recs[0]["cache_control"] == "no-store", dev_app_recs
                print(
                    f"SESSION_H_5B2_PASS browser={b_name} prod_wasmBootPhase={prod_phase} dev_wasmBootPhase={dev_phase} "
                    f"reload_app_delta={reload_delta} prod_app_count={counts.get(app_path, 0)} dev_app_count={dev_counts.get('/app.wasm', 0)} {gpu_line} | dev:{dev_line}",
                    flush=True,
                )
            finally:
                browser.close()

        with tempfile.TemporaryDirectory(prefix="ambi-web-5b2-ff-") as ff_tmp_str:
            ff_tmp = Path(ff_tmp_str)
            with sync_playwright() as p:
                if "chromium" in selected:
                    check_browser("chromium", lambda: _launch_chromium(p, []))
                if "firefox" in selected:
                    check_browser("firefox", lambda: _launch_firefox(p, ff_tmp))
                if "webkit" in selected:
                    check_browser("webkit", lambda: p.webkit.launch(headless=True))
    finally:
        prod_proxy.close()
        dev_proxy.close()
        prod_proc.terminate()
        try:
            prod_proc.wait(timeout=5)
        except subprocess.TimeoutExpired:
            prod_proc.kill()


def start_server_with_agent(bin_path: Path, bundle_dir: Path, sock_path: Path) -> tuple[subprocess.Popen, str, str]:
    proc = subprocess.Popen(
        [
            str(bin_path), "serve", "-mode", "dev", "-agent",
            "-agent-socket", str(sock_path),
            "-dir", str(bundle_dir), "-addr", "127.0.0.1:0",
        ],
        stdout=subprocess.PIPE,
        stderr=subprocess.PIPE,
        text=True,
        cwd=str(REPO_ROOT),
    )
    assert proc.stdout is not None
    url_line = proc.stdout.readline().strip()
    sock_line = proc.stdout.readline().strip()
    if not url_line.startswith("AMBI_WEB_URL=") or not sock_line.startswith("AMBI_WEB_AGENT_SOCKET="):
        stderr = proc.stderr.read() if proc.stderr else ""
        proc.kill()
        raise RuntimeError(f"ambi-web serve -agent failed: {url_line!r} {sock_line!r} stderr={stderr!r}")
    raw_sock = sock_line.split("=", 1)[1]
    parsed_sock = json.loads(raw_sock) if raw_sock.startswith('"') else raw_sock
    if not isinstance(parsed_sock, str) or not parsed_sock or not Path(parsed_sock).exists():
        proc.kill()
        raise RuntimeError(f"ambi-web reported invalid agent socket path: {raw_sock!r}")
    os.stat(parsed_sock)
    return proc, url_line.split("=", 1)[1], parsed_sock


def _http_post_raw(port: int, path: str, body: bytes = b"{}", headers: dict[str, str] | None = None) -> int:
    conn = http.client.HTTPConnection("127.0.0.1", port, timeout=10)
    try:
        hdrs = {"Content-Type": "application/json"}
        if headers:
            hdrs.update(headers)
        conn.request("POST", path, body=body, headers=hdrs)
        resp = conn.getresponse()
        resp.read()
        return resp.status
    finally:
        conn.close()


def _unix_json_roundtrip(sock_path: Path, reqs: list[dict], timeout_s: float = 10.0) -> list[dict]:
    with socket.socket(socket.AF_UNIX, socket.SOCK_STREAM) as s:
        s.settimeout(timeout_s)
        s.connect(str(sock_path))
        for r in reqs:
            s.sendall((json.dumps(r) + "\n").encode("utf-8"))
        out: list[dict] = []
        buf = b""
        while len(out) < len(reqs):
            chunk = s.recv(65536)
            if not chunk:
                raise AssertionError(f"unexpected EOF on unix socket after {len(out)}/{len(reqs)} responses")
            buf += chunk
            while b"\n" in buf:
                line, buf = buf.split(b"\n", 1)
                if line.strip():
                    out.append(json.loads(line.decode("utf-8")))
        return out


def _wait_agent_phase(page, expected: str, timeout_ms: int = 10000) -> None:
    deadline = time.monotonic() + timeout_ms / 1000.0
    last = None
    while time.monotonic() < deadline:
        last = page.evaluate("() => window.__ambiHostController.getState().agentPhase")
        if last == expected:
            return
        page.wait_for_timeout(40)
    raise AssertionError(f"timed out waiting for agentPhase={expected!r}, last={last!r}")


def _dispatch_page_transition(page, event_name: str, persisted: bool) -> None:
    page.evaluate(
        """([name, persisted]) => {
            let ev;
            try {
              ev = new PageTransitionEvent(name, { persisted });
            } catch {
              ev = new Event(name);
              ev.persisted = persisted;
            }
            window.dispatchEvent(ev);
        }""",
        [event_name, persisted],
    )


def _stop_proc(proc: subprocess.Popen | None) -> None:
    if proc is None:
        return
    proc.terminate()
    try:
        proc.wait(timeout=5)
    except subprocess.TimeoutExpired:
        proc.kill()
        proc.wait(timeout=5)


def run_session_i_4b1_agent(selected: set[str], bin_path: Path, dev_dir: Path, prod_dir: Path) -> None:
    """Verify ADR-084 stage 4B-1 (D2933) across browsers: prod 404/undefined, __ambiAgent, Unix+SSE+POST, BFCache."""
    prod_proc: subprocess.Popen | None = None
    dev_proc: subprocess.Popen | None = None
    short_sock_dir: Path | None = None
    try:
        prod_proc, prod_url = start_server_with_mode(bin_path, prod_dir, "prod")
        prod_port = urlparse(prod_url).port
        assert prod_port is not None
        short_sock_dir = Path(tempfile.mkdtemp(prefix="amb-ag-", dir="/tmp"))
        sock_path = short_sock_dir / "a.sock"
        dev_proc, dev_url, reported_sock = start_server_with_agent(bin_path, dev_dir, sock_path)
        assert Path(reported_sock) == sock_path, (reported_sock, str(sock_path))

        # ModeProd hard-rejects agent endpoints.
        st_ev, _ = _http_get_raw(prod_port, "/__ambi/agent/events")
        st_msg = _http_post_raw(prod_port, "/__ambi/agent/message")
        assert st_ev == 404 and st_msg == 404, (st_ev, st_msg)
        assert (os.stat(sock_path).st_mode & 0o777) == 0o600

        def check_browser(b_name: str, launcher) -> None:
            browser = launcher()
            try:
                # 1. ModeProd: window.__ambiAgent is undefined even with query params.
                p_ctx = browser.new_context(viewport={"width": 663, "height": 480})
                p_page = p_ctx.new_page()
                p_page.goto(prod_url + "?agent=1&ambi_agent=1", wait_until="domcontentloaded")
                p_page.wait_for_function("() => Boolean(window.__ambiHostController)", timeout=10000)
                prod_type = p_page.evaluate("() => typeof window.__ambiAgent")
                assert prod_type == "undefined", f"[4B1:{b_name}:prod] typeof __ambiAgent={prod_type}"
                p_ctx.close()

                # 2. ModeDev -agent -agent-socket end-to-end.
                logs: list[str] = []
                errors: list[str] = []
                ctx = browser.new_context(viewport={"width": 663, "height": 480})
                ctx.add_init_script(MAIN_PROBE_INIT)
                page = ctx.new_page()
                page.on("console", lambda m: logs.append(m.text))
                page.on("pageerror", lambda e: errors.append(str(e)))
                page.goto(dev_url, wait_until="domcontentloaded")
                wait_for_marker(page, logs, "SMOKE_SESSION_I_READY ", timeout_ms=25000)
                _wait_agent_phase(page, "open")

                big_len = 600 * 1024
                res = page.evaluate(
                    """async (bigLen) => {
                        const a = window.__ambiAgent;
                        if (!a || !Object.isFrozen(a)) {
                          throw new Error("missing or unfrozen window.__ambiAgent");
                        }
                        const ltBefore = window.__longTasks || 0;
                        const h = await a.hello();
                        const w = await a.windows();
                        const act = await a.act({ echo: "act-ok" });
                        const inv = await a.invoke({ echo: "inv-ok" });
                        const wt = await a.wait({ echo: "wait-ok" });
                        const sc = await a.screenshot({ echo: "shot-ok" });
                        const order = [];
                        const [slow, fast] = await Promise.all([
                          a.call("echo", { delayMs: 80, echo: "slow" }).then((r) => { order.push("slow"); return r; }),
                          a.call("echo", { delayMs: 0, echo: "fast" }).then((r) => { order.push("fast"); return r; }),
                        ]);
                        let badCode = "";
                        let missingCode = "";
                        try { await a.call("error"); } catch (e) { badCode = e && e.code || ""; }
                        try { await a.call("no_such_method"); } catch (e) { missingCode = e && e.code || ""; }
                        const big = "Q".repeat(bigLen);
                        const bigRes = await a.observe({ echo: big });
                        const ltAfter = window.__longTasks || 0;
                        return {
                          h, w, act, inv, wt, sc, slow, fast, order,
                          badCode, missingCode,
                          bigLen: bigRes.len,
                          bigMatch: bigRes.echo === big,
                          longTaskDelta: ltAfter - ltBefore,
                          supportsLongTask: Boolean(window.__supportsLongTask),
                        };
                    }""",
                    big_len,
                )
                assert res["h"]["protocol"] == "ambi.agent/2", res
                assert res["w"]["windows"][0]["id"] == "w1", res
                assert res["act"]["echo"] == "act-ok" and res["inv"]["echo"] == "inv-ok", res
                assert res["wt"]["echo"] == "wait-ok" and res["sc"]["echo"] == "shot-ok", res
                assert res["slow"]["echo"] == "slow" and res["fast"]["echo"] == "fast", res
                assert res["order"][0] == "fast", f"[4B1:{b_name}] out-of-order pairing failed: {res['order']}"
                assert res["badCode"] == "bad_request" and res["missingCode"] == "not_found", res
                assert res["bigLen"] == big_len and res["bigMatch"] is True, res
                if res["supportsLongTask"]:
                    assert res["longTaskDelta"] == 0, f"[4B1:{b_name}] longTaskDelta={res['longTaskDelta']}"

                # 3. Host Unix socket -> ambi-web SSE+POST relay -> real browser Worker/Wasm.
                big_sock = "R" * big_len
                sock_res = _unix_json_roundtrip(sock_path, [
                    {"id": 1, "method": "hello"},
                    {"id": 2, "method": "echo", "params": {"delayMs": 80, "echo": "sock-slow"}},
                    {"id": 3, "method": "echo", "params": {"delayMs": 0, "echo": "sock-fast"}},
                    {"id": 4, "method": "observe", "params": {"echo": big_sock}},
                ])
                by_id = {r["id"]: r for r in sock_res}
                resp_ids = [r["id"] for r in sock_res]
                assert by_id[1]["result"]["protocol"] == "ambi.agent/2", resp_ids
                assert by_id[2]["result"]["echo"] == "sock-slow", resp_ids
                assert by_id[3]["result"]["echo"] == "sock-fast", resp_ids
                assert resp_ids.index(3) < resp_ids.index(2), f"[4B1:{b_name}] unexpected unix order: {resp_ids}"
                assert by_id[4]["result"]["len"] == big_len and by_id[4]["result"]["echo"] == big_sock

                # 4. Keep an active Unix session open across pagehide; confirm EOF on that live socket, then reconnect.
                with socket.socket(socket.AF_UNIX, socket.SOCK_STREAM) as live_sock:
                    live_sock.settimeout(5.0)
                    live_sock.connect(str(sock_path))
                    live_sock.sendall((json.dumps({"id": 5, "method": "hello"}) + "\n").encode("utf-8"))
                    buf = b""
                    while b"\n" not in buf:
                        chunk = live_sock.recv(4096)
                        assert chunk, "live unix socket closed before hello reply"
                        buf += chunk
                    hello_reply = json.loads(buf.split(b"\n", 1)[0].decode("utf-8"))
                    assert hello_reply["result"]["protocol"] == "ambi.agent/2", hello_reply
                    _dispatch_page_transition(page, "pagehide", True)
                    _wait_agent_phase(page, "suspended")
                    eof_chunk = live_sock.recv(128)
                    assert eof_chunk == b"", f"expected EOF on live unix socket after pagehide, got {eof_chunk!r}"
                _dispatch_page_transition(page, "pageshow", True)
                _wait_agent_phase(page, "open")
                reconn = _unix_json_roundtrip(sock_path, [{"id": 6, "method": "hello"}])
                assert reconn[0]["result"]["protocol"] == "ambi.agent/2", reconn

                # Clean exit verifies LiveJSFuncs() == 0.
                page.set_viewport_size({"width": 664, "height": 480})
                wait_for_marker(page, logs, "SMOKE_I_CLOSED live_js_funcs=7")
                wait_for_marker(page, logs, "SMOKE_C_OK platform_live_js_funcs=0")
                term_events, term_calls = wait_for_terminated(page)
                assert len(term_events) == 1 and term_events[0]["code"] == 0 and term_calls >= 1
                assert not errors, f"[4B1:{b_name}] page errors: {errors}"
                ctx.close()
                print(
                    f"SESSION_I_4B1_PASS browser={b_name} prod_undefined=true relay_big_bytes={big_len} "
                    f"out_of_order=ok bfcache_reconnect=ok long_task_delta={res['longTaskDelta']} (supported={res['supportsLongTask']})",
                    flush=True,
                )
            finally:
                browser.close()

        with tempfile.TemporaryDirectory(prefix="ambi-web-4b1-ff-") as ff_tmp_str:
            ff_tmp = Path(ff_tmp_str)
            with sync_playwright() as p:
                if "chromium" in selected:
                    check_browser("chromium", lambda: _launch_chromium(p, []))
                if "firefox" in selected:
                    check_browser("firefox", lambda: _launch_firefox(p, ff_tmp))
                if "webkit" in selected:
                    check_browser("webkit", lambda: p.webkit.launch(headless=True))
    finally:
        _stop_proc(prod_proc)
        _stop_proc(dev_proc)
        if short_sock_dir is not None:
            shutil.rmtree(short_sock_dir, ignore_errors=True)


def _default_workers(cap: int) -> int:
    return min(cap, max(1, (os.cpu_count() or 2) // 2))


def _launch_firefox(p, base_tmp: Path):
    ff_app = base_tmp / "firefox-app-data"
    ff_local = base_tmp / "firefox-local-data"
    ff_app.mkdir(parents=True, exist_ok=True)
    ff_local.mkdir(parents=True, exist_ok=True)
    ff_env = dict(os.environ)
    ff_env["MOZ_APP_DATA"] = str(ff_app)
    ff_env["MOZ_LOCAL_APP_DATA"] = str(ff_local)
    ff_kwargs: dict = {"headless": True, "env": ff_env}
    if ALLOW_SOFTWARE_GPU and sys.platform != "darwin":
        ff_kwargs["firefox_user_prefs"] = {"webgl.force-enabled": True}
    return p.firefox.launch(**ff_kwargs)


def _launch_chromium(p, extra_args: list[str]):
    launch_args = ["--enable-unsafe-webgpu"]
    if sys.platform == "darwin":
        launch_args.append("--use-angle=metal")
    elif ALLOW_SOFTWARE_GPU:
        launch_args.extend(["--use-gl=angle", "--use-angle=swiftshader-webgl", "--enable-unsafe-swiftshader"])
    launch_args.extend(extra_args)
    launch_kwargs = {"headless": True, "args": launch_args}
    try:
        return p.chromium.launch(channel="chromium", **launch_kwargs)
    except Exception as exc:
        print(f"channel=chromium unavailable ({exc}); falling back to default chromium", flush=True)
        return p.chromium.launch(**launch_kwargs)


def run_session_j_3c1_hostwebview(browser, label: str, url: str) -> None:
    """Run ADR-084 stage 3C-1 controlled iframe HostWebView checks across engines."""
    logs: list[str] = []
    errors: list[str] = []
    blocked_urls: list[str] = []
    parsed_url = urlparse(url)
    origin = f"{parsed_url.scheme}://{parsed_url.netloc}"
    port = str(parsed_url.port)
    context = browser.new_context(viewport={"width": 665, "height": 480})
    context.add_init_script(MAIN_PROBE_INIT)
    install_routes(context, parsed_url.hostname or "127.0.0.1", blocked_urls, inject_worker_probe=False)
    page = context.new_page()
    page.on("console", lambda msg: logs.append(msg.text))
    page.on("pageerror", lambda err: errors.append(str(err)))
    page.goto(url, wait_until="load")
    wait_for_marker(page, logs, "SMOKE_SESSION_J_READY")

    page.mouse.click(520, 360)
    page.keyboard.press("F1")
    wait_for_marker(page, logs, "SMOKE_J_MOUNTED")

    wait_for_js_value(
        page,
        """() => {
      const layer = document.querySelector('div.ambi-host-layer');
      const f = document.querySelector('iframe.ambi-host-webview');
      if (!layer || !f) return null;
      return {
        left: f.style.left,
        top: f.style.top,
        width: f.style.width,
        height: f.style.height,
        clipPath: f.style.clipPath,
        visibility: f.style.visibility,
        pointerEvents: f.style.pointerEvents,
        inert: Boolean(f.inert),
      };
    }""",
        {
            "left": "20px",
            "top": "40px",
            "width": "260px",
            "height": "140px",
            "clipPath": "inset(0px 40px 20px 0px)",
            "visibility": "visible",
            "pointerEvents": "auto",
            "inert": False,
        },
        label,
        "iframe geometry/style",
    )

    for ch in port:
        page.keyboard.press(ch)
    nav_mark = len(logs)
    page.keyboard.press("F2")
    wait_for_marker(page, logs, "SMOKE_J_NAVIGATED", since=nav_mark)
    load_line = wait_for_marker(page, logs, "SMOKE_J_EVENT kind=load id=wv1", since=nav_mark)
    assert "/host-webview-child.html" in load_line, f"[{label}] bad load line: {load_line}"

    # Spoofed main-window message must be rejected (ev.source mismatch).
    spoof_mark = len(logs)
    page.evaluate("() => window.postMessage('spoof-msg', window.location.origin)")
    page.wait_for_timeout(80)
    assert not any("spoof-msg" in line for line in logs[spoof_mark:]), f"[{label}] spoof message leaked: {logs[spoof_mark:]}"

    msg_mark = len(logs)
    page.keyboard.press("F3")
    wait_for_marker(page, logs, "SMOKE_J_POSTED", since=msg_mark)
    msg_line = wait_for_marker(page, logs, 'SMOKE_J_EVENT kind=msg id=wv1', since=msg_mark)
    assert f'origin="{origin}"' in msg_line and 'data="echo:from-go"' in msg_line, f"[{label}] bad msg line: {msg_line}"

    # Focus into iframe -> FocusArbiter must not steal focus back; click canvas -> keyboard recovers.
    foc_mark = len(logs)
    page.frame_locator("iframe.ambi-host-webview").locator("#child-input").click()
    wait_for_marker(page, logs, "SMOKE_J_EVENT kind=focusin id=wv1", since=foc_mark)
    page.wait_for_timeout(150)
    active_tag = page.evaluate("() => document.activeElement?.tagName || ''")
    assert active_tag == "IFRAME", f"[{label}] expected focus to stay on IFRAME, got {active_tag!r}"

    out_mark = len(logs)
    page.mouse.click(520, 360)
    wait_for_marker(page, logs, "SMOKE_J_EVENT kind=focusout id=wv1", since=out_mark)
    page.keyboard.press("k")
    wait_for_marker(page, logs, "SMOKE_J_KEY key=k", since=out_mark)

    # HostHidden preserves DOM node while hiding and making it inert.
    page.keyboard.press("F4")
    wait_for_marker(page, logs, "SMOKE_J_HIDDEN")
    wait_for_js_value(
        page,
        """() => {
      const f = document.querySelector('iframe.ambi-host-webview');
      return f ? { vis: f.style.visibility, pe: f.style.pointerEvents, inert: Boolean(f.inert) } : null;
    }""",
        {"vis": "hidden", "pe": "none", "inert": True},
        label,
        "hidden state",
    )

    page.keyboard.press("F5")
    wait_for_marker(page, logs, "SMOKE_J_SHOWN")
    wait_for_js_value(
        page,
        """() => {
      const f = document.querySelector('iframe.ambi-host-webview');
      return f ? { vis: f.style.visibility, pe: f.style.pointerEvents, inert: Boolean(f.inert) } : null;
    }""",
        {"vis": "visible", "pe": "auto", "inert": False},
        label,
        "shown state",
    )

    # Modal coordination via aria-layer hides and marks out-of-modal iframe inert.
    page.evaluate("() => document.querySelector('button.ambi-ax-sentinel')?.click()")
    wait_for_js_value(
        page,
        "() => Boolean(window.__ambiHostController?.getState?.().ariaActive)",
        True,
        label,
        "aria layer active after sentinel click",
    )
    page.mouse.click(520, 360)
    page.keyboard.press("F6")
    wait_for_marker(page, logs, "SMOKE_J_MODAL_OPEN")
    wait_for_js_value(
        page,
        """() => {
      const f = document.querySelector('iframe.ambi-host-webview');
      return f ? { vis: f.style.visibility, pe: f.style.pointerEvents, inert: Boolean(f.inert), ah: f.getAttribute('aria-hidden') } : null;
    }""",
        {"vis": "hidden", "pe": "none", "inert": True, "ah": "true"},
        label,
        "modal inert state",
    )

    page.keyboard.press("F7")
    wait_for_marker(page, logs, "SMOKE_J_MODAL_CLOSED")
    wait_for_js_value(
        page,
        """() => {
      const f = document.querySelector('iframe.ambi-host-webview');
      return f ? { vis: f.style.visibility, pe: f.style.pointerEvents, inert: Boolean(f.inert), ah: f.getAttribute('aria-hidden') } : null;
    }""",
        {"vis": "visible", "pe": "auto", "inert": False, "ah": None},
        label,
        "modal clear state",
    )

    # R1: Focus inside iframe, then hide WITHOUT clicking canvas -> focus must auto-return to canvas.
    reclaim_mark = len(logs)
    page.frame_locator("iframe.ambi-host-webview").locator("#child-input").click()
    wait_for_marker(page, logs, "SMOKE_J_EVENT kind=focusin id=wv1", since=reclaim_mark)
    page.evaluate("() => document.querySelector('iframe.ambi-host-webview').contentWindow.postMessage('trigger-hide', window.location.origin)")
    wait_for_marker(page, logs, "SMOKE_J_CMD_HIDE_DONE", since=reclaim_mark)
    wait_for_marker(page, logs, "SMOKE_J_EVENT kind=focusout id=wv1", since=reclaim_mark)
    wait_for_js_value(
        page,
        "() => document.activeElement?.tagName || ''",
        "CANVAS",
        label,
        "hide reclaim focus to CANVAS",
    )
    page.keyboard.press("k")
    wait_for_marker(page, logs, "SMOKE_J_KEY key=k", since=reclaim_mark)

    # Restore HostLive, focus iframe, then open modal WITHOUT clicking canvas -> focus leaves iframe.
    reclaim_show_mark = len(logs)
    page.keyboard.press("F5")
    wait_for_marker(page, logs, "SMOKE_J_SHOWN", since=reclaim_show_mark)
    wait_for_js_value(
        page,
        """() => {
      const f = document.querySelector('iframe.ambi-host-webview');
      return f ? { vis: f.style.visibility, pe: f.style.pointerEvents, inert: Boolean(f.inert) } : null;
    }""",
        {"vis": "visible", "pe": "auto", "inert": False},
        label,
        "restored shown state before modal reclaim",
    )
    reclaim_mod_mark = len(logs)
    page.frame_locator("iframe.ambi-host-webview").locator("#child-input").click()
    wait_for_marker(page, logs, "SMOKE_J_EVENT kind=focusin id=wv1", since=reclaim_mod_mark)
    page.evaluate("() => document.querySelector('iframe.ambi-host-webview').contentWindow.postMessage('trigger-modal', window.location.origin)")
    wait_for_marker(page, logs, "SMOKE_J_CMD_MODAL_DONE", since=reclaim_mod_mark)
    wait_for_marker(page, logs, "SMOKE_J_EVENT kind=focusout id=wv1", since=reclaim_mod_mark)
    wait_for_js_predicate(
        page,
        "() => document.activeElement?.tagName || ''",
        lambda tag: tag != "IFRAME",
        label,
        "modal reclaim focus off IFRAME",
    )
    page.keyboard.press("F7")
    wait_for_marker(page, logs, "SMOKE_J_MODAL_CLOSED", since=reclaim_mod_mark)
    wait_for_js_value(
        page,
        """() => {
      const f = document.querySelector('iframe.ambi-host-webview');
      return f ? { vis: f.style.visibility, pe: f.style.pointerEvents, inert: Boolean(f.inert) } : null;
    }""",
        {"vis": "visible", "pe": "auto", "inert": False},
        label,
        "restored shown state before BFCache cycle",
    )

    # W11-4: Back-to-back pagehide(persisted=true) -> pageshow(persisted=true) must advance recoveryEpoch
    # across Main/Worker without stale syncHosts(windowVisible:false) re-hiding the live iframe.
    page.evaluate("""() => {
      const f = document.querySelector('iframe.ambi-host-webview');
      window.__w114HiddenFlips = 0;
      window.__w114Watch = false;
      if (window.__w114Observer) window.__w114Observer.disconnect();
      window.__w114Observer = new MutationObserver(() => {
        if (window.__w114Watch && f && f.style.visibility !== 'visible') {
          window.__w114HiddenFlips += 1;
        }
      });
      window.__w114Observer.observe(f, { attributes: true, attributeFilter: ['style', 'inert', 'aria-hidden'] });
    }""")
    for expected_epoch in (1, 2):
        _dispatch_page_transition(page, "pagehide", True)
        if expected_epoch == 2:
            wait_for_js_value(
                page,
                "() => document.querySelector('iframe.ambi-host-webview')?.style.visibility || ''",
                "hidden",
                label,
                f"bfcache suspend hidden before epoch {expected_epoch}",
            )
        _dispatch_page_transition(page, "pageshow", True)
        page.evaluate("() => { window.__w114HiddenFlips = 0; window.__w114Watch = true; }")
        wait_for_js_value(
            page,
            """() => {
          const f = document.querySelector('iframe.ambi-host-webview');
          const st = window.__ambiHostController?.getState?.();
          return f && st ? {
            epoch: st.recoveryEpoch,
            vis: f.style.visibility,
            pe: f.style.pointerEvents,
            inert: Boolean(f.inert),
          } : null;
        }""",
            {"epoch": expected_epoch, "vis": "visible", "pe": "auto", "inert": False},
            label,
            f"bfcache resume epoch={expected_epoch}",
        )
        page.wait_for_timeout(250)
        bf_post = page.evaluate("""() => {
          window.__w114Watch = false;
          const f = document.querySelector('iframe.ambi-host-webview');
          return {
            flips: window.__w114HiddenFlips,
            vis: f?.style.visibility || '',
            pe: f?.style.pointerEvents || '',
            inert: Boolean(f?.inert),
          };
        }""")
        assert bf_post == {"flips": 0, "vis": "visible", "pe": "auto", "inert": False}, (
            f"[{label}] bfcache epoch={expected_epoch} unexpected re-hide/flicker: {bf_post}"
        )
    page.evaluate("() => { window.__w114Observer?.disconnect(); delete window.__w114Observer; }")

    bf_foc_mark = len(logs)
    page.frame_locator("iframe.ambi-host-webview").locator("#child-input").click()
    wait_for_marker(page, logs, "SMOKE_J_EVENT kind=focusin id=wv1", since=bf_foc_mark)
    bf_out_mark = len(logs)
    page.mouse.click(520, 360)
    wait_for_marker(page, logs, "SMOKE_J_EVENT kind=focusout id=wv1", since=bf_out_mark)

    page.keyboard.press("F8")
    wait_for_marker(page, logs, "SMOKE_J_UNSUPPORTED_OK")

    page.keyboard.press("F9")
    wait_for_marker(page, logs, "SMOKE_J_REMOVED")
    wait_for_js_value(
        page,
        """() => ({
      iframes: document.querySelectorAll('iframe.ambi-host-webview').length,
      layers: document.querySelectorAll('div.ambi-host-layer').length,
    })""",
        {"iframes": 0, "layers": 0},
        label,
        "host DOM cleanup after remove",
    )

    page.keyboard.press("F10")
    wait_for_marker(page, logs, "SMOKE_J_CLOSED live_js_funcs=7")
    wait_for_marker(page, logs, "SMOKE_C_OK platform_live_js_funcs=0")
    term_events, _ = wait_for_terminated(page)
    assert term_events[0]["code"] == 0, term_events
    assert not errors, f"[{label}] page errors: {errors}"
    assert not any("Blocked aria-hidden" in ln for ln in logs), f"[{label}] Blocked aria-hidden warning found: {logs}"
    assert not blocked_urls, f"[{label}] unexpected external urls: {blocked_urls}"
    context.close()
    print(f"SESSION_J_OK label={label}", flush=True)


def _open_session_k_page(browser, url: str, parsed_url, blocked_urls: list[str]):
    context = browser.new_context(viewport={"width": 667, "height": 480})
    context.add_init_script(MAIN_PROBE_INIT)
    context.add_init_script(
        """(() => {
      window.__openURLBeforeUnload = 0;
      window.__openURLPageHide = 0;
      window.addEventListener("beforeunload", () => { window.__openURLBeforeUnload += 1; });
      window.addEventListener("pagehide", (ev) => { if (!ev.persisted) window.__openURLPageHide += 1; });
      const observeRelay = () => {
        if (!document.body) return;
        new MutationObserver((muts) => {
          for (const m of muts) {
            for (const n of m.addedNodes) {
              if (n && n.nodeType === 1 && n.classList && n.classList.contains("ambi-openurl-relay")) {
                console.log("SMOKE_K_RELAY_MOUNTED");
              }
            }
          }
        }).observe(document.body, { childList: true, subtree: true });
      };
      if (document.readyState === "loading") {
        document.addEventListener("DOMContentLoaded", observeRelay, { once: true });
      } else {
        observeRelay();
      }
    })();"""
    )
    install_routes(context, parsed_url.hostname or "127.0.0.1", blocked_urls, inject_worker_probe=False)
    popups: list = []
    context.on("page", lambda pg: popups.append(pg))
    logs: list[str] = []
    errors: list[str] = []
    page = context.new_page()
    page.on("console", lambda msg: logs.append(msg.text))
    page.on("pageerror", lambda err: errors.append(str(err)))
    page.goto(url, wait_until="load")
    wait_for_marker(page, logs, "SMOKE_SESSION_K_READY")
    popups.clear()
    port = parsed_url.port
    assert port is not None and 1 <= port <= 65535, f"invalid port: {port}"
    page.set_viewport_size({"width": 700 + (port >> 8), "height": 500 + (port & 0xFF)})
    wait_for_marker(page, logs, f"SMOKE_K_REJECTS_OK port={port}")
    return context, page, logs, errors, popups


def _wait_openurl_popup_and_verify(context, page, popups: list, expected_substr: str, label: str) -> None:
    deadline = time.monotonic() + 8.0
    target_pg = None
    while time.monotonic() < deadline:
        for pg in popups:
            if pg != page and not pg.is_closed():
                target_pg = pg
                break
        if target_pg is not None:
            break
        page.wait_for_timeout(50)
    assert target_pg is not None, f"[{label}] expected popup containing {expected_substr!r}, got none"
    target_pg.wait_for_load_state("load", timeout=5000)
    assert expected_substr in target_pg.url, f"[{label}] popup url={target_pg.url!r}, want {expected_substr!r}"
    opener_null = target_pg.evaluate("() => Boolean(window.__openerNull)")
    body_text = target_pg.evaluate("() => document.getElementById('openurl-target-text')?.textContent?.trim() || ''")
    assert opener_null is True, f"[{label}] popup window.opener was not null (noopener violated)"
    assert body_text == "OPENURL_TARGET_OK", f"[{label}] unexpected popup body: {body_text!r}"
    target_pg.close()


def _wait_click_or_relay_open(page, logs: list[str], mark: int, tag: str, label: str) -> str:
    """Wait until either direct OpenURL completes or independent openURLRelay mounts; click relay if mounted."""
    deadline = time.monotonic() + 8.0
    done_marker = f"SMOKE_K_OPEN_DONE tag={tag} err=<nil>"
    while time.monotonic() < deadline:
        if any(done_marker in ln for ln in logs[mark:]):
            return "direct"
        if page.evaluate("() => Boolean(document.querySelector('div.ambi-openurl-relay a.ambi-openurl-link'))"):
            page.locator("div.ambi-openurl-relay a.ambi-openurl-link").click()
            wait_for_marker(page, logs, done_marker, since=mark)
            return "relay"
        page.wait_for_timeout(50)
    raise AssertionError(f"[{label}] timed out waiting for OpenURL {tag!r}: {logs[mark:]}")


def _finish_session_k_page(context, page, logs: list[str], errors: list[str], label: str, part: str) -> None:
    page.set_viewport_size({"width": 676, "height": 480})
    wait_for_marker(page, logs, "SMOKE_K_CLOSED live_js_funcs=7")
    wait_for_marker(page, logs, "SMOKE_C_OK platform_live_js_funcs=0")
    term_events, _ = wait_for_terminated(page)
    assert term_events[0]["code"] == 0, f"[{label}:{part}] unexpected exit: {term_events}"
    assert not errors, f"[{label}:{part}] page errors: {errors}"
    context.close()


def run_session_k_openurl(browser, label: str, url: str) -> None:
    """Run ADR-084 Web OpenURL (Route B direct window.open + independent relay bar) checks across engines."""
    parsed_url = urlparse(url)
    blocked_urls: list[str] = []

    # Part 1: Fresh inactive page -> ctx-cancel unmounts openURLRelay cleanly without touching file relayBar;
    #         then real canvas clicks verify http, mailto, and tel (zero beforeunload, zero blank tab leaks).
    context, page, logs, errors, popups = _open_session_k_page(browser, url, parsed_url, blocked_urls)
    ctx_mark = len(logs)
    page.set_viewport_size({"width": 670, "height": 480})
    wait_for_marker(page, logs, "SMOKE_K_RELAY_MOUNTED", since=ctx_mark)
    wait_for_js_value(
        page,
        """() => {
      const st = window.__ambiHostController?.getState?.();
      const link = document.querySelector('div.ambi-openurl-relay a.ambi-openurl-link');
      return st && link ? {
        openURLRelayActive: st.openURLRelayActive,
        fileRelayActive: st.relayActive,
        target: link.target,
        rel: link.rel,
        text: link.textContent,
      } : null;
    }""",
        {
            "openURLRelayActive": True,
            "fileRelayActive": False,
            "target": "_blank",
            "rel": "noopener noreferrer",
            "text": "Open link",
        },
        label,
        "openURLRelay mounted for ctx-cancel",
    )
    page.set_viewport_size({"width": 671, "height": 480})
    wait_for_marker(page, logs, "SMOKE_K_OPEN_DONE tag=ctx-cancel err=platform: operation canceled", since=ctx_mark)
    wait_for_js_value(
        page,
        "() => ({ active: Boolean(window.__ambiHostController?.getState?.().openURLRelayActive), dom: document.querySelectorAll('div.ambi-openurl-relay').length })",
        {"active": False, "dom": 0},
        label,
        "openURLRelay unmounted after ctx-cancel",
    )

    direct_mark = len(logs)
    popups.clear()
    page.mouse.click(110, 120)
    http_mode = _wait_click_or_relay_open(page, logs, direct_mark, "direct-http", label)
    assert http_mode == "direct", f"[{label}] expected real pointer click to take direct path without relay bar, got {http_mode!r}"
    assert page.evaluate("() => document.querySelectorAll('div.ambi-openurl-relay').length") == 0, f"[{label}] direct click unexpectedly mounted openURLRelay"
    _wait_openurl_popup_and_verify(context, page, popups, "/openurl-target.html?case=direct-http", label)

    mailto_mark = len(logs)
    popups.clear()
    page.mouse.click(330, 120)
    mailto_mode = _wait_click_or_relay_open(page, logs, mailto_mark, "mailto", label)
    page.wait_for_timeout(250)
    alive_extra_mailto = [pg.url for pg in context.pages if pg != page and not pg.is_closed()]
    assert not alive_extra_mailto, f"[{label}] mailto left lingering blank tabs: {alive_extra_mailto}"

    tel_mark = len(logs)
    popups.clear()
    page.mouse.click(550, 120)
    tel_mode = _wait_click_or_relay_open(page, logs, tel_mark, "tel", label)
    page.wait_for_timeout(250)
    extra_tel_pages = [pg for pg in context.pages if pg != page and not pg.is_closed()]
    if label.startswith("firefox"):
        # Headless Firefox without a configured tel: handler leaves an empty placeholder tab
        # for standard <a href="tel:..." target="_blank" rel="noopener noreferrer"> while
        # avoiding top-level beforeunload; ensure no unexpected URL navigated and close it.
        unexpected_tel = [pg.url for pg in extra_tel_pages if pg.url not in ("", "about:blank")]
        assert not unexpected_tel, f"[{label}] tel opened unexpected pages: {unexpected_tel}"
        for pg in extra_tel_pages:
            pg.close()
    else:
        alive_extra_tel = [pg.url for pg in extra_tel_pages]
        assert not alive_extra_tel, f"[{label}] tel left lingering blank tabs: {alive_extra_tel}"

    ev_counts = page.evaluate("() => ({ bu: window.__openURLBeforeUnload, ph: window.__openURLPageHide })")
    assert ev_counts == {"bu": 0, "ph": 0}, f"[{label}] mailto/tel triggered unload event: {ev_counts}"
    _finish_session_k_page(context, page, logs, errors, label, "part1")

    # Part 2: Fresh inactive page -> BFCache pagehide(persisted=true) aborts pending OpenURL without
    #         advancing OutboundBarrier; pageshow(persisted=true) restores OpenURL immediately.
    ctx_bf, page_bf, logs_bf, errs_bf, popups_bf = _open_session_k_page(browser, url, parsed_url, blocked_urls)
    bf_mark = len(logs_bf)
    page_bf.set_viewport_size({"width": 672, "height": 480})
    wait_for_marker(page_bf, logs_bf, "SMOKE_K_RELAY_MOUNTED", since=bf_mark)
    wait_for_js_value(
        page_bf,
        "() => Boolean(window.__ambiHostController?.getState?.().openURLRelayActive)",
        True,
        label,
        "openURLRelay mounted before BFCache suspend",
    )
    _dispatch_page_transition(page_bf, "pagehide", True)
    wait_for_marker(page_bf, logs_bf, "SMOKE_K_OPEN_DONE tag=bfcache err=platform: operation canceled", since=bf_mark)
    wait_for_js_value(
        page_bf,
        "() => ({ active: Boolean(window.__ambiHostController?.getState?.().openURLRelayActive), dom: document.querySelectorAll('div.ambi-openurl-relay').length })",
        {"active": False, "dom": 0},
        label,
        "openURLRelay unmounted on BFCache pagehide",
    )
    _dispatch_page_transition(page_bf, "pageshow", True)
    wait_for_js_value(
        page_bf,
        "() => window.__ambiHostController?.getState?.().recoveryEpoch",
        1,
        label,
        "recoveryEpoch incremented after pageshow",
    )
    after_bf_mark = len(logs_bf)
    popups_bf.clear()
    page_bf.mouse.click(110, 120)
    _wait_click_or_relay_open(page_bf, logs_bf, after_bf_mark, "direct-http", label)
    _wait_openurl_popup_and_verify(ctx_bf, page_bf, popups_bf, "/openurl-target.html?case=direct-http", label)
    _finish_session_k_page(ctx_bf, page_bf, logs_bf, errs_bf, label, "part2")

    # Part 3: Fresh inactive page -> clicking real <a target="_blank" rel="noopener noreferrer"> on openURLRelay
    #         opens target tab with window.opener === null and unmounts relay.
    ctx_rel, page_rel, logs_rel, errs_rel, popups_rel = _open_session_k_page(browser, url, parsed_url, blocked_urls)
    relay_mark = len(logs_rel)
    popups_rel.clear()
    page_rel.set_viewport_size({"width": 673, "height": 480})
    wait_for_marker(page_rel, logs_rel, "SMOKE_K_RELAY_MOUNTED", since=relay_mark)
    wait_for_js_value(
        page_rel,
        "() => Boolean(document.querySelector('div.ambi-openurl-relay a.ambi-openurl-link'))",
        True,
        label,
        "openURLRelay link ready for click",
    )
    page_rel.locator("div.ambi-openurl-relay a.ambi-openurl-link").click()
    wait_for_marker(page_rel, logs_rel, "SMOKE_K_OPEN_DONE tag=relay-click err=<nil>", since=relay_mark)
    _wait_openurl_popup_and_verify(ctx_rel, page_rel, popups_rel, "/openurl-target.html?case=relay-click", label)
    wait_for_js_value(
        page_rel,
        "() => ({ active: Boolean(window.__ambiHostController?.getState?.().openURLRelayActive), dom: document.querySelectorAll('div.ambi-openurl-relay').length })",
        {"active": False, "dom": 0},
        label,
        "openURLRelay unmounted after link click",
    )
    rel_ev = page_rel.evaluate("() => ({ bu: window.__openURLBeforeUnload, ph: window.__openURLPageHide })")
    assert rel_ev == {"bu": 0, "ph": 0}, f"[{label}] relay link click triggered unload event: {rel_ev}"
    _finish_session_k_page(ctx_rel, page_rel, logs_rel, errs_rel, label, "part3")

    # Part 4: Fresh inactive page -> Escape dismisses openURLRelay and restores focus to CANVAS.
    ctx_esc, page_esc, logs_esc, errs_esc, _ = _open_session_k_page(browser, url, parsed_url, blocked_urls)
    esc_mark = len(logs_esc)
    page_esc.set_viewport_size({"width": 674, "height": 480})
    wait_for_marker(page_esc, logs_esc, "SMOKE_K_RELAY_MOUNTED", since=esc_mark)
    wait_for_js_value(
        page_esc,
        "() => Boolean(document.querySelector('div.ambi-openurl-relay a.ambi-openurl-link'))",
        True,
        label,
        "openURLRelay mounted for Escape",
    )
    page_esc.evaluate("() => document.querySelector('div.ambi-openurl-relay a.ambi-openurl-link')?.focus()")
    page_esc.keyboard.press("Escape")
    wait_for_marker(page_esc, logs_esc, "SMOKE_K_OPEN_DONE tag=relay-escape err=platform: operation canceled", since=esc_mark)
    wait_for_js_value(
        page_esc,
        "() => ({ active: Boolean(window.__ambiHostController?.getState?.().openURLRelayActive), focus: document.activeElement?.tagName || '' })",
        {"active": False, "focus": "CANVAS"},
        label,
        "Escape unmounted openURLRelay and restored CANVAS focus",
    )
    _finish_session_k_page(ctx_esc, page_esc, logs_esc, errs_esc, label, "part4")

    # Part 5: Fresh inactive page -> Cancel button dismisses openURLRelay and restores focus to CANVAS.
    ctx_can, page_can, logs_can, errs_can, _ = _open_session_k_page(browser, url, parsed_url, blocked_urls)
    can_mark = len(logs_can)
    page_can.set_viewport_size({"width": 675, "height": 480})
    wait_for_marker(page_can, logs_can, "SMOKE_K_RELAY_MOUNTED", since=can_mark)
    wait_for_js_value(
        page_can,
        "() => Boolean(document.querySelector('div.ambi-openurl-relay button'))",
        True,
        label,
        "openURLRelay mounted for Cancel button",
    )
    page_can.locator("div.ambi-openurl-relay button").click()
    wait_for_marker(page_can, logs_can, "SMOKE_K_OPEN_DONE tag=relay-cancel err=platform: operation canceled", since=can_mark)
    wait_for_js_value(
        page_can,
        "() => ({ active: Boolean(window.__ambiHostController?.getState?.().openURLRelayActive), focus: document.activeElement?.tagName || '' })",
        {"active": False, "focus": "CANVAS"},
        label,
        "Cancel unmounted openURLRelay and restored CANVAS focus",
    )
    _finish_session_k_page(ctx_can, page_can, logs_can, errs_can, label, "part5")
    assert not blocked_urls, f"[{label}] unexpected external urls: {blocked_urls}"
    print(f"SESSION_K_OK label={label} http={http_mode} mailto={mailto_mode} tel={tel_mode}", flush=True)


def _run_platform_worker(task: tuple[str, str, str, str]) -> dict:
    name, url, metrics_url, worker_tmp_str = task
    worker_tmp = Path(worker_tmp_str)
    worker_tmp.mkdir(parents=True, exist_ok=True)
    buf = io.StringIO()
    meta: dict[str, str] = {}
    err_tb = ""
    try:
        with contextlib.redirect_stdout(buf):
            with sync_playwright() as p:
                if name == "chromium_main":
                    chromium = _launch_chromium(p, [])
                    try:
                        bfcache_verified, unload_verified, visibility_trigger = run_session_a(chromium, url, expect_metrics=False)
                        run_session_b(chromium, url)
                        run_session_a(chromium, metrics_url, expect_metrics=True)
                        run_session_d_ime(chromium, "chromium-editcontext", url, expect_backend="editcontext", use_cdp=True)
                        run_session_e_2a2a(chromium, "chromium-2a2a", url, granted_clipboard=True, use_cdp_media=True)
                        run_session_f_2a2b(chromium, "chromium-fsa", url, mode="chromium-fsa", tmp=worker_tmp)
                        run_session_g1_aria(chromium, "chromium-editcontext", url, expect_backend="editcontext", use_cdp=True)
                        run_session_g2_aria_bridge(chromium, "chromium-editcontext", url, expect_backend="editcontext", use_cdp=True)
                        run_session_j_3c1_hostwebview(chromium, "chromium-hostwebview", url)
                        run_session_k_openurl(chromium, "chromium-openurl", url)
                        meta = {
                            "bfcache_verified": bfcache_verified,
                            "unload_verified": unload_verified,
                            "visibility_trigger": visibility_trigger,
                        }
                    finally:
                        chromium.close()
                elif name == "chromium_aux":
                    chromium = _launch_chromium(p, [])
                    try:
                        run_session_f_2a2b(chromium, "chromium-fallback", url, mode="chromium-fallback", tmp=worker_tmp)
                    finally:
                        chromium.close()
                    chromium_ta = _launch_chromium(p, ["--disable-blink-features=EditContext"])
                    try:
                        run_session_d_ime(chromium_ta, "chromium-textarea", url, expect_backend="textarea", use_cdp=True, hide_edit_context=True)
                        run_session_g1_aria(chromium_ta, "chromium-textarea", url, expect_backend="textarea", use_cdp=True, hide_edit_context=True)
                        run_session_g2_aria_bridge(chromium_ta, "chromium-textarea", url, expect_backend="textarea", use_cdp=True, hide_edit_context=True)
                    finally:
                        chromium_ta.close()
                elif name == "firefox":
                    firefox = _launch_firefox(p, worker_tmp)
                    try:
                        run_session_c(firefox, "firefox", url)
                        run_session_d_ime(firefox, "firefox-textarea", url, expect_backend="textarea", use_cdp=False)
                        run_session_e_2a2a(firefox, "firefox-2a2a", url, granted_clipboard=False, block_native_clipboard=True)
                        run_session_f_2a2b(firefox, "firefox", url, mode="firefox", tmp=worker_tmp)
                        run_session_g1_aria(firefox, "firefox-textarea", url, expect_backend="textarea", use_cdp=False)
                        run_session_g2_aria_bridge(firefox, "firefox-textarea", url, expect_backend="textarea", use_cdp=False)
                        run_session_j_3c1_hostwebview(firefox, "firefox-hostwebview", url)
                        run_session_k_openurl(firefox, "firefox-openurl", url)
                    finally:
                        firefox.close()
                elif name == "webkit":
                    webkit = p.webkit.launch(headless=True)
                    try:
                        run_session_c(webkit, "webkit", url)
                        run_session_d_ime(webkit, "webkit-textarea", url, expect_backend="textarea", use_cdp=False)
                        run_session_e_2a2a(webkit, "webkit-2a2a", url, granted_clipboard=False, block_native_clipboard=True)
                        run_session_f_2a2b(webkit, "webkit", url, mode="webkit", tmp=worker_tmp)
                        run_session_g1_aria(webkit, "webkit-textarea", url, expect_backend="textarea", use_cdp=False)
                        run_session_g2_aria_bridge(webkit, "webkit-textarea", url, expect_backend="textarea", use_cdp=False)
                        run_session_j_3c1_hostwebview(webkit, "webkit-hostwebview", url)
                        run_session_k_openurl(webkit, "webkit-openurl", url)
                    finally:
                        webkit.close()
                else:
                    raise ValueError(f"unknown platform worker: {name}")
    except BaseException:
        err_tb = traceback.format_exc()
    return {"name": name, "stdout": buf.getvalue(), "meta": meta, "error": err_tb}


def main() -> int:
    parser = argparse.ArgumentParser(description="ADR-084 cross-browser platform smoke test")
    parser.add_argument(
        "--browsers",
        default="chromium,firefox,webkit",
        help="Comma-separated list of browsers to test (chromium,firefox,webkit)",
    )
    parser.add_argument(
        "--workers",
        type=int,
        default=_default_workers(4),
        help="Concurrent browser worker processes (1 for serial; default min(4, max(1, cpu//2)))",
    )
    args = parser.parse_args()
    if args.workers < 1:
        raise SystemExit(f"invalid --workers={args.workers}; must be >= 1")
    selected = {b.strip().lower() for b in args.browsers.split(",") if b.strip()}
    valid = {"chromium", "firefox", "webkit"}
    unknown = selected - valid
    if unknown or not selected:
        raise SystemExit(f"invalid --browsers={args.browsers!r}; valid values: chromium,firefox,webkit")

    pb_before = read_macos_pasteboard_change_count()
    with tempfile.TemporaryDirectory(prefix="ambi-web-plat-smoke-") as tmp_str:
        tmp = Path(tmp_str)
        print("Building ambi-web, default bundle, and ambi_metrics bundle...", flush=True)
        bin_path, bundle_dir, metrics_dir = build_ambi_web_and_bundles(tmp)
        prod_dir = build_prod_bundle(bin_path, tmp)
        proc, url = start_server(bin_path, bundle_dir)
        metrics_proc, metrics_url = start_server(bin_path, metrics_dir)
        print(f"Serving default bundle at {url} and metrics bundle at {metrics_url} (workers={args.workers})", flush=True)
        bfcache_verified = "skipped"
        unload_verified = "skipped"
        visibility_trigger = "skipped"
        try:
            worker_names: list[str] = []
            if "chromium" in selected:
                worker_names.extend(["chromium_main", "chromium_aux"])
            if "firefox" in selected:
                worker_names.append("firefox")
            if "webkit" in selected:
                worker_names.append("webkit")
            tasks = [(name, url, metrics_url, str(tmp / f"worker-{name}")) for name in worker_names]
            if args.workers == 1 or len(tasks) <= 1:
                results = [_run_platform_worker(t) for t in tasks]
            else:
                with ProcessPoolExecutor(max_workers=min(args.workers, len(tasks))) as pool:
                    results = list(pool.map(_run_platform_worker, tasks))
            failed = False
            for res in results:
                if res["stdout"]:
                    sys.stdout.write(res["stdout"])
                    sys.stdout.flush()
                if res["error"]:
                    sys.stderr.write(f"[worker:{res['name']}] FAILED:\n{res['error']}\n")
                    sys.stderr.flush()
                    failed = True
                elif res["name"] == "chromium_main":
                    bfcache_verified = res["meta"].get("bfcache_verified", bfcache_verified)
                    unload_verified = res["meta"].get("unload_verified", unload_verified)
                    visibility_trigger = res["meta"].get("visibility_trigger", visibility_trigger)
            if failed:
                raise SystemExit(1)
            run_session_h_5b2_prod_startup(selected, bin_path, prod_dir, url)
            run_session_i_4b1_agent(selected, bin_path, bundle_dir, prod_dir)
        finally:
            for sp in (proc, metrics_proc):
                sp.terminate()
                try:
                    sp.wait(timeout=5)
                except subprocess.TimeoutExpired:
                    sp.kill()

        pb_after = read_macos_pasteboard_change_count()
        if pb_before is not None and pb_after is not None:
            assert pb_before == pb_after, f"host macOS NSPasteboard.changeCount mutated: {pb_before} -> {pb_after}"
            print(f"host_pasteboard_change_count_unchanged={pb_before}", flush=True)
        print(f"visibility_trigger={visibility_trigger}", flush=True)
        print(f"bfcache_verified={bfcache_verified}", flush=True)
        print(f"unload_verified={unload_verified}", flush=True)
        print("safari_native_gesture=unverified_requires_real_macos_safari", flush=True)
        if selected == valid:
            print("ALL PLAYWRIGHT CROSS-BROWSER 5B-2 ACCEPTANCE ASSERTIONS PASSED (0 SKIP)", flush=True)
        else:
            subset = ",".join(sorted(selected))
            print(f"SUBSET PLAYWRIGHT 5B-2 ACCEPTANCE ASSERTIONS PASSED browsers={subset}", flush=True)
        return 0


if __name__ == "__main__":
    raise SystemExit(main())
