package gpu

import (
	"fmt"
	"math"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
	"github.com/linuxsong/ambi/internal/scene"
)

const tilePlanInlineCap = 16

// tiledImage tracks the logical grid of an oversized image whose resident tiles
// live individually in imageCache.lru. It is removed from imageCache.tiled as
// soon as its last resident tile is evicted.
type tiledImage struct {
	key     uint64
	version uint64
	srcW    int
	srcH    int
	step    int
	cols    int
	rows    int
	tiles   map[int]*imageEntry
	next    *tiledImage
}

type tileSpan struct {
	gridIdx    int
	content0   int
	content1   int
	tex0       int
	tex1       int
	srcL       float64
	srcR       float64
	dstL       float64
	dstR       float64
	visL       float64
	visR       float64
	scissor0   int64
	scissor1   int64
	innerStart bool
	innerEnd   bool
}

type tileDrawPlan struct {
	tileIndex   int
	cx, cy      int
	texX0       int
	texY0       int
	texW        int
	texH        int
	contentX0   int
	contentX1   int
	contentY0   int
	contentY1   int
	dstL, dstR  float64
	dstT, dstB  float64
	innerLeft   bool
	innerRight  bool
	innerTop    bool
	innerBottom bool
	scissor     [4]uint32
	radii       [4]float32
}

type tileGridSpec struct {
	srcW, srcH int
	step       int
	cols, rows int
	sx0, sy0   float64
	sx1, sy1   float64
	dstX, dstY float64
	dstW, dstH float64
	ps         [4]uint32
}

func (c *Context) findTiledVersion(key, version uint64) *tiledImage {
	if c.cache.tiled == nil {
		return nil
	}
	for t := c.cache.tiled[key]; t != nil; t = t.next {
		if t.version == version {
			return t
		}
	}
	return nil
}

func (c *Context) findReusableTiled(key uint64, skip *tiledImage) *tiledImage {
	if c.cache.tiled == nil {
		return nil
	}
	for t := c.cache.tiled[key]; t != nil; t = t.next {
		if t != skip && !tiledHasFrameUse(t, c.cache.frame) {
			return t
		}
	}
	return nil
}

func tiledHasFrameUse(t *tiledImage, frame uint64) bool {
	for _, e := range t.tiles {
		if e.lastUsed == frame {
			return true
		}
	}
	return false
}

func (c *Context) linkTiled(t *tiledImage) {
	if c.cache.tiled == nil {
		c.cache.tiled = map[uint64]*tiledImage{}
	}
	t.next = c.cache.tiled[t.key]
	c.cache.tiled[t.key] = t
}

func (c *Context) unlinkTiled(t *tiledImage) {
	if c.cache.tiled == nil {
		return
	}
	head := c.cache.tiled[t.key]
	if head == t {
		if t.next == nil {
			delete(c.cache.tiled, t.key)
		} else {
			c.cache.tiled[t.key] = t.next
		}
		t.next = nil
		return
	}
	for p := head; p != nil; p = p.next {
		if p.next == t {
			p.next = t.next
			t.next = nil
			return
		}
	}
}

func (c *Context) detachTileEntry(e *imageEntry) {
	t := e.owner
	delete(t.tiles, int(e.tileIndex))
	e.owner = nil
	if len(t.tiles) == 0 {
		c.unlinkTiled(t)
	}
}

func (c *Context) evictTiled(t *tiledImage) {
	for _, e := range t.tiles {
		c.evictImage(e)
	}
}

func (c *Context) evictUnusedTiledKey(key uint64) {
	if c.cache.tiled == nil {
		return
	}
	for t := c.cache.tiled[key]; t != nil; {
		next := t.next
		if !tiledHasFrameUse(t, c.cache.frame) {
			c.evictTiled(t)
		}
		t = next
	}
}

func (c *Context) evictUnusedSingleKey(key uint64) {
	for e := c.cache.entries[key]; e != nil; {
		next := e.next
		if e.lastUsed != c.cache.frame {
			c.evictImage(e)
		}
		e = next
	}
}

