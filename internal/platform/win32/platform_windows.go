//go:build windows

package win32

import (
	"errors"
	"fmt"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// active is the platform whose Run is in progress. The window procedures,
// shared by every window, find their windows through it.
var active atomic.Pointer[plat]

var (
	classWindow = windows.StringToUTF16Ptr("AmbiWindow")
	classHelper = windows.StringToUTF16Ptr("AmbiHelper")

	// The callbacks are created once: the Go runtime never frees them.
	registerOnce  sync.Once
	registerError error
	winEventCB    uintptr
)

// registerClasses registers the window classes of the process. Neither
// class has CS_HREDRAW/CS_VREDRAW (no full repaint while resizing),
// CS_DBLCLKS (clicks are counted by the platform) or a background brush.
func registerClasses(instance uintptr) error {
	registerOnce.Do(func() {
		winEventCB = syscall.NewCallback(winEventProc)
		for _, c := range []struct {
			name *uint16
			proc uintptr
		}{
			{classWindow, syscall.NewCallback(wndProc)},
			{classHelper, syscall.NewCallback(helperProc)},
		} {
			wc := wndClassEx{wndProc: c.proc, instance: instance, className: c.name}
			wc.size = uint32(unsafe.Sizeof(wc))
			if r, _, err := procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc))); r == 0 {
				registerError = fmt.Errorf("win32: RegisterClassExW: %w", err)
				return
			}
		}
	})
	return registerError
}

type win32FFIState struct {
	guard      *platform.FFIGuard
	helperHWND atomic.Uintptr
	state      atomic.Uint32 // 0=idle, 1=requested, 2=handled
}

type plat struct {
	instance uintptr
	thread   atomic.Uint32 // the UI thread, set by Run
	running  bool
	quit     atomic.Bool
	ffi      win32FFIState

	mu                 sync.Mutex
	helper             uintptr // written on the UI thread under mu
	queue              []func()
	wakePending        bool // a wmAmbiPost is queued or one retry is scheduled
	dead               bool
	shuttingDown       bool
	shutdownHook       func()
	dispatchDepth      int
	renderAbandoned    atomic.Bool
	activeDestroyHolds atomic.Int32
	qpcFreq            uint64
	frameTick          time.Time           // when the frame clock posted the last tick
	frameInterval      time.Duration       // DWM composition refresh period (ADR-021 §2.5)
	dwmActive          bool                // whether the latest frameClock tick observed valid DWM timing
	timerTick          bool                // DwmFlush did not wait, even if timing data was valid
	monitorRefresh     monitorRefreshCache // UI thread
	uiMonInfo          monitorInfoExW
	uiDevMode          [devModeWSize]byte
	clockDWM           dwmTimingQuery
	clockMonInfo       monitorInfoExW
	clockDevMode       [devModeWSize]byte

	windows         map[uintptr]*window
	order           []*window
	pendingDestroys []*window
	creating        *window // bound to the first message of the window being created

	frameAlarm
	axFlushPosted bool        // wmAmbiAX is queued on the helper window
	axFlushing    bool        // flushAccessibility is running on the UI thread
	postAX        func() bool // optional test seam for posting wmAmbiAX
	uia           uiaPlatformState
	uiBusy        int // Handler, ready, posted callback, or ShowWindow is running
	frameStop     chan struct{}
	iterations    uint64 // messages Run dispatched (tests check the idle loop)

	cursors              [platform.CursorGrabbing + 1]uintptr
	appHandler           platform.AppHandler
	identity             platform.AppIdentity
	watch                func()
	watchPrefs           func()
	watchLocale          func() // WatchLocale
	watchDisplays        func()
	displayRefreshQueued bool
	winEventHook         uintptr
	terminated           bool

	hasLastPref      bool
	lastPrefSnap     platform.SystemPreferencesSnapshot
	hasLastHCPalette bool
	lastHCPalette    platform.SystemHighContrastColors
	prefsWatch       atomic.Pointer[prefsRegistryWatch]
	scrollbarWatch   atomic.Pointer[scrollbarRegistryWatch]
	scrollbarValue   platform.ScrollbarPreference // published on the UI thread
	scrollbarChanged func()

	dialogRequest   func(quitting bool) (report func(), owner *window) // the file dialog to show (wmAmbiDialog)
	dialogBusy      bool                                               // a file dialog is requested or shown
	dialogGen       uint64                                             // generation of the last accepted request
	dialog          comObject                                          // the file dialog being shown
	dialogOwner     uintptr                                            // owner HWND while dialog is shown
	comReady        bool                                               // COM is initialized on the UI thread
	comUninitialize bool                                               // STA apartment owned by this platform
	coUninitialize  bool                                               // shutdown balances CoInitializeEx fallback
	oleReady        bool                                               // OLE is initialized on the UI thread
	oleUninitialize bool                                               // shutdown balances OleInitialize

	shellExecHook func(hwnd uintptr, target string) error // test seam for Launcher

	shareSessions        map[uintptr]*winShareSession // Window.Share session per HWND (UI thread)
	pendingShareReleases map[*winShareSession]struct{}
	shareGen             uint64 // generation of the latest share session

	webView webViewState

	menus      *menuDefinition
	menuWindow *window // owner inside the native menu loop

	trays          []*tray
	nextTrayID     uint32
	taskbarCreated uint32 // the registered "TaskbarCreated" message
	menuTray       *tray  // the tray whose menu is shown

	clip   clipboardState
	notify winNotifyState
}

