//go:build windows

package win32

import (
	"errors"
	"fmt"
	"log"
	"slices"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
	"golang.org/x/sys/windows"
)

type window struct {
	p     *plat
	h     platform.Handler
	hwnd  uintptr
	icons [2]uintptr // owned HICONs indexed by WM_SETICON kind

	menu      uintptr // the HMENU owned by the HWND
	menuDef   *menuDefinition
	menuHolds int // native menu commands awaiting wmAmbiMenuDone
	noMenuBar bool

	style         uintptr
	exStyle       uintptr
	dpi           uint32
	width, height int32   // client size in physical pixels, kept while minimized
	minWidth      float32 // normalized logical; 0 for none
	minHeight     float32
	maxWidth      float32 // normalized logical; 0 for none
	maxHeight     float32
	kind          platform.WindowKind
	modality      platform.WindowModality
	reported      [3]float32 // the size and scale last reported by Resized

	normalWidth, normalHeight float32
	reportedState             platform.WindowState
	geomPhase                 win32GeometryPhase
	savedRestore              win32SavedRestore
	pendingPlacement          string
	savedPlacement            string
	lastDisplayID             string
	displaySyncQueued         bool

	titleBarHeight      float32 // logical; 0 for a standard frame
	appearance          platform.WindowAppearance
	titleBarRightToLeft bool
	controlStyle        platform.WindowControlStyle
	placeWindowControls bool
	titleBarMaximized   bool // the state last reported by TitleBarChanged
	legacyOverlayFrame  bool // Windows 10 needs an explicit top border

	ready              bool // native initialization has finished; ShowWindow can now run
	opening            bool // NewWindow has not yet returned the handle to the caller
	closed             bool
	destroying         bool
	destroyPending     bool
	destroyed          bool
	destroyFailures    uint8
	destroyHolds       atomic.Int32
	hidden             bool // by Hide or WindowOptions.Hidden
	minimized          bool
	focused            bool
	modalBlocked       bool
	restoringAncestors bool
	inSizeMove         bool // in the system's move/resize loop
	inFrame            bool
	dpiChange          win32DPIChangeState
	activateGen        uint32

	frameCadence
	cursor platform.Cursor

	// Pointer state. hover is whether a Move was reported without a Leave since.
	hover             bool
	tracking          bool // TrackMouseEvent(TME_LEAVE) is armed
	trackingNonClient bool // likewise for TME_NONCLIENT
	mouseCapture
	pointers win32PointerState

	// Keyboard state.
	altGr       bool              // AltGr is held (see key)
	altTap      bool              // an unmodified Alt press is awaiting release
	ctrlPending bool              // the last key message was a left Ctrl press, at ctrlTime
	ctrlTime    uint32            // its message time
	chars       utf16Text         // WM_CHAR units waiting for a surrogate half
	pressed     map[uint32]string // key names of held keys by scan code, for releases
	ime         imeState

	webHosts      map[string]*webHost
	webSpecs      []platform.HostSpec
	webOrder      []uintptr
	webFocused    *webHost
	webMenuFocus  webMenuFocusState
	webMenuReqSeq uintptr
	webMenuReq    webMenuRequest
	webTabUp      bool
	webKeys       map[uint32]webKey

	drop     *dropTargetState
	dm       dmClient
	dmTried  bool
	parent   *window
	children []*window
	panel    *trayPanel // non-nil when backing a TrayPanel
	ax       *accessKitWindow
}

// NewWindow implements platform.Window. It must be called on the UI thread
// while Run runs.
func (p *plat) NewWindow(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
	if h == nil {
		return nil, errors.New("win32: nil window handler")
	}
	if !p.running || p.isDead() || p.shuttingDown || p.quit.Load() {
		return nil, errors.New("win32: NewWindow called outside Run")
	}
	if !p.onUIThread() {
		return nil, errors.New("win32: NewWindow called off the UI thread")
	}
	parent, err := validateWindowCreationOptions(p, opts)
	if err != nil {
		return nil, err
	}
	lw, lh, minW, minH, maxW, maxH := win32NormalizeInitialWindowGeometry(opts)
	style, exStyle := win32WindowStyles(opts.Kind, opts.Resizable)
	titleBarHeight := overlayHeight(opts)
	w := &window{
		p: p, h: h, opening: true, style: style, exStyle: exStyle, dpi: uint32(call(procGetDpiForSystem)),
		minWidth: minW, minHeight: minH, maxWidth: maxW, maxHeight: maxH, kind: opts.Kind, modality: opts.Modal,
		normalWidth: lw, normalHeight: lh,
		hidden: opts.Hidden, noMenuBar: opts.NoMenuBar || titleBarHeight > 0,
		titleBarHeight: titleBarHeight, placeWindowControls: opts.PlaceWindowControls, appearance: opts.Appearance,
		pressed: make(map[uint32]string),
	}
	w.width, w.height = physical(lw, w.scale()), physical(lh, w.scale())
	if !w.noMenuBar && p.menus != nil {
		w.menuDef = p.menus
		w.menu = newMenu(procCreateMenu, w.menuDef.items)
		if w.menu == 0 {
			return nil, errors.New("win32: could not create window menu")
		}
	}
	outer := w.outer(physical(lw, w.scale()), physical(lh, w.scale()))
	var ownerHWND uintptr
	if parent != nil {
		ownerHWND = parent.hwnd
	}
	// The window procedure binds w to the window at its first message,
	// which arrives before CreateWindowExW returns.
	p.creating = w
	hwnd, _, err := procCreateWindowExW.Call(exStyle, uintptr(unsafe.Pointer(classWindow)),
		uintptr(unsafe.Pointer(utf16Ptr(opts.Title))), style, cwUseDefault, cwUseDefault,
		uintptr(outer.width()), uintptr(outer.height()), ownerHWND, w.menu, p.instance, 0)
	p.creating = nil
	if hwnd == 0 {
		delete(p.windows, w.hwnd)
		if w.menu != 0 {
			call(procDestroyMenu, w.menu)
		}
		return nil, fmt.Errorf("win32: CreateWindowExW: %w", err)
	}
	w.attachToParentModel(parent)
	// No input method until a text field is focused (SetTextInput).
	call(procImmAssociateContextEx, hwnd, 0, 0)
	if w.overlay() {
		build := windows.RtlGetVersion().BuildNumber
		w.controlStyle = windowControlStyleForBuild(build)
		if build < windows11Build {
			w.legacyOverlayFrame = true
			margins := [4]int32{0, 0, 1, 0} // MARGINS: left, right, top, bottom
			call(procDwmExtendFrameIntoClientArea, hwnd, uintptr(unsafe.Pointer(&margins)))
		}
	}
	w.dpi = dpiForWindow(hwnd)
	initState := win32NormalizeInitialState(opts)
	w.geomPhase = win32PhaseInitializing
	var restorePlan win32RestorePlan
	var hasRestorePos bool
	if opts.Hidden {
		if _, ok := decodeWin32Placement(opts.Placement); ok {
			w.pendingPlacement = opts.Placement
		}
		restorePlan, hasRestorePos = w.applyRestorePlacementBeforeShow(w.pendingPlacement, false)
	} else {
		if parent != nil && opts.Modal == platform.WindowModalityWindow && p.higherPriorityModalBlockerFor(w) == nil {
			w.restoreMinimizedOwners()
			if w.closed {
				return nil, errors.New("win32: window closed while opening")
			}
		}
		restorePlan, hasRestorePos = w.applyRestorePlacementBeforeShow(opts.Placement, false)
	}
	r := clientRect(hwnd)
	w.width, w.height = r.width(), r.height()
	if !opts.Hidden && w.width > 0 && w.height > 0 && !hasRestorePos {
		s := w.logicalSize()
		w.normalWidth, w.normalHeight = s[0], s[1]
	}
	w.reported = w.logicalSize()
	w.loadWindowIcons()
	setDarkTitleBar(hwnd, darkTitleBar(w.appearance, p.DarkAppearance()))
	p.order = append(p.order, w)
	w.ready = true
	w.refreshDisplayOwnership(false)
	w.registerDropTarget()
	w.initAccessibility()
	deferredInitialShow := false
	if !opts.Hidden {
		p.enterUI()
		if blocker := p.higherPriorityModalBlockerFor(w); blocker != nil {
			deferredInitialShow = true
			call(procShowWindow, hwnd, swShowNoActivate)
			if blocker.hwnd != 0 && !w.closed && !w.hidden {
				call(procSetWindowPos, hwnd, blocker.hwnd, 0, 0, 0, 0, swpNoMove|swpNoSize|swpNoActivate)
			}
		} else {
			switch initState {
			case platform.WindowStateMaximized:
				if hasRestorePos {
					wp := windowPlacement{
						length:         uint32(unsafe.Sizeof(windowPlacement{})),
						showCmd:        swShowMaximized,
						normalPosition: win32ScreenToWorkspace(restorePlan.outerRect, restorePlan.targetBounds, restorePlan.targetWork),
					}
					call(procSetWindowPlacement, hwnd, uintptr(unsafe.Pointer(&wp)))
				} else {
					call(procShowWindow, hwnd, swShowMaximized)
				}
			case platform.WindowStateFullScreen:
				call(procShowWindow, hwnd, swShow)
				if !w.closed && !w.hidden {
					w.captureNormalPlacementNow()
					w.enterFullScreen(false)
				}
			default:
				call(procShowWindow, hwnd, swShowNormal)
			}
		}
		p.leaveUI()
	}
	if !w.closed {
		r = clientRect(hwnd)
		w.width, w.height = r.width(), r.height()
		w.reported = w.logicalSize()
		w.reportedState = w.currentState()
		w.titleBarMaximized = w.Maximized()
		if !opts.Hidden && !hasRestorePos && w.reportedState == platform.WindowStateNormal && w.width > 0 && w.height > 0 {
			s := w.logicalSize()
			w.normalWidth, w.normalHeight = s[0], s[1]
		}
	}
	if w.geomPhase == win32PhaseInitializing {
		if opts.Hidden || deferredInitialShow {
			w.geomPhase = win32InitialPendingPhase(initState)
		} else {
			w.geomPhase = win32PhaseIdle
		}
	}
	if !opts.Hidden && !w.closed && !w.hidden {
		w.refreshPlacement()
	}
	if w.closed {
		return nil, errors.New("win32: window closed while opening")
	}
	w.finishOpening()
	return w, nil
}

