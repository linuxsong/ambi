//go:build windows

package win32

import (
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestFFIFailFastAbortBypassesWakePendingAndRetries(t *testing.T) {
	origPost := postWakeMessage
	defer func() { postWakeMessage = origPost }()

	var postedHWND, postedMsg uintptr
	var posts int
	postWakeMessage = func(hwnd, m, wParam, lParam uintptr) bool {
		posts++
		postedHWND = hwnd
		postedMsg = m
		return posts >= 3
	}

	p := &plat{wakePending: true}
	p.setThread(0) // Force non-UI-thread path.
	p.ffi.helperHWND.Store(0x1234)
	p.abortFromFFI()

	if !p.quit.Load() {
		t.Fatal("abortFromFFI did not set quit")
	}
	if p.ffi.state.Load() != 1 {
		t.Fatalf("abort state = %d, want 1", p.ffi.state.Load())
	}
	if posts != 3 || postedHWND != 0x1234 || postedMsg != wmAmbiPost {
		t.Fatalf("postWakeMessage posts=%d hwnd=%#x msg=%#x, want 3/0x1234/wmAmbiPost", posts, postedHWND, postedMsg)
	}
}

func TestFFIFailFastWndProcBlocksCloseAndQueryEndSession(t *testing.T) {
	g := platform.NewFFIGuard(nil)
	defer g.DisarmWatchdog()
	platform.BeginActiveFFIGuard(g)
	defer platform.EndActiveFFIGuard(g)

	g.Catch("win32-close-guard")
	if got := wndProc(0, wmClose, 0, 0); got != 0 {
		t.Fatalf("tripped wndProc(WM_CLOSE) = %d, want 0", got)
	}
	if got := wndProc(0, wmQueryEndSession, 0, 0); got != 0 {
		t.Fatalf("tripped wndProc(WM_QUERYENDSESSION) = %d, want 0", got)
	}
	if got := wndProcFallback(0, wmClose, 0, 0); got != 0 {
		t.Fatalf("wndProcFallback(WM_CLOSE) = %d, want 0", got)
	}
	if got := wndProcFallback(0, wmQueryEndSession, 0, 0); got != 0 {
		t.Fatalf("wndProcFallback(WM_QUERYENDSESSION) = %d, want 0", got)
	}
}

type ffiTestHandler struct {
	platform.Handler
	onClosed func()
}

func (h *ffiTestHandler) Closed() {
	if h.onClosed != nil {
		h.onClosed()
	}
}

func TestFFIFailFastShutdownShortCircuitsWhenTripped(t *testing.T) {
	var closedCalled bool
	var hookCalled bool
	w := &window{h: &ffiTestHandler{onClosed: func() { closedCalled = true }}}
	p := &plat{
		running:      true,
		shutdownHook: func() { hookCalled = true },
		frameStop:    make(chan struct{}),
		order:        []*window{w},
		windows:      map[uintptr]*window{1: w},
	}
	g := platform.NewFFIGuard(p.abortFromFFI)
	defer g.DisarmWatchdog()
	p.ffi.guard = g
	platform.BeginActiveFFIGuard(g)
	defer platform.EndActiveFFIGuard(g)

	g.Catch("win32-fatal")
	p.shutdown()
	// Second call must be idempotent (must not double-close frameStop).
	p.shutdown()

	if closedCalled || hookCalled {
		t.Fatalf("unexpected teardown callback: closed=%v hook=%v", closedCalled, hookCalled)
	}
	if !p.isDead() {
		t.Fatal("expected minimalTeardownOnFatal to mark plat dead")
	}
	// ActiveFFIGuard must stay armed until RethrowIfFatal unwinds or next Run replaces it.
	if platform.ActiveFFIGuard() != g {
		t.Fatal("expected ActiveFFIGuard to remain set until process exit")
	}
}

func TestFFIFailFastWindowCloseAndDeliverFramesShortCircuit(t *testing.T) {
	var closedCalled, secondFrameCalled bool
	p := &plat{
		windows: map[uintptr]*window{},
	}
	g := platform.NewFFIGuard(nil)
	defer g.DisarmWatchdog()
	p.ffi.guard = g
	platform.BeginActiveFFIGuard(g)
	defer platform.EndActiveFFIGuard(g)

	h1 := &ffiFrameTestHandler{
		onFrame:  func() { g.Catch("frame-boom") },
		onClosed: func() { closedCalled = true },
	}
	h2 := &ffiFrameTestHandler{
		onFrame: func() { secondFrameCalled = true },
	}
	w1 := &window{p: p, h: h1, frameRequested: true}
	w2 := &window{p: p, h: h2, frameRequested: true}
	p.order = []*window{w1, w2}

	p.deliverFrames()
	if !g.Tripped() || secondFrameCalled {
		t.Fatalf("deliverFrames continued after trip: tripped=%v secondFrame=%v", g.Tripped(), secondFrameCalled)
	}
	w1.Close()
	if closedCalled {
		t.Fatal("window.Close called Handler.Closed() after guard tripped")
	}
}

type ffiFrameTestHandler struct {
	platform.Handler
	onFrame  func()
	onClosed func()
}

func (h *ffiFrameTestHandler) Frame(platform.FrameInfo) {
	if h.onFrame != nil {
		h.onFrame()
	}
}

func (h *ffiFrameTestHandler) Closed() {
	if h.onClosed != nil {
		h.onClosed()
	}
}
