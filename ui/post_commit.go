package ui

// Commit phase contract for the window's single post-commit effect queue:
//   - phaseIdle: no commit or drain batch is active.
//   - phaseInternal: internal reconciliation and publication are running; user
//     callbacks, outbound effects, and waiter resolution must wait.
//   - phaseDraining: the active batch cursor is executing FIFO effects.
//
// Outer batches may be saved on the call stack by commit for nested commits,
// and non-commit exits append into an active outer batch without recursing.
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

// commitPhaseKind returns the active phase bits without flag bits.
func (w *windowRuntime) commitPhaseKind() uint8 {
	return w.commitPhase & phaseMask
}

// inFrameOrCommit reports whether a frame production or commit/drain phase
// is currently active on this window. Callers must defer side effects into
// the active post-commit batch instead of starting a nested internal commit.
func (w *windowRuntime) inFrameOrCommit() bool {
	return w != nil && (w.producingFrame || w.commitPhase != phaseIdle)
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
	postCommitDragEnd
	postCommitPointerLeave
	postCommitDragLeave
	postCommitScroll
	postCommitSizeChange
	postCommitImageCallback
	postCommitVectorIconCallback
	postCommitWebViewLoad
	postCommitDeferredIME
)

type deferredIMEOp uint8

const (
	deferredIMEText deferredIMEOp = iota + 1
	deferredIMEReplace
	deferredIMELeave
)

type deferredIMEAction struct {
	id      string
	text    string
	start   int
	end     int
	op      deferredIMEOp
	settled bool
}

type postCommitLeaveSource uint8

const (
	leaveSourceNone postCommitLeaveSource = iota
	leaveSourceHover
	leaveSourceHide
	leaveSourceModalOrTray
	leaveSourceDnDUnmount
)

