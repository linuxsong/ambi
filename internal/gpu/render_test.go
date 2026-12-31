//go:build !wasm && !android && !ios

package gpu

import (
	"errors"
	"fmt"
	"image"
	"image/color"
	"os"
	"runtime"
	"strings"
	"testing"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
	"github.com/linuxsong/ambi/internal/gpu/wgpunative"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/scene"
)

// newTestContext returns an offscreen Context, skipping the test when the
// native library or a GPU adapter is unavailable. The test fails if the
// device reports an error.
func newTestContext(t testing.TB) *Context {
	t.Helper()
	c := openTestContext(t)
	t.Cleanup(func() {
		if err := c.DeviceError(); err != nil {
			t.Errorf("device error: %v", err)
		}
	})
	return c
}

// openTestContext is newTestContext for tests that provoke device errors.
func openTestContext(t testing.TB) *Context {
	t.Helper()
	return openTestContextWithQuota(t, nil)
}

func skipOrRequireGPU(tb testing.TB, err error) {
	tb.Helper()
	if os.Getenv("AMBI_REQUIRE_GPU") == "1" {
		tb.Fatalf("AMBI_REQUIRE_GPU=1, but gpu unavailable: %v", err)
	}
	tb.Skipf("gpu unavailable: %v", err)
}

const gpuTestBackendEnv = "AMBI_GPU_TEST_BACKEND"

type gpuTestBackend uint8

const (
	gpuTestBackendWGPU gpuTestBackend = iota
	gpuTestBackendMetal
	gpuTestBackendD3D11
	gpuTestBackendVulkan
)

func (b gpuTestBackend) String() string {
	switch b {
	case gpuTestBackendWGPU:
		return "wgpu"
	case gpuTestBackendMetal:
		return "metal"
	case gpuTestBackendD3D11:
		return "d3d11"
	case gpuTestBackendVulkan:
		return "vulkan"
	default:
		return "unknown"
	}
}

func resolveGPUTestBackend(raw, goos, goarch string) (gpuTestBackend, error) {
	switch raw {
	case "", "wgpu":
		return gpuTestBackendWGPU, nil
	case "native":
		switch {
		case goos == "darwin" && goarch == "arm64":
			return gpuTestBackendMetal, nil
		case goos == "windows" && (goarch == "amd64" || goarch == "arm64"):
			return gpuTestBackendD3D11, nil
		case goos == "linux" && (goarch == "amd64" || goarch == "arm64"):
			return gpuTestBackendVulkan, nil
		default:
			return 0, fmt.Errorf("%s=native is unsupported on %s/%s", gpuTestBackendEnv, goos, goarch)
		}
	case "metal":
		if goos == "darwin" && goarch == "arm64" {
			return gpuTestBackendMetal, nil
		}
		return 0, fmt.Errorf("%s=metal is unsupported on %s/%s", gpuTestBackendEnv, goos, goarch)
	case "d3d11":
		if goos == "windows" && (goarch == "amd64" || goarch == "arm64") {
			return gpuTestBackendD3D11, nil
		}
		return 0, fmt.Errorf("%s=d3d11 is unsupported on %s/%s", gpuTestBackendEnv, goos, goarch)
	case "vulkan":
		if goos == "linux" && (goarch == "amd64" || goarch == "arm64") {
			return gpuTestBackendVulkan, nil
		}
		return 0, fmt.Errorf("%s=vulkan is unsupported on %s/%s", gpuTestBackendEnv, goos, goarch)
	default:
		return 0, fmt.Errorf("invalid %s=%q (want \"\", \"wgpu\", \"native\", \"metal\", \"d3d11\", or \"vulkan\")", gpuTestBackendEnv, raw)
	}
}

func selectedGPUTestBackend(tb testing.TB) gpuTestBackend {
	tb.Helper()
	b, err := resolveGPUTestBackend(os.Getenv(gpuTestBackendEnv), runtime.GOOS, runtime.GOARCH)
	if err != nil {
		tb.Fatalf("%v", err)
	}
	return b
}

func requireWGPUBackend(tb testing.TB) {
	tb.Helper()
	if b := selectedGPUTestBackend(tb); b != gpuTestBackendWGPU {
		tb.Skipf("requires wgpu backend (%s=%s)", gpuTestBackendEnv, b)
	}
}

// openTestDevice returns the configured offscreen rendering and optional
// surface devices. Native modes never call wgpunative.Load.
func openTestDevice(tb testing.TB) (webgpu.RenderDevice, webgpu.SurfaceDevice) {
	tb.Helper()
	switch b := selectedGPUTestBackend(tb); b {
	case gpuTestBackendWGPU:
		dev := openWGPU(tb)
		return dev, dev
	case gpuTestBackendMetal, gpuTestBackendD3D11, gpuTestBackendVulkan:
		return openNativeTestDevice(tb), nil
	default:
		tb.Fatalf("unsupported gpu test backend: %v", b)
		return nil, nil
	}
}

