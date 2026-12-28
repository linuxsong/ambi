package core

import (
	"errors"
	"slices"

	"github.com/linuxsong/ambi/internal/platform"
)

const (
	maxPendingInputsCap     = 1024
	maxPendingInputsPerTurn = 64
)

type discreteFlushPhase uint8

const (
	flushIdle discreteFlushPhase = iota
	flushDraining
	flushRunning
)

type pendingInputKind uint8

const (
	inputKindPointer pendingInputKind = iota + 1
	inputKindKey
	inputKindText
	inputKindSemantic
	inputKindWheel
	inputKindPaste
	inputKindAsyncPaste
)

type pendingAsyncPaste struct {
	pasteContext
	text string
}

type pendingInput struct {
	kind       pendingInputKind
	pointer    PointerEvent
	key        KeyEvent
	text       string
	semantic   semanticInput
	wheel      WheelEvent
	paste      platform.PasteData
	asyncPaste *pendingAsyncPaste
}

type discreteFlushState struct {
	phase       discreteFlushPhase
	aborted     bool
	triggerKind pendingInputKind
	triggerID   PointerID
	triggerType PointerType
	triggerBtn  PointerButton
}

type pendingInputQueue struct {
	events      []pendingInput
	head        int
	draining    bool
	overflow    bool
	diagnostics []error
}

var errPendingInputQueueOverflow = errors.New("core: pending input queue overflow; pending inputs canceled")

func (w *Window) canWakeHost() bool {
	return w != nil && !w.closed && w.pipeline != nil
}

func (w *Window) wakeIfPendingDeferredWork() {
	if !w.canWakeHost() {
		return
	}
	if w.pipeline.lifecycle.hasPostEvents() ||
		(w.pipeline.tree != nil && len(w.pipeline.tree.observers.pendingVisRemoved) > 0) ||
		w.input.hasPendingWork() ||
		w.hasPendingFocusSettlement() ||
		w.hasPendingScrollWork() ||
		w.app.hasPendingOnErrors() ||
		w.hasDueTimersNow() ||
		w.pipeline.needsAnimationFrame() ||
		w.hasPendingWindowSideEffects() {
		w.input.wakeIfNeeded(true)
	}
}

func (w *Window) wakeIfNeedsNextFrame() {
	if !w.canWakeHost() {
		return
	}
	if w.pipeline.hasUnsettledFrameWork() ||
		w.pipeline.lifecycle.hasPostEvents() ||
		w.input.hasPendingWork() ||
		w.app.hasPendingOnErrors() ||
		w.hasDueTimersNow() ||
		w.pipeline.needsAnimationFrame() ||
		w.hasPendingWindowSideEffects() {
		w.input.wakeIfNeeded(true)
	}
}

func (w *Window) flushPostAndPendingAtSafeExit() {
	w.flushPostEventsIfSafe()
	w.drainPendingInputsAtSafeExit()
	if w != nil && w.app != nil {
		w.app.flushDirtyCursors()
	}
}

func (r *inputRouter) hasPendingInputs() bool {
	return r.queue.head < len(r.queue.events)
}

func (r *inputRouter) hasPendingWork() bool {
	return r.hasPendingInputs() || r.queue.overflow
}

func (r *inputRouter) hasRetainedButtons() bool {
	for i := range r.pointers {
		if r.pointers[i].retainedButtons != 0 {
			return true
		}
	}
	return false
}

func (r *inputRouter) markCommittedLogicalState(seq uint64) {
	r.lastFlushedFullDirtySeq = seq
}

func (w *Window) isLiveActive() bool {
	return w != nil && !w.closed && w.active && w.app != nil && w.pipeline != nil && !w.app.isVerifyReadOnly()
}

func (w *Window) isVisibleActive() bool {
	return w.isLiveActive() && !w.hidden
}

func (r *inputRouter) isEngineIdleForInput() bool {
	return !r.win.pipeline.producingFrame &&
		!r.win.timers.draining &&
		!r.win.app.hasAnyWindowEngineBusy() &&
		r.win.app.effectivePhase() == phaseIdle &&
		!r.win.pipeline.lifecycle.drainingPostEvents &&
		r.dispatchDepth == 0 &&
		r.flush.phase == flushIdle &&
		!r.queue.draining
}

