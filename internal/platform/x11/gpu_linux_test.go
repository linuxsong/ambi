//go:build linux && !android && (amd64 || arm64) && ambigpu

package x11

import (
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
	"github.com/linuxsong/ambi/internal/gpu/wgpunative"

	"github.com/ebitengine/purego"
	"github.com/linuxsong/ambi/internal/gpu"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/scene"
)

func skipOrRequireGPU(tb testing.TB, err error) {
	tb.Helper()
	if os.Getenv("AMBI_REQUIRE_GPU") == "1" {
		tb.Fatalf("AMBI_REQUIRE_GPU=1, but gpu unavailable: %v", err)
	}
	tb.Skipf("gpu unavailable: %v", err)
}

type gpuFakeTBStop struct{}

type gpuFakeTB struct {
	testing.TB
	skipped bool
	fataled bool
	msg     string
}

func (f *gpuFakeTB) Helper() {}
func (f *gpuFakeTB) Skipf(format string, args ...any) {
	f.skipped = true
	f.msg = fmt.Sprintf(format, args...)
	panic(gpuFakeTBStop{})
}
func (f *gpuFakeTB) Fatalf(format string, args ...any) {
	f.fataled = true
	f.msg = fmt.Sprintf(format, args...)
	panic(gpuFakeTBStop{})
}

func TestSkipOrRequireGPU(t *testing.T) {
	call := func(tb testing.TB, err error) {
		tb.Helper()
		defer func() {
			r := recover()
			if r == nil {
				t.Fatal("skipOrRequireGPU did not terminate test")
			}
			if _, ok := r.(gpuFakeTBStop); !ok {
				panic(r)
			}
		}()
		skipOrRequireGPU(tb, err)
	}

	t.Setenv("AMBI_REQUIRE_GPU", "")
	tb := &gpuFakeTB{}
	call(tb, errors.New("no vulkan adapter"))
	if !tb.skipped || tb.fataled || tb.msg != "gpu unavailable: no vulkan adapter" {
		t.Fatalf("unset: skipped=%v fataled=%v msg=%q", tb.skipped, tb.fataled, tb.msg)
	}

	t.Setenv("AMBI_REQUIRE_GPU", "1")
	tb = &gpuFakeTB{}
	call(tb, errors.New("no vulkan adapter"))
	if tb.skipped || !tb.fataled || tb.msg != "AMBI_REQUIRE_GPU=1, but gpu unavailable: no vulkan adapter" {
		t.Fatalf("required: skipped=%v fataled=%v msg=%q", tb.skipped, tb.fataled, tb.msg)
	}
}

// TestX11GPUSurface presents a frame through internal/gpu (wgpu-native,
// Vulkan Xlib surface) into an X11 window and reads the pixels back with
// XGetImage. Built only with -tags ambigpu (scripts/linux/x11-test.sh sets
// it when AMBI_X11_GPU=1) so the platform tests do not depend on gpu.
func TestX11GPUSurface(t *testing.T) {
	requireX11(t)
	lib, err := wgpunative.Load()
	if errors.Is(err, wgpunative.ErrLibraryNotFound) {
		skipOrRequireGPU(t, fmt.Errorf("wgpu-native unavailable: %w", err))
	}
	if err != nil {
		t.Fatal(err)
	}
	xl, err := purego.Dlopen("libX11.so.6", purego.RTLD_NOW|purego.RTLD_GLOBAL)
	if err != nil {
		t.Fatal(err)
	}
	var getImage func(dpy uintptr, d uint64, x, y int32, w, h uint32, planes uint64, format int32) uintptr
	var getPixel func(img uintptr, x, y int32) uint64
	var destroyImage func(img uintptr) int32
	purego.RegisterLibFunc(&getImage, xl, "XGetImage")
	purego.RegisterLibFunc(&getPixel, xl, "XGetPixel")
	purego.RegisterLibFunc(&destroyImage, xl, "XDestroyImage")

	var noAdapterErr error
	runHarness(t, func(h *harness) {
		tx := h.tx
		r := &recorder{}
		w := h.open(platform.WindowOptions{Title: "gpu", Width: 160, Height: 120}, r)
		var ctx *gpu.Context
		var surf *gpu.Surface
		var setupErr error
		presented := 0
		h.do(func() {
			target := w.Target()
			var device *wgpunative.Device
			device, setupErr = wgpunative.Open(lib, &target)
			if setupErr != nil {
				return
			}
			if ctx, setupErr = gpu.NewContext(device); setupErr != nil {
				return
			}
			t.Logf("adapter %+v", ctx.Adapter())
			if surf, setupErr = ctx.NewSurface(target); setupErr != nil {
				return
			}
			// The runtime releases its GPU objects in Closed, before the
			// platform destroys the X window.
			r.onClosed = func() {
				surf.Close()
				ctx.Close()
			}
			if setupErr = surf.Configure(int(w.currentSize.w), int(w.currentSize.h)); setupErr != nil {
				return
			}
			var sc scene.Scene
			sc.Reset(int(w.currentSize.w), int(w.currentSize.h), scene.Color{R: 0.2, G: 0.4, B: 0.8, A: 1})
			sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: 20, Y: 20, W: 40, H: 30}, Fill: scene.Color{R: 1, A: 1}})
			for range 3 {
				switch err := surf.Render(&sc, nil); {
				case err == nil:
					presented++
				case !errors.Is(err, gpu.ErrSkipped):
					setupErr = err
					return
				}
			}
		})
		if setupErr != nil {
			if ctx == nil && errors.Is(setupErr, webgpu.ErrNoAdapter) {
				noAdapterErr = fmt.Errorf("no Vulkan adapter for the X11 surface: %w", setupErr)
				return
			}
			h.fatalf("gpu: %v", setupErr)
		}
		if presented == 0 {
			h.fatalf("no frame presented")
		}
		pixel := func(x, y int32) uint64 {
			img := getImage(tx.dpy, w.id, x, y, 1, 1, ^uint64(0), 2 /* ZPixmap */)
			if img == 0 {
				return 1 << 32
			}
			defer destroyImage(img)
			return getPixel(img, 0, 0) & 0xffffff
		}
		near := func(got uint64, r, g, b int) bool {
			d := func(a, b int) bool { return a-b <= 3 && b-a <= 3 }
			return d(int(got>>16&0xff), r) && d(int(got>>8&0xff), g) && d(int(got&0xff), b)
		}
		var bg, quad uint64
		deadline := time.Now().Add(5 * time.Second)
		for {
			bg, quad = pixel(5, 5), pixel(40, 35)
			if near(bg, 51, 102, 204) && near(quad, 255, 0, 0) {
				break
			}
			if time.Now().After(deadline) {
				h.fatalf("read back background %06x, quad %06x", bg, quad)
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Logf("presented %d frames; read back background %06x, quad %06x", presented, bg, quad)
		h.do(func() {
			if err := ctx.DeviceError(); err != nil {
				t.Errorf("device error: %v", err)
			}
			w.Close()
			if r.closed != 1 {
				t.Errorf("Closed ran %d times", r.closed)
			}
		})
		h.waitFor("window destroyed", func() bool { return !tx.exists(w.id) }, func() string { return fmt.Sprint(r.closed) })
	})
	if noAdapterErr != nil {
		skipOrRequireGPU(t, noAdapterErr)
	}
}
