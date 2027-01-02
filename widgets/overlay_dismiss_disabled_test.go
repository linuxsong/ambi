package widgets_test

import (
	"testing"

	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/dev"
	"github.com/linuxsong/ambi/widgets"
)

func TestPopoverDismissOnDisabled(t *testing.T) {
	t.Parallel()

	t.Run("opt_in_enabled_dismisses_on_ancestor_disabled_and_default_stays_open", func(t *testing.T) {
		t.Parallel()
		ancDisabled := core.NewState(false)
		optInOpen := core.NewState(true)
		defaultOpen := core.NewState(true)
		explicitFalseOpen := core.NewState(true)
		optInDismissed := 0
		defaultDismissed := 0
		explicitFalseDismissed := 0

		h := dev.NewHeadless(
			core.Func(func(cx *core.Cx) core.Element {
				return widgets.Field("Section", core.Column(
					widgets.Popover().
						Open(optInOpen.Get(cx)).
						ID("pop-optin").
						Position(core.Point{X: 20, Y: 40}).
						DismissOnDisabled(true).
						OnDismiss(func(*core.Cx) {
							optInDismissed++
							optInOpen.Set(false)
						}).
						Content(core.Text("Opt-in")).
						Element(),
					// Omit DismissOnDisabled to lock the default constructor value (false).
					widgets.Popover().
						Open(defaultOpen.Get(cx)).
						ID("pop-default").
						Position(core.Point{X: 160, Y: 40}).
						OnDismiss(func(*core.Cx) {
							defaultDismissed++
							defaultOpen.Set(false)
						}).
						Content(core.Text("Default")).
						Element(),
					widgets.Popover().
						Open(explicitFalseOpen.Get(cx)).
						ID("pop-explicit-false").
						Position(core.Point{X: 160, Y: 120}).
						DismissOnDisabled(true).
						DismissOnDisabled(false).
						OnDismiss(func(*core.Cx) {
							explicitFalseDismissed++
							explicitFalseOpen.Set(false)
						}).
						Content(core.Text("ExplicitFalse")).
						Element(),
					widgets.Popover().
						ID("pop-clamped").
						Position(core.Point{X: 20, Y: 120}).
						OnDismiss(nil).
						DismissOnDisabled(true).
						Content(core.Text("Clamped")).
						Element(),
				)).Disabled(ancDisabled.Get(cx)).Element()
			}),
			dev.WithSize(360, 240),
			dev.WithVerifyIncremental(true),
		)
		defer h.Close()

		for _, id := range []string{"pop-optin", "pop-default", "pop-explicit-false", "pop-clamped"} {
			if _, ok := h.SemanticTree().Find(id); !ok {
				t.Fatalf("expected %s mounted initially", id)
			}
		}

		ancDisabled.Set(true)
		h.Settle()

		if _, ok := h.SemanticTree().Find("pop-optin"); ok {
			t.Fatal("Popover with DismissOnDisabled(true) must close when ancestor Field is disabled")
		}
		if optInDismissed != 1 {
			t.Fatalf("optInDismissed = %d, want 1", optInDismissed)
		}
		if _, ok := h.SemanticTree().Find("pop-default"); !ok {
			t.Fatal("Popover with default DismissOnDisabled must stay mounted")
		}
		if defaultDismissed != 0 {
			t.Fatalf("defaultDismissed = %d, want 0", defaultDismissed)
		}
		if _, ok := h.SemanticTree().Find("pop-explicit-false"); !ok {
			t.Fatal("Popover with explicit DismissOnDisabled(false) must stay mounted")
		}
		if explicitFalseDismissed != 0 {
			t.Fatalf("explicitFalseDismissed = %d, want 0", explicitFalseDismissed)
		}
		if _, ok := h.SemanticTree().Find("pop-clamped"); !ok {
			t.Fatal("Popover with OnDismiss(nil) must clamp DismissOnDisabled and stay mounted")
		}
		if len(h.Errors()) != 0 {
			t.Fatalf("unexpected errors: %v", h.Errors())
		}
		if err := h.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental: %v", err)
		}
	})
}

