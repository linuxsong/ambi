package ui

import (
	"strconv"
	"strings"
)

// Roles of menus and menu bars.
const (
	RoleMenu             Role = "menu"
	RoleMenuItem         Role = "menuitem"
	RoleMenuItemCheckbox Role = "menuitemcheckbox"
	RoleMenuItemRadio    Role = "menuitemradio"
	RoleMenuBar          Role = "menubar"
)

func isMenuItemRole(r Role) bool {
	return r == RoleMenuItem || r == RoleMenuItemCheckbox || r == RoleMenuItemRadio
}

// menuSpec is the popup menu of an element: built when it opens
// (ContextMenu, TextElement.Menu, a text field's built-in menu) or given at
// render (ButtonElement.Menu).
type menuSpec struct {
	items  func(cx *Cx) []MenuItem
	button []MenuItem
	field  bool // the text field's built-in context menu (fieldMenuItems)
	opener menuOpenerKind
}

// menuOpenerKind records the framework's menu routing for a built node.
type menuOpenerKind uint8

const (
	menuOpenerOrdinary menuOpenerKind = iota
	menuOpenerBarTitle
	menuOpenerTabList
	menuOpenerTab
	menuOpenerBlockedTab
	menuOpenerButton
)

func (n *node) allowsContextMenu() bool { return !n.disabled || n.menuOpener == menuOpenerTab }

func (n *node) hasContextMenu() bool {
	return n.onContextMenu != nil && n.allowsContextMenu()
}

// menuBarActionCall skips mounting MenuBar mirror actions on window frames.
type menuBarActionCall struct{ ActionCall }

// fieldMenu is the menu of every text field the ui edits.
var fieldMenu = &menuSpec{field: true}

// ContextMenu gives the element a popup menu, opened by a right click (at
// the pointer), Shift-F10 or the Menu key while it or a descendant has
// focus, and the Agent op context_menu (at the element). items runs while
// the menu is shown, so it can depend on the current state; the framework
// keeps the open state. An empty result consumes the request without showing a
// menu. Choosing an item closes the menu, returns focus to
// where it was, then runs the item's OnSelect or dispatches its Action from
// the element. An OnContextMenu of the same element runs first (for
// example to select the row). The element needs an ID; the menu's ID is
// "<element>/menu" and its items "<element>/menu/<item ID>".
//
//	ui.Div().ID("row").ContextMenu(func(cx *ui.Cx) []ui.MenuItem {
//		return []ui.MenuItem{
//			{Title: "Open", Action: Open.With(id)},
//			ui.MenuSeparator,
//			{Title: "Delete…", Keys: "mod-backspace", Action: AskDelete.With(id)},
//		}
//	})
func (d *DivElement) ContextMenu(items func(cx *Cx) []MenuItem) *DivElement {
	d.menu = &menuSpec{items: items}
	return d
}

// Menu turns the button into a menu button: activating it (click, Enter,
// Space, Down, an Agent with Interact) opens the items below it instead of
// running OnClick or Action. Pressing the button while its menu is open
// closes it immediately. Text buttons get a chevron. The menu's ID is
// "<button>/menu", as for ContextMenu.
//
//	ui.Button("more", "").Icon(ui.IconMore).Label("More").Menu(
//		ui.MenuItem{Title: "Rename", OnSelect: func(cx *ui.Cx) { v.renaming = true }},
//		ui.MenuCheckboxItem(v.pinned, ui.MenuItem{Title: "Pinned", OnSelect: func(cx *ui.Cx) { v.pinned = !v.pinned }}),
//	)
func (b *ButtonElement) Menu(items ...MenuItem) *ButtonElement {
	ex := b.ensureExtra()
	ex.menu = menuSpec{button: items, opener: menuOpenerButton}
	ex.hasMenu = true
	return b
}

// RowContextMenu gives every row a popup menu (see DivElement.ContextMenu), on
// each of its cells; Shift-F10 opens the selected row's. The menu of row
// key's cell col is "<table>/rows/<key>/<col>/menu".
func (t *TableElement[T]) RowContextMenu(fn func(cx *Cx, item T, index int) []MenuItem) *TableElement[T] {
	t.rowMenu = fn
	return t
}

