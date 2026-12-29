package core

import (
	"container/list"
	"image"
	"math"
	"slices"

	"github.com/linuxsong/ambi/internal/paint"
	"github.com/linuxsong/ambi/internal/scene"
	"github.com/linuxsong/ambi/internal/text"
)

// pathKeyBit marks scene image and tile keys owned by rasterized Canvas paths:
// ImageData and ImageBuffer keys count up from 1 and color glyph keys set bit 63, so key
// namespaces remain disjoint.
const pathKeyBit = 1 << 62

const (
	pathCacheBudget      = 64 << 20 // pixel budget for cached paths per window
	pathCacheGridBudget  = 32 << 20 // soft budget for regenerable Tiles geometry indices
	pathCacheMaxIdle     = 600      // idle frames before pixel LRU eviction
	pathCacheGridMaxIdle = 60       // idle frames before releasing regenerable Tiles geometry
)

// pathCache caches rasterized Canvas path pixels and coverage tiles by content
// key with ADR-119 two-tier eviction: regenerable geometry indices are released
// first under gridBudget / gridMaxIdle while retaining finished coverage masks,
// and pixel entries are evicted under pixelBudget / maxIdle on endFrame.
type pathCache struct {
	entries         map[uint64]*pathEntry
	lru             list.List // front = most recently used
	gridLRU         list.List // entries retaining live Tiles geometry; front = newest gridUsed
	pixelBytes      int
	gridBytes       int
	pixelBudget     int
	gridBudget      int
	maxIdle         uint64
	gridMaxIdle     uint64
	frame           uint64
	rasters         int
	gradientRasters int
	tileRasters     int
	outlines        int
	evictions       int
	gridReleases    int
	gridRebuilds    int
	txActive        bool
	txSeq           uint64
	txCreated       []*pathEntry
	txTouched       []pathCacheTouched
}

type pathCacheTouched struct {
	entry        *pathEntry
	prevUsed     uint64
	prevGridUsed uint64
	hadGridElem  bool
}

type pathEntry struct {
	key        uint64
	tiles      *paint.Tiles
	img        *image.RGBA
	off        image.Point
	pixelSize  int
	gridSize   int
	used       uint64
	gridUsed   uint64
	createdSeq uint64
	touchedSeq uint64
	elem       *list.Element
	gridElem   *list.Element
}

func (e *pathEntry) pixelBytes() int {
	switch {
	case e.tiles != nil:
		return e.tiles.PixelBytes()
	case e.img != nil:
		return len(e.img.Pix)
	default:
		return 0
	}
}

func (e *pathEntry) geometryBytes() int {
	if e.tiles != nil {
		return e.tiles.GeometryBytes()
	}
	return 0
}

func (e *pathEntry) hasGeometry() bool {
	return e.tiles != nil && e.tiles.HasGeometry()
}

func newPathCache() *pathCache {
	return &pathCache{
		entries:     make(map[uint64]*pathEntry),
		pixelBudget: pathCacheBudget,
		gridBudget:  pathCacheGridBudget,
		maxIdle:     pathCacheMaxIdle,
		gridMaxIdle: pathCacheGridMaxIdle,
	}
}

func (c *pathCache) beginFrame() {
	c.txActive = true
	c.txSeq++
	clear(c.txCreated)
	c.txCreated = c.txCreated[:0]
	clear(c.txTouched)
	c.txTouched = c.txTouched[:0]
}

func (c *pathCache) recordTouch(e *pathEntry) {
	if !c.txActive || e == nil || e.createdSeq == c.txSeq || e.touchedSeq == c.txSeq {
		return
	}
	e.touchedSeq = c.txSeq
	c.txTouched = append(c.txTouched, pathCacheTouched{
		entry:        e,
		prevUsed:     e.used,
		prevGridUsed: e.gridUsed,
		hadGridElem:  e.gridElem != nil,
	})
}

func (c *pathCache) commitFrame() {
	c.txActive = false
	clear(c.txCreated)
	c.txCreated = c.txCreated[:0]
	clear(c.txTouched)
	c.txTouched = c.txTouched[:0]
	c.endFrame()
}

func (c *pathCache) rollbackFrame() {
	c.txActive = false
	for _, e := range slices.Backward(c.txCreated) {
		if e != nil && c.entries[e.key] == e {
			c.removeEntry(e)
		}
	}
	for _, rec := range slices.Backward(c.txTouched) {
		e := rec.entry
		if e == nil || c.entries[e.key] != e {
			continue
		}
		e.used = rec.prevUsed
		e.gridUsed = rec.prevGridUsed
		if !rec.hadGridElem && e.hasGeometry() && e.tiles != nil {
			e.tiles.ReleaseGeometry()
		}
		c.resize(e)
		reinsertLRUByFrame(&c.lru, e.elem, e.used, false)
		reinsertLRUByFrame(&c.gridLRU, e.gridElem, e.gridUsed, true)
	}
	clear(c.txCreated)
	c.txCreated = c.txCreated[:0]
	clear(c.txTouched)
	c.txTouched = c.txTouched[:0]
}