func loadWGPU(tb testing.TB) *wgpunative.Library {
	tb.Helper()
	requireWGPUBackend(tb)
	lib, err := wgpunative.Load()
	if errors.Is(err, wgpunative.ErrLibraryNotFound) {
		skipOrRequireGPU(tb, fmt.Errorf("wgpu-native unavailable (run scripts/fetch-wgpu.sh): %w", err))
	}
	if err != nil {
		tb.Fatal(err)
	}
	return lib
}

func openWGPU(tb testing.TB, target ...*platform.SurfaceTarget) *wgpunative.Device {
	tb.Helper()
	if len(target) > 1 {
		tb.Fatalf("openWGPU: got %d targets, want at most 1", len(target))
	}
	lib := loadWGPU(tb)
	var tgt *platform.SurfaceTarget
	if len(target) == 1 {
		tgt = target[0]
	}
	device, err := wgpunative.Open(lib, tgt)
	if errors.Is(err, webgpu.ErrNoAdapter) {
		skipOrRequireGPU(tb, fmt.Errorf("no GPU adapter: %w", err))
	}
	if err != nil {
		tb.Fatal(err)
	}
	return device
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
func (f *gpuFakeTB) Fatal(args ...any) {
	f.fataled = true
	f.msg = fmt.Sprint(args...)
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
	call(tb, errors.New("missing adapter"))
	if !tb.skipped || tb.fataled || tb.msg != "gpu unavailable: missing adapter" {
		t.Fatalf("unset: skipped=%v fataled=%v msg=%q", tb.skipped, tb.fataled, tb.msg)
	}

	t.Setenv("AMBI_REQUIRE_GPU", "1")
	tb = &gpuFakeTB{}
	call(tb, errors.New("missing adapter"))
	if tb.skipped || !tb.fataled || tb.msg != "AMBI_REQUIRE_GPU=1, but gpu unavailable: missing adapter" {
		t.Fatalf("required: skipped=%v fataled=%v msg=%q", tb.skipped, tb.fataled, tb.msg)
	}
}

func TestResolveGPUTestBackend(t *testing.T) {
	cases := []struct {
		name    string
		raw     string
		goos    string
		goarch  string
		want    gpuTestBackend
		wantErr bool
	}{
		{"empty_default_wgpu", "", "darwin", "arm64", gpuTestBackendWGPU, false},
		{"explicit_wgpu", "wgpu", "linux", "amd64", gpuTestBackendWGPU, false},
		{"native_darwin_arm64", "native", "darwin", "arm64", gpuTestBackendMetal, false},
		{"native_windows_amd64", "native", "windows", "amd64", gpuTestBackendD3D11, false},
		{"native_windows_arm64", "native", "windows", "arm64", gpuTestBackendD3D11, false},
		{"native_linux_amd64", "native", "linux", "amd64", gpuTestBackendVulkan, false},
		{"native_linux_arm64", "native", "linux", "arm64", gpuTestBackendVulkan, false},
		{"native_darwin_amd64_err", "native", "darwin", "amd64", 0, true},
		{"native_freebsd_amd64_err", "native", "freebsd", "amd64", 0, true},
		{"metal_darwin_arm64", "metal", "darwin", "arm64", gpuTestBackendMetal, false},
		{"metal_linux_err", "metal", "linux", "amd64", 0, true},
		{"d3d11_windows_amd64", "d3d11", "windows", "amd64", gpuTestBackendD3D11, false},
		{"d3d11_windows_arm64", "d3d11", "windows", "arm64", gpuTestBackendD3D11, false},
		{"d3d11_darwin_err", "d3d11", "darwin", "arm64", 0, true},
		{"vulkan_linux_amd64", "vulkan", "linux", "amd64", gpuTestBackendVulkan, false},
		{"vulkan_linux_arm64", "vulkan", "linux", "arm64", gpuTestBackendVulkan, false},
		{"vulkan_windows_err", "vulkan", "windows", "amd64", 0, true},
		{"invalid_value", "bogus", "darwin", "arm64", 0, true},
		{"invalid_whitespace", " ", "darwin", "arm64", 0, true},
		{"invalid_case", "NATIVE", "darwin", "arm64", 0, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := resolveGPUTestBackend(tc.raw, tc.goos, tc.goarch)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("resolveGPUTestBackend(%q, %q, %q) succeeded (%v), want error", tc.raw, tc.goos, tc.goarch, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("resolveGPUTestBackend(%q, %q, %q) failed: %v", tc.raw, tc.goos, tc.goarch, err)
			}
			if got != tc.want {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
	for b, want := range map[gpuTestBackend]string{
		gpuTestBackendWGPU:   "wgpu",
		gpuTestBackendMetal:  "metal",
		gpuTestBackendD3D11:  "d3d11",
		gpuTestBackendVulkan: "vulkan",
		gpuTestBackend(99):   "unknown",
	} {
		if got := b.String(); got != want {
			t.Fatalf("gpuTestBackend(%d).String() = %q, want %q", b, got, want)
		}
	}
}

func shouldClearRequireGPUForNativeProbe(rawBackend string) bool {
	return rawBackend == "" || rawBackend == "wgpu"
}

func isVulkanUnavailableError(err error) bool {
	if errors.Is(err, webgpu.ErrNoAdapter) {
		return true
	}
	st, ok := webgpu.StageOf(err)
	return ok && st == webgpu.StageLibrary && strings.Contains(err.Error(), "dlopen libvulkan.so.1:")
}

func openVulkanTestDeviceWith(
	tb testing.TB,
	available func() bool,
	open func() (webgpu.RenderDevice, error),
	isUnavailable func(error) bool,
) webgpu.RenderDevice {
	tb.Helper()
	if available != nil && !available() {
		skipOrRequireGPU(tb, errors.New("no Vulkan adapter: libvulkan.so.1 unavailable"))
	}
	dev, err := open()
	if err != nil {
		if isUnavailable != nil && isUnavailable(err) {
			skipOrRequireGPU(tb, fmt.Errorf("no Vulkan adapter: %w", err))
		}
		tb.Fatal(err)
	}
	return dev
}

func TestOpenNativeDeviceFallbackAndRequireGPUIsolation(t *testing.T) {
	runFake := func(fn func(tb testing.TB)) (res *gpuFakeTB) {
		t.Helper()
		res = &gpuFakeTB{}
		defer func() {
			r := recover()
			if _, ok := r.(gpuFakeTBStop); !ok {
				t.Fatalf("expected gpuFakeTBStop, got %v", r)
			}
		}()
		fn(res)
		return res
	}

	t.Run("missing_loader_skips_when_optional", func(t *testing.T) {
		t.Setenv("AMBI_REQUIRE_GPU", "")
		calledOpen := false
		tb := runFake(func(tb testing.TB) {
			tb.Helper()
			openVulkanTestDeviceWith(tb, func() bool { return false }, func() (webgpu.RenderDevice, error) {
				calledOpen = true
				return nil, nil
			}, isVulkanUnavailableError)
		})
		if calledOpen {
			t.Fatal("open should not run when loader is unavailable")
		}
		if !tb.skipped || tb.fataled || !strings.Contains(tb.msg, "gpu unavailable:") || !strings.Contains(tb.msg, "libvulkan.so.1 unavailable") {
			t.Fatalf("unexpected result: skipped=%v fataled=%v msg=%q", tb.skipped, tb.fataled, tb.msg)
		}
	})

	t.Run("missing_loader_fatals_when_required", func(t *testing.T) {
		t.Setenv("AMBI_REQUIRE_GPU", "1")
		tb := runFake(func(tb testing.TB) {
			tb.Helper()
			openVulkanTestDeviceWith(tb, func() bool { return false }, nil, isVulkanUnavailableError)
		})
		if tb.skipped || !tb.fataled || !strings.Contains(tb.msg, "AMBI_REQUIRE_GPU=1") || !strings.Contains(tb.msg, "libvulkan.so.1 unavailable") {
			t.Fatalf("unexpected result: skipped=%v fataled=%v msg=%q", tb.skipped, tb.fataled, tb.msg)
		}
	})

	t.Run("stage_library_dlopen_skips_when_optional", func(t *testing.T) {
		t.Setenv("AMBI_REQUIRE_GPU", "")
		dlopenErr := webgpu.ForceStage(webgpu.StageLibrary, errors.New("vulkannative: dlopen libvulkan.so.1: not found"))
		tb := runFake(func(tb testing.TB) {
			tb.Helper()
			openVulkanTestDeviceWith(tb, func() bool { return true }, func() (webgpu.RenderDevice, error) {
				return nil, dlopenErr
			}, isVulkanUnavailableError)
		})
		if !tb.skipped || tb.fataled || !strings.Contains(tb.msg, "gpu unavailable:") {
			t.Fatalf("unexpected result: skipped=%v fataled=%v msg=%q", tb.skipped, tb.fataled, tb.msg)
		}
	})

	t.Run("non_adapter_error_fatals_even_when_optional", func(t *testing.T) {
		t.Setenv("AMBI_REQUIRE_GPU", "")
		boom := errors.New("boom: unexpected Vulkan error")
		tb := runFake(func(tb testing.TB) {
			tb.Helper()
			openVulkanTestDeviceWith(tb, func() bool { return true }, func() (webgpu.RenderDevice, error) {
				return nil, boom
			}, isVulkanUnavailableError)
		})
		if tb.skipped || !tb.fataled || !strings.Contains(tb.msg, "boom: unexpected Vulkan error") {
			t.Fatalf("unexpected result: skipped=%v fataled=%v msg=%q", tb.skipped, tb.fataled, tb.msg)
		}
	})

	t.Run("require_gpu_isolation_policy", func(t *testing.T) {
		cases := map[string]bool{
			"":       true,
			"wgpu":   true,
			"native": false,
			"metal":  false,
			"d3d11":  false,
			"vulkan": false,
		}
		for raw, want := range cases {
			if got := shouldClearRequireGPUForNativeProbe(raw); got != want {
				t.Errorf("shouldClearRequireGPUForNativeProbe(%q) = %v, want %v", raw, got, want)
			}
		}
	})
}

func TestOpenTestDeviceBackendSelection(t *testing.T) {
	t.Run("invalid_env_fatals", func(t *testing.T) {
		t.Setenv(gpuTestBackendEnv, "d3d12")
		tb := &gpuFakeTB{}
		defer func() {
			r := recover()
			if _, ok := r.(gpuFakeTBStop); !ok {
				t.Fatalf("expected gpuFakeTBStop, got %v", r)
			}
			if !tb.fataled || tb.skipped {
				t.Fatalf("fataled=%v skipped=%v msg=%q", tb.fataled, tb.skipped, tb.msg)
			}
		}()
		selectedGPUTestBackend(tb)
	})

	t.Run("native_skips_wgpu_only", func(t *testing.T) {
		if _, err := resolveGPUTestBackend("native", runtime.GOOS, runtime.GOARCH); err != nil {
			t.Skipf("native backend unsupported on %s/%s: %v", runtime.GOOS, runtime.GOARCH, err)
		}
		t.Setenv("AMBI_REQUIRE_GPU", "1")
		t.Setenv(gpuTestBackendEnv, "native")
		t.Setenv("AMBI_WGPU_LIB", "/nonexistent/wgpu_native.lib")
		tb := &gpuFakeTB{}
		defer func() {
			r := recover()
			if _, ok := r.(gpuFakeTBStop); !ok {
				t.Fatalf("expected gpuFakeTBStop, got %v", r)
			}
			if !tb.skipped || tb.fataled || !strings.Contains(tb.msg, "requires wgpu backend") {
				t.Fatalf("fataled=%v skipped=%v msg=%q", tb.fataled, tb.skipped, tb.msg)
			}
		}()
		loadWGPU(tb)
	})

	t.Run("native_opens_without_wgpu", func(t *testing.T) {
		want, err := resolveGPUTestBackend("native", runtime.GOOS, runtime.GOARCH)
		if err != nil {
			t.Skipf("native backend unsupported on %s/%s: %v", runtime.GOOS, runtime.GOARCH, err)
		}
		if shouldClearRequireGPUForNativeProbe(os.Getenv(gpuTestBackendEnv)) {
			t.Setenv("AMBI_REQUIRE_GPU", "")
		}
		t.Setenv(gpuTestBackendEnv, "native")
		t.Setenv("AMBI_WGPU_LIB", "/nonexistent/wgpu_native.lib")
		draw, surface := openTestDevice(t)
		if draw == nil {
			t.Fatal("openTestDevice returned nil RenderDevice")
		}
		t.Cleanup(draw.Close)
		if surface != nil {
			t.Fatalf("native openTestDevice returned non-nil SurfaceDevice: %T", surface)
		}
		if got := selectedGPUTestBackend(t); got != want {
			t.Fatalf("selectedGPUTestBackend = %v, want %v", got, want)
		}
	})

	t.Run("wgpu_returns_surface_device", func(t *testing.T) {
		requireWGPUBackend(t)
		t.Setenv(gpuTestBackendEnv, "wgpu")
		draw, surface := openTestDevice(t)
		if draw == nil || surface == nil {
			t.Fatalf("wgpu openTestDevice returned (%v, %v), want non-nil draw and surface", draw, surface)
		}
		t.Cleanup(draw.Close)
	})
}

func openTestContextWithQuota(tb testing.TB, quota *AbandonedQuota) *Context {
	tb.Helper()
	runtime.LockOSThread()
	tb.Cleanup(runtime.UnlockOSThread)
	draw, surface := openTestDevice(tb)
	c, err := newContext(draw, surface, quota)
	if err != nil {
		tb.Fatal(err)
	}
	tb.Cleanup(c.Close)
	tb.Logf("adapter %q backend %d software %v", c.Adapter().Name, c.Adapter().Backend, c.Adapter().Software)
	return c
}

func render(t *testing.T, c *Context, sc *scene.Scene, r scene.GlyphRasterizer) *image.RGBA {
	t.Helper()
	img, err := c.RenderImage(sc, r)
	if err != nil {
		t.Fatal(err)
	}
	return img
}

// expect checks pixels; tol allows for 8-bit rounding of blended values.
func expect(t *testing.T, img *image.RGBA, tol int, points map[[2]int]color.RGBA) {
	t.Helper()
	for p, want := range points {
		got := img.RGBAAt(p[0], p[1])
		if !near(got, want, tol) {
			t.Errorf("pixel %v = %v, want %v (±%d)", p, got, want, tol)
		}
	}
}

func near(a, b color.RGBA, tol int) bool {
	d := func(x, y uint8) bool { v := int(x) - int(y); return v >= -tol && v <= tol }
	return d(a.R, b.R) && d(a.G, b.G) && d(a.B, b.B) && d(a.A, b.A)
}

func gray(v uint8) color.RGBA { return color.RGBA{v, v, v, 255} }

func TestRenderQuads(t *testing.T) {
	c := newTestContext(t)
	var sc scene.Scene
	sc.Reset(64, 64, black)
	sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: 4, Y: 4, W: 20, H: 12}, Fill: red})
	sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: 30, Y: 4, W: 20, H: 20}, Fill: green, BorderColor: blue, BorderWidth: 3})
	sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: 4, Y: 30, W: 24, H: 24}, Fill: white, Radii: scene.UniformRadii(8)})
	sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: 34, Y: 34, W: 20, H: 20}, Fill: scene.Color{R: 1, G: 1, B: 1, A: 0.5}})
	before := c.Stats()
	img := render(t, c, &sc, nil)
	if d := c.Stats().Draws - before.Draws; d != 1 {
		t.Errorf("draws = %d, want 1 for one merged quad command", d)
	}
	R, G, B, K := rgba(red), rgba(green), rgba(blue), rgba(black)
	expect(t, img, 0, map[[2]int]color.RGBA{
		// Plain fill: edges on whole pixels are crisp.
		{4, 4}: R, {23, 15}: R, {10, 8}: R, {3, 8}: K, {24, 8}: K, {10, 3}: K, {10, 16}: K,
		// Border is inside the bounds: 3px blue ring around green.
		{30, 4}: B, {32, 14}: B, {33, 14}: G, {40, 14}: G, {46, 14}: G, {47, 14}: B, {49, 23}: B, {50, 23}: K,
		{40, 6}: B, {40, 7}: G,
		// Rounded corner: outside the arc is untouched, straight edges are crisp.
		{4, 30}: K, {5, 31}: K, {4, 42}: rgba(white), {16, 30}: rgba(white), {16, 42}: rgba(white),
	})
	// Anti-aliased arc: a pixel straddling the circle gets partial coverage.
	if p := img.RGBAAt(6, 32); p.R != p.G || p.G != p.B || p.R < 60 || p.R > 230 || p.A != 255 {
		t.Errorf("corner pixel (6,32) = %v, want partial gray coverage", p)
	}
	// Half-transparent white over opaque black.
	expect(t, img, 1, map[[2]int]color.RGBA{{40, 40}: gray(128)})
}

