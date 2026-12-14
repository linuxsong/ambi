package ui

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"math"
	"sync"
	"testing"

	"github.com/linuxsong/ambi/internal/paint"
	"github.com/linuxsong/ambi/internal/uibridge"
)

func buildTestSealedPoly(points int, closed bool, scaleY float32) uibridge.SealedPath {
	return uibridge.NewSealedPath(points+2, (points+2)*2, func(s uibridge.PathSink) {
		for i := range points {
			x := float32(i) * 4
			y := 80 + scaleY*float32(math.Sin(float64(i)*0.2))
			if i == 0 {
				s.MoveTo(x, y)
			} else {
				s.LineTo(x, y)
			}
		}
		if closed {
			s.LineTo(float32(points-1)*4, 160)
			s.LineTo(0, 160)
			s.Close()
		}
	})
}

type sealedHarnessView struct {
	ComponentBase
	line     uibridge.SealedPath
	area     uibridge.SealedPath
	gradArea uibridge.SealedPath
	rounded  bool
	rotate   bool
	clipPath bool
	fail     bool
}

func (v *sealedHarnessView) Render(cx *Cx) Element {
	if v.fail {
		panic("injected frame build failure")
	}
	inner := Div().
		Width(520).
		Height(900).
		Background(RGB(0xf8fafc)).
		Child(
			Canvas(func(p *Painter) {
				drawBody := func() {
					// Fill area solid, gradient area below it, and stroke line across both.
					p.Save()
					p.Translate(20, 40)
					uibridge.FillSealedColor(p, v.area, uibridge.SealedColor{R: 0.2, G: 0.5, B: 0.9, A: 0.4})
					p.Restore()

					p.Save()
					p.Translate(20, 95)
					uibridge.FillSealedLinearGradient(
						p, v.gradArea,
						0, 20, 0, 160,
						uibridge.SealedColor{R: 0.1, G: 0.7, B: 0.4, A: 0.8},
						uibridge.SealedColor{R: 0.1, G: 0.7, B: 0.4, A: 0},
					)
					uibridge.StrokeSealedColor(p, v.line, 2, uint8(CapRound), uint8(JoinRound), uibridge.SealedColor{R: 0.08, G: 0.35, B: 0.75, A: 1})
					p.Restore()
				}
				if v.rotate {
					p.Save()
					defer p.Restore()
					p.Translate(20, 20)
					p.Rotate(0.15)
				}
				if v.clipPath {
					p.ClipRect(10, 10, 380, 240, drawBody)
					return
				}
				drawBody()
			}).ID("canvas").Width(500).Height(520),
		)

	sc := Div().ID("scroll").Width(440).Height(260).OverflowYScroll().Child(inner)
	if v.rounded {
		return Div().ID("rounded").Width(440).Height(260).Radius(18).OverflowHidden().Child(sc)
	}
	return sc
}

func assertScenesEqual(t *testing.T, label string, hEn, hDis *Headless, wantNonEmpty bool) {
	t.Helper()
	var enMasks, disMasks int
	var enImages, disImages int
	var diff string
	hEn.do(func() {
		scEn := hEn.w.presented.scene
		enMasks = len(scEn.Masks)
		enImages = len(scEn.Images)
		hDis.do(func() {
			scDis := hDis.w.presented.scene
			disMasks = len(scDis.Masks)
			disImages = len(scDis.Images)
			if len(scEn.Masks) != len(scDis.Masks) {
				diff = fmt.Sprintf("mask count %d vs %d", len(scEn.Masks), len(scDis.Masks))
				return
			}
			for i := range scEn.Masks {
				a, b := scEn.Masks[i], scDis.Masks[i]
				if a.X != b.X || a.Y != b.Y || a.Key != b.Key || a.Color != b.Color || a.Src.Rect != b.Src.Rect || !bytes.Equal(a.Src.Pix, b.Src.Pix) {
					diff = fmt.Sprintf("mask[%d] mismatch: key=(%#x vs %#x) pos=((%v,%v) vs (%v,%v))", i, a.Key, b.Key, a.X, a.Y, b.X, b.Y)
					return
				}
			}
			if len(scEn.Images) != len(scDis.Images) {
				diff = fmt.Sprintf("image count %d vs %d", len(scEn.Images), len(scDis.Images))
				return
			}
			for i := range scEn.Images {
				a, b := scEn.Images[i], scDis.Images[i]
				if a.Bounds != b.Bounds || a.Key != b.Key || a.Opacity != b.Opacity || !bytes.Equal(a.Src.Pix, b.Src.Pix) {
					diff = fmt.Sprintf("image[%d] mismatch: key=(%#x vs %#x) bounds=(%v vs %v)", i, a.Key, b.Key, a.Bounds, b.Bounds)
					return
				}
			}
		})
	})
	if diff != "" {
		t.Fatalf("%s: %s", label, diff)
	}
	if wantNonEmpty && (enMasks == 0 || enImages == 0 || disMasks == 0 || disImages == 0) {
		t.Fatalf("%s: expected non-zero path masks and images: en=(%d,%d) dis=(%d,%d)", label, enMasks, enImages, disMasks, disImages)
	}
	if !wantNonEmpty && (enMasks != 0 || enImages != 0 || disMasks != 0 || disImages != 0) {
		t.Fatalf("%s: expected fully culled offscreen path (0,0), got en=(%d,%d) dis=(%d,%d)", label, enMasks, enImages, disMasks, disImages)
	}
}

