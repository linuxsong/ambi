package widgets_test

import (
	"slices"
	"testing"
	"time"

	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/dev"
	"github.com/linuxsong/ambi/widgets"
)

func testIconDot(col core.Color) core.Element {
	return core.Div().Style(core.NewStyle().Width(10).Height(10).Radius(5).Background(col).Shrink(0).Build())
}

func TestMenuButtonOpenCloseVariantsAndFocusRestore(t *testing.T) {
	t.Parallel()

	t.Run("variants_icon_content_label_and_click_toggle", func(t *testing.T) {
		t.Parallel()
		var order []string
		ref := core.NewRef()
		gk := core.NewGlobalKey()
		actRename := core.NewAction("menu.rename", core.Mutate)
		app := core.NewApp()
		app.On(actRename.Handle(func(*core.Cx) error {
			order = append(order, "action:rename")
			return nil
		}))

		disabled := core.NewState(false)
		h := dev.NewHeadlessApp(
			app,
			dev.WithSize(480, 360),
			dev.WithVerifyIncremental(true),
			dev.WithRoot(core.Func(func(cx *core.Cx) core.Element {
				return core.Column(
					widgets.MenuButton("Primary",
						widgets.MenuItem{ID: "p1", Title: "One"},
					).ID("mb-pri").Subtle().Primary().Element(),
					widgets.MenuButton("Subtle",
						widgets.MenuItem{ID: "s1", Title: "Two"},
					).ID("mb-sub").Primary().Subtle().Element(),
					widgets.MenuButton("",
						widgets.MenuItem{ID: "i1", Title: "Icon Action"},
					).ID("mb-icon").Icon(testIconDot(core.ColorAccent)).Label("Actions").Element(),
					widgets.MenuButton("Ignored",
						widgets.MenuItem{ID: "c1", Title: "Custom Action"},
					).ID("mb-content").Content(core.Text("Custom Body")).Element(),
					widgets.MenuButton("More",
						widgets.MenuItem{
							ID:       "rename",
							Title:    "Rename",
							Subtitle: "Change item name",
							Icon:     testIconDot(core.ColorAccent),
							Keys:     "ctrl-shift-r",
							OnSelect: func(*core.Cx) { order = append(order, "select:rename") },
							Action:   actRename,
						},
						widgets.MenuSeparator,
						widgets.MenuItem{
							ID:       "disabled",
							Title:    "Unavailable",
							Disabled: true,
							OnSelect: func(*core.Cx) { order = append(order, "disabled") },
						},
						widgets.MenuItem{
							ID:          "delete",
							Title:       "Delete",
							Keys:        "alt-backspace",
							Destructive: true,
							OnSelect:    func(*core.Cx) { order = append(order, "delete") },
						},
					).ID("mb-main").
						ScopeID("ms").Key("mk").GlobalKey(gk).Ref(ref).Private().
						Disabled(disabled.Get(cx)).
						Paint(core.PaintBindings{}).Style(core.NewStyle().Margin(1).Build()).Element(),
					core.Div().ID("outside").Style(core.NewStyle().Width(100).Height(30).Build()).Focusable(true),
				)
			})),
		)
		defer h.Close()

		priInfo, err := dev.Inspect(h, "mb-pri")
		if err != nil {
			t.Fatalf("Inspect(mb-pri): %v", err)
		}
		subInfo, err := dev.Inspect(h, "mb-sub")
		if err != nil {
			t.Fatalf("Inspect(mb-sub): %v", err)
		}
		if priInfo.Style.BorderWidths[0] != 1 || subInfo.Style.BorderWidths[0] != 0 {
			t.Fatalf("variant border mismatch: pri=%v sub=%v", priInfo.Style.BorderWidths, subInfo.Style.BorderWidths)
		}
		iconSem, ok := h.Find("mb-icon")
		if !ok || iconSem.Role() != core.RoleButton || iconSem.Label() != "Actions" || iconSem.HasPopup() != core.PopupMenu {
			t.Fatalf("icon menu button sem mismatch: ok=%v role=%q label=%q popup=%v", ok, iconSem.Role(), iconSem.Label(), iconSem.HasPopup())
		}
		mainSem, ok := h.SemanticTree().Find("ms/mb-main")
		mainExp, mainHasExp := mainSem.Expanded()
		if !ok || !mainHasExp || mainExp || !mainSem.Private() {
			t.Fatalf("main menu button sem mismatch: ok=%v hasExp=%v expanded=%v private=%v", ok, mainHasExp, mainExp, mainSem.Private())
		}
		if !ref.NodeID().Valid() {
			t.Fatal("ref must bind to MenuButton trigger")
		}

		// Click opens menu.
		if err := h.ClickPath("ms/mb-main"); err != nil {
			t.Fatalf("ClickPath open: %v", err)
		}
		h.Settle()
		menuSem, ok := h.SemanticTree().Find("ms/mb-main/menu")
		if !ok || menuSem.Role() != core.RoleMenu || !menuSem.Private() {
			t.Fatalf("root menu sem mismatch: ok=%v role=%q private=%v", ok, menuSem.Role(), menuSem.Private())
		}
		mainSem, _ = h.SemanticTree().Find("ms/mb-main")
		if mainExp, mainHasExp := mainSem.Expanded(); !mainHasExp || !mainExp {
			t.Fatalf("MenuButton must report Expanded=true while open, got hasExp=%v exp=%v", mainHasExp, mainExp)
		}
		renameSem, ok := h.SemanticTree().Find("ms/mb-main/menu/rename")
		if !ok || renameSem.Role() != core.RoleMenuItem || renameSem.Description() != "Change item name" {
			t.Fatalf("rename item sem mismatch: ok=%v role=%q desc=%q", ok, renameSem.Role(), renameSem.Description())
		}

		// Clicking the trigger while open closes without immediately reopening.
		if err := h.ClickPath("ms/mb-main"); err != nil {
			t.Fatalf("ClickPath close: %v", err)
		}
		h.Settle()
		if _, ok := h.SemanticTree().Find("ms/mb-main/menu"); ok {
			t.Fatal("clicking open MenuButton trigger must close its menu without reopening")
		}

		// Re-open, click padding does nothing, then click leaf item -> closes & invokes OnSelect then Action.
		if err := h.ClickPath("ms/mb-main"); err != nil {
			t.Fatalf("ClickPath reopen: %v", err)
		}
		h.Settle()
		menuInfo, err := dev.InspectPath(h, "ms/mb-main/menu")
		if err != nil {
			t.Fatalf("InspectPath(menu): %v", err)
		}
		h.ClickAt(core.Point{X: menuInfo.Bounds.X + menuInfo.Bounds.Width/2, Y: menuInfo.Bounds.Y + 2})
		h.Settle()
		if _, ok := h.SemanticTree().Find("ms/mb-main/menu"); !ok {
			t.Fatal("clicking menu padding must keep menu open")
		}
		if err := h.ClickPath("ms/mb-main/menu/rename"); err != nil {
			t.Fatalf("ClickPath(rename): %v", err)
		}
		h.Settle()
		if _, ok := h.SemanticTree().Find("ms/mb-main/menu"); ok {
			t.Fatal("choosing a leaf item must close the menu")
		}
		want := []string{"select:rename", "action:rename"}
		if !slices.Equal(order, want) {
			t.Fatalf("order = %v, want %v", order, want)
		}

		// Disabling while open closes menu and prevents zombie reopen on re-enable.
		if err := h.ClickPath("ms/mb-main"); err != nil {
			t.Fatalf("ClickPath reopen before disable: %v", err)
		}
		h.Settle()
		disabled.Set(true)
		h.Settle()
		if _, ok := h.SemanticTree().Find("ms/mb-main/menu"); ok {
			t.Fatal("disabling MenuButton must close open menu")
		}
		disabled.Set(false)
		h.Settle()
		if _, ok := h.SemanticTree().Find("ms/mb-main/menu"); ok {
			t.Fatal("re-enabling MenuButton must not resurrect closed menu")
		}
		if err := h.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental: %v", err)
		}
	})

	t.Run("keyboard_open_escape_outside_click_and_focus_restore", func(t *testing.T) {
		t.Parallel()
		var picked string
		h := dev.NewHeadless(
			core.Column(
				widgets.MenuButton("Open",
					widgets.MenuItem{ID: "first", Title: "Alpha", OnSelect: func(*core.Cx) { picked = "first" }},
					widgets.MenuItem{ID: "second", Title: "Beta", OnSelect: func(*core.Cx) { picked = "second" }},
					widgets.MenuItem{ID: "third", Title: "Gamma", OnSelect: func(*core.Cx) { picked = "third" }},
				).ID("mb").Element(),
				core.Div().ID("after").Style(core.NewStyle().Width(100).Height(30).Build()).Focusable(true),
			),
			dev.WithSize(400, 300),
		)
		defer h.Close()

		btnInfo, err := dev.Inspect(h, "mb")
		if err != nil {
			t.Fatalf("Inspect(mb): %v", err)
		}
		h.Focus(btnInfo.NodeID)
		h.Settle()

		// ArrowUp opens highlighting last item, Home jumps to first, End jumps to last.
		h.Press(core.KeyUp)
		thirdSem, ok := h.SemanticTree().Find("mb/menu/third")
		if !ok || !thirdSem.Selected() {
			t.Fatalf("ArrowUp must open menu with last item selected, got ok=%v sel=%v", ok, thirdSem.Selected())
		}
		h.Press(core.KeyHome)
		if firstSem, _ := h.SemanticTree().Find("mb/menu/first"); !firstSem.Selected() {
			t.Fatal("Home must select first item")
		}
		h.Press(core.KeyEnd)
		if lastSem, _ := h.SemanticTree().Find("mb/menu/third"); !lastSem.Selected() {
			t.Fatal("End must select last item")
		}

		// Escape closes and restores focus to trigger.
		h.Press(core.KeyEscape)
		if _, ok := h.SemanticTree().Find("mb/menu"); ok {
			t.Fatal("Escape must close menu")
		}
		if got := h.FocusedNode(); got != btnInfo.NodeID {
			t.Fatalf("focus after Escape = %d, want trigger %d", got, btnInfo.NodeID)
		}

		// ArrowDown opens highlighting first item, Enter activates it.
		h.Press(core.KeyDown)
		firstSem, ok := h.SemanticTree().Find("mb/menu/first")
		if !ok || !firstSem.Selected() {
			t.Fatalf("ArrowDown must open menu with first item selected, got ok=%v sel=%v", ok, firstSem.Selected())
		}
		h.Press(core.KeyEnter)
		if picked != "first" {
			t.Fatalf("Enter picked = %q, want first", picked)
		}

		// Open with Space, close with outside click.
		h.Focus(btnInfo.NodeID)
		h.Settle()
		h.Press(core.KeySpace)
		if _, ok := h.SemanticTree().Find("mb/menu"); !ok {
			t.Fatal("Space must open menu")
		}
		h.ClickAt(core.Point{X: 350, Y: 250})
		h.Settle()
		if _, ok := h.SemanticTree().Find("mb/menu"); ok {
			t.Fatal("outside click must close menu")
		}
	})
}

