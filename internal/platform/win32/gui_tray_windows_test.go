//go:build windows

package win32

import (
	"fmt"
	"image"
	"image/color"
	"reflect"
	"testing"
	"time"
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
	"golang.org/x/sys/windows"
)

func TestNotifyIconDataSize(t *testing.T) {
	want := uintptr(976) // NOTIFYICONDATAW on 64-bit Windows
	if unsafe.Sizeof(uintptr(0)) == 4 {
		want = 956
	}
	if got := unsafe.Sizeof(notifyIconData{}); got != want {
		t.Errorf("notifyIconData is %d bytes, want %d", got, want)
	}
}

type trayRecorder struct {
	activated int
	selected  []string
}

func (r *trayRecorder) Activated()             { r.activated++ }
func (r *trayRecorder) MenuSelected(id string) { r.selected = append(r.selected, id) }

// menuLog describes the items of a menu as "Title checked", "Sub (2
// items)", "-" (a separator).
func menuLog(menu uintptr) []string {
	var out []string
	for i := range int(int32(call(procGetMenuItemCount, menu))) {
		state := call(procGetMenuState, menu, uintptr(i), mfByPosition)
		if state&mfSeparator != 0 {
			out = append(out, "-")
			continue
		}
		buf := make([]uint16, 64)
		n := call(procGetMenuStringW, menu, uintptr(i), uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)), mfByPosition)
		s := windows.UTF16ToString(buf[:n])
		if state&mfGrayed != 0 {
			s += " grayed"
		}
		if state&mfChecked != 0 {
			s += " checked"
		}
		if state&mfPopup != 0 {
			s += fmt.Sprintf(" (%d items)", state>>8&0xff)
		}
		out = append(out, s)
	}
	return out
}

