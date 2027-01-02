package core

import (
	"image"
	"log/slog"
	"os"
	"runtime"
	"slices"
	"sync"
	"time"

	"github.com/linuxsong/ambi/internal/corebridge"
	"github.com/linuxsong/ambi/internal/gpu"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/scene"
	"github.com/linuxsong/ambi/internal/text"
)

const (
	maxPendingScreenshots             = 4
	defaultStopWindowTimeout          = 250 * time.Millisecond
	defaultFallbackTimeout            = 500 * time.Millisecond
	defaultShutdownTimeout            = 2 * time.Second
	defaultSyncResizeFallbackInterval = 16 * time.Millisecond
)

type renderThreadState uint8

const (
	rtIdle renderThreadState = iota
	rtRunning
	rtStopping
	rtTeardown
	rtStopped
)

type renderSlotState uint8

const (
	slotStateCreating renderSlotState = iota
	slotStateLive
	slotStateClosing
	slotStateClosed
	slotStateAbandoned
)

type renderCmdKind uint8

const (
	cmdCreateSurface renderCmdKind = iota
	cmdCloseWindow
	cmdResetDevice
	cmdScreenshot
)

type renderSubmission struct {
	sc                    *scene.Scene
	sceneSlot             int
	leaseID               uint64
	submitGen             uint64
	frameID               uint64
	frameGen              uint64
	metrics               renderMetricsSubmit
	surfaceGen            uint64
	deviceEpoch           uint64
	permitGen             uint64
	physW                 int
	physH                 int
	needConfig            bool
	syncResize            bool
	target                time.Time
	acquireStallThreshold time.Duration
	presentCtrl           platform.PresentationController
	presentFrame          platform.PresentationFrame
}

type renderCommand struct {
	kind        renderCmdKind
	wh          *realWindowHost
	target      platform.SurfaceTarget
	surfaceGen  uint64
	deviceEpoch uint64
	abandon     bool
	shot        *pendingScreenshot
	shotSlot    int
	shotLeaseID uint64
}

type renderWindowSlot struct {
	wh           *realWindowHost
	state        renderSlotState
	surf         renderSurface
	closeLease   *closeLease
	closeAbandon bool

	permitted       bool
	permitGen       uint64
	surfaceGen      uint64
	deviceEpoch     uint64
	hasExpectedSize bool
	expectedW       int
	expectedH       int

	hasPending    bool
	wantSlotFreed bool
	pending       renderSubmission
	inFlight      bool
	inFlightSub   renderSubmission
	skippedRounds int
	rrOrder       uint64
	frameValidFn  func() bool
	configured    bool
	configuredW   int
	configuredH   int
}

func (s *renderWindowSlot) takeCloseLeaseLocked() *closeLease {
	if s == nil {
		return nil
	}
	l := s.closeLease
	s.closeLease = nil
	return l
}

// threadedRenderExecutor runs all GPU backend/surface operations on a single
// OS-locked render goroutine while exchanging immutable submissions and receipts
// with the UI thread.
//
// Canonical lock order: L3 (exec.mu) -> L4 (watchdog.mu). L3 is never held
// across GPU/WSI/platform/signal/user calls or while acquiring L1/L2.
type threadedRenderExecutor struct {
	host    *realAppHost
	openGPU gpuBackendFactory

	// UI-thread exclusive state.
	asyncCloses      int
	uiWaitDepth      int
	destroyAbandoned bool
	drainBuf         []renderReceipt

	// L3-protected shared state.
	mu              sync.Mutex
	cond            *sync.Cond
	runState        renderThreadState
	waitTimedOut    bool
	uiWaitAbandoned bool
	signalLoopDone  bool
	deviceEpoch     uint64
	rrSeq           uint64
	slots           map[*realWindowHost]*renderWindowSlot
	cmds            []renderCommand
	receipts        []renderReceipt
	pendingShots    []*pendingScreenshot

	// Lazily created in ensureStarted(); closed symmetrically via closeSigOnce.
	wakeSig      platform.NativeSignal
	closeSigOnce sync.Once
	done         chan struct{}

	// Render-thread exclusive state.
	gpu              gpuBackend
	needsNativeScope bool
	raster           *text.GlyphRasterizer
	watchdog         *renderWatchdog

	// Optional test overrides for bounded waits.
	stopWindowTimeout time.Duration
	fallbackTimeout   time.Duration
	shutdownTimeout   time.Duration
}

var (
	_ renderExecutor        = (*threadedRenderExecutor)(nil)
	_ screenshotTicketOwner = (*threadedRenderExecutor)(nil)
)

func selectRenderExecutor(h *realAppHost, plat platform.Platform, openGPU gpuBackendFactory, isDefaultGPU bool, mode renderExecMode) renderExecutorHandle {
	wantThreaded := false
	switch mode {
	case renderExecInline:
		wantThreaded = false
	case renderExecThreaded:
		wantThreaded = platformAllowsRenderThread()
	case renderExecAuto:
		wantThreaded = platformAllowsRenderThread() && isDefaultGPU && os.Getenv("AMBI_RENDER_THREAD") == "1"
	}
	if !wantThreaded {
		return renderExecutorHandle{}
	}
	if _, ok := plat.(platform.ShutdownSafety); !ok {
		slog.Warn("core: threaded renderer disabled because platform lacks ShutdownSafety")
		return renderExecutorHandle{}
	}
	if ipr, ok := plat.(platform.InlinePresentationRequirement); ok && ipr.RequiresInlinePresentation() {
		slog.Warn("core: threaded renderer disabled because platform requires inline presentation")
		return renderExecutorHandle{}
	}
	h.deviceEpoch++
	return renderExecutorHandle{
		impl: newThreadedRenderExecutor(h, openGPU, h.deviceEpoch),
	}
}

func newThreadedRenderExecutor(h *realAppHost, openGPU gpuBackendFactory, epoch uint64) *threadedRenderExecutor {
	exec := &threadedRenderExecutor{
		host:        h,
		openGPU:     openGPU,
		runState:    rtIdle,
		deviceEpoch: epoch,
		slots:       make(map[*realWindowHost]*renderWindowSlot),
		watchdog:    newRenderWatchdog(),
	}
	exec.cond = sync.NewCond(&exec.mu)
	return exec
}

func (exec *threadedRenderExecutor) getStopWindowTimeout() time.Duration {
	if exec != nil && exec.stopWindowTimeout > 0 {
		return exec.stopWindowTimeout
	}
	return defaultStopWindowTimeout
}

func (exec *threadedRenderExecutor) getFallbackTimeout() time.Duration {
	if exec != nil && exec.fallbackTimeout > 0 {
		return exec.fallbackTimeout
	}
	return defaultFallbackTimeout
}

func (exec *threadedRenderExecutor) getShutdownTimeout() time.Duration {
	if exec != nil && exec.shutdownTimeout > 0 {
		return exec.shutdownTimeout
	}
	return defaultShutdownTimeout
}

func (exec *threadedRenderExecutor) isThreadedActive() bool {
	return exec != nil && !exec.destroyAbandoned
}

func (exec *threadedRenderExecutor) pendingAsyncCloses() int {
	if exec == nil {
		return 0
	}
	return exec.asyncCloses
}

func (exec *threadedRenderExecutor) isDestroyAbandoned() bool {
	return exec != nil && exec.destroyAbandoned
}

func (exec *threadedRenderExecutor) isAbandonedOrTimedOut() bool {
	if exec == nil {
		return false
	}
	if exec.destroyAbandoned {
		return true
	}
	exec.mu.Lock()
	timedOut := exec.waitTimedOut
	exec.mu.Unlock()
	return timedOut
}

func (exec *threadedRenderExecutor) isShutdownStopped() bool {
	if exec == nil {
		return true
	}
	exec.mu.Lock()
	stopped := exec.runState == rtIdle || exec.runState == rtStopped
	exec.mu.Unlock()
	return stopped
}

