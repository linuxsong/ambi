package web

import (
	"math"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
)

// TestPlainPrintableKeySharedVectors mirrors host.mjs isPlainPrintableKey
// vectors (test_js_runtime.mjs) so Go translateKey().TextInputCandidate and
// JS bridge-ownership classification stay mathematically identical.
func TestPlainPrintableKeySharedVectors(t *testing.T) {
	at := time.Unix(100, 0)
	cases := []struct {
		name     string
		key      string
		mods     platform.Modifiers
		isMac    bool
		altGraph bool
		wantCand bool
	}{
		{name: "ascii_a", key: "a", wantCand: true},
		{name: "spacebar_alias", key: "Spacebar", wantCand: true},
		{name: "cjk_single_rune", key: "你", wantCand: true},
		{name: "emoji_non_bmp", key: "😀", wantCand: true},
		{name: "mac_option_printable", key: "ß", mods: platform.ModAlt, isMac: true, wantCand: true},
		{name: "non_mac_alt_not_candidate", key: "ß", mods: platform.ModAlt, isMac: false, wantCand: false},
		{name: "altgraph_strips_ctrl_alt", key: "@", mods: platform.ModCtrl | platform.ModAlt, altGraph: true, wantCand: true},
		{name: "ctrl_a_not_candidate", key: "a", mods: platform.ModCtrl, wantCand: false},
		{name: "mac_cmd_a_not_candidate", key: "a", mods: platform.ModCmd, isMac: true, wantCand: false},
		{name: "empty_key", key: "", wantCand: false},
		{name: "named_enter", key: "Enter", wantCand: false},
		{name: "del_control", key: "\x7f", wantCand: false},
		{name: "c1_control", key: "\u0080", wantCand: false},
		{name: "invalid_surrogate_bytes", key: "\xed\xa0\x80", wantCand: false},
		{name: "multi_codepoint_ab", key: "ab", wantCand: false},
		{name: "isolated_modifier", key: "Shift", wantCand: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ev, ok := translateKey(ControlMessage{
				KeyDown:     true,
				Key:         tc.key,
				Mods:        tc.mods,
				KeyIsMac:    tc.isMac,
				KeyAltGraph: tc.altGraph,
			}, at)
			got := ok && ev.TextInputCandidate
			if got != tc.wantCand {
				t.Fatalf("cand=%t (ok=%t ev=%+v), want %t", got, ok, ev, tc.wantCand)
			}
		})
	}
}

func TestSanitizeTextRect(t *testing.T) {
	nan := float32(math.NaN())
	pinf := float32(math.Inf(1))
	ninf := float32(math.Inf(-1))

	// Negative logical coordinates are preserved; non-finite values and negative
	// dimensions are clamped to zero.
	rect, caret := sanitizeTextRect(-12.5, -3, -20, pinf, ninf, -7.25, -4)
	if rect != [4]float32{-12.5, -3, 0, 0} {
		t.Fatalf("rect = %v, want [-12.5 -3 0 0]", rect)
	}
	if caret != [3]float32{0, -7.25, 0} {
		t.Fatalf("caret = %v, want [0 -7.25 0]", caret)
	}
	rect, caret = sanitizeTextRect(nan, 5, 100, 32, 12, 8, 18)
	if rect != [4]float32{0, 5, 100, 32} || caret != [3]float32{12, 8, 18} {
		t.Fatalf("unexpected finite rect=%v caret=%v", rect, caret)
	}
}

func TestUTF16OffsetToUTF8(t *testing.T) {
	s := "a你😀b" // UTF-8: a(1) + 你(3) + 😀(4) + b(1) = 9; UTF-16: 1+1+2+1 = 5
	cases := []struct {
		u16  uint32
		want int
	}{
		{0, 0},
		{1, 1},
		{2, 4},
		{3, 4}, // mid surrogate pair clamps downward to emoji start
		{4, 8},
		{5, 9},
		{99, 9},
	}
	for _, tc := range cases {
		if got := utf16OffsetToUTF8(s, tc.u16); got != tc.want {
			t.Fatalf("utf16OffsetToUTF8(%q, %d) = %d, want %d", s, tc.u16, got, tc.want)
		}
	}
	if got := utf16OffsetToUTF8("", 5); got != 0 {
		t.Fatalf("empty string offset = %d, want 0", got)
	}
}

