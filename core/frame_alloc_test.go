//go:build !ambi_dev && !race

package core

import (
	"reflect"
	"strconv"
	"testing"
	"time"
	"unsafe"

	"github.com/linuxsong/ambi/internal/corebridge"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/scene"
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

func TestRichLinkHoverSwitchZeroAllocs(t *testing.T) {
	rootEl := Rich(
		Span("Read ").Background(RGB(0xf0f4f8)).Padding(2),
		Span("Guide").Link(func(*Cx) {}).Background(RGB(0xeef5ff)).Border(1, RGB(0x4477aa)).Radius(3),
		Span(" or "),
		Span("API").Link(func(*Cx) {}).Background(RGB(0xfff4ee)).Border(1, RGB(0xaa6644)).Radius(3),
	).Style(NewStyle().Width(320).Build()).ID("alloc-rich")

	hc := newHeadlessCore(corebridge.HeadlessConfig{
		Root:                 rootEl,
		Width:                400,
		Height:               120,
		Scale:                1,
		ManualClock:          true,
		VerifyIncremental:    false,
		VerifyIncrementalSet: true,
	})
	defer hc.Close()
	pipe := hc.win.pipeline
	tree := pipe.tree
	lkA := tree.arena.resolve(tree.ids.resolveByPath("alloc-rich/link0"))
	lkB := tree.arena.resolve(tree.ids.resolveByPath("alloc-rich/link1"))
	if lkA == nil || lkB == nil || len(lkA.cold.textLink.hits) == 0 || len(lkB.cold.textLink.hits) == 0 {
		t.Fatal("expected two placed links for zero-alloc hover/active test")
	}
	ptA := lkA.cold.textLink.hits[0].Center()
	ptB := lkB.cold.textLink.hits[0].Center()

	// Warm hover/press chains and both double-buffered scenes.
	hc.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: ptA})
	pipe.runFrame()
	hc.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Buttons: PointerButtonsPrimary, Position: ptA})
	pipe.runFrame()
	hc.win.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: ptA})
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
			t.Fatalf("rich link hover Paints did not advance by 1: %d -> %d", prevPaints, pipe.counters.Paints)
		}
	})
	if allocs != 0 {
		t.Fatalf("rich link hover switch allocated %v allocs/op, want 0", allocs)
	}
	if pipe.counters.Renders != rendersBefore || pipe.counters.Layouts != layoutsBefore {
		t.Fatalf("rich link hover switch caused renders/layouts: R %d->%d L %d->%d",
			rendersBefore, pipe.counters.Renders, layoutsBefore, pipe.counters.Layouts)
	}
	if pipe.counters.Paints <= paintsBefore {
		t.Fatalf("expected Paints to advance: %d -> %d", paintsBefore, pipe.counters.Paints)
	}

	// Steady press/release toggle on link A must also remain 0 allocs/op.
	rendersBefore = pipe.counters.Renders
	layoutsBefore = pipe.counters.Layouts
	hc.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: ptA})
	pipe.runFrame()
	pressAllocs := testing.AllocsPerRun(100, func() {
		hc.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Buttons: PointerButtonsPrimary, Position: ptA})
		pipe.runFrame()
		hc.win.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: ptA})
		pipe.runFrame()
	})
	if pressAllocs != 0 {
		t.Fatalf("rich link press/release allocated %v allocs/op, want 0", pressAllocs)
	}
	if pipe.counters.Renders != rendersBefore || pipe.counters.Layouts != layoutsBefore {
		t.Fatalf("rich link press/release caused renders/layouts: R %d->%d L %d->%d",
			rendersBefore, pipe.counters.Renders, layoutsBefore, pipe.counters.Layouts)
	}

	// Fast-path boundary: exactly 16 boxed link runs on one line must stay 0 allocs/op on hover & press.
	spans16 := make([]TextSpan, 16)
	for i := range spans16 {
		spans16[i] = Span("L"+strconv.Itoa(i)).
			Link(func(*Cx) {}).
			Background(RGB(0xeef5ff)).
			Border(1, RGB(0x4477aa)).
			Radius(2)
	}
	hc16 := newHeadlessCore(corebridge.HeadlessConfig{
		Root:                 Rich(spans16...).Style(NewStyle().Width(900).Build()).ID("rich16"),
		Width:                960,
		Height:               120,
		Scale:                1,
		ManualClock:          true,
		VerifyIncremental:    false,
		VerifyIncrementalSet: true,
	})
	defer hc16.Close()
	pipe16 := hc16.win.pipeline
	tree16 := pipe16.tree
	lk16A := tree16.arena.resolve(tree16.ids.resolveByPath("rich16/link0"))
	lk16B := tree16.arena.resolve(tree16.ids.resolveByPath("rich16/link15"))
	if lk16A == nil || lk16B == nil || len(lk16A.cold.textLink.hits) == 0 || len(lk16B.cold.textLink.hits) == 0 {
		t.Fatal("expected 16-link boundary hits")
	}
	pt16A := lk16A.cold.textLink.hits[0].Center()
	pt16B := lk16B.cold.textLink.hits[0].Center()
	hc16.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: pt16A})
	pipe16.runFrame()
	hc16.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Buttons: PointerButtonsPrimary, Position: pt16A})
	pipe16.runFrame()
	hc16.win.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: pt16A})
	pipe16.runFrame()
	hc16.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: pt16B})
	pipe16.runFrame()
	hc16.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: pt16A})
	pipe16.runFrame()

	r16Before := pipe16.counters.Renders
	l16Before := pipe16.counters.Layouts
	flip16 := false
	hoverAllocs16 := testing.AllocsPerRun(100, func() {
		prevPaints := pipe16.counters.Paints
		flip16 = !flip16
		pt := pt16A
		if flip16 {
			pt = pt16B
		}
		hc16.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: pt})
		pipe16.runFrame()
		if pipe16.counters.Paints != prevPaints+1 {
			t.Fatalf("16-boxed-link hover Paints did not advance by 1: %d -> %d", prevPaints, pipe16.counters.Paints)
		}
	})
	if hoverAllocs16 != 0 {
		t.Fatalf("16-boxed-link hover switch allocated %v allocs/op, want 0", hoverAllocs16)
	}
	if pipe16.counters.Renders != r16Before || pipe16.counters.Layouts != l16Before {
		t.Fatalf("16-boxed-link hover switch caused renders/layouts: R %d->%d L %d->%d",
			r16Before, pipe16.counters.Renders, l16Before, pipe16.counters.Layouts)
	}

	// Steady press/release on already-focused link 0 among 16 boxed link runs must also stay 0 allocs/op.
	hc16.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: pt16A})
	pipe16.runFrame()
	hc16.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Buttons: PointerButtonsPrimary, Position: pt16A})
	pipe16.runFrame()
	hc16.win.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: pt16A})
	pipe16.runFrame()
	r16Before = pipe16.counters.Renders
	l16Before = pipe16.counters.Layouts
	pressAllocs16 := testing.AllocsPerRun(100, func() {
		hc16.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Buttons: PointerButtonsPrimary, Position: pt16A})
		pipe16.runFrame()
		hc16.win.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: pt16A})
		pipe16.runFrame()
	})
	if pressAllocs16 != 0 {
		t.Fatalf("16-boxed-link press/release allocated %v allocs/op, want 0", pressAllocs16)
	}
	if pipe16.counters.Renders != r16Before || pipe16.counters.Layouts != l16Before {
		t.Fatalf("16-boxed-link press/release caused renders/layouts: R %d->%d L %d->%d",
			r16Before, pipe16.counters.Renders, l16Before, pipe16.counters.Layouts)
	}

	// Slow-path boundary (17 boxed link runs): overflows 16-entry inline buffers cleanly and hits link 16.
	clicks17 := 0
	spans17 := make([]TextSpan, 17)
	for i := range spans17 {
		idx := i
		spans17[i] = Span("S"+strconv.Itoa(i)).
			Link(func(*Cx) {
				if idx == 16 {
					clicks17++
				}
			}).
			Background(RGB(0xf5f5ff)).
			Border(1, RGB(0x4455aa))
	}
	hc17 := newHeadlessCore(corebridge.HeadlessConfig{
		Root:                 Rich(spans17...).Style(NewStyle().Width(960).Build()).ID("rich17"),
		Width:                1020,
		Height:               120,
		Scale:                1,
		ManualClock:          true,
		VerifyIncremental:    false,
		VerifyIncrementalSet: true,
	})
	defer hc17.Close()
	tree17 := hc17.win.pipeline.tree
	lk17Last := tree17.arena.resolve(tree17.ids.resolveByPath("rich17/link16"))
	if lk17Last == nil || len(lk17Last.cold.textLink.hits) == 0 {
		t.Fatal("expected 17th link (slow path) placed with valid hit rect")
	}
	pt17 := lk17Last.cold.textLink.hits[0].Center()
	if hit := hitTestTree(tree17, pt17); hit != lk17Last {
		t.Fatalf("17th link hit-test got %+v, want %+v", hit, lk17Last)
	}
	hc17.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: pt17})
	hc17.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Buttons: PointerButtonsPrimary, Position: pt17})
	hc17.win.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: pt17})
	hc17.win.pipeline.runFrame()
	if clicks17 != 1 {
		t.Fatalf("17th link slow-path click = %d, want 1", clicks17)
	}
}

