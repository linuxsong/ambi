//go:build windows

package win32

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
	"golang.org/x/sys/windows"
)

type win32LifecycleSpyHandler struct {
	recorder
	closedCount int
	dragEvents  []platform.ExternalDragEvent
	onDrag      func(platform.ExternalDragEvent)
	hostEvents  []struct {
		id string
		ev platform.WebViewEvent
	}
	onHostEvent func(string, platform.WebViewEvent)
}

func (h *win32LifecycleSpyHandler) Closed() {
	h.closedCount++
	h.recorder.Closed()
}

func (h *win32LifecycleSpyHandler) ExternalDrag(_ platform.Window, e platform.ExternalDragEvent) platform.DragOperation {
	h.dragEvents = append(h.dragEvents, e)
	if h.onDrag != nil {
		h.onDrag(e)
	}
	return platform.DragNone
}

func (h *win32LifecycleSpyHandler) HostEvent(id string, ev any) {
	wvEv, ok := ev.(platform.WebViewEvent)
	if !ok {
		return
	}
	h.hostEvents = append(h.hostEvents, struct {
		id string
		ev platform.WebViewEvent
	}{id, wvEv})
	if h.onHostEvent != nil {
		h.onHostEvent(id, wvEv)
	}
}

func withStubDestroyWindow(t *testing.T) *[]uintptr {
	t.Helper()
	var destroyed []uintptr
	prev := destroyWindowFn
	destroyWindowFn = func(hwnd uintptr) bool {
		destroyed = append(destroyed, hwnd)
		return true
	}
	t.Cleanup(func() { destroyWindowFn = prev })
	return &destroyed
}

func drainWin32Posted(p *plat) {
	for {
		p.mu.Lock()
		q := p.queue
		p.queue = nil
		p.mu.Unlock()
		if len(q) == 0 {
			return
		}
		for _, fn := range q {
			fn()
		}
	}
}

func TestWin32PendingDestroysSurviveQuitAndShutdownLoop(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	destroyed := withStubDestroyWindow(t)

	// Path A: window closes before Quit() with HoldDestroy active, so Close() removes it
	// from p.windows/p.order. After HoldDestroy releases, Quit() drops p.queue; FlushPendingDestroys
	// and shutdown() must still DestroyWindow its HWND once.
	p := &plat{windows: make(map[uintptr]*window)}
	p.setThread(windows.GetCurrentThreadId())
	hA := &win32LifecycleSpyHandler{}
	wA := &window{p: p, h: hA, hwnd: 0x1111}
	p.windows[wA.hwnd] = wA
	p.order = append(p.order, wA)

	relA := wA.HoldDestroy()
	if relA == nil {
		t.Fatal("HoldDestroy returned nil before Close")
	}
	wA.Close()
	if !wA.closed || len(p.windows) != 0 || len(p.order) != 0 || len(*destroyed) != 0 {
		t.Fatalf("post-Close state invalid while held: closed=%v maps=(%d,%d) destroyed=%v",
			wA.closed, len(p.windows), len(p.order), *destroyed)
	}
	relA()
	// Drop queued finishDestroy post (simulating Quit() terminating GetMessage before runPosted).
	p.mu.Lock()
	p.queue = nil
	p.mu.Unlock()

	p.FlushPendingDestroys()
	if !slices.Equal(*destroyed, []uintptr{0x1111}) {
		t.Fatalf("FlushPendingDestroys did not destroy pending HWND: %#x", *destroyed)
	}

	// Path B + rejection during shutdown: another open window whose Closed() tries
	// NewWindow/NewTray/NewTrayPanel must not escape shutdown().
	hB := &win32LifecycleSpyHandler{}
	var newWinErr, newTrayErr, newPanelErr error
	p2 := &plat{windows: make(map[uintptr]*window), running: true}
	p2.setThread(windows.GetCurrentThreadId())
	tr := &tray{p: p2}
	hB.onClosed = func() {
		_, newWinErr = p2.NewWindow(platform.WindowOptions{Width: 100, Height: 100}, &win32LifecycleSpyHandler{})
		_, newTrayErr = p2.NewTray(platform.TraySpec{}, &win32TrayMenuSpy{})
		_, newPanelErr = p2.NewTrayPanel(tr, platform.TrayPanelOptions{Width: 100, Height: 100}, &win32LifecycleSpyHandler{})
	}
	wB := &window{p: p2, h: hB, hwnd: 0x2222}
	p2.windows[wB.hwnd] = wB
	p2.order = append(p2.order, wB)

	p2.shutdown()
	if !wB.closed || !wB.destroyed || !slices.Equal(*destroyed, []uintptr{0x1111, 0x2222}) {
		t.Fatalf("shutdown missed wB destroy: closed=%v destroyed=%v hwnds=%#x", wB.closed, wB.destroyed, *destroyed)
	}
	if newWinErr == nil || !strings.Contains(newWinErr.Error(), "outside Run") ||
		newTrayErr == nil || newPanelErr == nil {
		t.Fatalf("expected creation rejection during shutdown: win=%v tray=%v panel=%v", newWinErr, newTrayErr, newPanelErr)
	}
}

func TestWin32RetireDragLeaveReentrancySingleCleanup(t *testing.T) {
	_ = withStubDestroyWindow(t)
	p := &plat{windows: make(map[uintptr]*window)}
	h := &win32LifecycleSpyHandler{}
	var w *window
	h.onDrag = func(e platform.ExternalDragEvent) {
		if e.Kind == platform.ExternalDragLeave {
			if !w.closed {
				t.Error("w.closed must already be true before ExternalDragLeave on close")
			}
			w.Close()
		}
	}
	w = &window{p: p, h: h, hidden: true}
	w.drop = &dropTargetState{w: w, active: true}

	w.Close()
	w.Close()
	if h.closedCount != 1 {
		t.Fatalf("Closed called %d times, want 1", h.closedCount)
	}
	if len(h.dragEvents) != 1 || h.dragEvents[0].Kind != platform.ExternalDragLeave {
		t.Fatalf("drag events = %+v, want single ExternalDragLeave", h.dragEvents)
	}
}

type win32TrayMenuSpy struct {
	platform.TrayHandler
	onOpening func()
	selected  []string
}

func (s *win32TrayMenuSpy) Activated()             {}
func (s *win32TrayMenuSpy) MenuOpening()           { s.onOpening() }
func (s *win32TrayMenuSpy) MenuSelected(id string) { s.selected = append(s.selected, id) }

func TestWin32TrayShowMenuRechecksClosedAndShutdownAfterMenuOpening(t *testing.T) {
	var trackCalls int
	prevTrack := trackPopupMenuFn
	trackPopupMenuFn = func(_, _ uintptr, _, _ int32, _ uintptr) uintptr {
		trackCalls++
		return 1
	}
	defer func() { trackPopupMenuFn = prevTrack }()

	for _, tc := range []struct {
		name   string
		mutate func(*plat, *tray)
	}{
		{name: "closed", mutate: func(_ *plat, tr *tray) { tr.closed = true }},
		{name: "shuttingDown", mutate: func(p *plat, _ *tray) { p.shuttingDown = true }},
		{name: "quit", mutate: func(p *plat, _ *tray) { p.quit.Store(true) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			trackCalls = 0
			var openCalls int
			p := &plat{windows: make(map[uintptr]*window)}
			spy := &win32TrayMenuSpy{}
			tr := &tray{
				p: p,
				h: spy,
				spec: platform.TraySpec{
					Menu: []platform.MenuItem{{ID: "item1", Title: "One"}},
				},
			}
			spy.onOpening = func() {
				openCalls++
				tc.mutate(p, tr)
			}
			tr.showMenu(10, 20)
			if openCalls != 1 || trackCalls != 0 || len(spy.selected) != 0 {
				t.Fatalf("showMenu did not abort after MenuOpening (%s): open=%d track=%d selected=%v",
					tc.name, openCalls, trackCalls, spy.selected)
			}
		})
	}
}

func setupRealWebHostParentWindow(t *testing.T, h *win32LifecycleSpyHandler) (*plat, *window) {
	t.Helper()
	runtime.LockOSThread()
	t.Cleanup(runtime.UnlockOSThread)

	if err := findProcs(requiredProcs); err != nil {
		t.Fatalf("findProcs(requiredProcs): %v", err)
	}
	inst := call(procGetModuleHandleW, 0)
	if err := registerClasses(inst); err != nil {
		t.Fatalf("registerClasses: %v", err)
	}
	p := &plat{
		instance: inst,
		windows:  make(map[uintptr]*window),
		running:  true,
	}
	p.setThread(windows.GetCurrentThreadId())
	p.webView.creating = 1 // bypass loadWebView2()/createWebEnvironment() in unit tests
	if !active.CompareAndSwap(nil, p) {
		t.Fatal("another win32 plat was unexpectedly active")
	}

	w := &window{p: p, h: h, hidden: true, webHosts: make(map[string]*webHost)}
	p.creating = w
	hwnd, _, err := procCreateWindowExW.Call(0, uintptr(unsafe.Pointer(classWindow)), 0, wsPopup,
		0, 0, 16, 16, 0, 0, inst, 0)
	p.creating = nil
	if hwnd == 0 {
		p.webView.creating = 0
		p.setThread(0)
		active.CompareAndSwap(p, nil)
		t.Fatalf("CreateWindowExW: %v", err)
	}
	w.ready = true
	p.order = append(p.order, w)
	t.Cleanup(func() {
		p.webView.creating = 0
		p.webView.waiting = nil
		for _, host := range w.webHosts {
			host.dispose()
		}
		if call(procIsWindow, hwnd) != 0 {
			call(procDestroyWindow, hwnd)
		}
		p.setThread(0)
		active.CompareAndSwap(p, nil)
	})
	return p, w
}

