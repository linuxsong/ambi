package core

import (
	"math"
	"slices"

	"github.com/linuxsong/ambi/internal/scene"
)

func isFinitePos32(v float32) bool {
	return v > 0 && !math.IsInf(float64(v), 0) && !math.IsNaN(float64(v))
}

func isInvertibleScale32(scale float32) bool {
	if !isFinitePos32(scale) {
		return false
	}
	inv := float32(1) / scale
	return isFinitePos32(inv)
}

// validEffectDomain is the single source of truth for 2.5D visual effect
// invertibility across Summary, Paint, HitTest, and Unmap (D4479:1472).
func validEffectDomain(es, er float32) bool {
	return isInvertibleScale32(es) && isFinite(er)
}

// validSceneTransform enforces both Transform.Valid() and finite positive
// float32 reciprocal scale (rejects nested 1e-20*1e-20 ~= 1e-40 subnormals).
func validSceneTransform(xf scene.Transform) bool {
	return xf.Valid() && isInvertibleScale32(xf.Scale)
}

func toScenePoint(pt Point) scene.Point {
	return scene.Point{X: pt.X, Y: pt.Y}
}

// nodeVisualEffect returns the effective (scale, rotation, active) visual
// transform of n, honoring active Phase 2 dynamic transition overrides first.
func nodeVisualEffect(n *RenderNode) (scale, rotation float32, active bool) {
	scale = 1
	if n == nil {
		return 1, 0, false
	}
	if n.hasResolvedDynStyle() && n.cold.dynStyle.hasEffOverride {
		scale = n.cold.dynStyle.effScale
		rotation = n.cold.dynStyle.effRotation
		return scale, rotation, scale != 1 || rotation != 0
	}
	rs, _ := n.effectiveResolvedStyle()
	if rs != nil && rs.set[0]&(sScaleEffect|sRotationEffect) != 0 {
		eff := rs.effects()
		if rs.set[0]&sScaleEffect != 0 {
			scale = eff.scale
		}
		if rs.set[0]&sRotationEffect != 0 {
			rotation = eff.rotation
		}
	}
	return scale, rotation, scale != 1 || rotation != 0
}

// effectOriginPoint returns the transform pivot in n's coordinate space,
// defaulting to center (0.5, 0.5) when sEffectOrigin is not explicitly set.
func effectOriginPoint(n *RenderNode) Point {
	ox, oy := float32(0.5), float32(0.5)
	if rs, _ := n.effectiveResolvedStyle(); rs != nil && rs.set[0]&sEffectOrigin != 0 {
		e := rs.effects()
		ox, oy = e.originX, e.originY
	}
	return Point{
		X: n.bounds.X + n.bounds.Width*ox,
		Y: n.bounds.Y + n.bounds.Height*oy,
	}
}

func finiteFloat32From64(v float64) (float32, bool) {
	if math.IsNaN(v) || math.IsInf(v, 0) || math.Abs(v) > math.MaxFloat32 {
		return 0, false
	}
	return float32(v), true
}

func mapPointByEffect(n *RenderNode, es, er float32, pt Point) (Point, bool) {
	if n == nil || !validEffectDomain(es, er) || !isFinite(pt.X) || !isFinite(pt.Y) {
		return Point{}, false
	}
	o := effectOriginPoint(n)
	if !isFinite(o.X) || !isFinite(o.Y) {
		return Point{}, false
	}
	s := float64(es)
	sx := (float64(pt.X) - float64(o.X)) * s
	sy := (float64(pt.Y) - float64(o.Y)) * s
	var rx, ry float64
	if er == 0 {
		rx = float64(o.X) + sx
		ry = float64(o.Y) + sy
	} else {
		sin, cos := math.Sincos(float64(er))
		rx = float64(o.X) + sx*cos - sy*sin
		ry = float64(o.Y) + sx*sin + sy*cos
	}
	fx, okX := finiteFloat32From64(rx)
	fy, okY := finiteFloat32From64(ry)
	if !okX || !okY {
		return Point{}, false
	}
	return Point{X: fx, Y: fy}, true
}

