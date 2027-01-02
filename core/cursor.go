package core

import (
	"slices"

	"github.com/linuxsong/ambi/internal/platform"
)

type cursorPosState uint8

const (
	cursorPosUnknown cursorPosState = iota
	cursorPosInside
	cursorPosOutside
)

type cursorVisualState struct {
	state cursorPosState
	pos   Point
	id    PointerID
	typ   PointerType
}

func (v *cursorVisualState) matchesOrEmpty(id PointerID, typ PointerType) bool {
	return v.state == cursorPosUnknown || (v.id == id && v.typ == typ)
}

type cursorFlushPhase uint8

const (
	cursorFlushIdle cursorFlushPhase = iota
	cursorFlushSyncing
	cursorFlushDeferred
)

type windowCursorState struct {
	committed    Cursor
	hasCommitted bool
	dirty        bool
	phase        cursorFlushPhase
	epoch        uint64
}

func (c *windowCursorState) resetOnClose() {
	c.epoch++
	c.committed = CursorDefault
	c.hasCommitted = false
	c.dirty = false
	c.phase = cursorFlushIdle
}

const (
	maxCursorFlushPasses = 8
	cursorPathStackCap   = 64
	cursorWinStackCap    = 8
)

func toPlatformCursor(c Cursor) platform.Cursor {
	if c <= CursorGrabbing {
		return platform.Cursor(c)
	}
	return platform.CursorDefault
}

func pointInViewport(w *Window, pt Point) bool {
	if w == nil || w.pipeline == nil {
		return false
	}
	return isFinite(pt.X) && isFinite(pt.Y) &&
		pt.X >= 0 && pt.Y >= 0 &&
		pt.X < w.pipeline.viewWidth && pt.Y < w.pipeline.viewHeight
}

func (w *Window) markCursorDirty() {
	if w == nil || w.closed {
		return
	}
	w.cursor.dirty = true
}

func (w *Window) markCursorDirtyAfterFrameCommit() {
	if w == nil || w.closed {
		return
	}
	if w.input.cursorVisual.state == cursorPosInside ||
		w.cursor.hasCommitted ||
		w.input.hasNonTouchActiveCursorOwner() {
		w.markCursorDirty()
	}
}

func (r *inputRouter) matchesCursorVisual(s *pointerSession) bool {
	return r.cursorVisual.state != cursorPosUnknown &&
		s.id == r.cursorVisual.id &&
		s.typ == r.cursorVisual.typ
}

func (r *inputRouter) findNonTouchDragOwner(matchVisual bool) (NodeID, bool) {
	for i := range r.pointers {
		s := &r.pointers[i]
		if s.typ == PointerTouch || s.drag.state != dragActive || !s.drag.targetID.Valid() {
			continue
		}
		if matchVisual && !r.matchesCursorVisual(s) {
			continue
		}
		return s.drag.targetID, true
	}
	return 0, false
}

func (r *inputRouter) findNonTouchCaptureOwner(matchVisual bool) (targetID NodeID, isReadOnly bool, found bool) {
	for i := range r.pointers {
		s := &r.pointers[i]
		if s.typ == PointerTouch || !s.capture.isActive() {
			continue
		}
		if matchVisual && !r.matchesCursorVisual(s) {
			continue
		}
		return s.capture.targetID, s.capture.isReadOnlySelection(), true
	}
	return 0, false, false
}

func (r *inputRouter) activeCursorOwnerWithKind() (targetID NodeID, isReadOnly bool, ok bool) {
	// L1: active non-touch drag, preferring cursorVisual identity match.
	if id, found := r.findNonTouchDragOwner(true); found {
		return id, false, true
	}
	if id, found := r.findNonTouchDragOwner(false); found {
		return id, false, true
	}
	// L2: active non-touch capture, preferring cursorVisual identity match.
	if id, ro, found := r.findNonTouchCaptureOwner(true); found {
		return id, ro, true
	}
	if id, ro, found := r.findNonTouchCaptureOwner(false); found {
		return id, ro, true
	}
	return 0, false, false
}

func (r *inputRouter) activeCursorOwner() (targetID NodeID, ok bool) {
	id, _, found := r.activeCursorOwnerWithKind()
	return id, found
}

func (r *inputRouter) hasNonTouchActiveCursorOwner() bool {
	_, ok := r.activeCursorOwner()
	return ok
}

