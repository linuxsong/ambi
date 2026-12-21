package svg

import (
	"encoding/binary"
	"image"
	"math"

	"github.com/linuxsong/ambi/internal/paint"
	"github.com/linuxsong/ambi/internal/scene"
)

const (
	// offscreenTileSize bounds per-tile offscreen allocation (512x512x4 = 1 MiB
	// RGBA, 512x512x1 = 256 KiB R8 template) when rasterizing large SVGs that
	// contain deep opacity or clipPath nesting.
	offscreenTileSize = 512

	// offscreenTileThreshold switches large offscreen-using rasterizations to
	// tiled execution once worst-case full-canvas offscreen staging would exceed 16 MiB.
	offscreenTileThreshold = 16 << 20

	// defaultMaxOffscreenBytes is a defense-in-depth cap on live offscreen
	// scratch bytes held concurrently during one rasterization (for example
	// if Options.MaxDepth is raised well above DefaultMaxDepth).
	defaultMaxOffscreenBytes = 64 << 20

	// Existing RGBA aliases kept for internal white-box tests.
	rgbaOffscreenTileSize        = offscreenTileSize
	rgbaOffscreenTileThreshold   = offscreenTileThreshold
	defaultMaxRGBAOffscreenBytes = defaultMaxOffscreenBytes

	// maxClipBoundsSteps bounds DAG traversal while computing conservative
	// clipPath bounding boxes before falling back to the destination rect.
	maxClipBoundsSteps = 1024
)

type offscreenBudget struct {
	bytes    int
	peak     int
	limit    int
	exceeded bool
}

func (b *offscreenBudget) reserve(w, h, bytesPerPixel int) (int, bool) {
	if w <= 0 || h <= 0 || w > paint.MaxSize || h > paint.MaxSize || bytesPerPixel <= 0 {
		return 0, false
	}
	need64 := int64(w) * int64(h) * int64(bytesPerPixel)
	if need64 <= 0 || need64 > math.MaxInt {
		b.exceeded = true
		return 0, false
	}
	need := int(need64)
	if b.limit > 0 && need > b.limit-b.bytes {
		b.exceeded = true
		return 0, false
	}
	b.bytes += need
	if b.bytes > b.peak {
		b.peak = b.bytes
	}
	return need, true
}

func (b *offscreenBudget) release(n int) {
	b.bytes -= n
}

func shouldTileOffscreenBytes(estBpp int64, w, h, maxBytes int) bool {
	if estBpp <= 0 || (w <= offscreenTileSize && h <= offscreenTileSize) {
		return false
	}
	threshold := int64(offscreenTileThreshold)
	if maxBytes > 0 && int64(maxBytes) < threshold {
		threshold = int64(maxBytes)
	}
	pixels := int64(w) * int64(h)
	if pixels <= 0 {
		return true
	}
	// Divide instead of multiplying by estBpp so arbitrarily deep trees cannot overflow int64.
	return estBpp > threshold/pixels
}

func satAddInt64(a, b int64) int64 {
	if a > math.MaxInt64-b {
		return math.MaxInt64
	}
	return a + b
}

func clipOffscreenDepth(clip *compiledClip, memo map[*compiledClip]int64) int64 {
	if clip.isEmpty() {
		return 0
	}
	if cached, ok := memo[clip]; ok {
		return cached
	}
	var maxChild int64
	for _, grp := range clip.groups {
		if d := clipOffscreenDepth(grp, memo); d > maxChild {
			maxChild = d
		}
	}
	if pd := clipOffscreenDepth(clip.parent, memo); pd > maxChild {
		maxChild = pd
	}
	d := satAddInt64(1, maxChild)
	memo[clip] = d
	return d
}

func maxChildOffscreenBpp(n *renderNode, childOpacity float64, canvasBpp int, clipMemo map[*compiledClip]int64) int64 {
	var best int64
	for _, c := range n.children {
		if b := estOffscreenBytesPerPixel(c, childOpacity, canvasBpp, clipMemo); b > best {
			best = b
		}
	}
	return best
}

