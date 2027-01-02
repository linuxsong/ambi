package core

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"

	"github.com/linuxsong/ambi/internal/corebridge"
	"github.com/linuxsong/ambi/internal/gpu"
	"github.com/linuxsong/ambi/internal/gpu/webgpu"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/scene"
	"github.com/linuxsong/ambi/internal/text"
)

var (
	errRealHostNotRunning        = errors.New("core: app is not running with a native window host")
	errRealHostAlreadyRunning    = errors.New("core: app is already running")
	errNilPlatform               = errors.New("core: platform must not be nil")
	errInvalidWindowParent       = fmt.Errorf("%w: invalid parent window", ErrInvalidInput)
	errInvalidWindowKind         = fmt.Errorf("%w: invalid window kind", ErrInvalidInput)
	errInvalidWindowModality     = fmt.Errorf("%w: invalid window modality", ErrInvalidInput)
	errWindowModalRequiresParent = fmt.Errorf("%w: WindowModalityWindow requires a non-nil Parent", ErrInvalidInput)
	errWindowClosedDuringOpen    = errors.New("core: window was closed during OpenWindow")
)

// AppOptions configures a real-window application launched by Run.
type AppOptions struct {
	Identity AppIdentity
}

// WindowOptions configures a native window created by App.OpenWindow.
type WindowOptions struct {
	Title         string
	Width, Height float32
	MinWidth      float32
	MinHeight     float32
	MaxWidth      float32
	MaxHeight     float32
	FixedSize     bool
	Hidden        bool
	// Parent associates this window with an owning parent window in the same App.
	// Parent declares ownership only; it does not define a document scope.
	Parent          *Window
	LayoutDirection LayoutDirection
	// State is the initial presentation state. WindowStateMinimized and
	// unknown values are treated as WindowStateNormal.
	State WindowState
	// Kind selects the window's semantic role (default WindowKindRegular).
	Kind WindowKind
	// Modal restricts input to other windows while this window is visible
	// (default WindowModalityNone). WindowModalityWindow requires a non-nil Parent.
	Modal WindowModality
	// Placement is an opaque placement string previously reported by the same
	// backend. Core passes it through without parsing or validating it.
	Placement string

	OnActiveChange func(cx *Cx, active bool)
	// OnGeometryChange runs on the UI thread after the logical size, scale,
	// state, normal size or placement changed. It runs at most once per window
	// for each external post batch. It is not bound to a frame: one pump or
	// frame may process several batches. It never runs while the window is
	// closing; save the final geometry from OnClosed.
	OnGeometryChange func(cx *Cx)
	OnCloseRequest   func(cx *Cx) bool
	OnClosed         func()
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
	reconfigNeeded := false

	ran := wh.withSurfaceOp(func(surf renderSurface) {
		var pc platform.PresentationController
		var pf platform.PresentationFrame
		pw, permit := wh.win.admitWindowOutbound()
		if permit == outboundDenied {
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
				pc.CompletePresent(pf, presented)
			}()
		}

		// Abort check #1 (after PreparePresent): protects synchronous Closed/Terminate before Configure.
		if wh.shouldAbortFrame() {
			aborted = true
			return
		}
		if wh.presentDirty&presentDirtySurfaceConfig != 0 {
			cfgW, cfgH := wh.physWidth, wh.physHeight
			cfgErr = surf.Configure(cfgW, cfgH)
			if cfgErr != nil {
				return
			}
			// Abort check #2 (after Configure): protects synchronous Closed/Terminate before Render.
			if wh.shouldAbortFrame() {
				aborted = true
				return
			}
			if wh.physWidth != cfgW || wh.physHeight != cfgH {
				// Physical size changed during Configure: preserve presentDirtySurfaceConfig
				// and defer Render until the next frame reconfigures at the new size.
				reconfigNeeded = true
				return
			}
			wh.presentDirty &^= presentDirtySurfaceConfig
		}

		wh.nextSubID++
		subID := wh.nextSubID
		surf.SetNextPresentation(pf)
		surf.SetNextFrame(subID)
		// Consume presentDirtyFrame before Render so synchronous Resized or
		// Frame(ContentLost: true) arriving during Render or CompletePresent
		// re-sets presentDirtyFrame and survives this submission.
		consumedDirtyFrame := wh.presentDirty&presentDirtyFrame != 0
		wh.presentDirty &^= presentDirtyFrame
		defer func() {
			if consumedDirtyFrame && !presented {
				wh.presentDirty |= presentDirtyFrame
			}
		}()
		renderErr = surf.Render(sc, raster)
		if renderErr == nil {
			presented = true
		}
	})

	if !ran || skippedNoPres {
		return
	}
	// Check abort/closing/stopping BEFORE cfgErr, reconfigNeeded, and renderErr
	// so synchronous Closed/Terminate surface errors never trigger handleFatalGPUError.
	if aborted || wh.shouldAbortFrame() {
		wh.needsDeferredWake = false
		return
	}
	if reconfigNeeded {
		wh.needsDeferredWake = true
		return
	}
	if cfgErr != nil {
		wh.handleRenderError(cfgErr, true)
		return
	}
	if renderErr != nil {
		wh.handleRenderError(renderErr, false)
		return
	}
	wh.presentedFrames++
	wh.skipStreak = 0
}