func TestWin32WebViewMarkTerminatedGenerationAndReloadGuard(t *testing.T) {
	t.Run("reload-in-eval-skips-stale-terminated-and-settles-detached-captures", func(t *testing.T) {
		h := &win32LifecycleSpyHandler{}
		p, w := setupRealWebHostParentWindow(t, h)
		host := &webHost{
			w:          w,
			spec:       platform.HostSpec{Kind: platform.HostWebView, ID: "wv"},
			session:    webSession{phase: webPhaseReady, epoch: 1},
			navigation: webNavigation{source: "https://example.com/initial"},
			commands: []platform.WebViewCommand{
				{Kind: platform.WebViewCmdPostMessage, Data: "stale-queued"},
				{Kind: platform.WebViewCmdEval, ReqID: 5},
			},
			evals:    make(map[*webEval]struct{}),
			captures: make(map[*webCapture]struct{}),
		}
		w.webHosts["wv"] = host
		oldEval1 := &webEval{id: 1}
		oldEval2 := &webEval{id: 2}
		host.evals[oldEval1] = struct{}{}
		host.evals[oldEval2] = struct{}{}
		var oldCaptureDone, newCaptureDone int
		host.captures[&webCapture{done: func(img platform.HostImage) {
			if img.Pixels != nil || img.Region != (platform.Rect{}) {
				t.Errorf("detached capture received non-empty image: %+v", img)
			}
			oldCaptureDone++
		}}] = struct{}{}
		newEval := &webEval{id: 3}

		// Enqueue one stale page event (must drop across termination/reload) and one
		// already COM-completed Eval event (must still settle once via postEvalEvent).
		host.postEvent(platform.WebViewEvent{Kind: platform.WebViewEventMessage, Data: "stale-msg"})
		host.postEvalEvent(platform.WebViewEvent{Kind: platform.WebViewEventEval, ReqID: 99, Result: `"ok"`})

		var reloadErr error
		var reloaded bool
		h.onHostEvent = func(_ string, ev platform.WebViewEvent) {
			if ev.Kind == platform.WebViewEventEval && (ev.ReqID == 1 || ev.ReqID == 2) && !reloaded {
				reloaded = true
				reloadErr = w.HostCommand("wv", platform.WebViewCommand{Kind: platform.WebViewCmdReload})
				if host.evals == nil {
					host.evals = make(map[*webEval]struct{})
				}
				if host.captures == nil {
					host.captures = make(map[*webCapture]struct{})
				}
				host.evals[newEval] = struct{}{}
				host.captures[&webCapture{done: func(platform.HostImage) { newCaptureDone++ }}] = struct{}{}
			}
		}

		host.markTerminated(true)
		drainWin32Posted(p)

		if reloadErr != nil {
			t.Fatalf("HostCommand(Reload) failed: %v", reloadErr)
		}
		var sawTerm, sawStaleMsg bool
		var evalIDs []uint64
		var completedResult string
		for _, he := range h.hostEvents {
			if he.id != "wv" {
				t.Fatalf("unexpected host id %q", he.id)
			}
			switch he.ev.Kind {
			case platform.WebViewEventTerminated:
				sawTerm = true
			case platform.WebViewEventMessage:
				sawStaleMsg = true
			case platform.WebViewEventEval:
				evalIDs = append(evalIDs, he.ev.ReqID)
				if he.ev.ReqID == 99 {
					if he.ev.Err != nil {
						t.Fatalf("completed eval 99 returned error: %v", he.ev.Err)
					}
					completedResult = he.ev.Result
				} else if !errors.Is(he.ev.Err, errWebTerminated) {
					t.Fatalf("terminated eval %d err = %v, want errWebTerminated", he.ev.ReqID, he.ev.Err)
				}
			}
		}
		slices.Sort(evalIDs)
		if sawTerm || sawStaleMsg || completedResult != `"ok"` || !slices.Equal(evalIDs, []uint64{1, 2, 5, 99}) {
			t.Fatalf("unexpected events after Reload(): evalIDs=%v result=%q sawTerm=%v sawStaleMsg=%v all=%+v",
				evalIDs, completedResult, sawTerm, sawStaleMsg, h.hostEvents)
		}
		if oldCaptureDone != 1 || newCaptureDone != 0 {
			t.Fatalf("capture counts mismatch: old=%d new=%d", oldCaptureDone, newCaptureDone)
		}
		if _, ok := host.evals[newEval]; !ok {
			t.Fatal("stale markTerminated dropped new-generation eval")
		}
		if !host.session.isStarting() || host.session.epoch != 4 || host.session.pendingTerm != 0 || host.session.termDeferred || host.container == 0 ||
			call(procIsWindow, host.container) == 0 || len(p.webView.waiting) != 1 {
			t.Fatalf("reloaded host state invalid: session=%+v container=%#x isWindow=%d waiting=%d",
				host.session, host.container,
				call(procIsWindow, host.container), len(p.webView.waiting))
		}
		if len(host.commands) != 1 || host.commands[0].Kind != platform.WebViewCmdNavigate ||
			host.commands[0].URL != "https://example.com/initial" {
			t.Fatalf("reloaded host commands = %+v, want single resume Navigate", host.commands)
		}
	})

	t.Run("early-reload-before-markTerminated-post-and-empty-resume-guard", func(t *testing.T) {
		h := &win32LifecycleSpyHandler{}
		p, w := setupRealWebHostParentWindow(t, h)
		host := &webHost{
			w:          w,
			spec:       platform.HostSpec{Kind: platform.HostWebView, ID: "wv"},
			session:    webSession{phase: webPhaseReady, epoch: 1},
			navigation: webNavigation{pending: "https://example.com/early"},
			commands:   []platform.WebViewCommand{{Kind: platform.WebViewCmdPostMessage, Data: "stale-cmd"}},
			evals:      make(map[*webEval]struct{}),
			captures:   make(map[*webCapture]struct{}),
		}
		w.webHosts["wv"] = host
		host.evals[&webEval{id: 11}] = struct{}{}
		host.postEvent(platform.WebViewEvent{Kind: platform.WebViewEventTitle, Title: "stale-title"})
		host.postEvalEvent(platform.WebViewEvent{Kind: platform.WebViewEventEval, ReqID: 12, Result: `"early-ok"`})

		host.markTerminated(true)
		if err := w.HostCommand("wv", platform.WebViewCommand{Kind: platform.WebViewCmdReload}); err != nil {
			t.Fatalf("early HostCommand(Reload) failed: %v", err)
		}
		drainWin32Posted(p)

		var evalIDs []uint64
		for _, he := range h.hostEvents {
			if he.ev.Kind == platform.WebViewEventTerminated || he.ev.Kind == platform.WebViewEventTitle {
				t.Fatalf("stale event leaked across early Reload: %+v", he)
			}
			if he.ev.Kind == platform.WebViewEventEval {
				evalIDs = append(evalIDs, he.ev.ReqID)
			}
		}
		slices.Sort(evalIDs)
		if !slices.Equal(evalIDs, []uint64{11, 12}) {
			t.Fatalf("early reload evalIDs = %v, want [11 12]", evalIDs)
		}
		if len(host.commands) != 1 || host.commands[0].URL != "https://example.com/early" {
			t.Fatalf("early reload commands = %+v", host.commands)
		}

		// Reload with empty resume URL rejects cleanly without clearing browserLost.
		host.navigation = webNavigation{}
		host.session.phase = webPhaseBrowserLost
		beforeEpoch := host.session.epoch
		if err := w.HostCommand("wv", platform.WebViewCommand{Kind: platform.WebViewCmdReload}); err == nil {
			t.Fatal("expected error for Reload without resume URL")
		}
		if host.session.epoch != beforeEpoch || !host.session.isBrowserLost() {
			t.Fatalf("failed Reload mutated host: session=%+v beforeEpoch=%d", host.session, beforeEpoch)
		}
	})

	t.Run("browser-lost-without-reload-still-delivers-terminated", func(t *testing.T) {
		p := &plat{windows: make(map[uintptr]*window)}
		h := &win32LifecycleSpyHandler{}
		w := &window{p: p, h: h, webHosts: make(map[string]*webHost)}
		host := &webHost{
			w:        w,
			spec:     platform.HostSpec{Kind: platform.HostWebView, ID: "wv"},
			session:  webSession{phase: webPhaseReady, epoch: 1},
			evals:    make(map[*webEval]struct{}),
			captures: make(map[*webCapture]struct{}),
		}
		w.webHosts["wv"] = host
		eval1 := &webEval{id: 10}
		host.evals[eval1] = struct{}{}
		var captureDone int
		host.captures[&webCapture{done: func(platform.HostImage) { captureDone++ }}] = struct{}{}

		host.markTerminated(true)
		drainWin32Posted(p)

		if len(h.hostEvents) != 2 ||
			h.hostEvents[0].ev.Kind != platform.WebViewEventEval || !errors.Is(h.hostEvents[0].ev.Err, errWebTerminated) ||
			h.hostEvents[1].ev.Kind != platform.WebViewEventTerminated {
			t.Fatalf("browserLost events = %+v, want [Eval(errWebTerminated), Terminated]", h.hostEvents)
		}
		if captureDone != 1 || host.session.epoch != 3 || !host.session.isBrowserLost() || host.session.pendingTerm != 0 ||
			len(host.evals) != 0 || len(host.captures) != 0 {
			t.Fatalf("post-termination cleanup mismatch: captureDone=%d session=%+v evals=%d captures=%d",
				captureDone, host.session, len(host.evals), len(host.captures))
		}
	})

	t.Run("failed-reload-or-navigate-preserves-pendingTerm-across-rollback", func(t *testing.T) {
		const hrFail = uintptr(0x80004005)
		var vtable [64]uintptr
		failCB := windows.NewCallback(func(uintptr) uintptr { return hrFail })
		failArgCB := windows.NewCallback(func(_, _ uintptr) uintptr { return hrFail })
		noopReleaseCB := windows.NewCallback(func(uintptr) uintptr { return 0 })
		vtable[unknownRelease] = noopReleaseCB
		vtable[webNavigate] = failArgCB
		vtable[webReload] = failCB
		type fakeCOM struct{ vt *uintptr }
		coreObj := &fakeCOM{vt: &vtable[0]}
		defer runtime.KeepAlive(coreObj)
		defer runtime.KeepAlive(&vtable)

		h := &win32LifecycleSpyHandler{}
		p, w := setupRealWebHostParentWindow(t, h)
		host := &webHost{
			w:          w,
			spec:       platform.HostSpec{Kind: platform.HostWebView, ID: "wv"},
			session:    webSession{phase: webPhaseReady, epoch: 1},
			navigation: webNavigation{source: "https://example.com/ok"},
			evals:      make(map[*webEval]struct{}),
			captures:   make(map[*webCapture]struct{}),
		}
		w.webHosts["wv"] = host
		defer func() { host.core = 0 }()
		host.evals[&webEval{id: 77}] = struct{}{}

		host.markTerminated(false)
		// 1. Navigate with core == 0 fails cleanly without advancing epoch.
		if err := w.HostCommand("wv", platform.WebViewCommand{Kind: platform.WebViewCmdNavigate, URL: "https://example.com/nil"}); !errors.Is(err, errWebHostClosed) {
			t.Fatalf("Navigate(core=0) err = %v, want errWebHostClosed", err)
		}
		if !host.session.isTerminated() || host.session.epoch != 2 || host.session.pendingTerm != 2 ||
			host.navigation.source != "https://example.com/ok" || host.navigation.pending != "" {
			t.Fatalf("Navigate(core=0) mutated state: session=%+v nav=%+v", host.session, host.navigation)
		}

		// 2. Same-controller Reload() and Navigate() HRESULT failures advance epoch via
		// rollbackRecovery (no ABA) while preserving pendingTerm and Terminated.
		host.core = comObject(uintptr(unsafe.Pointer(coreObj)))
		if err := w.HostCommand("wv", platform.WebViewCommand{Kind: platform.WebViewCmdReload}); err == nil {
			t.Fatal("Reload(E_FAIL) unexpectedly succeeded")
		}
		if !host.session.isTerminated() || host.session.epoch != 4 || host.session.pendingTerm != 2 {
			t.Fatalf("Reload(E_FAIL) corrupted state: session=%+v", host.session)
		}
		if err := w.HostCommand("wv", platform.WebViewCommand{Kind: platform.WebViewCmdNavigate, URL: "https://example.com/fail"}); err == nil {
			t.Fatal("Navigate(E_FAIL) unexpectedly succeeded")
		}
		if !host.session.isTerminated() || host.session.epoch != 6 || host.session.pendingTerm != 2 ||
			host.navigation.source != "https://example.com/ok" || host.navigation.pending != "" {
			t.Fatalf("Navigate(E_FAIL) corrupted state: session=%+v nav=%+v", host.session, host.navigation)
		}

		// Queued markTerminated cleanup still passes inspectPendingTerm() and delivers both Eval failure and Terminated.
		drainWin32Posted(p)
		if len(h.hostEvents) != 2 ||
			h.hostEvents[0].ev.Kind != platform.WebViewEventEval || h.hostEvents[0].ev.ReqID != 77 || !errors.Is(h.hostEvents[0].ev.Err, errWebTerminated) ||
			h.hostEvents[1].ev.Kind != platform.WebViewEventTerminated {
			t.Fatalf("pending termination dropped after failed recovery: %+v", h.hostEvents)
		}
	})
}

