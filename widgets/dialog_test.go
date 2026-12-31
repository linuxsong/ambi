package widgets_test

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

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
	secInfo, err := dev.InspectPath(h, "dlg/rename-dlg/secondary")
	if err != nil {
		t.Fatalf("InspectPath(dlg/rename-dlg/secondary): %v", err)
	}
	canInfo, err := dev.InspectPath(h, "dlg/rename-dlg/cancel")
	if err != nil {
		t.Fatalf("InspectPath(dlg/rename-dlg/cancel): %v", err)
	}
	conInfo, err := dev.InspectPath(h, "dlg/rename-dlg/confirm")
	if err != nil {
		t.Fatalf("InspectPath(dlg/rename-dlg/confirm): %v", err)
	}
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
	secInfo, err := dev.InspectPath(h, "enter-dlg/secondary")
	if err != nil {
		t.Fatalf("InspectPath(enter-dlg/secondary): %v", err)
	}
	canInfo, err := dev.InspectPath(h, "enter-dlg/cancel")
	if err != nil {
		t.Fatalf("InspectPath(enter-dlg/cancel): %v", err)
	}
	conInfo, err := dev.InspectPath(h, "enter-dlg/confirm")
	if err != nil {
		t.Fatalf("InspectPath(enter-dlg/confirm): %v", err)
	}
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
					Content(core.Div().ID("inner-focus").Focusable(true).Style(core.NewStyle().Width(80).Height(24).Build())).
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

		innerInfo, err := dev.InspectPath(h, "form-dlg/body/inner-focus")
		if err != nil {
			t.Fatalf("InspectPath(form-dlg/body/inner-focus): %v", err)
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

		// With non-button body focus active, disabled confirm must ignore KeyEnter bubbling to card.OnKeyDown.
		showClose.Set(false)
		open.Set(true)
		h.Settle()
		events = nil
		if h.FocusedNode() != innerInfo.NodeID {
			reopenedInner, err := dev.InspectPath(h, "form-dlg/body/inner-focus")
			if err != nil {
				t.Fatalf("InspectPath(reopened inner-focus): %v", err)
			}
			h.Focus(reopenedInner.NodeID)
			h.Frame()
		}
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
		canInfo, err := dev.InspectPath(hCan, "d2/cancel")
		if err != nil {
			t.Fatalf("InspectPath(d2/cancel): %v", err)
		}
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
		conInfo, err := dev.InspectPath(hCon, "d3/confirm")
		if err != nil {
			t.Fatalf("InspectPath(d3/confirm): %v", err)
		}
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
		secInfo, err := dev.InspectPath(hSecSafe, "d5/secondary")
		if err != nil {
			t.Fatalf("InspectPath(d5/secondary): %v", err)
		}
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
		closeInfo, err := dev.InspectPath(hCloseSafe, "d6/close")
		if err != nil {
			t.Fatalf("InspectPath(d6/close): %v", err)
		}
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

func sendRawClick(h *dev.Headless, pt core.Point) {
	h.SendPointer(core.PointerEvent{
		Phase:     core.PointerDown,
		Type:      core.PointerMouse,
		PointerID: core.MousePointerID,
		Button:    core.PointerButtonPrimary,
		Buttons:   core.PointerButtonsPrimary,
		Position:  pt,
	})
	h.SendPointer(core.PointerEvent{
		Phase:     core.PointerUp,
		Type:      core.PointerMouse,
		PointerID: core.MousePointerID,
		Button:    core.PointerButtonPrimary,
		Position:  pt,
	})
	h.Settle()
}

func TestDialogEmbeddedTooltipBackdropDismiss(t *testing.T) {
	t.Parallel()

	t.Run("dismiss_on_backdrop_true_closes_dialog_without_premove", func(t *testing.T) {
		t.Parallel()
		open := core.NewState(true)
		dismissed := 0
		h := dev.NewHeadless(
			core.Func(func(cx *core.Cx) core.Element {
				return widgets.Dialog().
					Open(open.Get(cx)).
					ID("tip-dlg").
					Title("Tooltip inside dialog").
					DismissOnBackdrop(true).
					Content(
						widgets.Tooltip("Helpful hint", widgets.Button("Hover me").ID("tip-target").Element()).
							ID("inner-tip").
							Delay(0).
							Element(),
					).
					Confirm("OK", func(*core.Cx) {}).
					OnDismiss(func(*core.Cx) {
						dismissed++
						open.Set(false)
					}).
					Element()
			}),
			dev.WithSize(440, 320),
			dev.WithManualClock(),
			dev.WithVerifyIncremental(true),
		)
		defer h.Close()

		tipTargetInfo, err := dev.InspectPath(h, "tip-dlg/body/tip-target")
		if err != nil {
			t.Fatalf("InspectPath(tip-dlg/body/tip-target): %v", err)
		}
		h.SendPointer(core.PointerEvent{
			Phase:     core.PointerMove,
			Type:      core.PointerMouse,
			PointerID: core.MousePointerID,
			Position:  tipTargetInfo.Bounds.Center(),
		})
		h.Frame()
		h.Advance(time.Millisecond)
		h.Settle()
		if _, ok := h.SemanticTree().Find("tip-dlg/body/inner-tip"); !ok {
			t.Fatal("embedded tooltip must still be open immediately before backdrop PointerDown")
		}

		// Send raw PointerDown/Up without PointerMove so Tooltip does not close via PointerLeave first.
		sendRawClick(h, core.Point{X: 4, Y: 4})
		if dismissed != 1 || open.Peek() {
			t.Fatalf("backdrop click with open embedded tooltip failed: dismissed=%d open=%v", dismissed, open.Peek())
		}
		if _, ok := h.SemanticTree().Find("tip-dlg/body/inner-tip"); ok {
			t.Fatal("embedded tooltip must not remain open after dialog dismiss")
		}

		open.Set(true)
		h.Settle()
		if _, ok := h.SemanticTree().Find("tip-dlg/body/inner-tip"); ok {
			t.Fatal("reopened dialog must not show stale embedded tooltip")
		}
		if err := h.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental: %v", err)
		}
		if len(h.Errors()) != 0 {
			t.Fatalf("unexpected errors: %v", h.Errors())
		}
	})

	t.Run("dismiss_on_backdrop_false_closes_only_tooltip", func(t *testing.T) {
		t.Parallel()
		open := core.NewState(true)
		dismissed := 0
		h := dev.NewHeadless(
			core.Func(func(cx *core.Cx) core.Element {
				return widgets.Dialog().
					Open(open.Get(cx)).
					ID("tip-keep-dlg").
					Title("Keep open").
					DismissOnBackdrop(false).
					Content(
						widgets.Tooltip("Hint", widgets.Button("Hover").ID("tip-target").Element()).
							ID("keep-tip").
							Delay(0).
							Element(),
					).
					Confirm("OK", func(*core.Cx) {}).
					OnDismiss(func(*core.Cx) {
						dismissed++
						open.Set(false)
					}).
					Element()
			}),
			dev.WithSize(440, 320),
			dev.WithManualClock(),
			dev.WithVerifyIncremental(true),
		)
		defer h.Close()

		tipTargetInfo, err := dev.InspectPath(h, "tip-keep-dlg/body/tip-target")
		if err != nil {
			t.Fatalf("InspectPath(tip-keep-dlg/body/tip-target): %v", err)
		}
		h.SendPointer(core.PointerEvent{
			Phase:     core.PointerMove,
			Type:      core.PointerMouse,
			PointerID: core.MousePointerID,
			Position:  tipTargetInfo.Bounds.Center(),
		})
		h.Frame()
		h.Advance(time.Millisecond)
		h.Settle()
		if _, ok := h.SemanticTree().Find("tip-keep-dlg/body/keep-tip"); !ok {
			t.Fatal("tooltip must be open immediately before backdrop PointerDown")
		}

		sendRawClick(h, core.Point{X: 4, Y: 4})
		if dismissed != 0 || !open.Peek() {
			t.Fatalf("DismissOnBackdrop(false) dialog must stay open: dismissed=%d open=%v", dismissed, open.Peek())
		}
		if _, ok := h.SemanticTree().Find("tip-keep-dlg/body/keep-tip"); ok {
			t.Fatal("tooltip must dismiss on outside PointerDown even when dialog stays open")
		}
		if err := h.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental: %v", err)
		}
	})

	t.Run("raw_click_on_tooltip_bubble_outside_card_dismisses_dialog", func(t *testing.T) {
		t.Parallel()
		open := core.NewState(true)
		dismissed := 0
		h := dev.NewHeadless(
			core.Func(func(cx *core.Cx) core.Element {
				return widgets.Dialog().
					Open(open.Get(cx)).
					ID("tip-out-dlg").
					Title("Outer bubble").
					DismissOnBackdrop(true).
					Content(
						widgets.Tooltip("A long passive tooltip extending cleanly beyond the modal card right edge",
							widgets.Button("Hover").ID("tip-target").Element()).
							ID("out-tip").
							Placement(core.OverlayAbove).
							Gap(36).
							Delay(0).
							Element(),
					).
					Confirm("OK", func(*core.Cx) {}).
					OnDismiss(func(*core.Cx) {
						dismissed++
						open.Set(false)
					}).
					Element()
			}),
			dev.WithSize(440, 220),
			dev.WithManualClock(),
			dev.WithVerifyIncremental(true),
		)
		defer h.Close()

		tipTargetInfo, err := dev.InspectPath(h, "tip-out-dlg/body/tip-target")
		if err != nil {
			t.Fatalf("InspectPath(tip-out-dlg/body/tip-target): %v", err)
		}
		h.SendPointer(core.PointerEvent{
			Phase:     core.PointerMove,
			Type:      core.PointerMouse,
			PointerID: core.MousePointerID,
			Position:  tipTargetInfo.Bounds.Center(),
		})
		h.Frame()
		h.Advance(time.Millisecond)
		h.Settle()

		cardInfo, err := dev.Inspect(h, "tip-out-dlg")
		if err != nil {
			t.Fatalf("Inspect(tip-out-dlg): %v", err)
		}
		tipInfo, err := dev.InspectPath(h, "tip-out-dlg/body/out-tip")
		if err != nil {
			t.Fatalf("InspectPath(tip-out-dlg/body/out-tip): %v", err)
		}
		// Pick a point inside the tooltip bubble strictly outside the dialog card bounds.
		var hitPt core.Point
		found := false
		if tipInfo.Bounds.Y < cardInfo.Bounds.Y {
			hitPt = core.Point{X: tipInfo.Bounds.X + tipInfo.Bounds.Width/2, Y: tipInfo.Bounds.Y + 4}
			found = !cardInfo.Bounds.Contains(hitPt)
		}
		if !found && tipInfo.Bounds.Y+tipInfo.Bounds.Height > cardInfo.Bounds.Y+cardInfo.Bounds.Height {
			hitPt = core.Point{X: tipInfo.Bounds.X + tipInfo.Bounds.Width/2, Y: tipInfo.Bounds.Y + tipInfo.Bounds.Height - 4}
			found = !cardInfo.Bounds.Contains(hitPt)
		}
		if !found {
			t.Fatalf("expected tooltip bubble %+v to extend outside dialog card %+v", tipInfo.Bounds, cardInfo.Bounds)
		}
		if !tipInfo.Bounds.Contains(hitPt) {
			t.Fatalf("hit point %+v must lie inside tooltip bubble %+v", hitPt, tipInfo.Bounds)
		}

		sendRawClick(h, hitPt)
		if dismissed != 1 || open.Peek() {
			t.Fatalf("click on pass-through tooltip bubble outside dialog card must dismiss dialog: dismissed=%d open=%v",
				dismissed, open.Peek())
		}
		if _, ok := h.SemanticTree().Find("tip-out-dlg/body/out-tip"); ok {
			t.Fatal("tooltip must close with dialog")
		}
		if err := h.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental: %v", err)
		}
	})
}

