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
	if !out4.applyGeometry("Dell", "U2723QE", 1) || out4.applyGeometry("Dell", "U2723QE", 1) { // 90 deg rotation swaps axes
		t.Fatal("applyGeometry should report true only on state change")
	}
	out4.applyMode(1, 3840, 2160, 60000)
	if out4.applyMode(2, 1280, 720, 30000) {
		t.Fatal("non-current preferred mode must be ignored")
	}
	if !out4.applyScale(2) || out4.applyScale(2) {
		t.Fatal("applyScale should report true only on state change")
	}
	out4.applyName("DP-1")
	out4.applyDescription("Dell U2723QE")
	if _, ok := out4.displayInfo(); ok {
		t.Fatal("v4 output must stay staged before done")
	}
	if !out4.commitWL() {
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
		o.commitWL()
		d, ok := o.displayInfo()
		if !ok || d.Bounds != (platform.Rect{W: 1000, H: 2000}) {
			t.Fatalf("transform %d bounds = %+v, want 1000x2000", tr, d.Bounds)
		}
	}

	// xdg-output staging stays isolated from wl_output commit until commitXDG runs.
	out4.xdgVersion = 3
	out4.applyXDGLogicalSize(2560, 1440)
	if !out4.applyXDGName("XDG-DP-1") || out4.applyXDGName("XDG-DP-1") {
		t.Fatal("applyXDGName should report true only on state change")
	}
	out4.applyXDGDescription("XDG Desc")
	// Even if wl_output staged a new scale without wl_output.done, commitXDG must not leak it.
	out4.applyScale(4)
	if !out4.commitXDG() {
		t.Fatal("first commitXDG should report changed")
	}
	info, ok = out4.displayInfo()
	if !ok || info.ID != "DP-1" || info.Name != "Dell U2723QE" || info.Scale != 2 ||
		info.Bounds != (platform.Rect{W: 2560, H: 1440}) || info.WorkArea != info.Bounds {
		t.Fatalf("xdg-output commit leaked wl staged state or failed override: (%+v, %v)", info, ok)
	}
	if out4.commitXDG() {
		t.Fatal("idempotent second commitXDG should return false")
	}
	out4.commitWL()
	info, _ = out4.displayInfo()
	if info.Scale != 4 {
		t.Fatalf("scale after wl_output commit = %v, want 4", info.Scale)
	}

	// v2/v3 output without wl_output.name falls back to xdg name, then wl:<global>.
	out2 := newWLOutputEntry(22, 2, 3)
	out2.xdgVersion = 2
	out2.applyGeometry("LG", "UltraFine", 0)
	out2.applyMode(1, 2560, 1440, 144000)
	out2.commitWL()
	d2, ok := out2.displayInfo()
	if !ok || d2.ID != "wl:22" || d2.Name != "LG UltraFine" || d2.RefreshRateHz != 144 {
		t.Fatalf("v2 fallback = (%+v, %v)", d2, ok)
	}
	out2.applyXDGName("HDMI-A-1")
	out2.commitXDG()
	d2, _ = out2.displayInfo()
	if d2.ID != "HDMI-A-1" {
		t.Fatalf("v2 xdg name fallback = %q, want HDMI-A-1", d2.ID)
	}

	// v1 output starts uncommitted (never exposes a 0x0 ghost display on bind).
	out1 := newWLOutputEntry(5, 1, 4)
	if _, ok := out1.displayInfo(); ok {
		t.Fatal("freshly bound v1 output must not expose a 0x0 ghost display")
	}
	if !out1.applyMode(1, 1280, 720, 60000) {
		t.Fatal("v1 applyMode should report changed")
	}
	out1.commitWL()
	d1, ok := out1.displayInfo()
	if !ok || d1.ID != "wl:5" || d1.Bounds != (platform.Rect{W: 1280, H: 720}) {
		t.Fatalf("v1 committed displayInfo = (%+v, %v)", d1, ok)
	}

	// Same canonical ID resolves deterministically by highest generation before global ID.
	stale := newWLOutputEntry(10, 4, 5)
	stale.applyName("DP-DUP")
	stale.applyMode(1, 1024, 768, 60000)
	stale.commitWL()

	fresh := newWLOutputEntry(4, 4, 9)
	fresh.applyName("DP-DUP")
	fresh.applyMode(1, 2560, 1440, 120000)
	fresh.commitWL()

	norm := wlNormalizeOutputDisplays([]wlOutputEntry{stale, fresh})
	if len(norm) != 1 || norm[0].ID != "DP-DUP" || norm[0].RefreshRateHz != 120 {
		t.Fatalf("wlNormalizeOutputDisplays same-name winner = %+v, want gen=9 (120Hz)", norm)
	}

	// Multi-output deterministic selection: highest scale -> retaining prevID -> canonical ID order.
	hi := newWLOutputEntry(1, 4, 10)
	hi.applyName("DP-2")
	hi.applyScale(2)
	hi.commitWL()

	loA := newWLOutputEntry(2, 4, 11)
	loA.applyName("DP-1")
	loA.applyScale(1)
	loA.commitWL()

	hiA := newWLOutputEntry(3, 4, 12)
	hiA.applyName("DP-3")
	hiA.applyScale(2)
	hiA.commitWL()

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

	// Uncommitted entry with higher scale must be ignored until commitWL.
	uncommitted := newWLOutputEntry(9, 4, 13)
	uncommitted.applyName("DP-9")
	uncommitted.applyScale(4)
	if got := wlSelectOutputDisplayID([]wlOutputEntry{loA, uncommitted}, ""); got != "DP-1" {
		t.Fatalf("uncommitted output selected: %q, want DP-1", got)
	}
}
