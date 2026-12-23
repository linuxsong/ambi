package swrender

import (
	"image"
	"math"

	"github.com/linuxsong/ambi/internal/scene"
)

type compiledImage struct {
	x0, y0       float64
	w, h         float64
	texW, texH   int
	pix          []byte
	sx0, sy0     float64
	sx1, sy1     float64
	cMinU, cMaxU float64
	cMinV, cMaxV float64
	radii        [4]float32
	hasRadii     bool
	opacity      float32
	nearest      bool
	hasAffine    bool
	inv          [4]float64
	rx, ry       float64
	clipHead     int32
	scissor      intRect
}

type compiledLayer struct {
	buf        *image.RGBA
	tw, th     int
	rectX      float64
	rectY      float64
	rectW      float64
	rectH      float64
	pad        float64
	originX    float64
	originY    float64
	opacity    float32
	projective bool
	identity   bool
	inv2D      [4]float64
	invH       [9]float64
	clipHead   int32
	scissor    intRect
}

type layerPlan struct {
	x, y, w, h int
	pad        int
}

func compileImage(
	r *Renderer,
	fp *framePlan,
	img *scene.Image,
	dx, dy float32,
	scissor intRect,
	clipHead int32,
	clips []compiledClipMask,
) (compiledImage, intRect, bool, error) {
	// Admission order: invisible/degenerate short-circuit before cache/Src checks.
	if img.Extent().Empty() || !(img.Opacity > 0) || !finite32(img.Opacity) {
		return compiledImage{}, intRect{}, false, nil
	}
	b := img.Bounds
	shifted := scene.Rect{X: b.X + dx, Y: b.Y + dy, W: b.W, H: b.H}
	if !img.HasAffine && !scene.ImageRectSafe(shifted) {
		return compiledImage{}, intRect{}, false, nil
	}
	if img.HasAffine && !scene.ImageAffineSafe(shifted, img.Affine) {
		return compiledImage{}, intRect{}, false, nil
	}
	if img.SrcRect != (scene.Rect{}) && !rectAllFinite(img.SrcRect) {
		return compiledImage{}, intRect{}, false, nil
	}
	e, err := r.resolveImage(fp, img)
	if err != nil {
		return compiledImage{}, intRect{}, false, err
	}
	sx0, sy0, sx1, sy1, ok := intersectSrcRect(img.SrcRect, float64(e.w), float64(e.h))
	if !ok {
		return compiledImage{}, intRect{}, false, nil
	}
	nearest := img.Filter == scene.FilterNearest
	cMinU, cMaxU := clampAxisTexel(sx0, sx1, nearest)
	cMinV, cMaxV := clampAxisTexel(sy0, sy1, nearest)
	ci := compiledImage{
		x0: float64(shifted.X), y0: float64(shifted.Y),
		w: float64(b.W), h: float64(b.H),
		texW: e.w, texH: e.h, pix: e.pix,
		sx0: sx0, sy0: sy0, sx1: sx1, sy1: sy1,
		cMinU: cMinU, cMaxU: cMaxU, cMinV: cMinV, cMaxV: cMaxV,
		opacity:   min(img.Opacity, 1),
		nearest:   nearest,
		hasAffine: img.HasAffine,
	}
	if !img.HasAffine {
		return finalizeAxisAlignedImage(ci, b, img.Radii, scissor, clipHead, clips)
	}
	return finalizeAffineImage(ci, img.Affine, scissor, clipHead, clips)
}

func finalizeAxisAlignedImage(ci compiledImage, b scene.Rect, rawRadii [4]float32, scissor intRect, clipHead int32, clips []compiledClipMask) (compiledImage, intRect, bool, error) {
	sx0, sx1, okX := clampSpan(ci.x0-1, ci.x0+ci.w+1, scissor.x0, scissor.x1)
	if !okX {
		return compiledImage{}, intRect{}, false, nil
	}
	sy0, sy1, okY := clampSpan(ci.y0-1, ci.y0+ci.h+1, scissor.y0, scissor.y1)
	if !okY {
		return compiledImage{}, intRect{}, false, nil
	}
	reduced, shown := reduceClipForBox(clips, clipHead, clipBox{ci.x0 - 1, ci.y0 - 1, ci.x0 + ci.w + 1, ci.y0 + ci.h + 1})
	if !shown {
		return compiledImage{}, intRect{}, false, nil
	}
	radii := scene.NormalizeRadii(b, rawRadii)
	ci.radii = radii
	ci.hasRadii = radii[0] > 0 || radii[1] > 0 || radii[2] > 0 || radii[3] > 0
	ci.clipHead = reduced
	ci.scissor = intRect{x0: sx0, y0: sy0, x1: sx1, y1: sy1}
	return ci, ci.scissor, true, nil
}

