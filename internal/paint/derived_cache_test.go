package paint

import (
	"fmt"
	"image"
	"math"
	"math/rand/v2"
	"sync"
	"testing"
	"unsafe"

	"github.com/linuxsong/ambi/internal/scene"
)

func buildPolylinePath(n int, x0, y0, dx, amp float32) Path {
	p := NewPathCap(n, n*2)
	p.MoveTo(x0, y0)
	for i := 1; i < n; i++ {
		x := x0 + float32(i)*dx
		y := y0 + float32(math.Sin(float64(i)*0.15))*amp
		p.LineTo(x, y)
	}
	return p
}

func assertOpMatchesUncached(t *testing.T, label string, base Operation, region image.Rectangle) {
	t.Helper()
	uncached := base
	uncached.DerivedCache = nil
	uncached.PathID = 0
	uncached.ForceUncached = false

	gotLo, gotHi, gotOK := base.Bounds()
	wantLo, wantHi, wantOK := uncached.Bounds()
	if gotOK != wantOK ||
		math.Float64bits(gotLo.X) != math.Float64bits(wantLo.X) ||
		math.Float64bits(gotLo.Y) != math.Float64bits(wantLo.Y) ||
		math.Float64bits(gotHi.X) != math.Float64bits(wantHi.X) ||
		math.Float64bits(gotHi.Y) != math.Float64bits(wantHi.Y) {
		t.Fatalf("%s: Bounds mismatch:\n  got  lo=(%g,%g) hi=(%g,%g) ok=%v\n  want lo=(%g,%g) hi=(%g,%g) ok=%v",
			label, gotLo.X, gotLo.Y, gotHi.X, gotHi.Y, gotOK, wantLo.X, wantLo.Y, wantHi.X, wantHi.Y, wantOK)
	}

	gotKey := base.Key(region)
	wantKey := uncached.Key(region)
	if gotKey != wantKey {
		t.Fatalf("%s: Key(%v) = %#x, want %#x", label, region, gotKey, wantKey)
	}

	gotCov := base.CoverageKey(region)
	wantCov := uncached.CoverageKey(region)
	if gotCov != wantCov {
		t.Fatalf("%s: CoverageKey(%v) = %#x, want %#x", label, region, gotCov, wantCov)
	}
}

func TestDerivedCacheFootprintAndStructSizes(t *testing.T) {
	if got := unsafe.Sizeof(Path{}); got != 48 {
		t.Fatalf("unsafe.Sizeof(Path{}) = %d, want 48", got)
	}
	if got := unsafe.Sizeof(derivedPathSlot{}); got != 88 {
		t.Fatalf("unsafe.Sizeof(derivedPathSlot{}) = %d, want 88", got)
	}
	c := NewPathDerivedCache()
	if c.Capacity() != derivedCacheSets*derivedCacheWays {
		t.Fatalf("Capacity() = %d, want %d", c.Capacity(), derivedCacheSets*derivedCacheWays)
	}
	if c.Bytes() != int(unsafe.Sizeof(*c)) {
		t.Fatalf("Bytes() = %d, want %d", c.Bytes(), unsafe.Sizeof(*c))
	}
	var nilCache *PathDerivedCache
	if nilCache.Bytes() != 0 || nilCache.Disabled() {
		t.Fatalf("nil cache should report 0 bytes and not disabled")
	}
	nilCache.SetDisabled(true)
	nilCache.SetMinVerbs(8)
	nilCache.Reset()
	if got := nilCache.Stats(); got != (DerivedCacheStats{}) {
		t.Fatalf("nil cache Stats() = %+v, want zero", got)
	}
	nilCache.NoteFallback(nil, true, true)
}

func TestPathConstructorsAndCommandCount(t *testing.T) {
	var nilPath *Path
	if nilPath.CommandCount() != 0 {
		t.Fatalf("(*Path)(nil).CommandCount() = %d, want 0", nilPath.CommandCount())
	}
	p := NewPathCap(4, 8)
	p.MoveTo(0, 0)
	p.LineTo(10, 0)
	p.QuadTo(15, 5, 20, 10)
	p.Close()
	if p.CommandCount() != 4 {
		t.Fatalf("CommandCount() = %d, want 4", p.CommandCount())
	}
}

