package paint

import (
	"cmp"
	"image"
	"math"
	"slices"
	"sync"
	"unsafe"

	"github.com/linuxsong/ambi/internal/scene"
)

const (
	// Fixed-point precision (2.30) for scanline coverage deltas keeps prefix-sum
	// accumulation drift-free across wide raster regions and uniform across
	// architectures (D1108).
	unionFPShift = 30
	unionFPOne   = int64(1) << unionFPShift
	unionFPHalf  = unionFPOne >> 1

	// Internal thresholds with boundary unit tests.
	unionSortCutoff      = 24
	unionGridThreshold   = 128
	unionMaxGridTiles    = 16384
	unionTileGridMinPts  = 32
	maxPooledGridEdges   = 65536
	maxPooledGridLinks   = 262144
	maxPreallocGridLinks = 1 << 20
)

var unionGrids = sync.Pool{New: func() any { return new(unionGrid) }}

func canPoolUnionGrid(g *unionGrid) bool {
	return g != nil && cap(g.edges) <= maxPooledGridEdges &&
		cap(g.gridEdge) <= maxPooledGridLinks && cap(g.gridNext) <= maxPooledGridLinks &&
		cap(g.colEvs) <= maxPooledGridLinks && cap(g.colNext) <= maxPooledGridLinks
}

func releaseUnionGrid(g *unionGrid) {
	if canPoolUnionGrid(g) {
		unionGrids.Put(g)
	}
}

type unionHybridEdge struct {
	x0, y0, x1, y1, dxdy float64
	dir                  int8
	badSlope             bool
}

func (e *unionHybridEdge) xAt(y float64) float64 {
	if y <= e.y0 {
		return e.x0
	}
	if y >= e.y1 {
		return e.x1
	}
	if e.badSlope {
		return interpClamped(e.y0, e.x0, e.y1, e.x1, y)
	}
	return e.x0 + float64((y-e.y0)*e.dxdy)
}

func polyFinite(poly []Pt) bool {
	for _, p := range poly {
		if !finite(p.X) || !finite(p.Y) {
			return false
		}
	}
	return true
}

func clampInt(v float64, lo, hi int) int {
	if !(v > float64(lo)) {
		return lo
	}
	if v >= float64(hi) {
		return hi
	}
	return int(v)
}

func interpClamped(p0, q0, p1, q1, p float64) float64 {
	if q0 == q1 || (p0 <= p1 && !(p > p0)) || (p0 > p1 && !(p < p0)) {
		return q0
	}
	if (p0 <= p1 && p >= p1) || (p0 > p1 && p <= p1) {
		return q1
	}
	dp, halfP := p1-p0, false
	if !finite(dp) {
		dp, halfP = float64(0.5*p1)-float64(0.5*p0), true
	}
	dq, halfQ := q1-q0, false
	if !finite(dq) {
		dq, halfQ = float64(0.5*q1)-float64(0.5*q0), true
	}
	scaleRatio := func(dx float64) float64 {
		if math.Abs(dq) <= math.Abs(dp) && math.Abs(dq) >= math.Abs(dx) {
			return float64(float64(dq/dp) * dx)
		}
		return float64(float64(dx/dp) * dq)
	}
	addStep := func(base, dx float64) float64 {
		if halfP == halfQ {
			return base + scaleRatio(dx)
		}
		if halfP {
			return base + scaleRatio(0.5*dx)
		}
		h := scaleRatio(dx)
		return (base + h) + h
	}
	var v float64
	if ((p0 < 0 && p1 > 0) || (p0 > 0 && p1 < 0)) && min(math.Abs(p0), math.Abs(p1))*1e-12 > max(1, math.Abs(p)) {
		pNear, qNear := p0, q0
		if math.Abs(p1) < math.Abs(p0) {
			pNear, qNear = p1, q1
		}
		v = addStep(addStep(qNear, -pNear), p)
	} else {
		pa, qa := p0, q0
		if math.Abs(p-p1) < math.Abs(p-p0) {
			pa, qa = p1, q1
		}
		v = addStep(qa, p-pa)
	}
	if math.IsNaN(v) {
		return q0
	}
	return max(min(q0, q1), min(max(q0, q1), v))
}

type unionActive struct {
	idx         int32
	hasInterior bool
	dir         int8
	xMin, xMax  float64
	xTop, xBot  float64
}

type unionSlabEdge struct {
	xTop, xBot float64
	dir        int
}

type unionCrossing struct {
	t     float64 // fraction of the slab height
	delta int     // change in winding immediately to the left of this edge
}

type unionLeftEvent struct {
	y     float64
	delta int
}

// unionGrid partitions a region into TileSize×TileSize cells once so both
// large Rasterize/Coverage fills and Tiles.rasterize scan only edges touching
// each cell.
type unionGrid struct {
	iox, ioy, w, h int
	cols, rows     int
	edges          []unionHybridEdge
	gridHeads      []int32
	gridNext       []int32
	gridEdge       []int32
	colHeads       []int32
	colNext        []int32
	colEvs         []unionLeftEvent
	tileBase       []int32
}

func (g *unionGrid) bytes() int {
	return cap(g.edges)*48 +
		(cap(g.gridHeads)+cap(g.gridNext)+cap(g.gridEdge)+cap(g.colHeads)+cap(g.colNext)+cap(g.tileBase))*4 +
		cap(g.colEvs)*16
}

// clipEdgeXToYBand returns the horizontal span [segMinX, segMaxX] of upward
// edge a->b (a.Y <= b.Y) clipped to the vertical band [oy, rMaxY].
func clipEdgeXToYBand(a, b Pt, oy, rMaxY float64) (float64, float64) {
	x0, x1 := a.X, b.X
	if a.Y < b.Y {
		if a.Y < oy {
			x0 = interpClamped(a.Y, a.X, b.Y, b.X, oy)
		}
		if b.Y > rMaxY {
			x1 = interpClamped(a.Y, a.X, b.Y, b.X, rMaxY)
		}
	}
	if x0 > x1 {
		return x1, x0
	}
	return x0, x1
}

func reserveGridSlice[T any](s *[]T, need, poolCap int) {
	cur := cap(*s)
	if need <= cur {
		*s = (*s)[:0]
		return
	}
	target := need
	if cur > 0 && need <= poolCap {
		if doubled := cur * 2; doubled > target {
			target = min(doubled, poolCap)
		}
	}
	*s = nil
	*s = make([]T, 0, target)
}

func estimateGridPolyCounts(poly []Pt, ox, oy, rMaxX, rMaxY float64, cols, rows int) (nEdges, nLinks, nColEvs int) {
	prev := poly[len(poly)-1]
	for _, cur := range poly {
		a, b := prev, cur
		prev = cur
		if a.Y > b.Y {
			a, b = b, a
		}
		if b.Y <= oy || a.Y >= rMaxY {
			continue
		}
		segMinX, segMaxX := clipEdgeXToYBand(a, b, oy, rMaxY)
		if segMinX >= rMaxX || segMaxX <= ox {
			continue
		}
		tc0 := clampInt(math.Ceil((segMinX-ox)/TileSize), 0, cols)
		tc1 := clampInt(math.Floor((segMaxX-ox)/TileSize), -1, cols-1)
		if tc1 >= tc0 {
			nColEvs = min(maxPreallocGridLinks, nColEvs+(tc1-tc0+1))
		}
		if a.Y == b.Y {
			continue
		}
		nEdges++
		tr0 := clampInt(math.Floor((max(a.Y, oy)-oy)/TileSize), 0, rows-1)
		tr1 := clampInt(math.Ceil((min(b.Y, rMaxY)-oy)/TileSize)-1, 0, rows-1)
		lc0 := clampInt(math.Floor((segMinX-ox)/TileSize), 0, cols-1)
		lc1 := clampInt(math.Ceil((segMaxX-ox)/TileSize)-1, 0, cols-1)
		span := max(0, tr1-tr0) + max(0, lc1-lc0) + 1
		nLinks = min(maxPreallocGridLinks, nLinks+span)
	}
	return nEdges, nLinks, nColEvs
}

func estimateGridCounts(s *Shape, ox, oy, rMaxX, rMaxY float64, cols, rows int) (nEdges, nLinks, nColEvs int) {
	if s == nil || cols <= 0 || rows <= 0 {
		return 0, 0, 0
	}
	for i := range s.Polygons() {
		poly := s.Polygon(i)
		if len(poly) < 3 || !polyFinite(poly) {
			continue
		}
		pe, pl, pc := estimateGridPolyCounts(poly, ox, oy, rMaxX, rMaxY, cols, rows)
		nEdges += pe
		nLinks = min(maxPreallocGridLinks, nLinks+pl)
		nColEvs = min(maxPreallocGridLinks, nColEvs+pc)
	}
	return nEdges, nLinks, nColEvs
}

func (g *unionGrid) resetHeaders(iox, ioy, w, h int) {
	cols := (w + TileSize - 1) / TileSize
	rows := (h + TileSize - 1) / TileSize
	nTiles := cols * rows
	g.iox, g.ioy, g.w, g.h = iox, ioy, w, h
	g.cols, g.rows = cols, rows

	if cap(g.gridHeads) < nTiles {
		g.gridHeads = nil
		g.gridHeads = make([]int32, nTiles)
	}
	g.gridHeads = g.gridHeads[:nTiles]
	for i := range g.gridHeads {
		g.gridHeads[i] = -1
	}
	if cap(g.colHeads) < nTiles {
		g.colHeads = nil
		g.colHeads = make([]int32, nTiles)
	}
	g.colHeads = g.colHeads[:nTiles]
	for i := range g.colHeads {
		g.colHeads[i] = -1
	}
	if cap(g.tileBase) < nTiles {
		g.tileBase = nil
		g.tileBase = make([]int32, nTiles)
	}
	g.tileBase = g.tileBase[:nTiles]
	clear(g.tileBase)
}

