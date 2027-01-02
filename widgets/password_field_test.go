package widgets_test

import (
	"errors"
	"slices"
	"testing"

	"github.com/linuxsong/ambi/agent"
	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/dev"
	"github.com/linuxsong/ambi/widgets"
)

func TestPasswordFieldBuilderNilSafetyAndIdentity(t *testing.T) {
	t.Parallel()

	t.Run("nil_receiver_chain", func(t *testing.T) {
		t.Parallel()
		var nilField *widgets.PasswordFieldElement
		if nilField.State(nil).Placeholder("p").Label("l").Disabled(true).ReadOnly(true).Invalid(true).
			InputFilter(nil).OnChange(nil).OnSelectionChange(nil).OnEditEnd(nil).OnPaste(nil).
			OnSubmit(nil).Action(nil).ScrollController(nil).OnScroll(nil).ScrollChain(core.ScrollChainContain).
			RevealToggle(false).Style(core.NewStyle().Opacity(1).Build()).
			Paint(core.PaintBindings{}).Ref(nil).Private().ID("id").ScopeID("scope").Key("key").
			GlobalKey(core.NewGlobalKey()).Element() != nil {
			t.Fatal("nil PasswordFieldElement chain must return nil")
		}
	})

	t.Run("frozen_element_and_canonical_paths", func(t *testing.T) {
		t.Parallel()
		styles := []core.Style{core.NewStyle().Width(200).Build()}
		builder := widgets.PasswordField("secret").ID("pw").Placeholder("Enter password").
			Style(styles...)
		frozen := builder.Element()
		styles[0] = core.NewStyle().Width(400).Build()
		builder.ID("mutated").Placeholder("Other").RevealToggle(false).Disabled(true)

		h := newTextInputHeadless(t, frozen)
		root := mustInspectTextInputRoot(t, h, "pw")
		if root.ExplicitID != "pw" || root.Bounds.Width != 200 {
			t.Fatalf("frozen root = id %q width %v, want pw/200", root.ExplicitID, root.Bounds.Width)
		}
		if _, err := dev.InspectPath(h, "pw/pw"); err == nil {
			t.Fatal("unexpected doubled root path pw/pw")
		}
		if _, err := dev.InspectPath(h, "mutated"); err == nil {
			t.Fatal("builder mutation after Element affected frozen ID")
		}
		input := mustInspectTextInput(t, h, "pw/input")
		toggle := mustInspectTextInput(t, h, "pw/toggle")
		if input.NodeID == root.NodeID || toggle.NodeID == root.NodeID || input.NodeID == toggle.NodeID {
			t.Fatalf("derived node IDs collided: root=%d input=%d toggle=%d", root.NodeID, input.NodeID, toggle.NodeID)
		}
		sem, ok := h.Find("pw/input")
		if !ok || sem.Role() != core.RoleTextField || !sem.Secure() || sem.Label() != "Enter password" {
			t.Fatalf("pw/input semantics = ok=%v role=%q secure=%v label=%q", ok, sem.Role(), sem.Secure(), sem.Label())
		}
		requireTextInputHealthy(t, h)

		// Full builder option chain (Invalid, InputFilter, ScrollChain, Paint, Private, ScopeID).
		hFull := newTextInputHeadless(t, widgets.PasswordField("s").
			ID("full").ScopeID("pwscope").Invalid(true).Private().
			InputFilter(func(ch core.TextEditChange) (string, core.TextSelection, bool) {
				return ch.NewText, ch.NewSelection, true
			}).
			ScrollChain(core.ScrollChainContain).Paint(core.PaintBindings{}).Element())
		mustInspectTextInputRoot(t, hFull, "pwscope/full")
		if fsem, ok := hFull.Find("pwscope/full/input"); !ok || !fsem.Invalid() || !fsem.Private() {
			t.Fatalf("full password chain semantic = ok=%v invalid=%v private=%v", ok, fsem.Invalid(), fsem.Private())
		}
		requireTextInputHealthy(t, hFull)
	})

	t.Run("anonymous_siblings_key_globalkey_and_unmount", func(t *testing.T) {
		t.Parallel()
		first := core.NewState("one")
		second := core.NewState("two")
		hAnon := newTextInputHeadless(t, core.Func(func(cx *core.Cx) core.Element {
			return core.Column(
				widgets.PasswordField(first.Get(cx)).OnChange(func(_ *core.Cx, next string) { first.Set(next) }).Element(),
				widgets.PasswordField(second.Get(cx)).OnChange(func(_ *core.Cx, next string) { second.Set(next) }).Element(),
			)
		}))
		order := hAnon.FocusOrder()
		// Each PasswordField has two focus stops: input + reveal toggle.
		if len(order) != 4 {
			t.Fatalf("anonymous focus order len = %d, want 4", len(order))
		}
		hAnon.Focus(order[0])
		hAnon.Type("!")
		hAnon.Focus(order[2])
		hAnon.Type("?")
		if first.Peek() != "one!" || second.Peek() != "two?" {
			t.Fatalf("anonymous values = %q / %q, want one! / two?", first.Peek(), second.Peek())
		}
		requireTextInputHealthy(t, hAnon)

		// GlobalKey migration preserves revealed state and internal text state; unmount invalidates ref.
		inLeft := core.NewState(true)
		mounted := core.NewState(true)
		val := core.NewState("pass")
		gk := core.NewGlobalKey()
		pwRef := core.NewRef()
		hMig := newTextInputHeadless(t, core.Func(func(cx *core.Cx) core.Element {
			if !mounted.Get(cx) {
				return core.Div()
			}
			pw := widgets.PasswordField(val.Get(cx)).ID("mig").Ref(pwRef).Key("k1").GlobalKey(gk).
				OnChange(func(_ *core.Cx, next string) { val.Set(next) }).Element()
			if inLeft.Get(cx) {
				return core.Row(core.Div(pw), core.Div())
			}
			return core.Row(core.Div(), core.Div(pw))
		}))
		if !hMig.PerformAction("mig/toggle", "activate", "") {
			t.Fatal("failed to reveal mig before migration")
		}
		hMig.Settle()
		inLeft.Set(false)
		hMig.Settle()
		if sem, ok := hMig.Find("mig/toggle"); !ok || sem.Label() != "Hide password" {
			t.Fatalf("GlobalKey migration lost revealed state: ok=%v label=%q", ok, sem.Label())
		}
		if !pwRef.NodeID().Valid() {
			t.Fatal("Ref invalid after GlobalKey migration")
		}
		mounted.Set(false)
		hMig.Settle()
		if pwRef.NodeID().Valid() {
			t.Fatalf("Ref remained valid after unmount: %d", pwRef.NodeID())
		}
		if _, err := dev.InspectPath(hMig, "mig"); err == nil {
			t.Fatal("unmounted PasswordField remained inspectable")
		}
		requireTextInputHealthy(t, hMig)
	})
}

