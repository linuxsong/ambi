package widgets_test

import (
	"slices"
	"testing"

	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/dev"
	"github.com/linuxsong/ambi/widgets"
)

func TestSearchFieldNilReceiverAndSemantics(t *testing.T) {
	t.Parallel()
	var nilSearch *widgets.SearchFieldElement
	if nilSearch.State(nil).Placeholder("p").Label("l").Disabled(true).ReadOnly(true).Invalid(true).
		InputFilter(nil).OnChange(nil).OnSelectionChange(nil).OnEditEnd(nil).OnPaste(nil).
		OnSubmit(nil).Action(nil).ScrollController(nil).OnScroll(nil).ScrollChain(core.ScrollChainContain).
		Style(core.NewStyle().Opacity(1).Build()).Paint(core.PaintBindings{}).Ref(nil).Private().
		ID("id").ScopeID("scope").Key("key").GlobalKey(core.NewGlobalKey()).Element() != nil {
		t.Fatal("nil SearchFieldElement chain must return nil")
	}

	for _, tc := range []struct {
		name      string
		label     *string
		wantLabel string
	}{
		{name: "placeholder_fallback", wantLabel: "Search"},
		{name: "explicit_empty", label: new(string), wantLabel: ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			builder := widgets.SearchField("query").ID("search").Placeholder("Search")
			if tc.label != nil {
				builder.Label(*tc.label)
			}
			h := newTextInputHeadless(t, builder.Element())
			semantic, ok := h.Find("search/input")
			if !ok || semantic.Role() != core.RoleSearchBox || semantic.Label() != tc.wantLabel || semantic.Value() != "query" {
				t.Fatalf("search semantics = ok %v role %q label %q value %q", ok, semantic.Role(), semantic.Label(), semantic.Value())
			}
			mustInspectTextInput(t, h, "search/clear")
			assertClearButtonSemantics(t, h, "search/clear", "Clear search")
			requireTextInputHealthy(t, h)
		})
	}

	t.Run("builder_freeze", func(t *testing.T) {
		t.Parallel()
		builder := widgets.SearchField("initial").ID("frozen-search").Placeholder("Find").Disabled(false)
		frozen := builder.Element()
		builder.ID("mutated-search").Placeholder("Changed").Disabled(true).ReadOnly(true)
		h := newTextInputHeadless(t, frozen)
		semantic, ok := h.Find("frozen-search/input")
		if !ok || semantic.Role() != core.RoleSearchBox || semantic.Label() != "Find" || semantic.Disabled() || semantic.ReadOnly() {
			t.Fatalf("frozen search semantics = ok=%v role=%q label=%q disabled=%v readOnly=%v",
				ok, semantic.Role(), semantic.Label(), semantic.Disabled(), semantic.ReadOnly())
		}
		if _, err := dev.InspectPath(h, "mutated-search"); err == nil {
			t.Fatal("builder mutation after Element changed frozen SearchField ID")
		}
		requireTextInputHealthy(t, h)
	})
}

