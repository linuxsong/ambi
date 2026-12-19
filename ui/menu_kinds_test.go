package ui

import (
	"slices"
	"strings"
	"testing"
	"unsafe"

	"github.com/linuxsong/ambi/agent"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/scene"
)

type menuTestZoom int

var (
	menuKindFilter = NewActionOf[string]("menukind.filter", Interact)
	menuKindZoom   = NewActionOf[menuTestZoom]("menukind.zoom", Interact)
	menuKindToggle = NewAction("menukind.toggle", Mutate)
)

// menuTreeHighlighted returns the full ID of the highlighted item in menu,
// descending into radio groups.
func menuTreeHighlighted(h *Headless, menu string) string {
	m := h.Find(menu)
	if m == nil {
		return "<closed>"
	}
	var walk func(*agent.Node) string
	walk = func(n *agent.Node) string {
		for _, c := range n.Children {
			if c.Selected {
				return c.ID
			}
			if c.Role == string(RoleGroup) {
				if id := walk(c); id != "" {
					return id
				}
			}
		}
		return ""
	}
	return walk(m)
}

func TestMenuRadioGroupSelectionAndDispatch(t *testing.T) {
	selected := "all"
	other := "auto"
	zoom := menuTestZoom(100)
	var log []string
	var v View
	v = newView(func(cx *Cx) Element {
		return Div().ID("root").Column().Gap(8).
			On(menuKindFilter.Handle(func(cx *Cx, v string) error {
				selected = v
				log = append(log, "action:"+v)
				return nil
			})).
			On(menuKindZoom.Handle(func(cx *Cx, v menuTestZoom) error {
				zoom = v
				log = append(log, "zoom")
				return nil
			})).
			Child(Button("btn", "Filter").Menu(
				MenuRadioGroup("filter", selected).
					Item("all", MenuItem{ID: "all", Title: "All"}).
					Item("active", MenuItem{ID: "active", Title: "Active"}).
					Item("done", MenuItem{ID: "done", Title: "Done"}).
					Action(menuKindFilter),
				MenuSeparator,
				MenuRadioGroup("mode", other).
					Item("auto", MenuItem{ID: "auto", Title: "Auto"}).
					Item("manual", MenuItem{ID: "manual", Title: "Manual"}).
					OnSelect(func(cx *Cx, val string) {
						other = val
						log = append(log, "mode:"+val)
					}),
				MenuRadioGroup("second", "auto").
					Item("auto", MenuItem{ID: "auto", Title: "Auto 2"}).
					Item("fixed", MenuItem{ID: "fixed", Title: "Fixed"}).
					OnSelect(func(cx *Cx, val string) {
						log = append(log, "second:"+val)
					}),
				MenuRadioGroup("zoom", zoom).
					Item(50, MenuItem{ID: "50", Title: "50%"}).
					Item(100, MenuItem{ID: "100", Title: "100%"}).
					Action(menuKindZoom),
			))
	})
	h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 400, verifyIncremental: true})
	defer h.Close()

	must(t, h.Click("root/btn"))
	grp := h.Find("root/btn/menu/filter")
	if grp == nil || grp.Role != string(RoleGroup) || grp.Count == nil || *grp.Count != 3 {
		t.Fatalf("filter group = %+v", grp)
	}
	for i, tc := range []struct {
		id      string
		checked bool
	}{
		{"all", true},
		{"active", false},
		{"done", false},
	} {
		n := h.Find("root/btn/menu/filter/" + tc.id)
		if n == nil || n.Role != string(RoleMenuItemRadio) || n.Checked == nil || *n.Checked != tc.checked ||
			n.Index == nil || *n.Index != i {
			t.Fatalf("option %s = %+v", tc.id, n)
		}
	}

	// Re-selecting an already-checked item still dispatches.
	must(t, h.Click("root/btn/menu/filter/all"))
	if !slices.Equal(log, []string{"action:all"}) || h.Find("root/btn/menu") != nil {
		t.Fatalf("re-select checked: log=%v menu=%v", log, h.Find("root/btn/menu"))
	}

	// Selecting another option updates checked state exclusively.
	must(t, h.Click("root/btn"))
	must(t, h.Click("root/btn/menu/filter/done"))
	must(t, h.Click("root/btn"))
	for _, tc := range []struct {
		id      string
		checked bool
	}{{"all", false}, {"active", false}, {"done", true}} {
		if n := h.Find("root/btn/menu/filter/" + tc.id); n == nil || n.Checked == nil || *n.Checked != tc.checked {
			t.Fatalf("after select done, %s = %+v", tc.id, n)
		}
	}

	// Two groups with the same value ("auto") are independent.
	must(t, h.Click("root/btn/menu/mode/manual"))
	must(t, h.Click("root/btn"))
	if n := h.Find("root/btn/menu/mode/auto"); n == nil || n.Checked == nil || *n.Checked {
		t.Fatalf("mode/auto should be unchecked: %+v", n)
	}
	if n := h.Find("root/btn/menu/mode/manual"); n == nil || n.Checked == nil || !*n.Checked {
		t.Fatalf("mode/manual should be checked: %+v", n)
	}
	if n := h.Find("root/btn/menu/second/auto"); n == nil || n.Checked == nil || !*n.Checked {
		t.Fatalf("second/auto should stay checked: %+v", n)
	}

	// No matching value leaves the whole group unchecked.
	update(h, v, func() { selected = "missing" })
	for _, id := range []string{"all", "active", "done"} {
		if n := h.Find("root/btn/menu/filter/" + id); n == nil || n.Checked == nil || *n.Checked {
			t.Fatalf("unmatched %s should be unchecked: %+v", id, n)
		}
	}

	// Untyped integer constants infer to custom comparable type menuTestZoom.
	if n := h.Find("root/btn/menu/zoom/100"); n == nil || n.Checked == nil || !*n.Checked {
		t.Fatalf("zoom/100 = %+v", n)
	}
	must(t, h.Click("root/btn/menu/zoom/50"))
	if zoom != 50 {
		t.Fatalf("zoom = %d, want 50", zoom)
	}
	noErrors(t, h)
}