func (c *Context) releaseTiledKey(key uint64) {
	if c.cache.tiled == nil {
		return
	}
	for t := c.cache.tiled[key]; t != nil; t = c.cache.tiled[key] {
		c.evictTiled(t)
	}
}

// buildImageCmd handles both single-texture fast path and oversized tiled path.
func (c *Context) buildImageCmd(t *drawTarget, img *scene.Image, width, height int) error {
	if img.Src == nil {
		if e, ok := c.lookupCachedWholeImage(img.Key, img.Version); ok {
			return c.emitSingleImage(t, img, e, width, height)
		}
		if ti := c.findTiledVersion(img.Key, img.Version); ti != nil {
			return c.buildTiledImageCmd(t, img, ti.srcW, ti.srcH, ti.step, ti, width, height)
		}
		return sceneContentErr(fmt.Errorf("gpu: image key %#x version %d is not cached and has no pixels", img.Key, img.Version))
	}
	v, err := validateSourceImage(img.Key, img.Src, maxSourceImageBytes)
	if err != nil {
		return err
	}
	if v.w <= 0 || v.h <= 0 {
		c.evictUnusedSingleKey(img.Key)
		c.evictUnusedTiledKey(img.Key)
		return nil
	}
	devMax := c.imageMaxTexDim()
	if v.w <= devMax && v.h <= devMax {
		e, err := c.image(img)
		if err != nil || e == nil {
			return err
		}
		return c.emitSingleImage(t, img, e, width, height)
	}
	tileCap := min(devMax, maxImageTileCap)
	if tileCap < minTileDimension {
		return sceneContentErr(fmt.Errorf("gpu: device maxTextureDimension2D %d is too small to tile %dx%d image", devMax, v.w, v.h))
	}
	return c.buildTiledImageCmd(t, img, v.w, v.h, tileCap-2, nil, width, height)
}

func (c *Context) lookupCachedWholeImage(key, version uint64) (*imageEntry, bool) {
	ic := &c.cache
	for e := ic.entries[key]; e != nil; e = e.next {
		if e.version == version {
			e.lastUsed = ic.frame
			ic.lru.MoveToFront(e.elem)
			return e, true
		}
	}
	return nil, false
}

func (c *Context) emitSingleImage(t *drawTarget, img *scene.Image, e *imageEntry, width, height int) error {
	inst, batchBox, clipBoxForMask, extraSlack, barrier, ok := encodeImageInstance(img, t.dx, t.dy, e, disableBatching)
	if !ok {
		return nil
	}
	clipIndex, shown := c.clipForBatch(t, clipBoxForMask, extraSlack, barrier, width, height)
	if !shown {
		return nil
	}
	inst.params[1] = clipIndex
	idx := uint32(len(c.imageData))
	c.imageData = append(c.imageData, inst)
	c.imageRefs = append(c.imageRefs, imageRef{entry: e, filter: img.Filter})
	if disableBatching {
		c.appendImageRange(t.pass, idx)
		return nil
	}
	c.batch.addItem(t.pass, batchImage, uint8(img.Filter), t.physScissor, uint64(e.texture), idx, idx+1, [4]float64{batchBox.x0, batchBox.y0, batchBox.x1, batchBox.y1}, extraSlack, barrier)
	return nil
}

func (c *Context) appendImageRange(pass uint16, idx uint32) {
	if n := len(c.ranges); n > 0 {
		last := &c.ranges[n-1]
		if last.kind == scene.CmdImages && last.pass == pass && last.end == idx {
			last.end = idx + 1
			return
		}
	}
	c.ranges = append(c.ranges, cmdRange{kind: scene.CmdImages, pass: pass, start: idx, end: idx + 1})
}

