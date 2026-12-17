package paint

import (
	"math"
	"unsafe"
)

const (
	winStrideY = 8
	winSubX    = 4

	minWinEdges = 32
	minWinSlabs = 8

	maxWinEdges           = 32768
	maxWinSlabs           = 65536
	maxWinEvents          = 16384
	maxWinBreakpoints     = 65536
	maxWinWidth           = unionGridThreshold // 128; guarantees w*winSubX + 2 <= 514
	maxWinWindows         = (maxWinSlabs + winStrideY - 1) / winStrideY
	maxWinEdgeWindowPairs = 2_000_000
	maxWinScratchBytes    = 8 << 20
	maxWinCoordOrigin     = 1e7
	maxWinCoordExtent     = 1e12
)

type winComp struct {
	lo, hi   float64
	start    int32
	end      int32
	count    int32
	neg, pos int
	netDir   int
	allFull  bool
}

func growSlice[T any](s []T, n int) []T {
	if cap(s) < n {
		return make([]T, n)
	}
	return s[:n]
}

func winScratchEstimatedBytes(n, slabs, numWindows, nb, w int) int {
	return (3*slabs+2)*int(unsafe.Sizeof(int(0))) +
		(w+2)*int(unsafe.Sizeof(int64(0))) +
		(7*n+numWindows+3*nb)*4 +
		2*n*8 +
		nb*int(unsafe.Sizeof(winComp{}))
}

func lowerBoundF64(a []float64, v float64) int {
	lo, hi := 0, len(a)
	for lo < hi {
		mid := int(uint(lo+hi) >> 1)
		if a[mid] < v {
			lo = mid + 1
		} else {
			hi = mid
		}
	}
	return lo
}

func upperBoundF64(a []float64, v float64) int {
	lo, hi := 0, len(a)
	for lo < hi {
		mid := int(uint(lo+hi) >> 1)
		if a[mid] <= v {
			lo = mid + 1
		} else {
			hi = mid
		}
	}
	return lo
}

