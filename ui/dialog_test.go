package ui

import (
	"errors"
	"slices"
	"testing"

	"github.com/linuxsong/ambi/agent"
	"github.com/linuxsong/ambi/internal/platform"
)

// dialogView opens a dialog from a button; the fields set up the variant
// under test.
type dialogView struct {
	open        bool
	alert       bool
	field       bool // a text field in the content
	clickText   bool // a selectable text with OnClick in the content
	destructive bool
	noCancel    bool
	disabled    bool // the confirm button
	dismiss     bool // OnDismiss set
	declaredIn  bool // declared inside a disabled Div
	name        string
	log         []string
}

func (v *dialogView) Render(cx *Cx) Element {
	root := Div().ID("root").Column().Child(
		Button("open", "Open").OnClick(func(cx *Cx) { v.open = true }),
		Button("behind", "Behind").OnClick(func(cx *Cx) { v.log = append(v.log, "behind") }),
	)
	if !v.open {
		return root
	}
	d := Dialog("dlg")
	if v.alert {
		d = AlertDialog("dlg")
	}
	d.Title("Rename").Message("Enter a new name.").
		Confirm("Save", func(cx *Cx) { v.log = append(v.log, "confirm") }).ConfirmDisabled(v.disabled)
	if !v.noCancel {
		d.Cancel("Cancel", func(cx *Cx) { v.log = append(v.log, "cancel") })
	}
	if v.field {
		d.Content(TextField("name", v.name).OnChange(func(_ *Cx, s string) { v.name = s }))
	}
	if v.clickText {
		d.Content(Text("Details").ID("details").Selectable().OnClick(func(*Cx, TextClickEvent) { v.log = append(v.log, "text") }))
	}
	if v.destructive {
		d.Destructive()
	}
	if v.dismiss {
		d.OnDismiss(func(cx *Cx) { v.log = append(v.log, "dismiss"); v.open = false })
	}
	if v.declaredIn {
		root.Child(Div().ID("box").Disabled(true).Child(d))
	} else {
		root.Child(d)
	}
	return root
}

func openDialog(t *testing.T, v *dialogView) *Headless {
	t.Helper()
	h := NewHeadless(v, HeadlessOptions{Width: 600, Height: 400})
	t.Cleanup(h.Close)
	h.Focus("root/open")
	if err := h.Press("enter"); err != nil {
		t.Fatal(err)
	}
	if !v.open {
		t.Fatal("dialog did not open")
	}
	return h
}

func TestDialogSemantics(t *testing.T) {
	v := &dialogView{field: true, dismiss: true}
	h := openDialog(t, v)
	n := h.Find("root/dlg")
	if n == nil || n.Role != "dialog" || n.Label != "Rename" || n.Description != "Enter a new name." || !n.Modal {
		t.Fatalf("dialog node %+v", n)
	}
	if c := h.Find("root/dlg/confirm"); c == nil || c.Role != "button" || c.Label != "Save" {
		t.Fatalf("confirm %+v", c)
	}
	// Centered in the window.
	if b := n.Bounds; b[2] != 400 || b[0] != 100 {
		t.Fatalf("dialog bounds %v, want 400 wide at x 100", b)
	}

	v2 := &dialogView{alert: true, noCancel: true}
	h2 := openDialog(t, v2)
	if n := h2.Find("root/dlg"); n == nil || n.Role != "alertdialog" || !n.Modal {
		t.Fatalf("alert dialog %+v", n)
	}
	if h2.Find("root/dlg/cancel") != nil {
		t.Fatal("cancel button without Cancel")
	}
}

func TestDialogContent(t *testing.T) {
	var first, second string
	var content Element = Column(TextField("first", first).OnChange(func(_ *Cx, s string) { first = s }), TextField("second", second).OnChange(func(_ *Cx, s string) { second = s }))
	v := newView(func(*Cx) Element {
		return Div().Child(Dialog("edit").Title("Edit").Message("Enter values.").
			Content(Button("replaced", "Replaced")).Content(content))
	})
	h := headless(t, v)
	noErrors(t, h)
	const bodyID = "edit/body"
	body := presentedNode(h, bodyID)
	input := presentedNode(h, bodyID+"/first")
	if input == nil || presentedNode(h, bodyID+"/second") == nil ||
		presentedNode(h, bodyID+"/replaced") != nil {
		t.Fatal("dialog content was not replaced with the two fields under the body ID")
	}
	message := body.children[0]
	if gap := input.bounds.Y - (message.bounds.Y + message.bounds.Height); gap != 12 {
		t.Fatalf("message-to-content gap = %g, want 12", gap)
	}
	var typedNil *DivElement
	for _, cleared := range []Element{nil, typedNil} {
		update(h, v, func() { content = cleared })
		body = presentedNode(h, bodyID)
		if len(body.children) != 1 || body.children[0].text != "Enter values." {
			t.Fatal("cleared content did not leave just the message")
		}
	}
	noErrors(t, h)
}

func TestDialogButtonOrder(t *testing.T) {
	defer func(v bool) { dialogConfirmFirst = v }(dialogConfirmFirst)
	for _, first := range []bool{false, true} {
		dialogConfirmFirst = first
		h := openDialog(t, &dialogView{})
		confirm, cancel := h.Find("root/dlg/confirm"), h.Find("root/dlg/cancel")
		if confirm == nil || cancel == nil {
			t.Fatal("missing buttons")
		}
		if got := confirm.Bounds[0] < cancel.Bounds[0]; got != first {
			t.Errorf("confirmFirst=%v: confirm x %v, cancel x %v", first, confirm.Bounds[0], cancel.Bounds[0])
		}
		card, last := h.Find("root/dlg"), max(confirm.Bounds[0]+confirm.Bounds[2], cancel.Bounds[0]+cancel.Bounds[2])
		if right := card.Bounds[0] + card.Bounds[2] - 20; last != right {
			t.Errorf("buttons end at %v, want right-aligned at %v", last, right)
		}
	}
}