func resolveSourceRect(img *scene.Image, srcW, srcH int) (sx0, sy0, sx1, sy1 float64, ok bool) {
	tw, th := float64(srcW), float64(srcH)
	if img.SrcRect == (scene.Rect{}) {
		return 0, 0, tw, th, true
	}
	rx, ry, rw, rh := float64(img.SrcRect.X), float64(img.SrcRect.Y), float64(img.SrcRect.W), float64(img.SrcRect.H)
	if math.IsNaN(rx) || math.IsNaN(ry) || math.IsNaN(rw) || math.IsNaN(rh) ||
		math.IsInf(rx, 0) || math.IsInf(ry, 0) || math.IsInf(rw, 0) || math.IsInf(rh, 0) {
		return 0, 0, 0, 0, false
	}
	sx0, sy0 = max(0.0, rx), max(0.0, ry)
	sx1, sy1 = min(tw, rx+rw), min(th, ry+rh)
	return sx0, sy0, sx1, sy1, sx1 > sx0 && sy1 > sy0
}

func clampScissorBound(v float64, lo, hi int64) int64 {
	if v <= float64(lo) {
		return lo
	}
	if v >= float64(hi) {
		return hi
	}
	return int64(v)
}

func planTileAxisSpans(srcDim, step int, s0, s1, dstOrigin, dstLen float64, ps0, ps1 int64, axisAligned bool, out []tileSpan) []tileSpan {
	stepF := float64(step)
	cMin := max(0, int(math.Floor(s0/stepF)))
	cMax := min((srcDim-1)/step, int(math.Floor(math.Nextafter(s1, s0)/stepF)))
	srcSpan := s1 - s0
	for ci := cMin; ci <= cMax; ci++ {
		content0 := ci * step
		content1 := min(content0+step, srcDim)
		tileSrcL := max(s0, float64(content0))
		tileSrcR := min(s1, float64(content1))
		if !(tileSrcR > tileSrcL) {
			continue
		}
		innerStart := tileSrcL > s0
		innerEnd := tileSrcR < s1
		fL := dstOrigin + (tileSrcL-s0)/srcSpan*dstLen
		fR := dstOrigin + (tileSrcR-s0)/srcSpan*dstLen
		span := tileSpan{
			gridIdx:    ci,
			content0:   content0,
			content1:   content1,
			tex0:       max(0, content0-1),
			tex1:       min(srcDim, content1+1),
			srcL:       tileSrcL,
			srcR:       tileSrcR,
			dstL:       fL,
			dstR:       fR,
			visL:       fL,
			visR:       fR,
			scissor0:   ps0,
			scissor1:   ps1,
			innerStart: innerStart,
			innerEnd:   innerEnd,
		}
		if axisAligned {
			if innerStart {
				kL := math.Floor(fL + 0.5)
				span.dstL = kL
				span.scissor0 = max(ps0, clampScissorBound(kL, ps0, ps1))
			}
			if innerEnd {
				kR := math.Floor(fR + 0.5)
				span.dstR = kR
				span.scissor1 = min(ps1, clampScissorBound(kR, ps0, ps1))
			}
			if !(span.dstR > span.dstL) || span.scissor1 <= span.scissor0 {
				continue
			}
			if fL-1 >= float64(span.scissor1) || fR+1 <= float64(span.scissor0) {
				continue
			}
		}
		out = append(out, span)
	}
	return out
}

