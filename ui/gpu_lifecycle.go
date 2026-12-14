package ui

import (
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/linuxsong/ambi/internal/gpu"
	"github.com/linuxsong/ambi/internal/gpu/webgpu"
	"github.com/linuxsong/ambi/internal/platform"
)

type gpuLifecycleState uint8

const (
	// gpuStateBootstrapping means no window/surface has reached Ready yet.
	gpuStateBootstrapping gpuLifecycleState = iota
	// gpuStateReady means the shared GPU context has succeeded at least once.
	gpuStateReady
	// gpuStateFatal means an unrecoverable startup or device-lost failure
	// occurred and the application is shutting down to return gpuFatalErr.
	gpuStateFatal
)

type windowSurfaceState uint8

const (
	surfaceNone windowSurfaceState = iota
	surfaceOpening
	surfaceReady
	surfaceRecovering
	surfaceFailed
)

const (
	maxWindowSurfaceRetries  = 4
	maxDeviceRecoveries      = 3
	deviceRecoveryWindow     = 2 * time.Second
	maxTotalRecoveryDuration = 10 * time.Second
)

// surfaceRetryDelays follows the ADR-012 occlusion backoff cadence (ADR-056 §4.5).
var surfaceRetryDelays = [...]time.Duration{
	100 * time.Millisecond,
	250 * time.Millisecond,
	500 * time.Millisecond,
	1000 * time.Millisecond,
}

type surfaceRecreatingExecutor interface {
	suspendSurface(w *windowRuntime, nextSurfaceGen uint64)
	recreateSurface(w *windowRuntime, surfaceGen uint64, target platform.SurfaceTarget)
	recoverDeviceWithOptions(targets []windowTargetSnapshot, opts gpuOpenOptions)
}

type surfaceTargetRefresher interface {
	RefreshTarget() platform.SurfaceTarget
}

func (a *App) markGPUReady() {
	if a != nil && a.gpuState == gpuStateBootstrapping {
		a.gpuState = gpuStateReady
	}
}

func (a *App) backendAbandonedOverflow() bool {
	if a == nil {
		return false
	}
	return backendAbandonedOverflow(a.gpu)
}

func (a *App) abandonedExhaustedFatal(cause *GPUError, alreadyReported bool) bool {
	if a == nil {
		return false
	}
	var backend gpuBackend = a.gpu
	if backend == nil {
		if te, ok := a.executor.(*threadedRenderExecutor); ok && te != nil {
			backend = te.backend
		}
	}
	if !backendAbandonedExhausted(backend) {
		return false
	}
	err := &GPUError{Stage: GPUStageDeviceLost, Err: fmt.Errorf("gpu: abandoned surfaces exceeded process limit")}
	if cause != nil && cause.Err != nil {
		err.Err = cause.Err
	}
	slog.Warn("ui: GPU abandoned surfaces exceeded process limit; stopping GPU")
	a.triggerFatalGPU(err, alreadyReported)
	return true
}

func (a *App) canFallbackToSoftware() bool {
	if a == nil {
		return false
	}
	if cb, ok := a.gpu.(configurableGPUBackend); ok {
		return cb.canFallbackSoftware()
	}
	if te, ok := a.executor.(*threadedRenderExecutor); ok && te != nil {
		if cb, ok := te.backend.(configurableGPUBackend); ok {
			return cb.canFallbackSoftware()
		}
	}
	return false
}

func (a *App) backendUsingSoftware() bool {
	if a == nil {
		return false
	}
	if cb, ok := a.gpu.(configurableGPUBackend); ok {
		return cb.usingSoftware()
	}
	if te, ok := a.executor.(*threadedRenderExecutor); ok && te != nil {
		if cb, ok := te.backend.(configurableGPUBackend); ok {
			return cb.usingSoftware()
		}
	}
	return false
}

func (w *windowRuntime) stopSurfaceRetry() {
	if w != nil && w.cancelSurfaceRetry != nil {
		w.cancelSurfaceRetry()
		w.cancelSurfaceRetry = nil
	}
}

func (w *windowRuntime) surfaceRetryPausedForVisibility() bool {
	return w == nil || w.hidden || w.platHidden || w.frozenTrayPanel()
}

