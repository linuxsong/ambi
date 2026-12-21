package ui

import (
	"math"
	"slices"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
)

// hitBy reports whether p is on the visible part of n (any of its hit
// rectangles for links), following n's rounded outer contour when rounded.
func (n *node) hitBy(p Point) bool {
	if n.kind == kindWebView && n.wv != nil && n.wv.spec.Mode == platform.HostLive {
		// The spec is in window coordinates, p in n's space.
		d, spec := n.wv.shift, n.wv.spec
		p.X, p.Y = p.X+d.X, p.Y+d.Y
		if !fromPlatformRect(spec.Clip).Contains(p) {
			return false
		}
		if n.style.radii == ([4]float32{}) {
			return true
		}
		// The live host may also be translated by a layout animation.
		box := n.contentBox()
		return n.hitInnerRounded(Point{box.X + (p.X - spec.Rect.X), box.Y + (p.Y - spec.Rect.Y)})
	}
	if n.hits == nil {
		if !n.bounds.Intersect(n.clip).Contains(p) {
			return false
		}
		if n.style.radii != ([4]float32{}) {
			return n.hitOuterRounded(p)
		}
		return true
	}
	for _, r := range n.hits {
		if r.Intersect(n.clip).Contains(p) {
			if n.style.radii != ([4]float32{}) {
				return n.hitOuterRounded(p)
			}
			return true
		}
	}
	return false
}

// blocked reports whether n is outside the shown modal scope. Toasts
// and window control buttons remain reachable while a modal is open.
func (f *frame) blocked(n *node) bool {
	return f.modal != nil && n != nil && !f.contains(f.modal, n) && !f.inToast(n) && f.windowControlButton(n) == nil
}

// target returns the nearest ancestor of hit (inclusive) matching ok, or nil
// if a disabled node blocks the path first. The search stops at the root
// of an anchored layer: a press on a menu's padding or separator does not
// reach the element the menu was declared in.
func target(f *frame, hit *node, ok func(*node) bool) *node {
	return targetUntil(f, hit, ok, nil)
}

// targetUntil behaves like target, and also stops returning nil when stop
// matches a non-matching node (after checking ok on that node).
func targetUntil(f *frame, hit *node, ok, stop func(*node) bool) *node {
	for n := hit; n != nil; n = f.parent(n) {
		// Anonymous buttons and checkboxes still own their hit area.
		if n.disabled && n.interactive() && (n.id != "" || n.role == RoleButton || n.role == RoleCheckbox) {
			return nil
		}
		if ok(n) {
			return n
		}
		if (stop != nil && stop(n)) || n.isBusy() || n.layer != nil || n.kind == kindWebView {
			return nil
		}
	}
	return nil
}

func isLegacyPointerButton(b platform.PointerButton) bool {
	return b == platform.PointerButtonPrimary || b == platform.PointerButtonSecondary || b == platform.PointerButtonMiddle
}

func (w *windowRuntime) pointer(e platform.PointerEvent) {
	if w.isClosingOrClosed() {
		return
	}
	if (e.Phase == platform.PointerDown || e.Phase == platform.PointerUp) && !isLegacyPointerButton(e.Button) {
		return
	}
	if !w.canAcceptSyncInput() {
		if e.Phase == platform.PointerCancel {
			w.pointerCancelBusy(e)
		} else {
			w.enqueuePendingPointer(e)
		}
		return
	}
	if e.Phase == platform.PointerCancel {
		scope := w.enterInputDispatch(false)
		defer w.abortInputDispatch(scope)
		w.pointerCancelBody(e)
		w.finishInputDispatch(scope)
		return
	}
	if w.presented == nil {
		return
	}
	scope := w.enterInputDispatch(e.Phase == platform.PointerDown || e.Phase == platform.PointerUp)
	defer w.abortInputDispatch(scope)
	w.pointerBody(e, false, w.hideGeneration)
	w.finishInputDispatch(scope)
}

