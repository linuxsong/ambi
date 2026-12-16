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

type pendingInputKind uint8

const (
	pendingInputPointer pendingInputKind = iota + 1
	pendingInputPointerCancel
	pendingInputScroll
	pendingInputText
	pendingInputExternalDragLeave
)

type pendingInput struct {
	kind         pendingInputKind
	hideGen      uint64
	pointer      platform.PointerEvent
	scroll       platform.ScrollEvent
	text         string
	extLeaveDnd  *dndState
	extLeavePrev string
}

type discreteFlushScope struct {
	armed       bool
	hideGen     uint64
	capture     string
	hostCapture string
	hostBtn     platform.MouseButton
	dnd         *dndState
	middlePress string
	scrollDrag  string
	titleArmed  bool
}

type nativeEditScope struct {
	entryDepth int
	armed      bool
}

func buttonBitMask(btn platform.MouseButton) uint8 {
	if btn < 7 {
		return 1 << uint8(btn)
	}
	return 1 << 7
}

func (w *windowRuntime) canAcceptSyncInput() bool {
	return w != nil &&
		!w.inInputDispatch() &&
		!w.producingFrame &&
		!w.building &&
		w.commitPhase == phaseIdle &&
		!w.runningInputSafeExit &&
		!w.drainingPendingInputs &&
		len(w.pendingInputs) == 0 &&
		!w.hasPrioritySafeExitInterrupt()
}

func (w *windowRuntime) hasPrioritySafeExitInterrupt() bool {
	if w == nil {
		return false
	}
	if w.pendingTrayClose || w.pendingModalDismiss {
		return true
	}
	if p := w.trayPanel; p != nil && !p.destroyed && (p.pendingOpen || (p.pendingRefit && p.open)) {
		return true
	}
	return false
}

func (w *windowRuntime) canDrainPendingInputsNow() bool {
	return w != nil &&
		!w.closed &&
		!w.inInputDispatch() &&
		!w.producingFrame &&
		!w.building &&
		w.commitPhase == phaseIdle &&
		!w.runningInputSafeExit &&
		!w.drainingPendingInputs
}

func (w *windowRuntime) inNativeIMETransaction() bool {
	return w != nil && (w.composing || w.committingCompositionDepth > 0 || w.nativeEditDepth > 0 || w.imeCommitPending)
}

func (w *windowRuntime) inputRevoked() bool {
	return w == nil || w.isClosingOrClosed() || w.hidden || w.frozenTrayPanel() || w.activeDispatchAborted || w.isModalBlocked()
}

func (w *windowRuntime) buttonCanceled(btn platform.MouseButton) bool {
	return w != nil && (w.activeCancelMask&buttonBitMask(btn) != 0)
}

func (w *windowRuntime) waiterGated() bool {
	if w == nil {
		return false
	}
	return w.inInputDispatch() ||
		w.drainingPendingInputs ||
		len(w.pendingInputs) > 0 ||
		w.runningInputSafeExit ||
		w.hasPrioritySafeExitInterrupt() ||
		w.hasPendingFitHeight()
}

