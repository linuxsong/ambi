//go:build !ambi_dev && !race

package core

import (
	"testing"

	"github.com/linuxsong/ambi/internal/corebridge"
)

func TestOverlayActiveHoverZeroAllocs(t *testing.T) {
	hoverStyle := NewStyle().Width(100).Height(36).Background(RGB(0x222222)).
		Hover(NewStyle().Background(RGB(0x4488cc)).Build()).
		Build()
	btnRef := NewRef()
	rootEl := Column(
		Div().Ref(btnRef).Style(hoverStyle),
		Div().Style(hoverStyle),
		Overlay(OverlaySpec{
			AnchorRef: btnRef,
			Placement: OverlayBelow,
			Gap:       4,
			Content: func(*Cx) Element {
				return Div().Style(hoverStyle).ID("ov-hover-panel")
			},
		}),
	)
	hc := newHeadlessCore(corebridge.HeadlessConfig{
		Root:                 rootEl,
		Width:                400,
		Height:               300,
		Scale:                1,
		ManualClock:          true,
		VerifyIncremental:    false,
		VerifyIncrementalSet: true,
	})
	defer hc.Close()
	pipe := hc.win.pipeline

	// Warm both main and overlay hover chains and double-buffered scenes.
	ptMain := Point{X: 50, Y: 18}
	ptOverlay := Point{X: 50, Y: 58}
	hc.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: ptMain})
	pipe.runFrame()
	hc.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: ptOverlay})
	pipe.runFrame()
	hc.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: ptMain})
	pipe.runFrame()

	rendersBefore := pipe.counters.Renders
	layoutsBefore := pipe.counters.Layouts
	toOverlay := false
	allocs := testing.AllocsPerRun(100, func() {
		prevPaints := pipe.counters.Paints
		toOverlay = !toOverlay
		pt := ptMain
		if toOverlay {
			pt = ptOverlay
		}
		hc.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: pt})
		pipe.runFrame()
		if pipe.counters.Paints != prevPaints+1 {
			t.Fatalf("overlay hover switch Paints = %d, want %d", pipe.counters.Paints, prevPaints+1)
		}
	})
	if allocs != 0 {
		t.Fatalf("active overlay hover switch allocated %v allocs/op, want 0", allocs)
	}
	if pipe.counters.Renders != rendersBefore {
		t.Fatalf("Renders advanced during overlay hover switch: %d -> %d", rendersBefore, pipe.counters.Renders)
	}
	if pipe.counters.Layouts != layoutsBefore {
		t.Fatalf("Layouts advanced during overlay hover switch: %d -> %d", layoutsBefore, pipe.counters.Layouts)
	}
}