func (w *windowRuntime) pointerBody(e platform.PointerEvent, fromQueue bool, expectedHideGen uint64) {
	if w.presented == nil || w.isClosingOrClosed() {
		return
	}
	if (e.Phase == platform.PointerDown || e.Phase == platform.PointerUp) && !isLegacyPointerButton(e.Button) {
		return
	}
	w.interact.recordPointerEdge(e)
	prevCtx := w.interact.pushDiscreteInputCtx(e)
	defer w.interact.popDiscreteInputCtx(prevCtx)
	if e.Phase == platform.PointerDown || e.Phase == platform.PointerUp {
		marks, flushScope, ok := w.preparePointerDiscreteInput()
		w.lockInputAfterFlush()
		if !ok {
			if e.Phase == platform.PointerUp && !w.closed {
				w.flushAbortReleaseUp(flushScope, e)
			}
			return
		}
		if fromQueue && w.hideGeneration != expectedHideGen {
			return
		}
		if w.isModalBlocked() {
			if fromQueue {
				return
			}
			if e.Phase == platform.PointerDown && e.Button == platform.PointerButtonPrimary {
				blocker, byFP := w.modalBlock()
				w.bounceModalBlock(blocker, byFP)
			}
			return
		}
		defer w.markDiscreteInput(marks)
	}
	f := w.presented
	if blocker, byFP := w.modalBlock(); blocker != nil || byFP {
		if e.Phase == platform.PointerDown && e.Button == platform.PointerButtonPrimary {
			w.bounceModalBlock(blocker, byFP)
		}
		return
	}
	p := Point{e.X, e.Y}
	w.interact.pointerMods = Modifiers(e.Mods)
	defer func() { w.interact.pointerMods = 0 }()
	var downPlan pointerDownPlan
	if e.Phase == platform.PointerDown {
		w.bumpKillSeq()
		downPlan = w.planPointerDown(f, p, e)
		if downPlan.hostConflict {
			w.dismissLayers(downPlan.hit, p, e.Button)
			return
		}
	}
	if e.Phase == platform.PointerMove && (w.hidden || w.frozenTrayPanel()) {
		return
	}
	prevP, hadPrev := w.interact.pointerPos, w.interact.pointerIn
	keyAtWasSet := false
	if e.Phase == platform.PointerMove {
		if ms := w.activePopupMenu(f); ms != nil && ms.keyAt != nil {
			keyAtWasSet = true
		}
	}
	w.interact.pointerPos, w.interact.pointerIn = p, e.Phase != platform.PointerLeave
	w.clearMovedMenuKeyAt(f, p, !w.interact.pointerIn)
	if w.app.scrollbarPolicyKnown || f.autoHideScrollbars() {
		defer w.scrollbarPointerChanged(f)
	}
	switch e.Phase {
	case platform.PointerCancel:
		// PointerCancel is handled by pointerCancelBody before pointerBody runs.
		return
	case platform.PointerMove:
		if c := &w.interact.textClick; c.id != "" && c.stop == nil && w.beyondDragThreshold(Point{c.event.X, c.event.Y}, p) {
			w.cancelTextClick()
		}
		if w.interact.primary.gesture.linkPressID != "" && w.beyondDragThreshold(w.interact.primary.gesture.linkPressAt, p) {
			w.interact.primary.gesture.linkPressID = ""
		}
		if w.moveFromTitleBar(p) {
			return
		}
		if w.interact.scroll.id != "" {
			if n := f.byID.get(w.interact.scroll.id); n != nil && !n.isHidden() && !n.isBusy() && !f.blocked(n) && (!n.multilineField() || !n.disabled) {
				w.dragScrollbar(f, n, p)
			} else {
				w.interact.scroll = scrollbarDragState{}
			}
			return
		}
		if w.dragMove(p) {
			return
		}
		if hc := w.interact.host.captureID; hc != "" {
			if n := f.byID.get(hc); n != nil && (w.interact.host.captureSt == nil || (w.hosts[hc] == w.interact.host.captureSt && !w.closedHosts[hc])) {
				if fwd := w.compositedHostForwarder(n); fwd != nil {
					w.updateCursor(f, n)
					local := e
					local.X, local.Y = hostLocalPoint(n, p)
					fwd.HostPointer(n.id, local)
					return
				}
			}
			w.interact.clearHostCapture()
		}
		hit := w.updateHover(f, p)
		if w.inputRevoked() || w.presented != f {
			return
		}
		if w.menuBarFocus != nil && w.captureID() == "" {
			w.hoverMenuBar(f, hit)
		}
		w.handleMenuPointerMove(f, hit, p, prevP, hadPrev, keyAtWasSet)
		w.pointerMoved(f, p, Modifiers(e.Mods))
		if w.inputRevoked() || w.presented != f {
			return
		}
		capID := w.captureID()
		if capID == "" {
			if fwd := w.compositedHostForwarder(hit); fwd != nil {
				w.interact.setHostHover(hit.id, w.hosts[hit.id])
				local := e
				local.X, local.Y = hostLocalPoint(hit, p)
				fwd.HostPointer(hit.id, local)
			}
		}
		if n := f.byID.get(capID); n != nil {
			if n.kind == kindTextField {
				// Beyond a multi-line field's top or bottom the frame
				// clock scrolls it (autoScroll) and the selection ends on
				// the edge line, which the scroll keeps in view.
				at, auto := w.trackAreaSelection(n, p)
				w.fieldPointer(n, at, true)
				if ed := w.fieldEdit(n); ed != nil {
					if w.interact.matchesSelectUnit(n.id) {
						ed.extendUnit(w.interact.selectUnit, ed.caret)
					}
					if !auto {
						w.requestAreaCaret(n, ed, 0)
					}
				}
			}
			if n.selectable && (w.interact.textClick.id != n.id || w.interact.textClick.stop != nil) {
				w.textPointer(n, p, true)
			}
			if n.onDrag != nil && !n.disabled && w.interact.isCapturedID(n.id) {
				w.drag(n, DragMove, p)
			}
		}
	case platform.PointerDown:
		w.executePointerDown(f, p, e, downPlan)
	case platform.PointerUp:
		w.pointerUp(f, p, e, true)
	case platform.PointerLeave:
		w.cancelMenuPointerOnLeave()
		w.leaveHostHover(e.Mods)
		w.setHoverChain(nil)
		w.scheduleTooltip("")
	}
}