func TestSanitizeCommitText(t *testing.T) {
	cases := []struct {
		name      string
		in        string
		multiline bool
		want      string
	}{
		{name: "clean_single_line", in: "hello 你好", multiline: false, want: "hello 你好"},
		{name: "clean_multiline", in: "a\nb", multiline: true, want: "a\nb"},
		{name: "crlf_cr_lf_multiline", in: "a\r\nb\rc\nd", multiline: true, want: "a\nb\nc\nd"},
		{name: "crlf_cr_lf_single", in: "a\r\nb\rc\nd", multiline: false, want: "abcd"},
		{name: "strips_c0_del_c1", in: "A\x00\x07\x08\x1b\x7f\u0080\u009fB", multiline: false, want: "AB"},
		{name: "strips_tab_keeps_lf_multiline", in: "A\t\n\x7fB", multiline: true, want: "A\nB"},
		{name: "only_controls_becomes_empty", in: "\x00\r\n\x7f", multiline: false, want: ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := sanitizeCommitText(tc.in, tc.multiline); got != tc.want {
				t.Fatalf("sanitizeCommitText(%q, %t) = %q, want %q", tc.in, tc.multiline, got, tc.want)
			}
		})
	}
}

func TestSuppressedKeyRingBoundaries(t *testing.T) {
	var st webTextState
	st.recordSuppressedKey(0)
	if st.consumeSuppressedKey(0) {
		t.Fatal("seq 0 must never be recorded or consumed")
	}
	// Fill all 8 slots.
	for i := uint16(1); i <= 8; i++ {
		st.recordSuppressedKey(i)
	}
	// Duplicate record must not consume an extra slot or advance writeIdx.
	st.recordSuppressedKey(3)
	if st.suppressedWriteIdx != 0 {
		t.Fatalf("duplicate changed writeIdx to %d", st.suppressedWriteIdx)
	}
	// 9th distinct key overwrites slot 0 (seq 1).
	st.recordSuppressedKey(9)
	if st.consumeSuppressedKey(1) {
		t.Fatal("slot 0 (seq 1) should have been overwritten by seq 9")
	}
	if !st.consumeSuppressedKey(9) {
		t.Fatal("seq 9 should be present and consumed")
	}
	if st.consumeSuppressedKey(9) {
		t.Fatal("seq 9 must only be consumed once")
	}
	// Freed slot is reused before overwriting remaining slots.
	st.recordSuppressedKey(10)
	if st.suppressedKeySeqs[0] != 10 {
		t.Fatalf("expected reused slot 0 = 10, got %v", st.suppressedKeySeqs)
	}
	st.clearSuppressedKeys()
	if st.consumeSuppressedKey(2) || st.consumeSuppressedKey(10) {
		t.Fatal("clearSuppressedKeys left stale entries")
	}
}