func reinsertLRUByFrame(l *list.List, el *list.Element, target uint64, byGrid bool) {
	if el == nil {
		return
	}
	for cur := l.Back(); cur != nil; cur = cur.Prev() {
		if cur == el {
			continue
		}
		other, ok := cur.Value.(*pathEntry)
		if !ok {
			continue
		}
		otherFrame := other.used
		if byGrid {
			otherFrame = other.gridUsed
		}
		if otherFrame >= target {
			l.MoveAfter(el, cur)
			return
		}
	}
	l.MoveToFront(el)
}

func (c *pathCache) get(key uint64) *pathEntry {
	e := c.entries[key]
	if e == nil {
		return nil
	}
	c.recordTouch(e)
	e.used = c.frame
	c.lru.MoveToFront(e.elem)
	return e
}

func (c *pathCache) put(e *pathEntry) *pathEntry {
	e.used = c.frame
	e.elem = c.lru.PushFront(e)
	c.entries[e.key] = e
	if e.hasGeometry() {
		e.gridUsed = c.frame
		e.gridElem = c.gridLRU.PushFront(e)
	}
	if c.txActive {
		e.createdSeq = c.txSeq
		c.txCreated = append(c.txCreated, e)
	}
	c.resize(e)
	return e
}

// touchGrid marks e's regenerable geometry as used on the current frame.
// Callers invoke touchGrid only when cold tiles were rasterized or geometry
// was rebuilt, never on hot tile cache hits.
func (c *pathCache) touchGrid(e *pathEntry) {
	c.recordTouch(e)
	e.gridUsed = c.frame
	if !e.hasGeometry() {
		return
	}
	if e.gridElem == nil {
		e.gridElem = c.gridLRU.PushFront(e)
		return
	}
	c.gridLRU.MoveToFront(e.gridElem)
}

func (c *pathCache) resize(e *pathEntry) {
	c.recordTouch(e)
	px := e.pixelBytes()
	gr := e.geometryBytes()
	c.pixelBytes += px - e.pixelSize
	c.gridBytes += gr - e.gridSize
	e.pixelSize = px
	e.gridSize = gr
	if !e.hasGeometry() && e.gridElem != nil {
		c.gridLRU.Remove(e.gridElem)
		e.gridElem = nil
	}
}

func (c *pathCache) removeEntry(e *pathEntry) {
	if e.elem != nil {
		c.lru.Remove(e.elem)
		e.elem = nil
	}
	if e.gridElem != nil {
		c.gridLRU.Remove(e.gridElem)
		e.gridElem = nil
	}
	delete(c.entries, e.key)
	c.pixelBytes -= e.pixelSize
	c.gridBytes -= e.gridSize
	e.pixelSize = 0
	e.gridSize = 0
	if e.tiles != nil {
		e.tiles.Discard()
	}
}

func (c *pathCache) evictEntry(e *pathEntry) {
	c.removeEntry(e)
	c.evictions++
}

// releaseStaleGrids releases regenerable Tiles geometry indices from oldest
// gridUsed first when gridUsed has been idle for gridMaxIdle frames or while
// gridBytes exceeds gridBudget for entries whose geometry was not touched this
// frame (even if finished tile masks were reused on the current frame).
func (c *pathCache) releaseStaleGrids() {
	for el := c.gridLRU.Back(); el != nil; {
		e, ok := el.Value.(*pathEntry)
		el = el.Prev()
		if !ok {
			continue
		}
		idleExpired := c.frame-e.gridUsed >= c.gridMaxIdle
		overBudget := c.gridBytes > c.gridBudget && e.gridUsed != c.frame
		if !idleExpired && !overBudget {
			break
		}
		if e.tiles != nil && e.tiles.ReleaseGeometry() {
			c.gridReleases++
		}
		c.resize(e)
	}
}

// endFrame runs ADR-119 two-tier eviction at the end of a committed swap frame
// and advances the cache frame counter.
func (c *pathCache) endFrame() {
	c.releaseStaleGrids()
	for el := c.lru.Back(); el != nil; {
		e, ok := el.Value.(*pathEntry)
		if !ok {
			el = el.Prev()
			continue
		}
		if e.used == c.frame || (c.frame-e.used <= c.maxIdle && c.pixelBytes <= c.pixelBudget) {
			break
		}
		el = el.Prev()
		c.evictEntry(e)
	}
	c.frame++
}

