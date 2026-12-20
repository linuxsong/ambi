package ui

import (
	"runtime"
	"slices"
)

// KeyUse is one use of a keystroke. Menu is the original path of a menu
// item, such as "Edit > Find > Find Next". Action is nil for a built-in
// edit role or a macOS menu shortcut that consumes the key without an action.
// For framework keys, Builtin describes the use, such as "text editing".
type KeyUse struct {
	Keys    Keystroke
	Action  ActionCall
	Menu    string
	Builtin string
}

// SetKeyBindings replaces the application's key bindings (those of
// BindKeys and earlier SetKeyBindings calls), for example after the user
// changed shortcuts. Menu item keys change with SetMenus. Bindings with an
// unknown key or without an action never fire: the error is returned and
// also reported to OnError, so callers may ignore the result.
func (a *App) SetKeyBindings(bindings ...KeyBinding) error {
	return a.applyBindings(bindings, true)
}

// KeyBindings returns the application's key bindings, then its menu items
// with keys, including submenu items, in dispatch order. Disabled items,
// descendants of disabled parents and other bindings that cannot fire are
// left out. On macOS, menu items with Command or Control keys are native
// shortcuts, which run before the window sees the key.
func (a *App) KeyBindings() []KeyUse {
	out := make([]KeyUse, 0, len(a.bindings)+len(a.menuBindings))
	a.visitKeyBindings(false, func(use KeyUse, _ MenuItemRole, _ int) { out = append(out, use) })
	return out
}

// hasNativeMenuKey matches the AppKit key equivalents SetMenus can install.
// AppKit has no equivalent for the dedicated Menu key.
func hasNativeMenuKey(k Keystroke) bool {
	return k.Mods&(ModCmd|ModCtrl) != 0 && k.Key != KeyMenu
}

// visitKeyBindings visits the app bindings and menu shortcuts in source
// order. Native queries also include items that consume keys without actions.
// App bindings have a menu index of -1.
func (a *App) visitKeyBindings(includeNativeUnavailable bool, visit func(use KeyUse, role MenuItemRole, menuIndex int)) {
	for _, b := range a.bindings {
		visit(KeyUse{Keys: b.keys, Action: b.call}, MenuItemRoleNone, -1)
	}
	str := a.resolvedStrings()
	appName := a.macAppName()
	isMacHost := hasApplicationMenu(a.plat)
	var visitItems func([]MenuItem, string, bool, int)
	visitItems = func(items []MenuItem, path string, disabled bool, menuIndex int) {
		for _, it := range items {
			if it.Separator || it.section {
				continue
			}
			unavailable := disabled || it.Disabled
			if unavailable && !includeNativeUnavailable {
				continue
			}
			title := menuItemTitleText(it.Title, it.Role, str, appName)
			if it.Items != nil {
				visitItems(it.Items, path+" > "+title, unavailable, menuIndex)
				continue
			}
			if it.Keys == "" {
				continue
			}
			action := it.Action
			if unavailable {
				action = nil
			}
			edit := !isMacHost && !unavailable && it.Role.isEditRole()
			if k, err := parseKeystroke(it.Keys); err == nil && (action != nil || edit || includeNativeUnavailable && hasNativeMenuKey(k)) {
				visit(KeyUse{Keys: k, Action: action, Menu: path + " > " + title}, it.Role, menuIndex)
			}
		}
	}
	for i, m := range a.menus {
		visitItems(m.Items, menuTitleText(m.Title, m.Role, str), false, i)
	}
}

const webViewExitUse = "leave WebView"

func webViewExitKey(k Keystroke) bool {
	return k.Key == KeyTab && (k.Mods == ModCtrl || k.Mods == ModCtrl|ModShift)
}

