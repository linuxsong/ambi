package ui

import (
	"encoding/json"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/linuxsong/ambi/agent"
	"github.com/linuxsong/ambi/internal/platform"
)

var (
	menuTestCopy   = NewAction("menutest.copy", Interact)
	menuTestDelete = NewAction("menutest.delete", Mutate)
)

type menuView struct {
	log      []string
	wrap     bool
	modal    bool
	private  bool
	popup    bool // an app-built positioned popup inside "editor"
	sel      int
	name     string
	ctxCalls int
}

func (v *menuView) items(cx *Cx) []MenuItem {
	add := func(s string) func(cx *Cx) { return func(cx *Cx) { v.log = append(v.log, s) } }
	return []MenuItem{
		{Title: "Copy", Keys: "mod-c", Action: menuTestCopy},
		{Title: "Paste", Disabled: true, OnSelect: add("paste")},
		MenuSeparator,
		MenuCheckboxItem(v.wrap, MenuItem{Title: "Wrap", OnSelect: func(cx *Cx) { v.wrap = !v.wrap; v.log = append(v.log, "wrap") }}),
		{Title: "Share", Items: []MenuItem{
			{ID: "email", Title: "Email", OnSelect: add("email")},
			{ID: "link", Title: "Link", Disabled: true},
			{ID: "print", Title: "Print", OnSelect: add("print")},
		}},
		{ID: "delete", Title: "Delete", Action: menuTestDelete},
	}
}

func (v *menuView) Render(cx *Cx) Element {
	canvas := Div().ID("canvas").Height(100).Focusable().ContextMenu(v.items).
		OnContextMenu(func(cx *Cx, x, y float32) { v.ctxCalls++ }).Child(Text("canvas"))
	if v.private {
		canvas.Private()
	}
	editor := Div().ID("editor").Height(30).Focusable().Child(Text("editor"))
	if v.popup {
		editor.Child(Anchored(Div().ID("completions").Child(Text("completion"))).Position(20, 300).
			OnDismiss(func(cx *Cx) { v.popup = false }))
	}
	root := Div().Column().Gap(8).Padding(8).
		On(menuTestCopy.Handle(func(cx *Cx) error { v.log = append(v.log, "copy"); return nil })).
		On(menuTestDelete.Handle(func(cx *Cx) error { v.log = append(v.log, "delete"); return nil })).
		Child(canvas).
		Child(Button("more", "More").Menu(v.items(cx)...)).
		Child(Button("other", "Other").OnClick(func(cx *Cx) { v.log = append(v.log, "other") })).
		Child(SelectStrings("sel", []string{"a", "b"}).SelectedKey([]string{"a", "b"}[v.sel]).OnSelect(func(cx *Cx, _ string, item string) {
			if item == "b" {
				v.sel = 1
			} else {
				v.sel = 0
			}
		})).
		Child(TextField("name", v.name).OnChange(func(_ *Cx, s string) { v.name = s })).
		Child(editor)
	if v.modal {
		root.Child(Overlay("dlg").Child(Div().Column().Gap(8).Padding(16).Background(cx.Theme().Surface).
			Child(Button("dmenu", "Dialog menu").Menu(v.items(cx)...)).
			Child(Button("ok", "OK").OnClick(func(cx *Cx) { v.modal = false }))))
	}
	return root
}

func newMenuTest(t *testing.T) (*menuView, *Headless) {
	t.Helper()
	return newMenuTestWithClock(t, false)
}

