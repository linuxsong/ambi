//go:build darwin && !ios && arm64

package darwin

import (
	"context"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ebitengine/purego/objc"

	"github.com/linuxsong/ambi/internal/platform"
)

func childNSWindowsOf(parent *window) []objc.ID {
	arr := send(parent.nsWindow, "childWindows")
	if arr == 0 {
		return nil
	}
	n := int(send(arr, "count"))
	out := make([]objc.ID, 0, n)
	for i := range n {
		out = append(out, send(arr, "objectAtIndex:", uint64(i)))
	}
	return out
}

func TestGUIWindowKindStylesAndOverlayInsets(t *testing.T) {
	requireGUI(t)

	dlg := openWindow(t, platform.WindowOptions{
		Title: "ambi dialog", Width: 320, Height: 200, Hidden: true,
		Kind: platform.WindowKindDialog, TitleBar: platform.TitleBarOverlay,
	}, &recorder{})
	util := openWindow(t, platform.WindowOptions{
		Title: "ambi utility", Width: 260, Height: 180, Hidden: true, Resizable: true,
		Kind: platform.WindowKindUtility, TitleBar: platform.TitleBarOverlay,
	}, &recorder{})

	var dlgIsPanel, utilIsPanel bool
	var utilStyle uint64
	var utilFloating, utilHides, utilExcluded bool
	var dlgCloseHidden, dlgMinHidden, dlgZoomHidden bool
	var utilCloseHidden, utilMinHidden, utilZoomHidden bool
	var dlgArea, utilArea platform.TitleBarArea
	var dlgCloseEdge, utilCloseEdge float32
	var dlgRTL, utilRTL bool

	onMain(t, func() {
		panelCls := class("NSPanel")
		dlgIsPanel = sendBool(dlg.nsWindow, "isKindOfClass:", panelCls)
		utilIsPanel = sendBool(util.nsWindow, "isKindOfClass:", panelCls)
		utilStyle = uint64(send(util.nsWindow, "styleMask"))
		utilFloating = sendBool(util.nsWindow, "isFloatingPanel")
		utilHides = sendBool(util.nsWindow, "hidesOnDeactivate")
		utilExcluded = sendBool(util.nsWindow, "isExcludedFromWindowsMenu")

		btnHidden := func(w *window, idx uint64) bool {
			btn := send(w.nsWindow, "standardWindowButton:", idx)
			return btn == 0 || sendBool(btn, "isHidden")
		}
		dlgCloseHidden = btnHidden(dlg, 0)
		dlgMinHidden = btnHidden(dlg, 1)
		dlgZoomHidden = btnHidden(dlg, 2)
		utilCloseHidden = btnHidden(util, 0)
		utilMinHidden = btnHidden(util, 1)
		utilZoomHidden = btnHidden(util, 2)

		visibleEdge := func(w *window) (float32, bool) {
			rtl := send(w.nsWindow, "windowTitlebarLayoutDirection") == layoutRightToLeft
			b0 := send(w.nsWindow, "standardWindowButton:", uint64(0))
			r := msgConvRect(w.view, sel("convertRect:fromView:"), msgRect(b0, sel("frame")), send(b0, "superview"))
			if rtl {
				width, _, _ := w.Size()
				return width - float32(r.Origin.X), true
			}
			return float32(r.Origin.X + r.Size.W), false
		}
		dlgArea = dlg.TitleBarArea()
		utilArea = util.TitleBarArea()
		dlgCloseEdge, dlgRTL = visibleEdge(dlg)
		utilCloseEdge, utilRTL = visibleEdge(util)
	})

	if dlgIsPanel {
		t.Error("WindowKindDialog should use NSWindow rather than NSPanel")
	}
	if !utilIsPanel || utilStyle&styleUtilityWindow == 0 || !utilFloating || !utilHides || !utilExcluded {
		t.Errorf("utility panel traits = isPanel:%v style:%#x floating:%v hidesOnDeact:%v excluded:%v",
			utilIsPanel, utilStyle, utilFloating, utilHides, utilExcluded)
	}
	if dlgCloseHidden || !dlgMinHidden || !dlgZoomHidden {
		t.Errorf("dialog buttons hidden = close:%v min:%v zoom:%v, want false/true/true",
			dlgCloseHidden, dlgMinHidden, dlgZoomHidden)
	}
	if utilCloseHidden || !utilMinHidden || !utilZoomHidden {
		t.Errorf("utility buttons hidden = close:%v min:%v zoom:%v, want false/true/true",
			utilCloseHidden, utilMinHidden, utilZoomHidden)
	}
	checkInset := func(label string, area platform.TitleBarArea, edge float32, rtl bool) {
		if rtl {
			if area.LeftInset != 0 || !approx(area.RightInset, edge) {
				t.Errorf("%s RTL area %+v does not match single visible close button edge %.2f", label, area, edge)
			}
		} else if !approx(area.LeftInset, edge) || area.RightInset != 0 {
			t.Errorf("%s area %+v does not match single visible close button edge %.2f", label, area, edge)
		}
	}
	checkInset("dialog", dlgArea, dlgCloseEdge, dlgRTL)
	checkInset("utility", utilArea, utilCloseEdge, utilRTL)
}

