package ui

import (
	"fmt"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
)

const (
	// maxPendingInputsPerTurn caps synchronous FIFO replay per safe-exit turn so
	// unbounded self-injected input cascades yield cleanly back to the UI loop.
	maxPendingInputsPerTurn = 64
	// maxPendingInputsCap bounds total deferred inputs; exceeding it cancels the
	// active input stream and drains pending resources explicitly.
	maxPendingInputsCap = 1024
)

type inputExitPhase uint8

const (
	inputExitIdle inputExitPhase = iota
	inputExitSafeExit
	inputExitReplaying
)

type pendingInputKind uint8

const (
	pendingInputPointer pendingInputKind = iota + 1
	pendingInputPointerCancel
	pendingInputScroll
	pendingInputText
	pendingInputPreedit
	pendingInputReplaceText
	pendingInputSelectText
	pendingInputExternalDragLeave
)

type pendingInput struct {
	kind      pendingInputKind
	hideGen   uint64
	pointer   platform.PointerEvent
	scroll    platform.ScrollEvent
	text      string
	targetID  string
	editEpoch uint64
	start     int // byte offset or selection start (caret for preedit)
	end       int
	extLeave  *frozenDragLeave
}

type discreteFlushScope struct {
	armed       bool
	hideGen     uint64
	capture     string
	dnd         *dndState
	middlePress string
	scrollDrag  string
}

type nativeEditScope struct {
	entryDepth int
	armed      bool
}

func buttonBitMask(btn platform.PointerButton) uint8 {
	if btn < 7 {
		return 1 << uint8(btn)
	}
	return 1 << 7
}

func (w *windowRuntime) canAcceptSyncInput() bool {
	return w != nil &&
		!w.inInputDispatch() &&
		!w.inProduceFrame() &&
		!w.building &&
		w.commitPhase == phaseIdle &&
		w.inputExitPhase == inputExitIdle &&
		len(w.pendingInputs) == 0 &&
		!w.hasPrioritySafeExitInterrupt()
}

func (w *windowRuntime) shouldDeferIMEInput() bool {
	return w.inInternalOrPreCommit() ||
		w.inputExitPhase != inputExitIdle ||
		w.pendingInputContinueQueued ||
		(w.inFrameOrCommit() && len(w.pendingInputs) > 0)
}

func (w *windowRuntime) shouldDeferPreedit(s string) bool {
	return w.shouldDeferIMEInput() && w.committingCompositionDepth == 0 && !(w.settingTextInput && s == "")
}

func (w *windowRuntime) canAcceptSyncText() bool {
	if w.canAcceptSyncInput() {
		return true
	}
	if w.shouldDeferIMEInput() {
		return w.committingCompositionDepth > 0
	}
	return w.inNativeIMETransaction()
}

func (w *windowRuntime) pendingIMETarget() (string, uint64) {
	if w.focus == "" {
		return "", 0
	}
	if n := w.focusedNode(); n != nil && n.kind == kindTextField {
		if st := w.states[n.id]; st != nil && st.edit != nil {
			return n.id, st.edit.epoch
		}
	}
	return w.focus, 0
}

func (w *windowRuntime) canReplayPendingIME(item pendingInput) bool {
	if !w.canReplayPendingInput(item.hideGen) || item.targetID == "" {
		return false
	}
	n := w.focusedNode()
	if w.focus != item.targetID || n == nil {
		return false
	}
	if item.editEpoch != 0 {
		if n.kind != kindTextField {
			return false
		}
		st := w.states[n.id]
		return st != nil && st.edit != nil && st.edit.epoch == item.editEpoch
	}
	return true
}

func (w *windowRuntime) canEnqueuePendingInput() bool {
	return w != nil && !w.isClosingOrClosed() && !w.hidden && !w.frozenTrayPanel() && !w.isModalBlocked()
}

func (w *windowRuntime) canRunSafeExitStep() bool {
	return !w.closed && !w.inProduceFrame() && !w.building && w.commitPhase == phaseIdle
}

func (w *windowRuntime) canReplayPendingInput(hideGen uint64) bool {
	return w.presented != nil && !w.hidden && !w.frozenTrayPanel() && hideGen == w.hideGeneration && !w.isModalBlocked()
}

