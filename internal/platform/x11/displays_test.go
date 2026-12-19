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

	// No RandR with _NET_WORKAREA falls back to x11:root with both HasBounds and HasWorkArea false.
	rootOnly := x11LogicalDisplays(nil, &x11Rect{x: 0, y: 32, width: 2560, height: 1408}, 2)
	if len(rootOnly) != 1 || rootOnly[0].ID != "x11:root" || rootOnly[0].HasBounds || rootOnly[0].HasWorkArea ||
		rootOnly[0].Bounds != (platform.Rect{W: 1280, H: 704}) || rootOnly[0].WorkArea != rootOnly[0].Bounds {
		t.Fatalf("rootOnly = %+v", rootOnly)
	}

	// RandR 1.5 version gate rejects 1.4 and accepts 1.5 / 2.0.
	if x11RandR15VersionSupported(1, 4) || !x11RandR15VersionSupported(1, 5) || !x11RandR15VersionSupported(2, 0) {
		t.Fatal("unexpected x11RandR15VersionSupported result")
	}

	// Unnamed RandR 1.5 monitor filters outID==0 and prefers non-zero IDs.
	_, id, _, outID = x11CanonicalCRTCOutput([]x11OutputRef{{id: 0}, {id: 55}}, 0)
	if id != "xrr:out:55" || outID != 55 {
		t.Fatalf("non-zero output preference = (%q, %d), want (xrr:out:55, 55)", id, outID)
	}
	crtcs := []crtcRate{
		{x: 0, y: 0, width: 1920, height: 1080, crtcID: 101},
		{x: 1920, y: 0, width: 1920, height: 1080, crtcID: 201},
		{x: 1920, y: 0, width: 1920, height: 1080, crtcID: 202},
	}
	if id, name := x11ResolveRandR15MonitorID("", []x11OutputRef{{id: 0}}, crtcs, x11Rect{x: 0, y: 0, width: 1920, height: 1080}); id != "xrr:crtc:101" || name != "xrr:crtc:101" {
		t.Fatalf("unique CRTC fallback = (%q, %q), want (xrr:crtc:101, xrr:crtc:101)", id, name)
	}
	if id, name := x11ResolveRandR15MonitorID("", nil, crtcs, x11Rect{x: 1920, y: 0, width: 1920, height: 1080}); id != "" || name != "" {
		t.Fatalf("ambiguous CRTC fallback = (%q, %q), want empty (no index fallback)", id, name)
	}
	if id, name := x11ResolveRandR15MonitorID("", []x11OutputRef{{id: 0}, {id: 77, name: "DP-2"}}, crtcs, x11Rect{}); id != "DP-2" || name != "DP-2" {
		t.Fatalf("named output after filtering zero ID = (%q, %q), want (DP-2, DP-2)", id, name)
	}

	// Hidden retention keeps existing display and clears unplugged display.
	if id := x11KeepOrClearHiddenDisplay("DP-1", noWM); id != "DP-1" {
		t.Fatalf("retained hidden display = %q, want DP-1", id)
	}
	if id := x11KeepOrClearHiddenDisplay("DP-9", noWM); id != "" {
		t.Fatalf("unplugged hidden display = %q, want empty", id)
	}
}
