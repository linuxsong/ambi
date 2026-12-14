//go:build linux && !android && (amd64 || arm64)

package x11

import (
	"image"
	"testing"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/platform/accesskit"
)

func TestX11AccessibilityBounds(t *testing.T) {
	requireX11(t)
	t.Setenv("AMBI_ACCESSKIT", "0")
	runHarness(t, func(h *harness) {
		xlib, err := purego.Dlopen("libX11.so.6", purego.RTLD_NOW|purego.RTLD_LOCAL)
		if err != nil {
			h.fatalf("load Xlib: %v", err)
		}
		defer purego.Dlclose(xlib)
		var reparent func(uintptr, uint64, uint64, int32, int32) int32
		var move func(uintptr, uint64, int32, int32) int32
		purego.RegisterLibFunc(&reparent, xlib, "XReparentWindow")
		purego.RegisterLibFunc(&move, xlib, "XMoveWindow")
		w := h.open(platform.WindowOptions{Width: 120, Height: 80}, &recorder{})
		tx := h.tx
		var attr xSetWindowAttributes
		parent := tx.x.createWindow(tx.dpy, tx.root, -50, 30, 320, 200, 0, 0, classInputOut, 0, 0, &attr)
		defer func() {
			h.do(w.Close)
			tx.x.destroyWindow(tx.dpy, parent)
			tx.sync()
		}()
		tx.x.mapWindow(tx.dpy, parent)
		reparent(tx.dpy, w.id, parent, 5, 7)
		tx.sync()
		check := func(x, y int, margin [4]int) {
			h.do(func() {
				inner := image.Rect(x, y, x+int(w.currentSize.w), y+int(w.currentSize.h))
				outer := image.Rect(inner.Min.X-margin[0], inner.Min.Y-margin[2], inner.Max.X+margin[1], inner.Max.Y+margin[3])
				gotOuter, gotInner, ok := w.accessibilityBounds()
				if !ok || gotOuter != outer || gotInner != inner {
					t.Errorf("got outer %v, inner %v, ok=%v, want %v and %v", gotOuter, gotInner, ok, outer, inner)
				}
			})
		}
		check(-45, 37, [4]int{})
		extents := [...]uint64{2, 3, 5, 7} // Xlib represents CARDINAL values as unsigned long.
		atom := tx.x.internAtom(tx.dpy, "_NET_FRAME_EXTENTS", 0)
		tx.x.changeProperty(tx.dpy, w.id, atom, xaCardinal, 32, propModeReplace, (*byte)(unsafe.Pointer(&extents[0])), int32(len(extents)))
		tx.sync()
		check(-45, 37, [4]int{2, 3, 5, 7})
		move(tx.dpy, w.id, 14, -2)
		tx.sync()
		check(-36, 28, [4]int{2, 3, 5, 7})
	})
}

func TestX11AnnounceGatingZeroAllocs(t *testing.T) {
	noAX := &window{}
	if res := noAX.Announce("NoAX", false); res != platform.AnnounceUnsupported {
		t.Fatalf("no-adapter Announce = %v, want AnnounceUnsupported", res)
	}
	inactive := &window{accessibility: &windowAccessibility{adapter: &accesskit.UnixAdapter{}}}
	allocs := testing.AllocsPerRun(100, func() {
		if res := inactive.Announce("Muted", false); res != platform.AnnounceNoListener {
			t.Fatalf("inactive gate Announce = %v, want AnnounceNoListener", res)
		}
	})
	if allocs != 0 {
		t.Fatalf("inactive gate allocs = %v, want 0", allocs)
	}
	inactive.publishAccessibility = true
	allocsPub := testing.AllocsPerRun(100, func() {
		if res := inactive.Announce("MutedWithStaleFlag", false); res != platform.AnnounceNoListener {
			t.Fatalf("adapter-inactive gate Announce = %v, want AnnounceNoListener", res)
		}
	})
	if allocsPub != 0 {
		t.Fatalf("adapter-inactive gate allocs = %v, want 0", allocsPub)
	}
	inactive.hidden = true
	if res := inactive.Announce("Hidden", true); res != platform.AnnounceNoListener {
		t.Fatalf("hidden gate Announce = %v, want AnnounceNoListener", res)
	}
	inactive.clearAccessibilityAnnouncements()
	noAX.clearAccessibilityAnnouncements()
}