func TestDialogInitialFocusAndReturn(t *testing.T) {
	for _, c := range []struct {
		name string
		v    *dialogView
		want string
	}{
		{"content", &dialogView{field: true, dismiss: true}, "root/dlg/body/name"},
		{"confirm", &dialogView{dismiss: true}, "root/dlg/confirm"},
		{"destructive", &dialogView{destructive: true, dismiss: true}, "root/dlg/cancel"},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := openDialog(t, c.v)
			if f := h.Focused(); f != c.want {
				t.Fatalf("initial focus %q, want %q", f, c.want)
			}
			if err := h.Press("escape"); err != nil {
				t.Fatal(err)
			}
			if c.v.open {
				t.Fatal("Escape did not close the dialog")
			}
			if f := h.Focused(); f != "root/open" {
				t.Fatalf("focus after close %q, want root/open", f)
			}
		})
	}
}

func TestDialogKeys(t *testing.T) {
	// Enter in a single-line field confirms (implicit submission), then
	// OnDismiss runs.
	v := &dialogView{field: true, dismiss: true}
	h := openDialog(t, v)
	h.Type("x")
	if err := h.Press("enter"); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(v.log, []string{"confirm", "dismiss"}) || v.open {
		t.Fatalf("Enter in the field: log %v open %v", v.log, v.open)
	}

	// Escape runs the cancel button, then OnDismiss.
	v = &dialogView{field: true, dismiss: true}
	h = openDialog(t, v)
	h.Press("escape")
	if !slices.Equal(v.log, []string{"cancel", "dismiss"}) {
		t.Fatalf("Escape: log %v", v.log)
	}

	// Without a cancel button Escape runs OnDismiss alone.
	v = &dialogView{noCancel: true, dismiss: true}
	h = openDialog(t, v)
	h.Press("escape")
	if !slices.Equal(v.log, []string{"dismiss"}) || v.open {
		t.Fatalf("Escape without cancel: log %v", v.log)
	}

	// Enter on a focused button presses that button, not confirm.
	v = &dialogView{dismiss: true}
	h = openDialog(t, v)
	h.Focus("root/dlg/cancel")
	h.Press("enter")
	if !slices.Equal(v.log, []string{"cancel", "dismiss"}) {
		t.Fatalf("Enter on cancel: log %v", v.log)
	}
	v = &dialogView{clickText: true, dismiss: true}
	h = openDialog(t, v)
	h.Focus("root/dlg/body/details")
	h.Press("enter")
	if !slices.Equal(v.log, []string{"text"}) || !v.open {
		t.Fatalf("Enter on clickable text: log %v open %v", v.log, v.open)
	}

	// Enter does not run a disabled or destructive confirm.
	for _, v := range []*dialogView{{field: true, disabled: true}, {field: true, destructive: true}} {
		h := openDialog(t, v)
		h.Press("enter")
		if len(v.log) != 0 || !v.open {
			t.Fatalf("Enter with disabled=%v destructive=%v: log %v", v.disabled, v.destructive, v.log)
		}
		if err := h.Click("root/dlg/confirm"); v.disabled != (len(v.log) == 0) {
			t.Fatalf("click confirm disabled=%v: %v log %v", v.disabled, err, v.log)
		}
	}

	// Without OnDismiss the buttons do not close it: the handlers decide.
	v = &dialogView{}
	h = openDialog(t, v)
	h.Click("root/dlg/confirm")
	if !v.open || !slices.Equal(v.log, []string{"confirm"}) {
		t.Fatalf("no OnDismiss: open %v log %v", v.open, v.log)
	}
}

// Enter in a field with nothing to submit reaches its ancestors' OnKeyDown
// outside dialogs too; a field with OnSubmit keeps it.
func TestFieldImplicitSubmission(t *testing.T) {
	var a, b string
	var log []string
	v := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().OnKeyDown(func(cx *Cx, e KeyEvent) bool {
			log = append(log, "root:"+string(e.Key))
			return true
		}).Child(
			TextField("a", a).OnChange(func(_ *Cx, s string) { a = s }),
			TextField("b", b).OnChange(func(_ *Cx, s string) { b = s }).OnSubmit(func(cx *Cx) { log = append(log, "submit") }),
		)
	})
	h := headless(t, v)
	h.Focus("root/a")
	h.Press("enter")
	h.Focus("root/b")
	h.Press("enter")
	if !slices.Equal(log, []string{"root:enter", "submit"}) {
		t.Fatalf("log %v", log)
	}
}

// A dialog is modal: the content behind it does not take clicks or Agent
// actions, while its own buttons do; a dialog declared inside a disabled
// element is not disabled.
func TestDialogModal(t *testing.T) {
	v := &dialogView{dismiss: true, declaredIn: true}
	h := openDialog(t, v)
	if err := h.Click("root/behind"); err == nil && len(v.log) != 0 {
		t.Fatalf("click behind the dialog: log %v", v.log)
	}
	c, rev := agentHello(t, h, agent.CapMutate)
	_, err := c.Act(agent.ActParams{Rev: rev, Target: "root/behind", Op: agent.OpActivate})
	var ae *agent.Error
	if !errors.As(err, &ae) || ae.Code != agent.ErrDisabled {
		t.Fatalf("act behind the dialog: %v", err)
	}
	if n := h.Find("root/box/dlg"); n == nil || n.Disabled {
		t.Fatalf("dialog in a disabled element %+v", n)
	}
	obs, _ := c.Observe(agent.ObserveParams{})
	if _, err := c.Act(agent.ActParams{Rev: obs.Rev, Target: "root/box/dlg/confirm", Op: agent.OpActivate}); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(v.log, []string{"confirm", "dismiss"}) || v.open {
		t.Fatalf("agent confirm: log %v", v.log)
	}
}

var testDialogSave = NewAction("test.dialog.save", Mutate)