func TestMenuButtonAndContextMenuAncestorDisabledDismiss(t *testing.T) {
	t.Parallel()

	t.Run("menu_button_and_submenu_close_under_disabled_field", func(t *testing.T) {
		t.Parallel()
		ancDisabled := core.NewState(false)
		h := dev.NewHeadless(
			core.Func(func(cx *core.Cx) core.Element {
				return widgets.Field("Actions",
					widgets.MenuButton("More",
						widgets.MenuItem{
							ID:    "export",
							Title: "Export",
							Items: []widgets.MenuItem{
								{ID: "pdf", Title: "PDF"},
							},
						},
					).ID("mb").Element(),
				).Disabled(ancDisabled.Get(cx)).Element()
			}),
			dev.WithSize(420, 300),
			dev.WithManualClock(),
			dev.WithVerifyIncremental(true),
		)
		defer h.Close()

		if err := h.Click("mb"); err != nil {
			t.Fatalf("Click(mb): %v", err)
		}
		h.Settle()
		if _, ok := h.SemanticTree().Find("mb/menu"); !ok {
			t.Fatal("root menu must open")
		}
		// Open nested submenu as well.
		if err := h.ClickPath("mb/menu/export"); err != nil {
			t.Fatalf("ClickPath(export): %v", err)
		}
		h.Settle()
		if _, ok := h.SemanticTree().Find("mb/menu/export/menu/pdf"); !ok {
			t.Fatal("submenu must open")
		}

		// Disabling ancestor Field must immediately close both root menu and submenu.
		ancDisabled.Set(true)
		h.Settle()
		if _, ok := h.SemanticTree().Find("mb/menu"); ok {
			t.Fatal("MenuButton root menu must close when ancestor Field is disabled")
		}
		if _, ok := h.SemanticTree().Find("mb/menu/export/menu"); ok {
			t.Fatal("MenuButton submenu must close when ancestor Field is disabled")
		}
		mbSem, ok := h.SemanticTree().Find("mb")
		if !ok {
			t.Fatal("MenuButton trigger must remain in semantic tree")
		}
		if exp, hasExp := mbSem.Expanded(); hasExp && exp {
			t.Fatal("MenuButton Expanded must reset to false after ancestor disable dismiss")
		}
		if len(h.Errors()) != 0 {
			t.Fatalf("unexpected errors: %v", h.Errors())
		}
		if err := h.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental: %v", err)
		}
	})

	t.Run("context_menu_closes_under_disabled_div", func(t *testing.T) {
		t.Parallel()
		ancDisabled := core.NewState(false)
		h := dev.NewHeadless(
			core.Func(func(cx *core.Cx) core.Element {
				return core.Div(
					widgets.ContextMenu(
						[]widgets.MenuItem{
							{ID: "open", Title: "Open"},
							{ID: "copy", Title: "Copy"},
						},
						core.Div(core.Text("Target")).ID("ctx-target").
							Style(core.NewStyle().Width(160).Height(60).Build()),
					).ID("ctx").Element(),
				).Disabled(ancDisabled.Get(cx)).Style(core.NewStyle().Width(240).Height(120).Build())
			}),
			dev.WithSize(360, 240),
			dev.WithVerifyIncremental(true),
		)
		defer h.Close()

		if err := h.RightClick("ctx-target"); err != nil {
			t.Fatalf("RightClick(ctx-target): %v", err)
		}
		h.Settle()
		if _, ok := h.SemanticTree().Find("ctx/menu"); !ok {
			t.Fatal("context menu must open")
		}

		ancDisabled.Set(true)
		h.Settle()
		if _, ok := h.SemanticTree().Find("ctx/menu"); ok {
			t.Fatal("ContextMenu must close when ancestor Div is disabled")
		}
		if len(h.Errors()) != 0 {
			t.Fatalf("unexpected errors: %v", h.Errors())
		}
		if err := h.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental: %v", err)
		}
	})
}

