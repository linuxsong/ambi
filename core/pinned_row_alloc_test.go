//go:build !ambi_dev && !race

package core

import (
	"testing"

	"github.com/linuxsong/ambi/internal/corebridge"
)

type pinnedAllocHarness struct {
	hc   *headlessCore
	pipe *framePipeline
	step func()
}

func (h *pinnedAllocHarness) close() {
	h.hc.Close()
}

func newPinnedHoverRepaintHarness(tb testing.TB) *pinnedAllocHarness {
	tb.Helper()
	scrollRef := NewRef()
	hoverStyle := NewStyle().Width(80).Height(40).Background(RGB(0x222222)).
		Hover(NewStyle().Background(RGB(0x4488cc)).Build()).
		Build()
	centerStyle := NewStyle().Width(200).Height(40).Background(RGB(0x111111)).Build()
	rowStyle := NewStyle().Width(960).Height(40).Build()
	scrollStyle := NewStyle().Width(400).Height(120).Build()

	root := ScrollView(ScrollViewSpec{
		Axis: ScrollAxisHorizontal,
		Child: PinnedRow(
			PinnedRowSpec{
				ScrollSource: scrollRef,
				StartCount:   1,
				EndCount:     1,
				PinSurface:   ColorSurface,
				PinShadow:    true,
			},
			Div().Style(hoverStyle),
			Div().Style(centerStyle),
			Div().Style(centerStyle),
			Div().Style(centerStyle),
			Div().Style(centerStyle),
			Div().Style(hoverStyle),
		).Style(rowStyle),
	}).Ref(scrollRef).Style(scrollStyle)

	hc := newHeadlessCore(corebridge.HeadlessConfig{
		Root:                 root,
		Width:                400,
		Height:               120,
		Scale:                1,
		ManualClock:          true,
		VerifyIncremental:    false,
		VerifyIncrementalSet: true,
	})

	// Scroll into stuck state and warm hover states + double-buffered scenes.
	hc.SendWheel(corebridge.WheelInput{PositionX: 200, PositionY: 20, DeltaX: 200})
	hc.Frame()
	ptLeft := Point{X: 40, Y: 20}
	ptRight := Point{X: 360, Y: 20}
	hc.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: ptLeft})
	hc.Frame()
	hc.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: ptRight})
	hc.Frame()
	hc.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: ptLeft})
	hc.Frame()

	pipe := hc.win.pipeline
	toRight := false
	return &pinnedAllocHarness{
		hc:   hc,
		pipe: pipe,
		step: func() {
			prevPaints := pipe.counters.Paints
			toRight = !toRight
			pt := ptLeft
			if toRight {
				pt = ptRight
			}
			hc.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: pt})
			hc.Frame()
			if pipe.counters.Paints != prevPaints+1 {
				tb.Fatalf("SteadyHoverRepaint Paints = %d, want %d", pipe.counters.Paints, prevPaints+1)
			}
		},
	}
}

