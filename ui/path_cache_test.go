package ui

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"math"
	"os"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/paint"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/scene"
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
			if scEn.Width != scDis.Width || scEn.Height != scDis.Height || scEn.Clear != scDis.Clear {
				diff = fmt.Sprintf("scene header mismatch: (%dx%d,%v) vs (%dx%d,%v)", scEn.Width, scEn.Height, scEn.Clear, scDis.Width, scDis.Height, scDis.Clear)
				return
			}
			if !slices.Equal(scEn.Cmds, scDis.Cmds) {
				diff = fmt.Sprintf("scene Cmds mismatch: len %d vs %d", len(scEn.Cmds), len(scDis.Cmds))
				return
			}
			if !slices.Equal(scEn.Clips, scDis.Clips) {
				diff = fmt.Sprintf("scene Clips mismatch: len %d vs %d", len(scEn.Clips), len(scDis.Clips))
				return
			}
			if !slices.Equal(scEn.ClipMasks, scDis.ClipMasks) {
				diff = fmt.Sprintf("scene ClipMasks mismatch: len %d vs %d", len(scEn.ClipMasks), len(scDis.ClipMasks))
				return
			}
			if !slices.Equal(scEn.Quads, scDis.Quads) {
				diff = fmt.Sprintf("scene Quads mismatch: len %d vs %d", len(scEn.Quads), len(scDis.Quads))
				return
			}
			if !slices.Equal(scEn.Layers, scDis.Layers) {
				diff = fmt.Sprintf("scene Layers mismatch: len %d vs %d", len(scEn.Layers), len(scDis.Layers))
				return
			}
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

func hasNoRendererSentinel(err error) bool {
	if err == nil {
		return false
	}
	if err == ErrNoRenderer {
		return true
	}
	type multiUnwrapper interface{ Unwrap() []error }
	if mu, ok := err.(multiUnwrapper); ok {
		for _, sub := range mu.Unwrap() {
			if hasNoRendererSentinel(sub) {
				return true
			}
		}
		return false
	}
	return hasNoRendererSentinel(errors.Unwrap(err))
}

func isDerivedGPUUnavailable(err error) bool {
	if !hasNoRendererSentinel(err) {
		return false
	}
	var ge *GPUError
	return !errors.As(err, &ge) ||
		ge.Stage == GPUStageLibrary || ge.Stage == GPUStageAdapter || ge.Stage == GPUStageDevice
}

func probeHeadlessGPU(t *testing.T, h *Headless) (bool, error) {
	t.Helper()
	_, err := h.Screenshot()
	if err == nil {
		return true, nil
	}
	if os.Getenv("AMBI_WGPU_LIB") != "" || os.Getenv("AMBI_REQUIRE_GPU") != "" {
		t.Fatalf("GPU renderer configured but Screenshot probe failed: %v", err)
	}
	if !isDerivedGPUUnavailable(err) {
		t.Fatalf("unexpected runtime GPU error during Screenshot probe: %v", err)
	}
	return false, err
}