type pumpDispatch struct {
	host *realAppHost
	plat platform.Platform
	tok  uint64
}

type realAppHost struct {
	app     *App
	openGPU gpuBackendFactory
	gpu     gpuBackend
	raster  *text.GlyphRasterizer
	exec    inlineRenderExecutor

	stopPhase         atomic.Uint32
	fatalShown        atomic.Bool
	zeroWinSettling   bool
	zeroWinSettle     zeroWinSettleReq
	gpuOpDepth        int
	hostCallbackDepth int
	agentBusyDepth    int
	openingWinDepth   int
	winOpenGen        uint64

	// Unified post/pump gate (canonical lock order: App.postMu -> realAppHost.pumpMu).
	pumpMu          sync.Mutex
	pumpCond        *sync.Cond
	pumpOpen        bool
	pumpDraining    bool
	pumpNeedsMore   bool
	pumpInFlight    int
	nextWakeToken   uint64
	activeWakeToken uint64

	// Optional test seam between drainUIPump pass completion and atomic
	// pumpNeedsMore check for deterministic lost-wakeup barrier tests.
	testAfterDrainPass func()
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
		app:      a,
		openGPU:  openGPU,
		pumpOpen: true,
	}
	h.pumpCond = sync.NewCond(&h.pumpMu)
	a.postMu.Lock()
	a.host.Store(h)
	a.postMu.Unlock()

	normalExit := false
	defer func() {
		a.postMu.Lock()
		h.closePumpGateLocked()
		if !normalExit {
			a.closeStoppingChLocked()
		}
		a.host.CompareAndSwap(h, nil)
		a.postMu.Unlock()
		a.postHook = nil
		h.awaitPumpQuiescent()
	}()

	a.attachPlatform(plat)
	plat.SetAppHandler(&realAppHandler{app: a, host: h})
	if sc, ok := plat.(platform.ShutdownCoordinator); ok {
		sc.SetShutdownHook(h.onPlatformShutdownHook)
	}
	a.postHook = h.enqueueUIPump

	var setupErr error
	runErr := plat.Run(func() {
		// Drain posts enqueued before plat.Run attached.
		h.drainUIPump()
		if setup != nil {
			if err := setup(a); err != nil {
				setupErr = err
				h.requestDeferredTerminate()
				a.Quit()
				return
			}
		}
		if h.hasPendingUIPumpWork() {
			h.enqueueUIPump()
		}
	})

	if h.stopPhaseValue() < hostStopping {
		h.shutdownSync()
	}
	h.closePumpGate()
	normalExit = true
	if setupErr != nil {
		return setupErr
	}
	return runErr
}

func (h *realAppHost) stopPhaseValue() hostStopPhase {
	if h == nil {
		return hostStopped
	}
	return hostStopPhase(h.stopPhase.Load())
}

func (h *realAppHost) setStopPhase(phase hostStopPhase) {
	h.stopPhase.Store(uint32(phase))
}

func (h *realAppHost) casStopPhase(oldPhase, newPhase hostStopPhase) bool {
	return h.stopPhase.CompareAndSwap(uint32(oldPhase), uint32(newPhase))
}

func (h *realAppHost) isStopping() bool {
	return h == nil || h.stopPhaseValue() != hostRunning || h.fatalShown.Load()
}

// closePumpGateLocked closes pumpOpen under caller-held a.postMu
// (canonical lock order: postMu -> pumpMu). Non-blocking.
func (h *realAppHost) closePumpGateLocked() {
	if h == nil {
		return
	}
	h.pumpMu.Lock()
	h.pumpOpen = false
	h.pumpNeedsMore = false
	if h.pumpInFlight == 0 && h.pumpCond != nil {
		h.pumpCond.Broadcast()
	}
	h.pumpMu.Unlock()
}

// closePumpGate non-blockingly closes the unified post/pump admission gate
// under the canonical postMu -> pumpMu lock order. Safe to call from
// requestDeferredTerminate, shutdownSync, and onPlatformShutdownHook.
func (h *realAppHost) closePumpGate() {
	if h == nil || h.app == nil {
		return
	}
	a := h.app
	a.postMu.Lock()
	a.closeStoppingChLocked()
	h.closePumpGateLocked()
	a.postMu.Unlock()
}

// awaitPumpQuiescent waits for all in-flight cross-thread plat.Post calls
// reserved before closePumpGate to exit. Must ONLY be called by the top-level
// teardown owner (onPlatformShutdownHook or after plat.Run returns) without
// holding postMu or pumpMu.
func (h *realAppHost) awaitPumpQuiescent() {
	if h == nil {
		return
	}
	h.pumpMu.Lock()
	for h.pumpInFlight > 0 {
		h.pumpCond.Wait()
	}
	h.pumpMu.Unlock()
}

func (h *realAppHost) isPumpDraining() bool {
	if h == nil {
		return false
	}
	h.pumpMu.Lock()
	draining := h.pumpDraining
	h.pumpMu.Unlock()
	return draining
}

