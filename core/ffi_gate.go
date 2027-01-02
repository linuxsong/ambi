package core

import (
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/text"
)

func init() {
	// Bridge DirectWrite COM FFI fatal panics permanently to the single
	// process-wide direct-exit handler (ADR-127 §6.3, D4723).
	text.SetFFIPanicHandler(platform.FatalFFIPanic)
}

type outboundPermit uint8

const (
	// outboundDenied is the zero-value fail-closed permit: the receiver is
	// nil/uninitialized or an admission check rejected a stopping realAppHost.
	// Callers must issue zero native calls and must not fall back to headless
	// state mutation.
	outboundDenied outboundPermit = iota
	// outboundHeadless permits pure headless state handling when no native
	// platform backend is attached.
	outboundHeadless
	// outboundNative permits outbound calls through the returned native handle.
	outboundNative
)

// acquirePlatformOutbound resolves a's current native platform backend together
// with a fail-closed three-state permit for canonical teardown and low-level
// host controls (intentionally ignoring h.isStopping so normal Quit teardown
// still detaches native watchers/handlers). Safe to call from any goroutine.
func (a *App) acquirePlatformOutbound() (platform.Platform, outboundPermit) {
	if a == nil {
		return nil, outboundDenied
	}
	if plat := a.currentPlatform(); plat != nil {
		return plat, outboundNative
	}
	return nil, outboundHeadless
}

// acquireWindowOutbound resolves w's native window handle together with a
// fail-closed three-state permit for canonical teardown and low-level host
// controls.
func (w *Window) acquireWindowOutbound() (platform.Window, outboundPermit) {
	if w == nil {
		return nil, outboundDenied
	}
	if w.plat != nil {
		return w.plat, outboundNative
	}
	return nil, outboundHeadless
}

// admitPlatformOutbound resolves a's backend for starting new outbound host
// requests (Admission primitive). Unlike acquirePlatformOutbound, it also fails
// closed when a realAppHost is attached and stopping, while still permitting
// headless/mock attachPlatform(fake) apps with host == nil.
func (a *App) admitPlatformOutbound() (platform.Platform, outboundPermit) {
	if a == nil {
		return nil, outboundDenied
	}
	if h := a.host.Load(); h != nil && h.isStopping() {
		return nil, outboundDenied
	}
	if plat := a.currentPlatform(); plat != nil {
		return plat, outboundNative
	}
	return nil, outboundHeadless
}

// admitWindowOutbound resolves w's window handle for starting new outbound host
// requests (Admission primitive).
func (w *Window) admitWindowOutbound() (platform.Window, outboundPermit) {
	if w == nil {
		return nil, outboundDenied
	}
	if w.app != nil {
		if h := w.app.host.Load(); h != nil && h.isStopping() {
			return nil, outboundDenied
		}
	}
	if w.plat != nil {
		return w.plat, outboundNative
	}
	return nil, outboundHeadless
}

func (h *realAppHost) withGPUOp(fn func() error) error {
	if h == nil {
		return nil
	}
	h.gpuOpDepth++
	completed := false
	defer func() {
		h.gpuOpDepth--
		if h.gpuOpDepth != 0 {
			return
		}
		if completed {
			h.notifyWaitersAtHostSafepoint()
			h.maybeEnqueueUIPumpAtSafepoint()
			return
		}
		h.maybeEnqueueUIPumpAtSafepointSafe()
	}()
	err := fn()
	completed = true
	return err
}

func (h *realAppHost) withGPUOpVoid(fn func()) {
	if h == nil {
		return
	}
	h.gpuOpDepth++
	completed := false
	defer func() {
		h.gpuOpDepth--
		if h.gpuOpDepth != 0 {
			return
		}
		if completed {
			h.notifyWaitersAtHostSafepoint()
			h.maybeEnqueueUIPumpAtSafepoint()
			return
		}
		h.maybeEnqueueUIPumpAtSafepointSafe()
	}()
	fn()
	completed = true
}
