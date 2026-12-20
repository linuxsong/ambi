package ui

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"weak"

	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/platform/singleinstance"
	"github.com/linuxsong/ambi/internal/text"
)

// WindowOptions configure a new window. Sizes are logical pixels.
type WindowOptions struct {
	// LayoutDirection overrides the application direction for this window.
	LayoutDirection     LayoutDirection
	Title               string
	Width, Height       float32 // initial content size (default 640x480)
	MinWidth, MinHeight float32 // minimum content size including the overlay title bar; 0 = no minimum
	// MaxWidth and MaxHeight are maximum logical content sizes including the
	// overlay title bar; 0 = no maximum. When a positive Max is less than Min
	// on the same axis, the effective maximum is raised to Min.
	MaxWidth, MaxHeight float32
	FixedSize           bool // the user cannot resize the window
	// Geometry restores a saved geometry; a non-zero Size axis overrides Width
	// or Height, and State opens the window in that state (never Minimized).
	Geometry WindowGeometry
	// Hidden opens the window without showing it; Window.Activate shows
	// it. A hidden window builds frames (for Agents) but draws nothing.
	Hidden bool
	// NoMenuBar creates a Windows window without a native menu bar.
	// Use MenuBar to display the menus in its content. Menu shortcuts
	// still work in this window. TitleBarOverlay also uses this policy
	// on Windows. macOS (which has a global menu bar), Linux, Web,
	// Android and iOS ignore this option.
	NoMenuBar bool
	// TitleBar selects the standard title bar or requests that content
	// extend into it on macOS, Windows, or X11 with a compatible window manager.
	TitleBar TitleBarStyle
	// TitleBarHeight selects the preferred overlay height. Read
	// Cx.TitleBarArea for the actual height on the current platform.
	TitleBarHeight TitleBarHeightOption
	// TitleBarCustomHeight sets an overlay height in logical pixels. A
	// positive value takes precedence over TitleBarHeight, with the
	// platform's standard height as a minimum. System-controlled heights
	// on Web, Android and iPadOS ignore this option.
	TitleBarCustomHeight float32
	// PlaceWindowControls lets the application position the controls
	// with WindowControlsLeft and WindowControlsRight. On macOS the
	// elements reserve space for the native buttons. On Windows the
	// right element draws the buttons. On X11 the desktop layout decides
	// which buttons each element draws. Platforms with system-fixed
	// placement keep their normal control positions.
	PlaceWindowControls bool
	// Parent associates this window with an owning window. A child window
	// stays above its parent, follows parent hide/close, and centers over the
	// parent when first shown (where the platform allows). Passing a closed
	// window or one from another App reports an error via OnError and returns
	// a closed handle.
	Parent *Window
	// Kind selects the window's semantic role (default WindowKindRegular).
	Kind WindowKind
	// Modal restricts input to other windows while this window is open and
	// visible (default WindowModalityNone). WindowModalityWindow requires a
	// non-nil Parent.
	Modal WindowModality
	// OnGeometryChange runs after the window's logical size, presentation
	// state or reported position changes, coalesced to at most once per frame.
	// Position changes alone do not invalidate any view; call cx.Notify if the
	// callback modifies plain fields of an ordinary view. Avoid synchronous disk
	// writes inside this callback during interactive resizing; save in OnClosed
	// or debounce writes instead.
	OnGeometryChange func(cx *Cx)
	// OnActiveChange runs on the UI thread after the window gains or loses
	// active status. Read cx.Window().Active() for the new status.
	OnActiveChange func(cx *Cx)
	// OnCloseRequest runs when the user asks to close the window (close
	// button, Close Window menu item), with a context for the window's root
	// view. Return false to keep it open, for example to ask about unsaved
	// changes first and then call cx.Window().Close(), which closes without
	// asking, or to hide it instead (cx.Window().Hide(), "close to tray").
	// Window.Close and quitting the application do not ask.
	OnCloseRequest func(cx *Cx) bool
	// OnClosed runs once after the window has gone, whatever closed it
	// (user, Window.Close, quitting), for example to forget the window.
	OnClosed func()
}

// App is the application: windows, key bindings, menus and services. All
// methods except Post must be called on the UI thread (inside Run's
// callback, handlers or Post callbacks).
type App struct {
	plat   platform.Platform // nil when headless
	theme  *Theme
	values *valueDomain // shared identity and callback phase for observable state

	// windowAppearance is the value passed to SetWindowAppearance (see
	// window_appearance.go).
	windowAppearance      WindowAppearance
	customTheme           bool
	sysPrefsWatched       bool
	startupTextScale      float32
	hcColors              platform.SystemHighContrastColors
	sysPrefs              SystemPreferences
	prefValues            *appPrefValues
	onSysPrefs            func(SystemPreferences)
	textScaleMin          float32
	textScaleMax          float32
	displaysWatched       bool
	displayRefreshPending bool
	displayRefreshQueued  bool
	displays              []DisplayInfo
	onDisplaysChange      func([]DisplayInfo)

	fonts             *text.FontSystem
	gpu               gpuBackend
	executor          renderExecutor
	orphanedExecutors []renderExecutor
	newGPUBackendFn   func() gpuBackend
	offscreen         any // *gpu.Context for Headless.Screenshot
	windows           []*windowRuntime
	nextWin           int
	bindings          []KeyBinding
	handlers          map[string]ActionHandler
	actions           *actionRegistry
	onError           func(error)
	agentMax          Capability
	// agentHiddenMax limits Agent act on hidden windows
	// (SetAgentHiddenWindowCapability).
	agentHiddenMax Capability
	clock          *time.Time // manual clock (headless tests); nil = wall clock
	// motionPref is SetReducedMotionOverride: 1 reduced, -1 full, 0 the system's.
	// fkaPref is SetFullKeyboardAccessOverride: 1 enabled, -1 disabled, 0 the system's.
	motionPref       int8
	fkaPref          int8
	systemMotion     platform.MotionMode
	instantHeadless  bool
	movementVersion  uint64 // advances when running movement is suppressed
	allMotionVersion uint64 // advances when running colors are also suppressed
	motionSettlers   []motionSettler
	animatedWakes    []animatedDelayWake
	timers           []*appTimer // timers on the manual clock (see App.after)

	calendarLocation       *time.Location
	calendarMidnight       time.Time
	cancelCalendarMidnight func()

	name           string
	menus          []Menu
	menusInstalled bool
	menuBindings   []menuKeyBinding
	// lang is SetLang (0: the system's preferred languages).
	lang           langID
	strings        *Strings
	stringsVersion uint64
	stringsCtx     *buildContextSet
	envGen         uint64
	menuGen        uint64

	agentListener         net.Listener
	gpuRecovered          time.Time
	gpuRecoveries         int
	gpuState              gpuLifecycleState
	gpuSoftwareTried      bool
	gpuInSoftwareFallback bool
	gpuRecoveryStart      time.Time
	gpuRecoveryPausedAt   time.Time
	gpuRecovering         bool
	gpuFatalErr           *GPUError
	gpuErrorDialogOff     bool
	gpuErrorDialogShown   bool
	inReportError         bool
	debugLayoutWarned     string

	// appProfile is the AMBI_PROFILE session (profile_on.go); empty in
	// default builds.
	appProfile

	// The platform's effective policy for overlays inside self-drawn content.
	scrollbarPreference  platform.ScrollbarPreference
	scrollbarPolicyKnown bool
	// locale is the system locale; onLocale is notified of its changes
	// (see locale.go).
	direction, autoDirection LayoutDirection
	locale                   Locale
	onLocale                 func(Locale)

	// Lifecycle and system integration (lifecycle.go, system_integration.go).
	identity           AppIdentity
	quitOnLast         bool // SetQuitOnLastWindowClosed
	quitting           bool // OnQuit has run
	inShutdown         bool // App.shutdown is tearing down remaining windows
	shutdownPending    bool // executor graceful exit barrier is in flight
	deviceEpoch        uint64
	setupDone          bool
	onQuitRequest      func() bool
	onQuit             func()
	onActivation       func(ActivationEvent)
	pendingActivations activationRing
	// appRT is the context of application-level handlers that run while
	// no window is open (see appContext).
	appRT *windowRuntime

	// Trays (tray.go) and window modality/file panel tracking (ADR-064, ADR-069).
	trays                  []*Tray
	closingTrayPanels      []*windowRuntime
	nextTray               int
	modalWindows           int  // open, visible, non-closing modal windows (O(1) fast path)
	ownedModalFilePanels   int  // active native file panels bound to a Parent window
	unownedModalFilePanels int  // active native file panels without a Parent window
	syncingModal           bool // reentrancy guard for syncModalState Phase A
	syncModalAgain         bool
	pendingPlatformHides   []pendingHideWindow
	modalSync              appModalSyncState
	closingUtilities       bool // reentrancy guard for closeRemainingUtilityWindows
	onTrayAvailable        func(bool)
	trayUnavailable        bool

	// Headless services and UI-thread queue.
	websiteDataClearCalls int
	nextNotif             uint64
	headlessNotifs        *headlessNotificationState
	headlessOpened        []OpenedTarget
	headlessAnnouncements map[*windowRuntime][]Announcement
	mu                    sync.Mutex
	queue                 []func()
	drainQueue            []func()
	settledQueue          []settledEntry // UI-thread only ring queue for scroll settlement on single-item Post backends
	settledHead           int
	drainOneSettledFn     func()
	wake                  chan struct{}
	agentSessions         map[*agentSession]struct{}
	agentStopped          bool
	afterTimers           map[*afterTimer]struct{}
	afterClosed           bool
	pumpClosed            bool
	uiGoroutine           atomic.Uint64

	// Clipboard (clipboard.go): clipMem is the headless clipboard,
	// clipLast what this app last wrote, clipWork the image encodes and
	// decodes in flight, which keep the windows busy.
	clipMem  *memClipboard
	clipLast DataPackage
	clipWork atomic.Int32
	kill     killBuffer // app-wide Emacs kill buffer, separate from the clipboard

	imagePaths imagePathBases
	imageHTTP  ImageHTTPOptions
	images     *imageLoader
	icons      *vectorIconLoader
}

