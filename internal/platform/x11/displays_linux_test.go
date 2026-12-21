//go:build linux && !android && (amd64 || arm64)

package x11

import (
	"testing"
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
)

type x11DisplaySpyHandler struct {
	platform.Handler
	moved    int
	displays []string
}

func (h *x11DisplaySpyHandler) Moved() { h.moved++ }
func (h *x11DisplaySpyHandler) DisplayChanged(id string) {
	h.displays = append(h.displays, id)
}

func newMockX11DisplayPlatform(winX *int32, winY *int32, getMonitorsCalls *int) (*plat, *window, *x11DisplaySpyHandler) {
	var queued []xEvent
	api := &xlibAPI{
		pending:      func(uintptr) int32 { return int32(len(queued)) },
		eventsQueued: func(uintptr, int32) int32 { return int32(len(queued)) },
		nextEvent: func(_ uintptr, ev *xEvent) int32 {
			*ev = queued[0]
			queued = queued[1:]
			return 0
		},
		filterEvent: func(*xEvent, uint64) int32 { return 0 },
		getWindowProperty: func(_ uintptr, _, _ uint64, _, _ int64, _ int32, reqType uint64, actualType *uint64, actualFormat *int32, nitems, after *uint64, data **byte) int32 {
			*after = 0
			*actualFormat = 32
			*actualType = reqType
			*nitems = 0
			*data = nil
			return 0
		},
		translateCoordinates: func(_ uintptr, _, _ uint64, _, _ int32, dx, dy *int32, child *uint64) int32 {
			*dx, *dy, *child = *winX, *winY, 0
			return 1
		},
		setWMNormalHints: func(uintptr, uint64, *xSizeHints) {},
		free:             func(unsafe.Pointer) int32 { return 0 },
	}
	p := &plat{
		x:       api,
		dpy:     1,
		root:    1,
		scale:   1,
		rrMajor: 1,
		rrMinor: 5,
		rr: &randrAPI{
			getMonitors: func(uintptr, uint64, int32, *int32) *xrrMonitorInfo {
				if getMonitorsCalls != nil {
					*getMonitorsCalls++
				}
				return nil
			},
			freeMonitors: func(*xrrMonitorInfo) {},
		},
		crtcsValid: true,
		crtcs: []crtcRate{
			{x: 0, y: 0, width: 1920, height: 1080, hz: 60, outputName: "DP-1", primary: true},
			{x: 1920, y: 0, width: 1920, height: 1080, hz: 144, outputName: "HDMI-1"},
		},
		windows: make(map[uint64]*window),
	}
	h := &x11DisplaySpyHandler{}
	w := &window{
		p:           p,
		h:           h,
		id:          99,
		currentSize: x11Size{w: 800, h: 600},
		normalGeom:  x11Size{w: 800, h: 600},
		state:       platform.WindowStateNormal,
	}
	p.windows[w.id] = w
	p.order = []*window{w}
	return p, w, h
}

