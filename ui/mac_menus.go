package ui

import (
	"slices"

	"github.com/linuxsong/ambi/internal/platform"
)

func hasApplicationMenu(plat platform.Platform) bool {
	host, ok := plat.(platform.ApplicationMenuHost)
	return ok && host != nil && host.HasApplicationMenu()
}

// AppKit delivers key equivalents outside key(). Flush before dispatchMenuItem
// resolves the focused node and modal scope, keeping the tracked menu snapshot.
func (w *windowRuntime) dispatchMacMenu(fn func()) {
	if w.isClosingOrClosed() || !w.canAcceptSyncInput() {
		return
	}
	scope := w.enterInputDispatch(w.presented != nil)
	defer w.abortInputDispatch(scope)
	w.dispatchMacMenuBody(fn)
	w.finishInputDispatch(scope)
}

func (w *windowRuntime) dispatchMacMenuBody(fn func()) {
	// Before the first frame only app handlers can receive the command.
	if w.presented != nil {
		marks, ok := w.prepareDiscreteInput()
		w.lockInputAfterFlush()
		if !ok || w.app.dispatchWindow() != w {
			return
		}
		defer w.markDiscreteInput(marks)
	}
	fn()
}

func (a *App) macAppName() string {
	if a != nil && a.identity.Name != "" {
		return a.identity.Name
	}
	var plat platform.Platform
	if a != nil {
		plat = a.plat
	}
	return platform.ProcessName(plat)
}

func (r MenuRole) valid() bool {
	return r <= MenuRoleHelp
}

func (r MenuRole) label() string {
	switch r {
	case MenuRoleEdit:
		return "edit"
	case MenuRoleWindow:
		return "window"
	case MenuRoleHelp:
		return "help"
	default:
		return ""
	}
}

func (r MenuRole) platformRole() platform.MenuRole {
	switch r {
	case MenuRoleEdit:
		return platform.MenuRoleEdit
	case MenuRoleWindow:
		return platform.MenuRoleWindow
	case MenuRoleHelp:
		return platform.MenuRoleHelp
	default:
		return platform.MenuRoleNone
	}
}

func (r MenuItemRole) valid() bool {
	return r <= MenuItemRoleFullScreen
}

func (r MenuItemRole) label() string {
	switch r {
	case MenuItemRoleAbout:
		return "about"
	case MenuItemRoleSettings:
		return "settings"
	case MenuItemRoleHide:
		return "hide"
	case MenuItemRoleHideOthers:
		return "hideOthers"
	case MenuItemRoleShowAll:
		return "showAll"
	case MenuItemRoleQuit:
		return "quit"
	case MenuItemRoleUndo:
		return "undo"
	case MenuItemRoleRedo:
		return "redo"
	case MenuItemRoleCut:
		return "cut"
	case MenuItemRoleCopy:
		return "copy"
	case MenuItemRolePaste:
		return "paste"
	case MenuItemRoleSelectAll:
		return "selectAll"
	case MenuItemRoleMinimize:
		return "minimize"
	case MenuItemRoleZoom:
		return "zoom"
	case MenuItemRoleCloseWindow:
		return "closeWindow"
	case MenuItemRoleBringAllToFront:
		return "bringAllToFront"
	case MenuItemRoleFullScreen:
		return "fullScreen"
	default:
		return ""
	}
}

func (r MenuItemRole) isAppRole() bool {
	switch r {
	case MenuItemRoleAbout, MenuItemRoleSettings, MenuItemRoleHide,
		MenuItemRoleHideOthers, MenuItemRoleShowAll, MenuItemRoleQuit:
		return true
	default:
		return false
	}
}

func (r MenuItemRole) isEditRole() bool {
	switch r {
	case MenuItemRoleUndo, MenuItemRoleRedo, MenuItemRoleCut,
		MenuItemRoleCopy, MenuItemRolePaste, MenuItemRoleSelectAll:
		return true
	default:
		return false
	}
}

func (r MenuItemRole) platformRole() platform.MenuItemRole {
	switch r {
	case MenuItemRoleAbout:
		return platform.MenuItemRoleAbout
	case MenuItemRoleSettings:
		return platform.MenuItemRoleSettings
	case MenuItemRoleHide:
		return platform.MenuItemRoleHide
	case MenuItemRoleHideOthers:
		return platform.MenuItemRoleHideOthers
	case MenuItemRoleShowAll:
		return platform.MenuItemRoleShowAll
	case MenuItemRoleQuit:
		return platform.MenuItemRoleQuit
	case MenuItemRoleUndo:
		return platform.MenuItemRoleUndo
	case MenuItemRoleRedo:
		return platform.MenuItemRoleRedo
	case MenuItemRoleCut:
		return platform.MenuItemRoleCut
	case MenuItemRoleCopy:
		return platform.MenuItemRoleCopy
	case MenuItemRolePaste:
		return platform.MenuItemRolePaste
	case MenuItemRoleSelectAll:
		return platform.MenuItemRoleSelectAll
	case MenuItemRoleMinimize:
		return platform.MenuItemRoleMinimize
	case MenuItemRoleZoom:
		return platform.MenuItemRoleZoom
	case MenuItemRoleCloseWindow:
		return platform.MenuItemRoleCloseWindow
	case MenuItemRoleBringAllToFront:
		return platform.MenuItemRoleBringAllToFront
	case MenuItemRoleFullScreen:
		return platform.MenuItemRoleFullScreen
	default:
		return platform.MenuItemRoleNone
	}
}

