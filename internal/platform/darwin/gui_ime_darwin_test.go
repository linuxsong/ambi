//go:build darwin && !ios && arm64

package darwin

import (
	"math"
	"strconv"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"

	"github.com/linuxsong/ambi/internal/platform"
)

// fakeDoc stands in for a ui.Editor: one line of committed text with a
// selection and, while composing, preedit over that selection. Every code
// point is 10 points wide; the line starts at (x, y) and is 20 points high.
type fakeDoc struct {
	text         string
	caret        int
	selected     int // selected bytes before the caret
	preedit      string
	preeditCaret int
	x, y         float32
}

func (d *fakeDoc) state() platform.TextState {
	start := d.caret - d.selected
	if d.preedit == "" {
		return platform.TextState{Text: d.text, SelStart: start, SelEnd: d.caret, MarkStart: -1, MarkEnd: -1}
	}
	at := start + d.preeditCaret
	return platform.TextState{Text: d.text[:start] + d.preedit + d.text[d.caret:],
		SelStart: at, SelEnd: at, MarkStart: start, MarkEnd: start + len(d.preedit)}
}

func (d *fakeDoc) rect(start, end int) (x, y, w, h float32, ok bool) {
	doc := d.state().Text
	if start < 0 || start > end || end > len(doc) {
		return 0, 0, 0, 0, false
	}
	x = d.x + 10*float32(utf8.RuneCountInString(doc[:start]))
	return x, d.y, 10 * float32(utf8.RuneCountInString(doc[start:end])), 20, true
}

func (d *fakeDoc) indexAt(x, y float32) int {
	if y < d.y || y > d.y+20 || x < d.x {
		return -1
	}
	doc := d.state().Text
	n := int(math.Round(float64(x-d.x) / 10))
	for i := range doc {
		if n == 0 {
			return i
		}
		n--
	}
	return len(doc)
}

func (d *fakeDoc) insert(s string) {
	d.replace(d.caret-d.selected, d.caret, s)
}

func (d *fakeDoc) replace(start, end int, s string) {
	d.text = d.text[:start] + s + d.text[end:]
	d.caret, d.selected = start+len(s), 0
}

func TestReconversionPreservesCommittedText(t *testing.T) {
	for _, finish := range []string{"cancel", "insert", "unmark"} {
		t.Run(finish, func(t *testing.T) {
			const original = "a😀b"
			doc := &fakeDoc{text: original, caret: len(original)}
			rec := &recorder{doc: doc}
			w := &window{ready: true, h: rec, ime: imeState{drawn: true, session: 1}}
			// A replacement starting inside the surrogate pair selects the
			// whole rune atomically in PreeditEvent. Updates inside the active
			// composition must keep HasReplaceRange false.
			w.imeSetMarkedText("ka", nsRange{Location: 2}, nsRange{Location: 2, Length: 1})
			w.imeSetMarkedText("か", nsRange{Location: 1}, nsRange{Length: 1})
			wantLog(t, rec, "reconversion", "preedit:1-5:ka@2", "preedit:か@3")
			if st := doc.state(); doc.text != original || st.Text != "aかb" || st.MarkStart != 1 || st.MarkEnd != 4 {
				t.Fatalf("committed = %q, composing = %+v", doc.text, st)
			}
			want := original
			switch finish {
			case "cancel":
				w.imeSetMarkedText("", nsRange{}, nsRange{Length: 1})
				w.imeSetMarkedText("", nsRange{}, nsRange{Length: 1})
				wantLog(t, rec, finish, "preedit:@0", "preedit:@0")
			case "insert":
				w.imeInsertText("家", noRange)
				want = "a家b"
			case "unmark":
				w.commitComposition()
				want = "aかb"
			}
			if doc.text != want || composing(doc.state()) {
				t.Fatalf("after %s = %+v, want %q without marked text", finish, doc.state(), want)
			}
		})
	}
}

// takeLog returns and clears what the platform reported.
func (r *recorder) takeLog() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	l := r.log
	r.log = nil
	return l
}

func wantLog(t *testing.T, rec *recorder, step string, want ...string) {
	t.Helper()
	if got := rec.takeLog(); strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("%s: reported %q, want %q", step, got, want)
	}
}