func newPinnedHorizontalScrollHarness(tb testing.TB, verifySem bool) *pinnedAllocHarness {
	tb.Helper()
	scrollRef := NewRef()
	pinStyle := NewStyle().Width(80).Height(40).Background(ColorSurface).Build()
	centerStyle := NewStyle().Width(200).Height(40).Background(ColorBackground).Build()
	rowStyle := NewStyle().Width(960).Height(40).Build()
	scrollStyle := NewStyle().Width(400).Height(120).Build()

	root := ScrollView(ScrollViewSpec{
		Axis: ScrollAxisHorizontal,
		Child: PinnedRow(
			PinnedRowSpec{
				ScrollSource: scrollRef,
				StartCount:   1,
				EndCount:     1,
				PinSurface:   ColorSurface,
				PinShadow:    true,
			},
			Div().ID("pin-l").Style(pinStyle).Child(Div().ID("pin-l-sub").Style(NewStyle().Width(20).Height(20).Build())),
			Div().Style(centerStyle),
			Div().Style(centerStyle),
			Div().Style(centerStyle),
			Div().Style(centerStyle),
			Div().ID("pin-r").Style(pinStyle).Child(Div().ID("pin-r-sub").Style(NewStyle().Width(20).Height(20).Build())),
		).Style(rowStyle),
	}).Ref(scrollRef).Style(scrollStyle)

	hc := newHeadlessCore(corebridge.HeadlessConfig{
		Root:                 root,
		Width:                400,
		Height:               120,
		Scale:                1,
		ManualClock:          true,
		VerifyIncremental:    false,
		VerifyIncrementalSet: true,
	})

	// Move into steady stuck range [200, 260] and warm both double-buffered scenes.
	hc.SendWheel(corebridge.WheelInput{PositionX: 200, PositionY: 20, DeltaX: 200})
	hc.Frame()
	hc.SendWheel(corebridge.WheelInput{PositionX: 200, PositionY: 20, DeltaX: 40})
	hc.Frame()
	hc.SendWheel(corebridge.WheelInput{PositionX: 200, PositionY: 20, DeltaX: -40})
	hc.Frame()

	if verifySem {
		// Verify steady stuck scroll reuses pinned subtree semNode pointers and keeps SemanticTree.Rev() stable.
		semBefore := hc.win.pipeline.tree.sem.tree
		if semBefore == nil {
			tb.Fatal("expected committed SemanticTree")
		}
		revBefore := semBefore.Rev()
		leftBefore, okL := semBefore.Find("pin-l")
		leftSubBefore, okLS := semBefore.Find("pin-l-sub")
		rightBefore, okR := semBefore.Find("pin-r")
		rightSubBefore, okRS := semBefore.Find("pin-r-sub")
		if !okL || !okLS || !okR || !okRS {
			tb.Fatalf("missing pinned sem nodes before scroll: %v %v %v %v", okL, okLS, okR, okRS)
		}

		hc.SendWheel(corebridge.WheelInput{PositionX: 200, PositionY: 20, DeltaX: 30})
		hc.Frame()
		semAfter := hc.win.pipeline.tree.sem.tree
		if semAfter.Rev() != revBefore {
			tb.Fatalf("steady stuck scroll changed SemanticTree.Rev(): %d -> %d", revBefore, semAfter.Rev())
		}
		leftAfter, _ := semAfter.Find("pin-l")
		leftSubAfter, _ := semAfter.Find("pin-l-sub")
		rightAfter, _ := semAfter.Find("pin-r")
		rightSubAfter, _ := semAfter.Find("pin-r-sub")
		if leftAfter.n != leftBefore.n || leftSubAfter.n != leftSubBefore.n || rightAfter.n != rightBefore.n || rightSubAfter.n != rightSubBefore.n {
			tb.Fatal("steady stuck scroll did not reuse pinned column subtree *semNode pointers")
		}
	}

	pipe := hc.win.pipeline
	baseTheme := hc.app.Theme()
	baseDir := pipe.tree.effectiveLayoutDir()
	var step float32 = 20
	return &pinnedAllocHarness{
		hc:   hc,
		pipe: pipe,
		step: func() {
			prevPaints := pipe.counters.Paints
			hc.SendWheel(corebridge.WheelInput{PositionX: 200, PositionY: 20, DeltaX: step})
			step = -step
			st := presentRestartState{
				width:     pipe.viewWidth,
				height:    pipe.viewHeight,
				scale:     1,
				baseTheme: baseTheme,
				baseDir:   baseDir,
			}
			pipe.runPresentStagesWithRestart(&st)
			pipe.commitDirtyScrollPrev()
			pipe.commitDirtyPinnedPrev()
			if pipe.counters.Paints != prevPaints+1 {
				tb.Fatalf("SteadyHorizontalScroll Paints = %d, want %d", pipe.counters.Paints, prevPaints+1)
			}
		},
	}
}

