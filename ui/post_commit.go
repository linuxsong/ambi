package ui

const (
	phaseIdle     uint8 = 0
	phaseInternal uint8 = 1
	phaseDraining uint8 = 2
	phaseMask     uint8 = 0x03

	phaseDeferredFrame    uint8 = 1 << 5
	phasePrePublish       uint8 = 1 << 6
	phaseFocusDepthWarned uint8 = 1 << 7

	maxPostCommitFocusDepth = 16
)

func (w *windowRuntime) commitPhaseKind() uint8 {
	return w.commitPhase & phaseMask
}

func (w *windowRuntime) setCommitPhase(p uint8) {
	w.commitPhase = (w.commitPhase &^ phaseMask) | (p & phaseMask)
}

func (w *windowRuntime) focusDepthWarned() bool {
	return w.commitPhase&phaseFocusDepthWarned != 0
}

func (w *windowRuntime) markFocusDepthWarned() {
	w.commitPhase |= phaseFocusDepthWarned
}

func (w *windowRuntime) targetContextDir(view View, dir LayoutDirection, th *Theme) *Cx {
	if th == nil {
		th = w.presented.effectiveRootTheme(w.app.theme)
	}
	return &Cx{w: w, view: view, direction: dir, th: th}
}

func (w *windowRuntime) postCommitTarget(inBuild bool) *[]postCommitEvent {
	if inBuild {
		if w.verifying() {
			return nil
		}
		if b := w.activeBuilder; b != nil {
			return &b.buildPostCommit
		}
	}
	return &w.postCommit
}

type postCommitKind uint8

const (
	postCommitError postCommitKind = iota + 1
	postCommitFocusDismiss
	postCommitNumberChange
	postCommitTextChange
	postCommitDateChange
	postCommitFocusBlur
	postCommitEditorComplete
	postCommitDragCancel
	postCommitPointerCancel
	postCommitPointerEnter
	postCommitPointerLeave
	postCommitScroll
	postCommitSizeChange
	postCommitImageCallback
	postCommitVectorIconCallback
	postCommitWebViewLoad
)

type postCommitEvent struct {
	kind        postCommitKind
	dir         LayoutDirection
	clearBusy   bool
	afterEvent  bool
	id          string
	text        string
	owner       View
	th          *Theme
	err         error
	layer       *node
	cancelState *elemState
	ed          *editState
	onSimple    func(*Cx)
	onBlur      func(*Cx) bool
	onNumber    func(*Cx, float64)
	onText      func(*Cx, string)
	onDrag      func(*Cx, DragEvent)
	onPointer   func(*Cx, PointerEvent)
	pointerEv   PointerEvent
	pointerSess uint64
	pointerList []postCommitPointerTarget
	onScroll    func(*Cx, ScrollInfo)
	onSize      func(*Cx, Size)
	onImageLoad func(*Cx, ImageLoad)
	onErr       func(*Cx, error)
	onWebLoad   func(*Context, WebLoad)
	numberVal   float64
	drag        DragEvent
	scroll      ScrollInfo
	size        Size
	imageLoad   ImageLoad
	webLoad     WebLoad
	editEpoch   uint64
	textRev     uint64
	reqSeq      uint64
	frameGen    uint64
	caret       int
}

func (w *windowRuntime) enqueuePostCommitError(err error) {
	if err == nil {
		return
	}
	w.postCommit = append(w.postCommit, postCommitEvent{
		kind: postCommitError,
		err:  err,
	})
}

func (w *windowRuntime) enqueuePostCommitErrors(errs ...error) {
	for _, err := range errs {
		w.enqueuePostCommitError(err)
	}
}

func (w *windowRuntime) reportOrEnqueueCommitError(err error) {
	if err == nil {
		return
	}
	if w.commitPhaseKind() == phaseInternal {
		w.enqueuePostCommitError(err)
		return
	}
	w.app.reportError(err)
}

func (w *windowRuntime) enqueueOrRunDateChange(cx *Cx, fullID string, dst *[]postCommitEvent, fn func(*Cx)) {
	if fn == nil {
		return
	}
	if dst != nil {
		*dst = append(*dst, postCommitEvent{
			kind:       postCommitDateChange,
			id:         fullID,
			owner:      cx.view,
			dir:        cx.direction,
			th:         cx.th,
			afterEvent: true,
			onSimple:   fn,
		})
		return
	}
	fn(cx)
}

