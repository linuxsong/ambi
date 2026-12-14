//go:build linux && !android && (amd64 || arm64)

package ui

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"runtime"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
	"github.com/linuxsong/ambi/internal/gpu/wgpunative"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/platform/linuxdesktop"
	"github.com/linuxsong/ambi/internal/platform/wayland"
	"github.com/linuxsong/ambi/internal/platform/x11"
)

// waylandGPUProbeError attaches the OpenReport from a failed Wayland startup
// GPU probe so newPlatform can emit AMBI_GPU_INFO=1 and wrap as *GPUError only
// when Wayland failure is fatal (not when falling back to X11 succeeds).
type waylandGPUProbeError struct {
	report *wgpunative.OpenReport
	err    error
}

func (e *waylandGPUProbeError) Error() string { return e.err.Error() }
func (e *waylandGPUProbeError) Unwrap() error { return e.err }

func showStartupPlatformFatalDialog(title, message string) {
	(&linuxdesktop.Services{}).ShowFatalMessage(title, message)
}

// D1671 requires GNOME and KDE hardware acceptance and the stage 2 clipboard,
// input method, and cursor shape features before automatic Wayland selection
// with DISPLAY. Stage 2 is in main; hardware acceptance is still pending.
const preferWaylandWithX11 = false

func newPlatform() (platform.Platform, error) {
	mode, set := os.LookupEnv("AMBI_WINDOW_BACKEND")
	if !set {
		mode = "auto"
	}
	hasWayland := os.Getenv("WAYLAND_DISPLAY") != "" || os.Getenv("WAYLAND_SOCKET") != ""
	hasX11 := os.Getenv("DISPLAY") != ""
	// ADR-056 §4.5: in auto mode when X11 fallback is available, reject
	// falling back to a software adapter on Wayland so selection falls back to X11.
	excludeSoftwareOnProbe := mode == "auto" && hasX11
	plat, err := selectLinuxBackend(mode, hasWayland, hasX11, preferWaylandWithX11,
		func() (platform.Platform, error) {
			return wayland.New(func(t platform.SurfaceTarget) error {
				return checkWaylandSurface(t, excludeSoftwareOnProbe)
			})
		}, x11.New)
	if err != nil {
		return nil, finalizeLinuxPlatformError(err)
	}
	return plat, nil
}

func finalizeLinuxPlatformError(err error) error {
	if err == nil {
		return nil
	}
	var probeErr *waylandGPUProbeError
	if errors.As(err, &probeErr) {
		printGPUInfoReportIfEnabled(probeErr.report, "wayland")
		return wrapGPUError(GPUStageDevice, err)
	}
	return err
}

// checkWaylandSurface runs a transient, self-contained Wayland WSI probe on
// the calling thread and closes its temporary GPU context before returning.
// Per D3326 Q3=B and ADR-040 stage 2, the probe device is never handed off
// across threads to the persistent render thread or retained by windowless
// tray-only apps.
func checkWaylandSurface(t platform.SurfaceTarget, excludeSoftware bool) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	ctx, rep, _, err := openGPUContextWithOptions(&t, wgpunative.OpenOptions{
		ExcludeSoftware: excludeSoftware,
	})
	if err != nil {
		return &waylandGPUProbeError{report: rep, err: err}
	}
	defer ctx.Close()
	s, err := ctx.NewSurface(t)
	if err != nil {
		if rep != nil {
			rep.ErrorStage = webgpu.StageSurface
			rep.Error = err.Error()
		}
		return &waylandGPUProbeError{report: rep, err: webgpu.WrapStage(webgpu.StageSurface, err)}
	}
	s.Close()
	return nil
}

func selectLinuxBackend(mode string, hasWayland, hasX11, preferWayland bool, waylandNew, x11New func() (platform.Platform, error)) (platform.Platform, error) {
	try := func(name string, open func() (platform.Platform, error)) (platform.Platform, error) {
		p, err := open()
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		slog.Debug("ambi window backend", "backend", name)
		return p, nil
	}
	switch mode {
	case "wayland":
		return try("wayland", waylandNew)
	case "x11":
		return try("x11", x11New)
	case "auto":
	default:
		return nil, fmt.Errorf("unknown AMBI_WINDOW_BACKEND %q (expected auto, wayland or x11)", mode)
	}
	if hasX11 && !preferWayland {
		slog.Info("Selecting X11 in auto mode", "reason", "automatic Wayland selection awaits GNOME and KDE hardware acceptance")
		return try("x11", x11New)
	}
	var waylandErr error
	if hasWayland {
		var p platform.Platform
		p, waylandErr = try("wayland", waylandNew)
		if waylandErr == nil || !hasX11 {
			return p, waylandErr
		}
		slog.Info("Wayland probe failed, trying X11", "error", waylandErr)
	}
	if !hasX11 {
		return nil, errors.New("no Wayland or X11 display: set WAYLAND_DISPLAY, WAYLAND_SOCKET or DISPLAY")
	}
	p, err := try("x11", x11New)
	if err != nil {
		return nil, errors.Join(waylandErr, err)
	}
	return p, nil
}

func init() {
	consumeForwardedActivationToken = func() {
		if wayland.TakeStartupActivationToken() == "" {
			_ = os.Unsetenv("XDG_ACTIVATION_TOKEN")
		}
	}
}

func startupActivationToken() string {
	if token := wayland.PeekStartupActivationToken(); token != "" {
		return token
	}
	return os.Getenv("XDG_ACTIVATION_TOKEN")
}