func TestDerivedCacheExactNumericalDomainCounterexamples(t *testing.T) {
	c := NewPathDerivedCache()
	c.SetMinVerbs(4)
	r := image.Rect(0, 0, 128, 128)
	colorPaint := Paint{Color: scene.Color{R: 0.2, G: 0.4, B: 0.8, A: 1}}
	stroke1 := &StrokeStyle{Width: 2, Cap: CapRound, Join: JoinRound}

	t.Run("neg_2_minus_53_plus_tx1_outset1", func(t *testing.T) {
		p := buildPolylinePath(8, 0, 0, 1, 10)
		p.args[0] = -float32(math.Exp2(-53)) // (-2^-53 + 1) - 1 vs (-2^-53 - 1) + 1 counterexample
		op := Operation{
			Path: &p, Transform: Transform{Scale: 1, DX: 1, DY: 0},
			Stroke: stroke1, Paint: colorPaint, Tolerance: 0.25, DerivedCache: c, PathID: 1,
		}
		assertOpMatchesUncached(t, "neg_2_minus_53", op, r)
		st := c.Stats()
		if st.Disqualified == 0 {
			t.Fatalf("expected x=-2^-53 path to be disqualified, stats=%+v", st)
		}

		// SmallestNonzeroFloat32 lies below 2^-32 grid -> must disqualify and remain exact.
		pSmall := buildPolylinePath(8, 0, 0, 1, 10)
		pSmall.args[0] = math.SmallestNonzeroFloat32
		opSmall := Operation{
			Path: &pSmall, Transform: Transform{Scale: 1, DX: 1, DY: 0},
			Stroke: stroke1, Paint: colorPaint, Tolerance: 0.25, DerivedCache: c, PathID: 2,
		}
		assertOpMatchesUncached(t, "smallest_nonzero_f32", opSmall, r)
		// Second draw with disqualified path records fallback instead of hit.
		assertOpMatchesUncached(t, "smallest_nonzero_f32_second", opSmall, r)
		if c.Stats().BoundsFallbacks == 0 || c.Stats().KeyFallbacks == 0 {
			t.Fatalf("expected fallbacks on disqualified repeat, stats=%+v", c.Stats())
		}

		// Sub-grid point -2^-33 also fails onGrid2Neg32.
		pSub := buildPolylinePath(8, 0, 0, 1, 10)
		pSub.args[0] = -float32(math.Exp2(-33))
		opSub := Operation{
			Path: &pSub, Transform: Transform{Scale: 1, DX: 1, DY: 0},
			Stroke: stroke1, Paint: colorPaint, Tolerance: 0.25, DerivedCache: c, PathID: 3,
		}
		assertOpMatchesUncached(t, "neg_2_minus_33", opSub, r)
		assertOpMatchesUncached(t, "neg_2_minus_33_repeat", opSub, r)
	})

	t.Run("large_translation_and_bounds", func(t *testing.T) {
		p := buildPolylinePath(10, 10, 10, 5, 10)
		// Exact boundary 2^18 is eligible.
		txIn := float64(1 << 18)
		rIn := image.Rect(int(txIn), 0, int(txIn)+128, 128)
		opIn := Operation{
			Path: &p, Transform: Transform{Scale: 1, DX: txIn, DY: 0},
			Stroke: stroke1, Paint: colorPaint, Tolerance: 0.25, DerivedCache: c, PathID: 10,
		}
		assertOpMatchesUncached(t, "tx_at_2p18_miss", opIn, rIn)
		assertOpMatchesUncached(t, "tx_at_2p18_hit", opIn, rIn)

		// 2^18 + 1 and 1<<21 exceed safe domain -> fallback cleanly.
		for _, badTX := range []float64{float64(1<<18 + 1), -float64(1<<18 + 1), float64(1 << 21), -float64(1 << 21)} {
			rBad := image.Rect(int(badTX), 0, int(badTX)+128, 128)
			opBad := Operation{
				Path: &p, Transform: Transform{Scale: 1, DX: badTX, DY: 0},
				Stroke: stroke1, Paint: colorPaint, Tolerance: 0.25, DerivedCache: c, PathID: 10,
			}
			before := c.Stats().BoundsFallbacks
			assertOpMatchesUncached(t, fmt.Sprintf("tx_%.0f", badTX), opBad, rBad)
			if c.Stats().BoundsFallbacks == before {
				t.Fatalf("tx=%g should trigger bounds fallback", badTX)
			}
		}
	})

	t.Run("coord_domain_2p18_and_scale2", func(t *testing.T) {
		// Max X is strictly <= 2^17 so 2*X <= 2^18 (exact 2x upper boundary).
		pOk := buildPolylinePath(8, (1<<17)-7, 10, 1, 5)
		op1 := Operation{Path: &pOk, Transform: Transform{Scale: 1, DX: 10, DY: 20}, Paint: colorPaint, Tolerance: 0.25, DerivedCache: c, PathID: 11}
		op2 := Operation{Path: &pOk, Transform: Transform{Scale: 2, DX: 10, DY: 20}, Paint: colorPaint, Tolerance: 0.25, DerivedCache: c, PathID: 11}
		assertOpMatchesUncached(t, "scale1_at_2p17_miss", op1, r)
		st1Before := c.Stats()
		assertOpMatchesUncached(t, "scale1_at_2p17_hit", op1, r)
		if st := c.Stats(); st.BoundsHits <= st1Before.BoundsHits || st.KeyHits <= st1Before.KeyHits {
			t.Fatalf("scale1 max=2^17 failed to hit cache: before=%+v after=%+v", st1Before, st)
		}
		assertOpMatchesUncached(t, "scale2_at_2p17_miss", op2, image.Rect(0, 0, 128, 128))
		st2Before := c.Stats()
		assertOpMatchesUncached(t, "scale2_at_2p17_hit", op2, image.Rect(0, 0, 128, 128))
		if st := c.Stats(); st.BoundsHits <= st2Before.BoundsHits || st.KeyHits <= st2Before.KeyHits {
			t.Fatalf("scale2 max=2^17 (scaled 2^18) failed to hit cache: before=%+v after=%+v", st2Before, st)
		}

		// Max X = 2^17 + 1: eligible at 1x, exceeds 2^18 after 2x scaling -> disqualifies 2x slot only.
		pEdge := buildPolylinePath(8, (1<<17)-6, 10, 1, 5)
		opE1 := Operation{Path: &pEdge, Transform: Transform{Scale: 1, DX: 0, DY: 0}, Paint: colorPaint, Tolerance: 0.25, DerivedCache: c, PathID: 12}
		opE2 := Operation{Path: &pEdge, Transform: Transform{Scale: 2, DX: 0, DY: 0}, Paint: colorPaint, Tolerance: 0.25, DerivedCache: c, PathID: 12}
		assertOpMatchesUncached(t, "edge_scale1_miss", opE1, r)
		assertOpMatchesUncached(t, "edge_scale1_hit", opE1, r)
		hitsBefore := c.Stats().BoundsHits
		disqBefore := c.Stats().Disqualified
		assertOpMatchesUncached(t, "edge_scale2_disq", opE2, r)
		if c.Stats().Disqualified <= disqBefore {
			t.Fatalf("expected scale2 at max=2^17+1 to disqualify")
		}
		assertOpMatchesUncached(t, "edge_scale1_still_hits", opE1, r)
		if c.Stats().BoundsHits <= hitsBefore {
			t.Fatalf("scale1 slot should remain cached after scale2 disqualification")
		}
	})

	t.Run("negative_zero_and_half_subpixel_critical_and_rel_bounds", func(t *testing.T) {
		p := NewPathCap(8, 16)
		negZero := float32(math.Copysign(0, -1))
		halfSub := float32(1.0 / 128.0) // exact 0.5 * (1/64) critical boundary for hasher.q rounding
		p.MoveTo(negZero, halfSub)
		p.LineTo(10+halfSub, negZero)
		p.LineTo(20, 15)
		p.LineTo(30, 25)
		op := Operation{
			Path:         &p,
			Transform:    Transform{Scale: 1, DX: math.Copysign(0, -1), DY: 10},
			Paint:        colorPaint,
			Tolerance:    0.25,
			DerivedCache: c,
			PathID:       13,
		}
		assertOpMatchesUncached(t, "neg_zero_half_sub_miss", op, r)
		op.Transform.DX = 20
		assertOpMatchesUncached(t, "neg_zero_half_sub_shifted", op, r.Add(image.Pt(20, 0)))

		// Relative origin exceeding 2^18 falls back.
		opBigRel := op
		opBigRel.Transform = Transform{Scale: 1, DX: -(1 << 17), DY: 0}
		assertOpMatchesUncached(t, "rel_origin_overflow", opBigRel, image.Rect(1<<18, 0, (1<<18)+32, 32))

		// Key() called before Bounds() uses keyH1Validated path cleanly.
		pDirect := buildPolylinePath(8, 0, 0, 2, 4)
		opDirect := Operation{Path: &pDirect, Transform: Transform{Scale: 1, DX: 5, DY: 5}, Paint: colorPaint, Tolerance: 0.25, DerivedCache: c, PathID: 14}
		k1 := opDirect.Key(r)
		uncached := opDirect
		uncached.DerivedCache = nil
		if k1 != uncached.Key(r) {
			t.Fatalf("direct Key miss = %#x, want %#x", k1, uncached.Key(r))
		}
		assertOpMatchesUncached(t, "direct_key_then_bounds_hit", opDirect, r)

		// Direct Key() on path containing Arc must disqualify without Bounds().
		var pArcDirect Path
		pArcDirect.MoveTo(0, 0)
		pArcDirect.LineTo(10, 0)
		pArcDirect.LineTo(20, 10)
		pArcDirect.Arc(30, 30, 10, 0, math.Pi)
		opArcDirect := Operation{Path: &pArcDirect, Transform: Transform{Scale: 1}, Paint: colorPaint, Tolerance: 0.25, DerivedCache: c, PathID: 141}
		kArc := opArcDirect.Key(r)
		uArc := opArcDirect
		uArc.DerivedCache = nil
		if kArc != uArc.Key(r) {
			t.Fatalf("direct arc Key = %#x, want %#x", kArc, uArc.Key(r))
		}

		// Close-only path has no points -> disqualifies.
		var pCloseOnly Path
		for range 6 {
			pCloseOnly.Close()
		}
		opClose := Operation{Path: &pCloseOnly, Transform: Transform{Scale: 1}, Paint: colorPaint, Tolerance: 0.25, DerivedCache: c, PathID: 142}
		assertOpMatchesUncached(t, "close_only_bounds_and_key", opClose, r)
		kClose := opClose.Key(r)
		uClose := opClose
		uClose.DerivedCache = nil
		if kClose != uClose.Key(r) {
			t.Fatalf("close-only Key = %#x, want %#x", kClose, uClose.Key(r))
		}
		// Close-only with PathID 143 calling Key directly first (hits !anyPoint in keyH1Validated).
		opCloseKey := Operation{Path: &pCloseOnly, Transform: Transform{Scale: 1}, Paint: colorPaint, Tolerance: 0.25, DerivedCache: c, PathID: 143}
		if got := opCloseKey.Key(r); got != uClose.Key(r) {
			t.Fatalf("direct close-only Key = %#x, want %#x", got, uClose.Key(r))
		}
	})

	t.Run("outset_boundaries_and_cap_square", func(t *testing.T) {
		p := buildPolylinePath(8, 0, 0, 2, 5)
		// Valid integer outset 2^18 (CapRound, JoinRound => outset = width/2 = 2^18) -> eligible and hits on repeat.
		opMaxOut := Operation{
			Path: &p, Transform: Transform{Scale: 1},
			Stroke: &StrokeStyle{Width: 2 * (1 << 18), Cap: CapRound, Join: JoinRound},
			Paint:  colorPaint, Tolerance: 0.25, DerivedCache: c, PathID: 15,
		}
		assertOpMatchesUncached(t, "outset_2p18_miss", opMaxOut, r)
		outBefore := c.Stats()
		assertOpMatchesUncached(t, "outset_2p18_hit", opMaxOut, r)
		if outAfter := c.Stats(); outAfter.BoundsHits <= outBefore.BoundsHits || outAfter.KeyHits <= outBefore.KeyHits {
			t.Fatalf("outset=2^18 (CapRound/JoinRound) failed to hit cache: before=%+v after=%+v", outBefore, outAfter)
		}
		// Outset exceeding 2^18 and irrational CapSquare outset -> fallback cleanly.
		for name, st := range map[string]*StrokeStyle{
			"outset_over_2p18": {Width: 2 * ((1 << 18) + 1), Cap: CapRound, Join: JoinRound},
			"cap_square":       {Width: 3, Cap: CapSquare, Join: JoinRound},
		} {
			op := Operation{
				Path: &p, Transform: Transform{Scale: 1},
				Stroke: st, Paint: colorPaint, Tolerance: 0.25, DerivedCache: c, PathID: 15,
			}
			bBefore := c.Stats().BoundsFallbacks
			kBefore := c.Stats().KeyFallbacks
			assertOpMatchesUncached(t, name, op, r)
			if c.Stats().BoundsFallbacks == bBefore || c.Stats().KeyFallbacks == kBefore {
				t.Fatalf("%s expected both bounds and key fallbacks", name)
			}
		}
	})
}

