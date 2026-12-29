package core

import (
	"errors"
	"slices"
	"sync/atomic"

	"github.com/linuxsong/ambi/internal/gpu"
	"github.com/linuxsong/ambi/internal/gpu/webgpu"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/scene"
	"github.com/linuxsong/ambi/internal/text"
)

var (
	errRealHostNotRunning     = errors.New("core: app is not running with a native window host")
	errRealHostAlreadyRunning = errors.New("core: app is already running")
	errNilPlatform            = errors.New("core: platform must not be nil")
	errInvalidWindowParent    = errors.New("core: invalid parent window")
	errWindowClosedDuringOpen = errors.New("core: window was closed during OpenWindow")
)

// AppOptions configures a real-window application launched by Run.
type AppOptions struct {
	Identity AppIdentity
}

// WindowOptions configures a native window created by App.OpenWindow.
type WindowOptions struct {
	Title           string
	Width, Height   float32
	MinWidth        float32
	MinHeight       float32
	MaxWidth        float32
	MaxHeight       float32
	FixedSize       bool
	Hidden          bool
	Parent          *Window
	LayoutDirection LayoutDirection
	OnActiveChange  func(cx *Cx, active bool)
	OnCloseRequest  func(cx *Cx) bool
	OnClosed        func()
}

type renderSurface interface {
	Configure(width, height int) error
	SetNextPresentation(frame platform.PresentationFrame)
	SetNextFrame(frame uint64)
	Render(sc *scene.Scene, raster scene.GlyphRasterizer) error
	Abandon()
	Close()
}

type gpuBackend interface {
	newSurface(target platform.SurfaceTarget) (renderSurface, error)
	close()
}

type gpuBackendFactory func() (gpuBackend, error)

type gpuContextBackend struct {
	ctx *gpu.Context
}

func newGPUContextBackend(dev webgpu.Device) (gpuBackend, error) {
	ctx, err := gpu.NewContext(dev)
	if err != nil {
		dev.Close()
		return nil, err
	}
	return &gpuContextBackend{ctx: ctx}, nil
}

func (b *gpuContextBackend) newSurface(target platform.SurfaceTarget) (renderSurface, error) {
	return b.ctx.NewSurface(target)
}

func (b *gpuContextBackend) close() {
	if b != nil && b.ctx != nil {
		b.ctx.Close()
		b.ctx = nil
	}
}

type hostStopPhase uint8

const (
	hostRunning hostStopPhase = iota
	hostTerminateDeferred
	hostStopping
	hostStopped
)

type zeroWinSettleState uint8

const (
	zeroWinSettleNone zeroWinSettleState = iota
	zeroWinSettleReleaseOnly
	zeroWinSettleReleaseAndQuit
)

type zeroWinSettleReq struct {
	state zeroWinSettleState
	gen   uint64
}

type inlineRenderExecutor struct{}

func (inlineRenderExecutor) configureAndPresent(wh *realWindowHost, sc *scene.Scene, raster scene.GlyphRasterizer) {
	var cfgErr error
	var renderErr error
	presented := false
	aborted := false
	skippedNoPres := false

	ran := wh.withSurfaceOp(func(surf renderSurface) {
		var pc platform.PresentationController
		var pf platform.PresentationFrame
		pw, permit := wh.win.acquireWindowOutbound()
		if permit == outboundAborted {
			aborted = true
			return
		}
		if permit == outboundNative {
			if ctrl, ok := pw.(platform.PresentationController); ok {
				pc = ctrl
				pf = pc.PreparePresent()
				if pf == nil {
					// Wayland frame callback not ready yet: keep presentDirty
					// (including presentDirtySurfaceConfig) and make zero GPU or
					// frame-ID calls until the next Frame callback.
					skippedNoPres = true
					return
				}
			}
		}
		if pc != nil {
			defer func() {
				if ffiOutboundAllowed() {
					pc.CompletePresent(pf, presented)
				}
			}()
		}

		// Abort check #1 (after PreparePresent): protects synchronous Closed/Terminate before Configure.
		if wh.shouldAbortFrame() {
			aborted = true
			return
		}
		if wh.presentDirty&presentDirtySurfaceConfig != 0 {
			cfgErr = surf.Configure(wh.physWidth, wh.physHeight)
			if cfgErr != nil || !ffiOutboundAllowed() {
				return
			}
			wh.presentDirty &^= presentDirtySurfaceConfig
			// Abort check #2 (after Configure): protects synchronous Closed/Terminate before Render.
			if wh.shouldAbortFrame() {
				aborted = true
				return
			}
		}

		wh.nextSubID++
		subID := wh.nextSubID
		surf.SetNextPresentation(pf)
		surf.SetNextFrame(subID)
		renderErr = surf.Render(sc, raster)
		if renderErr == nil && ffiOutboundAllowed() {
			presented = true
		}
	})

	if !ffiOutboundAllowed() {
		wh.needsDeferredWake = false
		return
	}
	if !ran || skippedNoPres {
		return
	}
	if cfgErr != nil {
		wh.handleRenderError(cfgErr, true)
		return
	}
	if aborted {
		wh.needsDeferredWake = false
		return
	}
	if renderErr != nil {
		wh.handleRenderError(renderErr, false)
		return
	}
	wh.presentedFrames++
	wh.presentDirty &^= presentDirtyFrame
	wh.skipStreak = 0
}