func finalizeAffineImage(ci compiledImage, m [4]float32, scissor intRect, clipHead int32, clips []compiledClipMask) (compiledImage, intRect, bool, error) {
	m0, m1, m2, m3 := float64(m[0]), float64(m[1]), float64(m[2]), float64(m[3])
	det := m0*m3 - m1*m2
	if !finite64(det) || math.Abs(det) < 1e-12 {
		return compiledImage{}, intRect{}, false, nil
	}
	inv := [4]float64{m3 / det, -m1 / det, -m2 / det, m0 / det}
	if !finite64(inv[0]) || !finite64(inv[1]) || !finite64(inv[2]) || !finite64(inv[3]) {
		return compiledImage{}, intRect{}, false, nil
	}
	minX, minY := math.Inf(1), math.Inf(1)
	maxX, maxY := math.Inf(-1), math.Inf(-1)
	for _, corner := range [4][2]float64{{0, 0}, {ci.w, 0}, {0, ci.h}, {ci.w, ci.h}} {
		px := ci.x0 + m0*corner[0] + m1*corner[1]
		py := ci.y0 + m2*corner[0] + m3*corner[1]
		minX, minY = min(minX, px), min(minY, py)
		maxX, maxY = max(maxX, px), max(maxY, py)
	}
	sx0, sx1, okX := clampSpan(minX-1, maxX+1, scissor.x0, scissor.x1)
	if !okX {
		return compiledImage{}, intRect{}, false, nil
	}
	sy0, sy1, okY := clampSpan(minY-1, maxY+1, scissor.y0, scissor.y1)
	if !okY {
		return compiledImage{}, intRect{}, false, nil
	}
	reduced, shown := reduceClipForBox(clips, clipHead, clipBox{minX - 1, minY - 1, maxX + 1, maxY + 1})
	if !shown {
		return compiledImage{}, intRect{}, false, nil
	}
	ci.inv = inv
	ci.rx = max(math.Hypot(inv[0], inv[1]), 1e-6)
	ci.ry = max(math.Hypot(inv[2], inv[3]), 1e-6)
	ci.clipHead = reduced
	ci.scissor = intRect{x0: sx0, y0: sy0, x1: sx1, y1: sy1}
	return ci, ci.scissor, true, nil
}

func intersectSrcRect(sr scene.Rect, texW, texH float64) (s0, t0, s1, t1 float64, ok bool) {
	if sr == (scene.Rect{}) {
		return 0, 0, texW, texH, true
	}
	rx, ry, rw, rh := float64(sr.X), float64(sr.Y), float64(sr.W), float64(sr.H)
	s0, t0 = max(0.0, rx), max(0.0, ry)
	s1, t1 = min(texW, rx+rw), min(texH, ry+rh)
	return s0, t0, s1, t1, s1 > s0 && t1 > t0
}

func clampAxisTexel(s0, s1 float64, nearest bool) (float64, float64) {
	if !nearest {
		if s1-s0 <= 1 {
			mid := (s0 + s1) * 0.5
			return mid, mid
		}
		lo, hi := s0+0.5, s1-0.5
		if hi < lo {
			mid := (lo + hi) * 0.5
			return mid, mid
		}
		return lo, hi
	}
	hi := s1
	if s1 > s0 && s1 == math.Trunc(s1) {
		hi = max(s0, s1-min(1e-3, (s1-s0)*0.25))
	}
	return s0, hi
}