func appendTilePlans(plans []tileDrawPlan, grid tileGridSpec, xSpans, ySpans []tileSpan, axisAligned bool) []tileDrawPlan {
	for _, ys := range ySpans {
		for _, xs := range xSpans {
			if axisAligned {
				scW := uint32(xs.scissor1 - xs.scissor0)
				scH := uint32(ys.scissor1 - ys.scissor0)
				if scW == 0 || scH == 0 {
					continue
				}
				plans = append(plans, tileDrawPlan{
					tileIndex:   ys.gridIdx*grid.cols + xs.gridIdx,
					cx:          xs.gridIdx,
					cy:          ys.gridIdx,
					texX0:       xs.tex0,
					texY0:       ys.tex0,
					texW:        xs.tex1 - xs.tex0,
					texH:        ys.tex1 - ys.tex0,
					contentX0:   xs.content0,
					contentX1:   xs.content1,
					contentY0:   ys.content0,
					contentY1:   ys.content1,
					dstL:        xs.dstL,
					dstR:        xs.dstR,
					dstT:        ys.dstL,
					dstB:        ys.dstR,
					innerLeft:   xs.innerStart,
					innerRight:  xs.innerEnd,
					innerTop:    ys.innerStart,
					innerBottom: ys.innerEnd,
					scissor:     [4]uint32{uint32(xs.scissor0), uint32(ys.scissor0), scW, scH},
				})
				continue
			}
			plans = append(plans, tileDrawPlan{
				tileIndex:   ys.gridIdx*grid.cols + xs.gridIdx,
				cx:          xs.gridIdx,
				cy:          ys.gridIdx,
				texX0:       xs.tex0,
				texY0:       ys.tex0,
				texW:        xs.tex1 - xs.tex0,
				texH:        ys.tex1 - ys.tex0,
				contentX0:   xs.content0,
				contentX1:   xs.content1,
				contentY0:   xs.content0,
				contentY1:   ys.content1,
				dstL:        xs.dstL,
				dstR:        xs.dstR,
				dstT:        ys.dstL,
				dstB:        ys.dstR,
				innerLeft:   xs.innerStart,
				innerRight:  xs.innerEnd,
				innerTop:    ys.innerStart,
				innerBottom: ys.innerEnd,
				scissor:     grid.ps,
			})
		}
	}
	return plans
}

// applyTiledRadii assigns each non-zero corner radius to its matching outer
// corner tile when it fits wholly inside that tile; otherwise it returns
// crossTile=true so callers switch to a single whole-image clipMaskGPU.
func applyTiledRadii(plans []tileDrawPlan, nr [4]float32) (crossTile bool) {
	if nr == [4]float32{} {
		return false
	}
	var assigned [4]bool
	for i := range plans {
		p := &plans[i]
		tw, th := p.dstR-p.dstL, p.dstB-p.dstT
		cornerMask := [4]bool{
			!p.innerLeft && !p.innerTop,
			!p.innerRight && !p.innerTop,
			!p.innerRight && !p.innerBottom,
			!p.innerLeft && !p.innerBottom,
		}
		for c := range 4 {
			if nr[c] > 0 && cornerMask[c] {
				if float64(nr[c]) > tw || float64(nr[c]) > th {
					return true
				}
				p.radii[c] = nr[c]
				assigned[c] = true
			}
		}
	}
	for c := range 4 {
		if nr[c] > 0 && !assigned[c] {
			return true
		}
	}
	return false
}

func tileClampAxisUV(s0, s1 float64, tex0, tex1, content0, content1 int, innerStart, innerEnd, nearest bool) (float32, float32) {
	texW := float64(tex1 - tex0)
	localS0 := max(s0, float64(tex0)) - float64(tex0)
	localS1 := min(s1, float64(tex1)) - float64(tex0)
	baseMin, baseMax := clampAxisUV(localS0, localS1, texW, nearest)
	if nearest {
		return baseMin, baseMax
	}
	minU, maxU := float64(baseMin), float64(baseMax)
	if innerStart {
		minU = (max(s0+0.5, float64(content0)-0.5) - float64(tex0)) / texW
	}
	if innerEnd {
		maxU = (min(s1-0.5, float64(content1)+0.5) - float64(tex0)) / texW
	}
	if maxU < minU {
		mid := float32((minU + maxU) * 0.5)
		return mid, mid
	}
	return float32(minU), float32(maxU)
}

