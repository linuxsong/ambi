//go:build darwin && !ios && arm64

package darwin

import (
	"errors"
	"math"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"

	"github.com/linuxsong/ambi/internal/platform"
)

// window implements platform.Window. All fields are main-thread only.
type window struct {
	app *app
	h   platform.Handler

	nsWindow      objc.ID // NSWindow
	view          objc.ID // AmbiPlatformView, the content view
	delegate      objc.ID // AmbiWindowDelegate: window/text delegate, frame target
	viewLayer     objc.ID // backing CALayer of view
	layer         objc.ID // delegate-isolated child CAMetalLayer for wgpu-native
	layerDelegate objc.ID // AmbiMetalLayerDelegate (thread-safe occlusion/action proxy)
	windowPresentationState

	ready            bool // creation finished; handler callbacks allowed
	closed           bool // windowWillClose seen; no handler callbacks afterwards
	destroyPending   bool // teardown finished; finalize waits for destroyHolds to reach zero
	destroyed        bool // finalize has released native objects
	destroyHolds     atomic.Int32
	offThreadSurface bool // true while render thread owns CAMetalLayer.drawableSize

	hidden bool // ordered out by Hide or created hidden

	// Geometry constraints and minimal state machine (ADR-066, D2565).
	minWidth, minHeight       float64 // normalized logical; 0 = unset
	maxWidth, maxHeight       float64 // normalized logical; 0 = unset
	resizable                 bool
	kind                      platform.WindowKind
	modality                  platform.WindowModality
	nativeSheet               bool // immutable creation-time flag; survives parent detach on close
	attach                    windowAttachState
	sheetHeld                 bool
	pendingReveal             bool
	pendingHideNotify         bool
	modalBlocked              bool
	modalBlockScope           platform.ModalBlockScope
	windowLevelDemoted        bool
	savedWindowLevel          int32
	parent                    *window
	children                  []*window
	normalWidth, normalHeight float64              // last normal user content size
	restoreFrame              optionalRect         // valid iff Ambi-maximized; preserved across full screen/minimize/hide
	beforeFullScreenFrame     optionalRect         // saved before entering native full screen; cleared on exit
	phase                     darwinGeometryPhase  // persistent full-screen phase only
	applyingTarget            optionalRect         // expected target frame valid while a programmatic zoom is in flight
	firstShow                 darwinFirstShowScope // orthogonal scope for first-show Activate
	liveResizeStart           optionalRect         // frame recorded on windowWillStartLiveResize while live-resizing
	pendingAction             pendingWindowAction  // initial show target, queued transition request, or pending Hide
	reportedState             platform.WindowState
	pendingPlacement          string            // validated opaque placement awaiting first show when created Hidden
	placement                 macSavedPlacement // latest validated normal-state placement
	hasPlacement              bool              // true once placement holds a valid snapshot
	lastDisplayID             string            // latest canonical display ID reported for this window
	displaySyncQueued         bool

	width, height, scale float64 // last reported logical size and scale
	titleBar             *overlayTitleBar

	frameRequested         bool
	inFrame                bool
	pendingResetPrediction bool
	cachedOcclusion        atomic.Uint64
	occlusionArgs          [2]uintptr // reusable receiver and selector for SyscallN
	link                   objc.ID    // CADisplayLink from -[NSView displayLinkWithTarget:selector:]
	linkPaused             bool
	linkFiring             bool // display link ticked since last pause/fallback
	frameTimerState

	cursor        platform.Cursor
	pointerInside bool
	buttons       platform.PointerButtons
	focusReported bool
	extDragActive bool
	scrolling     gesturePairing // trackpad scroll (scroll)
	pinching      gesturePairing // trackpad pinch (magnify)

	ime         imeState
	secureInput bool // this window enabled secure keyboard input (updateSecureInput)
	ax          axState
	accessKit   *accessKitWindow

	webHosts                          map[string]*webHost
	failedHosts                       map[string]webHostFailure
	failedHostGen                     uint64 // monotonic across removal and reuse of a host ID
	webOrder                          []*webHost
	webTransaction                    bool
	watchingWebFocus, settingWebFocus bool
	observedWebFocus                  *webHost

	keyCapture bool       // SetKeyCapture: take menu key equivalents as key presses
	panel      *trayPanel // non-nil when backing a TrayPanel
}

var _ platform.Window = (*window)(nil)
var _ platform.Occlusion = (*window)(nil)
var _ platform.DeferredDestroy = (*window)(nil)
var _ platform.OffThreadSurfaceOwner = (*window)(nil)

// forceTimerFrames makes new windows use the NSTimer frame fallback instead
// of the NSView display link (tests).
var forceTimerFrames bool

const (
	styleTitled         = 1 << 0
	styleClosable       = 1 << 1
	styleMiniaturizable = 1 << 2
	styleResizable      = 1 << 3
	styleFullScreen     = 1 << 14
	backingBuffered     = 2

	trackingEnteredExited = 0x01
	trackingMouseMoved    = 0x02
	trackingActiveAlways  = 0x80
	trackingInVisibleRect = 0x200

	occlusionVisible = 1 << 1 // NSWindowOcclusionStateVisible

	eventTypeKeyDown = 10 // NSEventTypeKeyDown

	layerContentsPlacementTopLeft = 11 // NSViewLayerContentsPlacementTopLeft
)

func newWindow(a *app, opts platform.WindowOptions, h platform.Handler) (*window, error) {
	parent, err := validateWindowCreationOptions(a, opts)
	if err != nil {
		return nil, err
	}
	cw, ch, _, _, _, _ := macNormalizeInitialWindowGeometry(opts)
	winClass := objc.ID(clsWindow)
	style := uint64(styleTitled | styleClosable)
	switch opts.Kind {
	case platform.WindowKindUtility:
		winClass = objc.ID(clsUtilityPanel)
		style |= styleUtilityWindow
	case platform.WindowKindDialog:
		// Dialog omits miniaturize by default.
	default:
		style |= styleMiniaturizable
	}
	if opts.Resizable {
		style |= styleResizable
	}
	isSheet := isNativeSheetOptions(parent, opts.Kind, opts.Modal)
	if opts.TitleBar == platform.TitleBarOverlay && !isSheet {
		style |= styleFullSizeContentView
	}
	rect := nsRect{Size: nsSize{W: float64(cw), H: float64(ch)}}
	nsWin := send(send(winClass, "alloc"), "initWithContentRect:styleMask:backing:defer:",
		rect, style, uint64(backingBuffered), false)
	if nsWin == 0 {
		return nil, errors.New("darwin: NSWindow creation failed")
	}
	send(nsWin, "setReleasedWhenClosed:", false)
	send(nsWin, "setTabbingMode:", int64(2)) // NSWindowTabbingModeDisallowed
	configureKindAndMenuExclusion(nsWin, opts, parent)
	setWindowAppearance(nsWin, opts.Appearance)
	return initWindow(a, nsWin, rect, opts, parent, nil, h)
}