func (exec *threadedRenderExecutor) hasFrameActive(wh *realWindowHost) bool {
	if exec == nil || wh == nil {
		return false
	}
	exec.mu.Lock()
	slot := exec.slots[wh]
	active := slot != nil && (slot.hasPending || slot.inFlight)
	exec.mu.Unlock()
	return active
}

func (exec *threadedRenderExecutor) tryEnterAnimBackpressure(wh *realWindowHost) bool {
	if exec == nil || wh == nil {
		return false
	}
	exec.mu.Lock()
	slot := exec.slots[wh]
	backpressured := false
	if slot != nil && (slot.state == slotStateCreating || slot.state == slotStateLive) && slot.hasPending {
		slot.wantSlotFreed = true
		backpressured = true
	}
	exec.mu.Unlock()
	return backpressured
}

func (exec *threadedRenderExecutor) isLoopActiveLocked() bool {
	return (exec.runState == rtRunning || exec.runState == rtStopping) && !exec.waitTimedOut
}

func (exec *threadedRenderExecutor) onAsyncCloseReleased() {
	if exec == nil {
		return
	}
	exec.asyncCloses--
	if exec.asyncCloses < 0 {
		panic("core: threadedRenderExecutor asyncCloses underflow")
	}
}

func (exec *threadedRenderExecutor) closeSignalOnce() {
	if exec == nil {
		return
	}
	exec.closeSigOnce.Do(func() {
		if exec.wakeSig != nil {
			exec.wakeSig.Close()
		}
	})
}

func (exec *threadedRenderExecutor) signalWake() {
	if exec != nil && exec.wakeSig != nil {
		exec.wakeSig.Signal()
	}
}

func (exec *threadedRenderExecutor) notifyUIAfterReceipt() {
	exec.signalWake()
	if exec.host != nil {
		exec.host.enqueueRenderReceiptWake()
	}
}

func (exec *threadedRenderExecutor) ensureStarted(fonts *text.FontSystem) {
	exec.mu.Lock()
	if exec.runState != rtIdle {
		exec.mu.Unlock()
		return
	}
	exec.mu.Unlock()

	var sig platform.NativeSignal
	if h := exec.host; h != nil && h.app != nil {
		if plat, permit := h.app.acquirePlatformOutbound(); permit == outboundNative {
			if sf, ok := plat.(platform.SignalFactory); ok {
				if ns, err := sf.NewSignal(); err == nil && ns != nil {
					sig = ns
				}
			}
		}
	}
	if sig == nil {
		sig = newChanSignal()
	}
	var raster *text.GlyphRasterizer
	if fonts != nil {
		raster = fonts.NewGlyphRasterizer()
	}

	exec.mu.Lock()
	if exec.runState != rtIdle {
		exec.mu.Unlock()
		sig.Close()
		if raster != nil {
			raster.Close()
		}
		return
	}
	exec.wakeSig = sig
	exec.raster = raster
	exec.done = make(chan struct{})
	exec.runState = rtRunning
	exec.mu.Unlock()

	go exec.loop()
}

func (exec *threadedRenderExecutor) registerWindow(wh *realWindowHost, target platform.SurfaceTarget, fonts *text.FontSystem) {
	exec.ensureStarted(fonts)
	slot := &renderWindowSlot{
		wh:              wh,
		state:           slotStateCreating,
		permitted:       wh.platVisible && (wh.win == nil || !wh.win.hidden),
		permitGen:       1,
		surfaceGen:      wh.surfaceGen,
		hasExpectedSize: wh.physWidth > 0 && wh.physHeight > 0,
		expectedW:       wh.physWidth,
		expectedH:       wh.physHeight,
	}
	slot.frameValidFn = func() bool {
		return exec.slotFrameValid(slot)
	}

	exec.mu.Lock()
	if exec.runState != rtRunning || exec.waitTimedOut {
		exec.mu.Unlock()
		return
	}
	slot.deviceEpoch = exec.deviceEpoch
	exec.slots[wh] = slot
	exec.cmds = append(exec.cmds, renderCommand{
		kind:        cmdCreateSurface,
		wh:          wh,
		target:      target,
		surfaceGen:  wh.surfaceGen,
		deviceEpoch: exec.deviceEpoch,
	})
	exec.cond.Signal()
	exec.mu.Unlock()
}

func (exec *threadedRenderExecutor) updateWindowSize(wh *realWindowHost, w, h int) {
	if exec == nil || wh == nil {
		return
	}
	exec.mu.Lock()
	if slot := exec.slots[wh]; slot != nil {
		slot.hasExpectedSize = w > 0 && h > 0
		slot.expectedW = w
		slot.expectedH = h
	}
	exec.mu.Unlock()
}

func (exec *threadedRenderExecutor) revokeWindow(wh *realWindowHost) {
	if exec == nil || wh == nil {
		return
	}
	var retired renderSubmission
	hadPending := false
	exec.mu.Lock()
	if slot := exec.slots[wh]; slot != nil {
		slot.permitted = false
		slot.permitGen++
		if slot.hasPending {
			retired = slot.pending
			slot.pending = renderSubmission{}
			slot.hasPending = false
			hadPending = true
		}
	}
	exec.mu.Unlock()
	if hadPending {
		exec.settleReplacedSubmission(wh, retired, true, false)
	}
}

func (exec *threadedRenderExecutor) permitWindow(wh *realWindowHost) {
	if exec == nil || wh == nil {
		return
	}
	exec.mu.Lock()
	if slot := exec.slots[wh]; slot != nil {
		slot.permitted = true
		slot.permitGen++
	}
	exec.mu.Unlock()
}

func retireSubmissionMemory(wh *realWindowHost, sub renderSubmission, restoreDirty, replacedByNewer bool) {
	if sub.sceneSlot >= 0 && sub.leaseID != 0 && wh != nil && wh.win != nil {
		wh.win.pipeline.render.unpin(sub.sceneSlot, sub.leaseID)
	}
	if wh != nil && sub.submitGen > wh.lastAckedGen {
		wh.lastAckedGen = sub.submitGen
	}
	if restoreDirty && wh != nil {
		wh.presentDirty |= presentDirtyFrame
		if sub.needConfig {
			wh.presentDirty |= presentDirtySurfaceConfig
		}
	}
	if wh != nil && wh.win != nil && sub.frameID != 0 {
		wh.win.metricAsyncFrameUnpresented(sub.frameID, renderMetricsReceipt{}, replacedByNewer)
	}
}

func (exec *threadedRenderExecutor) settleReplacedSubmission(wh *realWindowHost, sub renderSubmission, restoreDirty, replacedByNewer bool) {
	retireSubmissionMemory(wh, sub, restoreDirty, replacedByNewer)
	if !exec.isAbandonedOrTimedOut() && sub.presentFrame != nil && sub.presentCtrl != nil {
		sub.presentCtrl.CompletePresent(sub.presentFrame, false)
	}
}

func (exec *threadedRenderExecutor) tryRetrySyncResizeInline(
	h *realAppHost,
	wh *realWindowHost,
	sc *scene.Scene,
	info platform.FrameInfo,
) {
	if !info.SyncResize || h.exec.impl == exec || h.executor().isThreadedActive() {
		return
	}
	if wh.shouldAbortFrame() || wh.surfaceState != realSurfaceNone ||
		!wh.platVisible || wh.win.hidden || wh.physWidth <= 0 || wh.physHeight <= 0 || wh.isOccluded() {
		return
	}
	if wh.surface == nil && h.openGPU != nil && wh.win.plat != nil {
		wh.ensureInlineSurface()
	}
	if wh.surface == nil || wh.shouldAbortFrame() || !wh.platVisible || wh.win.hidden || wh.physWidth <= 0 || wh.physHeight <= 0 {
		return
	}
	h.executor().submitFrame(h, wh, sc, info)
}

