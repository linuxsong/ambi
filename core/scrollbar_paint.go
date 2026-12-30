package core

import (
	"math"
	"time"

	"github.com/linuxsong/ambi/internal/scene"
)

func (p *framePipeline) restoreScrollbarScrollState(prevLen int, prevCurXF scrollbarAffine2D) {
	p.scrollbar.scrollShiftStack = p.scrollbar.scrollShiftStack[:prevLen]
	p.scrollbar.curXF = prevCurXF
}

func (p *framePipeline) scrollbarLocalToWinAABB(localRect Rect) (Rect, bool) {
	if p.scrollbar.effectDepth == 0 {
		return shiftLocalRectByAncestors(localRect, p.scrollbar.scrollShiftStack), true
	}
	return p.scrollbar.curXF.mapRectAABB(localRect)
}

func (p *framePipeline) rewindScrollbarSnapshotTx(m paintCanvasTxMark) {
	snap := p.render.workScrollbarSnap()
	if m.sbAxisLen < len(snap.axes) {
		snap.axes = snap.axes[:m.sbAxisLen]
	}
	if m.sbOccLen < len(snap.occluders) {
		snap.occluders = snap.occluders[:m.sbOccLen]
	}
	if m.sbClipLen < len(snap.clips) {
		snap.clips = snap.clips[:m.sbClipLen]
	}
	snap.paintSeq = m.sbPaintSeq
	snap.unionHit = m.sbUnionHit
	if m.sbClipStackLen < len(p.scrollbar.clipStack) {
		p.scrollbar.clipStack = p.scrollbar.clipStack[:m.sbClipStackLen]
	}
	if m.sbScrollShiftStackLen < len(p.scrollbar.scrollShiftStack) {
		p.scrollbar.scrollShiftStack = p.scrollbar.scrollShiftStack[:m.sbScrollShiftStackLen]
	}
	if m.sbCurXF == (scrollbarAffine2D{}) {
		p.scrollbar.curXF = identityScrollbarAffine2D()
	} else {
		p.scrollbar.curXF = m.sbCurXF
	}
	p.scrollbar.effectDepth = m.sbEffectDepth
	p.scrollbar.recordSnap = m.sbRecordSnap
}

func (p *framePipeline) pushPresentedClipForNode(n *RenderNode, borderW, radii [4]float32) {
	if !p.scrollbar.recordSnap {
		return
	}
	inner := paddingBoxRect(n.bounds, borderW)
	if p.scrollbar.effectDepth > 0 {
		invXF, ok := p.scrollbar.curXF.invert()
		if !ok {
			// Preserve push/pop clipStack pairing while failing closed on singular transforms.
			p.scrollbar.clipStack = append(p.scrollbar.clipStack, presentedScrollbarClip{})
			return
		}
		var clip presentedScrollbarClip
		if inner.Empty() || !hasPositiveRadius(radii) {
			clip = presentedScrollbarClip{winBounds: inner, invXF: invXF, hasXF: true}
		} else if borderW == ([4]float32{}) {
			clip = presentedScrollbarClip{winBounds: inner, radii: radii, invXF: invXF, hasXF: true}
		} else {
			clip = presentedScrollbarClip{winBounds: n.bounds, borderW: borderW, radii: radii, invXF: invXF, hasXF: true}
		}
		p.scrollbar.clipStack = append(p.scrollbar.clipStack, clip)
		return
	}
	var clip presentedScrollbarClip
	if inner.Empty() || !hasPositiveRadius(radii) {
		clip = presentedScrollbarClip{
			winBounds: shiftLocalRectByAncestors(inner, p.scrollbar.scrollShiftStack),
		}
	} else if borderW == ([4]float32{}) {
		clip = presentedScrollbarClip{
			winBounds: shiftLocalRectByAncestors(inner, p.scrollbar.scrollShiftStack),
			radii:     radii,
		}
	} else {
		clip = presentedScrollbarClip{
			winBounds: shiftLocalRectByAncestors(n.bounds, p.scrollbar.scrollShiftStack),
			borderW:   borderW,
			radii:     radii,
		}
	}
	p.scrollbar.clipStack = append(p.scrollbar.clipStack, clip)
}

