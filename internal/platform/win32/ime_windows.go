//go:build windows

package win32

import (
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
)

// imeState is a window's side of the input method (IMM32). The window has
// its default input context only while a text field that is not a
// password field is focused, so input methods take no keys elsewhere. The
// input method keeps its candidate window, placed at the field's caret,
// but not its composition window: the composition goes to
// Handler.Preedit and the ui draws it in the field.
type imeState struct {
	focused      bool     // The framework HWND, rather than a native child, has keyboard focus.
	enabled      bool     // the window has its input context
	field        bool     // a text field is focused
	id           string   // its accessibility ID
	fieldKey     uint64   // non-zero monotonic IME session key (D4672)
	resetSeq     uint32   // last CompositionResetSeq within session
	secure       bool     // it is a password field
	generation   uint64   // changes with the field or input context, including a switch back
	textInputSeq uint64   // monotonic revision incremented on every SetTextInput
	commitSeq    uint64   // monotonic counter incremented on each delivered IMECommit
	spot         textSpot // where it is, as last told to the input method

	started      bool   // between WM_IME_STARTCOMPOSITION and WM_IME_ENDCOMPOSITION
	preedit      string // the composition last reported to Handler.Preedit
	preeditCaret int
	// stale drops the messages of a composition the window ended itself
	// while the input method had not (it committed the shown text, or the
	// canceled composition was still held: an input method working
	// asynchronously) until the input method ends that composition or
	// starts the next, so a late result cannot be committed again or into
	// another field.
	stale bool
	caret bool // a hidden system caret marks the composition (Chinese input methods)
}

// imeMessage handles the WM_IME_* messages that the window takes part in.
func (w *window) imeMessage(m uint32, wParam, lParam uintptr) uintptr {
	switch m {
	case wmIMESetContext:
		if wParam != 0 {
			lParam &^= iscShowUICompositionWindow
		}
		return w.def(m, wParam, lParam)
	case wmIMEStartComposition:
		// Not passed on: DefWindowProc would have the input method show
		// its own composition window.
		w.ime.started, w.ime.stale = true, false
		w.createCaret()
		w.placeIME()
		return 0
	case wmIMEComposition:
		// Not passed on either: DefWindowProc would send the result again
		// as WM_IME_CHAR.
		if !w.ime.stale {
			w.imeComposition(lParam)
		}
		return 0
	case wmIMEEndComposition:
		w.ime.started, w.ime.stale = false, false
		w.destroyCaret()
		if w.ime.preedit != "" {
			gen := w.ime.generation
			if w.imeTargetCurrent(gen) {
				w.setPreedit("", 0)
			} else if !w.closed && w.ime.generation == gen {
				w.ime.preedit, w.ime.preeditCaret = "", 0
			}
		}
		if w.closed {
			return 0
		}
		return w.def(m, wParam, lParam)
	case wmIMERequest:
		if wParam == imrQueryCharPosition && lParam != 0 &&
			w.queryCharPosition((*imeCharPosition)(addrPointer(lParam))) {
			return 1
		}
	}
	return w.def(m, wParam, lParam)
}

// imeComposition reports a WM_IME_COMPOSITION: a result is committed
// text, optionally paired with the follow-up composition that starts in the
// same message (e.g. Japanese IMEs), delivered atomically via Handler.IMECommit.
// Without either flag the composition was canceled.
func (w *window) imeComposition(lParam uintptr) {
	himc := call(procImmGetContext, w.hwnd)
	if himc == 0 {
		return
	}
	hasResult := lParam&gcsResultStr != 0
	var resultText string
	if hasResult {
		s, _ := compositionText(compositionString(himc, gcsResultStr), -1)
		resultText = sanitizeText(s)
	}
	hasComp := lParam&(gcsCompStr|gcsCompAttr|gcsCompClause|gcsCursorPos) != 0
	var compText string
	var compCaret int
	if hasComp {
		cursor := int(int32(call(procImmGetCompositionStringW, himc, gcsCursorPos, 0, 0)))
		compText, compCaret = compositionText(compositionString(himc, gcsCompStr), cursor)
	}
	call(procImmReleaseContext, w.hwnd, himc)
	w.applyIMEComposition(hasResult, resultText, hasComp, compText, compCaret)
}

func (m imeState) session() platform.TextInputSession {
	return platform.NewTextInputSession(m.fieldKey, m.id)
}