func TestMenuRadioGroupTextAndTabMenus(t *testing.T) {
	pickedText := ""
	pickedTab := ""
	tabPinned := false
	v := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().Gap(8).
			Child(Text("Clickable").ID("txt").Selectable().Menu(func(cx *Cx) []MenuItem {
				return []MenuItem{
					MenuRadioGroup("fmt", pickedText).
						Item("plain", MenuItem{ID: "plain", Title: "Plain"}).
						Item("md", MenuItem{ID: "md", Title: "Markdown"}).
						OnSelect(func(cx *Cx, v string) { pickedText = v }),
				}
			})).
			Child(Tabs("tabs", "a").
				Tab("a", "Tab A").
				TabContextMenu(func(cx *Cx, key string) []MenuItem {
					return []MenuItem{
						MenuCheckboxItem(tabPinned, MenuItem{ID: "pin", Title: "Pinned", OnSelect: func(*Cx) { tabPinned = !tabPinned }}),
						MenuRadioGroup("color", pickedTab).
							Item("blue", MenuItem{ID: "blue", Title: "Blue"}).
							Item("green", MenuItem{ID: "green", Title: "Green"}).
							OnSelect(func(cx *Cx, v string) { pickedTab = v }),
					}
				}))
	})
	h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 300, verifyIncremental: true})
	defer h.Close()

	// Text.Menu
	h.Focus("root/txt")
	must(t, h.Press("enter"))
	must(t, h.Click("root/txt/menu/fmt/md"))
	if pickedText != "md" {
		t.Fatalf("pickedText = %q", pickedText)
	}
	must(t, h.Press("enter"))
	if n := h.Find("root/txt/menu/fmt/md"); n == nil || n.Role != string(RoleMenuItemRadio) || n.Checked == nil || !*n.Checked {
		t.Fatalf("text menu radio = %+v", n)
	}
	must(t, h.Press("escape"))

	// TabContextMenu
	must(t, h.RightClick("root/tabs/a"))
	must(t, h.Click("root/tabs/a/menu/pin"))
	if !tabPinned {
		t.Fatal("tab pin did not toggle")
	}
	must(t, h.RightClick("root/tabs/a"))
	must(t, h.Click("root/tabs/a/menu/color/green"))
	if pickedTab != "green" {
		t.Fatalf("pickedTab = %q", pickedTab)
	}
	noErrors(t, h)
}