func (r *inputRouter) updateCursorVisualMoveOrDown(ev PointerEvent) {
	if ev.Type == PointerTouch {
		return
	}
	if pointInViewport(r.win, ev.Position) {
		r.cursorVisual = cursorVisualState{
			state: cursorPosInside,
			pos:   ev.Position,
			id:    ev.PointerID,
			typ:   ev.Type,
		}
		r.win.markCursorDirty()
		return
	}
	if r.cursorVisual.matchesOrEmpty(ev.PointerID, ev.Type) {
		r.cursorVisual = cursorVisualState{
			state: cursorPosOutside,
			id:    ev.PointerID,
			typ:   ev.Type,
		}
		r.win.markCursorDirty()
	}
}

func (r *inputRouter) updateCursorVisualUp(ev PointerEvent) {
	if ev.Type == PointerTouch {
		return
	}
	sameOutside := r.cursorVisual.state == cursorPosOutside &&
		r.cursorVisual.id == ev.PointerID &&
		r.cursorVisual.typ == ev.Type
	if sameOutside {
		r.win.markCursorDirty()
		return
	}
	if !pointInViewport(r.win, ev.Position) {
		if r.cursorVisual.matchesOrEmpty(ev.PointerID, ev.Type) {
			r.cursorVisual = cursorVisualState{
				state: cursorPosOutside,
				id:    ev.PointerID,
				typ:   ev.Type,
			}
		}
		r.win.markCursorDirty()
		return
	}
	r.cursorVisual = cursorVisualState{
		state: cursorPosInside,
		pos:   ev.Position,
		id:    ev.PointerID,
		typ:   ev.Type,
	}
	r.win.markCursorDirty()
}

func (r *inputRouter) updateCursorVisualLeave(ev PointerEvent) {
	if ev.Type == PointerTouch {
		return
	}
	if r.cursorVisual.matchesOrEmpty(ev.PointerID, ev.Type) {
		r.cursorVisual = cursorVisualState{
			state: cursorPosOutside,
			id:    ev.PointerID,
			typ:   ev.Type,
		}
		r.win.markCursorDirty()
	}
}

func (r *inputRouter) updateCursorVisualFullCancel(ev PointerEvent) {
	if ev.Type == PointerTouch {
		return
	}
	if r.cursorVisual.matchesOrEmpty(ev.PointerID, ev.Type) {
		r.cursorVisual = cursorVisualState{}
		r.win.markCursorDirty()
	}
}

func (r *inputRouter) resetCursorVisual() {
	r.cursorVisual = cursorVisualState{}
	r.win.markCursorDirty()
}

// hasUncommittedStructureOrThemeForCursor reports whether structural, layout,
// summary, or inherited-context dirty work is pending before cursor resolution.
// Strictly a subset of framePipeline.hasUnsettledFrameWork() so retaining
// w.cursor.dirty on !ready can never deadlock or stall Settle().
func (p *framePipeline) hasUncommittedStructureOrThemeForCursor() bool {
	if p == nil || p.tree == nil {
		return false
	}
	if p.tree.rootSub == nil ||
		p.tree.rootSub.state != computedClean ||
		p.tree.ids.dirty ||
		p.viewportChanged() ||
		(p.win != nil && p.win.hasPendingLogicalScrollWork()) {
		return true
	}
	root := p.tree.rootNode()
	if root == nil {
		return false
	}
	const cursorMainDirtyMask = dirtyReconcile | subDirtyReconcile |
		dirtyLayout | subDirtyLayout |
		dirtySummary | subDirtySummary |
		dirtyPostLayout | subDirtyPostLayout
	if root.dirty&cursorMainDirtyMask != 0 || root.inhDirtyMask()&^inhInteraction != 0 {
		return true
	}
	// Only inspect active non-dead overlays when subDirtyOverlay is bubbled to root
	// (preserves strict subset of hasUnsettledFrameWork while ignoring ovDirtyStyle/Paint/SubPaint
	// so hovering inside an overlay flushes cursors immediately without false-defer).
	if root.dirty&subDirtyOverlay != 0 {
		return p.hasActiveOverlayCursorDirty()
	}
	return false
}