func assertScreenshotsEqual(t *testing.T, label string, hEn, hDis *Headless) {
	t.Helper()
	imgEn, errEn := hEn.Screenshot()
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
	var escaped, escapedCopy uibridge.PathSink
	drawDemo := func(s uibridge.PathSink) {
		for i := range 64 {
			x := float32(i) * 4
			y := 80 + 18*float32(math.Sin(float64(i)*0.2))
			if i == 0 {
				s.MoveTo(x, y)
			} else {
				s.LineTo(x, y)
			}
		}
		s.QuadTo(260, 40, 280, 60)
		s.CubicTo(290, 70, 300, 80, 320, 90)
		s.Close()
	}
	sp := uibridge.NewSealedPath(68, 144, func(s uibridge.PathSink) {
		escaped = s
		// Steal a shallow value copy via reflection while the sink is still live inside the callback.
		rv := reflect.ValueOf(s)
		copyVal := reflect.New(rv.Elem().Type()).Elem()
		copyVal.Set(rv.Elem())
		escapedCopy = copyVal.Addr().Interface().(uibridge.PathSink)
		drawDemo(s)
	})
	spRef := uibridge.NewSealedPath(68, 144, drawDemo)
	raw := sp.(*sealedPath)
	beforeVerbs := raw.path.CommandCount()

	// Warm up Bounds and Key derived cache slots before invoking escaped sink mutators.
	hMut := NewHeadless(&sealedHarnessView{line: sp, area: sp, gradArea: sp}, HeadlessOptions{Width: 460, Height: 280, Scale: 2})
	defer hMut.Close()
	hRef := NewHeadless(&sealedHarnessView{line: spRef, area: spRef, gradArea: spRef}, HeadlessOptions{Width: 460, Height: 280, Scale: 2})
	defer hRef.Close()
	assertScenesEqual(t, "escape_warmup", hMut, hRef, true)

	// Attempt to mutate after NewSealedPath completed via both the interface and reflected struct copy.
	for _, sink := range []uibridge.PathSink{escaped, escapedCopy} {
		sink.MoveTo(50000, 50000)
		sink.LineTo(50000, 50000)
		sink.QuadTo(50000, 50000, 50000, 50000)
		sink.CubicTo(50000, 50000, 50000, 50000, 50000, 50000)
		sink.Close()
	}
	if raw.path.CommandCount() != beforeVerbs {
		t.Fatalf("escaped sink mutated sealed path: before=%d after=%d", beforeVerbs, raw.path.CommandCount())
	}

	// Subsequent pan must hit cached Bounds/Key cleanly without poison or false culling.
	stBefore := uibridge.WindowDerivedCacheStats(hMut)
	if err := hMut.Scroll("scroll", 12); err != nil {
		t.Fatal(err)
	}
	if err := hRef.Scroll("scroll", 12); err != nil {
		t.Fatal(err)
	}
	assertScenesEqual(t, "escape_after_mutation_attempt", hMut, hRef, true)
	stAfter := uibridge.WindowDerivedCacheStats(hMut)
	if stAfter.BoundsHits <= stBefore.BoundsHits || stAfter.KeyHits <= stBefore.KeyHits {
		t.Fatalf("expected clean cache hits after escaped mutation attempt: before=%+v after=%+v", stBefore, stAfter)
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

			checkGPU, gpuSkipErr := probeHeadlessGPU(t, hEn)
			assertScenesEqual(t, "initial", hEn, hDis, true)
			if checkGPU {
				assertScreenshotsEqual(t, "initial", hEn, hDis)
			}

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
				if checkGPU {
					assertScreenshotsEqual(t, label, hEn, hDis)
				}
			}
			stAfterInt := uibridge.WindowDerivedCacheStats(hEn)
			if stAfterInt.BoundsHits <= stBefore.BoundsHits || stAfterInt.KeyHits <= stBefore.KeyHits {
				t.Fatalf("expected integer pan derived hits, before=%+v after=%+v", stBefore, stAfterInt)
			}

			// Fractional sub-pixel scroll: must dynamically fall back and stay scene/pixel-identical.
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
			if checkGPU {
				assertScreenshotsEqual(t, "frac_scroll", hEn, hDis)
			}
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
				if checkGPU {
					assertScreenshotsEqual(t, step.name, hEn, hDis)
				}
			}

			// Active Scene rounded clip mask (ActiveMaskDepth > 0) must fall back cleanly.
			fbMaskBefore := uibridge.WindowDerivedCacheStats(hEn)
			vEn.rounded, vDis.rounded = true, true
			hEn.Run(func(a *App) { a.SetTheme(DarkTheme()) })
			hDis.Run(func(a *App) { a.SetTheme(DarkTheme()) })
			assertScenesEqual(t, "rounded_mask", hEn, hDis, true)
			if checkGPU {
				assertScreenshotsEqual(t, "rounded_mask", hEn, hDis)
			}
			stAfterMask := uibridge.WindowDerivedCacheStats(hEn)
			if stAfterMask.BoundsFallbacks <= fbMaskBefore.BoundsFallbacks || stAfterMask.KeyFallbacks <= fbMaskBefore.KeyFallbacks {
				t.Fatalf("rounded mask expected ForceUncached fallback: before=%+v after=%+v", fbMaskBefore, stAfterMask)
			}

			// Painter ClipPolys / affine rotation must fall back cleanly and match scenes/pixels.
			vEn.rounded, vDis.rounded = false, false
			vEn.rotate, vDis.rotate = true, true
			vEn.clipPath, vDis.clipPath = true, true
			fbPolyBefore := uibridge.WindowDerivedCacheStats(hEn)
			hEn.Run(func(a *App) { a.SetTheme(LightTheme()) })
			hDis.Run(func(a *App) { a.SetTheme(LightTheme()) })
			assertScenesEqual(t, "rotate_and_clippath", hEn, hDis, true)
			if checkGPU {
				assertScreenshotsEqual(t, "rotate_and_clippath", hEn, hDis)
			}
			stAfterPoly := uibridge.WindowDerivedCacheStats(hEn)
			if stAfterPoly.BoundsFallbacks <= fbPolyBefore.BoundsFallbacks {
				t.Fatalf("rotate/clipPolys expected bounds fallbacks: before=%+v after=%+v", fbPolyBefore, stAfterPoly)
			}

			t.Run("gpu_rgba", func(t *testing.T) {
				if !checkGPU {
					t.Skipf("GPU offscreen RGBA check skipped (no renderer available): %v", gpuSkipErr)
				}
				assertScreenshotsEqual(t, "gpu_rgba", hEn, hDis)
			})
		})
	}
}