func TestMenuRadioGroupIDsDisabledAndEmpty(t *testing.T) {
	extra := false
	var v View
	v = newView(func(cx *Cx) Element {
		g := MenuRadioGroup("grp", 0).
			Item(0, MenuItem{Title: "Zero"}).
			Item(1, MenuItem{ID: "one", Title: "One"})
		if extra {
			g.Item(2, MenuItem{Title: "Two"})
		}
		disabledGroup := MenuRadioGroup("locked", "a").
			Item("a", MenuItem{ID: "a", Title: "A"}).
			Item("b", MenuItem{ID: "b", Title: "B"}).
			OnSelect(func(*Cx, string) {})
		disabledGroup.Disabled = true
		if (*MenuRadioGroupBuilder[int])(nil).Disabled(true) != nil {
			t.Fatal("nil builder Disabled should return nil")
		}
		lockedAction := MenuRadioGroup("locked_action", "a").
			Item("a", MenuItem{ID: "a", Title: "A"}).
			Item("b", MenuItem{ID: "b", Title: "B"}).
			Disabled(true).
			Action(menuKindFilter)
		if !lockedAction.Disabled {
			t.Fatal("builder Disabled(true) should set MenuItem.Disabled on Action")
		}
		return Div().ID("root").Column().Child(
			Button("btn", "Open").Menu(
				MenuItem{Title: "Before"},                              // srcIndex 0 -> item0
				g.OnSelect(func(*Cx, int) {}),                          // srcIndex 1 -> grp/item0, grp/one
				MenuRadioGroup("empty", 0).OnSelect(func(*Cx, int) {}), // srcIndex 2 -> 0 items
				MenuItem{Title: "After"},                               // srcIndex 3 -> item3 (stable across group size change)
				MenuRadioGroup("", "x").Item("x", MenuItem{Title: "Anon"}).OnSelect(func(*Cx, string) {}), // srcIndex 4 -> item4/item0
				disabledGroup,
				MenuRadioGroup("locked_builder", "a").
					Disabled(true).
					Item("a", MenuItem{ID: "a", Title: "A"}).
					Item("b", MenuItem{ID: "b", Title: "B"}).
					OnSelect(func(*Cx, string) {}),
				lockedAction,
				MenuRadioGroup("unlocked_builder", "a").
					Disabled(true).
					Disabled(false).
					Item("a", MenuItem{ID: "a", Title: "A"}).
					OnSelect(func(*Cx, string) {}),
			),
			Div().ID("ctx").Width(100).Height(40).ContextMenu(func(cx *Cx) []MenuItem {
				return []MenuItem{MenuRadioGroup("onlyempty", 0).OnSelect(func(*Cx, int) {})}
			}),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 400, verifyIncremental: true})
	defer h.Close()

	must(t, h.Click("root/btn"))
	for _, id := range []string{
		"root/btn/menu/item0",
		"root/btn/menu/grp/item0",
		"root/btn/menu/grp/one",
		"root/btn/menu/item3",
		"root/btn/menu/item4/item0",
	} {
		if h.Find(id) == nil {
			t.Fatalf("missing expected item %q", id)
		}
	}
	if h.Find("root/btn/menu/empty") != nil {
		t.Fatal("empty radio group should flatten to zero items")
	}
	for _, id := range []string{
		"root/btn/menu/locked/a", "root/btn/menu/locked/b",
		"root/btn/menu/locked_builder/a", "root/btn/menu/locked_builder/b",
		"root/btn/menu/locked_action/a", "root/btn/menu/locked_action/b",
	} {
		if n := h.Find(id); n == nil || !n.Disabled {
			t.Fatalf("disabled group item %q = %+v", id, n)
		}
	}
	if n := h.Find("root/btn/menu/unlocked_builder/a"); n == nil || n.Disabled {
		t.Fatalf("unlocked_builder/a should be enabled, got %+v", n)
	}

	// Adding an option inside grp does not shift the default ID of "After" (item3).
	update(h, v, func() { extra = true })
	if h.Find("root/btn/menu/grp/item2") == nil {
		t.Fatal("missing newly added grp/item2")
	}
	if n := h.Find("root/btn/menu/item3"); n == nil || n.Label != "After" {
		t.Fatalf("item3 after group resize = %+v", n)
	}

	// Context menu containing only an empty radio group does not open.
	must(t, h.Press("escape"))
	must(t, h.RightClick("root/ctx"))
	if h.Find("root/ctx/menu") != nil {
		t.Fatal("context menu with only an empty radio group should not open")
	}
	noErrors(t, h)
}

func TestMenuRadioGroupBuildErrors(t *testing.T) {
	t.Run("option invalid fields and duplicates", func(t *testing.T) {
		var picked []string
		v := newView(func(cx *Cx) Element {
			return Div().ID("root").Child(Button("btn", "Open").Menu(
				MenuRadioGroup("g", "a").
					Item("a", MenuItem{
						ID:        "a1",
						Title:     "A1",
						Keys:      "mod-1",
						Action:    menuKindToggle,
						OnSelect:  func(*Cx) { picked = append(picked, "bad-onselect") },
						Items:     []MenuItem{{Title: "Sub"}},
						Separator: true,
						Role:      MenuItemRoleAbout,
					}).
					Item("a", MenuItem{ID: "a2", Title: "A2", Keys: "mod-2"}).
					Item("b", MenuCheckboxItem(true, MenuItem{ID: "b", Title: "B"})).
					Item("c", MenuRadioGroup("nested", "x").Item("x", MenuItem{Title: "X"}).OnSelect(func(*Cx, string) {})).
					OnSelect(func(cx *Cx, val string) { picked = append(picked, val) }),
			))
		})
		h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 300})
		defer h.Close()

		must(t, h.Click("root/btn"))
		errs := h.Errors()
		for _, want := range []string{"Action", "OnSelect", "submenus", "separators", "MenuItemRole", "duplicate value", "MenuCheckboxItem", "nest a MenuRadioGroup"} {
			if !slices.ContainsFunc(errs, func(e error) bool { return strings.Contains(e.Error(), want) }) {
				t.Errorf("missing error containing %q in %v", want, errs)
			}
		}
		// Only first duplicate is checked; nested radio group was dropped.
		if n := h.Find("root/btn/menu/g/a1"); n == nil || n.Checked == nil || !*n.Checked || n.Expanded != nil {
			t.Fatalf("a1 = %+v", n)
		}
		if n := h.Find("root/btn/menu/g/a2"); n == nil || n.Checked == nil || *n.Checked {
			t.Fatalf("a2 (duplicate) should not be checked: %+v", n)
		}
		if n := h.Find("root/btn/menu/g/b"); n == nil || n.Role != string(RoleMenuItemRadio) || n.Checked == nil || *n.Checked {
			t.Fatalf("b (unwrapped checkbox) = %+v", n)
		}
		if h.Find("root/btn/menu/g/nested") != nil {
			t.Fatal("nested group should be ignored")
		}
		// Choosing a1 runs group's OnSelect, not the ignored item OnSelect.
		must(t, h.Click("root/btn/menu/g/a1"))
		if !slices.Equal(picked, []string{"a"}) {
			t.Fatalf("picked = %v, want [a]", picked)
		}
	})

	t.Run("interface type T reports error without panicking", func(t *testing.T) {
		type wrap struct{ v any }
		v := newView(func(cx *Cx) Element {
			return Div().ID("root").Child(Button("btn", "Open").Menu(
				MenuRadioGroup[any]("anyg", []int{1}).
					Item([]int{1}, MenuItem{ID: "slice1", Title: "Slice 1"}).
					Item([]int{1}, MenuItem{ID: "slice2", Title: "Slice 2"}).
					OnSelect(func(*Cx, any) {}),
				MenuRadioGroup("structg", wrap{v: []int{2}}).
					Item(wrap{v: []int{2}}, MenuItem{ID: "w1", Title: "Wrap 1"}).
					OnSelect(func(*Cx, wrap) {}),
			))
		})
		h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 300})
		defer h.Close()

		must(t, h.Click("root/btn"))
		errs := h.Errors()
		if len(errs) < 2 {
			t.Fatalf("expected interface type errors, got %v", errs)
		}
		for _, id := range []string{"root/btn/menu/anyg/slice1", "root/btn/menu/anyg/slice2", "root/btn/menu/structg/w1"} {
			if n := h.Find(id); n == nil || n.Checked == nil || *n.Checked {
				t.Fatalf("interface type option %q should be unchecked: %+v", id, n)
			}
		}
	})

	t.Run("group item non-zero exported fields", func(t *testing.T) {
		badGroup := MenuRadioGroup("g", "a").Item("a", MenuItem{ID: "a", Title: "A"}).OnSelect(func(*Cx, string) {})
		badGroup.Title = "Group Title"
		badGroup.Keys = "mod-g"
		badGroup.Action = menuKindToggle
		badGroup.Role = MenuItemRoleSettings
		badGroup.Separator = true
		badGroup.OnSelect = func(*Cx) {}
		badGroup.Items = []MenuItem{{Title: "Sub"}}
		badGroup.ID = "override"
		v := newView(func(cx *Cx) Element {
			return Div().ID("root").Child(Button("btn", "Open").Menu(badGroup))
		})
		h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 300})
		defer h.Close()

		must(t, h.Click("root/btn"))
		errs := h.Errors()
		for _, want := range []string{"Title", "Keys", "Action", "Role", "Separator", "OnSelect", "Items", "ID"} {
			if !slices.ContainsFunc(errs, func(e error) bool { return strings.Contains(e.Error(), want) }) {
				t.Errorf("missing group field error for %q in %v", want, errs)
			}
		}
		if n := h.Find("root/btn/menu/g/a"); n == nil || n.Checked == nil || !*n.Checked {
			t.Fatalf("group should still flatten despite invalid fields: %+v", n)
		}
	})

	t.Run("checkbox invalid combinations", func(t *testing.T) {
		v := newView(func(cx *Cx) Element {
			return Div().ID("root").Child(Button("btn", "Open").Menu(
				MenuCheckboxItem(true, MenuItem{ID: "sub", Title: "Sub", Items: []MenuItem{{ID: "c", Title: "Child"}}}),
				MenuCheckboxItem(true, MenuSeparator),
				MenuCheckboxItem(true, MenuItem{ID: "about", Title: "About", Role: MenuItemRoleAbout}),
				MenuCheckboxItem(true, MenuCheckboxItem(false, MenuItem{ID: "nested", Title: "Nested"})),
				MenuCheckboxItem(true, MenuRadioGroup("rg", "x").Item("x", MenuItem{ID: "x", Title: "X"}).OnSelect(func(*Cx, string) {})),
			))
		})
		h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 300})
		defer h.Close()

		must(t, h.Click("root/btn"))
		errs := h.Errors()
		for _, want := range []string{"submenu", "separator", "MenuItemRole", "another MenuCheckboxItem", "wrap a MenuRadioGroup"} {
			if !slices.ContainsFunc(errs, func(e error) bool { return strings.Contains(e.Error(), want) }) {
				t.Errorf("missing checkbox error %q in %v", want, errs)
			}
		}
		if n := h.Find("root/btn/menu/sub"); n == nil || n.Role != string(RoleMenuItem) || n.Checked != nil {
			t.Fatalf("checkbox submenu should lose checkable state: %+v", n)
		}
		if n := h.Find("root/btn/menu/about"); n == nil || n.Role != string(RoleMenuItemCheckbox) || n.Checked == nil || !*n.Checked {
			t.Fatalf("checkbox with Role should stay checkbox: %+v", n)
		}
		if n := h.Find("root/btn/menu/rg/x"); n == nil || n.Role != string(RoleMenuItemRadio) || n.Checked == nil || !*n.Checked {
			t.Fatalf("checkbox wrapping radio group should keep radio group: %+v", n)
		}
	})
}

