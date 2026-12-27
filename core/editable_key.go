package core

import (
	"errors"
	"runtime"
	"unicode"
	"unicode/utf8"

	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/text"
)

func (r *inputRouter) resolveLiveEditable(id NodeID) *RenderNode {
	n := r.resolveLiveKeyTarget(id)
	if n == nil || n.kind != kindEditableText || n.cold == nil || n.cold.editable == nil || n.cold.editable.state == nil {
		return nil
	}
	return n
}

func (w *Window) finishPasteInputDispatch(completed bool) {
	r := &w.input
	r.leaveInputDispatch()
	if r.dispatchDepth != 0 {
		return
	}
	if completed {
		w.flushPostEventsIfSafe()
		return
	}
	w.wakeIfPendingDeferredWork()
}

func (w *Window) dispatchPasteSync(pd platform.PasteData) (deferred bool) {
	r := &w.input
	in := pendingInput{kind: inputKindPaste, paste: pd}
	if !w.prepareDiscreteInput(in) {
		return false
	}
	if w.pipeline.lifecycle.hasPostEvents() {
		r.pushFrontPendingInput(in)
		return true
	}
	tok := pushActiveUIApp(w.app)
	defer popActiveUIApp(tok)
	r.enterInputDispatch(0, PointerMouse, 0, PointerButtonNone)
	completed := false
	defer func() {
		w.finishPasteInputDispatch(completed)
	}()
	w.dispatchPasteEvent(pd)
	completed = true
	return false
}

func (w *Window) dispatchPasteEvent(pd platform.PasteData) {
	r := &w.input
	t := r.tree()
	if t == nil || r.dispatchRevoked() || !(pd.HasText || pd.Text != "") {
		return
	}
	if !utf8.ValidString(pd.Text) {
		w.reportWindowError(errInvalidUTF8Text)
		return
	}
	fn := r.resolveLiveEditable(w.focus.nodeID)
	if fn == nil || fn.cold.editable.spec.ReadOnly {
		return
	}
	// Cancel any earlier in-flight asynchronous Mod+V reads so the newer
	// synchronous deliverPaste never races or reorders behind stale reads.
	w.bumpActiveEditPasteEpoch()
	st := fn.cold.editable.state
	w.applyEditablePastePayload(t, fn.id, st, pd.Text, w.focus.activeEdit.pasteEpoch, st.pasteEditRev, w.focus.pendingSeq)
}

func (w *Window) dispatchAsyncPasteSync(ap *pendingAsyncPaste) (deferred bool) {
	r := &w.input
	in := pendingInput{kind: inputKindAsyncPaste, asyncPaste: ap}
	if !w.prepareDiscreteInput(in) {
		return false
	}
	if w.pipeline.lifecycle.hasPostEvents() {
		r.pushFrontPendingInput(in)
		return true
	}
	if !w.isPasteContextValid(ap.targetID, ap.origState, ap.capturedEpoch, ap.capturedEditRev, ap.capturedFocusSeq) {
		return false
	}
	tok := pushActiveUIApp(w.app)
	defer popActiveUIApp(tok)
	r.enterInputDispatch(0, PointerMouse, 0, PointerButtonNone)
	completed := false
	defer func() {
		w.finishPasteInputDispatch(completed)
	}()
	if t := r.tree(); t != nil {
		w.applyEditablePastePayload(t, ap.targetID, ap.origState, ap.text, ap.capturedEpoch, ap.capturedEditRev, ap.capturedFocusSeq)
	}
	completed = true
	return false
}

func (w *Window) dispatchTextSync(s string) (deferred bool) {
	r := &w.input
	in := pendingInput{kind: inputKindText, text: s}
	if !w.prepareDiscreteInput(in) {
		return false
	}
	if w.pipeline.lifecycle.hasPostEvents() {
		r.pushFrontPendingInput(in)
		return true
	}
	tok := pushActiveUIApp(w.app)
	defer popActiveUIApp(tok)
	r.enterInputDispatch(0, PointerMouse, 0, PointerButtonNone)
	completed := false
	defer func() {
		r.leaveInputDispatch()
		if r.dispatchDepth != 0 {
			return
		}
		if completed {
			w.flushPostEventsIfSafe()
			return
		}
		w.wakeIfPendingDeferredWork()
	}()
	w.dispatchTextEvent(s)
	completed = true
	return false
}

