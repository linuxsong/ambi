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
		{name: "shuttingDown", prep: func(p *plat) { p.shuttingDown = true }},
		{name: "quit", prep: func(p *plat) { p.quit.Store(true) }},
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