// menuState is the open state of the popup menu of one element.
type menuState struct {
	open            bool
	at              *Point // window position (context menus)
	anchor          *Rect  // activated line in window coordinates (text menus)
	pick            int8   // at the next build highlight the first (1) or last (2) item
	active          int    // highlighted item (-1: none)
	sub             int    // item whose submenu is open (-1: none)
	subID           string // parent item ID at the time the submenu opened
	subActive       int    // highlighted submenu item
	inSub           bool   // the keyboard navigates the submenu
	byKey           bool   // driven by the keyboard: focus returns with a ring
	builtinText     bool   // lazily attached built-in selectable text menu
	toolbarOverflow bool   // lazily attached toolbar overflow menu
	// keyAt is the pointer position at the last key: the item under a
	// resting pointer does not take the highlight from the keyboard.
	keyAt    *Point
	returnTo string // focus when the menu closes
	opening  *menuFocus
}

// menuFocus is the focus to restore if a new context menu has no items.
type menuFocus struct {
	id      string
	visible bool
}

// newMenuState creates a closed menuState with empty selection and submenu indices.
func newMenuState() *menuState {
	return &menuState{active: -1, sub: -1}
}

// buildMenu wires the popup menu of node n (built from a Div with
// ContextMenu or a Button with Menu) and adds the menu layer while it is
// open.
func (b *builder) buildMenu(n *node, spec *menuSpec, owner View) bool {
	if n.id == "" {
		b.errorf("element with a menu under %q needs an ID (use .ID(...))", n.scope)
		return false
	}
	w := b.w
	st := w.state(n.id)
	openerID, menuID := n.id, joinID(n.id, "menu")
	if st.menu != nil && (st.menu.builtinText || st.menu.toolbarOverflow) {
		if st.menu.open {
			b.closeBuiltMenu(st.menu, menuID)
		} else if st.menu.builtinText {
			w.untrackBuiltinTextMenu(openerID)
		} else {
			w.untrackToolbarOverflowMenu(openerID)
		}
		st.menu = nil
	}
	if st.menu == nil {
		st.menu = newMenuState()
	}
	ms := st.menu
	n.menuOpener = spec.opener
	if spec.items != nil || spec.field {
		appMenu, field := n.onContextMenu, spec.field
		n.onContextMenu = func(cx *Cx, x, y float32) {
			if appMenu != nil {
				appMenu(cx, x, y)
			}
			if field {
				w.fieldMenuFocus(openerID, Point{x, y})
			} else if !w.focusIn(menuID) {
				ms.opening = &menuFocus{w.focus, w.focusVisible}
			}
			w.openMenu(openerID, ms, &Point{x, y}, w.menuByKey)
		}
	} else {
		// Opening a menu changes no data: Agents need Interact only.
		n.onClick, n.action, n.selectRow = func(cx *Cx) {
			if n.isBusy() {
				return
			}
			if ms.open {
				w.closeMenu(ms, menuID)
			} else {
				w.openMenu(openerID, ms, nil, false)
			}
		}, nil, true
		n.expanded = 1
		if ms.open && !n.isBusy() {
			n.expanded = 2
		}
		verticalToolbar := b.toolbarContext() == toolbarVertical
		n.onKeyDown = func(cx *Cx, e KeyEvent) bool {
			if n.isBusy() || ms.open || e.Mods != 0 {
				return false
			}
			switch e.Key {
			case "down":
				if verticalToolbar {
					return false
				}
				w.openMenu(openerID, ms, nil, true)
			case "enter", "space":
				w.openMenu(openerID, ms, nil, true)
			case "up":
				if verticalToolbar {
					return false
				}
				w.openMenu(openerID, ms, nil, true)
				ms.pick = 2
			default:
				return false
			}
			return true
		}
	}
	if !n.allowsContextMenu() || n.isHidden() || n.isBusy() {
		if n.menuOpener == menuOpenerTab || n.menuOpener == menuOpenerBlockedTab || (n.isBusy() && n.allowsContextMenu() && !n.isHidden()) {
			b.closeBuiltMenu(ms, menuID)
		} else {
			ms.open, ms.opening, ms.at, ms.anchor = false, nil, nil, nil
		}
	}
	if !n.hidden && len(spec.button) > 0 {
		b.mountMenuItems(spec.button)
	}
	if !ms.open {
		return true
	}
	items := spec.button
	switch {
	case spec.field:
		items = w.fieldMenuItems(n)
	case spec.items != nil:
		items = verifyValue(w, "menu:"+n.id, func() []MenuItem { return spec.items(b.buildNodeContext(n)) })
	}
	items = expandMenuItems(items, menuID, menuExpandPopup, true, func(err error) {
		b.f.reportErrs = append(b.f.reportErrs, err)
	})
	if spec.items != nil && len(items) == 0 {
		if before := ms.opening; before != nil && w.presented.byID.get(menuID) == nil {
			ms.returnTo, ms.byKey = before.id, before.visible
		}
		b.closeBuiltMenu(ms, menuID)
		return true
	}
	b.addMenuLayer(n, ms, items)
	return true
}