func newApp(plat platform.Platform, fonts *text.FontSystem) *App {
	p := defaultSystemPreferences()
	a := &App{
		autoDirection: LayoutDirectionLeftToRight, plat: plat, theme: normalizeTheme(ThemeForPreferences(p)),
		values: &valueDomain{}, startupTextScale: readStartupTextScaleFactor(plat),
		hcColors: readPlatformHighContrastPalette(plat), sysPrefs: p, fonts: fonts, executor: inlineRenderExecutor{},
		handlers: map[string]ActionHandler{}, agentMax: Mutate, agentHiddenMax: defaultAgentHiddenCapability,
		name: appName(), wake: make(chan struct{}, 1), quitOnLast: true, deviceEpoch: 1,
		imagePaths: startupImagePaths(),
	}
	a.values.app = weak.Make(a)
	a.prefValues = newAppPrefValues(a)
	a.drainOneSettledFn = a.runNextSettled
	return a
}

func appName() string {
	if len(os.Args) > 0 {
		return os.Args[0]
	}
	return "ambi"
}

// Wayland retains the startup token for the primary's first presentation.
var consumeForwardedActivationToken func()

// Run starts the application on the main thread, registers the configured
// AppIdentity with the host OS (and enforces SingleInstance when enabled),
// calls setup once the platform is ready, and returns when the last window
// closes (see SetQuitOnLastWindowClosed) or the application quits. It must be
// called from main(). On macOS logout the process exits without Run returning;
// put work that must happen before exiting in OnQuit.
func Run(opts AppOptions, setup func(app *App)) error {
	var startup startupTimeline
	if frameMetricsEnabled {
		startup = noteRunEnter()
	}
	var siLock singleinstance.Lock
	var fwdMu sync.Mutex
	var fwdBuf []singleinstance.ForwardPayload
	var appPtr atomic.Pointer[App]

	if opts.SingleInstance.Enabled {
		if strings.TrimSpace(opts.Identity.ID) == "" {
			return errors.New("ui: SingleInstance requires a non-empty AppIdentity.ID")
		}
		wd, _ := os.Getwd()
		payload := singleinstance.ForwardPayload{
			Arguments:        append([]string(nil), os.Args[1:]...),
			WorkingDirectory: wd,
			ActivationToken:  startupActivationToken(),
		}
		lock, forwarded, err := singleinstance.Acquire(opts.Identity.ID, payload, func(p singleinstance.ForwardPayload) {
			if a := appPtr.Load(); a != nil {
				a.handleSecondInstance(p)
				return
			}
			fwdMu.Lock()
			if a := appPtr.Load(); a != nil {
				fwdMu.Unlock()
				a.handleSecondInstance(p)
				return
			}
			if len(fwdBuf) >= maxPendingActivations {
				copy(fwdBuf, fwdBuf[1:])
				fwdBuf[len(fwdBuf)-1] = p
			} else {
				fwdBuf = append(fwdBuf, p)
			}
			fwdMu.Unlock()
		})
		if err != nil {
			return err
		}
		if forwarded {
			if payload.ActivationToken != "" && consumeForwardedActivationToken != nil {
				consumeForwardedActivationToken()
			}
			return nil
		}
		siLock = lock
		defer func() { _ = siLock.Close() }()
	}

	if frameMetricsEnabled {
		startup.notePlatformStart()
	}
	plat, err := newPlatform()
	if err != nil {
		var gpuErr *GPUError
		if errors.As(err, &gpuErr) {
			showStartupGPUFatalDialog(opts, gpuErr)
		}
		return err
	}
	if frameMetricsEnabled {
		startup.notePlatformEnd()
	}
	fonts, err := text.NewFontSystem(text.Options{System: true})
	if err != nil {
		return err
	}
	if frameMetricsEnabled {
		startup.noteFontEnd()
	}
	return runWithPlatformStartup(opts, plat, fonts, newGPUBackend(), wantThreadedExecutor(), &appPtr, &fwdMu, &fwdBuf, setup, startup)
}

func runWithPlatform(
	opts AppOptions,
	plat platform.Platform,
	fonts *text.FontSystem,
	gpu gpuBackend,
	wantThreaded bool,
	appPtr *atomic.Pointer[App],
	fwdMu *sync.Mutex,
	fwdBuf *[]singleinstance.ForwardPayload,
	setup func(app *App),
) error {
	return runWithPlatformStartup(opts, plat, fonts, gpu, wantThreaded, appPtr, fwdMu, fwdBuf, setup, startupTimeline{})
}

func runWithPlatformStartup(
	opts AppOptions,
	plat platform.Platform,
	fonts *text.FontSystem,
	gpu gpuBackend,
	wantThreaded bool,
	appPtr *atomic.Pointer[App],
	fwdMu *sync.Mutex,
	fwdBuf *[]singleinstance.ForwardPayload,
	setup func(app *App),
	startup startupTimeline,
) error {
	app := newApp(plat, fonts)
	app.identity = opts.Identity
	if opts.Identity.Name != "" {
		app.name = opts.Identity.Name
	}
	if idPlat, ok := plat.(platform.IdentityPlatform); ok {
		idPlat.SetIdentity(platform.AppIdentity(opts.Identity))
	}
	// Transfer the prefix before either source can enqueue into the shared
	// ring. A platform may send activations as soon as it gets its handler.
	if fwdMu != nil && appPtr != nil && fwdBuf != nil {
		fwdMu.Lock()
		for _, p := range *fwdBuf {
			app.handleSecondInstance(p)
		}
		*fwdBuf = nil
		appPtr.Store(app)
		fwdMu.Unlock()
	}
	if actPlat, ok := plat.(platform.ActivationPlatform); ok {
		actPlat.SetActivationHandler(app.handlePlatformActivation)
	}
	app.gpu = gpu
	app.executor = selectRenderExecutor(app, wantThreaded)
	logExecutorStartup(wantThreaded, app.executor)
	app.startProfile()
	if frameMetricsEnabled {
		app.profileAttachStartup(startup)
	}
	plat.SetAppHandler((*appEvents)(app))
	finalizeAfterLoop := func() {
		app.beginQuit()
		if app.agentListener != nil {
			app.agentListener.Close()
			app.agentListener = nil
		}
		app.shutdown()
	}
	if coord, ok := plat.(platform.ShutdownCoordinator); ok {
		coord.SetShutdownHook(finalizeAfterLoop)
	}
	err := plat.Run(func() {
		defer app.leaveUIThread(app.enterUIThread())
		if frameMetricsEnabled {
			app.profileReady()
		}
		app.watchSystemPreferences()
		app.watchScrollbarPreference()
		app.watchLocale()
		app.watchDisplays()
		if err := app.startAgent(os.Getenv("AMBI_AGENT")); err != nil {
			app.reportError(err)
		}
		if setup != nil {
			setup(app)
		}
		if !app.menusInstalled && hasApplicationMenu(plat) {
			_ = app.SetMenus()
		}
		app.setupDone = true
	})
	finalizeAfterLoop()
	if app.gpuFatalErr != nil {
		return app.gpuFatalErr
	}
	return err
}