func (a *App) allPendingRecoveriesPaused() bool {
	hasPaused := false
	hasActive := false
	a.eachRuntime(func(other *windowRuntime) {
		if other.closed {
			return
		}
		needsRecovery := other.awaitingRecoveryPresent || other.surfaceState == surfaceRecovering || other.surfaceState == surfaceFailed
		if !needsRecovery {
			return
		}
		if other.surfaceRetryPausedForVisibility() {
			hasPaused = true
		} else {
			hasActive = true
		}
	})
	return hasPaused && !hasActive
}

func (a *App) maybePauseRecoveryClock() {
	if a == nil || a.gpuRecoveryStart.IsZero() || !a.gpuRecoveryPausedAt.IsZero() {
		return
	}
	if a.allPendingRecoveriesPaused() {
		a.gpuRecoveryPausedAt = a.now()
	}
}

func (a *App) resumeRecoveryClockIfPaused() {
	if a == nil || a.gpuRecoveryPausedAt.IsZero() {
		return
	}
	if !a.gpuRecoveryStart.IsZero() {
		if paused := a.now().Sub(a.gpuRecoveryPausedAt); paused > 0 {
			a.gpuRecoveryStart = a.gpuRecoveryStart.Add(paused)
		}
	}
	a.gpuRecoveryPausedAt = time.Time{}
}

func (w *windowRuntime) pauseSurfaceRetry() {
	w.stopSurfaceRetry()
	if w != nil && w.app != nil {
		w.app.maybePauseRecoveryClock()
	}
}

func (w *windowRuntime) resumeSurfaceRetry() {
	if w == nil || w.app == nil || w.closed || w.app.gpuState == gpuStateFatal || w.app.gpuRecovering {
		return
	}
	if w.surfaceRetryPausedForVisibility() {
		return
	}
	needsRecovery := w.awaitingRecoveryPresent || w.surfaceState == surfaceRecovering || w.surfaceState == surfaceFailed
	if !needsRecovery {
		return
	}
	w.app.resumeRecoveryClockIfPaused()
	if w.surfaceState != surfaceRecovering || w.cancelSurfaceRetry != nil || w.offThreadSurface {
		return
	}
	w.scheduleSurfaceRecreate(w.lastSurfaceErr)
}

func sanitizeMetricsTarget(target platform.SurfaceTarget) platform.SurfaceTarget {
	if !frameMetricsEnabled {
		target.Binder = nil
	}
	return target
}

func (w *windowRuntime) refreshSurfaceTarget() platform.SurfaceTarget {
	if w == nil || w.plat == nil {
		return platform.SurfaceTarget{}
	}
	if ref, ok := w.plat.(surfaceTargetRefresher); ok {
		return sanitizeMetricsTarget(ref.RefreshTarget())
	}
	return sanitizeMetricsTarget(w.plat.Target())
}

// beginWindowSurfaceOpen opens a window surface through the unified backend
// opener abstraction in both threaded and inline executor modes (ADR-056 §4.2).
// It is idempotent once w has already started opening or owns a surface.
func (a *App) beginWindowSurfaceOpen(w *windowRuntime, target platform.SurfaceTarget) {
	if a == nil || w == nil || w.closed || a.gpu == nil || a.gpuState == gpuStateFatal {
		return
	}
	if w.surfaceState != surfaceNone || w.surface != nil {
		return
	}
	target = sanitizeMetricsTarget(target)
	threaded := a.executor != nil && a.executor.deferConfigure()
	w.surfaceGen++
	gen := w.surfaceGen
	w.surfaceState = surfaceOpening
	w.lastSurfaceErr = nil

	if threaded {
		a.executor.registerWindow(w, target)
		w.configureSurface()
		return
	}

	s, err := a.gpu.newSurface(target)
	if err == nil {
		w.surface = s
		if w.occluded() && target.Kind == platform.SurfaceWayland {
			w.surfaceConfigPending = true
		} else {
			if cfgErr := w.applySurfaceSize(w.surfaceSize()); cfgErr != nil {
				err = cfgErr
				w.surface.Close()
				w.surface = nil
			}
		}
	}
	if err != nil {
		receipt := renderReceipt{
			window:            w,
			surfaceGen:        gen,
			deviceEpoch:       a.deviceEpoch,
			outcome:           renderFailed,
			deviceFailed:      a.gpu.failed(),
			abandonedOverflow: a.backendAbandonedOverflow(),
			err:               wrapGPUError(GPUStageSurface, err),
		}
		// Dispatch asynchronously through App.Post so inline mode shares the
		// exact same Bootstrapping state machine as threaded mode (including
		// parallel OpenWindow calls and OnError / SetGPUErrorDialog setup).
		a.post(func() {
			w.handleRenderError(receipt)
		})
		return
	}
	a.handleSurfaceReady(w, gen, a.deviceEpoch)
}

