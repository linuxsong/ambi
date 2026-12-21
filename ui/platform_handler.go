package ui

import (
	"time"

	"github.com/linuxsong/ambi/internal/platform"
)

// platformHandler adapts a windowRuntime to platform.Handler.
type platformHandler windowRuntime

var _ platform.DisplayHandler = (*platformHandler)(nil)

func (h *platformHandler) rt() *windowRuntime { return (*windowRuntime)(h) }

func (h *platformHandler) enterPlatformUI() (*App, uint64) {
	a := h.rt().app
	if a == nil {
		return nil, 0
	}
	return a, a.enterUIThread()
}

// AccessibilityPublicationChanged is called on the UI thread when a native
// bridge opens or closes a publication generation.
func (h *platformHandler) AccessibilityPublicationChanged() {
	if idleProbeEnabled {
		idleProbeRecordExternal(idleExtAccessibility)
	}
	w := h.rt()
	w.republishAX = true
	w.markDirty()
}

func (h *platformHandler) Frame(info platform.FrameInfo) {
	if a, prev := h.enterPlatformUI(); a != nil {
		defer a.leaveUIThread(prev)
	}
	if idleProbeEnabled {
		idleProbeRecordPlatformFrameCallback()
		if info.ContentLost {
			idleProbeRecordExternal(idleExtContentLost)
		}
	}
	w := h.rt()
	if w.frozenTrayPanel() {
		return
	}
	if w.inProduceFrame() {
		if info.ContentLost {
			w.visualStale = true
			w.frameSched.noteContentLost()
		}
		w.reentrantFrameAsked = true
		return
	}
	if w.inInputDispatch() {
		if info.ContentLost {
			w.visualStale = true
			w.frameSched.noteContentLost()
		}
		w.deferredInputFrame = true
		return
	}
	if info.SyncResize {
		w.syncResizePending = true
		defer func() { w.syncResizePending = false }()
	}
	w.syncHostVisibility()
	w.recordPrediction(info)
	defer w.frameSched.clearFreshTarget()
	if info.ContentLost {
		w.visualStale = true
	}
	if w.frameCallbacks.hasAny() {
		h.frameWithCallbacks(info)
		return
	}
	h.frameBody(info)
}

func (h *platformHandler) frameWithCallbacks(info platform.FrameInfo) {
	w := h.rt()
	var clockFixed, bodyRan bool
	defer func() {
		w.endFrameClockIf(clockFixed)
		w.scheduleFrameCallbacks()
		// When frameBody skips a backlogged frame it already requests the next
		// frame while keeping w.needsFrame set; only re-request here if
		// callbacks exited before frameBody ran.
		if !bodyRan && !w.closed && !w.frozenTrayPanel() && !w.platHidden && !w.occluded() && w.needsFrame {
			w.requestPlatformFrame()
		}
	}()
	if !info.SyncResize {
		clockFixed = w.dispatchFrameCallbacks()
	}
	if w.closed || w.frozenTrayPanel() {
		return
	}
	h.frameBody(info)
	bodyRan = true
}

func (w *windowRuntime) stabilizeDerivedForFrame() {
	if !w.app.values.hasPendingDerived() {
		return
	}
	prev := w.frameCallbacks.dispatching
	w.frameCallbacks.dispatching = true
	defer func() { w.frameCallbacks.dispatching = prev }()
	w.stabilizeDerived()
}

