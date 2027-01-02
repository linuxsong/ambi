//go:build windows

package win32

import (
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
	"golang.org/x/sys/windows"
)

var _ platform.GeometryWindow = (*window)(nil)

func (w *window) overlayActive() bool { return w.overlay() && !w.geomPhase.fullScreenStyleActive() }

func (w *window) isInitializingGeometry() bool {
	return w.geomInit.isActive()
}

func (w *window) isGeomIdle() bool {
	return w.geomPhase == win32PhaseIdle && !w.isInitializingGeometry() && w.pendingGeom == win32PendingNone
}

func (w *window) canEmitGeometryCallback() bool {
	return !w.isInitializingGeometry() && !w.geomPhase.isFullScreenTransition()
}

func (w *window) canMaximize() bool {
	return w.style&wsMaximizeBox != 0 && w.kind != platform.WindowKindDialog && w.kind != platform.WindowKindUtility
}

func (w *window) canFullScreen() bool {
	return w.kind != platform.WindowKindDialog && w.kind != platform.WindowKindUtility
}

func (w *window) currentState() platform.WindowState {
	if w.panel != nil {
		return platform.WindowStateNormal
	}
	if w.closed {
		return w.reportedState
	}
	return win32StateFromFlags(
		w.minimized || call(procIsIconic, w.hwnd) != 0,
		w.geomPhase.isFullScreen(),
		call(procIsZoomed, w.hwnd) != 0,
	)
}

func (w *window) reportStateIfChanged() {
	if !w.ready || w.closed || !w.canEmitGeometryCallback() || w.panel != nil {
		return
	}
	st := w.currentState()
	if st == w.reportedState {
		return
	}
	w.reportedState = st
	w.p.enterUI()
	w.h.StateChanged()
	w.p.leaveUI()
	w.syncAccessibilityWindowState()
}

// SetSize implements platform.GeometryWindow: resizes a Normal window in logical
// content pixels, clamped to [Min, Max], keeping its top-left corner fixed.
func (w *window) SetSize(width, height float32) {
	if w.closed || w.panel != nil || w.currentState() != platform.WindowStateNormal {
		return
	}
	if !isFinitePos32(width) || !isFinitePos32(height) {
		return
	}
	cw, ch := platform.ClampContentSize(width, height, w.minWidth, w.minHeight, w.maxWidth, w.maxHeight)
	if cw <= 0 || ch <= 0 {
		return
	}
	s := w.scale()
	outer := w.outer(physical(cw, s), physical(ch, s))
	call(procSetWindowPos, w.hwnd, 0, 0, 0, uintptr(outer.width()), uintptr(outer.height()),
		swpNoMove|swpNoZOrder|swpNoActivate)
	w.refreshPlacement()
}

// SetWindowPos can leave the physical rectangle unchanged and skip WM_SIZE.
// Update the restore snapshot before Resized reads it, but never capture a
// transient full-screen rectangle or the maximized client area.
func (w *window) updateNormalSizeAfterDPI(client rect, state platform.WindowState) {
	if !w.isGeomIdle() || state != platform.WindowStateNormal || client.width() <= 0 || client.height() <= 0 {
		return
	}
	w.width, w.height = client.width(), client.height()
	s := w.logicalSize()
	w.normalWidth, w.normalHeight = s[0], s[1]
}

// NormalSize implements platform.GeometryWindow.
func (w *window) NormalSize() (width, height float32) {
	if w.panel != nil {
		s := w.logicalSize()
		return s[0], s[1]
	}
	return w.normalWidth, w.normalHeight
}

// State implements platform.GeometryWindow.
func (w *window) State() platform.WindowState {
	return w.currentState()
}

// SetMaximized implements platform.GeometryWindow.
func (w *window) SetMaximized(maximized bool) {
	if w.closed || w.panel != nil || w.hidden || w.modalBlocked || w.currentState() == platform.WindowStateMinimized {
		return
	}
	if maximized {
		if !w.canMaximize() {
			return
		}
		w.pendingGeom = win32PendingNone
		if w.geomPhase.isFullScreen() {
			w.exitFullScreen(true)
			return
		}
		if call(procIsZoomed, w.hwnd) != 0 {
			return
		}
		call(procShowWindow, w.hwnd, swShowMaximized)
		return
	}
	if w.pendingGeom == win32PendingReenterFullScreen || w.pendingGeom == win32PendingMaximized {
		w.pendingGeom = win32PendingNone
	}
	if w.geomPhase.isFullScreen() || call(procIsZoomed, w.hwnd) == 0 {
		return
	}
	call(procShowWindow, w.hwnd, swRestore)
}