func rasterImage(dst *image.RGBA, img *compiledImage, clips []compiledClipMask, bandY0, bandY1 int) {
	y0 := max(img.scissor.y0, bandY0)
	y1 := min(img.scissor.y1, bandY1)
	if y1 <= y0 || img.scissor.x1 <= img.scissor.x0 {
		return
	}
	if img.hasAffine {
		rasterImageAffine(dst, img, clips, y0, y1)
		return
	}
	rasterImageAxisAligned(dst, img, clips, y0, y1)
}

func rasterImageAxisAligned(dst *image.RGBA, img *compiledImage, clips []compiledClipMask, y0, y1 int) {
	spanU := img.sx1 - img.sx0
	spanV := img.sy1 - img.sy0
	du := spanU / img.w
	for y := y0; y < y1; y++ {
		py := float64(y) + 0.5
		ly := py - img.y0
		v := min(max(img.sy0+(ly/img.h)*spanV, img.cMinV), img.cMaxV)
		u := img.sx0 + ((float64(img.scissor.x0)+0.5-img.x0)/img.w)*spanU
		rowOff := y * dst.Stride
		py32 := float32(py)
		for x := img.scissor.x0; x < img.scissor.x1; x++ {
			lx := float64(x) + 0.5 - img.x0
			edge := axisImageEdge(lx, ly, img)
			if edge > 0 {
				uc := min(max(u, img.cMinU), img.cMaxU)
				factor := edge * img.opacity
				if img.clipHead >= 0 {
					factor *= evalClipChain(clips, img.clipHead, float32(float64(x)+0.5), py32)
				}
				if factor > 0 {
					sr, sg, sb, sa := sampleTexel(img.pix, img.texW, img.texH, uc, v, img.nearest)
					blendPixelPMFloat(dst.Pix, rowOff+x*4, sr*factor, sg*factor, sb*factor, sa*factor)
				}
			}
			u += du
		}
	}
}

func axisImageEdge(lx, ly float64, img *compiledImage) float32 {
	if img.hasRadii {
		return clamp01(float32(0.5 - sdRoundRect4(lx, ly, img.w, img.h, img.radii)))
	}
	dx := max(-lx, lx-img.w)
	dy := max(-ly, ly-img.h)
	return clamp01(float32(0.5 - (math.Hypot(max(dx, 0), max(dy, 0)) + min(max(dx, dy), 0))))
}

func rasterImageAffine(dst *image.RGBA, img *compiledImage, clips []compiledClipMask, y0, y1 int) {
	spanU := img.sx1 - img.sx0
	spanV := img.sy1 - img.sy0
	for y := y0; y < y1; y++ {
		py := float64(y) + 0.5
		dy := py - img.y0
		dx0 := float64(img.scissor.x0) + 0.5 - img.x0
		lx := img.inv[0]*dx0 + img.inv[1]*dy
		ly := img.inv[2]*dx0 + img.inv[3]*dy
		rowOff := y * dst.Stride
		py32 := float32(py)
		for x := img.scissor.x0; x < img.scissor.x1; x++ {
			edge := affineImageEdge(lx, ly, img.w, img.h, img.rx, img.ry)
			if edge > 0 {
				factor := edge * img.opacity
				if img.clipHead >= 0 {
					factor *= evalClipChain(clips, img.clipHead, float32(float64(x)+0.5), py32)
				}
				if factor > 0 {
					u := min(max(img.sx0+(lx/img.w)*spanU, img.cMinU), img.cMaxU)
					v := min(max(img.sy0+(ly/img.h)*spanV, img.cMinV), img.cMaxV)
					sr, sg, sb, sa := sampleTexel(img.pix, img.texW, img.texH, u, v, img.nearest)
					blendPixelPMFloat(dst.Pix, rowOff+x*4, sr*factor, sg*factor, sb*factor, sa*factor)
				}
			}
			lx += img.inv[0]
			ly += img.inv[2]
		}
	}
}

func affineImageEdge(lx, ly, w, h, rx, ry float64) float32 {
	dx := max(-lx, lx-w) / rx
	dy := max(-ly, ly-h) / ry
	dist := math.Hypot(max(dx, 0), max(dy, 0)) + min(max(dx, dy), 0)
	return clamp01(float32(0.5 - dist))
}

