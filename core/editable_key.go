package core

import (
	"errors"
	"math"
	"runtime"
	"unicode"
	"unicode/utf8"

	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/text"
)

const editablePageScrollRatio float32 = 0.9

func (r *inputRouter) resolveLiveEditable(id NodeID) *RenderNode {
	n := r.resolveLiveKeyTarget(id)
	if n == nil || n.kind != kindEditableText || n.cold == nil || n.cold.editable == nil || n.cold.editable.state == nil {
		return nil
	}
	return n
}

func hasTextInputHandler(fn *RenderNode) bool {
	return fn != nil && fn.kind == kindDiv && fn.flags&(flagDead|flagDisabled) == 0 &&
		fn.cold != nil && fn.cold.interact != nil && fn.cold.interact.onTextInput != nil
}

func hasPasteHandler(fn *RenderNode) bool {
	return fn != nil && fn.kind == kindDiv && fn.flags&(flagDead|flagDisabled) == 0 &&
		fn.cold != nil && fn.cold.interact != nil && fn.cold.interact.onPaste != nil
}

func printableKeyText(ev KeyEvent) string {
	if ev.Key == KeySpace && ev.Text == "" && ev.Modifiers&(ModifierControl|ModifierAlt|ModifierCommand) == 0 {
		return " "
	}
	return ev.Text
}