// drainPostCommit executes queued post-commit callbacks and errors in a single
// batch cursor, keeping any callbacks re-entrantly appended (e.g. Focus) in the
// same batch, then clears and shrinks the queue and restores phaseIdle. It never
// calls resolveWaiters directly so callers preserve noteCommittedFitHeight and
// waiter-gating order.
func (w *windowRuntime) drainPostCommit() {
	w.setCommitPhase(phaseDraining)
	i := 0
	defer func() {
		w.finishDrainPostCommit(i)
	}()
	for i < len(w.postCommit) {
		if w.closed {
			break
		}
		ev := w.postCommit[i]
		w.postCommit[i] = postCommitEvent{}
		i++
		w.dispatchPostCommit(ev)
	}
}

func (w *windowRuntime) clearRemainingPostCommitBusy(start int) {
	for i := start; i < len(w.postCommit); i++ {
		rem := w.postCommit[i]
		if !rem.clearBusy {
			continue
		}
		if !w.closed && (w.presented == nil || w.presented.gen != rem.frameGen) {
			continue
		}
		switch rem.kind {
		case postCommitImageCallback:
			w.imageBusy.Store(0)
		case postCommitVectorIconCallback:
			w.iconBusy.Store(0)
		}
	}
}

func (w *windowRuntime) finishDrainPostCommit(done int) {
	// Even when the window closed mid-drain, honor tail busy-clearing guards for
	// image/icon reconciliations that observed zero active tasks.
	if done < len(w.postCommit) {
		w.clearRemainingPostCommitBusy(done)
	}
	clear(w.postCommit)
	if cap(w.postCommit) > postQueueShrinkCap {
		w.postCommit = nil
	} else {
		w.postCommit = w.postCommit[:0]
	}
	w.commitPhase = phaseIdle
	w.postCommitFocusDepth = 0
}

func (w *windowRuntime) dispatchPostCommit(ev postCommitEvent) {
	switch ev.kind {
	case postCommitError:
		w.app.reportError(ev.err)

	case postCommitFocusDismiss:
		if ev.layer != nil && ev.layer.layer != nil && ev.layer.layer.onDismiss != nil {
			ev.layer.layer.onDismiss(w.targetContextDir(ev.owner, ev.dir, ev.th))
			w.afterHandler(ev.owner, causeEvent, ev.id)
		}

	case postCommitNumberChange:
		if ev.onNumber != nil {
			ev.onNumber(w.targetContextDir(ev.owner, ev.dir, ev.th), ev.numberVal)
			if !w.closed {
				w.afterHandler(ev.owner, causeEvent, ev.id)
			}
		}

	case postCommitTextChange:
		if ev.onText != nil {
			ev.onText(w.targetContextDir(ev.owner, ev.dir, ev.th), ev.text)
		}
		if !w.closed && ev.layer != nil && ev.ed != nil {
			w.refreshField(ev.layer, causeEvent)
			if (ev.ed.text != ev.ed.lastProp || ev.ed.pending.active) && !w.fieldBoundaryDirty(ev.layer) {
				if isEditor(ev.layer) {
					w.closeCompletion(ev.layer, ev.ed)
				}
				if !ev.ed.rollbackPending(ev.ed.lastProp) {
					ev.ed.reset(ev.ed.lastProp)
				}
			}
		}

	case postCommitDateChange:
		if ev.onSimple != nil {
			ev.onSimple(w.targetContextDir(ev.owner, ev.dir, ev.th))
		}
		if ev.afterEvent && !w.closed {
			w.afterHandler(ev.owner, causeEvent, ev.id)
		}

	case postCommitFocusBlur:
		if ev.onBlur != nil && ev.onBlur(w.targetContextDir(ev.owner, ev.dir, ev.th)) {
			w.afterHandler(ev.owner, causeEvent, ev.id)
		}

	case postCommitEditorComplete:
		if w.closed || w.composing || w.focus != ev.id {
			return
		}
		n := w.focusedNode()
		if !isEditor(n) || n.disabled || n.tf.editor.complete == nil {
			return
		}
		st := w.states[ev.id]
		if st == nil || st.edit == nil {
			return
		}
		ed := st.edit
		if ed.epoch != ev.editEpoch || ed.textRevision != ev.textRev || ed.cmp.seq != ev.reqSeq || ed.text != ev.text || ed.caret != ev.caret {
			return
		}
		w.dispatchFocusCompletion(n, ed)

	case postCommitDragCancel:
		w.dispatchPostCommitDragCancel(ev)

	case postCommitPointerCancel:
		w.dispatchPostCommitPointerCancel(ev)

	case postCommitPointerEnter:
		if ev.onPointer != nil {
			ev.onPointer(w.targetContextDir(ev.owner, ev.dir, ev.th), ev.pointerEv)
			w.afterHandler(ev.owner, causeEvent, ev.id)
		}

	case postCommitPointerLeave:
		if ev.cancelState != nil && w.states[ev.id] == nil {
			ev.cancelState.setPressed(false)
			w.states[ev.id] = ev.cancelState
			defer func() {
				if w.states[ev.id] == ev.cancelState {
					delete(w.states, ev.id)
				}
			}()
		}
		if ev.onPointer != nil {
			ev.onPointer(w.targetContextDir(ev.owner, ev.dir, ev.th), ev.pointerEv)
			w.afterHandler(ev.owner, causeEvent, ev.id)
		} else if ev.onSimple != nil {
			ev.onSimple(w.targetContextDir(ev.owner, ev.dir, ev.th))
			w.afterHandler(ev.owner, causeEvent, ev.id)
		}

	case postCommitScroll:
		if ev.onScroll != nil {
			ev.onScroll(w.targetContextDir(ev.owner, ev.dir, ev.th), ev.scroll)
			w.afterHandler(ev.owner, causeEvent, ev.id)
		}

	case postCommitSizeChange:
		if ev.onSize != nil {
			ev.onSize(w.targetContextDir(ev.owner, ev.dir, ev.th), ev.size)
			w.afterHandler(ev.owner, causeEvent, ev.id)
		}

	case postCommitImageCallback:
		if ev.clearBusy {
			defer func() {
				if w.closed || (w.presented != nil && w.presented.gen == ev.frameGen) {
					w.imageBusy.Store(0)
				}
			}()
		}
		cx := w.targetContextDir(ev.owner, 0, nil)
		if ev.onImageLoad != nil {
			ev.onImageLoad(cx, ev.imageLoad)
		} else if ev.onErr != nil {
			ev.onErr(cx, ev.err)
		}

	case postCommitVectorIconCallback:
		if ev.clearBusy {
			defer func() {
				if w.closed || (w.presented != nil && w.presented.gen == ev.frameGen) {
					w.iconBusy.Store(0)
				}
			}()
		}
		if ev.onErr != nil {
			ev.onErr(w.targetContextDir(ev.owner, 0, nil), ev.err)
		} else {
			w.app.reportError(ev.err)
		}

	case postCommitWebViewLoad:
		if ev.onWebLoad != nil {
			var cx *Cx
			if f := w.presented; f != nil {
				if n := f.byID.get(ev.id); n != nil {
					cx = w.nodeContext(n)
				}
			}
			if cx == nil {
				cx = w.targetContextDir(ev.owner, 0, nil)
			}
			ev.onWebLoad(cx, ev.webLoad)
			w.afterHandler(ev.owner, causeEvent, ev.id)
		}
	}
}