// FocusChanged can run user code that immediately closes the window.
// Defer that first notification until the caller owns the returned handle.
func (w *window) finishOpening() {
	w.opening = false
	if w.ime.focused {
		w.p.Post(func() {
			if !w.closed && w.ime.focused {
				w.focusChanged(true)
			}
		})
	}
}

// wndProc is the window procedure of every Ambi window.
func wndProc(hwnd, m, wParam, lParam uintptr) uintptr {
	defer func() {
		if r := recover(); r != nil {
			platform.FatalFFIPanic(r)
		}
	}()
	p := active.Load()
	if p == nil {
		return defWindowProc(hwnd, m, wParam, lParam)
	}
	w := p.windows[hwnd]
	if w == nil {
		if w = p.pendingDestroyWindow(hwnd); w != nil {
			if w.interceptClosedWMGetObject(hwnd, uint32(m), lParam) {
				return 0
			}
			res := defWindowProc(hwnd, m, wParam, lParam)
			if uint32(m) == wmNCDestroy {
				w.completeNCDestroy(hwnd)
			}
			return res
		}
		if w = p.creating; w == nil {
			return defWindowProc(hwnd, m, wParam, lParam)
		}
		p.creating = nil
		w.hwnd = hwnd
		p.windows[hwnd] = w
	}
	res := w.handle(uint32(m), wParam, lParam)
	if uint32(m) == wmNCDestroy {
		w.completeNCDestroy(hwnd)
	}
	return res
}

func (w *window) scale() float32 { return scaleForDPI(w.dpi) }

// DragThreshold returns the larger drag metric in logical pixels for this
// window. Read the current DPI so moving one window never changes another.
func (w *window) DragThreshold() float32 {
	return w.dragThreshold(systemMetric)
}

func (w *window) dragThreshold(metric func(int, uint32) int32) float32 {
	dpi := w.dpi
	if dpi == 0 {
		dpi = 96
	}
	px := max(metric(smCXDrag, dpi), metric(smCYDrag, dpi))
	if px <= 0 {
		return 4
	}
	return min(64, max(1, float32(px)/scaleForDPI(dpi)))
}

func (w *window) logicalSize() [3]float32 {
	s := w.scale()
	return [3]float32{float32(w.width) / s, float32(w.height) / s, s}
}

// outer returns the window rectangle for a client area of width×height
// physical pixels.
func (w *window) outer(width, height int32) rect {
	r := rect{0, 0, width, height}
	var hasMenu uintptr
	if w.menu != 0 {
		hasMenu = 1
	}
	call(procAdjustWindowRectExForDpi, uintptr(unsafe.Pointer(&r)), w.style, hasMenu, w.exStyle, uintptr(w.dpi))
	if w.overlay() {
		r.top = 0 // the title bar band is part of the requested client size
	}
	if hasMenu != 0 && w.hwnd != 0 && width > 0 {
		// AdjustWindowRectExForDpi includes one row. At this outer width
		// the default client origin is (0, 0) for one row; extra rows
		// move its top down. A tall rectangle measures even a menu that
		// would otherwise consume the whole requested client height.
		measure := r
		measure.bottom = 0x7fff
		call(procDefWindowProcW, w.hwnd, wmNCCalcSize, 0, uintptr(unsafe.Pointer(&measure)))
		r.bottom += max(0, measure.top)
	}
	return r
}

func (w *window) def(m uint32, wParam, lParam uintptr) uintptr {
	return defWindowProc(w.hwnd, uintptr(m), wParam, lParam)
}