func (w *window) imeTargetCurrent(generation uint64) bool {
	if w.closed || !w.ime.enabled || w.ime.stale || w.ime.generation != generation {
		return false // SetTextInput already dropped the old composition.
	}
	if live, _ := platform.CheckTextInputSession(w.h, w.ime.session(), w.ime.id); !live {
		// Target already changed between frames: cancel silently without
		// sending Preedit("") to the newly focused field (P1-4).
		if !w.closed && w.ime.generation == generation {
			w.dropCompositionSilent()
		}
		return false
	}
	return !w.closed && w.ime.enabled && !w.ime.stale && w.ime.generation == generation
}

// applyIMEComposition atomically delivers a WM_IME_COMPOSITION payload
// (GCS_RESULTSTR, GCS_COMPSTR, or cancel) through win32PlanComposition and
// reports whether the focused field still matches afterward.
func (w *window) applyIMEComposition(hasResult bool, resultText string, hasComp bool, compText string, compCaret int) bool {
	generation := w.ime.generation
	if !w.imeTargetCurrent(generation) {
		return false
	}
	plan := win32PlanComposition(hasResult, resultText, hasComp, compText, compCaret, w.ime.preedit != "")
	switch plan.action {
	case win32IMECommit:
		w.ime.commitSeq++
		w.ime.preedit, w.ime.preeditCaret = plan.nextPreedit, plan.nextCaret
		w.p.enterUI()
		w.h.IMECommit(plan.commit)
		w.p.leaveUI()
	case win32IMEPreedit:
		w.deliverPreedit(plan.nextPreedit, plan.nextCaret, plan.preedit)
	}
	return w.imeTargetCurrent(generation)
}

// imeResult delivers a GCS_RESULTSTR (plus optional simultaneous GCS_COMPSTR).
func (w *window) imeResult(text string, hasComp bool, compText string, compCaret int) bool {
	return w.applyIMEComposition(true, text, hasComp, compText, compCaret)
}

// compositionString returns one of the strings of himc (GCS_COMPSTR,
// GCS_RESULTSTR).
func compositionString(himc, index uintptr) []uint16 {
	size := int32(call(procImmGetCompositionStringW, himc, index, 0, 0)) // bytes
	if size <= 0 {
		return nil
	}
	buf := make([]uint16, size/2+1)
	size = int32(call(procImmGetCompositionStringW, himc, index, uintptr(unsafe.Pointer(&buf[0])), uintptr(2*len(buf))))
	if size <= 0 {
		return nil
	}
	return buf[:min(int(size/2), len(buf))]
}

// deliverPreedit reports ev if the tracked preedit string or caret changed.
func (w *window) deliverPreedit(s string, caret int, ev platform.PreeditEvent) {
	if w.closed || s == w.ime.preedit && caret == w.ime.preeditCaret {
		return
	}
	w.ime.preedit, w.ime.preeditCaret = s, caret
	w.p.enterUI()
	w.h.Preedit(ev)
	w.p.leaveUI()
}

// setPreedit reports the composition if it changed.
func (w *window) setPreedit(s string, caret int) {
	w.deliverPreedit(s, caret, win32PreeditEvent(s, caret))
}

func (w *window) composing() bool { return w.ime.started || w.ime.preedit != "" }

var _ platform.CompositionController = (*window)(nil)

// CommitComposition completes any active native composition before hiding.
func (w *window) CommitComposition() {
	if !w.closed {
		w.commitComposition()
	}
}

// commitComposition ends the composition as committed text, when the user
// clicks or the window loses focus. The input method commits it, as for
// native edit controls: it decides what a composition commits as, which
// may differ from what it shows (pinyin input methods show syllable
// separators). One that does not at once has the shown text committed,
// its composition canceled and what it reports about it ignored.
func (w *window) commitComposition() {
	w.commitCompositionWith(w.completeComposition, w.cancelComposition)
}

func (w *window) commitCompositionWith(complete, cancel func()) {
	if !w.composing() {
		return
	}
	gen := w.ime.generation
	commitSeq := w.ime.commitSeq
	complete()
	if w.closed {
		return
	}
	if w.ime.commitSeq == commitSeq && w.ime.preedit != "" {
		if !w.imeTargetCurrent(gen) {
			if !w.closed && w.ime.generation == gen {
				w.dropCompositionSilent()
			}
			return
		}
		pre := w.ime.preedit
		w.ime.preedit, w.ime.preeditCaret = "", 0
		if pre = sanitizeText(pre); pre != "" {
			w.ime.commitSeq++
			w.p.enterUI()
			w.h.IMECommit(platform.IMECommitEvent{Text: pre})
			w.p.leaveUI()
		} else {
			w.p.enterUI()
			w.h.Preedit(platform.PreeditEvent{})
			w.p.leaveUI()
		}
		if !w.closed && w.ime.generation == gen {
			cancel()
			if !w.closed && w.ime.generation == gen {
				w.ime.stale = true
			}
		}
		return
	}
	if w.ime.generation == gen && w.ime.preedit == "" && w.ime.started {
		cancel()
	}
}

