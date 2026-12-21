//go:build windows

package win32

import (
	"errors"
	"runtime"
	"slices"
	"strings"
	"testing"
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
			generation: 1,
			logicalGen: 1,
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
		if host.terminated || host.browserLost || host.generation != 3 || host.logicalGen != 4 || host.container == 0 ||
			call(procIsWindow, host.container) == 0 || len(p.webView.waiting) != 1 {
			t.Fatalf("reloaded host state invalid: term=%v lost=%v gen=%d logicalGen=%d container=%#x isWindow=%d waiting=%d",
				host.terminated, host.browserLost, host.generation, host.logicalGen, host.container,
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
			generation: 1,
			logicalGen: 1,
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
		host.browserLost = true
		host.terminated = true
		beforeGen := host.generation
		if err := w.HostCommand("wv", platform.WebViewCommand{Kind: platform.WebViewCmdReload}); err == nil {
			t.Fatal("expected error for Reload without resume URL")
		}
		if host.generation != beforeGen || !host.browserLost || !host.terminated {
			t.Fatalf("failed Reload mutated host: gen=%d/%d lost=%v term=%v",
				host.generation, beforeGen, host.browserLost, host.terminated)
		}
	})

	t.Run("browser-lost-without-reload-still-delivers-terminated", func(t *testing.T) {
		p := &plat{windows: make(map[uintptr]*window)}
		h := &win32LifecycleSpyHandler{}
		w := &window{p: p, h: h, webHosts: make(map[string]*webHost)}
		host := &webHost{
			w:          w,
			spec:       platform.HostSpec{Kind: platform.HostWebView, ID: "wv"},
			generation: 1,
			logicalGen: 1,
			evals:      make(map[*webEval]struct{}),
			captures:   make(map[*webCapture]struct{}),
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
		if captureDone != 1 || host.generation != 2 || len(host.evals) != 0 || len(host.captures) != 0 {
			t.Fatalf("post-termination cleanup mismatch: captureDone=%d gen=%d evals=%d captures=%d",
				captureDone, host.generation, len(host.evals), len(host.captures))
		}
	})

	t.Run("failed-reload-or-navigate-preserves-logicalGen-for-pending-termination", func(t *testing.T) {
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
			ready:      true,
			generation: 1,
			logicalGen: 1,
			navigation: webNavigation{source: "https://example.com/ok"},
			evals:      make(map[*webEval]struct{}),
			captures:   make(map[*webCapture]struct{}),
		}
		w.webHosts["wv"] = host
		defer func() { host.core = 0 }()
		host.evals[&webEval{id: 77}] = struct{}{}

		host.markTerminated(false)
		// 1. Navigate with core == 0 fails cleanly without advancing logicalGen.
		if err := w.HostCommand("wv", platform.WebViewCommand{Kind: platform.WebViewCmdNavigate, URL: "https://example.com/nil"}); !errors.Is(err, errWebHostClosed) {
			t.Fatalf("Navigate(core=0) err = %v, want errWebHostClosed", err)
		}
		if !host.terminated || host.logicalGen != 2 || host.navigation.source != "https://example.com/ok" || host.navigation.pending != "" {
			t.Fatalf("Navigate(core=0) mutated state: term=%v logicalGen=%d nav=%+v",
				host.terminated, host.logicalGen, host.navigation)
		}

		// 2. Same-controller Reload() and Navigate() HRESULT failures preserve logicalGen and terminated=true.
		host.core = comObject(uintptr(unsafe.Pointer(coreObj)))
		if err := w.HostCommand("wv", platform.WebViewCommand{Kind: platform.WebViewCmdReload}); err == nil {
			t.Fatal("Reload(E_FAIL) unexpectedly succeeded")
		}
		if !host.terminated || host.logicalGen != 2 {
			t.Fatalf("Reload(E_FAIL) corrupted state: term=%v logicalGen=%d", host.terminated, host.logicalGen)
		}
		if err := w.HostCommand("wv", platform.WebViewCommand{Kind: platform.WebViewCmdNavigate, URL: "https://example.com/fail"}); err == nil {
			t.Fatal("Navigate(E_FAIL) unexpectedly succeeded")
		}
		if !host.terminated || host.logicalGen != 2 || host.navigation.source != "https://example.com/ok" || host.navigation.pending != "" {
			t.Fatalf("Navigate(E_FAIL) corrupted state: term=%v logicalGen=%d nav=%+v",
				host.terminated, host.logicalGen, host.navigation)
		}

		// Queued markTerminated cleanup still passes stillTerminated() and delivers both Eval failure and Terminated.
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