func TestDerivedCacheSameFrameSwitchClipPolysAndDynamicFallbacks(t *testing.T) {
	c := NewPathDerivedCache()
	c.SetMinVerbs(4)

	p := NewPathCap(10, 24)
	p.MoveTo(10, 10)
	p.LineTo(40, 20)
	p.QuadTo(60, 5, 80, 35)
	p.CubicTo(90, 50, 100, 10, 120, 40)
	p.Close()

	rFull := image.Rect(0, 0, 150, 100)
	rShift := image.Rect(15, -5, 165, 95)
	grad := &Gradient{
		X0: 0, Y0: 0, X1: 0, Y1: 80,
		Stops: []Stop{{Offset: 0, Color: scene.Color{R: 1, A: 1}}, {Offset: 1, Color: scene.Color{B: 1, A: 0}}},
	}
	solid := Paint{Color: scene.Color{R: 0.1, G: 0.7, B: 0.3, A: 1}}
	poly := [][]Pt{{{X: 20, Y: 5}, {X: 110, Y: 5}, {X: 110, Y: 45}, {X: 20, Y: 45}}}

	// Warm both Bounds and Key/CoverageKey with translation (15, -5) and relative region.
	base := Operation{
		Path: &p, Transform: Transform{Scale: 1, DX: 15, DY: -5},
		Stroke: &StrokeStyle{Width: 2, Cap: CapRound, Join: JoinRound},
		Paint:  solid, Tolerance: 0.25, DerivedCache: c, PathID: 21,
	}
	assertOpMatchesUncached(t, "A_solid_stroke_cold", base, rShift)

	// Translate to (45, 25) while keeping same relative rect (shifted by delta translation).
	base2 := base
	base2.Transform = Transform{Scale: 1, DX: 45, DY: 25}
	assertOpMatchesUncached(t, "A_solid_stroke_hot", base2, rShift.Add(image.Pt(30, 30)))

	// B: fill with gradient and different region width (triggers H0 mismatch, then caches new H0).
	fillOp := Operation{
		Path: &p, Transform: Transform{Scale: 1, DX: 45, DY: 25},
		FillRule: FillNonZero, Paint: Paint{Gradient: grad},
		Tolerance: 0.25, DerivedCache: c, PathID: 21,
	}
	assertOpMatchesUncached(t, "B_gradient_fill", fillOp, rFull)
	// Return to A: still matches uncached precisely.
	assertOpMatchesUncached(t, "A_after_B", base2, rShift.Add(image.Pt(30, 30)))

	// Dynamic fallbacks: ForceUncached, ClipPolys, FillEvenOdd, Dash, StrokeInUserSpace, fractional DX, non-dyadic 140/120 scale.
	fallbacks := []struct {
		name string
		mod  func(*Operation)
	}{
		{"force_uncached", func(op *Operation) { op.ForceUncached = true }},
		{"clip_polys", func(op *Operation) { op.ClipPolys = poly }},
		{"fill_evenodd", func(op *Operation) { op.Stroke = nil; op.FillRule = FillEvenOdd }},
		{"dash", func(op *Operation) { op.Stroke = &StrokeStyle{Width: 2, Dash: []float64{4, 2}} }},
		{"stroke_user", func(op *Operation) { op.StrokeInUserSpace = true }},
		{"frac_dx", func(op *Operation) { op.Transform.DX = 10.25 }},
		{"scale_140_120", func(op *Operation) { op.Transform = Transform{Scale: 140.0 / 120.0, DX: 10, DY: 20} }},
	}
	for _, tc := range fallbacks {
		op := base2
		tc.mod(&op)
		before := c.Stats()
		assertOpMatchesUncached(t, tc.name, op, rFull)
		after := c.Stats()
		if after.BoundsFallbacks <= before.BoundsFallbacks || after.KeyFallbacks <= before.KeyFallbacks {
			t.Fatalf("%s expected both bounds and key fallbacks to increment: before=%+v after=%+v", tc.name, before, after)
		}
	}

	// Span 65535 / 65536 / 65537 real paths through TileRegion (65536 is TileRegion limit).
	visFallback := image.Rect(10, 0, 510, 60)
	for i, span := range []int{65535, 65536, 65537} {
		var ps Path
		ps.MoveTo(0, 10)
		ps.LineTo(float32(span)/2, 30)
		ps.LineTo(float32(span), 10)
		ps.LineTo(float32(span), 40)
		ps.Close()
		opSpan := Operation{
			Path: &ps, Transform: Transform{Scale: 1, DX: 10, DY: 5},
			FillRule: FillNonZero, Paint: solid, Tolerance: 0.25, DerivedCache: c, PathID: uint64(30 + i),
		}
		lo, hi, ok := opSpan.Bounds()
		if !ok {
			t.Fatalf("span=%d invalid bounds", span)
		}
		anchor, okTile := TileRegion(lo, hi)
		if span <= 65536 && !okTile {
			t.Fatalf("span=%d expected TileRegion ok=true", span)
		}
		if span > 65536 && okTile {
			t.Fatalf("span=%d expected TileRegion ok=false (> 65536 fallback)", span)
		}
		if !okTile {
			anchor = visFallback
		}
		assertOpMatchesUncached(t, fmt.Sprintf("tile_span_%d_cold", span), opSpan, anchor)

		// Integer translation: Key is decoupled from region vis, so both TileRegion and fixed-vis hit Key with 0 misses.
		opPan := opSpan
		opPan.Transform = Transform{Scale: 1, DX: 25, DY: 15}
		beforeBounds := c.Stats()
		lo2, hi2, ok2 := opPan.Bounds()
		if !ok2 {
			t.Fatalf("span=%d translated Bounds failed", span)
		}
		afterBounds := c.Stats()
		if afterBounds.BoundsHits != beforeBounds.BoundsHits+1 || afterBounds.BoundsMisses != beforeBounds.BoundsMisses {
			t.Fatalf("span=%d first translated Bounds mismatch: before=%+v after=%+v", span, beforeBounds, afterBounds)
		}
		anchor2, okTile2 := TileRegion(lo2, hi2)
		if !okTile2 {
			anchor2 = visFallback
		}
		beforeKey := c.Stats()
		gotKey := opPan.Key(anchor2)
		afterKey := c.Stats()
		if afterKey.KeyHits != beforeKey.KeyHits+1 || afterKey.KeyMisses != beforeKey.KeyMisses ||
			afterKey.CommandScans != beforeKey.CommandScans {
			t.Fatalf("span=%d translated Key should hit once with zero misses/scans: before=%+v after=%+v", span, beforeKey, afterKey)
		}
		uncached := opPan
		uncached.DerivedCache = nil
		if uLo, uHi, uOK := uncached.Bounds(); !uOK || uLo != lo2 || uHi != hi2 {
			t.Fatalf("span=%d Bounds=(%v,%v,%v) != uncached (%v,%v,%v)", span, lo2, hi2, ok2, uLo, uHi, uOK)
		}
		if gotKey != uncached.Key(anchor2) {
			t.Fatalf("span=%d Key mismatch: got=%#x want=%#x", span, gotKey, uncached.Key(anchor2))
		}
		if gotCov, wantCov := opPan.CoverageKey(anchor2), uncached.CoverageKey(anchor2); gotCov != wantCov {
			t.Fatalf("span=%d CoverageKey mismatch: got=%#x want=%#x", span, gotCov, wantCov)
		}
	}

	// Arc disqualifies geometry permanently for that (id, scale), avoiding invalid fast paths.
	var arcPath Path
	arcPath.MoveTo(0, 0)
	arcPath.LineTo(20, 0)
	arcPath.Arc(40, 20, 15, 0, math.Pi/2)
	arcPath.LineTo(60, 40)
	opArc := Operation{
		Path: &arcPath, Transform: Transform{Scale: 1, DX: 10, DY: 10},
		FillRule: FillNonZero, Paint: solid, Tolerance: 0.25, DerivedCache: c, PathID: 22,
	}
	assertOpMatchesUncached(t, "arc_cold", opArc, rFull)
	assertOpMatchesUncached(t, "arc_repeat", opArc, rFull)
}

