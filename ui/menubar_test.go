package ui

import (
	"slices"
	"strings"
	"testing"

	"github.com/linuxsong/ambi/agent"
	"github.com/linuxsong/ambi/internal/platform"
)

const (
	menuBarTestFirst  = "menubar/menu0"
	menuBarTestSecond = "menubar/menu1"
	menuBarTestFocus  = "app/content"
)

var (
	menuBarTestChoose = NewAction("menubar.test.choose", Mutate)
	menuBarTestBind   = NewAction("menubar.test.bind", Interact)
)

func setMenuBarTestMenus(t *testing.T, h *Headless, menus ...Menu) {
	t.Helper()
	var err error
	h.Run(func(a *App) { err = a.SetMenus(menus...) })
	must(t, err)
}

func newMenuBarTestWithOptions(t *testing.T, manualClock bool) (*Headless, *[]string) {
	t.Helper()
	var calls []string
	record := func(cx *Cx) error {
		calls = append(calls, cx.FocusedID())
		return nil
	}
	root := newView(func(*Cx) Element {
		return Div().ID("app").Column().Child(
			Div().ID("header").Row().Child(MenuBar()),
			Div().ID("content").Height(40).Focusable().
				ContextMenu(func(*Cx) []MenuItem { return []MenuItem{{Title: "Context item"}} }).
				On(menuBarTestChoose.Handle(record)).
				On(menuBarTestBind.Handle(record)),
			Button("other", "Other"),
		).On(menuBarTestChoose.Handle(func(*Cx) error {
			calls = append(calls, "fallback")
			return nil
		}))
	})
	h := NewHeadless(root, HeadlessOptions{Width: 500, Height: 320, ManualClock: manualClock, verifyIncremental: true})
	t.Cleanup(h.Close)
	setMenuBarTestMenus(t, h,
		Menu{Title: "File", Items: []MenuItem{
			{Title: "Open", Keys: "mod-o", Action: menuBarTestChoose, Role: MenuItemRoleAbout},
			MenuSeparator,
			{Title: "More", ID: "more", Items: []MenuItem{
				MenuCheckboxItem(true, MenuItem{Title: "Inspect", ID: "inspect", Action: menuBarTestChoose,
					OnSelect: func(*Cx) { calls = append(calls, "unexpected OnSelect") }}),
				{Title: "Unavailable", Disabled: true, Action: menuBarTestChoose},
			}},
			{Title: "Locked", Disabled: true, Items: []MenuItem{{Title: "Hidden", Action: menuBarTestChoose}}},
			{Title: "Empty", Items: []MenuItem{}},
			{Title: "Default IDs", Items: []MenuItem{{Title: "Default child", Action: menuBarTestChoose}}},
		}},
		Menu{Title: "Edit", Items: []MenuItem{{Title: "Repeat", Action: menuBarTestChoose}}},
	)
	noErrors(t, h)
	h.Focus(menuBarTestFocus)
	return h, &calls
}

func newMenuBarTest(t *testing.T) (*Headless, *[]string) {
	t.Helper()
	return newMenuBarTestWithOptions(t, false)
}

func checkMenuBarTitle(t *testing.T, h *Headless, id, label string, open bool) {
	t.Helper()
	title := h.Find(id)
	if title == nil || title.Role != string(RoleMenuItem) || title.Label != label ||
		title.Expanded == nil || *title.Expanded != open {
		t.Fatalf("title %q with expanded=%v: %+v", id, open, title)
	}
	popup := h.Find(id + "/menu")
	if open && (popup == nil || popup.Role != string(RoleMenu)) || !open && popup != nil {
		t.Fatalf("popup for %q with expanded=%v: %+v", id, open, popup)
	}
}