func TestSearchFieldEscapeSubmitAndActionOrder(t *testing.T) {
	t.Parallel()
	query := core.NewState("abc")
	readOnly := core.NewState(false)
	disabled := core.NewState(false)
	action := core.NewAction("search.submit", core.Mutate)
	var events []string
	var changes []string
	outerEscapes := 0
	app := core.NewApp()
	app.On(action.Handle(func(*core.Cx) error {
		events = append(events, "action")
		return nil
	}))
	h := dev.NewHeadlessApp(app,
		dev.WithSize(520, 420),
		dev.WithRoot(core.Func(func(cx *core.Cx) core.Element {
			return core.Div(widgets.SearchField(query.Get(cx)).ID("search").
				ReadOnly(readOnly.Get(cx)).Disabled(disabled.Get(cx)).
				OnChange(func(_ *core.Cx, next string) {
					changes = append(changes, next)
					query.Set(next)
				}).
				OnSubmit(func(*core.Cx) { events = append(events, "submit") }).
				Action(action).Element()).OnKeyDown(func(_ *core.Cx, event core.KeyEvent) bool {
				if event.Key == core.KeyEscape {
					outerEscapes++
				}
				return false
			})
		})),
	)
	t.Cleanup(h.Close)
	focusTextInput(t, h, "search/input")
	h.Press(core.KeyEnter)
	if !slices.Equal(events, []string{"submit", "action"}) {
		t.Fatalf("Enter order = %v", events)
	}
	events = nil
	h.SendKey(core.KeyEvent{Key: core.KeyEnter, Repeat: true})
	h.Settle()
	if len(events) != 0 {
		t.Fatalf("repeat Enter submitted: %v", events)
	}
	// Modified Escape (Shift+Escape, Ctrl+Escape) must neither clear nor swallow bubbling.
	h.Press(core.KeyEscape, core.ModifierShift)
	h.Press(core.KeyEscape, core.ModifierControl)
	requireTextInputValue(t, h, "search/input", "abc")
	if len(changes) != 0 || outerEscapes != 2 {
		t.Fatalf("modified Escape altered query or blocked bubble: changes=%v outer=%d", changes, outerEscapes)
	}
	outerEscapes = 0
	h.Press(core.KeyEscape)
	requireTextInputValue(t, h, "search/input", "")
	assertNoClearButton(t, h, "search/clear")
	if !slices.Equal(changes, []string{""}) || outerEscapes != 0 {
		t.Fatalf("nonempty Escape changes=%v outer=%d", changes, outerEscapes)
	}
	// Escape clear must remain undoable and redoable via standard history commands.
	sendTextInputKey(t, h, "mod-z")
	requireTextInputValue(t, h, "search/input", "abc")
	mustInspectTextInput(t, h, "search/clear")
	sendTextInputKey(t, h, "mod-shift-z")
	requireTextInputValue(t, h, "search/input", "")
	assertNoClearButton(t, h, "search/clear")
	h.SendKey(core.KeyEvent{Key: core.KeyEscape, Repeat: true})
	h.Settle()
	if outerEscapes != 0 {
		t.Fatalf("repeat Escape after clear bubbled: %d", outerEscapes)
	}
	h.Press(core.KeyEnter)
	if !slices.Equal(events, []string{"submit", "action"}) {
		t.Fatalf("empty Enter order = %v", events)
	}
	h.Press(core.KeyEscape)
	if outerEscapes != 1 {
		t.Fatalf("empty Escape did not bubble: %d", outerEscapes)
	}
	query.Set("read-only")
	h.Settle()
	mustInspectTextInput(t, h, "search/clear")
	readOnly.Set(true)
	h.Settle()
	assertNoClearButton(t, h, "search/clear")
	focusTextInput(t, h, "search/input")
	events = nil
	h.Press(core.KeyEscape)
	if outerEscapes != 2 {
		t.Fatalf("read-only Escape did not bubble: %d", outerEscapes)
	}
	focusTextInput(t, h, "search/input")
	h.Press(core.KeyEnter)
	if !slices.Equal(events, []string{"submit", "action"}) {
		t.Fatalf("read-only Enter order = %v", events)
	}
	readOnly.Set(false)
	disabled.Set(true)
	h.Settle()
	assertNoClearButton(t, h, "search/clear")
	events = nil
	h.SendKey(core.KeyEvent{Key: core.KeyEnter})
	h.SendKey(core.KeyEvent{Key: core.KeyEscape})
	h.Settle()
	if len(events) != 0 {
		t.Fatalf("disabled SearchField submitted: %v", events)
	}
	disabled.Set(false)
	h.Settle()
	mustInspectTextInput(t, h, "search/clear")
	requireTextInputHealthy(t, h)
}