func TestDerivedCacheAliasingGuards(t *testing.T) {
	c := NewPathDerivedCache()
	c.SetMinVerbs(4)
	backing := []float32{0, 0, 10, 0, 20, 20, 30, 10, 40, 30}
	pShared := Path{verbs: []verb{vMove, vLine, vLine, vLine, vLine}, args: backing}

	// PathID == 0 must NEVER read/write DerivedCache even when slices are shared and mutated.
	op0 := Operation{
		Path: &pShared, Transform: Transform{Scale: 1, DX: 5, DY: 5},
		Paint: Paint{Color: scene.Color{R: 1, G: 1, B: 1, A: 1}}, Tolerance: 0.25, DerivedCache: c, PathID: 0,
	}
	assertOpMatchesUncached(t, "unsealed_before_mutate", op0, image.Rect(0, 0, 100, 100))
	backing[6] = 250
	backing[7] = -120
	assertOpMatchesUncached(t, "unsealed_after_mutate", op0, image.Rect(0, 0, 100, 100))

	// Shared spare-capacity append aliasing guard (pCopy appends into shared backing capacity).
	verbsCap := make([]verb, 4, 16)
	copy(verbsCap, []verb{vMove, vLine, vLine, vLine})
	argsCap := make([]float32, 8, 32)
	copy(argsCap, []float32{0, 0, 10, 0, 20, 10, 30, 20})
	pOrig := Path{verbs: verbsCap, args: argsCap}
	pAlias := pOrig
	opOrig := Operation{Path: &pOrig, Transform: Transform{Scale: 1}, Paint: op0.Paint, Tolerance: 0.25, DerivedCache: c, PathID: 0}
	assertOpMatchesUncached(t, "spare_cap_before_append", opOrig, image.Rect(0, 0, 200, 200))
	pAlias.LineTo(900, 900)
	opOrig.Path = &pAlias
	assertOpMatchesUncached(t, "spare_cap_after_append", opOrig, image.Rect(0, 0, 200, 200))
	if st := c.Stats(); st.ActiveSlots != 0 || st.BoundsHits != 0 || st.KeyHits != 0 {
		t.Fatalf("PathID=0 should never populate DerivedCache: %+v", st)
	}
}

func TestDerivedCachePCGMatrixEquivalence(t *testing.T) {
	c := NewPathDerivedCache()
	c.SetMinVerbs(8)

	rng := rand.New(rand.NewPCG(16, 156))
	nextF := func(lo, hi float32) float32 {
		return lo + rng.Float32()*(hi-lo)
	}

	paths := make([]Path, 16)
	for i := range paths {
		p := NewPathCap(24, 96)
		p.MoveTo(nextF(-200, 200), nextF(-200, 200))
		for j := 0; j < 20; j++ {
			switch rng.Uint32() % 4 {
			case 0:
				p.LineTo(nextF(-400, 800), nextF(-400, 800))
			case 1:
				p.QuadTo(nextF(-400, 800), nextF(-400, 800), nextF(-400, 800), nextF(-400, 800))
			case 2:
				p.CubicTo(nextF(-400, 800), nextF(-400, 800), nextF(-400, 800), nextF(-400, 800), nextF(-400, 800), nextF(-400, 800))
			case 3:
				if i%4 == 3 {
					p.Arc(nextF(-100, 100), nextF(-100, 100), nextF(1, 50), nextF(0, 3), nextF(3, 6))
				} else {
					p.LineTo(nextF(-400, 800), nextF(-400, 800))
				}
			}
		}
		if i%2 == 0 {
			p.Close()
		}
		paths[i] = p
	}

	scales := []float64{0.5, 1, 1.25, 1.3, 140.0 / 120.0, 1.5, 1.75, 2, 2.25, 2.5, 2.625, 2.75, 3, 3.5, 4}
	grad := &Gradient{X0: 0, Y0: 0, X1: 120, Y1: 240, Stops: []Stop{{Offset: 0, Color: scene.Color{R: 0.9, G: 0.2, B: 0.1, A: 1}}, {Offset: 1, Color: scene.Color{R: 0.1, G: 0.2, B: 0.9, A: 0}}}}
	poly := [][]Pt{{{X: -100, Y: -100}, {X: 400, Y: -100}, {X: 400, Y: 400}, {X: -100, Y: 400}}}
	for step := range 4000 {
		pid := step % len(paths)
		sc := scales[rng.IntN(len(scales))]
		dx := float64(rng.IntN(400) - 200)
		dy := float64(rng.IntN(400) - 200)
		if rng.IntN(5) == 0 {
			dx += 0.25
		}
		op := Operation{
			Path:         &paths[pid],
			Transform:    Transform{Scale: sc, DX: dx, DY: dy},
			Tolerance:    0.25,
			DerivedCache: c,
			PathID:       uint64(pid + 1),
		}
		if rng.IntN(16) == 0 {
			op.ClipPolys = poly
		}
		switch rng.IntN(6) {
		case 0:
			op.FillRule = FillNonZero
			op.Paint = Paint{Color: scene.Color{R: 0.2, G: 0.3, B: 0.4, A: 1}}
		case 1:
			op.FillRule = FillEvenOdd
			op.Paint = Paint{Color: scene.Color{R: 0.5, G: 0.4, B: 0.2, A: 1}}
		case 2:
			op.FillRule = FillNonZero
			op.Paint = Paint{Gradient: grad}
		case 3:
			op.Stroke = &StrokeStyle{Width: 2, Cap: CapRound, Join: JoinRound}
			op.Paint = Paint{Color: scene.Color{R: 0.8, G: 0.2, B: 0.3, A: 1}}
		case 4:
			op.Stroke = &StrokeStyle{Width: 1.5, Dash: []float64{4, 3}}
			op.Paint = Paint{Color: scene.Color{R: 0.1, G: 0.8, B: 0.5, A: 1}}
		case 5:
			op.Stroke = &StrokeStyle{Width: 2, Cap: CapRound, Join: JoinRound}
			op.StrokeInUserSpace = true
			op.Paint = Paint{Color: scene.Color{R: 0.6, G: 0.6, B: 0.2, A: 1}}
		}
		lo, hi, ok := op.Bounds()
		if !ok {
			continue
		}
		clip := scene.Rect{X: float32(dx) - 80, Y: float32(dy) - 80, W: 512, H: 512}
		vis := BoxRegion(lo, hi, clip)
		anchor, okTile := TileRegion(lo, hi)
		if !okTile {
			anchor = vis
		}
		if vis.Empty() {
			anchor = image.Rect(int(math.Floor(dx)), int(math.Floor(dy)), int(math.Floor(dx))+256, int(math.Floor(dy))+256)
		}
		assertOpMatchesUncached(t, fmt.Sprintf("pcg_step_%d", step), op, anchor)
	}
}