func TestBaselineColdRaster1Slash64AliasDiagnostic(t *testing.T) {
	// Documents existing 1/64-px quantization in Operation.Key across paths differing
	// by < 1/128 px: both PathDerivedCache enabled and disabled yield identical keys.
	buildShifted := func(eps float32) *sealedPath {
		return uibridge.NewSealedPath(67, 134, func(s uibridge.PathSink) {
			for i := range 64 {
				x := float32(i)*2 + eps
				y := 20 + 10*float32(i%3)
				if i == 0 {
					s.MoveTo(x, y)
				} else {
					s.LineTo(x, y)
				}
			}
			s.LineTo(float32(63)*2+eps, 60)
			s.LineTo(eps, 60)
			s.Close()
		}).(*sealedPath)
	}
	spA := buildShifted(0)
	spB := buildShifted(float32(1.0 / 256.0)) // < 1/128 px
	r := image.Rect(0, 0, 200, 100)
	c := paint.NewPathDerivedCache()
	col := paint.Paint{Color: scene.Color{R: 0.12, G: 0.36, B: 0.85, A: 1}}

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

	// Execute two independent cold rasterizations (Shape + Rasterize) across both cache modes.
	loA, hiA, okBA := opA.Bounds()
	loB, hiB, okBB := opB.Bounds()
	loAOff, hiAOff, okBAOff := opAOff.Bounds()
	loBOff, hiBOff, okBBOff := opBOff.Bounds()
	if !okBA || !okBB || !okBAOff || !okBBOff || loA != loAOff || hiA != hiAOff || loB != loBOff || hiB != hiBOff {
		t.Fatalf("derived Bounds diverged on cold ops: ok=(%v,%v,%v,%v)", okBA, okBB, okBAOff, okBBOff)
	}
	shA, okA := opA.Shape()
	shB, okB := opB.Shape()
	shAOff, okAOff := opAOff.Shape()
	shBOff, okBOff := opBOff.Shape()
	if !okA || !okB || !okAOff || !okBOff {
		t.Fatalf("cold Shape() failed: %v %v %v %v", okA, okB, okAOff, okBOff)
	}
	pxA := paint.Rasterize(shA, r, col)
	pxB := paint.Rasterize(shB, r, col)
	pxAOff := paint.Rasterize(shAOff, r, col)
	pxBOff := paint.Rasterize(shBOff, r, col)
	if len(pxA.Pix) == 0 || !bytes.Equal(pxA.Pix, pxAOff.Pix) {
		t.Fatal("cold rasterization with cache enabled diverged from cache disabled for opA")
	}
	if len(pxB.Pix) == 0 || !bytes.Equal(pxB.Pix, pxBOff.Pix) {
		t.Fatal("cold rasterization with cache enabled diverged from cache disabled for opB")
	}
	nonZero := false
	for _, v := range pxA.Pix {
		if v != 0 {
			nonZero = true
			break
		}
	}
	if !nonZero {
		t.Fatal("expected non-empty cold rasterized pixels")
	}
	diffPix := 0
	for i := range pxA.Pix {
		if pxA.Pix[i] != pxB.Pix[i] {
			diffPix++
		}
	}
	t.Logf("baseline cold raster <1/128px delta: identical key=%#x, differing RGBA bytes=%d/%d", opA.Key(r), diffPix, len(pxA.Pix))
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
	line := buildTestSealedPoly(96, false, 20)
	area := buildTestSealedPoly(96, true, 18)
	gradArea := buildTestSealedPoly(96, true, 22)

	t.Run("threaded_executor_inflight_render_reset_and_close", func(t *testing.T) {
		runScenario := func(closeWhileInflight bool) {
			gate := make(chan struct{})
			var gateOnce sync.Once
			releaseGate := func() { gateOnce.Do(func() { close(gate) }) }
			surf := newGatedSurface(gate)
			backend := newFakeScriptedBackend()
			backend.surfaces[1] = surf

			view := &sealedHarnessView{line: line, area: area, gradArea: gradArea}
			h := NewHeadless(view, HeadlessOptions{Width: 420, Height: 260, Scale: 2})
			var exec *threadedRenderExecutor
			defer func() {
				releaseGate()
				if exec != nil {
					h.do(func() {
						exec.shutdown(nil)
						h.app.executor = inlineRenderExecutor{}
						h.w.plat = nil
					})
				}
				h.Close()
			}()

			h.do(func() {
				exec = newThreadedRenderExecutor(h.app, backend)
				if !exec.deferConfigure() {
					t.Fatal("expected threadedRenderExecutor.deferConfigure() == true")
				}
				h.app.executor = exec
				if _, ok := h.app.executor.(*threadedRenderExecutor); !ok {
					t.Fatalf("expected *threadedRenderExecutor, got %T", h.app.executor)
				}
				exec.registerWindow(h.w, platform.SurfaceTarget{WaylandSurface: 1})
				h.w.plat = &fakeThreadedWindow{target: platform.SurfaceTarget{WaylandSurface: 1}}

				st := h.w.state("scroll")
				st.setScrollY(st.scroll.Y + 12)
				h.w.markDirty()
				h.w.produceFrame(true)
			})

			select {
			case <-surf.enterRender:
			case <-time.After(2 * time.Second):
				t.Fatal("render thread did not enter Render for frame 1")
			}

			// While frame 1 stays blocked in Render on the render thread, mutate UI/cache state:
			// submit replacement frames and reset pathDerived (plus closeRuntime when requested).
			h.do(func() {
				st := h.w.state("scroll")
				st.setScrollY(st.scroll.Y + 12)
				h.w.markDirty()
				h.w.produceFrame(true)

				h.w.resetPathDerivedCache()

				st.setScrollY(st.scroll.Y + 8)
				h.w.markDirty()
				h.w.produceFrame(true)

				if closeWhileInflight {
					h.app.SetQuitOnLastWindowClosed(false)
					h.w.closeRuntime()
					if h.w.pathDerived != nil {
						t.Fatal("closeRuntime while render inflight did not clear w.pathDerived")
					}
				}
			})

			releaseGate()
			if !closeWhileInflight {
				waitForCond(t, "replacement frame presented", 2*time.Second, func() bool {
					var ok bool
					h.do(func() {
						ok = !h.w.visualStale && h.w.visualGen == h.w.presented.gen
					})
					return ok
				})
				surf.mu.Lock()
				renders := len(surf.renders)
				surf.mu.Unlock()
				if renders < 2 {
					t.Fatalf("expected >= 2 GPU renders across inflight replacement, got %d", renders)
				}
				if st := uibridge.WindowDerivedCacheStats(h); st.ActiveSlots == 0 {
					t.Fatalf("expected repopulated derived cache after live reset: %+v", st)
				}
			}
		}

		runScenario(false)
		runScenario(true)
	})

	t.Run("multi_window_concurrent_scroll", func(t *testing.T) {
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
					t.Errorf("window %d expected independent derived hits across concurrent windows: %+v", idx, st)
				}
			}(wIdx)
		}
		wg.Wait()
	})
}

