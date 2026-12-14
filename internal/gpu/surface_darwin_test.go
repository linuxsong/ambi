//go:build darwin && !ios

package gpu

import (
	"errors"
	"testing"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
	"github.com/linuxsong/ambi/internal/gpu/wgpunative"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/scene"
)

// newMetalLayer returns a standalone CAMetalLayer (not attached to any
// window, so nothing appears on screen).
func newMetalLayer(t *testing.T, w, h float64) objc.ID {
	t.Helper()
	if _, err := purego.Dlopen("/System/Library/Frameworks/QuartzCore.framework/QuartzCore", purego.RTLD_GLOBAL|purego.RTLD_NOW); err != nil {
		t.Skipf("QuartzCore: %v", err)
	}
	layer := objc.ID(objc.GetClass("CAMetalLayer")).Send(objc.RegisterName("new"))
	if layer == 0 {
		t.Skip("CAMetalLayer unavailable")
	}
	t.Cleanup(func() { layer.Send(objc.RegisterName("release")) })
	type cgSize struct{ W, H float64 }
	layer.Send(objc.RegisterName("setDrawableSize:"), cgSize{w, h})
	return layer
}

func TestSurfaceMetalLayer(t *testing.T) {
	c := newTestContext(t)
	layer := newMetalLayer(t, 64, 48)
	target := platform.SurfaceTarget{Kind: platform.SurfaceMetalLayer, MetalLayer: uintptr(layer)}
	s, err := c.NewSurface(target)
	if err != nil {
		t.Fatal(err)
	}
	if s.Format() != webgpu.TextureFormatBGRA8Unorm && s.Format() != webgpu.TextureFormatRGBA8Unorm {
		t.Fatalf("format %#x", s.Format())
	}
	var sc scene.Scene
	sc.Reset(64, 48, black)
	if err := s.Render(&sc, nil); !errors.Is(err, ErrSkipped) {
		t.Fatalf("Render before Configure = %v, want ErrSkipped", err)
	}
	if err := s.Configure(64, 48); err != nil {
		t.Fatal(err)
	}
	f := newFakeRaster()
	f.solid(1, 8, 8, 255)
	sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: 4, Y: 4, W: 30, H: 20}, Fill: red, Radii: scene.UniformRadii(4)})
	sc.AddGlyph(scene.Glyph{Key: key(1), X: 10, Y: 30, Color: white})
	presented := 0
	before := c.Stats()
	for i := 0; i < 5; i++ {
		err := s.Render(&sc, f)
		switch {
		case err == nil:
			presented++
		case errors.Is(err, ErrSkipped):
		default:
			t.Fatalf("Render %d: %v", i, err)
		}
	}
	if presented == 0 {
		t.Fatal("no frame was presented")
	}
	if got := c.Stats().Frames - before.Frames; got != uint64(presented) {
		t.Errorf("frames %d, presented %d", got, presented)
	}
	// A zero size unconfigures; resizing configures again.
	if err := s.Configure(0, 0); err != nil {
		t.Fatal(err)
	}
	if err := s.Render(&sc, f); !errors.Is(err, ErrSkipped) {
		t.Fatalf("Render at zero size = %v, want ErrSkipped", err)
	}
	type cgSize struct{ W, H float64 }
	layer.Send(objc.RegisterName("setDrawableSize:"), cgSize{40, 40})
	if err := s.Configure(40, 40); err != nil {
		t.Fatal(err)
	}
	if err := s.Render(&sc, f); err != nil && !errors.Is(err, ErrSkipped) {
		t.Fatal(err)
	}
	// Lost-surface recovery path: recreate from the same target.
	if err := s.recreate(nil); err != nil {
		t.Fatal(err)
	}
	if err := s.Render(&sc, f); err != nil && !errors.Is(err, ErrSkipped) {
		t.Fatal(err)
	}
	// Closing the Context closes its surfaces.
	c.Close()
	if err := s.Render(&sc, f); !errors.Is(err, ErrClosed) {
		t.Fatalf("Render after Context.Close = %v, want ErrClosed", err)
	}
	s.Close()
}

func TestContextWithCompatibleSurface(t *testing.T) {
	lib, err := wgpunative.Load()
	if err != nil {
		t.Skip(err)
	}
	layer := newMetalLayer(t, 16, 16)
	target := platform.SurfaceTarget{Kind: platform.SurfaceMetalLayer, MetalLayer: uintptr(layer)}
	device, err := wgpunative.Open(lib, &target)
	if errors.Is(err, webgpu.ErrNoAdapter) {
		t.Skip(err)
	}
	if err != nil {
		t.Fatal(err)
	}
	c, err := NewContext(device)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	s, err := c.NewSurface(target)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Configure(16, 16); err != nil {
		t.Fatal(err)
	}
	var sc scene.Scene
	sc.Reset(16, 16, blue)
	if err := s.Render(&sc, nil); err != nil && !errors.Is(err, ErrSkipped) {
		t.Fatal(err)
	}
	if err := c.DeviceError(); err != nil {
		t.Fatal(err)
	}
}

// newTestTarget returns a standalone w×h CAMetalLayer surface target.
func newTestTarget(t *testing.T, w, h int) platform.SurfaceTarget {
	t.Helper()
	layer := newMetalLayer(t, float64(w), float64(h))
	return platform.SurfaceTarget{Kind: platform.SurfaceMetalLayer, MetalLayer: uintptr(layer)}
}

// TestSurfacesAlternateClips renders frames with different rounded clip
// chains, one growing the mask table and one with a segment layer, into two
// Metal layer surfaces of one Context in turn.
func TestSurfacesAlternateClips(t *testing.T) {
	c := newTestContext(t)
	var surfaces [2]*Surface
	for i := range surfaces {
		s, err := c.NewSurface(newTestTarget(t, 64+32*i, 64))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(s.Close)
		if err := s.Configure(64+32*i, 64); err != nil {
			t.Fatal(err)
		}
		surfaces[i] = s
	}
	frame := func(i, w int) *scene.Scene {
		var sc scene.Scene
		sc.Reset(w, 64, black)
		n := 3
		if i%2 == 1 {
			n = 2*clipMasksPerRow + scene.MaxClipMaskDepth + 1
		}
		for k := range n {
			sc.PushRoundedClip(scene.Rect{X: float32(k % 7), Y: float32(k % 5), W: float32(w - k%7), H: 60}, [4]float32{float32(4 + k%9), 0, 6, 0})
		}
		sc.AddQuad(scene.Quad{Bounds: scene.Rect{W: float32(w), H: 64}, Fill: white})
		for range n {
			sc.PopClip()
		}
		return &sc
	}
	for i := range 6 {
		s := surfaces[i%2]
		if err := s.Render(frame(i+i/2, 64+32*(i%2)), nil); err != nil && !errors.Is(err, ErrSkipped) {
			t.Fatalf("frame %d: %v", i, err)
		}
		if err := c.DeviceError(); err != nil {
			t.Fatalf("frame %d: %v", i, err)
		}
	}
}