func TestPasswordFieldControlledStrictAndExternalState(t *testing.T) {
	t.Parallel()

	t.Run("strict_accept_reject_rewrite_undo_redo_and_callbacks", func(t *testing.T) {
		t.Parallel()
		value := core.NewState("ab")
		var changes []string
		var order []string
		var selections int
		var editEnds int
		var pasted string
		controller := core.NewScrollController()
		action := core.NewAction("password.submit", core.Mutate)
		app := core.NewApp()
		app.On(action.Handle(func(*core.Cx) error {
			order = append(order, "action")
			return nil
		}))
		h := dev.NewHeadlessApp(app,
			dev.WithSize(520, 420),
			dev.WithRoot(core.Func(func(cx *core.Cx) core.Element {
				return core.Column(
					widgets.PasswordField(value.Get(cx)).ID("pw").
						Style(core.NewStyle().Width(160).Build()).
						ScrollController(controller).
						OnScroll(func(*core.Cx, core.ScrollInfo) {}).
						OnSelectionChange(func(*core.Cx, core.TextSelection) { selections++ }).
						OnEditEnd(func(*core.Cx, core.EditEndEvent) { editEnds++ }).
						OnPaste(func(_ *core.Cx, ev core.PasteEvent) bool {
							pasted = ev.Text
							return true
						}).
						OnSubmit(func(*core.Cx) { order = append(order, "submit") }).
						Action(action).
						OnChange(func(_ *core.Cx, next string) {
							changes = append(changes, next)
							switch next {
							case "ab!":
								// Reject.
							case "rewrite":
								value.Set("rewritten")
							default:
								value.Set(next)
							}
						}).Element(),
					widgets.Button("Next").ID("next").Element(),
				)
			})),
		)
		t.Cleanup(h.Close)

		focusTextInput(t, h, "pw/input")
		h.Type("!")
		if value.Peek() != "ab" || !slices.Equal(changes, []string{"ab!"}) {
			t.Fatalf("strict reject mismatch: val=%q changes=%v", value.Peek(), changes)
		}
		h.Type("c")
		if value.Peek() != "abc" {
			t.Fatalf("strict accept mismatch: val=%q, want abc", value.Peek())
		}
		sendTextInputKey(t, h, "mod-z")
		if value.Peek() != "ab" {
			t.Fatalf("strict undo mismatch: val=%q, want ab", value.Peek())
		}
		sendTextInputKey(t, h, "mod-shift-z")
		if value.Peek() != "abc" {
			t.Fatalf("strict redo mismatch: val=%q, want abc", value.Peek())
		}

		// Rewrite via select-all + type.
		sendTextInputKey(t, h, "mod-a")
		h.Type("rewrite")
		h.Settle()
		if value.Peek() != "rewritten" {
			t.Fatalf("strict rewrite mismatch: val=%q, want rewritten", value.Peek())
		}

		// Paste interceptor, submit + action, scroll controller, selection and editEnd callbacks.
		if err := h.SetClipboardText("clip-secret"); err != nil {
			t.Fatal(err)
		}
		sendTextInputKey(t, h, "mod-v")
		if pasted != "clip-secret" || value.Peek() != "rewritten" {
			t.Fatalf("OnPaste mismatch: pasted=%q val=%q", pasted, value.Peek())
		}
		h.Press(core.KeyEnter)
		if !slices.Equal(order, []string{"submit", "action"}) {
			t.Fatalf("submit/action order = %v", order)
		}
		if !controller.Attached() || selections == 0 {
			t.Fatalf("controller attached=%v selections=%d", controller.Attached(), selections)
		}
		nextBtn := mustInspectTextInput(t, h, "next")
		h.Focus(nextBtn.NodeID)
		h.Settle()
		if editEnds != 1 {
			t.Fatalf("editEnds = %d, want 1", editEnds)
		}
		requireTextInputHealthy(t, h)
	})

	t.Run("external_state_swap_and_restore_internal", func(t *testing.T) {
		t.Parallel()
		ext := core.NewTextFieldState("")
		declared := core.NewState("initial")
		useExt := core.NewState(true)
		var changes []string
		h := newTextInputHeadless(t, core.Func(func(cx *core.Cx) core.Element {
			var st *core.TextFieldState
			if useExt.Get(cx) {
				st = ext
			}
			return widgets.PasswordField(declared.Get(cx)).ID("pw").State(st).
				OnChange(func(_ *core.Cx, next string) {
					changes = append(changes, next)
					if !useExt.Peek() {
						declared.Set(next)
					}
				}).Element()
		}))
		if ext.PeekText() != "initial" {
			t.Fatalf("external initial sync = %q, want initial", ext.PeekText())
		}
		ext.SetText("programmatic")
		h.Settle()
		if ext.PeekText() != "programmatic" || len(changes) != 0 {
			t.Fatalf("programmatic external edit = %q changes=%v", ext.PeekText(), changes)
		}
		declared.Set("reset")
		h.Settle()
		if ext.PeekText() != "reset" {
			t.Fatalf("external value reset = %q, want reset", ext.PeekText())
		}

		// Switch to internal state, edit, swap back to external, then restore internal and Undo.
		useExt.Set(false)
		declared.Set("internal")
		h.Settle()
		focusTextInput(t, h, "pw/input")
		h.Type("1")
		if declared.Peek() != "internal1" {
			t.Fatalf("internal edit = %q, want internal1", declared.Peek())
		}
		useExt.Set(true)
		h.Settle()
		if ext.PeekText() != "internal1" {
			t.Fatalf("reattached external sync = %q, want internal1", ext.PeekText())
		}
		ext.SetSelection(core.CollapsedSelection(len("internal1")))
		h.Settle()
		h.Type("2")
		if ext.PeekText() != "internal12" {
			t.Fatalf("external edit = %q, want internal12", ext.PeekText())
		}
		useExt.Set(false)
		h.Settle()
		sendTextInputKey(t, h, "mod-z")
		if declared.Peek() != "internal" {
			t.Fatalf("restored internal undo = %q, want internal", declared.Peek())
		}
		requireTextInputHealthy(t, h)
	})
}