func TestMenuRichKindsTypeaheadAndNormalization(t *testing.T) {
	t.Parallel()

	t.Run("checkbox_radiogroup_section_typeahead_and_dedup", func(t *testing.T) {
		t.Parallel()
		pinned := core.NewState(false)
		sortMode := core.NewState("name")
		sortAct := core.NewActionOf[string]("menu.sort", core.Mutate)
		var lastSort string
		app := core.NewApp()
		app.On(sortAct.Handle(func(_ *core.Cx, v string) error {
			lastSort = v
			sortMode.Set(v)
			return nil
		}))

		var onSelectSort string
		h := dev.NewHeadlessApp(
			app,
			dev.WithSize(460, 400),
			dev.WithManualClock(),
			dev.WithVerifyIncremental(true),
			dev.WithRoot(core.Func(func(cx *core.Cx) core.Element {
				p := pinned.Get(cx)
				s := sortMode.Get(cx)
				return widgets.MenuButton("View",
					widgets.MenuSection("Display"),
					widgets.MenuCheckboxItem(p, widgets.MenuItem{
						ID:       "pin",
						Title:    "Pin Panel",
						Keys:     "mod-p",
						OnSelect: func(*core.Cx) { pinned.Set(!p) },
					}),
					widgets.MenuSeparator,
					widgets.MenuRadioGroup(s).ID("sort").
						Item("name", widgets.MenuItem{ID: "name", Title: "Name"}).
						Item("date", widgets.MenuItem{ID: "date", Title: "Date Modified"}).
						Item("size", widgets.MenuItem{ID: "size", Title: "Size"}).
						Action(sortAct),
					widgets.MenuRadioGroup("left").ID("align").
						Item("left", widgets.MenuItem{Title: "Left"}).
						Item("right", widgets.MenuItem{Title: "Right"}).
						OnSelect(func(_ *core.Cx, v string) { onSelectSort = v }),
					// Duplicate explicit IDs, colliding radio group IDs, and duplicate option IDs deduplicate cleanly.
					widgets.MenuItem{ID: "dup", Title: "Delta One"},
					widgets.MenuItem{ID: "dup", Title: "Delta Two"},
					widgets.MenuItem{ID: "dup", Title: "Bad Key", Keys: "not-a-valid-keystroke"},
					widgets.MenuRadioGroup("x").ID("dup").
						Item("x", widgets.MenuItem{ID: "opt", Title: "DupGrp X"}).
						Item("y", widgets.MenuItem{ID: "opt", Title: "DupGrp Y"}).
						OnSelect(nil),
					widgets.MenuRadioGroup("x").ID("dup").
						Item("x", widgets.MenuItem{ID: "opt", Title: "DupGrp2 X"}).
						OnSelect(nil),
					// Invalid combinations normalize gracefully without panicking.
					widgets.MenuCheckboxItem(true, widgets.MenuSeparator),
					widgets.MenuCheckboxItem(true, widgets.MenuSection("Ignored Check")),
					widgets.MenuCheckboxItem(true, widgets.MenuSubmenu("SubWrap", widgets.MenuItem{Title: "Child"})),
					widgets.MenuCheckboxItem(true, widgets.MenuRadioGroup(1).ID("gwrap").Item(1, widgets.MenuItem{Title: "One"}).OnSelect(nil)),
					widgets.MenuCheckboxItem(true, widgets.MenuCheckboxItem(false, widgets.MenuItem{ID: "doublechk", Title: "Double Check"})),
					// RadioGroup sanitization: nested group/checkbox/radio/action/onselect/submenu/sep/section/dup/uncomparable.
					widgets.MenuRadioGroup[any]([]int{1}).ID("mixed").
						Item(1, widgets.MenuItem{Title: "Valid Any"}).
						Item([]int{2}, widgets.MenuItem{Title: "Uncomparable"}).
						OnSelect(nil),
					widgets.MenuRadioGroup("a").ID("badgrp").
						Item("a", widgets.MenuCheckboxItem(true, widgets.MenuItem{Title: "Opt A"})).
						Item("a", widgets.MenuItem{Title: "Dup A"}).
						Item("b", widgets.MenuItem{
							Title:     "Opt B",
							Separator: true,
							Items:     []widgets.MenuItem{{Title: "X"}},
							Action:    sortAct.With("b"),
							OnSelect:  func(*core.Cx) {},
						}).
						Disabled(false).
						OnSelect(nil),
				).ID("view").Element()
			})),
		)
		defer h.Close()

		btnInfo, err := dev.Inspect(h, "view")
		if err != nil {
			t.Fatalf("Inspect(view): %v", err)
		}
		h.Focus(btnInfo.NodeID)
		h.Settle()
		h.Press(core.KeyDown)

		secSem, ok := h.SemanticTree().Find("view/menu/item0")
		if !ok || secSem.Role() != core.RoleHeading || secSem.Label() != "Display" {
			t.Fatalf("section sem mismatch: ok=%v role=%q label=%q", ok, secSem.Role(), secSem.Label())
		}
		pinSem, ok := h.SemanticTree().Find("view/menu/pin")
		if !ok || pinSem.Role() != core.RoleMenuItemCheckbox || pinSem.Checked() != core.TriStateFalse {
			t.Fatalf("checkbox item sem mismatch: ok=%v role=%q checked=%v", ok, pinSem.Role(), pinSem.Checked())
		}
		grpSem, ok := h.SemanticTree().Find("view/menu/sort")
		grpCount, grpHasCount := grpSem.Count()
		if !ok || grpSem.Role() != core.RoleGroup || !grpHasCount || grpCount != 3 {
			t.Fatalf("radio group sem mismatch: ok=%v role=%q hasCount=%v count=%d", ok, grpSem.Role(), grpHasCount, grpCount)
		}
		nameSem, ok := h.SemanticTree().Find("view/menu/sort/name")
		if !ok || nameSem.Role() != core.RoleMenuItemRadio || nameSem.Checked() != core.TriStateTrue {
			t.Fatalf("radio option sem mismatch: ok=%v role=%q checked=%v", ok, nameSem.Role(), nameSem.Checked())
		}

		// Single-letter typeahead cycles across items starting with 'd' (Date Modified -> Delta One -> Delta Two).
		h.Press(core.KeyName("d"))
		dateSem, _ := h.SemanticTree().Find("view/menu/sort/date")
		if !dateSem.Selected() {
			t.Fatal("first 'd' must select Date Modified")
		}
		h.Press(core.KeyName("d"))
		dup1Sem, _ := h.SemanticTree().Find("view/menu/dup")
		if !dup1Sem.Selected() {
			t.Fatal("second 'd' must cycle to Delta One")
		}

		// Advance past 500ms typeahead timeout, then type multi-char "si" to hit Size.
		h.Advance(600 * time.Millisecond)
		h.Settle()
		h.Press(core.KeyName("s"))
		h.Press(core.KeyName("i"))
		sizeSem, _ := h.SemanticTree().Find("view/menu/sort/size")
		if !sizeSem.Selected() {
			t.Fatal("typeahead 'si' must select Size")
		}
		h.Press(core.KeyEnter)
		if lastSort != "size" {
			t.Fatalf("radio action sort = %q, want size", lastSort)
		}

		// Re-open and toggle checkbox item and OnSelect radio option.
		h.Focus(btnInfo.NodeID)
		h.Settle()
		h.Press(core.KeyDown)
		h.Press(core.KeyEnter)
		if !pinned.Peek() {
			t.Fatal("activating checkbox item must toggle pinned=true")
		}
		if err := h.ClickPath("view"); err != nil {
			t.Fatalf("ClickPath(view): %v", err)
		}
		h.Settle()
		if err := h.ClickPath("view/menu/align/item1"); err != nil {
			t.Fatalf("ClickPath(align/item1): %v", err)
		}
		h.Settle()
		if onSelectSort != "right" {
			t.Fatalf("radio OnSelect = %q, want right", onSelectSort)
		}

		// Tab closes menu.
		h.Focus(btnInfo.NodeID)
		h.Settle()
		h.Press(core.KeyDown)
		h.Press(core.KeyTab)
		if _, ok := h.SemanticTree().Find("view/menu"); ok {
			t.Fatal("Tab must close open menu")
		}
		if err := h.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental: %v", err)
		}
	})

	t.Run("nil_builders_and_empty_items_are_safe", func(t *testing.T) {
		t.Parallel()
		var nilMB *widgets.MenuButtonElement
		if nilMB.Primary().Subtle().Icon(nil).Content(nil).Label("x").Disabled(true).
			Style().Paint(core.PaintBindings{}).Ref(nil).Private().ID("x").ScopeID("s").Key("k").
			GlobalKey(core.GlobalKey{}).Element() != nil {
			t.Fatal("nil MenuButtonElement chain must return nil")
		}
		var nilCM *widgets.ContextMenuElement
		if nilCM.Disabled(true).Style().Paint(core.PaintBindings{}).Ref(nil).Private().ID("x").
			ScopeID("s").Key("k").GlobalKey(core.GlobalKey{}).Element() != nil {
			t.Fatal("nil ContextMenuElement chain must return nil")
		}
		var nilRG *widgets.MenuRadioGroupBuilder[int]
		if nilRG.ID("g").Item(1, widgets.MenuItem{}).Disabled(true) != nil {
			t.Fatal("nil MenuRadioGroupBuilder chain must return nil")
		}
		if (nilRG.Action(nil)).Title != "" || (nilRG.OnSelect(nil)).Title != "" {
			t.Fatal("nil MenuRadioGroupBuilder finishers must return zero MenuItem")
		}
	})
}