func TestMenuBarPointerAndFocus(t *testing.T) {
	h, calls := newMenuBarTest(t)
	if n := h.Find("menubar"); n == nil || n.Role != string(RoleMenuBar) {
		t.Fatalf("menu bar: %+v", n)
	}
	checkMenuBarTitle(t, h, menuBarTestFirst, "File", false)
	must(t, h.Click(menuBarTestFirst))
	checkMenuBarTitle(t, h, menuBarTestFirst, "File", true)
	must(t, h.Click(menuBarTestFirst))
	checkMenuBarTitle(t, h, menuBarTestFirst, "File", false)

	h.Focus(menuBarTestFocus)
	must(t, h.Click(menuBarTestFirst))
	must(t, h.Hover(menuBarTestSecond))
	checkMenuBarTitle(t, h, menuBarTestFirst, "File", false)
	checkMenuBarTitle(t, h, menuBarTestSecond, "Edit", true)
	must(t, h.Click(menuBarTestSecond+"/menu/item0"))
	checkMenuBarTitle(t, h, menuBarTestSecond, "Edit", false)
	if !slices.Equal(*calls, []string{menuBarTestFocus}) || h.Focused() != menuBarTestFocus {
		t.Fatalf("action log=%v focus=%q", *calls, h.Focused())
	}
	noErrors(t, h)
}

func TestMenuBarKeyboard(t *testing.T) {
	h, calls := newMenuBarTest(t)
	must(t, h.Press("f10"))
	checkMenuBarTitle(t, h, menuBarTestFirst, "File", true)
	if got := highlighted(h, menuBarTestFirst+"/menu"); got != menuBarTestFirst+"/menu/item0" {
		t.Fatalf("F10 highlights %q", got)
	}
	must(t, h.Press("right"))
	checkMenuBarTitle(t, h, menuBarTestFirst, "File", false)
	checkMenuBarTitle(t, h, menuBarTestSecond, "Edit", true)
	must(t, h.Press("left"))
	checkMenuBarTitle(t, h, menuBarTestFirst, "File", true)
	checkMenuBarTitle(t, h, menuBarTestSecond, "Edit", false)
	must(t, h.Press("escape"))
	checkMenuBarTitle(t, h, menuBarTestFirst, "File", false)
	if h.Focused() != menuBarTestFirst {
		t.Fatalf("first Escape moved focus to %q", h.Focused())
	}
	must(t, h.Press("escape"))
	if h.Focused() != menuBarTestFocus {
		t.Fatalf("second Escape moved focus to %q", h.Focused())
	}

	// The two titles precede content in paint order but are skipped by Tab.
	h.Focus("")
	must(t, h.Press("tab"))
	if h.Focused() != menuBarTestFocus {
		t.Fatalf("Tab moved focus to %q", h.Focused())
	}
	var bindErr error
	var uses []KeyUse
	h.Run(func(a *App) {
		bindErr = a.BindKeys(Key("f10", menuBarTestBind))
		uses = a.KeyUses(Keystroke{Key: KeyF10})
	})
	must(t, bindErr)
	if len(uses) != 2 || uses[0].Action != menuBarTestBind || uses[1].Builtin == "" {
		t.Fatalf("F10 uses: %+v", uses)
	}
	must(t, h.Press("f10"))
	checkMenuBarTitle(t, h, menuBarTestFirst, "File", false)
	if !slices.Equal(*calls, []string{menuBarTestFocus}) || h.Focused() != menuBarTestFocus {
		t.Fatalf("F10 binding log=%v focus=%q", *calls, h.Focused())
	}
	for _, key := range []string{"shift-f10", "menu"} {
		must(t, h.Press(key))
		if n := h.Find(menuBarTestFocus + "/menu"); n == nil || n.Role != string(RoleMenu) {
			t.Fatalf("%s context menu: %+v", key, n)
		}
		checkMenuBarTitle(t, h, menuBarTestFirst, "File", false)
		must(t, h.Press("escape"))
	}
	noErrors(t, h)
}