func (p *framePipeline) hasActiveOverlayCursorDirty() bool {
	const cursorOvDirtyMask = ovDirtySpec | ovDirtyContent | ovDirtySubReconcile | ovDirtyLayout | ovDirtySummary | ovDirtyPostLayout
	for _, id := range p.tree.overlays {
		ovNode := p.tree.arena.resolve(id)
		if ovNode == nil || ovNode.flags&flagDead != 0 {
			continue
		}
		ov := ovNode.overlayCold()
		if ov == nil || ov.state != overlayActive {
			continue
		}
		if ov.ovDirty&cursorOvDirtyMask != 0 || ovNode.inhDirtyMask() != 0 {
			return true
		}
	}
	return false
}

func canReuseDynCursorStyle(n *RenderNode, desired nodeFlags) bool {
	return n.dirty&dirtyStyle == 0 &&
		n.hasResolvedDynStyle() &&
		n.cold.dynStyle.lastStateFlags == desired
}

func computeCursorDesiredFlags(n *RenderNode, effDisabled, ctxHidden bool, ctxInteractFlags nodeFlags, assumeHover bool) nodeFlags {
	if !n.hasInteractiveStates() {
		return 0
	}
	desired := n.flags & interactionStateMask
	if n.flags&flagInheritInteraction != 0 {
		desired |= ctxInteractFlags
	}
	if assumeHover {
		desired |= flagHasHover
	}
	if ctxHidden {
		desired &^= transientPointerStateFlags
	}
	if effDisabled {
		desired &^= disabledStrippedStateFlags
		desired |= flagDisabled
	}
	return desired
}

func applyCursorAndDisplay(src *resolvedStyle, cursor *Cursor, hasCursor, hasDisp, hidden *bool) {
	if src == nil {
		return
	}
	if src.set[0]&sCursor != 0 {
		*cursor = src.cursor
		*hasCursor = true
	}
	if src.set[0]&sDisplay != 0 {
		*hidden = src.hidden
		*hasDisp = true
	}
}

func applyActiveCursorStates(st *stateStyleTable, activeFlags nodeFlags, cursor *Cursor, hasCursor, hasDisp, hidden *bool) {
	if activeFlags&flagHasHover != 0 {
		applyCursorAndDisplay(st.hover, cursor, hasCursor, hasDisp, hidden)
	}
	if activeFlags&flagHasFocusWithin != 0 {
		applyCursorAndDisplay(st.focusWithin, cursor, hasCursor, hasDisp, hidden)
	}
	if activeFlags&flagHasFocus != 0 {
		applyCursorAndDisplay(st.focus, cursor, hasCursor, hasDisp, hidden)
	}
	if activeFlags&flagHasActive != 0 {
		applyCursorAndDisplay(st.active, cursor, hasCursor, hasDisp, hidden)
	}
	if activeFlags&flagDisabled != 0 {
		applyCursorAndDisplay(st.disabled, cursor, hasCursor, hasDisp, hidden)
	}
	if activeFlags&flagHasDragging != 0 {
		applyCursorAndDisplay(st.dragging, cursor, hasCursor, hasDisp, hidden)
	}
	if activeFlags&flagHasDragOver != 0 {
		applyCursorAndDisplay(st.dragOver, cursor, hasCursor, hasDisp, hidden)
	}
}

func applySpecCursorState(sp *styleSpec, kind stateSlotKind, cursor *Cursor, hasCursor, hasDisp, hidden *bool) {
	if sp == nil || sp.states == nil {
		return
	}
	applyCursorAndDisplay(*stateSlotPtr(sp.states, kind), cursor, hasCursor, hasDisp, hidden)
}

func applyChainCursorStateSlot(c *styleChain, activeFlags, flag nodeFlags, kind stateSlotKind, cursor *Cursor, hasCursor, hasDisp, hidden *bool) {
	if activeFlags&flag == 0 || c.s0 == nil {
		return
	}
	applySpecCursorState(c.s0, kind, cursor, hasCursor, hasDisp, hidden)
	if c.s1 == nil {
		return
	}
	applySpecCursorState(c.s1, kind, cursor, hasCursor, hasDisp, hidden)
	if c.more == nil {
		return
	}
	for _, sp := range *c.more {
		applySpecCursorState(sp, kind, cursor, hasCursor, hasDisp, hidden)
	}
}

