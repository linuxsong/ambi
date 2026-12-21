//go:build darwin && !ios && arm64 && ambi_metal_native

package ui

import (
	"fmt"
	"log/slog"
	"os"

	"github.com/linuxsong/ambi/internal/gpu"
	"github.com/linuxsong/ambi/internal/gpu/metalnative"
	"github.com/linuxsong/ambi/internal/gpu/webgpu"
	"github.com/linuxsong/ambi/internal/platform"
)

const metalNativeMaxInFlight = 3

// metalDriver opens the native macOS Metal backend without wgpu-native.
// Software fallback is disabled so failures surface explicitly.
type metalDriver struct {
	lastReport *metalnative.OpenReport
}

var _ contextBackendDriver = (*metalDriver)(nil)

func newGPUBackend() gpuBackend {
	return &contextGPUBackend{presentMode: "FIFO", driver: &metalDriver{}}
}

func (d *metalDriver) canFallbackSoftware(bool) bool {
	return false
}

func (d *metalDriver) open(target *platform.SurfaceTarget, opts gpuOpenOptions) (*gpu.Context, error) {
	ctx, rep, err := openMetalGPUContextWithQuota(target, opts, nil)
	d.lastReport = rep
	if err != nil {
		if target != nil {
			printMetalGPUInfoReportIfEnabled(rep, windowBackendLabel(target.Kind))
		}
		return nil, err
	}
	return ctx, nil
}

func (d *metalDriver) onContextOpened(info webgpu.AdapterInfo) {
	logSelectedMetalAdapter(info, metalNativeMaxInFlight)
}

func (d *metalDriver) onSurfaceResult(openedCtx bool, kind platform.SurfaceKind, _ webgpu.TextureFormat, _ string, err error) {
	if !openedCtx || d.lastReport == nil {
		return
	}
	if err != nil {
		d.lastReport.ErrorStage = webgpu.StageSurface
		d.lastReport.Error = err.Error()
	}
	printMetalGPUInfoReportIfEnabled(d.lastReport, windowBackendLabel(kind))
}

func (d *metalDriver) reset() {
	d.lastReport = nil
}

func openGPUContext(target *platform.SurfaceTarget) (*gpu.Context, error) {
	ctx, _, err := openMetalGPUContextWithQuota(target, gpuOpenOptions{}, nil)
	return ctx, err
}

func newMetalErrorOpenReport(stage webgpu.Stage, err error) *metalnative.OpenReport {
	return &metalnative.OpenReport{
		FormatVersion: metalnative.DiagnosticReportVersion,
		Backend:       webgpu.BackendMetal,
		AdapterFilter: os.Getenv(metalnative.AdapterEnv),
		MaxInFlight:   metalNativeMaxInFlight,
		ErrorStage:    stage,
		Error:         err.Error(),
	}
}

func wrapMetalOpenError(err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("native metal backend open failed (no wgpu fallback; rebuild without ambi_metal_native to use wgpu): %w", err)
}

func openMetalGPUContextWithQuota(target *platform.SurfaceTarget, opts gpuOpenOptions, quota *gpu.AbandonedQuota) (ctx *gpu.Context, report *metalnative.OpenReport, err error) {
	defer func() {
		if target == nil && report != nil {
			printMetalGPUInfoReportIfEnabled(report, "offscreen")
		}
	}()
	if err = checkAbandonedQuota(quota); err != nil {
		return nil, newMetalErrorOpenReport(webgpu.StageDeviceLost, err), err
	}
	var device *metalnative.Device
	device, report, err = metalnative.OpenWithOptions(metalnative.OpenOptions{
		ExcludeSoftware:         opts.ExcludeSoftware,
		ForceSoftware:           opts.ForceSoftware,
		MaxInFlight:             metalNativeMaxInFlight,
		SuppressDiagnosticPrint: true,
	})
	if err != nil {
		wrapped := wrapMetalOpenError(err)
		if report != nil {
			report.Error = wrapped.Error()
		}
		return nil, report, wrapped
	}
	ctx, err = gpu.NewContextWithQuota(device, quota)
	if err != nil {
		wrapped := wrapMetalOpenError(err)
		if report != nil {
			st, ok := webgpu.StageOf(err)
			if !ok {
				st = webgpu.StageDevice
			}
			report.ErrorStage = st
			report.Error = wrapped.Error()
		}
		return nil, report, wrapped
	}
	return ctx, report, nil
}

func logSelectedMetalAdapter(info webgpu.AdapterInfo, maxInFlight int) {
	slog.Info("ambi GPU adapter",
		"name", info.Name,
		"driver", info.Driver,
		"description", info.Description,
		"backend", info.Backend.String(),
		"type", info.Type.String(),
		"virtual", info.Virtual,
		"vendorID", fmt.Sprintf("0x%04x", info.VendorID),
		"deviceID", fmt.Sprintf("0x%04x", info.DeviceID),
		"maxTextureDimension2D", info.MaxTextureDimension2D,
		"maxInFlight", maxInFlight,
	)
}

func printMetalGPUInfoReportIfEnabled(report *metalnative.OpenReport, windowBackend string) {
	if os.Getenv(metalnative.InfoEnv) != "1" || report == nil {
		return
	}
	fmt.Fprint(os.Stderr, report.FormatDiagnosticReport(windowBackend, os.Environ()))
}
