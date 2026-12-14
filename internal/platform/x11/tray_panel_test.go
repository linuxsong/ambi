package x11

import (
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestX11TrayActivationFallback(t *testing.T) {
	crtcs := []crtcRate{
		{width: 1920, height: 1080},
		{x: 1920, width: 2560, height: 1440, primary: true},
	}
	monitors := x11TrayMonitors(crtcs)
	for _, tc := range []struct {
		name         string
		sni, pointer x11Point
		canQuery     bool
		wantMonitorX int32
	}{
		{"pointer on secondary", x11Point{}, x11Point{1800, 20}, true, 0},
		{"pointer on primary", x11Point{}, x11Point{4300, 20}, true, 1920},
		{"pointer at origin", x11Point{}, x11Point{}, true, 0},
		{"pointer unavailable", x11Point{}, x11Point{}, false, 1920},
		{"SNI coordinate wins", x11Point{1820, 0}, x11Point{4200, 20}, false, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			anchor, in := x11ActivationAnchor(tc.sni.x, tc.sni.y, 2, func() (x11Point, bool) {
				if tc.sni != (x11Point{}) {
					t.Fatal("queried pointer despite valid SNI coordinates")
				}
				return tc.pointer, tc.canQuery
			})
			wantPoint := tc.sni != (x11Point{}) || tc.canQuery
			if anchor.HasPoint != wantPoint || in.hasPoint != anchor.HasPoint || anchor.Gap != trayPanelAnchorGap {
				t.Fatalf("anchor = %+v, physical = %+v", anchor, in)
			}
			work, mon := pickX11WorkArea(monitors, nil, 4480, 1440, in)
			x, _, pw, _ := computeX11PanelPlacement(in, platform.Size{}, monitors, nil, 4480, 1440, 2)
			if mon.x != tc.wantMonitorX || x < work.x || x+int32(pw) > work.x+work.width {
				t.Fatalf("panel x=%d width=%d on %+v, want monitor starting at %d", x, pw, mon, tc.wantMonitorX)
			}
			if tc.sni == (x11Point{}) && tc.canQuery {
				if d := classifyX11DeactivateSuppress(tc.pointer, true, in.pt, in.hasPoint, work, mon); d != x11SuppressIconWindow {
					t.Fatalf("repeat click suppress = %v, want %v", d, x11SuppressIconWindow)
				}
			}
		})
	}
}