func initWindow(a *app, nsWin objc.ID, rect nsRect, opts platform.WindowOptions, parent *window, panel *trayPanel, h platform.Handler) (*window, error) {
	viewClass := clsView
	axDisabled := accessibilityDisabled()
	accessKitLibrary := loadWindowAccessKit()
	if accessKitLibrary != nil {
		viewClass = clsAccessKitView
	}
	view := send(send(objc.ID(viewClass), "alloc"), "initWithFrame:", rect)
	if view == 0 {
		send(nsWin, "release")
		return nil, errors.New("darwin: content view creation failed")
	}
	_, _, minW, minH, maxW, maxH := macNormalizeInitialWindowGeometry(opts)
	w := &window{
		app: a, h: h, nsWindow: nsWin, view: view, panel: panel,
		minWidth: float64(minW), minHeight: float64(minH),
		maxWidth: float64(maxW), maxHeight: float64(maxH),
		resizable: opts.Resizable, kind: opts.Kind, modality: opts.Modal,
		nativeSheet: isNativeSheetOptions(parent, opts.Kind, opts.Modal),
		normalWidth: rect.Size.W, normalHeight: rect.Size.H,
		ax: axState{disabled: axDisabled},
	}
	w.occlusionArgs = [2]uintptr{uintptr(nsWin), uintptr(selOcclusionState)}
	viewWindows[view] = w
	// Layer-backed: -makeBackingLayer supplies a plain CALayer as viewLayer;
	// mount a delegate-isolated child CAMetalLayer at zPosition -1 so
	// wgpu-native never calls -[NSView window] / -[NSWindow occlusionState]
	// off the main thread (D1737).
	send(view, "setWantsLayer:", true)
	w.viewLayer = send(view, "layer")
	w.layer = createWindowMetalLayer(panel)
	if w.viewLayer == 0 || w.layer == 0 || !sendBool(w.layer, "isKindOfClass:", class("CAMetalLayer")) {
		delete(viewWindows, view)
		send(view, "release")
		send(nsWin, "release")
		return nil, errors.New("darwin: view has no CAMetalLayer")
	}
	send(w.layer, "retain")
	w.cachedOcclusion.Store(occlusionVisible)
	w.layerDelegate = send(objc.ID(clsMetalLayerDelegate), "new")
	if w.layerDelegate == 0 {
		delete(viewWindows, view)
		send(w.layer, "release")
		send(view, "release")
		send(nsWin, "release")
		return nil, errors.New("darwin: metal layer delegate creation failed")
	}
	metalLayerOcclusions.Store(w.layerDelegate, &w.cachedOcclusion)
	send(w.layer, "setDelegate:", w.layerDelegate)
	// Keep the last drawable unscaled at the top-left while AppKit resizes
	// the layer ahead of the next frame. AppKit derives the backing layer's
	// contentsGravity from the placement, and for the flipped isolated
	// CAMetalLayer child explicit topLeft placement keeps it pinned cleanly.
	send(w.layer, "setContentsGravity:", nsString("topLeft"))
	send(w.layer, "setOpaque:", true)
	send(w.layer, "setZPosition:", float64(-1))
	applyDefaultMetalLayerColorSpace(w.layer)
	if panel != nil {
		send(w.viewLayer, "setCornerRadius:", trayPanelCornerRadius)
		send(w.viewLayer, "setMasksToBounds:", true)
		send(w.layer, "setCornerRadius:", trayPanelCornerRadius)
		send(w.layer, "setMasksToBounds:", true)
	}
	send(w.viewLayer, "insertSublayer:atIndex:", w.layer, uint32(0))
	send(view, "setLayerContentsPlacement:", int64(layerContentsPlacementTopLeft))
	tracking := send(send(class("NSTrackingArea"), "alloc"), "initWithRect:options:owner:userInfo:",
		nsRect{}, uint64(trackingEnteredExited|trackingMouseMoved|trackingActiveAlways|trackingInVisibleRect), view, objc.ID(0))
	send(view, "addTrackingArea:", tracking)
	send(tracking, "release")

	w.delegate = send(objc.ID(clsWindowDelegate), "new")
	delegateWindows[w.delegate] = w
	w.attachToParentModel(parent)
	send(nsWin, "setContentView:", view)
	w.registerExternalDragTypes()
	send(nsWin, "setDelegate:", w.delegate)
	if panel == nil {
		nsWindows[nsWin] = w
		send(nsWin, "setTitle:", nsString(opts.Title))
		beh := uint64(send(nsWin, "collectionBehavior"))
		beh &^= collectionFullScreenMask
		if w.canFullScreen() {
			beh |= collectionFullScreenPrimary
		} else if parent != nil || opts.Kind == platform.WindowKindUtility {
			beh |= collectionFullScreenAuxiliary
		} else {
			beh |= collectionFullScreenNone
		}
		send(nsWin, "setCollectionBehavior:", beh)
		if opts.TitleBar == platform.TitleBarOverlay && !w.usesNativeSheet() {
			w.configureOverlay(opts)
		}
		w.applySizeLimits()
	}
	send(nsWin, "setInitialFirstResponder:", view)
	send(nsWin, "makeFirstResponder:", view)
	if accessKitLibrary != nil {
		w.accessKit = &accessKitWindow{}
		w.accessKit.adapter = accessKitLibrary.NewAdapter(uintptr(view), false,
			msgF64(nsWin, sel("backingScaleFactor")), h, a.Post, w.activateAccessKit)
	}
	w.setupFrames()
	if panel != nil || opts.Hidden {
		w.hidden = true
		w.pendingReveal = false
		if panel == nil {
			if _, ok := decodeMacPlacement(opts.Placement); ok {
				w.pendingPlacement = opts.Placement
			}
			// Clamp initial hidden size against target/primary work area while keeping system center until first show.
			displays, _, _ := w.displaysForScreen(0)
			if len(displays) > 0 {
				clamped := macResolveRestorePlacement(
					w.pendingPlacement,
					float32(w.normalWidth), float32(w.normalHeight),
					float32(w.minWidth), float32(w.minHeight),
					float32(w.maxWidth), float32(w.maxHeight),
					w.frameInsets(), displays,
				)
				w.applySizeLimitsOnScreen(clamped.DisplayIndex)
				if clamped.ContentWidth > 0 && clamped.ContentHeight > 0 &&
					(math.Abs(float64(clamped.ContentWidth)-w.normalWidth) > 0.5 ||
						math.Abs(float64(clamped.ContentHeight)-w.normalHeight) > 0.5) {
					w.normalWidth = float64(clamped.ContentWidth)
					w.normalHeight = float64(clamped.ContentHeight)
					desired := msgRectToRect(nsWin, sel("frameRectForContentRect:"),
						nsRect{Size: nsSize{W: w.normalWidth, H: w.normalHeight}})
					msgSetFrame(nsWin, sel("setFrame:display:"), desired, false)
				}
			}
			if !w.usesNativeSheet() {
				desired := msgRect(nsWin, sel("frame"))
				if target, ok := w.parentCenterTargetFrame(desired.Size); ok {
					msgSetFrame(nsWin, sel("setFrame:display:"), target, false)
				} else {
					send(nsWin, "center")
				}
				pinDiagnosticScreen(nsWin)
			}
			switch macNormalizeInitialState(opts) {
			case platform.WindowStateMaximized:
				w.pendingAction = pendingMaximize
			case platform.WindowStateFullScreen:
				w.pendingAction = pendingEnterFullScreen
			}
		}
	} else if w.usesNativeSheet() {
		w.applySizeLimits()
		desired := msgRectToRect(nsWin, sel("frameRectForContentRect:"),
			nsRect{Size: nsSize{W: w.normalWidth, H: w.normalHeight}})
		msgSetFrame(nsWin, sel("setFrame:display:"), desired, false)
		w.reconcileNativeAttachment()
	} else {
		w.applyRestorePlacementBeforeShow(opts.Placement, false)
		if blocker := a.higherPriorityModalBlockerFor(w); blocker != nil {
			w.syncUtilityLevelForModalScope(platform.ModalBlockAppExternal)
			w.orderNonActivatingBelow(blocker)
		} else if a.filePanels[0] != nil {
			w.syncUtilityLevelForModalScope(platform.ModalBlockAppExternal)
			send(nsWin, "orderFront:", objc.ID(0))
		} else {
			send(nsWin, "makeKeyAndOrderFront:", objc.ID(0))
			activateApp(a.nsApp)
		}
		w.reconcileNativeAttachment()
		switch macNormalizeInitialState(opts) {
		case platform.WindowStateMaximized:
			w.applyDirectionalMaximized(true, optionalRect{})
		case platform.WindowStateFullScreen:
			w.pendingAction = pendingEnterFullScreen
		}
	}
	w.syncOcclusion()

	// Showing may move the window to another screen; whatever size results
	// is the baseline the caller reads through Size.
	w.width, w.height, w.scale = w.measure()
	if panel == nil && !w.restoreFrame.valid && w.width > 0 && w.height > 0 {
		w.normalWidth, w.normalHeight = w.width, w.height
	}
	w.reportedState = w.currentState()
	if panel == nil && !w.hidden {
		w.refreshPlacement()
	}
	if panel == nil {
		w.refreshDisplayOwnership(false)
	}
	w.syncLayer(w.width, w.height, w.scale)
	if w.titleBar != nil {
		w.startTitleBarObservation()
	}
	w.ready = true
	if panel == nil && w.pendingAction == pendingEnterFullScreen && !w.hidden {
		a.Post(w.applyPendingAction)
	}
	if panel == nil {
		// Native focus notifications during creation were suppressed so the
		// handler never runs before NewWindow returns; report the state now.
		a.Post(func() {
			if w.live() {
				w.reportFocus(sendBool(w.nsWindow, "isKeyWindow"))
			}
		})
	}
	if panel == nil {
		w.registerPresentation()
	}
	a.trackWindow(w)
	if panel == nil && !w.hidden && w.modality == platform.WindowModalityApplication {
		a.reconcileAppModalUtilityLevels()
	}
	return w, nil
}

