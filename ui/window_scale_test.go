package ui

import (
	"fmt"
	"math"
	"sync/atomic"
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
			defer h.Close()
			noErrors(t, h)
			var win *Window
			var captured *Cx
			var detachedScale, detachedWinScale float32
			h.do(func() {
				win = h.Window()
				captured = &Cx{w: h.w, view: v}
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
			if got := captured.WindowScale(); got != 1 {
				t.Fatalf("closed Cx.WindowScale = %v, want 1", got)
			}
		})
	}

	t.Run("close_inside_handler", func(t *testing.T) {
		var beforeClose, afterClose float32
		v := newView(func(cx *Cx) Element {
			return Button("close", "Close").OnClick(func(cx *Cx) {
				beforeClose = cx.WindowScale()
				cx.Window().Close()
				afterClose = cx.WindowScale()
			})
		})
		h := NewHeadless(v, HeadlessOptions{Width: 320, Height: 240, Scale: 2, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)
		if err := h.Click("close"); err != nil {
			t.Fatal(err)
		}
		if beforeClose != 2 || afterClose != 1 {
			t.Fatalf("handler WindowScale before/after Close = (%v, %v), want (2, 1)", beforeClose, afterClose)
		}
	})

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
		n := h.Find("root/reader")
		if lastScale != scale || n == nil || n.Label != wantLabel {
			t.Fatalf("scale=%v node=%+v, want %v %q", lastScale, n, scale, wantLabel)
		}
		var winScale float32
		h.do(func() {
			winScale = h.Window().Scale()
		})
		if winScale != scale {
			t.Fatalf("Window.Scale = %v, want %v", winScale, scale)
		}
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
	n := h.Find("root/scale")
	if renders != 2 || builds != 2 || n == nil || n.Label != "2" {
		t.Fatalf("component scale resize: renders=%d builds=%d node=%+v", renders, builds, n)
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
	n1, n2 := h.Find("scale"), ws[1].Find("scale")
	if renders[first] != 1 || renders[second] != 2 || n1 == nil || n1.Label != "1" || n2 == nil || n2.Label != "2" {
		t.Fatalf("renders %v, nodes %+v and %+v", renders, n1, n2)
	}
}

var (
	obsScaleCounts [4]atomic.Int64
	obsScaleLast   [4]atomic.Uint32
)

func resetObsScaleSlot(t *testing.T, id int) {
	t.Helper()
	obsScaleCounts[id].Store(0)
	obsScaleLast[id].Store(0)
	t.Cleanup(func() {
		obsScaleCounts[id].Store(0)
		obsScaleLast[id].Store(0)
	})
}

func obsScaleCount(id int) int64 { return obsScaleCounts[id].Load() }

func obsScaleLastValue(id int) float32 { return math.Float32frombits(obsScaleLast[id].Load()) }

type obsScaleComp struct {
	ComponentBase
	Observed
	readScale bool
	divOnly   bool
	counterID int
}

func (c *obsScaleComp) Build(cx *Cx) Element {
	if !cx.w.rechecking {
		obsScaleCounts[c.counterID].Add(1)
	}
	if c.readScale {
		s := cx.WindowScale()
		if !cx.w.rechecking {
			obsScaleLast[c.counterID].Store(math.Float32bits(s))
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
	const (
		slotScale = 0
		slotPlain = 1
	)
	resetObsScaleSlot(t, slotScale)
	resetObsScaleSlot(t, slotPlain)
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
			&obsScaleComp{readScale: true, counterID: slotScale},
			&obsScaleComp{readScale: false, counterID: slotPlain},
		)
	})
	h := NewHeadless(root, HeadlessOptions{Width: 400, Height: 300, Scale: 1, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	// Re-rendering the parent skips all four boundaries and replays viewDepWindowScale.
	h.Run(func(*App) { h.w.invalidate(root) })
	noErrors(t, h)
	if memoScaleBuilds != 1 || memoPlainBuilds != 1 || obsScaleCount(slotScale) != 1 || obsScaleCount(slotPlain) != 1 {
		t.Fatalf("plain rerender rebuilt: memoScale=%d memoPlain=%d obsScale=%d obsPlain=%d",
			memoScaleBuilds, memoPlainBuilds, obsScaleCount(slotScale), obsScaleCount(slotPlain))
	}
	var rootDeps viewWindowDeps
	h.do(func() {
		rootDeps = h.w.views[root].windowDeps
	})
	if rootDeps&viewDepWindowScale == 0 {
		t.Fatalf("root windowDeps missing viewDepWindowScale after skip replay: %#x", rootDeps)
	}

	// A size-only change rebuilds none of the four boundaries.
	h.Resize(520, 360, 1)
	noErrors(t, h)
	if memoScaleBuilds != 1 || memoPlainBuilds != 1 || obsScaleCount(slotScale) != 1 || obsScaleCount(slotPlain) != 1 {
		t.Fatalf("size-only resize rebuilt: memoScale=%d memoPlain=%d obsScale=%d obsPlain=%d",
			memoScaleBuilds, memoPlainBuilds, obsScaleCount(slotScale), obsScaleCount(slotPlain))
	}

	// A scale change rebuilds only the Memo and Observed readers.
	h.Resize(520, 360, 2)
	noErrors(t, h)
	if memoScaleBuilds != 2 || memoPlainBuilds != 1 || obsScaleCount(slotScale) != 2 || obsScaleCount(slotPlain) != 1 {
		t.Fatalf("scale change builds: memoScale=%d memoPlain=%d obsScale=%d obsPlain=%d",
			memoScaleBuilds, memoPlainBuilds, obsScaleCount(slotScale), obsScaleCount(slotPlain))
	}
	memoNode, obsNode := h.Find("root/memo-scale"), h.Find("root/obs-scale")
	if memoNode == nil || memoNode.Label != "2" || obsNode == nil || obsNode.Label != "2" {
		t.Fatalf("nodes after scale change: memo=%+v obs=%+v", memoNode, obsNode)
	}
}

func TestWindowScaleInvalidInitialScaleStillSubscribes(t *testing.T) {
	setup := func(t *testing.T, slotID int) (
		h *Headless,
		counts func() (viewR, compB, measureR, memoB int, obsB int64),
		values func() (viewS, compS, memoS, obsS float32, measured Size),
		owners map[string]View,
	) {
		t.Helper()
		resetObsScaleSlot(t, slotID)
		var mounted bool
		var viewRenders, compBuilds, measureRenders, memoBuilds int
		var lastViewScale, lastCompScale, lastMemoScale float32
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
		compView := newView(func(cx *Cx) Element {
			return Div().ID("comp-host").Child(&windowScaleDivComponent{builds: &compBuilds, last: &lastCompScale})
		})
		memoView := newView(func(cx *Cx) Element {
			return Div().ID("memo-host").Child(Memo("memo-scale", func(cx *Cx) Element {
				s := cx.WindowScale()
				if !cx.w.rechecking {
					memoBuilds++
					lastMemoScale = s
				}
				return Div().ID("memo")
			}))
		})
		obsView := newView(func(cx *Cx) Element {
			return Div().ID("obs-host").Child(&obsScaleComp{readScale: true, divOnly: true, counterID: slotID})
		})
		root := newView(func(cx *Cx) Element {
			if !mounted {
				return Div().ID("root")
			}
			return Div().ID("root").Child(
				Embed(readerView),
				Embed(measureView),
				Embed(compView),
				Embed(memoView),
				Embed(obsView),
			)
		})
		owners = map[string]View{
			"reader":  readerView,
			"measure": measureView,
			"comp":    compView,
			"memo":    memoView,
			"obs":     obsView,
		}
		h = NewHeadless(root, HeadlessOptions{Width: 400, Height: 300, Scale: 1, verifyIncremental: true})
		t.Cleanup(h.Close)
		noErrors(t, h)
		if viewRenders != 0 || compBuilds != 0 || measureRenders != 0 || memoBuilds != 0 || obsScaleCount(slotID) != 0 {
			t.Fatalf("subscribers ran before mount at zero scale")
		}

		// Mount all subscribers for the first time while w.scale == 0.
		h.do(func() {
			h.w.scale = 0
			mounted = true
			h.w.invalidate(root)
		})
		h.Settle()
		noErrors(t, h)
		if viewRenders != 1 || compBuilds != 1 || measureRenders != 1 || memoBuilds != 1 || obsScaleCount(slotID) != 1 {
			t.Fatalf("initial mount at zero scale builds: view=%d comp=%d measure=%d memo=%d obs=%d, want all 1",
				viewRenders, compBuilds, measureRenders, memoBuilds, obsScaleCount(slotID))
		}
		if lastViewScale != 1 || lastCompScale != 1 || lastMemoScale != 1 || obsScaleLastValue(slotID) != 1 {
			t.Fatalf("zero scale values: view=%v comp=%v memo=%v obs=%v, want all 1",
				lastViewScale, lastCompScale, lastMemoScale, obsScaleLastValue(slotID))
		}
		if math.IsNaN(float64(lastMeasured.Width)) || math.IsInf(float64(lastMeasured.Width), 0) || lastMeasured.Width <= 0 {
			t.Fatalf("zero scale: MeasureText returned invalid size %+v", lastMeasured)
		}
		h.do(func() {
			for name, v := range owners {
				e := h.w.views[v]
				if e == nil || e.windowDeps&viewDepWindowScale == 0 {
					t.Errorf("zero scale: owner %s missing viewDepWindowScale", name)
				}
			}
		})
		counts = func() (int, int, int, int, int64) {
			return viewRenders, compBuilds, measureRenders, memoBuilds, obsScaleCount(slotID)
		}
		values = func() (float32, float32, float32, float32, Size) {
			return lastViewScale, lastCompScale, lastMemoScale, obsScaleLastValue(slotID), lastMeasured
		}
		return h, counts, values, owners
	}

	t.Run("zero_to_two", func(t *testing.T) {
		h, counts, values, _ := setup(t, 2)
		h.Resize(400, 300, 2)
		noErrors(t, h)
		vr, cb, mr, mb, ob := counts()
		if vr != 2 || cb != 2 || mr != 2 || mb != 2 || ob != 2 {
			t.Fatalf("0 -> 2 missed invalidation: view=%d comp=%d measure=%d memo=%d obs=%d, want all 2",
				vr, cb, mr, mb, ob)
		}
		vs, cs, ms, os, _ := values()
		if vs != 2 || cs != 2 || ms != 2 || os != 2 {
			t.Fatalf("0 -> 2 values: view=%v comp=%v memo=%v obs=%v, want all 2", vs, cs, ms, os)
		}
	})

	t.Run("zero_to_one_and_skip_env_normalization", func(t *testing.T) {
		h, counts, _, owners := setup(t, 3)
		// Non-finite builder scales normalize to 1 in skipEnvSnapshot so NaN
		// never causes spurious Memo/Observed rebuild loops.
		h.do(func() {
			for _, bad := range []float32{0, -1, float32(math.NaN()), float32(math.Inf(1))} {
				b := &builder{w: h.w, scale: bad}
				env := b.snapshotSkipEnv(skipDepWindowScale, LayoutDirectionLeftToRight)
				if env.windowScale != 1 || !b.skipEnvMatches(&env, LayoutDirectionLeftToRight) {
					t.Errorf("skipEnvSnapshot(%v): got %v match=%v, want 1 true",
						bad, env.windowScale, b.skipEnvMatches(&env, LayoutDirectionLeftToRight))
				}
			}
		})
		h.Resize(400, 300, 1)
		noErrors(t, h)
		_, _, _, mb, ob := counts()
		if mb != 1 || ob != 1 {
			t.Fatalf("0 -> 1 rebuilt Memo/Observed unexpectedly: memo=%d obs=%d, want 1 1", mb, ob)
		}
		h.do(func() {
			for _, name := range []string{"memo", "obs"} {
				e := h.w.views[owners[name]]
				if e == nil || e.windowDeps&viewDepWindowScale == 0 {
					t.Errorf("0 -> 1 skip replay lost viewDepWindowScale on %s", name)
				}
			}
		})
	})
}
