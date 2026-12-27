//go:build linux && !android && (amd64 || arm64)

package gpu

import (
	"errors"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/linuxsong/ambi/internal/gpu/vulkannative"
	"github.com/linuxsong/ambi/internal/gpu/webgpu"
	"github.com/linuxsong/ambi/internal/scene"
)

func TestVulkanSurfaceXlibEndToEnd(t *testing.T) {
	x, target := newXWindow(t, 64, 48)
	dev, rep, err := vulkannative.OpenWithOptions(vulkannative.OpenOptions{
		CompatibleSurface:       &target,
		SuppressDiagnosticPrint: true,
		MaxInFlight:             2,
	})
	if errors.Is(err, webgpu.ErrNoAdapter) || errors.Is(err, vulkannative.ErrUnsupported) {
		if os.Getenv("AMBI_REQUIRE_VULKAN") == "1" {
			t.Fatalf("AMBI_REQUIRE_VULKAN=1 but open failed: %v", err)
		}
		t.Skipf("Vulkan unavailable: %v", err)
	}
	if err != nil {
		t.Fatalf("vulkannative.OpenWithOptions failed: %v", err)
	}
	if !rep.XlibWSIEnabled || !rep.SwapchainEnabled {
		dev.Close()
		t.Fatalf("expected Xlib WSI enabled, rep=%+v", rep)
	}

	c, err := newContext(dev, dev, NewAbandonedQuota())
	if err != nil {
		dev.Close()
		t.Fatalf("newContext(vulkan) failed: %v", err)
	}
	s, err := c.NewSurface(target)
	if err != nil {
		c.Close()
		t.Fatalf("NewSurface failed: %v", err)
	}
	if err := s.Configure(64, 48); err != nil {
		c.Close()
		t.Fatalf("Configure failed: %v", err)
	}

	f := newFakeRaster()
	f.solid(1, 8, 8, 255)
	var sc scene.Scene
	sc.Reset(64, 48, black)
	sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: 4, Y: 4, W: 30, H: 20}, Fill: red, Radii: scene.UniformRadii(4)})
	sc.AddGlyph(scene.Glyph{Key: key(1), X: 10, Y: 30, Color: white})

	presented := 0
	for range 5 {
		switch err := s.Render(&sc, f); {
		case err == nil:
			presented++
		case !errors.Is(err, ErrSkipped):
			c.Close()
			t.Fatalf("Render failed: %v", err)
		}
	}
	if presented == 0 {
		c.Close()
		t.Fatal("expected at least one presented frame")
	}

	// Dual-thread resize check (UI thread resizes X window while render thread renders).
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		x.resize(target.XDisplay, target.XWindow, 96, 80)
		x.sync(target.XDisplay, 0)
	}()
	wg.Wait()
	if err := s.Configure(96, 80); err != nil {
		c.Close()
		t.Fatalf("Configure resize failed: %v", err)
	}
	before := presented
	for range 5 {
		switch err := s.Render(&sc, f); {
		case err == nil:
			presented++
		case !errors.Is(err, ErrSkipped):
			c.Close()
			t.Fatalf("Render after resize failed: %v", err)
		}
	}
	if presented == before {
		c.Close()
		t.Fatal("no frame presented after resize")
	}
	if err := c.DeviceError(); err != nil {
		c.Close()
		t.Fatalf("unexpected device error: %v", err)
	}

	// Ensure zero libwgpu_native.so is loaded in the process.
	if maps, err := os.ReadFile("/proc/self/maps"); err == nil && strings.Contains(string(maps), "libwgpu_native.so") {
		c.Close()
		t.Fatal("libwgpu_native.so unexpectedly loaded in native Vulkan surface test")
	}

	// Trigger DestroyForTest (soft device loss) and verify clean Close without native loss.
	if err := dev.DestroyForTest(); err != nil {
		c.Close()
		t.Fatalf("DestroyForTest failed: %v", err)
	}
	errLost := s.Render(&sc, f)
	if st, ok := webgpu.StageOf(errLost); !ok || st != webgpu.StageDeviceLost {
		c.Close()
		t.Fatalf("Render after DestroyForTest = (stage=%v ok=%v err=%v), want StageDeviceLost", st, ok, errLost)
	}

	s.Close()
	c.Close()
	if os.Getenv("AMBI_VK_VALIDATION") == "1" {
		enabled, syncVal, errs, warns, detail := dev.ValidationSummary()
		if !enabled || !syncVal || errs != 0 || warns != 0 {
			t.Fatalf("validation failed: enabled=%v syncVal=%v errs=%d warns=%d detail=%s", enabled, syncVal, errs, warns, detail)
		}
	}
}
