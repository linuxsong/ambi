package paint

import (
	"image"
	"image/color"
	"math"
	"slices"
	"testing"

	"github.com/linuxsong/ambi/internal/scene"
)

func TestBoxClipAndCrossNonFiniteAndExtreme(t *testing.T) {
	nan := math.NaN()
	inf := math.Inf(1)

	b := box{0, 0, 10, 10}
	var tmp []Pt

	// Non-finite polygon vertices and invalid clip boxes must yield empty output.
	for _, tc := range []struct {
		name string
		clip box
		in   []Pt
	}{
		{"nan_vertex", b, []Pt{{1, 1}, {nan, 2}, {3, 3}}},
		{"inf_vertex", b, []Pt{{1, 1}, {inf, 2}, {3, 3}}},
		{"neg_inf_vertex", b, []Pt{{1, 1}, {-inf, 2}, {3, 3}}},
		{"nan_box", box{nan, 0, 10, 10}, []Pt{{1, 1}, {2, 1}, {2, 2}}},
		{"reversed_box", box{10, 0, 0, 10}, []Pt{{1, 1}, {2, 1}, {2, 2}}},
	} {
		out, _ := tc.clip.clip(tc.in, tmp)
		if len(out) != 0 {
			t.Fatalf("%s: expected empty clip result, got %v", tc.name, out)
		}
	}

	// Extreme finite vertices (±1e308) must clip cleanly without NaN/Inf.
	huge := []Pt{{-1e308, -1e308}, {1e308, -1e308}, {1e308, 1e308}, {-1e308, 1e308}}
	out, _ := b.clip(huge, tmp)
	if len(out) < 3 {
		t.Fatalf("expected clipped huge quad, got %v", out)
	}
	for _, p := range out {
		if !finite(p.X) || !finite(p.Y) || p.X < b.x0 || p.X > b.x1 || p.Y < b.y0 || p.Y > b.y1 {
			t.Fatalf("clipped huge vertex out of range: %v", p)
		}
	}

	// coverageEvenOdd skips non-finite polygons and boxes without panicking.
	s := &Shape{FillRule: FillEvenOdd}
	s.add(Pt{0, 0}, Pt{nan, 0}, Pt{0, 4})
	s.add(Pt{0, 0}, Pt{inf, 0}, Pt{0, 4})
	s.add(Pt{0, 0}, Pt{1, 1}) // fewer than 3 vertices
	if m := Coverage(s, image.Rect(0, 0, 4, 4)); m == nil {
		t.Fatal("expected non-nil mask")
	} else {
		for i, px := range m.Pix {
			if px != 0 {
				t.Fatalf("expected zero coverage for invalid polygons at %d, got %d", i, px)
			}
		}
	}

	// Extreme finite even-odd quad covers the viewport cleanly.
	sHuge := &Shape{FillRule: FillEvenOdd}
	sHuge.add(huge...)
	mHuge := Coverage(sHuge, image.Rect(0, 0, 4, 4))
	if mHuge == nil || mHuge.AlphaAt(2, 2).A != 255 {
		t.Fatalf("expected full coverage for huge even-odd quad, got %v", mHuge)
	}

	// eoXAtY with non-finite dxdy falls back to overflow-safe interpolation.
	e := eoEdge{y0: -1e308, y1: 1e308, x0: -1e308, x1: 1e308, dxdy: inf}
	if x := eoXAtY(e, 0); !finite(x) {
		t.Fatalf("eoXAtY returned non-finite %v", x)
	}

	// addAnalyticSpanEdge guards invalid dimensions, non-finite inputs, and extreme spans.
	rowDiff := make([]float64, 6)
	addAnalyticSpanEdge(rowDiff, 0, 1, 0, 1, 1)
	addAnalyticSpanEdge(rowDiff[:2], 4, 1, 0, 1, 1)
	addAnalyticSpanEdge(rowDiff, 4, nan, 0, 1, 1)
	addAnalyticSpanEdge(rowDiff, 4, 1, nan, 2, 1)
	addAnalyticSpanEdge(rowDiff, 4, 1, 0, inf, 1)
	addAnalyticSpanEdge(rowDiff, 4, 1, 0, 2, nan)
	addAnalyticSpanEdge(rowDiff, 4, 1e308, 0, 2, 1e308)
	for i, v := range rowDiff {
		if v != 0 {
			t.Fatalf("invalid addAnalyticSpanEdge mutated rowDiff[%d]=%v", i, v)
		}
	}
	// Extreme finite diagonal spanning [-1e308, +1e308] must keep finite non-zero contribution.
	addAnalyticSpanEdge(rowDiff, 4, 1, -1e308, 1e308, 1)
	var sum float64
	for _, v := range rowDiff {
		if !finite(v) {
			t.Fatalf("addAnalyticSpanEdge produced non-finite value in %v", rowDiff)
		}
		sum += v
	}
	if sum == 0 || math.Abs(rowDiff[0]) < 0.4 {
		t.Fatalf("expected meaningful finite derivative for extreme diagonal, got %v", rowDiff)
	}
	// Extreme dy over tiny span must not overflow signedDy/span into +Inf/NaN.
	clear(rowDiff)
	addAnalyticSpanEdge(rowDiff, 4, 1e308, 1, 1+1e-10, 1)
	for i, v := range rowDiff {
		if !finite(v) {
			t.Fatalf("tiny-span extreme dy produced non-finite rowDiff[%d]=%v", i, v)
		}
	}
}