// Closing during the build may change focus styles of already-built nodes.
func (b *builder) closeBuiltMenu(ms *menuState, menuID string) {
	before := b.w.focus
	b.w.closeMenu(ms, menuID)
	b.focusMoved = b.focusMoved || b.w.focus != before
}

func (b *builder) addMenuLayer(n *node, ms *menuState, items []MenuItem) {
	b.deferFrameworkLayer(b.menuLayer(n, ms, items))
}

func (b *builder) menuLayer(n *node, ms *menuState, items []MenuItem) deferredLayer {
	openerID, menuID, bar := n.id, joinID(n.id, "menu"), n.menuOpener == menuOpenerBarTitle
	list := b.menuList(ms, menuID, items, false, bar)
	list.Focusable()
	list.onKeyDown = func(cx *Cx, e KeyEvent) bool {
		w := cx.w
		key := cx.LayoutDirection().logicalHorizontalKey(e.Key)
		if bar && e.Mods == 0 {
			switch key {
			case KeyF10, "alt":
				return false // let the window handle menu-bar entry keys
			case KeyLeft:
				if !ms.inSub {
					return w.moveMenuBarTitle(openerID, e.Key, true)
				}
			case KeyRight:
				if !ms.canOpenSubmenu(items) {
					return w.moveMenuBarTitle(openerID, e.Key, true)
				}
			}
		}
		e.Key = key
		return w.menuKey(ms, menuID, items, e, bar)
	}
	a := Anchored(list).OnDismiss(func(cx *Cx) { cx.w.closeMenu(ms, menuID) })
	a.popup = true
	switch {
	case n.kind == kindText && ms.anchor != nil:
		a.anchorRect, a.triggerID = ms.anchor, openerID
	case ms.at != nil:
		a.at, a.atContextMenu = ms.at, true
	default:
		a.MatchWidth()
		if !bar {
			a.triggerID = openerID
		}
	}
	return deferredLayer{el: a, anchor: n, owner: n.owner, scope: openerID, ts: n.ts, disabled: !n.allowsContextMenu()}
}

// menuItemID returns the element ID of items[i] relative to its menu.
// For an expanded radio group option it returns "<group ID>/<option ID>".
func menuItemID(items []MenuItem, i int) string {
	it := items[i]
	if it.radioGroup != nil {
		return joinID(it.radioGroupID, it.radioOptionID())
	}
	if it.ID != "" {
		return it.ID
	}
	if it.srcIndex > 0 {
		return "item" + strconv.Itoa(it.srcIndex-1)
	}
	return "item" + strconv.Itoa(i)
}

func choosable(it MenuItem) bool {
	return !it.Separator && !it.section && !it.Disabled && (it.Items == nil || len(it.Items) > 0)
}

// A dynamic menu can remove a submenu or replace its parent at the same index.
func (ms *menuState) validateSubmenu(items []MenuItem) {
	if i := ms.sub; i >= 0 && (i >= len(items) || !choosable(items[i]) || items[i].Items == nil ||
		ms.subID != "" && ms.subID != menuItemID(items, i)) {
		ms.sub, ms.subActive, ms.inSub = -1, -1, false
	}
}

