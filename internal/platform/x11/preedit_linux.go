//go:build linux && !android && (amd64 || arm64)

package x11

import (
	"fmt"
	"os"
	"slices"
	"sync"
	"unicode/utf8"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/linuxsong/ambi/internal/platform"
)

// On-the-spot preedit.
//
// When the input method supports XIMPreeditCallbacks, input contexts use
// that style: the server sends the composition through the preedit
// callbacks and the ui draws it inside the focused field (Handler.Preedit),
// with the candidate window placed at XNSpotLocation. Otherwise contexts use
// XIMPreeditNothing and the input method shows the composition in its own
// window. AMBI_XIM_STYLE=nothing forces the latter.
//
// The callbacks run inside Xlib calls (XFilterEvent, XmbResetIC, ...), so
// they only record the composition; deliverPreedit reports it from the
// event loop.

// ximText is XIMText.
type ximText struct {
	length          uint16
	_               [6]byte
	feedback        uintptr
	encodingIsWchar int32
	_               int32
	str             unsafe.Pointer // char* or wchar_t*
}

// ximPreeditDraw is XIMPreeditDrawCallbackStruct.
type ximPreeditDraw struct {
	caret, chgFirst, chgLength int32
	_                          int32
	text                       *ximText
}

// ximPreeditCaret is XIMPreeditCaretCallbackStruct.
type ximPreeditCaret struct {
	position, direction, style int32
}

// XIMCaretDirection values.
const (
	ximForwardChar      = 0
	ximBackwardChar     = 1
	ximLineStart        = 8
	ximLineEnd          = 9
	ximAbsolutePosition = 10
)

var (
	preeditOnce sync.Once
	// Package-level so the XIMCallback structs Xlib keeps pointers to stay
	// put; purego callbacks are never freed.
	preeditStart, preeditDone, preeditDraw, preeditCaret ximCallback
)

func onPreeditStartCallback(ic uintptr) uintptr {
	defer func() {
		if r := recover(); r != nil {
			platform.FatalFFIPanic(r)
		}
	}()
	imTrace("cb start")
	if w := icWindow(ic); w != nil {
		w.ximPreeditReset()
	}
	return ^uintptr(0) // -1: no length limit
}

func onPreeditDoneCallback(ic uintptr) {
	defer func() {
		if r := recover(); r != nil {
			platform.FatalFFIPanic(r)
		}
	}()
	imTrace("cb done")
	if w := icWindow(ic); w != nil {
		w.ximPreeditReset()
	}
}

func onPreeditDrawCallback(ic uintptr, data *ximPreeditDraw) {
	defer func() {
		if r := recover(); r != nil {
			platform.FatalFFIPanic(r)
		}
	}()
	if w := icWindow(ic); w != nil && data != nil {
		w.drawPreedit(data)
	}
}

func onPreeditCaretCallback(ic uintptr, data *ximPreeditCaret) {
	defer func() {
		if r := recover(); r != nil {
			platform.FatalFFIPanic(r)
		}
	}()
	if w := icWindow(ic); w != nil && data != nil {
		w.movePreeditCaret(data)
	}
}

func preeditCallbacks() {
	preeditOnce.Do(func() {
		preeditStart.callback = purego.NewCallback(func(ic, _, _ uintptr) uintptr {
			return onPreeditStartCallback(ic)
		})
		preeditDone.callback = purego.NewCallback(func(ic, _, _ uintptr) {
			onPreeditDoneCallback(ic)
		})
		preeditDraw.callback = purego.NewCallback(func(ic, _ uintptr, data *ximPreeditDraw) {
			onPreeditDrawCallback(ic, data)
		})
		preeditCaret.callback = purego.NewCallback(func(ic, _ uintptr, data *ximPreeditCaret) {
			onPreeditCaretCallback(ic, data)
		})
	})
}

// icWindow finds the window owning input context ic.
func icWindow(ic uintptr) *window {
	if ic == 0 {
		return nil
	}
	var found *window
	imPlatform(func(p *plat) bool {
		for _, w := range p.order {
			if w.ic == ic {
				found = w
				return true
			}
		}
		return false
	})
	return found
}

// chooseIMStyle picks the input style for new contexts from the styles the
// input method supports.
func (p *plat) chooseIMStyle() {
	p.imStyle = ximPreeditNothing | ximStatusNothing
	if os.Getenv("AMBI_XIM_STYLE") == "nothing" {
		return
	}
	var styles unsafe.Pointer // XIMStyles*
	if p.x.getIMValues(p.im, cPtr(xnQueryInputStyle), &styles, 0) != 0 || styles == nil {
		return
	}
	defer p.x.free(styles)
	s := (*struct {
		count uint16
		_     [6]byte
		list  *uint64 // XIMStyle (unsigned long)
	})(styles)
	if s.list == nil {
		return
	}
	list := unsafe.Slice(s.list, int(s.count))
	imTrace("styles: %#x", list)
	for _, st := range list {
		if st == ximPreeditCallbacks|ximStatusNothing || st == ximPreeditCallbacks|ximStatusNone {
			p.imStyle = st
			return
		}
	}
}

