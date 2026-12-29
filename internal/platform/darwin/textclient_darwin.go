//go:build darwin && !ios && arm64

package darwin

import (
	"errors"
	"fmt"

	"github.com/ebitengine/purego/objc"

	"github.com/linuxsong/ambi/internal/platform"
)

// imeState is the content view's input method session for a self-drawn
// text field (ADR-022). The ui owns the document, the selection and the
// composition; every NSTextInputClient answer is derived from
// Handler.TextState when asked. Main-thread only.
type imeState struct {
	drawn      bool       // a ui text field is focused
	id         string     // its accessibility ID
	fieldKey   uint64     // non-zero monotonic IME session key (D4672)
	resetSeq   uint32     // last CompositionResetSeq within session
	drawnSeq   uint64     // monotonic setDrawn generation guarding discardInput reentrancy
	sessionSeq uint64     // monotonic IME session generation guarding callback reentrancy
	secure     bool       // it is a password field (secureinput_darwin.go)
	geom       [7]float32 // its rect and caret, to tell the input method when characters move
	sel        [2]int     // its selection assistive technologies were told of, or got with focus
	// selecting is set while the pointer pressed in it still makes a
	// selection; assistive technologies get sel meanwhile (axTextOf).
	selecting bool

	key        objc.ID // key-down being passed through the input context, or 0
	keyUsed    bool    // key already reached the ui as a command
	reported   bool    // the input context reported something to the ui while handling key
	mouse      bool    // the input context took the left-button press in progress
	muted      bool    // drop callbacks while the input context discards its composition
	committing bool    // guards commitComposition against reentrant double commit (P1-5)
}