func TestDialogTallContentViewportInsetScrollAndMaxHeightOverride(t *testing.T) {
	t.Parallel()

	const (
		viewW  float32 = 400
		viewH  float32 = 300
		inset  float32 = 24
		tallH  float32 = 600
		userMH float32 = 160
	)
	overrideMaxH := core.NewState(false)
	h := dev.NewHeadless(
		core.Func(func(cx *core.Cx) core.Element {
			dlg := widgets.Dialog().
				ID("tall-dlg").
				Title("Terms of Service").
				ShowCloseButton(true).
				Content(
					core.Div(
						core.Text("Top marker").ID("top-marker"),
					).ID("tall-block").Style(core.NewStyle().Column().Width(200).Height(tallH).Build()),
				).
				Cancel("Cancel", func(*core.Cx) {}).
				Confirm("Accept", func(*core.Cx) {})
			if overrideMaxH.Get(cx) {
				dlg.Style(core.NewStyle().MaxHeight(userMH).Build())
			}
			return dlg.Element()
		}),
		dev.WithSize(viewW, viewH),
		dev.WithVerifyIncremental(true),
	)
	defer h.Close()

	cardInfo, err := dev.Inspect(h, "tall-dlg")
	if err != nil {
		t.Fatalf("Inspect(tall-dlg): %v", err)
	}
	maxSafeH := viewH - 2*inset
	if cardInfo.Bounds.Height > maxSafeH {
		t.Fatalf("tall dialog height %v exceeded safe viewport height %v", cardInfo.Bounds.Height, maxSafeH)
	}
	if cardInfo.Bounds.Y < inset || cardInfo.Bounds.Y+cardInfo.Bounds.Height > viewH-inset {
		t.Fatalf("tall dialog Y range [%v, %v] violated %vpx viewport inset on %vpx viewport",
			cardInfo.Bounds.Y, cardInfo.Bounds.Y+cardInfo.Bounds.Height, inset, viewH)
	}

	closeInfo, err := dev.InspectPath(h, "tall-dlg/close")
	if err != nil {
		t.Fatalf("InspectPath(tall-dlg/close): %v", err)
	}
	conInfo, err := dev.InspectPath(h, "tall-dlg/confirm")
	if err != nil {
		t.Fatalf("InspectPath(tall-dlg/confirm): %v", err)
	}
	cardBottom := cardInfo.Bounds.Y + cardInfo.Bounds.Height
	if closeInfo.Bounds.Y < cardInfo.Bounds.Y || closeInfo.Bounds.Y+closeInfo.Bounds.Height > cardBottom {
		t.Fatalf("header close button %+v clipped outside card %+v", closeInfo.Bounds, cardInfo.Bounds)
	}
	if conInfo.Bounds.Y < cardInfo.Bounds.Y || conInfo.Bounds.Y+conInfo.Bounds.Height > cardBottom {
		t.Fatalf("footer confirm button %+v clipped outside card %+v", conInfo.Bounds, cardInfo.Bounds)
	}

	bodyInfo, err := dev.InspectPath(h, "tall-dlg/body")
	if err != nil {
		t.Fatalf("InspectPath(tall-dlg/body): %v", err)
	}
	if bodyInfo.Scroll == nil {
		t.Fatal("dialog body must expose Scroll state")
	}
	if bodyInfo.Style.OverflowY != dev.OverflowScroll {
		t.Fatalf("dialog body OverflowY = %v, want OverflowScroll", bodyInfo.Style.OverflowY)
	}
	if bodyInfo.Scroll.ContentSize.Height <= bodyInfo.Scroll.Viewport.Height || bodyInfo.Scroll.Max.Y <= 0 {
		t.Fatalf("dialog body must vertically overflow: scroll=%+v", *bodyInfo.Scroll)
	}
	if bodyInfo.Bounds.Height >= tallH {
		t.Fatalf("body height %v did not constrain %vpx tall content for scrolling", bodyInfo.Bounds.Height, tallH)
	}
	center := bodyInfo.Bounds.Center()
	h.Scroll(center.X, center.Y, 0, 120)
	h.Settle()

	bodyAfter, err := dev.InspectPath(h, "tall-dlg/body")
	if err != nil {
		t.Fatalf("InspectPath(tall-dlg/body after scroll): %v", err)
	}
	if bodyAfter.Scroll == nil || bodyAfter.Scroll.Offset.Y <= bodyInfo.Scroll.Offset.Y {
		t.Fatalf("wheel scroll inside dialog body did not advance Offset.Y: before=%+v after=%+v",
			bodyInfo.Scroll, bodyAfter.Scroll)
	}

	// User .Style(MaxHeight(160)) must override the default MaxHeightPercent(100).
	overrideMaxH.Set(true)
	h.Settle()
	ovCardInfo, err := dev.Inspect(h, "tall-dlg")
	if err != nil {
		t.Fatalf("Inspect(tall-dlg overridden): %v", err)
	}
	if ovCardInfo.Bounds.Height > userMH {
		t.Fatalf("user MaxHeight(%v) override failed: card height=%v", userMH, ovCardInfo.Bounds.Height)
	}
	if err := h.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental: %v", err)
	}
	if len(h.Errors()) != 0 {
		t.Fatalf("unexpected errors: %v", h.Errors())
	}
}

