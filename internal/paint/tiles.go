package paint

import (
	"encoding/binary"
	"image"
	"math"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"
)

// TileSize is the side of a coverage tile in pixels.
const TileSize = 64

// maxTileSpan is the most tiles a grid has on a side.
const maxTileSpan = 1024

// TileRegion returns the whole-pixel rectangle covering the box lo-hi,
// unclipped: the region a tile grid for the box is anchored at. ok is
// false when it spans more than maxTileSpan tiles on a side.
func TileRegion(lo, hi Pt) (r image.Rectangle, ok bool) {
	const limit = maxTileSpan * TileSize
	if !finite(lo.X) || !finite(lo.Y) || !finite(hi.X) || !finite(hi.Y) || hi.X < lo.X || hi.Y < lo.Y {
		return image.Rectangle{}, false
	}
	if !(hi.X-lo.X <= limit && hi.Y-lo.Y <= limit) || !(math.Abs(lo.X) < 1<<40 && math.Abs(lo.Y) < 1<<40) {
		return image.Rectangle{}, false
	}
	r = image.Rect(int(math.Floor(lo.X)), int(math.Floor(lo.Y)), int(math.Ceil(hi.X)), int(math.Ceil(hi.Y)))
	if r.Dx() > limit || r.Dy() > limit {
		return image.Rectangle{}, false
	}
	return r, true
}

// Tiles is the coverage of a shape on a grid of TileSize tiles anchored at
// the top-left of a region: which tiles the shape touches, and the
// coverage of those rasterized so far. Tiles are rasterized when first
// drawn, so a long path rasterizes only the parts that become visible.
// Tiles at the right and bottom edges of the region are cut to it.
type Tiles struct {
	region   image.Rectangle
	shape    *Shape         // nil once every touched tile is rasterized
	grid     *unionGrid     // pre-bucketed cells for FillNonZero when grid <= unionMaxGridTiles
	monotone *monotoneTiles // read-only X-monotone contour index for O(E) direct tile fills
	clips    [][]Pt         // optional convex clip polygons in physical pixels
	boxes    []box          // of each polygon of shape
	rows     []int32
	spans    []tileSpan // of row i: spans[rows[i]:rows[i+1]], by column
	tiles    []tile     // of every span's columns, in order
	todo     int        // touched tiles not rasterized yet
	fixed    int        // bytes of the tiling and the shape
	pixels   int        // bytes of rasterized coverage
}

// tileSpan is a run of touched columns c0..c1 of a row; column c is
// tiles[first+c-c0].
type tileSpan struct{ c0, c1, first int32 }

type tile struct {
	mask *image.Alpha // nil when empty or not rasterized yet
	done bool
}

// tileEdge widens tile tests by a margin, in pixels, against rounding.
const tileEdge = 1.0 / 256

// NewTiles finds the tiles of a grid anchored at r.Min that s touches. r
// should contain s; parts of s outside r are not drawn.
func NewTiles(s *Shape, r image.Rectangle) *Tiles {
	return NewTilesClipped(s, r, nil)
}

// inlineTileRows is the stack capacity for per-row polygon extents when
// building a tile grid before spilling to heap slices.
const inlineTileRows = 16

type tileExtent struct {
	row    int32
	c0, c1 int32
}

func appendPolyRowExtents(
	ext []tileExtent, poly []Pt, b box,
	ox, oy, maxX, maxY float64, cols, rows int,
	loBuf, hiBuf []float64,
) ([]tileExtent, []float64, []float64) {
	if len(poly) < 3 || b.x1 < ox || b.y1 < oy || b.x0 > maxX || b.y0 > maxY {
		return ext, loBuf, hiBuf
	}
	col := func(x float64) int32 { return int32(clampInt(math.Floor((x-ox)/TileSize), 0, cols-1)) }
	row := func(y float64) int { return clampInt(math.Floor((y-oy)/TileSize), 0, rows-1) }
	r0, r1 := row(b.y0-tileEdge), row(b.y1+tileEdge)
	if r0 == r1 {
		return append(ext, tileExtent{int32(r0), col(b.x0 - tileEdge), col(b.x1 + tileEdge)}), loBuf, hiBuf
	}
	// The polygon's extent within a row is that of its edges' parts in
	// the row: the polygon is bounded, so its boundary crosses every
	// row it meets.
	n := r1 - r0 + 1
	if cap(loBuf) < n {
		loBuf = make([]float64, n)
		hiBuf = make([]float64, n)
	}
	lo, hi := loBuf[:n], hiBuf[:n]
	for k := range n {
		lo[k], hi[k] = math.Inf(1), math.Inf(-1)
	}
	for j, a := range poly {
		c := poly[(j+1)%len(poly)]
		if a.Y > c.Y {
			a, c = c, a
		}
		k0 := max(r0, row(a.Y-tileEdge))
		k1 := min(r1, row(c.Y+tileEdge))
		for k := k0; k <= k1; k++ {
			band0, band1 := oy+float64(k)*TileSize, oy+float64(k+1)*TileSize
			x0, x1 := a.X, c.X
			if c.Y > a.Y {
				x0 = interpClamped(a.Y, a.X, c.Y, c.X, band0)
				x1 = interpClamped(a.Y, a.X, c.Y, c.X, band1)
			}
			lo[k-r0] = min(lo[k-r0], x0, x1)
			hi[k-r0] = max(hi[k-r0], x0, x1)
		}
	}
	for k := range n {
		if lo[k] <= hi[k] {
			ext = append(ext, tileExtent{int32(r0 + k), col(lo[k] - tileEdge), col(hi[k] + tileEdge)})
		}
	}
	return ext, loBuf, hiBuf
}

