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

func (firstRectHandler) TextRectRange(start, end int) (platform.Rect, int, int, bool) {
	return platform.Rect{W: 20}, start, start + len("😀"), start == len("中") && end == len("中😀\nx")
}

func TestFirstTextRectActualUTF16Range(t *testing.T) {
	box, actual, ok := firstTextRect(firstRectHandler{}, "中😀\nx", nsRange{Location: 1, Length: 4})
	if !ok || box.W != 20 || actual != (nsRange{Location: 1, Length: 2}) {
		t.Fatalf("first rect = %+v, actual = %+v, ok = %v", box, actual, ok)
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

type darwinSessionOnlyHandler struct {
	recorder
	activeKey uint64
}

func (h *darwinSessionOnlyHandler) TextInputSessionActive(fieldKey uint64) bool {
	return h.activeKey == fieldKey
}

type darwinFocusOnlyHandler struct {
	recorder
	focusedID string
}

func (h *darwinFocusOnlyHandler) TextInputFocused(id string) bool {
	return h.focusedID == id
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
			want:     platform.PreeditEvent{},
		},
		{
			name:     "nsnotfound_hides_caret",
			text:     "你好",
			selected: nsRange{Location: nsNotFound, Length: 0},
			want:     platform.PreeditEvent{Text: "你好", HasSelection: false},
		},
		{
			name:     "caret_only_surrogate_does_not_expand",
			text:     "😀x",
			selected: nsRange{Location: 1, Length: 0},
			want:     platform.PreeditEvent{Text: "😀x", SelStart: 0, SelEnd: 0, HasSelection: true},
		},
		{
			name:     "selection_range_preserves_length_utf8",
			text:     "a你好b",
			selected: nsRange{Location: 1, Length: 2},
			want:     platform.PreeditEvent{Text: "a你好b", SelStart: 1, SelEnd: 7, HasSelection: true},
		},
		{
			name:     "selection_range_surrogate_widens_end",
			text:     "a😀b",
			selected: nsRange{Location: 1, Length: 1},
			want:     platform.PreeditEvent{Text: "a😀b", SelStart: 1, SelEnd: 5, HasSelection: true},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := darwinPreeditEvent(tc.text, tc.selected); !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("darwinPreeditEvent(%q, %+v) = %+v, want %+v", tc.text, tc.selected, got, tc.want)
			}
		})
	}
}

type darwinZeroMarkHandler struct {
	recorder
	state platform.TextState
}

func (h *darwinZeroMarkHandler) TextState() (platform.TextState, bool) {
	return h.state, true
}

func TestDarwinAtomicIMECommitAndCompositionController(t *testing.T) {
	// Compile-time assertion for platform.CompositionController (D4672).
	var ctrl platform.CompositionController = (*window)(nil)
	if ctrl != (*window)(nil) {
		t.Fatal("unexpected nil interface assertion")
	}

	doc := &fakeDoc{text: "a😀b", caret: len("a😀b")}
	rec := &recorder{doc: doc}
	w := &window{ready: true, h: rec, ime: imeState{drawn: true, fieldKey: 1}}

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

	// 4. Plain typing without composition or replacementRange keeps Handler.Text.
	w.imeInsertText("!", noRange)
	wantLog(t, rec, "plain typing", "text:!")
	if doc.text != "aZ!b世界" {
		t.Fatalf("after plain text: doc=%q", doc.text)
	}

	// 5. Empty insertText while composing cancels via PreeditEvent{} (not empty IMECommit, P2-1).
	w.imeSetMarkedText("取消", nsRange{Location: 2}, noRange)
	wantLog(t, rec, "preedit before empty insertText cancel", "preedit:取消@6")
	w.imeInsertText("", noRange)
	wantLog(t, rec, "empty insertText cancel uses Preedit", "preedit:@0")
	if composing(doc.state()) {
		t.Fatalf("after empty insertText cancel: state=%+v", doc.state())
	}

	// 6. Zero-length marked range in commitComposition cancels via PreeditEvent{} (P2-1).
	zm := &darwinZeroMarkHandler{
		state: platform.TextState{Text: "abc", SelStart: 1, SelEnd: 1, MarkStart: 1, MarkEnd: 1},
	}
	wZero := &window{ready: true, h: zm, ime: imeState{drawn: true, fieldKey: 2}}
	if !wZero.commitComposition() {
		t.Fatal("commitComposition with zero-length mark returned false")
	}
	wantLog(t, &zm.recorder, "zero-length commitComposition uses Preedit", "preedit:@0")

	// 7. Exported CommitComposition commits active composition atomically via IMECommit.
	w.imeSetMarkedText("拼", nsRange{Location: 1}, noRange)
	wantLog(t, rec, "preedit before CommitComposition", "preedit:拼@3")
	if err := loadRuntime(); err != nil {
		t.Fatal(err)
	}
	onAnyMain(t, func() {
		w.CommitComposition()
		// Closed window is a safe no-op.
		w.closed = true
		w.CommitComposition()
	})
	wantLog(t, rec, "CommitComposition atomic", "imecommit:拼")
	if doc.text != "aZ!拼b世界" || composing(doc.state()) {
		t.Fatalf("after CommitComposition: doc=%q state=%+v", doc.text, doc.state())
	}
}

