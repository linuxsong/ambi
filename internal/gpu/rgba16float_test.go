package gpu

import (
	"errors"
	"fmt"
	"testing"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
	"github.com/linuxsong/ambi/internal/platform"
)

func TestRGBA16FloatFormatAndBytes(t *testing.T) {
	if webgpu.TextureFormatRGBA16Float != 5 || webgpu.TextureFormatRGBA32Float != 4 {
		t.Fatalf("texture format wire values changed: RGBA32Float=%d RGBA16Float=%d", webgpu.TextureFormatRGBA32Float, webgpu.TextureFormatRGBA16Float)
	}
	for _, tc := range []struct {
		format webgpu.TextureFormat
		bpp    uint64
	}{
		{webgpu.TextureFormatR8Unorm, 1},
		{webgpu.TextureFormatRGBA8Unorm, 4},
		{webgpu.TextureFormatBGRA8Unorm, 4},
		{webgpu.TextureFormatRGBA16Float, 8},
		{webgpu.TextureFormatRGBA32Float, 16},
	} {
		if got := textureFormatBPP(tc.format); got != tc.bpp {
			t.Errorf("format %d bpp=%d, want %d", tc.format, got, tc.bpp)
		}
	}
	c, _ := recordingContext(t)
	tex, err := c.layerTexture(webgpu.TextureFormatRGBA16Float, 2, 3)
	if err != nil {
		t.Fatal(err)
	}
	if got := tex.bytes(); got != 48 {
		t.Fatalf("layer texture bytes=%d, want 48", got)
	}
	if got := c.Stats().LayerTextureBytes; got != 48 {
		t.Fatalf("LayerTextureBytes=%d, want 48", got)
	}
	if got := readbackStrideFor(32, 8); got != 256 {
		t.Fatalf("16F stride at 256 bytes=%d", got)
	}
	if got := readbackStrideFor(33, 8); got != 512 {
		t.Fatalf("16F stride above 256 bytes=%d", got)
	}
	if got := readbackStride(32); got != 256 {
		t.Fatalf("8-bit stride changed: %d", got)
	}
}

func TestRGBA16FloatLayerPoolBudgetBoundaries(t *testing.T) {
	for _, tc := range []struct {
		format webgpu.TextureFormat
		budget uint64
		extra  uint64
	}{
		{webgpu.TextureFormatRGBA8Unorm, layerPoolBudget, 4},
		{webgpu.TextureFormatRGBA16Float, 2 * layerPoolBudget, 8},
	} {
		t.Run(rgba16FloatTestFormatName(tc.format), func(t *testing.T) {
			c, _ := recordingContext(t)
			take := func(width, height int) *layerTexture {
				t.Helper()
				tex, err := c.layerTexture(tc.format, width, height)
				if err != nil {
					t.Fatal(err)
				}
				return tex
			}
			c.cache.frame++
			large := take(4096, 4096)
			if large.bytes() != tc.budget {
				t.Fatalf("large texture bytes=%d, want %d", large.bytes(), tc.budget)
			}
			c.cache.frame++
			c.trimLayerBudget(layerPoolBudgetFor(tc.format))
			if c.Stats().LayerTextureBytes != tc.budget {
				t.Fatal("texture evicted at exact budget")
			}
			if take(4096, 4096) != large {
				t.Fatal("large texture was not reused")
			}
			tiny := take(1, 1)
			c.trimLayerBudget(layerPoolBudgetFor(tc.format))
			if got := c.Stats().LayerTextureBytes; got != tc.budget+tc.extra {
				t.Fatalf("active over-budget bytes=%d, want %d", got, tc.budget+tc.extra)
			}
			c.cache.frame++
			if take(1, 1) != tiny {
				t.Fatal("small texture was not reused")
			}
			c.trimLayerBudget(layerPoolBudgetFor(tc.format))
			if got := c.Stats().LayerTextureBytes; got != tc.extra {
				t.Fatalf("idle large texture survived budget trim: %d", got)
			}
		})
	}
}

func rgba16FloatTestFormatName(f webgpu.TextureFormat) string {
	switch f {
	case webgpu.TextureFormatRGBA8Unorm:
		return "RGBA8Unorm"
	case webgpu.TextureFormatRGBA16Float:
		return "RGBA16Float"
	default:
		return "other"
	}
}