// textInputMethods are AmbiPlatformView's required NSTextInputClient
// methods.
var textInputMethods = []struct {
	name string
	fn   any
}{
	{"insertText:replacementRange:", func(self objc.ID, _ objc.SEL, str objc.ID, replacement nsRange) {
		if a := viewApp(self); a != nil {
			a.enterCallback()
			defer a.leaveCallback()
		}
		if w := imeWindow(self); w != nil {
			w.imeInsertText(stringArg(str), replacement)
		}
	}},
	{"doCommandBySelector:", func(self objc.ID, cmd objc.SEL, command objc.SEL) {
		if a := viewApp(self); a != nil {
			a.enterCallback()
			defer a.leaveCallback()
		}
		if w := viewWindow(self); w != nil && w.live() && w.ime.drawn {
			if !w.ime.muted {
				w.imeCommand(command)
			}
			return
		}
		msgSuperID(&objcSuper{receiver: self, class: clsView}, cmd, objc.ID(command))
	}},
	{"setMarkedText:selectedRange:replacementRange:", func(self objc.ID, _ objc.SEL, str objc.ID, selected, replacement nsRange) {
		if a := viewApp(self); a != nil {
			a.enterCallback()
			defer a.leaveCallback()
		}
		if w := imeWindow(self); w != nil {
			w.imeSetMarkedText(stringArg(str), selected, replacement)
		}
	}},
	{"unmarkText", func(self objc.ID, _ objc.SEL) {
		if a := viewApp(self); a != nil {
			a.enterCallback()
			defer a.leaveCallback()
		}
		if w := imeWindow(self); w != nil {
			w.commitComposition()
		}
	}},
	{"selectedRange", func(self objc.ID, _ objc.SEL) nsRange {
		if a := viewApp(self); a != nil {
			a.enterCallback()
			defer a.leaveCallback()
		}
		if st, ok := viewTextState(self); ok {
			return range16(st.Text, st.SelStart, st.SelEnd)
		}
		return nsRange{Location: nsNotFound}
	}},
	{"markedRange", func(self objc.ID, _ objc.SEL) nsRange {
		if a := viewApp(self); a != nil {
			a.enterCallback()
			defer a.leaveCallback()
		}
		if st, ok := viewTextState(self); ok && composing(st) {
			return range16(st.Text, st.MarkStart, st.MarkEnd)
		}
		return nsRange{Location: nsNotFound}
	}},
	{"hasMarkedText", func(self objc.ID, _ objc.SEL) bool {
		if a := viewApp(self); a != nil {
			a.enterCallback()
			defer a.leaveCallback()
		}
		st, ok := viewTextState(self)
		return ok && composing(st)
	}},
	{"attributedSubstringForProposedRange:actualRange:", func(self objc.ID, _ objc.SEL, r nsRange, actual *nsRange) objc.ID {
		if a := viewApp(self); a != nil {
			a.enterCallback()
			defer a.leaveCallback()
		}
		if actual != nil {
			*actual = nsRange{Location: nsNotFound}
		}
		w := viewWindow(self)
		if w == nil || w.ime.secure {
			return 0 // a password stays out of input methods
		}
		st, ok := w.textState()
		if !ok {
			return 0
		}
		res, sub, inBounds := composedRangeInWindow(st.Text, r, true)
		if !inBounds {
			return 0 // includes NSNotFound
		}
		if actual != nil {
			*actual = res
		}
		if sub == 0 {
			sub = send(class("NSString"), "string")
		}
		return send(send(send(class("NSAttributedString"), "alloc"), "initWithString:", sub), "autorelease")
	}},
	{"validAttributesForMarkedText", func(objc.ID, objc.SEL) objc.ID {
		return send(class("NSArray"), "array")
	}},
	{"firstRectForCharacterRange:actualRange:", func(self objc.ID, _ objc.SEL, r nsRange, actual *nsRange) nsRect {
		if a := viewApp(self); a != nil {
			a.enterCallback()
			defer a.leaveCallback()
		}
		if actual != nil {
			*actual = nsRange{Location: nsNotFound}
		}
		w := viewWindow(self)
		if w == nil {
			return nsRect{}
		}
		st, ok := w.textState()
		if !ok {
			return nsRect{}
		}
		if r.Location == nsNotFound {
			r = range16(st.Text, st.SelStart, st.SelEnd)
		}
		resolved, _, _ := composedRangeInWindow(st.Text, r, false)
		box, covered, ok := firstTextRect(w.h, st.Text, resolved)
		if !ok || !w.live() {
			return nsRect{}
		}
		if actual != nil {
			*actual = covered
		}
		// The content view is flipped and fills the window: logical window
		// coordinates are view coordinates. Points throughout, no scaling.
		local := nsRect{Origin: nsPoint{X: float64(box.X), Y: float64(box.Y)}, Size: nsSize{W: float64(box.W), H: float64(box.H)}}
		return msgRectToRect(w.nsWindow, sel("convertRectToScreen:"), msgConvRect(w.view, sel("convertRect:toView:"), local, 0))
	}},
	{"characterIndexForPoint:", func(self objc.ID, _ objc.SEL, p nsPoint) uint64 {
		if a := viewApp(self); a != nil {
			a.enterCallback()
			defer a.leaveCallback()
		}
		w := viewWindow(self)
		if w == nil {
			return nsNotFound
		}
		st, ok := w.textState()
		if !ok {
			return nsNotFound
		}
		wp := msgPointToPt(w.nsWindow, sel("convertPointFromScreen:"), p)
		vp := msgConvPoint(w.view, sel("convertPoint:fromView:"), wp, 0)
		i := w.h.TextIndexAt(float32(vp.X), float32(vp.Y))
		if i < 0 {
			return nsNotFound
		}
		return utf16Index(st.Text, i)
	}},
}