func (p *framePipeline) pushPresentedRectClip(localRect Rect) {
	if !p.scrollbar.recordSnap {
		return
	}
	if p.scrollbar.effectDepth > 0 {
		invXF, ok := p.scrollbar.curXF.invert()
		if !ok {
			p.scrollbar.clipStack = append(p.scrollbar.clipStack, presentedScrollbarClip{})
			return
		}
		p.scrollbar.clipStack = append(p.scrollbar.clipStack, presentedScrollbarClip{
			winBounds: localRect,
			invXF:     invXF,
			hasXF:     true,
		})
		return
	}
	p.scrollbar.clipStack = append(p.scrollbar.clipStack, presentedScrollbarClip{
		winBounds: shiftLocalRectByAncestors(localRect, p.scrollbar.scrollShiftStack),
	})
}

func (p *framePipeline) popPresentedClip() {
	if !p.scrollbar.recordSnap || len(p.scrollbar.clipStack) == 0 {
		return
	}
	p.scrollbar.clipStack = p.scrollbar.clipStack[:len(p.scrollbar.clipStack)-1]
}

func (p *framePipeline) appendCurrentClipsToSnap(snap *presentedScrollbarSnapshot) (uint32, uint16) {
	n := len(p.scrollbar.clipStack)
	if n == 0 {
		return 0, 0
	}
	start := len(snap.clips)
	snap.clips = append(snap.clips, p.scrollbar.clipStack...)
	return uint32(start), uint16(n)
}

func (p *framePipeline) recordPresentedOccluder(localBounds Rect, radii [4]float32) {
	if !p.scrollbar.recordSnap || localBounds.Empty() {
		return
	}
	snap := p.render.workScrollbarSnap()
	if snap.unionHit.Empty() {
		return
	}
	if p.scrollbar.effectDepth > 0 {
		winAABB, ok := p.scrollbar.curXF.mapRectAABB(localBounds)
		if !ok || winAABB.Intersect(snap.unionHit).Empty() {
			return
		}
		invXF, ok := p.scrollbar.curXF.invert()
		if !ok {
			return
		}
		snap.paintSeq++
		clipStart, clipCount := p.appendCurrentClipsToSnap(snap)
		snap.occluders = append(snap.occluders, presentedScrollbarOccluder{
			paintOrder: snap.paintSeq,
			winBounds:  localBounds,
			radii:      radii,
			clipStart:  clipStart,
			clipCount:  clipCount,
			invXF:      invXF,
			hasXF:      true,
		})
		return
	}
	winBounds := shiftLocalRectByAncestors(localBounds, p.scrollbar.scrollShiftStack)
	if winBounds.Intersect(snap.unionHit).Empty() {
		return
	}
	snap.paintSeq++
	clipStart, clipCount := p.appendCurrentClipsToSnap(snap)
	snap.occluders = append(snap.occluders, presentedScrollbarOccluder{
		paintOrder: snap.paintSeq,
		winBounds:  winBounds,
		radii:      radii,
		clipStart:  clipStart,
		clipCount:  clipCount,
	})
}

func (p *framePipeline) recordVisualNodeOccluder(n *RenderNode, radii [4]float32) {
	if !p.scrollbar.recordSnap || n == nil || n.bounds.Empty() {
		return
	}
	p.recordPresentedOccluder(n.bounds, radii)
}

func (p *framePipeline) recordTextLinkOccluders(n *RenderNode) {
	if !p.scrollbar.recordSnap || n == nil || n.cold == nil || n.cold.textLink == nil {
		return
	}
	for _, hit := range n.cold.textLink.hits {
		p.recordPresentedOccluder(hit, [4]float32{})
	}
}

func (p *framePipeline) recordZeroOpacityOccludersIfNeeded(n *RenderNode, scale float32) {
	if !p.scrollbar.recordSnap || n == nil {
		return
	}
	snap := p.render.workScrollbarSnap()
	if snap.unionHit.Empty() {
		return
	}
	winHit, ok := p.scrollbarLocalToWinAABB(n.hitExtent)
	if !ok || winHit.Intersect(snap.unionHit).Empty() {
		return
	}
	p.recordZeroOpacityOccluders(n, scale)
}