func (w *Window) dispatchTextEvent(s string) {
	r := &w.input
	t := r.tree()
	if t == nil || r.dispatchRevoked() || s == "" {
		return
	}
	if !utf8.ValidString(s) {
		w.reportWindowError(errInvalidUTF8Text)
		return
	}
	fn := r.resolveLiveEditable(w.focus.nodeID)
	if fn == nil || fn.cold.editable.spec.ReadOnly {
		return
	}
	w.applyEditableInsert(t, fn.id, s, insertMergeKind(s))
}

func insertMergeKind(s string) editMergeKind {
	if s == "" || text.NextGrapheme(s, 0) != len(s) {
		return editMergeNone
	}
	r0, _ := utf8.DecodeRuneInString(s)
	if text.IsLineBreak(r0) || unicode.IsControl(r0) || unicode.IsSpace(r0) {
		return editMergeNone
	}
	return editMergeInsert
}

func (w *Window) fireEditableCallbacks(t *treeStore, targetID NodeID, state *TextFieldState, oldSel TextSelection, textChanged, selChanged bool) {
	r := &w.input
	if !textChanged && !selChanged {
		return
	}
	if textChanged && w.focus.activeEdit.nodeID == targetID && w.focus.activeEdit.state == state {
		w.focus.activeEdit.editedSinceFocus = true
	}
	if textChanged {
		fn := r.resolveLiveEditable(targetID)
		if fn != nil && fn.cold.editable.state == state && fn.cold.editable.spec.OnChange != nil {
			cb := fn.cold.editable.spec.OnChange
			val := state.text
			r.withNodeEventCx(t, fn, func(cx *Cx) {
				cb(cx, val)
			})
		}
	}
	if !selChanged || r.dispatchRevoked() {
		return
	}
	// Re-check liveness, same bound state, and current selection after OnChange.
	fn := r.resolveLiveEditable(targetID)
	if fn == nil || fn.cold.editable.state != state || state.sel == oldSel || fn.cold.editable.spec.OnSelectionChange == nil {
		return
	}
	cb := fn.cold.editable.spec.OnSelectionChange
	sel := state.sel
	r.withNodeEventCx(t, fn, func(cx *Cx) {
		cb(cx, sel)
	})
}

func (w *Window) applyEditableEdit(t *treeStore, targetID NodeID, rng TextRange, inserted string, merge editMergeKind) bool {
	fn := w.input.resolveLiveEditable(targetID)
	if fn == nil {
		return false
	}
	ec := fn.cold.editable
	if ec.spec.ReadOnly {
		return true
	}
	state := ec.state
	oldSel := state.sel
	multi := ec.spec.LineLimits.isMulti()
	allowTab := multi || ec.spec.AcceptsTab
	tChanged, sChanged, accepted, err := state.applyFilteredEdit(rng, inserted, ec.spec.InputFilter, multi, allowTab, merge)
	if err != nil {
		w.reportWindowError(err)
		return true
	}
	if !accepted {
		return true
	}
	w.fireEditableCallbacks(t, targetID, state, oldSel, tChanged, sChanged)
	return true
}

func (w *Window) applyEditableInsert(t *treeStore, targetID NodeID, inserted string, merge editMergeKind) bool {
	fn := w.input.resolveLiveEditable(targetID)
	if fn == nil {
		return false
	}
	rng := fn.cold.editable.state.sel.Range()
	return w.applyEditableEdit(t, targetID, rng, inserted, merge)
}

func (w *Window) applyEditableSelection(t *treeStore, targetID NodeID, nextSel TextSelection, nextAff text.Affinity) {
	fn := w.input.resolveLiveEditable(targetID)
	if fn == nil {
		return
	}
	state := fn.cold.editable.state
	state.checkMutationAllowed("TextFieldState.applyEditableSelection")
	oldSel := state.sel
	nextSel = clampAndSnapSelection(state.text, nextSel)
	if state.setSelectionInternal(nextSel, nextAff) {
		w.fireEditableCallbacks(t, targetID, state, oldSel, false, true)
	}
}

