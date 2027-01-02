package core

import (
	"errors"
	"log/slog"
	"math"
	"os"
	"time"

	"github.com/linuxsong/ambi/internal/gpu"
	"github.com/linuxsong/ambi/internal/gpu/webgpu"
	"github.com/linuxsong/ambi/internal/platform"
)

type realWinState uint8

const (
	realWinOpening realWinState = iota
	realWinOpen
	realWinClosing
	realWinClosed
)

type presentDirtyMask uint8

const (
	presentDirtyFrame         presentDirtyMask = 1 << 0
	presentDirtySurfaceConfig presentDirtyMask = 1 << 1
)

type realFramePhase uint8

const (
	realFrameIdle     realFramePhase = iota
	realFramePreDrain                // handleFrame -> drainAppWork (allows Agent RPC while keeping M1.7a tx shell)
	realFrameActive                  // p.runFrame -> configureAndPresent -> finishFrameTx (blocks Agent)
)

const maxConsecutiveSkipWake = 4

type realWindowHost struct {
	appHost *realAppHost
	win     *Window

	targetKind       platform.SurfaceKind
	surface          renderSurface
	surfaceState     realSurfaceState
	surfaceGen       uint64
	offThreadSurface bool

	surfaceOpDepth            int
	pendingSurfaceDestroy     renderSurface
	pendingSurfaceAbandon     bool
	pendingSurfaceHoldRelease func()

	state               realWinState
	platVisible         bool
	rollbackInProgress  bool
	needsDeferredWake   bool
	frameRequested      bool
	animBackpressured   bool
	presentDirty        presentDirtyMask
	framePhase          realFramePhase
	pendingErrorBarrier int

	txDepth         int
	physWidth       int
	physHeight      int
	nextSubID       uint64
	presentGen      uint64
	submittedGen    uint64
	lastAckedGen    uint64
	visualGen       uint64
	skipStreak      int
	presentedFrames uint64
	seenPaints      uint64
	displayInterval time.Duration
	lastFrameTarget time.Time
}

func snapshotWindowPhysSize(pw platform.Window, width, height, scale float32) (int, int) {
	if bs, ok := pw.(platform.BufferSizer); ok {
		if bw, bh := bs.BufferSize(); bw > 0 && bh > 0 {
			return bw, bh
		}
	}
	s := normalizeScale(scale)
	pwInt := int(math.Round(float64(width) * float64(s)))
	phInt := int(math.Round(float64(height) * float64(s)))
	if pwInt < 0 {
		pwInt = 0
	}
	if phInt < 0 {
		phInt = 0
	}
	return pwInt, phInt
}

func (h *realAppHost) openWindow(opts WindowOptions, root Element) (*Window, error) {
	a := h.app
	h.openingWinDepth++
	completed := false
	defer func() {
		h.openingWinDepth--
		if h.openingWinDepth != 0 {
			return
		}
		if completed {
			h.flushDeferredZeroWindowSettle()
			h.notifyWaitersAtHostSafepoint()
			h.maybeEnqueueUIPumpAtSafepoint()
			return
		}
		if len(a.windows) == 0 && !h.hasResourceLease() && !h.isStopping() {
			_ = callRecover(h.releaseGPUAndRaster)
		}
		h.maybeEnqueueUIPumpAtSafepointSafe()
	}()
	w, err := h.openWindowBody(opts, root)
	completed = true
	return w, err
}