func (w *Window) dispatchPasteSync(pd platform.PasteData) (deferred bool) {
	r := &w.input
	in := pendingInput{kind: inputKindPaste, paste: pd}
	if !w.prepareDiscreteInput(in) {
		return false
	}
	if w.shouldDeferDiscreteInput() {
		r.pushFrontPendingInput(in)
		return true
	}
	tok := pushActiveUIApp(w.app)
	defer popActiveUIApp(tok)
	prevKind := r.enterInputDispatchWithKind(inputKindPaste, 0, PointerMouse, 0, PointerButtonNone)
	completed := false
	defer func() {
		w.finishInputDispatch(completed)
		r.popInputKind(prevKind)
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
	r.clearEditableClickRecord()
	if !utf8.ValidString(pd.Text) {
		w.reportWindowError(errInvalidUTF8Text)
		return
	}
	if fn := r.resolveLiveEditable(w.focus.nodeID); fn != nil {
		if fn.cold.editable.spec.ReadOnly {
			return
		}
		// Cancel any earlier in-flight asynchronous Mod+V reads so the newer
		// synchronous deliverPaste never races or reorders behind stale reads.
		w.bumpActiveEditPasteEpoch()
		st := fn.cold.editable.state
		w.applyEditablePastePayload(t, pasteContext{
			targetID: fn.id,
			state:    st,
			epoch:    w.focus.activeEdit.pasteEpoch,
			editRev:  st.pasteEditRev,
			focusSeq: w.focus.pendingSeq,
		}, pd.Text)
		return
	}
	if divFn := r.resolveLiveKeyTarget(w.focus.nodeID); hasPasteHandler(divFn) {
		w.bumpActiveEditPasteEpoch()
		w.applyDivPastePayload(t, pasteContext{
			targetID: divFn.id,
			epoch:    w.focus.nextPasteEpoch,
			focusSeq: w.focus.pendingSeq,
		}, pd.Text)
	}
}

func (w *Window) dispatchAsyncPasteSync(ap *pendingAsyncPaste) (deferred bool) {
	r := &w.input
	in := pendingInput{kind: inputKindAsyncPaste, asyncPaste: ap}
	if !w.prepareDiscreteInput(in) {
		return false
	}
	if w.shouldDeferDiscreteInput() {
		r.pushFrontPendingInput(in)
		return true
	}
	if !w.isPasteContextValid(ap.pasteContext) {
		return false
	}
	tok := pushActiveUIApp(w.app)
	defer popActiveUIApp(tok)
	prevKind := r.enterInputDispatchWithKind(inputKindAsyncPaste, 0, PointerMouse, 0, PointerButtonNone)
	completed := false
	defer func() {
		w.finishInputDispatch(completed)
		r.popInputKind(prevKind)
	}()
	if t := r.tree(); t != nil {
		if ap.state == nil {
			w.applyDivPastePayload(t, ap.pasteContext, ap.text)
		} else {
			w.applyEditablePastePayload(t, ap.pasteContext, ap.text)
		}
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
	if w.shouldDeferDiscreteInput() {
		r.pushFrontPendingInput(in)
		return true
	}
	tok := pushActiveUIApp(w.app)
	defer popActiveUIApp(tok)
	prevKind := r.enterInputDispatchWithKind(inputKindText, 0, PointerMouse, 0, PointerButtonNone)
	completed := false
	defer func() {
		w.finishInputDispatch(completed)
		r.popInputKind(prevKind)
	}()
	w.dispatchTextEvent(s)
	completed = true
	return false
}

// dispatchTextEvent inserts s into the focused text target. An event without an
// eligible target has no side effects, not even a UTF-8 report.
func (w *Window) dispatchTextEvent(s string) {
	r := &w.input
	t := r.tree()
	if t == nil || r.dispatchRevoked() || s == "" {
		return
	}
	fn := r.resolveLiveEditable(w.focus.nodeID)
	editable := fn != nil
	if editable {
		if fn.cold.editable.spec.ReadOnly {
			return
		}
	} else {
		fn = r.resolveLiveKeyTarget(w.focus.nodeID)
		if !hasTextInputHandler(fn) || isAllLineBreakOrControl(s) {
			return
		}
	}
	if w.hasPendingFocusLeaving(fn.id) {
		return
	}
	r.clearEditableClickRecord()
	if !utf8.ValidString(s) {
		w.reportWindowError(errInvalidUTF8Text)
		return
	}
	if editable {
		w.applyEditableInsert(t, fn.id, s, insertMergeKind(s))
		return
	}
	cb := fn.cold.interact.onTextInput
	r.withNodeEventCx(t, fn, func(cx *Cx) {
		cb(cx, s)
	})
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
	w.fireEditableCallbacksWithReveal(t, targetID, state, oldSel, textChanged, selChanged, true)
}

func (w *Window) fireEditableCallbacksWithReveal(t *treeStore, targetID NodeID, state *TextFieldState, oldSel TextSelection, textChanged, selChanged, revealCaret bool) {
	r := &w.input
	if !textChanged && !selChanged {
		return
	}
	if revealCaret {
		if fn := r.resolveLiveEditable(targetID); fn != nil && fn.cold.editable.state == state && fn.cold.editable.effectiveMultiLine() {
			w.enqueueRevealEditableCaret(targetID)
		}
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

// applyEditableEditResult is the shared editing entry point. An accepted edit
// that does not come from the IME ends the composition on targetID first, so its
// queued events cannot replay against the replaced document.
func (w *Window) applyEditableEditResult(t *treeStore, targetID NodeID, rng TextRange, inserted string, merge editMergeKind) (handled, accepted bool, err error) {
	fn := w.input.resolveLiveEditable(targetID)
	if fn == nil {
		return false, false, nil
	}
	ec := fn.cold.editable
	if ec.spec.ReadOnly {
		return true, false, nil
	}
	state := ec.state
	multi := ec.spec.LineLimits.isMulti()
	allowTab := multi || ec.spec.AcceptsTab
	prep, err := state.prepareFilteredEdit(rng, inserted, ec.spec.InputFilter, multi, allowTab)
	if err != nil {
		return true, false, err
	}
	if !prep.accepted {
		return true, false, nil
	}
	if !w.ime.inIMEEdit && w.ime.comp.active && w.ime.comp.nodeID == targetID {
		w.breakActiveCompositionExternal(t, targetID)
		merge = editMergeNone
	}
	var tChanged, sChanged bool
	ec.withStrictEditMutation(w, targetID, state, func() bool {
		tChanged, sChanged = state.commitPreparedEdit(prep, merge)
		return tChanged
	})
	if tChanged || sChanged {
		w.recordEditableMutationOrigin(targetID, state)
	}
	w.fireEditableCallbacks(t, targetID, state, prep.oldSel, tChanged, sChanged)
	return true, true, nil
}

func (w *Window) applyEditableEdit(t *treeStore, targetID NodeID, rng TextRange, inserted string, merge editMergeKind) bool {
	handled, _, err := w.applyEditableEditResult(t, targetID, rng, inserted, merge)
	if err != nil {
		w.reportWindowError(err)
	}
	return handled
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
	w.applyEditableSelectionMode(t, targetID, nextSel, nextAff, false, 0, true)
}

func (w *Window) applyEditableSelectionMode(
	t *treeStore,
	targetID NodeID,
	nextSel TextSelection,
	nextAff text.Affinity,
	keepPreferredX bool,
	preferredX float32,
	revealCaret bool,
) {
	w.applyEditableSelectionModeWithOldSel(t, targetID, nextSel, nextAff, keepPreferredX, preferredX, revealCaret, false, TextSelection{})
}

func (w *Window) applyEditableSelectionModeWithOldSel(
	t *treeStore,
	targetID NodeID,
	nextSel TextSelection,
	nextAff text.Affinity,
	keepPreferredX bool,
	preferredX float32,
	revealCaret bool,
	useOverrideOldSel bool,
	overrideOldSel TextSelection,
) {
	fn := w.input.resolveLiveEditable(targetID)
	if fn == nil {
		return
	}
	ec := fn.cold.editable
	state := ec.state
	state.checkMutationAllowed("TextFieldState.applyEditableSelection")
	oldSel := state.sel
	if useOverrideOldSel {
		oldSel = overrideOldSel
	}
	nextSel = clampAndSnapSelection(state.text, nextSel)
	changed := state.setSelectionInternal(nextSel, nextAff)
	if keepPreferredX {
		env := ec.resolvedSig.env
		if !ec.resolved {
			env = w.pipeline.textLayoutEnv(ec.textScaleFixed)
		}
		ec.setPreferredX(preferredX, env)
	} else {
		ec.clearPreferredX()
	}
	effectiveChanged := changed || (useOverrideOldSel && state.sel != oldSel)
	if effectiveChanged {
		w.recordEditableMutationOrigin(targetID, state)
		w.fireEditableCallbacksWithReveal(t, targetID, state, oldSel, false, true, revealCaret)
		return
	}
	if revealCaret && ec.effectiveMultiLine() {
		w.enqueueRevealEditableCaret(targetID)
	}
}

func isEditableNonTextKey(k KeyName) bool {
	switch k {
	case KeyLeft, KeyRight, KeyUp, KeyDown, KeyHome, KeyEnd, KeyPageUp, KeyPageDown,
		KeyBackspace, KeyDelete, KeyInsert, KeyEnter, KeyTab, KeyEscape, KeyMenu,
		KeyF1, KeyF2, KeyF3, KeyF4, KeyF5, KeyF6, KeyF7, KeyF8, KeyF9, KeyF10, KeyF11, KeyF12:
		return true
	default:
		return false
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
// EditableText or Div with OnTextInput, even when KeyEvent.Text is empty (D3980).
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
	if fn := w.input.resolveLiveEditable(focusedID); fn != nil {
		return !fn.cold.editable.spec.ReadOnly
	}
	return hasTextInputHandler(w.input.resolveLiveKeyTarget(focusedID))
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
	var tChanged, sChanged, accepted bool
	var err error
	ec.withStrictEditMutation(w, targetID, state, func() bool {
		tChanged, sChanged, accepted, err = state.applyBlockIndent(oldSel, outdent, true, ec.spec.InputFilter)
		return tChanged
	})
	if err != nil {
		w.reportWindowError(err)
		return true
	}
	if !accepted {
		return true
	}
	if tChanged || sChanged {
		w.recordEditableMutationOrigin(targetID, state)
	}
	w.fireEditableCallbacks(t, targetID, state, oldSel, tChanged, sChanged)
	return true
}

func (w *Window) dispatchKeyL15Editable(t *treeStore, focusedID NodeID, focusSeqBefore uint64, ev KeyEvent) bool {
	return w.dispatchKeyL15EditableForOS(t, focusedID, focusSeqBefore, ev, runtime.GOOS)
}

func (w *Window) dispatchKeyL15EditableForOS(t *treeStore, focusedID NodeID, focusSeqBefore uint64, ev KeyEvent, goos string) bool {
	if w.input.dispatchRevoked() || w.focus.pendingSeq != focusSeqBefore {
		return false
	}
	mod := modKeyForOS(goos)
	word := wordModForOS(goos)
	fn := w.input.resolveLiveEditable(focusedID)
	if fn == nil {
		return w.dispatchKeyL15Div(t, focusedID, ev, mod, goos)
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
	if ev.Modifiers == mod {
		if consumed := w.handleEditableModKeyEventForOS(t, fn, ec, ev, goos); consumed {
			return true
		}
	}
	if ev.Modifiers == mod|ModifierShift && ev.Key == "z" {
		if !ec.spec.ReadOnly {
			w.applyEditableUndoRedo(t, fn, ec, true)
		}
		return true
	}
	if handled := w.handleEditableNavOrEditKeyForOS(t, fn, ec, ev, mod, word, goos); handled {
		return true
	}
	if isEditableNonTextKey(ev.Key) {
		return false
	}
	textIn := printableKeyText(ev)
	if textIn == "" || !textInputModifiersAllowed(ev.Modifiers, goos) {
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

func (w *Window) dispatchKeyL15Div(t *treeStore, focusedID NodeID, ev KeyEvent, mod Modifiers, goos string) bool {
	divFn := w.input.resolveLiveKeyTarget(focusedID)
	if divFn == nil || divFn.kind != kindDiv {
		return false
	}
	if ev.Modifiers == mod && ev.Key == "v" && hasPasteHandler(divFn) {
		w.handleDivPaste(divFn)
		return true
	}
	if !hasTextInputHandler(divFn) || isEditableNonTextKey(ev.Key) {
		return false
	}
	textIn := printableKeyText(ev)
	if textIn == "" || !textInputModifiersAllowed(ev.Modifiers, goos) {
		return false
	}
	if !utf8.ValidString(textIn) {
		w.reportWindowError(errInvalidUTF8Text)
		return true
	}
	if isAllLineBreakOrControl(textIn) {
		return false
	}
	cb := divFn.cold.interact.onTextInput
	w.input.withNodeEventCx(t, divFn, func(cx *Cx) {
		cb(cx, textIn)
	})
	return true
}

func (w *Window) handleEditableModKey(t *treeStore, fn *RenderNode, ec *editableCold, key KeyName) bool {
	return w.handleEditableModKeyForOS(t, fn, ec, key, runtime.GOOS)
}

func (w *Window) handleEditableModKeyForOS(t *treeStore, fn *RenderNode, ec *editableCold, key KeyName, goos string) bool {
	return w.handleEditableModKeyEventForOS(t, fn, ec, KeyEvent{Key: key}, goos)
}

func (w *Window) handleEditableModKeyEventForOS(t *treeStore, fn *RenderNode, ec *editableCold, ev KeyEvent, goos string) bool {
	state := ec.state
	switch ev.Key {
	case "a":
		if ev.Repeat {
			return true
		}
		w.applyEditableSelection(t, fn.id, TextSelection{Anchor: 0, Focus: len(state.text)}, text.AffinityStrong)
		return true
	case "c":
		if ev.Repeat {
			return true
		}
		if editableIsSecure(fn) {
			return true
		}
		if !state.sel.Collapsed() && w.app != nil {
			r := state.sel.Range()
			if err := w.app.writeClipboardTextInternal(state.text[r.Start:r.End]); err != nil {
				w.reportWindowError(err)
			}
		}
		return true
	case "x":
		if ev.Repeat {
			return true
		}
		if ec.spec.ReadOnly || state.sel.Collapsed() || editableIsSecure(fn) {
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
			w.applyEditableUndoRedo(t, fn, ec, false)
		}
		return true
	case "y":
		if redoYKeyAllowed(goos) {
			if !ec.spec.ReadOnly {
				w.applyEditableUndoRedo(t, fn, ec, true)
			}
			return true
		}
		return false
	case KeyEnter:
		if !ec.spec.LineLimits.isMulti() {
			return false
		}
		if ev.Repeat {
			return true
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

// isCutCommitStillValid compares secureGen because a callback can turn the
// field secure and back before the recheck runs.
func (w *Window) isCutCommitStillValid(targetID NodeID, state *TextFieldState, prep preparedFilteredEdit, prepFocusSeq, prepSecureGen uint64) bool {
	if w.input.dispatchRevoked() || w.focus.pendingSeq != prepFocusSeq || w.focus.pending.kind != focusIntentNone || w.focus.nodeID != targetID {
		return false
	}
	fn := w.input.resolveLiveEditable(targetID)
	if !isWritableEditableForState(fn, state) {
		return false
	}
	if editableIsSecure(fn) || fn.editableCold().secureGen != prepSecureGen {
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
	prepSecureGen := ec.secureGen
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
	if !w.isCutCommitStillValid(targetID, state, prep, prepFocusSeq, prepSecureGen) {
		return
	}
	if w.app != nil {
		if err := w.app.writeClipboardTextInternal(cut); err != nil {
			w.reportWindowError(err)
			return
		}
	}
	if !w.isCutCommitStillValid(targetID, state, prep, prepFocusSeq, prepSecureGen) {
		return
	}
	var tChanged, sChanged bool
	ec.withStrictEditMutation(w, targetID, state, func() bool {
		tChanged, sChanged = state.commitPreparedEdit(prep, editMergeNone)
		return tChanged
	})
	if tChanged || sChanged {
		w.recordEditableMutationOrigin(targetID, state)
	}
	w.fireEditableCallbacks(t, targetID, state, prep.oldSel, tChanged, sChanged)
}

func (w *Window) isPasteContextValid(pc pasteContext) bool {
	if !w.isVisibleActive() ||
		w.focus.pendingSeq != pc.focusSeq ||
		w.focus.pending.kind != focusIntentNone ||
		w.focus.nodeID != pc.targetID {
		return false
	}
	if pc.state == nil {
		t := w.input.tree()
		return t != nil &&
			w.focus.nextPasteEpoch == pc.epoch &&
			nodeEligibleForKeyInput(t, t.arena.resolve(pc.targetID)) &&
			hasPasteHandler(t.arena.resolve(pc.targetID))
	}
	return w.focus.activeEdit.pasteEpoch == pc.epoch &&
		pc.state.pasteEditRev == pc.editRev
}

func (w *Window) isPasteEntryDeadOrInvalid(e *asyncPasteEntry) bool {
	if !w.isPasteContextValid(e.ctx) {
		return true
	}
	return !e.ready && (e.op == nil || e.op.settled.Load())
}

func (w *Window) pruneInvalidPasteQueue() {
	q := w.async.pasteQueue
	if len(q) == 0 {
		return
	}
	keep := q[:0]
	for _, e := range q {
		if w.isPasteEntryDeadOrInvalid(e) {
			e.abort()
			continue
		}
		keep = append(keep, e)
	}
	clear(q[len(keep):])
	if len(keep) == 0 {
		w.async.pasteQueue = nil
		return
	}
	w.async.pasteQueue = keep
}

func (w *Window) popPasteQueueHead() *asyncPasteEntry {
	q := w.async.pasteQueue
	head := q[0]
	copy(q, q[1:])
	q[len(q)-1] = nil
	if len(q) == 1 {
		w.async.pasteQueue = nil
	} else {
		w.async.pasteQueue = q[:len(q)-1]
	}
	return head
}

func (w *Window) enqueueAsyncPaste(targetID NodeID, pc pasteContext) {
	w.pruneInvalidPasteQueue()
	entry := &asyncPasteEntry{ctx: pc}
	op := w.app.newClipboardReadOpForWindow(w, targetID, nil, w.async.ensureCtx(), DataFormatText, func(pkg DataPackage, err error) {
		w.onEditablePasteReadDone(entry, pkg, err)
	})
	if op == nil {
		return
	}
	entry.op = op
	w.async.pasteQueue = append(w.async.pasteQueue, entry)
	w.app.startClipboardRead(op)
}

func (w *Window) handleEditablePaste(fn *RenderNode, ec *editableCold) {
	w.enqueueAsyncPaste(fn.id, pasteContext{
		targetID: fn.id,
		state:    ec.state,
		epoch:    w.focus.activeEdit.pasteEpoch,
		editRev:  ec.state.pasteEditRev,
		focusSeq: w.focus.pendingSeq,
	})
}

func (w *Window) handleDivPaste(fn *RenderNode) {
	w.enqueueAsyncPaste(fn.id, pasteContext{
		targetID: fn.id,
		epoch:    w.focus.nextPasteEpoch,
		focusSeq: w.focus.pendingSeq,
	})
}

func (w *Window) applyDivPastePayload(t *treeStore, pc pasteContext, clipText string) {
	if !w.isPasteContextValid(pc) {
		return
	}
	fn := w.input.resolveLiveKeyTarget(pc.targetID)
	if !hasPasteHandler(fn) {
		return
	}
	cb := fn.cold.interact.onPaste
	w.input.withNodeEventCx(t, fn, func(cx *Cx) {
		_ = cb(cx, PasteEvent{Text: clipText})
	})
}

func (w *Window) onEditablePasteReadDone(entry *asyncPasteEntry, pkg DataPackage, err error) {
	entry.pkg = pkg
	entry.err = err
	entry.ready = true
	w.flushAsyncPasteQueue()
}

func (w *Window) flushAsyncPasteQueue() {
	if w.async.pasteQueueFlushing {
		return
	}
	w.async.pasteQueueFlushing = true
	drained := false
	func() {
		defer func() {
			w.async.pasteQueueFlushing = false
		}()
		for len(w.async.pasteQueue) > 0 {
			head := w.async.pasteQueue[0]
			if !head.ready {
				if w.isPasteEntryDeadOrInvalid(head) {
					w.popPasteQueueHead().abort()
					continue
				}
				break
			}
			w.popPasteQueueHead()
			drained = true
			w.processAsyncPasteResult(head)
		}
	}()
	if drained {
		w.drainPendingInputsAtSafeExit()
	}
}

func (w *Window) processAsyncPasteResult(entry *asyncPasteEntry) {
	if !w.isPasteContextValid(entry.ctx) {
		return
	}
	if entry.err != nil {
		if !errors.Is(entry.err, ErrCanceled) {
			w.reportWindowError(entry.err)
		}
		return
	}
	if !(entry.pkg.hasText || entry.pkg.Text != "") {
		return
	}
	if !utf8.ValidString(entry.pkg.Text) {
		w.reportWindowError(errInvalidUTF8Text)
		return
	}
	ap := &pendingAsyncPaste{
		pasteContext: entry.ctx,
		text:         entry.pkg.Text,
	}
	r := &w.input
	if !r.canAcceptSyncInput() {
		r.enqueuePendingInput(pendingInput{kind: inputKindAsyncPaste, asyncPaste: ap})
		return
	}
	_ = w.dispatchAsyncPasteSync(ap)
}

func (w *Window) applyEditablePastePayload(t *treeStore, pc pasteContext, clipText string) {
	if !w.isPasteContextValid(pc) {
		return
	}
	fn := w.input.resolveLiveEditable(pc.targetID)
	if !isWritableEditableForState(fn, pc.state) {
		return
	}
	ec := fn.cold.editable
	if ec.spec.OnPaste != nil {
		cb := ec.spec.OnPaste
		handled := false
		w.input.withNodeEventCx(t, fn, func(cx *Cx) {
			handled = cb(cx, PasteEvent{Text: clipText})
		})
		if handled || w.input.dispatchRevoked() || !w.isPasteContextValid(pc) {
			return
		}
		fn = w.input.resolveLiveEditable(pc.targetID)
		if !isWritableEditableForState(fn, pc.state) {
			return
		}
	}
	if clipText != "" {
		w.applyEditablePasteInsert(t, pc.targetID, clipText)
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
	w.breakActiveCompositionExternal(t, targetID)
	var tChanged, sChanged bool
	ec.withStrictEditMutation(w, targetID, state, func() bool {
		tChanged, sChanged = state.commitPreparedEditKeepPasteRev(prep, editMergeNone)
		return tChanged
	})
	if tChanged || sChanged {
		w.recordEditableMutationOrigin(targetID, state)
	}
	w.fireEditableCallbacks(t, targetID, state, prep.oldSel, tChanged, sChanged)
}

func (w *Window) applyEditableUndoRedo(t *treeStore, fn *RenderNode, ec *editableCold, redo bool) {
	targetID, state := fn.id, ec.state
	oldText, oldSel := state.text, state.sel
	var ok, tChanged bool
	ec.withStrictHistoryMutation(w, targetID, state, func() bool {
		if redo {
			ok = state.redoInternal()
		} else {
			ok = state.undoInternal()
		}
		tChanged = state.text != oldText
		return tChanged
	})
	if !ok {
		return
	}
	sChanged := state.sel != oldSel
	if tChanged || sChanged {
		w.recordEditableMutationOrigin(targetID, state)
	}
	w.fireEditableCallbacks(t, targetID, state, oldSel, tChanged, sChanged)
}

func (w *Window) handleEditableNavOrEditKeyForOS(t *treeStore, fn *RenderNode, ec *editableCold, ev KeyEvent, mod, word Modifiers, goos string) bool {
	switch ev.Key {
	case KeyBackspace:
		return w.handleEditableDeleteForOS(t, fn.id, ec, false, ev.Modifiers, word, goos)
	case KeyDelete:
		return w.handleEditableDeleteForOS(t, fn.id, ec, true, ev.Modifiers, word, goos)
	case KeyEnter:
		if ev.Modifiers != ModifierNone {
			return false
		}
		if ec.effectiveMultiLine() {
			if !ec.spec.ReadOnly {
				w.applyEditableInsert(t, fn.id, "\n", editMergeNone)
			}
			return true
		}
		if ev.Repeat {
			return true
		}
		if ec.spec.OnSubmit != nil {
			cb := ec.spec.OnSubmit
			w.input.withNodeEventCx(t, fn, cb)
		}
		return true
	case KeyLeft, KeyRight:
		return w.handleEditableHorizMoveForOS(t, fn.id, ec, ev.Key == KeyRight, ev.Modifiers, word, goos)
	case KeyHome, KeyEnd:
		return w.handleEditableHomeEndForOS(t, fn, ec, ev.Key == KeyEnd, ev.Modifiers, mod, goos)
	case KeyUp, KeyDown:
		return w.handleEditableVertMoveForOS(t, fn, ec, ev.Key == KeyDown, ev.Modifiers, goos)
	case KeyPageUp, KeyPageDown:
		return w.handleEditablePageMoveForOS(t, fn, ec, ev.Key == KeyPageDown, ev.Modifiers, goos)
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
			end = editableNextWordBoundary(state.text, pos, ec.obscured)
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
			start = editablePrevWordBoundary(state.text, pos, ec.obscured)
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

func (w *Window) handleEditableHorizMoveForOS(t *treeStore, targetID NodeID, ec *editableCold, right bool, mods, word Modifiers, goos string) bool {
	shift := mods&ModifierShift != 0
	base := mods &^ ModifierShift
	if base != ModifierNone && base != word && !(base == ModifierCommand && goos == "darwin") {
		return false
	}
	state := ec.state
	if !shift && base == ModifierNone && !state.sel.Collapsed() {
		rng := state.sel.Range()
		target := rng.Start
		if right {
			target = rng.End
		}
		w.applyEditableSelectionMode(t, targetID, CollapsedSelection(target), text.AffinityStrong, false, 0, true)
		return true
	}
	pos := state.sel.Focus
	var next int
	nextAff := text.AffinityStrong
	switch {
	case base == ModifierCommand && goos == "darwin":
		next, nextAff = editableLineEdge(ec, pos, state.affinity, right)
	case base == word:
		if right {
			next = editableNextWordBoundary(state.text, pos, ec.obscured)
		} else {
			next = editablePrevWordBoundary(state.text, pos, ec.obscured)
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
	w.applyEditableSelectionMode(t, targetID, TextSelection{Anchor: anchor, Focus: next}, nextAff, false, 0, true)
	return true
}

func (w *Window) scrollEditableViewportBy(t *treeStore, n *RenderNode, targetY float32) {
	w.cancelPendingEditableReveal(n.id)
	sc := n.scrollCold()
	if sc == nil || n.flags&flagScrollable == 0 || !sc.canScrollY {
		return
	}
	nextY := clampScrollAxis(targetY, sc.min.Y, sc.max.Y)
	if nextY == sc.offset.Y {
		return
	}
	sc.offset.Y = nextY
	t.markScrollOffsetDirty(n)
	w.pipeline.markScrollPrevDirty(n)
	w.scroll.offsetsDirty = true
	w.wakeIfNeedsNextFrame()
}

func (w *Window) handleEditableHomeEndForOS(t *treeStore, fn *RenderNode, ec *editableCold, toEnd bool, mods, mod Modifiers, goos string) bool {
	shift := mods&ModifierShift != 0
	base := mods &^ ModifierShift
	state := ec.state
	if goos == "darwin" {
		if base != ModifierNone {
			return false
		}
		if !shift {
			if ec.effectiveMultiLine() {
				targetY := -float32(math.MaxFloat32)
				if toEnd {
					targetY = math.MaxFloat32
				}
				w.scrollEditableViewportBy(t, fn, targetY)
			}
			return true
		}
		next := 0
		if toEnd {
			next = len(state.text)
		}
		w.applyEditableSelectionMode(t, fn.id, TextSelection{Anchor: state.sel.Anchor, Focus: next}, text.AffinityStrong, false, 0, true)
		return true
	}
	if base != ModifierNone && base != mod {
		return false
	}
	var next int
	nextAff := text.AffinityStrong
	if base == mod || !ec.effectiveMultiLine() {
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
	w.applyEditableSelectionMode(t, fn.id, TextSelection{Anchor: anchor, Focus: next}, nextAff, false, 0, true)
	return true
}

func (ec *editableCold) hasFreshBlocks() bool {
	return ec.effectiveMultiLine() && ec.blocks != nil && ec.state != nil && ec.layoutTextRev == ec.state.textRev
}

func editableVerticalStepCrossesBoundary(b *text.Blocks, i int, a text.Affinity, dir int) bool {
	k, li, virtual := b.LineOf(i, a)
	globalLine := 0
	for p := range k {
		para, _, _ := b.Paragraph(p)
		globalLine += len(para.Lines)
	}
	if virtual {
		para, _, _ := b.Paragraph(k)
		globalLine += len(para.Lines)
	} else {
		globalLine += li
	}
	totalLines := b.LineCount()
	if _, _, hasVirtual := b.LineOf(len(b.Text()), text.AffinityStrong); hasVirtual {
		totalLines++
	}
	target := globalLine + dir
	return target < 0 || target >= totalLines
}

func (w *Window) moveEditableCaretByLines(t *treeStore, targetID NodeID, ec *editableCold, dir int, shift bool) {
	state := ec.state
	scale := normalizeScale(ec.resolvedSig.scale)
	shiftFn := ec.lineShiftFunc(max(ec.resolvedSig.contentW, 0), scale)
	logicalX, ok := ec.activePreferredX()
	if !ok {
		cxPx, _ := ec.blocks.Caret(state.sel.Focus, state.affinity, shiftFn)
		logicalX = cxPx / scale
	}
	hitBoundary := editableVerticalStepCrossesBoundary(ec.blocks, state.sel.Focus, state.affinity, dir)
	next, aff := ec.blocks.VerticalAt(state.sel.Focus, state.affinity, dir, logicalX*scale, shiftFn)
	anchor := next
	if shift {
		anchor = state.sel.Anchor
	}
	w.applyEditableSelectionMode(t, targetID, TextSelection{Anchor: anchor, Focus: next}, aff, !hitBoundary, logicalX, true)
}

func (w *Window) handleEditableVertMoveForOS(t *treeStore, fn *RenderNode, ec *editableCold, down bool, mods Modifiers, goos string) bool {
	shift := mods&ModifierShift != 0
	base := mods &^ ModifierShift
	state := ec.state
	if base == ModifierCommand && goos == "darwin" {
		next := 0
		if down {
			next = len(state.text)
		}
		anchor := next
		if shift {
			anchor = state.sel.Anchor
		}
		w.applyEditableSelectionMode(t, fn.id, TextSelection{Anchor: anchor, Focus: next}, text.AffinityStrong, false, 0, true)
		return true
	}
	if base != ModifierNone {
		return false
	}
	if ec.hasFreshBlocks() {
		dir := -1
		if down {
			dir = 1
		}
		w.moveEditableCaretByLines(t, fn.id, ec, dir, shift)
		return true
	}
	next := 0
	if ec.effectiveMultiLine() {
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
	w.applyEditableSelectionMode(t, fn.id, TextSelection{Anchor: anchor, Focus: next}, text.AffinityStrong, false, 0, true)
	return true
}

func editablePageHeight(fn *RenderNode) float32 {
	var viewportH float32
	if sc := fn.scrollCold(); sc != nil && sc.viewport.Height > 0 {
		viewportH = sc.viewport.Height
	} else {
		viewportH = editableContentRect(fn).Height
	}
	return max(float32(1), viewportH*editablePageScrollRatio)
}

func (w *Window) handleEditablePageMoveForOS(t *treeStore, fn *RenderNode, ec *editableCold, down bool, mods Modifiers, goos string) bool {
	shift := mods&ModifierShift != 0
	base := mods &^ ModifierShift
	if goos == "darwin" {
		if base != ModifierNone && base != ModifierAlt {
			return false
		}
	} else if base != ModifierNone {
		return false
	}
	viewportOnly := goos == "darwin" && base == ModifierNone && !shift
	state := ec.state
	if !ec.effectiveMultiLine() {
		if viewportOnly {
			return true
		}
		next := 0
		if down {
			next = len(state.text)
		}
		anchor := next
		if shift {
			anchor = state.sel.Anchor
		}
		w.applyEditableSelectionMode(t, fn.id, TextSelection{Anchor: anchor, Focus: next}, text.AffinityStrong, false, 0, true)
		return true
	}
	pageH := editablePageHeight(fn)
	deltaY := -pageH
	if down {
		deltaY = pageH
	}
	var curY float32
	if sc := fn.scrollCold(); sc != nil {
		curY = sc.offset.Y
	}
	w.scrollEditableViewportBy(t, fn, curY+deltaY)
	if viewportOnly {
		return true
	}
	if ec.hasFreshBlocks() {
		scale := normalizeScale(ec.resolvedSig.scale)
		lineH := ec.blocks.LineHeight() / scale
		pageLines := 1
		if lineH > 0 && isFinite(lineH) {
			pageLines = min(max(1, int(math.Floor(float64(pageH)/float64(lineH)))), max(1, ec.blocks.LineCount()))
		}
		dir := -pageLines
		if down {
			dir = pageLines
		}
		w.moveEditableCaretByLines(t, fn.id, ec, dir, shift)
		return true
	}
	next := 0
	if down {
		next = len(state.text)
	}
	anchor := next
	if shift {
		anchor = state.sel.Anchor
	}
	w.applyEditableSelectionMode(t, fn.id, TextSelection{Anchor: anchor, Focus: next}, text.AffinityStrong, false, 0, true)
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

func prevWordBoundary(s string, pos int) int {
	return text.PrevWordStart(s, snapToGraphemeBoundary(s, pos))
}

func nextWordBoundary(s string, pos int) int {
	return text.NextWordEnd(s, snapToGraphemeBoundary(s, pos))
}

// An obscured document counts as one word so that word operations cannot reveal
// where its spaces are.
func editablePrevWordBoundary(s string, pos int, obscured bool) int {
	if obscured {
		return 0
	}
	return prevWordBoundary(s, pos)
}

func editableNextWordBoundary(s string, pos int, obscured bool) int {
	if obscured {
		return len(s)
	}
	return nextWordBoundary(s, pos)
}