func TestMenuBarBareAlt(t *testing.T) {
	h, _ := newMenuBarTest(t)
	h.do(func() {
		h.w.key(platform.KeyEvent{Down: true, Key: "alt", Mods: platform.ModShift})
	})
	must(t, h.Press("alt-a"))
	if h.Focused() != menuBarTestFocus {
		t.Fatalf("modified Alt moved focus to %q", h.Focused())
	}
	for _, key := range []string{"down", "enter", "space"} {
		h.do(func() { h.w.key(platform.KeyEvent{Down: true, Key: "alt"}) })
		checkMenuBarTitle(t, h, menuBarTestFirst, "File", false)
		if h.Focused() != menuBarTestFirst {
			t.Fatalf("bare Alt moved focus to %q", h.Focused())
		}
		must(t, h.Press("right"))
		checkMenuBarTitle(t, h, menuBarTestSecond, "Edit", false)
		if h.Focused() != menuBarTestSecond {
			t.Fatalf("Right moved focus to %q", h.Focused())
		}
		must(t, h.Press("left"))
		must(t, h.Press(key))
		checkMenuBarTitle(t, h, menuBarTestFirst, "File", true)
		must(t, h.Press("escape"))
		must(t, h.Press("escape"))
		if h.Focused() != menuBarTestFocus {
			t.Fatalf("Escape after %s moved focus to %q", key, h.Focused())
		}
	}
	noErrors(t, h)
}

func TestMenuBarKeysLeaveMenuMode(t *testing.T) {
	h, _ := newMenuBarTest(t)
	press := func(key string) {
		h.do(func() {
			if !h.w.key(platform.KeyEvent{Down: true, Key: key}) {
				t.Errorf("%s was not consumed by the menu bar", key)
			}
		})
	}
	for _, enter := range []string{"alt", "f10"} {
		for _, leave := range []string{"alt", "f10"} {
			t.Run(enter+"/"+leave, func(t *testing.T) {
				press(enter)
				must(t, h.Press("right"))
				checkMenuBarTitle(t, h, menuBarTestSecond, "Edit", enter == "f10")
				h.do(func() {
					h.w.key(platform.KeyEvent{Down: true, Key: "f10", Repeat: true})
				})
				checkMenuBarTitle(t, h, menuBarTestSecond, "Edit", enter == "f10")
				press(leave)
				h.do(func() {
					if h.w.focus != menuBarTestFocus || !h.w.focusVisible || h.w.menuBarFocus != nil {
						t.Errorf("restored focus = %q, visible = %v, left menu mode = %v", h.w.focus, h.w.focusVisible, h.w.menuBarFocus == nil)
					}
				})
				checkMenuBarTitle(t, h, menuBarTestSecond, "Edit", false)
			})
		}
	}
	noErrors(t, h)
}

