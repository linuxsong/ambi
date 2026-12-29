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
// with a fail-closed three-state permit. Safe to call from any goroutine.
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
// fail-closed three-state permit.
func (w *Window) acquireWindowOutbound() (platform.Window, outboundPermit) {
	if w == nil || !ffiOutboundAllowed() {
		return nil, outboundAborted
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
