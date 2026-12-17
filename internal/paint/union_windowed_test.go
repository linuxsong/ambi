package paint

import (
	"bytes"
	"image"
	"math"
	"math/rand/v2"
	"slices"
	"testing"
)

func collectBandTestYs(band []unionActive, edges []unionHybridEdge, rowEvents []unionLeftEvent, includeLeft bool, fy, fy1 float64) []float64 {
	ys := []float64{fy, fy1}
	if includeLeft {
		for _, ev := range rowEvents {
			if ev.y > fy && ev.y < fy1 {
				ys = append(ys, ev.y)
			}
		}
	}
	for j := range band {
		act := &band[j]
		if act.hasInterior {
			e := &edges[act.idx]
			if e.y0 > fy && e.y0 < fy1 {
				ys = append(ys, e.y0)
			}
			if e.y1 > fy && e.y1 < fy1 {
				ys = append(ys, e.y1)
			}
		}
	}
	sortFloat64s(ys)
	m := 0
	for _, v := range ys {
		if m == 0 || v != ys[m-1] {
			ys[m] = v
			m++
		}
	}
	return ys[:m]
}

func makeUnionEdge(x0, y0, x1, y1 float64, dir int8) unionHybridEdge {
	if y0 > y1 {
		x0, x1 = x1, x0
		y0, y1 = y1, y0
		dir = -dir
	}
	dxdy := (x1 - x0) / (y1 - y0)
	badSlope := !finite(dxdy) || !finite(y1-y0)
	return unionHybridEdge{x0: x0, y0: y0, x1: x1, y1: y1, dxdy: dxdy, dir: dir, badSlope: badSlope}
}

func appendBandActive(band []unionActive, edges []unionHybridEdge, idx int32, fy, fy1 float64) []unionActive {
	e := &edges[idx]
	hi := e.y0 > fy || e.y1 < fy1
	xt := e.xAt(max(fy, e.y0))
	xb := e.xAt(min(fy1, e.y1))
	return append(band, unionActive{
		idx:         idx,
		hasInterior: hi,
		dir:         e.dir,
		xMin:        min(xt, xb),
		xMax:        max(xt, xb),
		xTop:        xt,
		xBot:        xb,
	})
}

func dualCompareWinBand(
	t *testing.T,
	band []unionActive, edges []unionHybridEdge, rowEvents []unionLeftEvent,
	includeLeft, checkClosed bool,
	ox, rMaxX float64, w int, fy, fy1 float64, windIn, initMinDirty, initMaxDirty int,
	requireHandled bool,
) (nextW int, closedOut bool, rowDiff []int64, mnD, mxD int, handled bool) {
	t.Helper()
	ysA := collectBandTestYs(band, edges, rowEvents, includeLeft, fy, fy1)
	ysB := slices.Clone(ysA)

	diffWin := make([]int64, w+2)
	diffRef := make([]int64, w+2)
	for i := range diffWin {
		sentinel := int64(31 + i*7)
		diffWin[i] = sentinel
		diffRef[i] = sentinel
	}

	var scWin, scRef scratch
	nwWin, clWin, mnWin, mxWin, okWin := scWin.rasterUnionBandWindowed(
		band, edges, rowEvents, ysA, includeLeft, checkClosed, diffWin,
		ox, rMaxX, w, fy, fy1, windIn, initMinDirty, initMaxDirty,
	)
	if requireHandled && !okWin {
		t.Fatalf("expected winBand handled=true, got false (edges=%d slabs=%d)", len(band), len(ysA)-1)
	}
	if !okWin {
		// On fallback, diffWin and dirty bounds must match pre-call values untouched.
		if mnWin != initMinDirty || mxWin != initMaxDirty {
			t.Fatalf("fallback dirty bounds mutated: got=(%d,%d) want=(%d,%d)", mnWin, mxWin, initMinDirty, initMaxDirty)
		}
		for i := range diffWin {
			if diffWin[i] != diffRef[i] {
				t.Fatalf("fallback dirty write at slot %d: got=%d want=%d", i, diffWin[i], diffRef[i])
			}
		}
		return 0, false, diffWin, mnWin, mxWin, false
	}

	nwRef, clRef, mnRef, mxRef := scRef.rasterUnionBandSubSlabsExact(
		band, edges, rowEvents, ysB, includeLeft, checkClosed, diffRef,
		ox, rMaxX, w, fy, fy1, windIn, initMinDirty, initMaxDirty,
	)
	if nwWin != nwRef || clWin != clRef || mnWin != mnRef || mxWin != mxRef {
		t.Fatalf("return mismatch (incL=%v chk=%v windIn=%d): win=(%d,%v,%d,%d) ref=(%d,%v,%d,%d)",
			includeLeft, checkClosed, windIn, nwWin, clWin, mnWin, mxWin, nwRef, clRef, mnRef, mxRef)
	}
	if !slices.Equal(diffWin, diffRef) {
		for i := range diffWin {
			if diffWin[i] != diffRef[i] {
				t.Fatalf("slot %d mismatch: win=%d ref=%d", i, diffWin[i], diffRef[i])
			}
		}
	}
	return nwWin, clWin, diffWin, mnWin, mxWin, true
}