func (r *inputRouter) canAcceptSyncInput() bool {
	return r.win.isVisibleActive() &&
		r.isEngineIdleForInput() &&
		!r.hasPendingWork() &&
		!r.win.pipeline.lifecycle.hasPostEvents()
}

func (r *inputRouter) canAcceptSyncInputIgnoringHidden() bool {
	return r.win.isLiveActive() &&
		r.isEngineIdleForInput() &&
		!r.hasPendingWork() &&
		!r.win.pipeline.lifecycle.hasPostEvents()
}

func (r *inputRouter) canDrainPendingInputs() bool {
	return r.win.isLiveActive() &&
		r.isEngineIdleForInput() &&
		r.hasPendingWork()
}

func canonicalizePointerInput(ev PointerEvent) (PointerEvent, bool) {
	switch ev.Phase {
	case PointerMove, PointerDown, PointerUp, PointerLeave, PointerCancel:
	default:
		return ev, false
	}
	switch ev.Type {
	case PointerMouse:
		if ev.PointerID != MousePointerID {
			return ev, false
		}
		ev.Primary = true
	case PointerTouch, PointerPen:
		if ev.PointerID <= 0 {
			return ev, false
		}
	default:
		return ev, false
	}
	ev.Modifiers &= modifierKnownMask
	if ev.Type == PointerTouch && (ev.Phase == PointerDown || ev.Phase == PointerUp) && ev.Button == PointerButtonNone {
		ev.Button = PointerButtonPrimary
	}
	if !validButtonForPhase(ev.Phase, &ev.Button) {
		return ev, false
	}
	if ev.Phase != PointerLeave && ev.Phase != PointerCancel && (!isFinite(ev.Position.X) || !isFinite(ev.Position.Y)) {
		return ev, false
	}
	return ev, true
}

func canonicalizeKeyInput(ev KeyEvent) (KeyEvent, bool) {
	ev.Target = 0
	ev.Modifiers &= modifierKnownMask
	if !validKey(ev.Key) {
		return ev, false
	}
	return ev, true
}

func (w *Window) sendPointer(ev PointerEvent) {
	if !w.isLiveActive() {
		return
	}
	canon, ok := canonicalizePointerInput(ev)
	if !ok {
		return
	}
	r := &w.input
	in := pendingInput{kind: inputKindPointer, pointer: canon}
	if w.hidden {
		if !r.hasRetainedButtons() || (canon.Phase != PointerUp && canon.Phase != PointerCancel) {
			return
		}
		if !r.canAcceptSyncInputIgnoringHidden() {
			r.enqueuePendingInput(in)
			return
		}
		r.consumeRetainedRelease(canon)
		return
	}
	if !r.canAcceptSyncInput() {
		r.enqueuePendingInput(in)
		return
	}
	if deferred := w.dispatchPointerSync(canon); deferred {
		return
	}
	w.drainPendingInputsAtSafeExit()
}

func (w *Window) sendText(text string) {
	if w == nil || w.closed || text == "" {
		return
	}
	checkWindowStateWriteAllowed(w.app, w.pipeline, "Window.sendText")
	r := &w.input
	if !w.isVisibleActive() {
		return
	}
	if !r.canAcceptSyncInput() {
		r.enqueuePendingInput(pendingInput{kind: inputKindText, text: text})
		return
	}
	if deferred := w.dispatchTextSync(text); deferred {
		return
	}
	w.drainPendingInputsAtSafeExit()
}

