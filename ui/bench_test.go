package ui

import (
	"fmt"
	"runtime"
	"slices"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/layout"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/scene"
)

// BenchmarkFrame measures one full frame (render, build, layout, paint,
// semantics) of a 300-row non-virtual list with controls.
func BenchmarkFrame(b *testing.B) {
	v := newView(func(cx *Cx) Element {
		col := Div().ID("col").Column().Gap(4).OverflowYScroll().Grow(1)
		for i := 0; i < 300; i++ {
			col.Child(Div().ID(fmt.Sprint("r", i)).Row().Gap(8).AlignItems(Center).
				Child(Checkbox("c", i%2 == 0)).
				Child(Text(fmt.Sprint("Row number ", i)).Grow(1).Truncate()).
				Child(Button("b", "Edit")))
		}
		return Div().Column().Child(col)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 800, Height: 600})
	defer h.Close()
	b.ReportAllocs()
	runtime.GC()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		h.do(func() {
			h.w.invalidate(v)
			h.w.produceFrame(true)
		})
	}
}

// BenchmarkHoverFrame measures a frame without re-rendering views (hover).
func BenchmarkHoverFrame(b *testing.B) {
	v := newView(func(cx *Cx) Element {
		col := Div().Column()
		for i := 0; i < 300; i++ {
			col.Child(Button(fmt.Sprint("b", i), "Button"))
		}
		return Div().ID("s").OverflowYScroll().Child(col)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 800, Height: 600})
	defer h.Close()
	b.ReportAllocs()
	runtime.GC()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		h.do(func() {
			h.w.markDirty()
			h.w.produceFrame(true)
		})
	}
}

// benchmarkMotion measures an animation frame (no re-render) of 200 cards
// with text, all gliding to new places after a reorder when animate is set.
func benchmarkMotion(b *testing.B, animate bool) {
	order := make([]int, 200)
	for i := range order {
		order[i] = i
	}
	v := newView(func(cx *Cx) Element {
		grid := Div().ID("grid").Row().FlexWrap().Gap(4)
		for _, i := range order {
			c := Div().ID(fmt.Sprint("c", i)).Width(36).Height(24).Background(RGB(0xdde4ee)).Radius(4).
				Child(Text(fmt.Sprint(i)).FontSize(10))
			if animate {
				c.AnimateLayout().Enter(Fade).Exit(Fade).Transition(1e7 * time.Millisecond).Ease(Spring)
			}
			grid.Child(c)
		}
		return Div().Column().Child(grid)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 800, Height: 600, ManualClock: true})
	defer h.Close()
	update(h, v, func() { slices.Reverse(order) })
	if h.Animating() != animate {
		b.Fatalf("animating %v", h.Animating())
	}
	b.ReportAllocs()
	runtime.GC()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		h.do(func() {
			*h.app.clock = h.app.clock.Add(time.Millisecond)
			h.w.markDirty()
			h.w.produceFrame(true)
		})
	}
}

// BenchmarkMotionFrame200 is one frame of 200 elements animating their
// layout; BenchmarkMotionFrame200Still is the same frame without motion.
func BenchmarkMotionFrame200(b *testing.B)      { benchmarkMotion(b, true) }
func BenchmarkMotionFrame200Still(b *testing.B) { benchmarkMotion(b, false) }

// BenchmarkEnterStagger200 is one frame of 200 cards fading in (ADR-032).
// With delay, card i waits i*20 ms: two seconds in, half of the cards wait
// and half fade in; without, all of them fade in. Each frame advances the
// clock by 1 µs, so the split holds for any b.N.
func BenchmarkEnterStagger200(b *testing.B) {
	for _, delay := range []bool{true, false} {
		name := "delay"
		if !delay {
			name = "none"
		}
		b.Run(name, func(b *testing.B) {
			shown := false
			v := newView(func(cx *Cx) Element {
				grid := Div().ID("grid").Row().FlexWrap().Gap(4)
				for i := range 200 {
					if !shown {
						break
					}
					c := Div().ID(fmt.Sprint("c", i)).Width(36).Height(24).Background(RGB(0xdde4ee)).Radius(4).
						Child(Text(fmt.Sprint(i)).FontSize(10)).
						Enter(Fade).Transition(1e7 * time.Millisecond).Ease(Linear)
					if delay {
						c.Delay(time.Duration(i) * 20 * time.Millisecond)
					}
					grid.Child(c)
				}
				return Div().Column().Child(grid)
			})
			h := NewHeadless(v, HeadlessOptions{Width: 800, Height: 600, ManualClock: true})
			defer h.Close()
			update(h, v, func() { shown = true })
			h.Advance(2 * time.Second)
			if !h.Animating() {
				b.Fatal("not animating")
			}
			b.ReportAllocs()
			runtime.GC()
			b.ResetTimer()
			for range b.N {
				h.do(func() {
					*h.app.clock = h.app.clock.Add(time.Microsecond)
					h.w.markDirty()
					h.w.produceFrame(true)
				})
			}
		})
	}
}

// busyWindow is a log-viewer sized window: a side panel of 200 rows, a
// toolbar, a virtual list of 5000 rich rows (about 30 built) and, when
// indicator is set, a Spinner and an indeterminate bar in the toolbar.
// rowCalls counts the list's row callbacks.
func busyWindow(indicator bool, rowCalls *int) *viewFunc {
	if !indicator {
		return busyWindowWith(nil, rowCalls)
	}
	return busyWindowWith(func(_ *Cx, bar *DivElement) {
		bar.Child(Spinner().ID("spin").Label("Loading")).
			Child(ProgressBar(0).Indeterminate().ID("sweep").Width(80))
	}, rowCalls)
}