// Typed objc_msgSend bindings for NSTextInputClient's struct results, and
// runtime introspection for the method encodings.
var (
	tiOnce          sync.Once
	tiRange         func(objc.ID, objc.SEL) nsRange
	tiFirstRect     func(objc.ID, objc.SEL, nsRange, *nsRange) nsRect
	tiSubstring     func(objc.ID, objc.SEL, nsRange, *nsRange) objc.ID
	tiIndexAt       func(objc.ID, objc.SEL, nsPoint) uint64
	tiFrameForRange func(objc.ID, objc.SEL, nsRange) nsRect
	tiRangeAtPoint  func(objc.ID, objc.SEL, nsPoint) nsRange
	tiGetMethod     func(cls objc.Class, sel objc.SEL) uintptr
	tiTypeEncoding  func(method uintptr) string
	noRange         = nsRange{Location: nsNotFound}
	selFirstRect    = "firstRectForCharacterRange:actualRange:"
	selSubstring    = "attributedSubstringForProposedRange:actualRange:"
	selIndexAtPoint = "characterIndexForPoint:"
)

func loadTextInputTest() {
	tiOnce.Do(func() {
		lib, err := purego.Dlopen(pathObjC, purego.RTLD_NOW|purego.RTLD_GLOBAL)
		if err != nil {
			panic(err)
		}
		msgSend, err := purego.Dlsym(lib, "objc_msgSend")
		if err != nil {
			panic(err)
		}
		for _, fn := range []any{&tiRange, &tiFirstRect, &tiSubstring, &tiIndexAt, &tiFrameForRange, &tiRangeAtPoint} {
			purego.RegisterFunc(fn, msgSend)
		}
		purego.RegisterLibFunc(&tiGetMethod, lib, "class_getInstanceMethod")
		purego.RegisterLibFunc(&tiTypeEncoding, lib, "method_getTypeEncoding")
	})
}

func drawnInputSession(id string) uint64 {
	var h uint64 = 14695981039346656037
	for i := 0; i < len(id); i++ {
		h ^= uint64(id[i])
		h *= 1099511628211
	}
	if h == 0 {
		return 1
	}
	return h
}

func drawnInput(id string) *platform.TextInput {
	return &platform.TextInput{Session: drawnInputSession(id), ID: id, X: 20, Y: 40, W: 300, H: 20}
}

// openDrawn opens a hidden window whose focused field is a Drawn one holding
// text, with the caret at its end.
func openDrawn(t *testing.T, title, text string) (*window, *recorder) {
	t.Helper()
	return openDrawnWindow(t, title, text, true)
}

func openDrawnWindow(t *testing.T, title, text string, hidden bool) (*window, *recorder) {
	t.Helper()
	loadTextInputTest()
	rec := &recorder{doc: &fakeDoc{text: text, caret: len(text), x: 20, y: 40}}
	w := openWindow(t, platform.WindowOptions{Title: title, Width: 360, Height: 200, Hidden: hidden}, rec)
	onMain(t, func() { w.SetTextInput(drawnInput("query")) })
	rec.takeLog()
	return w, rec
}

func attributed(s string) objc.ID {
	return send(send(send(class("NSAttributedString"), "alloc"), "initWithString:", nsString(s)), "autorelease")
}

func setMarked(w *window, str objc.ID, selected, replacement nsRange) {
	send(w.view, "setMarkedText:selectedRange:replacementRange:", str, selected, replacement)
}

func insertText(w *window, str objc.ID, replacement nsRange) {
	send(w.view, "insertText:replacementRange:", str, replacement)
}

