package core

import (
	"math"
	"slices"
	"time"
)

const (
	scrollbarTrackWidth       float32 = 10
	scrollbarRestThumbWidth   float32 = 5
	scrollbarActiveThumbWidth float32 = 8
	scrollbarMinThumbLen      float32 = 24
	scrollbarBaseAlpha        float32 = 0.8
	scrollbarIdleDelay                = 800 * time.Millisecond
	scrollbarIdleTimerKey     uint64  = 1
)

type scrollbarPhase uint8

const (
	scrollbarPhaseHidden scrollbarPhase = iota
	scrollbarPhaseFadeIn
	scrollbarPhaseVisible
	scrollbarPhaseFadeOut
)

type scrollbarAxisState struct {
	phase       scrollbarPhase
	fadeStart   time.Time
	fadeEnd     time.Time
	fadeFrom    float32
	deadline    time.Time
	hasDeadline bool
	lastOpacity float32
	wasDrawable bool
	wasHeld     bool
}

type scrollbarAffine2D struct {
	a, b, c, d, tx, ty float64
}

func identityScrollbarAffine2D() scrollbarAffine2D {
	return scrollbarAffine2D{a: 1, d: 1}
}

func (m scrollbarAffine2D) isLinearIdentity() bool {
	return m.a == 1 && m.b == 0 && m.c == 0 && m.d == 1
}

func (m scrollbarAffine2D) isFinite() bool {
	return isFinite64(m.a) && isFinite64(m.b) && isFinite64(m.c) && isFinite64(m.d) && isFinite64(m.tx) && isFinite64(m.ty)
}

func (m scrollbarAffine2D) translate(dx, dy float32) scrollbarAffine2D {
	dx64, dy64 := float64(dx), float64(dy)
	return scrollbarAffine2D{
		a:  m.a,
		b:  m.b,
		c:  m.c,
		d:  m.d,
		tx: m.tx + m.a*dx64 + m.c*dy64,
		ty: m.ty + m.b*dx64 + m.d*dy64,
	}
}

func (m scrollbarAffine2D) concatEffect(origin Point, es, er float32) scrollbarAffine2D {
	ox, oy := float64(origin.X), float64(origin.Y)
	s := float64(es)
	var m00, m01, m10, m11 float64
	if er == 0 {
		m00, m01 = s, 0
		m10, m11 = 0, s
	} else {
		sin, cos := math.Sincos(float64(er))
		m00, m01 = s*cos, -s*sin
		m10, m11 = s*sin, s*cos
	}
	etx := ox - (m00*ox + m01*oy)
	ety := oy - (m10*ox + m11*oy)
	return scrollbarAffine2D{
		a:  m.a*m00 + m.c*m10,
		b:  m.b*m00 + m.d*m10,
		c:  m.a*m01 + m.c*m11,
		d:  m.b*m01 + m.d*m11,
		tx: m.a*etx + m.c*ety + m.tx,
		ty: m.b*etx + m.d*ety + m.ty,
	}
}

func (m scrollbarAffine2D) invert() (scrollbarAffine2D, bool) {
	if !m.isFinite() {
		return scrollbarAffine2D{}, false
	}
	det := m.a*m.d - m.b*m.c
	if !(det > 0) || math.IsInf(det, 0) {
		return scrollbarAffine2D{}, false
	}
	invDet := 1.0 / det
	ia := m.d * invDet
	ib := -m.b * invDet
	ic := -m.c * invDet
	id := m.a * invDet
	res := scrollbarAffine2D{
		a:  ia,
		b:  ib,
		c:  ic,
		d:  id,
		tx: -(ia*m.tx + ic*m.ty),
		ty: -(ib*m.tx + id*m.ty),
	}
	if !res.isFinite() {
		return scrollbarAffine2D{}, false
	}
	return res, true
}

func (m scrollbarAffine2D) apply(pt Point) (Point, bool) {
	if !isFinite(pt.X) || !isFinite(pt.Y) {
		return Point{}, false
	}
	x := m.a*float64(pt.X) + m.c*float64(pt.Y) + m.tx
	y := m.b*float64(pt.X) + m.d*float64(pt.Y) + m.ty
	fx, okX := finiteFloat32From64(x)
	fy, okY := finiteFloat32From64(y)
	if !okX || !okY {
		return Point{}, false
	}
	return Point{X: fx, Y: fy}, true
}

func (m scrollbarAffine2D) mapRectAABB(r Rect) (Rect, bool) {
	if r.Empty() {
		return Rect{}, false
	}
	corners, ok := rectCornersFinite(r)
	if !ok {
		return Rect{}, false
	}
	var mapped [4]Point
	for i, c := range corners {
		mp, okPt := m.apply(c)
		if !okPt {
			return Rect{}, false
		}
		mapped[i] = mp
	}
	pad := float64(0)
	if !m.isLinearIdentity() {
		pad = 1
	}
	return aabbFromMappedCorners(mapped, pad)
}

type scrollbarAxisGeom struct {
	ok            bool
	localLogical  bool
	localPhysRect Rect
	physRadius    float32
	winHitRect    Rect
	winThumbRect  Rect
	trackSpan     float32
}

type scrollbarTarget struct {
	nodeID NodeID
	axis   scrollbarAxis
}

type scrollbarHoverState struct {
	target      scrollbarTarget
	pointerID   PointerID
	pointerType PointerType
}

func (h scrollbarHoverState) matchesPointer(id PointerID, typ PointerType) bool {
	return h.target.nodeID.Valid() && h.pointerID == id && h.pointerType == typ
}

type scrollbarDragMode uint8

const (
	scrollbarDragNone scrollbarDragMode = iota
	scrollbarDragThumb
	scrollbarDragTrackPage
)

