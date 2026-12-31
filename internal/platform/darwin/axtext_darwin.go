//go:build darwin && !ios && arm64

package darwin

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/ebitengine/purego/objc"

	"github.com/linuxsong/ambi/internal/platform"
)

// Text field elements (ADR-022). A textfield node that takes focus and is
// no password field is an AmbiPlatformAXTextField, which answers
// NSAccessibility's text attributes so VoiceOver reads and navigates it like
// an NSTextField: its value, character count, selection, lines, the string
// and screen frame of a range, the range at a point. The focused Drawn
// field's answers come from Handler.TextState, TextRect and TextIndexAt,
// live, except that while the pointer is still making a selection in it
// the selection is the one assistive technologies were last told of
// (toldSelection); any other field's from its published value. Lines are
// hard lines (split at "\n"), offsets UTF-16 as everywhere in AppKit. The
// ui reports the selection with every TextInput, so the element posts
// AXSelectedTextChanged when it moves (once the pointer lets go of a
// selection it is making); value changes are posted when the tree is
// published.
//
// An editable field (one with set_value) is an
// AmbiPlatformAXEditableTextField, whose value, selected text and selection
// are settable like an editable NSTextView's. Whole-value writes
// (setAccessibilityValue:) route through axSetValue and
// platform.AXValueHandler.AXSetValue without requiring focus while guarding
// against active IME composition on the same target. Selection and selected-
// text writes still route through axTextSet and edit only the focused Drawn
// field. AppKit tells other processes an attribute is settable when the
// element's class implements its setter, whatever
// isAccessibilitySelectorAllowed: answers, so a read-only field's class
// has none.

// axMethod is an NSAccessibility method with the arm64 type encoding used
// when the protocol does not list it.
type axMethod struct {
	name, enc string
	fn        any
}