// A focused text field keeps the content view as first responder with an
// active input context and projects its AXTextField node normally; clearing
// SetTextInput drops the input context.
func TestGUITextInputClientContextAndAX(t *testing.T) {
	requireVisibleGUI(t)
	rec := &recorder{doc: &fakeDoc{text: "abc", caret: 3, x: 20, y: 40}}
	w := openWindow(t, platform.WindowOptions{Title: "ambi drawn field", Width: 360, Height: 200}, rec)
	onMain(t, func() {}) // initial focus report
	rec.takeLog()
	tree := func(focused string) *platform.AXNode {
		node := func(id, value string, y float32) *platform.AXNode {
			return &platform.AXNode{ID: id, Role: "textfield", Label: id, Value: value, X: 20, Y: y, W: 300, H: 20,
				Checked: -1, Focused: id == focused, Actions: []string{"focus", "set_value"}}
		}
		return &platform.AXNode{ID: "root", Role: "window", Children: []*platform.AXNode{node("name", "", 80), node("query", "abc", 40)}}
	}
	type snapshot struct {
		viewFocused, key, current bool
		context                   objc.ID
		axQueryRole, axQueryValue string
	}
	read := func() (s snapshot) {
		s.viewFocused = send(w.nsWindow, "firstResponder") == w.view
		s.context = send(w.view, "inputContext")
		s.key = sendBool(w.nsWindow, "isKeyWindow")
		s.current = s.context != 0 && send(class("NSTextInputContext"), "currentInputContext") == s.context
		kids := axArray(send(w.view, "accessibilityChildren"))
		s.axQueryRole = goString(send(kids[1], "accessibilityRole"))
		s.axQueryValue = goString(send(kids[1], "accessibilityValue"))
		return s
	}
	var drawn, refocused, none snapshot
	onMain(t, func() {
		w.SetAccessibility(tree("query"))
		w.SetTextInput(drawnInput("query"))
		drawn = read()
		send(w.nsWindow, "makeFirstResponder:", objc.ID(0))
		w.SetTextInput(drawnInput("query"))
		refocused = read()
		w.SetAccessibility(tree(""))
		w.SetTextInput(nil)
		none = read()
	})
	if !drawn.viewFocused || drawn.context == 0 {
		t.Errorf("focused field: content view focused=%v, input context %#x", drawn.viewFocused, drawn.context)
	}
	if drawn.key && !drawn.current {
		t.Errorf("focused field in the key window: the content view's input context is not the current one")
	}
	if drawn.axQueryRole != "AXTextField" || drawn.axQueryValue != "abc" {
		t.Errorf("focused field AX node: role=%q value=%q", drawn.axQueryRole, drawn.axQueryValue)
	}
	if !refocused.viewFocused {
		t.Errorf("SetTextInput did not give the field's view first responder back")
	}
	if !none.viewFocused || none.context != 0 {
		t.Errorf("nothing focused: view focused=%v context=%#x", none.viewFocused, none.context)
	}
	wantLog(t, rec, "focus changes without a composition")
}

// The protocol methods carry the protocol's own type encodings, not the
// ones purego derives from Go types.
func TestGUITextInputClientEncodings(t *testing.T) {
	requireGUI(t)
	loadTextInputTest()
	proto := objc.GetProtocol("NSTextInputClient")
	var conforms bool
	var got, want []string
	onMain(t, func() {
		if err := registerClasses(); err != nil {
			panic(err)
		}
		conforms = sendBool(objc.ID(clsView), "conformsToProtocol:", uintptr(unsafe.Pointer(proto)))
		for _, d := range proto.CopyMethodDescriptionList(true, true) {
			want = append(want, d.Name()+" "+d.Types())
			got = append(got, d.Name()+" "+tiTypeEncoding(tiGetMethod(clsView, sel(d.Name()))))
		}
	})
	if !conforms {
		t.Error("AmbiPlatformView does not conform to NSTextInputClient")
	}
	if len(want) != len(textInputMethods) {
		t.Errorf("protocol has %d required methods, the view adds %d", len(want), len(textInputMethods))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("encoding %q, protocol %q", got[i], want[i])
		}
	}
}