// New returns the Windows platform. It makes the process per-monitor DPI
// aware (V2), so it must run before any window of the process exists; a
// process whose manifest declares DPI awareness keeps that.
func New() (platform.Platform, error) {
	if err := findProcs(requiredProcs); err != nil {
		return nil, err
	}
	if err := findProcs(clipboardProcs); err != nil {
		return nil, err
	}
	call(procSetProcessDpiAwarenessContext, dpiAwarenessPerMonitorV2)
	var freq int64
	call(procQueryPerformanceFrequency, uintptr(unsafe.Pointer(&freq)))
	var qpcFreq uint64
	if freq > 0 {
		qpcFreq = uint64(freq)
	}
	var initBuf dwmTimingQuery
	initialInterval := frameInterval
	if d, ok := queryDWMRefreshInterval(&initBuf, qpcFreq); ok {
		initialInterval = d
	} else if d, ok := queryMonitorRefreshInterval(0, new(monitorInfoExW), new([devModeWSize]byte)); ok {
		initialInterval = d
	}
	p := &plat{
		instance:      call(procGetModuleHandleW, 0),
		windows:       make(map[uintptr]*window),
		qpcFreq:       qpcFreq,
		frameInterval: initialInterval,
	}
	p.monitorRefresh.query = func(hmon uintptr) (time.Duration, bool) {
		return queryMonitorRefreshIntervalForHMON(hmon, &p.uiMonInfo, &p.uiDevMode)
	}
	return p, nil
}

// SetShutdownHook registers a callback run once after the message loop stops
// and before platform shutdown destroys remaining OS resources and clears COM.
func (p *plat) SetShutdownHook(fn func()) {
	p.shutdownHook = fn
}

// Run implements platform.Platform.
func (p *plat) Run(ready func()) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if p.running || p.isDead() {
		return errors.New("win32: Run called more than once")
	}
	if err := registerClasses(p.instance); err != nil {
		return err
	}
	if !active.CompareAndSwap(nil, p) {
		return errors.New("win32: another platform is running")
	}
	tid := windows.GetCurrentThreadId()
	p.setThread(tid)
	p.running = true
	g := platform.NewFFIGuard(p.abortFromFFI)
	p.ffi.guard = g
	p.ffi.state.Store(0)
	p.ffi.helperHWND.Store(0)
	platform.BeginActiveFFIGuard(g)
	normalExit := false
	defer func() {
		p.running = false
		if g.Tripped() {
			p.minimalTeardownOnFatal()
			g.RethrowIfFatal()
			return
		}
		if !normalExit {
			platform.EndActiveFFIGuard(g)
			g.DisarmWatchdog()
			p.minimalTeardownOnFatal()
			if g.Tripped() {
				g.RethrowIfFatal()
			}
			return
		}
		platform.EndActiveFFIGuard(g)
		g.DisarmWatchdog()
		if g.Tripped() {
			g.RethrowIfFatal()
		}
	}()
	// A hidden top-level window rather than a message-only one: those get
	// no broadcasts (WM_SETTINGCHANGE, WM_QUERYENDSESSION, WM_ENDSESSION).
	helper, _, err := procCreateWindowExW.Call(wsExToolWindow, uintptr(unsafe.Pointer(classHelper)), 0,
		wsPopup, 0, 0, 0, 0, 0, 0, p.instance, 0)
	if helper == 0 {
		p.shutdown()
		if !g.Tripped() {
			normalExit = true
		}
		return fmt.Errorf("win32: CreateWindowExW: %w", err)
	}
	p.frameWant, p.frameStop = make(chan struct{}, 1), make(chan struct{})
	go p.frameClock(p.frameWant, p.frameStop)
	p.winEventHook = call(procSetWinEventHook, eventObjectCloaked, eventObjectUncloaked, 0, winEventCB,
		uintptr(windows.GetCurrentProcessId()), uintptr(tid), winEventOutOfContext)
	p.ffi.helperHWND.Store(helper)
	p.mu.Lock()
	p.helper = helper
	if len(p.queue) > 0 {
		p.wakeLocked()
	}
	p.mu.Unlock()
	if ready != nil {
		p.enterUI()
		ready()
		p.leaveUI()
		if !g.Tripped() {
			p.flushPendingDestroys()
		}
	}
	var m msg
	for !p.quit.Load() && !g.Tripped() {
		if r := int32(call(procGetMessageW, uintptr(unsafe.Pointer(&m)), 0, 0, 0)); r <= 0 {
			break // WM_QUIT (from Quit, or the system) or an error
		}
		p.iterations++
		call(procTranslateMessage, uintptr(unsafe.Pointer(&m)))
		p.dispatchDepth++
		call(procDispatchMessageW, uintptr(unsafe.Pointer(&m)))
		p.dispatchDepth--
		if g.Tripped() {
			break
		}
		p.flushPendingDestroys()
	}
	if g.Tripped() {
		return nil
	}
	p.running = false
	if hook := p.shutdownHook; hook != nil {
		p.shutdownHook = nil
		hook()
		if g.Tripped() {
			return nil
		}
	}
	p.shutdown()
	if g.Tripped() {
		return nil
	}
	normalExit = true
	return nil
}