type realAppHost struct {
	app     *App
	openGPU gpuBackendFactory
	gpu     gpuBackend
	raster  *text.GlyphRasterizer
	exec    inlineRenderExecutor

	stopPhase         hostStopPhase
	fatalShown        bool
	zeroWinSettling   bool
	zeroWinSettle     zeroWinSettleReq
	gpuOpDepth        int
	hostCallbackDepth int
	openingWinDepth   int
	winOpenGen        uint64

	acceptingPosts atomic.Bool
	postWakeQueued atomic.Bool
}

// Run creates an application, attaches the default native platform backend,
// runs setup once the platform event loop is ready, and blocks until the
// application quits.
func Run(opts AppOptions, setup func(app *App) error) error {
	a := NewApp()
	if opts.Identity != (AppIdentity{}) {
		a.ensureSysOps().identity = opts.Identity
	}
	plat, err := openDefaultPlatform()
	if err != nil {
		a.closeApp()
		return err
	}
	return a.runWithPlatform(plat, openDefaultGPUBackend, setup)
}

func (a *App) runWithPlatform(plat platform.Platform, openGPU gpuBackendFactory, setup func(app *App) error) error {
	if a == nil {
		return errAppClosed
	}
	a.checkUIThread("App.Run")
	if plat == nil {
		return errNilPlatform
	}
	if !a.canAcceptWindow() {
		return errAppClosed
	}
	if a.host.Load() != nil {
		return errRealHostAlreadyRunning
	}
	if openGPU == nil {
		openGPU = openDefaultGPUBackend
	}

	h := &realAppHost{
		app:     a,
		openGPU: openGPU,
	}
	h.acceptingPosts.Store(true)
	a.host.Store(h)
	text.SetFFIPanicGuard(platform.CatchActiveFFIPanic)

	normalExit := false
	defer func() {
		a.postMu.Lock()
		h.acceptingPosts.Store(false)
		if !normalExit || !ffiOutboundAllowed() {
			a.closeStoppingChLocked()
		}
		a.host.CompareAndSwap(h, nil)
		a.postMu.Unlock()
		a.postHook = nil
		if ffiOutboundAllowed() {
			text.SetFFIPanicGuard(nil)
		}
	}()

	if !ffiOutboundAllowed() {
		return nil
	}
	a.attachPlatform(plat)
	if !ffiOutboundAllowed() {
		return nil
	}
	plat.SetAppHandler(&realAppHandler{app: a, host: h})
	if !ffiOutboundAllowed() {
		return nil
	}
	if sc, ok := plat.(platform.ShutdownCoordinator); ok {
		sc.SetShutdownHook(h.onPlatformShutdownHook)
		if !ffiOutboundAllowed() {
			return nil
		}
	}
	a.postHook = h.enqueueUIPump

	var setupErr error
	runErr := plat.Run(func() {
		if !ffiOutboundAllowed() {
			return
		}
		// Drain posts enqueued before plat.Run attached.
		h.drainUIPump()
		if !ffiOutboundAllowed() {
			return
		}
		if setup != nil {
			if err := setup(a); err != nil {
				setupErr = err
				h.requestDeferredTerminate()
				a.Quit()
				return
			}
		}
		if ffiOutboundAllowed() && h.acceptingPosts.Load() && h.hasPendingUIPumpWork() {
			h.enqueueUIPump()
		}
	})

	if ffiOutboundAllowed() && h.stopPhase < hostStopping {
		h.shutdownSync()
	}
	normalExit = true
	if setupErr != nil {
		return setupErr
	}
	return runErr
}