// Composition, commit, rewrites and queries through the protocol methods,
// with an emoji (a surrogate pair) in the text and NSAttributedString
// arguments.
func TestGUITextInputClientEditing(t *testing.T) {
	requireGUI(t)
	w, rec := openDrawn(t, "ambi text input client", "a😀b")
	type ranges struct {
		sel, marked nsRange
		has         bool
	}
	query := func() ranges {
		return ranges{tiRange(w.view, sel("selectedRange")), tiRange(w.view, sel("markedRange")), sendBool(w.view, "hasMarkedText")}
	}
	check := func(step string, got, want ranges) {
		t.Helper()
		if got != want {
			t.Errorf("%s: selected %+v marked %+v has %v, want %+v", step, got.sel, got.marked, got.has, want)
		}
	}
	var q ranges
	onMain(t, func() { q = query() })
	check("initially", q, ranges{nsRange{Location: 4}, noRange, false})

	onMain(t, func() { setMarked(w, nsString("ni"), nsRange{Location: 2}, noRange); q = query() })
	wantLog(t, rec, "setMarkedText NSString", "preedit:ni@2")
	check("composing ni", q, ranges{nsRange{Location: 6}, nsRange{Location: 4, Length: 2}, true})

	onMain(t, func() { setMarked(w, attributed("你好"), nsRange{Location: 1}, noRange); q = query() })
	wantLog(t, rec, "setMarkedText NSAttributedString", "preedit:你好@3")
	check("composing 你好", q, ranges{nsRange{Location: 5}, nsRange{Location: 4, Length: 2}, true})

	// The document is now a😀b你好 (UTF-16: a, two surrogates, b, 你, 好).
	type sub struct {
		r          nsRange
		withActual bool
		text       string
		actual     nsRange
		isNil      bool
	}
	subs := []sub{
		{r: nsRange{Location: 2, Length: 1}, withActual: true, text: "😀", actual: nsRange{Location: 1, Length: 2}},
		{r: nsRange{Location: 1, Length: 1}, withActual: true, text: "😀", actual: nsRange{Location: 1, Length: 2}},
		{r: nsRange{Location: 0, Length: 1}, withActual: true, text: "a", actual: nsRange{Length: 1}},
		{r: nsRange{Location: 5, Length: 10}, withActual: true, text: "好", actual: nsRange{Location: 5, Length: 1}},
		{r: nsRange{Location: 4, Length: 2}, text: "你好"},
		{r: nsRange{Location: 9, Length: 1}, withActual: true, isNil: true, actual: noRange},
		{r: noRange, withActual: true, isNil: true, actual: noRange},
	}
	for _, c := range subs {
		var text string
		var isNil, attributedResult bool
		actual := nsRange{Location: 77, Length: 77}
		onMain(t, func() {
			var p *nsRange
			if c.withActual {
				p = &actual
			}
			s := tiSubstring(w.view, sel(selSubstring), c.r, p)
			isNil = s == 0
			if !isNil {
				attributedResult = sendBool(s, "isKindOfClass:", class("NSAttributedString"))
				text = goString(send(s, "string"))
			}
		})
		if isNil != c.isNil || text != c.text || (!isNil && !attributedResult) || (c.withActual && actual != c.actual) {
			t.Errorf("attributedSubstring %+v = %q (nil %v, attributed %v) actual %+v; want %q actual %+v",
				c.r, text, isNil, attributedResult, actual, c.text, c.actual)
		}
	}

	onMain(t, func() { insertText(w, nsString("你好"), noRange); q = query() })
	wantLog(t, rec, "insertText over the composition", "imecommit:你好")
	check("committed", q, ranges{nsRange{Location: 6}, noRange, false})

	onMain(t, func() { setMarked(w, nsString("x"), nsRange{Location: 1}, noRange) })
	onMain(t, func() { send(w.view, "unmarkText"); q = query() })
	wantLog(t, rec, "unmarkText", "preedit:x@1", "imecommit:x")
	check("unmarked", q, ranges{nsRange{Location: 7}, noRange, false})

	onMain(t, func() { setMarked(w, nsString(""), nsRange{}, noRange) })
	wantLog(t, rec, "empty setMarkedText", "preedit:@0")

	// A selection inside a surrogate pair is never split.
	onMain(t, func() {
		setMarked(w, nsString("😀x"), nsRange{Location: 1}, noRange)
		setMarked(w, nsString("😀x"), nsRange{Location: 2}, noRange)
		setMarked(w, nsString(""), nsRange{}, noRange)
	})
	wantLog(t, rec, "composition caret", "preedit:😀x@0", "preedit:😀x@4", "preedit:@0")

	// Without a composition, replacement ranges rewrite committed text
	// (the Korean input method retypes the syllable before the caret),
	// widened to whole code points.
	onMain(t, func() { insertText(w, nsString("하"), nsRange{Location: 3, Length: 1}) })
	wantLog(t, rec, "insertText with replacementRange", "imecommit:5-6:하")
	onMain(t, func() { insertText(w, nsString("Z"), nsRange{Location: 2, Length: 1}) })
	wantLog(t, rec, "replacementRange inside a surrogate pair", "imecommit:1-5:Z")
	onMain(t, func() { setMarked(w, nsString("ka"), nsRange{Location: 2}, nsRange{Length: 1}) })
	wantLog(t, rec, "setMarkedText over committed text", "preedit:0-1:ka@2")
	// With a composition, insertText replaces it whatever the range says.
	onMain(t, func() { insertText(w, nsString("か"), nsRange{Location: 9, Length: 9}) })
	wantLog(t, rec, "insertText with a composition", "imecommit:か")
	onMain(t, func() { insertText(w, attributed("!"), noRange) })
	wantLog(t, rec, "insertText NSAttributedString", "imecommit:!")
	rec.get(func() {
		if rec.doc.text != "か!Z하你好x" || len(rec.keys) != 0 {
			t.Errorf("document %q, keys %+v", rec.doc.text, rec.keys)
		}
	})
	var attrs uint64
	onMain(t, func() { attrs = uint64(send(send(w.view, "validAttributesForMarkedText"), "count")) })
	if attrs != 0 {
		t.Errorf("validAttributesForMarkedText has %d entries", attrs)
	}
}