func (w *windowRuntime) hasPrioritySafeExitInterrupt() bool {
	if w == nil {
		return false
	}
	if w.pendingModalDismiss || w.hasPendingModalSync() || w.hasPendingHeadlessActivation() || w.needsModalGateSync() {
		return true
	}
	if p := w.trayPanel; p != nil && !p.destroyed {
		if p.pendingClose != nil || p.showPhase == trayShowPendingOpen || (p.showPhase == trayShowPendingRefit && p.open) {
			return true
		}
	}
	return false
}

func (w *windowRuntime) canDrainPendingInputsNow() bool {
	return w != nil &&
		!w.closed &&
		!w.inInputDispatch() &&
		!w.inProduceFrame() &&
		!w.building &&
		w.commitPhase == phaseIdle &&
		w.inputExitPhase == inputExitIdle
}

func (w *windowRuntime) inNativeIMETransaction() bool {
	return w != nil && (w.composing || w.committingCompositionDepth > 0 || w.nativeEditDepth > 0 || w.imeCommitPending)
}

func (w *windowRuntime) inputRevoked() bool {
	return w == nil || w.isClosingOrClosed() || w.hidden || w.frozenTrayPanel() || w.activeDispatchAborted || w.isModalBlocked()
}

func (w *windowRuntime) buttonCanceled(btn platform.PointerButton) bool {
	return w != nil && (w.activeCancelMask&buttonBitMask(btn) != 0)
}

func (w *windowRuntime) waiterGated() bool {
	if w == nil {
		return false
	}
	return w.inInputDispatch() ||
		w.isClosingOrClosed() ||
		w.inputExitPhase != inputExitIdle ||
		len(w.pendingInputs) > 0 ||
		w.hasPrioritySafeExitInterrupt() ||
		w.hasPendingFitHeight() ||
		w.app.modalBurstCapped() ||
		(w.trayPanel != nil && w.trayPanel.transitionDepth > 0)
}

func (w *windowRuntime) hasPendingFitHeight() bool {
	p := w.trayPanel
	if p == nil || p.destroyed || !p.opts.FitContent {
		return false
	}
	if p.showPhase == trayShowPendingOpen || p.showPhase == trayShowOpening || p.fitApplyingSize {
		return true
	}
	if p.open && p.showPhase == trayShowPendingRefit {
		return true
	}
	if p.open && !p.fitConstrained && !p.fitOscillationLocked &&
		w.presented != nil && w.presented.fitHeight > 0 &&
		absDiff(w.presented.fitHeight, w.height) > trayPanelFitHeightEpsilon {
		return true
	}
	return false
}

func (w *windowRuntime) enterNativeEdit() nativeEditScope {
	if w == nil {
		return nativeEditScope{}
	}
	w.nativeEditDepth++
	return nativeEditScope{entryDepth: w.nativeEditDepth, armed: true}
}

func (w *windowRuntime) abortNativeEdit(scope nativeEditScope) {
	if w == nil || !scope.armed || w.nativeEditDepth < scope.entryDepth {
		return
	}
	w.nativeEditDepth = scope.entryDepth - 1
	w.imeCommitPending = false
}

func (w *windowRuntime) finishNativeEdit(scope nativeEditScope) {
	if w == nil || !scope.armed || w.nativeEditDepth < scope.entryDepth {
		return
	}
	w.nativeEditDepth = scope.entryDepth - 1
}

func (w *windowRuntime) runCommitComposition(cc interface{ CommitComposition() }) {
	if w == nil || cc == nil {
		return
	}
	w.committingCompositionDepth++
	defer w.finishCommitComposition(w.committingCompositionDepth)
	cc.CommitComposition()
}

func (w *windowRuntime) finishCommitComposition(depth int) {
	if w != nil && w.committingCompositionDepth >= depth {
		w.committingCompositionDepth = depth - 1
	}
}

func (w *windowRuntime) captureDiscreteFlushScope() discreteFlushScope {
	return discreteFlushScope{
		armed:       true,
		hideGen:     w.hideGeneration,
		capture:     w.captureID(),
		dnd:         w.interact.dnd,
		middlePress: w.interact.middlePress,
		scrollDrag:  w.interact.scroll.id,
	}
}

func (w *windowRuntime) invalidatePendingInputsForHide() {
	if w == nil {
		return
	}
	w.hideGeneration++
	w.activeDispatchAborted = true
	w.imeCommitPending = false
	w.pendingModalDismiss = false
	w.dropNonExternalLeavePendingInputs()
}