func TestSearchFieldClearPointerAndExternalHistory(t *testing.T) {
	t.Parallel()
	t.Run("strict_pointer", func(t *testing.T) {
		t.Parallel()
		query := core.NewState("abc")
		var changes []string
		outerDowns := 0
		editEnds := 0
		h := newTextInputHeadless(t, core.Func(func(cx *core.Cx) core.Element {
			return core.Div(widgets.SearchField(query.Get(cx)).ID("search").
				OnEditEnd(func(*core.Cx, core.EditEndEvent) { editEnds++ }).
				OnChange(func(_ *core.Cx, next string) {
					changes = append(changes, next)
					query.Set(next)
				}).Element()).OnPointer(func(_ *core.Cx, event core.PointerEvent) bool {
				if event.Phase == core.PointerDown {
					outerDowns++
				}
				return false
			})
		}))
		if err := h.ClickPath("search/input"); err != nil {
			t.Fatal(err)
		}
		input := mustInspectTextInput(t, h, "search/input")
		clearButton := mustInspectTextInput(t, h, "search/clear")
		assertClearButtonSemantics(t, h, "search/clear", "Clear search")
		imeBefore, imeOK := h.IMEState()
		if !imeOK || imeBefore.Active || imeBefore.Session == 0 {
			t.Fatalf("search IME before clear = %+v ok=%v", imeBefore, imeOK)
		}
		changes = nil
		outerDowns = 0
		h.SendPointer(core.PointerEvent{
			Phase: core.PointerDown, Type: core.PointerMouse, PointerID: core.MousePointerID,
			Primary: true, Button: core.PointerButtonPrimary, Buttons: core.PointerButtonsPrimary,
			Position: clearButton.Bounds.Center(),
		})
		if !slices.Equal(changes, []string{""}) || outerDowns != 0 || editEnds != 0 || h.FocusVisible() || h.FocusedNode() != input.NodeID {
			t.Fatalf("search clear down changes=%v outer=%d editEnds=%d focus=%d visible=%v",
				changes, outerDowns, editEnds, h.FocusedNode(), h.FocusVisible())
		}
		h.SendPointer(core.PointerEvent{
			Phase: core.PointerUp, Type: core.PointerMouse, PointerID: core.MousePointerID,
			Primary: true, Button: core.PointerButtonPrimary, Position: clearButton.Bounds.Center(),
		})
		h.Settle()
		requireTextInputValue(t, h, "search/input", "")
		if !slices.Equal(changes, []string{""}) || editEnds != 0 || h.FocusVisible() || h.FocusedNode() != input.NodeID {
			t.Fatalf("search clear up changes=%v editEnds=%d focus=%d visible=%v",
				changes, editEnds, h.FocusedNode(), h.FocusVisible())
		}
		assertNoClearButton(t, h, "search/clear")
		if imeAfter, ok := h.IMEState(); !ok || imeAfter.Session != imeBefore.Session {
			t.Fatalf("search non-composing clear rotated IME session: before=%+v after=%+v ok=%v", imeBefore, imeAfter, ok)
		}

		// Restore query and confirm secondary touch and non-primary button do not clear or move focus.
		query.Set("xyz")
		h.Settle()
		clearButton = mustInspectTextInput(t, h, "search/clear")
		changes = nil
		h.SendPointer(core.PointerEvent{
			Phase: core.PointerDown, Type: core.PointerTouch, PointerID: 1,
			Button: core.PointerButtonPrimary, Position: core.Point{X: 500, Y: 400},
		})
		h.SendPointer(core.PointerEvent{
			Phase: core.PointerDown, Type: core.PointerTouch, PointerID: 2,
			Button: core.PointerButtonPrimary, Position: clearButton.Bounds.Center(),
		})
		h.SendPointer(core.PointerEvent{
			Phase: core.PointerUp, Type: core.PointerTouch, PointerID: 2,
			Button: core.PointerButtonPrimary, Position: clearButton.Bounds.Center(),
		})
		h.SendPointer(core.PointerEvent{
			Phase: core.PointerUp, Type: core.PointerTouch, PointerID: 1,
			Button: core.PointerButtonPrimary, Position: core.Point{X: 500, Y: 400},
		})
		h.SendPointer(core.PointerEvent{
			Phase: core.PointerDown, Type: core.PointerMouse, PointerID: core.MousePointerID,
			Primary: true, Button: core.PointerButtonSecondary, Buttons: core.PointerButtonsSecondary,
			Position: clearButton.Bounds.Center(),
		})
		h.Settle()
		if len(changes) != 0 || query.Peek() != "xyz" {
			t.Fatalf("non-primary pointer cleared search: changes=%v query=%q", changes, query.Peek())
		}
		requireTextInputHealthy(t, h)
	})

	t.Run("external_semantic_undo_redo", func(t *testing.T) {
		t.Parallel()
		external := core.NewTextFieldState("ignored")
		var changes []string
		h := newTextInputHeadless(t, widgets.SearchField("abc").ID("search").State(external).
			OnChange(func(_ *core.Cx, next string) { changes = append(changes, next) }).Element())
		requireTextInputValue(t, h, "search/input", "abc")
		assertClearButtonSemantics(t, h, "search/clear", "Clear search")
		input := focusTextInput(t, h, "search/input")
		focusVisible := h.FocusVisible()
		if !h.PerformAction("search/clear", "activate", "") {
			t.Fatal("external semantic clear was rejected")
		}
		if external.PeekText() != "" || !slices.Equal(changes, []string{""}) || h.FocusedNode() != input || h.FocusVisible() != focusVisible {
			t.Fatalf("external clear text=%q changes=%v focus=%d visible=%v", external.PeekText(), changes, h.FocusedNode(), h.FocusVisible())
		}
		if !external.Undo() {
			t.Fatal("external clear did not create an undo step")
		}
		h.Settle()
		requireTextInputValue(t, h, "search/input", "abc")
		if !external.Redo() {
			t.Fatal("external clear redo failed")
		}
		h.Settle()
		requireTextInputValue(t, h, "search/input", "")
		if !slices.Equal(changes, []string{""}) {
			t.Fatalf("external history emitted extra OnChange: %v", changes)
		}
		requireTextInputHealthy(t, h)
	})
}