func TestWin32FinishDestroySafepointThreadCheckRetryAndNCDestroy(t *testing.T) {
	t.Run("defers-inside-dispatch-and-retries-failed-destroy", func(t *testing.T) {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		var destroyAttempts int
		var allowDestroy bool
		prev := destroyWindowFn
		destroyWindowFn = func(hwnd uintptr) bool {
			destroyAttempts++
			return allowDestroy
		}
		defer func() { destroyWindowFn = prev }()

		p := &plat{windows: make(map[uintptr]*window), running: true}
		p.setThread(windows.GetCurrentThreadId())
		w := &window{p: p, h: &win32LifecycleSpyHandler{}, hwnd: 0x3333}
		p.windows[w.hwnd] = w
		p.order = append(p.order, w)

		// Simulate Close inside DispatchMessageW: Close must only queue pendingDestroys,
		// and FlushPendingDestroys inside dispatchDepth>0 must not DestroyWindow inline.
		p.dispatchDepth = 1
		w.Close()
		p.FlushPendingDestroys()
		if destroyAttempts != 0 || w.destroyed || !slices.Contains(p.pendingDestroys, w) {
			t.Fatalf("DestroyWindow ran during DispatchMessageW: attempts=%d destroyed=%v", destroyAttempts, w.destroyed)
		}
		p.dispatchDepth = 0

		// First top-level flush fails DestroyWindow: window remains tracked for retry.
		p.flushPendingDestroys()
		if destroyAttempts != 1 || w.destroyed || w.hwnd != 0x3333 || !slices.Contains(p.pendingDestroys, w) {
			t.Fatalf("failed DestroyWindow dropped from pendingDestroys: attempts=%d destroyed=%v hwnd=%#x pending=%d",
				destroyAttempts, w.destroyed, w.hwnd, len(p.pendingDestroys))
		}

		// Reentrancy guard: finishDestroy while w.destroying is true must be ignored.
		w.destroying = true
		p.flushPendingDestroys()
		w.destroying = false
		if destroyAttempts != 1 {
			t.Fatalf("reentrant finishDestroy during destroying ran DestroyWindow: attempts=%d", destroyAttempts)
		}

		// Second attempt succeeds and clears pendingDestroys + hwnd.
		allowDestroy = true
		p.flushPendingDestroys()
		if destroyAttempts != 2 || !w.destroyed || w.hwnd != 0 || len(p.pendingDestroys) != 0 {
			t.Fatalf("retry DestroyWindow failed to clean up: attempts=%d destroyed=%v hwnd=%#x pending=%d",
				destroyAttempts, w.destroyed, w.hwnd, len(p.pendingDestroys))
		}
	})

	t.Run("rejects-zero-and-off-thread-and-dead-and-handles-ncdestroy", func(t *testing.T) {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		destroyed := withStubDestroyWindow(t)

		p := &plat{windows: make(map[uintptr]*window)}
		wZero := &window{p: p, h: &win32LifecycleSpyHandler{}, hwnd: 0x4440, destroyPending: true}
		p.trackPendingDestroy(wZero)
		wZero.finishDestroy()
		if len(*destroyed) != 0 || wZero.destroyed {
			t.Fatalf("unset-thread finishDestroy ran: destroyed=%v count=%d", wZero.destroyed, len(*destroyed))
		}
		p.untrackPendingDestroy(wZero)

		otherThread := windows.GetCurrentThreadId() ^ 0x1234
		if otherThread == 0 {
			otherThread = 1
		}
		p.setThread(otherThread)
		w := &window{p: p, h: &win32LifecycleSpyHandler{}, hwnd: 0x4444, destroyPending: true}
		p.trackPendingDestroy(w)

		// Wrong thread must be rejected.
		w.finishDestroy()
		if len(*destroyed) != 0 || w.destroyed {
			t.Fatalf("off-thread finishDestroy ran: destroyed=%v count=%d", w.destroyed, len(*destroyed))
		}

		// Dead platform must be rejected even on the UI thread.
		p.setThread(windows.GetCurrentThreadId())
		p.mu.Lock()
		p.dead = true
		p.mu.Unlock()
		w.finishDestroy()
		if len(*destroyed) != 0 || w.destroyed {
			t.Fatalf("dead platform finishDestroy ran: destroyed=%v count=%d", w.destroyed, len(*destroyed))
		}

		// wmNCDestroy via wndProc identifies pending-destroy retired HWND and completes cleanup.
		p.mu.Lock()
		p.dead = false
		p.mu.Unlock()
		active.Store(p)
		defer active.CompareAndSwap(p, nil)
		// Force w.completeNCDestroy via pendingDestroyWindow + completeNCDestroy lookup.
		if found := p.pendingDestroyWindow(0x4444); found != w {
			t.Fatalf("pendingDestroyWindow = %v, want %v", found, w)
		}
		found := p.pendingDestroyWindow(0x4444)
		found.completeNCDestroy(0x4444)
		if !w.destroyed || w.hwnd != 0 || len(p.pendingDestroys) != 0 {
			t.Fatalf("completeNCDestroy failed: destroyed=%v hwnd=%#x pending=%d",
				w.destroyed, w.hwnd, len(p.pendingDestroys))
		}
	})
}

func TestWin32TrayShowMenuSkipsWMNullWhenClosingDuringTrack(t *testing.T) {
	var trackCalls, nullCalls int
	prevTrack := trackPopupMenuFn
	prevNull := postTrayNullFn
	trackPopupMenuFn = func(_, _ uintptr, _, _ int32, _ uintptr) uintptr {
		trackCalls++
		return 1
	}
	postTrayNullFn = func(uintptr) {
		nullCalls++
	}
	defer func() {
		trackPopupMenuFn = prevTrack
		postTrayNullFn = prevNull
	}()

	p := &plat{windows: make(map[uintptr]*window), helper: 0x123}
	spy := &win32TrayMenuSpy{}
	tr := &tray{
		p:    p,
		h:    spy,
		spec: platform.TraySpec{Menu: []platform.MenuItem{{ID: "item1", Title: "One"}}},
	}
	spy.onOpening = func() {}
	prevTrackInner := trackPopupMenuFn
	trackPopupMenuFn = func(m, f uintptr, x, y int32, hwnd uintptr) uintptr {
		res := prevTrackInner(m, f, x, y, hwnd)
		tr.closed = true
		return res
	}
	tr.showMenu(10, 20)
	if trackCalls != 1 || nullCalls != 0 || len(spy.selected) != 0 {
		t.Fatalf("closed during TrackPopupMenuEx still posted WM_NULL or dispatched menu: track=%d null=%d selected=%v",
			trackCalls, nullCalls, spy.selected)
	}
}