func (w *windowRuntime) revokeActiveInputForModal() {
	if w == nil {
		return
	}
	w.activeDispatchAborted = true
	w.imeCommitPending = false
	w.dropNonExternalLeavePendingInputs()
}

func (w *windowRuntime) dropPendingInputs() {
	if w == nil || len(w.pendingInputs) == 0 {
		return
	}
	clear(w.pendingInputs)
	w.pendingInputs = nil
}

func (w *windowRuntime) dropNonExternalLeavePendingInputs() {
	if w == nil || len(w.pendingInputs) == 0 {
		return
	}
	keep := 0
	for i := range w.pendingInputs {
		if w.pendingInputs[i].kind == pendingInputExternalDragLeave {
			w.pendingInputs[keep] = w.pendingInputs[i]
			keep++
		}
	}
	if keep == 0 {
		w.dropPendingInputs()
		return
	}
	clear(w.pendingInputs[keep:])
	w.pendingInputs = w.pendingInputs[:keep]
}

func (w *windowRuntime) popPendingInputHead() pendingInput {
	item := w.pendingInputs[0]
	n := len(w.pendingInputs) - 1
	if n == 0 {
		w.pendingInputs[0] = pendingInput{}
		w.pendingInputs = nil
		return item
	}
	copy(w.pendingInputs, w.pendingInputs[1:])
	w.pendingInputs[n] = pendingInput{}
	w.pendingInputs = w.pendingInputs[:n]
	return item
}

func (w *windowRuntime) enqueuePendingInput(item pendingInput, label string) {
	if w == nil || w.isClosingOrClosed() {
		return
	}
	if len(w.pendingInputs) >= maxPendingInputsCap {
		w.overflowPendingInputs(label)
		return
	}
	w.pendingInputs = append(w.pendingInputs, item)
}

func (w *windowRuntime) enqueuePendingPointer(e platform.PointerEvent) {
	if !w.canEnqueuePendingInput() {
		return
	}
	w.enqueuePendingInput(pendingInput{
		kind:    pendingInputPointer,
		hideGen: w.hideGeneration,
		pointer: e,
	}, "pointer input")
}

func (w *windowRuntime) enqueuePendingScroll(e platform.ScrollEvent) {
	if !w.canEnqueuePendingInput() {
		return
	}
	w.enqueuePendingInput(pendingInput{
		kind:    pendingInputScroll,
		hideGen: w.hideGeneration,
		scroll:  e,
	}, "scroll input")
}

func (w *windowRuntime) enqueuePendingText(s string) {
	if !w.canEnqueuePendingInput() {
		return
	}
	w.enqueuePendingInput(pendingInput{
		kind:    pendingInputText,
		hideGen: w.hideGeneration,
		text:    s,
	}, "text input")
}

func (w *windowRuntime) enqueuePendingPreedit(s string, caret int) {
	if !w.canEnqueuePendingInput() {
		return
	}
	targetID, editEpoch := w.pendingIMETarget()
	w.enqueuePendingInput(pendingInput{
		kind:      pendingInputPreedit,
		hideGen:   w.hideGeneration,
		text:      s,
		targetID:  targetID,
		editEpoch: editEpoch,
		start:     caret,
	}, "preedit input")
}

func (w *windowRuntime) enqueuePendingReplaceText(start, end int, s string) {
	if !w.canEnqueuePendingInput() {
		return
	}
	targetID, editEpoch := w.pendingIMETarget()
	w.enqueuePendingInput(pendingInput{
		kind:      pendingInputReplaceText,
		hideGen:   w.hideGeneration,
		text:      s,
		targetID:  targetID,
		editEpoch: editEpoch,
		start:     start,
		end:       end,
	}, "replace text input")
}

func (w *windowRuntime) enqueuePendingSelectText(start, end int) {
	if !w.canEnqueuePendingInput() {
		return
	}
	targetID, editEpoch := w.pendingIMETarget()
	w.enqueuePendingInput(pendingInput{
		kind:      pendingInputSelectText,
		hideGen:   w.hideGeneration,
		targetID:  targetID,
		editEpoch: editEpoch,
		start:     start,
		end:       end,
	}, "select text input")
}

func (w *windowRuntime) overflowPendingInputs(incoming string) {
	w.abortActiveInputForOverflow()
	w.dropPendingInputs()
	if !w.closed && w.app != nil {
		w.app.reportError(fmt.Errorf("ui: deferred input queue exceeded %d items on %s; canceled active stream", maxPendingInputsCap, incoming))
	}
}

