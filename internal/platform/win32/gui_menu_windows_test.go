//go:build windows

package win32

import (
	"slices"
	"testing"
	"time"
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
	"golang.org/x/sys/windows"
)

var (
	testGetMenu          = user32.NewProc("GetMenu")
	testGetMenuItemID    = user32.NewProc("GetMenuItemID")
	testGetMenuItemInfoW = user32.NewProc("GetMenuItemInfoW")
	testGetMenuItemRect  = user32.NewProc("GetMenuItemRect")
	testGetGuiResources  = user32.NewProc("GetGuiResources")
)

func TestMenuItemInfoSize(t *testing.T) {
	want := uintptr(80) // MENUITEMINFOW on 64-bit Windows
	if unsafe.Sizeof(uintptr(0)) == 4 {
		want = 48
	}
	if got := unsafe.Sizeof(menuItemInfo{}); got != want {
		t.Errorf("menuItemInfo is %d bytes, want %d", got, want)
	}
}

func getMenuItemInfo(t *testing.T, menu uintptr, pos int) menuItemInfo {
	t.Helper()
	info := menuItemInfo{
		size: uint32(unsafe.Sizeof(menuItemInfo{})),
		mask: miimFType | miimState | miimID,
	}
	if call(testGetMenuItemInfoW, menu, uintptr(pos), 1, uintptr(unsafe.Pointer(&info))) == 0 {
		t.Fatalf("GetMenuItemInfoW(%#x, %d) failed", menu, pos)
	}
	return info
}

func TestWin32MenuItemKinds(t *testing.T) {
	runHarness(t, func(h *harness) {
		w := h.open(platform.WindowOptions{Title: "Menu kinds", Width: 420, Height: 200}, &recorder{})
		h.do(func() {
			h.p.SetMenus([]platform.Menu{{Title: "View", Items: []platform.MenuItem{
				{ID: "plain", Title: "Plain"},
				{ID: "box-off", Title: "Box Off", Kind: platform.MenuItemCheckbox},
				{ID: "box-on", Title: "Box On", Kind: platform.MenuItemCheckbox, Checked: true},
				{ID: "radio-off", Title: "Radio Off", Kind: platform.MenuItemRadio},
				{ID: "radio-on", Title: "Radio On", Kind: platform.MenuItemRadio, Checked: true},
			}}}, nil)
			view := call(procGetSubMenu, call(testGetMenu, w.hwnd), 0)
			cases := []struct {
				pos     int
				radio   bool
				checked bool
			}{
				{0, false, false},
				{1, false, false},
				{2, false, true},
				{3, true, false},
				{4, true, true},
			}
			for _, tc := range cases {
				info := getMenuItemInfo(t, view, tc.pos)
				if got := info.typ&mftRadioCheck != 0; got != tc.radio {
					t.Errorf("pos %d MFT_RADIOCHECK = %v, want %v (fType=%#x)", tc.pos, got, tc.radio, info.typ)
				}
				if got := info.state&mfsChecked != 0; got != tc.checked {
					t.Errorf("pos %d MFS_CHECKED = %v, want %v (fState=%#x)", tc.pos, got, tc.checked, info.state)
				}
			}
		})
	})
}

