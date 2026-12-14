package win32

import (
	"math"
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
)

const (
	abmGetAutoHideBarEx = 0x0b
	autoHideEdgePixels  = 2
)

const (
	abeLeft = iota
	abeTop
	abeRight
	abeBottom
)

// appBarData is APPBARDATA.
type appBarData struct {
	size     uint32
	hwnd     uintptr
	callback uint32
	edge     uint32
	area     rect
	param    uintptr
}

var _ platform.TitleBarDirectionWindow = (*window)(nil)

var (
	resizableTitleBarControls = [...]platform.WindowControl{platform.WindowControlMinimize, platform.WindowControlMaximize, platform.WindowControlClose}
	fixedTitleBarControls     = [...]platform.WindowControl{platform.WindowControlMinimize, platform.WindowControlClose}
)

func overlayHeight(opts platform.WindowOptions) float32 {
	if opts.TitleBar != platform.TitleBarOverlay {
		return 0
	}
	if opts.TitleBarCustomHeight > 0 {
		return max(opts.TitleBarCustomHeight, 32)
	}
	if opts.TitleBarHeight == platform.TitleBarHeightTall {
		return 48
	}
	return 32
}

func (w *window) overlay() bool { return w.titleBarHeight > 0 }

func (w *window) SetTitleBarDirection(rightToLeft bool) {
	w.titleBarRightToLeft = w.overlay() && rightToLeft
}

func (w *window) TitleBarArea() platform.TitleBarArea {
	if !w.overlayActive() {
		return platform.TitleBarArea{}
	}
	area := platform.TitleBarArea{Height: w.titleBarHeight}
	if !w.placeWindowControls {
		left, right, _ := w.DrawnControls()
		area.LeftInset = float32(len(left)) * platform.WindowsCaptionButtonWidth
		area.RightInset = float32(len(right)) * platform.WindowsCaptionButtonWidth
	}
	return area
}

func (w *window) DrawnControls() (left, right []platform.WindowControl, style platform.WindowControlStyle) {
	if !w.overlayActive() {
		return nil, nil, w.controlStyle
	}
	controls := resizableTitleBarControls[:]
	if w.style&wsMaximizeBox == 0 {
		controls = fixedTitleBarControls[:]
	}
	if w.titleBarRightToLeft {
		return controls, nil, w.controlStyle
	}
	return nil, controls, w.controlStyle
}

func (w *window) Maximized() bool {
	return !w.closed && w.State() == platform.WindowStateMaximized
}

func (w *window) NativeControlBounds() (left, right platform.Rect) { return }
func (w *window) PlaceControls(left, right platform.Rect)          {}
func (w *window) BeginMove()                                       {} // HTCAPTION starts the native move.

func (w *window) reportTitleBarMaximized() {
	if !w.overlay() || w.closed || w.geomPhase.suppressingCallbacks() {
		return
	}
	if maximized := w.Maximized(); maximized != w.titleBarMaximized {
		w.titleBarMaximized = maximized
		if w.ready {
			w.p.enterUI()
			w.h.TitleBarChanged()
			w.p.leaveUI()
		}
	}
}

// TitleBarGesture requests the system menu after the current pointer
// callback returns. The popup's modal loop can dispatch frames and Posts.
func (w *window) TitleBarGesture(gesture platform.TitleBarGesture, x, y float32) {
	if gesture != platform.TitleBarSecondaryClick || w.closed || !w.overlayActive() {
		return
	}
	s := float64(w.scale())
	pt := point{int32(math.Round(float64(x) * s)), int32(math.Round(float64(y) * s))}
	if call(procClientToScreen, w.hwnd, uintptr(unsafe.Pointer(&pt))) != 0 {
		postMessage(w.hwnd, wmAmbiSystemMenu, uintptr(pt.x), uintptr(pt.y))
	}
}

func (w *window) showSystemMenu(x, y uintptr) {
	if w.p.menuWindow != nil || w.p.menuTray != nil || w.webMenuActive() || !w.canOpenMenu() || call(procIsIconic, w.hwnd) != 0 {
		return
	}
	menu := call(procGetSystemMenu, w.hwnd, 0)
	if menu == 0 {
		return
	}
	// The popup may consume the physical button-up. Finish any Ambi
	// capture via WM_CAPTURECHANGED before the system takes ownership.
	if w.buttons != 0 {
		w.releaseOwnCapture()
		if w.closed {
			return
		}
	}
	minimized, maximized := call(procIsIconic, w.hwnd) != 0, w.Maximized()
	normal := !minimized && !maximized
	for _, item := range [...]struct {
		command uintptr
		enabled bool
	}{
		{scRestore, minimized || maximized},
		{scMove, normal},
		{scSize, normal && w.style&wsThickFrame != 0},
		{scMinimize, !minimized && w.style&wsMinimizeBox != 0},
		{scMaximize, !maximized && w.style&wsMaximizeBox != 0},
	} {
		var flags uintptr
		if !item.enabled {
			flags = mfGrayed
		}
		call(procEnableMenuItem, menu, item.command, flags)
	}
	command := w.runWindowMenu(func() uintptr {
		return call(procTrackPopupMenuEx, menu, tpmRightButton|tpmReturnCommand, x, y, w.hwnd, 0)
	})
	if command != 0 && !w.closed {
		call(procSendMessageW, w.hwnd, wmSysCommand, command, 0)
	}
	if !w.closed && w.menuHolds == 0 && w.p.menuWindow != w {
		w.finishWebMenuFocus()
	}
}