func foldChainCursorCore(c *styleChain, cursor *Cursor, hasCursor, hasDisp, hidden *bool) {
	if c.s0 == nil {
		return
	}
	applyCursorAndDisplay(&c.s0.core, cursor, hasCursor, hasDisp, hidden)
	if c.s1 == nil {
		return
	}
	applyCursorAndDisplay(&c.s1.core, cursor, hasCursor, hasDisp, hidden)
	if c.more == nil {
		return
	}
	for _, sp := range *c.more {
		if sp != nil {
			applyCursorAndDisplay(&sp.core, cursor, hasCursor, hasDisp, hidden)
		}
	}
}

func foldCursorAndDisplay(n *RenderNode, activeFlags nodeFlags) (cursor Cursor, hasCursor, hasDisp, hidden bool) {
	if n.declaredStyle.spec != nil {
		applyCursorAndDisplay(&n.declaredStyle.spec.core, &cursor, &hasCursor, &hasDisp, &hidden)
		if activeFlags != 0 && n.declaredStyle.spec.states != nil {
			applyActiveCursorStates(n.declaredStyle.spec.states, activeFlags, &cursor, &hasCursor, &hasDisp, &hidden)
		}
		return cursor, hasCursor, hasDisp, hidden
	}
	if n.cold == nil {
		return CursorDefault, false, false, false
	}
	c := &n.cold.styleChain
	foldChainCursorCore(c, &cursor, &hasCursor, &hasDisp, &hidden)
	if activeFlags == 0 {
		return cursor, hasCursor, hasDisp, hidden
	}
	applyChainCursorStateSlot(c, activeFlags, flagHasHover, stateSlotHover, &cursor, &hasCursor, &hasDisp, &hidden)
	applyChainCursorStateSlot(c, activeFlags, flagHasFocusWithin, stateSlotFocusWithin, &cursor, &hasCursor, &hasDisp, &hidden)
	applyChainCursorStateSlot(c, activeFlags, flagHasFocus, stateSlotFocus, &cursor, &hasCursor, &hasDisp, &hidden)
	applyChainCursorStateSlot(c, activeFlags, flagHasActive, stateSlotActive, &cursor, &hasCursor, &hasDisp, &hidden)
	applyChainCursorStateSlot(c, activeFlags, flagDisabled, stateSlotDisabled, &cursor, &hasCursor, &hasDisp, &hidden)
	applyChainCursorStateSlot(c, activeFlags, flagHasDragging, stateSlotDragging, &cursor, &hasCursor, &hasDisp, &hidden)
	applyChainCursorStateSlot(c, activeFlags, flagHasDragOver, stateSlotDragOver, &cursor, &hasCursor, &hasDisp, &hidden)
	return cursor, hasCursor, hasDisp, hidden
}

func foldNodeCursorOnly(n *RenderNode, effDisabled, ctxHidden bool, ctxInteractFlags nodeFlags, assumeHover bool) (cursor Cursor, hasCursor bool, ownHidden bool) {
	desired := computeCursorDesiredFlags(n, effDisabled, ctxHidden, ctxInteractFlags, assumeHover)
	c, hasC, hasDisp, hid := foldCursorAndDisplay(n, desired)
	if desired&transientPointerStateFlags != 0 && hasDisp && hid {
		base := desired &^ transientPointerStateFlags
		bc, bHasC, bHasDisp, bHid := foldCursorAndDisplay(n, base)
		if bHasDisp && bHid {
			c, hasC, hasDisp, hid = bc, bHasC, bHasDisp, bHid
		}
	}
	return c, hasC, hasDisp && hid
}

func collectCursorNodePath(target *RenderNode, stack *[cursorPathStackCap]*RenderNode) []*RenderNode {
	path := stack[:0]
	for cur := target; cur != nil; cur = cur.parentPtr {
		path = append(path, cur)
	}
	slices.Reverse(path)
	return path
}

func findOverlayStopIdx(path []*RenderNode) int {
	for i, cur := range slices.Backward(path) {
		if cur.isOverlayHost() {
			return i + 1
		}
	}
	return 0
}