func TestRenderBorderedRoundedCorner(t *testing.T) {
	c := newTestContext(t)
	var sc scene.Scene
	sc.Reset(32, 32, white)
	sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: 0, Y: 0, W: 32, H: 32}, Fill: green, BorderColor: red, BorderWidth: 2, Radii: scene.UniformRadii(10)})
	img := render(t, c, &sc, nil)
	expect(t, img, 0, map[[2]int]color.RGBA{
		{0, 0}: rgba(white), {16, 0}: rgba(red), {16, 1}: rgba(red), {16, 2}: rgba(green), {16, 16}: rgba(green),
		{0, 16}: rgba(red), {31, 16}: rgba(red), {29, 16}: rgba(green),
	})
	// Along the diagonal the border follows the arc: green inside, red ring, then white.
	if p := img.RGBAAt(6, 6); p != rgba(green) {
		t.Errorf("inside arc (6,6) = %v, want green", p)
	}
	if p := img.RGBAAt(3, 3); p.R < 128 || p.G > 128 {
		t.Errorf("border on arc (3,3) = %v, want mostly red", p)
	}
}

func TestRenderClip(t *testing.T) {
	c := newTestContext(t)
	var sc scene.Scene
	sc.Reset(64, 64, black)
	full := scene.Rect{W: 64, H: 64}
	// Fractional clip: pixels whose centers are inside are kept.
	sc.PushClip(scene.Rect{X: 10.4, Y: 10.6, W: 20, H: 20})
	sc.AddQuad(scene.Quad{Bounds: full, Fill: red})
	sc.PopClip()
	sc.AddQuad(scene.Quad{Bounds: scene.Rect{W: 8, H: 8}, Fill: green})
	// Nested clips intersect.
	sc.PushClip(scene.Rect{X: 40, Y: 40, W: 20, H: 20})
	sc.PushClip(scene.Rect{X: 50, Y: 50, W: 30, H: 30})
	sc.AddQuad(scene.Quad{Bounds: full, Fill: blue})
	sc.PopClip()
	sc.PopClip()
	// A clip larger than the target is clamped.
	sc.PushClip(scene.Rect{X: -10, Y: 62, W: 200, H: 100})
	sc.AddQuad(scene.Quad{Bounds: full, Fill: white})
	sc.PopClip()
	img := render(t, c, &sc, nil)
	R, G, B, W, K := rgba(red), rgba(green), rgba(blue), rgba(white), rgba(black)
	expect(t, img, 0, map[[2]int]color.RGBA{
		{10, 11}: R, {29, 30}: R, {9, 11}: K, {10, 10}: K, {30, 30}: K, {29, 31}: K,
		{0, 0}: G, {7, 7}: G, {8, 8}: K,
		{50, 50}: B, {59, 59}: B, {49, 50}: K, {50, 49}: K, {60, 59}: K, {45, 45}: K,
		{0, 62}: W, {63, 63}: W, {0, 61}: K,
	})
}