func TestRGBA16FloatLayerLargeThreshold(t *testing.T) {
	for _, tc := range []struct {
		format        webgpu.TextureFormat
		width, height int
		wantReused    bool
	}{
		{webgpu.TextureFormatRGBA8Unorm, 2048, 2048, true},
		{webgpu.TextureFormatRGBA8Unorm, 2048, 2049, false},
		{webgpu.TextureFormatRGBA16Float, 2048, 2048, true},
		{webgpu.TextureFormatRGBA16Float, 2048, 2049, false},
	} {
		t.Run(fmt.Sprintf("%s/%dx%d", rgba16FloatTestFormatName(tc.format), tc.width, tc.height), func(t *testing.T) {
			c, _ := recordingContext(t)
			c.cache.frame++
			large, err := c.layerTexture(tc.format, tc.width, tc.height)
			if err != nil {
				t.Fatal(err)
			}
			reused := true
			for range layerSmallFrames + 1 {
				c.cache.frame++
				tex, takeErr := c.layerTexture(tc.format, 16, 16)
				if takeErr != nil {
					t.Fatal(takeErr)
				}
				reused = tex == large
			}
			if reused != tc.wantReused {
				t.Fatalf("bytes=%d threshold=%d reused=%v, want %v", large.bytes(), layerLargeBytesFor(tc.format), reused, tc.wantReused)
			}
		})
	}
}

func TestRGBA16FloatLayerPoolMixedFormatTrim(t *testing.T) {
	c, _ := recordingContext(t)
	c.cache.frame++
	half, err := c.layerTexture(webgpu.TextureFormatRGBA16Float, 4096, 4096)
	if err != nil {
		t.Fatal(err)
	}
	c.cache.frame++
	byteTexture, err := c.layerTexture(webgpu.TextureFormatRGBA8Unorm, 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	if byteTexture == half {
		t.Fatal("layer pool reused a texture across formats")
	}
	c.trimLayerBudget(layerPoolBudgetFor(webgpu.TextureFormatRGBA8Unorm))
	if got := c.Stats().LayerTextureBytes; got != 4 {
		t.Fatalf("mixed pool did not return to 64 MiB policy: %d", got)
	}
}

func TestRGBA16FloatSurfaceConfigureDeferredAndImmediate(t *testing.T) {
	c, device := recordingContext(t)
	device.Strict = true
	device.SurfaceFormats = []webgpu.TextureFormat{
		webgpu.TextureFormatUndefined,
		webgpu.TextureFormatBGRA8Unorm,
		webgpu.TextureFormatRGBA16Float,
	}
	device.SurfaceColorSpaces = []webgpu.SurfaceColorSpace{
		webgpu.SurfaceColorSpaceSRGB,
		webgpu.SurfaceColorSpaceDisplayP3,
		webgpu.SurfaceColorSpaceExtendedLinearSRGB,
	}
	surface, err := c.NewSurface(platform.SurfaceTarget{})
	if err != nil {
		t.Fatal(err)
	}
	if err := surface.ConfigureColor(webgpu.TextureFormatRGBA16Float, webgpu.SurfaceColorSpaceExtendedLinearSRGB); err != nil {
		t.Fatalf("deferred RGBA16Float ConfigureColor failed: %v", err)
	}
	if got := configureCallCount(device.Calls); got != 0 {
		t.Fatalf("deferred RGBA16Float issued %d configure calls", got)
	}
	if surface.Format() != webgpu.TextureFormatRGBA16Float || surface.ColorSpace() != webgpu.SurfaceColorSpaceExtendedLinearSRGB {
		t.Fatalf("deferred state = %v/%v", surface.Format(), surface.ColorSpace())
	}
	if err := surface.Configure(64, 48); err != nil {
		t.Fatalf("deferred RGBA16Float Configure failed: %v", err)
	}
	if err := surface.ConfigureColor(webgpu.TextureFormatBGRA8Unorm, webgpu.SurfaceColorSpaceSRGB); err != nil {
		t.Fatalf("restore BGRA8 ConfigureColor failed: %v", err)
	}
	if err := surface.ConfigureColor(webgpu.TextureFormatRGBA16Float, webgpu.SurfaceColorSpaceExtendedLinearSRGB); err != nil {
		t.Fatalf("immediate RGBA16Float ConfigureColor failed: %v", err)
	}
	hdrConfigureCalls := 0
	for _, call := range device.Calls {
		if call.Method != "ConfigureSurface" {
			continue
		}
		cfg := call.Descriptor.(webgpu.SurfaceConfiguration)
		if cfg.Format != webgpu.TextureFormatRGBA16Float || cfg.ColorSpace != webgpu.SurfaceColorSpaceExtendedLinearSRGB {
			continue
		}
		if cfg.Width == 64 && cfg.Height == 48 {
			hdrConfigureCalls++
		}
	}
	if hdrConfigureCalls != 2 {
		t.Fatalf("RGBA16Float backend configure calls = %d, want deferred + immediate", hdrConfigureCalls)
	}
	if err := surface.Render(surfaceFrame(), nil); err != nil {
		t.Fatalf("Render on RGBA16Float surface failed: %v", err)
	}
}

func TestRGBA16FloatSurfaceRejectedWithoutSideEffects(t *testing.T) {
	c, device := recordingContext(t)
	device.SurfaceFormats = []webgpu.TextureFormat{
		webgpu.TextureFormatUndefined,
		webgpu.TextureFormatBGRA8Unorm,
		webgpu.TextureFormatRGBA16Float,
	}
	device.SurfaceColorSpaces = []webgpu.SurfaceColorSpace{
		webgpu.SurfaceColorSpaceSRGB,
		webgpu.SurfaceColorSpaceDisplayP3,
		webgpu.SurfaceColorSpaceExtendedLinearSRGB,
	}
	surface, err := c.NewSurface(platform.SurfaceTarget{})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		format     webgpu.TextureFormat
		colorSpace webgpu.SurfaceColorSpace
	}{
		{webgpu.TextureFormatRGBA16Float, webgpu.SurfaceColorSpaceSRGB},
		{webgpu.TextureFormatRGBA16Float, webgpu.SurfaceColorSpaceDisplayP3},
		{webgpu.TextureFormatBGRA8Unorm, webgpu.SurfaceColorSpaceExtendedLinearSRGB},
	} {
		beforeCalls := len(device.Calls)
		beforeAbandoned := c.AbandonedSurfaces()
		err = surface.ConfigureColor(tc.format, tc.colorSpace)
		if !errors.Is(err, ErrUnsupportedSurfaceColor) {
			t.Fatalf("ConfigureColor(%v, %v) err=%v", tc.format, tc.colorSpace, err)
		}
		if got := configureCallCount(device.Calls[beforeCalls:]); got != 0 {
			t.Fatalf("ConfigureColor(%v, %v) issued %d configure calls", tc.format, tc.colorSpace, got)
		}
		if device.Fault() != nil || c.DeviceError() != nil || c.AbandonedSurfaces() != beforeAbandoned {
			t.Fatalf("ConfigureColor(%v, %v) mutated device or abandonment state", tc.format, tc.colorSpace)
		}
		if surface.Format() != webgpu.TextureFormatBGRA8Unorm || surface.ColorSpace() != webgpu.SurfaceColorSpaceSRGB || surface.configured {
			t.Fatalf("ConfigureColor(%v, %v) mutated surface state", tc.format, tc.colorSpace)
		}
		if surface.recovery != (surfaceRecovery{}) {
			t.Fatalf("ConfigureColor(%v, %v) mutated recovery: %+v", tc.format, tc.colorSpace, surface.recovery)
		}
	}
}

