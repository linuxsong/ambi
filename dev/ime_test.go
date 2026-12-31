package dev_test

import (
	"testing"

	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/dev"
)

func TestHeadlessIMEDriverAndRedactedState(t *testing.T) {
	// Safe no-ops on nil Headless handle.
	var nilH *dev.Headless
	nilH.SendPreedit("a", 1)
	nilH.SendPreeditWithClauses("a", 0, 1, []dev.IMEClause{{Start: 0, End: 1, Style: dev.IMEClauseSelected}})
	nilH.SendIMECommit(dev.IMECommit{Session: 1, Text: "a"})
	nilH.ReplaceText(0, 0, "x")
	nilH.SelectText(0, 0)
	nilH.SetCommitCompositionOnBlur(false)
	nilH.SetIMECaptureHook(nil, nil)
	if st, ok := nilH.IMEState(); ok || st.MarkStart != -1 || st.MarkEnd != -1 || st.Session != 0 {
		t.Fatalf("nil IMEState = (%+v, %v)", st, ok)
	}
	if nilH.QueryTextInputFocused("ed") {
		t.Fatal("nil QueryTextInputFocused must be false")
	}
	if _, ok := nilH.QueryTextRect(0, 1); ok {
		t.Fatal("nil QueryTextRect must be false")
	}
	if _, _, _, ok := nilH.QueryTextRectRange(0, 1); ok {
		t.Fatal("nil QueryTextRectRange must be false")
	}
	if idx := nilH.QueryTextIndexAt(0, 0); idx != -1 {
		t.Fatalf("nil QueryTextIndexAt = %d, want -1", idx)
	}
	if _, ok := nilH.IMEAnchorRect(); ok {
		t.Fatal("nil IMEAnchorRect must be false")
	}

	st := core.NewTextFieldState("hello")
	sec := core.NewTextFieldState("s3cret")
	h := dev.NewHeadless(
		core.Column(
			core.EditableText(core.EditableTextSpec{
				State:      st,
				LineLimits: core.SingleLine(),
			}).ID("plain").Style(core.NewStyle().Width(220).Height(32).Build()),
			core.WithSemantics(
				core.NewSemantics().Secure(true).Build(),
				core.EditableText(core.EditableTextSpec{
					State:      sec,
					LineLimits: core.SingleLine(),
				}).ID("secret").Style(core.NewStyle().Width(220).Height(32).Build()),
			),
		),
		dev.WithVerifyIncremental(true),
	)
	defer h.Close()

	var captured []*dev.IMETextInput
	var commitSessions []uint64
	h.SetIMECaptureHook(
		func(in *dev.IMETextInput) { captured = append(captured, in) },
		func(session uint64) { commitSessions = append(commitSessions, session) },
	)

	plainInfo, err := dev.Inspect(h, "plain")
	if err != nil {
		t.Fatal(err)
	}
	h.Focus(plainInfo.NodeID)
	h.Settle()

	if !h.QueryTextInputFocused("plain") || h.QueryTextInputFocused("secret") {
		t.Fatal("QueryTextInputFocused mismatch")
	}
	if len(captured) == 0 || captured[len(captured)-1] == nil {
		t.Fatalf("expected captured SetTextInput for plain, got %+v", captured)
	}
	lastCap := captured[len(captured)-1]
	if lastCap.ID != "plain" || lastCap.Session == 0 || lastCap.ChangeCause != dev.IMEChangeNone {
		t.Fatalf("unexpected initial SetTextInput: %+v", lastCap)
	}
	plainSession := lastCap.Session

	// Simple preedit followed by clause preedit + queries.
	h.SendPreedit("ni", 2)
	h.Frame()
	h.SendPreeditWithClauses("nihao", 0, 2, []dev.IMEClause{
		{Start: 0, End: 2, Style: dev.IMEClauseSelected},
		{Start: 2, End: 5, Style: dev.IMEClauseConverted},
	})
	h.Frame()
	imeSt, ok := h.IMEState()
	if !ok || !imeSt.Active || imeSt.Redacted || imeSt.Session != plainSession || imeSt.FieldID != "plain" ||
		imeSt.DocumentText != "hellonihao" || imeSt.Preedit != "nihao" ||
		imeSt.MarkStart != 5 || imeSt.MarkEnd != 10 ||
		imeSt.SelectionStart != 5 || imeSt.SelectionEnd != 7 ||
		len(imeSt.Clauses) != 2 || imeSt.Clauses[0].Style != dev.IMEClauseSelected {
		t.Fatalf("plain IMEState mismatch: %+v ok=%v", imeSt, ok)
	}
	box, f, l, rok := h.QueryTextRectRange(5, 10)
	if !rok || f != 5 || l != 10 || box.Width <= 0 {
		t.Fatalf("QueryTextRectRange = (%+v, %d, %d, %v)", box, f, l, rok)
	}
	if r2, ok2 := h.QueryTextRect(5, 10); !ok2 || r2 != box {
		t.Fatalf("QueryTextRect = (%+v, %v), want %+v", r2, ok2, box)
	}
	if anchor, aok := h.IMEAnchorRect(); !aok || anchor.Height <= 0 {
		t.Fatalf("IMEAnchorRect = (%+v, %v)", anchor, aok)
	}
	if idx := h.QueryTextIndexAt(box.X+2, box.Y+2); idx < 0 {
		t.Fatalf("QueryTextIndexAt = %d, want >= 0", idx)
	}

	// Atomic IMECommit with follow-up preedit, then final IMECommit, verifying Session/TextRev/ChangeCause.
	revBefore := lastCap.TextRev
	h.SendIMECommit(dev.IMECommit{
		Session:         plainSession,
		FromComposition: true,
		Text:            "你",
		HasNextPreedit:  true,
		NextPreedit: dev.IMEPreedit{
			Session:        plainSession,
			Text:           "hao",
			SelectionStart: 0,
			SelectionEnd:   3,
			HasSelection:   true,
			Clauses:        []dev.IMEClause{{Start: 0, End: 3, Style: dev.IMEClauseSelected}},
		},
	})
	h.Settle()
	imeMid, ok := h.IMEState()
	if !ok || !imeMid.Active || imeMid.Preedit != "hao" || imeMid.DocumentText != "hello你hao" {
		t.Fatalf("IMECommit+HasNextPreedit mismatch: %+v ok=%v", imeMid, ok)
	}
	lastCap = captured[len(captured)-1]
	if lastCap == nil || lastCap.Session != plainSession || lastCap.TextRev <= revBefore || lastCap.ChangeCause != dev.IMEChangeIME {
		t.Fatalf("IMECommit sync mismatch: %+v", lastCap)
	}
	h.SendIMECommit(dev.IMECommit{
		Session:         plainSession,
		FromComposition: true,
		Text:            "好",
	})
	h.Settle()

	// ReplaceText & SelectText keep the same Session and report IMEChangeIME.
	h.ReplaceText(0, 5, "hi")
	h.SelectText(0, 2)
	h.Settle()
	if got, caret, anchor, fok := h.FieldText("plain"); !fok || got != "hi你好" || anchor != 0 || caret != 2 {
		t.Fatalf("FieldText after ReplaceText/SelectText = (%q, %d, %d, %v)", got, caret, anchor, fok)
	}
	if last := captured[len(captured)-1]; last == nil || last.Session != plainSession || last.ChangeCause != dev.IMEChangeIME {
		t.Fatalf("ReplaceText/SelectText SetTextInput mismatch: %+v", last)
	}

	// External programmatic mutation keeps Session when not composing and reports IMEChangeExternal.
	st.SetText("external")
	h.Settle()
	if last := captured[len(captured)-1]; last == nil || last.Session != plainSession || last.ChangeCause != dev.IMEChangeExternal {
		t.Fatalf("external SetText SetTextInput mismatch: %+v", last)
	}

	// Deactivation invokes CompositionController.CommitComposition(session).
	h.SendPreedit("pending", 7)
	h.Frame()
	h.SetWindowActive(false)
	if len(commitSessions) != 1 || commitSessions[0] != plainSession {
		t.Fatalf("CommitComposition sessions = %+v, want [%d]", commitSessions, plainSession)
	}
	h.SetWindowActive(true)
	h.Settle()

	// Focus Secure field -> redacted IMEState, new non-zero Session, TextRev==0, zero plaintext.
	secInfo, err := dev.Inspect(h, "secret")
	if err != nil {
		t.Fatal(err)
	}
	h.SetCommitCompositionOnBlur(false)
	h.Focus(secInfo.NodeID)
	h.Settle()
	secIME, sok := h.IMEState()
	if !sok || !secIME.Redacted || secIME.Active || secIME.Session == 0 || secIME.Session == plainSession ||
		secIME.DocumentText != "" || secIME.Preedit != "" ||
		secIME.MarkStart != -1 || secIME.MarkEnd != -1 || secIME.Clauses != nil {
		t.Fatalf("secure IMEState leaked: %+v ok=%v", secIME, sok)
	}
	if last := captured[len(captured)-1]; last == nil || !last.Secure || last.Session != secIME.Session || last.TextRev != 0 || last.Text != "" {
		t.Fatalf("secure SetTextInput leaked: %+v", last)
	}
	// Darwin plain typing via non-composing IMECommit works on Secure fields.
	h.SendIMECommit(dev.IMECommit{Session: secIME.Session, Text: "!"})
	h.Settle()
	if sec.PeekText() != "s3cret!" {
		t.Fatalf("secure plain IMECommit failed: got %q, want %q", sec.PeekText(), "s3cret!")
	}
	if _, ok := h.QueryTextRect(0, 2); ok {
		t.Fatal("secure QueryTextRect must return ok=false")
	}
	if _, _, _, ok := h.QueryTextRectRange(0, 2); ok {
		t.Fatal("secure QueryTextRectRange must return ok=false")
	}
	if idx := h.QueryTextIndexAt(10, 10); idx != -1 {
		t.Fatalf("secure QueryTextIndexAt = %d, want -1", idx)
	}
	if _, aok := h.IMEAnchorRect(); !aok {
		t.Fatal("secure IMEAnchorRect must return field box ok=true")
	}

	// Remove hook cleanly.
	h.SetIMECaptureHook(nil, nil)
	if err := h.VerifyIncremental(); err != nil {
		t.Fatal(err)
	}
}