func TestPlainTextSteadyZeroRegression(t *testing.T) {
	col := NewState(RGB(0x111111))
	alt := RGB(0x445566)
	base := RGB(0x111111)
	rootEl := Text("plain steady text").Style(NewStyle().Width(200).Build()).Paint(PaintBindings{TextColor: col})

	hc := newHeadlessCore(corebridge.HeadlessConfig{
		Root:                 rootEl,
		Width:                300,
		Height:               100,
		Scale:                1,
		ManualClock:          true,
		VerifyIncremental:    false,
		VerifyIncrementalSet: true,
	})
	defer hc.Close()
	pipe := hc.win.pipeline
	root := pipe.tree.rootNode()
	if root.cold.text.rich != nil || len(root.children) != 0 {
		t.Fatal("plain Text must keep textCold.rich == nil and 0 children")
	}

	col.Set(alt)
	pipe.runFrame()
	col.Set(base)
	pipe.runFrame()

	rendersBefore := pipe.counters.Renders
	layoutsBefore := pipe.counters.Layouts
	toggle := false
	allocs := testing.AllocsPerRun(100, func() {
		toggle = !toggle
		if toggle {
			col.Set(alt)
		} else {
			col.Set(base)
		}
		pipe.runFrame()
	})
	if allocs != 0 {
		t.Fatalf("plain Text steady color update allocated %v allocs/op, want 0", allocs)
	}
	if pipe.counters.Renders != rendersBefore || pipe.counters.Layouts != layoutsBefore {
		t.Fatalf("plain Text steady update caused renders/layouts: R %d->%d L %d->%d",
			rendersBefore, pipe.counters.Renders, layoutsBefore, pipe.counters.Layouts)
	}
}