func TestWinBandClosedPrefixEquivalent(t *testing.T) {
	fy, fy1 := 0.0, 1.0
	ox, w := 0.0, 64
	rMaxX := ox + float64(w)

	buildCommon := func(includeRightUnclosed bool) ([]unionHybridEdge, []unionActive, []unionLeftEvent) {
		var edges []unionHybridEdge
		var band []unionActive
		// 1. Long enclosing bars crossing full row + short staggered edges inside [2, 50].
		for i := range 12 {
			y0 := 0.05 * float64(i+1)
			y1 := min(1.0, y0+0.35)
			x := 4.0 + 3.0*float64(i)
			edges = append(edges, makeUnionEdge(x, y0, x+0.4, y1, 1))
			edges = append(edges, makeUnionEdge(x+1.2, y0, x+1.0, y1, -1))
		}
		// 2. Cancelling edges at identical Y breakpoints and row boundary breakpoints (0 and 1).
		for i := range 6 {
			x := 10.0 + float64(i)*0.5
			edges = append(edges, makeUnionEdge(x, 0.0, x+0.1, 0.5, 1))
			edges = append(edges, makeUnionEdge(x+0.2, 0.0, x+0.3, 0.5, -1))
		}
		// 3. Opposite coincident edges on [52, 53] (when windIn=0 they cross zero and trigger
		// coincident rollback, whereas with enclosing non-zero winding they are skipped by Case A).
		edges = append(edges, makeUnionEdge(52.25, 0.0, 52.75, 1.0, 1))
		edges = append(edges, makeUnionEdge(52.25, 0.0, 52.75, 1.0, -1))

		// 4. Right-clipped (>= rMaxX) edges: either balanced across full height or unclosed on [0.25, 0.75].
		if includeRightUnclosed {
			// Unclosed beyond rMaxX: closure preflight MUST NOT right-clip this edge!
			edges = append(edges, makeUnionEdge(70.0, 0.25, 72.0, 0.75, 1))
		} else {
			edges = append(edges, makeUnionEdge(70.0, 0.0, 72.0, 1.0, 1))
			edges = append(edges, makeUnionEdge(73.0, 0.0, 75.0, 1.0, -1))
		}

		for idx := range edges {
			band = appendBandActive(band, edges, int32(idx), fy, fy1)
		}
		evs := []unionLeftEvent{
			{y: 0.0, delta: 1},
		}
		return edges, band, evs
	}

	// Case 1: unclosed edge beyond rMaxX -> must return closedOut=false and zero writes.
	edgesUnc, bandUnc, evsUnc := buildCommon(true)
	_, closedUnc, _, _, _, _ := dualCompareWinBand(
		t, bandUnc, edgesUnc, evsUnc, true, true, ox, rMaxX, w, fy, fy1, 0, 12, 20, true,
	)
	if closedUnc {
		t.Fatal("expected closedOut=false when unclosed edge exists at >= rMaxX")
	}

	// Paired comparison with includeLeft=false, evs=nil, windIn=2 isolates right-side edges:
	// balanced full-height right-side edges close (closedOut=true), while adding one unclosed
	// right-side short edge fails closure preflight (closedOut=false) without dirty writes.
	buildRightPair := func(unclosedRight bool) ([]unionHybridEdge, []unionActive) {
		var es []unionHybridEdge
		for i := range 16 {
			x := 4.0 + float64(i)*3.0
			yLo := fy + float64(i)*0.04
			yHi := yLo + 0.12
			es = append(es, makeUnionEdge(x, yLo, x+0.2, yHi, 1))
			es = append(es, makeUnionEdge(x+0.8, yLo, x+0.6, yHi, -1))
		}
		if unclosedRight {
			es = append(es, makeUnionEdge(70.0, 0.25, 72.0, 0.75, 1))
		} else {
			es = append(es, makeUnionEdge(70.0, 0.0, 72.0, 1.0, 1))
			es = append(es, makeUnionEdge(73.0, 0.0, 75.0, 1.0, -1))
		}
		var bd []unionActive
		for idx := range es {
			bd = appendBandActive(bd, es, int32(idx), fy, fy1)
		}
		return es, bd
	}
	esRightBal, bdRightBal := buildRightPair(false)
	_, closedRightBal, _, _, _, handledRightBal := dualCompareWinBand(
		t, bdRightBal, esRightBal, nil, false, true, ox, rMaxX, w, fy, fy1, 2, w+1, -1, true,
	)
	if !handledRightBal || !closedRightBal {
		t.Fatalf("balanced right-clipped pair should close: handled=%v closed=%v", handledRightBal, closedRightBal)
	}
	esRightShort, bdRightShort := buildRightPair(true)
	_, closedRightShort, _, _, _, handledRightShort := dualCompareWinBand(
		t, bdRightShort, esRightShort, nil, false, true, ox, rMaxX, w, fy, fy1, 2, 12, 20, true,
	)
	if !handledRightShort || closedRightShort {
		t.Fatalf("unclosed right-clipped short edge must fail closure preflight: handled=%v closed=%v", handledRightShort, closedRightShort)
	}

	// Case 2: balanced edges including >= rMaxX and coincident edges under non-zero winding (Case A) -> closedOut=true.
	edgesBal, bandBal, evsBal := buildCommon(false)
	_, closedBal, _, _, _, _ := dualCompareWinBand(
		t, bandBal, edgesBal, evsBal, false, true, ox, rMaxX, w, fy, fy1, 2, w+1, -1, true,
	)
	if !closedBal {
		t.Fatal("expected closedOut=true for balanced edges")
	}

	// Case 2b: same balanced band at windIn=0 enters Case C on coincident [52.25, 52.75] and falls back cleanly.
	_, _, _, _, _, handledTie := dualCompareWinBand(
		t, bandBal, edgesBal, evsBal, false, true, ox, rMaxX, w, fy, fy1, 0, w+1, -1, false,
	)
	if handledTie {
		t.Fatal("expected coincident edges under zero winding to trigger exact fallback")
	}

	// Case 3: end-to-end Coverage with horizontal edge filtered out in shape build.
	sh := &Shape{}
	for i := range 20 {
		x := 2.0 + float64(i)*2.5
		sh.add(Pt{x, 0.05 * float64(i%8+1)}, Pt{x + 1.1, 0.05 * float64(i%8+1)}, Pt{x + 1.1, 0.9}, Pt{x, 0.9})
	}
	sh.add(Pt{68, 0.25}, Pt{75, 0.25}, Pt{75, 0.75}, Pt{68, 0.75})
	cov := Coverage(sh, image.Rect(0, 0, 64, 1))
	if cov == nil || cov.AlphaAt(2, 0).A == 0 || cov.AlphaAt(63, 0).A != 0 {
		t.Fatalf("unexpected end-to-end coverage: (2,0)=%d (63,0)=%d", cov.AlphaAt(2, 0).A, cov.AlphaAt(63, 0).A)
	}
}

func TestWinBandLeftContributionRounding(t *testing.T) {
	// Pin exact per-sub-slab rounding at left boundary:
	// Height (unionFPOne/2 - 0.75)/unionFPOne split at 0.625/unionFPOne rounds
	// sub-slabs individually to 1 + 536870911 = 536870912 (alpha 128), whereas
	// merged rounding yields 536870911 (alpha 127).
	fy, fy1 := 0.0, 1.0
	ox, w := 0.0, 64
	rMaxX := ox + float64(w)

	yMid := 0.625 / float64(unionFPOne)
	yStop := (float64(unionFPOne/2) - 0.75) / float64(unionFPOne)

	var edges []unionHybridEdge
	var band []unionActive
	// Closing edge at x=50 spanning [0, yStop] keeps checkClosed happy across [0, yStop] and [yStop, 1].
	edges = append(edges, makeUnionEdge(50.0, 0.0, 50.0, yStop, -1))
	// Dense interior clusters in [10, 40] splitting [yStop, 1] into >= 8 sub-slabs and >= 32 edges.
	for i := range 20 {
		y0 := yStop + 0.04*float64(i+1)
		y1 := min(1.0, y0+0.03)
		x := 10.0 + 1.2*float64(i)
		edges = append(edges, makeUnionEdge(x, y0, x+0.2, y1, 1))
		edges = append(edges, makeUnionEdge(x+0.5, y0, x+0.4, y1, -1))
	}
	// Edge splitting specifically at yMid inside [10, 12] to force ys to contain yMid.
	edges = append(edges, makeUnionEdge(12.2, 0.0, 12.2, yMid, 1))
	edges = append(edges, makeUnionEdge(12.4, 0.0, 12.4, yMid, -1))

	for idx := range edges {
		band = appendBandActive(band, edges, int32(idx), fy, fy1)
	}
	evs := []unionLeftEvent{
		{y: 0.0, delta: 1},
		{y: yStop, delta: -1},
	}

	ys := collectBandTestYs(band, edges, evs, true, fy, fy1)
	var scWin, scRef scratch
	diffWin := make([]int64, w+2)
	diffRef := make([]int64, w+2)

	nwW, clW, mnW, mxW, okW := scWin.rasterUnionBandWindowed(
		band, edges, evs, ys, true, true, diffWin, ox, rMaxX, w, fy, fy1, 0, w+1, -1,
	)
	if !okW {
		t.Fatal("expected winBand handled=true")
	}
	nwR, clR, mnR, mxR := scRef.rasterUnionBandSubSlabsExact(
		band, edges, evs, slices.Clone(ys), true, true, diffRef, ox, rMaxX, w, fy, fy1, 0, w+1, -1,
	)
	if nwW != nwR || clW != clR || mnW != mnR || mxW != mxR || !slices.Equal(diffWin, diffRef) {
		t.Fatalf("mismatch vs exact: win=(%d,%v,%d,%d) ref=(%d,%v,%d,%d) diff0=(%d vs %d)",
			nwW, clW, mnW, mxW, nwR, clR, mnR, mxR, diffWin[0], diffRef[0])
	}
	if diffWin[0] != unionFPOne/2 {
		t.Fatalf("expected per-sub-slab rounded rowDiff[0] = %d (alpha 128), got %d", unionFPOne/2, diffWin[0])
	}
	dst := make([]byte, w)
	flushUnionRow(dst, slices.Clone(diffWin), w, mnW, mxW)
	if dst[0] != 128 {
		t.Fatalf("expected flushed alpha[0] = 128, got %d", dst[0])
	}

	// When includeLeft=false, initial windIn must NOT re-emit row-level left contribution.
	dualCompareWinBand(t, band, edges, evs, false, true, ox, rMaxX, w, fy, fy1, 1, w+1, -1, true)
}

