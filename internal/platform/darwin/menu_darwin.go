//go:build darwin && !ios && arm64

package darwin

import (
	"github.com/ebitengine/purego/objc"

	"github.com/linuxsong/ambi/internal/platform"
)

// menuState is main-thread only. Custom items carry their index in items as
// the NSMenuItem tag. Tracking keeps the installed menu and its callbacks
// together until AppKit returns to the default run loop.
type menuState struct {
	target   objc.ID // AmbiMenuTarget instance
	items    []menuEntry
	onSelect func(itemID string)

	tracking bool
	pending  func() // latest replacement requested during tracking
}

// menuEntry holds the callback ID and AppKit validation state of a custom item.
type menuEntry struct {
	id       string
	disabled bool
	submenu  bool
}

var _ platform.NativeMenuBarWindow = (*window)(nil)

// HasNativeMenuBar reports that SetMenus uses the application's main menu.
func (*window) HasNativeMenuBar() bool { return true }

// HasApplicationMenu implements platform.ApplicationMenuHost.
func (*app) HasApplicationMenu() bool { return true }

// menuItemSelector maps standard command and application item roles without a
// custom ID to AppKit responder-chain or standard selectors.
func menuItemSelector(role platform.MenuItemRole) (string, bool) {
	switch role {
	case platform.MenuItemRoleAbout:
		return "orderFrontStandardAboutPanel:", true
	case platform.MenuItemRoleHide:
		return "hide:", true
	case platform.MenuItemRoleHideOthers:
		return "hideOtherApplications:", true
	case platform.MenuItemRoleShowAll:
		return "unhideAllApplications:", true
	case platform.MenuItemRoleQuit:
		return "terminate:", true
	case platform.MenuItemRoleUndo:
		return "undo:", true
	case platform.MenuItemRoleRedo:
		return "redo:", true
	case platform.MenuItemRoleCut:
		return "cut:", true
	case platform.MenuItemRoleCopy:
		return "copy:", true
	case platform.MenuItemRolePaste:
		return "paste:", true
	case platform.MenuItemRoleSelectAll:
		return "selectAll:", true
	case platform.MenuItemRoleMinimize:
		return "performMiniaturize:", true
	case platform.MenuItemRoleZoom:
		return "performZoom:", true
	case platform.MenuItemRoleCloseWindow:
		return "performClose:", true
	case platform.MenuItemRoleBringAllToFront:
		return "arrangeInFront:", true
	case platform.MenuItemRoleFullScreen:
		return "toggleFullScreen:", true
	default:
		return "", false
	}
}

// SetMenus installs the main menu bar supplied by ui (or a test caller) and
// registers the menus marked with MenuRoleWindow and MenuRoleHelp with AppKit.
func (a *app) SetMenus(menus []platform.Menu, onSelect func(itemID string)) {
	assertMain("SetMenus")
	install := func() { withPool(func() { a.installMenus(menus, onSelect) }) }
	if a.menu.tracking {
		a.menu.pending = install
		return
	}
	install()
}

func (a *app) observeMenuTracking() {
	a.menu.target = send(objc.ID(clsMenuTarget), "new")
	center := send(class("NSNotificationCenter"), "defaultCenter")
	send(center, "addObserver:selector:name:object:", a.menu.target, sel("ambiMenuTrackingBegan:"),
		nsString("NSMenuDidBeginTrackingNotification"), objc.ID(0))
	send(center, "addObserver:selector:name:object:", a.menu.target, sel("ambiMenuTrackingEnded:"),
		nsString("NSMenuDidEndTrackingNotification"), objc.ID(0))
}

func (a *app) menuTrackingChanged(notification objc.ID, began bool) {
	if send(notification, "object") != send(a.nsApp, "mainMenu") {
		return
	}
	flush := sel("ambiFlushPendingMenus:")
	if began {
		a.menu.tracking = true
		send(class("NSObject"), "cancelPreviousPerformRequestsWithTarget:selector:object:", a.menu.target, flush, objc.ID(0))
	} else {
		// End tracking can precede delivery of the selected item's action.
		// This selector runs only after the tracking loop returns.
		send(a.menu.target, "performSelector:withObject:afterDelay:", flush, objc.ID(0), float64(0))
	}
}

func (a *app) flushPendingMenus() {
	install := a.menu.pending
	a.menu.tracking, a.menu.pending = false, nil
	if install != nil {
		install()
	}
}

