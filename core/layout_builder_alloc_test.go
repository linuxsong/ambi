//go:build !ambi_dev && !race

package core

import (
	"errors"
	"testing"

	"github.com/linuxsong/ambi/internal/corebridge"
)

func newLBAllocHeadless(tb testing.TB, root Element, width, height float32) *headlessCore {
	tb.Helper()
	hc := newHeadlessCore(corebridge.HeadlessConfig{
		Root:                 root,
		Width:                width,
		Height:               height,
		Scale:                1,
		ManualClock:          true,
		VerifyIncremental:    false,
		VerifyIncrementalSet: true,
	})
	tb.Cleanup(hc.Close)
	return hc
}

func TestLBWaveReuseZeroAlloc(t *testing.T) {
	const waveItems = 8
	var pipe framePipeline
	state := &lbPipelineState{wave: make([]lbWaveItem, 0, waveItems)}
	node := &RenderNode{id: 1}
	allocs := testing.AllocsPerRun(100, func() {
		state.resetWave()
		for range waveItems {
			pipe.queueLBWaveItem(state, lbWaveItem{node: node, action: lbActionPath1})
		}
	})
	if allocs != 0 || len(state.wave) != waveItems {
		t.Fatalf("wave reuse: allocs/op=%v len=%d, want 0 and %d", allocs, len(state.wave), waveItems)
	}
}

func TestLayoutBuilderPureLayoutZeroAlloc(t *testing.T) {
	t.Run("main and nil-tx", func(t *testing.T) {
		for _, nilTx := range []bool{false, true} {
			root := LayoutBuilder(func(*Cx, BoxConstraints) Element {
				return Div().Style(NewStyle().Width(80).Height(30).Build())
			}).Style(NewStyle().Width(100).Height(40).Build())
			hc := newLBAllocHeadless(t, root, 100, 40)
			pipe := hc.win.pipeline
			var tx *presentRestartState
			if !nilTx {
				tx = &presentRestartState{width: 100, height: 40, scale: 1, baseTheme: pipe.tree.app.Theme(), baseDir: LayoutDirectionLeftToRight}
			}
			pipe.runMainLayoutWithBuildersTx(pipe.tree.rootNode(), 100, 40, 1, tx)
			allocs := testing.AllocsPerRun(100, func() {
				beforeLayouts := pipe.counters.Layouts
				beforeGeneration := pipe.tree.layout.Generation()
				pipe.runMainLayoutWithBuildersTx(pipe.tree.rootNode(), 100, 40, 1, tx)
				if pipe.counters.Layouts == beforeLayouts || pipe.tree.layout.Generation() == beforeGeneration {
					t.Fatal("main pure layout did not execute Layouts and Compute")
				}
			})
			if allocs != 0 {
				t.Fatalf("main pure layout nilTx=%v allocated %v allocs/op", nilTx, allocs)
			}
		}
	})

	t.Run("fallback nil-tx", func(t *testing.T) {
		root := ErrorBoundary(func(*Cx) Element {
			return Fail(errors.New("fallback-allocs"))
		}, func(error, func()) Element {
			return LayoutBuilder(func(*Cx, BoxConstraints) Element {
				return Div().Style(NewStyle().Width(50).Height(20).Build())
			}).Style(NewStyle().Width(60).Height(30).Build())
		})
		hc := newLBAllocHeadless(t, root, 100, 60)
		pipe := hc.win.pipeline
		bn := findFirstKind(pipe.tree.rootNode(), kindErrorBoundary)
		if bn == nil {
			t.Fatal("missing fallback boundary")
		}
		target := Rect{Width: 60, Height: 30}
		if _, _, err := pipe.computeFallbackLayoutWithBuilders(bn, target, 1, nil); err != nil {
			t.Fatalf("warm fallback layout: %v", err)
		}
		allocs := testing.AllocsPerRun(100, func() {
			beforeGeneration := pipe.tree.layout.Generation()
			lid, _, err := pipe.computeFallbackLayoutWithBuilders(bn, target, 1, nil)
			if err != nil || lid == invalidLayoutID || pipe.tree.layout.Generation() == beforeGeneration {
				t.Fatalf("fallback pure layout did not execute Compute: lid=%d err=%v", lid, err)
			}
		})
		if allocs != 0 {
			t.Fatalf("fallback pure layout allocated %v allocs/op", allocs)
		}
	})

	t.Run("overlay nil-tx", func(t *testing.T) {
		anchorRef := NewRef()
		root := Column(
			Div().Ref(anchorRef).Style(NewStyle().Width(40).Height(20).Build()),
			Overlay(OverlaySpec{
				AnchorRef: anchorRef,
				Placement: OverlayBelow,
				Content: func(*Cx) Element {
					return LayoutBuilder(func(*Cx, BoxConstraints) Element {
						return Div().Style(NewStyle().Width(70).Height(30).Build())
					}).Style(NewStyle().Width(80).Height(40).Build())
				},
			}),
		).Style(NewStyle().Width(200).Height(150).Build())
		hc := newLBAllocHeadless(t, root, 200, 150)
		pipe := hc.win.pipeline
		ovNode := findFirstKind(pipe.tree.rootNode(), kindOverlay)
		ov := ovNode.overlayCold()
		anchor := pipe.resolveVisibleAnchorGeometry(ovNode, ov, nil, false, false)
		ctx := overlayRunCtx{
			baseTheme: pipe.tree.app.Theme(),
			baseDir:   LayoutDirectionLeftToRight,
			width:     200,
			height:    150,
			scale:     1,
			physW:     200,
			physH:     150,
			viewport:  Rect{Width: 200, Height: 150},
		}
		pipe.layoutAndPlaceOverlayWithBuilders(ovNode, ov, anchor, ctx, nil)
		allocs := testing.AllocsPerRun(100, func() {
			beforeLayouts := pipe.counters.Layouts
			beforeGeneration := pipe.tree.layout.Generation()
			pipe.layoutAndPlaceOverlayWithBuilders(ovNode, ov, anchor, ctx, nil)
			if pipe.counters.Layouts == beforeLayouts || pipe.tree.layout.Generation() == beforeGeneration {
				t.Fatal("overlay pure layout did not execute Layouts and Compute")
			}
		})
		if allocs != 0 {
			t.Fatalf("overlay pure layout allocated %v allocs/op", allocs)
		}
	})
}

