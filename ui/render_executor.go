package ui

import (
	"errors"
	"image"
	"slices"
	"sync/atomic"
	"time"

	"github.com/linuxsong/ambi/internal/gpu"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/scene"
)

type renderSubmission struct {
	window                *windowRuntime
	generation            uint64
	submitID              uint64
	acquireStallThreshold time.Duration
	metrics               renderMetricsSubmit
	scene                 *scene.Scene
	hosts                 []platform.HostSpec
	width, height         int
	target                time.Time
	syncResize            bool
	hasExitGhosts         bool
	ownFrame              bool
	signal                time.Time
	presentFrame          platform.PresentationFrame
}

type renderOutcome uint8

const (
	renderPresented renderOutcome = iota
	renderSkipped
	renderOccluded
	renderReplaced
	renderRevoked
	renderFailed
)

type renderReceipt struct {
	window            *windowRuntime
	generation        uint64
	submitID          uint64
	metrics           renderMetricsReceipt
	surfaceGen        uint64
	deviceEpoch       uint64
	outcome           renderOutcome
	surfaceReady      bool
	ownFrame          bool
	slotFreed         bool
	deviceFailed      bool
	abandonedOverflow bool
	alreadyReported   bool
	windowClosed      bool
	acquireStalled    bool
	err               error
	presentFrame      platform.PresentationFrame
	releaseDestroy    func()
	onShutdownDone    func()
	onShotDone        func(*image.RGBA, error)
	shotImage         *image.RGBA
	shotErr           error
}

type windowTargetSnapshot struct {
	window     *windowRuntime
	surfaceGen uint64
	target     platform.SurfaceTarget
}

type renderExecutor interface {
	submit(s renderSubmission, timing *gpu.RenderTiming) bool
	pendingFull(w *windowRuntime) bool
	hasFrameActive(w *windowRuntime, gen uint64, width, height int) bool
	promoteSyncResize(w *windowRuntime, gen uint64, width, height int)
	updateWindowSize(w *windowRuntime, width, height int)
	revokeWindow(w *windowRuntime)
	deferConfigure() bool
	registerWindow(w *windowRuntime, target platform.SurfaceTarget)
	closeWindow(w *windowRuntime, releaseDestroy func())
	recoverDevice(targets []windowTargetSnapshot)
	resetDevice()
	renderScreenshot(w *windowRuntime, sc *scene.Scene, done func(*image.RGBA, error))
	waitSyncResize(w *windowRuntime, gen uint64, timeout time.Duration) bool
	stopWindowBounded(w *windowRuntime, timeout time.Duration) bool
	shutdown(onDone func())
	shutdownStopped() bool
}

type abandonableSurface interface {
	Abandon()
}

type presentationSurface interface {
	SetNextPresentation(platform.PresentationFrame)
}

type validatingSurface interface {
	SetNextValidator(func() bool)
}

type imageReleaser interface {
	releaseImages([]uint64)
}

type frameIDSurface interface {
	SetNextFrame(uint64)
}

type acquireStallSurface interface {
	SetAcquireStallThreshold(time.Duration)
	AcquireStalled() bool
}

var nextPresentationSubmitID atomic.Uint64

func beginSurfaceFrameID(surf any, submitID uint64) frameIDSurface {
	if submitID == 0 {
		return nil
	}
	fs, ok := surf.(frameIDSurface)
	if !ok {
		return nil
	}
	fs.SetNextFrame(submitID)
	return fs
}

func endSurfaceFrameID(fs frameIDSurface) {
	if fs != nil {
		fs.SetNextFrame(0)
	}
}

func beginSurfaceAcquireTrack(surf any, threshold time.Duration) acquireStallSurface {
	if threshold <= 0 {
		return nil
	}
	as, ok := surf.(acquireStallSurface)
	if !ok {
		return nil
	}
	as.SetAcquireStallThreshold(threshold)
	return as
}

func finishSurfaceAcquireTrack(as acquireStallSurface) bool {
	if as == nil {
		return false
	}
	stalled := as.AcquireStalled()
	as.SetAcquireStallThreshold(0)
	return stalled
}

func (w *windowRuntime) expectsPresentationFeedback() bool {
	return w != nil && w.trayPanel == nil && w.plat != nil && w.plat.Target().Binder != nil
}

func (w *windowRuntime) nextSubmitID() uint64 {
	if !w.expectsPresentationFeedback() {
		return 0
	}
	return nextPresentationSubmitID.Add(1)
}