func (w *windowRuntime) pointerUp(f *frame, p Point, e platform.PointerEvent, deliver bool) {
	scope := w.enterInputDispatch(false)
	defer w.abortInputDispatch(scope)
	w.pointerUpBody(f, p, e, deliver)
	w.finishInputDispatch(scope)
}

func (w *windowRuntime) pointerUpBody(f *frame, p Point, e platform.PointerEvent, deliver bool) {
	if id, st, shouldForward, matched := w.interact.matchHostUp(e.Button); matched {
		if deliver && shouldForward {
			if n := f.byID.get(id); n != nil && (st == nil || (w.hosts[id] == st && !w.closedHosts[id])) {
				if fwd := w.compositedHostForwarder(n); fwd != nil {
					local := e
					local.X, local.Y = hostLocalPoint(n, p)
					fwd.HostPointer(n.id, local)
				}
			}
			w.updateHover(f, p)
		}
		return
	}
	if e.Button == platform.PointerButtonSecondary {
		return // Right presses open menus on down and do not own left capture.
	}
	if deliver && e.Button == platform.PointerButtonPrimary && w.titleBar != nil && w.titleBar.moveArmed {
		w.titleBar.moveArmed = false
		return
	}
	if e.Button == platform.PointerButtonMiddle {
		id := w.interact.middlePress
		w.interact.middlePress = ""
		if deliver {
			if n := f.byID.get(id); n != nil && !n.disabled && !n.isBusy() && n.onMiddle != nil {
				if hit := f.hitTest(p); hit != nil && f.contains(n, hit) {
					n.onMiddle(w.nodeContext(n))
					w.afterHandler(n.owner, causeEvent, n.id)
				}
			}
		}
		return
	}
	if e.Button != platform.PointerButtonPrimary {
		return
	}
	suppressed := w.interact.primary.gesture.suppressPress
	linkID, linkAt := w.interact.primary.gesture.linkPressID, w.interact.primary.gesture.linkPressAt
	w.interact.primary.gesture.suppressPress = false
	w.interact.primary.gesture.linkPressID = ""
	if deliver && w.buttonCanceled(e.Button) {
		return
	}
	if w.interact.scroll.id != "" {
		w.interact.scroll = scrollbarDragState{}
		return
	}
	if deliver && w.dragRelease(p) {
		return
	}
	if !deliver && w.interact.dnd != nil && !w.interact.dnd.external {
		w.endDrag(false)
	}
	if !deliver {
		plan := w.retireButtonCaptureInternal(e.Button)
		w.applyTeardownPaintOnly(&plan)
		return
	}
	id, gs, needDirty := w.beginNormalUp()
	if id == "" {
		return
	}
	defer w.interact.finishNormalUp(gs.token)
	if needDirty {
		w.markDirty()
	}
	if n := w.presentedNode(id); n.pressStyle() {
		w.markPaintState(id)
	}
	n := f.byID.get(id)
	if n != nil && n.onDrag != nil && !n.disabled {
		w.dragWithStart(n, DragEnd, p, gs.dragStart)
		if !w.canContinueGesture(gs.token) {
			return
		}
	}
	if suppressed {
		return
	}
	hit := f.hitTest(p)
	w.releaseTextClick(f, id, hit, p, gs.token)
	if !w.canContinueGesture(gs.token) {
		return
	}
	if n != nil && !n.disabled && !n.isBusy() && hit != nil && f.contains(n, hit) {
		if n.activatable() {
			if f.richLinkParent(n) == nil || linkID == id && !w.beyondDragThreshold(linkAt, p) {
				w.activate(n)
				if !w.canContinueGesture(gs.token) {
					return
				}
			}
		}
		if e.Clicks == 2 && n.onDoubleClick != nil {
			n.onDoubleClick(w.nodeContext(n))
			w.afterHandler(n.owner, causeEvent, n.id)
		}
	}
}

// richLinkParent returns the text that owns a Rich link hit node.
func (f *frame) richLinkParent(n *node) *node {
	if n.role == RoleLink {
		if parent := f.parent(n); parent != nil && parent.kind == kindText {
			return parent
		}
	}
	return nil
}

func (w *windowRuntime) dragThreshold() float32 {
	if w != nil {
		if dw, ok := w.plat.(interface{ DragThreshold() float32 }); ok {
			if th := dw.DragThreshold(); th > 0 && !math.IsInf(float64(th), 0) {
				return clampPreferenceFloat(th, minDragThreshold, maxDragThreshold)
			}
		}
		if w.app != nil {
			return w.app.dragThreshold()
		}
	}
	return defaultDragThreshold
}

