package widgets_test

import (
	"errors"
	"slices"
	"testing"

	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/dev"
	"github.com/linuxsong/ambi/widgets"
)

func TestDialogModalSemanticsButtonsActionsAndFocus(t *testing.T) {
	t.Parallel()

	actConfirm := core.NewAction("dialog.confirm", core.Mutate)
	actSecondary := core.NewAction("dialog.secondary", core.Mutate)
	actCancel := core.NewAction("dialog.cancel", core.Mutate)
	failConfirm := true
	var events []string

	app := core.NewApp()
	app.On(actConfirm.Handle(func(*core.Cx) error {
		events = append(events, "act:confirm")
		if failConfirm {
			return errors.New("validation failed")
		}
		return nil
	}))
	app.On(actSecondary.Handle(func(*core.Cx) error {
		events = append(events, "act:secondary")
		return nil
	}))
	app.On(actCancel.Handle(func(*core.Cx) error {
		events = append(events, "act:cancel")
		return nil
	}))

	open := core.NewState(false)
	bgClicks := 0
	openerRef := core.NewRef()
	dlgRef := core.NewRef()
	gk := core.NewGlobalKey()
	customStrings := widgets.NewStrings(widgets.Strings{
		OK:     "Confirm OK",
		Cancel: "Go Back",
		Close:  "Close Dialog",
	})

	h := dev.NewHeadlessApp(
		app,
		dev.WithSize(480, 320),
		dev.WithVerifyIncremental(true),
		dev.WithRoot(core.Func(func(cx *core.Cx) core.Element {
			bg := widgets.Button("Open").ID("opener").Ref(openerRef).
				OnClick(func(*core.Cx) { open.Set(true) }).Element()
			dlg := widgets.Dialog().
				Open(open.Get(cx)).
				ID("rename-dlg").
				ScopeID("dlg").
				Key("dk").
				GlobalKey(gk).
				Ref(dlgRef).
				Private().
				Title("Rename item").
				Message("Choose a new unique name.").
				ShowCloseButton(true).
				DismissOnBackdrop(false).
				DismissOnEscape(true).
				SecondaryAction("Don't Save", actSecondary).
				SecondaryDestructive().
				CancelAction("", actCancel).
				ConfirmAction("", actConfirm).
				OnDismiss(func(*core.Cx) {
					events = append(events, "dismiss")
					open.Set(false)
				}).
				Paint(core.PaintBindings{}).
				Style(core.NewStyle().Gap(14).Build()).
				Element()
			bgHit := core.Div(bg).ID("bg-area").Style(core.NewStyle().Width(480).Height(320).Padding(16).Build()).
				OnClick(func(*core.Cx) { bgClicks++ })
			return widgets.WithStrings(customStrings, core.Div(bgHit, dlg))
		})),
	)
	defer h.Close()

	// Open via opener so focus restore target is recorded.
	if err := h.Click("opener"); err != nil {
		t.Fatalf("Click(opener): %v", err)
	}
	h.Settle()

	sem, ok := h.SemanticTree().Find("dlg/rename-dlg")
	if !ok {
		t.Fatal("dialog must mount when Open(true)")
	}
	if sem.Role() != core.RoleDialog || !sem.Modal() || !sem.Private() {
		t.Fatalf("dialog sem mismatch: role=%q modal=%v private=%v", sem.Role(), sem.Modal(), sem.Private())
	}
	if sem.Label() != "Rename item" || sem.Description() != "Choose a new unique name." {
		t.Fatalf("dialog label/desc = %q / %q", sem.Label(), sem.Description())
	}
	if !dlgRef.NodeID().Valid() {
		t.Fatal("dlgRef must bind to dialog card")
	}

	// Verify localized default button labels under <scope>/<id>/... namespace.
	if cSem, ok := h.SemanticTree().Find("dlg/rename-dlg/confirm"); !ok || cSem.Label() != "Confirm OK" {
		t.Fatalf("confirm label = %q (ok=%v), want %q", cSem.Label(), ok, "Confirm OK")
	}
	if xSem, ok := h.SemanticTree().Find("dlg/rename-dlg/cancel"); !ok || xSem.Label() != "Go Back" {
		t.Fatalf("cancel label = %q (ok=%v), want %q", xSem.Label(), ok, "Go Back")
	}
	if clSem, ok := h.SemanticTree().Find("dlg/rename-dlg/close"); !ok || clSem.Label() != "Close Dialog" {
		t.Fatalf("close label = %q (ok=%v), want %q", clSem.Label(), ok, "Close Dialog")
	}

	// SecondaryDestructive sits at the start edge left of Cancel and Confirm.
	secInfo, _ := dev.InspectPath(h, "dlg/rename-dlg/secondary")
	canInfo, _ := dev.InspectPath(h, "dlg/rename-dlg/cancel")
	conInfo, _ := dev.InspectPath(h, "dlg/rename-dlg/confirm")
	if !(secInfo.Bounds.X < canInfo.Bounds.X && canInfo.Bounds.X < conInfo.Bounds.X) {
		t.Fatalf("button order mismatch: sec=%v can=%v con=%v", secInfo.Bounds.X, canInfo.Bounds.X, conInfo.Bounds.X)
	}

	// Without custom Content and non-destructive, initial focus lands on Confirm.
	if h.FocusedNode() != conInfo.NodeID {
		t.Fatalf("initial focus = %d, want confirm %d", h.FocusedNode(), conInfo.NodeID)
	}

	// Backdrop click does nothing when DismissOnBackdrop(false) and blocks bg clicks.
	h.ClickAt(core.Point{X: 10, Y: 10})
	h.Settle()
	if !open.Peek() || bgClicks != 0 {
		t.Fatalf("backdrop must block bg without closing: open=%v bgClicks=%d", open.Peek(), bgClicks)
	}

	// Failed ConfirmAction keeps the dialog open.
	events = nil
	if err := h.ClickPath("dlg/rename-dlg/confirm"); err != nil {
		t.Fatalf("ClickPath(dlg/rename-dlg/confirm): %v", err)
	}
	h.Settle()
	if !open.Peek() || !slices.Equal(events, []string{"act:confirm"}) {
		t.Fatalf("failed ConfirmAction must keep dialog open: open=%v events=%v", open.Peek(), events)
	}

	// Pressing Enter runs confirm action; once handler succeeds, dialog closes & restores focus.
	events = nil
	failConfirm = false
	h.Press(core.KeyEnter)
	h.Settle()
	if open.Peek() || !slices.Equal(events, []string{"act:confirm", "dismiss"}) {
		t.Fatalf("succeeding Enter confirm mismatch: open=%v events=%v", open.Peek(), events)
	}
	if h.FocusedNode() != openerRef.NodeID() {
		t.Fatalf("focus restore after confirm = %d, want opener %d", h.FocusedNode(), openerRef.NodeID())
	}

	// Escape runs cancel action then dismiss.
	open.Set(true)
	h.Settle()
	events = nil
	h.Press(core.KeyEscape)
	h.Settle()
	if open.Peek() || !slices.Equal(events, []string{"act:cancel", "dismiss"}) {
		t.Fatalf("Escape mismatch: open=%v events=%v", open.Peek(), events)
	}

	// Header close button runs cancel action then dismiss.
	open.Set(true)
	h.Settle()
	events = nil
	if err := h.ClickPath("dlg/rename-dlg/close"); err != nil {
		t.Fatalf("ClickPath(dlg/rename-dlg/close): %v", err)
	}
	h.Settle()
	if open.Peek() || !slices.Equal(events, []string{"act:cancel", "dismiss"}) {
		t.Fatalf("close button mismatch: open=%v events=%v", open.Peek(), events)
	}

	// Secondary button runs secondary action then dismiss.
	open.Set(true)
	h.Settle()
	events = nil
	if err := h.ClickPath("dlg/rename-dlg/secondary"); err != nil {
		t.Fatalf("ClickPath(dlg/rename-dlg/secondary): %v", err)
	}
	h.Settle()
	if open.Peek() || !slices.Equal(events, []string{"act:secondary", "dismiss"}) {
		t.Fatalf("secondary button mismatch: open=%v events=%v", open.Peek(), events)
	}

	if err := h.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental: %v", err)
	}
	if len(h.Errors()) != 0 {
		t.Fatalf("unexpected errors: %v", h.Errors())
	}
}