func (p *plat) ffiTripped() bool {
	return p != nil && p.ffi.guard != nil && p.ffi.guard.Tripped()
}

const maxAbortWakeRetries = 3

func (p *plat) abortFromFFI() {
	p.ffi.state.CompareAndSwap(0, 1)
	p.quit.Store(true)
	if p.onUIThread() {
		p.handleFatalAbortOnUI()
		return
	}
	h := p.ffi.helperHWND.Load()
	if h == 0 {
		return
	}
	// Bypass wakePending and p.mu so a stalled UI thread or a panic
	// holding p.mu cannot suppress the abort wakeup. Retry boundedly in
	// case the posted message queue is transiently full.
	for range maxAbortWakeRetries {
		if postWakeMessage(h, wmAmbiPost, 0, 0) {
			return
		}
	}
}

func (p *plat) handleFatalAbortOnUI() {
	if !p.ffi.state.CompareAndSwap(1, 2) {
		return
	}
	if p.dialog != 0 {
		p.dialog.closeDialog()
	}
	call(procEndMenu)
	call(procPostQuitMessage, 1)
}

func (p *plat) minimalTeardownOnFatal() {
	p.running = false
	p.shuttingDown = true
	p.mu.Lock()
	alreadyDead := p.dead
	p.dead = true
	p.queue = nil
	p.mu.Unlock()
	if !alreadyDead && p.frameStop != nil {
		close(p.frameStop)
		p.frameStop = nil
	}
	p.ffi.helperHWND.Store(0)
	p.setThread(0)
	active.CompareAndSwap(p, nil)
}

var _ platform.ShutdownSafety = (*plat)(nil)
var _ platform.ShutdownCoordinator = (*plat)(nil)

// MarkRenderThreadAbandoned implements platform.ShutdownSafety.
func (p *plat) MarkRenderThreadAbandoned() {
	p.renderAbandoned.Store(true)
}

func (p *plat) setThread(tid uint32) {
	p.thread.Store(tid)
}

func (p *plat) onUIThread() bool {
	tid := p.thread.Load()
	return tid != 0 && windows.GetCurrentThreadId() == tid
}

func (p *plat) scheduleDestroyFlush() {
	if p == nil {
		return
	}
	p.mu.Lock()
	if !p.dead {
		p.wakeLocked()
	}
	p.mu.Unlock()
}

// FlushPendingDestroys destroys any retired windows whose DeferredDestroy holds
// have been released. Inside an active DispatchMessageW or ready callback, it
// schedules a wake so destruction happens at the next top-level safepoint.
func (p *plat) FlushPendingDestroys() {
	if p == nil || p.isDead() || !p.onUIThread() {
		return
	}
	if p.running && (p.dispatchDepth > 0 || p.uiBusy > 0) {
		p.scheduleDestroyFlush()
		return
	}
	p.flushPendingDestroys()
}

func (p *plat) trackPendingDestroy(w *window) {
	if w == nil || w.destroyed || slices.Contains(p.pendingDestroys, w) {
		return
	}
	p.pendingDestroys = append(p.pendingDestroys, w)
}