// busyWindowWith is busyWindow with extra adding to its toolbar.
func busyWindowWith(extra func(cx *Cx, bar *DivElement), rowCalls *int) *viewFunc {
	items := make([]int, 5000)
	for i := range items {
		items[i] = i
	}
	return newView(func(cx *Cx) Element {
		bar := Div().ID("toolbar").Row().Gap(8).Padding(8).AlignItems(Center).
			Child(Button("run", "Run")).
			Child(Text("query: level:error AND service:api").Grow(1).Truncate())
		if extra != nil {
			extra(cx, bar)
		}
		side := Div().ID("side").Column().Width(220).OverflowYScroll()
		for i := 0; i < 200; i++ {
			side.Child(Div().ID(fmt.Sprint("f", i)).Row().Gap(6).Padding(2).
				Child(Checkbox("c", i%3 == 0)).
				Child(Text(fmt.Sprint("field_", i)).Grow(1).Truncate()).
				Child(Text(fmt.Sprint(i * 7)).TextColor(RGB(0x888888))))
		}
		list := List("logs", Slice(items, func(i int) string { return fmt.Sprint(i) }), func(cx *Cx, i, _ int) Element {
			if rowCalls != nil {
				*rowCalls++
			}
			return Div().Row().MinHeight(0).Gap(8).Padding(4).
				Child(Text("2026-11-10 12:00:00.000").Mono()).
				Child(Rich(Span("ERROR ").Bold().TextColor(RGB(0xcc0000)), Span(fmt.Sprint("request ", i, " failed: upstream timeout"))).Grow(1).Truncate())
		}).Grow(1)
		return Div().Row().MinHeight(0).
			Child(side).
			Child(Div().Column().Grow(1).Basis(0).Child(bar).Child(list))
	})
}

// BenchmarkSpinnerFrame is one animation frame of busyWindow while its
// indicators turn; BenchmarkBusyWindowRebuild is a full frame of the same
// window without indicators that re-renders no view (a hover change).
func BenchmarkSpinnerFrame(b *testing.B) {
	h := NewHeadless(busyWindow(true, nil), HeadlessOptions{Width: 1280, Height: 800, ManualClock: true})
	defer h.Close()
	if !h.Animating() {
		b.Fatal("not animating")
	}
	b.ReportAllocs()
	runtime.GC()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		h.do(func() {
			// A spinner step: every frame looks different (none skipped).
			*h.app.clock = h.app.clock.Add(100 * time.Millisecond)
			h.w.stepAnimation()
			h.w.produceFrame(true)
		})
	}
}

// BenchmarkButtonLoadingRepaint is one spinner step of a frame containing
// loading buttons: indicatorsChanged repaints only the embedded spinner.
func BenchmarkButtonLoadingRepaint(b *testing.B) {
	v := newView(func(*Cx) Element {
		return Div().ID("root").Row().Gap(8).Padding(12).Child(
			Button("text", "Save Changes").Loading(true),
			Button("icon", "Upload").Icon(IconCheck).Primary().Loading(true),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 600, Height: 200, ManualClock: true})
	defer h.Close()
	if !h.Animating() {
		b.Fatal("loading button not animating")
	}
	b.ReportAllocs()
	runtime.GC()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		h.do(func() {
			*h.app.clock = h.app.clock.Add(100 * time.Millisecond)
			h.w.stepAnimation()
			h.w.produceFrame(true)
		})
	}
}

// BenchmarkCanvasValueFrame is BenchmarkSpinnerFrame with an Animated
// value read in a Canvas instead of the indicators (ADR-032 5b): it only
// repaints as well.
func BenchmarkCanvasValueFrame(b *testing.B) {
	var level Animated[float32]
	root := busyWindowWith(func(cx *Cx, bar *DivElement) {
		level.AnimateTo(cx, 1, Timing{Duration: 1e7 * time.Millisecond, Easing: Linear})
		bar.Child(Canvas(func(p *Painter) { p.FillRect(0, 0, 80*level.Value(p), 6, RGB(0x3366cc)) }).ID("level").Width(80).Height(6))
	}, nil)
	h := NewHeadless(root, HeadlessOptions{Width: 1280, Height: 800, ManualClock: true})
	defer h.Close()
	if !h.Animating() {
		b.Fatal("not animating")
	}
	b.ReportAllocs()
	runtime.GC()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		h.do(func() {
			*h.app.clock = h.app.clock.Add(100 * time.Millisecond)
			h.w.stepAnimation()
			h.w.produceFrame(true)
		})
	}
	b.StopTimer()
	h.do(func() {
		if !h.w.presented.repainted {
			b.Fatal("Canvas value frames are not repainted")
		}
	})
}

