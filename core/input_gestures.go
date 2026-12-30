package core

import (
	"slices"
	"time"
)

type dragState uint8

const (
	dragIdle dragState = iota
	dragPending
	dragActive
)

type pointerDrag struct {
	state      dragState
	targetID   NodeID
	startPos   Point
	localStart Point
	lastPos    Point
	lastMods   Modifiers
}

type dragCancelObligation struct {
	pointerID  PointerID
	typ        PointerType
	targetID   NodeID
	mods       Modifiers
	pos        Point
	startPos   Point
	localStart Point
	frozen     frozenInteractNode
	livePref   bool
}

type upDragState struct {
	hasActive  bool
	delivered  bool
	pointerID  PointerID
	typ        PointerType
	targetID   NodeID
	startPos   Point
	localStart Point
	lastPos    Point
	cancelOb   dragCancelObligation
}

type contextMenuPolicy uint8

const (
	contextMenuOnDown contextMenuPolicy = iota
	contextMenuOnUp
)

type contextMenuPending struct {
	active   bool
	anchorID NodeID
	startPos Point
}

type secondaryPress struct {
	pending                [2]contextMenuPending
	suppressedUpButtons    PointerButtons
	consumedOutsideButtons PointerButtons
	suppressedMoveButtons  PointerButtons
}

func (s *secondaryPress) suppressCanceledGesture(mask PointerButtons) {
	s.suppressedUpButtons |= mask
	s.suppressedMoveButtons |= mask
}

func (s *secondaryPress) clearSuppressed(mask PointerButtons) {
	s.suppressedUpButtons &^= mask
	s.suppressedMoveButtons &^= mask
}

func contextMenuSlot(btn PointerButton) (int, bool) {
	switch btn {
	case PointerButtonPrimary:
		return 0, true
	case PointerButtonSecondary:
		return 1, true
	default:
		return -1, false
	}
}

func (s *secondaryPress) hasAnyPending() bool {
	for i := range s.pending {
		if s.pending[i].active {
			return true
		}
	}
	return false
}

func (s *secondaryPress) hasForButton(btn PointerButton) bool {
	if s.suppressedUpButtons.Has(btn) || s.consumedOutsideButtons.Has(btn) {
		return true
	}
	slot, ok := contextMenuSlot(btn)
	return ok && s.pending[slot].active
}

func (s *secondaryPress) clearAllPending() {
	clear(s.pending[:])
}

func (s *secondaryPress) clearPending(btn PointerButton) {
	if slot, ok := contextMenuSlot(btn); ok {
		s.pending[slot] = contextMenuPending{}
	}
}

func (s *secondaryPress) setPending(btn PointerButton, anchorID NodeID, startPos Point) {
	slot, ok := contextMenuSlot(btn)
	if !ok || !anchorID.Valid() {
		return
	}
	s.pending[slot] = contextMenuPending{
		active:   true,
		anchorID: anchorID,
		startPos: startPos,
	}
}

func (s *secondaryPress) takePending(btn PointerButton) (contextMenuPending, bool) {
	slot, ok := contextMenuSlot(btn)
	if !ok || !s.pending[slot].active {
		return contextMenuPending{}, false
	}
	p := s.pending[slot]
	s.pending[slot] = contextMenuPending{}
	return p, true
}

func (s *secondaryPress) cancelPendingBeyondThreshold(pos Point, thresholdSq float64) {
	for i := range s.pending {
		if s.pending[i].active && distSq(s.pending[i].startPos, pos) >= thresholdSq {
			s.pending[i] = contextMenuPending{}
		}
	}
}

func (f *frozenInteractNode) hasDragHandler() bool {
	return f != nil && f.onDrag != nil
}

func nodeHasDragHandler(n *RenderNode) bool {
	return n != nil && n.cold != nil && n.cold.interact != nil && n.cold.interact.onDrag != nil
}

