//go:build !ambi_dev && !race

package core

import (
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/corebridge"
)

func TestPaintBindingsSteadyFrameZeroAllocs(t *testing.T) {
	app := NewApp()
	tree := newTreeStore(app)
	pipe := newFramePipeline(tree, nil)
	bg := NewState(RGB(0x112233))
	alt := RGB(0x445566)
	base := RGB(0x112233)
	rootEl := Div().Style(NewStyle().Width(100).Height(40).Build()).Paint(PaintBindings{
		Background: bg,
	})

	// Warm both double-buffered scenes and subscription backing storage.
	pipe.runSyncFrame(rootEl, 400, 300, 1)
	bg.Set(alt)
	pipe.runSyncFrame(rootEl, 400, 300, 1)
	bg.Set(base)
	pipe.runSyncFrame(rootEl, 400, 300, 1)

	rendersBefore := pipe.counters.Renders
	layoutsBefore := pipe.counters.Layouts
	paintsBefore := pipe.counters.Paints
	wantAlt := toSceneColor(alt.Resolve(app.Theme()))
	wantBase := toSceneColor(base.Resolve(app.Theme()))
	toggle := false
	allocs := testing.AllocsPerRun(100, func() {
		prevPaints := pipe.counters.Paints
		toggle = !toggle
		want := wantBase
		if toggle {
			bg.Set(alt)
			want = wantAlt
		} else {
			bg.Set(base)
		}
		pipe.runSyncFrame(rootEl, 400, 300, 1)
		if pipe.counters.Paints != prevPaints+1 {
			t.Fatalf("Paints did not advance by 1: %d -> %d", prevPaints, pipe.counters.Paints)
		}
		if got := pipe.render.presentedScene().Quads[0].Fill; got != want {
			t.Fatalf("PaintBindings fill = %+v, want %+v", got, want)
		}
	})
	if allocs != 0 {
		t.Fatalf("PaintBindings paint-only frame allocated %v allocs/op, want 0", allocs)
	}
	if pipe.counters.Renders != rendersBefore {
		t.Fatalf("Renders incremented during paint-only frame: %d -> %d", rendersBefore, pipe.counters.Renders)
	}
	if pipe.counters.Layouts != layoutsBefore {
		t.Fatalf("Layouts incremented during paint-only frame: %d -> %d", layoutsBefore, pipe.counters.Layouts)
	}
	if pipe.counters.Paints <= paintsBefore {
		t.Fatalf("expected Paints to advance during PaintBindings updates: %d -> %d", paintsBefore, pipe.counters.Paints)
	}
}

func TestHoverPaintOnlyZeroAllocs(t *testing.T) {
	app := NewApp()
	tree := newTreeStore(app)
	pipe := newFramePipeline(tree, nil)
	hoverStyle := NewStyle().Width(120).Height(36).Background(RGB(0x202020)).
		Hover(NewStyle().Background(RGB(0x804020)).Build()).
		Build()
	rootEl := Div().Style(hoverStyle)

	// Warm both scene buffers and lazy dynamicStyleCold allocation.
	pipe.runSyncFrame(rootEl, 400, 300, 1)
	root := tree.rootNode()
	root.flags |= flagHasHover
	tree.markDirty(root, dirtyStyle)
	pipe.runSyncFrame(rootEl, 400, 300, 1)
	root.flags &^= flagHasHover
	tree.markDirty(root, dirtyStyle)
	pipe.runSyncFrame(rootEl, 400, 300, 1)

	rendersBefore := pipe.counters.Renders
	layoutsBefore := pipe.counters.Layouts
	paintsBefore := pipe.counters.Paints
	wantBase := toSceneColor(RGB(0x202020).Resolve(app.Theme()))
	wantHover := toSceneColor(RGB(0x804020).Resolve(app.Theme()))
	hovered := false
	allocs := testing.AllocsPerRun(100, func() {
		prevPaints := pipe.counters.Paints
		hovered = !hovered
		want := wantBase
		if hovered {
			root.flags |= flagHasHover
			want = wantHover
		} else {
			root.flags &^= flagHasHover
		}
		tree.markDirty(root, dirtyStyle)
		pipe.runSyncFrame(rootEl, 400, 300, 1)
		if pipe.counters.Paints != prevPaints+1 {
			t.Fatalf("hover Paints did not advance by 1: %d -> %d", prevPaints, pipe.counters.Paints)
		}
		if got := pipe.render.presentedScene().Quads[0].Fill; got != want {
			t.Fatalf("hover fill = %+v, want %+v", got, want)
		}
	})
	if allocs != 0 {
		t.Fatalf("hover paint-only toggle allocated %v allocs/op, want 0", allocs)
	}
	if pipe.counters.Renders != rendersBefore {
		t.Fatalf("Renders incremented during hover toggle: %d -> %d", rendersBefore, pipe.counters.Renders)
	}
	if pipe.counters.Layouts != layoutsBefore {
		t.Fatalf("Layouts incremented during hover toggle: %d -> %d", layoutsBefore, pipe.counters.Layouts)
	}
	if pipe.counters.Paints <= paintsBefore {
		t.Fatalf("expected Paints to advance during hover toggle: %d -> %d", paintsBefore, pipe.counters.Paints)
	}
}

