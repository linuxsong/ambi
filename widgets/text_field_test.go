package widgets_test

import (
	"slices"
	"testing"

	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/dev"
	"github.com/linuxsong/ambi/widgets"
)

func TestTextFieldNilReceiversAndFrozenElements(t *testing.T) {
	t.Parallel()
	var nilField *widgets.TextFieldElement
	if nilField.State(nil).Placeholder("p").Label("l").Disabled(true).ReadOnly(true).Invalid(true).
		InputFilter(nil).OnChange(nil).OnSelectionChange(nil).OnEditEnd(nil).OnPaste(nil).
		OnSubmit(nil).Action(nil).ScrollController(nil).OnScroll(nil).ScrollChain(core.ScrollChainContain).
		Leading(nil).Trailing(nil).Clearable(true).Style(core.NewStyle().Opacity(1).Build()).
		Paint(core.PaintBindings{}).Ref(nil).Private().ID("id").ScopeID("scope").Key("key").
		GlobalKey(core.NewGlobalKey()).Element() != nil {
		t.Fatal("nil TextFieldElement chain must return nil")
	}

	value := core.NewState("start")
	builder := widgets.TextField(value.Peek()).ID("frozen").Placeholder("Hint").Clearable(true).
		Leading(core.Text("L")).Trailing(core.Text("T")).
		OnChange(func(_ *core.Cx, next string) { value.Set(next) })
	frozen := builder.Element()
	builder.ID("changed").Placeholder("Changed").Clearable(false).Leading(nil).Trailing(nil)
	h := newTextInputHeadless(t, frozen)
	root, err := dev.Inspect(h, "frozen")
	if err != nil {
		t.Fatalf("Inspect(frozen): %v", err)
	}
	if root.ExplicitID != "frozen" || root.ChildCount != 4 {
		t.Fatalf("frozen root = id %q children %d, want frozen/4", root.ExplicitID, root.ChildCount)
	}
	input := mustInspectTextInput(t, h, "frozen/input")
	semantic, ok := h.Find("frozen/input")
	if !ok || semantic.Role() != core.RoleTextField || semantic.Label() != "Hint" {
		t.Fatalf("input semantics = ok %v role %q label %q", ok, semantic.Role(), semantic.Label())
	}
	if input.Role != core.RoleTextField || input.NodeID == root.NodeID {
		t.Fatalf("derived input = role %q node %d, root %d", input.Role, input.NodeID, root.NodeID)
	}
	if _, err := dev.InspectPath(h, "changed"); err == nil {
		t.Fatal("builder mutation after Element changed the frozen ID")
	}
	requireTextInputHealthy(t, h)
}

func TestTextFieldStrictEditingAndUndoRedo(t *testing.T) {
	t.Parallel()
	value := core.NewState("a")
	var changes []string
	h := newTextInputHeadless(t, core.Func(func(cx *core.Cx) core.Element {
		return widgets.TextField(value.Get(cx)).ID("strict").OnChange(func(_ *core.Cx, next string) {
			changes = append(changes, next)
			value.Set(next)
		}).Element()
	}))
	focusTextInput(t, h, "strict/input")
	h.Type("b")
	requireTextInputValue(t, h, "strict/input", "ab")
	if !slices.Equal(changes, []string{"ab"}) {
		t.Fatalf("changes after typing = %v", changes)
	}

	sendTextInputKey(t, h, "mod-z")
	requireTextInputValue(t, h, "strict/input", "a")
	sendTextInputKey(t, h, "mod-shift-z")
	requireTextInputValue(t, h, "strict/input", "ab")
	sendTextInputKey(t, h, "mod-z")
	requireTextInputValue(t, h, "strict/input", "a")
	changeCount := len(changes)
	sendTextInputKey(t, h, "mod-z")
	requireTextInputValue(t, h, "strict/input", "a")
	if len(changes) != changeCount {
		t.Fatalf("stack-bottom undo emitted changes: before %d after %d", changeCount, len(changes))
	}

	h.Type("b")
	h.SendKey(textInputKey(t, "mod-z"))
	h.ReplaceText(1, 1, "x")
	h.Settle()
	requireTextInputValue(t, h, "strict/input", "ax")
	sendTextInputKey(t, h, "mod-z")
	requireTextInputValue(t, h, "strict/input", "ab")
	requireTextInputHealthy(t, h)
}