func (w *window) live() bool { return w.ready && !w.closed }

// applyMetalLayerColorSpace assigns the named CGColorSpace to a CAMetalLayer
// and releases the owned handle immediately because CAMetalLayer retains it.
func applyMetalLayerColorSpace(layer, name uintptr, create func(uintptr) uintptr, release func(uintptr)) {
	if layer == 0 || name == 0 || create == nil || release == nil {
		return
	}
	cs := create(name)
	if cs == 0 {
		return
	}
	defer release(cs)
	send(objc.ID(layer), "setColorspace:", cs)
}

func applyDefaultMetalLayerColorSpace(layer objc.ID) {
	applyMetalLayerColorSpace(uintptr(layer), kCGColorSpaceSRGB, cgColorSpaceCreateWithName, cgColorSpaceRelease)
}

func (w *window) measure() (width, height, scale float64) {
	b := msgRect(w.view, sel("bounds"))
	scale = msgF64(w.nsWindow, sel("backingScaleFactor"))
	if scale <= 0 {
		scale = 1
	}
	return b.Size.W, b.Size.H, scale
}

// syncLayer keeps the isolated child CAMetalLayer's frame, scale, and drawable
// size in step with the view bounds and the backing scale factor.
func (w *window) syncLayer(width, height, scale float64) {
	if w.layer == 0 {
		return
	}
	send(class("CATransaction"), "begin")
	send(class("CATransaction"), "setDisableActions:", true)
	send(w.layer, "setFrame:", nsRect{Size: nsSize{W: width, H: height}})
	if msgF64(w.layer, sel("contentsScale")) != scale {
		send(w.layer, "setContentsScale:", scale)
	}
	if !w.offThreadSurface {
		pw, ph := math.Round(width*scale), math.Round(height*scale)
		if pw >= 1 && ph >= 1 && msgSize(w.layer, sel("drawableSize")) != (nsSize{W: pw, H: ph}) {
			send(w.layer, "setDrawableSize:", nsSize{W: pw, H: ph})
		}
	}
	send(class("CATransaction"), "commit")
	w.syncOcclusion()
}

func (w *window) startLiveResize() {
	if w.closed || w.panel != nil {
		return
	}
	w.liveResizeStart = optionalRect{rect: msgRect(w.nsWindow, sel("frame")), valid: true}
}

func (w *window) endLiveResize() {
	start := w.liveResizeStart
	w.liveResizeStart = optionalRect{}
	if w.closed || w.panel != nil || !w.isGeomIdle() || !start.valid {
		return
	}
	curFrame := msgRect(w.nsWindow, sel("frame"))
	if macLiveResizeChangedSize(start.rect.Size, curFrame.Size) {
		if w.restoreFrame.valid {
			w.restoreFrame = optionalRect{}
		}
		w.captureNormalSize()
		w.reportStateIfChanged()
		if !w.closed {
			w.updateTitleBar()
		}
	}
}

// handleResize reports size or scale changes. It runs inside AppKit's live
// resize loop too; a requested frame is then delivered synchronously so the
// content follows the window edge instead of waiting for the display link.
func (w *window) handleResize() {
	if w.closed || w.view == 0 {
		return
	}
	width, height, scale := w.measure()
	w.syncLayer(width, height, scale)
	if !w.ready {
		return
	}
	if w.isApplyingZoom() || w.phase == phaseRestoringAfterExit {
		// Wait for the transition tail to finish before emitting Resize/State.
		return
	}
	if w.panel == nil && w.isGeomIdle() && !sendBool(w.nsWindow, "isMiniaturized") && width > 0 && height > 0 {
		curFrame := msgRect(w.nsWindow, sel("frame"))
		switch {
		case w.liveResizeStart.valid:
			if macLiveResizeChangedSize(w.liveResizeStart.rect.Size, curFrame.Size) {
				w.restoreFrame = optionalRect{}
				w.normalWidth, w.normalHeight = width, height
			}
		case w.restoreFrame.valid:
			if math.Abs(width-w.width) > 0.5 || math.Abs(height-w.height) > 0.5 {
				stdFrame := w.standardMaximizeFrame(curFrame)
				if !macSizesApproxEqual(curFrame.Size, stdFrame.Size) {
					w.restoreFrame = optionalRect{}
					w.normalWidth, w.normalHeight = width, height
				}
			}
		default:
			w.normalWidth, w.normalHeight = width, height
		}
		w.refreshPlacement()
		w.reportStateIfChanged()
		if w.closed {
			return
		}
	}
	if !w.notifyTitleBarAndResize(width, height, scale, true) {
		return
	}
	if !w.canDeliverSyncFrame() {
		return
	}
	inLive := w.liveResizeStart.valid || sendBool(w.view, "inLiveResize")
	w.tryDeliverSyncFrame(platform.FrameInfo{SyncResize: inLive}, false)
}

func (w *window) Target() platform.SurfaceTarget {
	if w.closed {
		return platform.SurfaceTarget{}
	}
	return platform.SurfaceTarget{
		Kind:       platform.SurfaceMetalLayer,
		MetalLayer: uintptr(w.layer),
		Binder:     w.presentationBinder(),
	}
}

// SetOffThreadSurface implements platform.OffThreadSurfaceOwner.
func (w *window) SetOffThreadSurface(active bool) {
	assertMain("Window.SetOffThreadSurface")
	w.offThreadSurface = active
}

func (w *window) Size() (width, height, scale float32) {
	assertMain("Window.Size")
	if w.closed {
		return float32(w.width), float32(w.height), float32(w.scale)
	}
	fw, fh, fs := w.measure()
	return float32(fw), float32(fh), float32(fs)
}