// estOffscreenBytesPerPixel estimates peak live offscreen scratch bytes per pixel
// (including clipPath DAG depth) with saturation at math.MaxInt64.
func estOffscreenBytesPerPixel(n *renderNode, opacity float64, canvasBpp int, clipMemo map[*compiledClip]int64) int64 {
	if n == nil || canvasBpp <= 0 {
		return 0
	}
	effOpacity := opacity * n.opacity
	if effOpacity <= 0 {
		return 0
	}
	if n.clip != nil && clipMemo == nil {
		clipMemo = make(map[*compiledClip]int64)
	}
	if n.leaf != nil {
		if n.clip != nil {
			return satAddInt64(int64(canvasBpp), clipOffscreenDepth(n.clip, clipMemo))
		}
		if effOpacity < 1 && n.leaf.hasFill && n.leaf.hasStroke {
			return int64(canvasBpp)
		}
		return 0
	}
	if len(n.children) == 0 {
		return 0
	}
	if n.clip != nil {
		clipDepth := clipOffscreenDepth(n.clip, clipMemo)
		childPeak := maxChildOffscreenBpp(n, 1.0, canvasBpp, clipMemo)
		return max(clipDepth, satAddInt64(satAddInt64(int64(canvasBpp), 1), childPeak))
	}
	if n.opacity < 1 && hasMultipleDrawables(n) {
		return satAddInt64(int64(canvasBpp), maxChildOffscreenBpp(n, 1.0, canvasBpp, clipMemo))
	}
	return maxChildOffscreenBpp(n, effOpacity, canvasBpp, clipMemo)
}

type offscreenRasterStats struct {
	peakOffscreen  int
	tiled          bool
	budgetExceeded bool
}

type rgbaRenderCtx struct {
	clipCtx *clipRasterCtx
	budget  offscreenBudget
}

func (rc *rgbaRenderCtx) allocOffscreen(sub image.Rectangle) (*image.RGBA, int, bool) {
	if sub.Empty() {
		return nil, 0, false
	}
	need, ok := rc.budget.reserve(sub.Dx(), sub.Dy(), 4)
	if !ok {
		return nil, 0, false
	}
	return image.NewRGBA(sub), need, true
}

func (rc *rgbaRenderCtx) freeOffscreen(bytes int) {
	rc.budget.release(bytes)
}

// RasterizeRGBA rasterizes v preserving its own fill and stroke colors into a
// premultiplied sRGB *image.RGBA of size physW×physH. Any unresolved
// currentColor paints use currentColor (straight-alpha sRGB). Returns nil if
// dimensions are non-positive or exceed paint.MaxSize.
func (v *Vector) RasterizeRGBA(physW, physH int, mirrored bool, currentColor scene.Color) *image.RGBA {
	return v.RasterizeRGBARegion(physW, physH, mirrored, currentColor, image.Rect(0, 0, physW, physH))
}

// RasterizeRGBARegion rasterizes only the sub-rectangle region of a
// physW×physH color layout into a premultiplied sRGB *image.RGBA of size
// (region.Dx(), region.Dy()) with bounds (0, 0)-(region.Dx(), region.Dy()).
func (v *Vector) RasterizeRGBARegion(physW, physH int, mirrored bool, currentColor scene.Color, region image.Rectangle) *image.RGBA {
	dst, _ := v.rasterizeRGBARegionWithStats(physW, physH, mirrored, currentColor, region, defaultMaxRGBAOffscreenBytes)
	return dst
}

type rgbaRasterStats = offscreenRasterStats

func subRGBA(img *image.RGBA, r image.Rectangle) *image.RGBA {
	r = r.Intersect(img.Rect)
	if r.Empty() {
		return &image.RGBA{}
	}
	i := img.PixOffset(r.Min.X, r.Min.Y)
	return &image.RGBA{Pix: img.Pix[i:], Stride: img.Stride, Rect: r}
}