// menuList returns the menu (or submenu) element with ID "menu" for items;
// full is its full ID.
func (b *builder) menuList(ms *menuState, full string, items []MenuItem, sub, bar bool) *DivElement {
	th, w := b.th, b.w
	active := &ms.active
	if sub {
		active = &ms.subActive
	} else {
		ms.validateSubmenu(items)
	}
	switch ms.pick {
	case 1:
		*active = menuStep(items, -1, 1)
	case 2:
		*active = menuStep(items, len(items), -1)
	}
	if !sub {
		ms.pick = 0
	}
	// The pointer highlights the item under it, once it moved after the
	// last key.
	hov := -1
	for i, it := range items {
		if !choosable(it) {
			continue
		}
		if w.isHovered(joinID(full, menuItemID(items, i))) {
			hov = i
		}
	}
	if hov >= 0 && (ms.keyAt == nil || *ms.keyAt != w.interact.pointerPos) {
		ms.keyAt = nil
		*active = hov
		if sub {
			ms.inSub = true
		} else if items[hov].Items != nil {
			if bar && ms.sub != hov {
				ms.subActive, ms.inSub = -1, false
			}
			ms.sub, ms.subID = hov, menuItemID(items, hov)
		} else {
			ms.sub, ms.inSub = -1, false
		}
	}

	checks := menuHasChecks(items)
	list := Div().ID("menu").Column().PaddingY(4).MinWidth(160).MaxHeight(max(80, b.layerBounds().Height-16)).OverflowYScroll().
		Background(th.Surface).Border(1, th.Border).Radius(th.Radius).Shadow(shadowMdPreset).TextColor(th.Text).TextRole(TextRoleBody).
		Role(RoleMenu)
	popupMotion(list, th)
	var curGroup *menuRadioGroup
	var groupDiv *DivElement
	flushGroup := func() {
		if groupDiv != nil {
			list.Child(groupDiv)
			curGroup, groupDiv = nil, nil
		}
	}
	for i, it := range items {
		if it.radioGroup != curGroup {
			flushGroup()
			curGroup, groupDiv = startMenuRadioGroup(it)
		}
		if it.Separator {
			list.Child(Div().Height(1).MarginY(4).Shrink(0).Background(th.Border))
			continue
		}
		row := b.menuRow(ms, full, items, i, active, checks, sub, bar)
		if groupDiv != nil {
			groupDiv.Child(row)
		} else {
			list.Child(row)
		}
	}
	flushGroup()
	return list
}

func menuHasChecks(items []MenuItem) bool {
	for i := range items {
		if items[i].kind == menuItemCheckbox || items[i].kind == menuItemRadio {
			return true
		}
	}
	return false
}

func startMenuRadioGroup(it MenuItem) (*menuRadioGroup, *DivElement) {
	if it.radioGroup == nil {
		return nil, nil
	}
	groupDiv := Div().ID(it.radioGroupID).Column().Shrink(0).Role(RoleGroup)
	ga := groupDiv.attrs()
	ga.hasSetCount, ga.setCount = true, it.radioCount
	return it.radioGroup, groupDiv
}

func (b *builder) menuCheckMark(it MenuItem) *DivElement {
	mark := Div().Width(14).Height(14).Shrink(0).AlignItems(Center).JustifyContent(Center)
	if !it.checked {
		return mark
	}
	switch it.kind {
	case menuItemCheckbox:
		mark.Child(Icon(IconCheck).FontSize(13))
	case menuItemRadio:
		dotColor := b.th.Text
		if it.Disabled {
			dotColor = b.th.TextMuted
		}
		mark.Child(Div().Size(6).Radius(pillRadius).Background(dotColor))
	case menuItemNormal, menuItemRadioGroup:
	}
	return mark
}

func (b *builder) menuRow(ms *menuState, full string, items []MenuItem, i int, active *int, checks, sub, bar bool) *DivElement {
	it := items[i]
	relID := menuItemID(items, i)
	rowID := relID
	if it.radioGroup != nil {
		rowID = it.radioOptionID()
	}
	role := menuItemRole(it.kind)
	title := it.Title
	if bar && !sub {
		title = menuItemTitleText(it.Title, it.Role, b.appStrings(), b.w.app.macAppName())
	}
	row := Div().ID(rowID).Row().AlignItems(Center).Gap(8).MinHeight(28).PaddingX(10).Shrink(0).
		Role(role).Label(title)
	if it.private {
		row.Private()
	}
	if choosable(it) {
		row.flags |= divHoverFullFrame
	}
	if it.busy {
		row.attrs().busy = true
	}
	if it.radioGroup != nil {
		ra := row.attrs()
		ra.hasSetIndex, ra.setIndex = true, it.radioIndex
	}
	if checks {
		row.Child(b.menuCheckMark(it))
	}
	row.Child(Text(title).Truncate().Grow(1))
	if it.kind == menuItemCheckbox || it.kind == menuItemRadio {
		row.checkState = 1
		if it.checked {
			row.checkState = 2
		}
	}
	if it.Items != nil && !sub {
		b.wireMenuRowSubmenu(row, ms, full, relID, it, i, bar)
	} else {
		b.wireMenuRowLeaf(row, it, sub, bar)
	}
	if !choosable(it) {
		row.Disabled(true).TextColor(b.th.TextMuted)
	} else if i == *active {
		row.Background(b.th.SurfaceHover).Selected(true) // the highlighted item, for Agents and tests
	}
	return row
}