func TestPasswordFieldRevealToggleAndVisualMask(t *testing.T) {
	t.Parallel()

	t.Run("visual_mask_pointer_keyboard_semantic_and_strings", func(t *testing.T) {
		t.Parallel()
		ext := core.NewTextFieldState("")
		val := core.NewState("Secret99")
		customStrings := core.NewState(false)
		readOnly := core.NewState(false)
		disabled := core.NewState(false)
		editEnds := 0

		th := *core.LightTheme()
		th.Focus = core.RGB(0xff00aa)
		th.Background = core.White
		th.Surface = core.White
		th.Border = core.RGB(0xcccccc)

		customSet := widgets.NewStrings(widgets.Strings{
			ShowPassword: "Reveal secret",
			HidePassword: "Mask secret",
		})
		h := dev.NewHeadless(
			core.WithTheme(&th, core.Func(func(cx *core.Cx) core.Element {
				set := widgets.StringSet{}
				if customStrings.Get(cx) {
					set = customSet
				}
				return widgets.WithStrings(set, core.Div(
					widgets.PasswordField(val.Get(cx)).ID("pw").State(ext).
						ReadOnly(readOnly.Get(cx)).Disabled(disabled.Get(cx)).
						Style(core.NewStyle().Width(240).Build()).
						OnEditEnd(func(*core.Cx, core.EditEndEvent) { editEnds++ }).
						OnChange(func(_ *core.Cx, next string) { val.Set(next) }).
						Element(),
				).Style(core.NewStyle().Padding(16).Background(core.White).Build()))
			})),
			dev.WithSize(360, 140),
			dev.WithScale(1),
			dev.WithManualClock(),
		)
		t.Cleanup(h.Close)

		inputInfo := mustInspectTextInput(t, h, "pw/input")
		toggleInfo := mustInspectTextInput(t, h, "pw/toggle")
		if sem, ok := h.Find("pw/toggle"); !ok || sem.Role() != core.RoleButton || sem.Label() != "Show password" {
			t.Fatalf("default toggle semantics = ok=%v role=%q label=%q", ok, sem.Role(), sem.Label())
		}
		imgMasked, err := h.Screenshot()
		if err != nil {
			t.Fatalf("masked Screenshot: %v", err)
		}

		// Focus input by mouse and set a non-collapsed selection; edit once to seed undo stack.
		if err := h.ClickPath("pw/input"); err != nil {
			t.Fatal(err)
		}
		h.Type("!")
		ext.SetSelection(core.TextSelection{Anchor: 1, Focus: 5})
		h.Settle()
		origInputNode := mustInspectTextInput(t, h, "pw/input").NodeID
		if h.FocusedNode() != origInputNode || h.FocusVisible() {
			t.Fatalf("mouse input focus = %d visible=%v, want %d/false", h.FocusedNode(), h.FocusVisible(), origInputNode)
		}

		// Non-primary touch on toggle must NOT toggle reveal or move focus.
		// Place primary finger on the input itself so it does not blur the input first.
		toggleCenter := toggleInfo.Bounds.Center()
		inputCenter := inputInfo.Bounds.Center()
		h.SendPointer(core.PointerEvent{
			Phase: core.PointerDown, Type: core.PointerTouch, PointerID: 1,
			Primary: true, Button: core.PointerButtonPrimary, Buttons: core.PointerButtonsPrimary,
			Position: inputCenter,
		})
		h.SendPointer(core.PointerEvent{
			Phase: core.PointerDown, Type: core.PointerTouch, PointerID: 2,
			Primary: false, Button: core.PointerButtonPrimary, Buttons: core.PointerButtonsPrimary,
			Position: toggleCenter,
		})
		h.SendPointer(core.PointerEvent{
			Phase: core.PointerUp, Type: core.PointerTouch, PointerID: 2,
			Primary: false, Button: core.PointerButtonPrimary,
			Position: toggleCenter,
		})
		h.SendPointer(core.PointerEvent{
			Phase: core.PointerUp, Type: core.PointerTouch, PointerID: 1,
			Primary: true, Button: core.PointerButtonPrimary,
			Position: inputCenter,
		})
		h.Settle()
		if sem, ok := h.Find("pw/toggle"); !ok || sem.Label() != "Show password" {
			t.Fatalf("non-primary touch toggled reveal: ok=%v label=%q", ok, sem.Label())
		}
		if h.FocusedNode() != origInputNode {
			t.Fatalf("non-primary touch changed focus: %d != %d", h.FocusedNode(), origInputNode)
		}
		// Restore explicit selection after input touch above.
		ext.SetSelection(core.TextSelection{Anchor: 1, Focus: 5})
		h.Settle()

		// Chorded primary+secondary press (hold secondary, press & release primary, release secondary)
		// on toggle must NOT toggle reveal or arm click.
		h.SendPointer(core.PointerEvent{
			Phase: core.PointerDown, Type: core.PointerMouse, PointerID: core.MousePointerID,
			Primary: true, Button: core.PointerButtonSecondary, Buttons: core.PointerButtonsSecondary,
			Position: toggleCenter,
		})
		h.SendPointer(core.PointerEvent{
			Phase: core.PointerDown, Type: core.PointerMouse, PointerID: core.MousePointerID,
			Primary: true, Button: core.PointerButtonPrimary,
			Buttons:  core.PointerButtonsPrimary | core.PointerButtonsSecondary,
			Position: toggleCenter,
		})
		h.SendPointer(core.PointerEvent{
			Phase: core.PointerUp, Type: core.PointerMouse, PointerID: core.MousePointerID,
			Primary: true, Button: core.PointerButtonPrimary, Buttons: core.PointerButtonsSecondary,
			Position: toggleCenter,
		})
		h.SendPointer(core.PointerEvent{
			Phase: core.PointerUp, Type: core.PointerMouse, PointerID: core.MousePointerID,
			Primary: true, Button: core.PointerButtonSecondary,
			Position: toggleCenter,
		})
		h.Settle()
		if sem, ok := h.Find("pw/toggle"); !ok || sem.Label() != "Show password" {
			t.Fatalf("chorded press toggled reveal: ok=%v label=%q", ok, sem.Label())
		}

		// Pure secondary mouse button must pass through without toggling.
		h.SendPointer(core.PointerEvent{
			Phase: core.PointerDown, Type: core.PointerMouse, PointerID: core.MousePointerID,
			Primary: true, Button: core.PointerButtonSecondary, Buttons: core.PointerButtonsSecondary,
			Position: toggleCenter,
		})
		h.SendPointer(core.PointerEvent{
			Phase: core.PointerUp, Type: core.PointerMouse, PointerID: core.MousePointerID,
			Primary: true, Button: core.PointerButtonSecondary,
			Position: toggleCenter,
		})
		h.Settle()
		if sem, ok := h.Find("pw/toggle"); !ok || sem.Label() != "Show password" {
			t.Fatalf("secondary button toggled reveal: ok=%v label=%q", ok, sem.Label())
		}

		// Clean primary PointerDown + PointerUp toggles reveal while preserving NodeID,
		// text, selection, undo stack, and input focus with zero OnEditEnd and FocusVisible==false.
		h.SendPointer(core.PointerEvent{
			Phase: core.PointerDown, Type: core.PointerMouse, PointerID: core.MousePointerID,
			Primary: true, Button: core.PointerButtonPrimary, Buttons: core.PointerButtonsPrimary,
			Position: toggleCenter,
		})
		h.SendPointer(core.PointerEvent{
			Phase: core.PointerUp, Type: core.PointerMouse, PointerID: core.MousePointerID,
			Primary: true, Button: core.PointerButtonPrimary,
			Position: toggleCenter,
		})
		h.Settle()
		if sem, ok := h.Find("pw/toggle"); !ok || sem.Label() != "Hide password" {
			t.Fatalf("primary click did not reveal: ok=%v label=%q", ok, sem.Label())
		}
		if mustInspectTextInput(t, h, "pw/input").NodeID != origInputNode {
			t.Fatal("reveal toggle remounted input node")
		}
		if ext.PeekText() != "Secret99!" || ext.PeekSelection() != (core.TextSelection{Anchor: 1, Focus: 5}) {
			t.Fatalf("reveal lost text/selection: text=%q sel=%+v", ext.PeekText(), ext.PeekSelection())
		}
		if h.FocusedNode() != origInputNode || h.FocusVisible() || editEnds != 0 {
			t.Fatalf("reveal disturbed focus/editEnd: focus=%d visible=%v editEnds=%d", h.FocusedNode(), h.FocusVisible(), editEnds)
		}
		imgRevealed, err := h.Screenshot()
		if err != nil {
			t.Fatalf("revealed Screenshot: %v", err)
		}
		ix0, iy0 := int(inputInfo.Bounds.X), int(inputInfo.Bounds.Y)
		ix1, iy1 := int(inputInfo.Bounds.X+inputInfo.Bounds.Width), int(inputInfo.Bounds.Y+inputInfo.Bounds.Height)
		if regionPixelsEqual(imgMasked, imgRevealed, ix0, iy0, ix1, iy1) {
			t.Fatal("revealed text pixels must differ from masked dots")
		}
		tx0, ty0 := int(toggleInfo.Bounds.X), int(toggleInfo.Bounds.Y)
		tx1, ty1 := int(toggleInfo.Bounds.X+toggleInfo.Bounds.Width), int(toggleInfo.Bounds.Y+toggleInfo.Bounds.Height)
		if regionPixelsEqual(imgMasked, imgRevealed, tx0, ty0, tx1, ty1) {
			t.Fatal("toggle icon pixels must change between eye and eye-off")
		}

		// Undo remains intact across reveal toggle.
		sendTextInputKey(t, h, "mod-z")
		if ext.PeekText() != "Secret99" {
			t.Fatalf("undo after reveal = %q, want Secret99", ext.PeekText())
		}

		// Custom WithStrings updates toggle label dynamically in both states.
		customStrings.Set(true)
		h.Settle()
		if sem, ok := h.Find("pw/toggle"); !ok || sem.Label() != "Mask secret" {
			t.Fatalf("custom HidePassword label = ok=%v label=%q", ok, sem.Label())
		}

		// Semantic activate toggles without disturbing focus.
		focusBefore := h.FocusedNode()
		if !h.PerformAction("pw/toggle", "activate", "") {
			t.Fatal("semantic activate on toggle failed")
		}
		h.Settle()
		if sem, ok := h.Find("pw/toggle"); !ok || sem.Label() != "Reveal secret" {
			t.Fatalf("custom ShowPassword label = ok=%v label=%q", ok, sem.Label())
		}
		if h.FocusedNode() != focusBefore {
			t.Fatalf("semantic activate moved focus: %d -> %d", focusBefore, h.FocusedNode())
		}

		// Tab to toggle, trigger via Enter and Space, and verify no double focus ring on root.
		customStrings.Set(false)
		h.Settle()
		h.Press(core.KeyTab)
		if h.FocusedNode() != toggleInfo.NodeID || !h.FocusVisible() {
			t.Fatalf("Tab did not focus toggle: focus=%d visible=%v want %d/true",
				h.FocusedNode(), h.FocusVisible(), toggleInfo.NodeID)
		}
		imgToggleFocus, err := h.Screenshot()
		if err != nil {
			t.Fatalf("toggle focus Screenshot: %v", err)
		}
		rootInfo := mustInspectTextInputRoot(t, h, "pw")
		rx0, ry0 := int(rootInfo.Bounds.X), int(rootInfo.Bounds.Y)
		ry1 := int(rootInfo.Bounds.Y + rootInfo.Bounds.Height)
		midY := (ry0 + ry1) / 2
		// Outer root must NOT draw a second FocusRingWithin edge when toggle owns its own focus ring.
		if focusRingPixelPresent(imgToggleFocus, rx0-4, midY-2, rx0+2, midY+3) {
			t.Fatal("outer root painted a duplicate focus ring while toggle had focus")
		}
		if !focusRingPixelPresent(imgToggleFocus, tx0-4, ty0-4, tx1+4, ty1+4) {
			t.Fatal("focused toggle button did not paint its own focus ring")
		}
		h.Press(core.KeyEnter)
		if sem, ok := h.Find("pw/toggle"); !ok || sem.Label() != "Hide password" {
			t.Fatalf("Enter on toggle did not reveal: ok=%v label=%q", ok, sem.Label())
		}
		h.Press(core.KeySpace)
		if sem, ok := h.Find("pw/toggle"); !ok || sem.Label() != "Show password" {
			t.Fatalf("Space on toggle did not mask: ok=%v label=%q", ok, sem.Label())
		}

		// ReadOnly allows visual reveal while blocking edits.
		readOnly.Set(true)
		h.Settle()
		if !h.PerformAction("pw/toggle", "activate", "") {
			t.Fatal("ReadOnly blocked reveal toggle")
		}
		h.Settle()
		if sem, ok := h.Find("pw/toggle"); !ok || sem.Label() != "Hide password" {
			t.Fatalf("ReadOnly reveal label = ok=%v label=%q", ok, sem.Label())
		}
		readOnly.Set(false)
		h.Settle()

		// Disabled blocks toggle interaction and removes both input and toggle from focus order.
		disabled.Set(true)
		h.Settle()
		if order := h.FocusOrder(); len(order) != 0 {
			t.Fatalf("disabled PasswordField kept focus stops: %v", order)
		}
		if h.PerformAction("pw/toggle", "activate", "") {
			t.Fatal("disabled toggle accepted semantic activate")
		}
		h.SendPointer(core.PointerEvent{
			Phase: core.PointerDown, Type: core.PointerMouse, PointerID: core.MousePointerID,
			Primary: true, Button: core.PointerButtonPrimary, Buttons: core.PointerButtonsPrimary,
			Position: toggleCenter,
		})
		h.Settle()
		if sem, ok := h.Find("pw/toggle"); !ok || sem.Label() != "Hide password" {
			t.Fatalf("disabled toggle changed state: ok=%v label=%q", ok, sem.Label())
		}
		requireTextInputHealthy(t, h)
	})

	t.Run("reveal_toggle_false_sync_reset_zero_extra_frames_and_unmount_paths", func(t *testing.T) {
		t.Parallel()
		showToggle := core.NewState(true)
		h := newTextInputHeadless(t, core.Func(func(cx *core.Cx) core.Element {
			return widgets.PasswordField("Secret123").ID("pw").
				RevealToggle(showToggle.Get(cx)).Element()
		}), dev.WithVerifyIncremental(true))

		inputBounds := mustInspectTextInput(t, h, "pw/input").Bounds
		ix0, iy0 := int(inputBounds.X), int(inputBounds.Y)
		ix1, iy1 := int(inputBounds.X+inputBounds.Width), int(inputBounds.Y+inputBounds.Height)

		imgInitialMasked, err := h.Screenshot()
		if err != nil {
			t.Fatal(err)
		}

		// 1. Toggle off while revealed==false (exercises OnUnmount Peek()==false no-op branch).
		showToggle.Set(false)
		h.Frame()
		if _, err := dev.InspectPath(h, "pw/toggle"); err == nil {
			t.Fatal("toggle still mounted when RevealToggle(false)")
		}
		if err := h.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental after unrevealed hide: %v", err)
		}

		// 2. Re-enable toggle, reveal plaintext, then disable RevealToggle:
		// single Frame() must synchronously mask + reset revealed with 0 extra dirty frames.
		showToggle.Set(true)
		h.Settle()
		if !h.PerformAction("pw/toggle", "activate", "") {
			t.Fatal("failed to reveal")
		}
		h.Settle()
		if sem, ok := h.Find("pw/toggle"); !ok || sem.Label() != "Hide password" {
			t.Fatalf("expected revealed before hiding toggle: ok=%v label=%q", ok, sem.Label())
		}

		rendersBeforeHide := h.Counters().Renders
		showToggle.Set(false)
		h.Frame()
		rendersAfterOneFrame := h.Counters().Renders
		if rendersAfterOneFrame != rendersBeforeHide+1 {
			t.Fatalf("RevealToggle(false) took %d renders, want 1", rendersAfterOneFrame-rendersBeforeHide)
		}
		// Settling must trigger ZERO extra frames because parent unsubscribed revealed before OnUnmount Set(false).
		h.Settle()
		if h.Counters().Renders != rendersAfterOneFrame {
			t.Fatalf("RevealToggle(false) triggered extra dirty frames: %d -> %d",
				rendersAfterOneFrame, h.Counters().Renders)
		}
		if err := h.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental after RevealToggle(false): %v", err)
		}

		// Immediately re-enabling RevealToggle(true) MUST stay masked (no plaintext resurgence).
		showToggle.Set(true)
		h.Frame()
		if sem, ok := h.Find("pw/toggle"); !ok || sem.Label() != "Show password" {
			t.Fatalf("re-enabled toggle resurfaced plaintext: ok=%v label=%q", ok, sem.Label())
		}
		imgReenabled, err := h.Screenshot()
		if err != nil {
			t.Fatal(err)
		}
		if !regionPixelsEqual(imgInitialMasked, imgReenabled, ix0, iy0, ix1, iy1) {
			t.Fatal("re-enabled PasswordField pixels did not match masked dots")
		}
		if err := h.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental after RevealToggle(true): %v", err)
		}

		// 3. Closing headless window while revealed==true must cleanly execute OnUnmount without panic.
		hClose := dev.NewHeadless(widgets.PasswordField("CloseSecret").ID("pwc").Element(), dev.WithSize(300, 120))
		if !hClose.PerformAction("pwc/toggle", "activate", "") {
			t.Fatal("failed to reveal before close")
		}
		hClose.Settle()
		hClose.Close()
	})
}