func unmapPointByEffect(n *RenderNode, es, er float32, pt Point) (Point, bool) {
	if n == nil || !validEffectDomain(es, er) || !isFinite(pt.X) || !isFinite(pt.Y) {
		return Point{}, false
	}
	o := effectOriginPoint(n)
	if !isFinite(o.X) || !isFinite(o.Y) {
		return Point{}, false
	}
	dx := float64(pt.X) - float64(o.X)
	dy := float64(pt.Y) - float64(o.Y)
	invS := 1.0 / float64(es)
	var rx, ry float64
	if er == 0 {
		rx = float64(o.X) + dx*invS
		ry = float64(o.Y) + dy*invS
	} else {
		sin, cos := math.Sincos(float64(er))
		ux := dx*cos + dy*sin
		uy := -dx*sin + dy*cos
		rx = float64(o.X) + ux*invS
		ry = float64(o.Y) + uy*invS
	}
	fx, okX := finiteFloat32From64(rx)
	fy, okY := finiteFloat32From64(ry)
	if !okX || !okY {
		return Point{}, false
	}
	return Point{X: fx, Y: fy}, true
}

func rectCornersFinite(r Rect) ([4]Point, bool) {
	x1 := r.X + r.Width
	y1 := r.Y + r.Height
	if !isFinite(x1) || !isFinite(y1) {
		return [4]Point{}, false
	}
	return [4]Point{
		{X: r.X, Y: r.Y},
		{X: x1, Y: r.Y},
		{X: r.X, Y: y1},
		{X: x1, Y: y1},
	}, true
}

func aabbFromMappedCorners(pts [4]Point, pad float64) (Rect, bool) {
	minX, maxX := float64(pts[0].X), float64(pts[0].X)
	minY, maxY := float64(pts[0].Y), float64(pts[0].Y)
	for i := 1; i < 4; i++ {
		px, py := float64(pts[i].X), float64(pts[i].Y)
		if px < minX {
			minX = px
		}
		if px > maxX {
			maxX = px
		}
		if py < minY {
			minY = py
		}
		if py > maxY {
			maxY = py
		}
	}
	rx := minX - pad
	ry := minY - pad
	rw := (maxX - minX) + 2*pad
	rh := (maxY - minY) + 2*pad
	fx, okX := finiteFloat32From64(rx)
	fy, okY := finiteFloat32From64(ry)
	fw, okW := finiteFloat32From64(rw)
	fh, okH := finiteFloat32From64(rh)
	if !okX || !okY || !okW || !okH || fw < 0 || fh < 0 {
		return Rect{}, false
	}
	if !isFinite(fx+fw) || !isFinite(fy+fh) {
		return Rect{}, false
	}
	return Rect{X: fx, Y: fy, Width: fw, Height: fh}, true
}

func mapRectByEffect(n *RenderNode, es, er float32, r Rect) (Rect, bool) {
	if !validEffectDomain(es, er) || !isFiniteRect(r) {
		return Rect{}, false
	}
	if r.Empty() {
		return Rect{}, true
	}
	corners, ok := rectCornersFinite(r)
	if !ok {
		return Rect{}, false
	}
	var mapped [4]Point
	for i, c := range corners {
		mp, okPt := mapPointByEffect(n, es, er, c)
		if !okPt {
			return Rect{}, false
		}
		mapped[i] = mp
	}
	pad := float64(0)
	if er != 0 || float32(math.Trunc(float64(es))) != es {
		pad = 1
	}
	return aabbFromMappedCorners(mapped, pad)
}

func canMapBoundsFinite(n *RenderNode, es, er float32) bool {
	if n == nil {
		return false
	}
	_, ok := mapRectByEffect(n, es, er, n.bounds)
	return ok
}