func subAlpha(img *image.Alpha, r image.Rectangle) *image.Alpha {
	r = r.Intersect(img.Rect)
	if r.Empty() {
		return &image.Alpha{}
	}
	i := img.PixOffset(r.Min.X, r.Min.Y)
	return &image.Alpha{Pix: img.Pix[i:], Stride: img.Stride, Rect: r}
}

func (v *Vector) rasterizeRGBARegionWithStats(physW, physH int, mirrored bool, currentColor scene.Color, region image.Rectangle, maxOffscreenBytes int) (*image.RGBA, rgbaRasterStats) {
	var stats rgbaRasterStats
	if v == nil || physW <= 0 || physH <= 0 || physW > paint.MaxSize || physH > paint.MaxSize {
		return nil, stats
	}
	region = region.Intersect(image.Rect(0, 0, physW, physH))
	if region.Empty() || region.Dx() > paint.MaxSize || region.Dy() > paint.MaxSize {
		return nil, stats
	}
	vpMat, ok := v.ViewBoxTransform(0, 0, float64(physW), float64(physH), mirrored)
	if !ok {
		return image.NewRGBA(image.Rect(0, 0, region.Dx(), region.Dy())), stats
	}
	// Keep the same device coordinates for full, tiled and partial draws.
	w, h := region.Dx(), region.Dy()
	dst := image.NewRGBA(region)

	// When a large target contains nested opacity isolation or clipPath nodes,
	// tile the destination into <= 512x512 sub-images so live offscreen buffers
	// stay bounded without changing per-pixel compositing results.
	estBpp := estOffscreenBytesPerPixel(&v.root, 1.0, 4, nil)
	if shouldTileOffscreenBytes(estBpp, w, h, maxOffscreenBytes) {
		stats.tiled = true
		for ty := 0; ty < h; ty += offscreenTileSize {
			ty1 := min(h, ty+offscreenTileSize)
			for tx := 0; tx < w; tx += offscreenTileSize {
				tx1 := min(w, tx+offscreenTileSize)
				tile := subRGBA(dst, image.Rect(tx, ty, tx1, ty1).Add(region.Min))
				rc := rgbaRenderCtx{budget: offscreenBudget{limit: maxOffscreenBytes}}
				renderGroupRGBA(tile, &v.root, vpMat, 1.0, currentColor, &rc)
				rc.clipCtx.releaseAllMemo()
				if rc.budget.peak > stats.peakOffscreen {
					stats.peakOffscreen = rc.budget.peak
				}
				if rc.budget.exceeded {
					stats.budgetExceeded = true
				}
			}
		}
		dst.Rect = region.Sub(region.Min)
		return dst, stats
	}

	rc := rgbaRenderCtx{budget: offscreenBudget{limit: maxOffscreenBytes}}
	renderGroupRGBA(dst, &v.root, vpMat, 1.0, currentColor, &rc)
	rc.clipCtx.releaseAllMemo()
	stats.peakOffscreen = rc.budget.peak
	stats.budgetExceeded = rc.budget.exceeded
	dst.Rect = region.Sub(region.Min)
	return dst, stats
}