func TestWinBandRightClipAndNextWind(t *testing.T) {
	fy, fy1 := 0.0, 1.0
	ox, w := 0.0, 64
	rMaxX := ox + float64(w)

	var edges []unionHybridEdge
	var band []unionActive
	// Component 0 [4, 18]: dense cancelling cluster + net -1 edge when combined with windIn=0 -> -1.
	edges = append(edges, makeUnionEdge(4.5, 0.0, 4.5, 1.0, -1))
	for i := range 16 {
		y0 := 0.05 * float64(i+1)
		y1 := min(1.0, y0+0.25)
		x := 6.0 + 0.6*float64(i)
		edges = append(edges, makeUnionEdge(x, y0, x+0.1, y1, 1))
		edges = append(edges, makeUnionEdge(x+0.3, y0, x+0.2, y1, -1))
	}
	// Component 1 [30, 31]: single full-height edge dir=+1 (Case B when windIn=0 so incoming=-1 => boundaryStep(-1,+1)=-1!).
	edges = append(edges, makeUnionEdge(30.3, 0.0, 30.7, 1.0, 1))
	// Component 2 [62, 68]: crosses rMaxX plus edges strictly >= rMaxX.
	edges = append(edges, makeUnionEdge(63.2, 0.0, 65.5, 1.0, 1))
	edges = append(edges, makeUnionEdge(63.4, 0.0, 65.8, 1.0, -1))
	edges = append(edges, makeUnionEdge(66.0, 0.0, 68.0, 1.0, 1))
	edges = append(edges, makeUnionEdge(69.0, 0.0, 71.0, 1.0, -1))

	for idx := range edges {
		band = appendBandActive(band, edges, int32(idx), fy, fy1)
	}
	evs := []unionLeftEvent{
		{y: 0.0, delta: 1},
		{y: 0.4, delta: -1},
	}

	for _, includeLeft := range []bool{false, true} {
		for _, checkClosed := range []bool{false, true} {
			for _, windIn := range []int{-2, -1, 0, 1, 2} {
				nw, cl, _, _, _, _ := dualCompareWinBand(
					t, band, edges, evs, includeLeft, checkClosed, ox, rMaxX, w, fy, fy1, windIn, w+1, -1, true,
				)
				if !checkClosed && (nw != 0 || !cl) {
					t.Fatalf("checkClosed=false must return (0, true), got (%d, %v)", nw, cl)
				}
			}
		}
	}
}

func TestWinBandConservativeXBuckets(t *testing.T) {
	fy, fy1 := 0.0, 1.0
	ox, w := 0.0, 64
	rMaxX := ox + float64(w)

	var edges []unionHybridEdge
	var band []unionActive

	// 1. Adjacent ULP edges straddling a bucket boundary (x=8.25).
	bx := 8.25
	edges = append(edges, makeUnionEdge(bx, 0.0, math.Nextafter(bx, 0), 1.0, 1))
	edges = append(edges, makeUnionEdge(math.Nextafter(bx, 100), 0.0, bx+0.01, 1.0, -1))

	// 2. Steep slope ending at ys[b]==e.y1 where xAt(ys[b-1]) tests pre-endpoint bound.
	edges = append(edges, makeUnionEdge(16.0, 0.0, 18.0, 0.875, 1))
	edges = append(edges, makeUnionEdge(18.5, 0.0, 16.2, 0.875, -1))

	// 3. Subnormal dy / badSlope edge (both positive and negative x span) inside [24, 36].
	dyTiny := 2.220446049250313e-16
	edges = append(edges, unionHybridEdge{
		x0: 24.5, y0: 0.25, x1: 34.5, y1: 0.25 + dyTiny, dxdy: math.Inf(1), dir: 1, badSlope: true,
	})
	edges = append(edges, unionHybridEdge{
		x0: 35.5, y0: 0.35, x1: 25.5, y1: 0.35 + dyTiny, dxdy: math.Inf(-1), dir: -1, badSlope: true,
	})
	edges = append(edges, makeUnionEdge(24.5, 0.25+dyTiny, 24.5, 0.9, 1))
	edges = append(edges, makeUnionEdge(34.5, 0.25+dyTiny, 34.5, 0.9, -1))
	edges = append(edges, makeUnionEdge(25.5, 0.35+dyTiny, 25.5, 0.9, -1))
	edges = append(edges, makeUnionEdge(35.5, 0.35+dyTiny, 35.5, 0.9, 1))

	// 4. Left-sentinel (< ox), ultra-near rMaxX ULP saturation, and right-sentinel (>= rMaxX) edges.
	nearRMax := math.Nextafter(rMaxX, 0)
	edges = append(edges, unionHybridEdge{x0: -5.0, y0: 0.0, x1: 2.0, y1: 1.0, dxdy: 7.0, dir: 1})
	edges = append(edges, makeUnionEdge(nearRMax, 0.0, nearRMax, 1.0, 1))
	edges = append(edges, makeUnionEdge(62.5, 0.0, 70.0, 1.0, -1))
	edges = append(edges, makeUnionEdge(71.0, 0.0, 72.0, 1.0, -1))
	for i := range 16 {
		y0 := 0.05 * float64(i+1)
		y1 := min(1.0, y0+0.2)
		x := 40.0 + 1.1*float64(i)
		edges = append(edges, makeUnionEdge(x, y0, x+0.2, y1, 1))
		edges = append(edges, makeUnionEdge(x+0.4, y0, x+0.3, y1, -1))
	}

	for idx := range edges {
		band = appendBandActive(band, edges, int32(idx), fy, fy1)
	}
	// checkClosed=false exercises conservative X bucketing and integration through the final sub-slabs
	// instead of exiting early in closure preflight due to intentionally unequal edge y1 spans.
	_, closedBuckets, _, _, _, handledBuckets := dualCompareWinBand(
		t, band, edges, nil, false, false, ox, rMaxX, w, fy, fy1, 0, w+1, -1, true,
	)
	if !handledBuckets || !closedBuckets {
		t.Fatalf("expected conservative X buckets test to run to completion: handled=%v closed=%v", handledBuckets, closedBuckets)
	}

	// 5. Verify winGroupComponents merges components whose float64 envelopes overlap
	// even if bucket ordering sees adjacent bounds.
	var sc scratch
	sc.wEdgeLo = []float64{10.0, 12.5, 12.5}
	sc.wEdgeHi = []float64{12.5, 15.0, 14.0}
	sc.wEdgeB0 = []int32{0, 1, 2}
	sc.wEdgeK0 = []int32{0, 0, 0}
	sc.wEdgeK1 = []int32{1, 1, 1}
	sc.wMaxRight = []int32{0, 1, 2, -1}
	sc.wBucketComp = make([]int32, 4)
	sc.wCompRemap = make([]int32, 4)
	sc.wComps = make([]winComp, 4)
	testEdges := []unionHybridEdge{
		{dir: 1},
		{dir: -1},
		{dir: 1},
	}
	testBand := []unionActive{{idx: 0}, {idx: 1}, {idx: 2}}
	nC := sc.winGroupComponents(testBand, testEdges, []int32{0, 1, 2}, 0, 1, 4)
	if nC != 1 {
		t.Fatalf("expected non-strictly-separated float64 envelopes to merge into 1 comp, got %d", nC)
	}
}