func (g *unionGrid) build(s *Shape, iox, ioy, w, h int) {
	g.resetHeaders(iox, ioy, w, h)
	if s == nil || len(s.Pts) == 0 {
		g.edges = g.edges[:0]
		g.gridNext = g.gridNext[:0]
		g.gridEdge = g.gridEdge[:0]
		g.colEvs = g.colEvs[:0]
		g.colNext = g.colNext[:0]
		return
	}
	ox, oy := float64(iox), float64(ioy)
	rMaxX, rMaxY := ox+float64(w), oy+float64(h)
	estEdges, estLinks, estColEvs := estimateGridCounts(s, ox, oy, rMaxX, rMaxY, g.cols, g.rows)
	reserveGridSlice(&g.edges, estEdges, maxPooledGridEdges)
	reserveGridSlice(&g.gridEdge, estLinks, maxPooledGridLinks)
	reserveGridSlice(&g.gridNext, estLinks, maxPooledGridLinks)
	reserveGridSlice(&g.colEvs, estColEvs, maxPooledGridLinks)
	reserveGridSlice(&g.colNext, estColEvs, maxPooledGridLinks)
	for i := range s.Polygons() {
		poly := s.Polygon(i)
		if len(poly) < 3 || !polyFinite(poly) {
			continue
		}
		g.addPolygon(poly, ox, oy, rMaxX, rMaxY)
	}
}

func (g *unionGrid) addPolygon(poly []Pt, ox, oy, rMaxX, rMaxY float64) {
	prev := poly[len(poly)-1]
	for _, cur := range poly {
		a, b := prev, cur
		origFromX := prev.X
		prev = cur
		// Orient upward edges cleanly before computing x-seam crossings so
		// colEvs and cell-local edge clipping evaluate the exact same division.
		dir := int8(1)
		if a.Y > b.Y {
			a, b, dir = b, a, -1
		}
		minX, maxX := a.X, b.X
		if minX > maxX {
			minX, maxX = maxX, minX
		}
		if maxX > ox && minX < rMaxX {
			g.addEdgeSeamCrossings(a, b, origFromX, minX, maxX, ox, oy, rMaxY)
		}
		if a.Y == b.Y || b.Y <= oy || a.Y >= rMaxY || minX >= rMaxX || maxX <= ox {
			continue
		}
		segMinX, segMaxX := clipEdgeXToYBand(a, b, oy, rMaxY)
		if segMinX >= rMaxX || segMaxX <= ox {
			continue
		}
		dxdy := (b.X - a.X) / (b.Y - a.Y)
		badSlope := !finite(dxdy) || !finite(b.Y-a.Y)
		eIdx := int32(len(g.edges))
		g.edges = append(g.edges, unionHybridEdge{x0: a.X, y0: a.Y, x1: b.X, y1: b.Y, dxdy: dxdy, dir: dir, badSlope: badSlope})
		g.bucketEdge(eIdx, ox, oy, rMaxX)
	}
}

func (g *unionGrid) addEdgeSeamCrossings(a, b Pt, origFromX, minX, maxX, ox, oy, rMaxY float64) {
	cols, rows := g.cols, g.rows
	tc0 := clampInt(math.Ceil((minX-ox)/TileSize), 0, cols)
	tc1 := clampInt(math.Floor((maxX-ox)/TileSize), -1, cols-1)
	colHeads := g.colHeads
	tileBase := g.tileBase
	for tc := tc0; tc <= tc1; tc++ {
		tx := float64(g.iox + tc*TileSize)
		if (a.X <= tx) == (b.X <= tx) {
			continue
		}
		delta := int32(1)
		if origFromX <= tx {
			delta = -1
		}
		yCross := interpClamped(a.X, a.Y, b.X, b.Y, tx)
		if yCross <= oy {
			for tr := range rows {
				tileBase[tr*cols+tc] += delta
			}
		} else if yCross < rMaxY {
			tr := clampInt(math.Floor((yCross-oy)/TileSize), 0, rows-1)
			tidx := tr*cols + tc
			evIdx := int32(len(g.colEvs))
			g.colEvs = append(g.colEvs, unionLeftEvent{y: yCross, delta: int(delta)})
			g.colNext = append(g.colNext, colHeads[tidx])
			colHeads[tidx] = evIdx
			for tr2 := tr + 1; tr2 < rows; tr2++ {
				tileBase[tr2*cols+tc] += delta
			}
		}
	}
}

func (g *unionGrid) bucketEdge(eIdx int32, ox, oy, rMaxX float64) {
	e := &g.edges[eIdx]
	cols, rows := g.cols, g.rows
	gridHeads := g.gridHeads
	tr0 := clampInt(math.Floor((e.y0-oy)/TileSize), 0, rows-1)
	tr1 := clampInt(math.Ceil((e.y1-oy)/TileSize)-1, 0, rows-1)
	for tr := tr0; tr <= tr1; tr++ {
		band0 := float64(g.ioy + tr*TileSize)
		band1 := float64(g.ioy + min(g.h, (tr+1)*TileSize))
		x0 := e.xAt(max(e.y0, band0))
		x1 := e.xAt(min(e.y1, band1))
		if x0 > x1 {
			x0, x1 = x1, x0
		}
		if x1 <= ox || x0 >= rMaxX {
			continue
		}
		tc0 := clampInt(math.Floor((x0-ox)/TileSize), 0, cols)
		tc1 := clampInt(math.Ceil((x1-ox)/TileSize)-1, -1, cols-1)
		if tc1 < tc0 && tc0 < cols && max(e.x0, e.x1) > ox+float64(tc0*TileSize) {
			tc1 = tc0
		}
		for tc := tc0; tc <= tc1; tc++ {
			tidx := tr*cols + tc
			gIdx := int32(len(g.gridEdge))
			g.gridEdge = append(g.gridEdge, eIdx)
			g.gridNext = append(g.gridNext, gridHeads[tidx])
			gridHeads[tidx] = gIdx
		}
	}
}

func sortUnionActive(a []unionActive) {
	sorted := true
	for i := 1; i < len(a); i++ {
		if a[i-1].xMin > a[i].xMin {
			sorted = false
			break
		}
	}
	if sorted {
		return
	}
	if len(a) <= unionSortCutoff {
		for i := 1; i < len(a); i++ {
			v := a[i]
			j := i - 1
			for j >= 0 && a[j].xMin > v.xMin {
				a[j+1] = a[j]
				j--
			}
			a[j+1] = v
		}
		return
	}
	slices.SortFunc(a, func(x, y unionActive) int { return cmp.Compare(x.xMin, y.xMin) })
}

func sortUnionSlab(a []unionSlabEdge) {
	if len(a) <= unionSortCutoff {
		for i := 1; i < len(a); i++ {
			v := a[i]
			j := i - 1
			for j >= 0 && (a[j].xTop > v.xTop || (a[j].xTop == v.xTop && a[j].xBot > v.xBot)) {
				a[j+1] = a[j]
				j--
			}
			a[j+1] = v
		}
		return
	}
	slices.SortFunc(a, func(a, b unionSlabEdge) int {
		if a.xTop < b.xTop {
			return -1
		}
		if a.xTop > b.xTop {
			return 1
		}
		return cmp.Compare(a.xBot, b.xBot)
	})
}

func sortUnionCross(a []unionCrossing) {
	if len(a) <= unionSortCutoff {
		for i := 1; i < len(a); i++ {
			v := a[i]
			j := i - 1
			for j >= 0 && a[j].t > v.t {
				a[j+1] = a[j]
				j--
			}
			a[j+1] = v
		}
		return
	}
	slices.SortFunc(a, func(a, b unionCrossing) int { return cmp.Compare(a.t, b.t) })
}

func unionFPRound(v float64) int64 { return int64(math.Round(v)) }

func addUnionAnalyticFP(rowDiff []int64, ox float64, w int, dy, x0, x1, dir float64) (int, int) {
	signedDy := dir * dy
	xLo, xHi := x0, x1
	if xLo > xHi {
		xLo, xHi = xHi, xLo
	}
	fw := ox + float64(w)
	if xHi <= ox {
		rowDiff[0] += unionFPRound(signedDy * float64(unionFPOne))
		return 0, 1
	}
	if xLo >= fw {
		return w + 1, -1
	}
	if xHi-xLo <= 1e-12 {
		xm := float64(0.5 * (xLo + xHi))
		if xm <= ox {
			rowDiff[0] += unionFPRound(signedDy * float64(unionFPOne))
			return 0, 1
		}
		if xm < fw {
			c := int(xm - ox)
			tot := unionFPRound(signedDy * float64(unionFPOne))
			area := unionFPRound(signedDy * (ox + float64(c+1) - xm) * float64(unionFPOne))
			rowDiff[c] += area
			rowDiff[c+1] += tot - area
			return c, min(w, c+1)
		}
		return w + 1, -1
	}
	if xLo >= ox && xHi <= fw {
		c := int(xLo - ox)
		if xHi <= ox+float64(c+1) {
			tot := unionFPRound(signedDy * float64(unionFPOne))
			mid := float64(0.5 * (xLo + xHi))
			area := unionFPRound(signedDy * (ox + float64(c+1) - mid) * float64(unionFPOne))
			rowDiff[c] += area
			rowDiff[c+1] += tot - area
			return c, min(w, c+1)
		}
	}
	signedDydx := signedDy / (xHi - xLo)
	cMin, cMax := w+1, -1
	cx0 := xLo
	if cx0 < ox {
		rowDiff[0] += unionFPRound(signedDydx * (ox - cx0) * float64(unionFPOne))
		cx0 = ox
		cMin, cMax = 0, 1
	}
	cx1 := min(xHi, fw)
	for c := int(cx0 - ox); ox+float64(c) < cx1 && c < w; c++ {
		fx0 := ox + float64(c)
		px0 := max(cx0, fx0)
		px1 := min(cx1, fx0+1)
		subDy := signedDydx * (px1 - px0)
		tot := unionFPRound(subDy * float64(unionFPOne))
		mid := float64(0.5 * (px0 + px1))
		area := unionFPRound(subDy * (fx0 + 1 - mid) * float64(unionFPOne))
		rowDiff[c] += area
		rowDiff[c+1] += tot - area
		if c < cMin {
			cMin = c
		}
		if c1 := min(w, c+1); c1 > cMax {
			cMax = c1
		}
	}
	return cMin, cMax
}

const minSimpleFillPts = 64

type monotonePoly struct {
	pts    []Pt
	xMin   float64
	xMax   float64
	yMin   float64
	yMax   float64
	lStart int
	lEnd   int
	stepsF int
	rStart int
	rEnd   int
	stepsB int
}

// monotoneTiles is a lightweight, read-only index of strictly X-disjoint,
// Y-separated X-monotone contours used by Tiles to rasterize individual tiles
// in a single O(log V + E_tile) pass without building a unionGrid.
type monotoneTiles struct {
	shape      *Shape
	polys      []monotonePoly
	inlinePoly [1]monotonePoly
	sign       int8
}

var monotoneTilePool = sync.Pool{New: func() any { return new(monotoneTiles) }}