func TestWithSemanticsRelationsHoverSwitchZeroAllocs(t *testing.T) {
	hoverStyle := NewStyle().Width(100).Height(40).Background(RGB(0x202020)).
		Hover(NewStyle().Background(RGB(0x804020)).Build()).
		Build()
	lblRef, descRef := NewRef(), NewRef()
	rootEl := Row(
		Text("Email").Ref(lblRef),
		Text("Work address").Ref(descRef),
		WithSemantics(
			NewSemantics().Role(RoleTextField).LabelledBy(lblRef).DescribedBy(descRef).Build(),
			Div().ID("field").Style(hoverStyle),
		),
		Div().ID("other").Style(hoverStyle),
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
	_ = hc.win.pipeline.tree.ensureAXExported()

	pipe := hc.win.pipeline
	ptA := Point{X: 50, Y: 20}
	ptB := Point{X: 150, Y: 20}
	hc.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: ptA})
	pipe.runFrame()
	hc.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: ptB})
	pipe.runFrame()

	toB := false
	revBefore := pipe.tree.sem.tree.Rev()
	allocs := testing.AllocsPerRun(100, func() {
		toB = !toB
		pt := ptA
		if toB {
			pt = ptB
		}
		hc.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: pt})
		pipe.runFrame()
	})
	if allocs != 0 {
		t.Fatalf("WithSemantics relations hover switch allocated %v allocs/op, want 0", allocs)
	}
	if pipe.tree.sem.tree.Rev() != revBefore {
		t.Fatalf("hover paint-only switch bumped SemanticTree.Rev: %d -> %d", revBefore, pipe.tree.sem.tree.Rev())
	}
}

func TestEvalHostRelationsAndMatchZeroAllocs(t *testing.T) {
	r1, r2, r3, r4 := NewRef(), NewRef(), NewRef(), NewRef()
	tStore := newTreeStore(NewApp())
	tStore.refs = map[*Ref]NodeID{r1: 1, r2: 2, r3: 3, r4: 4}
	host := &RenderNode{id: 10}
	spec := &semanticsSpec{
		labelledBy:  makeSemRefList([]*Ref{r1, r2, r3, r4}),
		describedBy: makeSemRefList([]*Ref{r1}),
	}
	// 1 non-empty + 3 empty text targets within cap=4 stack buffer => strict 0 allocs/op.
	relTargets := map[NodeID]resolvedRelTarget{
		1: {axID: "t1", text: "One"},
		2: {axID: "t2", text: ""},
		3: {axID: "t3", text: ""},
		4: {axID: "t4", text: ""},
	}
	// Guard paths.
	var guardOut resolvedHostRel
	evalHostRelations(tStore, nil, spec, relTargets, &guardOut)
	evalHostRelations(tStore, &RenderNode{flags: flagRedacted}, spec, relTargets, &guardOut)
	evalHostRelations(tStore, host, nil, relTargets, &guardOut)
	evalHostRelations(tStore, host, spec, nil, &guardOut)

	cached := &semNode{
		present:     semHasLabelledBy | semHasDescribedBy,
		label:       "One",
		description: "One",
		flags:       semFlagLabelFromRelation | semFlagDescFromRelation,
		rare: &semNodeRare{
			labelledByIDs:  []string{"t1", "t2", "t3", "t4"},
			describedByIDs: []string{"t1"},
		},
	}
	var rel resolvedHostRel
	allocs := testing.AllocsPerRun(200, func() {
		rel = resolvedHostRel{}
		evalHostRelations(tStore, host, spec, relTargets, &rel)
		if !semNodeRelationsMatch(cached, false, false, false, &rel) {
			t.Fatal("expected cached match")
		}
	})
	if allocs != 0 {
		t.Fatalf("evalHostRelations + semNodeRelationsMatch fast path allocated %v allocs/op, want 0", allocs)
	}
}