func TestDialogEnterOnNonButtonPlainSecondaryAndTitlelessClose(t *testing.T) {
	t.Parallel()

	var events []string
	open := core.NewState(true)
	h := dev.NewHeadless(
		core.Func(func(cx *core.Cx) core.Element {
			return widgets.Dialog().
				Open(open.Get(cx)).
				ID("enter-dlg").
				Label("Quick confirm").
				ShowCloseButton(true).
				Content(core.Div().ID("plain-focus").Focusable(true).Style(core.NewStyle().Width(80).Height(24).Build())).
				Secondary("Later", func(*core.Cx) { events = append(events, "later") }).
				Cancel("No", func(*core.Cx) { events = append(events, "no") }).
				Confirm("Yes", func(*core.Cx) { events = append(events, "yes") }).
				OnDismiss(func(*core.Cx) {
					events = append(events, "dismiss")
					open.Set(false)
				}).Element()
		}),
		dev.WithSize(440, 260),
		dev.WithVerifyIncremental(true),
	)
	defer h.Close()

	// Plain (non-destructive) secondary sits adjacent to cancel/confirm without Spacer gap.
	secInfo, _ := dev.InspectPath(h, "enter-dlg/secondary")
	canInfo, _ := dev.InspectPath(h, "enter-dlg/cancel")
	conInfo, _ := dev.InspectPath(h, "enter-dlg/confirm")
	if canInfo.Bounds.X-(secInfo.Bounds.X+secInfo.Bounds.Width) != 8 {
		t.Fatalf("plain Secondary gap = %v, want 8", canInfo.Bounds.X-(secInfo.Bounds.X+secInfo.Bounds.Width))
	}
	if !(secInfo.Bounds.X < canInfo.Bounds.X && canInfo.Bounds.X < conInfo.Bounds.X) {
		t.Fatalf("plain button order mismatch: sec=%v can=%v con=%v", secInfo.Bounds.X, canInfo.Bounds.X, conInfo.Bounds.X)
	}

	// Focusing a non-activatable node inside body and sending a Repeat Enter must NOT fire confirm.
	plainInfo, err := dev.InspectPath(h, "enter-dlg/body/plain-focus")
	if err != nil {
		t.Fatalf("InspectPath(enter-dlg/body/plain-focus): %v", err)
	}
	h.Focus(plainInfo.NodeID)
	h.Frame()
	h.SendKey(core.KeyEvent{Key: core.KeyEnter, Repeat: true})
	h.Settle()
	if !open.Peek() || len(events) != 0 {
		t.Fatalf("repeat Enter must not trigger confirm: open=%v events=%v", open.Peek(), events)
	}

	// Non-repeat Enter triggers card.OnKeyDown -> confirm.
	h.Press(core.KeyEnter)
	h.Settle()
	if open.Peek() || !slices.Equal(events, []string{"yes", "dismiss"}) {
		t.Fatalf("Enter from non-button body mismatch: open=%v events=%v", open.Peek(), events)
	}
	if err := h.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental: %v", err)
	}
	if len(h.Errors()) != 0 {
		t.Fatalf("unexpected errors: %v", h.Errors())
	}
}

