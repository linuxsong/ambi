//go:build darwin && !ios && arm64

package darwin

import (
	"errors"
	"fmt"

	"github.com/ebitengine/purego/objc"

	"github.com/linuxsong/ambi/internal/platform"
)

type darwinIMEOpFrame struct {
	session   uint64
	targetRev uint64
	muteEcho  bool
}

// imeState is the content view's input method session for a self-drawn
// text field (ADR-022). The ui owns the document, the selection and the
// composition; every NSTextInputClient answer is derived from
// TextInputSessionReader when asked. Main-thread only.
type imeState struct {
	drawn     bool               // a ui text field is focused
	secure    bool               // it is a password field (secureinput_darwin.go)
	selecting bool               // pointer drag is still extending selection (axTextOf)
	id        string             // optional accessibility semantic ID
	session   uint64             // process-wide monotonic non-zero IME session token (D4676)
	targetRev uint64             // single binding/lifecycle epoch guarding reentrancy
	activeOp  []darwinIMEOpFrame // attribution envelope stack for all inputContext calls (D4676 P1-2)
	geom      [7]float32         // its rect and caret, to tell the input method when characters move
	sel       [2]int             // its selection assistive technologies were told of, or got with focus

	key          objc.ID // key-down being passed through the input context, or 0
	mouseSession uint64  // IME session owning the left-button capture in progress (D4679)
	mouseRev     uint64  // targetRev owning the left-button capture in progress (D4679)
	keyUsed      bool    // key already reached the ui as a command
	reported     bool    // the input context reported something to the ui while handling key
	mouse        bool    // the input context took the left-button press in progress
	committing   bool    // guards commitComposition against reentrant double commit
}