// resizeBorder returns the non-client sizing thickness in physical pixels.
func (w *window) resizeBorder() (width, height int32) {
	if w.style&wsThickFrame == 0 {
		return 0, 0
	}
	padding := systemMetric(smCXPaddedBorder, w.dpi)
	return systemMetric(smCXSizeFrame, w.dpi) + padding, systemMetric(smCYSizeFrame, w.dpi) + padding
}

// calcOverlayClient removes only the top of the default non-client frame.
// The first rectangle of NCCALCSIZE_PARAMS is the proposed window rect on
// entry and the new client rect after DefWindowProc.
func (w *window) calcOverlayClient(wParam, lParam uintptr) uintptr {
	client := (*rect)(addrPointer(lParam))
	outer := *client
	result := w.def(wmNCCalcSize, wParam, lParam)
	client.top = outer.top
	if w.Maximized() {
		_, height := w.resizeBorder()
		client.top += height
		// MonitorFromWindow would see the old bounds during a move. Use
		// the proposed bounds to find the destination monitor's work area.
		monitor := call(procMonitorFromRect, uintptr(unsafe.Pointer(&outer)), monitorNearest)
		info := monitorInfo{size: uint32(unsafe.Sizeof(monitorInfo{}))}
		if monitor != 0 && call(procGetMonitorInfoW, monitor, uintptr(unsafe.Pointer(&info))) != 0 {
			*client = client.intersect(overlayWorkArea(info))
		}
	}
	return result
}

// overlayWorkArea reserves the reveal strip on any edge with an auto-hide
// appbar, even when the shell reports the whole screen as working area.
func overlayWorkArea(info monitorInfo) rect {
	work := info.work
	bar := appBarData{size: uint32(unsafe.Sizeof(appBarData{})), area: info.monitor}
	for bar.edge = abeLeft; bar.edge <= abeBottom; bar.edge++ {
		if call(procSHAppBarMessage, abmGetAutoHideBarEx, uintptr(unsafe.Pointer(&bar))) == 0 {
			continue
		}
		switch bar.edge {
		case abeLeft:
			work.left = max(work.left, info.monitor.left+autoHideEdgePixels)
		case abeTop:
			work.top = max(work.top, info.monitor.top+autoHideEdgePixels)
		case abeRight:
			work.right = min(work.right, info.monitor.right-autoHideEdgePixels)
		case abeBottom:
			work.bottom = min(work.bottom, info.monitor.bottom-autoHideEdgePixels)
		}
	}
	return work
}

// overlayHitTest leaves the side and bottom frame to DefWindowProc.
func (w *window) overlayHitTest(screen point) (hit uintptr, handled bool) {
	client := w.clientPoint(screen)
	maximized := w.Maximized()
	if !maximized && w.style&wsThickFrame != 0 {
		var outer rect
		call(procGetWindowRect, w.hwnd, uintptr(unsafe.Pointer(&outer)))
		if screen.x >= outer.left && screen.x < outer.right && screen.y >= outer.top {
			if width, height := w.resizeBorder(); screen.y < outer.top+height {
				switch {
				case screen.x < outer.left+width:
					return htTopLeft, true
				case screen.x >= outer.right-width:
					return htTopRight, true
				default:
					return htTop, true
				}
			}
		}
	}
	if maximized && client.y < 0 {
		return htNowhere, true
	}
	if !w.inClientRect(client) {
		return htNowhere, false
	}
	x, y := w.logical(client)
	w.p.enterUI()
	region := w.h.WindowRegionAt(x, y)
	w.p.leaveUI()
	switch region {
	case platform.WindowRegionMove:
		return htCaption, true
	case platform.WindowRegionMinimize:
		return htMinButton, true
	case platform.WindowRegionMaximize:
		return htMaxButton, true
	case platform.WindowRegionClose:
		return htClose, true
	default:
		return htClient, true
	}
}

func (w *window) inClientRect(pt point) bool {
	r := clientRect(w.hwnd)
	return pt.x >= 0 && pt.x < r.right && pt.y >= 0 && pt.y < r.bottom
}

func (w *window) clientPoint(screen point) point {
	call(procScreenToClient, w.hwnd, uintptr(unsafe.Pointer(&screen)))
	return screen
}

func titleBarButton(hit uintptr) bool {
	return hit == htMinButton || hit == htMaxButton || hit == htClose
}
