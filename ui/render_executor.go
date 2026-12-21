package ui

import (
	"errors"
	"image"
	"math"
	"slices"
	"time"

	"github.com/linuxsong/ambi/internal/gpu"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/scene"
)

type submitFlags uint8

const (
	submitSyncResize submitFlags = 1 << iota
	submitHasExitGhosts
	submitOwnFrame
	submitTrackFeedback
)

// renderSubmission packs boolean flags, quantized acquire stall threshold, and
// the global uint32 submitSeq into one 8-byte slot so !ambi_metrics builds stay
// at 136 bytes.
type renderSubmission struct {
	window            *windowRuntime
	generation        uint64
	metrics           renderMetricsSubmit
	scene             *scene.Scene
	hosts             []platform.HostSpec
	width, height     int
	target            time.Time
	flags             submitFlags
	_                 uint8
	acquireStall100us uint16
	submitSeq         uint32
	signal            time.Time
	presentFrame      platform.PresentationFrame
}

func (s renderSubmission) has(f submitFlags) bool { return s.flags&f != 0 }
func (s renderSubmission) syncResize() bool       { return s.has(submitSyncResize) }
func (s renderSubmission) hasExitGhosts() bool    { return s.has(submitHasExitGhosts) }
func (s renderSubmission) ownFrame() bool         { return s.has(submitOwnFrame) }
func (s renderSubmission) trackFeedback() bool    { return s.has(submitTrackFeedback) }
func (s *renderSubmission) setFlag(f submitFlags, on bool) {
	if on {
		s.flags |= f
	} else {
		s.flags &^= f
	}
}

func encodeAcquireStall100us(d time.Duration) uint16 {
	if d <= 0 {
		return 0
	}
	const step = 100 * time.Microsecond
	units := (d + step - 1) / step
	if units < 1 {
		return 1
	}
	if units > math.MaxUint16 {
		return math.MaxUint16
	}
	return uint16(units)
}

