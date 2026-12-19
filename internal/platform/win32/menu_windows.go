//go:build windows

package win32

import (
	"slices"
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
	"golang.org/x/sys/windows"
)

var _ platform.NativeMenuBarWindow = (*window)(nil)

// HasNativeMenuBar reports the menu policy, which stays in effect while
// changes to the native menu are deferred during tracking.
func (w *window) HasNativeMenuBar() bool { return !w.noMenuBar }

func (w *window) canOpenMenu() bool {
	return !w.closed && !w.hidden && !w.modalBlocked &&
		call(procIsWindowVisible, w.hwnd) != 0 &&
		call(procWebGetForeground) == w.hwnd
}

// SetMenus implements platform.Platform. Reentrant calls from Resized
// or onSelect supersede the previous definition, including for windows
// still to be visited by an outer call.
func (p *plat) SetMenus(menus []platform.Menu, onSelect func(string)) {
	p.menus = newMenuDefinition(menus, onSelect)
	for _, w := range slices.Clone(p.order) {
		w.syncMenu()
	}
}

// menuItemInfo is MENUITEMINFOW.
type menuItemInfo struct {
	size         uint32
	mask         uint32
	typ          uint32
	state        uint32
	id           uint32
	subMenu      uintptr
	bmpChecked   uintptr
	bmpUnchecked uintptr
	itemData     uintptr
	typeData     *uint16
	cch          uint32
	bmpItem      uintptr
}

// newMenu transfers each submenu to its parent only after InsertMenuItemW
// succeeds. Destroying the root then frees all attached children.
func newMenu(create *windows.LazyProc, entries []menuEntry) uintptr {
	menu := call(create)
	if menu == 0 {
		return 0
	}
	for i, e := range entries {
		info := menuItemInfo{size: uint32(unsafe.Sizeof(menuItemInfo{}))}
		var sub uintptr
		if e.flags&mfSeparator != 0 {
			info.mask = miimFType
			info.typ = mftSeparator
		} else {
			info.mask = miimFType | miimState | miimString
			info.typ = mftString
			if e.radio {
				info.typ |= mftRadioCheck
			}
			if e.flags&mfGrayed != 0 {
				info.state |= mfsGrayed
			}
			if e.flags&mfChecked != 0 {
				info.state |= mfsChecked
			}
			info.typeData = utf16Ptr(e.title)
			if e.flags&mfPopup != 0 {
				sub = newMenu(procCreatePopupMenu, e.children)
				if sub == 0 {
					call(procDestroyMenu, menu)
					return 0
				}
				info.mask |= miimSubmenu
				info.subMenu = sub
			} else {
				info.mask |= miimID
				info.id = uint32(e.command)
			}
		}
		if call(procInsertMenuItemW, menu, uintptr(i), 1, uintptr(unsafe.Pointer(&info))) == 0 {
			if sub != 0 {
				call(procDestroyMenu, sub)
			}
			call(procDestroyMenu, menu)
			return 0
		}
	}
	return menu
}

func (w *window) syncMenu() {
	d := w.p.menus
	if w.closed || w.noMenuBar || w.menuHolds != 0 || w.menuDef == d {
		return
	}
	var menu uintptr
	if d != nil {
		menu = newMenu(procCreateMenu, d.items)
		if menu == 0 {
			return
		}
	}
	// SetMenu can synchronously report the new client size to the app.
	old, oldDef := w.menu, w.menuDef
	w.menu, w.menuDef = menu, d
	if w.geomPhase.fullScreenStyleActive() {
		if old != 0 {
			call(procDestroyMenu, old)
		}
		return
	}
	if call(procSetMenu, w.hwnd, menu) == 0 {
		w.menu, w.menuDef = old, oldDef
		if menu != 0 {
			call(procDestroyMenu, menu)
		}
		return
	}
	if old != 0 {
		call(procDestroyMenu, old)
	}
	if !w.closed {
		call(procDrawMenuBar, w.hwnd)
	}
}

// trackMenu runs the system's modal keyboard or mouse menu command. On
// return its WM_COMMAND has been sent or queued. A window message posted
// behind it releases the old HMENU and command table, even if an earlier
// Post requests another SetMenus between loop exit and command delivery.
func (w *window) trackMenu(wParam, lParam uintptr) uintptr {
	w.menuHolds++
	done := true
	result := w.runWindowMenu(func() uintptr {
		done = false
		result := w.def(wmSysCommand, wParam, lParam)
		// If the queue is full, dispatch its pending commands with the old
		// table here. Otherwise the missing completion message would leave
		// this window unable to replace its menu. Even a filtered peek can
		// retrieve WM_QUIT; leave it for the enclosing loop.
		if !w.closed && !postMessage(w.hwnd, wmAmbiMenuDone, 0, 0) {
			var m msg
			for !w.closed && peekMessage(&m, w.hwnd, wmCommand, wmCommand, pmRemove) {
				if m.message == wmQuit {
					call(procPostQuitMessage, m.wParam)
					break
				}
				call(procDispatchMessageW, uintptr(unsafe.Pointer(&m)))
			}
			done = true
		}
		return result
	})
	if done && !w.closed {
		w.finishMenuCommand()
	}
	return result
}

func (w *window) finishMenuCommand() {
	if w.menuHolds > 0 {
		w.menuHolds--
		w.syncMenu()
	}
	if !w.closed && w.menuHolds == 0 && w.p.menuWindow != w {
		w.finishWebMenuFocus()
	}
}

// runWindowMenu keeps the owner alive until the native modal call returns.
// The helper window continues to dispatch Posts and frame ticks in the meantime.
func (w *window) runWindowMenu(track func() uintptr) uintptr {
	p := w.p
	p.menuWindow = w
	w.borrowWebFocusForMenu()
	var result uintptr
	if w.canOpenMenu() && !w.webOwnsFocus(call(procWebGetFocus)) {
		result = track()
	}
	p.menuWindow = nil
	if w.closed {
		w.webMenuFocus = menuWebFocusIdle
		p.scheduleDestroyFlush()
	}
	return result
}
