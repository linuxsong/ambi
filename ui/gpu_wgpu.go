//go:build (darwin && !ios && arm64 && !ambi_metal_native) || (linux && !android && (amd64 || arm64)) || (windows && amd64)

package ui

import (
	"fmt"
	"log/slog"
	"os"

	"github.com/linuxsong/ambi/internal/gpu"
	"github.com/linuxsong/ambi/internal/gpu/webgpu"
	"github.com/linuxsong/ambi/internal/gpu/wgpunative"
	"github.com/linuxsong/ambi/internal/platform"
)

// wgpuDriver lazily loads wgpu-native and supplies adapter selection and
// diagnostics for contextGPUBackend.
type wgpuDriver struct {
	lastReport    *wgpunative.OpenReport
	waylandDriver *wgpunative.WaylandDriverInfo
}

var _ contextBackendDriver = (*wgpuDriver)(nil)

func newGPUBackend() gpuBackend {
	return &contextGPUBackend{presentMode: "FIFO", driver: &wgpuDriver{}}
}

func (d *wgpuDriver) canFallbackSoftware(usingSW bool) bool {
	return wgpunative.AutoAdapterPolicy() && !usingSW
}

func (d *wgpuDriver) open(target *platform.SurfaceTarget, opts gpuOpenOptions) (*gpu.Context, error) {
	ctx, rep, wd, err := openGPUContextWithOptions(target, wgpunative.OpenOptions{
		ExcludeSoftware: opts.ExcludeSoftware,
		ForceSoftware:   opts.ForceSoftware,
	})
	d.lastReport = rep
	d.waylandDriver = wd
	if err != nil {
		if target != nil {
			printGPUInfoReportIfEnabled(rep, windowBackendLabel(target.Kind))
		}
		return nil, err
	}
	return ctx, nil
}

func (d *wgpuDriver) onContextOpened(info webgpu.AdapterInfo) {
	logSelectedGPUAdapter(info, d.waylandDriver)
}

func (d *wgpuDriver) onSurfaceResult(openedCtx bool, kind platform.SurfaceKind, format webgpu.TextureFormat, presentMode string, err error) {
	if !openedCtx || d.lastReport == nil {
		return
	}
	if err != nil {
		d.lastReport.ErrorStage = webgpu.StageSurface
		d.lastReport.Error = err.Error()
		printGPUInfoReportIfEnabled(d.lastReport, windowBackendLabel(kind))
		return
	}
	d.lastReport.SurfaceFormat = format
	d.lastReport.PresentMode = presentMode
	printGPUInfoReportIfEnabled(d.lastReport, windowBackendLabel(kind))
}

func (d *wgpuDriver) reset() {
	d.lastReport = nil
	d.waylandDriver = nil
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
	if err := checkAbandonedQuota(quota); err != nil {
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
