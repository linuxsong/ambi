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

		// 6. Non-modal owned child restores minimized owner on Activate without revealing hidden ancestors.
		ownedRestore := h.open(platform.WindowOptions{
			Title: "Owned Restore", Width: 240, Height: 160, Parent: parent, Kind: platform.WindowKindUtility,
		}, &recorder{})
		h.do(func() { parent.Minimize() })
		h.waitFor("parent minimized before non-modal Activate", func() bool {
			return call(procIsIconic, parent.hwnd) != 0
		})
		h.activate(ownedRestore)
		h.waitFor("non-modal owned Activate restored minimized parent", func() bool {
			return call(procIsIconic, parent.hwnd) == 0 && holdsForeground(ownedRestore)
		})
		h.do(func() { ownedRestore.Close() })
		h.waitFor("ownedRestore destroyed", func() bool { return ownedRestore.destroyed })

		// Hidden ancestor stays hidden when a child activates.
		hiddenRoot := h.open(platform.WindowOptions{Title: "Hidden Root", Width: 300, Height: 200, Hidden: true}, &recorder{})
		childOfHidden := h.open(platform.WindowOptions{Title: "Child Of Hidden", Width: 220, Height: 140, Parent: hiddenRoot}, &recorder{})
		h.activate(childOfHidden)
		h.do(func() {
			if !hiddenRoot.hidden || call(procIsWindowVisible, hiddenRoot.hwnd) != 0 {
				h.t.Errorf("hidden ancestor was revealed by child Activate")
			}
			childOfHidden.Close()
			hiddenRoot.Close()
		})
		h.waitFor("hiddenRoot tree destroyed", func() bool { return childOfHidden.destroyed && hiddenRoot.destroyed })

		// 7. Root -> MidNone -> M1(WindowModalityWindow): bounce (including WM_NCLBUTTONDBLCLK) and minimize wake cross non-modal intermediate.
		h.activate(parent)
		midNone := h.open(platform.WindowOptions{Title: "Mid None", Width: 360, Height: 240, Parent: parent}, &recorder{})
		h.place(midNone, 220, 160)
		h.activate(midNone)
		deepModal := h.open(platform.WindowOptions{
			Title: "Deep Modal", Width: 220, Height: 140,
			Parent: midNone, Kind: platform.WindowKindDialog, Modal: platform.WindowModalityWindow,
		}, &recorder{})
		h.do(func() {
			parent.SetModalBlocked(true)
			midNone.SetModalBlocked(true)
		})
		h.activate(deepModal)

		distractor := h.open(platform.WindowOptions{Title: "Distractor", Width: 200, Height: 140}, &recorder{})
		h.place(distractor, 740, 120)
		h.activate(distractor)
		h.do(func() {
			sendMessage(parent.hwnd, wmSetCursor, parent.hwnd, win32CursorLParam(htError, wmNCLButtonDblClk))
		})
		h.waitFor("Root -> MidNone -> M1 double-click bounce reactivates deepModal", func() bool {
			return holdsForeground(deepModal)
		})
		h.do(func() { distractor.Close() })
		h.waitFor("distractor destroyed", func() bool { return distractor.destroyed })

		h.do(func() {
			parent.SetModalBlocked(false)
			midNone.SetModalBlocked(false)
			parent.Minimize()
		})
		h.waitFor("parent minimized for multi-hop owner wake", func() bool {
			return call(procIsIconic, parent.hwnd) != 0
		})
		h.activate(deepModal)
		h.waitFor("deepModal Activate restored root across MidNone", func() bool {
			return call(procIsIconic, parent.hwnd) == 0 && holdsForeground(deepModal)
		})
		h.do(func() {
			deepModal.Close()
			midNone.Close()
		})
		h.waitFor("deepModal and midNone destroyed", func() bool { return deepModal.destroyed && midNone.destroyed })

		// 8. Non-hidden WindowModalityWindow opened while owner is minimized restores owner during NewWindow.
		h.activate(parent)
		h.do(func() { parent.Minimize() })
		h.waitFor("parent minimized before visible modal NewWindow", func() bool {
			return call(procIsIconic, parent.hwnd) != 0
		})
		visibleModal := h.open(platform.WindowOptions{
			Title: "Visible Modal Wake", Width: 240, Height: 150,
			Parent: parent, Kind: platform.WindowKindDialog, Modal: platform.WindowModalityWindow,
		}, &recorder{})
		h.waitFor("non-hidden modal NewWindow restored minimized parent", func() bool {
			return call(procIsIconic, parent.hwnd) == 0 && call(procIsWindowVisible, visibleModal.hwnd) != 0
		})
		h.do(func() { visibleModal.Close() })
		h.waitFor("visibleModal destroyed", func() bool { return visibleModal.destroyed })

		// 9. Dual sibling modals under one owner: closing top sibling transfers focus to remaining sibling.
		h.activate(parent)
		sib1 := h.open(platform.WindowOptions{
			Title: "Sibling Modal 1", Width: 260, Height: 160,
			Parent: parent, Kind: platform.WindowKindDialog, Modal: platform.WindowModalityWindow,
		}, &recorder{})
		sib2 := h.open(platform.WindowOptions{
			Title: "Sibling Modal 2", Width: 220, Height: 140,
			Parent: parent, Kind: platform.WindowKindDialog, Modal: platform.WindowModalityWindow,
		}, &recorder{})
		h.do(func() { parent.SetModalBlocked(true) })
		h.activate(sib2)
		h.do(func() { sib2.Close() })
		h.waitFor("closing sib2 hands foreground to remaining sib1 while parent stays disabled", func() bool {
			return sib2.destroyed && holdsForeground(sib1) && call(procIsWindowEnabled, parent.hwnd) == 0
		})
		h.do(func() {
			parent.SetModalBlocked(false)
			sib1.Close()
		})
		h.waitFor("closing sib1 returns foreground to parent", func() bool {
			return sib1.destroyed && holdsForeground(parent)
		})

		// 10. Focused child Hide() hands foreground to direct visible owner, or skips hidden mid to root ancestor.
		hideChild := h.open(platform.WindowOptions{Title: "Hide Child", Width: 240, Height: 150, Parent: parent}, &recorder{})
		h.activate(hideChild)
		h.do(func() { hideChild.Hide() })
		h.waitFor("Hide hands foreground directly to parent", func() bool {
			return hideChild.hidden && holdsForeground(parent)
		})
		h.do(func() { hideChild.Close() })
		h.waitFor("hideChild destroyed", func() bool { return hideChild.destroyed })

		midHide := h.open(platform.WindowOptions{Title: "Hidden Mid", Width: 260, Height: 160, Parent: parent, Hidden: true}, &recorder{})
		leafHide := h.open(platform.WindowOptions{Title: "Leaf Hide", Width: 220, Height: 140, Parent: midHide}, &recorder{})
		h.activate(leafHide)
		h.do(func() { leafHide.Hide() })
		h.waitFor("Hide skips hidden mid ancestor and hands foreground to parent", func() bool {
			return leafHide.hidden && holdsForeground(parent)
		})
		h.do(func() {
			leafHide.Close()
			midHide.Close()
		})
		h.waitFor("leafHide and midHide destroyed", func() bool { return leafHide.destroyed && midHide.destroyed })
	})
}

