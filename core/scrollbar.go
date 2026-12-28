package core

import (
	"math"
	"time"
)

const (
	scrollbarTrackWidth     float32 = 10
	scrollbarRestThumbWidth float32 = 5
	scrollbarMinThumbLen    float32 = 24
	scrollbarBaseAlpha      float32 = 0.8
	scrollbarIdleDelay              = 800 * time.Millisecond
	scrollbarIdleTimerKey   uint64  = 1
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
}

type scrollbarAxisGeom struct {
	ok            bool
	localPhysRect Rect
	physRadius    float32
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
}

type scrollbarSampleInput struct {
	canAxis         bool
	hasOverflow     bool
	geomOK          bool
	autoHide        bool
	axisMoved       bool
	flashPending    bool
	flashAcceptedAt time.Time
	durFast         time.Duration
	durSlow         time.Duration
	easeEnter       Easing
	easeExit        Easing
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
	hTrack := Rect{
		X:      hvis.X,
		Y:      hvis.Y + hvis.Height - scrollbarTrackWidth,
		Width:  hvis.Width,
		Height: scrollbarTrackWidth,
	}
	if !scrollbarTrackVisible(hTrack, hvis) {
		return Rect{}, false
	}
	return hTrack, true
}

func buildScrollbarAxisGeom(
	axis scrollbarAxis,
	winTrack Rect,
	view, minOff, maxOff, offset float32,
	s, ancPhysShiftX, ancPhysShiftY float32,
) scrollbarAxisGeom {
	trackLen := winTrack.Height
	trackOrigin := winTrack.Y
	if axis == scrollbarHorizontal {
		trackLen = winTrack.Width
		trackOrigin = winTrack.X
	}
	contentSpan := view + (maxOff - minOff)
	thumbLen := trackLen
	if contentSpan > 0 {
		minLen := min(scrollbarMinThumbLen, trackLen)
		thumbLen = clampScrollAxis(trackLen*view/contentSpan, minLen, trackLen)
	}
	trackSpan := max(float32(0), trackLen-thumbLen)
	ratio := clamp01Finite((offset - minOff) / (maxOff - minOff))
	thumbW := scrollbarRestThumbWidth
	inset := (scrollbarTrackWidth - thumbW) * 0.5
	var rawWinThumb Rect
	if axis == scrollbarHorizontal {
		rawWinThumb = Rect{
			X:      trackOrigin + ratio*trackSpan,
			Y:      winTrack.Y + inset,
			Width:  thumbLen,
			Height: thumbW,
		}
	} else {
		rawWinThumb = Rect{
			X:      winTrack.X + inset,
			Y:      trackOrigin + ratio*trackSpan,
			Width:  thumbW,
			Height: thumbLen,
		}
	}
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
	}
}

func computeScrollbarGeometry(n *RenderNode, rs *resolvedStyle, scale float32) [2]scrollbarAxisGeom {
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
	winPB := pb
	var ancPhysShiftX, ancPhysShiftY float32
	for cur := n.parentPtr; cur != nil && !cur.isOverlayHost(); cur = cur.parentPtr {
		if cur.flags&flagScrollable == 0 {
			continue
		}
		if ancSc := cur.scrollCold(); ancSc != nil {
			sx, sy := ancSc.snappedPhysicalShift(s)
			ancPhysShiftX += sx
			ancPhysShiftY += sy
			winPB.X -= sx / s
			winPB.Y -= sy / s
		}
	}
	winVisPB := winPB.Intersect(nodeWindowClipRectAtScale(n, s))
	if winVisPB.Empty() {
		return [2]scrollbarAxisGeom{}
	}
	var geoms [2]scrollbarAxisGeom
	if sc.canScrollY && sc.max.Y > sc.min.Y && effectiveScrollbarVisibility(n, rs, scrollbarVertical) != ScrollbarVisibilityHidden {
		if vTrack, ok := verticalScrollbarTrack(winPB, winVisPB, dir); ok {
			geoms[scrollbarVertical] = buildScrollbarAxisGeom(
				scrollbarVertical, vTrack, sc.viewport.Height, sc.min.Y, sc.max.Y, sc.offset.Y,
				s, ancPhysShiftX, ancPhysShiftY,
			)
		}
	}
	if sc.canScrollX && sc.max.X > sc.min.X && effectiveScrollbarVisibility(n, rs, scrollbarHorizontal) != ScrollbarVisibilityHidden {
		if hTrack, ok := horizontalScrollbarTrack(winVisPB, dir, geoms[scrollbarVertical].ok); ok {
			geoms[scrollbarHorizontal] = buildScrollbarAxisGeom(
				scrollbarHorizontal, hTrack, sc.viewport.Width, sc.min.X, sc.max.X, sc.offset.X,
				s, ancPhysShiftX, ancPhysShiftY,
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
) scrollbarAxisState {
	st.deadline = nextDeadline
	st.hasDeadline = true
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
		}, true
	}
	st := advanceScrollbarPhase(prev, now, in.durFast, in.durSlow, in.easeEnter, in.easeExit)
	immediateActivity := in.axisMoved || !prev.wasDrawable || (!st.hasDeadline && (st.phase == scrollbarPhaseVisible || st.phase == scrollbarPhaseFadeIn))
	var targetDL time.Time
	shouldReveal := false
	if immediateActivity {
		targetDL = now.Add(scrollbarIdleDelay)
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
	if shouldReveal {
		targetDL = maxScrollbarDeadline(st.deadline, st.hasDeadline, targetDL)
		st = ensureRevealed(st, now, in.durFast, in.easeExit, targetDL)
	}
	st = advanceScrollbarPhase(st, now, in.durFast, in.durSlow, in.easeEnter, in.easeExit)
	st.wasDrawable = true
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