func releaseMonotoneTiles(mt *monotoneTiles) {
	if mt == nil {
		return
	}
	mt.shape = nil
	mt.sign = 0
	clear(mt.polys)
	mt.polys = nil
	mt.inlinePoly[0] = monotonePoly{}
	monotoneTilePool.Put(mt)
}

func (mt *monotoneTiles) bytes() int {
	if mt == nil || mt.shape == nil {
		return 0
	}
	b := cap(mt.shape.Pts)*16 + cap(mt.shape.Ends)*8 + int(unsafe.Sizeof(monotoneTiles{}))
	if len(mt.polys) > len(mt.inlinePoly) {
		b += cap(mt.polys) * int(unsafe.Sizeof(monotonePoly{}))
	}
	return b
}

func eligibleMonotoneSimpleFill(s *Shape) bool {
	return s != nil && s.FillRule == FillNonZero && s.Polygons() > 0 && len(s.Pts) >= minSimpleFillPts
}

// scanMonotoneSimpleFill is the single-source classifier shared by
// classifyMonotoneSimpleFill and buildMonotoneTiles. When collect is false it
// never allocates; when collect is true, rejected single-contour or
// early-overlapping shapes still allocate 0 bytes.
func scanMonotoneSimpleFill(s *Shape, collect bool) (globalSign int8, first monotonePoly, extra []monotonePoly, nonDeg int, ok bool) {
	if !eligibleMonotoneSimpleFill(s) {
		return 0, monotonePoly{}, nil, 0, false
	}
	var prevMaxX float64
	hasPrev := false
	for i := range s.Polygons() {
		polySign, mp, polyOK := classifyPolygonMonotone(s.Polygon(i))
		if !polyOK || (hasPrev && mp.xMin <= prevMaxX) {
			return 0, monotonePoly{}, nil, 0, false
		}
		prevMaxX = mp.xMax
		hasPrev = true
		if polySign == 0 {
			continue
		}
		if globalSign != 0 && globalSign != polySign {
			return 0, monotonePoly{}, nil, 0, false
		}
		globalSign = polySign
		if !collect {
			nonDeg++
			continue
		}
		if nonDeg == 0 {
			first = mp
			nonDeg = 1
			continue
		}
		if extra == nil {
			extra = make([]monotonePoly, 0, s.Polygons())
			extra = append(extra, first)
		}
		extra = append(extra, mp)
		nonDeg++
	}
	if globalSign == 0 || nonDeg == 0 {
		return 0, monotonePoly{}, nil, 0, false
	}
	return globalSign, first, extra, nonDeg, true
}

// classifyMonotoneSimpleFill reports whether s is a non-zero fill made solely of
// one or more strictly X-disjoint, Y-separated X-monotone simple contours
// sharing one winding sign (+1 CCW, -1 CW), inspected purely on the unclipped
// shape.
func classifyMonotoneSimpleFill(s *Shape) (int8, bool) {
	sign, _, _, _, ok := scanMonotoneSimpleFill(s, false)
	return sign, ok
}

// buildMonotoneTiles builds a monotoneTiles index when s satisfies the exact
// same preconditions as classifyMonotoneSimpleFill, returning nil with zero
// heap allocations for rejected single-contour or early-overlapping shapes.
func buildMonotoneTiles(s *Shape) *monotoneTiles {
	sign, first, extra, nonDeg, ok := scanMonotoneSimpleFill(s, true)
	if !ok {
		return nil
	}
	mt, ok := monotoneTilePool.Get().(*monotoneTiles)
	if !ok {
		mt = &monotoneTiles{}
	}
	mt.shape = s
	mt.sign = sign
	if nonDeg == 1 {
		mt.inlinePoly[0] = first
		mt.polys = mt.inlinePoly[:1]
	} else {
		mt.polys = extra
	}
	return mt
}

func classifyPolygonMonotone(poly []Pt) (polySign int8, mp monotonePoly, ok bool) {
	m := len(poly)
	if m < 3 {
		return 0, monotonePoly{}, false
	}
	xMin, xMax := math.Inf(1), math.Inf(-1)
	for _, pt := range poly {
		if !finite(pt.X) || !finite(pt.Y) {
			return 0, monotonePoly{}, false
		}
		xMin = min(xMin, pt.X)
		xMax = max(xMax, pt.X)
	}
	if xMin == xMax {
		return 0, monotonePoly{xMin: xMin, xMax: xMax}, true
	}

	lStart := -1
	for k := range m {
		prev := (k + m - 1) % m
		if poly[k].X == xMin && poly[prev].X > xMin {
			lStart = k
			break
		}
	}
	if lStart < 0 {
		return 0, monotonePoly{}, false
	}

	lEnd, stepsL, lUp, lDown := stepVerticalCap(poly, lStart, xMin)
	rStart, stepsF, fMinY, fMaxY, okF := walkMonotoneChain(poly, lEnd, m-stepsL, 1, func(idx int) bool {
		return poly[idx].X == xMax
	})
	if !okF {
		return 0, monotonePoly{}, false
	}
	rEnd, stepsR, rUp, rDown := stepVerticalCap(poly, rStart, xMax)
	endB, stepsB, bMinY, bMaxY, okB := walkMonotoneChain(poly, rEnd, m-stepsL-stepsF-stepsR, -1, func(idx int) bool {
		return idx == lStart
	})
	if !okB || endB != lStart || stepsL+stepsF+stepsR+stepsB != m {
		return 0, monotonePoly{}, false
	}

	mp = monotonePoly{
		pts:    poly,
		xMin:   xMin,
		xMax:   xMax,
		yMin:   min(fMinY, bMinY),
		yMax:   max(fMaxY, bMaxY),
		lStart: lStart,
		lEnd:   lEnd,
		stepsF: stepsF,
		rStart: rStart,
		rEnd:   rEnd,
		stepsB: stepsB,
	}
	if fMaxY <= bMinY && fMinY < bMaxY {
		return -1, mp, lUp && rDown
	}
	if fMinY >= bMaxY && fMaxY > bMinY {
		return 1, mp, lDown && rUp
	}
	if fMinY == fMaxY && bMinY == bMaxY && fMinY == bMinY {
		return 0, monotonePoly{xMin: xMin, xMax: xMax}, true
	}
	return 0, monotonePoly{}, false
}

func monotonePolyIdx(base, step, m int) int {
	idx := base + step
	if idx >= m {
		idx -= m
	}
	return idx
}

// monotonePolyRange returns [p0, p1) of strictly X-disjoint polys intersecting (ox, rMaxX).
func monotonePolyRange(polys []monotonePoly, ox, rMaxX float64) (int, int) {
	n := len(polys)
	lo, hi := 0, n
	for lo < hi {
		mid := int(uint(lo+hi) >> 1)
		if polys[mid].xMax <= ox {
			lo = mid + 1
		} else {
			hi = mid
		}
	}
	p0 := lo
	lo, hi = p0, n
	for lo < hi {
		mid := int(uint(lo+hi) >> 1)
		if polys[mid].xMin < rMaxX {
			lo = mid + 1
		} else {
			hi = mid
		}
	}
	return p0, lo
}

// chainBounds locates the forward [jStart, jEnd) and backward [kStart, kEnd)
// edge step ranges of mp that intersect (ox, rMaxX). Caller guarantees
// mp.xMax > ox && mp.xMin < rMaxX.
func (mp *monotonePoly) chainBounds(ox, rMaxX float64) (jStart, jEnd, kStart, kEnd int) {
	pts, m := mp.pts, len(mp.pts)
	if ox > mp.xMin {
		lo, hi := 1, mp.stepsF
		for lo < hi {
			mid := int(uint(lo+hi) >> 1)
			if pts[monotonePolyIdx(mp.lEnd, mid, m)].X <= ox {
				lo = mid + 1
			} else {
				hi = mid
			}
		}
		jStart = lo - 1
	}
	if mp.xMax < rMaxX {
		jEnd = mp.stepsF
	} else {
		lo, hi := jStart+1, mp.stepsF
		for lo < hi {
			mid := int(uint(lo+hi) >> 1)
			if pts[monotonePolyIdx(mp.lEnd, mid, m)].X < rMaxX {
				lo = mid + 1
			} else {
				hi = mid
			}
		}
		jEnd = lo
	}

	if ox <= mp.xMin {
		kEnd = mp.stepsB
	} else {
		lo, hi := 1, mp.stepsB
		for lo < hi {
			mid := int(uint(lo+hi) >> 1)
			if pts[monotonePolyIdx(mp.rEnd, mid, m)].X > ox {
				lo = mid + 1
			} else {
				hi = mid
			}
		}
		kEnd = lo
	}
	if mp.xMax >= rMaxX {
		lo, hi := 1, kEnd
		for lo < hi {
			mid := int(uint(lo+hi) >> 1)
			if pts[monotonePolyIdx(mp.rEnd, mid, m)].X >= rMaxX {
				lo = mid + 1
			} else {
				hi = mid
			}
		}
		kStart = lo - 1
	}
	return jStart, jEnd, kStart, kEnd
}

func monotoneEdgeYAtX(a, b Pt, tx float64) float64 {
	if a.Y > b.Y {
		a, b = b, a
	}
	return interpClamped(a.X, a.Y, b.X, b.Y, tx)
}

func addMonotonePolyLeftBoundary(
	mp *monotonePoly, jStart, kEnd int, ox, oy, rMaxY float64, h int,
	leftFullDelta []int, leftFrac []int64,
) bool {
	if ox < mp.xMin {
		return false
	}
	pts, m := mp.pts, len(mp.pts)
	var y0, y1 float64
	if ox == mp.xMin {
		y0, y1 = pts[mp.lStart].Y, pts[mp.lEnd].Y
	} else {
		f0 := pts[monotonePolyIdx(mp.lEnd, jStart, m)]
		f1 := pts[monotonePolyIdx(mp.lEnd, jStart+1, m)]
		yOut := f0.Y
		if f0.X < ox {
			yOut = monotoneEdgeYAtX(f0, f1, ox)
		}
		b0 := pts[monotonePolyIdx(mp.rEnd, kEnd-1, m)]
		b1 := pts[monotonePolyIdx(mp.rEnd, kEnd, m)]
		yIn := b1.Y
		if b1.X < ox {
			yIn = monotoneEdgeYAtX(b0, b1, ox)
		}
		y0, y1 = yOut, yIn
	}
	if y0 > y1 {
		y0, y1 = y1, y0
	}
	if !(y0 < y1) {
		return false
	}
	return addMonotoneLeftSpan(leftFullDelta, leftFrac, oy, oy, rMaxY, h, y0, y1, 1)
}