func TestGUINonModalParentChildLifecycle(t *testing.T) {
	requireVisibleGUI(t)

	parentRec := &recorder{}
	parent := openWindow(t, platform.WindowOptions{
		Title: "ambi parent", Width: 640, Height: 480, Resizable: true,
	}, parentRec)
	waitForKeyWindow(t, parent)

	childRec := &recorder{}
	child := openWindow(t, platform.WindowOptions{
		Title: "ambi hidden child", Width: 260, Height: 160,
		Parent: parent, Kind: platform.WindowKindDialog, Modal: platform.WindowModalityNone, Hidden: true,
	}, childRec)

	var initiallyAttached bool
	var dlgExcluded bool
	onMain(t, func() {
		initiallyAttached = slices.Contains(childNSWindowsOf(parent), child.nsWindow)
		dlgExcluded = sendBool(child.nsWindow, "isExcludedFromWindowsMenu")
	})
	if initiallyAttached {
		t.Fatal("hidden child window must not be attached to parent before Activate")
	}
	if !dlgExcluded {
		t.Error("child dialog should be excluded from Window menu")
	}

	// Showing the child centers it over parent (clamped to screen visibleFrame) and attaches it.
	onMain(t, child.Activate)
	waitForKeyWindow(t, child)

	var attachedAfterShow, childIsParentMatch bool
	var childAboveParent bool
	var childFrame, parentFrame, workArea nsRect
	onMain(t, func() {
		attachedAfterShow = slices.Contains(childNSWindowsOf(parent), child.nsWindow)
		childIsParentMatch = send(child.nsWindow, "parentWindow") == parent.nsWindow
		parentFrame = msgRect(parent.nsWindow, sel("frame"))
		childFrame = msgRect(child.nsWindow, sel("frame"))
		if scr := send(parent.nsWindow, "screen"); scr != 0 {
			workArea = msgRect(scr, sel("visibleFrame"))
		}
		ordered := send(gui.nsApp, "orderedWindows")
		pIdx, cIdx := -1, -1
		for i := range int(send(ordered, "count")) {
			w := send(ordered, "objectAtIndex:", uint64(i))
			if w == child.nsWindow {
				cIdx = i
			}
			if w == parent.nsWindow {
				pIdx = i
			}
		}
		childAboveParent = cIdx >= 0 && pIdx >= 0 && cIdx < pIdx
	})
	if !attachedAfterShow || !childIsParentMatch {
		t.Fatalf("attached=%v parentMatch=%v", attachedAfterShow, childIsParentMatch)
	}
	if !childAboveParent {
		t.Error("expected non-modal child window ordered above parent")
	}
	wantFrame := macCenterFrameOverParent(parentFrame, childFrame.Size, workArea)
	if !macRectsApproxEqual(childFrame, wantFrame) {
		t.Errorf("centered child frame = %+v, want %+v", childFrame, wantFrame)
	}

	// Hide detaches and orders out; Activate restores attachment.
	onMain(t, func() {
		parent.Hide()
		child.Hide()
	})
	waitState(t, parent, "parent hidden", 2*time.Second, func(s windowState) bool { return !s.visible })
	onMain(t, func() {
		parent.Activate()
		child.Activate()
	})
	waitState(t, parent, "parent visible", 2*time.Second, func(s windowState) bool { return s.visible })
	waitState(t, child, "child visible", 2*time.Second, func(s windowState) bool { return s.visible })
	var attachedAfterRestore bool
	onMain(t, func() {
		attachedAfterRestore = slices.Contains(childNSWindowsOf(parent), child.nsWindow)
	})
	if !attachedAfterRestore {
		t.Fatal("child window did not re-attach after parent/child Activate")
	}

	// Closing parent cleans up attachment cleanly.
	onMain(t, parent.Close)
	waitFor(t, "parent closed", 2*time.Second, func() (ok bool) {
		parentRec.get(func() { ok = parentRec.closed > 0 })
		return ok
	})
}