// OpenWindow opens a window showing root.
func (a *App) OpenWindow(opts WindowOptions, root View) *Window {
	if a == nil {
		return nil
	}
	if !a.checkCanMutateLifecycle("App.OpenWindow") {
		return a.newClosedWindow(opts)
	}
	if a.closingOrFatal() {
		a.reportError(errors.New("ui: open window: application is quitting"))
		return a.newClosedWindow(opts)
	}
	parentRT, err := a.validateWindowOptions(opts)
	if err != nil {
		a.reportError(fmt.Errorf("ui: open window: %w", err))
		return a.newClosedWindow(opts)
	}
	deferModalForHiddenParent := opts.Modal == WindowModalityWindow && !opts.Hidden && parentRT != nil && parentRT.selfOrModalAncestorHidden()
	effectiveOpts := opts
	if deferModalForHiddenParent {
		effectiveOpts.Hidden = true
	}
	a.nextWin++
	w := newWindowRuntime(a, "w"+strconv.Itoa(a.nextWin), effectiveOpts, root)
	if deferModalForHiddenParent {
		w.hiddenByParent = true
	}
	a.windows = append(a.windows, w)
	if frameMetricsEnabled {
		a.profileWindow(w)
	}
	if a.plat != nil {
		if frameMetricsEnabled {
			a.profileFirstWindowStart(w)
		}
		initState := normalizeInitialWindowState(opts)
		var parentPlat platform.Window
		if parentRT != nil {
			parentPlat = parentRT.plat
		}
		pw, err := a.plat.NewWindow(platform.WindowOptions{
			Title: opts.Title, Width: w.width, Height: w.height,
			MinWidth: w.minWidth, MinHeight: w.minHeight,
			MaxWidth: w.maxWidth, MaxHeight: w.maxHeight,
			Resizable: !opts.FixedSize,
			Hidden:    effectiveOpts.Hidden, NoMenuBar: opts.NoMenuBar,
			State: platform.WindowState(initState), Placement: opts.Geometry.placement,
			Parent: parentPlat, Kind: platform.WindowKind(opts.Kind), Modal: platform.WindowModality(opts.Modal),
			TitleBar: platform.TitleBarStyle(opts.TitleBar), TitleBarHeight: platform.TitleBarHeightOption(opts.TitleBarHeight),
			TitleBarCustomHeight: opts.TitleBarCustomHeight, PlaceWindowControls: opts.PlaceWindowControls,
			Appearance: a.resolvedWindowAppearance(),
		}, (*platformHandler)(w))
		if err != nil {
			w.closed = true
			w.cancelContext()
			w.closeValues()
			a.reportError(fmt.Errorf("ui: open window: %w", err))
			a.windowClosed(w)
			return w.handle
		}
		w.plat = pw
		w.attachToParent(parentRT)
		w.width, w.height, w.scale = pw.Size()
		w.updateBufferSize()
		w.logWindowSize()
		if gw, ok := pw.(platform.GeometryWindow); ok {
			st := WindowState(gw.State())
			w.winState.value = st
			w.restoreState = normalizeRestorableState(st)
			if st == WindowStateMaximized {
				w.preFullScreenState = WindowStateMaximized
			}
			w.syncGeometryFromPlatform()
		} else {
			w.winState.value = WindowStateNormal
			w.restoreState = WindowStateNormal
			w.normalWidth, w.normalHeight = w.width, w.height
			w.placement = ""
		}
		w.initDisplayFromPlatform()
		if titleBar, ok := pw.(platform.TitleBarWindow); ok {
			if _, standard := titleBar.(platform.StandardTitleBarWindow); standard || opts.TitleBar == TitleBarOverlay {
				w.setTitleBar(titleBar)
			}
		}
		if a.executor != nil && a.executor.deferConfigure() {
			if req, ok := pw.(platform.InlinePresentationRequirement); ok && req.RequiresInlinePresentation() {
				a.fallbackToInline()
			}
		}
		if a.gpu != nil && !w.isClosingOrClosed() && a.gpuState != gpuStateFatal {
			a.beginWindowSurfaceOpen(w, pw.Target())
		}
		if w.isClosingOrClosed() || a.gpuState == gpuStateFatal {
			return w.handle
		}
		if idleProbeEnabled {
			idleProbeRecordFrameRequest()
		}
		pw.RequestFrame()
		if frameMetricsEnabled {
			a.profileFirstWindowEnd(w)
		}
	} else {
		w.attachToParent(parentRT)
	}
	a.syncModalState()
	if a.plat == nil && w.isActiveModal() && !w.isModalBlocked() {
		// Window modality does not take focus away from an independent
		// tray panel. An explicit Activate still performs a normal blur.
		if active := a.activeRuntime(); w.modality == WindowModalityWindow && active != nil && active.trayPanel != nil {
			return w.handle
		}
		a.activateHeadlessRuntime(w)
	}
	return w.handle
}

func (a *App) allExecutorsStopped() bool {
	if a == nil {
		return true
	}
	if a.executor != nil && !a.executor.shutdownStopped() {
		return false
	}
	for _, ex := range a.orphanedExecutors {
		if ex != nil && !ex.shutdownStopped() {
			return false
		}
	}
	return true
}

func (a *App) fallbackToInline() {
	if a.executor == nil || !a.executor.deferConfigure() {
		return
	}
	slog.Info("ambi render executor fallback", "mode", "inline", "reason", "inline-presentation-required")
	oldExec := a.executor
	var preRegistered map[*windowRuntime]bool
	if te, ok := oldExec.(*threadedRenderExecutor); ok {
		te.mu.Lock()
		if len(te.slots) > 0 {
			preRegistered = make(map[*windowRuntime]bool, len(te.slots))
			for w := range te.slots {
				preRegistered[w] = true
			}
		}
		te.mu.Unlock()
	}
	a.eachRuntime(func(w *windowRuntime) {
		w.clearHostFrames()
		w.visualStale = true
	})
	oldExec.shutdown(nil)
	stopped := oldExec.shutdownStopped()
	if !stopped {
		if te, ok := oldExec.(*threadedRenderExecutor); ok {
			te.markAllSlotsAbandoned()
		}
		a.orphanedExecutors = append(a.orphanedExecutors, oldExec)
		if ss, ok := a.plat.(platform.ShutdownSafety); ok {
			ss.MarkRenderThreadAbandoned()
		}
		if a.newGPUBackendFn != nil {
			a.gpu = a.newGPUBackendFn()
		} else {
			a.gpu = newGPUBackend()
		}
	}
	a.eachRuntime(func(w *windowRuntime) {
		if !stopped && preRegistered[w] {
			a.reportError(errors.New("ui: render thread stalled during inline fallback; keeping existing window off-thread"))
			return
		}
		if owner, ok := w.plat.(platform.OffThreadSurfaceOwner); ok {
			owner.SetOffThreadSurface(false)
		}
		w.offThreadSurface = false
	})
	if frameMetricsEnabled {
		a.eachRuntime(func(w *windowRuntime) {
			w.metricFlushPending()
		})
	}
	a.executor = inlineRenderExecutor{}
	a.deviceEpoch++
	if a.gpu == nil {
		if !stopped {
			a.reportError(ErrNoRenderer)
		}
		return
	}
	a.eachRuntime(func(w *windowRuntime) {
		if w.plat == nil || w.closed || w.surface != nil {
			return
		}
		if !stopped && preRegistered[w] {
			return
		}
		w.surfaceState = surfaceNone
		a.beginWindowSurfaceOpen(w, w.plat.Target())
		if w.surface != nil {
			w.markDirty()
		}
	})
}

func (w *windowRuntime) configureSurface() {
	if !w.hasRenderSurface() {
		return
	}
	if w.app.executor != nil && w.app.executor.deferConfigure() {
		w.surfaceConfigPending = true
		return
	}
	if w.occluded() && w.plat.Target().Kind == platform.SurfaceWayland {
		w.surfaceConfigPending = true
		return
	}
	if err := w.applySurfaceSize(w.surfaceSize()); err != nil {
		receipt := renderReceipt{
			window:      w,
			surfaceGen:  w.surfaceGen,
			deviceEpoch: w.app.deviceEpoch,
			outcome:     renderFailed,
			flags:       failureReceiptFlags(w.app.gpu != nil && w.app.gpu.failed(), w.app.backendAbandonedOverflow()),
			err:         wrapGPUError(GPUStageSurface, err),
		}
		if w.app != nil && (computingDerived(w.app.values) || (w.app.values != nil && w.app.values.phase != valueAppIdle)) {
			if w.app.executor != nil {
				w.app.executor.revokeWindow(w)
			}
			if w.surface != nil {
				w.surface.Close()
				w.surface = nil
			}
			w.app.post(func() { w.applyRenderReceipt(receipt, false) })
		} else {
			w.handleRenderError(receipt)
		}
		return
	}
}