func TestEvalHostRelationsMultiTextAndOverflowSlowPaths(t *testing.T) {
	r1, r2, r3, r4, r5 := NewRef(), NewRef(), NewRef(), NewRef(), NewRef()
	tStore := newTreeStore(NewApp())
	tStore.refs = map[*Ref]NodeID{r1: 1, r2: 2, r3: 3, r4: 4, r5: 5}
	host := &RenderNode{id: 10}
	spec := &semanticsSpec{
		labelledBy: makeSemRefList([]*Ref{r1, r2, r3, r4, r5}),
	}
	relTargets := map[NodeID]resolvedRelTarget{
		1: {axID: "t1", text: "One"},
		2: {axID: "t2", text: "Two", private: true},
		3: {axID: "t3", text: "Three"},
		4: {axID: "t4", text: "Four"},
		5: {axID: "t5", text: "Five"},
	}
	var out resolvedHostRel
	evalHostRelations(tStore, host, spec, relTargets, &out)
	if len(out.labelledByIDs) != 5 || out.derivedLabel != "One Two Three Four Five" || !out.derivedLabelPriv {
		t.Fatalf("cap+1=5 overflow slow path wrong: ids=%v label=%q priv=%v", out.labelledByIDs, out.derivedLabel, out.derivedLabelPriv)
	}
	// Duplicate and self-referential skipping.
	specDup := &semanticsSpec{
		labelledBy: makeSemRefList([]*Ref{r1, r2}),
	}
	tStore.refs[r2] = 10 // self
	var dupOut resolvedHostRel
	evalHostRelations(tStore, host, specDup, relTargets, &dupOut)
	if len(dupOut.labelledByIDs) != 1 || dupOut.derivedLabel != "One" {
		t.Fatalf("self-skip wrong: %+v", dupOut)
	}
	// Duplicate axID mapped from two different NodeIDs.
	tStore.refs[r2] = 2
	relTargetsDup := map[NodeID]resolvedRelTarget{
		1: {axID: "same", text: "One"},
		2: {axID: "same", text: "Two"},
	}
	var dupIDOut resolvedHostRel
	evalHostRelations(tStore, host, specDup, relTargetsDup, &dupIDOut)
	if len(dupIDOut.labelledByIDs) != 1 || dupIDOut.derivedLabel != "One" {
		t.Fatalf("dup axID skip wrong: %+v", dupIDOut)
	}
}

// countingIMESink is an allocation-free imeHostSink that keeps only the latest
// published selection.
type countingIMESink struct {
	calls    int
	selStart int
}

func (s *countingIMESink) SetTextInput(ti *platform.TextInput) {
	s.calls++
	if ti != nil {
		s.selStart = ti.SelStart
	}
}

// assertPaintOnlyFrames fails unless every frame since before painted without
// re-rendering or laying out, so a 0-alloc result cannot come from idle frames.
func assertPaintOnlyFrames(t *testing.T, hc *headlessCore, before corebridge.FrameCounters, frames uint64) {
	t.Helper()
	after := hc.Counters()
	if after.Paints-before.Paints != frames || after.Renders != before.Renders || after.Layouts != before.Layouts {
		t.Fatalf("want %d paint-only frames, counters %+v -> %+v", frames, before, after)
	}
}