func (t *Tiles) commitTileExtents(ext []tileExtent, rows int) int32 {
	slices.SortFunc(ext, func(a, b tileExtent) int {
		if a.row != b.row {
			return int(a.row - b.row)
		}
		return int(a.c0 - b.c0)
	})
	nSpans := 0
	for k, i := int32(0), 0; k < int32(rows); k++ {
		for i < len(ext) && ext[i].row == k {
			c1 := ext[i].c1
			for i++; i < len(ext) && ext[i].row == k && ext[i].c0 <= c1+1; i++ {
				c1 = max(c1, ext[i].c1)
			}
			nSpans++
		}
	}
	t.rows = make([]int32, rows+1)
	if nSpans > 0 {
		t.spans = make([]tileSpan, 0, nSpans)
	}
	var n int32
	for k, i := int32(0), 0; k < int32(rows); k++ {
		t.rows[k] = int32(len(t.spans))
		for i < len(ext) && ext[i].row == k {
			sp := tileSpan{ext[i].c0, ext[i].c1, n}
			for i++; i < len(ext) && ext[i].row == k && ext[i].c0 <= sp.c1+1; i++ {
				sp.c1 = max(sp.c1, ext[i].c1)
			}
			t.spans = append(t.spans, sp)
			n += sp.c1 - sp.c0 + 1
		}
	}
	t.rows[rows] = int32(len(t.spans))
	if n > 0 {
		t.tiles = make([]tile, n)
	}
	t.todo = int(n)
	return n
}

// NewTilesClipped is like NewTiles, further intersecting rasterized tile
// coverage with clipPolys (in physical pixels). The outer and inner slices of
// clipPolys must remain unmodified for the lifetime of the returned Tiles.
func NewTilesClipped(s *Shape, r image.Rectangle, clipPolys [][]Pt) *Tiles {
	t := &Tiles{region: r, shape: s, clips: clipPolys}
	cols, rows := ceilDiv(r.Dx()), ceilDiv(r.Dy())
	if s == nil || cols == 0 || rows == 0 {
		t.release()
		return t
	}
	if cols*rows > 1 {
		if mt := buildMonotoneTiles(s); mt != nil {
			var extInline [inlineTileRows]tileExtent
			var loInline, hiInline [inlineTileRows]float64
			ext := extInline[:0]
			loBuf, hiBuf := loInline[:0], hiInline[:0]
			ox, oy := float64(r.Min.X), float64(r.Min.Y)
			maxX, maxY := float64(r.Max.X), float64(r.Max.Y)
			for i := range mt.polys {
				mp := &mt.polys[i]
				b := box{mp.xMin, mp.yMin, mp.xMax, mp.yMax}
				ext, loBuf, hiBuf = appendPolyRowExtents(ext, mp.pts, b, ox, oy, maxX, maxY, cols, rows, loBuf, hiBuf)
			}
			n := t.commitTileExtents(ext, rows)
			if n == 0 {
				releaseMonotoneTiles(mt)
				t.release()
				return t
			}
			t.monotone = mt
			t.shape = nil
			t.fixed = mt.bytes() + t.skeletonBytes()
			return t
		}
	}
	if tilesUseUnionGrid(s, cols, rows) {
		g := unionGrids.Get().(*unionGrid)
		g.build(s, r.Min.X, r.Min.Y, r.Dx(), r.Dy())
		t.rows = make([]int32, rows+1)
		var n int32
		for tr := range rows {
			t.rows[tr] = int32(len(t.spans))
			base := tr * cols
			for tc := 0; tc < cols; {
				tidx := base + tc
				if g.gridHeads[tidx] == -1 && g.colHeads[tidx] == -1 && g.tileBase[tidx] == 0 {
					tc++
					continue
				}
				c0 := int32(tc)
				for tc++; tc < cols; tc++ {
					tidx2 := base + tc
					if g.gridHeads[tidx2] == -1 && g.colHeads[tidx2] == -1 && g.tileBase[tidx2] == 0 {
						break
					}
				}
				c1 := int32(tc - 1)
				t.spans = append(t.spans, tileSpan{c0, c1, n})
				n += c1 - c0 + 1
			}
		}
		t.rows[rows] = int32(len(t.spans))
		if n == 0 {
			releaseUnionGrid(g)
			t.release()
			return t
		}
		t.tiles = make([]tile, n)
		t.todo = int(n)
		t.grid = g
		t.shape = nil // rasterize uses t.grid only
		t.fixed = g.bytes() + t.skeletonBytes()
		return t
	}
	var extInline [inlineTileRows]tileExtent
	var loInline, hiInline [inlineTileRows]float64
	ext := extInline[:0]
	loBuf, hiBuf := loInline[:0], hiInline[:0]
	ox, oy := float64(r.Min.X), float64(r.Min.Y)
	maxX, maxY := float64(r.Max.X), float64(r.Max.Y)
	t.boxes = make([]box, s.Polygons())
	for i := range t.boxes {
		poly := s.Polygon(i)
		b := polyBox(poly)
		t.boxes[i] = b
		if !polyFinite(poly) {
			continue
		}
		ext, loBuf, hiBuf = appendPolyRowExtents(ext, poly, b, ox, oy, maxX, maxY, cols, rows, loBuf, hiBuf)
	}
	n := t.commitTileExtents(ext, rows)
	t.fixed = cap(s.Pts)*16 + cap(s.Ends)*8 + len(t.boxes)*32 + t.skeletonBytes()
	if n == 0 {
		t.release()
	}
	return t
}