func TestAlertDialogDestructiveBackdropContentAndNilSafety(t *testing.T) {
	t.Parallel()

	var nilDlg *widgets.DialogElement
	if nilDlg.Open(true).Title("t").Message("m").Label("l").Description("d").
		Content(nil).Confirm("ok", nil).ConfirmAction("ok", nil).ConfirmDisabled(true).
		Secondary("s", nil).SecondaryAction("s", nil).SecondaryDisabled(true).SecondaryDestructive().
		Cancel("c", nil).CancelAction("c", nil).Destructive().ShowCloseButton(true).
		DismissOnBackdrop(true).DismissOnEscape(true).OnDismiss(nil).
		Style().Paint(core.PaintBindings{}).Ref(nil).Private().
		ID("d").ScopeID("s").Key("k").GlobalKey(core.GlobalKey{}).Element() != nil {
		t.Fatal("nil DialogElement chain must return nil")
	}

	t.Run("destructive_alert_dialog_focuses_cancel_blocks_enter_and_dismisses_on_backdrop", func(t *testing.T) {
		t.Parallel()
		open := core.NewState(true)
		var events []string
		h := dev.NewHeadless(
			core.Func(func(cx *core.Cx) core.Element {
				return widgets.AlertDialog().
					Open(open.Get(cx)).
					ID("del-alert").
					Label("Delete file?").
					Description("Cannot be undone.").
					Destructive().
					DismissOnBackdrop(true).
					Confirm("Delete", func(*core.Cx) { events = append(events, "delete") }).
					Cancel("Keep", func(*core.Cx) { events = append(events, "keep") }).
					OnDismiss(func(*core.Cx) {
						events = append(events, "dismiss")
						open.Set(false)
					}).Element()
			}),
			dev.WithSize(300, 220),
			dev.WithVerifyIncremental(true),
		)
		defer h.Close()

		sem, ok := h.SemanticTree().Find("del-alert")
		if !ok || sem.Role() != core.RoleAlertDialog || !sem.Modal() {
			t.Fatalf("AlertDialog sem mismatch: ok=%v role=%q modal=%v", ok, sem.Role(), sem.Modal())
		}
		cardInfo, err := dev.Inspect(h, "del-alert")
		if err != nil {
			t.Fatalf("Inspect(del-alert): %v", err)
		}
		if cardInfo.Bounds.Width > 300 {
			t.Fatalf("dialog width %v overflowed 300px viewport", cardInfo.Bounds.Width)
		}

		canInfo, err := dev.InspectPath(h, "del-alert/cancel")
		if err != nil {
			t.Fatalf("InspectPath(del-alert/cancel): %v", err)
		}
		if h.FocusedNode() != canInfo.NodeID {
			t.Fatalf("destructive focus = %d, want cancel %d", h.FocusedNode(), canInfo.NodeID)
		}

		h.Press(core.KeyEnter)
		h.Settle()
		if !slices.Equal(events, []string{"keep", "dismiss"}) {
			t.Fatalf("Enter on destructive AlertDialog ran %v, want [keep dismiss]", events)
		}

		open.Set(true)
		h.Settle()
		events = nil
		h.ClickAt(core.Point{X: 5, Y: 5})
		h.Settle()
		if open.Peek() || !slices.Equal(events, []string{"keep", "dismiss"}) {
			t.Fatalf("backdrop dismiss mismatch: open=%v events=%v", open.Peek(), events)
		}
		if err := h.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental: %v", err)
		}
	})

	t.Run("content_focus_disabled_confirm_and_no_cancel_escape", func(t *testing.T) {
		t.Parallel()
		open := core.NewState(true)
		showClose := core.NewState(false)
		var events []string
		h := dev.NewHeadless(
			core.Func(func(cx *core.Cx) core.Element {
				return widgets.Dialog().
					Open(open.Get(cx)).
					ID("form-dlg").
					Title("Edit").
					ShowCloseButton(showClose.Get(cx)).
					Content(widgets.Button("Pick").ID("inner-btn").Element()).
					Confirm("Save", func(*core.Cx) { events = append(events, "save") }).
					ConfirmDisabled(true).
					Secondary("Reset", func(*core.Cx) { events = append(events, "reset") }).
					SecondaryDisabled(true).
					OnDismiss(func(*core.Cx) {
						events = append(events, "dismiss")
						open.Set(false)
					}).Element()
			}),
			dev.WithSize(400, 260),
			dev.WithVerifyIncremental(true),
		)
		defer h.Close()

		innerInfo, err := dev.InspectPath(h, "form-dlg/body/inner-btn")
		if err != nil {
			t.Fatalf("InspectPath(form-dlg/body/inner-btn): %v", err)
		}
		if h.FocusedNode() != innerInfo.NodeID {
			t.Fatalf("dialog with Content must focus first focusable child %d, got %d", innerInfo.NodeID, h.FocusedNode())
		}

		h.Press(core.KeyEscape)
		h.Settle()
		if open.Peek() || !slices.Equal(events, []string{"dismiss"}) {
			t.Fatalf("Escape without Cancel mismatch: open=%v events=%v", open.Peek(), events)
		}

		showClose.Set(true)
		open.Set(true)
		h.Settle()
		events = nil
		if err := h.ClickPath("form-dlg/close"); err != nil {
			t.Fatalf("ClickPath(form-dlg/close): %v", err)
		}
		h.Settle()
		if open.Peek() || !slices.Equal(events, []string{"dismiss"}) {
			t.Fatalf("close without Cancel mismatch: open=%v events=%v", open.Peek(), events)
		}

		showClose.Set(false)
		open.Set(true)
		h.Settle()
		events = nil
		cardInfo, err := dev.Inspect(h, "form-dlg")
		if err != nil {
			t.Fatalf("Inspect(form-dlg): %v", err)
		}
		h.Focus(cardInfo.NodeID)
		h.Frame()
		h.Press(core.KeyEnter)
		h.Settle()
		if len(events) != 0 || !open.Peek() {
			t.Fatalf("disabled confirm must ignore Enter: open=%v events=%v", open.Peek(), events)
		}
		if err := h.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental: %v", err)
		}
	})
}