func (a *App) handleSurfaceReady(w *windowRuntime, surfaceGen, deviceEpoch uint64) {
	if a == nil || w == nil || w.closed || a.gpuState == gpuStateFatal {
		return
	}
	if deviceEpoch != 0 && deviceEpoch != a.deviceEpoch {
		return
	}
	if surfaceGen != 0 && w.surfaceGen != 0 && surfaceGen != w.surfaceGen {
		return
	}
	wasBootstrapping := a.gpuState == gpuStateBootstrapping
	wasRecovering := w.surfaceState == surfaceRecovering
	w.surfaceState = surfaceReady
	w.lastSurfaceErr = nil
	if a.backendUsingSoftware() {
		a.gpuSoftwareTried = true
	}
	a.markGPUReady()
	if wasRecovering {
		w.surfaceConfigPending = true
		w.markDirty()
		a.maybeClearRecoveryState()
	}
	if wasBootstrapping {
		// If a sibling window failed at Surface stage while this window was
		// still opening, retry it now that the shared GPU device is proven healthy.
		a.eachRuntime(func(other *windowRuntime) {
			if other != w && !other.closed && other.surfaceState == surfaceFailed {
				cause := other.lastSurfaceErr
				if cause == nil {
					cause = &GPUError{Stage: GPUStageSurface}
				}
				other.scheduleSurfaceRecreate(cause)
			}
		})
	}
}

func (a *App) allActiveWindowsRecovered() bool {
	allOK := true
	a.eachRuntime(func(other *windowRuntime) {
		if !allOK || other.closed {
			return
		}
		if other.surfaceState == surfaceRecovering || other.surfaceState == surfaceFailed {
			allOK = false
			return
		}
		if other.surfaceRetryPausedForVisibility() || other.occluded() {
			return
		}
		if other.awaitingRecoveryPresent {
			allOK = false
		}
	})
	return allOK
}

func (a *App) maybeClearRecoveryState() {
	if a == nil || a.gpuState == gpuStateFatal || a.gpuRecoveryStart.IsZero() {
		return
	}
	if !a.allActiveWindowsRecovered() {
		a.maybePauseRecoveryClock()
		return
	}
	usingSW := a.backendUsingSoftware()
	elapsed := a.now().Sub(a.gpuRecoveryStart)
	slog.Info("ambi GPU recovery succeeded", "elapsed", elapsed, "software", usingSW)
	a.gpuRecoveryStart = time.Time{}
	a.gpuRecoveryPausedAt = time.Time{}
	a.gpuRecovering = false
	a.gpuRecoveries = 0
	if !usingSW {
		a.gpuSoftwareTried = false
		a.gpuInSoftwareFallback = false
	}
}

func (w *windowRuntime) noteSurfacePresented() {
	if w == nil || w.app == nil || w.closed || w.app.gpuState == gpuStateFatal {
		return
	}
	w.surfaceRetries = 0
	w.stopSurfaceRetry()
	w.surfaceState = surfaceReady
	w.awaitingRecoveryPresent = false
	w.lastSurfaceErr = nil
	a := w.app
	if a.backendUsingSoftware() {
		a.gpuSoftwareTried = true
	}
	a.markGPUReady()
	a.maybeClearRecoveryState()
}

func (a *App) hasOtherOpeningOrReadyWindow(exclude *windowRuntime) bool {
	found := false
	a.eachRuntime(func(other *windowRuntime) {
		if found || other == exclude || other.closed {
			return
		}
		if other.surfaceState == surfaceOpening || other.surfaceState == surfaceReady {
			found = true
		}
	})
	return found
}

// checkBootstrappingZombieWindows terminates startup deterministically if the
// last opening/ready sibling window closed during Bootstrapping, leaving only
// failed windows behind.
func (a *App) checkBootstrappingZombieWindows() {
	if a == nil || a.plat == nil || a.gpuState != gpuStateBootstrapping || a.quitting || a.shutdownPending {
		return
	}
	if a.hasOtherOpeningOrReadyWindow(nil) {
		return
	}
	var failedErr *GPUError
	hasFailed := false
	a.eachRuntime(func(other *windowRuntime) {
		if other.closed || other.surfaceState != surfaceFailed {
			return
		}
		hasFailed = true
		if failedErr == nil && other.lastSurfaceErr != nil {
			failedErr = other.lastSurfaceErr
		}
	})
	if !hasFailed {
		return
	}
	if failedErr == nil {
		failedErr = &GPUError{Stage: GPUStageSurface, Err: fmt.Errorf("gpu surface startup failed")}
	}
	a.triggerFatalGPU(failedErr, true)
}

