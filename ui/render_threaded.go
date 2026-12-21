package ui

import (
	"errors"
	"fmt"
	"image"
	"log/slog"
	"os"
	"runtime"
	"slices"
	"sync"
	"time"

	"github.com/linuxsong/ambi/internal/gpu"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/scene"
)

const threadedShutdownTimeout = 2 * time.Second

// chanSignal implements platform.NativeSignal on platforms without a custom
// message-pumping wait primitive. Signal and Reset never allocate.
type chanSignal struct {
	ch        chan struct{}
	closed    chan struct{}
	closeOnce sync.Once
	timer     *time.Timer
}

func newChanSignal() *chanSignal {
	return &chanSignal{
		ch:     make(chan struct{}, 1),
		closed: make(chan struct{}),
	}
}

func newExecutorSignal(plat platform.Platform) platform.NativeSignal {
	if sf, ok := plat.(platform.SignalFactory); ok {
		if sig, err := sf.NewSignal(); err == nil && sig != nil {
			return sig
		}
	}
	return newChanSignal()
}

func (s *chanSignal) Signal() {
	select {
	case s.ch <- struct{}{}:
	default:
	}
}

func (s *chanSignal) Reset() {
	select {
	case <-s.ch:
	default:
	}
}

func (s *chanSignal) Close() {
	s.closeOnce.Do(func() {
		close(s.closed)
		if s.timer != nil {
			s.timer.Stop()
		}
	})
}

func (s *chanSignal) WaitOnUIThread(timeout time.Duration) bool {
	select {
	case <-s.ch:
		return true
	case <-s.closed:
		return false
	default:
	}
	if timeout == 0 {
		return false
	}
	if timeout < 0 {
		select {
		case <-s.ch:
			return true
		case <-s.closed:
			return false
		}
	}
	if s.timer == nil {
		s.timer = time.NewTimer(timeout)
	} else {
		if !s.timer.Stop() {
			select {
			case <-s.timer.C:
			default:
			}
		}
		s.timer.Reset(timeout)
	}
	select {
	case <-s.ch:
		return true
	case <-s.closed:
		return false
	case <-s.timer.C:
		return false
	}
}

type renderCommandKind uint8

const (
	cmdCreateSurface renderCommandKind = iota
	cmdRecreateSurface
	cmdDropSurface
	cmdCloseWindow
	cmdResetDevice
	cmdRecoverGPU
	cmdScreenshot
	cmdShutdown
)

type renderCommand struct {
	kind           renderCommandKind
	slot           *renderWindowSlot
	window         *windowRuntime
	target         platform.SurfaceTarget
	targets        []windowTargetSnapshot
	scene          *scene.Scene
	surfaceGen     uint64
	deviceEpoch    uint64
	width, height  int
	initialConfig  bool
	hasOpenOpts    bool
	openOpts       gpuOpenOptions
	releaseDestroy func()
	onDone         func()
	onShotDone     func(*image.RGBA, error)
}

type renderWindowSlot struct {
	window *windowRuntime

	// Render-thread only state (except surface pointer cleared/set under mu).
	configuredW    int
	configuredH    int
	configured     bool
	hostImages     []uint64
	nextHostImages []uint64

	// Guarded by threadedRenderExecutor.mu.
	surface            gpuSurface
	surfaceGen         uint64
	permitGen          uint64
	hasPending         bool
	pending            renderSubmission
	inFlight           bool
	inFlightGen        uint64
	inFlightPermitGen  uint64
	inFlightSurfaceGen uint64
	inFlightEpoch      uint64
	inFlightW          int
	inFlightH          int
	expectedW          int
	expectedH          int
	hasExpectedSize    bool
	permitted          bool
	suspended          bool
	closing            bool
	closed             bool
	abandoned          bool
	skippedRounds      int
	rrOrder            uint64
	validFn            func() bool
}

type pendingDestroyRelease struct {
	window  *windowRuntime
	release func()
}

// threadedRenderExecutor runs GPU preparation, configuration, rendering, and
// presentation on a single OS-locked render goroutine while keeping UI commits,
// scheduling, and backpressure non-blocking.
type threadedRenderExecutor struct {
	app       *App
	backend   gpuBackend
	raster    scene.GlyphRasterizer
	postDrain func()
	signal    platform.NativeSignal
	watchdog  renderWatchdog
	metrics   executorMetricsState

	mu                     sync.Mutex
	cond                   *sync.Cond
	started                bool
	stopping               bool
	stopped                bool
	shutdownTimedOut       bool
	done                   chan struct{}
	shutdownCallbacks      []func()
	pendingDestroyReleases []pendingDestroyRelease
	deviceEpoch            uint64
	schedSeq               uint64
	slots                  map[*windowRuntime]*renderWindowSlot
	slotList               []*renderWindowSlot
	cmds                   []renderCommand
	receipts               []renderReceipt
	drainBuf               []renderReceipt
	deferredReceipts       []renderReceipt
	uiDrainScheduled       bool

	// Optional hooks for tests; nil in normal operation.
	onRenderThreadStart    func()
	afterReceiptPushLocked func(renderReceipt)
	nowFn                  func() time.Time
}

const renderThreadEnv = "AMBI_RENDER_THREAD"

type watchBackend interface {
	setRenderWatch(*gpu.RenderWatch)
}

type diagnosticsBackend interface {
	renderDiagnostics() (driver, presentMode string)
}

type abandonedExhaustedBackend interface {
	abandonedExhausted() bool
}

func backendAbandonedExhausted(b gpuBackend) bool {
	if b == nil {
		return false
	}
	if eb, ok := b.(abandonedExhaustedBackend); ok {
		return eb.abandonedExhausted()
	}
	return gpu.ProcessAbandonedExhausted()
}

func wantThreadedExecutor() bool {
	return os.Getenv(renderThreadEnv) == "1"
}

func logExecutorStartup(wantThreaded bool, exec renderExecutor) {
	envVal, hasEnv := os.LookupEnv(renderThreadEnv)
	if !wantThreaded && !hasEnv {
		return
	}
	mode := "inline"
	reason := "env-off"
	if exec != nil && exec.deferConfigure() {
		mode = "threaded"
		reason = "enabled"
	} else if wantThreaded {
		reason = "inline-fallback"
	}
	slog.Info("ambi render executor", "mode", mode, "env", envVal, "reason", reason)
}

func selectRenderExecutor(app *App, wantThreaded bool) renderExecutor {
	if !wantThreaded || app == nil || app.plat == nil || app.gpu == nil {
		return inlineRenderExecutor{}
	}
	if req, ok := app.plat.(platform.InlinePresentationRequirement); ok && req.RequiresInlinePresentation() {
		return inlineRenderExecutor{}
	}
	return newThreadedRenderExecutor(app, app.gpu)
}

func newThreadedRenderExecutor(app *App, backend gpuBackend) *threadedRenderExecutor {
	var raster scene.GlyphRasterizer
	if app != nil && app.fonts != nil {
		raster = app.fonts.NewGlyphRasterizer()
	}
	var plat platform.Platform
	epoch := uint64(1)
	if app != nil {
		plat = app.plat
		if app.deviceEpoch > 0 {
			epoch = app.deviceEpoch
		}
	}
	e := &threadedRenderExecutor{
		app:         app,
		backend:     backend,
		raster:      raster,
		signal:      newExecutorSignal(plat),
		watchdog:    newRenderWatchdog(),
		deviceEpoch: epoch,
		slots:       make(map[*windowRuntime]*renderWindowSlot),
		receipts:    make([]renderReceipt, 0, 16),
		drainBuf:    make([]renderReceipt, 0, 16),
	}
	if wb, ok := backend.(watchBackend); ok {
		wb.setRenderWatch(&e.watchdog.watch)
	}
	e.cond = sync.NewCond(&e.mu)
	e.postDrain = e.drainReceipts
	return e
}

func (e *threadedRenderExecutor) now() time.Time {
	if e.nowFn != nil {
		return e.nowFn()
	}
	return time.Now()
}

func (e *threadedRenderExecutor) startLocked() {
	if e.started {
		return
	}
	e.started = true
	e.done = make(chan struct{})
	go e.loop()
}

func (e *threadedRenderExecutor) ensureSlotLocked(w *windowRuntime) *renderWindowSlot {
	slot := e.slots[w]
	if slot == nil {
		slot = &renderWindowSlot{window: w, permitted: true, permitGen: 1}
		slot.validFn = func() bool { return e.slotFrameStillValid(slot) }
		e.slots[w] = slot
		e.slotList = append(e.slotList, slot)
	}
	return slot
}

func (e *threadedRenderExecutor) setSlotPermittedLocked(slot *renderWindowSlot, allowed bool) {
	if slot == nil || slot.permitted == allowed {
		return
	}
	slot.permitted = allowed
	slot.permitGen++
}