func (w *window) handle(m uint32, wParam, lParam uintptr) uintptr {
	if w.closed {
		if w.interceptClosedWMGetObject(w.hwnd, m, lParam) {
			return 0
		}
		return w.def(m, wParam, lParam)
	}
	// Messages sent while CreateWindowExW runs.
	switch m {
	case wmGetMinMaxInfo:
		w.minMaxInfo((*minMaxInfo)(addrPointer(lParam)))
		return 0
	case wmNCCalcSize:
		if w.overlayActive() && wParam != 0 {
			return w.calcOverlayClient(wParam, lParam)
		}
	case wmEraseBkgnd:
		return 1 // the GPU surface covers the client area
	case wmSize:
		w.resized(wParam, lParam)
		return 0
	}
	if !w.ready {
		if w.opening && (m == wmSetFocus || m == wmKillFocus) {
			// CreateWindowExW may send focus before the first ShowWindow.
			w.ime.focused = m == wmSetFocus
			return 0
		}
		return w.def(m, wParam, lParam)
	}
	switch m {
	case wmGetObject:
		if lres, ok := w.handleWMGetObject(wParam, lParam); ok {
			return lres
		}
	case wmPaint:
		call(procValidateRect, w.hwnd, 0)
		return 0
	case wmEnterSizeMove:
		w.inSizeMove = true
		w.syncAccessibilityFocus()
		return 0
	case wmExitSizeMove:
		w.inSizeMove = false
		w.syncAccessibilityFocus()
		if w.isLiveVisible() && w.hasPendingInitialState() && !w.effectiveModalBlocked() && w.p != nil {
			w.p.Post(w.applyPendingInitialStateIfSafe)
		}
		return 0
	case wmEnterMenuLoop:
		w.setAccessibilityMenuLoop(true)
	case wmExitMenuLoop:
		w.setAccessibilityMenuLoop(false)
	case wmWindowPosChanged:
		w.queueDisplayOwnershipSync()
		w.notifyUIAWindowPosChanged(lParam)
	case wmMove:
		if w.geomPhase.isFullScreen() {
			w.syncFullScreenBounds()
		}
		if !w.closed {
			w.webViewParentMoved()
			if !w.geomPhase.suppressingCallbacks() && w.panel == nil && !w.minimized && call(procIsIconic, w.hwnd) == 0 {
				w.refreshPlacement()
				w.queueDisplayOwnershipSync()
				w.p.enterUI()
				w.h.Moved()
				w.p.leaveUI()
			}
		}
	case wmDPIChanged:
		w.handleDPIChanged(wParam, lParam)
		return 0
	case wmNCHitTest:
		if w.overlayActive() {
			if hit, ok := w.overlayHitTest(lParamPoint(lParam)); ok {
				return hit
			}
		}
	case wmNCActivate:
		if w.legacyOverlayFrame && !w.minimized && !w.geomPhase.fullScreenStyleActive() {
			// Keep the active state change without repainting the old caption.
			return w.def(m, wParam, ^uintptr(0))
		}
	case wmActivate:
		if !w.handleActivate(wParam, lParam) {
			return 0
		}
	case wmSetFocus:
		if w.webMenuFocus != menuWebFocusIdle {
			w.focusChanged(true)
			return 0
		}
		w.ime.focused = true
		if w.syncIMEContext() {
			w.placeIME()
		}
		w.focusChanged(true)
		w.syncAccessibilityFocus()
		return 0
	case wmKillFocus:
		w.commitComposition()
		if w.closed {
			return 0
		}
		if w.webMenuFocus == menuWebFocusRestoring &&
			(!w.webOwnsFocus(wParam) || (w.webFocused != nil && wParam != w.webFocused.container)) {
			w.webMenuFocus = menuWebFocusIdle
		}
		w.ime.focused = false
		w.syncIMEContext()
		w.syncAccessibilityFocus()
		w.altGr, w.altTap, w.ctrlPending, w.chars = false, false, false, utf16Text{}
		clear(w.pressed)
		if !w.webOwnsFocus(wParam) {
			w.focusChanged(false)
			if w.panel != nil {
				w.panel.finishDeactivated()
			}
		}
		return 0
	case wmClose:
		w.p.enterUI()
		allow := w.h.CloseRequested()
		w.p.leaveUI()
		if allow {
			w.Close()
		}
		return 0
	case wmDestroy:
		// Only reached when something other than Close destroys the
		// window; the window still exists.
		hwnd := w.hwnd
		w.destroyed = true
		w.p.untrackPendingDestroy(w)
		firstPanic := w.retire()
		firstPanic = win32MergePanic(firstPanic, win32CallRecover(func() {
			w.p.enterUI()
			defer w.p.leaveUI()
			w.h.Closed()
		}))
		w.p.drainUIADisconnectQueueForDestroy()
		// retire already removed hwnd from p.windows, so the trailing WM_NCDESTROY
		// falls through to DefWindowProcW and needs completeNCDestroy here.
		w.completeNCDestroy(hwnd)
		if firstPanic != nil {
			panic(firstPanic)
		}
		return 0
	case wmSetCursor:
		if win32ShouldBounceModalCursor(w.modalBlocked, w.ownsDialogOwner(), lParam) {
			w.p.Post(func() {
				if w.isLive() && w.modalBlocked && !w.ownsDialogOwner() {
					w.bounceModalClick()
				}
			})
			return 1
		}
		if lParam&0xffff == htClient {
			call(procSetCursor, w.p.cursor(w.cursor))
			return 1
		}
	case wmCommand:
		if uint16(wParam>>16) == 0 && lParam == 0 && w.menuDef != nil {
			d := w.menuDef
			if cmd := int(uint16(wParam)); cmd > 0 && cmd <= len(d.ids) && d.onSelect != nil {
				held := w.menuHolds > 0
				if held {
					w.menuHolds++
				}
				w.p.enterUI()
				d.onSelect(d.ids[cmd-1])
				w.p.leaveUI()
				if held {
					w.finishMenuCommand()
				}
			}
			return 0
		}
	case wmMenuChar:
		// Windows has already tried explicit mnemonics and title initials.
		if w.menu != 0 && wParam>>16&mfSysMenu == 0 {
			return mncClose << 16
		}
	case wmAmbiMenuDone:
		w.finishMenuCommand()
		return 0
	case wmAmbiSystemMenu:
		w.showSystemMenu(wParam, lParam)
		return 0
	case wmAmbiWebMenu:
		return w.handleWebMenuRequest(wParam)
	case wmSysCommand:
		// Alt and F10 activate an installed menu bar. Alt+Space opens
		// the system menu even on windows without a bar.
		command := wParam & 0xfff0
		if w.modalBlocked {
			switch command {
			case scMinimize, scMaximize, scMove, scSize:
				return 0
			case scRestore:
				if call(procIsZoomed, w.hwnd) != 0 {
					return 0
				}
			}
		}
		if command == scMaximize && !w.canMaximize() {
			return 0
		}
		if command == scMinimize && w.style&wsMinimizeBox == 0 {
			return 0
		}
		if command == scKeyMenu || command == scMouseMenu {
			if w.menu == 0 && command == scKeyMenu && lParam != ' ' {
				return 0
			}
			if w.closed || w.hidden || w.p.menuWindow != nil || w.p.menuTray != nil || w.webMenuActive() {
				return 0
			}
			if call(procIsIconic, w.hwnd) != 0 {
				if command == scKeyMenu && lParam == ' ' {
					break
				}
				return 0
			}
			if !w.canOpenMenu() {
				return 0
			}
			if w.menu != 0 || w.overlay() {
				return w.trackMenu(wParam, lParam)
			}
		}
	case wmMouseMove:
		if res, ok := w.suppressMouseMessage(m); ok {
			return res
		}
		w.mouseMove(lParamPoint(lParam), false)
		return 0
	case wmMouseLeave:
		w.mouseLeave(false)
		return 0
	case wmLButtonDown, wmRButtonDown, wmMButtonDown:
		if res, ok := w.suppressMouseMessage(m); ok {
			return res
		}
		w.altTap = false
		if b, ok := win32PointerButton(m, wParam); ok {
			w.buttonDown(b, lParamPoint(lParam), false)
		}
		return 0
	case wmLButtonUp, wmRButtonUp, wmMButtonUp:
		if res, ok := w.suppressMouseMessage(m); ok {
			return res
		}
		if b, ok := win32PointerButton(m, wParam); ok {
			w.buttonUp(b, lParamPoint(lParam))
		}
		return 0
	case wmXButtonDown:
		if res, ok := w.suppressMouseMessage(m); ok {
			return res
		}
		w.altTap = false
		if b, ok := win32PointerButton(m, wParam); ok {
			w.buttonDown(b, lParamPoint(lParam), false)
			return 1
		}
	case wmXButtonUp:
		if res, ok := w.suppressMouseMessage(m); ok {
			return res
		}
		if b, ok := win32PointerButton(m, wParam); ok {
			w.buttonUp(b, lParamPoint(lParam))
			return 1
		}
	case wmNCMouseMove:
		if w.overlayActive() {
			if wParam == htCaption || titleBarButton(wParam) {
				w.mouseMove(w.clientPoint(lParamPoint(lParam)), true)
				return 0
			}
			w.leavePointer(postedTime())
		}
	case wmNCMouseLeave:
		if w.overlayActive() || w.trackingNonClient {
			w.mouseLeave(true)
			return 0
		}
	case wmNCLButtonDown, wmNCLButtonDblClk:
		w.altTap = false
		if w.overlayActive() && titleBarButton(wParam) {
			w.buttonDown(platform.PointerButtonPrimary, w.clientPoint(lParamPoint(lParam)), true)
			return 0
		}
	case wmNCLButtonUp:
		if w.overlayActive() && (titleBarButton(wParam) || w.buttons.Has(platform.PointerButtonPrimary)) {
			w.buttonUp(platform.PointerButtonPrimary, w.clientPoint(lParamPoint(lParam)))
			return 0
		}
	case wmNCRButtonDown, wmNCRButtonDblClk:
		w.altTap = false
		if w.overlayActive() && wParam == htCaption {
			w.buttonDown(platform.PointerButtonSecondary, w.clientPoint(lParamPoint(lParam)), true)
			return 0
		}
	case wmNCRButtonUp:
		if w.overlayActive() && (wParam == htCaption || w.buttons.Has(platform.PointerButtonSecondary)) {
			w.buttonUp(platform.PointerButtonSecondary, w.clientPoint(lParamPoint(lParam)))
			return 0
		}
	case wmNCMButtonDown, wmNCXButtonDown:
		w.altTap = false
	case wmCancelMode:
		w.altTap = false
		w.cancelAllPointers(false)
		if w.closed {
			return 0
		}
	case wmCaptureChanged:
		if lParam != w.hwnd {
			w.captureLost()
		}
		return 0
	case wmMouseWheel, wmMouseHWheel:
		w.wheel(m == wmMouseHWheel, wParam, lParam)
		return 0
	case wmDMPointerHitTest:
		if w.dm.ready {
			w.handleDMPointerHitTest(wParam)
			return 0
		}
	case wmPointerEnter, wmPointerLeave, wmPointerDown, wmPointerUpdate, wmPointerUp, wmPointerCaptureChanged:
		if res, ok := w.handlePointerMessage(m, wParam, lParam); ok {
			return res
		}
	case wmKeyDown, wmSysKeyDown, wmKeyUp, wmSysKeyUp:
		return w.key(m, wParam, lParam)
	case wmIMESetContext, wmIMERequest:
		return w.imeMessage(m, wParam, lParam)
	case wmIMEStartComposition, wmIMEComposition, wmIMEEndComposition:
		w.altTap = false
		return w.imeMessage(m, wParam, lParam)
	case wmChar:
		w.altTap = false
		// Text that no key press collected: characters sent with
		// SendInput(KEYEVENTF_UNICODE) or by tools that type them.
		if t := sanitizeText(string(w.chars.add(nil, uint16(wParam)))); t != "" {
			w.p.enterUI()
			if platform.MeasureInputTime {
				platform.NoteInputTime(w.h, messageTime())
			}
			w.h.Text(t)
			if platform.MeasureInputTime {
				platform.NoteInputTime(w.h, time.Time{})
			}
			w.p.leaveUI()
		}
		return 0
	case wmSysChar:
		w.altTap = false
		if w.menu == 0 && wParam != ' ' {
			return 0
		}
	case wmDeadChar, wmSysDeadChar:
		w.altTap = false
		return 0
	case wmIMEChar, wmIMEKeyDown, wmIMEKeyUp:
		w.altTap = false
	}
	return w.def(m, wParam, lParam)
}

