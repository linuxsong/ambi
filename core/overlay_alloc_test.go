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

func TestOverlayTopPreserveFocusZeroAllocs(t *testing.T) {
	backgroundRef, preserveRef := NewRef(), NewRef()
	topPosition, preservePosition := Point{X: 20, Y: 80}, Point{X: 180, Y: 80}
	clicks := 0
	hc := newHeadlessCore(corebridge.HeadlessConfig{
		Root: Column(
			Div().Ref(backgroundRef).Focusable(true).Style(NewStyle().Width(80).Height(30).Build()),
			Overlay(OverlaySpec{Position: &topPosition, Layer: OverlayLayerTop, Content: func(*Cx) Element {
				return Div().Style(NewStyle().Width(80).Height(30).Build())
			}}),
			Overlay(OverlaySpec{Position: &preservePosition, PreserveFocus: true, Content: func(*Cx) Element {
				return Div().Ref(preserveRef).Focusable(true).OnClick(func(*Cx) { clicks++ }).
					Style(NewStyle().Width(80).Height(30).Build())
			}}),
		),
		Width: 400, Height: 300, Scale: 1, ManualClock: true,
		VerifyIncremental: false, VerifyIncrementalSet: true,
	})
	defer hc.Close()
	w := hc.win
	w.setPendingFocus(pendingFocusIntent{kind: focusIntentNode, source: focusSourceProgrammatic, nodeID: backgroundRef.NodeID()})
	hc.Frame()
	tree := w.pipeline.tree
	preserveNode := tree.arena.resolve(preserveRef.NodeID())
	at := corePre2BCenter(preserveNode)
	corePre2BClick(hc, at)
	if w.focus.nodeID != backgroundRef.NodeID() || clicks != 1 {
		t.Fatalf("warm preserve click focus=%d clicks=%d", w.focus.nodeID, clicks)
	}
	var lifoBuf [maxActiveOverlays]NodeID
	_ = collectActiveOverlaysLIFO(tree, &lifoBuf)
	_ = w.input.planOutsideClickDismiss(tree, PointerEvent{Button: PointerButtonPrimary, Position: at}, 0, 1)

	allocs := testing.AllocsPerRun(100, func() {
		corePre2BClick(hc, at)
		_ = collectActiveOverlaysLIFO(tree, &lifoBuf)
		_ = w.input.planOutsideClickDismiss(tree, PointerEvent{Button: PointerButtonPrimary, Position: at}, 0, 1)
		_ = enclosingActiveTopOverlay(preserveNode)
		_, _ = focusExclusionSources(preserveNode)
		_ = nodeEligibleForActivation(tree, preserveNode, activationFocusRef)
	})
	if allocs != 0 {
		t.Fatalf("top/preserve steady paths allocated %v allocs/op, want 0", allocs)
	}
	if w.focus.nodeID != backgroundRef.NodeID() {
		t.Fatalf("preserve steady clicks moved focus to %d", w.focus.nodeID)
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

func TestOverlayModalZeroAllocs(t *testing.T) {
	hoverStyle := NewStyle().Width(120).Height(40).Background(RGB(0x222222)).
		Hover(NewStyle().Background(RGB(0x4488cc)).Build()).
		Build()
	bgStyle := NewStyle().Width(100).Height(36).Background(RGB(0x111111)).Build()
	app := NewApp()
	bgAct := NewAction("modal.alloc.bg_action", Interact)
	bgActHits := 0
	app.RegisterActions(bgAct)
	app.On(bgAct.Handle(func(*Cx) error {
		bgActHits++
		return nil
	}))
	_ = app.BindKeys(Keystroke{Key: KeyF2}.Bind(bgAct))

	dismissHits := 0
	modalItemRef := NewRef()
	rootEl := Column(
		Div().Focusable(true).Style(bgStyle),
		Overlay(OverlaySpec{
			Modal:                 true,
			Scrim:                 true,
			DismissOnOutsideClick: true,
			ConsumeOutsideClick:   true,
			FocusOnOpen:           true,
			RestoreFocus:          true,
			OnDismiss: func(*Cx) {
				dismissHits++
			},
			Content: func(*Cx) Element {
				return Column(
					Div().Ref(modalItemRef).Focusable(true).Style(hoverStyle).ID("modal-item-1"),
					Div().Focusable(true).Style(hoverStyle).ID("modal-item-2"),
				)
			},
		}),
	)
	hc := newHeadlessCore(corebridge.HeadlessConfig{
		App:                  app,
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
	pipe := w.pipeline

	item1, err := hc.Inspect("modal-item-1")
	if err != nil {
		t.Fatalf("Inspect(modal-item-1): %v", err)
	}
	item2, err := hc.Inspect("modal-item-2")
	if err != nil {
		t.Fatalf("Inspect(modal-item-2): %v", err)
	}
	pt1 := Point{X: item1.Bounds.X + item1.Bounds.Width/2, Y: item1.Bounds.Y + item1.Bounds.Height/2}
	pt2 := Point{X: item2.Bounds.X + item2.Bounds.Width/2, Y: item2.Bounds.Y + item2.Bounds.Height/2}
	ptScrim := Point{X: 10, Y: 10}

	// Warm hover, scrim click, blocked L4 key, and resize fast-path centering buffers.
	w.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: pt1})
	pipe.runFrame()
	w.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: pt2})
	pipe.runFrame()
	w.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: ptScrim})
	w.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: ptScrim})
	w.sendKey(KeyEvent{Key: KeyF2})
	hc.Resize(420, 320, 1)
	hc.Resize(400, 300, 1)

	// 1. Hover movement inside active centered modal.
	toSecond := false
	hoverAllocs := testing.AllocsPerRun(100, func() {
		prevPaints := pipe.counters.Paints
		toSecond = !toSecond
		pt := pt1
		if toSecond {
			pt = pt2
		}
		w.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: pt})
		pipe.runFrame()
		if pipe.counters.Paints != prevPaints+1 {
			t.Fatalf("modal hover Paints = %d, want %d", pipe.counters.Paints, prevPaints+1)
		}
	})
	if hoverAllocs != 0 {
		t.Fatalf("active modal hover switch allocated %v allocs/op, want 0", hoverAllocs)
	}

	// 2. Clicking modal scrim (consumed outside) + blocked L4 key.
	dismissHits = 0
	interactAllocs := testing.AllocsPerRun(100, func() {
		before := dismissHits
		w.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: ptScrim})
		w.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: ptScrim})
		w.sendKey(KeyEvent{Key: KeyF2})
		if dismissHits != before+1 {
			t.Fatalf("scrim click dismissHits = %d, want %d", dismissHits, before+1)
		}
		if bgActHits != 0 {
			t.Fatalf("blocked background L4 action fired %d times", bgActHits)
		}
	})
	if interactAllocs != 0 {
		t.Fatalf("active modal scrim click + blocked L4 key allocated %v allocs/op, want 0", interactAllocs)
	}

	// 3. Viewport resize fast-path re-centering of active centered modal (Style + Layout + OverlayFastPath + Summary + Paint).
	// Phase 4b semantic export is excluded here because M1.5-a11y intentionally allocates a fresh immutable
	// SemanticTree snapshot whenever viewport/node bounds change.
	wide := false
	baseTheme := app.Theme()
	baseDir := pipe.tree.effectiveLayoutDir()
	resizeAllocs := testing.AllocsPerRun(100, func() {
		prevLayouts := pipe.counters.Layouts
		prevPaints := pipe.counters.Paints
		wide = !wide
		if wide {
			pipe.viewWidth = 440
			pipe.viewHeight = 320
		} else {
			pipe.viewWidth = 400
			pipe.viewHeight = 300
		}
		st := presentRestartState{
			vpChanged: true,
			width:     pipe.viewWidth,
			height:    pipe.viewHeight,
			scale:     1,
			baseTheme: baseTheme,
			baseDir:   baseDir,
		}
		pipe.runPresentStagesWithRestart(&st)
		// Viewport resize runs 1 main-tree layout + 1 active centered modal layout (M1.4b-1 counts overlay layouts).
		if pipe.counters.Layouts != prevLayouts+2 {
			t.Fatalf("modal resize Layouts = %d, want %d", pipe.counters.Layouts, prevLayouts+2)
		}
		if pipe.counters.Paints != prevPaints+1 {
			t.Fatalf("modal resize Paints = %d, want %d", pipe.counters.Paints, prevPaints+1)
		}
	})
	if resizeAllocs != 0 {
		t.Fatalf("active centered modal resize fast path allocated %v allocs/op, want 0", resizeAllocs)
	}
}