func TestWin32RealHiddenHWNDLifecycleDestroyAndRetryBudget(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	if err := findProcs(requiredProcs); err != nil {
		t.Fatalf("findProcs(requiredProcs): %v", err)
	}
	inst := call(procGetModuleHandleW, 0)
	if err := registerClasses(inst); err != nil {
		t.Fatalf("registerClasses: %v", err)
	}

	p := &plat{
		instance: inst,
		windows:  make(map[uintptr]*window),
		running:  true,
	}
	p.setThread(windows.GetCurrentThreadId())
	if !active.CompareAndSwap(nil, p) {
		t.Fatal("another win32 plat was unexpectedly active")
	}
	defer func() {
		p.setThread(0)
		active.CompareAndSwap(p, nil)
	}()

	createHiddenHWND := func(h *win32LifecycleSpyHandler) (*window, uintptr) {
		w := &window{p: p, h: h, hidden: true}
		p.creating = w
		hwnd, _, err := procCreateWindowExW.Call(0, uintptr(unsafe.Pointer(classWindow)), 0, wsPopup,
			0, 0, 16, 16, 0, 0, inst, 0)
		p.creating = nil
		if hwnd == 0 {
			t.Fatalf("CreateWindowExW: %v", err)
		}
		w.ready = true
		p.order = append(p.order, w)
		return w, hwnd
	}

	// 1. External DestroyWindow dispatches real WM_DESTROY + WM_NCDESTROY via wndProc.
	h1 := &win32LifecycleSpyHandler{}
	w1, hwnd1 := createHiddenHWND(h1)
	defer func() {
		if call(procIsWindow, hwnd1) != 0 {
			call(procDestroyWindow, hwnd1)
		}
	}()
	if call(procDestroyWindow, hwnd1) == 0 {
		t.Fatal("external DestroyWindow failed")
	}
	if h1.closedCount != 1 || !w1.closed || !w1.destroyed || w1.hwnd != 0 ||
		p.windows[hwnd1] != nil || call(procIsWindow, hwnd1) != 0 {
		t.Fatalf("external DestroyWindow state mismatch: closedCount=%d closed=%v destroyed=%v hwnd=%#x map=%v isWindow=%d",
			h1.closedCount, w1.closed, w1.destroyed, w1.hwnd, p.windows[hwnd1] != nil, call(procIsWindow, hwnd1))
	}

	// 2. Close() detaches maps while pendingDestroyWindow handles WM_NCDESTROY cleanly.
	h2 := &win32LifecycleSpyHandler{}
	w2, hwnd2 := createHiddenHWND(h2)
	defer func() {
		if call(procIsWindow, hwnd2) != 0 {
			call(procDestroyWindow, hwnd2)
		}
	}()
	rel2 := w2.HoldDestroy()
	if rel2 == nil {
		t.Fatal("HoldDestroy returned nil")
	}
	w2.Close()
	if h2.closedCount != 1 || !w2.closed || w2.destroyed || p.windows[hwnd2] != nil ||
		!slices.Contains(p.pendingDestroys, w2) || call(procIsWindow, hwnd2) == 0 {
		t.Fatalf("post-Close held state mismatch: closedCount=%d closed=%v destroyed=%v isWindow=%d pending=%d",
			h2.closedCount, w2.closed, w2.destroyed, call(procIsWindow, hwnd2), len(p.pendingDestroys))
	}
	rel2()
	p.flushPendingDestroys()
	if !w2.destroyed || w2.hwnd != 0 || len(p.pendingDestroys) != 0 ||
		call(procIsWindow, hwnd2) != 0 || h2.closedCount != 1 {
		t.Fatalf("real WM_NCDESTROY completion failed: destroyed=%v hwnd=%#x pending=%d isWindow=%d closedCount=%d",
			w2.destroyed, w2.hwnd, len(p.pendingDestroys), call(procIsWindow, hwnd2), h2.closedCount)
	}

	// 3. Transient DestroyWindow failures recover within bounded shutdown passes,
	// and persistent failures stop at maxDestroyWindowRetries without looping.
	h3 := &win32LifecycleSpyHandler{}
	w3, hwnd3 := createHiddenHWND(h3)
	defer func() {
		if call(procIsWindow, hwnd3) != 0 {
			call(procDestroyWindow, hwnd3)
		}
	}()
	h4 := &win32LifecycleSpyHandler{}
	w4, hwnd4 := createHiddenHWND(h4)
	defer func() {
		if call(procIsWindow, hwnd4) != 0 {
			call(procDestroyWindow, hwnd4)
		}
	}()

	var w3Attempts, w4Attempts int
	prevDestroy := destroyWindowFn
	destroyWindowFn = func(hwnd uintptr) bool {
		switch hwnd {
		case hwnd3:
			w3Attempts++
			if w3Attempts < 3 {
				return false
			}
			return prevDestroy(hwnd)
		case hwnd4:
			w4Attempts++
			return false
		default:
			return prevDestroy(hwnd)
		}
	}
	defer func() { destroyWindowFn = prevDestroy }()

	p.shutdown()
	if w3Attempts != 3 || !w3.destroyed || w3.hwnd != 0 || call(procIsWindow, hwnd3) != 0 {
		t.Fatalf("transient retry mismatch: attempts=%d destroyed=%v hwnd=%#x isWindow=%d",
			w3Attempts, w3.destroyed, w3.hwnd, call(procIsWindow, hwnd3))
	}
	if w4Attempts != maxDestroyWindowRetries || w4.destroyFailures != maxDestroyWindowRetries ||
		!w4.destroyed || w4.hwnd != 0 || len(p.pendingDestroys) != 0 {
		t.Fatalf("bounded abandon mismatch: attempts=%d failures=%d destroyed=%v hwnd=%#x pending=%d",
			w4Attempts, w4.destroyFailures, w4.destroyed, w4.hwnd, len(p.pendingDestroys))
	}
	if p.onUIThread() || active.Load() != nil {
		t.Fatalf("shutdown did not clear UI thread ownership/active plat: thread=%d active=%v",
			p.thread.Load(), active.Load() != nil)
	}

	// 4. Synchronous external DestroyWindow inside Closed() during Close() still
	// hits pendingDestroyWindow on WM_NCDESTROY because retire() registers early.
	p.setThread(windows.GetCurrentThreadId())
	if !active.CompareAndSwap(nil, p) {
		t.Fatal("failed to re-arm active plat for step 4")
	}
	h5 := &win32LifecycleSpyHandler{}
	var w5 *window
	var hwnd5 uintptr
	h5.onClosed = func() {
		if call(procDestroyWindow, hwnd5) == 0 {
			t.Error("synchronous DestroyWindow inside Closed failed")
		}
	}
	w5, hwnd5 = createHiddenHWND(h5)
	defer func() {
		if call(procIsWindow, hwnd5) != 0 {
			call(procDestroyWindow, hwnd5)
		}
	}()
	w5.Close()
	if h5.closedCount != 1 || !w5.closed || !w5.destroyed || w5.hwnd != 0 ||
		len(p.pendingDestroys) != 0 || p.windows[hwnd5] != nil || call(procIsWindow, hwnd5) != 0 {
		t.Fatalf("Close + sync DestroyWindow inside Closed mismatch: closedCount=%d closed=%v destroyed=%v hwnd=%#x pending=%d map=%v isWindow=%d",
			h5.closedCount, w5.closed, w5.destroyed, w5.hwnd, len(p.pendingDestroys), p.windows[hwnd5] != nil, call(procIsWindow, hwnd5))
	}
}

type fakeWebEventSource struct {
	vtable      uintptr
	vt          [56]uintptr
	pinner      runtime.Pinner
	addRefs     int
	releases    int
	closes      int
	added       []int
	removed     []int
	handlers    []comObject
	onAdd       func(method int, handler comObject) uint32
	onRemove    func(method int, token int64) uint32
	onClose     func()
	onNavigate  func() uint32
	onRelease   func()
	onGetCore   func() comObject
	trace       *[]string
	label       string
	nextToken   int64
	activeToken map[int64]comObject
}

var fakeWebCoreAddMethods = []int{
	webAddNavigationStarting,
	webAddFrameNavigationStarting,
	webAddNavigationCompleted,
	webAddContentLoading,
	webAddSourceChanged,
	webAddDocumentTitleChanged,
	webAddMessageReceived,
	webAddNewWindowRequested,
	webAddScriptDialog,
	webAddProcessFailed,
}

var fakeWebControllerAddMethods = []int{
	webAddMoveFocus,
	webAddGotFocus,
	webAddLostFocus,
	webAddAcceleratorKey,
}

func setFakeCOMSlot(vt *[56]uintptr, slot int, fn uintptr) {
	if vt[slot] != 0 {
		panic(fmt.Sprintf("duplicate fake COM vtable slot %d", slot))
	}
	vt[slot] = fn
}

func initFakeWebIUnknown(vt *[56]uintptr) {
	setFakeCOMSlot(vt, unknownQueryInterface, windows.NewCallback(func(_, _, out uintptr) uintptr {
		if out != 0 {
			*(*uintptr)(addrPointer(out)) = 0
		}
		return hrNoInterface
	}))
	setFakeCOMSlot(vt, unknownAddRef, windows.NewCallback(func(this uintptr) uintptr {
		f := (*fakeWebEventSource)(addrPointer(this))
		f.addRefs++
		return uintptr(f.addRefs)
	}))
	setFakeCOMSlot(vt, unknownRelease, windows.NewCallback(func(this uintptr) uintptr {
		f := (*fakeWebEventSource)(addrPointer(this))
		f.releases++
		if f.trace != nil {
			*f.trace = append(*f.trace, f.label+":release")
		}
		if f.onRelease != nil {
			f.onRelease()
		}
		return 0
	}))
}

func registerFakeWebEventPairs(vt *[56]uintptr, addMethods []int) {
	for _, m := range addMethods {
		addM := m
		setFakeCOMSlot(vt, addM, windows.NewCallback(func(this, handlerPtr, tokenOut uintptr) uintptr {
			f := (*fakeWebEventSource)(addrPointer(this))
			handler := comObject(handlerPtr)
			handler.call(unknownAddRef)
			token := f.nextToken
			f.nextToken++
			f.added = append(f.added, addM)
			f.handlers = append(f.handlers, handler)
			f.activeToken[token] = handler
			*(*int64)(addrPointer(tokenOut)) = token
			if f.onAdd != nil {
				if hr := f.onAdd(addM, handler); failed(hr) {
					delete(f.activeToken, token)
					handler.release()
					return uintptr(hr)
				}
			}
			return 0
		}))
		remM := addM + 1
		setFakeCOMSlot(vt, remM, windows.NewCallback(func(this, token uintptr) uintptr {
			f := (*fakeWebEventSource)(addrPointer(this))
			f.removed = append(f.removed, remM)
			if f.trace != nil {
				*f.trace = append(*f.trace, f.label+":remove")
			}
			if f.onRemove != nil {
				f.onRemove(remM, int64(token))
			}
			if h, ok := f.activeToken[int64(token)]; ok {
				delete(f.activeToken, int64(token))
				h.release()
			}
			return 0
		}))
	}
}

var sharedFakeWebCoreVtable = sync.OnceValue(func() [56]uintptr {
	var vt [56]uintptr
	initFakeWebIUnknown(&vt)
	setFakeCOMSlot(&vt, webNavigate, windows.NewCallback(func(this, _ uintptr) uintptr {
		f := (*fakeWebEventSource)(addrPointer(this))
		if f.onNavigate != nil {
			return uintptr(f.onNavigate())
		}
		return 0
	}))
	registerFakeWebEventPairs(&vt, fakeWebCoreAddMethods)
	return vt
})

var sharedFakeWebControllerVtable = sync.OnceValue(func() [56]uintptr {
	var vt [56]uintptr
	initFakeWebIUnknown(&vt)
	setFakeCOMSlot(&vt, webCloseController, windows.NewCallback(func(this uintptr) uintptr {
		f := (*fakeWebEventSource)(addrPointer(this))
		f.closes++
		if f.trace != nil {
			*f.trace = append(*f.trace, f.label+":close")
		}
		if f.onClose != nil {
			f.onClose()
		}
		return 0
	}))
	setFakeCOMSlot(&vt, webGetCore, windows.NewCallback(func(this, out uintptr) uintptr {
		f := (*fakeWebEventSource)(addrPointer(this))
		if f.onGetCore != nil {
			*(*comObject)(addrPointer(out)) = f.onGetCore()
			return 0
		}
		*(*comObject)(addrPointer(out)) = 0
		return 0x80004002
	}))
	registerFakeWebEventPairs(&vt, fakeWebControllerAddMethods)
	return vt
})