// beyondDragThreshold reports whether a press moved more than the drag slop.
func (w *windowRuntime) beyondDragThreshold(from, to Point) bool {
	dx, dy := to.X-from.X, to.Y-from.Y
	th := w.dragThreshold()
	return dx*dx+dy*dy > th*th
}

func (w *windowRuntime) capturePress(n *node) gestureToken {
	w.interact.areaDrag = areaSelectionDrag{}
	press := n.pressStyle()
	st := w.states[n.id]
	if st == nil && press {
		st = w.state(n.id)
	}
	if st != nil {
		w.setStatePressed(n.id, st, true)
	}
	tok := w.interact.armCapture(n.id, w.interact.pointerPos, n.onDrag != nil)
	if press {
		w.markPaintState(n.id)
	}
	if w.hoverChainHasOtherFullFrame(n.id) {
		w.markDirty()
	}
	return tok
}

func (w *windowRuntime) releasePress(endSelection bool) string {
	id := w.captureID()
	if id == "" {
		return ""
	}
	w.interact.primary.gesture = gestureState{}
	if endSelection {
		w.endSelecting(id)
	}
	if st := w.states[id]; st != nil {
		w.setStatePressed(id, st, false)
	}
	if n := w.presentedNode(id); n.pressStyle() {
		w.markPaintState(id)
	}
	if w.hoverChainHasOtherFullFrame(id) {
		w.markDirty()
	}
	return id
}

func (w *windowRuntime) updateHover(f *frame, p Point) *node {
	hit := f.hitTest(p)
	w.updateHoverHit(f, hit)
	return hit
}

func (w *windowRuntime) pointerFrameAborted(f *frame) bool {
	return w.inputRevoked() || w.hidden || w.frozenTrayPanel() || w.presented != f
}

func (w *windowRuntime) updateHoverHit(f *frame, hit *node) {
	if w.pointerFrameAborted(f) {
		return
	}
	if w.interact.host.hoverID != "" && !w.interact.hasActiveHostCapture() && (hit == nil || hit.id != w.interact.host.hoverID) {
		w.leaveHostHover(platform.Modifiers(w.interact.pointerMods))
		if w.pointerFrameAborted(f) {
			return
		}
	}
	var chain []string
	if !w.interact.hover.scratchOwned {
		w.interact.hover.scratchOwned = true
		chain = w.interact.hover.scratch[:0]
		w.interact.hover.scratch = nil
	}
	for n := hit; n != nil && !f.blocked(n); n = f.parent(n) {
		if n.id != "" {
			chain = append(chain, n.id)
		}
	}
	w.setHoverChain(chain)
	if w.pointerFrameAborted(f) {
		return
	}
	tip := ""
	for n := hit; n != nil && !f.blocked(n); n = f.parent(n) {
		if n.tooltip != "" && n.id != "" {
			tip = n.id
			break
		}
	}
	w.scheduleTooltip(tip)
	w.updateCursor(f, hit)
}

// updateCursor shows the cursor of the nearest node from hit outwards that
// sets one, including state styles such as ActiveStyle.
func (w *windowRuntime) updateCursor(f *frame, hit *node) {
	if w.plat == nil {
		return
	}
	if n, _ := f.scrollbarAt(hit, w.interact.pointerPos, true); n != nil && n.multilineField() {
		// Over its scrollbar a text field shows the arrow, not the I-beam.
		w.plat.SetCursor(platform.Cursor(CursorDefault))
		return
	}
	cur := CursorDefault
	for n := hit; n != nil && !f.blocked(n); n = f.parent(n) {
		style := n.style
		if override, ok := f.paintOverrides[n]; ok {
			style = override
		}
		if style.set[0]&sCursor != 0 {
			cur = style.cursor
			break
		}
		if n.kind == kindWebView && w.compositedHostForwarder(n) != nil {
			if st := w.hosts[n.id]; st != nil && st.hasCursor {
				cur = Cursor(st.cursor)
				break
			}
		}
	}
	w.plat.SetCursor(platform.Cursor(cur))
}

// tooltipDelay is how long the pointer must rest before a tooltip shows.
const tooltipDelay = 600 * time.Millisecond

func (w *windowRuntime) scheduleTooltip(id string) {
	if w.tipSuspended || w.closed {
		id = ""
	}
	if id == w.tipCandidate {
		return
	}
	w.tipCandidate = id
	w.hideTooltip()
	if id == "" {
		return
	}
	gen := w.tipGen
	w.tipCancel = w.app.after(tooltipDelay, func() {
		if w.tipGen == gen && w.tipCandidate == id && !w.closed {
			w.tipCancel = nil
			w.setTooltip(id)
			w.markDirty()
		}
	})
}