func (p *framePipeline) recordZeroOpacityOccluders(n *RenderNode, scale float32) {
	if n == nil || n.flags&(flagDead|flagHidden) != 0 || n.isOverlayHost() {
		return
	}
	snap := p.render.workScrollbarSnap()
	winHit, ok := p.scrollbarLocalToWinAABB(n.hitExtent)
	if !ok || winHit.Intersect(snap.unionHit).Empty() {
		return
	}
	if n.isTransparentHost() {
		for _, ch := range n.children {
			p.recordZeroOpacityOccluders(ch, scale)
		}
		return
	}
	if n.kind == kindTextLink {
		p.recordTextLinkOccluders(n)
		return
	}
	prevPhys := p.paintPhys
	prevCurXF := p.scrollbar.curXF
	prevEffectDepth := p.scrollbar.effectDepth
	es, er, effActive := nodeVisualEffect(n)
	nextPhys, _, okStep := prevPhys.stepNode(n, p.paintWantScaleLayer(n))
	if !okStep || (effActive && n.hitExtent.Empty()) {
		return
	}
	p.paintPhys = nextPhys
	defer func() { p.paintPhys = prevPhys }()
	if effActive {
		p.scrollbar.curXF = prevCurXF.concatEffect(effectOriginPoint(n), es, er)
		p.scrollbar.effectDepth = prevEffectDepth + 1
	}
	rs, _ := n.effectiveResolvedStyle()
	dir := n.effectiveLayoutDir()
	radii := resolvedRadii(rs, dir)
	borderW := resolvedBorderWidths(rs, dir)
	p.recordVisualNodeOccluder(n, radii)
	if len(n.children) > 0 {
		p.recordZeroOpacityChildrenOccluders(n, borderW, radii, scale)
	}
	if effActive {
		p.scrollbar.curXF = prevCurXF
		p.scrollbar.effectDepth = prevEffectDepth
	}
}

func (p *framePipeline) recordZeroOpacityChildrenOccluders(n *RenderNode, borderW, radii [4]float32, scale float32) {
	prevPhys := p.paintPhys
	childPhys, okScroll := prevPhys.stepScroll(n)
	if !okScroll {
		return
	}
	p.paintPhys = childPhys
	defer func() { p.paintPhys = prevPhys }()
	pushedClip := n.flags&flagClips != 0
	if pushedClip {
		p.pushPresentedClipForNode(n, borderW, radii)
	}
	if isPinnedRowActive(n) {
		p.recordZeroOpacityPinnedRowOccluders(n, scale)
	} else {
		prevShiftLen := len(p.scrollbar.scrollShiftStack)
		prevCurXF := p.scrollbar.curXF
		pushedShift := false
		if n.flags&flagScrollable != 0 {
			if scCold := n.scrollCold(); scCold != nil {
				sh := scCold.presentedScrollShift(scale)
				p.scrollbar.scrollShiftStack = append(p.scrollbar.scrollShiftStack, sh)
				p.scrollbar.curXF = prevCurXF.translate(-sh.X, -sh.Y)
				pushedShift = true
			}
		}
		for _, ch := range n.children {
			p.recordZeroOpacityOccluders(ch, scale)
		}
		if pushedShift {
			p.scrollbar.scrollShiftStack = p.scrollbar.scrollShiftStack[:prevShiftLen]
			p.scrollbar.curXF = prevCurXF
		}
	}
	if pushedClip {
		p.popPresentedClip()
	}
}