func TestGUINativeSheetLifecycleAndNesting(t *testing.T) {
	requireVisibleGUI(t)

	parentRec := &recorder{}
	parent := openWindow(t, platform.WindowOptions{
		Title: "ambi sheet parent", Width: 600, Height: 420, Resizable: true,
	}, parentRec)
	waitForKeyWindow(t, parent)

	// Hidden sheet on hidden parent waits for both to become visible.
	hiddenParent := openWindow(t, platform.WindowOptions{
		Title: "ambi hidden parent", Width: 480, Height: 320, Hidden: true,
	}, &recorder{})
	hiddenSheet := openWindow(t, platform.WindowOptions{
		Title: "ambi deferred sheet", Width: 300, Height: 160,
		Parent: hiddenParent, Kind: platform.WindowKindDialog, Modal: platform.WindowModalityWindow,
	}, &recorder{})
	var earlySheetAttached objc.ID
	var hiddenSheetExcluded bool
	onMain(t, func() {
		earlySheetAttached = send(hiddenParent.nsWindow, "attachedSheet")
		hiddenSheetExcluded = sendBool(hiddenSheet.nsWindow, "isExcludedFromWindowsMenu")
	})
	if earlySheetAttached != 0 {
		t.Fatal("sheet must not beginSheet on a hidden parent")
	}
	if !hiddenSheetExcluded {
		t.Error("sheet window should be excluded from Window menu")
	}
	onMain(t, hiddenParent.Activate)
	waitFor(t, "deferred sheet attached after parent Activate", 3*time.Second, func() (ok bool) {
		onMain(t, func() { ok = send(hiddenParent.nsWindow, "attachedSheet") == hiddenSheet.nsWindow })
		return ok
	})
	onMain(t, func() {
		hiddenSheet.Close()
		hiddenParent.Close()
	})
	waitFor(t, "deferred sheet closed", 3*time.Second, func() (ok bool) {
		onMain(t, func() { ok = hiddenSheet.destroyed && hiddenParent.destroyed })
		return ok
	})

	// Visible parent + sheet lifecycle, hide/restore, DeferredDestroy, and nesting.
	onMain(t, parent.Activate)
	waitForKeyWindow(t, parent)

	sheet1Rec := &recorder{}
	sheet1 := openWindow(t, platform.WindowOptions{
		Title: "ambi sheet 1", Width: 360, Height: 220,
		Parent: parent, Kind: platform.WindowKindDialog, Modal: platform.WindowModalityWindow,
	}, sheet1Rec)

	var isSheet, sheetParentOK bool
	var attached objc.ID
	waitFor(t, "sheet1 key", 3*time.Second, func() (ok bool) {
		onMain(t, func() {
			isSheet = sendBool(sheet1.nsWindow, "isSheet")
			sheetParentOK = send(sheet1.nsWindow, "sheetParent") == parent.nsWindow
			attached = send(parent.nsWindow, "attachedSheet")
			ok = isSheet && sheetParentOK && attached == sheet1.nsWindow && sendBool(sheet1.nsWindow, "isKeyWindow")
		})
		return ok
	})

	// Hide detaches the sheet; Activate re-attaches it.
	onMain(t, sheet1.Hide)
	waitFor(t, "sheet1 detached after Hide", 3*time.Second, func() (ok bool) {
		onMain(t, func() {
			ok = send(parent.nsWindow, "attachedSheet") == 0 && !sendBool(sheet1.nsWindow, "isVisible")
		})
		return ok
	})
	onMain(t, sheet1.Activate)
	waitFor(t, "sheet1 re-attached after Activate", 3*time.Second, func() (ok bool) {
		onMain(t, func() {
			ok = send(parent.nsWindow, "attachedSheet") == sheet1.nsWindow && sendBool(sheet1.nsWindow, "isKeyWindow")
		})
		return ok
	})

	// Nested sheet attached to sheet1.
	sheet2Rec := &recorder{}
	sheet2 := openWindow(t, platform.WindowOptions{
		Title: "ambi sheet 2", Width: 260, Height: 140,
		Parent: sheet1, Kind: platform.WindowKindDialog, Modal: platform.WindowModalityWindow,
	}, sheet2Rec)
	waitFor(t, "nested sheet2 attached to sheet1", 3*time.Second, func() (ok bool) {
		onMain(t, func() {
			ok = send(sheet1.nsWindow, "attachedSheet") == sheet2.nsWindow && sendBool(sheet2.nsWindow, "isKeyWindow")
		})
		return ok
	})

	// Native sheet hold keeps sheet2 alive until AppKit's sheet completion handler fires.
	var heldDestroyedEarly, heldReleasedAfterEnd bool
	onMain(t, func() {
		sheet2.Close()
		heldDestroyedEarly = sheet2.destroyed
	})
	if heldDestroyedEarly {
		t.Fatal("DeferredDestroy window must not be destroyed before sheet dismissal completes")
	}
	waitFor(t, "sheet2 destroyed after completion handler and focus returns to sheet1", 3*time.Second, func() (ok bool) {
		onMain(t, func() {
			heldReleasedAfterEnd = sheet2.destroyed
			ok = heldReleasedAfterEnd && send(sheet1.nsWindow, "attachedSheet") == 0 && sendBool(sheet1.nsWindow, "isKeyWindow")
		})
		return ok
	})

	// Hiding the parent detaches active sheet; showing parent restores it automatically.
	onMain(t, parent.Hide)
	waitFor(t, "sheet1 detached while parent hidden", 3*time.Second, func() (ok bool) {
		onMain(t, func() {
			ok = !sendBool(parent.nsWindow, "isVisible") && send(parent.nsWindow, "attachedSheet") == 0
		})
		return ok
	})
	onMain(t, parent.Activate)
	waitFor(t, "sheet1 re-attached automatically when parent Activate runs", 3*time.Second, func() (ok bool) {
		onMain(t, func() {
			ok = sendBool(parent.nsWindow, "isVisible") && send(parent.nsWindow, "attachedSheet") == sheet1.nsWindow && sendBool(sheet1.nsWindow, "isKeyWindow")
		})
		return ok
	})

	// Rapidly closing sheet1 then parent immediately during sheet end animation must not crash or strand attachedSheet.
	onMain(t, func() {
		sheet1.Close()
		parent.Close()
	})
	waitFor(t, "rapid sheet1+parent close finishes cleanly", 3*time.Second, func() (ok bool) {
		onMain(t, func() { ok = sheet1.destroyed && parent.destroyed })
		return ok
	})
}