func newFakeWebEventSource(vt [56]uintptr, label string, trace *[]string) *fakeWebEventSource {
	s := &fakeWebEventSource{
		vt:          vt,
		label:       label,
		trace:       trace,
		nextToken:   1,
		activeToken: make(map[int64]comObject),
	}
	s.pinner.Pin(&s.vt[0])
	s.pinner.Pin(s)
	s.vtable = uintptr(unsafe.Pointer(&s.vt[0]))
	return s
}

func newFakeWebCoreSource(label string, trace *[]string) *fakeWebEventSource {
	return newFakeWebEventSource(sharedFakeWebCoreVtable(), label, trace)
}

func newFakeWebControllerSource(label string, trace *[]string) *fakeWebEventSource {
	return newFakeWebEventSource(sharedFakeWebControllerVtable(), label, trace)
}

func (s *fakeWebEventSource) obj() comObject { return comObject(uintptr(unsafe.Pointer(s))) }
func (s *fakeWebEventSource) close()         { s.pinner.Unpin() }

type fakeWebArgs struct {
	vtable   uintptr
	vt       [12]uintptr
	pinner   runtime.Pinner
	u32      [12]uint32
	u64      [12]uint64
	isU64    [12]bool
	isPtr    [12]bool
	isAction [12]bool
	calls    []int
	onCall   func(method int)
	handles  int
}

var sharedFakeWebArgsVtable = sync.OnceValue(func() [12]uintptr {
	var vt [12]uintptr
	for i := range vt {
		method := i
		vt[method] = windows.NewCallback(func(this, out uintptr) uintptr {
			f := (*fakeWebArgs)(addrPointer(this))
			f.calls = append(f.calls, method)
			if f.onCall != nil {
				f.onCall(method)
			}
			if f.isAction[method] {
				f.handles++
				return 0
			}
			if out == 0 {
				return 0
			}
			switch {
			case f.isU64[method]:
				*(*uint64)(addrPointer(out)) = f.u64[method]
			case f.isPtr[method]:
				*(*uintptr)(addrPointer(out)) = 0
			default:
				*(*uint32)(addrPointer(out)) = f.u32[method]
			}
			return 0
		})
	}
	return vt
})

func newFakeWebArgs() *fakeWebArgs {
	a := &fakeWebArgs{vt: sharedFakeWebArgsVtable()}
	a.pinner.Pin(&a.vt[0])
	a.pinner.Pin(a)
	a.vtable = uintptr(unsafe.Pointer(&a.vt[0]))
	return a
}

func (a *fakeWebArgs) obj() comObject { return comObject(uintptr(unsafe.Pointer(a))) }
func (a *fakeWebArgs) close()         { a.pinner.Unpin() }

func TestWin32WebViewDeferredTerminationNoSpin(t *testing.T) {
	p := &plat{windows: make(map[uintptr]*window)}
	h := &win32LifecycleSpyHandler{}
	w := &window{p: p, h: h, webHosts: make(map[string]*webHost)}
	host := &webHost{
		w:       w,
		spec:    platform.HostSpec{Kind: platform.HostWebView, ID: "wv"},
		session: webSession{phase: webPhaseReady, epoch: 1},
	}
	w.webHosts["wv"] = host

	host.markTerminated(false)
	termID := host.session.pendingTerm
	recEpoch, ok := host.session.beginRecovery()
	if !ok {
		t.Fatal("beginRecovery failed")
	}
	// Running the queued termination work during Recovering must set termDeferred
	// and return WITHOUT re-enqueueing itself (preventing 100% CPU spin).
	drainWin32Posted(p)
	if !host.session.termDeferred || len(p.queue) != 0 || len(h.hostEvents) != 0 {
		t.Fatalf("Recovering termination work spun or emitted early: session=%+v queue=%d events=%+v",
			host.session, len(p.queue), h.hostEvents)
	}
	// Rollback reposts the pending termination work exactly once.
	repostID, ok := host.session.rollbackRecovery(recEpoch)
	if !ok || repostID != termID || host.session.termDeferred {
		t.Fatalf("rollbackRecovery = (%d,%v) session=%+v", repostID, ok, host.session)
	}
	host.postTerminationWork(repostID)
	if len(p.queue) != 1 {
		t.Fatalf("expected single reposted termination task, got %d", len(p.queue))
	}
	drainWin32Posted(p)
	if len(h.hostEvents) != 1 || h.hostEvents[0].ev.Kind != platform.WebViewEventTerminated ||
		host.session.pendingTerm != 0 {
		t.Fatalf("unexpected events after rollback repost: events=%+v session=%+v", h.hostEvents, host.session)
	}
}

func TestWin32WebViewBindAndTwoPhaseUnbind(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	var trace []string
	core := newFakeWebCoreSource("core", &trace)
	defer core.close()
	ctrl := newFakeWebControllerSource("ctrl", &trace)
	defer ctrl.close()

	p := &plat{windows: make(map[uintptr]*window)}
	h := &win32LifecycleSpyHandler{}
	w := &window{p: p, h: h, webHosts: make(map[string]*webHost)}
	host := &webHost{
		w:            w,
		spec:         platform.HostSpec{Kind: platform.HostWebView, ID: "wv"},
		core:         core.obj(),
		controller:   ctrl.obj(),
		fullSnapshot: true,
		session:      webSession{phase: webPhaseStarting, epoch: 0},
	}
	w.webHosts["wv"] = host

	if err := host.installWebEvents(0); err != nil {
		t.Fatalf("installWebEvents: %v", err)
	}
	if err := host.installWebInputEvents(0); err != nil {
		t.Fatalf("installWebInputEvents: %v", err)
	}
	if host.events == nil || len(host.events.subs) != 14 {
		t.Fatalf("expected 14 registered event subs, got %+v", host.events)
	}
	wantAdds := append(slices.Clone(core.added), ctrl.added...)
	for i, sub := range host.events.subs {
		if sub.removeMethod != wantAdds[i]+1 {
			t.Fatalf("sub[%d] removeMethod=%d, want %d", i, sub.removeMethod, wantAdds[i]+1)
		}
	}

	// Keep independent observing references so sibling remove_* callbacks can
	// safely inspect slots and invoke disconnected handlers without native UAF.
	observed := append(slices.Clone(core.handlers), ctrl.handlers...)
	for _, handler := range observed {
		handler.call(unknownAddRef)
	}
	defer func() {
		for _, handler := range observed {
			handler.release()
		}
	}()

	// During two-phase unbind, every sibling handler slot must already be cleared
	// before any remove_* runs, and invoking them must have zero effect.
	var invokedDuringRemove bool
	checkSilenced := func() {
		for _, handler := range observed {
			slot := (*comHandler)(addrPointer(uintptr(handler))).slot
			if comHandlerPool.get(slot) != nil {
				invokedDuringRemove = true
			}
			handler.call(3, 0, 0)
		}
	}
	core.onRemove = func(int, int64) uint32 {
		checkSilenced()
		return 0
	}
	ctrl.onRemove = func(int, int64) uint32 {
		checkSilenced()
		return 0
	}
	// Non-Ready refreshSnapshot must return early without allocating snapshot.
	host.session.phase = webPhaseTerminated
	host.refreshSnapshot(platform.HostSpec{Mode: platform.HostSnapshot, Rect: platform.Rect{W: 100, H: 100}, Clip: platform.Rect{W: 100, H: 100}, Occlude: platform.Rect{W: 10, H: 10}})
	if host.snapshot != nil || len(p.queue) != 0 {
		t.Fatalf("refreshSnapshot ran outside Ready: snap=%+v queue=%d", host.snapshot, len(p.queue))
	}

	trace = nil
	host.disposeNativeResources()
	if invokedDuringRemove || host.fullSnapshot || host.events != nil || host.core != 0 || host.controller != 0 {
		t.Fatalf("disposeNativeResources invariant failed: invoked=%v fullSnap=%v events=%v core=%#x ctrl=%#x",
			invokedDuringRemove, host.fullSnapshot, host.events, host.core, host.controller)
	}
	if len(core.removed) != 10 || len(ctrl.removed) != 4 {
		t.Fatalf("removed counts mismatch: core=%d ctrl=%d", len(core.removed), len(ctrl.removed))
	}
	// Verify remove_* precedes Close, Close precedes core.release, core.release precedes ctrl.release.
	closeIdx := slices.Index(trace, "ctrl:close")
	coreRelIdx := slices.Index(trace, "core:release")
	ctrlRelIdx := slices.Index(trace, "ctrl:release")
	if closeIdx < 14 || coreRelIdx <= closeIdx || ctrlRelIdx <= coreRelIdx {
		t.Fatalf("invalid teardown order: close=%d coreRel=%d ctrlRel=%d trace=%v",
			closeIdx, coreRelIdx, ctrlRelIdx, trace)
	}

	// Reentrant teardown during bindWebEvents must disconnect/remove/release the new
	// subscription and return errWebHostClosed.
	reCore := newFakeWebCoreSource("reCore", nil)
	defer reCore.close()
	reHost := &webHost{
		w:       w,
		spec:    platform.HostSpec{Kind: platform.HostWebView, ID: "re"},
		core:    reCore.obj(),
		session: webSession{phase: webPhaseStarting, epoch: 1},
	}
	w.webHosts["re"] = reHost
	reCore.onAdd = func(int, comObject) uint32 {
		reHost.dispose()
		return 0
	}
	err := reHost.bindWebEvents(1, reCore.obj(), []webEventBinding{{
		addMethod:    webAddNavigationStarting,
		removeMethod: webAddNavigationStarting + 1,
		iid:          iidWebNavigationStarting,
		name:         "NavigationStarting",
		policy:       webEventNavigation,
		handle:       func(*webEventGroup, comObject) {},
	}})
	if !errors.Is(err, errWebHostClosed) || len(reCore.removed) != 1 {
		t.Fatalf("reentrant bindWebEvents = %v removed=%v, want errWebHostClosed and 1 removal", err, reCore.removed)
	}
}

