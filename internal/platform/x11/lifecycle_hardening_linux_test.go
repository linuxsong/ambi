//go:build linux && !android && (amd64 || arm64)

package x11

import (
	"strings"
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
)

type x11LifecycleSpyHandler struct {
	platform.Handler
	closedCount int
	dragEvents  []platform.ExternalDragEvent
	onDrag      func(platform.ExternalDragEvent)
}

func (h *x11LifecycleSpyHandler) Closed() { h.closedCount++ }
func (h *x11LifecycleSpyHandler) ExternalDrag(_ platform.Window, e platform.ExternalDragEvent) platform.DragOperation {
	h.dragEvents = append(h.dragEvents, e)
	if h.onDrag != nil {
		h.onDrag(e)
	}
	return platform.DragNone
}

func TestX11CloseDragLeaveReentrancySingleRetire(t *testing.T) {
	p := &plat{windows: make(map[uint64]*window)}
	p.renderAbandoned.Store(true) // skip Xlib calls when closing synthetic window
	h := &x11LifecycleSpyHandler{}
	var w *window
	h.onDrag = func(e platform.ExternalDragEvent) {
		if e.Kind == platform.ExternalDragLeave {
			if !w.closed {
				t.Error("w.closed must already be true before ExternalDragLeave on close")
			}
			w.Close()
		}
	}
	w = &window{
		p:    p,
		h:    h,
		id:   0x9001,
		xdnd: xdndDragState{active: true, source: 0x77},
	}
	p.windows[w.id] = w
	p.order = []*window{w}

	w.Close()
	w.Close()

	if h.closedCount != 1 {
		t.Fatalf("Closed called %d times, want 1", h.closedCount)
	}
	if len(h.dragEvents) != 1 || h.dragEvents[0].Kind != platform.ExternalDragLeave {
		t.Fatalf("drag events = %+v, want single ExternalDragLeave", h.dragEvents)
	}
	if len(p.windows) != 0 || len(p.order) != 0 {
		t.Fatalf("window remained registered after Close: windows=%d order=%d", len(p.windows), len(p.order))
	}
}

type x11LifecycleTraySpy struct{ platform.TrayHandler }

func (*x11LifecycleTraySpy) Activated() {}

func TestX11ShutdownAndQuitRejectWindowTrayCreation(t *testing.T) {
	for _, tc := range []struct {
		name string
		prep func(*plat)
	}{
		{name: "shuttingDown", prep: func(p *plat) { p.advanceLifecycle(lifecycleShuttingDown) }},
		{name: "quit", prep: func(p *plat) { p.advanceLifecycle(lifecycleQuitting) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := &plat{dpy: 1, windows: make(map[uint64]*window)}
			tc.prep(p)
			tr := &x11Tray{p: p}
			winErr := error(nil)
			_, winErr = p.NewWindow(platform.WindowOptions{Width: 100, Height: 100}, &x11LifecycleSpyHandler{})
			if winErr == nil || !strings.Contains(winErr.Error(), "stopped") {
				t.Fatalf("NewWindow err = %v, want stopped error", winErr)
			}
			_, trayErr := p.NewTray(platform.TraySpec{}, &x11LifecycleTraySpy{})
			if trayErr == nil || !strings.Contains(trayErr.Error(), "stopped") {
				t.Fatalf("NewTray err = %v, want stopped error", trayErr)
			}
			_, panelErr := p.NewTrayPanel(tr, platform.TrayPanelOptions{Width: 100, Height: 100}, &x11LifecycleSpyHandler{})
			if panelErr == nil || !strings.Contains(panelErr.Error(), "stopped") {
				t.Fatalf("NewTrayPanel err = %v, want stopped error", panelErr)
			}
		})
	}
}

func TestX11AbandoningIsStickyAndHoldDestroyFFIGuard(t *testing.T) {
	var destroyCalls, flushCalls, closeCalls, checkEventCalls int
	p := &plat{
		dpy:     1,
		pipeR:   -1,
		pipeW:   -1,
		windows: make(map[uint64]*window),
		x: &xlibAPI{
			unmapWindow:     func(uintptr, uint64) int32 { return 0 },
			destroyWindow:   func(uintptr, uint64) int32 { destroyCalls++; return 0 },
			flush:           func(uintptr) int32 { flushCalls++; return 0 },
			closeDisplay:    func(uintptr) int32 { closeCalls++; return 0 },
			checkTypedEvent: func(uintptr, int32, *xEvent) int32 { checkEventCalls++; return 0 },
		},
	}
	w := &window{p: p, id: 10, h: &x11LifecycleSpyHandler{}}
	p.windows[w.id] = w
	p.order = []*window{w}
	p.clipWaits = []clipWait{{req: selRequest{requestor: 1}}}

	rel := w.HoldDestroy()
	if rel == nil {
		t.Fatal("HoldDestroy returned nil on active window")
	}
	w.Close()
	flushCalls = 0
	p.shutdown()
	if !p.isAbandoning() || !p.isDead() {
		t.Fatalf("lifecycle after abandoned shutdown = %v, want >= Abandoning/Dead", p.lifecycleState())
	}
	if checkEventCalls != 0 {
		t.Fatalf("finishClipboard polled X events under hold: %d", checkEventCalls)
	}
	rel()
	if !p.skipNativeCleanup() {
		t.Fatal("skipNativeCleanup flipped false after hold released in Abandoning state")
	}
	w.finishDestroy()
	if destroyCalls != 0 || flushCalls != 0 || closeCalls != 0 {
		t.Fatalf("native cleanup ran after Abandoning: destroy=%d flush=%d close=%d", destroyCalls, flushCalls, closeCalls)
	}

	g := platform.NewFFIGuard(func() {})
	defer g.DisarmWatchdog()
	p2 := &plat{ffi: g, pipeR: -1, pipeW: -1, windows: make(map[uint64]*window)}
	w2 := &window{p: p2}
	g.Catch("x11-hold-ffi")
	if hold := w2.HoldDestroy(); hold != nil {
		t.Fatal("HoldDestroy succeeded while ffiTripped")
	}
}