func (c *pathCache) discardAll() {
	for _, e := range c.entries {
		if e.tiles != nil {
			e.tiles.Discard()
		}
	}
	clear(c.entries)
	c.lru.Init()
	c.gridLRU.Init()
	c.pixelBytes = 0
	c.gridBytes = 0
	c.txActive = false
	clear(c.txCreated)
	c.txCreated = c.txCreated[:0]
	clear(c.txTouched)
	c.txTouched = c.txTouched[:0]
}

type canvasHash uint64

func (h *canvasHash) word(v uint64) {
	x := (uint64(*h) ^ v) * 0x9e3779b97f4a7c15
	*h = canvasHash(x ^ x>>29)
}

func (h *canvasHash) f32(v float32) {
	if math.IsNaN(float64(v)) {
		h.word(0x7fc00000)
		return
	}
	if v == 0 {
		v = 0
	}
	h.word(uint64(math.Float32bits(v)))
}

func (h *canvasHash) f64(v float64) {
	if math.IsNaN(v) {
		h.word(0x7ff8000000000000)
		return
	}
	if v == 0 {
		v = 0
	}
	h.word(math.Float64bits(v))
}

func (h *canvasHash) q(v, origin float64) {
	d := max(-1e12, min(1e12, v-origin))
	h.word(uint64(int64(math.Round(d * 64))))
}

func (h *canvasHash) sum() uint64 {
	x := uint64(*h)
	x ^= x >> 30
	x *= 0xbf58476d1ce4e5b9
	x ^= x >> 27
	x *= 0x94d049bb133111eb
	return x ^ x>>31
}

func gradientImageKey(o *paint.Operation, vis image.Rectangle) uint64 {
	h := canvasHash(o.Key(vis))
	g := o.Paint.Gradient
	h.f64(g.X0 - float64(vis.Min.X))
	h.f64(g.Y0 - float64(vis.Min.Y))
	if !g.Radial {
		h.f64(g.X1 - g.X0)
		h.f64(g.Y1 - g.Y0)
	}
	return h.sum()
}

func affineTextKey(
	vis image.Rectangle, anchor paint.Pt,
	ag, bg, cg, dg float64,
	baseSize float32, st TextStyle, col scene.Color,
	para *text.Paragraph, clipPolys [][]paint.Pt,
) uint64 {
	h := canvasHash(0x517cc1b727220a95)
	h.word(0x54455854) // "TEXT"
	ox, oy := float64(vis.Min.X), float64(vis.Min.Y)
	h.word(uint64(vis.Dx())<<32 | uint64(uint32(vis.Dy())))
	h.q(anchor.X, ox)
	h.q(anchor.Y, oy)
	h.f64(ag)
	h.f64(bg)
	h.f64(cg)
	h.f64(dg)
	h.f32(baseSize)
	h.word(uint64(st.Align)<<8 | uint64(st.Baseline))
	h.f32(col.R)
	h.f32(col.G)
	h.f32(col.B)
	h.f32(col.A)
	h.f32(para.Baseline)
	h.f32(para.Height)
	h.word(uint64(len(para.Lines)))
	for i := range para.Lines {
		line := &para.Lines[i]
		h.f32(line.Width)
		h.f32(line.Baseline)
		h.word(uint64(len(line.Glyphs)))
		for _, g := range line.Glyphs {
			h.word(uint64(g.Face)<<32 | uint64(g.ID))
			h.f32(g.X)
			h.f32(g.Y)
			h.f32(g.Size)
		}
	}
	hashClipPolys(&h, clipPolys, ox, oy)
	return h.sum()
}

func affineImageKey(
	vis image.Rectangle, tx, ty, a, b, c, d float64,
	imgKey, imgVer uint64,
	cx0, cy0, cx1, cy1 float64,
	filter ImageFilter,
	clipPolys [][]paint.Pt,
) uint64 {
	h := canvasHash(0x517cc1b727220a95)
	h.word(0x494d4743) // "IMGC"
	ox, oy := float64(vis.Min.X), float64(vis.Min.Y)
	h.word(uint64(vis.Dx())<<32 | uint64(uint32(vis.Dy())))
	h.word(imgKey)
	h.word(imgVer)
	if filter == FilterNearest {
		h.f64(tx - ox)
		h.f64(ty - oy)
	} else {
		h.q(tx, ox)
		h.q(ty, oy)
	}
	h.f64(a)
	h.f64(b)
	h.f64(c)
	h.f64(d)
	h.f64(cx0)
	h.f64(cy0)
	h.f64(cx1)
	h.f64(cy1)
	h.word(uint64(filter))
	hashClipPolys(&h, clipPolys, ox, oy)
	return h.sum()
}

func hashClipPolys(h *canvasHash, clipPolys [][]paint.Pt, ox, oy float64) {
	h.word(uint64(len(clipPolys)))
	for _, poly := range clipPolys {
		h.word(uint64(len(poly)))
		for _, pt := range poly {
			h.q(pt.X, ox)
			h.q(pt.Y, oy)
		}
	}
}