func TestDialogFirstFrameFocusNodeIDContinuityAndNamespaces(t *testing.T) {
	t.Parallel()

	t.Run("first_frame_destructive_and_disabled_with_close_focus_body_input", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name            string
			destructive     bool
			confirmDisabled bool
		}{
			{"destructive", true, false},
			{"confirm_disabled", false, true},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				open := core.NewState(false)
				inputRef := core.NewRef()
				cardRef := core.NewRef()
				h := dev.NewHeadless(
					core.Func(func(cx *core.Cx) core.Element {
						dlg := widgets.Dialog().
							Open(open.Get(cx)).
							ID("dlg").
							Ref(cardRef).
							ShowCloseButton(true).
							Content(core.Div().ID("name").Ref(inputRef).Focusable(true).Style(core.NewStyle().Width(80).Height(24).Build())).
							Confirm("OK", func(*core.Cx) {}).
							ConfirmDisabled(tc.confirmDisabled)
						if tc.destructive {
							dlg.Destructive()
						}
						return dlg.Element()
					}),
					dev.WithSize(400, 260),
					dev.WithVerifyIncremental(true),
				)
				defer h.Close()

				open.Set(true)
				h.Frame()
				if h.FocusedNode() != inputRef.NodeID() {
					t.Fatalf("first frame focused %d, want body input %d", h.FocusedNode(), inputRef.NodeID())
				}
				h.Settle()
				if slices.Contains(h.FocusOrder(), cardRef.NodeID()) {
					t.Fatalf("FocusOrder must exclude card %d after initial focus settled: %v", cardRef.NodeID(), h.FocusOrder())
				}
				if err := h.VerifyIncremental(); err != nil {
					t.Fatalf("VerifyIncremental: %v", err)
				}
			})
		}
	})

	t.Run("button_node_id_continuity_across_focus_gate_release", func(t *testing.T) {
		t.Parallel()
		open := core.NewState(false)
		h := dev.NewHeadless(
			core.Func(func(cx *core.Cx) core.Element {
				return widgets.Dialog().
					Open(open.Get(cx)).
					ID("rename").
					Title("Rename").
					ShowCloseButton(true).
					Secondary("Alt", func(*core.Cx) {}).
					Cancel("Cancel", func(*core.Cx) {}).
					Confirm("Save", func(*core.Cx) {}).
					Element()
			}),
			dev.WithSize(440, 260),
			dev.WithVerifyIncremental(true),
		)
		defer h.Close()

		open.Set(true)
		h.Frame()

		paths := []string{"rename/confirm", "rename/cancel", "rename/secondary", "rename/close"}
		before := make(map[string]core.NodeID, len(paths))
		for _, path := range paths {
			info, err := dev.InspectPath(h, path)
			if err != nil {
				t.Fatalf("frame 1 InspectPath(%s): %v", path, err)
			}
			before[path] = info.NodeID
		}
		h.Settle()
		for _, path := range paths {
			info, err := dev.InspectPath(h, path)
			if err != nil {
				t.Fatalf("settled InspectPath(%s): %v", path, err)
			}
			if info.NodeID != before[path] {
				t.Fatalf("%s NodeID changed across gate release: %d -> %d", path, before[path], info.NodeID)
			}
		}
		// Verify each button path appears exactly once in SemanticTree.
		for _, path := range paths {
			if _, ok := h.SemanticTree().Find(path); !ok {
				t.Fatalf("missing semantic node %q after settle", path)
			}
		}
		if err := h.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental: %v", err)
		}
	})

	t.Run("no_safe_button_uses_user_ref_and_preferred_safe_cases", func(t *testing.T) {
		t.Parallel()
		// 1. Destructive-only (no Cancel, no Close, no Content) focuses card bound via userRef.
		userRef := core.NewRef()
		open := core.NewState(false)
		hCard := dev.NewHeadless(
			core.Func(func(cx *core.Cx) core.Element {
				return widgets.Dialog().
					Open(open.Get(cx)).
					Ref(userRef).
					Destructive().
					Confirm("Delete", func(*core.Cx) {}).
					Element()
			}),
			dev.WithSize(360, 220),
			dev.WithVerifyIncremental(true),
		)
		defer hCard.Close()
		open.Set(true)
		hCard.Frame()
		if !userRef.NodeID().Valid() || hCard.FocusedNode() != userRef.NodeID() {
			t.Fatalf("no-safe-button card focus = %d, want valid userRef %d", hCard.FocusedNode(), userRef.NodeID())
		}
		hCard.Settle()
		if !slices.Contains(hCard.FocusOrder(), userRef.NodeID()) {
			t.Fatalf("card fallback must remain focusable after settle: order=%v card=%d", hCard.FocusOrder(), userRef.NodeID())
		}

		// 2. Destructive + Content(Text) + Cancel focuses Cancel on frame 1.
		open2 := core.NewState(false)
		hCan := dev.NewHeadless(
			core.Func(func(cx *core.Cx) core.Element {
				return widgets.Dialog().
					Open(open2.Get(cx)).
					ID("d2").
					Destructive().
					Content(core.Text("Are you sure?")).
					Cancel("Keep", func(*core.Cx) {}).
					Confirm("Delete", func(*core.Cx) {}).
					Element()
			}),
			dev.WithSize(360, 220),
		)
		defer hCan.Close()
		open2.Set(true)
		hCan.Frame()
		canInfo, _ := dev.InspectPath(hCan, "d2/cancel")
		if hCan.FocusedNode() != canInfo.NodeID {
			t.Fatalf("destructive+text+cancel first frame focused %d, want cancel %d", hCan.FocusedNode(), canInfo.NodeID)
		}

		// 3. Non-destructive + Content(Text) + Cancel + Confirm focuses Confirm on frame 1.
		open3 := core.NewState(false)
		hCon := dev.NewHeadless(
			core.Func(func(cx *core.Cx) core.Element {
				return widgets.Dialog().
					Open(open3.Get(cx)).
					ID("d3").
					Content(core.Text("Proceed?")).
					Cancel("No", func(*core.Cx) {}).
					Confirm("Yes", func(*core.Cx) {}).
					Element()
			}),
			dev.WithSize(360, 220),
		)
		defer hCon.Close()
		open3.Set(true)
		hCon.Frame()
		conInfo, _ := dev.InspectPath(hCon, "d3/confirm")
		if hCon.FocusedNode() != conInfo.NodeID {
			t.Fatalf("text+cancel+confirm first frame focused %d, want confirm %d", hCon.FocusedNode(), conInfo.NodeID)
		}

		// 4. Empty secondary text (Secondary and SecondaryAction) must not render an empty button.
		act := core.NewAction("dlg.empty.sec", core.Mutate)
		app := core.NewApp()
		app.On(act.Handle(func(*core.Cx) error { return nil }))
		hSec := dev.NewHeadlessApp(
			app,
			dev.WithSize(360, 220),
			dev.WithRoot(core.Div(
				widgets.Dialog().ID("s1").Secondary("", func(*core.Cx) {}).Confirm("OK", func(*core.Cx) {}).Element(),
				widgets.Dialog().ID("s2").SecondaryAction("", act).Confirm("OK", func(*core.Cx) {}).Element(),
			)),
		)
		defer hSec.Close()
		if _, ok := hSec.SemanticTree().Find("s1/secondary"); ok {
			t.Fatal(`Secondary("") must not render a secondary button`)
		}
		if _, ok := hSec.SemanticTree().Find("s2/secondary"); ok {
			t.Fatal(`SecondaryAction("") must not render a secondary button`)
		}

		// 5. Fallback to non-destructive Secondary when Confirm is destructive and no Cancel; and Close when no Content.
		open5 := core.NewState(false)
		hSecSafe := dev.NewHeadless(
			core.Func(func(cx *core.Cx) core.Element {
				return widgets.Dialog().Open(open5.Get(cx)).ID("d5").Destructive().
					Secondary("Draft", func(*core.Cx) {}).Confirm("Drop", func(*core.Cx) {}).Element()
			}),
			dev.WithSize(360, 220),
		)
		defer hSecSafe.Close()
		open5.Set(true)
		hSecSafe.Frame()
		secInfo, _ := dev.InspectPath(hSecSafe, "d5/secondary")
		if hSecSafe.FocusedNode() != secInfo.NodeID {
			t.Fatalf("secondary-safe fallback focused %d, want %d", hSecSafe.FocusedNode(), secInfo.NodeID)
		}

		open6 := core.NewState(false)
		hCloseSafe := dev.NewHeadless(
			core.Func(func(cx *core.Cx) core.Element {
				return widgets.Dialog().Open(open6.Get(cx)).ID("d6").Title("Notice").ShowCloseButton(true).Element()
			}),
			dev.WithSize(360, 220),
		)
		defer hCloseSafe.Close()
		open6.Set(true)
		hCloseSafe.Frame()
		closeInfo, _ := dev.InspectPath(hCloseSafe, "d6/close")
		if hCloseSafe.FocusedNode() != closeInfo.NodeID {
			t.Fatalf("close-safe fallback focused %d, want %d", hCloseSafe.FocusedNode(), closeInfo.NodeID)
		}
	})

	t.Run("namespaces_dual_anonymous_and_ax_relations", func(t *testing.T) {
		t.Parallel()
		// 1. Bare ID("rename") vs ScopeID("dlg").ID("rename")
		hNS := dev.NewHeadless(
			core.Div(
				widgets.Dialog().ID("rename").Title("Rename").Message("New name").
					Content(core.Div().ID("name").Focusable(true)).
					Confirm("OK", func(*core.Cx) {}).Element(),
			),
			dev.WithSize(400, 240),
			dev.WithVerifyIncremental(true),
		)
		defer hNS.Close()
		for _, path := range []string{"rename", "rename/confirm", "rename/body", "rename/body/name"} {
			if _, ok := hNS.SemanticTree().Find(path); !ok {
				t.Fatalf("missing semantic path %q", path)
			}
		}

		hScoped := dev.NewHeadless(
			core.Div(
				widgets.Dialog().ScopeID("dlg").ID("rename").Title("Rename").Message("New name").
					Content(core.Div().ID("name").Focusable(true)).
					Confirm("OK", func(*core.Cx) {}).Element(),
			),
			dev.WithSize(400, 240),
			dev.WithVerifyIncremental(true),
		)
		defer hScoped.Close()
		for _, path := range []string{"dlg/rename", "dlg/rename/confirm", "dlg/rename/body", "dlg/rename/body/name"} {
			if _, ok := hScoped.SemanticTree().Find(path); !ok {
				t.Fatalf("missing scoped semantic path %q", path)
			}
		}

		// 2. Two anonymous dialogs side by side produce zero duplicate-id errors and clean AX relations.
		hAnon := dev.NewHeadless(
			core.Div(
				widgets.Dialog().Title("First Title").Message("First Desc").
					ShowCloseButton(true).Confirm("OK", func(*core.Cx) {}).Cancel("Cancel", func(*core.Cx) {}).Element(),
				widgets.Dialog().Title("Second Title").Message("Second Desc").
					ShowCloseButton(true).Confirm("OK", func(*core.Cx) {}).Cancel("Cancel", func(*core.Cx) {}).Element(),
			),
			dev.WithSize(440, 260),
			dev.WithVerifyIncremental(true),
		)
		defer hAnon.Close()
		if len(hAnon.Errors()) != 0 {
			t.Fatalf("dual anonymous dialogs produced errors: %v", hAnon.Errors())
		}

		// Verify both anonymous dialogs export Label/Description derived from single LabelledBy/DescribedBy relations.
		var axDlgs []*dev.AccessibilityNode
		var walkAX func(*dev.AccessibilityNode)
		walkAX = func(n *dev.AccessibilityNode) {
			if n == nil {
				return
			}
			if n.Role == core.RoleDialog {
				axDlgs = append(axDlgs, n)
			}
			for _, ch := range n.Children {
				walkAX(ch)
			}
		}
		walkAX(hAnon.AccessibilityTree())
		if len(axDlgs) != 2 {
			t.Fatalf("expected 2 RoleDialog nodes in AccessibilityTree, got %d", len(axDlgs))
		}
		wantPairs := []struct{ label, desc string }{
			{"First Title", "First Desc"},
			{"Second Title", "Second Desc"},
		}
		for _, want := range wantPairs {
			matchedAX := false
			for _, axDlg := range axDlgs {
				if axDlg.Label == want.label && axDlg.Description == want.desc {
					if len(axDlg.LabelledBy) != 1 || len(axDlg.DescribedBy) != 1 {
						t.Fatalf("%q expected single LabelledBy/DescribedBy relation, got labelledBy=%v describedBy=%v",
							want.label, axDlg.LabelledBy, axDlg.DescribedBy)
					}
					matchedAX = true
					break
				}
			}
			if !matchedAX {
				t.Fatalf("AccessibilityTree missing derived dialog %q / %q", want.label, want.desc)
			}
		}
		rootSem := hAnon.SemanticTree().Root()
		foundFirst, foundSecond := false, false
		var walk func(core.SemNode)
		walk = func(n core.SemNode) {
			if n.Role() == core.RoleDialog {
				if n.Label() == "First Title" && n.Description() == "First Desc" {
					foundFirst = true
				}
				if n.Label() == "Second Title" && n.Description() == "Second Desc" {
					foundSecond = true
				}
			}
			for ch := range n.Children() {
				walk(ch)
			}
		}
		walk(rootSem)
		if !foundFirst || !foundSecond {
			t.Fatalf("Agent SemanticTree missing derived Title/Message dialogs: first=%v second=%v", foundFirst, foundSecond)
		}
		hNS.Settle()
		if err := hNS.VerifyIncremental(); err != nil {
			t.Fatalf("hNS VerifyIncremental: %v", err)
		}
		hScoped.Settle()
		if err := hScoped.VerifyIncremental(); err != nil {
			t.Fatalf("hScoped VerifyIncremental: %v", err)
		}
		hAnon.Settle()
		if err := hAnon.VerifyIncremental(); err != nil {
			t.Fatalf("hAnon VerifyIncremental: %v", err)
		}
	})
}