func (h *realAppHost) openWindowBody(opts WindowOptions, root Element) (*Window, error) {
	a := h.app
	winStart := a.profileWindowOpenStart()
	fonts, err := a.ensureFontsWithLocale(true, fontLocaleRequest{})
	if err != nil {
		return nil, err
	}
	if !h.executor().isThreadedActive() {
		if err := h.ensureGPU(fonts); err != nil {
			h.requestZeroWindowSettle(false, h.winOpenGen)
			return nil, err
		}
	}
	if opts.Parent != nil && !isValidRealWindowParent(a, opts.Parent) {
		h.requestZeroWindowSettle(false, h.winOpenGen)
		return nil, errInvalidWindowParent
	}

	rawW := normPositiveOrDefault(opts.Width, defaultHeadlessWidth)
	rawH := normPositiveOrDefault(opts.Height, defaultHeadlessHeight)
	minW, minH, maxW, maxH := platform.NormalizeSizeLimits(opts.MinWidth, opts.MinHeight, opts.MaxWidth, opts.MaxHeight)
	initW, initH := platform.ClampContentSize(rawW, rawH, minW, minH, maxW, maxH)

	dir := opts.LayoutDirection
	if dir > LayoutDirectionRightToLeft {
		dir = LayoutDirectionAutomatic
	}

	tree := newTreeStore(a)
	tree.windowDir = dir
	pipe := newFramePipeline(tree, fonts)
	pipe.rootEl = root
	pipe.viewWidth = initW
	pipe.viewHeight = initH
	pipe.viewScale = 1
	pipe.verifyIncremental = os.Getenv("AMBI_VERIFY_INCREMENTAL") == "1"

	initState := normalizeInitialWindowState(uint8(opts.State))

	w := &Window{
		id:       nextWindowID.Add(1),
		app:      a,
		pipeline: pipe,
		active:   false,
		hidden:   opts.Hidden,
		headless: false,
		meta: windowMeta{
			title:            opts.Title,
			minSize:          Size{Width: minW, Height: minH},
			maxSize:          Size{Width: maxW, Height: maxH},
			onActiveChange:   opts.OnActiveChange,
			onGeometryChange: opts.OnGeometryChange,
			onCloseRequest:   opts.OnCloseRequest,
			onClosed:         opts.OnClosed,
			geometry: windowGeometryState{
				normalSize: Size{Width: initW, Height: initH},
				tuple: windowStateTuple{
					state:            WindowStateNormal,
					lastNonMinimized: WindowStateNormal,
					preFullScreen:    WindowStateNormal,
				},
			},
		},
		env: newWindowEnvValues(a, WindowInsets{}, 1, false),
	}
	w.input.win = w
	w.input.actionEpoch = 1
	w.timers.win = w
	w.async.init()
	tree.win = w
	pipe.win = w

	wh := &realWindowHost{
		appHost:     h,
		win:         w,
		state:       realWinOpening,
		platVisible: !opts.Hidden,
	}
	w.host = wh

	platOpts := platform.WindowOptions{
		Title:     opts.Title,
		Width:     initW,
		Height:    initH,
		MinWidth:  minW,
		MinHeight: minH,
		MaxWidth:  maxW,
		MaxHeight: maxH,
		Resizable: !opts.FixedSize,
		Hidden:    opts.Hidden,
		State:     platform.WindowState(initState),
		Placement: opts.Placement,
	}
	if opts.Parent != nil {
		platOpts.Parent = opts.Parent.plat
	}
	plat, permit := a.admitPlatformOutbound()
	if permit != outboundNative {
		h.requestZeroWindowSettle(false, h.winOpenGen)
		return nil, errRealHostNotRunning
	}
	handler := &realWindowHandler{win: w, host: wh}
	pw, err := plat.NewWindow(platOpts, handler)
	if err != nil {
		h.requestZeroWindowSettle(false, h.winOpenGen)
		return nil, err
	}
	if pw == nil {
		h.requestZeroWindowSettle(false, h.winOpenGen)
		return nil, errors.New("core: platform.NewWindow returned nil window")
	}

	w.plat = pw
	var openingExec *threadedRenderExecutor
	registeredOnExec := false
	handedOff := false
	defer func() {
		if !handedOff {
			primary := recover()
			if registeredOnExec && openingExec != nil && openingExec.isDestroyAbandoned() {
				wh.surfaceState = realSurfaceOrphaned
			}
			secondary := wh.abortOpening(pw, wh.surface != nil || wh.surfaceState != realSurfaceNone)
			if merged := mergePanic(primary, secondary); merged != nil {
				panic(merged)
			}
		}
	}()
	if wh.openingAborted() {
		return nil, errWindowClosedDuringOpen
	}

	if h.executor().isThreadedActive() {
		if ipr, ok := pw.(platform.InlinePresentationRequirement); ok && ipr.RequiresInlinePresentation() {
			h.fallbackToInline()
			if wh.openingAborted() {
				return nil, errWindowClosedDuringOpen
			}
		}
	}

	lw, lh, sc := pw.Size()
	if wh.openingAborted() {
		return nil, errWindowClosedDuringOpen
	}
	if lw > 0 && isFinite(lw) {
		pipe.viewWidth = lw
	}
	if lh > 0 && isFinite(lh) {
		pipe.viewHeight = lh
	}
	pipe.viewScale = normalizeScale(sc)
	w.commitWindowScale(pipe.viewScale)
	physW, physH := snapshotWindowPhysSize(pw, pipe.viewWidth, pipe.viewHeight, pipe.viewScale)
	if wh.openingAborted() {
		return nil, errWindowClosedDuringOpen
	}
	wh.physWidth, wh.physHeight = physW, physH
	pipe.physWidth, pipe.physHeight = physW, physH

	target := pw.Target()
	if wh.openingAborted() {
		return nil, errWindowClosedDuringOpen
	}
	wh.targetKind = target.Kind
	w.metricSetHasPresentationBinder(target.Binder != nil)
	if exec, ok := h.exec.impl.(*threadedRenderExecutor); ok && exec != nil && exec.isThreadedActive() {
		openingExec = exec
		if oto, ok := pw.(platform.OffThreadSurfaceOwner); ok {
			wh.offThreadSurface = true
			oto.SetOffThreadSurface(true)
		}
		if wh.openingAborted() {
			return nil, errWindowClosedDuringOpen
		}
		if h.exec.impl != exec || !exec.isThreadedActive() {
			if err := wh.reconcileOpeningThreadedSwitch(h, exec, false, target); err != nil {
				return nil, err
			}
			openingExec = nil
		} else {
			wh.surfaceGen++
			wh.surfaceState = realSurfaceOpening
			exec.registerWindow(wh, target, fonts)
			registeredOnExec = true
			if wh.openingAborted() {
				return nil, errWindowClosedDuringOpen
			}
		}
	} else {
		if err := wh.createOpeningInlineSurface(h, target); err != nil {
			return nil, err
		}
	}
	w.syncNativeGeometry(true)
	if wh.openingAborted() {
		return nil, errWindowClosedDuringOpen
	}
	if openingExec != nil && (h.exec.impl != openingExec || !openingExec.isThreadedActive()) {
		if err := wh.reconcileOpeningThreadedSwitch(h, openingExec, registeredOnExec, target); err != nil {
			return nil, err
		}
	}
	if physW > 0 && physH > 0 {
		wh.presentDirty = presentDirtySurfaceConfig | presentDirtyFrame
	}
	w.setOnNeedsFrame(wh.onNeedsFrame)
	w.closeSelf = wh.requestForceClose

	wh.state = realWinOpen
	h.winOpenGen++
	h.zeroWinSettle = zeroWinSettleReq{}
	a.postMu.Lock()
	w.async.countedDrainable = true
	a.drainableWinCount++
	a.postMu.Unlock()
	a.windows = append(a.windows, w)
	handedOff = true

	committed := false
	defer func() {
		if !committed {
			wh.rollbackFailedOpen()
		}
	}()
	a.notifyWindowAdded(w)
	if w.closed || wh.state >= realWinClosing {
		committed = true
		return nil, errWindowClosedDuringOpen
	}
	committed = true
	a.profileAttachWindow(w, winStart)

	if !opts.Hidden && wh.platVisible {
		wh.requestNativeFrame()
	}
	return w, nil
}

func (wh *realWindowHost) createOpeningInlineSurface(h *realAppHost, target platform.SurfaceTarget) error {
	if err := h.ensureGPU(wh.win.pipeline.fonts); err != nil {
		return err
	}
	if wh.openingAborted() {
		return errWindowClosedDuringOpen
	}
	var surf renderSurface
	err := h.withGPUOp(func() error {
		var serr error
		surf, serr = h.gpu.newSurface(target)
		return serr
	})
	if err != nil {
		return err
	}
	wh.surface = surf
	wh.surfaceGen++
	wh.surfaceState = realSurfaceReady
	if wh.openingAborted() {
		return errWindowClosedDuringOpen
	}
	return nil
}