func tilesUseUnionGrid(s *Shape, cols, rows int) bool {
	return s != nil && s.FillRule != FillEvenOdd && cols*rows > 1 && len(s.Pts) > unionTileGridMinPts && cols*rows <= unionMaxGridTiles
}

func polyBox(poly []Pt) box {
	b := box{math.Inf(1), math.Inf(1), math.Inf(-1), math.Inf(-1)}
	for _, p := range poly {
		b.x0, b.y0 = min(b.x0, p.X), min(b.y0, p.Y)
		b.x1, b.y1 = max(b.x1, p.X), max(b.y1, p.Y)
	}
	return b
}

func (t *Tiles) skeletonBytes() int {
	return len(t.rows)*4 + len(t.spans)*12 + len(t.tiles)*16
}

// HasGeometry reports whether t currently retains regenerable rasterization
// geometry (unionGrid, monotoneTiles, or flattened Shape/boxes). Finished tile
// masks remain usable even when HasGeometry is false.
func (t *Tiles) HasGeometry() bool {
	return t != nil && (t.grid != nil || t.monotone != nil || t.shape != nil)
}

// UsesMonotoneFill reports whether t currently retains an X-monotone direct
// fill index (without a unionGrid).
func (t *Tiles) UsesMonotoneFill() bool {
	return t != nil && t.monotone != nil
}

// PixelBytes returns the memory held by the tile skeleton and finished coverage
// masks, excluding regenerable geometry indices.
func (t *Tiles) PixelBytes() int {
	if t == nil {
		return 0
	}
	return t.skeletonBytes() + t.pixels
}

// GeometryBytes returns the bytes currently occupied by regenerable geometry
// indices (unionGrid, monotoneTiles, or Shape/boxes).
func (t *Tiles) GeometryBytes() int {
	if !t.HasGeometry() {
		return 0
	}
	return max(0, t.fixed-t.skeletonBytes())
}

// ReleaseGeometry drops regenerable geometry indices (returning any pooled
// unionGrid or monotoneTiles) while keeping all finished tile masks and todo
// state intact. It returns true if geometry was released.
func (t *Tiles) ReleaseGeometry() bool {
	if !t.HasGeometry() {
		return false
	}
	t.release()
	return true
}

// alphaHeader is the size of an image.Alpha without its pixels.
const alphaHeader = 64

func ceilDiv(n int) int { return max(0, (n+TileSize-1)/TileSize) }

// Region returns the region the grid is anchored at.
func (t *Tiles) Region() image.Rectangle { return t.region }

// Touched returns the number of tiles the shape touches.
func (t *Tiles) Touched() int { return len(t.tiles) }

// Bytes returns the memory the tiles hold: the coverage rasterized so far,
// and the tiling and the shape until every touched tile is rasterized.
func (t *Tiles) Bytes() int { return t.fixed + t.pixels }

const (
	maxParTileBatch      = 64
	minParallelEdges     = 1024
	maxParWorkspaceBytes = 32 << 20 // 32 MiB concurrent active scratch budget
)

// testTilesWorkerHook and testTilesScratchHook are used by white-box tests to
// inject deterministic failures and observe active per-worker workspaces; nil in production.
var (
	testTilesWorkerHook  func(tileIdx int32)
	testTilesScratchHook func(tileIdx int32, sc *scratch, isClip bool)
)