func (h *platformHandler) frameBody(info platform.FrameInfo) {
	w := h.rt()
	w.clearIdleIMEPending()
	if w.inInputDispatch() || w.inProduceFrame() {
		if info.ContentLost {
			w.visualStale = true
			w.frameSched.noteContentLost()
		}
		w.deferInputOrFrame()
		return
	}
	if w.canRunPendingModalDismiss() {
		w.pendingModalDismiss = false
		w.convergeModalDismiss()
		if w.closed || w.frozenTrayPanel() {
			return
		}
		if w.app.modalBurstCapped() {
			if info.ContentLost {
				w.visualStale = true
				w.frameSched.noteContentLost()
			}
			if w.needsDelayedFrameRequest() {
				w.requestPlatformFrame()
			}
			return
		}
	}
	w.resumeScrollbars()
	w.resumeDelayWake()
	w.resumeThrottledAnimation()
	w.app.reconcileAnimatedWakes()
	w.stabilizeDerivedForFrame()
	w.metricDerivedSettled()
	if w.inInputDispatch() || w.inProduceFrame() {
		if info.ContentLost {
			w.visualStale = true
			w.frameSched.noteContentLost()
		}
		w.deferInputOrFrame()
		return
	}
	if w.shouldSkipBackloggedFrame() {
		w.requestPlatformFrame()
		return
	}
	if w.needsFrame || w.presented == nil {
		if frameMetricsEnabled {
			w.metricsState.setFrameSignal(info.Signal)
		}
		w.produceFrame(true)
		return
	}
	if !w.hasPendingDiscreteFlush() {
		w.discreteInputPending = false
	}
	ownFrame := w.takeVisualFrameRequest()
	if frameMetricsEnabled {
		w.clearDerivedMetrics()
	}
	if !w.hasRenderSurface() || w.platHidden || w.closed || !info.ContentLost && !w.visualStale {
		return
	}
	if o, ok := w.plat.(platform.Occlusion); ok {
		if !ownFrame {
			w.startOcclusionRetries()
		}
		if o.Occluded() {
			w.app.executor.revokeWindow(w)
			return
		}
	}
	bw, bh := w.surfaceSize()
	if !info.ContentLost && w.app.executor.deferConfigure() && w.app.executor.hasFrameActive(w, w.presented.gen, bw, bh) {
		if info.SyncResize {
			w.app.executor.promoteSyncResize(w, w.presented.gen, bw, bh)
			w.app.executor.waitSyncResize(w, w.presented.gen, w.syncResizeTimeout())
		}
		return
	}
	resubmitInput := frameMetricsEnabled && w.metricHasPendingInput()
	if resubmitInput {
		w.metricResubmitStart(w.presented.gen)
	} else if frameMetricsEnabled {
		w.metricNoteResubmit(w.presented.gen)
	}
	if w.inInputDispatch() || w.inProduceFrame() {
		if info.ContentLost {
			w.visualStale = true
			w.frameSched.noteContentLost()
		}
		w.deferInputOrFrame()
		return
	}
	w.submitPresentedFrame(w.presented, true, false, ownFrame, info.Signal, resubmitInput)
}

func (h *platformHandler) Resized(width, height, scale float32) {
	if a, prev := h.enterPlatformUI(); a != nil {
		defer a.leaveUIThread(prev)
	}
	if idleProbeEnabled {
		idleProbeRecordExternal(idleExtResizeMove)
	}
	w := h.rt()
	// Wayland also reports a configure that only changed suspension.
	w.syncHostVisibility()
	p := w.trayPanel
	if p != nil && p.fitApplyingSize {
		p.fitApplySawResized = true
	}
	if width == w.width && height == w.height && scale == w.scale {
		if p != nil && p.opts.FitContent && !p.fitApplyingSize {
			p.ackFitResize(height)
		}
		if _, ok := w.plat.(platform.GeometryWindow); ok {
			w.syncPlatformGeometryAndMark()
		}
		return
	}
	sizeChanged := width != w.width || height != w.height
	scaleChanged := scale != w.scale
	if !scaleChanged && width == w.width && height != w.height && p != nil && p.opts.FitContent && !p.fitApplyingSize {
		if p.discardStaleFitResize(height) {
			return
		}
	}
	w.width, w.height, w.scale = width, height, scale
	w.updateBufferSize()
	if w.app.executor != nil {
		bw, bh := w.surfaceSize()
		w.app.executor.updateWindowSize(w, bw, bh)
	}
	w.logWindowSize()
	if sizeChanged {
		w.syncNormalSizeFromResize()
		w.markGeometryChanged()
		if p != nil && p.opts.FitContent && !p.fitApplyingSize {
			p.noteExternalResize(width, height)
		}
	} else if scaleChanged {
		w.syncPlatformGeometryAndMark()
	}
	if sizeChanged || scaleChanged {
		if p != nil && p.fitApplyingSize {
			w.dirtyWindowViews(sizeChanged, scaleChanged)
		} else {
			w.invalidateWindowViews(sizeChanged, scaleChanged)
		}
	}
	w.configureSurface()
	if p == nil || !p.fitApplyingSize {
		w.markDirty()
	}
}