func isHealthySceneContentReceipt(a *App, receipt renderReceipt) bool {
	if receipt.err == nil || !errors.Is(receipt.err, gpu.ErrSceneContent) {
		return false
	}
	inline := a == nil || a.executor == nil || !a.executor.deferConfigure()
	rawDeviceFailed := receipt.deviceFailed || (inline && a != nil && a.gpu != nil && a.gpu.failed())
	abandonedOverflow := receipt.abandonedOverflow || (inline && a != nil && a.backendAbandonedOverflow())
	if rawDeviceFailed || abandonedOverflow {
		return false
	}
	if _, ok := webgpu.StageOf(receipt.err); ok {
		return false
	}
	var ge *GPUError
	if errors.As(receipt.err, &ge) && ge != nil && ge.Stage != 0 {
		return false
	}
	return true
}

// handleRenderError is the unified UI-thread state machine entry point for all
// startup, configure, render, and re-present GPU failures (ADR-056 §4.2, §4.5).
func (w *windowRuntime) handleRenderError(receipt renderReceipt) {
	if w == nil || w.app == nil {
		return
	}
	a := w.app
	if a.gpuState == gpuStateFatal || a.quitting || a.shutdownPending || w.closed {
		return
	}
	if receipt.deviceEpoch != 0 && receipt.deviceEpoch != a.deviceEpoch {
		return
	}
	if isHealthySceneContentReceipt(a, receipt) {
		if a.abandonedExhaustedFatal(nil, receipt.alreadyReported) {
			return
		}
		if receipt.surfaceGen != 0 && w.surfaceGen != 0 && receipt.surfaceGen != w.surfaceGen {
			return
		}
		if !receipt.alreadyReported {
			a.reportError(receipt.err)
		}
		return
	}

	inline := a.executor == nil || !a.executor.deferConfigure()
	rawDeviceFailed := receipt.deviceFailed || (inline && a.gpu != nil && a.gpu.failed())
	abandonedOverflow := receipt.abandonedOverflow || (inline && a.backendAbandonedOverflow())
	defaultStage := GPUStageSurface
	if rawDeviceFailed {
		defaultStage = GPUStageDeviceLost
	}
	gpuErr := wrapGPUError(defaultStage, receipt.err)
	deviceFailed := rawDeviceFailed || isGlobalStartupStage(gpuErr.Stage) || gpuErr.Stage == GPUStageDeviceLost

	// Only apply per-window surfaceGen dedup to window-scoped surface errors;
	// never drop a device-level loss or abandoned-quota overflow for the live deviceEpoch.
	if !deviceFailed && !abandonedOverflow && receipt.surfaceGen != 0 && w.surfaceGen != 0 && receipt.surfaceGen != w.surfaceGen {
		return
	}

	if a.abandonedExhaustedFatal(gpuErr, receipt.alreadyReported) {
		return
	}

	// Bootstrapping state machine for platform-backed runs (desktop / tray first window).
	if a.gpuState == gpuStateBootstrapping && a.plat != nil && w.surfaceState != surfaceNone {
		if isGlobalStartupStage(gpuErr.Stage) {
			a.triggerFatalGPU(gpuErr, receipt.alreadyReported)
			return
		}
		w.surfaceState = surfaceFailed
		w.lastSurfaceErr = gpuErr
		if receipt.generation == 0 {
			w.offThreadSurface = false
		}
		if a.hasOtherOpeningOrReadyWindow(w) {
			// Parallel multi-window startup: report this window's Surface error
			// without killing healthy or still-opening sibling windows.
			if !receipt.alreadyReported {
				a.reportError(gpuErr)
			}
			return
		}
		// All opening windows failed at Surface stage -> fatal startup failure.
		a.triggerFatalGPU(gpuErr, receipt.alreadyReported)
		return
	}

	if !receipt.alreadyReported {
		epoch := a.deviceEpoch
		a.reportError(gpuErr)
		if a.gpuState == gpuStateFatal || a.quitting || a.shutdownPending || a.deviceEpoch != epoch {
			return
		}
	}

	if deviceFailed || abandonedOverflow {
		if abandonedOverflow && !deviceFailed {
			slog.Warn("ui: GPU abandoned surfaces exceeded limit; escalating to device recovery")
		}
		a.recoverGPUWithCause(gpuErr)
		return
	}

	// Headless low-level executor tests (a.plat == nil, surfaceState == surfaceNone)
	// invoke registerWindow/recoverDevice directly without window-level retries.
	if a.plat == nil && w.surfaceState == surfaceNone {
		if receipt.generation == 0 {
			w.offThreadSurface = false
		}
		return
	}

	w.scheduleSurfaceRecreate(gpuErr)
}