func (e *threadedRenderExecutor) pushReceiptLocked(r renderReceipt) (needWake bool) {
	e.receipts = append(e.receipts, r)
	if e.afterReceiptPushLocked != nil {
		e.afterReceiptPushLocked(r)
	}
	if !e.uiDrainScheduled && !e.stopping && e.app != nil {
		e.uiDrainScheduled = true
		needWake = true
	}
	return needWake
}

func (e *threadedRenderExecutor) notifyUI(needWake bool) {
	if e.signal != nil {
		e.signal.Signal()
	}
	if needWake && e.app != nil {
		e.app.post(e.postDrain)
	}
}

func (e *threadedRenderExecutor) deferConfigure() bool { return true }

func (e *threadedRenderExecutor) registerWindow(w *windowRuntime, target platform.SurfaceTarget) {
	if w == nil {
		return
	}
	if w.surfaceState == surfaceNone && w.app != nil && w.app.plat != nil {
		w.surfaceGen++
		w.surfaceState = surfaceOpening
	}
	w.offThreadSurface = true
	if owner, ok := w.plat.(platform.OffThreadSurfaceOwner); ok {
		owner.SetOffThreadSurface(true)
	}
	bw, bh := w.surfaceSize()
	initialCfg := w.app != nil && w.app.plat != nil && bw > 0 && bh > 0 && !(w.occluded() && target.Kind == platform.SurfaceWayland)
	surfaceGen := w.surfaceGen
	e.mu.Lock()
	if e.stopping {
		e.mu.Unlock()
		return
	}
	slot := e.ensureSlotLocked(w)
	e.setSlotPermittedLocked(slot, true)
	slot.suspended = false
	slot.closing = false
	slot.closed = false
	slot.surfaceGen = surfaceGen
	slot.expectedW = bw
	slot.expectedH = bh
	slot.hasExpectedSize = true
	e.startLocked()
	e.cmds = append(e.cmds, renderCommand{
		kind:          cmdCreateSurface,
		slot:          slot,
		target:        target,
		surfaceGen:    surfaceGen,
		deviceEpoch:   e.deviceEpoch,
		width:         bw,
		height:        bh,
		initialConfig: initialCfg,
	})
	e.cond.Signal()
	e.mu.Unlock()
}

func (e *threadedRenderExecutor) recreateSurface(w *windowRuntime, surfaceGen uint64, target platform.SurfaceTarget) {
	if w == nil {
		return
	}
	w.offThreadSurface = true
	if owner, ok := w.plat.(platform.OffThreadSurfaceOwner); ok {
		owner.SetOffThreadSurface(true)
	}
	bw, bh := w.surfaceSize()
	initialCfg := w.app != nil && w.app.plat != nil && bw > 0 && bh > 0 && !(w.occluded() && target.Kind == platform.SurfaceWayland)
	e.mu.Lock()
	if e.stopping {
		e.mu.Unlock()
		return
	}
	slot := e.ensureSlotLocked(w)
	if slot.closing || slot.closed || slot.abandoned {
		e.mu.Unlock()
		return
	}
	e.setSlotPermittedLocked(slot, true)
	slot.suspended = false
	slot.surfaceGen = surfaceGen
	slot.expectedW = bw
	slot.expectedH = bh
	slot.hasExpectedSize = true
	e.startLocked()
	e.cmds = append(e.cmds, renderCommand{
		kind:          cmdRecreateSurface,
		slot:          slot,
		target:        target,
		surfaceGen:    surfaceGen,
		deviceEpoch:   e.deviceEpoch,
		width:         bw,
		height:        bh,
		initialConfig: initialCfg,
	})
	e.cond.Signal()
	e.mu.Unlock()
}

// suspendSurface immediately blocks further submissions for w, advances its
// surfaceGen, revokes any pending frame, and asks the render thread to close
// the broken surface while w is backing off for recreation (ADR-056 §4.5).
func (e *threadedRenderExecutor) suspendSurface(w *windowRuntime, nextSurfaceGen uint64) {
	if w == nil {
		return
	}
	e.mu.Lock()
	slot := e.slots[w]
	if slot == nil || slot.closing || slot.closed {
		e.mu.Unlock()
		return
	}
	e.setSlotPermittedLocked(slot, false)
	slot.suspended = true
	if nextSurfaceGen != 0 {
		slot.surfaceGen = nextSurfaceGen
	}
	var (
		needWake       bool
		revokedGen     uint64
		revokedMetrics renderMetricsSubmit
	)
	if slot.hasPending {
		revoked := slot.pending
		revokedGen = revoked.generation
		revokedMetrics = revoked.metrics
		slot.pending = renderSubmission{}
		slot.hasPending = false
		var rflags receiptFlags
		if revoked.ownFrame() {
			rflags |= receiptOwnFrame
		}
		needWake = e.pushReceiptLocked(renderReceipt{
			window:       revoked.window,
			generation:   revoked.generation,
			submitSeq:    revoked.submitSeq,
			metrics:      revoked.metrics.revokeReceipt(),
			deviceEpoch:  e.deviceEpoch,
			outcome:      renderRevoked,
			flags:        rflags | receiptSlotFreed,
			presentFrame: revoked.presentFrame,
		})
	}
	if !e.stopping && e.started {
		e.cmds = append(e.cmds, renderCommand{
			kind:       cmdDropSurface,
			slot:       slot,
			surfaceGen: slot.surfaceGen,
		})
		e.cond.Signal()
	}
	e.mu.Unlock()
	if frameMetricsEnabled {
		w.metricRevokeSubmission(revokedGen, revokedMetrics, renderRevoked)
	}
	if needWake {
		e.notifyUI(true)
	}
}

func (e *threadedRenderExecutor) pendingFull(w *windowRuntime) bool {
	if w == nil {
		return false
	}
	e.mu.Lock()
	slot := e.slots[w]
	full := slot != nil && slot.hasPending
	e.mu.Unlock()
	return full
}

func (e *threadedRenderExecutor) hasFrameActive(w *windowRuntime, gen uint64, width, height int) bool {
	if w == nil || gen == 0 {
		return false
	}
	e.mu.Lock()
	slot := e.slots[w]
	active := slot != nil && slot.permitted && !slot.suspended && !slot.closing && !slot.closed && !slot.abandoned && !e.stopping &&
		((slot.inFlight && slot.inFlightGen == gen &&
			slot.inFlightPermitGen == slot.permitGen &&
			slot.inFlightSurfaceGen == slot.surfaceGen &&
			slot.inFlightEpoch == e.deviceEpoch &&
			slot.inFlightW == width && slot.inFlightH == height &&
			(!slot.hasExpectedSize || (slot.expectedW == width && slot.expectedH == height))) ||
			(slot.hasPending && slot.pending.generation == gen && slot.pending.width == width && slot.pending.height == height))
	e.mu.Unlock()
	return active
}

func (e *threadedRenderExecutor) promoteSyncResize(w *windowRuntime, gen uint64, width, height int) {
	if w == nil || gen == 0 {
		return
	}
	e.mu.Lock()
	if slot := e.slots[w]; slot != nil && slot.hasPending &&
		slot.pending.generation == gen && slot.pending.width == width && slot.pending.height == height &&
		!slot.pending.syncResize() {
		slot.pending.setFlag(submitSyncResize, true)
		e.cond.Signal()
	}
	e.mu.Unlock()
}

func (e *threadedRenderExecutor) markAllSlotsAbandoned() {
	var surfs []gpuSurface
	e.mu.Lock()
	for _, s := range e.slotList {
		if !s.closed {
			s.abandoned = true
			e.setSlotPermittedLocked(s, false)
			if s.surface != nil {
				surfs = append(surfs, s.surface)
			}
		}
	}
	e.mu.Unlock()
	for _, surf := range surfs {
		e.retireSurface(surf, true)
	}
}

func (e *threadedRenderExecutor) revokePendingReceiptLocked(slot *renderWindowSlot, epoch uint64) bool {
	if slot == nil || !slot.hasPending {
		return false
	}
	revoked := slot.pending
	slot.pending = renderSubmission{}
	slot.hasPending = false
	var rflags receiptFlags
	if revoked.ownFrame() {
		rflags |= receiptOwnFrame
	}
	return e.pushReceiptLocked(renderReceipt{
		window:       revoked.window,
		generation:   revoked.generation,
		submitSeq:    revoked.submitSeq,
		metrics:      revoked.metrics.revokeReceipt(),
		deviceEpoch:  epoch,
		outcome:      renderRevoked,
		flags:        rflags | receiptSlotFreed,
		presentFrame: revoked.presentFrame,
	})
}

func (e *threadedRenderExecutor) updateWindowSize(w *windowRuntime, width, height int) {
	if w == nil {
		return
	}
	e.mu.Lock()
	if slot := e.slots[w]; slot != nil {
		slot.expectedW = width
		slot.expectedH = height
		slot.hasExpectedSize = true
	}
	e.mu.Unlock()
}