func (w *windowRuntime) abortActiveInputForOverflow() {
	if w == nil {
		return
	}
	w.activeDispatchAborted = true
	w.activeCancelMask = 0xff
	w.imeCommitPending = false
	w.clearTitleBarGesture()
	w.interact.clearAllHostSessions()
	w.interact.middlePress = ""
	w.interact.normalUp = normalUpState{}
	w.interact.scroll = scrollbarDragState{}
	w.retireDragInternal(false, false)
	var plan teardownPlan
	w.retirePrimaryGestureInternal(&plan, false, false, true)
	w.cancelTextClickInternal()
	w.applyTeardownPaintOnly(&plan)
	if !w.closed {
		w.markDirty()
	}
}

func (w *windowRuntime) cancelPointerButton(btn platform.PointerButton) {
	if w == nil || w.isClosingOrClosed() {
		return
	}
	if btn == platform.PointerButtonNone {
		w.activeCancelMask = 0xff
		w.interact.primary.downButtons = 0
	} else {
		w.activeCancelMask |= buttonBitMask(btn)
		w.interact.primary.downButtons.clear(btn)
	}
	plan := w.retireButtonCaptureInternal(btn)
	w.applyTeardownPaintOnly(&plan)
}

func (w *windowRuntime) pointerCancelBusy(e platform.PointerEvent) {
	if w == nil || w.isClosingOrClosed() {
		return
	}
	w.cancelPointerButton(e.Button)
	if len(w.pendingInputs) > 0 {
		w.enqueuePendingInput(pendingInput{
			kind:    pendingInputPointerCancel,
			hideGen: w.hideGeneration,
			pointer: e,
		}, "pointer cancel")
	}
}

func (w *windowRuntime) pointerCancelBody(e platform.PointerEvent) {
	if w == nil || w.isClosingOrClosed() || w.presented == nil {
		return
	}
	w.interact.recordPointerEdge(e)
	prevCtx := w.interact.pushDiscreteInputCtx(e)
	defer w.interact.popDiscreteInputCtx(prevCtx)
	if (e.Button == platform.PointerButtonPrimary || e.Button == platform.PointerButtonNone) && w.titleBar != nil {
		w.titleBar.firstPress = time.Time{}
	}
	if e.Button == platform.PointerButtonNone {
		if w.interact.dnd != nil && !w.interact.dnd.external {
			w.endDrag(false)
		}
		plan := w.retireButtonCaptureInternal(platform.PointerButtonNone)
		w.applyTeardownPaintOnly(&plan)
		return
	}
	w.pointerUp(nil, Point{}, e, false)
}

func (w *windowRuntime) abortBusyExternalDragForSafeLeave() {
	if w == nil || w.interact.dnd == nil || !w.interact.dnd.external {
		return
	}
	d := w.interact.dnd
	var leave *frozenDragLeave
	if d.active && d.over != "" {
		leave = w.freezeDragLeave(d, d.over)
	}
	w.interact.dnd = nil
	if d.active {
		_ = w.clearDragOverState(d)
		d.scroll, d.velocity = "", 0
		w.markDirty()
	}
	if !w.isClosingOrClosed() && leave != nil {
		w.enqueuePendingInput(pendingInput{
			kind:     pendingInputExternalDragLeave,
			hideGen:  w.hideGeneration,
			extLeave: leave,
		}, "external drag leave")
	}
}