func TestRenderEmptyClipSkipsDraws(t *testing.T) {
	c := newTestContext(t)
	// Built by hand: Scene.AddQuad would drop a fully clipped quad itself.
	sc := scene.Scene{
		Width: 16, Height: 16, Clear: black,
		Quads: []scene.Quad{{Bounds: scene.Rect{W: 16, H: 16}, Fill: red}},
		Clips: []scene.Clip{{Rect: scene.Rect{X: 20, Y: 20, W: 5, H: 5}, MaskIndex: -1}, {Rect: scene.Rect{W: 16, H: 16}, MaskIndex: -1}},
		Cmds: []scene.Cmd{
			{Kind: scene.CmdClip, Start: 0, End: 1},
			{Kind: scene.CmdQuads, Start: 0, End: 1},
			{Kind: scene.CmdClip, Start: 1, End: 2},
			{Kind: scene.CmdQuads, Start: 0, End: 0},
		},
	}
	before := c.Stats()
	img := render(t, c, &sc, nil)
	if d := c.Stats().Draws - before.Draws; d != 0 {
		t.Errorf("draws = %d, want 0", d)
	}
	expect(t, img, 0, map[[2]int]color.RGBA{{8, 8}: rgba(black)})
}

func TestRenderOddSizeReadback(t *testing.T) {
	c := newTestContext(t)
	var sc scene.Scene
	sc.Reset(37, 19, scene.Color{R: 0.2, G: 0.4, B: 0.6, A: 1})
	sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: 30, Y: 12, W: 7, H: 7}, Fill: red})
	img := render(t, c, &sc, nil)
	if img.Rect.Dx() != 37 || img.Rect.Dy() != 19 {
		t.Fatalf("image size %v", img.Rect)
	}
	expect(t, img, 0, map[[2]int]color.RGBA{
		{0, 0}: {51, 102, 153, 255}, {36, 18}: rgba(red), {30, 12}: rgba(red), {29, 18}: {51, 102, 153, 255},
	})
}