func (p *framePipeline) recordPresentedScrollbarAxis(nodeID NodeID, axis scrollbarAxis, geom scrollbarAxisGeom, invXF scrollbarAffine2D, winAABB Rect) {
	snap := p.render.workScrollbarSnap()
	if geom.localLogical {
		snap.paintSeq++
		clipStart, clipCount := p.appendCurrentClipsToSnap(snap)
		snap.axes = append(snap.axes, presentedScrollbarAxis{
			nodeID:       nodeID,
			axis:         axis,
			paintOrder:   snap.paintSeq,
			winHitRect:   geom.winHitRect,
			winThumbRect: geom.winThumbRect,
			clipStart:    clipStart,
			clipCount:    clipCount,
			invXF:        invXF,
			hasXF:        true,
		})
		snap.unionHit = unionRect(snap.unionHit, winAABB)
		return
	}
	snap.paintSeq++
	clipStart, clipCount := p.appendCurrentClipsToSnap(snap)
	snap.axes = append(snap.axes, presentedScrollbarAxis{
		nodeID:       nodeID,
		axis:         axis,
		paintOrder:   snap.paintSeq,
		winHitRect:   geom.winHitRect,
		winThumbRect: geom.winThumbRect,
		clipStart:    clipStart,
		clipCount:    clipCount,
	})
	snap.unionHit = unionRect(snap.unionHit, geom.winHitRect)
}

func paintDefaultScrollbarThumb(sc *scene.Scene, geom scrollbarAxisGeom, col ResolvedColor, isPrivate bool) {
	if geom.localLogical {
		thumbBounds := toSceneRect(geom.winThumbRect)
		r := min(geom.winThumbRect.Width, geom.winThumbRect.Height) * 0.5
		thumbRadii := [4]float32{r, r, r, r}
		sc.AddQuad(scene.Quad{
			Bounds: thumbBounds,
			Radii:  thumbRadii,
			Fill:   toSceneColor(col),
		})
		if isPrivate {
			sc.AddPrivateRoundedMask(thumbBounds, thumbRadii)
		}
		return
	}
	prevXF := sc.Transform()
	sc.SetTransform(scene.Transform{X: prevXF.X, Y: prevXF.Y, Scale: 1})
	thumbBounds := toSceneRect(geom.localPhysRect)
	thumbRadii := [4]float32{geom.physRadius, geom.physRadius, geom.physRadius, geom.physRadius}
	sc.AddQuad(scene.Quad{
		Bounds: thumbBounds,
		Radii:  thumbRadii,
		Fill:   toSceneColor(col),
	})
	if isPrivate {
		sc.AddPrivateRoundedMask(thumbBounds, thumbRadii)
	}
	sc.SetTransform(prevXF)
}

func (p *framePipeline) scrollbarNodePaintContext() (autoHide bool, hover scrollbarHoverState, drag scrollbarDragState) {
	if p.verifyOnly {
		return p.tree.verifyScrollbarAutoHide, p.tree.verifyScrollbarHover, p.tree.verifyScrollbarDrag
	}
	autoHide = treeScrollbarAutoHide(p.tree)
	if p.win != nil {
		hover = p.win.scroll.hover
		drag = p.win.scroll.drag
	}
	return autoHide, hover, drag
}