func appendMonotoneTileEdge(
	a, b Pt, ox, oy, rMaxY float64, h int,
	edges []unionHybridEdge, next []int32, buckets []int32,
) ([]unionHybridEdge, []int32) {
	dir := int8(1)
	if a.Y > b.Y {
		a, b, dir = b, a, -1
	}
	if a.Y == b.Y || b.Y <= oy || a.Y >= rMaxY {
		return edges, next
	}
	dxdy := (b.X - a.X) / (b.Y - a.Y)
	badSlope := !finite(dxdy) || !finite(b.Y-a.Y)
	if a.X < ox || b.X < ox {
		yCross := interpClamped(a.X, a.Y, b.X, b.Y, ox)
		if a.X < ox {
			a = Pt{ox, yCross}
		} else {
			b = Pt{ox, yCross}
		}
		if !(a.Y < b.Y) || b.Y <= oy || a.Y >= rMaxY {
			return edges, next
		}
	}
	idx := int32(len(edges))
	edges = append(edges, unionHybridEdge{
		x0: a.X, y0: a.Y, x1: b.X, y1: b.Y,
		dxdy: dxdy, dir: dir, badSlope: badSlope,
	})
	row0 := clampInt(math.Floor(a.Y-oy), 0, h-1)
	for row0+1 < h && a.Y >= oy+float64(row0+1) {
		row0++
	}
	for row0 > 0 && a.Y < oy+float64(row0) {
		row0--
	}
	next = append(next, buckets[row0])
	buckets[row0] = idx
	return edges, next
}

func appendMonotoneTilePoly(
	mp *monotonePoly, ox, oy, rMaxX, rMaxY float64, h int,
	edges []unionHybridEdge, next []int32, buckets []int32, leftFullDelta []int, leftFrac []int64,
) ([]unionHybridEdge, []int32, bool) {
	jStart, jEnd, kStart, kEnd := mp.chainBounds(ox, rMaxX)
	hasLeft := addMonotonePolyLeftBoundary(mp, jStart, kEnd, ox, oy, rMaxY, h, leftFullDelta, leftFrac)
	pts, m := mp.pts, len(mp.pts)
	if ox < mp.xMin {
		edges, next = appendMonotoneTileEdge(pts[mp.lStart], pts[mp.lEnd], ox, oy, rMaxY, h, edges, next, buckets)
	}
	for j := jStart; j < jEnd; j++ {
		pA := pts[monotonePolyIdx(mp.lEnd, j, m)]
		pB := pts[monotonePolyIdx(mp.lEnd, j+1, m)]
		edges, next = appendMonotoneTileEdge(pA, pB, ox, oy, rMaxY, h, edges, next, buckets)
	}
	if mp.xMax < rMaxX {
		edges, next = appendMonotoneTileEdge(pts[mp.rStart], pts[mp.rEnd], ox, oy, rMaxY, h, edges, next, buckets)
	}
	for k := kStart; k < kEnd; k++ {
		pA := pts[monotonePolyIdx(mp.rEnd, k, m)]
		pB := pts[monotonePolyIdx(mp.rEnd, k+1, m)]
		edges, next = appendMonotoneTileEdge(pA, pB, ox, oy, rMaxY, h, edges, next, buckets)
	}
	return edges, next, hasLeft
}

// countMonotoneCellEdges returns an exact upper bound on edges appended by
// rasterMonotoneTile for tile [tx, tx+tw] x [ty, ty+th], capped at maxEdges.
func countMonotoneCellEdges(mt *monotoneTiles, tx, ty, tw, th, maxEdges int) int {
	ox, oy := float64(tx), float64(ty)
	rMaxX, rMaxY := ox+float64(tw), oy+float64(th)
	p0, p1 := monotonePolyRange(mt.polys, ox, rMaxX)
	nEdges := 0
	for p := p0; p < p1; p++ {
		mp := &mt.polys[p]
		if mp.yMax <= oy || mp.yMin >= rMaxY {
			continue
		}
		jStart, jEnd, kStart, kEnd := mp.chainBounds(ox, rMaxX)
		nEdges += (jEnd - jStart) + (kEnd - kStart)
		if ox < mp.xMin {
			nEdges++
		}
		if mp.xMax < rMaxX {
			nEdges++
		}
		if nEdges >= maxEdges {
			return nEdges
		}
	}
	return nEdges
}

// rasterMonotoneTile rasterizes a single tile directly from a read-only
// monotoneTiles index in O(log V + E_tile) time using stack row buffers and
// caller-owned scratch edge slices (concurrently safe across worker goroutines).
func (sc *scratch) rasterMonotoneTile(mt *monotoneTiles, tx, ty, tw, th int, dstPix []byte, dstStride int) {
	if tw <= 0 || th <= 0 {
		return
	}
	if cap(sc.uRowDiff) < tw+2 {
		sc.uRowDiff = make([]int64, tw+2)
	}
	clear(sc.uRowDiff[:tw+2])

	var buckets [TileSize]int32
	var leftFullDelta [TileSize + 1]int
	var leftFrac [TileSize]int64
	for y := range th {
		buckets[y] = -1
	}

	ox, oy := float64(tx), float64(ty)
	rMaxX, rMaxY := ox+float64(tw), oy+float64(th)
	edges := sc.uLocalEdges[:0]
	next := sc.uLocalNext[:0]
	hasLeft := false

	p0, p1 := monotonePolyRange(mt.polys, ox, rMaxX)
	for p := p0; p < p1; p++ {
		mp := &mt.polys[p]
		if mp.yMax <= oy || mp.yMin >= rMaxY {
			continue
		}
		var polyLeft bool
		edges, next, polyLeft = appendMonotoneTilePoly(
			mp, ox, oy, rMaxX, rMaxY, th,
			edges, next, buckets[:th], leftFullDelta[:th+1], leftFrac[:th],
		)
		if polyLeft {
			hasLeft = true
		}
	}
	sc.uLocalEdges, sc.uLocalNext = edges, next
	if len(edges) == 0 && !hasLeft {
		clearAlphaRect(dstPix, dstStride, tw, th)
		return
	}
	sc.rasterMonotoneRows(edges, next, buckets[:th], leftFullDelta[:th+1], leftFrac[:th], tx, ty, tw, th, mt.sign, dstPix, dstStride)
}

func stepVerticalCap(poly []Pt, start int, targetX float64) (end, steps int, monoUp, monoDown bool) {
	m := len(poly)
	cur := start
	monoUp, monoDown = true, true
	for steps < m {
		nxt := (cur + 1) % m
		if poly[nxt].X != targetX {
			break
		}
		if poly[nxt].Y > poly[cur].Y {
			monoUp = false
		}
		if poly[nxt].Y < poly[cur].Y {
			monoDown = false
		}
		cur = nxt
		steps++
	}
	return cur, steps, monoUp, monoDown
}

func walkMonotoneChain(poly []Pt, start, stepBudget, dirX int, stop func(int) bool) (end, steps int, minY, maxY float64, ok bool) {
	m := len(poly)
	cur := start
	minY, maxY = poly[cur].Y, poly[cur].Y
	sameXDir := 0
	for !stop(cur) {
		if steps >= stepBudget {
			return 0, 0, 0, 0, false
		}
		nxt := (cur + 1) % m
		dx := poly[nxt].X - poly[cur].X
		if (dirX > 0 && dx < 0) || (dirX < 0 && dx > 0) {
			return 0, 0, 0, 0, false
		}
		var vertOK bool
		sameXDir, vertOK = advanceSameXMonotone(dx, poly[cur].Y, poly[nxt].Y, sameXDir)
		if !vertOK {
			return 0, 0, 0, 0, false
		}
		cur = nxt
		minY = min(minY, poly[cur].Y)
		maxY = max(maxY, poly[cur].Y)
		steps++
	}
	return cur, steps, minY, maxY, true
}

func advanceSameXMonotone(dx, curY, nxtY float64, sameXDir int) (int, bool) {
	if dx != 0 {
		return 0, true
	}
	dy := nxtY - curY
	if dy > 0 {
		return 1, sameXDir >= 0
	}
	if dy < 0 {
		return -1, sameXDir <= 0
	}
	return sameXDir, true
}

// coverageNonZero dispatches to either the one-pass O(E) monotone fill fast
// path, direct single-region rasterization, or the 64x64 spatial grid according
// to unionGridThreshold.
func (sc *scratch) coverageNonZero(s *Shape, boxes []box, iox, ioy, w, h int) *image.Alpha {
	mask := &sc.mask
	n := w * h
	if cap(mask.Pix) < n {
		mask.Pix = make([]byte, n)
	}
	mask.Pix, mask.Stride, mask.Rect = mask.Pix[:n], w, image.Rect(0, 0, w, h)
	if sign, ok := classifyMonotoneSimpleFill(s); ok {
		sc.fillMonotoneSimple(s, boxes, iox, ioy, w, h, sign, mask.Pix, mask.Stride)
		return mask
	}
	if w > unionGridThreshold || h > unionGridThreshold {
		sc.fillUnionGrid(s, image.Rect(iox, ioy, iox+w, ioy+h), mask, nil, scene.Color{})
	} else {
		sc.fillUnionSingle(s, boxes, iox, ioy, w, h, mask.Pix, mask.Stride)
	}
	return mask
}

// fillMonotoneSimple rasterizes a non-overlapping X-monotone simple contour
// fill in a single O(E + H) pass without slab splitting or sorting.
func (sc *scratch) fillMonotoneSimple(s *Shape, boxes []box, iox, ioy, w, h int, sign int8, dstPix []byte, dstStride int) {
	if w <= 0 || h <= 0 {
		return
	}
	if cap(sc.uRowDiff) < w+2 {
		sc.uRowDiff = make([]int64, w+2)
	}
	clear(sc.uRowDiff[:w+2])

	if cap(sc.uBuckets) < h {
		sc.uBuckets = make([]int32, h)
	}
	buckets := sc.uBuckets[:h]
	for i := range buckets {
		buckets[i] = -1
	}

	if cap(sc.wLeftDelta) < h+1 {
		sc.wLeftDelta = make([]int, h+1)
	}
	leftFullDelta := sc.wLeftDelta[:h+1]
	clear(leftFullDelta)

	if cap(sc.wSnapDiff) < h {
		sc.wSnapDiff = make([]int64, h)
	}
	leftFrac := sc.wSnapDiff[:h]
	clear(leftFrac)

	edges, next, hasLeft := sc.collectMonotoneEdges(s, boxes, iox, ioy, w, h, sign, buckets, leftFullDelta, leftFrac)
	sc.uEdges, sc.uNext = edges, next
	if len(edges) == 0 && !hasLeft {
		clearAlphaRect(dstPix, dstStride, w, h)
		return
	}
	sc.rasterMonotoneRows(edges, next, buckets, leftFullDelta, leftFrac, iox, ioy, w, h, sign, dstPix, dstStride)
}

