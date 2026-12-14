package ui

import (
	"errors"
	"strings"
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/scene"
)

type fakeSurface struct {
	err    error
	closed bool
}

func (s *fakeSurface) Configure(int, int) error { return nil }
func (s *fakeSurface) Render(*scene.Scene, scene.GlyphRasterizer) error {
	return s.err
}
func (s *fakeSurface) Close() { s.closed = true }

type fakeGPU struct {
	lost   bool
	resets int
}

func (g *fakeGPU) newSurface(platform.SurfaceTarget) (gpuSurface, error) {
	return &fakeSurface{}, nil
}
func (g *fakeGPU) failed() bool { return g.lost }
func (g *fakeGPU) reset()       { g.resets++ }

// A lost device is dropped and its surfaces closed; a device that keeps
// failing stops being recreated after 3 attempts, closes its windows, and
// records a fatal GPUStageDeviceLost error (ADR-056 §4.5, §9.2).
func TestGPULossResetsDeviceAndStopsRetrying(t *testing.T) {
	h := NewHeadless(newView(func(cx *Cx) Element { return Div() }), HeadlessOptions{})
	defer h.Close()
	g := &fakeGPU{lost: true}
	var surfaces []*fakeSurface
	for i := 0; i < 5; i++ {
		s := &fakeSurface{err: errors.New("device lost")}
		surfaces = append(surfaces, s)
		h.Run(func(*App) {
			if h.w.closed {
				return
			}
			h.app.gpu = g
			h.w.surface = s
			h.w.markDirty()
		})
	}
	var closed bool
	var fatalErr *GPUError
	h.Run(func(*App) {
		closed = h.w.closed
		fatalErr = h.app.gpuFatalErr
		h.app.gpu = nil
		h.w.surface = nil
	})
	if !closed {
		t.Fatal("window should close when device recovery gives up (ADR-056 §4.5)")
	}
	if fatalErr == nil || fatalErr.Stage != GPUStageDeviceLost {
		t.Fatalf("gpuFatalErr = %v, want GPUStageDeviceLost", fatalErr)
	}
	// 3 recovery resets + 1 shutdown cleanup reset when the last window closed.
	if g.resets != 4 {
		t.Fatalf("resets = %d, want 4 (3 recovery resets + 1 final shutdown reset)", g.resets)
	}
	for i, s := range surfaces[:4] {
		if !s.closed {
			t.Fatalf("surface %d not closed on recovery/fatal close", i)
		}
	}
	found := false
	for _, err := range h.Errors() {
		var ge *GPUError
		if errors.As(err, &ge) && ge.Stage == GPUStageDeviceLost && strings.Contains(err.Error(), "keeps failing") {
			found = true
		}
	}
	if !found {
		t.Fatalf("no GPUStageDeviceLost give-up error in %v", h.Errors())
	}
}