func renderGroupRGBA(dst *image.RGBA, n *renderNode, viewMat matrix, opacity float64, currentColor scene.Color, rc *rgbaRenderCtx) {
	effOpacity := opacity * n.opacity
	if effOpacity <= 0 || dst.Rect.Empty() {
		return
	}
	if n.leaf != nil {
		if n.clip != nil {
			renderClippedNodeRGBA(dst, n, viewMat, effOpacity, currentColor, rc)
			return
		}
		// Per SVG compositing, element/group opacity < 1 isolates a leaf that
		// paints both fill and stroke so the stroke does not blend over a
		// semi-transparent fill.
		if effOpacity < 1 && n.leaf.hasFill && n.leaf.hasStroke {
			sub := leafTransformedBounds(n.leaf, viewMat, dst.Rect)
			if sub.Empty() {
				return
			}
			tmp, bytes, ok := rc.allocOffscreen(sub)
			if !ok {
				// Graceful fallback under extreme custom offscreen budget.
				renderLeafRGBA(dst, n.leaf, viewMat, effOpacity, currentColor)
				return
			}
			renderLeafRGBA(tmp, n.leaf, viewMat, 1.0, currentColor)
			blendRGBAOver(dst, tmp, effOpacity)
			rc.freeOffscreen(bytes)
			return
		}
		renderLeafRGBA(dst, n.leaf, viewMat, effOpacity, currentColor)
		return
	}
	if len(n.children) == 0 {
		return
	}
	if n.clip != nil {
		renderClippedNodeRGBA(dst, n, viewMat, effOpacity, currentColor, rc)
		return
	}
	if n.opacity < 1 && hasMultipleDrawables(n) {
		sub := nodeTransformedBounds(n, viewMat, dst.Rect)
		if sub.Empty() {
			return
		}
		tmp, bytes, ok := rc.allocOffscreen(sub)
		if !ok {
			for _, c := range n.children {
				renderGroupRGBA(dst, c, viewMat, effOpacity, currentColor, rc)
			}
			return
		}
		for _, c := range n.children {
			renderGroupRGBA(tmp, c, viewMat, 1.0, currentColor, rc)
		}
		blendRGBAOver(dst, tmp, effOpacity)
		rc.freeOffscreen(bytes)
		return
	}
	for _, c := range n.children {
		renderGroupRGBA(dst, c, viewMat, effOpacity, currentColor, rc)
	}
}

func renderClippedNodeRGBA(dst *image.RGBA, n *renderNode, viewMat matrix, effOpacity float64, currentColor scene.Color, rc *rgbaRenderCtx) {
	sub := nodeTransformedBounds(n, viewMat, dst.Rect)
	if sub.Empty() {
		return
	}
	tmp, bytes, ok := rc.allocOffscreen(sub)
	if !ok {
		return
	}
	if rc.clipCtx == nil {
		rc.clipCtx = newClipRasterCtxWithBudget(defaultMaxClipRasterSteps, defaultMaxClipMemoBytes, &rc.budget)
	}
	clipMask, clipOwned, _ := rc.clipCtx.renderClipMaskOwned(n.clip, viewMat, sub)
	if clipMask == nil {
		rc.freeOffscreen(bytes)
		return
	}
	if n.leaf != nil {
		renderLeafRGBA(tmp, n.leaf, viewMat, 1.0, currentColor)
	} else {
		for _, c := range n.children {
			renderGroupRGBA(tmp, c, viewMat, 1.0, currentColor, rc)
		}
	}
	intersectRGBAWithMask(tmp, clipMask)
	rc.clipCtx.releaseMask(clipOwned)
	blendRGBAOver(dst, tmp, effOpacity)
	rc.freeOffscreen(bytes)
}

func nodeTransformedBounds(n *renderNode, viewMat matrix, limit image.Rectangle) image.Rectangle {
	if n == nil || n.opacity <= 0 || limit.Empty() {
		return image.Rectangle{}
	}
	if n.clip != nil {
		limit = clipTransformedBounds(n.clip, viewMat, limit)
		if limit.Empty() {
			return image.Rectangle{}
		}
	}
	if n.leaf != nil {
		return leafTransformedBounds(n.leaf, viewMat, limit)
	}
	var acc image.Rectangle
	for _, c := range n.children {
		b := nodeTransformedBounds(c, viewMat, limit)
		if b.Empty() {
			continue
		}
		if acc.Empty() {
			acc = b
		} else {
			acc = acc.Union(b)
		}
		if acc == limit {
			return limit
		}
	}
	return acc.Intersect(limit)
}