// ConfirmAction dispatches from the button, so a handler on an ancestor of
// the declaration runs; then OnDismiss, unless the handler failed.
func TestDialogConfirmAction(t *testing.T) {
	open, saved := true, 0
	var fail error
	v := newView(func(cx *Cx) Element {
		root := Div().ID("root").On(testDialogSave.Handle(func(cx *Cx) error { saved++; return fail }))
		if open {
			root.Child(Dialog("dlg").Title("Save?").ConfirmAction("Save", testDialogSave).Cancel("Cancel", nil).
				OnDismiss(func(cx *Cx) { open = false }))
		}
		return root
	})
	h := headless(t, v)
	fail = ErrInvalidInput
	h.Click("root/dlg/confirm")
	if saved != 1 || !open {
		t.Fatalf("failed save: saved %d open %v", saved, open)
	}
	fail = nil
	h.Focus("root/dlg/cancel")
	h.Press("shift-tab") // to confirm: Enter on a focused button presses it
	if err := h.Press("enter"); err != nil {
		t.Fatal(err)
	}
	if saved != 2 || open {
		t.Fatalf("saved %d open %v", saved, open)
	}
	noErrors(t, h)
}

// Closing a modal returns the focus to where it was when the modal opened
// (APG dialog), for Overlay too.
func TestOverlayFocusReturns(t *testing.T) {
	open := false
	v := newView(func(cx *Cx) Element {
		root := Div().ID("root").Column().Child(
			Button("a", "A"),
			Button("open", "Open").OnClick(func(cx *Cx) { open = true }),
		)
		if open {
			root.Child(Overlay("dlg").OnKeyDown(func(cx *Cx, e KeyEvent) bool {
				open = e.Key != "escape"
				return true
			}).Child(Button("ok", "OK")))
		}
		return root
	})
	h := headless(t, v)
	h.Focus("root/open")
	h.Press("enter")
	if f := h.Focused(); f != "root/dlg/ok" {
		t.Fatalf("focus in the overlay %q", f)
	}
	h.Press("escape")
	if f := h.Focused(); open || f != "root/open" {
		t.Fatalf("focus after closing %q (open %v)", f, open)
	}
}

// A tooltip names an element without a label and describes one with a
// label.
func TestTooltipSemantics(t *testing.T) {
	v := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().Child(
			Div().ID("icon").Role(RoleButton).OnClick(func(cx *Cx) {}).Width(20).Height(20).Tooltip("Settings"),
			Button("save", "Save").Tooltip("Save the document"),
			Button("same", "Same").Tooltip("Same"),
		)
	})
	h := headless(t, v)
	if n := h.Find("root/icon"); n.Label != "Settings" || n.Description != "" {
		t.Errorf("icon %q %q", n.Label, n.Description)
	}
	if n := h.Find("root/save"); n.Label != "Save" || n.Description != "Save the document" {
		t.Errorf("save %q %q", n.Label, n.Description)
	}
	if n := h.Find("root/same"); n.Label != "Same" || n.Description != "" {
		t.Errorf("same %q %q", n.Label, n.Description)
	}
}

// A dialog that replaces another returns the focus to the first one's
// opener, not to the closed dialog's button.
func TestDialogReplacedReturnsFocus(t *testing.T) {
	step := 0 // 0 none, 1 the first dialog, 2 the second
	v := newView(func(cx *Cx) Element {
		root := Div().ID("root").Column().Child(
			Button("open", "Open").OnClick(func(cx *Cx) { step = 1 }),
		)
		switch step {
		case 1:
			root.Child(Dialog("first").Title("First").Confirm("Next", func(cx *Cx) { step = 2 }))
		case 2:
			root.Child(Dialog("second").Title("Second").Cancel("Close", func(cx *Cx) { step = 0 }))
		}
		return root
	})
	h := headless(t, v)
	h.Focus("root/open")
	h.Press("enter")
	if f := h.Focused(); f != "root/first/confirm" {
		t.Fatalf("focus in the first dialog %q", f)
	}
	h.Press("enter")
	if f := h.Focused(); step != 2 || f != "root/second/cancel" {
		t.Fatalf("focus in the second dialog %q (step %d)", f, step)
	}
	h.Press("escape")
	if f := h.Focused(); step != 0 || f != "root/open" {
		t.Fatalf("focus after closing %q (step %d)", f, step)
	}
}

// A hidden dialog is closed: no scrim takes the clicks behind it.
func TestDialogHidden(t *testing.T) {
	clicks := 0
	v := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().Child(
			Button("behind", "Behind").OnClick(func(cx *Cx) { clicks++ }),
			Dialog("dlg").Title("Hidden").Confirm("OK", nil).Hidden(true),
		)
	})
	h := headless(t, v)
	if err := h.Click("root/behind"); err != nil || clicks != 1 {
		t.Fatalf("click behind a hidden dialog: %v, %d clicks", err, clicks)
	}
	if h.Find("root/dlg") != nil {
		t.Fatal("a hidden dialog has a semantic node")
	}
}