func (w *window) minMaxInfo(mmi *minMaxInfo) {
	if w.closed || w.panel != nil {
		return
	}
	refWidth := w.width
	if refWidth <= 0 {
		refWidth = max(1, physical(w.normalWidth, w.scale()))
	}
	var work rect
	if w.hwnd != 0 {
		if hmon := call(procMonitorFromWindow, w.hwnd, monitorNearest); hmon != 0 {
			mi := monitorInfo{size: uint32(unsafe.Sizeof(monitorInfo{}))}
			if call(procGetMonitorInfoW, hmon, uintptr(unsafe.Pointer(&mi))) != 0 {
				work = mi.work
			}
		}
	}
	win32ApplyMinMaxTrackBounds(mmi, w.geomPhase.fullScreenStyleActive(), w.minWidth, w.minHeight, w.maxWidth, w.maxHeight,
		w.scale(), refWidth, work, w.outer)
}

func (w *window) handleDPIChanged(wParam, lParam uintptr) {
	w.dpi = uint32(wParam & 0xffff)
	w.p.monitorRefresh.invalidate()
	if w.panel != nil {
		w.panel.handleDPIChanged()
		return
	}
	if w.geomPhase.isInitializing() {
		return
	}
	pending, outermost := w.applyDPIChanged(lParam)
	if !outermost {
		return
	}
	w.flushDPIChangeNotifications(pending)
}

func (w *window) applyDPIChanged(lParam uintptr) (pending win32DPIChangeState, outermost bool) {
	w.dpiChange.begin()
	defer func() {
		pending, outermost = w.dpiChange.end()
	}()
	if w.geomPhase.isFullScreen() {
		w.syncFullScreenBounds()
	} else {
		r := (*rect)(addrPointer(lParam))
		flags := uintptr(swpNoZOrder | swpNoActivate)
		if w.overlay() {
			flags |= swpFrameChanged
		}
		call(procSetWindowPos, w.hwnd, 0, uintptr(r.left), uintptr(r.top), uintptr(r.width()), uintptr(r.height()), flags)
		if w.ready && !w.closed {
			w.updateNormalSizeAfterDPI(clientRect(w.hwnd), w.currentState())
		}
	}
	w.refreshPlacement()
	w.queueDisplayOwnershipSync()
	if !w.closed {
		w.placeIME()
		w.webViewDPIChanged()
		w.loadWindowIcons()
		w.accessibilityScaleChanged()
		if w.dpiChange.sawSize {
			w.resizeDirectManipulation()
		}
	}
	return
}

func (w *window) flushDPIChangeNotifications(pending win32DPIChangeState) {
	win32FlushDPIChange(pending, win32DPIChangeActions{
		skip:                 func() bool { return w.closed || (w.panel != nil && w.hidden) },
		closed:               func() bool { return w.closed },
		reportStateIfChanged: w.reportStateIfChanged,
		reportTitleBarMax:    w.reportTitleBarMaximized,
		shouldNotifyTitleBar: func() bool { return w.overlayActive() && !w.geomPhase.suppressingCallbacks() },
		notifyTitleBarChanged: func() {
			w.p.enterUI()
			w.h.TitleBarChanged()
			w.p.leaveUI()
		},
		reportSize:           w.reportSize,
		requestFrame:         w.RequestFrame,
		canDeliverSyncResize: w.canDeliverSyncResize,
		deliverSyncResizeFrame: func() {
			w.frameRequested = false
			w.deliverFrame(platform.FrameInfo{SyncResize: true})
		},
	})
}

func (w *window) canDeliverSyncResize() bool {
	return w.inSizeMove && w.frameRequested && !w.inFrame && !w.minimized && w.p.uiBusy == 0 && !w.closed && !(w.panel != nil && w.hidden)
}

// resized handles WM_SIZE. While the user moves or resizes the window, a
// requested frame is delivered right after Resized, so the content keeps up
// with the window edge inside the system's resize loop.
func (w *window) resized(wParam, lParam uintptr) {
	if wParam == sizeMinimized {
		w.minimized = true // the client area is 0×0; keep the last size
		if w.ready && !w.geomPhase.suppressingCallbacks() {
			if w.dpiChange.active() {
				w.dpiChange.recordSize(false, false)
				return
			}
			w.reportStateIfChanged()
			w.reportTitleBarMaximized()
		}
		return
	}
	restored := w.minimized
	w.minimized = false
	lo, hi := int32(lParam&0xffff), int32(lParam>>16&0xffff)
	w.width, w.height = lo, hi
	if r := clientRect(w.hwnd); r.width() >= 0x10000 || r.height() >= 0x10000 || (lo == 0 && r.width() > 0) || (hi == 0 && r.height() > 0) {
		w.width, w.height = r.width(), r.height()
	}
	if !w.ready || w.geomPhase.suppressingCallbacks() {
		return
	}
	if wParam == sizeMaximized && w.hasPendingInitialState() {
		w.geomPhase = win32PhaseIdle
	}
	if w.panel == nil && !w.geomPhase.isFullScreen() && wParam == sizeRestored && call(procIsZoomed, w.hwnd) == 0 && w.width > 0 && w.height > 0 {
		s := w.logicalSize()
		w.normalWidth, w.normalHeight = s[0], s[1]
	}
	if w.dpiChange.active() {
		w.dpiChange.recordSize(true, restored)
		return
	}
	if restored && w.geomPhase.isFullScreen() && !w.closed {
		w.syncFullScreenBounds()
	}
	w.refreshPlacement()
	w.reportStateIfChanged()
	w.reportSize()
	w.reportTitleBarMaximized()
	w.resizeDirectManipulation()
	if w.panel != nil && w.hidden {
		return
	}
	if restored && !w.closed {
		w.RequestFrame() // Occlusion: the window may be visible again
	}
	if w.canDeliverSyncResize() {
		w.frameRequested = false
		w.deliverFrame(platform.FrameInfo{SyncResize: true}) // not on a frame tick: no prediction
	}
}