func decodeAcquireStall100us(v uint16) time.Duration {
	return time.Duration(v) * 100 * time.Microsecond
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

type receiptFlags uint16

const (
	receiptSurfaceReady receiptFlags = 1 << iota
	receiptOwnFrame
	receiptSlotFreed
	receiptDeviceFailed
	receiptAbandonedOverflow
	receiptAlreadyReported
	receiptWindowClosed
	receiptAcquireStalled
)

// renderReceipt packs outcome, all boolean receipt flags, and submitSeq into
// one 8-byte slot so !ambi_metrics builds stay at 120 bytes.
type renderReceipt struct {
	window         *windowRuntime
	generation     uint64
	metrics        renderMetricsReceipt
	surfaceGen     uint64
	deviceEpoch    uint64
	outcome        renderOutcome
	_              uint8
	flags          receiptFlags
	submitSeq      uint32
	err            error
	presentFrame   platform.PresentationFrame
	releaseDestroy func()
	onShutdownDone func()
	onShotDone     func(*image.RGBA, error)
	shotImage      *image.RGBA
	shotErr        error
}

func (r renderReceipt) has(f receiptFlags) bool { return r.flags&f != 0 }
func (r renderReceipt) surfaceReady() bool      { return r.has(receiptSurfaceReady) }
func (r renderReceipt) ownFrame() bool          { return r.has(receiptOwnFrame) }
func (r renderReceipt) slotFreed() bool         { return r.has(receiptSlotFreed) }
func (r renderReceipt) deviceFailed() bool      { return r.has(receiptDeviceFailed) }
func (r renderReceipt) abandonedOverflow() bool { return r.has(receiptAbandonedOverflow) }
func (r renderReceipt) alreadyReported() bool   { return r.has(receiptAlreadyReported) }
func (r renderReceipt) windowClosed() bool      { return r.has(receiptWindowClosed) }
func (r renderReceipt) acquireStalled() bool    { return r.has(receiptAcquireStalled) }
func (r *renderReceipt) setFlag(f receiptFlags, on bool) {
	if on {
		r.flags |= f
	} else {
		r.flags &^= f
	}
}

func failureReceiptFlags(deviceFailed, abandonedOverflow bool) receiptFlags {
	var f receiptFlags
	if deviceFailed {
		f |= receiptDeviceFailed
	}
	if abandonedOverflow {
		f |= receiptAbandonedOverflow
	}
	return f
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
	disallowWindowPresent(w *windowRuntime)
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

func (s renderSubmission) surfaceFrameID() uint64 {
	if !s.trackFeedback() {
		return 0
	}
	return uint64(s.submitSeq)
}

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

func (w *windowRuntime) nextSubmitSeq() uint32 {
	if w == nil || w.trayPanel != nil {
		return 0
	}
	return nextNonZeroSubmitSeq()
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
	target := w.frameSched.freshTarget
	trackFeedback := w.expectsPresentationFeedback()
	submitSeq := w.nextSubmitSeq()
	acquireThreshold := w.acquireStallThreshold()
	var flags submitFlags
	if w.syncResizePending {
		flags |= submitSyncResize
	}
	if len(f.exitGhosts()) != 0 {
		flags |= submitHasExitGhosts
	}
	if trackFeedback && submitSeq != 0 {
		flags |= submitTrackFeedback
	}
	var metrics renderMetricsSubmit
	if frameMetricsEnabled {
		if trackFeedback && submitSeq != 0 {
			metrics = w.metricSubmissionWithID(uint64(submitSeq))
		} else {
			metrics = w.metricSubmissionInit()
		}
	}
	return renderSubmission{
		window: w, generation: f.gen, metrics: metrics, scene: f.scene, hosts: f.hostSpecs,
		width: width, height: height, target: target,
		flags: flags, acquireStall100us: encodeAcquireStall100us(acquireThreshold), submitSeq: submitSeq,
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
	var rflags receiptFlags
	if s.ownFrame() {
		rflags |= receiptOwnFrame
	}
	receipt := renderReceipt{window: w, generation: s.generation, metrics: s.metrics.revokeReceipt(), surfaceGen: w.surfaceGen, deviceEpoch: epoch, flags: rflags, submitSeq: s.submitSeq}
	if w.surfaceConfigPending {
		if err := w.applySurfaceSize(s.width, s.height); err != nil {
			receipt.err = err
			receipt.outcome = outcomeForError(err)
			if receipt.outcome == renderFailed && w.app != nil && w.app.gpu != nil {
				receipt.setFlag(receiptDeviceFailed, w.app.gpu.failed())
				receipt.setFlag(receiptAbandonedOverflow, w.app.backendAbandonedOverflow())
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
	fs := beginSurfaceFrameID(w.surface, s.surfaceFrameID())
	as := beginSurfaceAcquireTrack(w.surface, decodeAcquireStall100us(s.acquireStall100us))
	receipt.err = w.renderHostScene(s, timing)
	receipt.setFlag(receiptAcquireStalled, finishSurfaceAcquireTrack(as))
	endSurfaceFrameID(fs)
	receipt.outcome = outcomeForError(receipt.err)
	if idleProbeEnabled && receipt.outcome == renderPresented {
		idleProbeRecordWSIPresent()
	}
	if receipt.outcome == renderFailed && w.app != nil && w.app.gpu != nil {
		receipt.setFlag(receiptDeviceFailed, w.app.gpu.failed())
		receipt.setFlag(receiptAbandonedOverflow, w.app.backendAbandonedOverflow())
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
		s.window.metricSurfaceEnd(timing, s.metrics.submitIDValue(), s.signal, receipt.err)
		receipt.metrics = s.window.metricInlineReceipt(timing, s.metrics, receipt.outcome)
	}
	s.window.applyRenderReceipt(receipt, s.ownFrame())
	return !rejected
}

func (inlineRenderExecutor) pendingFull(*windowRuntime) bool                       { return false }
func (inlineRenderExecutor) hasFrameActive(*windowRuntime, uint64, int, int) bool  { return false }
func (inlineRenderExecutor) promoteSyncResize(*windowRuntime, uint64, int, int)    {}
func (inlineRenderExecutor) updateWindowSize(*windowRuntime, int, int)             {}
func (inlineRenderExecutor) disallowWindowPresent(*windowRuntime)                  {}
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
	if w.modalGates&modalGateStaleHost != 0 {
		w.modalGates &^= modalGateStaleHost
		w.invalidateStaleHostFrames()
	}
	w.hostLatestGen = s.generation
	if w.closed || len(w.lastHosts) == 0 || w.plat == nil {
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

func (w *windowRuntime) hasPendingHostFrames() bool {
	return w != nil && (w.hostFrames[0].end != nil || w.hostFrames[1].end != nil)
}

// invalidateStaleHostFrames cancels only in-flight host frames whose epoch no
// longer matches w.hostSyncEpoch, preserving newer frames started after the
// invalidation point while keeping platform transactions balanced.
func (w *windowRuntime) invalidateStaleHostFrames() {
	for i := range w.hostFrames {
		pf := w.hostFrames[i]
		if pf.end != nil && pf.epoch != w.hostSyncEpoch {
			w.hostFrames[i] = pendingHostFrame{}
			pf.end(false)
		}
	}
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
		if receipt.generation != 0 || metricSubmitID != 0 {
			presentedMetrics = w.metricFrameReceipt(receipt.generation, metricSubmitID, receipt.outcome, receipt.metrics)
		}
		if receipt.releaseDestroy != nil || receipt.windowClosed() {
			w.metricCloseWindow()
		}
	}
	if receipt.slotFreed() && w.animBackpressured && !w.closed {
		w.animBackpressured = false
		if w.plat != nil {
			w.requestPlatformFrame()
		} else {
			w.app.wakePump()
		}
	}
	if receipt.deviceEpoch != 0 && w.app != nil && receipt.deviceEpoch != w.app.deviceEpoch {
		if w.trayPanel == nil && receipt.submitSeq != 0 {
			w.frameSched.cancelSubmit(receipt.submitSeq)
		}
		w.discardHostFrame(receipt.generation)
		return
	}
	if w.closed {
		w.clearHostFrames()
		// A late Present can still fail the device shared by surviving windows.
		if receipt.outcome == renderFailed && receipt.deviceEpoch != 0 && (receipt.deviceFailed() || receipt.abandonedOverflow()) {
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
	if receipt.generation == 0 && receipt.surfaceReady() {
		w.app.handleSurfaceReady(w, receipt.surfaceGen, receipt.deviceEpoch)
		return
	}
	if receipt.outcome != renderPresented && w.trayPanel == nil && receipt.submitSeq != 0 {
		w.frameSched.cancelSubmit(receipt.submitSeq)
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
	if receipt.generation != 0 && !receipt.surfaceReady() && receipt.outcome == renderPresented {
		sameSurface := receipt.surfaceGen == 0 || w.surfaceGen == 0 || receipt.surfaceGen == w.surfaceGen
		if receipt.err == nil && sameSurface {
			if w.trayPanel == nil {
				w.frameSched.notePresentedReceipt(receipt.submitSeq, receipt.acquireStalled(), w.expectsPresentationFeedback(), w.wallNow())
			}
			if w.surfaceState != surfaceRecovering && w.surfaceState != surfaceFailed {
				w.noteSurfacePresented()
			}
			if frameMetricsEnabled {
				w.profileFirstSubmit(receipt.generation, presentedMetrics, receipt.metrics.presentTime())
			}
		} else if w.trayPanel == nil && receipt.submitSeq != 0 {
			w.frameSched.cancelSubmit(receipt.submitSeq)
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
		w.noteOccluded(ownFrame || receipt.ownFrame())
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
	if len(w.hostImages) == 0 && (len(sc.Images) == 0 || len(w.hosts) == 0 && !s.hasExitGhosts()) {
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