func TestWin32WebViewRecoveryCommitOrderAndRollbackGuard(t *testing.T) {
	core := newFakeWebCoreSource("rec", nil)
	defer core.close()

	p := &plat{windows: make(map[uintptr]*window)}
	h := &win32LifecycleSpyHandler{}
	w := &window{p: p, h: h, webHosts: make(map[string]*webHost)}
	host := &webHost{
		w:          w,
		spec:       platform.HostSpec{Kind: platform.HostWebView, ID: "wv"},
		core:       core.obj(),
		session:    webSession{phase: webPhaseTerminated, epoch: 2, pendingTerm: 2},
		navigation: webNavigation{source: "https://example.com/old"},
		captures:   make(map[*webCapture]struct{}),
	}
	w.webHosts["wv"] = host
	defer func() { host.core = 0 }()

	// 1. Staged recoverEvents are posted with immutable recoverEpoch BEFORE
	// synchronous settleDetachedRequests callbacks run.
	var queueLenInCallback int
	host.captures[&webCapture{done: func(platform.HostImage) {
		queueLenInCallback = len(p.queue)
	}}] = struct{}{}
	core.onNavigate = func() uint32 {
		host.postEvent(platform.WebViewEvent{Kind: platform.WebViewEventLoadStart, URL: "https://example.com/new"})
		return 0
	}
	if err := host.navigate("https://example.com/new"); err != nil {
		t.Fatalf("recovery navigate failed: %v", err)
	}
	if queueLenInCallback != 1 || len(host.recoverEvents) != 0 || !host.session.isReady() {
		t.Fatalf("staged events not flushed before settle: queueInCB=%d staged=%d session=%+v",
			queueLenInCallback, len(host.recoverEvents), host.session)
	}
	drainWin32Posted(p)
	if len(h.hostEvents) != 1 || h.hostEvents[0].ev.Kind != platform.WebViewEventLoadStart ||
		h.hostEvents[0].ev.URL != "https://example.com/new" {
		t.Fatalf("staged LoadStart lost: %+v", h.hostEvents)
	}

	// 2. When rollbackRecovery returns false because a new generation already started,
	// failed navigate must NOT overwrite the new generation's navigation state.
	host.session = webSession{phase: webPhaseTerminated, epoch: 10, pendingTerm: 10}
	host.navigation = webNavigation{source: "https://example.com/stale"}
	core.onNavigate = func() uint32 {
		host.session = webSession{phase: webPhaseStarting, epoch: 20}
		host.navigation = webNavigation{source: "https://example.com/next-gen"}
		return 0x80004005
	}
	if err := host.navigate("https://example.com/fail"); err == nil {
		t.Fatal("expected navigate failure")
	}
	if !host.session.isStarting() || host.navigation.source != "https://example.com/next-gen" {
		t.Fatalf("rollbackRecovery(false) overwrote newer generation: session=%+v nav=%+v",
			host.session, host.navigation)
	}

	// 3. End-to-end host.navigate() failure hits rollbackRecovery repostID != 0
	// and reposts the deferred termination work exactly once.
	h.hostEvents = nil
	p.queue = nil
	host.session = webSession{phase: webPhaseReady, epoch: 30}
	host.navigation = webNavigation{source: "https://example.com/live"}
	host.markTerminated(false)
	core.onNavigate = func() uint32 {
		// Run queued termination work while Recovering to arm termDeferred without spinning.
		drainWin32Posted(p)
		if !host.session.termDeferred || len(p.queue) != 0 {
			t.Errorf("expected termDeferred armed with empty queue, session=%+v queue=%d", host.session, len(p.queue))
		}
		return 0x80004005
	}
	if err := host.navigate("https://example.com/retry"); err == nil {
		t.Fatal("expected deferred navigate failure")
	}
	if len(p.queue) != 1 || host.session.termDeferred {
		t.Fatalf("rollbackRecovery did not repost once: queue=%d session=%+v", len(p.queue), host.session)
	}
	drainWin32Posted(p)
	if len(h.hostEvents) != 1 || h.hostEvents[0].ev.Kind != platform.WebViewEventTerminated || host.session.pendingTerm != 0 {
		t.Fatalf("reposted termination unexpected: events=%+v session=%+v", h.hostEvents, host.session)
	}

	// 4. Terminated(pendingTerm==0) -> BrowserLost schedules cleanup-only post without double Terminated.
	h.hostEvents = nil
	host.core = core.obj()
	host.markTerminated(true)
	drainWin32Posted(p)
	if len(h.hostEvents) != 0 || host.core != 0 || !host.session.isBrowserLost() {
		t.Fatalf("BrowserLost cleanup-only post failed: events=%+v core=%#x session=%+v",
			h.hostEvents, host.core, host.session)
	}

	// 5. Stale postTerminationWork(termID) must not dispose a newer BrowserLost generation.
	newCore := newFakeWebCoreSource("newCore", nil)
	defer newCore.close()
	host.core = core.obj()
	host.session = webSession{phase: webPhaseReady, epoch: 50}
	host.captures = map[*webCapture]struct{}{{done: func(platform.HostImage) {
		host.session = webSession{phase: webPhaseBrowserLost, epoch: 60, pendingTerm: 60}
		host.core = newCore.obj()
	}}: {}}
	host.markTerminated(false)
	drainWin32Posted(p)
	if host.core != newCore.obj() || len(h.hostEvents) != 0 {
		t.Fatalf("stale postTerminationWork touched newer generation: core=%#x events=%+v", host.core, h.hostEvents)
	}
	host.core = 0
}

func TestWin32WebViewEventReentrancyGuards(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	core := newFakeWebCoreSource("rgCore", nil)
	defer core.close()
	ctrl := newFakeWebControllerSource("rgCtrl", nil)
	defer ctrl.close()

	newHost := func() (*plat, *webHost, *webEventGroup, *win32LifecycleSpyHandler) {
		p := &plat{windows: make(map[uintptr]*window)}
		spy := &win32LifecycleSpyHandler{}
		w := &window{p: p, h: spy, webHosts: make(map[string]*webHost)}
		group := &webEventGroup{}
		host := &webHost{
			w:          w,
			spec:       platform.HostSpec{Kind: platform.HostWebView, ID: "wv"},
			core:       core.obj(),
			controller: ctrl.obj(),
			events:     group,
			placement:  webPlacement{visible: true, interactive: true},
			session:    webSession{phase: webPhaseReady, epoch: 1},
		}
		w.webHosts["wv"] = host
		return p, host, group, spy
	}

	// processFailed drops when old group retires and is replaced during webProcessFailedKind,
	// keeping the active replacement generation in Ready.
	t.Run("processFailed", func(t *testing.T) {
		p, host, group, spy := newHost()
		args := newFakeWebArgs()
		defer args.close()
		args.u32[webProcessFailedKind] = 1
		args.onCall = func(m int) {
			if m == webProcessFailedKind {
				group.retired = true
				host.events = &webEventGroup{}
			}
		}
		host.processFailed(group, 0, args.obj())
		if !host.session.isReady() || len(p.queue) != 0 || len(spy.hostEvents) != 0 {
			t.Fatalf("processFailed bypassed reentrancy guard: session=%+v queue=%d events=%+v",
				host.session, len(p.queue), spy.hostEvents)
		}
	})

	// navigationStarting cancels and skips map writes when terminated during webGetNavigationRedirected.
	t.Run("navigationStarting", func(t *testing.T) {
		_, host, group, _ := newHost()
		args := newFakeWebArgs()
		defer args.close()
		args.isPtr[webGetNavigationURI] = true
		args.isU64[webGetStartingNavigationID] = true
		args.isAction[webCancelNavigation] = true
		args.onCall = func(m int) {
			if m == webGetNavigationRedirected {
				host.markTerminated(false)
			}
		}
		host.navigationStarting(group, args.obj(), true)
		if len(host.navigations) != 0 || slices.Contains(args.calls, webGetStartingNavigationID) {
			t.Fatalf("navigationStarting bypassed guard: navs=%v calls=%v", host.navigations, args.calls)
		}
	})

	// contentLoading skips settle when retired during webGetContentNavigationID.
	t.Run("contentLoading", func(t *testing.T) {
		_, host, group, _ := newHost()
		host.navigation = webNavigation{id: 9, pending: "https://example.com/keep"}
		args := newFakeWebArgs()
		defer args.close()
		args.isU64[webGetContentNavigationID] = true
		args.u64[webGetContentNavigationID] = 9
		args.onCall = func(m int) {
			if m == webGetContentNavigationID {
				host.dispose()
			}
		}
		host.contentLoading(group, args.obj())
		if host.navigation.pending != "https://example.com/keep" {
			t.Fatalf("contentLoading bypassed guard: nav=%+v", host.navigation)
		}
	})

	// navigationCompleted skips delete/postEvent when retired during webGetCompletedNavigationID.
	t.Run("navigationCompleted", func(t *testing.T) {
		_, host, group, _ := newHost()
		host.navigations = map[uint64]webNavigationRequest{7: {address: "https://example.com/a"}}
		args := newFakeWebArgs()
		defer args.close()
		args.isU64[webGetCompletedNavigationID] = true
		args.u64[webGetCompletedNavigationID] = 7
		args.onCall = func(m int) {
			if m == webGetCompletedNavigationID {
				host.markTerminated(false)
			}
		}
		host.navigationCompleted(group, args.obj())
		if _, kept := host.navigations[7]; !kept {
			t.Fatalf("navigationCompleted bypassed guard: navs=%v", host.navigations)
		}
	})

	// moveFocusRequested skips webHandleMoveFocus when retired during webGetMoveFocusReason.
	t.Run("moveFocusRequested", func(t *testing.T) {
		p, host, group, _ := newHost()
		args := newFakeWebArgs()
		defer args.close()
		args.u32[webGetMoveFocusReason] = 1
		args.isAction[webHandleMoveFocus] = true
		args.onCall = func(m int) {
			if m == webGetMoveFocusReason {
				host.dispose()
			}
		}
		host.moveFocusRequested(group, args.obj())
		if args.handles != 0 || len(p.queue) != 0 {
			t.Fatalf("moveFocusRequested bypassed guard: handles=%d queue=%d", args.handles, len(p.queue))
		}
	})

	// webAccelerator returns before consuming vkTab UP when terminated during webGetKeyLParam
	// while placement.interactive remains true.
	t.Run("webAccelerator", func(t *testing.T) {
		_, host, group, _ := newHost()
		args := newFakeWebArgs()
		defer args.close()
		args.u32[webGetKeyKind] = 1 // KEY_UP
		args.u32[webGetVirtualKey] = vkTab
		args.u32[webGetKeyLParam] = 0
		args.isAction[webHandleKey] = true

		// Positive control: active group consumes pending webTabUp and calls webHandleKey.
		host.w.webTabUp = true
		host.webAccelerator(group, args.obj())
		if args.handles != 1 || host.w.webTabUp {
			t.Fatalf("webAccelerator positive control failed: handles=%d webTabUp=%v", args.handles, host.w.webTabUp)
		}

		// Reentrant termination during webGetKeyLParam keeps placement.interactive=true
		// yet must block consumeWebTab and webHandleKey via isGroupDelivering.
		host.w.webTabUp = true
		args.handles = 0
		args.onCall = func(m int) {
			if m == webGetKeyLParam {
				host.markTerminated(false)
			}
		}
		host.webAccelerator(group, args.obj())
		if !host.placement.interactive || args.handles != 0 || !host.w.webTabUp {
			t.Fatalf("webAccelerator bypassed guard: interactive=%v handles=%d webTabUp=%v",
				host.placement.interactive, args.handles, host.w.webTabUp)
		}
	})
}