func TestContextMenuPointerKeyboardDismissAndDisabled(t *testing.T) {
	t.Parallel()
	var picked string
	disabled := core.NewState(false)
	ref := core.NewRef()
	gk := core.NewGlobalKey()
	h := dev.NewHeadless(
		core.Func(func(cx *core.Cx) core.Element {
			return core.Column(
				widgets.ContextMenu(
					[]widgets.MenuItem{
						{ID: "open", Title: "Open", Keys: "enter", OnSelect: func(*core.Cx) { picked = "open" }},
						{ID: "copy", Title: "Copy", Keys: "mod-c", OnSelect: func(*core.Cx) { picked = "copy" }},
					},
					core.Div(core.Text("Target Area")).
						ID("target").
						Focusable(true).
						Style(core.NewStyle().Width(180).Height(80).Build()),
				).ID("ctx").ScopeID("cs").Key("ck").GlobalKey(gk).Ref(ref).Private().
					Disabled(disabled.Get(cx)).
					Paint(core.PaintBindings{}).Style(core.NewStyle().Margin(1).Build()).Element(),
				widgets.ContextMenu(
					nil,
					core.Div(core.Text("Empty Menu")).ID("empty").Style(core.NewStyle().Width(100).Height(40).Build()),
				).ID("ctx-empty").Element(),
			)
		}),
		dev.WithSize(420, 320),
		dev.WithVerifyIncremental(true),
	)
	defer h.Close()

	if !ref.NodeID().Valid() {
		t.Fatal("ContextMenu Ref must bind to host container")
	}

	// Right-click opens menu anchored at pointer position.
	if err := h.RightClickPath("cs/target"); err != nil {
		t.Fatalf("RightClickPath(cs/target): %v", err)
	}
	h.Settle()
	menuSem, ok := h.SemanticTree().Find("cs/ctx/menu")
	if !ok || menuSem.Role() != core.RoleMenu || !menuSem.Private() {
		t.Fatalf("context menu sem mismatch: ok=%v role=%q private=%v", ok, menuSem.Role(), menuSem.Private())
	}
	if err := h.ClickPath("cs/ctx/menu/open"); err != nil {
		t.Fatalf("ClickPath(open): %v", err)
	}
	h.Settle()
	if picked != "open" {
		t.Fatalf("context menu picked = %q, want open", picked)
	}

	// Shift+F10 opens context menu via keyboard, ArrowDown moves selection, Enter activates Copy.
	targetInfo, err := dev.InspectPath(h, "cs/target")
	if err != nil {
		t.Fatalf("InspectPath(cs/target): %v", err)
	}
	h.Focus(targetInfo.NodeID)
	h.Settle()
	h.Press(core.KeyF10, core.ModifierShift)
	openSem, ok := h.SemanticTree().Find("cs/ctx/menu/open")
	if !ok || !openSem.Selected() {
		t.Fatalf("Shift+F10 must open context menu with first item selected, got ok=%v sel=%v", ok, openSem.Selected())
	}
	h.Press(core.KeyDown)
	h.Press(core.KeyEnter)
	if picked != "copy" {
		t.Fatalf("keyboard context menu picked = %q, want copy", picked)
	}

	// Menu key opens context menu, Escape closes and restores focus to target.
	h.Focus(targetInfo.NodeID)
	h.Settle()
	h.Press(core.KeyMenu)
	if _, ok := h.SemanticTree().Find("cs/ctx/menu"); !ok {
		t.Fatal("Menu key must open context menu")
	}
	h.Press(core.KeyEscape)
	if _, ok := h.SemanticTree().Find("cs/ctx/menu"); ok {
		t.Fatal("Escape must close context menu")
	}
	if got := h.FocusedNode(); got != targetInfo.NodeID {
		t.Fatalf("focus after Escape = %d, want target %d", got, targetInfo.NodeID)
	}

	// Empty items do not open a popup.
	if err := h.RightClick("empty"); err != nil {
		t.Fatalf("RightClick(empty): %v", err)
	}
	h.Settle()
	if _, ok := h.SemanticTree().Find("ctx-empty/menu"); ok {
		t.Fatal("empty ContextMenu must not open popup")
	}

	// Disabled suppresses opening and closes an already open menu.
	if err := h.RightClickPath("cs/target"); err != nil {
		t.Fatalf("RightClickPath before disable: %v", err)
	}
	h.Settle()
	disabled.Set(true)
	h.Settle()
	if _, ok := h.SemanticTree().Find("cs/ctx/menu"); ok {
		t.Fatal("disabling ContextMenu must close open menu")
	}
	if err := h.RightClickPath("cs/target"); err != nil {
		t.Fatalf("RightClickPath while disabled: %v", err)
	}
	h.Settle()
	if _, ok := h.SemanticTree().Find("cs/ctx/menu"); ok {
		t.Fatal("disabled ContextMenu must not reopen")
	}
	if err := h.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental: %v", err)
	}
}