func TestMenuBarSubmenuKeyboard(t *testing.T) {
	h, calls := newMenuBarTest(t)
	popup := menuBarTestFirst + "/menu"
	sub := popup + "/more/menu"
	checkSub := func(open bool) {
		t.Helper()
		n := h.Find(popup + "/more")
		if n == nil || n.Expanded == nil || *n.Expanded != open || (h.Find(sub) != nil) != open {
			t.Fatalf("submenu open = %v: parent %+v, menu %+v", open, n, h.Find(sub))
		}
	}
	must(t, h.Press("f10"))
	must(t, h.Press("down"))
	for _, key := range []string{"right", "enter", "space"} {
		must(t, h.Press(key))
		checkSub(true)
		if got := highlighted(h, sub); got != sub+"/inspect" {
			t.Errorf("%s highlights %q", key, got)
		}
		must(t, h.Press("left"))
		checkSub(false)
	}
	must(t, h.Press("right"))
	must(t, h.Press("right"))
	checkMenuBarTitle(t, h, menuBarTestFirst, "File", false)
	checkMenuBarTitle(t, h, menuBarTestSecond, "Edit", true)
	must(t, h.Press("left"))
	must(t, h.Press("down"))
	must(t, h.Press("right"))
	must(t, h.Press("escape"))
	checkSub(false)
	checkMenuBarTitle(t, h, menuBarTestFirst, "File", true)
	must(t, h.Press("escape"))
	checkMenuBarTitle(t, h, menuBarTestFirst, "File", false)
	must(t, h.Press("escape"))
	if h.Focused() != menuBarTestFocus || len(*calls) != 0 {
		t.Fatalf("after Escape focus=%q calls=%v", h.Focused(), *calls)
	}

	for _, key := range []string{"f10", "alt", "enter"} {
		must(t, h.Press("f10"))
		must(t, h.Press("down"))
		must(t, h.Press("right"))
		checkSub(true)
		h.do(func() {
			// There is no frame between moving the highlight and closing.
			h.w.key(platform.KeyEvent{Down: true, Key: "end"})
			if !h.w.key(platform.KeyEvent{Down: true, Key: key}) {
				t.Errorf("%s was not consumed", key)
			}
		})
		checkMenuBarTitle(t, h, menuBarTestFirst, "File", false)
		h.do(func() {
			if h.w.focus != menuBarTestFocus || !h.w.focusVisible || h.w.menuBarFocus != nil {
				t.Errorf("after %s, focus=%q visible=%v menu mode=%v", key, h.w.focus, h.w.focusVisible, h.w.menuBarFocus != nil)
			}
		})
	}
	if !slices.Equal(*calls, []string{menuBarTestFocus}) {
		t.Fatalf("submenu dispatches = %v", *calls)
	}
	must(t, h.Press("f10"))
	must(t, h.Press("down"))
	must(t, h.Press("right"))
	checkSub(true)
	setMenuBarTestMenus(t, h, Menu{Title: "Updated"})
	checkMenuBarTitle(t, h, menuBarTestFirst, "Updated", false)
	if h.Focused() != menuBarTestFocus || h.Find(sub) != nil {
		t.Fatalf("SetMenus left old menu or focus %q", h.Focused())
	}
	noErrors(t, h)
}

func TestMenuBarSubmenuPointer(t *testing.T) {
	h, calls := newMenuBarTestWithOptions(t, true)
	popup := menuBarTestFirst + "/menu"
	parent := popup + "/more"
	must(t, h.Click(menuBarTestFirst))
	must(t, h.Hover(parent))
	if h.Find(parent+"/menu") != nil {
		t.Fatal("hover opened submenu before open delay")
	}
	h.Advance(menuSubOpenDelay)
	if h.Find(parent+"/menu") == nil {
		t.Fatal("hover did not open submenu")
	}
	must(t, h.Press("escape"))
	if h.Find(parent+"/menu") != nil {
		t.Fatal("Escape reopened submenu under a resting pointer")
	}
	must(t, h.Click(parent))
	if h.Find(parent+"/menu") == nil {
		t.Fatal("click did not open submenu")
	}
	for _, id := range []string{parent + "/menu/item1", popup + "/item3", popup + "/item4"} {
		if n := h.Find(id); n == nil || !n.Disabled {
			t.Fatalf("disabled item %q: %+v", id, n)
		}
		must(t, h.Click(id))
		if h.Find(id+"/menu") != nil {
			t.Errorf("disabled item %q opened a submenu", id)
		}
	}
	if len(*calls) != 0 {
		t.Fatalf("disabled items dispatched %v", *calls)
	}
	must(t, h.Hover(parent))
	h.Advance(menuSubOpenDelay)
	must(t, h.Hover(parent+"/menu/inspect"))
	defaultParent := popup + "/item5"
	must(t, h.Hover(defaultParent))
	must(t, h.Press("right"))
	if got := highlighted(h, defaultParent+"/menu"); got != defaultParent+"/menu/item0" {
		t.Fatalf("Right after hovering a different parent highlighted %q", got)
	}
	must(t, h.Click(parent))
	must(t, h.Click(parent+"/menu/inspect"))
	checkMenuBarTitle(t, h, menuBarTestFirst, "File", false)
	if !slices.Equal(*calls, []string{menuBarTestFocus}) || h.Focused() != menuBarTestFocus {
		t.Fatalf("selection: calls=%v focus=%q", *calls, h.Focused())
	}
	noErrors(t, h)
}