func affineBoxAndSlack(rect [4]float32, m [4]float32) (box clipBox, extraSlack float64, barrier, ok bool) {
	if !scene.ImageAffineSafe(scene.Rect{X: rect[0], Y: rect[1], W: rect[2], H: rect[3]}, m) {
		return clipBox{}, 0, false, false
	}
	minX, minY := math.Inf(1), math.Inf(1)
	maxX, maxY := math.Inf(-1), math.Inf(-1)
	for _, corner := range [4][2]float32{{0, 0}, {rect[2], 0}, {0, rect[3]}, {rect[2], rect[3]}} {
		px := float64(rect[0]) + float64(m[0])*float64(corner[0]) + float64(m[1])*float64(corner[1])
		py := float64(rect[1]) + float64(m[2])*float64(corner[0]) + float64(m[3])*float64(corner[1])
		minX, minY = min(minX, px), min(minY, py)
		maxX, maxY = max(maxX, px), max(maxY, py)
	}
	box = clipBox{minX - 1, minY - 1, maxX + 1, maxY + 1}
	if boxHasNaN(box) {
		return clipBox{}, 0, false, false
	}
	if !boxCoordsSafe(box.x0, box.y0, box.x1, box.y1) ||
		!boxCoordsSafe(float64(rect[0]), float64(rect[1]), float64(rect[0])+float64(rect[2]), float64(rect[1])+float64(rect[3])) ||
		math.Abs(float64(m[0])) > maxSafeLinearMatrix || math.Abs(float64(m[1])) > maxSafeLinearMatrix ||
		math.Abs(float64(m[2])) > maxSafeLinearMatrix || math.Abs(float64(m[3])) > maxSafeLinearMatrix {
		return box, 0, true, true
	}
	maxIn := max(
		math.Abs(float64(rect[0])), math.Abs(float64(rect[1])),
		math.Abs(float64(rect[2])), math.Abs(float64(rect[3])),
		math.Abs(minX), math.Abs(minY), math.Abs(maxX), math.Abs(maxY), 1,
	)
	mNorm := math.Abs(float64(m[0])) + math.Abs(float64(m[1])) + math.Abs(float64(m[2])) + math.Abs(float64(m[3])) + 1
	extraSlack = 8 * mNorm * ulp32(maxIn)
	if math.IsNaN(extraSlack) || math.IsInf(extraSlack, 0) || extraSlack > maxSafeExtraSlack {
		return box, 0, true, true
	}
	return box, extraSlack, false, true
}

func encodeTileInstance(img *scene.Image, grid tileGridSpec, p *tileDrawPlan, crossTileRadii bool) (inst imageInstance, batchBox, clipBoxMask clipBox, extraSlack float64, barrier, ok bool) {
	dstL, dstR, dstT, dstB := p.dstL, p.dstR, p.dstT, p.dstB
	radii := p.radii
	if crossTileRadii {
		// Expand outer edges by 1 px so the whole-image clipMaskGPU owns the
		// single AA contour without double-darkening outer edges.
		radii = [4]float32{}
		if !p.innerLeft {
			dstL -= 1
		}
		if !p.innerRight {
			dstR += 1
		}
		if !p.innerTop {
			dstT -= 1
		}
		if !p.innerBottom {
			dstB += 1
		}
	}
	rect := [4]float32{float32(dstL), float32(dstT), float32(dstR - dstL), float32(dstB - dstT)}
	if img.HasAffine {
		m := img.Affine
		ox := float64(dstL) - grid.dstX
		oy := float64(dstT) - grid.dstY
		rect[0] = float32(grid.dstX + float64(m[0])*ox + float64(m[1])*oy)
		rect[1] = float32(grid.dstY + float64(m[2])*ox + float64(m[3])*oy)
	}
	texW, texH := float64(p.texW), float64(p.texH)
	invDstW := (grid.sx1 - grid.sx0) / grid.dstW
	invDstH := (grid.sy1 - grid.sy0) / grid.dstH
	u0 := (grid.sx0 + (dstL-grid.dstX)*invDstW - float64(p.texX0)) / texW
	u1 := (grid.sx0 + (dstR-grid.dstX)*invDstW - float64(p.texX0)) / texW
	v0 := (grid.sy0 + (dstT-grid.dstY)*invDstH - float64(p.texY0)) / texH
	v1 := (grid.sy0 + (dstB-grid.dstY)*invDstH - float64(p.texY0)) / texH
	nearest := img.Filter == scene.FilterNearest
	cMinU, cMaxU := tileClampAxisUV(grid.sx0, grid.sx1, p.texX0, p.texX0+p.texW, p.contentX0, p.contentX1, p.innerLeft, p.innerRight, nearest)
	cMinV, cMaxV := tileClampAxisUV(grid.sy0, grid.sy1, p.texY0, p.texY0+p.texH, p.contentY0, p.contentY1, p.innerTop, p.innerBottom, nearest)
	var nearestF float32
	if nearest {
		nearestF = 1
	}
	if !img.HasAffine {
		if !scene.ImageRectSafe(scene.Rect{X: rect[0], Y: rect[1], W: rect[2], H: rect[3]}) {
			return inst, batchBox, clipBoxMask, 0, false, false
		}
		if !disableBatching && rectHasNaN(rect) {
			return inst, batchBox, clipBoxMask, 0, false, false
		}
		x0, y0, x1, y1, rBarrier := rectBoundsAndBarrier(rect)
		inst = imageInstance{
			rect:    rect,
			radii:   radii,
			params:  [4]float32{min(img.Opacity, 1), -1, nearestF, 0},
			srcUV:   [4]float32{float32(u0), float32(v0), float32(u1), float32(v1)},
			clampUV: [4]float32{cMinU, cMinV, cMaxU, cMaxV},
			xform:   [4]float32{1, 0, 0, 1},
		}
		return inst, clipBox{x0, y0, x1, y1}, rectBox(rect[0], rect[1], rect[2], rect[3], 1), 0, rBarrier, true
	}
	box, extra, aBarrier, valid := affineBoxAndSlack(rect, img.Affine)
	if !valid {
		return inst, batchBox, clipBoxMask, 0, false, false
	}
	inst = imageInstance{
		rect:    rect,
		params:  [4]float32{min(img.Opacity, 1), -1, nearestF, 1},
		srcUV:   [4]float32{float32(u0), float32(v0), float32(u1), float32(v1)},
		clampUV: [4]float32{cMinU, cMinV, cMaxU, cMaxV},
		xform:   img.Affine,
	}
	return inst, box, box, extra, aBarrier, true
}