func (w *windowRuntime) updateBufferSize() {
	if size, ok := w.plat.(platform.BufferSizer); ok {
		w.bufferWidth, w.bufferHeight = size.BufferSize()
	}
}

func (w *windowRuntime) logWindowSize() {
	slog.Debug("ambi window size", "window", w.id, "width", w.width, "height", w.height, "scale", w.scale)
}

func (a *App) windowClosed(w *windowRuntime) {
	a.releaseKillWindow(w)
	w.clearToasts()
	a.removeWindowActions(w)
	if w.trayPanel != nil {
		if w.calendar != nil {
			w.calendar = nil
			a.refreshCalendarDay()
		}
		if a.gpuState == gpuStateFatal {
			return
		}
		if len(a.windows) == 0 && !a.hasLiveTrayPanel() {
			a.resetGPUDeviceAndRecoveryState()
		} else {
			a.maybeClearRecoveryState()
		}
		a.checkBootstrappingZombieWindows()
		return
	}
	for i, x := range a.windows {
		if x == w {
			a.windows = slices.Delete(a.windows, i, i+1)
			break
		}
	}
	if w.calendar != nil {
		w.calendar = nil
		a.refreshCalendarDay()
	}
	a.syncModalState()
	a.checkBootstrappingZombieWindows()
	if a.gpuState == gpuStateFatal {
		// triggerFatalGPU owns bounded executor shutdown, modal dialog, and
		// quitFatal so closing windows neither closes remaining utility
		// windows out-of-order nor triggers Quit()/reset before the dialog returns.
		return
	}
	if a.quitting || a.inShutdown {
		a.maybeClearRecoveryState()
		return
	}
	if a.quitOnLast {
		if w.kind != WindowKindUtility && !a.hasPrimaryWindow() {
			a.beginQuit()
			a.closeRemainingUtilityWindows()
			a.executeQuit()
			return
		}
		if len(a.windows) == 0 {
			a.beginQuit()
			a.executeQuit()
			return
		}
	}
	if len(a.windows) == 0 {
		// Release the device while the platform's display connection is
		// still open (X11 closes it right after the last window when Run
		// ends). Keep the shared GPU device alive while any tray panel is open
		// or lazily retained; shutdown resets it after closing trays.
		if !a.hasLiveTrayPanel() {
			a.resetGPUDeviceAndRecoveryState()
		} else {
			a.maybeClearRecoveryState()
		}
		return
	}
	a.maybeClearRecoveryState()
}

func (a *App) resetGPUDeviceAndRecoveryState() {
	a.deviceEpoch++
	if a.executor != nil && a.executor.deferConfigure() {
		a.executor.resetDevice()
	} else if a.gpu != nil {
		a.gpu.reset()
	}
	a.gpuRecoveryStart = time.Time{}
	a.gpuRecoveryPausedAt = time.Time{}
	a.gpuRecovering = false
	a.gpuRecoveries = 0
	a.gpuSoftwareTried = false
	a.gpuInSoftwareFallback = false
}

func (a *App) eachRuntime(fn func(*windowRuntime)) {
	for _, w := range a.windows {
		fn(w)
	}
	for _, t := range a.trays {
		if t.panel != nil && t.panel.rt != nil && !t.panel.rt.closed {
			fn(t.panel.rt)
		}
	}
}

func (a *App) hasLiveTrayPanel() bool {
	for _, t := range a.trays {
		if t.panel != nil && t.panel.rt != nil && (!t.panel.rt.closed || t.panel.rt.surface != nil) {
			return true
		}
	}
	for _, w := range a.closingTrayPanels {
		if w != nil && (!w.closed || w.surface != nil) {
			return true
		}
	}
	return false
}

func (a *App) trackClosingTrayPanel(w *windowRuntime) {
	if a == nil || w == nil || (w.closed && w.surface == nil) {
		return
	}
	if !slices.Contains(a.closingTrayPanels, w) {
		a.closingTrayPanels = append(a.closingTrayPanels, w)
	}
}

func (a *App) untrackClosingTrayPanel(w *windowRuntime) {
	if a == nil || w == nil {
		return
	}
	a.closingTrayPanels = slices.DeleteFunc(a.closingTrayPanels, func(item *windowRuntime) bool {
		return item == w || item == nil
	})
}

// Windows returns the open windows, hidden ones included.
func (a *App) Windows() []*Window {
	out := make([]*Window, len(a.windows))
	for i, w := range a.windows {
		out[i] = w.handle
	}
	return out
}

// BindKeys adds global key bindings (SetKeyBindings replaces them).
// Bindings are dispatched from the focused element; a binding whose action
// has no handler on that path is skipped. Bindings with an unknown key or
// without an action never fire: the error is returned and also reported
// to OnError, so callers may ignore the result.
func (a *App) BindKeys(bindings ...KeyBinding) error {
	return a.applyBindings(bindings, false)
}

func (a *App) applyBindings(bindings []KeyBinding, replace bool) error {
	valid, metas, errs := a.validBindings(bindings, replace)
	if replace {
		a.bindings = valid
	} else {
		a.bindings = append(a.bindings, valid...)
	}
	a.syncBindingsActions(metas, replace)
	for _, err := range errs {
		a.reportError(err)
	}
	return errors.Join(errs...)
}

// validBindings returns the bindings that can fire and collects errors for the others.
func (a *App) validBindings(bindings []KeyBinding, replace bool) ([]KeyBinding, map[string]*actionMeta, []error) {
	valid := make([]KeyBinding, 0, len(bindings))
	seen := make(map[string]*actionMeta, len(bindings))
	var skip any
	if replace {
		skip = skipBindingsSource
	}
	var errs []error
	for _, b := range bindings {
		if err := b.validate(); err != nil {
			errs = append(errs, err)
			continue
		}
		if err := a.checkScopedAction(actionMetaOfCall(b.call), skip, seen); err != nil {
			errs = append(errs, err)
			continue
		}
		valid = append(valid, b)
	}
	if len(seen) == 0 {
		seen = nil
	}
	return valid, seen, errs
}

// On registers an application-level action handler, used when no element
// on the dispatch path handles the action. While no window is open, menu
// items and Agents still dispatch to these handlers; the context has no
// window then (see Cx.Window).
func (a *App) On(h ActionHandler) {
	if h.meta != nil {
		if err := a.checkScopedAction(h.meta, nil, nil); err != nil {
			a.reportError(err)
			return
		}
	}
	a.handlers[h.name] = h
	if h.meta != nil || a.actions != nil {
		a.recomputeAction(h.name)
	}
}

// SetTheme replaces the theme and re-renders all windows, filling legacy
// zero-valued fill and danger button tokens from existing fields. Passing nil
// restores automatic tracking of ThemeForPreferences(App.SystemPreferences()).
func (a *App) SetTheme(t *Theme) {
	if t == nil {
		a.customTheme = false
		a.theme = normalizeTheme(ThemeForPreferences(a.SystemPreferences()))
	} else {
		a.customTheme = true
		a.theme = normalizeTheme(t)
	}
	a.envGen++
	a.rerenderWindows()
}

// rerenderWindows invalidates every view of every window and live tray panel.
func (a *App) rerenderWindows() {
	a.eachRuntime(func(w *windowRuntime) {
		for _, e := range w.views {
			w.dirtyViewBy(e, causeApp)
		}
		w.markDirty()
	})
}

// SetLang sets the language of the app's text as a BCP 47 tag ("ja",
// "zh-Hant", ...) and re-renders all windows. By default ("") text follows
// the system's preferred languages, which suits apps whose UI is shown in
// the system language; set it when the app chooses its UI language
// itself. Elements override it with Style.Lang.
func (a *App) SetLang(tag string) {
	id := internLang(tag)
	if a.lang == id {
		return
	}
	a.lang = id
	a.envGen++
	a.rerenderWindows()
}

