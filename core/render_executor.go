package core

import (
	"errors"
	"image"
	"sync"
	"sync/atomic"
	"time"

	"github.com/linuxsong/ambi/internal/corebridge"
	"github.com/linuxsong/ambi/internal/gpu"
	"github.com/linuxsong/ambi/internal/gpu/webgpu"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/scene"
)

var (
	errWindowScenePoolExhausted = errors.New("core: window scene pool exhausted by abandoned render slots")
	errSurfaceMissingValidator  = errors.New("core: render surface does not implement frame validation")
	errScreenshotCanceled       = errors.New("core: screenshot canceled")
	errScreenshotQueueFull      = errors.New("core: too many concurrent screenshot requests")
)

type renderExecMode uint8

const (
	renderExecAuto renderExecMode = iota
	renderExecInline
	renderExecThreaded
)

type realSurfaceState uint8

const (
	realSurfaceNone realSurfaceState = iota
	realSurfaceOpening
	realSurfaceReady
	realSurfaceOrphaned
)

type receiptKind uint8

const (
	receiptSurfaceReady receiptKind = iota
	receiptSurfaceCreateFailed
	receiptFramePresented
	receiptSlotFreed
	receiptWindowClosed
	receiptScreenshotDone
)

type effectKind uint8

const (
	effectSurfaceCreateFailed effectKind = iota
	effectFatalGPUError
	effectWindowError
	effectWindowWake
	effectWindowVisual
	effectScreenshotDone
	effectIdleProbeFirstPresent
)

type shotReleasePolicy uint8

const (
	shotReleaseUnpin shotReleasePolicy = iota
	shotReleaseAbandon
	shotReleaseKeepPinned
)

// Package-private optional sub-interfaces keeping renderSurface and gpuBackend minimal.
type validatingSurface interface {
	SetNextValidator(fn func() bool)
}

type acquireStallSurface interface {
	SetAcquireStallThreshold(threshold time.Duration)
	AcquireStalled() bool
}

type screenshotBackend interface {
	renderImage(sc *scene.Scene, raster scene.GlyphRasterizer) (*image.RGBA, error)
}

type watchBackend interface {
	setRenderWatch(w *gpu.RenderWatch)
}

type diagnosticsBackend interface {
	adapterInfo() webgpu.AdapterInfo
	presentMode() string
}

type statusBackend interface {
	deviceError() error
	abandonedSurfaces() int
	abandonedOverflow() bool
	abandonedExhausted() bool
}

// closeLease is the single-owner handle for an asynchronous window destroy hold.
// UI allocates it once when HoldDestroy returns non-nil and hands it uniquely to
// either a live slot or a slotless close command. Step A1/A2 settles it at most
// once via settled.CompareAndSwap(false, true).
type closeLease struct {
	hold    func()
	counted bool
	settled atomic.Bool
}

func (l *closeLease) settle(exec *threadedRenderExecutor) func() {
	if l == nil || !l.settled.CompareAndSwap(false, true) {
		return nil
	}
	if l.counted && exec != nil {
		exec.onAsyncCloseReleased()
	}
	if exec != nil && exec.isDestroyAbandoned() {
		return nil
	}
	return l.hold
}

type screenshotTicketOwner interface {
	removePendingShot(t *pendingScreenshot)
}

// pendingScreenshot tracks one in-flight async screenshot request with strict
// thread ownership separation:
//   - owner, wh, sc, done: immutable after creation.
//   - sceneSlot, leaseID: UI-thread exclusive (never touched by render thread).
//   - canceled: protected by L3 (exec.mu).
//   - doneOnce: guarantees exact-once callback delivery.
type pendingScreenshot struct {
	owner screenshotTicketOwner
	wh    *realWindowHost
	sc    *scene.Scene
	done  func(*image.RGBA, *corebridge.AgentError)

	sceneSlot int
	leaseID   uint64

	canceled bool

	doneOnce sync.Once
}

func (t *pendingScreenshot) deliver(img *image.RGBA, err *corebridge.AgentError) {
	if t == nil || t.done == nil {
		return
	}
	t.doneOnce.Do(func() {
		t.done(img, err)
	})
}

type renderReceipt struct {
	kind           receiptKind
	wh             *realWindowHost
	submitGen      uint64
	frameID        uint64
	frameGen       uint64
	metrics        renderMetricsReceipt
	surfaceGen     uint64
	deviceEpoch    uint64
	sceneSlot      int
	leaseID        uint64
	presentCtrl    platform.PresentationController
	presentFrame   platform.PresentationFrame
	presented      bool
	acquireStalled bool
	fromConfigure  bool
	err            error
	closeLease     *closeLease
	shot           *pendingScreenshot
	shotImg        *image.RGBA
	shotErr        error
	shotCanceled   bool
}