func (w *windowRuntime) scheduleSurfaceRecreate(cause *GPUError) {
	a := w.app
	if a == nil || w.closed || a.gpuState == gpuStateFatal {
		return
	}
	if cause != nil {
		w.lastSurfaceErr = cause
	}
	if a.abandonedExhaustedFatal(cause, false) {
		return
	}
	now := a.now()
	if a.gpuRecoveryStart.IsZero() {
		a.gpuRecoveryStart = now
	}

	// Suspend the broken surface immediately in both inline and threaded modes
	// so no frame can keep submitting against the broken handle during backoff.
	w.surfaceGen++
	scheduledGen := w.surfaceGen
	w.surfaceState = surfaceRecovering
	w.awaitingRecoveryPresent = true
	w.stopSurfaceRetry()
	if a.executor != nil && a.executor.deferConfigure() {
		w.offThreadSurface = false
		if re, ok := a.executor.(surfaceRecreatingExecutor); ok {
			re.suspendSurface(w, scheduledGen)
		} else {
			a.executor.revokeWindow(w)
		}
	} else {
		if a.executor != nil {
			a.executor.revokeWindow(w)
		}
		if w.surface != nil {
			w.surface.Close()
			w.surface = nil
		}
	}

	if w.surfaceRetryPausedForVisibility() {
		// Wait until the window becomes visible again before burning retry budget
		// or counting hidden wall-clock time against the 10s recovery cap.
		a.maybePauseRecoveryClock()
		return
	}
	a.resumeRecoveryClockIfPaused()
	if w.surfaceRetries >= maxWindowSurfaceRetries {
		w.surfaceRetries = 0
		a.recoverGPUWithCause(cause)
		return
	}
	if now.Sub(a.gpuRecoveryStart) >= maxTotalRecoveryDuration {
		w.surfaceRetries = 0
		a.recoverGPUWithCause(cause)
		return
	}

	delay := surfaceRetryDelays[w.surfaceRetries]
	w.cancelSurfaceRetry = a.after(delay, func() {
		w.runSurfaceRecreate(scheduledGen)
	})
}

func (w *windowRuntime) runSurfaceRecreate(scheduledGen uint64) {
	w.cancelSurfaceRetry = nil
	a := w.app
	if a == nil || w.closed || a.gpuState == gpuStateFatal || a.quitting || a.shutdownPending || a.gpuRecovering || w.surfaceGen != scheduledGen {
		return
	}
	if w.plat == nil || w.surfaceRetryPausedForVisibility() {
		a.maybePauseRecoveryClock()
		return
	}
	// Count the retry only when a real recreation attempt executes so rapid
	// hide/show cycles cannot exhaust the 4-retry budget with zero attempts.
	w.surfaceRetries++
	target := w.refreshSurfaceTarget()

	if a.executor != nil && a.executor.deferConfigure() {
		w.offThreadSurface = true
		if re, ok := a.executor.(surfaceRecreatingExecutor); ok {
			re.recreateSurface(w, scheduledGen, target)
			return
		}
		a.executor.registerWindow(w, target)
		return
	}

	if a.gpu == nil {
		return
	}
	if w.surface != nil {
		w.surface.Close()
		w.surface = nil
	}
	s, err := a.gpu.newSurface(target)
	if err == nil {
		w.surface = s
		if w.occluded() && target.Kind == platform.SurfaceWayland {
			w.surfaceConfigPending = true
		} else if cfgErr := w.applySurfaceSize(w.surfaceSize()); cfgErr != nil {
			err = cfgErr
			w.surface.Close()
			w.surface = nil
		}
	}
	if err != nil {
		w.handleRenderError(renderReceipt{
			window:            w,
			surfaceGen:        scheduledGen,
			deviceEpoch:       a.deviceEpoch,
			outcome:           renderFailed,
			deviceFailed:      a.gpu.failed(),
			abandonedOverflow: a.backendAbandonedOverflow(),
			err:               wrapGPUError(GPUStageSurface, err),
		})
		return
	}
	a.handleSurfaceReady(w, scheduledGen, a.deviceEpoch)
}