func TestDialogThreeButtonOrderAndRTL(t *testing.T) {
	defer func(v bool) { dialogConfirmFirst = v }(dialogConfirmFirst)
	for _, confirmFirst := range []bool{false, true} {
		dialogConfirmFirst = confirmFirst
		for _, dir := range []LayoutDirection{LayoutDirectionLeftToRight, LayoutDirectionRightToLeft} {
			for _, secDestructive := range []bool{false, true} {
				func() {
					v := newView(func(cx *Cx) Element {
						d := Dialog("dlg").Title("Unsaved changes").Message("Save before closing?").
							Confirm("Save", nil).
							Secondary("Don't Save", nil).
							Cancel("Cancel", nil)
						if secDestructive {
							d.SecondaryDestructive()
						}
						return Div().ID("root").Child(d)
					})
					h := NewHeadless(v, HeadlessOptions{Width: 600, Height: 400, LayoutDirection: dir, verifyIncremental: true})
					defer h.Close()
					noErrors(t, h)

					card := h.Find("root/dlg")
					confirm := h.Find("root/dlg/confirm")
					secondary := h.Find("root/dlg/secondary")
					cancel := h.Find("root/dlg/cancel")
					if card == nil || confirm == nil || secondary == nil || cancel == nil {
						t.Fatalf("confirmFirst=%v dir=%v secDestructive=%v: missing nodes", confirmFirst, dir, secDestructive)
					}
					if secondary.Role != "button" || secondary.Label != "Don't Save" {
						t.Fatalf("secondary semantics = %+v", secondary)
					}
					secNode := presentedNode(h, "root/dlg/secondary")
					wantColor := LightTheme().Text
					if secDestructive {
						wantColor = LightTheme().Danger
					}
					if secNode.ts.color != wantColor {
						t.Errorf("secDestructive=%v: secondary color = %+v, want %+v", secDestructive, secNode.ts.color, wantColor)
					}

					leftEdge := card.Bounds[0] + 20
					rightEdge := card.Bounds[0] + card.Bounds[2] - 20
					rtl := dir == LayoutDirectionRightToLeft

					// Expected left-to-right visual order of the three buttons.
					var wantOrder [3]*SemNode
					switch {
					case confirmFirst && !rtl:
						wantOrder = [3]*SemNode{confirm, secondary, cancel}
					case confirmFirst && rtl:
						wantOrder = [3]*SemNode{cancel, secondary, confirm}
					case !confirmFirst && !rtl:
						wantOrder = [3]*SemNode{secondary, cancel, confirm}
					default: // !confirmFirst && rtl
						wantOrder = [3]*SemNode{confirm, cancel, secondary}
					}
					if !(wantOrder[0].Bounds[0] < wantOrder[1].Bounds[0] && wantOrder[1].Bounds[0] < wantOrder[2].Bounds[0]) {
						t.Errorf("confirmFirst=%v dir=%v secDestructive=%v: visual X = [%v, %v, %v], want ascending",
							confirmFirst, dir, secDestructive, wantOrder[0].Bounds[0], wantOrder[1].Bounds[0], wantOrder[2].Bounds[0])
					}

					separated := !confirmFirst && secDestructive
					if separated {
						if !rtl {
							if secondary.Bounds[0] != leftEdge {
								t.Errorf("LTR separated secondary X = %v, want %v", secondary.Bounds[0], leftEdge)
							}
							if end := confirm.Bounds[0] + confirm.Bounds[2]; end != rightEdge {
								t.Errorf("LTR separated confirm end = %v, want %v", end, rightEdge)
							}
							if gap := cancel.Bounds[0] - (secondary.Bounds[0] + secondary.Bounds[2]); gap <= 20 {
								t.Errorf("LTR separated gap = %v, want > 20", gap)
							}
						} else {
							if end := secondary.Bounds[0] + secondary.Bounds[2]; end != rightEdge {
								t.Errorf("RTL separated secondary end = %v, want %v", end, rightEdge)
							}
							if confirm.Bounds[0] != leftEdge {
								t.Errorf("RTL separated confirm X = %v, want %v", confirm.Bounds[0], leftEdge)
							}
							if gap := secondary.Bounds[0] - (cancel.Bounds[0] + cancel.Bounds[2]); gap <= 20 {
								t.Errorf("RTL separated gap = %v, want > 20", gap)
							}
						}
					} else {
						if !rtl {
							if end := wantOrder[2].Bounds[0] + wantOrder[2].Bounds[2]; end != rightEdge {
								t.Errorf("confirmFirst=%v LTR end = %v, want %v", confirmFirst, end, rightEdge)
							}
						} else {
							if wantOrder[0].Bounds[0] != leftEdge {
								t.Errorf("confirmFirst=%v RTL start = %v, want %v", confirmFirst, wantOrder[0].Bounds[0], leftEdge)
							}
						}
					}
				}()
			}
		}
	}

	// SecondaryDestructive on macOS/Linux with only one other button still separates;
	// Secondary alone (even SecondaryDestructive) stays aligned to the end edge.
	dialogConfirmFirst = false
	for _, tc := range []struct {
		name      string
		confirm   bool
		cancel    bool
		separated bool
	}{
		{"secondary-only", false, false, false},
		{"secondary-and-confirm", true, false, true},
		{"secondary-and-cancel", false, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v := newView(func(cx *Cx) Element {
				d := Dialog("dlg").Title("Choice").Secondary("Discard", nil).SecondaryDestructive()
				if tc.confirm {
					d.Confirm("Save", nil)
				}
				if tc.cancel {
					d.Cancel("Cancel", nil)
				}
				return Div().ID("root").Child(d)
			})
			h := NewHeadless(v, HeadlessOptions{Width: 600, Height: 400, verifyIncremental: true})
			defer h.Close()
			noErrors(t, h)
			card := h.Find("root/dlg")
			sec := h.Find("root/dlg/secondary")
			leftEdge := card.Bounds[0] + 20
			rightEdge := card.Bounds[0] + card.Bounds[2] - 20
			if tc.separated {
				if sec.Bounds[0] != leftEdge {
					t.Fatalf("separated secondary X = %v, want %v", sec.Bounds[0], leftEdge)
				}
			} else if end := sec.Bounds[0] + sec.Bounds[2]; end != rightEdge {
				t.Fatalf("solo secondary end = %v, want %v", end, rightEdge)
			}
		})
	}
}

var testDialogDiscard = NewAction("test.dialog.discard", Mutate)
var testDialogCancel = NewAction("test.dialog.cancel", Mutate)