func (h *realAppHost) isStopping() bool {
	return h == nil || h.stopPhase != hostRunning || h.fatalShown || !ffiOutboundAllowed()
}

// requestDeferredTerminate rejects new external posts, idempotently closes
// stoppingCh (without changing lifeState/closedCh per D4671), cancels any
// pending zero-window settle, and monotonically advances stopPhase from
// hostRunning to hostTerminateDeferred under postMu before unlocking so
// callers may invoke a.Quit() lock-free.
func (h *realAppHost) requestDeferredTerminate() {
	if h == nil || h.app == nil {
		return
	}
	a := h.app
	a.postMu.Lock()
	h.acceptingPosts.Store(false)
	a.closeStoppingChLocked()
	h.clearZeroWindowSettleLocked()
	if h.stopPhase == hostRunning {
		h.stopPhase = hostTerminateDeferred
	}
	a.postMu.Unlock()
}

// runHostCallbackScope brackets a host-dispatched user callback with
// hostCallbackDepth so zero-window settle waits until the outermost callback
// returns normally (never on Go panic unwind).
func (a *App) runHostCallbackScope(fn func()) {
	if a == nil {
		fn()
		return
	}
	h := a.host.Load()
	if h == nil {
		fn()
		return
	}
	h.hostCallbackDepth++
	completed := false
	defer func() {
		h.hostCallbackDepth--
		if completed && h.hostCallbackDepth == 0 && ffiOutboundAllowed() {
			h.flushDeferredZeroWindowSettle()
		}
	}()
	fn()
	completed = true
}

func (h *realAppHost) clearZeroWindowSettleLocked() {
	if h != nil {
		h.zeroWinSettle = zeroWinSettleReq{}
	}
}

func (h *realAppHost) hasResourceLease() bool {
	return h == nil || h.openingWinDepth > 0 || h.gpuOpDepth > 0 || h.zeroWinSettling
}

func (h *realAppHost) canRunZeroWindowSettleNow() bool {
	if h == nil || h.app == nil || h.hasResourceLease() || h.hostCallbackDepth != 0 {
		return false
	}
	a := h.app
	return !a.isEngineBusyForSideEffects() &&
		a.effectivePhase() == phaseIdle &&
		!a.hasAnyWindowInTx()
}

func (h *realAppHost) requestZeroWindowSettle(quit bool, gen uint64) {
	if h == nil || h.isStopping() {
		return
	}
	want := zeroWinSettleReleaseOnly
	if quit {
		want = zeroWinSettleReleaseAndQuit
	}
	if h.zeroWinSettle.state == zeroWinSettleNone || h.zeroWinSettle.gen != gen {
		h.zeroWinSettle = zeroWinSettleReq{state: want, gen: gen}
	} else if want > h.zeroWinSettle.state {
		h.zeroWinSettle.state = want
	}
	if h.canRunZeroWindowSettleNow() {
		h.flushDeferredZeroWindowSettle()
	}
}

func (h *realAppHost) flushDeferredZeroWindowSettle() {
	if h == nil || h.zeroWinSettle.state == zeroWinSettleNone || !h.canRunZeroWindowSettleNow() {
		return
	}
	req := h.zeroWinSettle
	h.zeroWinSettle = zeroWinSettleReq{}
	if h.isStopping() {
		return
	}
	a := h.app
	if a == nil || len(a.windows) != 0 || h.winOpenGen != req.gen {
		return
	}
	h.zeroWinSettling = true
	defer func() {
		h.zeroWinSettling = false
	}()
	h.releaseGPUAndRaster()
	if req.state == zeroWinSettleReleaseAndQuit &&
		!h.isStopping() &&
		len(a.windows) == 0 &&
		h.winOpenGen == req.gen {
		a.Quit()
	}
}

