//go:build (darwin && !ios) || (linux && !android) || windows

package gpu

import (
	"errors"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
	"github.com/linuxsong/ambi/internal/gpu/wgpunative"

	"github.com/linuxsong/ambi/internal/scene"
)

// These tests run the orders that surface_policy_test.go fixes on the
// recording device against wgpu-native: the recording device only models
// which calls abort the process, so a native or wgpu upgrade that changes
// them shows up here.

// newFaultSurface returns a Context (without the device error check)
// and a configured 32×32 surface that has rendered one frame of sc.
func newFaultSurface(t *testing.T, sc *scene.Scene) (*Context, *Surface) {
	t.Helper()
	return newFaultSurfaceWithQuota(t, sc, NewAbandonedQuota())
}

func newFaultSurfaceWithQuota(t *testing.T, sc *scene.Scene, quota *AbandonedQuota) (*Context, *Surface) {
	t.Helper()
	requireWGPUBackend(t)
	target := newTestTarget(t, 32, 32)
	c := openTestContextWithQuota(t, quota)
	s, err := c.NewSurface(target)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	if err := s.Configure(32, 32); err != nil {
		t.Fatal(err)
	}
	sc.Reset(32, 32, black)
	sc.AddQuad(scene.Quad{Bounds: scene.Rect{W: 8, H: 8}, Fill: red})
	if err := s.Render(sc, nil); err != nil && !errors.Is(err, ErrSkipped) {
		t.Fatal(err)
	}
	return c, s
}

// destroyDevice loses the native device of c.
func destroyDevice(t *testing.T, c *Context) {
	t.Helper()
	if err := c.draw.(*wgpunative.Device).DestroyForTest(); err != nil {
		t.Fatal(err)
	}
}

// wgpu-native aborts the process when a surface is configured for a lost
// device, so a resize after the loss must report it instead.
func TestConfigureAfterDeviceLoss(t *testing.T) {
	var sc scene.Scene
	c, s := newFaultSurface(t, &sc)
	destroyDevice(t, c)
	// The next frame's first device operation reports the loss.
	if err := s.Render(&sc, nil); err == nil || errors.Is(err, ErrSkipped) {
		t.Fatalf("Render after device loss = %v, want the device error", err)
	}
	// wgpu-native reports this loss as a validation error of the queue
	// write; DeviceLost classifies it.
	if !c.draw.DeviceLost() {
		t.Fatalf("device loss not detected (device error %v)", c.DeviceError())
	}
	if err := s.Configure(40, 40); err == nil {
		t.Fatal("Configure after device loss succeeded")
	}
	// An unconfigured surface reports the device error too, not ErrSkipped
	// (which callers retry on every refresh).
	if err := s.Configure(0, 0); err != nil {
		t.Fatal(err)
	}
	if err := s.Render(&sc, nil); err == nil || errors.Is(err, ErrSkipped) {
		t.Fatalf("Render of an unconfigured surface after device loss = %v, want the device error", err)
	}
}

// acquire gets a surface texture, skipping the test when none is available.
func acquire(t *testing.T, s *Surface) webgpu.Texture {
	t.Helper()
	for range 10 {
		texture, status := s.c.surface.CurrentTexture(s.nativeHandle())
		if status == webgpu.SurfaceStatusOptimal || status == webgpu.SurfaceStatusSuboptimal {
			return texture
		}
		if texture != 0 {
			s.c.draw.ReleaseTexture(texture)
		}
	}
	skipOrRequireGPU(t, errors.New("no surface texture acquired"))
	return 0
}

// When the device is lost while a surface texture is held, wgpu-native
// aborts the process if the frame is submitted, if the unpresented texture
// is released (discarded), and, on Vulkan, if the surface is released while
// the texture is outstanding. present must fail and abandon both instead,
// also when the loss is first discovered during present.
func TestPresentAfterDeviceLoss(t *testing.T) {
	for _, reported := range []bool{false, true} {
		var sc scene.Scene
		c, s := newFaultSurface(t, &sc)
		if err := c.prepare(&sc, nil, 32, 32, s.format, webgpu.SurfaceColorSpaceSRGB); err != nil {
			t.Fatal(err)
		}
		texture := acquire(t, s)
		destroyDevice(t, c)
		if reported {
			// A queue write reports the loss as a validation error.
			c.draw.WriteBuffer(c.activeSlot().viewport, 0, make([]byte, 16))
			if c.DeviceError() == nil {
				t.Fatal("queue write on a lost device reported nothing")
			}
		}
		if err := s.present(texture, &sc, nil); err == nil {
			t.Fatal("present after device loss succeeded")
		}
		if !s.Abandoned() {
			t.Fatalf("reported %v: surface not abandoned (device error %v)", reported, c.DeviceError())
		}
		if err := s.Render(&sc, nil); err == nil || errors.Is(err, ErrSkipped) {
			t.Fatalf("Render of an abandoned surface = %v", err)
		}
		if err := s.Configure(40, 40); err == nil {
			t.Fatal("Configure of an abandoned surface succeeded")
		}
		if c.AbandonedSurfaces() != 1 {
			t.Fatalf("reported %v: AbandonedSurfaces = %d, want 1", reported, c.AbandonedSurfaces())
		}
		s.Close()
	}
}