func TestCoverageUnionLargeOriginAndTrim(t *testing.T) {
	// Large positive and negative integer origins must not overflow oy*unionSub or ox<<16.
	for _, origin := range []image.Point{
		{X: 1 << 48, Y: 1 << 48},
		{X: -(1 << 48), Y: -(1 << 48)},
		{X: math.MaxInt/4 - 16, Y: math.MaxInt/4 - 16},
	} {
		fx, fy := float64(origin.X), float64(origin.Y)
		s := &Shape{}
		s.add(Pt{fx - 1e308, fy - 1e308}, Pt{fx + 1e308, fy - 1e308}, Pt{fx + 1e308, fy + 1e308}, Pt{fx - 1e308, fy + 1e308})
		r := image.Rect(origin.X, origin.Y, origin.X+4, origin.Y+4)
		m := CoverageUnion(s, r)
		if m == nil {
			t.Fatalf("origin %v returned nil mask", origin)
		}
		if got := m.AlphaAt(2, 2).A; got != 255 {
			t.Fatalf("origin %v huge quad alpha = %d, want 255", origin, got)
		}
	}

	// Ordinary shifted quad at moderate-large integer origin retains exact coverage.
	ox, oy := 1<<30, -(1 << 30)
	fx, fy := float64(ox), float64(oy)
	s := &Shape{}
	s.add(Pt{fx + 1, fy + 1}, Pt{fx + 5, fy + 1}, Pt{fx + 5, fy + 5}, Pt{fx + 1, fy + 5})
	m := CoverageUnion(s, image.Rect(ox, oy, ox+6, oy+6))
	if m == nil || m.AlphaAt(2, 2).A != 255 || m.AlphaAt(0, 0).A != 0 {
		t.Fatalf("unexpected shifted CoverageUnion result: center=%d corner=%d", m.AlphaAt(2, 2).A, m.AlphaAt(0, 0).A)
	}

	// Extreme-slope edge (subnormal dy overflow) exercises badSlope -> interpClamped path.
	sSlope := &Shape{}
	sSlope.add(Pt{-1e308, 0}, Pt{1e308, 2}, Pt{1e308, 4}, Pt{-1e308, 4})
	if ms := CoverageUnion(sSlope, image.Rect(0, 0, 4, 4)); ms == nil || ms.AlphaAt(2, 3).A != 255 {
		t.Fatalf("expected filled bottom row on extreme-slope polygon, got %v", ms)
	}

	// Vertical span overflow (by-ay == +Inf while bx-ax is finite) must still trigger
	// badSlope -> interpClamped so x=2 splits left half (0) from right half (255).
	sVert := &Shape{}
	sVert.add(Pt{0, -1e308}, Pt{4, 1e308}, Pt{10, 1e308}, Pt{10, -1e308})
	mv := CoverageUnion(sVert, image.Rect(0, 0, 4, 4))
	if mv == nil {
		t.Fatal("vertical overflow CoverageUnion returned nil")
	}
	for y := range 4 {
		if mv.AlphaAt(0, y).A != 0 || mv.AlphaAt(1, y).A != 0 || mv.AlphaAt(2, y).A != 255 || mv.AlphaAt(3, y).A != 255 {
			t.Fatalf("row %d vertical overflow coverage = [%d %d %d %d], want [0 0 255 255]",
				y, mv.AlphaAt(0, y).A, mv.AlphaAt(1, y).A, mv.AlphaAt(2, y).A, mv.AlphaAt(3, y).A)
		}
	}

	// Valid large region (7000x7000) must not overshoot pool caps via 25% growth.
	var scLarge unionScratch
	sLarge := &Shape{}
	sLarge.add(Pt{0, 0}, Pt{10, 0}, Pt{10, 10}, Pt{0, 10})
	pixLarge := make([]byte, 7000*7000)
	scLarge.fill(pixLarge[:7000*7000], sLarge, 0, 0, 7000, 7000)
	startsPtr := &scLarge.starts[0]
	rowDiffPtr := &scLarge.rowDiff[0]
	startsCap, rowDiffCap := cap(scLarge.starts), cap(scLarge.rowDiff)
	if startsCap > maxPooledUnionStarts || rowDiffCap > maxPooledUnionRowDiff {
		t.Fatalf("7000x7000 growBounded overshot pool caps: starts=%d (cap %d) rowDiff=%d (cap %d)",
			startsCap, maxPooledUnionStarts, rowDiffCap, maxPooledUnionRowDiff)
	}
	scLarge.trim()
	if scLarge.starts == nil || scLarge.rowDiff == nil {
		t.Fatal("7000x7000 valid region buffers were dropped by trim()")
	}
	scLarge.fill(pixLarge[:7000*7000], sLarge, 0, 0, 7000, 7000)
	if &scLarge.starts[0] != startsPtr || &scLarge.rowDiff[0] != rowDiffPtr {
		t.Fatal("7000x7000 second fill did not reuse pooled starts/rowDiff backing arrays")
	}

	// unionScratch.trim boundary tests: exact cap retained, cap+1 dropped.
	var scAtCap unionScratch
	scAtCap.edges = make([]unionEdge, 0, maxPooledUnionEdges)
	scAtCap.starts = make([]int32, 0, maxPooledUnionStarts)
	scAtCap.xs = make([]int32, 0, maxPooledUnionCrosses)
	scAtCap.rowDiff = make([]int32, 0, maxPooledUnionRowDiff)
	scAtCap.trim()
	if scAtCap.edges == nil || scAtCap.starts == nil || scAtCap.xs == nil || scAtCap.rowDiff == nil {
		t.Fatal("unionScratch.trim dropped buffers at exact pool cap")
	}

	var scOverCap unionScratch
	scOverCap.edges = make([]unionEdge, 0, maxPooledUnionEdges+1)
	scOverCap.starts = make([]int32, 0, maxPooledUnionStarts+1)
	scOverCap.xs = make([]int32, 0, maxPooledUnionCrosses+1)
	scOverCap.rowDiff = make([]int32, 0, maxPooledUnionRowDiff+1)
	scOverCap.trim()
	if scOverCap.edges != nil || scOverCap.starts != nil || scOverCap.xs != nil || scOverCap.rowDiff != nil {
		t.Fatal("unionScratch.trim retained buffers over pool cap")
	}
	(*unionScratch)(nil).trim()
}

