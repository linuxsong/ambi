//go:build linux && !android && (amd64 || arm64)

package wayland

import (
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
)

type resizeRecorder struct {
	platform.Handler
	width, height, scale float32
}

func (r *resizeRecorder) Resized(width, height, scale float32) {
	r.width, r.height, r.scale = width, height, scale
}

func TestBoundScaleProtocols(t *testing.T) {
	h := new(resizeRecorder)
	bound := uint32(6)
	w := &window{p: &Platform{client: &client{version: func(uintptr) uint32 { return bound }}, outputs: map[uintptr]*output{90: {scale: 3}}}, width: 101, height: 27, scale: 1, handler: h, outputs: make(map[uintptr]bool)}
	check := func(want float32, pw, ph int) {
		t.Helper()
		gotW, gotH := w.BufferSize()
		if w.scale != want || gotW != pw || gotH != ph {
			t.Fatalf("bound v%d scale %v, buffer %dx%d; want %v, %dx%d", bound, w.scale, gotW, gotH, want, pw, ph)
		}
		if h.width != 101 || h.height != 27 || h.scale != want {
			t.Fatalf("resized reported %+v", h)
		}
	}
	w.surfaceEvent(0, []uintptr{90}) // v6 starts at 1 regardless of entered outputs.
	check(1, 101, 27)
	w.surfaceEvent(2, []uintptr{2})
	check(2, 202, 54)
	w.surfaceEvent(2, []uintptr{1})
	check(1, 101, 27)

	// A fractional object is authoritative from binding, including the
	// interval before its initial preferred_scale event.
	w.fractional, w.scale120 = 31, 120
	w.surfaceEvent(2, []uintptr{3})
	check(1, 101, 27)
	w.scale120 = 180
	w.updateSize()
	check(1.5, 152, 41)
	w.scale120 = 150
	w.updateSize()
	check(1.25, 126, 34)

	// Negotiating v5 (even with a newer compositor) leaves only output scale.
	bound = 5
	w.fractional, w.scale120, w.preferred = 0, 0, 0
	w.surfaceEvent(1, []uintptr{90})
	check(1, 101, 27)
	w.surfaceEvent(0, []uintptr{90})
	check(3, 303, 81)
	// A v5 proxy cannot receive opcode 2 under normal dispatch.
	w.surfaceEvent(1, []uintptr{90})
	check(1, 101, 27)
}