func TestGUIOverlayTitleBarParentAndSheet(t *testing.T) {
	requireVisibleGUI(t)

	parent := openWindow(t, platform.WindowOptions{
		Title: "ambi overlay parent", Width: 560, Height: 380, Resizable: true,
		TitleBar: platform.TitleBarOverlay, TitleBarHeight: platform.TitleBarHeightTall, PlaceWindowControls: true,
	}, &recorder{})
	waitForKeyWindow(t, parent)

	var left, beforeAreaRight float32
	var areaBefore, areaDuring, areaAfter platform.TitleBarArea
	onMain(t, func() {
		l, r := parent.NativeControlBounds()
		if !l.Empty() {
			parent.PlaceControls(platform.Rect{X: 48, Y: 12, W: l.W, H: l.H}, platform.Rect{})
		} else if !r.Empty() {
			parent.PlaceControls(platform.Rect{}, platform.Rect{X: 300, Y: 12, W: r.W, H: r.H})
		}
		areaBefore = parent.TitleBarArea()
		left = areaBefore.LeftInset
		beforeAreaRight = areaBefore.RightInset
	})

	sheet := openWindow(t, platform.WindowOptions{
		Title: "ambi overlay sheet", Width: 340, Height: 200,
		Parent: parent, Kind: platform.WindowKindDialog, Modal: platform.WindowModalityWindow,
		TitleBar: platform.TitleBarOverlay, TitleBarHeight: platform.TitleBarHeightTall, TitleBarCustomHeight: 80,
	}, &recorder{})

	var sheetAttached, sheetToolbarZero, parentCloseBlockedDuring, parentCloseRestoredAfter bool
	var sheetArea platform.TitleBarArea
	var sheetW, sheetH float32
	var placedGroupBefore, placedGroupDuring, placedGroupAfter nsRect
	onMain(t, func() { placedGroupBefore = currentTitleBarButtons(parent) })

	waitFor(t, "overlay sheet shown", 3*time.Second, func() (ok bool) {
		onMain(t, func() {
			sheetAttached = send(parent.nsWindow, "attachedSheet") == sheet.nsWindow
			areaDuring = parent.TitleBarArea()
			sheetArea = sheet.TitleBarArea()
			sheetToolbarZero = send(sheet.nsWindow, "toolbar") == 0
			sheetW, sheetH, _ = sheet.Size()
			placedGroupDuring = currentTitleBarButtons(parent)
			parentCloseBtn := send(parent.nsWindow, "standardWindowButton:", uint64(0))
			parentCloseBlockedDuring = parentCloseBtn != 0 && !sendBool(parentCloseBtn, "isEnabled")
			ok = sheetAttached && sendBool(sheet.nsWindow, "isKeyWindow")
		})
		return ok
	})
	if !parentCloseBlockedDuring {
		t.Error("expected AppKit to disable overlay parent close button while sheet is attached")
	}
	if !sheetToolbarZero || sheetArea != (platform.TitleBarArea{}) {
		t.Errorf("native sheet should suppress overlay chrome: toolbarZero=%v area=%+v", sheetToolbarZero, sheetArea)
	}
	if !approx(sheetW, 340) || !approx(sheetH, 200) {
		t.Errorf("overlay sheet size = %.1fx%.1f, want 340x200", sheetW, sheetH)
	}
	if areaDuring != areaBefore || left != areaBefore.LeftInset || beforeAreaRight != areaBefore.RightInset {
		t.Errorf("parent TitleBarArea changed while sheet open: before=%+v during=%+v", areaBefore, areaDuring)
	}
	if !macRectsApproxEqual(placedGroupDuring, placedGroupBefore) {
		t.Errorf("parent placed controls shifted during sheet: before=%+v during=%+v", placedGroupBefore, placedGroupDuring)
	}

	onMain(t, sheet.Close)
	waitFor(t, "overlay parent restored as key", 3*time.Second, func() (ok bool) {
		onMain(t, func() {
			areaAfter = parent.TitleBarArea()
			placedGroupAfter = currentTitleBarButtons(parent)
			parentCloseBtn := send(parent.nsWindow, "standardWindowButton:", uint64(0))
			parentCloseRestoredAfter = parentCloseBtn != 0 && sendBool(parentCloseBtn, "isEnabled")
			ok = send(parent.nsWindow, "attachedSheet") == 0 && sendBool(parent.nsWindow, "isKeyWindow") && parentCloseRestoredAfter
		})
		return ok
	})
	if areaAfter != areaBefore {
		t.Errorf("parent TitleBarArea after sheet = %+v, want %+v", areaAfter, areaBefore)
	}
	if !macRectsApproxEqual(placedGroupAfter, placedGroupBefore) {
		t.Errorf("parent placed controls shifted after sheet: before=%+v after=%+v", placedGroupBefore, placedGroupAfter)
	}
}

