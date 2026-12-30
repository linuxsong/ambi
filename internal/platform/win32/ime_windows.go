//go:build windows

package win32

import (
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
)

type imeState = win32IMEState

func (w *window) imeHooks() win32IMEHooks {
	return win32IMEHooks{
		isClosed: func() bool { return w.closed },
		scale:    w.scale,
		enterUI: func() {
			if w.p != nil {
				w.p.enterUI()
			}
		},
		leaveUI: func() {
			if w.p != nil {
				w.p.leaveUI()
			}
		},
		handler:      func() platform.Handler { return w.h },
		createCaret:  w.createNativeCaret,
		destroyCaret: w.destroyNativeCaret,
		placeIME:     w.placeIME,
		associateIC: func(enable bool) {
			flags := uintptr(0)
			if enable {
				flags = iaceDefault
			}
			call(procImmAssociateContextEx, w.hwnd, 0, flags)
		},
		completeComp: w.completeComposition,
		notifyCancel: func(run func(notify func(), hasComp func() bool)) {
			himc := call(procImmGetContext, w.hwnd)
			if himc == 0 {
				return
			}
			defer call(procImmReleaseContext, w.hwnd, himc)
			run(
				func() { call(procImmNotifyIME, himc, niCompositionStr, cpsCancel, 0) },
				func() bool { return int32(call(procImmGetCompositionStringW, himc, gcsCompStr, 0, 0)) > 0 },
			)
		},
		clientToScreen: func() point {
			var origin point
			call(procClientToScreen, w.hwnd, uintptr(unsafe.Pointer(&origin)))
			return origin
		},
		invalidateAX: func() {
			if w.ax != nil && w.ax.adapter.Invalidate() {
				w.scheduleAccessibilityFlush()
			}
		},
	}
}

func (w *window) withIMEOp(session, targetRev uint64, muteEcho bool, fn func()) {
	w.ime.withIMEOp(session, targetRev, muteEcho, fn)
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
		w.ime.wmIMEStartComposition(w.imeHooks())
		return 0
	case wmIMEComposition:
		// Not passed on either: DefWindowProc would send the result again
		// as WM_IME_CHAR.
		if !w.ime.stale && !w.ime.muted() {
			w.imeComposition(lParam)
		}
		return 0
	case wmIMEEndComposition:
		w.ime.wmIMEEndComposition(w.imeHooks())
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

// imeComposition reads IMM32 composition/result strings for WM_IME_COMPOSITION
// and forwards them to the cross-platform state machine in ime_common.go.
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

func (w *window) applyIMEComposition(hasResult bool, resultText string, hasComp bool, compText string, compCaret int) bool {
	return w.ime.applyIMEComposition(hasResult, resultText, hasComp, compText, compCaret, w.imeHooks())
}

func (w *window) imeResult(text string, hasComp bool, compText string, compCaret int) bool {
	return w.applyIMEComposition(true, text, hasComp, compText, compCaret)
}

func (w *window) setPreedit(s string, caret int) {
	w.ime.setPreedit(s, caret, w.imeHooks())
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

func (w *window) composing() bool { return w.ime.composing() }

var _ platform.CompositionController = (*window)(nil)

// CommitComposition completes any active native composition for session (D4676).
func (w *window) CommitComposition(session uint64) {
	w.ime.commitCompositionForSession(session, w.imeHooks())
}

func (w *window) commitComposition() {
	w.commitCompositionWith(w.completeComposition, w.cancelComposition)
}

func (w *window) commitCompositionWith(complete, cancel func()) {
	w.ime.commitCompositionWith(complete, cancel, w.imeHooks())
}

func (w *window) dropCompositionSilentWith(cancel func()) {
	w.ime.dropCompositionSilentWith(cancel)
}

func (w *window) dropComposition() {
	w.ime.dropCompositionSilentWith(w.cancelComposition)
}

func (w *window) cancelComposition() {
	w.ime.cancelComposition(w.imeHooks())
}

// completeComposition asks the input method to commit its composition.
func (w *window) completeComposition() {
	if himc := call(procImmGetContext, w.hwnd); himc != 0 {
		call(procImmNotifyIME, himc, niCompositionStr, cpsComplete, 0)
		call(procImmReleaseContext, w.hwnd, himc)
	}
}

// createNativeCaret creates a hidden system caret for Chinese IME candidate
// window positioning (as Chromium does without TSF).
func (w *window) createNativeCaret() bool {
	lang := uint16(call(procGetKeyboardLayout, 0)) & 0x3ff
	return lang == langChinese && call(procCreateCaret, w.hwnd, 0, 1, 1) != 0
}

func (w *window) destroyNativeCaret() {
	call(procDestroyCaret)
}

func (w *window) releaseIME() {
	w.ime.releaseIME(w.imeHooks())
}

// placeIME tells the input method where the caret of the focused field is.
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

// queryCharPosition answers IMR_QUERYCHARPOSITION via the state machine and
// writes back only when ownership remains valid.
func (w *window) queryCharPosition(q *imeCharPosition) bool {
	if q.size < uint32(unsafe.Sizeof(*q)) {
		return false
	}
	res, ok := w.ime.queryCharPosition(q.charPos, w.imeHooks())
	if !ok {
		return false
	}
	q.pt = res.pt
	q.lineHeight = res.lineHeight
	q.document = res.document
	return true
}

// SetTextInput implements platform.Window.
func (w *window) SetTextInput(ti *platform.TextInput) {
	w.ime.setTextInput(ti, w.imeHooks())
}

func (w *window) syncIMEContext() bool {
	return w.ime.syncIMEContext(w.imeHooks())
}