func (e *threadedRenderExecutor) submit(s renderSubmission, _ *gpu.RenderTiming) bool {
	w := s.window
	if w == nil || w.closed || (e.app != nil && e.app.shutdownPending) {
		if s.presentFrame != nil && w != nil && w.plat != nil {
			if pc, ok := w.plat.(platform.PresentationController); ok {
				pc.CompletePresent(s.presentFrame, false)
			}
		}
		return false
	}
	hasHosts := len(w.lastHosts) > 0
	if hasHosts {
		e.mu.Lock()
		slot := e.slots[w]
		closedOrStopping := e.stopping || (slot != nil && (slot.closing || slot.closed || slot.suspended))
		e.mu.Unlock()
		if closedOrStopping {
			if s.presentFrame != nil && w.plat != nil {
				if pc, ok := w.plat.(platform.PresentationController); ok {
					pc.CompletePresent(s.presentFrame, false)
				}
			}
			return false
		}
		w.beginHostFrameForSubmit(s)
	} else {
		w.hostLatestGen = s.generation
	}
	if s.presentFrame == nil && w.plat != nil {
		if pc, ok := w.plat.(platform.PresentationController); ok {
			s.presentFrame = pc.PreparePresent()
		}
	}

	e.mu.Lock()
	if e.stopping {
		e.mu.Unlock()
		if hasHosts {
			w.discardHostFrame(s.generation)
		}
		if s.presentFrame != nil && w.plat != nil {
			if pc, ok := w.plat.(platform.PresentationController); ok {
				pc.CompletePresent(s.presentFrame, false)
			}
		}
		return false
	}
	slot := e.ensureSlotLocked(w)
	if slot.closing || slot.closed || slot.suspended {
		e.mu.Unlock()
		if hasHosts {
			w.discardHostFrame(s.generation)
		}
		if s.presentFrame != nil && w.plat != nil {
			if pc, ok := w.plat.(platform.PresentationController); ok {
				pc.CompletePresent(s.presentFrame, false)
			}
		}
		return false
	}
	e.startLocked()
	e.setSlotPermittedLocked(slot, true)
	slot.expectedW = s.width
	slot.expectedH = s.height
	slot.hasExpectedSize = true

	var (
		needWake        bool
		replacedGen     uint64
		replacedMetrics renderMetricsSubmit
	)
	if slot.hasPending {
		replaced := slot.pending
		replacedGen = replaced.generation
		replacedMetrics = replaced.metrics
		var rflags receiptFlags
		if replaced.ownFrame() {
			rflags |= receiptOwnFrame
		}
		needWake = e.pushReceiptLocked(renderReceipt{
			window:       replaced.window,
			generation:   replaced.generation,
			submitSeq:    replaced.submitSeq,
			metrics:      replaced.metrics.revokeReceipt(),
			deviceEpoch:  e.deviceEpoch,
			outcome:      renderReplaced,
			flags:        rflags,
			presentFrame: replaced.presentFrame,
		})
	}
	slot.pending = s
	slot.hasPending = true
	e.cond.Signal()
	e.mu.Unlock()

	if frameMetricsEnabled {
		w.metricRevokeSubmission(replacedGen, replacedMetrics, renderReplaced)
	}
	if replacedGen != 0 && hasHosts {
		w.discardHostFrame(replacedGen)
	}
	if frameMetricsEnabled {
		w.metricMarkAsyncSubmission(s.generation, s.metrics.submitIDValue(), s.signal)
	}
	if needWake {
		e.notifyUI(true)
	}
	return true
}

func (e *threadedRenderExecutor) disallowWindowPresent(w *windowRuntime) {
	if w == nil {
		return
	}
	e.mu.Lock()
	if slot := e.slots[w]; slot != nil {
		e.setSlotPermittedLocked(slot, false)
	}
	e.mu.Unlock()
}

func (e *threadedRenderExecutor) revokeWindow(w *windowRuntime) {
	if w == nil {
		return
	}
	e.mu.Lock()
	slot := e.slots[w]
	if slot == nil {
		e.mu.Unlock()
		return
	}
	e.setSlotPermittedLocked(slot, false)
	var (
		needWake       bool
		revokedGen     uint64
		revokedMetrics renderMetricsSubmit
	)
	if slot.hasPending {
		revoked := slot.pending
		revokedGen = revoked.generation
		revokedMetrics = revoked.metrics
		slot.pending = renderSubmission{}
		slot.hasPending = false
		var rflags receiptFlags
		if revoked.ownFrame() {
			rflags |= receiptOwnFrame
		}
		needWake = e.pushReceiptLocked(renderReceipt{
			window:       revoked.window,
			generation:   revoked.generation,
			submitSeq:    revoked.submitSeq,
			metrics:      revoked.metrics.revokeReceipt(),
			deviceEpoch:  e.deviceEpoch,
			outcome:      renderRevoked,
			flags:        rflags | receiptSlotFreed,
			presentFrame: revoked.presentFrame,
		})
	}
	e.mu.Unlock()
	if frameMetricsEnabled {
		w.metricRevokeSubmission(revokedGen, revokedMetrics, renderRevoked)
	}
	if needWake {
		e.notifyUI(true)
	}
}

func (e *threadedRenderExecutor) removeSlotLocked(slot *renderWindowSlot) {
	if slot == nil {
		return
	}
	delete(e.slots, slot.window)
	for i, s := range e.slotList {
		if s == slot {
			e.slotList = slices.Delete(e.slotList, i, i+1)
			break
		}
	}
}

func (e *threadedRenderExecutor) closeWindow(w *windowRuntime, releaseDestroy func()) {
	if w == nil {
		if releaseDestroy != nil {
			releaseDestroy()
		}
		return
	}
	e.mu.Lock()
	slot := e.slots[w]
	if e.stopped || slot == nil || slot.closed || (!e.started && slot.surface == nil) {
		if slot != nil {
			slot.closed = true
			e.removeSlotLocked(slot)
		}
		e.mu.Unlock()
		if releaseDestroy != nil {
			releaseDestroy()
		}
		if frameMetricsEnabled {
			w.metricCloseWindow()
		}
		return
	}
	slot.closing = true
	e.setSlotPermittedLocked(slot, false)
	var (
		needWake       bool
		revokedGen     uint64
		revokedMetrics renderMetricsSubmit
	)
	if slot.hasPending {
		revoked := slot.pending
		revokedGen = revoked.generation
		revokedMetrics = revoked.metrics
		slot.pending = renderSubmission{}
		slot.hasPending = false
		var rflags receiptFlags
		if revoked.ownFrame() {
			rflags |= receiptOwnFrame
		}
		needWake = e.pushReceiptLocked(renderReceipt{
			window:       revoked.window,
			generation:   revoked.generation,
			submitSeq:    revoked.submitSeq,
			metrics:      revoked.metrics.revokeReceipt(),
			deviceEpoch:  e.deviceEpoch,
			outcome:      renderRevoked,
			flags:        rflags | receiptSlotFreed,
			presentFrame: revoked.presentFrame,
		})
	}
	timedOut := e.stopping && e.shutdownTimedOut
	if e.stopping {
		if w != nil || releaseDestroy != nil {
			e.pendingDestroyReleases = append(e.pendingDestroyReleases, pendingDestroyRelease{
				window:  w,
				release: releaseDestroy,
			})
		}
	} else {
		e.cmds = append(e.cmds, renderCommand{
			kind:           cmdCloseWindow,
			slot:           slot,
			releaseDestroy: releaseDestroy,
		})
		e.cond.Signal()
	}
	e.mu.Unlock()
	if frameMetricsEnabled {
		w.metricRevokeSubmission(revokedGen, revokedMetrics, renderRevoked)
		if timedOut {
			w.metricCloseWindow()
		}
	}
	if needWake {
		e.notifyUI(true)
	}
}

func (e *threadedRenderExecutor) recoverDevice(targets []windowTargetSnapshot) {
	e.recoverDeviceInternal(targets, false, gpuOpenOptions{})
}

func (e *threadedRenderExecutor) recoverDeviceWithOptions(targets []windowTargetSnapshot, opts gpuOpenOptions) {
	e.recoverDeviceInternal(targets, true, opts)
}

func (e *threadedRenderExecutor) recoverDeviceInternal(targets []windowTargetSnapshot, hasOpts bool, opts gpuOpenOptions) {
	e.mu.Lock()
	if e.stopping {
		e.mu.Unlock()
		return
	}
	e.startLocked()
	e.deviceEpoch++
	epoch := e.deviceEpoch
	for _, snap := range targets {
		if slot := e.slots[snap.window]; slot != nil {
			slot.suspended = false
			if snap.surfaceGen != 0 {
				slot.surfaceGen = snap.surfaceGen
			}
		}
	}
	e.cmds = append(e.cmds, renderCommand{
		kind:        cmdRecoverGPU,
		targets:     slices.Clone(targets),
		deviceEpoch: epoch,
		hasOpenOpts: hasOpts,
		openOpts:    opts,
	})
	e.cond.Signal()
	e.mu.Unlock()
}