func TestWinBandTransactionalFallback(t *testing.T) {
	fy, fy1 := 0.0, 1.0
	ox, w := 0.0, 64
	rMaxX := ox + float64(w)

	var edges []unionHybridEdge
	var band []unionActive
	// Window 0 [0, 0.5): balanced interior work writing rowDiff before window 1.
	edges = append(edges, makeUnionEdge(4.2, 0.0, 4.8, 1.0, 1))
	edges = append(edges, makeUnionEdge(8.2, 0.0, 8.6, 1.0, -1))
	for i := range 15 {
		y0 := 0.03 * float64(i+1)
		y1 := y0 + 0.1
		x := 12.0 + 1.5*float64(i)
		edges = append(edges, makeUnionEdge(x, y0, x+0.2, y1, 1))
		edges = append(edges, makeUnionEdge(x+0.4, y0, x+0.3, y1, -1))
	}
	// Last window [0.75, 1.0]: exact double-key coincident tie (same xTop & xBot, non-zero entry)
	// triggering transactional rollback while keeping band closed (net +1 - 1 = 0).
	edges = append(edges, makeUnionEdge(20.1, 0.75, 22.7, 1.0, 1))
	edges = append(edges, makeUnionEdge(20.1, 0.75, 22.7, 1.0, -1))

	for idx := range edges {
		band = appendBandActive(band, edges, int32(idx), fy, fy1)
	}
	evs := []unionLeftEvent{{y: 0.0, delta: 1}, {y: 0.4, delta: -1}}

	// 1. Direct winBand call (checkClosed=false and checkClosed=true on balanced band) must restore ALL w+2 slots and both dirty bounds cleanly.
	_, _, _, _, _, handled := dualCompareWinBand(
		t, band, edges, evs, true, false, ox, rMaxX, w, fy, fy1, 0, 7, 19, false,
	)
	if handled {
		t.Fatal("expected coincident double-key tie in last window to return handled=false")
	}
	// Also test with balanced left events (single enclosing edge closing at y=0.4) and checkClosed=true.
	edgesClosed := append(slices.Clone(edges), makeUnionEdge(50.0, 0.0, 50.0, 0.4, -1))
	bandClosed := make([]unionActive, 0, len(edgesClosed))
	for idx := range edgesClosed {
		bandClosed = appendBandActive(bandClosed, edgesClosed, int32(idx), fy, fy1)
	}
	_, _, _, _, _, handledClosed := dualCompareWinBand(
		t, bandClosed, edgesClosed, evs, true, true, ox, rMaxX, w, fy, fy1, 0, 9, 23, false,
	)
	if handledClosed {
		t.Fatal("expected coincident tie with checkClosed=true to return handled=false")
	}

	// 2. End-to-end rasterUnionBandSubSlabs falls back cleanly and matches exact.
	assertEndToEndMatchesExact := func(label string, b []unionActive, ed []unionHybridEdge, ev []unionLeftEvent, incLeft, chkClosed bool, requireClosed bool) {
		t.Helper()
		diffEnd := make([]int64, w+2)
		diffExact := make([]int64, w+2)
		var scA, scB scratch
		nwA, clA, mnA, mxA := scA.rasterUnionBandSubSlabs(b, ed, ev, incLeft, chkClosed, diffEnd, ox, rMaxX, w, fy, fy1, 0, w+1, -1)
		ys := collectBandTestYs(b, ed, ev, incLeft, fy, fy1)
		nwB, clB, mnB, mxB := scB.rasterUnionBandSubSlabsExact(b, ed, ev, ys, incLeft, chkClosed, diffExact, ox, rMaxX, w, fy, fy1, 0, w+1, -1)
		if requireClosed && !clA {
			t.Fatalf("%s: expected closedOut=true", label)
		}
		if mnA > mxA {
			t.Fatalf("%s: expected non-empty dirty coverage", label)
		}
		if nwA != nwB || clA != clB || mnA != mnB || mxA != mxB || !slices.Equal(diffEnd, diffExact) {
			t.Fatalf("%s: end-to-end fallback mismatch: (%d,%v,%d,%d) vs (%d,%v,%d,%d)",
				label, nwA, clA, mnA, mxA, nwB, clB, mnB, mxB)
		}
	}
	assertEndToEndMatchesExact("coincident_closed", bandClosed, edgesClosed, evs, true, true, true)

	// 3. Derived xAt coordinate overflow inside the last window (with raw edge endpoints still
	// strictly within [-1e12, 1e12]) passes winAdmit, writes earlier windows, and rolls back
	// without leaving dirty writes in rowDiff[:w+2].
	edgesOOB := slices.Clone(edges[:len(edges)-2])
	const maxCoord = 1e12
	y1OOB := 0.95
	ySplit := math.Nextafter(y1OOB, 0)
	var x0OOB, y0OOB float64
	foundOOB := false
	for ky := range 128 {
		candY0 := -2.0 - float64(ky)*0.03125
		if ySplit-candY0 < y1OOB-candY0 {
			continue
		}
		for kx := range 64 {
			candX0 := -maxCoord + float64(kx)*128.0
			candEdge := makeUnionEdge(candX0, candY0, maxCoord, y1OOB, 1)
			if math.Abs(candEdge.xAt(0.85)) <= maxCoord && math.Abs(candEdge.xAt(ySplit)) > maxCoord {
				x0OOB, y0OOB = candX0, candY0
				foundOOB = true
				break
			}
		}
		if foundOOB {
			break
		}
	}
	if !foundOOB {
		t.Fatal("failed to construct in-bounds edge with out-of-range xAt(ySplit)")
	}
	evsOOB := append(slices.Clone(evs), unionLeftEvent{y: 0.7, delta: 0})
	edgesOOB = append(edgesOOB, makeUnionEdge(x0OOB, y0OOB, maxCoord, y1OOB, 1))
	edgesOOB = append(edgesOOB, makeUnionEdge(2.0, 0.85, 3.0, ySplit, 1))
	bandOOB := make([]unionActive, 0, len(edgesOOB))
	for idx := range edgesOOB {
		bandOOB = appendBandActive(bandOOB, edgesOOB, int32(idx), fy, fy1)
	}
	ysOOB := collectBandTestYs(bandOOB, edgesOOB, evsOOB, true, fy, fy1)
	kWinStart := slices.Index(ysOOB, 0.85)
	kSplit := slices.Index(ysOOB, ySplit)
	kEnd := slices.Index(ysOOB, y1OOB)
	lastWin := (len(ysOOB) - 2) / winStrideY
	if kWinStart < lastWin*winStrideY || kSplit/winStrideY != lastWin || kEnd/winStrideY != lastWin || kEnd-kSplit != 1 || kWinStart+1 >= kEnd {
		t.Fatalf("expected 0.85 (%d), ySplit (%d), and y1OOB (%d) in same last window %d (slabs=%d)",
			kWinStart, kSplit, kEnd, lastWin, len(ysOOB)-1)
	}
	var scA scratch
	if _, _, _, _, _, okAdmit := scA.winAdmit(bandOOB, edgesOOB, evsOOB, ysOOB, true, false, ox, rMaxX, w, fy, fy1, 0); !okAdmit {
		t.Fatal("expected in-range endpoints OOB-derived test case to pass winAdmit")
	}
	_, _, _, _, _, handledOOB := dualCompareWinBand(
		t, bandOOB, edgesOOB, evsOOB, true, false, ox, rMaxX, w, fy, fy1, 0, 5, 11, false,
	)
	if handledOOB {
		t.Fatal("expected out-of-range derived xAt in last window to roll back")
	}
	assertEndToEndMatchesExact("bandOOB", bandOOB, edgesOOB, evsOOB, true, false, false)
}