// deliverPaste accepts a native paste payload (e.g. Web DOM paste event or
// desktop edit menu paste), gating at top level via isVisibleActive() with zero
// enqueue when inactive/hidden/blocked and sharing the EditableText paste kernel.
func (w *Window) deliverPaste(pd platform.PasteData) {
	if w == nil {
		return
	}
	w.app.checkUIThread("Window.deliverPaste")
	if w.closed {
		return
	}
	checkWindowStateWriteAllowed(w.app, w.pipeline, "Window.deliverPaste")
	if !w.isVisibleActive() {
		return
	}
	cloned := pd.Clone()
	r := &w.input
	if !r.canAcceptSyncInput() {
		r.enqueuePendingInput(pendingInput{kind: inputKindPaste, paste: cloned})
		return
	}
	if deferred := w.dispatchPasteSync(cloned); deferred {
		return
	}
	w.drainPendingInputsAtSafeExit()
}

func (w *Window) sendKey(ev KeyEvent) {
	if !w.isVisibleActive() {
		return
	}
	canon, ok := canonicalizeKeyInput(ev)
	if !ok {
		return
	}
	r := &w.input
	if !r.canAcceptSyncInput() {
		r.enqueuePendingInput(pendingInput{kind: inputKindKey, key: canon})
		return
	}
	if deferred := w.dispatchKeySync(canon); deferred {
		return
	}
	w.drainPendingInputsAtSafeExit()
}

func (r *inputRouter) clearPendingInputsSlice() {
	if len(r.queue.events) > 0 {
		clear(r.queue.events)
		r.queue.events = r.queue.events[:0]
	}
	r.queue.head = 0
}

func (r *inputRouter) triggerPendingOverflow() {
	r.clearPendingInputsSlice()
	r.queue.overflow = true
	if r.dispatchDepth > 0 {
		r.activeAborted = true
	}
	r.wakeIfNeeded(true)
}

var contextMenuSlotButtons = [2]PointerButtons{
	0: PointerButtonsPrimary,
	1: PointerButtonsSecondary,
}

func crossesOutToIn(anchorPos, tailPos, nextPos Point) bool {
	return distSq(anchorPos, tailPos) >= defaultDragThresholdSq &&
		distSq(anchorPos, nextPos) < defaultDragThresholdSq
}

// anchorNeedsWitness applies to unconditional position-cancel anchors (such as
// secondary-press / context-menu pending state or non-primary buttons), where any
// prior out-of-threshold PointerMove in the queue already guarantees cancellation.
func (r *inputRouter) anchorNeedsWitness(anchorPos Point, fromIdx, tailIdx int, id PointerID, typ PointerType, tailPos, nextPos Point) bool {
	if !crossesOutToIn(anchorPos, tailPos, nextPos) {
		return false
	}
	for i := tailIdx - 1; i >= fromIdx; i-- {
		q := r.queue.events[i]
		if q.kind == inputKindPointer && q.pointer.Phase == PointerMove &&
			q.pointer.PointerID == id && q.pointer.Type == typ &&
			distSq(anchorPos, q.pointer.Position) >= defaultDragThresholdSq {
			return false
		}
	}
	return true
}

// buttonAnchorNeedsWitness distinguishes primary-button anchors (which can initiate
// conditional dragPending where an earlier out-of-threshold move might be consumed
// by a child without starting a drag) from non-primary unconditional cancel anchors.
func (r *inputRouter) buttonAnchorNeedsWitness(btn PointerButton, anchorPos Point, fromIdx, tailIdx int, id PointerID, typ PointerType, tailPos, nextPos Point) bool {
	if btn == PointerButtonPrimary {
		return crossesOutToIn(anchorPos, tailPos, nextPos)
	}
	return r.anchorNeedsWitness(anchorPos, fromIdx, tailIdx, id, typ, tailPos, nextPos)
}

func (r *inputRouter) secondaryPendingNeedsWitness(sess *pointerSession, closedButtons PointerButtons, tailIdx int, tailPos, nextPos Point) bool {
	for slot := range sess.secondary.pending {
		p := sess.secondary.pending[slot]
		if !p.active || closedButtons&contextMenuSlotButtons[slot] != 0 {
			continue
		}
		if r.anchorNeedsWitness(p.startPos, r.queue.head, tailIdx, sess.id, sess.typ, tailPos, nextPos) {
			return true
		}
	}
	return false
}