func (e *threadedRenderExecutor) resetDevice() {
	e.mu.Lock()
	e.deviceEpoch++
	if !e.started {
		e.mu.Unlock()
		if e.backend != nil {
			e.backend.reset()
		}
		return
	}
	if e.stopping {
		e.mu.Unlock()
		return
	}
	e.cmds = append(e.cmds, renderCommand{kind: cmdResetDevice})
	e.cond.Signal()
	e.mu.Unlock()
}

func (e *threadedRenderExecutor) renderScreenshot(w *windowRuntime, sc *scene.Scene, done func(*image.RGBA, error)) {
	if done == nil {
		return
	}
	e.mu.Lock()
	if e.stopping {
		e.mu.Unlock()
		done(nil, errors.New("ui: renderer shut down"))
		return
	}
	e.startLocked()
	e.cmds = append(e.cmds, renderCommand{
		kind:       cmdScreenshot,
		window:     w,
		scene:      sc,
		onShotDone: done,
	})
	e.cond.Signal()
	e.mu.Unlock()
}

func closeGlyphRasterizer(r scene.GlyphRasterizer) {
	if c, ok := r.(interface{ Close() }); ok {
		c.Close()
	}
}

func (e *threadedRenderExecutor) shutdown(onDone func()) {
	e.mu.Lock()
	if !e.started {
		e.stopping = true
		e.stopped = true
		e.mu.Unlock()
		if e.backend != nil {
			e.backend.reset()
		}
		closeGlyphRasterizer(e.raster)
		if e.signal != nil {
			e.signal.Close()
		}
		if onDone != nil {
			onDone()
		}
		return
	}
	alreadyStopped := e.stopped
	alreadyTimedOut := e.shutdownTimedOut
	doneCh := e.done
	if !alreadyStopped {
		if onDone != nil {
			e.shutdownCallbacks = append(e.shutdownCallbacks, onDone)
		}
		if !e.stopping {
			e.stopping = true
			e.cmds = append(e.cmds, renderCommand{kind: cmdShutdown})
			e.cond.Signal()
		}
	}
	e.mu.Unlock()

	if onDone != nil {
		if alreadyStopped {
			if doneCh != nil {
				<-doneCh
			}
			onDone()
		}
		return
	}
	if alreadyTimedOut && !alreadyStopped {
		e.drainReceipts()
		return
	}

	deadline := e.now().Add(threadedShutdownTimeout)
	for {
		if e.signal != nil {
			e.signal.Reset()
		}
		e.drainReceipts()
		if e.isStopped() {
			break
		}
		rem := deadline.Sub(e.now())
		if rem <= 0 {
			break
		}
		if e.signal != nil {
			e.signal.WaitOnUIThread(rem)
		} else {
			time.Sleep(time.Millisecond)
		}
	}
	var timedOutWindows []*windowRuntime
	if e.isStopped() {
		if doneCh != nil {
			<-doneCh
		}
	} else {
		e.mu.Lock()
		if !e.stopped {
			e.shutdownTimedOut = true
			if frameMetricsEnabled {
				for _, s := range e.slotList {
					if s != nil && s.closing && !s.closed && s.window != nil {
						timedOutWindows = append(timedOutWindows, s.window)
					}
				}
				for _, entry := range e.pendingDestroyReleases {
					if entry.window != nil {
						timedOutWindows = append(timedOutWindows, entry.window)
					}
				}
			}
		}
		e.mu.Unlock()
	}
	e.drainReceipts()
	for _, w := range timedOutWindows {
		w.metricCloseWindow()
	}
	if e.signal != nil && e.shutdownStopped() {
		e.signal.Close()
	}
}

func (e *threadedRenderExecutor) isStopped() bool {
	e.mu.Lock()
	stopped := e.stopped
	e.mu.Unlock()
	return stopped
}

func (e *threadedRenderExecutor) shutdownStopped() bool {
	e.mu.Lock()
	started := e.started
	stopped := e.stopped
	done := e.done
	e.mu.Unlock()
	if !started {
		return stopped
	}
	if !stopped || done == nil {
		return false
	}
	select {
	case <-done:
		return true
	default:
		return false
	}
}

func (e *threadedRenderExecutor) drainReceipts() {
	e.drainReceiptsMode(false)
}

func (e *threadedRenderExecutor) drainReceiptsMode(inSyncWait bool) {
	flushDeferred := func() {
		if inSyncWait || len(e.deferredReceipts) == 0 {
			return
		}
		deferred := e.deferredReceipts
		e.deferredReceipts = nil
		for i := range deferred {
			r := deferred[i]
			deferred[i] = renderReceipt{}
			if r.onShotDone != nil {
				r.onShotDone(r.shotImage, r.shotErr)
			} else if r.onShutdownDone != nil {
				r.onShutdownDone()
			} else if r.window != nil {
				r.window.applyRenderReceipt(r, r.ownFrame())
			} else if r.outcome == renderFailed && e.app != nil {
				e.app.handleDeviceRecoveryFailure(r)
			} else if r.releaseDestroy != nil {
				r.releaseDestroy()
			}
		}
	}
	deferredNew := false
	for {
		flushDeferred()
		e.mu.Lock()
		q := e.receipts
		if len(q) == 0 {
			e.uiDrainScheduled = false
			needPostDeferred := deferredNew && e.app != nil
			if needPostDeferred {
				e.uiDrainScheduled = true
			}
			e.mu.Unlock()
			flushDeferred()
			if needPostDeferred {
				e.app.post(e.postDrain)
			}
			return
		}
		if e.drainBuf != nil {
			e.receipts = e.drainBuf[:0]
			e.drainBuf = nil
		} else {
			e.receipts = nil
		}
		e.mu.Unlock()

		for i := range q {
			r := q[i]
			q[i] = renderReceipt{}
			if r.onShotDone != nil || r.onShutdownDone != nil {
				if inSyncWait {
					e.deferredReceipts = append(e.deferredReceipts, r)
					deferredNew = true
					continue
				}
				if r.onShotDone != nil {
					r.onShotDone(r.shotImage, r.shotErr)
					continue
				}
				if r.onShutdownDone != nil {
					r.onShutdownDone()
					continue
				}
			}
			if inSyncWait && r.outcome == renderFailed {
				// Never run handleRenderError / OnError / modal fatal dialog or
				// destroy windows inside non-reentrant OS resize or close stacks.
				// Complete non-reentrant presentation/destroy handles and advance
				// lastReceiptGen so waitSyncResize unblocks immediately, then
				// defer the failure state machine to the top-level event loop.
				if r.presentFrame != nil && r.window != nil && r.window.plat != nil {
					if pc, ok := r.window.plat.(platform.PresentationController); ok {
						pc.CompletePresent(r.presentFrame, false)
					}
					r.presentFrame = nil
				}
				if r.releaseDestroy != nil {
					r.releaseDestroy()
					r.releaseDestroy = nil
				}
				if r.window != nil && r.generation != 0 && r.generation > r.window.lastReceiptGen {
					r.window.lastReceiptGen = r.generation
				}
				e.deferredReceipts = append(e.deferredReceipts, r)
				deferredNew = true
				continue
			}
			if r.window != nil {
				r.window.applyRenderReceipt(r, r.ownFrame())
			} else if r.outcome == renderFailed && e.app != nil {
				e.app.handleDeviceRecoveryFailure(r)
			} else if r.releaseDestroy != nil {
				r.releaseDestroy()
			}
		}

		e.mu.Lock()
		if cap(q) > cap(e.drainBuf) {
			e.drainBuf = q[:0]
		}
		e.mu.Unlock()
	}
}

// waitSyncResize blocks the UI thread up to timeout until w reaches gen (via
// visualGen or a matching/newer receipt) or closes. During the wait it pumps
// only NativeSignal and drains non-reentrant window receipts.
func (e *threadedRenderExecutor) waitSyncResize(w *windowRuntime, gen uint64, timeout time.Duration) bool {
	if w == nil || gen == 0 {
		return true
	}
	deadline := e.now().Add(timeout)
	for {
		if e.signal != nil {
			e.signal.Reset()
		}
		e.drainReceiptsMode(true)
		if w.closed || w.visualGen >= gen || w.lastReceiptGen >= gen {
			return true
		}
		rem := deadline.Sub(e.now())
		if rem <= 0 {
			return false
		}
		if e.signal == nil || !e.signal.WaitOnUIThread(rem) {
			e.drainReceiptsMode(true)
			return w.closed || w.visualGen >= gen || w.lastReceiptGen >= gen
		}
	}
}

