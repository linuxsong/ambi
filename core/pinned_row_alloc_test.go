//go:build !ambi_dev && !race

package core

import (
	"testing"

	"github.com/linuxsong/ambi/internal/corebridge"
)

func TestPinnedRowSteadyScrollZeroAllocs(t *testing.T) {
	t.Run("SteadyHoverRepaint", func(t *testing.T) {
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
		defer hc.Close()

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
		beforeRenders := pipe.counters.Renders
		beforeLayouts := pipe.counters.Layouts
		beforeSync := pipe.pinnedRowSyncCalls
		toRight := false
		allocs := testing.AllocsPerRun(50, func() {
			prevPaints := pipe.counters.Paints
			toRight = !toRight
			pt := ptLeft
			if toRight {
				pt = ptRight
			}
			hc.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: pt})
			hc.Frame()
			if pipe.counters.Paints != prevPaints+1 {
				t.Fatalf("hover repaint Paints = %d, want %d", pipe.counters.Paints, prevPaints+1)
			}
		})
		if allocs != 0 {
			t.Fatalf("SteadyHoverRepaint allocated %v allocs/op, want 0", allocs)
		}
		if pipe.counters.Renders != beforeRenders || pipe.counters.Layouts != beforeLayouts || pipe.pinnedRowSyncCalls != beforeSync {
			t.Fatalf("SteadyHoverRepaint triggered unexpected work: renders=%d->%d layouts=%d->%d sync=%d->%d",
				beforeRenders, pipe.counters.Renders, beforeLayouts, pipe.counters.Layouts, beforeSync, pipe.pinnedRowSyncCalls)
		}
	})

	t.Run("SteadyHorizontalScroll", func(t *testing.T) {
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
		defer hc.Close()

		// Move into steady stuck range [200, 260] and warm both double-buffered scenes.
		hc.SendWheel(corebridge.WheelInput{PositionX: 200, PositionY: 20, DeltaX: 200})
		hc.Frame()
		hc.SendWheel(corebridge.WheelInput{PositionX: 200, PositionY: 20, DeltaX: 40})
		hc.Frame()
		hc.SendWheel(corebridge.WheelInput{PositionX: 200, PositionY: 20, DeltaX: -40})
		hc.Frame()

		// Verify steady stuck scroll reuses pinned subtree semNode pointers and keeps SemanticTree.Rev() stable.
		semBefore := hc.win.pipeline.tree.sem.tree
		if semBefore == nil {
			t.Fatal("expected committed SemanticTree")
		}
		revBefore := semBefore.Rev()
		leftBefore, okL := semBefore.Find("pin-l")
		leftSubBefore, okLS := semBefore.Find("pin-l-sub")
		rightBefore, okR := semBefore.Find("pin-r")
		rightSubBefore, okRS := semBefore.Find("pin-r-sub")
		if !okL || !okLS || !okR || !okRS {
			t.Fatalf("missing pinned sem nodes before scroll: %v %v %v %v", okL, okLS, okR, okRS)
		}

		hc.SendWheel(corebridge.WheelInput{PositionX: 200, PositionY: 20, DeltaX: 30})
		hc.Frame()
		semAfter := hc.win.pipeline.tree.sem.tree
		if semAfter.Rev() != revBefore {
			t.Fatalf("steady stuck scroll changed SemanticTree.Rev(): %d -> %d", revBefore, semAfter.Rev())
		}
		leftAfter, _ := semAfter.Find("pin-l")
		leftSubAfter, _ := semAfter.Find("pin-l-sub")
		rightAfter, _ := semAfter.Find("pin-r")
		rightSubAfter, _ := semAfter.Find("pin-r-sub")
		if leftAfter.n != leftBefore.n || leftSubAfter.n != leftSubBefore.n || rightAfter.n != rightBefore.n || rightSubAfter.n != rightSubBefore.n {
			t.Fatal("steady stuck scroll did not reuse pinned column subtree *semNode pointers")
		}

		// Render hot path (Phase 2-4a via runPresentStagesWithRestart): 0 allocs/op, 0 Layouts, 0 Renders, 0 sync.
		pipe := hc.win.pipeline
		baseTheme := hc.app.Theme()
		baseDir := pipe.tree.effectiveLayoutDir()
		beforeRenders := pipe.counters.Renders
		beforeLayouts := pipe.counters.Layouts
		beforeSync := pipe.pinnedRowSyncCalls
		var step float32 = 20
		allocs := testing.AllocsPerRun(50, func() {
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
				t.Fatalf("SteadyHorizontalScroll Paints = %d, want %d", pipe.counters.Paints, prevPaints+1)
			}
		})
		if allocs != 0 {
			t.Fatalf("SteadyHorizontalScroll allocated %v allocs/op, want 0", allocs)
		}
		if pipe.counters.Renders != beforeRenders || pipe.counters.Layouts != beforeLayouts || pipe.pinnedRowSyncCalls != beforeSync {
			t.Fatalf("SteadyHorizontalScroll triggered unexpected work: renders=%d->%d layouts=%d->%d sync=%d->%d",
				beforeRenders, pipe.counters.Renders, beforeLayouts, pipe.counters.Layouts, beforeSync, pipe.pinnedRowSyncCalls)
		}
	})

	t.Run("NestedVerticalScroll", func(t *testing.T) {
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
		defer hc.Close()

		hc.SendWheel(corebridge.WheelInput{PositionX: 200, PositionY: 80, DeltaX: 180})
		hc.Frame()
		hc.SendWheel(corebridge.WheelInput{PositionX: 200, PositionY: 80, DeltaY: 40})
		hc.Frame()
		hc.SendWheel(corebridge.WheelInput{PositionX: 200, PositionY: 80, DeltaY: -20})
		hc.Frame()

		pipe := hc.win.pipeline
		baseTheme := hc.app.Theme()
		baseDir := pipe.tree.effectiveLayoutDir()
		beforeRenders := pipe.counters.Renders
		beforeLayouts := pipe.counters.Layouts
		beforeSync := pipe.pinnedRowSyncCalls
		var step float32 = 24
		allocs := testing.AllocsPerRun(50, func() {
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
				t.Fatalf("NestedVerticalScroll Paints = %d, want %d", pipe.counters.Paints, prevPaints+1)
			}
		})
		if allocs != 0 {
			t.Fatalf("NestedVerticalScroll allocated %v allocs/op, want 0", allocs)
		}
		if pipe.counters.Renders != beforeRenders || pipe.counters.Layouts != beforeLayouts || pipe.pinnedRowSyncCalls != beforeSync {
			t.Fatalf("NestedVerticalScroll triggered unexpected work: renders=%d->%d layouts=%d->%d sync=%d->%d",
				beforeRenders, pipe.counters.Renders, beforeLayouts, pipe.counters.Layouts, beforeSync, pipe.pinnedRowSyncCalls)
		}
	})

	t.Run("MainScrollWithUnrelatedOverlay", func(t *testing.T) {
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
		defer hc.Close()

		hc.SendWheel(corebridge.WheelInput{PositionX: 200, PositionY: 60, DeltaX: 200})
		hc.Frame()
		hc.SendWheel(corebridge.WheelInput{PositionX: 200, PositionY: 60, DeltaX: 30})
		hc.Frame()
		hc.SendWheel(corebridge.WheelInput{PositionX: 200, PositionY: 60, DeltaX: -30})
		hc.Frame()

		pipe := hc.win.pipeline
		baseTheme := hc.app.Theme()
		baseDir := pipe.tree.effectiveLayoutDir()
		beforeRenders := pipe.counters.Renders
		beforeLayouts := pipe.counters.Layouts
		beforeSync := pipe.pinnedRowSyncCalls
		var step float32 = 24
		allocs := testing.AllocsPerRun(50, func() {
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
				t.Fatalf("MainScrollWithUnrelatedOverlay Paints = %d, want %d", pipe.counters.Paints, prevPaints+1)
			}
		})
		if allocs != 0 {
			t.Fatalf("MainScrollWithUnrelatedOverlay allocated %v allocs/op, want 0", allocs)
		}
		if pipe.counters.Renders != beforeRenders || pipe.counters.Layouts != beforeLayouts || pipe.pinnedRowSyncCalls != beforeSync {
			t.Fatalf("MainScrollWithUnrelatedOverlay triggered unexpected work: renders=%d->%d layouts=%d->%d sync=%d->%d",
				beforeRenders, pipe.counters.Renders, beforeLayouts, pipe.counters.Layouts, beforeSync, pipe.pinnedRowSyncCalls)
		}
	})
}