// VisibleRect implements platform.VisibleArea: the content area inside the
// visible frame of the window's screen (a window dragged partly below the
// screen edge has content there that nobody sees). Only the window's own
// screen is considered.
func (w *window) VisibleRect() (x, y, width, height float32, ok bool) {
	assertMain("Window.VisibleRect")
	if w.closed || w.view == 0 {
		return 0, 0, 0, 0, false
	}
	screen := send(w.nsWindow, "screen")
	if screen == 0 {
		return 0, 0, 0, 0, false
	}
	vf := msgRect(screen, sel("visibleFrame"))
	inWin := msgRectToRect(w.nsWindow, sel("convertRectFromScreen:"), vf)
	// The view is flipped: the converted rect's origin is its top left.
	r := msgConvRect(w.view, sel("convertRect:fromView:"), inWin, 0)
	b := msgRect(w.view, sel("bounds"))
	x0, y0 := math.Max(r.Origin.X, b.Origin.X), math.Max(r.Origin.Y, b.Origin.Y)
	x1 := math.Min(r.Origin.X+r.Size.W, b.Origin.X+b.Size.W)
	y1 := math.Min(r.Origin.Y+r.Size.H, b.Origin.Y+b.Size.H)
	if x1 <= x0 || y1 <= y0 {
		return 0, 0, 0, 0, false
	}
	return float32(x0), float32(y0), float32(x1 - x0), float32(y1 - y0), true
}

func (w *window) SetTitle(title string) {
	assertMain("Window.SetTitle")
	if w.closed {
		return
	}
	withPool(func() { send(w.nsWindow, "setTitle:", nsString(title)) })
	w.scheduleTitleBarUpdate()
}

// SetKeyCapture implements platform.Window: while on, the content view
// takes key equivalents before the main menu (see performKeyEquivalent:).
func (w *window) SetKeyCapture(on bool) {
	assertMain("Window.SetKeyCapture")
	w.keyCapture = on
}

// Activate implements platform.Window. It cancels a pending Hide; a window
// that was leaving full screen for it ends up shown out of full screen.
func (w *window) Activate() {
	assertMain("Window.Activate")
	if w.panel != nil {
		w.panel.ShowAtTray(nil)
		return
	}
	w.showWindow(true)
}

// ShowWithoutActivating implements platform.NonActivatingShowWindow.
func (w *window) ShowWithoutActivating() {
	assertMain("Window.ShowWithoutActivating")
	if w.panel != nil {
		return
	}
	w.showWindow(false)
}

func (w *window) showNativeSheetWindow(activate bool) {
	if w.hasHiddenModalAncestor() {
		return
	}
	wasHidden := w.hidden
	w.hidden = false
	if wasHidden {
		w.pendingReveal = true
	}
	allowActivate := activate && !w.modalBlocked && !w.isSheetAttachBlockedByExternalModal()
	if allowActivate {
		if host := w.miniaturizedSheetHostAncestor(); host != nil {
			withPool(func() { send(host.nsWindow, "deminiaturize:", objc.ID(0)) })
			if !w.live() || w.hidden {
				return
			}
			if !host.closed && !host.destroyed && host.nsWindow != 0 && !sendBool(host.nsWindow, "isMiniaturized") {
				withPool(func() { host.reconcileChildAttachments() })
				if !w.live() || w.hidden {
					return
				}
			}
		}
	}
	withPool(func() {
		w.applySizeLimits()
		w.reconcileNativeAttachment()
		if !w.live() || w.hidden {
			return
		}
		if allowActivate {
			if target := w.activeSheetFocusTarget(); target != 0 {
				send(target, "makeKeyAndOrderFront:", objc.ID(0))
			}
			activateApp(w.app.nsApp)
		}
	})
	if !w.live() || w.hidden {
		return
	}
	w.syncOcclusion()
	w.queueDisplayOwnershipSync()
	if w.attach == attachSheetActive {
		w.reportStateIfChanged()
	}
}

func (w *window) orderNonActivatingVisible() {
	if blocker := w.app.higherPriorityModalBlockerFor(w); blocker != nil {
		w.syncUtilityLevelForModalScope(platform.ModalBlockAppExternal)
		w.orderNonActivatingBelow(blocker)
		return
	}
	if w.modalBlockScope == platform.ModalBlockAppExternal || (w.app != nil && w.app.filePanels[0] != nil) {
		w.syncUtilityLevelForModalScope(platform.ModalBlockAppExternal)
	}
	send(w.nsWindow, "orderFront:", objc.ID(0))
}

func (w *window) showWindow(activate bool) {
	if w.closed {
		return
	}
	if w.pendingAction == pendingHide {
		w.pendingAction = pendingNone
	}
	if w.usesNativeSheet() {
		w.showNativeSheetWindow(activate)
		return
	}
	if w.isNativeSheetClosingOrHeld() {
		w.pendingReveal = true // do not modify w.hidden or w.pendingHideNotify
		return
	}
	w.pendingReveal = false
	suppressedHideNotify := w.pendingHideNotify
	w.pendingHideNotify = false
	wasHidden := w.hidden
	firstShow := false
	var showToken uint64
	if wasHidden {
		firstShow = !w.hasPlacement
		if firstShow {
			showToken = w.firstShow.begin()
			defer w.firstShow.end(showToken)
		}
		w.hidden = false
	}
	aborted := func() bool {
		return w.closed || w.hidden || (firstShow && !w.firstShow.matches(showToken))
	}
	if firstShow {
		keepPos := w.pendingPlacement == "" && w.parent == nil && !w.nativeSheet
		w.applyRestorePlacementBeforeShow(w.pendingPlacement, keepPos)
		if aborted() {
			return
		}
	}
	allowActivate := activate && !w.modalBlocked
	withPool(func() {
		if allowActivate {
			if sendBool(w.nsWindow, "isMiniaturized") {
				send(w.nsWindow, "deminiaturize:", objc.ID(0))
				if aborted() {
					return
				}
			}
			send(w.nsWindow, "makeKeyAndOrderFront:", objc.ID(0))
			if aborted() {
				return
			}
			activateApp(w.app.nsApp)
			w.reconcileAttachmentTree()
			w.focusDeepestAttachedSheet()
			return
		}
		w.orderNonActivatingVisible()
		if aborted() {
			return
		}
		w.reconcileAttachmentTree()
	})
	if aborted() {
		if w.hidden && !w.closed {
			w.detachNativeAttachmentsForTransition()
			withPool(func() { send(w.nsWindow, "orderOut:", objc.ID(0)) })
			w.syncOcclusion()
		}
		return
	}
	if firstShow {
		w.firstShow.end(showToken)
	}
	if w.modality == platform.WindowModalityApplication && !w.closed && !w.hidden {
		withPool(func() { w.app.reconcileAppModalUtilityLevels() })
	}
	if wasHidden {
		if firstShow {
			w.pendingPlacement = ""
		}
		w.refreshPlacement()
		w.queueDisplayOwnershipSync()
		w.syncOcclusion()
		if !suppressedHideNotify {
			w.h.VisibilityChanged(true)
		}
		if w.live() && !w.hidden {
			switch w.pendingAction {
			case pendingMaximize:
				w.applyPendingAction()
			case pendingEnterFullScreen:
				w.app.Post(w.applyPendingAction)
			}
		}
	} else {
		w.syncOcclusion()
		w.reportStateIfChanged()
	}
}

// Close closes the window; Handler.Closed runs once during teardown (either
// directly or from windowWillClose). Closing a parent detaches active native
// sheets bottom-up before closing the parent window and reports
// VisibilityChanged(false) for detached sheets that become hidden.
func (w *window) Close() {
	assertMain("Window.Close")
	if w.closed {
		return
	}
	withPool(func() {
		if w.isNativeSheetClosingOrHeld() {
			w.teardown()
			if w.app == nil || !w.app.running || w.app.shuttingDown {
				if !w.destroyed && w.nsWindow != 0 {
					send(w.nsWindow, "orderOut:", objc.ID(0))
					send(w.nsWindow, "close")
				}
				w.releaseSheetHold()
			}
			return
		}
		w.teardownWithNativeClose(true)
	})
}