func allowAltTextInput(goos string) bool {
	return goos == "darwin"
}

func textInputModifiersAllowed(mods Modifiers, goos string) bool {
	blocked := ModifierControl | ModifierCommand
	if !allowAltTextInput(goos) {
		blocked |= ModifierAlt
	}
	return mods&blocked == 0
}

func redoYKeyAllowed(goos string) bool {
	return goos != "darwin"
}

func isAllLineBreakOrControl(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if !text.IsLineBreak(r) && !unicode.IsControl(r) {
			return false
		}
	}
	return true
}

func isSinglePrintableKey(k KeyName) bool {
	s := string(k)
	if s == "" {
		return false
	}
	r, sz := utf8.DecodeRuneInString(s)
	return sz == len(s) && unicode.IsPrint(r)
}

// shouldProtectEditableTextKey prevents L4 global bindings from stealing
// plain/Shift Space or single printable character keys from a focused writable
// EditableText, even when KeyEvent.Text is empty (D3980).
func (w *Window) shouldProtectEditableTextKey(focusedID NodeID, focusSeqBefore uint64, ev KeyEvent) bool {
	if w.focus.pendingSeq != focusSeqBefore {
		return false
	}
	if ev.Modifiers != ModifierNone && ev.Modifiers != ModifierShift {
		return false
	}
	if ev.Key != KeySpace && !isSinglePrintableKey(ev.Key) {
		return false
	}
	fn := w.input.resolveLiveEditable(focusedID)
	return fn != nil && !fn.cold.editable.spec.ReadOnly
}

func (w *Window) handleEditableTab(t *treeStore, targetID NodeID, ec *editableCold, outdent bool) bool {
	if !ec.spec.LineLimits.isMulti() {
		if outdent {
			return true
		}
		return w.applyEditableInsert(t, targetID, "\t", editMergeNone)
	}
	state := ec.state
	rng := state.sel.Range()
	if !outdent && !containsLineBreak(state.text[rng.Start:rng.End]) {
		return w.applyEditableInsert(t, targetID, "\t", editMergeNone)
	}
	oldSel := state.sel
	tChanged, sChanged, accepted, err := state.applyBlockIndent(oldSel, outdent, true, ec.spec.InputFilter)
	if err != nil {
		w.reportWindowError(err)
		return true
	}
	if !accepted {
		return true
	}
	w.fireEditableCallbacks(t, targetID, state, oldSel, tChanged, sChanged)
	return true
}

func (w *Window) dispatchKeyL15Editable(t *treeStore, focusedID NodeID, focusSeqBefore uint64, ev KeyEvent) bool {
	if w.input.dispatchRevoked() || w.focus.pendingSeq != focusSeqBefore {
		return false
	}
	fn := w.input.resolveLiveEditable(focusedID)
	if fn == nil {
		return false
	}
	ec := fn.cold.editable
	// Escape always bubbles to L3.5/L5 without entering text filtering.
	if ev.Key == KeyEscape {
		return false
	}
	// Tab / Shift+Tab are mutually exclusive: only writable AcceptsTab fields consume them.
	if ev.Key == KeyTab && (ev.Modifiers == ModifierNone || ev.Modifiers == ModifierShift) {
		if ec.spec.ReadOnly || !ec.spec.AcceptsTab {
			return false
		}
		return w.handleEditableTab(t, fn.id, ec, ev.Modifiers == ModifierShift)
	}
	mod := modKeyForOS(runtime.GOOS)
	word := wordModForOS(runtime.GOOS)
	if ev.Modifiers == mod {
		if consumed := w.handleEditableModKey(t, fn, ec, ev.Key); consumed {
			return true
		}
	}
	if ev.Modifiers == mod|ModifierShift && ev.Key == "z" {
		if !ec.spec.ReadOnly {
			w.applyEditableUndoRedo(t, fn.id, ec.state, true)
		}
		return true
	}
	if handled := w.handleEditableNavOrEditKey(t, fn, ec, ev, mod, word); handled {
		return true
	}
	textIn := ev.Text
	if ev.Key == KeySpace && textIn == "" && ev.Modifiers&(ModifierControl|ModifierAlt|ModifierCommand) == 0 {
		textIn = " "
	}
	if textIn == "" || !textInputModifiersAllowed(ev.Modifiers, runtime.GOOS) {
		return false
	}
	if !utf8.ValidString(textIn) {
		w.reportWindowError(errInvalidUTF8Text)
		return true
	}
	if isAllLineBreakOrControl(textIn) {
		return false
	}
	if ec.spec.ReadOnly {
		return false
	}
	return w.applyEditableInsert(t, fn.id, textIn, insertMergeKind(textIn))
}