func assertScreenshotsEqual(t *testing.T, label string, hEn, hDis *Headless) {
	t.Helper()
	imgEn, errEn := hEn.Screenshot()
	if errors.Is(errEn, ErrNoRenderer) {
		return
	}
	if errEn != nil {
		t.Fatalf("%s enabled screenshot failed: %v", label, errEn)
	}
	imgDis, errDis := hDis.Screenshot()
	if errDis != nil {
		t.Fatalf("%s disabled screenshot failed: %v", label, errDis)
	}
	nonUniform := false
	if len(imgEn.Pix) >= 4 {
		r0, g0, b0, a0 := imgEn.Pix[0], imgEn.Pix[1], imgEn.Pix[2], imgEn.Pix[3]
		for i := 4; i+3 < len(imgEn.Pix); i += 4 {
			if imgEn.Pix[i] != r0 || imgEn.Pix[i+1] != g0 || imgEn.Pix[i+2] != b0 || imgEn.Pix[i+3] != a0 {
				nonUniform = true
				break
			}
		}
	}
	if !nonUniform {
		t.Fatalf("%s: rendered screenshot is uniformly blank", label)
	}
	if imgEn.Rect != imgDis.Rect || !bytes.Equal(imgEn.Pix, imgDis.Pix) {
		for y := imgEn.Rect.Min.Y; y < imgEn.Rect.Max.Y; y++ {
			for x := imgEn.Rect.Min.X; x < imgEn.Rect.Max.X; x++ {
				c1, c2 := imgEn.RGBAAt(x, y), imgDis.RGBAAt(x, y)
				if c1 != c2 {
					t.Fatalf("%s: RGBA pixel mismatch at (%d,%d): enabled=%v disabled=%v", label, x, y, c1, c2)
				}
			}
		}
		t.Fatalf("%s: RGBA buffers differ", label)
	}
}

func TestPathDerivedCacheOrdinaryCanvasAndPathsUnallocated(t *testing.T) {
	unsealed := NewPath()
	for i := range 120 {
		x := float32(i) * 3
		y := 40 + 20*float32(math.Sin(float64(i)*0.2))
		if i == 0 {
			unsealed.MoveTo(x, y)
		} else {
			unsealed.LineTo(x, y)
		}
	}
	h := NewHeadless(newView(func(*Cx) Element {
		return Div().ID("scroll").Width(300).Height(200).OverflowYScroll().Child(
			Canvas(func(p *Painter) {
				p.StrokePath(unsealed, Stroke{Width: 2, Cap: CapRound, Join: JoinRound}, RGB(0x142878))
			}).Width(400).Height(400),
		)
	}), HeadlessOptions{Width: 320, Height: 240, Scale: 2})
	defer h.Close()

	if err := h.Scroll("scroll", 25); err != nil {
		t.Fatal(err)
	}
	var allocated bool
	h.do(func() { allocated = h.w.pathDerived != nil })
	if allocated {
		t.Fatal("ordinary ui.Path should never allocate window pathDerived cache")
	}
	if st := uibridge.WindowDerivedCacheStats(h); st.Bytes != 0 || st.ActiveSlots != 0 {
		t.Fatalf("unexpected non-zero stats on ordinary ui.Path window: %+v", st)
	}
}