func clearAlphaRect(pix []byte, stride, w, h int) {
	if stride == w {
		clear(pix[:h*w])
		return
	}
	for y := range h {
		clear(pix[y*stride : y*stride+w])
	}
}

func addMonotoneLeftSpan(leftFullDelta []int, leftFrac []int64, oy, rMinY, rMaxY float64, h int, y0, y1 float64, wEdge int) bool {
	ya := max(y0, rMinY)
	yb := min(y1, rMaxY)
	if !(ya < yb) {
		return false
	}
	r0 := clampInt(math.Floor(ya-oy), 0, h-1)
	r1 := clampInt(math.Floor(yb-oy), 0, h-1)
	if r0 == r1 {
		leftFrac[r0] += unionFPRound(float64(wEdge) * (yb - ya) * float64(unionFPOne))
		return true
	}
	midStart := r0
	if ya > oy+float64(r0) {
		dy0 := oy + float64(r0+1) - ya
		leftFrac[r0] += unionFPRound(float64(wEdge) * dy0 * float64(unionFPOne))
		midStart = r0 + 1
	}
	midEnd := r1
	dy1 := yb - (oy + float64(r1))
	if dy1 == 1.0 && r1 == h-1 {
		midEnd = h
	} else if dy1 > 0 {
		leftFrac[r1] += unionFPRound(float64(wEdge) * dy1 * float64(unionFPOne))
	}
	if midStart < midEnd {
		leftFullDelta[midStart] += wEdge
		leftFullDelta[midEnd] -= wEdge
	}
	return true
}

func clipMonotoneEdgeLeft(a, b Pt, wEdge int, ox, oy, rMinY, rMaxY float64, h int, leftFullDelta []int, leftFrac []int64) (na, nb Pt, anyLeft, keep bool) {
	if a.X <= ox && b.X <= ox {
		anyLeft = addMonotoneLeftSpan(leftFullDelta, leftFrac, oy, rMinY, rMaxY, h, a.Y, b.Y, wEdge)
		return Pt{}, Pt{}, anyLeft, false
	}
	if a.X >= ox && b.X >= ox {
		return a, b, false, true
	}
	yCross := interpClamped(a.X, a.Y, b.X, b.Y, ox)
	if a.X < ox {
		anyLeft = addMonotoneLeftSpan(leftFullDelta, leftFrac, oy, rMinY, rMaxY, h, a.Y, yCross, wEdge)
		a = Pt{ox, yCross}
	} else {
		anyLeft = addMonotoneLeftSpan(leftFullDelta, leftFrac, oy, rMinY, rMaxY, h, yCross, b.Y, wEdge)
		b = Pt{ox, yCross}
	}
	return a, b, anyLeft, a.Y < b.Y && b.Y > rMinY && a.Y < rMaxY
}

func clipMonotoneEdgeRight(a, b Pt, rMaxX, rMinY, rMaxY float64) (na, nb Pt, keep bool) {
	if max(a.X, b.X) <= rMaxX {
		return a, b, true
	}
	yRight := interpClamped(a.X, a.Y, b.X, b.Y, rMaxX)
	if a.X > rMaxX {
		a = Pt{rMaxX, yRight}
	} else {
		b = Pt{rMaxX, yRight}
	}
	return a, b, a.Y < b.Y && b.Y > rMinY && a.Y < rMaxY
}

func (sc *scratch) collectMonotoneEdges(
	s *Shape, boxes []box, iox, ioy, w, h int, sign int8,
	buckets []int32, leftFullDelta []int, leftFrac []int64,
) ([]unionHybridEdge, []int32, bool) {
	ox, oy := float64(iox), float64(ioy)
	rMinY, rMaxY := oy, oy+float64(h)
	rMaxX := ox + float64(w)
	edges := sc.uEdges[:0]
	next := sc.uNext[:0]
	hasLeft := false
	for i := range s.Polygons() {
		if boxes != nil {
			b := boxes[i]
			if b.x0 > rMaxX+1 || b.x1 < ox-1 || b.y1 < rMinY-1 || b.y0 > rMaxY+1 {
				continue
			}
		}
		var polyLeft bool
		edges, next, polyLeft = appendMonotonePolyEdges(
			s.Polygon(i), sign, ox, oy, rMinY, rMaxY, rMaxX, h,
			edges, next, buckets, leftFullDelta, leftFrac,
		)
		if polyLeft {
			hasLeft = true
		}
	}
	return edges, next, hasLeft
}

func appendMonotonePolyEdges(
	poly []Pt, sign int8, ox, oy, rMinY, rMaxY, rMaxX float64, h int,
	edges []unionHybridEdge, next []int32, buckets []int32, leftFullDelta []int, leftFrac []int64,
) ([]unionHybridEdge, []int32, bool) {
	hasLeft := false
	prev := poly[len(poly)-1]
	for _, cur := range poly {
		a, b := prev, cur
		prev = cur
		dir := int8(1)
		if a.Y > b.Y {
			a, b, dir = b, a, -1
		}
		if a.Y == b.Y || b.Y <= rMinY || a.Y >= rMaxY {
			continue
		}
		dxdy := (b.X - a.X) / (b.Y - a.Y)
		badSlope := !finite(dxdy) || !finite(b.Y-a.Y)
		wEdge := int(sign) * int(dir)
		var anyLeft, keep bool
		a, b, anyLeft, keep = clipMonotoneEdgeLeft(a, b, wEdge, ox, oy, rMinY, rMaxY, h, leftFullDelta, leftFrac)
		if anyLeft {
			hasLeft = true
		}
		if !keep || min(a.X, b.X) >= rMaxX {
			continue
		}
		a, b, keep = clipMonotoneEdgeRight(a, b, rMaxX, rMinY, rMaxY)
		if !keep {
			continue
		}
		idx := int32(len(edges))
		edges = append(edges, unionHybridEdge{
			x0: a.X, y0: a.Y, x1: b.X, y1: b.Y,
			dxdy: dxdy, dir: dir, badSlope: badSlope,
		})
		row0 := clampInt(math.Floor(a.Y-oy), 0, h-1)
		for row0+1 < h && a.Y >= oy+float64(row0+1) {
			row0++
		}
		for row0 > 0 && a.Y < oy+float64(row0) {
			row0--
		}
		next = append(next, buckets[row0])
		buckets[row0] = idx
	}
	return edges, next, hasLeft
}

func emitMonotoneSegment(rowDiff []int64, ox float64, w int, dy, xt, xb, weight float64, minDirty, maxDirty int) (int, int) {
	c0, c1 := addUnionAnalyticFP(rowDiff, ox, w, dy, xt, xb, weight)
	if c0 < minDirty {
		minDirty = c0
	}
	if c1 > maxDirty {
		maxDirty = c1
	}
	return minDirty, maxDirty
}

func (sc *scratch) rasterMonotoneRows(
	edges []unionHybridEdge, next []int32, buckets []int32,
	leftFullDelta []int, leftFrac []int64,
	iox, ioy, w, h int, sign int8, dstPix []byte, dstStride int,
) {
	ox := float64(iox)
	rowDiff := sc.uRowDiff[:w+2]
	active := sc.uActive[:0]
	leftWind := 0

	for y := range h {
		leftWind += leftFullDelta[y]
		leftFP := int64(leftWind)*unionFPOne + leftFrac[y]
		fy := float64(ioy + y)
		fy1 := fy + 1
		minDirty, maxDirty := w+1, -1
		if leftFP != 0 {
			rowDiff[0] += leftFP
			minDirty = 0
			maxDirty = 0
		}

		keep := 0
		for i := range active {
			act := active[i]
			e := &edges[act.idx]
			if e.y1 <= fy {
				continue
			}
			yb := min(e.y1, fy1)
			xt := act.xBot
			var xb float64
			if e.y1 <= fy1 {
				xb = e.x1
			} else if e.badSlope {
				xb = interpClamped(e.y0, e.x0, e.y1, e.x1, fy1)
			} else {
				xb = e.x0 + float64((fy1-e.y0)*e.dxdy)
			}
			minDirty, maxDirty = emitMonotoneSegment(rowDiff, ox, w, yb-fy, xt, xb, float64(int(sign)*int(e.dir)), minDirty, maxDirty)
			if e.y1 > fy1 {
				act.xBot = xb
				active[keep] = act
				keep++
			}
		}
		active = active[:keep]

		for idx := buckets[y]; idx != -1; idx = next[idx] {
			e := &edges[idx]
			if e.y1 <= fy {
				continue
			}
			ya := max(e.y0, fy)
			yb := min(e.y1, fy1)
			if !(ya < yb) {
				continue
			}
			xt := e.x0
			if e.y0 <= fy {
				xt = e.xAt(fy)
			}
			xb := e.x1
			if e.y1 >= fy1 {
				xb = e.xAt(fy1)
			}
			minDirty, maxDirty = emitMonotoneSegment(rowDiff, ox, w, yb-ya, xt, xb, float64(int(sign)*int(e.dir)), minDirty, maxDirty)
			if e.y1 > fy1 {
				active = append(active, unionActive{idx: idx, xBot: xb})
			}
		}

		dst := dstPix[y*dstStride : y*dstStride+w]
		flushUnionRow(dst, rowDiff, w, minDirty, maxDirty)
	}
	sc.uActive = active
}

// rasterizeSolidUnion writes a non-clipped solid-color non-zero shape directly
// to dst, skipping intermediate mask allocation for large regions.
func (sc *scratch) rasterizeSolidUnion(s *Shape, r image.Rectangle, dst *image.RGBA, col scene.Color) bool {
	w, h := r.Dx(), r.Dy()
	if w <= unionGridThreshold && h <= unionGridThreshold {
		return false
	}
	sc.fillUnionGrid(s, r, nil, dst, col)
	return true
}

