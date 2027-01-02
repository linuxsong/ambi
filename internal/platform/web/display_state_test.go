package web

import (
	"math"
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestWebDisplayStateLifecycleAndWatchers(t *testing.T) {
	var s webDisplayState

	// Default zero state normalizes safely even for non-positive/NaN scale.
	for _, badScale := range []float32{0, -1, float32(math.NaN()), float32(math.Inf(1))} {
		got := s.displays(badScale)
		if len(got) != 1 {
			t.Fatalf("displays(%v) len = %d, want 1", badScale, len(got))
		}
		d := got[0]
		if d.ID != webDisplayID || d.Name != webDisplayName || !d.Primary ||
			d.HasBounds || d.HasWorkArea || d.Bounds != (platform.Rect{}) || d.WorkArea != d.Bounds ||
			d.Scale != 1 || d.HDR || d.ColorGamut != platform.ColorGamutSRGB ||
			d.HDRHeadroom != 1.0 || d.SDRWhiteNits != 0 {
			t.Fatalf("unexpected default display(%v): %+v", badScale, d)
		}
	}

	calls := 0
	quitting := false
	s.displayWatch = func() { calls++ }

	// applyInitial ignores empty and malformed packets without triggering watcher.
	s.applyInitial(nil)
	s.applyInitial([]byte{MsgDisplay, 0xff})
	if calls != 0 || s.hdr || s.colorGamut != platform.ColorGamutSRGB || s.screenW != 0 || s.screenH != 0 {
		t.Fatalf("invalid applyInitial mutated state or fired watcher: calls=%d state=%+v", calls, s)
	}

	// Valid applyInitial populates fields without notifying.
	initPkt := EncodeDisplay(true, platform.ColorGamutDisplayP3, 2560, 1440)
	s.applyInitial(initPkt)
	if calls != 0 {
		t.Fatalf("applyInitial fired displayWatch: %d", calls)
	}
	ds := s.displays(2.0)
	if len(ds) != 1 {
		t.Fatalf("len(displays) = %d, want 1", len(ds))
	}
	d := ds[0]
	wantRect := platform.Rect{X: 0, Y: 0, W: 2560, H: 1440}
	if d.ID != "web-screen" || d.Name != "Browser Display" || !d.Primary ||
		d.HasBounds || d.HasWorkArea || d.Bounds != wantRect || d.WorkArea != wantRect ||
		d.Scale != 2.0 || !d.HDR || d.ColorGamut != platform.ColorGamutDisplayP3 ||
		d.HDRHeadroom != 1.0 || d.SDRWhiteNits != 0 {
		t.Fatalf("initial display mismatch: %+v", d)
	}

	// Defensive copy isolation: mutating returned slice must not mutate state.
	ds[0].ID = "mutated"
	ds[0].HDR = false
	ds[0].Bounds.W = 1
	if cur := s.displays(2.0)[0]; cur.ID != "web-screen" || !cur.HDR || cur.Bounds.W != 2560 {
		t.Fatalf("displays did not return isolated copy: %+v", cur)
	}

	// Identical MsgDisplay is deduplicated.
	sameMsg := ControlMessage{
		Type:              MsgDisplay,
		DisplayHDR:        true,
		DisplayColorGamut: platform.ColorGamutDisplayP3,
		DisplayScreenW:    2560,
		DisplayScreenH:    1440,
	}
	if s.applyDisplay(sameMsg) {
		t.Fatal("identical MsgDisplay reported change")
	}
	s.notify(false, func() bool { return quitting })
	if calls != 0 {
		t.Fatalf("notify(false) invoked watcher: %d", calls)
	}

	// Each field transition marks changed=true and notifies once.
	transitions := []ControlMessage{
		{Type: MsgDisplay, DisplayHDR: false, DisplayColorGamut: platform.ColorGamutDisplayP3, DisplayScreenW: 2560, DisplayScreenH: 1440},
		{Type: MsgDisplay, DisplayHDR: false, DisplayColorGamut: platform.ColorGamutRec2020, DisplayScreenW: 2560, DisplayScreenH: 1440},
		{Type: MsgDisplay, DisplayHDR: false, DisplayColorGamut: platform.ColorGamutRec2020, DisplayScreenW: 3840, DisplayScreenH: 1440},
		{Type: MsgDisplay, DisplayHDR: false, DisplayColorGamut: platform.ColorGamutRec2020, DisplayScreenW: 3840, DisplayScreenH: 2160},
	}
	for i, msg := range transitions {
		if !s.applyDisplay(msg) {
			t.Fatalf("transition %d did not report change: %+v", i, msg)
		}
		s.notify(true, func() bool { return quitting })
	}
	if calls != len(transitions) {
		t.Fatalf("notify calls = %d, want %d", calls, len(transitions))
	}

	// Quitting suppresses notifications.
	quitting = true
	s.notify(true, func() bool { return quitting })
	if calls != len(transitions) {
		t.Fatalf("notify fired while quitting: %d", calls)
	}

	// clearWatcher detaches callback cleanly.
	quitting = false
	s.clearWatcher()
	if s.displayWatch != nil {
		t.Fatal("clearWatcher left displayWatch non-nil")
	}
	s.notify(true, func() bool { return false })
	if calls != len(transitions) {
		t.Fatalf("notify fired after clearWatcher: %d", calls)
	}
}
