package core

import "github.com/linuxsong/ambi/internal/platform"

type outboundPermit uint8

const (
	// outboundAborted is the zero-value fail-closed permit: FFI fatal is tripped
	// or the receiver is nil/uninitialized. Callers must issue zero native calls
	// and must not fall back to headless state mutation.
	outboundAborted outboundPermit = iota
	// outboundHeadless permits pure headless state handling when no native
	// platform backend is attached and the process FFI fatal latch is clear.
	outboundHeadless
	// outboundNative permits outbound calls through the returned native handle.
	outboundNative
)

// ffiOutboundAllowed is the single read site in core for the process-wide FFI
// fatal latch.
func ffiOutboundAllowed() bool {
	return !platform.ActiveFFITripped()
}

// acquirePlatformOutbound resolves a's current native platform backend together
// with a fail-closed three-state permit for canonical teardown and low-level
// host controls (intentionally ignoring h.isStopping so normal Quit teardown
// still detaches native watchers/handlers). Safe to call from any goroutine.
func (a *App) acquirePlatformOutbound() (platform.Platform, outboundPermit) {
	if a == nil || !ffiOutboundAllowed() {
		return nil, outboundAborted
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
	if w == nil || !ffiOutboundAllowed() {
		return nil, outboundAborted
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
	if a == nil || !ffiOutboundAllowed() {
		return nil, outboundAborted
	}
	if h := a.host.Load(); h != nil && h.isStopping() {
		return nil, outboundAborted
	}
	if plat := a.currentPlatform(); plat != nil {
		return plat, outboundNative
	}
	return nil, outboundHeadless
}

// admitWindowOutbound resolves w's window handle for starting new outbound host
// requests (Admission primitive).
func (w *Window) admitWindowOutbound() (platform.Window, outboundPermit) {
	if w == nil || !ffiOutboundAllowed() {
		return nil, outboundAborted
	}
	if w.app != nil {
		if h := w.app.host.Load(); h != nil && h.isStopping() {
			return nil, outboundAborted
		}
	}
	if w.plat != nil {
		return w.plat, outboundNative
	}
	return nil, outboundHeadless
}

// admitUserCallback reports whether business/user callbacks may be invoked on a.
func (a *App) admitUserCallback() bool {
	return a != nil && ffiOutboundAllowed()
}

func (h *realAppHost) withGPUOp(fn func() error) error {
	if h == nil || !ffiOutboundAllowed() {
		return nil
	}
	h.gpuOpDepth++
	defer func() {
		h.gpuOpDepth--
	}()
	err := fn()
	if !ffiOutboundAllowed() {
		return nil
	}
	return err
}

func (h *realAppHost) withGPUOpVoid(fn func()) {
	if h == nil || !ffiOutboundAllowed() {
		return
	}
	h.gpuOpDepth++
	defer func() {
		h.gpuOpDepth--
	}()
	fn()
}