// installMenus replaces the main menu and its tag table together outside
// tracking, wiring MenuRoleWindow, MenuRoleHelp, MenuItemRoleServices, and
// responder-chain command roles purely from typed roles.
func (a *app) installMenus(menus []platform.Menu, onSelect func(string)) {
	a.menu.items = a.menu.items[:0:0]
	a.menu.onSelect = onSelect

	mainMenu := newMenu("")
	var windowsMenu, helpMenu objc.ID
	for _, m := range menus {
		menu := newMenu(m.Title)
		hasItems, separator := false, false
		for _, it := range m.Items {
			if it.Separator {
				separator = hasItems
				continue
			}
			if separator {
				menu.addSeparator()
				separator = false
			}
			menu.add(a.menuItem(it))
			hasItems = true
		}
		mainMenu.addSubmenu(m.Title, menu)
		switch m.Role {
		case platform.MenuRoleWindow:
			windowsMenu = menu.id
		case platform.MenuRoleHelp:
			helpMenu = menu.id
		}
	}

	send(a.nsApp, "setMainMenu:", mainMenu.id)
	send(a.nsApp, "setWindowsMenu:", windowsMenu)
	send(a.nsApp, "setHelpMenu:", helpMenu)
}

// menuItem builds an autoreleased NSMenuItem. Disabled leaves keep their
// key equivalents for display. AppKit consumes those keys without invoking
// the custom item action.
func (a *app) menuItem(it platform.MenuItem) objc.ID {
	if it.Separator {
		return send(class("NSMenuItem"), "separatorItem")
	}
	if it.Role == platform.MenuItemRoleServices && it.ID == "" && !it.Disabled && it.Items == nil && it.Kind == platform.MenuItemNormal {
		services := newMenu(it.Title)
		send(a.nsApp, "setServicesMenu:", services.id)
		// AppKit can keep its Services menu across replacements. Move that
		// menu to the new application menu once tracking has finished.
		services.id = send(a.nsApp, "servicesMenu")
		if parent := send(services.id, "supermenu"); parent != 0 {
			index := int64(send(parent, "indexOfItemWithSubmenu:", services.id))
			send(send(parent, "itemAtIndex:", index), "setSubmenu:", objc.ID(0))
		}
		item := send(send(class("NSMenuItem"), "alloc"), "initWithTitle:action:keyEquivalent:",
			nsString(it.Title), objc.SEL(0), nsString(""))
		send(item, "setSubmenu:", services.id)
		return send(item, "autorelease")
	}
	if selector, ok := menuItemSelector(it.Role); ok && it.ID == "" && !it.Disabled && it.Items == nil && it.Kind == platform.MenuItemNormal && !it.Checked {
		// Nil target: AppKit walks the responder chain and validates.
		return a.nativeItem(it.Title, selector, it.Key)
	}
	key := it.Key
	if it.Items != nil {
		key = ""
	}
	item := a.nativeItem(it.Title, "ambiMenuItemSelected:", key)
	if it.Items != nil {
		submenu := newMenu(it.Title)
		for _, child := range it.Items {
			submenu.add(a.menuItem(child))
		}
		send(item, "setSubmenu:", submenu.id)
		send(item, "setAction:", sel("ambiMenuItemSelected:"))
	}
	// AppKit has no built-in radio dot on-state image; both checkbox and radio
	// items use NSControlStateValueOn.
	if it.Checked {
		send(item, "setState:", controlStateOn)
	}
	send(item, "setTarget:", a.menu.target)
	send(item, "setTag:", int64(len(a.menu.items)))
	a.menu.items = append(a.menu.items, menuEntry{id: it.ID, disabled: it.Disabled, submenu: it.Items != nil})
	return item
}

func (a *app) nativeItem(title, selector, key string) objc.ID {
	keyEq, mask, ok := parseKeyEquivalent(key)
	if !ok {
		keyEq, mask = "", 0
	}
	item := send(class("NSMenuItem"), "alloc")
	item = send(item, "initWithTitle:action:keyEquivalent:", nsString(title), sel(selector), nsString(keyEq))
	if ok {
		send(item, "setKeyEquivalentModifierMask:", mask)
	}
	return send(item, "autorelease")
}

type nsMenu struct{ id objc.ID }

func newMenu(title string) nsMenu {
	m := send(send(class("NSMenu"), "alloc"), "initWithTitle:", nsString(title))
	return nsMenu{send(m, "autorelease")}
}

func (m nsMenu) add(item objc.ID) { send(m.id, "addItem:", item) }

func (m nsMenu) addSeparator() { m.add(send(class("NSMenuItem"), "separatorItem")) }

func (m nsMenu) addSubmenu(title string, sub nsMenu) {
	item := send(send(class("NSMenuItem"), "alloc"), "initWithTitle:action:keyEquivalent:", nsString(title), objc.SEL(0), nsString(""))
	send(item, "setSubmenu:", sub.id)
	send(m.id, "addItem:", item)
	send(item, "release")
}

// menuItemSelected handles custom item activation (main thread).
func (a *app) menuItemSelected(item objc.ID) {
	tag := int(send(item, "tag"))
	if tag < 0 || tag >= len(a.menu.items) || a.menu.onSelect == nil {
		return
	}
	e := a.menu.items[tag]
	if e.disabled || e.submenu {
		return
	}
	a.menu.onSelect(e.id)
}

func (a *app) validateMenuItem(item objc.ID) bool {
	tag := int(send(item, "tag"))
	if tag < 0 || tag >= len(a.menu.items) {
		return false
	}
	return !a.menu.items[tag].disabled
}