func TestSealedPathImmutabilityAfterClosureEscape(t *testing.T) {
	var escaped uibridge.PathSink
	sp := uibridge.NewSealedPath(8, 16, func(s uibridge.PathSink) {
		escaped = s
		s.MoveTo(0, 0)
		s.LineTo(100, 0)
		s.QuadTo(120, 20, 140, 40)
		s.CubicTo(150, 50, 160, 60, 180, 70)
		s.Close()
	})
	raw := sp.(*sealedPath)
	beforeVerbs := raw.path.CommandCount()
	// Attempt to mutate after NewSealedPath completed must be ignored.
	escaped.MoveTo(999, 999)
	escaped.LineTo(1000, 1000)
	escaped.QuadTo(1, 2, 3, 4)
	escaped.CubicTo(1, 2, 3, 4, 5, 6)
	escaped.Close()
	if raw.path.CommandCount() != beforeVerbs {
		t.Fatalf("escaped sink mutated sealed path: before=%d after=%d", beforeVerbs, raw.path.CommandCount())
	}

	empty := uibridge.NewSealedPath(0, 0, nil).(*sealedPath)
	if empty.id != 0 {
		t.Fatalf("empty sealed path got id=%d, want 0", empty.id)
	}
}

func TestSealedPathIDExhaustionFallback(t *testing.T) {
	prev := sealedPathNextID.Swap(math.MaxUint64 - 1)
	t.Cleanup(func() { sealedPathNextID.Store(prev) })

	spLast := buildTestSealedPoly(80, false, 20).(*sealedPath)
	if spLast.id != math.MaxUint64 {
		t.Fatalf("last valid ID = %d, want %d", spLast.id, uint64(math.MaxUint64))
	}
	spExhausted1 := buildTestSealedPoly(80, false, 20).(*sealedPath)
	spExhausted2 := buildTestSealedPoly(80, false, 20).(*sealedPath)
	if spExhausted1.id != 0 || spExhausted2.id != 0 {
		t.Fatalf("exhausted IDs wrapped instead of permanent 0 fallback: %d, %d", spExhausted1.id, spExhausted2.id)
	}

	h := NewHeadless(&sealedHarnessView{
		line:     spExhausted1,
		area:     buildTestSealedPoly(80, true, 18),
		gradArea: buildTestSealedPoly(80, true, 16),
	}, HeadlessOptions{Width: 480, Height: 300, Scale: 2})
	defer h.Close()

	st := uibridge.WindowDerivedCacheStats(h)
	if !st.IDExhausted || st.ActiveSlots != 0 {
		t.Fatalf("exhausted sealed paths should report IDExhausted=true and allocate 0 cache slots: %+v", st)
	}
}