// firstRect maps TextRect (top-left window coordinates) to the screen, and
// characterIndexForPoint maps back through TextIndexAt.
func TestGUITextInputClientGeometry(t *testing.T) {
	requireGUI(t)
	w, rec := openDrawn(t, "ambi text input geometry", "a😀b")
	type result struct {
		rect, want nsRect
		actual     nsRange
	}
	var pair, inside, caret, marked result
	var hit, far uint64
	onMain(t, func() {
		contentH := msgRect(w.view, sel("bounds")).Size.H
		// Derived independently of the view's conversion: flip within the
		// content height, then the window's own screen conversion.
		expect := func(x, y, width, height float64) nsRect {
			local := nsRect{Origin: nsPoint{X: x, Y: y}, Size: nsSize{W: width, H: height}}
			return msgRectToRect(w.nsWindow, sel("convertRectToScreen:"), flipRect(local, contentH))
		}
		first := func(r nsRange, withActual bool) result {
			res := result{actual: nsRange{Location: 77, Length: 77}}
			var p *nsRange
			if withActual {
				p = &res.actual
			}
			res.rect = tiFirstRect(w.view, sel(selFirstRect), r, p)
			return res
		}
		pair = first(nsRange{Location: 1, Length: 1}, true) // half of 😀
		pair.want = expect(30, 40, 10, 20)
		inside = first(nsRange{Location: 2}, true) // caret between the surrogates
		inside.want = expect(30, 40, 0, 20)
		caret = first(nsRange{Location: 3}, false)
		caret.want = expect(40, 40, 0, 20)
		p := nsPoint{X: caret.rect.Origin.X + 1, Y: caret.rect.Origin.Y + caret.rect.Size.H/2}
		hit = tiIndexAt(w.view, sel(selIndexAtPoint), p)
		far = tiIndexAt(w.view, sel(selIndexAtPoint), nsPoint{X: p.X, Y: p.Y + 200})
		setMarked(w, nsString("ni"), nsRange{Location: 2}, noRange)
		marked = first(tiRange(w.view, sel("markedRange")), true)
		marked.want = expect(50, 40, 20, 20)
	})
	for _, c := range []struct {
		name   string
		res    result
		actual nsRange
	}{
		{"surrogate half", pair, nsRange{Location: 1, Length: 2}},
		{"caret inside a pair", inside, nsRange{Location: 1}},
		{"caret, NULL actualRange", caret, nsRange{Location: 77, Length: 77}},
		{"composition", marked, nsRange{Location: 4, Length: 2}},
	} {
		if c.res.rect != c.res.want || c.res.actual != c.actual {
			t.Errorf("firstRect %s = %+v actual %+v, want %+v actual %+v", c.name, c.res.rect, c.res.actual, c.res.want, c.actual)
		}
	}
	if hit != 3 || far != nsNotFound {
		t.Errorf("characterIndexForPoint: at the caret rect %d (want 3), far away %d (want NSNotFound)", hit, far)
	}
	rec.takeLog()

	// Without a Drawn field the view answers "no text".
	var none result
	var noneHit uint64
	var noneSel nsRange
	var noneHas bool
	onMain(t, func() {
		w.SetTextInput(nil)
		none.actual = nsRange{Location: 77}
		none.rect = tiFirstRect(w.view, sel(selFirstRect), nsRange{Length: 1}, &none.actual)
		noneHit = tiIndexAt(w.view, sel(selIndexAtPoint), nsPoint{})
		noneSel = tiRange(w.view, sel("selectedRange"))
		noneHas = sendBool(w.view, "hasMarkedText")
	})
	if none.rect != (nsRect{}) || none.actual != noRange || noneHit != nsNotFound || noneSel != noRange || noneHas {
		t.Errorf("no Drawn field: rect %+v actual %+v index %d selected %+v marked %v", none.rect, none.actual, noneHit, noneSel, noneHas)
	}
}