// addTextInputClient makes the registered AmbiPlatformView class an
// NSTextInputClient. The methods are added only now, with the protocol's
// own type encodings: purego derives encodings from Go types (its own
// struct tags, pointees not expanded), and the runtime cannot change the
// encoding of a method the class already has.
func addTextInputClient(cls objc.Class) error {
	proto := objc.GetProtocol("NSTextInputClient")
	if proto == nil {
		return errors.New("darwin: protocol NSTextInputClient not found")
	}
	types := map[string]string{}
	for _, d := range proto.CopyMethodDescriptionList(true, true) {
		types[d.Name()] = d.Types()
	}
	for _, m := range textInputMethods {
		enc, ok := types[m.name]
		if !ok {
			return fmt.Errorf("darwin: NSTextInputClient has no required method %s", m.name)
		}
		if !addMethodGuarded(cls, sel(m.name), m.fn, enc) {
			return fmt.Errorf("darwin: cannot add %s", m.name)
		}
	}
	if !cls.AddProtocol(proto) {
		return errors.New("darwin: cannot adopt NSTextInputClient")
	}
	return nil
}

// firstTextRect converts the normalized AppKit request to byte offsets and
// the covered part of the document back to UTF-16.
func firstTextRect(h platform.Handler, text string, r nsRange) (platform.Rect, nsRange, bool) {
	start, end, _ := byteRange(text, r)
	if provider, ok := h.(platform.TextRectRangeHandler); ok {
		box, first, last, ok := provider.TextRectRange(start, end)
		return box, range16(text, first, last), ok
	}
	x, y, width, height, ok := h.TextRect(start, end)
	return platform.Rect{X: x, Y: y, W: width, H: height}, r, ok
}

// imeWindow returns the window whose Drawn field an input context callback
// on view self may edit.
func imeWindow(self objc.ID) *window {
	w := viewWindow(self)
	if w == nil || !w.live() || !w.ime.drawn || w.ime.muted {
		return nil
	}
	return w
}

// viewTextState returns the Drawn field's document for an input context
// query on view self.
func viewTextState(self objc.ID) (platform.TextState, bool) {
	if w := viewWindow(self); w != nil {
		return w.textState()
	}
	return platform.TextState{}, false
}

func (m imeState) session() platform.TextInputSession {
	return platform.NewTextInputSession(m.fieldKey, m.id)
}

func (w *window) imeSeqCurrent(seq uint64) bool {
	return w.live() && w.ime.drawn && w.ime.sessionSeq == seq
}

func (w *window) textState() (platform.TextState, bool) {
	if !w.live() || !w.ime.drawn {
		return platform.TextState{}, false
	}
	seq := w.ime.sessionSeq
	if live, _ := platform.CheckTextInputSession(w.h, w.ime.session(), w.ime.id); !live || !w.imeSeqCurrent(seq) {
		return platform.TextState{}, false
	}
	st, ok := w.h.TextState()
	if !ok || !w.imeSeqCurrent(seq) {
		return platform.TextState{}, false
	}
	return st, true
}

// composing reports whether st has a composition (with valid offsets).
func composing(st platform.TextState) bool {
	return st.MarkStart >= 0 && st.MarkStart <= st.MarkEnd && st.MarkEnd <= len(st.Text)
}

// stringArg reads an NSString or NSAttributedString argument.
func stringArg(str objc.ID) string {
	if str != 0 && sendBool(str, "isKindOfClass:", class("NSAttributedString")) {
		str = send(str, "string")
	}
	return goString(str)
}

// composedRangeInWindow resolves proposed UTF-16 range r inside a single
// safe-boundary local NSString window. When r.Location exceeds the document
// length, inBounds is false and actual is {total16, 0}; when r.Location equals
// total16, inBounds is true with actual {total16, 0} and substr 0.
func composedRangeInWindow(s string, r nsRange, wantSubstr bool) (actual nsRange, substr objc.ID, inBounds bool) {
	winStart, winEnd, winStart16, total16, atOrBeyondEnd := findClusterWindow(s, r.Location, r.Length)
	if atOrBeyondEnd {
		return nsRange{Location: total16}, 0, r.Location == total16
	}
	winStr := nsStringUTF16(s[winStart:winEnd])
	winLen16 := uint64(send(winStr, "length"))
	localLoc := r.Location - winStart16
	localLen := min(r.Length, winLen16-localLoc)
	localRes := composedRange(winStr, winLen16, nsRange{Location: localLoc, Length: localLen})
	actual = nsRange{Location: winStart16 + localRes.Location, Length: localRes.Length}
	if wantSubstr {
		substr = send(winStr, "substringWithRange:", localRes)
	}
	return actual, substr, true
}