func (w *windowRuntime) acquireStallThreshold() time.Duration {
	if w == nil || w.trayPanel != nil || w.plat == nil || w.display.Interval <= 0 || w.expectsPresentationFeedback() {
		return 0
	}
	return w.display.Interval / 2
}

var errRevoked = errors.New("ui: presentation revoked")

func surfaceRenderError(err error) error {
	switch {
	case errors.Is(err, gpu.ErrOccluded):
		return errOccluded
	case errors.Is(err, gpu.ErrRevoked):
		return errRevoked
	case errors.Is(err, gpu.ErrSkipped):
		return errSkipped
	}
	return err
}

type inlineRenderExecutor struct{}

func (w *windowRuntime) submission(f *frame) renderSubmission {
	width, height := w.surfaceSize()
	target := w.frameTime
	if !w.display.Target.IsZero() {
		target = w.display.Target
	}
	submitID := w.nextSubmitID()
	acquireThreshold := w.acquireStallThreshold()
	var metrics renderMetricsSubmit
	if frameMetricsEnabled {
		if submitID != 0 {
			metrics = w.metricSubmissionWithID(submitID)
		} else {
			metrics = w.metricSubmissionInit()
			submitID = metrics.submitIDValue()
		}
	}
	return renderSubmission{
		window: w, generation: f.gen, submitID: submitID, acquireStallThreshold: acquireThreshold,
		metrics: metrics, scene: f.scene, hosts: f.hostSpecs,
		width: width, height: height, target: target, syncResize: w.syncResizePending,
		hasExitGhosts: len(f.exitGhosts()) != 0,
	}
}

// render runs synchronously on the caller's UI thread. The receipt identifies
// the submission independently of changes to the window during the attempt.
func (inlineRenderExecutor) render(s renderSubmission, timing *gpu.RenderTiming) renderReceipt {
	w := s.window
	var epoch uint64
	if w.app != nil {
		epoch = w.app.deviceEpoch
	}
	receipt := renderReceipt{window: w, generation: s.generation, submitID: s.submitID, metrics: s.metrics.revokeReceipt(), surfaceGen: w.surfaceGen, deviceEpoch: epoch, ownFrame: s.ownFrame}
	if w.surfaceConfigPending {
		if err := w.applySurfaceSize(s.width, s.height); err != nil {
			receipt.err = err
			receipt.outcome = outcomeForError(err)
			if receipt.outcome == renderFailed && w.app != nil && w.app.gpu != nil {
				receipt.deviceFailed = w.app.gpu.failed()
				receipt.abandonedOverflow = w.app.backendAbandonedOverflow()
			}
			return receipt
		}
	}
	var (
		pc platform.PresentationController
		pf platform.PresentationFrame
	)
	if ctrl, ok := w.plat.(platform.PresentationController); ok {
		pc = ctrl
		pf = pc.PreparePresent()
		if ps, ok := w.surface.(presentationSurface); ok {
			ps.SetNextPresentation(pf)
		}
	}
	var endHosts func(bool)
	if len(w.lastHosts) > 0 {
		if syncer, ok := w.plat.(platform.HostFrameSync); ok {
			endHosts = syncer.BeginHostFrame(w.hostSpecsForFrame(s.hosts))
		}
	}
	fs := beginSurfaceFrameID(w.surface, s.submitID)
	as := beginSurfaceAcquireTrack(w.surface, s.acquireStallThreshold)
	receipt.err = w.renderHostScene(s, timing)
	receipt.acquireStalled = finishSurfaceAcquireTrack(as)
	endSurfaceFrameID(fs)
	receipt.outcome = outcomeForError(receipt.err)
	if idleProbeEnabled && receipt.outcome == renderPresented {
		idleProbeRecordWSIPresent()
	}
	if receipt.outcome == renderFailed && w.app != nil && w.app.gpu != nil {
		receipt.deviceFailed = w.app.gpu.failed()
		receipt.abandonedOverflow = w.app.backendAbandonedOverflow()
	}
	if endHosts != nil {
		endHosts(receipt.err == nil)
	}
	if pc != nil {
		if ps, ok := w.surface.(presentationSurface); ok {
			ps.SetNextPresentation(nil)
		}
		pc.CompletePresent(pf, receipt.err == nil)
	}
	return receipt
}

func outcomeForError(err error) renderOutcome {
	switch {
	case err == nil:
		return renderPresented
	case errors.Is(err, errRevoked):
		return renderRevoked
	case errors.Is(err, errOccluded):
		return renderOccluded
	case errors.Is(err, errSkipped):
		return renderSkipped
	default:
		return renderFailed
	}
}