func TestDerivedCacheThresholdAndCapacityEviction(t *testing.T) {
	if DefaultDerivedMinVerbs() != 48 {
		t.Fatalf("DefaultDerivedMinVerbs() = %d, want 48", DefaultDerivedMinVerbs())
	}
	c := NewPathDerivedCache()
	thresh := c.threshold()
	solid := Paint{Color: scene.Color{R: 0.1, G: 0.2, B: 0.3, A: 1}}
	r := image.Rect(0, 0, 200, 200)

	// Threshold boundaries: T-1 (no cache), T (caches), T+1 (caches).
	for _, delta := range []int{-1, 0, 1} {
		n := thresh + delta
		p := buildPolylinePath(n, 0, 0, 1, 10)
		c.Reset()
		op := Operation{
			Path: &p, Transform: Transform{Scale: 1, DX: 10, DY: 10},
			Paint: solid, Tolerance: 0.25, DerivedCache: c, PathID: uint64(100 + delta),
		}
		assertOpMatchesUncached(t, fmt.Sprintf("thresh_%d", n), op, r)
		assertOpMatchesUncached(t, fmt.Sprintf("thresh_%d_second", n), op, r)
		st := c.Stats()
		if delta < 0 {
			if st.ActiveSlots != 0 || st.BoundsHits != 0 || st.KeyHits != 0 {
				t.Fatalf("N=%d (<%d) should stay uncached: %+v", n, thresh, st)
			}
		} else {
			if st.ActiveSlots != 1 || st.BoundsHits != 1 || st.KeyHits != 3 {
				t.Fatalf("N=%d (>=%d) should cache & hit on second draw: %+v", n, thresh, st)
			}
		}
	}

	// Set-associative LRU capacity boundaries in one 4-way set (IDs spaced by derivedCacheSets).
	c.Reset()
	c.SetMinVerbs(4)
	p := buildPolylinePath(8, 0, 0, 1, 5)
	setStep := uint64(derivedCacheSets)
	for i := 1; i <= derivedCacheWays; i++ {
		id := uint64(i) * setStep
		op := Operation{Path: &p, Transform: Transform{Scale: 1}, Paint: solid, Tolerance: 0.25, DerivedCache: c, PathID: id}
		assertOpMatchesUncached(t, fmt.Sprintf("way_%d", i), op, r)
	}
	if st := c.Stats(); st.Evictions != 0 || st.ActiveSlots != derivedCacheWays {
		t.Fatalf("filling %d ways should not evict: %+v", derivedCacheWays, st)
	}
	// Touch ID #1 (first inserted) so #2 becomes least recently used.
	opTouch1 := Operation{Path: &p, Transform: Transform{Scale: 1}, Paint: solid, Tolerance: 0.25, DerivedCache: c, PathID: setStep}
	assertOpMatchesUncached(t, "touch_way1", opTouch1, r)

	// Insert 5th colliding ID -> evicts #2, keeps #1 hot!
	opWay5 := Operation{Path: &p, Transform: Transform{Scale: 1}, Paint: solid, Tolerance: 0.25, DerivedCache: c, PathID: 5 * setStep}
	assertOpMatchesUncached(t, "insert_way5", opWay5, r)
	if st := c.Stats(); st.Evictions != 1 || st.ActiveSlots != derivedCacheWays {
		t.Fatalf("5th colliding entry should evict 1 victim: %+v", st)
	}
	hitsBefore := c.Stats().BoundsHits
	assertOpMatchesUncached(t, "way1_survives_lru", opTouch1, r)
	if c.Stats().BoundsHits <= hitsBefore {
		t.Fatalf("recently touched ID #1 should remain in cache")
	}

	// Global capacity boundary: cap and cap+1 unique paths stay bounded at 256 active slots.
	c.Reset()
	c.SetMinVerbs(4)
	total := c.Capacity()
	for i := 1; i <= total+64; i++ {
		op := Operation{Path: &p, Transform: Transform{Scale: 1}, Paint: solid, Tolerance: 0.25, DerivedCache: c, PathID: uint64(i)}
		op.Bounds()
		op.Key(r)
	}
	if st := c.Stats(); st.ActiveSlots > total || st.Evictions == 0 {
		t.Fatalf("global capacity exceeded or no evictions: %+v", st)
	}

	// NoteFallback, SetDisabled, Reset preserve config.
	c.Reset()
	c.SetMinVerbs(4)
	c.NoteFallback(&p, true, true)
	if st := c.Stats(); st.BoundsFallbacks != 1 || st.KeyFallbacks != 1 || st.CommandScans != uint64(2*p.CommandCount()) {
		t.Fatalf("NoteFallback mismatch: %+v", st)
	}
	c.SetDisabled(true)
	if !c.Disabled() {
		t.Fatal("expected Disabled() true")
	}
	c.Reset()
	if !c.Disabled() {
		t.Fatal("Reset should keep Disabled flag")
	}
	opDis := Operation{Path: &p, Transform: Transform{Scale: 1}, Paint: solid, Tolerance: 0.25, DerivedCache: c, PathID: 999}
	opDis.Bounds()
	opDis.Key(r)
	c.NoteFallback(&p, true, true)
	if st := c.Stats(); st.ActiveSlots != 0 || st.BoundsHits != 0 || st.CommandScans != 0 {
		t.Fatalf("disabled cache should not record entries or stats: %+v", st)
	}
	c.SetDisabled(false)
}

func TestDerivedCacheConcurrentGoroutinesIndependentCaches(t *testing.T) {
	shared := buildPolylinePath(128, 0, 0, 2, 30)
	solid := Paint{Color: scene.Color{R: 0.3, G: 0.5, B: 0.9, A: 1}}
	r := image.Rect(0, 0, 300, 120)

	var wg sync.WaitGroup
	for g := range 8 {
		wg.Add(1)
		go func(gid int) {
			defer wg.Done()
			cache := NewPathDerivedCache()
			cache.SetMinVerbs(16)
			for step := range 50 {
				op := Operation{
					Path:         &shared,
					Transform:    Transform{Scale: float64(1 + (gid % 2)), DX: float64(step), DY: 10},
					Stroke:       &StrokeStyle{Width: 2, Cap: CapRound, Join: JoinRound},
					Paint:        solid,
					Tolerance:    0.25,
					DerivedCache: cache,
					PathID:       uint64(gid + 1),
				}
				lo, hi, ok := op.Bounds()
				if !ok || hi.X <= lo.X {
					t.Errorf("goroutine %d step %d invalid bounds", gid, step)
					return
				}
				_ = op.Key(r.Add(image.Pt(step, 10)))
			}
		}(g)
	}
	wg.Wait()
}