// composedRange clamps r to str (n UTF-16 units long) and widens it to whole
// composed character sequences: input methods ask for ranges that start or
// end inside a surrogate pair or a cluster. An empty range moves to the
// start of the sequence it is in.
func composedRange(str objc.ID, n uint64, r nsRange) nsRange {
	r.Location = min(r.Location, n)
	r.Length = min(r.Length, n-r.Location)
	if r.Length > 0 {
		return msgRangeOf(str, sel("rangeOfComposedCharacterSequencesForRange:"), r)
	}
	if r.Location < n {
		r.Location = msgRangeAt(str, sel("rangeOfComposedCharacterSequenceAtIndex:"), r.Location).Location
	}
	return r
}

// darwinPreeditEvent converts setMarkedText:selectedRange: arguments to a
// structured PreeditEvent with UTF-8 byte selection offsets (D4672).
func darwinPreeditEvent(s string, selected nsRange) platform.PreeditEvent {
	if s == "" {
		return platform.PreeditEvent{}
	}
	if selected.Location >= nsNotFound {
		return platform.PreeditEvent{Text: s}
	}
	start := byteIndex(s, selected.Location, false)
	end := start
	if selected.Length > 0 {
		end16 := selected.Location + min(selected.Length, nsNotFound-selected.Location)
		end = byteIndex(s, end16, true)
	}
	return platform.PreeditEvent{
		Text:         s,
		SelStart:     start,
		SelEnd:       end,
		HasSelection: true,
	}
}

// darwinSessionShouldDiscard reports whether transitioning from the current
// IME session to ti must discard AppKit's active marked text.
func darwinSessionShouldDiscard(curDrawn bool, curSession platform.TextInputSession, curResetSeq uint32, ti *platform.TextInput) bool {
	if !curDrawn {
		return false
	}
	if ti == nil {
		return true
	}
	return platform.TextInputSessionOf(ti) != curSession || ti.CompositionResetSeq != curResetSeq
}

// imeInsertText handles insertText:replacementRange:. It atomically commits
// over an active composition or explicit replacementRange via Handler.IMECommit,
// and delivers plain non-composition typing via Handler.Text (D4672).
func (w *window) imeInsertText(s string, replacement nsRange) {
	st, ok := w.textState()
	if !ok {
		return
	}
	w.ime.reported = true
	if composing(st) {
		if s == "" {
			w.h.Preedit(platform.PreeditEvent{})
			return
		}
		w.h.IMECommit(platform.IMECommitEvent{Text: s})
		return
	}
	if start, end, ok := byteRange(st.Text, replacement); ok {
		w.h.IMECommit(platform.IMECommitEvent{
			HasReplaceRange: true,
			ReplaceStart:    start,
			ReplaceEnd:      end,
			Text:            s,
		})
		return
	}
	if s != "" {
		w.h.Text(s)
	}
}

// imeSetMarkedText handles setMarkedText:selectedRange:replacementRange:.
// Reconversion overlays the replacement range just like a selection.
// Only a later commit may replace the underlying text.
func (w *window) imeSetMarkedText(s string, selected, replacement nsRange) {
	seq := w.ime.sessionSeq
	st, ok := w.textState()
	if !ok {
		return
	}
	w.ime.reported = true
	if s != "" && !composing(st) {
		if start, end, ok := byteRange(st.Text, replacement); ok {
			w.h.SelectText(start, end)
			if !w.imeSeqCurrent(seq) {
				return
			}
		}
	}
	w.h.Preedit(darwinPreeditEvent(s, selected))
}