func TestRGBA16FloatSurfaceConfigureRollback(t *testing.T) {
	for _, tc := range []struct {
		name        string
		configure   error
		wantPending bool
	}{
		{"backend_rejected", webgpu.ErrSurfaceConfigRejected, false},
		{"recovery_failed", webgpu.ErrSurfaceConfigRecoveryFailed, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, device := recordingContext(t)
			device.Strict = true
			device.SurfaceFormats = []webgpu.TextureFormat{
				webgpu.TextureFormatUndefined,
				webgpu.TextureFormatBGRA8Unorm,
				webgpu.TextureFormatRGBA16Float,
			}
			device.SurfaceColorSpaces = []webgpu.SurfaceColorSpace{
				webgpu.SurfaceColorSpaceSRGB,
				webgpu.SurfaceColorSpaceExtendedLinearSRGB,
			}
			surface := recordingSurface(t, c, 64, 48)
			device.ConfigureSurfaceColorHook = func(_ webgpu.Surface, cfg webgpu.SurfaceConfiguration) error {
				if cfg.Format == webgpu.TextureFormatRGBA16Float {
					return tc.configure
				}
				return nil
			}
			err := surface.ConfigureColor(webgpu.TextureFormatRGBA16Float, webgpu.SurfaceColorSpaceExtendedLinearSRGB)
			if !errors.Is(err, tc.configure) {
				t.Fatalf("ConfigureColor err=%v, want %v", err, tc.configure)
			}
			if device.Fault() != nil || c.DeviceError() != nil || device.DeviceLost() {
				t.Fatalf("rollback poisoned device: fault=%v lost=%v", device.Fault(), device.DeviceLost())
			}
			if surface.Format() != webgpu.TextureFormatBGRA8Unorm || surface.ColorSpace() != webgpu.SurfaceColorSpaceSRGB || !surface.configured {
				t.Fatalf("rollback state=%v/%v configured=%v", surface.Format(), surface.ColorSpace(), surface.configured)
			}
			if surface.recovery.reconfigurePending != tc.wantPending {
				t.Fatalf("reconfigurePending=%v, want %v", surface.recovery.reconfigurePending, tc.wantPending)
			}
			device.ConfigureSurfaceColorHook = nil
			if err := surface.Render(surfaceFrame(), nil); err != nil {
				t.Fatalf("Render after rollback failed: %v", err)
			}
			if surface.recovery.reconfigurePending {
				t.Fatal("reconfigurePending survived successful recovery")
			}
		})
	}
}