func (c *Context) filterVisibleAffineTiles(plans []tileDrawPlan, img *scene.Image, grid tileGridSpec, width, height int, t *drawTarget) []tileDrawPlan {
	kept := plans[:0]
	tw, th := c.targetSize(t, width, height)
	m := img.Affine
	for i := range plans {
		p := &plans[i]
		ox := p.dstL - grid.dstX
		oy := p.dstT - grid.dstY
		rect := [4]float32{
			float32(grid.dstX + float64(m[0])*ox + float64(m[1])*oy),
			float32(grid.dstY + float64(m[2])*ox + float64(m[3])*oy),
			float32(p.dstR - p.dstL),
			float32(p.dstB - p.dstT),
		}
		box, extra, barrier, valid := affineBoxAndSlack(rect, m)
		if !valid {
			continue
		}
		if !barrier {
			if _, _, vis := clampBoxToPixels([4]float64{box.x0, box.y0, box.x1, box.y1}, extra, grid.ps, tw, th); !vis {
				continue
			}
		}
		kept = append(kept, *p)
	}
	return kept
}

func (c *Context) buildTiledImageCmd(t *drawTarget, img *scene.Image, srcW, srcH, step int, cached *tiledImage, width, height int) error {
	sx0, sy0, sx1, sy1, ok := resolveSourceRect(img, srcW, srcH)
	if !ok {
		return nil
	}
	b := img.Bounds
	wholeRect := [4]float32{b.X + t.dx, b.Y + t.dy, b.W, b.H}
	if !img.HasAffine {
		if !scene.ImageRectSafe(scene.Rect{X: wholeRect[0], Y: wholeRect[1], W: wholeRect[2], H: wholeRect[3]}) ||
			(!disableBatching && rectHasNaN(wholeRect)) {
			return nil
		}
	} else if !scene.ImageAffineSafe(scene.Rect{X: wholeRect[0], Y: wholeRect[1], W: wholeRect[2], H: wholeRect[3]}, img.Affine) {
		return nil
	}
	cols := (srcW + step - 1) / step
	rows := (srcH + step - 1) / step
	grid := tileGridSpec{
		srcW: srcW, srcH: srcH, step: step, cols: cols, rows: rows,
		sx0: sx0, sy0: sy0, sx1: sx1, sy1: sy1,
		dstX: float64(wholeRect[0]), dstY: float64(wholeRect[1]),
		dstW: float64(wholeRect[2]), dstH: float64(wholeRect[3]),
		ps: t.physScissor,
	}
	var xBuf, yBuf [tilePlanInlineCap]tileSpan
	psX0, psX1 := int64(t.physScissor[0]), int64(t.physScissor[0])+int64(t.physScissor[2])
	psY0, psY1 := int64(t.physScissor[1]), int64(t.physScissor[1])+int64(t.physScissor[3])
	xSpans := planTileAxisSpans(srcW, step, sx0, sx1, grid.dstX, grid.dstW, psX0, psX1, !img.HasAffine, xBuf[:0])
	ySpans := planTileAxisSpans(srcH, step, sy0, sy1, grid.dstY, grid.dstH, psY0, psY1, !img.HasAffine, yBuf[:0])
	if len(xSpans) == 0 || len(ySpans) == 0 {
		return nil
	}
	var planBuf [tilePlanInlineCap]tileDrawPlan
	plans := appendTilePlans(planBuf[:0], grid, xSpans, ySpans, !img.HasAffine)
	if img.HasAffine {
		plans = c.filterVisibleAffineTiles(plans, img, grid, width, height, t)
	}
	if len(plans) == 0 {
		return nil
	}
	var nr [4]float32
	crossTileRadii := false
	if !img.HasAffine {
		nr = scene.NormalizeRadii(b, img.Radii)
		crossTileRadii = applyTiledRadii(plans, nr)
	}
	ti, reusable, err := c.selectTiledSet(img, grid, cached, len(plans))
	if err != nil {
		return err
	}
	emitErr := c.emitTiledPlans(t, img, grid, ti, reusable, cached != nil, plans, nr, crossTileRadii, width, height)
	if emitErr != nil {
		if cached == nil && len(ti.tiles) == 0 {
			c.unlinkTiled(ti)
		}
		return emitErr
	}
	if cached == nil && len(ti.tiles) == 0 {
		c.unlinkTiled(ti)
	}
	if reusable != nil {
		c.evictTiled(reusable)
	}
	return nil
}

