package widgets_test

import (
	"slices"
	"testing"

	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/dev"
	"github.com/linuxsong/ambi/widgets"
)

func TestCheckboxCanonicalTriStateSwitchRTLAndFormEnter(t *testing.T) {
	t.Parallel()

	t.Run("checkbox_tristate_table_order_readonly_invalid_wrap_and_form_enter", func(t *testing.T) {
		t.Parallel()
		actCB := core.NewAction("cb.toggle", core.Mutate)
		var events []string
		formEnters := 0
		cbChecked := core.NewState(false)
		cbMixed := core.NewState(false)
		cbRef := core.NewRef()
		cbGK := core.NewGlobalKey()

		app := core.NewApp()
		app.On(actCB.Handle(func(*core.Cx) error {
			events = append(events, "action")
			return nil
		}))

		customBox := core.PartStyle{
			Base: core.NewStyle().
				HoverFunc(func(s *core.StyleBuilder) { s.Background(core.RGB(0x112233)) }).
				Build(),
		}

		h := dev.NewHeadlessApp(
			app,
			dev.WithSize(320, 360),
			dev.WithVerifyIncremental(true),
			dev.WithRoot(core.Func(func(cx *core.Cx) core.Element {
				return core.Column(
					// 1. Canonical 3-state transition target.
					widgets.Checkbox(cbChecked.Get(cx)).
						ID("cb-main").
						Text("Accept terms").
						Indeterminate(cbMixed.Get(cx)).
						OnToggle(func(_ *core.Cx, next bool) {
							if next {
								events = append(events, "toggle:true")
							} else {
								events = append(events, "toggle:false")
							}
						}).
						Action(actCB).
						Ref(cbRef).Private().ScopeID("cbs").Key("cbk").GlobalKey(cbGK).
						Paint(core.PaintBindings{}).Style(core.NewStyle().Margin(1).Build()).Element(),
					// 2. Canonical Indeterminate(true) overrides checked=true -> TriStateMixed.
					widgets.Checkbox(true).ID("cb-true-mixed").Indeterminate(true).Text("Select all").Element(),
					// 3. Explicit Label("") blocks collectText.
					widgets.Checkbox(false).ID("cb-empty-lbl").Text("Visible Text").Label("").Element(),
					// 4. Disabled.
					widgets.Checkbox(false).ID("cb-dis").Text("Locked").Disabled(true).
						OnToggle(func(*core.Cx, bool) { events = append(events, "disabled") }).Element(),
					// 5. ReadOnly + BoxStyle (hover suppressed via PartSkipHoverActive, CursorDefault, BlockActivation).
					widgets.Checkbox(false).ID("cb-ro").ScopeID("cbro").Text("Read only").ReadOnly(true).BoxStyle(customBox).
						OnToggle(func(*core.Cx, bool) { events = append(events, "readonly") }).Element(),
					// 6. Invalid danger border + Wrap + Wrap(2).
					widgets.Checkbox(true).ID("cb-inv").ScopeID("cbinv").Text("Required confirmation with wrapping text").
						Invalid(true).Wrap(2).Element(),
					widgets.Checkbox(false).ID("cb-wrap-unbounded").Text("Unbounded wrap").Wrap().Element(),
				).OnKeyDown(func(_ *core.Cx, ev core.KeyEvent) bool {
					if ev.Key == core.KeyEnter {
						formEnters++
						return true
					}
					return false
				})
			})),
		)
		defer h.Close()

		// Verify canonical 3-state semantics & Label("").
		st := h.SemanticTree()
		tm, ok := st.Find("cb-true-mixed")
		if !ok || tm.Role() != core.RoleCheckbox || tm.Checked() != core.TriStateMixed {
			t.Fatalf("Checkbox(true).Indeterminate(true) got ok=%v role=%q checked=%v, want TriStateMixed", ok, tm.Role(), tm.Checked())
		}
		if el, _ := st.Find("cb-empty-lbl"); el.Label() != "" {
			t.Fatalf(`Checkbox.Label("") got %q, want ""`, el.Label())
		}
		if !cbRef.NodeID().Valid() {
			t.Fatal("cbRef must bind to checkbox root")
		}

		// Transition truth table: Unchecked -> true, Checked -> false, Mixed -> true; order OnToggle -> Action.
		for _, tc := range []struct {
			name      string
			checked   bool
			mixed     bool
			wantTri   core.TriState
			wantOrder []string
		}{
			{"unchecked_to_true", false, false, core.TriStateFalse, []string{"toggle:true", "action"}},
			{"checked_to_false", true, false, core.TriStateTrue, []string{"toggle:false", "action"}},
			{"mixed_to_true", false, true, core.TriStateMixed, []string{"toggle:true", "action"}},
			{"true_mixed_to_true", true, true, core.TriStateMixed, []string{"toggle:true", "action"}},
		} {
			cbChecked.Set(tc.checked)
			cbMixed.Set(tc.mixed)
			h.Frame()
			sn, _ := h.SemanticTree().Find("cbs/cb-main")
			if sn.Checked() != tc.wantTri {
				t.Fatalf("%s checked = %v, want %v", tc.name, sn.Checked(), tc.wantTri)
			}
			events = nil
			if err := h.ClickPath("cbs/cb-main"); err != nil {
				t.Fatalf("%s ClickPath: %v", tc.name, err)
			}
			if !slices.Equal(events, tc.wantOrder) {
				t.Fatalf("%s events = %v, want %v", tc.name, events, tc.wantOrder)
			}
		}

		// Keyboard: Space toggles checkbox, Enter bubbles to enclosing Form OnKeyDown.
		cbChecked.Set(false)
		cbMixed.Set(false)
		h.Frame()
		events = nil
		h.Focus(cbRef.NodeID())
		h.Frame()
		h.Press(core.KeyEnter)
		if len(events) != 0 || formEnters != 1 {
			t.Fatalf("Checkbox Enter must bubble to Form: events=%v formEnters=%d", events, formEnters)
		}
		h.Press(core.KeySpace)
		if !slices.Equal(events, []string{"toggle:true", "action"}) {
			t.Fatalf("Checkbox Space must toggle: events=%v", events)
		}

		// Disabled blocks focus and clicks.
		disInfo, _ := dev.Inspect(h, "cb-dis")
		if !disInfo.Disabled || disInfo.Focusable {
			t.Fatalf("disabled Checkbox mismatch: disabled=%v focusable=%v", disInfo.Disabled, disInfo.Focusable)
		}
		events = nil
		if err := h.Click("cb-dis"); err != nil {
			t.Fatalf("Click(cb-dis): %v", err)
		}
		if len(events) != 0 {
			t.Fatalf("disabled Checkbox fired: %v", events)
		}

		// ReadOnly: focusable, CursorDefault, hover PartStyle suppressed, blocks click/Space/semantic toggle.
		roInfo, err := dev.Inspect(h, "cb-ro")
		if err != nil {
			t.Fatalf("Inspect(cb-ro): %v", err)
		}
		if !roInfo.Focusable || roInfo.Style.Cursor != core.CursorDefault {
			t.Fatalf("ReadOnly Checkbox mismatch: focusable=%v cursor=%v", roInfo.Focusable, roInfo.Style.Cursor)
		}
		roBoxPath := "cbro/~div[0]"
		h.SendPointer(core.PointerEvent{
			Phase: core.PointerMove, Type: core.PointerMouse, PointerID: core.MousePointerID,
			Position: roInfo.Bounds.Center(),
		})
		h.Frame()
		roBoxInfo, err := dev.InspectPath(h, roBoxPath)
		if err != nil {
			t.Fatalf("InspectPath(%s): %v", roBoxPath, err)
		}
		wantHover := core.RGB(0x112233).Resolve(core.LightTheme())
		if roBoxInfo.Style.Background == wantHover {
			t.Fatal("ReadOnly Checkbox box unexpectedly applied hover PartStyle (PartSkipHoverActive failed)")
		}
		events = nil
		if err := h.Click("cb-ro"); err != nil {
			t.Fatalf("Click(cb-ro): %v", err)
		}
		h.Focus(roInfo.NodeID)
		h.Frame()
		h.Press(core.KeySpace)
		for _, op := range []string{"toggle", "activate", "press"} {
			if h.PerformAction("cbro/cb-ro", op, "") {
				t.Fatalf("ReadOnly Checkbox accepted semantic %q", op)
			}
		}
		if len(events) != 0 {
			t.Fatalf("ReadOnly Checkbox leaked toggle events: %v", events)
		}
		roSem, _ := h.SemanticTree().Find("cbro/cb-ro")
		if !roSem.ReadOnly() {
			t.Fatal("ReadOnly Checkbox must expose semantic ReadOnly")
		}

		// Invalid Checkbox exposes semantic Invalid and danger border on internal box.
		invSem, _ := h.SemanticTree().Find("cbinv/cb-inv")
		if !invSem.Invalid() {
			t.Fatal("Invalid Checkbox must expose semantic Invalid")
		}
		invBox, err := dev.InspectPath(h, "cbinv/~div[0]")
		if err != nil {
			t.Fatalf("InspectPath(cbinv/~div[0]): %v", err)
		}
		wantDanger := core.ColorDanger.Resolve(core.LightTheme())
		if invBox.Style.BorderColor != wantDanger {
			t.Fatalf("Invalid Checkbox box border = %+v, want danger %+v", invBox.Style.BorderColor, wantDanger)
		}

		if err := h.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental: %v", err)
		}
	})

	t.Run("switch_role_rtl_mirroring_invalid_readonly_and_form_enter", func(t *testing.T) {
		t.Parallel()
		actSW := core.NewAction("sw.toggle", core.Mutate)
		var events []string
		formEnters := 0
		on := core.NewState(false)
		dir := core.NewState(core.LayoutDirectionLeftToRight)
		swRef := core.NewRef()
		swGK := core.NewGlobalKey()

		app := core.NewApp()
		app.On(actSW.Handle(func(*core.Cx) error {
			events = append(events, "action")
			return nil
		}))

		h := dev.NewHeadlessApp(
			app,
			dev.WithSize(300, 260),
			dev.WithVerifyIncremental(true),
			dev.WithRoot(core.Func(func(cx *core.Cx) core.Element {
				return core.Column(
					widgets.Switch(on.Get(cx)).
						ID("sw-main").
						Text("Dark mode").
						OnToggle(func(_ *core.Cx, next bool) {
							if next {
								events = append(events, "toggle:true")
							} else {
								events = append(events, "toggle:false")
							}
							on.Set(next)
						}).
						Action(actSW).
						Ref(swRef).Private().ScopeID("sws").Key("swk").GlobalKey(swGK).
						Paint(core.PaintBindings{}).Style(core.NewStyle().Margin(1).Build()).Element(),
					widgets.Switch(true).ID("sw-inv").ScopeID("swinv").Text("Invalid switch").Invalid(true).Wrap(1).Element(),
					widgets.Switch(false).ID("sw-ro").Text("Read only switch").ReadOnly(true).
						OnToggle(func(*core.Cx, bool) { events = append(events, "readonly") }).Element(),
					widgets.Switch(false).ID("sw-dis").Text("Disabled switch").Disabled(true).
						OnToggle(func(*core.Cx, bool) { events = append(events, "disabled") }).Element(),
					widgets.Switch(false).ID("sw-empty-lbl").Text("Ignored").Label("").Element(),
				).Style(core.NewStyle().LayoutDirection(dir.Get(cx)).Build()).OnKeyDown(func(_ *core.Cx, ev core.KeyEvent) bool {
					if ev.Key == core.KeyEnter {
						formEnters++
						return true
					}
					return false
				})
			})),
		)
		defer h.Close()

		// RoleSwitch, Label(""), Ref binding.
		st := h.SemanticTree()
		swSem, ok := st.Find("sws/sw-main")
		if !ok || swSem.Role() != core.RoleSwitch || swSem.Checked() != core.TriStateFalse || !swSem.Private() {
			t.Fatalf("sw-main sem mismatch: ok=%v role=%q checked=%v priv=%v", ok, swSem.Role(), swSem.Checked(), swSem.Private())
		}
		if !swRef.NodeID().Valid() {
			t.Fatal("swRef must bind to switch root")
		}
		if el, _ := st.Find("sw-empty-lbl"); el.Label() != "" {
			t.Fatalf(`Switch.Label("") got %q, want ""`, el.Label())
		}

		// Measure knob X in LTR off vs LTR on vs RTL on vs RTL off.
		knobX := func() float32 {
			knob, err := dev.InspectPath(h, "sws/~div[1]")
			if err != nil {
				t.Fatalf("InspectPath(sws/~div[1] knob): %v", err)
			}
			return knob.Bounds.X
		}
		ltrOffX := knobX()

		// Click toggles on: OnToggle(true) -> Action.
		if err := h.ClickPath("sws/sw-main"); err != nil {
			t.Fatalf("ClickPath(sws/sw-main): %v", err)
		}
		if !slices.Equal(events, []string{"toggle:true", "action"}) {
			t.Fatalf("Switch toggle events = %v, want [toggle:true action]", events)
		}
		ltrOnX := knobX()
		if ltrOnX <= ltrOffX {
			t.Fatalf("LTR Switch knob must move right when checked: offX=%v onX=%v", ltrOffX, ltrOnX)
		}

		// RTL mirrors track: on is left of off!
		dir.Set(core.LayoutDirectionRightToLeft)
		h.Frame()
		rtlOnX := knobX()
		on.Set(false)
		h.Frame()
		rtlOffX := knobX()
		if rtlOnX >= rtlOffX {
			t.Fatalf("RTL Switch knob must mirror (on left of off): rtlOnX=%v rtlOffX=%v", rtlOnX, rtlOffX)
		}

		// Enter bubbles to Form, Space toggles.
		events = nil
		h.Focus(swRef.NodeID())
		h.Frame()
		h.Press(core.KeyEnter)
		if len(events) != 0 || formEnters != 1 {
			t.Fatalf("Switch Enter must bubble to Form: events=%v formEnters=%d", events, formEnters)
		}
		h.Press(core.KeySpace)
		if !slices.Equal(events, []string{"toggle:true", "action"}) {
			t.Fatalf("Switch Space must toggle: events=%v", events)
		}

		// Invalid red border.
		invTrack, err := dev.InspectPath(h, "swinv/~div[0]")
		if err != nil {
			t.Fatalf("InspectPath(swinv/~div[0] track): %v", err)
		}
		wantDanger := core.ColorDanger.Resolve(core.LightTheme())
		if invTrack.Style.BorderColor != wantDanger {
			t.Fatalf("Invalid Switch track border = %+v, want danger %+v", invTrack.Style.BorderColor, wantDanger)
		}

		// ReadOnly & Disabled block toggling.
		events = nil
		roInfo, _ := dev.Inspect(h, "sw-ro")
		if !roInfo.Focusable || roInfo.Style.Cursor != core.CursorDefault {
			t.Fatalf("ReadOnly Switch mismatch: focusable=%v cursor=%v", roInfo.Focusable, roInfo.Style.Cursor)
		}
		if err := h.Click("sw-ro"); err != nil {
			t.Fatalf("Click(sw-ro): %v", err)
		}
		if err := h.Click("sw-dis"); err != nil {
			t.Fatalf("Click(sw-dis): %v", err)
		}
		if h.PerformAction("sw-ro", "toggle", "") {
			t.Fatal("ReadOnly Switch accepted semantic toggle")
		}
		if len(events) != 0 {
			t.Fatalf("ReadOnly/Disabled Switch leaked events: %v", events)
		}

		if err := h.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental: %v", err)
		}
	})

	t.Run("wrap_clears_inherited_ancestor_max_lines_and_honors_explicit_limit", func(t *testing.T) {
		t.Parallel()
		longText := "A long multi-word toggle label that must wrap across multiple lines in a narrow container"
		h := dev.NewHeadless(
			core.Div(
				widgets.Checkbox(false).ID("cb-wrap-clear").ScopeID("cbwc").Text(longText).Wrap().Element(),
				widgets.Checkbox(false).ID("cb-wrap-cap2").ScopeID("cbw2").Text(longText).Wrap(2).Element(),
				widgets.Checkbox(false).ID("cb-nowrap").ScopeID("cbnw").Text(longText).Element(),
				widgets.Switch(false).ID("sw-wrap-clear").ScopeID("swwc").Text(longText).Wrap().Element(),
				widgets.Switch(false).ID("sw-wrap-cap2").ScopeID("sww2").Text(longText).Wrap(2).Element(),
			).Style(core.NewStyle().Column().Width(110).MaxLines(1).Build()),
			dev.WithSize(160, 420),
			dev.WithVerifyIncremental(true),
		)
		defer h.Close()

		for _, path := range []string{"cbwc/~text[0]", "swwc/~text[0]"} {
			info, err := dev.InspectPath(h, path)
			if err != nil {
				t.Fatalf("InspectPath(%s): %v", path, err)
			}
			if info.Text == nil || info.Text.Lines < 2 || info.Text.Truncated {
				t.Fatalf("%s with .Wrap() under ancestor MaxLines(1) got %+v, want Lines>=2 && !Truncated", path, info.Text)
			}
		}
		for _, path := range []string{"cbw2/~text[0]", "sww2/~text[0]"} {
			info, err := dev.InspectPath(h, path)
			if err != nil {
				t.Fatalf("InspectPath(%s): %v", path, err)
			}
			if info.Text == nil || info.Text.Lines != 2 || !info.Text.Truncated {
				t.Fatalf("%s with .Wrap(2) got %+v, want Lines==2 && Truncated", path, info.Text)
			}
		}
		nowrapInfo, err := dev.InspectPath(h, "cbnw/~text[0]")
		if err != nil {
			t.Fatalf("InspectPath(cbnw/~text[0]): %v", err)
		}
		if nowrapInfo.Text == nil || nowrapInfo.Text.Lines != 1 || !nowrapInfo.Text.Truncated {
			t.Fatalf("control non-wrapping Checkbox got %+v, want Lines==1 && Truncated", nowrapInfo.Text)
		}
		if err := h.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental: %v", err)
		}
	})

	t.Run("indicator_click_textless_labeled_and_active_inheritance", func(t *testing.T) {
		t.Parallel()
		actCB := core.NewAction("cb.ind", core.Mutate)
		actSW := core.NewAction("sw.ind", core.Mutate)
		cbNoText := core.NewState(false)
		cbLabeled := core.NewState(false)
		swNoText := core.NewState(false)
		swLabeled := core.NewState(false)
		var events []string

		app := core.NewApp()
		app.On(actCB.Handle(func(*core.Cx) error {
			events = append(events, "act:cb")
			return nil
		}))
		app.On(actSW.Handle(func(*core.Cx) error {
			events = append(events, "act:sw")
			return nil
		}))

		h := dev.NewHeadlessApp(
			app,
			dev.WithSize(280, 260),
			dev.WithVerifyIncremental(true),
			dev.WithRoot(core.Func(func(cx *core.Cx) core.Element {
				return core.Column(
					widgets.Checkbox(cbNoText.Get(cx)).ID("cb-notext").ScopeID("cbnt").Label("Textless CB").
						OnToggle(func(_ *core.Cx, next bool) {
							events = append(events, "cbnt")
							cbNoText.Set(next)
						}).Action(actCB).Element(),
					widgets.Checkbox(cbLabeled.Get(cx)).ID("cb-lbl").ScopeID("cbl").Text("Labeled CB").
						OnToggle(func(_ *core.Cx, next bool) {
							events = append(events, "cbl")
							cbLabeled.Set(next)
						}).Action(actCB).Element(),
					widgets.Switch(swNoText.Get(cx)).ID("sw-notext").ScopeID("swnt").Label("Textless SW").
						OnToggle(func(_ *core.Cx, next bool) {
							events = append(events, "swnt")
							swNoText.Set(next)
						}).Action(actSW).Element(),
					widgets.Switch(swLabeled.Get(cx)).ID("sw-lbl").ScopeID("swl").Text("Labeled SW").
						OnToggle(func(_ *core.Cx, next bool) {
							events = append(events, "swl")
							swLabeled.Set(next)
						}).Action(actSW).Element(),
				)
			})),
		)
		defer h.Close()

		th := core.LightTheme()
		pressCheckActiveAndRelease := func(name, indicatorPath string, wantActiveBg core.Color) {
			t.Helper()
			indInfo, err := dev.InspectPath(h, indicatorPath)
			if err != nil {
				t.Fatalf("%s InspectPath(%s): %v", name, indicatorPath, err)
			}
			pt := indInfo.Bounds.Center()
			h.SendPointer(core.PointerEvent{
				Phase: core.PointerDown, Type: core.PointerMouse, PointerID: core.MousePointerID,
				Button: core.PointerButtonPrimary, Buttons: core.PointerButtonsPrimary,
				Position: pt,
			})
			h.Frame()
			activeInfo, err := dev.InspectPath(h, indicatorPath)
			if err != nil {
				t.Fatalf("%s InspectPath(%s) during PointerDown: %v", name, indicatorPath, err)
			}
			want := wantActiveBg.Resolve(th)
			if activeInfo.Style.Background != want {
				t.Fatalf("%s indicator :active bg = %+v, want %+v", name, activeInfo.Style.Background, want)
			}
			h.SendPointer(core.PointerEvent{
				Phase: core.PointerUp, Type: core.PointerMouse, PointerID: core.MousePointerID,
				Button:   core.PointerButtonPrimary,
				Position: pt,
			})
			h.Frame()
		}

		// 1. Textless Checkbox: clicking box center directly inherits :active and toggles off->on->off.
		events = nil
		pressCheckActiveAndRelease("cb-notext-off", "cbnt/~div[0]", core.ColorSurfaceActive)
		if !cbNoText.Peek() || !slices.Equal(events, []string{"cbnt", "act:cb"}) {
			t.Fatalf("textless Checkbox off->on click failed: checked=%v events=%v", cbNoText.Peek(), events)
		}
		events = nil
		pressCheckActiveAndRelease("cb-notext-on", "cbnt/~div[0]", core.ColorAccentActive)
		if cbNoText.Peek() || !slices.Equal(events, []string{"cbnt", "act:cb"}) {
			t.Fatalf("textless Checkbox on->off click failed: checked=%v events=%v", cbNoText.Peek(), events)
		}

		// 2. Labeled Checkbox: clicking indicator box center AND clicking label text center both toggle.
		events = nil
		cblBox, err := dev.InspectPath(h, "cbl/~div[0]")
		if err != nil {
			t.Fatalf("InspectPath(cbl/~div[0]): %v", err)
		}
		h.ClickAt(cblBox.Bounds.Center())
		if !cbLabeled.Peek() || !slices.Equal(events, []string{"cbl", "act:cb"}) {
			t.Fatalf("labeled Checkbox box click failed: checked=%v events=%v", cbLabeled.Peek(), events)
		}
		events = nil
		cblText, err := dev.InspectPath(h, "cbl/~text[0]")
		if err != nil {
			t.Fatalf("InspectPath(cbl/~text[0]): %v", err)
		}
		h.ClickAt(cblText.Bounds.Center())
		if cbLabeled.Peek() || !slices.Equal(events, []string{"cbl", "act:cb"}) {
			t.Fatalf("labeled Checkbox label click failed: checked=%v events=%v", cbLabeled.Peek(), events)
		}

		// 3. Textless Switch: clicking track center directly inherits :active and toggles off->on->off.
		events = nil
		pressCheckActiveAndRelease("sw-notext-off", "swnt/~div[0]", core.ColorTextMuted)
		if !swNoText.Peek() || !slices.Equal(events, []string{"swnt", "act:sw"}) {
			t.Fatalf("textless Switch off->on click failed: checked=%v events=%v", swNoText.Peek(), events)
		}
		events = nil
		pressCheckActiveAndRelease("sw-notext-on", "swnt/~div[0]", core.ColorAccentActive)
		if swNoText.Peek() || !slices.Equal(events, []string{"swnt", "act:sw"}) {
			t.Fatalf("textless Switch on->off click failed: checked=%v events=%v", swNoText.Peek(), events)
		}

		// 4. Labeled Switch: clicking track center AND clicking label text center both toggle.
		events = nil
		swlTrack, err := dev.InspectPath(h, "swl/~div[0]")
		if err != nil {
			t.Fatalf("InspectPath(swl/~div[0]): %v", err)
		}
		h.ClickAt(swlTrack.Bounds.Center())
		if !swLabeled.Peek() || !slices.Equal(events, []string{"swl", "act:sw"}) {
			t.Fatalf("labeled Switch track click failed: checked=%v events=%v", swLabeled.Peek(), events)
		}
		events = nil
		swlText, err := dev.InspectPath(h, "swl/~text[0]")
		if err != nil {
			t.Fatalf("InspectPath(swl/~text[0]): %v", err)
		}
		h.ClickAt(swlText.Bounds.Center())
		if swLabeled.Peek() || !slices.Equal(events, []string{"swl", "act:sw"}) {
			t.Fatalf("labeled Switch label click failed: checked=%v events=%v", swLabeled.Peek(), events)
		}

		if err := h.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental: %v", err)
		}
	})
}