func TestPasswordFieldSecurityAndPrivacyBarriers(t *testing.T) {
	t.Parallel()

	t.Run("barriers_in_both_masked_and_revealed_modes", func(t *testing.T) {
		t.Parallel()
		secret := core.NewState("TopSecret!")
		h := newTextInputHeadless(t, core.Func(func(cx *core.Cx) core.Element {
			return widgets.PasswordField(secret.Get(cx)).ID("pw").
				Style(core.NewStyle().Width(240).Build()).
				OnChange(func(_ *core.Cx, next string) { secret.Set(next) }).
				Element()
		}))
		h.App().SetAgentCapability(core.Sensitive)
		// Reference headless with a different secret to prove ScreenshotRedacted masks both identically.
		other := core.NewState("Different#")
		hOther := newTextInputHeadless(t, core.Func(func(cx *core.Cx) core.Element {
			return widgets.PasswordField(other.Get(cx)).ID("pw").
				Style(core.NewStyle().Width(240).Build()).
				Element()
		}))
		if !hOther.PerformAction("pw/toggle", "activate", "") {
			t.Fatal("failed to reveal reference field")
		}
		hOther.Settle()

		checkBarriers := func(mode string) {
			t.Helper()
			// 1. SemanticTree & AXTree: Secure==true, empty Value/ValueText.
			sem, ok := h.Find("pw/input")
			if !ok || !sem.Secure() || sem.Value() != "" || sem.ValueText() != "" {
				t.Fatalf("%s semantic barrier failed: ok=%v secure=%v val=%q valText=%q",
					mode, ok, sem.Secure(), sem.Value(), sem.ValueText())
			}
			ax := fieldAX(t, h, "pw/input")
			if ax.Value != "" || ax.ValueText != "" {
				t.Fatalf("%s AX leaked password: val=%q valText=%q", mode, ax.Value, ax.ValueText)
			}

			// 2. InspectPath redacted & FieldTextPath rejects plaintext.
			info := mustInspectTextInput(t, h, "pw/input")
			if info.Text == nil || !info.Text.Redacted || info.Text.Content != "" {
				t.Fatalf("%s InspectPath leaked text: %+v", mode, info.Text)
			}
			if txt, _, _, ok := h.FieldTextPath("pw/input"); ok || txt != "" {
				t.Fatalf("%s FieldTextPath leaked text: %q ok=%v", mode, txt, ok)
			}

			// 3. Copy/Cut blocked; Paste allowed.
			focusTextInput(t, h, "pw/input")
			if err := h.SetClipboardText("sentinel"); err != nil {
				t.Fatal(err)
			}
			sendTextInputKey(t, h, "mod-a")
			sendTextInputKey(t, h, "mod-c")
			if got := h.ClipboardData().Text; got != "sentinel" {
				t.Fatalf("%s Mod+C overwrote clipboard with %q", mode, got)
			}
			sendTextInputKey(t, h, "mod-x")
			if got := h.ClipboardData().Text; got != "sentinel" {
				t.Fatalf("%s Mod+X overwrote clipboard with %q", mode, got)
			}
			if err := h.SetClipboardText("Pasted"); err != nil {
				t.Fatal(err)
			}
			before := secret.Peek()
			sendTextInputKey(t, h, "mod-v")
			if secret.Peek() != "Pasted" {
				t.Fatalf("%s Mod+V did not paste: got %q, want Pasted", mode, secret.Peek())
			}
			secret.Set(before)
			h.Settle()

			// 4. IME preedit suppressed, IMEState redacted, direct text works.
			h.SendPreedit("ni", 2)
			h.Settle()
			ime, imeOK := h.IMEState()
			if !imeOK || !ime.Redacted || ime.Active || ime.Preedit != "" || ime.DocumentText != "" {
				t.Fatalf("%s IME barrier failed: %+v ok=%v", mode, ime, imeOK)
			}
			sendTextInputKey(t, h, "mod-a")
			h.Press(core.KeyRight)
			h.Type("Z")
			if secret.Peek() != before+"Z" {
				t.Fatalf("%s direct text failed: got %q, want %q", mode, secret.Peek(), before+"Z")
			}
			secret.Set(before)
			h.Settle()

			// 5. ScreenshotRedacted masks inner EditableText identically regardless of secret or reveal.
			red1, err := h.ScreenshotRedacted()
			if err != nil {
				t.Fatalf("%s ScreenshotRedacted: %v", mode, err)
			}
			red2, err := hOther.ScreenshotRedacted()
			if err != nil {
				t.Fatalf("%s hOther ScreenshotRedacted: %v", mode, err)
			}
			ib := info.Bounds
			x0, y0, x1, y1 := int(ib.X)+2, int(ib.Y)+2, int(ib.X+ib.Width)-2, int(ib.Y+ib.Height)-2
			if !regionPixelsEqual(red1, red2, x0, y0, x1, y1) {
				t.Fatalf("%s ScreenshotRedacted differed between distinct secrets", mode)
			}
			plainShot, err := h.Screenshot()
			if err != nil {
				t.Fatal(err)
			}
			if regionPixelsEqual(plainShot, red1, x0, y0, x1, y1) {
				t.Fatalf("%s ScreenshotRedacted did not mask input pixels", mode)
			}

			// 6. Agent set_value: rejected below CapSensitive, allowed with CapSensitive.
			cMutate := h.Agent()
			if _, err := cMutate.Hello(agent.HelloParams{
				Client:       "mutate-only",
				Capabilities: []string{agent.CapRead, agent.CapInteract, agent.CapMutate},
			}); err != nil {
				cMutate.Close()
				t.Fatalf("%s mutate Hello: %v", mode, err)
			}
			obsM, err := cMutate.Observe(agent.ObserveParams{})
			if err != nil {
				cMutate.Close()
				t.Fatalf("%s mutate Observe: %v", mode, err)
			}
			_, err = cMutate.Act(agent.ActParams{
				Rev: obsM.Rev, Target: "pw/input", Op: agent.OpSetValue, Value: []byte(`"blocked"`),
			})
			cMutate.Close()
			var agentErr *agent.Error
			if !errors.As(err, &agentErr) || agentErr.Code != agent.ErrDenied {
				t.Fatalf("%s mutate set_value err = %v, want ErrDenied", mode, err)
			}
			if secret.Peek() != before {
				t.Fatalf("%s denied set_value mutated secret to %q", mode, secret.Peek())
			}

			cSens := h.Agent()
			if _, err := cSens.Hello(agent.HelloParams{
				Client:       "sensitive",
				Capabilities: []string{agent.CapRead, agent.CapInteract, agent.CapMutate, agent.CapSensitive},
			}); err != nil {
				cSens.Close()
				t.Fatalf("%s sensitive Hello: %v", mode, err)
			}
			obsS, err := cSens.Observe(agent.ObserveParams{})
			if err != nil {
				cSens.Close()
				t.Fatalf("%s sensitive Observe: %v", mode, err)
			}
			res, err := cSens.Act(agent.ActParams{
				Rev: obsS.Rev, Target: "pw/input", Op: agent.OpSetValue, Value: []byte(`"AgentSet1"`),
			})
			cSens.Close()
			if err != nil || !res.OK || secret.Peek() != "AgentSet1" {
				t.Fatalf("%s sensitive set_value = (%+v, %v) secret=%q", mode, res, err, secret.Peek())
			}
			secret.Set(before)
			h.Settle()
		}

		checkBarriers("masked")
		if !h.PerformAction("pw/toggle", "activate", "") {
			t.Fatal("failed to toggle reveal")
		}
		h.Settle()
		checkBarriers("revealed")
		requireTextInputHealthy(t, h)
	})

	t.Run("same_slot_swap_to_text_field_isolates_undo_and_reveal", func(t *testing.T) {
		t.Parallel()
		isPassword := core.NewState(true)
		pwVal := core.NewState("secret")
		tfVal := core.NewState("public")
		h := newTextInputHeadless(t, core.Func(func(cx *core.Cx) core.Element {
			if isPassword.Get(cx) {
				return widgets.PasswordField(pwVal.Get(cx)).ID("slot").
					OnChange(func(_ *core.Cx, next string) { pwVal.Set(next) }).Element()
			}
			return widgets.TextField(tfVal.Get(cx)).ID("slot").
				OnChange(func(_ *core.Cx, next string) { tfVal.Set(next) }).Element()
		}))

		// Reveal and edit PasswordField to populate its internalState Undo stack.
		if !h.PerformAction("slot/toggle", "activate", "") {
			t.Fatal("failed to reveal PasswordField")
		}
		h.Settle()
		focusTextInput(t, h, "slot/input")
		h.Type("!")
		if pwVal.Peek() != "secret!" {
			t.Fatalf("password edit = %q, want secret!", pwVal.Peek())
		}

		// Swap same slot to TextField: Undo must NEVER surface "secret" or "secret!".
		isPassword.Set(false)
		h.Settle()
		focusTextInput(t, h, "slot/input")
		sendTextInputKey(t, h, "mod-z")
		requireTextInputValue(t, h, "slot/input", "public")
		if tfVal.Peek() != "public" {
			t.Fatalf("TextField leaked password via Undo: %q", tfVal.Peek())
		}

		// Swap back to PasswordField: must start cleanly masked.
		isPassword.Set(true)
		h.Settle()
		if sem, ok := h.Find("slot/toggle"); !ok || sem.Label() != "Show password" {
			t.Fatalf("remounted PasswordField kept stale revealed state: ok=%v label=%q", ok, sem.Label())
		}
		requireTextInputHealthy(t, h)
	})
}