// BenchmarkCanvasShapes verifies zero heap allocations when passing Color as
// Brush to shape methods and compares a moving ring on the scene.Quad fast
// path against StrokePath rasterization.
func BenchmarkCanvasShapes(b *testing.B) {
	col := RGB(0x3366cc)
	st := Stroke{Width: 4, Join: JoinRound}
	lineSt := Stroke{Width: 2, Cap: CapRound}

	runDirect := func(name string, draw func(p *Painter)) {
		b.Run(name, func(b *testing.B) {
			var sc scene.Scene
			sc.Reset(400, 400, scene.Color{A: 1})
			bnd := builder{scale: 2}
			nd := node{bounds: Rect{Width: 200, Height: 200}, zoom: 1}
			p := Painter{b: &bnd, sc: &sc, n: &nd, opacity: 1, ctm: affine2D{a: 1, d: 1}}
			draw(&p) // pre-warm scene.Quads / scene.Cmds capacity
			b.ReportAllocs()
			runtime.GC()
			b.ResetTimer()
			for range b.N {
				sc.Reset(400, 400, scene.Color{A: 1})
				draw(&p)
			}
			b.StopTimer()
			if len(sc.Quads) == 0 {
				b.Fatal("expected scene.Quad fast path")
			}
		})
	}

	runDirect("FillRect", func(p *Painter) { p.FillRect(10, 10, 80, 40, col) })
	runDirect("FillRoundedRect", func(p *Painter) { p.FillRoundedRect(10, 10, 80, 40, 8, col) })
	runDirect("FillCircle", func(p *Painter) { p.FillCircle(50, 50, 24, col) })
	runDirect("StrokeRect", func(p *Painter) { p.StrokeRect(10, 10, 80, 40, st, col) })
	runDirect("StrokeRoundedRect", func(p *Painter) { p.StrokeRoundedRect(10, 10, 80, 40, 8, st, col) })
	runDirect("StrokeCircle", func(p *Painter) { p.StrokeCircle(50, 50, 24, st, col) })
	runDirect("StrokeLine", func(p *Painter) { p.StrokeLine(10, 50, 120, 50, lineSt, col) })

	runMovingRing := func(name string, useQuad bool) {
		b.Run(name, func(b *testing.B) {
			var pos Animated[float32]
			v := newView(func(cx *Cx) Element {
				pos.Loop(cx, Timing{Duration: 10 * time.Second, Easing: Linear}, 30, 170, 30)
				return Canvas(func(p *Painter) {
					cx := pos.Value(p)
					if useQuad {
						p.StrokeCircle(cx, 50, 24, st, col)
					} else {
						p.StrokePath(circlePath(cx, 50, 24), st, col)
					}
				}).ID("ring").Width(200).Height(100)
			})
			h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 100, Scale: 2, ManualClock: true})
			defer h.Close()
			beforeRasters := h.PathRasterizations()
			b.ReportAllocs()
			runtime.GC()
			b.ResetTimer()
			for range b.N {
				h.do(func() {
					// Subpixel step forces path re-rasterization when not on Quad fast path.
					*h.app.clock = h.app.clock.Add(33 * time.Millisecond)
					h.w.stepAnimation()
					h.w.produceFrame(true)
				})
			}
			b.StopTimer()
			deltaRasters := h.PathRasterizations() - beforeRasters
			b.ReportMetric(float64(deltaRasters)/float64(b.N), "rasters/op")
			if useQuad && deltaRasters != 0 {
				b.Fatalf("MovingRingQuad rasterized %d paths, want 0", deltaRasters)
			}
			if !useQuad && deltaRasters == 0 {
				b.Fatal("MovingRingPath unexpectedly had 0 rasterizations")
			}
		})
	}
	runMovingRing("MovingRingQuad", true)
	runMovingRing("MovingRingPath", false)
}

func BenchmarkBusyWindowRebuild(b *testing.B) {
	h := NewHeadless(busyWindow(false, nil), HeadlessOptions{Width: 1280, Height: 800, ManualClock: true})
	defer h.Close()
	b.ReportAllocs()
	runtime.GC()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		h.do(func() {
			h.w.markDirty()
			h.w.produceFrame(true)
		})
	}
}

// BenchmarkProfileOverhead measures what an AMBI_PROFILE session adds to a
// frame. An ambi_metrics run records into a session; compare it with a
// default run (scripts/profile-selfcheck.sh).
func BenchmarkProfileOverhead(b *testing.B) {
	b.Run("rebuild", func(b *testing.B) {
		h := NewHeadless(busyWindow(false, nil), HeadlessOptions{Width: 1280, Height: 800, ManualClock: true})
		defer h.Close()
		defer profileBenchmark(b, h)()
		b.ReportAllocs()
		runtime.GC()
		b.ResetTimer()
		for range b.N {
			h.do(func() {
				h.w.markDirty()
				h.w.produceFrame(true)
			})
		}
	})
	b.Run("spinner", func(b *testing.B) {
		h := NewHeadless(busyWindow(true, nil), HeadlessOptions{Width: 1280, Height: 800, ManualClock: true})
		defer h.Close()
		defer profileBenchmark(b, h)()
		b.ReportAllocs()
		runtime.GC()
		b.ResetTimer()
		for range b.N {
			h.do(func() {
				*h.app.clock = h.app.clock.Add(100 * time.Millisecond)
				h.w.stepAnimation()
				h.w.produceFrame(true)
			})
		}
	})
}

// BenchmarkLargeTreeLabel measures a frame of 3000 non-virtual rows (6000
// text nodes) after one label changed: more text than the font system's
// base cache capacity, which must not reshape every string (D208).
func BenchmarkLargeTreeLabel(b *testing.B) {
	tick := 0
	v := newView(func(cx *Cx) Element {
		col := Div().ID("col").Column().Gap(2).OverflowYScroll().Grow(1)
		for i := 0; i < 3000; i++ {
			l := fmt.Sprint("row ", i)
			if i == 5 {
				l = fmt.Sprint("tick ", tick)
			}
			col.Child(Div().ID(fmt.Sprint("r", i)).Row().Gap(8).Child(Text(l).Grow(1)).Child(Text(fmt.Sprint(i * 7))))
		}
		return Div().Column().Child(col)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 800, Height: 600})
	defer h.Close()
	b.ReportAllocs()
	runtime.GC()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		tick++
		h.do(func() {
			h.w.invalidate(v)
			h.w.produceFrame(true)
		})
	}
}

