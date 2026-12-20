package ui

import (
	"slices"
	"strings"

	"github.com/linuxsong/ambi/internal/platform"
)

// The built-in context menu of text fields (ADR-022 4.4): every field the
// ui edits (TextField, TextArea, Editor and the fields inside controls)
// has Cut, Copy, Paste and Select All, as native text fields do. Its ID
// is "<field>/menu", its items "<field>/menu/cut", "copy", "paste" and
// "selectAll". Labels come from App.Strings.

// fieldMenuItems returns the items of text field n's context menu, enabled
// as its shortcuts would act: a password field never gives its text out,
// a read-only one never takes text in.
func (w *windowRuntime) fieldMenuItems(n *node) []MenuItem {
	ed := w.fieldEdit(n)
	if ed == nil {
		return nil
	}
	s := w.app.resolvedStrings()
	sel, edit, secure := ed.hasSelection(), !n.tf.readOnly, n.tf.secure
	return []MenuItem{
		n.textMenuItem(MenuItemRoleCut, s.Cut, !sel || !edit || secure),
		n.textMenuItem(MenuItemRoleCopy, s.Copy, !sel || secure),
		n.textMenuItem(MenuItemRolePaste, s.Paste, !edit),
		MenuSeparator,
		// Selecting an empty password is harmless. Its menu must not reveal emptiness.
		n.textMenuItem(MenuItemRoleSelectAll, s.SelectAll, !secure && ed.text == ""),
	}
}

// fieldMenuFocus focuses text field id as its context menu opens, so the
// menu's commands act on it: a right click on another element's field
// puts the caret where it was pressed, as a left click would. A focused
// field keeps its caret and selection.
func (w *windowRuntime) fieldMenuFocus(id string, p Point) {
	f := w.presented
	if w.focus == id || f == nil {
		return
	}
	n := f.byID.get(id)
	if n == nil || n.disabled {
		return
	}
	w.leavePreedit(id)
	if !w.setFocus(id, false) {
		return
	}
	if !w.menuByKey {
		w.fieldPointer(n, p, false)
		w.requestAreaCaret(n, w.fieldEdit(n), 0)
	}
}

// fieldMenuCommand runs the command of a context menu item of text field
// id as its shortcut (mod-key) would, after focus came back to the field.
func (w *windowRuntime) fieldMenuCommand(id string, key KeyName) {
	if w.focus != id {
		return
	}
	if n := w.focusedTextNode(); n != nil && n.kind == kindTextField {
		w.bumpKillSeq()
		w.editMenuKey(n, KeyEvent{Key: key, Mods: modKey()})
	}
}

// Menu commands bypass the editor's application key handler but share the
// same completion cleanup as default shortcut handling.
func (w *windowRuntime) editMenuKey(n *node, e KeyEvent) {
	w.editKey(n, e, platform.EditCommandNone)
}

func (w *windowRuntime) focusedTextNode() *node {
	f := w.presented
	if f == nil || w.composing {
		return nil
	}
	n := f.byID.get(w.focus)
	if n == nil || n.disabled {
		return nil
	}
	if n.kind == kindTextField {
		return n
	}
	if n.selectable {
		return n
	}
	return nil
}

func editRoleKey(role MenuItemRole) (KeyEvent, bool) {
	mod := modKey()
	switch role {
	case MenuItemRoleUndo:
		return KeyEvent{Key: "z", Mods: mod}, true
	case MenuItemRoleRedo:
		return KeyEvent{Key: "z", Mods: mod | ModShift}, true
	case MenuItemRoleCut:
		return KeyEvent{Key: "x", Mods: mod}, true
	case MenuItemRoleCopy:
		return KeyEvent{Key: "c", Mods: mod}, true
	case MenuItemRolePaste:
		return KeyEvent{Key: "v", Mods: mod}, true
	case MenuItemRoleSelectAll:
		return KeyEvent{Key: "a", Mods: mod}, true
	default:
		return KeyEvent{}, false
	}
}

// runEditMenuRole executes a standard edit command role (Undo through Select
// All) on the currently focused text field or selectable text, sharing the
// context menu and key shortcut path. It reports whether the target handled it.
func (w *windowRuntime) runEditMenuRole(role MenuItemRole) bool {
	if w.closed || w.isModalBlocked() {
		return false
	}
	w.bumpKillSeq()
	ev, ok := editRoleKey(role)
	if !ok {
		return false
	}
	n := w.focusedTextNode()
	if n == nil {
		return false
	}
	if n.kind == kindTextField {
		return w.editKey(n, ev, platform.EditCommandNone)
	}
	return w.selectableTextKey(n, ev)
}

func (n *node) hasBuiltinSelectableMenu() bool {
	return n.kind == kindText && n.selectable && n.id != "" && !n.disabled && !n.hasTextMenu()
}