func (sc *scratch) fillUnionSingle(s *Shape, boxes []box, iox, ioy, w, h int, dstPix []byte, dstStride int) {
	ox, oy := float64(iox), float64(ioy)
	if cap(sc.uRowDiff) < w+2 {
		sc.uRowDiff = make([]int64, w+2)
	}
	clear(sc.uRowDiff[:w+2])

	if cap(sc.uBuckets) < h {
		sc.uBuckets = make([]int32, h)
	}
	buckets := sc.uBuckets[:h]
	for i := range buckets {
		buckets[i] = -1
	}
	if cap(sc.uLeftBuckets) < h {
		sc.uLeftBuckets = make([]int32, h)
	}
	leftBuckets := sc.uLeftBuckets[:h]
	for i := range leftBuckets {
		leftBuckets[i] = -1
	}

	edges := sc.uEdges[:0]
	next := sc.uNext[:0]
	leftEvents := sc.uLeftEvents[:0]
	leftNext := sc.uLeftNext[:0]

	rMinY, rMaxY := oy, oy+float64(h)
	rMaxX := ox + float64(w)
	leftWind := 0

	if s != nil {
		for i := range s.Polygons() {
			if boxes != nil {
				if b := boxes[i]; b.x0 > rMaxX+1 || b.y1 < rMinY-1 || b.y0 > rMaxY+1 {
					continue
				}
			}
			poly := s.Polygon(i)
			if len(poly) < 3 || !polyFinite(poly) {
				continue
			}
			prev := poly[len(poly)-1]
			for _, cur := range poly {
				a, b := prev, cur
				origFromX := prev.X
				prev = cur
				dir := int8(1)
				if a.Y > b.Y {
					a, b, dir = b, a, -1
				}
				if b.Y <= rMinY {
					if (a.X <= ox) != (b.X <= ox) {
						if origFromX <= ox {
							leftWind--
						} else {
							leftWind++
						}
					}
					continue
				}
				if a.Y >= rMaxY {
					continue
				}
				hasCrossX := (a.X <= ox) != (b.X <= ox)
				var yCross float64
				if hasCrossX {
					delta := 1
					if origFromX <= ox {
						delta = -1
					}
					yCross = interpClamped(a.X, a.Y, b.X, b.Y, ox)
					if yCross <= rMinY {
						leftWind += delta
					} else if yCross < rMaxY {
						row := clampInt(math.Floor(yCross-oy), 0, h-1)
						idx := int32(len(leftEvents))
						leftEvents = append(leftEvents, unionLeftEvent{y: yCross, delta: delta})
						leftNext = append(leftNext, leftBuckets[row])
						leftBuckets[row] = idx
					}
				}
				if a.Y == b.Y || max(a.X, b.X) <= ox || min(a.X, b.X) >= rMaxX {
					continue
				}
				dxdy := (b.X - a.X) / (b.Y - a.Y)
				badSlope := !finite(dxdy) || !finite(b.Y-a.Y)
				if a.X < ox || b.X < ox {
					if a.X < ox {
						a = Pt{ox, yCross}
					} else {
						b = Pt{ox, yCross}
					}
					if !(a.Y < b.Y) {
						continue
					}
				}
				idx := int32(len(edges))
				edges = append(edges, unionHybridEdge{x0: a.X, y0: a.Y, x1: b.X, y1: b.Y, dxdy: dxdy, dir: dir, badSlope: badSlope})
				row0 := clampInt(math.Floor(a.Y-oy), 0, h-1)
				next = append(next, buckets[row0])
				buckets[row0] = idx
			}
		}
	}
	sc.uEdges, sc.uNext = edges, next
	sc.uLeftEvents, sc.uLeftNext = leftEvents, leftNext

	if len(edges) == 0 && len(leftEvents) == 0 {
		for y := range h {
			row := dstPix[y*dstStride : y*dstStride+w]
			if leftWind != 0 {
				for x := range row {
					row[x] = 255
				}
			} else {
				clear(row)
			}
		}
		return
	}
	sc.rasterUnionRows(edges, next, buckets, leftEvents, leftNext, leftBuckets, leftWind, iox, ioy, w, h, dstPix, dstStride)
}

func (sc *scratch) fillUnionGrid(s *Shape, r image.Rectangle, mask *image.Alpha, solidDst *image.RGBA, col scene.Color) {
	var pr, pg, pb, pa uint32
	if solidDst != nil {
		a := max(0, min(1, col.A))
		pr, pg, pb, pa = to8(col.R*a), to8(col.G*a), to8(col.B*a), to8(a)
		if pa == 0 {
			return
		}
	}
	w, h := r.Dx(), r.Dy()
	sc.uGrid.build(s, r.Min.X, r.Min.Y, w, h)
	if cap(sc.uRowDiff) < TileSize+2 {
		sc.uRowDiff = make([]int64, TileSize+2)
	}
	clear(sc.uRowDiff[:TileSize+2])

	var tileBuf [TileSize * TileSize]byte
	for tr := range sc.uGrid.rows {
		th := min(TileSize, h-tr*TileSize)
		for tc := range sc.uGrid.cols {
			tw := min(TileSize, w-tc*TileSize)
			tidx := tr*sc.uGrid.cols + tc
			baseWind := int(sc.uGrid.tileBase[tidx])
			gh, ch := sc.uGrid.gridHeads[tidx], sc.uGrid.colHeads[tidx]
			cellX0, cellY0 := tc*TileSize, tr*TileSize
			if gh == -1 && ch == -1 {
				if solidDst != nil {
					if baseWind != 0 {
						fillSolidTile(solidDst, cellX0, cellY0, tw, th, pr, pg, pb, pa)
					}
				} else {
					fillConstMaskTile(mask.Pix, mask.Stride, cellX0, cellY0, tw, th, baseWind != 0)
				}
				continue
			}
			if solidDst != nil {
				sc.rasterUnionGridCell(&sc.uGrid, tc, tr, tw, th, tileBuf[:], tw)
				shadeSolidTile(solidDst, cellX0, cellY0, tw, th, tileBuf[:], tw, pr, pg, pb, pa)
			} else {
				sc.rasterUnionGridCell(&sc.uGrid, tc, tr, tw, th, mask.Pix[cellY0*mask.Stride+cellX0:], mask.Stride)
			}
		}
	}
}

func fillConstMaskTile(pix []byte, stride, x0, y0, tw, th int, inside bool) {
	off := y0*stride + x0
	if !inside {
		for y := range th {
			clear(pix[off+y*stride : off+y*stride+tw])
		}
		return
	}
	for y := range th {
		row := pix[off+y*stride : off+y*stride+tw]
		for x := range row {
			row[x] = 255
		}
	}
}

func fillSolidTile(dst *image.RGBA, x0, y0, tw, th int, pr, pg, pb, pa uint32) {
	dp := dst.Pix
	r, g, b, a := uint8(pr), uint8(pg), uint8(pb), uint8(pa)
	for y := range th {
		rowOff := (y0+y)*dst.Stride + x0*4
		for x := range tw {
			j := rowOff + x*4
			dp[j], dp[j+1], dp[j+2], dp[j+3] = r, g, b, a
		}
	}
}

func shadeSolidTile(dst *image.RGBA, x0, y0, tw, th int, buf []byte, bufStride int, pr, pg, pb, pa uint32) {
	dp := dst.Pix
	r, g, b, a := uint8(pr), uint8(pg), uint8(pb), uint8(pa)
	for y := range th {
		mp := buf[y*bufStride : y*bufStride+tw]
		rowOff := (y0+y)*dst.Stride + x0*4
		for x := range tw {
			switch m := mp[x]; m {
			case 0:
			case 255:
				j := rowOff + x*4
				dp[j], dp[j+1], dp[j+2], dp[j+3] = r, g, b, a
			default:
				j, mv := rowOff+x*4, uint32(m)
				dp[j] = uint8((pr*mv + 127) / 255)
				dp[j+1] = uint8((pg*mv + 127) / 255)
				dp[j+2] = uint8((pb*mv + 127) / 255)
				dp[j+3] = uint8((pa*mv + 127) / 255)
			}
		}
	}
}

func (sc *scratch) rasterUnionGridCell(g *unionGrid, tc, tr, tw, th int, dstPix []byte, dstStride int) {
	tidx := tr*g.cols + tc
	baseWind := int(g.tileBase[tidx])
	gh, ch := g.gridHeads[tidx], g.colHeads[tidx]
	if gh == -1 && ch == -1 {
		fillConstMaskTile(dstPix, dstStride, 0, 0, tw, th, baseWind != 0)
		return
	}
	if cap(sc.uRowDiff) < tw+2 {
		sc.uRowDiff = make([]int64, tw+2)
	}
	clear(sc.uRowDiff[:tw+2])

	var localBuckets [TileSize]int32
	var localLeftBuckets [TileSize]int32
	for k := range th {
		localBuckets[k] = -1
		localLeftBuckets[k] = -1
	}
	localEdges := sc.uLocalEdges[:0]
	localNext := sc.uLocalNext[:0]
	localEvs := sc.uLocalEvs[:0]
	localEvNext := sc.uLocalEvNext[:0]

	tx, ty := g.iox+tc*TileSize, g.ioy+tr*TileSize
	txf, tyf, tyMaxf := float64(tx), float64(ty), float64(ty+th)

	for c := ch; c != -1; c = g.colNext[c] {
		ev := g.colEvs[c]
		row := clampInt(math.Floor(ev.y-tyf), 0, th-1)
		idx := int32(len(localEvs))
		localEvs = append(localEvs, ev)
		localEvNext = append(localEvNext, localLeftBuckets[row])
		localLeftBuckets[row] = idx
	}
	for gp := gh; gp != -1; gp = g.gridNext[gp] {
		e := g.edges[g.gridEdge[gp]]
		if e.y1 <= tyf || e.y0 >= tyMaxf || max(e.x0, e.x1) <= txf || min(e.x0, e.x1) >= txf+float64(tw) {
			continue
		}
		if (e.x0 < txf && e.x1 > txf) || (e.x1 < txf && e.x0 > txf) {
			yc := interpClamped(e.x0, e.y0, e.x1, e.y1, txf)
			if e.x0 < txf {
				e.x0, e.y0 = txf, yc
			} else {
				e.x1, e.y1 = txf, yc
			}
			if !(e.y0 < e.y1) || e.y1 <= tyf || e.y0 >= tyMaxf {
				continue
			}
		}
		idx := int32(len(localEdges))
		localEdges = append(localEdges, e)
		row0 := clampInt(math.Floor(e.y0-tyf), 0, th-1)
		localNext = append(localNext, localBuckets[row0])
		localBuckets[row0] = idx
	}

	sc.rasterUnionRows(localEdges, localNext, localBuckets[:th], localEvs, localEvNext, localLeftBuckets[:th], baseWind, tx, ty, tw, th, dstPix, dstStride)
	sc.uLocalEdges = localEdges
	sc.uLocalNext = localNext
	sc.uLocalEvs = localEvs
	sc.uLocalEvNext = localEvNext
}