// physEffectState mirrors internal/scene's cumulative physical transform and
// clip stack across Paint, HitTest, Unmap, and Scrollbar so visual existence
// and pointer interaction agree identically on all 2.5D trees.
type physEffectState struct {
	basePhys   float32
	accLogical float32
	xf         scene.Transform
	physClip   scene.Rect
	has25D     bool
}

func layerRootViewport(top *RenderNode) Rect {
	if top == nil {
		return Rect{}
	}
	if top.parentPtr != nil && top.parentPtr.isOverlayHost() {
		return top.parentPtr.clipRect
	}
	return top.clipRect
}

func newPhysEffectState(viewport Rect, scale float32) physEffectState {
	basePhys := normalizeScale(scale)
	physW := float32(int(math.Round(float64(viewport.Width) * float64(basePhys))))
	physH := float32(int(math.Round(float64(viewport.Height) * float64(basePhys))))
	return physEffectState{
		basePhys:   basePhys,
		accLogical: 1,
		xf:         scene.Transform{Scale: basePhys},
		physClip:   scene.Rect{X: viewport.X * basePhys, Y: viewport.Y * basePhys, W: physW, H: physH},
	}
}

func sceneRectFinite(r scene.Rect) bool {
	return isFinite(r.X) && isFinite(r.Y) && isFinite(r.W) && isFinite(r.H) &&
		isFinite(r.X+r.W) && isFinite(r.Y+r.H)
}

func nodePhysGeometryFinite(n *RenderNode, xf scene.Transform) bool {
	if !sceneRectFinite(xf.Rect(toSceneRect(n.bounds))) {
		return false
	}
	rs, _ := n.effectiveResolvedStyle()
	dir := n.effectiveLayoutDir()
	radii := resolvedRadii(rs, dir)
	borderW := resolvedBorderWidths(rs, dir)
	var maxR, maxB float32
	for i := range 4 {
		maxR = max(maxR, radii[i])
		maxB = max(maxB, borderW[i])
	}
	if (maxR > 0 && !isFinite(maxR*xf.Scale)) || (maxB > 0 && !isFinite(maxB*xf.Scale)) {
		return false
	}
	if n.flags&flagHasFocus != 0 && !n.bounds.Empty() {
		ringBounds := expandRect(n.bounds, focusRingWidth)
		if !sceneRectFinite(xf.Rect(toSceneRect(ringBounds))) || !isFinite((maxR+focusRingWidth)*xf.Scale) {
			return false
		}
	}
	return true
}

func nodeHasPresentedScaleLayer(n *RenderNode) bool {
	return n.cold != nil && n.cold.anim != nil && !n.cold.anim.scaleCooldownEnd.IsZero()
}

func appendSameLayerChain(dst []*RenderNode, n *RenderNode) ([]*RenderNode, bool) {
	has25D := false
	for cur := n; cur != nil && !cur.isOverlayHost(); cur = cur.parentPtr {
		dst = append(dst, cur)
		if _, _, effActive := nodeVisualEffect(cur); effActive {
			has25D = true
		}
	}
	return dst, has25D
}