func TestPasswordFieldFieldContextAndStates(t *testing.T) {
	t.Parallel()

	t.Run("field_relations_callbacks_and_inherited_readonly", func(t *testing.T) {
		t.Parallel()
		st := newFieldStates()
		val := core.NewState("abc")
		var seenChange, seenSubmit, seenEditEnd widgets.FieldContext
		h := newTextInputHeadless(t, core.Func(func(cx *core.Cx) core.Element {
			return core.Column(
				st.field(cx, "Password",
					widgets.PasswordField(val.Get(cx)).ID("pw").Placeholder("Hint").
						OnChange(func(ecx *core.Cx, next string) {
							seenChange = widgets.ReadFieldContext(ecx)
							val.Set(next)
						}).
						OnSubmit(func(ecx *core.Cx) {
							seenSubmit = widgets.ReadFieldContext(ecx)
						}).
						OnEditEnd(func(ecx *core.Cx, _ core.EditEndEvent) {
							seenEditEnd = widgets.ReadFieldContext(ecx)
						}).Element(),
				).Element(),
				widgets.Button("Other").ID("other").Element(),
			)
		}))

		st.errText.Set("Too weak")
		st.required.Set(true)
		h.Settle()

		inputAX := fieldAX(t, h, "pw/input")
		fieldAssertRelations(t, inputAX, 1, 1, "pw/input")
		if !inputAX.Invalid || !inputAX.Required || inputAX.Label != "Password" {
			t.Fatalf("pw/input Field integration mismatch: %+v", inputAX)
		}
		// Invalid state uses danger border on root.
		rootInfo := mustInspectTextInputRoot(t, h, "pw")
		if rootInfo.Style.BorderColor != core.LightTheme().Danger.Resolve(core.LightTheme()) {
			t.Fatalf("invalid border = %+v, want danger", rootInfo.Style.BorderColor)
		}
		// Toggle button must NOT inherit Field relations, invalid, or required.
		toggleAX := fieldAX(t, h, "pw/toggle")
		fieldAssertRelations(t, toggleAX, 0, 0, "pw/toggle")
		if toggleAX.Invalid || toggleAX.Required {
			t.Fatalf("pw/toggle leaked FieldContext: %+v", toggleAX)
		}

		// Callbacks must observe enclosing FieldContext.
		focusTextInput(t, h, "pw/input")
		h.Type("!")
		h.Press(core.KeyEnter)
		other := mustInspectTextInput(t, h, "other")
		h.Focus(other.NodeID)
		h.Settle()
		for name, fc := range map[string]widgets.FieldContext{
			"OnChange":  seenChange,
			"OnSubmit":  seenSubmit,
			"OnEditEnd": seenEditEnd,
		} {
			if !fc.Invalid || !fc.Required || fc.LabelRef == nil || fc.NoteRef == nil {
				t.Fatalf("%s did not observe enclosing FieldContext: %+v", name, fc)
			}
		}

		// InheritedReadOnly blocks text edits while permitting reveal toggle.
		st.readOnly.Set(true)
		h.Settle()
		focusTextInput(t, h, "pw/input")
		h.Type("x")
		if val.Peek() != "abc!" {
			t.Fatalf("Field.ReadOnly allowed edit: %q", val.Peek())
		}
		if !h.PerformAction("pw/toggle", "activate", "") {
			t.Fatal("Field.ReadOnly blocked reveal toggle")
		}
		h.Settle()
		if sem, ok := h.Find("pw/toggle"); !ok || sem.Label() != "Hide password" {
			t.Fatalf("Field.ReadOnly reveal label = ok=%v label=%q", ok, sem.Label())
		}
		requireTextInputHealthy(t, h)
	})

	t.Run("label_priority_and_control_sizes", func(t *testing.T) {
		t.Parallel()
		h := newTextInputHeadless(t, core.Column(
			widgets.Field("FieldLabel",
				widgets.PasswordField("").ID("explicit").Label("ExplicitLabel").Placeholder("Placeholder").Element(),
			).Element(),
			widgets.Field("FieldLabel",
				widgets.PasswordField("").ID("from-field").Placeholder("Placeholder").Element(),
			).Element(),
			widgets.PasswordField("").ID("from-placeholder").Placeholder("Placeholder").Element(),
			core.WithControlSize(core.ControlSizeCompact, core.Row(
				widgets.Button("C").ID("btn-c").Element(),
				widgets.PasswordField("x").ID("pw-c").Element(),
			)),
			core.WithControlSize(core.ControlSizeRegular, core.Row(
				widgets.Button("R").ID("btn-r").Element(),
				widgets.PasswordField("x").ID("pw-r").Element(),
			)),
			core.WithControlSize(core.ControlSizeLarge, core.Row(
				widgets.Button("L").ID("btn-l").Element(),
				widgets.PasswordField("x").ID("pw-l").Element(),
			)),
		))
		if ax := fieldAX(t, h, "explicit/input"); ax.Label != "ExplicitLabel" || len(ax.LabelledBy) != 0 {
			t.Fatalf("explicit label mismatch: label=%q labelledBy=%v", ax.Label, ax.LabelledBy)
		}
		if ax := fieldAX(t, h, "from-field/input"); ax.Label != "FieldLabel" || len(ax.LabelledBy) != 1 {
			t.Fatalf("field label mismatch: label=%q labelledBy=%v", ax.Label, ax.LabelledBy)
		}
		if sem, ok := h.Find("from-placeholder/input"); !ok || sem.Label() != "Placeholder" {
			t.Fatalf("placeholder label mismatch: ok=%v label=%q", ok, sem.Label())
		}
		for _, tc := range []struct {
			id    string
			wantH float32
		}{
			{"btn-c", 24},
			{"pw-c", 24},
			{"btn-r", 30},
			{"pw-r", 30},
			{"btn-l", 38},
			{"pw-l", 38},
		} {
			if info := mustInspectTextInputRoot(t, h, tc.id); info.Bounds.Height != tc.wantH {
				t.Fatalf("%s height = %v, want %v", tc.id, info.Bounds.Height, tc.wantH)
			}
		}
		requireTextInputHealthy(t, h)
	})
}