// BenchmarkLargeTreeRowViews has the same rows as BenchmarkLargeTreeLabel,
// with one view per row and only the changing row invalidated.
func BenchmarkLargeTreeRowViews(b *testing.B) { benchmarkLargeTreeRowViews(b, false) }

// BenchmarkLargeTreeRowViewsAX is BenchmarkLargeTreeRowViews in a window
// that publishes accessibility: each frame publishes the changed tree.
func BenchmarkLargeTreeRowViewsAX(b *testing.B) { benchmarkLargeTreeRowViews(b, true) }

func benchmarkLargeTreeRowViews(b *testing.B, ax bool) {
	tick, prefix := 0, "row "
	rows := make([]*viewFunc, 3000)
	for i := range rows {
		rows[i] = newView(func(cx *Cx) Element {
			label := fmt.Sprint(prefix, i)
			if i == 5 {
				label = fmt.Sprint("tick ", tick)
			}
			return Div().ID(fmt.Sprint("r", i)).Row().Gap(8).
				Child(Text(label).Grow(1)).Child(Text(fmt.Sprint(i * 7)))
		})
	}
	v := newView(func(cx *Cx) Element {
		col := Div().ID("col").Column().Gap(2).OverflowYScroll().Grow(1)
		for _, row := range rows {
			col.Child(Embed(row))
		}
		return Div().Column().Child(col)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 800, Height: 600})
	defer h.Close()
	if ax {
		h.do(func() {
			// New rows, as if the window had published from the first
			// frame: the ones built before are not built for it.
			h.w.plat, h.w.surface, prefix = &fakeWindow{}, &countingSurface{}, "Row "
			for _, row := range rows {
				h.w.invalidate(row)
			}
			h.w.produceFrame(true)
		})
		defer h.do(func() { h.w.plat, h.w.surface, h.w.needsFrame = nil, nil, false })
	}
	if errs := h.Errors(); len(errs) != 0 {
		b.Fatal(errs)
	}
	b.ReportAllocs()
	runtime.GC()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		h.do(func() {
			tick++
			h.w.invalidate(rows[5])
			h.w.produceFrame(true)
		})
	}
	b.StopTimer()
	if errs := h.Errors(); len(errs) != 0 {
		b.Fatal(errs)
	}
}

// BenchmarkLargeTreeRestart is BenchmarkLargeTreeRowViews with the changing
// row invalidating the row before it, which the pass has already kept: every
// frame builds a second pass without keeping.
func BenchmarkLargeTreeRestart(b *testing.B) {
	tick, poke := 0, false
	rows := make([]*viewFunc, 3000)
	for i := range rows {
		rows[i] = newView(func(cx *Cx) Element {
			label := fmt.Sprint("row ", i)
			switch i {
			case 4:
				label = fmt.Sprint("tock ", tick)
			case 5:
				label = fmt.Sprint("tick ", tick)
				if poke {
					poke = false
					cx.w.invalidate(rows[4])
				}
			}
			return Div().ID(fmt.Sprint("r", i)).Row().Gap(8).
				Child(Text(label).ID("label").Grow(1)).Child(Text(fmt.Sprint(i * 7)))
		})
	}
	v := newView(func(cx *Cx) Element {
		col := Div().ID("col").Column().Gap(2).OverflowYScroll().Grow(1)
		for _, row := range rows {
			col.Child(Embed(row))
		}
		return Div().Column().Child(col)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 800, Height: 600})
	defer h.Close()
	if errs := h.Errors(); len(errs) != 0 {
		b.Fatal(errs)
	}
	b.ReportAllocs()
	runtime.GC()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		h.do(func() {
			tick++
			poke = true
			h.w.invalidate(rows[5])
			h.w.produceFrame(true)
		})
	}
	b.StopTimer()
	if errs := h.Errors(); len(errs) != 0 {
		b.Fatal(errs)
	}
	h.do(func() {
		if n := h.w.presented.byID.get("col/r4/label"); n == nil || n.text != fmt.Sprint("tock ", tick) {
			b.Fatalf("the frame shows the kept row: %v", n)
		}
	})
}

// BenchmarkLargeTreeHover moves the pointer between visible row buttons,
// without rendering any view. The smaller case exposes dependence on the
// total row count; each row has a separate view in both cases.
func BenchmarkLargeTreeHover(b *testing.B) {
	for _, count := range []int{300, 3000, 30000} {
		b.Run(fmt.Sprint(count), func(b *testing.B) {
			h := NewHeadless(largeTreeHoverView(count), HeadlessOptions{Width: 800, Height: 600})
			defer h.Close()
			if errs := h.Errors(); len(errs) != 0 {
				b.Fatal(errs)
			}
			points := hoverBenchmarkPoints(b, h, "col/r%d/button")
			renders := h.Renders()
			b.ReportAllocs()
			runtime.GC()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				h.do(func() {
					p := points[i%len(points)]
					h.w.pointer(platform.PointerEvent{Phase: platform.PointerMove, X: p.X, Y: p.Y})
					h.w.produceFrame(true)
				})
			}
			b.StopTimer()
			if errs := h.Errors(); len(errs) != 0 {
				b.Fatal(errs)
			}
			if got := h.Renders(); got != renders {
				b.Fatalf("hover rendered views: %d -> %d", renders, got)
			}
		})
	}
}

func largeTreeHoverView(count int) View {
	return largeTreeHoverViewWithHeader(count, nil)
}