func (p *framePipeline) paintNodeScrollbars(
	sc *scene.Scene,
	n *RenderNode,
	rs *resolvedStyle,
	nodeTheme *Theme,
	scale float32,
	isPrivate bool,
) {
	scCold := n.scrollCold()
	if scCold == nil {
		return
	}
	if nodeTheme == nil {
		nodeTheme = normalizeTheme(nil)
	}
	s := normalizeScale(scale)
	autoHide, hover, drag := p.scrollbarNodePaintContext()
	eligible := nodeEligibleForPointer(p.tree, n)
	var active [2]bool
	if eligible {
		for axis := range scrollbarAxis(2) {
			hoverMatches := hover.target.nodeID == n.id && hover.target.axis == axis
			dragMatches := drag.active() && drag.target.nodeID == n.id && drag.target.axis == axis
			active[axis] = hoverMatches || dragMatches
		}
	}
	geoms := computeScrollbarGeometryWith(p.tree, n, rs, s, active, p.paintWantScaleLayer)
	now := p.scrollbarSampleNow()
	movedX := scCold.hasLastPaintedOffset &&
		math.Round(float64(scCold.offset.X)*float64(s)) != math.Round(float64(scCold.lastPaintedOffset.X)*float64(s))
	movedY := scCold.hasLastPaintedOffset &&
		math.Round(float64(scCold.offset.Y)*float64(s)) != math.Round(float64(scCold.lastPaintedOffset.Y)*float64(s))
	baseCol := nodeTheme.BorderStrong.Resolve(nodeTheme)

	var nextAxes [2]scrollbarAxisState
	var axisMask uint8
	nodeAnimating := false
	nodeTracked := false
	var cachedInvXF scrollbarAffine2D
	var okInv, hasInv bool
	for axis := range scrollbarAxis(2) {
		canAxis := scCold.canScrollY
		hasOverflow := scCold.max.Y > scCold.min.Y
		axisMoved := movedY
		if axis == scrollbarHorizontal {
			canAxis = scCold.canScrollX
			hasOverflow = scCold.max.X > scCold.min.X
			axisMoved = movedX
		}
		geomOK := geoms[axis].ok
		var winAABB Rect
		if geomOK && geoms[axis].localLogical {
			if !hasInv {
				cachedInvXF, okInv = p.scrollbar.curXF.invert()
				hasInv = true
			}
			var okAABB bool
			winAABB, okAABB = p.scrollbar.curXF.mapRectAABB(geoms[axis].winHitRect)
			geomOK = okInv && okAABB
		}
		rel := scCold.scrollbarRelease[axis]
		in := scrollbarSampleInput{
			canAxis:         canAxis,
			hasOverflow:     hasOverflow,
			geomOK:          geomOK,
			autoHide:        autoHide,
			axisMoved:       axisMoved,
			flashPending:    scCold.flashPending,
			flashAcceptedAt: scCold.flashAcceptedAt,
			held:            active[axis],
			releasedAt:      rel.at,
			hasReleasedAt:   rel.hasReleasedAt,
			durFast:         nodeTheme.DurationFast,
			durSlow:         nodeTheme.DurationSlow,
			easeEnter:       nodeTheme.EasingEnter,
			easeExit:        nodeTheme.EasingExit,
		}
		curVis := effectiveScrollbarVisibility(n, rs, axis)
		st, drawable := sampleScrollbarAxis(scCold.scrollbar[axis], curVis, in, now)
		nextAxes[axis] = st
		if !drawable {
			continue
		}
		axisMask |= 1 << uint8(axis)
		if st.lastOpacity > 0 {
			col := baseCol
			col.A = clamp01Finite(col.A * scrollbarBaseAlpha * st.lastOpacity)
			if col.A > 0 {
				paintDefaultScrollbarThumb(sc, geoms[axis], col, isPrivate)
			}
			if p.scrollbar.recordSnap && n.flags&flagDisabled == 0 && geoms[axis].trackSpan > 0 {
				p.recordPresentedScrollbarAxis(n.id, axis, geoms[axis], cachedInvXF, winAABB)
			}
		}
		if st.phase == scrollbarPhaseFadeIn || st.phase == scrollbarPhaseFadeOut {
			nodeAnimating = true
		}
		if autoHide && st.hasDeadline {
			nodeTracked = true
		}
	}
	if axisMask != 0 {
		p.scrollbar.commitLog = append(p.scrollbar.commitLog, scrollbarAxisCommit{
			nodeID:   n.id,
			axisMask: axisMask,
			axes:     nextAxes,
			offset:   scCold.offset,
		})
	}
	if nodeAnimating {
		p.scrollbar.animLog = append(p.scrollbar.animLog, n.id)
	}
	if nodeTracked {
		p.scrollbar.trackedLog = append(p.scrollbar.trackedLog, n.id)
	}
}

func (p *framePipeline) commitScrollbarPaintTx() {
	p.applyScrollbarCommitLog()
	p.clearRemovedScrollbarAxes()
	p.consumePendingScrollbarFlashesAndReleases()
	p.syncScrollbarPostCommitState()
}

