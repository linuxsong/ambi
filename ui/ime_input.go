package ui

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/linuxsong/ambi/internal/platform"
)

// editableTextInputKey reports whether a field should keep the key for
// text input. Some platforms deliver the text separately from the key.
func editableTextInputKey(e platform.KeyEvent) bool {
	if e.Mods&(platform.ModCmd|platform.ModCtrl) != 0 {
		return false
	}
	if e.Mods&^platform.ModShift == 0 {
		if e.Key == string(KeySpace) {
			return true
		}
		r, size := utf8.DecodeRuneInString(e.Key)
		if size == len(e.Key) && r != utf8.RuneError && unicode.IsPrint(r) {
			return true
		}
	}
	// Alt shortcuts can carry layout text even when only Option types it.
	return e.TextInputCandidate && strings.IndexFunc(e.Text, unicode.IsPrint) >= 0
}

// leaveDateSegment commits a segment's edit before changing focus.
func (w *windowRuntime) leaveDateSegment(n *node, next string) {
	w.leaveDateSegmentTo(n, next, nil)
}

func (w *windowRuntime) leaveDateSegmentTo(n *node, next string, dst *[]postCommitEvent) {
	if n != nil && n.attrs != nil && n.attrs.dateSegment != nil && !n.disabled {
		n.attrs.dateSegment.leave(w.nodeContext(n), next, dst)
	}
}

func (w *windowRuntime) deferHostIME() bool {
	return w.producingFrame || w.commitPhaseKind() == phaseInternal
}

func (w *windowRuntime) inInterPass() bool {
	return w.producingFrame && w.commitPhaseKind() != phaseInternal
}

func (w *windowRuntime) stashHostIME(id string, ev platform.HostIMEEvent) {
	if st := w.hosts[id]; st != nil && !w.closedHosts[id] {
		w.pendingHostIMEs = append(w.pendingHostIMEs, pendingHostIME{id: id, st: st, ev: ev})
	}
}

// textInput delivers committed text (typing or IME commit).
func (w *windowRuntime) textInput(s string) {
	if w.isClosingOrClosed() {
		return
	}
	if !w.canAcceptSyncInput() && !w.inNativeIMETransaction() {
		w.enqueuePendingText(s)
		return
	}
	scope := w.enterIMEInputDispatch()
	defer w.abortInputDispatch(scope)
	w.textInputBody(s)
	w.finishInputDispatch(scope)
}

func (w *windowRuntime) textInputBody(s string) {
	w.imeCommitPending = false
	if w.isClosingOrClosed() || w.hidden || w.frozenTrayPanel() || w.isModalBlocked() {
		return
	}
	if w.composing && w.menuAfterIME != "" {
		// A commit can also arrive without a preceding empty preedit.
		w.clearComposition()
		w.markDirty()
		w.discreteInputPending = true
	}
	fn := w.focusedNode()
	if fwd := w.compositedHostForwarder(fn); fwd != nil {
		w.clearComposition()
		ev := platform.HostIMEEvent{Kind: platform.HostIMECommit, Text: s}
		if w.deferHostIME() {
			w.stashHostIME(fn.id, ev)
		} else {
			fwd.HostIME(fn.id, ev)
		}
		return
	}
	if fn == nil || fn.kind != kindTextField || fn.disabled || fn.tf.readOnly {
		return
	}
	if w.inInterPass() {
		if w.composing {
			w.clearComposition()
			w.markDirty()
		}
		if fn.attrs == nil || fn.attrs.dateSegment == nil {
			ed := w.fieldEdit(fn)
			if ed == nil || (sanitizeFor(fn, s) == "" && !ed.hasSelection()) {
				return
			}
		}
		w.enqueueDeferredIME(deferredIMEAction{
			id:      fn.id,
			text:    s,
			op:      deferredIMEText,
			settled: w.committingCompositionDepth > 0,
		})
		return
	}
	if a := fn.attrs; a != nil && a.dateSegment != nil {
		if w.commitPhaseKind() == phaseInternal {
			if a.dateSegment.text != nil {
				textFn, textArg := a.dateSegment.text, s
				w.postCommit = append(w.postCommit, postCommitEvent{
					kind:       postCommitDateChange,
					id:         fn.id,
					owner:      fn.owner,
					dir:        fn.ts.layoutDirection,
					th:         w.nodeTheme(fn),
					afterEvent: true,
					onSimple:   func(cx *Cx) { textFn(cx, textArg) },
				})
			}
			return
		}
		a.dateSegment.text(w.nodeContext(fn), s)
		w.afterHandler(fn.owner, causeEvent, fn.id)
		return
	}
	ed := w.fieldEdit(fn)
	if ed == nil {
		return
	}
	s = sanitizeFor(fn, s)
	if s == "" && !ed.hasSelection() {
		return
	}
	prev := ed.text
	ed.record(editTyping)
	ed.insert(s)
	if w.commitPhaseKind() == phaseInternal {
		w.fieldChangedTo(fn, ed, &w.postCommit)
		return
	}
	w.fieldChanged(fn, ed)
	if isEditor(fn) && ed.text != prev {
		w.requestCompletion(fn, ed, TriggerTyping)
	}
}