func TestDialogBodyConditionalKeyboardFocusAndLayoutBoundaries(t *testing.T) {
	t.Parallel()

	t.Run("overflow_keyboard_scroll_shrink_and_clear_reset", func(t *testing.T) {
		t.Parallel()
		mode := core.NewState(0) // 0=tall, 1=short, 2=empty body, 3=short again
		h := dev.NewHeadless(
			core.Func(func(cx *core.Cx) core.Element {
				dlg := widgets.Dialog().
					ID("kb-dlg").
					Title("Scrollable").
					Confirm("OK", func(*core.Cx) {})
				switch mode.Get(cx) {
				case 0:
					dlg.Content(core.Div(core.Text("Long body")).Style(core.NewStyle().Height(600).Build()))
				case 1, 3:
					dlg.Content(core.Text("Short body"))
				case 2:
				}
				return dlg.Element()
			}),
			dev.WithSize(400, 300),
			dev.WithVerifyIncremental(true),
		)
		defer h.Close()

		// 1. Overflow dialog: after settle, initial focus stays on Confirm (not body), Tab reaches body, Down/PageDown scrolls.
		h.Settle()
		conInfo, err := dev.InspectPath(h, "kb-dlg/confirm")
		if err != nil {
			t.Fatalf("InspectPath(kb-dlg/confirm): %v", err)
		}
		if h.FocusedNode() != conInfo.NodeID {
			t.Fatalf("initial focus = %d, want confirm %d", h.FocusedNode(), conInfo.NodeID)
		}
		bodyInfo, err := dev.InspectPath(h, "kb-dlg/body")
		if err != nil {
			t.Fatalf("InspectPath(kb-dlg/body): %v", err)
		}
		if !bodyInfo.Focusable {
			t.Fatal("overflowing dialog body ScrollView must become focusable after layout")
		}
		h.Press(core.KeyTab)
		h.Settle()
		if h.FocusedNode() != bodyInfo.NodeID {
			t.Fatalf("Tab from confirm focused %d, want body %d", h.FocusedNode(), bodyInfo.NodeID)
		}
		h.Press(core.KeyDown)
		h.Settle()
		afterDown, err := dev.InspectPath(h, "kb-dlg/body")
		if err != nil {
			t.Fatalf("InspectPath(body after KeyDown): %v", err)
		}
		if afterDown.Scroll == nil || afterDown.Scroll.Offset.Y <= 0 {
			t.Fatalf("KeyDown on focused dialog body did not scroll: %+v", afterDown.Scroll)
		}
		h.Press(core.KeyPageDown)
		h.Settle()
		afterPage, err := dev.InspectPath(h, "kb-dlg/body")
		if err != nil {
			t.Fatalf("InspectPath(body after KeyPageDown): %v", err)
		}
		if afterPage.Scroll == nil || afterPage.Scroll.Offset.Y <= afterDown.Scroll.Offset.Y {
			t.Fatalf("KeyPageDown did not advance Offset.Y: down=%+v page=%+v", afterDown.Scroll, afterPage.Scroll)
		}

		// 2. Dynamic shrink to short content makes body non-focusable again.
		mode.Set(1)
		h.Settle()
		shortBody, err := dev.InspectPath(h, "kb-dlg/body")
		if err != nil {
			t.Fatalf("InspectPath(short body): %v", err)
		}
		if shortBody.Focusable {
			t.Fatal("shrunk non-overflowing dialog body must stop being focusable")
		}
		if sem, ok := h.SemanticTree().Find("kb-dlg/body"); ok && sem.HasAction("focus") {
			t.Fatal("shrunk dialog body must not expose semantic focus action")
		}

		// 3. Re-overflow -> remove body completely -> re-add short body must reset bodyScrollable via Effect.
		mode.Set(0)
		h.Settle()
		reTall, err := dev.InspectPath(h, "kb-dlg/body")
		if err != nil || !reTall.Focusable {
			t.Fatalf("re-overflow body must be focusable: err=%v focusable=%v", err, reTall.Focusable)
		}
		mode.Set(2)
		h.Settle()
		mode.Set(3)
		h.Settle()
		afterClear, err := dev.InspectPath(h, "kb-dlg/body")
		if err != nil {
			t.Fatalf("InspectPath(body after clear): %v", err)
		}
		if afterClear.Focusable {
			t.Fatal("dialog body after empty-body reset and short content must not remain focusable")
		}
		if err := h.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental: %v", err)
		}
	})

	t.Run("short_dialog_not_stretched_long_message_scrolls_and_tiny_viewport_safe", func(t *testing.T) {
		t.Parallel()
		// 1. Short message dialog is not stretched to full viewport height.
		hShort := dev.NewHeadless(
			widgets.Dialog().ID("short-dlg").Title("Done").Message("Saved.").
				Cancel("Cancel", func(*core.Cx) {}).Confirm("OK", func(*core.Cx) {}).Element(),
			dev.WithSize(400, 480),
			dev.WithVerifyIncremental(true),
		)
		defer hShort.Close()
		shortCard, err := dev.Inspect(hShort, "short-dlg")
		if err != nil {
			t.Fatalf("Inspect(short-dlg): %v", err)
		}
		if shortCard.Bounds.Height >= 300 {
			t.Fatalf("short dialog unexpectedly stretched to height %v on 480px viewport", shortCard.Bounds.Height)
		}
		shortBody, err := dev.InspectPath(hShort, "short-dlg/body")
		if err != nil {
			t.Fatalf("InspectPath(short-dlg/body): %v", err)
		}
		if shortBody.Focusable {
			t.Fatal("short dialog body must not be focusable")
		}
		if sem, ok := hShort.SemanticTree().Find("short-dlg/body"); ok && sem.HasAction("focus") {
			t.Fatal("short dialog body must not expose semantic focus action")
		}
		hShort.Settle()
		// Tab cycles strictly between Cancel and Confirm.
		conInfo, err := dev.InspectPath(hShort, "short-dlg/confirm")
		if err != nil {
			t.Fatalf("InspectPath(short-dlg/confirm): %v", err)
		}
		canInfo, err := dev.InspectPath(hShort, "short-dlg/cancel")
		if err != nil {
			t.Fatalf("InspectPath(short-dlg/cancel): %v", err)
		}
		if len(hShort.FocusOrder()) != 2 || hShort.FocusOrder()[0] != canInfo.NodeID || hShort.FocusOrder()[1] != conInfo.NodeID {
			t.Fatalf("short dialog FocusOrder = %v, want [%d %d]", hShort.FocusOrder(), canInfo.NodeID, conInfo.NodeID)
		}
		if err := hShort.VerifyIncremental(); err != nil {
			t.Fatalf("hShort VerifyIncremental: %v", err)
		}

		// 2. Long wrapped Message without custom Content overflows and becomes scrollable.
		longMsg := ""
		for range 40 {
			longMsg += "This is a long wrapped confirmation message requiring vertical scrolling inside the modal dialog body. "
		}
		hMsg := dev.NewHeadless(
			widgets.Dialog().ID("msg-dlg").Title("Notice").Message(longMsg).Confirm("OK", func(*core.Cx) {}).Element(),
			dev.WithSize(400, 260),
			dev.WithVerifyIncremental(true),
		)
		defer hMsg.Close()
		hMsg.Settle()
		msgBody, err := dev.InspectPath(hMsg, "msg-dlg/body")
		if err != nil {
			t.Fatalf("InspectPath(msg-dlg/body): %v", err)
		}
		if msgBody.Scroll == nil || msgBody.Scroll.Max.Y <= 0 || !msgBody.Focusable {
			t.Fatalf("long wrapped Message dialog body must overflow and be focusable: focusable=%v scroll=%+v",
				msgBody.Focusable, msgBody.Scroll)
		}
		if err := hMsg.VerifyIncremental(); err != nil {
			t.Fatalf("hMsg VerifyIncremental: %v", err)
		}

		// 3. Tiny viewport (< 2*24px inset) remains stable without panics and passes VerifyIncremental.
		hTiny := dev.NewHeadless(
			widgets.Dialog().ID("tiny-dlg").Title("Tiny").Message("Hello").Confirm("OK", func(*core.Cx) {}).Element(),
			dev.WithSize(400, 40),
			dev.WithVerifyIncremental(true),
		)
		defer hTiny.Close()
		hTiny.Settle()
		if _, err := dev.Inspect(hTiny, "tiny-dlg"); err != nil {
			t.Fatalf("Inspect(tiny-dlg): %v", err)
		}
		if err := hTiny.VerifyIncremental(); err != nil {
			t.Fatalf("hTiny VerifyIncremental: %v", err)
		}
		if len(hTiny.Errors()) != 0 {
			t.Fatalf("tiny viewport errors: %v", hTiny.Errors())
		}
	})
}