func TestOperationKeyFloorAnchorAndRegionDecoupling(t *testing.T) {
	solid := Paint{Color: scene.Color{R: 0.2, G: 0.6, B: 0.9, A: 1}}

	// 1. Empty 0-verb paths naturally stay outside PathDerivedCache (threshold >= 1),
	//    while point-less Close-only paths enter cold analysis and permanently disqualify.
	t.Run("empty", func(t *testing.T) {
		c := NewPathDerivedCache()
		c.SetMinVerbs(1)
		var empty Path
		r := image.Rect(-10, -20, 80, 90)
		op := Operation{
			Path: &empty, Transform: Transform{Scale: 2, DX: 11, DY: -7},
			FillRule: FillNonZero, Paint: solid, Tolerance: 0.25, DerivedCache: c, PathID: 1,
		}
		uncached := op
		uncached.DerivedCache = nil
		for pass := range 2 {
			if got, want := op.Key(r), uncached.Key(r); got != want {
				t.Fatalf("pass=%d Key=%#x != uncached=%#x", pass, got, want)
			}
			if got, want := op.CoverageKey(r), uncached.CoverageKey(r); got != want {
				t.Fatalf("pass=%d CoverageKey=%#x != uncached=%#x", pass, got, want)
			}
		}
		if st := c.Stats(); st.ActiveSlots != 0 || st.KeyMisses != 0 || st.KeyFallbacks != 0 {
			t.Fatalf("empty path touched derived cache unexpectedly: %+v", st)
		}
	})
	t.Run("close_only", func(t *testing.T) {
		c := NewPathDerivedCache()
		c.SetMinVerbs(1)
		var p Path
		p.Close()
		r := image.Rect(-10, -20, 80, 90)
		op := Operation{
			Path: &p, Transform: Transform{Scale: 2, DX: 11, DY: -7},
			FillRule: FillNonZero, Paint: solid, Tolerance: 0.25, DerivedCache: c, PathID: 1,
		}
		uncached := op
		uncached.DerivedCache = nil
		if got, want := op.Key(r), uncached.Key(r); got != want {
			t.Fatalf("pass 0 Key=%#x != uncached=%#x", got, want)
		}
		st0 := c.Stats()
		if st0.KeyMisses != 1 || st0.Disqualified != 1 || st0.KeyFallbacks != 0 {
			t.Fatalf("close_only pass 0 stats = %+v, want KeyMisses=1 Disqualified=1 KeyFallbacks=0", st0)
		}
		if got, want := op.Key(r), uncached.Key(r); got != want {
			t.Fatalf("pass 1 Key=%#x != uncached=%#x", got, want)
		}
		st1 := c.Stats()
		if st1.KeyFallbacks != 1 || st1.KeyMisses != 1 {
			t.Fatalf("close_only pass 1 stats = %+v, want KeyFallbacks=1 KeyMisses=1", st1)
		}
		if got, want := op.CoverageKey(r), uncached.CoverageKey(r); got != want {
			t.Fatalf("CoverageKey=%#x != uncached=%#x", got, want)
		}
		if st2 := c.Stats(); st2.KeyFallbacks != 2 {
			t.Fatalf("close_only CoverageKey stats = %+v, want KeyFallbacks=2", st2)
		}
	})

	// 2. Arbitrary r.Min / r.Size variations hit cached H1 with 0 misses and 0 command scans,
	//    while distinguishing distinct clip rectangles bit-for-bit identically to uncached.
	t.Run("arbitrary_region_hits_and_negative_coords", func(t *testing.T) {
		for _, boundsFirst := range []bool{false, true} {
			c := NewPathDerivedCache()
			p := buildPolylinePath(60, -120.25, -45.75, 4.5, 18)
			grad := &Gradient{
				X0: -100, Y0: -60, X1: 200, Y1: 40,
				Stops: []Stop{
					{Offset: 0, Color: scene.Color{R: 1, G: 0, B: 0, A: 1}},
					{Offset: 1, Color: scene.Color{R: 0, G: 0, B: 1, A: 1}},
				},
			}
			op := Operation{
				Path:         &p,
				Transform:    Transform{Scale: 2, DX: -15, DY: 23},
				FillRule:     FillNonZero,
				Paint:        Paint{Gradient: grad},
				Tolerance:    0.25,
				DerivedCache: c,
				PathID:       77,
			}
			if boundsFirst {
				op.Bounds()
			}
			r0 := image.Rect(-300, -200, 400, 200)
			assertOpMatchesUncached(t, "cold_neg", op, r0)
			stAfterCold := c.Stats()
			if stAfterCold.KeyMisses != 1 {
				t.Fatalf("cold misses = %d, want 1", stAfterCold.KeyMisses)
			}

			regions := []image.Rectangle{
				image.Rect(-299, -200, 400, 200),
				image.Rect(-300, -199, 120, 90),
				image.Rect(-40, -20, 80, 60),
				image.Rect(-1000, -1000, 2000, 2000),
				image.Rect(50000, 50000, 50100, 50100),
			}
			keys := map[uint64]image.Rectangle{}
			for i, r := range regions {
				before := c.Stats()
				k := op.Key(r)
				after := c.Stats()
				if after.KeyHits != before.KeyHits+1 ||
					after.KeyMisses != before.KeyMisses ||
					after.KeyFallbacks != before.KeyFallbacks ||
					after.CommandScans != before.CommandScans {
					t.Fatalf("boundsFirst=%v region[%d]=%v expected pure hit: before=%+v after=%+v",
						boundsFirst, i, r, before, after)
				}
				unc := op
				unc.DerivedCache = nil
				if want := unc.Key(r); k != want {
					t.Fatalf("boundsFirst=%v region[%d]=%v Key=%#x != uncached=%#x", boundsFirst, i, r, k, want)
				}
				if prev, dup := keys[k]; dup {
					t.Fatalf("distinct regions %v and %v produced identical Key %#x", prev, r, k)
				}
				keys[k] = r
			}
		}
	})

	// 3. Large coordinate boundary on |p0_local * scale| <= derivedCacheMaxCoord.
	t.Run("p0_max_coord_boundary", func(t *testing.T) {
		for _, tc := range []struct {
			name        string
			p0LocalX    float32
			scale       float64
			wantAllowed bool
		}{
			{name: "exact_max", p0LocalX: float32(derivedCacheMaxCoord / 2), scale: 2, wantAllowed: true},
			{name: "neg_exact_max", p0LocalX: -float32(derivedCacheMaxCoord / 2), scale: 2, wantAllowed: true},
			{name: "over_max", p0LocalX: float32(derivedCacheMaxCoord/2) + 1, scale: 2, wantAllowed: false},
		} {
			t.Run(tc.name, func(t *testing.T) {
				c := NewPathDerivedCache()
				c.SetMinVerbs(2)
				step := float32(-20)
				if tc.p0LocalX < 0 {
					step = 20
				}
				p := NewPathCap(4, 8)
				p.MoveTo(tc.p0LocalX, 10)
				p.LineTo(tc.p0LocalX+step, 10)
				p.LineTo(tc.p0LocalX+step, 30)
				p.Close()
				op := Operation{
					Path:         &p,
					Transform:    Transform{Scale: tc.scale, DX: 5, DY: -3},
					FillRule:     FillNonZero,
					Paint:        solid,
					Tolerance:    0.25,
					DerivedCache: c,
					PathID:       9,
				}
				r := image.Rect(int(float64(tc.p0LocalX)*tc.scale), 0, int(float64(tc.p0LocalX)*tc.scale)+64, 64)
				assertOpMatchesUncached(t, "cold", op, r)
				before := c.Stats()
				op.Key(r.Add(image.Pt(7, -11)))
				after := c.Stats()
				if tc.wantAllowed {
					if after.KeyHits != before.KeyHits+1 || after.KeyFallbacks != before.KeyFallbacks {
						t.Fatalf("%s expected cache hit: before=%+v after=%+v", tc.name, before, after)
					}
				} else {
					if after.KeyFallbacks != before.KeyFallbacks+1 || after.KeyHits != before.KeyHits {
						t.Fatalf("%s expected disqualified fallback: before=%+v after=%+v", tc.name, before, after)
					}
				}
				assertOpMatchesUncached(t, "warm_or_fb", op, r.Add(image.Pt(7, -11)))
			})
		}
	})

	// 4. Whole-pixel translation yields identical Key across both the same Path
	//    and a separately built Path whose local geometry is integer-shifted.
	t.Run("cross_path_whole_pixel_translation", func(t *testing.T) {
		c := NewPathDerivedCache()
		var pA, pB Path
		dx, dy := 43, -19
		for i := range 60 {
			// Dyadic coordinates keep float32 local deltas bit-identical across integer vertex shifts.
			x := float32(16.25) + float32(i)*2.5
			y := float32(-4.75) + float32((i%5)-2)*3.25
			if i == 0 {
				pA.MoveTo(x, y)
				pB.MoveTo(x+float32(dx), y+float32(dy))
			} else {
				pA.LineTo(x, y)
				pB.LineTo(x+float32(dx), y+float32(dy))
			}
		}
		pA.Close()
		pB.Close()

		gradA := &Gradient{
			X0: 10, Y0: 20, X1: 110, Y1: 80,
			Stops: []Stop{
				{Offset: 0, Color: scene.Color{R: 0.1, G: 0.2, B: 0.3, A: 1}},
				{Offset: 1, Color: scene.Color{R: 0.9, G: 0.8, B: 0.7, A: 1}},
			},
		}
		gradB := &Gradient{
			X0: gradA.X0 + float64(dx), Y0: gradA.Y0 + float64(dy),
			X1: gradA.X1 + float64(dx), Y1: gradA.Y1 + float64(dy),
			Stops: gradA.Stops,
		}
		rA := image.Rect(-5, -15, 220, 120)
		rB := rA.Add(image.Pt(dx, dy))

		opA := Operation{
			Path: &pA, Transform: Transform{Scale: 1, DX: 3, DY: -4},
			FillRule: FillNonZero, Paint: Paint{Gradient: gradA},
			Tolerance: 0.25, DerivedCache: c, PathID: 101,
		}
		opPanA := opA
		opPanA.Transform = Transform{Scale: 1, DX: 3 + float64(dx), DY: -4 + float64(dy)}
		opPanA.Paint = Paint{Gradient: gradB}

		opB := Operation{
			Path: &pB, Transform: Transform{Scale: 1, DX: 3, DY: -4},
			FillRule: FillNonZero, Paint: Paint{Gradient: gradB},
			Tolerance: 0.25, DerivedCache: c, PathID: 202,
		}

		// Warm A, hit A on translation, cold/warm B: all three must agree bit-for-bit.
		kA := opA.Key(rA)
		kPanA := opPanA.Key(rB)
		kB := opB.Key(rB)
		kB2 := opB.Key(rB)
		if kA != kPanA || kA != kB || kA != kB2 {
			t.Fatalf("whole-pixel translation keys diverged: kA=%#x kPanA=%#x kB=%#x kB2=%#x", kA, kPanA, kB, kB2)
		}
		if cA, cPanA, cB := opA.CoverageKey(rA), opPanA.CoverageKey(rB), opB.CoverageKey(rB); cA != cPanA || cA != cB {
			t.Fatalf("whole-pixel translation coverage keys diverged: cA=%#x cPanA=%#x cB=%#x", cA, cPanA, cB)
		}
	})

	// 5. Ultra-far first vertex (or reverse giant viewport) must fall back to (ox, oy)
	//    anchor without cache pollution or clamping collision between distinct local subpaths.
	t.Run("far_anchor_fallback_and_no_clamp_collision", func(t *testing.T) {
		const far = float32(1 << 41)
		buildSub := func(x0 float32) Path {
			var p Path
			p.MoveTo(far, far)
			p.MoveTo(x0, 0)
			for i := 1; i < 60; i++ {
				p.LineTo(x0+float32(i)*0.25, float32(i%7))
			}
			p.Close()
			return p
		}
		p1 := buildSub(0)
		p2 := buildSub(5)
		c := NewPathDerivedCache()
		r := image.Rect(0, 0, 32, 32)
		op1 := Operation{Path: &p1, Transform: Transform{Scale: 1}, FillRule: FillNonZero, Paint: solid, Tolerance: 0.25, DerivedCache: c, PathID: 301}
		op2 := Operation{Path: &p2, Transform: Transform{Scale: 1}, FillRule: FillNonZero, Paint: solid, Tolerance: 0.25, DerivedCache: c, PathID: 302}
		unc1, unc2 := op1, op2
		unc1.DerivedCache, unc2.DerivedCache = nil, nil

		// Cold key calls BEFORE Bounds() must enter keyColdAndCache's !keyAnchorNearOrigin branch,
		// skip slot allocation/disqualification, and match uncached bit-for-bit.
		if got, want := op1.Key(r), unc1.Key(r); got != want {
			t.Fatalf("cold far_p1 Key=%#x != uncached=%#x", got, want)
		}
		if got, want := op1.CoverageKey(r), unc1.CoverageKey(r); got != want {
			t.Fatalf("cold far_p1 CoverageKey=%#x != uncached=%#x", got, want)
		}
		if got, want := op2.Key(r), unc2.Key(r); got != want {
			t.Fatalf("cold far_p2 Key=%#x != uncached=%#x", got, want)
		}
		if got, want := op2.CoverageKey(r), unc2.CoverageKey(r); got != want {
			t.Fatalf("cold far_p2 CoverageKey=%#x != uncached=%#x", got, want)
		}
		stCold := c.Stats()
		if stCold.ActiveSlots != 0 || stCold.Disqualified != 0 || stCold.KeyMisses != 0 || stCold.KeyFallbacks != 4 {
			t.Fatalf("cold far p0 stats=%+v, want ActiveSlots=0 Disqualified=0 KeyMisses=0 KeyFallbacks=4", stCold)
		}

		assertOpMatchesUncached(t, "far_p1", op1, r)
		assertOpMatchesUncached(t, "far_p2", op2, r)
		st := c.Stats()
		if st.KeyMisses != 0 || st.KeyFallbacks < 4 {
			t.Fatalf("far p0 should fall back to (ox,oy) without KeyMisses: %+v", st)
		}
		if op1.Key(r) == op2.Key(r) || op1.CoverageKey(r) == op2.CoverageKey(r) {
			t.Fatalf("far p0 collapsed distinct visible subpaths [0..] vs [5..]")
		}
		// Whole-pixel translation preserves equality under (ox, oy) fallback.
		dx, dy := 17, -9
		op1Pan := op1
		op1Pan.Transform = Transform{Scale: 1, DX: float64(dx), DY: float64(dy)}
		if op1.Key(r) != op1Pan.Key(r.Add(image.Pt(dx, dy))) {
			t.Fatalf("whole-pixel translation changed key under far-anchor fallback")
		}

		// Reverse case: small derivedQualOK path + ultra-far viewport skips cache without corrupting slot.
		const farInt64 = int64(1) << 41
		if int64(int(farInt64)) == farInt64 {
			pNorm := buildPolylinePath(60, 0, 0, 1.5, 10)
			cRevCold := NewPathDerivedCache()
			opNormCold := Operation{Path: &pNorm, Transform: Transform{Scale: 1}, FillRule: FillNonZero, Paint: solid, Tolerance: 0.25, DerivedCache: cRevCold, PathID: 400}
			uncNormCold := opNormCold
			uncNormCold.DerivedCache = nil
			farR := image.Rect(int(farInt64), int(farInt64), int(farInt64)+64, int(farInt64)+64)
			if got, want := opNormCold.Key(farR), uncNormCold.Key(farR); got != want {
				t.Fatalf("cold reverse far Key=%#x != uncached=%#x", got, want)
			}
			if stRevCold := cRevCold.Stats(); stRevCold.ActiveSlots != 0 || stRevCold.Disqualified != 0 || stRevCold.KeyMisses != 0 || stRevCold.KeyFallbacks == 0 {
				t.Fatalf("cold reverse far viewport stats=%+v, want ActiveSlots=0 Disqualified=0 KeyMisses=0 KeyFallbacks>0", stRevCold)
			}

			cRev := NewPathDerivedCache()
			opNorm := Operation{Path: &pNorm, Transform: Transform{Scale: 1}, FillRule: FillNonZero, Paint: solid, Tolerance: 0.25, DerivedCache: cRev, PathID: 401}
			normR := image.Rect(0, 0, 128, 64)
			_ = opNorm.Key(normR)
			fbBefore := cRev.Stats()
			assertOpMatchesUncached(t, "reverse_far_rect", opNorm, farR)
			fbAfter := cRev.Stats()
			if fbAfter.KeyFallbacks <= fbBefore.KeyFallbacks || fbAfter.KeyMisses != fbBefore.KeyMisses {
				t.Fatalf("reverse far viewport should fall back without miss: before=%+v after=%+v", fbBefore, fbAfter)
			}
			// Slot must still hit cleanly on normal viewport afterward (Key + CoverageKey = +2 hits).
			hitBefore := cRev.Stats()
			assertOpMatchesUncached(t, "reverse_after_normal", opNorm, normR.Add(image.Pt(8, 4)))
			hitAfter := cRev.Stats()
			if hitAfter.KeyHits != hitBefore.KeyHits+2 || hitAfter.KeyFallbacks != hitBefore.KeyFallbacks {
				t.Fatalf("normal viewport after far fallback should still hit slot: before=%+v after=%+v", hitBefore, hitAfter)
			}
		}
	})

	// 6. Region width/height differences >= 2^32 must not collide via uint32 truncation.
	t.Run("large_region_width_no_32bit_truncation", func(t *testing.T) {
		const wideW = int64(1)<<32 + 1
		if int64(int(wideW)) != wideW {
			t.Skip("64-bit int required for >32-bit region width")
		}
		p := buildPolylinePath(10, 0, 0, 2, 5)
		op := Operation{Path: &p, Transform: Transform{Scale: 1}, FillRule: FillNonZero, Paint: solid, Tolerance: 0.25}
		r1 := image.Rect(0, 0, 1, 1)
		r2 := image.Rect(0, 0, int(wideW), 1)
		if op.Key(r1) == op.Key(r2) {
			t.Fatalf("Key collided between Dx=1 and Dx=(1<<32)+1")
		}
		if op.CoverageKey(r1) == op.CoverageKey(r2) {
			t.Fatalf("CoverageKey collided between Dx=1 and Dx=(1<<32)+1")
		}
	})
}