// dropCompositionSilent clears local preedit state before canceling the native
// IME so a synchronous WM_IME_ENDCOMPOSITION from CPS_CANCEL cannot echo
// Preedit("") or recurse back into dropCompositionSilent.
func (w *window) dropCompositionSilent() {
	w.dropCompositionSilentWith(w.cancelComposition)
}

func (w *window) dropCompositionSilentWith(cancel func()) {
	if !w.composing() {
		return
	}
	w.ime.preedit, w.ime.preeditCaret = "", 0
	cancel()
}

// dropComposition ends the composition without committing it, when the
// focused field changes: the ui has already committed or dropped what it
// showed (CommitsCompositionOnBlur), so nothing may land in the next
// field.
func (w *window) dropComposition() {
	if !w.composing() {
		return
	}
	w.cancelComposition()
	w.setPreedit("", 0)
}

// cancelComposition makes the input method drop its composition. Input
// methods may not end it with WM_IME_ENDCOMPOSITION (Wine's closes
// instead) and then continue without WM_IME_STARTCOMPOSITION, so only a
// composition still held when ImmNotifyIME returns makes the window
// ignore what follows.
func (w *window) cancelComposition() {
	gen := w.ime.generation
	w.ime.started, w.ime.stale = false, false
	w.destroyCaret()
	himc := call(procImmGetContext, w.hwnd)
	if himc == 0 {
		return
	}
	w.ime.stale = true
	call(procImmNotifyIME, himc, niCompositionStr, cpsCancel, 0)
	if !w.closed && w.ime.generation == gen {
		w.ime.stale = int32(call(procImmGetCompositionStringW, himc, gcsCompStr, 0, 0)) > 0
	}
	call(procImmReleaseContext, w.hwnd, himc)
}

// completeComposition asks the input method to commit its composition.
func (w *window) completeComposition() {
	if himc := call(procImmGetContext, w.hwnd); himc != 0 {
		call(procImmNotifyIME, himc, niCompositionStr, cpsComplete, 0)
		call(procImmReleaseContext, w.hwnd, himc)
	}
}

// createCaret creates a hidden system caret for the composition when a
// Chinese input method is active: without the Text Services Framework,
// those place their candidate window at the system caret rather than
// where ImmSetCandidateWindow says (as Chromium found).
func (w *window) createCaret() {
	lang := uint16(call(procGetKeyboardLayout, 0)) & 0x3ff
	if !w.ime.caret && lang == langChinese && call(procCreateCaret, w.hwnd, 0, 1, 1) != 0 {
		w.ime.caret = true
	}
}

// releaseIME ends a composition without reporting it and gives up the
// input context when the window is retired. Windows share their thread's
// input context, and Close retires the window before hiding it, so the
// WM_KILLFOCUS commit does not run: the composition would otherwise
// carry over to the next window that focuses a text field.
func (w *window) releaseIME() {
	hadComp := w.composing() || w.ime.stale
	w.ime.preedit, w.ime.preeditCaret = "", 0
	if hadComp {
		w.cancelComposition()
	}
	w.destroyCaret()
	if w.ime.enabled {
		w.ime.enabled = false
		call(procImmAssociateContextEx, w.hwnd, 0, 0)
	}
}

func (w *window) destroyCaret() {
	if w.ime.caret {
		w.ime.caret = false
		call(procDestroyCaret)
	}
}

// placeIME tells the input method where the caret of the focused field
// is. Its candidate window goes below it: CFS_CANDIDATEPOS for Chinese
// input methods, then CFS_EXCLUDE (which replaces it as the stored form)
// with the caret's rectangle for the others; its composition window,
// which input methods show when they draw the composition themselves,
// starts there.
func (w *window) placeIME() {
	if !w.ime.enabled {
		return
	}
	himc := call(procImmGetContext, w.hwnd)
	if himc == 0 {
		return
	}
	c := w.ime.spot.caretRect(w.scale())
	at := point{c.left, c.top}
	candidate := candidateForm{style: cfsCandidatePos, current: at}
	call(procImmSetCandidateWindow, himc, uintptr(unsafe.Pointer(&candidate)))
	candidate = candidateForm{style: cfsExclude, current: at, area: c}
	call(procImmSetCandidateWindow, himc, uintptr(unsafe.Pointer(&candidate)))
	composition := compositionForm{style: cfsPoint, current: at}
	call(procImmSetCompositionWindow, himc, uintptr(unsafe.Pointer(&composition)))
	call(procImmReleaseContext, w.hwnd, himc)
	if w.ime.caret {
		call(procSetCaretPos, uintptr(c.left), uintptr(c.top))
	}
}