func TestX11MapNotifyDefersDisplayOwnershipToPumpEvents(t *testing.T) {
	winX, winY := int32(100), int32(100)
	getMonitorsCalls := 0
	p, w, h := newMockX11DisplayPlatform(&winX, &winY, &getMonitorsCalls)

	// 1. Initial evMapNotify must mark displaySyncPending without calling Displays()
	//    or mutating lastDisplayID silently.
	var mapEv xEvent
	a := mapEv.any()
	a.Type = evMapNotify
	a.Window = w.id
	w.handle(&mapEv)

	if getMonitorsCalls != 0 || !w.displaySyncPending || w.lastDisplayID != "" || len(h.displays) != 0 {
		t.Fatalf("after MapNotify: calls=%d pending=%v last=%q events=%v",
			getMonitorsCalls, w.displaySyncPending, w.lastDisplayID, h.displays)
	}

	p.pumpEvents()
	if getMonitorsCalls != 1 || w.displaySyncPending || w.lastDisplayID != "DP-1" {
		t.Fatalf("after first pumpEvents: calls=%d pending=%v last=%q",
			getMonitorsCalls, w.displaySyncPending, w.lastDisplayID)
	}
	if len(h.displays) != 1 || h.displays[0] != "DP-1" {
		t.Fatalf("initial DisplayChanged events = %v, want [DP-1]", h.displays)
	}

	// 2. Reactivating on another monitor reports the new display once at batch end.
	winX = 2100
	getMonitorsCalls = 0
	w.handle(&mapEv)
	if getMonitorsCalls != 0 || !w.displaySyncPending || w.lastDisplayID != "DP-1" {
		t.Fatalf("after cross-monitor MapNotify: calls=%d pending=%v last=%q",
			getMonitorsCalls, w.displaySyncPending, w.lastDisplayID)
	}
	p.pumpEvents()
	if getMonitorsCalls != 1 || w.lastDisplayID != "HDMI-1" {
		t.Fatalf("after second pumpEvents: calls=%d last=%q", getMonitorsCalls, w.lastDisplayID)
	}
	if len(h.displays) != 2 || h.displays[1] != "HDMI-1" {
		t.Fatalf("cross-monitor DisplayChanged events = %v, want [DP-1 HDMI-1]", h.displays)
	}
}

func TestX11MovePendingYieldsDisplayRefreshWithoutSwallowingMoved(t *testing.T) {
	winX, winY := int32(2050), int32(120)
	getMonitorsCalls := 0
	p, w, h := newMockX11DisplayPlatform(&winX, &winY, &getMonitorsCalls)
	w.mapping.phase = x11MapMapped
	w.placement.hasLastOuter = true
	w.placement.lastOuter = x11Point{x: 100, y: 100}
	w.placement.movePending = true
	w.displaySyncPending = true
	w.lastDisplayID = "DP-1"
	p.displaysDirty = true

	var watchCalls int
	var watchSawID string
	p.WatchDisplays(func() {
		watchCalls++
		watchSawID = w.DisplayID()
	})

	p.pumpEvents()

	if h.moved != 1 {
		t.Fatalf("Moved() count = %d, want 1 (must not be swallowed when displaysDirty)", h.moved)
	}
	if w.placement.movePending || w.displaySyncPending {
		t.Fatalf("pending flags not cleared: move=%v display=%v", w.placement.movePending, w.displaySyncPending)
	}
	if getMonitorsCalls != 1 || watchCalls != 1 || watchSawID != "HDMI-1" {
		t.Fatalf("yield to flushDisplayChanges failed: calls=%d watchCalls=%d watchSawID=%q",
			getMonitorsCalls, watchCalls, watchSawID)
	}
	if len(h.displays) != 0 {
		t.Fatalf("DisplayChanged fired early while watcher active: %v", h.displays)
	}
}

func TestX11FlushDisplayChangesHandlesReentrantOrderMutation(t *testing.T) {
	winX, winY := int32(200), int32(100)
	p, w1, _ := newMockX11DisplayPlatform(&winX, &winY, nil)
	h2 := &x11DisplaySpyHandler{}
	w2 := &window{
		p:           p,
		h:           h2,
		id:          100,
		currentSize: x11Size{w: 400, h: 300},
		state:       platform.WindowStateNormal,
	}
	w1.mapping.phase = x11MapMapped
	w2.mapping.phase = x11MapMapped
	p.windows[w2.id] = w2
	p.order = []*window{w1, w2}

	p.WatchDisplays(func() {
		// Mutate p.order and close w2 during the callback.
		w2.closed = true
		p.order = p.order[:1]
	})
	p.displaysDirty = true
	p.flushDisplayChanges()

	if w1.DisplayID() != "DP-1" || w2.DisplayID() != "" {
		t.Fatalf("after reentrant flush: w1=%q w2=%q, want (DP-1, empty)", w1.DisplayID(), w2.DisplayID())
	}
}