func TestMenuBarAgent(t *testing.T) {
	h, calls := newMenuBarTest(t)
	interact := hello(t, h, agent.CapInteract)
	must(t, act(t, h, interact, menuBarTestFirst, agent.OpActivate))
	checkMenuBarTitle(t, h, menuBarTestFirst, "File", true)
	popup := menuBarTestFirst + "/menu"
	openID, parent := popup+"/item0", popup+"/more"
	child := parent + "/menu/inspect"
	if n := h.Find(popup); len(n.Children) != 5 || n.Children[0].ID != openID || n.Children[0].Label != "Open" || n.Children[1].ID != parent {
		t.Fatalf("menu children (separator has no semantic item): %+v", n.Children)
	}
	keys, err := ParseKeystroke("mod-o")
	must(t, err)
	keyLabel := h.app.KeystrokeLabel(keys)
	if n := presentedNode(h, openID); !slices.ContainsFunc(n.children, func(c *node) bool { return c.text == keyLabel }) {
		t.Fatalf("%q is missing shortcut label %q", openID, keyLabel)
	}
	defaultParent := popup + "/item5"
	must(t, act(t, h, interact, defaultParent, agent.OpActivate))
	if n := h.Find(defaultParent + "/menu/item0"); n == nil || n.Label != "Default child" {
		t.Fatalf("default IDs: %+v", n)
	}
	must(t, act(t, h, interact, parent, agent.OpActivate))
	if n := h.Find(parent); n == nil || n.Expanded == nil || !*n.Expanded {
		t.Fatalf("submenu parent: %+v", n)
	}
	if n := h.Find(child); n == nil || n.Role != string(RoleMenuItemCheckbox) || n.Checked == nil || !*n.Checked {
		t.Fatalf("checked submenu item: %+v", n)
	}
	if err := act(t, h, interact, child, agent.OpToggle); err == nil || !strings.Contains(err.Error(), "mutate") {
		t.Fatalf("Interact toggling a Mutate item: %v", err)
	}

	// The menu bar's own window dispatches, even while another is active.
	h.Run(func(a *App) {
		a.OpenWindow(WindowOptions{}, newView(func(*Cx) Element {
			return Div().ID("active").Focusable().On(menuBarTestChoose.Handle(func(cx *Cx) error {
				*calls = append(*calls, "other window")
				return nil
			}))
		})).Activate()
	})
	h.Windows()[1].Focus("active")
	mutate := hello(t, h, agent.CapMutate)
	must(t, act(t, h, mutate, child, agent.OpToggle))
	checkMenuBarTitle(t, h, menuBarTestFirst, "File", false)
	if !slices.Equal(*calls, []string{menuBarTestFocus}) || h.Focused() != menuBarTestFocus {
		t.Fatalf("action log=%v focus=%q", *calls, h.Focused())
	}
	noErrors(t, h)
}