func (r *inputRouter) preQueueAnchorsNeedWitness(id PointerID, typ PointerType, closedButtons PointerButtons, tailIdx int, tailPos, nextPos Point) bool {
	if r.activeDownAnchor.valid && r.activeDownAnchor.pointerID == id && r.activeDownAnchor.typ == typ {
		if mask, ok := r.activeDownAnchor.button.Mask(); ok && closedButtons&mask == 0 &&
			r.buttonAnchorNeedsWitness(r.activeDownAnchor.button, r.activeDownAnchor.pos, r.queue.head, tailIdx, id, typ, tailPos, nextPos) {
			return true
		}
	}
	sessIdx := r.findSessionIdx(id, typ)
	if sessIdx < 0 {
		return false
	}
	sess := &r.pointers[sessIdx]
	if sess.drag.state == dragPending && closedButtons&PointerButtonsPrimary == 0 &&
		crossesOutToIn(sess.drag.startPos, tailPos, nextPos) {
		return true
	}
	return r.secondaryPendingNeedsWitness(sess, closedButtons, tailIdx, tailPos, nextPos)
}

func (r *inputRouter) tryCoalesceTrailingPointerMove(ev pendingInput) bool {
	if ev.kind != inputKindPointer || ev.pointer.Phase != PointerMove || !r.hasPendingInputs() {
		return false
	}
	tailIdx := len(r.queue.events) - 1
	tail := &r.queue.events[tailIdx]
	if tail.kind != inputKindPointer || tail.pointer.Phase != PointerMove {
		return false
	}
	a, b := tail.pointer, ev.pointer
	if a.PointerID != b.PointerID || a.Type != b.Type || a.Modifiers != b.Modifiers || a.Eraser != b.Eraser {
		return false
	}
	id, typ := b.PointerID, b.Type
	tailPos, nextPos := a.Position, b.Position

	var closedButtons PointerButtons
	fullCanceled := false
	for i := tailIdx - 1; i >= r.queue.head && !fullCanceled; i-- {
		q := r.queue.events[i]
		if q.kind != inputKindPointer || q.pointer.PointerID != id || q.pointer.Type != typ {
			continue
		}
		pe := q.pointer
		switch pe.Phase {
		case PointerUp:
			if mask, ok := pe.Button.Mask(); ok {
				closedButtons |= mask
			}
		case PointerCancel:
			if pe.Button == PointerButtonNone {
				fullCanceled = true
			} else if mask, ok := pe.Button.Mask(); ok {
				closedButtons |= mask
			}
		case PointerDown:
			if mask, ok := pe.Button.Mask(); ok && closedButtons&mask == 0 &&
				r.buttonAnchorNeedsWitness(pe.Button, pe.Position, i+1, tailIdx, id, typ, tailPos, nextPos) {
				return false
			}
		default: // PointerMove, PointerEnter, PointerLeave never close threshold anchors.
		}
	}

	if !fullCanceled && r.preQueueAnchorsNeedWitness(id, typ, closedButtons, tailIdx, tailPos, nextPos) {
		return false
	}
	*tail = ev
	return true
}

func (r *inputRouter) enqueuePendingInput(ev pendingInput) {
	if r.queue.overflow {
		return
	}
	if r.tryCoalesceTrailingPointerMove(ev) {
		return
	}
	if len(r.queue.events)-r.queue.head >= maxPendingInputsCap {
		r.triggerPendingOverflow()
		return
	}
	r.queue.events = append(r.queue.events, ev)
	r.wakeIfNeeded(true)
}

func (r *inputRouter) pushFrontPendingInput(ev pendingInput) {
	if len(r.queue.events)-r.queue.head >= maxPendingInputsCap {
		r.triggerPendingOverflow()
		return
	}
	if r.queue.head > 0 {
		r.queue.head--
		r.queue.events[r.queue.head] = ev
	} else {
		r.queue.events = slices.Insert(r.queue.events, 0, ev)
	}
	r.wakeIfNeeded(true)
}

func (r *inputRouter) discardPendingInputsOnExit() {
	if r.queue.overflow {
		r.queue.overflow = false
		r.queue.diagnostics = append(r.queue.diagnostics, errPendingInputQueueOverflow)
	}
	r.clearPendingInputsSlice()
}