func TestClosedWindowBuildPassNoPathDerivedRealloc(t *testing.T) {
	sp := buildTestSealedPoly(72, false, 20)
	var triggerClose Value[bool]
	closedCh := make(chan struct{}, 1)
	var draws atomic.Int32

	v := newView(func(cx *Cx) Element {
		drawLarge := triggerClose.Get(cx)
		w := float32(20)
		if drawLarge {
			w = 48
		}
		return Column(
			Div().ID("sizer").Width(w).Height(20).OnSizeChange(func(cx *Cx, sz Size) {
				if sz.Width == 48 {
					cx.Window().Close()
					select {
					case closedCh <- struct{}{}:
					default:
					}
				}
			}),
			Canvas(func(p *Painter) {
				draws.Add(1)
				if drawLarge {
					uibridge.StrokeSealedColor(p, sp, 2, uint8(CapRound), uint8(JoinRound), uibridge.SealedColor{R: 0.1, G: 0.4, B: 0.8, A: 1})
				}
			}).Size(120),
		)
	})

	h := NewHeadless(v, HeadlessOptions{Width: 160, Height: 160, Scale: 2})
	defer h.Close()

	h.do(func() {
		if h.w.pathDerived != nil {
			t.Fatal("initial pass without >=threshold sealed path must not allocate pathDerived")
		}
		triggerClose.Set(true)
	})
	h.Settle()

	select {
	case <-closedCh:
	default:
		t.Fatal("OnSizeChange never ran to close window")
	}

	h.do(func() {
		if !h.w.closed {
			t.Fatal("expected runtime to be closed after OnSizeChange Window.Close()")
		}
		if h.w.pathDerived != nil {
			t.Fatal("closed window must not have pathDerived allocated during closing pass")
		}
		// Direct re-entrant draw attempt onto Painter backed by closed runtime must stay a no-op.
		p := &Painter{
			b:       &builder{w: h.w, scale: 2},
			sc:      &scene.Scene{Width: 160, Height: 160},
			n:       &node{zoom: 1, bounds: Rect{Width: 120, Height: 120}},
			opacity: 1,
			ctm:     affine2D{a: 1, d: 1},
		}
		uibridge.StrokeSealedColor(p, sp, 2, uint8(CapRound), uint8(JoinRound), uibridge.SealedColor{R: 0.1, G: 0.4, B: 0.8, A: 1})
		if h.w.pathDerived != nil {
			t.Fatal("Painter.draw on closed runtime reallocated w.pathDerived")
		}
	})

	// SetWindowDerivedCacheEnabled on closed window must also avoid reallocating pathDerived.
	uibridge.SetWindowDerivedCacheEnabled(h, false)
	uibridge.SetWindowDerivedCacheEnabled(h, true)
	h.do(func() {
		if h.w.pathDerived != nil {
			t.Fatal("SetWindowDerivedCacheEnabled on closed runtime reallocated w.pathDerived")
		}
	})
}

