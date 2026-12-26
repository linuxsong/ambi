package dev_test

import (
	"testing"

	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/dev"
)

func TestHeadlessTextAPIs(t *testing.T) {
	// Safe no-ops on nil and zero-value handles.
	var nilH *dev.Headless
	nilH.SendText("x")
	nilH.Type("y")
	if _, _, _, ok := nilH.FieldText("ed"); ok {
		t.Fatal("nil FieldText must return ok=false")
	}
	if _, _, _, ok := nilH.FieldTextPath("ed"); ok {
		t.Fatal("nil FieldTextPath must return ok=false")
	}

	st := core.NewTextFieldState("")
	h := dev.NewHeadless(
		core.Column(
			core.EditableText(core.EditableTextSpec{
				State:      st,
				LineLimits: core.SingleLine(),
			}).ID("ed").Style(core.NewStyle().Width(200).Height(32).Build()),
			core.Text("static").ID("txt"),
		),
		dev.WithVerifyIncremental(true),
	)
	defer h.Close()

	info, err := dev.Inspect(h, "ed")
	if err != nil {
		t.Fatal(err)
	}
	if info.Role != core.RoleTextField {
		t.Fatalf("role = %q, want %q", info.Role, core.RoleTextField)
	}
	h.Focus(info.NodeID)
	h.Settle()

	// SendText runs 0 frames.
	c0 := h.Counters()
	h.SendText("ab")
	c1 := h.Counters()
	if c1 != c0 {
		t.Fatalf("SendText ran frames: before=%+v after=%+v", c0, c1)
	}
	// Type calls SendText + Settle.
	h.Type("c")
	got, caret, anchor, ok := h.FieldText("ed")
	if !ok || got != "abc" || caret != 3 || anchor != 3 {
		t.Fatalf("FieldText = (%q,%d,%d,%v), want (\"abc\",3,3,true)", got, caret, anchor, ok)
	}
	gotP, caretP, anchorP, okP := h.FieldTextPath(info.Path)
	if !okP || gotP != "abc" || caretP != 3 || anchorP != 3 {
		t.Fatalf("FieldTextPath = (%q,%d,%d,%v), want (\"abc\",3,3,true)", gotP, caretP, anchorP, okP)
	}
	if _, _, _, ok := h.FieldText("txt"); ok {
		t.Fatal("non-editable node must return ok=false")
	}
	if _, _, _, ok := h.FieldText("missing"); ok {
		t.Fatal("missing node must return ok=false")
	}
	if err := h.VerifyIncremental(); err != nil {
		t.Fatal(err)
	}

	// Redacted field returns ("", 0, 0, false).
	sec := core.NewTextFieldState("secret")
	hRed := dev.NewHeadless(
		core.Div(
			core.ErrorBoundary(
				func(*core.Cx) core.Element { panic("fail") },
				func(error, func()) core.Element {
					return core.EditableText(core.EditableTextSpec{State: sec}).ID("sec")
				},
			),
		).Private(),
	)
	defer hRed.Close()
	if txt, c, a, ok := hRed.FieldText("sec"); ok || txt != "" || c != 0 || a != 0 {
		t.Fatalf("redacted FieldText = (%q,%d,%d,%v), want (\"\",0,0,false)", txt, c, a, ok)
	}

	// R2 P1-7: Type dispatches text grapheme-by-grapheme and settles once.
	var inserted []string
	ts := core.NewTextFieldState("")
	hType := dev.NewHeadless(
		core.EditableText(core.EditableTextSpec{
			State:      ts,
			LineLimits: core.SingleLine(),
			InputFilter: func(ch core.TextEditChange) (string, core.TextSelection, bool) {
				inserted = append(inserted, ch.Inserted)
				return ch.NewText, ch.NewSelection, true
			},
		}).ID("ty").Style(core.NewStyle().Width(200).Height(32).Build()),
		dev.WithVerifyIncremental(true),
	)
	defer hType.Close()
	tyInfo, err := dev.Inspect(hType, "ty")
	if err != nil {
		t.Fatal(err)
	}
	hType.Focus(tyInfo.NodeID)
	hType.Settle()
	cBefore := hType.Counters()
	hType.Type("ae\u0301b")
	cAfter := hType.Counters()
	if len(inserted) != 3 || inserted[0] != "a" || inserted[1] != "e\u0301" || inserted[2] != "b" {
		t.Fatalf("Type grapheme splits = %#v, want [\"a\" \"e\\u0301\" \"b\"]", inserted)
	}
	// subEditableText updates layout/paint without rebuilding (Renders=0).
	// ADR-092 prepareDiscreteInput runs a skipPaint logical flush before each
	// subsequent grapheme (2 flushes) plus the final Settle frame (L=3, P=1).
	if ts.PeekText() != "ae\u0301b" || cAfter.Renders-cBefore.Renders != 0 || cAfter.Layouts-cBefore.Layouts != 3 || cAfter.Paints-cBefore.Paints != 1 {
		t.Fatalf("Type text=%q deltas(R=%d,L=%d,P=%d), want (0,3,1)",
			ts.PeekText(), cAfter.Renders-cBefore.Renders, cAfter.Layouts-cBefore.Layouts, cAfter.Paints-cBefore.Paints)
	}
	// All 3 grapheme inserts coalesce into a single undo entry.
	if !ts.Undo() || ts.PeekText() != "" {
		t.Fatalf("Type undo did not revert coalesced graphemes: %q", ts.PeekText())
	}
	hType.Settle()
	// Empty, invalid UTF-8, and closed-window Type calls stay safe.
	hType.Type("")
	errBefore := len(hType.Errors())
	hType.Type(string([]byte{0xff}))
	if len(hType.Errors()) <= errBefore {
		t.Fatalf("expected invalid UTF-8 diagnostic from Type, errors=%v", hType.Errors())
	}
	if err := hType.VerifyIncremental(); err != nil {
		t.Fatal(err)
	}
	hType.Close()
	hType.Type("after-close")
}