func largeTreeHoverViewWithHeader(count int, header Element) View {
	rows := make([]View, count)
	for i := range rows {
		rows[i] = newView(func(cx *Cx) Element {
			return Div().ID(fmt.Sprint("r", i)).Child(Button("button", "Button"))
		})
	}
	return newView(func(cx *Cx) Element {
		col := Div().ID("col").Column().OverflowYScroll().Grow(1)
		for _, row := range rows {
			col.Child(Embed(row))
		}
		root := Div().Column()
		if header != nil {
			root.Child(header)
		}
		return root.Child(col)
	})
}

func listHoverView(count int) View {
	items := intKeys(count)
	return newView(func(cx *Cx) Element {
		return Div().Column().Child(List("list", Slice(items, rowKey), func(cx *Cx, item rowItem, index int) Element {
			return Div().Child(Button("button", "Button"))
		}).RowHeight(32).Grow(1))
	})
}

func hoverBenchmarkPoints(tb testing.TB, h *Headless, pattern string) [12]Point {
	tb.Helper()
	var points [12]Point
	var err error
	h.do(func() {
		for i := range points {
			id := fmt.Sprintf(pattern, i)
			n := h.w.presented.byID.get(id)
			if n == nil {
				err = fmt.Errorf("hover fixture has no %s", id)
				return
			}
			points[i] = n.bounds.Center()
			if !n.bounds.Intersect(n.clip).Contains(points[i]) {
				err = fmt.Errorf("hover fixture %s is outside the viewport", id)
				return
			}
		}
	})
	if err != nil {
		tb.Fatal(err)
	}
	return points
}

// BenchmarkListHover changes hover between the same visible rows while only
// the virtual list's total item count changes.
func BenchmarkListHover(b *testing.B) {
	for _, count := range []int{10000, 100000} {
		b.Run(fmt.Sprint(count), func(b *testing.B) {
			h := NewHeadless(listHoverView(count), HeadlessOptions{Width: 800, Height: 600})
			defer h.Close()
			if errs := h.Errors(); len(errs) != 0 {
				b.Fatal(errs)
			}
			points := hoverBenchmarkPoints(b, h, "list/%d/button")
			renders := h.Renders()
			b.ReportAllocs()
			runtime.GC()
			b.ResetTimer()
			for i := range b.N {
				h.do(func() {
					p := points[i%len(points)]
					h.w.pointer(platform.PointerEvent{Phase: platform.PointerMove, X: p.X, Y: p.Y})
					h.w.produceFrame(true)
				})
			}
			b.StopTimer()
			if errs := h.Errors(); len(errs) != 0 {
				b.Fatal(errs)
			}
			if got := h.Renders(); got != renders {
				b.Fatalf("hover rendered views: %d -> %d", renders, got)
			}
		})
	}
}

// BenchmarkLargeTreeHoverTransition measures animation frames after a hover
// event. Starting and settling transitions are outside the measured batches;
// every timed frame advances 8 ms within the button's default 120 ms transition.
func BenchmarkLargeTreeHoverTransition(b *testing.B) {
	b.Run("3000", func(b *testing.B) { benchmarkLargeTreeHoverTransition(b, nil) })
	b.Run("3000Tabs", func(b *testing.B) {
		benchmarkLargeTreeHoverTransition(b, Tabs("tabs", "a").Tab("a", "First").Tab("b", "Long second tab"))
	})
}

func benchmarkLargeTreeHoverTransition(b *testing.B, header Element) {
	h := NewHeadless(largeTreeHoverViewWithHeader(3000, header), HeadlessOptions{Width: 800, Height: 600, ManualClock: true})
	defer h.Close()
	if errs := h.Errors(); len(errs) != 0 {
		b.Fatal(errs)
	}
	points := hoverBenchmarkPoints(b, h, "col/r%d/button")
	renders := h.Renders()
	b.ReportAllocs()
	runtime.GC()
	b.ResetTimer()
	b.StopTimer()
	for done, batch := 0, 0; done < b.N; batch++ {
		h.Advance(200 * time.Millisecond)
		p := points[batch%len(points)]
		h.HoverAt(p.X, p.Y)
		if !h.Animating() {
			b.Fatal("default button color transition did not start")
		}
		var gen uint64
		h.do(func() { gen = h.w.presented.gen })
		frames := min(12, b.N-done)
		b.StartTimer()
		for range frames {
			h.Advance(8 * time.Millisecond)
		}
		b.StopTimer()
		var produced uint64
		var repainted bool
		h.do(func() {
			produced = h.w.presented.gen - gen
			repainted = h.w.presented.repainted
		})
		if produced != uint64(frames) {
			b.Fatalf("transition produced %d frames, want %d", produced, frames)
		}
		if !repainted {
			b.Fatal("hover color transition did not use the repaint path")
		}
		done += frames
	}
	if errs := h.Errors(); len(errs) != 0 {
		b.Fatal(errs)
	}
	if got := h.Renders(); got != renders {
		b.Fatalf("transition rendered views: %d -> %d", renders, got)
	}
}

// BenchmarkControlMotionFrame times only frame production. Input, state
// reset, synchronization with the headless loop and clock steps are untimed.
func BenchmarkControlMotionFrame(b *testing.B) {
	for _, control := range []string{"Menu", "Switch"} {
		b.Run(control, func(b *testing.B) {
			for _, phase := range []string{"Change", "Animation"} {
				b.Run(phase, func(b *testing.B) { benchmarkControlMotionFrame(b, control, phase) })
			}
		})
	}
}

