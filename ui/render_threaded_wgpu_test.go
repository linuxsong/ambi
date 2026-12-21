//go:build (darwin && !ios && arm64 && !ambi_metal_native) || (linux && !android && (amd64 || arm64)) || (windows && amd64)

package ui

import (
	"errors"
	"image/color"
	"path/filepath"
	"strings"
	"testing"

	"github.com/linuxsong/ambi/internal/gpu"
	"github.com/linuxsong/ambi/internal/gpu/webgpu"
	"github.com/linuxsong/ambi/internal/gpu/wgpunative"
	"github.com/linuxsong/ambi/internal/platform"
)

// TestThreadedRenderRealWGPUNativeOffscreenAndGlyphs exercises the real
// contextGPUBackend and lock-free text.GlyphRasterizer running end-to-end on
// threadedRenderExecutor's OS-locked render thread.
func TestThreadedRenderRealWGPUNativeOffscreenAndGlyphs(t *testing.T) {
	backend := newGPUBackend()
	if backend == nil {
		t.Skip("GPU backend unavailable on this target")
	}

	view := newView(func(*Cx) Element {
		return Div().ID("root").Column().Width(160).Height(120).Background(White).
			Child(Div().ID("swatch").Width(80).Height(40).Background(RGB(0xff0000))).
			Child(Text("Hi").ID("txt").FontSize(24).TextColor(Black))
	})
	h := NewHeadless(view, HeadlessOptions{Width: 160, Height: 120, Scale: 1, ManualClock: true})
	defer h.Close()

	var exec *threadedRenderExecutor
	h.do(func() {
		exec = newThreadedRenderExecutor(h.app, backend)
		exec.signal = newExecutorSignal(platform.Platform(nil))
		h.app.executor = exec
	})
	defer h.do(func() {
		if exec != nil {
			exec.shutdown(nil)
		}
		h.app.executor = inlineRenderExecutor{}
	})

	img, err := h.Screenshot()
	if err != nil {
		if errors.Is(err, ErrNoRenderer) || strings.Contains(err.Error(), "no suitable adapter") {
			t.Skipf("real wgpu-native renderer unavailable: %v", err)
		}
		t.Fatalf("threaded wgpunative screenshot failed: %v", err)
	}
	if b := img.Bounds(); b.Dx() != 160 || b.Dy() != 120 {
		t.Fatalf("screenshot bounds = %v, want 160x120", b)
	}

	// Verify the red swatch rendered faithfully.
	gotRed := img.RGBAAt(40, 20)
	if gotRed != (color.RGBA{R: 255, G: 0, B: 0, A: 255}) {
		t.Fatalf("swatch center pixel (40,20) = %+v, want {255 0 0 255}", gotRed)
	}

	// Verify the white background and at least one non-white glyph pixel in the text row.
	gotBg := img.RGBAAt(140, 100)
	if gotBg != (color.RGBA{R: 255, G: 255, B: 255, A: 255}) {
		t.Fatalf("background pixel (140,100) = %+v, want {255 255 255 255}", gotBg)
	}
	foundGlyphInk := false
	for y := 40; y < 80 && !foundGlyphInk; y++ {
		for x := 0; x < 120; x++ {
			px := img.RGBAAt(x, y)
			if px.R < 200 || px.G < 200 || px.B < 200 {
				foundGlyphInk = true
				break
			}
		}
	}
	if !foundGlyphInk {
		t.Fatal("expected rasterized glyph pixels for \"Hi\" text via lock-free GlyphRasterizer")
	}

	var stopped bool
	h.do(func() {
		exec.shutdown(nil)
		h.app.executor = inlineRenderExecutor{}
		stopped = exec.isStopped()
		exec = nil
	})
	if !stopped {
		t.Fatal("threadedRenderExecutor did not stop cleanly on shutdown")
	}
}

func TestOpenGPUContextExhaustedSkipsLibraryLoad(t *testing.T) {
	t.Setenv(wgpunative.LibraryEnv, filepath.Join(t.TempDir(), "nonexistent_wgpu_lib.dylib"))
	quota := gpu.NewAbandonedQuota()
	quota.Add(gpu.MaxProcessAbandonedSurfaces + 1)

	ctx, rep, wd, err := openGPUContextWithQuota(nil, wgpunative.OpenOptions{}, quota)
	if ctx != nil || wd != nil {
		t.Fatalf("expected nil context/wayland info when quota exhausted, got ctx=%v wd=%v", ctx, wd)
	}
	st, ok := webgpu.StageOf(err)
	if !ok || st != webgpu.StageDeviceLost {
		t.Fatalf("openGPUContextWithQuota stage = (%v, %v), want StageDeviceLost before Load() (err=%v)", st, ok, err)
	}
	if rep == nil || rep.ErrorStage != webgpu.StageDeviceLost {
		t.Fatalf("OpenReport = %+v, want ErrorStage=StageDeviceLost", rep)
	}
	if gpu.ProcessAbandonedSurfaces() != 0 {
		t.Fatalf("isolated quota test polluted ProcessAbandonedSurfaces=%d", gpu.ProcessAbandonedSurfaces())
	}
}