func TestMenuR1ActionErrorsAnonymousSiblingsEmptyContextBlockAndGroupDedup(t *testing.T) {
	t.Parallel()

	t.Run("action_error_reported_and_cataloged_for_click_and_keyboard", func(t *testing.T) {
		t.Parallel()
		unhandled := core.NewAction("menu.unhandled", core.Mutate)
		failing := core.NewAction("menu.failing", core.Mutate)
		app := core.NewApp()
		app.On(failing.Handle(func(*core.Cx) error {
			return core.ErrInvalidInput
		}))
		h := dev.NewHeadlessApp(
			app,
			dev.WithSize(400, 300),
			dev.WithRoot(widgets.MenuButton("Acts",
				widgets.MenuItem{ID: "u", Title: "Unhandled", Action: unhandled},
				widgets.MenuItem{ID: "f", Title: "Failing", Action: failing},
			).ID("acts").Element()),
		)
		defer h.Close()

		if err := h.Click("acts"); err != nil {
			t.Fatalf("Click(acts): %v", err)
		}
		h.Settle()
		found := false
		for _, a := range h.Actions() {
			if a.Name == "menu.unhandled" {
				found = true
				break
			}
		}
		if !found {
			t.Fatal("Window.Actions() must register open menu item Action")
		}
		if err := h.ClickPath("acts/menu/u"); err != nil {
			t.Fatalf("ClickPath(u): %v", err)
		}
		h.Settle()
		if len(h.Errors()) != 1 {
			t.Fatalf("expected 1 error for unhandled click action, got %v", h.Errors())
		}

		btnInfo, _ := dev.Inspect(h, "acts")
		h.Focus(btnInfo.NodeID)
		h.Settle()
		h.Press(core.KeyDown)
		h.Press(core.KeyDown)
		h.Press(core.KeyEnter)
		if len(h.Errors()) != 2 {
			t.Fatalf("expected 2 errors after keyboard failing action, got %v", h.Errors())
		}
	})

	t.Run("anonymous_siblings_empty_context_blocks_outer_and_label_empty", func(t *testing.T) {
		t.Parallel()
		h := dev.NewHeadless(
			core.Column(
				widgets.MenuButton("M1", widgets.MenuItem{Title: "A"}).Element(),
				widgets.MenuButton("M2", widgets.MenuItem{Title: "B"}).Element(),
				widgets.MenuButton("FallbackText", widgets.MenuItem{Title: "C"}).ID("empty-lbl").Label("").Element(),
				widgets.ContextMenu(
					[]widgets.MenuItem{{ID: "outer", Title: "Outer"}},
					widgets.ContextMenu(
						nil,
						core.Div(core.Text("Inner")).ID("inner").Style(core.NewStyle().Width(120).Height(50).Build()),
					).Element(),
				).ID("outer-ctx").Element(),
				widgets.ContextMenu(
					[]widgets.MenuItem{{Title: "Sibling"}},
					core.Div(core.Text("Other")).Style(core.NewStyle().Width(120).Height(50).Build()),
				).Element(),
			),
			dev.WithSize(400, 320),
		)
		defer h.Close()

		if errs := h.Errors(); len(errs) > 0 {
			t.Fatalf("anonymous sibling menus must produce 0 errors, got %v", errs)
		}
		// Label("") must suppress visible text fallback on MenuButton.
		if sem, ok := h.SemanticTree().Find("empty-lbl"); !ok || sem.Label() != "" {
			t.Fatalf("MenuButton.Label(\"\") must suppress text fallback, got ok=%v label=%q", ok, sem.Label())
		}
		if err := h.RightClick("inner"); err != nil {
			t.Fatalf("RightClick(inner): %v", err)
		}
		h.Settle()
		if _, ok := h.SemanticTree().Find("outer-ctx/menu"); ok {
			t.Fatal("empty inner ContextMenu must consume event and block outer ContextMenu")
		}
	})
}

