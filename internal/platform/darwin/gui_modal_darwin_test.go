//go:build darwin && !ios && arm64

package darwin

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ebitengine/purego/objc"

	"github.com/linuxsong/ambi/internal/platform"
)

type lockedBuffer struct {
	mu      sync.Mutex
	buf     bytes.Buffer
	token   string
	onToken func()
	fired   bool
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	n, err := b.buf.Write(p)
	var fire func()
	if !b.fired && b.token != "" && strings.Contains(b.buf.String(), b.token) {
		b.fired = true
		fire = b.onToken
	}
	b.mu.Unlock()
	if fire != nil {
		fire()
	}
	return n, err
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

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
	var dlgStyle, utilStyle uint64
	var dlgBeh, utilBeh uint64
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
		dlgStyle = uint64(send(dlg.nsWindow, "styleMask"))
		utilStyle = uint64(send(util.nsWindow, "styleMask"))
		dlgBeh = uint64(send(dlg.nsWindow, "collectionBehavior"))
		utilBeh = uint64(send(util.nsWindow, "collectionBehavior"))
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

	if dlgIsPanel || dlgStyle&styleUtilityWindow != 0 {
		t.Errorf("WindowKindDialog should use NSWindow without utility style: isPanel=%v style=%#x", dlgIsPanel, dlgStyle)
	}
	if dlgBeh&collectionFullScreenMask != collectionFullScreenNone {
		t.Errorf("top-level dialog full-screen behavior = %#x, want exclusive %#x",
			dlgBeh&collectionFullScreenMask, collectionFullScreenNone)
	}
	if !utilIsPanel || utilStyle&styleUtilityWindow == 0 || !utilFloating || !utilHides || !utilExcluded {
		t.Errorf("utility panel traits = isPanel:%v style:%#x floating:%v hidesOnDeact:%v excluded:%v",
			utilIsPanel, utilStyle, utilFloating, utilHides, utilExcluded)
	}
	if utilBeh&collectionFullScreenMask != collectionFullScreenAuxiliary {
		t.Errorf("utility full-screen behavior = %#x, want exclusive %#x",
			utilBeh&collectionFullScreenMask, collectionFullScreenAuxiliary)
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

	// Nested sheet hold checks on top-level async sheet (sheet1) + nested sheet2 focus restore:
	// First check sheet2 releases cleanly and restores key focus to sheet1.
	onMain(t, sheet2.Close)
	waitFor(t, "sheet2 destroyed after completion handler and focus returns to sheet1", 3*time.Second, func() (ok bool) {
		onMain(t, func() {
			ok = sheet2.destroyed && !sheet2.sheetHeld && sheet2.destroyHolds.Load() == 0 &&
				send(sheet1.nsWindow, "attachedSheet") == 0 && sendBool(sheet1.nsWindow, "isKeyWindow")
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

	// DeferredDestroy + native sheet hold keep sheet1 alive across Close() until both
	// AppKit's sheet completion handler and explicit destroy holds release.
	var heldBefore, heldDestroyedEarly, pendingBeforeEnd, heldAfterEnd bool
	var holdsBefore, holdsWithHold, holdsMid, holdsAfter int32
	var releaseExplicit func()
	onMain(t, func() {
		heldBefore = sheet1.sheetHeld
		holdsBefore = sheet1.destroyHolds.Load()
		releaseExplicit = sheet1.HoldDestroy()
		holdsWithHold = sheet1.destroyHolds.Load()
		sheet1.Close()
		heldDestroyedEarly = sheet1.destroyed
		pendingBeforeEnd = sheet1.destroyPending
		holdsMid = sheet1.destroyHolds.Load()
	})
	if !heldBefore || holdsBefore != 1 || holdsWithHold != 2 || heldDestroyedEarly || !pendingBeforeEnd || holdsMid < 1 {
		t.Fatalf("sheet1 hold state before/during Close = heldBefore:%v holdsBefore:%d holdsWithHold:%d destroyed:%v pending:%v holdsMid:%d",
			heldBefore, holdsBefore, holdsWithHold, heldDestroyedEarly, pendingBeforeEnd, holdsMid)
	}
	onMain(t, releaseExplicit)
	waitFor(t, "sheet1 destroyed after completion handler and explicit hold release", 3*time.Second, func() (ok bool) {
		onMain(t, func() {
			heldAfterEnd = sheet1.sheetHeld
			holdsAfter = sheet1.destroyHolds.Load()
			ok = sheet1.destroyed && !heldAfterEnd && holdsAfter == 0 &&
				send(parent.nsWindow, "attachedSheet") == 0 && sendBool(parent.nsWindow, "isKeyWindow")
		})
		return ok
	})

	// Rapidly closing an active sheet then parent immediately during sheet end animation must not crash or strand attachedSheet.
	rapidSheet := openWindow(t, platform.WindowOptions{
		Title: "ambi rapid sheet", Width: 260, Height: 140,
		Parent: parent, Kind: platform.WindowKindDialog, Modal: platform.WindowModalityWindow,
	}, &recorder{})
	waitFor(t, "rapidSheet attached", 3*time.Second, func() (ok bool) {
		onMain(t, func() { ok = send(parent.nsWindow, "attachedSheet") == rapidSheet.nsWindow })
		return ok
	})
	onMain(t, func() {
		rapidSheet.Close()
		parent.Close()
	})
	waitFor(t, "rapid sheet+parent close finishes cleanly", 3*time.Second, func() (ok bool) {
		onMain(t, func() { ok = rapidSheet.destroyed && parent.destroyed })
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
	var placedGroupBefore, placedGroupDuring, placedGroupAfter nsRect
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
		placedGroupBefore = currentTitleBarButtons(parent)
	})

	sheet := openWindow(t, platform.WindowOptions{
		Title: "ambi overlay sheet", Width: 340, Height: 200,
		Parent: parent, Kind: platform.WindowKindDialog, Modal: platform.WindowModalityWindow,
		TitleBar: platform.TitleBarOverlay, TitleBarHeight: platform.TitleBarHeightTall, TitleBarCustomHeight: 80,
	}, &recorder{})

	var sheetAttached, sheetToolbarZero, parentCloseBlockedDuring, parentCloseRestoredAfter bool
	var sheetArea platform.TitleBarArea
	var sheetW, sheetH float32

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
		Parent: parent, Kind: platform.WindowKindDialog, Modal: platform.WindowModalityWindow, Hidden: true,
	}, &recorder{})
	var preAttachSheetBeh uint64
	onMain(t, func() {
		preAttachSheetBeh = uint64(send(sheet.nsWindow, "collectionBehavior"))
		sheet.Activate()
	})
	if preAttachSheetBeh&collectionFullScreenMask != collectionFullScreenAuxiliary {
		t.Errorf("sheet pre-attach full-screen behavior = %#x, want exclusive %#x",
			preAttachSheetBeh&collectionFullScreenMask, collectionFullScreenAuxiliary)
	}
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
	if utilBehavior&collectionFullScreenMask != collectionFullScreenAuxiliary {
		t.Errorf("utility over parent full-screen behavior = %#x, want exclusive %#x",
			utilBehavior&collectionFullScreenMask, collectionFullScreenAuxiliary)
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

	// Closing w1 cancels w1's attached file panel cleanly once without crash and empties all slots.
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

	var w1Slot, w2Slot objc.ID
	var slotCount int
	onMain(t, func() {
		w1Slot = gui.activeFilePanel(w1.nsWindow)
		w2Slot = gui.activeFilePanel(w2.nsWindow)
		slotCount = len(gui.filePanels)
	})
	if w1Slot != 0 || w2Slot != 0 || slotCount != 0 {
		t.Fatalf("expected all file panel slots cleared: w1=%d w2=%d count=%d", w1Slot, w2Slot, slotCount)
	}

	// Re-opening a file panel on the same parent w2 after cancellation succeeds without errFilePanelShown.
	ctxReopen, cancelReopen := context.WithCancel(context.Background())
	defer cancelReopen()
	reopenCh := make(chan openRes, 1)
	onMain(t, func() {
		gui.OpenFiles(ctxReopen, platform.OpenOptions{Parent: w2, Title: "reopen w2"}, func(paths []string, err error) {
			reopenCh <- openRes{paths, err, isMainThread()}
		})
	})
	waitFor(t, "reopened file panel attached on w2", 3*time.Second, func() (ok bool) {
		onMain(t, func() {
			p := gui.activeFilePanel(w2.nsWindow)
			ok = p != 0 && send(p, "sheetParent") == w2.nsWindow
		})
		return ok
	})
	cancelReopen()
	select {
	case r := <-reopenCh:
		if r.paths != nil || r.err != platform.ErrCanceled || !r.main {
			t.Fatalf("reopen cancel result = %+v, want ErrCanceled on main", r)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("reopened w2 file panel did not report cancellation")
	}
	onMain(t, func() { slotCount = len(gui.filePanels) })
	if slotCount != 0 {
		t.Fatalf("expected 0 active file panels after reopen cancel, got %d", slotCount)
	}
}

type orderRecorder struct {
	recorder
	mu    *sync.Mutex
	name  string
	order *[]string
}

func (r *orderRecorder) Closed() {
	r.recorder.Closed()
	r.mu.Lock()
	*r.order = append(*r.order, r.name)
	r.mu.Unlock()
}

func TestGUIFilePanelCloseCallbackOrder(t *testing.T) {
	requireVisibleGUI(t)

	var orderMu sync.Mutex
	var closedOrder []string
	openOrderWin := func(opts platform.WindowOptions, name string) *window {
		t.Helper()
		var w *window
		onMain(t, func() {
			pw, err := gui.NewWindow(opts, &orderRecorder{mu: &orderMu, name: name, order: &closedOrder})
			if err != nil {
				panic(err)
			}
			w = pw.(*window)
		})
		t.Cleanup(func() { onMain(t, w.Close) })
		return w
	}

	parent := openOrderWin(platform.WindowOptions{Title: "ambi fp order parent", Width: 420, Height: 300}, "A")
	child := openOrderWin(platform.WindowOptions{
		Title: "ambi fp order child", Width: 300, Height: 200,
		Parent: parent, Kind: platform.WindowKindDialog,
	}, "B")
	other := openWindow(t, platform.WindowOptions{Title: "ambi fp order other", Width: 300, Height: 200}, &recorder{})

	panelDone := make(chan error, 1)
	onMain(t, func() {
		gui.OpenFiles(nil, platform.OpenOptions{Parent: child, Title: "B panel"}, func(_ []string, err error) {
			if !isMainThread() {
				panelDone <- context.DeadlineExceeded
				return
			}
			// Reentrantly close parent inside B's cancel handler; B.Closed must still precede A.Closed.
			parent.Close()
			panelDone <- err
		})
	})
	waitFor(t, "B file panel attached", 3*time.Second, func() (ok bool) {
		onMain(t, func() {
			p := gui.activeFilePanel(child.nsWindow)
			ok = p != 0 && send(p, "sheetParent") == child.nsWindow
		})
		return ok
	})

	onMain(t, child.Close)
	select {
	case err := <-panelDone:
		if err != platform.ErrCanceled {
			t.Fatalf("panel cancel err = %v, want ErrCanceled", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("B file panel callback did not run after B.Close")
	}
	waitFor(t, "both B and A destroyed in child-before-parent order", 3*time.Second, func() (ok bool) {
		onMain(t, func() { ok = child.destroyed && parent.destroyed })
		return ok
	})
	orderMu.Lock()
	gotOrder := slices.Clone(closedOrder)
	orderMu.Unlock()
	if !slices.Equal(gotOrder, []string{"B", "A"}) {
		t.Fatalf("OnClosed order = %v, want [B A]", gotOrder)
	}
	var otherClosed bool
	var slots int
	onMain(t, func() {
		otherClosed = other.closed
		slots = len(gui.filePanels)
	})
	if otherClosed || slots != 0 {
		t.Fatalf("unexpected side effect: otherClosed=%v slots=%d", otherClosed, slots)
	}
}

func TestGUINativeSheetSiblingQueueing(t *testing.T) {
	requireVisibleGUI(t)

	parent := openWindow(t, platform.WindowOptions{Title: "ambi sibling parent", Width: 520, Height: 360}, &recorder{})
	waitForKeyWindow(t, parent)

	sheetB := openWindow(t, platform.WindowOptions{
		Title: "ambi sibling sheet B", Width: 300, Height: 180,
		Parent: parent, Kind: platform.WindowKindDialog, Modal: platform.WindowModalityWindow,
	}, &recorder{})
	waitFor(t, "sheet B active", 3*time.Second, func() (ok bool) {
		onMain(t, func() {
			ok = sheetB.attach == attachSheetActive &&
				send(parent.nsWindow, "attachedSheet") == sheetB.nsWindow &&
				sendBool(sheetB.nsWindow, "isKeyWindow")
		})
		return ok
	})

	sheetC := openWindow(t, platform.WindowOptions{
		Title: "ambi sibling sheet C", Width: 280, Height: 160,
		Parent: parent, Kind: platform.WindowKindDialog, Modal: platform.WindowModalityWindow,
	}, &recorder{})

	var bRemainsAttached, bRemainsKey, cQueued bool
	var cAttach windowAttachState
	onMain(t, func() {
		bRemainsAttached = send(parent.nsWindow, "attachedSheet") == sheetB.nsWindow
		bRemainsKey = sendBool(sheetB.nsWindow, "isKeyWindow")
		cAttach = sheetC.attach
		cQueued = cAttach == attachSheetQueued && !sendBool(sheetC.nsWindow, "isKeyWindow")
	})
	if !bRemainsAttached || !bRemainsKey || !cQueued {
		t.Fatalf("sibling sheet stole presentation/focus while B active: bAttached=%v bKey=%v cAttach=%v cQueued=%v",
			bRemainsAttached, bRemainsKey, cAttach, cQueued)
	}

	// When an external independent top-level window steals key focus and the queued sibling
	// sheet is activated (redirected from clicking parent), focus returns to the active sheet B.
	extWin := openWindow(t, platform.WindowOptions{Title: "ambi sibling external focus", Width: 260, Height: 160}, &recorder{})
	waitForKeyWindow(t, extWin)
	onMain(t, sheetC.Activate)
	waitFor(t, "activating queued sheet C restores key focus to active sheet B", 3*time.Second, func() (ok bool) {
		onMain(t, func() {
			ok = sendBool(sheetB.nsWindow, "isKeyWindow") && !sendBool(extWin.nsWindow, "isKeyWindow") && sheetC.attach == attachSheetQueued
		})
		return ok
	})
	onMain(t, extWin.Close)

	onMain(t, sheetB.Close)
	waitFor(t, "queued sheet C promotes automatically after B closes", 3*time.Second, func() (ok bool) {
		onMain(t, func() {
			ok = sheetB.destroyed && sheetC.attach == attachSheetActive &&
				send(parent.nsWindow, "attachedSheet") == sheetC.nsWindow &&
				sendBool(sheetC.nsWindow, "isKeyWindow")
		})
		return ok
	})

	onMain(t, sheetC.Close)
	waitFor(t, "parent regains key window after C closes", 3*time.Second, func() (ok bool) {
		onMain(t, func() {
			ok = sheetC.destroyed && send(parent.nsWindow, "attachedSheet") == 0 && sendBool(parent.nsWindow, "isKeyWindow")
		})
		return ok
	})
}

func TestGUIFullScreenTransitionSheetAndModalRetry(t *testing.T) {
	requireVisibleGUI(t)

	parent := openWindow(t, platform.WindowOptions{
		Title: "ambi fs transition parent", Width: 560, Height: 380, Resizable: true,
	}, &recorder{})
	waitForKeyWindow(t, parent)

	// Start entering full screen and immediately create a visible Sheet during the transition.
	var sheet *window
	var detachedDuringTransition bool
	onMain(t, func() {
		send(parent.nsWindow, "toggleFullScreen:", objc.ID(0))
	})
	sheet = openWindow(t, platform.WindowOptions{
		Title: "ambi transition sheet", Width: 300, Height: 180,
		Parent: parent, Kind: platform.WindowKindDialog, Modal: platform.WindowModalityWindow,
	}, &recorder{})
	onMain(t, func() {
		detachedDuringTransition = sheet.attach == attachNone && send(parent.nsWindow, "attachedSheet") == 0
	})
	if !detachedDuringTransition {
		t.Fatal("sheet must not beginSheet during full-screen enter transition")
	}

	waitState(t, parent, "entered full screen", fullScreenTimeout, func(s windowState) bool { return s.fullScreen && !s.transition })
	t.Cleanup(func() { leaveFullScreen(t, parent) })
	waitFor(t, "sheet attaches once full-screen enter completes", 3*time.Second, func() (ok bool) {
		onMain(t, func() {
			ok = sheet.attach == attachSheetActive && send(parent.nsWindow, "attachedSheet") == sheet.nsWindow
		})
		return ok
	})
	onMain(t, sheet.Close)
	waitFor(t, "sheet closed before starting full-screen exit", 3*time.Second, func() (ok bool) {
		onMain(t, func() { ok = sheet.destroyed && send(parent.nsWindow, "attachedSheet") == 0 })
		return ok
	})

	// While exiting full screen with queued pendingEnterFullScreen later rejected by modalBlocked,
	// a non-modal child and a deferred exit-transition Sheet both attach once parent settles to idle.
	childDlg := openWindow(t, platform.WindowOptions{
		Title: "ambi transition child", Width: 220, Height: 140,
		Parent: parent, Kind: platform.WindowKindDialog, Modal: platform.WindowModalityNone,
	}, &recorder{})
	waitFor(t, "childDlg attached in full screen", 3*time.Second, func() (ok bool) {
		onMain(t, func() { ok = slices.Contains(childNSWindowsOf(parent), childDlg.nsWindow) })
		return ok
	})

	onMain(t, func() {
		send(parent.nsWindow, "toggleFullScreen:", objc.ID(0))
		parent.pendingAction = pendingEnterFullScreen
		parent.SetModalBlocked(true)
	})
	sheet2 := openWindow(t, platform.WindowOptions{
		Title: "ambi exit transition sheet", Width: 280, Height: 160,
		Parent: parent, Kind: platform.WindowKindDialog, Modal: platform.WindowModalityWindow,
	}, &recorder{})
	waitState(t, parent, "exited full screen with blocked re-enter", fullScreenTimeout, func(s windowState) bool {
		return !s.fullScreen && !s.transition
	})
	waitFor(t, "childDlg and sheet2 attach cleanly after pendingEnterFullScreen rejected by modalBlocked", 3*time.Second, func() (ok bool) {
		onMain(t, func() {
			ok = childDlg.attach == attachChildWindow && slices.Contains(childNSWindowsOf(parent), childDlg.nsWindow) &&
				sheet2.attach == attachSheetActive && send(parent.nsWindow, "attachedSheet") == sheet2.nsWindow
		})
		return ok
	})
	onMain(t, func() {
		parent.SetModalBlocked(false)
		sheet2.Close()
		childDlg.Close()
	})
	waitFor(t, "transition test windows closed", 3*time.Second, func() (ok bool) {
		onMain(t, func() { ok = sheet2.destroyed && childDlg.destroyed })
		return ok
	})
}

func TestGUIUtilityDeactivatesAndRestoresOnAppSwitch(t *testing.T) {
	requireVisibleGUI(t)
	if os.Getenv("AMBI_UTILITY_STEAL_HELPER") == "1" {
		w := openWindow(t, platform.WindowOptions{Title: "ambi steal focus", Width: 200, Height: 120}, &recorder{})
		waitFor(t, "utility peer frontmost", 5*time.Second, func() (ok bool) {
			onMain(t, func() {
				w.Activate()
				activateApp(gui.nsApp)
				ok = frontmostPID() == os.Getpid() && sendBool(gui.nsApp, "isActive") && sendBool(w.nsWindow, "isKeyWindow")
			})
			return ok
		})
		fmt.Println("UTILITY_PEER_READY")
		done := make(chan struct{})
		go func() {
			sc := bufio.NewScanner(os.Stdin)
			for sc.Scan() {
			}
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(15 * time.Second):
		}
		if parentPID, err := strconv.Atoi(os.Getenv("AMBI_UTILITY_PARENT_PID")); err == nil && parentPID > 0 {
			onMain(t, func() {
				if ra := send(class("NSRunningApplication"), "runningApplicationWithProcessIdentifier:", int32(parentPID)); ra != 0 {
					send(gui.nsApp, "yieldActivationToApplication:", ra)
				}
			})
		}
		return
	}

	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	mainWin := openWindow(t, platform.WindowOptions{Title: "ambi main for util", Width: 420, Height: 300}, &recorder{})
	utilWin := openWindow(t, platform.WindowOptions{
		Title: "ambi util deactivate", Width: 240, Height: 160,
		Kind: platform.WindowKindUtility,
	}, &recorder{})
	waitFor(t, "app active and utility visible", 3*time.Second, func() (ok bool) {
		onMain(t, func() {
			ok = sendBool(gui.nsApp, "isActive") && sendBool(mainWin.nsWindow, "isVisible") && sendBool(utilWin.nsWindow, "isVisible")
		})
		return ok
	})
	t.Cleanup(func() {
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			var active bool
			onMain(t, func() {
				if !mainWin.closed {
					mainWin.Activate()
				}
				activateApp(gui.nsApp)
				active = sendBool(gui.nsApp, "isActive")
			})
			if active {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
	})

	cmd := exec.Command(exe, "-test.run=^TestGUIUtilityDeactivatesAndRestoresOnAppSwitch$", "-test.v")
	var childEnv []string
	for _, entry := range os.Environ() {
		if !strings.HasPrefix(entry, "AMBI_ACCESSKIT=") {
			childEnv = append(childEnv, entry)
		}
	}
	childEnv = append(childEnv,
		"AMBI_GUI_TESTS=1",
		"AMBI_UTILITY_STEAL_HELPER=1",
		"AMBI_UTILITY_PARENT_PID="+strconv.Itoa(os.Getpid()),
	)
	cmd.Env = childEnv
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	readyCh := make(chan struct{}, 1)
	stdoutBuf := &lockedBuffer{
		token:   "UTILITY_PEER_READY\n",
		onToken: func() { readyCh <- struct{}{} },
	}
	stderrBuf := &lockedBuffer{}
	cmd.Stdout = stdoutBuf
	cmd.Stderr = stderrBuf
	if err := cmd.Start(); err != nil {
		t.Fatalf("start focus-steal helper: %v", err)
	}
	waitCh := make(chan error, 1)
	go func() { waitCh <- cmd.Wait() }()

	peerLogs := func() string {
		return fmt.Sprintf("stdout=%q stderr=%q", stdoutBuf.String(), stderrBuf.String())
	}

	var stopOnce sync.Once
	var waitErr error
	stopPeer := func() error {
		stopOnce.Do(func() {
			_ = stdin.Close()
			select {
			case waitErr = <-waitCh:
			case <-time.After(3 * time.Second):
				_ = cmd.Process.Kill()
				waitErr = <-waitCh
			}
		})
		return waitErr
	}
	t.Cleanup(func() { _ = stopPeer() })

	// Cooperatively yield activation while the peer takes foreground.
	yieldTicker := time.NewTicker(50 * time.Millisecond)
	defer yieldTicker.Stop()
	readyDeadline := time.NewTimer(10 * time.Second)
	defer readyDeadline.Stop()
waitPeerReady:
	for {
		select {
		case <-readyCh:
			break waitPeerReady
		case err := <-waitCh:
			stopOnce.Do(func() {
				_ = stdin.Close()
				waitErr = err
			})
			t.Fatalf("focus-steal helper exited before UTILITY_PEER_READY (err=%v): %s", err, peerLogs())
		case <-yieldTicker.C:
			onMain(t, func() {
				if ra := send(class("NSRunningApplication"), "runningApplicationWithProcessIdentifier:", int32(cmd.Process.Pid)); ra != 0 {
					send(gui.nsApp, "yieldActivationToApplication:", ra)
				}
			})
		case <-readyDeadline.C:
			err := stopPeer()
			t.Fatalf("timed out waiting for focus-steal helper UTILITY_PEER_READY (err=%v): %s", err, peerLogs())
		}
	}

	windowOnScreen := func(nsWin objc.ID) bool {
		if uint64(send(nsWin, "occlusionState"))&occlusionVisible == 0 {
			return false
		}
		winNums := send(class("NSWindow"), "windowNumbersWithOptions:", uint64(0))
		num := send(class("NSNumber"), "numberWithInteger:", int64(send(nsWin, "windowNumber")))
		return winNums != 0 && sendBool(winNums, "containsObject:", num)
	}

	var diag string
	deactDeadline := time.Now().Add(5 * time.Second)
	for {
		var ok bool
		onMain(t, func() {
			active := sendBool(gui.nsApp, "isActive")
			utilOn := windowOnScreen(utilWin.nsWindow)
			mainOn := windowOnScreen(mainWin.nsWindow)
			ok = !active && !utilOn && mainOn
			if !ok {
				diag = fmt.Sprintf("frontmost=%d self=%d peer=%d isActive=%v util(visible=%v occ=%#x onScreen=%v) main(visible=%v occ=%#x onScreen=%v)",
					frontmostPID(), os.Getpid(), cmd.Process.Pid, active,
					sendBool(utilWin.nsWindow, "isVisible"), uint64(send(utilWin.nsWindow, "occlusionState")), utilOn,
					sendBool(mainWin.nsWindow, "isVisible"), uint64(send(mainWin.nsWindow, "occlusionState")), mainOn)
			}
		})
		if ok {
			break
		}
		if time.Now().After(deactDeadline) {
			t.Fatalf("timed out waiting for utility hides off screen on app deactivate while main window remains visible: %s (%s)", diag, peerLogs())
		}
		time.Sleep(5 * time.Millisecond)
	}

	if err := stopPeer(); err != nil {
		t.Fatalf("focus-steal helper failed: %v (%s)", err, peerLogs())
	}

	restoreDeadline := time.Now().Add(5 * time.Second)
	for {
		var ok bool
		onMain(t, func() {
			mainWin.Activate()
			activateApp(gui.nsApp)
			active := sendBool(gui.nsApp, "isActive")
			utilOn := windowOnScreen(utilWin.nsWindow)
			mainOn := windowOnScreen(mainWin.nsWindow)
			ok = active && utilOn && mainOn
			if !ok {
				diag = fmt.Sprintf("frontmost=%d self=%d isActive=%v util(visible=%v occ=%#x onScreen=%v) main(visible=%v occ=%#x onScreen=%v)",
					frontmostPID(), os.Getpid(), active,
					sendBool(utilWin.nsWindow, "isVisible"), uint64(send(utilWin.nsWindow, "occlusionState")), utilOn,
					sendBool(mainWin.nsWindow, "isVisible"), uint64(send(mainWin.nsWindow, "occlusionState")), mainOn)
			}
		})
		if ok {
			break
		}
		if time.Now().After(restoreDeadline) {
			t.Fatalf("timed out waiting for utility restores automatically on screen after app reactivate: %s", diag)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestGUINestedQueuedSheetDelayedRevealAndRender(t *testing.T) {
	requireVisibleGUI(t)

	// 1. Nested delayed reveal: A -> B(active), A -> C(queued), C -> D(initially hidden -> Activate while queued -> Close B).
	parent := openWindow(t, platform.WindowOptions{Title: "ambi nested reveal parent", Width: 560, Height: 380}, &recorder{})
	waitForKeyWindow(t, parent)

	sheetB := openWindow(t, platform.WindowOptions{
		Title: "ambi nested B", Width: 320, Height: 200,
		Parent: parent, Kind: platform.WindowKindDialog, Modal: platform.WindowModalityWindow,
	}, &recorder{})
	waitFor(t, "sheet B active", 3*time.Second, func() (ok bool) {
		onMain(t, func() {
			ok = sheetB.attach == attachSheetActive && send(parent.nsWindow, "attachedSheet") == sheetB.nsWindow
		})
		return ok
	})

	sheetC := openWindow(t, platform.WindowOptions{
		Title: "ambi nested C", Width: 300, Height: 180,
		Parent: parent, Kind: platform.WindowKindDialog, Modal: platform.WindowModalityWindow,
	}, &recorder{})
	dRec := &recorder{}
	sheetD := openWindow(t, platform.WindowOptions{
		Title: "ambi nested D", Width: 240, Height: 140,
		Parent: sheetC, Kind: platform.WindowKindDialog, Modal: platform.WindowModalityWindow, Hidden: true,
	}, dRec)

	extWin := openWindow(t, platform.WindowOptions{Title: "ambi nested external focus", Width: 260, Height: 160}, &recorder{})
	waitForKeyWindow(t, extWin)

	var dPendingBefore, dNotAttachedBefore bool
	var visCountBefore int
	onMain(t, func() {
		sheetD.Activate()
		sheetD.SetTitle("ambi nested D updated")
		sheetD.Activate()
		sheetD.tick(platform.FrameInfo{})
		dPendingBefore = sheetD.pendingReveal
		dNotAttachedBefore = sheetD.attach == attachNone && send(sheetC.nsWindow, "attachedSheet") == 0
	})
	waitFor(t, "activating queued nested D restores key focus to blocking sheet B", 3*time.Second, func() (ok bool) {
		onMain(t, func() {
			ok = sendBool(sheetB.nsWindow, "isKeyWindow") && !sendBool(extWin.nsWindow, "isKeyWindow")
		})
		return ok
	})
	onMain(t, extWin.Close)
	waitFor(t, "external focus-stealing window closed", 3*time.Second, func() (ok bool) {
		onMain(t, func() { ok = extWin.destroyed })
		return ok
	})
	onMain(t, func() {
		sheetD.tick(platform.FrameInfo{})
		dPendingBefore = dPendingBefore && sheetD.pendingReveal
	})
	dRec.get(func() { visCountBefore = len(dRec.visibility) })
	if !dPendingBefore || !dNotAttachedBefore || visCountBefore != 0 {
		t.Fatalf("queued D.Activate state: pending=%v unattached=%v visBefore=%d, want true/true/0",
			dPendingBefore, dNotAttachedBefore, visCountBefore)
	}

	// Closing B must cascade attach C onto parent, then D onto C, firing VisibilityChanged(true) once and unblocking D frames.
	onMain(t, sheetB.Close)
	waitFor(t, "queued C and nested D both attach with D revealed", 4*time.Second, func() (ok bool) {
		onMain(t, func() {
			ok = sheetB.destroyed &&
				sheetC.attach == attachSheetActive && send(parent.nsWindow, "attachedSheet") == sheetC.nsWindow &&
				sheetD.attach == attachSheetActive && send(sheetC.nsWindow, "attachedSheet") == sheetD.nsWindow &&
				!sheetD.pendingReveal
		})
		return ok
	})
	if gotVis := visibilityOf(dRec); !slices.Equal(gotVis, []bool{true}) {
		t.Fatalf("D VisibilityChanged history = %v, want [true]", gotVis)
	}
	waitFrame(t, sheetD, dRec)

	onMain(t, func() {
		sheetD.Close()
		sheetC.Close()
	})
	waitFor(t, "nested queued sheets closed cleanly", 3*time.Second, func() (ok bool) {
		onMain(t, func() { ok = sheetD.destroyed && sheetC.destroyed })
		return ok
	})

	// 2. Non-modal visible anchor stops upward hidden check on Darwin too:
	// rootHidden(Hidden) -> midVisible(non-modal) -> anchorSheet(Modal: Window) attaches immediately.
	rootHidden := openWindow(t, platform.WindowOptions{Title: "ambi hidden root", Width: 360, Height: 240, Hidden: true}, &recorder{})
	midVisible := openWindow(t, platform.WindowOptions{Title: "ambi visible mid", Width: 320, Height: 220, Parent: rootHidden}, &recorder{})
	anchorSheet := openWindow(t, platform.WindowOptions{
		Title: "ambi anchor sheet", Width: 240, Height: 140,
		Parent: midVisible, Kind: platform.WindowKindDialog, Modal: platform.WindowModalityWindow,
	}, &recorder{})
	waitFor(t, "sheet under visible non-modal child attaches despite hidden root", 3*time.Second, func() (ok bool) {
		onMain(t, func() {
			ok = anchorSheet.attach == attachSheetActive && send(midVisible.nsWindow, "attachedSheet") == anchorSheet.nsWindow
		})
		return ok
	})
	onMain(t, func() {
		anchorSheet.Close()
		midVisible.Close()
		rootHidden.Close()
	})
	waitFor(t, "non-modal anchor subtree closed", 3*time.Second, func() (ok bool) {
		onMain(t, func() { ok = anchorSheet.destroyed && midVisible.destroyed && rootHidden.destroyed })
		return ok
	})
}

func TestGUIFullScreenExitAllowedWhenModalBlocked(t *testing.T) {
	requireVisibleGUI(t)

	win := openWindow(t, platform.WindowOptions{
		Title: "ambi modal blocked fs exit", Width: 560, Height: 380, Resizable: true,
	}, &recorder{})
	waitForKeyWindow(t, win)
	enterFullScreen(t, win)

	// Application-modal blocker window marks win modalBlocked=true; SetFullScreen(false) must still exit cleanly.
	appModal := openWindow(t, platform.WindowOptions{
		Title: "ambi app modal over fs", Width: 280, Height: 160,
		Kind: platform.WindowKindDialog, Modal: platform.WindowModalityApplication,
	}, &recorder{})
	onMain(t, func() {
		win.SetModalBlocked(true)
		win.SetFullScreen(false)
	})
	waitState(t, win, "exited full screen while modalBlocked", fullScreenTimeout, func(s windowState) bool {
		return !s.fullScreen && !s.transition
	})
	onMain(t, func() {
		win.SetModalBlocked(false)
		appModal.Close()
	})
	waitFor(t, "app modal closed", 3*time.Second, func() (ok bool) {
		onMain(t, func() { ok = appModal.destroyed })
		return ok
	})
}

func TestGUINestedSheetRestoreFromMiniaturizedHost(t *testing.T) {
	requireVisibleGUI(t)

	root := openWindow(t, platform.WindowOptions{
		Title: "ambi miniaturized root", Width: 520, Height: 340,
	}, &recorder{})
	waitForKeyWindow(t, root)

	for _, activateVia := range []string{"nested-sheet-C", "middle-sheet-B", "root-host-A"} {
		t.Run(activateVia, func(t *testing.T) {
			onMain(t, func() { send(root.nsWindow, "miniaturize:", objc.ID(0)) })
			waitFor(t, "root miniaturized before creating nested sheets", 3*time.Second, func() (ok bool) {
				onMain(t, func() { ok = sendBool(root.nsWindow, "isMiniaturized") })
				return ok
			})

			sheetB := openWindow(t, platform.WindowOptions{
				Title: "ambi mini sheet B", Width: 320, Height: 200,
				Parent: root, Kind: platform.WindowKindDialog, Modal: platform.WindowModalityWindow,
			}, &recorder{})
			sheetC := openWindow(t, platform.WindowOptions{
				Title: "ambi mini sheet C", Width: 240, Height: 140,
				Parent: sheetB, Kind: platform.WindowKindDialog, Modal: platform.WindowModalityWindow,
			}, &recorder{})

			var detachedWhileMini bool
			onMain(t, func() {
				detachedWhileMini = sheetB.attach == attachNone && sheetC.attach == attachNone &&
					send(root.nsWindow, "attachedSheet") == 0 && send(sheetB.nsWindow, "attachedSheet") == 0
			})
			if !detachedWhileMini {
				t.Fatal("nested sheets must remain unattached while root host is miniaturized")
			}

			switch activateVia {
			case "nested-sheet-C":
				onMain(t, sheetC.Activate)
			case "middle-sheet-B":
				onMain(t, sheetB.Activate)
			case "root-host-A":
				onMain(t, root.Activate)
			}

			waitFor(t, "root deminiaturized and B/C attached in order with C key", 4*time.Second, func() (ok bool) {
				onMain(t, func() {
					ok = !sendBool(root.nsWindow, "isMiniaturized") &&
						sheetB.attach == attachSheetActive && sheetC.attach == attachSheetActive &&
						send(root.nsWindow, "attachedSheet") == sheetB.nsWindow &&
						send(sheetB.nsWindow, "attachedSheet") == sheetC.nsWindow &&
						send(sheetC.nsWindow, "attachedSheet") == 0 &&
						sendBool(sheetC.nsWindow, "isKeyWindow")
				})
				return ok
			})

			onMain(t, sheetC.Close)
			waitFor(t, "closing C leaves B attached and focused", 3*time.Second, func() (ok bool) {
				onMain(t, func() {
					ok = sheetC.destroyed && sheetB.attach == attachSheetActive &&
						send(root.nsWindow, "attachedSheet") == sheetB.nsWindow &&
						send(sheetB.nsWindow, "attachedSheet") == 0 &&
						sendBool(sheetB.nsWindow, "isKeyWindow")
				})
				return ok
			})
			onMain(t, sheetB.Close)
			waitFor(t, "closing B leaves root clean", 3*time.Second, func() (ok bool) {
				onMain(t, func() {
					ok = sheetB.destroyed && send(root.nsWindow, "attachedSheet") == 0 && sendBool(root.nsWindow, "isKeyWindow")
				})
				return ok
			})
		})
	}
}

type fullScreenStateOverrideRecorder struct {
	*recorder
	onStateChanged func()
}

func (r *fullScreenStateOverrideRecorder) StateChanged() {
	r.recorder.StateChanged()
	if r.onStateChanged != nil {
		r.onStateChanged()
	}
}

func TestGUIFullScreenExitSupersededReattachesChildWindow(t *testing.T) {
	requireVisibleGUI(t)

	rec := &fullScreenStateOverrideRecorder{recorder: &recorder{}}
	var parent *window
	onMain(t, func() {
		pw, err := gui.NewWindow(platform.WindowOptions{
			Title: "ambi fs override parent", Width: 560, Height: 380, Resizable: true,
		}, rec)
		if err != nil {
			panic(err)
		}
		parent = pw.(*window)
	})
	t.Cleanup(func() { onMain(t, parent.Close) })
	waitForKeyWindow(t, parent)

	child := openWindow(t, platform.WindowOptions{
		Title: "ambi fs override child", Width: 240, Height: 150,
		Parent: parent, Kind: platform.WindowKindDialog, Modal: platform.WindowModalityNone,
	}, &recorder{})
	waitFor(t, "non-modal child attached before full screen", 3*time.Second, func() (ok bool) {
		onMain(t, func() {
			ok = child.attach == attachChildWindow && slices.Contains(childNSWindowsOf(parent), child.nsWindow)
		})
		return ok
	})

	var overrideQueued atomic.Bool
	rec.onStateChanged = func() {
		if parent.phase == phaseFullScreen && overrideQueued.CompareAndSwap(false, true) {
			parent.app.Post(func() {
				if !parent.closed {
					parent.SetFullScreen(true)
				}
			})
		}
	}

	onMain(t, func() { parent.SetFullScreen(true) })
	waitFor(t, "parent entered phaseEnteringFullScreen and detached child", 3*time.Second, func() (ok bool) {
		onMain(t, func() { ok = parent.phase == phaseEnteringFullScreen && child.attach == attachNone })
		return ok
	})
	onMain(t, func() { parent.SetFullScreen(false) })

	waitState(t, parent, "stayed in full screen after queued override", fullScreenTimeout, func(s windowState) bool {
		return s.fullScreen && !s.transition
	})
	t.Cleanup(func() { leaveFullScreen(t, parent) })

	if !overrideQueued.Load() {
		t.Fatal("expected fullScreenEntered state callback to queue SetFullScreen(true) override")
	}
	waitFor(t, "superseded fullScreenEntered exit closure reattaches non-modal child", 3*time.Second, func() (ok bool) {
		onMain(t, func() {
			ok = parent.pendingAction == pendingNone &&
				child.attach == attachChildWindow &&
				slices.Contains(childNSWindowsOf(parent), child.nsWindow)
		})
		return ok
	})

	onMain(t, child.Close)
	waitFor(t, "child closed before leaving full screen", 3*time.Second, func() (ok bool) {
		onMain(t, func() { ok = child.destroyed })
		return ok
	})
}

func TestGUINestedSheetParentCloseHidden(t *testing.T) {
	requireGUI(t)

	for _, depth := range []int{2, 3} {
		name := fmt.Sprintf("%d-level", depth)
		t.Run(name, func(t *testing.T) {
			root := openWindow(t, platform.WindowOptions{
				Title: "ambi hidden nested root " + name, Width: 420, Height: 280, Hidden: true,
			}, &recorder{})
			sheets := make([]*window, depth)
			parent := root
			for i := range depth {
				s := openWindow(t, platform.WindowOptions{
					Title: fmt.Sprintf("ambi hidden sheet %d", i+1), Width: 260, Height: 160,
					Parent: parent, Kind: platform.WindowKindDialog, Modal: platform.WindowModalityWindow, Hidden: true,
				}, &recorder{})
				sheets[i] = s
				parent = s
			}
			var endedOrder []*window
			onMain(t, func() {
				// Simulate active attached sheets across all levels so parent close
				// must tear down descendants bottom-up and preserve nativeSheet guards.
				for _, s := range sheets {
					if !s.sheetHeld {
						s.destroyHolds.Add(1)
						s.sheetHeld = true
					}
					s.attach = attachSheetActive
				}
				root.Close()
				for i, s := range sheets {
					if s.attach != attachSheetEnding || !s.isNativeSheetClosingOrHeld() {
						t.Errorf("sheet %p after root.Close: attach=%v nativeSheet=%v held=%v",
							s, s.attach, s.nativeSheet, s.sheetHeld)
					}
					if i == 0 && s.usesNativeSheet() {
						t.Errorf("direct detached sheet %p still reports usesNativeSheet()==true", s)
					}
					s.Close()
					if !s.closed || !s.destroyPending || s.destroyed || s.destroyHolds.Load() != 1 {
						t.Errorf("sheet %p bypassed close guard: closed=%v pending=%v destroyed=%v holds=%d",
							s, s.closed, s.destroyPending, s.destroyed, s.destroyHolds.Load())
					}
				}
				for i, s := range slices.Backward(sheets) {
					var p *window
					if i == 0 {
						p = root
					} else {
						p = sheets[i-1]
					}
					s.onSheetEnded(p)
					endedOrder = append(endedOrder, s)
				}
			})
			waitFor(t, name+" sheets and root destroyed with zero leaked holds", 3*time.Second, func() (ok bool) {
				onMain(t, func() {
					ok = root.destroyed
					for _, s := range endedOrder {
						if !s.destroyed || s.sheetHeld || s.destroyHolds.Load() != 0 {
							ok = false
							return
						}
					}
				})
				return ok
			})
		})
	}
}

func TestGUIHiddenDetachedSheetActivate(t *testing.T) {
	requireVisibleGUI(t)

	root := openWindow(t, platform.WindowOptions{
		Title: "ambi hidden detached root", Width: 400, Height: 260, Hidden: true,
	}, &recorder{})
	dlgRec := &recorder{}
	dlg := openWindow(t, platform.WindowOptions{
		Title: "ambi hidden detached sheet", Width: 280, Height: 160,
		Parent: root, Kind: platform.WindowKindDialog, Modal: platform.WindowModalityWindow, Hidden: true,
	}, dlgRec)

	onMain(t, func() {
		root.Close()
		if dlg.usesNativeSheet() || dlg.isNativeSheetClosingOrHeld() {
			t.Errorf("detached unattached dialog kept sheet state: usesNativeSheet=%v closingOrHeld=%v",
				dlg.usesNativeSheet(), dlg.isNativeSheetClosingOrHeld())
		}
		dlg.Activate()
	})
	waitState(t, dlg, "detached sheet became visible top-level window", 3*time.Second, func(s windowState) bool {
		return s.visible
	})
	if got := visibilityOf(dlgRec); !slices.Equal(got, []bool{true}) {
		t.Fatalf("detached sheet VisibilityChanged history = %v, want [true]", got)
	}
}

func orderedWindowIndex(nsWin objc.ID) int {
	targetNum := int64(send(nsWin, "windowNumber"))
	if targetNum <= 0 {
		return -1
	}
	arr := send(class("NSWindow"), "windowNumbersWithOptions:", uint64(0))
	if arr == 0 {
		return -1
	}
	n := int(send(arr, "count"))
	for i := range n {
		numObj := send(arr, "objectAtIndex:", uint64(i))
		if int64(send(numObj, "longLongValue")) == targetNum {
			return i
		}
	}
	return -1
}

func TestGUIMacOSModalCanBecomeKeyWindow(t *testing.T) {
	requireVisibleGUI(t)

	t.Run("grandparent_descendant_non_sheet_vs_direct_sheet_host", func(t *testing.T) {
		winA := openWindow(t, platform.WindowOptions{Title: "modal A", Width: 440, Height: 300}, &recorder{})
		winP := openWindow(t, platform.WindowOptions{Title: "modal P", Width: 380, Height: 260, Parent: winA}, &recorder{})
		waitFor(t, "A and P visible", 3*time.Second, func() bool {
			return stateOf(t, winA).visible && stateOf(t, winP).visible
		})
		winM := openWindow(t, platform.WindowOptions{
			Title: "modal M", Width: 260, Height: 160,
			Parent: winP, Kind: platform.WindowKindDialog, Modal: platform.WindowModalityWindow,
		}, &recorder{})
		waitFor(t, "M attached as sheet on P", 3*time.Second, func() (ok bool) {
			onMain(t, func() { ok = winM.attach == attachSheetActive })
			return ok
		})

		var aCanKey, aCanMain, pCanKey, pCanMain bool
		onMain(t, func() {
			winA.SetModalBlockScope(platform.ModalBlockDescendantNonSheet)
			winP.SetModalBlockScope(platform.ModalBlockDirectSheetHost)
			aCanKey = sendBool(winA.nsWindow, "canBecomeKeyWindow")
			aCanMain = sendBool(winA.nsWindow, "canBecomeMainWindow")
			pCanKey = sendBool(winP.nsWindow, "canBecomeKeyWindow")
			pCanMain = sendBool(winP.nsWindow, "canBecomeMainWindow")
		})
		if aCanKey || aCanMain {
			t.Fatalf("grandparent A in DescendantNonSheet must refuse key/main: key=%v main=%v", aCanKey, aCanMain)
		}
		if !pCanKey || !pCanMain {
			t.Fatalf("direct sheet host P with active sheet must allow key/main forwarding: key=%v main=%v", pCanKey, pCanMain)
		}

		// Close M and unblock A/P -> A regains key/main eligibility.
		onMain(t, func() {
			winA.SetModalBlockScope(platform.ModalBlockNone)
			winP.SetModalBlockScope(platform.ModalBlockNone)
			winM.Close()
		})
		waitFor(t, "M sheet detached", 3*time.Second, func() (ok bool) {
			onMain(t, func() { ok = winM.destroyed })
			return ok
		})
		onMain(t, func() {
			aCanKey = sendBool(winA.nsWindow, "canBecomeKeyWindow")
			aCanMain = sendBool(winA.nsWindow, "canBecomeMainWindow")
		})
		if !aCanKey || !aCanMain {
			t.Fatalf("unblocked A must regain key/main: key=%v main=%v", aCanKey, aCanMain)
		}
	})

	t.Run("root_with_sheet_and_child_file_panel_refuses_key", func(t *testing.T) {
		winR := openWindow(t, platform.WindowOptions{Title: "modal R", Width: 440, Height: 300}, &recorder{})
		winP := openWindow(t, platform.WindowOptions{Title: "modal R-P", Width: 360, Height: 240, Parent: winR}, &recorder{})
		waitFor(t, "R and P visible", 3*time.Second, func() bool {
			return stateOf(t, winR).visible && stateOf(t, winP).visible
		})
		winM := openWindow(t, platform.WindowOptions{
			Title: "modal R-M", Width: 240, Height: 140,
			Parent: winR, Kind: platform.WindowKindDialog, Modal: platform.WindowModalityWindow,
		}, &recorder{})
		waitFor(t, "R-M attached as sheet", 3*time.Second, func() (ok bool) {
			onMain(t, func() { ok = winM.attach == attachSheetActive })
			return ok
		})
		var rCanKey, rCanMain bool
		onMain(t, func() {
			winR.SetModalBlockScope(platform.ModalBlockDescendantNonSheet)
			rCanKey = sendBool(winR.nsWindow, "canBecomeKeyWindow")
			rCanMain = sendBool(winR.nsWindow, "canBecomeMainWindow")
		})
		if rCanKey || rCanMain {
			t.Fatalf("R in DescendantNonSheet must refuse key/main even with active direct sheet: key=%v main=%v", rCanKey, rCanMain)
		}
	})

	t.Run("app_modal_blocks_new_window_and_unblocks_nested_and_mixed_sheets", func(t *testing.T) {
		winHost1 := openWindow(t, platform.WindowOptions{Title: "sheet host 1", Width: 420, Height: 280}, &recorder{})
		winHost2 := openWindow(t, platform.WindowOptions{Title: "sheet host 2", Width: 420, Height: 280}, &recorder{})
		winQ := openWindow(t, platform.WindowOptions{
			Title: "app modal Q", Width: 320, Height: 200,
			Kind: platform.WindowKindDialog, Modal: platform.WindowModalityApplication,
		}, &recorder{})
		waitFor(t, "Q visible and key", 3*time.Second, func() (ok bool) {
			onMain(t, func() { ok = !winQ.hidden && sendBool(winQ.nsWindow, "isKeyWindow") })
			return ok
		})

		// New regular window under active Q must NOT steal key and must sit below Q.
		winBG := openWindow(t, platform.WindowOptions{Title: "bg under Q", Width: 300, Height: 200}, &recorder{})
		var bgIsKey, qStillKey bool
		var idxQ, idxBG int
		onMain(t, func() {
			bgIsKey = sendBool(winBG.nsWindow, "isKeyWindow")
			qStillKey = sendBool(winQ.nsWindow, "isKeyWindow")
			idxQ = orderedWindowIndex(winQ.nsWindow)
			idxBG = orderedWindowIndex(winBG.nsWindow)
		})
		if bgIsKey || !qStillKey {
			t.Fatalf("new regular window under Q stole key: bgKey=%v qKey=%v", bgIsKey, qStillKey)
		}
		if idxQ < 0 || idxBG < 0 || idxQ > idxBG {
			t.Fatalf("bg window must order below Q: idxQ=%d idxBG=%d", idxQ, idxBG)
		}

		// Nested sheets S1 -> S2 under host1 while Q is open stay queued and do not steal key.
		winS1 := openWindow(t, platform.WindowOptions{
			Title: "nested S1", Width: 260, Height: 160,
			Parent: winHost1, Kind: platform.WindowKindDialog, Modal: platform.WindowModalityWindow,
		}, &recorder{})
		winS2 := openWindow(t, platform.WindowOptions{
			Title: "nested S2", Width: 220, Height: 120,
			Parent: winS1, Kind: platform.WindowKindDialog, Modal: platform.WindowModalityWindow,
		}, &recorder{})

		// Mixed descendant sheet: host2 -> MS1(Sheet) -> MU(Utility, WindowModal) while Q is open.
		winMS1 := openWindow(t, platform.WindowOptions{
			Title: "mixed MS1", Width: 260, Height: 160,
			Parent: winHost2, Kind: platform.WindowKindDialog, Modal: platform.WindowModalityWindow,
		}, &recorder{})
		winMU := openWindow(t, platform.WindowOptions{
			Title: "mixed MU", Width: 220, Height: 120,
			Parent: winMS1, Kind: platform.WindowKindUtility, Modal: platform.WindowModalityWindow,
		}, &recorder{})

		onMain(t, func() {
			winS1.SetModalBlockScope(platform.ModalBlockAppExternal)
			winS2.SetModalBlockScope(platform.ModalBlockAppExternal)
			winMS1.SetModalBlockScope(platform.ModalBlockAppExternal)
			winMU.SetModalBlockScope(platform.ModalBlockAppExternal)
			if winS1.attach != attachSheetQueued || winMS1.attach != attachSheetQueued {
				t.Errorf("sheets under Q should be queued: S1=%v MS1=%v", winS1.attach, winMS1.attach)
			}
			// Close Q and transition scopes as core does:
			// S1 -> DirectSheetHost, S2 -> None, MS1 -> DescendantNonSheet, MU -> None.
			winQ.Close()
			winS2.SetModalBlockScope(platform.ModalBlockNone)
			winS1.SetModalBlockScope(platform.ModalBlockDirectSheetHost)
			winMU.SetModalBlockScope(platform.ModalBlockNone)
			winMS1.SetModalBlockScope(platform.ModalBlockDescendantNonSheet)
		})

		waitFor(t, "nested S1+S2 and mixed MS1 attach after Q closes", 3*time.Second, func() (ok bool) {
			onMain(t, func() {
				ok = winS1.attach == attachSheetActive &&
					winS2.attach == attachSheetActive &&
					winMS1.attach == attachSheetActive
			})
			return ok
		})
		var ms1CanKey bool
		onMain(t, func() {
			ms1CanKey = sendBool(winMS1.nsWindow, "canBecomeKeyWindow")
		})
		if ms1CanKey {
			t.Fatal("mixed sheet MS1 blocked by Utility WindowModal must still refuse key window")
		}
	})

	t.Run("show_without_activating_preserves_key_window", func(t *testing.T) {
		winActive := openWindow(t, platform.WindowOptions{Title: "active key", Width: 360, Height: 240}, &recorder{})
		winHidden := openWindow(t, platform.WindowOptions{Title: "hidden sibling", Width: 300, Height: 200, Hidden: true}, &recorder{})
		waitFor(t, "active window is key", 3*time.Second, func() (ok bool) {
			onMain(t, func() { ok = sendBool(winActive.nsWindow, "isKeyWindow") })
			return ok
		})
		onMain(t, func() {
			winHidden.ShowWithoutActivating()
		})
		waitState(t, winHidden, "hidden window revealed", 3*time.Second, func(s windowState) bool { return s.visible })
		var hiddenKey, activeKey bool
		onMain(t, func() {
			hiddenKey = sendBool(winHidden.nsWindow, "isKeyWindow")
			activeKey = sendBool(winActive.nsWindow, "isKeyWindow")
		})
		if hiddenKey || !activeKey {
			t.Fatalf("ShowWithoutActivating stole key focus: hiddenKey=%v activeKey=%v", hiddenKey, activeKey)
		}
	})

	t.Run("utility_floating_level_demotes_under_app_external_and_restores", func(t *testing.T) {
		winU := openWindow(t, platform.WindowOptions{
			Title: "floating utility", Width: 260, Height: 180,
			Kind: platform.WindowKindUtility,
		}, &recorder{})
		waitState(t, winU, "utility visible", 3*time.Second, func(s windowState) bool { return s.visible })

		var origLevel int64
		var origCanKey, origCanMain bool
		onMain(t, func() {
			origLevel = int64(send(winU.nsWindow, "level"))
			origCanKey = sendBool(winU.nsWindow, "canBecomeKeyWindow")
			origCanMain = sendBool(winU.nsWindow, "canBecomeMainWindow")
		})
		if origLevel <= windowLevelNormal || !origCanKey || origCanMain {
			t.Fatalf("utility initial state mismatch: level=%d canKey=%v canMain=%v (want >0, true, false)",
				origLevel, origCanKey, origCanMain)
		}

		winQ := openWindow(t, platform.WindowOptions{
			Title: "app modal Q for utility", Width: 360, Height: 240,
			Kind: platform.WindowKindDialog, Modal: platform.WindowModalityApplication,
		}, &recorder{})
		waitFor(t, "Q visible", 3*time.Second, func() bool { return stateOf(t, winQ).visible })

		var qLevel, demotedLevel int64
		var demotedCanKey, demotedCanMain bool
		var idxQ, idxU int
		onMain(t, func() {
			winU.SetModalBlockScope(platform.ModalBlockAppExternal)
			qLevel = int64(send(winQ.nsWindow, "level"))
			demotedLevel = int64(send(winU.nsWindow, "level"))
			demotedCanKey = sendBool(winU.nsWindow, "canBecomeKeyWindow")
			demotedCanMain = sendBool(winU.nsWindow, "canBecomeMainWindow")
			idxQ = orderedWindowIndex(winQ.nsWindow)
			idxU = orderedWindowIndex(winU.nsWindow)
		})
		if demotedLevel != qLevel || demotedCanKey || demotedCanMain {
			t.Fatalf("demoted utility mismatch: level=%d (Q=%d) canKey=%v canMain=%v",
				demotedLevel, qLevel, demotedCanKey, demotedCanMain)
		}
		if idxQ < 0 || idxU < 0 || idxQ > idxU {
			t.Fatalf("demoted utility must order below Q: idxQ=%d idxU=%d", idxQ, idxU)
		}

		var restoredLevel int64
		var restoredCanKey, restoredCanMain bool
		onMain(t, func() {
			winQ.Close()
			winU.SetModalBlockScope(platform.ModalBlockNone)
			restoredLevel = int64(send(winU.nsWindow, "level"))
			restoredCanKey = sendBool(winU.nsWindow, "canBecomeKeyWindow")
			restoredCanMain = sendBool(winU.nsWindow, "canBecomeMainWindow")
		})
		if restoredLevel != origLevel || !restoredCanKey || restoredCanMain {
			t.Fatalf("restored utility mismatch: level=%d (want %d) canKey=%v canMain=%v",
				restoredLevel, origLevel, restoredCanKey, restoredCanMain)
		}
	})

	t.Run("utility_level_pre_sync_and_app_modal_switch", func(t *testing.T) {
		// (a) Pre-sync demotion when U opens under active AppModal Q(L0), then Q closes without
		// SetModalBlockScope ever being called on U: U must automatically recover to its floating level.
		winQPre := openWindow(t, platform.WindowOptions{
			Title: "pre-sync app modal Q", Width: 360, Height: 240,
			Kind: platform.WindowKindDialog, Modal: platform.WindowModalityApplication,
		}, &recorder{})
		waitFor(t, "pre-sync Q visible", 3*time.Second, func() bool { return stateOf(t, winQPre).visible })

		winUPre := openWindow(t, platform.WindowOptions{
			Title: "pre-sync utility U", Width: 240, Height: 160,
			Kind: platform.WindowKindUtility,
		}, &recorder{})
		waitState(t, winUPre, "pre-sync U visible", 3*time.Second, func(s windowState) bool { return s.visible })

		var preDemoted, preRecovered int64
		onMain(t, func() {
			preDemoted = int64(send(winUPre.nsWindow, "level"))
			winQPre.Close()
			preRecovered = int64(send(winUPre.nsWindow, "level"))
		})
		if preDemoted != windowLevelNormal || preRecovered <= windowLevelNormal {
			t.Fatalf("pre-sync utility level recovery mismatch: demoted=%d recovered=%d", preDemoted, preRecovered)
		}
		onMain(t, winUPre.Close)

		// (b) AppModal identity switch: Q1(Utility AppModal, L3) -> Q2(Dialog AppModal, L0) -> close Q2 -> Q1(L3).
		winU := openWindow(t, platform.WindowOptions{
			Title: "switch utility U", Width: 240, Height: 160,
			Kind: platform.WindowKindUtility,
		}, &recorder{})
		waitState(t, winU, "switch U visible", 3*time.Second, func(s windowState) bool { return s.visible })
		winQ1 := openWindow(t, platform.WindowOptions{
			Title: "switch app modal Q1 utility", Width: 320, Height: 200,
			Kind: platform.WindowKindUtility, Modal: platform.WindowModalityApplication,
		}, &recorder{})
		waitFor(t, "Q1 visible", 3*time.Second, func() bool { return stateOf(t, winQ1).visible })
		onMain(t, func() {
			winU.SetModalBlockScope(platform.ModalBlockAppExternal)
		})

		winQ2 := openWindow(t, platform.WindowOptions{
			Title: "switch app modal Q2 dialog", Width: 360, Height: 240,
			Kind: platform.WindowKindDialog, Modal: platform.WindowModalityApplication,
		}, &recorder{})
		waitFor(t, "Q2 visible", 3*time.Second, func() bool { return stateOf(t, winQ2).visible })

		var uUnderQ2, q1UnderQ2, q2Lvl int64
		var idxQ2, idxU2 int
		onMain(t, func() {
			winQ1.SetModalBlockScope(platform.ModalBlockAppExternal)
			q2Lvl = int64(send(winQ2.nsWindow, "level"))
			uUnderQ2 = int64(send(winU.nsWindow, "level"))
			q1UnderQ2 = int64(send(winQ1.nsWindow, "level"))
			idxQ2 = orderedWindowIndex(winQ2.nsWindow)
			idxU2 = orderedWindowIndex(winU.nsWindow)
		})
		if uUnderQ2 != q2Lvl || q1UnderQ2 != q2Lvl {
			t.Fatalf("Q2(L0) must demote both U and Q1: q2=%d u=%d q1=%d", q2Lvl, uUnderQ2, q1UnderQ2)
		}
		if idxQ2 < 0 || idxU2 < 0 || idxQ2 > idxU2 {
			t.Fatalf("U must order below Q2: idxQ2=%d idxU=%d", idxQ2, idxU2)
		}

		var q1Restored, uRestoredToQ1 int64
		var idxQ1, idxU1 int
		onMain(t, func() {
			winQ1.SetModalBlockScope(platform.ModalBlockNone)
			winQ2.Close()
			q1Restored = int64(send(winQ1.nsWindow, "level"))
			uRestoredToQ1 = int64(send(winU.nsWindow, "level"))
			idxQ1 = orderedWindowIndex(winQ1.nsWindow)
			idxU1 = orderedWindowIndex(winU.nsWindow)
		})
		if q1Restored <= windowLevelNormal || uRestoredToQ1 != q1Restored {
			t.Fatalf("closing Q2 must restore Q1 and U bidirectionally to Q1 level: q1=%d u=%d", q1Restored, uRestoredToQ1)
		}
		if idxQ1 < 0 || idxU1 < 0 || idxQ1 > idxU1 {
			t.Fatalf("restored U must stay ordered below Q1: idxQ1=%d idxU=%d", idxQ1, idxU1)
		}
	})
}