func TestWebTextStateTransitions(t *testing.T) {
	var st webTextState

	// Clearing undeclared state is a no-op with zero wire emission.
	res := st.setDeclared(nil)
	if res.metaChanged || res.prevSession != 0 {
		t.Fatalf("undeclared nil setDeclared res=%+v", res)
	}
	if _, _, _, shouldSend := st.applyTransition(true, false); shouldSend {
		t.Fatal("undeclared applyTransition must not send")
	}

	// Non-secure TextInput with Session == 0 never falls back to ID (D4676).
	res = st.setDeclared(&platform.TextInput{ID: "named-no-session", X: 1, Y: 2, W: 100, H: 24})
	if res.metaChanged || st.declared || st.session != 0 {
		t.Fatalf("Session==0 non-secure input wrongly activated: res=%+v decl=%t sess=%d", res, st.declared, st.session)
	}

	// CaretH <= 0 falls back to field rect (X, Y, W, H) with caretH=0.
	res = st.setDeclared(&platform.TextInput{
		Session: 1,
		ID:      "f1",
		X:       -10,
		Y:       20,
		W:       120,
		H:       30,
		CaretX:  99,
		CaretY:  88,
		CaretH:  0,
		Text:    "secret-not-retained",
	})
	if res.metaChanged || res.prevSession != 0 {
		t.Fatalf("initial declare unexpected res=%+v", res)
	}
	changed, _, snap, shouldSend := st.applyTransition(true, res.metaChanged)
	if !changed || !shouldSend || !snap.active || snap.sessionGen != 1 ||
		snap.caretX != -10 || snap.caretY != 20 || snap.caretH != 0 || snap.w != 120 || snap.h != 30 {
		t.Fatalf("unexpected initial snap: changed=%t send=%t snap=%+v", changed, shouldSend, snap)
	}

	// Losing focus/visibility (active=false) keeps declared state, deactivates, and auto-revives on active=true.
	st.composing = true
	changed, prevComp, snap, shouldSend := st.applyTransition(false, false)
	if !changed || !prevComp || !shouldSend || snap.active || st.mode != textModeOff || !st.declared || st.composing {
		t.Fatalf("deactivate transition failed: changed=%t prevComp=%t send=%t mode=%d decl=%t snap=%+v",
			changed, prevComp, shouldSend, st.mode, st.declared, snap)
	}
	changed, _, snap, shouldSend = st.applyTransition(true, false)
	if !changed || !shouldSend || !snap.active || st.mode != textModeIME || snap.sessionGen != 3 {
		t.Fatalf("revive transition failed: changed=%t send=%t mode=%d snap=%+v", changed, shouldSend, st.mode, snap)
	}

	// Identical update suppresses duplicate send and does not change sessionGen.
	res = st.setDeclared(&platform.TextInput{Session: 1, ID: "f1", X: -10, Y: 20, W: 120, H: 30})
	changed, _, _, shouldSend = st.applyTransition(true, res.metaChanged)
	if changed || shouldSend {
		t.Fatalf("identical update should not change or send: changed=%t send=%t", changed, shouldSend)
	}

	// Defensive fallback for an unlawful in-place Multiline flip under the same
	// Session (Multiline is immutable per non-zero Session per D4679): Web
	// silently rotates sessionGen and clears composing + ring.
	st.composing = true
	st.recordSuppressedKey(5)
	res = st.setDeclared(&platform.TextInput{Session: 1, ID: "f1", X: -10, Y: 20, W: 120, H: 30, Multiline: true})
	changed, prevComp, snap, shouldSend = st.applyTransition(true, res.metaChanged)
	if !changed || !prevComp || !shouldSend || snap.sessionGen != 4 || !snap.multiline || st.composing || st.consumeSuppressedKey(5) {
		t.Fatalf("defensive in-place Multiline fallback failed: changed=%t prevComp=%t send=%t snap=%+v", changed, prevComp, shouldSend, snap)
	}

	// Switching to Secure returns prevSession, sends a single deactivate packet, and never emits coordinates.
	res = st.setDeclared(&platform.TextInput{ID: "pw", X: 1, Y: 2, W: 3, H: 4, Secure: true})
	if !res.metaChanged || res.prevSession != 1 || st.session != 0 {
		t.Fatalf("secure switch unexpected res=%+v sess=%d", res, st.session)
	}
	changed, _, snap, shouldSend = st.applyTransition(true, res.metaChanged)
	if !changed || !shouldSend || snap.active || st.mode != textModeSecure || snap.sessionGen != 5 || snap.w != 0 {
		t.Fatalf("secure transition failed: changed=%t send=%t mode=%d snap=%+v", changed, shouldSend, st.mode, snap)
	}
	// Updating coordinates on Secure emits zero wire packets.
	res = st.setDeclared(&platform.TextInput{ID: "pw", X: 50, Y: 60, W: 70, H: 80, Secure: true})
	_, _, _, shouldSend = st.applyTransition(true, res.metaChanged)
	if shouldSend {
		t.Fatal("Secure coordinate update must emit zero wire packets")
	}

	// Direct Secure declaration from Off emits zero wire packets; clearing it resets declared state cleanly.
	var sec webTextState
	res = sec.setDeclared(&platform.TextInput{ID: "pw0", X: 1, Y: 2, W: 3, H: 4, Secure: true})
	_, _, _, shouldSend = sec.applyTransition(true, res.metaChanged)
	if shouldSend || sec.mode != textModeSecure {
		t.Fatalf("fresh Secure field must emit zero packets: send=%t mode=%d", shouldSend, sec.mode)
	}
	res = sec.setDeclared(nil)
	if res.metaChanged || res.prevSession != 0 || sec.declared || sec.fieldID != "" || sec.secure {
		t.Fatalf("clearing declared Secure field failed: res=%+v decl=%t sec=%t", res, sec.declared, sec.secure)
	}

	// Direct fail-closed guard in desiredMode when declared without a non-zero Session.
	zeroSess := webTextState{declared: true, fieldID: "ax-only", session: 0}
	if got := zeroSess.desiredMode(true); got != textModeOff {
		t.Fatalf("desiredMode with declared=true session=0 = %d, want textModeOff", got)
	}

	// Overflow guard at maxSafeJSInt fails closed to textModeOff.
	var ov webTextState
	ov.sessionGen = maxSafeJSInt
	ov.setDeclared(&platform.TextInput{Session: 2, ID: "ov", X: 0, Y: 0, W: 10, H: 10})
	changed, _, snap, shouldSend = ov.applyTransition(true, false)
	if !changed || ov.mode != textModeOff || snap.active || shouldSend {
		t.Fatalf("maxSafeJSInt overflow did not fail closed: changed=%t mode=%d send=%t snap=%+v", changed, ov.mode, shouldSend, snap)
	}

	// Pure planning: identical base snapshot suppresses send without calling peekLink;
	// linkOverflow populates (0, maxSafeJSInt) and returns linkOverflow=true.
	var lp webTextState
	lp.setDeclared(&platform.TextInput{Session: 3, ID: "f1", X: 1, Y: 2, W: 30, H: 20})
	peekCalls := 0
	_, _, snap, shouldSend, linkOv := lp.applyTransitionWithLink(true, false, func(wantMode webTextMode) (uint32, uint64, bool) {
		peekCalls++
		if wantMode != textModeIME {
			t.Fatalf("want textModeIME, got %d", wantMode)
		}
		return 7, 1, false
	}, false)
	if !shouldSend || linkOv || peekCalls != 1 || snap.textBridgeNodeID != 7 || snap.textBridgeLinkSeq != 1 {
		t.Fatalf("initial link peek mismatch: send=%t ov=%t calls=%d snap=%+v", shouldSend, linkOv, peekCalls, snap)
	}
	_, _, _, shouldSend, _ = lp.applyTransitionWithLink(true, false, func(webTextMode) (uint32, uint64, bool) {
		peekCalls++
		return 9, 2, false
	}, false)
	if shouldSend || peekCalls != 1 {
		t.Fatalf("sameBaseTextWireSnap must short-circuit without peeking link: send=%t calls=%d", shouldSend, peekCalls)
	}
	lp.setDeclared(&platform.TextInput{Session: 3, ID: "f1", X: 5, Y: 6, W: 30, H: 20})
	_, _, snap, shouldSend, linkOv = lp.applyTransitionWithLink(true, false, func(webTextMode) (uint32, uint64, bool) {
		return 9, maxSafeJSInt, true
	}, false)
	if !shouldSend || !linkOv || snap.textBridgeNodeID != 0 || snap.textBridgeLinkSeq != maxSafeJSInt {
		t.Fatalf("link overflow snap mismatch: send=%t ov=%t snap=%+v", shouldSend, linkOv, snap)
	}
}