func TestSealedPathScrollDoubleEvalPixelAndSceneEquivalence(t *testing.T) {
	line := buildTestSealedPoly(96, false, 22)
	area := buildTestSealedPoly(96, true, 18)
	gradArea := buildTestSealedPoly(96, true, 24)

	for _, scale := range []float32{1, 2} {
		t.Run(fmt.Sprintf("scale_%g", scale), func(t *testing.T) {
			vEn := &sealedHarnessView{line: line, area: area, gradArea: gradArea}
			vDis := &sealedHarnessView{line: line, area: area, gradArea: gradArea}
			opts := HeadlessOptions{Width: 460, Height: 280, Scale: scale}
			hEn := NewHeadless(vEn, opts)
			defer hEn.Close()
			hDis := NewHeadless(vDis, opts)
			defer hDis.Close()

			uibridge.SetWindowDerivedCacheEnabled(hDis, false)
			// Re-render both from a clean state with identical inputs.
			hDis.Run(func(a *App) { a.SetTheme(LightTheme()) })
			hEn.Run(func(a *App) { a.SetTheme(LightTheme()) })

			assertScenesEqual(t, "initial", hEn, hDis, true)
			assertScreenshotsEqual(t, "initial", hEn, hDis)

			// Integer scroll steps: must hit derived Bounds & Key without extra command scans.
			stBefore := uibridge.WindowDerivedCacheStats(hEn)
			for step := range 3 {
				if err := hEn.Scroll("scroll", 24); err != nil {
					t.Fatal(err)
				}
				if err := hDis.Scroll("scroll", 24); err != nil {
					t.Fatal(err)
				}
				label := fmt.Sprintf("int_scroll_%d", step)
				assertScenesEqual(t, label, hEn, hDis, true)
				assertScreenshotsEqual(t, label, hEn, hDis)
			}
			stAfterInt := uibridge.WindowDerivedCacheStats(hEn)
			if stAfterInt.BoundsHits <= stBefore.BoundsHits || stAfterInt.KeyHits <= stBefore.KeyHits {
				t.Fatalf("expected integer pan derived hits, before=%+v after=%+v", stBefore, stAfterInt)
			}

			// Fractional sub-pixel scroll: must dynamically fall back and stay pixel-identical.
			fbBefore := stAfterInt
			for _, h := range []*Headless{hEn, hDis} {
				h.do(func() {
					st := h.w.state("scroll")
					st.setScrollY(st.scroll.Y + 0.25)
					h.w.markDirty()
				})
				h.Settle()
			}
			assertScenesEqual(t, "frac_scroll", hEn, hDis, true)
			assertScreenshotsEqual(t, "frac_scroll", hEn, hDis)
			stAfterFrac := uibridge.WindowDerivedCacheStats(hEn)
			if stAfterFrac.BoundsFallbacks <= fbBefore.BoundsFallbacks || stAfterFrac.KeyFallbacks <= fbBefore.KeyFallbacks {
				t.Fatalf("fractional scroll expected dynamic fallbacks: before=%+v after=%+v", fbBefore, stAfterFrac)
			}

			// Scroll partially out, completely offscreen, then back onscreen.
			for _, step := range []struct {
				name     string
				dy       float32
				nonEmpty bool
			}{
				{"partial_clip", 90, true},
				{"offscreen_culled", 350, false},
				{"scroll_back_in", -420, true},
			} {
				if err := hEn.Scroll("scroll", step.dy); err != nil {
					t.Fatal(err)
				}
				if err := hDis.Scroll("scroll", step.dy); err != nil {
					t.Fatal(err)
				}
				assertScenesEqual(t, step.name, hEn, hDis, step.nonEmpty)
				assertScreenshotsEqual(t, step.name, hEn, hDis)
			}

			// Active Scene rounded clip mask (ActiveMaskDepth > 0) must fall back cleanly.
			fbMaskBefore := uibridge.WindowDerivedCacheStats(hEn)
			vEn.rounded, vDis.rounded = true, true
			hEn.Run(func(a *App) { a.SetTheme(DarkTheme()) })
			hDis.Run(func(a *App) { a.SetTheme(DarkTheme()) })
			assertScenesEqual(t, "rounded_mask", hEn, hDis, true)
			assertScreenshotsEqual(t, "rounded_mask", hEn, hDis)
			stAfterMask := uibridge.WindowDerivedCacheStats(hEn)
			if stAfterMask.BoundsFallbacks <= fbMaskBefore.BoundsFallbacks || stAfterMask.KeyFallbacks <= fbMaskBefore.KeyFallbacks {
				t.Fatalf("rounded mask expected ForceUncached fallback: before=%+v after=%+v", fbMaskBefore, stAfterMask)
			}

			// Painter ClipPolys / affine rotation must fall back cleanly and match pixels.
			vEn.rounded, vDis.rounded = false, false
			vEn.rotate, vDis.rotate = true, true
			vEn.clipPath, vDis.clipPath = true, true
			fbPolyBefore := uibridge.WindowDerivedCacheStats(hEn)
			hEn.Run(func(a *App) { a.SetTheme(LightTheme()) })
			hDis.Run(func(a *App) { a.SetTheme(LightTheme()) })
			assertScenesEqual(t, "rotate_and_clippath", hEn, hDis, true)
			assertScreenshotsEqual(t, "rotate_and_clippath", hEn, hDis)
			stAfterPoly := uibridge.WindowDerivedCacheStats(hEn)
			if stAfterPoly.BoundsFallbacks <= fbPolyBefore.BoundsFallbacks {
				t.Fatalf("rotate/clipPolys expected bounds fallbacks: before=%+v after=%+v", fbPolyBefore, stAfterPoly)
			}
		})
	}
}