func TestMenuR2IdentityTokensViewEpochAndEmptyNormalization(t *testing.T) {
	t.Parallel()

	t.Run("single_escape_slash_id_and_group_collision_isolation", func(t *testing.T) {
		t.Parallel()
		var picked string
		h := dev.NewHeadless(
			widgets.MenuButton("Esc",
				widgets.MenuItem{ID: "a/b", Title: "Slash Item", OnSelect: func(*core.Cx) { picked = "slash" }},
				widgets.MenuRadioGroup("b").ID("a").
					Item("b", widgets.MenuItem{ID: "b", Title: "Group Option", OnSelect: nil}).
					OnSelect(func(_ *core.Cx, v string) { picked = "radio:" + v }),
			).ID("esc").Element(),
			dev.WithSize(400, 300),
			dev.WithVerifyIncremental(true),
		)
		defer h.Close()

		if err := h.Click("esc"); err != nil {
			t.Fatalf("Click(esc): %v", err)
		}
		h.Settle()
		slashPath := "esc/menu/" + core.EscapePathSegment("a/b")
		if _, ok := h.SemanticTree().Find(slashPath); !ok {
			t.Fatalf("expected single-escaped slash ID path %q, tree=%s", slashPath, h.SemanticTree().String())
		}
		if _, ok := h.SemanticTree().Find("esc/menu/a/b"); !ok {
			t.Fatalf("expected distinct radio option path esc/menu/a/b, tree=%s", h.SemanticTree().String())
		}
		if err := h.ClickPath(slashPath); err != nil {
			t.Fatalf("ClickPath(%s): %v", slashPath, err)
		}
		h.Settle()
		if picked != "slash" {
			t.Fatalf("picked = %q, want slash", picked)
		}
		if err := h.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental: %v", err)
		}
	})

	t.Run("two_pass_stability_same_frame_reorder_and_duplicate_invalidation", func(t *testing.T) {
		t.Parallel()
		mode := core.NewState(0)
		var picked string
		h := dev.NewHeadless(
			core.Func(func(cx *core.Cx) core.Element {
				var items []widgets.MenuItem
				switch mode.Get(cx) {
				case 0:
					// Anonymous [A, B], unique explicit radio group, explicit item1 competing with synthetic item1.
					items = []widgets.MenuItem{
						{Title: "Anon A", OnSelect: func(*core.Cx) { picked = "A" }},
						{Title: "Anon B", OnSelect: func(*core.Cx) { picked = "B" }},
						{ID: "item1", Title: "Explicit Item1", OnSelect: func(*core.Cx) { picked = "exp1" }},
						widgets.MenuRadioGroup("r2").ID("grp").
							Item("r1", widgets.MenuItem{ID: "r1", Title: "Radio 1"}).
							Item("r2", widgets.MenuItem{ID: "r2", Title: "Radio 2"}).
							OnSelect(func(_ *core.Cx, v string) { picked = "radio:" + v }),
						{ID: "a", Title: "Stable A", OnSelect: func(*core.Cx) { picked = "stableA" }},
					}
				case 1:
					// Reorder anonymous [B, A] and prepend another item: anonymous active must clear immediately;
					// explicit radio group option remains stable across E -> E+1.
					items = []widgets.MenuItem{
						{Title: "Anon B", OnSelect: func(*core.Cx) { picked = "B" }},
						{Title: "Anon A", OnSelect: func(*core.Cx) { picked = "A" }},
						{ID: "item1", Title: "Explicit Item1", OnSelect: func(*core.Cx) { picked = "exp1" }},
						widgets.MenuRadioGroup("r2").ID("grp").
							Item("r1", widgets.MenuItem{ID: "r1", Title: "Radio 1"}).
							Item("r2", widgets.MenuItem{ID: "r2", Title: "Radio 2"}).
							OnSelect(func(_ *core.Cx, v string) { picked = "radio:" + v }),
						{ID: "a", Title: "Stable A", OnSelect: func(*core.Cx) { picked = "stableA" }},
					}
				case 2:
					// Prepend a duplicate "a" so previously stable "a" loses stability immediately.
					items = []widgets.MenuItem{
						{ID: "a", Title: "Dup A", OnSelect: func(*core.Cx) { picked = "dupA" }},
						{ID: "a", Title: "Stable A", OnSelect: func(*core.Cx) { picked = "stableA" }},
					}
				}
				return widgets.MenuButton("Stable", items...).ID("stb").Element()
			}),
			dev.WithSize(460, 360),
			dev.WithVerifyIncremental(true),
		)
		defer h.Close()

		btnInfo, err := dev.Inspect(h, "stb")
		if err != nil {
			t.Fatalf("Inspect(stb): %v", err)
		}
		// Open highlighting Anon A (index 0, anonymous). Reordering [A,B] -> [B,A] must invalidate highlight.
		h.Focus(btnInfo.NodeID)
		h.Settle()
		h.Press(core.KeyDown)
		mode.Set(1)
		h.Settle()
		if sem, _ := h.SemanticTree().Find("stb/menu/item0"); sem.Selected() {
			t.Fatal("anonymous highlight must clear after same-frame reorder [A,B] -> [B,A]")
		}
		if err := h.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental after reorder: %v", err)
		}

		// Move to stable radio option r2, toggle unrelated reorder back to mode 0 -> r2 stays selected.
		h.Press(core.KeyName("r"))
		h.Press(core.KeyDown)
		if sem, _ := h.SemanticTree().Find("stb/menu/grp/r2"); !sem.Selected() {
			t.Fatal("expected stable radio option grp/r2 selected before reorder")
		}
		mode.Set(0)
		h.Settle()
		if sem, _ := h.SemanticTree().Find("stb/menu/grp/r2"); !sem.Selected() {
			t.Fatal("stable explicit radio option grp/r2 must survive structEpoch E -> E+1")
		}

		// Select stable "a", then introduce a duplicate "a" -> old stable token must invalidate immediately.
		h.Press(core.KeyEnd)
		if sem, _ := h.SemanticTree().Find("stb/menu/a"); !sem.Selected() {
			t.Fatal("expected stable item 'a' selected")
		}
		mode.Set(2)
		h.Settle()
		if sem, _ := h.SemanticTree().Find("stb/menu/a"); sem.Selected() {
			t.Fatal("previously stable 'a' must lose highlight when duplicate 'a' appears")
		}
		h.Press(core.KeyEnter)
		if picked != "" {
			t.Fatalf("Enter with invalidated duplicate token must not invoke stale item, got %q", picked)
		}
	})

	t.Run("separator_only_button_context_and_repeat_enter_guard", func(t *testing.T) {
		t.Parallel()
		clicks := 0
		h := dev.NewHeadless(
			core.Column(
				widgets.MenuButton("EmptySep", widgets.MenuSeparator, widgets.MenuSeparator).ID("sep-btn").Element(),
				widgets.ContextMenu(
					[]widgets.MenuItem{{ID: "outer", Title: "Outer"}},
					widgets.ContextMenu(
						[]widgets.MenuItem{widgets.MenuSeparator, widgets.MenuSeparator},
						core.Div(core.Text("SepCtx")).ID("sep-ctx-inner").Style(core.NewStyle().Width(120).Height(40).Build()),
					).Element(),
				).ID("sep-outer").Element(),
				widgets.MenuButton("Act",
					widgets.MenuItem{ID: "go", Title: "Go", OnSelect: func(*core.Cx) { clicks++ }},
				).ID("rep-btn").Element(),
			),
			dev.WithSize(400, 320),
		)
		defer h.Close()

		sepSem, ok := h.SemanticTree().Find("sep-btn")
		if !ok || !sepSem.Disabled() || sepSem.HasPopup() != core.PopupNone {
			t.Fatalf("separator-only MenuButton must be disabled without HasPopup, got ok=%v dis=%v popup=%v", ok, sepSem.Disabled(), sepSem.HasPopup())
		}
		if err := h.RightClick("sep-ctx-inner"); err != nil {
			t.Fatalf("RightClick(sep-ctx-inner): %v", err)
		}
		h.Settle()
		if _, ok := h.SemanticTree().Find("sep-outer/menu"); ok {
			t.Fatal("separator-only inner ContextMenu must consume right-click without bubbling to outer")
		}

		// Repeat Enter/Space on trigger and menu item must be ignored before state mutation.
		repInfo, err := dev.Inspect(h, "rep-btn")
		if err != nil {
			t.Fatalf("Inspect(rep-btn): %v", err)
		}
		h.Focus(repInfo.NodeID)
		h.Settle()
		h.SendKey(core.KeyEvent{Key: core.KeyEnter, Repeat: true})
		h.Settle()
		if _, ok := h.SemanticTree().Find("rep-btn/menu"); ok {
			t.Fatal("repeat Enter must not open MenuButton")
		}
		h.Press(core.KeyEnter)
		h.SendKey(core.KeyEvent{Key: core.KeyEnter, Repeat: true})
		h.Settle()
		if clicks != 0 {
			t.Fatalf("repeat Enter must not activate menu item, got clicks=%d", clicks)
		}
		if _, ok := h.SemanticTree().Find("rep-btn/menu"); !ok {
			t.Fatal("repeat Enter must leave menu open")
		}
	})
}

