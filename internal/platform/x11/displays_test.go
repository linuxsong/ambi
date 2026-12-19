package x11

import (
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestX11LogicalDisplayProjectionAndCanonicalIDs(t *testing.T) {
	// Mirrored CRTC outputs pick primary first, then sorted non-empty name, then fallback XIDs.
	_, id, name, outID := x11CanonicalCRTCOutput([]x11OutputRef{
		{id: 20, name: "HDMI-1"},
		{id: 10, name: "DP-1"},
	}, 99)
	if id != "DP-1" || name != "DP-1" || outID != 10 {
		t.Fatalf("sorted mirror output = (%q, %q, %d), want (DP-1, DP-1, 10)", id, name, outID)
	}
	primary, id, name, outID := x11CanonicalCRTCOutput([]x11OutputRef{
		{id: 10, name: "DP-1"},
		{id: 20, name: "HDMI-1", primary: true},
	}, 99)
	if !primary || id != "HDMI-1" || name != "HDMI-1" || outID != 20 {
		t.Fatalf("primary mirror output = (%v, %q, %q, %d)", primary, id, name, outID)
	}
	_, id, name, outID = x11CanonicalCRTCOutput([]x11OutputRef{{id: 42}}, 99)
	if id != "xrr:out:42" || name != "" || outID != 42 {
		t.Fatalf("unnamed output fallback = (%q, %q, %d)", id, name, outID)
	}
	_, id, _, _ = x11CanonicalCRTCOutput(nil, 99)
	if id != "xrr:crtc:99" {
		t.Fatalf("empty output CRTC fallback = %q, want xrr:crtc:99", id)
	}
	_, id, _, _ = x11CanonicalCRTCOutput(nil, 0)
	if id != "" {
		t.Fatalf("zero CRTC fallback = %q, want empty", id)
	}

	// Missing _NET_WORKAREA (Xvfb / no WM) keeps CRTC monitors with HasWorkArea=false.
	mons := x11MonitorsFromCRTCs([]crtcRate{
		{x: 0, y: 0, width: 3840, height: 2160, hz: 60, outputName: "DP-1", primary: true},
		{x: 3840, y: 0, width: 1920, height: 1080, hz: 144, crtcID: 77},
	})
	noWM := x11LogicalDisplays(mons, nil, 2)
	if len(noWM) != 2 {
		t.Fatalf("len(noWM) = %d, want 2: %+v", len(noWM), noWM)
	}
	if !noWM[0].HasBounds || noWM[0].HasWorkArea || noWM[0].Bounds != (platform.Rect{W: 1920, H: 1080}) || noWM[0].WorkArea != noWM[0].Bounds || noWM[0].Scale != 2 || noWM[0].RefreshRateHz != 60 || noWM[0].HDR {
		t.Fatalf("noWM[0] = %+v", noWM[0])
	}
	if noWM[1].ID != "xrr:crtc:77" || noWM[1].Bounds != (platform.Rect{X: 1920, Y: 0, W: 960, H: 540}) || noWM[1].RefreshRateHz != 144 {
		t.Fatalf("noWM[1] = %+v", noWM[1])
	}

	// With _NET_WORKAREA, HasWorkArea is true and coordinates scale strictly by p.scale.
	work := x11Rect{x: 0, y: 48, width: 5760, height: 2112}
	withWM := x11LogicalDisplays(mons, &work, 2)
	if !withWM[0].HasWorkArea || withWM[0].WorkArea != (platform.Rect{X: 0, Y: 24, W: 1920, H: 1056}) {
		t.Fatalf("withWM[0] = %+v", withWM[0])
	}

	// Placement clamping helper stays in physical pixels and still requires _NET_WORKAREA.
	if clamped := x11BuildDisplays([]crtcRate{{x: 0, y: 0, width: 1920, height: 1080, outputName: "DP-1"}}, nil); clamped != nil {
		t.Fatalf("x11BuildDisplays without workarea = %+v, want nil", clamped)
	}

	// No RandR with _NET_WORKAREA falls back to x11:root with HasBounds=false.
	rootOnly := x11LogicalDisplays(nil, &x11Rect{x: 0, y: 32, width: 2560, height: 1408}, 2)
	if len(rootOnly) != 1 || rootOnly[0].ID != "x11:root" || rootOnly[0].HasBounds || !rootOnly[0].HasWorkArea || rootOnly[0].WorkArea != (platform.Rect{X: 0, Y: 16, W: 1280, H: 704}) {
		t.Fatalf("rootOnly = %+v", rootOnly)
	}

	// Hidden retention keeps existing display and clears unplugged display.
	if id := x11KeepOrClearHiddenDisplay("DP-1", noWM); id != "DP-1" {
		t.Fatalf("retained hidden display = %q, want DP-1", id)
	}
	if id := x11KeepOrClearHiddenDisplay("DP-9", noWM); id != "" {
		t.Fatalf("unplugged hidden display = %q, want empty", id)
	}
}