func nodeCanReceiveDrag(t *treeStore, n *RenderNode) bool {
	return nodeEligibleForPointer(t, n) && nodeHasDragHandler(n)
}

func hasNonNilContextMenuWrapper(wraps []ContextMenuHandler) bool {
	for _, fn := range wraps {
		if fn != nil {
			return true
		}
	}
	return false
}

func nodeHasContextMenuHandler(n *RenderNode) bool {
	if n == nil || n.cold == nil || n.cold.interact == nil {
		return false
	}
	ic := n.cold.interact
	return ic.onContextMenu != nil || hasNonNilContextMenuWrapper(ic.wrapContextMenus)
}

func nodeVisibleRect(tree *treeStore, n *RenderNode) Rect {
	if n != nil && n.isTransparentHost() {
		return nodeVisualUnionWindowRect(tree, n)
	}
	return nodeWindowVisibleRect(tree, n)
}

func (r *inputRouter) postEventsLen() int {
	if r == nil || r.win == nil || r.win.pipeline == nil {
		return 0
	}
	return len(r.win.pipeline.lifecycle.postEvents)
}

func (r *inputRouter) initPendingDragForTarget(sess *pointerSession, dragTarget NodeID, pos Point) {
	if !dragTarget.Valid() {
		return
	}
	t := r.tree()
	var localStart Point
	if t != nil {
		targetNode := t.arena.resolve(dragTarget)
		if _, valid := nodeLiveBounds(t, targetNode); valid {
			if local, ok := windowToNodeLocal(t, targetNode, pos); ok {
				localStart = local
			}
		}
	}
	sess.drag = pointerDrag{
		state:      dragPending,
		targetID:   dragTarget,
		startPos:   pos,
		localStart: localStart,
		lastPos:    pos,
	}
}

func (r *inputRouter) makeDragCancelObligation(id PointerID, typ PointerType, d pointerDrag, mods Modifiers) dragCancelObligation {
	frozen, ok := r.freezeLiveDragNode(d.targetID)
	if !ok {
		frozen, _ = r.lookupPreFrameSnapshot(d.targetID)
	}
	return dragCancelObligation{
		pointerID:  id,
		typ:        typ,
		targetID:   d.targetID,
		mods:       mods,
		pos:        d.lastPos,
		startPos:   d.startPos,
		localStart: d.localStart,
		frozen:     frozen,
		livePref:   true,
	}
}

func (r *inputRouter) freezeLiveDragNode(id NodeID) (frozenInteractNode, bool) {
	t := r.tree()
	if t == nil || !id.Valid() {
		return frozenInteractNode{}, false
	}
	n := t.arena.resolve(id)
	if n == nil || n.flags&flagDead != 0 || !nodeHasDragHandler(n) {
		return frozenInteractNode{}, false
	}
	return buildFrozenInteractNode(t, n, r.eventNow(), false), true
}

func (r *inputRouter) abortExistingDrag(sess *pointerSession) {
	if sess.drag.state == dragIdle {
		return
	}
	d := sess.drag
	sess.drag = pointerDrag{}
	if d.state != dragActive {
		return
	}
	r.win.markCursorDirty()
	needWake := r.syncInteractionFlags(d.targetID)
	r.enqueueDragCancelObligation(r.makeDragCancelObligation(sess.id, sess.typ, d, d.lastMods))
	r.wakeIfNeeded(needWake)
}

func (r *inputRouter) abortDragOnMovePanic(id PointerID, typ PointerType) {
	if r.win == nil || r.win.closed {
		return
	}
	r.clearExternalDragOutPendingForButton(id, typ, PointerButtonNone)
	if r.isEditableDragPointer(id, typ) {
		r.resetEditableInteraction()
	}
	sessIdx := r.findSessionIdx(id, typ)
	if sessIdx < 0 {
		return
	}
	sess := &r.pointers[sessIdx]
	clearSessionPendingReadOnlyLinkForButton(sess, PointerButtonNone)
	if _, cleared := r.clearSessionCapture(sess, captureClearMovePanic); cleared {
		r.win.markCursorDirty()
	}
	r.abortExistingDrag(sess)
}