func (h *realAppHost) enqueueUIPump() {
	if h == nil || !h.acceptingPosts.Load() || !ffiOutboundAllowed() {
		return
	}
	if h.postWakeQueued.CompareAndSwap(false, true) {
		if plat, permit := h.app.acquirePlatformOutbound(); permit == outboundNative {
			plat.Post(h.drainUIPump)
		} else {
			h.postWakeQueued.Store(false)
		}
	}
}

func (h *realAppHost) hasPendingUIPumpWork() bool {
	if h == nil || h.app == nil {
		return false
	}
	a := h.app
	a.postMu.Lock()
	hasExt := len(a.extPosts.queue) > 0
	a.postMu.Unlock()
	if hasExt {
		return true
	}
	return a.postScheduled || a.hasPendingPostWork()
}

func (h *realAppHost) drainUIPump() {
	if h == nil || !ffiOutboundAllowed() {
		return
	}
	h.postWakeQueued.Store(false)
	if h.isStopping() {
		return
	}
	a := h.app
	a.drainExternalPosts()
	if a.isAlive() && !h.isStopping() {
		a.drainPost()
	}
	if h.acceptingPosts.Load() && h.hasPendingUIPumpWork() {
		h.enqueueUIPump()
	}
	if ffiOutboundAllowed() {
		h.flushDeferredZeroWindowSettle()
	}
}

func (h *realAppHost) ensureGPU(fonts *text.FontSystem) error {
	if h.gpu != nil && h.raster != nil {
		return nil
	}
	if h.gpu == nil {
		var backend gpuBackend
		err := h.withGPUOp(func() error {
			var oerr error
			backend, oerr = h.openGPU()
			return oerr
		})
		if !ffiOutboundAllowed() {
			return errWindowClosedDuringOpen
		}
		if err != nil {
			return err
		}
		h.gpu = backend
	}
	if h.raster == nil && fonts != nil {
		h.raster = fonts.NewGlyphRasterizer()
	}
	return nil
}

func (h *realAppHost) releaseGPUAndRaster() {
	if h == nil || !ffiOutboundAllowed() {
		return
	}
	if h.gpu != nil {
		g := h.gpu
		h.gpu = nil
		h.withGPUOpVoid(g.close)
		if !ffiOutboundAllowed() {
			return
		}
	}
	if h.raster != nil {
		r := h.raster
		h.raster = nil
		h.withGPUOpVoid(r.Close)
	}
}

func (h *realAppHost) handleFatalGPUError(err error) {
	if h == nil || h.fatalShown || h.isStopping() {
		return
	}
	a := h.app
	a.postMu.Lock()
	h.fatalShown = true
	h.acceptingPosts.Store(false)
	a.closeStoppingChLocked()
	h.clearZeroWindowSettleLocked()
	a.postMu.Unlock()
	if plat, permit := a.acquirePlatformOutbound(); permit == outboundNative {
		if fmb, ok := plat.(platform.FatalMessageBox); ok {
			h.hostCallbackDepth++
			func() {
				defer func() {
					h.hostCallbackDepth--
				}()
				fmb.ShowFatalMessage("Graphics Error", err.Error())
			}()
		}
	}
	if ffiOutboundAllowed() {
		a.Quit()
	}
}

func (a *App) hasAnyWindowOpeningOrClosing(h *realAppHost) bool {
	if h != nil && h.openingWinDepth > 0 {
		return true
	}
	for _, w := range a.windows {
		if w != nil && w.host != nil && (w.host.state == realWinOpening || w.host.state == realWinClosing) {
			return true
		}
	}
	return false
}

func (a *App) hasAnyWindowInTx() bool {
	for _, w := range a.windows {
		if w != nil && w.host != nil && w.host.txDepth > 0 {
			return true
		}
	}
	return false
}