func TestMenuRadioGroupBarAndTray(t *testing.T) {
	t.Run("menu bar Action, shortcuts, duplicate keys and OnSelect rejection", func(t *testing.T) {
		p := &menuTestPlatform{}
		app := newApp(p, nil)
		var reported []error
		app.OnError(func(err error) { reported = append(reported, err) })
		var got []string
		app.OpenWindow(WindowOptions{}, newView(func(*Cx) Element {
			return Div().ID("root").Child(MenuBar()).
				On(menuKindFilter.Handle(func(_ *Cx, v string) error {
					got = append(got, v)
					return nil
				}))
		}))
		p.handler.Frame(platform.FrameInfo{})
		p.handler.FocusChanged(true)

		err := app.SetMenus(Menu{Title: "View", Items: []MenuItem{
			MenuCheckboxItem(false, MenuItem{ID: "wrap", Title: "Wrap", Action: menuKindToggle}),
			MenuRadioGroup("filter", "a").
				Item("a", MenuItem{ID: "a", Title: "Alpha", Keys: "ctrl-1"}).
				Item("a", MenuItem{ID: "dup", Title: "Duplicate", Keys: "ctrl-2"}).
				Item("b", MenuItem{ID: "b", Title: "Beta", Keys: "ctrl-3"}).
				Action(menuKindFilter),
		}})
		if err == nil || !strings.Contains(err.Error(), "duplicate value") {
			t.Fatalf("SetMenus err = %v", err)
		}
		items := p.menus[0].Items
		if len(items) != 4 {
			t.Fatalf("native items = %+v", items)
		}
		if items[0].Kind != platform.MenuItemCheckbox || items[0].Checked {
			t.Errorf("checkbox item = %+v", items[0])
		}
		if items[1].Kind != platform.MenuItemRadio || !items[1].Checked || items[1].Key != "ctrl-1" {
			t.Errorf("first radio = %+v", items[1])
		}
		if items[2].Kind != platform.MenuItemRadio || items[2].Checked || items[2].Key != "" {
			t.Errorf("duplicate radio = %+v", items[2])
		}
		if items[3].Kind != platform.MenuItemRadio || items[3].Checked || items[3].Key != "ctrl-3" {
			t.Errorf("second radio = %+v", items[3])
		}
		// Only non-duplicate keys are registered in KeyBindings.
		uses := app.KeyBindings()
		if slices.ContainsFunc(uses, func(u KeyUse) bool { return u.Menu == "View > Duplicate" }) {
			t.Fatalf("duplicate radio item registered shortcut: %+v", uses)
		}
		if !slices.ContainsFunc(uses, func(u KeyUse) bool { return u.Menu == "View > Alpha" }) ||
			!slices.ContainsFunc(uses, func(u KeyUse) bool { return u.Menu == "View > Beta" }) {
			t.Fatalf("missing radio shortcuts: %+v", uses)
		}
		p.selectItem(items[3].ID)
		if !slices.Equal(got, []string{"b"}) {
			t.Fatalf("native radio select = %v", got)
		}

		// Menu bar radio group with OnSelect reports error and drops callbacks.
		onSelectCalled := false
		h := NewHeadless(newView(func(*Cx) Element { return Div().ID("root").Child(MenuBar()) }), HeadlessOptions{Width: 400, Height: 300})
		defer h.Close()
		var barErr error
		h.Run(func(a *App) {
			barErr = a.SetMenus(Menu{Title: "Mode", Items: []MenuItem{
				MenuRadioGroup("m", "x").
					Item("x", MenuItem{ID: "x", Title: "X"}).
					OnSelect(func(*Cx, string) { onSelectCalled = true }),
			}})
		})
		if barErr == nil || !strings.Contains(barErr.Error(), "OnSelect") {
			t.Fatalf("menu bar OnSelect err = %v", barErr)
		}
		if len(h.Errors()) == 0 {
			t.Fatal("menu bar OnSelect error was not reported to OnError")
		}
		must(t, h.Click("menubar/menu0"))
		must(t, h.Click("menubar/menu0/menu/m/x"))
		if onSelectCalled {
			t.Fatal("menu bar radio group OnSelect callback should have been dropped")
		}
	})

	t.Run("tray radio group Action and rejection of invalid menus", func(t *testing.T) {
		h := headless(t, emptyView())
		var picked []string
		var tr *Tray
		h.Run(func(a *App) {
			a.On(menuKindFilter.Handle(func(_ *Cx, v string) error {
				picked = append(picked, v)
				return nil
			}))
			var err error
			tr, err = a.NewTray(TrayOptions{
				Icon: trayIcon(),
				Menu: []MenuItem{
					MenuCheckboxItem(false, MenuItem{ID: "mute", Title: "Mute", Action: menuKindFilter.With("mute")}),
					MenuRadioGroup("mode", "fast").
						Item("fast", MenuItem{ID: "fast", Title: "Fast"}).
						Item("slow", MenuItem{ID: "slow", Title: "Slow"}).
						Action(menuKindFilter),
					{ID: "sub", Title: "Sub", Items: []MenuItem{
						MenuRadioGroup("nested", "one").
							Item("one", MenuItem{ID: "one", Title: "One"}).
							Action(menuKindFilter),
					}},
				},
			})
			if err != nil {
				t.Fatal(err)
			}
		})
		noErrors(t, h)
		must(t, h.SelectTrayItem(0, "mute"))
		must(t, h.SelectTrayItem(0, "mode/slow"))
		must(t, h.SelectTrayItem(0, "sub/nested/one"))
		if !slices.Equal(picked, []string{"mute", "slow", "one"}) {
			t.Fatalf("tray picked = %v", picked)
		}
		// Platform menu snapshot preserves kinds and checked states.
		h.do(func() {
			pm := tr.platMenu
			prefix := trayMenuPrefix(tr.menuRevision)
			if len(pm) != 4 ||
				pm[0].Kind != platform.MenuItemCheckbox || pm[0].Checked ||
				pm[1].ID != prefix+"mode/fast" || pm[1].Kind != platform.MenuItemRadio || !pm[1].Checked ||
				pm[2].ID != prefix+"mode/slow" || pm[2].Kind != platform.MenuItemRadio || pm[2].Checked ||
				pm[3].Items[0].ID != prefix+"sub/nested/one" || pm[3].Items[0].Kind != platform.MenuItemRadio || !pm[3].Items[0].Checked {
				t.Fatalf("tray platMenu = %+v", pm)
			}
		})

		// Tray rejects OnSelect on radio group and any checkbox/radio construction errors, leaving previous menu intact.
		invalidMenus := []struct {
			name  string
			items []MenuItem
		}{
			{"radio OnSelect", []MenuItem{MenuRadioGroup("g", "a").Item("a", MenuItem{Title: "A"}).OnSelect(func(*Cx, string) {})}},
			{"empty radio OnSelect", []MenuItem{MenuRadioGroup("g", "a").OnSelect(func(*Cx, string) {})}},
			{"duplicate radio value", []MenuItem{MenuRadioGroup("g", "a").Item("a", MenuItem{Title: "A1"}).Item("a", MenuItem{Title: "A2"}).Action(menuKindFilter)}},
			{"radio option Action", []MenuItem{MenuRadioGroup("g", "a").Item("a", MenuItem{Title: "A", Action: menuKindToggle}).Action(menuKindFilter)}},
			{"checkbox submenu", []MenuItem{MenuCheckboxItem(true, MenuItem{Title: "S", Items: []MenuItem{{Title: "X"}}})}},
			{"checkbox separator", []MenuItem{MenuCheckboxItem(true, MenuSeparator)}},
			{"checkbox role", []MenuItem{MenuCheckboxItem(true, MenuItem{Title: "About", Role: MenuItemRoleAbout})}},
			{"interface type T", []MenuItem{MenuRadioGroup[any]("g", "a").Item("a", MenuItem{Title: "A"}).Action(NewActionOf[any]("menukind.any", Interact))}},
		}
		for _, tc := range invalidMenus {
			var err error
			h.Run(func(*App) { err = tr.SetMenu(tc.items) })
			if err == nil {
				t.Errorf("tray SetMenu(%s) succeeded, want error", tc.name)
			}
		}
		if errs := h.Errors(); len(errs) != len(invalidMenus) {
			t.Fatalf("reported %d tray errors, want %d: %v", len(errs), len(invalidMenus), errs)
		}
		// Previous menu stayed intact.
		must(t, h.SelectTrayItem(0, "mode/fast"))
		if picked[len(picked)-1] != "fast" {
			t.Fatalf("previous tray menu was altered: %v", picked)
		}
	})
}