func leafTransformedBounds(leaf *shapeLeaf, viewMat matrix, limit image.Rectangle) image.Rectangle {
	if leaf == nil || limit.Empty() {
		return image.Rectangle{}
	}
	m := viewMat.mul(leaf.mat)
	if m.isSingular() || !matrixFinite(m) {
		return image.Rectangle{}
	}
	padX, padY := 1.0, 1.0
	if leaf.hasStroke {
		st := paint.StrokeStyle{
			Width:      leaf.strokeWidth,
			Cap:        leaf.strokeCap,
			Join:       leaf.strokeJoin,
			DashOffset: leaf.strokeDashOffset,
			MiterLimit: leaf.strokeMiterLimit,
		}
		if scale, uniform := m.uniformScale(); uniform {
			st.Width *= scale
			if outset, ok := st.Outset(); ok {
				padX = max(padX, outset+1)
				padY = max(padY, outset+1)
			}
		} else if outset, ok := st.Outset(); ok {
			rx, ry := m.linearRadii()
			padX = max(padX, outset*rx+1)
			padY = max(padY, outset*ry+1)
		}
	}
	minX, minY, maxX, maxY, ok := leaf.geom.transformedBounds(m, padX, padY)
	if !ok {
		return image.Rectangle{}
	}
	return clampBoundsToRect(minX, minY, maxX, maxY, limit)
}

func clipTransformedBounds(clip *compiledClip, viewMat matrix, limit image.Rectangle) image.Rectangle {
	if clip.isEmpty() || limit.Empty() || !matrixFinite(viewMat) {
		return image.Rectangle{}
	}
	steps := 0
	memo := make(map[*compiledClip]image.Rectangle)
	var eval func(c *compiledClip) image.Rectangle
	eval = func(c *compiledClip) image.Rectangle {
		if c.isEmpty() {
			return image.Rectangle{}
		}
		if cached, ok := memo[c]; ok {
			return cached
		}
		steps++
		if steps > maxClipBoundsSteps {
			return limit
		}
		var acc image.Rectangle
		for i := range c.shapes {
			steps++
			if steps > maxClipBoundsSteps {
				return limit
			}
			cs := &c.shapes[i]
			m := viewMat.mul(cs.mat)
			if m.isSingular() || !matrixFinite(m) {
				continue
			}
			minX, minY, maxX, maxY, ok := cs.geom.transformedBounds(m, 1, 1)
			if !ok {
				continue
			}
			b := clampBoundsToRect(minX, minY, maxX, maxY, limit)
			if b.Empty() {
				continue
			}
			if acc.Empty() {
				acc = b
			} else {
				acc = acc.Union(b)
			}
			if acc == limit {
				break
			}
		}
		if acc != limit {
			for _, grp := range c.groups {
				b := eval(grp)
				if b.Empty() {
					continue
				}
				if acc.Empty() {
					acc = b
				} else {
					acc = acc.Union(b)
				}
				if acc == limit {
					break
				}
			}
		}
		if acc.Empty() {
			memo[c] = image.Rectangle{}
			return image.Rectangle{}
		}
		if c.parent != nil {
			acc = acc.Intersect(eval(c.parent))
		}
		acc = acc.Intersect(limit)
		memo[c] = acc
		return acc
	}
	return eval(clip)
}

func clampBoundsToRect(minX, minY, maxX, maxY float64, limit image.Rectangle) image.Rectangle {
	if !finite64(minX) || !finite64(minY) || !finite64(maxX) || !finite64(maxY) {
		return limit
	}
	if maxX <= float64(limit.Min.X) || minX >= float64(limit.Max.X) ||
		maxY <= float64(limit.Min.Y) || minY >= float64(limit.Max.Y) {
		return image.Rectangle{}
	}
	x0 := limit.Min.X
	if minX > float64(limit.Min.X) {
		x0 = int(math.Floor(minX))
	}
	y0 := limit.Min.Y
	if minY > float64(limit.Min.Y) {
		y0 = int(math.Floor(minY))
	}
	x1 := limit.Max.X
	if maxX < float64(limit.Max.X) {
		x1 = int(math.Ceil(maxX))
	}
	y1 := limit.Max.Y
	if maxY < float64(limit.Max.Y) {
		y1 = int(math.Ceil(maxY))
	}
	return image.Rect(x0, y0, x1, y1).Intersect(limit)
}