// reconcileOpeningThreadedSwitch handles a reentrant fallbackToInline() or
// orphanThreadedExecutor() observed after SetOffThreadSurface(true) or
// syncNativeGeometry(true) while w is still opening.
func (wh *realWindowHost) reconcileOpeningThreadedSwitch(
	h *realAppHost,
	exec *threadedRenderExecutor,
	registered bool,
	target platform.SurfaceTarget,
) error {
	if h.exec.impl == exec && exec.isThreadedActive() {
		return nil
	}
	if registered && exec.isDestroyAbandoned() {
		// Render thread may still be stuck touching target inside cmdCreateSurface;
		// mark the window orphaned rather than creating a second inline surface.
		wh.surfaceGen++
		wh.surfaceState = realSurfaceOrphaned
		wh.animBackpressured = false
		return nil
	}
	if wh.offThreadSurface {
		wh.clearOffThreadSurfaceOwner()
		if wh.openingAborted() {
			return errWindowClosedDuringOpen
		}
	}
	wh.surfaceGen++
	wh.surfaceState = realSurfaceNone
	wh.surface = nil
	wh.animBackpressured = false
	return wh.createOpeningInlineSurface(h, target)
}

func (wh *realWindowHost) abortOpening(pw platform.Window, hasSurface bool) any {
	wh.state = realWinClosing
	wh.rollbackInProgress = true
	defer func() {
		wh.state = realWinClosed
		wh.appHost.requestZeroWindowSettle(false, wh.appHost.winOpenGen)
	}()
	var firstPanic any
	keepOffThread := false
	if hasSurface {
		var surfPanic any
		outerPanic := callRecover(func() {
			keepOffThread, surfPanic = wh.releaseSurfaceWithDeferredDestroyTracked()
		})
		firstPanic = mergePanic(firstPanic, mergePanic(surfPanic, outerPanic))
	}
	if !keepOffThread && wh.offThreadSurface && wh.surfaceState != realSurfaceOrphaned {
		firstPanic = mergePanic(firstPanic, callRecover(wh.clearOffThreadSurfaceOwner))
	}
	if pw != nil {
		firstPanic = mergePanic(firstPanic, callRecover(pw.Close))
	}
	return firstPanic
}

func (wh *realWindowHost) rollbackFailedOpen() {
	if wh == nil || wh.state == realWinClosed {
		return
	}
	wh.rollbackInProgress = true
	if wh.state < realWinClosing {
		wh.state = realWinClosing
	}
	defer func() {
		wh.state = realWinClosed
		wh.appHost.requestZeroWindowSettle(false, wh.appHost.winOpenGen)
	}()
	// Surface-first release before closing native window and destroying core tree.
	// Isolate secondary panics so the primary OpenWindow panic is never masked
	// and native close + destroyCore always run without leaving an orphan window.
	_ = callRecover(wh.releaseSurfaceWithDeferredDestroy)
	if pw, permit := wh.win.acquireWindowOutbound(); permit == outboundNative {
		_ = callRecover(pw.Close)
	}
	if !wh.win.closed {
		_ = callRecover(func() {
			wh.win.destroyCore(windowDestroyHooks{})
		})
	}
}

func (wh *realWindowHost) withSurfaceOp(fn func(renderSurface)) bool {
	if wh == nil || wh.appHost == nil || wh.surface == nil {
		return false
	}
	h := wh.appHost
	surf := wh.surface
	wh.surfaceOpDepth++
	h.gpuOpDepth++
	completed := false
	defer func() {
		wh.surfaceOpDepth--
		h.gpuOpDepth--
		if wh.surfaceOpDepth == 0 && wh.pendingSurfaceDestroy != nil {
			pendingSurf := wh.pendingSurfaceDestroy
			abandon := wh.pendingSurfaceAbandon
			releaseHold := wh.pendingSurfaceHoldRelease
			wh.pendingSurfaceDestroy = nil
			wh.pendingSurfaceAbandon = false
			wh.pendingSurfaceHoldRelease = nil
			wh.destroySurfaceNow(pendingSurf, abandon, releaseHold)
		}
		if !completed {
			// Ordinary Go panic unwind: surface resources were released above
			// to prevent leaks; skip zero-window settle, callbacks, and Quit.
			if h.gpuOpDepth == 0 {
				h.maybeEnqueueUIPumpAtSafepointSafe()
			}
			return
		}
		if h.gpuOpDepth == 0 {
			h.flushDeferredZeroWindowSettle()
			h.notifyWaitersAtHostSafepoint()
			h.maybeEnqueueUIPumpAtSafepoint()
		}
	}()
	fn(surf)
	completed = true
	return true
}

func (wh *realWindowHost) destroySurfaceNow(surf renderSurface, abandon bool, releaseHold func()) {
	if surf == nil {
		if releaseHold != nil {
			releaseHold()
		}
		return
	}
	closeReturned := false
	defer func() {
		if closeReturned && releaseHold != nil {
			releaseHold()
		}
	}()
	wh.appHost.withGPUOpVoid(func() {
		if abandon {
			surf.Abandon()
		} else {
			surf.Close()
		}
		closeReturned = true
	})
}

func (wh *realWindowHost) releaseSurfaceWithDeferredDestroy() {
	_, releasePanic := wh.releaseSurfaceWithDeferredDestroyTracked()
	if releasePanic != nil {
		panic(releasePanic)
	}
}