func (w *windowRuntime) hasPendingFitHeight() bool {
	p := w.trayPanel
	if p == nil || p.destroyed || !p.opts.FitContent {
		return false
	}
	if p.pendingOpen || p.opening || p.fitApplyingSize {
		return true
	}
	if p.open && p.pendingRefit {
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
	var titleArmed bool
	if w.titleBar != nil {
		titleArmed = w.titleBar.moveArmed
	}
	return discreteFlushScope{
		armed:       true,
		hideGen:     w.hideGeneration,
		capture:     w.capture,
		hostCapture: w.hostCapture,
		hostBtn:     w.hostCaptureBtn,
		dnd:         w.dnd,
		middlePress: w.middlePress,
		scrollDrag:  w.scrollDrag,
		titleArmed:  titleArmed,
	}
}

func (w *windowRuntime) invalidatePendingInputsForHide() {
	if w == nil {
		return
	}
	w.hideGeneration++
	w.activeDispatchAborted = true
	w.imeCommitPending = false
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
	if w == nil || w.isClosingOrClosed() {
		return
	}
	if e.Kind == platform.PointerDown {
		w.imeCommitPending = false
	}
	w.enqueuePendingInput(pendingInput{
		kind:    pendingInputPointer,
		hideGen: w.hideGeneration,
		pointer: e,
	}, "pointer input")
}

func (w *windowRuntime) enqueuePendingScroll(e platform.ScrollEvent) {
	if w == nil || w.isClosingOrClosed() {
		return
	}
	w.enqueuePendingInput(pendingInput{
		kind:    pendingInputScroll,
		hideGen: w.hideGeneration,
		scroll:  e,
	}, "scroll input")
}

func (w *windowRuntime) enqueuePendingText(s string) {
	if w == nil || w.isClosingOrClosed() || w.hidden || w.frozenTrayPanel() || w.isModalBlocked() {
		return
	}
	w.enqueuePendingInput(pendingInput{
		kind:    pendingInputText,
		hideGen: w.hideGeneration,
		text:    s,
	}, "text input")
}

func (w *windowRuntime) overflowPendingInputs(incoming string) {
	w.clearDeferredSafeExitState()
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
	if w.titleBar != nil {
		w.titleBar.moveArmed = false
		w.titleBar.firstPress = time.Time{}
	}
	if w.hostCapture != "" {
		w.hostCapture, w.hostCaptureBtn = "", 0
	}
	w.middlePress = ""
	if w.scrollDrag != "" {
		w.scrollDrag, w.scrollDragX = "", false
	}
	if w.dnd != nil {
		w.endDrag(false)
	}
	if id := w.releasePress(true); id != "" {
		w.clearCaptureState(id)
	}
	w.cancelTextClick()
	w.suppressPress = false
	w.linkPress.id = ""
	if !w.closed {
		w.markDirty()
	}
}

func (w *windowRuntime) cancelPointerButton(btn platform.MouseButton) {
	if w == nil || w.isClosingOrClosed() {
		return
	}
	w.activeCancelMask |= buttonBitMask(btn)
	if w.hostCapture != "" && w.hostCaptureBtn == btn {
		w.hostCapture, w.hostCaptureBtn = "", 0
	}
	switch btn {
	case platform.ButtonMiddle:
		w.middlePress = ""
	case platform.ButtonLeft:
		if w.titleBar != nil {
			w.titleBar.moveArmed = false
			w.titleBar.firstPress = time.Time{}
		}
		if w.scrollDrag != "" {
			w.scrollDrag, w.scrollDragX = "", false
		}
		if w.dnd != nil && !w.dnd.external {
			w.endDrag(false)
		}
		if id := w.releasePress(true); id != "" {
			w.clearCaptureState(id)
		}
		w.cancelTextClick()
		w.suppressPress = false
		w.linkPress.id = ""
	}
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
	if e.Button == platform.ButtonLeft && w.titleBar != nil {
		w.titleBar.firstPress = time.Time{}
	}
	w.pointerUp(nil, Point{}, e, false)
}

func (w *windowRuntime) abortBusyExternalDragForSafeLeave() {
	if w == nil || w.dnd == nil || !w.dnd.external {
		return
	}
	d := w.dnd
	w.dnd = nil
	var prev string
	if d.active {
		prev = w.clearDragOverState(d)
		d.scroll, d.velocity = "", 0
		w.markDirty()
	}
	if !w.isClosingOrClosed() && prev != "" && w.presented != nil {
		if t := w.presented.byID.get(prev); t != nil && t.extDnd != nil && t.extDnd.onDragOver != nil {
			w.enqueuePendingInput(pendingInput{
				kind:         pendingInputExternalDragLeave,
				hideGen:      w.hideGeneration,
				extLeaveDnd:  d,
				extLeavePrev: prev,
			}, "external drag leave")
		}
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
	if scope.dnd != nil && !scope.dnd.external && w.dnd == scope.dnd && e.Button == platform.ButtonLeft {
		w.endDrag(false)
	}
	if !sameHideGen && !w.hidden {
		// Hide -> Activate started a fresh visible lifecycle; do not release new gestures.
		return
	}
	if w.hostCapture != "" && e.Button == w.hostCaptureBtn {
		if sameHideGen || (w.hidden && w.hostCapture == scope.hostCapture && w.hostCaptureBtn == scope.hostBtn) {
			w.hostCapture, w.hostCaptureBtn = "", 0
		}
		return
	}
	if e.Button == platform.ButtonRight {
		return
	}
	if e.Button == platform.ButtonLeft && w.titleBar != nil && w.titleBar.moveArmed {
		if sameHideGen || w.hidden {
			w.titleBar.moveArmed = false
		}
		return
	}
	if e.Button == platform.ButtonMiddle {
		if sameHideGen || (w.hidden && w.middlePress == scope.middlePress) {
			w.middlePress = ""
		}
		return
	}
	w.suppressPress, w.linkPress.id = false, ""
	if w.scrollDrag != "" {
		if sameHideGen || (w.hidden && w.scrollDrag == scope.scrollDrag) {
			w.scrollDrag, w.scrollDragX = "", false
		}
		return
	}
	if w.capture == "" {
		return
	}
	if !sameHideGen && (!w.hidden || w.capture != scope.capture) {
		return
	}
	id := w.releasePress(true)
	w.clearCaptureState(id)
	w.cancelTextClick()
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

func (w *windowRuntime) abortDrainPendingInputs() {
	if w == nil || !w.drainingPendingInputs {
		return
	}
	w.drainingPendingInputs = false
	w.dropPendingInputs()
}

func (w *windowRuntime) drainPrioritySafeExitInterrupts() bool {
	if w == nil {
		return false
	}
	ranAny := false
	for range 8 {
		progressed := false
		if w.pendingTrayClose {
			if p := w.trayPanel; p != nil && p.pendingOpen {
				w.pendingTrayClose = false
				w.pendingTrayCloseGen = 0
			} else if !w.closed && !w.producingFrame && !w.building && w.commitPhase == phaseIdle {
				w.drainPendingTrayCloses()
				progressed = true
			}
		}
		if p := w.trayPanel; p != nil && !p.destroyed && !w.closed && !w.producingFrame && !w.building && w.commitPhase == phaseIdle {
			if p.pendingOpen {
				anchor := p.fitAnchor
				p.pendingOpen = false
				p.needsCloseReset = false
				p.openAt(anchor)
				progressed = true
			} else if p.pendingRefit && p.open {
				p.pendingRefit = false
				p.openAt(p.fitAnchor)
				progressed = true
			}
		}
		if w.pendingModalDismiss && !w.closed && !w.producingFrame && !w.building && w.commitPhase == phaseIdle && !w.frozenTrayPanel() {
			w.pendingModalDismiss = false
			w.convergeModalDismiss()
			progressed = true
		}
		if !progressed {
			break
		}
		ranAny = true
	}
	return ranAny
}

func (w *windowRuntime) drainPendingInputsAtSafeExit() {
	if w == nil || w.drainingPendingInputs {
		return
	}
	w.drainingPendingInputs = true
	defer w.abortDrainPendingInputs()

	replayed := 0
	for len(w.pendingInputs) > 0 {
		if w.isClosingOrClosed() {
			w.dropPendingInputs()
			break
		}
		if w.producingFrame || w.building || w.commitPhase != phaseIdle {
			break
		}
		if replayed >= maxPendingInputsPerTurn {
			w.schedulePendingInputsContinuation()
			break
		}
		item := w.popPendingInputHead()
		if !w.replayPendingInput(item) {
			continue
		}
		replayed++
		w.drainPrioritySafeExitInterrupts()
		if !w.closed && len(w.waiters) > 0 {
			w.resolveWaiters()
		}
	}
	w.drainingPendingInputs = false
}

func (w *windowRuntime) replayPendingInput(item pendingInput) bool {
	if w == nil || w.isClosingOrClosed() {
		return false
	}
	w.activeDispatchAborted = false
	w.activeCancelMask = 0
	switch item.kind {
	case pendingInputExternalDragLeave:
		if w.presented == nil {
			return false
		}
		scope := w.enterInputDispatch(false)
		defer w.abortInputDispatch(scope)
		w.dispatchDragLeave(item.extLeaveDnd, item.extLeavePrev)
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
		if w.presented == nil || w.hidden || w.frozenTrayPanel() || item.hideGen != w.hideGeneration || w.isModalBlocked() {
			return false
		}
		in := w.metricInputBegin(pointerInputDiscrete(item.pointer), item.pointer.Time)
		scope := w.enterInputDispatch(item.pointer.Kind == platform.PointerDown || item.pointer.Kind == platform.PointerUp)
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
		if w.presented == nil || w.hidden || w.frozenTrayPanel() || item.hideGen != w.hideGeneration || w.isModalBlocked() {
			return false
		}
		in := w.metricTextInputBegin()
		scope := w.enterInputDispatch(false)
		defer w.abortInputDispatch(scope)
		w.textInputBody(item.text)
		w.metricInputEnd(in)
		w.finishInputDispatch(scope)
		return true
	}
	return false
}