func (c *Context) selectTiledSet(img *scene.Image, grid tileGridSpec, cached *tiledImage, planCount int) (active, reusable *tiledImage, err error) {
	if cached != nil {
		return cached, nil, nil
	}
	if ti := c.findTiledVersion(img.Key, img.Version); ti != nil {
		if ti.srcW == grid.srcW && ti.srcH == grid.srcH && ti.step == grid.step {
			return ti, nil, nil
		}
		if tiledHasFrameUse(ti, c.cache.frame) {
			return nil, nil, sceneContentErr(fmt.Errorf("gpu: image key %#x version %d changed geometry within one frame", img.Key, img.Version))
		}
		c.evictTiled(ti)
	}
	c.evictUnusedSingleKey(img.Key)
	reusable = c.findReusableTiled(img.Key, nil)
	active = &tiledImage{
		key: img.Key, version: img.Version,
		srcW: grid.srcW, srcH: grid.srcH, step: grid.step,
		cols: grid.cols, rows: grid.rows,
		tiles: make(map[int]*imageEntry, planCount),
	}
	c.linkTiled(active)
	return active, reusable, nil
}

func (c *Context) resolveTile(active, reusable *tiledImage, cachedOnly bool, img *scene.Image, p *tileDrawPlan) (*imageEntry, error) {
	ic := &c.cache
	if e := active.tiles[p.tileIndex]; e != nil {
		e.lastUsed = ic.frame
		ic.lru.MoveToFront(e.elem)
		return e, nil
	}
	if cachedOnly {
		return nil, sceneContentErr(fmt.Errorf("gpu: image key %#x version %d tile %d is not cached and has no pixels", img.Key, img.Version, p.tileIndex))
	}
	extent := webgpu.Extent3D{Width: uint32(p.texW), Height: uint32(p.texH), DepthOrArrayLayers: 1}
	var e *imageEntry
	if reusable != nil {
		if cand := reusable.tiles[p.tileIndex]; cand != nil && cand.extent == extent && cand.lastUsed != ic.frame {
			c.detachTileEntry(cand)
			cand.owner = active
			active.tiles[p.tileIndex] = cand
			e = cand
		}
	}
	if e == nil {
		var err error
		e, err = c.makeImage(img.Key, extent, int32(p.tileIndex), active)
		if err != nil {
			return nil, err
		}
		active.tiles[p.tileIndex] = e
	}
	c.writeImageRegion(e.texture, img.Src, p.texX0, p.texY0, p.texW, p.texH)
	e.version, e.lastUsed = img.Version, ic.frame
	ic.lru.MoveToFront(e.elem)
	c.stats.ImageUploads++
	c.stats.ImageBytes += e.bytes
	return e, nil
}