func sampleTexel(pix []byte, w, h int, u, v float64, nearest bool) (sr, sg, sb, sa float32) {
	if nearest {
		ix := min(max(int(math.Floor(u)), 0), w-1)
		iy := min(max(int(math.Floor(v)), 0), h-1)
		off := (iy*w + ix) * 4
		return float32(pix[off]) / 255.0, float32(pix[off+1]) / 255.0, float32(pix[off+2]) / 255.0, float32(pix[off+3]) / 255.0
	}
	tx := u - 0.5
	ty := v - 0.5
	x0 := int(math.Floor(tx))
	y0 := int(math.Floor(ty))
	fx := float32(tx - float64(x0))
	fy := float32(ty - float64(y0))
	cx0 := min(max(x0, 0), w-1)
	cx1 := min(max(x0+1, 0), w-1)
	cy0 := min(max(y0, 0), h-1)
	cy1 := min(max(y0+1, 0), h-1)
	stride := w * 4
	o00 := cy0*stride + cx0*4
	o10 := cy0*stride + cx1*4
	o01 := cy1*stride + cx0*4
	o11 := cy1*stride + cx1*4
	invX, invY := 1-fx, 1-fy
	w00, w10, w01, w11 := invX*invY/255.0, fx*invY/255.0, invX*fy/255.0, fx*fy/255.0
	sr = float32(pix[o00])*w00 + float32(pix[o10])*w10 + float32(pix[o01])*w01 + float32(pix[o11])*w11
	sg = float32(pix[o00+1])*w00 + float32(pix[o10+1])*w10 + float32(pix[o01+1])*w01 + float32(pix[o11+1])*w11
	sb = float32(pix[o00+2])*w00 + float32(pix[o10+2])*w10 + float32(pix[o01+2])*w01 + float32(pix[o11+2])*w11
	sa = float32(pix[o00+3])*w00 + float32(pix[o10+3])*w10 + float32(pix[o01+3])*w01 + float32(pix[o11+3])*w11
	return sr, sg, sb, sa
}

func layerRegion(l *scene.Layer, lt *scene.LayerTransform) (layerPlan, bool) {
	if !(l.Opacity > 0) || !(l.Scale > 0) || !finite32(l.Scale) || !finite32(l.Rotation) ||
		!finite32(l.Origin.X) || !finite32(l.Origin.Y) {
		return layerPlan{}, false
	}
	b := l.Bounds
	if b.Empty() || !rectAllFinite(b) {
		return layerPlan{}, false
	}
	if lt != nil {
		if lt.Hidden() || !layerTransformFinite(lt) || lt.ProjectRect(l.Origin, b).Empty() {
			return layerPlan{}, false
		}
	}
	x0, y0 := math.Floor(float64(b.X)), math.Floor(float64(b.Y))
	x1, y1 := math.Ceil(float64(b.X+b.W)), math.Ceil(float64(b.Y+b.H))
	if !(x1 > x0 && y1 > y0 && math.Abs(x0) < maxLayerCoord && math.Abs(y0) < maxLayerCoord) {
		return layerPlan{}, false
	}
	pad := 0
	if l.Transformed() {
		pad = layerPadding
	}
	limit := float64(maxLayerTexture - 2*pad)
	return layerPlan{
		x:   int(x0),
		y:   int(y0),
		w:   int(min(x1-x0, limit)),
		h:   int(min(y1-y0, limit)),
		pad: pad,
	}, true
}

func layerTransformFinite(lt *scene.LayerTransform) bool {
	for _, v := range lt.H {
		if !finite32(v) {
			return false
		}
	}
	return true
}

func invert3x3(h [9]float64) ([9]float64, bool) {
	adj := [9]float64{
		h[4]*h[8] - h[5]*h[7], h[2]*h[7] - h[1]*h[8], h[1]*h[5] - h[2]*h[4],
		h[5]*h[6] - h[3]*h[8], h[0]*h[8] - h[2]*h[6], h[2]*h[3] - h[0]*h[5],
		h[3]*h[7] - h[4]*h[6], h[1]*h[6] - h[0]*h[7], h[0]*h[4] - h[1]*h[3],
	}
	det := h[0]*adj[0] + h[1]*adj[3] + h[2]*adj[6]
	if det == 0 || !finite64(det) {
		return adj, false
	}
	for i := range adj {
		adj[i] /= det
		if !finite64(adj[i]) {
			return adj, false
		}
	}
	return adj, true
}

