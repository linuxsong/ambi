package win32

import (
	"math"

	"github.com/linuxsong/ambi/internal/platform"
)

const (
	htError           int16  = -2
	wmNCLButtonDown   uint32 = 0x00a1
	wmNCLButtonDblClk uint32 = 0x00a3
	wmLButtonDown     uint32 = 0x0201
)

var (
	resizableTitleBarControls = [...]platform.WindowControl{platform.WindowControlMinimize, platform.WindowControlMaximize, platform.WindowControlClose}
	fixedTitleBarControls     = [...]platform.WindowControl{platform.WindowControlMinimize, platform.WindowControlClose}
	closeOnlyTitleBarControls = [...]platform.WindowControl{platform.WindowControlClose}
)

// win32WindowStyles returns the Win32 WS_* and WS_EX_* creation styles for a
// window kind and resizability setting. Dialog and utility windows drop both
// minimize and maximize boxes, and utility windows add WS_EX_TOOLWINDOW so they
// stay off the taskbar and Alt-Tab switcher.
func win32WindowStyles(kind platform.WindowKind, resizable bool) (style, exStyle uintptr) {
	style = wsOverlappedWindow
	if !resizable {
		style &^= wsThickFrame | wsMaximizeBox
	}
	switch kind {
	case platform.WindowKindRegular:
	case platform.WindowKindDialog:
		style &^= wsMinimizeBox | wsMaximizeBox
	case platform.WindowKindUtility:
		style &^= wsMinimizeBox | wsMaximizeBox
		exStyle |= wsExToolWindow
	}
	return style, exStyle
}

// win32TitleBarControlsForStyle selects the drawn title-bar controls matching
// the active Win32 window style.
func win32TitleBarControlsForStyle(style uintptr) []platform.WindowControl {
	if style&wsMaximizeBox == 0 && style&wsMinimizeBox == 0 {
		return closeOnlyTitleBarControls[:]
	}
	if style&wsMaximizeBox == 0 {
		return fixedTitleBarControls[:]
	}
	return resizableTitleBarControls[:]
}

// win32CenterRectOverParent centers an outer window of size (outerW, outerH)
// over anchor when hasAnchor holds and anchor is non-empty, or over work
// otherwise, clamping the resulting origin into work.
func win32CenterRectOverParent(outerW, outerH int32, anchor rect, hasAnchor bool, work rect) rect {
	w := max(int64(1), int64(outerW))
	h := max(int64(1), int64(outerH))
	base := work
	if hasAnchor && int64(anchor.right)-int64(anchor.left) > 0 && int64(anchor.bottom)-int64(anchor.top) > 0 {
		base = anchor
	}
	var ox64, oy64 int64
	if int64(base.right)-int64(base.left) > 0 && int64(base.bottom)-int64(base.top) > 0 {
		ox64 = int64(base.left) + (int64(base.right)-int64(base.left)-w)/2
		oy64 = int64(base.top) + (int64(base.bottom)-int64(base.top)-h)/2
	}
	clampI32 := func(v int64) int32 {
		return int32(max(int64(math.MinInt32), min(int64(math.MaxInt32), v)))
	}
	cw := int32(min(int64(math.MaxInt32), w))
	ch := int32(min(int64(math.MaxInt32), h))
	ox, oy := win32ClampOriginToWorkArea(clampI32(ox64), clampI32(oy64), cw, ch, work)
	return rect{
		left:   ox,
		top:    oy,
		right:  clampI32(int64(ox) + w),
		bottom: clampI32(int64(oy) + h),
	}
}

// win32ShouldBounceModalCursor reports whether WM_SETCURSOR's lParam represents
// a primary mouse click on a disabled window blocked by an in-process modal
// window (while no native COM file modal dialog owns input on its branch).
func win32ShouldBounceModalCursor(modalBlocked, ownedDialogActive bool, lParam uintptr) bool {
	if !modalBlocked || ownedDialogActive {
		return false
	}
	if int16(lParam&0xffff) != htError {
		return false
	}
	msg := uint32(lParam >> 16 & 0xffff)
	return msg == wmLButtonDown || msg == wmNCLButtonDown || msg == wmNCLButtonDblClk
}