func (exec *threadedRenderExecutor) submitFrame(h *realAppHost, wh *realWindowHost, sc *scene.Scene, info platform.FrameInfo) {
	if exec == nil || h == nil || wh == nil || sc == nil || exec.destroyAbandoned {
		return
	}
	if wh.surfaceState != realSurfaceOpening && wh.surfaceState != realSurfaceReady {
		return
	}
	if wh.win.pipeline.render.abandonedLimitReached() {
		wh.handleAbandonedLimitReached()
		return
	}

	var pc platform.PresentationController
	var pf platform.PresentationFrame
	pw, permit := wh.win.admitWindowOutbound()
	if permit == outboundDenied {
		return
	}
	if permit == outboundNative {
		if ctrl, ok := pw.(platform.PresentationController); ok {
			pc = ctrl
			pf = pc.PreparePresent()
			if pf == nil {
				exec.tryRetrySyncResizeInline(h, wh, sc, info)
				return
			}
		}
	}

	needConfig := wh.presentDirty&presentDirtySurfaceConfig != 0
	wh.presentDirty = 0
	wh.presentGen++
	subGen := wh.presentGen
	wh.submittedGen = subGen
	sceneSlot, leaseID := wh.win.pipeline.render.pinPresented()

	p := wh.win.pipeline
	wh.win.metricResubmitStart(p.frameGen)
	frameID := nextPresentationSubmitID()
	metricsReq := wh.win.metricPrepareAsyncSubmit(frameID, p.render.visualStale)

	sub := renderSubmission{
		sc:                    sc,
		sceneSlot:             sceneSlot,
		leaseID:               leaseID,
		submitGen:             subGen,
		frameID:               frameID,
		frameGen:              p.frameGen,
		metrics:               metricsReq,
		surfaceGen:            wh.surfaceGen,
		physW:                 wh.physWidth,
		physH:                 wh.physHeight,
		needConfig:            needConfig,
		syncResize:            info.SyncResize,
		target:                wh.lastFrameTarget,
		acquireStallThreshold: wh.displayInterval / 2,
		presentCtrl:           pc,
		presentFrame:          pf,
	}

	var replaced renderSubmission
	hadReplaced := false
	accepted := false
	exec.mu.Lock()
	slot := exec.slots[wh]
	if exec.runState == rtRunning && !exec.waitTimedOut && slot != nil &&
		slot.permitted &&
		(slot.state == slotStateCreating || slot.state == slotStateLive) &&
		slot.surfaceGen == wh.surfaceGen {
		sub.permitGen = slot.permitGen
		sub.deviceEpoch = exec.deviceEpoch
		if slot.hasPending {
			replaced = slot.pending
			hadReplaced = true
			if replaced.needConfig {
				sub.needConfig = true
			}
			if replaced.syncResize {
				sub.syncResize = true
			}
		}
		slot.pending = sub
		slot.hasPending = true
		accepted = true
		exec.cond.Signal()
	}
	exec.mu.Unlock()

	if !accepted {
		exec.settleReplacedSubmission(wh, sub, true, false)
		exec.tryRetrySyncResizeInline(h, wh, sc, info)
		return
	}
	if hadReplaced {
		exec.settleReplacedSubmission(wh, replaced, false, true)
	}
	if info.SyncResize {
		exec.waitSyncResize(h, wh, subGen)
	}
}

func (exec *threadedRenderExecutor) promoteSyncResize(h *realAppHost, wh *realWindowHost) {
	if exec == nil || h == nil || wh == nil || exec.destroyAbandoned {
		return
	}
	targetGen := wh.submittedGen
	exec.mu.Lock()
	if slot := exec.slots[wh]; slot != nil && slot.hasPending {
		slot.pending.syncResize = true
		exec.cond.Signal()
	}
	exec.mu.Unlock()
	exec.waitSyncResize(h, wh, targetGen)
}

func (exec *threadedRenderExecutor) beginExecWait(h *realAppHost) {
	exec.uiWaitDepth++
	if h != nil {
		h.beginSyncWait()
	}
}

func (exec *threadedRenderExecutor) endExecWait(h *realAppHost, completed bool) {
	exec.uiWaitDepth--
	signalDone := false
	if h != nil {
		defer func() {
			h.endSyncWaitWithStatus(completed && signalDone)
		}()
	}
	if exec.uiWaitDepth > 0 {
		exec.signalWake()
	} else if exec.destroyAbandoned {
		exec.mu.Lock()
		exec.uiWaitAbandoned = true
		loopDone := exec.signalLoopDone
		exec.mu.Unlock()
		if loopDone {
			exec.closeSignalOnce()
		}
	} else if exec.isShutdownStopped() {
		if exec.done != nil {
			<-exec.done
		}
		exec.closeSignalOnce()
	}
	signalDone = true
}

func (exec *threadedRenderExecutor) waitSyncResize(h *realAppHost, wh *realWindowHost, targetGen uint64) {
	if exec == nil || h == nil || wh == nil || exec.wakeSig == nil || exec.isAbandonedOrTimedOut() || exec.isShutdownStopped() {
		return
	}
	budget := wh.displayInterval
	if budget <= 0 {
		budget = defaultSyncResizeFallbackInterval
	}
	deadline := time.Now().Add(budget)
	exec.beginExecWait(h)
	completed := false
	defer func() {
		exec.endExecWait(h, completed)
	}()

	for !exec.isAbandonedOrTimedOut() && !exec.isShutdownStopped() {
		exec.wakeSig.Reset()
		exec.drainReceipts(h, true)
		if exec.isAbandonedOrTimedOut() || wh.lastAckedGen >= targetGen || wh.shouldAbortFrame() || h.fatalBarrier || exec.isShutdownStopped() {
			break
		}
		rem := time.Until(deadline)
		if rem <= 0 {
			break
		}
		exec.wakeSig.WaitOnUIThread(rem)
	}
	completed = true
}

func takePendingSubmissionLocked(slot *renderWindowSlot) (renderSubmission, bool) {
	if slot == nil || !slot.hasPending {
		return renderSubmission{}, false
	}
	sub := slot.pending
	slot.pending = renderSubmission{}
	slot.hasPending = false
	return sub, true
}

func (exec *threadedRenderExecutor) closeWindowAsync(wh *realWindowHost, lease *closeLease, abandon bool) {
	if exec == nil || wh == nil {
		return
	}
	var retired renderSubmission
	hadPending := false
	exec.mu.Lock()
	slot := exec.slots[wh]
	if exec.destroyAbandoned || exec.waitTimedOut {
		if slot != nil {
			slot.state = slotStateAbandoned
			slot.permitted = false
			slot.permitGen++
			slot.closeLease = nil
			retired, hadPending = takePendingSubmissionLocked(slot)
		}
		exec.mu.Unlock()
		if hadPending {
			retireSubmissionMemory(wh, retired, false, false)
		}
		return
	}
	if slot != nil {
		slot.state = slotStateClosing
		slot.closeAbandon = abandon
		slot.permitted = false
		slot.permitGen++
		slot.closeLease = lease
		retired, hadPending = takePendingSubmissionLocked(slot)
	}
	active := slot != nil && exec.isLoopActiveLocked()
	if active {
		exec.cmds = append(exec.cmds, renderCommand{
			kind:    cmdCloseWindow,
			wh:      wh,
			abandon: abandon,
		})
		exec.cond.Signal()
		exec.mu.Unlock()
		if lease != nil && lease.counted {
			exec.asyncCloses++
		}
		if hadPending {
			exec.settleReplacedSubmission(wh, retired, false, false)
		}
		return
	}
	// Either wh has no tracked slot or the render loop has left active command
	// consumption (rtIdle, rtTeardown, rtStopped with !waitTimedOut): synthesize
	// the close receipt immediately so the lease settles on UI drain.
	if slot != nil {
		exec.retireSlotPendingLocked(slot)
		slotLease := slot.takeCloseLeaseLocked()
		slot.state = slotStateClosed
		delete(exec.slots, wh)
		if slotLease != nil {
			exec.receipts = append(exec.receipts, renderReceipt{kind: receiptWindowClosed, wh: wh, closeLease: slotLease})
		}
	} else if lease != nil {
		exec.receipts = append(exec.receipts, renderReceipt{kind: receiptWindowClosed, wh: wh, closeLease: lease})
	}
	exec.mu.Unlock()
	if lease != nil && lease.counted {
		exec.asyncCloses++
	}
	if hadPending {
		exec.settleReplacedSubmission(wh, retired, false, false)
	}
	if exec.host != nil {
		exec.host.enqueueRenderReceiptWake()
	}
}

