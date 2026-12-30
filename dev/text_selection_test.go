package dev_test

import (
	"testing"

	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/dev"
)

func TestHeadlessTextSelectionDelegation(t *testing.T) {
	var scopeRef, aRef, bRef core.Ref
	var nilH *dev.Headless
	if _, ok := nilH.TextSelection(); ok {
		t.Fatal("nil Headless.TextSelection must return ok=false")
	}
	if got := nilH.SelectedText("a"); got != "" {
		t.Fatalf("nil Headless.SelectedText = %q, want empty", got)
	}
	if got := nilH.SelectedTextPath("div"); got != "" {
		t.Fatalf("nil Headless.SelectedTextPath = %q, want empty", got)
	}

	var triggerSelect func(*core.Cx)
	var triggerClear func(*core.Cx)

	root := core.Column(
		core.SelectionScope(
			core.Column(
				core.Text("Hello world").ID("para_a").Ref(&aRef),
				core.Text("Second block").ID("para_b").Ref(&bRef),
			).ID("scope_root").Ref(&scopeRef),
		),
		core.Div(core.Text("Select")).ID("btn_sel").Focusable(true).OnClick(func(cx *core.Cx) {
			if triggerSelect != nil {
				triggerSelect(cx)
			}
		}),
		core.Div(core.Text("Clear")).ID("btn_clr").Focusable(true).OnClick(func(cx *core.Cx) {
			if triggerClear != nil {
				triggerClear(cx)
			}
		}),
	)

	h := dev.NewHeadless(root, dev.WithSize(400, 240), dev.WithManualClock(), dev.WithVerifyIncremental(true))
	defer h.Close()

	if _, ok := h.TextSelection(); ok {
		t.Fatal("expected no initial selection")
	}
	if got := h.SelectedText("para_a"); got != "" {
		t.Fatalf("initial SelectedText = %q, want empty", got)
	}

	aInfo, err := dev.Inspect(h, "para_a")
	if err != nil {
		t.Fatal(err)
	}
	bInfo, err := dev.Inspect(h, "para_b")
	if err != nil {
		t.Fatal(err)
	}
	scopeInfo, err := dev.Inspect(h, "scope_root")
	if err != nil {
		t.Fatal(err)
	}

	triggerSelect = func(cx *core.Cx) {
		scopeRef.SetReadOnlyTextSelection(cx,
			core.TextSelectionBoundary{NodeID: aInfo.NodeID, Offset: 6},
			core.TextSelectionBoundary{NodeID: bInfo.NodeID, Offset: 6},
		)
	}
	if err := h.Click("btn_sel"); err != nil {
		t.Fatal(err)
	}
	h.Settle()

	snap, ok := h.TextSelection()
	if !ok {
		t.Fatal("expected active TextSelection after SetReadOnlyTextSelection")
	}
	if snap.ScopeNodeID != scopeInfo.NodeID || snap.ScopeSemanticID != "scope_root" {
		t.Fatalf("scope mismatch: %+v", snap)
	}
	if snap.PlainText != "world\nSecond" {
		t.Fatalf("PlainText = %q, want %q", snap.PlainText, "world\nSecond")
	}
	if got := h.SelectedText("para_a"); got != "world" {
		t.Fatalf("SelectedText(para_a) = %q, want world", got)
	}
	if got := h.SelectedText("para_b"); got != "Second" {
		t.Fatalf("SelectedText(para_b) = %q, want Second", got)
	}
	if got := h.SelectedText("scope_root"); got != "world\nSecond" {
		t.Fatalf("SelectedText(scope_root) = %q, want world\\nSecond", got)
	}
	if got := h.SelectedTextPath(aInfo.Path); got != "world" {
		t.Fatalf("SelectedTextPath(%q) = %q, want world", aInfo.Path, got)
	}
	if got := h.SelectedTextPath(bInfo.Path); got != "Second" {
		t.Fatalf("SelectedTextPath(%q) = %q, want Second", bInfo.Path, got)
	}
	if got := h.SelectedText("missing"); got != "" {
		t.Fatalf("SelectedText(missing) = %q, want empty", got)
	}
	if got := h.SelectedTextPath("missing/path"); got != "" {
		t.Fatalf("SelectedTextPath(missing) = %q, want empty", got)
	}
	if got := h.SelectedText(""); got != "" {
		t.Fatalf("SelectedText('') = %q, want empty", got)
	}
	if got := h.SelectedTextPath(""); got != "" {
		t.Fatalf("SelectedTextPath('') = %q, want empty", got)
	}

	// Mutating returned Segments slice must not corrupt subsequent reads.
	snap.Segments[0].Text = "MUTATED"
	snap2, ok2 := h.TextSelection()
	if !ok2 || snap2.Segments[0].Text != "world" {
		t.Fatalf("snapshot clone safety violated: %+v", snap2)
	}

	triggerClear = func(cx *core.Cx) {
		scopeRef.ClearTextSelection(cx)
	}
	if err := h.Click("btn_clr"); err != nil {
		t.Fatal(err)
	}
	h.Settle()
	if _, ok := h.TextSelection(); ok {
		t.Fatal("expected cleared TextSelection")
	}
}