func TestMenuBarPrivateSecureEditRoles(t *testing.T) {
	private, password := "private", "password"
	protect := false
	v := newView(func(*Cx) Element {
		field := TextField("public", "public").OnChange(func(*Cx, string) {})
		if protect {
			field.Private()
		}
		return Div().ID("root").Column().Child(
			MenuBar(),
			Div().ID("wrap").Private().Child(Text("secret").ID("text").Selectable()),
			TextField("private", private).Private().OnChange(func(_ *Cx, s string) { private = s }),
			TextField("password", password).Secure().OnChange(func(_ *Cx, s string) { password = s }),
			field,
		)
	})
	h := headless(t, v)
	h.Run(func(a *App) { a.SetAgentCapability(Sensitive) })
	items := []MenuItem{
		{ID: "selectAll", Role: MenuItemRoleSelectAll},
		{ID: "copy", Role: MenuItemRoleCopy},
		{ID: "cut", Role: MenuItemRoleCut},
		{ID: "paste", Role: MenuItemRolePaste},
		{ID: "undo", Role: MenuItemRoleUndo},
		{ID: "redo", Role: MenuItemRoleRedo},
	}
	setMenuBarTestMenus(t, h, Menu{Role: MenuRoleEdit, Items: items})
	low, high := hello(t, h, agent.CapMutate), hello(t, h, agent.CapSensitive)
	open := func() { must(t, act(t, h, low, menuBarTestFirst, agent.OpActivate)) }
	const popup = menuBarTestFirst + "/menu"
	for _, id := range []string{"root/wrap/text", "root/private", "root/password"} {
		h.Focus(id)
		must(t, h.Press("mod-a"))
		must(t, h.SetClipboardData(TextPackage("sentinel")))
		open()
		for _, it := range items {
			err := act(t, h, low, popup+"/"+it.ID, agent.OpActivate)
			if agent.ErrorCode(err) != agent.ErrDenied || h.Focused() != popup || h.Find(popup) == nil ||
				h.Clipboard() != "sentinel" || private != "private" || password != "password" {
				t.Fatalf("%s %s: err=%v focus=%q clipboard=%q", id, it.ID, err, h.Focused(), h.Clipboard())
			}
		}
		must(t, act(t, h, high, popup+"/selectAll", agent.OpActivate))
		if h.Focused() != id || h.Find(popup) != nil {
			t.Fatalf("lost return focus for %s: %s", id, h.Focused())
		}
	}
	h.Focus("root/public")
	for _, op := range []string{"selectAll", "copy"} {
		open()
		must(t, act(t, h, low, popup+"/"+op, agent.OpActivate))
	}
	if h.Clipboard() != "public" {
		t.Fatalf("public copy: %q", h.Clipboard())
	}
	// The same saved focus ID can acquire protection while the menu is open.
	open()
	update(h, v, func() { protect = true })
	agentCode(t, act(t, h, low, popup+"/copy", agent.OpActivate), agent.ErrDenied)
	if h.Focused() != popup {
		t.Fatal("denial dismissed the menu")
	}
	noErrors(t, h)
}

func TestMenuBarDeeperItemIsLeaf(t *testing.T) {
	h, calls := newMenuBarTest(t)
	items := []MenuItem{{Title: "Item", Keys: "f6", Action: menuBarTestChoose, Items: []MenuItem{{Title: "Ignored"}}}}
	for d := maxMenuDepth - 2; d >= 0; d-- {
		items = []MenuItem{{Title: "Level", Items: items}}
	}
	var err error
	h.Run(func(app *App) {
		err = app.SetMenus(Menu{Title: "File", Items: items})
	})
	if err == nil || !strings.Contains(err.Error(), "maximum depth") {
		t.Fatalf("SetMenus error = %v, want maximum depth error", err)
	}
	must(t, h.Press("f6"))
	must(t, h.Press("f10"))
	child := menuBarTestFirst + "/menu"
	for range maxMenuDepth - 1 {
		must(t, h.Press("right"))
		child += "/item0/menu"
	}
	child += "/item0"
	if n := h.Find(child); n == nil || n.Expanded != nil {
		t.Fatalf("item beyond maxMenuDepth was not displayed as a leaf: %+v", n)
	}
	must(t, h.Press("enter"))
	if !slices.Equal(*calls, []string{menuBarTestFocus, menuBarTestFocus}) {
		t.Errorf("leaf shortcut and selection dispatched %v", *calls)
	}
}