func TestGUIFullScreenParentWithSheetAndUtility(t *testing.T) {
	requireVisibleGUI(t)

	parent := openWindow(t, platform.WindowOptions{
		Title: "ambi fs parent", Width: 620, Height: 420, Resizable: true,
	}, &recorder{})
	waitForKeyWindow(t, parent)
	enterFullScreen(t, parent)

	sheet := openWindow(t, platform.WindowOptions{
		Title: "ambi fs sheet", Width: 340, Height: 200,
		Parent: parent, Kind: platform.WindowKindDialog, Modal: platform.WindowModalityWindow,
	}, &recorder{})
	waitFor(t, "sheet on full-screen parent", 3*time.Second, func() (ok bool) {
		onMain(t, func() {
			ok = send(parent.nsWindow, "attachedSheet") == sheet.nsWindow && sendBool(sheet.nsWindow, "isKeyWindow")
		})
		return ok
	})
	onMain(t, sheet.Close)
	waitFor(t, "sheet closed in full-screen", 3*time.Second, func() (ok bool) {
		onMain(t, func() { ok = send(parent.nsWindow, "attachedSheet") == 0 })
		return ok
	})
	if st := stateOf(t, parent); !st.fullScreen || st.transition {
		t.Fatalf("parent left full-screen unexpectedly after sheet closed: %+v", st)
	}

	util := openWindow(t, platform.WindowOptions{
		Title: "ambi fs utility", Width: 240, Height: 160,
		Parent: parent, Kind: platform.WindowKindUtility,
	}, &recorder{})
	var utilBehavior uint64
	var utilAttached bool
	waitFor(t, "utility visible over full-screen parent", 3*time.Second, func() (ok bool) {
		onMain(t, func() {
			utilBehavior = uint64(send(util.nsWindow, "collectionBehavior"))
			utilAttached = slices.Contains(childNSWindowsOf(parent), util.nsWindow)
			ok = sendBool(util.nsWindow, "isVisible") && utilAttached
		})
		return ok
	})
	if utilBehavior&collectionFullScreenAuxiliary == 0 {
		t.Errorf("utility over parent missing NSWindowCollectionBehaviorFullScreenAuxiliary: %#x", utilBehavior)
	}
	onMain(t, util.Close)
	if st := stateOf(t, parent); !st.fullScreen || st.transition {
		t.Fatalf("parent left full-screen unexpectedly after utility closed: %+v", st)
	}
}

