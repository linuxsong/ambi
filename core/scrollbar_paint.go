package core

import (
	"math"
	"time"

	"github.com/linuxsong/ambi/internal/scene"
)

func paintDefaultScrollbarThumb(sc *scene.Scene, geom scrollbarAxisGeom, col ResolvedColor, isPrivate bool) {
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
	geoms := computeScrollbarGeometry(n, rs, s)
	autoHide := treeScrollbarAutoHide(p.tree)
	now := p.now
	movedX := scCold.hasLastPaintedOffset &&
		math.Round(float64(scCold.offset.X)*float64(s)) != math.Round(float64(scCold.lastPaintedOffset.X)*float64(s))
	movedY := scCold.hasLastPaintedOffset &&
		math.Round(float64(scCold.offset.Y)*float64(s)) != math.Round(float64(scCold.lastPaintedOffset.Y)*float64(s))
	baseCol := nodeTheme.BorderStrong.Resolve(nodeTheme)

	var nextAxes [2]scrollbarAxisState
	var axisMask uint8
	nodeAnimating := false
	nodeTracked := false
	for axis := range scrollbarAxis(2) {
		canAxis := scCold.canScrollY
		hasOverflow := scCold.max.Y > scCold.min.Y
		axisMoved := movedY
		if axis == scrollbarHorizontal {
			canAxis = scCold.canScrollX
			hasOverflow = scCold.max.X > scCold.min.X
			axisMoved = movedX
		}
		in := scrollbarSampleInput{
			canAxis:         canAxis,
			hasOverflow:     hasOverflow,
			geomOK:          geoms[axis].ok,
			autoHide:        autoHide,
			axisMoved:       axisMoved,
			flashPending:    scCold.flashPending,
			flashAcceptedAt: scCold.flashAcceptedAt,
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
		if st.lastOpacity > 0 && geoms[axis].ok {
			col := baseCol
			col.A = clamp01Finite(col.A * scrollbarBaseAlpha * st.lastOpacity)
			if col.A > 0 {
				paintDefaultScrollbarThumb(sc, geoms[axis], col, isPrivate)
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
	p.consumePendingScrollbarFlashes()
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

func (p *framePipeline) consumePendingScrollbarFlashes() {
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

func (p *framePipeline) syncScrollbarPostCommitState() {
	sb := &p.scrollbar
	if p.verifyOnly {
		sb.animLog = sb.animLog[:0]
		sb.trackedLog = sb.trackedLog[:0]
		return
	}
	if p.tree != nil && p.tree.canTrackAnim() {
		p.tree.anim.replaceScrollbarMoving(sb.animLog)
	}
	if p.win != nil {
		p.win.scroll.needAutoHideRebuild = false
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
	p.consumePendingScrollbarFlashes()
	if p.verifyOnly {
		return
	}
	if p.tree != nil && p.tree.canTrackAnim() {
		p.tree.anim.replaceScrollbarMoving(nil)
	}
	if p.win != nil {
		p.win.scroll.needAutoHideRebuild = false
		p.win.scroll.autoHideTracked = p.win.scroll.autoHideTracked[:0]
		p.win.timers.cancelInternalTimer(internalTimerScrollbar, scrollbarIdleTimerKey)
	}
}