func (r *inputRouter) advanceDragOnMove(ev PointerEvent, pointerHandled bool) {
	if r.dispatchRevoked() {
		return
	}
	sessIdx := r.findSessionIdx(ev.PointerID, ev.Type)
	if sessIdx < 0 {
		return
	}
	sess := &r.pointers[sessIdx]
	switch sess.drag.state {
	case dragIdle:
	case dragPending:
		if pointerHandled || sess.capture.isActive() || distSq(sess.drag.startPos, ev.Position) < r.win.dragThresholdSq() {
			return
		}
		r.startDragAndMove(sessIdx, ev)
	case dragActive:
		t := r.tree()
		if t == nil {
			return
		}
		n := t.arena.resolve(sess.drag.targetID)
		if !nodeCanReceiveDrag(t, n) {
			return
		}
		prevPos := sess.drag.lastPos
		sess.drag.lastPos = ev.Position
		sess.drag.lastMods = ev.Modifiers
		r.invokeDrag(t, n, sess.id, sess.typ, ev.Modifiers, DragMove, ev.Position, sess.drag.startPos, sess.drag.localStart, ev.Position.Sub(prevPos), ev.Position.Sub(sess.drag.startPos))
	default:
	}
}

func (r *inputRouter) startDragAndMove(sessIdx int, ev PointerEvent) {
	t := r.tree()
	if t == nil {
		return
	}
	sess := &r.pointers[sessIdx]
	dragTarget := sess.drag.targetID
	targetNode := t.arena.resolve(dragTarget)
	if !nodeCanReceiveDrag(t, targetNode) {
		sess.drag = pointerDrag{}
		return
	}
	startPos := sess.drag.startPos
	localStart := sess.drag.localStart
	sess.drag.state = dragActive
	sess.drag.lastPos = startPos
	sess.drag.lastMods = ev.Modifiers
	r.win.markCursorDirty()

	// Clear the default primary press slot (preserving downNotified) so dragActive
	// exclusively owns :active on the default press channel.
	press := &sess.presses[0]
	oldPressTarget := press.targetID
	press.active = false
	press.targetID = 0
	press.startPos = Point{}
	press.clicks = 0
	press.clickEligible = false
	if oldPressTarget.Valid() {
		r.syncInteractionFlags(oldPressTarget)
	}
	r.syncInteractionFlags(dragTarget)

	r.invokeDrag(t, targetNode, sess.id, sess.typ, ev.Modifiers, DragStart, startPos, startPos, localStart, Point{}, Point{})
	if r.dispatchRevoked() {
		return
	}
	sessIdx = r.findSessionIdx(ev.PointerID, ev.Type)
	if sessIdx < 0 {
		return
	}
	sess = &r.pointers[sessIdx]
	if sess.drag.state != dragActive || sess.drag.targetID != dragTarget {
		return
	}
	targetNode = t.arena.resolve(dragTarget)
	if !nodeCanReceiveDrag(t, targetNode) {
		return
	}
	sess.drag.lastPos = ev.Position
	sess.drag.lastMods = ev.Modifiers
	r.invokeDrag(t, targetNode, sess.id, sess.typ, ev.Modifiers, DragMove, ev.Position, startPos, localStart, ev.Position.Sub(startPos), ev.Position.Sub(startPos))
}