func TestBaselineColdRaster1Slash64AliasDiagnostic(t *testing.T) {
	// Documents existing 1/64-px quantization in Operation.Key across paths differing
	// by < 1/128 px: both PathDerivedCache enabled and disabled yield identical keys.
	buildShifted := func(eps float32) *sealedPath {
		return uibridge.NewSealedPath(64, 128, func(s uibridge.PathSink) {
			for i := range 64 {
				x := float32(i)*2 + eps
				y := 20 + 10*float32(i%3)
				if i == 0 {
					s.MoveTo(x, y)
				} else {
					s.LineTo(x, y)
				}
			}
		}).(*sealedPath)
	}
	spA := buildShifted(0)
	spB := buildShifted(float32(1.0 / 256.0)) // < 1/128 px
	r := image.Rect(0, 0, 200, 100)
	c := paint.NewPathDerivedCache()
	col := paint.Paint{}

	opA := paint.Operation{Path: &spA.path, Transform: paint.Transform{Scale: 1, DX: 10, DY: 10}, FillRule: paint.FillNonZero, Paint: col, Tolerance: 0.25, DerivedCache: c, PathID: spA.id}
	opB := paint.Operation{Path: &spB.path, Transform: paint.Transform{Scale: 1, DX: 10, DY: 10}, FillRule: paint.FillNonZero, Paint: col, Tolerance: 0.25, DerivedCache: c, PathID: spB.id}
	opAOff, opBOff := opA, opB
	opAOff.DerivedCache, opBOff.DerivedCache = nil, nil

	if opA.Key(r) != opAOff.Key(r) || opB.Key(r) != opBOff.Key(r) {
		t.Fatalf("derived cache key diverged from baseline 1/64 quantizer")
	}
	if opAOff.Key(r) != opBOff.Key(r) {
		t.Fatalf("diagnostic expectation changed: baseline 1/64 quantizer separated <1/128 px delta")
	}
}

