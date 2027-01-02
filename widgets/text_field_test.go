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
	requireTextInputValue(t, h, "swap/input", "internal?")
	useExternal.Set(true)
	h.Settle()
	requireTextInputValue(t, h, "swap/input", "internal?")
	h.SelectText(len("internal?"), len("internal?"))
	h.Type("$")
	requireTextInputValue(t, h, "swap/input", "internal?$")
	useExternal.Set(false)
	h.Settle()
	requireTextInputValue(t, h, "swap/input", "internal?")
	// Undo must restore the pre-swap edit recorded on the original mount-owned state.
	sendTextInputKey(t, h, "mod-z")
	requireTextInputValue(t, h, "swap/input", "internal")
	requireTextInputHealthy(t, h)
}

func TestTextFieldStableSlotsAndClearPointerProtocol(t *testing.T) {
	t.Parallel()
	value := core.NewState("abc")
	showLeading := core.NewState(false)
	readOnly := core.NewState(false)
	disabled := core.NewState(false)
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
			ReadOnly(readOnly.Get(cx)).Disabled(disabled.Get(cx)).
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
	assertClearButtonSemantics(t, h, "field/clear", "Clear")
	originalNode := input.NodeID
	originalTrailing := trailingRef.NodeID()
	if h.FocusedNode() != originalNode || h.FocusVisible() {
		t.Fatalf("mouse input focus = %d visible %v, want %d/false", h.FocusedNode(), h.FocusVisible(), originalNode)
	}
	imeBefore, imeOK := h.IMEState()
	if !imeOK || imeBefore.Active || imeBefore.Session == 0 {
		t.Fatalf("non-composing IME before clear = %+v ok=%v", imeBefore, imeOK)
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
	if !slices.Equal(changes, []string{""}) || editEnds != 0 {
		t.Fatalf("PointerUp duplicated clear or ended edit: changes=%v editEnds=%d", changes, editEnds)
	}
	assertNoClearButton(t, h, "field/clear")
	if imeAfter, ok := h.IMEState(); !ok || imeAfter.Session != imeBefore.Session {
		t.Fatalf("non-composing clear rotated IME session: before=%+v after=%+v ok=%v", imeBefore, imeAfter, ok)
	}
	sendTextInputKey(t, h, "mod-z")
	requireTextInputValue(t, h, "field/input", "abc")
	mustInspectTextInput(t, h, "field/clear")
	_, undoCaret, undoAnchor, _ := h.FieldTextPath("field/input")
	if undoCaret != caret || undoAnchor != anchor {
		t.Fatalf("undo selection = %d/%d, want %d/%d", undoCaret, undoAnchor, caret, anchor)
	}
	sendTextInputKey(t, h, "mod-shift-z")
	requireTextInputValue(t, h, "field/input", "")
	assertNoClearButton(t, h, "field/clear")
	sendTextInputKey(t, h, "mod-z")
	h.Settle()
	mustInspectTextInput(t, h, "field/clear")

	readOnly.Set(true)
	h.Settle()
	assertNoClearButton(t, h, "field/clear")
	readOnly.Set(false)
	h.Settle()
	mustInspectTextInput(t, h, "field/clear")

	disabled.Set(true)
	h.Settle()
	assertNoClearButton(t, h, "field/clear")
	disabled.Set(false)
	h.Settle()
	mustInspectTextInput(t, h, "field/clear")
	focusTextInput(t, h, "field/input")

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
	assertClearButtonSemantics(t, h, "field/clear", "Clear")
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
	assertNoClearButton(t, h, "field/clear")
	requireTextInputHealthy(t, h)
}

func TestTextFieldClearFocusesPreviouslyUnfocusedInput(t *testing.T) {
	t.Parallel()
	t.Run("default_focuses_input", func(t *testing.T) {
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
	})

	t.Run("on_change_focus_other_wins", func(t *testing.T) {
		t.Parallel()
		value := core.NewState("abc")
		otherRef := core.NewRef()
		h := newTextInputHeadless(t, core.Func(func(cx *core.Cx) core.Element {
			return core.Column(
				widgets.TextField(value.Get(cx)).ID("field").Clearable(true).
					OnChange(func(ecx *core.Cx, next string) {
						value.Set(next)
						otherRef.Focus(ecx)
					}).Element(),
				widgets.Button("Other").ID("other").Ref(otherRef).Element(),
			)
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
		if h.FocusedNode() != otherRef.NodeID() {
			t.Fatalf("OnChange Focus(other) overridden by default clear focus: got %d, want %d",
				h.FocusedNode(), otherRef.NodeID())
		}
		requireTextInputHealthy(t, h)
	})

	t.Run("on_change_blur_wins", func(t *testing.T) {
		t.Parallel()
		value := core.NewState("abc")
		h := newTextInputHeadless(t, core.Func(func(cx *core.Cx) core.Element {
			return widgets.TextField(value.Get(cx)).ID("field").Clearable(true).
				OnChange(func(ecx *core.Cx, next string) {
					value.Set(next)
					ecx.Blur()
				}).Element()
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
		if h.FocusedNode() != 0 {
			t.Fatalf("OnChange Blur overridden by default clear focus: got %d, want 0", h.FocusedNode())
		}
		requireTextInputHealthy(t, h)
	})
}

func TestTextFieldExternalClearNotifiesSelectionChange(t *testing.T) {
	t.Parallel()
	external := core.NewTextFieldState("")
	var selections []core.TextSelection
	h := newTextInputHeadless(t, widgets.TextField("hello").ID("ext-clear").State(external).Clearable(true).
		OnSelectionChange(func(_ *core.Cx, sel core.TextSelection) {
			selections = append(selections, sel)
		}).Element())
	external.SetSelection(core.TextSelection{Anchor: 1, Focus: 4})
	h.Settle()
	selections = nil
	if !h.PerformAction("ext-clear/clear", "activate", "") {
		t.Fatal("external semantic clear rejected")
	}
	h.Settle()
	if external.PeekText() != "" {
		t.Fatalf("external text after clear = %q, want empty", external.PeekText())
	}
	want := []core.TextSelection{core.CollapsedSelection(0)}
	if !slices.Equal(selections, want) {
		t.Fatalf("external clear selections = %+v, want %+v", selections, want)
	}
	requireTextInputHealthy(t, h)
}

type accessoryCounterComp struct {
	id     string
	mounts *int
	count  *core.State[int]
}

func newAccessoryCounterComp(id string, mounts *int) func(*core.InitContext) *accessoryCounterComp {
	return func(*core.InitContext) *accessoryCounterComp {
		return &accessoryCounterComp{
			id:     id,
			mounts: mounts,
			count:  core.NewState(0),
		}
	}
}

func (c *accessoryCounterComp) OnMount(*core.Cx) { *c.mounts++ }

func (c *accessoryCounterComp) Build(cx *core.Cx) core.Element {
	n := c.count.Get(cx)
	return widgets.Button(string(rune('0' + n))).ID(c.id).OnClick(func(*core.Cx) {
		c.count.Set(n + 1)
	}).Element()
}

func TestTextFieldAccessoryKeyPreservationAndSlotIsolation(t *testing.T) {
	t.Parallel()
	t.Run("user_key_change_remounts_accessory_and_resets_state", func(t *testing.T) {
		t.Parallel()
		keyName := core.NewState("a")
		mounts := 0
		h := newTextInputHeadless(t, core.Func(func(cx *core.Cx) core.Element {
			k := keyName.Get(cx)
			return widgets.TextField("abc").ID("field").Clearable(true).
				Leading(core.Keyed(k, core.Mount(newAccessoryCounterComp("lead-cnt", &mounts)))).
				Element()
		}))
		if mounts != 1 {
			t.Fatalf("initial leading mounts = %d, want 1", mounts)
		}
		if err := h.ClickPath("field/lead-cnt"); err != nil {
			t.Fatalf("ClickPath(field/lead-cnt): %v", err)
		}
		if sem, ok := h.Find("field/lead-cnt"); !ok || sem.Label() != "1" {
			t.Fatalf("leading counter after click = ok=%v label=%q, want 1", ok, sem.Label())
		}

		keyName.Set("b")
		h.Settle()
		if mounts != 2 {
			t.Fatalf("key change did not remount leading accessory: mounts=%d, want 2", mounts)
		}
		if sem, ok := h.Find("field/lead-cnt"); !ok || sem.Label() != "0" {
			t.Fatalf("remounted leading counter did not reset: ok=%v label=%q, want 0", ok, sem.Label())
		}
		requireTextInputHealthy(t, h)
	})

	t.Run("same_key_in_leading_and_trailing_stays_isolated", func(t *testing.T) {
		t.Parallel()
		value := core.NewState("abc")
		leadMounts, trailMounts := 0, 0
		h := newTextInputHeadless(t, core.Func(func(cx *core.Cx) core.Element {
			return widgets.TextField(value.Get(cx)).ID("field").Clearable(true).
				Leading(core.Keyed("same", core.Mount(newAccessoryCounterComp("lead-same", &leadMounts)))).
				Trailing(core.Keyed("same", core.Mount(newAccessoryCounterComp("trail-same", &trailMounts)))).
				OnChange(func(_ *core.Cx, next string) { value.Set(next) }).
				Element()
		}))
		leadNode := mustInspectTextInput(t, h, "field/lead-same").NodeID
		trailNode := mustInspectTextInput(t, h, "field/trail-same").NodeID
		if leadNode == trailNode || leadMounts != 1 || trailMounts != 1 {
			t.Fatalf("same-key slots collided: lead=%d(%d) trail=%d(%d)", leadNode, leadMounts, trailNode, trailMounts)
		}
		if err := h.ClickPath("field/lead-same"); err != nil {
			t.Fatal(err)
		}
		// Toggle Clear button visibility and confirm both slots preserve identity and independent state.
		value.Set("")
		h.Settle()
		value.Set("xyz")
		h.Settle()
		if mustInspectTextInput(t, h, "field/lead-same").NodeID != leadNode ||
			mustInspectTextInput(t, h, "field/trail-same").NodeID != trailNode ||
			leadMounts != 1 || trailMounts != 1 {
			t.Fatalf("same-key slots remounted across clear toggle: mounts=%d/%d", leadMounts, trailMounts)
		}
		leadSem, okL := h.Find("field/lead-same")
		trailSem, okT := h.Find("field/trail-same")
		if !okL || !okT || leadSem.Label() != "1" || trailSem.Label() != "0" {
			t.Fatalf("same-key slot states leaked: lead=%q(%v) trail=%q(%v)", leadSem.Label(), okL, trailSem.Label(), okT)
		}
		requireTextInputHealthy(t, h)
	})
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

func TestTextFieldFocusDelegateAndAccessories(t *testing.T) {
	t.Parallel()
	t.Run("delegate_and_static_accessory", func(t *testing.T) {
		t.Parallel()
		fieldRef := core.NewRef()
		h := newTextInputHeadless(t, core.Column(
			widgets.TextField("abc").ID("field").Ref(fieldRef).
				Style(core.NewStyle().Width(220).Build()).
				Leading(core.Div().ID("lead-decor").Style(core.NewStyle().Width(20).Height(18).Build())).
				Trailing(core.Div().ID("trail-decor").Style(core.NewStyle().Width(24).Height(18).Build())).
				Element(),
			widgets.Button("Focus Field").ID("focus-btn").OnClick(func(cx *core.Cx) {
				fieldRef.Focus(cx)
			}).Element(),
		))
		root := mustInspectTextInputRoot(t, h, "field")
		input := mustInspectTextInput(t, h, "field/input")
		if slices.Contains(h.FocusOrder(), root.NodeID) {
			t.Fatalf("delegate host root %d must not be a Tab stop: %v", root.NodeID, h.FocusOrder())
		}
		if err := h.ClickPath("focus-btn"); err != nil {
			t.Fatalf("ClickPath(focus-btn): %v", err)
		}
		if h.FocusedNode() != input.NodeID || !h.FocusVisible() {
			t.Fatalf("Ref.Focus focus=%d visible=%v, want %d/true", h.FocusedNode(), h.FocusVisible(), input.NodeID)
		}

		h.Blur()
		h.Settle()
		if err := h.ClickPath("field/trail-decor"); err != nil {
			t.Fatalf("ClickPath(field/trail-decor): %v", err)
		}
		if h.FocusedNode() != input.NodeID || h.FocusVisible() {
			t.Fatalf("static trailing focus=%d visible=%v, want %d/false", h.FocusedNode(), h.FocusVisible(), input.NodeID)
		}

		h.Blur()
		h.Settle()
		if err := h.ClickPath("field/lead-decor"); err != nil {
			t.Fatalf("ClickPath(field/lead-decor): %v", err)
		}
		if h.FocusedNode() != input.NodeID || h.FocusVisible() {
			t.Fatalf("static leading focus=%d visible=%v, want %d/false", h.FocusedNode(), h.FocusVisible(), input.NodeID)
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
	})

	t.Run("interactive_leading_and_trailing_buttons", func(t *testing.T) {
		t.Parallel()
		leadClicks := 0
		copyClicks := 0
		h := newTextInputHeadless(t, widgets.TextField("x").ID("field").
			Style(core.NewStyle().Width(280).Build()).
			Leading(widgets.Button("Prefix").ID("lead-btn").OnClick(func(*core.Cx) { leadClicks++ }).Element()).
			Trailing(widgets.Button("Copy").ID("copy-btn").OnClick(func(*core.Cx) { copyClicks++ }).Element()).
			Element())
		input := focusTextInput(t, h, "field/input")
		copyBtn := mustInspectTextInput(t, h, "field/copy-btn")
		leadBtn := mustInspectTextInput(t, h, "field/lead-btn")

		if err := h.ClickPath("field/copy-btn"); err != nil {
			t.Fatalf("ClickPath(field/copy-btn): %v", err)
		}
		if copyClicks != 1 || h.FocusedNode() != copyBtn.NodeID || h.FocusedNode() == input {
			t.Fatalf("trailing button click=%d focus=%d want 1/%d (not input %d)",
				copyClicks, h.FocusedNode(), copyBtn.NodeID, input)
		}

		focusTextInput(t, h, "field/input")
		if err := h.ClickPath("field/lead-btn"); err != nil {
			t.Fatalf("ClickPath(field/lead-btn): %v", err)
		}
		if leadClicks != 1 || h.FocusedNode() != leadBtn.NodeID || h.FocusedNode() == input {
			t.Fatalf("leading button click=%d focus=%d want 1/%d (not input %d)",
				leadClicks, h.FocusedNode(), leadBtn.NodeID, input)
		}
		requireTextInputHealthy(t, h)
	})
}

func TestTextFieldControlSizesAndAccessorySpacing(t *testing.T) {
	t.Parallel()
	h := newTextInputHeadless(t, core.Column(
		core.WithControlSize(core.ControlSizeCompact, core.Row(
			widgets.Button("Ref").ID("btn-c").Element(),
			widgets.TextField("plain").ID("tf-c").Element(),
			widgets.TextField("clear").ID("tf-clear-c").Clearable(true).Element(),
			widgets.SearchField("query").ID("sf-c").Element(),
		)),
		core.WithControlSize(core.ControlSizeRegular, core.Row(
			widgets.Button("Ref").ID("btn-r").Element(),
			widgets.TextField("plain").ID("tf-r").Element(),
			widgets.TextField("clear").ID("tf-clear-r").Clearable(true).Element(),
			widgets.SearchField("query").ID("sf-r").Element(),
		)),
		core.WithControlSize(core.ControlSizeLarge, core.Row(
			widgets.Button("Ref").ID("btn-l").Element(),
			widgets.TextField("plain").ID("tf-l").Element(),
			widgets.TextField("clear").ID("tf-clear-l").Clearable(true).Element(),
			widgets.SearchField("query").ID("sf-l").Element(),
		)),
		widgets.TextField("spaced").ID("spaced").Clearable(true).
			Style(core.NewStyle().Width(240).Build()).
			Leading(core.Div().ID("lead").Style(core.NewStyle().Width(14).Height(14).Build())).
			Trailing(core.Div().ID("trail").Style(core.NewStyle().Width(14).Height(14).Build())).
			Element(),
	))

	for _, tc := range []struct {
		id    string
		wantH float32
	}{
		{"btn-c", 24},
		{"tf-c", 24},
		{"tf-clear-c", 24},
		{"sf-c", 24},
		{"btn-r", 30},
		{"tf-r", 30},
		{"tf-clear-r", 30},
		{"sf-r", 30},
		{"btn-l", 38},
		{"tf-l", 38},
		{"tf-clear-l", 38},
		{"sf-l", 38},
	} {
		info := mustInspectTextInputRoot(t, h, tc.id)
		if info.Bounds.Height != tc.wantH {
			t.Fatalf("%s height = %v, want %v", tc.id, info.Bounds.Height, tc.wantH)
		}
	}

	spacedRoot := mustInspectTextInputRoot(t, h, "spaced")
	lead := mustInspectTextInput(t, h, "spaced/lead")
	trail := mustInspectTextInput(t, h, "spaced/trail")
	if spacedRoot.Style.GapX <= 0 {
		t.Fatalf("root GapX = %v, want > 0", spacedRoot.Style.GapX)
	}
	if lead.Bounds.X <= spacedRoot.Bounds.X+1 {
		t.Fatalf("leading X=%v touches 1px left border at %v", lead.Bounds.X, spacedRoot.Bounds.X+1)
	}
	if trail.Bounds.X+trail.Bounds.Width >= spacedRoot.Bounds.X+spacedRoot.Bounds.Width-1 {
		t.Fatalf("trailing right=%v touches 1px right border at %v",
			trail.Bounds.X+trail.Bounds.Width, spacedRoot.Bounds.X+spacedRoot.Bounds.Width-1)
	}

	searchRoot := mustInspectTextInputRoot(t, h, "sf-r")
	searchClear := mustInspectTextInput(t, h, "sf-r/clear")
	if searchClear.Bounds.X+searchClear.Bounds.Width >= searchRoot.Bounds.X+searchRoot.Bounds.Width-1 {
		t.Fatalf("search clear right=%v touches 1px right border at %v",
			searchClear.Bounds.X+searchClear.Bounds.Width, searchRoot.Bounds.X+searchRoot.Bounds.Width-1)
	}

	plainRoot := mustInspectTextInputRoot(t, h, "tf-r")
	plainInput := mustInspectTextInput(t, h, "tf-r/input")
	if plainInput.Bounds.X != plainRoot.Bounds.X+1 || plainInput.Bounds.Width != plainRoot.Bounds.Width-2 {
		t.Fatalf("plain input did not retain inner horizontal padding: root=%+v input=%+v", plainRoot.Bounds, plainInput.Bounds)
	}
	requireTextInputHealthy(t, h)
}

func TestTextFieldRTLLayoutAndHiDPIScale(t *testing.T) {
	t.Parallel()
	t.Run("rtl_mirroring_and_logical_padding", func(t *testing.T) {
		t.Parallel()
		h := newTextInputHeadless(t, widgets.TextField("abc").ID("rtl").Clearable(true).
			Style(core.NewStyle().Width(260).Build()).
			Leading(core.Div().ID("lead").Style(core.NewStyle().Width(16).Height(16).Build())).
			Trailing(core.Div().ID("trail").Style(core.NewStyle().Width(16).Height(16).Build())).
			Element(),
			dev.WithDirection(core.LayoutDirectionRightToLeft),
		)
		root := mustInspectTextInputRoot(t, h, "rtl")
		lead := mustInspectTextInput(t, h, "rtl/lead")
		input := mustInspectTextInput(t, h, "rtl/input")
		clearBtn := mustInspectTextInput(t, h, "rtl/clear")
		trail := mustInspectTextInput(t, h, "rtl/trail")
		if !(trail.Bounds.X < clearBtn.Bounds.X && clearBtn.Bounds.X < input.Bounds.X && input.Bounds.X < lead.Bounds.X) {
			t.Fatalf("RTL slot order mismatch: trail=%v clear=%v input=%v lead=%v",
				trail.Bounds.X, clearBtn.Bounds.X, input.Bounds.X, lead.Bounds.X)
		}
		if lead.Bounds.X+lead.Bounds.Width >= root.Bounds.X+root.Bounds.Width-1 {
			t.Fatalf("RTL leading touches right border: lead=%+v root=%+v", lead.Bounds, root.Bounds)
		}
		if trail.Bounds.X <= root.Bounds.X+1 {
			t.Fatalf("RTL trailing touches left border: trail=%+v root=%+v", trail.Bounds, root.Bounds)
		}
		requireTextInputHealthy(t, h)
	})

	t.Run("hidpi_scale_layout_and_surface_default_background", func(t *testing.T) {
		t.Parallel()
		customBg := core.RGB(0x223344)
		dark := core.DarkTheme()
		h := newTextInputHeadless(t, core.WithTheme(dark, core.Column(
			core.Div().ID("ref-raised").Style(core.NewStyle().Width(80).Height(30).Elevation(core.ElevationRaised).Build()),
			core.WithControlSize(core.ControlSizeCompact, widgets.SearchField("q").ID("hi-c").Element()),
			core.WithControlSize(core.ControlSizeRegular, widgets.TextField("plain").ID("hi-r").Clearable(true).Element()),
			widgets.TextField("raised").ID("hi-raised").Style(core.NewStyle().Elevation(core.ElevationRaised).Build()).Element(),
			core.WithControlSize(core.ControlSizeLarge, widgets.TextField("large").ID("hi-l").
				Style(core.NewStyle().Background(customBg).Build()).Element()),
			widgets.TextArea("one\ntwo").ID("hi-area").Rows(2).MaxRows(2).Element(),
		)),
			dev.WithScale(2),
		)
		for _, tc := range []struct {
			id    string
			wantH float32
		}{
			{"hi-c", 24},
			{"hi-r", 30},
			{"hi-l", 38},
		} {
			info := mustInspectTextInputRoot(t, h, tc.id)
			if info.Bounds.Height != tc.wantH {
				t.Fatalf("scale=2 %s height = %v, want %v", tc.id, info.Bounds.Height, tc.wantH)
			}
		}
		refRaised := mustInspectTextInputRoot(t, h, "ref-raised")
		raisedRoot := mustInspectTextInputRoot(t, h, "hi-raised")
		flatSurface := dark.Surface.Resolve(dark)
		if raisedRoot.Style.Background != refRaised.Style.Background || raisedRoot.Style.Background == flatSurface {
			t.Fatalf("DefaultBackground did not yield to ElevationRaised tonal lift: got=%+v ref=%+v flat=%+v",
				raisedRoot.Style.Background, refRaised.Style.Background, flatSurface)
		}
		overrideRoot := mustInspectTextInputRoot(t, h, "hi-l")
		if overrideRoot.Style.Background != customBg.Resolve(dark) {
			t.Fatalf("custom background override failed: got=%+v", overrideRoot.Style.Background)
		}
		img, err := h.Screenshot()
		if err != nil {
			t.Fatalf("scale=2 Screenshot: %v", err)
		}
		if img.Bounds().Dx() != 1040 || img.Bounds().Dy() != 840 {
			t.Fatalf("scale=2 screenshot size = %v, want 1040x840", img.Bounds())
		}
		requireTextInputHealthy(t, h)
	})
}

func TestTextInputAvoidsUnnecessaryStateTextSubscription(t *testing.T) {
	t.Parallel()
	t.Run("external_non_clearable_no_component_rebuild", func(t *testing.T) {
		t.Parallel()
		for _, kind := range []string{"field", "area"} {
			t.Run(kind, func(t *testing.T) {
				t.Parallel()
				external := core.NewTextFieldState("a")
				var root core.Element
				if kind == "field" {
					root = widgets.TextField("a").ID("plain").State(external).Element()
				} else {
					root = widgets.TextArea("a").ID("plain").State(external).Element()
				}
				h := newTextInputHeadless(t, root)
				focusTextInput(t, h, "plain/input")
				before := h.Counters()
				h.Type("b")
				h.Type("c")
				h.Settle()
				after := h.Counters()
				requireTextInputValue(t, h, "plain/input", "abc")
				if after.Renders != before.Renders {
					t.Fatalf("%s non-clearable external typing rebuilt component: renders %d -> %d",
						kind, before.Renders, after.Renders)
				}
				requireTextInputHealthy(t, h)
			})
		}
	})

	t.Run("external_clearable_tracks_empty_transitions", func(t *testing.T) {
		t.Parallel()
		external := core.NewTextFieldState("")
		h := newTextInputHeadless(t, widgets.TextField("").ID("clr").State(external).Clearable(true).Element())
		assertNoClearButton(t, h, "clr/clear")
		focusTextInput(t, h, "clr/input")
		h.Type("x")
		mustInspectTextInput(t, h, "clr/clear")
		h.Press(core.KeyBackspace)
		assertNoClearButton(t, h, "clr/clear")
		requireTextInputHealthy(t, h)
	})

	t.Run("strict_rejection_no_component_rebuild", func(t *testing.T) {
		t.Parallel()
		h := newTextInputHeadless(t, widgets.TextField("a").ID("strict").Clearable(true).
			OnChange(func(*core.Cx, string) {}).Element())
		focusTextInput(t, h, "strict/input")
		before := h.Counters()
		h.Type("!")
		h.Settle()
		after := h.Counters()
		requireTextInputValue(t, h, "strict/input", "a")
		if after.Renders != before.Renders {
			t.Fatalf("strict rejected typing rebuilt component: renders %d -> %d", before.Renders, after.Renders)
		}
		requireTextInputHealthy(t, h)
	})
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
	longText := "a very long single-line value that overflows horizontally"
	value.Set(longText)
	h.Settle()
	if !controller.Attached() {
		t.Fatal("TextField ScrollController was not attached")
	}
	h.SelectText(0, 0)
	h.Settle()
	startRect, okStart := h.QueryTextRect(0, 0)
	if !okStart {
		t.Fatal("QueryTextRect(0, 0) unavailable")
	}
	h.SelectText(len(longText), len(longText))
	h.Settle()
	scrolledStartRect, okAfter := h.QueryTextRect(0, 0)
	endRect, okEnd := h.QueryTextRect(len(longText), len(longText))
	input := mustInspectTextInput(t, h, "callbacks/input")
	if !okAfter || !okEnd || scrolledStartRect.X >= startRect.X || endRect.X < input.Bounds.X || endRect.X > input.Bounds.X+input.Bounds.Width {
		t.Fatalf("single-line trailing caret reveal failed: start=%+v after=%+v end=%+v input=%+v",
			startRect, scrolledStartRect, endRect, input.Bounds)
	}
	// Single-line EditableText tracks horizontal caret reveal via committedScrollX rather than vertical scrollCold callbacks.
	if scrolls != 0 {
		t.Fatalf("single-line TextField unexpectedly fired vertical OnScroll %d times", scrolls)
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
	t.Run("commit_accept", func(t *testing.T) {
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
	})
	runTextInputIMELifecycleMatrix(t, "field")
}
