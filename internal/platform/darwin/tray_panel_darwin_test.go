//go:build darwin && !ios && arm64

package darwin

import (
	"math"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestTrayPanelCoordinateConversion(t *testing.T) {
	const primaryH = 1080.0
	cases := []struct {
		name   string
		appKit nsRect
		want   platform.Rect
	}{
		{
			name:   "primary top-right",
			appKit: nsRect{Origin: nsPoint{X: 1400, Y: 630}, Size: nsSize{W: 320, H: 420}},
			want:   platform.Rect{X: 1400, Y: 30, W: 320, H: 420},
		},
		{
			name:   "negative X left secondary",
			appKit: nsRect{Origin: nsPoint{X: -800, Y: 600}, Size: nsSize{W: 300, H: 400}},
			want:   platform.Rect{X: -800, Y: 80, W: 300, H: 400},
		},
		{
			name:   "upper secondary above primary",
			appKit: nsRect{Origin: nsPoint{X: 100, Y: 1120}, Size: nsSize{W: 320, H: 420}},
			want:   platform.Rect{X: 100, Y: -460, W: 320, H: 420},
		},
		{
			name:   "lower secondary below primary",
			appKit: nsRect{Origin: nsPoint{X: 200, Y: -500}, Size: nsSize{W: 320, H: 400}},
			want:   platform.Rect{X: 200, Y: 1180, W: 320, H: 400},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tl := appKitRectToTopLeft(tc.appKit, primaryH)
			if math.Abs(float64(tl.X-tc.want.X)) > 0.01 ||
				math.Abs(float64(tl.Y-tc.want.Y)) > 0.01 ||
				math.Abs(float64(tl.W-tc.want.W)) > 0.01 ||
				math.Abs(float64(tl.H-tc.want.H)) > 0.01 {
				t.Fatalf("appKitRectToTopLeft(%+v) = %+v, want %+v", tc.appKit, tl, tc.want)
			}
			back := topLeftRectToAppKit(tl, primaryH)
			if math.Abs(back.Origin.X-tc.appKit.Origin.X) > 0.01 ||
				math.Abs(back.Origin.Y-tc.appKit.Origin.Y) > 0.01 ||
				math.Abs(back.Size.W-tc.appKit.Size.W) > 0.01 ||
				math.Abs(back.Size.H-tc.appKit.Size.H) > 0.01 {
				t.Fatalf("round-trip %+v -> %+v, want %+v", tc.appKit, back, tc.appKit)
			}
		})
	}
}

func TestTrayPanelMultiScreenClamping(t *testing.T) {
	const primaryH = 1080.0
	screens := []screenInfo{
		// Primary 1920x1080, top menu bar 25pt, bottom dock 60pt.
		{
			frame:   platform.Rect{X: 0, Y: 0, W: 1920, H: 1080},
			visible: platform.Rect{X: 0, Y: 25, W: 1920, H: 995},
		},
		// Left secondary 1440x900 with negative X.
		{
			frame:   platform.Rect{X: -1440, Y: 0, W: 1440, H: 900},
			visible: platform.Rect{X: -1440, Y: 25, W: 1440, H: 875},
		},
	}

	t.Run("primary top-right clamps inside right edge", func(t *testing.T) {
		anchor := platform.TrayAnchor{
			Rect:         platform.Rect{X: 1850, Y: 2, W: 28, H: 22},
			Gap:          6,
			FallbackEdge: platform.TrayEdgeTop,
		}
		got := computeTrayPanelFrame(anchor, platform.Size{W: 320, H: 420}, screens, primaryH)
		tl := appKitRectToTopLeft(got, primaryH)
		if tl.X+tl.W > 1920 || tl.X < 0 || tl.Y < 25 || tl.Y+tl.H > 1020 {
			t.Fatalf("panel outside primary work area: tl=%+v", tl)
		}
		if math.Abs(float64(tl.X-1600)) > 0.1 || math.Abs(float64(tl.Y-31)) > 0.1 {
			t.Fatalf("tl = %+v, want X=1600 Y=31", tl)
		}
	})

	t.Run("left negative-X screen chooses negative-X work area", func(t *testing.T) {
		anchor := platform.TrayAnchor{
			Rect:         platform.Rect{X: -1200, Y: 2, W: 28, H: 22},
			Gap:          6,
			FallbackEdge: platform.TrayEdgeTop,
		}
		got := computeTrayPanelFrame(anchor, platform.Size{W: 320, H: 420}, screens, primaryH)
		tl := appKitRectToTopLeft(got, primaryH)
		if tl.X < -1440 || tl.X+tl.W > 0 || tl.Y < 25 || tl.Y+tl.H > 900 {
			t.Fatalf("panel outside secondary negative-X work area: tl=%+v", tl)
		}
	})

	t.Run("point-only fallback uses point's screen", func(t *testing.T) {
		anchor := platform.TrayAnchor{
			HasPoint:     true,
			X:            -400,
			Y:            12,
			Gap:          6,
			FallbackEdge: platform.TrayEdgeTop,
		}
		got := computeTrayPanelFrame(anchor, platform.Size{W: 320, H: 420}, screens, primaryH)
		tl := appKitRectToTopLeft(got, primaryH)
		if tl.X < -1440 || tl.X+tl.W > 0 {
			t.Fatalf("expected negative-X screen clamp, got %+v", tl)
		}
	})

	t.Run("zero anchor falls back to primary top-right corner", func(t *testing.T) {
		anchor := platform.TrayAnchor{Gap: 6, FallbackEdge: platform.TrayEdgeTop}
		got := computeTrayPanelFrame(anchor, platform.Size{W: 320, H: 420}, screens, primaryH)
		tl := appKitRectToTopLeft(got, primaryH)
		if tl.X < 0 || tl.X+tl.W > 1920 || tl.Y < 25 || tl.Y+tl.H > 1020 {
			t.Fatalf("fallback outside primary work area: tl=%+v", tl)
		}
	})

	t.Run("top menu bar height change preserves top edge", func(t *testing.T) {
		anchor := platform.TrayAnchor{
			Rect:         platform.Rect{X: 1400, Y: 2, W: 28, H: 22},
			Gap:          6,
			FallbackEdge: platform.TrayEdgeTop,
		}
		f1 := appKitRectToTopLeft(computeTrayPanelFrame(anchor, platform.Size{W: 320, H: 180}, screens, primaryH), primaryH)
		f2 := appKitRectToTopLeft(computeTrayPanelFrame(anchor, platform.Size{W: 320, H: 320}, screens, primaryH), primaryH)
		f3 := appKitRectToTopLeft(computeTrayPanelFrame(anchor, platform.Size{W: 320, H: 140}, screens, primaryH), primaryH)
		if f1.Y != f2.Y || f2.Y != f3.Y {
			t.Fatalf("top edge shifted across height changes: f1=%+v f2=%+v f3=%+v", f1, f2, f3)
		}
		if f1.H != 180 || f2.H != 320 || f3.H != 140 {
			t.Fatalf("unexpected heights: %v, %v, %v", f1.H, f2.H, f3.H)
		}
	})
}

