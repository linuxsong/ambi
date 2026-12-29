//go:build linux && !android && (amd64 || arm64)

package x11

import (
	"fmt"
	"os"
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

func preeditCallbacks() {
	preeditOnce.Do(func() {
		preeditStart.callback = purego.NewCallback(func(ic, _, _ uintptr) uintptr {
			if platform.ActiveFFITripped() {
				return 0
			}
			defer func() {
				if r := recover(); r != nil {
					platform.CatchActiveFFIPanic(r)
				}
			}()
			imTrace("cb start")
			if w := icWindow(ic); w != nil {
				w.ximPreeditReset()
			}
			return ^uintptr(0) // -1: no length limit
		})
		preeditDone.callback = purego.NewCallback(func(ic, _, _ uintptr) {
			if platform.ActiveFFITripped() {
				return
			}
			defer func() {
				if r := recover(); r != nil {
					platform.CatchActiveFFIPanic(r)
				}
			}()
			imTrace("cb done")
			if w := icWindow(ic); w != nil {
				w.ximPreeditReset()
			}
		})
		preeditDraw.callback = purego.NewCallback(func(ic, _ uintptr, data *ximPreeditDraw) {
			if platform.ActiveFFITripped() {
				return
			}
			defer func() {
				if r := recover(); r != nil {
					platform.CatchActiveFFIPanic(r)
				}
			}()
			if w := icWindow(ic); w != nil && data != nil {
				w.drawPreedit(data)
			}
		})
		preeditCaret.callback = purego.NewCallback(func(ic, _ uintptr, data *ximPreeditCaret) {
			if platform.ActiveFFITripped() {
				return
			}
			defer func() {
				if r := recover(); r != nil {
					platform.CatchActiveFFIPanic(r)
				}
			}()
			if w := icWindow(ic); w != nil && data != nil {
				w.movePreeditCaret(data)
			}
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

// setPreedit replaces the composition; the change is reported by
// deliverPreedit.
func (w *window) setPreedit(text []rune, caret int) {
	w.updatePreedit(text, caret, false)
}

func (w *window) updatePreedit(text []rune, caret int, fromXIM bool) {
	if w.secure {
		text = nil // a late draw for a composition before the password field
	}
	if len(text) == 0 && len(w.preedit) == 0 {
		return
	}
	w.preedit = text
	w.preeditCaret = max(0, min(len(text), caret))
	w.preeditDirty = true
	w.preeditFromXIM = fromXIM
}

func (w *window) ximPreeditIgnored() bool {
	return w.resetPending || w.resetDraining
}

func (w *window) ximPreeditReset() {
	if w.ximPreeditIgnored() {
		return
	}
	w.updatePreedit(nil, 0, true)
}

func (w *window) drawPreedit(d *ximPreeditDraw) {
	if w.ximPreeditIgnored() {
		return
	}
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
			w.updatePreedit(w.preedit, int(d.caret), true)
			return
		}
		repl = ximTextRunes(t)
	}
	text := make([]rune, 0, n-(end-first)+len(repl))
	text = append(append(append(text, w.preedit[:first]...), repl...), w.preedit[end:]...)
	w.updatePreedit(text, int(d.caret), true)
}

func (w *window) movePreeditCaret(d *ximPreeditCaret) {
	if w.ximPreeditIgnored() {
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
	w.updatePreedit(w.preedit, pos, true)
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

// clearPreedit drops the composition (context reset or gone).
func (w *window) clearPreedit() { w.updatePreedit(nil, 0, false) }

// clearPreeditSilent drops local preedit state without marking preeditDirty
// so deliverPreedit does not echo Preedit("") into a new or reset session.
func (w *window) clearPreeditSilent() {
	w.preedit = nil
	w.preeditCaret = 0
	w.preeditDirty = false
	w.preeditFromXIM = false
}

// deliverPreedit reports changed compositions to the handlers. It runs
// from the event loop, outside Xlib calls. Late non-empty preedit draws and
// XIM-originated empty resets after focus loss, field switch, or during
// XmbResetIC drain are dropped consistently with acceptsIMCommit (P2-4, P2-1).
func (p *plat) deliverPreedit() {
	for _, w := range p.order {
		if !w.preeditDirty || w.closed {
			continue
		}
		s, caret := string(w.preedit), len(string(w.preedit[:w.preeditCaret]))
		fromXIM := w.preeditFromXIM
		gen := w.imSessionGen
		if (s != "" || fromXIM) && !w.acceptsIMCommit() {
			imTrace("preedit window=%d dropped (inactive or stale field)", w.id)
			if !w.closed && w.imSessionGen == gen {
				w.clearPreeditSilent()
			}
			continue
		}
		session := w.textSession
		w.preeditDirty = false
		w.preeditFromXIM = false
		if session == 0 {
			continue
		}
		imTrace("preedit window=%d text=%q caret=%d", w.id, s, caret)
		w.h.Preedit(x11PreeditEvent(session, s, caret))
	}
}