func (n *node) textMenuCap() Capability {
	if n != nil && (n.private || n.kind == kindTextField && n.tf.secure) {
		return Sensitive
	}
	return Mutate
}

func (n *node) textMenuItem(role MenuItemRole, title string, disabled bool) MenuItem {
	key, _ := editRoleKey(role)
	return MenuItem{
		ID: role.label(), Title: title, Keys: "mod-" + string(key.Key), Disabled: disabled,
		Action: builtinTextMenuAction{id: n.id, role: role, need: n.textMenuCap()},
	}
}

// Context menus have a fixed target. MenuBar roles use the focus restored
// when the menu closes, which Agent preflight must check before activation.
type builtinTextMenuAction struct {
	id   string // empty for a MenuBar role
	role MenuItemRole
	need Capability
}

func (a builtinTextMenuAction) Name() string            { return "ui.textmenu." + a.role.label() }
func (a builtinTextMenuAction) actionName() string      { return a.Name() }
func (a builtinTextMenuAction) actionCap() Capability   { return a.need }
func (a builtinTextMenuAction) actionArg() any          { return nil }
func (a builtinTextMenuAction) actionMeta() *actionMeta { return nil }

func (a builtinTextMenuAction) run(w *windowRuntime) {
	if a.id == "" {
		w.runEditMenuRole(a.role)
		return
	}
	if n := w.presented.byID.get(a.id); n != nil && n.kind == kindTextField {
		key, _ := editRoleKey(a.role)
		w.fieldMenuCommand(a.id, key.Key)
		return
	}
	switch a.role {
	case MenuItemRoleCopy:
		w.selectableTextMenuCopy(a.id)
	case MenuItemRoleSelectAll:
		w.selectableTextMenuSelectAll(a.id)
	}
}

// selectableTextMenuItems returns the built-in context menu items of read-only
// selectable text node n (Copy and Select All), localized via App.Strings.
func (w *windowRuntime) selectableTextMenuItems(n *node) []MenuItem {
	if !n.hasBuiltinSelectableMenu() {
		return nil
	}
	ed := w.retainedTextSelection(n)
	sel := w.selectionOwner == n.id && ed != nil && ed.hasSelection()
	s := w.app.resolvedStrings()
	return []MenuItem{
		n.textMenuItem(MenuItemRoleCopy, s.Copy, !sel),
		n.textMenuItem(MenuItemRoleSelectAll, s.SelectAll, n.text == ""),
	}
}

// openSelectableTextMenu lazily allocates and opens the built-in context menu
// for selectable text node n on demand at runtime.
func (w *windowRuntime) openSelectableTextMenu(n *node, p Point, byKey bool) {
	if n == nil || !n.hasBuiltinSelectableMenu() || n.isHidden() || w.presented == nil || w.presented.blocked(n) {
		return
	}
	menuID := joinID(n.id, "menu")
	st := w.state(n.id)
	if st.menu == nil {
		ms := newMenuState()
		ms.builtinText = true
		st.menu = ms
	}
	ms := st.menu
	ms.builtinText = true
	if !w.focusIn(menuID) {
		ms.opening = &menuFocus{w.focus, w.focusVisible}
	}
	w.trackBuiltinTextMenu(n.id)
	w.openMenu(n.id, ms, &Point{p.X, p.Y}, byKey)
	w.afterHandler(n.owner, causeEvent, n.id)
}

func (w *windowRuntime) trackBuiltinTextMenu(id string) {
	if id == "" || slices.Contains(w.builtinTextMenus, id) {
		return
	}
	w.builtinTextMenus = append(w.builtinTextMenus, id)
}

func (w *windowRuntime) untrackBuiltinTextMenu(id string) {
	if id == "" || len(w.builtinTextMenus) == 0 {
		return
	}
	for i, cur := range w.builtinTextMenus {
		if cur == id {
			last := len(w.builtinTextMenus) - 1
			w.builtinTextMenus[i] = w.builtinTextMenus[last]
			w.builtinTextMenus[last] = ""
			w.builtinTextMenus = w.builtinTextMenus[:last]
			return
		}
	}
}

func (w *windowRuntime) hasPendingBuiltinTextMenus() bool {
	if len(w.builtinTextMenus) > 0 {
		return true
	}
	if w.verifying() && !w.builtinTextMenusSynced {
		for _, st := range w.states {
			if st != nil && st.menu != nil && st.menu.open && st.menu.builtinText {
				return true
			}
		}
	}
	return false
}

type openSelectableTextMenuEntry struct {
	id string
	ms *menuState
}