// Hide implements platform.Window. Ordering a window out while it is in
// native full screen would leave its full-screen Space behind, black: such
// a window leaves full screen first and is ordered out when the transition
// ends (fullScreenLeft). A Hide during a transition waits for its end.
func (w *window) Hide() {
	assertMain("Window.Hide")
	if w.panel != nil {
		w.panel.HidePanel()
		return
	}
	if w.closed {
		return
	}
	w.pendingReveal = false // keep pendingHideNotify intact
	if w.hidden || w.pendingAction == pendingHide {
		return
	}
	withPool(func() {
		switch w.phase {
		case phaseEnteringFullScreen, phaseExitingFullScreen, phaseRestoringAfterExit:
			w.pendingAction = pendingHide
		case phaseFullScreen:
			w.pendingAction = pendingHide
			send(w.nsWindow, "toggleFullScreen:", objc.ID(0))
		default:
			w.pendingAction = pendingNone
			w.finishHide()
		}
	})
}

func (w *window) inFullScreen() bool {
	return uint64(send(w.nsWindow, "styleMask"))&styleFullScreen != 0
}

// finishHide orders the window out and reports it. hidden is set first: a
// frame requested while ordering out (resigning key reports a focus change)
// must get the fallback timer, as the display link stops firing.
func (w *window) finishHide() {
	w.refreshPlacement()
	w.draggingExited()
	if w.pendingAction == pendingHide {
		w.pendingAction = pendingNone
	}
	w.firstShow.cancel()
	w.hidden = true
	w.pendingReveal = false
	w.pendingHideNotify = false
	w.linkFiring = false
	w.cancelFrameTimer()
	w.resetPointerState()
	wasQueuedOnly := w.attach == attachSheetQueued
	nativeEnding := w.detachNativeAttachmentsForTransition()
	if !nativeEnding && w.attach != attachSheetEnding && !wasQueuedOnly && !w.destroyed && w.nsWindow != 0 {
		send(w.nsWindow, "orderOut:", objc.ID(0))
	}
	w.syncOcclusion()
	w.notifyAppModalVisibilityOrCloseEnded()
	if !w.live() {
		return
	}
	w.scheduleFrame() // a request made before Hide waits for the display link
	w.h.VisibilityChanged(false)
}

// fullScreenEntered runs at windowDidEnterFullScreen:. A Hide or pending
// request that arrived during the transition runs from the next loop turn,
// reading the live pendingAction so superseded closures never toggle blindly.
func (w *window) fullScreenEntered() {
	w.phase = phaseFullScreen
	w.updateTitleBar()
	w.queueDisplayOwnershipSync()
	w.reportStateIfChanged()
	if !w.live() {
		return
	}
	exitNow, nextPending := macShouldExitAfterDidEnter(w.pendingAction)
	if !exitNow {
		w.pendingAction = nextPending
		w.reconcileAttachmentTree()
		return
	}
	w.app.Post(func() {
		if !w.live() || w.phase != phaseFullScreen {
			return
		}
		if shouldExit, kept := macShouldExitAfterDidEnter(w.pendingAction); shouldExit {
			w.pendingAction = kept
			withPool(func() { send(w.nsWindow, "toggleFullScreen:", objc.ID(0)) })
		} else {
			w.pendingAction = kept
			if !w.hidden {
				w.reconcileAttachmentTree()
			}
		}
	})
}

// fullScreenExited runs at windowDidExitFullScreen:. It enters
// restoringAfterExit and defers restoring limits and frames to a main-loop turn
// outside AppKit's delegate stack once the native full-screen bit clears.
func (w *window) fullScreenExited() {
	w.phase = phaseRestoringAfterExit
	w.updateTitleBar()
	w.scheduleFullScreenExitTail(10)
}

func (w *window) finishFullScreenExit() {
	if !w.live() || w.phase != phaseRestoringAfterExit {
		return
	}
	w.applySizeLimits()
	act := w.pendingAction
	if act != pendingEnterFullScreen {
		w.pendingAction = pendingNone
	}

	wasMaximized := w.restoreFrame.valid
	restore := w.restoreFrame
	if !restore.valid {
		restore = w.beforeFullScreenFrame
	}
	w.beforeFullScreenFrame = optionalRect{}
	w.restoreFrame = optionalRect{}

	wantMaximized := act == pendingMaximize ||
		(act != pendingHide && act != pendingUnmaximize && wasMaximized)
	if wantMaximized && w.panel == nil && w.canMaximize() {
		if !restore.valid {
			restore = optionalRect{rect: msgRect(w.nsWindow, sel("frame")), valid: true}
		}
		w.phase = phaseIdle
		w.applyDirectionalMaximized(true, restore)
		if act == pendingEnterFullScreen {
			w.postPendingFullScreenEnter()
		} else {
			w.reconcileAttachmentTree()
		}
		return
	}

	if w.panel == nil && restore.valid {
		cur := msgRect(w.nsWindow, sel("frame"))
		if !macRectsApproxEqual(cur, restore.rect) {
			msgSetFrame(w.nsWindow, sel("setFrame:display:"), restore.rect, act != pendingHide && !w.hidden)
		}
	}
	w.phase = phaseIdle
	w.syncAfterControlledGeometry(true)
	switch act {
	case pendingHide:
		w.finishHide()
	case pendingEnterFullScreen:
		w.postPendingFullScreenEnter()
	default:
		w.reconcileAttachmentTree()
	}
}

func (w *window) postPendingFullScreenEnter() {
	if !w.live() || w.hidden {
		return
	}
	w.app.Post(func() {
		if !w.live() || w.hidden || !w.isGeomIdle() || w.pendingAction != pendingEnterFullScreen {
			if w.live() && !w.hidden && !w.isFullScreenTransition() {
				w.reconcileAttachmentTree()
			}
			return
		}
		w.pendingAction = pendingNone
		w.SetFullScreen(true)
		if w.live() && !w.hidden && w.isGeomIdle() {
			w.reconcileAttachmentTree()
		}
	})
}

// fullScreenEnterFailed runs at windowDidFailToEnterFullScreen:. Because the
// window never entered a full-screen space, it restores limits synchronously
// and finishes any pending Hide immediately.
func (w *window) fullScreenEnterFailed() {
	w.applySizeLimits()
	w.beforeFullScreenFrame = optionalRect{}
	w.phase = phaseIdle
	act := w.pendingAction
	w.pendingAction = pendingNone
	if w.live() && act == pendingHide {
		w.captureNormalSize()
		w.updateTitleBar()
		w.scheduleTitleBarUpdate()
		w.reportStateIfChanged()
		if w.live() {
			w.finishHide()
		}
		return
	}
	w.syncAfterControlledGeometry(true)
	if !w.live() || w.hidden {
		return
	}
	if act == pendingMaximize || act == pendingUnmaximize {
		w.applyDirectionalMaximized(act == pendingMaximize, optionalRect{})
	}
	w.reconcileAttachmentTree()
}

// fullScreenExitFailed runs when the window stays in full screen; a pending
// Hide and queued transitions are dropped and the window stays visible.
func (w *window) fullScreenExitFailed() {
	w.phase = phaseFullScreen
	w.pendingAction = pendingNone
	w.updateTitleBar()
	w.queueDisplayOwnershipSync()
	w.reportStateIfChanged()
	w.reconcileAttachmentTree()
}

// teardown ends the window's lifetime exactly once (windowWillClose).
func (w *window) teardown() { w.teardownWithNativeClose(false) }