func (p *framePipeline) applyScrollbarCommitLog() {
	sb := &p.scrollbar
	if sb.nextDrawableAxes == nil {
		sb.nextDrawableAxes = make(map[NodeID]uint8, len(sb.commitLog))
	} else {
		clear(sb.nextDrawableAxes)
	}
	if p.tree != nil {
		for i := range sb.commitLog {
			entry := sb.commitLog[i]
			if entry.axisMask == 0 {
				continue
			}
			n := p.tree.arena.resolve(entry.nodeID)
			if n == nil || n.flags&flagDead != 0 {
				continue
			}
			if sc := n.scrollCold(); sc != nil {
				sc.scrollbar = entry.axes
				sc.lastPaintedOffset = entry.offset
				sc.hasLastPaintedOffset = true
				sb.nextDrawableAxes[entry.nodeID] = entry.axisMask
			}
		}
	}
	clear(sb.commitLog)
	sb.commitLog = sb.commitLog[:0]
}

func (p *framePipeline) clearRemovedScrollbarAxes() {
	sb := &p.scrollbar
	if p.tree != nil {
		for id, prevMask := range sb.drawableAxes {
			nextMask := sb.nextDrawableAxes[id]
			clearedMask := prevMask &^ nextMask
			if clearedMask == 0 {
				continue
			}
			n := p.tree.arena.resolve(id)
			if n == nil || n.flags&flagDead != 0 {
				continue
			}
			sc := n.scrollCold()
			if sc == nil {
				continue
			}
			if clearedMask&(1<<uint8(scrollbarHorizontal)) != 0 {
				sc.scrollbar[scrollbarHorizontal] = scrollbarAxisState{}
			}
			if clearedMask&(1<<uint8(scrollbarVertical)) != 0 {
				sc.scrollbar[scrollbarVertical] = scrollbarAxisState{}
			}
			if nextMask == 0 {
				sc.lastPaintedOffset = Point{}
				sc.hasLastPaintedOffset = false
			}
		}
	}
	clear(sb.drawableAxes)
	sb.drawableAxes, sb.nextDrawableAxes = sb.nextDrawableAxes, sb.drawableAxes
}

func (p *framePipeline) clearPendingReleaseIDs(ids []NodeID) {
	if p.tree == nil {
		return
	}
	for _, id := range ids {
		n := p.tree.arena.resolve(id)
		if n == nil || n.flags&flagDead != 0 {
			continue
		}
		if sc := n.scrollCold(); sc != nil {
			sc.scrollbarRelease = [2]scrollbarReleasePending{}
		}
	}
}

func (p *framePipeline) consumePendingScrollbarFlashesAndReleases() {
	sb := &p.scrollbar
	if p.tree != nil {
		for _, id := range sb.pendingFlashScrollIDs {
			n := p.tree.arena.resolve(id)
			if n == nil || n.flags&flagDead != 0 {
				continue
			}
			if sc := n.scrollCold(); sc != nil {
				sc.flashPending = false
				sc.flashAcceptedAt = time.Time{}
			}
		}
	}
	sb.pendingFlashScrollIDs = sb.pendingFlashScrollIDs[:0]
	if p.verifyOnly {
		if len(sb.verifyPendingReleaseIDs) > 0 {
			p.clearPendingReleaseIDs(sb.verifyPendingReleaseIDs)
			sb.verifyPendingReleaseIDs = sb.verifyPendingReleaseIDs[:0]
		}
		return
	}
	if p.win != nil && len(p.win.scroll.pendingReleaseNodes) > 0 {
		p.clearPendingReleaseIDs(p.win.scroll.pendingReleaseNodes)
		p.win.scroll.pendingReleaseNodes = p.win.scroll.pendingReleaseNodes[:0]
	}
}

func (p *framePipeline) earliestTrackedScrollbarDeadline(ids []NodeID) (time.Time, bool) {
	if p.tree == nil {
		return time.Time{}, false
	}
	var earliest time.Time
	hasEarliest := false
	for _, id := range ids {
		n := p.tree.arena.resolve(id)
		if n == nil || n.flags&flagDead != 0 {
			continue
		}
		sc := n.scrollCold()
		if sc == nil {
			continue
		}
		for ax := range scrollbarAxis(2) {
			if sc.scrollbar[ax].hasDeadline && (!hasEarliest || sc.scrollbar[ax].deadline.Before(earliest)) {
				earliest = sc.scrollbar[ax].deadline
				hasEarliest = true
			}
		}
	}
	return earliest, hasEarliest
}