// styleName names the preedit part of an input style for imTrace.
func styleName(st uint64) string {
	if st&ximPreeditCallbacks != 0 {
		return "on-the-spot"
	}
	return "nothing"
}

// createOnTheSpotIC creates an input context with the preedit callbacks.
func (w *window) createOnTheSpotIC() uintptr {
	p := w.p
	preeditCallbacks()
	list := p.x.vaCreateNestedList(0,
		cPtr(xnPreeditStartCB), uintptr(unsafe.Pointer(&preeditStart)),
		cPtr(xnPreeditDoneCB), uintptr(unsafe.Pointer(&preeditDone)),
		cPtr(xnPreeditDrawCB), uintptr(unsafe.Pointer(&preeditDraw)),
		cPtr(xnPreeditCaretCB), uintptr(unsafe.Pointer(&preeditCaret)), 0)
	if list == nil {
		return 0
	}
	defer p.x.free(list)
	return p.x.createIC(p.im,
		cPtr(xnInputStyle), uintptr(p.imStyle),
		cPtr(xnClientWindow), uintptr(w.id),
		cPtr(xnFocusWindow), uintptr(w.id),
		cPtr(xnPreeditAttributes), uintptr(list), 0)
}

func (w *window) withIMMute(fn func()) {
	w.imMuteDepth++
	defer func() { w.imMuteDepth-- }()
	fn()
}

func (w *window) preeditSessionActive() bool {
	return !w.closed && !w.hidden && w.textActive && w.textSession != 0 && !w.secure && !w.ximPreeditIgnored()
}

// ximAcceptsPreedit reports whether synchronous XIM preedit callbacks are
// accepted for w's currently focused IME session (D4679).
func (w *window) ximAcceptsPreedit() bool {
	return w.imCommitEligible() && w.imMuteDepth == 0
}

func (w *window) updatePreedit(text []rune, caret int, session, rev uint64) {
	if w.secure {
		text = nil // a late draw for a composition before the password field
	}
	if len(text) == 0 && len(w.preedit) == 0 {
		return
	}
	w.preedit = text
	w.preeditCaret = max(0, min(len(text), caret))
	w.preeditDirty = true
	w.preeditFromXIM = true
	w.preeditSession = session
	w.preeditRev = rev
}

func (w *window) ximPreeditIgnored() bool {
	return w.resetPending || w.resetDraining
}

func (w *window) ximPreeditReset() {
	if !w.ximAcceptsPreedit() {
		return
	}
	w.updatePreedit(nil, 0, w.textSession, w.textTargetRev)
}

func (w *window) drawPreedit(d *ximPreeditDraw) {
	if !w.ximAcceptsPreedit() {
		return
	}
	session, rev := w.textSession, w.textTargetRev
	if imTraceOn {
		t := "<nil>"
		if d.text != nil {
			t = fmt.Sprintf("%q/%d", string(ximTextRunes(d.text)), d.text.length)
		}
		imTrace("cb draw caret=%d first=%d length=%d text=%s", d.caret, d.chgFirst, d.chgLength, t)
	}
	n := len(w.preedit)
	first := max(0, min(n, int(d.chgFirst)))
	end := max(first, min(n, first+int(d.chgLength)))
	var repl []rune
	if t := d.text; t != nil {
		if t.str == nil && t.length > 0 {
			// Only the feedback (highlighting) changed.
			w.updatePreedit(w.preedit, int(d.caret), session, rev)
			return
		}
		repl = ximTextRunes(t)
	}
	text := make([]rune, 0, n-(end-first)+len(repl))
	text = append(append(append(text, w.preedit[:first]...), repl...), w.preedit[end:]...)
	w.updatePreedit(text, int(d.caret), session, rev)
}

func (w *window) movePreeditCaret(d *ximPreeditCaret) {
	if !w.ximAcceptsPreedit() {
		return
	}
	imTrace("cb caret position=%d direction=%d", d.position, d.direction)
	pos := w.preeditCaret
	switch d.direction {
	case ximForwardChar:
		pos++
	case ximBackwardChar:
		pos--
	case ximLineStart:
		pos = 0
	case ximLineEnd:
		pos = len(w.preedit)
	case ximAbsolutePosition:
		pos = int(d.position)
	}
	w.updatePreedit(w.preedit, pos, w.textSession, w.textTargetRev)
	d.position = int32(w.preeditCaret) // the input method reads the result back
}