func TestDialogFocusRingUserOverride(t *testing.T) {
	t.Parallel()

	render := func(withAutoRing bool) (*dev.Headless, core.Rect) {
		userRef := core.NewRef()
		open := core.NewState(false)
		h := dev.NewHeadless(
			core.Func(func(cx *core.Cx) core.Element {
				dlg := widgets.Dialog().
					Open(open.Get(cx)).
					ID("ring-dlg").
					Ref(userRef).
					Destructive().
					Confirm("Delete", func(*core.Cx) {})
				if withAutoRing {
					dlg.Style(core.NewStyle().FocusRing(core.FocusRingAuto).Build())
				}
				return dlg.Element()
			}),
			dev.WithSize(460, 260),
			dev.WithVerifyIncremental(true),
		)
		open.Set(true)
		h.Settle()
		if !userRef.NodeID().Valid() || h.FocusedNode() != userRef.NodeID() {
			h.Close()
			t.Fatalf("withAutoRing=%v: expected card focus %d, got %d", withAutoRing, userRef.NodeID(), h.FocusedNode())
		}
		// Trigger keyboard focus-visible state on the card via Tab cycling within the dialog.
		h.Press(core.KeyTab)
		h.Settle()
		for i := 0; i < 4 && h.FocusedNode() != userRef.NodeID(); i++ {
			h.Press(core.KeyTab)
			h.Settle()
		}
		if h.FocusedNode() != userRef.NodeID() || !h.FocusVisible() {
			h.Close()
			t.Fatalf("withAutoRing=%v: failed to restore keyboard FocusVisible on card (focused=%d card=%d visible=%v)",
				withAutoRing, h.FocusedNode(), userRef.NodeID(), h.FocusVisible())
		}
		info, err := dev.Inspect(h, "ring-dlg")
		if err != nil {
			h.Close()
			t.Fatalf("withAutoRing=%v Inspect(ring-dlg): %v", withAutoRing, err)
		}
		return h, info.Bounds
	}

	hDef, defBounds := render(false)
	defer hDef.Close()
	imgDef, err := hDef.Screenshot()
	if err != nil {
		t.Fatalf("default Screenshot: %v", err)
	}

	hAuto, autoBounds := render(true)
	defer hAuto.Close()
	imgAuto, err := hAuto.Screenshot()
	if err != nil {
		t.Fatalf("FocusRingAuto Screenshot: %v", err)
	}

	// Sample the 2px exterior band immediately above the card top edge where FocusRing draws.
	if defBounds != autoBounds {
		t.Fatalf("card bounds differed between default and FocusRingAuto: %+v vs %+v", defBounds, autoBounds)
	}
	y := int(defBounds.Y) - 1
	xStart := int(defBounds.X) + 16
	xEnd := int(defBounds.X+defBounds.Width) - 16
	diffPixels := 0
	for x := xStart; x < xEnd; x++ {
		if imgDef.RGBAAt(x, y) != imgAuto.RGBAAt(x, y) {
			diffPixels++
		}
	}
	if diffPixels == 0 {
		t.Fatalf("FocusRing(FocusRingAuto) user .Style override produced 0 differing pixels along exterior top band y=%d x=[%d,%d)",
			y, xStart, xEnd)
	}
	if err := hDef.VerifyIncremental(); err != nil {
		t.Fatalf("hDef VerifyIncremental: %v", err)
	}
	if err := hAuto.VerifyIncremental(); err != nil {
		t.Fatalf("hAuto VerifyIncremental: %v", err)
	}
}