func (exec *threadedRenderExecutor) stopWindowBounded(h *realAppHost, wh *realWindowHost, timeout time.Duration, abandon bool) (stopped bool, waitPanic any) {
	if exec == nil || h == nil || wh == nil {
		return true, nil
	}
	var retired renderSubmission
	hadPending := false
	needWait := false
	exec.mu.Lock()
	slot := exec.slots[wh]
	if exec.destroyAbandoned || exec.waitTimedOut {
		if slot != nil {
			slot.state = slotStateAbandoned
			slot.permitted = false
			slot.permitGen++
			retired, hadPending = takePendingSubmissionLocked(slot)
		}
		exec.mu.Unlock()
		if hadPending {
			retireSubmissionMemory(wh, retired, false, false)
		}
		return false, nil
	}
	if slot != nil {
		slot.state = slotStateClosing
		slot.closeAbandon = abandon
		slot.permitted = false
		slot.permitGen++
		retired, hadPending = takePendingSubmissionLocked(slot)
		if exec.isLoopActiveLocked() {
			exec.cmds = append(exec.cmds, renderCommand{
				kind:    cmdCloseWindow,
				wh:      wh,
				abandon: abandon,
			})
			exec.cond.Signal()
			needWait = true
		} else {
			slot.state = slotStateClosed
			delete(exec.slots, wh)
		}
	}
	exec.mu.Unlock()

	if hadPending {
		retireSubmissionMemory(wh, retired, false, false)
	}
	deliverRetired := func() {
		if !hadPending || exec.isAbandonedOrTimedOut() || retired.presentFrame == nil || retired.presentCtrl == nil {
			return
		}
		if p := callCompletePresentRecover(retired.presentCtrl, retired.presentFrame, false); p != nil {
			waitPanic = mergePanic(waitPanic, p)
		}
	}
	if !needWait {
		if !exec.isAbandonedOrTimedOut() {
			deliverRetired()
		}
		return true, waitPanic
	}
	if exec.isAbandonedOrTimedOut() {
		return false, nil
	}
	if exec.isShutdownStopped() {
		if !exec.isAbandonedOrTimedOut() {
			deliverRetired()
		}
		return true, waitPanic
	}

	deadline := time.Now().Add(timeout)
	exec.beginExecWait(h)
	completed := false
	defer func() {
		waitPanic = mergePanic(waitPanic, recover())
		if !stopped && !exec.isAbandonedOrTimedOut() {
			exec.mu.Lock()
			timedOut := exec.waitTimedOut
			cur := exec.slots[wh]
			done := cur == nil || cur.state == slotStateClosed || exec.runState == rtStopped
			exec.mu.Unlock()
			if !timedOut && done {
				stopped = true
			} else if !timedOut {
				waitPanic = mergePanic(waitPanic, callRecover(func() {
					h.orphanThreadedExecutor(exec, "window surface close aborted")
				}))
			}
		}
		waitPanic = mergePanic(waitPanic, callRecover(func() {
			exec.endExecWait(h, completed && waitPanic == nil)
		}))
		if stopped && !exec.isAbandonedOrTimedOut() {
			deliverRetired()
		}
	}()

	for !exec.isAbandonedOrTimedOut() {
		if exec.isShutdownStopped() {
			stopped = true
			break
		}
		exec.wakeSig.Reset()
		waitPanic = mergePanic(waitPanic, callRecover(func() {
			exec.drainReceipts(h, true)
		}))
		if exec.isAbandonedOrTimedOut() {
			break
		}
		exec.mu.Lock()
		timedOut := exec.waitTimedOut
		cur := exec.slots[wh]
		done := cur == nil || cur.state == slotStateClosed || exec.runState == rtStopped
		exec.mu.Unlock()
		if timedOut {
			break
		}
		if done {
			stopped = true
			break
		}
		rem := time.Until(deadline)
		if rem <= 0 {
			waitPanic = mergePanic(waitPanic, callRecover(func() {
				h.orphanThreadedExecutor(exec, "window surface close timed out")
			}))
			break
		}
		exec.wakeSig.WaitOnUIThread(rem)
	}
	completed = true
	return stopped, waitPanic
}

func (exec *threadedRenderExecutor) resetDevice(_ *realAppHost, epoch uint64) {
	if exec == nil {
		return
	}
	exec.mu.Lock()
	exec.deviceEpoch = epoch
	if exec.runState == rtRunning && !exec.waitTimedOut {
		exec.cmds = append(exec.cmds, renderCommand{
			kind:        cmdResetDevice,
			deviceEpoch: epoch,
		})
		exec.cond.Signal()
	}
	exec.mu.Unlock()
}

func (exec *threadedRenderExecutor) removePendingShot(t *pendingScreenshot) {
	if exec == nil || t == nil {
		return
	}
	exec.mu.Lock()
	for i, cur := range exec.pendingShots {
		if cur == t {
			last := len(exec.pendingShots) - 1
			exec.pendingShots[i] = exec.pendingShots[last]
			exec.pendingShots[last] = nil
			exec.pendingShots = exec.pendingShots[:last]
			break
		}
	}
	exec.mu.Unlock()
}

func (exec *threadedRenderExecutor) renderScreenshot(
	h *realAppHost,
	wh *realWindowHost,
	sc *scene.Scene,
	pinnedSlot int,
	pinnedLease uint64,
	done func(*image.RGBA, *corebridge.AgentError),
) {
	unpinLocal := func() {
		if pinnedSlot >= 0 && pinnedLease != 0 && wh != nil && wh.win != nil {
			wh.win.pipeline.render.unpin(pinnedSlot, pinnedLease)
		}
	}
	if done == nil {
		unpinLocal()
		return
	}
	if exec == nil || h == nil || h.isStopping() || wh == nil || !wh.isOpen() || exec.destroyAbandoned {
		unpinLocal()
		done(nil, agentErrFromScreenshot(errHeadlessClosed))
		return
	}
	fonts := wh.win.pipeline.fonts
	if fonts == nil && h.app != nil {
		fonts = h.app.fonts.sys
	}
	exec.ensureStarted(fonts)

	ticket := &pendingScreenshot{
		owner:     exec,
		wh:        wh,
		sc:        sc,
		done:      done,
		sceneSlot: pinnedSlot,
		leaseID:   pinnedLease,
	}

	exec.mu.Lock()
	if exec.runState != rtRunning || exec.waitTimedOut {
		exec.mu.Unlock()
		unpinLocal()
		done(nil, agentErrFromScreenshot(errScreenshotCanceled))
		return
	}
	if len(exec.pendingShots) >= maxPendingScreenshots {
		exec.mu.Unlock()
		unpinLocal()
		done(nil, agentErrFromScreenshot(errScreenshotQueueFull))
		return
	}
	exec.pendingShots = append(exec.pendingShots, ticket)
	exec.cmds = append(exec.cmds, renderCommand{
		kind:        cmdScreenshot,
		wh:          wh,
		shot:        ticket,
		shotSlot:    pinnedSlot,
		shotLeaseID: pinnedLease,
	})
	exec.cond.Signal()
	exec.mu.Unlock()
}

func (exec *threadedRenderExecutor) cancelPendingShotsForFatal() any {
	return exec.cancelAllPendingShots(shotReleaseKeepPinned, "application shutting down")
}