func TestDerivedCacheFractionalDyadicScalesHitRateAndBitExact(t *testing.T) {
	commonScales := []float64{1, 1.25, 1.5, 1.75, 2, 2.25, 2.5, 2.625, 2.75, 3, 3.5}
	for _, id := range []uint64{1, 7, 42} {
		seen := make(map[int]float64, len(commonScales))
		for _, sc := range commonScales {
			idx := derivedSetIndex(id, math.Float64bits(sc))
			if prev, dup := seen[idx]; dup {
				t.Fatalf("id=%d derivedSetIndex collision at set %d between scales %g and %g", id, idx, prev, sc)
			}
			seen[idx] = sc
		}
	}

	c := NewPathDerivedCache()
	p := buildPolylinePath(60, 0.25, -0.5, 1.5, 12.25)
	solid := Paint{Color: scene.Color{R: 0.2, G: 0.6, B: 0.85, A: 1}}
	stroke := &StrokeStyle{Width: 2, Cap: CapRound, Join: JoinRound}
	fracScales := []float64{1.25, 1.5, 1.75, 2.25, 2.5, 2.625, 2.75, 3, 3.5}

	const rounds = 200
	for round := range rounds {
		for _, sc := range fracScales {
			dx := float64(round - 50)
			dy := float64((round % 17) - 8)
			op := Operation{
				Path:         &p,
				Transform:    Transform{Scale: sc, DX: dx, DY: dy},
				Stroke:       stroke,
				Paint:        solid,
				Tolerance:    0.25,
				DerivedCache: c,
				PathID:       7,
			}
			r := image.Rect(int(dx), int(dy), int(dx)+400, int(dy)+200)
			assertOpMatchesUncached(t, fmt.Sprintf("scale_%g_round_%d", sc, round), op, r)
		}
	}
	st := c.Stats()
	if st.ActiveSlots != len(fracScales) || st.Evictions != 0 || st.Disqualified != 0 {
		t.Fatalf("coexisting %d dyadic scales stats = %+v, want ActiveSlots=%d Evictions=0 Disqualified=0",
			len(fracScales), st, len(fracScales))
	}
	boundsRate := float64(st.BoundsHits) / float64(st.BoundsHits+st.BoundsMisses)
	keyRate := float64(st.KeyHits) / float64(st.KeyHits+st.KeyMisses)
	if boundsRate <= 0.99 || keyRate <= 0.99 {
		t.Fatalf("hit rates below 99%%: bounds=%.4f key=%.4f stats=%+v", boundsRate, keyRate, st)
	}
}

