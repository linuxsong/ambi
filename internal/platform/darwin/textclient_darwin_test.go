//go:build darwin && !ios && arm64

package darwin

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/ebitengine/purego/objc"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestIMECommandTabRefreshesKeyboardAccessBeforeDelivery(t *testing.T) {
	if err := loadRuntime(); err != nil {
		t.Fatal(err)
	}
	onAnyMain(t, func() {
		const name = "AmbiTestKeyboardAccess"
		cls := objc.GetClass(name)
		if cls == 0 {
			var err error
			cls, err = objc.RegisterClass(name, objc.GetClass("NSObject"), nil, nil, []objc.MethodDef{{
				Cmd: sel("isFullKeyboardAccessEnabled"),
				Fn:  func(objc.ID, objc.SEL) bool { return false },
			}})
			if err != nil {
				t.Error(err)
				return
			}
		}
		a := &app{nsApp: send(objc.ID(cls), "new"), hasLastPref: true}
		defer send(a.nsApp, "release")
		r := &recorder{}
		w := &window{app: a, h: r, ready: true}
		var refreshedAt []int
		a.prefsChanged = func() { refreshedAt = append(refreshedAt, len(r.keys)) }
		a.lastPrefSnap.HasFullKeyboard = true
		a.lastPrefSnap.FullKeyboardAccess = true
		w.imeCommand(sel("insertNewline:"))
		w.imeCommand(sel("insertTab:"))
		a.lastPrefSnap.FullKeyboardAccess = true
		w.imeCommand(sel("insertBacktab:"))
		want := []platform.KeyEvent{
			{Down: true, Key: "enter"},
			{Down: true, Key: "tab"},
			{Down: true, Key: "tab", Mods: platform.ModShift},
		}
		if !slices.Equal(r.keys, want) || !slices.Equal(refreshedAt, []int{1, 2}) || a.lastPrefSnap.FullKeyboardAccess {
			t.Errorf("keys = %+v, refresh positions = %v, full keyboard access = %v", r.keys, refreshedAt, a.lastPrefSnap.FullKeyboardAccess)
		}
		a.lastPrefSnap.FullKeyboardAccess = true
		a.prefsChanged = func() { w.closed = true }
		w.imeCommand(sel("insertTab:"))
		if !w.closed || len(r.keys) != len(want) {
			t.Errorf("preference callback closed = %v, received %d keys", w.closed, len(r.keys))
		}
	})
}

type firstRectHandler struct{ platform.Handler }

func (firstRectHandler) TextRectRangeFor(session uint64, start, end int) (platform.Rect, int, int, bool) {
	return platform.Rect{W: 20}, start, start + len("😀"), session == 7 && start == len("中") && end == len("中😀\nx")
}

func TestFirstTextRectActualUTF16Range(t *testing.T) {
	box, actual, ok := firstTextRect(firstRectHandler{}, 7, "中😀\nx", nsRange{Location: 1, Length: 4})
	if !ok || box.W != 20 || actual != (nsRange{Location: 1, Length: 2}) {
		t.Fatalf("first rect = %+v, actual = %+v, ok = %v", box, actual, ok)
	}
	if _, _, ok := firstTextRect(firstRectHandler{}, 0, "中😀\nx", nsRange{Location: 1, Length: 4}); ok {
		t.Fatal("firstTextRect with zero session must fail closed")
	}
}