// KeyUses returns every use of k, roughly in the order a key press tries
// them: macOS menu shortcuts (application menu first, then the other menus
// in assembled menu bar order, including disabled items and items without
// actions, with the default Window menu before the registered Help menu),
// framework keys that run before key bindings (closing popups, editing in a
// focused text field, keys of a focused list or table...), the application's other
// bindings and menu items, then framework defaults (Tab focus navigation,
// activation, scrolling...), then the Windows system keys that apply when
// nothing took the key (Alt+F4, Alt+Space). Most framework keys apply only
// in context, so sharing one is often intended. OnKeyDown handlers are not
// listed.
func (a *App) KeyUses(k Keystroke) []KeyUse {
	appMenu, windowMenu, early, late, system := a.builtinKeys()
	_ = appMenu
	macOS := runtime.GOOS == "darwin"
	var out []KeyUse
	if webViewExitKey(k) {
		out = append(out, KeyUse{Keys: k, Builtin: webViewExitUse})
	}
	if !macOS {
		var rest []KeyUse
		a.visitKeyBindings(false, func(u KeyUse, _ MenuItemRole, _ int) {
			if u.Keys == k {
				rest = append(rest, u)
			}
		})
		for _, list := range [][]KeyUse{early, rest, late, system} {
			out = append(out, list...)
		}
		var matched []KeyUse
		for _, u := range out {
			if u.Keys == k {
				matched = append(matched, u)
			}
		}
		return matched
	}

	plan := buildMacMenuPlan(a.menus, nil, a.resolvedStrings(), a.macAppName())
	userApp := make(map[MenuItemRole][]KeyUse)
	byMenu := make(map[int][]KeyUse)
	var rest []KeyUse
	a.visitKeyBindings(true, func(u KeyUse, role MenuItemRole, menuIndex int) {
		if u.Keys != k {
			return
		}
		switch {
		case menuIndex < 0 || !hasNativeMenuKey(u.Keys):
			rest = append(rest, u)
		case role.isAppRole():
			userApp[role] = append(userApp[role], u)
		default:
			byMenu[menuIndex] = append(byMenu[menuIndex], u)
		}
	})
	for _, slot := range plan.appSlots {
		if slot.userRole.isAppRole() {
			out = append(out, userApp[slot.userRole]...)
		} else if slot.builtin.Builtin != "" && slot.builtin.Keys == k {
			out = append(out, slot.builtin)
		}
	}
	for _, idx := range plan.visibleMenus {
		switch idx {
		case macVisibleSynthWindow:
			for _, u := range windowMenu {
				if u.Keys == k {
					out = append(out, u)
				}
			}
		case macVisibleSynthEdit:
			// Synthesized Edit shortcuts are reported under early "text editing".
		default:
			out = append(out, byMenu[idx]...)
		}
	}
	for _, list := range [][]KeyUse{early, rest, late, system} {
		for _, u := range list {
			if u.Keys == k {
				out = append(out, u)
			}
		}
	}
	return out
}

// KeyConflicts returns the keystrokes that more than one application key
// binding or menu item uses, or that a macOS standard menu item (Quit,
// Hide, Close Window...) or the focused WebView takes before the
// application, or that a binding would take from Windows (Alt+F4 closing
// the window, Alt+Space opening the window menu), in the order of their
// first use. On macOS this includes native shortcuts for disabled menu
// items and items without actions. Duplicates are allowed. Native menu
// shortcuts take precedence over window key bindings.
func (a *App) KeyConflicts() []Keystroke {
	appMenu, windowMenu, _, _, system := a.builtinKeys()
	count := map[Keystroke]int{
		{Key: KeyTab, Mods: ModCtrl}:            1,
		{Key: KeyTab, Mods: ModCtrl | ModShift}: 1,
	}
	for _, u := range slices.Concat(appMenu, windowMenu, system) {
		count[u.Keys] = 1
	}
	var out []Keystroke
	a.visitKeyBindings(runtime.GOOS == "darwin", func(u KeyUse, _ MenuItemRole, _ int) {
		count[u.Keys]++
		if count[u.Keys] == 2 {
			out = append(out, u.Keys)
		}
	})
	return out
}