func TestOperationBoundsOverflowAndNilPath(t *testing.T) {
	nan32 := float32(math.NaN())
	inf32 := float32(math.Inf(1))

	// StrokeStyle.Outset rejects width * miterLimit overflow.
	stOverflow := &StrokeStyle{Width: 1e308, Join: JoinMiter, MiterLimit: 10}
	if _, ok := stOverflow.Outset(); ok {
		t.Fatal("expected StrokeStyle.Outset overflow to return ok=false")
	}

	// expandAndClipBounds rejects overflowed expansion, NaN, and negative grow.
	if _, _, ok := expandAndClipBounds(nil, Pt{-1e308, 0}, Pt{1e308, 1}, 1e308, 0); ok {
		t.Fatal("expected expandAndClipBounds overflow to return ok=false")
	}
	if _, _, ok := expandAndClipBounds(nil, Pt{0, 0}, Pt{1, 1}, -1, 0); ok {
		t.Fatal("expected negative grow to return ok=false")
	}
	if _, _, ok := expandAndClipBounds(nil, Pt{0, 0}, Pt{1, 1}, math.NaN(), 0); ok {
		t.Fatal("expected NaN grow to return ok=false")
	}

	// Operation.Bounds rejects non-finite arc center/radius on uncached and cold-cached paths.
	var pArc Path
	pArc.MoveTo(0, 0)
	for i := range DefaultDerivedMinVerbs() {
		pArc.LineTo(float32(i+1), 0)
	}
	pArc.Arc(nan32, 0, 10, 0, math.Pi)
	cache := NewPathDerivedCache()
	opUncached := Operation{Path: &pArc, Transform: Transform{Scale: 1}}
	if _, _, ok := opUncached.Bounds(); ok {
		t.Fatal("expected NaN arc Bounds ok=false")
	}
	opCached := Operation{Path: &pArc, Transform: Transform{Scale: 1}, DerivedCache: cache, PathID: 1}
	if _, _, ok := opCached.Bounds(); ok {
		t.Fatal("expected NaN arc cold-cached Bounds ok=false")
	}
	if cache.Stats().BoundsMisses != 1 {
		t.Fatalf("expected cold-cached NaN arc to hit boundsColdAndCache (BoundsMisses=1), got %d", cache.Stats().BoundsMisses)
	}

	// Warm cache hit followed by extreme stroke expansion fails through expandAndClipBounds.
	var pLong Path
	pLong.MoveTo(0, 0)
	for i := range DefaultDerivedMinVerbs() {
		pLong.LineTo(float32(i+1), 1)
	}
	opWarm := Operation{Path: &pLong, Transform: Transform{Scale: 1}, DerivedCache: cache, PathID: 2}
	if _, _, ok := opWarm.Bounds(); !ok {
		t.Fatal("expected warm path Bounds ok=true")
	}
	opWarm.Stroke = &StrokeStyle{Width: 1e18, Join: JoinBevel}
	opWarm.StrokeInUserSpace = true
	opWarm.Transform = AffineTransform(1e300, 0, 0, 1e300, 0, 0)
	if _, _, ok := opWarm.Bounds(); ok {
		t.Fatal("expected overflowed cached stroke Bounds ok=false")
	}

	// Overflowed StrokeInUserSpace outset is rejected through expandAndClipBounds.
	var pRect Path
	pRect.MoveTo(0, 0)
	pRect.LineTo(10, 0)
	pRect.LineTo(10, 10)
	pRect.Close()
	opStrokeOverflow := Operation{
		Path:              &pRect,
		Transform:         AffineTransform(1e100, 0, 0, 1e100, 0, 0),
		Stroke:            &StrokeStyle{Width: 1e250, Join: JoinBevel},
		StrokeInUserSpace: true,
	}
	if _, _, ok := opStrokeOverflow.Bounds(); ok {
		t.Fatal("expected overflowed user-space stroke Bounds ok=false")
	}

	// Operation.Key and CoverageKey handle nil Path without panicking.
	opNil := Operation{Transform: Transform{Scale: 1}}
	r := image.Rect(0, 0, 10, 10)
	_ = opNil.Key(r)
	_ = opNil.CoverageKey(r)

	// Non-finite arc radius rejected.
	var pArcInf Path
	pArcInf.Arc(0, 0, inf32, 0, math.Pi)
	if _, _, ok := (&Operation{Path: &pArcInf, Transform: Transform{Scale: 1}}).Bounds(); ok {
		t.Fatal("expected Inf arc radius Bounds ok=false")
	}
}