func (sc *scratch) rasterUnionRows(
	edges []unionHybridEdge, next []int32, buckets []int32,
	leftEvents []unionLeftEvent, leftNext []int32, leftBuckets []int32,
	leftWind, iox, ioy, w, h int,
	dstPix []byte, dstStride int,
) {
	ox := float64(iox)
	rMaxX := ox + float64(w)
	rowDiff := sc.uRowDiff[:w+2]
	active := sc.uActive[:0]
	rowEvents := sc.uRowEvents[:0]

	for y := range h {
		fy := float64(ioy + y)
		fy1 := fy + 1

		keep := 0
		for i := range active {
			act := active[i]
			e := &edges[act.idx]
			if e.y1 <= fy {
				continue
			}
			xt := act.xBot
			var xb float64
			hi := false
			if e.y1 < fy1 {
				xb = e.x1
				hi = true
			} else if e.badSlope {
				xb = interpClamped(e.y0, e.x0, e.y1, e.x1, fy1)
			} else {
				xb = e.x0 + float64((fy1-e.y0)*e.dxdy)
			}
			xMin, xMax := xt, xb
			if xMin > xMax {
				xMin, xMax = xMax, xMin
			}
			act.xMin, act.xMax = xMin, xMax
			act.xTop, act.xBot = xt, xb
			act.hasInterior = hi
			active[keep] = act
			keep++
		}
		active = active[:keep]

		for idx := buckets[y]; idx != -1; idx = next[idx] {
			e := &edges[idx]
			if e.y1 <= fy {
				continue
			}
			var xt, xb float64
			hi := false
			if e.y0 > fy {
				xt = e.x0
				hi = true
			} else {
				xt = e.xAt(fy)
			}
			if e.y1 < fy1 {
				xb = e.x1
				hi = true
			} else {
				xb = e.xAt(fy1)
			}
			xMin, xMax := xt, xb
			if xMin > xMax {
				xMin, xMax = xMax, xMin
			}
			active = append(active, unionActive{
				idx: idx, hasInterior: hi, dir: e.dir,
				xMin: xMin, xMax: xMax, xTop: xt, xBot: xb,
			})
		}

		rowEvents = rowEvents[:0]
		for idx := leftBuckets[y]; idx != -1; idx = leftNext[idx] {
			rowEvents = append(rowEvents, leftEvents[idx])
		}

		dst := dstPix[y*dstStride : y*dstStride+w]
		if len(active) == 0 && len(rowEvents) == 0 {
			if leftWind != 0 {
				for x := range dst {
					dst[x] = 255
				}
			} else {
				clear(dst)
			}
			continue
		}

		leftEndWind := leftWind
		for _, ev := range rowEvents {
			leftEndWind += ev.delta
		}

		if len(active) == 0 {
			sc.rasterUnionLeftOnlyRow(rowEvents, leftWind, fy, fy1, dst)
			leftWind = leftEndWind
			continue
		}

		sortUnionActive(active)
		minDirty, maxDirty := w+1, -1
		windIn := leftWind
		leftHasInterior := len(rowEvents) > 0
		if windIn != 0 && !leftHasInterior {
			rowDiff[0] += unionFPOne
			minDirty = 0
			maxDirty = max(maxDirty, 0)
		}

		b0 := 0
		prefixMaxX := active[0].xMax
		bandHasInterior := active[0].hasInterior
		for i := range active {
			if active[i].xMax > prefixMaxX {
				prefixMaxX = active[i].xMax
			}
			if active[i].hasInterior {
				bandHasInterior = true
			}
			if i+1 < len(active) && prefixMaxX >= active[i+1].xMin-1e-12 {
				continue
			}
			includeLeft := b0 == 0 && leftHasInterior
			band := active[b0 : i+1]

			if !bandHasInterior && !includeLeft {
				windIn, minDirty, maxDirty = sc.rasterCleanUnionBand(band, rowDiff, ox, rMaxX, w, windIn, minDirty, maxDirty)
			} else if !includeLeft {
				var handled bool
				handled, windIn, minDirty, maxDirty = sc.tryFastInteriorUnionBand(band, edges, rowDiff, ox, w, fy, fy1, windIn, minDirty, maxDirty)
				if !handled {
					nextW, closedOut, mnD, mxD := sc.rasterUnionBandSubSlabs(band, edges, rowEvents, includeLeft, i+1 < len(active), rowDiff, ox, rMaxX, w, fy, fy1, windIn, minDirty, maxDirty)
					minDirty, maxDirty = mnD, mxD
					if !closedOut && i+1 < len(active) {
						continue
					}
					windIn = nextW
				}
			} else {
				nextW, closedOut, mnD, mxD := sc.rasterUnionBandSubSlabs(band, edges, rowEvents, includeLeft, i+1 < len(active), rowDiff, ox, rMaxX, w, fy, fy1, windIn, minDirty, maxDirty)
				minDirty, maxDirty = mnD, mxD
				if !closedOut && i+1 < len(active) {
					continue
				}
				windIn = nextW
			}

			b0 = i + 1
			if b0 < len(active) {
				prefixMaxX = active[b0].xMax
				bandHasInterior = active[b0].hasInterior
			}
		}

		leftWind = leftEndWind
		flushUnionRow(dst, rowDiff, w, minDirty, maxDirty)
	}

	sc.uActive = active
	sc.uRowEvents = rowEvents
}