// Text-system commands become ui key events: the key as typed, except for
// Control chords and commands without a key, which map to the macOS chord
// with the same meaning.
func TestGUITextInputClientCommands(t *testing.T) {
	requireGUI(t)
	w, rec := openDrawn(t, "ambi text input commands", "")
	command := func(name string) { send(w.view, "doCommandBySelector:", sel(name)) }
	// withKey runs fn as if the input context were handling key-down ev.
	withKey := func(ev objc.ID, fn func()) {
		w.ime.key, w.ime.keyUsed = ev, false
		fn()
		w.ime.key = 0
	}
	onMain(t, func() {
		command("moveWordLeft:")
		command("complete:")
		command("deleteBackward:")
		command("insertNewline:")
		command("moveToBeginningOfLineAndModifySelection:")
		command("noop:")
		withKey(keyEvent(t, w, evKeyDown, 36, "\r", flagShift, false), func() { command("insertNewline:") })
		withKey(keyEvent(t, w, evKeyDown, 0, "a", flagControl, false), func() { command("moveToBeginningOfParagraph:") })
		withKey(keyEvent(t, w, evKeyDown, 126, "\uF700", flagOption, false), func() {
			command("moveBackward:")
			command("moveToBeginningOfParagraph:")
		})
		withKey(keyEvent(t, w, evKeyDown, 53, "\x1b", flagOption, false), func() { command("complete:") })
		withKey(keyEvent(t, w, evKeyDown, 4, "h", flagControl, true), func() { command("deleteBackward:") })
		withKey(keyEvent(t, w, evKeyDown, 7, "x", flagControl, false), func() { command("noop:") })
		withKey(keyEvent(t, w, evKeyDown, 40, "˚", flagOption, false), func() { command("noop:") })
	})
	const alt, cmd, ctrl, shift = platform.ModAlt, platform.ModCmd, platform.ModCtrl, platform.ModShift
	want := []platform.KeyEvent{
		{Down: true, Key: "left", Mods: alt},
		{Down: true, Key: "space", Mods: ctrl},
		{Down: true, Key: "backspace"},
		{Down: true, Key: "enter"},
		{Down: true, Key: "left", Mods: cmd | shift},
		{Down: true, Key: "enter", Mods: shift},
		{Down: true, Key: "a", Text: "a", Mods: ctrl, Command: platform.EditCommandParagraphStart},
		{Down: true, Key: "up", Mods: alt},
		{Down: true, Key: "space", Mods: ctrl},
		{Down: true, Key: "backspace", Repeat: true},
		{Down: true, Key: "x", Text: "x", Mods: ctrl},
		{Down: true, Key: "k", Text: "˚", Mods: alt, TextInputCandidate: false},
	}
	rec.get(func() {
		if len(rec.keys) != len(want) {
			t.Fatalf("got keys %+v, want %+v", rec.keys, want)
		}
		for i := range want {
			if rec.keys[i] != want[i] {
				t.Errorf("key %d = %+v, want %+v", i, rec.keys[i], want[i])
			}
		}
		if len(rec.texts) != 0 {
			t.Errorf("commands produced text %q", rec.texts)
		}
	})
}