func TestIMECaptureObserverKeepsBlurCommitDefault(t *testing.T) {
	for _, tc := range []struct {
		name     string
		override bool
		want     string
	}{
		{"default", false, "ni"},
		{"explicit_discard", true, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := core.NewTextFieldState("")
			h := dev.NewHeadless(
				core.EditableText(core.EditableTextSpec{State: st, LineLimits: core.SingleLine()}).
					ID("ed").Style(core.NewStyle().Width(220).Height(32).Build()),
				dev.WithVerifyIncremental(true),
			)
			defer h.Close()
			observed := 0
			h.SetIMECaptureHook(func(*dev.IMETextInput) { observed++ }, nil)
			if tc.override {
				h.SetCommitCompositionOnBlur(false)
			}
			info, err := dev.Inspect(h, "ed")
			if err != nil {
				t.Fatal(err)
			}
			h.Focus(info.NodeID)
			h.Settle()
			h.SendPreedit("ni", 2)
			h.Frame()
			h.SetWindowActive(false)
			h.Settle()
			if st.PeekText() != tc.want || observed == 0 {
				t.Fatalf("text after blur = %q (observed %d updates), want %q", st.PeekText(), observed, tc.want)
			}
			if err := h.VerifyIncremental(); err != nil {
				t.Fatal(err)
			}
		})
	}
}