func compileLayerComposite(
	l *scene.Layer,
	lt *scene.LayerTransform,
	pl layerPlan,
	buf *image.RGBA,
	parentDX, parentDY float32,
	parentScissor intRect,
	parentClipHead int32,
	clips []compiledClipMask,
) (compiledLayer, intRect, bool) {
	rectX := float64(pl.x) + float64(parentDX)
	rectY := float64(pl.y) + float64(parentDY)
	rectW := float64(pl.w)
	rectH := float64(pl.h)
	originX := float64(l.Origin.X) + float64(parentDX)
	originY := float64(l.Origin.Y) + float64(parentDY)
	cl := compiledLayer{
		buf:     buf,
		tw:      buf.Rect.Dx(),
		th:      buf.Rect.Dy(),
		rectX:   rectX,
		rectY:   rectY,
		rectW:   rectW,
		rectH:   rectH,
		pad:     float64(pl.pad),
		originX: originX,
		originY: originY,
		opacity: min(clamp01(l.Opacity), 1),
	}
	if lt != nil && (lt.Perspective || lt.H[2] != 0 || lt.H[5] != 0) {
		return finalizeProjectiveLayer(cl, lt, parentScissor, parentClipHead, clips)
	}
	return finalizeLinearLayer(cl, l, lt, parentScissor, parentClipHead, clips)
}

func finalizeProjectiveLayer(cl compiledLayer, lt *scene.LayerTransform, scissor intRect, clipHead int32, clips []compiledClipMask) (compiledLayer, intRect, bool) {
	var h [9]float64
	for i, v := range lt.H {
		h[i] = float64(v)
	}
	invH, ok := invert3x3(h)
	if !ok {
		return compiledLayer{}, intRect{}, false
	}
	proj := lt.ProjectRect(
		scene.Point{X: float32(cl.originX), Y: float32(cl.originY)},
		scene.Rect{X: float32(cl.rectX - 1), Y: float32(cl.rectY - 1), W: float32(cl.rectW + 2), H: float32(cl.rectH + 2)},
	)
	if proj.Empty() || !rectAllFinite(proj) {
		return compiledLayer{}, intRect{}, false
	}
	minX, maxX := float64(proj.X), float64(proj.X+proj.W)
	minY, maxY := float64(proj.Y), float64(proj.Y+proj.H)
	sx0, sx1, okX := clampSpan(minX, maxX, scissor.x0, scissor.x1)
	if !okX {
		return compiledLayer{}, intRect{}, false
	}
	sy0, sy1, okY := clampSpan(minY, maxY, scissor.y0, scissor.y1)
	if !okY {
		return compiledLayer{}, intRect{}, false
	}
	reduced, shown := reduceClipForBox(clips, clipHead, clipBox{minX, minY, maxX, maxY})
	if !shown {
		return compiledLayer{}, intRect{}, false
	}
	cl.projective = true
	cl.invH = invH
	cl.clipHead = reduced
	cl.scissor = intRect{x0: sx0, y0: sy0, x1: sx1, y1: sy1}
	return cl, cl.scissor, true
}