// Draw calls fn with the index, top-left pixel and coverage of each tile
// with coverage that meets r, rasterizing the touched tiles drawn for the
// first time. Indices are below Touched. It returns how many tiles it
// rasterized.
//
// Draw and Discard must not be called concurrently on the same *Tiles, and fn
// must not re-enter Draw or Discard on the receiver.
func (t *Tiles) Draw(r image.Rectangle, fn func(i int, at image.Point, m *image.Alpha)) (rasterized int) {
	rasterized, _ = t.DrawOrRebuild(r, nil, fn)
	return rasterized
}

// DrawOrRebuild is like Draw, lazily calling rebuild if any cold tile in r
// must be rasterized while regenerable geometry was released. Finished tiles
// remain intact across release and rebuild, and the hot path (all visible tiles
// already done) emits masks without allocating or invoking rebuild.
func (t *Tiles) DrawOrRebuild(r image.Rectangle, rebuild func() (*Shape, [][]Pt, bool), fn func(i int, at image.Point, m *image.Alpha)) (rasterized int, rebuilt bool) {
	r = r.Intersect(t.region).Sub(t.region.Min)
	if r.Empty() || len(t.tiles) == 0 {
		return 0, false
	}
	c0, c1 := int32(r.Min.X/TileSize), int32((r.Max.X-1)/TileSize)
	k0, k1 := r.Min.Y/TileSize, (r.Max.Y-1)/TileSize
	if t.todo == 0 {
		t.emitDoneTiles(k0, k1, c0, c1, fn)
		return 0, false
	}
	if !t.HasGeometry() {
		if !t.hasColdTile(k0, k1, c0, c1) || rebuild == nil {
			t.emitDoneTiles(k0, k1, c0, c1, fn)
			return 0, false
		}
		s, clips, ok := rebuild()
		if !ok || !t.rebuildGeometry(s, clips) {
			t.emitDoneTiles(k0, k1, c0, c1, fn)
			return 0, false
		}
		rebuilt = true
	}
	if t.shouldParallelDraw(k0, k1, c0, c1) {
		return t.drawParallel(k0, k1, c0, c1, fn), rebuilt
	}
	return t.drawSerial(k0, k1, c0, c1, fn), rebuilt
}

func (t *Tiles) drawSerial(k0, k1 int, c0, c1 int32, fn func(i int, at image.Point, m *image.Alpha)) int {
	var sc *scratch
	rasterized := 0
	for k := k0; k <= k1; k++ {
		for _, sp := range t.spans[t.rows[k]:t.rows[k+1]] {
			for c := max(sp.c0, c0); c <= min(sp.c1, c1); c++ {
				i := sp.first + c - sp.c0
				if !t.tiles[i].done {
					var added int
					sc, added = t.rasterizeColdTile(sc, i, k, c)
					rasterized += added
				}
				if m := t.tiles[i].mask; m != nil {
					fn(int(i), t.region.Min.Add(image.Pt(int(c)*TileSize, k*TileSize)), m)
				}
			}
		}
	}
	if sc != nil {
		putScratch(sc)
	}
	return rasterized
}

func (t *Tiles) rasterizeColdTile(sc *scratch, i int32, k int, c int32) (*scratch, int) {
	if sc == nil {
		var ok bool
		sc, ok = scratches.Get().(*scratch)
		if !ok {
			sc = &scratch{}
		}
	}
	m := t.rasterizeTileMask(sc, nil, i, k, c)
	if t.commitTileMask(i, m) {
		return sc, 1
	}
	return sc, 0
}

func (t *Tiles) hasColdTile(k0, k1 int, c0, c1 int32) bool {
	for k := k0; k <= k1; k++ {
		for _, sp := range t.spans[t.rows[k]:t.rows[k+1]] {
			for c := max(sp.c0, c0); c <= min(sp.c1, c1); c++ {
				if !t.tiles[sp.first+c-sp.c0].done {
					return true
				}
			}
		}
	}
	return false
}

func (t *Tiles) emitDoneTiles(k0, k1 int, c0, c1 int32, fn func(i int, at image.Point, m *image.Alpha)) {
	for k := k0; k <= k1; k++ {
		for _, sp := range t.spans[t.rows[k]:t.rows[k+1]] {
			for c := max(sp.c0, c0); c <= min(sp.c1, c1); c++ {
				i := sp.first + c - sp.c0
				if tl := &t.tiles[i]; tl.done && tl.mask != nil {
					fn(int(i), t.region.Min.Add(image.Pt(int(c)*TileSize, k*TileSize)), tl.mask)
				}
			}
		}
	}
}