func TestTextFieldStrictRejectionRewriteAndAnonymousSiblings(t *testing.T) {
	t.Parallel()
	t.Run("reject_and_rewrite", func(t *testing.T) {
		t.Parallel()
		value := core.NewState("base")
		var changes []string
		h := newTextInputHeadless(t, core.Func(func(cx *core.Cx) core.Element {
			return widgets.TextField(value.Get(cx)).ID("controlled").OnChange(func(_ *core.Cx, next string) {
				changes = append(changes, next)
				switch next {
				case "base!":
				case "rewrite":
					value.Set("rewritten")
				default:
					value.Set(next)
				}
			}).Element()
		}))
		focusTextInput(t, h, "controlled/input")
		h.Type("!")
		requireTextInputValue(t, h, "controlled/input", "base")
		if !slices.Equal(changes, []string{"base!"}) {
			t.Fatalf("rejected changes = %v", changes)
		}
		h.SelectText(0, len("base"))
		h.Type("rewrite")
		h.Settle()
		requireTextInputValue(t, h, "controlled/input", "rewritten")
		requireTextInputHealthy(t, h)
	})

	t.Run("anonymous_mount_ownership", func(t *testing.T) {
		t.Parallel()
		first := core.NewState("one")
		second := core.NewState("two")
		h := newTextInputHeadless(t, core.Func(func(cx *core.Cx) core.Element {
			return core.Column(
				widgets.TextField(first.Get(cx)).OnChange(func(_ *core.Cx, next string) { first.Set(next) }).Element(),
				widgets.TextField(second.Get(cx)).OnChange(func(_ *core.Cx, next string) { second.Set(next) }).Element(),
			)
		}))
		order := h.FocusOrder()
		if len(order) != 2 {
			t.Fatalf("anonymous focus order = %v, want two independent inputs", order)
		}
		h.Focus(order[0])
		h.Type("!")
		h.Focus(order[1])
		h.Type("?")
		if first.Peek() != "one!" || second.Peek() != "two?" {
			t.Fatalf("anonymous values = %q / %q", first.Peek(), second.Peek())
		}
		requireTextInputHealthy(t, h)
	})
}

func TestTextFieldExternalStateAndStateSwap(t *testing.T) {
	t.Parallel()
	external := core.NewTextFieldState("external")
	declared := core.NewState("initial")
	useExternal := core.NewState(true)
	var changes []string
	h := newTextInputHeadless(t, core.Func(func(cx *core.Cx) core.Element {
		state := (*core.TextFieldState)(nil)
		if useExternal.Get(cx) {
			state = external
		}
		return widgets.TextField(declared.Get(cx)).ID("swap").State(state).
			OnChange(func(_ *core.Cx, next string) {
				changes = append(changes, next)
				if !useExternal.Peek() {
					declared.Set(next)
				}
			}).Element()
	}))
	requireTextInputValue(t, h, "swap/input", "initial")
	external.SetText("programmatic")
	h.Settle()
	requireTextInputValue(t, h, "swap/input", "programmatic")
	if len(changes) != 0 {
		t.Fatalf("programmatic SetText emitted OnChange: %v", changes)
	}
	external.Replace(core.TextRange{Start: 0, End: 0}, "x")
	external.Edit(func(buffer *core.TextEditBuffer) {
		buffer.Replace(core.TextRange{Start: 0, End: 1}, "")
	})
	if !external.Undo() || !external.Redo() {
		t.Fatal("external Undo/Redo must remain available")
	}
	h.Settle()
	if len(changes) != 0 {
		t.Fatalf("programmatic external edits emitted OnChange: %v", changes)
	}
	declared.Set("reset")
	h.Settle()
	requireTextInputValue(t, h, "swap/input", "reset")

	focusTextInput(t, h, "swap/input")
	h.Type("!")
	useExternal.Set(false)
	declared.Set("internal")
	h.Settle()
	requireTextInputValue(t, h, "swap/input", "internal")
	h.Type("?")
	useExternal.Set(true)
	h.Settle()
	requireTextInputValue(t, h, "swap/input", "internal?")
	useExternal.Set(false)
	h.Settle()
	requireTextInputValue(t, h, "swap/input", "internal?")
	requireTextInputHealthy(t, h)
}

