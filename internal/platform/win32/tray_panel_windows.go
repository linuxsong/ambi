//go:build windows

package win32

import (
	"errors"
	"fmt"
	"time"
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
	"golang.org/x/sys/windows"
)

var (
	_ platform.TrayPanelSupport        = (*plat)(nil)
	_ platform.TrayPanel               = (*trayPanel)(nil)
	_ platform.TrayPanelWorkArea       = (*trayPanel)(nil)
	_ platform.TrayPanelAnchoredSizing = (*trayPanel)(nil)
	_ platform.AppearanceWindow        = (*trayPanel)(nil)
	_ platform.BufferSizer             = (*trayPanel)(nil)
	_ platform.Occlusion               = (*trayPanel)(nil)
	_ platform.VisibleArea             = (*trayPanel)(nil)
	_ platform.DeferredDestroy         = (*trayPanel)(nil)
)

// trayPanel implements platform.TrayPanel using a WS_POPUP | WS_EX_TOOLWINDOW |
// WS_EX_TOPMOST window anchored to a notification area tray icon.
type trayPanel struct {
	*window
	owner         *tray
	panelWidth    float32
	panelHeight   float32
	hasLastAnchor bool
	lastAnchor    platform.TrayAnchor
	blurWasOpen   bool
	blurSuppress  time.Duration
}

// NewTrayPanel implements platform.TrayPanelSupport.
func (p *plat) NewTrayPanel(tr platform.Tray, opts platform.TrayPanelOptions, h platform.Handler) (platform.TrayPanel, error) {
	if h == nil {
		return nil, errors.New("win32: NewTrayPanel requires a handler")
	}
	if !p.running || p.isDead() || p.shuttingDown || p.quit.Load() {
		return nil, errors.New("win32: NewTrayPanel called outside Run")
	}
	if !p.onUIThread() {
		return nil, errors.New("win32: NewTrayPanel called off the UI thread")
	}
	owner, ok := tr.(*tray)
	if !ok || owner == nil || owner.closed || owner.p != p {
		return nil, errors.New("win32: NewTrayPanel requires an open win32 tray")
	}
	if p.helper == 0 {
		return nil, errors.New("win32: NewTrayPanel called without helper window")
	}
	if err := findProcs(trayProcs); err != nil {
		return nil, err
	}

	pw, ph := normalizeTrayPanelSize(opts.Width, opts.Height)
	dpi := dpiForWindow(p.helper)
	if dpi == 0 {
		dpi = uint32(call(procGetDpiForSystem))
	}
	scale := scaleForDPI(dpi)
	w := &window{
		p:          p,
		h:          h,
		style:      uintptr(wsPopup | wsClipChildren | wsClipSiblings),
		dpi:        dpi,
		hidden:     true,
		noMenuBar:  true,
		appearance: opts.Appearance,
		pressed:    make(map[uint32]string),
	}
	tp := &trayPanel{
		window:      w,
		owner:       owner,
		panelWidth:  pw,
		panelHeight: ph,
	}
	w.panel = tp

	p.creating = w
	hwnd, _, err := procCreateWindowExW.Call(
		uintptr(wsExToolWindow|wsExTopmost),
		uintptr(unsafe.Pointer(classWindow)),
		uintptr(unsafe.Pointer(utf16Ptr("ambi tray panel"))),
		w.style,
		0, 0,
		uintptr(physical(pw, scale)), uintptr(physical(ph, scale)),
		p.helper, 0, p.instance, 0,
	)
	p.creating = nil
	if hwnd == 0 {
		delete(p.windows, w.hwnd)
		return nil, fmt.Errorf("win32: CreateWindowExW tray panel: %w", err)
	}

	call(procImmAssociateContextEx, hwnd, 0, 0)
	setWindowCornerRound(hwnd)
	setDarkTitleBar(hwnd, darkTitleBar(w.appearance, p.DarkAppearance()))

	w.dpi = dpiForWindow(hwnd)
	r := clientRect(hwnd)
	w.width, w.height = r.width(), r.height()
	w.reported = w.logicalSize()
	p.order = append(p.order, w)
	w.ready = true
	w.initAccessibility()
	owner.setPanel(tp)
	return tp, nil
}