func (e inlineRenderExecutor) submit(s renderSubmission, timing *gpu.RenderTiming) bool {
	receipt := e.render(s, timing)
	rejected := receipt.err != nil && s.window.surfaceConfigPending
	if frameMetricsEnabled {
		if rejected {
			s.window.metricSubmissionRejected()
		}
		s.window.metricSurfaceEnd(timing, s.submitID, s.signal, receipt.err)
		receipt.metrics = s.window.metricInlineReceipt(timing, s.metrics, receipt.outcome)
	}
	s.window.applyRenderReceipt(receipt, s.ownFrame)
	return !rejected
}

func (inlineRenderExecutor) pendingFull(*windowRuntime) bool                       { return false }
func (inlineRenderExecutor) hasFrameActive(*windowRuntime, uint64, int, int) bool  { return false }
func (inlineRenderExecutor) promoteSyncResize(*windowRuntime, uint64, int, int)    {}
func (inlineRenderExecutor) updateWindowSize(*windowRuntime, int, int)             {}
func (inlineRenderExecutor) revokeWindow(*windowRuntime)                           {}
func (inlineRenderExecutor) deferConfigure() bool                                  { return false }
func (inlineRenderExecutor) registerWindow(*windowRuntime, platform.SurfaceTarget) {}
func (inlineRenderExecutor) closeWindow(w *windowRuntime, releaseDestroy func()) {
	if w.surface != nil {
		w.surface.Close()
		w.surface = nil
	}
	if releaseDestroy != nil {
		releaseDestroy()
	}
	if frameMetricsEnabled && w != nil {
		w.metricCloseWindow()
	}
}
func (inlineRenderExecutor) recoverDevice([]windowTargetSnapshot) {}
func (inlineRenderExecutor) resetDevice()                         {}
func (inlineRenderExecutor) waitSyncResize(*windowRuntime, uint64, time.Duration) bool {
	return true
}
func (inlineRenderExecutor) stopWindowBounded(w *windowRuntime, _ time.Duration) bool {
	if w != nil && w.surface != nil {
		w.surface.Close()
		w.surface = nil
	}
	if frameMetricsEnabled && w != nil {
		w.metricCloseWindow()
	}
	return true
}
func (inlineRenderExecutor) renderScreenshot(w *windowRuntime, sc *scene.Scene, done func(*image.RGBA, error)) {
	if done == nil {
		return
	}
	img, err := renderOffscreenScene(w.app, sc)
	w.releaseShotTextures(sc)
	done(img, err)
}
func (inlineRenderExecutor) shutdown(onDone func()) {
	if onDone != nil {
		onDone()
	}
}
func (inlineRenderExecutor) shutdownStopped() bool { return true }

// hostSpecsForFrame returns specs updated with the latest Disabled and Focus
// flags from w.lastHosts so re-submitting an older presented frame cannot
// overwrite an out-of-band modal block or unblock pushed via SyncHosts.
func (w *windowRuntime) hostSpecsForFrame(specs []platform.HostSpec) []platform.HostSpec {
	if len(specs) == 0 || len(w.lastHosts) == 0 {
		return specs
	}
	var merged []platform.HostSpec
	for i := range specs {
		j := slices.IndexFunc(w.lastHosts, func(cur platform.HostSpec) bool {
			return cur.ID == specs[i].ID
		})
		if j < 0 {
			continue
		}
		cur := w.lastHosts[j]
		if specs[i].Disabled == cur.Disabled && specs[i].Focus == cur.Focus {
			continue
		}
		if merged == nil {
			merged = slices.Clone(specs)
		}
		merged[i].Disabled = cur.Disabled
		merged[i].Focus = cur.Focus
	}
	if merged != nil {
		return merged
	}
	return specs
}

func (w *windowRuntime) beginHostFrameForSubmit(s renderSubmission) {
	w.hostLatestGen = s.generation
	if len(w.lastHosts) == 0 || w.plat == nil {
		return
	}
	if syncer, ok := w.plat.(platform.HostFrameSync); ok {
		epoch := w.hostSyncEpoch
		if end := syncer.BeginHostFrame(w.hostSpecsForFrame(s.hosts)); end != nil {
			w.storeHostFrame(s.generation, epoch, end)
		}
	}
}