// preeditInput shows the input method's composition in the focused
// self-drawn field; while it is not empty, focus cannot be moved
// programmatically. The bound value only changes when text is committed.
func (w *windowRuntime) preeditInput(s string, caret int) {
	if w.isClosingOrClosed() {
		return
	}
	scope := w.enterIMEInputDispatch()
	defer w.abortInputDispatch(scope)
	editScope := w.enterNativeEdit()
	defer w.abortNativeEdit(editScope)
	w.preeditInputBody(s, caret)
	w.finishNativeEdit(editScope)
	w.finishInputDispatch(scope)
}

func (w *windowRuntime) preeditInputBody(s string, caret int) {
	if w.isClosingOrClosed() || w.hidden || w.isModalBlocked() {
		w.imeCommitPending = false
		if w.composing {
			w.cancelComposition()
		}
		return
	}
	wasComposing := w.composing
	if s == "" && w.composing && w.menuAfterIME != "" {
		// Flush the handoff before a key arriving in the same platform turn.
		w.discreteInputPending = true
		w.markDirty()
	}
	fn := w.focusedNode()
	caret = max(0, min(len(s), caret))
	for caret > 0 && caret < len(s) && !utf8.RuneStart(s[caret]) {
		caret--
	}
	if fwd := w.compositedHostForwarder(fn); fwd != nil {
		if s == w.preedit && caret == w.preeditCaret && w.composing == (s != "") {
			return
		}
		w.preedit, w.preeditCaret = s, caret
		w.composing = s != ""
		if w.composing {
			w.imeCommitPending = false
		} else if wasComposing {
			w.imeCommitPending = true
		}
		w.compRevision++
		ev := platform.HostIMEEvent{Kind: platform.HostIMEPreedit, Text: s, Caret: caret}
		if w.deferHostIME() {
			w.stashHostIME(fn.id, ev)
		} else {
			fwd.HostIME(fn.id, ev)
		}
		return
	}
	validTarget := fn != nil && fn.kind == kindTextField && !fn.disabled && !fn.tf.readOnly && w.fieldEdit(fn) != nil
	if !validTarget {
		s, caret = "", 0
	} else {
		raw := s
		s = sanitizeLine(raw)
		if len(s) != len(raw) {
			caret = len(sanitizeLine(raw[:caret]))
		}
	}
	if s == w.preedit && caret == w.preeditCaret && w.composing == (s != "") {
		if !validTarget {
			w.imeCommitPending = false
		}
		return
	}
	w.preedit, w.preeditCaret = s, caret
	w.composing = s != ""
	if w.composing || !validTarget || !wasComposing {
		w.imeCommitPending = false
	} else {
		w.imeCommitPending = true
	}
	w.compRevision++
	if w.composing && isEditor(fn) {
		w.closeCompletion(fn, w.fieldEdit(fn)) // the candidate window takes its place
	}
	if fn != nil && fn.kind == kindTextField {
		w.requestAreaCaret(fn, w.fieldEdit(fn), 0)
	}
	w.markDirty()
}