func menuItemRole(kind menuItemKind) Role {
	switch kind {
	case menuItemCheckbox:
		return RoleMenuItemCheckbox
	case menuItemRadio:
		return RoleMenuItemRadio
	default:
		return RoleMenuItem
	}
}

func (b *builder) wireMenuRowSubmenu(row *DivElement, ms *menuState, full, relID string, it MenuItem, i int, bar bool) {
	row.Child(Icon(IconChevronForward).FontSize(12).TextColor(b.th.TextMuted).MarginStart(16))
	row.Expanded(ms.sub == i)
	row.selectRow = true // opening a submenu changes no data
	row.OnClick(func(cx *Cx) {
		// A menu bar click also opens a submenu already shown by hover.
		if ms.sub == i && !bar {
			ms.sub, ms.inSub = -1, false
		} else {
			ms.active, ms.sub, ms.inSub, ms.subActive = i, i, false, -1
			ms.subID = relID
		}
		cx.w.markDirty()
	})
	if ms.sub != i || it.Disabled {
		return
	}
	subList := b.menuList(ms, joinID(joinID(full, relID), "menu"), it.Items, true, bar)
	a := Anchored(subList).Beside().Gap(4).OnDismiss(func(cx *Cx) {
		ms.sub, ms.inSub = -1, false
		// Escape dismisses the layer before menuKey sees it.
		ms.keyAt = new(cx.w.interact.pointerPos)
		cx.w.markDirty()
	})
	a.popup = true
	row.Child(a)
}

func (b *builder) wireMenuRowLeaf(row *DivElement, it MenuItem, sub, bar bool) {
	if it.Keys != "" {
		row.Child(Text(keyHint(b.w.app, it.Keys)).TextColor(b.th.TextMuted).MarginStart(16).Shrink(0))
	}
	if it.OnSelect != nil {
		row.OnClick(it.OnSelect)
	}
	if it.Action != nil {
		act := it.Action
		if bar {
			act = menuBarActionCall{act}
		}
		row.Action(act)
	} else if bar && !sub && it.OnSelect == nil && it.Role.isEditRole() {
		row.Action(builtinTextMenuAction{role: it.Role, need: Mutate})
	}
}

// menuStep returns the next choosable item from i in direction dir
// (wrapping), or -1 when there is none.
func menuStep(items []MenuItem, i, dir int) int {
	n := len(items)
	for k := 1; k <= n; k++ {
		j := i + dir*k
		j = ((j % n) + n) % n
		if choosable(items[j]) {
			return j
		}
	}
	return -1
}

// openMenu opens the menu of the element openerID; at is the window
// position of a context menu (nil: below the element). The menu takes
// keyboard focus; byKey highlights the first item.
func (w *windowRuntime) openMenu(openerID string, ms *menuState, at *Point, byKey bool) {
	f := w.presented
	if f == nil {
		return
	}
	menuID := joinID(openerID, "menu")
	reopen := w.focusIn(menuID)
	opener := f.byID.get(openerID)
	// Other menus and popups close (D057).
	w.dismissFrom(opener)
	if !reopen {
		// Focus returns to the opener or its nearest focusable ancestor
		// (a list whose row was right-clicked), else where it was.
		ms.returnTo = w.focus
		for p := opener; p != nil && !f.blocked(p); p = f.parent(p) {
			if p.focusable && p.id != "" && !p.disabled {
				ms.returnTo = p.id
				break
			}
		}
	}
	ms.open, ms.at, ms.byKey = true, at, byKey
	if at != nil {
		ms.anchor = nil
	}
	ms.active, ms.sub, ms.subActive, ms.inSub, ms.keyAt, ms.pick = -1, -1, -1, false, nil, 0
	if byKey {
		ms.pick, ms.keyAt = 1, &Point{w.interact.pointerPos.X, w.interact.pointerPos.Y}
	}
	if w.composing {
		w.menuAfterIME = menuID
	} else {
		w.menuAfterIME = ""
		w.setFocus(menuID, false)
	}
	w.markDirty()
}