func TestPointerMoveHoverSwitchZeroAllocs(t *testing.T) {
	hoverStyle := NewStyle().Width(100).Height(40).Background(RGB(0x202020)).
		Hover(NewStyle().Background(RGB(0x804020)).Build()).
		Build()
	rootEl := Row(
		Div().Style(hoverStyle),
		Div().Style(hoverStyle),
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
	ptA := Point{X: 50, Y: 20}
	ptB := Point{X: 150, Y: 20}

	// Warm hover chains, both double-buffered scenes, and lazy dynamicStyleCold storage.
	hc.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: ptA})
	pipe.runFrame()
	hc.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: ptB})
	pipe.runFrame()
	hc.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: ptA})
	pipe.runFrame()

	rendersBefore := pipe.counters.Renders
	layoutsBefore := pipe.counters.Layouts
	paintsBefore := pipe.counters.Paints
	toB := false
	allocs := testing.AllocsPerRun(100, func() {
		prevPaints := pipe.counters.Paints
		toB = !toB
		pt := ptA
		if toB {
			pt = ptB
		}
		hc.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: pt})
		pipe.runFrame()
		if pipe.counters.Paints != prevPaints+1 {
			t.Fatalf("hover switch Paints did not advance by 1: %d -> %d", prevPaints, pipe.counters.Paints)
		}
	})
	if allocs != 0 {
		t.Fatalf("PointerMove + runFrame cross-node hover switch allocated %v allocs/op, want 0", allocs)
	}
	if pipe.counters.Renders != rendersBefore {
		t.Fatalf("Renders incremented during hover switch: %d -> %d", rendersBefore, pipe.counters.Renders)
	}
	if pipe.counters.Layouts != layoutsBefore {
		t.Fatalf("Layouts incremented during hover switch: %d -> %d", layoutsBefore, pipe.counters.Layouts)
	}
	if pipe.counters.Paints <= paintsBefore {
		t.Fatalf("expected Paints to advance during hover switch: %d -> %d", paintsBefore, pipe.counters.Paints)
	}
}

type allocClockColorSource struct {
	c0, c1 Color
}

func (s *allocClockColorSource) isNilSource() bool { return s == nil }

func (s *allocClockColorSource) readSource(fc FrameClock) Color {
	fc.stillMoving()
	if (fc.frameTime().UnixMilli()/16)%2 == 0 {
		return s.c0
	}
	return s.c1
}

func TestTimingChainingZeroAllocs(t *testing.T) {
	var sink Timing
	allocs := testing.AllocsPerRun(100, func() {
		sink = Timing{}.Duration(200 * time.Millisecond).Delay(16 * time.Millisecond).Ease(EaseInOut)
	})
	if allocs != 0 {
		t.Fatalf("Timing chaining allocated %v allocs/op, want 0", allocs)
	}
	if sink == (Timing{}) {
		t.Fatal("unexpected zero Timing")
	}
}

