//go:build darwin && !ios && arm64

package darwin

import (
	"errors"
	"fmt"
	"math"
	"sync"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/gpu/wgpunative"

	"github.com/linuxsong/ambi/internal/gpu"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/scene"
)

// TestGUIGPUSmoke clears a real window through internal/gpu: the window's
// CAMetalLayer target feeds a wgpu surface, frames are driven by
// RequestFrame/Frame, and a resize reconfigures and presents synchronously.
// (Test-only dependency on internal/gpu; the package itself imports only
// internal/platform.)
func TestGUIGPUSmoke(t *testing.T) {
	requireVisibleGUI(t)
	lib, err := wgpunative.Load()
	if errors.Is(err, wgpunative.ErrLibraryNotFound) {
		skipOrRequireGPU(t, fmt.Errorf("wgpu-native unavailable (run scripts/fetch-wgpu.sh): %w", err))
	}
	if err != nil {
		t.Fatal(err)
	}
	rec := &recorder{}
	w := openWindow(t, platform.WindowOptions{Title: "ambi gpu smoke", Width: 240, Height: 160, Resizable: true}, rec)

	var (
		mu        sync.Mutex
		ctx       *gpu.Context
		surf      *gpu.Surface
		presented int
		attempts  int
		renderErr error
		sc        scene.Scene
		pw, ph    int
	)
	configure := func() {
		width, height, scale := w.Size()
		pw, ph = int(math.Round(float64(width*scale))), int(math.Round(float64(height*scale)))
		if err := surf.Configure(pw, ph); err != nil {
			panic(err)
		}
	}
	onMain(t, func() {
		target := w.Target()
		var err error
		device, err := wgpunative.Open(lib, &target)
		if err != nil {
			panic(err)
		}
		if ctx, err = gpu.NewContext(device); err != nil {
			panic(err)
		}
		if surf, err = ctx.NewSurface(target); err != nil {
			panic(err)
		}
		configure()
		// wgpu must have adopted our CAMetalLayer (it assigns the device).
		if send(w.layer, "device") == 0 {
			panic("wgpu did not configure the window's CAMetalLayer")
		}
	})
	t.Cleanup(func() {
		onMain(t, func() {
			surf.Close()
			if err := ctx.DeviceError(); err != nil {
				t.Errorf("device error: %v", err)
			}
			ctx.Close()
		})
	})
	teal := scene.Color{R: 0.1, G: 0.5, B: 0.6, A: 1}
	rec.get(func() {
		rec.onFrame = func() {
			sc.Reset(pw, ph, teal)
			sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: 16, Y: 16, W: float32(pw) / 2, H: float32(ph) / 3},
				Fill: scene.Color{R: 1, G: 0.8, B: 0.2, A: 1}, Radii: scene.UniformRadii(12)})
			err := surf.Render(&sc, nil)
			mu.Lock()
			attempts++
			switch {
			case err == nil:
				presented++
			case !errors.Is(err, gpu.ErrSkipped):
				renderErr = err
			}
			again := presented < 3 && attempts < 240 && renderErr == nil
			mu.Unlock()
			if again {
				w.RequestFrame()
			}
		}
		rec.onResized = func() {
			configure()
			w.RequestFrame()
		}
	})
	onMain(t, w.RequestFrame)
	waitFor(t, "presented frames", 10*time.Second, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return presented >= 3 || attempts >= 240 || renderErr != nil
	})
	mu.Lock()
	p, a, rerr := presented, attempts, renderErr
	mu.Unlock()
	if rerr != nil {
		t.Fatalf("Render: %v", rerr)
	}
	if p == 0 {
		var occlusion uint64
		onMain(t, func() { occlusion = uint64(send(w.nsWindow, "occlusionState")) })
		if occlusion&(1<<1) == 0 {
			t.Skipf("window occluded (occlusionState %#x, screen locked or asleep): %d renders skipped without error", occlusion, a)
		}
		t.Fatalf("visible window presented no frame in %d attempts", a)
	}
	// Resize: Resized -> Configure -> RequestFrame -> synchronous Frame.
	var before, after int
	var drawable nsSize
	var scale float32
	var adapter string
	onMain(t, func() {
		mu.Lock()
		before = presented
		mu.Unlock()
		send(w.nsWindow, "setContentSize:", nsSize{W: 320, H: 200})
		mu.Lock()
		after = presented
		mu.Unlock()
		drawable = msgSize(w.layer, sel("drawableSize"))
		_, _, scale = w.Size()
		adapter = ctx.Adapter().Name
	})
	if after != before+1 {
		t.Errorf("resize presented %d frames synchronously, want 1", after-before)
	}
	if drawable.W != math.Round(320*float64(scale)) || drawable.H != math.Round(200*float64(scale)) {
		t.Errorf("drawable %+v after resize at scale %v", drawable, scale)
	}
	t.Logf("presented %d frames in %d attempts; adapter %q", after, a, adapter)
}