// A platform can send empty preedit followed by committed text. Keep the
// field focused through both events and use the next frame's live menu.
func (w *windowRuntime) commitMenuFocusAfterIME() {
	id := w.menuAfterIME
	st := w.states[strings.TrimSuffix(id, "/menu")]
	if st == nil || st.menu == nil || !st.menu.open || !w.focusTargetValid(id) || w.isModalBlocked() {
		w.menuAfterIME = ""
		return
	}
	if !w.composing {
		w.menuAfterIME = ""
		w.setFocus(id, false)
	}
}

// closeMenu closes a menu; if it has focus, focus returns to where it was
// before the menu opened.
func (w *windowRuntime) closeMenu(ms *menuState, menuID string) {
	if ms == nil {
		return
	}
	if w.menuAfterIME == menuID {
		w.menuAfterIME = ""
	}
	if ms.builtinText || ms.toolbarOverflow {
		openerID := strings.TrimSuffix(menuID, "/menu")
		if ms.builtinText {
			w.untrackBuiltinTextMenu(openerID)
		} else {
			w.untrackToolbarOverflowMenu(openerID)
		}
		if !ms.open {
			if st := w.states[openerID]; st != nil {
				if ms.toolbarOverflow {
					st.setOpen(false)
				}
				if st.menu == ms {
					st.menu = nil
				}
			}
			return
		}
	} else if !ms.open {
		return
	}
	ms.open, ms.sub, ms.inSub, ms.opening = false, -1, false, nil
	ms.at, ms.anchor = nil, nil
	if w.focusIn(menuID) {
		to := ms.returnTo
		if f := w.presented; f != nil {
			if n := f.byID.get(to); n == nil || !n.focusable || n.disabled || n.isHidden() || f.blocked(n) {
				to = ""
			}
		}
		w.setFocus(to, false)
		if w.focus == to {
			w.focusVisible = to != "" && ms.byKey
		}
	}
	if ms.builtinText || ms.toolbarOverflow {
		openerID := strings.TrimSuffix(menuID, "/menu")
		if st := w.states[openerID]; st != nil {
			if ms.toolbarOverflow {
				st.setOpen(false)
			}
			if st.menu == ms {
				st.menu = nil
			}
		}
	}
	w.markDirty()
}

func (w *windowRuntime) focusIn(id string) bool { return onOrIn(w.focus, id) }

// onOrIn reports whether full ID a is id or inside it.
func onOrIn(a, id string) bool { return a == id || strings.HasPrefix(a, id+"/") }

// menuItemChosen closes the menu containing item n (its whole menu, from a
// submenu too) and reports whether it came from the menu bar.
func (w *windowRuntime) menuItemChosen(n *node) bool {
	for f, p := w.presented, n; p != nil; p = f.parent(p) {
		if p.layer == nil {
			continue
		}
		opener := f.parent(p)
		if opener == nil || opener.id == "" {
			continue
		}
		if st := w.states[opener.id]; st != nil && st.menu != nil {
			if st.menu.open {
				w.closeMenu(st.menu, joinID(opener.id, "menu"))
				if opener.menuOpener == menuOpenerBarTitle {
					w.leaveMenuBar()
				}
				return opener.menuOpener == menuOpenerBarTitle
			}
			if opener.menuOpener == menuOpenerBarTitle {
				return true // a dismissed menu can still be on screen
			}
		}
	}
	return false
}

// canOpenSubmenu reports whether the highlighted item opens a submenu.
func (ms *menuState) canOpenSubmenu(items []MenuItem) bool {
	return !ms.inSub && ms.active >= 0 && ms.active < len(items) &&
		items[ms.active].Items != nil && choosable(items[ms.active])
}