func TestWin32MenuBarWindows(t *testing.T) {
	runHarness(t, func(h *harness) {
		h.useLayout(layoutUS)
		opts := platform.WindowOptions{Title: "Menu bar", Width: 460, Height: 230, Resizable: true}
		r := &recorder{}
		w := h.open(opts, r)
		toolRecorder := &recorder{consume: map[string]bool{"o": true}}
		tool := h.open(platform.WindowOptions{Title: "Tool", Width: 200, Height: 150, NoMenuBar: true}, toolRecorder)
		menus := []platform.Menu{
			{Title: "File && Tools", Items: []platform.MenuItem{
				{ID: "open", Title: "打开 & 打印…", Key: "mod-o", KeyLabel: "Ctrl+O"},
				{Separator: true},
				{ID: "save", Title: "另存为…", Key: "mod-shift-s", KeyLabel: "Ctrl+Shift+S"},
			}},
			{Title: "View", Items: []platform.MenuItem{{ID: "refresh", Title: "Refresh", KeyLabel: "F5"}}},
		}
		checkMenu := func(hwnd uintptr, title string) {
			t.Helper()
			bar := call(testGetMenu, hwnd)
			if got := menuLog(bar); !slices.Equal(got, []string{title + " (3 items)", "View (1 items)"}) {
				t.Errorf("window %#x menu %q", hwnd, got)
			}
			file := call(procGetSubMenu, bar, 0)
			if got := menuLog(file); !slices.Equal(got, []string{"打开 && 打印…\tCtrl+O", "-", "另存为…\tCtrl+Shift+S"}) {
				t.Errorf("File menu %q", got)
			}
			view := call(procGetSubMenu, bar, 1)
			if got := menuLog(view); !slices.Equal(got, []string{"Refresh\tF5"}) {
				t.Errorf("View menu %q", got)
			}
			if ids := [3]uintptr{call(testGetMenuItemID, file, 0), call(testGetMenuItemID, file, 2), call(testGetMenuItemID, view, 0)}; ids != [3]uintptr{1, 2, 3} {
				t.Errorf("item command IDs %v", ids)
			}
		}
		checkResize := func() {
			t.Helper()
			c := clientRect(w.hwnd)
			s := w.scale()
			want := [3]float32{float32(c.width()) / s, float32(c.height()) / s, s}
			if len(r.resized) == 0 || r.resized[len(r.resized)-1] != want {
				t.Errorf("Resized %v for client %v", r.resized, want)
			}
			r.resized = nil
		}
		var outer, initial rect
		h.do(func() {
			if !w.HasNativeMenuBar() || tool.HasNativeMenuBar() {
				t.Error("unexpected native menu policy before SetMenus")
			}
			if call(testGetMenu, tool.hwnd) != 0 {
				t.Error("tool window opened with a menu")
			}
			outer, initial = windowRect(w.hwnd), clientRect(w.hwnd)
			r.resized = nil
			h.p.SetMenus(menus, nil)
			checkMenu(w.hwnd, "File &&&& Tools")
			if windowRect(w.hwnd) != outer || clientRect(w.hwnd).height() >= initial.height() {
				t.Errorf("attaching the bar: outer %v, client %v (was %v, %v)", windowRect(w.hwnd), clientRect(w.hwnd), outer, initial)
			}
			checkResize()
		})
		opts.MinWidth, opts.MinHeight = opts.Width, opts.Height
		next := h.open(opts, &recorder{})
		h.do(func() {
			checkMenu(next.hwnd, "File &&&& Tools")
			if call(testGetMenu, w.hwnd) == call(testGetMenu, next.hwnd) {
				t.Error("two windows share an HMENU")
			}
			c := clientRect(next.hwnd)
			if c.width() != physical(opts.Width, next.scale()) || c.height() != physical(opts.Height, next.scale()) {
				t.Errorf("new window client %v, requested %v x %v at scale %v", c, opts.Width, opts.Height, next.scale())
			}
			var limits minMaxInfo
			sendMessage(next.hwnd, wmGetMinMaxInfo, 0, uintptr(unsafe.Pointer(&limits)))
			wr := windowRect(next.hwnd)
			if limits.minTrackSize != (point{wr.width(), wr.height()}) {
				t.Errorf("minimum outer size %v for requested client %v, want %v", limits.minTrackSize, c, wr)
			}
			// A synthetic DPI change exercises the suggested-rectangle
			// path even on a single-monitor guest.
			dpi := next.dpi
			higher := dpi * 3 / 2
			want := rect{0, 0, physical(opts.MinWidth, scaleForDPI(higher)), physical(opts.MinHeight, scaleForDPI(higher))}
			call(procAdjustWindowRectExForDpi, uintptr(unsafe.Pointer(&want)), next.style, 1, 0, uintptr(higher))
			larger := rect{wr.left, wr.top, wr.left + want.width(), wr.top + want.height()}
			sendMessage(next.hwnd, wmDPIChanged, uintptr(higher|higher<<16), uintptr(unsafe.Pointer(&larger)))
			sendMessage(next.hwnd, wmGetMinMaxInfo, 0, uintptr(unsafe.Pointer(&limits)))
			if windowRect(next.hwnd) != larger || limits.minTrackSize != (point{want.width(), want.height()}) {
				t.Errorf("at DPI %d outer %v, minimum %v, want %v", higher, windowRect(next.hwnd), limits.minTrackSize, larger)
			}
			sendMessage(next.hwnd, wmDPIChanged, uintptr(dpi|dpi<<16), uintptr(unsafe.Pointer(&wr)))
			resources := func() uintptr {
				const grUserObjects = 1
				return call(testGetGuiResources, uintptr(windows.CurrentProcess()), grUserObjects)
			}
			// Measure steady-state updates with the same number of menus.
			updated := slices.Clone(menus)
			updated[0].Title = "Updated"
			h.p.SetMenus(updated, nil)
			before := resources()
			for range 12 {
				h.p.SetMenus(menus, nil)
				h.p.SetMenus(updated, nil)
			}
			if after := resources(); before == 0 || after > before {
				t.Errorf("USER objects before %d, after %d", before, after)
			}
			checkMenu(w.hwnd, "Updated")
			checkMenu(next.hwnd, "Updated")
			if call(testGetMenu, tool.hwnd) != 0 {
				t.Error("SetMenus installed a menu on the tool window")
			}
		})

		h.activate(tool)
		h.press(vkLMenu)
		h.press(vkF10)
		h.press('O', vkLControl)
		h.sentinel(toolRecorder)
		h.do(func() {
			keys := keyLog(toolRecorder.keys)
			if h.menuMode() || !slices.Contains(keys, "+alt") || !slices.Contains(keys, "+f10") || !slices.Contains(keys, "+C-o") {
				t.Errorf("tool window menu mode %v, keys %v", h.menuMode(), keys)
			}
		})

		h.activate(w)
		h.do(func() {
			r.resized = nil
			h.p.SetMenus(nil, nil)
			if !w.HasNativeMenuBar() || tool.HasNativeMenuBar() {
				t.Error("unexpected native menu policy after clearing menus")
			}
			if call(testGetMenu, w.hwnd) != 0 || call(testGetMenu, next.hwnd) != 0 {
				t.Error("clearing the menus left a menu bar attached")
			}
			if windowRect(w.hwnd) != outer || clientRect(w.hwnd) != initial {
				t.Errorf("clearing the bar: outer %v, client %v (want %v, %v)", windowRect(w.hwnd), clientRect(w.hwnd), outer, initial)
			}
			checkResize()
		})
		h.press(vkLMenu)
		h.sentinel(r)

		h.do(func() {
			h.p.SetMenus([]platform.Menu{
				{Title: "First long menu"}, {Title: "Second long menu"}, {Title: "Third long menu"},
				{Title: "Fourth long menu"}, {Title: "Fifth long menu"}, {Title: "Sixth long menu"},
			}, nil)
			wide := clientRect(w.hwnd)
			// Keep the outer height fixed and force multiple rows.
			r.resized = nil
			call(procSetWindowPos, w.hwnd, 0, 0, 0, uintptr(physical(150, w.scale())), uintptr(outer.height()), swpNoMove|swpNoZOrder|swpNoActivate)
			narrow := clientRect(w.hwnd)
			if narrow.height() >= wide.height() || windowRect(w.hwnd).height() != outer.height() {
				t.Errorf("menu wrap: wide client %v, narrow client %v, outer %v", wide, narrow, windowRect(w.hwnd))
			}
			t.Logf("menu wrap: client height %d to %d px at DPI %d, monitors %d", wide.height(), narrow.height(), w.dpi, call(procGetSystemMetrics, 80 /* SM_CMONITORS */))
			checkResize()
		})
		// The wrapped rows occupy more than the entire requested client
		// height. A short proposed rectangle cannot measure them all.
		narrow := h.open(platform.WindowOptions{Width: 180, MinWidth: 180, Height: 40, MinHeight: 40, Resizable: true}, &recorder{})
		h.do(func() {
			c, s := clientRect(narrow.hwnd), narrow.scale()
			if c.width() != physical(180, s) || c.height() != physical(40, s) {
				t.Errorf("new window with a wrapped bar: client %v, want 180 x 40 at scale %v", c, s)
			}
			var limits minMaxInfo
			sendMessage(narrow.hwnd, wmGetMinMaxInfo, 0, uintptr(unsafe.Pointer(&limits)))
			wr := windowRect(narrow.hwnd)
			if limits.minTrackSize != (point{wr.width(), wr.height()}) {
				t.Errorf("minimum with a wrapped bar %v, want %v", limits.minTrackSize, wr)
			}
		})
	})
}