// winAdmit checks size/coordinate limits and computes exact left-edge/edge
// sub-slab bounds plus the O(m + n log m + l) closure preflight.
func (sc *scratch) winAdmit(
	band []unionActive, edges []unionHybridEdge, rowEvents []unionLeftEvent,
	ys []float64, includeLeft, checkClosed bool,
	ox, rMaxX float64, w int, fy, fy1 float64, windIn int,
) (slabs, numWindows, nb, nextWind int, closedOut, ok bool) {
	n := len(band)
	m := len(ys)
	slabs = m - 1
	l := len(rowEvents)
	if n < minWinEdges || n > maxWinEdges ||
		slabs < minWinSlabs || slabs > maxWinSlabs ||
		l > maxWinEvents || 2*n+l+2 > maxWinBreakpoints ||
		w <= 0 || w > maxWinWidth || w > (math.MaxInt-2)/winSubX {
		return 0, 0, 0, 0, false, false
	}
	if !finite(ox) || !finite(rMaxX) || !finite(fy) || !finite(fy1) ||
		math.Abs(ox) > maxWinCoordOrigin || math.Abs(rMaxX) > maxWinCoordOrigin+float64(maxWinWidth) ||
		math.Abs(fy) > maxWinCoordOrigin || math.Abs(fy1) > maxWinCoordOrigin ||
		!(fy < fy1) {
		return 0, 0, 0, 0, false, false
	}
	numWindows = (slabs + winStrideY - 1) / winStrideY
	if numWindows > maxWinWindows {
		return 0, 0, 0, 0, false, false
	}
	nb = w*winSubX + 2
	if winScratchEstimatedBytes(n, slabs, numWindows, nb, w) > maxWinScratchBytes {
		return 0, 0, 0, 0, false, false
	}
	for _, y := range ys {
		if !finite(y) || y < -maxWinCoordExtent || y > maxWinCoordExtent {
			return 0, 0, 0, 0, false, false
		}
	}
	for _, ev := range rowEvents {
		if !finite(ev.y) || ev.y < -maxWinCoordExtent || ev.y > maxWinCoordExtent {
			return 0, 0, 0, 0, false, false
		}
	}

	leftDelta := growSlice(sc.wLeftDelta, slabs+1)
	clear(leftDelta)
	sc.wLeftDelta = leftDelta

	edgeDelta := growSlice(sc.wEdgeDelta, slabs+1)
	clear(edgeDelta)
	sc.wEdgeDelta = edgeDelta

	slabIn := growSlice(sc.wSlabIn, slabs)
	sc.wSlabIn = slabIn

	edgeK0 := growSlice(sc.wEdgeK0, n)
	sc.wEdgeK0 = edgeK0
	edgeK1 := growSlice(sc.wEdgeK1, n)
	sc.wEdgeK1 = edgeK1
	edgeNext := growSlice(sc.wEdgeNext, n)
	sc.wEdgeNext = edgeNext
	winHead := growSlice(sc.wWinHead, numWindows)
	for i := range winHead {
		winHead[i] = -1
	}
	sc.wWinHead = winHead

	baseLeftWind := windIn
	if includeLeft {
		for _, ev := range rowEvents {
			if ev.y <= fy {
				baseLeftWind += ev.delta
			} else if ev.y < fy1 {
				if p := lowerBoundF64(ys, ev.y); p < slabs {
					leftDelta[p] += ev.delta
				}
			}
		}
	}

	estPairs := 0
	for j := range band {
		e := &edges[band[j].idx]
		if !finite(e.x0) || !finite(e.y0) || !finite(e.x1) || !finite(e.y1) ||
			math.Abs(e.x0) > maxWinCoordExtent || math.Abs(e.x1) > maxWinCoordExtent ||
			math.Abs(e.y0) > maxWinCoordExtent || math.Abs(e.y1) > maxWinCoordExtent {
			return 0, 0, 0, 0, false, false
		}
		k0 := 0
		if e.y0 > fy {
			k0 = lowerBoundF64(ys, e.y0)
		}
		k1 := slabs
		if e.y1 < fy1 {
			k1 = upperBoundF64(ys, e.y1) - 1
		}
		if k0 < k1 {
			edgeK0[j] = int32(k0)
			edgeK1[j] = int32(k1)
			edgeDelta[k0] += int(e.dir)
			edgeDelta[k1] -= int(e.dir)
			w0 := k0 / winStrideY
			w1 := (k1 - 1) / winStrideY
			estPairs += w1 - w0 + 1
			if estPairs > maxWinEdgeWindowPairs {
				return 0, 0, 0, 0, false, false
			}
			edgeNext[j] = winHead[w0]
			winHead[w0] = int32(j)
		} else {
			edgeK0[j] = 0
			edgeK1[j] = 0
		}
	}

	// Exact closure preflight over all original sub-slabs without right-clipping.
	curLeft := baseLeftWind
	curEdge := 0
	firstOut := 0
	for k := 0; k < slabs; k++ {
		curLeft += leftDelta[k]
		curEdge += edgeDelta[k]
		slabIn[k] = curLeft
		if checkClosed {
			out := curLeft + curEdge
			if k == 0 {
				firstOut = out
			} else if out != firstOut {
				return slabs, numWindows, nb, 0, false, true
			}
		}
	}
	if checkClosed {
		nextWind = firstOut
	}
	return slabs, numWindows, nb, nextWind, true, true
}

// winEdgeWindowEnvelope computes a conservative X range covering all sub-slab
// endpoints actually evaluated for edge e within sub-slab range [ek0, ek1].
func winEdgeWindowEnvelope(e *unionHybridEdge, ys []float64, ek0, ek1 int) (float64, float64) {
	if e.badSlope {
		if e.x0 <= e.x1 {
			return e.x0, e.x1
		}
		return e.x1, e.x0
	}
	xLo := e.xAt(ys[ek0])
	xHi := e.xAt(ys[ek1])
	if xLo > xHi {
		xLo, xHi = xHi, xLo
	}
	if ek0+1 < ek1 {
		if ys[ek0] == e.y0 {
			x1 := e.xAt(ys[ek0+1])
			xLo = min(xLo, x1)
			xHi = max(xHi, x1)
		}
		if ys[ek1] == e.y1 {
			x2 := e.xAt(ys[ek1-1])
			xLo = min(xLo, x2)
			xHi = max(xHi, x2)
		}
	}
	return xLo, xHi
}