func TestPaintBindingsAnimationAdvanceZeroAllocs(t *testing.T) {
	src := &allocClockColorSource{
		c0: RGB(0x112233),
		c1: RGB(0x445566),
	}
	rootEl := Div().Style(NewStyle().Width(100).Height(40).Build()).Paint(PaintBindings{
		Background: src,
	})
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

	// Warm double-buffered scenes, anim maps, and paintSub storage.
	hc.Advance(16 * time.Millisecond)
	hc.Advance(16 * time.Millisecond)
	hc.Advance(16 * time.Millisecond)
	if !hc.Animating() {
		t.Fatal("expected Animating() == true while PaintBindings source calls stillMoving()")
	}

	rendersBefore := pipe.counters.Renders
	layoutsBefore := pipe.counters.Layouts
	paintsBefore := pipe.counters.Paints
	wantC0 := toSceneColor(src.c0.Resolve(hc.app.Theme()))
	wantC1 := toSceneColor(src.c1.Resolve(hc.app.Theme()))

	allocs := testing.AllocsPerRun(100, func() {
		prevPaints := pipe.counters.Paints
		hc.Advance(16 * time.Millisecond)
		if pipe.counters.Paints != prevPaints+1 {
			t.Fatalf("Paints did not advance by 1: %d -> %d", prevPaints, pipe.counters.Paints)
		}
		want := wantC0
		if (pipe.now.UnixMilli()/16)%2 != 0 {
			want = wantC1
		}
		if got := pipe.render.presentedScene().Quads[0].Fill; got != want {
			t.Fatalf("animated PaintBindings fill = %+v, want %+v", got, want)
		}
	})
	if allocs != 0 {
		t.Fatalf("PaintBindings animation Advance allocated %v allocs/op, want 0", allocs)
	}
	if pipe.counters.Renders != rendersBefore {
		t.Fatalf("Renders incremented during PaintBindings animation: %d -> %d", rendersBefore, pipe.counters.Renders)
	}
	if pipe.counters.Layouts != layoutsBefore {
		t.Fatalf("Layouts incremented during PaintBindings animation: %d -> %d", layoutsBefore, pipe.counters.Layouts)
	}
	if pipe.counters.Paints <= paintsBefore {
		t.Fatalf("expected Paints to advance during animation: %d -> %d", paintsBefore, pipe.counters.Paints)
	}
}

func TestCanvasShapeColorZeroAllocs(t *testing.T) {
	app := NewApp()
	tree := newTreeStore(app)
	pipe := newFramePipeline(tree, nil)
	c1 := RGB(0x224466)
	c2 := RGB(0x664422)
	c3 := RGB(0x228844)
	rootEl := Canvas(func(p *Painter) {
		p.FillRect(4, 4, 40, 20, c1)
		p.FillRoundedRect(50, 4, 40, 20, 4, c2)
		p.FillCircle(110, 14, 10, c3)
		p.StrokeRect(4, 32, 40, 20, Stroke{Width: 2}, c1)
		p.StrokeRoundedRect(50, 32, 40, 20, 4, Stroke{Width: 2}, c2)
		p.StrokeCircle(110, 42, 10, Stroke{Width: 2}, c3)
		p.StrokeLine(4, 60, 80, 60, Stroke{Width: 2, Cap: CapRound}, c1)
	}).Style(NewStyle().Width(200).Height(100).Build())

	// Warm both double-buffered scenes and Canvas backing storage.
	pipe.runSyncFrame(rootEl, 240, 140, 1)
	pipe.render.visualStale = true
	pipe.runSyncFrame(rootEl, 240, 140, 1)
	pipe.render.visualStale = true
	pipe.runSyncFrame(rootEl, 240, 140, 1)

	rendersBefore := pipe.counters.Renders
	layoutsBefore := pipe.counters.Layouts
	allocs := testing.AllocsPerRun(100, func() {
		prevPaints := pipe.counters.Paints
		pipe.render.visualStale = true
		pipe.runSyncFrame(rootEl, 240, 140, 1)
		if pipe.counters.Paints != prevPaints+1 {
			t.Fatalf("Paints did not advance: %d -> %d", prevPaints, pipe.counters.Paints)
		}
		if len(pipe.render.presentedScene().Quads) != 7 {
			t.Fatalf("expected 7 Quad fast-path primitives, got %d", len(pipe.render.presentedScene().Quads))
		}
	})
	if allocs != 0 {
		t.Fatalf("Canvas shape+Color repaint allocated %v allocs/op, want 0", allocs)
	}
	if pipe.counters.Renders != rendersBefore || pipe.counters.Layouts != layoutsBefore {
		t.Fatalf("unexpected render/layout during Canvas shape repaint: R %d->%d L %d->%d",
			rendersBefore, pipe.counters.Renders, layoutsBefore, pipe.counters.Layouts)
	}
}