func TestWin32MenuBarSubmenus(t *testing.T) {
	runHarness(t, func(h *harness) {
		w := h.open(platform.WindowOptions{Title: "Submenus", Width: 460, Height: 230}, &recorder{})
		h.do(func() {
			var selected []string
			h.p.SetMenus([]platform.Menu{{Title: "File", Items: []platform.MenuItem{
				{Title: "Recent", Items: []platform.MenuItem{
					{ID: "recent.open", Title: "Open", Checked: true, KeyLabel: "Ctrl+O"},
					{ID: "recent.locked", Title: "Locked", Disabled: true},
				}},
				{Title: "Unavailable", Disabled: true, Items: []platform.MenuItem{
					{ID: "unavailable.item", Title: "Hidden", Disabled: true},
				}},
				{Title: "Empty", Disabled: true, Items: []platform.MenuItem{}},
			}}}, func(id string) { selected = append(selected, id) })

			file := call(procGetSubMenu, call(testGetMenu, w.hwnd), 0)
			if got := menuLog(file); !slices.Equal(got, []string{"Recent (2 items)", "Unavailable grayed (1 items)", "Empty grayed (0 items)"}) {
				t.Errorf("File menu = %q", got)
			}
			recent, unavailable, empty := call(procGetSubMenu, file, 0), call(procGetSubMenu, file, 1), call(procGetSubMenu, file, 2)
			if recent == 0 || unavailable == 0 || empty == 0 {
				t.Errorf("submenu handles: Recent %#x, Unavailable %#x, Empty %#x", recent, unavailable, empty)
				return
			}
			if got := menuLog(recent); !slices.Equal(got, []string{"Open\tCtrl+O checked", "Locked grayed"}) {
				t.Errorf("Recent menu = %q", got)
			}
			if got := menuLog(unavailable); !slices.Equal(got, []string{"Hidden grayed"}) {
				t.Errorf("Unavailable menu = %q", got)
			}
			sendMessage(w.hwnd, wmCommand, call(testGetMenuItemID, recent, 0), 0)
			if !slices.Equal(selected, []string{"recent.open"}) {
				t.Errorf("WM_COMMAND callbacks = %v", selected)
			}
		})
	})
}