type renderEffect struct {
	kind           effectKind
	visualKind     receiptKind
	wh             *realWindowHost
	submitGen      uint64
	surfaceGen     uint64
	deviceEpoch    uint64
	acquireStalled bool
	hasBarrier     bool
	err            error
	ticket         *pendingScreenshot
	shotImg        *image.RGBA
	shotErr        error
}

type platCallbackItem struct {
	pc             platform.PresentationController
	presentFrame   platform.PresentationFrame
	presented      bool
	offThreadOwner platform.OffThreadSurfaceOwner
	releaseDestroy func()
}

type renderExecutor interface {
	isThreadedActive() bool
	pendingAsyncCloses() int
	isDestroyAbandoned() bool
	isShutdownStopped() bool
	hasFrameActive(wh *realWindowHost) bool
	tryEnterAnimBackpressure(wh *realWindowHost) bool
	submitFrame(h *realAppHost, wh *realWindowHost, sc *scene.Scene, info platform.FrameInfo)
	promoteSyncResize(h *realAppHost, wh *realWindowHost)
	updateWindowSize(wh *realWindowHost, w, h int)
	revokeWindow(wh *realWindowHost)
	permitWindow(wh *realWindowHost)
	resetDevice(h *realAppHost, epoch uint64)
	renderScreenshot(h *realAppHost, wh *realWindowHost, sc *scene.Scene, pinnedSlot int, pinnedLease uint64, done func(*image.RGBA, *corebridge.AgentError))
	drainReceipts(h *realAppHost, inSyncWait bool)
	cancelPendingShotsForFatal() any
	shutdown(h *realAppHost, timeout time.Duration) bool
}

// renderExecutorHandle is a zero-value-safe wrapper around renderExecutor.
// Zero-value realAppHost structs delegate cleanly to inlineRenderExecutor.
type renderExecutorHandle struct {
	impl renderExecutor
}

func (eh renderExecutorHandle) get() renderExecutor {
	if eh.impl == nil {
		return inlineRenderExecutor{}
	}
	return eh.impl
}

func (eh renderExecutorHandle) configureAndPresent(wh *realWindowHost, sc *scene.Scene, raster scene.GlyphRasterizer) {
	inlineRenderExecutor{}.configureAndPresent(wh, sc, raster)
}

type inlineRenderExecutor struct{}

var _ renderExecutor = inlineRenderExecutor{}

func (inlineRenderExecutor) isThreadedActive() bool                          { return false }
func (inlineRenderExecutor) pendingAsyncCloses() int                         { return 0 }
func (inlineRenderExecutor) isDestroyAbandoned() bool                        { return false }
func (inlineRenderExecutor) isShutdownStopped() bool                         { return true }
func (inlineRenderExecutor) hasFrameActive(*realWindowHost) bool             { return false }
func (inlineRenderExecutor) tryEnterAnimBackpressure(*realWindowHost) bool   { return false }
func (inlineRenderExecutor) promoteSyncResize(*realAppHost, *realWindowHost) {}
func (inlineRenderExecutor) updateWindowSize(*realWindowHost, int, int)      {}
func (inlineRenderExecutor) revokeWindow(*realWindowHost)                    {}
func (inlineRenderExecutor) permitWindow(*realWindowHost)                    {}
func (inlineRenderExecutor) resetDevice(*realAppHost, uint64)                {}
func (inlineRenderExecutor) cancelPendingShotsForFatal() any                 { return nil }
func (inlineRenderExecutor) shutdown(*realAppHost, time.Duration) bool       { return true }

func (inlineRenderExecutor) submitFrame(h *realAppHost, wh *realWindowHost, sc *scene.Scene, _ platform.FrameInfo) {
	inlineRenderExecutor{}.configureAndPresent(wh, sc, h.raster)
}

func (inlineRenderExecutor) drainReceipts(h *realAppHost, inSyncWait bool) {
	if !inSyncWait && h != nil {
		h.drainPendingEffects()
	}
}

func (inlineRenderExecutor) renderScreenshot(
	h *realAppHost,
	wh *realWindowHost,
	sc *scene.Scene,
	pinnedSlot int,
	pinnedLease uint64,
	done func(*image.RGBA, *corebridge.AgentError),
) {
	if pinnedSlot >= 0 && pinnedLease != 0 && wh != nil && wh.win != nil {
		defer wh.win.pipeline.render.unpin(pinnedSlot, pinnedLease)
	}
	if done == nil {
		return
	}
	if h == nil || h.isStopping() || wh == nil || !wh.isOpen() {
		done(nil, agentErrFromScreenshot(errHeadlessClosed))
		return
	}
	fonts := wh.win.pipeline.fonts
	if fonts == nil && h.app != nil {
		fonts = h.app.fonts.sys
	}
	if err := h.ensureGPU(fonts); err != nil {
		done(nil, agentErrFromScreenshot(err))
		return
	}
	sb, ok := h.gpu.(screenshotBackend)
	if !ok {
		done(nil, agentErrFromScreenshot(errNoScreenshotRenderer))
		return
	}
	var img *image.RGBA
	err := h.withGPUOp(func() error {
		var rerr error
		img, rerr = sb.renderImage(sc, h.raster)
		return rerr
	})
	if err != nil {
		done(nil, agentErrFromScreenshot(err))
		return
	}
	done(img, nil)
}