func newMenuTestWithClock(t *testing.T, manualClock bool) (*menuView, *Headless) {
	t.Helper()
	v := &menuView{}
	h := NewHeadless(v, HeadlessOptions{Width: 600, Height: 500, ManualClock: manualClock})
	t.Cleanup(h.Close)
	return v, h
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// highlighted returns the ID of the selected (highlighted) item of a menu.
func highlighted(h *Headless, menu string) string {
	m := h.Find(menu)
	if m == nil {
		return "<closed>"
	}
	for _, c := range m.Children {
		if c.Selected {
			return c.ID
		}
	}
	return ""
}

func TestMenuOpenByRightClickAndChoose(t *testing.T) {
	v, h := newMenuTest(t)
	must(t, h.RightClick("canvas"))
	m := h.Find("canvas/menu")
	if m == nil || m.Role != string(RoleMenu) || h.Focused() != "canvas/menu" || v.ctxCalls != 1 {
		t.Fatalf("menu %+v focus %q ctx %d", m, h.Focused(), v.ctxCalls)
	}
	if highlighted(h, "canvas/menu") != "" {
		t.Fatal("a pointer-opened menu highlights nothing")
	}
	// Separators are not items; IDs default to item<index>.
	var ids []string
	for _, c := range m.Children {
		ids = append(ids, c.ID)
	}
	want := []string{"canvas/menu/item0", "canvas/menu/item1", "canvas/menu/item3", "canvas/menu/item4", "canvas/menu/delete"}
	if !slices.Equal(ids, want) {
		t.Fatalf("items %v", ids)
	}
	if n := h.Find("canvas/menu/item1"); !n.Disabled || n.Role != string(RoleMenuItem) || n.Label != "Paste" {
		t.Fatalf("paste %+v", n)
	}
	if n := h.Find("canvas/menu/item4"); n.Expanded == nil || *n.Expanded {
		t.Fatalf("share %+v", n)
	}
	// Clicking a disabled item does nothing.
	must(t, h.Click("canvas/menu/item1"))
	if len(v.log) != 0 || h.Find("canvas/menu") == nil {
		t.Fatalf("disabled item: log %v", v.log)
	}
	must(t, h.Click("canvas/menu/item0"))
	if !slices.Equal(v.log, []string{"copy"}) || h.Find("canvas/menu") != nil || h.Focused() != "canvas" {
		t.Fatalf("log %v focus %q", v.log, h.Focused())
	}
	// A checkbox item reports unchecked before toggling and checked after.
	must(t, h.RightClick("canvas"))
	if n := h.Find("canvas/menu/item3"); n.Role != string(RoleMenuItemCheckbox) || n.Checked == nil || *n.Checked {
		t.Fatalf("unchecked wrap %+v", n)
	}
	must(t, h.Click("canvas/menu/item3"))
	must(t, h.RightClick("canvas"))
	if n := h.Find("canvas/menu/item3"); n.Role != string(RoleMenuItemCheckbox) || n.Checked == nil || !*n.Checked {
		t.Fatalf("wrap %+v", n)
	}
	if n := h.Find("canvas/menu/item0"); n.Checked != nil {
		t.Fatal("ordinary items report no checked state")
	}
	// Hovering a submenu item opens the submenu after the open delay; choosing in it closes all.
	hm := NewHeadless(v, HeadlessOptions{Width: 600, Height: 500, ManualClock: true})
	defer hm.Close()
	must(t, hm.RightClick("canvas"))
	must(t, hm.Hover("canvas/menu/item4"))
	if hm.Find("canvas/menu/item4/menu") != nil {
		t.Fatal("hover opened submenu before delay")
	}
	hm.Advance(menuSubOpenDelay)
	must(t, hm.Click("canvas/menu/item4/menu/print"))
	if !slices.Equal(v.log, []string{"copy", "wrap", "print"}) || hm.Find("canvas/menu") != nil {
		t.Fatalf("log %v", v.log)
	}
}

func TestMenuEscapeAfterHoverSubmenu(t *testing.T) {
	_, h := newMenuTestWithClock(t, true)
	h.Focus("canvas")
	must(t, h.RightClick("canvas"))
	const parent = "canvas/menu/item4"
	for i := range 2 {
		if i > 0 {
			must(t, h.Hover("canvas/menu/item0"))
		}
		must(t, h.Hover(parent))
		h.Advance(menuSubOpenDelay)
		if h.Find(parent+"/menu") == nil {
			t.Fatalf("hover %d did not open the submenu", i+1)
		}
		must(t, h.Press("escape"))
		if h.Find(parent+"/menu") != nil || h.Find("canvas/menu") == nil || h.Focused() != "canvas/menu" {
			t.Fatal("Escape should close only the submenu under a resting pointer")
		}
	}
	must(t, h.Press("escape"))
	if h.Find("canvas/menu") != nil || h.Focused() != "canvas" {
		t.Fatalf("second Escape: focus %q, want canvas", h.Focused())
	}
	noErrors(t, h)
}

func TestMenuKeyboard(t *testing.T) {
	v, h := newMenuTest(t)
	h.Focus("canvas")
	must(t, h.Press("shift-f10"))
	if got := highlighted(h, "canvas/menu"); got != "canvas/menu/item0" || h.Focused() != "canvas/menu" {
		t.Fatalf("keyboard open: highlighted %q focus %q", got, h.Focused())
	}
	steps := []struct{ key, want string }{
		{"down", "canvas/menu/item3"}, // skips the disabled item and the separator
		{"down", "canvas/menu/item4"},
		{"down", "canvas/menu/delete"},
		{"down", "canvas/menu/item0"}, // wraps
		{"up", "canvas/menu/delete"},
		{"home", "canvas/menu/item0"},
		{"end", "canvas/menu/delete"},
		{"w", "canvas/menu/item3"}, // type-ahead
	}
	for _, s := range steps {
		must(t, h.Press(s.key))
		if got := highlighted(h, "canvas/menu"); got != s.want {
			t.Fatalf("after %s: %q, want %q", s.key, got, s.want)
		}
	}
	// Submenu: Right opens it on its first item, Down skips its disabled
	// item, Left closes it.
	must(t, h.Press("down"))
	must(t, h.Press("right"))
	if got := highlighted(h, "canvas/menu/item4/menu"); got != "canvas/menu/item4/menu/email" {
		t.Fatalf("submenu highlighted %q", got)
	}
	if n := h.Find("canvas/menu/item4"); n.Expanded == nil || !*n.Expanded {
		t.Fatal("share not expanded")
	}
	must(t, h.Press("down"))
	if got := highlighted(h, "canvas/menu/item4/menu"); got != "canvas/menu/item4/menu/print" {
		t.Fatalf("submenu highlighted %q", got)
	}
	must(t, h.Press("left"))
	if h.Find("canvas/menu/item4/menu") != nil || highlighted(h, "canvas/menu") != "canvas/menu/item4" {
		t.Fatal("left did not close the submenu")
	}
	// Escape closes the submenu first, then the menu.
	must(t, h.Press("enter"))
	if h.Find("canvas/menu/item4/menu/email") == nil {
		t.Fatal("enter did not open the submenu")
	}
	must(t, h.Press("escape"))
	if h.Find("canvas/menu/item4/menu") != nil || h.Find("canvas/menu") == nil {
		t.Fatal("escape: submenu first")
	}
	must(t, h.Press("escape"))
	if h.Find("canvas/menu") != nil || h.Focused() != "canvas" {
		t.Fatalf("escape: focus %q", h.Focused())
	}
	// Enter in the submenu chooses exactly once, closes everything and
	// returns focus.
	must(t, h.Press("menu"))
	for _, k := range []string{"end", "up", "right", "enter"} {
		must(t, h.Press(k))
	}
	if !slices.Equal(v.log, []string{"email"}) || h.Find("canvas/menu") != nil || h.Focused() != "canvas" {
		t.Fatalf("log %v focus %q", v.log, h.Focused())
	}
	// Space chooses an Action item; it is dispatched from the opener.
	must(t, h.Press("shift-f10"))
	must(t, h.Press("space"))
	if !slices.Equal(v.log, []string{"email", "copy"}) {
		t.Fatalf("log %v", v.log)
	}
	// Keys of the content behind an open menu do not run.
	h.Run(func(a *App) { a.BindKeys(Key("x", menuTestDelete)) })
	must(t, h.Press("shift-f10"))
	must(t, h.Press("x"))
	if len(v.log) != 2 || h.Find("canvas/menu") == nil {
		t.Fatalf("log %v", v.log)
	}
}

func TestContextMenuInvalidatedSubmenu(t *testing.T) {
	for _, change := range []string{"leaf", "empty", "disabled", "replaced", "removed"} {
		t.Run(change, func(t *testing.T) {
			chosen := false
			items := []MenuItem{
				{ID: "save", Title: "Save", OnSelect: func(*Cx) { chosen = true }},
				{ID: "more", Title: "More", Items: []MenuItem{{Title: "Child"}}},
			}
			v := newView(func(*Cx) Element {
				return Div().ID("row").Focusable().ContextMenu(func(*Cx) []MenuItem { return items })
			})
			h := headless(t, v)
			h.Focus("row")
			must(t, h.Press("menu"))
			must(t, h.Press("end"))
			must(t, h.Press("right"))
			if got := highlighted(h, "row/menu/more/menu"); got != "row/menu/more/menu/item0" {
				t.Fatalf("submenu highlighted %q", got)
			}
			update(h, v, func() {
				items = slices.Clone(items)
				switch change {
				case "leaf":
					items[1].Items = nil
				case "empty":
					items[1].Items = []MenuItem{}
				case "disabled":
					items[1].Disabled = true
				case "replaced":
					items[1].ID = "other"
				case "removed":
					items = items[:1]
				}
			})
			if h.Find("row/menu/more/menu") != nil || h.Find("row/menu/other/menu") != nil {
				t.Fatal("a stale submenu remained open")
			}
			must(t, h.Press("down"))
			if got := highlighted(h, "row/menu"); got != "row/menu/save" {
				t.Fatalf("parent menu highlighted %q", got)
			}
			must(t, h.Press("enter"))
			if !chosen || h.Find("row/menu") != nil || h.Focused() != "row" {
				t.Fatalf("chosen=%v focus=%q", chosen, h.Focused())
			}
			noErrors(t, h)
		})
	}
}

func TestMenuBarTypeaheadUsesDisplayedRoleTitle(t *testing.T) {
	h, _ := newMenuBarTest(t)
	h.Run(func(a *App) { a.SetStrings(Strings{Copy: "Kopieren"}) })
	setMenuBarTestMenus(t, h, Menu{Title: "Edit", Items: []MenuItem{
		{Title: "Open", Action: menuBarTestChoose},
		{ID: "copy", Role: MenuItemRoleCopy},
	}})
	must(t, h.Press("f10"))
	const popup = menuBarTestFirst + "/menu"
	if row := h.Find(popup + "/copy"); row == nil || row.Label != "Kopieren" {
		t.Fatalf("copy row = %+v", row)
	}
	must(t, h.Press("k"))
	if got := highlighted(h, popup); got != popup+"/copy" {
		t.Fatalf("type-ahead highlighted %q", got)
	}
	noErrors(t, h)
}

func TestMenuButton(t *testing.T) {
	v, h := newMenuTest(t)
	if n := h.Find("more"); n.Role != string(RoleButton) || n.Expanded == nil || *n.Expanded {
		t.Fatalf("more %+v", n)
	}
	must(t, h.Click("more"))
	if n := h.Find("more"); n.Expanded == nil || !*n.Expanded || h.Find("more/menu") == nil {
		t.Fatal("click did not open")
	}
	if b, m := h.Find("more").Bounds, h.Find("more/menu").Bounds; m[1] < b[1]+b[3] || m[2] < b[2] {
		t.Fatalf("menu %v not below and at least as wide as button %v", m, b)
	}
	p, err := h.center("more")
	must(t, err)
	for _, drag := range []bool{false, true} {
		h.PressAt(p.X, p.Y)
		if h.Find("more/menu") != nil {
			t.Fatal("the trigger press did not close the menu")
		}
		release := p
		if drag {
			release.X += 150
			h.MoveAt(release.X, release.Y)
		}
		h.ReleaseAt(release.X, release.Y)
		if h.Find("more/menu") != nil {
			t.Fatalf("release reopened the menu (drag=%v)", drag)
		}
		if !drag {
			must(t, h.Click("more"))
		}
	}
	// Keyboard: Down opens on the first item, Up on the last; Escape
	// returns focus to the button.
	h.Focus("more")
	must(t, h.Press("down"))
	if got := highlighted(h, "more/menu"); got != "more/menu/item0" {
		t.Fatalf("down: %q", got)
	}
	must(t, h.Press("escape"))
	if h.Focused() != "more" || h.Find("more/menu") != nil {
		t.Fatalf("focus %q", h.Focused())
	}
	must(t, h.Press("up"))
	if got := highlighted(h, "more/menu"); got != "more/menu/delete" {
		t.Fatalf("up: %q", got)
	}
	must(t, h.Press("enter"))
	if !slices.Equal(v.log, []string{"delete"}) || h.Focused() != "more" {
		t.Fatalf("log %v focus %q", v.log, h.Focused())
	}
	// Tab leaves the menu for the element after the button.
	must(t, h.Press("enter"))
	must(t, h.Press("tab"))
	if h.Find("more/menu") != nil || h.Focused() != "other" {
		t.Fatalf("tab: focus %q", h.Focused())
	}
	h.Focus("more")
	must(t, h.Press("enter"))
	h.Focus("more")
	must(t, h.Press("space"))
	if h.Find("more/menu") != nil {
		t.Fatal("keyboard activation on the open trigger did not close the menu")
	}
	c := h.Agent()
	_, err = c.Hello(agent.HelloParams{Capabilities: []string{agent.CapInteract}})
	must(t, err)
	for _, op := range []string{agent.OpExpand, agent.OpCollapse, agent.OpActivate, agent.OpActivate} {
		open := h.Find("more/menu") != nil
		must(t, act(t, h, c, "more", op))
		if (h.Find("more/menu") != nil) == open {
			t.Fatalf("Agent %s did not change open=%v", op, open)
		}
	}
}

func act(t *testing.T, h *Headless, c *agent.Client, target, op string) error {
	t.Helper()
	obs, err := c.Observe(agent.ObserveParams{})
	if err != nil {
		t.Fatal(err)
	}
	_, err = c.Act(agent.ActParams{Rev: obs.Rev, Target: target, Op: op})
	return err
}

func TestPopupMenuIgnoresRoles(t *testing.T) {
	var selected bool
	h := headless(t, newView(func(*Cx) Element {
		return Button("open", "Open").Menu(MenuItem{
			Title: "Settings…", Role: MenuItemRoleSettings, OnSelect: func(*Cx) { selected = true },
		})
	}))
	must(t, h.Click("open"))
	if item := h.Find("open/menu/item0"); item == nil || item.Label != "Settings…" {
		t.Fatalf("popup item = %+v", item)
	}
	must(t, h.Click("open/menu/item0"))
	if !selected {
		t.Error("popup did not dispatch its OnSelect")
	}
	noErrors(t, h)
}

func TestMenuAgent(t *testing.T) {
	v, h := newMenuTest(t)
	c := hello(t, h, agent.CapInteract)
	if n := h.Find("canvas"); !slices.Contains(n.Actions, agent.OpContextMenu) {
		t.Fatalf("canvas actions %v", n.Actions)
	}
	must(t, act(t, h, c, "canvas", agent.OpContextMenu))
	if highlighted(h, "canvas/menu") != "canvas/menu/item0" {
		t.Fatal("agent context_menu did not open at the first item")
	}
	// Interact may choose an Interact action, not a closure (Mutate) or a
	// Mutate action; opening a submenu needs only Interact.
	for _, id := range []string{"canvas/menu/item3", "canvas/menu/delete"} {
		if err := act(t, h, c, id, agent.OpActivate); err == nil || !strings.Contains(err.Error(), "mutate") {
			t.Fatalf("%s: %v", id, err)
		}
	}
	must(t, act(t, h, c, "canvas/menu/item4", agent.OpActivate))
	if h.Find("canvas/menu/item4/menu/email") == nil {
		t.Fatal("submenu not opened")
	}
	if err := act(t, h, c, "canvas/menu/item1", agent.OpActivate); err == nil {
		t.Fatal("disabled item activated")
	}
	must(t, act(t, h, c, "canvas/menu/item0", agent.OpActivate))
	if !slices.Equal(v.log, []string{"copy"}) || h.Find("canvas/menu") != nil {
		t.Fatalf("log %v", v.log)
	}
	// The menu button opens with Interact.
	must(t, act(t, h, c, "more", agent.OpActivate))
	if h.Find("more/menu") == nil {
		t.Fatal("agent did not open the menu button")
	}
	m := hello(t, h, agent.CapMutate)
	must(t, act(t, h, m, "more/menu/item3", agent.OpActivate))
	if !v.wrap || h.Find("more/menu") != nil {
		t.Fatal("mutate session could not choose a closure item")
	}
	must(t, act(t, h, m, "more", agent.OpActivate))
	must(t, act(t, h, m, "more/menu/item3", agent.OpToggle))
	must(t, act(t, h, m, "more", agent.OpActivate))
	must(t, act(t, h, m, "more/menu/delete", agent.OpActivate))
	if !slices.Equal(v.log, []string{"copy", "wrap", "wrap", "delete"}) || v.wrap {
		t.Fatalf("log %v wrap %v", v.log, v.wrap)
	}
}

func TestPopupDismissalOnNonPointerActivation(t *testing.T) {
	v, h := newMenuTest(t)
	c := hello(t, h, agent.CapMutate)
	open := func() {
		t.Helper()
		must(t, h.RightClick("canvas"))
		if h.Find("canvas/menu") == nil {
			t.Fatal("menu not open")
		}
	}
	closed := func(what string) {
		t.Helper()
		if h.Find("canvas/menu") != nil {
			t.Fatalf("%s left the menu open", what)
		}
	}
	// Agent activate outside.
	open()
	must(t, act(t, h, c, "other", agent.OpActivate))
	closed("agent activate")
	if !slices.Equal(v.log, []string{"other"}) {
		t.Fatalf("log %v", v.log)
	}
	// Agent focus and set_value outside.
	open()
	must(t, act(t, h, c, "name", agent.OpFocus))
	closed("agent focus")
	open()
	obs, _ := c.Observe(agent.ObserveParams{})
	val, _ := json.Marshal("Ada")
	if _, err := c.Act(agent.ActParams{Rev: obs.Rev, Target: "name", Op: agent.OpSetValue, Value: val}); err != nil {
		t.Fatal(err)
	}
	closed("agent set_value")
	// Agent invoke with an outside target; without a target nothing closes.
	open()
	if _, err := c.Invoke(agent.InvokeParams{Action: menuTestCopy.Name()}); err != nil {
		t.Fatal(err)
	}
	if h.Find("canvas/menu") == nil {
		t.Fatal("invoke without a target closed the menu")
	}
	if _, err := c.Invoke(agent.InvokeParams{Action: menuTestCopy.Name(), Target: "other"}); err != nil {
		t.Fatal(err)
	}
	closed("agent invoke")
	// Accessibility press.
	open()
	h.do(func() { (*platformHandler)(h.w).AXAction("other", "press") })
	closed("accessibility press")
	// cx.Focus / keyboard focus elsewhere.
	open()
	h.Focus("name")
	closed("focus")
	// Keyboard activation of a focused element outside a positioned popup.
	v.popup = true
	h.Focus("other")
	h.do(func() { h.w.invalidate(v) })
	if h.Find("editor/completions") == nil {
		t.Fatal("popup not shown")
	}
	must(t, h.Press("enter"))
	if v.popup {
		t.Fatal("enter on an outside button left the popup open")
	}
	// Opening a second menu closes the first: pointer, Agent, keyboard.
	must(t, h.Click("more"))
	open()
	if h.Find("more/menu") != nil {
		t.Fatal("right click left the other menu open")
	}
	must(t, act(t, h, c, "canvas", agent.OpContextMenu))
	if h.Find("more/menu") != nil || h.Find("canvas/menu") == nil {
		t.Fatal("agent context_menu")
	}
	must(t, act(t, h, c, "more", agent.OpActivate))
	if h.Find("canvas/menu") != nil || h.Find("more/menu") == nil {
		t.Fatal("agent activate menu button")
	}
	must(t, h.Press("escape"))
	// Select popovers close too; the anchor itself is not outside.
	must(t, h.Click("sel"))
	if h.Find("sel/options") == nil {
		t.Fatal("select not open")
	}
	must(t, act(t, h, c, "sel", agent.OpFocus))
	if h.Find("sel/options") == nil {
		t.Fatal("focusing the select closed its popover")
	}
	must(t, h.Press("tab"))
	if h.Find("sel/options") != nil {
		t.Fatal("tab out left the select open")
	}
	// A positioned popup stays open while focus moves onto (or stays on)
	// the element it was declared in, as an editor's completion list.
	v.popup = true
	h.do(func() { h.w.invalidate(v) })
	must(t, act(t, h, c, "editor", agent.OpFocus))
	if !v.popup {
		t.Fatal("focusing the popup's own element closed it")
	}
	must(t, h.Press("shift-tab"))
	if v.popup {
		t.Fatal("tab out left the popup open")
	}
	// Tooltips are unaffected (they have no OnDismiss); dismissal runs once.
	if errs := h.Errors(); len(errs) > 0 {
		t.Fatal(errs)
	}
}

func TestMenuDismissedOnce(t *testing.T) {
	calls := 0
	open := true
	v := &viewFunc{fn: func(cx *Cx) Element {
		d := Div().Column().Child(Button("a", "A").OnClick(func(cx *Cx) {}))
		if open {
			d.Child(Div().ID("x").Child(Anchored(Text("pop")).OnDismiss(func(cx *Cx) { calls++ })))
		}
		return d
	}}
	h := NewHeadless(v, HeadlessOptions{Width: 300, Height: 200})
	defer h.Close()
	h.do(func() {
		a := h.w.presented.byID.get("a")
		h.w.dismissFrom(a)
		h.w.dismissFrom(a)
		h.w.key(platform.KeyEvent{Down: true, Key: "escape"})
	})
	if calls != 1 {
		t.Fatalf("OnDismiss ran %d times before the next frame", calls)
	}
}

func TestMenuInModal(t *testing.T) {
	v, h := newMenuTest(t)
	v.modal = true
	h.do(func() { h.w.invalidate(v) })
	must(t, h.Click("dlg/dmenu"))
	if h.Find("dlg/dmenu/menu") == nil || h.Focused() != "dlg/dmenu/menu" {
		t.Fatalf("menu in modal: focus %q", h.Focused())
	}
	// Items are inside the modal scope: clickable and usable by Agents.
	c := hello(t, h, agent.CapMutate)
	must(t, act(t, h, c, "dlg/dmenu/menu/delete", agent.OpActivate))
	if !slices.Equal(v.log, []string{"delete"}) || h.Focused() != "dlg/dmenu" {
		t.Fatalf("log %v focus %q", v.log, h.Focused())
	}
	must(t, h.Press("down"))
	must(t, h.Press("escape"))
	if h.Find("dlg/dmenu/menu") != nil || h.Find("dlg") == nil || h.Focused() != "dlg/dmenu" {
		t.Fatalf("escape closed the dialog or lost focus (%q)", h.Focused())
	}
	// The content behind the dialog cannot open its menus.
	if err := act(t, h, c, "canvas", agent.OpContextMenu); err == nil {
		t.Fatal("context menu behind the modal")
	}
}

func TestMenuPrivate(t *testing.T) {
	v, h := newMenuTest(t)
	v.private = true
	h.do(func() { h.w.invalidate(v) })
	h.Run(func(a *App) { a.SetAgentCapability(Sensitive) })
	must(t, h.RightClick("canvas"))
	low := hello(t, h, agent.CapMutate)
	obs, err := low.Observe(agent.ObserveParams{Root: "canvas/menu/item0"})
	if err != nil {
		t.Fatal(err)
	}
	if n := obs.Tree; n.Label != "" || !n.Private || !slices.Contains(n.Actions, agent.OpActivate) {
		t.Fatalf("low session sees %+v", n)
	}
	high := hello(t, h, agent.CapSensitive)
	obs, _ = high.Observe(agent.ObserveParams{Root: "canvas/menu/item0"})
	if obs.Tree.Label != "Copy" {
		t.Fatalf("sensitive session sees %+v", obs.Tree)
	}
	// Still operable by the low session.
	must(t, act(t, h, low, "canvas/menu/item0", agent.OpActivate))
	if !slices.Equal(v.log, []string{"copy"}) {
		t.Fatalf("log %v", v.log)
	}
}

func TestMenuHoverAndKeyboardShareHighlight(t *testing.T) {
	_, h := newMenuTest(t)
	must(t, h.Click("more"))
	must(t, h.Hover("more/menu/item3"))
	if got := highlighted(h, "more/menu"); got != "more/menu/item3" {
		t.Fatalf("hover: %q", got)
	}
	// The keyboard moves on from the hovered item; the resting pointer does
	// not take the highlight back.
	must(t, h.Press("down"))
	if got := highlighted(h, "more/menu"); got != "more/menu/item4" {
		t.Fatalf("down after hover: %q", got)
	}
	must(t, h.Hover("more/menu/item0"))
	if got := highlighted(h, "more/menu"); got != "more/menu/item0" {
		t.Fatalf("hover again: %q", got)
	}
}

func TestKeyHint(t *testing.T) {
	want := map[string]string{"mod-shift-n": "Ctrl+Shift+N", "delete": "Delete", "alt-left": "Alt+Left", "f2": "F2"}
	if runtime.GOOS == "darwin" {
		want = map[string]string{"mod-shift-n": "⇧⌘N", "delete": "⌦", "alt-left": "⌥←", "f2": "F2"}
	}
	for k, w := range want {
		if got := keyHint(nil, k); got != w {
			t.Errorf("keyHint(%q) = %q, want %q", k, got, w)
		}
	}
}

func TestMenuFadesIn(t *testing.T) {
	v := &menuView{}
	h := NewHeadless(v, HeadlessOptions{Width: 600, Height: 500, ManualClock: true})
	defer h.Close()
	must(t, h.Click("more"))
	if h.Find("more/menu") == nil || !h.Animating() {
		t.Fatal("menu does not animate in")
	}
	h.Advance(200 * time.Millisecond)
	if h.Animating() {
		t.Fatal("still animating")
	}
	must(t, h.Press("escape"))
	h.Advance(200 * time.Millisecond)
	if h.Animating() || h.Find("more/menu") != nil {
		t.Fatal("menu did not close")
	}
}

func TestMenuPaddingClickDoesNothing(t *testing.T) {
	v, h := newMenuTest(t)
	must(t, h.Click("more"))
	m := h.Find("more/menu").Bounds
	h.ClickAt(m[0]+20, m[1]+2) // the menu's top padding: not the button behind the layer root
	if h.Find("more/menu") == nil || len(v.log) != 0 || h.Focused() != "more/menu" {
		t.Fatalf("padding click: log %v focus %q", v.log, h.Focused())
	}
}

// Context menus opened near the bottom of the window flip above the
// pointer and stay inside the window, also when right-clicking repeatedly
// in a scrolled variable-height list, inside the open menu, after a resize
// and while the menu animates in.
func TestContextMenuNearBottomStaysInWindow(t *testing.T) {
	type rec struct {
		key    string
		fields int
	}
	var recs []rec
	for i := range 30 {
		recs = append(recs, rec{"r" + strconv.Itoa(i), 2 + i%6})
	}
	fieldMenu := func(*Cx) []MenuItem {
		return []MenuItem{{ID: "copy", Title: "Copy value"}, {ID: "copyboth", Title: "Copy name: value"},
			MenuSeparator, {ID: "filter", Title: "Filter for value"}, {ID: "exclude", Title: "Filter out value"}}
	}
	v := newView(func(cx *Cx) Element {
		row := func(cx *Cx, r rec, i int) Element {
			e := Div().ID("entry").Column().Gap(4).Padding(6).Child(Text(r.key)).
				ContextMenu(func(*Cx) []MenuItem { return []MenuItem{{ID: "pin", Title: "Pin"}} })
			if i%3 != 1 {
				for j := range r.fields {
					e.Child(Div().ID("f" + strconv.Itoa(j)).Row().Gap(8).PaddingY(2).ContextMenu(fieldMenu).
						Child(Text("name").Width(150)).Child(Text("value").ID("value").Selectable().Grow(1)))
				}
			}
			return e
		}
		return Div().Column().Child(Div().Height(40)).
			Child(List("list", Slice(recs, func(r rec) string { return r.key }), row).EstimatedRowHeight(52).Focusable().Grow(1))
	})
	h := NewHeadless(v, HeadlessOptions{Width: 900, Height: 600, Scale: 2, ManualClock: true})
	defer h.Close()
	W, H := float32(900), float32(600)
	menus := func() []Rect {
		var rs []Rect
		h.do(func() {
			for _, c := range h.w.presented.root.children[1:] {
				if c.layer != nil && c.role == RoleMenu {
					r := c.bounds
					if fx, ok := h.w.presented.motion[c]; ok { // where it is painted while animating
						r.X, r.Y = r.X+fx.shift.X+fx.layout.X, r.Y+fx.shift.Y+fx.layout.Y
					}
					rs = append(rs, r)
				}
			}
		})
		return rs
	}
	rightClick := func(x, y float32) {
		for _, k := range []platform.PointerPhase{platform.PointerMove, platform.PointerDown, platform.PointerUp} {
			h.do(func() {
				h.w.pointer(platform.PointerEvent{Phase: k, X: x, Y: y, Clicks: 1, Button: platform.PointerButtonSecondary})
			})
		}
	}
	opened := 0
	for step := range 120 {
		switch step % 20 {
		case 5:
			must(t, h.Scroll("list", float32(90+step)))
		case 9:
			H = float32(480 + (step*13)%200)
			h.Resize(W, H, 2)
		}
		x, y := float32(60+(step*37)%700), H-2-float32(step%40)*4
		if ms := menus(); step%20 == 13 && len(ms) > 0 {
			x, y = ms[0].X+20, ms[0].Y+ms[0].Height-6 // inside the open menu
		}
		rightClick(x, y)
		ms := menus()
		if len(ms) > 0 {
			opened++
		}
		for frame := 0; frame < 10; frame++ {
			for _, m := range menus() {
				if m.Y < 0 || m.Y+m.Height > H+0.5 || m.X < 0 || m.X+m.Width > W+0.5 {
					t.Fatalf("step %d: menu %v opened at (%v, %v) is outside the %vx%v window", step, m, x, y, W, H)
				}
			}
			h.Advance(16 * time.Millisecond)
		}
		for _, m := range ms {
			if y+m.Height > H && y-m.Height >= 0 && m.Y+m.Height > y+0.5 {
				t.Fatalf("step %d: menu %v opened at y=%v did not flip above the pointer (window height %v)", step, m, y, H)
			}
		}
	}
	if opened < 100 {
		t.Fatalf("only %d of 120 right clicks opened a menu", opened)
	}
}

// visibleArea is a platform.VisibleArea for tests.
type visibleArea struct {
	r  Rect
	ok bool
}

func (v visibleArea) VisibleRect() (x, y, w, h float32, ok bool) {
	return v.r.X, v.r.Y, v.r.Width, v.r.Height, v.ok
}

// A window dragged partly off the screen: menus flip and stay in the part
// that is on screen.
func TestMenuPlacedInVisiblePartOfWindow(t *testing.T) {
	many := make([]MenuItem, 30)
	for i := range many {
		many[i] = MenuItem{Title: "Item " + strconv.Itoa(i)}
	}
	v := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().Width(900).Height(600).
			Child(Div().ID("area").Width(900).Height(560).ContextMenu(func(*Cx) []MenuItem { return many[:4] })).
			Child(Div().ID("long").Width(900).Height(40).ContextMenu(func(*Cx) []MenuItem { return many }))
	})
	open := func(t *testing.T, vis platform.VisibleArea, x, y float32) (Rect, *Headless) {
		t.Helper()
		h := NewHeadless(v, HeadlessOptions{Width: 900, Height: 600})
		t.Cleanup(h.Close)
		h.do(func() { h.w.visible = vis })
		for _, k := range []platform.PointerPhase{platform.PointerDown, platform.PointerUp} {
			h.do(func() {
				h.w.pointer(platform.PointerEvent{Phase: k, X: x, Y: y, Clicks: 1, Button: platform.PointerButtonSecondary})
			})
		}
		m := h.Find("root/area/menu")
		if m == nil {
			m = h.Find("root/long/menu")
		}
		if m == nil {
			t.Fatal("menu not open")
		}
		return Rect{m.Bounds[0], m.Bounds[1], m.Bounds[2], m.Bounds[3]}, h
	}
	inside := func(t *testing.T, m, r Rect) {
		t.Helper()
		if m.X < r.X || m.Y < r.Y || m.X+m.Width > r.X+r.Width+0.5 || m.Y+m.Height > r.Y+r.Height+0.5 {
			t.Fatalf("menu %v is not inside %v", m, r)
		}
	}
	vis := Rect{0, 0, 900, 400} // the bottom 200px are below the screen edge

	t.Run("context menu flips", func(t *testing.T) {
		m, _ := open(t, visibleArea{vis, true}, 300, 380)
		inside(t, m, vis)
		if m.Y+m.Height != 380 || m.X != 300 {
			t.Fatalf("menu %v does not end at the pointer (300, 380)", m)
		}
	})
	t.Run("unknown visible area", func(t *testing.T) {
		for _, va := range []platform.VisibleArea{nil, visibleArea{vis, false}, visibleArea{Rect{0, 700, 900, 100}, true}} {
			if m, _ := open(t, va, 300, 380); m.Y != 380 {
				t.Fatalf("%v: menu %v not below the pointer as without a visible area", va, m)
			}
		}
	})
	t.Run("left part off screen", func(t *testing.T) {
		r := Rect{120, 0, 780, 400}
		m, _ := open(t, visibleArea{r, true}, 40, 100)
		inside(t, m, r)
		if m.X != 120 || m.Y != 100 {
			t.Fatalf("menu %v", m)
		}
	})
	t.Run("long menu scrolls in the visible part", func(t *testing.T) {
		r := Rect{0, 0, 900, 300}
		m, _ := open(t, visibleArea{r, true}, 300, 580)
		inside(t, m, r)
		if m.Height != 300-16 {
			t.Fatalf("menu %v", m)
		}
	})
}