func (w *windowRuntime) storeHostFrame(gen, epoch uint64, end func(bool)) {
	idx := -1
	for i := range w.hostFrames {
		if w.hostFrames[i].gen == gen || (w.hostFrames[i].end == nil && idx < 0) {
			idx = i
			if w.hostFrames[i].gen == gen {
				break
			}
		}
	}
	if idx < 0 {
		if w.hostFrames[0].gen <= w.hostFrames[1].gen {
			idx = 0
		} else {
			idx = 1
		}
	}
	w.hostFrames[idx] = pendingHostFrame{gen: gen, epoch: epoch, end: end}
}

func (w *windowRuntime) discardHostFrame(gen uint64) {
	for i := range w.hostFrames {
		if w.hostFrames[i].gen == gen {
			w.hostFrames[i] = pendingHostFrame{}
		}
	}
}

func (w *windowRuntime) completeHostFrame(gen uint64, outcome renderOutcome) {
	var pf pendingHostFrame
	for i := range w.hostFrames {
		if w.hostFrames[i].gen == gen {
			pf = w.hostFrames[i]
			w.hostFrames[i] = pendingHostFrame{}
			break
		}
	}
	if pf.end == nil || outcome == renderReplaced || gen < w.hostLatestGen {
		return
	}
	if pf.epoch != w.hostSyncEpoch {
		pf.end(false)
		return
	}
	pf.end(outcome == renderPresented)
}

// invalidateHostFrames cancels in-flight host frame completions when an
// out-of-band SyncHosts (such as modal block/unblock) supersedes their
// captured HostSpecs. Each pending callback receives false immediately so
// platform transactions (e.g. CATransaction) remain balanced without
// overwriting the newer Disabled/Focus state.
func (w *windowRuntime) invalidateHostFrames() {
	pending := w.hostFrames
	w.hostFrames = [2]pendingHostFrame{}
	for _, pf := range pending {
		if pf.end != nil {
			pf.end(false)
		}
	}
}

func (w *windowRuntime) clearHostFrames() {
	w.hostFrames = [2]pendingHostFrame{}
}

func (w *windowRuntime) applyRenderReceipt(receipt renderReceipt, ownFrame bool) {
	if receipt.presentFrame != nil && receipt.window == w && w.plat != nil {
		if pc, ok := w.plat.(platform.PresentationController); ok {
			pc.CompletePresent(receipt.presentFrame, receipt.outcome == renderPresented)
		}
	}
	if receipt.releaseDestroy != nil {
		receipt.releaseDestroy()
	}
	if receipt.onShutdownDone != nil {
		receipt.onShutdownDone()
	}
	if receipt.window == nil || receipt.window != w {
		return
	}
	var presentedMetrics firstFrameStartupMetrics
	if frameMetricsEnabled {
		metricSubmitID := receipt.metrics.submitIDValue()
		if metricSubmitID == 0 {
			metricSubmitID = receipt.submitID
		}
		if receipt.generation != 0 || metricSubmitID != 0 {
			presentedMetrics = w.metricFrameReceipt(receipt.generation, metricSubmitID, receipt.outcome, receipt.metrics)
		}
		if receipt.releaseDestroy != nil || receipt.windowClosed {
			w.metricCloseWindow()
		}
	}
	if receipt.slotFreed && w.animBackpressured && !w.closed {
		w.animBackpressured = false
		if w.plat != nil {
			w.requestPlatformFrame()
		} else {
			w.app.wakePump()
		}
	}
	if receipt.deviceEpoch != 0 && w.app != nil && receipt.deviceEpoch != w.app.deviceEpoch {
		if w.trayPanel == nil && receipt.submitID != 0 {
			w.frameSched.cancelSubmit(receipt.submitID)
		}
		w.discardHostFrame(receipt.generation)
		return
	}
	if w.closed {
		w.clearHostFrames()
		// A late Present can still fail the device shared by surviving windows.
		if receipt.outcome == renderFailed && receipt.deviceEpoch != 0 && (receipt.deviceFailed || receipt.abandonedOverflow) {
			w.app.handleDeviceRecoveryFailure(receipt)
		}
		return
	}
	if receipt.generation != 0 && receipt.generation > w.lastReceiptGen {
		w.lastReceiptGen = receipt.generation
	}
	if receipt.generation != 0 {
		w.completeHostFrame(receipt.generation, receipt.outcome)
	}
	if receipt.generation == 0 && receipt.surfaceReady {
		w.app.handleSurfaceReady(w, receipt.surfaceGen, receipt.deviceEpoch)
		return
	}
	if receipt.outcome != renderPresented && w.trayPanel == nil && receipt.submitID != 0 {
		w.frameSched.cancelSubmit(receipt.submitID)
	}
	if receipt.outcome == renderFailed {
		if isHealthySceneContentReceipt(w.app, receipt) {
			if receipt.generation != 0 && w.presented != nil && receipt.generation == w.presented.gen &&
				(receipt.surfaceGen == 0 || w.surfaceGen == 0 || receipt.surfaceGen == w.surfaceGen) {
				w.visualStale = false
			}
		} else if receipt.generation != 0 {
			w.visualStale = true
		}
		w.handleRenderError(receipt)
		return
	}
	// Confirm healthy surface recovery as soon as a real frame presents on the
	// current (deviceEpoch, surfaceGen) target, even if a newer logical frame
	// has already superseded f.gen; visual presentation still tracks f.gen.
	if receipt.generation != 0 && !receipt.surfaceReady &&
		receipt.outcome == renderPresented && receipt.err == nil &&
		(receipt.surfaceGen == 0 || w.surfaceGen == 0 || receipt.surfaceGen == w.surfaceGen) {
		if w.trayPanel == nil {
			w.frameSched.notePresentedReceipt(receipt.submitID, receipt.acquireStalled, w.expectsPresentationFeedback(), w.wallNow())
		}
		if w.surfaceState != surfaceRecovering && w.surfaceState != surfaceFailed {
			w.noteSurfacePresented()
		}
		if frameMetricsEnabled {
			w.profileFirstSubmit(receipt.generation, presentedMetrics, receipt.metrics.presentTime())
		}
	}
	f := w.presented
	if f == nil || receipt.generation != f.gen {
		return
	}
	switch receipt.outcome {
	case renderPresented:
		if receipt.err != nil || (receipt.surfaceGen != 0 && w.surfaceGen != 0 && receipt.surfaceGen != w.surfaceGen) {
			return
		}
		w.visualPresented()
		if w.visualGen != f.gen {
			w.visualGen = f.gen
			w.presentScrollbars(f)
		}
		w.syncTitleBarControls()
		if idleProbeEnabled {
			idleProbeNotePresentReceipt(w)
		}
	case renderReplaced:
		// A newer pending frame already replaced this submission.
	case renderRevoked:
		w.visualStale = true
	case renderOccluded:
		w.noteOccluded(ownFrame || receipt.ownFrame)
	case renderSkipped:
		w.visualStale = true
		if w.plat != nil && !w.platHidden {
			w.requestVisualFrame()
		}
	}
}