func (inlineRenderExecutor) configureAndPresent(wh *realWindowHost, sc *scene.Scene, raster scene.GlyphRasterizer) {
	var cfgErr error
	var renderErr error
	var subID uint64
	var rec renderMetricsReceipt
	presented := false
	aborted := false
	skippedNoPres := false
	reconfigNeeded := false
	acquireStalled := false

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

		p := wh.win.pipeline
		wh.win.metricResubmitStart(p.frameGen)
		subID = nextPresentationSubmitID()
		req := wh.win.metricPrepareInlineSubmit(subID, p.render.visualStale)
		defer func() {
			if !presented {
				wh.win.metricSubmissionRejected()
			}
		}()

		surf.SetNextPresentation(pf)
		surf.SetNextFrame(subID)
		var stallSurf acquireStallSurface
		if wh.displayInterval > 0 {
			if as, ok := surf.(acquireStallSurface); ok {
				stallSurf = as
				as.SetAcquireStallThreshold(wh.displayInterval / 2)
			}
		}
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
		rec, renderErr = renderSurfaceFrame(surf, sc, raster, req)
		wh.win.metricApplyInlineRenderTiming(rec)
		if renderErr == nil {
			presented = true
			wh.win.metricInlineSurfaceSucceeded(rec)
			if stallSurf != nil {
				acquireStalled = stallSurf.AcquireStalled()
			}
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
	wh.nextSubID = subID
	wh.skipStreak = 0
	wh.presentGen++
	wh.submittedGen = wh.presentGen
	wh.lastAckedGen = wh.presentGen
	idleProbeRecordWSIPresent()
	wh.win.profileFirstSubmitReceipt(wh.win.pipeline.frameGen, rec)
	wh.applyPresentedVisualState(receiptFramePresented, wh.presentGen, acquireStalled, false)
}

func isFatalRenderErr(err error, fromConfigure bool) bool {
	if err == nil ||
		errors.Is(err, gpu.ErrOccluded) ||
		errors.Is(err, gpu.ErrRevoked) ||
		errors.Is(err, gpu.ErrSkipped) ||
		errors.Is(err, gpu.ErrSceneContent) {
		return false
	}
	stage, ok := webgpu.StageOf(err)
	if !ok {
		return false
	}
	if fromConfigure && stage == webgpu.StageSurface {
		return false
	}
	switch stage {
	case webgpu.StageDeviceLost, webgpu.StageDevice, webgpu.StageAdapter, webgpu.StageLibrary, webgpu.StageSurface:
		return true
	default:
		return false
	}
}

func agentErrFromScreenshot(err error) *corebridge.AgentError {
	if err == nil {
		return nil
	}
	code := corebridge.AgentErrFailed
	if errors.Is(err, errHeadlessClosed) || errors.Is(err, errNoPresentedFrame) {
		code = corebridge.AgentErrNotFound
	}
	return &corebridge.AgentError{
		Code:    code,
		Message: err.Error(),
	}
}

// chanSignal implements platform.NativeSignal with strict manual-reset semantics
// for platforms without a specialized OS UI-thread signal (or fallback).
type chanSignal struct {
	mu       sync.Mutex
	signaled bool
	closed   bool
	ch       chan struct{}
}

var _ platform.NativeSignal = (*chanSignal)(nil)

func newChanSignal() *chanSignal {
	return &chanSignal{
		ch: make(chan struct{}),
	}
}

func (s *chanSignal) Signal() {
	s.mu.Lock()
	if !s.closed && !s.signaled {
		s.signaled = true
		close(s.ch)
	}
	s.mu.Unlock()
}

func (s *chanSignal) Reset() {
	s.mu.Lock()
	if !s.closed && s.signaled {
		s.signaled = false
		s.ch = make(chan struct{})
	}
	s.mu.Unlock()
}

func (s *chanSignal) WaitOnUIThread(timeout time.Duration) bool {
	s.mu.Lock()
	if s.signaled || s.closed {
		s.mu.Unlock()
		return true
	}
	ch := s.ch
	s.mu.Unlock()

	if timeout <= 0 {
		return false
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-ch:
		return true
	case <-timer.C:
		return false
	}
}

func (s *chanSignal) Close() {
	s.mu.Lock()
	if !s.closed {
		s.closed = true
		if !s.signaled {
			close(s.ch)
		}
	}
	s.mu.Unlock()
}
