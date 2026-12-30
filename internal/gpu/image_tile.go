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
	gridIdx  int
	tex0     int
	tex1     int
	dstL     float64
	dstR     float64
	local0   float32
	local1   float32
	scissor0 int64
	scissor1 int64
}

type tileDrawPlan struct {
	tileIndex    int
	texX0        int
	texY0        int
	texW         int
	texH         int
	dstL         float64
	dstR         float64
	dstT         float64
	dstB         float64
	localBounds  [4]float32
	clipEdgeMask uint8
	scissor      [4]uint32
}

type tileGridSpec struct {
	srcW, srcH     int
	step           int
	cols, rows     int
	sx0, sy0       float64
	sx1, sy1       float64
	dstX, dstY     float64
	dstW, dstH     float64
	wholeW, wholeH float32
	ps             [4]uint32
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
func (c *Context) buildImageCmd(t *drawTarget, img *scene.Image, width, height int, workingSpace webgpu.SurfaceColorSpace) error {
	if img.Src == nil {
		if e, ok := c.lookupCachedWholeImage(img.Key, img.Version); ok {
			return c.emitSingleImage(t, img, e, width, height, workingSpace)
		}
		if ti := c.findTiledVersion(img.Key, img.Version); ti != nil {
			return c.buildTiledImageCmd(t, img, ti.srcW, ti.srcH, ti.step, ti, width, height, workingSpace)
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
		return c.emitSingleImage(t, img, e, width, height, workingSpace)
	}
	tileCap := min(devMax, maxImageTileCap)
	if tileCap < minTileDimension {
		return sceneContentErr(fmt.Errorf("gpu: device maxTextureDimension2D %d is too small to tile %dx%d image", devMax, v.w, v.h))
	}
	return c.buildTiledImageCmd(t, img, v.w, v.h, tileCap-2, nil, width, height, workingSpace)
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

func (c *Context) emitSingleImage(t *drawTarget, img *scene.Image, e *imageEntry, width, height int, workingSpace webgpu.SurfaceColorSpace) error {
	tw, th := c.targetSize(t, width, height)
	inst, batchBox, clipBoxForMask, extraSlack, barrier, ok := encodeImageInstance(img, t.dx, t.dy, e, disableBatching, workingSpace, tw, th)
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

func quantizeInnerStart(fL, dstOrigin, dstEnd float64, ps0, ps1 int64) (dstL float64, sc0 int64) {
	kL := math.Floor(fL + 0.5)
	if kL <= dstOrigin {
		return dstOrigin, ps0
	}
	if kL >= dstEnd {
		return dstEnd, ps0
	}
	return kL, max(ps0, clampScissorBound(kL, ps0, ps1))
}

func quantizeInnerEnd(fR, dstOrigin, dstEnd float64, ps0, ps1 int64) (dstR float64, sc1 int64) {
	kR := math.Floor(fR + 0.5)
	if kR >= dstEnd {
		return dstEnd, ps1
	}
	if kR <= dstOrigin {
		return dstOrigin, ps1
	}
	return kR, min(ps1, clampScissorBound(kR, ps0, ps1))
}

func tileLocalSplit(tileSrc, s0, s1 float64, wholeLen float32) float32 {
	if tileSrc <= s0 {
		return 0
	}
	if tileSrc >= s1 {
		return wholeLen
	}
	return float32(float64(wholeLen) * ((tileSrc - s0) / (s1 - s0)))
}

func planTileAxisSpans(srcDim, step int, s0, s1, dstOrigin, dstLen float64, ps0, ps1 int64, axisAligned bool, out []tileSpan) []tileSpan {
	stepF := float64(step)
	cMin := max(0, int(math.Floor(s0/stepF)))
	cMax := min((srcDim-1)/step, int(math.Floor(math.Nextafter(s1, s0)/stepF)))
	srcSpan := s1 - s0
	dstEnd := dstOrigin + dstLen
	wholeLen := float32(dstLen)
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
			gridIdx:  ci,
			tex0:     max(0, content0-1),
			tex1:     min(srcDim, content1+1),
			dstL:     fL,
			dstR:     fR,
			scissor0: ps0,
			scissor1: ps1,
		}
		if axisAligned {
			if innerStart {
				span.dstL, span.scissor0 = quantizeInnerStart(fL, dstOrigin, dstEnd, ps0, ps1)
			}
			if innerEnd {
				span.dstR, span.scissor1 = quantizeInnerEnd(fR, dstOrigin, dstEnd, ps0, ps1)
			}
			if !(span.dstR > span.dstL) || span.scissor1 <= span.scissor0 {
				continue
			}
			if span.dstL-1 >= float64(span.scissor1) || span.dstR+1 <= float64(span.scissor0) {
				continue
			}
		} else {
			span.local0 = tileLocalSplit(tileSrcL, s0, s1, wholeLen)
			span.local1 = tileLocalSplit(tileSrcR, s0, s1, wholeLen)
			if !(span.local1 > span.local0) {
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
			scissor := grid.ps
			var localBounds [4]float32
			var clipEdgeMask uint8
			if axisAligned {
				scW := uint32(xs.scissor1 - xs.scissor0)
				scH := uint32(ys.scissor1 - ys.scissor0)
				if scW == 0 || scH == 0 {
					continue
				}
				scissor = [4]uint32{uint32(xs.scissor0), uint32(ys.scissor0), scW, scH}
			} else {
				localBounds = [4]float32{xs.local0, ys.local0, xs.local1, ys.local1}
				if xs.local0 > 0 {
					clipEdgeMask |= imageClipLeft
				}
				if xs.local1 < grid.wholeW {
					clipEdgeMask |= imageClipRight
				}
				if ys.local0 > 0 {
					clipEdgeMask |= imageClipTop
				}
				if ys.local1 < grid.wholeH {
					clipEdgeMask |= imageClipBottom
				}
			}
			plans = append(plans, tileDrawPlan{
				tileIndex:    ys.gridIdx*grid.cols + xs.gridIdx,
				texX0:        xs.tex0,
				texY0:        ys.tex0,
				texW:         xs.tex1 - xs.tex0,
				texH:         ys.tex1 - ys.tex0,
				dstL:         xs.dstL,
				dstR:         xs.dstR,
				dstT:         ys.dstL,
				dstB:         ys.dstR,
				localBounds:  localBounds,
				clipEdgeMask: clipEdgeMask,
				scissor:      scissor,
			})
		}
	}
	return plans
}

// tileClampAxisUV maps the global valid sample interval into a tile's local
// texture coordinates. Outer edges retain the SrcRect half-texel clamp while
// internal seams automatically open to the real 1 px gutter texel center.
func tileClampAxisUV(s0, s1 float64, tex0, tex1 int, nearest bool) (float32, float32) {
	texW := float64(tex1 - tex0)
	if nearest {
		localS0 := max(s0, float64(tex0)) - float64(tex0)
		localS1 := min(s1, float64(tex1)) - float64(tex0)
		return clampAxisUV(localS0, localS1, texW, true)
	}
	tMin := float64(tex0) + 0.5
	tMax := float64(tex1) - 0.5
	if s1-s0 <= 1 {
		gMid := min(max((s0+s1)*0.5, tMin), tMax)
		u := float32((gMid - float64(tex0)) / texW)
		return u, u
	}
	gMin := max(s0+0.5, tMin)
	gMax := min(s1-0.5, tMax)
	if gMax < gMin {
		gMid := min(max((gMin+gMax)*0.5, tMin), tMax)
		u := float32((gMid - float64(tex0)) / texW)
		return u, u
	}
	return float32((gMin - float64(tex0)) / texW), float32((gMax - float64(tex0)) / texW)
}

const (
	affineMinDet32   float32 = 1.1920928955078125e-7
	affineG4         float32 = 2.3841886e-7
	affineF32Up      float32 = 1.000001
	affineAbsGuard   float32 = 1e-30
	affineMaxSafeErr float32 = 1e30
)

type affineBoxF32Result struct {
	box   clipBox
	lxMax float64
	lyMax float64
	tMax  float64
	det   float32
	valid bool
}

func absF32(v float32) float32 {
	if v < 0 {
		return -v
	}
	return v
}

func safeAffineMarginF32(e, wholeSpan float32) float32 {
	if e >= 0 && e < affineMaxSafeErr {
		return max(1.0, e)
	}
	return max(1.0, wholeSpan)
}

func affineCornerBoundsF32(rect, m [4]float32, lx0, ly0, lx1, ly1 float32) (minX, minY, maxX, maxY float32) {
	rx, ry := rect[0], rect[1]
	a, b, c, d := m[0], m[1], m[2], m[3]
	p00x, p00y := rx+a*lx0+b*ly0, ry+c*lx0+d*ly0
	p10x, p10y := rx+a*lx1+b*ly0, ry+c*lx1+d*ly0
	p01x, p01y := rx+a*lx0+b*ly1, ry+c*lx0+d*ly1
	p11x, p11y := rx+a*lx1+b*ly1, ry+c*lx1+d*ly1
	minX = min(min(p00x, p10x), min(p01x, p11x))
	minY = min(min(p00y, p10y), min(p01y, p11y))
	maxX = max(max(p00x, p10x), max(p01x, p11x))
	maxY = max(max(p00y, p10y), max(p01y, p11y))
	return minX, minY, maxX, maxY
}

// evalAffineBoxF32 mirrors vs_image's float32 certified residual envelope for a
// specific candidate determinant (non-FMA or either FMA contraction), using
// reconstructed mRec to match fs_image's q0..q3 corners bitwise and float64
// residual bounds (2*affineG4) to cover any FMA contraction inside rho0/rho1.
func evalAffineBoxF32(wholeRect, localBounds, m [4]float32, clipEdgeMask uint8, vpW, vpH float32, det float32) affineBoxF32Result {
	if !(absF32(det) >= affineMinDet32) {
		return affineBoxF32Result{}
	}
	a, b, c, d := m[0], m[1], m[2], m[3]
	invX, invY, invZ, invW := d/det, -b/det, -c/det, a/det
	padX := float32(math.Hypot(float64(invX), float64(invY)))
	padY := float32(math.Hypot(float64(invZ), float64(invW)))
	lx0, ly0, lx1, ly1 := localBounds[0], localBounds[1], localBounds[2], localBounds[3]
	if clipEdgeMask&imageClipLeft == 0 {
		lx0 = min(lx0, -padX)
	}
	if clipEdgeMask&imageClipRight == 0 {
		lx1 = max(lx1, wholeRect[2]+padX)
	}
	if clipEdgeMask&imageClipTop == 0 {
		ly0 = min(ly0, -padY)
	}
	if clipEdgeMask&imageClipBottom == 0 {
		ly1 = max(ly1, wholeRect[3]+padY)
	}
	tMinX, tMinY, tMaxX, tMaxY := affineCornerBoundsF32(wholeRect, m, lx0, ly0, lx1, ly1)
	mRecX, mRecY, mRecZ, mRecW := invW*det, -invY*det, -invZ*det, invX*det
	w00x, w00y := wholeRect[0], wholeRect[1]
	w10x, w10y := w00x+mRecX*wholeRect[2], w00y+mRecZ*wholeRect[2]
	w01x, w01y := w00x+mRecY*wholeRect[3], w00y+mRecW*wholeRect[3]
	w11x, w11y := w10x+(w01x-w00x), w10y+(w01y-w00y)
	wPadX := max(2.0, (affineG4*(absF32(wholeRect[0])+absF32(mRecX)*wholeRect[2]+absF32(mRecY)*wholeRect[3])+affineAbsGuard)*affineF32Up)
	wPadY := max(2.0, (affineG4*(absF32(wholeRect[1])+absF32(mRecZ)*wholeRect[2]+absF32(mRecW)*wholeRect[3])+affineAbsGuard)*affineF32Up)
	wholeMinX := min(min(w00x, w10x), min(w01x, w11x)) - wPadX
	wholeMinY := min(min(w00y, w10y), min(w01y, w11y)) - wPadY
	wholeMaxX := max(max(w00x, w10x), max(w01x, w11x)) + wPadX
	wholeMaxY := max(max(w00y, w10y), max(w01y, w11y)) + wPadY

	clampedMinX, clampedMinY := max(wholeMinX, 0), max(wholeMinY, 0)
	clampedMaxX, clampedMaxY := min(wholeMaxX, vpW), min(wholeMaxY, vpH)
	var tx, ty float32
	if clampedMinX <= clampedMaxX && clampedMinY <= clampedMaxY {
		tx = max(absF32(clampedMinX-wholeRect[0]), absF32(clampedMaxX-wholeRect[0]))
		ty = max(absF32(clampedMinY-wholeRect[1]), absF32(clampedMaxY-wholeRect[1]))
	}
	tMax := max(tx, ty)

	absA, absB, absC, absD := absF32(a), absF32(b), absF32(c), absF32(d)
	absE, absF, absG, absH := absF32(invX), absF32(invY), absF32(invZ), absF32(invW)
	elx := affineG4*(absE*tx+absF*ty) + affineAbsGuard
	ely := affineG4*(absG*tx+absH*ty) + affineAbsGuard
	a64, b64, c64, d64 := float64(a), float64(b), float64(c), float64(d)
	e64, f64, g64, h64 := float64(invX), float64(invY), float64(invZ), float64(invW)
	g464 := float64(affineG4)
	ag64 := float64(affineAbsGuard)
	rho0 := float32((math.Abs((a64*e64+b64*g64)-1) + 2*g464*(math.Abs(a64*e64)+math.Abs(b64*g64)+1) +
		math.Abs(a64*f64+b64*h64) + 2*g464*(math.Abs(a64*f64)+math.Abs(b64*h64)) + ag64) * float64(affineF32Up))
	rho1 := float32((math.Abs(c64*e64+d64*g64) + 2*g464*(math.Abs(c64*e64)+math.Abs(d64*g64)) +
		math.Abs((c64*f64+d64*h64)-1) + 2*g464*(math.Abs(c64*f64)+math.Abs(d64*h64)+1) + ag64) * float64(affineF32Up))
	lxMax := max(absF32(lx0), absF32(lx1))
	lyMax := max(absF32(ly0), absF32(ly1))
	vx := affineG4*(absF32(wholeRect[0])+absA*lxMax+absB*lyMax) + affineAbsGuard
	vy := affineG4*(absF32(wholeRect[1])+absC*lxMax+absD*lyMax) + affineAbsGuard
	ex := (absA*elx + absB*ely + rho0*tMax + vx) * affineF32Up
	ey := (absC*elx + absD*ely + rho1*tMax + vy) * affineF32Up
	marginX := safeAffineMarginF32(ex, wholeMaxX-wholeMinX)
	marginY := safeAffineMarginF32(ey, wholeMaxY-wholeMinY)

	box := clipBox{
		x0: float64(max(tMinX-marginX, wholeMinX)),
		y0: float64(max(tMinY-marginY, wholeMinY)),
		x1: float64(min(tMaxX+marginX, wholeMaxX)),
		y1: float64(min(tMaxY+marginY, wholeMaxY)),
	}
	return affineBoxF32Result{
		box:   box,
		lxMax: float64(lxMax),
		lyMax: float64(lyMax),
		tMax:  float64(tMax),
		det:   det,
		valid: true,
	}
}

// affineBoxAndSlack evaluates all three legal IEEE-754 float32 determinant
// contractions (non-FMA, fma(a,d,-fl32(b*c)), fma(-b,c,fl32(a*d))) and returns
// their conservative float64 union. Callers pass c.targetSize(t, width, height)
// so pooled layer passes match the viewport.size bound seen by vs_image.
func affineBoxAndSlack(wholeRect, localBounds, m [4]float32, clipEdgeMask uint8, targetW, targetH int) (box clipBox, extraSlack float64, barrier, ok bool) {
	if !scene.ImageAffineSafe(scene.Rect{X: wholeRect[0], Y: wholeRect[1], W: wholeRect[2], H: wholeRect[3]}, m) {
		return clipBox{}, 0, false, false
	}
	a, b, c, d := m[0], m[1], m[2], m[3]
	vpW, vpH := float32(max(targetW, 0)), float32(max(targetH, 0))
	dets := [3]float32{
		(a * d) - (b * c),
		float32(math.FMA(float64(a), float64(d), -float64(b*c))),
		float32(math.FMA(-float64(b), float64(c), float64(a*d))),
	}
	det64 := float64(a)*float64(d) - float64(b)*float64(c)
	haveValid := false
	var lxMax, lyMax, tMax, detMin, detErrMax float64
	for _, det := range dets {
		r := evalAffineBoxF32(wholeRect, localBounds, m, clipEdgeMask, vpW, vpH, det)
		if !r.valid {
			barrier = true
			continue
		}
		absDet := math.Abs(float64(r.det))
		errDet := math.Abs(float64(r.det) - det64)
		if !haveValid {
			box, lxMax, lyMax, tMax, detMin, detErrMax = r.box, r.lxMax, r.lyMax, r.tMax, absDet, errDet
			haveValid = true
			continue
		}
		box = clipBox{
			x0: min(box.x0, r.box.x0),
			y0: min(box.y0, r.box.y0),
			x1: max(box.x1, r.box.x1),
			y1: max(box.y1, r.box.y1),
		}
		lxMax = max(lxMax, r.lxMax)
		lyMax = max(lyMax, r.lyMax)
		tMax = max(tMax, r.tMax)
		detMin = min(detMin, absDet)
		detErrMax = max(detErrMax, errDet)
	}
	if !haveValid || boxHasNaN(box) {
		return clipBox{}, 0, false, false
	}
	if !boxCoordsSafe(box.x0, box.y0, box.x1, box.y1) ||
		!boxCoordsSafe(float64(wholeRect[0]), float64(wholeRect[1]), float64(wholeRect[0])+float64(wholeRect[2]), float64(wholeRect[1])+float64(wholeRect[3])) ||
		math.Abs(float64(a)) > maxSafeLinearMatrix || math.Abs(float64(b)) > maxSafeLinearMatrix ||
		math.Abs(float64(c)) > maxSafeLinearMatrix || math.Abs(float64(d)) > maxSafeLinearMatrix {
		return box, 0, true, true
	}
	maxIn := max(
		math.Abs(float64(wholeRect[0])), math.Abs(float64(wholeRect[1])),
		math.Abs(float64(wholeRect[2])), math.Abs(float64(wholeRect[3])),
		math.Abs(box.x0), math.Abs(box.y0), math.Abs(box.x1), math.Abs(box.y1),
		lxMax, lyMax, 1,
	)
	detRelErr := detErrMax / detMin
	mNorm := math.Abs(float64(a)) + math.Abs(float64(b)) + math.Abs(float64(c)) + math.Abs(float64(d)) + 1
	extraSlack = 8*mNorm*ulp32(maxIn) + detRelErr*(tMax+1)
	if math.IsNaN(extraSlack) || math.IsInf(extraSlack, 0) || extraSlack > maxSafeExtraSlack {
		return box, 0, true, true
	}
	return box, extraSlack, barrier, true
}

func encodeTileInstance(img *scene.Image, grid tileGridSpec, p *tileDrawPlan, nr [4]float32, workingSpace webgpu.SurfaceColorSpace, targetW, targetH int) (inst imageInstance, batchBox, clipBoxMask clipBox, extraSlack float64, barrier, ok bool) {
	texW, texH := float64(p.texW), float64(p.texH)
	nearest := img.Filter == scene.FilterNearest
	colorXform := resolveImageColorXform(img.ColorSpace, workingSpace)
	cMinU, cMaxU := tileClampAxisUV(grid.sx0, grid.sx1, p.texX0, p.texX0+p.texW, nearest)
	cMinV, cMaxV := tileClampAxisUV(grid.sy0, grid.sy1, p.texY0, p.texY0+p.texH, nearest)
	if !img.HasAffine {
		tileRect := [4]float32{float32(p.dstL), float32(p.dstT), float32(p.dstR - p.dstL), float32(p.dstB - p.dstT)}
		if !scene.ImageRectSafe(scene.Rect{X: tileRect[0], Y: tileRect[1], W: tileRect[2], H: tileRect[3]}) ||
			(!disableBatching && rectHasNaN(tileRect)) {
			return inst, batchBox, clipBoxMask, 0, false, false
		}
		rect := tileRect
		var u0, u1, v0, v1 float64
		if nr != [4]float32{} {
			// Pass the whole image rect and normalized radii directly so native
			// fs_image sd_round_rect4 owns the exact contour without adding any
			// clipMaskGPU (safe even at scene.MaxClipMaskDepth=32). Tile p.scissor
			// restricts rasterization to this tile's exact integer pixel bounds.
			rect = [4]float32{float32(grid.dstX), float32(grid.dstY), grid.wholeW, grid.wholeH}
			u0 = (grid.sx0 - float64(p.texX0)) / texW
			u1 = (grid.sx1 - float64(p.texX0)) / texW
			v0 = (grid.sy0 - float64(p.texY0)) / texH
			v1 = (grid.sy1 - float64(p.texY0)) / texH
		} else {
			invDstW := (grid.sx1 - grid.sx0) / grid.dstW
			invDstH := (grid.sy1 - grid.sy0) / grid.dstH
			u0 = (grid.sx0 + (p.dstL-grid.dstX)*invDstW - float64(p.texX0)) / texW
			u1 = (grid.sx0 + (p.dstR-grid.dstX)*invDstW - float64(p.texX0)) / texW
			v0 = (grid.sy0 + (p.dstT-grid.dstY)*invDstH - float64(p.texY0)) / texH
			v1 = (grid.sy0 + (p.dstB-grid.dstY)*invDstH - float64(p.texY0)) / texH
		}
		x0, y0, x1, y1, rBarrier := rectBoundsAndBarrier(rect)
		inst = imageInstance{
			rect:    rect,
			radii:   nr,
			params:  [4]float32{min(img.Opacity, 1), -1, encodeImageFlags(0, nearest, false, colorXform), 0},
			srcUV:   [4]float32{float32(u0), float32(v0), float32(u1), float32(v1)},
			clampUV: [4]float32{cMinU, cMinV, cMaxU, cMaxV},
			xform:   [4]float32{1, 0, 0, 1},
		}
		return inst, clipBox{x0, y0, x1, y1}, rectBox(tileRect[0], tileRect[1], tileRect[2], tileRect[3], 1), 0, rBarrier, true
	}
	m := img.Affine
	wholeRect := [4]float32{float32(grid.dstX), float32(grid.dstY), grid.wholeW, grid.wholeH}
	box, extra, aBarrier, valid := affineBoxAndSlack(wholeRect, p.localBounds, m, p.clipEdgeMask, targetW, targetH)
	if !valid {
		return inst, batchBox, clipBoxMask, 0, false, false
	}
	u0 := (grid.sx0 - float64(p.texX0)) / texW
	u1 := (grid.sx1 - float64(p.texX0)) / texW
	v0 := (grid.sy0 - float64(p.texY0)) / texH
	v1 := (grid.sy1 - float64(p.texY0)) / texH
	inst = imageInstance{
		rect:    wholeRect,
		radii:   p.localBounds,
		params:  [4]float32{min(img.Opacity, 1), -1, encodeImageFlags(p.clipEdgeMask, nearest, true, colorXform), 0},
		srcUV:   [4]float32{float32(u0), float32(v0), float32(u1), float32(v1)},
		clampUV: [4]float32{cMinU, cMinV, cMaxU, cMaxV},
		xform:   m,
	}
	return inst, box, box, extra, aBarrier, true
}

func (c *Context) filterVisibleAffineTiles(plans []tileDrawPlan, img *scene.Image, grid tileGridSpec, width, height int, t *drawTarget) []tileDrawPlan {
	kept := plans[:0]
	tw, th := c.targetSize(t, width, height)
	m := img.Affine
	wholeRect := [4]float32{float32(grid.dstX), float32(grid.dstY), grid.wholeW, grid.wholeH}
	for i := range plans {
		p := &plans[i]
		box, extra, barrier, valid := affineBoxAndSlack(wholeRect, p.localBounds, m, p.clipEdgeMask, tw, th)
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

func (c *Context) buildTiledImageCmd(t *drawTarget, img *scene.Image, srcW, srcH, step int, cached *tiledImage, width, height int, workingSpace webgpu.SurfaceColorSpace) error {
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
		wholeW: wholeRect[2], wholeH: wholeRect[3],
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
	if !img.HasAffine {
		nr = scene.NormalizeRadii(b, img.Radii)
	}
	ti, reusable, err := c.selectTiledSet(img, grid, cached, len(plans))
	if err != nil {
		return err
	}
	emitErr := c.emitTiledPlans(t, img, grid, ti, reusable, cached != nil, plans, nr, width, height, workingSpace)
	if cached == nil && len(ti.tiles) == 0 {
		c.unlinkTiled(ti)
	}
	if emitErr != nil {
		return emitErr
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

func (c *Context) emitTiledPlans(t *drawTarget, img *scene.Image, grid tileGridSpec, active, reusable *tiledImage, cachedOnly bool, plans []tileDrawPlan, nr [4]float32, width, height int, workingSpace webgpu.SurfaceColorSpace) error {
	tw, th := c.targetSize(t, width, height)
	curUnbatchedScissor := t.physScissor
	scissorChanged := false
	for i := range plans {
		p := &plans[i]
		inst, batchBox, clipBoxForMask, extraSlack, barrier, ok := encodeTileInstance(img, grid, p, nr, workingSpace, tw, th)
		if !ok {
			continue
		}
		clipIndex, shown := c.clipForBatch(t, clipBoxForMask, extraSlack, barrier, width, height)
		if !shown {
			continue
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