func (p *framePipeline) syncVerifyScrollbarPostCommitState() {
	sb := &p.scrollbar
	if sb.verifyAnimIDs == nil {
		sb.verifyAnimIDs = make(map[NodeID]struct{}, len(sb.animLog))
	} else {
		clear(sb.verifyAnimIDs)
	}
	for _, id := range sb.animLog {
		if id != 0 {
			sb.verifyAnimIDs[id] = struct{}{}
		}
	}
	if sb.verifyAutoHideTracked == nil {
		sb.verifyAutoHideTracked = make(map[NodeID]struct{}, len(sb.trackedLog))
	} else {
		clear(sb.verifyAutoHideTracked)
	}
	for _, id := range sb.trackedLog {
		if id != 0 {
			sb.verifyAutoHideTracked[id] = struct{}{}
		}
	}
	if p.tree != nil && p.tree.verifyScrollbarAutoHide {
		sb.verifyEarliestDL, sb.verifyHasEarliestDL = p.earliestTrackedScrollbarDeadline(sb.trackedLog)
	} else {
		sb.verifyEarliestDL = time.Time{}
		sb.verifyHasEarliestDL = false
	}
	sb.animLog = sb.animLog[:0]
	sb.trackedLog = sb.trackedLog[:0]
}

func (p *framePipeline) syncScrollbarPostCommitState() {
	sb := &p.scrollbar
	if p.verifyOnly {
		p.syncVerifyScrollbarPostCommitState()
		return
	}
	if p.tree != nil && p.tree.isLiveAnimTree() {
		p.tree.anim.replaceScrollbarMoving(sb.animLog)
	}
	if p.win != nil {
		p.win.scroll.autoHideTracked = append(p.win.scroll.autoHideTracked[:0], sb.trackedLog...)
		if windowScrollbarAutoHideActive(p.win) {
			earliest, hasEarliest := p.earliestTrackedScrollbarDeadline(sb.trackedLog)
			p.win.syncScrollbarIdleTimer(earliest, hasEarliest)
		} else {
			p.win.timers.cancelInternalTimer(internalTimerScrollbar, scrollbarIdleTimerKey)
		}
	}
	sb.animLog = sb.animLog[:0]
	sb.trackedLog = sb.trackedLog[:0]
}

func (p *framePipeline) clearEmptyScrollbarState() {
	sb := &p.scrollbar
	if p.tree != nil {
		for id := range sb.drawableAxes {
			n := p.tree.arena.resolve(id)
			if n == nil || n.flags&flagDead != 0 {
				continue
			}
			if sc := n.scrollCold(); sc != nil {
				sc.scrollbar = [2]scrollbarAxisState{}
				sc.lastPaintedOffset = Point{}
				sc.hasLastPaintedOffset = false
			}
		}
	}
	clear(sb.drawableAxes)
	clear(sb.nextDrawableAxes)
	clear(sb.commitLog)
	sb.commitLog = sb.commitLog[:0]
	sb.animLog = sb.animLog[:0]
	sb.trackedLog = sb.trackedLog[:0]
	sb.curXF = identityScrollbarAffine2D()
	sb.effectDepth = 0
	sb.scrollShiftStack = sb.scrollShiftStack[:0]
	sb.clipStack = sb.clipStack[:0]
	sb.recordSnap = false
	p.consumePendingScrollbarFlashesAndReleases()
	if p.verifyOnly {
		clear(sb.verifyAnimIDs)
		clear(sb.verifyAutoHideTracked)
		sb.verifyEarliestDL = time.Time{}
		sb.verifyHasEarliestDL = false
		return
	}
	if p.tree != nil && p.tree.isLiveAnimTree() {
		p.tree.anim.replaceScrollbarMoving(nil)
	}
	if p.win != nil {
		p.win.scroll.autoHideTracked = p.win.scroll.autoHideTracked[:0]
		p.win.timers.cancelInternalTimer(internalTimerScrollbar, scrollbarIdleTimerKey)
	}
}
