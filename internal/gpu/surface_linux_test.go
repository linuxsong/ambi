//go:build linux && !android

package gpu

import (
	"errors"
	"os"
	"testing"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
	"github.com/linuxsong/ambi/internal/gpu/wgpunative"

	"github.com/ebitengine/purego"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/scene"
)

// xlib is the minimal Xlib surface needed to give wgpu a window.
type xlib struct {
	initThreads func() int32
	open        func(name *byte) uintptr
	root        func(display uintptr) uint64
	create      func(display uintptr, parent uint64, x, y int32, w, h, border uint32, borderPixel, background uint64) uint64
	mapWindow   func(display uintptr, w uint64) int32
	resize      func(display uintptr, w uint64, width, height uint32) int32
	sync        func(display uintptr, discard int32) int32
	destroy     func(display uintptr, w uint64) int32
	close       func(display uintptr) int32
}

// newXWindow maps a window on $DISPLAY (e.g. Xvfb) or skips the test.
func newXWindow(t *testing.T, w, h uint32) (*xlib, platform.SurfaceTarget) {
	t.Helper()
	if os.Getenv("DISPLAY") == "" {
		t.Skip("DISPLAY not set")
	}
	lib, err := purego.Dlopen("libX11.so.6", purego.RTLD_NOW|purego.RTLD_GLOBAL)
	if err != nil {
		t.Skipf("libX11: %v", err)
	}
	x := &xlib{}
	for name, fn := range map[string]any{
		"XInitThreads": &x.initThreads, "XOpenDisplay": &x.open, "XDefaultRootWindow": &x.root,
		"XCreateSimpleWindow": &x.create, "XMapWindow": &x.mapWindow, "XResizeWindow": &x.resize,
		"XSync": &x.sync, "XDestroyWindow": &x.destroy, "XCloseDisplay": &x.close,
	} {
		purego.RegisterLibFunc(fn, lib, name)
	}
	x.initThreads()
	display := x.open(nil)
	if display == 0 {
		t.Skip("XOpenDisplay failed")
	}
	win := x.create(display, x.root(display), 0, 0, w, h, 0, 0, 0)
	x.mapWindow(display, win)
	x.sync(display, 0)
	// Release order: GPU objects (test cleanups registered later run first),
	// then the X window, then the display.
	t.Cleanup(func() {
		x.destroy(display, win)
		x.close(display)
	})
	return x, platform.SurfaceTarget{Kind: platform.SurfaceXlib, XDisplay: display, XWindow: win}
}

func TestSurfaceXlib(t *testing.T) {
	x, target := newXWindow(t, 64, 48)
	lib, err := wgpunative.Load()
	if err != nil {
		t.Skip(err)
	}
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
	t.Cleanup(c.Close)
	s, err := c.NewSurface(target)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Configure(64, 48); err != nil {
		t.Fatal(err)
	}
	f := newFakeRaster()
	f.solid(1, 8, 8, 255)
	var sc scene.Scene
	sc.Reset(64, 48, black)
	sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: 4, Y: 4, W: 30, H: 20}, Fill: red, Radii: scene.UniformRadii(4)})
	sc.AddGlyph(scene.Glyph{Key: key(1), X: 10, Y: 30, Color: white})
	presented := 0
	renderN := func(n int) {
		t.Helper()
		for i := 0; i < n; i++ {
			switch err := s.Render(&sc, f); {
			case err == nil:
				presented++
			case !errors.Is(err, ErrSkipped):
				t.Fatalf("Render: %v", err)
			}
		}
	}
	renderN(5)
	if presented == 0 {
		t.Fatal("no frame was presented")
	}
	// Resize the window: the swapchain may report suboptimal/outdated until
	// it is reconfigured; Render must recover without an error.
	x.resize(target.XDisplay, target.XWindow, 96, 80)
	x.sync(target.XDisplay, 0)
	renderN(3)
	if err := s.Configure(96, 80); err != nil {
		t.Fatal(err)
	}
	before := presented
	renderN(5)
	if presented == before {
		t.Fatal("no frame was presented after resize")
	}
	if err := c.DeviceError(); err != nil {
		t.Fatal(err)
	}
	t.Logf("adapter %q, %d frames presented", c.Adapter().Name, presented)
}

// newTestTarget returns a mapped w×h X window surface target, skipping the
// test without $DISPLAY. Create it before the Context so that the Context is
// closed before the window and display.
func newTestTarget(t *testing.T, w, h int) platform.SurfaceTarget {
	t.Helper()
	_, target := newXWindow(t, uint32(w), uint32(h))
	return target
}
