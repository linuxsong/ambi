//go:build ambi_gpufault

package ui

import (
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/gpu"
	"github.com/linuxsong/ambi/internal/gpu/webgpu"
	"github.com/linuxsong/ambi/internal/gpu/webgputest"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/scene"
)

type faultWebGPUBackend struct {
	mu              sync.Mutex
	quota           *gpu.AbandonedQuota
	ctx             *gpu.Context
	devices         []*webgputest.Device
	resets          atomic.Int32
	onRenderSuccess func()
}

func (b *faultWebGPUBackend) ensureQuota() *gpu.AbandonedQuota {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.quota == nil {
		b.quota = gpu.NewAbandonedQuota()
	}
	return b.quota
}

func (b *faultWebGPUBackend) newSurface(t platform.SurfaceTarget) (gpuSurface, error) {
	b.mu.Lock()
	if b.quota == nil {
		b.quota = gpu.NewAbandonedQuota()
	}
	quota := b.quota
	if b.ctx == nil {
		d := webgputest.New()
		d.Strict = true
		ctx, err := gpu.NewContextWithQuota(d, quota)
		if err != nil {
			b.mu.Unlock()
			return nil, err
		}
		b.ctx = ctx
		b.devices = append(b.devices, d)
	}
	ctx := b.ctx
	b.mu.Unlock()
	s, err := ctx.NewSurface(t)
	if err != nil {
		return nil, err
	}
	return &quotaTestSurface{s: s, onSuccess: b.onRenderSuccess}, nil
}

func (b *faultWebGPUBackend) failed() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.ctx != nil && b.ctx.DeviceError() != nil
}
func (b *faultWebGPUBackend) abandonedOverflow() bool  { return b.ensureQuota().Overflow() }
func (b *faultWebGPUBackend) abandonedExhausted() bool { return b.ensureQuota().Exhausted() }

func (b *faultWebGPUBackend) reset() {
	b.resets.Add(1)
	b.mu.Lock()
	ctx := b.ctx
	b.ctx = nil
	b.mu.Unlock()
	if ctx != nil {
		ctx.Close()
	}
}

func TestFaultInjectionLost4ReachesFatalDeviceLostEndgame(t *testing.T) {
	t.Setenv(gpuErrorDialogEnv, "0")
	t.Cleanup(func() { webgpu.SetFaultForTest("") })

	for _, threaded := range []bool{false, true} {
		mode := "inline"
		if threaded {
			mode = "threaded"
		}
		t.Run(mode, func(t *testing.T) {
			webgpu.SetFaultForTest("lost:4")
			plat := newScriptedPlatform()
			backend := &faultWebGPUBackend{}

			err := runWithPlatform(AppOptions{}, plat, testFonts(t), backend, threaded, nil, nil, nil, func(app *App) {
				app.OnError(func(error) {})
				app.OpenWindow(WindowOptions{Title: "FaultLost4", Width: 160, Height: 120}, newView(func(*Cx) Element { return Div().Size(80) }))
			})
			var ge *GPUError
			if !errors.As(err, &ge) || ge.Stage != GPUStageDeviceLost {
				t.Fatalf("AMBI_GPU_FAULT=lost:4 Run = %v, want GPUStageDeviceLost", err)
			}
			for _, w := range plat.windows {
				if !w.closed.Load() {
					t.Fatal("window remained open after AMBI_GPU_FAULT=lost:4 fatal endgame")
				}
			}
			backend.mu.Lock()
			for i, d := range backend.devices {
				if len(d.Violations) != 0 {
					t.Errorf("device %d Strict violations: %v", i, d.Violations)
				}
			}
			backend.mu.Unlock()
		})
	}
}

func TestFaultInjectionSurfaceAndPresentStages(t *testing.T) {
	t.Setenv(gpuErrorDialogEnv, "0")
	t.Cleanup(func() { webgpu.SetFaultForTest("") })

	t.Run("surface_startup_fault", func(t *testing.T) {
		webgpu.SetFaultForTest("surface:1")
		plat := newScriptedPlatform()
		backend := &faultWebGPUBackend{}
		err := runWithPlatform(AppOptions{}, plat, testFonts(t), backend, true, nil, nil, nil, func(app *App) {
			app.OnError(func(error) {})
			app.OpenWindow(WindowOptions{Title: "FaultSurf", Width: 160, Height: 120}, newView(func(*Cx) Element { return Div().Size(80) }))
		})
		var ge *GPUError
		if !errors.As(err, &ge) || ge.Stage != GPUStageSurface {
			t.Fatalf("AMBI_GPU_FAULT=surface:1 Run = %v, want GPUStageSurface", err)
		}
	})

	t.Run("present_1_recovers_via_window_recreate", func(t *testing.T) {
		webgpu.SetFaultForTest("present:1")
		plat := newScriptedPlatform()
		presented := make(chan struct{}, 1)
		backend := &faultWebGPUBackend{
			onRenderSuccess: func() {
				select {
				case presented <- struct{}{}:
				default:
				}
			},
		}
		err := runWithPlatform(AppOptions{}, plat, testFonts(t), backend, true, nil, nil, nil, func(app *App) {
			app.OnError(func(error) {})
			now := time.Unix(6000, 0)
			app.clock = &now
			app.OpenWindow(WindowOptions{Title: "FaultPresent", Width: 160, Height: 120}, newView(func(*Cx) Element { return Div().Size(80) }))
			go func() {
				deadline := time.Now().Add(3 * time.Second)
				for time.Now().Before(deadline) {
					select {
					case <-presented:
						app.Post(func() { app.Quit() })
						return
					default:
					}
					app.Post(func() {
						if len(app.timers) > 0 {
							now = now.Add(200 * time.Millisecond)
							app.runTimers()
						}
					})
					time.Sleep(5 * time.Millisecond)
				}
				app.Post(func() { app.Quit() })
			}()
		})
		if err != nil {
			t.Fatalf("AMBI_GPU_FAULT=present:1 should recover cleanly, got %v", err)
		}
		backend.mu.Lock()
		for i, d := range backend.devices {
			if len(d.Violations) != 0 {
				t.Errorf("device %d Strict violations: %v", i, d.Violations)
			}
		}
		backend.mu.Unlock()
	})
}

var _ = scene.Scene{}