// axTextMethods are AmbiPlatformAXTextField's NSAccessibility methods.
var axTextMethods = []axMethod{
	{"accessibilityValue", "@16@0:8", func(self objc.ID, _ objc.SEL) objc.ID {
		if a := mainApp(); a != nil {
			a.enterCallback()
			defer a.leaveCallback()
		}
		t, ok := axTextOf(self)
		if !ok {
			return 0
		}
		return nsStringUTF16(t.st.Text)
	}},
	{"accessibilityNumberOfCharacters", "q16@0:8", func(self objc.ID, _ objc.SEL) int64 {
		if a := mainApp(); a != nil {
			a.enterCallback()
			defer a.leaveCallback()
		}
		t, _ := axTextOf(self)
		return int64(utf16Index(t.st.Text, len(t.st.Text)))
	}},
	{"accessibilitySelectedText", "@16@0:8", func(self objc.ID, _ objc.SEL) objc.ID {
		if a := mainApp(); a != nil {
			a.enterCallback()
			defer a.leaveCallback()
		}
		t, ok := axTextOf(self)
		if !ok {
			return 0
		}
		return nsStringUTF16(t.st.Text[t.st.SelStart:t.st.SelEnd])
	}},
	{"accessibilitySelectedTextRange", "{_NSRange=QQ}16@0:8", func(self objc.ID, _ objc.SEL) nsRange {
		if a := mainApp(); a != nil {
			a.enterCallback()
			defer a.leaveCallback()
		}
		t, _ := axTextOf(self)
		return range16(t.st.Text, t.st.SelStart, t.st.SelEnd)
	}},
	{"accessibilitySelectedTextRanges", "@16@0:8", func(self objc.ID, _ objc.SEL) objc.ID {
		if a := mainApp(); a != nil {
			a.enterCallback()
			defer a.leaveCallback()
		}
		t, ok := axTextOf(self)
		if !ok {
			return 0
		}
		return send(class("NSArray"), "arrayWithObject:", axRangeValue(range16(t.st.Text, t.st.SelStart, t.st.SelEnd)))
	}},
	{"accessibilityVisibleCharacterRange", "{_NSRange=QQ}16@0:8", func(self objc.ID, _ objc.SEL) nsRange {
		if a := mainApp(); a != nil {
			a.enterCallback()
			defer a.leaveCallback()
		}
		t, _ := axTextOf(self)
		return range16(t.st.Text, 0, len(t.st.Text))
	}},
	{"accessibilityInsertionPointLineNumber", "q16@0:8", func(self objc.ID, _ objc.SEL) int64 {
		if a := mainApp(); a != nil {
			a.enterCallback()
			defer a.leaveCallback()
		}
		t, _ := axTextOf(self)
		return int64(strings.Count(t.st.Text[:t.st.SelEnd], "\n"))
	}},
	{"accessibilityStringForRange:", "@32@0:8{_NSRange=QQ}16", func(self objc.ID, _ objc.SEL, r nsRange) objc.ID {
		if a := mainApp(); a != nil {
			a.enterCallback()
			defer a.leaveCallback()
		}
		t, ok := axTextOf(self)
		start, end, in := byteRange(t.st.Text, r)
		if !ok || !in {
			return 0
		}
		return nsStringUTF16(t.st.Text[start:end])
	}},
	{"accessibilityAttributedStringForRange:", "@32@0:8{_NSRange=QQ}16", func(self objc.ID, _ objc.SEL, r nsRange) objc.ID {
		if a := mainApp(); a != nil {
			a.enterCallback()
			defer a.leaveCallback()
		}
		t, ok := axTextOf(self)
		start, end, in := byteRange(t.st.Text, r)
		if !ok || !in {
			return 0
		}
		s := nsStringUTF16(t.st.Text[start:end])
		return send(send(send(class("NSAttributedString"), "alloc"), "initWithString:", s), "autorelease")
	}},
	{"accessibilityLineForIndex:", "q24@0:8q16", func(self objc.ID, _ objc.SEL, i int64) int64 {
		if a := mainApp(); a != nil {
			a.enterCallback()
			defer a.leaveCallback()
		}
		t, _ := axTextOf(self)
		return int64(strings.Count(t.st.Text[:byteIndex(t.st.Text, uint64(max(i, 0)), false)], "\n"))
	}},
	{"accessibilityRangeForLine:", "{_NSRange=QQ}24@0:8q16", func(self objc.ID, _ objc.SEL, line int64) nsRange {
		if a := mainApp(); a != nil {
			a.enterCallback()
			defer a.leaveCallback()
		}
		t, _ := axTextOf(self)
		start, end := hardLine(t.st.Text, line)
		return range16(t.st.Text, start, end)
	}},
	{"accessibilityRangeForIndex:", "{_NSRange=QQ}24@0:8q16", func(self objc.ID, _ objc.SEL, i int64) nsRange {
		if a := mainApp(); a != nil {
			a.enterCallback()
			defer a.leaveCallback()
		}
		t, _ := axTextOf(self)
		return characterRange(t.st.Text, uint64(max(i, 0)))
	}},
	{"accessibilityStyleRangeForIndex:", "{_NSRange=QQ}24@0:8q16", func(self objc.ID, _ objc.SEL, _ int64) nsRange {
		if a := mainApp(); a != nil {
			a.enterCallback()
			defer a.leaveCallback()
		}
		t, _ := axTextOf(self)
		return range16(t.st.Text, 0, len(t.st.Text)) // one style
	}},
	{"accessibilityFrameForRange:", "{CGRect={CGPoint=dd}{CGSize=dd}}32@0:8{_NSRange=QQ}16", func(self objc.ID, _ objc.SEL, r nsRange) nsRect {
		if a := mainApp(); a != nil {
			a.enterCallback()
			defer a.leaveCallback()
		}
		t, ok := axTextOf(self)
		if ok && t.live {
			if start, end, in := byteRange(t.st.Text, r); in {
				if x, y, width, height, ok := t.w.h.TextRect(start, end); ok && t.w.live() {
					return t.w.screenRect(x, y, width, height, msgRect(t.w.view, sel("bounds")).Size.H)
				}
			}
		}
		return msgRect(self, sel("accessibilityFrame"))
	}},
	{"accessibilityRangeForPosition:", "{_NSRange=QQ}32@0:8{CGPoint=dd}16", func(self objc.ID, _ objc.SEL, p nsPoint) nsRange {
		if a := mainApp(); a != nil {
			a.enterCallback()
			defer a.leaveCallback()
		}
		t, ok := axTextOf(self)
		if !ok || !t.live {
			return nsRange{Location: nsNotFound}
		}
		wp := msgPointToPt(t.w.nsWindow, sel("convertPointFromScreen:"), p)
		vp := msgConvPoint(t.w.view, sel("convertPoint:fromView:"), wp, 0)
		i := t.w.h.TextIndexAt(float32(vp.X), float32(vp.Y))
		if i < 0 {
			return nsRange{Location: nsNotFound}
		}
		return characterRange(t.st.Text, utf16Index(t.st.Text, i))
	}},
}