func TestDarwinSessionFieldKeyResetSeqAndFrameChecks(t *testing.T) {
	// Discard predicate covers anonymous FieldKey switching, CompositionResetSeq, and no-op selection moves.
	anon1 := &platform.TextInput{FieldKey: 10, ID: "", SelStart: 0, SelEnd: 0, CompositionResetSeq: 0}
	anon1Sel := &platform.TextInput{FieldKey: 10, ID: "", SelStart: 2, SelEnd: 4, CompositionResetSeq: 0}
	anon1AX := &platform.TextInput{FieldKey: 10, ID: "ax-10", SelStart: 2, SelEnd: 4, CompositionResetSeq: 0}
	anon1Reset := &platform.TextInput{FieldKey: 10, ID: "", SelStart: 2, SelEnd: 4, CompositionResetSeq: 1}
	anon2 := &platform.TextInput{FieldKey: 11, ID: "", SelStart: 0, SelEnd: 0, CompositionResetSeq: 0}

	s1 := platform.TextInputSessionOf(anon1)
	if darwinSessionShouldDiscard(false, platform.TextInputSession{}, 0, anon1) {
		t.Fatal("undrawn initial focus should not discard")
	}
	if darwinSessionShouldDiscard(true, s1, 0, anon1Sel) {
		t.Fatal("selection-only update within same FieldKey must not discard")
	}
	if darwinSessionShouldDiscard(true, s1, 0, anon1AX) {
		t.Fatal("adding AX ID to same FieldKey must not discard")
	}
	if !darwinSessionShouldDiscard(true, s1, 0, anon1Reset) {
		t.Fatal("CompositionResetSeq bump within same FieldKey must discard")
	}
	if !darwinSessionShouldDiscard(true, s1, 0, anon2) {
		t.Fatal("switching anonymous FieldKey must discard")
	}
	if !darwinSessionShouldDiscard(true, s1, 0, nil) {
		t.Fatal("clearing TextInput to nil must discard")
	}

	// setDrawn updates session, resetSeq, and keeps anonymous fields working cleanly without view.
	w := &window{ready: true, h: &recorder{}}
	if toggled, applied := w.setDrawn(anon1); !toggled || !applied || w.ime.session() != s1 || w.ime.resetSeq != 0 {
		t.Fatalf("initial setDrawn mismatch: toggled=%v applied=%v ime=%+v", toggled, applied, w.ime)
	}
	if toggled, applied := w.setDrawn(anon1Reset); toggled || !applied || w.ime.session() != s1 || w.ime.resetSeq != 1 {
		t.Fatalf("resetSeq setDrawn mismatch: toggled=%v applied=%v ime=%+v", toggled, applied, w.ime)
	}
	if toggled, applied := w.setDrawn(nil); !toggled || !applied || w.ime.drawn || w.ime.session().Active() {
		t.Fatalf("nil setDrawn mismatch: toggled=%v applied=%v ime=%+v", toggled, applied, w.ime)
	}

	// Frame-intervening check prefers TextInputSessionHandler when FieldKey != 0.
	sh := &darwinSessionOnlyHandler{activeKey: 10}
	sh.doc = &fakeDoc{text: "ok", caret: 2}
	wSess := &window{ready: true, h: sh}
	wSess.setDrawn(anon1)
	if _, ok := wSess.textState(); !ok {
		t.Fatal("active FieldKey session should return TextState")
	}
	sh.activeKey = 99
	if _, ok := wSess.textState(); ok {
		t.Fatal("inactive FieldKey session must reject TextState")
	}

	// Fallback to TextInputFocusHandler for legacy ID-only callers.
	fh := &darwinFocusOnlyHandler{focusedID: "legacy"}
	fh.doc = &fakeDoc{text: "ok", caret: 2}
	wLegacy := &window{ready: true, h: fh}
	wLegacy.setDrawn(&platform.TextInput{ID: "legacy"})
	if _, ok := wLegacy.textState(); !ok {
		t.Fatal("focused legacy ID should return TextState")
	}
	fh.focusedID = "other"
	if _, ok := wLegacy.textState(); ok {
		t.Fatal("unfocused legacy ID must reject TextState")
	}
}