func (a *App) recoverGPUWithCause(cause *GPUError) {
	if a == nil || a.gpuState == gpuStateFatal || a.quitting || a.shutdownPending {
		return
	}
	if a.gpu == nil && (a.executor == nil || !a.executor.deferConfigure()) {
		return
	}
	if a.abandonedExhaustedFatal(cause, false) {
		return
	}
	now := a.now()
	a.resumeRecoveryClockIfPaused()
	if a.gpuRecoveryStart.IsZero() {
		a.gpuRecoveryStart = now
	}
	if a.gpuInSoftwareFallback {
		// Once hardware recovery exhausted and we fell back to software, any
		// further device failure terminates deterministically regardless of
		// elapsed time since the previous attempt.
		elapsed := now.Sub(a.gpuRecoveryStart).Round(time.Millisecond)
		var baseErr error
		if cause != nil && cause.Err != nil {
			baseErr = fmt.Errorf("GPU software fallback failed; rendering stopped (after %s): %w", elapsed, cause.Err)
		} else {
			baseErr = fmt.Errorf("GPU software fallback failed; rendering stopped (after %s)", elapsed)
		}
		a.triggerFatalGPU(&GPUError{Stage: GPUStageDeviceLost, Err: baseErr}, false)
		return
	}
	if !a.gpuRecovered.IsZero() && now.Sub(a.gpuRecovered) < deviceRecoveryWindow {
		a.gpuRecoveries++
	} else {
		a.gpuRecoveries = 1
	}
	a.gpuRecovered = now

	budgetExhausted := a.gpuRecoveries > maxDeviceRecoveries || now.Sub(a.gpuRecoveryStart) >= maxTotalRecoveryDuration
	if budgetExhausted {
		if !a.gpuSoftwareTried && a.canFallbackToSoftware() {
			a.gpuSoftwareTried = true
			a.gpuInSoftwareFallback = true
			slog.Warn("ui: GPU hardware recovery exhausted; attempting software adapter fallback",
				"recoveries", a.gpuRecoveries,
				"elapsed", now.Sub(a.gpuRecoveryStart))
			a.dispatchDeviceRecovery(gpuOpenOptions{ForceSoftware: true})
			return
		}
		elapsed := now.Sub(a.gpuRecoveryStart).Round(time.Millisecond)
		var baseErr error
		if cause != nil && cause.Err != nil {
			baseErr = fmt.Errorf("GPU device keeps failing; rendering stopped (after %s): %w", elapsed, cause.Err)
		} else {
			baseErr = fmt.Errorf("GPU device keeps failing; rendering stopped (after %s)", elapsed)
		}
		a.triggerFatalGPU(&GPUError{Stage: GPUStageDeviceLost, Err: baseErr}, false)
		return
	}

	opts := gpuOpenOptions{}
	if !a.gpuSoftwareTried && a.canFallbackToSoftware() {
		// ADR-056 §4.5: try hardware adapters first during recovery,
		// reserving software fallback until the hardware budget is exhausted.
		opts.ExcludeSoftware = true
	}
	a.dispatchDeviceRecovery(opts)
}

func (a *App) hasRecoverableRuntime() bool {
	if a == nil {
		return false
	}
	found := false
	a.eachRuntime(func(w *windowRuntime) {
		if found || w == nil || w.closed || w.plat == nil {
			return
		}
		found = true
	})
	return found
}

func (a *App) handleDeviceRecoveryFailure(receipt renderReceipt) {
	if a == nil || a.gpuState == gpuStateFatal || a.quitting || a.shutdownPending {
		return
	}
	if receipt.deviceEpoch != 0 && receipt.deviceEpoch != a.deviceEpoch {
		return
	}
	if !a.hasRecoverableRuntime() {
		return
	}
	a.gpuRecovering = false
	defaultStage := GPUStageSurface
	if receipt.deviceFailed {
		defaultStage = GPUStageDeviceLost
	}
	gpuErr := wrapGPUError(defaultStage, receipt.err)
	if a.abandonedExhaustedFatal(gpuErr, receipt.alreadyReported) {
		return
	}
	if !receipt.alreadyReported {
		a.reportError(gpuErr)
	}
	if a.gpuState == gpuStateFatal || a.quitting || a.shutdownPending || !a.hasRecoverableRuntime() {
		return
	}
	if receipt.deviceEpoch != 0 && receipt.deviceEpoch != a.deviceEpoch {
		return
	}
	a.recoverGPUWithCause(gpuErr)
}