func newPinnedNestedVerticalScrollHarness(tb testing.TB) *pinnedAllocHarness {
	tb.Helper()
	hScrollRef := NewRef()
	pinStyle := NewStyle().Width(80).Height(40).Background(ColorSurface).Build()
	centerStyle := NewStyle().Width(200).Height(40).Background(ColorBackground).Build()
	rowStyle := NewStyle().Width(960).Height(40).Build()

	rows := make([]Element, 12)
	for idx := range rows {
		rows[idx] = PinnedRow(
			PinnedRowSpec{
				ScrollSource: hScrollRef,
				StartCount:   1,
				EndCount:     1,
				PinSurface:   ColorSurface,
				PinShadow:    true,
			},
			Div().Style(pinStyle),
			Div().Style(centerStyle),
			Div().Style(centerStyle),
			Div().Style(centerStyle),
			Div().Style(centerStyle),
			Div().Style(pinStyle),
		).Style(rowStyle)
	}
	root := ScrollView(ScrollViewSpec{
		Axis: ScrollAxisHorizontal,
		Child: ScrollView(ScrollViewSpec{
			Axis:  ScrollAxisVertical,
			Child: Column(rows...),
		}).Style(NewStyle().Width(960).Height(160).Build()),
	}).Ref(hScrollRef).Style(NewStyle().Width(400).Height(160).Build())

	hc := newHeadlessCore(corebridge.HeadlessConfig{
		Root:                 root,
		Width:                400,
		Height:               160,
		Scale:                1,
		ManualClock:          true,
		VerifyIncremental:    false,
		VerifyIncrementalSet: true,
	})

	hc.SendWheel(corebridge.WheelInput{PositionX: 200, PositionY: 80, DeltaX: 180})
	hc.Frame()
	hc.SendWheel(corebridge.WheelInput{PositionX: 200, PositionY: 80, DeltaY: 40})
	hc.Frame()
	hc.SendWheel(corebridge.WheelInput{PositionX: 200, PositionY: 80, DeltaY: -20})
	hc.Frame()

	pipe := hc.win.pipeline
	baseTheme := hc.app.Theme()
	baseDir := pipe.tree.effectiveLayoutDir()
	var step float32 = 24
	return &pinnedAllocHarness{
		hc:   hc,
		pipe: pipe,
		step: func() {
			prevPaints := pipe.counters.Paints
			hc.SendWheel(corebridge.WheelInput{PositionX: 200, PositionY: 80, DeltaY: step})
			step = -step
			st := presentRestartState{
				width:     pipe.viewWidth,
				height:    pipe.viewHeight,
				scale:     1,
				baseTheme: baseTheme,
				baseDir:   baseDir,
			}
			pipe.runPresentStagesWithRestart(&st)
			pipe.commitDirtyScrollPrev()
			pipe.commitDirtyPinnedPrev()
			if pipe.counters.Paints != prevPaints+1 {
				tb.Fatalf("NestedVerticalScroll Paints = %d, want %d", pipe.counters.Paints, prevPaints+1)
			}
		},
	}
}