func (w *window) reportSize() {
	if w.geomPhase.suppressingCallbacks() {
		return
	}
	if s := w.logicalSize(); s != w.reported && !w.closed {
		w.reported = s
		w.p.enterUI()
		defer w.p.leaveUI()
		w.h.Resized(s[0], s[1], s[2])
	}
}

func (w *window) deliverFrame(info platform.FrameInfo) {
	w.p.enterUI()
	w.inFrame = true
	w.h.Frame(info)
	w.inFrame = false
	if !w.closed && w.ax != nil {
		// Selections and compositions can change on a paint-only frame
		// without changing the published semantic nodes.
		if w.ax.adapter.Invalidate() || w.ax.updateNeeded {
			w.scheduleAccessibilityFlush()
		}
	}
	w.p.leaveUI()
	if !w.dmTried && !w.closed && !(w.panel != nil && w.hidden) {
		w.dmTried = true
		w.p.Post(func() {
			if !w.closed {
				w.initDirectManipulation()
				if w.dm.ready {
					w.dm.state.queueEnd = w.queueInterruptedEnd
				}
			}
		})
	}
}

func (w *window) queueInterruptedEnd(ev platform.ScrollEvent) {
	ev.X, ev.Y = w.dmCursorPos()
	ev.Mods = w.mods()
	w.dm.queued = append(w.dm.queued, ev)
	// An idle stop drains the queue immediately after endPumpTick. A new
	// interaction can arrive outside Update and needs the usual posted flush.
	if w.dm.state.pumping && !w.dm.inPump {
		w.scheduleDMEventFlush()
	}
}

func (w *window) focusChanged(focused bool) {
	if !w.opening && w.focused != focused {
		w.focused = focused
		w.p.enterUI()
		w.h.FocusChanged(focused)
		w.p.leaveUI()
	}
}

// ---- Pointer ----

func win32PointerButton(m uint32, wParam uintptr) (platform.PointerButton, bool) {
	switch m {
	case wmLButtonDown, wmLButtonUp:
		return platform.PointerButtonPrimary, true
	case wmRButtonDown, wmRButtonUp:
		return platform.PointerButtonSecondary, true
	case wmMButtonDown, wmMButtonUp:
		return platform.PointerButtonMiddle, true
	case wmXButtonDown, wmXButtonUp:
		switch uint16((wParam >> 16) & 0xffff) {
		case xbutton1:
			return platform.PointerButtonBack, true
		case xbutton2:
			return platform.PointerButtonForward, true
		}
	}
	return platform.PointerButtonNone, false
}

func lParamPoint(lParam uintptr) point {
	return point{int32(int16(lParam & 0xffff)), int32(int16(lParam >> 16 & 0xffff))}
}

func (w *window) logical(pt point) (x, y float32) {
	s := w.scale()
	return float32(pt.x) / s, float32(pt.y) / s
}

func (w *window) mods() platform.Modifiers { return modifiers(keyDown, w.altGr) }

// pointer reports a pointer event caused by the posted mouse message being
// handled.
func (w *window) pointer(phase platform.PointerPhase, pt point, b platform.PointerButton, clicks int) {
	w.pointerAt(phase, pt, b, clicks, postedTime())
}

// pointerAt reports a pointer event; at is zero when no input message caused
// it.
func (w *window) pointerAt(phase platform.PointerPhase, pt point, b platform.PointerButton, clicks int, at time.Time) {
	x, y := w.logical(pt)
	w.p.enterUI()
	w.h.Pointer(platform.PointerEvent{
		Phase:   phase,
		Type:    platform.PointerMouse,
		Primary: true,
		X:       x,
		Y:       y,
		Button:  b,
		Buttons: w.buttons,
		Clicks:  clicks,
		Mods:    w.mods(),
		Time:    at,
	})
	w.p.leaveUI()
}

// trackLeave arms the client or non-client leave notification.
func (w *window) trackLeave(nonClient bool) {
	tracked := &w.tracking
	t := trackMouseEvent{flags: tmeLeave, hwnd: w.hwnd}
	if nonClient {
		tracked = &w.trackingNonClient
		t.flags |= tmeNonClient
	}
	if *tracked {
		return
	}
	t.size = uint32(unsafe.Sizeof(t))
	*tracked = call(procTrackMouseEvent, uintptr(unsafe.Pointer(&t))) != 0
}

func (w *window) mouseMove(pt point, nonClient bool) {
	w.trackLeave(nonClient)
	w.hover = true
	w.pointer(platform.PointerMove, pt, platform.PointerButtonNone, 0)
}

func (w *window) mouseLeave(nonClient bool) {
	if nonClient {
		w.trackingNonClient = false
	} else {
		w.tracking = false
	}
	if !w.hover || w.buttons != 0 {
		return
	}
	if w.overlayActive() {
		hit := w.overlayPointerHit()
		if hit == htClient || hit == htCaption || titleBarButton(hit) {
			// The next move arms the new tracker. Arming it now may
			// immediately post another leave for the old mouse message.
			return
		}
	}
	w.leavePointer(postedTime())
}

// leavePointer reports PointerLeave; at is the causing input message's time,
// zero when a sent message (WM_CAPTURECHANGED) caused it.
func (w *window) leavePointer(at time.Time) {
	if w.hover && w.buttons == 0 {
		w.hover = false
		w.pointerAt(platform.PointerLeave, point{}, platform.PointerButtonNone, 0, at)
	}
}

// overlayPointerHit treats both client content and the overlay caption
// as inside the UI, but excludes real non-client edges and covered parts.
func (w *window) overlayPointerHit() uintptr {
	var pt point
	if call(procGetCursorPos, uintptr(unsafe.Pointer(&pt))) != 0 && windowFromPoint(pt) == w.hwnd {
		hit, _ := w.overlayHitTest(pt)
		return hit
	}
	return htNowhere
}

func windowFromPoint(pt point) uintptr {
	if unsafe.Sizeof(uintptr(0)) == 4 {
		return call(procWindowFromPoint, uintptr(pt.x), uintptr(pt.y))
	}
	return call(procWindowFromPoint, uintptr(uint32(pt.x))|uintptr(uint32(pt.y))<<32)
}

func (w *window) handleActivate(wParam, lParam uintptr) bool {
	w.activateGen++
	gen := w.activateGen
	active := wParam&0xffff != waInactive
	if w.panel != nil {
		if active {
			w.panel.clearPendingDeactivation()
		} else {
			w.panel.noteDeactivating(lParam)
		}
	}
	if !active && len(w.pointers.entries) > 0 {
		w.cancelAllPointers(false)
		if w.closed || w.activateGen != gen {
			return false
		}
	}
	w.webActivation(active)
	if active && !w.closed && w.activateGen == gen && w.panel == nil && !w.hidden &&
		w.hasPendingInitialState() && !w.effectiveModalBlocked() && w.p != nil {
		w.p.Post(w.applyPendingInitialStateIfSafe)
	}
	return !w.closed && w.activateGen == gen
}

func (w *window) buttonDown(b platform.PointerButton, pt point, nonClient bool) {
	bit, okMask := b.Mask()
	idx, okIdx := b.Index()
	if !okMask || !okIdx {
		return
	}
	if w.webFocused != nil {
		w.webFocused.returnWebFocus(0)
	}
	// A click ends the composition, as in native edit controls, before
	// the ui sees it and may move the caret or the focus.
	w.commitComposition()
	if w.closed {
		return
	}
	if w.buttons == 0 {
		call(procSetCapture, w.hwnd)
		if w.closed {
			return
		}
	}
	wasZero := w.buttons == 0
	w.buttons |= bit
	if wasZero {
		w.ncCapture = nonClient
	}
	t := uint32(call(procGetMessageTime))
	n := w.clicks.press(b, t, pt.x, pt.y, uint32(call(procGetDoubleClickTime)),
		systemMetric(smCXDoubleClk, w.dpi), systemMetric(smCYDoubleClk, w.dpi))
	w.downClicks[idx] = n
	w.hover = true
	w.pointer(platform.PointerDown, pt, b, n)
}

