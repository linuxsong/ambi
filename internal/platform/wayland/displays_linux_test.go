//go:build linux && !android && (amd64 || arm64)

package wayland

import (
	"runtime"
	"testing"
	"time"
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
	"golang.org/x/sys/unix"
)

type wlDisplaySpyHandler struct {
	platform.Handler
	displays []string
}

func (h *wlDisplaySpyHandler) DisplayChanged(id string) {
	h.displays = append(h.displays, id)
}

func (h *wlDisplaySpyHandler) Resized(float32, float32, float32) {}

func newMockWaylandDisplayPlatform(xdgVer uint32) (*Platform, *[]struct {
	proxy uintptr
	op    uint32
	iface string
	args  []uintptr
}) {
	var nextProxy uintptr = 500
	var calls []struct {
		proxy uintptr
		op    uint32
		iface string
		args  []uintptr
	}
	p := &Platform{
		outputManager: 42,
		outputs:       make(map[uintptr]*output),
		windows:       make(map[uintptr]*window),
		proxies:       make(map[uintptr]struct{}),
		tokens:        make(map[uintptr]uintptr),
		wake:          [2]int{-1, -1},
	}
	p.client = &client{
		version: func(proxy uintptr) uint32 {
			if proxy == p.outputManager || proxy >= 501 {
				return xdgVer
			}
			return 4
		},
		addDispatcher: func(uintptr, uintptr, uintptr, uintptr) int32 { return 0 },
		marshal: func(proxy uintptr, op uint32, iface *wlInterface, _ uint32, _ uint32, args *uintptr) uintptr {
			name := ""
			if iface != nil && iface.name != nil {
				name = unix.BytePtrToString(iface.name)
			}
			var captured []uintptr
			if args != nil {
				src := unsafe.Slice(args, 2)
				captured = append([]uintptr(nil), src...)
			}
			calls = append(calls, struct {
				proxy uintptr
				op    uint32
				iface string
				args  []uintptr
			}{proxy: proxy, op: op, iface: name, args: captured})
			if name == "zxdg_output_v1" {
				nextProxy++
				return nextProxy
			}
			return 0
		},
	}
	return p, &calls
}

func withCStr(text string, fn func(uintptr)) {
	buf := append([]byte(text), 0)
	var pin runtime.Pinner
	pin.Pin(&buf[0])
	defer pin.Unpin()
	fn(uintptr(unsafe.Pointer(&buf[0])))
}

func TestWaylandBindXDGOutputSignature(t *testing.T) {
	p, calls := newMockWaylandDisplayPlatform(3)
	const outProxy uintptr = 1001
	o := &output{
		id:        7,
		version:   4,
		scale:     1,
		nextScale: 1,
		entry:     newWLOutputEntry(7, 4, p.nextOutputGen()),
	}
	p.outputs[outProxy] = o

	p.bindXDGOutput(outProxy, o)

	if len(*calls) != 1 {
		t.Fatalf("marshal call count = %d, want 1", len(*calls))
	}
	got := (*calls)[0]
	if got.proxy != p.outputManager || got.op != 1 || got.iface != "zxdg_output_v1" {
		t.Fatalf("unexpected get_xdg_output call: %+v", got)
	}
	if len(got.args) != 2 || got.args[0] != 0 || got.args[1] != outProxy {
		t.Fatalf("get_xdg_output args = %v, want [0 %d]", got.args, outProxy)
	}
	if o.xdgOutput == 0 || o.entry.xdgVersion != 3 {
		t.Fatalf("output xdg state = (proxy=%d, ver=%d), want non-zero and 3", o.xdgOutput, o.entry.xdgVersion)
	}
}

