//go:build linux && !android && (amd64 || arm64)

package ui

import (
	"errors"
	"strings"
	"testing"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
	"github.com/linuxsong/ambi/internal/gpu/wgpunative"
	"github.com/linuxsong/ambi/internal/platform"
)

func TestLinuxBackendSelection(t *testing.T) {
	// A failed FIFO probe stands in for the registry check in wayland.New.
	const noFIFO = "wp_fifo_manager_v1 is missing"
	for _, c := range []struct {
		mode                             string
		wayland, display, fifo, x11Fails bool
		// Backend attempts and errors before and after the hardware gate opens.
		before, after, errBefore, errAfter string
	}{
		{"auto", true, true, true, false, "x", "w", "", ""},
		{"auto", true, true, false, false, "x", "wx", "", ""},
		{"auto", true, true, true, true, "x", "w", "x11: failed", ""},
		{"auto", true, true, false, true, "x", "wx", "x11: failed", "x11: failed"},
		{"auto", true, false, true, false, "w", "w", "", ""},
		{"auto", true, false, false, false, "w", "w", noFIFO, noFIFO},
		{"auto", false, true, false, false, "x", "x", "", ""},
		{"auto", false, false, false, false, "", "", "no Wayland or X11", "no Wayland or X11"},
		{"wayland", true, true, true, false, "w", "w", "", ""},
		{"wayland", true, true, false, false, "w", "w", noFIFO, noFIFO},
		{"wayland", false, false, true, false, "w", "w", "", ""},
		{"wayland", true, false, false, false, "w", "w", noFIFO, noFIFO},
		{"x11", true, true, true, false, "x", "x", "", ""},
		{"x11", true, true, false, false, "x", "x", "", ""},
		{"x11", true, false, true, true, "x", "x", "x11: failed", "x11: failed"},
		{"x11", true, false, false, true, "x", "x", "x11: failed", "x11: failed"},
		{"bad", true, true, true, false, "", "", "unknown", "unknown"},
		{"", true, true, true, false, "", "", "unknown", "unknown"},
	} {
		for _, prefer := range []bool{false, true} {
			calls := ""
			wl := func() (platform.Platform, error) {
				calls += "w"
				if !c.fifo {
					return nil, errors.New(noFIFO)
				}
				return nil, nil
			}
			x11 := func() (platform.Platform, error) {
				calls += "x"
				if c.x11Fails {
					return nil, errors.New("failed")
				}
				return nil, nil
			}
			want, wantErr := c.before, c.errBefore
			if prefer {
				want, wantErr = c.after, c.errAfter
			}
			_, err := selectLinuxBackend(c.mode, c.wayland, c.display, prefer, wl, x11)
			if calls != want || (err == nil) != (wantErr == "") || err != nil && !strings.Contains(err.Error(), wantErr) {
				t.Errorf("preferWayland=%t %+v: calls %q, err %v", prefer, c, calls, err)
			}
		}
	}
}

func TestRejectedWaylandDriverRoutesByBackend(t *testing.T) {
	rejected := &wgpunative.RejectedWaylandDriverError{ID: 13, Name: "llvmpipe", Reason: "test WSI failure"}
	probe := func() (platform.Platform, error) { return nil, rejected }
	for _, mode := range []string{"auto", "wayland"} {
		t.Run(mode, func(t *testing.T) {
			fallback := false
			_, err := selectLinuxBackend(mode, true, true, true, probe, func() (platform.Platform, error) {
				fallback = true
				return nil, nil
			})
			if mode == "auto" {
				if !fallback || err != nil {
					t.Fatalf("auto: tried X11=%t, err=%v", fallback, err)
				}
			} else if fallback || !errors.Is(err, rejected) || !strings.Contains(err.Error(), "driverID 13") {
				t.Fatalf("explicit Wayland: tried X11=%t, err=%v", fallback, err)
			}
		})
	}
}

func TestWaylandGPUProbeErrorWrappedAsGPUError(t *testing.T) {
	rep := &wgpunative.OpenReport{
		FormatVersion: wgpunative.DiagnosticReportVersion,
		ErrorStage:    webgpu.StageAdapter,
		Error:         "no adapters",
	}
	probeErr := &waylandGPUProbeError{
		report: rep,
		err:    webgpu.WrapStage(webgpu.StageAdapter, errors.New("no adapters")),
	}
	_, rawErr := selectLinuxBackend("wayland", true, false, true,
		func() (platform.Platform, error) { return nil, probeErr },
		func() (platform.Platform, error) { return nil, nil },
	)
	finalErr := finalizeLinuxPlatformError(rawErr)
	var ge *GPUError
	if !errors.As(finalErr, &ge) || ge.Stage != GPUStageAdapter {
		t.Fatalf("finalizeLinuxPlatformError = %v, want *GPUError{Stage: GPUStageAdapter}", finalErr)
	}
	if !errors.Is(finalErr, ErrNoRenderer) {
		t.Fatalf("finalErr %v does not match ErrNoRenderer", finalErr)
	}
}