func (w *Window) drainPendingInputsAtSafeExit() {
	if w == nil || !w.input.canDrainPendingInputs() {
		return
	}
	if w.pipeline.lifecycle.hasPostEvents() {
		w.input.wakeIfNeeded(true)
		return
	}
	r := &w.input
	r.queue.draining = true
	completed := false
	defer func() {
		r.queue.draining = false
		if w.closed {
			r.discardPendingInputsOnExit()
			if w.app != nil {
				if completed {
					w.app.flushDirtyCursors()
				} else {
					w.app.wakeWindowsWithPendingSideEffectsSafe()
				}
			}
			return
		}
		if r.queue.head > 0 {
			rem := copy(r.queue.events, r.queue.events[r.queue.head:])
			clear(r.queue.events[rem:])
			r.queue.events = r.queue.events[:rem]
			r.queue.head = 0
		}
		if completed {
			if w.app != nil {
				w.app.flushDirtyCursors()
			}
			w.wakeIfNeedsNextFrame()
			return
		}
		wakeOnUnwindSafe(w, w.app, true)
	}()
	for drained := 0; drained < maxPendingInputsPerTurn; {
		if r.queue.overflow {
			r.queue.overflow = false
			r.queue.diagnostics = append(r.queue.diagnostics, errPendingInputQueueOverflow)
			r.clearPendingInputsSlice()
			r.retireAll(deliveryNotify)
			w.flushPostEventsIfSafe()
			completed = true
			return
		}
		if r.queue.head >= len(r.queue.events) {
			break
		}
		ev := r.queue.events[r.queue.head]
		r.queue.events[r.queue.head] = pendingInput{}
		r.queue.head++
		if w.hidden {
			if ev.kind == inputKindPointer && r.hasRetainedButtons() {
				r.consumeRetainedRelease(ev.pointer)
				drained++
			}
			continue
		}
		var deferred bool
		switch ev.kind {
		case inputKindPointer:
			deferred = w.dispatchPointerSync(ev.pointer)
		case inputKindKey:
			deferred = w.dispatchKeySync(ev.key)
		case inputKindText:
			deferred = w.dispatchTextSync(ev.text)
		case inputKindSemantic:
			_, deferred = w.dispatchSemanticSync(ev.semantic)
		case inputKindWheel:
			deferred = w.dispatchWheelSync(ev.wheel)
		case inputKindPaste:
			deferred = w.dispatchPasteSync(ev.paste)
		case inputKindAsyncPaste:
			deferred = w.dispatchAsyncPasteSync(ev.asyncPaste)
		default:
			continue
		}
		if deferred {
			break
		}
		drained++
		if w.pipeline.lifecycle.hasPostEvents() || !w.isLiveActive() {
			break
		}
	}
	completed = true
}

func (w *Window) prepareDiscreteInput(in pendingInput) bool {
	r := &w.input
	r.flush = discreteFlushState{
		phase:       flushDraining,
		triggerKind: in.kind,
	}
	if in.kind == inputKindPointer {
		r.flush.triggerID = in.pointer.PointerID
		r.flush.triggerType = in.pointer.Type
		r.flush.triggerBtn = in.pointer.Button
	}
	flushed := false
	completed := false
	defer func() {
		r.flush = discreteFlushState{}
		w.scroll.preInterruptTarget = 0
		if completed {
			if w.app != nil {
				w.app.flushOverflowStateWakes()
				w.app.flushDirtyCursors()
			}
			if flushed {
				w.wakeIfNeedsNextFrame()
			}
			return
		}
		wakeOnUnwindSafe(w, w.app, true)
	}()
	drainedPre := w.drainAppWork()
	if w.app != nil {
		w.app.flushOverflowStateWakes()
	}
	if !drainedPre || r.flush.aborted || r.queue.overflow || !w.isVisibleActive() {
		completed = true
		return false
	}
	if in.kind == inputKindPointer && in.pointer.Phase == PointerDown {
		r.preInterruptPresentedScrollbarScroll(in.pointer)
	}
	if !w.hasLogicalWorkForDiscreteFlush() {
		completed = true
		return true
	}
	flushed = true
	w.app.Batch(func() {
		r.flush.phase = flushRunning
		defer func() {
			r.flush.phase = flushDraining
			w.scroll.preInterruptTarget = 0
		}()
		w.pipeline.executeFramePipeline(w.app, true)
	})
	_ = w.drainAppWork()
	if w.app != nil {
		w.app.flushOverflowStateWakes()
	}
	aborted := r.flush.aborted || r.queue.overflow || !w.isVisibleActive()
	completed = true
	return !aborted
}

