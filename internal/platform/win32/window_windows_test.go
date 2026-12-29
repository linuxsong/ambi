//go:build windows

package win32

import (
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestWindowBufferSizeAndInterface(t *testing.T) {
	var _ platform.BufferSizer = (*window)(nil)
	var _ platform.BufferSizer = (*trayPanel)(nil)

	w := &window{width: 1201, height: 799, dpi: 120}
	if bw, bh := w.BufferSize(); bw != 1201 || bh != 799 {
		t.Fatalf("BufferSize() = (%d, %d), want (1201, 799)", bw, bh)
	}
	w.minimized = true
	if bw, bh := w.BufferSize(); bw != 1201 || bh != 799 {
		t.Fatalf("minimized BufferSize() = (%d, %d), want (1201, 799)", bw, bh)
	}
	tp := &trayPanel{window: w}
	if bw, bh := tp.BufferSize(); bw != 1201 || bh != 799 {
		t.Fatalf("trayPanel.BufferSize() = (%d, %d), want (1201, 799)", bw, bh)
	}
}

func TestWindowCanDeliverSyncResizeGuards(t *testing.T) {
	p := &plat{}
	base := func() *window {
		return &window{p: p, inSizeMove: true, frameRequested: true}
	}
	if !base().canDeliverSyncResize() {
		t.Fatal("expected active live-resize window with requested frame to allow SyncResize")
	}
	cases := []struct {
		name   string
		mutate func(w *window)
	}{
		{"minimized", func(w *window) { w.minimized = true }},
		{"not_in_size_move", func(w *window) { w.inSizeMove = false }},
		{"no_frame_requested", func(w *window) { w.frameRequested = false }},
		{"in_frame", func(w *window) { w.inFrame = true }},
		{"closed", func(w *window) { w.closed = true }},
		{"hidden_panel", func(w *window) { w.panel = &trayPanel{window: w}; w.hidden = true }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := base()
			tc.mutate(w)
			if w.canDeliverSyncResize() {
				t.Fatalf("canDeliverSyncResize() = true, want false for %s", tc.name)
			}
		})
	}
}

func TestWindowDragThresholdUsesCurrentDPI(t *testing.T) {
	metric := func(index int, dpi uint32) int32 {
		switch dpi {
		case 96:
			if index == smCXDrag {
				return 5
			}
			return 4
		case 144:
			if index == smCYDrag {
				return 8
			}
			return 6
		case 192:
			return 10
		}
		return 0
	}
	a, b := &window{dpi: 96}, &window{dpi: 144}
	if a.dragThreshold(metric) != 5 || b.dragThreshold(metric) != 8/float32(1.5) {
		t.Fatal("windows did not use their own maximum drag metric")
	}
	a.dpi = 192
	if a.dragThreshold(metric)*a.scale() != 10 || b.dragThreshold(metric)*b.scale() != 8 {
		t.Fatal("monitor change did not preserve independent physical thresholds")
	}
	a.dpi = 0
	if a.dragThreshold(metric) != 5 {
		t.Fatal("missing DPI did not fall back to 96")
	}
	a.dpi = 120
	if a.dragThreshold(metric) != 4 {
		t.Fatal("missing metrics did not fall back to four logical pixels")
	}
}