func resolveNodeOwnHiddenForCursor(cur *RenderNode, effDisabled, ctxHidden bool, ctxInteractFlags nodeFlags, assumeHover bool) bool {
	if cur.isOverlayHost() || cur.isTransparentHost() || cur.hasStaticStyleOnly() {
		return cur.flags&flagOwnHidden != 0
	}
	desired := computeCursorDesiredFlags(cur, effDisabled, ctxHidden, ctxInteractFlags, assumeHover)
	if canReuseDynCursorStyle(cur, desired) {
		return cur.flags&flagOwnHidden != 0
	}
	_, _, ownHidden := foldNodeCursorOnly(cur, effDisabled, ctxHidden, ctxInteractFlags, assumeHover)
	return ownHidden
}

func resolveNodeDeclaredCursor(cur *RenderNode, effDisabled, parentCtxHid bool, ctxInteractFlags nodeFlags, assumeHover bool) (Cursor, bool) {
	if cur.isTransparentHost() {
		return CursorDefault, false
	}
	if cur.hasStaticStyleOnly() {
		if rs, _ := cur.effectiveResolvedStyle(); rs != nil && rs.set[0]&sCursor != 0 {
			return rs.cursor, true
		}
		return CursorDefault, false
	}
	desired := computeCursorDesiredFlags(cur, effDisabled, parentCtxHid, ctxInteractFlags, assumeHover)
	if canReuseDynCursorStyle(cur, desired) {
		rs := &cur.cold.dynStyle.resolved
		if rs.set[0]&sCursor != 0 {
			return rs.cursor, true
		}
		return CursorDefault, false
	}
	c, hasC, _ := foldNodeCursorOnly(cur, effDisabled, parentCtxHid, ctxInteractFlags, assumeHover)
	return c, hasC
}

func nextCursorInteractionContext(cur *RenderNode, ctxInteractFlags nodeFlags, effDisabled, effStyleHidden, assumeHover bool) nodeFlags {
	if cur.isOverlayHost() {
		return 0
	}
	if cur.isTransparentHost() || cur.flags&flagInteractionScope == 0 {
		return ctxInteractFlags
	}
	next := nodeScopeInteractionFlags(cur, ctxInteractFlags, effDisabled, effStyleHidden)
	if assumeHover && !effStyleHidden && !effDisabled {
		next |= flagHasHover
	}
	return next
}

func resolveCursorFromNode(t *treeStore, target *RenderNode, liveHoverChain bool) (Cursor, bool) {
	if target == nil {
		return CursorDefault, true
	}
	var pathBuf [cursorPathStackCap]*RenderNode
	path := collectCursorNodePath(target, &pathBuf)
	overlayStopIdx := findOverlayStopIdx(path)

	var effDisBuf [cursorPathStackCap]bool
	var styleHidBuf [cursorPathStackCap]bool
	var inhInteractBuf [cursorPathStackCap]nodeFlags
	var effDis, styleHid []bool
	var inhInteract []nodeFlags
	if len(path) <= cursorPathStackCap {
		effDis = effDisBuf[:len(path)]
		styleHid = styleHidBuf[:len(path)]
		inhInteract = inhInteractBuf[:len(path)]
	} else {
		effDis = make([]bool, len(path))
		styleHid = make([]bool, len(path))
		inhInteract = make([]nodeFlags, len(path))
	}

	// Pass A: top-down inherited disabled / style-hidden / InteractionScope context
	// (exact match with style_resolve.go and overlay_phase.go).
	ctxDisabled := false
	ctxHidden := false
	var ctxInteractFlags nodeFlags
	for i, cur := range path {
		var effDisabled bool
		if cur.isOverlayHost() {
			ov := cur.overlayCold()
			effDisabled = cur.flags&flagOwnDisabled != 0 || (!(ov != nil && ov.spec.modal) && ctxDisabled)
			ctxInteractFlags = 0
		} else {
			effDisabled = cur.flags&flagOwnDisabled != 0 || ctxDisabled
		}
		inhInteract[i] = ctxInteractFlags
		assumeHover := liveHoverChain && i >= overlayStopIdx
		ownHidden := resolveNodeOwnHiddenForCursor(cur, effDisabled, ctxHidden, ctxInteractFlags, assumeHover)
		effStyleHidden := ownHidden || ctxHidden
		effDis[i] = effDisabled
		styleHid[i] = effStyleHidden
		ctxDisabled = effDisabled
		ctxHidden = effStyleHidden
		ctxInteractFlags = nextCursorInteractionContext(cur, ctxInteractFlags, effDisabled, effStyleHidden, assumeHover)
	}

	// Pass B: bottom-up cursor resolution.
	for i, cur := range slices.Backward(path) {
		parentCtxHid := i > 0 && styleHid[i-1]
		if cur.flags&flagDead != 0 || styleHid[i] || cur.flags&flagCollapsed != 0 || nodeBlockedByOverlay(t, cur) {
			return CursorDefault, true
		}
		if cur.isOverlayHost() {
			break
		}
		assumeHover := liveHoverChain && i >= overlayStopIdx
		c, hasCursor := resolveNodeDeclaredCursor(cur, effDis[i], parentCtxHid, inhInteract[i], assumeHover)
		if effDis[i] {
			if hasCursor {
				return c, true
			}
			return CursorDefault, true
		}
		if hasCursor {
			return c, true
		}
		if cur.kind == kindEditableText && cur.flags&flagFocusExcluded != 0 {
			continue
		}
		if c, ok := implicitCursorForNode(t, cur); ok {
			return c, true
		}
	}
	return CursorDefault, true
}

