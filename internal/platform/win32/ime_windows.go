//go:build windows

package win32

import (
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
)

type win32IMEOpFrame struct {
	session   uint64
	targetRev uint64
	muteEcho  bool
}

type win32IMECommitFrame struct {
	session         uint64
	targetRev       uint64
	resultDelivered bool
}

// imeState is a window's side of the input method (IMM32). The window has
// its default input context only while a text field that is not a
// password field is focused, so input methods take no keys elsewhere. The
// input method keeps its candidate window, placed at the field's caret,
// but not its composition window: the composition goes to
// Handler.Preedit and the ui draws it in the field.
type imeState struct {
	focused      bool                  // The framework HWND, rather than a native child, has keyboard focus.
	enabled      bool                  // the window has its input context
	field        bool                  // a text field is focused
	id           string                // optional accessibility semantic ID
	session      uint64                // process-wide monotonic non-zero IME session token (D4676)
	secure       bool                  // it is a password field
	targetRev    uint64                // single binding/lifecycle epoch for the active IME target
	activeOp     []win32IMEOpFrame     // attribution envelope stack for outbound IMM calls (D4676 P1-1)
	activeCommit []win32IMECommitFrame // nested commitCompositionWith frame stack
	spot         textSpot              // where it is, as last told to the input method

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

func (w *window) withIMEOp(session, targetRev uint64, muteEcho bool, fn func()) {
	w.ime.activeOp = append(w.ime.activeOp, win32IMEOpFrame{
		session:   session,
		targetRev: targetRev,
		muteEcho:  muteEcho,
	})
	defer func() {
		if n := len(w.ime.activeOp); n > 0 {
			w.ime.activeOp = w.ime.activeOp[:n-1]
		}
	}()
	fn()
}

func (w *window) imeMatchesTarget(snapSession, snapRev uint64) bool {
	return !w.closed && w.ime.focused && w.ime.enabled &&
		snapSession != 0 && w.ime.session == snapSession && w.ime.targetRev == snapRev
}

// imeOwnsLocalState reports whether the window still owns the active, focused,
// enabled, non-stale IME target captured as (snapSession, snapRev) (D4676 P1-1).
func (w *window) imeOwnsLocalState(snapSession, snapRev uint64) bool {
	return !w.ime.stale && w.imeMatchesTarget(snapSession, snapRev)
}

func (w *window) resolveIMEEnvelope() (win32IMEOpFrame, bool) {
	if n := len(w.ime.activeOp); n > 0 {
		top := w.ime.activeOp[n-1]
		if top.muteEcho || top.session == 0 {
			return win32IMEOpFrame{}, false
		}
		return top, true
	}
	if !w.imeMatchesTarget(w.ime.session, w.ime.targetRev) {
		return win32IMEOpFrame{}, false
	}
	return win32IMEOpFrame{session: w.ime.session, targetRev: w.ime.targetRev}, true
}

func (w *window) markActiveCommitDelivered(session, targetRev uint64) {
	if n := len(w.ime.activeCommit); n > 0 {
		top := &w.ime.activeCommit[n-1]
		if top.session == session && top.targetRev == targetRev {
			top.resultDelivered = true
		}
	}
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
		// its own composition window. Never let a muted or mismatched START
		// clear stale on a newer target (D4676 P1-1).
		env, ok := w.resolveIMEEnvelope()
		if !ok || !w.imeMatchesTarget(env.session, env.targetRev) {
			return 0
		}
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
		w.wmIMEEndComposition()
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

func (w *window) wmIMEEndComposition() {
	env, ok := w.resolveIMEEnvelope()
	if !ok || !w.imeMatchesTarget(env.session, env.targetRev) {
		return
	}
	wasStale := w.ime.stale
	w.ime.started, w.ime.stale = false, false
	w.destroyCaret()
	if w.ime.preedit == "" {
		return
	}
	if !wasStale && w.imeOwnsLocalState(env.session, env.targetRev) {
		w.setPreedit("", 0)
		return
	}
	if w.imeMatchesTarget(env.session, env.targetRev) {
		w.ime.preedit, w.ime.preeditCaret = "", 0
	}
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

// applyIMEComposition atomically delivers a WM_IME_COMPOSITION payload
// (GCS_RESULTSTR, GCS_COMPSTR, or cancel) through win32PlanComposition and
// reports whether the focused field still owns the session afterward.
func (w *window) applyIMEComposition(hasResult bool, resultText string, hasComp bool, compText string, compCaret int) bool {
	env, ok := w.resolveIMEEnvelope()
	if !ok || !w.imeOwnsLocalState(env.session, env.targetRev) {
		return false
	}
	plan := win32PlanComposition(env.session, hasResult, resultText, hasComp, compText, compCaret, w.ime.preedit != "")
	switch plan.action {
	case win32IMENoop:
	case win32IMECommit:
		w.markActiveCommitDelivered(env.session, env.targetRev)
		w.ime.preedit, w.ime.preeditCaret = plan.nextPreedit, plan.nextCaret
		w.p.enterUI()
		w.h.IMECommit(plan.commit)
		w.p.leaveUI()
	case win32IMEPreedit:
		w.deliverPreedit(plan.nextPreedit, plan.nextCaret, plan.preedit)
	}
	return w.imeOwnsLocalState(env.session, env.targetRev)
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
	w.deliverPreedit(s, caret, win32PreeditEvent(w.ime.session, s, caret))
}

func (w *window) composing() bool { return w.ime.started || w.ime.preedit != "" }

var _ platform.CompositionController = (*window)(nil)

// CommitComposition completes any active native composition for session (D4676).
func (w *window) CommitComposition(session uint64) {
	if !w.imeOwnsLocalState(session, w.ime.targetRev) {
		return
	}
	w.commitComposition()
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
	snapSession, snapRev := w.ime.session, w.ime.targetRev
	if !w.imeOwnsLocalState(snapSession, snapRev) {
		return
	}
	w.ime.activeCommit = append(w.ime.activeCommit, win32IMECommitFrame{
		session:   snapSession,
		targetRev: snapRev,
	})
	idx := len(w.ime.activeCommit) - 1
	w.withIMEOp(snapSession, snapRev, false, complete)
	delivered := w.ime.activeCommit[idx].resultDelivered
	w.ime.activeCommit = w.ime.activeCommit[:idx]
	if !w.imeOwnsLocalState(snapSession, snapRev) {
		return
	}
	if !delivered && w.ime.preedit != "" {
		w.fallbackCommitPreedit(snapSession, snapRev, cancel)
		return
	}
	if w.ime.preedit == "" && w.ime.started {
		w.withIMEOp(snapSession, snapRev, true, cancel)
	}
}

func (w *window) fallbackCommitPreedit(snapSession, snapRev uint64, cancel func()) {
	pre := w.ime.preedit
	w.ime.preedit, w.ime.preeditCaret = "", 0
	if pre = sanitizeText(pre); pre != "" {
		w.markActiveCommitDelivered(snapSession, snapRev)
		w.p.enterUI()
		w.h.IMECommit(platform.IMECommitEvent{
			Session:         snapSession,
			FromComposition: true,
			Text:            pre,
		})
		w.p.leaveUI()
	} else {
		w.p.enterUI()
		w.h.Preedit(platform.PreeditEvent{Session: snapSession})
		w.p.leaveUI()
	}
	if !w.imeOwnsLocalState(snapSession, snapRev) {
		return
	}
	w.withIMEOp(snapSession, snapRev, true, cancel)
	if w.imeMatchesTarget(snapSession, snapRev) {
		w.ime.stale = true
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
	snapSession, snapRev := w.ime.session, w.ime.targetRev
	w.ime.preedit, w.ime.preeditCaret = "", 0
	w.withIMEOp(snapSession, snapRev, true, cancel)
}

// dropComposition cancels the native composition without committing or
// echoing Preedit({}) when the IME session changes (D4676).
func (w *window) dropComposition() {
	w.dropCompositionSilent()
}

// cancelComposition makes the input method drop its composition. Input
// methods may not end it with WM_IME_ENDCOMPOSITION (Wine's closes
// instead) and then continue without WM_IME_STARTCOMPOSITION, so only a
// composition still held when ImmNotifyIME returns makes the window
// ignore what follows.
func (w *window) cancelComposition() {
	snapSession, snapRev := w.ime.session, w.ime.targetRev
	w.ime.started, w.ime.stale = false, false
	w.destroyCaret()
	himc := call(procImmGetContext, w.hwnd)
	if himc == 0 {
		return
	}
	w.ime.stale = true
	w.withIMEOp(snapSession, snapRev, true, func() {
		call(procImmNotifyIME, himc, niCompositionStr, cpsCancel, 0)
	})
	if w.imeMatchesTarget(snapSession, snapRev) {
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
	oldSession, oldRev := w.ime.session, w.ime.targetRev
	hadComp := w.composing() || w.ime.stale
	w.ime.targetRev++
	w.ime.session, w.ime.field = 0, false
	w.ime.preedit, w.ime.preeditCaret = "", 0
	w.withIMEOp(oldSession, oldRev, true, func() {
		if hadComp {
			w.cancelComposition()
		}
		w.destroyCaret()
		if w.ime.enabled {
			w.ime.enabled = false
			call(procImmAssociateContextEx, w.hwnd, 0, 0)
		}
	})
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
	if !w.ime.enabled || w.ime.session == 0 || q.size < uint32(unsafe.Sizeof(*q)) {
		return false
	}
	session := w.ime.session
	s := w.scale()
	c := w.ime.spot.caretRect(s)
	w.p.enterUI()
	if st, ok := platform.QueryTextState(w.h, session); ok && !w.closed {
		if at, ok := markedOffset(st, int(q.charPos)); ok {
			if x, y, _, height, ok := platform.QueryTextRect(w.h, session, at, at); ok && height > 0 {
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

// SetTextInput implements platform.Window. It copies needed fields by value,
// attaches the default input context only for a non-zero non-secure Session,
// and silently retires any previous composition when the session changes
// (D4676).
func (w *window) SetTextInput(ti *platform.TextInput) {
	if w.closed {
		return
	}
	id, secure := "", false
	session := platform.ActiveIMESession(ti)
	if ti != nil {
		id, secure = ti.ID, ti.Secure
	}
	field := session != 0
	var spot textSpot
	if field {
		spot = spotOf(ti)
	}
	if win32SessionResetKindFor(w.ime.session, w.ime.secure, ti) == win32SessionChanged {
		oldSession, oldRev := w.ime.session, w.ime.targetRev
		w.ime.targetRev++
		cancelRev := w.ime.targetRev
		w.ime.field, w.ime.session = false, 0
		w.withIMEOp(oldSession, oldRev, true, w.dropCompositionSilent)
		if w.closed || w.ime.targetRev != cancelRev {
			return
		}
	}
	w.ime.field, w.ime.id, w.ime.session, w.ime.secure = field, id, session, secure
	changed := w.syncIMEContext()
	if !w.closed && field && !secure {
		if changed || spot != w.ime.spot {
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
// Disassociating wraps the call in a muted old-target envelope; associating
// wraps the call in a live new-target envelope (D4676 P1-1).
func (w *window) syncIMEContext() bool {
	enabled := w.ime.focused && w.ime.session != 0 && !w.ime.secure
	if enabled == w.ime.enabled {
		return false
	}
	if !enabled {
		oldSession, oldRev := w.ime.session, w.ime.targetRev
		w.ime.targetRev++
		w.ime.enabled = false
		w.withIMEOp(oldSession, oldRev, true, func() {
			call(procImmAssociateContextEx, w.hwnd, 0, 0)
		})
		return true
	}
	w.ime.targetRev++
	w.ime.enabled = true
	newSession, newRev := w.ime.session, w.ime.targetRev
	w.withIMEOp(newSession, newRev, false, func() {
		call(procImmAssociateContextEx, w.hwnd, 0, iaceDefault)
	})
	return true
}