// A menu button near the bottom of the visible part opens its menu above.
func TestMenuButtonFlipsInVisiblePartOfWindow(t *testing.T) {
	v := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().Width(900).Height(600).
			Child(Div().Height(350)).
			Child(Button("more", "More").Menu(MenuItem{Title: "A"}, MenuItem{Title: "B"}, MenuItem{Title: "C"}))
	})
	for _, c := range []struct {
		vis   platform.VisibleArea
		above bool
	}{{visibleArea{Rect{0, 0, 900, 400}, true}, true}, {visibleArea{Rect{0, 0, 900, 400}, false}, false}, {nil, false}} {
		h := NewHeadless(v, HeadlessOptions{Width: 900, Height: 600})
		h.do(func() { h.w.visible = c.vis })
		must(t, h.Click("root/more"))
		b, m := h.Find("root/more").Bounds, h.Find("root/more/menu").Bounds
		if above := m[1]+m[3] <= b[1]; above != c.above {
			t.Fatalf("%v: menu %v, button %v: above=%v", c.vis, m, b, above)
		}
		if c.above && m[1] < 0 {
			t.Fatalf("menu %v above the window", m)
		}
		h.Close()
	}
}

// Text fields have a built-in menu (ADR-022 4.4), enabled as the shortcuts
// act. Its commands work on the selection the field had when it opened,
// and the field keeps its undo history across it.
func TestFieldContextMenu(t *testing.T) {
	name, pass, code := "hello world", "secret", "fixed"
	h := headless(t, newView(func(cx *Cx) Element {
		return Div().Column().Gap(8).Padding(10).
			Child(TextField("name", name).OnChange(func(_ *Cx, s string) { name = s }).Width(200)).
			Child(TextField("pass", pass).OnChange(func(_ *Cx, s string) { pass = s }).Secure().Width(200)).
			Child(TextField("code", code).OnChange(func(_ *Cx, s string) { code = s }).ReadOnly(true).Width(200))
	}))
	disabled := func(field string) []string {
		t.Helper()
		m := h.Find(field + "/menu")
		if m == nil {
			t.Fatalf("%s: no menu", field)
		}
		ids := []string{}
		for _, c := range m.Children {
			if c.Disabled {
				ids = append(ids, strings.TrimPrefix(c.ID, field+"/menu/"))
			}
		}
		return ids
	}
	if !slices.Contains(h.Find("name").Actions, agent.OpContextMenu) {
		t.Fatalf("text field actions %v", h.Find("name").Actions)
	}
	// A right click focuses the field, the caret where it was pressed
	// (after the text).
	must(t, h.RightClick("name"))
	if got := disabled("name"); !slices.Equal(got, []string{"cut", "copy"}) || h.Focused() != "name/menu" {
		t.Fatalf("disabled %v focus %q", got, h.Focused())
	}
	must(t, h.Click("name/menu/selectAll"))
	if c := caretOf(h, "name"); h.Focused() != "name" || c.anchor != 0 || c.caret != len(name) {
		t.Fatalf("select all: %+v focus %q", c, h.Focused())
	}
	must(t, h.RightClick("name"))
	if got := disabled("name"); len(got) != 0 {
		t.Fatalf("with a selection: disabled %v", got)
	}
	must(t, h.Click("name/menu/copy"))
	if c := caretOf(h, "name"); h.Clipboard() != "hello world" || c.anchor != 0 || c.caret != len(name) {
		t.Fatalf("copy: clipboard %q, selection %+v", h.Clipboard(), c)
	}
	must(t, h.RightClick("name"))
	must(t, h.Click("name/menu/cut"))
	if name != "" || h.Clipboard() != "hello world" {
		t.Fatalf("cut: %q, clipboard %q", name, h.Clipboard())
	}
	must(t, h.Press("shift-f10"))
	if got := disabled("name"); !slices.Equal(got, []string{"cut", "copy", "selectAll"}) {
		t.Fatalf("empty field: disabled %v", got)
	}
	must(t, h.Click("name/menu/paste"))
	if name != "hello world" {
		t.Fatalf("paste: %q", name)
	}
	must(t, h.Press("mod-z"))
	must(t, h.Press("mod-z"))
	if name != "hello world" || caretOf(h, "name").anchor != 0 {
		t.Fatalf("undo past paste and cut: %q %+v", name, caretOf(h, "name"))
	}

	// A password field never gives its text out; a read-only one never
	// takes text in.
	must(t, h.RightClick("pass"))
	must(t, h.Click("pass/menu/selectAll"))
	must(t, h.RightClick("pass"))
	if got := disabled("pass"); !slices.Equal(got, []string{"cut", "copy"}) {
		t.Fatalf("password field: disabled %v", got)
	}
	must(t, h.Click("pass/menu/copy"))
	if h.Clipboard() != "hello world" {
		t.Fatalf("password copied: %q", h.Clipboard())
	}
	must(t, h.Press("escape"))
	must(t, h.RightClick("code"))
	must(t, h.Click("code/menu/selectAll"))
	must(t, h.RightClick("code"))
	if got := disabled("code"); !slices.Equal(got, []string{"cut", "paste"}) {
		t.Fatalf("read-only field: disabled %v", got)
	}
	must(t, h.Click("code/menu/copy"))
	if h.Clipboard() != "fixed" || code != "fixed" {
		t.Fatalf("read-only copy: clipboard %q value %q", h.Clipboard(), code)
	}
	noErrors(t, h)
}