func (w *window) teardownWithNativeClose(closeNative bool) {
	if w.closed {
		return
	}
	w.pendingReveal = false
	w.pendingHideNotify = false
	w.refreshPlacement()
	w.reportedState = w.currentState()
	w.closed = true
	if w.app != nil {
		w.app.cancelFilePanelForWindow(w)
	}
	w.detachTreeOnClose()
	if closeNative && !w.destroyed && w.nsWindow != 0 {
		send(w.nsWindow, "close")
	}
	w.draggingExitedForClose()
	w.app.cancelShareSessionsForWindow(w)
	w.unregisterPresentation()
	if w.panel != nil {
		w.panel.detachOwner()
	}
	w.updateSecureInput(false)
	w.endTitleBarObservation()
	w.stopFrames()
	w.watchWebFocus(false)
	for id, h := range w.webHosts {
		delete(w.webHosts, id)
		h.destroy()
	}
	w.webOrder, w.failedHosts = nil, nil
	if w.accessKit != nil {
		w.accessKit.adapter.Close()
		w.accessKit = nil
	} else {
		w.clearAX()
	}
	// The handler releases its GPU surface here, while the layer and the
	// window still exist.
	w.h.Closed()
	// AppKit is still inside -close; release native objects at the next
	// top-level safepoint once all DeferredDestroy holds have cleared.
	w.destroyPending = true
	w.app.trackWindow(w)
	w.notifyAppModalVisibilityOrCloseEnded()
	if w.destroyHolds.Load() == 0 {
		w.app.scheduleReclaim()
	}
}

// HoldDestroy implements platform.DeferredDestroy. Must be called on the main
// thread; the returned release function may be called from any goroutine. Returns
// nil if native handles are already destroyed or platform shutdown started.
func (w *window) HoldDestroy() func() {
	assertMain("Window.HoldDestroy")
	if w.destroyed || (w.app != nil && (w.app.shuttingDown || w.app.renderAbandoned.Load())) {
		return nil
	}
	w.destroyHolds.Add(1)
	var once sync.Once
	return func() {
		once.Do(func() {
			if w.destroyHolds.Add(-1) == 0 {
				w.app.scheduleReclaim()
			}
		})
	}
}

// finalize releases native objects in order: detach and release the isolated
// child CAMetalLayer and its delegate, detach the view, release the window,
// drain the pool. When the render thread has been abandoned, native window,
// layer, and layerDelegate handles are left intact to prevent off-thread UAF.
func (w *window) finalize() {
	if w.destroyed || !w.destroyPending || w.destroyHolds.Load() != 0 {
		return
	}
	w.destroyed = true
	if w.app != nil {
		w.app.untrackWindow(w)
	}
	w.unregisterPresentation()
	delete(viewWindows, w.view)
	delete(delegateWindows, w.delegate)
	delete(nsWindows, w.nsWindow)
	if w.app != nil && w.app.renderAbandoned.Load() {
		return
	}
	withPool(func() {
		if w.layer != 0 {
			send(w.layer, "setDelegate:", objc.ID(0))
			send(w.layer, "removeFromSuperlayer")
			send(w.layer, "release")
		}
		if w.layerDelegate != 0 {
			metalLayerOcclusions.Delete(w.layerDelegate)
			send(w.layerDelegate, "release")
		}
		send(w.nsWindow, "setDelegate:", objc.ID(0))
		send(w.nsWindow, "setContentView:", objc.ID(0))
		send(w.view, "release")
		send(w.nsWindow, "release")
		send(w.delegate, "release")
	})
	w.view, w.nsWindow, w.delegate, w.viewLayer, w.layer, w.layerDelegate = 0, 0, 0, 0, 0, 0
}

func (w *window) shouldClose() bool {
	if !w.live() {
		return true
	}
	return w.h.CloseRequested()
}

func (w *window) reportFocus(focused bool) {
	if !w.live() {
		return
	}
	if focused != w.focusReported {
		w.focusReported = focused
		w.h.FocusChanged(focused)
	}
	if w.accessKit != nil {
		w.accessKit.focusChanged = true
		w.scheduleAccessKitUpdate()
	}
}

// --- frames ---

// Occluded matches the Metal surface acquisition check in wgpu v29.0.0,
// including for a window that has never been visible. Recheck on upgrade.
func (w *window) Occluded() bool {
	assertMain("Window.Occluded")
	return !w.closed && w.occluded()
}

func (w *window) syncOcclusion() {
	if w.nsWindow == 0 || w.closed || w.occlusionArgs[0] == 0 || w.occlusionArgs[1] == 0 {
		return
	}
	state, _, _ := purego.SyscallN(objcMsgSend, w.occlusionArgs[:]...)
	w.cachedOcclusion.Store(uint64(state))
}

func (w *window) occluded() bool {
	// An integer result needs no variadic, reflection-based message send.
	state, _, _ := purego.SyscallN(objcMsgSend, w.occlusionArgs[:]...)
	w.cachedOcclusion.Store(uint64(state))
	return state&occlusionVisible == 0
}

func (w *window) occlusionChanged() {
	if !w.live() || w.hidden {
		return
	}
	if !w.occluded() {
		w.RequestFrame()
	} else {
		// A request made while visible may still be waiting for a display
		// link that just stopped. Keep that request alive on the timer.
		w.scheduleFrame()
	}
}

func (w *window) wakeForOcclusion() {
	w.syncOcclusion()
	if w.live() && !w.hidden {
		w.RequestFrame()
	}
}

func (w *window) setupFrames() {
	if forceTimerFrames || !sendBool(w.view, "respondsToSelector:", sel("displayLinkWithTarget:selector:")) {
		return // NSTimer fallback (macOS < 14)
	}
	link := send(w.view, "displayLinkWithTarget:selector:", w.delegate, sel("displayLinkTick:"))
	if link == 0 {
		return
	}
	send(link, "retain")
	send(link, "setPaused:", true)
	send(link, "addToRunLoop:forMode:", send(class("NSRunLoop"), "mainRunLoop"), nsRunLoopCommonModes)
	w.link, w.linkPaused = link, true
}

// RequestFrame asks for one Handler.Frame at the next display refresh;
// requests before that frame coalesce.
func (w *window) RequestFrame() {
	assertMain("Window.RequestFrame")
	if w.closed || w.frameRequested || (w.panel != nil && w.hidden) {
		return
	}
	w.frameRequested = true
	w.scheduleFrame()
}

type frameTimerOps struct {
	isValid     func(objc.ID) bool
	setFireDate func(objc.ID, float64)
	create      func(float64, objc.ID) objc.ID
	invalidate  func(objc.ID)
	release     func(objc.ID)
}

var defaultFrameTimerOps = frameTimerOps{
	isValid: func(t objc.ID) bool {
		return sendBool(t, "isValid")
	},
	setFireDate: func(t objc.ID, sec float64) {
		send(t, "setFireDate:", send(class("NSDate"), "dateWithTimeIntervalSinceNow:", sec))
	},
	create: func(sec float64, delegate objc.ID) objc.ID {
		t := send(class("NSTimer"), "timerWithTimeInterval:target:selector:userInfo:repeats:",
			sec, delegate, sel("frameTimerFired:"), objc.ID(0), false)
		if t == 0 {
			return 0
		}
		send(t, "retain")
		send(send(class("NSRunLoop"), "mainRunLoop"), "addTimer:forMode:", t, nsRunLoopCommonModes)
		return t
	},
	invalidate: func(t objc.ID) {
		send(t, "invalidate")
	},
	release: func(t objc.ID) {
		send(t, "release")
	},
}

// frameTimerState is the single write authority for a window's one-shot
// fallback/watchdog timer handle and expected fire timestamp.
type frameTimerState struct {
	timer  objc.ID
	fireAt time.Time
}

func (s *frameTimerState) hasTimer() bool {
	return s.timer != 0
}

func (s *frameTimerState) clear(ops frameTimerOps, invalidate bool) {
	if s.timer != 0 {
		t := s.timer
		s.timer = 0
		if invalidate {
			ops.invalidate(t)
		}
		ops.release(t)
	}
	s.fireAt = time.Time{}
}

func (s *frameTimerState) cancel(ops frameTimerOps) {
	s.clear(ops, true)
}

func (s *frameTimerState) onFired(ops frameTimerOps) {
	// A fired one-shot timer invalidates itself, so only release is needed.
	s.clear(ops, false)
}