func (tp *trayPanel) rememberAnchor(anchor *platform.TrayAnchor) {
	if anchor != nil {
		tp.lastAnchor = *anchor
		tp.hasLastAnchor = true
		return
	}
	tp.hasLastAnchor = false
}

func (tp *trayPanel) activeAnchor(anchor *platform.TrayAnchor) *platform.TrayAnchor {
	if anchor != nil {
		copied := *anchor
		return &copied
	}
	if tp.hasLastAnchor {
		copied := tp.lastAnchor
		return &copied
	}
	return nil
}

// ShowAtTray implements platform.TrayPanel.
func (tp *trayPanel) ShowAtTray(anchor *platform.TrayAnchor) {
	if tp.closed {
		return
	}
	tp.clearPendingDeactivation()
	if tp.owner != nil {
		tp.owner.clearSuppressToggle()
	}
	tp.rememberAnchor(anchor)
	in := tp.resolveAnchor(tp.activeAnchor(anchor))
	mon := tp.queryTargetMonitor(in)
	target := computeWin32PanelPlacement(in, platform.Size{W: tp.panelWidth, H: tp.panelHeight}, mon)

	oldDPI := tp.dpi
	tp.dpi = mon.dpi
	wasHidden := tp.hidden
	call(procSetWindowPos, tp.hwnd, hwndTopmost,
		uintptr(target.left), uintptr(target.top),
		uintptr(target.width()), uintptr(target.height()),
		uintptr(swpShowWindow|swpNoActivate))
	if tp.closed {
		return
	}
	if dpi := dpiForWindow(tp.hwnd); dpi != 0 {
		tp.dpi = dpi
	}
	if tp.dpi != oldDPI {
		tp.accessibilityScaleChanged()
	}
	r := clientRect(tp.hwnd)
	tp.width, tp.height = r.width(), r.height()
	tp.reportSize()
	if tp.closed {
		return
	}

	tp.hidden = false
	if wasHidden {
		tp.p.enterUI()
		tp.h.VisibilityChanged(true)
		tp.p.leaveUI()
	}
	if !tp.closed {
		call(procSetForegroundWindow, tp.hwnd)
	}
	if !tp.closed {
		tp.RequestFrame()
	}
}

// HidePanel implements platform.TrayPanel.
func (tp *trayPanel) HidePanel() {
	if tp.closed || tp.hidden {
		return
	}
	tp.cancelAllPointers(false)
	if tp.closed || tp.hidden {
		return
	}
	tp.hidden = true
	tp.clearAccessibilityAnnouncements()
	tp.frameRequested = false
	tp.commitComposition()
	if tp.closed || !tp.hidden {
		return
	}
	call(procShowWindow, tp.hwnd, swHide)
	if tp.closed || !tp.hidden {
		return
	}
	tp.cancelAllPointers(false)
	if tp.closed || !tp.hidden {
		return
	}
	tp.p.enterUI()
	tp.h.VisibilityChanged(false)
	tp.p.leaveUI()
}

// SetContentSize implements platform.TrayPanel.
func (tp *trayPanel) SetContentSize(width, height float32) {
	tp.setContentSizeWithAnchor(width, height, nil)
}

// SetContentSizeAt implements platform.TrayPanelAnchoredSizing.
func (tp *trayPanel) SetContentSizeAt(width, height float32, anchor *platform.TrayAnchor) {
	tp.rememberAnchor(anchor)
	tp.setContentSizeWithAnchor(width, height, anchor)
}