func (t *Tiles) rebuildGeometry(s *Shape, clipPolys [][]Pt) bool {
	if t == nil || t.todo == 0 || len(t.tiles) == 0 || s == nil {
		return false
	}
	cols, rows := ceilDiv(t.region.Dx()), ceilDiv(t.region.Dy())
	if cols == 0 || rows == 0 || s.Polygons() == 0 {
		return false
	}
	if t.HasGeometry() {
		t.release()
	}
	if cols*rows > 1 {
		if mt := buildMonotoneTiles(s); mt != nil {
			t.grid = nil
			t.monotone = mt
			t.shape = nil
			t.boxes = nil
			t.clips = clipPolys
			t.fixed = mt.bytes() + t.skeletonBytes()
			return true
		}
	}
	if tilesUseUnionGrid(s, cols, rows) {
		g, ok := unionGrids.Get().(*unionGrid)
		if !ok {
			g = &unionGrid{}
		}
		g.build(s, t.region.Min.X, t.region.Min.Y, t.region.Dx(), t.region.Dy())
		t.grid = g
		t.monotone = nil
		t.shape = nil
		t.boxes = nil
		t.clips = clipPolys
		t.fixed = g.bytes() + t.skeletonBytes()
		return true
	}
	boxes := make([]box, s.Polygons())
	for i := range boxes {
		boxes[i] = polyBox(s.Polygon(i))
	}
	t.grid = nil
	t.monotone = nil
	t.shape = s
	t.boxes = boxes
	t.clips = clipPolys
	t.fixed = cap(s.Pts)*16 + cap(s.Ends)*8 + len(t.boxes)*32 + t.skeletonBytes()
	return true
}

type parWorkspacePlan struct {
	main rowsWorkspacePlan
	clip rowsWorkspacePlan
}

func (p parWorkspacePlan) totalBytes() int {
	if p.main.bytes > maxParWorkspaceBytes || p.clip.bytes > maxParWorkspaceBytes-p.main.bytes {
		return maxParWorkspaceBytes + 1
	}
	return p.main.bytes + p.clip.bytes
}

func planParallelWorkspace(maxCellEdges, maxCellEvs, clipVerts int) parWorkspacePlan {
	return parWorkspacePlan{
		main: planRowsWorkspace(maxCellEdges, maxCellEvs, false),
		clip: planRowsWorkspace(clipVerts, clipVerts, true),
	}
}

func planMonotoneParallelWorkspace(maxCellEdges, clipVerts int) parWorkspacePlan {
	return parWorkspacePlan{
		main: planMonotoneRowsWorkspace(maxCellEdges),
		clip: planRowsWorkspace(clipVerts, clipVerts, true),
	}
}

func (t *Tiles) clipVerts() int {
	kind, maxV := classifyClipPolys(t.clips)
	if kind != clipValid {
		return 0
	}
	return min(maxV, maxParWorkspaceBytes/8)
}

func countGridCellWorkspace(g *unionGrid, c, k, maxEdges, maxEvs int) (nEdges, nEvs int) {
	tidx := k*g.cols + c
	for gp := g.gridHeads[tidx]; gp != -1; gp = g.gridNext[gp] {
		nEdges++
		if nEdges >= maxEdges {
			return nEdges, nEvs
		}
	}
	for cp := g.colHeads[tidx]; cp != -1; cp = g.colNext[cp] {
		nEvs++
		if nEvs >= maxEvs {
			return nEdges, nEvs
		}
	}
	return nEdges, nEvs
}

func allowedParallelWorkers(procs int, plan parWorkspacePlan) int {
	est := plan.totalBytes()
	if est <= 0 || est > maxParWorkspaceBytes {
		return 1
	}
	return max(1, min(procs, maxParWorkspaceBytes/est))
}

func (t *Tiles) tileBounds(k int, c int32) (tx, ty, tw, th int) {
	x0, y0 := int(c)*TileSize, k*TileSize
	return t.region.Min.X + x0, t.region.Min.Y + y0, min(TileSize, t.region.Dx()-x0), min(TileSize, t.region.Dy()-y0)
}

func (t *Tiles) batchMonotoneWorkerLimit(jobs []tileJob, procs, clipVerts int) (int, parWorkspacePlan) {
	if planMonotoneParallelWorkspace(0, clipVerts).totalBytes() > maxParWorkspaceBytes/2 {
		return 1, parWorkspacePlan{}
	}
	const stopEdges = maxParWorkspaceBytes/128 + 1
	maxCellEdges := 0
	for _, job := range jobs {
		tx, ty, tw, th := t.tileBounds(job.k, job.c)
		ce := countMonotoneCellEdges(t.monotone, tx, ty, tw, th, stopEdges)
		maxCellEdges = max(maxCellEdges, ce)
		if allowedParallelWorkers(procs, planMonotoneParallelWorkspace(maxCellEdges, clipVerts)) <= 1 {
			return 1, parWorkspacePlan{}
		}
	}
	plan := planMonotoneParallelWorkspace(maxCellEdges, clipVerts)
	workers := allowedParallelWorkers(procs, plan)
	if workers <= 1 {
		return 1, parWorkspacePlan{}
	}
	return workers, plan
}