func TestTextFieldStableSlotsAndClearPointerProtocol(t *testing.T) {
	t.Parallel()
	value := core.NewState("abc")
	showLeading := core.NewState(false)
	trailingRef := core.NewRef()
	var changes []string
	var outerDowns int
	var editEnds int
	h := newTextInputHeadless(t, core.Func(func(cx *core.Cx) core.Element {
		leading := core.Element(nil)
		if showLeading.Get(cx) {
			leading = core.Text("L")
		}
		return core.Div(widgets.TextField(value.Get(cx)).ID("field").Clearable(true).
			Leading(leading).Trailing(core.Div().Ref(trailingRef).Focusable(true)).
			OnEditEnd(func(*core.Cx, core.EditEndEvent) { editEnds++ }).
			OnChange(func(_ *core.Cx, next string) {
				changes = append(changes, next)
				value.Set(next)
			}).Element()).OnPointer(func(_ *core.Cx, event core.PointerEvent) bool {
			if event.Phase == core.PointerDown {
				outerDowns++
			}
			return false
		})
	}))
	if err := h.ClickPath("field/input"); err != nil {
		t.Fatalf("ClickPath(field/input): %v", err)
	}
	input := mustInspectTextInput(t, h, "field/input")
	clearButton := mustInspectTextInput(t, h, "field/clear")
	originalNode := input.NodeID
	originalTrailing := trailingRef.NodeID()
	if h.FocusedNode() != originalNode || h.FocusVisible() {
		t.Fatalf("mouse input focus = %d visible %v, want %d/false", h.FocusedNode(), h.FocusVisible(), originalNode)
	}
	_, caret, anchor, _ := h.FieldTextPath("field/input")
	changes = nil
	outerDowns = 0
	h.SendPointer(core.PointerEvent{
		Phase: core.PointerDown, Type: core.PointerMouse, PointerID: core.MousePointerID,
		Primary: true, Button: core.PointerButtonPrimary, Buttons: core.PointerButtonsPrimary,
		Position: clearButton.Bounds.Center(),
	})
	if !slices.Equal(changes, []string{""}) || outerDowns != 0 || editEnds != 0 {
		t.Fatalf("clear PointerDown changes=%v outerDowns=%d editEnds=%d", changes, outerDowns, editEnds)
	}
	if h.FocusedNode() != originalNode || h.FocusVisible() {
		t.Fatalf("focused clear changed focus=%d visible=%v", h.FocusedNode(), h.FocusVisible())
	}
	h.SendPointer(core.PointerEvent{
		Phase: core.PointerUp, Type: core.PointerMouse, PointerID: core.MousePointerID,
		Primary: true, Button: core.PointerButtonPrimary, Position: clearButton.Bounds.Center(),
	})
	h.Settle()
	requireTextInputValue(t, h, "field/input", "")
	if !slices.Equal(changes, []string{""}) {
		t.Fatalf("PointerUp duplicated clear: %v", changes)
	}
	sendTextInputKey(t, h, "mod-z")
	requireTextInputValue(t, h, "field/input", "abc")
	_, undoCaret, undoAnchor, _ := h.FieldTextPath("field/input")
	if undoCaret != caret || undoAnchor != anchor {
		t.Fatalf("undo selection = %d/%d, want %d/%d", undoCaret, undoAnchor, caret, anchor)
	}
	sendTextInputKey(t, h, "mod-shift-z")
	requireTextInputValue(t, h, "field/input", "")
	sendTextInputKey(t, h, "mod-z")
	h.Settle()

	for _, show := range []bool{true, false, true} {
		showLeading.Set(show)
		h.Settle()
		if got := mustInspectTextInput(t, h, "field/input").NodeID; got != originalNode {
			t.Fatalf("input NodeID changed with leading=%v: %d -> %d", show, originalNode, got)
		}
		if trailingRef.NodeID() != originalTrailing {
			t.Fatalf("trailing NodeID changed: %d -> %d", originalTrailing, trailingRef.NodeID())
		}
	}

	clearButton = mustInspectTextInput(t, h, "field/clear")
	changes = nil
	h.SendPointer(core.PointerEvent{
		Phase: core.PointerDown, Type: core.PointerMouse, PointerID: core.MousePointerID,
		Primary: true, Button: core.PointerButtonSecondary, Buttons: core.PointerButtonsSecondary,
		Position: clearButton.Bounds.Center(),
	})
	h.SendPointer(core.PointerEvent{
		Phase: core.PointerUp, Type: core.PointerMouse, PointerID: core.MousePointerID,
		Primary: true, Button: core.PointerButtonPrimary, Position: clearButton.Bounds.Center(),
	})
	h.SendPointer(core.PointerEvent{
		Phase: core.PointerMove, Type: core.PointerMouse, PointerID: core.MousePointerID,
		Primary: true, Position: clearButton.Bounds.Center(),
	})
	if len(changes) != 0 {
		t.Fatalf("non-primary/non-down pointer cleared text: %v", changes)
	}

	focusBeforeSemantic := h.FocusedNode()
	visibleBeforeSemantic := h.FocusVisible()
	if !h.PerformAction("field/clear", "activate", "") {
		t.Fatal("semantic clear activation was rejected")
	}
	h.Settle()
	if !slices.Equal(changes, []string{""}) || h.FocusedNode() != focusBeforeSemantic || h.FocusVisible() != visibleBeforeSemantic {
		t.Fatalf("semantic clear changes=%v focus=%d/%d visible=%v/%v", changes,
			h.FocusedNode(), focusBeforeSemantic, h.FocusVisible(), visibleBeforeSemantic)
	}
	requireTextInputHealthy(t, h)
}