// releaseSurfaceWithDeferredDestroyTracked releases wh's inline or threaded
// GPU surface and reports whether offThreadSurface ownership must remain set
// because destruction is either deferred asynchronously (awaiting
// receiptWindowClosed) or abandoned on a stuck render thread, along with any
// recovered callback panic.
func (wh *realWindowHost) releaseSurfaceWithDeferredDestroyTracked() (bool, any) {
	if wh == nil {
		return false, nil
	}
	if wh.surface != nil {
		wh.surfaceState = realSurfaceNone
		wh.animBackpressured = false
		var releaseHold func()
		if pw, permit := wh.win.acquireWindowOutbound(); permit == outboundNative {
			if dd, ok := pw.(platform.DeferredDestroy); ok {
				releaseHold = dd.HoldDestroy()
			}
		}
		surf := wh.surface
		wh.surface = nil
		abandon := releaseHold == nil && wh.targetKind == platform.SurfaceXlib
		if wh.surfaceOpDepth > 0 {
			wh.pendingSurfaceDestroy = surf
			wh.pendingSurfaceAbandon = abandon
			wh.pendingSurfaceHoldRelease = releaseHold
			return false, nil
		}
		destroyPanic := callRecover(func() {
			wh.destroySurfaceNow(surf, abandon, releaseHold)
		})
		var offThreadPanic any
		if wh.offThreadSurface {
			offThreadPanic = callRecover(wh.clearOffThreadSurfaceOwner)
		}
		return false, mergePanic(destroyPanic, offThreadPanic)
	}
	if wh.appHost != nil {
		if exec, ok := wh.appHost.exec.impl.(*threadedRenderExecutor); ok && exec != nil && exec.isThreadedActive() &&
			(wh.surfaceState == realSurfaceOpening || wh.surfaceState == realSurfaceReady) {
			wh.surfaceState = realSurfaceNone
			wh.animBackpressured = false
			var releaseHold func()
			if pw, permit := wh.win.acquireWindowOutbound(); permit == outboundNative {
				if dd, ok := pw.(platform.DeferredDestroy); ok {
					releaseHold = dd.HoldDestroy()
				}
			}
			abandon := releaseHold == nil && wh.targetKind == platform.SurfaceXlib
			if releaseHold != nil {
				lease := &closeLease{hold: releaseHold, counted: true}
				exec.closeWindowAsync(wh, lease, abandon)
				return true, nil
			}
			stopped, stopPanic := exec.stopWindowBounded(wh.appHost, wh, exec.getStopWindowTimeout(), abandon)
			var offThreadPanic any
			if stopped && wh.offThreadSurface {
				offThreadPanic = callRecover(wh.clearOffThreadSurfaceOwner)
			}
			return !stopped, mergePanic(stopPanic, offThreadPanic)
		}
	}
	wasOrphaned := wh.surfaceState == realSurfaceOrphaned
	wh.surfaceState = realSurfaceNone
	wh.animBackpressured = false
	if wasOrphaned {
		return true, nil
	}
	var offThreadPanic any
	if wh.offThreadSurface {
		offThreadPanic = callRecover(wh.clearOffThreadSurfaceOwner)
	}
	return false, offThreadPanic
}

func (wh *realWindowHost) closeNativeAndCore() {
	wh.appHost.enterAgentBusy()
	completed := false
	defer func() {
		wh.appHost.leaveAgentBusy(completed)
	}()
	var closePanic any
	if pw, permit := wh.win.acquireWindowOutbound(); permit == outboundNative {
		closePanic = callRecover(pw.Close)
	}
	var handlePanic any
	if wh.state != realWinClosed {
		handlePanic = callRecover(wh.handleClosed)
	}
	if merged := mergePanic(closePanic, handlePanic); merged != nil {
		panic(merged)
	}
	completed = true
}

func (wh *realWindowHost) requestForceClose() {
	if wh == nil || wh.state >= realWinClosing || wh.win.closed {
		return
	}
	wh.closeNativeAndCore()
}

func (wh *realWindowHost) shutdownCloseWindow() {
	if wh == nil || wh.state == realWinClosed {
		return
	}
	wh.closeNativeAndCore()
}

func (wh *realWindowHost) flushZeroWindowSettleAtSafepoint(completed bool) {
	if !completed || wh == nil || wh.appHost == nil || wh.appHost.hostCallbackDepth != 0 {
		return
	}
	wh.appHost.flushDeferredZeroWindowSettle()
}

func (wh *realWindowHost) handleCloseRequested() bool {
	if wh == nil || wh.state != realWinOpen || wh.win == nil || wh.win.closed {
		return true
	}
	fn := wh.win.meta.onCloseRequest
	if fn == nil {
		return true
	}
	tok := pushActiveUIApp(wh.win.app)
	defer popActiveUIApp(tok)
	var res bool
	wh.win.app.runHostCallbackScope(func() {
		res = fn(wh.win.windowEventCx())
	})
	return res
}

func (wh *realWindowHost) handleClosed() {
	if wh == nil || wh.state == realWinClosed || wh.state == realWinClosing {
		return
	}
	if wh.state == realWinOpening {
		wh.state = realWinClosed
		return
	}
	wh.state = realWinClosing
	h := wh.appHost
	w := wh.win
	a := w.app

	h.enterAgentBusy()
	completed := false
	defer func() {
		h.leaveAgentBusy(completed)
		if completed {
			h.maybeEnqueueUIPumpAtSafepoint()
		} else {
			h.maybeEnqueueUIPumpAtSafepointSafe()
		}
	}()

	snapGen := h.winOpenGen

	geomPanic := callRecover(func() {
		w.syncNativeGeometry(false)
	})

	// ADR-066 paired active-change notification before closing if previously active
	// (including reentrant close triggered during setActive(false) before notify).
	// Isolate panics so Surface release and destroyCore ALWAYS execute and never
	// leave a live Surface behind for a subsequent Device teardown UAF.
	var activePanic any
	if !wh.rollbackInProgress {
		activePanic = callRecover(func() {
			if w.active {
				w.setActive(false)
			} else if w.meta.lastReportedActive {
				w.notifyOnActiveChange(false)
			}
		})
	}

	// Surface-first release (respecting DeferredDestroy and X11 Abandon).
	// Isolate panics so destroyCore ALWAYS executes and advances wh.state to realWinClosed.
	surfacePanic := callRecover(wh.releaseSurfaceWithDeferredDestroy)
	priorPanic := mergePanic(mergePanic(geomPanic, activePanic), surfacePanic)

	finishClosed := func(unwinding bool) {
		wh.state = realWinClosed
		if unwinding || priorPanic != nil {
			return
		}
		if !wh.rollbackInProgress && w.meta.onClosed != nil {
			onClosed := w.meta.onClosed
			w.meta.onClosed = nil
			func() {
				h.hostCallbackDepth++
				h.enterAgentBusy()
				completedOnClosed := false
				defer func() {
					h.hostCallbackDepth--
					h.leaveAgentBusy(completedOnClosed)
					if h.hostCallbackDepth == 0 {
						if completedOnClosed {
							h.maybeEnqueueUIPumpAtSafepoint()
						} else {
							h.maybeEnqueueUIPumpAtSafepointSafe()
						}
					}
				}()
				tok := pushActiveUIApp(a)
				defer popActiveUIApp(tok)
				onClosed()
				completedOnClosed = true
			}()
		}

		// Zero-window GPU release & quit-on-last only after all reentrant callbacks
		// and active resource leases, re-verifying len(a.windows) == 0, !h.isStopping(),
		// and winOpenGen == snapGen (D4674).
		if !h.isStopping() && len(a.windows) == 0 && h.winOpenGen == snapGen {
			h.requestZeroWindowSettle(a.quitOnLast, snapGen)
		}
		wh.flushZeroWindowSettleAtSafepoint(true)
		h.maybeEnqueueUIPumpAtSafepoint()
	}

	// Core window tree, timers, async tasks, system integration, and OnWindowRemoved.
	// Refresh snapGen immediately before removeWindow so temporary windows opened and
	// closed during deferred OnUnmount teardown do not block zero-window GPU release.
	var destroyPanic any
	if !w.closed {
		destroyPanic = callRecover(func() {
			w.destroyCore(windowDestroyHooks{
				beforeRemoveWindow: func() { snapGen = h.winOpenGen },
				afterFinalize:      finishClosed,
			})
		})
	} else {
		destroyPanic = callRecover(func() {
			finishClosed(priorPanic != nil)
		})
	}
	if merged := mergePanic(priorPanic, destroyPanic); merged != nil {
		panic(merged)
	}
	completed = true
}

