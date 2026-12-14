package platform

import (
	"math"
	"testing"
)

func TestClampTrayPanelRect(t *testing.T) {
	nan := float32(math.NaN())
	inf := float32(math.Inf(1))

	tests := []struct {
		name     string
		anchor   TrayAnchor
		size     Size
		workArea Rect
		want     Rect
	}{
		{
			name:     "top menu bar centered",
			anchor:   TrayAnchor{Rect: Rect{X: 900, Y: 0, W: 30, H: 25}},
			size:     Size{W: 320, H: 420},
			workArea: Rect{X: 0, Y: 25, W: 1920, H: 1055},
			want:     Rect{X: 755, Y: 29, W: 320, H: 420},
		},
		{
			name:     "top menu bar clamped to right edge",
			anchor:   TrayAnchor{Rect: Rect{X: 1890, Y: 0, W: 24, H: 25}},
			size:     Size{W: 320, H: 420},
			workArea: Rect{X: 0, Y: 25, W: 1920, H: 1055},
			want:     Rect{X: 1600, Y: 29, W: 320, H: 420},
		},
		{
			name:     "top menu bar clamped to left edge",
			anchor:   TrayAnchor{Rect: Rect{X: 4, Y: 0, W: 24, H: 25}},
			size:     Size{W: 320, H: 420},
			workArea: Rect{X: 0, Y: 25, W: 1920, H: 1055},
			want:     Rect{X: 0, Y: 29, W: 320, H: 420},
		},
		{
			name:     "bottom taskbar centered",
			anchor:   TrayAnchor{Rect: Rect{X: 1500, Y: 1032, W: 24, H: 48}},
			size:     Size{W: 320, H: 420},
			workArea: Rect{X: 0, Y: 0, W: 1920, H: 1032},
			want:     Rect{X: 1352, Y: 608, W: 320, H: 420},
		},
		{
			name:     "bottom taskbar clamped at bottom-right",
			anchor:   TrayAnchor{Rect: Rect{X: 1880, Y: 1032, W: 32, H: 48}},
			size:     Size{W: 320, H: 420},
			workArea: Rect{X: 0, Y: 0, W: 1920, H: 1032},
			want:     Rect{X: 1600, Y: 608, W: 320, H: 420},
		},
		{
			name:     "left taskbar vertically centered",
			anchor:   TrayAnchor{Rect: Rect{X: 0, Y: 500, W: 48, H: 24}},
			size:     Size{W: 320, H: 420},
			workArea: Rect{X: 48, Y: 0, W: 1872, H: 1080},
			want:     Rect{X: 52, Y: 302, W: 320, H: 420},
		},
		{
			name:     "left taskbar clamped to bottom edge",
			anchor:   TrayAnchor{Rect: Rect{X: 0, Y: 1040, W: 48, H: 24}},
			size:     Size{W: 320, H: 420},
			workArea: Rect{X: 48, Y: 0, W: 1872, H: 1080},
			want:     Rect{X: 52, Y: 660, W: 320, H: 420},
		},
		{
			name:     "right taskbar vertically centered",
			anchor:   TrayAnchor{Rect: Rect{X: 1872, Y: 500, W: 48, H: 24}},
			size:     Size{W: 320, H: 420},
			workArea: Rect{X: 0, Y: 0, W: 1872, H: 1080},
			want:     Rect{X: 1548, Y: 302, W: 320, H: 420},
		},
		{
			name:     "right taskbar clamped to top edge",
			anchor:   TrayAnchor{Rect: Rect{X: 1872, Y: 10, W: 48, H: 24}},
			size:     Size{W: 320, H: 420},
			workArea: Rect{X: 0, Y: 0, W: 1872, H: 1080},
			want:     Rect{X: 1548, Y: 0, W: 320, H: 420},
		},
		{
			name:     "secondary monitor negative X clamped inside secondary screen",
			anchor:   TrayAnchor{Rect: Rect{X: -30, Y: 0, W: 28, H: 25}},
			size:     Size{W: 320, H: 420},
			workArea: Rect{X: -1920, Y: 0, W: 1920, H: 1055},
			want:     Rect{X: -320, Y: 29, W: 320, H: 420},
		},
		{
			name:     "scaled workArea custom gap crossing top edge",
			anchor:   TrayAnchor{Rect: Rect{X: 1200, Y: 20, W: 22, H: 22}, Gap: 8},
			size:     Size{W: 300, H: 360},
			workArea: Rect{X: 1000, Y: 28, W: 1280, H: 692},
			want:     Rect{X: 1061, Y: 50, W: 300, H: 360},
		},
		{
			name:     "point hint inside work area (overflow flyout)",
			anchor:   TrayAnchor{HasPoint: true, X: 1700, Y: 900},
			size:     Size{W: 320, H: 420},
			workArea: Rect{X: 0, Y: 0, W: 1920, H: 1032},
			want:     Rect{X: 1540.5, Y: 476, W: 320, H: 420},
		},
		{
			name:     "point hint just outside top edge",
			anchor:   TrayAnchor{HasPoint: true, X: 1600, Y: 12},
			size:     Size{W: 320, H: 420},
			workArea: Rect{X: 0, Y: 25, W: 1920, H: 1055},
			want:     Rect{X: 1440.5, Y: 29, W: 320, H: 420},
		},
		{
			name:     "point hint inside near left edge",
			anchor:   TrayAnchor{HasPoint: true, X: 20, Y: 500},
			size:     Size{W: 320, H: 420},
			workArea: Rect{X: 0, Y: 25, W: 1920, H: 1055},
			want:     Rect{X: 25, Y: 290.5, W: 320, H: 420},
		},
		{
			name:     "no anchor fallback top edge",
			anchor:   TrayAnchor{FallbackEdge: TrayEdgeTop},
			size:     Size{W: 320, H: 420},
			workArea: Rect{X: 0, Y: 25, W: 1920, H: 1055},
			want:     Rect{X: 1596, Y: 29, W: 320, H: 420},
		},
		{
			name:     "no anchor fallback bottom edge",
			anchor:   TrayAnchor{FallbackEdge: TrayEdgeBottom},
			size:     Size{W: 320, H: 420},
			workArea: Rect{X: 0, Y: 0, W: 1920, H: 1032},
			want:     Rect{X: 1596, Y: 608, W: 320, H: 420},
		},
		{
			name:     "no anchor fallback left edge",
			anchor:   TrayAnchor{FallbackEdge: TrayEdgeLeft},
			size:     Size{W: 320, H: 420},
			workArea: Rect{X: 48, Y: 0, W: 1872, H: 1080},
			want:     Rect{X: 52, Y: 656, W: 320, H: 420},
		},
		{
			name:     "no anchor fallback right edge",
			anchor:   TrayAnchor{FallbackEdge: TrayEdgeRight},
			size:     Size{W: 320, H: 420},
			workArea: Rect{X: 0, Y: 0, W: 1872, H: 1080},
			want:     Rect{X: 1548, Y: 656, W: 320, H: 420},
		},
		{
			name:     "far offscreen anchor falls back to edge",
			anchor:   TrayAnchor{Rect: Rect{X: 5000, Y: 5000, W: 24, H: 24}, FallbackEdge: TrayEdgeTop},
			size:     Size{W: 320, H: 420},
			workArea: Rect{X: 0, Y: 25, W: 1920, H: 1055},
			want:     Rect{X: 1596, Y: 29, W: 320, H: 420},
		},
		{
			name:     "non-finite point and gap degrade safely",
			anchor:   TrayAnchor{HasPoint: true, X: nan, Y: inf, Gap: nan, FallbackEdge: TrayEdgeTop},
			size:     Size{W: 320, H: 420},
			workArea: Rect{X: 0, Y: 25, W: 1920, H: 1055},
			want:     Rect{X: 1596, Y: 29, W: 320, H: 420},
		},
		{
			name:     "panel larger than workArea clamped to workArea dimensions",
			anchor:   TrayAnchor{Rect: Rect{X: 300, Y: 0, W: 24, H: 25}},
			size:     Size{W: 800, H: 900},
			workArea: Rect{X: 10, Y: 25, W: 500, H: 400},
			want:     Rect{X: 10, Y: 25, W: 500, H: 400},
		},
		{
			name:     "empty workArea returns clamped non-negative size",
			anchor:   TrayAnchor{Rect: Rect{X: 100, Y: 10, W: 24, H: 24}},
			size:     Size{W: 320, H: 420},
			workArea: Rect{X: 10, Y: 20, W: 0, H: 0},
			want:     Rect{X: 10, Y: 20, W: 320, H: 420},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := ClampTrayPanelRect(tc.anchor, tc.size, tc.workArea)
			if got != tc.want {
				t.Fatalf("ClampTrayPanelRect() = %+v, want %+v", got, tc.want)
			}
			if !tc.workArea.Empty() {
				wa := tc.workArea
				if got.X < wa.X || got.Y < wa.Y || got.X+got.W > wa.X+wa.W || got.Y+got.H > wa.Y+wa.H {
					t.Fatalf("result %+v escaped workArea %+v", got, wa)
				}
			}
		})
	}
}