func defaultMenuTitle(role MenuRole, str *Strings) string {
	switch role {
	case MenuRoleEdit:
		return str.MenuEdit
	case MenuRoleWindow:
		return str.MenuWindow
	default:
		return ""
	}
}

func defaultMenuItemTitle(role MenuItemRole, str *Strings, appName string) string {
	switch role {
	case MenuItemRoleAbout:
		return str.MenuAbout(appName)
	case MenuItemRoleSettings:
		// Settings is supplied by the app, which can localize its item title.
		return "Settings…"
	case MenuItemRoleHide:
		return str.MenuHide(appName)
	case MenuItemRoleHideOthers:
		return str.MenuHideOthers
	case MenuItemRoleShowAll:
		return str.MenuShowAll
	case MenuItemRoleQuit:
		return str.MenuQuit(appName)
	case MenuItemRoleUndo:
		return str.Undo
	case MenuItemRoleRedo:
		return str.Redo
	case MenuItemRoleCut:
		return str.Cut
	case MenuItemRoleCopy:
		return str.Copy
	case MenuItemRolePaste:
		return str.Paste
	case MenuItemRoleSelectAll:
		return str.SelectAll
	case MenuItemRoleMinimize:
		return str.MenuMinimize
	case MenuItemRoleZoom:
		return str.MenuZoom
	case MenuItemRoleCloseWindow:
		return str.MenuCloseWindow
	case MenuItemRoleBringAllToFront:
		return str.MenuBringAllToFront
	case MenuItemRoleFullScreen:
		return str.MenuEnterFullScreen
	default:
		return ""
	}
}

func menuTitleText(title string, role MenuRole, str *Strings) string {
	if title == "" {
		return defaultMenuTitle(role, str)
	}
	return title
}

func menuItemTitleText(title string, role MenuItemRole, str *Strings, appName string) string {
	if title == "" && role != MenuItemRoleNone {
		return defaultMenuItemTitle(role, str, appName)
	}
	return title
}

// macMenuPlan holds both the assembled platform.Menus for macOS and the exact
// menu/builtin key layout used by KeyUses and KeyConflicts so ordering and
// replacements never diverge.
type macMenuPlan struct {
	menus          []platform.Menu
	appSlots       []macAppKeySlot
	builtinAppUses []KeyUse // synthesized default Hide / HideOthers / Quit
	builtinWinUses []KeyUse // synthesized default Minimize / CloseWindow / FullScreen
	visibleMenus   []int    // source index in menus (>=0), -1 for default Edit, -2 for default Window
}

type macAppKeySlot struct {
	userRole MenuItemRole
	builtin  KeyUse // set when !userRole.isAppRole() and a default shortcut applies
}

const (
	macVisibleSynthEdit   = -1
	macVisibleSynthWindow = -2
)

