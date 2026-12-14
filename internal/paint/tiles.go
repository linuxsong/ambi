package paint

import (
	"encoding/binary"
	"image"
	"math"
	"slices"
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
	region image.Rectangle
	shape  *Shape     // nil once every touched tile is rasterized
	grid   *unionGrid // pre-bucketed cells for FillNonZero when grid <= unionMaxGridTiles
	clips  [][]Pt     // optional convex clip polygons in physical pixels
	boxes  []box      // of each polygon of shape
	rows   []int32
	spans  []tileSpan // of row i: spans[rows[i]:rows[i+1]], by column
	tiles  []tile     // of every span's columns, in order
	todo   int        // touched tiles not rasterized yet
	fixed  int        // bytes of the tiling and the shape
	pixels int        // bytes of rasterized coverage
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

// NewTilesClipped is like NewTiles, further intersecting rasterized tile
// coverage with clipPolys (in physical pixels).
func NewTilesClipped(s *Shape, r image.Rectangle, clipPolys [][]Pt) *Tiles {
	t := &Tiles{region: r, shape: s, clips: clipPolys}
	cols, rows := ceilDiv(r.Dx()), ceilDiv(r.Dy())
	if s == nil || cols == 0 || rows == 0 {
		t.release()
		return t
	}
	if s.FillRule != FillEvenOdd && cols*rows > 1 && len(s.Pts) > unionTileGridMinPts && cols*rows <= unionMaxGridTiles {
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
		t.fixed = g.bytes() + len(t.rows)*4 + len(t.spans)*12 + len(t.tiles)*16
		return t
	}
	ox, oy := float64(r.Min.X), float64(r.Min.Y)
	col := func(x float64) int32 { return int32(clampInt(math.Floor((x-ox)/TileSize), 0, cols-1)) }
	row := func(y float64) int { return clampInt(math.Floor((y-oy)/TileSize), 0, rows-1) }
	type extent struct {
		row    int32
		c0, c1 int32
	}
	var ext []extent
	var lo, hi []float64 // x extent of a polygon within each of its rows
	t.boxes = make([]box, s.Polygons())
	for i := range t.boxes {
		poly := s.Polygon(i)
		b := box{math.Inf(1), math.Inf(1), math.Inf(-1), math.Inf(-1)}
		for _, p := range poly {
			b.x0, b.y0 = min(b.x0, p.X), min(b.y0, p.Y)
			b.x1, b.y1 = max(b.x1, p.X), max(b.y1, p.Y)
		}
		t.boxes[i] = b
		if len(poly) < 3 || !polyFinite(poly) || b.x1 < ox || b.y1 < oy || b.x0 > float64(r.Max.X) || b.y0 > float64(r.Max.Y) {
			continue
		}
		r0, r1 := row(b.y0-tileEdge), row(b.y1+tileEdge)
		if r0 == r1 {
			ext = append(ext, extent{int32(r0), col(b.x0 - tileEdge), col(b.x1 + tileEdge)})
			continue
		}
		// The polygon's extent within a row is that of its edges' parts in
		// the row: the polygon is bounded, so its boundary crosses every
		// row it meets.
		n := r1 - r0 + 1
		lo, hi = lo[:0], hi[:0]
		for range n {
			lo, hi = append(lo, math.Inf(1)), append(hi, math.Inf(-1))
		}
		for j, a := range poly {
			c := poly[(j+1)%len(poly)]
			if a.Y > c.Y {
				a, c = c, a
			}
			for k := max(r0, row(a.Y-tileEdge)); k <= min(r1, row(c.Y+tileEdge)); k++ {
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
				ext = append(ext, extent{int32(r0 + k), col(lo[k] - tileEdge), col(hi[k] + tileEdge)})
			}
		}
	}
	slices.SortFunc(ext, func(a, b extent) int {
		if a.row != b.row {
			return int(a.row - b.row)
		}
		return int(a.c0 - b.c0)
	})
	t.rows = make([]int32, rows+1)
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
	t.tiles = make([]tile, n)
	t.todo = int(n)
	t.fixed = cap(s.Pts)*16 + cap(s.Ends)*8 + len(t.boxes)*32 + len(t.rows)*4 + len(t.spans)*12 + len(t.tiles)*16
	if n == 0 {
		t.release()
	}
	return t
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

// Draw calls fn with the index, top-left pixel and coverage of each tile
// with coverage that meets r, rasterizing the touched tiles drawn for the
// first time. Indices are below Touched. It returns how many tiles it
// rasterized.
func (t *Tiles) Draw(r image.Rectangle, fn func(i int, at image.Point, m *image.Alpha)) (rasterized int) {
	r = r.Intersect(t.region).Sub(t.region.Min)
	if r.Empty() || len(t.tiles) == 0 {
		return 0
	}
	c0, c1 := int32(r.Min.X/TileSize), int32((r.Max.X-1)/TileSize)
	var sc *scratch
	for k := r.Min.Y / TileSize; k <= (r.Max.Y-1)/TileSize; k++ {
		for _, sp := range t.spans[t.rows[k]:t.rows[k+1]] {
			for c := max(sp.c0, c0); c <= min(sp.c1, c1); c++ {
				i := sp.first + c - sp.c0
				if !t.tiles[i].done {
					if sc == nil {
						sc = scratches.Get().(*scratch)
						defer scratches.Put(sc)
					}
					t.rasterize(sc, i, k, c)
					rasterized++
				}
				if m := t.tiles[i].mask; m != nil {
					fn(int(i), t.region.Min.Add(image.Pt(int(c)*TileSize, k*TileSize)), m)
				}
			}
		}
	}
	return rasterized
}

// rasterize rasterizes tile i, at column c of row k, on its own: a tile
// depends only on the shape and its origin, never on which tiles were
// rasterized with it (wider rasters would also switch the rasterizer from
// fixed to floating point math).
func (t *Tiles) rasterize(sc *scratch, i int32, k int, c int32) {
	x0, y0 := int(c)*TileSize, k*TileSize
	w, h := min(TileSize, t.region.Dx()-x0), min(TileSize, t.region.Dy()-y0)
	var mask *image.Alpha
	if t.grid != nil {
		mask = &sc.mask
		n := w * h
		if cap(mask.Pix) < n {
			mask.Pix = make([]byte, n)
		}
		mask.Pix, mask.Stride, mask.Rect = mask.Pix[:n], w, image.Rect(0, 0, w, h)
		sc.rasterUnionGridCell(t.grid, int(c), k, w, h, mask.Pix, w)
	} else {
		mask = sc.coverage(t.shape, t.boxes, t.region.Min.X+x0, t.region.Min.Y+y0, w, h)
	}
	if len(t.clips) > 0 {
		applyClipPolys(mask, t.clips, t.region.Min.X+x0, t.region.Min.Y+y0, w, h)
	}
	tl := &t.tiles[i]
	tl.done = true
	if t.todo--; t.todo == 0 {
		defer t.release()
	}
	if blank(mask.Pix) {
		return
	}
	tl.mask = &image.Alpha{Pix: slices.Clone(mask.Pix), Stride: w, Rect: mask.Rect}
	t.pixels += len(mask.Pix) + alphaHeader
}

// Discard releases any cached shape or pooled grid once t will no longer
// rasterize unseen tiles (e.g. evicted from an LRU path cache).
func (t *Tiles) Discard() { t.release() }

// release drops what only rasterization needs.
func (t *Tiles) release() {
	if g := t.grid; g != nil {
		t.grid = nil
		releaseUnionGrid(g)
	}
	t.shape, t.boxes, t.clips = nil, nil, nil
	t.fixed = len(t.rows)*4 + len(t.spans)*12 + len(t.tiles)*16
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