func TestSearchFieldIMEEscapeAndClearPolicies(t *testing.T) {
	t.Parallel()
	t.Run("escape_returns_composition_to_ime", func(t *testing.T) {
		t.Parallel()
		query := core.NewState("abc")
		var changes []string
		h := newTextInputHeadless(t, core.Func(func(cx *core.Cx) core.Element {
			return widgets.SearchField(query.Get(cx)).ID("search").OnChange(func(_ *core.Cx, next string) {
				changes = append(changes, next)
				query.Set(next)
			}).Element()
		}))
		focusTextInput(t, h, "search/input")
		h.SendPreedit("ni", 2)
		h.Settle()
		beforeIME, ok := h.IMEState()
		if !ok || !beforeIME.Active || beforeIME.Session == 0 || beforeIME.Preedit != "ni" || len(changes) != 0 {
			t.Fatalf("preedit state=%+v ok=%v changes=%v", beforeIME, ok, changes)
		}
		h.Press(core.KeyEscape)
		requireTextInputValue(t, h, "search/input", "abc")
		afterIME, ok := h.IMEState()
		if !ok || !afterIME.Active || afterIME.Session != beforeIME.Session || afterIME.Preedit != beforeIME.Preedit || len(changes) != 0 {
			t.Fatalf("Escape altered IME composition: before=%+v after=%+v ok=%v changes=%v", beforeIME, afterIME, ok, changes)
		}
		requireTextInputHealthy(t, h)
	})
	runTextInputIMELifecycleMatrix(t, "search")

	for _, commitOnBlur := range []bool{true, false} {
		t.Run(map[bool]string{true: "pointer_commit", false: "pointer_discard"}[commitOnBlur], func(t *testing.T) {
			t.Parallel()
			query := core.NewState("a")
			var changes []string
			h := newTextInputHeadless(t, core.Func(func(cx *core.Cx) core.Element {
				return widgets.SearchField(query.Get(cx)).ID("search").OnChange(func(_ *core.Cx, next string) {
					changes = append(changes, next)
					query.Set(next)
				}).Element()
			}))
			h.SetCommitCompositionOnBlur(commitOnBlur)
			focusTextInput(t, h, "search/input")
			h.SendPreedit("x", 1)
			h.Settle()
			clearButton := mustInspectTextInput(t, h, "search/clear")
			h.SendPointer(core.PointerEvent{
				Phase: core.PointerDown, Type: core.PointerMouse, PointerID: core.MousePointerID,
				Primary: true, Button: core.PointerButtonPrimary, Buttons: core.PointerButtonsPrimary,
				Position: clearButton.Bounds.Center(),
			})
			h.SendPointer(core.PointerEvent{
				Phase: core.PointerUp, Type: core.PointerMouse, PointerID: core.MousePointerID,
				Primary: true, Button: core.PointerButtonPrimary, Position: clearButton.Bounds.Center(),
			})
			h.Settle()
			want := []string{""}
			if commitOnBlur {
				want = []string{"ax", ""}
			}
			if !slices.Equal(changes, want) {
				t.Fatalf("commitOnBlur=%v changes=%v, want %v", commitOnBlur, changes, want)
			}
			requireTextInputValue(t, h, "search/input", "")
			sendTextInputKey(t, h, "mod-z")
			requireTextInputValue(t, h, "search/input", "a")
			requireTextInputHealthy(t, h)
		})
	}

	t.Run("strict_semantic_rejection_preserves_preedit", func(t *testing.T) {
		t.Parallel()
		h := newTextInputHeadless(t, widgets.SearchField("abc").ID("search").
			OnChange(func(*core.Cx, string) {}).Element())
		focusTextInput(t, h, "search/input")
		h.SendPreedit("ni", 2)
		h.Settle()
		if !h.PerformAction("search/clear", "activate", "") {
			t.Fatal("clear proposal activation was rejected")
		}
		h.Settle()
		requireTextInputValue(t, h, "search/input", "abc")
		ime, ok := h.IMEState()
		if !ok || ime.Preedit != "ni" {
			t.Fatalf("rejected strict clear interrupted IME: %+v ok=%v", ime, ok)
		}
		requireTextInputHealthy(t, h)
	})

	t.Run("strict_semantic_accept_breaks_preedit", func(t *testing.T) {
		t.Parallel()
		query := core.NewState("abc")
		h := newTextInputHeadless(t, core.Func(func(cx *core.Cx) core.Element {
			return widgets.SearchField(query.Get(cx)).ID("search").
				OnChange(func(_ *core.Cx, next string) { query.Set(next) }).Element()
		}))
		focusTextInput(t, h, "search/input")
		h.SendPreedit("ni", 2)
		h.Settle()
		beforeIME, ok := h.IMEState()
		if !ok || !beforeIME.Active || beforeIME.Preedit != "ni" {
			t.Fatalf("strict pre-clear IME = %+v ok=%v, want active preedit", beforeIME, ok)
		}
		if !h.PerformAction("search/clear", "activate", "") {
			t.Fatal("strict clear proposal activation was rejected")
		}
		h.Settle()
		requireTextInputValue(t, h, "search/input", "")
		afterIME, ok := h.IMEState()
		if ok && (afterIME.Preedit != "" || afterIME.Session == beforeIME.Session) {
			t.Fatalf("accepted strict clear did not break composition session: before=%+v after=%+v", beforeIME, afterIME)
		}
		requireTextInputHealthy(t, h)
	})

	t.Run("external_semantic_clear_breaks_preedit", func(t *testing.T) {
		t.Parallel()
		external := core.NewTextFieldState("")
		h := newTextInputHeadless(t, widgets.SearchField("abc").ID("search").State(external).
			OnChange(func(*core.Cx, string) {}).Element())
		focusTextInput(t, h, "search/input")
		h.SendPreedit("ni", 2)
		h.Settle()
		beforeIME, ok := h.IMEState()
		if !ok || !beforeIME.Active || beforeIME.Preedit != "ni" {
			t.Fatalf("external pre-clear IME = %+v ok=%v, want active preedit", beforeIME, ok)
		}
		if !h.PerformAction("search/clear", "activate", "") {
			t.Fatal("external clear activation was rejected")
		}
		h.Settle()
		afterIME, ok := h.IMEState()
		if ok && (afterIME.Preedit != "" || afterIME.Session == beforeIME.Session) {
			t.Fatalf("external semantic clear did not break composition session: before=%+v after=%+v", beforeIME, afterIME)
		}
		requireTextInputValue(t, h, "search/input", "")
		requireTextInputHealthy(t, h)
	})

	for _, commitOnBlur := range []bool{true, false} {
		t.Run(map[bool]string{true: "external_pointer_commit_history", false: "external_pointer_discard_history"}[commitOnBlur], func(t *testing.T) {
			t.Parallel()
			external := core.NewTextFieldState("")
			var changes []string
			h := newTextInputHeadless(t, widgets.SearchField("a").ID("search").State(external).
				OnChange(func(_ *core.Cx, next string) { changes = append(changes, next) }).Element())
			h.SetCommitCompositionOnBlur(commitOnBlur)
			h.Settle()
			focusTextInput(t, h, "search/input")
			h.SendPreedit("x", 1)
			h.Settle()
			clearButton := mustInspectTextInput(t, h, "search/clear")
			h.SendPointer(core.PointerEvent{
				Phase: core.PointerDown, Type: core.PointerMouse, PointerID: core.MousePointerID,
				Primary: true, Button: core.PointerButtonPrimary, Buttons: core.PointerButtonsPrimary,
				Position: clearButton.Bounds.Center(),
			})
			h.SendPointer(core.PointerEvent{
				Phase: core.PointerUp, Type: core.PointerMouse, PointerID: core.MousePointerID,
				Primary: true, Button: core.PointerButtonPrimary, Position: clearButton.Bounds.Center(),
			})
			h.Settle()
			want := []string{""}
			if commitOnBlur {
				want = []string{"ax", ""}
			}
			if !slices.Equal(changes, want) || external.PeekText() != "" {
				t.Fatalf("external commitOnBlur=%v text=%q changes=%v", commitOnBlur, external.PeekText(), changes)
			}
			if !external.Undo() {
				t.Fatal("external clear undo failed")
			}
			h.Settle()
			if commitOnBlur {
				requireTextInputValue(t, h, "search/input", "ax")
				if !external.Undo() {
					t.Fatal("external IME commit undo failed")
				}
				h.Settle()
			}
			requireTextInputValue(t, h, "search/input", "a")
			requireTextInputHealthy(t, h)
		})
	}

	t.Run("filtered_composition_commit_then_clear", func(t *testing.T) {
		t.Parallel()
		query := core.NewState("a")
		var changes []string
		h := newTextInputHeadless(t, core.Func(func(cx *core.Cx) core.Element {
			return widgets.SearchField(query.Get(cx)).ID("search").
				InputFilter(func(change core.TextEditChange) (string, core.TextSelection, bool) {
					if change.Inserted == "x" {
						return "", core.TextSelection{}, false
					}
					return change.NewText, change.NewSelection, true
				}).
				OnChange(func(_ *core.Cx, next string) {
					changes = append(changes, next)
					query.Set(next)
				}).Element()
		}))
		focusTextInput(t, h, "search/input")
		h.SendPreedit("x", 1)
		h.Settle()
		clearButton := mustInspectTextInput(t, h, "search/clear")
		h.SendPointer(core.PointerEvent{
			Phase: core.PointerDown, Type: core.PointerMouse, PointerID: core.MousePointerID,
			Primary: true, Button: core.PointerButtonPrimary, Buttons: core.PointerButtonsPrimary,
			Position: clearButton.Bounds.Center(),
		})
		h.SendPointer(core.PointerEvent{
			Phase: core.PointerUp, Type: core.PointerMouse, PointerID: core.MousePointerID,
			Primary: true, Button: core.PointerButtonPrimary, Position: clearButton.Bounds.Center(),
		})
		h.Settle()
		if !slices.Equal(changes, []string{""}) {
			t.Fatalf("filtered composition commit changes=%v, want only clear", changes)
		}
		requireTextInputHealthy(t, h)
	})
}