// imeCommand handles doCommandBySelector:. A key-down reaches the ui at
// most once, even when its binding runs several commands (Option-Up is
// moveBackward: then moveToBeginningOfParagraph:).
func (w *window) imeCommand(command objc.SEL) {
	var raw *platform.KeyEvent
	if w.ime.key != 0 {
		if w.ime.keyUsed {
			return
		}
		e := keyEventFrom(w.ime.key, true)
		raw = &e
	}
	e, ok := commandKey(selGetName(command), raw)
	if !ok {
		return
	}
	w.ime.keyUsed, w.ime.reported = true, true
	w.deliverKeyDown(e)
}

var _ platform.CompositionController = (*window)(nil)

// CommitComposition implements platform.CompositionController.
func (w *window) CommitComposition() {
	assertMain("Window.CommitComposition")
	if !w.live() {
		return
	}
	if w.view != 0 {
		withPool(func() { w.endComposition() })
		return
	}
	w.endComposition()
}

// commitComposition makes the Drawn field's composition committed text as
// shown and reports whether there was one.
func (w *window) commitComposition() bool {
	if w.ime.committing {
		return false
	}
	w.ime.committing = true
	defer func() { w.ime.committing = false }()

	st, ok := w.textState()
	if !ok || !composing(st) {
		return false
	}
	marked := st.Text[st.MarkStart:st.MarkEnd]
	w.ime.reported = true
	if marked == "" {
		w.h.Preedit(platform.PreeditEvent{})
		return true
	}
	w.h.IMECommit(platform.IMECommitEvent{Text: marked})
	return true
}

// endComposition commits the composition when the view stops receiving the
// user's input (focus or key status lost, a click the input method does not
// take), like NSTextView. Input methods drop their composition silently
// then, so without the commit the view would keep marked text that the
// input method no longer has and swallow later keys.
func (w *window) endComposition() {
	seq := w.ime.sessionSeq
	if w.commitComposition() && w.live() && w.ime.sessionSeq == seq {
		w.discardInput()
	}
}

// discardInput makes the input method drop its composition without
// reporting it (callbacks it makes meanwhile are dropped too).
func (w *window) discardInput() {
	if !w.live() || w.view == 0 {
		return
	}
	ic := send(w.view, "inputContext")
	if ic == 0 {
		return
	}
	prev := w.ime.muted
	w.ime.muted = true
	defer func() { w.ime.muted = prev }()
	send(ic, "discardMarkedText")
}

// imeKeyDown passes a key-down for the Drawn field through the input
// context, which also runs the key bindings (insertText:,
// doCommandBySelector:), and reports whether that delivered it. Command
// chords keep the plain key path unless a composition is in progress, and
// so does every key while the ui no longer has a Drawn field focused (it
// moved focus and declares the next field with the next frame).
func (w *window) imeKeyDown(event objc.ID) bool {
	st, ok := w.textState()
	if !ok || !composing(st) && uint64(send(event, "modifierFlags"))&flagCommand != 0 {
		return false
	}
	ic := send(w.view, "inputContext")
	if ic == 0 {
		return false
	}
	key, used, reported := w.ime.key, w.ime.keyUsed, w.ime.reported
	w.ime.key, w.ime.keyUsed, w.ime.reported = event, false, false
	handled := sendBool(ic, "handleEvent:", event)
	delivered := handled || w.ime.reported || !w.live()
	w.ime.key, w.ime.keyUsed, w.ime.reported = key, used, reported
	return delivered
}