func TestWaylandOutputProtocolVersionMatrixAndClockIsolation(t *testing.T) {
	t.Run("v1 single commit does not swallow metaChanged", func(t *testing.T) {
		p, _ := newMockWaylandDisplayPlatform(2)
		const outProxy uintptr = 101
		o := &output{id: 1, version: 1, scale: 1, nextScale: 1, entry: newWLOutputEntry(1, 1, p.nextOutputGen())}
		p.outputs[outProxy] = o

		p.handleWLOutputEvent(outProxy, o, 1, []uintptr{1, 1280, 720, 60000})
		if !p.displayDirty || !o.entry.hasWLCommit {
			t.Fatalf("v1 mode did not commit: dirty=%v committed=%v", p.displayDirty, o.entry.hasWLCommit)
		}
		p.displayDirty = false

		// Repeating identical mode is idempotent.
		p.handleWLOutputEvent(outProxy, o, 1, []uintptr{1, 1280, 720, 60000})
		if p.displayDirty {
			t.Fatal("identical v1 mode unexpectedly marked displayDirty")
		}

		// Geometry transform change commits again without swallowing metaChanged.
		withCStr("Acme", func(makePtr uintptr) {
			withCStr("Panel", func(modelPtr uintptr) {
				p.handleWLOutputEvent(outProxy, o, 0, []uintptr{0, 0, 0, 0, 0, makePtr, modelPtr, 1})
			})
		})
		if !p.displayDirty {
			t.Fatal("v1 geometry transform change did not mark displayDirty")
		}
		ds := p.Displays()
		if len(ds) != 1 || ds[0].Bounds != (platform.Rect{W: 720, H: 1280}) {
			t.Fatalf("v1 rotated bounds = %+v, want 720x1280", ds)
		}
	})

	t.Run("v1 wl_output with v3 xdg_output avoids deadlock", func(t *testing.T) {
		p, _ := newMockWaylandDisplayPlatform(3)
		const outProxy uintptr = 202
		o := &output{id: 2, version: 1, scale: 1, nextScale: 1, entry: newWLOutputEntry(2, 1, p.nextOutputGen())}
		p.outputs[outProxy] = o
		p.bindXDGOutput(outProxy, o)

		p.handleWLOutputEvent(outProxy, o, 1, []uintptr{1, 1920, 1080, 60000})
		p.displayDirty = false

		// v3 omits xdg_output.done; logical_size must still commit and mark dirty.
		p.handleXDGOutputEvent(outProxy, o, o.entry.gen, 1, []uintptr{1280, 720})
		if !o.entry.hasXDGCommit || !p.displayDirty {
			t.Fatalf("v1+v3 xdg logical_size stalled: xdgCommitted=%v dirty=%v", o.entry.hasXDGCommit, p.displayDirty)
		}
		ds := p.Displays()
		if len(ds) != 1 || ds[0].Bounds != (platform.Rect{W: 1280, H: 720}) {
			t.Fatalf("v1+v3 bounds = %+v, want 1280x720", ds)
		}
	})

	t.Run("v4 xdg v3 done idempotent and metadata skips outputClockChanged", func(t *testing.T) {
		p, _ := newMockWaylandDisplayPlatform(3)
		const outProxy uintptr = 303
		o := &output{id: 3, version: 4, scale: 1, nextScale: 1, refresh: 60000, nextRefresh: 60000, entry: newWLOutputEntry(3, 4, p.nextOutputGen())}
		p.outputs[outProxy] = o
		p.bindXDGOutput(outProxy, o)

		h := &wlDisplaySpyHandler{}
		w := &window{
			p:       p,
			handler: h,
			surface: 10,
			outputs: map[uintptr]bool{outProxy: true},
			clock: outputClock{
				output:        outProxy,
				interval:      16 * time.Millisecond,
				lastPresented: time.Now(),
				reset:         false,
			},
		}
		p.windows[w.surface] = w

		p.handleWLOutputEvent(outProxy, o, 1, []uintptr{1, 2560, 1440, 60000})
		withCStr("DP-1", func(namePtr uintptr) {
			p.handleWLOutputEvent(outProxy, o, 4, []uintptr{namePtr})
		})
		p.handleWLOutputEvent(outProxy, o, 2, nil)
		if !p.displayDirty || w.clock.reset || w.clock.interval != 16*time.Millisecond {
			t.Fatalf("metadata-only commit touched clock or missed dirty: dirty=%v reset=%v interval=%v",
				p.displayDirty, w.clock.reset, w.clock.interval)
		}
		p.displayDirty = false

		// Transitional v3 compositor sending xdg_output.done commits cleanly and stays idempotent.
		p.handleXDGOutputEvent(outProxy, o, o.entry.gen, 1, []uintptr{1920, 1080})
		p.handleXDGOutputEvent(outProxy, o, o.entry.gen, 2, nil)
		if !p.displayDirty || w.clock.reset {
			t.Fatalf("xdg v3 done: dirty=%v reset=%v, want (true, false)", p.displayDirty, w.clock.reset)
		}
		p.displayDirty = false
		p.handleXDGOutputEvent(outProxy, o, o.entry.gen, 2, nil)
		if p.displayDirty {
			t.Fatal("duplicate xdg_output.done unexpectedly marked displayDirty")
		}
	})

	t.Run("displayDirty with watcher suppresses early DisplayChanged until flush", func(t *testing.T) {
		p, _ := newMockWaylandDisplayPlatform(3)
		const outProxy uintptr = 404
		o := &output{id: 4, version: 4, scale: 2, nextScale: 2, entry: newWLOutputEntry(4, 4, p.nextOutputGen())}
		o.entry.applyName("DP-9")
		o.entry.applyScale(2)
		o.entry.commitWL()
		p.outputs[outProxy] = o

		h := &wlDisplaySpyHandler{}
		w := &window{p: p, handler: h, surface: 20, outputs: make(map[uintptr]bool)}
		p.windows[w.surface] = w

		var watchID string
		var watchCalls int
		p.WatchDisplays(func() {
			watchCalls++
			watchID = w.DisplayID()
		})
		p.displayDirty = true

		w.surfaceEvent(0, []uintptr{outProxy})
		if len(h.displays) != 0 {
			t.Fatalf("outputChanged fired DisplayChanged early while displayDirty: %v", h.displays)
		}
		p.flushDisplayChanges()
		if watchCalls != 1 || watchID != "DP-9" || len(h.displays) != 0 {
			t.Fatalf("after flush: watchCalls=%d watchID=%q handlerDisplays=%v", watchCalls, watchID, h.displays)
		}
	})
}