func TestPathDerivedCacheLifecycleFailureShutdownAndTrayDestroy(t *testing.T) {
	// 1. Live frame failure resets w.pathDerived without dropping committed w.paths,
	// and preserves Disabled() when live while clearing completely on close.
	v := &sealedHarnessView{
		line:     buildTestSealedPoly(80, false, 20),
		area:     buildTestSealedPoly(80, true, 18),
		gradArea: buildTestSealedPoly(80, true, 22),
	}
	h := NewHeadless(v, HeadlessOptions{Width: 460, Height: 280, Scale: 2})
	h.do(func() {
		if h.w.pathDerived == nil {
			t.Fatal("expected w.pathDerived populated after rendering >= threshold sealed path")
		}
		if h.w.paths == nil || len(h.w.paths.entries) == 0 {
			t.Fatal("expected w.paths raster cache populated after frame 1")
		}
	})

	// Inject panic during build -> produceFrame error branch must run resetPathDerivedCache().
	v.fail = true
	h.Run(func(a *App) { a.SetTheme(DarkTheme()) })
	if len(h.Errors()) == 0 {
		t.Fatal("expected injected frame failure error")
	}
	h.do(func() {
		if h.w.pathDerived != nil {
			t.Fatal("expected w.resetPathDerivedCache() to clear pathDerived on frame failure")
		}
		if h.w.paths == nil || len(h.w.paths.entries) == 0 {
			t.Fatal("frame failure must preserve committed raster w.paths cache")
		}
		// Disabled cache retains Disabled() across live reset, then clears on closed runtime.
		h.w.pathDerived = paint.NewPathDerivedCache()
		h.w.pathDerived.SetDisabled(true)
		h.w.resetPathDerivedCache()
		if h.w.pathDerived == nil || !h.w.pathDerived.Disabled() {
			t.Fatal("live reset should preserve Disabled flag")
		}
		h.w.resetPathDerivedCache() // idempotent
		if h.w.pathDerived == nil || !h.w.pathDerived.Disabled() {
			t.Fatal("repeated live reset broke Disabled preservation")
		}
	})

	// Headless.Close pump teardown sets w.closed = true and releases pathDerived to nil.
	rt := h.w
	h.Close()
	if rt.pathDerived != nil {
		t.Fatal("Headless.Close pump teardown must release w.pathDerived")
	}
	rt.resetPathDerivedCache() // idempotent after close

	// 2. Normal closeRuntime releases pathDerived while App.shutdown leftover loop also resets it.
	h2 := NewHeadless(&sealedHarnessView{
		line:     buildTestSealedPoly(80, false, 20),
		area:     buildTestSealedPoly(80, true, 18),
		gradArea: buildTestSealedPoly(80, true, 22),
	}, HeadlessOptions{Width: 460, Height: 280, Scale: 2})
	defer h2.Close()
	h2.do(func() {
		if h2.w.pathDerived == nil {
			t.Fatal("expected w.pathDerived before closeRuntime")
		}
		h2.app.SetQuitOnLastWindowClosed(false)
		h2.w.closeRuntime()
		if h2.w.pathDerived != nil {
			t.Fatal("closeRuntime did not clear pathDerived")
		}
		// Simulate App.shutdown leftover window having a non-nil pathDerived.
		dummy := &windowRuntime{app: h2.app, pathDerived: paint.NewPathDerivedCache()}
		h2.app.windows = append(h2.app.windows, dummy)
		h2.app.shutdown()
		if dummy.pathDerived != nil {
			t.Fatal("App.shutdown did not clear leftover window pathDerived")
		}
	})

	// 3. trayPanel.destroy clears tray panel windowRuntime pathDerived.
	h3 := NewHeadless(newView(func(*Cx) Element { return Div().Size(100) }), HeadlessOptions{Width: 320, Height: 240, Scale: 2})
	defer h3.Close()
	var tr *Tray
	panelView := &sealedHarnessView{
		line:     buildTestSealedPoly(80, false, 20),
		area:     buildTestSealedPoly(80, true, 18),
		gradArea: buildTestSealedPoly(80, true, 22),
	}
	h3.Run(func(a *App) {
		var err error
		tr, err = a.NewTray(TrayOptions{
			Icon:  image.NewRGBA(image.Rect(0, 0, 16, 16)),
			Panel: &TrayPanelOptions{Root: panelView, Width: 360, Height: 280},
		})
		if err != nil {
			t.Fatal(err)
		}
	})
	if err := h3.OpenTrayPanel(0); err != nil {
		t.Fatal(err)
	}
	var panelRT *windowRuntime
	h3.do(func() {
		panelRT = tr.panel.rt
		if panelRT == nil || panelRT.pathDerived == nil {
			t.Fatalf("expected tray panel runtime to populate pathDerived")
		}
		tr.Close()
		if panelRT.pathDerived != nil {
			t.Fatal("trayPanel.destroy must release pathDerived")
		}
	})
}

func TestPathDerivedCacheThreadedRenderAndMultiWindowRace(t *testing.T) {
	t.Setenv("AMBI_RENDER_THREAD", "1")
	line := buildTestSealedPoly(96, false, 20)
	area := buildTestSealedPoly(96, true, 18)
	gradArea := buildTestSealedPoly(96, true, 22)

	var wg sync.WaitGroup
	for wIdx := range 3 {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			h := NewHeadless(&sealedHarnessView{
				line:     line,
				area:     area,
				gradArea: gradArea,
			}, HeadlessOptions{Width: 420, Height: 260, Scale: float32(1 + idx%2)})
			defer h.Close()

			for range 4 {
				if err := h.Scroll("scroll", 16); err != nil {
					t.Errorf("window %d scroll err: %v", idx, err)
					return
				}
			}
			st := uibridge.WindowDerivedCacheStats(h)
			if st.BoundsHits == 0 || st.KeyHits == 0 {
				t.Errorf("window %d expected independent derived hits under threaded render: %+v", idx, st)
			}
		}(wIdx)
	}
	wg.Wait()
}