func (t *Tiles) batchWorkerLimit(jobs []tileJob) (int, parWorkspacePlan) {
	clipVerts := t.clipVerts()
	procs := min(len(jobs), runtime.GOMAXPROCS(0))
	if procs <= 1 || (t.grid == nil && t.monotone == nil) {
		return 1, parWorkspacePlan{}
	}
	if t.monotone != nil {
		return t.batchMonotoneWorkerLimit(jobs, procs, clipVerts)
	}
	if planParallelWorkspace(0, 0, clipVerts).totalBytes() > maxParWorkspaceBytes/2 {
		return 1, parWorkspacePlan{}
	}
	const (
		stopEdges = maxParWorkspaceBytes/128 + 1
		stopEvs   = maxParWorkspaceBytes/64 + 1
	)
	maxCellEdges, maxCellEvs := 0, 0
	for _, job := range jobs {
		ce, cv := countGridCellWorkspace(t.grid, int(job.c), job.k, stopEdges, stopEvs)
		maxCellEdges = max(maxCellEdges, ce)
		maxCellEvs = max(maxCellEvs, cv)
		if allowedParallelWorkers(procs, planParallelWorkspace(maxCellEdges, maxCellEvs, clipVerts)) <= 1 {
			return 1, parWorkspacePlan{}
		}
	}
	plan := planParallelWorkspace(maxCellEdges, maxCellEvs, clipVerts)
	workers := allowedParallelWorkers(procs, plan)
	if workers <= 1 {
		return 1, parWorkspacePlan{}
	}
	return workers, plan
}

func (t *Tiles) shouldParallelMonotoneDraw(k0, k1 int, c0, c1 int32, procs int) bool {
	if len(t.monotone.shape.Pts) < minParallelEdges {
		return false
	}
	clipVerts := t.clipVerts()
	if planMonotoneParallelWorkspace(0, clipVerts).totalBytes() > maxParWorkspaceBytes/2 {
		return false
	}
	fastGlobal := planMonotoneParallelWorkspace(len(t.monotone.shape.Pts), clipVerts).totalBytes() <= maxParWorkspaceBytes/procs
	const stopEdges = maxParWorkspaceBytes/128 + 1
	cold := 0
	maxCellEdges := 0
	cur := newTileCursor(k0, k1, c0, c1)
	for {
		i, k, c, ok := cur.next(t)
		if !ok {
			break
		}
		if t.tiles[i].done {
			continue
		}
		cold++
		if fastGlobal {
			if cold >= 2 {
				return true
			}
			continue
		}
		if cold > maxParTileBatch {
			return true
		}
		tx, ty, tw, th := t.tileBounds(k, c)
		ce := countMonotoneCellEdges(t.monotone, tx, ty, tw, th, stopEdges)
		maxCellEdges = max(maxCellEdges, ce)
		if allowedParallelWorkers(procs, planMonotoneParallelWorkspace(maxCellEdges, clipVerts)) <= 1 {
			return false
		}
	}
	return cold >= 2 && (fastGlobal || allowedParallelWorkers(procs, planMonotoneParallelWorkspace(maxCellEdges, clipVerts)) > 1)
}

func (t *Tiles) shouldParallelDraw(k0, k1 int, c0, c1 int32) bool {
	if t.todo < 2 || runtime.GOOS == "js" {
		return false
	}
	procs := runtime.GOMAXPROCS(0)
	if procs <= 1 {
		return false
	}
	if t.monotone != nil {
		return t.shouldParallelMonotoneDraw(k0, k1, c0, c1, procs)
	}
	if t.grid == nil || len(t.grid.edges) < minParallelEdges {
		return false
	}
	clipVerts := t.clipVerts()
	if planParallelWorkspace(0, 0, clipVerts).totalBytes() > maxParWorkspaceBytes/2 {
		return false
	}
	fastGlobal := planParallelWorkspace(len(t.grid.edges), len(t.grid.colEvs), clipVerts).totalBytes() <= maxParWorkspaceBytes/procs
	const (
		stopEdges = maxParWorkspaceBytes/128 + 1
		stopEvs   = maxParWorkspaceBytes/64 + 1
	)
	cold := 0
	maxCellEdges, maxCellEvs := 0, 0
	for k := k0; k <= k1; k++ {
		for _, sp := range t.spans[t.rows[k]:t.rows[k+1]] {
			for c := max(sp.c0, c0); c <= min(sp.c1, c1); c++ {
				if !t.tiles[sp.first+c-sp.c0].done {
					cold++
					if fastGlobal {
						if cold >= 2 {
							return true
						}
						continue
					}
					if cold <= maxParTileBatch {
						ce, cv := countGridCellWorkspace(t.grid, int(c), k, stopEdges, stopEvs)
						maxCellEdges = max(maxCellEdges, ce)
						maxCellEvs = max(maxCellEvs, cv)
						if allowedParallelWorkers(procs, planParallelWorkspace(maxCellEdges, maxCellEvs, clipVerts)) <= 1 {
							return false
						}
					} else {
						return true
					}
				}
			}
		}
	}
	return cold >= 2 && (fastGlobal || allowedParallelWorkers(procs, planParallelWorkspace(maxCellEdges, maxCellEvs, clipVerts)) > 1)
}