// imeFlagsChanged lets the input method see modifier changes (Shift
// switches Chinese input methods between Chinese and ASCII and may commit
// the composition).
func (w *window) imeFlagsChanged(event objc.ID) {
	if !w.live() || !w.ime.drawn {
		return
	}
	if ic := send(w.view, "inputContext"); ic != 0 {
		sendBool(ic, "handleEvent:", event)
	}
}

// imeMouse offers left-button events to the input context while the Drawn
// field is composing and reports whether the input method took them. A
// press it does not take commits the composition before the ui sees it.
// Once it takes a press, it gets the drags and the release too.
func (w *window) imeMouse(event objc.ID, phase platform.PointerPhase) bool {
	switch phase {
	case platform.PointerDown:
		w.ime.mouse = false
		st, ok := w.textState()
		if !ok || !composing(st) {
			return false
		}
		if ic := send(w.view, "inputContext"); ic != 0 && sendBool(ic, "handleEvent:", event) {
			w.ime.mouse = true
			return true
		}
		w.endComposition()
		return false
	case platform.PointerMove, platform.PointerUp:
		if !w.ime.mouse {
			return false
		}
		w.ime.mouse = phase != platform.PointerUp
		if ic := send(w.view, "inputContext"); ic != 0 {
			sendBool(ic, "handleEvent:", event)
		}
		return true
	case platform.PointerLeave, platform.PointerCancel:
	}
	return false
}

// setDrawn records whether ti (nil when nothing is focused) declares a
// focused text field and reports whether that changed. Leaving a field
// drops the input method's composition silently: the ui has already
// committed or dropped what it showed when it moved focus
// (CommitsCompositionOnBlur), so nothing may land in the next field.
func (w *window) setDrawn(ti *platform.TextInput) (toggled, applied bool) {
	w.ime.drawnSeq++
	drawnSeq := w.ime.drawnSeq
	drawn := ti != nil
	curSession := w.ime.session()
	nextSession := platform.TextInputSessionOf(ti)
	if drawn != w.ime.drawn || nextSession != curSession || (drawn && ti.CompositionResetSeq != w.ime.resetSeq) {
		w.ime.sessionSeq++
	}
	if darwinSessionShouldDiscard(w.ime.drawn, curSession, w.ime.resetSeq, ti) {
		w.discardInput()
		if !w.live() || w.ime.drawnSeq != drawnSeq {
			return false, false
		}
	}
	var id string
	var fieldKey uint64
	var resetSeq uint32
	var geom [7]float32
	var selection [2]int
	if drawn {
		id = ti.ID
		fieldKey = ti.FieldKey
		resetSeq = ti.CompositionResetSeq
		geom = [7]float32{ti.X, ti.Y, ti.W, ti.H, ti.CaretX, ti.CaretY, ti.CaretH}
		selection = [2]int{ti.SelStart, ti.SelEnd}
	}
	toggled = drawn != w.ime.drawn
	moved := drawn && !toggled && geom != w.ime.geom
	// A new field's selection comes with its focus. In the same field, a
	// selection the pointer is still making is told once it is released,
	// as NSTextView does.
	same := drawn && !toggled && nextSession == curSession
	selected := same && !ti.Selecting && selection != w.ime.sel
	if !same || selected {
		w.ime.sel = selection
	}
	w.ime.selecting = drawn && ti.Selecting
	secure := drawn && ti.Secure
	w.ime.drawn, w.ime.id, w.ime.fieldKey, w.ime.resetSeq, w.ime.geom = drawn, id, fieldKey, resetSeq, geom
	if !drawn {
		w.ime.mouse = false
	}
	if secure != w.ime.secure {
		w.ime.secure = secure
		w.restrictInputSources(secure)
	}
	if moved && w.view != 0 {
		// Input methods cache character rects (Rime asks once per
		// composition); the field moved, scrolled or its caret did.
		send(send(w.view, "inputContext"), "invalidateCharacterCoordinates")
	}
	if selected && w.accessKit == nil && id != "" {
		w.axTextSelected(id)
	}
	return toggled, true
}