func TestPathDerivedCacheRepaintVerifyFailureResetsDerivedPreservesPathsAndDisabled(t *testing.T) {
	line := buildTestSealedPoly(80, false, 20)
	area := buildTestSealedPoly(80, true, 18)

	t.Run("tryPaintFrame_verify_failure_and_disabled_retention", func(t *testing.T) {
		showCanvas := true
		var boxColor Value[Color]
		boxColor.Set(RGB(0x224466))
		root := newView(func(cx *Cx) Element {
			col := Div().ID("root").Column().Child(
				Div().ID("box").Width(60).Height(30).Background(boxColor.Get(cx)).
					HoverStyle(func(s *Style) { s.Background(RGB(0x883344)) }),
				Div().ID("drift").Width(20).Height(20).Background(RGB(0x102030)).
					HoverStyle(func(s *Style) { s.Background(RGB(0xa0b0c0)) }),
			)
			if showCanvas {
				col.Child(Canvas(func(p *Painter) {
					uibridge.FillSealedColor(p, area, uibridge.SealedColor{R: 0.2, G: 0.5, B: 0.9, A: 0.5})
					uibridge.StrokeSealedColor(p, line, 2, uint8(CapRound), uint8(JoinRound), uibridge.SealedColor{R: 0.1, G: 0.3, B: 0.8, A: 1})
				}).ID("canvas").Width(320).Height(180))
			}
			return col
		})

		h := NewHeadless(root, HeadlessOptions{Width: 360, Height: 240, Scale: 2, verifyIncremental: true})
		defer h.Close()
		var appErrs []error
		h.app.OnError(func(err error) { appErrs = append(appErrs, err) })

		var beforePaths *pathCache
		var beforeEntries int
		h.do(func() {
			if h.w.pathDerived == nil {
				t.Fatal("expected w.pathDerived populated after frame 1")
			}
			if h.w.paths == nil || len(h.w.paths.entries) == 0 {
				t.Fatal("expected w.paths populated after frame 1")
			}
			beforePaths = h.w.paths
			beforeEntries = len(h.w.paths.entries)
			// Switch to a clean non-Canvas frame so canPaintFrame() returns true while pathDerived stays populated.
			showCanvas = false
			h.w.invalidate(root)
		})
		h.Settle()
		if len(appErrs) != 0 {
			t.Fatalf("unexpected setup errors: %v", appErrs)
		}

		var beforeFrame *frame
		var beforeBuild *viewBuildCache
		var beforePassSeq uint64
		h.do(func() {
			if h.w.pathDerived == nil {
				t.Fatal("expected committed switch to retain allocated w.pathDerived before tryPaintFrame")
			}
			if h.w.paths != beforePaths || len(h.w.paths.entries) != beforeEntries {
				t.Fatalf("expected committed w.paths retained across clean non-Canvas commit: entries %d -> %d",
					beforeEntries, len(h.w.paths.entries))
			}
			beforeFrame = h.w.presented
			beforeBuild = h.w.views[root].build
			beforePassSeq = h.w.passSeq
			if beforeBuild == nil || beforeBuild.stale {
				t.Fatalf("expected valid root build cache, got %+v", beforeBuild)
			}
			h.w.state("root/drift").hovered = true
			h.w.state("root/box").setHovered(true)
			h.w.markPaintState("root/box")
		})
		h.Settle()
		if len(appErrs) != 1 || !strings.Contains(appErrs[0].Error(), "incremental verification") {
			t.Fatalf("expected 1 tryPaintFrame verification error, got %v", appErrs)
		}
		h.do(func() {
			if h.w.pathDerived != nil {
				t.Fatal("tryPaintFrame failure did not reset w.pathDerived")
			}
			if h.w.paths != beforePaths || len(h.w.paths.entries) != beforeEntries {
				t.Fatalf("tryPaintFrame failure mutated w.paths: same=%v entries=%d (want %d)",
					h.w.paths == beforePaths, len(h.w.paths.entries), beforeEntries)
			}
			if h.w.presented != beforeFrame {
				t.Fatal("tryPaintFrame failure replaced presented frame")
			}
			if h.w.views[root].build != beforeBuild || beforeBuild.stale {
				t.Fatalf("tryPaintFrame failure invalidated valid view build: cur=%p before=%p",
					h.w.views[root].build, beforeBuild)
			}
			if h.w.passSeq != beforePassSeq {
				t.Fatalf("tryPaintFrame verification failure should not run full build: passSeq %d -> %d",
					beforePassSeq, h.w.passSeq)
			}
		})

		// Clear divergence, disable derived cache, trigger full-build failure and another tryPaintFrame failure:
		// Disabled() flag must survive both failures with zero active slots.
		appErrs = nil
		h.do(func() {
			h.w.state("root/drift").hovered = false
			h.w.markPaintState("root/box")
		})
		h.Settle()
		if len(appErrs) != 0 {
			t.Fatalf("unexpected recovery error: %v", appErrs)
		}

		uibridge.SetWindowDerivedCacheEnabled(h, false)
		h.do(func() {
			h.w.state("root/drift").hovered = true
			h.w.state("root/box").setHovered(false)
			h.w.markPaintState("root/box")
		})
		h.Settle()
		if len(appErrs) != 1 {
			t.Fatalf("expected disabled tryPaintFrame verification failure, got %v", appErrs)
		}
		h.do(func() {
			if h.w.pathDerived == nil || !h.w.pathDerived.Disabled() {
				t.Fatalf("disabled flag lost across tryPaintFrame failure: %+v", h.w.pathDerived)
			}
		})
		if st := uibridge.WindowDerivedCacheStats(h); st.ActiveSlots != 0 {
			t.Fatalf("disabled pathDerived still had active slots: %+v", st)
		}
	})

	t.Run("repaintFrame_verify_failure_and_disabled_persistence", func(t *testing.T) {
		failFull := false
		showMotion := false
		root := newView(func(cx *Cx) Element {
			if failFull {
				panic("boom full build while disabled")
			}
			col := Div().ID("root").Column().Child(
				Canvas(func(p *Painter) {
					uibridge.FillSealedColor(p, area, uibridge.SealedColor{R: 0.2, G: 0.5, B: 0.9, A: 0.5})
					uibridge.StrokeSealedColor(p, line, 2, uint8(CapRound), uint8(JoinRound), uibridge.SealedColor{R: 0.1, G: 0.3, B: 0.8, A: 1})
				}).ID("canvas").Width(320).Height(180),
				Div().ID("drift").Width(20).Height(20).Background(RGB(0x102030)).
					HoverStyle(func(s *Style) { s.Background(RGB(0xa0b0c0)) }),
			)
			if showMotion {
				col.Child(Div().ID("pulse").Width(32).Height(20).Background(RGB(0x336699)).
					Enter(Fade).EnterTiming(Timing{Duration: 200 * time.Millisecond}))
			}
			return col
		})

		h := NewHeadless(root, HeadlessOptions{Width: 360, Height: 260, Scale: 2, ManualClock: true, verifyIncremental: true})
		defer h.Close()
		var appErrs []error
		h.app.OnError(func(err error) { appErrs = append(appErrs, err) })

		h.do(func() {
			showMotion = true
			h.w.invalidate(root)
		})
		h.Settle()
		if len(appErrs) != 0 {
			t.Fatalf("unexpected motion setup errors: %v", appErrs)
		}
		if !h.Animating() {
			t.Fatal("expected Enter animation active before repaintFrame test")
		}

		var beforeFrame *frame
		var beforeBuild *viewBuildCache
		var beforePaths *pathCache
		var beforeEntries int
		var beforePassSeq uint64
		h.do(func() {
			if h.w.pathDerived == nil {
				t.Fatal("expected w.pathDerived populated after motion frame commit")
			}
			if h.w.paths == nil || len(h.w.paths.entries) == 0 {
				t.Fatal("expected w.paths populated after motion frame commit")
			}
			beforeFrame = h.w.presented
			beforeBuild = h.w.views[root].build
			beforePaths = h.w.paths
			beforeEntries = len(h.w.paths.entries)
			beforePassSeq = h.w.passSeq
			h.w.state("root/drift").hovered = true
		})

		h.Advance(16 * time.Millisecond)
		if len(appErrs) != 1 || !strings.Contains(appErrs[0].Error(), "incremental verification") {
			t.Fatalf("expected 1 repaintFrame verification error, got %v", appErrs)
		}
		h.do(func() {
			if h.w.pathDerived != nil {
				t.Fatal("repaintFrame failure did not reset w.pathDerived")
			}
			if h.w.paths != beforePaths || len(h.w.paths.entries) != beforeEntries {
				t.Fatalf("repaintFrame failure mutated w.paths: same=%v entries=%d (want %d)",
					h.w.paths == beforePaths, len(h.w.paths.entries), beforeEntries)
			}
			if h.w.presented != beforeFrame {
				t.Fatal("repaintFrame failure replaced presented frame")
			}
			if h.w.views[root].build != beforeBuild || (beforeBuild != nil && beforeBuild.stale) {
				t.Fatalf("repaintFrame failure altered view build cache: cur=%p before=%p",
					h.w.views[root].build, beforeBuild)
			}
			if h.w.passSeq != beforePassSeq {
				t.Fatalf("repaintFrame verification failure fell back to full build: passSeq %d -> %d",
					beforePassSeq, h.w.passSeq)
			}
		})

		// Verify Disabled() survives both a full-build failure and a subsequent repaintFrame failure.
		appErrs = nil
		h.do(func() { h.w.state("root/drift").hovered = false })
		uibridge.SetWindowDerivedCacheEnabled(h, false)

		h.do(func() {
			failFull = true
			h.w.invalidate(root)
		})
		h.Settle()
		if len(appErrs) != 1 || !strings.Contains(appErrs[0].Error(), "boom full build while disabled") {
			t.Fatalf("expected full build failure while disabled, got %v", appErrs)
		}
		h.do(func() {
			if h.w.pathDerived == nil || !h.w.pathDerived.Disabled() {
				t.Fatalf("full build failure dropped Disabled flag: %+v", h.w.pathDerived)
			}
		})

		appErrs = nil
		h.do(func() {
			failFull = false
			h.w.invalidate(root)
		})
		h.Settle()
		if len(appErrs) != 0 {
			t.Fatalf("unexpected full-build recovery error while disabled: %v", appErrs)
		}
		if !h.Animating() {
			t.Fatal("expected Enter animation still active before second repaintFrame check")
		}
		var passSeqBeforeDisabledRepaint uint64
		h.do(func() {
			passSeqBeforeDisabledRepaint = h.w.passSeq
			h.w.state("root/drift").hovered = true
		})
		h.Advance(16 * time.Millisecond)
		if len(appErrs) != 1 || !strings.Contains(appErrs[0].Error(), "incremental verification") {
			t.Fatalf("expected repaintFrame failure while disabled, got %v", appErrs)
		}
		h.do(func() {
			if h.w.passSeq != passSeqBeforeDisabledRepaint {
				t.Fatalf("disabled repaint verification unexpectedly fell back to full build: %d -> %d",
					passSeqBeforeDisabledRepaint, h.w.passSeq)
			}
			if h.w.pathDerived == nil || !h.w.pathDerived.Disabled() {
				t.Fatalf("repaintFrame failure dropped Disabled flag: %+v", h.w.pathDerived)
			}
		})
		if st := uibridge.WindowDerivedCacheStats(h); st.ActiveSlots != 0 {
			t.Fatalf("disabled pathDerived retained active slots after repaintFrame failure: %+v", st)
		}
	})
}