func TestRenderTransparentClearIsPremultiplied(t *testing.T) {
	c := newTestContext(t)
	var sc scene.Scene
	sc.Reset(8, 8, scene.Color{R: 1, A: 0.5})
	sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: 4, W: 4, H: 8}, Fill: scene.Color{B: 1, A: 0.5}})
	img := render(t, c, &sc, nil)
	expect(t, img, 1, map[[2]int]color.RGBA{
		{0, 0}: {128, 0, 0, 128},
		// Premultiplied over: blue*0.5 + red*0.5*(1-0.5), alpha 0.5 + 0.5*0.5.
		{6, 0}: {64, 0, 128, 191},
	})
}

func glyphScene(f *fakeRaster) *scene.Scene {
	f.solid(1, 8, 8, 255)
	f.masks[2] = fakeGlyph{func() *image.Alpha {
		m := image.NewAlpha(image.Rect(0, 0, 4, 4))
		for i := range m.Pix {
			m.Pix[i] = 128
		}
		return m
	}(), 1, -4}
	// A sub-image whose stride differs from its width.
	big := image.NewAlpha(image.Rect(0, 0, 16, 16))
	for y := 4; y < 9; y++ {
		for x := 4; x < 10; x++ {
			big.SetAlpha(x, y, color.Alpha{255})
		}
	}
	f.masks[4] = fakeGlyph{big.SubImage(image.Rect(4, 4, 10, 9)).(*image.Alpha), 0, -5}
	// Glyph 3 has no mask (a space).

	var sc scene.Scene
	sc.Reset(64, 64, black)
	sc.AddGlyph(scene.Glyph{Key: key(1), X: 10.4, Y: 20.6, Color: red})
	sc.AddGlyph(scene.Glyph{Key: key(2), X: 30, Y: 20, Color: white})
	sc.AddGlyph(scene.Glyph{Key: key(3), X: 40, Y: 20, Color: white})
	sc.AddGlyph(scene.Glyph{Key: key(4), X: 40, Y: 40, Color: green})
	sc.AddGlyph(scene.Glyph{Key: key(1), X: 4, Y: 60, Color: scene.Color{B: 1, A: 0.5}})
	// Draw order: quad, glyph on top, quad on top of the glyph.
	sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: 48, Y: 0, W: 16, H: 16}, Fill: white})
	sc.AddGlyph(scene.Glyph{Key: key(1), X: 50, Y: 10, Color: black})
	sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: 56, Y: 0, W: 8, H: 4}, Fill: red})
	return &sc
}