func (w *windowRuntime) hideTooltip() {
	w.tipGen++
	if w.tipCancel != nil {
		w.tipCancel()
		w.tipCancel = nil
	}
	if w.tooltip != "" {
		w.setTooltip("")
		w.markDirty()
	}
}

func (w *windowRuntime) setHoverChain(chain []string) {
	owned := w.interact.hover.scratchOwned
	if slices.Equal(chain, w.interact.hover.chain) {
		if owned {
			clear(chain)
			w.interact.hover.scratch = chain[:0]
			w.interact.hover.scratchOwned = false
		}
		return
	}
	next := chain
	if owned {
		if len(chain) > 0 {
			next = slices.Clone(chain)
		} else {
			next = nil
		}
		clear(chain)
		w.interact.hover.scratch = chain[:0]
		w.interact.hover.scratchOwned = false
	}
	old := w.interact.hover.chain
	left, entered := hoverChanges(old, next)
	for _, id := range left {
		if st := w.states[id]; st != nil {
			w.setStateHovered(id, st, false)
		}
		w.scheduleHoverInvalidation(id)
	}
	for _, id := range entered {
		n := w.presentedNode(id)
		st := w.states[id]
		if st == nil && n.hoverStyle() {
			st = w.newHoverState(id)
		}
		if st != nil {
			w.setStateHovered(id, st, true)
		}
		w.scheduleHoverInvalidation(id)
	}
	w.interact.hover.chain = next
	if len(left) != 0 {
		w.pointerLeft(old, next)
	}
}

func (w *windowRuntime) scheduleHoverInvalidation(id string) {
	n := w.presentedNode(id)
	switch {
	case n.hoverFullFrame():
		w.markDirty()
	case n.hoverStyle():
		w.markPaintState(id)
	}
}

func (w *windowRuntime) drag(n *node, phase DragPhase, p Point) {
	w.dragWithStart(n, phase, p, w.interact.primary.gesture.dragStart)
}

func (w *windowRuntime) dragWithStart(n *node, phase DragPhase, p, start Point) {
	f := w.presented
	l, s := f.local(n, p), n.localSize(f.scale)
	n.onDrag(w.nodeContext(n), DragEvent{Phase: phase, X: p.X, Y: p.Y, DX: p.X - start.X, DY: p.Y - start.Y,
		LocalX: l.X, LocalY: l.Y, Width: s.Width, Height: s.Height})
	w.afterHandler(n.owner, causeEvent, n.id)
}

// dragScrollbar scrolls n so the thumb follows the pointer at p, in window
// coordinates (f: the presented frame).
func (w *windowRuntime) dragScrollbar(f *frame, n *node, p Point) {
	sc := w.interact.scroll
	if sc.id == "" || w.inputRevoked() {
		return
	}
	if n == nil || n.id != sc.id || n.isHidden() || n.isBusy() || f.blocked(n) || (n.multilineField() && n.disabled) {
		w.interact.scroll = scrollbarDragState{}
		return
	}
	g := f.window(n)
	p, vis := g.unmap(p), g.visible()
	st := w.state(n.id)
	w.interruptScroll(n, st)
	if w.inputRevoked() || w.interact.scroll.id != sc.id || w.interact.scroll.token != sc.token {
		return
	}
	if sc.horizontal {
		track, ok := n.hScrollbar(vis)
		th := n.hThumb(vis)
		if !ok || n.scrollSpanX() <= 0 {
			w.interact.scroll = scrollbarDragState{}
			return
		}
		if span := track.Width - th.Width; span > 0 {
			st.setScrollX(clampf(n.scrollMin.X+(p.X-sc.grab-track.X)/span*n.scrollSpanX(), n.scrollMin.X, n.scrollMax.X))
			w.markDirty()
		}
		return
	}
	track, ok := n.scrollbar(vis)
	th := n.thumb(vis)
	if !ok || n.scrollSpanY() <= 0 {
		w.interact.scroll = scrollbarDragState{}
		return
	}
	if span := track.Height - th.Height; span > 0 {
		st.setScrollY(clampf(n.scrollMin.Y+(p.Y-sc.grab-track.Y)/span*n.scrollSpanY(), n.scrollMin.Y, n.scrollMax.Y))
		w.markDirty()
	}
}

type pointerDownKind uint8

const (
	downNone pointerDownKind = iota
	downWindowControl
	downRightBlocked
	downRightContextMenu
	downRightSelectableMenu
	downRightHostForward
	downRightTitleBar
	downMiddleTarget
	downMiddleHostForward
	downLeftScrollbar
	downLeftElement
	downLeftHostForward
	downLeftPassive
)

type pointerDownPlan struct {
	kind               pointerDownKind
	hit                *node
	region             windowRegion
	regionNode         *node
	target             *node
	focusTarget        *node
	webDialog          *node
	linkText           *node
	hostSt             *hostState
	popupLayer         *node
	scrollAxis         scrollbarAxis
	titleBarDrag       bool
	focusCheckBarTitle bool
	hostConflict       bool
}