func TestWebTextStateForceSend(t *testing.T) {
	cases := []struct {
		name          string
		input         *platform.TextInput
		active        bool
		wantMode      webTextMode
		wantSend      bool
		wantGen       uint64
		wantPeekCalls int
		wantNodeID    uint32
		wantLinkSeq   uint64
	}{
		{
			name:          "ime_resends_without_gen_bump",
			input:         &platform.TextInput{Session: 1, ID: "tf", X: 1, Y: 2, W: 100, H: 24, CaretX: 3, CaretY: 4, CaretH: 18},
			active:        true,
			wantMode:      textModeIME,
			wantSend:      true,
			wantGen:       1,
			wantPeekCalls: 1,
			wantNodeID:    12,
			wantLinkSeq:   7,
		},
		{
			name:          "off_stays_silent",
			input:         &platform.TextInput{Session: 1, ID: "tf", X: 1, Y: 2, W: 100, H: 24},
			active:        false,
			wantMode:      textModeOff,
			wantSend:      false,
			wantGen:       0,
			wantPeekCalls: 0,
		},
		{
			name:          "secure_stays_silent",
			input:         &platform.TextInput{ID: "pw", X: 1, Y: 2, W: 100, H: 24, Secure: true},
			active:        true,
			wantMode:      textModeSecure,
			wantSend:      false,
			wantGen:       1,
			wantPeekCalls: 0,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var st webTextState
			st.setDeclared(tc.input)
			st.applyTransitionWithLink(tc.active, false, func(webTextMode) (uint32, uint64, bool) {
				return 5, 2, false
			}, false)
			peekCalls := 0
			sessionChanged, _, snap, shouldSend, linkOv := st.applyTransitionWithLink(tc.active, false, func(wantMode webTextMode) (uint32, uint64, bool) {
				peekCalls++
				if wantMode != textModeIME {
					t.Fatalf("unexpected peekLink mode=%d", wantMode)
				}
				return 12, 7, false
			}, true)
			if sessionChanged || linkOv {
				t.Fatalf("forceSend unexpected sessionChanged=%t linkOv=%t", sessionChanged, linkOv)
			}
			if st.mode != tc.wantMode || shouldSend != tc.wantSend || st.sessionGen != tc.wantGen ||
				peekCalls != tc.wantPeekCalls || snap.textBridgeNodeID != tc.wantNodeID || snap.textBridgeLinkSeq != tc.wantLinkSeq {
				t.Fatalf("got mode=%d send=%t gen=%d peeks=%d node=%d link=%d, want mode=%d send=%t gen=%d peeks=%d node=%d link=%d",
					st.mode, shouldSend, st.sessionGen, peekCalls, snap.textBridgeNodeID, snap.textBridgeLinkSeq,
					tc.wantMode, tc.wantSend, tc.wantGen, tc.wantPeekCalls, tc.wantNodeID, tc.wantLinkSeq)
			}
		})
	}
}