func TestMenuBarSubscriptions(t *testing.T) {
	show := true
	bar := newView(func(*Cx) Element {
		if show {
			return Div().ID("host").Child(MenuBar())
		}
		return Text("Hidden")
	})
	other := newView(func(*Cx) Element { return Text("Other") })
	root := newView(func(*Cx) Element { return Div().Column().Child(Embed(bar), Embed(other)) })
	h := NewHeadless(root, HeadlessOptions{verifyIncremental: true})
	defer h.Close()
	h.Run(func(a *App) {
		a.OpenWindow(WindowOptions{}, root)
		a.OpenWindow(WindowOptions{}, other)
	})
	windows := h.Windows()
	before := []int{h.Renders(), windows[1].Renders(), windows[2].Renders()}
	for _, title := range []string{"File", "Updated"} {
		setMenuBarTestMenus(t, h, Menu{Title: title})
		for i, w := range windows {
			if i < 2 {
				before[i]++
				checkMenuBarTitle(t, w, menuBarTestFirst, title, false)
			}
			if n := w.Renders(); n != before[i] {
				t.Fatalf("window %d rendered %d views, want %d", i, n, before[i])
			}
		}
	}
	h.do(func() {
		show = false
		for _, w := range windows[:2] {
			w.w.invalidate(bar)
		}
	})
	for i, w := range windows {
		before[i] = w.Renders()
	}
	setMenuBarTestMenus(t, h, Menu{Title: "Again"})
	for i, w := range windows {
		if n := w.Renders(); n != before[i] || w.Find("menubar") != nil {
			t.Fatalf("window %d renders=%d (was %d), menubar=%+v", i, n, before[i], w.Find("menubar"))
		}
	}
	noErrors(t, h)
}

type menuBarNativeWindow struct{ fakeWindow }

func (*menuBarNativeWindow) HasNativeMenuBar() bool { return true }

var _ platform.NativeMenuBarWindow = (*menuBarNativeWindow)(nil)

func TestMenuBarZeroWidth(t *testing.T) {
	root := newView(func(*Cx) Element {
		return Div().ID("row").Row().Gap(8).Child(MenuBar(), Text("Content").ID("label"))
	})
	h := NewHeadless(root, HeadlessOptions{verifyIncremental: true})
	defer h.Close()
	check := func(wantX float32, shown bool) {
		t.Helper()
		if n := h.Find("row/label"); n == nil || (wantX == 0 && n.Bounds[0] != 0) ||
			(wantX > 0 && n.Bounds[0] < wantX) {
			t.Fatalf("label x (menu shown=%v): %+v", shown, n)
		}
		if n := h.Find("menubar"); (n != nil) != shown {
			t.Fatalf("semantic menu bar (shown=%v): %+v", shown, n)
		}
	}
	check(0, false)
	setMenuBarTestMenus(t, h, Menu{Title: "File"})
	check(8, true)
	setMenuBarTestMenus(t, h)
	check(0, false)

	h.do(func() { h.w.plat = &menuBarNativeWindow{} })
	setMenuBarTestMenus(t, h, Menu{Title: "File"})
	check(0, false)
	must(t, h.Press("f10"))
	if h.Focused() != "" || h.Find(menuBarTestFirst+"/menu") != nil {
		t.Fatalf("F10 with a native menu bar: focus=%q", h.Focused())
	}
	noErrors(t, h)
}

func TestMenuBarDuplicate(t *testing.T) {
	duplicate := false
	bar := newView(func(*Cx) Element { return MenuBar() })
	root := newView(func(*Cx) Element {
		d := Div().Child(Embed(bar))
		if duplicate {
			d.Child(Div().ID("also").Child(MenuBar()))
		}
		return d
	})
	h := NewHeadless(root, HeadlessOptions{verifyIncremental: true})
	defer h.Close()
	setMenuBarTestMenus(t, h, Menu{Title: "File"})
	before := h.Rev()
	update(h, root, func() { duplicate = true })
	errs := h.Errors()
	if len(errs) != 1 || !strings.Contains(strings.ToLower(errs[0].Error()), "multiple menubar") {
		t.Fatalf("duplicate menu bars: %v", errs)
	}
	if h.Rev() != before {
		t.Fatal("duplicate MenuBar replaced the presented frame")
	}
	checkMenuBarTitle(t, h, menuBarTestFirst, "File", false)
}