func (w *windowRuntime) pointerDownAborted(f *frame, btn platform.PointerButton) bool {
	return w.inputRevoked() || w.buttonCanceled(btn) || w.presented != f
}

// planPointerDown performs read-only hit classification, route arbitration,
// and host capture conflict detection before pointerBody mutates pointer or
// hover state.
func (w *windowRuntime) planPointerDown(f *frame, p Point, e platform.PointerEvent) pointerDownPlan {
	hit, region, regionNode := f.windowHit(p)
	plan := pointerDownPlan{
		hit:        hit,
		region:     region,
		regionNode: regionNode,
	}
	if region == windowControl {
		plan.kind = downWindowControl
		return plan
	}
	if e.Button == platform.PointerButtonSecondary {
		return w.planRightPointerDown(f, plan)
	}
	if region == windowDrag {
		plan.titleBarDrag = true
	}
	if hit == nil {
		return plan
	}
	switch e.Button {
	case platform.PointerButtonMiddle:
		return w.planMiddlePointerDown(f, plan)
	case platform.PointerButtonPrimary:
		return w.planLeftPointerDown(f, p, e.Clicks, plan)
	default:
		return plan
	}
}

func (w *windowRuntime) planRightPointerDown(f *frame, plan pointerDownPlan) pointerDownPlan {
	hit := plan.hit
	var fallback *node
	for n := hit; n != nil && !f.blocked(n); n = f.parent(n) {
		if n.menuOpener == menuOpenerBlockedTab {
			plan.kind = downRightBlocked
			return plan
		}
		if n.hasContextMenu() {
			plan.kind = downRightContextMenu
			plan.target = n
			return plan
		}
		if fallback == nil && n.hasBuiltinSelectableMenu() {
			fallback = n
		}
		if n.kind == kindWebView && w.compositedHostForwarder(n) != nil {
			break
		}
		if plan.region == windowDrag && (n == plan.regionNode || n.layer != nil || n.kind == kindWebView) {
			break
		}
	}
	if fallback != nil {
		plan.kind = downRightSelectableMenu
		plan.target = fallback
		return plan
	}
	if w.compositedHostForwarder(hit) != nil {
		st := w.hosts[hit.id]
		plan.kind = downRightHostForward
		plan.hostSt = st
		plan.hostConflict = w.hostCaptureHeldByOther(hit.id, st)
		return plan
	}
	if plan.region == windowDrag {
		plan.kind = downRightTitleBar
	}
	return plan
}

func (w *windowRuntime) planMiddlePointerDown(f *frame, plan pointerDownPlan) pointerDownPlan {
	hit := plan.hit
	if t := target(f, hit, func(n *node) bool { return n.onMiddle != nil && n.id != "" }); t != nil {
		plan.kind = downMiddleTarget
		plan.target = t
		return plan
	}
	if w.compositedHostForwarder(hit) != nil {
		st := w.hosts[hit.id]
		plan.kind = downMiddleHostForward
		plan.hostSt = st
		plan.hostConflict = w.hostCaptureHeldByOther(hit.id, st)
	}
	return plan
}

func (w *windowRuntime) planLeftPointerDown(f *frame, p Point, clicks int, plan pointerDownPlan) pointerDownPlan {
	hit := plan.hit
	if n, axis := f.scrollbarAt(hit, p, true); n != nil {
		plan.kind = downLeftScrollbar
		plan.target = n
		plan.scrollAxis = axis
		return plan
	}
	plan.linkText = f.richLinkParent(hit)
	fn := target(f, hit, func(n *node) bool { return n.focusable && n.id != "" })
	if fn == hit && plan.linkText != nil && plan.linkText.selectable && clicks >= 2 {
		fn = plan.linkText
	}
	if fn != nil {
		plan.focusTarget = fn
		plan.focusCheckBarTitle = true
	} else if c := labelTarget(f, hit); c != nil {
		plan.focusTarget = c
	} else if card := webDialogOf(f, hit); card != nil {
		plan.webDialog = card
	} else {
		plan.popupLayer = f.enclosingLayer(hit)
	}
	t := target(f, hit, pointerPressTarget)
	if t == hit && plan.linkText != nil && plan.linkText.selectable && clicks >= 2 {
		t = plan.linkText
	}
	if t != nil {
		plan.kind = downLeftElement
		plan.target = t
		return plan
	}
	if w.compositedHostForwarder(hit) != nil {
		st := w.hosts[hit.id]
		plan.kind = downLeftHostForward
		plan.hostSt = st
		if !plan.titleBarDrag {
			plan.hostConflict = w.hostCaptureHeldByOther(hit.id, st)
		}
		return plan
	}
	plan.kind = downLeftPassive
	return plan
}