func (h *platformHandler) StateChanged() {
	if a, prev := h.enterPlatformUI(); a != nil {
		defer a.leaveUIThread(prev)
	}
	if idleProbeEnabled {
		idleProbeRecordExternal(idleExtResizeMove)
	}
	w := h.rt()
	w.stateChanged()
	w.syncHostVisibility()
}

func (h *platformHandler) Moved() {
	if a, prev := h.enterPlatformUI(); a != nil {
		defer a.leaveUIThread(prev)
	}
	if idleProbeEnabled {
		idleProbeRecordExternal(idleExtResizeMove)
	}
	h.rt().moved()
}

func (h *platformHandler) DisplayChanged(displayID string) {
	if a, prev := h.enterPlatformUI(); a != nil {
		defer a.leaveUIThread(prev)
	}
	if idleProbeEnabled {
		idleProbeRecordExternal(idleExtSystemPref)
	}
	h.rt().handleDisplayChanged(displayID)
}

func (h *platformHandler) TitleBarChanged() {
	if a, prev := h.enterPlatformUI(); a != nil {
		defer a.leaveUIThread(prev)
	}
	h.rt().titleBarChanged()
}

func (h *platformHandler) WindowRegionAt(x, y float32) platform.WindowRegion {
	w := h.rt()
	f := w.presented
	if w.closed || w.isModalBlocked() || w.titleBar == nil || f == nil || f.titleBarHeight <= 0 {
		return platform.WindowRegionClient
	}
	// The frame's title bar height and its node versions describe the same
	// layout even if a platform call reenters while another frame is building.
	hit, region, n := f.windowHit(Point{x, y})
	switch region {
	case windowDrag:
		// A native move would skip the press that dismisses open menus and
		// popovers. Deliver that press as client input; the next one moves.
		if w.pressDismissesLayer(hit, Point{x, y}) {
			return platform.WindowRegionClient
		}
		return platform.WindowRegionMove
	case windowControl:
		switch n.windowControl {
		case platform.WindowControlMinimize:
			return platform.WindowRegionMinimize
		case platform.WindowControlMaximize:
			return platform.WindowRegionMaximize
		case platform.WindowControlClose:
			return platform.WindowRegionClose
		}
	}
	return platform.WindowRegionClient
}

func (h *platformHandler) Pointer(e platform.PointerEvent) {
	if a, prev := h.enterPlatformUI(); a != nil {
		defer a.leaveUIThread(prev)
	}
	w := h.rt()
	if w.isClosingOrClosed() {
		return
	}
	if (e.Phase == platform.PointerDown || e.Phase == platform.PointerUp) && !isLegacyPointerButton(e.Button) {
		return
	}
	if idleProbeEnabled {
		idleProbeRecordExternal(idleExtPointer)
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
		w.wakeVisual()
		in := w.metricInputBegin(false, e.Time)
		w.pointerCancelBody(e)
		w.metricInputEnd(in)
		w.finishInputDispatch(scope)
		return
	}
	scope := w.enterInputDispatch(e.Phase == platform.PointerDown || e.Phase == platform.PointerUp)
	defer w.abortInputDispatch(scope)
	w.wakeVisual()
	in := w.metricInputBegin(pointerInputDiscrete(e), e.Time)
	w.pointerBody(e, false, w.hideGeneration)
	w.metricInputEnd(in)
	w.finishInputDispatch(scope)
}

