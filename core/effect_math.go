package core

import (
	"math"
	"slices"

	"github.com/linuxsong/ambi/internal/scene"
)

const (
	effectScaleMin      = float32(1e-5)
	effectScaleMax      = float32(1e5)
	effectCoordMax      = float32(1e10)
	effectPhysCoordMax  = float32(1e15)
	maxEffectLayerDepth = uint8(32)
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

func inEffectScaleRange(s float32) bool {
	return s >= effectScaleMin && s <= effectScaleMax
}

func absAtMost32(v, bound float32) bool {
	return v >= -bound && v <= bound
}

func pointInEffectCoordBox(pt Point) bool {
	return absAtMost32(pt.X, effectCoordMax) && absAtMost32(pt.Y, effectCoordMax)
}

func rectInEffectCoordBox(r Rect) bool {
	return absAtMost32(r.X, effectCoordMax) &&
		absAtMost32(r.Y, effectCoordMax) &&
		r.Width >= 0 && r.Width <= effectCoordMax &&
		r.Height >= 0 && r.Height <= effectCoordMax &&
		absAtMost32(r.X+r.Width, effectCoordMax) &&
		absAtMost32(r.Y+r.Height, effectCoordMax)
}

// validEffectDomain is the single source of truth for the 2.5D engineering-safe
// transform domain across Summary, Paint, HitTest, Unmap, and Scrollbar (D4667).
func validEffectDomain(es, er float32) bool {
	return inEffectScaleRange(es) && isFinite(er)
}

// validNodeEffectGeometry validates a node's 2.5D transform parameters, bounds
// (allowing 0-width / 0-height containers), border/radius geometry, and resolved
// transform origin.
func validNodeEffectGeometry(n *RenderNode, es, er float32) (Point, bool) {
	if n == nil || !validEffectDomain(es, er) || !nodeEffectGeometryOK(n) {
		return Point{}, false
	}
	origin := effectOriginPoint(n)
	if !pointInEffectCoordBox(origin) {
		return Point{}, false
	}
	return origin, true
}

// validSceneTransform enforces both Transform.Valid() and finite positive
// float32 reciprocal scale.
func validSceneTransform(xf scene.Transform) bool {
	return xf.Valid() && isInvertibleScale32(xf.Scale)
}

func physTransformInEffectDomain(xf scene.Transform) bool {
	return inEffectScaleRange(xf.Scale) &&
		absAtMost32(xf.X, effectPhysCoordMax) &&
		absAtMost32(xf.Y, effectPhysCoordMax)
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

// physEffectState enforces the closed 2.5D engineering-safe transform domain
// (D4667) identically across Paint, Canvas check-only, HitTest, Unmap,
// Scrollbar, and EditablePointer.
type physEffectState struct {
	basePhys      float32
	accLogical    float32
	accLayerScale float32
	xf            scene.Transform
	layerDepth    uint8
	has25D        bool
	viewportOK    bool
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
	return physEffectState{
		basePhys:      basePhys,
		accLogical:    1,
		accLayerScale: 1,
		xf:            scene.Transform{Scale: basePhys},
		viewportOK:    inEffectScaleRange(basePhys) && (viewport == unboundedClipRect || rectInEffectCoordBox(viewport)),
	}
}

func nodeEffectGeometryOK(n *RenderNode) bool {
	if !rectInEffectCoordBox(n.bounds) {
		return false
	}
	rs, _ := n.effectiveResolvedStyle()
	if rs == nil {
		return true
	}
	dir := n.effectiveLayoutDir()
	borderW := resolvedBorderWidths(rs, dir)
	radii := resolvedRadii(rs, dir)
	for i := range 4 {
		bw := borderW[i]
		if !(bw >= 0 && bw <= effectCoordMax) {
			return false
		}
		r := radii[i]
		if !math.IsInf(float64(r), 1) && !(r >= 0 && r <= effectCoordMax) {
			return false
		}
	}
	return true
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

func (s physEffectState) stepEffect(n *RenderNode, es, er float32, wantMovingScaleLayer bool) (physEffectState, bool, bool) {
	if !s.viewportOK || !physTransformInEffectDomain(s.xf) {
		return physEffectState{}, false, false
	}
	origin, ok := validNodeEffectGeometry(n, es, er)
	if !ok {
		return physEffectState{}, false, false
	}
	nextLogical := s.accLogical * es
	nextPhys := s.basePhys * nextLogical
	if !inEffectScaleRange(nextLogical) || !inEffectScaleRange(nextPhys) {
		return physEffectState{}, false, false
	}
	next := s
	next.accLogical = nextLogical
	next.has25D = true

	nextLayerScale := s.accLayerScale * es
	canPushLayer := s.layerDepth < maxEffectLayerDepth && inEffectScaleRange(nextLayerScale)
	if er != 0 {
		if !canPushLayer {
			return physEffectState{}, false, false
		}
		next.accLayerScale = nextLayerScale
		next.layerDepth++
		return next, true, true
	}
	if wantMovingScaleLayer && canPushLayer {
		next.accLayerScale = nextLayerScale
		next.layerDepth++
		return next, true, true
	}
	nextXF := s.xf.ScaleAbout(es, toScenePoint(origin))
	if !physTransformInEffectDomain(nextXF) {
		return physEffectState{}, false, false
	}
	next.xf = nextXF
	return next, false, true
}

func (s physEffectState) stepNode(n *RenderNode, wantMovingScaleLayer bool) (physEffectState, bool, bool) {
	if n.isTransparentHost() {
		return s, false, true
	}
	next := s
	usedLayer := false
	if es, er, effActive := nodeVisualEffect(n); effActive {
		var ok bool
		next, usedLayer, ok = s.stepEffect(n, es, er, wantMovingScaleLayer)
		if !ok {
			return physEffectState{}, false, false
		}
	}
	if next.has25D && !nodeEffectGeometryOK(n) {
		return physEffectState{}, false, false
	}
	return next, usedLayer, true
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
	if s.has25D && (!absAtMost32(nextXF.X, effectPhysCoordMax) || !absAtMost32(nextXF.Y, effectPhysCoordMax)) {
		return physEffectState{}, false
	}
	s.xf = nextXF
	return s, true
}

func (s physEffectState) stepPinnedRow(m pinnedRowMetrics, zone pinnedRowZone) physEffectState {
	if m.active && zone != pinnedZoneCenter {
		s.xf.X = m.zoneNextXF(zone)
	}
	return s
}

// applyNodeSummaryEffect applies 2.5D visual effect bounds expansion to (ink, hit)
// per ADR-023:141 (conservative union of pre-transform range and transformed AABB),
// clearing (ink, hit) while retaining below on out-of-domain transforms (D4667).
func applyNodeSummaryEffect(n *RenderNode, ink, hit Rect, below subtreeFlags) (Rect, Rect, subtreeFlags) {
	es, er, effActive := nodeVisualEffect(n)
	if !effActive {
		return ink, hit, below
	}
	if _, ok := validNodeEffectGeometry(n, es, er); !ok {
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
	if _, ok := validNodeEffectGeometry(n, es, er); !ok {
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

func unmapWindowPointThroughPinnedRow(
	t *treeStore,
	row, child *RenderNode,
	pt Point,
	phys physEffectState,
	checkClips bool,
) (Point, physEffectState, bool) {
	m := computePinnedRowMetricsWithBaseX(t, row, phys.basePhys, phys.xf.X)
	if !m.active {
		return pt, phys, true
	}
	zone := pinnedChildZone(row, child)
	if zone == pinnedZoneCenter {
		if checkClips && !(pt.X >= m.centerClipLeft && pt.X < m.centerClipRight) {
			return Point{}, physEffectState{}, false
		}
		return pt, phys, true
	}
	pt.X = m.unprojectZonePtX(zone, pt.X)
	return pt, phys.stepPinnedRow(m, zone), true
}

// mapWindowPointToNode maps winPt into target's hit-testing space by unmapping
// same-layer ancestor/self 2.5D effects, strict-ancestor scroll shifts, and
// active PinnedRow projections (stopping strictly at any Overlay host boundary).
// When checkClips is true, it also verifies every clipping node and active
// PinnedRow center channel along the same-layer chain.
func mapWindowPointToNode(t *treeStore, target *RenderNode, winPt Point, checkClips bool) (Point, bool) {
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
	for i, cur := range slices.Backward(chain) {
		var ok bool
		phys, _, ok = phys.stepNode(cur, nodeHasLiveMovingScale(cur))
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
		if checkClips && cur.flags&flagClips != 0 {
			rs, _ := cur.effectiveResolvedStyle()
			dir := cur.effectiveLayoutDir()
			if !pointInInsetRoundedClip(cur.bounds, resolvedBorderWidths(rs, dir), resolvedRadii(rs, dir), pt) {
				return Point{}, false
			}
		}
		if i == 0 {
			continue
		}
		if isPinnedRowActive(cur) {
			pt, phys, ok = unmapWindowPointThroughPinnedRow(t, cur, chain[i-1], pt, phys, checkClips)
			if !ok {
				return Point{}, false
			}
			continue
		}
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
	if !isFinite(pt.X) || !isFinite(pt.Y) {
		return Point{}, false
	}
	return pt, true
}

// windowToNodeHitPoint maps a window-space point into target's hit-testing space
// (unmapped by same-layer ancestor/self 2.5D effects, strict-ancestor scroll
// shifts, and active PinnedRow projections, stopping at any Overlay host boundary).
func windowToNodeHitPoint(t *treeStore, target *RenderNode, winPt Point) (Point, bool) {
	return mapWindowPointToNode(t, target, winPt, false)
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