func TestTrayPanelValidStatusBarAnchor(t *testing.T) {
	screens := []screenInfo{
		{
			frame:   platform.Rect{X: 0, Y: 0, W: 1512, H: 1017},
			visible: platform.Rect{X: 0, Y: 37, W: 1512, H: 945},
		},
		{
			frame:   platform.Rect{X: -1440, Y: 0, W: 1440, H: 900},
			visible: platform.Rect{X: -1440, Y: 0, W: 1440, H: 900}, // auto-hidden menu bar
		},
	}
	cases := []struct {
		name string
		rect platform.Rect
		want bool
	}{
		{"primary notch bar", platform.Rect{X: 1200, Y: 7.5, W: 34, H: 22}, true},
		{"auto-hidden secondary top bar", platform.Rect{X: -300, Y: 2, W: 28, H: 22}, true},
		{"unplaced bottom-left initial status window", platform.Rect{X: 0, Y: 987.5, W: 34, H: 22}, false},
		{"offscreen coordinate", platform.Rect{X: 2500, Y: 10, W: 28, H: 22}, false},
		{"zero rect", platform.Rect{}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := isValidMacStatusBarAnchor(tc.rect, screens); got != tc.want {
				t.Fatalf("isValidMacStatusBarAnchor(%+v) = %v, want %v", tc.rect, got, tc.want)
			}
		})
	}
}

func TestTrayPanelSuppressToggleLogic(t *testing.T) {
	base := time.Unix(1000, 0)
	until := base.Add(traySuppressToggleWindow)
	cases := []struct {
		name          string
		now           time.Time
		until         time.Time
		hasEvent      bool
		armedNum      int64
		evNum         int64
		matchEventNum bool
		want          bool
	}{
		{"matching event inside window", base.Add(20 * time.Millisecond), until, true, 42, 42, true, true},
		{"expired window", until.Add(time.Millisecond), until, true, 42, 42, true, false},
		{"mismatched event number", base.Add(20 * time.Millisecond), until, true, 42, 43, true, false},
		{"mouseLocation fallback without armed event", base.Add(20 * time.Millisecond), until, false, 0, 99, true, true},
		{"accessibility click without current event", base.Add(20 * time.Millisecond), until, true, 42, 0, false, true},
		{"zero until", base, time.Time{}, true, 42, 42, true, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := shouldConsumeSuppressToggle(tc.now, tc.until, tc.hasEvent, tc.armedNum, tc.evNum, tc.matchEventNum); got != tc.want {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}

func TestTrayPanelRememberedAnchor(t *testing.T) {
	var p trayPanel
	a1 := platform.TrayAnchor{Rect: platform.Rect{X: 100, Y: 0, W: 28, H: 22}, Gap: trayPanelAnchorGap}
	a2 := platform.TrayAnchor{Rect: platform.Rect{X: 2200, Y: 0, W: 28, H: 22}, Gap: trayPanelAnchorGap}

	p.rememberAnchor(&a1)
	if !p.hasLastAnchor || p.resolvePanelAnchor(nil).Rect != a1.Rect {
		t.Fatalf("resolvePanelAnchor(nil) = %+v, want a1 %+v", p.resolvePanelAnchor(nil), a1)
	}
	// Passing an explicit anchor overrides without clobbering unless remembered.
	if got := p.resolvePanelAnchor(&a2); got.Rect != a2.Rect {
		t.Fatalf("resolvePanelAnchor(&a2) = %+v, want a2 %+v", got, a2)
	}
	p.rememberAnchor(&a2)
	if !p.hasLastAnchor || p.resolvePanelAnchor(nil).Rect != a2.Rect {
		t.Fatalf("resolvePanelAnchor(nil) after remember(&a2) = %+v, want a2 %+v", p.resolvePanelAnchor(nil), a2)
	}
	p.rememberAnchor(nil)
	if p.hasLastAnchor {
		t.Fatal("rememberAnchor(nil) did not clear remembered anchor")
	}
}