func TestWin32ModalBlockedStateAndMenuGuards(t *testing.T) {
	runHarness(t, func(h *harness) {
		h.useLayout(layoutUS)
		w := h.open(platform.WindowOptions{
			Title: "Guarded Owner", Width: 480, Height: 320, Resizable: true,
			TitleBar: platform.TitleBarOverlay,
		}, &recorder{})
		h.place(w, 140, 120)
		h.activate(w)

		// Open system menu on overlay title bar, then verify SetModalBlocked(true) ends it.
		h.do(func() { w.TitleBarGesture(platform.TitleBarSecondaryClick, 24, 12) })
		h.waitFor("overlay system menu active", func() bool {
			return h.p.menuWindow == w
		})
		h.do(func() { w.SetModalBlocked(true) })
		h.waitFor("SetModalBlocked(true) closed native menu", func() bool {
			return h.p.menuWindow == nil && !h.menuMode()
		})

		// While modalBlocked, menu opening, maximize, toggle, move/size, and entering full-screen are blocked.
		h.do(func() {
			if w.canOpenMenu() {
				h.t.Errorf("canOpenMenu() = true while modalBlocked")
			}
			w.SetMaximized(true)
			w.ToggleMaximize()
			sendMessage(w.hwnd, wmSysCommand, scMaximize, 0)
			if got := w.State(); got != platform.WindowStateNormal {
				h.t.Errorf("State() after blocked maximize attempts = %v, want Normal", got)
			}
			w.SetFullScreen(true)
			if got := w.State(); got != platform.WindowStateNormal {
				h.t.Errorf("State() after blocked SetFullScreen(true) = %v, want Normal", got)
			}
		})

		// Maximized window blocked by modal must reject SetMaximized(false) and SC_RESTORE.
		h.do(func() {
			w.SetModalBlocked(false)
			w.SetMaximized(true)
		})
		h.waitFor("window maximized before blocking", func() bool {
			return w.State() == platform.WindowStateMaximized
		})
		h.do(func() {
			w.SetModalBlocked(true)
			w.SetMaximized(false)
			sendMessage(w.hwnd, wmSysCommand, scRestore, 0)
			if got := w.State(); got != platform.WindowStateMaximized {
				h.t.Errorf("blocked maximized window changed state to %v, want Maximized", got)
			}
			w.SetModalBlocked(false)
			w.SetMaximized(false)
		})
		h.waitFor("window restored to Normal", func() bool {
			return w.State() == platform.WindowStateNormal
		})

		// Full-screen window blocked by modal must still permit SetFullScreen(false).
		h.do(func() { w.SetFullScreen(true) })
		h.waitFor("window entered FullScreen", func() bool {
			return w.State() == platform.WindowStateFullScreen
		})
		h.do(func() {
			w.SetModalBlocked(true)
			w.SetFullScreen(false)
		})
		h.waitFor("SetFullScreen(false) succeeded while modalBlocked", func() bool {
			return w.State() == platform.WindowStateNormal
		})
		h.do(func() { w.SetModalBlocked(false) })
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

		// Unrelated COM file dialog on w2 must not suppress modal bounce on w1 -> modal1.
		modal1 := h.open(platform.WindowOptions{
			Title: "Doc 1 Modal", Width: 220, Height: 140,
			Parent: w1, Kind: platform.WindowKindDialog, Modal: platform.WindowModalityWindow,
		}, &recorder{})
		h.do(func() { w1.SetModalBlocked(true) })
		h.activate(w2)
		bc := h.openFiles(platform.OpenOptions{Title: "Doc 2 Dialog", Parent: w2})
		h.waitWindow("doc2 open dialog", classDialog, w2.hwnd)
		h.do(func() {
			if w1.ownsDialogOwner() {
				h.t.Errorf("w1 reported ownsDialogOwner=true for w2's file dialog")
			}
			sendMessage(w1.hwnd, wmSetCursor, w1.hwnd, win32CursorLParam(htError, wmLButtonDown))
		})
		h.waitFor("modal1 reactivated despite unrelated file dialog on w2", func() bool {
			return holdsForeground(modal1)
		})
		h.dialogDo(func(d comObject) { d.closeDialog() })
		if r := h.result(bc); r.err != nil {
			t.Fatalf("doc2 OpenFiles cancel err = %v", r.err)
		}
		h.do(func() {
			w1.SetModalBlocked(false)
			modal1.Close()
		})
		h.waitFor("modal1 destroyed", func() bool { return modal1.destroyed })

		// Parent==nil fallback must not attach a file dialog to a modalBlocked active window.
		h.activate(w1)
		h.do(func() { w1.SetModalBlocked(true) })
		nc := h.openFiles(platform.OpenOptions{Title: "Fallback Unbound"})
		nilDlg := h.waitWindow("fallback open dialog", classDialog, 0)
		h.do(func() {
			if got := call(procGetWindow, nilDlg, gwOwner); got == w1.hwnd {
				h.t.Errorf("Parent==nil dialog attached to modalBlocked w1 %#x", w1.hwnd)
			}
		})
		h.dialogDo(func(d comObject) { d.closeDialog() })
		if r := h.result(nc); r.err != nil {
			t.Fatalf("fallback OpenFiles cancel err = %v", r.err)
		}
		h.do(func() { w1.SetModalBlocked(false) })

		// Closing an owner directly while a COM file dialog is bound to it cancels the dialog cleanly.
		wClose := h.open(platform.WindowOptions{Title: "Closing Owner", Width: 300, Height: 200}, &recorder{})
		h.activate(wClose)
		cc := h.openFiles(platform.OpenOptions{Title: "Close Bound", Parent: wClose})
		h.waitWindow("closing-owner dialog", classDialog, wClose.hwnd)
		h.do(func() { wClose.Close() })
		if r := h.result(cc); r.paths != nil || r.err != nil {
			t.Fatalf("owner-close file dialog = (%q, %v), want canceled nil", r.paths, r.err)
		}
		h.waitFor("wClose destroyed after closing with active dialog", func() bool {
			return wClose.destroyed
		})
	})
}