// cancelOnWorkerContext remains live for RunOperation admission and
// linkParentContext (first 2 Err() calls) and cancels deterministically on the
// next Err() call inside the worker goroutine.
type cancelOnWorkerContext struct {
	context.Context
	done  chan struct{}
	calls atomic.Int32
	once  sync.Once
}

func newCancelOnWorkerContext() *cancelOnWorkerContext {
	return &cancelOnWorkerContext{
		Context: context.Background(),
		done:    make(chan struct{}),
	}
}

func (c *cancelOnWorkerContext) Done() <-chan struct{} { return c.done }

func (c *cancelOnWorkerContext) Err() error {
	if c.calls.Add(1) > 2 {
		c.once.Do(func() { close(c.done) })
		return context.Canceled
	}
	return nil
}

func waitWin32QueueLen(t *testing.T, p *plat, want int) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		p.mu.Lock()
		n := len(p.queue)
		p.mu.Unlock()
		if n >= want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for win32 queue length %d (got %d)", want, n)
		}
		time.Sleep(time.Millisecond)
	}
}

func TestWin32OutboundBarrierLifecycle(t *testing.T) {
	t.Run("quit-normal-and-short-circuit", func(t *testing.T) {
		var wakeCalls atomic.Int32
		prevWake := postWakeMessage
		postWakeMessage = func(uintptr, uintptr, uintptr, uintptr) bool {
			wakeCalls.Add(1)
			return true
		}
		defer func() { postWakeMessage = prevWake }()

		p := &plat{windows: make(map[uintptr]*window), helper: 0x100}
		p.Quit()
		if !p.quit.Load() || !p.outbound.IsQuitting() || p.outbound.IsShuttingDown() || wakeCalls.Load() != 1 {
			t.Fatalf("normal Quit state = (quit=%v quitting=%v shutting=%v wakes=%d)",
				p.quit.Load(), p.outbound.IsQuitting(), p.outbound.IsShuttingDown(), wakeCalls.Load())
		}

		// Calling Quit after BeginShutdown must short-circuit without setting quit or waking.
		pShut := &plat{windows: make(map[uintptr]*window), helper: 0x150}
		pShut.outbound.BeginShutdown()
		pShut.Quit()
		if pShut.quit.Load() || wakeCalls.Load() != 1 {
			t.Fatalf("Quit during ShuttingDown mutated quit or woke helper: quit=%v wakes=%d",
				pShut.quit.Load(), wakeCalls.Load())
		}

		// Calling Quit on a dead platform must short-circuit without BeginQuit, quit, or wake.
		pDead := &plat{windows: make(map[uintptr]*window), helper: 0x200, dead: true}
		pDead.Quit()
		if pDead.quit.Load() || pDead.outbound.IsQuitting() || wakeCalls.Load() != 1 {
			t.Fatalf("Quit while dead mutated state or woke helper: quit=%v quitting=%v wakes=%d",
				pDead.quit.Load(), pDead.outbound.IsQuitting(), wakeCalls.Load())
		}
	})

	t.Run("closed-callback-blocks-all-four-entries", func(t *testing.T) {
		_ = withStubDestroyWindow(t)
		prevReveal := revealInExplorerFn
		prevRecycle := recyclePathFn
		var sideEffects atomic.Int32
		revealInExplorerFn = func(context.Context, string) error {
			sideEffects.Add(1)
			return nil
		}
		recyclePathFn = func(context.Context, uintptr, string) error {
			sideEffects.Add(1)
			return nil
		}
		defer func() {
			revealInExplorerFn = prevReveal
			recyclePathFn = prevRecycle
		}()

		tmpFile := filepath.Join(t.TempDir(), "closed-target.txt")
		if err := os.WriteFile(tmpFile, []byte("ok"), 0o600); err != nil {
			t.Fatal(err)
		}

		var nestedDoneCalls atomic.Int32
		p := &plat{
			windows: make(map[uintptr]*window),
			running: true,
			shellExecHook: func(uintptr, string) error {
				sideEffects.Add(1)
				return nil
			},
		}
		h := &win32LifecycleSpyHandler{}
		h.onClosed = func() {
			done := func(error) { nestedDoneCalls.Add(1) }
			p.OpenURL(context.Background(), "https://example.com/in-closed", nil, done)
			p.OpenFile(context.Background(), tmpFile, nil, done)
			p.RevealFile(context.Background(), tmpFile, nil, done)
			p.TrashFile(context.Background(), tmpFile, nil, done)
			p.OpenURL(context.Background(), "https://example.com/in-closed-ff", nil, nil)
			p.Quit()
		}
		w := &window{p: p, h: h, hwnd: 0x301}
		p.windows[w.hwnd] = w
		p.order = []*window{w}

		p.shutdown()
		// Post-shutdown Dead phase must also silently ignore all four entries.
		done := func(error) { nestedDoneCalls.Add(1) }
		p.OpenURL(context.Background(), "https://example.com/dead", nil, done)
		p.OpenFile(context.Background(), tmpFile, nil, done)
		p.RevealFile(context.Background(), tmpFile, nil, done)
		p.TrashFile(context.Background(), tmpFile, nil, done)
		drainWin32Posted(p)

		if h.closedCount != 1 || sideEffects.Load() != 0 || nestedDoneCalls.Load() != 0 ||
			p.outbound.PendingCount() != 0 || !p.outbound.IsShuttingDown() || !p.isDead() {
			t.Fatalf("Closed/Dead barrier mismatch: closed=%d sideEffects=%d done=%d pending=%d shutting=%v dead=%v",
				h.closedCount, sideEffects.Load(), nestedDoneCalls.Load(),
				p.outbound.PendingCount(), p.outbound.IsShuttingDown(), p.isDead())
		}
	})

	t.Run("drain-preserves-settled-cancels-pending-and-reentrant-safe", func(t *testing.T) {
		tmpFile := filepath.Join(t.TempDir(), "drain-target.txt")
		if err := os.WriteFile(tmpFile, []byte("ok"), 0o600); err != nil {
			t.Fatal(err)
		}

		sentinelErr := errors.New("win32-openurl-sentinel")
		revealEntered := make(chan struct{})
		openFileEntered := make(chan struct{})
		unblockWorkers := make(chan struct{})
		var workersWG sync.WaitGroup
		workersWG.Add(2)

		prevReveal := revealInExplorerFn
		prevRecycle := recyclePathFn
		revealInExplorerFn = func(context.Context, string) error {
			defer workersWG.Done()
			close(revealEntered)
			<-unblockWorkers
			return errors.New("late-reveal-error")
		}
		recyclePathFn = func(context.Context, uintptr, string) error {
			return nil
		}
		defer func() {
			revealInExplorerFn = prevReveal
			recyclePathFn = prevRecycle
		}()

		p := &plat{windows: make(map[uintptr]*window)}
		p.shellExecHook = func(_ uintptr, target string) error {
			if target == "https://example.com/settled" {
				return sentinelErr
			}
			defer workersWG.Done()
			close(openFileEntered)
			<-unblockWorkers
			return nil
		}

		var mu sync.Mutex
		var order []int
		var results [4]error
		var counts [4]int
		var reentrantCalls atomic.Int32
		record := func(idx int, err error) {
			mu.Lock()
			order = append(order, idx)
			results[idx] = err
			counts[idx]++
			mu.Unlock()
		}

		p.OpenURL(context.Background(), "https://example.com/settled", nil, func(err error) {
			record(0, err)
			// Reentrant outbound calls and Quit inside DrainOnShutdown must not loop or enqueue.
			p.OpenURL(context.Background(), "https://example.com/reentrant", nil, func(error) {
				reentrantCalls.Add(1)
			})
			p.TrashFile(context.Background(), tmpFile, nil, func(error) {
				reentrantCalls.Add(1)
			})
			p.Quit()
		})
		p.RevealFile(context.Background(), tmpFile, nil, func(err error) { record(1, err) })
		p.TrashFile(context.Background(), tmpFile, nil, func(err error) { record(2, err) })
		p.OpenFile(context.Background(), tmpFile, nil, func(err error) { record(3, err) })

		// Wait until ops #0 and #2 have settled into p.queue and ops #1/#3 are blocked in workers.
		waitWin32QueueLen(t, p, 2)
		<-revealEntered
		<-openFileEntered

		// shutdown() must not block on the two hung worker goroutines.
		p.shutdown()
		close(unblockWorkers)
		workersWG.Wait()
		drainWin32Posted(p)

		wantOrder := []int{0, 1, 2, 3}
		if !slices.Equal(order, wantOrder) {
			t.Fatalf("DrainOnShutdown order = %v, want %v", order, wantOrder)
		}
		if counts != [4]int{1, 1, 1, 1} {
			t.Fatalf("callback counts = %v, want [1 1 1 1]", counts)
		}
		if !errors.Is(results[0], sentinelErr) || !errors.Is(results[1], platform.ErrCanceled) ||
			results[2] != nil || !errors.Is(results[3], platform.ErrCanceled) {
			t.Fatalf("results = [%v, %v, %v, %v]", results[0], results[1], results[2], results[3])
		}
		if reentrantCalls.Load() != 0 || p.outbound.PendingCount() != 0 || !p.isDead() {
			t.Fatalf("post-drain state: reentrant=%d pending=%d dead=%v",
				reentrantCalls.Load(), p.outbound.PendingCount(), p.isDead())
		}
	})

	t.Run("minimal-teardown-on-fatal-aborts-with-zero-callbacks", func(t *testing.T) {
		entered := make(chan struct{})
		unblock := make(chan struct{})
		var workerDone sync.WaitGroup
		workerDone.Add(1)

		p := &plat{windows: make(map[uintptr]*window)}
		p.shellExecHook = func(_ uintptr, target string) error {
			if target == "https://example.com/fast" {
				return nil
			}
			defer workerDone.Done()
			close(entered)
			<-unblock
			return nil
		}

		var callbacks atomic.Int32
		p.OpenURL(context.Background(), "https://example.com/fast", nil, func(error) { callbacks.Add(1) })
		p.OpenURL(context.Background(), "https://example.com/slow", nil, func(error) { callbacks.Add(1) })
		waitWin32QueueLen(t, p, 1)
		<-entered

		p.minimalTeardownOnFatal()
		close(unblock)
		workerDone.Wait()
		drainWin32Posted(p)

		// Post-abort calls and Quit must remain silent no-ops.
		p.OpenURL(context.Background(), "https://example.com/after-abort", nil, func(error) { callbacks.Add(1) })
		p.Quit()

		if callbacks.Load() != 0 || p.outbound.PendingCount() != 0 || !p.outbound.IsShuttingDown() || !p.isDead() {
			t.Fatalf("minimalTeardownOnFatal leaked: callbacks=%d pending=%d shutting=%v dead=%v",
				callbacks.Load(), p.outbound.PendingCount(), p.outbound.IsShuttingDown(), p.isDead())
		}
	})

	t.Run("fire-and-forget-open-vs-quitting", func(t *testing.T) {
		tmpFile := filepath.Join(t.TempDir(), "ff-target.txt")
		if err := os.WriteFile(tmpFile, []byte("ok"), 0o600); err != nil {
			t.Fatal(err)
		}

		var openWG sync.WaitGroup
		openWG.Add(4)
		var openRan, quitRan atomic.Int32
		var quitting atomic.Bool

		prevReveal := revealInExplorerFn
		prevRecycle := recyclePathFn
		revealInExplorerFn = func(context.Context, string) error {
			if quitting.Load() {
				quitRan.Add(1)
				return nil
			}
			openRan.Add(1)
			openWG.Done()
			return nil
		}
		recyclePathFn = func(context.Context, uintptr, string) error {
			if quitting.Load() {
				quitRan.Add(1)
				return nil
			}
			openRan.Add(1)
			openWG.Done()
			return nil
		}
		defer func() {
			revealInExplorerFn = prevReveal
			recyclePathFn = prevRecycle
		}()

		p := &plat{windows: make(map[uintptr]*window)}
		p.shellExecHook = func(uintptr, string) error {
			if quitting.Load() {
				quitRan.Add(1)
				return nil
			}
			openRan.Add(1)
			openWG.Done()
			return nil
		}

		p.OpenURL(context.Background(), "https://example.com/ff", nil, nil)
		p.OpenFile(context.Background(), tmpFile, nil, nil)
		p.RevealFile(context.Background(), tmpFile, nil, nil)
		p.TrashFile(context.Background(), tmpFile, nil, nil)
		openWG.Wait()
		if openRan.Load() != 4 || p.outbound.PendingCount() != 0 {
			t.Fatalf("Open fire-and-forget = (ran=%d pending=%d), want (4, 0)", openRan.Load(), p.outbound.PendingCount())
		}

		quitting.Store(true)
		p.Quit()
		p.OpenURL(context.Background(), "https://example.com/ff-q", nil, nil)
		p.OpenFile(context.Background(), tmpFile, nil, nil)
		p.RevealFile(context.Background(), tmpFile, nil, nil)
		p.TrashFile(context.Background(), tmpFile, nil, nil)
		if quitRan.Load() != 0 || p.outbound.PendingCount() != 0 {
			t.Fatalf("Quitting fire-and-forget = (ran=%d pending=%d), want (0, 0)", quitRan.Load(), p.outbound.PendingCount())
		}
	})

	t.Run("pre-run-queued-and-pre-run-quit", func(t *testing.T) {
		tmpFile := filepath.Join(t.TempDir(), "prerun-target.txt")
		if err := os.WriteFile(tmpFile, []byte("ok"), 0o600); err != nil {
			t.Fatal(err)
		}

		var hookRuns atomic.Int32
		prevReveal := revealInExplorerFn
		prevRecycle := recyclePathFn
		revealInExplorerFn = func(context.Context, string) error {
			hookRuns.Add(1)
			return nil
		}
		recyclePathFn = func(context.Context, uintptr, string) error {
			hookRuns.Add(1)
			return nil
		}
		defer func() {
			revealInExplorerFn = prevReveal
			recyclePathFn = prevRecycle
		}()

		// Pre-Run operations settle into p.queue and deliver once Run drains them.
		p := &plat{windows: make(map[uintptr]*window)}
		p.shellExecHook = func(uintptr, string) error {
			hookRuns.Add(1)
			return nil
		}
		var errs [4]error
		var calls [4]int
		p.OpenURL(context.Background(), "https://example.com/pre", nil, func(err error) { calls[0]++; errs[0] = err })
		p.OpenFile(context.Background(), tmpFile, nil, func(err error) { calls[1]++; errs[1] = err })
		p.RevealFile(context.Background(), tmpFile, nil, func(err error) { calls[2]++; errs[2] = err })
		p.TrashFile(context.Background(), tmpFile, nil, func(err error) { calls[3]++; errs[3] = err })
		waitWin32QueueLen(t, p, 4)
		drainWin32Posted(p)
		if calls != [4]int{1, 1, 1, 1} || errs[0] != nil || errs[1] != nil || errs[2] != nil || errs[3] != nil ||
			hookRuns.Load() != 4 || p.outbound.PendingCount() != 0 {
			t.Fatalf("pre-Run queued = (calls=%v errs=%v hooks=%d pending=%d)",
				calls, errs, hookRuns.Load(), p.outbound.PendingCount())
		}

		// Pre-Run Quit short-circuits all subsequent calls to ErrCanceled without side effects.
		hookRuns.Store(0)
		pQuit := &plat{windows: make(map[uintptr]*window)}
		pQuit.shellExecHook = func(uintptr, string) error {
			hookRuns.Add(1)
			return nil
		}
		pQuit.Quit()
		var qErrs [4]error
		pQuit.OpenURL(context.Background(), "https://example.com/preq", nil, func(err error) { qErrs[0] = err })
		pQuit.OpenFile(context.Background(), tmpFile, nil, func(err error) { qErrs[1] = err })
		pQuit.RevealFile(context.Background(), tmpFile, nil, func(err error) { qErrs[2] = err })
		pQuit.TrashFile(context.Background(), tmpFile, nil, func(err error) { qErrs[3] = err })
		drainWin32Posted(pQuit)
		for i, err := range qErrs {
			if !errors.Is(err, platform.ErrCanceled) {
				t.Fatalf("pre-Run Quit err[%d] = %v, want ErrCanceled", i, err)
			}
		}
		if hookRuns.Load() != 0 || pQuit.outbound.PendingCount() != 0 {
			t.Fatalf("pre-Run Quit side effects = (hooks=%d pending=%d)", hookRuns.Load(), pQuit.outbound.PendingCount())
		}
		pQuit.shutdown()
	})

	t.Run("opctx-cancel-short-circuit-and-validation", func(t *testing.T) {
		dir := t.TempDir()
		missing := filepath.Join(dir, "does-not-exist.txt")
		existing := filepath.Join(dir, "exists.txt")
		if err := os.WriteFile(existing, []byte("ok"), 0o600); err != nil {
			t.Fatal(err)
		}

		var hookCalled atomic.Int32
		prevReveal := revealInExplorerFn
		prevRecycle := recyclePathFn
		revealInExplorerFn = func(context.Context, string) error {
			hookCalled.Add(1)
			return nil
		}
		recyclePathFn = func(context.Context, uintptr, string) error {
			hookCalled.Add(1)
			return nil
		}
		defer func() {
			revealInExplorerFn = prevReveal
			recyclePathFn = prevRecycle
		}()

		p := &plat{
			windows: make(map[uintptr]*window),
			shellExecHook: func(uintptr, string) error {
				hookCalled.Add(1)
				return nil
			},
		}

		// Each call cancels deterministically on the worker's ShellCanceled(opCtx) check,
		// ahead of empty/NUL validation for OpenURL/OpenFile and shellFilePath for RevealFile/TrashFile.
		var cancelErrs [4]error
		p.OpenURL(newCancelOnWorkerContext(), "   ", nil, func(err error) { cancelErrs[0] = err })
		p.OpenFile(newCancelOnWorkerContext(), "bad\x00path", nil, func(err error) { cancelErrs[1] = err })
		p.RevealFile(newCancelOnWorkerContext(), missing, nil, func(err error) { cancelErrs[2] = err })
		p.TrashFile(newCancelOnWorkerContext(), missing, nil, func(err error) { cancelErrs[3] = err })
		waitWin32QueueLen(t, p, 4)
		drainWin32Posted(p)
		for i, err := range cancelErrs {
			if !errors.Is(err, platform.ErrCanceled) {
				t.Fatalf("worker opCtx cancel[%d] = %v, want ErrCanceled", i, err)
			}
		}
		if hookCalled.Load() != 0 {
			t.Fatalf("worker opCtx cancel invoked backend %d time(s)", hookCalled.Load())
		}

		// Validation errors (empty/NUL/missing) settle cleanly through the barrier.
		var valErrs [4]error
		p.OpenURL(context.Background(), "   ", nil, func(err error) { valErrs[0] = err })
		p.OpenFile(context.Background(), "bad\x00path", nil, func(err error) { valErrs[1] = err })
		p.RevealFile(context.Background(), missing, nil, func(err error) { valErrs[2] = err })
		p.TrashFile(context.Background(), "bad\x00path", nil, func(err error) { valErrs[3] = err })
		waitWin32QueueLen(t, p, 4)
		drainWin32Posted(p)
		for i, err := range valErrs {
			if err == nil || errors.Is(err, platform.ErrCanceled) {
				t.Fatalf("validation err[%d] = %v, want non-canceled validation error", i, err)
			}
		}

		// Live Quit synchronously closes opCtx.Done() inside an in-flight worker.
		entered := make(chan struct{})
		observedCancel := make(chan error, 1)
		revealInExplorerFn = func(opCtx context.Context, _ string) error {
			close(entered)
			<-opCtx.Done()
			err := platform.ShellCanceled(opCtx)
			observedCancel <- err
			return err
		}
		var quitErr error
		p.RevealFile(context.Background(), existing, nil, func(err error) { quitErr = err })
		<-entered
		p.Quit()
		select {
		case err := <-observedCancel:
			if !errors.Is(err, platform.ErrCanceled) {
				t.Fatalf("worker opCtx after Quit = %v, want ErrCanceled", err)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for Quit to cancel worker opCtx")
		}
		waitWin32QueueLen(t, p, 1)
		drainWin32Posted(p)
		if !errors.Is(quitErr, platform.ErrCanceled) {
			t.Fatalf("quitErr = %v, want ErrCanceled", quitErr)
		}
	})
}