func implicitCursorForNode(t *treeStore, n *RenderNode) (Cursor, bool) {
	if n == nil {
		return CursorDefault, false
	}
	switch n.kind {
	case kindEditableText:
		return CursorText, true
	case kindTextLink:
		return CursorPointer, true
	case kindText:
		if nodeParticipatesInReadOnlySelection(t, n) {
			return CursorText, true
		}
		return CursorDefault, false
	default:
		return CursorDefault, false
	}
}

func resolveWindowCursor(w *Window) (cursor Cursor, ready bool) {
	// L0: closed / hidden / non-pointer-eligible windows settle immediately to CursorDefault.
	if w == nil || !w.canAcceptPointerOrWheelInput() || w.pipeline.tree == nil {
		return CursorDefault, true
	}
	if w.scroll.drag.active() && w.scroll.drag.pointerType != PointerTouch {
		return CursorDefault, true
	}
	ownerID, isReadOnlyCap, hasOwner := w.input.activeCursorOwnerWithKind()
	if hasOwner && isReadOnlyCap {
		return CursorText, true
	}
	if !hasOwner && w.input.editable.drag.active && w.input.editable.drag.pointerType != PointerTouch {
		return CursorText, true
	}
	if !hasOwner && w.input.cursorVisual.state != cursorPosInside {
		return CursorDefault, true
	}
	if w.pipeline.hasUncommittedStructureOrThemeForCursor() {
		return w.cursor.committed, false
	}
	t := w.pipeline.tree
	if hasOwner {
		return resolveCursorFromNode(t, t.arena.resolve(ownerID), false)
	}
	pos := w.input.cursorVisual.pos
	hit := hitTestTree(t, pos)
	if _, _, _, ok := livePresentedScrollbarAxisAtPoint(t, pos, hit); ok {
		return CursorDefault, true
	}
	if hit == nil {
		return CursorDefault, true
	}
	return resolveCursorFromNode(t, hit, true)
}

func (w *Window) isWindowOwnBusyForSideEffects() bool {
	if w == nil {
		return false
	}
	if w.input.dispatchDepth > 0 ||
		w.input.flush.phase != flushIdle ||
		w.input.queue.draining ||
		w.timers.draining ||
		w.async.runDepth > 0 ||
		w.cursor.phase == cursorFlushSyncing {
		return true
	}
	if p := w.pipeline; p != nil {
		return p.producingFrame ||
			p.lifecycle.drainingPostEvents ||
			p.lifecycle.drainingUnmounts
	}
	return false
}

func (a *App) isEngineBusyIgnoringExtDraining() bool {
	if a == nil {
		return false
	}
	if a.batchDepth > 0 ||
		a.flushingSelDepth > 0 ||
		a.draining ||
		a.inOnError ||
		a.inPostHook ||
		a.panicUnwindDepth > 0 ||
		a.windowRunDepth > 0 ||
		a.inputDispatchDepth > 0 ||
		a.closeBarrier.finalizingWinDepth > 0 ||
		a.frameTurnDepth > 0 {
		return true
	}
	for _, win := range a.windows {
		if win != nil && win.isWindowOwnBusyForSideEffects() {
			return true
		}
	}
	return false
}

