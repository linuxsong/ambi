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

func TestOverlayInteractZeroAllocs(t *testing.T) {
	itemStyle := NewStyle().Width(100).Height(36).Background(RGB(0x222222)).Build()
	trigRef, itemRef := NewRef(), NewRef()
	dismissHits := 0
	rootEl := Column(
		RovingGroup(RovingOptions{}, Column(
			Div().Ref(trigRef).Focusable(true).Style(itemStyle),
			Div().Focusable(true).Style(itemStyle),
		)),
		Div().Focusable(true).Style(itemStyle),
		Overlay(OverlaySpec{
			AnchorRef:             trigRef,
			TriggerRef:            trigRef,
			Placement:             OverlayBelow,
			Gap:                   4,
			DismissOnOutsideClick: true,
			ConsumeOutsideClick:   true,
			DismissOnEscape:       true,
			FocusOnOpen:           true,
			RestoreFocus:          true,
			OnDismiss: func(*Cx) {
				dismissHits++
			},
			Content: func(*Cx) Element {
				return Div().Ref(itemRef).Focusable(true).Style(itemStyle)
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
	w := hc.win
	tree := w.pipeline.tree

	// Warm all steady-state scratch slices and hover/focus buffers.
	var tabBuf [32]NodeID
	_ = collectAllTabStops(tree, tree.rootNode(), tabBuf[:0])
	ptInside := Point{X: 40, Y: 55}
	ptOutside := Point{X: 300, Y: 250}
	w.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: ptInside})
	w.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: ptInside})
	w.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: ptInside})
	w.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: ptOutside})
	w.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: Point{X: 310, Y: 250}})
	w.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 310, Y: 250}})
	w.sendKey(KeyEvent{Key: KeyEscape})
	w.sendKey(KeyEvent{Key: KeyEscape, Repeat: true})
	hc.Frame()

	// 1. Steady-state semantic Tab order collection with active overlay + RovingGroup.
	tabAllocs := testing.AllocsPerRun(100, func() {
		stops := collectAllTabStops(tree, tree.rootNode(), tabBuf[:0])
		if len(stops) != 3 {
			t.Fatalf("tab stops len = %d, want 3", len(stops))
		}
	})
	if tabAllocs != 0 {
		t.Fatalf("collectAllTabStops with active overlay allocated %v allocs/op, want 0", tabAllocs)
	}

	// 2. Steady-state inside overlay click + outside consumed click + move + release.
	dismissHits = 0
	ptrAllocs := testing.AllocsPerRun(100, func() {
		before := dismissHits
		w.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: ptInside})
		w.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: ptInside})
		w.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: ptOutside})
		w.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: Point{X: 310, Y: 250}})
		w.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 310, Y: 250}})
		if dismissHits != before+1 {
			t.Fatalf("outside click dismissHits = %d, want %d", dismissHits, before+1)
		}
	})
	if ptrAllocs != 0 {
		t.Fatalf("overlay outside/inside pointer interaction allocated %v allocs/op, want 0", ptrAllocs)
	}

	// 3. Steady-state L3.5 Escape + Repeat interception.
	dismissHits = 0
	keyAllocs := testing.AllocsPerRun(100, func() {
		before := dismissHits
		w.sendKey(KeyEvent{Key: KeyEscape})
		if dismissHits != before+1 {
			t.Fatalf("Escape dismissHits = %d, want %d", dismissHits, before+1)
		}
		w.sendKey(KeyEvent{Key: KeyEscape, Repeat: true})
		if dismissHits != before+1 {
			t.Fatalf("Escape Repeat changed dismissHits to %d, want %d", dismissHits, before+1)
		}
	})
	if keyAllocs != 0 {
		t.Fatalf("overlay Escape + Repeat dispatch allocated %v allocs/op, want 0", keyAllocs)
	}
}