// stopWindowBounded marks w closing, wakes the render thread, and waits up to
// timeout using NativeSignal. If the GPU thread is blocked past timeout, the
// slot is marked abandoned so neither thread accesses destroyed native handles.
func (e *threadedRenderExecutor) stopWindowBounded(w *windowRuntime, timeout time.Duration) bool {
	if w == nil {
		return true
	}
	e.mu.Lock()
	slot := e.slots[w]
	if e.stopped || slot == nil || slot.closed || (!e.started && slot.surface == nil) {
		if slot != nil {
			slot.closed = true
			e.removeSlotLocked(slot)
		}
		e.mu.Unlock()
		if frameMetricsEnabled {
			w.metricCloseWindow()
		}
		return true
	}
	slot.closing = true
	e.setSlotPermittedLocked(slot, false)
	var (
		needWake       bool
		revokedGen     uint64
		revokedMetrics renderMetricsSubmit
	)
	if slot.hasPending {
		revoked := slot.pending
		revokedGen = revoked.generation
		revokedMetrics = revoked.metrics
		slot.pending = renderSubmission{}
		slot.hasPending = false
		var rflags receiptFlags
		if revoked.ownFrame() {
			rflags |= receiptOwnFrame
		}
		needWake = e.pushReceiptLocked(renderReceipt{
			window:       revoked.window,
			generation:   revoked.generation,
			submitSeq:    revoked.submitSeq,
			metrics:      revoked.metrics.revokeReceipt(),
			deviceEpoch:  e.deviceEpoch,
			outcome:      renderRevoked,
			flags:        rflags | receiptSlotFreed,
			presentFrame: revoked.presentFrame,
		})
	}
	if !e.stopping {
		e.cmds = append(e.cmds, renderCommand{
			kind: cmdCloseWindow,
			slot: slot,
		})
		e.cond.Signal()
	}
	e.mu.Unlock()
	if frameMetricsEnabled {
		w.metricRevokeSubmission(revokedGen, revokedMetrics, renderRevoked)
	}
	if needWake {
		e.notifyUI(true)
	}

	deadline := e.now().Add(timeout)
	for {
		if e.signal != nil {
			e.signal.Reset()
		}
		e.drainReceiptsMode(true)
		e.mu.Lock()
		closed := slot.closed || e.stopped
		e.mu.Unlock()
		if closed {
			if frameMetricsEnabled {
				w.metricCloseWindow()
			}
			return true
		}
		rem := deadline.Sub(e.now())
		if rem <= 0 {
			break
		}
		if e.signal != nil {
			e.signal.WaitOnUIThread(rem)
		} else {
			time.Sleep(time.Millisecond)
		}
	}

	e.drainReceiptsMode(true)
	e.mu.Lock()
	closed := slot.closed || e.stopped
	var abandonSurf gpuSurface
	if !closed {
		slot.abandoned = true
		e.setSlotPermittedLocked(slot, false)
		abandonSurf = slot.surface
	}
	e.mu.Unlock()
	if !closed && abandonSurf != nil {
		e.retireSurface(abandonSurf, true)
	}
	if frameMetricsEnabled {
		w.metricCloseWindow()
	}
	return closed
}

// waitForReceiptOnUI blocks the UI thread up to timeout until w reaches
// at least gen (via visualGen) or closes, pumping only NativeSignal without
// relying on App.Post.
func (e *threadedRenderExecutor) waitForReceiptOnUI(w *windowRuntime, gen uint64, timeout time.Duration) bool {
	return e.waitSyncResize(w, gen, timeout)
}

func (e *threadedRenderExecutor) loop() {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	defer e.watchdog.stop()
	defer close(e.done)
	defer closeGlyphRasterizer(e.raster)

	if idleProbeEnabled {
		tid := currentOSThreadID()
		idleProbeSetRenderThreadID(tid)
		defer idleProbeClearRenderThreadID(tid)
	}

	if e.onRenderThreadStart != nil {
		e.onRenderThreadStart()
	}

	for {
		e.mu.Lock()
		var (
			hasCmd bool
			cmd    renderCommand
			slot   *renderWindowSlot
			sub    renderSubmission
			epoch  uint64
		)
		for {
			if len(e.cmds) > 0 {
				hasCmd = true
				cmd = e.cmds[0]
				copy(e.cmds, e.cmds[1:])
				e.cmds[len(e.cmds)-1] = renderCommand{}
				e.cmds = e.cmds[:len(e.cmds)-1]
				break
			}
			if e.stopping {
				break
			}
			slot = e.pickNextSlotLocked()
			if slot != nil {
				epoch = e.deviceEpoch
				sub = slot.pending
				slot.pending = renderSubmission{}
				slot.hasPending = false
				slot.inFlight = true
				slot.inFlightGen = sub.generation
				slot.inFlightPermitGen = slot.permitGen
				slot.inFlightSurfaceGen = slot.surfaceGen
				slot.inFlightEpoch = epoch
				slot.inFlightW = sub.width
				slot.inFlightH = sub.height
				slot.skippedRounds = 0
				for _, other := range e.slotList {
					if other != slot && e.slotReadyLocked(other) {
						other.skippedRounds++
					}
				}
				e.schedSeq++
				slot.rrOrder = e.schedSeq
				break
			}
			e.watchdog.markIdle()
			e.cond.Wait()
		}
		e.mu.Unlock()
		if hasCmd || slot != nil {
			e.watchdog.markBusy()
		}

		if hasCmd {
			var stop bool
			withRenderThreadScope(func() {
				stop = e.executeCommand(cmd)
			})
			if stop {
				return
			}
			continue
		}
		if slot == nil {
			return
		}
		withRenderThreadScope(func() {
			e.executeFrame(slot, sub, epoch)
		})
	}
}

func (e *threadedRenderExecutor) slotReadyLocked(s *renderWindowSlot) bool {
	return s.hasPending && s.permitted && !s.suspended && !s.closing && !s.closed && !s.abandoned && s.surface != nil
}

func (e *threadedRenderExecutor) pickNextSlotLocked() *renderWindowSlot {
	var best *renderWindowSlot
	for _, s := range e.slotList {
		if !e.slotReadyLocked(s) {
			continue
		}
		if best == nil || slotHigherPriority(s, best) {
			best = s
		}
	}
	return best
}

func slotHigherPriority(a, b *renderWindowSlot) bool {
	if a.pending.syncResize() != b.pending.syncResize() {
		return a.pending.syncResize()
	}
	aStarved := a.skippedRounds >= 2
	bStarved := b.skippedRounds >= 2
	if aStarved != bStarved {
		return aStarved
	}
	if aStarved && bStarved && a.skippedRounds != b.skippedRounds {
		return a.skippedRounds > b.skippedRounds
	}
	at, bt := a.pending.target, b.pending.target
	if !at.IsZero() && !bt.IsZero() {
		if !at.Equal(bt) {
			return at.Before(bt)
		}
	} else if !at.IsZero() != !bt.IsZero() {
		return !at.IsZero()
	}
	return a.rrOrder < b.rrOrder
}

func (e *threadedRenderExecutor) notifyAbandonedExhausted() {
	if e == nil || e.app == nil {
		return
	}
	err := &GPUError{Stage: GPUStageDeviceLost, Err: fmt.Errorf("gpu: abandoned surfaces exceeded process limit (%d)", gpu.MaxProcessAbandonedSurfaces)}
	e.app.post(func() {
		if e.app.quitting || e.app.shutdownPending {
			return
		}
		e.app.triggerFatalGPU(err, false)
	})
}

func (e *threadedRenderExecutor) retireSurface(surf gpuSurface, abandoned bool) {
	if surf == nil {
		return
	}
	if abandoned {
		if ab, ok := surf.(abandonableSurface); ok {
			ab.Abandon()
		}
		if backendAbandonedExhausted(e.backend) {
			e.notifyAbandonedExhausted()
		}
		return
	}
	surf.Close()
}

func (e *threadedRenderExecutor) slotSurfaceStaleLocked(slot *renderWindowSlot, surfaceGen, epoch uint64) bool {
	return slot.closing || slot.closed || slot.suspended || e.stopping ||
		epoch != e.deviceEpoch ||
		(surfaceGen != 0 && slot.surfaceGen != 0 && surfaceGen != slot.surfaceGen)
}

func (e *threadedRenderExecutor) closeSlotSurface(s *renderWindowSlot) {
	e.mu.Lock()
	surf, abandoned := s.surface, s.abandoned
	s.surface = nil
	e.mu.Unlock()
	s.configured = false
	if surf != nil {
		if !abandoned {
			if rel, ok := surf.(imageReleaser); ok && len(s.hostImages) > 0 {
				rel.releaseImages(s.hostImages)
			}
		}
		e.retireSurface(surf, abandoned)
	}
	s.hostImages = s.hostImages[:0]
	s.nextHostImages = s.nextHostImages[:0]
}