func (exec *threadedRenderExecutor) cancelAllPendingShots(policy shotReleasePolicy, reason string) any {
	if exec == nil {
		return nil
	}
	var shots []*pendingScreenshot
	exec.mu.Lock()
	switch policy {
	case shotReleaseUnpin, shotReleaseAbandon:
		shots = exec.pendingShots
		exec.pendingShots = nil
		for _, t := range shots {
			if t != nil {
				t.canceled = true
			}
		}
	case shotReleaseKeepPinned:
		for _, t := range exec.pendingShots {
			if t != nil {
				t.canceled = true
			}
		}
		shots = slices.Clone(exec.pendingShots)
	}
	exec.mu.Unlock()

	cancelErr := &corebridge.AgentError{
		Code:    corebridge.AgentErrFailed,
		Message: reason,
	}
	var firstPanic any
	for _, t := range shots {
		if t == nil {
			continue
		}
		switch policy {
		case shotReleaseUnpin:
			if t.sceneSlot >= 0 && t.leaseID != 0 && t.wh != nil && t.wh.win != nil {
				t.wh.win.pipeline.render.unpin(t.sceneSlot, t.leaseID)
			}
			t.sceneSlot = -1
			t.leaseID = 0
		case shotReleaseAbandon:
			if t.sceneSlot >= 0 && t.wh != nil && t.wh.win != nil {
				t.wh.win.pipeline.render.markSlotAbandoned(t.sceneSlot)
				if t.wh.win.pipeline.render.abandonedLimitReached() {
					t.wh.handleAbandonedLimitReached()
				}
			}
			t.sceneSlot = -1
			t.leaseID = 0
		case shotReleaseKeepPinned:
		}
		firstPanic = mergePanic(firstPanic, callRecover(func() {
			t.deliver(nil, cancelErr)
		}))
	}
	return firstPanic
}

func (exec *threadedRenderExecutor) drainReceipts(h *realAppHost, inSyncWait bool) {
	if exec == nil || h == nil {
		return
	}
	exec.mu.Lock()
	if len(exec.receipts) > 0 {
		exec.drainBuf = append(exec.drainBuf[:0], exec.receipts...)
		clear(exec.receipts)
		exec.receipts = exec.receipts[:0]
	}
	exec.mu.Unlock()

	if len(exec.drainBuf) > 0 {
		batch := exec.drainBuf
		exec.drainBuf = nil
		defer func() {
			clear(batch)
			exec.drainBuf = batch[:0]
		}()
		_ = h.drainReceiptBatchPhaseA(batch, exec, false)
	}
	if !inSyncWait {
		h.drainPendingEffects()
	}
}

func (exec *threadedRenderExecutor) drainTerminalPhaseA(h *realAppHost) any {
	if exec == nil || h == nil {
		return nil
	}
	exec.mu.Lock()
	var batch []renderReceipt
	if len(exec.receipts) > 0 {
		batch = exec.receipts
		exec.receipts = nil
	}
	exec.mu.Unlock()
	if len(batch) == 0 {
		return nil
	}
	defer clear(batch)
	return h.drainReceiptBatchPhaseA(batch, exec, true)
}

func (exec *threadedRenderExecutor) finalizeStopped(h *realAppHost, cancelReason string) any {
	firstPanic := exec.drainTerminalPhaseA(h)
	firstPanic = mergePanic(firstPanic, exec.cancelAllPendingShots(shotReleaseUnpin, cancelReason))
	if exec.uiWaitDepth == 0 {
		firstPanic = mergePanic(firstPanic, callRecover(exec.closeSignalOnce))
	} else {
		firstPanic = mergePanic(firstPanic, callRecover(exec.signalWake))
	}
	return firstPanic
}

func (exec *threadedRenderExecutor) shutdown(h *realAppHost, timeout time.Duration) bool {
	stopped, waitPanic := exec.shutdownBounded(h, timeout)
	if waitPanic != nil {
		panic(waitPanic)
	}
	return stopped
}

func (exec *threadedRenderExecutor) shutdownBounded(h *realAppHost, timeout time.Duration) (stoppedOK bool, waitPanic any) {
	if exec == nil {
		return true, nil
	}
	if exec.destroyAbandoned {
		return false, nil
	}
	exec.mu.Lock()
	if exec.waitTimedOut {
		exec.mu.Unlock()
		return false, nil
	}
	switch exec.runState {
	case rtIdle:
		exec.runState = rtStopped
		exec.mu.Unlock()
		return true, nil
	case rtStopped:
		done := exec.done
		exec.mu.Unlock()
		if done != nil {
			<-done
		}
		return true, nil
	case rtRunning:
		exec.runState = rtStopping
		exec.cond.Broadcast()
	case rtStopping, rtTeardown:
		exec.cond.Broadcast()
	}
	done := exec.done
	exec.mu.Unlock()

	exec.beginExecWait(h)
	completed := false
	defer func() {
		waitPanic = mergePanic(waitPanic, recover())
		if !stoppedOK && !exec.isAbandonedOrTimedOut() {
			exec.mu.Lock()
			timedOut := exec.waitTimedOut
			stopped := exec.runState == rtStopped
			exec.mu.Unlock()
			if !timedOut && stopped {
				if done != nil {
					<-done
				}
				stoppedOK = true
			}
		}
		waitPanic = mergePanic(waitPanic, callRecover(func() {
			exec.endExecWait(h, completed && waitPanic == nil)
		}))
	}()
	deadline := time.Now().Add(timeout)
	for !exec.isAbandonedOrTimedOut() {
		if exec.wakeSig != nil {
			exec.wakeSig.Reset()
		}
		exec.mu.Lock()
		timedOut := exec.waitTimedOut
		stopped := exec.runState == rtStopped
		exec.mu.Unlock()
		if timedOut || exec.destroyAbandoned {
			break
		}
		if stopped {
			if done != nil {
				<-done
			}
			stoppedOK = true
			break
		}
		rem := time.Until(deadline)
		if rem <= 0 {
			break
		}
		if exec.wakeSig != nil {
			exec.wakeSig.WaitOnUIThread(rem)
		}
	}
	completed = true
	return stoppedOK, waitPanic
}

// ---------------------------------------------------------------------------
// Render thread goroutine (OS-locked; owns gpuBackend, surfaces, rasterizer)
// ---------------------------------------------------------------------------

func (exec *threadedRenderExecutor) loop() {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	defer func() {
		if exec.gpu != nil {
			g := exec.gpu
			exec.gpu = nil
			g.close()
		}
		if exec.raster != nil {
			r := exec.raster
			exec.raster = nil
			r.Close()
		}
		exec.watchdog.stop()

		exec.mu.Lock()
		timedOut := exec.waitTimedOut
		exec.runState = rtStopped
		exec.cond.Broadcast()
		exec.mu.Unlock()

		_ = callRecover(exec.signalWake)
		if !timedOut && exec.host != nil {
			_ = callRecover(exec.host.enqueueRenderReceiptWake)
		}
		close(exec.done)

		exec.mu.Lock()
		exec.signalLoopDone = true
		abandoned := exec.uiWaitAbandoned
		exec.mu.Unlock()
		if abandoned {
			_ = callRecover(exec.closeSignalOnce)
		}
	}()

	for {
		cmd, hasCmd, chosen, sub, notifyFreed, stopping, timedOut := exec.nextWorkLocked()
		if timedOut {
			return
		}
		if hasCmd {
			exec.executeCommand(cmd)
			continue
		}
		if chosen != nil {
			if notifyFreed {
				exec.notifyUIAfterReceipt()
			}
			exec.executeFrame(chosen, sub)
			continue
		}
		if stopping {
			exec.drainStopTeardown()
			return
		}
	}
}

func (exec *threadedRenderExecutor) nextWorkLocked() (
	cmd renderCommand,
	hasCmd bool,
	chosen *renderWindowSlot,
	sub renderSubmission,
	notifyFreed bool,
	stopping bool,
	timedOut bool,
) {
	exec.mu.Lock()
	defer exec.mu.Unlock()

	for {
		if exec.waitTimedOut {
			return renderCommand{}, false, nil, renderSubmission{}, false, false, true
		}
		if exec.runState == rtStopping {
			return renderCommand{}, false, nil, renderSubmission{}, false, true, false
		}
		if len(exec.cmds) > 0 {
			cmd = exec.cmds[0]
			copy(exec.cmds, exec.cmds[1:])
			exec.cmds[len(exec.cmds)-1] = renderCommand{}
			exec.cmds = exec.cmds[:len(exec.cmds)-1]
			return cmd, true, nil, renderSubmission{}, false, false, false
		}
		chosen = exec.pickCandidateLocked()
		if chosen != nil {
			sub, notifyFreed = exec.claimCandidateLocked(chosen)
			return renderCommand{}, false, chosen, sub, notifyFreed, false, false
		}
		// Render thread is truly idle before parking on cond.Wait: disarm the
		// watchdog timer so idle windows incur zero background timer wakeups.
		exec.watchdog.disarmIfIdle()
		exec.cond.Wait()
	}
}