type scrollbarDragState struct {
	mode             scrollbarDragMode
	target           scrollbarTarget
	pointerID        PointerID
	pointerType      PointerType
	owningButton     PointerButton
	startPointerAxis float32
	startOffset      float32
}

func (d scrollbarDragState) active() bool {
	return d.mode != scrollbarDragNone && d.target.nodeID.Valid()
}

func (d scrollbarDragState) matchesPointer(id PointerID, typ PointerType) bool {
	return d.active() && d.pointerID == id && d.pointerType == typ
}

type scrollbarReleasePending struct {
	at            time.Time
	hasReleasedAt bool
}

type presentedScrollbarClip struct {
	winBounds Rect
	borderW   [4]float32
	radii     [4]float32
	invXF     scrollbarAffine2D
	hasXF     bool
}

type presentedScrollbarAxis struct {
	nodeID       NodeID
	axis         scrollbarAxis
	paintOrder   uint32
	winHitRect   Rect
	winThumbRect Rect
	clipStart    uint32
	clipCount    uint16
	invXF        scrollbarAffine2D
	hasXF        bool
}

type presentedScrollbarOccluder struct {
	paintOrder uint32
	winBounds  Rect
	radii      [4]float32
	clipStart  uint32
	clipCount  uint16
	invXF      scrollbarAffine2D
	hasXF      bool
}

type presentedScrollbarSnapshot struct {
	axes      []presentedScrollbarAxis
	occluders []presentedScrollbarOccluder
	clips     []presentedScrollbarClip
	unionHit  Rect
	paintSeq  uint32
}

func (s *presentedScrollbarSnapshot) reset() {
	s.axes = s.axes[:0]
	s.occluders = s.occluders[:0]
	s.clips = s.clips[:0]
	s.unionHit = Rect{}
	s.paintSeq = 0
}

type scrollbarAxisCommit struct {
	nodeID   NodeID
	axisMask uint8
	axes     [2]scrollbarAxisState
	offset   Point
}

type scrollbarPaintState struct {
	commitLog             []scrollbarAxisCommit
	animLog               []NodeID
	trackedLog            []NodeID
	drawableAxes          map[NodeID]uint8
	nextDrawableAxes      map[NodeID]uint8
	pendingFlashScrollIDs []NodeID

	recordSnap       bool
	curXF            scrollbarAffine2D
	effectDepth      int
	scrollShiftStack []Point
	clipStack        []presentedScrollbarClip

	lastPaintNow            time.Time
	hasLastPaintNow         bool
	verifyScrollbarNow      time.Time
	hasVerifyScrollbarNow   bool
	verifyAnimIDs           map[NodeID]struct{}
	verifyAutoHideTracked   map[NodeID]struct{}
	verifyEarliestDL        time.Time
	verifyHasEarliestDL     bool
	verifyPendingReleaseIDs []NodeID
}

type scrollbarSampleInput struct {
	canAxis         bool
	hasOverflow     bool
	geomOK          bool
	autoHide        bool
	axisMoved       bool
	flashPending    bool
	flashAcceptedAt time.Time
	held            bool
	releasedAt      time.Time
	hasReleasedAt   bool
	durFast         time.Duration
	durSlow         time.Duration
	easeEnter       Easing
	easeExit        Easing
}

type scrollbarHitCandidate struct {
	nodeID     NodeID
	axis       scrollbarAxis
	paintOrder uint32
	visible    bool
	inThumb    bool
}

func treeScrollbarAutoHide(t *treeStore) bool {
	return t != nil && t.app != nil && t.app.scrollbarAutoHide
}

func windowScrollbarAutoHideActive(w *Window) bool {
	return w != nil && !w.closed && !w.hidden && w.app != nil && w.app.scrollbarAutoHide
}

func effectiveScrollbarVisibility(n *RenderNode, rs *resolvedStyle, axis scrollbarAxis) ScrollbarVisibility {
	if v, ok := rs.scrollbarVisibilityAt(axis); ok {
		return v
	}
	if sc := n.scrollCold(); sc != nil {
		if axis == scrollbarHorizontal {
			return normalizeScrollbarVisibility(sc.scrollbarX)
		}
		return normalizeScrollbarVisibility(sc.scrollbarY)
	}
	return ScrollbarVisibilityAutomatic
}

// scrollbarTrackVisible symmetrically requires both visible width and height of
// the clipped track to be at least scrollbarTrackWidth (10 logical px).
func scrollbarTrackVisible(track, visBounds Rect) bool {
	vis := track.Intersect(visBounds)
	return vis.Width >= scrollbarTrackWidth && vis.Height >= scrollbarTrackWidth
}

func unionRect(a, b Rect) Rect {
	if a.Empty() {
		return b
	}
	if b.Empty() {
		return a
	}
	x0 := min(a.X, b.X)
	y0 := min(a.Y, b.Y)
	x1 := max(a.X+a.Width, b.X+b.Width)
	y1 := max(a.Y+a.Height, b.Y+b.Height)
	return Rect{X: x0, Y: y0, Width: x1 - x0, Height: y1 - y0}
}

// shiftLocalRectByAncestors subtracts ancestor presentedScrollShift values in
// inner-to-outer order, matching shiftRectToWindowCoords bit-for-bit.
func shiftLocalRectByAncestors(r Rect, shifts []Point) Rect {
	for _, sh := range slices.Backward(shifts) {
		r.X -= sh.X
		r.Y -= sh.Y
	}
	return r
}