func (s *imeState) clearMouse() {
	s.mouse = false
	s.mouseSession = 0
	s.mouseRev = 0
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
		if viewWindow(self).handleDoCommandBySelector(command) {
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
		viewWindow(self).handleUnmarkText()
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
		st, _, _, ok := w.imeTextState()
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
		return w.imeFirstRectForRange(r, actual, func(box platform.Rect) nsRect {
			// The content view is flipped and fills the window: logical window
			// coordinates are view coordinates. Points throughout, no scaling.
			local := nsRect{Origin: nsPoint{X: float64(box.X), Y: float64(box.Y)}, Size: nsSize{W: float64(box.W), H: float64(box.H)}}
			return msgRectToRect(w.nsWindow, sel("convertRectToScreen:"), msgConvRect(w.view, sel("convertRect:toView:"), local, 0))
		})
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
		return w.imeCharIndexAtPoint(func() (float32, float32) {
			wp := msgPointToPt(w.nsWindow, sel("convertPointFromScreen:"), p)
			vp := msgConvPoint(w.view, sel("convertPoint:fromView:"), wp, 0)
			return float32(vp.X), float32(vp.Y)
		})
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

// handleDoCommandBySelector routes doCommandBySelector: through
// resolveIMEEnvelope(). When the window has a Drawn field, a rejected envelope
// still stays consumed (returns true) so AppKit never falls back to msgSuperID
// / NSBeep (D4679).
func (w *window) handleDoCommandBySelector(command objc.SEL) bool {
	if w == nil || !w.live() || !w.ime.drawn {
		return false
	}
	if _, ok := w.resolveIMEEnvelope(); ok {
		w.imeCommand(command)
	}
	return true
}

// handleUnmarkText routes unmarkText through resolveIMEEnvelope() and commits
// the composition against the captured (session, targetRev) envelope (D4679).
func (w *window) handleUnmarkText() {
	if w == nil {
		return
	}
	if env, ok := w.resolveIMEEnvelope(); ok {
		w.commitCompositionFor(env.session, env.targetRev)
	}
}

func (w *window) imeFirstRectForRange(r nsRange, actual *nsRange, toScreen func(platform.Rect) nsRect) nsRect {
	st, session, targetRev, ok := w.imeTextState()
	if !ok {
		return nsRect{}
	}
	if r.Location == nsNotFound {
		r = range16(st.Text, st.SelStart, st.SelEnd)
	}
	resolved, _, _ := composedRangeInWindow(st.Text, r, false)
	box, covered, ok := firstTextRect(w.h, session, st.Text, resolved)
	if !ok || !w.live() || !w.imeOwnsTarget(session, targetRev) {
		return nsRect{}
	}
	screenRect := toScreen(box)
	if !w.live() || !w.imeOwnsTarget(session, targetRev) {
		return nsRect{}
	}
	if actual != nil {
		*actual = covered
	}
	return screenRect
}

func (w *window) imeCharIndexAtPoint(toLocal func() (float32, float32)) uint64 {
	st, session, targetRev, ok := w.imeTextState()
	if !ok {
		return nsNotFound
	}
	x, y := toLocal()
	if !w.live() || !w.imeOwnsTarget(session, targetRev) {
		return nsNotFound
	}
	i := platform.QueryTextIndexAt(w.h, session, x, y)
	if i < 0 || !w.live() || !w.imeOwnsTarget(session, targetRev) {
		return nsNotFound
	}
	return utf16Index(st.Text, i)
}

// firstTextRect converts the normalized AppKit request to byte offsets and
// the covered part of the document back to UTF-16.
func firstTextRect(h platform.Handler, session uint64, text string, r nsRange) (platform.Rect, nsRange, bool) {
	start, end, _ := byteRange(text, r)
	if _, hasRange := h.(platform.TextInputSessionRangeReader); hasRange {
		box, first, last, ok := platform.QueryTextRectRange(h, session, start, end)
		return box, range16(text, first, last), ok
	}
	x, y, width, height, ok := platform.QueryTextRect(h, session, start, end)
	return platform.Rect{X: x, Y: y, W: width, H: height}, r, ok
}

func (w *window) withIMEOp(session, targetRev uint64, muteEcho bool, fn func()) {
	w.ime.activeOp = append(w.ime.activeOp, darwinIMEOpFrame{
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

func (w *window) imeMuted() bool {
	if n := len(w.ime.activeOp); n > 0 {
		return w.ime.activeOp[n-1].muteEcho
	}
	return false
}

func (w *window) imeOwnsTarget(session, targetRev uint64) bool {
	return w.live() && w.ime.drawn && session != 0 &&
		w.ime.session == session && w.ime.targetRev == targetRev
}

func (w *window) resolveIMEEnvelope() (darwinIMEOpFrame, bool) {
	if !w.live() || !w.ime.drawn {
		return darwinIMEOpFrame{}, false
	}
	if n := len(w.ime.activeOp); n > 0 {
		top := w.ime.activeOp[n-1]
		if top.muteEcho || !w.imeOwnsTarget(top.session, top.targetRev) {
			return darwinIMEOpFrame{}, false
		}
		return top, true
	}
	if w.ime.session == 0 {
		return darwinIMEOpFrame{}, false
	}
	return darwinIMEOpFrame{session: w.ime.session, targetRev: w.ime.targetRev}, true
}

// imeWindow returns the window whose Drawn field an input context callback
// on view self may edit.
func imeWindow(self objc.ID) *window {
	w := viewWindow(self)
	if w == nil || !w.live() || !w.ime.drawn || w.ime.session == 0 || w.imeMuted() {
		return nil
	}
	return w
}

// viewTextState returns the Drawn field's document for an input context
// query on view self.
func viewTextState(self objc.ID) (platform.TextState, bool) {
	if w := viewWindow(self); w != nil {
		st, _, _, ok := w.imeTextState()
		return st, ok
	}
	return platform.TextState{}, false
}

// imeTextState returns the active IME session's document and target ownership
// tuple without falling back to sessionless Handler.TextState (D4676).
func (w *window) imeTextState() (platform.TextState, uint64, uint64, bool) {
	env, ok := w.resolveIMEEnvelope()
	if !ok {
		return platform.TextState{}, 0, 0, false
	}
	st, ok := platform.QueryTextState(w.h, env.session)
	if !ok || !w.imeOwnsTarget(env.session, env.targetRev) {
		return platform.TextState{}, 0, 0, false
	}
	return st, env.session, env.targetRev, true
}

// textState returns the Drawn field's document for accessibility queries
// (axtext_darwin.go). IME paths must use imeTextState instead.
func (w *window) textState() (platform.TextState, bool) {
	if !w.live() || !w.ime.drawn {
		return platform.TextState{}, false
	}
	id := w.ime.id
	if fh, ok := w.h.(platform.TextInputFocusHandler); ok && id != "" {
		if !fh.TextInputFocused(id) || !w.live() || !w.ime.drawn || w.ime.id != id {
			return platform.TextState{}, false
		}
	}
	st, ok := w.h.TextState()
	if !ok || !w.live() || !w.ime.drawn || w.ime.id != id {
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
// structured PreeditEvent with UTF-8 byte selection offsets (D4676).
func darwinPreeditEvent(session uint64, s string, selected nsRange) platform.PreeditEvent {
	if s == "" {
		return platform.PreeditEvent{Session: session}
	}
	if selected.Location >= nsNotFound {
		return platform.PreeditEvent{Session: session, Text: s}
	}
	start := byteIndex(s, selected.Location, false)
	end := start
	if selected.Length > 0 {
		end16 := selected.Location + min(selected.Length, nsNotFound-selected.Location)
		end = byteIndex(s, end16, true)
	}
	return platform.PreeditEvent{
		Session:      session,
		Text:         s,
		SelStart:     start,
		SelEnd:       end,
		HasSelection: true,
	}
}

// darwinSessionShouldDiscard reports whether transitioning from the current
// IME session or Secure mode to ti must discard AppKit's active marked text
// (D4679).
func darwinSessionShouldDiscard(curDrawn bool, curSession uint64, curSecure bool, ti *platform.TextInput) bool {
	if !curDrawn {
		return false
	}
	if ti == nil {
		return true
	}
	return ti.Session != curSession || ti.Secure != curSecure
}

// imeInsertText handles insertText:replacementRange:. Every text insertion
// carries the active Session through Handler.IMECommit; an empty insert while
// composing cancels the composition via PreeditEvent{Session} (D4676).
func (w *window) imeInsertText(s string, replacement nsRange) {
	st, session, _, ok := w.imeTextState()
	if !ok {
		return
	}
	w.ime.reported = true
	if composing(st) {
		if s == "" {
			w.h.Preedit(platform.PreeditEvent{Session: session})
			return
		}
		w.h.IMECommit(platform.IMECommitEvent{
			Session:         session,
			FromComposition: true,
			Text:            s,
		})
		return
	}
	if start, end, ok := byteRange(st.Text, replacement); ok {
		w.h.IMECommit(platform.IMECommitEvent{
			Session:         session,
			FromComposition: false,
			HasReplaceRange: true,
			ReplaceStart:    start,
			ReplaceEnd:      end,
			Text:            s,
		})
		return
	}
	if s != "" {
		w.h.IMECommit(platform.IMECommitEvent{
			Session:         session,
			FromComposition: false,
			Text:            s,
		})
	}
}

// imeSetMarkedText handles setMarkedText:selectedRange:replacementRange:.
// Entering reconversion from a non-composing state passes the replacement
// range atomically in PreeditEvent; updates inside an active composition keep
// HasReplaceRange false (D4676).
func (w *window) imeSetMarkedText(s string, selected, replacement nsRange) {
	st, session, _, ok := w.imeTextState()
	if !ok {
		return
	}
	w.ime.reported = true
	ev := darwinPreeditEvent(session, s, selected)
	if s != "" && !composing(st) {
		if start, end, ok := byteRange(st.Text, replacement); ok {
			ev.HasReplaceRange = true
			ev.ReplaceStart = start
			ev.ReplaceEnd = end
		}
	}
	w.h.Preedit(ev)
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
func (w *window) CommitComposition(session uint64) {
	assertMain("Window.CommitComposition")
	ownerRev := w.ime.targetRev
	if !w.imeOwnsTarget(session, ownerRev) {
		return
	}
	if w.view != 0 {
		withPool(func() { w.endCompositionFor(session, ownerRev) })
		return
	}
	w.endCompositionFor(session, ownerRev)
}

// commitComposition makes the Drawn field's composition committed text as
// shown and reports whether there was one.
func (w *window) commitComposition() bool {
	return w.commitCompositionFor(w.ime.session, w.ime.targetRev)
}

func (w *window) commitCompositionFor(ownerSession, ownerRev uint64) bool {
	if w.ime.committing || !w.imeOwnsTarget(ownerSession, ownerRev) {
		return false
	}
	w.ime.committing = true
	defer func() { w.ime.committing = false }()

	st, session, rev, ok := w.imeTextState()
	if !ok || session != ownerSession || rev != ownerRev || !composing(st) {
		return false
	}
	marked := st.Text[st.MarkStart:st.MarkEnd]
	w.ime.reported = true
	if marked == "" {
		w.h.Preedit(platform.PreeditEvent{Session: session})
		return true
	}
	w.h.IMECommit(platform.IMECommitEvent{
		Session:         session,
		FromComposition: true,
		Text:            marked,
	})
	return true
}

// endComposition commits the composition when the view stops receiving the
// user's input (focus or key status lost, a click the input method does not
// take), like NSTextView. Input methods drop their composition silently
// then, so without the commit the view would keep marked text that the
// input method no longer has and swallow later keys.
func (w *window) endComposition() {
	w.endCompositionFor(w.ime.session, w.ime.targetRev)
}

func (w *window) endCompositionFor(ownerSession, ownerRev uint64) {
	if !w.imeOwnsTarget(ownerSession, ownerRev) {
		return
	}
	if w.commitCompositionFor(ownerSession, ownerRev) && w.imeOwnsTarget(ownerSession, ownerRev) {
		w.discardInputFor(ownerSession, ownerRev)
	}
}

// discardInputFor makes the input method drop its composition inside a muted
// attribution envelope so synchronous reentrant callbacks are dropped (D4676 P1-2).
func (w *window) discardInputFor(ownerSession, ownerRev uint64) {
	if !w.live() || w.view == 0 {
		return
	}
	ic := send(w.view, "inputContext")
	if ic == 0 {
		return
	}
	w.withIMEOp(ownerSession, ownerRev, true, func() {
		send(ic, "discardMarkedText")
	})
}

// imeKeyDown passes a key-down for the Drawn field through the input
// context, which also runs the key bindings (insertText:,
// doCommandBySelector:), and reports whether that delivered it. Command
// chords keep the plain key path unless a composition is in progress, and
// so does every key while the ui no longer has a Drawn field focused (it
// moved focus and declares the next field with the next frame).
func (w *window) imeKeyDown(event objc.ID) bool {
	st, ownerSession, ownerRev, ok := w.imeTextState()
	if !ok || !composing(st) && uint64(send(event, "modifierFlags"))&flagCommand != 0 {
		return false
	}
	ic := send(w.view, "inputContext")
	if ic == 0 {
		return false
	}
	key, used, reported := w.ime.key, w.ime.keyUsed, w.ime.reported
	w.ime.key, w.ime.keyUsed, w.ime.reported = event, false, false
	var handled bool
	w.withIMEOp(ownerSession, ownerRev, false, func() {
		handled = sendBool(ic, "handleEvent:", event)
	})
	delivered := handled || w.ime.reported || !w.live()
	w.ime.key, w.ime.keyUsed, w.ime.reported = key, used, reported
	return delivered
}

// imeFlagsChanged lets the input method see modifier changes (Shift
// switches Chinese input methods between Chinese and ASCII and may commit
// the composition).
func (w *window) imeFlagsChanged(event objc.ID) {
	ownerSession, ownerRev := w.ime.session, w.ime.targetRev
	if !w.imeOwnsTarget(ownerSession, ownerRev) {
		return
	}
	if ic := send(w.view, "inputContext"); ic != 0 {
		w.withIMEOp(ownerSession, ownerRev, false, func() {
			sendBool(ic, "handleEvent:", event)
		})
	}
}

// imeMouse offers left-button events to the input context while the Drawn
// field is composing and reports whether the input method took them. A
// press it does not take commits the composition before the ui sees it.
// Once it takes a press, it gets the drags and the release too.
func (w *window) imeMouse(event objc.ID, phase platform.PointerPhase) bool {
	switch phase {
	case platform.PointerDown:
		w.ime.clearMouse()
		st, ownerSession, ownerRev, ok := w.imeTextState()
		if !ok || !composing(st) {
			return false
		}
		var handled bool
		if ic := send(w.view, "inputContext"); ic != 0 {
			w.withIMEOp(ownerSession, ownerRev, false, func() {
				handled = sendBool(ic, "handleEvent:", event)
			})
		}
		if handled {
			if w.imeOwnsTarget(ownerSession, ownerRev) {
				w.ime.mouse = true
				w.ime.mouseSession = ownerSession
				w.ime.mouseRev = ownerRev
			}
			return true
		}
		w.endCompositionFor(ownerSession, ownerRev)
		return false
	case platform.PointerMove, platform.PointerUp:
		if !w.ime.mouse {
			return false
		}
		ownerSession, ownerRev := w.ime.mouseSession, w.ime.mouseRev
		if !w.imeOwnsTarget(ownerSession, ownerRev) {
			w.ime.clearMouse()
			return false
		}
		if phase == platform.PointerUp {
			w.ime.clearMouse()
		}
		if w.view != 0 {
			if ic := send(w.view, "inputContext"); ic != 0 {
				w.withIMEOp(ownerSession, ownerRev, false, func() {
					sendBool(ic, "handleEvent:", event)
				})
			}
		}
		if !w.imeOwnsTarget(ownerSession, ownerRev) {
			w.ime.clearMouse()
		}
		return true
	case platform.PointerLeave, platform.PointerCancel:
	}
	return false
}

// setDrawn records whether ti (nil when nothing is focused) declares a
// focused text field and reports whether that changed. Leaving a field,
// switching IME sessions, or toggling Secure drops the input method's
// composition silently (D4676, D4679).
func (w *window) setDrawn(ti *platform.TextInput) (toggled, applied bool) {
	drawn := ti != nil
	var id string
	var nextSession uint64
	var geom [7]float32
	var selection [2]int
	var selecting, secure bool
	if drawn {
		cp := *ti
		id = cp.ID
		nextSession = cp.Session
		geom = [7]float32{cp.X, cp.Y, cp.W, cp.H, cp.CaretX, cp.CaretY, cp.CaretH}
		selection = [2]int{cp.SelStart, cp.SelEnd}
		selecting = cp.Selecting
		secure = cp.Secure
	}
	curSession, oldRev, curSecure := w.ime.session, w.ime.targetRev, w.ime.secure
	if drawn != w.ime.drawn || nextSession != curSession || secure != curSecure || w.imeMuted() {
		w.ime.targetRev++
	}
	if darwinSessionShouldDiscard(w.ime.drawn, curSession, curSecure, ti) {
		discardRev := w.ime.targetRev
		w.ime.session = 0
		w.discardInputFor(curSession, oldRev)
		if !w.live() || w.ime.targetRev != discardRev {
			return false, false
		}
	}
	toggled = drawn != w.ime.drawn
	moved := drawn && !toggled && geom != w.ime.geom
	// A new field's selection comes with its focus. In the same field, a
	// selection the pointer is still making is told once it is released,
	// as NSTextView does.
	same := drawn && !toggled && secure == w.ime.secure &&
		((nextSession != 0 && nextSession == curSession) || (nextSession == 0 && curSession == 0 && id == w.ime.id))
	selected := same && !selecting && selection != w.ime.sel
	if !same || selected {
		w.ime.sel = selection
	}
	w.ime.selecting = selecting
	w.ime.drawn, w.ime.id, w.ime.session, w.ime.geom = drawn, id, nextSession, geom
	if !drawn || nextSession != curSession || secure != w.ime.secure {
		w.ime.clearMouse()
	}
	ownerSession, ownerRev := w.ime.session, w.ime.targetRev
	if secure != w.ime.secure {
		w.ime.secure = secure
		w.withIMEOp(ownerSession, ownerRev, true, func() {
			w.restrictInputSources(secure)
		})
	}
	if !w.live() || w.ime.targetRev != ownerRev {
		return false, false
	}
	if moved && w.view != 0 {
		// Input methods cache character rects (Rime asks once per
		// composition); wrap invalidateCharacterCoordinates in an activeOp
		// envelope so reentrant AppKit queries stay attributed (D4676 P1-2).
		if ic := send(w.view, "inputContext"); ic != 0 {
			w.withIMEOp(ownerSession, ownerRev, ownerSession == 0, func() {
				send(ic, "invalidateCharacterCoordinates")
			})
		}
	}
	if !w.live() || w.ime.targetRev != ownerRev {
		return false, false
	}
	if selected && w.accessKit == nil && id != "" {
		w.axTextSelected(id)
	}
	return toggled, true
}