func TestWin32Tray(t *testing.T) {
	var last *tray
	var lastRecorder *trayRecorder
	runHarness(t, func(h *harness) {
		p := h.p
		h.useLayout(layoutUS)
		w := h.open(platform.WindowOptions{Title: "tray", Width: 200, Height: 120}, &recorder{})
		h.place(w, 100, 100)
		h.activate(w)

		icon := image.NewNRGBA(image.Rect(0, 0, 32, 32))
		for i := range 32 {
			icon.SetNRGBA(i, i, color.NRGBA{R: 255, A: 255})
		}
		spec := platform.TraySpec{Icon: icon, Tooltip: "Ambi & tray", Menu: []platform.MenuItem{
			{ID: "first", Title: "First"},
			{Separator: true},
			{Title: "Sub", Items: []platform.MenuItem{
				{ID: "inner", Title: "Inner", Kind: platform.MenuItemCheckbox, Checked: true},
				{ID: "radio-on", Title: "Radio On", Kind: platform.MenuItemRadio, Checked: true},
				{ID: "radio-off", Title: "Radio Off", Kind: platform.MenuItemRadio},
			}},
			{ID: "off", Title: "Off", Disabled: true},
			{ID: "last", Title: "Save & quit"},
		}}
		rec := &trayRecorder{}
		var tr *tray
		var helper uintptr
		h.do(func() {
			pt, err := p.NewTray(spec, rec)
			if err != nil {
				t.Errorf("NewTray: %v", err)
				return
			}
			tr, helper = pt.(*tray), p.helper
			if tr.icon == 0 {
				t.Errorf("no icon (size %d)", tr.iconSize)
			}
			if !tr.added || !tr.notify(nimModify) {
				t.Errorf("icon not in the notification area")
			}
		})
		if tr == nil {
			h.fatalf("no tray")
		}
		spec.Menu[2].Items[0].ID = "changed" // the tray keeps its own copy

		notify := func(event uintptr) { notifyTray(helper, tr, event) }
		openMenu := func(event uintptr) uintptr {
			h.t.Helper()
			notify(event)
			return h.waitWindow("tray menu", classMenu, 0)
		}
		closed := func() {
			h.t.Helper()
			deadline := time.Now().Add(10 * time.Second)
			for h.menuMode() {
				if time.Now().After(deadline) {
					h.fatalf("tray menu still open")
				}
				time.Sleep(10 * time.Millisecond)
			}
		}
		choose := func(event uintptr, want string, keys ...uint16) {
			h.t.Helper()
			openMenu(event)
			for _, k := range keys {
				h.press(k)
			}
			closed()
			h.do(func() {
				if n := len(rec.selected); want == "" && n != 0 || want != "" && (n != 1 || rec.selected[0] != want) {
					t.Errorf("keys %v: selected %q, want %q", keys, rec.selected, want)
				}
				rec.selected = nil
			})
		}

		note("== menu")
		menu := openMenu(ninSelect)
		h.do(func() {
			hmenu := sendMessage(menu, mnGetHMenu, 0, 0)
			want := []string{"First", "-", "Sub (3 items)", "Off grayed", "Save && quit"}
			if got := menuLog(hmenu); !reflect.DeepEqual(got, want) {
				t.Errorf("menu %q, want %q", got, want)
			}
			sub := call(procGetSubMenu, hmenu, 2)
			if got := menuLog(sub); !reflect.DeepEqual(got, []string{"Inner checked", "Radio On checked", "Radio Off"}) {
				t.Errorf("submenu %q", got)
			}
			for _, tc := range []struct {
				pos     int
				radio   bool
				checked bool
			}{
				{0, false, true},
				{1, true, true},
				{2, true, false},
			} {
				info := getMenuItemInfo(t, sub, tc.pos)
				if got := info.typ&mftRadioCheck != 0; got != tc.radio {
					t.Errorf("tray submenu pos %d MFT_RADIOCHECK = %v, want %v", tc.pos, got, tc.radio)
				}
				if got := info.state&mfsChecked != 0; got != tc.checked {
					t.Errorf("tray submenu pos %d MFS_CHECKED = %v, want %v", tc.pos, got, tc.checked)
				}
			}
		})
		h.press(vkDown)
		h.press(vkReturn)
		closed()
		h.do(func() {
			if !reflect.DeepEqual(rec.selected, []string{"first"}) {
				t.Errorf("selected %q", rec.selected)
			}
			rec.selected = nil
		})
		choose(wmContextMenu, "last", vkUp, vkReturn)
		choose(ninKeySelect, "inner", vkDown, vkDown, vkRight, vkReturn)
		choose(wmContextMenu, "", vkEscape)

		// With Activate the primary click activates; the secondary click
		// opens the menu.
		note("== activate")
		spec.Activate = true
		h.do(func() { tr.Update(spec) })
		notify(ninSelect)
		h.waitFor("Activated", func() bool { return rec.activated == 1 })
		// Enter reports NIN_KEYSELECT twice.
		notify(ninKeySelect)
		notify(ninKeySelect)
		h.waitFor("Activated", func() bool { return rec.activated >= 2 })
		choose(wmContextMenu, "", vkEscape)
		h.do(func() {
			if rec.activated != 2 {
				t.Errorf("activated %d times, want 2: the repeated NIN_KEYSELECT activated again", rec.activated)
			}
		})

		// A restarted Explorer gets the icon again.
		note("== taskbar created")
		h.do(func() {
			tr.notify(nimDelete)
			sendMessage(helper, uintptr(p.taskbarCreated), 0, 0)
			if !tr.added || !tr.notify(nimModify) {
				t.Errorf("icon not added again after TaskbarCreated")
			}
		})

		// Close closes the menu and removes the icon.
		note("== close")
		openMenu(wmContextMenu)
		h.do(func() { tr.Close() })
		closed()
		h.do(func() {
			if rec.selected != nil || rec.activated != 2 {
				t.Errorf("after Close: selected %q, activated %d", rec.selected, rec.activated)
			}
			if tr.notify(nimModify) || len(p.trays) != 0 {
				t.Errorf("icon still there after Close (%d trays)", len(p.trays))
			}
		})

		// Quit closes the menu; the trays left are removed.
		note("== quit")
		lastRecorder = &trayRecorder{}
		h.do(func() {
			pt, err := p.NewTray(spec, lastRecorder)
			if err != nil {
				t.Errorf("NewTray: %v", err)
				return
			}
			last = pt.(*tray)
		})
		if last == nil {
			return
		}
		notifyTray(helper, last, wmContextMenu)
		h.waitWindow("tray menu", classMenu, 0)
		p.Quit()
	})
	if last != nil && (!last.closed || lastRecorder.selected != nil) {
		t.Errorf("after Run: closed %v, selected %q", last.closed, lastRecorder.selected)
	}
}

// notifyTray posts a notification as Explorer sends them: the low word of
// lParam is the event, the high word the icon; wParam is the anchor point.
func notifyTray(helper uintptr, t *tray, event uintptr) {
	postMessage(helper, wmAmbiTray, 300|200<<16, event|uintptr(uint16(t.id))<<16)
}
