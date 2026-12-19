package wayland

import (
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestWaylandOutputBufferingTransformAndSelection(t *testing.T) {
	// v4 output stays uncommitted until done arrives.
	out4 := newWLOutputEntry(10, 4, 1)
	if _, ok := out4.displayInfo(); ok {
		t.Fatal("v4 output must not report before done")
	}
	out4.applyGeometry("Dell", "U2723QE", 1) // 90 deg rotation swaps axes
	out4.applyMode(1, 3840, 2160, 60000)
	out4.applyMode(2, 1280, 720, 30000) // non-current preferred mode must be ignored
	out4.applyScale(2)
	out4.applyName("DP-1")
	out4.applyDescription("Dell U2723QE")
	if _, ok := out4.displayInfo(); ok {
		t.Fatal("v4 output must stay staged before done")
	}
	if !out4.commit() {
		t.Fatal("first v4 commit should report changed")
	}
	info, ok := out4.displayInfo()
	if !ok || info.ID != "DP-1" || info.Name != "Dell U2723QE" || info.Primary || info.HasBounds || info.HasWorkArea || info.HDR {
		t.Fatalf("v4 displayInfo = (%+v, %v)", info, ok)
	}
	if info.Bounds != (platform.Rect{W: 1080, H: 1920}) || info.WorkArea != info.Bounds || info.RefreshRateHz != 60 || info.Scale != 2 {
		t.Fatalf("v4 rotated logical bounds = %+v", info)
	}

	// All odd transforms (1, 3, 5, 7) must swap width and height when xdg-output is absent.
	for _, tr := range []int32{1, 3, 5, 7} {
		o := newWLOutputEntry(11, 4, 2)
		o.applyGeometry("M", "D", tr)
		o.applyMode(1, 2000, 1000, 120000)
		o.applyScale(1)
		o.commit()
		d, ok := o.displayInfo()
		if !ok || d.Bounds != (platform.Rect{W: 1000, H: 2000}) {
			t.Fatalf("transform %d bounds = %+v, want 1000x2000", tr, d.Bounds)
		}
	}

	// xdg-output logical_size overrides integer-scale mode estimation cleanly.
	out4.applyXDGLogicalSize(2560, 1440)
	out4.applyXDGName("XDG-DP-1")
	out4.applyXDGDescription("XDG Desc")
	out4.commit()
	info, ok = out4.displayInfo()
	if !ok || info.ID != "DP-1" || info.Name != "Dell U2723QE" || info.Bounds != (platform.Rect{W: 2560, H: 1440}) || info.WorkArea != info.Bounds {
		t.Fatalf("xdg-output override = (%+v, %v)", info, ok)
	}

	// v2/v3 output without wl_output.name falls back to xdg name, then wl:<global>.
	out2 := newWLOutputEntry(22, 2, 3)
	out2.applyGeometry("LG", "UltraFine", 0)
	out2.applyMode(1, 2560, 1440, 144000)
	out2.commit()
	d2, ok := out2.displayInfo()
	if !ok || d2.ID != "wl:22" || d2.Name != "LG UltraFine" || d2.RefreshRateHz != 144 {
		t.Fatalf("v2 fallback = (%+v, %v)", d2, ok)
	}
	out2.applyXDGName("HDMI-A-1")
	out2.commit()
	d2, _ = out2.displayInfo()
	if d2.ID != "HDMI-A-1" {
		t.Fatalf("v2 xdg name fallback = %q, want HDMI-A-1", d2.ID)
	}

	// v1 output commits immediately without requiring done.
	out1 := newWLOutputEntry(5, 1, 4)
	out1.applyMode(1, 1280, 720, 60000)
	d1, ok := out1.displayInfo()
	if !ok || d1.ID != "wl:5" || d1.Bounds != (platform.Rect{W: 1280, H: 720}) {
		t.Fatalf("v1 immediate commit = (%+v, %v)", d1, ok)
	}

	// Multi-output deterministic selection: highest scale -> retaining prevID -> canonical ID order.
	hi := newWLOutputEntry(1, 4, 10)
	hi.applyName("DP-2")
	hi.applyScale(2)
	hi.commit()

	loA := newWLOutputEntry(2, 4, 11)
	loA.applyName("DP-1")
	loA.applyScale(1)
	loA.commit()

	hiA := newWLOutputEntry(3, 4, 12)
	hiA.applyName("DP-3")
	hiA.applyScale(2)
	hiA.commit()

	if got := wlSelectOutputDisplayID([]wlOutputEntry{loA, hi, hiA}, ""); got != "DP-2" {
		t.Fatalf("highest scale + lex ID = %q, want DP-2", got)
	}
	if got := wlSelectOutputDisplayID([]wlOutputEntry{loA, hi, hiA}, "DP-3"); got != "DP-3" {
		t.Fatalf("highest scale + retained prevID = %q, want DP-3", got)
	}
	if got := wlSelectOutputDisplayID([]wlOutputEntry{loA, hi}, "DP-9"); got != "DP-2" {
		t.Fatalf("missing prevID fallback = %q, want DP-2", got)
	}
	if got := wlSelectOutputDisplayID(nil, "DP-2"); got != "" {
		t.Fatalf("empty output set = %q, want empty", got)
	}

	// Uncommitted entry with higher scale must be ignored until done.
	uncommitted := newWLOutputEntry(9, 4, 13)
	uncommitted.applyName("DP-9")
	uncommitted.applyScale(4)
	if got := wlSelectOutputDisplayID([]wlOutputEntry{loA, uncommitted}, ""); got != "DP-1" {
		t.Fatalf("uncommitted output selected: %q, want DP-1", got)
	}
}