// RegisterFont registers the font faces in data (TTF, OTF, TTC, OTC, or WOFF 1.0)
// for explicit selection via FontFamily and returns their family names. A face
// with the same family, weight, style and width as an earlier registration
// replaces it. data must not be modified afterwards.
func (a *App) RegisterFont(data []byte) ([]string, error) {
	return a.registerFontWith(func() ([]string, error) {
		return a.fonts.RegisterFont(data)
	})
}

// RegisterFontFS registers the font files in fsys matching the fs.Glob
// patterns and returns their family names. On partial failure, valid files stay
// registered, windows re-render, and errors are joined.
func (a *App) RegisterFontFS(fsys fs.FS, patterns ...string) ([]string, error) {
	return a.registerFontWith(func() ([]string, error) {
		return a.fonts.RegisterFontFS(fsys, patterns...)
	})
}

func (a *App) registerFontWith(fn func() ([]string, error)) ([]string, error) {
	if a == nil || a.fonts == nil {
		return nil, errors.New("ui: register font: application font system is unavailable")
	}
	before := a.fonts.Generation()
	families, err := fn()
	if a.fonts.Generation() != before {
		a.envGen++
		a.rerenderWindows()
	}
	if err != nil {
		return families, wrapRegisterFontError(err)
	}
	return families, nil
}

func wrapRegisterFontError(err error) error {
	if err == nil {
		return nil
	}
	type multiUnwrapper interface{ Unwrap() []error }
	if multi, ok := err.(multiUnwrapper); ok {
		parts := multi.Unwrap()
		wrapped := make([]error, len(parts))
		for i, part := range parts {
			wrapped[i] = fmt.Errorf("ui: register font: %w", part)
		}
		return errors.Join(wrapped...)
	}
	return fmt.Errorf("ui: register font: %w", err)
}

// OnError sets the function receiving handler and frame errors (default:
// print to stderr).
func (a *App) OnError(fn func(error)) { a.onError = fn }

// SetAgentCapability sets the maximum capability an Agent session may be
// granted (default Mutate).
func (a *App) SetAgentCapability(c Capability) { a.agentMax = c }

// defaultAgentHiddenCapability is the default of
// SetAgentHiddenWindowCapability: Agents may not act on hidden windows.
const defaultAgentHiddenCapability = Read

// SetAgentHiddenWindowCapability sets the maximum capability an Agent
// session may use to act or invoke actions on a hidden window (default Read:
// act and Interact+ invoke are refused, as the user cannot see what happens
// there). It never raises a session above its granted capability; observe and
// screenshot are not limited. It applies from the next request.
func (a *App) SetAgentHiddenWindowCapability(c Capability) { a.agentHiddenMax = c }

func (a *App) registerAgentSession(s *agentSession) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.agentStopped {
		return false
	}
	if a.agentSessions == nil {
		a.agentSessions = map[*agentSession]struct{}{}
	}
	a.agentSessions[s] = struct{}{}
	return true
}

func (a *App) unregisterAgentSession(s *agentSession) {
	a.mu.Lock()
	delete(a.agentSessions, s)
	a.mu.Unlock()
}

func (a *App) closeAgentSessions() {
	a.stopAgentSessions(0)
}

func (a *App) drainAgentSessions() {
	a.stopAgentSessions(100 * time.Millisecond)
}

func (a *App) stopAgentSessions(drainTimeout time.Duration) {
	a.mu.Lock()
	a.agentStopped = true
	sessions := make([]*agentSession, 0, len(a.agentSessions))
	for s := range a.agentSessions {
		sessions = append(sessions, s)
	}
	a.agentSessions = nil
	a.mu.Unlock()
	for _, s := range sessions {
		if drainTimeout > 0 && s.inHandle > 0 {
			s.drainTimeout = drainTimeout
			continue
		}
		if drainTimeout > 0 && s.drainFn != nil {
			s.drainFn(drainTimeout)
		} else if s.closeFn != nil {
			s.closeFn()
		}
	}
}

func (a *App) reportError(err error) {
	if build, ok := err.(frameBuildError); ok {
		err = build.error
	} else if err == nil || errors.Is(err, ErrInvalidInput) {
		return
	}
	if a == nil {
		fmt.Fprintln(os.Stderr, "ambi:", err)
		return
	}
	if idleProbeEnabled {
		idleProbeRecordError(err)
	}
	if a.inReportError {
		fmt.Fprintln(os.Stderr, "ambi (reentrant error in OnError):", err)
		return
	}
	if a.onError != nil {
		a.inReportError = true
		defer func() {
			if a.gpuState == gpuStateFatal {
				if r := recover(); r != nil {
					fmt.Fprintf(os.Stderr, "ambi: panic in OnError during fatal GPU shutdown (%v): %v\n", err, r)
				}
			}
			a.inReportError = false
		}()
		a.onError(err)
	} else {
		fmt.Fprintln(os.Stderr, "ambi:", err)
	}
}

// Post runs fn on the UI thread. Safe to call from any goroutine.
func (a *App) Post(fn func()) { a.post(fn) }

func (a *App) post(fn func()) {
	a.tryPost(fn)
}

func (a *App) tryPost(fn func()) bool {
	if fn == nil {
		return false
	}
	if idleProbeEnabled {
		idleProbeRecordPostWakeup()
	}
	if a.plat != nil {
		a.plat.Post(func() {
			defer a.leaveUIThread(a.enterUIThread())
			fn()
		})
		return true
	}
	a.mu.Lock()
	if a.pumpClosed {
		a.mu.Unlock()
		return false
	}
	a.queue = append(a.queue, fn)
	a.mu.Unlock()
	a.wakePump()
	return true
}

func (a *App) wakePump() {
	if a.plat != nil || a.wake == nil {
		return
	}
	select {
	case a.wake <- struct{}{}:
	default:
	}
}

const postQueueShrinkCap = 128

// popPosted dequeues one pending callback in FIFO order using a two-stack
// layout (push into queue, pop from drainQueue) so Headless runs a single-item
// Post pump without head-pointer slide.
func (a *App) popPosted() (func(), bool) {
	a.mu.Lock()
	if len(a.drainQueue) == 0 {
		n := len(a.queue)
		if n == 0 {
			a.mu.Unlock()
			return nil, false
		}
		if cap(a.drainQueue) < n {
			a.drainQueue = make([]func(), 0, n)
		}
		for i := n - 1; i >= 0; i-- {
			a.drainQueue = append(a.drainQueue, a.queue[i])
			a.queue[i] = nil
		}
		if cap(a.queue) > postQueueShrinkCap {
			a.queue = nil
		} else {
			a.queue = a.queue[:0]
		}
	}
	i := len(a.drainQueue) - 1
	fn := a.drainQueue[i]
	a.drainQueue[i] = nil
	a.drainQueue = a.drainQueue[:i]
	if i == 0 && cap(a.drainQueue) > postQueueShrinkCap {
		a.drainQueue = nil
	}
	a.mu.Unlock()
	return fn, true
}

type settledEntry struct {
	w      *windowRuntime
	target string
	owner  View
	fn     func(*Cx)
}

func (e settledEntry) run() {
	if e.w == nil || e.w.closed || e.fn == nil {
		return
	}
	cx := &Cx{w: e.w, view: e.owner}
	if target := e.w.presentedNode(e.target); target != nil {
		cx.direction = target.ts.layoutDirection
	}
	e.fn(cx)
	e.w.afterHandler(e.owner, causeAnimation, e.target)
}

func (a *App) usesSingleItemSettledQueue() bool {
	if a.plat == nil {
		return true
	}
	sq, ok := a.plat.(platform.SingleItemPostQueue)
	return ok && sq.SingleItemPostQueue()
}

func (a *App) enqueueSettled(e settledEntry) {
	if e.fn == nil {
		return
	}
	if a.usesSingleItemSettledQueue() {
		if a.drainOneSettledFn == nil {
			a.drainOneSettledFn = a.runNextSettled
		}
		a.pushSettled(e)
		a.post(a.drainOneSettledFn)
		return
	}
	a.post(func() { e.run() })
}

func (a *App) pushSettled(e settledEntry) {
	count := len(a.settledQueue)
	ringCap := cap(a.settledQueue)
	if count == ringCap {
		newCap := 8
		if ringCap > 0 {
			newCap = ringCap * 2
		}
		next := make([]settledEntry, count+1, newCap)
		if count > 0 {
			tailLen := copy(next, a.settledQueue[a.settledHead:ringCap])
			copy(next[tailLen:], a.settledQueue[:a.settledHead])
		}
		next[count] = e
		a.settledQueue = next
		a.settledHead = 0
		return
	}
	full := a.settledQueue[:ringCap]
	tail := (a.settledHead + count) % ringCap
	full[tail] = e
	a.settledQueue = full[:count+1]
}