func (h *platformHandler) Key(e platform.KeyEvent) bool {
	if a, prev := h.enterPlatformUI(); a != nil {
		defer a.leaveUIThread(prev)
	}
	if idleProbeEnabled {
		idleProbeRecordExternal(idleExtKey)
	}
	w := h.rt()
	if w.isClosingOrClosed() || w.presented == nil {
		return false
	}
	if w.isModalBlocked() {
		return true
	}
	if !w.canAcceptSyncInput() {
		return e.Down
	}
	scope := w.enterInputDispatch(e.Down)
	defer w.abortInputDispatch(scope)
	w.wakeVisual()
	in := w.metricKeyInputBegin(e)
	handled := w.keyBody(e)
	w.metricInputEnd(in)
	w.finishInputDispatch(scope)
	return handled
}

func (h *platformHandler) Scroll(e platform.ScrollEvent) {
	if a, prev := h.enterPlatformUI(); a != nil {
		defer a.leaveUIThread(prev)
	}
	if idleProbeEnabled {
		idleProbeRecordExternal(idleExtScroll)
	}
	w := h.rt()
	if w.isClosingOrClosed() {
		return
	}
	if !w.canAcceptSyncInput() {
		w.enqueuePendingScroll(e)
		return
	}
	in := w.metricInputBegin(false, e.Time)
	w.scrollEvent(e)
	w.metricInputEnd(in)
}

func (h *platformHandler) Text(s string) {
	if a, prev := h.enterPlatformUI(); a != nil {
		defer a.leaveUIThread(prev)
	}
	if idleProbeEnabled {
		idleProbeRecordExternal(idleExtKey)
	}
	w := h.rt()
	if w.isClosingOrClosed() {
		return
	}
	if !w.canAcceptSyncText() {
		w.enqueuePendingText(s)
		return
	}
	in := w.metricTextInputBegin()
	w.textInput(s)
	w.metricInputEnd(in)
}

func (h *platformHandler) Preedit(s string, caret int) {
	if a, prev := h.enterPlatformUI(); a != nil {
		defer a.leaveUIThread(prev)
	}
	if idleProbeEnabled {
		idleProbeRecordExternal(idleExtKey)
	}
	w := h.rt()
	if w.isClosingOrClosed() {
		return
	}
	if w.shouldDeferPreedit(s) {
		w.enqueuePendingPreedit(s, caret)
		return
	}
	in := w.metricTextInputBegin()
	w.preeditInput(s, caret)
	w.metricInputEnd(in)
}

func (h *platformHandler) ReplaceText(start, end int, s string) {
	if a, prev := h.enterPlatformUI(); a != nil {
		defer a.leaveUIThread(prev)
	}
	if idleProbeEnabled {
		idleProbeRecordExternal(idleExtKey)
	}
	w := h.rt()
	if w.isClosingOrClosed() {
		return
	}
	if w.shouldDeferIMEInput() {
		w.enqueuePendingReplaceText(start, end, s)
		return
	}
	in := w.metricTextInputBegin()
	w.replaceText(start, end, s)
	w.metricInputEnd(in)
}
func (h *platformHandler) SelectText(start, end int) {
	if a, prev := h.enterPlatformUI(); a != nil {
		defer a.leaveUIThread(prev)
	}
	if idleProbeEnabled {
		idleProbeRecordExternal(idleExtKey)
	}
	w := h.rt()
	if w.isClosingOrClosed() {
		return
	}
	if w.shouldDeferIMEInput() {
		w.enqueuePendingSelectText(start, end)
		return
	}
	in := w.metricTextInputBegin()
	w.selectText(start, end)
	w.metricInputEnd(in)
}

func (h *platformHandler) TextInputFocused(id string) bool {
	w := h.rt()
	if w.closed || w.hidden || w.focus != id || w.isModalBlocked() {
		return false
	}
	n := w.focusedNode()
	if n != nil && n.kind == kindTextField {
		return !n.disabled && !n.tf.readOnly && !n.tf.secure
	}
	st := w.hosts[id]
	return st != nil && st.textInput.Active && !st.textInput.Secure && w.compositedHostForwarder(n) != nil
}