// Key-downs in a Drawn field go through the input context, which runs the
// key bindings; each reaches the ui once. Command chords keep the plain key
// path. Only keys that every input method passes through without a
// composition are posted: the test runs under the user's input source.
func TestGUIDrawnKeyDown(t *testing.T) {
	requireGUI(t)
	w, rec := openDrawn(t, "ambi drawn keys", "")
	onMain(t, func() {
		postToWindow(w, keyEvent(t, w, evKeyDown, 11, "b", flagCommand, false))
		postToWindow(w, keyEvent(t, w, evKeyDown, 123, "\uF702", 0, false))
		postToWindow(w, keyEvent(t, w, evKeyDown, 36, "\r", flagShift, false))
		postToWindow(w, keyEvent(t, w, evKeyDown, 126, "\uF700", flagOption, false))
		postToWindow(w, keyEvent(t, w, evKeyUp, 126, "\uF700", flagOption, false))
	})
	want := []platform.KeyEvent{
		{Down: true, Key: "b", Text: "b", Mods: platform.ModCmd},
		{Down: true, Key: "left"},
		{Down: true, Key: "enter", Mods: platform.ModShift},
		{Down: true, Key: "up", Mods: platform.ModAlt},
		{Down: false, Key: "up", Mods: platform.ModAlt},
	}
	rec.get(func() {
		if len(rec.keys) != len(want) {
			t.Fatalf("got keys %+v, want %+v", rec.keys, want)
		}
		for i := range want {
			if rec.keys[i] != want[i] {
				t.Errorf("key %d = %+v, want %+v", i, rec.keys[i], want[i])
			}
		}
		if len(rec.texts) != 0 || len(rec.log) != 0 {
			t.Errorf("keys produced texts %q / reports %q", rec.texts, rec.log)
		}
		rec.keys = nil
		// The ui moved focus off the field and declares the next one with
		// its next frame: keys meanwhile take the plain path (and never
		// reach the input method).
		rec.doc = nil
	})
	onMain(t, func() { postToWindow(w, keyEvent(t, w, evKeyDown, 0, "a", 0, false)) })
	rec.get(func() {
		want := platform.KeyEvent{Down: true, Key: "a", Text: "a", TextInputCandidate: true}
		if len(rec.keys) != 1 || rec.keys[0] != want || strings.Join(rec.texts, "|") != "a" {
			t.Errorf("key after the ui left the field: keys %+v texts %q", rec.keys, rec.texts)
		}
	})
}

// A confirming or cancelling key may end the preedit during handleEvent:.
// Exercise the real keyDown: path with deterministic input-method replies,
// independently of the current user's keyboard layout and input source.
func TestGUIDrawnCompositionKeys(t *testing.T) {
	requireGUI(t)
	w, rec := openDrawn(t, "ambi composition keys", "")
	lib, err := purego.Dlopen(pathObjC, purego.RTLD_NOW|purego.RTLD_GLOBAL)
	if err != nil {
		t.Fatal(err)
	}
	defer purego.Dlclose(lib)
	var getIMP func(uintptr) uintptr
	var setIMP func(uintptr, uintptr) uintptr
	purego.RegisterLibFunc(&getIMP, lib, "method_getImplementation")
	purego.RegisterLibFunc(&setIMP, lib, "method_setImplementation")
	onMain(t, func() {
		context := send(w.view, "inputContext")
		method := tiGetMethod(objc.Class(send(context, "class")), sel("handleEvent:"))
		if method == 0 {
			panic("no handleEvent: on the input context")
		}
		enter := keyEvent(t, w, evKeyDown, 36, "\r", 0, false)
		esc := keyEvent(t, w, evKeyDown, 53, "\x1b", 0, false)
		old := getIMP(method)
		var handle func(objc.ID, objc.SEL, objc.ID) bool
		purego.RegisterFunc(&handle, old)
		setIMP(method, purego.NewCallback(func(self objc.ID, cmd objc.SEL, event objc.ID) bool {
			if self == context && event == enter {
				insertText(w, nsString("你"), noRange)
				return false // the callback itself reports that the key was used
			}
			if self == context && event == esc {
				setMarked(w, nsString(""), nsRange{}, noRange)
				return true
			}
			return handle(self, cmd, event)
		}))
		defer setIMP(method, old)
		for _, event := range []objc.ID{enter, esc} {
			setMarked(w, nsString("ni"), nsRange{Location: 2}, noRange)
			send(w.view, "keyDown:", event)
		}
	})
	wantLog(t, rec, "confirm then cancel", "preedit:ni@2", "imecommit:你", "preedit:ni@2", "preedit:@0")
	rec.get(func() {
		if len(rec.keys) != 0 {
			t.Errorf("input method keys reached the window: %+v", rec.keys)
		}
	})
}