func TestDialogButtonActionDeclarationsLifecycleAndConflict(t *testing.T) {
	t.Parallel()

	hasAction := func(actions []dev.ActionInfo, name string) bool {
		for _, a := range actions {
			if a.Name == name {
				return true
			}
		}
		return false
	}

	// 1. Actions attached via ConfirmAction/SecondaryAction/CancelAction are declared
	// while open (even when Confirm is disabled or uses ActionOf[T].With) and unregistered
	// when closed; empty-text SecondaryAction is never declared.
	actConfirm := core.NewActionOf[int]("dlg.decl.confirm", core.Mutate)
	actSecondary := core.NewAction("dlg.decl.secondary", core.Mutate)
	actCancel := core.NewAction("dlg.decl.cancel", core.Mutate)
	actEmptySec := core.NewAction("dlg.decl.empty_secondary", core.Mutate)
	open := core.NewState(true)
	showEmptySec := core.NewState(false)

	h := dev.NewHeadless(
		core.Func(func(cx *core.Cx) core.Element {
			dlg := widgets.Dialog().
				Open(open.Get(cx)).
				ID("decl-dlg").
				ConfirmAction("Save", actConfirm.With(42)).
				ConfirmDisabled(true).
				CancelAction("Cancel", actCancel)
			if showEmptySec.Get(cx) {
				dlg.SecondaryAction("", actEmptySec)
			} else {
				dlg.SecondaryAction("Alt", actSecondary)
			}
			return dlg.Element()
		}),
		dev.WithSize(400, 240),
		dev.WithVerifyIncremental(true),
	)
	defer h.Close()
	h.Settle()

	actions := h.Actions()
	for _, want := range []string{"dlg.decl.confirm", "dlg.decl.secondary", "dlg.decl.cancel"} {
		if !hasAction(actions, want) {
			t.Fatalf("h.Actions() missing %q: %+v", want, actions)
		}
	}
	if err := h.VerifyIncremental(); err != nil {
		t.Fatalf("open VerifyIncremental: %v", err)
	}

	showEmptySec.Set(true)
	h.Settle()
	actions = h.Actions()
	if hasAction(actions, "dlg.decl.empty_secondary") {
		t.Fatalf(`empty-text SecondaryAction("", act) must not declare action: %+v`, actions)
	}
	if hasAction(actions, "dlg.decl.secondary") {
		t.Fatalf("removed SecondaryAction must unregister: %+v", actions)
	}

	open.Set(false)
	h.Settle()
	actions = h.Actions()
	for _, gone := range []string{"dlg.decl.confirm", "dlg.decl.secondary", "dlg.decl.cancel", "dlg.decl.empty_secondary"} {
		if hasAction(actions, gone) {
			t.Fatalf("closed dialog must unregister %q: %+v", gone, actions)
		}
	}
	if err := h.VerifyIncremental(); err != nil {
		t.Fatalf("closed VerifyIncremental: %v", err)
	}
	if len(h.Errors()) != 0 {
		t.Fatalf("unexpected non-conflict errors: %v", h.Errors())
	}

	// 2. Mounting a distinct *core.Action with the same name as an app-registered action
	// reports a conflicting action definition error immediately.
	actA := core.NewAction("dlg.conflict.save", core.Mutate)
	actB := core.NewAction("dlg.conflict.save", core.Mutate)
	app := core.NewApp()
	app.On(actA.Handle(func(*core.Cx) error { return nil }))
	hConflict := dev.NewHeadlessApp(
		app,
		dev.WithSize(400, 240),
		dev.WithRoot(widgets.Dialog().ID("conflict-dlg").ConfirmAction("Save", actB).Element()),
	)
	defer hConflict.Close()
	hConflict.Settle()

	foundConflict := false
	for _, err := range hConflict.Errors() {
		if strings.Contains(err.Error(), "conflicting definitions for action") {
			foundConflict = true
			break
		}
	}
	if !foundConflict {
		t.Fatalf("expected conflicting definitions for action error, got %v", hConflict.Errors())
	}
}