func isGlobalGPUError(err error, backend gpuBackend) bool {
	if err == nil {
		return false
	}
	gpuErr := wrapGPUError(GPUStageSurface, err)
	return isGlobalStartupStage(gpuErr.Stage) || gpuErr.Stage == GPUStageDeviceLost ||
		(backend != nil && (backend.failed() || backendAbandonedOverflow(backend) || backendAbandonedExhausted(backend)))
}

func (e *threadedRenderExecutor) openSlotSurface(slot *renderWindowSlot, surfaceGen uint64, target platform.SurfaceTarget, initialConfig bool, width, height int, epoch, openPermitGen uint64, prefix string) error {
	_, _, err := e.openSlotSurfaceMode(slot, surfaceGen, target, initialConfig, width, height, epoch, openPermitGen, prefix, false)
	return err
}

func (e *threadedRenderExecutor) openSlotSurfaceMode(slot *renderWindowSlot, surfaceGen uint64, target platform.SurfaceTarget, initialConfig bool, width, height int, epoch, openPermitGen uint64, prefix string, batchRecovery bool) (bool, renderReceipt, error) {
	surf, err := e.backend.newSurface(target)
	if err == nil && surf == nil {
		return false, renderReceipt{}, nil
	}
	configured, cfgW, cfgH := false, 0, 0
	if err == nil {
		// Re-check abandonment, teardown, generation, and permit state after
		// newSurface returns; publish before Configure so UI timeouts claim ownership.
		e.mu.Lock()
		abandoned, stale := slot.abandoned, e.slotSurfaceStaleLocked(slot, surfaceGen, epoch)
		var shouldConfigure bool
		if !abandoned && !stale {
			slot.surface, slot.configured, slot.configuredW, slot.configuredH = surf, false, 0, 0
			cfgW, cfgH = width, height
			if slot.hasExpectedSize {
				cfgW, cfgH = slot.expectedW, slot.expectedH
			}
			shouldConfigure = initialConfig && slot.permitted && slot.permitGen == openPermitGen && cfgW > 0 && cfgH > 0
		}
		e.mu.Unlock()
		if abandoned || stale {
			e.retireSurface(surf, abandoned)
			return false, renderReceipt{}, nil
		}
		if shouldConfigure {
			validFn := func() bool {
				e.mu.Lock()
				ok := !slot.abandoned && !e.slotSurfaceStaleLocked(slot, surfaceGen, epoch) &&
					slot.permitted && slot.permitGen == openPermitGen &&
					(!slot.hasExpectedSize || (slot.expectedW == cfgW && slot.expectedH == cfgH))
				e.mu.Unlock()
				return ok
			}
			if cfgErr := e.configureWithValidator(surf, cfgW, cfgH, validFn); cfgErr != nil {
				if !errors.Is(cfgErr, errRevoked) {
					e.mu.Lock()
					abandoned, stale := slot.abandoned, e.slotSurfaceStaleLocked(slot, surfaceGen, epoch)
					if slot.surface == surf {
						slot.surface = nil
					}
					e.mu.Unlock()
					if abandoned || stale {
						e.retireSurface(surf, abandoned)
						return false, renderReceipt{}, nil
					}
					err = cfgErr
					surf.Close()
					surf = nil
				}
			} else {
				configured = true
			}
		}
	}
	if err != nil {
		devFailed := e.backend.failed()
		abandonedOver := backendAbandonedOverflow(e.backend) || backendAbandonedExhausted(e.backend)
		globalErr := isGlobalGPUError(err, e.backend)
		e.mu.Lock()
		var revokedNeedWake, revokedAny bool
		if epoch == e.deviceEpoch && (surfaceGen == 0 || slot.surfaceGen == surfaceGen) {
			revokedAny = slot.hasPending
			revokedNeedWake = e.revokePendingReceiptLocked(slot, epoch)
		}
		if slot.abandoned && !devFailed && !abandonedOver && !globalErr {
			e.mu.Unlock()
			e.notifyUI(revokedNeedWake)
			return false, renderReceipt{}, nil
		}
		var wrapped error
		var ge *GPUError
		if errors.As(err, &ge) {
			wrapped = err
		} else {
			wrapped = fmt.Errorf("%s: %w", prefix, err)
		}
		rec := renderReceipt{
			window: slot.window, surfaceGen: surfaceGen, deviceEpoch: epoch, outcome: renderFailed,
			flags: failureReceiptFlags(devFailed, abandonedOver), err: wrapped,
		}
		if batchRecovery {
			e.mu.Unlock()
			if revokedAny {
				e.notifyUI(revokedNeedWake)
			}
			if globalErr {
				return false, renderReceipt{}, wrapped
			}
			return false, rec, wrapped
		}
		needWake := e.pushReceiptLocked(rec) || revokedNeedWake
		e.mu.Unlock()
		e.notifyUI(needWake)
		return false, renderReceipt{}, wrapped
	}
	e.mu.Lock()
	if slot.abandoned || e.slotSurfaceStaleLocked(slot, surfaceGen, epoch) {
		abandoned := slot.abandoned
		if slot.surface == surf {
			slot.surface = nil
		}
		e.mu.Unlock()
		e.retireSurface(surf, abandoned)
		return false, renderReceipt{}, nil
	}
	if configured {
		slot.configured, slot.configuredW, slot.configuredH = true, cfgW, cfgH
	}
	if batchRecovery {
		e.mu.Unlock()
		return true, renderReceipt{}, nil
	}
	needWake := surfaceGen != 0 && e.pushReceiptLocked(renderReceipt{
		window: slot.window, surfaceGen: surfaceGen, deviceEpoch: epoch, flags: receiptSurfaceReady, outcome: renderPresented,
	})
	e.mu.Unlock()
	if needWake {
		e.notifyUI(true)
	}
	return true, renderReceipt{}, nil
}

func (e *threadedRenderExecutor) prepareOpenSurfaceCmd(cmd renderCommand) (epoch, permitGen uint64, ok bool) {
	slot := cmd.slot
	e.mu.Lock()
	epoch = cmd.deviceEpoch
	if epoch == 0 {
		epoch = e.deviceEpoch
	}
	if slot != nil && !slot.abandoned && !e.slotSurfaceStaleLocked(slot, cmd.surfaceGen, epoch) && e.backend != nil {
		permitGen = slot.permitGen
		ok = true
	}
	e.mu.Unlock()
	return epoch, permitGen, ok
}