func newPinnedMainScrollWithOverlayHarness(tb testing.TB) *pinnedAllocHarness {
	tb.Helper()
	scrollRef := NewRef()
	staticAnchor := NewRef()
	pinStyle := NewStyle().Width(80).Height(40).Background(ColorSurface).Build()
	centerStyle := NewStyle().Width(200).Height(40).Background(ColorBackground).Build()
	rowStyle := NewStyle().Width(960).Height(40).Build()

	root := Column(
		Div().Ref(staticAnchor).Style(NewStyle().Width(80).Height(20).Build()),
		ScrollView(ScrollViewSpec{
			Axis: ScrollAxisHorizontal,
			Child: PinnedRow(
				PinnedRowSpec{
					ScrollSource: scrollRef,
					StartCount:   1,
					EndCount:     1,
					PinSurface:   ColorSurface,
					PinShadow:    true,
				},
				Div().Style(pinStyle),
				Div().Style(centerStyle),
				Div().Style(centerStyle),
				Div().Style(centerStyle),
				Div().Style(centerStyle),
				Div().Style(pinStyle),
			).Style(rowStyle),
		}).Ref(scrollRef).Style(NewStyle().Width(400).Height(120).Build()),
		Overlay(OverlaySpec{
			AnchorRef: staticAnchor,
			Placement: OverlayBeside,
			Gap:       8,
			Content: func(*Cx) Element {
				return Div().Style(NewStyle().Width(60).Height(24).Background(ColorSurface).Build())
			},
		}),
	)

	hc := newHeadlessCore(corebridge.HeadlessConfig{
		Root:                 root,
		Width:                400,
		Height:               200,
		Scale:                1,
		ManualClock:          true,
		VerifyIncremental:    false,
		VerifyIncrementalSet: true,
	})

	hc.SendWheel(corebridge.WheelInput{PositionX: 200, PositionY: 60, DeltaX: 200})
	hc.Frame()
	hc.SendWheel(corebridge.WheelInput{PositionX: 200, PositionY: 60, DeltaX: 30})
	hc.Frame()
	hc.SendWheel(corebridge.WheelInput{PositionX: 200, PositionY: 60, DeltaX: -30})
	hc.Frame()

	pipe := hc.win.pipeline
	baseTheme := hc.app.Theme()
	baseDir := pipe.tree.effectiveLayoutDir()
	var step float32 = 24
	return &pinnedAllocHarness{
		hc:   hc,
		pipe: pipe,
		step: func() {
			prevPaints := pipe.counters.Paints
			hc.SendWheel(corebridge.WheelInput{PositionX: 200, PositionY: 60, DeltaX: step})
			step = -step
			st := presentRestartState{
				width:     pipe.viewWidth,
				height:    pipe.viewHeight,
				scale:     1,
				baseTheme: baseTheme,
				baseDir:   baseDir,
			}
			pipe.runPresentStagesWithRestart(&st)
			pipe.commitDirtyScrollPrev()
			pipe.commitDirtyPinnedPrev()
			if pipe.counters.Paints != prevPaints+1 {
				tb.Fatalf("MainScrollWithUnrelatedOverlay Paints = %d, want %d", pipe.counters.Paints, prevPaints+1)
			}
		},
	}
}