func TestLayoutBuilderSteadyZeroAlloc(t *testing.T) {
	hoverStyle := NewStyle().Width(100).Height(36).Background(RGB(0x222222)).
		Hover(NewStyle().Background(RGB(0x4488cc)).Build()).
		Build()

	t.Run("zero-LB tree fast path steady hover 0 allocs/op", func(t *testing.T) {
		root := Column(
			Div().Style(hoverStyle),
			Div().Style(hoverStyle),
		).Style(NewStyle().Width(300).Height(120).Build())
		hc := newLBAllocHeadless(t, root, 300, 120)
		pipe := hc.win.pipeline
		if pipe.tree.layoutBuilderCount != 0 {
			t.Fatalf("expected layoutBuilderCount == 0, got %d", pipe.tree.layoutBuilderCount)
		}

		ptTop := Point{X: 50, Y: 18}
		ptBot := Point{X: 50, Y: 54}
		hc.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: ptTop})
		pipe.runFrame()
		hc.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: ptBot})
		pipe.runFrame()

		rendersBefore := pipe.counters.Renders
		layoutsBefore := pipe.counters.Layouts
		useTop := false
		allocs := testing.AllocsPerRun(100, func() {
			prevPaints := pipe.counters.Paints
			useTop = !useTop
			pt := ptBot
			if useTop {
				pt = ptTop
			}
			hc.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: pt})
			pipe.runFrame()
			if pipe.counters.Paints != prevPaints+1 {
				t.Fatalf("zero-LB hover Paints = %d, want %d", pipe.counters.Paints, prevPaints+1)
			}
		})
		if allocs != 0 {
			t.Fatalf("zero-LB steady hover allocated %v allocs/op, want 0", allocs)
		}
		if pipe.counters.Renders != rendersBefore || pipe.counters.Layouts != layoutsBefore {
			t.Fatalf("zero-LB steady hover ran extra phases: Renders %d->%d Layouts %d->%d",
				rendersBefore, pipe.counters.Renders, layoutsBefore, pipe.counters.Layouts)
		}
	})

	t.Run("main tree with LayoutBuilder steady hover 0 allocs/op", func(t *testing.T) {
		root := LayoutBuilder(func(_ *Cx, constraints BoxConstraints) Element {
			return Column(
				Div().Style(hoverStyle),
				Div().Style(hoverStyle),
			).Style(NewStyle().Width(constraints.MinWidth).Height(constraints.MinHeight).Build())
		}).Style(NewStyle().Width(300).Height(120).Build())
		hc := newLBAllocHeadless(t, root, 300, 120)
		pipe := hc.win.pipeline
		if pipe.tree.layoutBuilderCount != 1 {
			t.Fatalf("expected layoutBuilderCount == 1, got %d", pipe.tree.layoutBuilderCount)
		}

		ptTop := Point{X: 50, Y: 18}
		ptBot := Point{X: 50, Y: 54}
		hc.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: ptTop})
		pipe.runFrame()
		hc.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: ptBot})
		pipe.runFrame()

		rendersBefore := pipe.counters.Renders
		layoutsBefore := pipe.counters.Layouts
		useTop := false
		allocs := testing.AllocsPerRun(100, func() {
			prevPaints := pipe.counters.Paints
			useTop = !useTop
			pt := ptBot
			if useTop {
				pt = ptTop
			}
			hc.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: pt})
			pipe.runFrame()
			if pipe.counters.Paints != prevPaints+1 {
				t.Fatalf("main LB hover Paints = %d, want %d", pipe.counters.Paints, prevPaints+1)
			}
		})
		if allocs != 0 {
			t.Fatalf("main LB steady hover allocated %v allocs/op, want 0", allocs)
		}
		if pipe.counters.Renders != rendersBefore || pipe.counters.Layouts != layoutsBefore {
			t.Fatalf("main LB steady hover ran extra phases: Renders %d->%d Layouts %d->%d",
				rendersBefore, pipe.counters.Renders, layoutsBefore, pipe.counters.Layouts)
		}
	})

	t.Run("active Overlay containing LayoutBuilder hover color switch 0 allocs/op", func(t *testing.T) {
		btnRef := NewRef()
		root := Column(
			Div().Ref(btnRef).Style(hoverStyle),
			LayoutBuilder(func(_ *Cx, _ BoxConstraints) Element {
				return Div().Style(hoverStyle)
			}).Style(NewStyle().Width(100).Height(36).Build()),
			Overlay(OverlaySpec{
				AnchorRef: btnRef,
				Placement: OverlayBelow,
				Gap:       4,
				Content: func(*Cx) Element {
					return LayoutBuilder(func(_ *Cx, _ BoxConstraints) Element {
						return Div().ID("ov-lb-hover-box").Style(hoverStyle)
					}).Style(NewStyle().Width(100).Height(36).Build())
				},
			}),
		).Style(NewStyle().Width(400).Height(300).Build())
		hc := newLBAllocHeadless(t, root, 400, 300)
		pipe := hc.win.pipeline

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
				t.Fatalf("overlay LB hover Paints = %d, want %d", pipe.counters.Paints, prevPaints+1)
			}
		})
		if allocs != 0 {
			t.Fatalf("active overlay LB hover allocated %v allocs/op, want 0", allocs)
		}
		if pipe.counters.Renders != rendersBefore || pipe.counters.Layouts != layoutsBefore {
			t.Fatalf("active overlay LB hover ran extra phases: Renders %d->%d Layouts %d->%d",
				rendersBefore, pipe.counters.Renders, layoutsBefore, pipe.counters.Layouts)
		}
	})
}