// TestNativeAbandonedContextCloseAndRecreate empirically verifies ADR-056 §4.5
// stage 5 on native wgpu-native: closing a Context/Device/Instance that still
// owns an abandoned surface and opening a fresh Context must not abort.
func TestNativeAbandonedContextCloseAndRecreate(t *testing.T) {
	quota := NewAbandonedQuota()
	var sc scene.Scene
	c, s := newFaultSurfaceWithQuota(t, &sc, quota)
	s.Abandon()
	if c.AbandonedSurfaces() != 1 {
		t.Fatalf("AbandonedSurfaces = %d, want 1", c.AbandonedSurfaces())
	}
	c.Close()

	// Fresh context and surface after destroying the previous instance with an
	// abandoned surface must initialize and render cleanly.
	c2, s2 := newFaultSurfaceWithQuota(t, &sc, quota)
	if err := s2.Render(&sc, nil); err != nil && !errors.Is(err, ErrSkipped) {
		t.Fatalf("Render on fresh Context after abandoned teardown failed: %v", err)
	}
	_ = c2
}

// A validation error leaves the device valid: the acquired texture is
// discarded as usual and the surface can be released.
func TestPresentAfterValidationError(t *testing.T) {
	var sc scene.Scene
	c, s := newFaultSurface(t, &sc)
	if err := c.prepare(&sc, nil, 32, 32, s.format, webgpu.SurfaceColorSpaceSRGB); err != nil {
		t.Fatal(err)
	}
	texture := acquire(t, s)
	// MapRead may only be combined with CopyDst.
	buffer := c.draw.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageMapRead | webgpu.BufferUsageVertex, Size: 16})
	if buffer != 0 {
		c.draw.ReleaseBuffer(buffer)
	}
	if c.DeviceError() == nil || c.draw.DeviceLost() {
		t.Fatalf("want a validation error, got %v (lost %v)", c.DeviceError(), c.draw.DeviceLost())
	}
	if err := s.present(texture, &sc, nil); err == nil {
		t.Fatal("present after a device error succeeded")
	}
	if s.Abandoned() {
		t.Fatal("surface abandoned on a valid device")
	}
	s.Close()
}

// A frame prepared but not presented (an occluded window retries frames
// indefinitely) is flushed with an empty submission, because wgpu keeps the
// staging memory of queue writes until the next submission (D313).
// TestDeviceSkippedFramesFlushWrites checks that skipped frames submit; this
// checks that the native empty submission releases the memory.
func TestNativeEmptySubmitReleasesWrites(t *testing.T) {
	c := newTestContext(t)
	var sc scene.Scene
	sc.Reset(32, 32, black)
	for i := range 20000 { // about 1.5 MiB of instance data per frame
		sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: float32(i % 32), W: 1, H: 1}, Fill: red})
	}
	const frames = 200
	s0, r0 := c.Stats(), residentMiB()
	for range frames {
		if err := c.prepare(&sc, nil, 32, 32, webgpu.TextureFormatRGBA8Unorm, webgpu.SurfaceColorSpaceSRGB); err != nil {
			t.Fatal(err)
		}
		c.flushWrites()
	}
	if n := c.Stats().WriteFlushes - s0.WriteFlushes; n != frames {
		t.Errorf("%d write flushes for %d frames", n, frames)
	}
	// Software adapters keep staging buffers in process memory: without the
	// flushes it grows by every frame's writes, about 300 MiB here.
	if r0 > 0 {
		if g := residentMiB() - r0; g > 100 {
			t.Errorf("resident memory grew %.0f MiB over %d unpresented frames", g, frames)
		}
	}
}

// residentMiB is the resident memory of the process on Linux, 0 elsewhere.
func residentMiB() float64 {
	b, err := os.ReadFile("/proc/self/statm")
	if err != nil {
		return 0
	}
	f := strings.Fields(string(b))
	if len(f) < 2 {
		return 0
	}
	n, _ := strconv.Atoi(f[1])
	return float64(n*os.Getpagesize()) / (1 << 20)
}

// TestSurfaceCurrentTextureDeviceLostBeforeNativeAcquire verifies on real
// wgpu-native that once device loss is recorded, both Surface.Render (before
// CurrentTexture) and wgpunative.Device.CurrentTexture return cleanly without
// entering wgpuSurfaceGetCurrentTexture's handle_error_fatal abort path.
func TestSurfaceCurrentTextureDeviceLostBeforeNativeAcquire(t *testing.T) {
	var sc scene.Scene
	c, s := newFaultSurface(t, &sc)

	s.SetNextValidator(func() bool {
		destroyDevice(t, c)
		c.draw.WriteBuffer(c.activeSlot().viewport, 0, make([]byte, 16))
		return true
	})

	err := s.Render(&sc, nil)
	if err == nil || errors.Is(err, ErrSkipped) {
		t.Fatalf("Render after pre-acquire device loss = %v, want failure", err)
	}
	if st, ok := webgpu.StageOf(err); !ok || st != webgpu.StageDeviceLost {
		t.Fatalf("Render stage = (%v, %v), want StageDeviceLost (err=%v)", st, ok, err)
	}

	// Direct wgpunative.Device.CurrentTexture must also refuse to enter C once
	// DeviceLost() is known, avoiding upstream handle_error_fatal.
	tex, status := c.surface.CurrentTexture(s.nativeHandle())
	if tex != 0 || status != webgpu.SurfaceStatusError {
		t.Fatalf("wgpunative CurrentTexture after DeviceLost = (%d, %v), want (0, SurfaceStatusError)", tex, status)
	}
}