// axEditableTextMethods are AmbiPlatformAXEditableTextField's setters, as
// axTextMethods.
var axEditableTextMethods = []axMethod{
	{"setAccessibilityValue:", "v24@0:8@16", axSetValue},
	{"setAccessibilitySelectedText:", "v24@0:8@16", func(self objc.ID, _ objc.SEL, v objc.ID) {
		if s, ok := axStringArg(v); ok {
			axTextSet(self, func(w *window, st platform.TextState) {
				w.h.ReplaceText(st.SelStart, st.SelEnd, s)
			})
		}
	}},
	{"setAccessibilitySelectedTextRange:", "v32@0:8{_NSRange=QQ}16", func(self objc.ID, _ objc.SEL, r nsRange) {
		axTextSelect(self, r)
	}},
	{"setAccessibilitySelectedTextRanges:", "v24@0:8@16", func(self objc.ID, _ objc.SEL, ranges objc.ID) {
		// One selection: the first range.
		if ranges == 0 || !sendBool(ranges, "isKindOfClass:", class("NSArray")) || send(ranges, "count") == 0 {
			return
		}
		if v := send(ranges, "objectAtIndex:", uint64(0)); sendBool(v, "isKindOfClass:", class("NSValue")) {
			axTextSelect(self, msgRange(v, sel("rangeValue")))
		}
	}},
}

// addAXText adds methods to cls with NSAccessibility's own type encodings
// (see addTextInputClient).
func addAXText(cls objc.Class, methods []axMethod) error {
	types := map[string]string{}
	if p := objc.GetProtocol("NSAccessibility"); p != nil {
		for _, required := range []bool{true, false} {
			for _, d := range p.CopyMethodDescriptionList(required, true) {
				types[d.Name()] = d.Types()
			}
		}
	}
	for _, m := range methods {
		enc := types[m.name]
		if enc == "" {
			enc = m.enc
		}
		if !addMethodGuarded(cls, sel(m.name), m.fn, enc) {
			return fmt.Errorf("darwin: cannot add %s", m.name)
		}
	}
	return nil
}

// axText is a text field element's document.
type axText struct {
	w    *window
	st   platform.TextState // selection valid and ordered
	live bool               // the focused Drawn field's, from the Handler
}

// axTextOf returns the document of text field element self: the Handler's
// for the focused Drawn field (main thread only), the published value
// otherwise.
func axTextOf(self objc.ID) (axText, bool) {
	r, ok := axLookup(self)
	if !ok || !r.text || !axRecordLive(r) {
		return axText{}, false
	}
	platform.NoteExternalEvent(platform.ExternalEventAccessibility)
	if w := r.win; isMainThread() && w.live() && w.ime.drawn && w.ime.id == r.id {
		if st, ok := w.textState(); ok && st.SelStart >= 0 && st.SelStart <= st.SelEnd && st.SelEnd <= len(st.Text) {
			if w.ime.selecting {
				st = toldSelection(st, w.ime.sel)
			}
			return axText{w: w, st: st, live: true}, true
		}
	}
	return axText{w: r.win, st: platform.TextState{Text: r.value, MarkStart: -1, MarkEnd: -1}}, true
}