func renderLeafRGBA(dst *image.RGBA, leaf *shapeLeaf, viewMat matrix, groupOpacity float64, currentColor scene.Color) {
	m := viewMat.mul(leaf.mat)
	if m.isSingular() {
		return
	}
	localRect := dst.Rect
	if leaf.hasFill {
		if sr, sg, sb, sa, ok := resolvePaintRGBA(leaf.fillSpec, leaf.fillOpacity, groupOpacity, currentColor); ok {
			if shapeOverlapsRect(&leaf.geom, m, 1, 1, localRect) {
				p := leaf.geom.toPaintPath(m, false)
				if cs, ok := paint.Flatten(p, paint.Transform{Scale: 1}, 0.25); ok && len(cs) > 0 {
					sh := paint.FillShapeWithRule(cs, leaf.fillRule)
					renderShapeRGBA(dst, sh, sr, sg, sb, sa)
				}
			}
		}
	}
	if leaf.hasStroke {
		if sr, sg, sb, sa, ok := resolvePaintRGBA(leaf.strokeSpec, leaf.strokeOpacity, groupOpacity, currentColor); ok {
			if sh := strokeShape(&leaf.geom, leaf, m, localRect); sh != nil && sh.Polygons() > 0 {
				renderShapeRGBA(dst, sh, sr, sg, sb, sa)
			}
		}
	}
}

func renderShapeRGBA(dst *image.RGBA, sh *paint.Shape, sr, sg, sb, sa uint32) {
	if sh == nil || sh.Polygons() == 0 || sa == 0 {
		return
	}
	clip := scene.Rect{
		X: float32(dst.Rect.Min.X),
		Y: float32(dst.Rect.Min.Y),
		W: float32(dst.Rect.Dx()),
		H: float32(dst.Rect.Dy()),
	}
	sub := paint.Region(sh, clip).Intersect(dst.Rect)
	if sub.Empty() {
		return
	}
	mask := paint.Coverage(sh, sub)
	if mask == nil {
		return
	}
	blendSolidMaskOverRGBA(dst, sub, mask, sr, sg, sb, sa)
}

func resolvePaintRGBA(spec paintSpec, propOpacity, groupOpacity float64, currentColor scene.Color) (sr, sg, sb, sa uint32, ok bool) {
	var c scene.Color
	var alpha float64
	switch spec.kind {
	case paintColor:
		c = spec.color
		// propOpacity already includes spec.color.A from buildElemShapeLeaf.
		alpha = groupOpacity * propOpacity
	case paintCurrentColor:
		c = currentColor
		alpha = groupOpacity * propOpacity * clamp01(float64(currentColor.A))
	default:
		return 0, 0, 0, 0, false
	}
	alpha = clamp01(alpha)
	sa = to8(alpha)
	if sa == 0 {
		return 0, 0, 0, 0, false
	}
	sr = to8(clamp01(float64(c.R)) * alpha)
	sg = to8(clamp01(float64(c.G)) * alpha)
	sb = to8(clamp01(float64(c.B)) * alpha)
	return sr, sg, sb, sa, true
}

func clamp01(v float64) float64 {
	if !(v > 0) {
		return 0
	}
	if v >= 1 {
		return 1
	}
	return v
}

func to8(v float64) uint32 {
	if !(v > 0) {
		return 0
	}
	if v >= 1 {
		return 255
	}
	return uint32(v*255 + 0.5)
}