func benchmarkControlMotionFrame(b *testing.B, control, phase string) {
	on := false
	root := newView(func(*Cx) Element {
		panel := Div().Column().SizeFull().Padding(10).AlignItems(Start)
		if control == "Menu" {
			return panel.Child(Button("target", "Actions").Menu(MenuItem{Title: "Copy", OnSelect: func(*Cx) {}}))
		}
		return panel.Child(Checkbox("target", on).Switch().OnToggle(func(_ *Cx, checked bool) { on = checked }))
	})
	h := NewHeadless(root, HeadlessOptions{Width: 400, Height: 300, ManualClock: true})
	defer h.Close()
	h.Focus("target")
	b.ReportAllocs()
	runtime.GC()
	b.ResetTimer()
	b.StopTimer()
	for range b.N {
		var produced, animating bool
		h.do(func() {
			w := h.w
			w.key(platform.KeyEvent{Down: true, Key: "enter"})
			if phase == "Animation" {
				w.produceFrame(true)
				*h.app.clock = h.app.clock.Add(16 * time.Millisecond)
				w.stepAnimation()
			}
			gen := w.presented.gen
			b.StartTimer()
			w.produceFrame(true)
			b.StopTimer()
			produced, animating = w.presented.gen > gen, w.presented.animating
		})
		if !produced || !animating {
			b.Fatalf("%s %s: produced=%v animating=%v", control, phase, produced, animating)
		}
		if control == "Menu" {
			if err := h.Press("escape"); err != nil {
				b.Fatal(err)
			}
		}
		h.Advance(time.Second)
	}
	if errs := h.Errors(); len(errs) != 0 {
		b.Fatal(errs)
	}
}

type animCase string

const (
	animStill       animCase = "Still"       // full frame without animation
	animStillLayout animCase = "StillLayout" // full frame with a resting AnimateLayout box
	animColor       animCase = "Color"       // one color transition
	animSpinner     animCase = "Spinner"     // one Spinner
	animLayout      animCase = "Layout"      // one AnimateLayout box resizing
	animEnter       animCase = "Enter"       // one box entering
	animExit        animCase = "Exit"        // one box exiting (ghost)
	animRAF         animCase = "RAF"         // one view requesting animation frames
	animValue       animCase = "Value"       // one Animated value read in Render
	animCanvas      animCase = "Canvas"      // one Animated value read in a Canvas
)

// animWindow is rows row views (as largeTreeHoverView) below a header view
// holding the single animated element of c; toggle starts the animation.
func animWindow(rows int, c animCase) (root View, header *viewFunc, toggle func()) {
	on := false
	var value Animated[float32]
	header = newView(func(cx *Cx) Element {
		hdr := Div().ID("hdr").Row().Gap(8).Height(40).Child(Button("btn", "Button"))
		box := Div().ID("box").Height(20).Width(100).Background(RGB(0x3366cc)).Radius(4).Child(Text("box"))
		switch c {
		case animColor:
			box.Transition(1e7 * time.Millisecond).Ease(Linear)
			if on {
				box.Background(RGB(0xcc3333))
			}
		case animSpinner:
			return hdr.Child(Spinner().ID("spin"))
		case animStillLayout, animLayout:
			box.AnimateLayout().Transition(1e7 * time.Millisecond).Ease(Linear)
			if on {
				box.Width(300)
			}
		case animEnter:
			if !on {
				return hdr
			}
			box.Enter(Motion{Y: 8}).Transition(1e7 * time.Millisecond).Ease(Linear)
		case animExit:
			if on {
				return hdr
			}
			box.Exit(Fade).Transition(1e7 * time.Millisecond).Ease(Linear)
		case animRAF:
			if on {
				cx.RequestAnimationFrame()
				box.Width(100 + float32(cx.Now().UnixMilli()%200))
			}
		case animValue, animCanvas:
			if on {
				value.AnimateTo(cx, 200, Timing{Duration: 1e7 * time.Millisecond, Easing: Linear})
			}
			if c == animValue {
				box.Width(100 + value.Value(cx))
				break
			}
			return hdr.Child(Canvas(func(p *Painter) { p.FillRect(0, 0, 100+value.Value(p), 20, RGB(0x3366cc)) }).ID("box").Width(300).Height(20))
		}
		return hdr.Child(box)
	})
	views := make([]View, rows)
	for i := range views {
		views[i] = newView(func(cx *Cx) Element {
			return Div().ID(fmt.Sprint("r", i)).Child(Button("button", "Button"))
		})
	}
	root = newView(func(cx *Cx) Element {
		col := Div().ID("col").Column().OverflowYScroll().Grow(1)
		for _, r := range views {
			col.Child(Embed(r))
		}
		return Div().Column().Child(Embed(header)).Child(col)
	})
	return root, header, func() { on = true }
}

// BenchmarkAnimFrame measures one frame of a single animated element above
// 300 or 3000 row views (ADR-020 §4, draft appendix A). Still and StillLayout
// are full frames (markDirty); the others are animation frames 8 ms apart
// (Spinner 100 ms, so every frame changes the picture).
func BenchmarkAnimFrame(b *testing.B) {
	cases := []animCase{animStill, animStillLayout, animColor, animSpinner, animLayout, animEnter, animExit, animRAF, animValue, animCanvas}
	for _, rows := range []int{300, 3000} {
		for _, c := range cases {
			b.Run(fmt.Sprintf("%s/%d", c, rows), func(b *testing.B) {
				root, header, toggle := animWindow(rows, c)
				h := NewHeadless(root, HeadlessOptions{Width: 800, Height: 600, ManualClock: true})
				defer h.Close()
				h.Advance(time.Second)
				still := c == animStill || c == animStillLayout
				if !still {
					update(h, header, toggle)
					h.Advance(8 * time.Millisecond)
					if !h.Animating() {
						b.Fatal("not animating")
					}
				}
				step := 8 * time.Millisecond
				if c == animSpinner {
					step = 100 * time.Millisecond
				}
				var gen uint64
				h.do(func() { gen = h.w.presented.gen })
				renders := h.Renders()
				b.ReportAllocs()
				runtime.GC()
				b.ResetTimer()
				for range b.N {
					if still {
						h.do(func() {
							h.w.markDirty()
							h.w.produceFrame(true)
						})
						continue
					}
					h.Advance(step)
				}
				b.StopTimer()
				var produced uint64
				h.do(func() { produced = h.w.presented.gen - gen })
				b.ReportMetric(float64(produced)/float64(b.N), "frames/op")
				b.ReportMetric(float64(h.Renders()-renders)/float64(b.N), "renders/op")
				if errs := h.Errors(); len(errs) != 0 {
					b.Fatal(errs)
				}
			})
		}
	}
}