// leavePreedit ends the composition of a self-drawn field when the user
// clicks focus to id elsewhere: committed to the field where the platform
// does that (macOS), dropped otherwise. The platform cancels it in the
// input method when the focused field changes. Programmatic focus moves
// stay blocked.
func (w *windowRuntime) leavePreedit(id string) {
	w.leavePreeditTo(id, nil)
}

func (w *windowRuntime) leavePreeditTo(id string, hostIMEs *[]pendingHostIME) {
	if !w.composing || id == w.focus {
		return
	}
	fn := w.focusedNode()
	if fwd := w.compositedHostForwarder(fn); fwd != nil {
		pre := w.preedit
		w.clearComposition()
		ev := platform.HostIMEEvent{Kind: platform.HostIMEPreedit}
		if pre != "" && w.plat != nil && w.plat.CommitsCompositionOnBlur() {
			ev = platform.HostIMEEvent{Kind: platform.HostIMECommit, Text: pre}
		}
		if hostIMEs != nil {
			if st := w.hosts[fn.id]; st != nil {
				*hostIMEs = append(*hostIMEs, pendingHostIME{id: fn.id, st: st, ev: ev})
			}
		} else if w.deferHostIME() {
			w.stashHostIME(fn.id, ev)
		} else {
			fwd.HostIME(fn.id, ev)
		}
		return
	}
	pre := w.preedit
	w.clearComposition()
	w.markDirty()
	if pre == "" || fn == nil || fn.kind != kindTextField || fn.disabled || w.plat == nil || !w.plat.CommitsCompositionOnBlur() {
		return
	}
	if w.inInterPass() {
		if fn.tf.readOnly {
			return
		}
		w.enqueueDeferredIME(deferredIMEAction{
			id:      fn.id,
			text:    pre,
			op:      deferredIMELeave,
			settled: true,
		})
		return
	}
	if ed := w.fieldEdit(fn); ed != nil {
		ed.record(editTyping)
		ed.insert(sanitizeFor(fn, pre))
		if w.commitPhaseKind() == phaseInternal {
			w.fieldChangedTo(fn, ed, &w.postCommit)
		} else {
			w.fieldChanged(fn, ed)
		}
	}
}

// cancelComposition discards any active self-drawn IME composition and resets
// the platform's text input state when hiding a tray panel.
func (w *windowRuntime) cancelComposition() {
	if w.composing {
		w.endHostComposition(w.focus)
		w.clearComposition()
		w.markDirty()
	}
	if w.plat != nil && w.lastTextInput.active {
		w.plat.SetTextInput(nil)
		w.lastTextInput = textInputSyncState{}
	}
}

// preeditIn returns the composition to show in field n and its caret.
func (w *windowRuntime) preeditIn(n *node) (string, int) {
	if !w.composing || w.preedit == "" || n.id == "" || w.focus != n.id {
		return "", 0
	}
	return w.preedit, w.preeditCaret
}

// withPreedit returns the editor text with the composition pre in place of
// the selection, the composition's start and the display caret.
func withPreedit(ed *editState, pre string, preCaret int) (shown string, start, caret int) {
	a, c := ed.selRange()
	return ed.text[:a] + pre + ed.text[c:], a, a + preCaret
}

func (w *windowRuntime) submitField(n *node) {
	cx := w.nodeContext(n)
	if isEditor(n) {
		if ed := w.fieldEdit(n); ed != nil {
			w.closeCompletion(n, ed)
		}
	}
	if n.tf.onSubmit != nil {
		n.tf.onSubmit(cx)
	}
	if n.action != nil {
		if err := w.dispatch(n, n.action); err != nil {
			w.app.reportError(err)
		}
	}
	if n.role == RoleSearchBox && n.tf.combo != nil {
		n.tf.combo.state.close()
		w.markDirty()
	}
	w.afterHandler(n.owner, causeEvent, n.id)
}