func TestWin32MenuBarKeyboard(t *testing.T) {
	runHarness(t, func(h *harness) {
		h.useLayout(layoutUS)
		r := &recorder{consume: map[string]bool{"f": true, "f10": true}}
		w := h.open(platform.WindowOptions{Title: "Menu keyboard", Width: 300, Height: 200}, r)
		h.activate(w)
		var selected []string
		h.do(func() {
			h.p.SetMenus([]platform.Menu{{Title: "File", Items: []platform.MenuItem{
				{ID: "open", Title: "Open"}, {ID: "save", Title: "Save"},
			}}}, func(id string) { selected = append(selected, id) })
			// Accelerator and control notifications can have the same low
			// word as a menu item.
			sendMessage(w.hwnd, wmCommand, 1<<16|1, 0)
			sendMessage(w.hwnd, wmCommand, 1, w.hwnd)
			if len(selected) != 0 {
				t.Errorf("non-menu WM_COMMAND selected %q", selected)
			}
		})
		h.press('F', vkLMenu)
		h.press(vkF1 + 9)
		h.sentinel(r)
		h.do(func() {
			keys := keyLog(r.keys)
			if !slices.Contains(keys, `+A-f"f"`) || !slices.Contains(keys, "+f10") || len(selected) != 0 || h.menuMode() {
				t.Errorf("consumed Alt+F and F10: keys %v, selected %v, menu mode %v", keys, selected, h.menuMode())
			}
			clear(r.consume)
			r.keys = nil
		})

		h.press(vkF1 + 9)
		h.waitFor("F10 menu mode", h.menuMode)
		h.press(vkEscape)
		h.sentinel(r)

		h.press(vkLMenu)
		h.waitFor("Alt menu mode", h.menuMode)
		h.press(vkDown)
		h.waitWindow("File popup", classMenu, 0)
		h.press(vkDown)
		h.press(vkReturn)
		h.waitFor("Save selected", func() bool { return len(selected) != 0 })
		h.do(func() {
			if !slices.Equal(selected, []string{"save"}) {
				t.Errorf("Alt, Down, Down, Enter selected %q", selected)
			}
			selected, r.keys = nil, nil
		})

		// Windows matches the first letter even without an explicit
		// mnemonic, once the application lets that key through.
		h.press('F', vkLMenu)
		h.waitWindow("Alt+F File popup", classMenu, 0)
		h.press(vkHome)
		h.press(vkReturn)
		h.waitFor("Open selected", func() bool { return len(selected) > 0 })
		h.do(func() {
			if !slices.Equal(selected, []string{"open"}) {
				t.Errorf("Alt+F menu selected %q", selected)
			}
			r.keys, selected = nil, nil
			// MNC_CLOSE makes the unmatched letter silent. The default
			// MNC_IGNORE would beep but would also pass the input check.
			if result := sendMessage(w.hwnd, wmMenuChar, 'z', call(testGetMenu, w.hwnd)); result != 1<<16 {
				t.Errorf("WM_MENUCHAR = %#x, want MNC_CLOSE", result)
			}
		})
		h.press('Z', vkLMenu)
		h.sentinel(r)
		h.do(func() {
			if h.menuMode() || len(selected) != 0 || !slices.Contains(keyLog(r.keys), `+A-z"z"`) {
				t.Errorf("unmatched Alt+Z: menu mode %v, selected %q, keys %v", h.menuMode(), selected, keyLog(r.keys))
			}
		})
	})
}

