package ui

import (
	"image"

	"github.com/linuxsong/ambi/internal/gpu"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/scene"
)

// gpuOpenOptions configures backend adapter selection during recovery phases.
type gpuOpenOptions struct {
	ExcludeSoftware bool
	ForceSoftware   bool
}

// gpuBackend creates window surfaces; nil means no rendering (headless).
type gpuBackend interface {
	newSurface(t platform.SurfaceTarget) (gpuSurface, error)
	// failed reports a device error that makes the shared device unusable.
	failed() bool
	// reset drops the device; surfaces must be closed first.
	reset()
}

// configurableGPUBackend is optionally implemented by a gpuBackend that
// supports adapter selection policies for recovery and abandoned-surface
// quota tracking.
type configurableGPUBackend interface {
	setOpenOptions(opts gpuOpenOptions)
	canFallbackSoftware() bool
	usingSoftware() bool
	abandonedOverflow() bool
}

// screenshotBackend is optionally implemented by a gpuBackend that supports
// offscreen image rendering and image cache release on its owning thread.
type screenshotBackend interface {
	renderImage(sc *scene.Scene, r scene.GlyphRasterizer) (*image.RGBA, error)
	releaseImages(keys []uint64)
}

// sharedContextBackend is optionally implemented by a gpuBackend that exposes
// its active window context so offscreen screenshots reuse shared caches.
type sharedContextBackend interface {
	activeContext() *gpu.Context
}

// gpuSurface renders scenes to one window.
type gpuSurface interface {
	Configure(width, height int) error
	// Render presents sc; it returns errSkipped when the frame could not be
	// shown now (occluded, timeout) and should be retried.
	Render(sc *scene.Scene, r scene.GlyphRasterizer) error
	Close()
}

func backendAbandonedOverflow(b gpuBackend) bool {
	if cb, ok := b.(configurableGPUBackend); ok {
		return cb.abandonedOverflow()
	}
	return false
}