func TestMenuCheckboxItemAndRadioVisualsAndRTL(t *testing.T) {
	t.Run("ordinary menu has no check column", func(t *testing.T) {
		v := newView(func(*Cx) Element {
			return Div().ID("root").Child(Button("btn", "Open").Menu(
				MenuItem{ID: "a", Title: "Alpha"},
				MenuItem{ID: "b", Title: "Beta"},
			))
		})
		h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 300})
		defer h.Close()
		must(t, h.Click("root/btn"))
		row := presentedNode(h, "root/btn/menu/a")
		if row == nil || len(row.children) != 1 || row.children[0].kind != kindText {
			t.Fatalf("ordinary row should have no check column: %+v", row)
		}
	})

	t.Run("unchecked checkbox reserves column, icons and radio dot stay inside row, RTL places column on right", func(t *testing.T) {
		checkedBox := false
		selectedRadio := ""
		var v View
		v = newView(func(*Cx) Element {
			return Div().ID("root").Child(Button("btn", "Open").Menu(
				MenuItem{ID: "plain", Title: "Plain"},
				MenuCheckboxItem(checkedBox, MenuItem{ID: "box", Title: "Wrap", OnSelect: func(*Cx) {}}),
				MenuRadioGroup("r", selectedRadio).
					Item("one", MenuItem{ID: "one", Title: "One"}).
					Item("two", MenuItem{ID: "two", Title: "Two", Disabled: true}).
					OnSelect(func(*Cx, string) {}),
			))
		})
		h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 300, verifyIncremental: true})
		defer h.Close()

		must(t, h.Click("root/btn"))
		// Even with nothing checked, the check column is reserved for the entire level.
		plainRow := presentedNode(h, "root/btn/menu/plain")
		boxRow := presentedNode(h, "root/btn/menu/box")
		radioRow := presentedNode(h, "root/btn/menu/r/one")
		if len(plainRow.children) != 2 || len(boxRow.children) != 2 || len(radioRow.children) != 2 {
			t.Fatalf("check column missing when unchecked: plain=%d box=%d radio=%d",
				len(plainRow.children), len(boxRow.children), len(radioRow.children))
		}
		if plainRow.children[1].bounds.X != boxRow.children[1].bounds.X ||
			plainRow.children[1].bounds.X != radioRow.children[1].bounds.X {
			t.Fatalf("labels not aligned across kinds: plain=%v box=%v radio=%v",
				plainRow.children[1].bounds, boxRow.children[1].bounds, radioRow.children[1].bounds)
		}
		if len(boxRow.children[0].children) != 0 || len(radioRow.children[0].children) != 0 {
			t.Fatal("unchecked items should not draw check mark or dot")
		}

		// Turn on checkbox and radio: verify IconCheck and 6x6 solid dot inside row bounds.
		update(h, v, func() { checkedBox = true; selectedRadio = "one" })
		boxRow = presentedNode(h, "root/btn/menu/box")
		radioRow = presentedNode(h, "root/btn/menu/r/one")
		if len(boxRow.children[0].children) != 1 || boxRow.children[0].children[0].kind != kindIcon ||
			boxRow.children[0].children[0].builtInIcon() != IconCheck {
			t.Fatalf("checked checkbox mark = %+v", boxRow.children[0].children)
		}
		if len(radioRow.children[0].children) != 1 {
			t.Fatalf("checked radio mark = %+v", radioRow.children[0].children)
		}
		th := LightTheme()
		dot := radioRow.children[0].children[0]
		if dot.kind != kindDiv || dot.bounds.Width != 6 || dot.bounds.Height != 6 ||
			scene.NormalizeRadii(scene.Rect{W: dot.bounds.Width, H: dot.bounds.Height}, dot.style.radii) != scene.UniformRadii(3) ||
			dot.style.bg != th.Text {
			t.Fatalf("radio dot = bounds:%v radii:%v bg:%v", dot.bounds, dot.style.radii, dot.style.bg)
		}
		if dot.bounds.Intersect(radioRow.bounds) != dot.bounds {
			t.Fatalf("radio dot %v outside row bounds %v", dot.bounds, radioRow.bounds)
		}

		// Disabled checked radio uses muted dot color.
		update(h, v, func() { selectedRadio = "two" })
		disabledRadio := presentedNode(h, "root/btn/menu/r/two")
		if len(disabledRadio.children[0].children) != 1 || disabledRadio.children[0].children[0].style.bg != th.TextMuted {
			t.Fatalf("disabled radio dot color = %+v", disabledRadio.children[0].children)
		}

		// RTL puts the check column on the right side of the text.
		setTestWindowDirection(h, LayoutDirectionRightToLeft)
		update(h, v, func() { selectedRadio = "one" })
		boxRow = presentedNode(h, "root/btn/menu/box")
		radioRow = presentedNode(h, "root/btn/menu/r/one")
		if boxRow.children[0].bounds.X <= boxRow.children[1].bounds.X {
			t.Fatalf("RTL checkbox column not on right: mark=%v text=%v", boxRow.children[0].bounds, boxRow.children[1].bounds)
		}
		if radioRow.children[0].bounds.X <= radioRow.children[1].bounds.X {
			t.Fatalf("RTL radio column not on right: mark=%v text=%v", radioRow.children[0].bounds, radioRow.children[1].bounds)
		}
		noErrors(t, h)
	})
}