// SetFullScreen implements platform.GeometryWindow.
func (w *window) SetFullScreen(fullScreen bool) {
	if w.closed || w.panel != nil || w.hidden || w.currentState() == platform.WindowStateMinimized {
		return
	}
	if fullScreen {
		if w.modalBlocked || !w.canFullScreen() || w.geomPhase.fullScreenStyleActive() {
			return
		}
		if w.geomPhase.exitingFullScreen() {
			w.pendingGeom = win32PendingReenterFullScreen
			return
		}
		w.pendingGeom = win32PendingNone
		w.enterFullScreen(true)
		return
	}
	if w.pendingGeom == win32PendingReenterFullScreen || w.pendingGeom == win32PendingFullScreen {
		w.pendingGeom = win32PendingNone
		return
	}
	if !w.geomPhase.isFullScreen() {
		return
	}
	w.exitFullScreen(w.savedRestore.wasMaximized())
}

// Placement implements platform.GeometryWindow.
func (w *window) Placement() string {
	if w.panel != nil {
		return ""
	}
	return w.savedPlacement
}

var (
	enumDisplaysTarget *[]win32Display
	enumDisplaysCB     = windows.NewCallback(func(hmon, _, _, _ uintptr) uintptr {
		return guardedUintptr(func() uintptr {
			if enumDisplaysTarget == nil || hmon == 0 {
				return 1
			}
			mi := monitorInfoExW{size: uint32(unsafe.Sizeof(monitorInfoExW{}))}
			if call(procGetMonitorInfoW, hmon, uintptr(unsafe.Pointer(&mi))) == 0 {
				return 1
			}
			dpi := monitorEffectiveDPI(hmon)
			if dpi == 0 {
				dpi = uint32(call(procGetDpiForSystem))
			}
			if dpi == 0 {
				dpi = 96
			}
			*enumDisplaysTarget = append(*enumDisplaysTarget, win32Display{
				hmon:    hmon,
				device:  windows.UTF16ToString(mi.device[:]),
				primary: mi.flags&monitorInfoFPrimary != 0,
				bounds:  mi.monitor,
				work:    mi.work,
				dpi:     dpi,
			})
			return 1
		})
	})
)

func queryWin32Displays() []win32Display {
	var out []win32Display
	prev := enumDisplaysTarget
	enumDisplaysTarget = &out
	call(procEnumDisplayMonitors, 0, 0, enumDisplaysCB, 0)
	enumDisplaysTarget = prev
	return out
}

func (w *window) outerForDPI(physW, physH int32, dpi uint32) rect {
	if dpi == w.dpi {
		return w.outer(physW, physH)
	}
	// AdjustWindowRectExForDpi returns single-row menu insets at the target DPI;
	// multi-row wrapping for a hidden HWND cannot be queried natively until the HWND
	// moves onto the target monitor on first Activate(), which re-clamps in lines 263-294.
	r := rect{0, 0, physW, physH}
	var hasMenu uintptr
	if w.menu != 0 {
		hasMenu = 1
	}
	call(procAdjustWindowRectExForDpi, uintptr(unsafe.Pointer(&r)), w.style, hasMenu, w.exStyle, uintptr(dpi))
	if w.overlay() {
		r.top = 0
	}
	return r
}

func (w *window) setWindowRect(r rect, flags uintptr) bool {
	return call(procSetWindowPos, w.hwnd, 0, uintptr(r.left), uintptr(r.top),
		uintptr(r.width()), uintptr(r.height()), flags) != 0
}

func (w *window) rollbackPlacement(origRect rect) (win32RestorePlan, bool) {
	w.setWindowRect(origRect, swpNoZOrder|swpNoActivate|swpFrameChanged)
	if !w.closed && !w.hidden {
		if dpi := dpiForWindow(w.hwnd); dpi != 0 {
			w.dpi = dpi
		}
		r := clientRect(w.hwnd)
		w.width, w.height = r.width(), r.height()
		if w.width > 0 && w.height > 0 {
			s := w.logicalSize()
			w.normalWidth, w.normalHeight = s[0], s[1]
		}
	}
	return win32RestorePlan{}, false
}