func (c *Context) appendCrossTileClipMask(parentIdx int32, rect [4]float32, radii [4]float32) (float32, error) {
	depth := 0
	for p := parentIdx; p >= 0; p = int32(c.clipMasks[p].meta[0]) {
		depth++
	}
	if depth >= scene.MaxClipMaskDepth {
		return 0, sceneContentErr(fmt.Errorf("gpu: tiled rounded image exceeds max clip mask depth %d", scene.MaxClipMaskDepth))
	}
	idx := int32(len(c.clipMasks))
	c.clipMasks = append(c.clipMasks, clipMaskGPU{
		rect:  rect,
		radii: radii,
		meta:  [4]float32{float32(parentIdx), 0, 0, 0},
	})
	return float32(idx), nil
}

func (c *Context) emitTiledPlans(t *drawTarget, img *scene.Image, grid tileGridSpec, active, reusable *tiledImage, cachedOnly bool, plans []tileDrawPlan, nr [4]float32, crossTileRadii bool, width, height int) error {
	wholeMaskRect := [4]float32{float32(grid.dstX), float32(grid.dstY), float32(grid.dstW), float32(grid.dstH)}
	lastParent := int32(-2)
	var lastMaskIdx float32
	curUnbatchedScissor := t.physScissor
	scissorChanged := false
	for i := range plans {
		p := &plans[i]
		inst, batchBox, clipBoxForMask, extraSlack, barrier, ok := encodeTileInstance(img, grid, p, crossTileRadii)
		if !ok {
			continue
		}
		clipIndex, shown := c.clipForBatch(t, clipBoxForMask, extraSlack, barrier, width, height)
		if !shown {
			continue
		}
		if crossTileRadii {
			parentIdx := int32(clipIndex)
			if parentIdx != lastParent {
				var err error
				lastMaskIdx, err = c.appendCrossTileClipMask(parentIdx, wholeMaskRect, nr)
				if err != nil {
					return err
				}
				lastParent = parentIdx
			}
			clipIndex = lastMaskIdx
		}
		e, err := c.resolveTile(active, reusable, cachedOnly, img, p)
		if err != nil {
			return err
		}
		inst.params[1] = clipIndex
		idx := uint32(len(c.imageData))
		c.imageData = append(c.imageData, inst)
		c.imageRefs = append(c.imageRefs, imageRef{entry: e, filter: img.Filter})
		if disableBatching {
			if p.scissor != curUnbatchedScissor {
				c.appendScissorRange(t.pass, p.scissor)
				curUnbatchedScissor = p.scissor
				scissorChanged = true
			}
			c.appendImageRange(t.pass, idx)
			continue
		}
		c.batch.addItem(t.pass, batchImage, uint8(img.Filter), p.scissor, uint64(e.texture), idx, idx+1, [4]float64{batchBox.x0, batchBox.y0, batchBox.x1, batchBox.y1}, extraSlack, barrier)
	}
	if disableBatching && scissorChanged && curUnbatchedScissor != t.physScissor {
		c.appendScissorRange(t.pass, t.physScissor)
	}
	return nil
}

func (c *Context) appendScissorRange(pass uint16, sc [4]uint32) {
	si := uint32(len(c.scissors))
	c.scissors = append(c.scissors, sc)
	c.ranges = append(c.ranges, cmdRange{kind: cmdScissor, pass: pass, start: si, end: si + 1})
}