func TestTextFieldClearFocusesPreviouslyUnfocusedInput(t *testing.T) {
	t.Parallel()
	value := core.NewState("abc")
	h := newTextInputHeadless(t, core.Func(func(cx *core.Cx) core.Element {
		return widgets.TextField(value.Get(cx)).ID("field").Clearable(true).
			OnChange(func(_ *core.Cx, next string) { value.Set(next) }).Element()
	}))
	clearButton := mustInspectTextInput(t, h, "field/clear")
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
	input := mustInspectTextInput(t, h, "field/input")
	if h.FocusedNode() != input.NodeID || !h.FocusVisible() {
		t.Fatalf("unfocused clear focus=%d visible=%v, want %d/true", h.FocusedNode(), h.FocusVisible(), input.NodeID)
	}
	requireTextInputHealthy(t, h)
}

func TestTextFieldClearRejectsSecondaryTouch(t *testing.T) {
	t.Parallel()
	value := core.NewState("abc")
	var changes []string
	h := newTextInputHeadless(t, core.Func(func(cx *core.Cx) core.Element {
		return widgets.TextField(value.Get(cx)).ID("field").Clearable(true).
			OnChange(func(_ *core.Cx, next string) {
				changes = append(changes, next)
				value.Set(next)
			}).Element()
	}))
	h.Settle()
	clearButton := mustInspectTextInput(t, h, "field/clear")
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
	h.Settle()
	if len(changes) != 0 || value.Peek() != "abc" {
		t.Fatalf("secondary touch cleared field: changes=%v value=%q", changes, value.Peek())
	}
	requireTextInputHealthy(t, h)
}

func TestTextFieldOuterWhitespaceFallbackFocus(t *testing.T) {
	t.Parallel()
	h := newTextInputHeadless(t, widgets.TextField("abc").ID("field").
		Style(core.NewStyle().Width(180).Build()).
		Trailing(core.Div().ID("accessory").Style(core.NewStyle().Width(24).Height(20).Build())).Element())
	h.Settle()
	if err := h.ClickPath("field/accessory"); err != nil {
		t.Fatalf("ClickPath(field/accessory): %v", err)
	}
	input := mustInspectTextInput(t, h, "field/input")
	if h.FocusedNode() != input.NodeID || !h.FocusVisible() {
		t.Fatalf("outer accessory fallback focus=%d visible=%v, want %d/true", h.FocusedNode(), h.FocusVisible(), input.NodeID)
	}
	h.Blur()
	h.Settle()
	if err := h.ClickPath("field/input"); err != nil {
		t.Fatal(err)
	}
	if h.FocusedNode() != input.NodeID || h.FocusVisible() {
		t.Fatalf("inner padding click focus=%d visible=%v, want %d/false", h.FocusedNode(), h.FocusVisible(), input.NodeID)
	}
	requireTextInputHealthy(t, h)
}