func TestCanvasStateRepaintZeroAllocs(t *testing.T) {
	app := NewApp()
	tree := newTreeStore(app)
	pipe := newFramePipeline(tree, nil)
	colState := NewState(RGB(0x113355))
	cA := RGB(0x113355)
	cB := RGB(0x553311)
	rootEl := Canvas(func(p *Painter) {
		p.FillRect(8, 8, 60, 30, colState.Get(p))
	}).Style(NewStyle().Width(120).Height(80).Build())

	// Warm both double-buffered scenes, subscriber storage, and drawnCanvasIDs maps.
	pipe.runSyncFrame(rootEl, 200, 120, 1)
	colState.Set(cB)
	pipe.runSyncFrame(rootEl, 200, 120, 1)
	colState.Set(cA)
	pipe.runSyncFrame(rootEl, 200, 120, 1)

	rendersBefore := pipe.counters.Renders
	layoutsBefore := pipe.counters.Layouts
	wantA := toSceneColor(cA.Resolve(app.Theme()))
	wantB := toSceneColor(cB.Resolve(app.Theme()))
	toggle := false
	allocs := testing.AllocsPerRun(100, func() {
		prevPaints := pipe.counters.Paints
		toggle = !toggle
		want := wantA
		if toggle {
			colState.Set(cB)
			want = wantB
		} else {
			colState.Set(cA)
		}
		pipe.runSyncFrame(rootEl, 200, 120, 1)
		if pipe.counters.Paints != prevPaints+1 {
			t.Fatalf("Paints did not advance: %d -> %d", prevPaints, pipe.counters.Paints)
		}
		if got := pipe.render.presentedScene().Quads[0].Fill; got != want {
			t.Fatalf("Canvas State repaint fill = %+v, want %+v", got, want)
		}
	})
	if allocs != 0 {
		t.Fatalf("Canvas State repaint allocated %v allocs/op, want 0", allocs)
	}
	if pipe.counters.Renders != rendersBefore || pipe.counters.Layouts != layoutsBefore {
		t.Fatalf("unexpected render/layout during Canvas State repaint: R %d->%d L %d->%d",
			rendersBefore, pipe.counters.Renders, layoutsBefore, pipe.counters.Layouts)
	}
}

func TestWithSemanticsHoverSwitchZeroAllocs(t *testing.T) {
	hoverStyle := NewStyle().Width(100).Height(40).Background(RGB(0x202020)).
		Hover(NewStyle().Background(RGB(0x804020)).Build()).
		Build()
	optRef := NewRef()
	rootEl := Row(
		WithSemantics(NewSemantics().Role(RoleComboBox).Label("Combo").ActiveDescendant(optRef).Build(),
			Div().ID("combo").Style(hoverStyle),
		),
		WithSemantics(NewSemantics().Role(RoleOption).Label("Opt").Build(),
			Div().ID("opt").Ref(optRef).Style(hoverStyle),
		),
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
	// Enable AX export as well to verify steady paint-only frames skip Phase 4b with 0 allocs.
	_ = hc.win.pipeline.tree.ensureAXExported()

	pipe := hc.win.pipeline
	ptA := Point{X: 50, Y: 20}
	ptB := Point{X: 150, Y: 20}
	hc.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: ptA})
	pipe.runFrame()
	hc.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: ptB})
	pipe.runFrame()
	hc.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: ptA})
	pipe.runFrame()

	rendersBefore := pipe.counters.Renders
	layoutsBefore := pipe.counters.Layouts
	paintsBefore := pipe.counters.Paints
	revBefore := pipe.tree.sem.tree.Rev()
	toB := false
	allocs := testing.AllocsPerRun(100, func() {
		prevPaints := pipe.counters.Paints
		toB = !toB
		pt := ptA
		if toB {
			pt = ptB
		}
		hc.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: pt})
		pipe.runFrame()
		if pipe.counters.Paints != prevPaints+1 {
			t.Fatalf("semantics hover Paints did not advance by 1: %d -> %d", prevPaints, pipe.counters.Paints)
		}
	})
	if allocs != 0 {
		t.Fatalf("WithSemantics + ActiveDescendant hover switch allocated %v allocs/op, want 0", allocs)
	}
	if pipe.counters.Renders != rendersBefore {
		t.Fatalf("Renders incremented during semantics hover switch: %d -> %d", rendersBefore, pipe.counters.Renders)
	}
	if pipe.counters.Layouts != layoutsBefore {
		t.Fatalf("Layouts incremented during semantics hover switch: %d -> %d", layoutsBefore, pipe.counters.Layouts)
	}
	if pipe.counters.Paints <= paintsBefore {
		t.Fatalf("expected Paints to advance during semantics hover switch: %d -> %d", paintsBefore, pipe.counters.Paints)
	}
	if pipe.tree.sem.tree.Rev() != revBefore {
		t.Fatalf("hover paint-only switch bumped SemanticTree.Rev: %d -> %d", revBefore, pipe.tree.sem.tree.Rev())
	}
}