func TestMenuCheckboxItemAndRadioKeyboardAndAgent(t *testing.T) {
	wrap := false
	choice := "a"
	var log []string
	v := newView(func(*Cx) Element {
		return Div().ID("root").Child(Button("btn", "Open").Menu(
			MenuItem{ID: "plain", Title: "Plain", OnSelect: func(*Cx) { log = append(log, "plain") }},
			MenuCheckboxItem(wrap, MenuItem{ID: "wrap", Title: "Wrap", OnSelect: func(*Cx) {
				wrap = !wrap
				log = append(log, "wrap")
			}}),
			MenuRadioGroup("g", choice).
				Item("a", MenuItem{ID: "a", Title: "Alpha"}).
				Item("b", MenuItem{ID: "b", Title: "Beta"}).
				OnSelect(func(_ *Cx, val string) {
					choice = val
					log = append(log, "radio:"+val)
				}),
		))
	})
	h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 300, verifyIncremental: true})
	defer h.Close()

	// Keyboard arrows move highlight without changing selection; Space/Enter activates and closes.
	h.Focus("root/btn")
	must(t, h.Press("down"))
	if got := menuTreeHighlighted(h, "root/btn/menu"); got != "root/btn/menu/plain" {
		t.Fatalf("initial highlight = %q", got)
	}
	must(t, h.Press("down"))
	if got := menuTreeHighlighted(h, "root/btn/menu"); got != "root/btn/menu/wrap" || wrap {
		t.Fatalf("arrow moved highlight = %q wrap=%v", got, wrap)
	}
	must(t, h.Press("space"))
	if !wrap || h.Find("root/btn/menu") != nil || h.Focused() != "root/btn" {
		t.Fatalf("space on checkbox: wrap=%v menu=%v focus=%q", wrap, h.Find("root/btn/menu"), h.Focused())
	}

	must(t, h.Press("down"))
	must(t, h.Press("down"))
	must(t, h.Press("down"))
	must(t, h.Press("down"))
	if got := menuTreeHighlighted(h, "root/btn/menu"); got != "root/btn/menu/g/b" || choice != "a" {
		t.Fatalf("arrow to radio b: highlight=%q choice=%q", got, choice)
	}
	must(t, h.Press("enter"))
	if choice != "b" || h.Find("root/btn/menu") != nil || h.Focused() != "root/btn" {
		t.Fatalf("enter on radio b: choice=%q menu=%v focus=%q", choice, h.Find("root/btn/menu"), h.Focused())
	}

	// Agent toggle works on unchecked and checked checkbox/radio items, rejected on plain items.
	c := hello(t, h, agent.CapMutate)
	must(t, act(t, h, c, "root/btn", agent.OpActivate))
	if n := h.Find("root/btn/menu/plain"); slices.Contains(n.Actions, agent.OpToggle) {
		t.Fatalf("plain menu item should not advertise toggle: %v", n.Actions)
	}
	if err := act(t, h, c, "root/btn/menu/plain", agent.OpToggle); agent.ErrorCode(err) != agent.ErrBadRequest {
		t.Fatalf("toggle plain item err = %v", err)
	}
	// g/a is currently unchecked, wrap is checked, g/b is checked: all advertise OpToggle.
	for _, id := range []string{"root/btn/menu/wrap", "root/btn/menu/g/a", "root/btn/menu/g/b"} {
		if n := h.Find(id); n == nil || !slices.Contains(n.Actions, agent.OpToggle) {
			t.Fatalf("%s missing OpToggle: %+v", id, n)
		}
	}
	// Toggle unchecked radio item g/a.
	must(t, act(t, h, c, "root/btn/menu/g/a", agent.OpToggle))
	if choice != "a" || h.Find("root/btn/menu") != nil {
		t.Fatalf("agent toggle unchecked radio: choice=%q", choice)
	}
	// Toggle unchecked checkbox item (first uncheck it, then re-open and toggle while unchecked).
	must(t, act(t, h, c, "root/btn", agent.OpActivate))
	must(t, act(t, h, c, "root/btn/menu/wrap", agent.OpToggle))
	if wrap {
		t.Fatal("agent toggle did not uncheck wrap")
	}
	must(t, act(t, h, c, "root/btn", agent.OpActivate))
	if n := h.Find("root/btn/menu/wrap"); n == nil || n.Checked == nil || *n.Checked || !slices.Contains(n.Actions, agent.OpToggle) {
		t.Fatalf("unchecked wrap after toggle = %+v", n)
	}
	must(t, act(t, h, c, "root/btn/menu/wrap", agent.OpToggle))
	if !wrap {
		t.Fatal("agent toggle on unchecked checkbox did not re-check wrap")
	}
	noErrors(t, h)
}