func newPinnedSixScrollAncestorsHarness(tb testing.TB) (*pinnedAllocHarness, *RenderNode) {
	tb.Helper()
	const depth = 6
	innerRef := NewRef()
	ctrls := make([]*ScrollController, depth)
	for idx := range ctrls {
		ctrls[idx] = NewScrollController()
	}
	pinStyle := NewStyle().Width(60).Height(40).Background(ColorSurface).Build()
	centerStyle := NewStyle().Width(200).Height(40).Background(ColorBackground).Build()
	rowStyle := NewStyle().Width(920).Height(40).Build()

	var elem Element = PinnedRow(
		PinnedRowSpec{
			ScrollSource: innerRef,
			StartCount:   1,
			EndCount:     1,
			PinSurface:   ColorSurface,
			PinShadow:    true,
		},
		Div().Style(pinStyle),
		Div().Style(centerStyle),
		Div().Style(centerStyle),
		Div().Style(centerStyle),
		Div().Style(centerStyle),
		Div().Style(pinStyle),
	).ID("deep6-row").Style(rowStyle)

	// Nest 6 horizontal ScrollViews with decreasing widths so all 6 have non-zero offset.X.
	widths := [depth]float32{400, 480, 560, 640, 720, 800}
	for idx := range depth {
		sv := ScrollView(ScrollViewSpec{
			Axis:       ScrollAxisHorizontal,
			Controller: ctrls[idx],
			Child:      elem,
		}).Style(NewStyle().Width(widths[idx]).Height(120).Build())
		if idx == 0 {
			sv = sv.Ref(innerRef)
		}
		elem = sv
	}

	hc := newHeadlessCore(corebridge.HeadlessConfig{
		Root:                 elem,
		Width:                800,
		Height:               120,
		Scale:                1.5,
		ManualClock:          true,
		VerifyIncremental:    false,
		VerifyIncrementalSet: true,
	})

	pipe := hc.win.pipeline
	tree := pipe.tree
	hc.Run(func(any) {
		for idx, ctrl := range ctrls {
			ctrl.ScrollToX(tree.baseCx(), float32(20*(idx+1)), ScrollOptions{})
		}
	})
	hc.Frame()
	hc.Run(func(any) { ctrls[0].ScrollToX(tree.baseCx(), 160, ScrollOptions{}) })
	hc.Frame()
	hc.Run(func(any) { ctrls[0].ScrollToX(tree.baseCx(), 140, ScrollOptions{}) })
	hc.Frame()

	rowNode := findNodeByID(tree.rootNode(), "deep6-row")
	if rowNode == nil || !isPinnedRowActive(rowNode) {
		tb.Fatal("expected active deep6-row inside 6 nested horizontal ScrollViews")
	}
	if xf := pinnedRowBaseTransformX(tree, rowNode, 1.5); xf == 0 {
		tb.Fatal("expected non-zero baseTransformX across 6 non-zero scroll ancestors")
	}

	baseTheme := hc.app.Theme()
	baseDir := tree.effectiveLayoutDir()
	var step float32 = 20
	return &pinnedAllocHarness{
		hc:   hc,
		pipe: pipe,
		step: func() {
			prevPaints := pipe.counters.Paints
			hc.SendWheel(corebridge.WheelInput{PositionX: 200, PositionY: 20, DeltaX: step})
			step = -step
			st := presentRestartState{
				width:     pipe.viewWidth,
				height:    pipe.viewHeight,
				scale:     1.5,
				baseTheme: baseTheme,
				baseDir:   baseDir,
			}
			pipe.runPresentStagesWithRestart(&st)
			pipe.commitDirtyScrollPrev()
			pipe.commitDirtyPinnedPrev()
			if pipe.counters.Paints != prevPaints+1 {
				tb.Fatalf("SixNonZeroScrollAncestors Paints = %d, want %d", pipe.counters.Paints, prevPaints+1)
			}
		},
	}, rowNode
}