func (w *window) applyRestorePlacementBeforeShow(placementStr string, keepExistingPos bool) (win32RestorePlan, bool) {
	if w.closed || w.panel != nil || w.hwnd == 0 {
		return win32RestorePlan{}, false
	}
	displays := queryWin32Displays()
	plan := win32ResolveRestorePlacement(
		placementStr, w.normalWidth, w.normalHeight,
		w.minWidth, w.minHeight, w.maxWidth, w.maxHeight,
		displays, w.dpi, w.outerForDPI,
	)
	if !plan.hasPosition && !w.hidden && !keepExistingPos && w.parent != nil {
		if mon, anchor, hasAnchor, ok := w.parentCenterMonitorAndAnchor(displays); ok {
			plan = win32ResolveParentCenteredPlan(
				w.normalWidth, w.normalHeight,
				w.minWidth, w.minHeight, w.maxWidth, w.maxHeight,
				mon, anchor, hasAnchor, w.dpi, w.outerForDPI,
			)
		}
	}
	w.normalWidth, w.normalHeight = plan.clampedW, plan.clampedH
	hasPos := plan.hasPosition && !w.hidden
	var cur rect
	curOK := call(procGetWindowRect, w.hwnd, uintptr(unsafe.Pointer(&cur))) != 0
	origRect := cur
	if !w.hidden && plan.targetDPI != 0 && ((hasPos && curOK) || !keepExistingPos) {
		w.dpi = plan.targetDPI // pre-seed so WM_GETMINMAXINFO during initial move evaluates limits at target DPI
	}
	if hasPos {
		if !curOK || !w.setWindowRect(plan.outerRect, swpNoZOrder|swpNoActivate|swpFrameChanged) {
			hasPos, plan.hasPosition = false, false
		} else if w.closed || w.hidden {
			return plan, false
		}
	}
	if w.closed {
		return plan, false
	}
	if !w.hidden {
		if dpi := dpiForWindow(w.hwnd); dpi != 0 {
			w.dpi = dpi
		}
	}
	if hasPos {
		for pass := 0; pass < 3; pass++ {
			var wr, cr rect
			if call(procGetWindowRect, w.hwnd, uintptr(unsafe.Pointer(&wr))) == 0 ||
				call(procGetClientRect, w.hwnd, uintptr(unsafe.Pointer(&cr))) == 0 || cr.width() < 1 || cr.height() < 1 {
				return w.rollbackPlacement(origRect)
			}
			extraW, extraH := max(int32(0), wr.width()-cr.width()), max(int32(0), wr.height()-cr.height())
			physW, physH := physical(w.normalWidth, w.scale()), physical(w.normalHeight, w.scale())
			newW, newH, shrunk, fitsWork := win32FitMeasuredToWorkArea(w.normalWidth, w.normalHeight, physW+extraW, physH+extraH, plan.targetWork, w.scale())
			if !fitsWork {
				return w.rollbackPlacement(origRect)
			}
			if shrunk {
				w.normalWidth, w.normalHeight = newW, newH
				physW, physH = physical(newW, w.scale()), physical(newH, w.scale())
			}
			mw, mh := physW+extraW, physH+extraH
			ox, oy := win32ClampOriginToWorkArea(plan.outerRect.left, plan.outerRect.top, mw, mh, plan.targetWork)
			nextRect := rect{left: ox, top: oy, right: ox + mw, bottom: oy + mh}
			fitsBounds := plan.targetWork.width() <= 0 || plan.targetWork.height() <= 0 ||
				(wr.left >= plan.targetWork.left && wr.top >= plan.targetWork.top && wr.right <= plan.targetWork.right && wr.bottom <= plan.targetWork.bottom)
			if !shrunk && wr == nextRect && fitsBounds {
				break
			}
			if pass == 2 || !w.setWindowRect(nextRect, swpNoZOrder|swpNoActivate|swpFrameChanged) {
				return w.rollbackPlacement(origRect)
			}
			plan.outerRect = nextRect
			if w.closed || w.hidden {
				return plan, false
			}
		}
	} else {
		fitDPI := plan.targetDPI
		if fitDPI == 0 {
			fitDPI = w.dpi
		}
		fitScale := scaleForDPI(fitDPI)
		for pass := 0; pass < 2; pass++ {
			measured := w.outerForDPI(physical(w.normalWidth, fitScale), physical(w.normalHeight, fitScale), fitDPI)
			newW, newH, shrunk, fitsWork := win32FitMeasuredToWorkArea(w.normalWidth, w.normalHeight, measured.width(), measured.height(), plan.targetWork, fitScale)
			if !fitsWork || !shrunk {
				break
			}
			w.normalWidth, w.normalHeight = newW, newH
		}
		measured := w.outer(physical(w.normalWidth, w.scale()), physical(w.normalHeight, w.scale()))
		mw, mh := measured.width(), measured.height()
		var cur rect
		if call(procGetWindowRect, w.hwnd, uintptr(unsafe.Pointer(&cur))) == 0 || !keepExistingPos || cur.width() != mw || cur.height() != mh {
			flags := uintptr(swpNoMove | swpNoZOrder | swpNoActivate)
			if !w.hidden && !keepExistingPos && w.overlay() {
				flags |= swpFrameChanged
			}
			call(procSetWindowPos, w.hwnd, 0, 0, 0, uintptr(mw), uintptr(mh), flags)
			if w.closed || w.hidden {
				return plan, false
			}
		}
	}
	r := clientRect(w.hwnd)
	w.width, w.height = r.width(), r.height()
	return plan, hasPos
}