func TestIMEZeroAllocsSteadySyncAndComposingRepaint(t *testing.T) {
	st := NewTextFieldState("hello world")
	hc := newHeadlessCore(corebridge.HeadlessConfig{
		Root: EditableText(EditableTextSpec{
			State:      st,
			LineLimits: SingleLine(),
		}).ID("alloc_ed").Style(NewStyle().Width(240).Height(32).Build()),
		Width:                320,
		Height:               120,
		Scale:                1,
		ManualClock:          true,
		VerifyIncremental:    false,
		VerifyIncrementalSet: true,
	})
	defer hc.Close()

	nid, err := hc.win.pipeline.tree.lookupByID("alloc_ed")
	if err != nil {
		t.Fatal(err)
	}
	sink := &countingIMESink{}
	hc.win.setIMECaptureHook(sink)
	hc.Focus(uint64(nid))
	hc.SettleSync()

	// 0. A selection change published through the platform sink allocates 0 times.
	carets := [2]TextSelection{CollapsedSelection(2), CollapsedSelection(7)}
	next, calls := 0, sink.calls
	if allocs := testing.AllocsPerRun(100, func() {
		st.SetSelection(carets[next])
		next ^= 1
		hc.win.syncIMEAfterCommit()
	}); allocs != 0 {
		t.Fatalf("selection-change SetTextInput allocated %v allocs/op, want 0", allocs)
	}
	if got := sink.calls - calls; got != 101 || sink.selStart != st.PeekSelection().Focus {
		t.Fatalf("selection changes published %d times (selStart=%d), want 101 at %d", got, sink.selStart, st.PeekSelection().Focus)
	}

	hc.win.sendPreeditWithClauses("nihao", 0, 2, []platform.PreeditClause{
		{Start: 0, End: 2, Style: platform.PreeditClauseSelected},
		{Start: 2, End: 5, Style: platform.PreeditClauseRaw},
	})
	// Warm both scene buffers and caches.
	hc.Frame()
	hc.Frame()

	node := hc.win.pipeline.tree.arena.resolve(nid)
	hc.win.pipeline.tree.markDirty(node, dirtyPaint)
	hc.Frame()
	hc.win.pipeline.tree.markDirty(node, dirtyPaint)
	hc.Frame()

	// 1. Steady-state syncIMEAfterCommit allocates 0 times.
	calls = sink.calls
	if allocs := testing.AllocsPerRun(100, func() {
		hc.win.syncIMEAfterCommit()
	}); allocs != 0 {
		t.Fatalf("steady syncIMEAfterCommit allocated %v allocs/op, want 0", allocs)
	}
	if sink.calls != calls {
		t.Fatalf("steady syncIMEAfterCommit published %d redundant updates", sink.calls-calls)
	}

	// 2. Steady-state single-line composing paint-only frame allocates 0 times.
	counters := hc.Counters()
	if allocs := testing.AllocsPerRun(50, func() {
		hc.win.pipeline.tree.markDirty(node, dirtyPaint)
		hc.win.pipeline.runSyncFrame(hc.win.pipeline.rootEl, 320, 120, 1)
	}); allocs != 0 {
		t.Fatalf("steady composing repaint allocated %v allocs/op, want 0", allocs)
	}
	assertPaintOnlyFrames(t, hc, counters, 51)

	// 3. Steady-state multi-line composing repaint allocates 0 times.
	stML := NewTextFieldState("line one\nline two\nline three")
	hcML := newHeadlessCore(corebridge.HeadlessConfig{
		Root: EditableText(EditableTextSpec{
			State:      stML,
			LineLimits: MultiLine(3, 5),
		}).ID("alloc_ml").Style(NewStyle().Width(240).Height(120).Build()),
		Width:                320,
		Height:               180,
		Scale:                1,
		ManualClock:          true,
		VerifyIncremental:    false,
		VerifyIncrementalSet: true,
	})
	defer hcML.Close()
	nidML, err := hcML.win.pipeline.tree.lookupByID("alloc_ml")
	if err != nil {
		t.Fatal(err)
	}
	hcML.Focus(uint64(nidML))
	hcML.SettleSync()
	hcML.win.sendPreeditWithClauses("composing", 0, 4, []platform.PreeditClause{
		{Start: 0, End: 4, Style: platform.PreeditClauseSelected},
		{Start: 4, End: 9, Style: platform.PreeditClauseConverted},
	})
	hcML.Frame()
	nodeML := hcML.win.pipeline.tree.arena.resolve(nidML)
	hcML.win.pipeline.tree.markDirty(nodeML, dirtyPaint)
	hcML.Frame()
	hcML.win.pipeline.tree.markDirty(nodeML, dirtyPaint)
	hcML.Frame()
	counters = hcML.Counters()
	if allocs := testing.AllocsPerRun(50, func() {
		hcML.win.pipeline.tree.markDirty(nodeML, dirtyPaint)
		hcML.win.pipeline.runSyncFrame(hcML.win.pipeline.rootEl, 320, 180, 1)
	}); allocs != 0 {
		t.Fatalf("steady multi-line composing repaint allocated %v allocs/op, want 0", allocs)
	}
	assertPaintOnlyFrames(t, hcML, counters, 51)
}

