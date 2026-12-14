//go:build (darwin && !ios && arm64) || (linux && !android && (amd64 || arm64)) || (windows && amd64)

package ui

import (
	"errors"
	"fmt"
	"image"
	"log/slog"
	"os"
	"runtime"
	"sync/atomic"

	"github.com/linuxsong/ambi/internal/gpu"
	"github.com/linuxsong/ambi/internal/gpu/webgpu"
	"github.com/linuxsong/ambi/internal/gpu/wgpunative"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/scene"
)

// wgpuBackend lazily loads wgpu-native and shares one device among windows.
type wgpuBackend struct {
	ctx           *gpu.Context
	offscreen     *gpu.Context
	watch         *gpu.RenderWatch
	driverLabel   string
	presentMode   string
	openOpts      gpuOpenOptions
	lastReport    *wgpunative.OpenReport
	waylandDriver *wgpunative.WaylandDriverInfo
	usingSW       atomic.Bool
}

var (
	_ screenshotBackend      = (*wgpuBackend)(nil)
	_ configurableGPUBackend = (*wgpuBackend)(nil)
)

func newGPUBackend() gpuBackend { return &wgpuBackend{presentMode: "FIFO"} }

func (b *wgpuBackend) setRenderWatch(w *gpu.RenderWatch) {
	b.watch = w
	if b.ctx != nil {
		b.ctx.SetRenderWatch(w)
	}
	if b.offscreen != nil {
		b.offscreen.SetRenderWatch(w)
	}
}

func (b *wgpuBackend) setOpenOptions(opts gpuOpenOptions) {
	b.openOpts = opts
}

func (b *wgpuBackend) canFallbackSoftware() bool {
	return wgpunative.AutoAdapterPolicy() && !b.usingSW.Load()
}

func (b *wgpuBackend) usingSoftware() bool {
	return b.usingSW.Load()
}

func (b *wgpuBackend) abandonedOverflow() bool {
	return gpu.ProcessAbandonedOverflow()
}

func (b *wgpuBackend) abandonedExhausted() bool {
	return gpu.ProcessAbandonedExhausted()
}