func TestWin32MenuBarTracking(t *testing.T) {
	var r, last recorder
	runHarness(t, func(h *harness) {
		w := h.open(platform.WindowOptions{Width: 300, Height: 200}, &r)
		h.place(w, 100, 100)
		h.do(func() {
			// Keep other windows from covering the menu bar under the
			// injected pointer if the window loses the foreground.
			call(procSetWindowPos, w.hwnd, hwndTopmost, 0, 0, 0, 0, swpNoMove|swpNoSize|swpNoActivate)
		})
		h.activate(w)
		var selected []string
		install := func(id string) {
			h.p.SetMenus([]platform.Menu{{Title: "File", Items: []platform.MenuItem{{ID: id, Title: id}}}},
				func(item string) { selected = append(selected, id+"/"+item) })
		}
		h.do(func() { install("old") })
		openPopup := func(owner *window) {
			t.Helper()
			h.ensureForeground(owner)
			h.press(vkLMenu)
			h.waitFor("menu bar", h.menuMode)
			h.press(vkDown)
			h.waitWindow("File popup", classMenu, 0)
		}
		// Start the first loop with the mouse. Native keyboard and mouse
		// selection use different system commands to enter menu tracking.
		clickFirstItem := func(owner, menu uintptr) {
			t.Helper()
			var item rect
			h.do(func() { call(testGetMenuItemRect, owner, menu, 0, uintptr(unsafe.Pointer(&item))) })
			if item.width() <= 0 || item.height() <= 0 {
				h.fatalf("GetMenuItemRect(%#x) returned %v", menu, item)
			}
			pt := point{(item.left + item.right) / 2, (item.top + item.bottom) / 2}
			h.moveTo(pt)
			if owner == w.hwnd {
				if foreground := call(procGetForegroundWindow); foreground != owner {
					t.Logf("foreground changed to %s before the menu click; reactivating", describe(foreground))
					h.activate(w)
				}
				if under := windowFromPoint(pt); under != owner {
					h.fatalf("menu point %v is over %s; want %s", pt, describe(under), describe(owner))
				}
			}
			h.click(platform.PointerButtonPrimary)
		}
		clickFirstItem(w.hwnd, call(testGetMenu, w.hwnd))
		popup := h.findWindow(classMenu, 0, 5*time.Second)
		if popup == 0 {
			// The window can lose the foreground before the press arrives
			// (see ensureForeground), and the press goes elsewhere. Click
			// once more with the window in front.
			var held bool
			h.do(func() { held = holdsForeground(w) })
			if held {
				h.fatalf("no File popup after click; %s", h.threadState())
			}
			t.Logf("no File popup after click and the window lost the foreground; clicking again; %s", h.threadState())
			keepTrace()
			h.activate(w)
			if h.menuMode() {
				h.press(vkEscape)
				h.waitFor("menu dismissal", func() bool { return !h.menuMode() }, h.threadState)
			}
			clickFirstItem(w.hwnd, call(testGetMenu, w.hwnd))
			popup = h.waitWindow("File popup after the second click", classMenu, 0)
		}
		submenu := sendMessage(popup, mnGetHMenu, 0, 0)
		h.do(func() {
			install("new")
			r.frames = nil
			w.RequestFrame()
		})
		h.waitFor("frame inside menu loop", func() bool { return h.menuMode() && len(r.frames) > 0 })
		clickFirstItem(0, submenu)
		h.waitFor("old menu command", func() bool { return len(selected) > 0 })
		h.do(func() {
			if !slices.Equal(selected, []string{"old/old"}) {
				t.Errorf("selection after replacement %q, want old/old", selected)
			}
		})
		openPopup(w)
		h.press(vkReturn)
		h.waitFor("replacement command", func() bool { return len(selected) >= 2 })
		h.do(func() {
			if !slices.Equal(selected, []string{"old/old", "new/new"}) {
				t.Errorf("selections %q", selected)
			}
		})

		openPopup(w)
		h.do(func() {
			install("pending")
			w.Close()
		})
		h.waitFor("closed menu owner", func() bool { return r.closed == 1 && !h.menuMode() && call(procIsWindow, w.hwnd) == 0 })
		next := h.open(platform.WindowOptions{Width: 300, Height: 200}, &last)
		h.activate(next)
		openPopup(next)
		h.p.Quit()
	})
	if r.closed != 1 || last.closed != 1 {
		t.Errorf("menu owners received %d and %d Closed callbacks", r.closed, last.closed)
	}
}