func TestGUIModalWindowBlockedButtonsAndAttention(t *testing.T) {
	requireGUI(t)

	regResizable := openWindow(t, platform.WindowOptions{
		Title: "ambi regular resizable", Width: 300, Height: 200, Resizable: true, Hidden: true,
	}, &recorder{})
	regFixed := openWindow(t, platform.WindowOptions{
		Title: "ambi regular fixed", Width: 300, Height: 200, Resizable: false, Hidden: true,
	}, &recorder{})

	var minBlocked, zoomBlocked, minRestored, zoomRestored bool
	var fixedMinRestored, fixedZoomDisabled bool
	onMain(t, func() {
		regResizable.SetModalBlocked(true)
		minBlocked = !sendBool(send(regResizable.nsWindow, "standardWindowButton:", uint64(1)), "isEnabled")
		zoomBlocked = !sendBool(send(regResizable.nsWindow, "standardWindowButton:", uint64(2)), "isEnabled")

		regResizable.SetModalBlocked(false)
		minRestored = sendBool(send(regResizable.nsWindow, "standardWindowButton:", uint64(1)), "isEnabled")
		zoomRestored = sendBool(send(regResizable.nsWindow, "standardWindowButton:", uint64(2)), "isEnabled")

		regFixed.SetModalBlocked(true)
		regFixed.SetModalBlocked(false)
		fixedMinRestored = sendBool(send(regFixed.nsWindow, "standardWindowButton:", uint64(1)), "isEnabled")
		fixedZoomDisabled = !sendBool(send(regFixed.nsWindow, "standardWindowButton:", uint64(2)), "isEnabled")

		// ModalAttention invokes NSBeep cleanly without panic.
		regResizable.ModalAttention()
	})
	if !minBlocked || !zoomBlocked {
		t.Errorf("SetModalBlocked(true) buttons disabled = min:%v zoom:%v, want true/true", minBlocked, zoomBlocked)
	}
	if !minRestored || !zoomRestored {
		t.Errorf("SetModalBlocked(false) buttons enabled = min:%v zoom:%v, want true/true", minRestored, zoomRestored)
	}
	if !fixedMinRestored || !fixedZoomDisabled {
		t.Errorf("fixed-size window after unblock: minEnabled=%v zoomDisabled=%v, want true/true", fixedMinRestored, fixedZoomDisabled)
	}
}