func TestDialogSecondaryDisabledOrderAndFocus(t *testing.T) {
	for _, tc := range []struct {
		name  string
		build func(d *DialogElement, log *[]string)
	}{
		{"disabled-after-secondary", func(d *DialogElement, log *[]string) {
			d.Secondary("Discard", func(*Cx) { *log = append(*log, "secondary") }).SecondaryDisabled(true)
		}},
		{"disabled-before-secondary", func(d *DialogElement, log *[]string) {
			d.SecondaryDisabled(true).Secondary("Discard", func(*Cx) { *log = append(*log, "secondary") })
		}},
		{"disabled-after-action", func(d *DialogElement, _ *[]string) {
			d.SecondaryAction("Discard", testDialogDiscard).SecondaryDisabled(true)
		}},
		{"disabled-before-action", func(d *DialogElement, _ *[]string) {
			d.SecondaryDisabled(true).SecondaryAction("Discard", testDialogDiscard)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var log []string
			open := true
			v := newView(func(cx *Cx) Element {
				root := Div().ID("root").On(testDialogDiscard.Handle(func(*Cx) error {
					log = append(log, "secondary")
					return nil
				}))
				if open {
					d := Dialog("dlg").Title("Save?").Confirm("Save", nil).Cancel("Cancel", nil).
						OnDismiss(func(*Cx) { open = false })
					tc.build(d, &log)
					root.Child(d)
				}
				return root
			})
			h := NewHeadless(v, HeadlessOptions{Width: 600, Height: 400, verifyIncremental: true})
			defer h.Close()
			sec := h.Find("root/dlg/secondary")
			if sec == nil || !sec.Disabled {
				t.Fatalf("secondary node = %+v, want disabled", sec)
			}
			_ = h.Click("root/dlg/secondary")
			if len(log) != 0 || !open {
				t.Fatalf("disabled secondary clicked: log=%v open=%v", log, open)
			}
			c, rev := agentHello(t, h, agent.CapMutate)
			_, err := c.Act(agent.ActParams{Rev: rev, Target: "root/dlg/secondary", Op: agent.OpActivate})
			var ae *agent.Error
			if !errors.As(err, &ae) || ae.Code != agent.ErrDisabled {
				t.Fatalf("agent activate disabled secondary: %v, want ErrDisabled", err)
			}
			// Tab order skips disabled secondary button.
			seen := []string{h.Focused()}
			for range 3 {
				must(t, h.Press("tab"))
				seen = append(seen, h.Focused())
			}
			if slices.Contains(seen, "root/dlg/secondary") {
				t.Fatalf("Tab visited disabled secondary: %v", seen)
			}
			noErrors(t, h)
		})
	}
}

func TestDialogDestructiveSecondaryNeedsExplicitFocus(t *testing.T) {
	defer func(v bool) { dialogConfirmFirst = v }(dialogConfirmFirst)
	for _, first := range []bool{true, false} {
		dialogConfirmFirst = first
		for _, cancel := range []bool{true, false} {
			discards, cancels := 0, 0
			h := headless(t, newView(func(*Cx) Element {
				d := Dialog("draft").Title("Save?").Confirm("Save", nil).ConfirmDisabled(true).
					Secondary("Discard", func(*Cx) { discards++ }).SecondaryDestructive()
				if cancel {
					d.Cancel("Cancel", func(*Cx) { cancels++ })
				}
				return Div().Child(d)
			}))
			want, wantCancels := "", 0
			if cancel {
				want, wantCancels = "draft/cancel", 1
			}
			if got := h.Focused(); got != want {
				t.Fatalf("confirmFirst=%t cancel=%t: focus = %q, want %q", first, cancel, got, want)
			}
			must(t, h.Press("enter"))
			if discards != 0 || cancels != wantCancels {
				t.Fatalf("initial Enter: discards=%d cancels=%d", discards, cancels)
			}
			must(t, h.Press("tab"))
			if got := h.Focused(); got != "draft/secondary" {
				t.Fatalf("Tab focus = %q", got)
			}
			must(t, h.Press("enter"))
			if discards != 1 {
				t.Fatalf("explicit Enter: discards=%d", discards)
			}
			noErrors(t, h)
		}
	}
}

func TestDialogSecondaryAction(t *testing.T) {
	open, discarded := true, 0
	var fail error
	v := newView(func(cx *Cx) Element {
		root := Div().ID("root").On(testDialogDiscard.Handle(func(cx *Cx) error {
			discarded++
			return fail
		})).Child(Button("open", "Open").OnClick(func(*Cx) { open = true }))
		if open {
			root.Child(Dialog("dlg").Title("Save?").
				Confirm("Save", nil).
				SecondaryAction("Don't Save", testDialogDiscard).SecondaryDestructive().
				Cancel("Cancel", nil).
				OnDismiss(func(cx *Cx) { open = false }))
		}
		return root
	})
	h := NewHeadless(v, HeadlessOptions{Width: 600, Height: 400, verifyIncremental: true})
	defer h.Close()

	// Failed action keeps the dialog open and returns the error to Agent.
	fail = ErrInvalidInput
	c, rev := agentHello(t, h, agent.CapMutate)
	if _, err := c.Act(agent.ActParams{Rev: rev, Target: "root/dlg/secondary", Op: agent.OpActivate}); err == nil {
		t.Fatal("expected error from failing SecondaryAction")
	}
	if discarded != 1 || !open {
		t.Fatalf("failed SecondaryAction: discarded=%d open=%v", discarded, open)
	}

	// Succeeding action runs OnDismiss and closes the dialog.
	fail = nil
	must(t, h.Click("root/dlg/secondary"))
	if discarded != 2 || open {
		t.Fatalf("succeeding SecondaryAction: discarded=%d open=%v", discarded, open)
	}
	noErrors(t, h)
}