func finalizeLinearLayer(cl compiledLayer, l *scene.Layer, lt *scene.LayerTransform, scissor intRect, clipHead int32, clips []compiledClipMask) (compiledLayer, intRect, bool) {
	if !l.Transformed() {
		sx0, sx1, okX := clampSpan(cl.rectX, cl.rectX+cl.rectW, scissor.x0, scissor.x1)
		if !okX {
			return compiledLayer{}, intRect{}, false
		}
		sy0, sy1, okY := clampSpan(cl.rectY, cl.rectY+cl.rectH, scissor.y0, scissor.y1)
		if !okY {
			return compiledLayer{}, intRect{}, false
		}
		reduced, shown := reduceClipForBox(clips, clipHead, clipBox{cl.rectX, cl.rectY, cl.rectX + cl.rectW, cl.rectY + cl.rectH})
		if !shown {
			return compiledLayer{}, intRect{}, false
		}
		cl.identity = true
		cl.clipHead = reduced
		cl.scissor = intRect{x0: sx0, y0: sy0, x1: sx1, y1: sy1}
		return cl, cl.scissor, true
	}
	var m [4]float64
	if lt != nil {
		m = [4]float64{float64(lt.H[0]), float64(lt.H[1]), float64(lt.H[3]), float64(lt.H[4])}
	} else {
		sin, cos := math.Sincos(float64(l.Rotation))
		s := float64(l.Scale)
		m = [4]float64{s * cos, -s * sin, s * sin, s * cos}
	}
	det := m[0]*m[3] - m[1]*m[2]
	if !finite64(det) || math.Abs(det) < 1e-12 {
		return compiledLayer{}, intRect{}, false
	}
	inv := [4]float64{m[3] / det, -m[1] / det, -m[2] / det, m[0] / det}
	if !finite64(inv[0]) || !finite64(inv[1]) || !finite64(inv[2]) || !finite64(inv[3]) {
		return compiledLayer{}, intRect{}, false
	}
	minX, minY := math.Inf(1), math.Inf(1)
	maxX, maxY := math.Inf(-1), math.Inf(-1)
	for _, p := range [4][2]float64{
		{cl.rectX - 1, cl.rectY - 1},
		{cl.rectX + cl.rectW + 1, cl.rectY - 1},
		{cl.rectX - 1, cl.rectY + cl.rectH + 1},
		{cl.rectX + cl.rectW + 1, cl.rectY + cl.rectH + 1},
	} {
		dx, dy := p[0]-cl.originX, p[1]-cl.originY
		px := cl.originX + m[0]*dx + m[1]*dy
		py := cl.originY + m[2]*dx + m[3]*dy
		minX, minY = min(minX, px), min(minY, py)
		maxX, maxY = max(maxX, px), max(maxY, py)
	}
	sx0, sx1, okX := clampSpan(minX, maxX, scissor.x0, scissor.x1)
	if !okX {
		return compiledLayer{}, intRect{}, false
	}
	sy0, sy1, okY := clampSpan(minY, maxY, scissor.y0, scissor.y1)
	if !okY {
		return compiledLayer{}, intRect{}, false
	}
	reduced, shown := reduceClipForBox(clips, clipHead, clipBox{minX, minY, maxX, maxY})
	if !shown {
		return compiledLayer{}, intRect{}, false
	}
	cl.inv2D = inv
	cl.clipHead = reduced
	cl.scissor = intRect{x0: sx0, y0: sy0, x1: sx1, y1: sy1}
	return cl, cl.scissor, true
}

func rasterLayerComposite(dst *image.RGBA, cl *compiledLayer, clips []compiledClipMask, bandY0, bandY1 int) {
	y0 := max(cl.scissor.y0, bandY0)
	y1 := min(cl.scissor.y1, bandY1)
	if y1 <= y0 || cl.scissor.x1 <= cl.scissor.x0 || !(cl.opacity > 0) {
		return
	}
	if cl.identity {
		rasterLayerIdentity(dst, cl, clips, y0, y1)
		return
	}
	if cl.projective {
		rasterLayerProjective(dst, cl, clips, y0, y1)
		return
	}
	rasterLayerAffine(dst, cl, clips, y0, y1)
}