func (wh *realWindowHost) isOccluded() bool {
	if wh == nil || wh.win == nil {
		return false
	}
	pw, permit := wh.win.acquireWindowOutbound()
	if permit != outboundNative {
		return false
	}
	if occ, ok := pw.(platform.Occlusion); ok {
		return occ.Occluded()
	}
	return false
}

func (wh *realWindowHost) openingAborted() bool {
	return wh.state != realWinOpening || wh.appHost.isStopping()
}

func (wh *realWindowHost) isOpen() bool {
	return wh != nil && wh.win != nil && wh.state == realWinOpen && !wh.win.closed
}

func (wh *realWindowHost) isOpenOrOpening() bool {
	return wh != nil && wh.win != nil && (wh.state == realWinOpening || wh.state == realWinOpen) && !wh.win.closed
}

func (wh *realWindowHost) canDispatchEvent() bool {
	return wh.isOpen()
}

func (wh *realWindowHost) onNeedsFrame() {
	if wh == nil || wh.win == nil || wh.win.app == nil {
		return
	}
	wh.win.app.checkUIThread("realWindowHost.onNeedsFrame")
	if !wh.isOpen() || wh.appHost.isStopping() {
		return
	}
	wh.win.metricInvalidated()
	if wh.txDepth > 0 {
		wh.needsDeferredWake = true
		return
	}
	wh.requestNativeFrame()
}

func (wh *realWindowHost) requestNativeFrame() {
	if !wh.isOpen() || wh.frameRequested || wh.appHost.isStopping() {
		return
	}
	pw, permit := wh.win.acquireWindowOutbound()
	if permit != outboundNative {
		return
	}
	wh.frameRequested = true
	idleProbeRecordFrameRequest()
	pw.RequestFrame()
}

func (wh *realWindowHost) runTx(fn func()) {
	wh.beginTx()
	wh.appHost.enterAgentBusy()
	completed := false
	defer func() {
		endCompleted := false
		defer func() {
			wh.appHost.leaveAgentBusy(endCompleted)
		}()
		wh.endTx(completed)
		endCompleted = completed
	}()
	fn()
	completed = true
}

func (wh *realWindowHost) beginTx() {
	wh.txDepth++
	if wh.appHost != nil {
		wh.appHost.hostCallbackDepth++
	}
}

func (wh *realWindowHost) endTx(completed bool) {
	wh.txDepth--
	if wh.appHost != nil {
		wh.appHost.hostCallbackDepth--
	}
	if wh.txDepth > 0 {
		return
	}
	if !completed || !wh.isOpen() || wh.appHost.isStopping() {
		wh.needsDeferredWake = false
		wh.flushZeroWindowSettleAtSafepoint(completed)
		if wh.appHost != nil {
			if completed {
				wh.appHost.maybeEnqueueUIPumpAtSafepoint()
			} else {
				wh.appHost.maybeEnqueueUIPumpAtSafepointSafe()
			}
		}
		return
	}
	if wh.needsDeferredWake {
		wh.needsDeferredWake = false
		wh.requestNativeFrame()
	}
	wh.flushZeroWindowSettleAtSafepoint(completed)
	if wh.appHost != nil {
		wh.appHost.maybeEnqueueUIPumpAtSafepoint()
	}
}

func (wh *realWindowHost) handleResized(width, height, scale float32) {
	if !wh.canDispatchEvent() {
		return
	}
	idleProbeRecordExternal(idleExtResizeMove)
	pw, permit := wh.win.admitWindowOutbound()
	if permit != outboundNative {
		return
	}
	p := wh.win.pipeline
	widthChanged := false
	heightChanged := false
	scaleChanged := false
	if width > 0 && isFinite(width) && p.viewWidth != width {
		p.viewWidth = width
		widthChanged = true
	}
	if height > 0 && isFinite(height) && p.viewHeight != height {
		p.viewHeight = height
		heightChanged = true
	}
	ns := normalizeScale(scale)
	if p.viewScale != ns {
		p.viewScale = ns
		scaleChanged = true
	}
	physicalChanged := false
	physW, physH := snapshotWindowPhysSize(pw, p.viewWidth, p.viewHeight, p.viewScale)
	if physW != wh.physWidth || physH != wh.physHeight {
		wh.physWidth, wh.physHeight = physW, physH
		p.physWidth, p.physHeight = physW, physH
		wh.presentDirty |= presentDirtySurfaceConfig | presentDirtyFrame
		physicalChanged = true
		wh.appHost.executor().updateWindowSize(wh, physW, physH)
	}
	logicalOrScaleChanged := widthChanged || heightChanged || scaleChanged
	changed := logicalOrScaleChanged || physicalChanged

	geometryChanged := wh.win.syncNativeGeometry(true)
	if !wh.canDispatchEvent() {
		return
	}
	if logicalOrScaleChanged || geometryChanged {
		wh.win.markGeometryChanged()
	}
	if !changed {
		return
	}
	if root := p.tree.rootNode(); root != nil {
		p.tree.markDirty(root, dirtyLayout|dirtyPaint|dirtySemantics|dirtySummary)
	}
	p.tree.sem.dirty = true
	p.render.visualStale = true
	wh.win.markCursorDirty()
	wh.runTx(func() {
		if scaleChanged {
			wh.win.commitWindowScale(p.viewScale)
			if !wh.canDispatchEvent() {
				return
			}
		}
		wh.onNeedsFrame()
	})
}