func TestBlitTileRegionOutlinePathBoundaries(t *testing.T) {
	nan := math.NaN()
	inf := math.Inf(1)

	// sampleRGBANearestClamped clamps NaN, ±Inf, and ±1e30 safely in float64.
	pix := []byte{
		10, 20, 30, 255, 40, 50, 60, 255,
		70, 80, 90, 255, 100, 110, 120, 255,
	}
	m := spriteMap{sx0: 0, sy0: 0, sx1: 2, sy1: 2}
	for _, pt := range [][2]float64{{nan, nan}, {-inf, -inf}, {inf, inf}, {-1e30, 1e30}} {
		_, _, _, a := sampleRGBANearestClamped(pix, 8, 2, 2, &m, pt[0], pt[1])
		if a != 1 {
			t.Fatalf("sampleRGBANearestClamped(%v) alpha=%v, want 1", pt, a)
		}
	}

	// TileRegion rejects NaN, ±Inf, and reversed bounds, while allowing zero-area finite boxes.
	for _, tc := range []struct {
		lo, hi Pt
		wantOK bool
	}{
		{Pt{nan, 0}, Pt{10, 10}, false},
		{Pt{0, 0}, Pt{nan, 10}, false},
		{Pt{0, 0}, Pt{-inf, 10}, false},
		{Pt{0, 0}, Pt{inf, 10}, false},
		{Pt{10, 0}, Pt{5, 10}, false},
		{Pt{0, 10}, Pt{5, 5}, false},
		{Pt{10, 2}, Pt{10, 2}, true},
	} {
		_, ok := TileRegion(tc.lo, tc.hi)
		if ok != tc.wantOK {
			t.Fatalf("TileRegion(%v, %v) ok=%v, want %v", tc.lo, tc.hi, ok, tc.wantOK)
		}
	}

	// Outline handles NaN/Inf width, non-finite vertices, huge width arcLim scaling, and huge miter limit.
	dst := &Shape{}
	StrokeOutline(dst, []Contour{{Pts: []Pt{{0, 0}, {10, 0}}}}, StrokeStyle{Width: nan}, 0.25)
	StrokeOutline(dst, []Contour{{Pts: []Pt{{0, 0}, {10, 0}}}}, StrokeStyle{Width: inf}, 0.25)
	if dst.Polygons() != 0 {
		t.Fatalf("expected no polygons for non-finite width, got %d", dst.Polygons())
	}
	StrokeOutline(dst, []Contour{{Pts: []Pt{{0, 0}, {nan, 1}, {10, 0}}}}, StrokeStyle{Width: 1e160, Cap: CapRound, Join: JoinRound}, 0.25)
	if dst.Polygons() == 0 {
		t.Fatal("expected valid outline after filtering NaN vertex and scaling huge round arc")
	}
	for _, p := range dst.Pts {
		if !finite(p.X) || !finite(p.Y) {
			t.Fatalf("huge round outline produced non-finite vertex %v", p)
		}
	}
	dstMiter := &Shape{}
	StrokeOutline(dstMiter, []Contour{{Pts: []Pt{{0, 0}, {10, 0}, {0, 0}}}}, StrokeStyle{Width: 4, Join: JoinMiter, MiterLimit: 1e200}, 0.25)
	for _, p := range dstMiter.Pts {
		if !finite(p.X) || !finite(p.Y) {
			t.Fatalf("huge miter outline produced non-finite vertex %v", p)
		}
	}

	// Flatten uniform-scale arc checks start point overflow, and direct arc/affineArc reject non-finite inputs.
	var pBigArc Path
	pBigArc.Arc(1e38, 0, 1e38, 0, math.Pi/2)
	if _, ok := Flatten(&pBigArc, Transform{Scale: 1e270}, 0.25); ok {
		t.Fatal("expected overflowed uniform-scale arc Flatten ok=false")
	}
	if out := arc(nil, Pt{0, 0}, nan, 0, math.Pi, 0.25, 0); len(out) != 0 {
		t.Fatalf("arc accepted NaN radius: %v", out)
	}
	if out := arc(nil, Pt{1e308, 0}, 1e308, 0, math.Pi, 0.25, 0); len(out) != 0 {
		t.Fatalf("arc kept overflowed vertices: %v", out)
	}
	if out := affineArc(nil, Pt{0, 0}, 1, 0, 0, 1, nan, 0, math.Pi, 0.25, 0); len(out) != 0 {
		t.Fatalf("affineArc accepted NaN rEff: %v", out)
	}
	if out := affineArc(nil, Pt{1e308, 0}, 1e308, 0, 0, 1e308, 1e308, 0, math.Pi, 0.25, 0); len(out) != 0 {
		t.Fatalf("affineArc kept overflowed vertices: %v", out)
	}
}

func TestHasherQuantEscapeExtremeCoords(t *testing.T) {
	// Long dashed line at ±2^40 translated by 20 vs 60 inside a fixed 80x80 viewport
	// previously saturated to ±1e12 and collided to identical coverage keys.
	var line Path
	line.MoveTo(-0x1p40, 40)
	line.LineTo(0x1p40, 40)
	st := &StrokeStyle{Width: 4, Dash: []float64{0x1p40, 0x1p40}}
	r0 := image.Rect(0, 0, 80, 80)
	op20 := Operation{Path: &line, Transform: Transform{Scale: 1, DX: 20}, Stroke: st, Paint: black, Tolerance: 0.25}
	op60 := Operation{Path: &line, Transform: Transform{Scale: 1, DX: 60}, Stroke: st, Paint: black, Tolerance: 0.25}
	if op20.Key(r0) == op60.Key(r0) {
		t.Fatalf("extreme translated ops collided on Key: %#x", op20.Key(r0))
	}
	if op20.CoverageKey(r0) == op60.CoverageKey(r0) {
		t.Fatalf("extreme translated ops collided on CoverageKey: %#x", op20.CoverageKey(r0))
	}
	// Moving both operation and region by the same whole pixels preserves the key.
	rShift := r0.Add(image.Pt(40, 0))
	if op20.Key(r0) != op60.Key(rShift) || op20.CoverageKey(r0) != op60.CoverageKey(rShift) {
		t.Fatalf("whole-pixel co-translation changed extreme keys: key (%#x vs %#x) cov (%#x vs %#x)",
			op20.Key(r0), op60.Key(rShift), op20.CoverageKey(r0), op60.CoverageKey(rShift))
	}

	// Direct hasher.q boundary and canonicalization checks.
	hashVal := func(v, origin float64) uint64 {
		h := hasher(0x3c6ef372fe94f82b)
		h.q(v, origin)
		return h.sum()
	}
	// Fast path (-0.0 == +0.0) and hot/escape boundary separation at 1e12.
	if hashVal(math.Copysign(0, -1), 0) != hashVal(0, 0) {
		t.Fatal("hasher.q did not normalize -0.0 == +0.0")
	}
	if hashVal(1e12, 0) == hashVal(1e12+1, 0) || hashVal(-1e12, 0) == hashVal(-1e12-1, 0) {
		t.Fatal("hasher.q collided across 1e12 escape boundary")
	}
	if hashVal(0x1p40+20, 0) == hashVal(0x1p40+60, 0) {
		t.Fatal("hasher.q collided for distinct 2^40 offsets")
	}
	// Distinct non-finite categories do not collide, while distinct NaN payloads canonicalize.
	hPosInf := hashVal(math.Inf(1), 0)
	hNegInf := hashVal(math.Inf(-1), 0)
	hNaN1 := hashVal(math.NaN(), 0)
	hNaN2 := hashVal(math.Float64frombits(0x7ff8000000001234), 0)
	hNaN3 := hashVal(math.Float64frombits(0xfff8000000005678), 0)
	if hPosInf == hNegInf || hPosInf == hNaN1 || hNegInf == hNaN1 {
		t.Fatalf("non-finite hasher.q values collided: +Inf=%#x -Inf=%#x NaN=%#x", hPosInf, hNegInf, hNaN1)
	}
	if hNaN1 != hNaN2 || hNaN1 != hNaN3 {
		t.Fatalf("distinct NaN payloads failed to canonicalize: %#x %#x %#x", hNaN1, hNaN2, hNaN3)
	}
}