func TestToolbarOverflowMenuAncestorDisabledDismiss(t *testing.T) {
	t.Parallel()

	ancDisabled := core.NewState(false)
	h := dev.NewHeadless(
		core.Func(func(cx *core.Cx) core.Element {
			btn := func(id, text string) core.Element {
				return widgets.Button(text).ID(id).Style(core.NewStyle().Width(90).Build()).Element()
			}
			return core.Div(
				widgets.Toolbar().
					ID("tb").
					Style(core.NewStyle().Width(180).Build()).
					Item(widgets.ToolbarItem(btn("cut", "Cut")).Priority(widgets.ToolbarPriorityHigh).
						Overflow(widgets.MenuItem{ID: "cut", Title: "Cut"})).
					Item(widgets.ToolbarItem(btn("copy", "Copy")).Priority(widgets.ToolbarPriorityDefault).
						Overflow(widgets.MenuItem{ID: "copy", Title: "Copy"})).
					Item(widgets.ToolbarItem(btn("paste", "Paste")).Priority(widgets.ToolbarPriorityLow).
						Overflow(widgets.MenuItem{ID: "paste", Title: "Paste"})).
					Element(),
			).Disabled(ancDisabled.Get(cx)).Style(core.NewStyle().Width(240).Height(120).Build())
		}),
		dev.WithSize(360, 240),
		dev.WithVerifyIncremental(true),
	)
	defer h.Close()

	if err := h.ClickPath("tb/overflow"); err != nil {
		t.Fatalf("ClickPath(tb/overflow): %v", err)
	}
	h.Settle()
	if _, ok := h.SemanticTree().Find("tb/overflow/menu"); !ok {
		t.Fatal("toolbar overflow menu must open")
	}

	ancDisabled.Set(true)
	h.Settle()
	if _, ok := h.SemanticTree().Find("tb/overflow/menu"); ok {
		t.Fatal("toolbar overflow menu must close when ancestor Div is disabled")
	}
	if len(h.Errors()) != 0 {
		t.Fatalf("unexpected errors: %v", h.Errors())
	}
	if err := h.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental: %v", err)
	}
}

func TestTabsOverflowMenuAncestorDisabledDismiss(t *testing.T) {
	t.Parallel()

	modes := []struct {
		name      string
		mode      widgets.TabOverflowMode
		btnLabel  string
		itemRole  core.SemanticRole
		itemLabel string
	}{
		{
			name:      "overflow_menu",
			mode:      widgets.TabOverflowMenu,
			btnLabel:  "Extra tabs",
			itemRole:  core.RoleMenuItem,
			itemLabel: "TabLong-t4",
		},
		{
			name:      "overflow_scroll_menu",
			mode:      widgets.TabOverflowScrollMenu,
			btnLabel:  "Every tab",
			itemRole:  core.RoleMenuItemCheckbox,
			itemLabel: "TabLong-t4",
		},
	}

	for _, tc := range modes {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ancDisabled := core.NewState(false)
			selected := core.NewState("t1")
			strs := widgets.NewStrings(widgets.Strings{
				MoreTabs: "Extra tabs",
				AllTabs:  "Every tab",
			})
			h := dev.NewHeadless(
				widgets.WithStrings(strs, core.Func(func(cx *core.Cx) core.Element {
					tb := widgets.Tabs(selected.Get(cx)).
						ID("tabs").
						Overflow(tc.mode).
						OnSelect(func(_ *core.Cx, k string) { selected.Set(k) }).
						Style(core.NewStyle().Width(180).Build())
					for _, k := range []string{"t1", "t2", "t3", "t4", "t5"} {
						tb.Tab(k, "TabLong-"+k)
					}
					return core.Div(tb.Element()).Disabled(ancDisabled.Get(cx)).
						Style(core.NewStyle().Width(200).Height(120).Build())
				})),
				dev.WithSize(260, 220),
				dev.WithVerifyIncremental(true),
			)
			defer h.Close()
			h.Settle()

			var findByRoleLabel func(n core.SemNode, role core.SemanticRole, label string) core.SemNode
			findByRoleLabel = func(n core.SemNode, role core.SemanticRole, label string) core.SemNode {
				if n.Role() == role && n.Label() == label {
					return n
				}
				for i := range n.ChildCount() {
					if found := findByRoleLabel(n.Child(i), role, label); found.Valid() {
						return found
					}
				}
				return core.SemNode{}
			}

			trig := findByRoleLabel(h.SemanticTree().Root(), core.RoleButton, tc.btnLabel)
			if !trig.Valid() {
				t.Fatalf("expected overflow trigger button %q", tc.btnLabel)
			}
			h.ClickAt(trig.Bounds().Center())
			h.Settle()
			if item := findByRoleLabel(h.SemanticTree().Root(), tc.itemRole, tc.itemLabel); !item.Valid() {
				t.Fatalf("expected overflow menu item %q after opening", tc.itemLabel)
			}

			ancDisabled.Set(true)
			h.Settle()
			if item := findByRoleLabel(h.SemanticTree().Root(), tc.itemRole, tc.itemLabel); item.Valid() {
				t.Fatalf("Tabs overflow menu must close when ancestor Div is disabled")
			}
			if len(h.Errors()) != 0 {
				t.Fatalf("unexpected errors: %v", h.Errors())
			}
			if err := h.VerifyIncremental(); err != nil {
				t.Fatalf("VerifyIncremental: %v", err)
			}
		})
	}
}