type tileCursor struct {
	k, spIdx int
	c        int32
	c0, c1   int32
	k1       int
}

func newTileCursor(k0, k1 int, c0, c1 int32) tileCursor {
	return tileCursor{k: k0, spIdx: 0, c: c0, c0: c0, c1: c1, k1: k1}
}

func (cur *tileCursor) next(t *Tiles) (int32, int, int32, bool) {
	for cur.k <= cur.k1 {
		spans := t.spans[t.rows[cur.k]:t.rows[cur.k+1]]
		for cur.spIdx < len(spans) {
			sp := spans[cur.spIdx]
			c := max(cur.c, max(sp.c0, cur.c0))
			if c <= min(sp.c1, cur.c1) {
				cur.c = c + 1
				return sp.first + c - sp.c0, cur.k, c, true
			}
			cur.spIdx++
			cur.c = cur.c0
		}
		cur.k++
		cur.spIdx = 0
		cur.c = cur.c0
	}
	return 0, 0, 0, false
}

type tileJob struct {
	i    int32
	k    int
	c    int32
	mask *image.Alpha
	ok   bool
}

func (t *Tiles) drawParallel(k0, k1 int, c0, c1 int32, fn func(i int, at image.Point, m *image.Alpha)) (rasterized int) {
	scanCur := newTileCursor(k0, k1, c0, c1)
	pubCur := scanCur
	jobs := make([]tileJob, 0, maxParTileBatch)
	for {
		jobs = jobs[:0]
		for len(jobs) < maxParTileBatch {
			i, k, c, ok := scanCur.next(t)
			if !ok {
				break
			}
			if !t.tiles[i].done {
				jobs = append(jobs, tileJob{i: i, k: k, c: c})
			}
		}
		if len(jobs) == 0 {
			for {
				i, k, c, ok := pubCur.next(t)
				if !ok {
					return rasterized
				}
				if m := t.tiles[i].mask; m != nil {
					fn(int(i), t.region.Min.Add(image.Pt(int(c)*TileSize, k*TileSize)), m)
				}
			}
		}
		failIdx, failVal, failed := t.runTileBatch(jobs)
		jobIdx := 0
		for jobIdx < len(jobs) {
			i, k, c, ok := pubCur.next(t)
			if !ok {
				break
			}
			if jobs[jobIdx].i == i {
				if (failed && jobIdx >= failIdx) || !jobs[jobIdx].ok {
					panic(failVal)
				}
				if t.commitTileMask(i, jobs[jobIdx].mask) {
					rasterized++
				}
				jobIdx++
			}
			if m := t.tiles[i].mask; m != nil {
				fn(int(i), t.region.Min.Add(image.Pt(int(c)*TileSize, k*TileSize)), m)
			}
		}
	}
}

func (t *Tiles) runTileBatch(jobs []tileJob) (failIdx int, failVal any, failed bool) {
	workers, plan := t.batchWorkerLimit(jobs)
	if workers < 1 {
		workers = 1
	}
	enforcePlan := workers > 1
	clipMode, _ := classifyClipPolys(t.clips)
	var next atomic.Int32
	var failMu sync.Mutex
	failIdx = len(jobs)
	runWorker := func() {
		var sc, sc2 *scratch
		defer func() {
			if enforcePlan {
				putParScratch(sc2)
				putParScratch(sc)
			} else {
				putScratch(sc)
			}
		}()
		curIdx := -1
		defer func() {
			if r := recover(); r != nil {
				failMu.Lock()
				if curIdx >= 0 && curIdx < failIdx {
					failIdx = curIdx
					failVal = r
					failed = true
				}
				failMu.Unlock()
			}
		}()
		for {
			idx := int(next.Add(1) - 1)
			if idx >= len(jobs) {
				if enforcePlan && testTilesScratchHook != nil && sc != nil {
					testTilesScratchHook(-2, sc, false)
				}
				return
			}
			curIdx = idx
			if sc == nil {
				if enforcePlan {
					sc = parScratches.Get().(*scratch)
					if testParScratchHook != nil {
						testParScratchHook(parStageAfterGet, sc, false, jobs[idx].i)
					}
					prepareParScratch(sc, plan.main, false)
					if testParScratchHook != nil {
						testParScratchHook(parStageAfterPrepare, sc, false, jobs[idx].i)
					}
				} else {
					sc = scratches.Get().(*scratch)
				}
				if testTilesScratchHook != nil {
					testTilesScratchHook(jobs[idx].i, sc, false)
				}
			}
			var clipModeValid bool
			if enforcePlan && clipMode == clipValid && sc2 == nil {
				clipModeValid = true
			}
			if clipModeValid {
				sc2 = parScratches.Get().(*scratch)
				if testParScratchHook != nil {
					testParScratchHook(parStageAfterGet, sc2, true, jobs[idx].i)
				}
				prepareParScratch(sc2, plan.clip, true)
				if testParScratchHook != nil {
					testParScratchHook(parStageAfterPrepare, sc2, true, jobs[idx].i)
				}
			}
			if enforcePlan && testParScratchHook != nil {
				testParScratchHook(parStageBeforeTile, sc, false, jobs[idx].i)
			}
			jobs[idx].mask = t.rasterizeTileMask(sc, sc2, jobs[idx].i, jobs[idx].k, jobs[idx].c)
			jobs[idx].ok = true
			if enforcePlan && testParScratchHook != nil {
				testParScratchHook(parStageAfterTile, sc, false, jobs[idx].i)
			}
			if testTilesScratchHook != nil {
				testTilesScratchHook(jobs[idx].i, sc, false)
			}
		}
	}
	if !enforcePlan {
		runWorker()
		return failIdx, failVal, failed
	}
	var wg sync.WaitGroup
	wg.Add(workers - 1)
	for range workers - 1 {
		go func() {
			defer wg.Done()
			runWorker()
		}()
	}
	runWorker()
	wg.Wait()
	return failIdx, failVal, failed
}