// sceneLayerVisibleRect mirrors internal/scene's Layer.visible(nil, r) so
// Paint, HitTest, Unmap, and Scrollbar synchronously reject rotation layers
// whose inverse-mapped physical clip overflows float32.
func sceneLayerVisibleRect(es, er float32, layerOrigin scene.Point, r scene.Rect) (scene.Rect, bool) {
	if r.Empty() {
		return scene.Rect{}, false
	}
	inv := scene.Layer{Scale: float32(1 / float64(es)), Rotation: -er, Origin: layerOrigin}
	x0, y0 := float32(math.Inf(1)), float32(math.Inf(1))
	x1, y1 := float32(math.Inf(-1)), float32(math.Inf(-1))
	for _, c := range [4]scene.Point{
		{X: r.X, Y: r.Y},
		{X: r.X + r.W, Y: r.Y},
		{X: r.X, Y: r.Y + r.H},
		{X: r.X + r.W, Y: r.Y + r.H},
	} {
		p := inv.Map(c)
		if !isFinite(p.X) || !isFinite(p.Y) {
			return scene.Rect{}, false
		}
		x0, y0, x1, y1 = min(x0, p.X), min(y0, p.Y), max(x1, p.X), max(y1, p.Y)
	}
	x0, y0 = float32(math.Floor(float64(x0)-1)), float32(math.Floor(float64(y0)-1))
	x1, y1 = float32(math.Ceil(float64(x1)+1)), float32(math.Ceil(float64(y1)+1))
	res := scene.Rect{X: x0, Y: y0, W: x1 - x0, H: y1 - y0}
	if !sceneRectFinite(res) || res.Empty() {
		return scene.Rect{}, false
	}
	return res, true
}

// sceneLayerCompositedFinite mirrors internal/scene's Layer.composited(nil) so
// Paint, HitTest, Unmap, and Scrollbar synchronously reject layers whose
// forward-mapped physical bounding box overflows float32.
func sceneLayerCompositedFinite(es, er float32, layerOrigin scene.Point, bounds scene.Rect) bool {
	l := scene.Layer{Scale: es, Rotation: er, Origin: layerOrigin}
	x0, y0 := float32(math.Inf(1)), float32(math.Inf(1))
	x1, y1 := float32(math.Inf(-1)), float32(math.Inf(-1))
	for _, c := range [4]scene.Point{
		{X: bounds.X, Y: bounds.Y},
		{X: bounds.X + bounds.W, Y: bounds.Y},
		{X: bounds.X, Y: bounds.Y + bounds.H},
		{X: bounds.X + bounds.W, Y: bounds.Y + bounds.H},
	} {
		p := l.Map(c)
		if !isFinite(p.X) || !isFinite(p.Y) {
			return false
		}
		x0, y0, x1, y1 = min(x0, p.X), min(y0, p.Y), max(x1, p.X), max(y1, p.Y)
	}
	return isFinite(x1-x0) && isFinite(y1-y0)
}

func stepSceneScrollTransform(xf scene.Transform, snapX, snapY, basePhys float32) (scene.Transform, bool) {
	if snapX == 0 && snapY == 0 {
		return xf, true
	}
	nextXF := xf
	if nextXF.Scale == basePhys {
		nextXF.X -= snapX
		nextXF.Y -= snapY
	} else {
		inv := 1 / basePhys
		nextXF = nextXF.Translate(-snapX*inv, -snapY*inv)
	}
	if !validSceneTransform(nextXF) {
		return scene.Transform{}, false
	}
	return nextXF, true
}

func (s physEffectState) tryStepEffectLayer(es, er float32, origin Point) (scene.Rect, bool) {
	layerOrigin := s.xf.Apply(toScenePoint(origin))
	if !isFinite(layerOrigin.X) || !isFinite(layerOrigin.Y) {
		return scene.Rect{}, false
	}
	layerVis, okVis := sceneLayerVisibleRect(es, er, layerOrigin, s.physClip)
	if !okVis || !sceneLayerCompositedFinite(es, er, layerOrigin, layerVis) {
		return scene.Rect{}, false
	}
	return layerVis, true
}