func (h *platformHandler) TextState() (platform.TextState, bool) { return h.rt().imeState() }
func (h *platformHandler) TextRect(start, end int) (x, y, w, ht float32, ok bool) {
	return h.rt().imeRect(start, end)
}
func (h *platformHandler) TextIndexAt(x, y float32) int { return h.rt().imeIndexAt(x, y) }

func (h *platformHandler) FocusChanged(focused bool) {
	if a, prev := h.enterPlatformUI(); a != nil {
		defer a.leaveUIThread(prev)
	}
	if idleProbeEnabled {
		idleProbeRecordExternal(idleExtFocus)
	}
	w := h.rt()
	if w.isClosingOrClosed() {
		return
	}
	if !focused {
		if p := w.trayPanel; p != nil && p.open && !p.opts.KeepOpenOnDeactivate && w.app.unownedModalFilePanels == 0 {
			p.tray.ClosePanel()
			return
		}
	} else {
		if w.hidden {
			return
		}
		if blocker, ownFP := w.modalBlock(); blocker != nil || ownFP {
			if blocker != nil && !blocker.closed && !blocker.hidden && blocker.handle != nil {
				blocker.handle.Activate()
			} else if ownFP {
				if mw, ok := w.plat.(platform.ModalWindow); ok {
					mw.ModalAttention()
				}
			}
			return
		}
	}
	w.setActive(focused)
	if !focused {
		w.imeCommitPending = false
		w.closeFocusedCompletion() // like a browser blur
		if w.interact.dnd != nil && !w.interact.dnd.external {
			w.cancelDrag()
		}
	}
	if focused {
		w.wakeVisual()
	}
}

func (w *windowRuntime) hasDrawnWindowControls() bool {
	return w.titleBar != nil && (len(w.titleBar.drawn[0]) > 0 || len(w.titleBar.drawn[1]) > 0)
}

func (h *platformHandler) VisibilityChanged(visible bool) {
	if a, prev := h.enterPlatformUI(); a != nil {
		defer a.leaveUIThread(prev)
	}
	if idleProbeEnabled {
		idleProbeRecordExternal(idleExtVisibility)
	}
	w := h.rt()
	w.platHidden = !visible
	w.syncHostVisibility()
	if !visible {
		w.pauseFrameCallbacks()
		w.app.executor.revokeWindow(w)
		w.frameSched.resetLink()
		w.stopScrollbarTimer()
		w.stopDelayWakeTimer()
		w.app.reconcileAnimatedWakes()
		w.stopOcclusionRetries()
		w.pauseSurfaceRetry()
		if !w.closed {
			w.syncPlatformGeometryAndMark()
		}
		return
	}
	w.animBackpressured = false
	w.resumeSurfaceRetry()
	if w.closed {
		return
	}
	w.syncPlatformGeometryAndMark()
	hadNeedsFrame := w.needsFrame
	if _, ok := w.plat.(platform.Occlusion); ok {
		w.wakeVisual()
		if hadNeedsFrame && !w.closed && !w.occluded() {
			w.requestPlatformFrame()
		}
		return
	}
	w.resumeScrollbars()
	w.resumeDelayWake()
	w.resumeThrottledAnimation()
	w.app.reconcileAnimatedWakes()
	if w.closed {
		return
	}
	w.drainPendingFrameCallbacks()
	w.frameCallbacks.paused = false
	hasCallbacks := w.pruneFrameCallbacks() > 0
	if hadNeedsFrame || (w.visualStale && !w.needsFrame) || (!w.needsFrame && !w.ownFrameAsked && !w.frozenTrayPanel() && hasCallbacks) {
		w.requestPlatformFrame() // present the frame committed while hidden
	}
}

func (h *platformHandler) CloseRequested() bool {
	if a, prev := h.enterPlatformUI(); a != nil {
		defer a.leaveUIThread(prev)
	}
	if idleProbeEnabled {
		idleProbeRecordExternal(idleExtAppLifecycle)
	}
	return h.rt().requestCloseTree()
}