func TestPrivateSecureFieldMenuAgent(t *testing.T) {
	for _, tc := range []struct {
		name, initial string
		secure        bool
	}{
		{"private", "secret", false},
		{"secure", "password", true},
		{"emptySecure", "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			value := tc.initial
			h := headless(t, newView(func(*Cx) Element {
				field := TextField("field", value).Width(200).OnChange(func(_ *Cx, s string) { value = s })
				if tc.secure {
					return field.Secure()
				}
				return field.Private()
			}))
			h.Run(func(a *App) { a.SetAgentCapability(Sensitive) })
			low, high := hello(t, h, agent.CapMutate), hello(t, h, agent.CapSensitive)
			h.Focus("field")
			must(t, h.Press("mod-a"))
			must(t, h.SetClipboardData(TextPackage("clip")))
			open := func() { must(t, act(t, h, low, "field", agent.OpContextMenu)) }
			open()
			obs, err := low.Observe(agent.ObserveParams{Root: "field/menu"})
			must(t, err)
			for _, op := range []string{"cut", "copy", "paste", "selectAll"} {
				id := "field/menu/" + op
				disabled := tc.secure && (op == "cut" || op == "copy")
				if item := obs.Tree.Find(id); item == nil || item.Disabled != disabled {
					t.Fatalf("%s: unexpected menu state %+v", id, item)
				}
				if need := activateCap(presentedNode(h, id)); need != Sensitive {
					t.Fatalf("%s requires %v, want Sensitive", id, need)
				}
				want := agent.ErrDenied
				if disabled {
					// ADR-004 checks disabled items before their activation capability.
					want = agent.ErrDisabled
				}
				agentCode(t, act(t, h, low, id, agent.OpActivate), want)
				if h.Focused() != "field/menu" || value != tc.initial || h.Clipboard() != "clip" {
					t.Fatalf("%s changed focus, text or clipboard", op)
				}
			}
			if tc.secure {
				agentCode(t, act(t, h, high, "field/menu/copy", agent.OpActivate), agent.ErrDisabled)
			} else {
				must(t, act(t, h, high, "field/menu/copy", agent.OpActivate))
				if value != tc.initial || h.Clipboard() != tc.initial {
					t.Fatalf("copy: value=%q clipboard=%q", value, h.Clipboard())
				}
				open()
				must(t, act(t, h, high, "field/menu/cut", agent.OpActivate))
				if value != "" || h.Clipboard() != tc.initial {
					t.Fatalf("cut: value=%q clipboard=%q", value, h.Clipboard())
				}
				must(t, h.SetClipboardData(TextPackage("clip")))
				open()
			}
			must(t, act(t, h, high, "field/menu/paste", agent.OpActivate))
			if value != "clip" {
				t.Fatalf("paste: value=%q", value)
			}
			open()
			must(t, act(t, h, high, "field/menu/selectAll", agent.OpActivate))
			if _, caret, anchor := h.FieldText("field"); caret != len(value) || anchor != 0 {
				t.Fatalf("selectAll: caret=%d anchor=%d", caret, anchor)
			}
			must(t, h.SetClipboardData(TextPackage("user")))
			must(t, h.RightClick("field"))
			must(t, h.Click("field/menu/paste"))
			if value != "user" {
				t.Fatalf("interactive paste: value=%q", value)
			}
			noErrors(t, h)
		})
	}
}

