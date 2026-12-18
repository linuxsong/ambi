package ui

import "testing"

func TestInputDisabledButtonAndCheckboxBlockParent(t *testing.T) {
	for _, tc := range []struct {
		name  string
		child Element
		pass  bool
	}{
		{"button", Button("", "Save").Disabled(true), false},
		{"checkbox", Checkbox("", false).Text("Keep").Disabled(true), false},
		{"named button", Button("save", "Save").Disabled(true), false},
		{"named checkbox", Checkbox("keep", false).Text("Keep").Disabled(true), false},
		{"decoration", Div().Size(40).Disabled(true), true},
		{"anonymous focusable div", Div().Size(40).Focusable().Disabled(true), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			clicks := 0
			h := headless(t, newView(func(*Cx) Element {
				return Div().ID("row").Focusable().Draggable("item").
					OnClick(func(*Cx) { clicks++ }).Child(tc.child)
			}))
			noErrors(t, h)
			var p Point
			h.do(func() {
				f := h.w.presented
				c := f.byID.get("row").children[0]
				p = f.window(c).rect(c.bounds).Center()
			})
			h.PressAt(p.X, p.Y)
			var armed bool
			h.do(func() { armed = h.w.interact.dnd != nil })
			h.ReleaseAt(p.X, p.Y)
			if (clicks != 0) != tc.pass || armed != tc.pass || (h.Focused() == "row") != tc.pass {
				t.Fatalf("row clicks=%d, drag armed=%v, focus=%q, want pass-through=%v", clicks, armed, h.Focused(), tc.pass)
			}
			noErrors(t, h)
		})
	}
}

func TestDialogActionShortcutFromPopover(t *testing.T) {
	save := NewAction("test.dialog_popover_save", Mutate)
	runs := 0
	state := "enabled"
	v := newView(func(*Cx) Element {
		body := Column(Button("other", "Other"))
		if state != "closed" {
			body.Child(Popover("pop").Label("Choices").Content(
				Button("save", "Save").Action(save).Disabled(state == "disabled").
					Loading(state == "busy").Hidden(state == "hidden"),
			))
		}
		return Div().ID("root").On(save.Handle(func(*Cx) error { runs++; return nil })).Child(
			Popover("behind").Label("Background").Content(Button("outside", "Outside").Action(save)),
			Dialog("dlg").Title("Edit").Content(body),
		)
	})
	h := headless(t, v)
	h.Run(func(a *App) { must(t, a.BindKeys(Key("mod-s", save))) })
	noErrors(t, h)
	must(t, h.Click("root/dlg/body/pop/save"))
	if runs != 1 {
		t.Fatalf("click ran Save %d times", runs)
	}
	must(t, h.Press("mod-s"))
	if runs != 2 {
		t.Fatalf("shortcut did not use the popover binding, runs=%d", runs)
	}
	h.Focus("root/dlg/body/other")
	for _, next := range []string{"disabled", "busy", "hidden", "closed"} {
		update(h, v, func() { state = next })
		must(t, h.Press("mod-s"))
		if runs != 2 {
			t.Fatalf("shortcut escaped the dialog with %s popover button, runs=%d", state, runs)
		}
	}
	noErrors(t, h)
}