func (h *platformHandler) Closed() {
	if a, prev := h.enterPlatformUI(); a != nil {
		defer a.leaveUIThread(prev)
	}
	if idleProbeEnabled {
		idleProbeRecordExternal(idleExtAppLifecycle)
	}
	h.rt().closeRuntime()
}

func (h *platformHandler) axTarget(id string) *node {
	w := h.rt()
	if w.presented == nil || w.closed || w.isModalBlocked() {
		return nil
	}
	n := w.presented.byID.get(id)
	if n == nil || n.disabled || n.isHidden() || w.presented.blocked(n) {
		return nil // like pointer input, nothing behind a modal is reachable
	}
	return n
}

// AXSetValue implements platform.AXValueHandler.
func (h *platformHandler) AXSetValue(id, value string) {
	if a, prev := h.enterPlatformUI(); a != nil {
		defer a.leaveUIThread(prev)
	}
	if idleProbeEnabled {
		idleProbeRecordExternal(idleExtAccessibility)
	}
	w := h.rt()
	in := w.metricInputBeginAction()
	h.axSetValue(id, value)
	w.metricInputEnd(in)
}

func (h *platformHandler) axSetValue(id, value string) {
	w := h.rt()
	if w.isClosingOrClosed() || !w.canAcceptSyncInput() {
		return
	}
	scope := w.enterInputDispatch(true)
	defer w.abortInputDispatch(scope)
	h.axSetValueBody(id, value)
	w.finishInputDispatch(scope)
}

func (h *platformHandler) axSetValueBody(id, value string) {
	w := h.rt()
	marks, ok := w.prepareDiscreteInput()
	w.lockInputAfterFlush()
	if !ok {
		return
	}
	defer w.markDiscreteInput(marks)
	n := h.axTarget(id)
	if n == nil {
		return
	}
	if n.kind == kindTextField {
		if n.tf.secure || n.tf.readOnly || w.focus == id && w.composing {
			return
		}
		if n.role == RoleTextField && !h.AXTextTarget(id) {
			return
		}
	}
	_ = w.setNodeValue(n, value)
}

func (h *platformHandler) AXAction(id, action string) {
	if a, prev := h.enterPlatformUI(); a != nil {
		defer a.leaveUIThread(prev)
	}
	if idleProbeEnabled {
		idleProbeRecordExternal(idleExtAccessibility)
	}
	w := h.rt()
	in := w.metricInputBeginAction()
	h.axAction(id, action)
	w.metricInputEnd(in)
}

func (h *platformHandler) axAction(id, action string) {
	w := h.rt()
	if w.isClosingOrClosed() || !w.canAcceptSyncInput() {
		return
	}
	scope := w.enterInputDispatch(true)
	defer w.abortInputDispatch(scope)
	h.axActionBody(id, action)
	w.finishInputDispatch(scope)
}

func (h *platformHandler) axActionBody(id, action string) {
	w := h.rt()
	marks, ok := w.prepareDiscreteInput()
	w.lockInputAfterFlush()
	if !ok {
		return
	}
	defer w.markDiscreteInput(marks)
	n := h.axTarget(id)
	if n == nil {
		return
	}
	switch action {
	case "press", "toggle":
		if n.pressable() && !n.isBusy() {
			w.press(n)
		}
	case "highlight_suggestion":
		w.highlightSuggestion(n)
	case "focus":
		w.focusSemantic(n)
	case "select", "deselect":
		w.selectFromAX(n, action == "select")
	case "expand", "collapse":
		if n.expandable() && !n.isBusy() {
			_ = w.setNodeExpanded(n, action == "expand")
		}

	case "increment", "decrement":
		steps := 1
		if action == "decrement" {
			steps = -1
		}
		if edit := n.valueActions(); edit != nil && edit.step != nil {
			w.dismissFrom(n)
			edit.step(w.nodeContext(n), steps)
			w.afterHandler(n.owner, causeEvent, n.id)
		} else if n.kind == kindTextField && n.tf.number != nil && !n.tf.readOnly {
			w.dismissFrom(n)
			w.numberStep(n, float64(steps))
		} else if sp := n.slider; sp != nil && sp.set != nil && (n.attrs == nil || !n.attrs.semReadOnly) {
			w.dismissFrom(n)
			sp.set(w.nodeContext(n), float32(steps), true)
			w.afterHandler(n.owner, causeEvent, n.id)
		}
	}
}