func TestRenderGlyphs(t *testing.T) {
	c := newTestContext(t)
	f := newFakeRaster()
	sc := glyphScene(f)
	before := c.Stats()
	img := render(t, c, sc, f)
	if d := c.Stats().Draws - before.Draws; d != 4 {
		t.Errorf("draws = %d, want 4 (glyphs, quad, glyph, quad)", d)
	}
	R, G, W, K := rgba(red), rgba(green), rgba(white), rgba(black)
	expect(t, img, 0, map[[2]int]color.RGBA{
		// Glyph 1 at (10.4, 20.6) snaps to pixel 10 with phase 2 (10.5) and
		// baseline 21; the fake mask ignores the phase: [10,18)x[13,21).
		{10, 13}: R, {17, 20}: R, {9, 13}: K, {18, 13}: K, {10, 12}: K, {10, 21}: K,
		// Strided sub-image mask: [40,46)x[35,40).
		{40, 35}: G, {45, 39}: G, {46, 39}: K, {40, 40}: K, {39, 35}: K,
		// Ordering: black glyph over the white quad, red quad over the glyph.
		{49, 5}: W, {50, 2}: K, {55, 9}: K, {58, 5}: W, {56, 2}: R, {57, 9}: K,
	})
	expect(t, img, 1, map[[2]int]color.RGBA{
		// Glyph 2: 50% coverage of white at offset (1,-4).
		{31, 16}: gray(128), {34, 19}: gray(128), {30, 16}: K, {35, 16}: K,
		// Half-transparent blue glyph.
		{4, 52}: {0, 0, 128, 255},
	})
	if f.calls[key(3)] != 1 {
		t.Errorf("space glyph rasterized %d times, want 1", f.calls[key(3)])
	}
	// Glyph 1 is drawn at whole pixels and at x=10.4, which is a separate
	// subpixel phase with its own mask.
	k1 := key(1)
	k1.SubX = 2
	if f.calls[key(1)] != 1 || f.calls[k1] != 1 {
		t.Errorf("glyph 1 rasterized %d times at phase 0 and %d at phase 2, want 1 and 1", f.calls[key(1)], f.calls[k1])
	}
	if got := c.Stats().GlyphUploads - before.GlyphUploads; got != 4 {
		t.Errorf("glyph uploads = %d, want 4 (glyph 1 at two phases, 2, 4)", got)
	}
	if got := c.Stats().GlyphBytes - before.GlyphBytes; got != 2*8*8+4*4+6*5 {
		t.Errorf("glyph bytes = %d, want %d", got, 2*8*8+4*4+6*5)
	}
}