func TestTooltipAncestorDisabledHiddenAndInnerDisabledChild(t *testing.T) {
	t.Parallel()

	t.Run("ancestor_disabled_and_hidden_close_immediately", func(t *testing.T) {
		t.Parallel()
		ancDisabled := core.NewState(false)
		ancHidden := core.NewState(false)
		h := dev.NewHeadless(
			core.Func(func(cx *core.Cx) core.Element {
				return core.Div(
					widgets.Tooltip("Save file",
						widgets.Button("Save").ID("tip-btn").Element(),
					).Delay(0).ID("tip-bubble").Element(),
				).Disabled(ancDisabled.Get(cx)).
					Style(core.NewStyle().Width(240).Height(160).Padding(20).Hidden(ancHidden.Get(cx)).Build())
			}),
			dev.WithSize(280, 200),
			dev.WithManualClock(),
			dev.WithVerifyIncremental(true),
		)
		defer h.Close()

		hoverNode(t, h, "tip-btn")
		if _, ok := h.SemanticTree().Find("tip-bubble"); !ok {
			t.Fatal("tooltip must open on hover")
		}

		// Ancestor Disabled closes tooltip immediately without pointer movement.
		ancDisabled.Set(true)
		h.Settle()
		if _, ok := h.SemanticTree().Find("tip-bubble"); ok {
			t.Fatal("tooltip must close immediately when ancestor is disabled")
		}

		// Re-enable, move out and hover again, then test ancestor Hidden closes immediately.
		ancDisabled.Set(false)
		h.Settle()
		moveAway(h, core.Point{X: 250, Y: 180})
		hoverNode(t, h, "tip-btn")
		if _, ok := h.SemanticTree().Find("tip-bubble"); !ok {
			t.Fatal("tooltip must reopen after ancestor re-enables")
		}
		ancHidden.Set(true)
		h.Settle()
		if _, ok := h.SemanticTree().Find("tip-bubble"); ok {
			t.Fatal("tooltip must close immediately when ancestor is hidden")
		}
		if len(h.Errors()) != 0 {
			t.Fatalf("unexpected errors: %v", h.Errors())
		}
		if err := h.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental: %v", err)
		}
	})

	t.Run("inner_disabled_button_does_not_mis_dismiss_enabled_tooltip_host", func(t *testing.T) {
		t.Parallel()
		btnDisabled := core.NewState(true)
		h := dev.NewHeadless(
			core.Func(func(cx *core.Cx) core.Element {
				inner := core.Div(
					widgets.Button("Submit").ID("inner-disabled-btn").Disabled(btnDisabled.Get(cx)).Element(),
				).ID("inner-hover-wrap").Style(core.NewStyle().Padding(10).Build())
				return core.Div(
					widgets.Tooltip("Why disabled", inner).Delay(0).ID("inner-tip").Element(),
				).Style(core.NewStyle().Width(280).Height(180).Padding(24).Build())
			}),
			dev.WithSize(280, 180),
			dev.WithManualClock(),
			dev.WithVerifyIncremental(true),
		)
		defer h.Close()

		// Hover the non-disabled padding area of inner-hover-wrap while its child button is disabled.
		wrapInfo, err := dev.Inspect(h, "inner-hover-wrap")
		if err != nil {
			t.Fatalf("Inspect(inner-hover-wrap): %v", err)
		}
		hoverPt := core.Point{X: wrapInfo.Bounds.X + 3, Y: wrapInfo.Bounds.Y + 3}
		h.SendPointer(core.PointerEvent{
			Phase:     core.PointerMove,
			Type:      core.PointerMouse,
			PointerID: core.MousePointerID,
			Position:  hoverPt,
		})
		h.Settle()

		if sem, ok := h.SemanticTree().Find("inner-tip"); !ok || sem.Label() != "Why disabled" {
			t.Fatalf("tooltip over wrapper with disabled inner Button must stay open: ok=%v label=%q", ok, sem.Label())
		}
		if len(h.Errors()) != 0 {
			t.Fatalf("unexpected errors: %v", h.Errors())
		}
		if err := h.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental: %v", err)
		}
	})
}