func TestGradientPhysicalSpanDegeneracy(t *testing.T) {
	stops := []Stop{
		{Offset: 0, Color: scene.Color{R: 1, A: 1}},
		{Offset: 1, Color: scene.Color{B: 1, A: 1}},
	}
	var quad Path
	quad.MoveTo(0, 0)
	quad.LineTo(32, 0)
	quad.LineTo(32, 32)
	quad.LineTo(0, 32)
	quad.Close()
	shQuad, ok := (&Operation{Path: &quad, Transform: Transform{Scale: 1}, Tolerance: 0.25}).Shape()
	if !ok {
		t.Fatal("quad Shape failed")
	}
	r32 := image.Rect(0, 0, 32, 32)

	// 1. High-magnification short user-space linear gradient: Scale(2^38, 2^37) with UX=2^-33 -> 32 px span.
	gLinHigh := &Gradient{
		X0: 0, Y0: 0, X1: 32, Y1: 0,
		UX: 0x1p-33, UY: 0,
		HasMatrix: true, HasUserDir: true,
		A: 0x1p38, D: 0x1p37,
		Stops: stops,
	}
	gx, gy, ok := linearGradientStep(gLinHigh)
	if !ok || math.Abs(gx-1.0/32.0) > 1e-12 || math.Abs(gy) > 1e-12 {
		t.Fatalf("high-zoom linearGradientStep = (%g, %g, %v), want (1/32, 0, true)", gx, gy, ok)
	}
	if plan := LinearGradientTilePlan(gLinHigh); plan.Kind != LinearGradientTileLinear {
		t.Fatalf("LinearGradientTilePlan kind = %v, want LinearGradientTileLinear", plan.Kind)
	}
	imgLin := Rasterize(shQuad, r32, Paint{Gradient: gLinHigh})
	left, mid, right := imgLin.RGBAAt(2, 16), imgLin.RGBAAt(16, 16), imgLin.RGBAAt(30, 16)
	if left.R < 220 || left.B > 40 || mid.R < 100 || mid.B < 100 || right.B < 220 || right.R > 40 {
		t.Fatalf("high-zoom linear gradient collapsed: left=%v mid=%v right=%v", left, mid, right)
	}

	// 2. !HasUserDir with huge column norms (2^1020) prescales by max(s1, s2) without underflowing to zero.
	gHugeScale := &Gradient{
		X0: 0, Y0: 0, X1: 32, Y1: 0,
		HasMatrix: true,
		A:         0x1p1020, D: 0x1p1019,
		Stops: stops,
	}
	gx, gy, ok = linearGradientStep(gHugeScale)
	if !ok || math.Abs(gx-1.0/32.0) > 1e-12 || math.Abs(gy) > 1e-12 {
		t.Fatalf("huge-scale !HasUserDir linearGradientStep = (%g, %g, %v), want (1/32, 0, true)", gx, gy, ok)
	}
	imgHuge := Rasterize(shQuad, r32, Paint{Gradient: gHugeScale})
	if imgHuge.RGBAAt(2, 16).R < 220 || imgHuge.RGBAAt(30, 16).B < 220 {
		t.Fatalf("huge-scale !HasUserDir gradient collapsed: left=%v right=%v", imgHuge.RGBAAt(2, 16), imgHuge.RGBAAt(30, 16))
	}

	// 3. Extreme aspect ratio along either axis (small or large scale) and simultaneous
	//    extreme anisotropy (M = diag(1e308, 1e-308), d = (1e308, 5e-324)) all resolve
	//    cleanly in Frexp/Ldexp exponent space without underflow or overflow.
	gExtremeY := &Gradient{
		X0: 0, Y0: 0, X1: 0, Y1: 64,
		HasMatrix: true,
		A:         1e200, D: 1e-200,
		Stops: stops,
	}
	gx, gy, ok = linearGradientStep(gExtremeY)
	if !ok || math.Abs(gx) > 1e-12 || math.Abs(gy-1.0/64.0) > 1e-12 {
		t.Fatalf("extreme-aspect Y linearGradientStep = (%g, %g, %v), want (0, 1/64, true)", gx, gy, ok)
	}
	gExtremeX := &Gradient{
		X0: 0, Y0: 0, X1: 64, Y1: 0,
		HasMatrix: true,
		A:         1e200, D: 1e-200,
		Stops: stops,
	}
	gx, gy, ok = linearGradientStep(gExtremeX)
	if !ok || math.Abs(gx-1.0/64.0) > 1e-12 || math.Abs(gy) > 1e-12 {
		t.Fatalf("extreme-aspect X linearGradientStep = (%g, %g, %v), want (1/64, 0, true)", gx, gy, ok)
	}
	imgExtremeX := Rasterize(shQuad, r32, Paint{Gradient: gExtremeX})
	if imgExtremeX.RGBAAt(2, 16).R < 220 || imgExtremeX.RGBAAt(30, 16).B < 100 {
		t.Fatalf("extreme-aspect X gradient collapsed: left=%v right=%v", imgExtremeX.RGBAAt(2, 16), imgExtremeX.RGBAAt(30, 16))
	}
	gDualExtreme := &Gradient{
		X0: 0, Y0: 0, X1: 1e308, Y1: math.SmallestNonzeroFloat64,
		HasMatrix: true,
		A:         1e308, D: 1e-308,
		Stops: stops,
	}
	gx, gy, ok = linearGradientStep(gDualExtreme)
	if !ok || !finite(gx) || !finite(gy) || math.Abs(gx*1e308-1.0) > 1e-12 {
		t.Fatalf("dual-extreme linearGradientStep = (%g, %g, %v), want gx~1e-308", gx, gy, ok)
	}
	gUserExtreme := &Gradient{
		X0: 0, Y0: 0, X1: 100, Y1: 0,
		UX: 1e-306, UY: 0,
		HasMatrix: true, HasUserDir: true,
		A: 1e308, D: 1e-308,
		Stops: stops,
	}
	gx, gy, ok = linearGradientStep(gUserExtreme)
	if !ok || math.Abs(gx-0.01) > 1e-12 || math.Abs(gy) > 1e-12 {
		t.Fatalf("user-dir extreme scale linearGradientStep = (%g, %g, %v), want (0.01, 0, true)", gx, gy, ok)
	}

	// 4. Matrixless large-coordinate linear gradient uses Hypot and does not overflow dx*dx+dy*dy.
	gNoMatHuge := &Gradient{X0: 0, Y0: 0, X1: 1e200, Y1: 1e200, Stops: stops}
	gx, gy, ok = linearGradientStep(gNoMatHuge)
	if !ok || !finite(gx) || !finite(gy) || !(gx > 0 && gy > 0) {
		t.Fatalf("large-coord matrixless linearGradientStep = (%g, %g, %v), want finite positive step", gx, gy, ok)
	}
	// Matrixless overflowed delta (X1-X0 = +Inf) and tiny physical span both degenerate cleanly.
	for _, gBad := range []*Gradient{
		{X0: -1e308, Y0: 0, X1: 1e308, Y1: 0, Stops: stops},
		{X0: 0, Y0: 0, X1: 1e-8, Y1: 0, Stops: stops},
		{X0: 0, Y0: 0, X1: 1, Y1: 0, UX: 0x1p-60, UY: 0, HasMatrix: true, HasUserDir: true, A: 0x1p38, D: 0x1p37, Stops: stops},
		{X0: 0, Y0: 0, X1: 0, Y1: 0, UX: 0, UY: 0, HasMatrix: true, HasUserDir: true, A: 0x1p38, D: 0x1p37, Stops: stops},
	} {
		if _, _, ok := linearGradientStep(gBad); ok {
			t.Errorf("degenerate linear gradient %+v unexpectedly succeeded", gBad)
		}
		if plan := LinearGradientTilePlan(gBad); plan.Kind != LinearGradientTileSolid {
			t.Errorf("degenerate linear gradient plan = %v, want Solid", plan.Kind)
		}
	}

	// 5. High-magnification short user-space radial gradients: user r < 1e-12 with physical semi-axes 32x16 px.
	for _, tc := range []struct {
		name  string
		a, d  float64
		rUser float64
	}{
		{"scale_2p38_r_2m33", 0x1p38, 0x1p37, 0x1p-33},
		{"scale_2p48_r_2m43", 0x1p48, 0x1p47, 0x1p-43},
	} {
		gRad := &Gradient{
			X0: 0, Y0: 0, Radius: tc.rUser,
			Radial: true, HasMatrix: true,
			A: tc.a, D: tc.d,
			Stops: stops,
		}
		imgRad := Rasterize(shQuad, r32, Paint{Gradient: gRad})
		center := imgRad.RGBAAt(0, 0)
		midX := imgRad.RGBAAt(16, 0) // physical t = 0.5 along major axis (32 px)
		farY := imgRad.RGBAAt(0, 20) // beyond minor axis (16 px) -> pure blue
		if center.R < 220 || center.B > 30 || midX.R < 100 || midX.B < 100 || farY != (color.RGBA{0, 0, 255, 255}) {
			t.Fatalf("%s radial gradient collapsed: center=%v midX=%v farY=%v", tc.name, center, midX, farY)
		}
	}

	// Non-degenerate anisotropic radial gradient with minor semi-axis 5e-13 (< 1e-12)
	// still renders exact t=0.5 along its major axis at y=0.5 while clamping off-axis pixels to blue.
	gThinRad := &Gradient{
		X0: 0, Y0: 0.5, Radius: 1,
		Radial: true, HasMatrix: true,
		A: 1, D: 5e-13,
		Stops: stops,
	}
	imgThinRad := Rasterize(shQuad, image.Rect(0, 0, 4, 4), Paint{Gradient: gThinRad})
	onAxis := imgThinRad.RGBAAt(0, 0)  // pixel center (0.5, 0.5) -> t = 0.5
	offAxis := imgThinRad.RGBAAt(0, 1) // pixel center (0.5, 1.5) -> t = 2e12 -> clamp to blue
	if onAxis.R < 100 || onAxis.B < 100 || offAxis != (color.RGBA{0, 0, 255, 255}) {
		t.Fatalf("sub-1e-12 minor semi-axis radial gradient wrong: onAxis=%v offAxis=%v", onAxis, offAxis)
	}

	// Degenerate radial gradients (zero/non-finite radius or underflowed semi-axis) fall back to final stop (blue).
	for _, gBadRad := range []*Gradient{
		{X0: 16, Y0: 16, Radius: 0x1p-80, Radial: true, HasMatrix: true, A: 0x1p38, D: 0x1p37, Stops: stops},
		{X0: 16, Y0: 16, Radius: 1e-200, Radial: true, HasMatrix: true, A: 1e-200, D: 1e-200, Stops: stops},
		{X0: 16, Y0: 16, Radius: 0, Radial: true, HasMatrix: true, A: 0x1p38, D: 0x1p37, Stops: stops},
		{X0: 16, Y0: 16, Radius: math.NaN(), Radial: true, Stops: stops},
		{X0: 16, Y0: 16, Radius: math.Inf(1), Radial: true, Stops: stops},
	} {
		img := Rasterize(shQuad, r32, Paint{Gradient: gBadRad})
		if got := img.RGBAAt(16, 16); got != (color.RGBA{0, 0, 255, 255}) {
			t.Errorf("degenerate radial gradient %+v got %v, want blue", gBadRad, got)
		}
	}
}

