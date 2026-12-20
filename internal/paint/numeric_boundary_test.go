package paint

import (
	"image"
	"math"
	"testing"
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