type postCommitPointerTarget struct {
	id          string
	owner       View
	dir         LayoutDirection
	th          *Theme
	cancelState *elemState
	pointerEv   PointerEvent
	onCancel    func(*Cx, PointerEvent) bool
	onLeave     func(*Cx, PointerEvent)
}

func (w *windowRuntime) dispatchPostCommitPointerCancel(ev postCommitEvent) {
	defer func() {
		for _, t := range ev.pointerList {
			w.clearCaptureStateIfSession(t.id, ev.pointerSess)
		}
		w.clearCaptureStateIfSession(ev.id, ev.pointerSess)
	}()
	if w.closed || w.hidden || w.frozenTrayPanel() {
		return
	}
	for _, t := range ev.pointerList {
		if w.closed || w.hidden || w.frozenTrayPanel() {
			return
		}
		if t.onCancel == nil {
			continue
		}
		if t.cancelState != nil && w.states[t.id] == nil {
			t.cancelState.setPressed(false)
			w.states[t.id] = t.cancelState
		}
		consumed := t.onCancel(w.targetContextDir(t.owner, t.dir, t.th), t.pointerEv)
		if t.cancelState != nil && w.states[t.id] == t.cancelState {
			delete(w.states, t.id)
		}
		if consumed {
			w.afterHandler(t.owner, causeEvent, t.id)
			return
		}
	}
}

func (w *windowRuntime) dispatchPostCommitDragCancel(ev postCommitEvent) {
	defer w.clearCaptureStateIfSession(ev.id, ev.pointerSess)
	if w.closed || w.hidden || w.frozenTrayPanel() {
		return
	}
	if ev.cancelState != nil && w.states[ev.id] == nil {
		ev.cancelState.setPressed(false)
		w.states[ev.id] = ev.cancelState
		defer func() {
			if w.states[ev.id] == ev.cancelState {
				delete(w.states, ev.id)
			}
		}()
	}
	if ev.onDrag != nil {
		ev.onDrag(w.targetContextDir(ev.owner, ev.dir, ev.th), ev.drag)
		w.afterHandler(ev.owner, causeEvent, ev.id)
	}
}