func (w *Window) handleEditableModKey(t *treeStore, fn *RenderNode, ec *editableCold, key KeyName) bool {
	return w.handleEditableModKeyForOS(t, fn, ec, key, runtime.GOOS)
}

func (w *Window) handleEditableModKeyForOS(t *treeStore, fn *RenderNode, ec *editableCold, key KeyName, goos string) bool {
	state := ec.state
	switch key {
	case "a":
		w.applyEditableSelection(t, fn.id, TextSelection{Anchor: 0, Focus: len(state.text)}, text.AffinityStrong)
		return true
	case "c":
		if !state.sel.Collapsed() && w.app != nil {
			r := state.sel.Range()
			if err := w.app.writeClipboardTextInternal(state.text[r.Start:r.End]); err != nil {
				w.reportWindowError(err)
			}
		}
		return true
	case "x":
		if ec.spec.ReadOnly || state.sel.Collapsed() {
			return true
		}
		w.cutEditableSelection(t, fn.id, ec)
		return true
	case "v":
		if ec.spec.ReadOnly {
			return true
		}
		w.handleEditablePaste(fn, ec)
		return true
	case "z":
		if !ec.spec.ReadOnly {
			w.applyEditableUndoRedo(t, fn.id, state, false)
		}
		return true
	case "y":
		if redoYKeyAllowed(goos) {
			if !ec.spec.ReadOnly {
				w.applyEditableUndoRedo(t, fn.id, state, true)
			}
			return true
		}
		return false
	case KeyEnter:
		if !ec.spec.LineLimits.isMulti() {
			return false
		}
		if ec.spec.OnSubmit != nil {
			cb := ec.spec.OnSubmit
			w.input.withNodeEventCx(t, fn, cb)
		}
		return true
	default:
		return false
	}
}

func isWritableEditableForState(fn *RenderNode, origState *TextFieldState) bool {
	return fn != nil && fn.cold.editable.state == origState && !fn.cold.editable.spec.ReadOnly
}

func (w *Window) isCutCommitStillValid(targetID NodeID, state *TextFieldState, prep preparedFilteredEdit, prepFocusSeq uint64) bool {
	if w.input.dispatchRevoked() || w.focus.pendingSeq != prepFocusSeq || w.focus.pending.kind != focusIntentNone || w.focus.nodeID != targetID {
		return false
	}
	fn := w.input.resolveLiveEditable(targetID)
	if !isWritableEditableForState(fn, state) {
		return false
	}
	return state.textRev == prep.oldTextRev &&
		state.pasteEditRev == prep.oldPasteEditRev &&
		state.text == prep.oldText &&
		state.sel == prep.oldSel
}

func (w *Window) cutEditableSelection(t *treeStore, targetID NodeID, ec *editableCold) {
	state := ec.state
	prepFocusSeq := w.focus.pendingSeq
	r := state.sel.Range()
	cut := state.text[r.Start:r.End]
	multi := ec.spec.LineLimits.isMulti()
	allowTab := multi || ec.spec.AcceptsTab
	prep, err := state.prepareFilteredEdit(r, "", ec.spec.InputFilter, multi, allowTab)
	if err != nil {
		w.reportWindowError(err)
		return
	}
	if !prep.accepted {
		return
	}
	if w.app != nil {
		if err := w.app.writeClipboardTextInternal(cut); err != nil {
			w.reportWindowError(err)
			return
		}
	}
	if !w.isCutCommitStillValid(targetID, state, prep, prepFocusSeq) {
		return
	}
	tChanged, sChanged := state.commitPreparedEdit(prep, editMergeNone)
	w.fireEditableCallbacks(t, targetID, state, prep.oldSel, tChanged, sChanged)
}

