package ui

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/linuxsong/ambi/internal/platform"
)

const menuBarID = "menubar"

type menuBarEl struct{}

func (menuBarEl) isElement() {}

// MenuBar shows the menus of App.SetMenus as a row of menu buttons in a
// window that uses an in-window menu bar, such as a Windows overlay window
// or one opened with WindowOptions.NoMenuBar. It takes no space when the
// window uses a native menu bar. F10 opens the first menu. On Windows a
// standalone Alt press focuses the first title. Press either again to
// leave menu mode and restore the previous focus.
func MenuBar() Element { return menuBarEl{} }

// menuBarFocus saves the focus for one visit to the menu bar. The focused
// ID identifies the current title, and its menuState owns the open popup.
type menuBarFocus struct {
	id      string
	visible bool
}

func (b *builder) buildMenuBar(parent *node, owner View, ts textStyle, disabled bool) *node {
	w := b.w
	if e := w.views[owner]; e != nil {
		e.windowDeps |= viewDepMenuBar
	}
	if b.skipDeps != nil {
		*b.skipDeps |= skipDepMenuBar
	}
	// The data comes from the application, and the ID is window-wide.
	// Kept views must not hide another placement, even when it is empty.
	b.noViewReuse()
	if b.menuBarSeen {
		if w.verifyIncremental {
			b.errorf("multiple %s elements in one window", menuBarID)
		}
		return nil
	}
	b.menuBarSeen = true
	if native, ok := w.plat.(platform.NativeMenuBarWindow); ok && native.HasNativeMenuBar() {
		return nil
	}
	menus := w.app.menus
	if len(menus) == 0 {
		return nil
	}

	th := b.th
	prevFixedTS := b.fixedTextScale
	b.fixedTextScale = ts.fixedTextScale
	ctrlH := th.ControlHeight * b.controlHeightScale(nil)
	bar := Div().ID(menuBarID).Role(RoleMenuBar).Row().AlignItems(Center).
		OverflowHidden().MinWidth(0).PaddingX(2).Gap(2).TextRole(TextRoleBody)
	shown := !disabled && (parent == nil || !parent.hidden)
	str := b.appStrings()
	for i, menu := range menus {
		id := "menu" + strconv.Itoa(i)
		full := joinID(menuBarID, id)
		st := b.state(full)
		if st.menu == nil {
			st.menu = newMenuState()
		}
		open := st.menu.open && shown
		titleText := menuTitleText(menu.Title, menu.Role, str)
		title := Div().ID(id).Role(RoleMenuItem).Label(titleText).Expanded(open).Focusable().
			Row().Shrink(0).AlignItems(Center).MinHeight(ctrlH).PaddingX(8).Radius(th.Radius).
			HoverStyle(func(s *Style) { s.Background(th.SurfaceHover) }).
			FocusStyle(func(s *Style) { s.Background(th.SurfaceHover) }).
			OnClick(func(cx *Cx) { cx.w.toggleMenuBarTitle(full) }).
			OnKeyDown(func(cx *Cx, e KeyEvent) bool { return cx.w.menuBarTitleKey(full, e) }).
			Child(Text(titleText).Shrink(0))
		title.selectRow = true // opening the menu only needs Interact
		if open {
			title.Background(th.SurfaceActive)
		}
		bar.Child(title)
	}
	n := b.buildDiv(bar, parent, owner, "", ts, disabled)
	b.fixedTextScale = prevFixedTS
	if n != nil && len(n.children) == len(menus) {
		for i, title := range n.children {
			title.menuOpener = menuOpenerBarTitle
			if title.expanded == 2 {
				b.addMenuLayer(title, b.state(title.id).menu, menus[i].Items)
			}
		}
	}
	return n
}

// menuBarItems snapshots the items used by SetMenus and MenuBar. It expands
// radio groups, removes popup-only callbacks and normalizes submenu depth and
// roles.
func menuBarItems(items []MenuItem, path string, depth int, seenRoles map[MenuItemRole]bool, report func(error)) []MenuItem {
	expanded := expandMenuItems(items, path, menuExpandBar, false, report)
	out := slices.Clone(expanded)
	for i := range out {
		it := &out[i]
		it.OnSelect = nil
		if it.Role != MenuItemRoleNone {
			role := it.Role.label()
			var reason string
			switch {
			case !it.Role.valid():
				reason = fmt.Sprintf("unknown menu role %d", it.Role)
			case depth > 0 || it.Separator || it.section || it.Items != nil || it.kind != menuItemNormal:
				reason = "menu role requires a direct ordinary leaf item of a top-level menu"
			case seenRoles[it.Role]:
				reason = "duplicate menu role " + role
			}
			if reason != "" {
				report(fmt.Errorf("ui: menu item %q: %s", path+" > "+it.Title, reason))
				it.Role = MenuItemRoleNone
			} else {
				seenRoles[it.Role] = true
			}
		}
		if it.Separator || it.section {
			it.Items = nil
			continue
		}
		if it.Items == nil {
			continue
		}
		itemPath := path + " > " + it.Title
		if depth+1 >= maxMenuDepth {
			if len(it.Items) == 0 {
				it.Disabled = true
			}
			report(fmt.Errorf("ui: menu item %q: submenu nesting exceeds maximum depth of %d", itemPath, maxMenuDepth))
			it.Items = nil
		} else {
			it.Keys, it.Action = "", nil
			it.Items = menuBarItems(it.Items, itemPath, depth+1, seenRoles, report)
			it.Disabled = it.Disabled || len(it.Items) == 0
		}
	}
	return out
}