func (wh *realWindowHost) handleStateChanged() {
	if !wh.canDispatchEvent() {
		return
	}
	idleProbeRecordExternal(idleExtResizeMove)
	changed := wh.win.syncNativeGeometry(true)
	if !wh.canDispatchEvent() {
		return
	}
	if changed {
		wh.win.markGeometryChanged()
	}
}

func (wh *realWindowHost) handleMoved() {
	if !wh.canDispatchEvent() {
		return
	}
	idleProbeRecordExternal(idleExtResizeMove)
	// Sample Placement() immediately on the existing platform Moved callback.
	// On X11, MapNotify/_NET_FRAME_EXTENTS may silently refresh backend cache
	// without emitting Moved (ADR-066 §4.6, FOLLOWUPS #56).
	wh.win.syncNativeGeometry(false)
	if !wh.canDispatchEvent() {
		return
	}
	wh.win.markGeometryChanged()
}

func (wh *realWindowHost) handleVisibilityChanged(visible bool) {
	if !wh.canDispatchEvent() {
		return
	}
	idleProbeRecordExternal(idleExtVisibility)
	// VisibilityChanged ONLY updates the platform confirmation phase platVisible;
	// it never writes back to Window.hidden (H2 single source of truth).
	wh.platVisible = visible
	geometryChanged := wh.win.syncNativeGeometry(visible)
	if !wh.canDispatchEvent() {
		return
	}
	if geometryChanged {
		wh.win.markGeometryChanged()
	}
	if !visible {
		wh.animBackpressured = false
		wh.appHost.executor().revokeWindow(wh)
		return
	}
	wh.animBackpressured = false
	wh.appHost.executor().permitWindow(wh)
	wh.skipStreak = 0
	if wh.presentDirty != 0 || wh.win.pipeline.hasUnsettledFrameWork() || wh.win.pipeline.needsAnimationFrame() || (wh.win.pipeline.tree != nil && wh.win.pipeline.tree.hasPendingCommitEffects()) {
		wh.onNeedsFrame()
	}
}

func (wh *realWindowHost) handleFocusChanged(focused bool) {
	if !wh.canDispatchEvent() {
		return
	}
	idleProbeRecordExternal(idleExtFocus)
	wh.runTx(func() {
		wh.win.setActive(focused)
	})
}

func (wh *realWindowHost) canStartFrameNow() bool {
	if wh == nil || wh.win == nil || wh.surfaceOpDepth > 0 || wh.appHost.isHostBusyForSideEffects() {
		return false
	}
	_, blocked := frameStartBlockedPhase(wh.win.app, wh.win.pipeline)
	return !blocked
}

func (wh *realWindowHost) updateFrameClock(info platform.FrameInfo) {
	if wh == nil {
		return
	}
	if info.Interval > 0 {
		wh.displayInterval = info.Interval
	}
	if info.ResetPrediction {
		wh.lastFrameTarget = time.Time{}
	}
	if !info.Target.IsZero() {
		wh.lastFrameTarget = info.Target
	}
}

func (wh *realWindowHost) handleFrame(info platform.FrameInfo) {
	if !wh.isOpen() || wh.appHost.isStopping() {
		return
	}
	idleProbeRecordPlatformFrameCallback()
	h := wh.appHost
	wh.frameRequested = false
	wh.updateFrameClock(info)
	if info.ContentLost {
		idleProbeRecordExternal(idleExtContentLost)
		wh.presentDirty |= presentDirtyFrame
	}
	if !wh.canStartFrameNow() {
		wh.onNeedsFrame()
		return
	}

	wh.beginTx()
	wh.framePhase = realFramePreDrain
	completed := false
	defer func() {
		wh.finishFrameTx(completed)
	}()
	wh.runFrameBody(h, info)
	completed = true
}

func (wh *realWindowHost) isAnimOnlyFrame() bool {
	w := wh.win
	p := w.pipeline
	return w.pendingInsets == nil &&
		!w.hasDueOrPendingTimerWork() &&
		!p.hasUnsettledFrameWork() &&
		!p.lifecycle.hasPostEvents() &&
		!w.input.canDrainPendingInputs() &&
		!w.ime.sync.syncDirty &&
		!w.cursor.dirty &&
		w.cursor.phase != cursorFlushDeferred &&
		wh.presentDirty == 0 &&
		p.needsAnimationFrame()
}

func (wh *realWindowHost) handleAbandonedLimitReached() {
	if wh == nil || wh.appHost == nil || wh.surfaceState == realSurfaceOrphaned {
		return
	}
	wh.surfaceState = realSurfaceOrphaned
	wh.animBackpressured = false
	if !wh.isOpen() {
		return
	}
	if wh.appHost.canDispatchErrorAtSafepoint() {
		wh.win.reportWindowError(errWindowScenePoolExhausted)
		return
	}
	wh.appHost.pendingEffects = append(wh.appHost.pendingEffects, renderEffect{
		kind:        effectWindowError,
		wh:          wh,
		err:         errWindowScenePoolExhausted,
		surfaceGen:  wh.surfaceGen,
		deviceEpoch: wh.appHost.currentDeviceEpoch(),
	})
}