func TestWinBandLimitsAndScratchReuse(t *testing.T) {
	fy, fy1 := 0.0, 1.0
	ox, w := 0.0, 64
	rMaxX := ox + float64(w)
	var sc scratch
	diff := make([]int64, maxWinWidth+10)

	makeDummyBand := func(nEdges, nSlabs int) ([]unionActive, []unionHybridEdge, []float64) {
		edges := make([]unionHybridEdge, nEdges)
		band := make([]unionActive, nEdges)
		for i := range edges {
			y0 := float64(i%max(1, nSlabs)) / float64(max(1, nSlabs)+1)
			y1 := min(1.0, y0+0.15)
			x := 1.0 + float64(i)*0.0018
			edges[i] = makeUnionEdge(x, y0, x+0.2, y1, 1)
			band[i] = unionActive{idx: int32(i), hasInterior: true, dir: 1, xMin: x, xMax: x + 0.2, xTop: x, xBot: x + 0.2}
		}
		ys := make([]float64, nSlabs+1)
		for k := range ys {
			ys[k] = float64(k) / float64(nSlabs)
		}
		return band, edges, ys
	}

	callWin := func(band []unionActive, edges []unionHybridEdge, evs []unionLeftEvent, ys []float64,
		oxArg float64, wArg int, fyArg, fy1Arg float64) bool {
		_, _, _, _, ok := sc.rasterUnionBandWindowed(
			band, edges, evs, ys, len(evs) > 0, false, diff[:wArg+2],
			oxArg, oxArg+float64(wArg), wArg, fyArg, fy1Arg, 0, wArg+1, -1,
		)
		return ok
	}

	// Edge count min boundary: 31 vs 32.
	b31, e31, ys8 := makeDummyBand(minWinEdges-1, minWinSlabs)
	if callWin(b31, e31, nil, ys8, ox, w, fy, fy1) {
		t.Fatal("31 edges must not enter winBand")
	}
	b32, e32, _ := makeDummyBand(minWinEdges, minWinSlabs)
	if !callWin(b32, e32, nil, ys8, ox, w, fy, fy1) {
		t.Fatal("32 edges x 8 slabs must enter winBand")
	}

	// Slab count min boundary: 7 vs 8.
	_, _, ys7 := makeDummyBand(minWinEdges, minWinSlabs-1)
	if callWin(b32, e32, nil, ys7, ox, w, fy, fy1) {
		t.Fatal("7 slabs must not enter winBand")
	}

	// Width boundary: 128 vs 129.
	if !callWin(b32, e32, nil, ys8, ox, maxWinWidth, fy, fy1) {
		t.Fatal("w=128 must be admitted")
	}
	if callWin(b32, e32, nil, ys8, ox, maxWinWidth+1, fy, fy1) {
		t.Fatal("w=129 must be rejected")
	}

	// Origin coordinate bound: 1e7 vs 1e7+1.
	if callWin(b32, e32, nil, ys8, maxWinCoordOrigin+1, w, fy, fy1) {
		t.Fatal("ox > 1e7 must be rejected")
	}

	// Left events limit: maxWinEvents vs maxWinEvents+1, and combined breakpoint cap 2n+l+2=65536 vs 65537.
	evsOver := make([]unionLeftEvent, maxWinEvents+1)
	if callWin(b32, e32, evsOver, ys8, ox, w, fy, fy1) {
		t.Fatal("events > maxWinEvents must be rejected")
	}
	b25k, e25k, _ := makeDummyBand(25000, minWinSlabs)
	evsCap := make([]unionLeftEvent, maxWinBreakpoints-2*25000-2) // exact 65536
	for i := range evsCap {
		evsCap[i] = unionLeftEvent{y: 0.5, delta: 0}
	}
	if !callWin(b25k, e25k, evsCap, ys8, ox, w, fy, fy1) {
		t.Fatal("exact 2n+l+2 == 65536 must be admitted")
	}
	evsCap1 := append(evsCap, unionLeftEvent{y: 0.5, delta: 0})
	if callWin(b25k, e25k, evsCap1, ys8, ox, w, fy, fy1) {
		t.Fatal("2n+l+2 == 65537 must be rejected")
	}

	// Edge-window pairs workload cap (> maxWinEdgeWindowPairs):
	// 25,000 full-height edges across 640 sub-slabs (80 windows) hit exact 2,000,000 limit and pass;
	// adding one short first-window edge pushes estPairs to 2,000,001 > maxWinEdgeWindowPairs and rejects.
	b25k, e25k, ys640 := makeDummyBand(25000, 640)
	for i := range e25k {
		e25k[i].y0, e25k[i].y1 = 0.0, 1.0
	}
	if len(ys640)-1 != 640 || 2*len(e25k)+2 > maxWinBreakpoints {
		t.Fatalf("unexpected dummy workload geometry: slabs=%d edges=%d", len(ys640)-1, len(e25k))
	}
	if _, _, _, _, _, okLimit := sc.winAdmit(b25k, e25k, nil, ys640, false, false, ox, rMaxX, w, fy, fy1, 1); !okLimit {
		t.Fatal("expected exact maxWinEdgeWindowPairs=2,000,000 workload to pass winAdmit")
	}
	diffLimit := make([]int64, w+2)
	if _, _, _, _, okAtLimit := sc.rasterUnionBandWindowed(b25k, e25k, nil, ys640, false, false, diffLimit, ox, rMaxX, w, fy, fy1, 1, w+1, -1); !okAtLimit {
		t.Fatal("expected exact maxWinEdgeWindowPairs workload with windIn=1 to complete")
	}
	eOverPairs := append(slices.Clone(e25k), makeUnionEdge(1.0, fy, 1.2, ys640[1], 1))
	bOverPairs := appendBandActive(slices.Clone(b25k), eOverPairs, int32(len(e25k)), fy, fy1)
	if callWin(bOverPairs, eOverPairs, nil, ys640, ox, w, fy, fy1) {
		t.Fatal("excessive edge*window workload (2,000,001 > 2,000,000) must be rejected")
	}

	// Non-finite breakpoint and event guards.
	ysNaN := slices.Clone(ys8)
	ysNaN[3] = math.NaN()
	if callWin(b32, e32, nil, ysNaN, ox, w, fy, fy1) {
		t.Fatal("NaN breakpoint must be rejected")
	}
	if callWin(b32, e32, []unionLeftEvent{{y: math.Inf(1), delta: 1}}, ys8, ox, w, fy, fy1) {
		t.Fatal("Inf left event must be rejected")
	}

	// Pool retention cap & cap+1 tests for all windowed scratch slices.
	atCap := &scratch{
		wSlabIn:     make([]int, 0, maxPooledWinSlabs),
		wLeftDelta:  make([]int, 0, maxPooledWinSlabs),
		wEdgeDelta:  make([]int, 0, maxPooledWinSlabs),
		wSnapDiff:   make([]int64, 0, maxPooledScratchSmall),
		wEdgeK0:     make([]int32, 0, maxPooledWinEdges),
		wEdgeK1:     make([]int32, 0, maxPooledWinEdges),
		wEdgeNext:   make([]int32, 0, maxPooledWinEdges),
		wWinHead:    make([]int32, 0, maxPooledWinWindows),
		wWinActive:  make([]int32, 0, maxPooledWinEdges),
		wCandEdges:  make([]int32, 0, maxPooledWinEdges),
		wCompEdges:  make([]int32, 0, maxPooledWinEdges),
		wEdgeB0:     make([]int32, 0, maxPooledWinEdges),
		wEdgeLo:     make([]float64, 0, maxPooledWinEdges),
		wEdgeHi:     make([]float64, 0, maxPooledWinEdges),
		wMaxRight:   make([]int32, 0, maxPooledWinBuckets),
		wBucketComp: make([]int32, 0, maxPooledWinBuckets),
		wCompRemap:  make([]int32, 0, maxPooledWinBuckets),
		wComps:      make([]winComp, 0, maxPooledWinBuckets),
	}
	trimScratchForPool(atCap)
	if cap(atCap.wSlabIn) != maxPooledWinSlabs || cap(atCap.wEdgeK0) != maxPooledWinEdges ||
		cap(atCap.wWinHead) != maxPooledWinWindows || cap(atCap.wComps) != maxPooledWinBuckets {
		t.Fatal("at-cap windowed scratch buffers unexpectedly dropped")
	}
	putScratch(atCap)

	overCap := &scratch{
		wSlabIn:     make([]int, 0, maxPooledWinSlabs+1),
		wLeftDelta:  make([]int, 0, maxPooledWinSlabs+1),
		wEdgeDelta:  make([]int, 0, maxPooledWinSlabs+1),
		wSnapDiff:   make([]int64, 0, maxPooledScratchSmall+1),
		wEdgeK0:     make([]int32, 0, maxPooledWinEdges+1),
		wEdgeK1:     make([]int32, 0, maxPooledWinEdges+1),
		wEdgeNext:   make([]int32, 0, maxPooledWinEdges+1),
		wWinHead:    make([]int32, 0, maxPooledWinWindows+1),
		wWinActive:  make([]int32, 0, maxPooledWinEdges+1),
		wCandEdges:  make([]int32, 0, maxPooledWinEdges+1),
		wCompEdges:  make([]int32, 0, maxPooledWinEdges+1),
		wEdgeB0:     make([]int32, 0, maxPooledWinEdges+1),
		wEdgeLo:     make([]float64, 0, maxPooledWinEdges+1),
		wEdgeHi:     make([]float64, 0, maxPooledWinEdges+1),
		wMaxRight:   make([]int32, 0, maxPooledWinBuckets+1),
		wBucketComp: make([]int32, 0, maxPooledWinBuckets+1),
		wCompRemap:  make([]int32, 0, maxPooledWinBuckets+1),
		wComps:      make([]winComp, 0, maxPooledWinBuckets+1),
	}
	trimScratchForPool(overCap)
	if overCap.wSlabIn != nil || overCap.wEdgeK0 != nil || overCap.wEdgeLo != nil ||
		overCap.wWinHead != nil || overCap.wComps != nil || overCap.wSnapDiff != nil {
		t.Fatal("over-cap windowed scratch buffers were not nilled")
	}
	_, _, _, _, reusedOK := overCap.rasterUnionBandWindowed(b32, e32, nil, ys8, false, false, diff[:w+2], ox, rMaxX, w, fy, fy1, 0, w+1, -1)
	if !reusedOK {
		t.Fatal("released windowed scratch failed subsequent winBand reuse")
	}
	putScratch(overCap)
}