// BenchmarkBuildSubtree measures the full builder on a 3000-row description.
// Layout, paint and semantics are excluded. The sub-benchmark keeps the name
// of the earlier comparison with cloning (removed in ADR-016 stage 5).
func BenchmarkBuildSubtree(b *testing.B) {
	b.Run("build", func(b *testing.B) {
		v := newView(func(cx *Cx) Element {
			col := Div().ID("rows").Column().Gap(2)
			for i := range 3000 {
				col.Child(Div().ID(fmt.Sprint("row", i)).Row().Gap(8).
					Child(Text(fmt.Sprint("label ", i)), Text(fmt.Sprint(i*7))))
			}
			return col
		})
		h := NewHeadless(v, HeadlessOptions{Width: 800, Height: 600})
		defer h.Close()
		if errs := h.Errors(); len(errs) != 0 {
			b.Fatal(errs)
		}
		var old *node
		var el Element
		h.do(func() {
			old, el = h.w.presented.root.children[0], h.w.views[v].el
		})
		var buildErr error
		b.ReportAllocs()
		runtime.GC()
		b.ResetTimer()
		h.do(func() {
			now, motionMode := h.app.now(), h.app.animationMode()
			for range b.N {
				h.w.passSeq++
				builder := &builder{w: h.w, tree: h.w.tree, th: h.app.theme, fonts: h.app.fonts,
					scale: h.w.scale, now: now, motionMode: motionMode,
					ids: map[string]*node{}, f: &frame{pass: h.w.passSeq, work: true}}
				builder.f.byID.base = builder.ids
				parent := *h.w.presented.parent(old)
				parent.children, parent.nodeFrame = nil, nodeFrame{zoom: 1}
				builder.f.root = builder.build(el, &parent, v, "", parent.ts, false)
				h.w.discardVersions()
				if len(builder.errs) != 0 {
					buildErr = builder.errs[0]
					return
				}
			}
		})
		b.StopTimer()
		b.ReportMetric(9001, "nodes/op")
		if buildErr != nil {
			b.Fatal(buildErr)
		}
	})
}

// BenchmarkTabsBuildLayout measures building text-only tabs, optionally with
// context menus, and separately layout with cold geometry caches.
func BenchmarkTabsBuildLayout(b *testing.B) {
	keys, titles := make([]string, 60), make([]string, 60)
	for i := range keys {
		keys[i], titles[i] = fmt.Sprint(i), fmt.Sprint("Document ", i)
	}
	tabs := func() *TabsElement {
		bar := Tabs("tabs", "0")
		for i, key := range keys {
			bar.Tab(key, titles[i])
		}
		return bar
	}
	v := newView(func(*Cx) Element { return tabs() })
	h := NewHeadless(v, HeadlessOptions{Width: 800, Height: 200, ManualClock: true})
	defer h.Close()
	build := func(b *testing.B, h *Headless, v View, tabs func() *TabsElement) {
		b.ReportAllocs()
		h.do(func() {
			w := h.w
			now, mode := h.app.now(), h.app.animationMode()
			b.ResetTimer()
			for range b.N {
				w.passSeq++
				pass := &builder{w: w, tree: w.tree, th: h.app.theme, fonts: h.app.fonts,
					scale: w.scale, now: now, motionMode: mode, ids: map[string]*node{},
					f: &frame{pass: w.passSeq, work: true}}
				pass.f.byID.base = pass.ids
				parent := *w.presented.root
				parent.children, parent.nodeFrame = nil, nodeFrame{zoom: 1}
				pass.f.root = pass.build(tabs(), &parent, v, "", parent.ts, false)
				w.discardVersions()
				if len(pass.errs) != 0 {
					b.Error(pass.errs[0])
					break
				}
			}
			b.StopTimer()
		})
	}
	b.Run("Build", func(b *testing.B) { build(b, h, v, tabs) })
	b.Run("BuildContextMenu", func(b *testing.B) {
		// The same benchmark file also builds on the reference revision.
		type contextMenuTabs interface {
			TabContextMenu(func(*Cx, string) []MenuItem) *TabsElement
		}
		if _, ok := any((*TabsElement)(nil)).(contextMenuTabs); !ok {
			b.Skip("per-tab context menus are unavailable")
		}
		items := func(*Cx, string) []MenuItem { return []MenuItem{{Title: "Copy"}} }
		withMenu := func() *TabsElement {
			return any(tabs()).(contextMenuTabs).TabContextMenu(items)
		}
		v := newView(func(*Cx) Element { return withMenu() })
		h := NewHeadless(v, HeadlessOptions{Width: 800, Height: 200, ManualClock: true})
		defer h.Close()
		build(b, h, v, withMenu)
	})
	b.Run("Layout", func(b *testing.B) {
		b.ReportAllocs()
		b.StopTimer()
		h.do(func() {
			w := h.w
			available := layout.Size[layout.AvailableSpace]{Width: layout.Definite(w.width), Height: layout.Definite(w.height)}
			opts := layout.Options{RoundingScale: w.scale}
			for range b.N {
				w.tree.InvalidateAll()
				b.StartTimer()
				err := w.tree.Compute(w.presented.root.lid, available, opts)
				b.StopTimer()
				if err != nil {
					b.Error(err)
					break
				}
			}
		})
	})
}