func (tp *trayPanel) setContentSizeWithAnchor(width, height float32, anchor *platform.TrayAnchor) {
	if tp.closed {
		return
	}
	pw, ph := normalizeTrayPanelSize(width, height)
	tp.panelWidth, tp.panelHeight = pw, ph

	in := tp.resolveAnchor(tp.activeAnchor(anchor))
	mon := tp.queryTargetMonitor(in)
	target := computeWin32PanelPlacement(in, platform.Size{W: pw, H: ph}, mon)
	oldDPI := tp.dpi
	tp.dpi = mon.dpi

	flags := uintptr(swpNoZOrder | swpNoActivate)
	call(procSetWindowPos, tp.hwnd, 0,
		uintptr(target.left), uintptr(target.top),
		uintptr(target.width()), uintptr(target.height()),
		flags)
	if tp.closed {
		return
	}
	if dpi := dpiForWindow(tp.hwnd); dpi != 0 {
		tp.dpi = dpi
	}
	if tp.dpi != oldDPI {
		tp.accessibilityScaleChanged()
	}
	r := clientRect(tp.hwnd)
	tp.width, tp.height = r.width(), r.height()
	if !tp.hidden {
		tp.reportSize()
	}
}

// WorkAreaSize implements platform.TrayPanelWorkArea.
func (tp *trayPanel) WorkAreaSize(anchor *platform.TrayAnchor) (float32, float32, bool) {
	if tp.closed {
		return 0, 0, false
	}
	tp.rememberAnchor(anchor)
	in := tp.resolveAnchor(tp.activeAnchor(anchor))
	mon := tp.queryTargetMonitor(in)
	wPhys, hPhys := mon.work.width(), mon.work.height()
	if wPhys <= 0 || hPhys <= 0 {
		wPhys, hPhys = mon.monitor.width(), mon.monitor.height()
	}
	if wPhys <= 0 || hPhys <= 0 {
		return 0, 0, false
	}
	scale := scaleForDPI(mon.dpi)
	return float32(wPhys) / scale, float32(hPhys) / scale, true
}

func (tp *trayPanel) handleDPIChanged() {
	if tp.closed {
		return
	}
	pending, outermost := tp.applyDPIChanged()
	if !outermost {
		return
	}
	tp.flushDPIChangeNotifications(pending)
}

func (tp *trayPanel) applyDPIChanged() (pending win32DPIChangeState, outermost bool) {
	tp.dpiChange.begin()
	defer func() {
		pending, outermost = tp.dpiChange.end()
	}()
	in := tp.resolveAnchor(tp.activeAnchor(nil))
	mon := tp.queryTargetMonitor(in)
	mon.dpi = tp.dpi
	target := computeWin32PanelPlacement(in, platform.Size{W: tp.panelWidth, H: tp.panelHeight}, mon)
	call(procSetWindowPos, tp.hwnd, 0,
		uintptr(target.left), uintptr(target.top),
		uintptr(target.width()), uintptr(target.height()),
		uintptr(swpNoZOrder|swpNoActivate))
	if tp.closed {
		return
	}
	r := clientRect(tp.hwnd)
	tp.width, tp.height = r.width(), r.height()
	if !tp.hidden {
		tp.placeIME()
	}
	tp.accessibilityScaleChanged()
	if tp.dpiChange.sawSize {
		tp.resizeDirectManipulation()
	}
	return
}

func (tp *trayPanel) detachOwner() {
	if tp.owner != nil {
		o := tp.owner
		tp.owner = nil
		if o.panel == tp {
			o.setPanel(nil)
		}
	}
}

func (tp *trayPanel) clearPendingDeactivation() {
	tp.blurWasOpen = false
	tp.blurSuppress = 0
}