// buildMacMenuPlan assembles the macOS menu bar from the validated user menus:
// application-menu item roles are relocated into slot 0, empty non-Help menus
// are dropped, and default Edit/Window menus are synthesized from str unless
// the user supplied MenuRoleEdit / MenuRoleWindow with surviving items.
func buildMacMenuPlan(menus []Menu, platMenus []platform.Menu, str *Strings, appName string) macMenuPlan {
	if str == nil {
		str = &defaultStringsValue
	}
	var plan macMenuPlan
	relocated := make(map[MenuItemRole]platform.MenuItem)
	hasRelocated := make(map[MenuItemRole]bool)

	visible := make([]platform.Menu, 0, len(menus)+2)
	helpIndex := -1
	hasWindow, hasEdit := false, false

	for i, m := range menus {
		title := menuTitleText(m.Title, m.Role, str)
		var platItems []platform.MenuItem
		if i < len(platMenus) {
			platItems = platMenus[i].Items
		}

		kept := make([]platform.MenuItem, 0, len(m.Items))
		hasItems, pendingSep := false, false
		for j, it := range m.Items {
			if it.Separator {
				pendingSep = hasItems
				continue
			}
			var pItem platform.MenuItem
			if j < len(platItems) {
				pItem = platItems[j]
			}
			if it.Role.isAppRole() {
				relocated[it.Role] = pItem
				hasRelocated[it.Role] = true
				continue
			}
			if pendingSep {
				kept = append(kept, platform.MenuItem{Separator: true})
				pendingSep = false
			}
			kept = append(kept, pItem)
			hasItems = true
		}

		if !hasItems && m.Role != MenuRoleHelp {
			continue
		}
		if m.Role == MenuRoleWindow {
			hasWindow = true
		}
		if m.Role == MenuRoleEdit {
			hasEdit = true
		}
		if m.Role == MenuRoleHelp {
			helpIndex = len(visible)
		}
		visible = append(visible, platform.Menu{
			Title: title,
			Role:  m.Role.platformRole(),
			Items: kept,
		})
		plan.visibleMenus = append(plan.visibleMenus, i)
	}
	if helpIndex < 0 {
		helpIndex = len(visible)
	}

	appItems := make([]platform.MenuItem, 0, 11)
	appendRelocatedOrDefault := func(role MenuItemRole, defKey, defKeySpec, builtinDesc string) {
		if hasRelocated[role] {
			appItems = append(appItems, relocated[role])
			plan.appSlots = append(plan.appSlots, macAppKeySlot{userRole: role})
			return
		}
		appItems = append(appItems, platform.MenuItem{
			Title: defaultMenuItemTitle(role, str, appName),
			Key:   defKeySpec,
			Role:  role.platformRole(),
		})
		if defKey != "" {
			if k, err := parseKeystroke(defKeySpec); err == nil {
				bu := KeyUse{Keys: k, Builtin: builtinDesc}
				plan.builtinAppUses = append(plan.builtinAppUses, bu)
				plan.appSlots = append(plan.appSlots, macAppKeySlot{builtin: bu})
			}
		}
	}

	appendRelocatedOrDefault(MenuItemRoleAbout, "", "", "")
	if hasRelocated[MenuItemRoleSettings] {
		appItems = append(appItems, platform.MenuItem{Separator: true})
		appItems = append(appItems, relocated[MenuItemRoleSettings])
		plan.appSlots = append(plan.appSlots, macAppKeySlot{userRole: MenuItemRoleSettings})
	}
	appItems = append(appItems,
		platform.MenuItem{Separator: true},
		platform.MenuItem{Title: str.MenuServices, Role: platform.MenuItemRoleServices},
		platform.MenuItem{Separator: true},
	)
	appendRelocatedOrDefault(MenuItemRoleHide, "h", "mod-h", "macOS menu: Hide")
	appendRelocatedOrDefault(MenuItemRoleHideOthers, "h", "mod-alt-h", "macOS menu: Hide Others")
	appendRelocatedOrDefault(MenuItemRoleShowAll, "", "", "")
	appItems = append(appItems, platform.MenuItem{Separator: true})
	appendRelocatedOrDefault(MenuItemRoleQuit, "q", "mod-q", "macOS menu: Quit")

	if !hasWindow {
		winMenu := platform.Menu{
			Title: str.MenuWindow,
			Role:  platform.MenuRoleWindow,
			Items: []platform.MenuItem{
				{Title: str.MenuMinimize, Key: "mod-m", Role: platform.MenuItemRoleMinimize},
				{Title: str.MenuZoom, Role: platform.MenuItemRoleZoom},
				{Separator: true},
				{Title: str.MenuCloseWindow, Key: "mod-w", Role: platform.MenuItemRoleCloseWindow},
				{Separator: true},
				{Title: str.MenuBringAllToFront, Role: platform.MenuItemRoleBringAllToFront},
				{Title: str.MenuEnterFullScreen, Key: "ctrl-cmd-f", Role: platform.MenuItemRoleFullScreen},
			},
		}
		visible = slices.Insert(visible, helpIndex, winMenu)
		plan.visibleMenus = slices.Insert(plan.visibleMenus, helpIndex, macVisibleSynthWindow)
		for _, bi := range []struct {
			spec string
			desc string
		}{
			{"mod-m", "macOS menu: Minimize"},
			{"mod-w", "macOS menu: Close Window"},
			{"ctrl-cmd-f", "macOS menu: Enter Full Screen"},
		} {
			if k, err := parseKeystroke(bi.spec); err == nil {
				plan.builtinWinUses = append(plan.builtinWinUses, KeyUse{Keys: k, Builtin: bi.desc})
			}
		}
	}

	if !hasEdit {
		editMenu := platform.Menu{
			Title: str.MenuEdit,
			Role:  platform.MenuRoleEdit,
			Items: []platform.MenuItem{
				{Title: str.Undo, Key: "mod-z", Role: platform.MenuItemRoleUndo},
				{Title: str.Redo, Key: "mod-shift-z", Role: platform.MenuItemRoleRedo},
				{Separator: true},
				{Title: str.Cut, Key: "mod-x", Role: platform.MenuItemRoleCut},
				{Title: str.Copy, Key: "mod-c", Role: platform.MenuItemRoleCopy},
				{Title: str.Paste, Key: "mod-v", Role: platform.MenuItemRolePaste},
				{Title: str.SelectAll, Key: "mod-a", Role: platform.MenuItemRoleSelectAll},
			},
		}
		editAt := min(1, helpIndex)
		visible = slices.Insert(visible, editAt, editMenu)
		plan.visibleMenus = slices.Insert(plan.visibleMenus, editAt, macVisibleSynthEdit)
	}

	appMenu := platform.Menu{
		Title: appName,
		Role:  platform.MenuRoleApplication,
		Items: appItems,
	}
	plan.menus = make([]platform.Menu, 0, len(visible)+1)
	plan.menus = append(plan.menus, appMenu)
	plan.menus = append(plan.menus, visible...)
	return plan
}