func BenchmarkLayoutBuilderSteadyAndTightResize(b *testing.B) {
	hoverStyle := NewStyle().Width(100).Height(36).Background(RGB(0x222222)).
		Hover(NewStyle().Background(RGB(0x4488cc)).Build()).
		Build()

	b.Run("SteadyHover", func(b *testing.B) {
		root := LayoutBuilder(func(_ *Cx, constraints BoxConstraints) Element {
			return Column(
				Div().Style(hoverStyle),
				Div().Style(hoverStyle),
			).Style(NewStyle().Width(constraints.MinWidth).Height(constraints.MinHeight).Build())
		}).Style(NewStyle().Width(300).Height(120).Build())
		hc := newLBAllocHeadless(b, root, 300, 120)
		pipe := hc.win.pipeline
		ptTop := Point{X: 50, Y: 18}
		ptBot := Point{X: 50, Y: 54}
		hc.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: ptTop})
		pipe.runFrame()
		hc.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: ptBot})
		pipe.runFrame()

		b.ReportAllocs()
		b.ResetTimer()
		useTop := false
		for range b.N {
			useTop = !useTop
			pt := ptBot
			if useTop {
				pt = ptTop
			}
			hc.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: pt})
			pipe.runFrame()
		}
	})

	b.Run("TightResize", func(b *testing.B) {
		wideChild := NewStyle().Width(120).Height(30).Build()
		narrowChild := NewStyle().Width(60).Height(30).Build()
		root := LayoutBuilder(func(_ *Cx, constraints BoxConstraints) Element {
			if constraints.MaxWidth >= 300 {
				return Row(
					Div().Style(wideChild),
					Div().Style(wideChild),
				).Style(NewStyle().Width(constraints.MaxWidth).Height(60).Build())
			}
			return Column(
				Div().Style(narrowChild),
				Div().Style(narrowChild),
			).Style(NewStyle().Width(constraints.MaxWidth).Height(80).Build())
		}).Style(NewStyle().Flex1().Build())
		hc := newLBAllocHeadless(b, root, 360, 200)

		b.ReportAllocs()
		b.ResetTimer()
		wide := false
		for range b.N {
			wide = !wide
			if wide {
				hc.Resize(360, 200, 1)
			} else {
				hc.Resize(240, 200, 1)
			}
		}
	})
}