func TestGUIWindowScopedFilePanels(t *testing.T) {
	requireVisibleGUI(t)

	w1 := openWindow(t, platform.WindowOptions{Title: "ambi file parent 1", Width: 460, Height: 320}, &recorder{})
	w2 := openWindow(t, platform.WindowOptions{Title: "ambi file parent 2", Width: 460, Height: 320}, &recorder{})
	waitFor(t, "both file panel parents visible", 3*time.Second, func() bool {
		return stateOf(t, w1).visible && stateOf(t, w2).visible
	})

	type openRes struct {
		paths []string
		err   error
		main  bool
	}
	type saveRes struct {
		path string
		err  error
		main bool
	}

	open1Ch := make(chan openRes, 2)
	dup1Ch := make(chan error, 1)
	save2Ch := make(chan saveRes, 2)
	ctx2, cancel2 := context.WithCancel(context.Background())
	defer cancel2()

	var p1Sheet, p2Sheet objc.ID
	var dupCallbacks atomic.Int32

	onMain(t, func() {
		gui.OpenFiles(nil, platform.OpenOptions{Parent: w1, Title: "panel 1"}, func(paths []string, err error) {
			dupCallbacks.Add(1)
			open1Ch <- openRes{paths, err, isMainThread()}
		})
		gui.SaveFile(ctx2, platform.SaveOptions{Parent: w2, Title: "panel 2", Name: "out.txt"}, func(path string, err error) {
			save2Ch <- saveRes{path, err, isMainThread()}
		})
		// Same parent rejects concurrent second panel.
		gui.OpenFiles(nil, platform.OpenOptions{Parent: w1, Title: "dup 1"}, func(_ []string, err error) {
			dup1Ch <- err
		})
	})

	select {
	case err := <-dup1Ch:
		if err != errFilePanelShown {
			t.Fatalf("second OpenFiles on same parent err = %v, want %v", err, errFilePanelShown)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("second OpenFiles on same parent did not reject")
	}

	waitFor(t, "both windows attach their own file panel sheets simultaneously", 3*time.Second, func() (ok bool) {
		onMain(t, func() {
			p1Sheet = gui.activeFilePanel(w1.nsWindow)
			p2Sheet = gui.activeFilePanel(w2.nsWindow)
			ok = p1Sheet != 0 && p2Sheet != 0 && p1Sheet != p2Sheet &&
				send(p1Sheet, "sheetParent") == w1.nsWindow &&
				send(p2Sheet, "sheetParent") == w2.nsWindow
		})
		return ok
	})

	// Canceling ctx2 cancels w2's save panel with ErrCanceled while leaving w1 open.
	cancel2()
	select {
	case r := <-save2Ch:
		if r.path != "" || r.err != platform.ErrCanceled || !r.main {
			t.Fatalf("ctx canceled save2 result = %+v, want path=\"\" err=ErrCanceled main=true", r)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("save2 did not report cancellation")
	}

	var w1StillOpen bool
	onMain(t, func() { w1StillOpen = gui.activeFilePanel(w1.nsWindow) != 0 })
	if !w1StillOpen {
		t.Fatal("canceling w2 file panel unexpectedly affected w1 file panel")
	}

	// Closing w1 cancels w1's attached file panel cleanly once without crash.
	onMain(t, w1.Close)
	select {
	case r := <-open1Ch:
		if r.paths != nil || r.err != platform.ErrCanceled || !r.main {
			t.Fatalf("parent close open1 result = %+v, want paths=nil err=ErrCanceled main=true", r)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("open1 did not report cancellation when parent closed")
	}
	time.Sleep(150 * time.Millisecond)
	if n := dupCallbacks.Load(); n != 1 {
		t.Errorf("open1 completion called %d times, want 1", n)
	}
}