func (w *window) buttonUp(b platform.PointerButton, pt point) {
	bit, okMask := b.Mask()
	idx, okIdx := b.Index()
	if !okMask || !okIdx || w.buttons&bit == 0 {
		return // pressed elsewhere
	}
	w.buttons &^= bit
	if w.buttons == 0 {
		w.ncCapture = false
	}
	// Read before the handler, which may run a nested message loop.
	at := postedTime()
	w.pointerAt(platform.PointerUp, pt, b, w.downClicks[idx], at)
	if w.buttons == 0 && !w.closed {
		w.releaseOwnCapture()
		w.trackAfterCapture(at)
	}
}

func (w *window) releaseOwnCapture() {
	if call(procGetCapture) == w.hwnd {
		call(procReleaseCapture)
	}
}

// trackAfterCapture rearms leave tracking once the capture ends; at is the
// time for a resulting PointerLeave (see leavePointer).
func (w *window) trackAfterCapture(at time.Time) {
	if !w.overlayActive() {
		w.trackLeave(false)
		return
	}
	hit := w.overlayPointerHit()
	nonClient := hit == htCaption || titleBarButton(hit)
	if hit != htClient && !nonClient {
		w.leavePointer(at)
		return
	}
	w.trackLeave(nonClient)
	// A captured button release is a client message. Until the next move
	// Windows may still use that classification, immediately posting a
	// non-client leave instead of tracking the pointer. Try the other
	// tracker if the desired one did not arm.
	t := trackMouseEvent{size: uint32(unsafe.Sizeof(trackMouseEvent{})), flags: tmeQuery}
	call(procTrackMouseEvent, uintptr(unsafe.Pointer(&t)))
	if t.hwnd != w.hwnd || t.flags&tmeLeave == 0 {
		w.trackLeave(!nonClient)
	}
}

// captureLost cancels the held buttons when another window takes the
// mouse capture (a system menu, a window switch).
func (w *window) captureLost() {
	if w.buttons == 0 {
		return
	}
	w.p.enterUI()
	w.mouseCapture.cancel(w.mods(), func(e platform.PointerEvent) bool {
		w.h.Pointer(e)
		return !w.closed
	})
	w.p.leaveUI()
	if !w.closed && w.buttons == 0 {
		// WM_CAPTURECHANGED is sent: GetMessageTime is a stale earlier message.
		w.trackAfterCapture(time.Time{})
	}
}

// wheel reports WM_MOUSEWHEEL and WM_MOUSEHWHEEL, whose position is in
// screen coordinates. Windows does not tell touchpads from wheels here, so
// Precise is false.
func (w *window) wheel(horizontal bool, wParam, lParam uintptr) {
	x, y := w.logical(w.clientPoint(lParamPoint(lParam)))
	dx, dy := wheelScroll(int16(wParam>>16&0xffff), horizontal)
	e := platform.ScrollEvent{X: x, Y: y, DX: dx, DY: dy, Mods: w.mods()}
	if platform.MeasureInputTime {
		e.Time = messageTime()
	}
	w.p.enterUI()
	w.h.Scroll(e)
	w.p.leaveUI()
}

// ---- Keyboard ----

func vkToChar(vk uint32) uint32 { return uint32(call(procMapVirtualKeyW, uintptr(vk), mapvkVKToChar)) }

func scanCode(lParam uintptr) uint32 { return uint32(lParam>>16) & 0x1ff }

// nextChar removes the next message from the queue if it is a character
// message for this window, as TranslateMessage posts for the key being
// handled. The look is without PM_QS_* flags: with PM_QS_POSTMESSAGE,
// Windows 11 did not return the character of the first key handled after
// the thread woke up.
func (w *window) nextChar(c *msg) bool {
	if !peekMessage(c, w.hwnd, wmKeyDown, wmKeyLast, pmNoRemove) {
		return false
	}
	switch c.message {
	case wmChar, wmDeadChar, wmSysChar, wmSysDeadChar:
		// No input message has these numbers, so this takes the posted
		// message just seen.
		return peekMessage(c, w.hwnd, c.message, c.message, pmRemove)
	}
	return false
}

func (w *window) key(m uint32, wParam, lParam uintptr) uintptr {
	var at time.Time
	if platform.MeasureInputTime {
		at = messageTime() // before nextChar replaces the message time
	}
	vk := uint32(wParam)
	down := m == wmKeyDown || m == wmSysKeyDown
	if w.consumeWebTab(vk, down, lParam&kfRepeat != 0) {
		return 0
	}
	sys := m == wmSysKeyDown || m == wmSysKeyUp
	if !isModifierVK(vk) {
		if down {
			if lParam&kfRepeat == 0 {
				delete(w.webKeys, vk)
			}
		} else if reported, handled := w.releaseWebKey(vk, w.mods()); reported {
			delete(w.pressed, scanCode(lParam))
			w.altTap = false
			w.ctrlPending = false
			if !handled && sys && !w.closed {
				return w.def(m, wParam, lParam)
			}
			return 0
		}
	}
	alt := vk == vkMenu || vk == vkLMenu || vk == vkRMenu
	if !alt {
		w.altTap = false
	}
	// AltGr (right Alt on layouts with AltGr) arrives as a synthesized
	// left Ctrl press, then the right Alt press with the same message
	// time. The Ctrl press is remembered rather than recognized by looking
	// ahead: the right Alt may not be in the queue yet.
	ctrlPending := w.ctrlPending
	w.ctrlPending = false
	switch {
	case vk == vkProcess:
		return w.def(m, wParam, lParam) // the key went to the input method
	case vk == vkPacket:
		return 0 // its character comes as WM_CHAR
	case isModifierVK(vk):
		extended := lParam&kfExtended != 0
		switch {
		case vk == vkControl && !extended && down:
			w.ctrlPending, w.ctrlTime = true, uint32(call(procGetMessageTime))
		case alt && extended && !down:
			w.altGr = false
		case alt && extended && ctrlPending && w.ctrlTime == uint32(call(procGetMessageTime)):
			w.altGr = true
		}
		if alt {
			if altVK := normalizedWebAltVK(vk, lParam); altVK != 0 {
				if down && lParam&kfRepeat == 0 {
					delete(w.webKeys, altVK)
				} else if !down && w.consumeWebAltUp(altVK) {
					w.altTap = false
					return 0
				}
			}
			return w.altKey(m, wParam, lParam, down, sys, extended || vk == vkRMenu, at)
		}
		if sys {
			return w.def(m, wParam, lParam)
		}
		return 0
	}
	if !down {
		return w.keyUp(m, vk, wParam, lParam, at)
	}
	// TranslateMessage has posted the key's characters: take them now, so
	// KeyEvent.Text carries them.
	var text []byte
	var sysChars []msg
	var c msg
	for w.nextChar(&c) {
		switch c.message {
		case wmChar, wmSysChar:
			text = w.chars.add(text, uint16(c.wParam))
			if c.message == wmSysChar {
				sysChars = append(sysChars, c)
			}
		}
		// Dead keys (WM_DEADCHAR) type nothing yet: the next key's
		// character includes the accent.
	}
	s := sanitizeText(string(w.chars.flush(text)))
	name := keyName(vk, vkToChar)
	if name == "" {
		name = nameFromText(s)
	}
	consumed := false
	if name != "" || s != "" {
		w.pressed[scanCode(lParam)] = name
		mods := w.mods()
		key := platform.KeyEvent{
			Down: true, Key: name, Text: s, Mods: mods, Repeat: lParam&kfRepeat != 0, Time: at,
			TextInputCandidate: s != "" && mods&(platform.ModCtrl|platform.ModAlt|platform.ModCmd) == 0,
		}
		w.p.enterUI()
		consumed = w.h.Key(key)
		if !consumed && !w.closed && key.TextInputCandidate {
			if platform.MeasureInputTime {
				platform.NoteInputTime(w.h, at)
			}
			w.h.Text(s)
			if platform.MeasureInputTime {
				platform.NoteInputTime(w.h, time.Time{})
			}
		}
		w.p.leaveUI()
	}
	if !sys || consumed || w.closed {
		return 0
	}
	// Give an unhandled system key and its saved characters their normal
	// processing, including Alt+F4, Alt+Space and menu-bar shortcuts.
	r := w.def(m, wParam, lParam)
	for _, c := range sysChars {
		if w.closed {
			break
		}
		w.handle(wmSysChar, c.wParam, c.lParam)
	}
	return r
}