// requestDeferredTerminate rejects new external posts, idempotently closes
// stoppingCh (without changing lifeState/closedCh per D4671), cancels any
// pending zero-window settle, and monotonically advances stopPhase from
// hostRunning to hostTerminateDeferred under postMu -> pumpMu before unlocking
// so callers may invoke a.Quit() lock-free.
func (h *realAppHost) requestDeferredTerminate() {
	if h == nil || h.app == nil {
		return
	}
	a := h.app
	a.postMu.Lock()
	a.closeStoppingChLocked()
	h.closePumpGateLocked()
	h.clearZeroWindowSettleLocked()
	h.casStopPhase(hostRunning, hostTerminateDeferred)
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
	h.enterAgentBusy()
	completed := false
	defer func() {
		h.hostCallbackDepth--
		settleCompleted := false
		defer func() {
			h.leaveAgentBusy(settleCompleted)
		}()
		if completed && h.hostCallbackDepth == 0 {
			h.flushDeferredZeroWindowSettle()
		}
		settleCompleted = completed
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

func (h *realAppHost) isBusyForAgent() bool {
	return h == nil || h.hasResourceLease() || h.agentBusyDepth > 0 || h.fatalShown.Load()
}

func (h *realAppHost) enterAgentBusy() {
	if h != nil {
		h.agentBusyDepth++
	}
}

func (h *realAppHost) leaveAgentBusy(completed bool) {
	if h == nil {
		return
	}
	h.agentBusyDepth--
	if completed && h.agentBusyDepth == 0 {
		h.notifyWaitersAtHostSafepoint()
	}
}

func (h *realAppHost) notifyWaitersAtHostSafepoint() {
	if h != nil && h.app != nil && !h.isBusyForAgent() && !h.app.isExtDraining() {
		h.app.notifyAllResolveWaitersIfIdle()
	}
}

// isHostBusyForSideEffects is the single source of truth reporting whether
// a realAppHost or its App is inside an active resource lease, host-dispatched
// user callback, engine side-effect busy section, or window frame/event tx.
// Shared by canStartFrameNow and canRunZeroWindowSettleNow.
func (h *realAppHost) isHostBusyForSideEffects() bool {
	if h == nil || h.app == nil {
		return true
	}
	return h.hasResourceLease() ||
		h.hostCallbackDepth > 0 ||
		h.app.isEngineBusyForSideEffects() ||
		h.app.hasAnyWindowInTx()
}

func (h *realAppHost) canRunZeroWindowSettleNow() bool {
	return h != nil && !h.isHostBusyForSideEffects() && h.app.effectivePhase() == phaseIdle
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

// reservePumpWakeLocked reserves a pump wake token while caller holds both
// App.postMu and h.pumpMu (in postMu -> pumpMu order).
func (h *realAppHost) reservePumpWakeLocked(plat platform.Platform) pumpDispatch {
	if !h.pumpOpen {
		return pumpDispatch{}
	}
	if h.pumpDraining {
		h.pumpNeedsMore = true
		return pumpDispatch{}
	}
	if h.activeWakeToken != 0 || plat == nil {
		return pumpDispatch{}
	}
	h.nextWakeToken++
	tok := h.nextWakeToken
	h.activeWakeToken = tok
	h.pumpInFlight++
	return pumpDispatch{
		host: h,
		plat: plat,
		tok:  tok,
	}
}

func (h *realAppHost) dispatchPumpWake(plat platform.Platform, tok uint64) {
	h.dispatchPumpWakeInternal(plat, tok, true)
}

func (h *realAppHost) dispatchPumpWakeInternal(plat platform.Platform, tok uint64, allowRetry bool) {
	completed := false
	defer func() {
		h.pumpMu.Lock()
		h.pumpInFlight--
		returnedToken := false
		if !completed && h.activeWakeToken == tok {
			h.activeWakeToken = 0
			returnedToken = true
		}
		if h.pumpInFlight == 0 && !h.pumpOpen && h.pumpCond != nil {
			h.pumpCond.Broadcast()
		}
		h.pumpMu.Unlock()

		if returnedToken && allowRetry {
			h.retryPumpWakeOnce()
		}
	}()
	plat.Post(h.drainUIPump)
	completed = true
}

func (h *realAppHost) retryPumpWakeOnce() {
	a := h.app
	if a == nil {
		return
	}
	a.postMu.Lock()
	hasWork := len(a.extPosts.queue) > 0
	if !hasWork && a.isSameGoroutineAsCreator() {
		hasWork = a.postScheduled || a.hasPendingPostWork()
	}
	var disp pumpDispatch
	if hasWork {
		h.pumpMu.Lock()
		disp = h.reservePumpWakeLocked(a.plat)
		h.pumpMu.Unlock()
	}
	a.postMu.Unlock()
	if disp.plat != nil {
		_ = callRecover(func() {
			h.dispatchPumpWakeInternal(disp.plat, disp.tok, false)
		})
	}
}

func (h *realAppHost) enqueueUIPump() {
	if h == nil || h.app == nil {
		return
	}
	a := h.app
	a.postMu.Lock()
	h.pumpMu.Lock()
	disp := h.reservePumpWakeLocked(a.plat)
	h.pumpMu.Unlock()
	a.postMu.Unlock()
	if disp.plat != nil {
		h.dispatchPumpWake(disp.plat, disp.tok)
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

func (h *realAppHost) finishDrainUIPumpStop() {
	h.pumpMu.Lock()
	h.pumpNeedsMore = false
	h.pumpDraining = false
	h.pumpMu.Unlock()
}

func (h *realAppHost) shouldContinueDrainUIPump() bool {
	h.pumpMu.Lock()
	if !h.pumpOpen {
		h.pumpNeedsMore = false
		h.pumpDraining = false
		h.pumpMu.Unlock()
		return false
	}
	if h.pumpNeedsMore {
		h.pumpNeedsMore = false
		h.pumpMu.Unlock()
		return true
	}
	h.pumpDraining = false
	h.pumpMu.Unlock()
	return false
}

func (h *realAppHost) recoverPumpAfterPanic() {
	h.pumpMu.Lock()
	h.pumpDraining = false
	h.activeWakeToken = 0
	open := h.pumpOpen
	h.pumpMu.Unlock()

	if !open || h.isStopping() {
		return
	}
	h.retryPumpWakeOnce()
}

const maxPumpDrainPasses = 8

// yieldDrainUIPump ends the current drainUIPump turn after maxPumpDrainPasses
// and, if more work remains, atomically reserves a fresh wake token under the
// canonical App.postMu -> h.pumpMu lock order so control yields back to the
// native event loop without starving OS events or losing a wakeup.
func (h *realAppHost) yieldDrainUIPump() pumpDispatch {
	a := h.app
	a.postMu.Lock()
	hasWork := len(a.extPosts.queue) > 0 || a.postScheduled || a.hasPendingPostWork()
	h.pumpMu.Lock()
	more := h.pumpNeedsMore || hasWork
	h.pumpNeedsMore = false
	h.pumpDraining = false
	var disp pumpDispatch
	if more && h.pumpOpen && !h.isStopping() {
		disp = h.reservePumpWakeLocked(a.plat)
	}
	h.pumpMu.Unlock()
	a.postMu.Unlock()
	return disp
}

func (h *realAppHost) drainUIPump() {
	if h == nil {
		return
	}
	h.pumpMu.Lock()
	if h.pumpDraining {
		h.pumpNeedsMore = true
		h.pumpMu.Unlock()
		return
	}
	h.activeWakeToken = 0
	if !h.pumpOpen {
		h.pumpNeedsMore = false
		h.pumpMu.Unlock()
		return
	}
	h.pumpDraining = true
	h.pumpMu.Unlock()

	normalExit := false
	defer func() {
		if normalExit {
			return
		}
		h.recoverPumpAfterPanic()
	}()

	a := h.app
	var yieldDisp pumpDispatch
	for passes := 0; ; {
		if h.isStopping() {
			h.finishDrainUIPumpStop()
			normalExit = true
			return
		}
		a.drainExternalPosts()
		if a.canAcceptWindow() && !h.isStopping() {
			a.drainPost()
		}
		if h.testAfterDrainPass != nil {
			h.testAfterDrainPass()
		}
		passes++
		if passes >= maxPumpDrainPasses {
			h.flushDeferredZeroWindowSettle()
			yieldDisp = h.yieldDrainUIPump()
			normalExit = true
			break
		}
		if h.shouldContinueDrainUIPump() {
			continue
		}
		normalExit = true
		h.flushDeferredZeroWindowSettle()
		break
	}
	if yieldDisp.plat != nil {
		h.dispatchPumpWake(yieldDisp.plat, yieldDisp.tok)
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
	if h == nil {
		return
	}
	if h.gpu != nil {
		g := h.gpu
		h.gpu = nil
		h.withGPUOpVoid(g.close)
	}
	if h.raster != nil {
		r := h.raster
		h.raster = nil
		h.withGPUOpVoid(r.Close)
	}
}

func (h *realAppHost) handleFatalGPUError(err error) {
	if h == nil || h.fatalShown.Load() || h.isStopping() {
		return
	}
	a := h.app
	a.postMu.Lock()
	h.fatalShown.Store(true)
	a.closeStoppingChLocked()
	h.closePumpGateLocked()
	h.clearZeroWindowSettleLocked()
	a.postMu.Unlock()
	if plat, permit := a.acquirePlatformOutbound(); permit == outboundNative {
		if fmb, ok := plat.(platform.FatalMessageBox); ok {
			h.hostCallbackDepth++
			h.enterAgentBusy()
			func() {
				defer func() {
					h.hostCallbackDepth--
					h.leaveAgentBusy(false)
				}()
				fmb.ShowFatalMessage("Graphics Error", err.Error())
			}()
		}
	}
	a.Quit()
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
		h.stopPhaseValue() < hostStopping &&
		!h.zeroWinSettling &&
		!h.isPumpDraining() &&
		h.gpuOpDepth == 0 &&
		h.hostCallbackDepth == 0 &&
		a.effectivePhase() == phaseIdle &&
		!a.isVerifyReadOnly() &&
		!a.isEngineBusyForSideEffects() &&
		!a.hasAnyWindowOpeningOrClosing(h) &&
		!a.hasAnyWindowInTx()
}

func (h *realAppHost) onPlatformShutdownHook() {
	if h == nil {
		return
	}
	defer h.awaitPumpQuiescent()
	if h.stopPhaseValue() < hostStopping {
		h.shutdownSync()
	} else {
		h.closePumpGate()
	}
}

func (h *realAppHost) closeSingleWindowForShutdown(w *Window) any {
	a := h.app
	if w == nil || w.closed {
		a.removeWindow(w)
		return nil
	}
	if w.host != nil {
		return callRecover(w.host.shutdownCloseWindow)
	}
	if w.closeSelf != nil {
		return callRecover(w.closeSelf)
	}
	p := a.closeBareWindowCollectPanic(w)
	a.removeWindow(w)
	return p
}

func (h *realAppHost) closeAllWindowsForShutdown() any {
	a := h.app
	var firstPanic any
	for len(a.windows) > 0 {
		prevLen := len(a.windows)
		for _, w := range a.postOrderWindows(a.windows) {
			firstPanic = mergePanic(firstPanic, h.closeSingleWindowForShutdown(w))
		}
		if len(a.windows) >= prevLen {
			break
		}
	}
	return firstPanic
}

func (h *realAppHost) shutdownSync() {
	if h == nil || h.stopPhaseValue() >= hostStopping {
		return
	}
	h.setStopPhase(hostStopping)
	a := h.app

	// Linearize closing state, stoppingCh close, cross-thread Post rejection,
	// and zero-window settle cancellation under postMu -> pumpMu before closing any window.
	a.postMu.Lock()
	a.enterAppClosingLocked()
	h.closePumpGateLocked()
	h.clearZeroWindowSettleLocked()
	a.postMu.Unlock()
	a.postHook = nil

	firstPanic := h.closeAllWindowsForShutdown()
	firstPanic = mergePanic(firstPanic, callRecover(h.releaseGPUAndRaster))
	firstPanic = mergePanic(firstPanic, callRecover(func() {
		a.closeAppInternal(true)
	}))

	h.setStopPhase(hostStopped)
	if firstPanic != nil {
		panic(firstPanic)
	}
}

type realAppHandler struct {
	app  *App
	host *realAppHost
}

func (ah *realAppHandler) QuitRequested() {
	if ah == nil || ah.app == nil {
		return
	}
	ah.app.Quit()
}

func (ah *realAppHandler) Terminate() {
	if ah == nil || ah.app == nil || ah.host == nil {
		return
	}
	h := ah.host
	a := ah.app
	if h.stopPhaseValue() >= hostStopping {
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
	return a.enqueueExternalPost(extPostItem{fn: fn}, nil)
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

func isValidRealWindowParent(a *App, p *Window) bool {
	return p != nil && p.app == a && !p.closed && !p.isClosingForModal() && !p.headless && p.plat != nil && p.host != nil && p.host.state == realWinOpen
}

// OpenWindow creates and attaches a real native window belonging to a.
// Validation failures return (nil, err) without reporting through App.OnError.
func (a *App) OpenWindow(opts WindowOptions, root Element) (*Window, error) {
	if a == nil {
		return nil, errAppClosed
	}
	a.checkUIThread("App.OpenWindow")
	checkWriteAllowed(a, "App.OpenWindow")

	// Validation order per D4663 #G1:
	// App alive -> opts.Parent -> host == nil -> Kind -> Modal -> WindowModalRequiresParent.
	if !a.canAcceptWindow() {
		return nil, errAppClosed
	}
	if opts.Parent != nil && !isValidRealWindowParent(a, opts.Parent) {
		return nil, errInvalidWindowParent
	}
	h := a.host.Load()
	if h == nil || a.plat == nil || h.isStopping() || h.zeroWinSettling {
		return nil, errRealHostNotRunning
	}
	if err := validateWindowCreationMeta(opts.Kind, opts.Modal, opts.Parent); err != nil {
		return nil, err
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

func (w *Window) isRealHostUnavailable() bool {
	return w.host != nil && (!w.host.isOpen() || w.host.appHost.isStopping())
}

func (w *Window) isHiddenTarget() bool {
	if w.ime.lifeDepth > 0 {
		return w.ime.desiredHidden
	}
	return w.hidden
}

// Activate shows w if hidden and asks the window system to focus it.
func (w *Window) Activate() {
	if w == nil {
		return
	}
	w.app.checkUIThread("Window.Activate")
	if w.closed || w.isRealHostUnavailable() {
		return
	}
	checkWindowStateWriteAllowed(w.app, w.pipeline, "Window.Activate")
	if st := w.modalBlock(); st.blocked() {
		w.bounceModalBlock(st, true)
		return
	}
	_, permit := w.admitWindowOutbound()
	if w.ime.lifeDepth > 0 || w.ime.convergeDepth > 0 {
		w.activateNested(permit)
		return
	}
	wasHidden, needRevealSelf, restored := w.runActivateConvergence(permit)
	if w.closed || w.effectiveHidden() {
		return
	}
	w.presentActivatedSubtree(wasHidden || needRevealSelf, restored)
}

func (w *Window) activateNested(permit outboundPermit) {
	wasHidden := w.effectiveHidden() || w.isHiddenTarget()
	wasPendingHide := w.ime.pendingNativeOp == imeNativeOpHide
	w.meta.modalFlags &^= winModalHiddenByParent
	if wasHidden {
		w.show()
	}
	if w.closed || w.isHiddenTarget() {
		return
	}
	if w.app != nil && (w.app.syncingModal || wasHidden || wasPendingHide) {
		w.app.modalSyncDirty = true
	}
	if permit == outboundNative || permit == outboundHeadless {
		// Unconditionally record pending reveal/activate op (never gated on
		// !w.isModalBlocked()), so an outer Hide->Activate reversal whose w.show()
		// became modal-blocked or revealed a modal window always runs
		// syncModalState() at flushPendingNativeWindowOp() and never leaves
		// pendingNativeOp stuck on imeNativeOpHide.
		if wasHidden || wasPendingHide || w.ime.pendingNativeOp == imeNativeOpRevealAndActivate {
			w.ime.pendingNativeOp = imeNativeOpRevealAndActivate
		} else {
			w.ime.pendingNativeOp = imeNativeOpActivate
		}
		if permit == outboundNative {
			return
		}
	}
	if permit == outboundHeadless && !w.isModalBlocked() {
		if w.meta.geometry.tuple.state == WindowStateMinimized ||
			len(w.meta.geometry.headlessReqs) > 0 {
			w.enqueueHeadlessStateReq(headlessReqRestore)
		}
		if w.ime.lifeDepth == 0 && w.hasReachableChildHiddenByParent() {
			return
		}
		if !w.closed && !w.isHiddenTarget() && !w.isModalBlocked() {
			w.setActive(true)
		}
	}
}

func (w *Window) runActivateConvergence(permit outboundPermit) (wasHidden, needRevealSelf bool, restored []*Window) {
	completed := false
	w.ime.convergeDepth++
	defer func() {
		w.ime.convergeDepth--
		if !completed {
			if w.ime.convergeDepth == 0 {
				w.ime.pendingNativeOp = imeNativeOpNone
			}
			return
		}
		if w.ime.convergeDepth == 0 {
			if w.closed || w.effectiveHidden() {
				w.flushPendingNativeWindowOp()
			} else {
				if w.ime.pendingNativeOp == imeNativeOpRevealAndActivate {
					needRevealSelf = true
				}
				w.ime.pendingNativeOp = imeNativeOpNone
			}
		}
	}()
	wasHidden = w.effectiveHidden()
	w.meta.modalFlags &^= winModalHiddenByParent
	if wasHidden {
		w.show()
	}
	if permit == outboundHeadless && !w.closed && !w.isHiddenTarget() && !w.isModalBlocked() {
		if w.meta.geometry.tuple.state == WindowStateMinimized ||
			len(w.meta.geometry.headlessReqs) > 0 {
			w.enqueueHeadlessStateReq(headlessReqRestore)
		}
	}
	if !w.closed && !w.effectiveHidden() {
		restored = w.convergeHiddenByParentSubtree()
	}
	completed = true
	return wasHidden, needRevealSelf, restored
}

// Hide logically hides w and asks the window system to hide it.
func (w *Window) Hide() {
	if w == nil {
		return
	}
	w.app.checkUIThread("Window.Hide")
	if w.closed || w.isRealHostUnavailable() {
		return
	}
	checkWindowStateWriteAllowed(w.app, w.pipeline, "Window.Hide")
	if _, permit := w.admitWindowOutbound(); permit == outboundNative || permit == outboundHeadless {
		w.ime.pendingNativeOp = imeNativeOpHide
	}
	var firstPanic any
	w.ime.convergeDepth++
	defer func() {
		w.ime.convergeDepth--
		if firstPanic == nil || (!w.closed && w.effectiveHidden()) {
			firstPanic = mergePanic(firstPanic, callRecover(w.flushPendingNativeWindowOp))
		} else if w.ime.convergeDepth == 0 {
			w.ime.pendingNativeOp = imeNativeOpNone
		}
		if firstPanic != nil {
			panic(firstPanic)
		}
	}()
	w.meta.modalFlags &^= winModalHiddenByParent
	firstPanic = mergePanic(firstPanic, callRecover(w.hide))
	if !w.closed && w.effectiveHidden() {
		firstPanic = mergePanic(firstPanic, w.hideSubtreeByParent())
		if !w.closed && w.effectiveHidden() && w.app != nil {
			firstPanic = mergePanic(firstPanic, callRecover(w.app.syncModalState))
		}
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
		w.closeRealWindowTree()
		return
	}
	if w.closeSelf != nil {
		w.closeSelf()
	}
}

// ---------------------------------------------------------------------------
// App-level native boundary primitives:
//   - Admission primitives fail closed on a stopping realAppHost while
//     preserving headless/mock attachPlatform(fake) apps (host == nil).
//   - Canonical teardown primitives intentionally ignore h.isStopping so normal
//     Quit teardown still detaches native handlers and watchers.
// ---------------------------------------------------------------------------

func (a *App) canAdmitHostOutbound() bool {
	_, permit := a.admitPlatformOutbound()
	return permit != outboundDenied
}

func (a *App) checkNativePermissionBackend() (native bool, supported bool, admitted bool) {
	plat, permit := a.admitPlatformOutbound()
	switch permit {
	case outboundDenied:
		return false, false, false
	case outboundHeadless:
		return false, true, true
	case outboundNative:
		_, ok := plat.(platform.PermissionPlatform)
		return true, ok, true
	default:
		return false, false, false
	}
}

func (a *App) invokeNativePermissionEntry(
	request bool,
	ctx context.Context,
	done func(platform.PermissionStatus, error),
) (dispatched bool, supported bool, ok bool) {
	plat, permit := a.admitPlatformOutbound()
	switch permit {
	case outboundDenied:
		return false, false, false
	case outboundHeadless:
		return false, true, true
	case outboundNative:
		pp, has := plat.(platform.PermissionPlatform)
		if !has {
			return false, false, true
		}
		if request {
			pp.RequestPermission(ctx, platform.PermissionNotifications, done)
		} else {
			pp.PermissionStatus(ctx, platform.PermissionNotifications, done)
		}
		return true, true, true
	default:
		return false, false, false
	}
}

func (a *App) openNativePermissionSettings(kind platform.PermissionKind) (handled bool, err error) {
	plat, permit := a.admitPlatformOutbound()
	switch permit {
	case outboundDenied:
		return true, ErrUnavailable
	case outboundHeadless:
		return false, nil
	case outboundNative:
		pp, ok := plat.(platform.PermissionPlatform)
		if !ok {
			return true, ErrUnsupported
		}
		return true, pp.OpenPermissionSettings(kind)
	default:
		return true, ErrUnavailable
	}
}

func (a *App) queryNativeShareSupport(srcWin *Window) (sup CapabilitySupport, handled bool) {
	plat, permit := a.admitPlatformOutbound()
	switch permit {
	case outboundDenied:
		return CapabilityUnsupported, true
	case outboundHeadless:
		return CapabilityUnsupported, false
	case outboundNative:
	}
	target, ok := plat.(platform.ShareTarget)
	if !ok {
		return CapabilityUnsupported, true
	}
	var srcPlat platform.Window
	if srcWin != nil {
		pw, wp := srcWin.admitWindowOutbound()
		if wp == outboundDenied {
			return CapabilityUnsupported, true
		}
		if wp == outboundNative {
			srcPlat = pw
		}
	}
	return fromPlatformCapabilitySupport(target.ShareSupport(srcPlat)), true
}

func (a *App) probeNativeShareTarget(w *Window, hasStreams bool) (
	target platform.ShareTarget,
	pw platform.Window,
	native bool,
	aborted bool,
	err error,
) {
	plat, platPermit := a.admitPlatformOutbound()
	switch platPermit {
	case outboundDenied:
		return nil, nil, false, true, nil
	case outboundHeadless:
		return nil, nil, false, false, nil
	case outboundNative:
	}
	var winPermit outboundPermit
	if w != nil {
		pw, winPermit = w.admitWindowOutbound()
		if winPermit == outboundDenied {
			return nil, nil, false, true, nil
		}
	}
	target, ok := plat.(platform.ShareTarget)
	if !ok {
		return nil, nil, true, false, ErrUnsupported
	}
	support := target.ShareSupport(pw)
	switch support {
	case platform.CapabilitySupported:
	case platform.CapabilityRequiresPackage:
		return nil, nil, true, false, ErrUnavailable
	default:
		return nil, nil, true, false, ErrUnsupported
	}
	if !hasStreams {
		return target, pw, true, false, nil
	}
	st, ok := target.(platform.StreamShareTarget)
	if !ok {
		return nil, nil, true, false, ErrUnsupported
	}
	if !st.SupportsShareStreams() {
		return nil, nil, true, false, ErrUnsupported
	}
	return target, pw, true, false, nil
}

func (a *App) retainNativeShareStream(retainer platform.ShareStreamRetainer) (sf platform.ShareStreamFile, aborted bool, err error) {
	if !a.canAdmitHostOutbound() {
		return platform.ShareStreamFile{}, true, nil
	}
	sf, err = retainer.RetainShareStream()
	return sf, false, err
}

func (a *App) invokeNativeShareWithTarget(
	w *Window,
	target platform.ShareTarget,
	ctx context.Context,
	data platform.ShareData,
	anchor platform.Rect,
	done func(error),
) (aborted bool) {
	if target == nil {
		return false
	}
	_, platPermit := a.admitPlatformOutbound()
	if platPermit != outboundNative {
		return true
	}
	var pw platform.Window
	if w != nil {
		var winPermit outboundPermit
		pw, winPermit = w.admitWindowOutbound()
		if winPermit == outboundDenied {
			return true
		}
	}
	target.Share(ctx, pw, data, anchor, done)
	return false
}

func (a *App) invokeNativeShare(
	w *Window,
	ctx context.Context,
	hasStreams bool,
	data platform.ShareData,
	anchor platform.Rect,
	done func(error),
) (native bool, aborted bool, err error) {
	target, pw, native, aborted, err := a.probeNativeShareTarget(w, hasStreams)
	if aborted || !native || err != nil {
		return native, aborted, err
	}
	target.Share(ctx, pw, data, anchor, done)
	return true, false, nil
}

func (a *App) launchNativeFileDialog(entry *activeFilePanel, reqDTO corebridge.FileDialogRequestDTO) (handled bool, aborted bool) {
	plat, permit := a.admitPlatformOutbound()
	switch permit {
	case outboundDenied:
		return true, true
	case outboundHeadless:
		return false, false
	case outboundNative:
	}
	var platParent platform.Window
	if entry.parentWin != nil {
		pw, wp := entry.parentWin.admitWindowOutbound()
		if wp == outboundDenied {
			return true, true
		}
		if wp == outboundNative {
			platParent = pw
		}
	}
	if entry.kind == fileDialogOpen {
		a.launchNativeOpenDialog(plat, platParent, entry, reqDTO)
		return true, false
	}
	a.launchNativeSaveDialog(plat, platParent, entry, reqDTO)
	return true, false
}

func (a *App) launchNativeOpenDialog(
	plat platform.Platform,
	platParent platform.Window,
	entry *activeFilePanel,
	reqDTO corebridge.FileDialogRequestDTO,
) {
	platOpts := platform.OpenOptions{
		Title:           reqDTO.Title,
		Multiple:        reqDTO.Multiple,
		Directories:     reqDTO.Directories,
		AllowedSuffixes: slices.Clone(reqDTO.AllowedSuffixes),
		Parent:          platParent,
		Appearance:      platform.WindowAppearanceSystem,
	}
	if !reqDTO.Directories {
		if stream, ok := plat.(platform.StreamFileDialogs); ok {
			stream.OpenFileHandles(entry.panelCtx, platOpts, func(handles []platform.FileHandle, err error) {
				a.onFileDialogStreamCallback(entry, adaptFileHandles(handles), err)
			})
			return
		}
	}
	plat.OpenFiles(entry.panelCtx, platOpts, func(paths []string, err error) {
		a.onFileDialogOpenPathsCallback(entry, paths, err)
	})
}

func (a *App) launchNativeSaveDialog(
	plat platform.Platform,
	platParent platform.Window,
	entry *activeFilePanel,
	reqDTO corebridge.FileDialogRequestDTO,
) {
	platOpts := platform.SaveOptions{
		Title:           reqDTO.Title,
		Name:            reqDTO.Name,
		Directory:       reqDTO.Directory,
		AllowedSuffixes: slices.Clone(reqDTO.AllowedSuffixes),
		Parent:          platParent,
		Appearance:      platform.WindowAppearanceSystem,
	}
	if stream, ok := plat.(platform.StreamFileDialogs); ok {
		stream.SaveFileHandle(entry.panelCtx, platOpts, func(handle platform.FileHandle, err error) {
			var adapted []FileHandle
			if handle != nil && !isNilFileHandle(handle) {
				adapted = []FileHandle{handle}
			}
			a.onFileDialogStreamCallback(entry, adapted, err)
		})
		return
	}
	plat.SaveFile(entry.panelCtx, platOpts, func(path string, err error) {
		a.onFileDialogSavePathCallback(entry, path, err)
	})
}

func (a *App) attachNativeClipboardWatcher() {
	if a == nil || a.clipboard.watcherAttached || len(a.clipboard.changeSubs) == 0 {
		return
	}
	plat, permit := a.admitPlatformOutbound()
	if permit != outboundNative {
		return
	}
	w, ok := plat.(platform.ClipboardWatcher)
	if !ok {
		return
	}
	a.clipboard.watcherAttached = true
	w.WatchClipboard(func() {
		if !a.canAdmitHostOutbound() {
			return
		}
		a.onPlatformClipboardChanged()
	})
	if a.currentPlatform() != plat {
		w.WatchClipboard(nil)
		return
	}
	if !a.canAcceptWindow() || len(a.clipboard.changeSubs) == 0 {
		a.clipboard.watcherAttached = false
		w.WatchClipboard(nil)
	}
}

func (a *App) detachNativeClipboardWatcher() {
	if a == nil || !a.clipboard.watcherAttached {
		return
	}
	a.clipboard.watcherAttached = false
	plat, permit := a.acquirePlatformOutbound()
	if permit != outboundNative {
		return
	}
	if w, ok := plat.(platform.ClipboardWatcher); ok {
		w.WatchClipboard(nil)
	}
}

func (a *App) detachNativeClipboardOnClose() any {
	if a == nil {
		return nil
	}
	watcherAttached := a.clipboard.watcherAttached
	a.clipboard.watcherAttached = false
	env := a.sysEnv.Load()
	detachAsync := env != nil && env.installedServices&attachSvcAsyncClip != 0
	if detachAsync {
		env.installedServices &^= attachSvcAsyncClip
	}
	plat, permit := a.acquirePlatformOutbound()
	if permit != outboundNative {
		return nil
	}
	var merged any
	if watcherAttached {
		if w, ok := plat.(platform.ClipboardWatcher); ok {
			merged = mergePanic(merged, callRecover(func() {
				w.WatchClipboard(nil)
			}))
		}
	}
	if detachAsync {
		if ac, ok := plat.(platform.AsyncClipboard); ok {
			merged = mergePanic(merged, callRecover(func() {
				ac.SetClipboardWriteHandler(nil)
			}))
		}
	}
	return merged
}

func (a *App) detachNativeActivationOnClose() any {
	if a == nil {
		return nil
	}
	env := a.sysEnv.Load()
	if env == nil || env.installedServices&attachSvcActivation == 0 {
		return nil
	}
	env.installedServices &^= attachSvcActivation
	plat, permit := a.acquirePlatformOutbound()
	if permit != outboundNative {
		return nil
	}
	if ap, ok := plat.(platform.ActivationPlatform); ok {
		return callRecover(func() {
			ap.SetActivationHandler(nil)
		})
	}
	return nil
}