func (w *windowRuntime) surfaceSize() (width, height int) {
	width, height = w.bufferWidth, w.bufferHeight
	if width == 0 || height == 0 {
		width, height = int(w.width*w.scale+0.5), int(w.height*w.scale+0.5)
	}
	return width, height
}

func (w *windowRuntime) applySurfaceSize(width, height int) error {
	if width > 0 && height > 0 {
		if err := w.surface.Configure(width, height); err != nil {
			return err
		}
	} else if w.surface != nil {
		if err := w.surface.Configure(0, 0); err != nil {
			return err
		}
	}
	w.surfaceConfigPending = false
	return nil
}

// Track only native snapshots; application images remain cached by normal
// recency. A transition or exit ghost can keep a snapshot in the display list
// after the native mode or registry has changed.
func (w *windowRuntime) renderHostScene(s renderSubmission, timing *gpu.RenderTiming) error {
	sc := s.scene
	if len(w.hostImages) == 0 && (len(sc.Images) == 0 || len(w.hosts) == 0 && !s.hasExitGhosts) {
		return w.renderSurface(sc, timing)
	}
	next := w.nextHostImages[:0]
	for _, im := range sc.Images {
		if im.Host && !slices.Contains(next, im.Key) {
			next = append(next, im.Key)
		}
	}
	// Even an unsuccessful render can upload images while preparing a
	// scene. Keep track of the attempt and release old textures after it.
	err := w.renderSurface(sc, timing)
	retired := w.hostImages[:0]
	for _, key := range w.hostImages {
		if !slices.Contains(next, key) {
			retired = append(retired, key)
		}
	}
	w.releaseHostImages(retired)
	w.hostImages, w.nextHostImages = next, w.hostImages[:0]
	return err
}

func (w *windowRuntime) renderSurface(sc *scene.Scene, timing *gpu.RenderTiming) error {
	if frameMetricsEnabled && timing != nil {
		return w.renderMeasuredSurface(sc, timing)
	}
	return w.surface.Render(sc, w.app.fonts)
}