func (r *inputRouter) invokeDrag(
	t *treeStore,
	n *RenderNode,
	id PointerID,
	typ PointerType,
	mods Modifiers,
	phase DragPhase,
	pos Point,
	startPos Point,
	localStart Point,
	delta Point,
	translation Point,
) {
	bounds, valid := nodeLiveBounds(t, n)
	ev := DragEvent{
		Phase:       phase,
		PointerType: typ,
		Modifiers:   mods,
		PointerID:   id,
		Target:      n.id,
		Position:    pos,
		Start:       startPos,
		LocalStart:  localStart,
		Delta:       delta,
		Translation: translation,
	}
	if valid {
		ev.TargetSize = Size{Width: bounds.Width, Height: bounds.Height}
		if local, ok := windowToNodeLocal(t, n, pos); ok {
			ev.LocalPosition = local
		}
	}
	if phase == DragStart {
		ev.LocalPosition = localStart
	}
	fn := n.cold.interact.onDrag
	cx, depth := r.pushEventCx(t, n, r.eventNow())
	defer r.popEventCx(depth)
	fn(cx, ev)
}

func (r *inputRouter) takeUpDrag(sess *pointerSession, btn PointerButton) upDragState {
	if btn != PointerButtonPrimary || sess.drag.state == dragIdle {
		return upDragState{}
	}
	d := sess.drag
	sess.drag = pointerDrag{}
	if d.state != dragActive {
		return upDragState{}
	}
	r.win.markCursorDirty()
	r.syncInteractionFlags(d.targetID)
	return upDragState{
		hasActive:  true,
		pointerID:  sess.id,
		typ:        sess.typ,
		targetID:   d.targetID,
		startPos:   d.startPos,
		localStart: d.localStart,
		lastPos:    d.lastPos,
		cancelOb:   r.makeDragCancelObligation(sess.id, sess.typ, d, d.lastMods),
	}
}

func (r *inputRouter) tryDeliverDragEnd(drag *upDragState, ev PointerEvent) {
	if !drag.hasActive || r.dispatchRevoked() {
		return
	}
	t := r.tree()
	if t == nil {
		return
	}
	n := t.arena.resolve(drag.targetID)
	if !nodeCanReceiveDrag(t, n) {
		return
	}
	drag.delivered = true
	r.invokeDrag(t, n, drag.pointerID, drag.typ, ev.Modifiers, DragEnd, ev.Position, drag.startPos, drag.localStart, ev.Position.Sub(drag.lastPos), ev.Position.Sub(drag.startPos))
}

func (r *inputRouter) flushUpPostEvents(mark int, drag *upDragState, lostOb *lostObligation, touchLeaves []leaveObligation) {
	if r.win == nil || r.win.closed || r.win.pipeline == nil {
		return
	}
	needCancel := drag != nil && drag.hasActive && !drag.delivered
	needLost := lostOb != nil && lostOb.onLost != nil
	if !needCancel && !needLost && len(touchLeaves) == 0 {
		return
	}
	var stackBuf [2 + nodeChainStackCap]func()
	fns := stackBuf[:0]
	if needCancel {
		fns = append(fns, r.buildDragCancelClosure(drag.cancelOb))
	}
	if needLost {
		fns = append(fns, r.buildLostClosure(*lostOb))
	}
	for _, ob := range touchLeaves {
		fns = append(fns, r.buildLeaveClosure(ob))
	}
	r.win.pipeline.insertPostEventsAt(mark, fns...)
}

func (r *inputRouter) retireSessionDrag(batch retireBatch, s *pointerSession, t *treeStore, now time.Time) retireBatch {
	if s.drag.state == dragIdle {
		return batch
	}
	n := t.arena.resolve(s.drag.targetID)
	if s.drag.state == dragPending {
		if !nodeCanReceiveDrag(t, n) {
			s.drag = pointerDrag{}
		}
		return batch
	}
	preSnap, hadSnap := r.lookupPreFrameSnapshot(s.drag.targetID)
	droppedHandler := hadSnap && preSnap.hasDragHandler() && !nodeHasDragHandler(n)
	if nodeEligibleForPointer(t, n) && !droppedHandler {
		return batch
	}
	d := s.drag
	s.drag = pointerDrag{}
	r.win.markCursorDirty()
	batch.flags = appendUniqueID(batch.flags, d.targetID)
	snap := r.resolveFrozenForRetire(t, d.targetID, now)
	if snap.hasDragHandler() {
		batch.dragCancels = append(batch.dragCancels, dragCancelObligation{
			pointerID:  s.id,
			typ:        s.typ,
			targetID:   d.targetID,
			mods:       d.lastMods,
			pos:        d.lastPos,
			startPos:   d.startPos,
			localStart: d.localStart,
			frozen:     snap,
			livePref:   false,
		})
	}
	return batch
}