// executePointerDown commits hover, layer dismissal, focus, capture, and
// dispatch from a precomputed non-conflicting pointerDownPlan.
func (w *windowRuntime) executePointerDown(f *frame, p Point, e platform.PointerEvent, plan pointerDownPlan) {
	w.cancelTextClick()
	primary := e.Button == platform.PointerButtonPrimary
	if primary {
		w.interact.primary.gesture.suppressPress = false
		w.interact.primary.gesture.linkPressID = ""
	}
	hit := plan.hit
	w.updateHoverHit(f, hit)
	if w.pointerDownAborted(f, e.Button) {
		return
	}
	w.hideTooltip()
	suppress := w.dismissLayers(hit, p, e.Button)
	// OnDismiss can open a modal, swap frames, or cancel the press on this stack.
	if w.pointerDownAborted(f, e.Button) {
		return
	}
	if primary {
		w.interact.primary.gesture.suppressPress = suppress
	}
	w.resetTitleBarPressState(plan.region, primary)
	if plan.kind == downWindowControl {
		w.executeWindowControlPointerDown(f, e.Button, plan.regionNode, primary)
		return
	}
	if w.executeRightPointerDown(f, p, e, plan) {
		return
	}
	if plan.titleBarDrag && !w.interact.primary.gesture.suppressPress {
		w.titleBarPress(e, p)
		return
	}
	if e.Button == platform.PointerButtonMiddle {
		w.interact.middlePress = ""
	}
	switch plan.kind {
	case downNone:
		return
	case downMiddleTarget:
		w.interact.middlePress = plan.target.id
	case downMiddleHostForward:
		if !w.interact.primary.gesture.suppressPress {
			w.forwardHostPointerDown(f, hit, e, p, plan.hostSt)
		}
	case downLeftScrollbar:
		w.startScrollbarDrag(f, p, plan.target, plan.scrollAxis)
	case downLeftElement, downLeftHostForward, downLeftPassive:
		w.executeLeftPointerTarget(f, p, e, plan)
	default:
		return
	}
}

func (w *windowRuntime) resetTitleBarPressState(region windowRegion, primary bool) {
	if w.titleBar == nil {
		return
	}
	if primary {
		w.titleBar.moveArmed = false
	}
	if region != windowDrag || w.interact.primary.gesture.suppressPress || !primary {
		w.titleBar.firstPress = time.Time{}
	}
}

func (w *windowRuntime) executeWindowControlPointerDown(f *frame, btn platform.PointerButton, regionNode *node, primary bool) {
	if !primary {
		return
	}
	w.cancelDrag()
	if w.pointerDownAborted(f, btn) {
		return
	}
	w.capturePress(regionNode)
}

func (w *windowRuntime) executeRightPointerDown(f *frame, p Point, e platform.PointerEvent, plan pointerDownPlan) bool {
	switch plan.kind {
	case downRightBlocked:
		return true
	case downRightContextMenu:
		plan.target.onContextMenu(w.nodeContext(plan.target), p.X, p.Y)
		w.afterHandler(plan.target.owner, causeEvent, plan.target.id)
		return true
	case downRightSelectableMenu:
		w.openSelectableTextMenu(plan.target, p, false)
		return true
	case downRightHostForward:
		w.executeRightHostForward(f, p, e, plan)
		return true
	case downRightTitleBar:
		w.titleBarPress(e, p)
		return true
	default:
		return false
	}
}

func (w *windowRuntime) executeRightHostForward(f *frame, p Point, e platform.PointerEvent, plan pointerDownPlan) {
	hit := plan.hit
	if w.compositedHostForwarder(hit) == nil {
		return
	}
	if hit.focusable && hit.id != "" {
		w.leavePreedit(hit.id)
		if w.pointerDownAborted(f, e.Button) {
			return
		}
		w.setFocus(hit.id, false)
		if w.pointerDownAborted(f, e.Button) {
			return
		}
	}
	w.forwardHostPointerDown(f, hit, e, p, plan.hostSt)
}

func (w *windowRuntime) startScrollbarDrag(f *frame, p Point, n *node, axis scrollbarAxis) {
	g := f.window(n)
	q, vis := g.unmap(p), g.visible() // in n's space
	var grab float32
	if axis == scrollbarVertical {
		th := n.thumb(vis)
		grab = th.Height / 2
		if th.Contains(q) {
			grab = q.Y - th.Y
		}
	} else {
		th := n.hThumb(vis)
		grab = th.Width / 2
		if th.Contains(q) {
			grab = q.X - th.X
		}
	}
	w.interact.nextToken++
	w.interact.scroll = scrollbarDragState{
		token:      w.interact.nextToken,
		id:         n.id,
		grab:       grab,
		horizontal: axis == scrollbarHorizontal,
	}
	w.dragScrollbar(f, n, p)
}