func enclosingComponentSlot(n *RenderNode) *componentSlot {
	for cur := n.parentPtr; cur != nil; cur = cur.parentPtr {
		if cur.kind == kindComponent && cur.flags&flagDead == 0 && cur.cold != nil && cur.cold.comp != nil {
			return cur.cold.comp
		}
	}
	return nil
}

func (w *Window) isPasteContextValid(targetID NodeID, origState *TextFieldState, capturedEpoch, capturedEditRev, capturedFocusSeq uint64) bool {
	return w.isVisibleActive() &&
		w.focus.pendingSeq == capturedFocusSeq &&
		w.focus.pending.kind == focusIntentNone &&
		w.focus.nodeID == targetID &&
		w.focus.activeEdit.pasteEpoch == capturedEpoch &&
		origState.pasteEditRev == capturedEditRev
}

func (w *Window) handleEditablePaste(fn *RenderNode, ec *editableCold) {
	targetID := fn.id
	origState := ec.state
	capturedEpoch := w.focus.activeEdit.pasteEpoch
	capturedEditRev := origState.pasteEditRev
	capturedFocusSeq := w.focus.pendingSeq
	ownerSlot := enclosingComponentSlot(fn)
	reqSeq := w.async.pasteFIFO.allocSeq()
	w.app.readClipboardForWindow(w, targetID, ownerSlot, w.async.ensureCtx(), DataFormatText, func(pkg DataPackage, err error) {
		w.onEditablePasteReadDone(reqSeq, targetID, origState, capturedEpoch, capturedEditRev, capturedFocusSeq, pkg, err)
	})
}

func (w *Window) onEditablePasteReadDone(
	reqSeq uint64,
	targetID NodeID,
	origState *TextFieldState,
	capturedEpoch, capturedEditRev, capturedFocusSeq uint64,
	pkg DataPackage,
	err error,
) {
	fifo := &w.async.pasteFIFO
	if reqSeq < fifo.nextCommitSeq {
		return
	}
	if fifo.ready == nil {
		fifo.ready = make(map[uint64]asyncPasteResult)
	}
	fifo.ready[reqSeq] = asyncPasteResult{
		targetID:         targetID,
		origState:        origState,
		capturedEpoch:    capturedEpoch,
		capturedEditRev:  capturedEditRev,
		capturedFocusSeq: capturedFocusSeq,
		pkg:              pkg,
		err:              err,
	}
	w.flushAsyncPasteFIFO()
}

func (w *Window) flushAsyncPasteFIFO() {
	fifo := &w.async.pasteFIFO
	drained := false
	deferred := false
	for {
		res, ok := fifo.ready[fifo.nextCommitSeq]
		if !ok {
			break
		}
		delete(fifo.ready, fifo.nextCommitSeq)
		fifo.nextCommitSeq++
		drained = true
		if w.processAsyncPasteResult(res) {
			deferred = true
		}
	}
	if len(fifo.ready) == 0 {
		fifo.ready = nil
	}
	if drained && !deferred {
		w.drainPendingInputsAtSafeExit()
	}
}

func (w *Window) processAsyncPasteResult(res asyncPasteResult) (deferred bool) {
	if res.err != nil {
		if !errors.Is(res.err, ErrCanceled) {
			w.reportWindowError(res.err)
		}
		return false
	}
	if !w.isPasteContextValid(res.targetID, res.origState, res.capturedEpoch, res.capturedEditRev, res.capturedFocusSeq) {
		return false
	}
	if !(res.pkg.hasText || res.pkg.Text != "") {
		return false
	}
	if !utf8.ValidString(res.pkg.Text) {
		w.reportWindowError(errInvalidUTF8Text)
		return false
	}
	ap := &pendingAsyncPaste{
		targetID:         res.targetID,
		origState:        res.origState,
		capturedEpoch:    res.capturedEpoch,
		capturedEditRev:  res.capturedEditRev,
		capturedFocusSeq: res.capturedFocusSeq,
		text:             res.pkg.Text,
	}
	r := &w.input
	if !r.canAcceptSyncInput() {
		r.enqueuePendingInput(pendingInput{kind: inputKindAsyncPaste, asyncPaste: ap})
		return true
	}
	return w.dispatchAsyncPasteSync(ap)
}