func TestMenuBarClipsWithoutWrapping(t *testing.T) {
	width := float32(400)
	root := newView(func(*Cx) Element {
		return Div().Column().Child(Div().ID("header").Width(width).Row().Child(MenuBar()))
	})
	h := NewHeadless(root, HeadlessOptions{Width: 500, Height: 180, verifyIncremental: true})
	defer h.Close()
	setMenuBarTestMenus(t, h, Menu{Title: "File"}, Menu{Title: "A fairly long menu title"})
	wide := presentedNode(h, menuBarTestSecond).bounds
	update(h, root, func() { width = wide.X + wide.Width/2 })
	narrow := presentedNode(h, menuBarTestSecond)
	visible := narrow.bounds.Intersect(narrow.clip)
	if narrow.bounds.Height != wide.Height || visible.Width <= 0 || visible.Width >= wide.Width ||
		visible.X+visible.Width > width+1 {
		t.Fatalf("title wraps or overflows: wide=%+v, narrow=%+v, visible=%+v, available=%g", wide, narrow.bounds, visible, width)
	}
	noErrors(t, h)
}

func TestMenuBarTitleBarRegions(t *testing.T) {
	root := newView(func(*Cx) Element {
		return Div().ID("root").Column().Child(Div().Height(44).Row().AlignItems(Center).PaddingX(20).Child(MenuBar()))
	})
	h := NewHeadless(root, HeadlessOptions{Width: 410, Height: 250, TitleBar: TitleBarOverlay,
		TitleBarArea: TitleBarArea{Height: 44}, verifyIncremental: true})
	defer h.Close()
	setMenuBarTestMenus(t, h, Menu{Title: "File", Items: []MenuItem{
		{Title: "More", Items: []MenuItem{{Title: "Inspect"}}},
	}}, Menu{Title: "Edit"})
	h.do(func() {
		f := h.w.presented
		first, second := f.byID.get(menuBarTestFirst).bounds, f.byID.get(menuBarTestSecond).bounds
		edge := first.X + first.Width
		if edge >= second.X {
			t.Errorf("titles have no gap: %+v and %+v", first, second)
		}
		for _, tc := range []struct {
			p    Point
			want windowRegion
		}{
			{first.Center(), windowContent},
			{second.Center(), windowContent},
			{Point{(edge + second.X) / 2, first.Center().Y}, windowDrag},
			{Point{5, first.Center().Y}, windowDrag},
			{Point{395, first.Center().Y}, windowDrag},
		} {
			if got, _ := f.windowRegion(f.hitTest(tc.p), tc.p); got != tc.want {
				t.Errorf("region at %+v = %v, want %v", tc.p, got, tc.want)
			}
		}
	})
	must(t, h.Press("f10"))
	must(t, h.Press("right"))
	submenu := menuBarTestFirst + "/menu/item0/menu"
	if h.Find(submenu) == nil {
		t.Fatal("submenu did not open")
	}
	blank := Point{395, 22}
	h.do(func() {
		w, hnd := h.w, (*platformHandler)(h.w)
		if got := hnd.WindowRegionAt(blank.X, blank.Y); got != platform.WindowRegionClient {
			t.Errorf("with submenu open: WindowRegionAt = %v, want Client", got)
		}
		w.pointer(platform.PointerEvent{Phase: platform.PointerDown, X: blank.X, Y: blank.Y, Button: platform.PointerButtonPrimary, Clicks: 1})
		if got := hnd.WindowRegionAt(blank.X, blank.Y); got != platform.WindowRegionMove {
			t.Errorf("after dismissing press: WindowRegionAt = %v, want Move", got)
		}
		w.pointer(platform.PointerEvent{Phase: platform.PointerUp, X: blank.X, Y: blank.Y, Button: platform.PointerButtonPrimary, Clicks: 1})
	})
	checkMenuBarTitle(t, h, menuBarTestFirst, "File", false)
	if h.Find(submenu) != nil {
		t.Fatal("title bar press left orphan submenu")
	}
	noErrors(t, h)
}