// #27: TestM14fSteadyZeroAllocsAndStructLocks enforces steady-state 0 allocs/op for
// transitions, semantics early-exit, active/settled Ref/TextField/Scroll bindings,
// Animated.Value, Easing.eval, classifyStyleDiff, styleTx, publishScratch, stack
// 2-stage unmap (windowToNodeLocal), static cold==nil, and hot struct size/ptrdata/flag locks.
func TestM14fSteadyZeroAllocsAndStructLocks(t *testing.T) {
	// 1. Hot struct & enum locks (64-bit).
	if unsafe.Sizeof(uintptr(0)) == 8 {
		if got := unsafe.Sizeof(RenderNode{}); got > 176 {
			t.Fatalf("sizeof(RenderNode) = %d, want <= 176", got)
		}
		if got := typePtrData(reflect.TypeFor[RenderNode]()); got != 32 {
			t.Fatalf("ptrdata(RenderNode) = %d, want 32", got)
		}
		if got := unsafe.Sizeof(resolvedStyle{}); got != 312 {
			t.Fatalf("sizeof(resolvedStyle) = %d, want 312", got)
		}
		if got := unsafe.Sizeof(internalTimerEntry{}); got != 72 {
			t.Fatalf("sizeof(internalTimerEntry) = %d, want 72", got)
		}
	}
	if flagStylePresented != 1<<20 {
		t.Fatalf("flagStylePresented = %#x, want 1<<20", flagStylePresented)
	}
	if maxInternalTimersPerTurn != 512 || internalTimerAnimSettle != 5 {
		t.Fatalf("timer constants drift: maxInternal=%d animSettle=%d", maxInternalTimersPerTurn, internalTimerAnimSettle)
	}

	// 2. Micro-primitive 0 allocs/op: Easing.eval, classifyStyleDiff, Animated.Value, windowToNodeLocal.
	th := LightTheme()
	sA := NewStyle().Width(40).Height(20).Background(RGB(0x112233)).ScaleEffect(1.2).Build().spec.core
	sB := NewStyle().Width(40).Height(20).Background(RGB(0x445566)).ScaleEffect(1.5).Build().spec.core
	bezier := CubicBezier(0.25, 0.1, 0.25, 1.0)
	if allocs := testing.AllocsPerRun(100, func() {
		_ = bezier.eval64(0.42)
		_ = EaseInOut.eval64(0.37)
		_ = classifyStyleDiff(&sA, &sB, th)
	}); allocs != 0 {
		t.Fatalf("Easing.eval + classifyStyleDiff allocs = %v, want 0", allocs)
	}

	var anim Animated[float32]
	anim.Set(10)
	hc := newHeadlessCore(corebridge.HeadlessConfig{
		Width:                240,
		Height:               160,
		ManualClock:          true,
		VerifyIncremental:    false,
		VerifyIncrementalSet: true,
		Root: Column(
			Div().Style(NewStyle().Width(40).Height(20).Background(RGB(0x223344)).Build()), // pure static => cold == nil
			Div().ID("scaled-target").Ref(NewRef()).Style(
				NewStyle().Width(40).Height(20).Background(RGB(0x336699)).ScaleEffect(1.5).RotationEffect(0.2).Build(),
			),
			EditableText(EditableTextSpec{State: NewTextFieldState("hi")}).Style(NewStyle().Width(60).Height(20).Build()),
			ScrollView(ScrollViewSpec{
				Controller: NewScrollController(),
				Child:      Div().Style(NewStyle().Width(60).Height(120).Build()),
			}).Style(NewStyle().Width(60).Height(40).Build()),
		),
	})
	defer hc.Close()
	hc.Settle()

	tree := hc.liveTree()
	staticChild := tree.rootNode().children[0]
	if staticChild.cold != nil {
		t.Fatalf("pure static node must keep cold == nil")
	}
	scaledNode := tree.rootNode().children[1]
	cx := tree.baseCx()
	cx.now = hc.pipeline().now
	if allocs := testing.AllocsPerRun(100, func() {
		_ = anim.Value(cx)
		_, _ = windowToNodeLocal(tree, scaledNode, Point{X: 20, Y: 30})
	}); allocs != 0 {
		t.Fatalf("Animated.Value + windowToNodeLocal allocs = %v, want 0", allocs)
	}

	// 3. Steady-state mid-flight transition + active Ref/TextField/Scroll + semantics early-exit => 0 allocs/op.
	toggled := NewState(false)
	ref := NewRef()
	tf := NewTextFieldState("steady")
	sc := NewScrollController()
	hcTrans := newHeadlessCore(corebridge.HeadlessConfig{
		Width:                240,
		Height:               160,
		ManualClock:          true,
		VerifyIncremental:    false,
		VerifyIncrementalSet: true,
		Root: Func(func(cx *Cx) Element {
			bg := RGB(0x1122aa)
			if toggled.Get(cx) {
				bg = RGB(0xaa2211)
			}
			return Column(
				Div().Ref(ref).Style(
					NewStyle().Width(50).Height(25).Background(bg).
						Transition(500*time.Millisecond).Ease(Linear).Build(),
				),
				EditableText(EditableTextSpec{State: tf}).Style(NewStyle().Width(60).Height(20).Build()),
				ScrollView(ScrollViewSpec{
					Controller: sc,
					Child:      Div().Style(NewStyle().Width(60).Height(120).Build()),
				}).Style(NewStyle().Width(60).Height(40).Build()),
			)
		}),
	})
	defer hcTrans.Close()
	hcTrans.Settle()
	toggled.Set(true)
	hcTrans.Frame()
	// Warm up both double-buffered scenes + styleTx/publishScratch backing capacities.
	pipe := hcTrans.pipeline()
	for range 3 {
		pipe.now = pipe.now.Add(16 * time.Millisecond)
		hcTrans.Frame()
	}
	if allocs := testing.AllocsPerRun(20, func() {
		pipe.now = pipe.now.Add(16 * time.Millisecond)
		hcTrans.Frame()
	}); allocs != 0 {
		t.Fatalf("steady mid-transition frame with Ref/TextField/Scroll allocs = %v, want 0", allocs)
	}
}