func (w *window) refreshPlacement() {
	if w.isInitializingGeometry() {
		return
	}
	w.capturePlacement()
}

func (w *window) capturePlacement() {
	if w.closed || w.panel != nil || w.hwnd == 0 || w.hidden {
		return
	}
	var wp windowPlacement
	if w.geomPhase != win32PhaseIdle && w.savedRestore.hasPlacement() {
		wp = w.savedRestore.placement
	} else {
		wp = windowPlacement{length: uint32(unsafe.Sizeof(windowPlacement{}))}
		if call(procGetWindowPlacement, w.hwnd, uintptr(unsafe.Pointer(&wp))) == 0 {
			return
		}
	}
	displays := queryWin32Displays()
	isNormal := !w.geomPhase.isFullScreen() && !w.minimized && call(procIsIconic, w.hwnd) == 0 && call(procIsZoomed, w.hwnd) == 0
	var curDev string
	var curBounds rect
	if !w.geomPhase.isFullScreen() && !w.minimized && call(procIsIconic, w.hwnd) == 0 {
		if hmon := call(procMonitorFromWindow, w.hwnd, monitorNearest); hmon != 0 {
			mi := monitorInfoExW{size: uint32(unsafe.Sizeof(monitorInfoExW{}))}
			if call(procGetMonitorInfoW, hmon, uintptr(unsafe.Pointer(&mi))) != 0 {
				curDev = windows.UTF16ToString(mi.device[:])
				curBounds = mi.monitor
			}
		}
	}
	d, ok := win32ResolveRefreshDisplay(wp.normalPosition, isNormal, w.savedPlacement, curDev, curBounds, displays)
	if !ok {
		return
	}
	dpi := d.dpi
	if dpi == 0 {
		dpi = w.dpi
	}
	if encoded := encodeWin32Placement(win32SavedPlacement{
		normal:  wp.normalPosition,
		device:  d.device,
		monitor: d.bounds,
		dpi:     dpi,
	}); encoded != "" {
		w.savedPlacement = encoded
	}
}

func (w *window) applyPendingInitialState() {
	if w.closed || w.panel != nil || w.hidden {
		return
	}
	action := w.pendingGeom
	switch action {
	case win32PendingMaximized:
		w.pendingGeom = win32PendingNone
		w.capturePlacement()
		w.SetMaximized(true)
	case win32PendingFullScreen:
		w.pendingGeom = win32PendingNone
		w.capturePlacement()
		w.SetFullScreen(true)
	case win32PendingNone, win32PendingReenterFullScreen:
	}
}

func (w *window) abortFullScreenIfClosed() bool {
	if !w.closed {
		return false
	}
	w.geomPhase = win32PhaseIdle
	w.pendingGeom = win32PendingNone
	w.savedRestore = win32SavedRestore{}
	return true
}

func (w *window) monitorRect() (rect, bool) {
	mon := call(procMonitorFromWindow, w.hwnd, monitorNearest)
	mi := monitorInfo{size: uint32(unsafe.Sizeof(monitorInfo{}))}
	if mon == 0 || call(procGetMonitorInfoW, mon, uintptr(unsafe.Pointer(&mi))) == 0 {
		return rect{}, false
	}
	return mi.monitor, true
}

func (w *window) enterFullScreen(notify bool) {
	if w.closed || w.panel != nil || w.geomPhase.fullScreenStyleActive() {
		return
	}
	if !w.hidden {
		w.refreshPlacement()
	}
	monRect, ok := w.monitorRect()
	if !ok {
		return
	}
	style := call(procGetWindowLongPtrW, w.hwnd, gwlStyle)
	wp := windowPlacement{length: uint32(unsafe.Sizeof(windowPlacement{}))}
	if style == 0 || call(procGetWindowPlacement, w.hwnd, uintptr(unsafe.Pointer(&wp))) == 0 {
		return
	}
	w.savedRestore = win32SavedRestore{style: style, placement: wp}
	w.geomPhase = win32PhaseEnteringFullScreen
	if w.menu != 0 {
		call(procSetMenu, w.hwnd, 0)
		if w.abortFullScreenIfClosed() {
			return
		}
	}
	if w.legacyOverlayFrame {
		var zeroMargins [4]int32
		call(procDwmExtendFrameIntoClientArea, w.hwnd, uintptr(unsafe.Pointer(&zeroMargins)))
	}
	call(procSetWindowLongPtrW, w.hwnd, gwlStyle, win32FullScreenStyle(style))
	if w.abortFullScreenIfClosed() {
		return
	}
	call(procSetWindowPos, w.hwnd, hwndTop,
		uintptr(monRect.left), uintptr(monRect.top),
		uintptr(monRect.width()), uintptr(monRect.height()),
		swpNoZOrder|swpNoOwnerZOrder|swpNoActivate|swpFrameChanged)
	if w.abortFullScreenIfClosed() {
		return
	}
	w.geomPhase = win32PhaseFullScreen
	w.syncAfterFullScreenTransition(notify)
}

