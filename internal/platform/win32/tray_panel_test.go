package win32

import (
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestWin32PanelPlacement(t *testing.T) {
	cases := []struct {
		name  string
		in    win32AnchorInput
		size  platform.Size
		mon   monitorGeometry
		check func(t *testing.T, got rect, mon monitorGeometry)
	}{
		{
			name: "bottom taskbar 100pct DPI",
			in: win32AnchorInput{
				hasRect:      true,
				iconRect:     rect{left: 1700, top: 1032, right: 1724, bottom: 1080},
				fallbackEdge: platform.TrayEdgeBottom,
			},
			size: platform.Size{W: 320, H: 420},
			mon:  monitorGeometry{monitor: rect{0, 0, 1920, 1080}, work: rect{0, 0, 1920, 1032}, dpi: 96},
			check: func(t *testing.T, got rect, mon monitorGeometry) {
				if got.width() != 320 || got.height() != 420 {
					t.Fatalf("size = %dx%d, want 320x420", got.width(), got.height())
				}
				if got.bottom > mon.work.bottom || got.right > mon.work.right || got.left < mon.work.left || got.top < mon.work.top {
					t.Fatalf("panel %+v outside work %+v", got, mon.work)
				}
				if got.bottom != 1032-6 {
					t.Fatalf("bottom = %d, want %d", got.bottom, 1032-6)
				}
			},
		},
		{
			name: "top taskbar 125pct DPI",
			in: win32AnchorInput{
				hasRect:      true,
				iconRect:     rect{left: 1600, top: 0, right: 1630, bottom: 48},
				fallbackEdge: platform.TrayEdgeTop,
			},
			size: platform.Size{W: 320, H: 420},
			mon:  monitorGeometry{monitor: rect{0, 0, 1920, 1080}, work: rect{0, 48, 1920, 1080}, dpi: 120},
			check: func(t *testing.T, got rect, mon monitorGeometry) {
				if got.width() != 400 || got.height() != 525 {
					t.Fatalf("125%% DPI physical size = %dx%d, want 400x525", got.width(), got.height())
				}
				if got.top < mon.work.top || got.bottom > mon.work.bottom || got.right > mon.work.right {
					t.Fatalf("panel %+v outside work %+v", got, mon.work)
				}
			},
		},
		{
			name: "left taskbar 150pct DPI",
			in: win32AnchorInput{
				hasRect:      true,
				iconRect:     rect{left: 0, top: 900, right: 64, bottom: 936},
				fallbackEdge: platform.TrayEdgeLeft,
			},
			size: platform.Size{W: 300, H: 400},
			mon:  monitorGeometry{monitor: rect{0, 0, 2560, 1440}, work: rect{64, 0, 2560, 1440}, dpi: 144},
			check: func(t *testing.T, got rect, mon monitorGeometry) {
				if got.width() != 450 || got.height() != 600 {
					t.Fatalf("150%% DPI physical size = %dx%d, want 450x600", got.width(), got.height())
				}
				if got.left < mon.work.left || got.bottom > mon.work.bottom {
					t.Fatalf("panel %+v outside left-taskbar work %+v", got, mon.work)
				}
			},
		},
		{
			name: "right taskbar negative-X secondary 200pct DPI",
			in: win32AnchorInput{
				hasRect:      true,
				iconRect:     rect{left: -80, top: 1000, right: 0, bottom: 1048},
				fallbackEdge: platform.TrayEdgeRight,
			},
			size: platform.Size{W: 320, H: 400},
			mon:  monitorGeometry{monitor: rect{-2560, 0, 0, 1440}, work: rect{-2560, 0, -80, 1440}, dpi: 192},
			check: func(t *testing.T, got rect, mon monitorGeometry) {
				if got.width() != 640 || got.height() != 800 {
					t.Fatalf("200%% DPI physical size = %dx%d, want 640x800", got.width(), got.height())
				}
				if got.left < mon.work.left || got.right > mon.work.right || got.top < mon.work.top || got.bottom > mon.work.bottom {
					t.Fatalf("panel %+v outside secondary work %+v", got, mon.work)
				}
			},
		},
		{
			name: "overflow point fallback stays inside work area",
			in: win32AnchorInput{
				hasPoint:     true,
				pt:           point{1880, 990},
				fallbackEdge: platform.TrayEdgeBottom,
			},
			size: platform.Size{W: 320, H: 420},
			mon:  monitorGeometry{monitor: rect{0, 0, 1920, 1080}, work: rect{0, 0, 1920, 1032}, dpi: 96},
			check: func(t *testing.T, got rect, mon monitorGeometry) {
				if got.left < mon.work.left || got.right > mon.work.right || got.top < mon.work.top || got.bottom > mon.work.bottom {
					t.Fatalf("overflow panel %+v outside work %+v", got, mon.work)
				}
			},
		},
		{
			name: "no anchor falls back to bottom-right work area corner",
			in: win32AnchorInput{
				fallbackEdge: platform.TrayEdgeBottom,
			},
			size: platform.Size{W: 320, H: 420},
			mon:  monitorGeometry{monitor: rect{0, 0, 1920, 1080}, work: rect{0, 0, 1920, 1032}, dpi: 96},
			check: func(t *testing.T, got rect, mon monitorGeometry) {
				if got.right != 1920-6 || got.bottom != 1032-6 {
					t.Fatalf("fallback rect = %+v, want right=1914 bottom=1026", got)
				}
			},
		},
		{
			name: "oversized panel clamped to monitor work area",
			in: win32AnchorInput{
				fallbackEdge: platform.TrayEdgeBottom,
			},
			size: platform.Size{W: 2000, H: 2000},
			mon:  monitorGeometry{monitor: rect{0, 0, 800, 600}, work: rect{0, 0, 800, 560}, dpi: 96},
			check: func(t *testing.T, got rect, mon monitorGeometry) {
				if got.left < mon.work.left || got.right > mon.work.right || got.top < mon.work.top || got.bottom > mon.work.bottom {
					t.Fatalf("oversized rect %+v exceeds work %+v", got, mon.work)
				}
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := computeWin32PanelPlacement(tc.in, tc.size, tc.mon)
			tc.check(t, got, tc.mon)
		})
	}

	t.Run("bottom taskbar height change preserves bottom edge", func(t *testing.T) {
		in := win32AnchorInput{
			hasRect:      true,
			iconRect:     rect{left: 1700, top: 1032, right: 1724, bottom: 1080},
			fallbackEdge: platform.TrayEdgeBottom,
		}
		mon := monitorGeometry{monitor: rect{0, 0, 1920, 1080}, work: rect{0, 0, 1920, 1032}, dpi: 96}
		g1 := computeWin32PanelPlacement(in, platform.Size{W: 320, H: 180}, mon)
		g2 := computeWin32PanelPlacement(in, platform.Size{W: 320, H: 360}, mon)
		g3 := computeWin32PanelPlacement(in, platform.Size{W: 320, H: 140}, mon)
		if g1.bottom != 1026 || g2.bottom != 1026 || g3.bottom != 1026 {
			t.Fatalf("bottom edge shifted: g1=%+v g2=%+v g3=%+v", g1, g2, g3)
		}
		if g1.height() != 180 || g2.height() != 360 || g3.height() != 140 {
			t.Fatalf("unexpected heights: %d, %d, %d", g1.height(), g2.height(), g3.height())
		}
		if g2.top >= g1.top || g3.top <= g2.top {
			t.Fatalf("expected top edge to move up on grow and down on shrink: g1=%+v g2=%+v g3=%+v", g1, g2, g3)
		}
	})
}

func TestWin32PanelSuppressToggle(t *testing.T) {
	base := time.Unix(2000, 0)
	until := base.Add(win32SuppressIconWindow)
	if !shouldConsumeWin32SuppressToggle(base.Add(50*time.Millisecond), until, true) {
		t.Fatal("expected active suppression when hidden within window")
	}
	if shouldConsumeWin32SuppressToggle(base.Add(50*time.Millisecond), until, false) {
		t.Fatal("must not suppress while panel is still open")
	}
	if shouldConsumeWin32SuppressToggle(until.Add(time.Millisecond), until, true) {
		t.Fatal("expired suppression window must not suppress")
	}
	if shouldConsumeWin32SuppressToggle(base, time.Time{}, true) {
		t.Fatal("zero deadline must not suppress")
	}
}

func TestWin32TaskbarClassDetection(t *testing.T) {
	for _, cls := range []string{"Shell_TrayWnd", "Shell_SecondaryTrayWnd", "NotifyIconOverflowWindow", "TopLevelWindowForOverflowXamlIsland"} {
		if !isTaskbarOrOverflowClass(cls) {
			t.Errorf("%q should be recognized as taskbar/overflow window", cls)
		}
	}
	for _, cls := range []string{"", "AmbiWindow", "Notepad", "Progman"} {
		if isTaskbarOrOverflowClass(cls) {
			t.Errorf("%q must not match taskbar/overflow window", cls)
		}
	}
	r := rect{100, 200, 124, 224}
	if !pointInRectSlop(point{97, 200}, r, trayIconHitSlop) || pointInRectSlop(point{90, 200}, r, trayIconHitSlop) {
		t.Fatal("pointInRectSlop boundary mismatch")
	}
}