// A composition ends with the user's input: moving to another field drops
// the input method's copy silently (the ui commits what it shows), while
// losing key status, first responder or a click commits it first.
func TestGUIDrawnCompositionEnds(t *testing.T) {
	requireVisibleGUI(t)
	// Visible window: NSWindow sendEvent: drops mouse clicks on hidden windows.
	w, rec := openDrawnWindow(t, "ambi drawn composition end", "", false)
	compose := func(s string) {
		t.Helper()
		onMain(t, func() { setMarked(w, nsString(s), nsRange{Location: uint64(len(s))}, noRange) })
		wantLog(t, rec, "compose "+s, "preedit:"+s+"@"+strconv.Itoa(len(s)))
	}
	reset := func(ti *platform.TextInput) {
		onMain(t, func() {
			rec.mu.Lock()
			rec.doc = &fakeDoc{x: 20, y: 40}
			rec.mu.Unlock()
			w.SetTextInput(ti)
		})
		rec.takeLog()
	}
	// The ui still shows the composition here, as if it had not committed
	// it: whatever the platform would commit shows up in the log.
	compose("ni")
	onMain(t, func() { w.SetTextInput(drawnInput("other")) })
	wantLog(t, rec, "another Drawn field")
	reset(drawnInput("query"))
	compose("ni")
	onMain(t, func() { w.SetTextInput(nil) })
	wantLog(t, rec, "no field")

	reset(drawnInput("query"))
	notify := func(name string) {
		center := send(class("NSNotificationCenter"), "defaultCenter")
		send(center, "postNotificationName:object:", nsString(name), w.nsWindow)
	}
	onMain(t, func() { notify("NSWindowDidBecomeKeyNotification") })
	rec.takeLog()
	compose("ka")
	onMain(t, func() { notify("NSWindowDidResignKeyNotification") })
	wantLog(t, rec, "window resigned key", "imecommit:ka", "focus:false")

	reset(drawnInput("query"))
	compose("zh")
	onMain(t, func() { send(w.nsWindow, "makeFirstResponder:", objc.ID(0)) })
	wantLog(t, rec, "view resigned first responder", "imecommit:zh")

	reset(drawnInput("query"))
	compose("wo")
	onMain(t, func() {
		postToWindow(w, mouseEvent(w, evLeftDown, 100, 50, 0, 1))
		postToWindow(w, mouseEvent(w, evLeftUp, 100, 50, 0, 1))
	})
	wantLog(t, rec, "click", "imecommit:wo", "pointer-down")
}

// TestGUIDrawnCommitCompositionControllerAndSessionSwitch verifies the real NSView
// CommitComposition(session) (withPool + discardMarkedText) path and silent
// session-switch discard (D4676).
func TestGUIDrawnCommitCompositionControllerAndSessionSwitch(t *testing.T) {
	requireGUI(t)
	w, rec := openDrawn(t, "ambi commit controller and session switch", "abc")
	onMain(t, func() {
		w.SetTextInput(&platform.TextInput{Session: 1, ID: "query", X: 20, Y: 40, W: 300, H: 20})
	})
	rec.takeLog()

	// 1. Exported CommitComposition(session) flushes active marked text atomically via IMECommit.
	var ctrl platform.CompositionController = w
	var hasMarkedAfter bool
	onMain(t, func() {
		setMarked(w, nsString("你好"), nsRange{Location: 2}, noRange)
		ctrl.CommitComposition(99) // mismatched session is no-op
		ctrl.CommitComposition(1)
		hasMarkedAfter = sendBool(w.view, "hasMarkedText")
	})
	wantLog(t, rec, "CommitComposition real view", "preedit:你好@6", "imecommit:你好")
	if hasMarkedAfter {
		t.Error("hasMarkedText remained true after CommitComposition")
	}

	// 2. Switching to a new Session silently discards marked text without Preedit echo.
	onMain(t, func() {
		setMarked(w, nsString("拼"), nsRange{Location: 1}, noRange)
	})
	rec.takeLog()
	onMain(t, func() {
		w.SetTextInput(&platform.TextInput{Session: 2, ID: "query", X: 20, Y: 40, W: 300, H: 20})
	})
	wantLog(t, rec, "session switch silent discard")
}