func (s *frameTimerState) sync(delegate objc.ID, intent frameTimerIntent, now time.Time, ops frameTimerOps) {
	if intent == timerCancel {
		s.cancel(ops)
		return
	}
	if s.timer == 0 && (intent == timerExtendWatchdog || delegate == 0) {
		return
	}
	valid := s.timer != 0 && ops.isValid(s.timer)
	desired, _ := frameTimerDuration(intent)
	switch decideFrameTimer(s.timer != 0, valid, now, s.fireAt, intent) {
	case timerKeep:
		return
	case timerReleaseOnly:
		s.clear(ops, false)
	case timerReschedule:
		ops.setFireDate(s.timer, desired.Seconds())
		s.fireAt = now.Add(desired)
	case timerCreate:
		if s.timer != 0 {
			s.clear(ops, false)
		}
		if delegate == 0 {
			return
		}
		t := ops.create(desired.Seconds(), delegate)
		if t == 0 {
			return
		}
		s.timer = t
		s.fireAt = now.Add(desired)
	}
}

func (w *window) syncFrameTimer(intent frameTimerIntent, now time.Time) {
	w.frameTimerState.sync(w.delegate, intent, now, defaultFrameTimerOps)
}

func (w *window) scheduleFrame() {
	if w.closed || !w.frameRequested || w.inFrame || (w.panel != nil && w.hidden) ||
		(w.app != nil && w.app.pasteboardReads > 0) {
		return
	}
	if w.link != 0 {
		if w.linkPaused {
			send(w.link, "setPaused:", false)
			w.linkPaused = false
		}
		if !w.hidden && !w.occluded() {
			w.cancelFrameTimer()
			return
		}
	}
	intent := timerFallback
	if w.link != 0 && w.linkFiring && !w.hidden {
		// When occluded with an active display link, keep a slow watchdog
		// timer so we do not interleave 60 Hz timer frames with link ticks,
		// while still falling back to 60 Hz if the link stalls on sleep/lock.
		intent = timerWatchdog
	}
	w.syncFrameTimer(intent, time.Now())
}

func (w *window) pauseFrames() {
	if w.link != 0 && !w.linkPaused {
		send(w.link, "setPaused:", true)
		w.linkPaused = true
	}
	w.linkFiring = false
	w.cancelFrameTimer()
}

func (w *window) cancelFrameTimer() {
	w.frameTimerState.cancel(defaultFrameTimerOps)
}

func (w *window) stopFrames() {
	if w.link != 0 {
		send(w.link, "setPaused:", true)
		send(w.link, "invalidate") // breaks the link -> target retain
		send(w.link, "release")
		w.link = 0
	}
	w.linkFiring = false
	w.cancelFrameTimer()
	w.frameRequested = false
}

// tick runs from the display link or the fallback timer. The link stays
// running only while the handler keeps requesting frames.
func (w *window) tick(info platform.FrameInfo) {
	if w.closed || w.inFrame {
		return
	}
	if w.frameRequested && w.ready {
		w.deliverFrame(info)
	}
	if !w.closed && !w.frameRequested {
		w.pauseFrames()
	}
}

// linkTick runs from the display link, which tells when the frame it
// starts will be shown (D1084).
func (w *window) linkTick() {
	traceTick(false)
	defer traceTickEnd()
	if w.closed {
		w.cancelFrameTimer()
		return
	}
	if w.hasTimer() {
		if w.hidden || !w.occluded() {
			w.cancelFrameTimer()
		} else {
			w.syncFrameTimer(timerExtendWatchdog, time.Now())
		}
	}
	w.linkFiring = true
	var info platform.FrameInfo
	if w.link != 0 && caCurrentMediaTime != nil {
		info = linkFrameInfo(time.Now(), caCurrentMediaTime(),
			msgF64(w.link, selTimestamp), msgF64(w.link, selTargetTimestamp))
	}
	w.tick(info)
}

func (w *window) timerFired() {
	traceTick(true)
	defer traceTickEnd()
	w.frameTimerState.onFired(defaultFrameTimerOps)
	w.linkFiring = false
	w.tick(platform.FrameInfo{}) // the fallback timer knows no display time
}

// runFrame delivers a frame outside the display link (inside a resize):
// there is no prediction.
func (w *window) runFrame() { w.deliverFrame(platform.FrameInfo{}) }

func (w *window) canDeliverSyncFrame() bool {
	return w.live() && !w.inFrame && w.frameRequested && !(w.panel != nil && w.hidden) &&
		w.app != nil && isMainThread()
}

func (w *window) tryDeliverSyncFrame(info platform.FrameInfo, pauseWhenIdle bool) bool {
	if !w.canDeliverSyncFrame() {
		return false
	}
	if !w.deliverFrame(info) {
		return false
	}
	if pauseWhenIdle && !w.closed && !w.frameRequested {
		w.pauseFrames()
	}
	return true
}

func (w *window) deliverFrame(info platform.FrameInfo) bool {
	if w.closed || w.inFrame || (w.panel != nil && w.hidden) {
		return false
	}
	if w.app != nil && w.app.pasteboardReads > 0 {
		w.pauseFrames() // the request stays; readPasteboard schedules it
		return false
	}
	if w.pendingResetPrediction {
		info.ResetPrediction = true
		w.pendingResetPrediction = false
	}
	w.frameRequested = false
	w.inFrame = true
	w.h.Frame(info)
	w.inFrame = false
	if kit := w.accessKit; kit != nil {
		// Selections and compositions can change on a paint-only frame,
		// with no change to the published semantic nodes.
		if kit.adapter.Invalidate() || kit.updateNeeded {
			w.scheduleAccessKitUpdate()
		}
	} else if w.ax.active && w.ax.updateNeeded && !w.ax.activating && !w.ax.inQuery {
		w.scheduleAXFlush()
	}
	w.scheduleFrame()
	return true
}

// --- cursor ---

func (w *window) SetCursor(c platform.Cursor) {
	assertMain("Window.SetCursor")
	if w.closed || c == w.cursor {
		return
	}
	w.cursor = c
	send(w.nsWindow, "invalidateCursorRectsForView:", w.view)
	if w.pointerInside {
		send(cursorObject(c), "set")
	}
}

func cursorObject(c platform.Cursor) objc.ID {
	name := "arrowCursor"
	switch c {
	case platform.CursorPointer:
		name = "pointingHandCursor"
	case platform.CursorText:
		name = "IBeamCursor"
	case platform.CursorResizeEW:
		name = "resizeLeftRightCursor"
	case platform.CursorResizeNS:
		name = "resizeUpDownCursor"
	case platform.CursorGrab:
		name = "openHandCursor"
	case platform.CursorGrabbing:
		name = "closedHandCursor"
	}
	return send(class("NSCursor"), name)
}

func (w *window) resetCursorRects() {
	rect := msgRect(w.view, sel("visibleRect"))
	send(w.view, "addCursorRect:cursor:", rect, cursorObject(w.cursor))
}

// --- input ---

// location returns the event position in the flipped content view, i.e.
// logical pixels from the top-left.
func (w *window) location(event objc.ID) nsPoint {
	p := msgPoint(event, sel("locationInWindow"))
	return msgConvPoint(w.view, sel("convertPoint:fromView:"), p, objc.ID(0))
}

// resetPointerState clears held button tracking, pending title-bar drag event,
// and active IME mouse capture so hidden/blocked windows never retain stale state.
func (w *window) resetPointerState() {
	w.buttons = 0
	w.saveTitleBarMouseDown(0)
	w.ime.clearMouse()
}