func TestMenuExpandNoGroupZeroAllocs(t *testing.T) {
	items := []MenuItem{
		{ID: "open", Title: "Open"},
		MenuSeparator,
		MenuCheckboxItem(false, MenuItem{ID: "wrap", Title: "Wrap"}),
		{ID: "sub", Title: "Sub", Items: []MenuItem{
			{ID: "a", Title: "A"},
			MenuCheckboxItem(true, MenuItem{ID: "b", Title: "B"}),
		}},
	}
	got := expandMenuItems(items, "m", menuExpandPopup, true, func(err error) {
		t.Fatalf("unexpected error: %v", err)
	})
	if unsafe.SliceData(got) != unsafe.SliceData(items) || len(got) != len(items) {
		t.Fatal("expandMenuItems allocated or copied a slice with no radio groups")
	}
	allocs := testing.AllocsPerRun(100, func() {
		_ = expandMenuItems(items, "m", menuExpandPopup, true, nil)
	})
	if allocs != 0 {
		t.Fatalf("expandMenuItems allocs = %v, want 0", allocs)
	}
}

func TestMenuRichItemConstructorsAndValidation(t *testing.T) {
	sec := MenuSection("File Actions")
	if !sec.section || sec.Title != "File Actions" || choosable(sec) {
		t.Fatalf("MenuSection = %+v, want non-choosable section header", sec)
	}
	emptySub := MenuSubmenu("Empty")
	if emptySub.Items == nil || len(emptySub.Items) != 0 || choosable(emptySub) {
		t.Fatalf("MenuSubmenu empty = %+v, want non-nil empty Items and non-choosable", emptySub)
	}
	sub := MenuSubmenu("Export", MenuItem{
		ID:          "pdf",
		Title:       "PDF",
		Subtitle:    "Portable Document Format",
		Icon:        IconFile,
		Destructive: true,
	})
	if len(sub.Items) != 1 || sub.Items[0].Subtitle != "Portable Document Format" || sub.Items[0].Icon != IconFile || !sub.Items[0].Destructive {
		t.Fatalf("MenuSubmenu did not preserve rich fields: %+v", sub)
	}

	var errs []error
	report := func(err error) { errs = append(errs, err) }

	badGroup := MenuRadioGroup("rg", "a").
		Item("a", MenuItem{ID: "a", Title: "A", Subtitle: "Sub A", Icon: IconCheck, Destructive: true}).
		Item("b", MenuSection("Heading")).
		OnSelect(func(*Cx, string) {})
	badGroup.Subtitle = "bad sub"
	badGroup.Icon = IconPlus
	badGroup.Destructive = true
	badGroup.section = true

	expanded := expandMenuItems([]MenuItem{
		MenuCheckboxItem(true, MenuItem{
			ID:          "chk",
			Title:       "Wrap",
			Subtitle:    "Soft wrap lines",
			Icon:        IconBold,
			Destructive: true,
		}),
		MenuCheckboxItem(true, MenuSection("Bad Check")),
		badGroup,
		sec,
	}, "m", menuExpandPopup, true, report)

	for _, want := range []string{
		"MenuCheckboxItem cannot be a section header",
		"options cannot be section headers",
		"group item Subtitle must be empty",
		"group item Icon must be nil",
		"group item Destructive must be false",
		"group item cannot be a section header",
	} {
		if !slices.ContainsFunc(errs, func(e error) bool { return strings.Contains(e.Error(), want) }) {
			t.Errorf("missing error containing %q in %v", want, errs)
		}
	}
	if got := expanded[0]; got.Subtitle != "Soft wrap lines" || got.Icon != IconBold || !got.Destructive || got.kind != menuItemCheckbox || !got.checked {
		t.Fatalf("checkbox rich fields lost: %+v", got)
	}
	if got := expanded[1]; got.kind != menuItemNormal || got.checked || !got.section {
		t.Fatalf("checkbox section should drop checkable state: %+v", got)
	}
	if got := expanded[2]; got.Subtitle != "Sub A" || got.Icon != IconCheck || !got.Destructive || got.kind != menuItemRadio || !got.checked {
		t.Fatalf("radio option rich fields lost: %+v", got)
	}
	if got := expanded[3]; got.section {
		t.Fatalf("radio option section flag should be cleared: %+v", got)
	}
	if got := expanded[4]; !got.section || got.Title != "File Actions" {
		t.Fatalf("section item lost during expansion: %+v", got)
	}

	errs = nil
	barItems := menuBarItems([]MenuItem{
		{Title: "Sec", Role: MenuItemRoleAbout, section: true},
		{Title: "Open", Subtitle: "Open file", Icon: IconFile, Destructive: true},
	}, "File", false, map[MenuItemRole]bool{}, report)
	if len(errs) != 1 || !strings.Contains(errs[0].Error(), "menu role") {
		t.Fatalf("menuBarItems section role errs = %v", errs)
	}
	if barItems[1].Subtitle != "Open file" || barItems[1].Icon != IconFile || !barItems[1].Destructive {
		t.Fatalf("menuBarItems lost rich fields: %+v", barItems[1])
	}

	var app App
	calls := map[string]ActionCall{}
	editRoles := map[string]MenuItemRole{}
	native := app.prepareMenuItems([]MenuItem{
		{Title: "Section", Keys: "mod-s", Action: menuKindToggle, section: true},
	}, "File", "m0", false, app.resolvedStrings(), "App", false, calls, editRoles, report)
	if !native[0].Disabled || len(calls) != 0 || len(editRoles) != 0 || len(app.menuBindings) != 0 {
		t.Fatalf("prepareMenuItems should disable section without bindings: native=%+v calls=%v bindings=%v", native, calls, app.menuBindings)
	}

	trayPlat, trayCalls, err := app.trayMenu([]MenuItem{
		{ID: "sec", Title: "Section", Keys: "mod-s", Action: menuKindToggle, section: true},
	}, "tray")
	if err != nil || !trayPlat[0].Disabled || len(trayCalls) != 0 || trayPlat[0].Key != "" {
		t.Fatalf("trayMenu section = %+v calls=%v err=%v", trayPlat, trayCalls, err)
	}
}