func TestClusterWindowMatchesFullNSStringOracle(t *testing.T) {
	if err := loadRuntime(); err != nil {
		t.Fatal(err)
	}
	longASCII := strings.Repeat("x", 600)
	longCJK := strings.Repeat("汉", 400)
	flags := "p" + strings.Repeat("🇺🇸", 30) + "q"
	zalgo := "p" + "e" + strings.Repeat("\u0301", 150) + "z" + "q"
	longCRLF := strings.Repeat("a", 200) + "\r\n" + strings.Repeat("b", 200)
	docs := []struct {
		name   string
		text   string
		ranges []nsRange
	}{
		{
			name:   "empty",
			text:   "",
			ranges: []nsRange{{0, 0}, {0, 3}, {1, 0}, {nsNotFound, 0}},
		},
		{
			name:   "ascii-long",
			text:   longASCII,
			ranges: []nsRange{{0, 0}, {0, 10}, {300, 0}, {300, 5}, {599, 10}, {600, 0}, {601, 1}},
		},
		{
			name:   "cjk-long",
			text:   longCJK,
			ranges: []nsRange{{0, 0}, {200, 0}, {200, 4}, {399, 5}, {400, 0}, {401, 0}},
		},
		{
			name:   "surrogate-pair",
			text:   "a😀b",
			ranges: []nsRange{{0, 0}, {1, 0}, {2, 0}, {2, 2}, {2, 1}, {3, 1}, {4, 0}, {5, 1}, {0x8000000000000000, 0x8000000000000005}, {nsNotFound, 0}},
		},
		{
			name:   "zwj-family",
			text:   "a👨‍👩‍👧‍👦b",
			ranges: []nsRange{{0, 1}, {1, 0}, {2, 0}, {2, 3}, {5, 2}, {11, 0}, {12, 1}, {13, 0}},
		},
		{
			name:   "ri-flags-30",
			text:   flags,
			ranges: []nsRange{{0, 0}, {1, 0}, {3, 0}, {15, 2}, {60, 4}, {120, 2}, {121, 0}, {122, 0}},
		},
		{
			name:   "zalgo-150",
			text:   zalgo,
			ranges: []nsRange{{0, 0}, {1, 0}, {2, 0}, {50, 0}, {50, 10}, {152, 2}, {153, 0}, {154, 0}},
		},
		{
			name:   "crlf-boundary",
			text:   longCRLF,
			ranges: []nsRange{{199, 0}, {200, 0}, {201, 0}, {200, 1}, {201, 1}, {199, 3}, {200, 2}},
		},
		{
			name:   "nul-and-invalid-utf8",
			text:   "a\x00\xff\xfeb",
			ranges: []nsRange{{0, 0}, {1, 0}, {1, 1}, {2, 0}, {2, 2}, {3, 1}, {4, 1}, {5, 0}, {6, 0}},
		},
	}

	var err error
	onAnyMain(t, func() {
		withPool(func() {
			for _, doc := range docs {
				full := nsStringUTF16(doc.text)
				fullLen := uint64(send(full, "length"))
				for _, r := range doc.ranges {
					wantRange := composedRange(full, fullLen, r)
					wantInBounds := r.Location <= fullLen
					wantSub := ""
					if wantInBounds {
						wantSub = goString(send(full, "substringWithRange:", wantRange))
					}
					gotRange, gotSubObj, gotInBounds := composedRangeInWindow(doc.text, r, true)
					if gotInBounds != wantInBounds || gotRange != wantRange {
						err = fmt.Errorf("%s range %+v: got (%+v, inBounds=%v), want (%+v, inBounds=%v)",
							doc.name, r, gotRange, gotInBounds, wantRange, wantInBounds)
						return
					}
					if wantInBounds {
						gotSub := goString(gotSubObj)
						if gotSub != wantSub {
							err = fmt.Errorf("%s range %+v substr: got %q, want %q", doc.name, r, gotSub, wantSub)
							return
						}
					}
					gotNoSub, gotZero, gotNoSubIn := composedRangeInWindow(doc.text, r, false)
					if gotNoSub != wantRange || gotNoSubIn != wantInBounds || gotZero != 0 {
						err = fmt.Errorf("%s range %+v no-substr mismatch: got (%+v, %#x, %v)",
							doc.name, r, gotNoSub, gotZero, gotNoSubIn)
						return
					}
					// Compare characterRange against full NSString oracle at r.Location.
					var wantChar nsRange
					if r.Location >= fullLen {
						wantChar = nsRange{Location: fullLen}
					} else {
						wantChar = msgRangeAt(full, sel("rangeOfComposedCharacterSequenceAtIndex:"), r.Location)
					}
					if gotChar := characterRange(doc.text, r.Location); gotChar != wantChar {
						err = fmt.Errorf("%s charRange(%d): got %+v, want %+v", doc.name, r.Location, gotChar, wantChar)
						return
					}
				}
			}
		})
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestClusterWindowLargeDocAllocations(t *testing.T) {
	if err := loadRuntime(); err != nil {
		t.Fatal(err)
	}
	const targetBytes = 1 << 20
	const maxBytesPerOp = 32 << 10
	docs := []struct {
		name string
		text string
		loc  uint64
	}{
		{"1MB-ASCII", strings.Repeat("a", targetBytes), targetBytes / 2},
		{"1MB-CJK", strings.Repeat("中", targetBytes/3), uint64(targetBytes / 6)},
	}
	for _, doc := range docs {
		var err error
		onAnyMain(t, func() {
			resSub := testing.Benchmark(func(b *testing.B) {
				b.Helper()
				b.ReportAllocs()
				for i := 0; i < b.N; i++ {
					withPool(func() {
						_, _, ok := composedRangeInWindow(doc.text, nsRange{Location: doc.loc, Length: 4}, true)
						if !ok {
							err = fmt.Errorf("%s composedRangeInWindow returned !ok", doc.name)
						}
					})
				}
			})
			resChar := testing.Benchmark(func(b *testing.B) {
				b.Helper()
				b.ReportAllocs()
				for i := 0; i < b.N; i++ {
					withPool(func() {
						r := characterRange(doc.text, doc.loc)
						if r.Length == 0 {
							err = fmt.Errorf("%s characterRange returned empty range", doc.name)
						}
					})
				}
			})
			t.Logf("%s allocs: composedRangeInWindow=%d B/op (%d allocs/op), characterRange=%d B/op (%d allocs/op)",
				doc.name, resSub.AllocedBytesPerOp(), resSub.AllocsPerOp(),
				resChar.AllocedBytesPerOp(), resChar.AllocsPerOp())
			if resSub.AllocedBytesPerOp() >= maxBytesPerOp {
				err = fmt.Errorf("%s composedRangeInWindow alloc=%d B/op >= %d", doc.name, resSub.AllocedBytesPerOp(), maxBytesPerOp)
				return
			}
			if resChar.AllocedBytesPerOp() >= maxBytesPerOp {
				err = fmt.Errorf("%s characterRange alloc=%d B/op >= %d", doc.name, resChar.AllocedBytesPerOp(), maxBytesPerOp)
			}
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}

type darwinLegacyOnlyHandler struct {
	platform.Handler
	state platform.TextState
}

func (h *darwinLegacyOnlyHandler) TextState() (platform.TextState, bool) {
	return h.state, true
}

func TestDarwinPreeditEventSelectionRange(t *testing.T) {
	cases := []struct {
		name     string
		text     string
		selected nsRange
		want     platform.PreeditEvent
	}{
		{
			name:     "empty_clears",
			text:     "",
			selected: nsRange{Location: 0, Length: 0},
			want:     platform.PreeditEvent{Session: 5},
		},
		{
			name:     "nsnotfound_hides_caret",
			text:     "你好",
			selected: nsRange{Location: nsNotFound, Length: 0},
			want:     platform.PreeditEvent{Session: 5, Text: "你好", HasSelection: false},
		},
		{
			name:     "caret_only_surrogate_does_not_expand",
			text:     "😀x",
			selected: nsRange{Location: 1, Length: 0},
			want:     platform.PreeditEvent{Session: 5, Text: "😀x", SelStart: 0, SelEnd: 0, HasSelection: true},
		},
		{
			name:     "selection_range_preserves_length_utf8",
			text:     "a你好b",
			selected: nsRange{Location: 1, Length: 2},
			want:     platform.PreeditEvent{Session: 5, Text: "a你好b", SelStart: 1, SelEnd: 7, HasSelection: true},
		},
		{
			name:     "selection_range_surrogate_widens_end",
			text:     "a😀b",
			selected: nsRange{Location: 1, Length: 1},
			want:     platform.PreeditEvent{Session: 5, Text: "a😀b", SelStart: 1, SelEnd: 5, HasSelection: true},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := darwinPreeditEvent(5, tc.text, tc.selected); !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("darwinPreeditEvent(5, %q, %+v) = %+v, want %+v", tc.text, tc.selected, got, tc.want)
			}
		})
	}
}

type darwinZeroMarkHandler struct {
	recorder
	state platform.TextState
}

func (h *darwinZeroMarkHandler) TextStateFor(session uint64) (platform.TextState, bool) {
	if session == 0 {
		return platform.TextState{}, false
	}
	return h.state, true
}

func TestDarwinAtomicIMECommitAndCompositionController(t *testing.T) {
	// Compile-time assertion for platform.CompositionController (D4676).
	var ctrl platform.CompositionController = (*window)(nil)
	if ctrl != (*window)(nil) {
		t.Fatal("unexpected nil interface assertion")
	}

	doc := &fakeDoc{text: "a😀b", caret: len("a😀b")}
	rec := &recorder{doc: doc, activeSession: 1}
	w := &window{ready: true, h: rec, ime: imeState{drawn: true, session: 1}}

	// 1. Marked text with non-empty selected.Length reports UTF-8 byte range.
	w.imeSetMarkedText("你好x", nsRange{Location: 1, Length: 1}, noRange)
	wantLog(t, rec, "marked with range", "preedit:你好x@3-6")

	// 2. insertText while composing emits single atomic IMECommit (no leading Preedit("")).
	w.imeInsertText("世界", noRange)
	wantLog(t, rec, "atomic commit over composition", "imecommit:世界")
	if doc.text != "a😀b世界" || composing(doc.state()) {
		t.Fatalf("after atomic commit: doc=%q state=%+v", doc.text, doc.state())
	}

	// 3. insertText with explicit replacementRange (no composition) emits atomic IMECommit with ReplaceRange.
	w.imeInsertText("Z", nsRange{Location: 2, Length: 1})
	wantLog(t, rec, "atomic commit with replacementRange", "imecommit:1-5:Z")
	if doc.text != "aZb世界" {
		t.Fatalf("after replacementRange commit: doc=%q", doc.text)
	}

	// 4. Plain non-composition insertText delivers Session-bound IMECommit (D4676).
	w.imeInsertText("!", noRange)
	wantLog(t, rec, "non-composition insertText via IMECommit", "imecommit:!")
	if doc.text != "aZ!b世界" {
		t.Fatalf("after non-composition IMECommit: doc=%q", doc.text)
	}

	// 5. Empty insertText while composing cancels via PreeditEvent{Session} (not empty IMECommit).
	w.imeSetMarkedText("取消", nsRange{Location: 2}, noRange)
	wantLog(t, rec, "preedit before empty insertText cancel", "preedit:取消@6")
	w.imeInsertText("", noRange)
	wantLog(t, rec, "empty insertText cancel uses Preedit", "preedit:@0")
	if composing(doc.state()) {
		t.Fatalf("after empty insertText cancel: state=%+v", doc.state())
	}

	// 6. Zero-length marked range in commitComposition cancels via PreeditEvent{Session}.
	zm := &darwinZeroMarkHandler{
		state: platform.TextState{Text: "abc", SelStart: 1, SelEnd: 1, MarkStart: 1, MarkEnd: 1},
	}
	wZero := &window{ready: true, h: zm, ime: imeState{drawn: true, session: 2}}
	if !wZero.commitComposition() {
		t.Fatal("commitComposition with zero-length mark returned false")
	}
	wantLog(t, &zm.recorder, "zero-length commitComposition uses Preedit", "preedit:@0")

	// 7. Exported CommitComposition(session) commits matching session only.
	w.imeSetMarkedText("拼", nsRange{Location: 1}, noRange)
	wantLog(t, rec, "preedit before CommitComposition", "preedit:拼@3")
	if err := loadRuntime(); err != nil {
		t.Fatal(err)
	}
	onAnyMain(t, func() {
		w.CommitComposition(0)
		w.CommitComposition(99)
		w.CommitComposition(1)
		// Closed window is a safe no-op.
		w.closed = true
		w.CommitComposition(1)
	})
	wantLog(t, rec, "CommitComposition atomic", "imecommit:拼")
	if doc.text != "aZ!拼b世界" || composing(doc.state()) {
		t.Fatalf("after CommitComposition: doc=%q state=%+v", doc.text, doc.state())
	}
}

func TestDarwinSessionAndFailClosedQueries(t *testing.T) {
	// Discard predicate covers Session switching, ID-only updates within the same Session, and clearing.
	anon1 := &platform.TextInput{Session: 10, ID: "", SelStart: 0, SelEnd: 0}
	anon1Sel := &platform.TextInput{Session: 10, ID: "", SelStart: 2, SelEnd: 4}
	anon1AX := &platform.TextInput{Session: 10, ID: "ax-10", SelStart: 2, SelEnd: 4}
	anon1Secure := &platform.TextInput{Session: 10, ID: "", Secure: true}
	anon2 := &platform.TextInput{Session: 11, ID: "", SelStart: 0, SelEnd: 0}

	if darwinSessionShouldDiscard(false, 0, false, anon1) {
		t.Fatal("undrawn initial focus should not discard")
	}
	if darwinSessionShouldDiscard(true, 10, false, anon1Sel) {
		t.Fatal("selection-only update within same Session must not discard")
	}
	if darwinSessionShouldDiscard(true, 10, false, anon1AX) {
		t.Fatal("adding AX ID to same Session must not discard")
	}
	if !darwinSessionShouldDiscard(true, 10, false, anon1Secure) {
		t.Fatal("toggling Secure true within same Session must discard")
	}
	if !darwinSessionShouldDiscard(true, 10, true, anon1) {
		t.Fatal("toggling Secure false within same Session must discard")
	}
	if !darwinSessionShouldDiscard(true, 10, false, anon2) {
		t.Fatal("switching Session must discard")
	}
	if !darwinSessionShouldDiscard(true, 10, false, &platform.TextInput{ID: "ax-only"}) {
		t.Fatal("switching from active Session to Session 0 must discard")
	}
	if !darwinSessionShouldDiscard(true, 10, false, nil) {
		t.Fatal("clearing TextInput to nil must discard")
	}

	// setDrawn copies fields by value and tracks Session cleanly.
	w := &window{ready: true, h: &recorder{}}
	if toggled, applied := w.setDrawn(anon1); !toggled || !applied || w.ime.session != 10 {
		t.Fatalf("initial setDrawn mismatch: toggled=%v applied=%v ime=%+v", toggled, applied, w.ime)
	}
	if toggled, applied := w.setDrawn(anon1AX); toggled || !applied || w.ime.session != 10 || w.ime.id != "ax-10" {
		t.Fatalf("same-session AX ID update mismatch: toggled=%v applied=%v ime=%+v", toggled, applied, w.ime)
	}
	if toggled, applied := w.setDrawn(nil); !toggled || !applied || w.ime.drawn || w.ime.session != 0 {
		t.Fatalf("nil setDrawn mismatch: toggled=%v applied=%v ime=%+v", toggled, applied, w.ime)
	}

	// imeTextState queries TextInputSessionReader strictly with no fallback.
	rec := &recorder{doc: &fakeDoc{text: "ok", caret: 2}, activeSession: 10}
	wSess := &window{ready: true, h: rec}
	wSess.setDrawn(anon1)
	if _, sess, _, ok := wSess.imeTextState(); !ok || sess != 10 {
		t.Fatalf("active Session should return TextState, got sess=%d ok=%v", sess, ok)
	}
	rec.activeSession = 99
	if _, _, _, ok := wSess.imeTextState(); ok {
		t.Fatal("mismatched Session must reject imeTextState")
	}

	// Session == 0 never falls back to ID, and legacy Handler without TextInputSessionReader fails closed.
	legacy := &darwinLegacyOnlyHandler{state: platform.TextState{Text: "ok", SelStart: 2, SelEnd: 2, MarkStart: -1, MarkEnd: -1}}
	wLegacy := &window{ready: true, h: legacy}
	wLegacy.setDrawn(&platform.TextInput{ID: "legacy"})
	if _, _, _, ok := wLegacy.imeTextState(); ok {
		t.Fatal("Session == 0 must fail closed on imeTextState")
	}
	wLegacy.setDrawn(&platform.TextInput{Session: 12, ID: "legacy"})
	if _, _, _, ok := wLegacy.imeTextState(); ok {
		t.Fatal("handler without TextInputSessionReader must fail closed on imeTextState")
	}
}

type darwinReentrantIMEHandler struct {
	recorder
	onTextState   func()
	onTextRect    func()
	onTextIndexAt func()
	onIMECommit   func(platform.IMECommitEvent)
}

func (h *darwinReentrantIMEHandler) TextStateFor(session uint64) (platform.TextState, bool) {
	if h.onTextState != nil {
		h.onTextState()
	}
	return h.recorder.TextStateFor(session)
}

func (h *darwinReentrantIMEHandler) TextRectFor(session uint64, start, end int) (float32, float32, float32, float32, bool) {
	if h.onTextRect != nil {
		h.onTextRect()
	}
	return h.recorder.TextRectFor(session, start, end)
}

func (h *darwinReentrantIMEHandler) TextIndexAtFor(session uint64, x, y float32) int {
	if h.onTextIndexAt != nil {
		h.onTextIndexAt()
	}
	return h.recorder.TextIndexAtFor(session, x, y)
}

func (h *darwinReentrantIMEHandler) IMECommit(ev platform.IMECommitEvent) {
	h.recorder.IMECommit(ev)
	if h.onIMECommit != nil {
		h.onIMECommit(ev)
	}
}

func TestDarwinIMEReentrancyAndGenerationGuards(t *testing.T) {
	if err := loadRuntime(); err != nil {
		t.Fatal(err)
	}

	var activeICDiscard func()
	var activeICInvalidate func()
	var activeICHandleEvent func(objc.ID) bool
	var activeICObj objc.ID

	onAnyMain(t, func() {
		const icName = "AmbiTestMockInputContext"
		icCls := objc.GetClass(icName)
		if icCls == 0 {
			var err error
			icCls, err = objc.RegisterClass(icName, objc.GetClass("NSObject"), nil, nil, []objc.MethodDef{
				{
					Cmd: sel("discardMarkedText"),
					Fn: func(objc.ID, objc.SEL) {
						if activeICDiscard != nil {
							activeICDiscard()
						}
					},
				},
				{
					Cmd: sel("invalidateCharacterCoordinates"),
					Fn: func(objc.ID, objc.SEL) {
						if activeICInvalidate != nil {
							activeICInvalidate()
						}
					},
				},
				{
					Cmd: sel("handleEvent:"),
					Fn: func(_ objc.ID, _ objc.SEL, ev objc.ID) bool {
						if activeICHandleEvent != nil {
							return activeICHandleEvent(ev)
						}
						return false
					},
				},
			})
			if err != nil {
				t.Error(err)
				return
			}
		}
		const viewName = "AmbiTestMockIMEView"
		viewCls := objc.GetClass(viewName)
		if viewCls == 0 {
			var err error
			viewCls, err = objc.RegisterClass(viewName, objc.GetClass("NSObject"), nil, nil, []objc.MethodDef{{
				Cmd: sel("inputContext"),
				Fn:  func(objc.ID, objc.SEL) objc.ID { return activeICObj },
			}})
			if err != nil {
				t.Error(err)
				return
			}
		}

		ic := send(objc.ID(icCls), "new")
		defer send(ic, "release")
		activeICObj = ic
		defer func() {
			activeICObj = 0
			activeICDiscard = nil
			activeICInvalidate = nil
			activeICHandleEvent = nil
		}()
		view := send(objc.ID(viewCls), "new")
		defer send(view, "release")

		// 1. imeTextState rejects reentrant close or session switch inside TextStateFor.
		h := &darwinReentrantIMEHandler{}
		h.activeSession = 1
		h.doc = &fakeDoc{text: "abc", caret: 3}
		w := &window{ready: true, h: h, view: view}
		w.setDrawn(&platform.TextInput{Session: 1})
		h.onTextState = func() {
			w.setDrawn(&platform.TextInput{Session: 2})
		}
		if _, _, _, ok := w.imeTextState(); ok {
			t.Error("imeTextState succeeded after reentrant setDrawn inside TextStateFor")
		}
		h.onTextState = nil
		h.activeSession = 2
		h.onTextState = func() { w.closed = true }
		if _, _, _, ok := w.imeTextState(); ok {
			t.Error("imeTextState succeeded after reentrant close inside TextStateFor")
		}
		h.onTextState = nil

		// 2. Recursive CommitComposition commits once; normal CommitComposition with w.view != 0 runs withPool + discardInput.
		discards := 0
		var sawMuted bool
		activeICDiscard = func() {
			discards++
			sawMuted = w.imeMuted()
		}
		w = &window{ready: true, h: h, view: view}
		h.activeSession = 10
		h.doc = &fakeDoc{text: "a", caret: 1, preedit: "拼", preeditCaret: 3}
		w.setDrawn(&platform.TextInput{Session: 10})
		h.takeLog()
		reenteredCommit := false
		h.onIMECommit = func(platform.IMECommitEvent) {
			if !reenteredCommit {
				reenteredCommit = true
				w.CommitComposition(10)
			}
		}
		w.CommitComposition(10)
		h.onIMECommit = nil
		wantLog(t, &h.recorder, "recursive CommitComposition single delivery", "imecommit:拼")
		if discards != 1 || !sawMuted || w.imeMuted() {
			t.Errorf("CommitComposition discard state: discards=%d sawMuted=%v postMuted=%v", discards, sawMuted, w.imeMuted())
		}

		// 3. endComposition skips discardInput when IMECommit reentrantly switches session.
		discards = 0
		activeICDiscard = func() { discards++ }
		w = &window{ready: true, h: h, view: view}
		h.activeSession = 20
		h.doc = &fakeDoc{text: "a", caret: 1, preedit: "词", preeditCaret: 3}
		w.setDrawn(&platform.TextInput{Session: 20})
		h.takeLog()
		h.onIMECommit = func(platform.IMECommitEvent) {
			// Reentrant switch into Session 21 triggers its own discard during setDrawn (1);
			// endComposition must NOT fire a second discard against Session 21 after returning.
			w.setDrawn(&platform.TextInput{Session: 21})
		}
		w.endComposition()
		h.onIMECommit = nil
		if discards != 1 || w.ime.session != 21 {
			t.Errorf("endComposition discarded new session: discards=%d session=%d", discards, w.ime.session)
		}

		// 4. setDrawn aborts stale writeback when discardInput reentrantly invokes setDrawn.
		w = &window{ready: true, h: h, view: view}
		w.setDrawn(&platform.TextInput{Session: 30})
		reenteredSet := false
		activeICDiscard = func() {
			if !reenteredSet {
				reenteredSet = true
				w.setDrawn(&platform.TextInput{Session: 32})
			}
		}
		toggled, applied := w.setDrawn(&platform.TextInput{Session: 31})
		if toggled || applied || w.ime.session != 32 {
			t.Errorf("reentrant setDrawn clobbered: toggled=%v applied=%v session=%d", toggled, applied, w.ime.session)
		}

		// 5. CommitComposition/endComposition still calls discardInput once when
		//    IMECommit synchronously refreshes same-session TextInput metadata.
		discards = 0
		activeICDiscard = func() { discards++ }
		w = &window{ready: true, h: h, view: view}
		h.activeSession = 40
		h.doc = &fakeDoc{text: "a", caret: 1, preedit: "词", preeditCaret: 3}
		w.setDrawn(&platform.TextInput{Session: 40, CaretX: 10, CaretY: 10, CaretH: 16})
		h.takeLog()
		h.onIMECommit = func(platform.IMECommitEvent) {
			w.setDrawn(&platform.TextInput{Session: 40, SelStart: 4, SelEnd: 4, CaretX: 30, CaretY: 10, CaretH: 16})
		}
		w.CommitComposition(40)
		h.onIMECommit = nil
		wantLog(t, &h.recorder, "same-session refresh during CommitComposition", "imecommit:词")
		if discards != 1 {
			t.Errorf("same-session setDrawn inside CommitComposition skipped discardInput: discards=%d, want 1", discards)
		}

		// 6. invalidateCharacterCoordinates pushes an activeOp envelope; reentrant
		//    session switch inside it fails closed on stale callbacks and aborts outer setDrawn (P1-2).
		w = &window{ready: true, h: h, view: view}
		h.activeSession = 60
		h.doc = &fakeDoc{text: "abc", caret: 3}
		w.setDrawn(&platform.TextInput{Session: 60, CaretX: 10, CaretY: 10, CaretH: 16})
		h.takeLog()
		var sawOpDepth int
		var sawEnvelopeSession uint64
		var rejectedAfterSwitch bool
		reenteredInvalidate := false
		activeICInvalidate = func() {
			if reenteredInvalidate {
				return
			}
			reenteredInvalidate = true
			sawOpDepth = len(w.ime.activeOp)
			if sawOpDepth > 0 {
				sawEnvelopeSession = w.ime.activeOp[sawOpDepth-1].session
			}
			h.activeSession = 61
			w.setDrawn(&platform.TextInput{Session: 61, CaretX: 20, CaretY: 10, CaretH: 16})
			// Outer activeOp still belongs to Session 60, so stale insertText must be rejected.
			w.imeInsertText("LEAK", noRange)
			rejectedAfterSwitch = len(h.takeLog()) == 0
		}
		toggled, applied = w.setDrawn(&platform.TextInput{Session: 60, CaretX: 30, CaretY: 10, CaretH: 16})
		activeICInvalidate = nil
		if sawOpDepth != 1 || sawEnvelopeSession != 60 || !rejectedAfterSwitch || toggled || applied || w.ime.session != 61 {
			t.Errorf("invalidateCharacterCoordinates envelope guard failed: depth=%d envSess=%d rej=%v toggled=%v applied=%v sess=%d",
				sawOpDepth, sawEnvelopeSession, rejectedAfterSwitch, toggled, applied, w.ime.session)
		}

		// 7. imeMouse pushes activeOp and rechecks ownerSession/ownerRev before setting w.ime.mouse
		//    or ending composition when handleEvent: reentrantly switches sessions (P1-2).
		w = &window{ready: true, h: h, view: view}
		h.activeSession = 70
		h.doc = &fakeDoc{text: "a", caret: 1, preedit: "拼", preeditCaret: 3}
		w.setDrawn(&platform.TextInput{Session: 70})
		h.takeLog()
		activeICHandleEvent = func(objc.ID) bool {
			h.activeSession = 71
			w.setDrawn(&platform.TextInput{Session: 71})
			return true
		}
		if !w.imeMouse(0, platform.PointerDown) || w.ime.mouse || w.ime.session != 71 {
			t.Errorf("imeMouse set mouse=true on switched session: mouse=%v sess=%d", w.ime.mouse, w.ime.session)
		}
		activeICHandleEvent = nil

		// 8. Secure toggle bumps targetRev, calls discardInputFor, resets same/mouse,
		//    and restrictInputSources is a safe no-op when w.view == 0 (D4679).
		wNoView := &window{ready: true, h: h}
		wNoView.setDrawn(&platform.TextInput{Session: 80, SelStart: 1, SelEnd: 1})
		revBefore := wNoView.ime.targetRev
		wNoView.setDrawn(&platform.TextInput{Session: 80, Secure: true, SelStart: 2, SelEnd: 2})
		if wNoView.ime.targetRev <= revBefore || !wNoView.ime.secure || wNoView.ime.sel != [2]int{2, 2} {
			t.Errorf("w.view==0 Secure toggle state mismatch: rev=%d->%d secure=%v sel=%v",
				revBefore, wNoView.ime.targetRev, wNoView.ime.secure, wNoView.ime.sel)
		}

		discards = 0
		w = &window{ready: true, h: h, view: view}
		w.setDrawn(&platform.TextInput{Session: 82})
		w.ime.mouse, w.ime.mouseSession, w.ime.mouseRev = true, 82, w.ime.targetRev
		revBefore = w.ime.targetRev
		activeICDiscard = func() {
			discards++
			w.view = 0 // mock view is an NSObject, not NSView
		}
		w.setDrawn(&platform.TextInput{Session: 82, Secure: true})
		if discards != 1 || w.ime.targetRev <= revBefore || !w.ime.secure || w.ime.mouse || w.ime.mouseSession != 0 || w.ime.mouseRev != 0 {
			t.Errorf("Secure toggle did not discard/bump/clear mouse: discards=%d rev=%d->%d secure=%v mouse=%v/%d/%d",
				discards, revBefore, w.ime.targetRev, w.ime.secure, w.ime.mouse, w.ime.mouseSession, w.ime.mouseRev)
		}
		activeICDiscard = nil

		// 9. doCommandBySelector: and unmarkText both resolve through resolveIMEEnvelope();
		//    rejected doCommandBySelector: stays consumed (true) when drawn (D4679, P2-4).
		rCmd := &recorder{doc: &fakeDoc{text: "a", caret: 1, preedit: "拼", preeditCaret: 3}, activeSession: 90}
		wCmd := &window{ready: true, h: rCmd}
		if wCmd.handleDoCommandBySelector(sel("insertNewline:")) {
			t.Error("undrawn window should not consume doCommandBySelector:")
		}
		wCmd.setDrawn(&platform.TextInput{Session: 90})
		// Muted or stale activeOp envelope: doCommandBySelector MUST still return true (consumed) without delivering key.
		wCmd.withIMEOp(90, wCmd.ime.targetRev, true, func() {
			if !wCmd.handleDoCommandBySelector(sel("insertNewline:")) {
				t.Error("muted drawn window failed to consume doCommandBySelector:")
			}
			wCmd.handleUnmarkText()
		})
		wCmd.withIMEOp(90, wCmd.ime.targetRev-1, false, func() {
			if !wCmd.handleDoCommandBySelector(sel("insertNewline:")) {
				t.Error("stale-rev drawn window failed to consume doCommandBySelector:")
			}
			wCmd.handleUnmarkText()
		})
		if len(rCmd.keys) != 0 || len(rCmd.takeLog()) != 0 {
			t.Errorf("rejected envelope delivered command or unmark: keys=%+v", rCmd.keys)
		}
		// Valid envelope delivers both command and unmarkText commit.
		if !wCmd.handleDoCommandBySelector(sel("insertNewline:")) || len(rCmd.keys) != 1 || rCmd.keys[0].Key != "enter" {
			t.Errorf("valid doCommandBySelector failed: keys=%+v", rCmd.keys)
		}
		wCmd.handleUnmarkText()
		wantLog(t, rCmd, "valid handleUnmarkText commits once", "imecommit:拼")

		// 10. imeFirstRectForRange and imeCharIndexAtPoint re-verify w.live() && w.imeOwnsTarget(session, targetRev)
		//     after Handler query and before returning to AppKit (D4679).
		hGeom := &darwinReentrantIMEHandler{}
		hGeom.activeSession = 100
		hGeom.doc = &fakeDoc{text: "a😀b", caret: 1}
		wGeom := &window{ready: true, h: hGeom}
		wGeom.setDrawn(&platform.TextInput{Session: 100})
		actual := nsRange{Location: nsNotFound}
		gotRect := wGeom.imeFirstRectForRange(nsRange{Location: nsNotFound}, &actual, func(b platform.Rect) nsRect {
			return nsRect{Origin: nsPoint{X: float64(b.X), Y: float64(b.Y)}, Size: nsSize{W: float64(b.W), H: float64(b.H)}}
		})
		if gotRect.Size.H <= 0 || actual.Location == nsNotFound {
			t.Errorf("live imeFirstRectForRange failed: rect=%+v actual=%+v", gotRect, actual)
		}
		// Switch session inside TextRectFor -> empty rect and actual untouched.
		actual = nsRange{Location: nsNotFound}
		hGeom.onTextRect = func() {
			hGeom.activeSession = 101
			wGeom.setDrawn(&platform.TextInput{Session: 101})
		}
		gotRect = wGeom.imeFirstRectForRange(nsRange{Location: 0, Length: 1}, &actual, func(b platform.Rect) nsRect {
			return nsRect{Size: nsSize{W: 10, H: 10}}
		})
		hGeom.onTextRect = nil
		if gotRect != (nsRect{}) || actual.Location != nsNotFound {
			t.Errorf("stale TextRectFor leaked rect: rect=%+v actual=%+v", gotRect, actual)
		}
		// Close inside toScreen -> empty rect and actual untouched.
		actual = nsRange{Location: nsNotFound}
		gotRect = wGeom.imeFirstRectForRange(nsRange{Location: 0, Length: 1}, &actual, func(b platform.Rect) nsRect {
			wGeom.closed = true
			return nsRect{Size: nsSize{W: 10, H: 10}}
		})
		if gotRect != (nsRect{}) || actual.Location != nsNotFound {
			t.Errorf("closed toScreen leaked rect: rect=%+v actual=%+v", gotRect, actual)
		}

		// imeCharIndexAtPoint live + reentrant session switch inside TextIndexAtFor and toLocal.
		wGeom.closed = false
		hGeom.activeSession = 102
		wGeom.setDrawn(&platform.TextInput{Session: 102})
		if idx := wGeom.imeCharIndexAtPoint(func() (float32, float32) { return 0, 0 }); idx == nsNotFound {
			t.Errorf("live imeCharIndexAtPoint = nsNotFound, want valid index")
		}
		hGeom.onTextIndexAt = func() {
			hGeom.activeSession = 103
			wGeom.setDrawn(&platform.TextInput{Session: 103})
		}
		if idx := wGeom.imeCharIndexAtPoint(func() (float32, float32) { return 0, 0 }); idx != nsNotFound {
			t.Errorf("stale TextIndexAtFor returned %d, want nsNotFound", idx)
		}
		hGeom.onTextIndexAt = nil
		if idx := wGeom.imeCharIndexAtPoint(func() (float32, float32) {
			wGeom.setDrawn(nil)
			return 0, 0
		}); idx != nsNotFound {
			t.Errorf("stale toLocal returned %d, want nsNotFound", idx)
		}

		// 11. imeMouse binds (mouseSession, mouseRev) and rejects stale drags/releases after
		//     session switch, Secure toggle, or rev change (D4679).
		wMouse := &window{ready: true, h: h, view: view}
		h.activeSession = 110
		h.doc = &fakeDoc{text: "a", caret: 1, preedit: "拼", preeditCaret: 3}
		wMouse.setDrawn(&platform.TextInput{Session: 110})
		mouseCalls := 0
		activeICHandleEvent = func(objc.ID) bool {
			mouseCalls++
			return true
		}
		if !wMouse.imeMouse(0, platform.PointerDown) || !wMouse.ime.mouse ||
			wMouse.ime.mouseSession != 110 || wMouse.ime.mouseRev != wMouse.ime.targetRev {
			t.Errorf("PointerDown did not bind mouse ownership: mouse=%v sess=%d rev=%d",
				wMouse.ime.mouse, wMouse.ime.mouseSession, wMouse.ime.mouseRev)
		}
		// Valid drag and release route to inputContext, release clears mouse capture.
		if !wMouse.imeMouse(0, platform.PointerMove) || !wMouse.ime.mouse || mouseCalls != 2 {
			t.Errorf("valid PointerMove failed: mouse=%v calls=%d", wMouse.ime.mouse, mouseCalls)
		}
		if !wMouse.imeMouse(0, platform.PointerUp) || wMouse.ime.mouse || wMouse.ime.mouseSession != 0 || mouseCalls != 3 {
			t.Errorf("valid PointerUp did not clear mouse: mouse=%v sess=%d calls=%d", wMouse.ime.mouse, wMouse.ime.mouseSession, mouseCalls)
		}
		// Stale targetRev rejects drag/release and clears mouse capture without calling inputContext.
		if !wMouse.imeMouse(0, platform.PointerDown) || !wMouse.ime.mouse {
			t.Error("second PointerDown failed")
			return
		}
		wMouse.ime.targetRev++
		callsBefore := mouseCalls
		if wMouse.imeMouse(0, platform.PointerMove) || wMouse.ime.mouse || mouseCalls != callsBefore {
			t.Errorf("stale targetRev PointerMove was not rejected: mouse=%v calls=%d->%d", wMouse.ime.mouse, callsBefore, mouseCalls)
		}
		// Session switch via setDrawn clears mouse capture before subsequent drag/release.
		if !wMouse.imeMouse(0, platform.PointerDown) || !wMouse.ime.mouse {
			t.Error("third PointerDown failed")
			return
		}
		h.activeSession = 111
		wMouse.setDrawn(&platform.TextInput{Session: 111})
		callsBefore = mouseCalls
		if wMouse.ime.mouse || wMouse.imeMouse(0, platform.PointerUp) || mouseCalls != callsBefore {
			t.Errorf("session-switched PointerUp was not rejected: mouse=%v calls=%d->%d", wMouse.ime.mouse, callsBefore, mouseCalls)
		}
		activeICHandleEvent = nil
	})
}