func (wh *realWindowHost) runFrameBody(h *realAppHost, info platform.FrameInfo) {
	w := wh.win
	p := w.pipeline

	if !w.drainAppWork() || wh.shouldAbortFrame() {
		return
	}
	wh.needsDeferredWake = false

	exec := h.executor()
	if exec.isThreadedActive() && !info.SyncResize && wh.isAnimOnlyFrame() && exec.tryEnterAnimBackpressure(wh) {
		wh.animBackpressured = true
		return
	}

	wh.framePhase = realFrameActive
	h.enterAgentBusy()

	w.metricManagedFrameBegin(info.Signal, info.Interval)
	defer func() { w.metricManagedFrameEnd() }()

	p.runFrame()
	if p.counters.Paints != wh.seenPaints {
		wh.seenPaints = p.counters.Paints
		wh.presentDirty |= presentDirtyFrame
	}

	// D4671 safepoint check BEFORE Surface.Configure / Surface.Render:
	// if Terminate() deferred while frame pipeline ran, skip GPU submission
	// and suppress any follow-up RequestFrame.
	if wh.shouldAbortFrame() {
		wh.needsDeferredWake = false
		return
	}

	if wh.presentDirty == 0 {
		exec = h.executor()
		if info.SyncResize && exec.isThreadedActive() && wh.submittedGen > wh.lastAckedGen && exec.hasFrameActive(wh) {
			exec.promoteSyncResize(h, wh)
		}
		return
	}
	if !wh.platVisible || w.hidden || wh.isOccluded() || wh.shouldAbortFrame() || wh.physWidth <= 0 || wh.physHeight <= 0 || wh.surfaceState == realSurfaceOrphaned {
		return
	}
	// Re-read the active executor AFTER p.runFrame() and wh.isOccluded() because
	// either external call may have triggered fallbackToInline() or orphan.
	exec = h.executor()
	if exec.isThreadedActive() {
		if wh.surfaceState != realSurfaceOpening && wh.surfaceState != realSurfaceReady {
			return
		}
		if p.render.abandonedLimitReached() {
			wh.handleAbandonedLimitReached()
			return
		}
	} else if wh.surface == nil {
		if wh.surfaceState == realSurfaceNone && h.openGPU != nil && wh.win.plat != nil {
			wh.ensureInlineSurface()
		}
		if wh.surface == nil {
			return
		}
	}
	sc := p.render.presentedScene()
	if sc == nil {
		return
	}
	exec.submitFrame(h, wh, sc, info)
}

func (wh *realWindowHost) ensureInlineSurface() {
	h := wh.appHost
	if h == nil || wh.win == nil {
		return
	}
	pw, permit := wh.win.admitWindowOutbound()
	if permit != outboundNative {
		return
	}
	if err := h.ensureGPU(wh.win.pipeline.fonts); err != nil {
		wh.handleInlineSurfaceCreateError(err)
		return
	}
	target := pw.Target()
	if wh.shouldAbortFrame() {
		return
	}
	var surf renderSurface
	err := h.withGPUOp(func() error {
		var serr error
		surf, serr = h.gpu.newSurface(target)
		return serr
	})
	if err != nil {
		wh.handleInlineSurfaceCreateError(err)
		return
	}
	wh.surface = surf
	wh.targetKind = target.Kind
	wh.win.metricSetHasPresentationBinder(target.Binder != nil)
	wh.surfaceGen++
	wh.surfaceState = realSurfaceReady
	wh.presentDirty |= presentDirtySurfaceConfig | presentDirtyFrame
	if wh.shouldAbortFrame() {
		wh.releaseSurfaceWithDeferredDestroy()
	}
}

func (wh *realWindowHost) handleInlineSurfaceCreateError(err error) {
	if wh == nil || err == nil {
		return
	}
	wh.win.reportWindowError(err)
	if !wh.shouldAbortFrame() {
		wh.appHost.handleFatalGPUError(err)
	}
}

func (wh *realWindowHost) shouldAbortFrame() bool {
	return !wh.isOpen() || wh.appHost.isStopping()
}

func (wh *realWindowHost) finishFrameTx(completed bool) {
	prevPhase := wh.framePhase
	wh.framePhase = realFrameIdle
	wh.txDepth--
	if wh.appHost != nil {
		wh.appHost.hostCallbackDepth--
	}
	safepointOK := false
	defer func() {
		if prevPhase == realFrameActive {
			wh.appHost.leaveAgentBusy(safepointOK)
		} else if safepointOK {
			wh.appHost.notifyWaitersAtHostSafepoint()
		}
		if wh.appHost != nil {
			if completed {
				wh.appHost.maybeEnqueueUIPumpAtSafepoint()
			} else {
				wh.appHost.maybeEnqueueUIPumpAtSafepointSafe()
			}
		}
	}()
	if !completed || wh.shouldAbortFrame() {
		wh.needsDeferredWake = false
		wh.flushZeroWindowSettleAtSafepoint(completed)
		safepointOK = completed
		return
	}
	w := wh.win
	p := w.pipeline
	needMore := wh.needsDeferredWake ||
		(!wh.animBackpressured && p.needsAnimationFrame()) ||
		w.hasDueTimersNow() ||
		p.hasUnsettledFrameWork() ||
		p.lifecycle.hasPostEvents() ||
		(p.tree != nil && p.tree.hasPendingCommitEffects()) ||
		w.input.hasPendingWork()
	wh.needsDeferredWake = false
	if needMore {
		wh.requestNativeFrame()
	}
	wh.flushZeroWindowSettleAtSafepoint(completed)
	safepointOK = completed
}

func (wh *realWindowHost) scheduleRetryWake() {
	if wh == nil || !wh.isOpen() || wh.appHost == nil || wh.appHost.isStopping() || !wh.platVisible || wh.isOccluded() {
		return
	}
	if wh.appHost.syncWaitDepth > 0 {
		wh.appHost.pendingEffects = append(wh.appHost.pendingEffects, renderEffect{
			kind:        effectWindowWake,
			wh:          wh,
			surfaceGen:  wh.surfaceGen,
			deviceEpoch: wh.appHost.currentDeviceEpoch(),
		})
		return
	}
	wh.onNeedsFrame()
}

func (wh *realWindowHost) clearAnimBackpressureAndWake(stageWake bool) {
	wasBackpressured := wh.animBackpressured
	wh.animBackpressured = false
	if !wasBackpressured || !wh.isOpen() || !wh.platVisible || !wh.win.pipeline.needsAnimationFrame() {
		return
	}
	if stageWake {
		wh.appHost.pendingEffects = append(wh.appHost.pendingEffects, renderEffect{
			kind:        effectWindowWake,
			wh:          wh,
			surfaceGen:  wh.surfaceGen,
			deviceEpoch: wh.appHost.currentDeviceEpoch(),
		})
		return
	}
	if !wh.isOccluded() {
		wh.onNeedsFrame()
	}
}