func (a *App) dispatchDeviceRecovery(opts gpuOpenOptions) {
	a.gpuRecovering = true
	a.deviceEpoch++
	recoveryEpoch := a.deviceEpoch
	a.eachRuntime(func(w *windowRuntime) {
		w.stopSurfaceRetry()
	})

	if a.executor != nil && a.executor.deferConfigure() {
		var targets []windowTargetSnapshot
		a.eachRuntime(func(w *windowRuntime) {
			if w.plat == nil || w.closed {
				return
			}
			if !w.hasRenderSurface() && w.surfaceState != surfaceRecovering && w.surfaceState != surfaceOpening && w.surfaceState != surfaceFailed {
				return
			}
			w.surfaceGen++
			w.surfaceState = surfaceRecovering
			w.awaitingRecoveryPresent = true
			w.offThreadSurface = true
			w.surfaceConfigPending = true
			targets = append(targets, windowTargetSnapshot{
				window:     w,
				surfaceGen: w.surfaceGen,
				target:     w.refreshSurfaceTarget(),
			})
		})
		if re, ok := a.executor.(surfaceRecreatingExecutor); ok {
			re.recoverDeviceWithOptions(targets, opts)
		} else {
			a.executor.recoverDevice(targets)
		}
		a.gpuRecovering = false
		for _, t := range targets {
			if !t.window.closed {
				t.window.markDirty()
			}
		}
		return
	}

	var snapshot []*windowRuntime
	a.eachRuntime(func(w *windowRuntime) {
		if w != nil && !w.closed {
			snapshot = append(snapshot, w)
		}
	})
	for _, w := range snapshot {
		if w.surface != nil {
			w.surface.Close()
			w.surface = nil
		}
	}
	a.gpu.reset()
	if backendAbandonedExhausted(a.gpu) {
		a.gpuRecovering = false
		a.abandonedExhaustedFatal(nil, false)
		return
	}
	if cb, ok := a.gpu.(configurableGPUBackend); ok {
		cb.setOpenOptions(opts)
	}

	var globalErr *GPUError
	var openedSurfaces []*windowRuntime
	var failedSurfaces []*windowRuntime
	for _, w := range snapshot {
		if w.plat == nil || w.closed || w.offThreadSurface {
			continue
		}
		w.surfaceGen++
		w.awaitingRecoveryPresent = true
		w.surfaceState = surfaceRecovering
		if globalErr != nil {
			continue
		}
		target := w.refreshSurfaceTarget()
		s, err := a.gpu.newSurface(target)
		if err == nil {
			w.surface = s
			if w.occluded() && target.Kind == platform.SurfaceWayland {
				w.surfaceConfigPending = true
			} else if cfgErr := w.applySurfaceSize(w.surfaceSize()); cfgErr != nil {
				err = cfgErr
				w.surface.Close()
				w.surface = nil
			}
		}
		if err != nil {
			gpuErr := wrapGPUError(GPUStageSurface, err)
			if isGlobalStartupStage(gpuErr.Stage) || gpuErr.Stage == GPUStageDeviceLost || a.gpu.failed() || a.backendAbandonedOverflow() {
				globalErr = gpuErr
				continue
			}
			w.lastSurfaceErr = gpuErr
			failedSurfaces = append(failedSurfaces, w)
			continue
		}
		w.surfaceState = surfaceReady
		openedSurfaces = append(openedSurfaces, w)
	}
	a.gpuRecovering = false
	if globalErr != nil {
		// Close surfaces already created earlier in this loop so they cannot
		// render against a broken device before the posted recovery runs.
		for _, w := range openedSurfaces {
			if w.surface != nil {
				w.surface.Close()
				w.surface = nil
			}
			if !w.closed {
				w.surfaceState = surfaceRecovering
			}
		}
		if a.abandonedExhaustedFatal(globalErr, false) {
			return
		}
		if a.gpuState != gpuStateFatal && !a.quitting && !a.shutdownPending && a.deviceEpoch == recoveryEpoch {
			a.reportError(globalErr)
		}
		if a.gpuState == gpuStateFatal || a.quitting || a.shutdownPending || a.deviceEpoch != recoveryEpoch || !a.hasRecoverableRuntime() {
			return
		}
		postedEpoch := recoveryEpoch
		a.post(func() {
			if a.gpuState == gpuStateFatal || a.quitting || a.shutdownPending || a.deviceEpoch != postedEpoch || !a.hasRecoverableRuntime() {
				return
			}
			a.recoverGPUWithCause(globalErr)
		})
		return
	}
	for _, w := range openedSurfaces {
		if !w.closed && w.plat != nil && a.gpuState != gpuStateFatal && !a.quitting && !a.shutdownPending && a.deviceEpoch == recoveryEpoch {
			w.markDirty()
		}
	}
	for _, w := range failedSurfaces {
		if w.closed || w.plat == nil || a.gpuState == gpuStateFatal || a.quitting || a.shutdownPending || a.deviceEpoch != recoveryEpoch {
			continue
		}
		cause := w.lastSurfaceErr
		a.reportError(fmt.Errorf("ui: recreate GPU surface: %w", cause))
		if w.closed || w.plat == nil || a.gpuState == gpuStateFatal || a.quitting || a.shutdownPending || a.deviceEpoch != recoveryEpoch {
			continue
		}
		w.scheduleSurfaceRecreate(cause)
	}
	// A reopened but occluded surface can become ready without a present receipt.
	if len(openedSurfaces) > 0 && a.gpuState != gpuStateFatal && !a.quitting && !a.shutdownPending && a.deviceEpoch == recoveryEpoch {
		a.maybeClearRecoveryState()
	}
}