// toldSelection gives st the selection assistive technologies were last
// told of, sel, while the pointer is still making one (D1119). VoiceOver
// reads a selection change as the difference from the selection it last
// got, and it asks for the selection when focus moves to a field with a
// press: a selection half made then would turn the notification posted on
// release into a reading of the rest. st keeps its own selection when sel
// does not fit its text.
func toldSelection(st platform.TextState, sel [2]int) platform.TextState {
	a, b := sel[0], sel[1]
	at := func(i int) bool { return i == len(st.Text) || utf8.RuneStart(st.Text[i]) }
	if composing(st) || a < 0 || a > b || b > len(st.Text) || !at(a) || !at(b) {
		return st
	}
	st.SelStart, st.SelEnd = a, b
	return st
}

// axTextSet enqueues an assistive technology's change to editable text
// field element self, like its actions: on the UI thread, set gets the
// document of the focused Drawn field when that is still the element's
// field and has no composition; other fields ignore it.
func axTextSet(self objc.ID, set func(w *window, st platform.TextState)) {
	r, ok := axLookup(self)
	if !ok || !r.text || !axRecordLive(r) {
		return
	}
	platform.NoteExternalEvent(platform.ExternalEventAccessibility)
	if !r.editable || r.win.app == nil {
		return
	}
	w, id := r.win, r.id
	w.app.Post(func() {
		if !w.live() || !w.ime.drawn || w.ime.id != id {
			return
		}
		st, ok := w.textState()
		if ok && !composing(st) && st.SelStart >= 0 && st.SelStart <= st.SelEnd && st.SelEnd <= len(st.Text) {
			set(w, st)
		}
	})
}

// axTextSelect enqueues selecting r of text field element self, in the
// document as it is when the selection is set.
func axTextSelect(self objc.ID, r nsRange) {
	axTextSet(self, func(w *window, st platform.TextState) {
		if start, end, ok := byteRange(st.Text, r); ok {
			w.h.SelectText(start, end)
		}
	})
}

// axStringArg reads a string a setter got; ok is false for other objects.
func axStringArg(v objc.ID) (string, bool) {
	if v == 0 || !sendBool(v, "isKindOfClass:", class("NSString")) && !sendBool(v, "isKindOfClass:", class("NSAttributedString")) {
		return "", false
	}
	return stringArg(v), true
}

// axRangeValue boxes r in an NSValue.
func axRangeValue(r nsRange) objc.ID {
	return send(class("NSValue"), "valueWithRange:", r)
}

// hardLine returns the byte range of line (from 0) of s, with its "\n";
// an empty range at the end past the last line.
func hardLine(s string, line int64) (start, end int) {
	for ; line > 0; line-- {
		i := strings.IndexByte(s[start:], '\n')
		if i < 0 {
			return len(s), len(s)
		}
		start += i + 1
	}
	if i := strings.IndexByte(s[start:], '\n'); i >= 0 {
		return start, start + i + 1
	}
	return start, len(s)
}

// characterRange returns the composed character sequence of s at UTF-16
// index u, or an empty range at the end.
func characterRange(s string, u uint64) nsRange {
	winStart, winEnd, winStart16, total16, atOrBeyondEnd := findClusterWindow(s, u, 0)
	if atOrBeyondEnd {
		return nsRange{Location: total16}
	}
	winStr := nsStringUTF16(s[winStart:winEnd])
	localRes := msgRangeAt(winStr, sel("rangeOfComposedCharacterSequenceAtIndex:"), u-winStart16)
	return nsRange{Location: winStart16 + localRes.Location, Length: localRes.Length}
}

// axTextSelected tells assistive technologies that the selection of the
// focused Drawn field id moved. Like NSTextView's, the notification has no
// user info: they compare the selection with the one they knew.
func (w *window) axTextSelected(id string) {
	if w.ax.disabled || !w.ax.active {
		return
	}
	if info := w.ax.nodes[axKey{id: id}]; info != nil && info.classKind.hasText() {
		nsAccessibilityPostNotification(info.el, nsString("AXSelectedTextChanged"))
	}
}