func TestMenuR3ActiveDescendantGuardAndButtonGap(t *testing.T) {
	t.Parallel()

	t.Run("same_frame_disabled_or_empty_active_item_clears_active_descendant", func(t *testing.T) {
		t.Parallel()
		mode := core.NewState(0)
		h := dev.NewHeadless(
			core.Func(func(cx *core.Cx) core.Element {
				target := widgets.MenuItem{ID: "target", Title: "Target"}
				switch mode.Get(cx) {
				case 1:
					target.Disabled = true
				case 2:
					target.Items = []widgets.MenuItem{}
				}
				return widgets.MenuButton("AD", target, widgets.MenuItem{ID: "other", Title: "Other"}).ID("r3ad").Element()
			}),
			dev.WithSize(400, 300),
		)
		defer h.Close()

		btnInfo, err := dev.Inspect(h, "r3ad")
		if err != nil {
			t.Fatalf("Inspect(r3ad): %v", err)
		}
		h.Focus(btnInfo.NodeID)
		h.Settle()
		h.Press(core.KeyDown)
		menuSem, ok := h.SemanticTree().Find("r3ad/menu")
		if !ok || menuSem.ActiveDescendantID() == "" {
			t.Fatalf("expected active descendant on initial open, got ok=%v ad=%q", ok, menuSem.ActiveDescendantID())
		}

		// Disable the active item and advance exactly one Frame (before Effect runs).
		mode.Set(1)
		h.Frame()
		menuSem, ok = h.SemanticTree().Find("r3ad/menu")
		if !ok {
			t.Fatal("r3ad/menu must stay present after single Frame")
		}
		if ad := menuSem.ActiveDescendantID(); ad != "" {
			t.Fatalf("same-frame Build must not export ActiveDescendant for disabled item, got %q", ad)
		}
		if tSem, ok := h.SemanticTree().Find("r3ad/menu/target"); !ok || tSem.Selected() {
			t.Fatalf("disabled item must exist and not remain Selected, got ok=%v sel=%v", ok, tSem.Selected())
		}

		// Reset to active normal item, then turn it into an empty submenu on a single Frame.
		mode.Set(0)
		h.Settle()
		h.Press(core.KeyHome)
		menuSem, ok = h.SemanticTree().Find("r3ad/menu")
		if !ok || menuSem.ActiveDescendantID() == "" {
			t.Fatalf("expected active descendant restored on mode 0, got ok=%v ad=%q", ok, menuSem.ActiveDescendantID())
		}
		mode.Set(2)
		h.Frame()
		menuSem, ok = h.SemanticTree().Find("r3ad/menu")
		if !ok {
			t.Fatal("r3ad/menu must stay present after mode 2 single Frame")
		}
		if ad := menuSem.ActiveDescendantID(); ad != "" {
			t.Fatalf("same-frame Build must not export ActiveDescendant for empty submenu, got %q", ad)
		}
	})

	t.Run("text_only_menu_button_adds_gap_between_label_and_chevron", func(t *testing.T) {
		t.Parallel()
		h := dev.NewHeadless(
			core.Column(
				widgets.MenuButton("File", widgets.MenuItem{ID: "open", Title: "Open"}).ID("gap-default").Element(),
				widgets.MenuButton("File", widgets.MenuItem{ID: "open", Title: "Open"}).ID("gap-zero").
					Style(core.NewStyle().Gap(0).Build()).Element(),
				widgets.MenuButton("File", widgets.MenuItem{ID: "open", Title: "Open"}).ID("gap-content").
					Content(core.Text("Custom")).Element(),
				widgets.MenuButton("", widgets.MenuItem{ID: "open", Title: "Open"}).ID("gap-icon-only").
					Icon(testIconDot(core.ColorAccent)).Label("Actions").Element(),
			).Style(core.NewStyle().AlignItems(core.Start).Build()),
			dev.WithSize(400, 300),
		)
		defer h.Close()

		defInfo, err := dev.Inspect(h, "gap-default")
		if err != nil {
			t.Fatalf("Inspect(gap-default): %v", err)
		}
		zeroInfo, err := dev.Inspect(h, "gap-zero")
		if err != nil {
			t.Fatalf("Inspect(gap-zero): %v", err)
		}
		contentInfo, err := dev.Inspect(h, "gap-content")
		if err != nil {
			t.Fatalf("Inspect(gap-content): %v", err)
		}
		iconOnlyInfo, err := dev.Inspect(h, "gap-icon-only")
		if err != nil {
			t.Fatalf("Inspect(gap-icon-only): %v", err)
		}
		if defInfo.Style.GapX <= 0 {
			t.Fatalf("text-only MenuButton must apply positive GapX, got %v", defInfo.Style.GapX)
		}
		if zeroInfo.Style.GapX != 0 {
			t.Fatalf("user Style(Gap(0)) must override default GapX, got %v", zeroInfo.Style.GapX)
		}
		deltaW := defInfo.Bounds.Width - zeroInfo.Bounds.Width
		diff := deltaW - defInfo.Style.GapX
		if diff < -0.5 || diff > 0.5 {
			t.Fatalf("MenuButton width delta (%v) must match GapX (%v) between label and chevron (defW=%v zeroW=%v)",
				deltaW, defInfo.Style.GapX, defInfo.Bounds.Width, zeroInfo.Bounds.Width)
		}
		if contentInfo.Style.GapX != 0 || iconOnlyInfo.Style.GapX != 0 {
			t.Fatalf("custom content and icon-only MenuButton must keep GapX=0, got content=%v iconOnly=%v",
				contentInfo.Style.GapX, iconOnlyInfo.Style.GapX)
		}
	})
}