func (tp *trayPanel) noteDeactivating(activatingHwnd uintptr) {
	// ShowWindow(SW_HIDE) inside HidePanel can re-entrantly dispatch
	// WM_ACTIVATE(WA_INACTIVE) after tp.hidden flips to true; preserve the
	// pending blur decision captured while the panel was still open.
	if tp.hidden {
		return
	}
	tp.blurWasOpen = true
	tp.blurSuppress = 0
	if tp.owner == nil || tp.owner.closed {
		return
	}
	var cur point
	hasCur := call(procGetCursorPos, uintptr(unsafe.Pointer(&cur))) != 0
	if hasCur {
		if iconRect, ok := tp.owner.queryIconRect(); ok && pointInRectSlop(cur, iconRect, trayIconHitSlop) {
			tp.blurSuppress = win32SuppressIconWindow
			return
		}
	}
	if activatingHwnd != 0 && isTaskbarOrOverflowClass(winClassName(activatingHwnd)) {
		tp.blurSuppress = win32SuppressTaskbarWindow
		return
	}
	if hasCur {
		if under := windowFromPoint(cur); under != 0 {
			root := call(procGetAncestor, under, gaRoot)
			if root == 0 {
				root = under
			}
			if isTaskbarOrOverflowClass(winClassName(root)) {
				tp.blurSuppress = win32SuppressTaskbarWindow
			}
		}
	}
}

func (tp *trayPanel) finishDeactivated() {
	wasOpen := tp.blurWasOpen
	suppress := tp.blurSuppress
	tp.blurWasOpen = false
	tp.blurSuppress = 0
	if wasOpen && tp.hidden && suppress > 0 && tp.owner != nil && !tp.owner.closed {
		tp.owner.armSuppressToggle(suppress)
	}
}