// altKey recognizes a single press-release in a window without an HMENU.
// SC_KEYMENU alone is ambiguous: an unconsumed F10 can also generate it.
func (w *window) altKey(m uint32, wParam, lParam uintptr, down, sys, right bool, at time.Time) uintptr {
	var tap bool
	if !down {
		tap = w.altTap && w.mods() == 0
		w.altTap = false
	} else if lParam&kfRepeat == 0 {
		other := uint32(vkRMenu)
		if right {
			other = vkLMenu
		}
		w.altTap = w.menu == 0 && !w.altGr && !keyDown(other) && w.mods()&^platform.ModAlt == 0 &&
			len(w.pressed) == 0 && w.buttons == 0
	}

	var result uintptr
	if sys {
		result = w.def(m, wParam, lParam)
	}
	if tap && w.menu == 0 && !w.closed {
		w.p.enterUI()
		w.h.Key(platform.KeyEvent{Down: true, Key: "alt", Time: at})
		w.p.leaveUI()
	}
	return result
}

func (w *window) keyUp(m uint32, vk uint32, wParam, lParam uintptr, at time.Time) uintptr {
	sc := scanCode(lParam)
	name := keyName(vk, vkToChar)
	if name == "" {
		name = w.pressed[sc] // e.g. named from its text
	}
	delete(w.pressed, sc)
	if name != "" {
		w.p.enterUI()
		w.h.Key(platform.KeyEvent{Down: false, Key: name, Mods: w.mods(), Time: at})
		w.p.leaveUI()
	}
	if m == wmSysKeyUp && !w.closed {
		return w.def(m, wParam, lParam)
	}
	return 0
}

// ---- platform.Window ----

// Target implements platform.Window.
func (w *window) Target() platform.SurfaceTarget {
	if w.closed {
		return platform.SurfaceTarget{}
	}
	return platform.SurfaceTarget{Kind: platform.SurfaceWin32, Win32Instance: w.p.instance, Win32Window: w.hwnd}
}

// Size implements platform.Window. A minimized window keeps its last size.
func (w *window) Size() (width, height, scale float32) {
	s := w.logicalSize()
	return s[0], s[1], s[2]
}

// BufferSize implements platform.BufferSizer with the window's authoritative
// physical client pixel dimensions. A minimized window keeps its last size.
func (w *window) BufferSize() (width, height int) {
	return int(w.width), int(w.height)
}

// SetTitle implements platform.Window.
func (w *window) SetTitle(title string) {
	if !w.closed {
		call(procSetWindowTextW, w.hwnd, uintptr(unsafe.Pointer(utf16Ptr(title))))
	}
}

// RequestFrame implements platform.Window.
func (w *window) RequestFrame() {
	if w.closed || (w.panel != nil && w.hidden) {
		return
	}
	w.frameRequested = true
	w.p.armFrameAt(w.nextFrame)
}

// SetCursor implements platform.Window.
func (w *window) SetCursor(c platform.Cursor) {
	if w.closed || c == w.cursor {
		return
	}
	w.cursor = c
	if w.hover {
		call(procSetCursor, w.p.cursor(c))
	}
}

// SetKeyCapture implements platform.Window: every key the system lets
// through already reaches Handler.Key first.
func (w *window) SetKeyCapture(bool) {}

// Activate implements platform.Window. Windows lets a process take the
// foreground only in some cases (it has the last input, or the
// foreground process allows it); otherwise the taskbar button flashes.
// Hide completes at once, so there is no pending Hide to cancel.
func (w *window) Activate() {
	if w.panel != nil {
		w.panel.ShowAtTray(nil)
		return
	}
	w.showWindow(true)
}

// ShowWithoutActivating implements platform.NonActivatingShowWindow.
func (w *window) ShowWithoutActivating() {
	if w.panel != nil {
		return
	}
	w.showWindow(false)
}

func (w *window) showWindow(activate bool) {
	if w.closed {
		return
	}
	allowActivate := activate && !w.modalBlocked
	if w.parent != nil && allowActivate {
		w.restoreMinimizedOwners()
		if w.closed {
			return
		}
	}
	wasHidden := w.hidden
	firstShow := wasHidden && w.savedPlacement == ""
	prevPhase := w.geomPhase
	if firstShow {
		w.geomPhase = win32BeginFirstShowPhase(prevPhase)
	}
	restorePhase := func() {
		if firstShow {
			w.geomPhase = win32RestoreFirstShowPhase(w.geomPhase, prevPhase)
		}
	}
	showAborted := func() bool {
		return w.closed || w.hidden || (firstShow && w.savedPlacement != "")
	}
	if wasHidden {
		w.hidden = false
		if firstShow {
			w.applyRestorePlacementBeforeShow(w.pendingPlacement, w.pendingPlacement == "" && w.parent == nil)
			if showAborted() {
				restorePhase()
				return
			}
		}
		if allowActivate {
			call(procShowWindow, w.hwnd, swShow)
		} else {
			call(procShowWindow, w.hwnd, win32NonActivatingShowCmd(call(procIsIconic, w.hwnd) != 0))
			if blocker := w.p.higherPriorityModalBlockerFor(w); blocker != nil && blocker.hwnd != 0 && !w.closed && !w.hidden {
				call(procSetWindowPos, w.hwnd, blocker.hwnd, 0, 0, 0, 0, swpNoMove|swpNoSize|swpNoActivate)
			}
		}
		if showAborted() {
			restorePhase()
			return
		}
	}
	if allowActivate {
		if call(procIsIconic, w.hwnd) != 0 {
			call(procShowWindow, w.hwnd, swRestore)
			if w.geomPhase.isFullScreen() && !w.closed && !w.hidden {
				w.syncFullScreenBounds()
			}
			if showAborted() {
				restorePhase()
				return
			}
		}
		call(procSetForegroundWindow, w.hwnd)
	}
	restorePhase()
	if showAborted() {
		return
	}
	if wasHidden {
		if firstShow {
			w.pendingPlacement = ""
		}
		w.refreshPlacement()
		w.reportSize()
		if w.closed || w.hidden {
			return
		}
		func() {
			w.p.enterUI()
			defer w.p.leaveUI()
			w.h.VisibilityChanged(true)
		}()
	}
	if !w.closed && !w.hidden && w.hasPendingInitialState() && w.canApplyPendingInitialStateNow() {
		if allowActivate && call(procIsIconic, w.hwnd) == 0 &&
			(w.geomPhase == win32PhasePendingFullScreen || (w.canMaximize() && !w.inSizeMove)) {
			w.applyPendingInitialState()
			if !w.closed && !w.hidden {
				w.refreshPlacement()
			}
		} else if !allowActivate && w.geomPhase == win32PhasePendingFullScreen {
			w.applyPendingInitialStateIfSafe()
		}
	}
}