func TestDialogRemainsIndependentUnderDisabledField(t *testing.T) {
	t.Parallel()

	ancDisabled := core.NewState(false)
	open := core.NewState(true)
	confirmClicks := 0
	actConfirm := core.NewAction("dialog.disabled.field.confirm", core.Mutate)
	app := core.NewApp()
	app.On(actConfirm.Handle(func(*core.Cx) error {
		confirmClicks++
		open.Set(false)
		return nil
	}))

	h := dev.NewHeadlessApp(
		app,
		dev.WithSize(420, 300),
		dev.WithVerifyIncremental(true),
		dev.WithRoot(core.Func(func(cx *core.Cx) core.Element {
			return widgets.Field("Outer Form",
				core.Div(
					widgets.Button("Background").ID("bg-btn").Element(),
					widgets.Dialog().
						Open(open.Get(cx)).
						ID("indep-dlg").
						Title("Confirm").
						Message("Proceed anyway?").
						ConfirmAction("Yes", actConfirm).
						OnDismiss(func(*core.Cx) { open.Set(false) }).
						Element(),
				),
			).Disabled(ancDisabled.Get(cx)).Element()
		})),
	)
	defer h.Close()

	if _, ok := h.SemanticTree().Find("indep-dlg"); !ok {
		t.Fatal("Dialog must mount initially")
	}

	// Disabling ancestor Field must NOT dismiss or disable the modal Dialog.
	ancDisabled.Set(true)
	h.Settle()
	if _, ok := h.SemanticTree().Find("indep-dlg"); !ok {
		t.Fatal("modal Dialog must remain open when ancestor Field is disabled")
	}
	if err := h.ClickPath("indep-dlg/confirm"); err != nil {
		t.Fatalf("ClickPath(indep-dlg/confirm) under disabled Field: %v", err)
	}
	h.Settle()
	if confirmClicks != 1 {
		t.Fatalf("modal Dialog confirm clicks = %d, want 1", confirmClicks)
	}
	if len(h.Errors()) != 0 {
		t.Fatalf("unexpected errors: %v", h.Errors())
	}
	if err := h.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental: %v", err)
	}
}