// win32ParentPlacementTarget resolves the monitor and screen-space anchor rect
// from a minimized or off-screen parent's workspace normalPosition.
func win32ParentPlacementTarget(normalPos rect, displays []win32Display, fallbackDPI uint32) (win32Display, rect, bool) {
	if normalPos.width() <= 0 || normalPos.height() <= 0 || len(displays) == 0 {
		return win32Display{}, rect{}, false
	}
	idx := win32BestDisplayIndexForWorkspaceRect(normalPos, displays)
	if idx < 0 || idx >= len(displays) {
		return win32Display{}, rect{}, false
	}
	mon := displays[idx]
	if mon.dpi == 0 {
		mon.dpi = fallbackDPI
	}
	if mon.dpi == 0 {
		mon.dpi = 96
	}
	return mon, win32WorkspaceToScreen(normalPos, mon.bounds, mon.work), true
}

// win32ResolveParentCenteredPlan builds a first-show placement plan centered
// over a parent window on target's monitor when no explicit Placement exists.
func win32ResolveParentCenteredPlan(
	lw, lh, minW, minH, maxW, maxH float32,
	target win32Display,
	anchor rect,
	hasAnchor bool,
	fallbackDPI uint32,
	outerAtDPI func(physW, physH int32, dpi uint32) rect,
) win32RestorePlan {
	targetDPI := target.dpi
	if targetDPI == 0 {
		targetDPI = fallbackDPI
	}
	if targetDPI == 0 {
		targetDPI = 96
	}
	targetScale := scaleForDPI(targetDPI)
	normMinW, normMinH, normMaxW, normMaxH := platform.NormalizeSizeLimits(minW, minH, maxW, maxH)
	curW, curH := platform.ClampContentSize(lw, lh, normMinW, normMinH, normMaxW, normMaxH)

	measure := func(cw, ch float32) rect {
		pw, ph := physical(cw, targetScale), physical(ch, targetScale)
		if outerAtDPI != nil {
			return outerAtDPI(pw, ph, targetDPI)
		}
		return rect{0, 0, pw, ph}
	}
	for range 2 {
		measured := measure(curW, curH)
		newW, newH, shrunk, fitsWork := win32FitMeasuredToWorkArea(curW, curH, measured.width(), measured.height(), target.work, targetScale)
		if !fitsWork || !shrunk {
			break
		}
		curW, curH = newW, newH
	}
	measured := measure(curW, curH)
	outerRect := win32CenterRectOverParent(measured.width(), measured.height(), anchor, hasAnchor, target.work)
	return win32RestorePlan{
		clampedW:     curW,
		clampedH:     curH,
		hasPosition:  true,
		outerRect:    outerRect,
		targetDPI:    targetDPI,
		targetBounds: target.bounds,
		targetWork:   target.work,
	}
}

// win32ShouldApplyDeferredInitialState reports whether a deferred initial
// Maximized or FullScreen phase can be committed without stealing focus.
// FullScreen transitions use SWP_NOACTIVATE|SWP_NOZORDER so they are safe in
// the background whenever the window is not minimized (iconic).
// Maximized transitions must use ShowWindow(SW_SHOWMAXIMIZED), which always
// activates the window in Win32; therefore PendingMaximized is only consumed
// when the window is already foreground, maximizable, not iconic, and not in
// a move/resize loop.
func win32ShouldApplyDeferredInitialState(
	phase win32GeometryPhase,
	isForeground bool,
	canMax bool,
	iconic bool,
	inSizeMove bool,
) bool {
	if iconic {
		return false
	}
	switch phase {
	case win32PhasePendingFullScreen:
		return true
	case win32PhasePendingMaximized:
		return isForeground && canMax && !inSizeMove
	default:
		return false
	}
}