func (p *plat) untrackPendingDestroy(w *window) {
	if w == nil || len(p.pendingDestroys) == 0 {
		return
	}
	p.pendingDestroys = slices.DeleteFunc(p.pendingDestroys, func(o *window) bool { return o == w })
}

func (p *plat) pendingDestroyWindow(hwnd uintptr) *window {
	if p == nil || hwnd == 0 {
		return nil
	}
	for _, w := range p.pendingDestroys {
		if w != nil && w.hwnd == hwnd {
			return w
		}
	}
	return nil
}

func (p *plat) flushPendingDestroys() {
	if p == nil || len(p.pendingDestroys) == 0 || p.isDead() || !p.onUIThread() {
		return
	}
	attempted := make(map[*window]struct{}, len(p.pendingDestroys))
	var retry bool
	for {
		progressed := false
		for _, w := range slices.Clone(p.pendingDestroys) {
			if p.ffiTripped() {
				return
			}
			if !w.canDestroyNow() {
				continue
			}
			if _, seen := attempted[w]; seen {
				continue
			}
			attempted[w] = struct{}{}
			progressed = true
			if w.finishDestroy() {
				retry = true
			}
			if p.ffiTripped() {
				return
			}
		}
		if !progressed {
			break
		}
	}
	if retry && p.running && !p.shuttingDown {
		p.scheduleDestroyFlush()
	}
}

// shutdown closes the remaining windows (each calls Handler.Closed before
// its window is destroyed) and trays (whose icons would otherwise stay in
// the notification area until the pointer passes over them), flushes any
// retired windows whose DeferredDestroy holds already cleared, drops later
// posts, stops the frame clock and empties the thread's message queue, so
// a later Run on this thread does not see this one's WM_QUIT.
func (p *plat) shutdown() {
	if p.ffiTripped() {
		p.minimalTeardownOnFatal()
		return
	}
	p.running = false
	p.shuttingDown = true
	p.stopPrefsWatch()
	if p.ffiTripped() {
		p.minimalTeardownOnFatal()
		return
	}
	p.stopScrollbarWatch()
	if p.ffiTripped() {
		p.minimalTeardownOnFatal()
		return
	}
	p.stopWebViews()
	if p.ffiTripped() {
		p.minimalTeardownOnFatal()
		return
	}
	p.stopNotifications()
	if p.ffiTripped() {
		p.minimalTeardownOnFatal()
		return
	}
	p.cleanupShareSessions()
	if p.ffiTripped() {
		p.minimalTeardownOnFatal()
		return
	}
	for len(p.order) > 0 {
		progressed := false
		for _, w := range postOrderWin32Windows(p.order) {
			if w != nil && !w.closed {
				progressed = true
				w.Close()
				if p.ffiTripped() {
					p.minimalTeardownOnFatal()
					return
				}
			}
		}
		if !progressed {
			break
		}
	}
	for _, t := range slices.Clone(p.trays) {
		if t != nil {
			t.Close()
			if p.ffiTripped() {
				p.minimalTeardownOnFatal()
				return
			}
		}
	}
	for range maxDestroyWindowRetries {
		if len(p.pendingDestroys) == 0 {
			break
		}
		p.flushPendingDestroys()
		if p.ffiTripped() {
			p.minimalTeardownOnFatal()
			return
		}
		if len(p.pendingDestroys) == 0 {
			break
		}
		ready := false
		for _, w := range p.pendingDestroys {
			if w.canDestroyNow() {
				ready = true
				break
			}
		}
		if !ready {
			break
		}
	}
	p.cleanupShareSessions()
	if p.ffiTripped() {
		p.minimalTeardownOnFatal()
		return
	}
	p.WatchDisplays(nil)
	if p.ffiTripped() {
		p.minimalTeardownOnFatal()
		return
	}
	p.mu.Lock()
	p.dead = true
	p.ffi.helperHWND.Store(0)
	q := p.queue
	p.queue = nil
	helper := p.helper
	p.mu.Unlock()
	clear(q)
	if p.frameStop != nil {
		close(p.frameStop)
		p.frameStop = nil
	}
	if p.winEventHook != 0 {
		call(procUnhookWinEvent, p.winEventHook)
	}
	if helper != 0 && !p.renderAbandoned.Load() && p.activeDestroyHolds.Load() == 0 {
		p.flushClipboard()
		if p.ffiTripped() {
			p.minimalTeardownOnFatal()
			return
		}
		call(procDestroyWindow, helper)
		if p.ffiTripped() {
			p.minimalTeardownOnFatal()
			return
		}
	}
	p.releaseWebEnvironment()
	if p.ffiTripped() {
		p.minimalTeardownOnFatal()
		return
	}
	var m msg
	for range 10000 {
		if !peekMessage(&m, 0, 0, 0, pmRemove) {
			break
		}
	}
	p.shutdownUIA()
	if p.oleUninitialize {
		call(procOleUninitialize)
	} else if p.coUninitialize {
		call(procCoUninitialize)
	}
	p.setThread(0)
	active.CompareAndSwap(p, nil)
}