func TestDeviceSpaceTinyRectAndCanonicalDash(t *testing.T) {
	mkRect := func(x0, y0, w, h float32) *Path {
		var p Path
		p.MoveTo(x0, y0)
		p.LineTo(x0+w, y0)
		p.LineTo(x0+w, y0+h)
		p.LineTo(x0, y0+h)
		p.Close()
		return &p
	}

	// 1. Sub-ULP device-space rectangles (2^-48 px) translated by (100, 100) preserve all 4 corners.
	// Without translation stripping, 100 + 2^-48 rounds to 100 and collapses the short side.
	for _, join := range []Join{JoinMiter, JoinRound, JoinBevel} {
		for _, ccap := range []Cap{CapButt, CapRound, CapSquare} {
			opSquare := Operation{
				Path:      mkRect(0, 0, 0x1p-48, 0x1p-48),
				Transform: Transform{Scale: 1, DX: 100, DY: 100},
				Stroke:    &StrokeStyle{Width: 16, Cap: ccap, Join: join},
				Tolerance: 0.25,
			}
			sh, ok := opSquare.Shape()
			if !ok || sh.Polygons() == 0 {
				t.Fatalf("2^-48 square join=%d cap=%d collapsed: ok=%v polys=%d", join, ccap, ok, sh.Polygons())
			}
			img := Rasterize(sh, image.Rect(88, 88, 112, 112), black)
			if img.RGBAAt(12, 12).A != 255 {
				t.Fatalf("2^-48 square join=%d cap=%d missing center pixel", join, ccap)
			}
			if join == JoinMiter && img.RGBAAt(5, 5).A != 255 {
				t.Fatalf("2^-48 square JoinMiter cap=%d lost miter corner at (93,93): alpha=%d", ccap, img.RGBAAt(5, 5).A)
			}
		}
	}

	// 2^-48 x 32 thin rectangle with CapButt + JoinMiter preserves both top and bottom 8 px miter extensions.
	opThin := Operation{
		Path:      mkRect(0, 0, 0x1p-48, 32),
		Transform: Transform{Scale: 1, DX: 100, DY: 100},
		Stroke:    &StrokeStyle{Width: 16, Cap: CapButt, Join: JoinMiter},
		Tolerance: 0.25,
	}
	shThin, ok := opThin.Shape()
	if !ok || shThin.Polygons() == 0 {
		t.Fatalf("2^-48x32 thin rect failed: ok=%v", ok)
	}
	imgThin := Rasterize(shThin, image.Rect(88, 88, 112, 144), black)
	// World (100, 94) and (100, 138) lie inside the 8 px top/bottom miter extensions of [100, 132].
	if imgThin.RGBAAt(12, 6).A != 255 || imgThin.RGBAAt(12, 50).A != 255 {
		t.Fatalf("2^-48x32 thin rect lost miter end extensions: topA=%d botA=%d",
			imgThin.RGBAAt(12, 6).A, imgThin.RGBAAt(12, 50).A)
	}

	// Overflow when shifting back by anchor returns (nil, false), and non-positive width yields empty shape.
	opOv := Operation{
		Path:      mkRect(0, 0, 1, 1),
		Transform: Transform{Scale: 1, DX: 1.5e308, DY: 0},
		Stroke:    &StrokeStyle{Width: 1e308, Join: JoinMiter},
		Tolerance: 0.25,
	}
	if s, ok := opOv.Shape(); ok || s != nil {
		t.Fatalf("overflowed rect stroke returned (%v, %v), want (nil, false)", s, ok)
	}
	opBadAnchor := Operation{
		Path:      mkRect(1e38, 0, 1e32, 1e32),
		Transform: Transform{Scale: 1e275},
		Stroke:    &StrokeStyle{Width: 4},
		Tolerance: 0.25,
	}
	if s, ok := opBadAnchor.Shape(); ok || s != nil {
		t.Fatalf("overflowed rect anchor returned (%v, %v), want (nil, false)", s, ok)
	}
	opBadVert := Operation{
		Path:      mkRect(0, 0, 1e38, 1e38),
		Transform: Transform{Scale: 1e275},
		Stroke:    &StrokeStyle{Width: 4},
		Tolerance: 0.25,
	}
	if s, ok := opBadVert.Shape(); ok || s != nil {
		t.Fatalf("overflowed rect corner returned (%v, %v), want (nil, false)", s, ok)
	}
	opZeroW := Operation{
		Path:      mkRect(0, 0, 0x1p-48, 0x1p-48),
		Transform: Transform{Scale: 1, DX: 100, DY: 100},
		Stroke:    &StrokeStyle{Width: 0},
		Tolerance: 0.25,
	}
	if s, ok := opZeroW.Shape(); !ok || s.Polygons() != 0 {
		t.Fatalf("zero-width tiny rect returned (polys=%d, ok=%v), want (0, true)", s.Polygons(), ok)
	}
	// Even with Width <= 0, transformed vertex overflow must return (nil, false) consistently with flatten.
	opZeroWOverflow := Operation{
		Path:      mkRect(0, 0, 1e38, 1e38),
		Transform: Transform{Scale: 1e270, DX: 1e308},
		Stroke:    &StrokeStyle{Width: 0},
		Tolerance: 0.25,
	}
	if s, ok := opZeroWOverflow.Shape(); ok || s != nil {
		t.Fatalf("zero-width overflowed rect returned (%v, %v), want (nil, false)", s, ok)
	}

	// 2. hasValidDash and dashPattern inline stack buffer boundary (cap vs cap+1 slow heap path).
	if hasValidDash(nil) || hasValidDash([]float64{}) || hasValidDash([]float64{0, 0}) ||
		hasValidDash([]float64{-1, 2}) || hasValidDash([]float64{math.NaN()}) || hasValidDash([]float64{math.Inf(1), 1}) {
		t.Fatal("hasValidDash accepted invalid dash array")
	}

	// Max inline odd length: 15 (2*15 = 30 <= inlineDashEntries=32) stays on stack buffer.
	odd15 := make([]float64, 15)
	for i := range odd15 {
		odd15[i] = float64(i + 1)
	}
	var inlineBuf [inlineDashEntries]float64
	got15 := dashPattern(odd15, &inlineBuf)
	if len(got15) != 30 || &got15[0] != &inlineBuf[0] {
		t.Fatalf("odd15 did not use inline stack buffer: len=%d", len(got15))
	}
	for i := range 15 {
		if got15[i] != odd15[i] || got15[i+15] != odd15[i] {
			t.Fatalf("odd15 doubled entry mismatch at %d", i)
		}
	}

	// First odd length exceeding inlineDashEntries: 17 (2*17 = 34 > 32) takes heap slow path.
	odd17 := make([]float64, 17)
	for i := range odd17 {
		odd17[i] = float64(i + 1)
	}
	got17 := dashPattern(odd17, &inlineBuf)
	if len(got17) != 34 || &got17[0] == &inlineBuf[0] {
		t.Fatalf("odd17 failed to take heap fallback path: len=%d", len(got17))
	}
	for i := range 17 {
		if got17[i] != odd17[i] || got17[i+17] != odd17[i] {
			t.Fatalf("odd17 doubled entry mismatch at %d", i)
		}
	}
	// Even length returns input slice directly without copying.
	even4 := []float64{4, 2, 6, 3}
	gotEven := dashPattern(even4, &inlineBuf)
	if len(gotEven) != 4 || &gotEven[0] != &even4[0] {
		t.Fatal("even dash array did not return original slice")
	}

	// Zero heap allocations for hasValidDash, inline odd dashPattern, and Operation.Key with odd dash.
	if !paintRaceDetector() {
		if allocs := testing.AllocsPerRun(50, func() {
			if !hasValidDash(odd15) {
				t.Fatal("unexpected false")
			}
		}); allocs != 0 {
			t.Fatalf("hasValidDash allocated %v allocs/op, want 0", allocs)
		}
		if allocs := testing.AllocsPerRun(50, func() {
			var buf [inlineDashEntries]float64
			pat := dashPattern(odd15, &buf)
			if len(pat) != 30 {
				t.Fatal("unexpected len")
			}
		}); allocs != 0 {
			t.Fatalf("inline odd dashPattern allocated %v allocs/op, want 0", allocs)
		}
		// StrokeOutline with pre-allocated Shape and inline odd dash must not allocate for dash doubling.
		var pre Shape
		pre.Pts = make([]Pt, 0, 512)
		pre.Ends = make([]int, 0, 64)
		lineContours := []Contour{{Pts: []Pt{{0, 4}, {40, 4}}}}
		odd3 := []float64{4, 2, 3}
		stOdd3 := StrokeStyle{Width: 2, Cap: CapButt, Dash: odd3}
		StrokeOutline(&pre, lineContours, stOdd3, 0.25) // warm outliner pool
		if allocs := testing.AllocsPerRun(50, func() {
			pre.Pts = pre.Pts[:0]
			pre.Ends = pre.Ends[:0]
			StrokeOutline(&pre, lineContours, stOdd3, 0.25)
		}); allocs != 0 {
			t.Fatalf("StrokeOutline with inline odd dash allocated %v allocs/op, want 0", allocs)
		}
		// Operation.Key and CoverageKey with odd dash (both inline and > 32) allocate 0 allocs/op.
		var pKey Path
		pKey.MoveTo(2, 10)
		pKey.LineTo(62, 10)
		opKeyOdd := Operation{
			Path:      &pKey,
			Transform: Transform{Scale: 1},
			Stroke:    &StrokeStyle{Width: 4, Cap: CapButt, Dash: odd17, DashOffset: 1.5},
			Paint:     black,
			Tolerance: 0.25,
		}
		regKey := image.Rect(0, 0, 64, 20)
		if allocs := testing.AllocsPerRun(50, func() {
			_ = opKeyOdd.Key(regKey)
			_ = opKeyOdd.CoverageKey(regKey)
		}); allocs != 0 {
			t.Fatalf("Operation.Key/CoverageKey with odd dash allocated %v allocs/op, want 0", allocs)
		}
	}

	// 3. Operation.Key and CoverageKey canonicalize equivalent dash patterns and match rendered pixels.
	var pLine Path
	pLine.MoveTo(2, 10)
	pLine.LineTo(62, 10)
	reg := image.Rect(0, 0, 64, 20)
	makeOp := func(dash []float64) *Operation {
		return &Operation{
			Path:      &pLine,
			Transform: Transform{Scale: 1},
			Stroke:    &StrokeStyle{Width: 4, Cap: CapButt, Dash: dash, DashOffset: 1.5},
			Paint:     black,
			Tolerance: 0.25,
		}
	}
	odd17Doubled := append(slices.Clone(odd17), odd17...)
	for _, pair := range [][2][]float64{
		{{3}, {3, 3}},
		{{2, 4, 6}, {2, 4, 6, 2, 4, 6}},
		{odd17, odd17Doubled},
		{nil, {}},
		{nil, {0, 0}},
		{nil, {-1, 2}},
		{nil, {math.NaN()}},
		{nil, {math.Inf(1), 1}},
	} {
		opA, opB := makeOp(pair[0]), makeOp(pair[1])
		if opA.Key(reg) != opB.Key(reg) || opA.CoverageKey(reg) != opB.CoverageKey(reg) {
			t.Fatalf("equivalent dashes %v vs %v produced distinct keys", pair[0], pair[1])
		}
		shA, okA := opA.Shape()
		shB, okB := opB.Shape()
		if !okA || !okB {
			t.Fatalf("Shape failed for dash pair %v / %v", pair[0], pair[1])
		}
		imgA, imgB := Rasterize(shA, reg, black), Rasterize(shB, reg, black)
		if !slices.Equal(imgA.Pix, imgB.Pix) {
			t.Fatalf("equivalent dashes %v vs %v rendered different pixels", pair[0], pair[1])
		}
	}
	// Distinct effective dash patterns must not collide.
	if makeOp([]float64{3}).Key(reg) == makeOp([]float64{4}).Key(reg) ||
		makeOp([]float64{2, 4}).Key(reg) == makeOp([]float64{4, 2}).Key(reg) ||
		makeOp([]float64{3}).Key(reg) == makeOp(nil).Key(reg) {
		t.Fatal("distinct dash patterns collided on Operation.Key")
	}
}