// builtinKeys lists the framework's own keys for KeyUses: the macOS
// application and Window menu shortcuts, early keys that run before the
// application's key bindings, late ones that run only when no binding
// took the key, and the Windows system keys, which the system handles
// only when the window did not consume them.
func (a *App) builtinKeys() (appMenu, windowMenu, early, late, system []KeyUse) {
	mod, word := modKey(), wordMod()
	add := func(list *[]KeyUse, what string, mods Modifiers, keys ...KeyName) {
		for _, k := range keys {
			*list = append(*list, KeyUse{Keys: Keystroke{Mods: mods, Key: k}, Builtin: what})
		}
	}
	if runtime.GOOS == "darwin" {
		plan := buildMacMenuPlan(a.menus, nil, a.resolvedStrings(), a.macAppName())
		appMenu = plan.builtinAppUses
		windowMenu = plan.builtinWinUses
	}
	add(&early, "close popup", 0, KeyEscape)
	const edit = "text editing"
	moves := []KeyName{KeyLeft, KeyRight, KeyUp, KeyDown, KeyHome, KeyEnd}
	for _, m := range []Modifiers{0, ModShift} {
		add(&early, edit, m, moves...)
		add(&early, edit, m, KeyBackspace, KeyDelete)
		add(&early, edit, word|m, KeyLeft, KeyRight)
		add(&early, edit, ModCmd|m, KeyLeft, KeyRight, KeyUp, KeyDown)
		add(&early, edit, m, KeyPageUp, KeyPageDown) // multi-line fields
		if macTextKeys {
			add(&early, edit, ModAlt|m, KeyPageUp, KeyPageDown)
		} else {
			add(&early, edit, ModCtrl|m, KeyHome, KeyEnd)
		}
	}
	add(&early, edit, word, KeyBackspace, KeyDelete)
	add(&early, edit, ModCmd, KeyBackspace, KeyDelete)
	add(&early, edit, 0, KeyEnter)
	add(&early, edit, mod, KeyEnter, "a", "c", "x", "v", "z")
	add(&early, edit, mod|ModShift, "z")
	if mod == ModCtrl {
		add(&early, edit, ModCtrl, "y")
	}
	add(&early, "completion", ModCtrl, KeySpace)
	add(&early, "completion", 0, KeyPageUp, KeyPageDown)
	add(&early, "selectable text", mod, "a", "c")
	add(&early, "list, table, tabs, slider and menu keys", 0, KeyLeft, KeyRight, KeyUp, KeyDown,
		KeyHome, KeyEnd, KeyPageUp, KeyPageDown, KeyEnter, KeySpace)
	const grid = "grid navigation and cell interaction"
	add(&early, grid, 0, KeyF2, KeyTab)
	add(&early, grid, ModShift, KeyTab, KeySpace, KeyLeft, KeyRight, KeyUp, KeyDown, KeyHome, KeyEnd, KeyPageUp, KeyPageDown)
	add(&early, grid, ModCtrl, KeyHome, KeyEnd, KeySpace)
	add(&early, grid, ModCtrl|ModShift, KeyHome, KeyEnd)
	if runtime.GOOS == "windows" || runtime.GOOS == "linux" {
		add(&early, grid, ModCtrl, KeyLeft, KeyRight, KeyUp, KeyDown, KeyPageUp, KeyPageDown)
		add(&early, grid, ModCtrl|ModShift, KeyLeft, KeyRight, KeyUp, KeyDown, KeyPageUp, KeyPageDown)
	}
	add(&late, "focus navigation", 0, KeyTab)
	add(&late, "focus navigation", ModShift, KeyTab)
	add(&late, "activate", 0, KeyEnter, KeySpace)
	add(&late, "unfocus", 0, KeyEscape)
	add(&late, "application menu bar", 0, KeyF10)
	add(&late, "context menu", ModShift, KeyF10)
	add(&late, "context menu", 0, KeyMenu)
	add(&late, "scrolling", 0, KeyUp, KeyDown, KeyPageUp, KeyPageDown, KeyHome, KeyEnd)
	if runtime.GOOS == "windows" {
		add(&system, "Windows: close window", ModAlt, KeyF4)
		add(&system, "Windows: window menu", ModAlt, KeySpace)
	}
	return appMenu, windowMenu, early, late, system
}
