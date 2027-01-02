package core

import (
	"errors"
	"slices"

	"github.com/linuxsong/ambi/internal/platform"
)

const (
	maxPendingInputsCap     = 1024
	maxPendingInputsPerTurn = 64
	maxFocusSettleFlushes   = 4
)

type discreteFlushPhase uint8

const (
	flushIdle discreteFlushPhase = iota
	flushDraining
	flushRunning
)

type pendingInputKind uint8

const inputKindNone pendingInputKind = 0

const (
	inputKindPointer pendingInputKind = iota + 1
	inputKindKey
	inputKindText
	inputKindSemantic
	inputKindWheel
	inputKindPaste
	inputKindAsyncPaste
	inputKindIME
)

type pendingAsyncPaste struct {
	pasteContext
	text string
}

type pendingInput struct {
	kind         pendingInputKind
	metric       pendingInputMetric
	pointer      PointerEvent
	key          KeyEvent
	fallbackText string
	text         string
	semantic     semanticInput
	wheel        WheelEvent
	paste        platform.PasteData
	asyncPaste   *pendingAsyncPaste
	ime          *pendingIMEInput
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
		(w.pipeline.tree != nil && (len(w.pipeline.tree.observers.pendingVisRemoved) > 0 || w.pipeline.tree.hasPendingCommitEffects())) ||
		w.input.hasPendingWork() ||
		w.hasPendingFocusSettlement() ||
		w.hasPendingScrollWork() ||
		w.app.hasPendingOnErrors() ||
		w.hasDueOrPendingTimerWork() ||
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
		(w.pipeline.tree != nil && w.pipeline.tree.hasPendingCommitEffects()) ||
		w.input.hasPendingWork() ||
		w.app.hasPendingOnErrors() ||
		w.hasDueOrPendingTimerWork() ||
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

func (w *Window) isLiveBase() bool {
	return w != nil && !w.closed && w.app != nil && w.pipeline != nil && !w.app.isVerifyReadOnly() && !w.isBlockedByModalFilePanel()
}

func (w *Window) activeSatisfiesInputKind(kind pendingInputKind) bool {
	if w == nil {
		return false
	}
	if !w.headless && (kind == inputKindPointer || kind == inputKindWheel) {
		return true
	}
	return w.effectiveActive()
}

func (w *Window) isLiveActive() bool {
	return w.isLiveBase() && w.effectiveActive()
}

func (w *Window) isVisibleActive() bool {
	return w.isLiveActive() && !w.effectiveHidden()
}

// canAcceptPointerOrWheelInput reports whether w may accept pointer, wheel, or
// hover cursor updates (D4668 Q7=A): visible real windows accept pointer/wheel
// while unfocused; headless windows keep requiring active for existing test contracts.
func (w *Window) canAcceptPointerOrWheelInput() bool {
	return w.canAcceptInputKind(inputKindPointer)
}

func (w *Window) canAcceptPointerRetainedRelease() bool {
	return w.isLiveBase() && w.activeSatisfiesInputKind(inputKindPointer)
}

func (w *Window) canAcceptInputKind(kind pendingInputKind) bool {
	return w.isLiveBase() && !w.effectiveHidden() && w.activeSatisfiesInputKind(kind)
}

func (w *Window) isLiveForLogicalFlush(kind pendingInputKind, requireActive bool) bool {
	if !requireActive {
		return w.isLiveVisibleForExternalDrag()
	}
	return w.canAcceptInputKind(kind)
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
	return r.canAcceptSyncInputFor(inputKindNone)
}

func (r *inputRouter) canAcceptSyncInputFor(kind pendingInputKind) bool {
	return r.win.canAcceptInputKind(kind) &&
		r.isEngineIdleForInput() &&
		!r.hasPendingWork() &&
		!r.win.pipeline.lifecycle.hasPostEvents() &&
		!r.win.ime.sync.inPlatformSync
}

func (r *inputRouter) canAcceptSyncInputIgnoringHidden() bool {
	return r.win.canAcceptPointerRetainedRelease() &&
		r.isEngineIdleForInput() &&
		!r.hasPendingWork() &&
		!r.win.pipeline.lifecycle.hasPostEvents() &&
		!r.win.ime.sync.inPlatformSync
}

func (r *inputRouter) canDrainPendingInputs() bool {
	return r.win.canAcceptPointerRetainedRelease() &&
		r.isEngineIdleForInput() &&
		!r.win.ime.sync.inPlatformSync &&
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
	if !w.canAcceptPointerRetainedRelease() {
		return
	}
	canon, ok := canonicalizePointerInput(ev)
	if !ok {
		return
	}
	r := &w.input
	in := pendingInput{kind: inputKindPointer, pointer: canon}
	if w.effectiveHidden() {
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
	if !r.canAcceptSyncInputFor(inputKindPointer) {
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
	if w.app != nil {
		w.app.checkUIThread("Window.sendText")
	}
	if !w.isVisibleActive() {
		return
	}
	r := &w.input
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

func (w *Window) sendKey(ev KeyEvent) bool {
	return w.sendKeyWithFallback(ev, "", false)
}

func (w *Window) sendKeyWithFallback(ev KeyEvent, fallbackText string, textInputCandidate bool) bool {
	if !w.isVisibleActive() {
		return false
	}
	canon, ok := canonicalizeKeyInput(ev)
	if !ok {
		return false
	}
	r := &w.input
	if !r.canAcceptSyncInput() {
		fb := ""
		if textInputCandidate {
			fb = fallbackText
		}
		if !r.enqueuePendingInput(pendingInput{kind: inputKindKey, key: canon, fallbackText: fb}) {
			return false
		}
		return textInputCandidate
	}
	consumed, deferred, enqueued := w.dispatchKeySync(canon, fallbackText, textInputCandidate, false)
	if deferred {
		if !enqueued {
			return false
		}
		return textInputCandidate
	}
	w.drainPendingInputsAtSafeExit()
	return consumed
}

func (r *inputRouter) clearPendingInputsSlice() {
	if len(r.queue.events) > 0 {
		if r.win != nil {
			for i := r.queue.head; i < len(r.queue.events); i++ {
				r.win.metricDiscardQueuedInput(r.queue.events[i].metric)
			}
		}
		clear(r.queue.events)
		r.queue.events = r.queue.events[:0]
	}
	r.queue.head = 0
}

func (r *inputRouter) triggerPendingOverflow() {
	r.clearPendingInputsSlice()
	r.queue.overflow = true
	r.markDispatchAborted()
	r.wakeIfNeeded(true)
}

// tryCoalesceTrailingPointerMove performs O(1) tail coalescing for consecutive
// PointerMove events that share the same discrete stream key (PointerID, Type,
// Modifiers, Eraser) without crossing any discrete or non-pointer input boundary.
func (r *inputRouter) tryCoalesceTrailingPointerMove(ev pendingInput) bool {
	if ev.kind != inputKindPointer || ev.pointer.Phase != PointerMove || !r.hasPendingInputs() {
		return false
	}
	tail := &r.queue.events[len(r.queue.events)-1]
	if tail.kind != inputKindPointer || tail.pointer.Phase != PointerMove {
		return false
	}
	a, b := tail.pointer, ev.pointer
	if a.PointerID != b.PointerID || a.Type != b.Type || a.Modifiers != b.Modifiers || a.Eraser != b.Eraser {
		return false
	}
	ev.metric = mergePendingInputMetric(tail.metric, ev.metric)
	*tail = ev
	return true
}

func (r *inputRouter) enqueuePendingInput(ev pendingInput) bool {
	if r.win != nil {
		ev.metric = r.win.metricTakeCurForQueue(ev.kind, ev.metric)
	}
	if r.queue.overflow {
		if r.win != nil {
			r.win.metricDiscardQueuedInput(ev.metric)
		}
		return false
	}
	if r.tryCoalesceTrailingPointerMove(ev) {
		return true
	}
	if len(r.queue.events)-r.queue.head >= maxPendingInputsCap {
		r.triggerPendingOverflow()
		if r.win != nil {
			r.win.metricDiscardQueuedInput(ev.metric)
		}
		return false
	}
	r.queue.events = append(r.queue.events, ev)
	r.wakeIfNeeded(true)
	return true
}

func (r *inputRouter) pushFrontPendingInput(ev pendingInput) bool {
	if r.win != nil {
		ev.metric = r.win.metricTakeCurForQueue(ev.kind, ev.metric)
	}
	if r.queue.overflow {
		if r.win != nil {
			r.win.metricDiscardQueuedInput(ev.metric)
		}
		return false
	}
	if len(r.queue.events)-r.queue.head >= maxPendingInputsCap {
		r.triggerPendingOverflow()
		if r.win != nil {
			r.win.metricDiscardQueuedInput(ev.metric)
		}
		return false
	}
	if r.queue.head > 0 {
		r.queue.head--
		r.queue.events[r.queue.head] = ev
	} else {
		r.queue.events = slices.Insert(r.queue.events, 0, ev)
	}
	r.wakeIfNeeded(true)
	return true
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
	tok := pushActiveUIApp(w.app)
	defer popActiveUIApp(tok)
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
			r.retireExternalDrag(w.externalDragRetireDelivery())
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
		if w.effectiveHidden() {
			if ev.kind == inputKindPointer && r.hasRetainedButtons() {
				r.consumeRetainedRelease(ev.pointer)
				drained++
			}
			w.metricDiscardQueuedInput(ev.metric)
			continue
		}
		if !w.canAcceptInputKind(ev.kind) {
			w.metricDiscardQueuedInput(ev.metric)
			continue
		}
		deferred, valid := w.dispatchQueuedPendingInput(ev)
		if !valid {
			continue
		}
		if deferred {
			break
		}
		drained++
		if w.shouldDeferDiscreteInput() || !w.canAcceptPointerRetainedRelease() {
			break
		}
	}
	completed = true
}

func (w *Window) dispatchQueuedPendingInput(ev pendingInput) (deferred bool, valid bool) {
	saved := w.metricResumeQueuedInput(ev.kind, ev.metric)
	completed := false
	defer func() { w.metricInputEnd(saved, completed) }()
	switch ev.kind {
	case inputKindPointer:
		deferred = w.dispatchPointerSync(ev.pointer)
	case inputKindKey:
		_, deferred, _ = w.dispatchKeySync(ev.key, ev.fallbackText, ev.fallbackText != "", true)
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
	case inputKindIME:
		deferred = w.dispatchPendingIMEInput(ev.ime)
	default:
		completed = true
		return false, false
	}
	completed = true
	return deferred, true
}

func (w *Window) prepareDiscreteInput(in pendingInput) bool {
	return w.prepareLogicalFlush(in, true)
}

// shouldDeferDiscreteInput reports whether a prepared input must go back to the
// queue head for the next frame: post-commit callbacks are still queued, or
// focus is still moving after prepareLogicalFlush spent its settlement passes.
func (w *Window) shouldDeferDiscreteInput() bool {
	return w.pipeline.lifecycle.hasPostEvents() || w.hasPendingFocusSettlement()
}

func (w *Window) prepareLogicalFlush(in pendingInput, requireActive bool) (ready bool) {
	tok := w.metricSuspendPendingInputForPreflush()
	defer func() { w.metricFinishPreflushInput(tok, ready) }()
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
	if !drainedPre || r.flush.aborted || r.queue.overflow || !w.isLiveForLogicalFlush(in.kind, requireActive) {
		completed = true
		return false
	}
	if in.kind == inputKindPointer && in.pointer.Phase == PointerDown {
		r.preInterruptPresentedScrollbarScroll(in.pointer)
	}
	if !w.hasLogicalWorkForDiscreteFlush() {
		if !w.pipeline.hasDrainableCommitEffects() {
			completed = true
			return true
		}
		flushed = true
		if w.pipeline.shouldVerifyIncremental() && !w.pipeline.needsAnimationFrame() {
			if !w.pipeline.hasFrameWork() {
				w.pipeline.runIdleOracleCheckWithSkipPaint(false)
			} else if w.pipeline.render.visualStale && !w.pipeline.hasNonVisualFrameWork() {
				w.pipeline.runIdleOracleCheckWithSkipPaint(true)
			}
		}
		w.app.Batch(func() {
			phaseTok := w.app.enterPhase(phaseDraining)
			drainDone := false
			defer func() {
				phaseTok.leave(drainDone)
			}()
			baseCx := w.pipeline.tree.baseCx()
			baseCx.now = w.currentNow()
			w.pipeline.tree.drainTreeCommitEffects(baseCx)
			drainDone = true
		})
		_ = w.drainAppWork()
		if w.app != nil {
			w.app.flushOverflowStateWakes()
		}
		if r.flush.aborted || r.queue.overflow || !w.isLiveForLogicalFlush(in.kind, requireActive) {
			completed = true
			return false
		}
		if !w.hasLogicalWorkForDiscreteFlush() {
			completed = true
			return true
		}
	}
	flushed = true
	aborted := false
	// Effects drained after a pass may move focus again; settle it before the
	// input is admitted so it never reaches the node being left. Focus still
	// moving after the last pass leaves the input to shouldDeferDiscreteInput.
	for range maxFocusSettleFlushes {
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
		aborted = r.flush.aborted || r.queue.overflow || !w.isLiveForLogicalFlush(in.kind, requireActive)
		if aborted || !w.hasPendingFocusSettlement() {
			break
		}
	}
	completed = true
	if !aborted && w.hasPendingFocusSettlement() {
		w.wakeIfNeedsNextFrame()
	}
	return !aborted
}

func (w *Window) hasLogicalWorkForDiscreteFlush() bool {
	p := w.pipeline
	t := p.tree
	r := &w.input
	root := t.rootNode()
	const fastLogicalDirty = dirtyReconcile | dirtyLayout | subDirtyLayout | dirtySummary | subDirtySummary | dirtyPostLayout
	if r.lastFlushedFullDirtySeq != t.fullDirtySeq ||
		t.ids.dirty ||
		t.editableNeedsResolve ||
		t.imeNeedsResolve ||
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
	if root != nil && root.dirty&subDirtyPostLayout != 0 {
		if resolvePostLayoutLogicalWork(t, root) {
			return true
		}
	}
	if root != nil && root.dirty&subDirtyOverlay != 0 {
		return resolveOverlayLogicalWork(t, root)
	}
	return false
}

func resolveOverlayLogicalWork(t *treeStore, n *RenderNode) bool {
	return resolveOverlayLogicalWorkScoped(t, n, false)
}

func resolveOverlayLogicalWorkScoped(t *treeStore, n *RenderNode, underBoundary bool) bool {
	if n == nil || n.flags&flagDead != 0 {
		return false
	}
	if n.kind == kindErrorBoundary {
		underBoundary = true
	}
	if n.isOverlayHost() {
		return resolveSingleOverlayLogicalWorkScoped(t, n, underBoundary)
	}
	anyChildHasOverlayDirty := false
	for _, ch := range n.children {
		if ch == nil || ch.dirty&subDirtyOverlay == 0 {
			continue
		}
		if resolveOverlayLogicalWorkScoped(t, ch, underBoundary) {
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

func overlayHasUnverifiedCheckWork(n *RenderNode, ov *overlayCold) bool {
	if n.cold != nil && n.cold.buildSub != nil && n.cold.buildSub.state != computedClean {
		return true
	}
	if ov.ovDirty&(ovDirtySubReconcile|ovDirtyPostLayout) != 0 {
		return true
	}
	for _, ch := range overlayContentChildren(n) {
		if ch != nil && ch.dirty&(dirtyReconcile|subDirtyReconcile|dirtyPostLayout|subDirtyPostLayout) != 0 {
			return true
		}
	}
	return false
}

func resolveSingleOverlayLogicalWork(t *treeStore, n *RenderNode) bool {
	return resolveSingleOverlayLogicalWorkScoped(t, n, false)
}

func resolveSingleOverlayLogicalWorkScoped(t *treeStore, n *RenderNode, underBoundary bool) bool {
	ov := n.overlayCold()
	if ov == nil {
		n.dirty &^= subDirtyOverlay
		return false
	}
	phase := faultDismissPhaseOf(n)
	if phase.isPendingOrRetrying() {
		return true
	}
	if phase == faultDismissForced {
		if ov.ovDirty&(ovDirtySpec|ovDirtyContent|ovDirtySubReconcile|ovDirtyPostLayout) != 0 || nodeBuildSubNeedsRunSafe(n, t.app) {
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
	if underBoundary && overlayHasUnverifiedCheckWork(n, ov) {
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
		if ch.dirty&(dirtyPostLayout|subDirtyPostLayout) != 0 && resolvePostLayoutLogicalWork(t, ch) {
			return true
		}
		if ch.dirty&subDirtyOverlay != 0 {
			if resolveOverlayLogicalWorkScoped(t, ch, underBoundary) {
				return true
			}
			childHasOverlayDirty = childHasOverlayDirty || ch.dirty&subDirtyOverlay != 0
		}
	}
	ov.ovDirty &^= ovDirtySubReconcile | ovDirtyPostLayout
	if ov.ovDirty&^ovDirtySemantics == 0 && ov.pendingInhMask == 0 && !childHasOverlayDirty {
		n.dirty &^= subDirtyOverlay
	}
	return false
}

func ensureVirtualScrollSubDirtyFloor(n *RenderNode) {
	if n != nil && n.kind == kindVirtualScroll && n.dirty&subDirtyPostLayout != 0 {
		if vc := n.virtualCold(); vc != nil && vc.vsDirty == 0 {
			vc.vsDirty = vsDirtyStyleLayout
		}
	}
}

func clearVirtualScrollBuildDirty(n *RenderNode) {
	if n != nil && n.kind == kindVirtualScroll && n.dirty&dirtyPostLayout == 0 {
		if vc := n.virtualCold(); vc != nil {
			vc.vsDirty &^= vsDirtyBuild
		}
	}
}

func resolvePostLayoutLogicalWork(t *treeStore, n *RenderNode) bool {
	if n == nil || n.flags&flagDead != 0 || n.isOverlayHost() {
		return false
	}
	if n.kind == kindErrorBoundary || n.dirty&dirtyPostLayout != 0 {
		return true
	}
	clearedVSBuild := false
	if n.kind == kindVirtualScroll {
		if resolveVirtualScrollRowsLogicalWork(t, n) {
			return true
		}
		clearedVSBuild = true
	}
	anyChildStillDirty := false
	for _, ch := range n.children {
		if ch == nil || ch.flags&flagDead != 0 || ch.isOverlayHost() {
			continue
		}
		if ch.dirty&(dirtyPostLayout|subDirtyPostLayout) == 0 {
			continue
		}
		if resolvePostLayoutLogicalWork(t, ch) {
			if clearedVSBuild {
				clearVirtualScrollBuildDirty(n)
			}
			ensureVirtualScrollSubDirtyFloor(n)
			return true
		}
		if ch.dirty&(dirtyPostLayout|subDirtyPostLayout) != 0 {
			anyChildStillDirty = true
		}
	}
	if anyChildStillDirty {
		if clearedVSBuild {
			clearVirtualScrollBuildDirty(n)
		}
		ensureVirtualScrollSubDirtyFloor(n)
		return false
	}
	if clearedVSBuild {
		clearVirtualScrollBuildDirty(n)
	}
	clearVirtualScrollPostLayoutBits(n, subDirtyPostLayout)
	return false
}

func resolveVirtualScrollRowsLogicalWork(t *treeStore, vsNode *RenderNode) bool {
	vc := vsNode.virtualCold()
	if vc == nil {
		return false
	}
	for i := range vc.mountedRows {
		entry := vc.mountedRows[i]
		if entry.rowSub != nil && entry.rowSub.needsRun(t.app) {
			t.markVirtualScrollDirty(vsNode, 0, vsDirtyBuild)
			return true
		}
		rowNode := t.arena.resolve(entry.nodeID)
		if rowNode != nil && rowNode.flags&flagDead == 0 && rowNode.dirty&(dirtyReconcile|subDirtyReconcile) != 0 {
			if resolveCheckOnlyDirtySubtree(t, rowNode) {
				t.markVirtualScrollDirty(vsNode, 0, vsDirtyBuild)
				return true
			}
		}
	}
	return false
}

func resolveCheckOnlyDirtySubtree(t *treeStore, n *RenderNode) bool {
	if n == nil || n.isDeferredReconcileHost() {
		return false
	}
	if n.kind == kindErrorBoundary || n.dirty&dirtyReconcile != 0 {
		return true
	}
	if nodeBuildSubNeedsRun(n, t.app) {
		t.markDirty(n, dirtyReconcile)
		return true
	}
	for _, ch := range n.children {
		if ch == nil || ch.isDeferredReconcileHost() || ch.dirty&(dirtyReconcile|subDirtyReconcile) == 0 {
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
	r.extOutPending = externalDragOutPending{}
	extNeedWake := r.retireExternalDragNoWake(deliveryNotify, true)
	r.clearPreFrameSnapshots()

	var hBuf [nodeChainStackCap]NodeID
	oldHover := r.copyNodeChain(r.hoverChain, &hBuf)
	var flagTargets [nodeChainStackCap]NodeID
	flags := flagTargets[:0]
	for i := range r.pointers {
		s := &r.pointers[i]
		if s.capture.isExplicit() {
			flags = appendUniqueID(flags, s.capture.targetID)
		}
		if s.drag.state == dragActive {
			flags = appendUniqueID(flags, s.drag.targetID)
		}
		for b := range s.presses {
			flags = appendUniqueID(flags, s.presses[b].targetID)
		}
		r.clearSessionCapture(s, captureClearFlushAbort)
		clearSessionPendingReadOnlyLinkForButton(s, PointerButtonNone)
	}

	r.hoverChain = r.hoverChain[:0]
	r.resetHoverOwner()
	clear(r.hoverScratch)
	r.hoverScratch = r.hoverScratch[:0]
	r.lastClick = clickRecord{}
	r.resetEditableInteraction()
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
		r.nextPointerSessionGen++
		r.pointers[kept] = pointerSession{
			id:              s.id,
			typ:             s.typ,
			primary:         s.primary,
			gen:             r.nextPointerSessionGen,
			retainedButtons: keep,
		}
		kept++
	}
	clear(r.pointers[kept:])
	r.pointers = r.pointers[:kept]
	r.recomputePrimaryTouchActive()

	needWake := extNeedWake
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