func TestWebTextStateSessionAndAXLinkSemantics(t *testing.T) {
	var st webTextState

	// 1. Activate anonymous field (Session=10, ID="").
	res := st.setDeclared(&platform.TextInput{Session: 10, ID: "", X: 1, Y: 2, W: 100, H: 24})
	changed, _, snap, shouldSend := st.applyTransition(true, res.metaChanged)
	if res.metaChanged || res.axLinkDirty || !changed || !shouldSend || snap.sessionGen != 1 {
		t.Fatalf("initial anonymous session failed: res=%+v chg=%t send=%t snap=%+v", res, changed, shouldSend, snap)
	}

	// 2. Selection/text-only update (SelStart/SelEnd/TextRev/Text change, same Session)
	//    must NOT bump sessionGen or rebuild the soft keyboard session.
	st.composing = true
	res = st.setDeclared(&platform.TextInput{
		Session: 10, ID: "", X: 1, Y: 2, W: 100, H: 24,
		Text: "abc", TextRev: 2, SelStart: 1, SelEnd: 3, ChangeCause: platform.TextChangeExternal,
	})
	changed, _, snap, shouldSend = st.applyTransition(true, res.metaChanged)
	if res.metaChanged || res.axLinkDirty || changed || shouldSend || snap.sessionGen != 1 || !st.composing {
		t.Fatalf("selection-only update disturbed session: res=%+v chg=%t send=%t gen=%d comp=%t",
			res, changed, shouldSend, snap.sessionGen, st.composing)
	}

	// 3. Attaching or changing AX ID within the same Session sets axLinkDirty (forceSend)
	//    without rotating sessionGen or dropping composition (D4676).
	res = st.setDeclared(&platform.TextInput{
		Session: 10, ID: "ax-10", X: 1, Y: 2, W: 100, H: 24,
	})
	changed, _, snap, shouldSend, _ = st.applyTransitionWithLink(true, res.metaChanged, func(webTextMode) (uint32, uint64, bool) {
		return 42, 3, false
	}, res.axLinkDirty)
	if res.metaChanged || !res.axLinkDirty ||
		changed || !shouldSend || snap.sessionGen != 1 || snap.textBridgeNodeID != 42 || !st.composing {
		t.Fatalf("AX ID attach within same Session failed: res=%+v chg=%t send=%t snap=%+v comp=%t",
			res, changed, shouldSend, snap, st.composing)
	}

	// 4. Switching Session (10 -> 11) rotates sessionGen and clears composing silently.
	res = st.setDeclared(&platform.TextInput{
		Session: 11, ID: "", X: 1, Y: 2, W: 100, H: 24,
	})
	changed, prevComp, snap, shouldSend := st.applyTransition(true, res.metaChanged)
	if !res.metaChanged || res.prevSession != 10 ||
		!changed || !prevComp || !shouldSend || snap.sessionGen != 2 || st.composing {
		t.Fatalf("Session switch failed: res=%+v chg=%t prevComp=%t send=%t snap=%+v",
			res, changed, prevComp, shouldSend, snap)
	}

	// 5. Explicitly zeroing Session (Session == 0, non-empty ID) retires IME mode.
	st.composing = true
	res = st.setDeclared(&platform.TextInput{Session: 0, ID: "ax-still-named", X: 1, Y: 2, W: 100, H: 24})
	changed, prevComp, snap, shouldSend = st.applyTransition(true, res.metaChanged)
	if !res.metaChanged || res.prevSession != 11 || !changed || !prevComp || !shouldSend || snap.active || st.mode != textModeOff {
		t.Fatalf("Session==0 retirement failed: res=%+v chg=%t prevComp=%t send=%t mode=%d snap=%+v",
			res, changed, prevComp, shouldSend, st.mode, snap)
	}
}