func rasterLayerIdentity(dst *image.RGBA, cl *compiledLayer, clips []compiledClipMask, y0, y1 int) {
	srcPix := cl.buf.Pix
	srcStride := cl.buf.Stride
	ox := int(cl.rectX)
	oy := int(cl.rectY)
	for y := y0; y < y1; y++ {
		sy := y - oy
		if sy < 0 || sy >= cl.th {
			continue
		}
		py32 := float32(float64(y) + 0.5)
		srcRow := sy * srcStride
		dstRow := y * dst.Stride
		for x := cl.scissor.x0; x < cl.scissor.x1; x++ {
			sx := x - ox
			if sx < 0 || sx >= cl.tw {
				continue
			}
			so := srcRow + sx*4
			a8 := srcPix[so+3]
			if a8 == 0 {
				continue
			}
			factor := cl.opacity
			if cl.clipHead >= 0 {
				factor *= evalClipChain(clips, cl.clipHead, float32(float64(x)+0.5), py32)
			}
			if factor <= 0 {
				continue
			}
			if factor >= 1 {
				blendPixelPM8(dst.Pix, dstRow+x*4, srcPix[so], srcPix[so+1], srcPix[so+2], a8)
				continue
			}
			k := factor / 255.0
			blendPixelPMFloat(dst.Pix, dstRow+x*4, float32(srcPix[so])*k, float32(srcPix[so+1])*k, float32(srcPix[so+2])*k, float32(a8)*k)
		}
	}
}

func rasterLayerAffine(dst *image.RGBA, cl *compiledLayer, clips []compiledClipMask, y0, y1 int) {
	minT := cl.pad - 0.5
	maxTX := cl.pad + cl.rectW + 0.5
	maxTY := cl.pad + cl.rectH + 0.5
	for y := y0; y < y1; y++ {
		py := float64(y) + 0.5
		dy := py - cl.originY
		dx0 := float64(cl.scissor.x0) + 0.5 - cl.originX
		sx := cl.originX + cl.inv2D[0]*dx0 + cl.inv2D[1]*dy
		sy := cl.originY + cl.inv2D[2]*dx0 + cl.inv2D[3]*dy
		dstRow := y * dst.Stride
		py32 := float32(py)
		for x := cl.scissor.x0; x < cl.scissor.x1; x++ {
			tu := sx - cl.rectX + cl.pad
			tv := sy - cl.rectY + cl.pad
			if tu >= minT && tu <= maxTX && tv >= minT && tv <= maxTY {
				blendSampledLayerPixel(dst.Pix, dstRow+x*4, cl, clips, tu, tv, float32(float64(x)+0.5), py32)
			}
			sx += cl.inv2D[0]
			sy += cl.inv2D[2]
		}
	}
}

func rasterLayerProjective(dst *image.RGBA, cl *compiledLayer, clips []compiledClipMask, y0, y1 int) {
	minT := cl.pad - 0.5
	maxTX := cl.pad + cl.rectW + 0.5
	maxTY := cl.pad + cl.rectH + 0.5
	inv := cl.invH
	for y := y0; y < y1; y++ {
		py := float64(y) + 0.5
		dy := py - cl.originY
		dx0 := float64(cl.scissor.x0) + 0.5 - cl.originX
		u := inv[0]*dx0 + inv[1]*dy + inv[2]
		v := inv[3]*dx0 + inv[4]*dy + inv[5]
		s := inv[6]*dx0 + inv[7]*dy + inv[8]
		dstRow := y * dst.Stride
		py32 := float32(py)
		for x := cl.scissor.x0; x < cl.scissor.x1; x++ {
			if s > 0 && s*scene.NearPlane <= 1 {
				sx := cl.originX + u/s
				sy := cl.originY + v/s
				tu := sx - cl.rectX + cl.pad
				tv := sy - cl.rectY + cl.pad
				if tu >= minT && tu <= maxTX && tv >= minT && tv <= maxTY {
					blendSampledLayerPixel(dst.Pix, dstRow+x*4, cl, clips, tu, tv, float32(float64(x)+0.5), py32)
				}
			}
			u += inv[0]
			v += inv[3]
			s += inv[6]
		}
	}
}

func blendSampledLayerPixel(dstPix []byte, off int, cl *compiledLayer, clips []compiledClipMask, tu, tv float64, px32, py32 float32) {
	sr, sg, sb, sa := sampleTexel(cl.buf.Pix, cl.tw, cl.th, tu, tv, false)
	if sa <= 0 {
		return
	}
	factor := cl.opacity
	if cl.clipHead >= 0 {
		factor *= evalClipChain(clips, cl.clipHead, px32, py32)
	}
	if factor > 0 {
		blendPixelPMFloat(dstPix, off, sr*factor, sg*factor, sb*factor, sa*factor)
	}
}