func winBucketIdx(x, ox, rMaxX float64, nb int) int {
	if x < ox {
		return 0
	}
	if x >= rMaxX {
		return nb - 1
	}
	idx := 1 + int((x-ox)*winSubX)
	if idx < 1 {
		return 1
	}
	if idx >= nb-1 {
		return nb - 2
	}
	return idx
}

// winGroupComponents partitions candEdges into X-separated connected components
// whose actual float64 envelopes satisfy comps[c].hi < comps[c+1].lo.
func (sc *scratch) winGroupComponents(
	band []unionActive, edges []unionHybridEdge,
	candEdges []int32, a, b, nb int,
) int {
	maxRight := sc.wMaxRight
	bucketComp := sc.wBucketComp
	compRemap := sc.wCompRemap
	comps := sc.wComps

	nComps := 0
	curEnd := int32(-1)
	for bk := 0; bk < nb; bk++ {
		mr := maxRight[bk]
		maxRight[bk] = -1
		if curEnd < 0 {
			if mr < 0 {
				continue
			}
			curEnd = mr
			comps[nComps] = winComp{lo: math.Inf(1), hi: math.Inf(-1)}
			nComps++
		} else if mr > curEnd {
			curEnd = mr
		}
		bucketComp[bk] = int32(nComps - 1)
		if int32(bk) == curEnd {
			curEnd = -1
		}
	}

	edgeLo, edgeHi, edgeB0 := sc.wEdgeLo, sc.wEdgeHi, sc.wEdgeB0
	for _, ei := range candEdges {
		c := bucketComp[edgeB0[ei]]
		cp := &comps[c]
		cp.lo = min(cp.lo, edgeLo[ei])
		cp.hi = max(cp.hi, edgeHi[ei])
		cp.count++
	}

	// Merge any adjacent components lacking strict float64 separation.
	merged := 0
	compRemap[0] = 0
	for u := 1; u < nComps; u++ {
		merged++
		if merged != u {
			comps[merged] = comps[u]
		}
		compRemap[u] = int32(merged)
		for merged > 0 && !(comps[merged-1].hi < comps[merged].lo) {
			comps[merged-1].lo = min(comps[merged-1].lo, comps[merged].lo)
			comps[merged-1].hi = max(comps[merged-1].hi, comps[merged].hi)
			comps[merged-1].count += comps[merged].count
			for v := 0; v <= u; v++ {
				if compRemap[v] == int32(merged) {
					compRemap[v] = int32(merged - 1)
				}
			}
			merged--
		}
	}
	nComps = merged + 1

	total := int32(0)
	for c := 0; c < nComps; c++ {
		comps[c].start = total
		comps[c].end = total
		total += comps[c].count
		comps[c].neg = 0
		comps[c].pos = 0
		comps[c].netDir = 0
		comps[c].allFull = true
	}
	compEdges := growSlice(sc.wCompEdges, int(total))
	sc.wCompEdges = compEdges

	edgeK0, edgeK1 := sc.wEdgeK0, sc.wEdgeK1
	for _, ei := range candEdges {
		c := compRemap[bucketComp[edgeB0[ei]]]
		cp := &comps[c]
		compEdges[cp.end] = ei
		cp.end++
		d := int(edges[band[ei].idx].dir)
		if d < 0 {
			cp.neg += d
		} else {
			cp.pos += d
		}
		cp.netDir += d
		if int(edgeK0[ei]) > a || int(edgeK1[ei]) < b {
			cp.allFull = false
		}
	}
	return nComps
}