func (e *threadedRenderExecutor) executeCommand(cmd renderCommand) (stop bool) {
	switch cmd.kind {
	case cmdCreateSurface:
		if epoch, permitGen, ok := e.prepareOpenSurfaceCmd(cmd); ok {
			e.openSlotSurface(cmd.slot, cmd.surfaceGen, cmd.target, cmd.initialConfig, cmd.width, cmd.height, epoch, permitGen, "ui: gpu surface")
		}

	case cmdRecreateSurface:
		if epoch, permitGen, ok := e.prepareOpenSurfaceCmd(cmd); ok {
			e.closeSlotSurface(cmd.slot)
			flushRenderTransaction()
			e.openSlotSurface(cmd.slot, cmd.surfaceGen, cmd.target, cmd.initialConfig, cmd.width, cmd.height, epoch, permitGen, "ui: recreate GPU surface")
		}

	case cmdDropSurface:
		slot := cmd.slot
		e.mu.Lock()
		drop := slot != nil && !slot.closed && !e.stopping &&
			(cmd.surfaceGen == 0 || slot.surfaceGen == cmd.surfaceGen)
		e.mu.Unlock()
		if drop {
			e.closeSlotSurface(slot)
			flushRenderTransaction()
		}

	case cmdCloseWindow:
		slot := cmd.slot
		if slot != nil {
			e.closeSlotSurface(slot)
			flushRenderTransaction()
		}
		e.mu.Lock()
		if slot != nil {
			slot.closed = true
			e.removeSlotLocked(slot)
		}
		var needWake bool
		if slot != nil || cmd.releaseDestroy != nil {
			var w *windowRuntime
			if slot != nil {
				w = slot.window
			}
			var rflags receiptFlags
			if slot != nil {
				rflags |= receiptWindowClosed
			}
			needWake = e.pushReceiptLocked(renderReceipt{
				window:         w,
				deviceEpoch:    e.deviceEpoch,
				outcome:        renderRevoked,
				flags:          rflags,
				releaseDestroy: cmd.releaseDestroy,
			})
		}
		e.mu.Unlock()
		e.notifyUI(needWake)

	case cmdResetDevice:
		e.mu.Lock()
		slots := slices.Clone(e.slotList)
		e.mu.Unlock()
		for _, s := range slots {
			e.closeSlotSurface(s)
		}
		if e.backend != nil {
			e.backend.reset()
		}
		flushRenderTransaction()

	case cmdRecoverGPU:
		e.mu.Lock()
		slots := slices.Clone(e.slotList)
		e.mu.Unlock()
		for _, s := range slots {
			e.closeSlotSurface(s)
		}
		if e.backend != nil {
			e.backend.reset()
			if backendAbandonedExhausted(e.backend) {
				e.notifyAbandonedExhausted()
				flushRenderTransaction()
				break
			}
			if cmd.hasOpenOpts {
				if cb, ok := e.backend.(configurableGPUBackend); ok {
					cb.setOpenOptions(cmd.openOpts)
				}
			}
			type openedRecoverySlot struct {
				slot       *renderWindowSlot
				surfaceGen uint64
			}
			var (
				openedSlots    []openedRecoverySlot
				failedReceipts []renderReceipt
				globalFailed   bool
			)
			for _, snap := range cmd.targets {
				e.mu.Lock()
				slot := e.slots[snap.window]
				var openPermitGen uint64
				skip := slot == nil || slot.abandoned || e.slotSurfaceStaleLocked(slot, snap.surfaceGen, cmd.deviceEpoch)
				if !skip {
					openPermitGen = slot.permitGen
				}
				e.mu.Unlock()
				if skip {
					continue
				}
				opened, localRec, err := e.openSlotSurfaceMode(slot, snap.surfaceGen, snap.target, false, 0, 0, cmd.deviceEpoch, openPermitGen, "ui: recreate GPU surface", true)
				if err != nil {
					if isGlobalGPUError(err, e.backend) {
						globalFailed = true
						// Device failed to open globally: roll back surfaces opened
						// earlier in this command, revoke pending frames across matching
						// same-epoch targets, and report one App-scoped failure keyed by
						// cmd.deviceEpoch.
						for _, os := range openedSlots {
							e.closeSlotSurface(os.slot)
						}
						devFailed := e.backend.failed()
						abandonedOver := backendAbandonedOverflow(e.backend) || backendAbandonedExhausted(e.backend)
						e.mu.Lock()
						needWake := false
						emitted := false
						for _, os := range openedSlots {
							if os.slot.surfaceGen == os.surfaceGen && cmd.deviceEpoch == e.deviceEpoch {
								os.slot.suspended = true
							}
						}
						if !e.stopping && cmd.deviceEpoch == e.deviceEpoch {
							for _, rest := range cmd.targets {
								if rs := e.slots[rest.window]; rs != nil && (rest.surfaceGen == 0 || rs.surfaceGen == rest.surfaceGen) {
									if rs.hasPending {
										emitted = true
									}
									if e.revokePendingReceiptLocked(rs, cmd.deviceEpoch) {
										needWake = true
									}
								}
							}
							if e.pushReceiptLocked(renderReceipt{
								window:      nil,
								deviceEpoch: cmd.deviceEpoch,
								outcome:     renderFailed,
								flags:       failureReceiptFlags(devFailed, abandonedOver),
								err:         err,
							}) {
								needWake = true
							}
							emitted = true
						}
						e.mu.Unlock()
						if emitted {
							e.notifyUI(needWake)
						}
						break
					}
					if localRec.outcome == renderFailed {
						failedReceipts = append(failedReceipts, localRec)
					}
					continue
				}
				if opened {
					openedSlots = append(openedSlots, openedRecoverySlot{slot: slot, surfaceGen: snap.surfaceGen})
				}
			}
			if !globalFailed && (len(openedSlots) > 0 || len(failedReceipts) > 0) {
				e.mu.Lock()
				needWake := false
				pushed := false
				for _, os := range openedSlots {
					if !os.slot.abandoned && !e.slotSurfaceStaleLocked(os.slot, os.surfaceGen, cmd.deviceEpoch) && os.surfaceGen != 0 {
						pushed = true
						if e.pushReceiptLocked(renderReceipt{
							window:      os.slot.window,
							surfaceGen:  os.surfaceGen,
							deviceEpoch: cmd.deviceEpoch,
							flags:       receiptSurfaceReady,
							outcome:     renderPresented,
						}) {
							needWake = true
						}
					}
				}
				for _, rec := range failedReceipts {
					if fs := e.slots[rec.window]; fs != nil && !fs.abandoned && !e.slotSurfaceStaleLocked(fs, rec.surfaceGen, cmd.deviceEpoch) {
						pushed = true
						if e.pushReceiptLocked(rec) {
							needWake = true
						}
					}
				}
				e.mu.Unlock()
				if pushed {
					e.notifyUI(needWake)
				}
			}
		}
		flushRenderTransaction()

	case cmdScreenshot:
		var (
			img *image.RGBA
			err error
		)
		sb, hasShot := e.backend.(screenshotBackend)
		if !hasShot {
			err = fmt.Errorf("%w: %w", ErrNoRenderer, &GPUError{Stage: GPUStageLibrary, Err: ErrNoRenderer})
		} else {
			img, err = sb.renderImage(cmd.scene, e.raster)
			if cmd.scene != nil && len(cmd.scene.Images) > 0 {
				var active []uint64
				e.mu.Lock()
				for _, s := range e.slotList {
					if len(s.hostImages) > 0 {
						active = append(active, s.hostImages...)
					}
				}
				e.mu.Unlock()
				var retired []uint64
				for _, im := range cmd.scene.Images {
					if im.Host && im.Src != nil && !slices.Contains(active, im.Key) && !slices.Contains(retired, im.Key) {
						retired = append(retired, im.Key)
					}
				}
				if len(retired) > 0 {
					sb.releaseImages(retired)
				}
			}
		}
		if cmd.onShotDone != nil {
			e.mu.Lock()
			needWake := e.pushReceiptLocked(renderReceipt{
				window:     cmd.window,
				onShotDone: cmd.onShotDone,
				shotImage:  img,
				shotErr:    err,
			})
			e.mu.Unlock()
			e.notifyUI(needWake)
		}

	case cmdShutdown:
		e.mu.Lock()
		slots := slices.Clone(e.slotList)
		remCmds := e.cmds
		e.cmds = nil
		var pendingReceipts []renderReceipt
		for _, s := range slots {
			s.closing = true
			e.setSlotPermittedLocked(s, false)
			if s.hasPending {
				revoked := s.pending
				s.pending = renderSubmission{}
				s.hasPending = false
				var rflags receiptFlags
				if revoked.ownFrame() {
					rflags |= receiptOwnFrame
				}
				pendingReceipts = append(pendingReceipts, renderReceipt{
					window:       revoked.window,
					generation:   revoked.generation,
					submitSeq:    revoked.submitSeq,
					metrics:      revoked.metrics.revokeReceipt(),
					deviceEpoch:  e.deviceEpoch,
					outcome:      renderRevoked,
					flags:        rflags | receiptSlotFreed,
					presentFrame: revoked.presentFrame,
				})
			}
		}
		e.mu.Unlock()

		for _, s := range slots {
			e.closeSlotSurface(s)
		}
		if e.backend != nil {
			e.backend.reset()
		}
		flushRenderTransaction()

		e.mu.Lock()
		for _, s := range slots {
			s.closed = true
			e.removeSlotLocked(s)
		}
		for _, rc := range remCmds {
			switch rc.kind {
			case cmdCloseWindow:
				var w *windowRuntime
				if rc.slot != nil {
					w = rc.slot.window
				}
				if rc.slot != nil || rc.releaseDestroy != nil {
					var rflags receiptFlags
					if rc.slot != nil {
						rflags |= receiptWindowClosed
					}
					pendingReceipts = append(pendingReceipts, renderReceipt{
						window:         w,
						deviceEpoch:    e.deviceEpoch,
						outcome:        renderRevoked,
						flags:          rflags,
						releaseDestroy: rc.releaseDestroy,
					})
				}
			case cmdScreenshot:
				if rc.onShotDone != nil {
					pendingReceipts = append(pendingReceipts, renderReceipt{
						window:     rc.window,
						onShotDone: rc.onShotDone,
						shotErr:    errRevoked,
					})
				}
			}
		}
		for _, entry := range e.pendingDestroyReleases {
			if entry.window != nil || entry.release != nil {
				var rflags receiptFlags
				if entry.window != nil {
					rflags |= receiptWindowClosed
				}
				pendingReceipts = append(pendingReceipts, renderReceipt{
					window:         entry.window,
					deviceEpoch:    e.deviceEpoch,
					outcome:        renderRevoked,
					flags:          rflags,
					releaseDestroy: entry.release,
				})
			}
		}
		e.pendingDestroyReleases = nil
		if len(pendingReceipts) > 0 {
			e.receipts = append(e.receipts, pendingReceipts...)
		}
		e.stopped = true
		cbs := e.shutdownCallbacks
		e.shutdownCallbacks = nil
		if cmd.onDone != nil {
			cbs = append(cbs, cmd.onDone)
		}
		if len(cbs) > 0 {
			e.receipts = append(e.receipts, renderReceipt{
				onShutdownDone: func() {
					for _, cb := range cbs {
						if cb != nil {
							cb()
						}
					}
				},
			})
		}
		needWake := len(e.receipts) > 0 && e.app != nil
		if needWake {
			e.uiDrainScheduled = true
		}
		e.mu.Unlock()
		if e.signal != nil {
			e.signal.Signal()
		}
		if needWake && e.app != nil {
			e.app.post(e.postDrain)
		}
		return true
	}
	return false
}