func (exec *threadedRenderExecutor) pickCandidateLocked() *renderWindowSlot {
	var best *renderWindowSlot
	for _, s := range exec.slots {
		if s == nil || s.state != slotStateLive || !s.hasPending {
			continue
		}
		if best == nil || betterRenderCandidate(s, best) {
			best = s
		}
	}
	return best
}

func betterRenderCandidate(a, b *renderWindowSlot) bool {
	if a.pending.syncResize != b.pending.syncResize {
		return a.pending.syncResize
	}
	aStarved := a.skippedRounds >= 2
	bStarved := b.skippedRounds >= 2
	if aStarved != bStarved {
		return aStarved
	}
	if aStarved && a.skippedRounds != b.skippedRounds {
		return a.skippedRounds > b.skippedRounds
	}
	aHasTarget := !a.pending.target.IsZero()
	bHasTarget := !b.pending.target.IsZero()
	if aHasTarget != bHasTarget {
		return aHasTarget
	}
	if aHasTarget && !a.pending.target.Equal(b.pending.target) {
		return a.pending.target.Before(b.pending.target)
	}
	return a.rrOrder < b.rrOrder
}

func (exec *threadedRenderExecutor) claimCandidateLocked(chosen *renderWindowSlot) (renderSubmission, bool) {
	for _, s := range exec.slots {
		if s != nil && s != chosen && s.state == slotStateLive && s.hasPending {
			s.skippedRounds++
		}
	}
	chosen.skippedRounds = 0
	exec.rrSeq++
	chosen.rrOrder = exec.rrSeq

	sub := chosen.pending
	chosen.pending = renderSubmission{}
	chosen.hasPending = false
	chosen.inFlight = true
	chosen.inFlightSub = sub

	notifyFreed := false
	if chosen.wantSlotFreed {
		chosen.wantSlotFreed = false
		exec.receipts = append(exec.receipts, renderReceipt{
			kind:        receiptSlotFreed,
			wh:          chosen.wh,
			surfaceGen:  sub.surfaceGen,
			deviceEpoch: sub.deviceEpoch,
		})
		notifyFreed = true
	}
	return sub, notifyFreed
}

func (exec *threadedRenderExecutor) retireSlotPendingLocked(slot *renderWindowSlot) {
	if slot == nil || !slot.hasPending {
		return
	}
	p := slot.pending
	slot.pending = renderSubmission{}
	slot.hasPending = false
	exec.receipts = append(exec.receipts, renderReceipt{
		kind:         receiptFramePresented,
		wh:           slot.wh,
		submitGen:    p.submitGen,
		frameID:      p.frameID,
		frameGen:     p.frameGen,
		surfaceGen:   p.surfaceGen,
		deviceEpoch:  p.deviceEpoch,
		sceneSlot:    p.sceneSlot,
		leaseID:      p.leaseID,
		presentCtrl:  p.presentCtrl,
		presentFrame: p.presentFrame,
		presented:    false,
		err:          gpu.ErrRevoked,
	})
}

func (exec *threadedRenderExecutor) slotFrameValid(slot *renderWindowSlot) bool {
	exec.mu.Lock()
	defer exec.mu.Unlock()
	if exec.waitTimedOut || exec.runState != rtRunning {
		return false
	}
	if slot.state != slotStateLive || !slot.permitted || !slot.inFlight {
		return false
	}
	sub := slot.inFlightSub
	if sub.permitGen != slot.permitGen || sub.surfaceGen != slot.surfaceGen || sub.deviceEpoch != exec.deviceEpoch {
		return false
	}
	if slot.hasExpectedSize && (sub.physW != slot.expectedW || sub.physH != slot.expectedH) {
		return false
	}
	return true
}

func (exec *threadedRenderExecutor) ensureBackend() error {
	if exec.gpu != nil {
		return nil
	}
	be, err := exec.openGPU()
	if err != nil {
		return err
	}
	exec.gpu = be
	exec.needsNativeScope = false
	if wb, ok := be.(watchBackend); ok {
		wb.setRenderWatch(&exec.watchdog.watch)
	}
	if db, ok := be.(diagnosticsBackend); ok {
		info := db.adapterInfo()
		exec.watchdog.setBackendMeta(formatAdapterDriver(info), db.presentMode())
		if _, isNativeCtx := be.(*gpuContextBackend); isNativeCtx && info.Name != "webgputest" {
			exec.needsNativeScope = true
		}
	}
	return nil
}

func (exec *threadedRenderExecutor) logBackendStatusOnError(err error) {
	if err == nil || exec.gpu == nil {
		return
	}
	sb, ok := exec.gpu.(statusBackend)
	if !ok {
		return
	}
	if sb.deviceError() != nil || sb.abandonedOverflow() || sb.abandonedExhausted() {
		slog.Debug("core: render backend status after error",
			"device_error", sb.deviceError(),
			"abandoned_surfaces", sb.abandonedSurfaces(),
			"abandoned_overflow", sb.abandonedOverflow(),
			"abandoned_exhausted", sb.abandonedExhausted(),
		)
	}
}

func (exec *threadedRenderExecutor) executeCommand(cmd renderCommand) {
	switch cmd.kind {
	case cmdCreateSurface:
		exec.handleCreateSurfaceCmd(cmd)
	case cmdCloseWindow:
		exec.handleCloseWindowCmd(cmd)
	case cmdResetDevice:
		exec.handleResetDeviceCmd(cmd)
	case cmdScreenshot:
		exec.handleScreenshotCmd(cmd)
	}
}

func (exec *threadedRenderExecutor) handleCreateSurfaceCmd(cmd renderCommand) {
	exec.mu.Lock()
	if exec.waitTimedOut {
		exec.mu.Unlock()
		return
	}
	slot := exec.slots[cmd.wh]
	if slot == nil || slot.state == slotStateAbandoned {
		exec.mu.Unlock()
		return
	}
	if slot.state == slotStateClosing {
		exec.finalizeClosingSlotLocked(slot)
		exec.mu.Unlock()
		exec.notifyUIAfterReceipt()
		return
	}
	if slot.surfaceGen != cmd.surfaceGen || cmd.deviceEpoch != exec.deviceEpoch {
		exec.mu.Unlock()
		return
	}
	exec.mu.Unlock()

	var surf renderSurface
	var err error
	withRenderThreadAutoreleasePool(func() {
		err = exec.ensureBackend()
		if err != nil {
			return
		}
		surf, err = exec.gpu.newSurface(cmd.target)
		if err != nil {
			return
		}
		if _, ok := surf.(validatingSurface); !ok {
			err = errSurfaceMissingValidator
		}
	})

	if err != nil {
		exec.logBackendStatusOnError(err)
	}
	exec.commitCreateSurfaceResult(cmd, surf, err)
}

func (exec *threadedRenderExecutor) finalizeClosingSlotLocked(slot *renderWindowSlot) {
	exec.retireSlotPendingLocked(slot)
	lease := slot.takeCloseLeaseLocked()
	slot.state = slotStateClosed
	delete(exec.slots, slot.wh)
	exec.receipts = append(exec.receipts, renderReceipt{
		kind:       receiptWindowClosed,
		wh:         slot.wh,
		closeLease: lease,
	})
}

func destroySurfaceOutsideLock(surf renderSurface, abandon bool) {
	if surf == nil {
		return
	}
	withRenderThreadAutoreleasePool(func() {
		if abandon {
			surf.Abandon()
		} else {
			surf.Close()
		}
	})
}

