//go:build windows

package win32

import (
	"math"
	"slices"
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestWin32OwnerDialogAndUtilityWindowBehaviors(t *testing.T) {
	runHarness(t, func(h *harness) {
		h.useLayout(layoutUS)

		// 1. Owned child window tracks GW_OWNER and hides/restores when owner minimizes.
		parentRec := &recorder{}
		parent := h.open(platform.WindowOptions{
			Title: "Modal Owner", Width: 520, Height: 360, Resizable: true,
		}, parentRec)
		h.place(parent, 160, 120)
		h.activate(parent)

		ownedRec := &recorder{}
		owned := h.open(platform.WindowOptions{
			Title: "Owned Regular", Width: 260, Height: 180, Resizable: true, Parent: parent,
		}, ownedRec)
		h.do(func() {
			if got := call(procGetWindow, owned.hwnd, gwOwner); got != parent.hwnd {
				h.t.Errorf("owned GW_OWNER = %#x, want parent %#x", got, parent.hwnd)
			}
			if owned.parent != parent || !slices.Contains(parent.children, owned) {
				h.t.Errorf("parent/children link missing after NewWindow")
			}
		})

		h.do(func() { parent.Minimize() })
		h.waitFor("owner minimized and owned hidden", func() bool {
			return call(procIsIconic, parent.hwnd) != 0 && call(procIsWindowVisible, owned.hwnd) == 0
		})
		h.activate(parent)
		h.waitFor("owner and owned restored", func() bool {
			return call(procIsIconic, parent.hwnd) == 0 && call(procIsWindowVisible, owned.hwnd) != 0
		})
		h.do(func() { owned.Close() })
		h.waitFor("owned destroyed", func() bool { return owned.destroyed })

		// 2. WindowKindUtility gets WS_EX_TOOLWINDOW, drops min/max boxes, and exposes close-only overlay controls.
		tool := h.open(platform.WindowOptions{
			Title: "Inspector", Width: 240, Height: 180, Resizable: true,
			Parent: parent, Kind: platform.WindowKindUtility, TitleBar: platform.TitleBarOverlay,
		}, &recorder{})
		h.do(func() {
			ex := call(procGetWindowLongPtrW, tool.hwnd, gwlExStyle)
			if ex&wsExToolWindow == 0 {
				h.t.Errorf("utility GW_EXSTYLE = %#x, want WS_EX_TOOLWINDOW", ex)
			}
			st := call(procGetWindowLongPtrW, tool.hwnd, gwlStyle)
			if st&(wsMinimizeBox|wsMaximizeBox) != 0 {
				h.t.Errorf("utility style = %#x, want no min/max boxes", st)
			}
			_, right, _ := tool.DrawnControls()
			if !slices.Equal(right, []platform.WindowControl{platform.WindowControlClose}) {
				h.t.Errorf("utility overlay controls = %v, want [Close]", right)
			}
			if got := call(procGetWindow, tool.hwnd, gwOwner); got != parent.hwnd {
				h.t.Errorf("utility GW_OWNER = %#x, want %#x", got, parent.hwnd)
			}
		})
		h.do(func() { tool.Close() })
		h.waitFor("tool destroyed", func() bool { return tool.destroyed })

		// 3. WindowKindDialog: no min/max boxes, blocks maximize/minimize, centers over parent, closes without dropping owner foreground.
		h.activate(parent)
		dlg := h.open(platform.WindowOptions{
			Title: "Confirm Dialog", Width: 260, Height: 160,
			Parent: parent, Kind: platform.WindowKindDialog, Modal: platform.WindowModalityWindow,
		}, &recorder{})
		h.activate(dlg)
		h.do(func() {
			st := call(procGetWindowLongPtrW, dlg.hwnd, gwlStyle)
			if st&(wsMinimizeBox|wsMaximizeBox) != 0 {
				h.t.Errorf("dialog style = %#x, want no min/max boxes", st)
			}
			pr := windowRect(parent.hwnd)
			dr := windowRect(dlg.hwnd)
			pcx := float64(pr.left+pr.right) / 2
			pcy := float64(pr.top+pr.bottom) / 2
			dcx := float64(dr.left+dr.right) / 2
			dcy := float64(dr.top+dr.bottom) / 2
			if math.Abs(pcx-dcx) > 4 || math.Abs(pcy-dcy) > 4 {
				h.t.Errorf("dialog center (%.1f, %.1f) not centered over parent center (%.1f, %.1f) [pr=%+v dr=%+v]",
					dcx, dcy, pcx, pcy, pr, dr)
			}

			dlg.SetMaximized(true)
			dlg.Minimize()
			sendMessage(dlg.hwnd, wmSysCommand, scMaximize, 0)
			if got := dlg.State(); got != platform.WindowStateNormal {
				h.t.Errorf("dialog State() after maximize/minimize attempts = %v, want Normal", got)
			}

			parent.SetModalBlocked(true)
			parent.SetModalBlocked(true) // idempotent repeat
			if call(procIsWindowEnabled, parent.hwnd) != 0 {
				h.t.Errorf("parent enabled after SetModalBlocked(true)")
			}
		})

		// Primary click feedback on disabled parent re-activates the active modal dialog
		// even when another unrelated window currently holds focus.
		other := h.open(platform.WindowOptions{Title: "Other TopLevel", Width: 200, Height: 140}, &recorder{})
		h.place(other, 720, 120)
		h.activate(other)
		h.waitFor("other window took foreground away from modal", func() bool {
			return holdsForeground(other) && !holdsForeground(dlg)
		})
		h.do(func() {
			sendMessage(parent.hwnd, wmSetCursor, parent.hwnd, win32CursorLParam(htError, wmLButtonDown))
		})
		h.waitFor("modal bounce reactivates dialog", func() bool {
			return holdsForeground(dlg)
		})
		h.do(func() { other.Close() })
		h.waitFor("other destroyed", func() bool { return other.destroyed })

		// Re-enabling parent before closing dialog keeps parent foreground instead of dropping behind.
		h.do(func() {
			parent.SetModalBlocked(false)
			if call(procIsWindowEnabled, parent.hwnd) == 0 {
				h.t.Errorf("parent still disabled after SetModalBlocked(false)")
			}
			dlg.Close()
		})
		h.waitFor("parent remains foreground immediately after modal Close", func() bool {
			return dlg.destroyed && holdsForeground(parent)
		})

		// 4. Nested modality: parent -> m1 -> m2 restores foreground step-by-step.
		m1 := h.open(platform.WindowOptions{
			Title: "Modal 1", Width: 300, Height: 220, Parent: parent, Kind: platform.WindowKindDialog, Modal: platform.WindowModalityWindow,
		}, &recorder{})
		h.do(func() { parent.SetModalBlocked(true) })
		h.activate(m1)

		m2 := h.open(platform.WindowOptions{
			Title: "Modal 2", Width: 200, Height: 140, Parent: m1, Kind: platform.WindowKindDialog, Modal: platform.WindowModalityWindow,
		}, &recorder{})
		h.do(func() { m1.SetModalBlocked(true) })
		h.activate(m2)

		h.do(func() {
			m1.SetModalBlocked(false)
			m2.Close()
		})
		h.waitFor("m1 becomes foreground while parent stays disabled", func() bool {
			return m2.destroyed && holdsForeground(m1) && call(procIsWindowEnabled, parent.hwnd) == 0
		})
		h.do(func() {
			parent.SetModalBlocked(false)
			m1.Close()
		})
		h.waitFor("parent regains foreground after m1 closes", func() bool {
			return m1.destroyed && holdsForeground(parent) && call(procIsWindowEnabled, parent.hwnd) != 0
		})

		// 5. Activating a WindowModalityWindow restores a minimized ancestor automatically.
		hiddenModal := h.open(platform.WindowOptions{
			Title: "Hidden Modal", Width: 220, Height: 140, Hidden: true,
			Parent: parent, Kind: platform.WindowKindDialog, Modal: platform.WindowModalityWindow,
		}, &recorder{})
		h.do(func() { parent.Minimize() })
		h.waitFor("parent minimized before modal Activate", func() bool {
			return call(procIsIconic, parent.hwnd) != 0
		})
		h.activate(hiddenModal)
		h.waitFor("hiddenModal restored minimized parent on Activate", func() bool {
			return call(procIsIconic, parent.hwnd) == 0 && holdsForeground(hiddenModal)
		})
		h.do(func() { hiddenModal.Close() })
		h.waitFor("hiddenModal destroyed", func() bool { return hiddenModal.destroyed })
	})
}

func TestWin32FileDialogExplicitParentBinding(t *testing.T) {
	runHarness(t, func(h *harness) {
		h.useLayout(layoutUS)
		w1 := h.open(platform.WindowOptions{Title: "Doc 1", Width: 360, Height: 240}, &recorder{})
		w2 := h.open(platform.WindowOptions{Title: "Doc 2", Width: 360, Height: 240}, &recorder{})
		h.place(w1, 100, 100)
		h.place(w2, 500, 100)

		// Intentionally leave w2 active/foreground while targeting Parent: w1, with
		// w1 pre-blocked as ui does before opening a window-modal file panel.
		h.activate(w2)
		h.do(func() { w1.SetModalBlocked(true) })

		c := h.openFiles(platform.OpenOptions{Title: "Bound Open", Parent: w1})
		dialog := h.waitWindow("explicit-parent open dialog", classDialog, w1.hwnd)
		h.do(func() {
			if got := call(procGetWindow, dialog, gwOwner); got != w1.hwnd {
				h.t.Errorf("dialog GW_OWNER = %#x, want explicit parent w1 %#x", got, w1.hwnd)
			}
			if call(procIsWindowEnabled, w1.hwnd) != 0 {
				h.t.Errorf("w1 remained enabled while file dialog open")
			}
			if call(procIsWindowEnabled, w2.hwnd) == 0 {
				h.t.Errorf("unrelated w2 was disabled by window-scoped file dialog")
			}
		})
		h.press(vkEscape)
		if r := h.result(c); r.err != nil {
			t.Fatalf("explicit-parent OpenFiles cancel err = %v", r.err)
		}

		// While w1.modalBlocked was still true (simulating an outer modal window),
		// runDialog must re-sync IsWindowEnabled(w1) back to disabled after COM finishes.
		h.waitFor("outer modalBlocked preserved after file dialog closes", func() bool {
			return call(procIsWindowEnabled, w1.hwnd) == 0
		})

		// Clearing modalBlocked makes SaveFile restore enabled state and keep w1 foreground cleanly.
		h.do(func() { w1.SetModalBlocked(false) })
		h.activate(w2)
		sc := h.saveFile(platform.SaveOptions{Title: "Bound Save", Parent: w1, Name: "note.txt"})
		saveDlg := h.waitWindow("explicit-parent save dialog", classDialog, w1.hwnd)
		h.do(func() {
			if got := call(procGetWindow, saveDlg, gwOwner); got != w1.hwnd {
				h.t.Errorf("save dialog GW_OWNER = %#x, want w1 %#x", got, w1.hwnd)
			}
		})
		h.press(vkEscape)
		if r := h.result(sc); r.err != nil {
			t.Fatalf("explicit-parent SaveFile cancel err = %v", r.err)
		}
		h.waitFor("w1 enabled and active after SaveFile closes", func() bool {
			return call(procIsWindowEnabled, w1.hwnd) != 0 &&
				(holdsForeground(w1) || onWine())
		})
	})
}