// menuKey handles keys while the menu full has focus. Every key is
// consumed: shortcuts of the content behind an open menu do not run.
func (w *windowRuntime) menuKey(ms *menuState, full string, items []MenuItem, e KeyEvent, bar bool) bool {
	w.markDirty()
	ms.byKey = true
	ms.keyAt = &Point{w.interact.pointerPos.X, w.interact.pointerPos.Y}
	ms.validateSubmenu(items)
	list, cur, base := items, &ms.active, full
	if ms.inSub && ms.sub >= 0 && ms.sub < len(items) {
		list, cur, base = items[ms.sub].Items, &ms.subActive, joinID(joinID(full, menuItemID(items, ms.sub)), "menu")
	}
	if e.Key == "tab" && (e.Mods == 0 || e.Mods == ModShift) {
		// Leave the menu for the element after (before) its opener.
		w.closeMenu(ms, full)
		if bar {
			w.leaveMenuBar()
		}
		d := 1
		if e.Mods == ModShift {
			d = -1
		}
		for range 2 {
			w.moveFocus(d)
			if !w.focusIn(full) {
				break
			}
		}
		return true
	}
	if e.Mods&^ModShift != 0 || len(list) == 0 {
		return true
	}
	openSub := func() {
		if ms.canOpenSubmenu(items) {
			ms.sub, ms.inSub, ms.subActive = ms.active, true, menuStep(items[ms.active].Items, -1, 1)
			ms.subID = menuItemID(items, ms.active)
		}
	}
	moved := false
	switch e.Key {
	case "down", "up":
		d := 1
		if e.Key == "up" {
			d = -1
		}
		start := *cur
		if start < 0 && d < 0 {
			start = len(list)
		}
		*cur, moved = menuStep(list, start, d), true
	case "home":
		*cur, moved = menuStep(list, -1, 1), true
	case "end":
		*cur, moved = menuStep(list, len(list), -1), true
	case "right":
		openSub()
	case "left":
		if ms.inSub {
			ms.sub, ms.inSub = -1, false
		}
	case "enter", "space":
		if *cur < 0 || *cur >= len(list) {
			break
		}
		if list[*cur].Items != nil && !ms.inSub {
			openSub()
			break
		}
		if n := w.presented.byID.get(joinID(base, menuItemID(list, *cur))); n != nil && !n.disabled && n.activatable() {
			w.activate(n)
		}
	default:
		// Type-ahead: the next item starting with the letters typed.
		i, _ := w.typeahead(base, e, len(list), *cur, func(i int) string {
			if !choosable(list[i]) {
				return ""
			}
			if bar && list[i].Title == "" {
				// The presented row already has the localized role title.
				if row := w.presented.byID.get(joinID(base, menuItemID(list, i))); row != nil {
					return row.label
				}
			}
			return list[i].Title
		})
		if i >= 0 {
			*cur, moved = i, true
		}
	}
	if moved && !ms.inSub && ms.sub != *cur {
		ms.sub = -1
	}
	if moved && *cur >= 0 {
		// Another key can close the menu bar before its next frame.
		w.scrollAsk = append(w.scrollAsk, scrollRequest{id: joinID(base, menuItemID(list, *cur)), allowMissing: bar})
	}
	return true
}

// keyHint formats a menu item's keystroke for display (App.KeystrokeLabel),
// or shows it as written when it does not parse.
func keyHint(app *App, keys string) string {
	k, err := ParseKeystroke(keys)
	if err != nil {
		return keys
	}
	return app.KeystrokeLabel(k)
}

// clearMovedMenuKeyAt drops a menu's resting-pointer suppression once the pointer
// leaves the window or moves away from the coordinates recorded on the last key.
func (w *windowRuntime) clearMovedMenuKeyAt(f *frame, p Point, leftWindow bool) {
	clearAt := func(ms *menuState) {
		if ms != nil && ms.keyAt != nil && (leftWindow || *ms.keyAt != p) {
			ms.keyAt = nil
		}
	}
	clearOpener := func(openerID string) {
		if st := w.states[openerID]; st != nil {
			clearAt(st.menu)
		}
		if hs := w.hosts[openerID]; hs != nil && hs.ctxMenu != nil {
			clearAt(hs.ctxMenu.ms)
		}
	}
	for i := 1; i < len(f.root.children); i++ {
		if openerID, ok := strings.CutSuffix(f.root.children[i].id, "/menu"); ok {
			clearOpener(openerID)
		}
	}
	if openerID, ok := strings.CutSuffix(w.focus, "/menu"); ok {
		clearOpener(openerID)
	}
}