func FuzzWinBandVsOriginal(f *testing.F) {
	f.Add(uint64(93), uint64(1217), int8(0), true, true)
	f.Add(uint64(1217), uint64(20261215), int8(-1), true, false)
	f.Add(uint64(42), uint64(999), int8(1), false, true)
	f.Add(uint64(777), uint64(31415), int8(-2), false, false)

	f.Fuzz(func(t *testing.T, seedA, seedB uint64, windRaw int8, includeLeft, checkClosed bool) {
		rng := rand.New(rand.NewPCG(seedA, seedB))
		fy, fy1 := 12.0, 13.0
		ox, w := 0.0, 64
		rMaxX := ox + float64(w)
		windIn := int(windRaw%5) - 2

		nPairs := 20 + rng.IntN(30) // 40..100 edges -> guaranteed >= minWinEdges
		edges := make([]unionHybridEdge, 0, nPairs*2+4)
		for range nPairs {
			y0 := fy + rng.Float64()*0.85
			y1 := min(fy1, y0+0.02+rng.Float64()*(fy1-y0))
			xBase := 1.0 + rng.Float64()*67.0
			dx0 := (rng.Float64() - 0.5) * 4.0
			dx1 := (rng.Float64() - 0.5) * 4.0
			dir := int8(1)
			if rng.IntN(2) == 0 {
				dir = -1
			}
			edges = append(edges, makeUnionEdge(xBase, y0, xBase+dx0, y1, dir))
			// Add a cancelling twin half the time so closure preflight often succeeds too.
			if rng.IntN(3) != 0 {
				edges = append(edges, makeUnionEdge(xBase+0.8, y0, xBase+0.8+dx1, y1, -dir))
			}
		}
		band := make([]unionActive, 0, len(edges))
		for idx := range edges {
			band = appendBandActive(band, edges, int32(idx), fy, fy1)
		}
		var evs []unionLeftEvent
		if includeLeft {
			nEv := 2 + rng.IntN(6)
			for range nEv {
				evs = append(evs, unionLeftEvent{
					y:     fy + rng.Float64()*0.95,
					delta: []int{-1, 1}[rng.IntN(2)],
				})
			}
		}
		ys := collectBandTestYs(band, edges, evs, includeLeft, fy, fy1)
		if len(ys)-1 < minWinSlabs {
			return
		}
		_, _, _, _, _, handled := dualCompareWinBand(
			t, band, edges, evs, includeLeft, checkClosed, ox, rMaxX, w, fy, fy1, windIn, w+1, -1, false,
		)
		isFixedSeed := (seedA == 93 && seedB == 1217 && windRaw == 0 && includeLeft && checkClosed) ||
			(seedA == 1217 && seedB == 20261215 && windRaw == -1 && includeLeft && !checkClosed) ||
			(seedA == 42 && seedB == 999 && windRaw == 1 && !includeLeft && checkClosed) ||
			(seedA == 777 && seedB == 31415 && windRaw == -2 && !includeLeft && !checkClosed)
		if isFixedSeed && !handled {
			t.Fatalf("expected fixed fuzz seed (%d,%d) to exercise winBand handled=true", seedA, seedB)
		}
	})
}