// queryCharPosition answers IMR_QUERYCHARPOSITION, which input methods
// using the Text Services Framework ask to place their candidate window:
// the box of a character of the composition in a multi-line editor
// (TextState and TextRect), otherwise the caret.
func (w *window) queryCharPosition(q *imeCharPosition) bool {
	if !w.ime.enabled || q.size < uint32(unsafe.Sizeof(*q)) {
		return false
	}
	s := w.scale()
	c := w.ime.spot.caretRect(s)
	w.p.enterUI()
	if st, ok := w.h.TextState(); ok && !w.closed {
		if at, ok := markedOffset(st, int(q.charPos)); ok {
			if x, y, _, height, ok := w.h.TextRect(at, at); ok && height > 0 {
				c = caretBox(x, y, height, s)
			}
		}
	}
	w.p.leaveUI()
	if w.closed {
		return false
	}
	var origin point
	call(procClientToScreen, w.hwnd, uintptr(unsafe.Pointer(&origin)))
	doc := w.ime.spot.fieldRect(s)
	q.pt = point{origin.x + c.left, origin.y + c.top}
	q.lineHeight = uint32(c.height())
	q.document = rect{origin.x + doc.left, origin.y + doc.top, origin.x + doc.right, origin.y + doc.bottom}
	return true
}

// SetTextInput implements platform.Window. The window has its input
// context only for a focused text field that is not a password field;
// the input method's windows follow the field's caret, and a composition
// is dropped when the focused field changes.
func (w *window) SetTextInput(ti *platform.TextInput) {
	if w.closed {
		return
	}
	w.ime.textInputSeq++
	seq := w.ime.textInputSeq
	field := ti != nil
	id, fieldKey, secure, resetSeq := "", uint64(0), false, uint32(0)
	if field {
		id, fieldKey, secure, resetSeq = ti.ID, ti.FieldKey, ti.Secure, ti.CompositionResetSeq
	}
	prevSession := w.ime.session()
	prevID := w.ime.id
	switch win32SessionResetKindFor(w.ime.field, prevSession, w.ime.secure, w.ime.resetSeq, ti) {
	case win32SessionChanged:
		w.ime.generation++
		live, checked := platform.CheckTextInputSession(w.h, prevSession, prevID)
		if w.closed || w.ime.textInputSeq != seq {
			return
		}
		if checked && !live {
			w.dropCompositionSilent()
		} else {
			w.dropComposition()
		}
		if w.closed || w.ime.textInputSeq != seq {
			return
		}
	case win32SessionResetSame:
		w.ime.generation++
		w.dropCompositionSilent()
		if w.closed || w.ime.textInputSeq != seq {
			return
		}
	case win32SessionKeep:
	}
	w.ime.field, w.ime.id, w.ime.fieldKey, w.ime.secure, w.ime.resetSeq = field, id, fieldKey, secure, resetSeq
	changed := w.syncIMEContext()
	if !w.closed && field && !secure {
		if spot := spotOf(ti); changed || spot != w.ime.spot {
			w.ime.spot = spot
			w.placeIME()
		}
	}
	if !w.closed && w.ax != nil && w.ax.adapter.Invalidate() {
		w.scheduleAccessibilityFlush()
	}
}

// syncIMEContext keeps the default context on the focused framework HWND.
// A WebView2 child manages its own keyboard focus and input context.
func (w *window) syncIMEContext() bool {
	enabled := w.ime.focused && w.ime.field && !w.ime.secure
	if enabled == w.ime.enabled {
		return false
	}
	w.ime.enabled = enabled
	w.ime.generation++
	var flags uintptr
	if enabled {
		flags = iaceDefault
	}
	call(procImmAssociateContextEx, w.hwnd, 0, flags)
	return true
}

// CommitsCompositionOnBlur implements platform.Window: a composition the
// user leaves is committed, as native edit controls do.
func (w *window) CommitsCompositionOnBlur() bool { return true }