func TestDialogThreeButtonFocusAndKeys(t *testing.T) {
	defer func(v bool) { dialogConfirmFirst = v }(dialogConfirmFirst)
	dialogConfirmFirst = false

	// Non-destructive 3-button with SecondaryDestructive: initial focus is confirm;
	// Tab reaches secondary, Enter/Space activates it and restores focus to opener.
	for _, key := range []string{"enter", "space"} {
		t.Run("activate-secondary-"+key, func(t *testing.T) {
			open := false
			var log []string
			v := newView(func(cx *Cx) Element {
				root := Div().ID("root").Child(Button("open", "Open").OnClick(func(*Cx) { open = true }))
				if open {
					root.Child(Dialog("dlg").Title("Unsaved changes").
						Confirm("Save", func(*Cx) { log = append(log, "confirm") }).
						Secondary("Don't Save", func(*Cx) { log = append(log, "secondary") }).SecondaryDestructive().
						Cancel("Cancel", func(*Cx) { log = append(log, "cancel") }).
						OnDismiss(func(*Cx) { log = append(log, "dismiss"); open = false }))
				}
				return root
			})
			h := NewHeadless(v, HeadlessOptions{Width: 600, Height: 400, verifyIncremental: true})
			defer h.Close()
			h.Focus("root/open")
			must(t, h.Press("enter"))
			if f := h.Focused(); f != "root/dlg/confirm" {
				t.Fatalf("initial focus = %q, want root/dlg/confirm", f)
			}
			// DOM order on macOS/Linux: secondary -> cancel -> confirm, so one Tab wraps to secondary.
			must(t, h.Press("tab"))
			if f := h.Focused(); f != "root/dlg/secondary" {
				t.Fatalf("focus after Tab = %q, want root/dlg/secondary", f)
			}
			must(t, h.Press(key))
			if open || !slices.Equal(log, []string{"secondary", "dismiss"}) {
				t.Fatalf("%s on secondary: open=%v log=%v", key, open, log)
			}
			if f := h.Focused(); f != "root/open" {
				t.Fatalf("focus after close = %q, want root/open", f)
			}
			noErrors(t, h)
		})
	}

	// Destructive confirm with secondary button still focuses cancel first.
	t.Run("destructive-confirm-focuses-cancel", func(t *testing.T) {
		v := newView(func(*Cx) Element {
			return Div().ID("root").Child(Dialog("dlg").Title("Delete?").
				Confirm("Delete", nil).Destructive().
				Secondary("Archive", nil).
				Cancel("Cancel", nil))
		})
		h := NewHeadless(v, HeadlessOptions{Width: 600, Height: 400, verifyIncremental: true})
		defer h.Close()
		if f := h.Focused(); f != "root/dlg/cancel" {
			t.Fatalf("destructive initial focus = %q, want root/dlg/cancel", f)
		}
		noErrors(t, h)
	})

	// Enter and Escape never trigger secondary (even without confirm or cancel).
	t.Run("enter-and-escape-never-trigger-secondary", func(t *testing.T) {
		name := ""
		open := true
		var log []string
		v := newView(func(*Cx) Element {
			root := Div().ID("root")
			if open {
				root.Child(Dialog("dlg").Title("Draft").
					Content(TextField("name", name).OnChange(func(_ *Cx, s string) { name = s })).
					Secondary("Don't Save", func(*Cx) { log = append(log, "secondary") }).
					OnDismiss(func(*Cx) { log = append(log, "dismiss"); open = false }))
			}
			return root
		})
		h := NewHeadless(v, HeadlessOptions{Width: 600, Height: 400, verifyIncremental: true})
		defer h.Close()
		if f := h.Focused(); f != "root/dlg/body/name" {
			t.Fatalf("focus = %q, want field", f)
		}
		must(t, h.Press("enter"))
		if !open || len(log) != 0 {
			t.Fatalf("Enter without confirm triggered secondary: open=%v log=%v", open, log)
		}
		must(t, h.Press("escape"))
		if open || !slices.Equal(log, []string{"dismiss"}) {
			t.Fatalf("Escape without cancel: open=%v log=%v, want [dismiss]", open, log)
		}
		noErrors(t, h)
	})
}

func TestDialogHiddenPopoverTriggerSettles(t *testing.T) {
	var trigger Ref
	v := newView(func(*Cx) Element {
		return Div().Child(Dialog("dlg").Title("Dialog").Content(Column(
			Button("trigger", "Trigger").Hidden(true).Ref(&trigger),
			Button("visible", "Visible"),
			Popover("panel").Label("Panel").Trigger(&trigger).FocusOnOpen(false).
				OnDismiss(func(*Cx) {}).Content(Button("inside", "Inside")),
		)))
	})
	h := headless(t, newView(func(*Cx) Element { return Div() }))
	h.Run(func(a *App) {
		// Keep this window off the pump: a regression must fail within a
		// bounded number of commits instead of hanging NewHeadless.
		w := newWindowRuntime(a, "modal", WindowOptions{}, v)
		defer w.cancel()
		for i := 0; i < 5 && w.needsFrame; i++ {
			w.produceFrame(true)
		}
		if w.needsFrame || w.focus != "dlg/body/panel/inside" {
			t.Errorf("modal focus = %q, needsFrame = %v", w.focus, w.needsFrame)
		}
	})
	noErrors(t, h)
}

func TestDialogAboveSheetPopover(t *testing.T) {
	open, dismissed := true, 0
	v := newView(func(*Cx) Element {
		root := Div().Child(Sheet("sheet").Title("Sheet").Child(
			Popover("panel").Label("Panel").AnchorRect(Rect{X: 40, Y: 20}).
				Width(520).Height(340).Content(Text("Behind the dialog")),
		))
		if open {
			root.Child(Dialog("dlg").Title("Dialog").DismissOnBackdrop(true).
				Confirm("OK", nil).ConfirmDisabled(true).
				OnDismiss(func(*Cx) { open = false; dismissed++ }))
		}
		return root
	})
	h := NewHeadless(v, HeadlessOptions{Width: 600, Height: 400, verifyIncremental: true})
	defer h.Close()
	card, button := h.Find("dlg").Bounds, h.Find("dlg/confirm").Bounds
	for _, p := range []Point{
		{card[0] + 12, card[1] + 12},
		{button[0] + button[2]/2, button[1] + button[3]/2},
	} {
		h.do(func() {
			f := h.w.presented
			sheet, panel, dlg := f.byID.get("sheet"), f.byID.get("sheet/body/panel"), f.byID.get("dlg")
			layers := f.root.children
			a, popup, b := slices.Index(layers, f.parent(sheet)), slices.Index(layers, panel), slices.Index(layers, f.parent(dlg))
			if !(0 < a && a < popup && popup < b) || f.modal != dlg {
				t.Errorf("paint order: sheet %d, panel %d, dialog %d", a, popup, b)
			}
			if !panel.hitBy(p) || !f.contains(dlg, f.hitTest(p)) {
				t.Errorf("point %v must overlap the panel and hit the dialog", p)
			}
			if f.scrimPress(f.parent(dlg), nil, p) {
				t.Errorf("a filtered hit inside the card at %v counted as a backdrop press", p)
			}
		})
		h.ClickAt(p.X, p.Y)
		if !open || dismissed != 0 {
			t.Fatalf("click at %v closed the dialog", p)
		}
	}
	h.ClickAt(8, 8)
	if open || dismissed != 1 || h.Find("sheet/body/panel") == nil {
		t.Fatalf("backdrop click: open=%v, dismissed=%d, want only the dialog closed", open, dismissed)
	}
	noErrors(t, h)
}