// Opening a number field's menu does not commit its text: Paste into a
// cleared field replaces the old number instead of appending to it.
func TestNumberFieldMenuKeepsText(t *testing.T) {
	port, changes := 5.0, 0
	h := headless(t, newView(func(cx *Cx) Element {
		return Div().Column().Padding(10).Child(Button("other", "Other")).
			Child(NumberField("port", port).Width(200).
				OnChange(func(cx *Cx, v float64) { port = v; changes++ }))
	}))
	must(t, h.Click("port"))
	must(t, h.Press("mod-a"))
	must(t, h.Press("backspace"))
	h.do(func() { _ = h.app.WriteClipboard(TextPackage("12")) })
	must(t, h.RightClick("port"))
	if changes != 0 {
		t.Fatalf("menu opening committed: port %v", port)
	}
	must(t, h.Click("port/menu/paste"))
	must(t, h.Press("enter"))
	if port != 12 || changes != 1 {
		t.Fatalf("paste into a cleared field: port %v after %d changes", port, changes)
	}
	// Leaving through the menu still commits: the cleared text reverts.
	must(t, h.Press("mod-a"))
	must(t, h.Press("backspace"))
	must(t, h.RightClick("port"))
	must(t, h.Click("other"))
	if v := h.Find("port").Value; v != "12" || port != 12 || changes != 1 {
		t.Fatalf("blur from the menu: text %q port %v after %d changes", v, port, changes)
	}
	noErrors(t, h)
}
