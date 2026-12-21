//go:build (darwin && !ios && arm64) || (linux && !android && (amd64 || arm64)) || (windows && amd64)

package ui

import (
	"errors"
	"fmt"
	"image"
	"runtime"
	"sync/atomic"

	"github.com/linuxsong/ambi/internal/gpu"
	"github.com/linuxsong/ambi/internal/gpu/webgpu"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/scene"
)

// contextBackendDriver supplies backend-specific device creation, fallback
// policy, and diagnostics for contextGPUBackend.
type contextBackendDriver interface {
	open(target *platform.SurfaceTarget, opts gpuOpenOptions) (*gpu.Context, error)
	canFallbackSoftware(usingSW bool) bool
	onContextOpened(info webgpu.AdapterInfo)
	onSurfaceResult(openedCtx bool, kind platform.SurfaceKind, format webgpu.TextureFormat, presentMode string, err error)
	reset()
}

// contextGPUBackend shares one *gpu.Context among windows and manages an
// optional offscreen context for screenshots taken before any window opens.
type contextGPUBackend struct {
	ctx         *gpu.Context
	offscreen   *gpu.Context
	watch       *gpu.RenderWatch
	driverLabel string
	presentMode string
	openOpts    gpuOpenOptions
	driver      contextBackendDriver
	usingSW     atomic.Bool
}

var (
	_ screenshotBackend      = (*contextGPUBackend)(nil)
	_ sharedContextBackend   = (*contextGPUBackend)(nil)
	_ configurableGPUBackend = (*contextGPUBackend)(nil)
)

func (b *contextGPUBackend) activeContext() *gpu.Context {
	if b.ctx != nil && !b.failed() {
		return b.ctx
	}
	return nil
}

func (b *contextGPUBackend) setRenderWatch(w *gpu.RenderWatch) {
	b.watch = w
	if b.ctx != nil {
		b.ctx.SetRenderWatch(w)
	}
	if b.offscreen != nil {
		b.offscreen.SetRenderWatch(w)
	}
}

func (b *contextGPUBackend) setOpenOptions(opts gpuOpenOptions) {
	b.openOpts = opts
}

func (b *contextGPUBackend) canFallbackSoftware() bool {
	return b.driver != nil && b.driver.canFallbackSoftware(b.usingSW.Load())
}

func (b *contextGPUBackend) usingSoftware() bool {
	return b.usingSW.Load()
}

func (b *contextGPUBackend) abandonedOverflow() bool {
	return gpu.ProcessAbandonedOverflow()
}

func (b *contextGPUBackend) abandonedExhausted() bool {
	return gpu.ProcessAbandonedExhausted()
}

func (b *contextGPUBackend) renderDiagnostics() (driver, presentMode string) {
	driver = b.driverLabel
	if driver == "" {
		driver = "uninitialized"
	}
	presentMode = b.presentMode
	if presentMode == "" {
		presentMode = "FIFO"
	}
	return driver, presentMode
}

func (b *contextGPUBackend) failed() bool { return b.ctx != nil && b.ctx.DeviceError() != nil }

func (b *contextGPUBackend) reset() {
	if b.ctx != nil {
		b.ctx.Close()
		b.ctx = nil
	}
	if b.offscreen != nil {
		b.offscreen.Close()
		b.offscreen = nil
	}
	b.driverLabel = ""
	b.openOpts = gpuOpenOptions{}
	if b.driver != nil {
		b.driver.reset()
	}
	b.usingSW.Store(false)
}

func (b *contextGPUBackend) openContext(target *platform.SurfaceTarget, opts gpuOpenOptions) (*gpu.Context, error) {
	if b.driver != nil {
		return b.driver.open(target, opts)
	}
	return openGPUContext(target)
}