func (wh *realWindowHost) notePresentedForIdleProbe(stageWake bool) {
	if !wh.isOpen() || wh.win.hidden || !wh.platVisible {
		return
	}
	if !stageWake {
		idleProbeNotePresent(wh.win.app)
		return
	}
	if idleProbeMarkFirstPresent() {
		wh.appHost.pendingEffects = append(wh.appHost.pendingEffects, renderEffect{
			kind:        effectIdleProbeFirstPresent,
			deviceEpoch: wh.appHost.currentDeviceEpoch(),
		})
	}
}

func (wh *realWindowHost) applyPresentedVisualState(
	kind receiptKind,
	submitGen uint64,
	acquireStalled bool,
	stageWake bool,
) {
	if wh == nil || wh.appHost == nil {
		return
	}
	switch kind {
	case receiptSurfaceReady:
		if wh.appHost.executor().isThreadedActive() && wh.surfaceState == realSurfaceOpening {
			wh.surfaceState = realSurfaceReady
		}
	case receiptSlotFreed:
		wh.clearAnimBackpressureAndWake(stageWake)
	case receiptFramePresented:
		if submitGen > wh.visualGen {
			wh.visualGen = submitGen
		}
		wh.presentedFrames++
		if acquireStalled && wh.win != nil {
			slog.Debug("core: render acquire stalled", "window_id", wh.win.id)
		}
		wh.notePresentedForIdleProbe(stageWake)
		wh.clearAnimBackpressureAndWake(stageWake)
	case receiptSurfaceCreateFailed, receiptWindowClosed, receiptScreenshotDone:
	}
}

func (wh *realWindowHost) handleRenderError(err error, fromConfigure bool) {
	if err == nil {
		return
	}
	// Strict errors.Is order: ErrOccluded / ErrRevoked BEFORE ErrSkipped.
	if errors.Is(err, gpu.ErrOccluded) {
		wh.skipStreak = 0
		return
	}
	if errors.Is(err, gpu.ErrRevoked) {
		wh.skipStreak = 0
		wh.scheduleRetryWake()
		return
	}
	if errors.Is(err, gpu.ErrSkipped) {
		wh.skipStreak++
		if wh.skipStreak <= maxConsecutiveSkipWake {
			wh.scheduleRetryWake()
		}
		return
	}
	if errors.Is(err, gpu.ErrSceneContent) {
		wh.win.reportWindowError(err)
		return
	}

	stage, _ := webgpu.StageOf(err)
	wh.win.reportWindowError(err)
	if fromConfigure && stage == webgpu.StageSurface {
		// Preserve presentDirtySurfaceConfig so a subsequent resize can reconfigure.
		return
	}
	if stage == webgpu.StageDeviceLost || stage == webgpu.StageDevice || stage == webgpu.StageAdapter || stage == webgpu.StageLibrary || stage == webgpu.StageSurface {
		wh.appHost.handleFatalGPUError(err)
	}
}

// realWindowHandler adapts platform.Handler to realWindowHost.
type realWindowHandler struct {
	win  *Window
	host *realWindowHost
}

var (
	_ platform.Handler             = (*realWindowHandler)(nil)
	_ platform.PresentationHandler = (*realWindowHandler)(nil)
)

func (h *realWindowHandler) Frame(info platform.FrameInfo) {
	h.host.handleFrame(info)
}

func (h *realWindowHandler) Resized(width, height, scale float32) {
	h.host.handleResized(width, height, scale)
}

func (h *realWindowHandler) canDispatchExternalEvent() bool {
	return h != nil && h.host != nil && h.host.canDispatchEvent()
}

func (h *realWindowHandler) StateChanged() {
	h.host.handleStateChanged()
}

func (h *realWindowHandler) Moved() {
	h.host.handleMoved()
}

func (h *realWindowHandler) TitleBarChanged() {}

func (h *realWindowHandler) WindowRegionAt(float32, float32) platform.WindowRegion {
	return platform.WindowRegionClient
}

func (h *realWindowHandler) Pointer(e platform.PointerEvent) {
	h.host.handlePointer(e)
}

func (h *realWindowHandler) Scroll(e platform.ScrollEvent) {
	h.host.handleScroll(e)
}

func (h *realWindowHandler) Key(e platform.KeyEvent) bool {
	return h.host.handleKey(e)
}

func (h *realWindowHandler) Text(text string) {
	h.host.handleText(text)
}

func (h *realWindowHandler) Preedit(platform.PreeditEvent) {}

func (h *realWindowHandler) IMECommit(platform.IMECommitEvent) {}

func (h *realWindowHandler) ReplaceText(int, int, string) {}

func (h *realWindowHandler) SelectText(int, int) {}

func (h *realWindowHandler) TextState() (platform.TextState, bool) {
	return platform.TextState{}, false
}

func (h *realWindowHandler) TextRect(int, int) (float32, float32, float32, float32, bool) {
	return 0, 0, 0, 0, false
}

func (h *realWindowHandler) TextIndexAt(float32, float32) int {
	return -1
}

func (h *realWindowHandler) FocusChanged(focused bool) {
	h.host.handleFocusChanged(focused)
}

func (h *realWindowHandler) VisibilityChanged(visible bool) {
	h.host.handleVisibilityChanged(visible)
}

func (h *realWindowHandler) CloseRequested() bool {
	if h.canDispatchExternalEvent() {
		idleProbeRecordExternal(idleExtAppLifecycle)
	}
	return h.host.handleCloseRequested()
}

func (h *realWindowHandler) Closed() {
	if h != nil && h.host != nil && h.host.isOpen() {
		idleProbeRecordExternal(idleExtAppLifecycle)
	}
	h.host.handleClosed()
}

func (h *realWindowHandler) AXAction(string, string) {}

func (h *realWindowHandler) HostEvent(string, any) {}

func (h *realWindowHandler) Presented(fb platform.PresentationFeedback) {
	if h == nil {
		return
	}
	if h.host != nil && fb.RefreshInterval > 0 {
		h.host.displayInterval = fb.RefreshInterval
	}
	if h.win != nil {
		h.win.metricPresentationFeedback(fb)
	}
}