// ximTextRunes decodes an XIMText string (locale multibyte, UTF-8 here, or
// wchar_t, UTF-32 on Linux).
func ximTextRunes(t *ximText) []rune {
	if t.str == nil {
		return nil
	}
	if t.encodingIsWchar != 0 {
		ws := unsafe.Slice((*int32)(t.str), int(t.length))
		rs := make([]rune, 0, len(ws))
		for _, r := range ws {
			if r != 0 && utf8.ValidRune(r) {
				rs = append(rs, r)
			}
		}
		return rs
	}
	n := 0
	for *(*byte)(unsafe.Add(t.str, n)) != 0 {
		n++
	}
	return []rune(string(unsafe.Slice((*byte)(t.str), n)))
}

// retireIMEForBoundary atomically retires active IME composition across
// focus loss, Hide, and HidePanel (D4679). It snapshots owned preedit and any
// pending empty preedit clear before advance mutates visibility/focus state,
// bumps textTargetRev and clears local state silently, schedules XmbResetIC
// only if a live non-empty composition was active, updates IC focus, and
// synchronously delivers at most one empty PreeditEvent before the caller
// continues to FocusChanged/VisibilityChanged.
func (w *window) retireIMEForBoundary(advance func()) {
	hadOwned := w.hasOwnedNonEmptyPreedit()
	owesClear := w.owesPreeditClear()
	prevSess := w.textSession
	if advance != nil {
		advance()
	}
	w.textTargetRev++
	w.imResetClearSession = 0
	w.clearPreeditSilent()
	if hadOwned {
		w.resetPending = w.ic != 0
	}
	w.updateICFocus()
	if owesClear && prevSess != 0 && !w.closed && w.h != nil {
		w.h.Preedit(platform.PreeditEvent{Session: prevSess})
	}
}

// clearPreeditSilent drops local preedit state without marking preeditDirty
// so deliverPreedit does not echo Preedit("") into a new or reset session.
func (w *window) clearPreeditSilent() {
	w.preedit = nil
	w.preeditCaret = 0
	w.preeditDirty = false
	w.preeditFromXIM = false
	w.preeditSession = 0
	w.preeditRev = 0
}

func (w *window) hasOwnedNonEmptyPreedit() bool {
	if len(w.preedit) == 0 || !w.preeditSessionActive() {
		return false
	}
	if w.preeditDirty {
		return w.preeditSession == w.textSession && w.preeditRev == w.textTargetRev
	}
	return w.preeditSession == w.textSession
}

// owesPreeditClear reports whether w's currently active session still owes its
// handler an empty PreeditEvent: either a live non-empty composition, a captured
// imLost/reopenIM clear barrier, or an undelivered empty XIM/flush clear.
func (w *window) owesPreeditClear() bool {
	if !w.preeditSessionActive() {
		return false
	}
	return w.hasOwnedNonEmptyPreedit() ||
		w.imResetClearSession == w.textSession ||
		(w.preeditDirty && len(w.preedit) == 0 && w.preeditOwnerMatches())
}

// captureIMResetPreedit snapshots an active composition or pending empty clear
// owned by w's current session before IM loss or reopen clears local state silently.
func (w *window) captureIMResetPreedit() {
	if w.imResetClearSession == 0 && w.owesPreeditClear() {
		w.imResetClearSession = w.textSession
	}
	w.clearPreeditSilent()
}

func (w *window) preeditOwnerMatches() bool {
	return w.preeditSession != 0 &&
		w.preeditSession == w.textSession &&
		w.preeditRev == w.textTargetRev &&
		w.preeditSessionActive()
}

// deliverPreedit reports changed compositions to the handlers. It runs from
// the event loop, outside Xlib calls, verifying envelope ownership and
// consuming dirty state before invoking Handler.Preedit (D4676 P0-3, D4679).
func (p *plat) deliverPreedit() {
	for _, w := range slices.Clone(p.order) {
		if !w.preeditDirty || w.closed {
			continue
		}
		s, caret := string(w.preedit), len(string(w.preedit[:w.preeditCaret]))
		fromXIM := w.preeditFromXIM
		valid := w.preeditOwnerMatches() && (!fromXIM && s == "" || w.focused)
		if !valid {
			imTrace("preedit window=%d dropped (inactive or stale envelope)", w.id)
			w.clearPreeditSilent()
			continue
		}
		ev := x11PreeditEvent(w.preeditSession, s, caret)
		w.preeditDirty = false
		w.preeditFromXIM = false
		w.preeditRev = 0
		if s == "" {
			w.preeditSession = 0
		}
		imTrace("preedit window=%d text=%q caret=%d", w.id, s, caret)
		w.h.Preedit(ev)
	}
}