func TestWinBandPeriodicThinLayerAndTwoLayerTranslation(t *testing.T) {
	// 1. Periodic 1/17 thin strips (51 strips + crossing) and 17 thin horizontal bars
	// that defeated fixed S=17 sub-line sampling must render exact analytic coverage.
	sPeriodic := &Shape{}
	for i := range 51 {
		x := 2.0 + float64(i)*1.1
		y0 := float64(i%17) / 17.0
		y1 := y0 + 0.015
		sPeriodic.add(Pt{x, y0}, Pt{x + 0.4, y0}, Pt{x + 0.4, y1}, Pt{x, y1})
	}
	sPeriodic.add(Pt{10, 0}, Pt{40, 1}, Pt{40, 0}, Pt{10, 1})
	covP := Coverage(sPeriodic, image.Rect(0, 0, 64, 1))
	covPSingle := image.NewAlpha(image.Rect(0, 0, 64, 1))
	var sc scratch
	sc.fillUnionSingle(sPeriodic, nil, 0, 0, 64, 1, covPSingle.Pix, covPSingle.Stride)
	if !bytes.Equal(covP.Pix, covPSingle.Pix) {
		t.Fatal("periodic 1/17 strips Coverage mismatch vs fillUnionSingle")
	}
	refP := exactNonzeroYSlab(sPeriodic, image.Rect(0, 0, 64, 1))
	for x := range 64 {
		if d := math.Abs(float64(covP.AlphaAt(x, 0).A) - refP(x, 0)); d > 1.5 {
			t.Fatalf("periodic 1/17 pixel (%d,0) analytic mismatch: got=%d ref=%.2f", x, covP.AlphaAt(x, 0).A, refP(x, 0))
		}
	}

	sThinBars := &Shape{}
	for k := range 17 {
		yc := (float64(k) + 0.5) / 17.0
		sThinBars.add(Pt{4, yc - 0.002}, Pt{58, yc - 0.002}, Pt{58, yc + 0.002}, Pt{4, yc + 0.002})
	}
	covBars := Coverage(sThinBars, image.Rect(0, 0, 64, 1))
	covBarsSingle := image.NewAlpha(image.Rect(0, 0, 64, 1))
	sc.fillUnionSingle(sThinBars, nil, 0, 0, 64, 1, covBarsSingle.Pix, covBarsSingle.Stride)
	if !bytes.Equal(covBars.Pix, covBarsSingle.Pix) {
		t.Fatal("17 thin bars Coverage mismatch vs fillUnionSingle")
	}
	refBars := exactNonzeroYSlab(sThinBars, image.Rect(0, 0, 64, 1))
	if got := covBars.AlphaAt(30, 0).A; got != 17 {
		t.Fatalf("17 thin bars center pixel alpha = %d, want exact 17 (analytic=%.4f)", got, refBars(30, 0))
	}
	for x := range 64 {
		want := uint8(math.Round(refBars(x, 0)))
		if got := covBars.AlphaAt(x, 0).A; got != want {
			t.Fatalf("17 thin bars pixel (%d,0) = %d, want exact %d (analytic=%.4f)", x, got, want, refBars(x, 0))
		}
	}

	// 2. Two-layer translation acceptance:
	// (a) identical input + origin + region matches fillUnionSingle byte-for-byte;
	// (b) whole-pixel translation preserves CoverageKey and introduces zero extra diff.
	p := new(Path)
	for i := range 120 {
		x := float32(10 + i*2)
		y := float32(30 + 18*math.Sin(float64(i)*0.6))
		if i == 0 {
			p.MoveTo(x, y)
		} else {
			p.LineTo(x, y)
		}
	}
	opA := Operation{
		Path:      p,
		Transform: Transform{Scale: 1, DX: 11, DY: 7},
		Tolerance: 0.25,
		Stroke:    &StrokeStyle{Width: 3.5, Join: JoinRound, Cap: CapRound},
		Paint:     black,
	}
	opB := opA
	opB.Transform.DX += 256 // well within 2^24 representable float32/float64 translation
	opB.Transform.DY -= 128

	sA, okA := opA.Shape()
	sB, okB := opB.Shape()
	if !okA || !okB {
		t.Fatal("translation shape failed")
	}
	rA := image.Rect(0, 0, 320, 128)
	rB := rA.Add(image.Pt(256, -128))
	if opA.CoverageKey(rA) != opB.CoverageKey(rB) {
		t.Fatal("whole-pixel translation changed CoverageKey")
	}
	covA := Coverage(sA, rA)
	covB := Coverage(sB, rB)
	if !bytes.Equal(covA.Pix, covB.Pix) {
		t.Fatal("whole-pixel translated cold coverage diverged")
	}
	covASingle := image.NewAlpha(rA)
	sc.fillUnionSingle(sA, nil, rA.Min.X, rA.Min.Y, rA.Dx(), rA.Dy(), covASingle.Pix, covASingle.Stride)
	if !bytes.Equal(covA.Pix, covASingle.Pix) {
		t.Fatal("origin A Coverage differs from fillUnionSingle")
	}
	covBSingle := image.NewAlpha(rB)
	sc.fillUnionSingle(sB, nil, rB.Min.X, rB.Min.Y, rB.Dx(), rB.Dy(), covBSingle.Pix, covBSingle.Stride)
	if !bytes.Equal(covB.Pix, covBSingle.Pix) {
		t.Fatal("origin B Coverage differs from fillUnionSingle")
	}
	tlA := NewTiles(sA, rA)
	tiledA := image.NewAlpha(rA)
	tlA.Draw(rA, func(_ int, at image.Point, m *image.Alpha) {
		for y := range m.Rect.Dy() {
			copy(tiledA.Pix[(at.Y-rA.Min.Y+y)*tiledA.Stride+(at.X-rA.Min.X):], m.Pix[y*m.Stride:y*m.Stride+m.Rect.Dx()])
		}
	})
	tlA.Discard()
	if !bytes.Equal(covA.Pix, tiledA.Pix) {
		t.Fatal("tiled A coverage diverged from Coverage on dense translation check")
	}
	tlB := NewTiles(sB, rB)
	tiledB := image.NewAlpha(rB)
	tlB.Draw(rB, func(_ int, at image.Point, m *image.Alpha) {
		for y := range m.Rect.Dy() {
			copy(tiledB.Pix[(at.Y-rB.Min.Y+y)*tiledB.Stride+(at.X-rB.Min.X):], m.Pix[y*m.Stride:y*m.Stride+m.Rect.Dx()])
		}
	})
	tlB.Discard()
	if !bytes.Equal(covB.Pix, tiledB.Pix) {
		t.Fatal("tiled B coverage diverged from Coverage on dense translation check")
	}

	// 2c. Baseline 1px translation rounding boundary H = 0.5 - 2^-31 - 2^-54 (127 -> 128)
	// preserved identically through winBand without introducing new divergence.
	hEdge := 0.5 - math.Exp2(-31) - math.Exp2(-54)
	buildHShape := func(dy float64) *Shape {
		sh := &Shape{}
		sh.add(Pt{2, dy}, Pt{62, dy}, Pt{62, dy + hEdge}, Pt{2, dy + hEdge})
		for k := range 16 {
			y0 := dy + 0.02*float64(k+1)
			y1 := y0 + 0.01
			sh.add(Pt{64.2 + float64(k)*0.02, y0}, Pt{64.2 + float64(k)*0.02 + 0.01, y0},
				Pt{64.2 + float64(k)*0.02 + 0.01, y1}, Pt{64.2 + float64(k)*0.02, y1})
		}
		return sh
	}
	sH0, sH1 := buildHShape(0), buildHShape(1)
	rH0, rH1 := image.Rect(0, 0, 64, 1), image.Rect(0, 1, 64, 2)
	covH0, covH1 := Coverage(sH0, rH0), Coverage(sH1, rH1)
	if covH0.AlphaAt(30, 0).A != 127 || covH1.AlphaAt(30, 0).A != 128 {
		t.Fatalf("1px boundary H counterexample unexpected alpha: H0=%d (want 127), H1=%d (want 128)",
			covH0.AlphaAt(30, 0).A, covH1.AlphaAt(30, 0).A)
	}
	singleH0, singleH1 := image.NewAlpha(rH0), image.NewAlpha(rH1)
	sc.fillUnionSingle(sH0, nil, rH0.Min.X, rH0.Min.Y, rH0.Dx(), rH0.Dy(), singleH0.Pix, singleH0.Stride)
	sc.fillUnionSingle(sH1, nil, rH1.Min.X, rH1.Min.Y, rH1.Dx(), rH1.Dy(), singleH1.Pix, singleH1.Stride)
	if !bytes.Equal(covH0.Pix, singleH0.Pix) || !bytes.Equal(covH1.Pix, singleH1.Pix) {
		t.Fatal("1px boundary H counterexample Coverage mismatch vs fillUnionSingle")
	}

	// 2d. In-viewport H counterexample (>= 32 edges, >= 8 slabs inside [0, 64]) keeping
	// auxiliary breakpoints strictly below dy+hEdge so the critical first slab preserves H:
	// winBand itself must return handled && closedOut with exact w+2 slots and 127 -> 128.
	buildHWinShape := func(dy float64) (*Shape, []unionHybridEdge, []unionActive) {
		sh := &Shape{}
		sh.add(Pt{2, dy}, Pt{62, dy}, Pt{62, dy + hEdge}, Pt{2, dy + hEdge})
		for k := range 16 {
			y0 := dy + 0.55 + 0.02*float64(k)
			y1 := y0 + 0.01
			x0 := 34.0 + float64(k)*1.5
			sh.add(Pt{x0, y0}, Pt{x0 + 0.8, y0}, Pt{x0 + 0.8, y1}, Pt{x0, y1})
		}
		var ed []unionHybridEdge
		var bd []unionActive
		for pi := range sh.Polygons() {
			poly := sh.Polygon(pi)
			prev := poly[len(poly)-1]
			for _, cur := range poly {
				a, b, dir := prev, cur, int8(1)
				prev = cur
				if a.Y == b.Y {
					continue
				}
				if a.Y > b.Y {
					a, b, dir = b, a, -1
				}
				idx := int32(len(ed))
				ed = append(ed, makeUnionEdge(a.X, a.Y, b.X, b.Y, dir))
				bd = appendBandActive(bd, ed, idx, dy, dy+1.0)
			}
		}
		return sh, ed, bd
	}
	for tcIdx, dy := range []float64{0, 1} {
		shH, edH, bdH := buildHWinShape(dy)
		if len(bdH) != 34 {
			t.Fatalf("dy=%v expected 34 edges inside viewport, got %d", dy, len(bdH))
		}
		ysH := collectBandTestYs(bdH, edH, nil, false, dy, dy+1.0)
		if len(ysH)-1 < 8 {
			t.Fatalf("dy=%v expected >= 8 slabs, got %d", dy, len(ysH)-1)
		}
		nw, closedOut, _, _, _, handled := dualCompareWinBand(
			t, bdH, edH, nil, false, true, 0, 64, 64, dy, dy+1.0, 0, 65, -1, true,
		)
		if !handled || !closedOut || nw != 0 {
			t.Fatalf("dy=%v H-winBand expected handled=true closedOut=true nw=0, got handled=%v closed=%v nw=%d",
				dy, handled, closedOut, nw)
		}
		rr := image.Rect(0, int(dy), 64, int(dy)+1)
		covHW := Coverage(shH, rr)
		wantA := uint8(127)
		if tcIdx == 1 {
			wantA = 128
		}
		if got10, got30 := covHW.AlphaAt(10, 0).A, covHW.AlphaAt(30, 0).A; got10 != wantA || got30 != wantA {
			t.Fatalf("dy=%v H-winBand pixel alpha (x=10:%d, x=30:%d), want %d", dy, got10, got30, wantA)
		}
		singleHW := image.NewAlpha(rr)
		sc.fillUnionSingle(shH, nil, rr.Min.X, rr.Min.Y, rr.Dx(), rr.Dy(), singleHW.Pix, singleHW.Stride)
		if !bytes.Equal(covHW.Pix, singleHW.Pix) {
			t.Fatalf("dy=%v H-winBand Coverage differs from fillUnionSingle", dy)
		}
	}
}