// rasterUnionBandWindowed accelerates dense non-zero bands by screening out
// winding-invariant X components across narrow Y windows while remaining
// bit-identical to rasterUnionBandSubSlabsExact. Returns ok=false on guard
// rejection or coincident ties after restoring any pre-write snapshot.
func (sc *scratch) rasterUnionBandWindowed(
	band []unionActive, edges []unionHybridEdge, rowEvents []unionLeftEvent,
	ys []float64, includeLeft, checkClosed bool, rowDiff []int64,
	ox, rMaxX float64, w int, fy, fy1 float64, windIn, minDirty, maxDirty int,
) (nextWind int, closedOut bool, mnDirty, mxDirty int, ok bool) {
	slabs, numWindows, nb, nextWind, closedOut, admitted := sc.winAdmit(
		band, edges, rowEvents, ys, includeLeft, checkClosed, ox, rMaxX, w, fy, fy1, windIn,
	)
	if !admitted {
		return 0, false, minDirty, maxDirty, false
	}
	if !closedOut {
		sc.uYs = ys
		return 0, false, minDirty, maxDirty, true
	}

	// Save full transactional snapshot before any write to rowDiff or dirty bounds.
	snapDiff := growSlice(sc.wSnapDiff, w+2)
	copy(snapDiff, rowDiff[:w+2])
	sc.wSnapDiff = snapDiff
	snapMinDirty, snapMaxDirty := minDirty, maxDirty

	rollback := func() (int, bool, int, int, bool) {
		copy(rowDiff[:w+2], snapDiff)
		sc.uYs = ys
		return 0, false, snapMinDirty, snapMaxDirty, false
	}

	slabIn := sc.wSlabIn
	if includeLeft {
		for k := 0; k < slabs; k++ {
			if slabIn[k] != 0 {
				hs := ys[k+1] - ys[k]
				if hs > 0 {
					rowDiff[0] += unionFPRound(hs * float64(unionFPOne))
					minDirty = 0
					maxDirty = max(maxDirty, 0)
				}
			}
		}
	}

	n := len(band)
	edgeLo := growSlice(sc.wEdgeLo, n)
	sc.wEdgeLo = edgeLo
	edgeHi := growSlice(sc.wEdgeHi, n)
	sc.wEdgeHi = edgeHi
	edgeB0 := growSlice(sc.wEdgeB0, n)
	sc.wEdgeB0 = edgeB0

	maxRight := growSlice(sc.wMaxRight, nb)
	for i := range maxRight {
		maxRight[i] = -1
	}
	sc.wMaxRight = maxRight
	sc.wBucketComp = growSlice(sc.wBucketComp, nb)
	sc.wCompRemap = growSlice(sc.wCompRemap, nb)
	comps := growSlice(sc.wComps, nb)
	sc.wComps = comps

	edgeK0, edgeK1 := sc.wEdgeK0, sc.wEdgeK1
	edgeNext, winHead := sc.wEdgeNext, sc.wWinHead
	winActive := sc.wWinActive[:0]
	candEdges := sc.wCandEdges[:0]
	slab := sc.uSlab[:0]

	defer func() {
		sc.wWinActive = winActive
		sc.wCandEdges = candEdges
		sc.uSlab = slab
	}()

	for wIdx := 0; wIdx < numWindows; wIdx++ {
		a := wIdx * winStrideY
		b := min(slabs, a+winStrideY)
		span := b - a

		keep := 0
		for _, ei := range winActive {
			if int(edgeK1[ei]) > a {
				winActive[keep] = ei
				keep++
			}
		}
		winActive = winActive[:keep]
		for ei := winHead[wIdx]; ei != -1; ei = edgeNext[ei] {
			if int(edgeK1[ei]) > a {
				winActive = append(winActive, ei)
			}
		}
		if len(winActive) == 0 {
			continue
		}

		candEdges = candEdges[:0]
		for _, ei := range winActive {
			ek0 := max(int(edgeK0[ei]), a)
			ek1 := min(int(edgeK1[ei]), b)
			e := &edges[band[ei].idx]
			xLo, xHi := winEdgeWindowEnvelope(e, ys, ek0, ek1)
			if !finite(xLo) || !finite(xHi) || xLo < -maxWinCoordExtent || xHi > maxWinCoordExtent {
				return rollback()
			}
			if xLo >= rMaxX {
				continue
			}
			b0 := max(0, winBucketIdx(xLo, ox, rMaxX, nb)-1)
			b1 := min(nb-1, winBucketIdx(xHi, ox, rMaxX, nb)+1)
			edgeLo[ei] = xLo
			edgeHi[ei] = xHi
			edgeB0[ei] = int32(b0)
			candEdges = append(candEdges, ei)
			if int32(b1) > maxRight[b0] {
				maxRight[b0] = int32(b1)
			}
		}
		if len(candEdges) == 0 {
			continue
		}

		nComps := sc.winGroupComponents(band, edges, candEdges, a, b, nb)
		compEdges := sc.wCompEdges

		var wInBuf [winStrideY]int
		wIn := wInBuf[:span]
		copy(wIn, slabIn[a:b])
		low, high := wIn[0], wIn[0]
		refreshBounds := func() {
			low, high = wIn[0], wIn[0]
			for s := 1; s < span; s++ {
				low = min(low, wIn[s])
				high = max(high, wIn[s])
			}
		}
		refreshBounds()

		for c := 0; c < nComps; c++ {
			cp := &comps[c]
			cEdges := compEdges[cp.start:cp.end]

			// Case A: winding strictly bounded away from zero throughout component.
			if low+cp.neg > 0 || high+cp.pos < 0 {
				if c+1 < nComps {
					if cp.allFull {
						for s := range wIn {
							wIn[s] += cp.netDir
						}
						low += cp.netDir
						high += cp.netDir
					} else {
						for _, ei := range cEdges {
							ek0 := max(int(edgeK0[ei]), a)
							ek1 := min(int(edgeK1[ei]), b)
							d := int(edges[band[ei].idx].dir)
							for s := ek0 - a; s < ek1-a; s++ {
								wIn[s] += d
							}
						}
						refreshBounds()
					}
				}
				continue
			}

			// Case B: single unclipped-in-Y edge with uniform incoming winding across window.
			if cp.allFull && cp.count == 1 && low == high {
				e := &edges[band[cEdges[0]].idx]
				d := int(e.dir)
				if step := boundaryStep(FillNonZero, wIn[0], d); step != 0 {
					fd := float64(step)
					for k := a; k < b; k++ {
						sa, sb := ys[k], ys[k+1]
						hs := sb - sa
						if hs <= 0 {
							continue
						}
						xt, xb := e.xAt(sa), e.xAt(sb)
						if xt >= rMaxX && xb >= rMaxX {
							continue
						}
						c0, c1 := addUnionAnalyticFP(rowDiff, ox, w, hs, xt, xb, fd)
						minDirty = min(minDirty, c0)
						maxDirty = max(maxDirty, c1)
					}
				}
				if c+1 < nComps {
					for s := range wIn {
						wIn[s] += d
					}
					low += d
					high += d
				}
				continue
			}

			// Case C: small potentially zero-crossing component via exact sub-slab sorting.
			for k := a; k < b; k++ {
				sa, sb := ys[k], ys[k+1]
				hs := sb - sa
				slab = slab[:0]
				dirSum := 0
				for _, ei := range cEdges {
					if int(edgeK0[ei]) <= k && k < int(edgeK1[ei]) {
						e := &edges[band[ei].idx]
						dirSum += int(e.dir)
						if hs > 0 {
							xt, xb := e.xAt(sa), e.xAt(sb)
							if xt >= rMaxX && xb >= rMaxX {
								continue
							}
							slab = append(slab, unionSlabEdge{xTop: xt, xBot: xb, dir: int(e.dir)})
						}
					}
				}
				if len(slab) > 0 {
					sortUnionSlab(slab)
					for p := 1; p < len(slab); p++ {
						if slab[p].xTop == slab[p-1].xTop && slab[p].xBot == slab[p-1].xBot {
							return rollback()
						}
					}
					_, minDirty, maxDirty = sc.rasterPresortedSlab(slab, rowDiff, ox, w, hs, wIn[k-a], minDirty, maxDirty)
				}
				wIn[k-a] += dirSum
			}
			if c+1 < nComps {
				refreshBounds()
			}
		}
	}

	sc.uYs = ys
	return nextWind, true, minDirty, maxDirty, true
}