func (r *inputRouter) retireSessionSecondary(s *pointerSession, t *treeStore) {
	// Never clear suppressedUpButtons or consumedOutsideButtons on commit retirement;
	// both must survive until the physical matching Up, a new Down on the same button,
	// Cancel, or retireAll.
	for i := range s.secondary.pending {
		if s.secondary.pending[i].active && !nodeEligibleForPointer(t, t.arena.resolve(s.secondary.pending[i].anchorID)) {
			s.secondary.pending[i] = contextMenuPending{}
		}
	}
}

func (r *inputRouter) buildDragCancelClosure(ob dragCancelObligation) func() {
	if r.win == nil || r.win.pipeline == nil {
		return nil
	}
	w := r.win
	return func() {
		if w.closed {
			return
		}
		w.input.deliverDeferredDragCancel(ob)
	}
}

func (r *inputRouter) enqueueDragCancelObligation(ob dragCancelObligation) {
	if r.win == nil || r.win.pipeline == nil {
		return
	}
	r.win.pipeline.enqueuePostEvent(r.buildDragCancelClosure(ob))
}

func (r *inputRouter) deliverDeferredDragCancel(ob dragCancelObligation) {
	ev := DragEvent{
		Phase:       DragCancel,
		PointerType: ob.typ,
		Modifiers:   ob.mods,
		PointerID:   ob.pointerID,
		Target:      ob.targetID,
		Position:    ob.pos,
		Start:       ob.startPos,
		LocalStart:  ob.localStart,
		Delta:       Point{},
		Translation: ob.pos.Sub(ob.startPos),
	}
	t := r.tree()
	if ob.livePref && t != nil {
		if n := t.arena.resolve(ob.targetID); nodeCanReceiveDrag(t, n) {
			if bounds, valid := nodeLiveBounds(t, n); valid {
				ev.TargetSize = Size{Width: bounds.Width, Height: bounds.Height}
				if local, ok := windowToNodeLocal(t, n, ev.Position); ok {
					ev.LocalPosition = local
				}
			}
			fn := n.cold.interact.onDrag
			cx, depth := r.pushEventCx(t, n, r.eventNow())
			defer r.popEventCx(depth)
			fn(cx, ev)
			return
		}
	}
	if !ob.frozen.hasDragHandler() || ob.frozen.offlineCx == nil {
		return
	}
	if ob.frozen.boundsValid {
		ev.TargetSize = Size{Width: ob.frozen.bounds.Width, Height: ob.frozen.bounds.Height}
		ev.LocalPosition = ev.Position.Sub(Point{X: ob.frozen.bounds.X, Y: ob.frozen.bounds.Y})
	}
	ob.frozen.onDrag(ob.frozen.offlineCx, ev)
}

func (r *inputRouter) isContextMenuTrigger(ev PointerEvent) bool {
	if ev.Type == PointerTouch {
		return false
	}
	if ev.Button == PointerButtonSecondary {
		return true
	}
	return r.ctrlPrimaryContextMenu &&
		ev.Button == PointerButtonPrimary &&
		ev.Modifiers.Control() &&
		!ev.Modifiers.Command() &&
		!ev.Modifiers.Alt()
}

func (r *inputRouter) handleContextMenuOnDown(chain []NodeID, ev PointerEvent, btnIdx int, mask PointerButtons) bool {
	keepNormal := false
	defer func() {
		if !keepNormal {
			r.finalizeContextMenuTakeover(ev.PointerID, ev.Type, ev.Button, btnIdx, mask, ev.Position)
		}
	}()
	consumed := r.dispatchContextMenu(chain, chain[len(chain)-1], nil, ContextMenuPointer, ev.Modifiers, ev.Position)
	if !consumed && !r.dispatchRevoked() {
		keepNormal = true
		return false
	}
	return true
}