func (b *wgpuBackend) renderDiagnostics() (driver, presentMode string) {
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

func (b *wgpuBackend) failed() bool { return b.ctx != nil && b.ctx.DeviceError() != nil }

func (b *wgpuBackend) reset() {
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
	b.lastReport = nil
	b.waylandDriver = nil
	b.usingSW.Store(false)
}

func (b *wgpuBackend) renderImage(sc *scene.Scene, r scene.GlyphRasterizer) (*image.RGBA, error) {
	if b.ctx != nil && !b.failed() {
		img, err := b.ctx.RenderImage(sc, r)
		return img, wrapOffscreenRenderError(b.ctx.DeviceError() != nil, err)
	}
	if b.offscreen != nil && b.offscreen.DeviceError() != nil {
		b.offscreen.Close()
		b.offscreen = nil
	}
	if b.offscreen == nil {
		ctx, _, _, err := openGPUContextWithOptions(nil, wgpunative.OpenOptions{})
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

func (b *wgpuBackend) releaseImages(keys []uint64) {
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

func openGPUContext(target *platform.SurfaceTarget) (*gpu.Context, error) {
	ctx, _, _, err := openGPUContextWithOptions(target, wgpunative.OpenOptions{})
	return ctx, err
}

func newErrorOpenReport(stage webgpu.Stage, err error) *wgpunative.OpenReport {
	return &wgpunative.OpenReport{
		FormatVersion: wgpunative.DiagnosticReportVersion,
		AdapterFilter: os.Getenv(wgpunative.AdapterEnv),
		PresentMode:   "FIFO",
		ErrorStage:    stage,
		Error:         err.Error(),
	}
}

func openGPUContextWithOptions(target *platform.SurfaceTarget, opts wgpunative.OpenOptions) (*gpu.Context, *wgpunative.OpenReport, *wgpunative.WaylandDriverInfo, error) {
	return openGPUContextWithQuota(target, opts, nil)
}

func openGPUContextWithQuota(target *platform.SurfaceTarget, opts wgpunative.OpenOptions, quota *gpu.AbandonedQuota) (*gpu.Context, *wgpunative.OpenReport, *wgpunative.WaylandDriverInfo, error) {
	exhausted, count := gpu.ProcessAbandonedExhausted(), gpu.ProcessAbandonedSurfaces()
	if quota != nil {
		exhausted, count = quota.Exhausted(), quota.Count()
	}
	if exhausted {
		err := webgpu.ForceStage(webgpu.StageDeviceLost, fmt.Errorf("gpu: abandoned surfaces (%d) exceeded process limit (%d)", count, gpu.MaxProcessAbandonedSurfaces))
		return nil, newErrorOpenReport(webgpu.StageDeviceLost, err), nil, err
	}
	library, err := wgpunative.Load()
	if err != nil {
		return nil, newErrorOpenReport(webgpu.StageLibrary, err), nil, err
	}
	device, report, err := wgpunative.OpenWithOptions(library, target, opts)
	if err != nil {
		return nil, report, nil, err
	}
	wd := device.WaylandDriver()
	ctx, err := gpu.NewContextWithQuota(device, quota)
	if err != nil {
		if report != nil {
			st, ok := webgpu.StageOf(err)
			if !ok {
				st = webgpu.StageDevice
			}
			report.ErrorStage = st
			report.Error = err.Error()
		}
		return nil, report, wd, err
	}
	return ctx, report, wd, nil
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

func logSelectedGPUAdapter(info webgpu.AdapterInfo, wd *wgpunative.WaylandDriverInfo) {
	attrs := []any{
		"name", info.Name,
		"driver", info.Driver,
		"description", info.Description,
		"backend", info.Backend.String(),
		"type", info.Type.String(),
		"vendorID", fmt.Sprintf("0x%04x", info.VendorID),
		"deviceID", fmt.Sprintf("0x%04x", info.DeviceID),
		"wgpuVersion", info.WGPUVersion,
		"maxTextureDimension2D", info.MaxTextureDimension2D,
	}
	if wd != nil && wd.Present {
		attrs = append(attrs,
			"wayland", "Wayland Vulkan adapter",
			"driverID", wd.DriverID,
			"driverVersion", wd.DriverVersion,
			"presentMode", wd.PresentMode,
			"mesaPresentModeOverride", wd.MesaPresentModeOverride,
			"mesaHeadlessSwapchain", wd.MesaHeadlessSwapchain,
		)
	}
	slog.Info("ambi GPU adapter", attrs...)
	if info.Software {
		slog.Warn("ambi GPU using software adapter",
			"name", info.Name,
			"driver", info.Driver,
			"backend", info.Backend.String())
	}
}

func printGPUInfoReportIfEnabled(report *wgpunative.OpenReport, windowBackend string) {
	if os.Getenv(wgpunative.InfoEnv) != "1" || report == nil {
		return
	}
	fmt.Fprint(os.Stderr, report.FormatDiagnosticReport(windowBackend, os.Environ()))
}

func (b *wgpuBackend) newSurface(t platform.SurfaceTarget) (gpuSurface, error) {
	openedCtx := false
	if b.ctx == nil {
		ctx, rep, wd, err := openGPUContextWithOptions(&t, wgpunative.OpenOptions{
			ExcludeSoftware: b.openOpts.ExcludeSoftware,
			ForceSoftware:   b.openOpts.ForceSoftware,
		})
		b.lastReport = rep
		b.waylandDriver = wd
		if err != nil {
			printGPUInfoReportIfEnabled(rep, windowBackendLabel(t.Kind))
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
		logSelectedGPUAdapter(info, wd)
	}
	s, err := b.ctx.NewSurface(t)
	if err != nil {
		if openedCtx && b.lastReport != nil {
			b.lastReport.ErrorStage = webgpu.StageSurface
			b.lastReport.Error = err.Error()
			printGPUInfoReportIfEnabled(b.lastReport, windowBackendLabel(t.Kind))
		}
		return nil, wrapGPUError(GPUStageSurface, err)
	}
	if openedCtx && b.lastReport != nil {
		b.lastReport.SurfaceFormat = s.Format()
		b.lastReport.PresentMode = b.presentMode
		printGPUInfoReportIfEnabled(b.lastReport, windowBackendLabel(t.Kind))
	}
	return &wgpuSurface{s: s, ctx: b.ctx}, nil
}

type wgpuSurface struct {
	s   *gpu.Surface
	ctx *gpu.Context
}

func (w *wgpuSurface) SetNextPresentation(frame platform.PresentationFrame) {
	w.s.SetNextPresentation(frame)
}

func (w *wgpuSurface) SetNextValidator(valid func() bool) {
	w.s.SetNextValidator(valid)
}

func (w *wgpuSurface) Configure(width, height int) error {
	if err := w.s.Configure(width, height); err != nil {
		if errors.Is(err, gpu.ErrRevoked) {
			return errRevoked
		}
		return wrapGPUError(GPUStageSurface, err)
	}
	return nil
}

func (w *wgpuSurface) Render(sc *scene.Scene, r scene.GlyphRasterizer) error {
	return surfaceRenderError(w.s.Render(sc, r))
}

func (w *wgpuSurface) releaseImages(keys []uint64) { w.ctx.ReleaseImages(keys) }

func (w *wgpuSurface) Abandon() { w.s.Abandon() }

func (w *wgpuSurface) Close() { w.s.Close() }