func TestRepeatedFramesDoNotReuploadGlyphs(t *testing.T) {
	c := newTestContext(t)
	f := newFakeRaster()
	sc := glyphScene(f)
	first := render(t, c, sc, f)
	s1, calls := c.Stats(), f.total()
	for i := 0; i < 3; i++ {
		img := render(t, c, sc, f)
		if string(img.Pix) != string(first.Pix) {
			t.Fatalf("frame %d differs from the first frame", i+2)
		}
	}
	s2 := c.Stats()
	if s2.GlyphUploads != s1.GlyphUploads || s2.GlyphBytes != s1.GlyphBytes || f.total() != calls {
		t.Errorf("repeated frames uploaded %d glyphs (%d bytes) and rasterized %d times",
			s2.GlyphUploads-s1.GlyphUploads, s2.GlyphBytes-s1.GlyphBytes, f.total()-calls)
	}
	if s2.Frames-s1.Frames != 3 || s2.Draws-s1.Draws != 3*4 {
		t.Errorf("frames %d draws %d, want 3 and 12", s2.Frames-s1.Frames, s2.Draws-s1.Draws)
	}
	if s2.InstanceBytes-s1.InstanceBytes != 3*(s1.InstanceBytes) {
		t.Errorf("instance bytes per frame changed: first %d, next three %d", s1.InstanceBytes, s2.InstanceBytes-s1.InstanceBytes)
	}
}

// checkList checks every pixel of the glyphs drawn by listScene.
func checkList(t *testing.T, img *image.RGBA, ids ...uint32) {
	t.Helper()
	for i, id := range ids {
		x0, y0 := i%8*8, i/8*8
		for y := 0; y < 8; y++ {
			for x := 0; x < 8; x++ {
				if got, want := img.RGBAAt(x0+x, y0+y), gray(texel(id, x, y)); got != want {
					t.Errorf("glyph %d pixel (%d,%d) = %v, want %v", id, x0+x, y0+y, got, want)
					return
				}
			}
		}
	}
}

func checkGrid(t *testing.T, img *image.RGBA, from, to uint32) {
	t.Helper()
	checkList(t, img, ids(from, to)...)
}