func (r *inputRouter) finalizeContextMenuTakeover(id PointerID, typ PointerType, btn PointerButton, btnIdx int, mask PointerButtons, pos Point) {
	if r.win == nil || r.win.closed || r.win.hidden || !r.win.active || r.activeAborted {
		return
	}
	sessIdx := r.findSessionIdx(id, typ)
	if sessIdx < 0 {
		return
	}
	sess := &r.pointers[sessIdx]
	if sess.downButtons&mask == 0 {
		return
	}
	sess.secondary.suppressedUpButtons |= mask
	press := &sess.presses[btnIdx]
	if len(press.downNotified) == 0 {
		return
	}
	var targetsBuf [nodeChainStackCap]NodeID
	targets := append(targetsBuf[:0], press.downNotified...)
	clear(press.downNotified)
	press.downNotified = press.downNotified[:0]
	remainingButtons := visibleButtons(sess) &^ mask
	var cancels []cancelObligation
	var seen map[retireKey]struct{}
	for _, nid := range targets {
		cancels, seen = r.appendCancelIfNeeded(cancels, seen, id, typ, sess.primary, btn, remainingButtons, pos, nid, true)
	}
	for _, ob := range cancels {
		r.enqueueCancelObligation(ob)
	}
}

func (r *inputRouter) dispatchContextMenu(chain []NodeID, anchorID NodeID, filterAnchor *RenderNode, source ContextMenuSource, mods Modifiers, pos Point) bool {
	t := r.tree()
	if t == nil {
		return false
	}
	anchorRect := nodeVisibleRect(t, t.arena.resolve(anchorID))
	prevPhase, prevBtn := r.activePhase, r.activeButton
	r.activePhase = 0
	r.activeButton = PointerButtonNone
	defer func() {
		r.activePhase = prevPhase
		r.activeButton = prevBtn
	}()

	for _, id := range slices.Backward(chain) {
		if r.dispatchRevoked() {
			return false
		}
		n := t.arena.resolve(id)
		eligible := nodeEligibleForPointer(t, n)
		if source == ContextMenuKeyboard || source == ContextMenuSemantic {
			eligible = nodeEligibleForKeyInput(t, n)
		}
		if !eligible || !nodeHasContextMenuHandler(n) {
			continue
		}
		if filterAnchor != nil && !isSameLayerDescendantOrSelf(filterAnchor, n) {
			continue
		}
		ic := n.cold.interact
		onMenu := ic.onContextMenu
		wraps := ic.wrapContextMenus
		ev := ContextMenuEvent{
			Source:     source,
			Modifiers:  mods,
			AnchorNode: anchorID,
			AnchorRect: anchorRect,
			Position:   pos,
		}
		if bounds, valid := nodeLiveBounds(t, n); valid {
			if source == ContextMenuPointer {
				if local, ok := windowToNodeLocal(t, n, pos); ok {
					ev.LocalPosition = local
				}
			} else {
				ev.LocalPosition = pos.Sub(Point{X: bounds.X, Y: bounds.Y})
			}
		}
		if r.invokeNodeContextMenu(t, n, ev, onMenu, wraps) {
			return true
		}
	}
	return false
}

func (r *inputRouter) invokeNodeContextMenu(t *treeStore, n *RenderNode, ev ContextMenuEvent, onMenu ContextMenuHandler, wraps []ContextMenuHandler) bool {
	cx, depth := r.pushEventCx(t, n, r.eventNow())
	defer r.popEventCx(depth)
	if onMenu != nil && onMenu(cx, ev) {
		return true
	}
	for _, fn := range slices.Backward(wraps) {
		if r.dispatchRevoked() {
			return false
		}
		if fn != nil && fn(cx, ev) {
			return true
		}
	}
	return false
}