// T29: Steady wavy underline frames and recoloring run at 0 allocs/op with 0 relayout/reshape;
// hot tier-2 (geometry released) runs at 0 allocs/op; Wavy<->Solid switch stays <= Solid<->Dashed.
func TestWavyUnderlineSteadyFrameAndRecolorZeroAllocs(t *testing.T) {
	app := NewApp()
	tree := newTreeStore(app)
	pipe := newFramePipeline(tree, nil)

	c0 := RGB(0xcc2222)
	c1 := RGB(0x2266cc)
	colState := NewState(c0)
	rootEl := Column(
		Text("Hello steady wavy").Style(NewStyle().Width(220).FontSize(14).Underline(UnderlineWavy).Build()).
			Paint(PaintBindings{TextColor: colState}),
		Rich(Span("Rich steady wavy").Underline(UnderlineWavy)).
			Style(NewStyle().Width(220).FontSize(14).Build()).
			Paint(PaintBindings{TextColor: colState}),
	)

	// Warm both double-buffered scenes, subscriptions, and wavy strip cache.
	pipe.runSyncFrame(rootEl, 320, 140, 1)
	colState.Set(c1)
	pipe.runSyncFrame(rootEl, 320, 140, 1)
	colState.Set(c0)
	pipe.runSyncFrame(rootEl, 320, 140, 1)

	scWarm := pipe.render.presentedScene()
	if len(scWarm.Masks) == 0 {
		t.Fatal("precondition failed: warmed wavy scene has 0 masks")
	}
	wantMaskCount := len(scWarm.Masks)
	wantKeys := make([]uint64, wantMaskCount)
	for i, m := range scWarm.Masks {
		wantKeys[i] = m.Key
	}
	plainNode := tree.rootNode().children[0]
	richNode := tree.rootNode().children[1]
	plainPara := plainNode.cold.text.para
	richPara := richNode.cold.text.para
	layoutsBefore := pipe.counters.Layouts
	rastersBefore := pipe.counters.PathRasterizations
	wantC0 := toSceneColor(c0.Resolve(app.Theme()))
	wantC1 := toSceneColor(c1.Resolve(app.Theme()))

	toggle := false
	allocs := testing.AllocsPerRun(100, func() {
		prevPaints := pipe.counters.Paints
		toggle = !toggle
		wantCol := wantC0
		if toggle {
			colState.Set(c1)
			wantCol = wantC1
		} else {
			colState.Set(c0)
		}
		pipe.runSyncFrame(rootEl, 320, 140, 1)
		if pipe.counters.Paints != prevPaints+1 {
			t.Fatalf("Paints did not advance: %d -> %d", prevPaints, pipe.counters.Paints)
		}
		sc := pipe.render.presentedScene()
		if len(sc.Masks) != wantMaskCount {
			t.Fatalf("mask count = %d, want %d", len(sc.Masks), wantMaskCount)
		}
		for i, m := range sc.Masks {
			if m.Key != wantKeys[i] {
				t.Fatalf("mask[%d].Key = %#x, want hot key %#x", i, m.Key, wantKeys[i])
			}
			if m.Color != wantCol {
				t.Fatalf("mask[%d].Color = %+v, want %+v", i, m.Color, wantCol)
			}
		}
	})
	if allocs != 0 {
		t.Fatalf("steady wavy recolor frame allocated %v allocs/op, want 0", allocs)
	}
	if pipe.counters.Layouts != layoutsBefore || plainNode.cold.text.para != plainPara || richNode.cold.text.para != richPara {
		t.Fatalf("wavy recolor triggered layout/shape: layouts %d->%d", layoutsBefore, pipe.counters.Layouts)
	}
	if pipe.counters.PathRasterizations != rastersBefore {
		t.Fatalf("wavy recolor rasterized cold tiles: %d -> %d", rastersBefore, pipe.counters.PathRasterizations)
	}
	// Post-measurement verify color actually toggled to c1 on an odd frame.
	colState.Set(c1)
	pipe.runSyncFrame(rootEl, 320, 140, 1)
	if got := pipe.render.presentedScene().Masks[0].Color; got != wantC1 {
		t.Fatalf("post-measurement color = %+v, want %+v", got, wantC1)
	}

	// Tier 2: visible tiles hot while regenerable geometry is released -> 0 allocs/op.
	_, _, pipeT2 := newTestPipeline()
	const bigScale = float32(40) // P=160 > 64 -> multi-tile strip
	var scT2 scene.Scene
	scT2.Reset(240, 240, scene.Color{})
	scT2.PushClip(scene.Rect{X: 0, Y: 0, W: 60, H: 240})
	scT2.SetTransform(scene.Transform{Scale: bigScale})
	pipeT2.paintWavyUnderline(&scT2, 0, 0, 4, 2, 14, 1, 1, wantC0)
	scT2.PopClip()
	gBig, _ := wavyUnderlineGeometryFor(14, bigScale)
	eBig := pipeT2.paths.entries[wavyUnderlineCacheKey(gBig)]
	if eBig == nil || !eBig.tiles.ReleaseGeometry() {
		t.Fatal("tier-2 setup failed to release geometry")
	}
	pipeT2.paths.resize(eBig)
	scT2.Reset(240, 240, scene.Color{})
	scT2.PushClip(scene.Rect{X: 0, Y: 0, W: 60, H: 240})
	scT2.SetTransform(scene.Transform{Scale: bigScale})
	pipeT2.paintWavyUnderline(&scT2, 0, 0, 4, 2, 14, 1, 1, wantC0)
	scT2.PopClip()
	allocsT2 := testing.AllocsPerRun(100, func() {
		scT2.Reset(240, 240, scene.Color{})
		scT2.PushClip(scene.Rect{X: 0, Y: 0, W: 60, H: 240})
		scT2.SetTransform(scene.Transform{Scale: bigScale})
		pipeT2.paintWavyUnderline(&scT2, 0, 0, 4, 2, 14, 1, 1, wantC1)
		scT2.PopClip()
	})
	if allocsT2 != 0 {
		t.Fatalf("tier-2 (geometry released, visible tiles hot) allocated %v allocs/op, want 0", allocsT2)
	}
	if eBig.tiles.HasGeometry() || pipeT2.paths.gridRebuilds != 0 {
		t.Fatalf("tier-2 unexpectedly rebuilt geometry: hasGeom=%v rebuilds=%d", eBig.tiles.HasGeometry(), pipeT2.paths.gridRebuilds)
	}

	// Switch comparison: Wavy <-> Solid with warm cache must not allocate more than Solid <-> Dashed,
	// with 0 relayout and 0 reshape.
	measureToggle := func(a, b UnderlineStyle) float64 {
		tApp := NewApp()
		tTree := newTreeStore(tApp)
		tPipe := newFramePipeline(tTree, nil)
		st := NewState(a)
		el := Text("switch underline").Style(NewStyle().Width(200).FontSize(14).Build()).
			Paint(PaintBindings{Style: func(fc FrameClock, ps *PaintStyleBuilder) {
				ps.Underline(st.Get(fc))
			}})
		tPipe.runSyncFrame(el, 260, 100, 1)
		st.Set(b)
		tPipe.runSyncFrame(el, 260, 100, 1)
		st.Set(a)
		tPipe.runSyncFrame(el, 260, 100, 1)
		node := tTree.rootNode()
		p0 := node.cold.text.para
		l0 := tPipe.counters.Layouts
		flip := false
		res := testing.AllocsPerRun(50, func() {
			flip = !flip
			if flip {
				st.Set(b)
			} else {
				st.Set(a)
			}
			tPipe.runSyncFrame(el, 260, 100, 1)
		})
		if tPipe.counters.Layouts != l0 || node.cold.text.para != p0 {
			t.Fatalf("toggle %d<->%d triggered layout/shape", a, b)
		}
		return res
	}
	allocsWavySolid := measureToggle(UnderlineWavy, UnderlineSolid)
	allocsSolidDashed := measureToggle(UnderlineSolid, UnderlineDashed)
	if allocsWavySolid > allocsSolidDashed {
		t.Fatalf("Wavy<->Solid allocs (%v) exceeded Solid<->Dashed (%v)", allocsWavySolid, allocsSolidDashed)
	}
}