func (p *plat) isDead() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.dead
}

var postWakeMessage = postMessage

// wakeLocked posts one wake message to the helper window; p.mu must be
// held, so the helper is not destroyed meanwhile.
func (p *plat) wakeLocked() {
	if p.wakePending || p.helper == 0 {
		return
	}
	p.wakePending = true
	if !postWakeMessage(p.helper, wmAmbiPost, 0, 0) {
		// A full message queue can reject the last Post (or Quit). Keep
		// one retry alive without blocking the thread draining that queue.
		time.AfterFunc(frameInterval, p.retryWake)
	}
}

func (p *plat) retryWake() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.dead && p.wakePending {
		p.wakePending = false
		p.wakeLocked()
	}
}

// Post implements platform.Platform. Safe from any goroutine; functions
// posted after Run returned are dropped. The wake is a window message, so
// it also runs inside the system's modal loops (moving or resizing a
// window).
func (p *plat) Post(fn func()) {
	if fn == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.dead {
		return
	}
	p.queue = append(p.queue, fn)
	p.wakeLocked()
}

// Quit implements platform.Platform. Safe from any goroutine. The wake
// closes a file dialog or menu that is shown and posts WM_QUIT, which
// also ends a modal loop in progress.
func (p *plat) Quit() {
	p.quit.Store(true)
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.dead {
		p.wakeLocked()
	}
}

func (p *plat) enterUI() {
	if p == nil {
		return
	}
	p.uiBusy++
}

func (p *plat) leaveUI() {
	if p == nil {
		return
	}
	p.uiBusy--
	if p.uiBusy == 0 {
		p.maybeScheduleAccessibilityFlush()
	}
}

func (p *plat) runPosted() {
	p.mu.Lock()
	q := p.queue
	p.queue, p.wakePending = nil, false
	p.mu.Unlock()
	p.enterUI()
	for _, fn := range q {
		fn()
		if p.ffiTripped() {
			p.leaveUI()
			return
		}
	}
	p.leaveUI()
	if p.quit.Load() && !p.ffiTripped() {
		if p.dialog != 0 {
			p.dialog.closeDialog()
		}
		if p.menuTray != nil || p.menuWindow != nil {
			call(procEndMenu)
		}
		p.stopWebViews()
		call(procPostQuitMessage, 0)
	}
}

// terminate ends the application when the session ends: AppHandler.
// Terminate, which finishes the application's work, then Quit, as the
// system ends the process whatever the handler does.
func (p *plat) terminate() {
	if p.terminated {
		return
	}
	p.terminated = true
	if p.appHandler != nil {
		p.enterUI()
		p.appHandler.Terminate()
		p.leaveUI()
	}
	p.Quit()
}

