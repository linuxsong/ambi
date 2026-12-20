package ui

import (
	"fmt"
	"math"
	"testing"
)

func TestWindowScaleQueriesAndGuards(t *testing.T) {
	var nilWin *Window
	if got := nilWin.Scale(); got != 1 {
		t.Fatalf("nil Window.Scale = %v, want 1", got)
	}
	if got := (&Window{}).Scale(); got != 1 {
		t.Fatalf("zero Window.Scale = %v, want 1", got)
	}
	var nilCx *Cx
	if got := nilCx.WindowScale(); got != 1 {
		t.Fatalf("nil Cx.WindowScale = %v, want 1", got)
	}
	if got := (&Cx{}).WindowScale(); got != 1 {
		t.Fatalf("zero Cx.WindowScale = %v, want 1", got)
	}

	for _, scale := range []float32{1, 1.5, 2} {
		t.Run(fmt.Sprintf("scale_%g", scale), func(t *testing.T) {
			var cxScale float32
			v := newView(func(cx *Cx) Element {
				cxScale = cx.WindowScale()
				return Text(fmt.Sprint(cxScale)).ID("scale")
			})
			h := NewHeadless(v, HeadlessOptions{Width: 320, Height: 240, Scale: scale, verifyIncremental: true})
			noErrors(t, h)
			var win *Window
			var detachedScale, detachedWinScale float32
			h.do(func() {
				win = h.Window()
				if got := win.Scale(); got != scale {
					t.Errorf("live Window.Scale = %v, want %v", got, scale)
				}
				detachedRT := h.app.appContext()
				detachedWinScale = (&Window{rt: detachedRT}).Scale()
				detachedScale = (&Cx{w: detachedRT}).WindowScale()
			})
			if cxScale != scale {
				t.Fatalf("Cx.WindowScale = %v, want %v", cxScale, scale)
			}
			if detachedWinScale != 1 || detachedScale != 1 {
				t.Fatalf("detached scales = (%v, %v), want (1, 1)", detachedWinScale, detachedScale)
			}
			h.Close()
			if got := win.Scale(); got != 1 {
				t.Fatalf("closed Window.Scale = %v, want 1", got)
			}
		})
	}

	t.Run("non_positive_and_non_finite", func(t *testing.T) {
		v := newView(func(cx *Cx) Element {
			return Div().ID("root")
		})
		h := NewHeadless(v, HeadlessOptions{Width: 320, Height: 240, Scale: 1.5})
		defer h.Close()
		noErrors(t, h)
		for _, bad := range []float32{0, -2, float32(math.NaN()), float32(math.Inf(1)), float32(math.Inf(-1))} {
			h.do(func() {
				h.w.scale = bad
				if got := h.Window().Scale(); got != 1 {
					t.Errorf("Window.Scale(%v) = %v, want 1", bad, got)
				}
				if got := (&Cx{w: h.w, view: v}).WindowScale(); got != 1 {
					t.Errorf("Cx.WindowScale(%v) = %v, want 1", bad, got)
				}
			})
		}
	})
}