func (exec *threadedRenderExecutor) slotAbandonedLocked(slot *renderWindowSlot) bool {
	return exec.waitTimedOut || slot == nil || slot.state == slotStateAbandoned
}

func (exec *threadedRenderExecutor) commitCreateSurfaceResult(cmd renderCommand, surf renderSurface, err error) {
	exec.mu.Lock()
	slot := exec.slots[cmd.wh]
	if exec.slotAbandonedLocked(slot) {
		exec.mu.Unlock()
		destroySurfaceOutsideLock(surf, true)
		return
	}
	if slot.state == slotStateClosing {
		abandon := slot.closeAbandon
		if surf != nil {
			exec.mu.Unlock()
			destroySurfaceOutsideLock(surf, abandon)
			exec.mu.Lock()
			if exec.waitTimedOut {
				exec.mu.Unlock()
				return
			}
			slot = exec.slots[cmd.wh]
		}
		if slot != nil && slot.state == slotStateClosing {
			exec.finalizeClosingSlotLocked(slot)
			exec.mu.Unlock()
			exec.notifyUIAfterReceipt()
			return
		}
		exec.mu.Unlock()
		return
	}
	if err != nil {
		if surf != nil {
			exec.mu.Unlock()
			destroySurfaceOutsideLock(surf, false)
			exec.mu.Lock()
			slot = exec.slots[cmd.wh]
			if exec.slotAbandonedLocked(slot) {
				exec.mu.Unlock()
				return
			}
			if slot.state == slotStateClosing {
				exec.finalizeClosingSlotLocked(slot)
				exec.mu.Unlock()
				exec.notifyUIAfterReceipt()
				return
			}
		}
		exec.retireSlotPendingLocked(slot)
		delete(exec.slots, cmd.wh)
		exec.receipts = append(exec.receipts, renderReceipt{
			kind:        receiptSurfaceCreateFailed,
			wh:          cmd.wh,
			surfaceGen:  cmd.surfaceGen,
			deviceEpoch: cmd.deviceEpoch,
			err:         err,
		})
		exec.mu.Unlock()
		exec.notifyUIAfterReceipt()
		return
	}
	slot.surf = surf
	slot.state = slotStateLive
	exec.receipts = append(exec.receipts, renderReceipt{
		kind:        receiptSurfaceReady,
		wh:          cmd.wh,
		surfaceGen:  cmd.surfaceGen,
		deviceEpoch: cmd.deviceEpoch,
	})
	exec.mu.Unlock()
	exec.notifyUIAfterReceipt()
}

func (exec *threadedRenderExecutor) handleCloseWindowCmd(cmd renderCommand) {
	exec.mu.Lock()
	if exec.waitTimedOut {
		exec.mu.Unlock()
		return
	}
	slot := exec.slots[cmd.wh]
	if slot == nil || slot.state == slotStateAbandoned {
		exec.mu.Unlock()
		return
	}
	surf := slot.surf
	slot.surf = nil
	abandon := slot.closeAbandon || cmd.abandon
	exec.mu.Unlock()

	destroySurfaceOutsideLock(surf, abandon)

	exec.mu.Lock()
	if exec.waitTimedOut {
		exec.mu.Unlock()
		return
	}
	if cur := exec.slots[cmd.wh]; cur != nil && cur.state != slotStateAbandoned {
		exec.finalizeClosingSlotLocked(cur)
	}
	exec.mu.Unlock()
	exec.notifyUIAfterReceipt()
}

func (s *renderWindowSlot) isStaleForDeviceEpoch(epoch uint64) bool {
	return s != nil && s.deviceEpoch < epoch && s.state != slotStateAbandoned
}

func (exec *threadedRenderExecutor) handleResetDeviceCmd(cmd renderCommand) {
	type staleSurfaceClose struct {
		surf    renderSurface
		abandon bool
	}
	var staleSurfs []staleSurfaceClose
	var staleWins []*realWindowHost
	exec.mu.Lock()
	if exec.waitTimedOut {
		exec.mu.Unlock()
		return
	}
	for _, slot := range exec.slots {
		if slot.isStaleForDeviceEpoch(cmd.deviceEpoch) && slot.state == slotStateLive {
			// cmdResetDevice is only legal at zero-window settle; never destroy
			// surfaces or the shared GPU device underneath a live window slot.
			exec.mu.Unlock()
			return
		}
	}
	for wh, slot := range exec.slots {
		if !slot.isStaleForDeviceEpoch(cmd.deviceEpoch) {
			continue
		}
		slot.permitted = false
		slot.permitGen++
		staleWins = append(staleWins, wh)
		if slot.surf != nil {
			staleSurfs = append(staleSurfs, staleSurfaceClose{
				surf:    slot.surf,
				abandon: slot.state == slotStateClosing && slot.closeAbandon,
			})
			slot.surf = nil
		}
	}
	exec.mu.Unlock()

	defer func() {
		retired := false
		wokeClosing := false
		exec.mu.Lock()
		timedOut := exec.waitTimedOut
		if !timedOut {
			for _, wh := range staleWins {
				slot := exec.slots[wh]
				if !slot.isStaleForDeviceEpoch(cmd.deviceEpoch) {
					continue
				}
				if slot.state == slotStateClosing {
					wokeClosing = true
				}
				if slot.hasPending {
					exec.retireSlotPendingLocked(slot)
					retired = true
				}
				if lease := slot.takeCloseLeaseLocked(); lease != nil {
					exec.receipts = append(exec.receipts, renderReceipt{
						kind:       receiptWindowClosed,
						wh:         wh,
						closeLease: lease,
					})
					retired = true
				}
				slot.state = slotStateClosed
				delete(exec.slots, wh)
			}
		}
		exec.mu.Unlock()
		if !timedOut {
			if retired {
				exec.notifyUIAfterReceipt()
			} else if wokeClosing {
				exec.signalWake()
			}
		}
	}()

	for _, s := range staleSurfs {
		abandon := s.abandon
		if !abandon {
			exec.mu.Lock()
			abandon = exec.waitTimedOut
			exec.mu.Unlock()
		}
		destroySurfaceOutsideLock(s.surf, abandon)
	}
	if exec.gpu != nil {
		g := exec.gpu
		exec.gpu = nil
		exec.needsNativeScope = false
		g.close()
	}
}

func (exec *threadedRenderExecutor) handleScreenshotCmd(cmd renderCommand) {
	exec.mu.Lock()
	timedOut := exec.waitTimedOut
	canceled := timedOut || cmd.shot == nil || cmd.shot.canceled
	exec.mu.Unlock()
	if timedOut {
		return
	}
	if canceled {
		exec.mu.Lock()
		if !exec.waitTimedOut {
			exec.receipts = append(exec.receipts, renderReceipt{
				kind:         receiptScreenshotDone,
				wh:           cmd.wh,
				sceneSlot:    cmd.shotSlot,
				leaseID:      cmd.shotLeaseID,
				shot:         cmd.shot,
				shotCanceled: true,
			})
		}
		timedOut = exec.waitTimedOut
		exec.mu.Unlock()
		if !timedOut {
			exec.notifyUIAfterReceipt()
		}
		return
	}

	var img *image.RGBA
	var err error
	withRenderThreadAutoreleasePool(func() {
		err = exec.ensureBackend()
		if err != nil {
			return
		}
		sb, ok := exec.gpu.(screenshotBackend)
		if !ok {
			err = errNoScreenshotRenderer
			return
		}
		img, err = sb.renderImage(cmd.shot.sc, exec.raster)
	})

	exec.mu.Lock()
	if exec.waitTimedOut {
		exec.mu.Unlock()
		return
	}
	shotCanceled := cmd.shot.canceled
	exec.receipts = append(exec.receipts, renderReceipt{
		kind:         receiptScreenshotDone,
		wh:           cmd.wh,
		sceneSlot:    cmd.shotSlot,
		leaseID:      cmd.shotLeaseID,
		shot:         cmd.shot,
		shotImg:      img,
		shotErr:      err,
		shotCanceled: shotCanceled,
	})
	exec.mu.Unlock()
	exec.notifyUIAfterReceipt()
}