func TestMenuR4KindsContracts(t *testing.T) {
	t.Parallel()
	h := dev.NewHeadless(
		widgets.MenuButton("Kinds",
			widgets.MenuRadioGroup[any]("a").ID("u-first").
				Item([]int{1}, widgets.MenuItem{ID: "bad", Title: "Bad First"}).
				Item("a", widgets.MenuItem{ID: "good", Title: "Match After"}).
				OnSelect(nil),
			widgets.MenuRadioGroup[any]("a").ID("u-last").
				Item("a", widgets.MenuItem{ID: "good", Title: "Match First"}).
				Item([]int{1}, widgets.MenuItem{ID: "bad", Title: "Bad Last"}).
				OnSelect(nil),
			widgets.MenuCheckboxItem(true, widgets.MenuCheckboxItem(false, widgets.MenuItem{ID: "dbl", Title: "Double Checkbox"})),
		).ID("r4k").Element(),
		dev.WithSize(400, 320),
	)
	defer h.Close()

	if err := h.Click("r4k"); err != nil {
		t.Fatalf("Click(r4k): %v", err)
	}
	h.Settle()

	for _, path := range []string{
		"r4k/menu/u-first/bad",
		"r4k/menu/u-first/good",
		"r4k/menu/u-last/good",
		"r4k/menu/u-last/bad",
	} {
		sem, ok := h.SemanticTree().Find(path)
		if !ok {
			t.Fatalf("expected radio option %q", path)
		}
		if sem.Checked() != core.TriStateFalse {
			t.Fatalf("uncomparable radio group option %q must be unchecked, got %v", path, sem.Checked())
		}
	}

	dblSem, ok := h.SemanticTree().Find("r4k/menu/dbl")
	if !ok {
		t.Fatal("expected nested checkbox item r4k/menu/dbl")
	}
	if dblSem.Role() != core.RoleMenuItem || dblSem.Checked() != core.TriStateUnset {
		t.Fatalf("nested MenuCheckboxItem must drop checkable flag: role=%q checked=%v", dblSem.Role(), dblSem.Checked())
	}
}