func TestWindowScaleRendersOnlyReadingViews(t *testing.T) {
	var readerRenders, siblingRenders, rootRenders int
	var lastScale float32
	reader := newView(func(cx *Cx) Element {
		scale := cx.WindowScale()
		if !cx.w.rechecking {
			readerRenders++
			lastScale = scale
		}
		return Text(fmt.Sprintf("%g", scale)).ID("reader")
	})
	sibling := newView(func(cx *Cx) Element {
		if !cx.w.rechecking {
			siblingRenders++
		}
		return Text("sibling").ID("sibling")
	})
	root := newView(func(cx *Cx) Element {
		if !cx.w.rechecking {
			rootRenders++
		}
		return Div().ID("root").Row().Child(Embed(reader), Embed(sibling))
	})
	h := NewHeadless(root, HeadlessOptions{Width: 400, Height: 300, Scale: 1, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	check := func(width, height, scale float32, wantReader int, wantLabel string) {
		t.Helper()
		h.Resize(width, height, scale)
		noErrors(t, h)
		if readerRenders != wantReader || rootRenders != 1 || siblingRenders != 1 {
			t.Fatalf("renders reader=%d root=%d sibling=%d, want %d 1 1",
				readerRenders, rootRenders, siblingRenders, wantReader)
		}
		if lastScale != scale || h.Find("root/reader").Label != wantLabel {
			t.Fatalf("scale=%v label=%q, want %v %q", lastScale, h.Find("root/reader").Label, scale, wantLabel)
		}
		h.do(func() {
			if got := h.Window().Scale(); got != scale {
				t.Fatalf("Window.Scale = %v, want %v", got, scale)
			}
		})
	}
	check(400, 300, 1.5, 2, "1.5")
	check(520, 360, 1.5, 2, "1.5")
	check(520, 360, 2, 3, "2")
	check(520, 360, 1, 4, "1")
}

func TestWindowScaleDependencyFollowsLatestRender(t *testing.T) {
	read, renders := true, 0
	v := newView(func(cx *Cx) Element {
		if !cx.w.rechecking {
			renders++
		}
		if read {
			_ = cx.WindowScale()
		}
		return Text("scale").ID("scale")
	})
	h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 300, Scale: 1, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	update(h, v, func() { read = false })
	h.Resize(400, 300, 2)
	noErrors(t, h)
	if renders != 2 {
		t.Fatalf("scale resize rendered a view that no longer reads WindowScale: %d renders", renders)
	}
	update(h, v, func() { read = true })
	h.Resize(400, 300, 1.5)
	noErrors(t, h)
	if renders != 4 {
		t.Fatalf("scale resize did not render the view that reads WindowScale again: %d renders", renders)
	}
}

type windowScaleComponent struct {
	ComponentBase
	builds *int
}

func (c *windowScaleComponent) Build(cx *Cx) Element {
	if !cx.w.rechecking {
		*c.builds++
	}
	return Text(fmt.Sprintf("%g", cx.WindowScale())).ID("scale")
}

func TestWindowScaleComponentBuildSubscribesOwner(t *testing.T) {
	renders, builds := 0, 0
	v := newView(func(cx *Cx) Element {
		if !cx.w.rechecking {
			renders++
		}
		return Div().ID("root").Child(&windowScaleComponent{builds: &builds})
	})
	h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 300, Scale: 1, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	h.Resize(500, 300, 1)
	noErrors(t, h)
	if renders != 1 || builds != 1 {
		t.Fatalf("size-only resize rendered %d times and built %d times", renders, builds)
	}
	h.Resize(500, 300, 2)
	noErrors(t, h)
	if renders != 2 || builds != 2 || h.Find("root/scale").Label != "2" {
		t.Fatalf("component scale resize: renders=%d builds=%d label=%q", renders, builds, h.Find("root/scale").Label)
	}
}

func TestWindowScaleHandlersDoNotSubscribe(t *testing.T) {
	renders := 0
	var clicked float32
	v := newView(func(cx *Cx) Element {
		if !cx.w.rechecking {
			renders++
		}
		return Button("scale", "Scale").OnClick(func(cx *Cx) { clicked = cx.WindowScale() })
	})
	h := NewHeadless(v, HeadlessOptions{Width: 320, Height: 240, Scale: 1.5, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	if err := h.Click("scale"); err != nil {
		t.Fatal(err)
	}
	if clicked != 1.5 || renders != 2 {
		t.Fatalf("handler got %v after %d renders", clicked, renders)
	}
	h.Resize(320, 240, 2)
	noErrors(t, h)
	if renders != 2 {
		t.Fatalf("handler read subscribed the view: %d renders", renders)
	}
	if err := h.Click("scale"); err != nil {
		t.Fatal(err)
	}
	if clicked != 2 {
		t.Fatalf("handler got %v after scale change, want 2", clicked)
	}
}

func TestWindowScaleUsesEachWindow(t *testing.T) {
	renders := map[string]int{}
	shared := newView(func(cx *Cx) Element {
		scale := cx.WindowScale()
		if !cx.w.rechecking {
			renders[cx.Window().ID()]++
		}
		return Text(fmt.Sprintf("%g", scale)).ID("scale")
	})
	h := NewHeadless(shared, HeadlessOptions{Width: 400, Height: 300, Scale: 1, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)
	var first, second string
	h.Run(func(app *App) {
		first = h.Window().ID()
		second = app.OpenWindow(WindowOptions{Width: 400, Height: 300}, shared).ID()
	})
	ws := h.Windows()
	if len(ws) != 2 {
		t.Fatalf("%d windows", len(ws))
	}
	noErrors(t, ws[1])
	ws[1].Resize(400, 300, 2)
	noErrors(t, ws[1])
	if renders[first] != 1 || renders[second] != 2 || h.Find("scale").Label != "1" || ws[1].Find("scale").Label != "2" {
		t.Fatalf("renders %v, labels %q and %q", renders, h.Find("scale").Label, ws[1].Find("scale").Label)
	}
}

var (
	obsScaleCounts [3]int
	obsScaleLast   [3]float32
)

type obsScaleComp struct {
	ComponentBase
	Observed
	readScale bool
	divOnly   bool
	counterID int
}

func (c *obsScaleComp) Build(cx *Cx) Element {
	if !cx.w.rechecking {
		obsScaleCounts[c.counterID]++
	}
	if c.readScale {
		s := cx.WindowScale()
		if !cx.w.rechecking {
			obsScaleLast[c.counterID] = s
		}
		if c.divOnly {
			return Div().ID("obs-scale")
		}
		return Text(fmt.Sprintf("%g", s)).ID("obs-scale")
	}
	return Text("static").ID("obs-plain")
}

type windowScaleDivComponent struct {
	ComponentBase
	builds *int
	last   *float32
}

func (c *windowScaleDivComponent) Build(cx *Cx) Element {
	s := cx.WindowScale()
	if !cx.w.rechecking {
		*c.builds++
		*c.last = s
	}
	return Div().ID("scale")
}

func TestWindowScaleMemoAndObservedGranularInvalidation(t *testing.T) {
	obsScaleCounts = [3]int{}
	obsScaleLast = [3]float32{}
	var memoScaleBuilds, memoPlainBuilds int
	root := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().Child(
			Memo("memo-scale", func(cx *Cx) Element {
				if !cx.w.rechecking {
					memoScaleBuilds++
				}
				return Text(fmt.Sprintf("%g", cx.WindowScale())).ID("memo-scale")
			}),
			Memo("memo-plain", func(cx *Cx) Element {
				if !cx.w.rechecking {
					memoPlainBuilds++
				}
				return Text("plain").ID("memo-plain")
			}),
			&obsScaleComp{readScale: true, counterID: 0},
			&obsScaleComp{readScale: false, counterID: 1},
		)
	})
	h := NewHeadless(root, HeadlessOptions{Width: 400, Height: 300, Scale: 1, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	// Re-rendering the parent skips all four boundaries and replays viewDepWindowScale.
	h.Run(func(*App) { h.w.invalidate(root) })
	noErrors(t, h)
	if memoScaleBuilds != 1 || memoPlainBuilds != 1 || obsScaleCounts[0] != 1 || obsScaleCounts[1] != 1 {
		t.Fatalf("plain rerender rebuilt: memoScale=%d memoPlain=%d obsScale=%d obsPlain=%d",
			memoScaleBuilds, memoPlainBuilds, obsScaleCounts[0], obsScaleCounts[1])
	}
	h.do(func() {
		if deps := h.w.views[root].windowDeps; deps&viewDepWindowScale == 0 {
			t.Fatalf("root windowDeps missing viewDepWindowScale after skip replay: %#x", deps)
		}
	})

	// A size-only change rebuilds none of the four boundaries.
	h.Resize(520, 360, 1)
	noErrors(t, h)
	if memoScaleBuilds != 1 || memoPlainBuilds != 1 || obsScaleCounts[0] != 1 || obsScaleCounts[1] != 1 {
		t.Fatalf("size-only resize rebuilt: memoScale=%d memoPlain=%d obsScale=%d obsPlain=%d",
			memoScaleBuilds, memoPlainBuilds, obsScaleCounts[0], obsScaleCounts[1])
	}

	// A scale change rebuilds only the Memo and Observed readers.
	h.Resize(520, 360, 2)
	noErrors(t, h)
	if memoScaleBuilds != 2 || memoPlainBuilds != 1 || obsScaleCounts[0] != 2 || obsScaleCounts[1] != 1 {
		t.Fatalf("scale change builds: memoScale=%d memoPlain=%d obsScale=%d obsPlain=%d",
			memoScaleBuilds, memoPlainBuilds, obsScaleCounts[0], obsScaleCounts[1])
	}
	if h.Find("root/memo-scale").Label != "2" || h.Find("root/obs-scale").Label != "2" {
		t.Fatalf("labels after scale change: memo=%q obs=%q",
			h.Find("root/memo-scale").Label, h.Find("root/obs-scale").Label)
	}
}

func TestWindowScaleInvalidInitialScaleStillSubscribes(t *testing.T) {
	obsScaleCounts = [3]int{}
	obsScaleLast = [3]float32{}
	var viewRenders, compBuilds, measureRenders, memoBuilds int
	var lastViewScale, lastCompScale float32
	var lastMeasured Size
	readerView := newView(func(cx *Cx) Element {
		s := cx.WindowScale()
		if !cx.w.rechecking {
			viewRenders++
			lastViewScale = s
		}
		return Div().ID("reader")
	})
	measureView := newView(func(cx *Cx) Element {
		sz := cx.MeasureText("Scale", TextStyle{Size: 14})
		if !cx.w.rechecking {
			measureRenders++
			lastMeasured = sz
		}
		return Div().ID("measure")
	})
	root := newView(func(cx *Cx) Element {
		return Div().ID("root").Child(
			Embed(readerView),
			Embed(measureView),
			&windowScaleDivComponent{builds: &compBuilds, last: &lastCompScale},
			Memo("memo-scale", func(cx *Cx) Element {
				if !cx.w.rechecking {
					memoBuilds++
				}
				_ = cx.WindowScale()
				return Div().ID("memo")
			}),
			&obsScaleComp{readScale: true, divOnly: true, counterID: 2},
		)
	})

	h := NewHeadless(root, HeadlessOptions{Width: 400, Height: 300, Scale: 1})
	defer h.Close()
	noErrors(t, h)

	// Force a non-positive scale before rebuilding subscribers; effective scale
	// must stay 1 while still recording window-scale dependencies.
	h.do(func() {
		h.w.scale = 0
		h.w.invalidate(readerView)
		h.w.invalidate(measureView)
		h.w.invalidate(root)
	})
	h.Settle()
	noErrors(t, h)
	if lastViewScale != 1 {
		t.Fatalf("zero scale: reader saw %v, want 1", lastViewScale)
	}
	if math.IsNaN(float64(lastMeasured.Width)) || math.IsInf(float64(lastMeasured.Width), 0) || lastMeasured.Width <= 0 {
		t.Fatalf("zero scale: MeasureText returned invalid size %+v", lastMeasured)
	}
	h.do(func() {
		for name, v := range map[string]View{"reader": readerView, "measure": measureView, "root": root} {
			if deps := h.w.views[v].windowDeps; deps&viewDepWindowScale == 0 {
				t.Errorf("zero scale: view %s missing viewDepWindowScale", name)
			}
		}
		// Non-finite builder scales normalize to 1 in skipEnvSnapshot so NaN
		// never causes spurious Memo/Observed rebuild loops.
		for _, bad := range []float32{0, -1, float32(math.NaN()), float32(math.Inf(1))} {
			b := &builder{w: h.w, scale: bad}
			env := b.snapshotSkipEnv(skipDepWindowScale, LayoutDirectionLeftToRight)
			if env.windowScale != 1 || !b.skipEnvMatches(&env, LayoutDirectionLeftToRight) {
				t.Errorf("skipEnvSnapshot(%v): got %v match=%v, want 1 true",
					bad, env.windowScale, b.skipEnvMatches(&env, LayoutDirectionLeftToRight))
			}
		}
	})

	// Transitioning from 0 -> 1 keeps effective scale at 1, so Memo/Observed do
	// not spuriously rebuild on parent re-render.
	memoBefore, obsBefore := memoBuilds, obsScaleCounts[2]
	h.Resize(400, 300, 1)
	noErrors(t, h)
	if memoBuilds != memoBefore || obsScaleCounts[2] != obsBefore {
		t.Fatalf("0 -> 1 rebuilt Memo/Observed unexpectedly: memo %d->%d obs %d->%d",
			memoBefore, memoBuilds, obsBefore, obsScaleCounts[2])
	}

	// Transitioning from 0 -> 2 invalidates every subscriber and updates them.
	h.do(func() {
		h.w.scale = 0
		h.w.invalidate(readerView)
		h.w.invalidate(measureView)
		h.w.invalidate(root)
	})
	h.Settle()
	noErrors(t, h)
	vr, cb, mr, mb, ob := viewRenders, compBuilds, measureRenders, memoBuilds, obsScaleCounts[2]
	h.Resize(400, 300, 2)
	noErrors(t, h)
	if viewRenders != vr+1 || compBuilds != cb+1 || measureRenders != mr+1 || memoBuilds != mb+1 || obsScaleCounts[2] != ob+1 {
		t.Fatalf("0 -> 2 missed invalidation: view %d->%d comp %d->%d measure %d->%d memo %d->%d obs %d->%d",
			vr, viewRenders, cb, compBuilds, mr, measureRenders, mb, memoBuilds, ob, obsScaleCounts[2])
	}
	if lastViewScale != 2 || lastCompScale != 2 || obsScaleLast[2] != 2 {
		t.Fatalf("0 -> 2 values: view=%v comp=%v obs=%v", lastViewScale, lastCompScale, obsScaleLast[2])
	}
}