type darwinReentrantIMEHandler struct {
	recorder
	activeKey       uint64
	onSessionActive func(uint64) bool
	onTextState     func()
	onSelectText    func()
	onIMECommit     func(platform.IMECommitEvent)
}

func (h *darwinReentrantIMEHandler) TextInputSessionActive(key uint64) bool {
	if h.onSessionActive != nil {
		return h.onSessionActive(key)
	}
	return h.activeKey == key
}

func (h *darwinReentrantIMEHandler) TextState() (platform.TextState, bool) {
	if h.onTextState != nil {
		h.onTextState()
	}
	return h.recorder.TextState()
}

func (h *darwinReentrantIMEHandler) SelectText(start, end int) {
	h.recorder.SelectText(start, end)
	if h.onSelectText != nil {
		h.onSelectText()
	}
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
					Fn:  func(objc.ID, objc.SEL) {},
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
		defer func() { activeICObj = 0; activeICDiscard = nil }()
		view := send(objc.ID(viewCls), "new")
		defer send(view, "release")

		// 1. textState rejects reentrant close or session switch inside CheckTextInputSession or TextState.
		h := &darwinReentrantIMEHandler{activeKey: 1}
		h.doc = &fakeDoc{text: "abc", caret: 3}
		w := &window{ready: true, h: h, view: view}
		w.setDrawn(&platform.TextInput{FieldKey: 1})
		h.onSessionActive = func(uint64) bool {
			w.setDrawn(&platform.TextInput{FieldKey: 2})
			return true
		}
		if _, ok := w.textState(); ok {
			t.Error("textState succeeded after reentrant setDrawn inside TextInputSessionActive")
		}
		h.onSessionActive = nil
		h.activeKey = 2
		h.onTextState = func() { w.closed = true }
		if _, ok := w.textState(); ok {
			t.Error("textState succeeded after reentrant close inside TextState")
		}
		h.onTextState = nil

		// 2. imeSetMarkedText aborts Preedit when SelectText reentrantly switches session.
		w = &window{ready: true, h: h, view: view}
		h.activeKey = 1
		h.doc = &fakeDoc{text: "abc", caret: 3}
		w.setDrawn(&platform.TextInput{FieldKey: 1})
		h.takeLog()
		h.onSelectText = func() {
			w.setDrawn(&platform.TextInput{FieldKey: 2})
		}
		w.imeSetMarkedText("ni", nsRange{Location: 2}, nsRange{Location: 0, Length: 1})
		h.onSelectText = nil
		wantLog(t, &h.recorder, "reentrant SelectText aborts Preedit", "select:0-1")

		// 3. Recursive CommitComposition commits once; normal CommitComposition with w.view != 0 runs withPool + discardInput.
		discards := 0
		var sawMuted bool
		activeICDiscard = func() {
			discards++
			sawMuted = w.ime.muted
		}
		w = &window{ready: true, h: h, view: view}
		h.activeKey = 10
		h.doc = &fakeDoc{text: "a", caret: 1, preedit: "拼", preeditCaret: 3}
		w.setDrawn(&platform.TextInput{FieldKey: 10})
		h.takeLog()
		reenteredCommit := false
		h.onIMECommit = func(platform.IMECommitEvent) {
			if !reenteredCommit {
				reenteredCommit = true
				w.CommitComposition()
			}
		}
		w.CommitComposition()
		h.onIMECommit = nil
		wantLog(t, &h.recorder, "recursive CommitComposition single delivery", "imecommit:拼")
		if discards != 1 || !sawMuted || w.ime.muted {
			t.Errorf("CommitComposition discard state: discards=%d sawMuted=%v postMuted=%v", discards, sawMuted, w.ime.muted)
		}

		// 4. endComposition skips discardInput when IMECommit reentrantly switches session.
		discards = 0
		activeICDiscard = func() { discards++ }
		w = &window{ready: true, h: h, view: view}
		h.activeKey = 20
		h.doc = &fakeDoc{text: "a", caret: 1, preedit: "词", preeditCaret: 3}
		w.setDrawn(&platform.TextInput{FieldKey: 20})
		h.takeLog()
		h.onIMECommit = func(platform.IMECommitEvent) {
			// Reentrant switch into FieldKey 21 triggers its own discard during setDrawn (1);
			// endComposition must NOT fire a second discard against FieldKey 21 after returning.
			w.setDrawn(&platform.TextInput{FieldKey: 21})
		}
		w.endComposition()
		h.onIMECommit = nil
		if discards != 1 || w.ime.fieldKey != 21 {
			t.Errorf("endComposition discarded new session: discards=%d fieldKey=%d", discards, w.ime.fieldKey)
		}

		// 5. setDrawn aborts stale writeback when discardInput reentrantly invokes setDrawn.
		w = &window{ready: true, h: h, view: view}
		w.setDrawn(&platform.TextInput{FieldKey: 30})
		reenteredSet := false
		activeICDiscard = func() {
			if !reenteredSet {
				reenteredSet = true
				w.setDrawn(&platform.TextInput{FieldKey: 32})
			}
		}
		toggled, applied := w.setDrawn(&platform.TextInput{FieldKey: 31})
		if toggled || applied || w.ime.fieldKey != 32 {
			t.Errorf("reentrant setDrawn clobbered: toggled=%v applied=%v fieldKey=%d", toggled, applied, w.ime.fieldKey)
		}

		// 6. CommitComposition/endComposition still calls discardInput once when
		//    IMECommit synchronously refreshes same-session TextInput metadata (P1-1).
		discards = 0
		activeICDiscard = func() { discards++ }
		w = &window{ready: true, h: h, view: view}
		h.activeKey = 40
		h.doc = &fakeDoc{text: "a", caret: 1, preedit: "词", preeditCaret: 3}
		w.setDrawn(&platform.TextInput{FieldKey: 40, CaretX: 10, CaretY: 10, CaretH: 16})
		h.takeLog()
		h.onIMECommit = func(platform.IMECommitEvent) {
			w.setDrawn(&platform.TextInput{FieldKey: 40, SelStart: 4, SelEnd: 4, CaretX: 30, CaretY: 10, CaretH: 16})
		}
		w.CommitComposition()
		h.onIMECommit = nil
		wantLog(t, &h.recorder, "same-session refresh during CommitComposition", "imecommit:词")
		if discards != 1 {
			t.Errorf("same-session setDrawn inside CommitComposition skipped discardInput: discards=%d, want 1", discards)
		}

		// 7. imeSetMarkedText still delivers Preedit when SelectText synchronously
		//    refreshes same-session TextInput metadata (P1-1).
		w = &window{ready: true, h: h, view: view}
		h.activeKey = 50
		h.doc = &fakeDoc{text: "abc", caret: 3}
		w.setDrawn(&platform.TextInput{FieldKey: 50, CaretX: 10, CaretY: 10, CaretH: 16})
		h.takeLog()
		h.onSelectText = func() {
			w.setDrawn(&platform.TextInput{FieldKey: 50, SelStart: 0, SelEnd: 1, CaretX: 20, CaretY: 10, CaretH: 16})
		}
		w.imeSetMarkedText("ni", nsRange{Location: 2}, nsRange{Location: 0, Length: 1})
		h.onSelectText = nil
		wantLog(t, &h.recorder, "same-session refresh during imeSetMarkedText delivers Preedit", "select:0-1", "preedit:ni@2")
	})
}