// TestAtlasGrowthPixels checks the texels survive two successive GPU copies.
func TestAtlasGrowthPixels(t *testing.T) {
	c := newTestContext(t)
	c.atlas.initial, c.atlas.max = 16, 64
	raster := newFakeRaster()
	frame := gridScene(raster, 0, 20)
	for range 2 {
		checkGrid(t, render(t, c, frame, raster), 0, 20)
	}
}

func TestInstanceBuffersGrow(t *testing.T) {
	c := newTestContext(t)
	f := newFakeRaster()
	f.solid(1, 1, 1, 255)
	var sc scene.Scene
	sc.Reset(64, 64, black)
	// 2048 quads (160 KiB) and 1024 glyphs (64 KiB) exceed the initial 16 KiB.
	for i := 0; i < 2048; i++ {
		x, y := i%64, i/64
		sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: float32(x), Y: float32(y), W: 1, H: 1}, Fill: scene.Color{R: float32(x) / 63, A: 1}})
	}
	for i := 0; i < 1024; i++ {
		x, y := i%64, 32+i/64
		sc.AddGlyph(scene.Glyph{Key: key(1), X: float32(x), Y: float32(y + 1), Color: scene.Color{G: float32(x) / 63, A: 1}})
	}
	img := render(t, c, &sc, f)
	expect(t, img, 1, map[[2]int]color.RGBA{
		{0, 0}: rgba(black), {63, 31}: rgba(red), {21, 31}: {85, 0, 0, 255},
		{63, 47}: rgba(green), {42, 47}: {0, 170, 0, 255}, {10, 48}: rgba(black),
	})
	if s := c.activeSlot(); s.quads.size < 2048*quadStride || s.glyphs.size < 1024*glyphStride {
		t.Errorf("buffer sizes %d/%d", s.quads.size, s.glyphs.size)
	}
}

func TestRenderRejectsInvalidScenes(t *testing.T) {
	c := newTestContext(t)
	cases := map[string]*scene.Scene{
		"zero size":     {Width: 0, Height: 10},
		"quad range":    {Width: 4, Height: 4, Cmds: []scene.Cmd{{Kind: scene.CmdQuads, Start: 0, End: 1}}},
		"clip index":    {Width: 4, Height: 4, Cmds: []scene.Cmd{{Kind: scene.CmdClip, Start: 0, End: 1}}},
		"unknown kind":  {Width: 4, Height: 4, Cmds: []scene.Cmd{{Kind: 99}}},
		"no rasterizer": {Width: 4, Height: 4, Glyphs: []scene.Glyph{{}}, Cmds: []scene.Cmd{{Kind: scene.CmdGlyphs, Start: 0, End: 1}}},
		"shadow range":  {Width: 4, Height: 4, Cmds: []scene.Cmd{{Kind: scene.CmdShadows, Start: 0, End: 1}}},
		"image range":   {Width: 4, Height: 4, Images: []scene.Image{{}}, Cmds: []scene.Cmd{{Kind: scene.CmdImages, Start: 1, End: 0}}},
		"mask range":    {Width: 4, Height: 4, Masks: []scene.Mask{{}}, Cmds: []scene.Cmd{{Kind: scene.CmdMasks, Start: 0, End: 2}}},
	}
	for name, sc := range cases {
		if _, err := c.RenderImage(sc, nil); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
	if _, err := c.RenderImage(nil, nil); err == nil {
		t.Error("nil scene: no error")
	}
}

func TestBothSurfaceFormatsBuild(t *testing.T) {
	c := newTestContext(t)
	for _, f := range []webgpu.TextureFormat{webgpu.TextureFormatBGRA8Unorm, webgpu.TextureFormatRGBA8Unorm} {
		if _, err := c.pipelines(f); err != nil {
			t.Fatalf("format %#x: %v", f, err)
		}
	}
}

func TestClosedContext(t *testing.T) {
	c := newTestContext(t)
	c.Close()
	c.Close()
	var sc scene.Scene
	sc.Reset(4, 4, black)
	if _, err := c.RenderImage(&sc, nil); !errors.Is(err, ErrClosed) {
		t.Fatalf("RenderImage after Close = %v", err)
	}
}

func TestRenderNonuniformZeroWidthAtFractionalEdge(t *testing.T) {
	c := newTestContext(t)
	var sc scene.Scene
	sc.Reset(32, 24, blue)
	sc.AddBorderQuad(scene.Quad{Bounds: scene.Rect{X: 1.5, Y: 1.5, W: 24, H: 20}, BorderColor: red, Radii: scene.UniformRadii(4)},
		[4]float32{0, 3, 5, 2})
	img := render(t, c, &sc, nil)
	expect(t, img, 0, map[[2]int]color.RGBA{
		{12, 1}: rgba(blue), {12, 2}: rgba(blue), {12, 3}: rgba(blue),
		{2, 10}: rgba(red), {24, 10}: rgba(red), {12, 20}: rgba(red),
	})
}