// helperProc is the window procedure of the helper window, which receives
// the wake, frame, file dialog and tray messages, owns the clipboard and
// the tray icons and gets the broadcasts.
func helperProc(hwnd, m, wParam, lParam uintptr) (ret uintptr) {
	defer func() {
		if r := recover(); r != nil {
			platform.CatchActiveFFIPanic(r)
			ret = defWindowProc(hwnd, m, wParam, lParam)
		}
	}()
	p := active.Load()
	if platform.ActiveFFITripped() {
		if p != nil && (m == wmAmbiPost || p.ffi.state.Load() == 1) {
			p.handleFatalAbortOnUI()
		}
		return defWindowProc(hwnd, m, wParam, lParam)
	}
	if p == nil || hwnd != p.helper {
		return defWindowProc(hwnd, m, wParam, lParam)
	}
	if m == uintptr(p.taskbarCreated) && m != 0 {
		p.taskbarRestarted()
		return 0
	}
	switch m {
	case wmAmbiPost:
		p.runPosted()
		return 0
	case wmAmbiFrame:
		p.deliverFrames()
		return 0
	case wmAmbiDialog:
		p.runDialog()
		return 0
	case wmAmbiTray:
		p.trayEvent(wParam, lParam)
		return 0
	case wmAmbiAX:
		p.axFlushPosted = false
		p.flushAccessibility()
		return 0
	case wmDPIChanged:
		p.monitorRefresh.invalidate()
		p.syncTrays()
		p.notifyPrefsChanged()
		return 0
	case wmSysColorChange, wmThemeChanged, wmDwmColorizationColorChanged:
		p.notifyPrefsChanged()
		return 0
	case wmDisplayChange:
		p.monitorRefresh.invalidate()
		for _, w := range slices.Clone(p.order) {
			w.syncFullScreenBounds()
		}
		p.queueDisplayTopologyChange()
		return 0
	case wmDeviceChange:
		if wParam == dbtDevnodesChanged {
			p.queueDisplayTopologyChange()
		}
		return 0
	case wmSettingChange:
		if wParam == spiSetWorkArea {
			p.queueDisplayTopologyChange()
		}
		if wParam == spiSetClientAreaAnimation && p.watch != nil {
			p.enterUI()
			p.watch()
			p.leaveUI()
		}
		if lParam != 0 {
			switch windows.UTF16PtrToString((*uint16)(addrPointer(lParam))) {
			case "ImmersiveColorSet":
				p.enterUI()
				p.appearanceChanged()
				p.leaveUI()
			case "intl":
				if p.watchLocale != nil {
					p.enterUI()
					p.watchLocale()
					p.leaveUI()
				}
			}
		}
		p.notifyPrefsChanged()
		return 0
	case wmQueryEndSession:
		// AppHandler.QuitRequested is for the user's quit requests; the
		// application is not asked on logout or shutdown (ui.OnQuitRequest).
		return 1
	case wmEndSession:
		if wParam != 0 {
			p.terminate()
		}
		return 0
	case wmRenderFormat:
		p.renderClipboardFormat(uint32(wParam))
		return 0
	case wmRenderAllFormats:
		p.flushClipboard()
		return 0
	case wmDestroyClipboard:
		if !p.clip.republishing {
			p.clip.drop()
		}
		return 0
	}
	return defWindowProc(hwnd, m, wParam, lParam)
}

// ---- Frames ----

// A new DirectManipulation interaction needs an initial pump tick.
func (p *plat) armFrame() {
	p.armFrameAt(time.Time{})
}

func (p *plat) armFrameAt(due time.Time) {
	p.mu.Lock()
	p.frameAlarm.arm(due)
	p.mu.Unlock()
}

// deliverFrames runs on a frame tick. A tick follows a composition (or the
// fallback timer), so the frames it delivers are expected on screen about
// one frameInterval later (D1085).
func (p *plat) deliverFrames() {
	p.mu.Lock()
	p.frameArmed = false
	tick := p.frameTick
	interval := p.frameInterval
	dwmActive := p.dwmActive
	timer := p.timerTick
	p.mu.Unlock()
	if interval <= 0 {
		interval = frameInterval
	}
	order := slices.Clone(p.order)
	for _, w := range order {
		if p.ffiTripped() {
			return
		}
		if !timer || !tick.Before(w.nextFrame) {
			w.pumpDirectManipulation()
			if p.ffiTripped() {
				return
			}
		}
	}
	for _, w := range order {
		if p.ffiTripped() {
			return
		}
		if w.closed || (!w.frameRequested && !w.dm.state.pumping) {
			continue
		}
		hmon := call(procMonitorFromWindow, w.hwnd, monitorNearest)
		monInterval, monOK := p.monitorRefresh.interval(hmon)
		info, _ := windowFrameInfo(tick, interval, monInterval, monOK, dwmActive, w.lastFrameTarget, platform.MeasureFrameSignal)
		w.frameCadence.dispatch(tick, info, timer, w.dm.state.pumping, p.armFrameAt, w.deliverFrame)
		if p.ffiTripped() {
			return
		}
	}
}

// frameClock runs on its own goroutine: for each arming it waits for the
// next composition of the desktop window manager (DwmFlush) and posts a
// frame tick to the helper window. When DwmFlush does not wait (no
// composition pending, some remote sessions), it waits for the earliest
// requested window deadline. The global rate is only a fallback for
// monitors with unknown timing.
func (p *plat) frameClock(want <-chan struct{}, stop <-chan struct{}) {
	fallbackQuery := func() (time.Duration, bool) {
		return queryMonitorRefreshInterval(0, &p.clockMonInfo, &p.clockDevMode)
	}
	for {
		select {
		case <-stop:
			return
		case <-want:
		}
		dwmInterval, dwmOK := queryDWMRefreshInterval(&p.clockDWM, p.qpcFreq)
		waited := waitComposition()
		if waited {
			if postInterval, postOK := queryDWMRefreshInterval(&p.clockDWM, p.qpcFreq); postOK {
				dwmInterval, dwmOK = postInterval, true
			}
		}
		interval := resolveFrameClockInterval(dwmInterval, dwmOK, fallbackQuery)
		if !waited && !p.frameAlarm.wait(&p.mu, stop) {
			return
		}
		tick := time.Now()
		for !p.postFrame(tick, interval, dwmOK, !waited) {
			// The thread's message queue is full: try again shortly.
			select {
			case <-stop:
				return
			case <-time.After(interval):
			}
		}
	}
}

