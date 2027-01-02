package core

import (
	"context"
	"errors"
	"image"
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
	// State is the initial presentation state. WindowStateMinimized and
	// unknown values are treated as WindowStateNormal.
	State WindowState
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

func (b *gpuContextBackend) renderImage(sc *scene.Scene, raster scene.GlyphRasterizer) (*image.RGBA, error) {
	return b.ctx.RenderImage(sc, raster)
}

func (b *gpuContextBackend) setRenderWatch(w *gpu.RenderWatch) {
	b.ctx.SetRenderWatch(w)
}

func (b *gpuContextBackend) adapterInfo() webgpu.AdapterInfo {
	return b.ctx.Adapter()
}

func (b *gpuContextBackend) presentMode() string {
	return b.ctx.PresentMode()
}

func (b *gpuContextBackend) deviceError() error {
	return b.ctx.DeviceError()
}

func (b *gpuContextBackend) abandonedSurfaces() int {
	return b.ctx.AbandonedSurfaces()
}

func (b *gpuContextBackend) abandonedOverflow() bool {
	return b.ctx.AbandonedOverflow()
}

func (b *gpuContextBackend) abandonedExhausted() bool {
	return b.ctx.AbandonedExhausted()
}

type hostStopPhase uint8

const (
	hostRunning hostStopPhase = iota
	hostTerminateDeferred
	hostStopping
	hostStopped
)

type terminalQuitState uint32

const (
	terminalQuitNone terminalQuitState = iota
	terminalQuitOrdinary
	terminalQuitFatal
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
	exec    renderExecutorHandle
	startup startupTimeline

	deviceEpoch        uint64
	orphanedExecutors  []renderExecutor
	terminalStartupErr error

	// Writes are linearized under L1 (App.postMu); lock-free readers use Load().
	// Linearizes App.Quit() against modal fatal error presentation without
	// blocking or introducing new lock order edges.
	terminalQuit atomic.Uint32

	// UI-thread exclusive persistent effect queue and global fatal barrier.
	pendingEffects    []renderEffect
	pendingEffectHead int
	fatalBarrier      bool

	stopPhase         atomic.Uint32
	zeroWinSettling   bool
	zeroWinSettle     zeroWinSettleReq
	gpuOpDepth        int
	hostCallbackDepth int
	agentBusyDepth    int
	openingWinDepth   int
	syncWaitDepth     int
	winOpenGen        uint64

	// Unified post/pump gate (canonical lock order: App.postMu -> realAppHost.pumpMu).
	pumpMu          sync.Mutex
	pumpCond        *sync.Cond
	pumpOpen        bool
	pumpDraining    bool
	pumpNeedsMore   bool
	pumpRenderDirty bool
	pumpInFlight    int
	nextWakeToken   uint64
	activeWakeToken uint64
	drainUIPumpFn   func()

	// Optional test seams.
	testAfterDrainPass          func()
	testForceWindowsSyncWndProc bool
}

// Run creates an application, attaches the default native platform backend,
// runs setup once the platform event loop is ready, and blocks until the
// application quits.
func Run(opts AppOptions, setup func(app *App) error) error {
	tl := noteRunEnter()
	a := NewApp()
	if opts.Identity != (AppIdentity{}) {
		a.ensureSysOps().identity = opts.Identity
	}
	tl.notePlatformStart()
	plat, err := openDefaultPlatform()
	if err != nil {
		a.closeApp()
		return err
	}
	tl.notePlatformEnd()
	return a.runWithPlatformStartup(plat, nil, renderExecAuto, setup, tl)
}

func (a *App) runWithPlatform(plat platform.Platform, openGPU gpuBackendFactory, setup func(app *App) error) error {
	return a.runWithPlatformWithMode(plat, openGPU, renderExecAuto, setup)
}

func (a *App) runWithPlatformWithMode(plat platform.Platform, openGPU gpuBackendFactory, mode renderExecMode, setup func(app *App) error) error {
	tl := noteRunEnter()
	tl.notePlatformStart()
	tl.notePlatformEnd()
	return a.runWithPlatformStartup(plat, openGPU, mode, setup, tl)
}

func (a *App) runWithPlatformStartup(plat platform.Platform, openGPU gpuBackendFactory, mode renderExecMode, setup func(app *App) error, tl startupTimeline) error {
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
	isDefaultGPU := openGPU == nil
	if openGPU == nil {
		openGPU = openDefaultGPUBackend
	}

	h := &realAppHost{
		app:         a,
		openGPU:     openGPU,
		startup:     tl,
		deviceEpoch: 1,
		pumpOpen:    true,
	}
	h.pumpCond = sync.NewCond(&h.pumpMu)
	h.drainUIPumpFn = h.drainUIPump
	h.exec = selectRenderExecutor(h, plat, openGPU, isDefaultGPU, mode)
	a.postMu.Lock()
	a.host.Store(h)
	a.postMu.Unlock()
	idleProbeRegisterApp(a)

	normalExit := false
	defer func() {
		idleProbeUnregisterApp(a)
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
	if shouldPreinitFontsForProfile() {
		_, _ = a.ensureFontsWithLocale(true, fontLocaleRequest{})
		h.startup.noteFontEnd()
	}
	a.startProfile()
	a.profileAttachStartup(h.startup)
	defer func() { a.stopProfile() }()

	plat.SetAppHandler(&realAppHandler{app: a, host: h})
	if sc, ok := plat.(platform.ShutdownCoordinator); ok {
		sc.SetShutdownHook(h.onPlatformShutdownHook)
	}
	a.postHook = h.enqueueUIPump

	var setupErr error
	runErr := plat.Run(func() {
		a.profileReady()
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
	a.stopProfile()
	h.closePumpGate()
	normalExit = true
	if setupErr != nil {
		return setupErr
	}
	if runErr != nil {
		return runErr
	}
	return h.terminalStartupErr
}

func (h *realAppHost) executor() renderExecutor {
	if h == nil {
		return inlineRenderExecutor{}
	}
	return h.exec.get()
}

func (h *realAppHost) currentDeviceEpoch() uint64 {
	if h == nil {
		return 0
	}
	return h.deviceEpoch
}

func (h *realAppHost) hasPendingEffects() bool {
	return h != nil && h.pendingEffectHead < len(h.pendingEffects)
}

func (h *realAppHost) allRenderExecutorsStopped() bool {
	if h == nil {
		return true
	}
	if !h.executor().isShutdownStopped() {
		return false
	}
	for _, ex := range h.orphanedExecutors {
		if ex != nil && !ex.isShutdownStopped() {
			return false
		}
	}
	return true
}

func (a *App) allRenderExecutorsStopped() bool {
	if a == nil {
		return true
	}
	if h := a.host.Load(); h != nil {
		return h.allRenderExecutorsStopped()
	}
	return true
}

func (h *realAppHost) hasAbandonedExecutor() bool {
	if h == nil {
		return false
	}
	if h.executor().isDestroyAbandoned() {
		return true
	}
	for _, ex := range h.orphanedExecutors {
		if ex != nil && ex.isDestroyAbandoned() {
			return true
		}
	}
	return false
}

// pendingAsyncCloses returns the total count of unsettled counted destroy
// leases across the active executor and all orphaned executors so zero-window
// settle and idle probe never drop lease accounting after executor abandonment.
func (h *realAppHost) pendingAsyncCloses() int {
	if h == nil {
		return 0
	}
	active := h.executor()
	total := active.pendingAsyncCloses()
	for _, ex := range h.orphanedExecutors {
		if ex != nil && ex != h.exec.impl {
			total += ex.pendingAsyncCloses()
		}
	}
	return total
}

func (h *realAppHost) isWindowsPlatform() bool {
	return h != nil && (h.testForceWindowsSyncWndProc || isWindowsRuntimePlatform())
}

type abandonedFrameRef struct {
	wh        *realWindowHost
	frameID   uint64
	presented bool
	metrics   renderMetricsReceipt
}

type abandonedExecutorPlan struct {
	pinned          []abandonedSlotPin
	boundWins       []*realWindowHost
	abandonedSurfs  []renderSurface
	abandonedFrames []abandonedFrameRef
	canCloseSig     bool
	loopDone        bool
}

func (h *realAppHost) recordOrphanedExecutor(oldExec *threadedRenderExecutor) {
	if h == nil || oldExec == nil {
		return
	}
	for _, ex := range h.orphanedExecutors {
		if ex == oldExec {
			return
		}
	}
	h.orphanedExecutors = append(h.orphanedExecutors, oldExec)
}

// detachAbandonedExecutorMemory atomically detaches oldExec under L3, stops
// its watchdog, unpins completed receipts, and records oldExec in
// orphanedExecutors strictly in memory without invoking any external platform,
// NativeSignal, GPU surface, or user callbacks. Callers must finish all
// remaining pure-memory state transitions before invoking
// finishAbandonedExecutorOutbound.
func (h *realAppHost) detachAbandonedExecutorMemory(oldExec *threadedRenderExecutor) abandonedExecutorPlan {
	if h == nil || oldExec == nil {
		return abandonedExecutorPlan{}
	}
	oldExec.destroyAbandoned = true

	var plan abandonedExecutorPlan
	var staleReceipts []renderReceipt
	oldExec.mu.Lock()
	if oldExec.runState == rtRunning {
		oldExec.runState = rtStopping
		oldExec.cond.Broadcast()
	}
	oldExec.waitTimedOut = true
	plan.canCloseSig = oldExec.uiWaitDepth == 0
	if plan.canCloseSig {
		oldExec.uiWaitAbandoned = true
		plan.loopDone = oldExec.signalLoopDone
	}
	for _, slot := range oldExec.slots {
		if slot == nil {
			continue
		}
		if slot.wh != nil {
			plan.boundWins = append(plan.boundWins, slot.wh)
			if slot.hasPending {
				if slot.pending.sceneSlot >= 0 {
					plan.pinned = append(plan.pinned, abandonedSlotPin{wh: slot.wh, slotIdx: slot.pending.sceneSlot})
				}
				if frameMetricsEnabled && slot.pending.frameID != 0 {
					plan.abandonedFrames = append(plan.abandonedFrames, abandonedFrameRef{wh: slot.wh, frameID: slot.pending.frameID})
				}
			}
			if slot.inFlight {
				if slot.inFlightSub.sceneSlot >= 0 {
					plan.pinned = append(plan.pinned, abandonedSlotPin{wh: slot.wh, slotIdx: slot.inFlightSub.sceneSlot})
				}
				if frameMetricsEnabled && slot.inFlightSub.frameID != 0 {
					plan.abandonedFrames = append(plan.abandonedFrames, abandonedFrameRef{wh: slot.wh, frameID: slot.inFlightSub.frameID})
				}
			}
		}
		if slot.surf != nil {
			plan.abandonedSurfs = append(plan.abandonedSurfs, slot.surf)
			slot.surf = nil
		}
		slot.pending = renderSubmission{}
		slot.hasPending = false
		slot.closeLease = nil
		slot.state = slotStateAbandoned
	}
	clear(oldExec.cmds)
	oldExec.cmds = nil
	staleReceipts = oldExec.receipts
	oldExec.receipts = nil
	oldExec.mu.Unlock()

	oldExec.watchdog.stop()
	for i := range staleReceipts {
		r := &staleReceipts[i]
		unpinReceiptScene(r)
		if frameMetricsEnabled && r.kind == receiptFramePresented && r.wh != nil && r.frameID != 0 {
			plan.abandonedFrames = append(plan.abandonedFrames, abandonedFrameRef{
				wh:        r.wh,
				frameID:   r.frameID,
				presented: r.presented && r.err == nil,
				metrics:   r.metrics,
			})
		}
	}
	h.recordOrphanedExecutor(oldExec)
	return plan
}

// finishAbandonedExecutorOutbound runs external platform, NativeSignal, and
// GPU surface abandonment calls after all pure-memory state transitions have
// committed, isolating every external call so a panic never leaves torn state
// or skips subsequent teardown steps.
func (h *realAppHost) finishAbandonedExecutorOutbound(oldExec *threadedRenderExecutor, plan abandonedExecutorPlan) any {
	var firstPanic any
	if h != nil && h.app != nil {
		if plat, permit := h.app.acquirePlatformOutbound(); permit == outboundNative {
			if ss, ok := plat.(platform.ShutdownSafety); ok {
				firstPanic = mergePanic(firstPanic, callRecover(ss.MarkRenderThreadAbandoned))
			}
		}
	}
	if plan.canCloseSig {
		if plan.loopDone {
			firstPanic = mergePanic(firstPanic, callRecover(oldExec.closeSignalOnce))
		}
	} else {
		// An outer WaitOnUIThread on oldExec is still active; keep wakeSig open
		// until the outermost endExecWait exits and signal it immediately.
		firstPanic = mergePanic(firstPanic, callRecover(oldExec.signalWake))
	}
	firstPanic = mergePanic(firstPanic, abandonSurfacesRecover(plan.abandonedSurfs))
	return firstPanic
}

func abandonSurfacesRecover(surfs []renderSurface) any {
	var firstPanic any
	for _, surf := range surfs {
		if surf == nil {
			continue
		}
		firstPanic = mergePanic(firstPanic, callRecover(surf.Abandon))
	}
	return firstPanic
}

// abandonThreadedExecutorCore performs the shared timeout abandonment sequence
// used by shutdownSync branch B and returns any aggregated panic.
func (h *realAppHost) abandonThreadedExecutorCore(oldExec *threadedRenderExecutor, reason string) any {
	if h == nil || oldExec == nil {
		return nil
	}
	plan := h.detachAbandonedExecutorMemory(oldExec)
	if h.exec.impl == oldExec {
		h.exec = renderExecutorHandle{}
	}

	firstPanic := h.finishAbandonedExecutorOutbound(oldExec, plan)
	firstPanic = mergePanic(firstPanic, oldExec.cancelAllPendingShots(shotReleaseAbandon, reason))
	firstPanic = mergePanic(firstPanic, h.cancelPendingEffectScreenshots())
	return firstPanic
}

func isOpenRealWindow(w *Window) bool {
	return w != nil && w.host != nil && w.host.isOpen()
}

func unpinReceiptScene(r *renderReceipt) {
	if r == nil || r.sceneSlot < 0 || r.leaseID == 0 || r.wh == nil || r.wh.win == nil {
		return
	}
	r.wh.win.pipeline.render.unpin(r.sceneSlot, r.leaseID)
	r.sceneSlot = -1
	r.leaseID = 0
	if r.kind == receiptScreenshotDone && r.shot != nil {
		r.shot.sceneSlot = -1
		r.shot.leaseID = 0
	}
}

type abandonedSlotPin struct {
	wh      *realWindowHost
	slotIdx int
}

func markWindowOrphanedIfThreaded(wh *realWindowHost) {
	if wh == nil || !wh.isOpen() || wh.surface != nil || wh.surfaceState == realSurfaceNone || wh.surfaceState == realSurfaceOrphaned {
		return
	}
	wh.surfaceGen++
	wh.surfaceState = realSurfaceOrphaned
	wh.animBackpressured = false
}

// orphanThreadedExecutor is the single runtime abandonment transaction shared
// by stopWindowBounded timeout and fallbackToInline timeout. All pure-memory
// state transitions complete before any external platform, NativeSignal,
// surface Abandon(), or user screenshot-cancel callbacks run, and any panic
// from callbacks is preserved.
func (h *realAppHost) orphanThreadedExecutor(oldExec *threadedRenderExecutor, reason string) {
	if h == nil || oldExec == nil {
		return
	}
	plan := h.detachAbandonedExecutorMemory(oldExec)

	for _, p := range plan.pinned {
		if p.wh != nil && p.wh.win != nil {
			p.wh.win.pipeline.render.markSlotAbandoned(p.slotIdx)
		}
	}
	if frameMetricsEnabled {
		for _, f := range plan.abandonedFrames {
			if f.wh == nil || f.wh.win == nil {
				continue
			}
			if f.presented {
				f.wh.win.metricAsyncFramePresented(f.frameID, f.metrics)
				f.wh.win.profileFirstSubmitReceipt(f.metrics)
				continue
			}
			f.wh.win.metricAsyncFrameUnpresented(f.frameID, f.metrics, false)
		}
	}
	if reason != "" {
		idleProbeRecordError(errors.New("core: " + reason))
	}
	// Mark windows bound to oldExec as orphaned BEFORE running external
	// callbacks, skipping any window that already owns an inline surface.
	for _, wh := range plan.boundWins {
		markWindowOrphanedIfThreaded(wh)
	}
	if h.exec.impl == oldExec {
		if h.app != nil {
			for _, w := range h.app.windows {
				if w != nil {
					markWindowOrphanedIfThreaded(w.host)
				}
			}
		}
		h.deviceEpoch++
		h.fatalBarrier = false
		h.exec = renderExecutorHandle{}
	}

	firstPanic := h.finishAbandonedExecutorOutbound(oldExec, plan)
	firstPanic = mergePanic(firstPanic, oldExec.cancelAllPendingShots(shotReleaseAbandon, reason))
	firstPanic = mergePanic(firstPanic, h.cancelPendingEffectScreenshots())
	if firstPanic != nil {
		panic(firstPanic)
	}
}

func (h *realAppHost) fallbackToInline() {
	if h == nil {
		return
	}
	oldExec, ok := h.exec.impl.(*threadedRenderExecutor)
	if !ok || oldExec == nil {
		return
	}
	stopped, firstPanic := oldExec.shutdownBounded(h, oldExec.getFallbackTimeout())
	if !stopped {
		if !oldExec.isDestroyAbandoned() {
			firstPanic = mergePanic(firstPanic, callRecover(func() {
				h.orphanThreadedExecutor(oldExec, "render executor fallback timed out")
			}))
		} else if h.exec.impl == oldExec {
			// Already orphaned by a nested timeout inside shutdown; preserve
			// realSurfaceOrphaned on live windows without duplicating orphan work.
			h.exec = renderExecutorHandle{}
		}
		if firstPanic != nil {
			panic(firstPanic)
		}
		return
	}
	if h.exec.impl != oldExec {
		if firstPanic != nil {
			panic(firstPanic)
		}
		return
	}
	// Stage 1: detach host and open windows from oldExec before running any
	// platform or user callbacks so reentrant closes/opens target inline mode.
	h.deviceEpoch++
	h.fatalBarrier = false
	h.exec = renderExecutorHandle{}

	defer func() {
		firstPanic = mergePanic(firstPanic, recover())
		firstPanic = mergePanic(firstPanic, h.wakeVisibleOpenWindows())
		if firstPanic != nil {
			panic(firstPanic)
		}
	}()
	firstPanic = mergePanic(firstPanic, h.resetOpenWindowsForInlineFallback())

	// Stage 2: settle remaining receipts and cancel unstarted screenshots on oldExec.
	firstPanic = mergePanic(firstPanic, oldExec.finalizeStopped(h, "render executor switched to inline"))
}

func (h *realAppHost) resetOpenWindowsForInlineFallback() any {
	if h == nil || h.app == nil {
		return nil
	}
	wins := slices.Clone(h.app.windows)
	// Phase 1: reset pure-memory render state on every pre-existing open window
	// before any external SetOffThreadSurface(false) callback can reenter.
	for _, w := range wins {
		if !isOpenRealWindow(w) {
			continue
		}
		wh := w.host
		wh.surfaceGen++
		wh.surfaceState = realSurfaceNone
		wh.surface = nil
		wh.animBackpressured = false
		wh.presentDirty |= presentDirtySurfaceConfig | presentDirtyFrame
	}
	// Phase 2: clear off-thread surface ownership only for snapshotted windows
	// that still own an off-thread surface (never touching newly opened inline
	// windows or skipping siblings if a callback closes a window).
	var firstPanic any
	for _, w := range wins {
		if !isOpenRealWindow(w) || !w.host.offThreadSurface {
			continue
		}
		firstPanic = mergePanic(firstPanic, callRecover(w.host.clearOffThreadSurfaceOwner))
	}
	return firstPanic
}

func (h *realAppHost) wakeVisibleOpenWindows() any {
	if h == nil || h.app == nil {
		return nil
	}
	var firstPanic any
	for _, w := range slices.Clone(h.app.windows) {
		if !isOpenRealWindow(w) {
			continue
		}
		wh := w.host
		if !wh.platVisible {
			continue
		}
		firstPanic = mergePanic(firstPanic, callRecover(func() {
			if !wh.isOccluded() {
				wh.onNeedsFrame()
			}
		}))
	}
	return firstPanic
}

func (wh *realWindowHost) clearOffThreadSurfaceOwner() {
	if wh == nil || !wh.offThreadSurface {
		return
	}
	wh.offThreadSurface = false
	if pw, permit := wh.win.acquireWindowOutbound(); permit == outboundNative {
		if oto, ok := pw.(platform.OffThreadSurfaceOwner); ok {
			oto.SetOffThreadSurface(false)
		}
	}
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

func (h *realAppHost) terminalQuitValue() terminalQuitState {
	if h == nil {
		return terminalQuitNone
	}
	return terminalQuitState(h.terminalQuit.Load())
}

func (h *realAppHost) isFatalClaimed() bool {
	return h != nil && h.terminalQuitValue() == terminalQuitFatal
}

func (h *realAppHost) isStopping() bool {
	return h == nil || h.stopPhaseValue() != hostRunning || h.isFatalClaimed()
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
	h.pumpRenderDirty = false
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
		if h.hostCallbackDepth == 0 {
			if completed {
				h.flushDeferredZeroWindowSettle()
				h.maybeEnqueueUIPumpAtSafepoint()
			} else {
				h.maybeEnqueueUIPumpAtSafepointSafe()
			}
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
	return h == nil || h.hasResourceLease() || h.agentBusyDepth > 0 || h.isFatalClaimed()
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
	return h != nil &&
		h.syncWaitDepth == 0 &&
		h.pendingAsyncCloses() == 0 &&
		!h.isHostBusyForSideEffects() &&
		h.app.effectivePhase() == phaseIdle
}

func (h *realAppHost) beginSyncWait() {
	if h != nil {
		h.syncWaitDepth++
	}
}

func (h *realAppHost) endSyncWait() {
	h.endSyncWaitWithStatus(true)
}

func (h *realAppHost) endSyncWaitWithStatus(completed bool) {
	if h == nil {
		return
	}
	h.syncWaitDepth--
	if h.syncWaitDepth != 0 {
		return
	}
	if completed {
		h.maybeEnqueueUIPumpAtSafepoint()
		return
	}
	h.maybeEnqueueUIPumpAtSafepointSafe()
}

func (h *realAppHost) canDispatchUIPumpAtSafepoint() bool {
	if h == nil || h.app == nil {
		return false
	}
	a := h.app
	return !h.isStopping() &&
		h.syncWaitDepth == 0 &&
		!h.zeroWinSettling &&
		h.gpuOpDepth == 0 &&
		h.hostCallbackDepth == 0 &&
		h.openingWinDepth == 0 &&
		a.effectivePhase() == phaseIdle &&
		!a.isVerifyReadOnly() &&
		!a.isEngineBusyForSideEffects() &&
		!a.hasAnyWindowOpeningOrClosing(h) &&
		!a.hasAnyWindowInTx()
}

func (h *realAppHost) canDispatchErrorAtSafepoint() bool {
	return h != nil &&
		h.app != nil &&
		h.canDispatchUIPumpAtSafepoint() &&
		h.app.canDispatchOnErrorNow()
}

func (h *realAppHost) maybeEnqueueUIPumpAtSafepoint() {
	if h == nil {
		return
	}
	if h.canDispatchUIPumpAtSafepoint() && h.hasPendingUIPumpWork() {
		h.enqueueUIPump()
	}
}

func (h *realAppHost) maybeEnqueueUIPumpAtSafepointSafe() {
	if h == nil {
		return
	}
	_ = callRecover(h.maybeEnqueueUIPumpAtSafepoint)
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
	completed := false
	defer func() {
		h.zeroWinSettling = false
		if completed {
			h.maybeEnqueueUIPumpAtSafepoint()
		} else {
			h.maybeEnqueueUIPumpAtSafepointSafe()
		}
	}()
	if h.executor().isThreadedActive() {
		h.deviceEpoch++
		h.fatalBarrier = false
		h.executor().resetDevice(h, h.deviceEpoch)
	} else {
		h.releaseGPUAndRaster()
	}
	if req.state == zeroWinSettleReleaseAndQuit &&
		!h.isStopping() &&
		len(a.windows) == 0 &&
		h.winOpenGen == req.gen {
		a.Quit()
	}
	completed = true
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
	idleProbeRecordPostWakeup()
	fn := h.drainUIPumpFn
	if fn == nil {
		fn = h.drainUIPump
	}
	plat.Post(fn)
	completed = true
}

func (h *realAppHost) enqueueRenderReceiptWake() {
	if h == nil || h.app == nil {
		return
	}
	a := h.app
	a.postMu.Lock()
	h.pumpMu.Lock()
	h.pumpRenderDirty = true
	disp := h.reservePumpWakeLocked(a.plat)
	h.pumpMu.Unlock()
	a.postMu.Unlock()
	if disp.plat != nil {
		h.dispatchPumpWake(disp.plat, disp.tok)
	}
}

func (h *realAppHost) retryPumpWakeOnce() {
	a := h.app
	if a == nil {
		return
	}
	a.postMu.Lock()
	hasWork := len(a.extPosts.queue) > 0
	if !hasWork && a.isSameGoroutineAsCreator() {
		hasWork = a.postScheduled || a.hasPendingPostWork() || h.hasPendingEffects()
	}
	h.pumpMu.Lock()
	var disp pumpDispatch
	if hasWork || h.pumpRenderDirty || h.pumpNeedsMore {
		disp = h.reservePumpWakeLocked(a.plat)
	}
	h.pumpMu.Unlock()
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
	if hasExt || a.postScheduled || a.hasPendingPostWork() || h.hasPendingEffects() {
		return true
	}
	h.pumpMu.Lock()
	dirty := h.pumpRenderDirty || h.pumpNeedsMore
	h.pumpMu.Unlock()
	return dirty
}

func (h *realAppHost) finishDrainUIPumpStop() {
	h.pumpMu.Lock()
	h.pumpNeedsMore = false
	h.pumpRenderDirty = false
	h.pumpDraining = false
	h.pumpMu.Unlock()
}

func (h *realAppHost) shouldContinueDrainUIPump() bool {
	hasEffects := h.hasPendingEffects()
	h.pumpMu.Lock()
	if !h.pumpOpen {
		h.pumpNeedsMore = false
		h.pumpRenderDirty = false
		h.pumpDraining = false
		h.pumpMu.Unlock()
		return false
	}
	if h.pumpNeedsMore || h.pumpRenderDirty || hasEffects {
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
		_ = h.cancelPendingEffectScreenshots()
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
	hasWork := len(a.extPosts.queue) > 0 || a.postScheduled || a.hasPendingPostWork() || h.hasPendingEffects()
	h.pumpMu.Lock()
	more := h.pumpNeedsMore || h.pumpRenderDirty || hasWork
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
	// Evaluate safepoint BEFORE acquiring L2 (h.pumpMu) because
	// canDispatchUIPumpAtSafepoint queries App.isExtDraining() under L1 (a.postMu).
	canDrainAtSafepoint := h.isStopping() || h.canDispatchUIPumpAtSafepoint()
	h.pumpMu.Lock()
	if h.pumpDraining {
		h.pumpNeedsMore = true
		h.pumpMu.Unlock()
		return
	}
	if !h.pumpOpen {
		h.activeWakeToken = 0
		h.pumpNeedsMore = false
		h.pumpMu.Unlock()
		return
	}
	if !canDrainAtSafepoint {
		h.activeWakeToken = 0
		h.pumpNeedsMore = true
		h.pumpMu.Unlock()
		return
	}
	h.activeWakeToken = 0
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
			_ = h.cancelPendingEffectScreenshots()
			h.finishDrainUIPumpStop()
			normalExit = true
			return
		}
		h.pumpMu.Lock()
		hasRenderDirty := h.pumpRenderDirty
		h.pumpRenderDirty = false
		h.pumpMu.Unlock()
		if hasRenderDirty || h.hasPendingEffects() {
			h.executor().drainReceipts(h, false)
		}
		if h.isStopping() {
			_ = h.cancelPendingEffectScreenshots()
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
	if h.isStopping() {
		_ = h.cancelPendingEffectScreenshots()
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

func (h *realAppHost) showFatalDialog(err error) {
	if h == nil || h.app == nil || err == nil {
		return
	}
	if plat, permit := h.app.acquirePlatformOutbound(); permit == outboundNative {
		if fmb, ok := plat.(platform.FatalMessageBox); ok {
			h.hostCallbackDepth++
			h.enterAgentBusy()
			defer func() {
				h.hostCallbackDepth--
				h.leaveAgentBusy(false)
			}()
			fmb.ShowFatalMessage("Graphics Error", err.Error())
		}
	}
}

func (h *realAppHost) quitPlatformNow() {
	if h == nil || h.app == nil {
		return
	}
	if plat, permit := h.app.acquirePlatformOutbound(); permit == outboundNative {
		plat.Quit()
	}
}

func (h *realAppHost) cancelAllScreenshotsForFatal() any {
	if h == nil {
		return nil
	}
	var firstPanic any
	firstPanic = mergePanic(firstPanic, h.executor().cancelPendingShotsForFatal())
	for _, ex := range h.orphanedExecutors {
		if ex != nil {
			firstPanic = mergePanic(firstPanic, ex.cancelPendingShotsForFatal())
		}
	}
	firstPanic = mergePanic(firstPanic, h.cancelPendingEffectScreenshots())
	return firstPanic
}

func (h *realAppHost) popPendingEffect() renderEffect {
	eff := h.pendingEffects[h.pendingEffectHead]
	h.pendingEffects[h.pendingEffectHead] = renderEffect{}
	h.pendingEffectHead++
	if eff.hasBarrier && eff.wh != nil && eff.wh.pendingErrorBarrier > 0 {
		eff.wh.pendingErrorBarrier--
	}
	return eff
}

func (h *realAppHost) cancelPendingEffectScreenshots() any {
	if h == nil || h.pendingEffectHead >= len(h.pendingEffects) {
		return nil
	}
	var firstPanic any
	cancelErr := agentErrFromScreenshot(errScreenshotCanceled)
	for h.pendingEffectHead < len(h.pendingEffects) {
		eff := h.popPendingEffect()
		if eff.kind != effectScreenshotDone || eff.ticket == nil {
			continue
		}
		if eff.ticket.owner != nil {
			eff.ticket.owner.removePendingShot(eff.ticket)
		}
		firstPanic = mergePanic(firstPanic, callRecover(func() {
			eff.ticket.deliver(nil, cancelErr)
		}))
	}
	h.pendingEffects = h.pendingEffects[:0]
	h.pendingEffectHead = 0
	return firstPanic
}

// claimFatalOwner atomically linearizes exclusive fatal-error ownership under
// L1 (App.postMu) without blocking on external goroutines.
//   - terminalQuitFatal: already claimed; returns (false, false).
//   - terminalQuitNone: caller owns modal fatal dialog and the single plat.Quit().
//   - terminalQuitOrdinary: an ordinary App.Quit() is already in flight or
//     delivered; caller still cancels screenshots and reports OnError /
//     terminalStartupErr, but skips the modal dialog and duplicate plat.Quit().
func (h *realAppHost) claimFatalOwner() (claimed bool, showDialogAndQuit bool) {
	if h == nil || h.app == nil {
		return false, false
	}
	a := h.app
	a.postMu.Lock()
	prev := h.terminalQuitValue()
	if prev == terminalQuitFatal {
		a.postMu.Unlock()
		return false, false
	}
	h.terminalQuit.Store(uint32(terminalQuitFatal))
	a.closeStoppingChLocked()
	h.closePumpGateLocked()
	h.clearZeroWindowSettleLocked()
	a.postMu.Unlock()
	return true, prev == terminalQuitNone
}

func (h *realAppHost) finishFatalOwnerExit(shouldQuit bool, firstPanic, recovered any) {
	if shouldQuit {
		h.quitPlatformNow()
	}
	if merged := mergePanic(firstPanic, recovered); merged != nil {
		panic(merged)
	}
}

func (h *realAppHost) handleFatalGPUError(err error) {
	if h == nil || err == nil || h.isStopping() {
		return
	}
	claimed, showDialogAndQuit := h.claimFatalOwner()
	if !claimed {
		return
	}
	var firstPanic any
	defer func() {
		h.finishFatalOwnerExit(showDialogAndQuit, firstPanic, recover())
	}()

	firstPanic = mergePanic(firstPanic, h.cancelAllScreenshotsForFatal())
	if showDialogAndQuit {
		h.showFatalDialog(err)
	}
}

func callCompletePresentRecover(pc platform.PresentationController, pf platform.PresentationFrame, presented bool) (recovered any) {
	defer func() {
		recovered = recover()
	}()
	pc.CompletePresent(pf, presented)
	return nil
}

func callClearOffThreadRecover(oto platform.OffThreadSurfaceOwner) (recovered any) {
	defer func() {
		recovered = recover()
	}()
	oto.SetOffThreadSurface(false)
	return nil
}

func (h *realAppHost) drainReceiptBatchPhaseA(
	receipts []renderReceipt,
	exec *threadedRenderExecutor,
	terminal bool,
) any {
	var platCallbacksBuf [8]platCallbackItem
	platCallbacks := platCallbacksBuf[:0]

	// Step A1: infallible UI-thread memory settlement and effect staging.
	for i := range receipts {
		r := &receipts[i]
		platCallbacks = h.settleReceiptPhaseA1(r, exec, terminal, platCallbacks)
	}

	// Step A2: stack-local external platform callbacks isolated per item.
	var firstPanic any
	for i := range platCallbacks {
		if exec != nil && exec.isDestroyAbandoned() {
			break
		}
		cb := platCallbacks[i]
		if cb.presentFrame != nil && cb.pc != nil {
			firstPanic = mergePanic(firstPanic, callCompletePresentRecover(cb.pc, cb.presentFrame, cb.presented))
		}
		if exec != nil && exec.isDestroyAbandoned() {
			break
		}
		if cb.offThreadOwner != nil {
			firstPanic = mergePanic(firstPanic, callClearOffThreadRecover(cb.offThreadOwner))
		}
		if exec != nil && exec.isDestroyAbandoned() {
			break
		}
		if cb.releaseDestroy != nil {
			firstPanic = mergePanic(firstPanic, callRecover(cb.releaseDestroy))
		}
	}
	if firstPanic != nil {
		if terminal {
			return firstPanic
		}
		panic(firstPanic)
	}
	return nil
}

func (h *realAppHost) isReceiptPresentedForLiveWindow(r *renderReceipt, terminal bool) bool {
	return !terminal &&
		r.presented &&
		r.err == nil &&
		r.wh.isOpenOrOpening() &&
		r.surfaceGen == r.wh.surfaceGen &&
		r.deviceEpoch == h.currentDeviceEpoch()
}

func (h *realAppHost) settleFrameReceiptMetrics(r *renderReceipt, terminal bool) {
	if r.kind != receiptFramePresented || r.wh == nil || r.wh.win == nil {
		return
	}
	if r.presented && r.err == nil {
		if h.isReceiptPresentedForLiveWindow(r, terminal) && r.frameID != 0 {
			r.wh.nextSubID = r.frameID
		}
		r.wh.win.metricAsyncFramePresented(r.frameID, r.metrics)
		r.wh.win.profileFirstSubmitReceipt(r.metrics)
		return
	}
	r.wh.win.metricAsyncFrameUnpresented(r.frameID, r.metrics, false)
}

func (h *realAppHost) settleReceiptPhaseA1(
	r *renderReceipt,
	exec *threadedRenderExecutor,
	terminal bool,
	platCallbacks []platCallbackItem,
) []platCallbackItem {
	abandoned := exec != nil && exec.isDestroyAbandoned()
	unpinReceiptScene(r)
	if r.wh != nil && r.submitGen > r.wh.lastAckedGen {
		r.wh.lastAckedGen = r.submitGen
	}
	h.settleFrameReceiptMetrics(r, terminal)
	var offThreadOwner platform.OffThreadSurfaceOwner
	if r.kind == receiptWindowClosed && r.closeLease != nil && !abandoned && r.wh != nil && r.wh.offThreadSurface {
		r.wh.offThreadSurface = false
		if pw, permit := r.wh.win.acquireWindowOutbound(); permit == outboundNative {
			if oto, ok := pw.(platform.OffThreadSurfaceOwner); ok {
				offThreadOwner = oto
			}
		}
	}
	var release func()
	if r.closeLease != nil {
		release = r.closeLease.settle(exec)
	}
	if offThreadOwner != nil || release != nil {
		platCallbacks = append(platCallbacks, platCallbackItem{
			offThreadOwner: offThreadOwner,
			releaseDestroy: release,
		})
	}
	if !abandoned && r.presentFrame != nil && r.presentCtrl != nil {
		platCallbacks = append(platCallbacks, platCallbackItem{
			pc:           r.presentCtrl,
			presentFrame: r.presentFrame,
			presented:    r.presented,
		})
	} else {
		r.presentFrame = nil
	}

	if r.kind == receiptScreenshotDone {
		h.stageScreenshotReceipt(r, terminal)
		return platCallbacks
	}
	if terminal || r.kind == receiptWindowClosed {
		return platCallbacks
	}
	h.settleBusinessReceipt(r)
	return platCallbacks
}

func (h *realAppHost) stageScreenshotReceipt(r *renderReceipt, terminal bool) {
	if r.shot == nil {
		return
	}
	if !h.isStopping() && !r.shotCanceled {
		if r.shot.owner != nil {
			r.shot.owner.removePendingShot(r.shot)
		}
		h.pendingEffects = append(h.pendingEffects, renderEffect{
			kind:    effectScreenshotDone,
			ticket:  r.shot,
			shotImg: r.shotImg,
			shotErr: r.shotErr,
		})
		return
	}
	if !terminal {
		if r.shot.owner != nil {
			r.shot.owner.removePendingShot(r.shot)
		}
		h.pendingEffects = append(h.pendingEffects, renderEffect{
			kind:    effectScreenshotDone,
			ticket:  r.shot,
			shotErr: errScreenshotCanceled,
		})
	}
}

func (h *realAppHost) shouldIgnoreStaleFatal(
	wh *realWindowHost,
	surfaceGen, deviceEpoch uint64,
	err error,
	allowOpening bool,
) bool {
	if h == nil {
		return true
	}
	if deviceEpoch != 0 && deviceEpoch != h.currentDeviceEpoch() {
		return true
	}
	if stage, ok := webgpu.StageOf(err); ok && stage == webgpu.StageSurface {
		live := wh != nil && wh.isOpen()
		if allowOpening {
			live = wh != nil && wh.isOpenOrOpening()
		}
		if !live || surfaceGen != wh.surfaceGen {
			return true
		}
	}
	return false
}

func (h *realAppHost) hasPendingFatalEffect() bool {
	for i := h.pendingEffectHead; i < len(h.pendingEffects); i++ {
		k := h.pendingEffects[i].kind
		if k == effectSurfaceCreateFailed || k == effectFatalGPUError {
			return true
		}
	}
	return false
}

func (h *realAppHost) settleBusinessReceipt(r *renderReceipt) {
	if r.deviceEpoch != 0 && r.deviceEpoch != h.currentDeviceEpoch() {
		return
	}
	if r.kind == receiptSurfaceCreateFailed {
		if h.shouldIgnoreStaleFatal(r.wh, r.surfaceGen, r.deviceEpoch, r.err, true) {
			return
		}
		h.fatalBarrier = true
		h.pendingEffects = append(h.pendingEffects, renderEffect{
			kind:        effectSurfaceCreateFailed,
			wh:          r.wh,
			surfaceGen:  r.surfaceGen,
			deviceEpoch: r.deviceEpoch,
			err:         r.err,
		})
		return
	}
	if r.err != nil && isFatalRenderErr(r.err, r.fromConfigure) {
		if h.shouldIgnoreStaleFatal(r.wh, r.surfaceGen, r.deviceEpoch, r.err, true) {
			return
		}
		h.fatalBarrier = true
		h.pendingEffects = append(h.pendingEffects, renderEffect{
			kind:        effectFatalGPUError,
			wh:          r.wh,
			surfaceGen:  r.surfaceGen,
			deviceEpoch: r.deviceEpoch,
			err:         r.err,
		})
		return
	}
	wh := r.wh
	if wh == nil || !wh.isOpenOrOpening() || r.surfaceGen != wh.surfaceGen || r.deviceEpoch != h.currentDeviceEpoch() {
		return
	}
	if r.kind == receiptFramePresented && r.presented && r.err == nil {
		wh.skipStreak = 0
	} else if r.kind == receiptFramePresented && !r.presented {
		h.settleUnpresentedFrameReceipt(r, wh)
		return
	}
	if h.fatalBarrier || wh.pendingErrorBarrier > 0 {
		h.pendingEffects = append(h.pendingEffects, renderEffect{
			kind:           effectWindowVisual,
			visualKind:     r.kind,
			wh:             wh,
			submitGen:      r.submitGen,
			surfaceGen:     r.surfaceGen,
			deviceEpoch:    r.deviceEpoch,
			acquireStalled: r.acquireStalled,
		})
		return
	}
	wh.applyPresentedVisualState(r.kind, r.submitGen, r.acquireStalled, true)
}

func (h *realAppHost) settleUnpresentedFrameReceipt(r *renderReceipt, wh *realWindowHost) {
	if r.submitGen == wh.submittedGen {
		if errors.Is(r.err, gpu.ErrOccluded) || errors.Is(r.err, gpu.ErrRevoked) || errors.Is(r.err, gpu.ErrSkipped) {
			wh.presentDirty |= presentDirtyFrame
		}
		if r.fromConfigure {
			wh.presentDirty |= presentDirtySurfaceConfig | presentDirtyFrame
		}
	}
	if errors.Is(r.err, gpu.ErrOccluded) {
		wh.skipStreak = 0
		return
	}
	if errors.Is(r.err, gpu.ErrRevoked) {
		wh.skipStreak = 0
		h.recordReceiptWake(wh, r.surfaceGen, r.deviceEpoch)
		return
	}
	if errors.Is(r.err, gpu.ErrSkipped) {
		wh.skipStreak++
		if wh.skipStreak <= maxConsecutiveSkipWake {
			h.recordReceiptWake(wh, r.surfaceGen, r.deviceEpoch)
		}
		return
	}
	if r.err == nil {
		return
	}
	wh.pendingErrorBarrier++
	h.pendingEffects = append(h.pendingEffects, renderEffect{
		kind:        effectWindowError,
		wh:          wh,
		err:         r.err,
		surfaceGen:  r.surfaceGen,
		deviceEpoch: r.deviceEpoch,
		hasBarrier:  true,
	})
}

func (h *realAppHost) recordReceiptWake(wh *realWindowHost, surfaceGen, deviceEpoch uint64) {
	if !wh.platVisible {
		return
	}
	h.pendingEffects = append(h.pendingEffects, renderEffect{
		kind:        effectWindowWake,
		wh:          wh,
		surfaceGen:  surfaceGen,
		deviceEpoch: deviceEpoch,
	})
}

func (h *realAppHost) drainPendingEffects() {
	if h == nil {
		return
	}
	for h.pendingEffectHead < len(h.pendingEffects) {
		eff := h.popPendingEffect()
		if h.isStopping() {
			if eff.kind == effectScreenshotDone && eff.ticket != nil {
				if eff.ticket.owner != nil {
					eff.ticket.owner.removePendingShot(eff.ticket)
				}
				_ = callRecover(func() {
					eff.ticket.deliver(nil, agentErrFromScreenshot(errScreenshotCanceled))
				})
			}
			continue
		}
		switch eff.kind {
		case effectSurfaceCreateFailed, effectFatalGPUError:
			if h.shouldIgnoreStaleFatal(eff.wh, eff.surfaceGen, eff.deviceEpoch, eff.err, false) {
				if !h.hasPendingFatalEffect() {
					h.fatalBarrier = false
				}
				continue
			}
			h.commitFatalEffect(eff)
			_ = h.cancelPendingEffectScreenshots()
			return
		case effectScreenshotDone:
			if eff.ticket != nil {
				if eff.ticket.owner != nil {
					eff.ticket.owner.removePendingShot(eff.ticket)
				}
				eff.ticket.deliver(eff.shotImg, agentErrFromScreenshot(eff.shotErr))
			}
		case effectIdleProbeFirstPresent:
			idleProbeDispatchFirstPresent(h.app)
		case effectWindowError, effectWindowWake, effectWindowVisual:
			h.dispatchNonFatalEffect(eff)
		}
	}
	if h.pendingEffectHead >= len(h.pendingEffects) {
		h.pendingEffects = h.pendingEffects[:0]
		h.pendingEffectHead = 0
	}
}

func (h *realAppHost) dispatchNonFatalEffect(eff renderEffect) {
	wh := eff.wh
	if wh == nil || !wh.isOpen() || eff.surfaceGen != wh.surfaceGen || eff.deviceEpoch != h.currentDeviceEpoch() {
		return
	}
	switch eff.kind {
	case effectWindowError:
		wh.win.reportWindowError(eff.err)
	case effectWindowWake:
		if wh.platVisible && !wh.isOccluded() {
			wh.onNeedsFrame()
		}
	case effectWindowVisual:
		wh.applyPresentedVisualState(eff.visualKind, eff.submitGen, eff.acquireStalled, false)
	case effectSurfaceCreateFailed, effectFatalGPUError, effectScreenshotDone, effectIdleProbeFirstPresent:
	}
}

func (h *realAppHost) commitFatalEffect(eff renderEffect) {
	if h == nil || h.app == nil {
		return
	}
	claimed, showDialogAndQuit := h.claimFatalOwner()
	if !claimed {
		return
	}
	if eff.kind == effectSurfaceCreateFailed && h.terminalStartupErr == nil {
		h.terminalStartupErr = eff.err
	}
	a := h.app
	var firstPanic any
	defer func() {
		h.finishFatalOwnerExit(showDialogAndQuit, firstPanic, recover())
	}()

	firstPanic = mergePanic(firstPanic, h.cancelAllScreenshotsForFatal())
	if eff.wh != nil && eff.wh.win != nil && !eff.wh.win.closed {
		eff.wh.win.reportWindowError(eff.err)
	} else {
		a.recordAppError(eff.err)
	}
	if showDialogAndQuit {
		h.showFatalDialog(eff.err)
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
		h.stopPhaseValue() < hostStopping &&
		h.syncWaitDepth == 0 &&
		!(h.isWindowsPlatform() && h.executor().isThreadedActive()) &&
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
		snap := slices.Clone(a.windows)
		for _, w := range slices.Backward(snap) {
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
	if oldExec, ok := h.exec.impl.(*threadedRenderExecutor); ok && oldExec != nil {
		stopped, shutdownPanic := oldExec.shutdownBounded(h, oldExec.getShutdownTimeout())
		firstPanic = mergePanic(firstPanic, shutdownPanic)
		if stopped {
			firstPanic = mergePanic(firstPanic, oldExec.finalizeStopped(h, "application shutting down"))
			firstPanic = mergePanic(firstPanic, h.cancelPendingEffectScreenshots())
			if !h.hasAbandonedExecutor() {
				if sc, ok := a.plat.(platform.ShutdownCoordinator); ok {
					firstPanic = mergePanic(firstPanic, callRecover(sc.FlushPendingDestroys))
				}
			}
		} else {
			if !oldExec.isDestroyAbandoned() {
				firstPanic = mergePanic(firstPanic, h.abandonThreadedExecutorCore(oldExec, "application shutting down"))
			} else {
				firstPanic = mergePanic(firstPanic, h.cancelPendingEffectScreenshots())
			}
			if h.exec.impl == oldExec {
				h.exec = renderExecutorHandle{}
			}
		}
		firstPanic = mergePanic(firstPanic, callRecover(func() {
			a.closeAppInternal(true)
		}))
	} else {
		firstPanic = mergePanic(firstPanic, h.cancelPendingEffectScreenshots())
		if !h.hasAbandonedExecutor() {
			if sc, ok := a.plat.(platform.ShutdownCoordinator); ok {
				firstPanic = mergePanic(firstPanic, callRecover(sc.FlushPendingDestroys))
			}
		}
		firstPanic = mergePanic(firstPanic, callRecover(h.releaseGPUAndRaster))
		firstPanic = mergePanic(firstPanic, callRecover(func() {
			a.closeAppInternal(true)
		}))
	}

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
	idleProbeRecordExternal(idleExtAppLifecycle)
	ah.app.Quit()
}

func (ah *realAppHandler) Terminate() {
	if ah == nil || ah.app == nil || ah.host == nil {
		return
	}
	h := ah.host
	a := ah.app
	if h.stopPhaseValue() >= hostStopping {
		h.quitPlatformNow()
		return
	}
	if !a.canRunSyncShutdownNow(h) {
		// D4671 Fail-Safe Defer to Safepoint: tear down nothing on a busy stack,
		// keep lifeState untouched, reject new posts, skip subsequent Surface.Render
		// calls, and let top-level onPlatformShutdownHook complete canonical shutdownSync().
		// OS Terminate bypasses the app-level terminalQuitFatal guard so
		// system shutdown/termination is never blocked by an open error dialog.
		h.requestDeferredTerminate()
		h.quitPlatformNow()
		return
	}
	h.shutdownSync()
	h.quitPlatformNow()
}

func (ah *realAppHandler) Reopen(bool) bool {
	idleProbeRecordExternal(idleExtAppLifecycle)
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
	h := a.host.Load()
	if h == nil {
		return
	}
	a.postMu.Lock()
	plat := a.plat
	prev := h.terminalQuitValue()
	if plat == nil || prev == terminalQuitFatal {
		a.postMu.Unlock()
		return
	}
	if prev == terminalQuitNone {
		h.terminalQuit.Store(uint32(terminalQuitOrdinary))
	}
	a.postMu.Unlock()
	plat.Quit()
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
	return p != nil && p.app == a && !p.closed && !p.headless && p.plat != nil && p.host != nil && p.host.state == realWinOpen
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
	if opts.Parent != nil && !isValidRealWindowParent(a, opts.Parent) {
		return nil, errInvalidWindowParent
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
	if w.closed {
		return
	}
	if w.isRealHostUnavailable() {
		return
	}
	checkWindowStateWriteAllowed(w.app, w.pipeline, "Window.Activate")
	_, permit := w.admitWindowOutbound()
	if permit == outboundNative {
		w.ime.pendingNativeOp = imeNativeOpActivate
	}
	completed := false
	defer func() {
		if !completed && w.ime.convergeDepth == 0 {
			w.ime.pendingNativeOp = imeNativeOpNone
		}
	}()
	if w.effectiveHidden() {
		w.show()
	}
	if permit == outboundHeadless && !w.closed && !w.isHiddenTarget() {
		if w.meta.geometry.tuple.state == WindowStateMinimized ||
			len(w.meta.geometry.headlessReqs) > 0 {
			w.enqueueHeadlessStateReq(headlessReqRestore)
		}
		if !w.closed && !w.isHiddenTarget() {
			w.setActive(true)
		}
	}
	w.flushPendingNativeWindowOp()
	completed = true
}

// Hide logically hides w and asks the window system to hide it.
func (w *Window) Hide() {
	if w == nil {
		return
	}
	w.app.checkUIThread("Window.Hide")
	if w.closed {
		return
	}
	if w.isRealHostUnavailable() {
		return
	}
	checkWindowStateWriteAllowed(w.app, w.pipeline, "Window.Hide")
	if _, permit := w.admitWindowOutbound(); permit == outboundNative {
		w.ime.pendingNativeOp = imeNativeOpHide
	}
	completed := false
	defer func() {
		if !completed && w.ime.convergeDepth == 0 {
			w.ime.pendingNativeOp = imeNativeOpNone
		}
	}()
	w.hide()
	w.flushPendingNativeWindowOp()
	completed = true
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