func (a *App) isEngineBusyForSideEffects() bool {
	return a != nil && (a.isExtDraining() || a.isEngineBusyIgnoringExtDraining())
}

func (a *App) isEngineOrPhaseBusyForAgent() bool {
	if a == nil {
		return false
	}
	if h := a.host.Load(); h != nil && h.isBusyForAgent() {
		return true
	}
	return a.isVerifyReadOnly() ||
		a.effectivePhase() != phaseIdle ||
		a.isEngineBusyIgnoringExtDraining()
}

func (a *App) canPumpCooperativeInline() bool {
	if a == nil || !a.canAcceptWindow() || a.isVerifyReadOnly() || a.effectivePhase() != phaseIdle {
		return false
	}
	return !a.isEngineBusyForSideEffects()
}

// isEngineBusyForSideEffects is the single source of truth shared by both
// headlessCore.isInNonSettleableContext and Window.canFlushCursorNow.
func (w *Window) isEngineBusyForSideEffects() bool {
	if w == nil {
		return false
	}
	if w.isWindowOwnBusyForSideEffects() {
		return true
	}
	return w.app != nil && w.app.isEngineBusyForSideEffects()
}

func (w *Window) canFlushCursorNow() bool {
	if w == nil || w.closed || w.app == nil || w.pipeline == nil {
		return false
	}
	a := w.app
	if !a.canAcceptWindow() || a.isVerifyReadOnly() || a.effectivePhase() != phaseIdle {
		return false
	}
	if w.isEngineBusyForSideEffects() {
		return false
	}
	return w.cursor.phase == cursorFlushIdle
}

func (w *Window) hasPendingWindowSideEffects() bool {
	if w == nil || w.closed {
		return false
	}
	if w.pendingInsets != nil || w.cursor.phase == cursorFlushDeferred || w.ime.sync.syncDirty {
		return true
	}
	return w.cursor.dirty && (w.app == nil || w.app.frameTurnDepth == 0)
}

func (a *App) wakeWindowsWithPendingSideEffectsCollectUncatchable() any {
	return a.wakeOtherWindowsWithPendingSideEffectsCollectUncatchable(nil)
}

func (a *App) wakeOtherWindowsWithPendingSideEffectsCollectUncatchable(skip *Window) any {
	if a == nil || !a.canAcceptWindow() {
		return nil
	}
	var uncatchable any
	for _, win := range slices.Clone(a.windows) {
		if !a.canAcceptWindow() {
			break
		}
		if win == nil || win == skip || win.closed || (!win.hasPendingWindowSideEffects() && !win.hasPendingDeferredTimerWork()) {
			continue
		}
		if r := callRecover(win.wakeIfPendingDeferredWork); isUncatchablePanic(r) {
			uncatchable = mergePanic(uncatchable, r)
		}
	}
	if h := a.host.Load(); h != nil {
		h.maybeEnqueueUIPumpAtSafepointSafe()
	}
	return uncatchable
}

func (a *App) wakeWindowsWithPendingSideEffectsSafe() {
	_ = a.wakeWindowsWithPendingSideEffectsCollectUncatchable()
}

func (a *App) wakeOtherWindowsWithPendingSideEffectsSafe(skip *Window) {
	_ = a.wakeOtherWindowsWithPendingSideEffectsCollectUncatchable(skip)
}

func wakeOnUnwindSafe(w *Window, app *App, includeFrameWork bool) {
	if w != nil {
		if includeFrameWork {
			_ = callRecover(w.wakeIfNeedsNextFrame)
		} else {
			_ = callRecover(w.wakeIfPendingDeferredWork)
		}
	}
	if app != nil {
		app.wakeOtherWindowsWithPendingSideEffectsSafe(w)
		_ = callRecover(app.flushOverflowStateWakes)
	}
}

func (w *Window) deferCursorFlush(startEpoch uint64) {
	if w == nil || w.closed || w.app == nil || w.cursor.epoch != startEpoch {
		return
	}
	w.cursor.phase = cursorFlushDeferred
	capturedEpoch := startEpoch
	ok := w.app.postExternalForWindow(w, func() {
		if w.closed || w.cursor.epoch != capturedEpoch {
			return
		}
		if w.cursor.phase == cursorFlushDeferred {
			w.cursor.phase = cursorFlushIdle
		}
	}, nil)
	if !ok && !w.closed && w.cursor.epoch == capturedEpoch {
		w.cursor.phase = cursorFlushIdle
		w.wakeOnNeedsFrame()
	}
}