func (w *window) exitFullScreen(restoreMaximized bool) {
	if w.closed || w.panel != nil || !w.geomPhase.isFullScreen() {
		return
	}
	restore := w.savedRestore
	w.geomPhase = win32PhaseExitingFullScreen

	if baseStyle := restore.style &^ wsMaximize; baseStyle != 0 {
		call(procSetWindowLongPtrW, w.hwnd, gwlStyle, baseStyle)
		if w.abortFullScreenIfClosed() {
			return
		}
	}
	if w.menu != 0 {
		call(procSetMenu, w.hwnd, w.menu)
		if w.abortFullScreenIfClosed() {
			return
		}
	}
	if w.legacyOverlayFrame {
		margins := [4]int32{0, 0, 1, 0}
		call(procDwmExtendFrameIntoClientArea, w.hwnd, uintptr(unsafe.Pointer(&margins)))
	}
	if restore.hasPlacement() {
		wp := win32ExitFullScreenPlacement(restore.placement, restoreMaximized)
		call(procSetWindowPlacement, w.hwnd, uintptr(unsafe.Pointer(&wp)))
	} else if restoreMaximized {
		call(procShowWindow, w.hwnd, swShowMaximized)
	}
	if w.abortFullScreenIfClosed() {
		return
	}
	call(procSetWindowPos, w.hwnd, 0, 0, 0, 0, 0,
		swpNoMove|swpNoSize|swpNoZOrder|swpNoOwnerZOrder|swpNoActivate|swpFrameChanged)
	if w.abortFullScreenIfClosed() {
		return
	}
	if w.menu != 0 {
		call(procDrawMenuBar, w.hwnd)
		if w.abortFullScreenIfClosed() {
			return
		}
	}
	w.savedRestore = win32SavedRestore{}
	w.geomPhase = win32PhaseIdle
	w.refreshPlacement()
	w.syncAfterFullScreenTransition(true)
	if !w.closed && w.pendingGeom == win32PendingReenterFullScreen {
		w.pendingGeom = win32PendingNone
		w.SetFullScreen(true)
	}
}

func (w *window) syncAfterFullScreenTransition(notify bool) {
	if w.closed {
		return
	}
	r := clientRect(w.hwnd)
	w.width, w.height = r.width(), r.height()
	if notify {
		if !w.geomPhase.isFullScreen() && w.currentState() == platform.WindowStateNormal && w.width > 0 && w.height > 0 {
			s := w.logicalSize()
			w.normalWidth, w.normalHeight = s[0], s[1]
		}
		w.reportStateIfChanged()
		w.reportSize()
		w.reportOverlayFullScreenTitleBar()
	}
	w.resizeDirectManipulation()
}

func (w *window) syncFullScreenBounds() {
	if w.closed || w.panel != nil || !w.geomPhase.isFullScreen() || w.minimized || call(procIsIconic, w.hwnd) != 0 {
		return
	}
	monRect, ok := w.monitorRect()
	if !ok {
		return
	}
	var cur rect
	call(procGetWindowRect, w.hwnd, uintptr(unsafe.Pointer(&cur)))
	if cur != monRect {
		call(procSetWindowPos, w.hwnd, hwndTop,
			uintptr(monRect.left), uintptr(monRect.top),
			uintptr(monRect.width()), uintptr(monRect.height()),
			swpNoZOrder|swpNoOwnerZOrder|swpNoActivate)
	}
}

func (w *window) reportOverlayFullScreenTitleBar() {
	if !w.overlay() || w.closed || !w.canEmitGeometryCallback() {
		return
	}
	w.titleBarMaximized = w.Maximized()
	if w.ready {
		w.p.enterUI()
		w.h.TitleBarChanged()
		w.p.leaveUI()
	}
}