// pointInScrollbarThumbBand tests whether window-logical pt falls inside the
// full 10px track cross-axis width aligned with the thumb's scroll-axis interval.
func pointInScrollbarThumbBand(axis scrollbarAxis, winHitRect, winThumbRect Rect, pt Point) bool {
	if !winHitRect.Contains(pt) {
		return false
	}
	if axis == scrollbarHorizontal {
		return pt.X >= winThumbRect.X && pt.X < winThumbRect.X+winThumbRect.Width
	}
	return pt.Y >= winThumbRect.Y && pt.Y < winThumbRect.Y+winThumbRect.Height
}

func scrollbarCandidateBetter(cand, best scrollbarHitCandidate) bool {
	candThumb := cand.visible && cand.inThumb
	bestThumb := best.visible && best.inThumb
	if candThumb != bestThumb {
		return candThumb
	}
	if candThumb {
		if cand.paintOrder != best.paintOrder {
			return cand.paintOrder > best.paintOrder
		}
	} else if cand.paintOrder != best.paintOrder {
		return cand.paintOrder < best.paintOrder
	}
	if cand.nodeID == best.nodeID && cand.axis != best.axis {
		return cand.axis == scrollbarVertical
	}
	return false
}

func pointInPresentedClip(c presentedScrollbarClip, pt Point) bool {
	if c.hasXF {
		var ok bool
		pt, ok = c.invXF.apply(pt)
		if !ok {
			return false
		}
	}
	if c.borderW != ([4]float32{}) {
		return pointInInsetRoundedClip(c.winBounds, c.borderW, c.radii, pt)
	}
	return pointInRoundedRect(c.winBounds, c.radii, pt)
}

func pointMatchesPresentedClips(clips []presentedScrollbarClip, start uint32, count uint16, pt Point) bool {
	s := int(start)
	e := s + int(count)
	if e > len(clips) {
		return false
	}
	for i := s; i < e; i++ {
		if !pointInPresentedClip(clips[i], pt) {
			return false
		}
	}
	return true
}

func presentedAxisOccluded(snap *presentedScrollbarSnapshot, axOrder uint32, pt Point) bool {
	for _, occ := range slices.Backward(snap.occluders) {
		if occ.paintOrder <= axOrder {
			break
		}
		testPt := pt
		if occ.hasXF {
			var ok bool
			testPt, ok = occ.invXF.apply(pt)
			if !ok {
				continue
			}
		}
		if pointInRoundedRect(occ.winBounds, occ.radii, testPt) &&
			pointMatchesPresentedClips(snap.clips, occ.clipStart, occ.clipCount, pt) {
			return true
		}
	}
	return false
}

func hitTestPresentedScrollbar(snap *presentedScrollbarSnapshot, pt Point) (presentedScrollbarAxis, bool) {
	if snap == nil || len(snap.axes) == 0 || !snap.unionHit.Contains(pt) {
		return presentedScrollbarAxis{}, false
	}
	var best presentedScrollbarAxis
	var bestCand scrollbarHitCandidate
	found := false
	for i := range snap.axes {
		ax := snap.axes[i]
		testPt := pt
		if ax.hasXF {
			var ok bool
			testPt, ok = ax.invXF.apply(pt)
			if !ok {
				continue
			}
		}
		if !ax.winHitRect.Contains(testPt) || !pointMatchesPresentedClips(snap.clips, ax.clipStart, ax.clipCount, pt) {
			continue
		}
		if presentedAxisOccluded(snap, ax.paintOrder, pt) {
			continue
		}
		cand := scrollbarHitCandidate{
			nodeID:     ax.nodeID,
			axis:       ax.axis,
			paintOrder: ax.paintOrder,
			visible:    true,
			inThumb:    pointInScrollbarThumbBand(ax.axis, ax.winHitRect, ax.winThumbRect, testPt),
		}
		if !found || scrollbarCandidateBetter(cand, bestCand) {
			best = ax
			bestCand = cand
			found = true
		}
	}
	return best, found
}

func nodeWindowInnerClipContains(t *treeStore, node *RenderNode, pt Point) bool {
	if node == nil || node.flags&flagClips == 0 {
		return true
	}
	rs, _ := node.effectiveResolvedStyle()
	dir := node.effectiveLayoutDir()
	borderW := resolvedBorderWidths(rs, dir)
	radii := resolvedRadii(rs, dir)
	winBounds := shiftRectToWindowCoords(t, node, node.bounds)
	return pointInInsetRoundedClip(winBounds, borderW, radii, pt)
}

func nodeAndAncestorsWindowInnerClipContains(t *treeStore, node *RenderNode, pt Point) bool {
	for anc := node; anc != nil && !anc.isOverlayHost(); anc = anc.parentPtr {
		if !nodeWindowInnerClipContains(t, anc, pt) {
			return false
		}
	}
	return true
}