func blendSolidMaskOverRGBA(dst *image.RGBA, sub image.Rectangle, mask *image.Alpha, sr, sg, sb, sa uint32) {
	w, h := sub.Dx(), sub.Dy()
	for y := range h {
		mrow := mask.Pix[y*mask.Stride : y*mask.Stride+w]
		dOff := dst.PixOffset(sub.Min.X, sub.Min.Y+y)
		drow := dst.Pix[dOff : dOff+w*4]
		for x := 0; x < w; x++ {
			if x&7 == 0 && x+8 <= w && binary.LittleEndian.Uint64(mrow[x:]) == 0 {
				x += 7
				continue
			}
			m := uint32(mrow[x])
			if m == 0 {
				continue
			}
			var r, g, b, a uint32
			if m == 255 {
				r, g, b, a = sr, sg, sb, sa
			} else {
				r = (sr*m + 127) / 255
				g = (sg*m + 127) / 255
				b = (sb*m + 127) / 255
				a = (sa*m + 127) / 255
				if a == 0 {
					continue
				}
			}
			j := x * 4
			da := uint32(drow[j+3])
			if a == 255 || da == 0 {
				drow[j] = uint8(r)
				drow[j+1] = uint8(g)
				drow[j+2] = uint8(b)
				drow[j+3] = uint8(a)
				continue
			}
			invA := 255 - a
			drow[j] = uint8(r + (uint32(drow[j])*invA+127)/255)
			drow[j+1] = uint8(g + (uint32(drow[j+1])*invA+127)/255)
			drow[j+2] = uint8(b + (uint32(drow[j+2])*invA+127)/255)
			drow[j+3] = uint8(a + (da*invA+127)/255)
		}
	}
}

func intersectRGBAWithMask(dst *image.RGBA, clip *image.Alpha) {
	w, h := dst.Rect.Dx(), dst.Rect.Dy()
	for y := range h {
		dOff := dst.PixOffset(dst.Rect.Min.X, dst.Rect.Min.Y+y)
		drow := dst.Pix[dOff : dOff+w*4]
		crow := clip.Pix[y*clip.Stride : y*clip.Stride+w]
		for x := range w {
			j := x * 4
			if binary.LittleEndian.Uint32(drow[j:]) == 0 {
				continue
			}
			c := uint32(crow[x])
			if c == 0 {
				drow[j], drow[j+1], drow[j+2], drow[j+3] = 0, 0, 0, 0
				continue
			}
			if c == 255 {
				continue
			}
			drow[j] = uint8((uint32(drow[j])*c + 127) / 255)
			drow[j+1] = uint8((uint32(drow[j+1])*c + 127) / 255)
			drow[j+2] = uint8((uint32(drow[j+2])*c + 127) / 255)
			drow[j+3] = uint8((uint32(drow[j+3])*c + 127) / 255)
		}
	}
}

func blendRGBAOver(dst, src *image.RGBA, opacity float64) {
	op255 := to8(opacity)
	if op255 == 0 {
		return
	}
	ov := dst.Rect.Intersect(src.Rect)
	if ov.Empty() {
		return
	}
	w, h := ov.Dx(), ov.Dy()
	for y := range h {
		dOff := dst.PixOffset(ov.Min.X, ov.Min.Y+y)
		sOff := src.PixOffset(ov.Min.X, ov.Min.Y+y)
		drow := dst.Pix[dOff : dOff+w*4]
		srow := src.Pix[sOff : sOff+w*4]
		for x := range w {
			j := x * 4
			if binary.LittleEndian.Uint32(srow[j:]) == 0 {
				continue
			}
			sr, sg, sb, sa := uint32(srow[j]), uint32(srow[j+1]), uint32(srow[j+2]), uint32(srow[j+3])
			if sa == 0 {
				continue
			}
			if op255 < 255 {
				sr = (sr*op255 + 127) / 255
				sg = (sg*op255 + 127) / 255
				sb = (sb*op255 + 127) / 255
				sa = (sa*op255 + 127) / 255
				if sa == 0 {
					continue
				}
			}
			da := uint32(drow[j+3])
			if sa == 255 || da == 0 {
				drow[j] = uint8(sr)
				drow[j+1] = uint8(sg)
				drow[j+2] = uint8(sb)
				drow[j+3] = uint8(sa)
				continue
			}
			invA := 255 - sa
			drow[j] = uint8(sr + (uint32(drow[j])*invA+127)/255)
			drow[j+1] = uint8(sg + (uint32(drow[j+1])*invA+127)/255)
			drow[j+2] = uint8(sb + (uint32(drow[j+2])*invA+127)/255)
			drow[j+3] = uint8(sa + (da*invA+127)/255)
		}
	}
}