// canRunSyncShutdownNow reports whether the UI thread is at a top-level
// safepoint where synchronous window, GPU, rasterizer, and App teardown can run
// without reentering active render/frame/lifecycle/callback/GPU stacks (D4671, D4674).
func (a *App) canRunSyncShutdownNow(h *realAppHost) bool {
	return h != nil &&
		h.stopPhase < hostStopping &&
		!h.zeroWinSettling &&
		h.gpuOpDepth == 0 &&
		h.hostCallbackDepth == 0 &&
		a.effectivePhase() == phaseIdle &&
		!a.isVerifyReadOnly() &&
		!a.isEngineBusyForSideEffects() &&
		!a.hasAnyWindowOpeningOrClosing(h) &&
		!a.hasAnyWindowInTx()
}

func (h *realAppHost) onPlatformShutdownHook() {
	if h == nil || !ffiOutboundAllowed() || h.stopPhase >= hostStopping {
		return
	}
	h.shutdownSync()
}

func (h *realAppHost) shutdownSync() {
	if h == nil || h.stopPhase >= hostStopping || !ffiOutboundAllowed() {
		return
	}
	h.stopPhase = hostStopping
	a := h.app

	// Linearize closing state, stoppingCh close, cross-thread Post rejection,
	// and zero-window settle cancellation under postMu before closing any window.
	a.postMu.Lock()
	a.enterAppClosingLocked()
	h.acceptingPosts.Store(false)
	h.clearZeroWindowSettleLocked()
	a.postMu.Unlock()
	a.postHook = nil

	for len(a.windows) > 0 {
		if !ffiOutboundAllowed() {
			return
		}
		prevLen := len(a.windows)
		snap := slices.Clone(a.windows)
		for _, w := range slices.Backward(snap) {
			if w == nil || w.closed {
				a.removeWindow(w)
				continue
			}
			if w.host != nil {
				w.host.shutdownCloseWindow()
			} else if w.closeSelf != nil {
				w.closeSelf()
			} else {
				_ = a.closeBareWindowCollectPanic(w)
				a.removeWindow(w)
			}
			if !ffiOutboundAllowed() {
				return
			}
		}
		if len(a.windows) >= prevLen {
			break
		}
	}
	if !ffiOutboundAllowed() {
		return
	}

	h.releaseGPUAndRaster()
	if !ffiOutboundAllowed() {
		return
	}

	a.closeAppInternal(true)
	if !ffiOutboundAllowed() {
		return
	}

	h.stopPhase = hostStopped
}

type realAppHandler struct {
	app  *App
	host *realAppHost
}

func (ah *realAppHandler) QuitRequested() {
	if ah == nil || ah.app == nil || !ffiOutboundAllowed() {
		return
	}
	ah.app.Quit()
}

func (ah *realAppHandler) Terminate() {
	if ah == nil || ah.app == nil || ah.host == nil || !ffiOutboundAllowed() {
		return
	}
	h := ah.host
	a := ah.app
	if h.stopPhase >= hostStopping {
		a.Quit()
		return
	}
	if !a.canRunSyncShutdownNow(h) {
		// D4671 Fail-Safe Defer to Safepoint: tear down nothing on a busy stack,
		// keep lifeState untouched, reject new posts, skip subsequent Surface.Render
		// calls, and let top-level onPlatformShutdownHook complete canonical shutdownSync().
		h.requestDeferredTerminate()
		a.Quit()
		return
	}
	h.shutdownSync()
	a.Quit()
}

func (ah *realAppHandler) Reopen(bool) bool {
	return false
}

func (ah *realAppHandler) TrayAvailableChanged(bool) {}

// Post enqueues fn for execution on the application's UI thread and returns
// whether it was accepted. Safe to call from any goroutine.
func (a *App) Post(fn func()) bool {
	if a == nil || fn == nil {
		return false
	}
	a.postMu.Lock()
	if !a.canAcceptExternalPostLocked() {
		a.postMu.Unlock()
		return false
	}
	a.extPosts.queue = append(a.extPosts.queue, extPostItem{fn: fn})
	a.postMu.Unlock()
	a.signalExtWake()
	return true
}

// Quit asks the running native event loop to stop. Safe to call from any goroutine.
func (a *App) Quit() {
	if a == nil {
		return
	}
	if h := a.host.Load(); h != nil {
		if plat, permit := a.acquirePlatformOutbound(); permit == outboundNative {
			plat.Quit()
		}
	}
}