// Hide implements platform.Window. Frames are still delivered.
func (w *window) Hide() {
	if w.panel != nil {
		w.panel.HidePanel()
		return
	}
	if w.closed || w.hidden {
		return
	}
	initializing := w.geomPhase.isInitializing()
	if w.geomPhase.isPending() {
		w.geomPhase = win32PhaseIdle
	}
	firstPanic := w.cancelAllPointersRecover(false)
	if !w.closed && !w.hidden {
		firstPanic = win32MergePanic(firstPanic, win32CallRecover(w.leaveExternalDrag))
	}
	if !w.closed && !w.hidden && w.geomPhase.isFullScreen() {
		firstPanic = win32MergePanic(firstPanic, win32CallRecover(func() {
			w.exitFullScreen(false)
		}))
	}
	if !w.closed && !w.hidden {
		if !initializing {
			w.refreshPlacement()
		}
		w.restoreOwnerFocusBeforeHide(w.parent)
	}
	if !w.closed && !w.hidden {
		call(procShowWindow, w.hwnd, swHide)
	}
	if !w.closed && !w.hidden {
		w.hidden = true
		w.clearAccessibilityAnnouncements()
		if initializing && w.geomPhase.isInitializing() {
			w.geomPhase = win32PhaseIdle
		}
		firstPanic = win32MergePanic(firstPanic, w.cancelAllPointersRecover(false))
		if !w.closed && w.hidden {
			firstPanic = win32MergePanic(firstPanic, win32CallRecover(func() {
				w.p.enterUI()
				defer w.p.leaveUI()
				w.h.VisibilityChanged(false)
			}))
		}
	}
	if firstPanic != nil {
		panic(firstPanic)
	}
}

// retire removes the window from dispatch, returning the first recovered panic
// from terminal pointer or drag-leave callbacks so resource teardown always
// runs to completion.
func (w *window) retire() any {
	p := w.p
	w.refreshPlacement()
	w.reportedState = w.currentState()
	w.closed = true
	w.ncCapture = false
	firstPanic := w.cancelAllPointersRecover(true)
	firstPanic = win32MergePanic(firstPanic, win32CallRecover(func() {
		w.leaveExternalDragOnClose()
	}))
	if w.geomPhase.fullScreenStyleActive() && w.menu != 0 {
		call(procDestroyMenu, w.menu)
		w.menu = 0
	}
	p.cancelShareForWindow(w.hwnd)
	w.closeAccessibility()
	w.revokeDropTarget()
	if w.panel != nil {
		w.panel.detachOwner()
	}
	w.destroyDirectManipulation()
	w.releaseIME()
	w.closeWebHosts()
	w.clearWindowIcons()
	if !w.destroyed && w.hwnd != 0 {
		// Retain pendingDestroyWindow lookup while h.Closed() runs so a synchronous
		// external DestroyWindow still reaches completeNCDestroy on WM_NCDESTROY;
		// destroyPending remains false until Close() reaches the safepoint tail.
		p.trackPendingDestroy(w)
	}
	delete(p.windows, w.hwnd)
	p.order = slices.DeleteFunc(p.order, func(o *window) bool { return o == w })
	return firstPanic
}

// Close implements platform.Window. The window is hidden and retired,
// Handler.Closed runs (releasing any GPU surface), and only then the
// window is destroyed (once any DeferredDestroy holds are released).
func (w *window) Close() {
	if w.closed {
		return
	}
	if w.p.menuWindow == w {
		call(procEndMenu)
	}
	parent := w.parent
	firstPanic := w.retire()
	w.restoreOwnerFocusBeforeHide(parent)
	call(procShowWindow, w.hwnd, swHide)
	firstPanic = win32MergePanic(firstPanic, win32CallRecover(func() {
		w.p.enterUI()
		defer w.p.leaveUI()
		w.h.Closed()
	}))
	if w.p.dialog != 0 && w.p.dialogOwner == w.hwnd {
		w.p.dialog.closeDialog()
	}
	w.destroyPending = true
	if !w.destroyed {
		w.p.trackPendingDestroy(w)
		w.p.scheduleDestroyFlush()
	}
	if firstPanic != nil {
		panic(firstPanic)
	}
}

// HoldDestroy implements platform.DeferredDestroy. Must be called on the UI
// thread; the returned release function may be called from any goroutine.
func (w *window) HoldDestroy() func() {
	if w.destroyed || w.p.shuttingDown || w.p.renderAbandoned.Load() {
		return nil
	}
	w.destroyHolds.Add(1)
	w.p.activeDestroyHolds.Add(1)
	var once sync.Once
	return func() {
		once.Do(func() {
			w.p.activeDestroyHolds.Add(-1)
			if w.destroyHolds.Add(-1) == 0 {
				w.p.scheduleDestroyFlush()
			}
		})
	}
}

var destroyWindowFn = func(hwnd uintptr) bool {
	if hwnd == 0 {
		return true
	}
	return call(procDestroyWindow, hwnd) != 0
}

func (w *window) completeNCDestroy(hwnd uintptr) {
	if w == nil || w.p == nil {
		return
	}
	w.destroyed = true
	w.p.markUIADisconnectsHWNDDead(hwnd)
	w.detachTreeOnClose()
	w.p.untrackPendingDestroy(w)
	delete(w.p.windows, hwnd)
	w.p.order = slices.DeleteFunc(w.p.order, func(o *window) bool { return o == w })
	if w.hwnd == hwnd {
		w.hwnd = 0
	}
}

const maxDestroyWindowRetries = 8

func (w *window) canDestroyNow() bool {
	return w != nil && w.p != nil && !w.destroyed && !w.destroying && w.destroyPending &&
		w.p.menuWindow != w && w.destroyHolds.Load() == 0 && !w.hasClosingChildPendingDestroy()
}

func (w *window) finishDestroy() bool {
	if !w.canDestroyNow() {
		return false
	}
	p := w.p
	if p.isDead() || !p.onUIThread() {
		return false
	}
	if p.renderAbandoned.Load() || (p.shuttingDown && p.activeDestroyHolds.Load() > 0) {
		w.destroyed = true
		w.detachTreeOnClose()
		p.untrackPendingDestroy(w)
		delete(p.windows, w.hwnd)
		p.order = slices.DeleteFunc(p.order, func(o *window) bool { return o == w })
		return false
	}
	hwnd := w.hwnd
	w.destroying = true
	p.drainUIADisconnectQueueForDestroy()
	if w.destroyed || w.hwnd != hwnd {
		w.destroying = false
		return false
	}
	ok := destroyWindowFn(hwnd)
	w.destroying = false
	if !ok && !w.destroyed {
		w.destroyFailures++
		if w.destroyFailures >= maxDestroyWindowRetries {
			log.Printf("win32: DestroyWindow(%#x) failed %d times; abandoning pending destroy", hwnd, w.destroyFailures)
			w.completeNCDestroy(hwnd)
			return false
		}
		p.trackPendingDestroy(w)
		return true
	}
	w.completeNCDestroy(hwnd)
	return false
}

// Occluded implements platform.Occlusion: the window is minimized or
// cloaked (on another virtual desktop). Restoring and uncloaking request
// a frame.
func (w *window) Occluded() bool {
	return !w.closed && (call(procIsIconic, w.hwnd) != 0 || cloaked(w.hwnd))
}

// VisibleRect implements platform.VisibleArea with the work area (without
// the taskbar) of the window's monitor.
func (w *window) VisibleRect() (x, y, width, height float32, ok bool) {
	if w.closed {
		return 0, 0, 0, 0, false
	}
	mon := call(procMonitorFromWindow, w.hwnd, monitorNearest)
	mi := monitorInfo{}
	mi.size = uint32(unsafe.Sizeof(mi))
	if mon == 0 || call(procGetMonitorInfoW, mon, uintptr(unsafe.Pointer(&mi))) == 0 {
		return 0, 0, 0, 0, false
	}
	var origin point
	if call(procClientToScreen, w.hwnd, uintptr(unsafe.Pointer(&origin))) == 0 {
		return 0, 0, 0, 0, false
	}
	x, y, width, height = visibleRect(origin, w.width, w.height, mi.work, w.scale())
	return x, y, width, height, true
}

var (
	_ platform.BufferSizer     = (*window)(nil)
	_ platform.Occlusion       = (*window)(nil)
	_ platform.VisibleArea     = (*window)(nil)
	_ platform.DeferredDestroy = (*window)(nil)
)