func TestTextFieldSelectionPasteSubmitScrollAndEditEndCallbacks(t *testing.T) {
	t.Parallel()
	value := core.NewState("abc")
	controller := core.NewScrollController()
	action := core.NewAction("field.submit.callback", core.Mutate)
	var order []string
	selections := 0
	editEnds := 0
	scrolls := 0
	pasted := ""
	app := core.NewApp()
	app.On(action.Handle(func(*core.Cx) error {
		order = append(order, "action")
		return nil
	}))
	h := dev.NewHeadlessApp(app,
		dev.WithSize(520, 420),
		dev.WithVerifyIncremental(true),
		dev.WithRoot(core.Func(func(cx *core.Cx) core.Element {
			return core.Column(
				widgets.TextField(value.Get(cx)).ID("callbacks").Clearable(true).
					Style(core.NewStyle().Width(120).Build()).
					ScrollController(controller).OnScroll(func(*core.Cx, core.ScrollInfo) { scrolls++ }).
					OnSelectionChange(func(*core.Cx, core.TextSelection) { selections++ }).
					OnEditEnd(func(*core.Cx, core.EditEndEvent) { editEnds++ }).
					OnPaste(func(_ *core.Cx, event core.PasteEvent) bool {
						pasted = event.Text
						return true
					}).
					OnChange(func(_ *core.Cx, next string) { value.Set(next) }).
					OnSubmit(func(*core.Cx) { order = append(order, "submit") }).Action(action).Element(),
				widgets.Button("Next").ID("callback-next").Element(),
			)
		})),
	)
	t.Cleanup(h.Close)
	focusTextInput(t, h, "callbacks/input")
	h.SelectText(0, 1)
	h.Settle()
	if selections == 0 {
		t.Fatal("OnSelectionChange was not called")
	}
	if err := h.SetClipboardText("clip"); err != nil {
		t.Fatal(err)
	}
	sendTextInputKey(t, h, "mod-v")
	if pasted != "clip" {
		t.Fatalf("OnPaste text = %q, want clip", pasted)
	}
	requireTextInputValue(t, h, "callbacks/input", "abc")
	h.Press(core.KeyEnter)
	if !slices.Equal(order, []string{"submit", "action"}) {
		t.Fatalf("TextField submit order = %v", order)
	}
	value.Set("a very long single-line value that overflows")
	h.Settle()
	if !controller.Attached() {
		t.Fatal("TextField ScrollController was not attached")
	}
	next := mustInspectTextInput(t, h, "callback-next")
	h.Focus(next.NodeID)
	h.Settle()
	if editEnds != 1 {
		t.Fatalf("OnEditEnd calls = %d, want 1", editEnds)
	}
	requireTextInputHealthy(t, h)
}

func TestTextFieldIMEPreeditAndCommit(t *testing.T) {
	t.Parallel()
	value := core.NewState("a")
	var changes []string
	h := newTextInputHeadless(t, core.Func(func(cx *core.Cx) core.Element {
		return widgets.TextField(value.Get(cx)).ID("field").OnChange(func(_ *core.Cx, next string) {
			changes = append(changes, next)
			value.Set(next)
		}).Element()
	}))
	focusTextInput(t, h, "field/input")
	h.SendPreedit("ni", 2)
	h.Settle()
	if len(changes) != 0 {
		t.Fatalf("TextField preedit emitted OnChange: %v", changes)
	}
	ime, ok := h.IMEState()
	if !ok {
		t.Fatal("TextField IME session unavailable")
	}
	h.SendIMECommit(dev.IMECommit{Session: ime.Session, FromComposition: true, Text: "好"})
	h.Settle()
	requireTextInputValue(t, h, "field/input", "a好")
	if !slices.Equal(changes, []string{"a好"}) {
		t.Fatalf("TextField IME changes=%v", changes)
	}
	requireTextInputHealthy(t, h)
}