func (w *Window) hasLogicalWorkForDiscreteFlush() bool {
	p := w.pipeline
	t := p.tree
	r := &w.input
	root := t.rootNode()
	const fastLogicalDirty = dirtyReconcile | dirtyLayout | subDirtyLayout | dirtySummary | subDirtySummary
	if r.lastFlushedFullDirtySeq != t.fullDirtySeq ||
		t.ids.dirty ||
		t.editableNeedsResolve ||
		p.viewportChanged() ||
		w.hasPendingFocusSettlement() ||
		w.hasPendingLogicalScrollWork() ||
		t.rootSub.state == computedDirty ||
		(root != nil && root.dirty&fastLogicalDirty != 0) {
		return true
	}
	if t.rootSub.state == computedCheck && t.rootSub.needsRun(t.app) {
		return true
	}
	if root != nil && root.dirty&subDirtyReconcile != 0 {
		if resolveCheckOnlyDirtySubtree(t, root) {
			return true
		}
	}
	if root != nil && root.dirty&subDirtyOverlay != 0 {
		return resolveOverlayLogicalWork(t, root)
	}
	return false
}

func resolveOverlayLogicalWork(t *treeStore, n *RenderNode) bool {
	if n == nil || n.flags&flagDead != 0 {
		return false
	}
	if n.isOverlayHost() {
		return resolveSingleOverlayLogicalWork(t, n)
	}
	anyChildHasOverlayDirty := false
	for _, ch := range n.children {
		if ch == nil || ch.dirty&subDirtyOverlay == 0 {
			continue
		}
		if resolveOverlayLogicalWork(t, ch) {
			return true
		}
		if ch.dirty&subDirtyOverlay != 0 {
			anyChildHasOverlayDirty = true
		}
	}
	if !anyChildHasOverlayDirty {
		n.dirty &^= subDirtyOverlay
	}
	return false
}

func resolveSingleOverlayLogicalWork(t *treeStore, n *RenderNode) bool {
	ov := n.overlayCold()
	if ov == nil {
		n.dirty &^= subDirtyOverlay
		return false
	}
	phase := faultDismissPhaseOf(t, n)
	if phase.isPendingOrRetrying() {
		return true
	}
	if phase == faultDismissForced {
		if ov.faultBoundaryID.Valid() {
			if ov.ovDirty&ovDirtySpec != 0 || ov.state != overlayInactive || len(n.children) > 0 {
				return true
			}
		} else if ov.ovDirty&(ovDirtySpec|ovDirtyContent|ovDirtySubReconcile) != 0 || nodeBuildSubNeedsRunSafe(n, t.app) {
			return true
		}
		ov.ovDirty = 0
		ov.pendingInhMask = 0
		n.dirty &^= subDirtyOverlay
		return false
	}
	if ov.ovDirty&(ovDirtySpec|ovDirtyContent|ovDirtyLayout|ovDirtySummary) != 0 {
		return true
	}
	if nodeBuildSubNeedsRun(n, t.app) {
		return true
	}
	childHasOverlayDirty := false
	for _, ch := range overlayContentChildren(n) {
		if ch == nil {
			continue
		}
		if ch.dirty&(dirtyReconcile|subDirtyReconcile) != 0 && resolveCheckOnlyDirtySubtree(t, ch) {
			return true
		}
		if ch.dirty&subDirtyOverlay != 0 {
			if resolveOverlayLogicalWork(t, ch) {
				return true
			}
			childHasOverlayDirty = childHasOverlayDirty || ch.dirty&subDirtyOverlay != 0
		}
	}
	ov.ovDirty &^= ovDirtySubReconcile
	if ov.ovDirty&^ovDirtySemantics == 0 && ov.pendingInhMask == 0 && !childHasOverlayDirty {
		n.dirty &^= subDirtyOverlay
	}
	return false
}