func (a *App) popSettled() (settledEntry, bool) {
	count := len(a.settledQueue)
	if count == 0 {
		return settledEntry{}, false
	}
	ringCap := cap(a.settledQueue)
	full := a.settledQueue[:ringCap]
	e := full[a.settledHead]
	full[a.settledHead] = settledEntry{}
	count--
	if count == 0 {
		a.settledHead = 0
		if ringCap > postQueueShrinkCap {
			a.settledQueue = nil
		} else {
			a.settledQueue = full[:0]
		}
		return e, true
	}
	a.settledHead = (a.settledHead + 1) % ringCap
	a.settledQueue = full[:count]
	return e, true
}

func (a *App) clearSettled() {
	if cap(a.settledQueue) > 0 {
		clear(a.settledQueue[:cap(a.settledQueue)])
	}
	a.settledQueue = nil
	a.settledHead = 0
	settlers := a.motionSettlers
	a.motionSettlers = nil
	for _, s := range settlers {
		s.dropSettlement()
	}
	// App.shutdown calls clearSettled after closing all windows; stop remaining
	// App.after timers here as well as in Headless.pump teardown.
	a.stopAfterTimers()
}

func (a *App) runNextSettled() {
	e, ok := a.popSettled()
	if !ok {
		return
	}
	e.run()
}

// OpenFileOptions configure OpenFiles.
type OpenFileOptions struct {
	Title       string   // panel title
	Multiple    bool     // allow choosing more than one item
	Directories bool     // choose directories instead of files
	Suffixes    []string // e.g. ".log"; empty allows all
	// Parent attaches the native file panel to an owning window (sheet on
	// macOS, owner on Windows and Linux where supported). Passing a closed
	// window or one from another App fails via the callback without opening a
	// panel.
	Parent *Window
}

// OpenFiles shows the native open panel; done runs asynchronously on the UI
// thread with the chosen handles (nil when canceled by the user). Canceling
// ctx (or closing opts.Parent) cancels the panel if open and reports
// ErrCanceled.
func (a *App) OpenFiles(ctx context.Context, opts OpenFileOptions, done func(files []FileHandle, err error)) {
	parentRT, err := a.validateParent(opts.Parent)
	if err != nil {
		if done != nil {
			a.post(func() { done(nil, err) })
		}
		return
	}
	if ctx != nil && ctx.Err() != nil {
		if done != nil {
			a.post(func() { done(nil, ErrCanceled) })
		}
		return
	}
	if a.plat == nil {
		if done != nil {
			a.post(func() { done(nil, ErrUnsupported) })
		}
		return
	}
	panelCtx, parentPlat, finish := a.beginFilePanel(ctx, parentRT, func() {
		if done != nil {
			a.post(func() { done(nil, ErrCanceled) })
		}
	})
	a.plat.OpenFiles(panelCtx, platform.OpenOptions{
		Title: opts.Title, Multiple: opts.Multiple, Directories: opts.Directories, AllowedSuffixes: opts.Suffixes,
		Appearance: a.resolvedWindowAppearance(), Parent: parentPlat,
	}, func(paths []string, err error) {
		defer a.leaveUIThread(a.enterUIThread())
		finish(func() {
			if done == nil {
				return
			}
			var handles []FileHandle
			if err == nil && len(paths) > 0 {
				handles = make([]FileHandle, 0, len(paths))
				for _, p := range paths {
					if p != "" {
						handles = append(handles, LocalFile(p))
					}
				}
			}
			done(handles, err)
		})
	})
}

// SaveFileOptions configure SaveFile.
type SaveFileOptions struct {
	Title    string   // panel title
	Name     string   // proposed file name, e.g. "export.csv"
	Dir      string   // initial directory; empty: the platform's choice
	Suffixes []string // e.g. ".csv"; empty allows any name
	// Parent attaches the native save panel to an owning window. Passing a
	// closed window or one from another App fails via the callback without
	// opening a panel.
	Parent *Window
}

// SaveFile shows the native save panel; done runs asynchronously on the UI
// thread with the chosen handle (nil when canceled by the user). Canceling
// ctx (or closing opts.Parent) closes the panel and reports ErrCanceled.
func (a *App) SaveFile(ctx context.Context, opts SaveFileOptions, done func(file FileHandle, err error)) {
	parentRT, err := a.validateParent(opts.Parent)
	if err != nil {
		if done != nil {
			a.post(func() { done(nil, err) })
		}
		return
	}
	if ctx != nil && ctx.Err() != nil {
		if done != nil {
			a.post(func() { done(nil, ErrCanceled) })
		}
		return
	}
	if a.plat == nil {
		if done != nil {
			a.post(func() { done(nil, ErrUnsupported) })
		}
		return
	}
	panelCtx, parentPlat, finish := a.beginFilePanel(ctx, parentRT, func() {
		if done != nil {
			a.post(func() { done(nil, ErrCanceled) })
		}
	})
	a.plat.SaveFile(panelCtx, platform.SaveOptions{
		Title: opts.Title, Name: opts.Name, Directory: opts.Dir, AllowedSuffixes: opts.Suffixes,
		Appearance: a.resolvedWindowAppearance(), Parent: parentPlat,
	}, func(path string, err error) {
		defer a.leaveUIThread(a.enterUIThread())
		finish(func() {
			if done == nil {
				return
			}
			var handle FileHandle
			if err == nil && path != "" {
				handle = LocalFile(path)
			}
			done(handle, err)
		})
	})
}

// beginFilePanel registers an open/save file panel on either parentRT (blocking
// its ancestor chain) or a.unownedModalFilePanels (when parentRT == nil).
// OpenFiles/SaveFile and their platform completion callbacks run on the UI
// thread, so counter updates and syncModalState execute without locks; once
// guards against duplicate completion when parent cancellation races with a
// native callback.
func (a *App) beginFilePanel(ctx context.Context, parentRT *windowRuntime, onParentCancel func()) (context.Context, platform.Window, func(func())) {
	var once sync.Once
	if parentRT == nil {
		a.unownedModalFilePanels++
		return ctx, nil, func(run func()) {
			once.Do(func() {
				if a.unownedModalFilePanels > 0 {
					a.unownedModalFilePanels--
				}
				if run != nil {
					run()
				}
			})
		}
	}
	base := ctx
	if base == nil {
		base = context.Background()
	}
	panelCtx, cancelPanel := context.WithCancel(base)
	parentRT.modalFilePanels++
	var cancelID int
	finish := func(run func()) {
		once.Do(func() {
			cancelPanel()
			parentRT.unregisterFilePanelCancel(cancelID)
			if parentRT.modalFilePanels > 0 {
				parentRT.modalFilePanels--
			}
			a.syncModalState()
			if run != nil {
				run()
			}
		})
	}
	cancelID = parentRT.registerFilePanelCancel(func() {
		finish(onParentCancel)
	})
	a.syncModalState()
	return panelCtx, parentRT.plat, finish
}

// ClearWebsiteData removes all cookies, storage and caches from the shared
// persistent WebView store. It does not affect Ephemeral WebViews. If done is
// non-nil, it is called once on the UI thread, asynchronously on native
// platforms and immediately with nil in headless mode. Unsupported platforms
// report an unsupported error.
func (a *App) ClearWebsiteData(done func(error)) {
	if a.plat == nil {
		a.websiteDataClearCalls++
		if done != nil {
			done(nil)
		}
		return
	}
	if store, ok := a.plat.(platform.WebsiteData); ok {
		if done == nil {
			done = func(error) {}
		}
		store.ClearWebsiteData(done)
	} else if done != nil {
		a.plat.Post(func() { done(platform.ErrUnsupported) })
	}
}

// ReducedMotion reports whether the app uses reduced motion. It follows
// the system preference unless overridden by SetReducedMotionOverride.
func (a *App) ReducedMotion() bool { return a.motionMode() != platform.MotionFull }

func (a *App) motionMode() platform.MotionMode {
	switch a.motionPref {
	case -1:
		return platform.MotionFull
	case 1:
		if a.plat == nil {
			return platform.MotionInstant
		}
		return a.plat.MotionMode(true)
	default:
		return a.systemMotion
	}
}

// animationMode also accounts for deterministic headless screenshots.
func (a *App) animationMode() platform.MotionMode {
	if a.instantHeadless {
		return platform.MotionInstant
	}
	return a.motionMode()
}