func winClassName(hwnd uintptr) string {
	if hwnd == 0 {
		return ""
	}
	buf := make([]uint16, 128)
	n := call(procGetClassNameW, hwnd, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	if n == 0 {
		return ""
	}
	return windows.UTF16ToString(buf[:n])
}

func (t *tray) queryIconRect() (rect, bool) {
	if t.closed || !t.added || t.p.helper == 0 {
		return rect{}, false
	}
	id := notifyIconIdentifier{
		hWnd: t.p.helper,
		uID:  t.id,
	}
	id.cbSize = uint32(unsafe.Sizeof(id))
	var r rect
	hr := call(procShellNotifyIconGetRect, uintptr(unsafe.Pointer(&id)), uintptr(unsafe.Pointer(&r)))
	if int32(hr) != 0 || r.width() <= 0 || r.height() <= 0 {
		return rect{}, false
	}
	return r, true
}

func (t *tray) anchorFromEvent(x, y int32) platform.TrayAnchor {
	iconRect, hasIcon := t.queryIconRect()
	pt := point{x: x, y: y}

	var hmon uintptr
	if hasIcon {
		hmon = call(procMonitorFromRect, uintptr(unsafe.Pointer(&iconRect)), monitorNearest)
	}
	if hmon == 0 {
		hmon = monitorFromPoint(pt, monitorNearest)
	}
	if hmon == 0 && t.p.helper != 0 {
		hmon = call(procMonitorFromWindow, t.p.helper, monitorDefaultToPrimary)
	}

	dpi := monitorEffectiveDPI(hmon)
	if dpi == 0 && t.p.helper != 0 {
		dpi = dpiForWindow(t.p.helper)
	}
	if dpi == 0 {
		dpi = uint32(call(procGetDpiForSystem))
	}
	scale := scaleForDPI(dpi)

	anchor := platform.TrayAnchor{
		Gap:          trayPanelAnchorGap,
		FallbackEdge: platform.TrayEdgeBottom,
		HasPoint:     true,
		X:            float32(x) / scale,
		Y:            float32(y) / scale,
	}
	lastIn := win32AnchorInput{
		gap:          trayPanelAnchorGap,
		fallbackEdge: platform.TrayEdgeBottom,
		hasPoint:     true,
		pt:           pt,
	}
	if hasIcon {
		anchor.Rect = platform.Rect{
			X: float32(iconRect.left) / scale,
			Y: float32(iconRect.top) / scale,
			W: float32(iconRect.width()) / scale,
			H: float32(iconRect.height()) / scale,
		}
		lastIn.hasRect = true
		lastIn.iconRect = iconRect
	}
	t.lastAnchor = anchor
	t.lastAnchorIn = lastIn
	t.hasLastAnchor = true
	return anchor
}

func (tp *trayPanel) resolveAnchor(custom *platform.TrayAnchor) win32AnchorInput {
	if custom != nil {
		if tp.owner != nil && !tp.owner.closed && tp.owner.hasLastAnchor && *custom == tp.owner.lastAnchor {
			return tp.owner.lastAnchorIn
		}
		mon := tp.queryTargetMonitor(win32AnchorInput{})
		scale := scaleForDPI(mon.dpi)
		in := win32AnchorInput{
			gap:          custom.Gap,
			fallbackEdge: custom.FallbackEdge,
		}
		if in.gap <= 0 {
			in.gap = trayPanelAnchorGap
		}
		if custom.Rect.W > 0 && custom.Rect.H > 0 {
			in.hasRect = true
			in.iconRect = rect{
				left:   roundPixel(custom.Rect.X * scale),
				top:    roundPixel(custom.Rect.Y * scale),
				right:  roundPixel((custom.Rect.X + custom.Rect.W) * scale),
				bottom: roundPixel((custom.Rect.Y + custom.Rect.H) * scale),
			}
		}
		if custom.HasPoint {
			in.hasPoint = true
			in.pt = point{x: roundPixel(custom.X * scale), y: roundPixel(custom.Y * scale)}
		}
		return in
	}

	in := win32AnchorInput{
		gap:          trayPanelAnchorGap,
		fallbackEdge: platform.TrayEdgeBottom,
	}
	if tp.owner != nil && !tp.owner.closed {
		if r, ok := tp.owner.queryIconRect(); ok {
			in.hasRect = true
			in.iconRect = r
			return in
		}
		if tp.owner.hasLastEvent {
			in.hasPoint = true
			in.pt = tp.owner.lastEventPt
			return in
		}
	}
	var cur point
	if call(procGetCursorPos, uintptr(unsafe.Pointer(&cur))) != 0 {
		in.hasPoint = true
		in.pt = cur
	}
	return in
}

func (tp *trayPanel) queryTargetMonitor(in win32AnchorInput) monitorGeometry {
	var hmon uintptr
	switch {
	case in.hasRect:
		hmon = call(procMonitorFromRect, uintptr(unsafe.Pointer(&in.iconRect)), monitorNearest)
	case in.hasPoint:
		hmon = monitorFromPoint(in.pt, monitorNearest)
	default:
		hwnd := tp.hwnd
		if tp.owner != nil && tp.owner.p.helper != 0 {
			hwnd = tp.owner.p.helper
		}
		hmon = call(procMonitorFromWindow, hwnd, monitorDefaultToPrimary)
	}

	mon := monitorGeometry{dpi: tp.dpi}
	if mon.dpi == 0 {
		mon.dpi = uint32(call(procGetDpiForSystem))
	}
	if hmon != 0 {
		mi := monitorInfo{}
		mi.size = uint32(unsafe.Sizeof(mi))
		if call(procGetMonitorInfoW, hmon, uintptr(unsafe.Pointer(&mi))) != 0 {
			mon.monitor = mi.monitor
			mon.work = mi.work
		}
		if d := monitorEffectiveDPI(hmon); d != 0 {
			mon.dpi = d
		}
	}
	return mon
}

func monitorEffectiveDPI(hmon uintptr) uint32 {
	if hmon == 0 || procGetDpiForMonitor.Find() != nil {
		return 0
	}
	var dx, dy uint32
	hr := call(procGetDpiForMonitor, hmon, mdtEffectiveDPI, uintptr(unsafe.Pointer(&dx)), uintptr(unsafe.Pointer(&dy)))
	if int32(hr) != 0 || dx == 0 {
		return 0
	}
	return dx
}