func resolveCheckOnlyDirtySubtree(t *treeStore, n *RenderNode) bool {
	if n == nil || n.isOverlayHost() {
		return false
	}
	if n.kind == kindErrorBoundary {
		return true
	}
	if nodeBuildSubNeedsRun(n, t.app) {
		t.markDirty(n, dirtyReconcile)
		return true
	}
	for _, ch := range n.children {
		if ch == nil || ch.isOverlayHost() || ch.dirty&subDirtyReconcile == 0 {
			continue
		}
		if resolveCheckOnlyDirtySubtree(t, ch) {
			return true
		}
	}
	n.dirty &^= subDirtyReconcile
	return false
}

func (r *inputRouter) retireForFlushAbort() {
	r.flush.aborted = true
	r.discardPendingInputsOnExit()
	r.clearPreFrameSnapshots()

	var hBuf [nodeChainStackCap]NodeID
	oldHover := r.copyNodeChain(r.hoverChain, &hBuf)
	var flagTargets [nodeChainStackCap]NodeID
	flags := flagTargets[:0]
	for i := range r.pointers {
		s := &r.pointers[i]
		flags = appendUniqueID(flags, s.capture.targetID)
		if s.drag.state == dragActive {
			flags = appendUniqueID(flags, s.drag.targetID)
		}
		for b := range s.presses {
			flags = appendUniqueID(flags, s.presses[b].targetID)
		}
	}

	r.hoverChain = r.hoverChain[:0]
	r.resetHoverOwner()
	clear(r.hoverScratch)
	r.hoverScratch = r.hoverScratch[:0]
	r.lastClick = clickRecord{}
	r.escapeConsumedByOverlay = false
	r.resetCursorVisual()

	kept := 0
	for i := range r.pointers {
		s := &r.pointers[i]
		keep := s.downButtons
		if r.flush.triggerKind == inputKindPointer && s.id == r.flush.triggerID && s.typ == r.flush.triggerType {
			trigMask, _ := r.flush.triggerBtn.Mask()
			keep &^= trigMask
		}
		if keep == 0 {
			continue
		}
		r.pointers[kept] = pointerSession{
			id:              s.id,
			typ:             s.typ,
			primary:         s.primary,
			retainedButtons: keep,
		}
		kept++
	}
	clear(r.pointers[kept:])
	r.pointers = r.pointers[:kept]
	r.recomputePrimaryTouchActive()

	needWake := false
	t := r.tree()
	if r.retireScrollbarStateSilently(t) && !r.win.hidden {
		needWake = true
	}
	if t != nil {
		for _, id := range oldHover {
			if r.clearHoverFlag(id) {
				needWake = true
			}
		}
		for _, id := range flags {
			if r.syncInteractionFlags(id) {
				needWake = true
			}
		}
	}
	r.wakeIfNeeded(needWake)
}

func (r *inputRouter) consumeRetainedRelease(ev PointerEvent) {
	sessIdx := r.findSessionIdx(ev.PointerID, ev.Type)
	if sessIdx < 0 {
		return
	}
	if ev.Phase == PointerCancel && ev.Button == PointerButtonNone {
		r.pointers[sessIdx].retainedButtons = 0
	} else {
		mask, _ := ev.Button.Mask()
		r.pointers[sessIdx].retainedButtons &^= mask
	}
	if r.pointers[sessIdx].retainedButtons == 0 {
		r.removeSessionAt(sessIdx)
	}
}

func (r *inputRouter) clearRetainedAndPendingOnShow() {
	r.discardPendingInputsOnExit()
	if !r.hasRetainedButtons() {
		return
	}
	clear(r.pointers)
	r.pointers = r.pointers[:0]
	r.primaryTouchActive = false
}