// selectFromAX moves the collection cursor and applies a requested selection.
func (w *windowRuntime) selectFromAX(n *node, selected bool) {
	list, index, status := n.liveCollectionItemState()
	if status != collectionItemOK || list == nil || !list.selectable || !selected && list.multi == nil {
		return
	}
	cx := w.nodeContext(n)
	if list.grid != nil {
		if !list.gridPick(cx, index, n.gridItemKey(), pickMove, true) {
			return
		}
		list, index, status = n.liveCollectionItemState()
	} else {
		if !list.popupMode {
			if !w.setFocus(list.id, true) {
				return
			}
			list, index, status = n.liveCollectionItemState()
		}
		if status != collectionItemOK || list == nil || !list.selectable {
			return
		}
		if list.multi == nil {
			if list.popup != nil && list.popup.onSelect != nil {
				list.commitRowSelect(cx, index, selected)
			} else {
				list.moveTo(cx, index, pickOnly)
			}
			w.afterHandler(n.owner, causeEvent, n.id)
			return
		}
		list.moveTo(cx, index, pickMove)
		list, index, status = n.liveCollectionItemState()
	}
	if status != collectionItemOK || list == nil || !list.selectable {
		return
	}
	if list.multi == nil {
		list.commitRowSelect(cx, index, selected)
		w.afterHandler(n.owner, causeEvent, n.id)
		return
	}
	list.multi.s.anchor = list.key(index)
	list.setSelected(cx, index, selected)
}

func (h *platformHandler) HostEvent(id string, ev any) {
	if a, prev := h.enterPlatformUI(); a != nil {
		defer a.leaveUIThread(prev)
	}
	h.rt().hostEvent(id, ev)
}

func (h *platformHandler) HostAllowNavigation(id, url string) bool {
	if a, prev := h.enterPlatformUI(); a != nil {
		defer a.leaveUIThread(prev)
	}
	w := h.rt()
	st := w.hosts[id]
	return !w.closed && st != nil && st.canNavigate(url)
}

func (h *platformHandler) ExternalDrag(_ platform.Window, e platform.ExternalDragEvent) platform.DragOperation {
	if a, prev := h.enterPlatformUI(); a != nil {
		defer a.leaveUIThread(prev)
	}
	if idleProbeEnabled {
		idleProbeRecordExternal(idleExtDrag)
	}
	rt := h.rt()
	if rt.isClosingOrClosed() {
		if e.Kind == platform.ExternalDragDrop {
			_ = clipboardDataToPackage(e.Data).Close()
		}
		return platform.DragNone
	}
	in := rt.metricInputBegin(e.Kind == platform.ExternalDragDrop, time.Time{})
	op := rt.externalDrag(e)
	rt.metricInputEnd(in)
	return op
}

func (w *windowRuntime) externalDrag(e platform.ExternalDragEvent) platform.DragOperation {
	switch e.Kind {
	case platform.ExternalDragMove:
		return platform.DragOperation(w.externalDragMove(Point{X: e.X, Y: e.Y}, DataFormat(e.Formats), DropOperation(e.Allowed)))
	case platform.ExternalDragLeave:
		w.externalDragLeave()
		return platform.DragNone
	case platform.ExternalDragDrop:
		return platform.DragOperation(w.externalDragDrop(Point{X: e.X, Y: e.Y}, DataFormat(e.Formats), DropOperation(e.Allowed), clipboardDataToPackage(e.Data)))
	}
	return platform.DragNone
}

func (h *platformHandler) Presented(feedback platform.PresentationFeedback) {
	w := h.rt()
	if w.closed {
		return
	}
	if w.trayPanel == nil {
		w.frameSched.onPresented(feedback, w.wallNow())
	}
	w.metricPresentationFeedback(feedback)
}

var _ platform.PresentationHandler = (*platformHandler)(nil)