func (w *windowRuntime) flushAbortReleaseUp(scope discreteFlushScope, e platform.PointerEvent) {
	if w == nil || w.closed {
		return
	}
	if !scope.armed {
		w.pointerUp(nil, Point{}, e, false)
		return
	}
	sameHideGen := w.hideGeneration == scope.hideGen
	if scope.dnd != nil && !scope.dnd.external && w.interact.dnd == scope.dnd && e.Button == platform.PointerButtonPrimary {
		w.endDrag(false)
	}
	if !sameHideGen && !w.hidden {
		// Hide -> Activate started a fresh visible lifecycle; do not release new gestures.
		return
	}
	if _, _, _, matched := w.interact.matchHostUp(e.Button); matched {
		return
	}
	if e.Button == platform.PointerButtonSecondary {
		return
	}
	if e.Button == platform.PointerButtonPrimary && w.titleBar != nil && w.titleBar.moveArmed {
		if sameHideGen || w.hidden {
			w.titleBar.moveArmed = false
		}
		return
	}
	if e.Button == platform.PointerButtonMiddle {
		if sameHideGen || (w.hidden && w.interact.middlePress == scope.middlePress) {
			w.interact.middlePress = ""
		}
		return
	}
	if e.Button != platform.PointerButtonPrimary {
		return
	}
	w.interact.primary.gesture.suppressPress = false
	w.interact.primary.gesture.linkPressID = ""
	if w.interact.scroll.id != "" {
		if sameHideGen || (w.hidden && w.interact.scroll.id == scope.scrollDrag) {
			w.interact.scroll = scrollbarDragState{}
		}
		return
	}
	capID := w.captureID()
	if capID == "" {
		return
	}
	if !sameHideGen && (!w.hidden || capID != scope.capture) {
		return
	}
	var plan teardownPlan
	w.retirePrimaryGestureInternal(&plan, false, false, true)
	w.cancelTextClickInternal()
	w.applyTeardownPaintOnly(&plan)
}

func (w *windowRuntime) schedulePendingInputsContinuation() {
	if w == nil || w.closed || w.app == nil || w.pendingInputContinueQueued || len(w.pendingInputs) == 0 {
		return
	}
	w.pendingInputContinueQueued = true
	w.app.post(func() {
		w.continuePendingInputs()
	})
}

func (w *windowRuntime) continuePendingInputs() {
	if w == nil {
		return
	}
	w.pendingInputContinueQueued = false
	if w.closed {
		w.dropPendingInputs()
		return
	}
	if !w.canDrainPendingInputsNow() {
		return
	}
	w.runInputSafeExit()
}

func (w *windowRuntime) abortDrainPendingInputs(prevPhase inputExitPhase) {
	if w == nil || w.inputExitPhase != inputExitReplaying {
		return
	}
	w.inputExitPhase = prevPhase
	w.dropPendingInputs()
}

func (w *windowRuntime) drainPrioritySafeExitInterrupts() bool {
	if w == nil {
		return false
	}
	var scope modalBurstScope
	if w.app != nil {
		scope.enter(w.app)
	}
	completed := false
	defer func() {
		scope.exit(completed)
	}()
	ranAny := false
	for range 8 {
		progressed := false
		if w.canDrainModalQueueAtSafeExit() {
			if w.drainModalQueueAtSafeExit() {
				progressed = true
			}
			if w.app.modalBurstCapped() {
				completed = true
				return ranAny || progressed
			}
		}
		if p := w.trayPanel; p != nil && !p.destroyed && p.pendingClose != nil && w.canRunSafeExitStep() && w.canSettleTrayCloseNow() {
			before := p.pendingClose
			w.drainPendingTrayCloses()
			if p.pendingClose != before {
				progressed = true
			}
		}
		if p := w.trayPanel; p != nil && !p.destroyed && w.canRunSafeExitStep() && w.canSettleTrayCloseNow() {
			switch p.showPhase {
			case trayShowPendingOpen:
				anchor := p.fitAnchor
				p.showPhase = trayShowIdle
				p.openAtImpl(anchor, false)
				progressed = true
			case trayShowPendingRefit:
				if p.open {
					p.showPhase = trayShowIdle
					p.openAtImpl(p.fitAnchor, true)
					progressed = true
				} else {
					p.showPhase = trayShowIdle
					progressed = true
				}
			}
		}
		if w.canRunPendingModalDismiss() {
			w.pendingModalDismiss = false
			w.convergeModalDismiss()
			progressed = true
			if w.app.modalBurstCapped() {
				completed = true
				return true
			}
		}
		if progressed {
			ranAny = true
		}
		if w.app.modalBurstCapped() || !progressed {
			break
		}
	}
	completed = true
	return ranAny
}