func TestWebTextPlanTransitionInvalidatedLastSent(t *testing.T) {
	var st webTextState
	s0 := &platform.TextInput{Session: 1, X: 10, Y: 20, W: 100, H: 24}
	res := st.setDeclared(s0)
	_, _, snap0, shouldSend, _ := st.planTransitionWithLink(true, res.metaChanged, nil, false)
	if !shouldSend || !snap0.active || st.lastSentValid {
		t.Fatalf("planTransitionWithLink must not commit lastSentValid: send=%v snap=%+v valid=%v", shouldSend, snap0, st.lastSentValid)
	}
	st.commitLastSent(snap0)

	// Identical update deduplicates when lastSentValid is true.
	res = st.setDeclared(s0)
	_, _, _, shouldSend, _ = st.planTransitionWithLink(true, res.metaChanged, nil, false)
	if shouldSend {
		t.Fatal("valid lastSentSnap should deduplicate identical S0")
	}

	// Invalidating before host side effect removes dedup blindspot for both IME restore and Off deactivate.
	st.invalidateLastSent()
	_, _, snapRestore, shouldSend, _ := st.planTransitionWithLink(true, false, nil, false)
	if !shouldSend || !snapRestore.active || snapRestore.x != 10 {
		t.Fatalf("invalidated lastSent must resend S0: send=%v snap=%+v", shouldSend, snapRestore)
	}

	// When hostEverSent is true and lastSentValid is false, Off transition must not early-return false.
	st.commitLastSent(webTextWireSnap{active: false, sessionGen: 1})
	st.invalidateLastSent()
	_, _, snapOff, shouldSend, _ := st.planTransitionWithLink(false, false, nil, false)
	if !shouldSend || snapOff.active {
		t.Fatalf("invalidated non-IME transition must send deactivate: send=%v snap=%+v", shouldSend, snapOff)
	}
}