func (w *windowRuntime) trackMenuBarFocus(old string, oldVisible bool, id string, nextFrame *frame) {
	if !strings.HasPrefix(id, menuBarID+"/") {
		if w.menuBarFocus != nil {
			// A focus change can overtake a popup before it is presented,
			// or move to a modal that just appeared.
			if st := w.states[strings.TrimSuffix(old, "/menu")]; st != nil && st.menu != nil {
				w.clearMenuPointerState(st.menu)
				st.menu.open = false
				st.menu.resetStack()
			}
			w.menuBarFocus = nil
		}
	} else if w.menuBarFocus == nil && nextFrame != nil {
		if n := nextFrame.byID.get(id); n != nil && n.menuOpener == menuOpenerBarTitle {
			w.menuBarFocus = &menuBarFocus{old, oldVisible}
		}
	}
}

func (w *windowRuntime) focusedMenuBarTitle() *node {
	if w.menuBarFocus != nil {
		f := w.presented
		n := f.byID.get(strings.TrimSuffix(w.focus, "/menu"))
		if n != nil && n.menuOpener == menuOpenerBarTitle && !n.disabled && !n.isHidden() && !f.blocked(n) {
			return n
		}
	}
	return nil
}

func (w *windowRuntime) focusBeforeMenuBar() *node {
	if back := w.menuBarFocus; back != nil {
		f := w.presented
		if n := f.byID.get(back.id); n != nil && n.focusable && !n.disabled && !n.isHidden() && !f.blocked(n) {
			return n
		}
	}
	return nil
}

func (w *windowRuntime) leaveMenuBar() bool {
	if back := w.menuBarFocus; back != nil {
		id := ""
		if n := w.focusBeforeMenuBar(); n != nil {
			id = n.id
		}
		if w.setFocus(id, false) {
			w.focusVisible = id != "" && back.visible
		}
		return true
	}
	return false
}

func (w *windowRuntime) toggleMenuBarTitle(id string) {
	if ms := w.states[id].menu; ms.open {
		w.closeMenu(ms, joinID(id, "menu"))
		w.leaveMenuBar()
		return
	}
	w.focusMenuBarTitle(w.presented.byID.get(id), true, false)
}

func (w *windowRuntime) focusMenuBarTitle(title *node, open, byKey bool) bool {
	if title == nil || title.menuOpener != menuOpenerBarTitle || title.disabled || title.isHidden() || w.presented.blocked(title) || w.composing {
		return false
	}
	ms := w.states[title.id].menu
	if current := w.focusedMenuBarTitle(); current != nil {
		if current == title && ms.open && open {
			return true
		}
		// The previous open may not have reached the presented frame yet.
		w.closeMenu(w.states[current.id].menu, joinID(current.id, "menu"))
	}
	w.dismissFrom(title)
	if !w.setFocus(title.id, byKey && !open) {
		return false
	}
	if open {
		w.openMenu(title.id, ms, nil, byKey)
	}
	return true
}

func (w *windowRuntime) toggleMenuBarFromKey(open bool) bool {
	if w.leaveMenuBar() {
		return true
	}
	bar := w.presented.byID.get(menuBarID)
	return bar != nil && len(bar.children) != 0 && w.focusMenuBarTitle(bar.children[0], open, true)
}

func (w *windowRuntime) escapeMenuBar() bool {
	if title := w.focusedMenuBarTitle(); title != nil {
		if ms := w.states[title.id].menu; ms.open {
			if ms.hasOpenSubmenu() {
				w.cancelMenuTimer(ms)
				ms.clearAim()
				ms.popDeepest()
				ms.keyAt = &Point{w.interact.pointerPos.X, w.interact.pointerPos.Y}
				w.markDirty()
			} else {
				w.closeMenu(ms, joinID(title.id, "menu"))
			}
			return true
		}
		return w.leaveMenuBar()
	}
	return false
}

func (w *windowRuntime) hoverMenuBar(f *frame, hit *node) {
	if current := w.focusedMenuBarTitle(); current != nil && w.states[current.id].menu.open {
		title := target(f, hit, func(n *node) bool { return n.menuOpener == menuOpenerBarTitle })
		if title != nil && title != current {
			w.focusMenuBarTitle(title, true, false)
		}
	}
}

func (w *windowRuntime) moveMenuBarTitle(id string, key KeyName, open bool) bool {
	f := w.presented
	title := f.byID.get(id)
	bar := f.parent(title)
	titles := bar.children
	i, step := slices.Index(titles, title), 1
	if bar.ts.layoutDirection.logicalHorizontalKey(key) == KeyLeft {
		step = -1
	}
	return w.focusMenuBarTitle(titles[(i+step+len(titles))%len(titles)], open, true)
}

func (w *windowRuntime) menuBarTitleKey(id string, e KeyEvent) bool {
	if e.Mods != 0 {
		return false
	}
	switch e.Key {
	case KeyLeft, KeyRight:
		return w.moveMenuBarTitle(id, e.Key, false)
	case KeyDown, KeyEnter, KeySpace:
		return w.focusMenuBarTitle(w.presented.byID.get(id), true, true)
	}
	return false
}