func newPinnedTwentyLayerSurfaceHarness(tb testing.TB) (*pinnedAllocHarness, *RenderNode) {
	tb.Helper()
	scrollRef := NewRef()
	transPin := NewStyle().Width(80).Height(40).Build()
	centerStyle := NewStyle().Width(200).Height(40).Background(ColorBackground).Build()
	rowStyle := NewStyle().Width(960).Height(40).Build()
	wrapStyle := NewStyle().Width(960).Height(40).Build()
	tintWrapStyle := NewStyle().Width(960).Height(40).Background(RGBA(0x305070, 0.4)).Build()
	opaqueWrapStyle := NewStyle().Width(960).Height(40).Background(RGB(0x202830)).Build()

	// Translucent PinSurface + transparent pinned children force resolvePinnedInheritedSurface
	// on every backdrop paint across >16 ancestor layers.
	var elem Element = PinnedRow(
		PinnedRowSpec{
			ScrollSource: scrollRef,
			StartCount:   1,
			EndCount:     1,
			PinSurface:   RGBA(0x102030, 0.5),
			PinShadow:    true,
		},
		Div().Style(transPin),
		Div().Style(centerStyle),
		Div().Style(centerStyle),
		Div().Style(centerStyle),
		Div().Style(centerStyle),
		Div().Style(transPin),
	).ID("deep20-surface-row").Style(rowStyle)

	for depth := range 20 {
		st := wrapStyle
		switch depth {
		case 5:
			st = tintWrapStyle
		case 15:
			st = opaqueWrapStyle
		}
		elem = Div().Style(st).Child(elem)
	}
	root := ScrollView(ScrollViewSpec{
		Axis:  ScrollAxisHorizontal,
		Child: elem,
	}).Ref(scrollRef).Style(NewStyle().Width(400).Height(120).Build())

	hc := newHeadlessCore(corebridge.HeadlessConfig{
		Root:                 root,
		Width:                400,
		Height:               120,
		Scale:                1,
		ManualClock:          true,
		VerifyIncremental:    false,
		VerifyIncrementalSet: true,
	})

	hc.SendWheel(corebridge.WheelInput{PositionX: 200, PositionY: 20, DeltaX: 200})
	hc.Frame()
	hc.SendWheel(corebridge.WheelInput{PositionX: 200, PositionY: 20, DeltaX: 20})
	hc.Frame()
	hc.SendWheel(corebridge.WheelInput{PositionX: 200, PositionY: 20, DeltaX: -20})
	hc.Frame()

	pipe := hc.win.pipeline
	tree := pipe.tree
	rowNode := findNodeByID(tree.rootNode(), "deep20-surface-row")
	if rowNode == nil || !isPinnedRowActive(rowNode) {
		tb.Fatal("expected active deep20-surface-row inside 20 ancestor layers")
	}

	svNode := tree.arena.resolve(scrollRef.NodeID())
	svCold := svNode.scrollCold()
	baseTheme := hc.app.Theme()
	baseDir := tree.effectiveLayoutDir()
	var step float32 = 20
	return &pinnedAllocHarness{
		hc:   hc,
		pipe: pipe,
		step: func() {
			prevPaints := pipe.counters.Paints
			svCold.offset.X += step
			step = -step
			pipe.markScrollPrevDirty(svNode)
			tree.markDirty(svNode, dirtyPaint)
			st := presentRestartState{
				width:     pipe.viewWidth,
				height:    pipe.viewHeight,
				scale:     1,
				baseTheme: baseTheme,
				baseDir:   baseDir,
			}
			pipe.runPresentStagesWithRestart(&st)
			pipe.commitDirtyScrollPrev()
			pipe.commitDirtyPinnedPrev()
			if pipe.counters.Paints != prevPaints+1 {
				tb.Fatalf("TwentyAncestorLayersInheritedSurface Paints = %d, want %d", pipe.counters.Paints, prevPaints+1)
			}
		},
	}, rowNode
}

func assertPinnedZeroAllocStep(t *testing.T, name string, h *pinnedAllocHarness, checkCounters bool) {
	t.Helper()
	beforeRenders := h.pipe.counters.Renders
	beforeLayouts := h.pipe.counters.Layouts
	beforeSync := h.pipe.pinnedRowSyncCalls
	allocs := testing.AllocsPerRun(50, h.step)
	if allocs != 0 {
		t.Fatalf("%s allocated %v allocs/op, want 0", name, allocs)
	}
	if checkCounters && (h.pipe.counters.Renders != beforeRenders || h.pipe.counters.Layouts != beforeLayouts || h.pipe.pinnedRowSyncCalls != beforeSync) {
		t.Fatalf("%s triggered unexpected work: renders=%d->%d layouts=%d->%d sync=%d->%d",
			name, beforeRenders, h.pipe.counters.Renders, beforeLayouts, h.pipe.counters.Layouts, beforeSync, h.pipe.pinnedRowSyncCalls)
	}
}