func (a *App) triggerFatalGPU(err *GPUError, alreadyReported bool) {
	if a == nil || a.gpuState == gpuStateFatal {
		return
	}
	if err == nil {
		err = &GPUError{Stage: GPUStageDeviceLost, Err: fmt.Errorf("GPU device keeps failing; rendering stopped")}
	}
	a.gpuState = gpuStateFatal
	a.gpuFatalErr = err
	a.gpuRecovering = false

	a.eachRuntime(func(w *windowRuntime) {
		w.stopSurfaceRetry()
		w.offThreadSurface = false
		if a.executor != nil {
			a.executor.revokeWindow(w)
		}
	})

	// Step 1: report error to OnError / stderr (applications may save memory
	// state or call SetGPUErrorDialog(false) here before windows are closed).
	if !alreadyReported {
		a.reportError(err)
	}

	// Step 2: decide dialog visibility and capture title/message while windows
	// are still open, then close windows and stop the render thread BEFORE
	// showing the blocking modal dialog so neither the render thread nor user
	// input can interact with dead/blank windows during modal display.
	wantDialog := a.shouldShowFatalGPUDialog()
	var (
		dialogTitle string
		dialogMsg   string
		dialogBox   platform.FatalMessageBox
	)
	if wantDialog {
		if box, ok := a.plat.(platform.FatalMessageBox); ok {
			dialogBox = box
			dialogTitle = a.fatalGPUDialogTitle()
			dialogMsg = formatFatalGPUDialogMessage(err)
		}
	}

	// Step 3: close all tray panels and windows (children before parents) so no
	// blank windows remain.
	for _, t := range slices.Clone(a.trays) {
		if t != nil && t.panel != nil && t.panel.rt != nil && !t.panel.rt.closed {
			if t.panel.plat != nil {
				t.panel.plat.Close()
			}
			if a.plat == nil && t.panel.rt != nil && !t.panel.rt.closed {
				t.panel.rt.closeRuntime()
			}
		}
	}
	for _, w := range a.postOrderWindows(a.windows) {
		if w != nil && !w.closed {
			if w.handle != nil {
				w.handle.Close()
			} else {
				w.closeRuntime()
			}
			if a.plat == nil && !w.closed {
				w.closeRuntime()
			}
		}
	}
	// Stop the render thread before entering any blocking native message box.
	if a.executor != nil && a.executor.deferConfigure() {
		a.executor.shutdown(nil)
	}

	// Step 4: show the blocking native non-GPU error dialog if policy allows.
	if dialogBox != nil {
		a.gpuErrorDialogShown = true
		dialogBox.ShowFatalMessage(dialogTitle, dialogMsg)
	}

	// Step 5: stop the event loop / release resources unconditionally (even when
	// SetQuitOnLastWindowClosed(false) is active or a wedged render thread timed
	// out during shutdown).
	a.quitFatal()
}