func (s physEffectState) stepNode(n *RenderNode, wantScaleLayer bool) (physEffectState, bool, bool) {
	if n.isTransparentHost() {
		return s, false, true
	}
	next := s
	usedLayer := false
	es, er, effActive := nodeVisualEffect(n)
	if effActive {
		nextLogical := s.accLogical * es
		nextPhys := s.basePhys * nextLogical
		origin := effectOriginPoint(n)
		if !validEffectDomain(es, er) || !isInvertibleScale32(nextLogical) || !isInvertibleScale32(nextPhys) ||
			!isFinite(origin.X) || !isFinite(origin.Y) || !canMapBoundsFinite(n, es, er) {
			return physEffectState{}, false, false
		}
		next.accLogical = nextLogical
		next.has25D = true
		switch {
		case er != 0:
			layerVis, okLayer := s.tryStepEffectLayer(es, er, origin)
			if !okLayer {
				return physEffectState{}, false, false
			}
			next.physClip = layerVis
			usedLayer = true
		case wantScaleLayer:
			if layerVis, okLayer := s.tryStepEffectLayer(es, 0, origin); okLayer {
				next.physClip = layerVis
				usedLayer = true
				break
			}
			fallthrough
		default:
			nextXF := s.xf.ScaleAbout(es, toScenePoint(origin))
			if !validSceneTransform(nextXF) {
				return physEffectState{}, false, false
			}
			next.xf = nextXF
		}
	}
	if next.has25D && !nodePhysGeometryFinite(n, next.xf) {
		return physEffectState{}, false, false
	}
	return next, usedLayer, true
}

func (s physEffectState) stepClip(n *RenderNode) physEffectState {
	if n.flags&flagClips == 0 {
		return s
	}
	rs, _ := n.effectiveResolvedStyle()
	borderW := resolvedBorderWidths(rs, n.effectiveLayoutDir())
	inner := paddingBoxRect(n.bounds, borderW)
	s.physClip = s.xf.Rect(toSceneRect(inner)).Intersect(s.physClip)
	return s
}

func (s physEffectState) stepScroll(n *RenderNode) (physEffectState, bool) {
	var scCold *scrollCold
	if n.flags&flagScrollable != 0 {
		scCold = n.scrollCold()
	}
	if scCold == nil {
		return s, true
	}
	snapX, snapY := scCold.snappedPhysicalShift(s.basePhys)
	nextXF, ok := stepSceneScrollTransform(s.xf, snapX, snapY, s.basePhys)
	if !ok {
		return physEffectState{}, false
	}
	s.xf = nextXF
	return s, true
}

// applyNodeSummaryEffect applies 2.5D visual effect bounds expansion to (ink, hit)
// per ADR-023:141 (conservative union of pre-transform range and transformed AABB),
// clearing (ink, hit) while retaining below on degenerate/overflowing transforms (D4479:1472).
func applyNodeSummaryEffect(n *RenderNode, ink, hit Rect, below subtreeFlags) (Rect, Rect, subtreeFlags) {
	es, er, effActive := nodeVisualEffect(n)
	if !effActive {
		return ink, hit, below
	}
	if !validEffectDomain(es, er) {
		return Rect{}, Rect{}, below
	}
	mInk, okInk := mapRectByEffect(n, es, er, ink)
	mHit, okHit := mapRectByEffect(n, es, er, hit)
	if !okInk || !okHit {
		return Rect{}, Rect{}, below
	}
	uInk := ink.Union(mInk)
	uHit := hit.Union(mHit)
	if !isFiniteRect(uInk) || !isFiniteRect(uHit) {
		return Rect{}, Rect{}, below
	}
	return uInk, uHit, below
}

func unmapRectByEffect(n *RenderNode, es, er float32, r Rect) Rect {
	pad := float64(0)
	if es != 1 || er != 0 {
		pad = 1
	}
	return unmapRectByEffectWithPad(n, es, er, r, pad)
}

func unmapRectByEffectExact(n *RenderNode, es, er float32, r Rect) Rect {
	return unmapRectByEffectWithPad(n, es, er, r, 0)
}