func (exec *threadedRenderExecutor) executeFrame(chosen *renderWindowSlot, sub renderSubmission) {
	exec.mu.Lock()
	surf := chosen.surf
	var winID uint64
	if chosen.wh != nil && chosen.wh.win != nil {
		winID = chosen.wh.win.id
	}
	exec.mu.Unlock()

	exec.watchdog.markBusy(winID)
	var cfgErr error
	var renderErr error
	var presented bool
	var acquireStalled bool
	var recMetrics renderMetricsReceipt
	if exec.needsNativeScope {
		withRenderThreadAutoreleasePool(func() {
			presented, acquireStalled, recMetrics, cfgErr, renderErr = exec.executeFrameBody(chosen, surf, sub)
		})
	} else {
		presented, acquireStalled, recMetrics, cfgErr, renderErr = exec.executeFrameBody(chosen, surf, sub)
	}
	exec.watchdog.markIdle()

	recErr := renderErr
	fromCfg := false
	if cfgErr != nil {
		recErr = cfgErr
		fromCfg = true
	}
	exec.logBackendStatusOnError(recErr)

	exec.mu.Lock()
	chosen.inFlight = false
	chosen.inFlightSub = renderSubmission{}
	if exec.waitTimedOut {
		exec.mu.Unlock()
		return
	}
	exec.receipts = append(exec.receipts, renderReceipt{
		kind:           receiptFramePresented,
		wh:             chosen.wh,
		submitGen:      sub.submitGen,
		frameID:        sub.frameID,
		frameGen:       sub.frameGen,
		metrics:        recMetrics,
		surfaceGen:     sub.surfaceGen,
		deviceEpoch:    sub.deviceEpoch,
		sceneSlot:      sub.sceneSlot,
		leaseID:        sub.leaseID,
		presentCtrl:    sub.presentCtrl,
		presentFrame:   sub.presentFrame,
		presented:      presented,
		acquireStalled: acquireStalled,
		fromConfigure:  fromCfg,
		err:            recErr,
	})
	exec.mu.Unlock()
	exec.notifyUIAfterReceipt()
}

func (exec *threadedRenderExecutor) executeFrameBody(
	chosen *renderWindowSlot,
	surf renderSurface,
	sub renderSubmission,
) (presented, acquireStalled bool, recMetrics renderMetricsReceipt, cfgErr, renderErr error) {
	if surf == nil || !chosen.frameValidFn() {
		return false, false, renderMetricsReceipt{}, nil, gpu.ErrRevoked
	}
	vs, _ := surf.(validatingSurface)
	as, _ := surf.(acquireStallSurface)
	needCfg := sub.needConfig || !chosen.configured || chosen.configuredW != sub.physW || chosen.configuredH != sub.physH
	if needCfg {
		if vs != nil {
			vs.SetNextValidator(chosen.frameValidFn)
		}
		if exec.needsNativeScope {
			cfgErr = withRenderConfigureTransaction(func() error {
				return surf.Configure(sub.physW, sub.physH)
			})
		} else {
			cfgErr = surf.Configure(sub.physW, sub.physH)
		}
		if vs != nil {
			vs.SetNextValidator(nil)
		}
		if cfgErr != nil {
			return false, false, renderMetricsReceipt{}, cfgErr, nil
		}
		chosen.configured = true
		chosen.configuredW = sub.physW
		chosen.configuredH = sub.physH
	}
	if !chosen.frameValidFn() {
		return false, false, renderMetricsReceipt{}, nil, gpu.ErrRevoked
	}
	frameID := sub.frameID
	if frameID == 0 {
		frameID = sub.submitGen
	}
	surf.SetNextPresentation(sub.presentFrame)
	surf.SetNextFrame(frameID)
	if as != nil && sub.acquireStallThreshold > 0 {
		as.SetAcquireStallThreshold(sub.acquireStallThreshold)
	}
	if vs != nil {
		vs.SetNextValidator(chosen.frameValidFn)
	}
	recMetrics, renderErr = renderSurfaceFrame(surf, sub.sc, exec.raster, sub.metrics)
	if vs != nil {
		vs.SetNextValidator(nil)
	}
	if exec.needsNativeScope {
		flushRenderPendingTransaction()
	}
	if renderErr == nil {
		presented = true
		idleProbeRecordWSIPresent()
		if as != nil {
			acquireStalled = as.AcquireStalled()
		}
	}
	return presented, acquireStalled, recMetrics, nil, renderErr
}

type stopTeardownAction uint8

const (
	stopTeardownDone stopTeardownAction = iota
	stopTeardownWakeOnly
	stopTeardownCloseCmd
	stopTeardownDestroySlot
)

func (exec *threadedRenderExecutor) drainStopTeardown() {
	for {
		action, cmd, slot, surf, abandon := exec.nextStopTeardownStep()
		switch action {
		case stopTeardownDone:
			return
		case stopTeardownWakeOnly:
			exec.signalWake()
		case stopTeardownCloseCmd:
			exec.handleCloseWindowCmd(cmd)
		case stopTeardownDestroySlot:
			exec.finishStopSlotTeardown(slot, surf, abandon)
		}
	}
}

func (exec *threadedRenderExecutor) nextStopTeardownStep() (
	action stopTeardownAction,
	cmd renderCommand,
	slot *renderWindowSlot,
	surf renderSurface,
	abandon bool,
) {
	exec.mu.Lock()
	defer exec.mu.Unlock()

	if exec.waitTimedOut {
		return stopTeardownDone, renderCommand{}, nil, nil, false
	}
	for len(exec.cmds) > 0 {
		cmd = exec.cmds[0]
		copy(exec.cmds, exec.cmds[1:])
		exec.cmds[len(exec.cmds)-1] = renderCommand{}
		exec.cmds = exec.cmds[:len(exec.cmds)-1]
		switch cmd.kind {
		case cmdCloseWindow:
			return stopTeardownCloseCmd, cmd, nil, nil, false
		case cmdCreateSurface:
			exec.retireCreateSurfaceOnStopLocked(cmd.wh)
			return stopTeardownWakeOnly, renderCommand{}, nil, nil, false
		case cmdResetDevice, cmdScreenshot:
			continue
		}
	}
	for _, s := range exec.slots {
		if s != nil {
			slot = s
			break
		}
	}
	if slot == nil {
		// Seal command admission under the same L3 critical section where both
		// cmds and slots are empty so closeWindowAsync never enqueues into a
		// loop that is already exiting to GPU/raster teardown.
		exec.runState = rtTeardown
		return stopTeardownDone, renderCommand{}, nil, nil, false
	}
	exec.retireSlotPendingLocked(slot)
	surf = slot.surf
	slot.surf = nil
	abandon = slot.state == slotStateClosing && slot.closeAbandon
	return stopTeardownDestroySlot, renderCommand{}, slot, surf, abandon
}

func (exec *threadedRenderExecutor) retireCreateSurfaceOnStopLocked(wh *realWindowHost) {
	slot := exec.slots[wh]
	if slot == nil {
		return
	}
	if slot.state == slotStateClosing {
		exec.finalizeClosingSlotLocked(slot)
		return
	}
	exec.retireSlotPendingLocked(slot)
	delete(exec.slots, wh)
}

func (exec *threadedRenderExecutor) finishStopSlotTeardown(slot *renderWindowSlot, surf renderSurface, abandon bool) {
	destroySurfaceOutsideLock(surf, abandon)

	exec.mu.Lock()
	if exec.waitTimedOut {
		exec.mu.Unlock()
		return
	}
	if cur := exec.slots[slot.wh]; cur != nil {
		exec.retireSlotPendingLocked(cur)
		lease := cur.takeCloseLeaseLocked()
		cur.state = slotStateClosed
		delete(exec.slots, slot.wh)
		if lease != nil {
			exec.receipts = append(exec.receipts, renderReceipt{
				kind:       receiptWindowClosed,
				wh:         slot.wh,
				closeLease: lease,
			})
		}
	}
	exec.mu.Unlock()
	exec.signalWake()
}