func TestDerivedCacheScaleRejectionAndSlowPathCounterexamples(t *testing.T) {
	solid := Paint{Color: scene.Color{R: 0.7, G: 0.3, B: 0.2, A: 1}}
	rejected := []struct {
		name  string
		scale float64
		fx    float32
		tx    float64
	}{
		{name: "nan", scale: math.NaN(), fx: 1, tx: 0},
		{name: "pos_inf", scale: math.Inf(1), fx: 1, tx: 0},
		{name: "neg_inf", scale: math.Inf(-1), fx: 1, tx: 0},
		{name: "zero", scale: 0, fx: 1, tx: 0},
		{name: "neg_zero", scale: math.Copysign(0, -1), fx: 1, tx: 0},
		{name: "negative_dyadic", scale: -1.25, fx: 1, tx: 0},
		{name: "over_max_2p18", scale: float64(1<<18) + 1, fx: 1, tx: 0},
		{name: "non_dyadic_140_120", scale: 140.0 / 120.0, fx: 3, tx: 5},
		{name: "non_dyadic_1_3", scale: 1.3, fx: 3, tx: 5},
		{name: "sub_grid_2_minus_33", scale: math.Exp2(-33), fx: 4, tx: 0},
		{name: "mantissa_30bit_1_plus_2_minus_29", scale: 1 + math.Exp2(-29), fx: 1, tx: 0},
		// ARM64 FMADDD vs FMULD+FADDD counterexamples (> 29 significand bits).
		{name: "fma_1_plus_2_minus_32", scale: 1 + math.Exp2(-32), fx: float32(1 + math.Exp2(-23)), tx: -1},
		{name: "fma_2197360685520_2_minus_32", scale: 2197360685520 * math.Exp2(-32), fx: float32(8394955 * math.Exp2(-32)), tx: -1},
	}

	for i, tc := range rejected {
		t.Run(tc.name, func(t *testing.T) {
			if isSafeDerivedScale(tc.scale) {
				t.Fatalf("isSafeDerivedScale(%g) = true, want false", tc.scale)
			}
			c := NewPathDerivedCache()
			c.SetMinVerbs(4)
			p := NewPathCap(6, 12)
			p.MoveTo(tc.fx, 1)
			p.LineTo(tc.fx+2, 3)
			p.LineTo(tc.fx+4, 2)
			p.LineTo(tc.fx+6, 5)
			p.Close()
			op := Operation{
				Path:         &p,
				Transform:    Transform{Scale: tc.scale, DX: tc.tx, DY: 0},
				FillRule:     FillNonZero,
				Paint:        solid,
				Tolerance:    0.25,
				DerivedCache: c,
				PathID:       uint64(500 + i),
			}
			r := image.Rect(-16, -16, 64, 64)
			assertOpMatchesUncached(t, tc.name, op, r)
			st := c.Stats()
			// Bounds returns early on !Transform.Finite() before consulting DerivedCache.
			wantBoundsFB := uint64(1)
			if !finite(tc.scale) {
				wantBoundsFB = 0
			}
			if st.ActiveSlots != 0 || st.BoundsFallbacks != wantBoundsFB || st.KeyFallbacks != 2 {
				t.Fatalf("%s stats = %+v, want ActiveSlots=0 BoundsFallbacks=%d KeyFallbacks=2", tc.name, st, wantBoundsFB)
			}
		})
	}

	for i, tc := range []struct {
		name  string
		scale float64
		coord float32
	}{
		{name: "scale_exact_max_2p18_allowed", scale: float64(1 << 18), coord: float32(math.Exp2(-18))},
		{name: "scale_exact_min_2_minus_32_allowed", scale: math.Exp2(-32), coord: 1},
		{name: "scale_exact_29bit_1_plus_2_minus_28_allowed", scale: 1 + math.Exp2(-28), coord: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if !isSafeDerivedScale(tc.scale) {
				t.Fatalf("isSafeDerivedScale(%g) = false, want true", tc.scale)
			}
			c := NewPathDerivedCache()
			c.SetMinVerbs(4)
			p := NewPathCap(5, 10)
			p.MoveTo(0, 0)
			p.LineTo(tc.coord, 0)
			p.LineTo(tc.coord, tc.coord)
			p.LineTo(0, tc.coord)
			p.Close()
			op := Operation{
				Path:         &p,
				Transform:    Transform{Scale: tc.scale, DX: 10, DY: 20},
				FillRule:     FillNonZero,
				Paint:        solid,
				Tolerance:    0.25,
				DerivedCache: c,
				PathID:       uint64(600 + i),
			}
			r := image.Rect(0, 0, 64, 64)
			assertOpMatchesUncached(t, tc.name+"_cold", op, r)
			before := c.Stats()
			assertOpMatchesUncached(t, tc.name+"_hit", op, r)
			after := c.Stats()
			if after.BoundsHits != before.BoundsHits+1 || after.KeyHits != before.KeyHits+2 {
				t.Fatalf("%s failed to hit: before=%+v after=%+v", tc.name, before, after)
			}
		})
	}

	t.Run("scale_2_625_point_disqualification", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			x    float32
		}{
			{name: "subgrid_2_minus_31", x: float32(math.Exp2(-31))},
			{name: "overflow_2_17", x: float32(1 << 17)},
		} {
			t.Run(tc.name, func(t *testing.T) {
				c := NewPathDerivedCache()
				c.SetMinVerbs(4)
				p := NewPathCap(5, 10)
				p.MoveTo(0, 0)
				p.LineTo(tc.x, 1)
				p.LineTo(tc.x, 2)
				p.LineTo(0, 2)
				p.Close()
				op := Operation{
					Path:         &p,
					Transform:    Transform{Scale: 2.625, DX: 0, DY: 0},
					FillRule:     FillNonZero,
					Paint:        solid,
					Tolerance:    0.25,
					DerivedCache: c,
					PathID:       610,
				}
				r := image.Rect(0, 0, 64, 64)
				assertOpMatchesUncached(t, tc.name+"_cold", op, r)
				stCold := c.Stats()
				if stCold.Disqualified != 1 {
					t.Fatalf("%s expected Disqualified=1, got %+v", tc.name, stCold)
				}
				before := c.Stats()
				assertOpMatchesUncached(t, tc.name+"_repeat", op, r)
				after := c.Stats()
				if after.BoundsFallbacks != before.BoundsFallbacks+1 || after.KeyFallbacks != before.KeyFallbacks+2 {
					t.Fatalf("%s repeat expected fallbacks: before=%+v after=%+v", tc.name, before, after)
				}
			})
		}
	})
}

var benchDerivedSink uint64

// BenchmarkDerivedCacheCrossover measures cold/uncached vs warm-hit Bounds+Key
// cost across verb counts to calibrate derivedCacheDefaultMinVerbs.
func BenchmarkDerivedCacheCrossover(b *testing.B) {
	sizes := []int{4, 8, 16, 32, 48, 64, 96, 128, 256}
	stroke := &StrokeStyle{Width: 2, Cap: CapRound, Join: JoinRound}
	solid := Paint{Color: scene.Color{R: 0.2, G: 0.4, B: 0.8, A: 1}}

	for _, n := range sizes {
		p := buildPolylinePath(n, 0, 0, 2, 20)
		b.Run(fmt.Sprintf("Uncached/N=%d", n), func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				tx := float64(i & 255)
				r := image.Rect(int(tx), 0, int(tx)+512, 256)
				op := Operation{
					Path: &p, Transform: Transform{Scale: 2, DX: tx, DY: 0},
					Stroke: stroke, Paint: solid, Tolerance: 0.25,
				}
				lo, _, _ := op.Bounds()
				benchDerivedSink ^= op.Key(r) ^ uint64(lo.X)
			}
		})
		b.Run(fmt.Sprintf("CachedHit/N=%d", n), func(b *testing.B) {
			c := NewPathDerivedCache()
			c.SetMinVerbs(1)
			r := image.Rect(0, 0, 512, 256)
			warm := Operation{
				Path: &p, Transform: Transform{Scale: 2, DX: 0, DY: 0},
				Stroke: stroke, Paint: solid, Tolerance: 0.25, DerivedCache: c, PathID: 1,
			}
			warm.Bounds()
			warm.Key(r)
			b.ResetTimer()
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				tx := float64(i & 255)
				op := warm
				op.Transform.DX = tx
				lo, _, _ := op.Bounds()
				benchDerivedSink ^= op.Key(r.Add(image.Pt(int(tx), 0))) ^ uint64(lo.X)
			}
		})
		b.Run(fmt.Sprintf("ColdMiss/N=%d", n), func(b *testing.B) {
			c := NewPathDerivedCache()
			c.SetMinVerbs(1)
			b.ResetTimer()
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				tx := float64(i & 255)
				r := image.Rect(int(tx), 0, int(tx)+512, 256)
				op := Operation{
					Path: &p, Transform: Transform{Scale: 2, DX: tx, DY: 0},
					Stroke: stroke, Paint: solid, Tolerance: 0.25, DerivedCache: c, PathID: uint64(i + 1),
				}
				lo, _, _ := op.Bounds()
				benchDerivedSink ^= op.Key(r) ^ uint64(lo.X)
			}
		})
	}
}