func TestDialogDismissOnBackdrop(t *testing.T) {
	clickButtonAt := func(h *Headless, x, y float32, btn platform.PointerButton) {
		h.do(func() {
			h.w.pointer(platform.PointerEvent{Phase: platform.PointerDown, X: x, Y: y, Button: btn, Clicks: 1})
			h.w.pointer(platform.PointerEvent{Phase: platform.PointerUp, X: x, Y: y, Button: btn, Clicks: 1})
		})
	}

	// Default DismissOnBackdrop(false): clicking the scrim does nothing.
	t.Run("default-off", func(t *testing.T) {
		v := &dialogView{dismiss: true}
		h := openDialog(t, v)
		h.ClickAt(10, 10)
		if !v.open || len(v.log) != 0 {
			t.Fatalf("default scrim click dismissed dialog: open=%v log=%v", v.open, v.log)
		}
		noErrors(t, h)
	})

	// DismissOnBackdrop(true) with Cancel: non-primary and inside-card clicks ignored;
	// primary scrim click runs Cancel + OnDismiss and restores focus.
	t.Run("with-cancel-and-buttons", func(t *testing.T) {
		open := false
		var log []string
		v := newView(func(cx *Cx) Element {
			root := Div().ID("root").Child(Button("open", "Open").OnClick(func(*Cx) { open = true }))
			if open {
				root.Child(Dialog("dlg").Title("Info").Message("Body text.").
					Confirm("OK", func(*Cx) { log = append(log, "confirm") }).ConfirmDisabled(true).
					Cancel("Cancel", func(*Cx) { log = append(log, "cancel") }).
					OnDismiss(func(*Cx) { log = append(log, "dismiss"); open = false }).
					DismissOnBackdrop(true))
			}
			return root
		})
		h := NewHeadless(v, HeadlessOptions{Width: 600, Height: 400, verifyIncremental: true})
		defer h.Close()
		h.Focus("root/open")
		must(t, h.Press("enter"))
		if !open {
			t.Fatal("dialog did not open")
		}

		// Right-click and middle-click on scrim do not close.
		clickButtonAt(h, 10, 10, platform.PointerButtonSecondary)
		clickButtonAt(h, 10, 10, platform.PointerButtonMiddle)
		if !open || len(log) != 0 {
			t.Fatalf("non-primary scrim click closed dialog: open=%v log=%v", open, log)
		}

		// Clicking inside the card (top padding and disabled confirm button) does not close.
		card := h.Find("root/dlg")
		h.ClickAt(card.Bounds[0]+10, card.Bounds[1]+10)
		confirm := h.Find("root/dlg/confirm")
		h.ClickAt(confirm.Bounds[0]+confirm.Bounds[2]/2, confirm.Bounds[1]+confirm.Bounds[3]/2)
		if !open || len(log) != 0 {
			t.Fatalf("click inside card closed dialog: open=%v log=%v", open, log)
		}

		// Primary click on scrim outside the card closes via Cancel + OnDismiss.
		h.ClickAt(10, 10)
		if open || !slices.Equal(log, []string{"cancel", "dismiss"}) {
			t.Fatalf("primary scrim click: open=%v log=%v", open, log)
		}
		if f := h.Focused(); f != "root/open" {
			t.Fatalf("focus after backdrop dismiss = %q, want root/open", f)
		}
		noErrors(t, h)
	})

	// DismissOnBackdrop(true) with CancelAction returning error keeps dialog open.
	t.Run("cancel-action-error", func(t *testing.T) {
		open, cancels := true, 0
		var fail error = ErrInvalidInput
		v := newView(func(cx *Cx) Element {
			root := Div().ID("root").On(testDialogCancel.Handle(func(*Cx) error {
				cancels++
				return fail
			}))
			if open {
				root.Child(Dialog("dlg").Title("Confirm").
					CancelAction("Cancel", testDialogCancel).
					OnDismiss(func(*Cx) { open = false }).
					DismissOnBackdrop(true))
			}
			return root
		})
		h := NewHeadless(v, HeadlessOptions{Width: 600, Height: 400, verifyIncremental: true})
		defer h.Close()
		h.ClickAt(10, 10)
		if !open || cancels != 1 {
			t.Fatalf("failed CancelAction on backdrop: open=%v cancels=%d", open, cancels)
		}
		fail = nil
		h.ClickAt(10, 10)
		if open || cancels != 2 {
			t.Fatalf("succeeding CancelAction on backdrop: open=%v cancels=%d", open, cancels)
		}
		noErrors(t, h)
	})

	// DismissOnBackdrop(true) without Cancel calls OnDismiss directly.
	t.Run("ondismiss-only", func(t *testing.T) {
		open, dismissed := true, 0
		v := newView(func(*Cx) Element {
			root := Div().ID("root")
			if open {
				root.Child(Dialog("dlg").Title("Notice").Confirm("OK", nil).
					OnDismiss(func(*Cx) { dismissed++; open = false }).
					DismissOnBackdrop(true))
			}
			return root
		})
		h := NewHeadless(v, HeadlessOptions{Width: 600, Height: 400, verifyIncremental: true})
		defer h.Close()
		h.ClickAt(10, 10)
		if open || dismissed != 1 {
			t.Fatalf("backdrop OnDismiss-only: open=%v dismissed=%d", open, dismissed)
		}
		noErrors(t, h)
	})

	// Nested Select, Menu, or Popover inside a DismissOnBackdrop dialog:
	// first scrim click closes only the popup; second scrim click closes the dialog.
	for _, kind := range []string{"select", "menu", "popover"} {
		t.Run("nested-"+kind, func(t *testing.T) {
			open := true
			popOpen := false
			selIdx := 0
			var triggerRef Ref
			v := newView(func(cx *Cx) Element {
				root := Div().ID("root")
				if open {
					var content Element
					switch kind {
					case "select":
						opts := []string{"Alpha", "Beta"}
						content = SelectStrings("pick", opts).SelectedKey(opts[selIdx]).
							OnSelect(func(_ *Cx, _ string, item string) {
								if item == "Beta" {
									selIdx = 1
								} else {
									selIdx = 0
								}
							})
					case "menu":
						content = Button("more", "More").Menu(MenuItem{Title: "One"})
					case "popover":
						box := Div().Child(
							Button("trigger", "Details").Ref(&triggerRef).OnClick(func(*Cx) { popOpen = !popOpen }),
						)
						if popOpen {
							box.Child(Popover("pop").Trigger(&triggerRef).Label("Details").
								OnDismiss(func(*Cx) { popOpen = false }).
								Content(Text("Nested popover")))
						}
						content = box
					}
					root.Child(Dialog("dlg").Title("Settings").Content(content).
						Cancel("Cancel", nil).
						OnDismiss(func(*Cx) { open = false }).
						DismissOnBackdrop(true))
				}
				return root
			})
			h := NewHeadless(v, HeadlessOptions{Width: 600, Height: 400, verifyIncremental: true})
			defer h.Close()

			var popupID string
			switch kind {
			case "select":
				must(t, h.Click("root/dlg/body/pick"))
				popupID = "root/dlg/body/pick/options"
			case "menu":
				must(t, h.Click("root/dlg/body/more"))
				popupID = "root/dlg/body/more/menu"
			case "popover":
				must(t, h.Click("root/dlg/body/trigger"))
				popupID = "root/dlg/body/pop"
			}
			if h.Find(popupID) == nil {
				t.Fatalf("nested %s (%s) did not open", kind, popupID)
			}

			// First click on scrim closes only the nested popup.
			h.ClickAt(10, 10)
			if h.Find(popupID) != nil {
				t.Fatalf("first scrim click did not close nested %s", kind)
			}
			if !open || h.Find("root/dlg") == nil {
				t.Fatalf("first scrim click also closed the dialog (open=%v)", open)
			}

			// Second click on scrim closes the dialog.
			h.ClickAt(10, 10)
			if open || h.Find("root/dlg") != nil {
				t.Fatalf("second scrim click did not close dialog (open=%v)", open)
			}
			noErrors(t, h)
		})
	}

	// Toast above a DismissOnBackdrop dialog: clicking the toast does not dismiss the dialog.
	t.Run("toast-does-not-dismiss", func(t *testing.T) {
		open, retried := true, 0
		v := newView(func(cx *Cx) Element {
			root := Div().ID("root")
			if open {
				root.Child(Dialog("dlg").Title("Dialog").
					Content(Button("show-toast", "Toast").OnClick(func(cx *Cx) {
						cx.Toast(Toast{Text: "Saved", Action: "Undo", OnAction: func(*Cx) { retried++ }})
					})).
					Cancel("Cancel", nil).
					OnDismiss(func(*Cx) { open = false }).
					DismissOnBackdrop(true))
			}
			return root
		})
		h := NewHeadless(v, HeadlessOptions{Width: 600, Height: 400, verifyIncremental: true})
		defer h.Close()
		must(t, h.Click("root/dlg/body/show-toast"))
		must(t, h.Click("toasts/t1/action"))
		if retried != 1 || !open || h.Find("root/dlg") == nil {
			t.Fatalf("toast action dismissed dialog: retried=%d open=%v", retried, open)
		}
		noErrors(t, h)
	})

	// Unnamed dialog supports DismissOnBackdrop with both Cancel and OnDismiss-only.
	for _, withCancel := range []bool{false, true} {
		name := "unnamed-ondismiss"
		if withCancel {
			name = "unnamed-cancel"
		}
		t.Run(name, func(t *testing.T) {
			open := true
			var log []string
			v := newView(func(*Cx) Element {
				root := Div().ID("root")
				if open {
					d := Dialog("").Title("Unnamed").
						OnDismiss(func(*Cx) { log = append(log, "dismiss"); open = false }).
						DismissOnBackdrop(true)
					if withCancel {
						d.Cancel("Cancel", func(*Cx) { log = append(log, "cancel") })
					}
					root.Child(d)
				}
				return root
			})
			h := NewHeadless(v, HeadlessOptions{Width: 600, Height: 400, verifyIncremental: true})
			defer h.Close()
			h.ClickAt(10, 10)
			want := []string{"dismiss"}
			if withCancel {
				want = []string{"cancel", "dismiss"}
			}
			if open || !slices.Equal(log, want) {
				t.Fatalf("unnamed backdrop dismiss: open=%v log=%v want=%v", open, log, want)
			}
			noErrors(t, h)
		})
	}

	// dismissAllLayers skips dialog scrim layers while still dismissing popups above it.
	t.Run("dismissAllLayers-skips-scrim", func(t *testing.T) {
		open := true
		v := newView(func(*Cx) Element {
			root := Div().ID("root")
			if open {
				root.Child(Dialog("dlg").Title("Dialog").
					Content(Button("more", "More").Menu(MenuItem{Title: "One"})).
					Cancel("Cancel", nil).
					OnDismiss(func(*Cx) { open = false }).
					DismissOnBackdrop(true))
			}
			return root
		})
		h := NewHeadless(v, HeadlessOptions{Width: 600, Height: 400, verifyIncremental: true})
		defer h.Close()
		must(t, h.Click("root/dlg/body/more"))
		if h.Find("root/dlg/body/more/menu") == nil {
			t.Fatal("menu did not open")
		}
		h.do(func() { h.w.dismissAllLayers() })
		if h.Find("root/dlg/body/more/menu") != nil {
			t.Fatal("dismissAllLayers did not close menu")
		}
		if !open || h.Find("root/dlg") == nil {
			t.Fatalf("dismissAllLayers closed dialog scrim (open=%v)", open)
		}
		noErrors(t, h)
	})
}