func (a *App) handleMotionModeTransition(before, mode platform.MotionMode) {
	if mode == before {
		return
	}
	if mode > before {
		a.movementVersion++
		if mode == platform.MotionInstant {
			a.allMotionVersion++
		}
		for _, s := range a.motionSettlers {
			s.finishSuppressedMotion()
		}
		a.reconcileAnimatedWakes()
	}
	a.markWindowsDirty()
}

func (a *App) motionModeChanged(before platform.MotionMode) {
	a.syncPrefValues()
	a.handleMotionModeTransition(before, a.motionMode())
}

// MenuRole classifies a top-level Menu on platforms with standard system
// menus (such as macOS). Each role may appear at most once in App.SetMenus.
// MenuRole is independent of the semantic Role of an element.
type MenuRole uint8

const (
	// MenuRoleNone keeps the menu as a plain top-level menu.
	MenuRoleNone MenuRole = iota
	// MenuRoleEdit marks the application's Edit menu on macOS so no default
	// Edit menu is inserted.
	MenuRoleEdit
	// MenuRoleWindow registers the menu as the macOS Window menu (AppKit
	// appends open windows to it) so no default Window menu is inserted.
	MenuRoleWindow
	// MenuRoleHelp registers the menu as the macOS Help menu (retained even
	// when empty so macOS inserts the Help search field).
	MenuRoleHelp
)

// Menu is a top-level menu of the application menu bar.
type Menu struct {
	Title string
	Items []MenuItem
	Role  MenuRole
}

// MenuItemRole identifies a standard command or macOS application menu slot
// for an ordinary leaf item directly inside a top-level menu. Roles do not
// assign shortcuts automatically: set Keys explicitly (for example "mod-," on
// MenuItemRoleSettings). When Title is empty on a standard command or
// application slot, SetMenus and MenuBar fill it from App.Strings. MenuItemRole
// is independent of the semantic Role of an element.
type MenuItemRole uint8

const (
	// MenuItemRoleNone keeps the item in its original menu with no special role.
	MenuItemRoleNone MenuItemRole = iota
	// MenuItemRoleAbout places the item at the top of the macOS application menu.
	MenuItemRoleAbout
	// MenuItemRoleSettings places the item in the macOS application menu after About.
	MenuItemRoleSettings
	// MenuItemRoleHide replaces the default Hide item in the macOS application menu.
	MenuItemRoleHide
	// MenuItemRoleHideOthers replaces the default Hide Others item in the macOS application menu.
	MenuItemRoleHideOthers
	// MenuItemRoleShowAll replaces the default Show All item in the macOS application menu.
	MenuItemRoleShowAll
	// MenuItemRoleQuit replaces the default Quit item in the macOS application menu.
	MenuItemRoleQuit
	// MenuItemRoleUndo maps to Undo (macOS undo: responder action; text edit role elsewhere).
	MenuItemRoleUndo
	// MenuItemRoleRedo maps to Redo (macOS redo: responder action; text edit role elsewhere).
	MenuItemRoleRedo
	// MenuItemRoleCut maps to Cut (macOS cut: responder action; text edit role elsewhere).
	MenuItemRoleCut
	// MenuItemRoleCopy maps to Copy (macOS copy: responder action; text edit role elsewhere).
	MenuItemRoleCopy
	// MenuItemRolePaste maps to Paste (macOS paste: responder action; text edit role elsewhere).
	MenuItemRolePaste
	// MenuItemRoleSelectAll maps to Select All (macOS selectAll: responder action; text edit role elsewhere).
	MenuItemRoleSelectAll
	// MenuItemRoleMinimize maps to macOS performMiniaturize:.
	MenuItemRoleMinimize
	// MenuItemRoleZoom maps to macOS performZoom:.
	MenuItemRoleZoom
	// MenuItemRoleCloseWindow maps to macOS performClose:.
	MenuItemRoleCloseWindow
	// MenuItemRoleBringAllToFront maps to macOS arrangeInFront:.
	MenuItemRoleBringAllToFront
	// MenuItemRoleFullScreen maps to macOS toggleFullScreen:.
	MenuItemRoleFullScreen
)

// MenuItem is an entry of the menu bar (SetMenus), of a popup menu
// (DivElement.ContextMenu, ButtonElement.Menu, TextElement.Menu) or of a
// tray menu (TrayOptions.Menu).
// Use MenuCheckboxItem for a checkable item, MenuRadioGroup for a mutually
// exclusive group of choices, MenuSection for a non-interactive section
// heading, and MenuSubmenu to construct a submenu concisely.
// Choosing an item of the native menu bar dispatches Action from the
// focused element of the active window. MenuBar dispatches it from the
// focused element of its own window. Shortcuts also work in windows
// without a menu bar. Use MenuSeparator for a separator.
type MenuItem struct {
	Title       string
	Subtitle    string       // secondary description line (self-drawn menus; exposed as semantic description)
	Keys        string       // shortcut, e.g. "mod-n"; display only in popup menus; hint and native menu shortcut only in tray menus (not a global/window key binding)
	Icon        IconSource   // optional leading icon (self-drawn menus; IconName implements IconSource directly)
	Action      ActionCall   // dispatched when chosen (from the opener in popup menus)
	Role        MenuItemRole // standard role in the native menu bar and MenuBar
	Separator   bool         // a separator line instead of an item
	Destructive bool         // danger emphasis (self-drawn menus)

	OnSelect func(cx *Cx) // popup menus only (Agents need Mutate, like OnClick)
	Disabled bool         // shown dimmed; cannot be chosen
	Items    []MenuItem   // a submenu instead of an action (nested up to 8 levels)
	ID       string       // drawn menu element ID (default "item<N>", N the list index)

	// Unexported state for projected items, section headers and radio groups.
	kind         menuItemKind
	checked      bool
	busy         bool
	private      bool
	section      bool
	buildErr     string
	group        *menuRadioGroup // unexpanded MenuRadioGroup entry
	radioGroup   *menuRadioGroup // expanded radio item's owning group identity
	radioGroupID string          // expanded radio item's group ID prefix
	radioIndex   int             // expanded radio item's zero-based position in its group
	radioCount   int             // expanded radio item's group size
	srcIndex     int             // 1-based source slice index when flattened; 0 uses current index
}

// MenuSeparator is a separator line in a menu's item list.
var MenuSeparator = MenuItem{Separator: true}