// cancelPointerStream resets local pointer state before notifying the handler
// with a single whole-stream PointerCancel when any button was held.
func (w *window) cancelPointerStream() {
	hadButtons := w.buttons != 0
	w.resetPointerState()
	if hadButtons && w.live() && !w.hidden && w.h != nil {
		w.h.Pointer(platform.PointerEvent{
			Phase:   platform.PointerCancel,
			Type:    platform.PointerMouse,
			Primary: true,
			Button:  platform.PointerButtonNone,
			Buttons: 0,
		})
	}
}

func (w *window) pointer(event objc.ID, phase platform.PointerPhase, button platform.PointerButton) {
	if !w.live() {
		return
	}
	var at time.Time
	if platform.MeasureInputTime {
		// A press may commit the composition through imeMouse.
		at = eventTime(event)
		platform.NoteInputTime(w.h, at)
		defer platform.NoteInputTime(w.h, time.Time{})
	}
	if button == platform.PointerButtonPrimary {
		if phase == platform.PointerUp || phase == platform.PointerDown {
			w.saveTitleBarMouseDown(0)
		}
		if w.imeMouse(event, phase) {
			return
		}
		if phase == platform.PointerDown && w.TitleBarArea().Height > 0 {
			w.saveTitleBarMouseDown(event)
		}
	}
	eventButton := button
	switch phase {
	case platform.PointerDown:
		if bit, ok := button.Mask(); ok {
			w.buttons |= bit
		}
	case platform.PointerUp:
		if bit, ok := button.Mask(); ok {
			w.buttons &^= bit
		}
	case platform.PointerMove, platform.PointerLeave:
		// Motion and leave never carry a single transitioning button (macOS
		// dragged selectors only identify which button initiated the gesture).
		eventButton = platform.PointerButtonNone
	case platform.PointerCancel:
	}
	p := w.location(event)
	e := platform.PointerEvent{
		Phase: phase, Type: platform.PointerMouse, Primary: true,
		X: float32(p.X), Y: float32(p.Y), Button: eventButton, Buttons: w.buttons,
		Mods: modifiersFromFlags(uint64(send(event, "modifierFlags"))),
		Time: at,
	}
	switch phase {
	case platform.PointerDown, platform.PointerUp:
		e.Clicks = int(int64(send(event, "clickCount")))
	case platform.PointerMove:
		w.pointerInside = true
	case platform.PointerLeave:
		w.pointerInside = false
	case platform.PointerCancel:
	}
	w.h.Pointer(e)
}

func (w *window) otherButton(event objc.ID) (platform.PointerButton, bool) {
	return darwinOtherButton(int64(send(event, "buttonNumber")))
}

func darwinOtherButton(buttonNumber int64) (platform.PointerButton, bool) {
	switch buttonNumber {
	case 2:
		return platform.PointerButtonMiddle, true
	case 3:
		return platform.PointerButtonBack, true
	case 4:
		return platform.PointerButtonForward, true
	}
	return platform.PointerButtonNone, false
}

func (w *window) scroll(event objc.ID) {
	traceScroll(event)
	if !w.live() {
		return
	}
	phase, ok := scrollPhase(uint64(send(event, "phase")), uint64(send(event, "momentumPhase")))
	if !ok || !w.scrolling.keep(phase) {
		return
	}
	precise := sendBool(event, "hasPreciseScrollingDeltas")
	dx, dy := scrollDelta(msgF64(event, sel("scrollingDeltaX")), msgF64(event, sel("scrollingDeltaY")), precise)
	if dx == 0 && dy == 0 && (phase == platform.ScrollNoPhase || phase == platform.ScrollUpdate || phase == platform.ScrollMomentum) {
		return // no motion; gesture begin and end events are kept
	}
	p := w.location(event)
	e := platform.ScrollEvent{
		X: float32(p.X), Y: float32(p.Y), DX: dx, DY: dy, Precise: precise,
		Mods:  modifiersFromFlags(uint64(send(event, "modifierFlags"))),
		Phase: phase,
	}
	if platform.MeasureInputTime {
		e.Time = eventTime(event)
	}
	w.h.Scroll(e)
	traceScrollHandled()
}

// magnify reports a trackpad pinch step; magnification is the scale change
// since the previous event (0.1 grows by 10%).
func (w *window) magnify(event objc.ID) {
	if !w.live() {
		return
	}
	phase, ok := magnifyPhase(uint64(send(event, "phase")))
	if !ok || !w.pinching.keep(phase) {
		return
	}
	m := msgF64(event, sel("magnification"))
	if math.IsNaN(m) || math.IsInf(m, 0) {
		m = 0
	}
	if m == 0 && phase == platform.ScrollUpdate {
		return
	}
	p := w.location(event)
	e := platform.ScrollEvent{
		X: float32(p.X), Y: float32(p.Y), Precise: true,
		Mods:  modifiersFromFlags(uint64(send(event, "modifierFlags"))),
		Phase: phase, Pinch: true, Magnify: float32(m),
	}
	if platform.MeasureInputTime {
		e.Time = eventTime(event)
	}
	w.h.Scroll(e)
}

func keyEventFrom(event objc.ID, down bool) platform.KeyEvent {
	code := uint16(send(event, "keyCode"))
	flags := uint64(send(event, "modifierFlags"))
	var unmodified string
	if sendBool(event, "respondsToSelector:", sel("charactersByApplyingModifiers:")) {
		unmodified = goString(send(event, "charactersByApplyingModifiers:", uint64(0)))
	} else {
		unmodified = goString(send(event, "charactersIgnoringModifiers"))
	}
	e := platform.KeyEvent{Down: down, Key: keyName(code, unmodified), Mods: modifiersFromFlags(flags)}
	if platform.MeasureInputTime {
		e.Time = eventTime(event)
	}
	if down {
		e.Text = printableText(goString(send(event, "characters")))
		e.Repeat = sendBool(event, "isARepeat")
	}
	return e
}

func (w *window) keyDown(event objc.ID) {
	if !w.live() {
		return
	}
	if platform.MeasureInputTime {
		// The input context and the Text fallback below report this key.
		platform.NoteInputTime(w.h, eventTime(event))
		defer platform.NoteInputTime(w.h, time.Time{})
	}
	if w.ime.drawn && w.imeKeyDown(event) {
		return
	}
	e := keyEventFrom(event, true)
	// Only this fallback can commit layout text after an unhandled key.
	e.TextInputCandidate = e.Text != "" && e.Mods&(platform.ModCmd|platform.ModCtrl) == 0
	consumed := w.deliverKeyDown(e)
	if !consumed && e.TextInputCandidate && w.live() {
		w.h.Text(e.Text)
	}
}

// Both direct and text-system Tab commands need the current navigation
// preference before the handler chooses a focus target (ADR-086).
func (w *window) deliverKeyDown(e platform.KeyEvent) bool {
	if e.Key == "tab" {
		w.app.checkFullKeyboardAccessChanged()
		if !w.live() {
			return true
		}
	}
	return w.h.Key(e)
}

func (w *window) keyUp(event objc.ID) {
	if !w.live() {
		return
	}
	w.h.Key(keyEventFrom(event, false))
}

// flagsChanged reports modifier keys as "shift", "ctrl", "alt", "cmd",
// "capslock" and "fn" key events.
func (w *window) flagsChanged(event objc.ID) {
	if !w.live() {
		return
	}
	flags := uint64(send(event, "modifierFlags"))
	var at time.Time
	if platform.MeasureInputTime {
		// Shift may commit the composition through imeFlagsChanged.
		at = eventTime(event)
		platform.NoteInputTime(w.h, at)
		defer platform.NoteInputTime(w.h, time.Time{})
	}
	name, down, ok := modifierKey(uint16(send(event, "keyCode")), flags)
	if ok {
		w.h.Key(platform.KeyEvent{Down: down, Key: name, Mods: modifiersFromFlags(flags), Time: at})
	}
	w.imeFlagsChanged(event)
}