func unmapRectByEffectWithPad(n *RenderNode, es, er float32, r Rect, pad float64) Rect {
	if r == unboundedClipRect {
		return unboundedClipRect
	}
	if r.Empty() {
		return Rect{}
	}
	if !validEffectDomain(es, er) {
		return Rect{}
	}
	if !isFiniteRect(r) {
		return unboundedClipRect
	}
	corners, ok := rectCornersFinite(r)
	if !ok {
		return unboundedClipRect
	}
	var unmapped [4]Point
	for i, c := range corners {
		up, okPt := unmapPointByEffect(n, es, er, c)
		if !okPt {
			return unboundedClipRect
		}
		unmapped[i] = up
	}
	res, okAABB := aabbFromMappedCorners(unmapped, pad)
	if !okAABB {
		return unboundedClipRect
	}
	return res
}

func nodeEffectiveChildClip(n *RenderNode, parentClip Rect) Rect {
	if n == nil {
		return parentClip
	}
	clip := parentClip
	if es, er, active := nodeVisualEffect(n); active {
		clip = unmapRectByEffect(n, es, er, clip)
	}
	if n.flags&flagClips != 0 {
		rs, _ := n.effectiveResolvedStyle()
		borderW := resolvedBorderWidths(rs, n.effectiveLayoutDir())
		return clip.Intersect(paddingBoxRect(n.bounds, borderW))
	}
	return clip
}

// windowToNodeHitPoint maps a window-space point into target's hit-testing space
// (unmapped by same-layer ancestor/self 2.5D effects and strict-ancestor scroll
// shifts, stopping strictly at any Overlay host boundary).
func windowToNodeHitPoint(t *treeStore, target *RenderNode, winPt Point) (Point, bool) {
	if t == nil || target == nil || target.flags&flagDead != 0 || !isFinite(winPt.X) || !isFinite(winPt.Y) {
		return Point{}, false
	}
	var chainBuf [nodeChainStackCap]*RenderNode
	chain := chainBuf[:0]
	for cur := target; cur != nil && !cur.isOverlayHost(); cur = cur.parentPtr {
		if cur.flags&flagDead != 0 {
			return Point{}, false
		}
		chain = append(chain, cur)
	}
	var phys physEffectState
	if len(chain) > 0 {
		phys = newPhysEffectState(layerRootViewport(chain[len(chain)-1]), t.presentedScale)
	}
	pt := winPt
	for i := range slices.Backward(chain) {
		cur := chain[i]
		var ok bool
		phys, _, ok = phys.stepNode(cur, nodeHasPresentedScaleLayer(cur))
		if !ok {
			return Point{}, false
		}
		if es, er, effActive := nodeVisualEffect(cur); effActive {
			if cur.hitExtent.Empty() {
				return Point{}, false
			}
			pt, ok = unmapPointByEffect(cur, es, er, pt)
			if !ok {
				return Point{}, false
			}
		}
		if i > 0 {
			phys = phys.stepClip(cur)
			phys, ok = phys.stepScroll(cur)
			if !ok {
				return Point{}, false
			}
			if cur.flags&flagScrollable != 0 {
				if sc := cur.scrollCold(); sc != nil {
					pt = pt.Add(sc.presentedScrollShift(phys.basePhys))
				}
			}
		}
	}
	if !isFinite(pt.X) || !isFinite(pt.Y) {
		return Point{}, false
	}
	return pt, true
}

// windowToNodeLocal converts a window-space point into target's local coordinate
// space (relative to eventGeometryNode(target).bounds.Origin).
func windowToNodeLocal(t *treeStore, target *RenderNode, winPt Point) (Point, bool) {
	geom := eventGeometryNode(target)
	if geom == nil || geom.flags&(flagDead|flagHidden) != 0 {
		return Point{}, false
	}
	hitPt, ok := windowToNodeHitPoint(t, geom, winPt)
	if !ok {
		return Point{}, false
	}
	local := hitPt.Sub(Point{X: geom.bounds.X, Y: geom.bounds.Y})
	if !isFinite(local.X) || !isFinite(local.Y) {
		return Point{}, false
	}
	return local, true
}