func TestX11PanelPlacement(t *testing.T) {
	t.Run("top_bar_net_workarea_1x", func(t *testing.T) {
		monitors := []x11Rect{{x: 0, y: 0, width: 1920, height: 1080}}
		work := &x11Rect{x: 0, y: 32, width: 1920, height: 1048}
		anchor := x11AnchorInput{hasPoint: true, pt: x11Point{x: 1850, y: 16}, gap: 6, fallbackEdge: platform.TrayEdgeTop}
		x, y, pw, ph := computeX11PanelPlacement(anchor, platform.Size{W: 320, H: 420}, monitors, work, 1920, 1080, 1)
		if pw != 320 || ph != 420 {
			t.Fatalf("size = %dx%d, want 320x420", pw, ph)
		}
		if x < work.x || x+int32(pw) > work.x+work.width || y < work.y || y+int32(ph) > work.y+work.height {
			t.Fatalf("placed (%d,%d %dx%d) outside work %+v", x, y, pw, ph, work)
		}
		if y != 38 {
			t.Fatalf("top-anchored panel y = %d, want 38 (32+6)", y)
		}
	})

	t.Run("bottom_bar_and_side_bar", func(t *testing.T) {
		monitors := []x11Rect{{x: 0, y: 0, width: 1280, height: 800}}
		bottomWork := &x11Rect{x: 0, y: 0, width: 1280, height: 752}
		x, y, pw, ph := computeX11PanelPlacement(
			x11AnchorInput{hasPoint: true, pt: x11Point{x: 1200, y: 780}, gap: 6},
			platform.Size{W: 320, H: 420}, monitors, bottomWork, 1280, 800, 1,
		)
		if x < 0 || x+int32(pw) > 1280 || y < 0 || y+int32(ph) > 752 {
			t.Fatalf("bottom bar placed (%d,%d %dx%d) outside %+v", x, y, pw, ph, bottomWork)
		}
		if y+int32(ph) > 752 {
			t.Fatalf("panel overlaps bottom dock: y+h=%d > 752", y+int32(ph))
		}

		leftWork := &x11Rect{x: 64, y: 0, width: 1216, height: 800}
		lx, ly, lpw, lph := computeX11PanelPlacement(
			x11AnchorInput{hasPoint: true, pt: x11Point{x: 32, y: 720}, gap: 6},
			platform.Size{W: 320, H: 420}, monitors, leftWork, 1280, 800, 1,
		)
		if lx < 64 || lx+int32(lpw) > 1280 || ly < 0 || ly+int32(lph) > 800 {
			t.Fatalf("left bar placed (%d,%d %dx%d) outside %+v", lx, ly, lpw, lph, leftWork)
		}
	})

	t.Run("multi_monitor_negative_coords_and_hidpi", func(t *testing.T) {
		monitors := []x11Rect{
			{x: -1920, y: 0, width: 1920, height: 1080},
			{x: 0, y: 0, width: 3840, height: 2160},
		}
		// _NET_WORKAREA spans both monitors with 64px top bar at 2x scale.
		netWork := &x11Rect{x: -1920, y: 64, width: 5760, height: 2096}
		anchor := x11AnchorInput{hasPoint: true, pt: x11Point{x: -60, y: 20}, gap: 6}
		x, y, pw, ph := computeX11PanelPlacement(anchor, platform.Size{W: 320, H: 420}, monitors, netWork, 5760, 2160, 2)
		if pw != 640 || ph != 840 {
			t.Fatalf("2x scaled size = %dx%d, want 640x840", pw, ph)
		}
		if x < -1920 || x+int32(pw) > 0 || y < 64 || y+int32(ph) > 1080 {
			t.Fatalf("negative monitor placed (%d,%d %dx%d) outside left monitor work [-1920..0, 64..1080]", x, y, pw, ph)
		}
	})

	t.Run("no_anchor_fallback", func(t *testing.T) {
		monitors := []x11Rect{{x: 0, y: 0, width: 1024, height: 768}}
		x, y, pw, ph := computeX11PanelPlacement(x11AnchorInput{}, platform.Size{}, monitors, nil, 1024, 768, 1)
		if pw != 320 || ph != 420 {
			t.Fatalf("default size = %dx%d, want 320x420", pw, ph)
		}
		if x < 0 || x+int32(pw) > 1024 || y < 0 || y+int32(ph) > 768 {
			t.Fatalf("fallback placed (%d,%d %dx%d) out of bounds", x, y, pw, ph)
		}
	})

	t.Run("top_and_bottom_resize_anchor_edges", func(t *testing.T) {
		monitors := []x11Rect{{x: 0, y: 0, width: 1920, height: 1080}}
		topWork := &x11Rect{x: 0, y: 32, width: 1920, height: 1048}
		topAnchor := x11AnchorInput{hasPoint: true, pt: x11Point{x: 1850, y: 16}, gap: 6, fallbackEdge: platform.TrayEdgeTop}
		_, y1, _, h1 := computeX11PanelPlacement(topAnchor, platform.Size{W: 320, H: 180}, monitors, topWork, 1920, 1080, 1)
		_, y2, _, h2 := computeX11PanelPlacement(topAnchor, platform.Size{W: 320, H: 320}, monitors, topWork, 1920, 1080, 1)
		if y1 != 38 || y2 != 38 || h1 != 180 || h2 != 320 {
			t.Fatalf("top anchor resize mismatch: (%d,%d) vs (%d,%d)", y1, h1, y2, h2)
		}

		bottomWork := &x11Rect{x: 0, y: 0, width: 1280, height: 752}
		bottomAnchor := x11AnchorInput{hasPoint: true, pt: x11Point{x: 1200, y: 780}, gap: 6}
		_, by1, _, bh1 := computeX11PanelPlacement(bottomAnchor, platform.Size{W: 320, H: 180}, monitors, bottomWork, 1280, 800, 1)
		_, by2, _, bh2 := computeX11PanelPlacement(bottomAnchor, platform.Size{W: 320, H: 300}, monitors, bottomWork, 1280, 800, 1)
		if by1+int32(bh1) != by2+int32(bh2) || bh1 != 180 || bh2 != 300 {
			t.Fatalf("bottom anchor resize mismatch: (%d,%d) vs (%d,%d)", by1, bh1, by2, bh2)
		}
	})
}

func TestX11SuppressClassificationAndToggle(t *testing.T) {
	mon := x11Rect{x: 0, y: 0, width: 1920, height: 1080}
	work := x11Rect{x: 0, y: 32, width: 1920, height: 1048}

	if d := classifyX11DeactivateSuppress(x11Point{x: 1840, y: 18}, true, x11Point{x: 1850, y: 16}, true, work, mon); d != x11SuppressIconWindow {
		t.Fatalf("icon hit suppress = %v, want %v", d, x11SuppressIconWindow)
	}
	if d := classifyX11DeactivateSuppress(x11Point{x: 400, y: 16}, true, x11Point{}, false, work, mon); d != x11SuppressEdgeWindow {
		t.Fatalf("dock area suppress = %v, want %v", d, x11SuppressEdgeWindow)
	}
	if d := classifyX11DeactivateSuppress(x11Point{x: 960, y: 540}, true, x11Point{x: 1850, y: 16}, true, work, mon); d != 0 {
		t.Fatalf("center click suppress = %v, want 0", d)
	}
	if d := classifyX11DeactivateSuppress(x11Point{}, false, x11Point{x: 1850, y: 16}, true, work, mon); d != 0 {
		t.Fatalf("missing cursor suppress = %v, want 0", d)
	}

	now := time.Now()
	if !shouldConsumeX11SuppressToggle(now, now.Add(100*time.Millisecond), true) {
		t.Fatalf("expected true within suppress window while hidden")
	}
	if shouldConsumeX11SuppressToggle(now, now.Add(100*time.Millisecond), false) {
		t.Fatalf("expected false while panel is still open")
	}
	if shouldConsumeX11SuppressToggle(now.Add(200*time.Millisecond), now.Add(100*time.Millisecond), true) {
		t.Fatalf("expected false after window expiry")
	}
}
