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

	// Verify localized default button labels from StringSet.
	if cSem, ok := h.SemanticTree().Find("dlg/confirm"); !ok || cSem.Label() != "Confirm OK" {
		t.Fatalf("confirm label = %q (ok=%v), want %q", cSem.Label(), ok, "Confirm OK")
	}
	if xSem, ok := h.SemanticTree().Find("dlg/cancel"); !ok || xSem.Label() != "Go Back" {
		t.Fatalf("cancel label = %q (ok=%v), want %q", xSem.Label(), ok, "Go Back")
	}
	if clSem, ok := h.SemanticTree().Find("dlg/close"); !ok || clSem.Label() != "Close Dialog" {
		t.Fatalf("close label = %q (ok=%v), want %q", clSem.Label(), ok, "Close Dialog")
	}

	// SecondaryDestructive sits at the start edge left of Cancel and Confirm.
	secInfo, _ := dev.InspectPath(h, "dlg/secondary")
	canInfo, _ := dev.InspectPath(h, "dlg/cancel")
	conInfo, _ := dev.InspectPath(h, "dlg/confirm")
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
	if err := h.ClickPath("dlg/confirm"); err != nil {
		t.Fatalf("ClickPath(dlg/confirm): %v", err)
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
	if err := h.ClickPath("dlg/close"); err != nil {
		t.Fatalf("ClickPath(dlg/close): %v", err)
	}
	h.Settle()
	if open.Peek() || !slices.Equal(events, []string{"act:cancel", "dismiss"}) {
		t.Fatalf("close button mismatch: open=%v events=%v", open.Peek(), events)
	}

	// Secondary button runs secondary action then dismiss.
	open.Set(true)
	h.Settle()
	events = nil
	if err := h.ClickPath("dlg/secondary"); err != nil {
		t.Fatalf("ClickPath(dlg/secondary): %v", err)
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
	secInfo, _ := dev.Inspect(h, "secondary")
	canInfo, _ := dev.Inspect(h, "cancel")
	conInfo, _ := dev.Inspect(h, "confirm")
	if canInfo.Bounds.X-(secInfo.Bounds.X+secInfo.Bounds.Width) != 8 {
		t.Fatalf("plain Secondary gap = %v, want 8", canInfo.Bounds.X-(secInfo.Bounds.X+secInfo.Bounds.Width))
	}
	if !(secInfo.Bounds.X < canInfo.Bounds.X && canInfo.Bounds.X < conInfo.Bounds.X) {
		t.Fatalf("plain button order mismatch: sec=%v can=%v con=%v", secInfo.Bounds.X, canInfo.Bounds.X, conInfo.Bounds.X)
	}

	// Focusing a non-activatable node inside body and pressing Enter triggers card.OnKeyDown -> confirm.
	plainInfo, err := dev.Inspect(h, "plain-focus")
	if err != nil {
		t.Fatalf("Inspect(plain-focus): %v", err)
	}
	h.Focus(plainInfo.NodeID)
	h.Frame()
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
		// Narrow viewport clamps card width <= 300px.
		cardInfo, err := dev.Inspect(h, "del-alert")
		if err != nil {
			t.Fatalf("Inspect(del-alert): %v", err)
		}
		if cardInfo.Bounds.Width > 300 {
			t.Fatalf("dialog width %v overflowed 300px viewport", cardInfo.Bounds.Width)
		}

		// Destructive dialog focuses Cancel instead of Confirm.
		canInfo, _ := dev.Inspect(h, "cancel")
		if h.FocusedNode() != canInfo.NodeID {
			t.Fatalf("destructive focus = %d, want cancel %d", h.FocusedNode(), canInfo.NodeID)
		}

		// Enter on Cancel activates Cancel (not destructive Delete).
		h.Press(core.KeyEnter)
		h.Settle()
		if !slices.Equal(events, []string{"keep", "dismiss"}) {
			t.Fatalf("Enter on destructive AlertDialog ran %v, want [keep dismiss]", events)
		}

		// Backdrop click dismisses when DismissOnBackdrop(true).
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

		innerInfo, err := dev.Inspect(h, "inner-btn")
		if err != nil {
			t.Fatalf("Inspect(inner-btn): %v", err)
		}
		if h.FocusedNode() != innerInfo.NodeID {
			t.Fatalf("dialog with Content must focus first focusable child %d, got %d", innerInfo.NodeID, h.FocusedNode())
		}
		// Escape without Cancel button calls OnDismiss directly.
		h.Press(core.KeyEscape)
		h.Settle()
		if open.Peek() || !slices.Equal(events, []string{"dismiss"}) {
			t.Fatalf("Escape without Cancel mismatch: open=%v events=%v", open.Peek(), events)
		}
		// Reopen with close button and no Cancel button -> close button invokes OnDismiss directly.
		showClose.Set(true)
		open.Set(true)
		h.Settle()
		events = nil
		if err := h.Click("close"); err != nil {
			t.Fatalf("Click(close): %v", err)
		}
		h.Settle()
		if open.Peek() || !slices.Equal(events, []string{"dismiss"}) {
			t.Fatalf("close without Cancel mismatch: open=%v events=%v", open.Peek(), events)
		}
		// Disabled confirm blocks Enter confirmation.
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