func (b *contextGPUBackend) renderImage(sc *scene.Scene, r scene.GlyphRasterizer) (*image.RGBA, error) {
	if b.ctx != nil && !b.failed() {
		img, err := b.ctx.RenderImage(sc, r)
		return img, wrapOffscreenRenderError(b.ctx.DeviceError() != nil, err)
	}
	if b.offscreen != nil && b.offscreen.DeviceError() != nil {
		b.offscreen.Close()
		b.offscreen = nil
	}
	if b.offscreen == nil {
		ctx, err := b.openContext(nil, gpuOpenOptions{})
		if err != nil {
			return nil, fmt.Errorf("%w: %w", ErrNoRenderer, wrapGPUError(GPUStageDevice, err))
		}
		b.offscreen = ctx
		b.offscreen.SetRenderWatch(b.watch)
	}
	img, err := b.offscreen.RenderImage(sc, r)
	if err != nil {
		devErr := b.offscreen != nil && b.offscreen.DeviceError() != nil
		wrapped := wrapOffscreenRenderError(devErr, err)
		if devErr {
			b.offscreen.Close()
			b.offscreen = nil
		}
		return nil, wrapped
	}
	return img, nil
}

func (b *contextGPUBackend) releaseImages(keys []uint64) {
	if len(keys) == 0 {
		return
	}
	if b.ctx != nil && !b.failed() {
		b.ctx.ReleaseImages(keys)
		return
	}
	if b.offscreen != nil {
		b.offscreen.ReleaseImages(keys)
	}
}

func checkAbandonedQuota(quota *gpu.AbandonedQuota) error {
	exhausted, count := gpu.ProcessAbandonedExhausted(), gpu.ProcessAbandonedSurfaces()
	if quota != nil {
		exhausted, count = quota.Exhausted(), quota.Count()
	}
	if !exhausted {
		return nil
	}
	return webgpu.ForceStage(webgpu.StageDeviceLost, fmt.Errorf("gpu: abandoned surfaces (%d) exceeded process limit (%d)", count, gpu.MaxProcessAbandonedSurfaces))
}

func windowBackendLabel(kind platform.SurfaceKind) string {
	switch kind {
	case platform.SurfaceMetalLayer:
		return "darwin"
	case platform.SurfaceWin32:
		return "win32"
	case platform.SurfaceXlib:
		return "x11"
	case platform.SurfaceWayland:
		return "wayland"
	default:
		return runtime.GOOS
	}
}

func (b *contextGPUBackend) newSurface(t platform.SurfaceTarget) (gpuSurface, error) {
	openedCtx := false
	if b.ctx == nil {
		ctx, err := b.openContext(&t, b.openOpts)
		if err != nil {
			return nil, wrapGPUError(GPUStageDevice, err)
		}
		b.ctx = ctx
		openedCtx = true
		if b.watch != nil {
			b.ctx.SetRenderWatch(b.watch)
		}
		info := b.ctx.Adapter()
		b.driverLabel = formatAdapterDriver(info)
		b.presentMode = b.ctx.PresentMode()
		b.usingSW.Store(info.Software)
		if b.driver != nil {
			b.driver.onContextOpened(info)
		}
	}
	s, err := b.ctx.NewSurface(t)
	if err != nil {
		if b.driver != nil {
			b.driver.onSurfaceResult(openedCtx, t.Kind, 0, b.presentMode, err)
		}
		return nil, wrapGPUError(GPUStageSurface, err)
	}
	if b.driver != nil {
		b.driver.onSurfaceResult(openedCtx, t.Kind, s.Format(), b.presentMode, nil)
	}
	return &contextSurface{s: s, ctx: b.ctx}, nil
}

type contextSurface struct {
	s   *gpu.Surface
	ctx *gpu.Context
}

func (w *contextSurface) SetNextPresentation(frame platform.PresentationFrame) {
	w.s.SetNextPresentation(frame)
}

func (w *contextSurface) SetNextValidator(valid func() bool) {
	w.s.SetNextValidator(valid)
}

func (w *contextSurface) Configure(width, height int) error {
	if err := w.s.Configure(width, height); err != nil {
		if errors.Is(err, gpu.ErrRevoked) {
			return errRevoked
		}
		return wrapGPUError(GPUStageSurface, err)
	}
	return nil
}

func (w *contextSurface) Render(sc *scene.Scene, r scene.GlyphRasterizer) error {
	return surfaceRenderError(w.s.Render(sc, r))
}

func (w *contextSurface) releaseImages(keys []uint64) { w.ctx.ReleaseImages(keys) }

func (w *contextSurface) Abandon() { w.s.Abandon() }

func (w *contextSurface) Close() { w.s.Close() }