func (w *windowRuntime) openSelectableTextMenus() []openSelectableTextMenuEntry {
	if w.verifying() && !w.builtinTextMenusSynced {
		var entries []openSelectableTextMenuEntry
		for id, st := range w.states {
			if st != nil && st.menu != nil && st.menu.open && st.menu.builtinText {
				entries = append(entries, openSelectableTextMenuEntry{id: id, ms: st.menu})
			}
		}
		if len(entries) > 1 {
			slices.SortFunc(entries, func(a, b openSelectableTextMenuEntry) int {
				return strings.Compare(a.id, b.id)
			})
		}
		return entries
	}
	if len(w.builtinTextMenus) == 0 {
		return nil
	}
	var entries []openSelectableTextMenuEntry
	keep := 0
	for _, id := range w.builtinTextMenus {
		st := w.states[id]
		if st == nil || st.menu == nil || !st.menu.open || !st.menu.builtinText {
			continue
		}
		w.builtinTextMenus[keep] = id
		keep++
		entries = append(entries, openSelectableTextMenuEntry{id: id, ms: st.menu})
	}
	clear(w.builtinTextMenus[keep:])
	w.builtinTextMenus = w.builtinTextMenus[:keep]
	if len(entries) > 1 {
		slices.SortFunc(entries, func(a, b openSelectableTextMenuEntry) int {
			return strings.Compare(a.id, b.id)
		})
	}
	return entries
}

func (b *builder) appendSelectableTextMenuLayers(mounted []string) ([]string, bool) {
	entries := b.w.openSelectableTextMenus()
	added := false
	for _, entry := range entries {
		if slices.Contains(mounted, entry.id) {
			continue
		}
		mounted = append(mounted, entry.id)
		menuID := joinID(entry.id, "menu")
		n := b.resolveNodeForLayer(entry.id)
		if n == nil || !n.hasBuiltinSelectableMenu() || n.isHidden() {
			b.closeBuiltMenu(entry.ms, menuID)
			continue
		}
		items := b.w.selectableTextMenuItems(n)
		items = expandMenuItems(items, menuID, menuExpandPopup, true, func(err error) {
			b.f.reportErrs = append(b.f.reportErrs, err)
		})
		prevTh, prevCtx, prevFixedTS := b.th, b.ctx, b.fixedTextScale
		b.th = b.f.effectiveTheme(n, prevTh)
		b.ctx = b.withStoredControlSize(b.f.effectiveControlSize(n))
		b.fixedTextScale = n.ts.fixedTextScale
		b.addMenuLayer(n, entry.ms, items)
		b.th, b.ctx, b.fixedTextScale = prevTh, prevCtx, prevFixedTS
		added = true
	}
	return mounted, added
}

func (b *builder) closeUnmountedBuiltinTextMenus(mounted []string) {
	for _, entry := range b.w.openSelectableTextMenus() {
		if !slices.Contains(mounted, entry.id) {
			b.closeBuiltMenu(entry.ms, joinID(entry.id, "menu"))
		}
	}
}

// resolveNodeForLayer locates the live frame node for id, including nodes in
// kept or path-rebuilt subtrees whose IDs are inherited after buildLayers.
func (b *builder) resolveNodeForLayer(id string) *node {
	if id == "" {
		return nil
	}
	if n := b.ids[id]; n != nil {
		return n
	}
	if b.w.presented == nil || (len(b.kept) == 0 && len(b.pathBuilt) == 0) {
		return nil
	}
	o := b.w.presented.byID.get(id)
	if o == nil {
		return nil
	}
	pass := b.w.passSeq
	var child *node
	// Layer roots are never kept; stop at x.layer != nil so a closed overlay's
	// node cannot walk across its anchor onto a kept outer subtree.
	for x := o; x != nil && x.layer == nil; child, x = x, x.up.cur {
		if s := x.slot; s != nil && s.seen == pass {
			if s.alt == nil {
				return o
			}
			if child != nil && b.pathCopies[x] == s.alt {
				if _, out := b.pathOut[child]; !out {
					return o
				}
			}
			return nil
		}
		if x.up == nil {
			break
		}
	}
	return nil
}

func (w *windowRuntime) selectableTextMenuCopy(id string) {
	f := w.presented
	if f == nil || w.selectionOwner != id {
		return
	}
	n := f.byID.get(id)
	if n == nil || !n.selectable || n.disabled || n.isHidden() {
		return
	}
	if ed := w.retainedTextSelection(n); ed != nil && ed.hasSelection() {
		w.app.writeClipboardText(ed.selected())
	}
}

func (w *windowRuntime) selectableTextMenuSelectAll(id string) {
	f := w.presented
	if f == nil {
		return
	}
	n := f.byID.get(id)
	if n == nil || !n.selectable || n.disabled || n.isHidden() {
		return
	}
	w.cancelTextClick()
	w.setFocus(id, false)
	w.setSelectionOwner(id)
	w.textSelection(n).selectAll()
	w.markDirty()
}