func TestPinnedRowSteadyScrollZeroAllocs(t *testing.T) {
	t.Run("SteadyHoverRepaint", func(t *testing.T) {
		h := newPinnedHoverRepaintHarness(t)
		defer h.close()
		assertPinnedZeroAllocStep(t, "SteadyHoverRepaint", h, true)
	})

	t.Run("SteadyHorizontalScroll", func(t *testing.T) {
		h := newPinnedHorizontalScrollHarness(t, true)
		defer h.close()
		assertPinnedZeroAllocStep(t, "SteadyHorizontalScroll", h, true)
	})

	t.Run("NestedVerticalScroll", func(t *testing.T) {
		h := newPinnedNestedVerticalScrollHarness(t)
		defer h.close()
		assertPinnedZeroAllocStep(t, "NestedVerticalScroll", h, true)
	})

	t.Run("MainScrollWithUnrelatedOverlay", func(t *testing.T) {
		h := newPinnedMainScrollWithOverlayHarness(t)
		defer h.close()
		assertPinnedZeroAllocStep(t, "MainScrollWithUnrelatedOverlay", h, true)
	})

	t.Run("SixNonZeroScrollAncestorsZeroAllocs", func(t *testing.T) {
		h, rowNode := newPinnedSixScrollAncestorsHarness(t)
		defer h.close()
		tree := h.pipe.tree
		baseAllocs := testing.AllocsPerRun(50, func() {
			_ = pinnedRowBaseTransformX(tree, rowNode, 1.5)
		})
		if baseAllocs != 0 {
			t.Fatalf("pinnedRowBaseTransformX(6 scroll ancestors) allocated %v allocs/op, want 0", baseAllocs)
		}
		assertPinnedZeroAllocStep(t, "SixNonZeroScrollAncestors", h, false)
	})

	t.Run("TwentyAncestorLayersInheritedSurfaceZeroAllocs", func(t *testing.T) {
		h, rowNode := newPinnedTwentyLayerSurfaceHarness(t)
		defer h.close()
		baseTheme := h.hc.app.Theme()
		surfAllocs := testing.AllocsPerRun(50, func() {
			c := resolvePinnedInheritedSurface(rowNode, baseTheme)
			if c.A != 1 {
				t.Fatalf("inherited surface alpha = %v, want 1", c.A)
			}
			bc := resolvePinnedBackdropColor(rowNode, baseTheme, baseTheme)
			if bc.A != 1 {
				t.Fatalf("backdrop color alpha = %v, want 1", bc.A)
			}
		})
		if surfAllocs != 0 {
			t.Fatalf("resolvePinnedInheritedSurface(20 layers) allocated %v allocs/op, want 0", surfAllocs)
		}
		assertPinnedZeroAllocStep(t, "TwentyAncestorLayersInheritedSurface", h, false)
	})
}

func BenchmarkPinnedRowSteadyScroll(b *testing.B) {
	b.Run("SteadyHoverRepaint", func(b *testing.B) {
		h := newPinnedHoverRepaintHarness(b)
		defer h.close()
		b.ReportAllocs()
		for b.Loop() {
			h.step()
		}
	})

	b.Run("SteadyHorizontalScroll", func(b *testing.B) {
		h := newPinnedHorizontalScrollHarness(b, false)
		defer h.close()
		b.ReportAllocs()
		for b.Loop() {
			h.step()
		}
	})

	b.Run("NestedVerticalScroll", func(b *testing.B) {
		h := newPinnedNestedVerticalScrollHarness(b)
		defer h.close()
		b.ReportAllocs()
		for b.Loop() {
			h.step()
		}
	})

	b.Run("MainScrollWithUnrelatedOverlay", func(b *testing.B) {
		h := newPinnedMainScrollWithOverlayHarness(b)
		defer h.close()
		b.ReportAllocs()
		for b.Loop() {
			h.step()
		}
	})

	b.Run("SixNonZeroScrollAncestors", func(b *testing.B) {
		h, _ := newPinnedSixScrollAncestorsHarness(b)
		defer h.close()
		b.ReportAllocs()
		for b.Loop() {
			h.step()
		}
	})

	b.Run("TwentyAncestorLayersInheritedSurface", func(b *testing.B) {
		h, _ := newPinnedTwentyLayerSurfaceHarness(b)
		defer h.close()
		b.ReportAllocs()
		for b.Loop() {
			h.step()
		}
	})
}