func (w *Window) applyEditablePastePayload(
	t *treeStore,
	targetID NodeID,
	origState *TextFieldState,
	clipText string,
	capturedEpoch, capturedEditRev, capturedFocusSeq uint64,
) {
	if !w.isPasteContextValid(targetID, origState, capturedEpoch, capturedEditRev, capturedFocusSeq) {
		return
	}
	fn := w.input.resolveLiveEditable(targetID)
	if !isWritableEditableForState(fn, origState) {
		return
	}
	ec := fn.cold.editable
	if ec.spec.OnPaste != nil {
		cb := ec.spec.OnPaste
		handled := false
		w.input.withNodeEventCx(t, fn, func(cx *Cx) {
			handled = cb(cx, PasteEvent{Text: clipText})
		})
		if handled || w.input.dispatchRevoked() || !w.isPasteContextValid(targetID, origState, capturedEpoch, capturedEditRev, capturedFocusSeq) {
			return
		}
		fn = w.input.resolveLiveEditable(targetID)
		if !isWritableEditableForState(fn, origState) {
			return
		}
	}
	if clipText != "" {
		w.applyEditablePasteInsert(t, targetID, clipText)
	}
}

func (w *Window) applyEditablePasteInsert(t *treeStore, targetID NodeID, clipText string) {
	fn := w.input.resolveLiveEditable(targetID)
	if fn == nil {
		return
	}
	ec := fn.cold.editable
	state := ec.state
	rng := state.sel.Range()
	multi := ec.spec.LineLimits.isMulti()
	allowTab := multi || ec.spec.AcceptsTab
	prep, err := state.prepareFilteredEdit(rng, clipText, ec.spec.InputFilter, multi, allowTab)
	if err != nil {
		w.reportWindowError(err)
		return
	}
	if !prep.accepted {
		return
	}
	tChanged, sChanged := state.commitPreparedEditKeepPasteRev(prep, editMergeNone)
	w.fireEditableCallbacks(t, targetID, state, prep.oldSel, tChanged, sChanged)
}

func (w *Window) applyEditableUndoRedo(t *treeStore, targetID NodeID, state *TextFieldState, redo bool) {
	oldText, oldSel := state.text, state.sel
	var ok bool
	if redo {
		ok = state.Redo()
	} else {
		ok = state.Undo()
	}
	if !ok {
		return
	}
	w.fireEditableCallbacks(t, targetID, state, oldSel, state.text != oldText, state.sel != oldSel)
}

func (w *Window) handleEditableNavOrEditKey(t *treeStore, fn *RenderNode, ec *editableCold, ev KeyEvent, mod, word Modifiers) bool {
	switch ev.Key {
	case KeyBackspace:
		return w.handleEditableDelete(t, fn.id, ec, false, ev.Modifiers, word)
	case KeyDelete:
		return w.handleEditableDelete(t, fn.id, ec, true, ev.Modifiers, word)
	case KeyEnter:
		if ev.Modifiers != ModifierNone {
			return false
		}
		if ec.spec.LineLimits.isMulti() {
			if !ec.spec.ReadOnly {
				w.applyEditableInsert(t, fn.id, "\n", editMergeNone)
			}
			return true
		}
		if ec.spec.OnSubmit != nil {
			cb := ec.spec.OnSubmit
			w.input.withNodeEventCx(t, fn, cb)
		}
		return true
	case KeyLeft, KeyRight:
		return w.handleEditableHorizMove(t, fn.id, ec, ev.Key == KeyRight, ev.Modifiers, word)
	case KeyHome, KeyEnd:
		return w.handleEditableHomeEnd(t, fn.id, ec, ev.Key == KeyEnd, ev.Modifiers, mod)
	case KeyUp, KeyDown:
		return w.handleEditableVertMove(t, fn.id, ec, ev.Key == KeyDown, ev.Modifiers)
	default:
		return false
	}
}

func (w *Window) handleEditableDelete(t *treeStore, targetID NodeID, ec *editableCold, forward bool, mods, word Modifiers) bool {
	return w.handleEditableDeleteForOS(t, targetID, ec, forward, mods, word, runtime.GOOS)
}