func (w *windowRuntime) drainPendingInputsAtSafeExit(shouldStop func() bool) bool {
	if w == nil || w.inputExitPhase == inputExitReplaying {
		return false
	}
	prevPhase := w.inputExitPhase
	w.inputExitPhase = inputExitReplaying
	defer w.abortDrainPendingInputs(prevPhase)

	replayed := 0
	consumed := false
	for len(w.pendingInputs) > 0 {
		if w.isClosingOrClosed() {
			w.dropPendingInputs()
			consumed = true
			break
		}
		if w.inProduceFrame() || w.building || w.commitPhase != phaseIdle {
			break
		}
		if shouldStop != nil && shouldStop() {
			break
		}
		if replayed >= maxPendingInputsPerTurn {
			w.imeCommitPending = false
			w.schedulePendingInputsContinuation()
			break
		}
		item := w.popPendingInputHead()
		consumed = true
		if !w.replayPendingInput(item) {
			continue
		}
		replayed++
		w.drainPrioritySafeExitInterrupts()
		if shouldStop != nil && shouldStop() {
			break
		}
		if !w.closed && len(w.waiters) > 0 {
			w.resolveWaiters()
		}
	}
	w.inputExitPhase = prevPhase
	return consumed
}

func (w *windowRuntime) replayPendingInput(item pendingInput) bool {
	if w == nil || w.isClosingOrClosed() {
		return false
	}
	w.activeDispatchAborted = false
	w.activeCancelMask = 0
	switch item.kind {
	case pendingInputExternalDragLeave:
		if item.extLeave == nil {
			return false
		}
		scope := w.enterInputDispatch(false)
		defer w.abortInputDispatch(scope)
		w.dispatchFrozenDragLeave(item.extLeave)
		w.finishInputDispatch(scope)
		return true
	case pendingInputPointerCancel:
		if w.presented == nil || w.hidden || w.frozenTrayPanel() || item.hideGen != w.hideGeneration {
			return false
		}
		scope := w.enterInputDispatch(false)
		defer w.abortInputDispatch(scope)
		w.pointerCancelBody(item.pointer)
		w.finishInputDispatch(scope)
		return true
	case pendingInputPointer:
		if !w.canReplayPendingInput(item.hideGen) {
			return false
		}
		in := w.metricInputBegin(pointerInputDiscrete(item.pointer), item.pointer.Time)
		scope := w.enterInputDispatch(item.pointer.Phase == platform.PointerDown || item.pointer.Phase == platform.PointerUp)
		defer w.abortInputDispatch(scope)
		w.wakeVisual()
		w.pointerBody(item.pointer, true, item.hideGen)
		w.metricInputEnd(in)
		w.finishInputDispatch(scope)
		return true
	case pendingInputScroll:
		if w.wheelBlocked() || item.hideGen != w.hideGeneration {
			return false
		}
		in := w.metricInputBegin(false, item.scroll.Time)
		scope := w.enterInputDispatch(false)
		defer w.abortInputDispatch(scope)
		w.scrollEventBody(item.scroll)
		w.metricInputEnd(in)
		w.finishInputDispatch(scope)
		return true
	case pendingInputText:
		if !w.canReplayPendingInput(item.hideGen) {
			return false
		}
		in := w.metricTextInputBegin()
		scope := w.enterIMEInputDispatch()
		defer w.abortInputDispatch(scope)
		w.textInputBody(item.text)
		w.metricInputEnd(in)
		w.finishInputDispatch(scope)
		return true
	case pendingInputPreedit:
		if !w.canReplayPendingIME(item) {
			return false
		}
		in := w.metricTextInputBegin()
		scope := w.enterIMEInputDispatch()
		defer w.abortInputDispatch(scope)
		editScope := w.enterNativeEdit()
		defer w.abortNativeEdit(editScope)
		w.preeditInputBody(item.text, item.start)
		w.metricInputEnd(in)
		w.finishNativeEdit(editScope)
		w.finishInputDispatch(scope)
		return true
	case pendingInputReplaceText:
		if !w.canReplayPendingIME(item) {
			return false
		}
		in := w.metricTextInputBegin()
		scope := w.enterInputDispatch(false)
		defer w.abortInputDispatch(scope)
		editScope := w.enterNativeEdit()
		defer w.abortNativeEdit(editScope)
		w.replaceTextBody(item.start, item.end, item.text)
		w.metricInputEnd(in)
		w.finishNativeEdit(editScope)
		w.finishInputDispatch(scope)
		return true
	case pendingInputSelectText:
		if !w.canReplayPendingIME(item) {
			return false
		}
		in := w.metricTextInputBegin()
		scope := w.enterInputDispatch(false)
		defer w.abortInputDispatch(scope)
		editScope := w.enterNativeEdit()
		defer w.abortNativeEdit(editScope)
		w.selectTextBody(item.start, item.end)
		w.metricInputEnd(in)
		w.finishNativeEdit(editScope)
		w.finishInputDispatch(scope)
		return true
	}
	return false
}