func (w *Window) cursorEpochStale(startEpoch uint64) bool {
	return w.closed || w.cursor.epoch != startEpoch
}

func (w *Window) flushCursorIfDirty() (progressed bool) {
	if !w.cursor.dirty || !w.canFlushCursorNow() {
		return false
	}
	startEpoch := w.cursor.epoch
	w.cursor.phase = cursorFlushSyncing
	normalExit := false
	defer func() {
		if !normalExit && w.cursor.epoch == startEpoch && w.cursor.phase == cursorFlushSyncing {
			w.cursor.phase = cursorFlushIdle
			w.cursor.dirty = true
			if !w.closed {
				_ = callRecover(w.wakeOnNeedsFrame)
			}
		}
	}()

	for range maxCursorFlushPasses {
		if !w.cursor.dirty {
			w.cursor.phase = cursorFlushIdle
			normalExit = true
			return progressed
		}
		next, ready := resolveWindowCursor(w)
		if !ready {
			// Retain w.cursor.dirty so the subsequent frame commit or
			// computedCheck -> computedClean early exit flushes it.
			w.cursor.phase = cursorFlushIdle
			normalExit = true
			return progressed
		}
		w.cursor.dirty = false
		if w.cursor.hasCommitted && w.cursor.committed == next {
			continue
		}
		switch pw, permit := w.admitWindowOutbound(); permit {
		case outboundDenied:
			w.cursor.phase = cursorFlushIdle
			normalExit = true
			return progressed
		case outboundHeadless:
		case outboundNative:
			pw.SetCursor(toPlatformCursor(next))
			if w.cursorEpochStale(startEpoch) {
				normalExit = true
				return true
			}
		}
		w.cursor.committed = next
		w.cursor.hasCommitted = true
		progressed = true
	}

	if !w.cursor.dirty {
		w.cursor.phase = cursorFlushIdle
		normalExit = true
		return progressed
	}
	normalExit = true
	w.deferCursorFlush(startEpoch)
	return progressed
}

func (a *App) snapshotWindowsForCursor(stack *[cursorWinStackCap]*Window) []*Window {
	if len(a.windows) <= len(stack) {
		return append(stack[:0], a.windows...)
	}
	return slices.Clone(a.windows)
}

func (a *App) flushDirtyCursorsOnly() bool {
	if a == nil || !a.canAcceptWindow() || a.isVerifyReadOnly() || a.effectivePhase() != phaseIdle || a.isEngineBusyForSideEffects() {
		return false
	}
	completed := false
	defer func() {
		if !completed {
			a.wakeWindowsWithPendingSideEffectsSafe()
		}
	}()
	var stack [cursorWinStackCap]*Window
	exhausted := true
	for range maxCursorFlushPasses {
		wins := a.snapshotWindowsForCursor(&stack)
		progressed := false
		for _, w := range wins {
			if w != nil && !w.closed && w.cursor.dirty {
				if w.flushCursorIfDirty() {
					progressed = true
				}
			}
		}
		if !progressed {
			exhausted = false
			break
		}
	}
	if exhausted {
		for _, w := range a.snapshotWindowsForCursor(&stack) {
			if w == nil || w.closed || !w.cursor.dirty || !w.canFlushCursorNow() {
				continue
			}
			if _, ready := resolveWindowCursor(w); ready {
				w.deferCursorFlush(w.cursor.epoch)
			}
		}
	}
	completed = true
	if h := a.host.Load(); h != nil {
		h.flushDeferredZeroWindowSettle()
		h.maybeEnqueueUIPumpAtSafepoint()
	}
	return true
}

func (a *App) flushDirtyCursors() {
	if !a.flushDirtyCursorsOnly() {
		return
	}
	a.notifyAllResolveWaitersIfIdle()
}

func (w *Window) finishInputDispatch(completed bool) {
	if w == nil {
		return
	}
	r := &w.input
	r.leaveInputDispatch()
	if r.dispatchDepth != 0 {
		return
	}
	if completed {
		w.flushPostEventsIfSafe()
		if w.app != nil {
			w.app.flushDirtyCursors()
		}
		return
	}
	wakeOnUnwindSafe(w, w.app, false)
}