func (w *Window) handleEditableDeleteForOS(t *treeStore, targetID NodeID, ec *editableCold, forward bool, mods, word Modifiers, goos string) bool {
	if mods != ModifierNone && mods != ModifierShift && mods != word && !(mods == ModifierCommand && goos == "darwin") {
		return false
	}
	if ec.spec.ReadOnly {
		return true
	}
	state := ec.state
	if !state.sel.Collapsed() {
		return w.applyEditableEdit(t, targetID, state.sel.Range(), "", editMergeNone)
	}
	pos := state.sel.Focus
	merge := editMergeNone
	var rng TextRange
	if forward {
		var end int
		switch mods {
		case word:
			end = nextWordBoundary(state.text, pos)
		case ModifierCommand:
			_, end = editableLineBounds(ec, pos, state.affinity)
		default:
			end = text.NextGrapheme(state.text, pos)
			merge = editMergeDelete
		}
		rng = TextRange{Start: pos, End: end}
	} else {
		var start int
		switch mods {
		case word:
			start = prevWordBoundary(state.text, pos)
		case ModifierCommand:
			start, _ = editableLineBounds(ec, pos, state.affinity)
		default:
			start = text.PrevGrapheme(state.text, pos)
			merge = editMergeBackspace
		}
		rng = TextRange{Start: start, End: pos}
	}
	if rng.Empty() {
		return true
	}
	return w.applyEditableEdit(t, targetID, rng, "", merge)
}

func (w *Window) handleEditableHorizMove(t *treeStore, targetID NodeID, ec *editableCold, right bool, mods, word Modifiers) bool {
	shift := mods&ModifierShift != 0
	base := mods &^ ModifierShift
	if base != ModifierNone && base != word && !(base == ModifierCommand && runtime.GOOS == "darwin") {
		return false
	}
	state := ec.state
	if !shift && base == ModifierNone && !state.sel.Collapsed() {
		rng := state.sel.Range()
		target := rng.Start
		if right {
			target = rng.End
		}
		w.applyEditableSelection(t, targetID, CollapsedSelection(target), text.AffinityStrong)
		return true
	}
	pos := state.sel.Focus
	var next int
	nextAff := text.AffinityStrong
	switch {
	case base == ModifierCommand && runtime.GOOS == "darwin":
		next, nextAff = editableLineEdge(ec, pos, state.affinity, right)
	case base == word:
		if right {
			next = nextWordBoundary(state.text, pos)
		} else {
			next = prevWordBoundary(state.text, pos)
		}
	case right:
		next = text.NextGrapheme(state.text, pos)
	default:
		next = text.PrevGrapheme(state.text, pos)
	}
	anchor := next
	if shift {
		anchor = state.sel.Anchor
	}
	w.applyEditableSelection(t, targetID, TextSelection{Anchor: anchor, Focus: next}, nextAff)
	return true
}

func (w *Window) handleEditableHomeEnd(t *treeStore, targetID NodeID, ec *editableCold, toEnd bool, mods, mod Modifiers) bool {
	shift := mods&ModifierShift != 0
	base := mods &^ ModifierShift
	if base != ModifierNone && base != mod {
		return false
	}
	state := ec.state
	var next int
	nextAff := text.AffinityStrong
	if base == mod || !ec.spec.LineLimits.isMulti() {
		if toEnd {
			next = len(state.text)
		}
	} else {
		next, nextAff = editableLineEdge(ec, state.sel.Focus, state.affinity, toEnd)
	}
	anchor := next
	if shift {
		anchor = state.sel.Anchor
	}
	w.applyEditableSelection(t, targetID, TextSelection{Anchor: anchor, Focus: next}, nextAff)
	return true
}

func (ec *editableCold) hasFreshBlocks() bool {
	return ec.spec.LineLimits.isMulti() && ec.blocks != nil && ec.state != nil && ec.layoutTextRev == ec.state.textRev
}