func (sc *scratch) rasterUnionLeftOnlyRow(rowEvents []unionLeftEvent, leftWind int, fy, fy1 float64, dst []byte) {
	ys := append(sc.uYs[:0], fy, fy1)
	for _, ev := range rowEvents {
		if ev.y > fy && ev.y < fy1 {
			ys = append(ys, ev.y)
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
	ys = ys[:m]
	cov := 0.0
	for k := 0; k+1 < len(ys); k++ {
		sa, sb := ys[k], ys[k+1]
		lw := leftWind
		for _, ev := range rowEvents {
			if ev.y <= sa {
				lw += ev.delta
			}
		}
		if lw != 0 {
			cov += sb - sa
		}
	}
	sc.uYs = ys
	v := uint8(0)
	if cov >= 1 {
		v = 255
	} else if cov > 0 {
		v = uint8(float64(cov*255) + 0.5)
	}
	for x := range dst {
		dst[x] = v
	}
}

func (sc *scratch) rasterCleanUnionBand(
	band []unionActive, rowDiff []int64,
	ox, rMaxX float64, w, windIn, minDirty, maxDirty int,
) (int, int, int) {
	nb := len(band)
	if nb == 2 && windIn == 0 &&
		band[0].xTop <= band[1].xTop && band[0].xBot <= band[1].xBot+1e-12 &&
		band[0].dir+band[1].dir == 0 {
		e0, e1 := band[0], band[1]
		if c0, c1 := addUnionAnalyticFP(rowDiff, ox, w, 1.0, e0.xTop, e0.xBot, 1.0); c0 < minDirty || c1 > maxDirty {
			minDirty = min(minDirty, c0)
			maxDirty = max(maxDirty, c1)
		}
		if c0, c1 := addUnionAnalyticFP(rowDiff, ox, w, 1.0, e1.xTop, e1.xBot, -1.0); c0 < minDirty || c1 > maxDirty {
			minDirty = min(minDirty, c0)
			maxDirty = max(maxDirty, c1)
		}
		return windIn, minDirty, maxDirty
	}

	slab := sc.uSlab[:0]
	for j := range band {
		act := &band[j]
		if act.xMin >= rMaxX {
			continue
		}
		slab = append(slab, unionSlabEdge{xTop: act.xTop, xBot: act.xBot, dir: int(act.dir)})
	}
	sc.uSlab = slab
	return sc.rasterUnionSlab(slab, rowDiff, ox, w, 1, windIn, minDirty, maxDirty)
}

func (sc *scratch) rasterUnionSlab(slab []unionSlabEdge, rowDiff []int64, ox float64, w int, height float64, wind, minDirty, maxDirty int) (int, int, int) {
	sortUnionSlab(slab)
	return sc.rasterPresortedSlab(slab, rowDiff, ox, w, height, wind, minDirty, maxDirty)
}

func (sc *scratch) rasterPresortedSlab(slab []unionSlabEdge, rowDiff []int64, ox float64, w int, height float64, wind, minDirty, maxDirty int) (int, int, int) {
	wind = sc.integrateSortedSlab(slab, wind, FillNonZero, func(x0, x1, weight float64) {
		c0, c1 := addUnionAnalyticFP(rowDiff, ox, w, height, x0, x1, weight)
		minDirty = min(minDirty, c0)
		maxDirty = max(maxDirty, c1)
	})
	return wind, minDirty, maxDirty
}

// integrateSlab emits the signed height of each boundary segment as a
// fraction of the slab. Only edges that exchange order can affect each
// other's winding. A distant crossing must not change how we integrate
// the rest of the row, even when their horizontal extents overlap.
func (sc *scratch) integrateSlab(slab []unionSlabEdge, wind int, rule FillRule, emit func(x0, x1, weight float64)) int {
	sortUnionSlab(slab)
	return sc.integrateSortedSlab(slab, wind, rule, emit)
}

func (sc *scratch) integrateSortedSlab(slab []unionSlabEdge, wind int, rule FillRule, emit func(x0, x1, weight float64)) int {
	for i := 1; i < len(slab); i++ {
		if slab[i-1].xBot > slab[i].xBot {
			return sc.integrateCrossings(slab, wind, rule, emit)
		}
	}
	for _, e := range slab {
		if d := boundaryStep(rule, wind, e.dir); d != 0 {
			emit(e.xTop, e.xBot, float64(d))
		}
		wind += e.dir
	}
	return wind
}

func boundaryStep(rule FillRule, wind, dir int) int {
	if rule == FillEvenOdd {
		return 1 - 2*(wind&1)
	}
	return nonzeroStep(wind, wind+dir)
}

func (sc *scratch) integrateCrossings(slab []unionSlabEdge, wind int, rule FillRule, emit func(x0, x1, weight float64)) int {
	// Split the top-sorted edges wherever the bottom order also separates
	// them. Reuse space for just one edge's crossings at a time.
	n := len(slab)
	if cap(sc.uMinBot) < n {
		sc.uMinBot = make([]float64, n)
	}
	minBot := sc.uMinBot[:n]
	minBot[n-1] = slab[n-1].xBot
	for j := n - 2; j >= 0; j-- {
		minBot[j] = min(slab[j].xBot, minBot[j+1])
	}
	events := sc.uCrossings[:0]
	for start := 0; start < n; {
		end := start + 1
		maxBot := slab[start].xBot
		for end < n && maxBot > minBot[end] {
			maxBot = max(maxBot, slab[end].xBot)
			end++
		}
		band := slab[start:end]
		for i, e := range band {
			events = events[:0]
			for j, other := range band {
				if j < i && other.xBot > e.xBot || j > i && other.xBot < e.xBot {
					a, b := e.xTop-other.xTop, e.xBot-other.xBot
					t := interpClamped(a, 0, b, 1, 0)
					delta := other.dir
					if j < i {
						delta = -delta
					}
					events = append(events, unionCrossing{t, delta})
				}
			}
			sortUnionCross(events)
			left, t0, x0 := wind, 0.0, e.xTop
			for _, ev := range events {
				x := interpClamped(0, e.xTop, 1, e.xBot, ev.t)
				if d := boundaryStep(rule, left, e.dir); d != 0 && ev.t > t0 {
					emit(x0, x, float64(d)*(ev.t-t0))
				}
				left += ev.delta
				t0, x0 = ev.t, x
			}
			if d := boundaryStep(rule, left, e.dir); d != 0 && t0 < 1 {
				emit(x0, e.xBot, float64(d)*(1-t0))
			}
			wind += e.dir
		}
		start = end
	}
	sc.uCrossings = events
	return wind
}

func (sc *scratch) tryFastInteriorUnionBand(
	band []unionActive, edges []unionHybridEdge, rowDiff []int64,
	ox float64, w int, fy, fy1 float64, windIn, minDirty, maxDirty int,
) (bool, int, int, int) {
	nPos, nNeg := 0, 0
	var posMinY, posMaxY, negMinY, negMaxY float64
	posXMin := math.MaxFloat64
	posXMax := -math.MaxFloat64
	negXMin := math.MaxFloat64
	negXMax := -math.MaxFloat64
	for j := range band {
		act := &band[j]
		e := &edges[act.idx]
		sa, sb := max(fy, e.y0), min(fy1, e.y1)
		if !(sa < sb) {
			return false, windIn, minDirty, maxDirty
		}
		if e.dir > 0 {
			if act.xMin < posXMin {
				posXMin = act.xMin
			}
			if act.xMax > posXMax {
				posXMax = act.xMax
			}
			if nPos == 0 {
				posMinY, posMaxY = sa, sb
			} else if sa == posMaxY {
				posMaxY = sb
			} else if sb == posMinY {
				posMinY = sa
			} else {
				return false, windIn, minDirty, maxDirty
			}
			nPos++
		} else {
			if act.xMin < negXMin {
				negXMin = act.xMin
			}
			if act.xMax > negXMax {
				negXMax = act.xMax
			}
			if nNeg == 0 {
				negMinY, negMaxY = sa, sb
			} else if sa == negMaxY {
				negMaxY = sb
			} else if sb == negMinY {
				negMinY = sa
			} else {
				return false, windIn, minDirty, maxDirty
			}
			nNeg++
		}
	}

	if nNeg == 0 && posMinY == fy && posMaxY == fy1 {
		nextW := windIn + 1
		if d := nonzeroStep(windIn, nextW); d != 0 {
			fd := float64(d)
			for j := range band {
				act := &band[j]
				e := &edges[act.idx]
				sa, sb := max(fy, e.y0), min(fy1, e.y1)
				c0, c1 := addUnionAnalyticFP(rowDiff, ox, w, sb-sa, act.xTop, act.xBot, fd)
				minDirty = min(minDirty, c0)
				maxDirty = max(maxDirty, c1)
			}
		}
		return true, nextW, minDirty, maxDirty
	}
	if nPos == 0 && negMinY == fy && negMaxY == fy1 {
		nextW := windIn - 1
		if d := nonzeroStep(windIn, nextW); d != 0 {
			fd := float64(d)
			for j := range band {
				act := &band[j]
				e := &edges[act.idx]
				sa, sb := max(fy, e.y0), min(fy1, e.y1)
				c0, c1 := addUnionAnalyticFP(rowDiff, ox, w, sb-sa, act.xTop, act.xBot, fd)
				minDirty = min(minDirty, c0)
				maxDirty = max(maxDirty, c1)
			}
		}
		return true, nextW, minDirty, maxDirty
	}
	if windIn == 0 && nPos > 0 && nNeg > 0 && posMinY == negMinY && posMaxY == negMaxY {
		sign := 0.0
		if posXMax <= negXMin {
			sign = 1.0
		} else if negXMax <= posXMin {
			sign = -1.0
		} else if nPos == 1 && nNeg == 1 {
			var pAct, nAct unionActive
			for j := range band {
				if band[j].dir > 0 {
					pAct = band[j]
				} else {
					nAct = band[j]
				}
			}
			if pAct.xTop <= nAct.xTop && pAct.xBot <= nAct.xBot {
				sign = 1.0
			} else if nAct.xTop <= pAct.xTop && nAct.xBot <= pAct.xBot {
				sign = -1.0
			}
		}
		if sign != 0 {
			for j := range band {
				act := &band[j]
				e := &edges[act.idx]
				sa, sb := max(fy, e.y0), min(fy1, e.y1)
				c0, c1 := addUnionAnalyticFP(rowDiff, ox, w, sb-sa, act.xTop, act.xBot, sign*float64(e.dir))
				minDirty = min(minDirty, c0)
				maxDirty = max(maxDirty, c1)
			}
			return true, 0, minDirty, maxDirty
		}
	}
	return false, windIn, minDirty, maxDirty
}

func nonzeroStep(was, now int) int {
	wNZ, nNZ := 0, 0
	if was != 0 {
		wNZ = 1
	}
	if now != 0 {
		nNZ = 1
	}
	return nNZ - wNZ
}

func (sc *scratch) rasterUnionBandSubSlabs(
	band []unionActive, edges []unionHybridEdge, rowEvents []unionLeftEvent,
	includeLeft, checkClosed bool, rowDiff []int64,
	ox, rMaxX float64, w int, fy, fy1 float64, windIn, minDirty, maxDirty int,
) (int, bool, int, int) {
	ys := append(sc.uYs[:0], fy, fy1)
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
	ys = ys[:m]

	if nextW, closedOut, mnD, mxD, ok := sc.rasterUnionBandWindowed(
		band, edges, rowEvents, ys, includeLeft, checkClosed, rowDiff, ox, rMaxX, w, fy, fy1, windIn, minDirty, maxDirty,
	); ok {
		return nextW, closedOut, mnD, mxD
	}
	return sc.rasterUnionBandSubSlabsExact(band, edges, rowEvents, ys, includeLeft, checkClosed, rowDiff, ox, rMaxX, w, fy, fy1, windIn, minDirty, maxDirty)
}

func (sc *scratch) rasterUnionBandSubSlabsExact(
	band []unionActive, edges []unionHybridEdge, rowEvents []unionLeftEvent,
	ys []float64, includeLeft, checkClosed bool, rowDiff []int64,
	ox, rMaxX float64, w int, fy, fy1 float64, windIn, minDirty, maxDirty int,
) (int, bool, int, int) {
	nextWind := 0
	if checkClosed {
		firstOut := 0
		allSame := true
		for k := 0; k+1 < len(ys); k++ {
			sa, sb := ys[k], ys[k+1]
			d := windIn
			if includeLeft {
				for _, ev := range rowEvents {
					if ev.y <= sa {
						d += ev.delta
					}
				}
			}
			for j := range band {
				e := &edges[band[j].idx]
				if e.y0 <= sa && e.y1 >= sb {
					d += int(e.dir)
				}
			}
			if k == 0 {
				firstOut = d
			} else if d != firstOut {
				allSame = false
				break
			}
		}
		if !allSame {
			sc.uYs = ys
			return 0, false, minDirty, maxDirty
		}
		nextWind = firstOut
	}

	slab := sc.uSlab[:0]

	for k := 0; k+1 < len(ys); k++ {
		sa, sb := ys[k], ys[k+1]
		hs := sb - sa
		if hs <= 0 {
			continue
		}
		slabIn := windIn
		if includeLeft {
			for _, ev := range rowEvents {
				if ev.y <= sa {
					slabIn += ev.delta
				}
			}
			if slabIn != 0 {
				rowDiff[0] += unionFPRound(hs * float64(unionFPOne))
				minDirty = 0
				maxDirty = max(maxDirty, 0)
			}
		}
		slab = slab[:0]
		for j := range band {
			e := &edges[band[j].idx]
			if e.y0 <= sa && e.y1 >= sb {
				xt, xb := e.xAt(sa), e.xAt(sb)
				if xt >= rMaxX && xb >= rMaxX {
					continue
				}
				slab = append(slab, unionSlabEdge{xTop: xt, xBot: xb, dir: int(e.dir)})
			}
		}
		_, minDirty, maxDirty = sc.rasterUnionSlab(slab, rowDiff, ox, w, hs, slabIn, minDirty, maxDirty)
	}

	sc.uYs = ys
	sc.uSlab = slab
	return nextWind, true, minDirty, maxDirty
}

func flushUnionRow(dst []byte, rowDiff []int64, w, minDirty, maxDirty int) {
	if maxDirty < 0 || minDirty >= w {
		clear(dst)
		return
	}
	loX := max(0, minDirty)
	hiX := min(w, maxDirty+1)
	if loX > 0 {
		clear(dst[:loX])
	}
	var cov int64
	for x := loX; x < hiX; x++ {
		cov += rowDiff[x]
		rowDiff[x] = 0
		if cov <= 0 {
			dst[x] = 0
		} else if cov >= unionFPOne {
			dst[x] = 255
		} else {
			dst[x] = uint8((uint64(cov)*255 + uint64(unionFPHalf)) >> unionFPShift)
		}
	}
	for x := hiX; x <= min(w+1, maxDirty+1); x++ {
		rowDiff[x] = 0
	}
	if hiX < w {
		if cov <= 0 {
			clear(dst[hiX:])
		} else {
			v := uint8(255)
			if cov < unionFPOne {
				v = uint8((uint64(cov)*255 + uint64(unionFPHalf)) >> unionFPShift)
			}
			for x := hiX; x < w; x++ {
				dst[x] = v
			}
		}
	}
}