// BenchmarkSplitDragStep measures one pointer move during a controlled drag.
func BenchmarkSplitDragStep(b *testing.B) {
	side := float32(120)
	v := newView(func(cx *Cx) Element {
		return Split("split", Pane("side", Text("Files")).Size(side).
			OnResize(func(_ *Cx, px float32) { side = px }), Pane("main", Text("Editor")))
	})
	h := NewHeadless(v, HeadlessOptions{Width: 800, Height: 600})
	defer h.Close()
	h.PressAt(123, 50)
	b.ReportAllocs()
	runtime.GC()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		h.MoveAt(float32(133+(i%2)*10), 50)
	}
}

// BenchmarkSplitWindowResize measures one window resize with a fixed sidebar.
func BenchmarkSplitWindowResize(b *testing.B) {
	v := newView(func(cx *Cx) Element {
		return Split("split", Pane("side", Text("Files")).Size(120), Pane("main", Text("Editor")))
	})
	h := NewHeadless(v, HeadlessOptions{Width: 800, Height: 600})
	defer h.Close()
	b.ReportAllocs()
	runtime.GC()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		h.Resize(float32(810+(i%2)*10), 600, 1)
	}
}

// BenchmarkTextUnderlineHover repaints a wrapped selectable text as the
// pointer alternates between the text and the surrounding window.
func BenchmarkTextUnderlineHover(b *testing.B) {
	root := newView(func(*Cx) Element {
		return Div().Column().AlignItems(Start).Child(
			Text("Selectable text with enough words to wrap onto several lines when focused on a field value.").
				ID("value").Width(180).Selectable().
				HoverStyle(func(s *Style) { s.Underline(UnderlineDashed) }),
		)
	})
	h := NewHeadless(root, HeadlessOptions{Width: 400, Height: 240})
	defer h.Close()
	if errs := h.Errors(); len(errs) != 0 {
		b.Fatal(errs)
	}
	var layouts int
	h.do(func() {
		layouts = h.w.layouts
		if len(h.w.presented.byID.get("value").para.Lines) < 2 {
			b.Error("benchmark text did not wrap")
		}
	})
	inside, err := h.center("value")
	if err != nil {
		b.Fatal(err)
	}
	points := [2]Point{inside, {380, 220}}
	renders := h.Renders()
	b.ReportAllocs()
	runtime.GC()
	b.ResetTimer()
	for i := range b.N {
		h.do(func() {
			p := points[i%len(points)]
			h.w.pointer(platform.PointerEvent{Phase: platform.PointerMove, X: p.X, Y: p.Y})
			h.w.produceFrame(true)
		})
	}
	b.StopTimer()
	h.do(func() {
		if f := h.w.presented; !f.repainted || h.w.layouts != layouts || h.w.renders != renders {
			b.Error("hover did not stay on the repaint-only path")
		}
	})
	if errs := h.Errors(); len(errs) != 0 {
		b.Fatal(errs)
	}
}

// BenchmarkWithThemeSwitch measures switching only a local WithTheme card
// inside a window whose large sibling view remains cached and reused.
func BenchmarkWithThemeSwitch(b *testing.B) {
	lightAccentA := *DarkTheme()
	lightAccentB := *DarkTheme()
	lightAccentB.Accent = RGB(0x22aa66)

	var staticBuilds int
	staticSibling := newView(func(*Cx) Element {
		staticBuilds++
		col := Div().ID("sibling").Column().Gap(2)
		for i := range 200 {
			col.Child(Div().ID(fmt.Sprintf("r%d", i)).Row().Gap(4).Child(
				Text(fmt.Sprintf("Item %d", i)).ID("lbl"),
				Button("btn", "OK"),
			))
		}
		return col
	})

	useB := false
	cardReader := newView(func(cx *Cx) Element {
		th := cx.Theme()
		return Div().ID("card").Column().Gap(6).Padding(8).Background(th.Surface).Child(
			Text("Scoped Card").ID("title"),
			Button("act", "Apply").Primary(),
			Div().ID("accent").Height(8).Background(th.Accent),
		)
	})

	root := newView(func(*Cx) Element {
		th := &lightAccentA
		if useB {
			th = &lightAccentB
		}
		return Div().ID("root").Row().Gap(8).Child(
			Embed(staticSibling),
			WithTheme(th, func(*Cx) Element {
				return Embed(cardReader)
			}),
		)
	})

	h := NewHeadless(root, HeadlessOptions{Width: 800, Height: 600})
	defer h.Close()
	if errs := h.Errors(); len(errs) != 0 {
		b.Fatal(errs)
	}
	beforeSibling := staticBuilds
	b.ReportAllocs()
	runtime.GC()
	b.ResetTimer()
	for range b.N {
		update(h, root, func() { useB = !useB })
	}
	b.StopTimer()
	if staticBuilds != beforeSibling {
		b.Fatalf("static sibling rebuilt during scoped theme switch: %d -> %d", beforeSibling, staticBuilds)
	}
	if errs := h.Errors(); len(errs) != 0 {
		b.Fatal(errs)
	}
}