func (w *Window) handleEditableVertMove(t *treeStore, targetID NodeID, ec *editableCold, down bool, mods Modifiers) bool {
	if mods != ModifierNone && mods != ModifierShift {
		return false
	}
	shift := mods&ModifierShift != 0
	state := ec.state
	next := 0
	aff := text.AffinityStrong
	if ec.hasFreshBlocks() {
		dir := -1
		if down {
			dir = 1
		}
		shiftFn := ec.lineShiftFunc(max(ec.resolvedSig.contentW, 0), ec.resolvedSig.scale)
		next, aff = ec.blocks.Vertical(state.sel.Focus, state.affinity, dir, shiftFn)
	} else if ec.spec.LineLimits.isMulti() {
		start, end := currentHardLineBounds(state.text, state.sel.Focus)
		if down {
			next = end
		} else {
			next = start
		}
	} else if down {
		next = len(state.text)
	}
	anchor := next
	if shift {
		anchor = state.sel.Anchor
	}
	w.applyEditableSelection(t, targetID, TextSelection{Anchor: anchor, Focus: next}, aff)
	return true
}

func editableLineBounds(ec *editableCold, pos int, aff text.Affinity) (start, end int) {
	if ec.hasFreshBlocks() {
		return ec.blocks.LineBounds(pos, aff)
	}
	if !ec.spec.LineLimits.isMulti() {
		return 0, len(ec.state.text)
	}
	return currentHardLineBounds(ec.state.text, pos)
}

func editableLineEdge(ec *editableCold, pos int, aff text.Affinity, toEnd bool) (int, text.Affinity) {
	if ec.hasFreshBlocks() {
		start, end := ec.blocks.LineBounds(pos, aff)
		if !toEnd {
			return start, text.AffinityStrong
		}
		k, li, virtual := ec.blocks.LineOf(pos, aff)
		if virtual {
			return end, text.AffinityStrong
		}
		// Prefer AffinityStrong when end stays on the current visual line (hard breaks,
		// BiDi ends, paragraph end); fall back to AffinityBefore only on soft wraps.
		sk, sl, _ := ec.blocks.LineOf(end, text.AffinityStrong)
		if sk == k && sl == li {
			return end, text.AffinityStrong
		}
		nk, nl, _ := ec.blocks.LineOf(end, text.AffinityBefore)
		if nk == k && nl == li {
			return end, text.AffinityBefore
		}
		if end > start {
			return text.PrevGrapheme(ec.state.text, end), text.AffinityStrong
		}
		return end, text.AffinityStrong
	}
	if !ec.spec.LineLimits.isMulti() {
		if toEnd {
			return len(ec.state.text), text.AffinityStrong
		}
		return 0, text.AffinityStrong
	}
	start, end := currentHardLineBounds(ec.state.text, pos)
	if toEnd {
		return end, text.AffinityStrong
	}
	return start, text.AffinityStrong
}

func currentHardLineBounds(s string, pos int) (start, end int) {
	pos = alignOffsetToRuneStart(s, pos)
	start = pos
	for start > 0 {
		r, sz := utf8.DecodeLastRuneInString(s[:start])
		if text.IsLineBreak(r) {
			break
		}
		start -= sz
	}
	end = pos
	for end < len(s) {
		r, sz := utf8.DecodeRuneInString(s[end:])
		if text.IsLineBreak(r) {
			break
		}
		end += sz
	}
	return start, end
}

func isWordRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_'
}

func isWordGrapheme(g string) bool {
	for _, r := range g {
		if isWordRune(r) {
			return true
		}
	}
	return false
}

func prevWordBoundary(s string, pos int) int {
	pos = snapToGraphemeBoundary(s, pos)
	for pos > 0 {
		prev := text.PrevGrapheme(s, pos)
		if isWordGrapheme(s[prev:pos]) {
			break
		}
		pos = prev
	}
	for pos > 0 {
		prev := text.PrevGrapheme(s, pos)
		if !isWordGrapheme(s[prev:pos]) {
			break
		}
		pos = prev
	}
	return pos
}

func nextWordBoundary(s string, pos int) int {
	pos = snapToGraphemeBoundary(s, pos)
	for pos < len(s) {
		next := text.NextGrapheme(s, pos)
		if isWordGrapheme(s[pos:next]) {
			break
		}
		pos = next
	}
	for pos < len(s) {
		next := text.NextGrapheme(s, pos)
		if !isWordGrapheme(s[pos:next]) {
			break
		}
		pos = next
	}
	return pos
}