type postCommitEvent struct {
	kind        postCommitKind
	dir         LayoutDirection
	clearBusy   bool
	afterEvent  bool
	leaveSource postCommitLeaveSource
	id          string
	text        string
	owner       View
	th          *Theme
	err         error
	layer       *node
	cancelState *elemState
	frozen      *frozenDragEnd
	dragLeave   *frozenDragLeave
	deferredIME *deferredIMEAction
	ed          *editState
	onSimple    func(*Cx)
	onBlur      func(*Cx) bool
	onNumber    func(*Cx, float64)
	onText      func(*Cx, string)
	onDrag      func(*Cx, DragEvent)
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

// enqueuePostCommitError appends err to the window's active post-commit batch
// without dispatching it synchronously.
func (w *windowRuntime) enqueuePostCommitError(err error) {
	if err == nil {
		return
	}
	w.postCommit = append(w.postCommit, postCommitEvent{
		kind: postCommitError,
		err:  err,
	})
}

// enqueuePostCommitErrors appends all non-nil errors to the active batch in order.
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

func (w *windowRuntime) enqueueDeferredIME(act deferredIMEAction) {
	copyAct := act
	w.postCommit = append(w.postCommit, postCommitEvent{
		kind:        postCommitDeferredIME,
		id:          act.id,
		deferredIME: &copyAct,
	})
}

// discardQueuedPostCommit clears queued entries without executing user
// callbacks while still honoring image/icon tail busy-clearing guards.
func (w *windowRuntime) discardQueuedPostCommit() {
	if w == nil || len(w.postCommit) == 0 {
		return
	}
	w.clearRemainingPostCommitBusy(0)
	clear(w.postCommit)
	if cap(w.postCommit) > postQueueShrinkCap {
		w.postCommit = nil
	} else {
		w.postCommit = w.postCommit[:0]
	}
}

// resolveWaitersAtFrameExit resolves waiters from produceFrame/commit exit
// checkpoints after effects drain and FitHeight settles, allowing the caller's
// own producingFrame flag while keeping all other stability gates active.
func (w *windowRuntime) resolveWaitersAtFrameExit() {
	w.drainWaiters(true, false)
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
		w.dispatchPostCommitTextChange(ev)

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

	case postCommitDragEnd:
		w.dispatchPostCommitDragEnd(ev)

	case postCommitPointerLeave:
		if ev.onSimple != nil {
			ev.onSimple(w.targetContextDir(ev.owner, ev.dir, ev.th))
			if !w.closed {
				w.afterHandler(ev.owner, causeEvent, ev.id)
			}
		}

	case postCommitDragLeave:
		if ev.dragLeave == nil {
			return
		}
		w.dispatchFrozenDragLeave(ev.dragLeave)

	case postCommitDeferredIME:
		w.dispatchPostCommitDeferredIME(ev)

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

func (w *windowRuntime) withTempCancelState(id string, st *elemState, fn func()) {
	if st == nil || id == "" {
		fn()
		return
	}
	installed := false
	var installedGen uint64
	if w.states[id] == nil {
		st.setPressed(false)
		w.states[id] = st
		installed = true
		if w.presented != nil {
			installedGen = w.presented.gen
		}
	}
	defer func() {
		if installed && w.states[id] == st {
			adopted := w.presented != nil && w.presented.gen != installedGen && w.presented.byID.get(id) != nil
			if !adopted {
				delete(w.states, id)
			}
		}
	}()
	fn()
}

func (w *windowRuntime) dispatchPostCommitDeferredIME(ev postCommitEvent) {
	act := ev.deferredIME
	if act == nil || w.closed || w.presented == nil {
		return
	}
	if !act.settled && (w.focus != act.id || w.hidden || w.frozenTrayPanel() || w.isModalBlocked()) {
		return
	}
	n := w.presented.byID.get(act.id)
	if n == nil || n.kind != kindTextField || n.disabled || n.tf.readOnly {
		return
	}
	switch act.op {
	case deferredIMELeave:
		if ed := w.fieldEdit(n); ed != nil {
			ed.record(editTyping)
			ed.insert(sanitizeFor(n, act.text))
			w.fieldChanged(n, ed)
		}
	case deferredIMEReplace:
		w.applyDeferredIMEReplace(n, act)
	default:
		w.applyDeferredIMEText(n, act)
	}
}

func (w *windowRuntime) applyDeferredIMEText(n *node, act *deferredIMEAction) {
	if a := n.attrs; a != nil && a.dateSegment != nil {
		if a.dateSegment.text != nil {
			a.dateSegment.text(w.nodeContext(n), act.text)
			w.afterHandler(n.owner, causeEvent, n.id)
		}
		return
	}
	ed := w.fieldEdit(n)
	if ed == nil {
		return
	}
	s := sanitizeFor(n, act.text)
	if s == "" && !ed.hasSelection() {
		return
	}
	prev := ed.text
	ed.record(editTyping)
	ed.insert(s)
	w.fieldChanged(n, ed)
	if isEditor(n) && ed.text != prev {
		w.requestCompletion(n, ed, TriggerTyping)
	}
}

func (w *windowRuntime) applyDeferredIMEReplace(n *node, act *deferredIMEAction) {
	if w.composing {
		return
	}
	ed := w.fieldEdit(n)
	if ed == nil {
		return
	}
	t := ed.text
	if act.start < 0 || act.end < act.start || act.end > len(t) ||
		runeFloor(t, act.start) != act.start || runeFloor(t, act.end) != act.end {
		return
	}
	if a := n.attrs; a != nil && a.dateSegment != nil {
		if a.dateSegment.text != nil {
			a.dateSegment.text(w.nodeContext(n), act.text)
			w.afterHandler(n.owner, causeEvent, n.id)
		}
		return
	}
	s := sanitizeFor(n, act.text)
	if t[act.start:act.end] == s {
		return
	}
	ed.replaceRange(editTyping, act.start, act.end, s)
	w.fieldChanged(n, ed)
	if isEditor(n) && ed.text != t {
		w.requestCompletion(n, ed, TriggerTyping)
	}
}

func (w *windowRuntime) dispatchPostCommitTextChange(ev postCommitEvent) {
	if ev.onText != nil {
		ev.onText(w.targetContextDir(ev.owner, ev.dir, ev.th), ev.text)
	}
	if w.closed || ev.ed == nil {
		return
	}
	target := ev.layer
	if w.presented != nil && ev.id != "" {
		if cur := w.presented.byID.get(ev.id); cur != nil && cur.kind == kindTextField {
			target = cur
		}
	}
	if target == nil {
		return
	}
	w.refreshField(target, causeEvent)
	if (ev.ed.text != ev.ed.lastProp || ev.ed.pending.active) && !w.fieldBoundaryDirty(target) {
		if isEditor(target) {
			w.closeCompletion(target, ev.ed)
		}
		if !ev.ed.rollbackPending(ev.ed.lastProp) {
			ev.ed.reset(ev.ed.lastProp)
		}
	}
}

func (w *windowRuntime) dispatchPostCommitDragEnd(ev postCommitEvent) {
	defer func() {
		if !w.interact.isCapturedID(ev.id) {
			w.clearCaptureState(ev.id)
		}
	}()
	if ev.frozen != nil {
		w.dispatchFrozenDragEnd(*ev.frozen, 0, true)
		return
	}
	if w.closed || w.hidden || w.frozenTrayPanel() {
		return
	}
	w.withTempCancelState(ev.id, ev.cancelState, func() {
		if ev.onDrag != nil {
			ev.onDrag(w.targetContextDir(ev.owner, ev.dir, ev.th), ev.drag)
			if !w.closed {
				w.afterHandler(ev.owner, causeEvent, ev.id)
			}
		}
	})
}