func TestDenseTileRowEquivalence(t *testing.T) {
	r := image.Rect(0, 0, 672, 320)
	top := image.Rect(0, 0, 672, 256)
	bottom := image.Rect(0, 256, 672, 320)
	for _, cubic := range []bool{false, true} {
		s := denseRowShape(cubic)
		whole := Coverage(s, r)

		tl := NewTiles(s, r)
		tiled := image.NewAlpha(r)
		tl.Draw(top, func(_ int, at image.Point, m *image.Alpha) {
			for y := range m.Rect.Dy() {
				copy(tiled.Pix[(at.Y+y)*tiled.Stride+at.X:], m.Pix[y*m.Stride:y*m.Stride+m.Rect.Dx()])
			}
		})
		n := tl.Draw(bottom, func(_ int, at image.Point, m *image.Alpha) {
			for y := range m.Rect.Dy() {
				copy(tiled.Pix[(at.Y+y)*tiled.Stride+at.X:], m.Pix[y*m.Stride:y*m.Stride+m.Rect.Dx()])
			}
		})
		if n != 11 || tl.Draw(bottom, func(int, image.Point, *image.Alpha) {}) != 0 {
			t.Fatalf("cubic=%v expected 11 cold bottom tiles, got %d", cubic, n)
		}
		tl.Discard()
		if !bytes.Equal(whole.Pix, tiled.Pix) {
			t.Fatalf("cubic=%v tiled coverage differs from full Coverage", cubic)
		}
	}
}