// mapWindowPointToNodeChecked maps winPt into target's local hit-testing space
// while verifying every clipping node along the same-layer chain (including target).
func mapWindowPointToNodeChecked(t *treeStore, target *RenderNode, winPt Point) (Point, bool) {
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
		if cur.flags&flagClips != 0 {
			rs, _ := cur.effectiveResolvedStyle()
			dir := cur.effectiveLayoutDir()
			if !pointInInsetRoundedClip(cur.bounds, resolvedBorderWidths(rs, dir), resolvedRadii(rs, dir), pt) {
				return Point{}, false
			}
		}
		if i > 0 {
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

func resolveScrollbarHoverPoint(t *treeStore, cur *RenderNode, geoms [2]scrollbarAxisGeom, pt Point) (Point, bool) {
	useLocal := (geoms[scrollbarVertical].ok && geoms[scrollbarVertical].localLogical) ||
		(geoms[scrollbarHorizontal].ok && geoms[scrollbarHorizontal].localLogical)
	if useLocal {
		return mapWindowPointToNodeChecked(t, cur, pt)
	}
	if !nodeAndAncestorsWindowInnerClipContains(t, cur, pt) {
		return Point{}, false
	}
	return pt, true
}

func resolveLiveScrollbarTarget(
	t *treeStore,
	rawHit *RenderNode,
	pt Point,
	requireVisible bool,
) (scrollbarTarget, *RenderNode, scrollbarAxisGeom, bool) {
	if t == nil || rawHit == nil {
		return scrollbarTarget{}, nil, scrollbarAxisGeom{}, false
	}
	var best scrollbarHitCandidate
	var bestNode *RenderNode
	var bestGeom scrollbarAxisGeom
	found := false
	scale := normalizeScale(t.presentedScale)
	var depthOrder uint32
	for cur := rawHit; cur != nil && !cur.isOverlayHost(); cur = cur.parentPtr {
		depthOrder++
		if cur.flags&flagScrollable == 0 || !nodeEligibleForPointer(t, cur) || effectiveNodeOpacity(cur) <= 0 {
			continue
		}
		sc := cur.scrollCold()
		if sc == nil {
			continue
		}
		rs, _ := cur.effectiveResolvedStyle()
		geoms := computeScrollbarGeometry(t, cur, rs, scale, [2]bool{})
		if !geoms[scrollbarVertical].ok && !geoms[scrollbarHorizontal].ok {
			continue
		}
		testPt, ok := resolveScrollbarHoverPoint(t, cur, geoms, pt)
		if !ok {
			continue
		}
		for ax := range scrollbarAxis(2) {
			geom := geoms[ax]
			if !geom.ok || geom.trackSpan <= 0 || !geom.winHitRect.Contains(testPt) {
				continue
			}
			visible := sc.scrollbar[ax].lastOpacity > 0
			if requireVisible && !visible {
				continue
			}
			cand := scrollbarHitCandidate{
				nodeID:     cur.id,
				axis:       ax,
				paintOrder: depthOrder,
				visible:    visible,
				inThumb:    pointInScrollbarThumbBand(ax, geom.winHitRect, geom.winThumbRect, testPt),
			}
			if !found || scrollbarCandidateBetter(cand, best) {
				best = cand
				bestNode = cur
				bestGeom = geom
				found = true
			}
		}
	}
	if !found {
		return scrollbarTarget{}, nil, scrollbarAxisGeom{}, false
	}
	return scrollbarTarget{nodeID: best.nodeID, axis: best.axis}, bestNode, bestGeom, true
}

func resolveScrollbarHoverTarget(t *treeStore, rawHit *RenderNode, pt Point) (scrollbarTarget, bool) {
	target, _, _, ok := resolveLiveScrollbarTarget(t, rawHit, pt, false)
	return target, ok
}

func verticalScrollbarTrack(winPB, winVisPB Rect, dir LayoutDirection) (Rect, bool) {
	var trackX float32
	vTrackOK := false
	if dir == LayoutDirectionRightToLeft {
		left := max(winPB.X, winVisPB.X)
		if left+scrollbarTrackWidth <= winPB.X+winPB.Width {
			trackX = left
			vTrackOK = true
		}
	} else {
		right := min(winPB.X+winPB.Width, winVisPB.X+winVisPB.Width)
		if right-scrollbarTrackWidth >= winPB.X {
			trackX = right - scrollbarTrackWidth
			vTrackOK = true
		}
	}
	if !vTrackOK {
		return Rect{}, false
	}
	vTrack := Rect{X: trackX, Y: winPB.Y, Width: scrollbarTrackWidth, Height: winPB.Height}
	if !scrollbarTrackVisible(vTrack, winVisPB) {
		return Rect{}, false
	}
	return vTrack, true
}

func horizontalScrollbarTrack(winVisPB Rect, dir LayoutDirection, hasVertical bool) (Rect, bool) {
	hvis := winVisPB
	if hasVertical {
		if dir == LayoutDirectionRightToLeft {
			hvis.X += scrollbarTrackWidth
		}
		hvis.Width -= scrollbarTrackWidth
	}
	if hvis.Width < scrollbarTrackWidth || hvis.Height < scrollbarTrackWidth {
		return Rect{}, false
	}
	return Rect{
		X:      hvis.X,
		Y:      hvis.Y + hvis.Height - scrollbarTrackWidth,
		Width:  hvis.Width,
		Height: scrollbarTrackWidth,
	}, true
}

func computeScrollbarThumbRect(
	axis scrollbarAxis,
	track Rect,
	view, minOff, maxOff, offset float32,
	active bool,
) (rawThumb Rect, trackSpan float32) {
	trackLen := track.Height
	trackOrigin := track.Y
	if axis == scrollbarHorizontal {
		trackLen = track.Width
		trackOrigin = track.X
	}
	contentSpan := view + (maxOff - minOff)
	thumbLen := trackLen
	if contentSpan > 0 {
		minLen := min(scrollbarMinThumbLen, trackLen)
		thumbLen = clampScrollAxis(trackLen*view/contentSpan, minLen, trackLen)
	}
	trackSpan = max(float32(0), trackLen-thumbLen)
	ratio := clamp01Finite((offset - minOff) / (maxOff - minOff))
	thumbW := scrollbarRestThumbWidth
	if active {
		thumbW = scrollbarActiveThumbWidth
	}
	inset := (scrollbarTrackWidth - thumbW) * 0.5
	if axis == scrollbarHorizontal {
		return Rect{
			X:      trackOrigin + ratio*trackSpan,
			Y:      track.Y + inset,
			Width:  thumbLen,
			Height: thumbW,
		}, trackSpan
	}
	return Rect{
		X:      track.X + inset,
		Y:      trackOrigin + ratio*trackSpan,
		Width:  thumbW,
		Height: thumbLen,
	}, trackSpan
}

func buildScrollbarAxisGeom(
	axis scrollbarAxis,
	winTrack Rect,
	view, minOff, maxOff, offset float32,
	s, ancPhysShiftX, ancPhysShiftY float32,
	active bool,
) scrollbarAxisGeom {
	rawWinThumb, trackSpan := computeScrollbarThumbRect(axis, winTrack, view, minOff, maxOff, offset, active)
	winPhysX0 := float32(math.Round(float64(rawWinThumb.X) * float64(s)))
	winPhysY0 := float32(math.Round(float64(rawWinThumb.Y) * float64(s)))
	winPhysX1 := float32(math.Round(float64(rawWinThumb.X+rawWinThumb.Width) * float64(s)))
	winPhysY1 := float32(math.Round(float64(rawWinThumb.Y+rawWinThumb.Height) * float64(s)))
	if winPhysX1 < winPhysX0+1 {
		winPhysX1 = winPhysX0 + 1
	}
	if winPhysY1 < winPhysY0+1 {
		winPhysY1 = winPhysY0 + 1
	}
	winPhysW := winPhysX1 - winPhysX0
	winPhysH := winPhysY1 - winPhysY0
	return scrollbarAxisGeom{
		ok: true,
		localPhysRect: Rect{
			X:      winPhysX0 + ancPhysShiftX,
			Y:      winPhysY0 + ancPhysShiftY,
			Width:  winPhysW,
			Height: winPhysH,
		},
		physRadius: min(winPhysW, winPhysH) * 0.5,
		winHitRect: winTrack,
		winThumbRect: Rect{
			X:      winPhysX0 / s,
			Y:      winPhysY0 / s,
			Width:  winPhysW / s,
			Height: winPhysH / s,
		},
		trackSpan: trackSpan,
	}
}

func buildLocalScrollbarAxisGeom(
	axis scrollbarAxis,
	localTrack Rect,
	view, minOff, maxOff, offset float32,
	active bool,
) scrollbarAxisGeom {
	rawThumb, trackSpan := computeScrollbarThumbRect(axis, localTrack, view, minOff, maxOff, offset, active)
	return scrollbarAxisGeom{
		ok:           true,
		localLogical: true,
		physRadius:   min(rawThumb.Width, rawThumb.Height) * 0.5,
		winHitRect:   localTrack,
		winThumbRect: rawThumb,
		trackSpan:    trackSpan,
	}
}

func computeNodeLocalClip25D(chain []*RenderNode, s float32, wantScaleLayer func(*RenderNode) bool) (Rect, bool) {
	top := chain[len(chain)-1]
	clip := layerRootViewport(top)
	if clip.Empty() {
		return Rect{}, false
	}
	phys := newPhysEffectState(clip, s)
	for i, cur := range slices.Backward(chain) {
		es, er, effActive := nodeVisualEffect(cur)
		var ok bool
		phys, _, ok = phys.stepNode(cur, wantScaleLayer(cur))
		if !ok || (effActive && cur.inkBounds.Empty()) {
			return Rect{}, false
		}
		if effActive {
			clip = unmapRectByEffectExact(cur, es, er, clip)
			if clip.Empty() {
				return Rect{}, false
			}
		}
		if i == 0 {
			continue
		}
		phys, ok = phys.stepScroll(cur)
		if !ok {
			return Rect{}, false
		}
		if cur.flags&flagClips != 0 {
			ancRS, _ := cur.effectiveResolvedStyle()
			ancBW := resolvedBorderWidths(ancRS, cur.effectiveLayoutDir())
			clip = clip.Intersect(paddingBoxRect(cur.bounds, ancBW))
			if clip.Empty() {
				return Rect{}, false
			}
		}
		if cur.flags&flagScrollable != 0 && clip != unboundedClipRect {
			if ancSc := cur.scrollCold(); ancSc != nil {
				sh := ancSc.presentedScrollShift(s)
				clip.X += sh.X
				clip.Y += sh.Y
			}
		}
	}
	return clip, true
}

func computeScrollbarLocalVisPB25D(chain []*RenderNode, pb Rect, s float32, wantScaleLayer func(*RenderNode) bool) (Rect, bool) {
	clip, ok := computeNodeLocalClip25D(chain, s, wantScaleLayer)
	if !ok {
		return Rect{}, false
	}
	localVisPB := pb.Intersect(clip)
	if localVisPB.Empty() {
		return Rect{}, false
	}
	return localVisPB, true
}

func computeScrollbarGeometry(t *treeStore, n *RenderNode, rs *resolvedStyle, scale float32, active [2]bool) [2]scrollbarAxisGeom {
	return computeScrollbarGeometryWith(t, n, rs, scale, active, nodeHasLiveMovingScale)
}

func computeScrollbarGeometryWith(
	t *treeStore,
	n *RenderNode,
	rs *resolvedStyle,
	scale float32,
	active [2]bool,
	wantScaleLayer func(*RenderNode) bool,
) [2]scrollbarAxisGeom {
	if n == nil || n.flags&(flagDead|flagHidden|flagCollapsed) != 0 || n.flags&flagScrollable == 0 {
		return [2]scrollbarAxisGeom{}
	}
	sc := n.scrollCold()
	if sc == nil {
		return [2]scrollbarAxisGeom{}
	}
	s := normalizeScale(scale)
	dir := n.effectiveLayoutDir()
	borderW := resolvedBorderWidths(rs, dir)
	pb := paddingBoxRect(n.bounds, borderW)
	if pb.Empty() {
		return [2]scrollbarAxisGeom{}
	}
	var chainBuf [nodeChainStackCap]*RenderNode
	chain, has25D := appendSameLayerChain(chainBuf[:0], n)
	canDrawY := sc.canScrollY && sc.max.Y > sc.min.Y && effectiveScrollbarVisibility(n, rs, scrollbarVertical) != ScrollbarVisibilityHidden
	canDrawX := sc.canScrollX && sc.max.X > sc.min.X && effectiveScrollbarVisibility(n, rs, scrollbarHorizontal) != ScrollbarVisibilityHidden
	if !canDrawY && !canDrawX {
		return [2]scrollbarAxisGeom{}
	}
	if has25D {
		localVisPB, ok := computeScrollbarLocalVisPB25D(chain, pb, s, wantScaleLayer)
		if !ok {
			return [2]scrollbarAxisGeom{}
		}
		var geoms [2]scrollbarAxisGeom
		if canDrawY {
			if vTrack, ok := verticalScrollbarTrack(pb, localVisPB, dir); ok {
				geoms[scrollbarVertical] = buildLocalScrollbarAxisGeom(
					scrollbarVertical, vTrack, sc.viewport.Height, sc.min.Y, sc.max.Y, sc.offset.Y,
					active[scrollbarVertical],
				)
			}
		}
		if canDrawX {
			if hTrack, ok := horizontalScrollbarTrack(localVisPB, dir, geoms[scrollbarVertical].ok); ok {
				geoms[scrollbarHorizontal] = buildLocalScrollbarAxisGeom(
					scrollbarHorizontal, hTrack, sc.viewport.Width, sc.min.X, sc.max.X, sc.offset.X,
					active[scrollbarHorizontal],
				)
			}
		}
		return geoms
	}
	winPB := pb
	var ancPhysShiftX, ancPhysShiftY float32
	pinnedXDone := false
	for child, cur := n, n.parentPtr; cur != nil && !cur.isOverlayHost(); child, cur = cur, cur.parentPtr {
		if isPinnedRowActive(cur) {
			applyScrollbarAncestorPinnedShift(t, cur, child, s, &winPB, &ancPhysShiftX, &pinnedXDone)
			continue
		}
		if cur.flags&flagScrollable == 0 {
			continue
		}
		if ancSc := cur.scrollCold(); ancSc != nil {
			sx, sy := ancSc.snappedPhysicalShift(s)
			if !pinnedXDone {
				ancPhysShiftX += sx
				winPB.X -= sx / s
			}
			ancPhysShiftY += sy
			winPB.Y -= sy / s
		}
	}
	winVisPB := winPB.Intersect(nodeWindowClipRectAtScale(t, n, s))
	if winVisPB.Empty() {
		return [2]scrollbarAxisGeom{}
	}
	var geoms [2]scrollbarAxisGeom
	if canDrawY {
		if vTrack, ok := verticalScrollbarTrack(winPB, winVisPB, dir); ok {
			geoms[scrollbarVertical] = buildScrollbarAxisGeom(
				scrollbarVertical, vTrack, sc.viewport.Height, sc.min.Y, sc.max.Y, sc.offset.Y,
				s, ancPhysShiftX, ancPhysShiftY, active[scrollbarVertical],
			)
		}
	}
	if canDrawX {
		if hTrack, ok := horizontalScrollbarTrack(winVisPB, dir, geoms[scrollbarVertical].ok); ok {
			geoms[scrollbarHorizontal] = buildScrollbarAxisGeom(
				scrollbarHorizontal, hTrack, sc.viewport.Width, sc.min.X, sc.max.X, sc.offset.X,
				s, ancPhysShiftX, ancPhysShiftY, active[scrollbarHorizontal],
			)
		}
	}
	return geoms
}

func evalFadeInAlpha(from float32, start, end, at time.Time, ease Easing) float32 {
	if !end.After(start) {
		return 1
	}
	if !at.After(start) {
		return clamp01Finite(from)
	}
	if !at.Before(end) {
		return 1
	}
	t := float32(at.Sub(start)) / float32(end.Sub(start))
	e := clamp01Finite(ease.eval(t))
	f := clamp01Finite(from)
	return clamp01Finite(f + (1-f)*e)
}

func evalFadeOutAlpha(from float32, start, end, at time.Time, ease Easing) float32 {
	if !end.After(start) {
		return 0
	}
	if !at.After(start) {
		return clamp01Finite(from)
	}
	if !at.Before(end) {
		return 0
	}
	t := float32(at.Sub(start)) / float32(end.Sub(start))
	e := clamp01Finite(ease.eval(t))
	f := clamp01Finite(from)
	return clamp01Finite(f * (1 - e))
}

func advanceScrollbarPhase(
	st scrollbarAxisState,
	now time.Time,
	durFast, durSlow time.Duration,
	easeEnter, easeExit Easing,
) scrollbarAxisState {
	for {
		switch st.phase {
		case scrollbarPhaseFadeIn:
			if durFast <= 0 {
				st.phase = scrollbarPhaseVisible
				st.fadeStart = time.Time{}
				st.fadeEnd = time.Time{}
				st.fadeFrom = 0
				st.lastOpacity = 1
				continue
			}
			if st.hasDeadline && !now.Before(st.deadline) && (!st.fadeEnd.After(st.fadeStart) || st.deadline.Before(st.fadeEnd)) {
				alphaAtDL := evalFadeInAlpha(st.fadeFrom, st.fadeStart, st.fadeEnd, st.deadline, easeEnter)
				st.phase = scrollbarPhaseFadeOut
				st.fadeStart = st.deadline
				st.fadeEnd = st.deadline.Add(durSlow)
				st.fadeFrom = alphaAtDL
				st.deadline = time.Time{}
				st.hasDeadline = false
				st.lastOpacity = alphaAtDL
				continue
			}
			if !st.fadeEnd.After(st.fadeStart) || !now.Before(st.fadeEnd) {
				st.phase = scrollbarPhaseVisible
				st.fadeStart = time.Time{}
				st.fadeEnd = time.Time{}
				st.fadeFrom = 0
				st.lastOpacity = 1
				continue
			}
			st.lastOpacity = evalFadeInAlpha(st.fadeFrom, st.fadeStart, st.fadeEnd, now, easeEnter)
			return st
		case scrollbarPhaseVisible:
			st.lastOpacity = 1
			if st.hasDeadline && !now.Before(st.deadline) {
				st.phase = scrollbarPhaseFadeOut
				st.fadeStart = st.deadline
				st.fadeEnd = st.deadline.Add(durSlow)
				st.fadeFrom = 1
				st.deadline = time.Time{}
				st.hasDeadline = false
				st.lastOpacity = 1
				continue
			}
			return st
		case scrollbarPhaseFadeOut:
			if st.fadeFrom <= 0 || durSlow <= 0 || !st.fadeEnd.After(st.fadeStart) || !now.Before(st.fadeEnd) {
				st.phase = scrollbarPhaseHidden
				st.fadeStart = time.Time{}
				st.fadeEnd = time.Time{}
				st.fadeFrom = 0
				st.deadline = time.Time{}
				st.hasDeadline = false
				st.lastOpacity = 0
				return st
			}
			st.lastOpacity = evalFadeOutAlpha(st.fadeFrom, st.fadeStart, st.fadeEnd, now, easeExit)
			return st
		case scrollbarPhaseHidden:
			st.lastOpacity = 0
			return st
		default:
			st.phase = scrollbarPhaseHidden
			st.lastOpacity = 0
			return st
		}
	}
}

func ensureRevealed(
	st scrollbarAxisState,
	now time.Time,
	durFast time.Duration,
	easeExit Easing,
	nextDeadline time.Time,
	hasNextDeadline bool,
) scrollbarAxisState {
	if hasNextDeadline {
		st.deadline = nextDeadline
		st.hasDeadline = true
	} else {
		st.deadline = time.Time{}
		st.hasDeadline = false
	}
	switch st.phase {
	case scrollbarPhaseHidden:
		if durFast <= 0 {
			st.phase = scrollbarPhaseVisible
			st.fadeStart = time.Time{}
			st.fadeEnd = time.Time{}
			st.fadeFrom = 0
			st.lastOpacity = 1
		} else {
			st.phase = scrollbarPhaseFadeIn
			st.fadeStart = now
			st.fadeEnd = now.Add(durFast)
			st.fadeFrom = 0
			st.lastOpacity = 0
		}
	case scrollbarPhaseFadeOut:
		if durFast <= 0 {
			st.phase = scrollbarPhaseVisible
			st.fadeStart = time.Time{}
			st.fadeEnd = time.Time{}
			st.fadeFrom = 0
			st.lastOpacity = 1
		} else {
			currentAlpha := evalFadeOutAlpha(st.fadeFrom, st.fadeStart, st.fadeEnd, now, easeExit)
			st.phase = scrollbarPhaseFadeIn
			st.fadeStart = now
			st.fadeEnd = now.Add(durFast)
			st.fadeFrom = currentAlpha
			st.lastOpacity = currentAlpha
		}
	case scrollbarPhaseFadeIn, scrollbarPhaseVisible:
	default:
	}
	return st
}

func maxScrollbarDeadline(a time.Time, hasA bool, b time.Time) time.Time {
	if hasA && a.After(b) {
		return a
	}
	return b
}

func shouldApplyLateFlash(st scrollbarAxisState, flashDL time.Time, durSlow time.Duration, now time.Time) bool {
	if durSlow <= 0 || !now.Before(flashDL.Add(durSlow)) {
		return false
	}
	if st.phase == scrollbarPhaseFadeOut && !flashDL.Add(durSlow).After(st.fadeEnd) {
		return false
	}
	return true
}

func resolveUnheldRevealDeadline(prev, st scrollbarAxisState, in scrollbarSampleInput, now time.Time) (time.Time, bool) {
	var targetDL time.Time
	shouldReveal := false
	if prev.wasHeld {
		releaseBase := now
		if in.hasReleasedAt && !in.releasedAt.After(now) {
			releaseBase = in.releasedAt
		}
		targetDL = releaseBase.Add(scrollbarIdleDelay)
		shouldReveal = true
	}
	needDeadline := !prev.wasHeld && !st.hasDeadline && (st.phase == scrollbarPhaseVisible || st.phase == scrollbarPhaseFadeIn)
	if in.axisMoved || !prev.wasDrawable || needDeadline {
		actDL := now.Add(scrollbarIdleDelay)
		if !shouldReveal || actDL.After(targetDL) {
			targetDL = actDL
		}
		shouldReveal = true
	}
	if in.flashPending {
		flashDL := in.flashAcceptedAt.Add(scrollbarIdleDelay)
		if shouldReveal {
			if flashDL.After(targetDL) {
				targetDL = flashDL
			}
		} else if now.Before(flashDL) || shouldApplyLateFlash(st, flashDL, in.durSlow, now) {
			targetDL = flashDL
			shouldReveal = true
		}
	}
	return targetDL, shouldReveal
}

func sampleScrollbarAxis(
	prev scrollbarAxisState,
	curVis ScrollbarVisibility,
	in scrollbarSampleInput,
	now time.Time,
) (scrollbarAxisState, bool) {
	drawable := in.canAxis && in.hasOverflow && in.geomOK && curVis != ScrollbarVisibilityHidden
	if !drawable {
		return scrollbarAxisState{}, false
	}
	if !in.autoHide || curVis == ScrollbarVisibilityVisible {
		return scrollbarAxisState{
			phase:       scrollbarPhaseVisible,
			lastOpacity: 1,
			wasDrawable: true,
			wasHeld:     in.held,
		}, true
	}
	st := advanceScrollbarPhase(prev, now, in.durFast, in.durSlow, in.easeEnter, in.easeExit)
	if in.held {
		st = ensureRevealed(st, now, in.durFast, in.easeExit, time.Time{}, false)
		st = advanceScrollbarPhase(st, now, in.durFast, in.durSlow, in.easeEnter, in.easeExit)
		st.wasDrawable = true
		st.wasHeld = true
		return st, true
	}
	if targetDL, shouldReveal := resolveUnheldRevealDeadline(prev, st, in, now); shouldReveal {
		targetDL = maxScrollbarDeadline(st.deadline, st.hasDeadline, targetDL)
		st = ensureRevealed(st, now, in.durFast, in.easeExit, targetDL, true)
	}
	st = advanceScrollbarPhase(st, now, in.durFast, in.durSlow, in.easeEnter, in.easeExit)
	st.wasDrawable = true
	st.wasHeld = false
	return st, true
}

func (w *Window) scanScrollbarAutoHideDeadlines(now time.Time) (earliest time.Time, hasEarliest bool, anyDue bool) {
	t := w.pipeline.tree
	considerDL := func(n *RenderNode, dl time.Time) {
		if !now.Before(dl) {
			t.markDirty(n, dirtyPaint)
			anyDue = true
		} else if !hasEarliest || dl.Before(earliest) {
			earliest = dl
			hasEarliest = true
		}
	}
	for _, id := range w.scroll.autoHideTracked {
		n := t.arena.resolve(id)
		if n == nil || n.flags&flagDead != 0 {
			continue
		}
		sc := n.scrollCold()
		if sc == nil {
			continue
		}
		for ax := range scrollbarAxis(2) {
			if sc.scrollbar[ax].hasDeadline {
				considerDL(n, sc.scrollbar[ax].deadline)
			}
		}
	}
	for _, id := range w.scroll.pendingReleaseNodes {
		n := t.arena.resolve(id)
		if n == nil || n.flags&flagDead != 0 {
			continue
		}
		sc := n.scrollCold()
		if sc == nil {
			continue
		}
		for ax := range scrollbarAxis(2) {
			if sc.scrollbarRelease[ax].hasReleasedAt {
				considerDL(n, sc.scrollbarRelease[ax].at.Add(scrollbarIdleDelay))
			}
		}
	}
	return earliest, hasEarliest, anyDue
}

func (w *Window) syncScrollbarIdleTimer(earliest time.Time, hasEarliest bool) {
	if !hasEarliest || !windowScrollbarAutoHideActive(w) {
		w.timers.cancelInternalTimer(internalTimerScrollbar, scrollbarIdleTimerKey)
		return
	}
	w.timers.scheduleInternalTimer(w, internalTimerScrollbar, scrollbarIdleTimerKey, earliest, 0, onScrollbarIdleTimer)
}

func onScrollbarIdleTimer(w *Window) {
	if w == nil || w.closed {
		return
	}
	w.reconcileDueScrollbarTimers(w.currentNow())
}

func (w *Window) recoverScrollbarIdleTimer(limitNow time.Time) {
	if w == nil || w.closed {
		return
	}
	at, ok := w.timers.hasScrollbarIdleTimerAt()
	if !ok || at.After(limitNow) {
		return
	}
	w.reconcileDueScrollbarTimers(limitNow)
}

func (w *Window) reconcileDueScrollbarTimers(now time.Time) {
	if !windowScrollbarAutoHideActive(w) || w.pipeline == nil || w.pipeline.tree == nil {
		if w != nil {
			w.timers.cancelInternalTimer(internalTimerScrollbar, scrollbarIdleTimerKey)
		}
		return
	}
	earliest, hasEarliest, anyDue := w.scanScrollbarAutoHideDeadlines(now)
	w.syncScrollbarIdleTimer(earliest, hasEarliest)
	if anyDue {
		w.wakeIfNeedsNextFrame()
	}
}

func (p *framePipeline) scrollbarSampleNow() time.Time {
	if p.verifyOnly && p.scrollbar.hasVerifyScrollbarNow {
		return p.scrollbar.verifyScrollbarNow
	}
	return p.now
}

func (p *framePipeline) activeScrollbarDrag() scrollbarDragState {
	if p.verifyOnly {
		return p.tree.verifyScrollbarDrag
	}
	if p.win == nil {
		return scrollbarDragState{}
	}
	return p.win.scroll.drag
}

func (p *framePipeline) activePreInterruptTarget() NodeID {
	if p.verifyOnly {
		return p.tree.verifyPreInterruptTarget
	}
	if p.win == nil {
		return 0
	}
	return p.win.scroll.preInterruptTarget
}

func scrollNodeBlockedByContainer(containerID NodeID, cmd scrollCommand, node *RenderNode) bool {
	if !containerID.Valid() || node == nil || cmd.kind == 0 || cmd.kind == scrollCmdFlash {
		return false
	}
	if isIntoViewCmdKind(cmd.kind) {
		for cur := node.parentPtr; cur != nil && !cur.isOverlayHost(); cur = cur.parentPtr {
			if cur.flags&flagScrollable != 0 && cur.id == containerID {
				return true
			}
		}
		return false
	}
	return node.id == containerID
}

func scrollResolvedCmdBlockedByScrollbarTakeover(drag scrollbarDragState, preTarget NodeID, cmd scrollCommand, node *RenderNode) bool {
	if drag.active() && scrollNodeBlockedByContainer(drag.target.nodeID, cmd, node) {
		return true
	}
	return preTarget.Valid() && scrollNodeBlockedByContainer(preTarget, cmd, node)
}