func (w *windowRuntime) commitLeftPointerFocus(f *frame, btn platform.PointerButton, plan pointerDownPlan) bool {
	wasFocused := w.focus
	var focusID string
	var moveFocus bool
	switch {
	case plan.focusTarget != nil:
		w.leavePreedit(plan.focusTarget.id)
		// The title's activation moves focus after saving where it was.
		if !plan.focusCheckBarTitle || plan.focusTarget.menuOpener != menuOpenerBarTitle {
			focusID, moveFocus = plan.focusTarget.id, true
		}
	case plan.webDialog != nil:
		// A press on a WebView's built-in dialog or the page under it
		// moves focus into the dialog.
		if fo := f.byID.get(w.focus); fo == nil || !f.contains(plan.webDialog, fo) {
			if wt := webDialogFocus(f, plan.webDialog); wt != nil {
				w.leavePreedit(wt.id)
				focusID, moveFocus = wt.id, true
			}
		}
	default:
		if fo := f.byID.get(w.focus); fo != nil && !f.contains(fo, plan.hit) && !f.inToast(plan.hit) &&
			!f.layerHasOwnedPopupList(plan.popupLayer, fo, true) {
			// Toasts and overlays hosting an owned popup-mode list preserve focus on their owner.
			w.leavePreedit("")
			moveFocus = true
		}
	}
	if w.pointerDownAborted(f, btn) {
		if w.focus != wasFocused {
			w.refAsk.userMovedFocus()
		}
		return false
	}
	if moveFocus {
		w.setFocus(focusID, false)
	}
	if w.focus != wasFocused {
		w.refAsk.userMovedFocus()
	}
	return !w.pointerDownAborted(f, btn)
}

func (w *windowRuntime) executeLeftPointerTarget(f *frame, p Point, e platform.PointerEvent, plan pointerDownPlan) {
	if !w.commitLeftPointerFocus(f, e.Button, plan) {
		return
	}
	hit, t := plan.hit, plan.target
	if t != nil && t == hit && plan.linkText != nil && e.Clicks == 1 && !w.interact.primary.gesture.suppressPress {
		w.interact.primary.gesture.linkPressID, w.interact.primary.gesture.linkPressAt = t.id, p
	}
	w.armDrag(hit, t, p)
	if w.pointerDownAborted(f, e.Button) {
		return
	}
	if plan.kind == downLeftHostForward {
		if !w.interact.primary.gesture.suppressPress {
			w.forwardHostPointerDown(f, hit, e, p, plan.hostSt)
		}
		return
	}
	if t == nil || t.isBusy() {
		return
	}
	tok := w.capturePress(t)
	if d := w.interact.dnd; d != nil && !d.active && !d.external {
		d.pressID, d.pressToken = t.id, tok
	}
	if t.onDrag != nil {
		w.drag(t, DragStart, p)
		if !w.canContinueGesture(tok) || w.presented != f {
			return
		}
	}
	if t.selectable {
		w.beginSelectablePointerSelection(t, hit, p, e, tok)
	}
	if t.kind == kindTextField {
		w.beginTextFieldPointerSelection(t, p, e, tok)
	}
}

func (w *windowRuntime) beginSelectablePointerSelection(t, hit *node, p Point, e platform.PointerEvent, tok gestureToken) {
	w.setSelectionOwner(t.id)
	w.interact.selectUnit = selectUnit{}
	w.textPointer(t, p, e.Mods&platform.ModShift != 0)
	if e.Clicks >= 2 {
		w.interact.selectUnit = w.textSelection(t).selectClicks(e.Clicks, true, false)
		w.interact.selectUnit.token = tok
		w.interact.selectUnit.id = t.id
	}
	if t.hasTextClick() && t == hit && !w.interact.primary.gesture.suppressPress && e.Clicks == 1 && e.Mods == 0 {
		w.beginTextClick(t, p, tok)
	}
}

func (w *windowRuntime) beginTextFieldPointerSelection(t *node, p Point, e platform.PointerEvent, tok gestureToken) {
	w.setSelectionOwner("")
	w.fieldPointer(t, p, e.Mods&platform.ModShift != 0)
	w.interact.selectUnit = selectUnit{}
	ed := w.fieldEdit(t)
	if ed == nil {
		return
	}
	if e.Clicks >= 2 && t.tf != nil {
		w.interact.selectUnit = ed.selectClicks(e.Clicks, t.tf.multiline, t.tf.secure)
		w.interact.selectUnit.token = tok
		w.interact.selectUnit.id = t.id
	}
	w.requestAreaCaret(t, ed, 0)
}

func (w *windowRuntime) forwardHostPointerDown(f *frame, hit *node, e platform.PointerEvent, p Point, origSt *hostState) {
	if hit == nil || hit.id == "" || w.pointerDownAborted(f, e.Button) {
		return
	}
	fwd := w.compositedHostForwarder(hit)
	if fwd == nil {
		return
	}
	st := w.hosts[hit.id]
	if st == nil || st != origSt {
		return
	}
	if !w.canAcquireHostCapture(hit.id, st) {
		return
	}
	w.interact.setHostHover(hit.id, st)
	w.interact.setHostCapture(hit.id, st, e.Button)
	local := e
	local.X, local.Y = hostLocalPoint(hit, p)
	fwd.HostPointer(hit.id, local)
}