// SetMenus replaces the application's menus and their key bindings. On macOS,
// ui builds the application menu and fills missing Edit and Window menus
// from App.Strings unless the caller supplies MenuRoleEdit or MenuRoleWindow
// with surviving items. Default menus precede MenuRoleHelp, if present; the
// supplied menus otherwise keep their order. Items with application-menu item
// roles (MenuItemRoleAbout, MenuItemRoleSettings, MenuItemRoleHide,
// MenuItemRoleHideOthers, MenuItemRoleShowAll, MenuItemRoleQuit) move into the
// macOS application menu and replace the corresponding defaults. Use each
// MenuRole and MenuItemRole at most once, and apply MenuItemRole only on a
// direct ordinary leaf item of a top-level menu.
//
// Only shortcuts with Command or Control are given to AppKit, which handles
// them before the focused text field. Disabled items keep those shortcuts
// for display and can consume the key without dispatching an action.
//
// Windows shows a native menu bar on each window unless it was created with
// WindowOptions.NoMenuBar or TitleBarOverlay. Calling SetMenus with no menus
// removes Windows menu bars (while macOS keeps default application, Edit, and
// Window menus). Place MenuBar in a window's content to show these menus where
// it has no native menu bar. On Windows native menus and inside MenuBar, edit
// command roles (MenuItemRoleUndo..MenuItemRoleSelectAll) without Action edit
// the focused text field or selectable text.
//
// On Windows and platforms without a native menu bar, item shortcuts run
// as key bindings after those of BindKeys. A submenu parent ignores Action
// and Keys. Empty submenus are disabled. Disabled items and descendants of
// disabled parents have no bindings. Call SetMenus again when state changes.
// Use MenuCheckboxItem for checkable items and MenuRadioGroup with Action for
// mutually exclusive choices; a radio group using OnSelect in SetMenus is
// reported as an error and its callbacks are dropped.
// Invalid Keys, roles, submenu nesting beyond 8 levels and invalid checkbox
// or radio group items are returned as errors and reported to OnError. Invalid
// bindings, roles, deeper Items and invalid group fields are ignored. An item
// with an invalid role keeps its original placement.
func (a *App) SetMenus(menus ...Menu) error {
	var errs []error
	report := func(err error) { errs = append(errs, err) }
	a.menus = slices.Clone(menus)
	a.menusInstalled = true
	a.menuGen++
	a.menuBindings = nil
	var rawPlat []platform.Menu
	calls := map[string]ActionCall{}
	editRoles := map[string]MenuItemRole{}
	seenMenuRoles := make(map[MenuRole]bool)
	seenItemRoles := make(map[MenuItemRole]bool)
	seenMenuActions := make(map[string]*actionMeta)
	str := a.resolvedStrings()
	appName := a.macAppName()
	isMacHost := hasApplicationMenu(a.plat)
	for i := range a.menus {
		m := &a.menus[i]
		if m.Role != MenuRoleNone {
			role := m.Role.label()
			var reason string
			switch {
			case !m.Role.valid():
				reason = fmt.Sprintf("unknown menu role %d", m.Role)
			case seenMenuRoles[m.Role]:
				reason = "duplicate menu role " + role
			}
			if reason != "" {
				report(fmt.Errorf("ui: menu %q: %s", m.Title, reason))
				m.Role = MenuRoleNone
			} else {
				seenMenuRoles[m.Role] = true
			}
		}
		menuTitle := menuTitleText(m.Title, m.Role, str)
		items := menuBarItems(m.Items, menuTitle, 0, seenItemRoles, report)
		a.validateMenuActions(items, seenMenuActions, report)
		m.Items = items
		native := a.prepareMenuItems(items, menuTitle, fmt.Sprintf("m%d", i), false, str, appName, isMacHost, calls, editRoles, report)
		rawPlat = append(rawPlat, platform.Menu{Title: menuTitle, Role: m.Role.platformRole(), Items: native})
	}
	pm := rawPlat
	if isMacHost {
		pm = buildMacMenuPlan(a.menus, rawPlat, str, appName).menus
	}
	a.syncMenuActions(seenMenuActions)
	a.eachRuntime(func(w *windowRuntime) {
		w.leaveMenuBar()
		for _, e := range w.views {
			if e.windowDeps&viewDepMenuBar != 0 {
				w.dirtyViewBy(e, causeMenuBar)
				w.markDirty()
			}
		}
	})
	if a.plat != nil {
		a.plat.SetMenus(pm, func(id string) {
			defer a.leaveUIThread(a.enterUIThread())
			if call := calls[id]; call != nil {
				if w := a.dispatchWindow(); w != nil {
					w.dispatchNativeMenu(isMacHost, func() { a.reportError(w.dispatchMenuItem(call)) })
				} else if !a.isAppDispatchBlocked() {
					a.reportError(a.dispatchApp(call))
				}
				return
			}
			if role, ok := editRoles[id]; ok {
				if w := a.dispatchWindow(); w != nil {
					w.dispatchNativeMenu(isMacHost, func() { w.runEditMenuRole(role) })
				}
			}
		})
	}
	for _, err := range errs {
		a.reportError(err)
	}
	return errors.Join(errs...)
}

func (a *App) validateMenuActions(items []MenuItem, seen map[string]*actionMeta, report func(error)) {
	for i := range items {
		it := &items[i]
		if it.Separator || it.section {
			continue
		}
		if it.group != nil {
			for j := range it.group.options {
				opt := &it.group.options[j]
				if err := a.checkScopedAction(actionMetaOfCall(opt.item.Action), skipMenusSource, seen); err != nil {
					report(err)
					opt.item.Action = nil
					opt.item.Disabled = true
				}
			}
			continue
		}
		if it.Items != nil {
			if len(it.Items) > 0 {
				a.validateMenuActions(it.Items, seen, report)
			}
			continue
		}
		if it.Action != nil {
			if err := a.checkScopedAction(actionMetaOfCall(it.Action), skipMenusSource, seen); err != nil {
				report(err)
				it.Action = nil
				it.Disabled = true
			}
		}
	}
}

// A menu shortcut invokes either an action or a built-in edit command.
type menuKeyBinding struct {
	keys Keystroke
	call ActionCall
	edit MenuItemRole
}

// prepareMenuItems builds the native menu and registers shortcuts in menu order.
func (a *App) prepareMenuItems(items []MenuItem, path, prefix string, disabled bool, str *Strings, appName string, isMacHost bool, calls map[string]ActionCall, editRoles map[string]MenuItemRole, report func(error)) []platform.MenuItem {
	out := make([]platform.MenuItem, len(items))
	for i, it := range items {
		id := fmt.Sprintf("%s.%d", prefix, i)
		itemTitle := menuItemTitleText(it.Title, it.Role, str, appName)
		itemPath := path + " > " + itemTitle
		entryID := id
		if isMacHost && it.Role != MenuItemRoleNone && it.Action == nil {
			entryID = ""
		}
		entry := platform.MenuItem{ID: entryID, Title: itemTitle, Kind: it.platformKind(), Separator: it.Separator, Disabled: disabled || it.Disabled || it.section, Checked: it.checked, Role: it.Role.platformRole()}
		switch {
		case it.Separator || it.section:
		case it.Items != nil:
			entry.Items = a.prepareMenuItems(it.Items, itemPath, id, entry.Disabled, str, appName, isMacHost, calls, editRoles, report)
		default:
			if it.Action != nil && !entry.Disabled {
				calls[id] = it.Action
			} else if !isMacHost && it.Action == nil && it.Role.isEditRole() && !entry.Disabled {
				editRoles[id] = it.Role
			}
			if it.Keys != "" {
				k, err := parseKeystroke(it.Keys)
				if err != nil {
					report(fmt.Errorf("ui: menu item %q: %w", itemPath, err))
				} else {
					entry.KeyLabel = a.KeystrokeLabel(k)
					// Keep plain keys and Option shortcuts available to text fields.
					if hasNativeMenuKey(k) {
						entry.Key = it.Keys
					}
					if call, edit := calls[id], editRoles[id]; call != nil || edit != MenuItemRoleNone {
						a.menuBindings = append(a.menuBindings, menuKeyBinding{keys: k, call: call, edit: edit})
					}
				}
			}
		}
		out[i] = entry
	}
	return out
}

// dispatchMenuItem dispatches a menu bar action from the window's focused
// element, or from its root when nothing has focus.
func (w *windowRuntime) dispatchMenuItem(call ActionCall) error {
	if w.isModalBlocked() {
		return errModalBlocked{call.actionName()}
	}
	from := w.focusedNode()
	if from == nil {
		from = w.rootElement()
	}
	return w.dispatchIndirect(from, call)
}

// dispatchWindow picks the target window for menu bar or tray actions, never
// returning a modal-blocked window and refusing to fall back to a blocked
// a.windows[0].
func (a *App) dispatchWindow() *windowRuntime {
	for _, w := range a.windows {
		if w.winActive.value && !w.closed && !w.isModalBlocked() {
			return w
		}
	}
	if appModal := a.activeAppModal(); appModal != nil {
		if top := a.topmostModalTarget(appModal); top != nil && !top.closed && !top.isModalBlocked() {
			return top
		}
		return nil
	}
	for _, w := range a.windows {
		if !w.closed && !w.isModalBlocked() {
			return w
		}
	}
	return nil
}

// activeRuntime includes the tray panel, unlike ActiveWindow.
func (a *App) activeRuntime() *windowRuntime {
	var active *windowRuntime
	a.eachRuntime(func(w *windowRuntime) {
		if w.winActive.value && !w.closed {
			active = w
		}
	})
	return active
}

// Blur outside the traversal: callbacks can close windows, hide the
// destination or transfer focus themselves.
func (a *App) activateRuntime(target *windowRuntime) {
	if old := a.activeRuntime(); old != nil && old != target {
		(*platformHandler)(old).FocusChanged(false)
		if a.activeRuntime() != nil {
			return
		}
	}
	if !target.isClosingOrClosed() && !target.hidden && !target.isModalBlocked() && !a.closingOrFatal() {
		(*platformHandler)(target).FocusChanged(true)
	}
}

func (a *App) window(id string) *windowRuntime {
	if id == "" {
		if len(a.windows) > 0 {
			return a.windows[0]
		}
		return nil
	}
	for _, w := range a.windows {
		if w.id == id {
			return w
		}
	}
	for _, t := range a.trays {
		if t.panel != nil && t.panel.rt != nil && !t.panel.rt.closed && t.panel.rt.id == id {
			return t.panel.rt
		}
	}
	return nil
}