func queryDWMRefreshInterval(q *dwmTimingQuery, qpcFreq uint64) (time.Duration, bool) {
	if q == nil {
		return 0, false
	}
	initDWMTimingBuffer(&q.buf)
	if err := procDwmGetCompositionTimingInfo.Find(); err != nil {
		return 0, false
	}
	r, _, _ := syscall.SyscallN(procDwmGetCompositionTimingInfo.Addr(), 0, uintptr(unsafe.Pointer(&q.buf[0])))
	if r != 0 {
		return 0, false
	}
	return parseDWMTimingBuffer(&q.buf, qpcFreq)
}

func queryMonitorRefreshInterval(hwnd uintptr, mi *monitorInfoExW, dm *[devModeWSize]byte) (time.Duration, bool) {
	var hmon uintptr
	if hwnd != 0 {
		hmon = call(procMonitorFromWindow, hwnd, monitorNearest)
	}
	if hmon == 0 {
		hmon = call(procMonitorFromWindow, 0, monitorDefaultToPrimary)
	}
	return queryMonitorRefreshIntervalForHMON(hmon, mi, dm)
}

func queryMonitorRefreshIntervalForHMON(hmon uintptr, mi *monitorInfoExW, dm *[devModeWSize]byte) (time.Duration, bool) {
	if mi == nil || dm == nil {
		return 0, false
	}
	var devName *uint16
	if hmon != 0 {
		*mi = monitorInfoExW{size: uint32(unsafe.Sizeof(*mi))}
		if call(procGetMonitorInfoW, hmon, uintptr(unsafe.Pointer(mi))) != 0 && mi.device[0] != 0 {
			devName = &mi.device[0]
		}
	}
	initDevModeWBuffer(dm)
	if procEnumDisplaySettingsW.Find() != nil {
		return 0, false
	}
	r, _, _ := syscall.SyscallN(procEnumDisplaySettingsW.Addr(), uintptr(unsafe.Pointer(devName)), uintptr(enumCurrentSettings), uintptr(unsafe.Pointer(&dm[0])))
	runtime.KeepAlive(mi)
	runtime.KeepAlive(dm)
	if r == 0 {
		return 0, false
	}
	return parseDevModeWRefreshBuffer(dm)
}

// waitComposition waits for the next composition and reports whether it
// did. A DwmFlush that returns at once may just have caught one, so it is
// called again before giving up.
func waitComposition() bool {
	for range 2 {
		start := time.Now()
		if r, _, _ := procDwmFlush.Call(); r != 0 {
			return false
		}
		if time.Since(start) >= minVSyncWait {
			return true
		}
	}
	return false
}

// postFrame posts a frame tick taken at tick; it reports false only when
// the post failed while the platform runs.
func (p *plat) postFrame(tick time.Time, interval time.Duration, dwmActive, timer bool) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.frameAlarm.posted()
	p.frameTick = tick
	p.timerTick = timer
	if interval > 0 {
		p.frameInterval = interval
	}
	p.dwmActive = dwmActive
	return p.dead || p.helper == 0 || postMessage(p.helper, wmAmbiFrame, 0, 0)
}

// ---- Occlusion ----

// winEventProc receives EVENT_OBJECT_CLOAKED/UNCLOAKED for the UI thread's
// windows (switching virtual desktops cloaks them). A window that comes
// back gets a frame, as the Occlusion contract asks.
func winEventProc(hook, event, hwnd, idObject, idChild, thread, eventTime uintptr) uintptr {
	return guardedUintptr(0, func() uintptr {
		p := active.Load()
		if p == nil || int32(idObject) != objIDWindow || event != eventObjectUncloaked {
			return 0
		}
		if w := p.windows[hwnd]; w != nil && !w.closed && !(w.panel != nil && w.hidden) {
			w.RequestFrame()
		}
		return 0
	})
}

// ---- Appearance ----