// SetQuitOnLastWindowClosed configures whether closing the last real window
// automatically calls Quit. The default is true on all platforms (D4663 #G1).
func (a *App) SetQuitOnLastWindowClosed(quit bool) {
	if a == nil {
		return
	}
	checkWriteAllowed(a, "App.SetQuitOnLastWindowClosed")
	a.quitOnLast = quit
}

// Windows returns a snapshot of the application's currently open windows.
func (a *App) Windows() []*Window {
	if a == nil {
		return nil
	}
	a.checkUIThread("App.Windows")
	checkNotDisposing(a, "App.Windows")
	if len(a.windows) == 0 {
		return nil
	}
	out := make([]*Window, 0, len(a.windows))
	for _, w := range a.windows {
		if w != nil && !w.closed {
			out = append(out, w)
		}
	}
	return out
}

// OpenWindow creates and attaches a real native window belonging to a.
// Validation failures return (nil, err) without reporting through App.OnError.
func (a *App) OpenWindow(opts WindowOptions, root Element) (*Window, error) {
	if a == nil {
		return nil, errAppClosed
	}
	a.checkUIThread("App.OpenWindow")
	checkWriteAllowed(a, "App.OpenWindow")

	// Validation order per D4663 #G1: App alive -> opts.Parent -> host == nil.
	if !a.canAcceptWindow() {
		return nil, errAppClosed
	}
	if opts.Parent != nil {
		p := opts.Parent
		if p.app != a || p.closed || p.headless || p.plat == nil || p.host == nil || p.host.state != realWinOpen {
			return nil, errInvalidWindowParent
		}
	}
	h := a.host.Load()
	if h == nil || a.plat == nil || h.isStopping() || h.zeroWinSettling {
		return nil, errRealHostNotRunning
	}
	return h.openWindow(opts, root)
}

// ID returns the unique non-zero identifier of w, or 0 for a nil window.
func (w *Window) ID() uint64 {
	if w == nil {
		return 0
	}
	return w.id
}

// Visible reports whether w is open and logically visible (!hidden).
func (w *Window) Visible() bool {
	if w == nil || w.closed {
		return false
	}
	return !w.hidden
}

// Active reports whether w is open and currently active/focused.
func (w *Window) Active() bool {
	if w == nil || w.closed {
		return false
	}
	return w.active
}

// Closed reports whether w is nil or has been closed.
func (w *Window) Closed() bool {
	return w == nil || w.closed
}

// Activate shows w if hidden and asks the window system to focus it.
func (w *Window) Activate() {
	if w == nil {
		return
	}
	w.app.checkUIThread("Window.Activate")
	if w.closed || !ffiOutboundAllowed() {
		return
	}
	checkWindowStateWriteAllowed(w.app, w.pipeline, "Window.Activate")
	if w.hidden {
		w.show()
	}
	if w.closed {
		return
	}
	pw, permit := w.acquireWindowOutbound()
	switch permit {
	case outboundAborted:
		return
	case outboundNative:
		pw.Activate()
	case outboundHeadless:
		w.setActive(true)
	}
}

// Hide logically hides w and asks the window system to hide it.
func (w *Window) Hide() {
	if w == nil {
		return
	}
	w.app.checkUIThread("Window.Hide")
	if w.closed || !ffiOutboundAllowed() {
		return
	}
	checkWindowStateWriteAllowed(w.app, w.pipeline, "Window.Hide")
	w.hide()
	if w.closed {
		return
	}
	if pw, permit := w.acquireWindowOutbound(); permit == outboundNative {
		pw.Hide()
	}
}

// Close closes w unconditionally, bypassing OnCloseRequest.
func (w *Window) Close() {
	if w == nil {
		return
	}
	w.app.checkUIThread("Window.Close")
	if w.closed {
		return
	}
	checkWindowStateWriteAllowed(w.app, w.pipeline, "Window.Close")
	if w.host != nil {
		w.host.requestForceClose()
		return
	}
	if w.closeSelf != nil {
		w.closeSelf()
	}
}