func (e *threadedRenderExecutor) slotFrameValidLocked(slot *renderWindowSlot, w, h int) bool {
	return slot.permitted && !slot.suspended && !slot.closing && !slot.closed && !slot.abandoned && !e.stopping &&
		slot.permitGen == slot.inFlightPermitGen &&
		slot.surfaceGen == slot.inFlightSurfaceGen &&
		e.deviceEpoch == slot.inFlightEpoch &&
		(!slot.hasExpectedSize || (slot.expectedW == w && slot.expectedH == h)) &&
		(!slot.hasPending || (slot.pending.width == w && slot.pending.height == h)) &&
		slot.surface != nil
}

func (e *threadedRenderExecutor) slotFrameStillValid(slot *renderWindowSlot) bool {
	e.mu.Lock()
	valid := e.slotFrameValidLocked(slot, slot.inFlightW, slot.inFlightH)
	e.mu.Unlock()
	return valid
}

func (e *threadedRenderExecutor) isFrameStillValid(slot *renderWindowSlot, sub renderSubmission) bool {
	e.mu.Lock()
	valid := e.slotFrameValidLocked(slot, sub.width, sub.height)
	e.mu.Unlock()
	return valid
}

func (e *threadedRenderExecutor) configureWithValidator(surf gpuSurface, w, h int, valid func() bool) error {
	vs, hasVS := surf.(validatingSurface)
	if hasVS && valid != nil {
		vs.SetNextValidator(valid)
	}
	err := withRenderConfigureScope(func() error { return surf.Configure(w, h) })
	if hasVS && valid != nil {
		vs.SetNextValidator(nil)
	}
	return surfaceRenderError(err)
}

func (e *threadedRenderExecutor) executeFrame(slot *renderWindowSlot, sub renderSubmission, epoch uint64) {
	var (
		outcome           = renderRevoked
		renderErr         error
		deviceFailed      bool
		abandonedOverflow bool
		acquireStalled    bool
		metricsRec        renderMetricsReceipt
	)
	e.mu.Lock()
	slotGen := slot.inFlightSurfaceGen
	e.mu.Unlock()

	if e.isFrameStillValid(slot, sub) {
		winID := ""
		if sub.window != nil {
			winID = sub.window.id
		}
		driver, presentMode := "unknown", "FIFO"
		if db, ok := e.backend.(diagnosticsBackend); ok {
			driver, presentMode = db.renderDiagnostics()
		}
		e.watchdog.setTarget(winID, driver, presentMode)

		surf := slot.surface
		renderStart := e.metricStartRender(sub.metrics, surf)
		configOK := true
		if sub.width <= 0 || sub.height <= 0 {
			if slot.configured {
				if err := e.configureWithValidator(surf, 0, 0, slot.validFn); err != nil {
					outcome = outcomeForError(err)
					renderErr = err
					deviceFailed = outcome == renderFailed && e.backend != nil && e.backend.failed()
					abandonedOverflow = outcome == renderFailed && (backendAbandonedOverflow(e.backend) || backendAbandonedExhausted(e.backend))
				} else {
					outcome = renderSkipped
					slot.configured = false
					slot.configuredW = 0
					slot.configuredH = 0
				}
			} else {
				outcome = renderSkipped
			}
			configOK = false
			metricsRec = e.metricFinishRender(sub.metrics, renderStart)
		} else if !slot.configured || slot.configuredW != sub.width || slot.configuredH != sub.height {
			if err := e.configureWithValidator(surf, sub.width, sub.height, slot.validFn); err != nil {
				outcome = outcomeForError(err)
				renderErr = err
				deviceFailed = outcome == renderFailed && e.backend != nil && e.backend.failed()
				abandonedOverflow = outcome == renderFailed && (backendAbandonedOverflow(e.backend) || backendAbandonedExhausted(e.backend))
				configOK = false
				metricsRec = e.metricFinishRender(sub.metrics, renderStart)
			} else {
				slot.configured = true
				slot.configuredW = sub.width
				slot.configuredH = sub.height
			}
		}
		if configOK && e.isFrameStillValid(slot, sub) {
			ps, hasPS := surf.(presentationSurface)
			if sub.presentFrame != nil && hasPS {
				ps.SetNextPresentation(sub.presentFrame)
			}
			vs, hasVS := surf.(validatingSurface)
			if hasVS && slot.validFn != nil {
				vs.SetNextValidator(slot.validFn)
			}
			fs := beginSurfaceFrameID(surf, sub.surfaceFrameID())
			as := beginSurfaceAcquireTrack(surf, decodeAcquireStall100us(sub.acquireStall100us))
			renderErr = e.renderSceneMeasured(slot, surf, sub.scene, sub.hasExitGhosts(), sub.metrics)
			flushRenderTransaction()
			acquireStalled = finishSurfaceAcquireTrack(as)
			endSurfaceFrameID(fs)
			if hasVS && slot.validFn != nil {
				vs.SetNextValidator(nil)
			}
			if sub.presentFrame != nil && hasPS {
				ps.SetNextPresentation(nil)
			}
			outcome = outcomeForError(renderErr)
			if idleProbeEnabled && outcome == renderPresented {
				idleProbeRecordWSIPresent()
			}
			deviceFailed = outcome == renderFailed && e.backend != nil && e.backend.failed()
			abandonedOverflow = outcome == renderFailed && (backendAbandonedOverflow(e.backend) || backendAbandonedExhausted(e.backend))
			if outcome != renderRevoked {
				metricsRec = e.metricFinishRender(sub.metrics, renderStart)
			}
		}
	}
	if outcome == renderRevoked {
		// Invalidate cached size while keeping slot.configured for zero-size cleanup.
		slot.configuredW, slot.configuredH = 0, 0
		if frameMetricsEnabled {
			metricsRec = sub.metrics.revokeReceipt()
		}
	}

	e.mu.Lock()
	slot.inFlight = false
	slot.inFlightGen = 0
	slot.inFlightPermitGen = 0
	slot.inFlightSurfaceGen = 0
	slot.inFlightEpoch = 0
	slotFreed := !slot.hasPending
	rflags := failureReceiptFlags(deviceFailed, abandonedOverflow)
	if sub.ownFrame() {
		rflags |= receiptOwnFrame
	}
	if slotFreed {
		rflags |= receiptSlotFreed
	}
	if acquireStalled {
		rflags |= receiptAcquireStalled
	}
	needWake := e.pushReceiptLocked(renderReceipt{
		window:       sub.window,
		generation:   sub.generation,
		submitSeq:    sub.submitSeq,
		metrics:      metricsRec,
		surfaceGen:   slotGen,
		deviceEpoch:  epoch,
		outcome:      outcome,
		flags:        rflags,
		err:          renderErr,
		presentFrame: sub.presentFrame,
	})
	e.mu.Unlock()

	e.notifyUI(needWake)
	if backendAbandonedExhausted(e.backend) {
		e.notifyAbandonedExhausted()
	}
}

func (e *threadedRenderExecutor) renderScene(slot *renderWindowSlot, surf gpuSurface, sc *scene.Scene, hasExitGhosts bool) error {
	return e.renderSceneWith(slot, surf, sc, hasExitGhosts, func() error {
		return surf.Render(sc, e.raster)
	})
}

func (e *threadedRenderExecutor) renderSceneWith(slot *renderWindowSlot, surf gpuSurface, sc *scene.Scene, hasExitGhosts bool, run func() error) error {
	rel, hasRel := surf.(imageReleaser)
	if !hasRel || sc == nil || (len(slot.hostImages) == 0 && len(sc.Images) == 0 && !hasExitGhosts) {
		return run()
	}
	next := slot.nextHostImages[:0]
	for _, im := range sc.Images {
		if im.Host && !slices.Contains(next, im.Key) {
			next = append(next, im.Key)
		}
	}
	err := run()
	var retired []uint64
	for _, key := range slot.hostImages {
		if !slices.Contains(next, key) {
			retired = append(retired, key)
		}
	}
	if len(retired) > 0 {
		rel.releaseImages(retired)
	}
	slot.hostImages, slot.nextHostImages = next, slot.hostImages[:0]
	return err
}