const personalizeKey = `Software\Microsoft\Windows\CurrentVersion\Themes\Personalize`

// DarkAppearance implements platform.Platform with the app mode setting
// (Settings > Personalization > Colors).
func (p *plat) DarkAppearance() bool {
	k, err := registry.OpenKey(registry.CURRENT_USER, personalizeKey, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer k.Close()
	v, _, err := k.GetIntegerValue("AppsUseLightTheme")
	return err == nil && v == 0
}

// WatchAppearance implements platform.Platform. WM_SETTINGCHANGE with
// "ImmersiveColorSet" or SPI_SETCLIENTAREAANIMATION calls changed.
func (p *plat) WatchAppearance(changed func()) { p.watch = changed }

var _ platform.AppearanceWindow = (*window)(nil)

// SetAppearance implements platform.AppearanceWindow.
func (w *window) SetAppearance(appearance platform.WindowAppearance) {
	if w.closed {
		return
	}
	w.appearance = appearance
	setDarkTitleBar(w.hwnd, darkTitleBar(appearance, w.p.DarkAppearance()))
}

func darkTitleBar(appearance platform.WindowAppearance, systemDark bool) bool {
	switch appearance {
	case platform.WindowAppearanceLight:
		return false
	case platform.WindowAppearanceDark:
		return true
	default:
		return systemDark
	}
}

func (p *plat) appearanceChanged() {
	dark := p.DarkAppearance()
	for _, w := range p.order {
		setDarkTitleBar(w.hwnd, darkTitleBar(w.appearance, dark))
	}
	p.syncTrays()
	if p.watch != nil {
		p.watch()
	}
}

// WatchLocale implements platform.LocaleWatcher: WM_SETTINGCHANGE with
// "intl", which Windows sends when the regional format or another
// regional setting changes, calls changed. A new display language takes
// effect at the next sign-in, so it may not be seen before.
func (p *plat) WatchLocale(changed func()) { p.watchLocale = changed }

var _ platform.LocaleWatcher = (*plat)(nil)

// MotionMode implements platform.Platform from "Animation effects"
// (Settings > Accessibility > Visual effects).
func (p *plat) MotionMode(forceReduction bool) platform.MotionMode {
	if forceReduction {
		return platform.MotionInstant
	}
	var on uint32
	if call(procSystemParametersInfoW, spiGetClientAreaAnimation, 0, uintptr(unsafe.Pointer(&on)), 0) != 0 && on == 0 {
		return platform.MotionInstant
	}
	return platform.MotionFull
}

// SetAppHandler implements platform.Platform; Windows reports Terminate
// (the session ends).
func (p *plat) SetAppHandler(h platform.AppHandler) { p.appHandler = h }

// SetIdentity implements platform.IdentityPlatform by setting the process
// AppUserModelID before windows or notifications are created.
func (p *plat) SetIdentity(id platform.AppIdentity) {
	p.identity = id
	p.notify.invalidateAUMIDCache(id.ID)
	if id.ID == "" || procSetCurrentProcessExplicitAppUserModelID.Find() != nil {
		return
	}
	if ptr, err := windows.UTF16PtrFromString(id.ID); err == nil {
		_, _, _ = procSetCurrentProcessExplicitAppUserModelID.Call(uintptr(unsafe.Pointer(ptr)))
	}
}

var _ platform.IdentityPlatform = (*plat)(nil)

// cursorIDs are the system cursors (IDC_*) of the platform cursors.
// Windows has no grabbing hand: both grab cursors are the move cursor.
var cursorIDs = [...]uintptr{
	platform.CursorDefault:  idcArrow,
	platform.CursorPointer:  idcHand,
	platform.CursorText:     idcIBeam,
	platform.CursorResizeEW: idcSizeWE,
	platform.CursorResizeNS: idcSizeNS,
	platform.CursorGrab:     idcSizeAll,
	platform.CursorGrabbing: idcSizeAll,
}

func (p *plat) cursor(c platform.Cursor) uintptr {
	if int(c) >= len(cursorIDs) {
		c = platform.CursorDefault
	}
	if p.cursors[c] == 0 {
		p.cursors[c] = call(procLoadCursorW, 0, cursorIDs[c])
	}
	return p.cursors[c]
}

// DoubleClickInterval returns the interval used by this platform's click counter,
// clamped to [100ms, 2s] and falling back to DefaultDoubleClickInterval if 0.
func (*plat) DoubleClickInterval() time.Duration {
	ms := call(procGetDoubleClickTime)
	return platform.ClampDoubleClickInterval(time.Duration(ms) * time.Millisecond)
}
