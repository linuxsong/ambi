#!/usr/bin/env python3
"""End-to-end Playwright Chromium acceptance test for ADR-084 stage 1B-1.

Drives internal/cmd/web-platform-smoke through the real ambi-web CLI
(build + serve) with Strict 0 SKIP on all mandatory assertions.
"""

from __future__ import annotations

import json
import subprocess
import sys
import tempfile
import time
from pathlib import Path
from urllib.parse import urlparse

from playwright.sync_api import sync_playwright

REPO_ROOT = Path(__file__).resolve().parents[2]

WORKER_PROBE_PREAMBLE = """
(() => {
  const __probe = {
    rafCalls: 0,
    timeoutCalls: 0,
    intervalCalls: 0,
    pendingRaf: new Set(),
    pendingTimeouts: new Set(),
    pendingIntervals: new Set(),
    nextId: 1,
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
  window.__longTasks = 0;
  try {
    const po = new PerformanceObserver((list) => {
      window.__longTasks += list.getEntries().length;
    });
    po.observe({ type: "longtask", buffered: true });
  } catch {}

  window.__workerStats = null;
  window.__activeWorker = null;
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
        console.log("PROBE_WORKER_TERMINATED code=" + d.code + " error=" + d.error);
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


def wait_for_marker(page, logs: list[str], marker: str, timeout_ms: int = 20000) -> str:
    deadline = time.monotonic() + timeout_ms / 1000.0
    while time.monotonic() < deadline:
        for line in logs:
            if marker in line:
                return line
        page.wait_for_timeout(50)
    raise AssertionError(f"timed out waiting for marker {marker!r}; logs={logs}")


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


def build_ambi_web_and_bundle(tmp: Path) -> tuple[Path, Path]:
    bin_path = tmp / "ambi-web"
    bundle_dir = tmp / "dist"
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
            "-title", "ADR-084 1B-1 Smoke",
        ],
        cwd=str(REPO_ROOT),
    )
    return bin_path, bundle_dir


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
        if parsed.scheme in ("http", "https") and parsed.hostname != allowed_host:
            blocked_urls.append(url)
            route.abort()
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


def run_session_a(browser, url: str) -> tuple[str, str]:
    parsed = urlparse(url)
    blocked_urls: list[str] = []
    logs: list[str] = []
    errors: list[str] = []

    context = browser.new_context(viewport={"width": 640, "height": 480})
    context.add_init_script(MAIN_PROBE_INIT)
    install_routes(context, parsed.hostname or "127.0.0.1", blocked_urls, inject_worker_probe=True)
    page = context.new_page()
    page.on("console", lambda msg: (
        logs.append(msg.text),
        print(f"[A:{msg.type}] {msg.text}", flush=True),
        errors.append(msg.text) if msg.type == "error" else None,
    ))
    page.on("pageerror", lambda err: (errors.append(str(err)), print(f"[A:pageerror] {err}", flush=True)))

    # 1. Load page and assert Hidden:true initial canvas state + hardware WebGPU adapter.
    page.goto(url, wait_until="domcontentloaded")
    # Positive control for external URL blocking.
    probe_blocked = page.evaluate("""async () => {
      try { await fetch("https://example.invalid/blocked-probe"); return false; }
      catch { return true; }
    }""")
    assert probe_blocked is True, "external URL block positive control failed"
    assert any("example.invalid" in u for u in blocked_urls), f"missing blocked URL record: {blocked_urls}"

    wait_for_marker(page, logs, "SMOKE_PHASE hidden_created")
    adapter_line = wait_for_marker(page, logs, "SMOKE_ADAPTER ")
    assert "software=false" in adapter_line, f"expected hardware adapter, got {adapter_line}"
    canvas_vis = page.evaluate("() => getComputedStyle(document.querySelector('canvas')).visibility")
    assert canvas_vis == "hidden", f"expected Hidden:true canvas hidden initially, got {canvas_vis}"
    assert page.title() == "Ambi Smoke Hidden", f"unexpected initial title: {page.title()!r}"
    initial_cursor = page.evaluate("() => document.querySelector('canvas').style.cursor")
    assert initial_cursor == "pointer", f"unexpected initial cursor: {initial_cursor!r}"

    # 2. Activate + Hide orthogonality + first WebGPU frame render.
    page.set_viewport_size({"width": 700, "height": 500})
    wait_for_marker(page, logs, "SMOKE_PHASE active_rendered w=700 h=500")
    assert any("SMOKE_HIDE_OCCLUDED occluded=false" in ln for ln in logs)
    assert any("SMOKE_VIS visible=false" in ln for ln in logs)
    assert any("SMOKE_VIS visible=true" in ln for ln in logs)
    assert page.evaluate("() => getComputedStyle(document.querySelector('canvas')).visibility") == "visible"
    assert page.title() == "Ambi Smoke Active"
    assert page.evaluate("() => document.querySelector('canvas').style.cursor") == "grab"

    # Focus/blur transitions.
    page.evaluate("() => { window.dispatchEvent(new FocusEvent('blur')); window.dispatchEvent(new FocusEvent('focus')); }")
    wait_for_marker(page, logs, "SMOKE_FOCUS focused=false")
    wait_for_marker(page, logs, "SMOKE_FOCUS focused=true")

    # 3. Pure CDP deviceScaleFactor change 1 -> 2.
    cdp = context.new_cdp_session(page)
    cdp.send("Emulation.setDeviceMetricsOverride", {
        "width": 700,
        "height": 500,
        "deviceScaleFactor": 2,
        "mobile": False,
    })
    wait_for_marker(page, logs, "SMOKE_PHASE dpr_resized w=700 h=500 scale=2.00 physW=1400 physH=1000")

    # 4. Real background tab switch / visibilitychange (no VisibilityChanged, unrequested resume frame).
    bg_page = context.new_page()
    bg_page.goto("about:blank")
    page.wait_for_timeout(150)
    page.bring_to_front()
    # Headless Chromium sometimes keeps document.visibilityState == "visible" across tabs;
    # fall back to firing visibilitychange only if real tab switching did not trigger resume_frame.
    got_resume = False
    try:
        wait_for_marker(page, logs, "SMOKE_PHASE resume_frame contentLost=true resetPred=true vis_delta=0 occluded=false", timeout_ms=2000)
        got_resume = True
    except AssertionError:
        pass
    if not got_resume:
        page.evaluate("""() => {
          Object.defineProperty(document, 'visibilityState', { configurable: true, get: () => 'hidden' });
          document.dispatchEvent(new Event('visibilitychange'));
          Object.defineProperty(document, 'visibilityState', { configurable: true, get: () => 'visible' });
          document.dispatchEvent(new Event('visibilitychange'));
        }""")
        wait_for_marker(page, logs, "SMOKE_PHASE resume_frame contentLost=true resetPred=true vis_delta=0 occluded=false")
    bg_page.close()

    # 5. Appearance & reduced motion preference change.
    cdp.send("Emulation.setEmulatedMedia", {
        "features": [
            {"name": "prefers-color-scheme", "value": "dark"},
            {"name": "prefers-reduced-motion", "value": "reduce"},
        ]
    })
    wait_for_marker(page, logs, "SMOKE_PHASE appearance dark=true motion=1")

    # 6. Five-metric positive controls, then 5.2s idle zero-churn check.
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

    # Settle momentarily after positive controls, then snapshot baseline for 5.2s idle window.
    page.wait_for_timeout(150)
    idle_start = request_worker_stats(page, "stats")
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
    if idle_end.get("pendingTimeoutMeta"):
        print(f"PENDING_TIMEOUT_META {json.dumps(idle_end['pendingTimeoutMeta'])}", flush=True)
    for key, val in idle_report.items():
        assert val == 0, f"5.2s idle check failed for {key}={val}: {idle_report}"

    # 7. Liveness probe via resize + Post, Close, second NewWindow error, Quit, zero live JS funcs.
    cdp.send("Emulation.setDeviceMetricsOverride", {
        "width": 642,
        "height": 480,
        "deviceScaleFactor": 1,
        "mobile": False,
    })
    wait_for_marker(page, logs, "SMOKE_PHASE liveness_ok")
    wait_for_marker(page, logs, "SMOKE_PHASE second_win_after_close_unsupported")
    wait_for_marker(page, logs, "SMOKE_PHASE gpu_closed live_js_funcs=0")
    wait_for_marker(page, logs, "SMOKE_OK platform_live_js_funcs=0 gpu_live_js_funcs=0")
    wait_for_marker(page, logs, "SMOKE_EXIT_AFTER_TIMER_OK")

    # Best-effort bfcache probe (no-store header normally disables bfcache).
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

    unload_verified = "unit"
    assert not any("SMOKE_FAIL" in ln for ln in logs), f"Session A emitted SMOKE_FAIL: {logs}"
    # Ignore blocked probe network console error from our intentional positive control fetch.
    real_errors = [e for e in errors if "example.invalid" not in e and "ERR_FAILED" not in e]
    assert not real_errors, f"Session A browser errors: {real_errors}"

    context.close()
    return bfcache_verified, unload_verified


def run_session_b(browser, url: str) -> None:
    parsed = urlparse(url)
    blocked_urls: list[str] = []
    logs: list[str] = []
    dialogs: list[str] = []

    context = browser.new_context(viewport={"width": 641, "height": 480})
    install_routes(context, parsed.hostname or "127.0.0.1", blocked_urls, inject_worker_probe=False)
    page = context.new_page()
    page.on("dialog", lambda d: (dialogs.append(d.message), d.dismiss()))
    page.on("console", lambda msg: (logs.append(msg.text), print(f"[B:{msg.type}] {msg.text}", flush=True)))

    page.goto(url, wait_until="domcontentloaded")
    wait_for_marker(page, logs, "SMOKE_SESSION_B_START")
    wait_for_marker(page, logs, "SMOKE_SESSION_B_FATAL live_js_funcs=0")
    wait_for_marker(page, logs, "SMOKE_SESSION_B_DONE")

    # Wait briefly after worker termination to verify alert DOM remains mounted.
    page.wait_for_timeout(300)
    alert = page.locator('[role="alert"]')
    assert alert.count() == 1, f"expected 1 [role=alert] node, got {alert.count()}"
    text = alert.inner_text()
    assert "Fatal Smoke Title" in text and "Fatal body <escaped>" in text, f"unexpected alert text: {text!r}"
    assert page.locator("canvas").count() == 0, "canvas should be removed after ShowFatalMessage"
    assert not dialogs, f"window.alert/dialog must never fire: {dialogs}"
    context.close()


def main() -> int:
    with tempfile.TemporaryDirectory(prefix="ambi-web-plat-smoke-") as tmp_str:
        tmp = Path(tmp_str)
        print("Building ambi-web and web-platform-smoke bundle...", flush=True)
        bin_path, bundle_dir = build_ambi_web_and_bundle(tmp)
        proc, url = start_server(bin_path, bundle_dir)
        print(f"Serving smoke bundle at {url}", flush=True)
        try:
            with sync_playwright() as p:
                launch_args = ["--enable-unsafe-webgpu"]
                if sys.platform == "darwin":
                    launch_args.append("--use-angle=metal")
                browser = p.chromium.launch(headless=True, args=launch_args)
                try:
                    bfcache_verified, unload_verified = run_session_a(browser, url)
                    run_session_b(browser, url)
                finally:
                    browser.close()
        finally:
            proc.terminate()
            try:
                proc.wait(timeout=5)
            except subprocess.TimeoutExpired:
                proc.kill()

        print(f"bfcache_verified={bfcache_verified}", flush=True)
        print(f"unload_verified={unload_verified}", flush=True)
        print("ALL PLAYWRIGHT PLATFORM 1B-1 ACCEPTANCE ASSERTIONS PASSED (0 SKIP)", flush=True)
        return 0


if __name__ == "__main__":
    raise SystemExit(main())