// rasterizeTileMask computes an independent coverage mask for tile i at (c, k),
// returning nil for blank tiles or invalid clip polygons. It reads only immutable state on t.
func (t *Tiles) rasterizeTileMask(sc, sc2 *scratch, i int32, k int, c int32) *image.Alpha {
	if testTilesWorkerHook != nil {
		testTilesWorkerHook(i)
	}
	clipMode, _ := classifyClipPolys(t.clips)
	if clipMode == clipInvalid {
		return nil
	}
	tx, ty, w, h := t.tileBounds(k, c)
	var mask *image.Alpha
	if t.grid != nil || t.monotone != nil {
		mask = &sc.mask
		n := w * h
		if cap(mask.Pix) < n {
			mask.Pix = make([]byte, n)
		}
		mask.Pix, mask.Stride, mask.Rect = mask.Pix[:n], w, image.Rect(0, 0, w, h)
		if t.grid != nil {
			sc.rasterUnionGridCell(t.grid, int(c), k, w, h, mask.Pix, w)
		} else {
			sc.rasterMonotoneTile(t.monotone, tx, ty, w, h, mask.Pix, w)
		}
	} else {
		mask = sc.coverage(t.shape, t.boxes, tx, ty, w, h)
	}
	if clipMode == clipValid {
		if sc2 != nil {
			if testParScratchHook != nil {
				testParScratchHook(parStageBeforeTile, sc2, true, i)
			}
			applyClipPolysWithScratch(sc2, mask, t.clips, tx, ty, w, h)
			if testParScratchHook != nil {
				testParScratchHook(parStageAfterTile, sc2, true, i)
			}
			if testTilesScratchHook != nil {
				testTilesScratchHook(i, sc2, true)
			}
		} else {
			applyClipPolys(mask, t.clips, tx, ty, w, h)
		}
	}
	if blank(mask.Pix) {
		return nil
	}
	return &image.Alpha{Pix: slices.Clone(mask.Pix), Stride: w, Rect: mask.Rect}
}

// commitTileMask publishes a tile mask under caller ownership in original order,
// returning false if the tile was already completed.
func (t *Tiles) commitTileMask(i int32, m *image.Alpha) bool {
	tl := &t.tiles[i]
	if tl.done {
		return false
	}
	tl.done = true
	if m != nil {
		tl.mask = m
		t.pixels += len(m.Pix) + alphaHeader
	}
	if t.todo--; t.todo == 0 {
		t.release()
	}
	return true
}

// Discard releases any cached shape or pooled grid once t will no longer
// rasterize unseen tiles (e.g. evicted from an LRU path cache). Discard must
// not be called concurrently with Draw or from inside a Draw callback.
func (t *Tiles) Discard() { t.release() }

// release drops what only rasterization needs.
func (t *Tiles) release() {
	if g := t.grid; g != nil {
		t.grid = nil
		releaseUnionGrid(g)
	}
	if mt := t.monotone; mt != nil {
		t.monotone = nil
		releaseMonotoneTiles(mt)
	}
	t.shape, t.boxes, t.clips = nil, nil, nil
	t.fixed = t.skeletonBytes()
}

// blank reports whether pix is all zero.
func blank(pix []byte) bool {
	for len(pix) >= 8 {
		if binary.LittleEndian.Uint64(pix) != 0 {
			return false
		}
		pix = pix[8:]
	}
	for _, v := range pix {
		if v != 0 {
			return false
		}
	}
	return true
}

// TileKey identifies tile i of the tiles cached under key.
func TileKey(key uint64, i int) uint64 {
	h := hasher(key)
	h.word(uint64(i))
	return h.sum()
}
