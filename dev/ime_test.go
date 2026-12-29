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
	nilH.ReplaceText(0, 0, "x")
	nilH.SelectText(0, 0)
	nilH.SetCommitCompositionOnBlur(false)
	nilH.SetIMECaptureHook(nil, nil)
	if st, ok := nilH.IMEState(); ok || st.MarkStart != -1 || st.MarkEnd != -1 {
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
	commitCalls := 0
	h.SetIMECaptureHook(
		func(in *dev.IMETextInput) { captured = append(captured, in) },
		func() { commitCalls++ },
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
	if len(captured) == 0 || captured[len(captured)-1] == nil || captured[len(captured)-1].ID != "plain" {
		t.Fatalf("expected captured SetTextInput for plain, got %+v", captured)
	}

	// Simple preedit followed by clause preedit + queries.
	h.SendPreedit("ni", 2)
	h.Frame()
	h.SendPreeditWithClauses("nihao", 0, 2, []dev.IMEClause{
		{Start: 0, End: 2, Style: dev.IMEClauseSelected},
		{Start: 2, End: 5, Style: dev.IMEClauseConverted},
	})
	h.Frame()
	imeSt, ok := h.IMEState()
	if !ok || !imeSt.Active || imeSt.Redacted || imeSt.FieldID != "plain" ||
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

	// Commit via SendText, then ReplaceText & SelectText.
	h.SendText("你好")
	h.Settle()
	h.ReplaceText(0, 5, "hi")
	h.SelectText(0, 2)
	h.Settle()
	if got, caret, anchor, fok := h.FieldText("plain"); !fok || got != "hi你好" || anchor != 0 || caret != 2 {
		t.Fatalf("FieldText after ReplaceText/SelectText = (%q, %d, %d, %v)", got, caret, anchor, fok)
	}

	// Focus Secure field -> redacted IMEState & zero plaintext.
	secInfo, err := dev.Inspect(h, "secret")
	if err != nil {
		t.Fatal(err)
	}
	h.SetCommitCompositionOnBlur(false)
	h.Focus(secInfo.NodeID)
	h.Settle()
	secIME, sok := h.IMEState()
	if !sok || !secIME.Redacted || secIME.Active || secIME.DocumentText != "" || secIME.Preedit != "" ||
		secIME.MarkStart != -1 || secIME.MarkEnd != -1 || secIME.Clauses != nil {
		t.Fatalf("secure IMEState leaked: %+v ok=%v", secIME, sok)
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

	// Remove hook and verify commitCalls stays clean.
	h.SetIMECaptureHook(nil, nil)
	if commitCalls != 0 {
		t.Fatalf("unexpected commitCalls = %d", commitCalls)
	}
	if err := h.VerifyIncremental(); err != nil {
		t.Fatal(err)
	}
}
