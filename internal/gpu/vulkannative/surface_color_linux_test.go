//go:build linux && !android && (amd64 || arm64)

package vulkannative

import (
	"encoding/binary"
	"errors"
	"math"
	"os"
	"slices"
	"testing"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
	"github.com/linuxsong/ambi/internal/platform"
)

const (
	vkColorSpaceDisplayP3LinearEXT uint32 = 1000104003
	vkColorSpacePassThroughEXT     uint32 = 1000104013
)

const rgba16FloatRequiredFeatures = vkFormatFeatureSampledImageBit |
	vkFormatFeatureSampledImageFilterLinearBit |
	vkFormatFeatureColorAttachmentBit |
	vkFormatFeatureColorAttachmentBlendBit |
	vkFormatFeatureTransferSrcBit |
	vkFormatFeatureTransferDstBit

func newFakeWaylandP3Vulkan() *fakeVulkanState {
	f := newFakeWaylandWSIVulkan()
	f.instanceExts = append(f.instanceExts, vkExtSwapchainColorspaceName)
	f.surfaceFormats = []vkSurfaceFormatKHR{
		{format: vkFormatB8G8R8A8Unorm, colorSpace: vkColorSpaceSRGBNonlinearKHR},
		{format: vkFormatR8G8B8A8Unorm, colorSpace: vkColorSpaceSRGBNonlinearKHR},
		{format: vkFormatB8G8R8A8Unorm, colorSpace: vkColorSpaceDisplayP3NonlinearEXT},
		{format: vkFormatR8G8B8A8Unorm, colorSpace: vkColorSpaceDisplayP3NonlinearEXT},
	}
	return f
}

func newFakeWaylandHDRVulkan() *fakeVulkanState {
	f := newFakeWaylandP3Vulkan()
	f.formatFeaturesHook = func(format uint32) uint32 {
		if format == vkFormatR16G16B16A16Sfloat {
			return rgba16FloatRequiredFeatures
		}
		return vkFormatFeatureSampledImageBit
	}
	f.surfaceFormats = append(f.surfaceFormats, vkSurfaceFormatKHR{
		format:     vkFormatR16G16B16A16Sfloat,
		colorSpace: vkColorSpaceExtendedSRGBLinearEXT,
	})
	return f
}

func decodeFloat16ForTest(bits uint16) float32 {
	sign := 1.0
	if bits&0x8000 != 0 {
		sign = -1.0
	}
	exponent := (bits >> 10) & 0x1f
	fraction := bits & 0x03ff
	switch exponent {
	case 0:
		return float32(sign * math.Ldexp(float64(fraction), -24))
	case 0x1f:
		if fraction != 0 {
			return float32(math.NaN())
		}
		return float32(sign * math.Inf(1))
	default:
		return float32(sign * math.Ldexp(float64(0x0400|fraction), int(exponent)-25))
	}
}

func TestSwapchainColorspaceExtensionNegotiation(t *testing.T) {
	t.Run("enabled_when_present_with_wsi", func(t *testing.T) {
		fake := newFakeWaylandP3Vulkan()
		dev, rep, err := openFakeWSIDevice(t, fake, OpenOptions{}, false)
		if err != nil {
			t.Fatal(err)
		}
		defer dev.Close()
		if !rep.SwapchainColorspaceEnabled || !dev.wsiCaps.hasSwapchainColorspace {
			t.Fatalf("expected SwapchainColorspaceEnabled=true, rep=%+v caps=%+v", rep, dev.wsiCaps)
		}
		if !slices.Contains(fake.observedInstExts, vkExtSwapchainColorspaceName) {
			t.Fatalf("observedInstExts %v missing %s", fake.observedInstExts, vkExtSwapchainColorspaceName)
		}
	})

	t.Run("graceful_degrade_when_extension_missing", func(t *testing.T) {
		fake := newFakeWaylandWSIVulkan()
		fake.surfaceFormats = []vkSurfaceFormatKHR{
			{format: vkFormatB8G8R8A8Unorm, colorSpace: vkColorSpaceSRGBNonlinearKHR},
			{format: vkFormatB8G8R8A8Unorm, colorSpace: vkColorSpaceDisplayP3NonlinearEXT},
		}
		dev, rep, err := openFakeWSIDevice(t, fake, OpenOptions{}, false)
		if err != nil {
			t.Fatal(err)
		}
		defer dev.Close()
		if rep.SwapchainColorspaceEnabled || dev.wsiCaps.hasSwapchainColorspace {
			t.Fatalf("expected SwapchainColorspaceEnabled=false, rep=%+v", rep)
		}
		if slices.Contains(fake.observedInstExts, vkExtSwapchainColorspaceName) {
			t.Fatalf("enabled missing %s: %v", vkExtSwapchainColorspaceName, fake.observedInstExts)
		}
		surf, err := dev.CreateSurface(testWaylandTarget())
		if err != nil {
			t.Fatal(err)
		}
		defer dev.ReleaseSurface(surf)
		caps := dev.SurfaceCapabilities(surf)
		if !slices.Equal(caps.ColorSpaces, []webgpu.SurfaceColorSpace{webgpu.SurfaceColorSpaceSRGB}) {
			t.Fatalf("ColorSpaces without ext = %v, want [srgb]", caps.ColorSpaces)
		}
		err = dev.ConfigureSurfaceColor(surf, webgpu.SurfaceConfiguration{
			Format:     webgpu.TextureFormatBGRA8Unorm,
			Usage:      webgpu.TextureUsageRenderAttachment,
			Width:      64,
			Height:     64,
			AlphaMode:  webgpu.AlphaModeOpaque,
			ColorSpace: webgpu.SurfaceColorSpaceDisplayP3,
		})
		if !errors.Is(err, webgpu.ErrSurfaceConfigRejected) || dev.Fault() != nil {
			t.Fatalf("P3 without ext = (%v, fault=%v), want ErrSurfaceConfigRejected without fault", err, dev.Fault())
		}
	})

	t.Run("not_enabled_without_wsi_surface", func(t *testing.T) {
		fake := newDefaultFakeVulkan()
		fake.instanceExts = append(fake.instanceExts, vkExtSwapchainColorspaceName)
		dev, rep, err := openFakeWSIDevice(t, fake, OpenOptions{}, false)
		if err != nil {
			t.Fatal(err)
		}
		defer dev.Close()
		if rep.SwapchainColorspaceEnabled || slices.Contains(fake.observedInstExts, vkExtSwapchainColorspaceName) {
			t.Fatalf("enabled %s without VK_KHR_surface: rep=%+v exts=%v", vkExtSwapchainColorspaceName, rep, fake.observedInstExts)
		}
	})
}

func TestSurfaceCapabilitiesExactPairsAndX11Gate(t *testing.T) {
	// ADR-137 Stage 3C restricts Wayland surface capabilities to sRGB and Display P3 exact pairs.
	t.Run("wayland_filters_unsupported_color_spaces_and_enforces_exact_pairs", func(t *testing.T) {
		fake := newFakeWaylandP3Vulkan()
		// BGRA8 supports both SRGB and Display P3; RGBA8 supports ONLY SRGB;
		// non-Stage-3C enums and RGBA16F must be ignored.
		fake.surfaceFormats = []vkSurfaceFormatKHR{
			{format: vkFormatR16G16B16A16Sfloat, colorSpace: vkColorSpaceExtendedSRGBLinearEXT},
			{format: vkFormatB8G8R8A8Unorm, colorSpace: vkColorSpaceDisplayP3LinearEXT},
			{format: vkFormatB8G8R8A8Unorm, colorSpace: vkColorSpacePassThroughEXT},
			{format: vkFormatB8G8R8A8Unorm, colorSpace: vkColorSpaceSRGBNonlinearKHR},
			{format: vkFormatR8G8B8A8Unorm, colorSpace: vkColorSpaceSRGBNonlinearKHR},
			{format: vkFormatB8G8R8A8Unorm, colorSpace: vkColorSpaceDisplayP3NonlinearEXT},
		}
		dev, _, err := openFakeWSIDevice(t, fake, OpenOptions{}, false)
		if err != nil {
			t.Fatal(err)
		}
		defer dev.Close()
		surf, err := dev.CreateSurface(testWaylandTarget())
		if err != nil {
			t.Fatal(err)
		}
		defer dev.ReleaseSurface(surf)

		caps := dev.SurfaceCapabilities(surf)
		wantFormats := []webgpu.TextureFormat{webgpu.TextureFormatBGRA8Unorm}
		wantCS := []webgpu.SurfaceColorSpace{webgpu.SurfaceColorSpaceSRGB, webgpu.SurfaceColorSpaceDisplayP3}
		if !slices.Equal(caps.Formats, wantFormats) || !slices.Equal(caps.ColorSpaces, wantCS) {
			t.Fatalf("caps = (formats=%v cs=%v), want (%v, %v)", caps.Formats, caps.ColorSpaces, wantFormats, wantCS)
		}

		// Configure valid (BGRA8, DisplayP3) pair.
		err = dev.ConfigureSurfaceColor(surf, webgpu.SurfaceConfiguration{
			Format:     webgpu.TextureFormatBGRA8Unorm,
			Usage:      webgpu.TextureUsageRenderAttachment,
			Width:      64,
			Height:     48,
			AlphaMode:  webgpu.AlphaModeOpaque,
			ColorSpace: webgpu.SurfaceColorSpaceDisplayP3,
		})
		if err != nil || dev.Fault() != nil {
			t.Fatalf("ConfigureSurfaceColor(BGRA8, P3) = (%v, fault=%v)", err, dev.Fault())
		}
		s := dev.handles[uint64(surf)].(*surfaceRes)
		if s.activeBundle == nil ||
			s.activeBundle.colorSpace != webgpu.SurfaceColorSpaceDisplayP3 ||
			s.activeBundle.vkColorSpace != vkColorSpaceDisplayP3NonlinearEXT ||
			fake.observedSwapchainInfos[len(fake.observedSwapchainInfos)-1].imageColorSpace != vkColorSpaceDisplayP3NonlinearEXT {
			t.Fatalf("bundle/swapchain color space mismatch: bundle=%+v infos=%+v", s.activeBundle, fake.observedSwapchainInfos)
		}

		// Request unsupported exact pair (RGBA8, DisplayP3) -> Defense 2 rejects with zero side effects.
		prevBundle := s.activeBundle
		destroyBefore := fake.destroySwapchainCalls
		err = dev.ConfigureSurfaceColor(surf, webgpu.SurfaceConfiguration{
			Format:     webgpu.TextureFormatRGBA8Unorm,
			Usage:      webgpu.TextureUsageRenderAttachment,
			Width:      64,
			Height:     48,
			AlphaMode:  webgpu.AlphaModeOpaque,
			ColorSpace: webgpu.SurfaceColorSpaceDisplayP3,
		})
		if !errors.Is(err, webgpu.ErrSurfaceConfigRejected) || errors.Is(err, webgpu.ErrSurfaceConfigRecoveryFailed) {
			t.Fatalf("unsupported exact pair err = %v, want ErrSurfaceConfigRejected", err)
		}
		if dev.Fault() != nil || s.activeBundle != prevBundle || fake.destroySwapchainCalls != destroyBefore {
			t.Fatalf("Defense 2 had side effects: fault=%v bundleSame=%v destroys=%d/%d",
				dev.Fault(), s.activeBundle == prevBundle, fake.destroySwapchainCalls, destroyBefore)
		}

		// Only non-Stage-3C enums -> zero capabilities.
		fake.surfaceFormats = []vkSurfaceFormatKHR{
			{format: vkFormatR16G16B16A16Sfloat, colorSpace: vkColorSpaceExtendedSRGBLinearEXT},
			{format: vkFormatB8G8R8A8Unorm, colorSpace: vkColorSpacePassThroughEXT},
		}
		if got := dev.SurfaceCapabilities(surf); got.Formats != nil || got.ColorSpaces != nil {
			t.Fatalf("expected empty caps for unsupported enums, got %+v", got)
		}
	})

	t.Run("asymmetric_driver_pairs_close_cartesian_product", func(t *testing.T) {
		type pairCheck struct {
			format     webgpu.TextureFormat
			colorSpace webgpu.SurfaceColorSpace
			wantVKCS   uint32
			wantReject bool
		}
		cases := []struct {
			name        string
			raw         []vkSurfaceFormatKHR
			wantFormats []webgpu.TextureFormat
			wantCS      []webgpu.SurfaceColorSpace
			checks      []pairCheck
		}{
			{
				name: "disjoint_rgba8_srgb_and_bgra8_p3",
				raw: []vkSurfaceFormatKHR{
					{format: vkFormatR8G8B8A8Unorm, colorSpace: vkColorSpaceSRGBNonlinearKHR},
					{format: vkFormatB8G8R8A8Unorm, colorSpace: vkColorSpaceDisplayP3NonlinearEXT},
				},
				wantFormats: []webgpu.TextureFormat{webgpu.TextureFormatRGBA8Unorm},
				wantCS:      []webgpu.SurfaceColorSpace{webgpu.SurfaceColorSpaceSRGB},
				checks: []pairCheck{
					{format: webgpu.TextureFormatRGBA8Unorm, colorSpace: webgpu.SurfaceColorSpaceSRGB, wantVKCS: vkColorSpaceSRGBNonlinearKHR},
					{format: webgpu.TextureFormatBGRA8Unorm, colorSpace: webgpu.SurfaceColorSpaceSRGB, wantReject: true},
				},
			},
			{
				name: "shared_rgba8_both_spaces",
				raw: []vkSurfaceFormatKHR{
					{format: vkFormatB8G8R8A8Unorm, colorSpace: vkColorSpaceSRGBNonlinearKHR},
					{format: vkFormatR8G8B8A8Unorm, colorSpace: vkColorSpaceSRGBNonlinearKHR},
					{format: vkFormatR8G8B8A8Unorm, colorSpace: vkColorSpaceDisplayP3NonlinearEXT},
				},
				wantFormats: []webgpu.TextureFormat{webgpu.TextureFormatRGBA8Unorm},
				wantCS:      []webgpu.SurfaceColorSpace{webgpu.SurfaceColorSpaceSRGB, webgpu.SurfaceColorSpaceDisplayP3},
				checks: []pairCheck{
					{format: webgpu.TextureFormatRGBA8Unorm, colorSpace: webgpu.SurfaceColorSpaceSRGB, wantVKCS: vkColorSpaceSRGBNonlinearKHR},
					{format: webgpu.TextureFormatRGBA8Unorm, colorSpace: webgpu.SurfaceColorSpaceDisplayP3, wantVKCS: vkColorSpaceDisplayP3NonlinearEXT},
				},
			},
			{
				name: "p3_only_without_srgb",
				raw: []vkSurfaceFormatKHR{
					{format: vkFormatB8G8R8A8Unorm, colorSpace: vkColorSpaceDisplayP3NonlinearEXT},
				},
				wantFormats: nil,
				wantCS:      nil,
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				fake := newFakeWaylandP3Vulkan()
				fake.surfaceFormats = tc.raw
				dev, _, err := openFakeWSIDevice(t, fake, OpenOptions{}, false)
				if err != nil {
					t.Fatal(err)
				}
				defer dev.Close()
				surf, err := dev.CreateSurface(testWaylandTarget())
				if err != nil {
					t.Fatal(err)
				}
				defer dev.ReleaseSurface(surf)

				caps := dev.SurfaceCapabilities(surf)
				if !slices.Equal(caps.Formats, tc.wantFormats) || !slices.Equal(caps.ColorSpaces, tc.wantCS) {
					t.Fatalf("caps = (formats=%v cs=%v), want (%v, %v)",
						caps.Formats, caps.ColorSpaces, tc.wantFormats, tc.wantCS)
				}
				s := dev.handles[uint64(surf)].(*surfaceRes)
				for _, ck := range tc.checks {
					prevBundle := s.activeBundle
					destroyBefore := fake.destroySwapchainCalls
					err := dev.ConfigureSurfaceColor(surf, webgpu.SurfaceConfiguration{
						Format:     ck.format,
						Usage:      webgpu.TextureUsageRenderAttachment,
						Width:      64,
						Height:     48,
						AlphaMode:  webgpu.AlphaModeOpaque,
						ColorSpace: ck.colorSpace,
					})
					if ck.wantReject {
						if !errors.Is(err, webgpu.ErrSurfaceConfigRejected) || errors.Is(err, webgpu.ErrSurfaceConfigRecoveryFailed) {
							t.Fatalf("ConfigureSurfaceColor(%v, %v) = %v, want ErrSurfaceConfigRejected",
								ck.format, ck.colorSpace, err)
						}
						if dev.Fault() != nil || s.activeBundle != prevBundle || fake.destroySwapchainCalls != destroyBefore {
							t.Fatalf("rejected (%v, %v) had side effects: fault=%v sameBundle=%v destroys=%d/%d",
								ck.format, ck.colorSpace, dev.Fault(), s.activeBundle == prevBundle, fake.destroySwapchainCalls, destroyBefore)
						}
						continue
					}
					if err != nil || dev.Fault() != nil {
						t.Fatalf("ConfigureSurfaceColor(%v, %v) = (%v, fault=%v), want nil",
							ck.format, ck.colorSpace, err, dev.Fault())
					}
					if s.activeBundle == nil || s.activeBundle.format != ck.format ||
						s.activeBundle.colorSpace != ck.colorSpace || s.activeBundle.vkColorSpace != ck.wantVKCS {
						t.Fatalf("bundle mismatch for (%v, %v): %+v", ck.format, ck.colorSpace, s.activeBundle)
					}
				}
			})
		}
	})

	t.Run("x11_locked_to_srgb_even_with_extension_and_driver_p3", func(t *testing.T) {
		fake := newFakeWSIVulkan()
		fake.instanceExts = append(fake.instanceExts, vkKhrWaylandSurfaceName, vkExtSwapchainColorspaceName)
		fake.surfaceFormats = []vkSurfaceFormatKHR{
			{format: vkFormatB8G8R8A8Unorm, colorSpace: vkColorSpaceSRGBNonlinearKHR},
			{format: vkFormatB8G8R8A8Unorm, colorSpace: vkColorSpaceDisplayP3NonlinearEXT},
			{format: vkFormatR8G8B8A8Unorm, colorSpace: vkColorSpaceDisplayP3NonlinearEXT},
		}
		dev, rep, err := openFakeWSIDevice(t, fake, OpenOptions{}, false)
		if err != nil {
			t.Fatal(err)
		}
		defer dev.Close()
		if !rep.SwapchainColorspaceEnabled {
			t.Fatal("expected SwapchainColorspaceEnabled on dual-WSI instance")
		}
		xSurf, err := dev.CreateSurface(testXlibTarget())
		if err != nil {
			t.Fatal(err)
		}
		defer dev.ReleaseSurface(xSurf)

		caps := dev.SurfaceCapabilities(xSurf)
		if !slices.Equal(caps.ColorSpaces, []webgpu.SurfaceColorSpace{webgpu.SurfaceColorSpaceSRGB}) ||
			!slices.Equal(caps.Formats, []webgpu.TextureFormat{webgpu.TextureFormatBGRA8Unorm}) {
			t.Fatalf("X11 caps leaked P3: %+v", caps)
		}

		// Configure sRGB first, then verify P3 request is rejected with zero side effects.
		if err := dev.ConfigureSurfaceColor(xSurf, webgpu.SurfaceConfiguration{
			Format:     webgpu.TextureFormatBGRA8Unorm,
			Usage:      webgpu.TextureUsageRenderAttachment,
			Width:      64,
			Height:     64,
			AlphaMode:  webgpu.AlphaModeOpaque,
			ColorSpace: webgpu.SurfaceColorSpaceSRGB,
		}); err != nil {
			t.Fatalf("X11 sRGB configure failed: %v", err)
		}
		s := dev.handles[uint64(xSurf)].(*surfaceRes)
		prevBundle := s.activeBundle
		destroyBefore := fake.destroySwapchainCalls
		err = dev.ConfigureSurfaceColor(xSurf, webgpu.SurfaceConfiguration{
			Format:     webgpu.TextureFormatBGRA8Unorm,
			Usage:      webgpu.TextureUsageRenderAttachment,
			Width:      64,
			Height:     64,
			AlphaMode:  webgpu.AlphaModeOpaque,
			ColorSpace: webgpu.SurfaceColorSpaceDisplayP3,
		})
		if !errors.Is(err, webgpu.ErrSurfaceConfigRejected) || dev.Fault() != nil || s.activeBundle != prevBundle || fake.destroySwapchainCalls != destroyBefore {
			t.Fatalf("X11 P3 rejection violated zero-side-effect invariant: err=%v fault=%v sameBundle=%v destroys=%d/%d",
				err, dev.Fault(), s.activeBundle == prevBundle, fake.destroySwapchainCalls, destroyBefore)
		}
	})
}

func TestConfigureSurfaceColorThreeDefensesAndRollback(t *testing.T) {
	t.Run("hard_validation_and_defense1_pure_rejections", func(t *testing.T) {
		var nilDev *Device
		if err := nilDev.ConfigureSurfaceColor(1, webgpu.SurfaceConfiguration{}); err == nil {
			t.Fatal("nil device ConfigureSurfaceColor succeeded")
		}

		fake := newFakeWaylandP3Vulkan()
		dev, _, err := openFakeWSIDevice(t, fake, OpenOptions{}, false)
		if err != nil {
			t.Fatal(err)
		}
		defer dev.Close()
		surf, err := dev.CreateSurface(testWaylandTarget())
		if err != nil {
			t.Fatal(err)
		}
		defer dev.ReleaseSurface(surf)

		// Invalid handle -> failValidation.
		if err := dev.ConfigureSurfaceColor(99999, webgpu.SurfaceConfiguration{
			Format: webgpu.TextureFormatBGRA8Unorm, Usage: webgpu.TextureUsageRenderAttachment, Width: 32, Height: 32,
		}); err == nil || dev.Fault() == nil {
			t.Fatalf("invalid handle = (%v, fault=%v), want fault", err, dev.Fault())
		}
		resetDeviceHealthyForTest(dev)

		// Invalid alpha mode -> failValidation.
		if err := dev.ConfigureSurfaceColor(surf, webgpu.SurfaceConfiguration{
			Format: webgpu.TextureFormatBGRA8Unorm, Usage: webgpu.TextureUsageRenderAttachment, Width: 32, Height: 32, AlphaMode: webgpu.AlphaMode(99),
		}); err == nil || dev.Fault() == nil {
			t.Fatalf("invalid alpha = (%v, fault=%v), want fault", err, dev.Fault())
		}
		resetDeviceHealthyForTest(dev)

		// Seed an active sRGB swapchain.
		srgbCfg := webgpu.SurfaceConfiguration{
			Format:     webgpu.TextureFormatBGRA8Unorm,
			Usage:      webgpu.TextureUsageRenderAttachment,
			Width:      64,
			Height:     64,
			AlphaMode:  webgpu.AlphaModeOpaque,
			ColorSpace: webgpu.SurfaceColorSpaceSRGB,
		}
		if err := dev.ConfigureSurfaceColor(surf, srgbCfg); err != nil {
			t.Fatalf("seed sRGB failed: %v", err)
		}
		s := dev.handles[uint64(surf)].(*surfaceRes)
		prevBundle := s.activeBundle
		destroyBefore := fake.destroySwapchainCalls

		// Defense 1: invalid pairs and Stage-4D RGBA16Float/ExtendedLinearSRGB reject with zero side effects.
		for _, tc := range []struct {
			name string
			fmt  webgpu.TextureFormat
			cs   webgpu.SurfaceColorSpace
		}{
			{"bgra8_extended_linear", webgpu.TextureFormatBGRA8Unorm, webgpu.SurfaceColorSpaceExtendedLinearSRGB},
			{"rgba16f_srgb", webgpu.TextureFormatRGBA16Float, webgpu.SurfaceColorSpaceSRGB},
			{"rgba16f_p3", webgpu.TextureFormatRGBA16Float, webgpu.SurfaceColorSpaceDisplayP3},
			// Stage-4D RGBA16Float/ExtendedLinearSRGB is not supported in Stage 3C.
			{"rgba16f_extended_linear_unsupported", webgpu.TextureFormatRGBA16Float, webgpu.SurfaceColorSpaceExtendedLinearSRGB},
			{"r8_srgb", webgpu.TextureFormatR8Unorm, webgpu.SurfaceColorSpaceSRGB},
			{"unknown_cs", webgpu.TextureFormatBGRA8Unorm, webgpu.SurfaceColorSpace(77)},
		} {
			t.Run(tc.name, func(t *testing.T) {
				cfg := srgbCfg
				cfg.Format = tc.fmt
				cfg.ColorSpace = tc.cs
				err := dev.ConfigureSurfaceColor(surf, cfg)
				if !errors.Is(err, webgpu.ErrSurfaceConfigRejected) || errors.Is(err, webgpu.ErrSurfaceConfigRecoveryFailed) {
					t.Fatalf("%s err = %v, want ErrSurfaceConfigRejected", tc.name, err)
				}
				if dev.Fault() != nil || dev.DeviceLost() || s.activeBundle != prevBundle || fake.destroySwapchainCalls != destroyBefore {
					t.Fatalf("%s violated zero-side-effect invariant: fault=%v lost=%v sameBundle=%v destroys=%d/%d",
						tc.name, dev.Fault(), dev.DeviceLost(), s.activeBundle == prevBundle, fake.destroySwapchainCalls, destroyBefore)
				}
			})
		}

		// Closed device returns error without panic.
		dev.ReleaseSurface(surf)
		dev.Close()
		if err := dev.ConfigureSurfaceColor(surf, srgbCfg); err == nil {
			t.Fatal("closed device ConfigureSurfaceColor succeeded")
		}
	})

	t.Run("defense3_switch_fail_rollback_success_and_failure", func(t *testing.T) {
		fake := newFakeWaylandP3Vulkan()
		dev, _, err := openFakeWSIDevice(t, fake, OpenOptions{}, false)
		if err != nil {
			t.Fatal(err)
		}
		defer dev.Close()
		surf, err := dev.CreateSurface(testWaylandTarget())
		if err != nil {
			t.Fatal(err)
		}
		defer dev.ReleaseSurface(surf)

		srgbCfg := webgpu.SurfaceConfiguration{
			Format:     webgpu.TextureFormatBGRA8Unorm,
			Usage:      webgpu.TextureUsageRenderAttachment,
			Width:      64,
			Height:     48,
			AlphaMode:  webgpu.AlphaModeOpaque,
			ColorSpace: webgpu.SurfaceColorSpaceSRGB,
		}
		p3Cfg := srgbCfg
		p3Cfg.ColorSpace = webgpu.SurfaceColorSpaceDisplayP3
		p3Cfg.Width = 80
		p3Cfg.Height = 60

		if err := dev.ConfigureSurfaceColor(surf, srgbCfg); err != nil {
			t.Fatal(err)
		}
		s := dev.handles[uint64(surf)].(*surfaceRes)

		// 1. P3 creation fails once (OOM), rollback rebuilds sRGB cleanly -> ErrSurfaceConfigRejected, healthy device.
		calls := 0
		fake.createSwapchainHook = func() int32 {
			calls++
			if calls == 1 {
				return vkErrorOutOfDeviceMemory
			}
			return vkSuccess
		}
		err = dev.ConfigureSurfaceColor(surf, p3Cfg)
		fake.createSwapchainHook = nil
		if !errors.Is(err, webgpu.ErrSurfaceConfigRejected) || errors.Is(err, webgpu.ErrSurfaceConfigRecoveryFailed) {
			t.Fatalf("rollback-success err = %v, want ErrSurfaceConfigRejected", err)
		}
		if dev.Fault() != nil || dev.DeviceLost() || !s.configured || s.state != surfaceReady ||
			s.cfgWidth != 64 || s.cfgHeight != 48 || s.cfgColorSpace != webgpu.SurfaceColorSpaceSRGB ||
			s.activeBundle == nil || s.activeBundle.colorSpace != webgpu.SurfaceColorSpaceSRGB ||
			s.activeBundle.vkColorSpace != vkColorSpaceSRGBNonlinearKHR {
			t.Fatalf("rollback-success state mismatch: fault=%v lost=%v configured=%v state=%d cfg=(%dx%d,%v) bundle=%+v",
				dev.Fault(), dev.DeviceLost(), s.configured, s.state, s.cfgWidth, s.cfgHeight, s.cfgColorSpace, s.activeBundle)
		}

		// 2. Both P3 switch and sRGB rollback createSwapchain fail -> ErrSurfaceConfigRecoveryFailed, configured=true, healthy device.
		fake.createSwapchainHook = func() int32 { return vkErrorOutOfDeviceMemory }
		err = dev.ConfigureSurfaceColor(surf, p3Cfg)
		fake.createSwapchainHook = nil
		if !errors.Is(err, webgpu.ErrSurfaceConfigRecoveryFailed) || !errors.Is(err, webgpu.ErrSurfaceConfigRejected) {
			t.Fatalf("rollback-fail err = %v, want ErrSurfaceConfigRecoveryFailed", err)
		}
		if dev.Fault() != nil || dev.DeviceLost() || !s.configured || s.state != surfaceNeedRecreate ||
			s.cfgColorSpace != webgpu.SurfaceColorSpaceSRGB || s.activeBundle != nil {
			t.Fatalf("rollback-fail state mismatch: fault=%v lost=%v configured=%v state=%d cs=%v bundle=%v",
				dev.Fault(), dev.DeviceLost(), s.configured, s.state, s.cfgColorSpace, s.activeBundle)
		}

		// 3. Re-establish sRGB, then fail P3 switch and fail restore caps query -> ErrSurfaceConfigRecoveryFailed.
		if err := dev.ConfigureSurfaceColor(surf, srgbCfg); err != nil {
			t.Fatal(err)
		}
		fake.createSwapchainHook = func() int32 {
			fake.failSurfaceCaps = vkErrorSurfaceLostKHR
			return vkErrorOutOfDateKHR
		}
		err = dev.ConfigureSurfaceColor(surf, p3Cfg)
		fake.createSwapchainHook = nil
		fake.failSurfaceCaps = vkSuccess
		if !errors.Is(err, webgpu.ErrSurfaceConfigRecoveryFailed) || dev.Fault() != nil || !s.configured || s.state != surfaceLost {
			t.Fatalf("rollback-caps-surface-lost mismatch: err=%v fault=%v configured=%v state=%d",
				err, dev.Fault(), s.configured, s.state)
		}

		// 4. Re-establish sRGB, then fail P3 switch while restore sees minimized 0x0 extent -> ErrSurfaceConfigRecoveryFailed.
		s.state = surfaceUnconfigured
		if err := dev.ConfigureSurfaceColor(surf, srgbCfg); err != nil {
			t.Fatal(err)
		}
		fake.createSwapchainHook = func() int32 {
			fake.surfaceCaps.currentExtent = vkExtent2D{width: 0, height: 0}
			return vkErrorOutOfDateKHR
		}
		err = dev.ConfigureSurfaceColor(surf, p3Cfg)
		fake.createSwapchainHook = nil
		fake.surfaceCaps.currentExtent = vkExtent2D{width: vkExtentSpecialValue, height: vkExtentSpecialValue}
		if !errors.Is(err, webgpu.ErrSurfaceConfigRecoveryFailed) || dev.Fault() != nil || !s.configured || s.state != surfaceMinimized {
			t.Fatalf("rollback-minimized mismatch: err=%v fault=%v configured=%v state=%d",
				err, dev.Fault(), s.configured, s.state)
		}

		// 5. Initial (unconfigured) P3 createSwapchain failure rejects without poisoning device.
		dev.UnconfigureSurface(surf)
		fake.createSwapchainHook = func() int32 { return vkErrorOutOfDeviceMemory }
		err = dev.ConfigureSurfaceColor(surf, p3Cfg)
		fake.createSwapchainHook = nil
		if !errors.Is(err, webgpu.ErrSurfaceConfigRejected) || dev.Fault() != nil || s.configured || s.state != surfaceUnconfigured {
			t.Fatalf("initial-P3 fail mismatch: err=%v fault=%v configured=%v state=%d",
				err, dev.Fault(), s.configured, s.state)
		}
	})

	t.Run("device_lost_priority_beats_rollback", func(t *testing.T) {
		srgbCfg := webgpu.SurfaceConfiguration{
			Format:     webgpu.TextureFormatBGRA8Unorm,
			Usage:      webgpu.TextureUsageRenderAttachment,
			Width:      64,
			Height:     64,
			AlphaMode:  webgpu.AlphaModeOpaque,
			ColorSpace: webgpu.SurfaceColorSpaceSRGB,
		}
		p3Cfg := srgbCfg
		p3Cfg.ColorSpace = webgpu.SurfaceColorSpaceDisplayP3

		for _, mode := range []string{"switch_device_lost", "restore_caps_device_lost", "restore_swapchain_device_lost"} {
			t.Run(mode, func(t *testing.T) {
				fake := newFakeWaylandP3Vulkan()
				dev, _, err := openFakeWSIDevice(t, fake, OpenOptions{}, false)
				if err != nil {
					t.Fatal(err)
				}
				defer dev.Close()
				surf, err := dev.CreateSurface(testWaylandTarget())
				if err != nil {
					t.Fatal(err)
				}
				defer dev.ReleaseSurface(surf)
				if err := dev.ConfigureSurfaceColor(surf, srgbCfg); err != nil {
					t.Fatal(err)
				}
				scCallsBefore := len(fake.observedSwapchainInfos)
				callN := 0
				fake.createSwapchainHook = func() int32 {
					callN++
					switch mode {
					case "switch_device_lost":
						return vkErrorDeviceLost
					case "restore_caps_device_lost":
						fake.failSurfaceCaps = vkErrorDeviceLost
						return vkErrorOutOfDeviceMemory
					default: // restore_swapchain_device_lost
						if callN == 1 {
							return vkErrorOutOfDeviceMemory
						}
						return vkErrorDeviceLost
					}
				}
				err = dev.ConfigureSurfaceColor(surf, p3Cfg)
				fake.createSwapchainHook = nil
				fake.failSurfaceCaps = vkSuccess
				if err == nil || !dev.DeviceLost() || dev.Fault() == nil {
					t.Fatalf("%s did not latch DeviceLost: err=%v lost=%v fault=%v", mode, err, dev.DeviceLost(), dev.Fault())
				}
				if st, ok := webgpu.StageOf(err); !ok || st != webgpu.StageDeviceLost {
					t.Fatalf("%s stage=(%v,%v), want StageDeviceLost", mode, st, ok)
				}
				if mode == "switch_device_lost" && len(fake.observedSwapchainInfos) != scCallsBefore+1 {
					t.Fatalf("switch_device_lost unexpectedly attempted rollback swapchain: %d vs %d",
						len(fake.observedSwapchainInfos), scCallsBefore+1)
				}
			})
		}
	})

	t.Run("same_shape_format_revocation_degrades_to_surface_lost", func(t *testing.T) {
		cases := []struct {
			name         string
			colorSpace   webgpu.SurfaceColorSpace
			preState     surfaceState
			revokeFormat func(*fakeVulkanState)
		}{
			{
				name:       "display_p3_ready",
				colorSpace: webgpu.SurfaceColorSpaceDisplayP3,
				preState:   surfaceReady,
				revokeFormat: func(f *fakeVulkanState) {
					f.surfaceFormats = []vkSurfaceFormatKHR{
						{format: vkFormatB8G8R8A8Unorm, colorSpace: vkColorSpaceSRGBNonlinearKHR},
					}
				},
			},
			{
				name:       "srgb_ready",
				colorSpace: webgpu.SurfaceColorSpaceSRGB,
				preState:   surfaceReady,
				revokeFormat: func(f *fakeVulkanState) {
					f.surfaceFormats = []vkSurfaceFormatKHR{
						{format: vkFormatR8G8B8A8Unorm, colorSpace: vkColorSpaceSRGBNonlinearKHR},
					}
				},
			},
			{
				name:       "display_p3_need_recreate_without_bundle",
				colorSpace: webgpu.SurfaceColorSpaceDisplayP3,
				preState:   surfaceNeedRecreate,
				revokeFormat: func(f *fakeVulkanState) {
					f.surfaceFormats = []vkSurfaceFormatKHR{
						{format: vkFormatB8G8R8A8Unorm, colorSpace: vkColorSpaceSRGBNonlinearKHR},
					}
				},
			},
			{
				name:       "srgb_minimized_without_bundle",
				colorSpace: webgpu.SurfaceColorSpaceSRGB,
				preState:   surfaceMinimized,
				revokeFormat: func(f *fakeVulkanState) {
					f.surfaceFormats = []vkSurfaceFormatKHR{
						{format: vkFormatR8G8B8A8Unorm, colorSpace: vkColorSpaceSRGBNonlinearKHR},
					}
				},
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				fake := newFakeWaylandP3Vulkan()
				dev, _, err := openFakeWSIDevice(t, fake, OpenOptions{}, false)
				if err != nil {
					t.Fatal(err)
				}
				defer dev.Close()
				surf, err := dev.CreateSurface(testWaylandTarget())
				if err != nil {
					t.Fatal(err)
				}
				defer dev.ReleaseSurface(surf)

				cfg := webgpu.SurfaceConfiguration{
					Format:     webgpu.TextureFormatBGRA8Unorm,
					Usage:      webgpu.TextureUsageRenderAttachment,
					Width:      64,
					Height:     48,
					AlphaMode:  webgpu.AlphaModeOpaque,
					ColorSpace: tc.colorSpace,
				}
				switch tc.preState {
				case surfaceNeedRecreate:
					fake.surfaceCaps.currentExtent = vkExtent2D{width: 32, height: 32}
				case surfaceMinimized:
					fake.surfaceCaps.currentExtent = vkExtent2D{width: 0, height: 0}
				}
				if err := dev.ConfigureSurfaceColor(surf, cfg); err != nil {
					t.Fatalf("seed configure failed: %v", err)
				}
				s := dev.handles[uint64(surf)].(*surfaceRes)
				if s.state != tc.preState {
					t.Fatalf("pre-state = %d, want %d", s.state, tc.preState)
				}
				hadBundle := s.activeBundle != nil
				if (tc.preState == surfaceReady) != hadBundle {
					t.Fatalf("pre-state bundle mismatch: state=%d bundle=%v", s.state, s.activeBundle)
				}

				fake.surfaceCaps.currentExtent = vkExtent2D{width: vkExtentSpecialValue, height: vkExtentSpecialValue}
				tc.revokeFormat(fake)
				destroyBefore := fake.destroySwapchainCalls
				cfg.Width = 96
				cfg.Height = 72
				if err := dev.ConfigureSurfaceColor(surf, cfg); err != nil {
					t.Fatalf("same-shape revoked format err = %v, want nil", err)
				}
				if dev.Fault() != nil || dev.DeviceLost() || s.state != surfaceLost || s.activeBundle != nil {
					t.Fatalf("same-shape revoked format state mismatch: fault=%v lost=%v state=%d bundle=%v",
						dev.Fault(), dev.DeviceLost(), s.state, s.activeBundle)
				}
				if hadBundle && fake.destroySwapchainCalls != destroyBefore+1 {
					t.Fatalf("same-shape degradation did not retire active swapchain: destroys=%d, want %d",
						fake.destroySwapchainCalls, destroyBefore+1)
				}
			})
		}

		// Verify retire failure during same-shape degradation propagates unusable surface error.
		t.Run("retire_fault_propagates_surface_error", func(t *testing.T) {
			fake := newFakeWaylandP3Vulkan()
			dev, _, err := openFakeWSIDevice(t, fake, OpenOptions{}, false)
			if err != nil {
				t.Fatal(err)
			}
			defer dev.Close()
			surf, err := dev.CreateSurface(testWaylandTarget())
			if err != nil {
				t.Fatal(err)
			}
			defer dev.ReleaseSurface(surf)
			cfg := webgpu.SurfaceConfiguration{
				Format:     webgpu.TextureFormatBGRA8Unorm,
				Usage:      webgpu.TextureUsageRenderAttachment,
				Width:      64,
				Height:     48,
				AlphaMode:  webgpu.AlphaModeOpaque,
				ColorSpace: webgpu.SurfaceColorSpaceDisplayP3,
			}
			if err := dev.ConfigureSurfaceColor(surf, cfg); err != nil {
				t.Fatal(err)
			}
			s := dev.handles[uint64(surf)].(*surfaceRes)
			fake.surfaceFormats = []vkSurfaceFormatKHR{
				{format: vkFormatB8G8R8A8Unorm, colorSpace: vkColorSpaceSRGBNonlinearKHR},
			}
			fake.failQueueWaitIdle = vkErrorOutOfDeviceMemory
			err = dev.ConfigureSurfaceColor(surf, cfg)
			fake.failQueueWaitIdle = vkSuccess
			if err == nil || dev.Fault() == nil || dev.DeviceLost() {
				t.Fatalf("retire fault = (%v, fault=%v, lost=%v), want non-lost surface fault error", err, dev.Fault(), dev.DeviceLost())
			}
			if st, ok := webgpu.StageOf(err); !ok || st != webgpu.StageDevice {
				t.Fatalf("retire fault stage = (%v, %v), want StageDevice (err=%v)", st, ok, err)
			}
			if s.state != surfaceNeedRecreate || s.activeBundle != nil || !s.configured {
				t.Fatalf("retire fault state mismatch: state=%d bundle=%v configured=%v (want surfaceNeedRecreate, nil, true)",
					s.state, s.activeBundle, s.configured)
			}
		})

		// Non-DeviceLost retire fault on a regular (!sameShape) reconfigure must also clear
		// activeBundle and transition away from surfaceReady into surfaceNeedRecreate.
		t.Run("retire_fault_reconfigure_transitions_to_need_recreate", func(t *testing.T) {
			fake := newFakeWaylandP3Vulkan()
			dev, _, err := openFakeWSIDevice(t, fake, OpenOptions{}, false)
			if err != nil {
				t.Fatal(err)
			}
			defer dev.Close()
			surf, err := dev.CreateSurface(testWaylandTarget())
			if err != nil {
				t.Fatal(err)
			}
			defer dev.ReleaseSurface(surf)
			srgbCfg := webgpu.SurfaceConfiguration{
				Format:     webgpu.TextureFormatBGRA8Unorm,
				Usage:      webgpu.TextureUsageRenderAttachment,
				Width:      64,
				Height:     48,
				AlphaMode:  webgpu.AlphaModeOpaque,
				ColorSpace: webgpu.SurfaceColorSpaceSRGB,
			}
			p3Cfg := srgbCfg
			p3Cfg.ColorSpace = webgpu.SurfaceColorSpaceDisplayP3
			p3Cfg.Width = 80
			p3Cfg.Height = 60

			if err := dev.ConfigureSurfaceColor(surf, srgbCfg); err != nil {
				t.Fatal(err)
			}
			s := dev.handles[uint64(surf)].(*surfaceRes)
			if s.state != surfaceReady || s.activeBundle == nil {
				t.Fatalf("seed state mismatch: state=%d bundle=%v", s.state, s.activeBundle)
			}
			fake.failQueueWaitIdle = vkErrorOutOfDeviceMemory
			err = dev.ConfigureSurfaceColor(surf, p3Cfg)
			fake.failQueueWaitIdle = vkSuccess
			if err == nil || dev.Fault() == nil || dev.DeviceLost() {
				t.Fatalf("reconfigure retire fault = (%v, fault=%v, lost=%v), want non-lost surface fault error",
					err, dev.Fault(), dev.DeviceLost())
			}
			if st, ok := webgpu.StageOf(err); !ok || st != webgpu.StageDevice {
				t.Fatalf("reconfigure retire fault stage = (%v, %v), want StageDevice (err=%v)", st, ok, err)
			}
			if s.state != surfaceNeedRecreate || s.activeBundle != nil || !s.configured ||
				s.cfgColorSpace != webgpu.SurfaceColorSpaceSRGB || s.cfgWidth != 64 || s.cfgHeight != 48 {
				t.Fatalf("reconfigure retire fault state mismatch: state=%d bundle=%v configured=%v cfg=(%dx%d,%v)",
					s.state, s.activeBundle, s.configured, s.cfgWidth, s.cfgHeight, s.cfgColorSpace)
			}
		})
	})

	t.Run("caps_query_surface_lost_and_faults", func(t *testing.T) {
		srgbCfg := webgpu.SurfaceConfiguration{
			Format:     webgpu.TextureFormatBGRA8Unorm,
			Usage:      webgpu.TextureUsageRenderAttachment,
			Width:      64,
			Height:     48,
			AlphaMode:  webgpu.AlphaModeOpaque,
			ColorSpace: webgpu.SurfaceColorSpaceSRGB,
		}
		p3Cfg := srgbCfg
		p3Cfg.ColorSpace = webgpu.SurfaceColorSpaceDisplayP3
		p3Cfg.Width = 80
		p3Cfg.Height = 60

		cases := []struct {
			name              string
			seedSRGB          bool
			reqCfg            webgpu.SurfaceConfiguration
			failCaps          int32
			failQueueWaitIdle int32
			wantErrIs         error
			wantStage         webgpu.Stage
			wantDeviceLost    bool
			wantFault         bool
			wantState         surfaceState
			wantBundleNil     bool
			wantExtraDestroys int
			wantKeptSRGB      bool
		}{
			{
				name:              "initial_surface_lost_returns_nil",
				seedSRGB:          false,
				reqCfg:            srgbCfg,
				failCaps:          vkErrorSurfaceLostKHR,
				wantState:         surfaceLost,
				wantBundleNil:     true,
				wantExtraDestroys: 0,
			},
			{
				name:              "configured_same_color_surface_lost_retires_and_returns_nil",
				seedSRGB:          true,
				reqCfg:            webgpu.SurfaceConfiguration{Format: webgpu.TextureFormatBGRA8Unorm, Usage: webgpu.TextureUsageRenderAttachment, Width: 96, Height: 72, AlphaMode: webgpu.AlphaModeOpaque, ColorSpace: webgpu.SurfaceColorSpaceSRGB},
				failCaps:          vkErrorSurfaceLostKHR,
				wantState:         surfaceLost,
				wantBundleNil:     true,
				wantExtraDestroys: 1,
				wantKeptSRGB:      true,
			},
			{
				name:              "switching_surface_lost_retires_and_returns_recovery_failed",
				seedSRGB:          true,
				reqCfg:            p3Cfg,
				failCaps:          vkErrorSurfaceLostKHR,
				wantErrIs:         webgpu.ErrSurfaceConfigRecoveryFailed,
				wantState:         surfaceLost,
				wantBundleNil:     true,
				wantExtraDestroys: 1,
				wantKeptSRGB:      true,
			},
			{
				name:              "surface_lost_retire_device_lost_preserves_need_recreate",
				seedSRGB:          true,
				reqCfg:            p3Cfg,
				failCaps:          vkErrorSurfaceLostKHR,
				failQueueWaitIdle: vkErrorDeviceLost,
				wantStage:         webgpu.StageDeviceLost,
				wantDeviceLost:    true,
				wantFault:         true,
				wantState:         surfaceNeedRecreate,
				wantBundleNil:     true,
				wantExtraDestroys: 1,
				wantKeptSRGB:      true,
			},
			{
				name:              "surface_lost_retire_oom_fault_propagates_without_destroying_swapchain",
				seedSRGB:          true,
				reqCfg:            p3Cfg,
				failCaps:          vkErrorSurfaceLostKHR,
				failQueueWaitIdle: vkErrorOutOfDeviceMemory,
				wantStage:         webgpu.StageDevice,
				wantDeviceLost:    false,
				wantFault:         true,
				wantState:         surfaceNeedRecreate,
				wantBundleNil:     true,
				wantExtraDestroys: 0,
				wantKeptSRGB:      true,
			},
			{
				name:              "non_surface_lost_caps_error_records_fault",
				seedSRGB:          true,
				reqCfg:            p3Cfg,
				failCaps:          vkErrorOutOfDeviceMemory,
				wantStage:         webgpu.StageDevice,
				wantFault:         true,
				wantState:         surfaceReady,
				wantBundleNil:     false,
				wantExtraDestroys: 0,
				wantKeptSRGB:      true,
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				fake := newFakeWaylandP3Vulkan()
				dev, _, err := openFakeWSIDevice(t, fake, OpenOptions{}, false)
				if err != nil {
					t.Fatal(err)
				}
				defer dev.Close()
				surf, err := dev.CreateSurface(testWaylandTarget())
				if err != nil {
					t.Fatal(err)
				}
				defer dev.ReleaseSurface(surf)
				s := dev.handles[uint64(surf)].(*surfaceRes)

				var seedSnap surfaceConfigSnapshot
				if tc.seedSRGB {
					if err := dev.ConfigureSurfaceColor(surf, srgbCfg); err != nil {
						t.Fatalf("seed sRGB failed: %v", err)
					}
					if s.state != surfaceReady || s.activeBundle == nil {
						t.Fatalf("seed state mismatch: state=%d bundle=%v", s.state, s.activeBundle)
					}
					seedSnap = s.configSnapshot()
				}

				destroyBefore := fake.destroySwapchainCalls
				fake.failSurfaceCaps = tc.failCaps
				fake.failQueueWaitIdle = tc.failQueueWaitIdle
				err = dev.ConfigureSurfaceColor(surf, tc.reqCfg)
				fake.failSurfaceCaps = vkSuccess
				fake.failQueueWaitIdle = vkSuccess

				switch {
				case tc.wantErrIs != nil:
					if !errors.Is(err, tc.wantErrIs) {
						t.Fatalf("err = %v, want errors.Is(_, %v)", err, tc.wantErrIs)
					}
				case tc.wantStage != webgpu.StageUnknown:
					if err == nil {
						t.Fatalf("err = nil, want stage %v", tc.wantStage)
					}
					if st, ok := webgpu.StageOf(err); !ok || st != tc.wantStage {
						t.Fatalf("stage = (%v, %v), want %v (err=%v)", st, ok, tc.wantStage, err)
					}
				default:
					if err != nil {
						t.Fatalf("err = %v, want nil", err)
					}
				}

				if (dev.Fault() != nil) != tc.wantFault || dev.DeviceLost() != tc.wantDeviceLost {
					t.Fatalf("device health = (fault=%v, lost=%v), want (fault=%v, lost=%v)",
						dev.Fault(), dev.DeviceLost(), tc.wantFault, tc.wantDeviceLost)
				}
				if s.configured != tc.seedSRGB || s.state != tc.wantState || (s.activeBundle == nil) != tc.wantBundleNil {
					t.Fatalf("surface state = (configured=%v, state=%d, bundleNil=%v), want (configured=%v, state=%d, bundleNil=%v)",
						s.configured, s.state, s.activeBundle == nil, tc.seedSRGB, tc.wantState, tc.wantBundleNil)
				}
				if fake.destroySwapchainCalls != destroyBefore+tc.wantExtraDestroys {
					t.Fatalf("destroySwapchainCalls = %d, want %d",
						fake.destroySwapchainCalls, destroyBefore+tc.wantExtraDestroys)
				}
				if tc.wantKeptSRGB {
					if !s.configured || s.configSnapshot() != seedSnap {
						t.Fatalf("prior sRGB config lost: configured=%v got=%+v want=%+v",
							s.configured, s.configSnapshot(), seedSnap)
					}
				}
			})
		}
	})

	t.Run("initial_display_p3_transient_surface_errors_match_srgb", func(t *testing.T) {
		p3Cfg := webgpu.SurfaceConfiguration{
			Format:     webgpu.TextureFormatBGRA8Unorm,
			Usage:      webgpu.TextureUsageRenderAttachment,
			Width:      64,
			Height:     48,
			AlphaMode:  webgpu.AlphaModeOpaque,
			ColorSpace: webgpu.SurfaceColorSpaceDisplayP3,
		}

		cases := []struct {
			name           string
			createRes      int32
			wantRejected   bool
			wantConfigured bool
			wantState      surfaceState
		}{
			{
				name:           "surface_lost_returns_nil",
				createRes:      vkErrorSurfaceLostKHR,
				wantRejected:   false,
				wantConfigured: true,
				wantState:      surfaceLost,
			},
			{
				name:           "out_of_date_returns_nil_and_recovers",
				createRes:      vkErrorOutOfDateKHR,
				wantRejected:   false,
				wantConfigured: true,
				wantState:      surfaceNeedRecreate,
			},
			{
				name:           "other_error_rejects_and_unconfigures",
				createRes:      vkErrorOutOfDeviceMemory,
				wantRejected:   true,
				wantConfigured: false,
				wantState:      surfaceUnconfigured,
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				fake := newFakeWaylandP3Vulkan()
				dev, _, err := openFakeWSIDevice(t, fake, OpenOptions{}, false)
				if err != nil {
					t.Fatal(err)
				}
				defer dev.Close()
				surf, err := dev.CreateSurface(testWaylandTarget())
				if err != nil {
					t.Fatal(err)
				}
				defer dev.ReleaseSurface(surf)
				s := dev.handles[uint64(surf)].(*surfaceRes)

				fake.createSwapchainHook = func() int32 { return tc.createRes }
				err = dev.ConfigureSurfaceColor(surf, p3Cfg)
				fake.createSwapchainHook = nil

				if tc.wantRejected {
					if !errors.Is(err, webgpu.ErrSurfaceConfigRejected) || errors.Is(err, webgpu.ErrSurfaceConfigRecoveryFailed) {
						t.Fatalf("err = %v, want ErrSurfaceConfigRejected", err)
					}
				} else if err != nil {
					t.Fatalf("err = %v, want nil", err)
				}
				if dev.Fault() != nil || dev.DeviceLost() || s.configured != tc.wantConfigured || s.state != tc.wantState || s.activeBundle != nil {
					t.Fatalf("state mismatch: fault=%v lost=%v configured=%v state=%d bundle=%v",
						dev.Fault(), dev.DeviceLost(), s.configured, s.state, s.activeBundle)
				}

				if tc.createRes == vkErrorOutOfDateKHR {
					tex, st := dev.CurrentTexture(surf)
					if tex == 0 || st != webgpu.SurfaceStatusOptimal || s.activeBundle == nil ||
						s.activeBundle.colorSpace != webgpu.SurfaceColorSpaceDisplayP3 {
						t.Fatalf("post-OUT_OF_DATE recovery failed: tex=%d st=%d bundle=%+v", tex, st, s.activeBundle)
					}
					dev.ReleaseTexture(tex)
				}
			})
		}
	})

	t.Run("rollback_short_circuits_on_surface_lost_without_caps_requery", func(t *testing.T) {
		fake := newFakeWaylandP3Vulkan()
		dev, _, err := openFakeWSIDevice(t, fake, OpenOptions{}, false)
		if err != nil {
			t.Fatal(err)
		}
		defer dev.Close()
		surf, err := dev.CreateSurface(testWaylandTarget())
		if err != nil {
			t.Fatal(err)
		}
		defer dev.ReleaseSurface(surf)

		srgbCfg := webgpu.SurfaceConfiguration{
			Format:     webgpu.TextureFormatBGRA8Unorm,
			Usage:      webgpu.TextureUsageRenderAttachment,
			Width:      64,
			Height:     48,
			AlphaMode:  webgpu.AlphaModeOpaque,
			ColorSpace: webgpu.SurfaceColorSpaceSRGB,
		}
		p3Cfg := srgbCfg
		p3Cfg.ColorSpace = webgpu.SurfaceColorSpaceDisplayP3
		p3Cfg.Width = 80
		p3Cfg.Height = 60

		if err := dev.ConfigureSurfaceColor(surf, srgbCfg); err != nil {
			t.Fatal(err)
		}
		s := dev.handles[uint64(surf)].(*surfaceRes)
		capsBefore := fake.surfaceCapsCalls
		scBefore := len(fake.observedSwapchainInfos)

		fake.createSwapchainHook = func() int32 { return vkErrorSurfaceLostKHR }
		err = dev.ConfigureSurfaceColor(surf, p3Cfg)
		fake.createSwapchainHook = nil

		if !errors.Is(err, webgpu.ErrSurfaceConfigRecoveryFailed) || !errors.Is(err, webgpu.ErrSurfaceConfigRejected) {
			t.Fatalf("err = %v, want ErrSurfaceConfigRecoveryFailed", err)
		}
		if dev.Fault() != nil || dev.DeviceLost() || !s.configured || s.state != surfaceLost ||
			s.cfgWidth != 64 || s.cfgHeight != 48 || s.cfgColorSpace != webgpu.SurfaceColorSpaceSRGB || s.activeBundle != nil {
			t.Fatalf("rollback short-circuit state mismatch: fault=%v lost=%v configured=%v state=%d cfg=(%dx%d,%v) bundle=%v",
				dev.Fault(), dev.DeviceLost(), s.configured, s.state, s.cfgWidth, s.cfgHeight, s.cfgColorSpace, s.activeBundle)
		}
		if fake.surfaceCapsCalls != capsBefore+1 {
			t.Fatalf("rollback unexpectedly requeried caps on SURFACE_LOST: calls=%d, want %d",
				fake.surfaceCapsCalls, capsBefore+1)
		}
		if len(fake.observedSwapchainInfos) != scBefore+1 {
			t.Fatalf("rollback unexpectedly attempted swapchain rebuild on SURFACE_LOST: infos=%d, want %d",
				len(fake.observedSwapchainInfos), scBefore+1)
		}
	})

	t.Run("async_device_lost_priority_and_bundle_cleanup", func(t *testing.T) {
		srgbCfg := webgpu.SurfaceConfiguration{
			Format:     webgpu.TextureFormatBGRA8Unorm,
			Usage:      webgpu.TextureUsageRenderAttachment,
			Width:      64,
			Height:     48,
			AlphaMode:  webgpu.AlphaModeOpaque,
			ColorSpace: webgpu.SurfaceColorSpaceSRGB,
		}
		p3Cfg := srgbCfg
		p3Cfg.ColorSpace = webgpu.SurfaceColorSpaceDisplayP3
		p3Cfg.Width = 80
		p3Cfg.Height = 60

		cases := []struct {
			name               string
			injectPoint        string
			priorFault         bool
			reqCfg             webgpu.SurfaceConfiguration
			wantExtraDestroys  int
			wantExtraSCCreates int
		}{
			{
				name:               "caps_query_during_format_reject",
				injectPoint:        "caps",
				reqCfg:             webgpu.SurfaceConfiguration{Format: webgpu.TextureFormatRGBA8Unorm, Usage: webgpu.TextureUsageRenderAttachment, Width: 64, Height: 48, AlphaMode: webgpu.AlphaModeOpaque, ColorSpace: webgpu.SurfaceColorSpaceDisplayP3},
				wantExtraDestroys:  1, // active sRGB bundle retired at exit
				wantExtraSCCreates: 0,
			},
			{
				name:               "caps_query_after_prior_fault",
				injectPoint:        "caps",
				priorFault:         true,
				reqCfg:             p3Cfg,
				wantExtraDestroys:  1, // active sRGB bundle retired before create
				wantExtraSCCreates: 0,
			},
			{
				name:               "prior_fault_then_lost_before_call",
				injectPoint:        "before_call",
				priorFault:         true,
				reqCfg:             p3Cfg,
				wantExtraDestroys:  0, // rejected at entry without mutating surface
				wantExtraSCCreates: 0,
			},
			{
				name:               "switch_swapchain_create_success",
				injectPoint:        "switch_create_ok",
				reqCfg:             p3Cfg,
				wantExtraDestroys:  2, // old sRGB bundle + newly created P3 bundle
				wantExtraSCCreates: 1,
			},
			{
				name:               "switch_swapchain_create_success_after_prior_fault",
				injectPoint:        "switch_create_ok",
				priorFault:         true,
				reqCfg:             p3Cfg,
				wantExtraDestroys:  2,
				wantExtraSCCreates: 1,
			},
			{
				name:               "rollback_swapchain_create_success",
				injectPoint:        "rollback_create_ok",
				reqCfg:             p3Cfg,
				wantExtraDestroys:  2, // old sRGB bundle + newly created rollback bundle
				wantExtraSCCreates: 2,
			},
			{
				name:               "rollback_swapchain_create_success_after_prior_fault",
				injectPoint:        "rollback_create_ok",
				priorFault:         true,
				reqCfg:             p3Cfg,
				wantExtraDestroys:  2,
				wantExtraSCCreates: 2,
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				fake := newFakeWaylandP3Vulkan()
				if tc.injectPoint == "caps" && !tc.priorFault {
					// Make (RGBA8, DisplayP3) unsupported so Defense 2 would return ErrSurfaceConfigRejected.
					fake.surfaceFormats = []vkSurfaceFormatKHR{
						{format: vkFormatB8G8R8A8Unorm, colorSpace: vkColorSpaceSRGBNonlinearKHR},
						{format: vkFormatB8G8R8A8Unorm, colorSpace: vkColorSpaceDisplayP3NonlinearEXT},
					}
				}
				dev, _, err := openFakeWSIDevice(t, fake, OpenOptions{}, false)
				if err != nil {
					t.Fatal(err)
				}
				defer dev.Close()
				surf, err := dev.CreateSurface(testWaylandTarget())
				if err != nil {
					t.Fatal(err)
				}
				defer dev.ReleaseSurface(surf)
				if err := dev.ConfigureSurfaceColor(surf, srgbCfg); err != nil {
					t.Fatal(err)
				}
				s := dev.handles[uint64(surf)].(*surfaceRes)

				injectLost := func() {
					if tc.priorFault {
						dev.recordFault(errors.New("prior non-lost fault"))
					}
					dev.recordDeviceLost(errors.New("async timeline device lost"))
				}

				destroyBefore := fake.destroySwapchainCalls
				scBefore := len(fake.observedSwapchainInfos)

				switch tc.injectPoint {
				case "before_call":
					injectLost()
				case "caps":
					fake.surfaceCapsHook = func() int32 {
						injectLost()
						return vkSuccess
					}
				case "switch_create_ok":
					fake.createSwapchainHook = func() int32 {
						injectLost()
						return vkSuccess
					}
				case "rollback_create_ok":
					calls := 0
					fake.createSwapchainHook = func() int32 {
						calls++
						if calls == 1 {
							return vkErrorOutOfDeviceMemory
						}
						injectLost()
						return vkSuccess
					}
				}

				err = dev.ConfigureSurfaceColor(surf, tc.reqCfg)
				fake.surfaceCapsHook = nil
				fake.createSwapchainHook = nil

				if err == nil || !dev.DeviceLost() {
					t.Fatalf("async lost not latched: err=%v lost=%v", err, dev.DeviceLost())
				}
				if st, ok := webgpu.StageOf(err); !ok || st != webgpu.StageDeviceLost {
					t.Fatalf("stage = (%v, %v), want StageDeviceLost (err=%v)", st, ok, err)
				}
				if errors.Is(err, webgpu.ErrSurfaceConfigRejected) {
					t.Fatalf("async DeviceLost masked by ErrSurfaceConfigRejected: %v", err)
				}
				if tc.injectPoint != "before_call" {
					if s.state == surfaceReady || s.state != surfaceNeedRecreate || s.activeBundle != nil {
						t.Fatalf("post-async-lost surface leaked ready/bundle state: state=%d bundle=%v", s.state, s.activeBundle)
					}
				}
				if fake.destroySwapchainCalls != destroyBefore+tc.wantExtraDestroys {
					t.Fatalf("destroySwapchainCalls = %d, want %d", fake.destroySwapchainCalls, destroyBefore+tc.wantExtraDestroys)
				}
				if len(fake.observedSwapchainInfos) != scBefore+tc.wantExtraSCCreates {
					t.Fatalf("observedSwapchainInfos = %d, want %d", len(fake.observedSwapchainInfos), scBefore+tc.wantExtraSCCreates)
				}
			})
		}
	})
}

func TestTryRecoverSurfacePreservesDisplayP3(t *testing.T) {
	fake := newFakeWaylandP3Vulkan()
	dev, _, err := openFakeWSIDevice(t, fake, OpenOptions{}, false)
	if err != nil {
		t.Fatal(err)
	}
	defer dev.Close()
	surf, err := dev.CreateSurface(testWaylandTarget())
	if err != nil {
		t.Fatal(err)
	}
	defer dev.ReleaseSurface(surf)

	p3Cfg := webgpu.SurfaceConfiguration{
		Format:     webgpu.TextureFormatBGRA8Unorm,
		Usage:      webgpu.TextureUsageRenderAttachment,
		Width:      64,
		Height:     48,
		AlphaMode:  webgpu.AlphaModeOpaque,
		ColorSpace: webgpu.SurfaceColorSpaceDisplayP3,
	}
	if err := dev.ConfigureSurfaceColor(surf, p3Cfg); err != nil {
		t.Fatal(err)
	}
	tex, st := dev.CurrentTexture(surf)
	if tex == 0 || st != webgpu.SurfaceStatusOptimal {
		t.Fatalf("initial P3 CurrentTexture = (%d, %d)", tex, st)
	}
	cmd := recordMinimalDrawCmd(t, dev, tex, p3Cfg.Format)
	dev.Submit(cmd)
	dev.ReleaseCommandBuffer(cmd)
	fake.failQueuePresent = vkErrorOutOfDateKHR
	if pst := dev.Present(surf); pst != webgpu.SurfaceStatusOutdated {
		t.Fatalf("Present OUT_OF_DATE = %d, want Outdated", pst)
	}
	dev.ReleaseTexture(tex)
	fake.failQueuePresent = vkSuccess

	// Next CurrentTexture recovers swapchain and MUST preserve Display P3.
	scBefore := len(fake.observedSwapchainInfos)
	tex2, st2 := dev.CurrentTexture(surf)
	if tex2 == 0 || st2 != webgpu.SurfaceStatusOptimal {
		t.Fatalf("recovered CurrentTexture = (%d, %d)", tex2, st2)
	}
	s := dev.handles[uint64(surf)].(*surfaceRes)
	if len(fake.observedSwapchainInfos) != scBefore+1 ||
		fake.observedSwapchainInfos[scBefore].imageColorSpace != vkColorSpaceDisplayP3NonlinearEXT ||
		s.activeBundle.colorSpace != webgpu.SurfaceColorSpaceDisplayP3 ||
		s.activeBundle.vkColorSpace != vkColorSpaceDisplayP3NonlinearEXT {
		t.Fatalf("tryRecoverSurfaceLocked lost Display P3: bundle=%+v infos=%+v", s.activeBundle, fake.observedSwapchainInfos)
	}
	dev.ReleaseTexture(tex2)

	// If P3 disappears from surface formats on subsequent recovery, mark surfaceLost without faulting device.
	fake.surfaceFormats = []vkSurfaceFormatKHR{
		{format: vkFormatB8G8R8A8Unorm, colorSpace: vkColorSpaceSRGBNonlinearKHR},
	}
	s.state = surfaceNeedRecreate
	tex3, st3 := dev.CurrentTexture(surf)
	if tex3 != 0 || st3 != webgpu.SurfaceStatusLost || s.state != surfaceLost || dev.Fault() != nil {
		t.Fatalf("P3 withdrawal on recovery = (tex=%d st=%d state=%d fault=%v), want Lost without fault",
			tex3, st3, s.state, dev.Fault())
	}
}

func TestSurfaceCapabilitiesExtendedLinearSRGBMatrix(t *testing.T) {
	t.Run("format_and_colorspace_filtering_matrix", func(t *testing.T) {
		cases := []struct {
			name        string
			raw         []vkSurfaceFormatKHR
			wantFormats []webgpu.TextureFormat
			wantCS      []webgpu.SurfaceColorSpace
		}{
			{
				name: "eight_bit_srgb_p3_and_hdr16f",
				raw: []vkSurfaceFormatKHR{
					{format: vkFormatB8G8R8A8Unorm, colorSpace: vkColorSpaceSRGBNonlinearKHR},
					{format: vkFormatR8G8B8A8Unorm, colorSpace: vkColorSpaceSRGBNonlinearKHR},
					{format: vkFormatB8G8R8A8Unorm, colorSpace: vkColorSpaceDisplayP3NonlinearEXT},
					{format: vkFormatR8G8B8A8Unorm, colorSpace: vkColorSpaceDisplayP3NonlinearEXT},
					{format: vkFormatR16G16B16A16Sfloat, colorSpace: vkColorSpaceExtendedSRGBLinearEXT},
				},
				wantFormats: []webgpu.TextureFormat{
					webgpu.TextureFormatBGRA8Unorm,
					webgpu.TextureFormatRGBA8Unorm,
					webgpu.TextureFormatRGBA16Float,
				},
				wantCS: []webgpu.SurfaceColorSpace{
					webgpu.SurfaceColorSpaceSRGB,
					webgpu.SurfaceColorSpaceDisplayP3,
					webgpu.SurfaceColorSpaceExtendedLinearSRGB,
				},
			},
			{
				name: "srgb_only_without_p3_plus_hdr16f",
				raw: []vkSurfaceFormatKHR{
					{format: vkFormatB8G8R8A8Unorm, colorSpace: vkColorSpaceSRGBNonlinearKHR},
					{format: vkFormatR16G16B16A16Sfloat, colorSpace: vkColorSpaceExtendedSRGBLinearEXT},
				},
				wantFormats: []webgpu.TextureFormat{
					webgpu.TextureFormatBGRA8Unorm,
					webgpu.TextureFormatRGBA16Float,
				},
				wantCS: []webgpu.SurfaceColorSpace{
					webgpu.SurfaceColorSpaceSRGB,
					webgpu.SurfaceColorSpaceExtendedLinearSRGB,
				},
			},
			{
				name: "asymmetric_eight_bit_with_hdr16f",
				raw: []vkSurfaceFormatKHR{
					{format: vkFormatB8G8R8A8Unorm, colorSpace: vkColorSpaceSRGBNonlinearKHR},
					{format: vkFormatR8G8B8A8Unorm, colorSpace: vkColorSpaceSRGBNonlinearKHR},
					{format: vkFormatB8G8R8A8Unorm, colorSpace: vkColorSpaceDisplayP3NonlinearEXT},
					{format: vkFormatR16G16B16A16Sfloat, colorSpace: vkColorSpaceExtendedSRGBLinearEXT},
				},
				wantFormats: []webgpu.TextureFormat{
					webgpu.TextureFormatBGRA8Unorm,
					webgpu.TextureFormatRGBA16Float,
				},
				wantCS: []webgpu.SurfaceColorSpace{
					webgpu.SurfaceColorSpaceSRGB,
					webgpu.SurfaceColorSpaceDisplayP3,
					webgpu.SurfaceColorSpaceExtendedLinearSRGB,
				},
			},
			{
				name: "hdr16f_only_without_srgb_fail_closed",
				raw: []vkSurfaceFormatKHR{
					{format: vkFormatR16G16B16A16Sfloat, colorSpace: vkColorSpaceExtendedSRGBLinearEXT},
				},
				wantFormats: nil,
				wantCS:      nil,
			},
			{
				name: "hdr16f_and_p3_without_srgb_fail_closed",
				raw: []vkSurfaceFormatKHR{
					{format: vkFormatB8G8R8A8Unorm, colorSpace: vkColorSpaceDisplayP3NonlinearEXT},
					{format: vkFormatR16G16B16A16Sfloat, colorSpace: vkColorSpaceExtendedSRGBLinearEXT},
				},
				wantFormats: nil,
				wantCS:      nil,
			},
			{
				name: "cross_family_noise_filtered",
				raw: []vkSurfaceFormatKHR{
					{format: vkFormatB8G8R8A8Unorm, colorSpace: vkColorSpaceSRGBNonlinearKHR},
					{format: vkFormatB8G8R8A8Unorm, colorSpace: vkColorSpaceExtendedSRGBLinearEXT},
					{format: vkFormatR8G8B8A8Unorm, colorSpace: vkColorSpaceExtendedSRGBLinearEXT},
					{format: vkFormatUndefined, colorSpace: vkColorSpaceExtendedSRGBLinearEXT},
					{format: vkFormatR16G16B16A16Sfloat, colorSpace: vkColorSpaceSRGBNonlinearKHR},
					{format: vkFormatR16G16B16A16Sfloat, colorSpace: vkColorSpaceDisplayP3NonlinearEXT},
					{format: vkFormatR16G16B16A16Sfloat, colorSpace: vkColorSpacePassThroughEXT},
					{format: vkFormatB8G8R8A8Unorm, colorSpace: vkColorSpaceDisplayP3LinearEXT},
				},
				wantFormats: []webgpu.TextureFormat{webgpu.TextureFormatBGRA8Unorm},
				wantCS:      []webgpu.SurfaceColorSpace{webgpu.SurfaceColorSpaceSRGB},
			},
			{
				name: "duplicate_hdr16f_entries_deduplicated",
				raw: []vkSurfaceFormatKHR{
					{format: vkFormatB8G8R8A8Unorm, colorSpace: vkColorSpaceSRGBNonlinearKHR},
					{format: vkFormatR16G16B16A16Sfloat, colorSpace: vkColorSpaceExtendedSRGBLinearEXT},
					{format: vkFormatR16G16B16A16Sfloat, colorSpace: vkColorSpaceExtendedSRGBLinearEXT},
				},
				wantFormats: []webgpu.TextureFormat{
					webgpu.TextureFormatBGRA8Unorm,
					webgpu.TextureFormatRGBA16Float,
				},
				wantCS: []webgpu.SurfaceColorSpace{
					webgpu.SurfaceColorSpaceSRGB,
					webgpu.SurfaceColorSpaceExtendedLinearSRGB,
				},
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				fake := newFakeWaylandHDRVulkan()
				fake.surfaceFormats = tc.raw
				dev, _, err := openFakeWSIDevice(t, fake, OpenOptions{}, false)
				if err != nil {
					t.Fatal(err)
				}
				defer dev.Close()
				surf, err := dev.CreateSurface(testWaylandTarget())
				if err != nil {
					t.Fatal(err)
				}
				defer dev.ReleaseSurface(surf)
				caps := dev.SurfaceCapabilities(surf)
				if !slices.Equal(caps.Formats, tc.wantFormats) || !slices.Equal(caps.ColorSpaces, tc.wantCS) {
					t.Fatalf("caps = (formats=%v cs=%v), want (%v, %v)",
						caps.Formats, caps.ColorSpaces, tc.wantFormats, tc.wantCS)
				}
			})
		}
	})

	t.Run("device_and_surface_gates_block_hdr16f", func(t *testing.T) {
		cases := []struct {
			name   string
			build  func() *fakeVulkanState
			target platform.SurfaceTarget
		}{
			{
				name: "x11_surface_on_dual_wsi_hdr_device",
				build: func() *fakeVulkanState {
					fake := newFakeWaylandHDRVulkan()
					fake.instanceExts = append(fake.instanceExts, vkKhrXlibSurfaceName)
					return fake
				},
				target: testXlibTarget(),
			},
			{
				name: "missing_colorspace_extension",
				build: func() *fakeVulkanState {
					fake := newFakeWaylandWSIVulkan()
					fake.formatFeaturesHook = func(format uint32) uint32 {
						if format == vkFormatR16G16B16A16Sfloat {
							return rgba16FloatRequiredFeatures
						}
						return vkFormatFeatureSampledImageBit
					}
					fake.surfaceFormats = []vkSurfaceFormatKHR{
						{format: vkFormatB8G8R8A8Unorm, colorSpace: vkColorSpaceSRGBNonlinearKHR},
						{format: vkFormatR16G16B16A16Sfloat, colorSpace: vkColorSpaceExtendedSRGBLinearEXT},
					}
					return fake
				},
				target: testWaylandTarget(),
			},
			{
				name: "missing_offscreen_rgba16float",
				build: func() *fakeVulkanState {
					fake := newFakeWaylandP3Vulkan()
					fake.surfaceFormats = append(fake.surfaceFormats, vkSurfaceFormatKHR{
						format:     vkFormatR16G16B16A16Sfloat,
						colorSpace: vkColorSpaceExtendedSRGBLinearEXT,
					})
					return fake
				},
				target: testWaylandTarget(),
			},
			{
				name: "missing_present_16f_render_pass_template",
				build: func() *fakeVulkanState {
					fake := newFakeWaylandHDRVulkan()
					fake.createRenderPassHook = func(format, finalLayout uint32) int32 {
						if format == vkFormatR16G16B16A16Sfloat && finalLayout == vkImageLayoutPresentSrcKHR {
							return vkErrorFormatNotSupported
						}
						return vkSuccess
					}
					return fake
				},
				target: testWaylandTarget(),
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				fake := tc.build()
				dev, _, err := openFakeWSIDevice(t, fake, OpenOptions{}, false)
				if err != nil {
					t.Fatal(err)
				}
				defer dev.Close()
				surf, err := dev.CreateSurface(tc.target)
				if err != nil {
					t.Fatal(err)
				}
				defer dev.ReleaseSurface(surf)

				caps := dev.SurfaceCapabilities(surf)
				if slices.Contains(caps.Formats, webgpu.TextureFormatRGBA16Float) ||
					slices.Contains(caps.ColorSpaces, webgpu.SurfaceColorSpaceExtendedLinearSRGB) {
					t.Fatalf("%s leaked HDR16F caps: %+v", tc.name, caps)
				}
				err = dev.ConfigureSurfaceColor(surf, webgpu.SurfaceConfiguration{
					Format:     webgpu.TextureFormatRGBA16Float,
					Usage:      webgpu.TextureUsageRenderAttachment,
					Width:      64,
					Height:     48,
					AlphaMode:  webgpu.AlphaModeOpaque,
					ColorSpace: webgpu.SurfaceColorSpaceExtendedLinearSRGB,
				})
				if !errors.Is(err, webgpu.ErrSurfaceConfigRejected) || errors.Is(err, webgpu.ErrSurfaceConfigRecoveryFailed) {
					t.Fatalf("%s ConfigureSurfaceColor(HDR16F) err = %v, want ErrSurfaceConfigRejected", tc.name, err)
				}
				if dev.Fault() != nil || dev.DeviceLost() {
					t.Fatalf("%s poisoned device: fault=%v lost=%v", tc.name, dev.Fault(), dev.DeviceLost())
				}
			})
		}
	})

	t.Run("dynamic_hdr_formats_never_latched_unsupported", func(t *testing.T) {
		fake := newFakeWaylandHDRVulkan()
		// Initially advertise only sRGB; later add HDR16F without recreating device/surface.
		fake.surfaceFormats = []vkSurfaceFormatKHR{
			{format: vkFormatB8G8R8A8Unorm, colorSpace: vkColorSpaceSRGBNonlinearKHR},
		}
		dev, _, err := openFakeWSIDevice(t, fake, OpenOptions{}, false)
		if err != nil {
			t.Fatal(err)
		}
		defer dev.Close()
		surf, err := dev.CreateSurface(testWaylandTarget())
		if err != nil {
			t.Fatal(err)
		}
		defer dev.ReleaseSurface(surf)

		hdrCfg := webgpu.SurfaceConfiguration{
			Format:     webgpu.TextureFormatRGBA16Float,
			Usage:      webgpu.TextureUsageRenderAttachment,
			Width:      64,
			Height:     48,
			AlphaMode:  webgpu.AlphaModeOpaque,
			ColorSpace: webgpu.SurfaceColorSpaceExtendedLinearSRGB,
		}
		if caps := dev.SurfaceCapabilities(surf); slices.Contains(caps.ColorSpaces, webgpu.SurfaceColorSpaceExtendedLinearSRGB) {
			t.Fatalf("unexpected initial HDR caps: %+v", caps)
		}
		if err := dev.ConfigureSurfaceColor(surf, hdrCfg); !errors.Is(err, webgpu.ErrSurfaceConfigRejected) || dev.Fault() != nil {
			t.Fatalf("initial HDR reject = (%v, fault=%v)", err, dev.Fault())
		}

		// Driver starts advertising HDR16F -> immediately discoverable and configurable.
		fake.surfaceFormats = append(fake.surfaceFormats, vkSurfaceFormatKHR{
			format:     vkFormatR16G16B16A16Sfloat,
			colorSpace: vkColorSpaceExtendedSRGBLinearEXT,
		})
		caps := dev.SurfaceCapabilities(surf)
		if !slices.Contains(caps.Formats, webgpu.TextureFormatRGBA16Float) ||
			!slices.Contains(caps.ColorSpaces, webgpu.SurfaceColorSpaceExtendedLinearSRGB) {
			t.Fatalf("HDR caps not refreshed dynamically: %+v", caps)
		}
		if err := dev.ConfigureSurfaceColor(surf, hdrCfg); err != nil || dev.Fault() != nil {
			t.Fatalf("HDR configure after dynamic enable = (%v, fault=%v)", err, dev.Fault())
		}
	})
}

func TestSurfaceExtendedLinearSRGBSwitchRollbackRecoveryAndBPP(t *testing.T) {
	srgbCfg := webgpu.SurfaceConfiguration{
		Format:     webgpu.TextureFormatBGRA8Unorm,
		Usage:      webgpu.TextureUsageRenderAttachment,
		Width:      64,
		Height:     48,
		AlphaMode:  webgpu.AlphaModeOpaque,
		ColorSpace: webgpu.SurfaceColorSpaceSRGB,
	}
	p3Cfg := srgbCfg
	p3Cfg.ColorSpace = webgpu.SurfaceColorSpaceDisplayP3
	hdrCfg := webgpu.SurfaceConfiguration{
		Format:     webgpu.TextureFormatRGBA16Float,
		Usage:      webgpu.TextureUsageRenderAttachment,
		Width:      80,
		Height:     60,
		AlphaMode:  webgpu.AlphaModeOpaque,
		ColorSpace: webgpu.SurfaceColorSpaceExtendedLinearSRGB,
	}

	t.Run("bidirectional_switch_and_cross_family_rejections", func(t *testing.T) {
		fake := newFakeWaylandHDRVulkan()
		dev, _, err := openFakeWSIDevice(t, fake, OpenOptions{}, false)
		if err != nil {
			t.Fatal(err)
		}
		defer dev.Close()
		surf, err := dev.CreateSurface(testWaylandTarget())
		if err != nil {
			t.Fatal(err)
		}
		defer dev.ReleaseSurface(surf)
		s := dev.handles[uint64(surf)].(*surfaceRes)

		steps := []struct {
			cfg     webgpu.SurfaceConfiguration
			wantFmt uint32
			wantCS  uint32
			wantBPP uint64
		}{
			{srgbCfg, vkFormatB8G8R8A8Unorm, vkColorSpaceSRGBNonlinearKHR, 4},
			{hdrCfg, vkFormatR16G16B16A16Sfloat, vkColorSpaceExtendedSRGBLinearEXT, 8},
			{p3Cfg, vkFormatB8G8R8A8Unorm, vkColorSpaceDisplayP3NonlinearEXT, 4},
			{hdrCfg, vkFormatR16G16B16A16Sfloat, vkColorSpaceExtendedSRGBLinearEXT, 8},
			{srgbCfg, vkFormatB8G8R8A8Unorm, vkColorSpaceSRGBNonlinearKHR, 4},
		}
		for i, st := range steps {
			if err := dev.ConfigureSurfaceColor(surf, st.cfg); err != nil || dev.Fault() != nil {
				t.Fatalf("step %d ConfigureSurfaceColor = (%v, fault=%v)", i, err, dev.Fault())
			}
			lastInfo := fake.observedSwapchainInfos[len(fake.observedSwapchainInfos)-1]
			if s.activeBundle == nil ||
				s.activeBundle.format != st.cfg.Format ||
				s.activeBundle.vkFormat != st.wantFmt ||
				s.activeBundle.bpp != st.wantBPP ||
				s.activeBundle.colorSpace != st.cfg.ColorSpace ||
				s.activeBundle.vkColorSpace != st.wantCS ||
				lastInfo.imageFormat != st.wantFmt ||
				lastInfo.imageColorSpace != st.wantCS {
				t.Fatalf("step %d bundle/info mismatch: bundle=%+v info=%+v", i, s.activeBundle, lastInfo)
			}
		}

		// Switch back to HDR and verify cross-family mismatches reject with zero side effects.
		if err := dev.ConfigureSurfaceColor(surf, hdrCfg); err != nil {
			t.Fatal(err)
		}
		prevBundle := s.activeBundle
		destroysBefore := fake.destroySwapchainCalls
		for _, bad := range []webgpu.SurfaceConfiguration{
			{Format: webgpu.TextureFormatBGRA8Unorm, ColorSpace: webgpu.SurfaceColorSpaceExtendedLinearSRGB, Usage: webgpu.TextureUsageRenderAttachment, Width: 80, Height: 60, AlphaMode: webgpu.AlphaModeOpaque},
			{Format: webgpu.TextureFormatRGBA16Float, ColorSpace: webgpu.SurfaceColorSpaceSRGB, Usage: webgpu.TextureUsageRenderAttachment, Width: 80, Height: 60, AlphaMode: webgpu.AlphaModeOpaque},
			{Format: webgpu.TextureFormatRGBA16Float, ColorSpace: webgpu.SurfaceColorSpaceDisplayP3, Usage: webgpu.TextureUsageRenderAttachment, Width: 80, Height: 60, AlphaMode: webgpu.AlphaModeOpaque},
		} {
			if err := dev.ConfigureSurfaceColor(surf, bad); !errors.Is(err, webgpu.ErrSurfaceConfigRejected) ||
				errors.Is(err, webgpu.ErrSurfaceConfigRecoveryFailed) ||
				dev.Fault() != nil || s.activeBundle != prevBundle || fake.destroySwapchainCalls != destroysBefore {
				t.Fatalf("cross-family reject violated invariant for (%v,%v): err=%v fault=%v sameBundle=%v destroys=%d/%d",
					bad.Format, bad.ColorSpace, err, dev.Fault(), s.activeBundle == prevBundle, fake.destroySwapchainCalls, destroysBefore)
			}
		}
	})

	t.Run("bidirectional_switch_failure_rollback", func(t *testing.T) {
		cases := []struct {
			name    string
			from    webgpu.SurfaceConfiguration
			to      webgpu.SurfaceConfiguration
			wantFmt uint32
			wantCS  uint32
			wantBPP uint64
		}{
			{"srgb_to_hdr16f_rollback_srgb", srgbCfg, hdrCfg, vkFormatB8G8R8A8Unorm, vkColorSpaceSRGBNonlinearKHR, 4},
			{"p3_to_hdr16f_rollback_p3", p3Cfg, hdrCfg, vkFormatB8G8R8A8Unorm, vkColorSpaceDisplayP3NonlinearEXT, 4},
			{"hdr16f_to_srgb_rollback_hdr16f", hdrCfg, srgbCfg, vkFormatR16G16B16A16Sfloat, vkColorSpaceExtendedSRGBLinearEXT, 8},
			{"hdr16f_to_p3_rollback_hdr16f", hdrCfg, p3Cfg, vkFormatR16G16B16A16Sfloat, vkColorSpaceExtendedSRGBLinearEXT, 8},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				fake := newFakeWaylandHDRVulkan()
				dev, _, err := openFakeWSIDevice(t, fake, OpenOptions{}, false)
				if err != nil {
					t.Fatal(err)
				}
				defer dev.Close()
				surf, err := dev.CreateSurface(testWaylandTarget())
				if err != nil {
					t.Fatal(err)
				}
				defer dev.ReleaseSurface(surf)
				if err := dev.ConfigureSurfaceColor(surf, tc.from); err != nil {
					t.Fatal(err)
				}
				calls := 0
				fake.createSwapchainHook = func() int32 {
					calls++
					if calls == 1 {
						return vkErrorOutOfDeviceMemory
					}
					return vkSuccess
				}
				err = dev.ConfigureSurfaceColor(surf, tc.to)
				fake.createSwapchainHook = nil
				s := dev.handles[uint64(surf)].(*surfaceRes)
				if !errors.Is(err, webgpu.ErrSurfaceConfigRejected) || errors.Is(err, webgpu.ErrSurfaceConfigRecoveryFailed) {
					t.Fatalf("%s err = %v, want ErrSurfaceConfigRejected", tc.name, err)
				}
				if dev.Fault() != nil || dev.DeviceLost() || s.state != surfaceReady || s.activeBundle == nil ||
					s.activeBundle.format != tc.from.Format || s.activeBundle.vkFormat != tc.wantFmt ||
					s.activeBundle.bpp != tc.wantBPP || s.activeBundle.colorSpace != tc.from.ColorSpace ||
					s.activeBundle.vkColorSpace != tc.wantCS {
					t.Fatalf("%s rollback state mismatch: fault=%v state=%d bundle=%+v",
						tc.name, dev.Fault(), s.state, s.activeBundle)
				}
			})
		}

		// Initial unconfigured HDR16F failure rejects cleanly and unconfigures without device fault.
		fake := newFakeWaylandHDRVulkan()
		dev, _, err := openFakeWSIDevice(t, fake, OpenOptions{}, false)
		if err != nil {
			t.Fatal(err)
		}
		defer dev.Close()
		surf, err := dev.CreateSurface(testWaylandTarget())
		if err != nil {
			t.Fatal(err)
		}
		defer dev.ReleaseSurface(surf)
		s := dev.handles[uint64(surf)].(*surfaceRes)
		fake.createSwapchainHook = func() int32 { return vkErrorOutOfDeviceMemory }
		err = dev.ConfigureSurfaceColor(surf, hdrCfg)
		fake.createSwapchainHook = nil
		if !errors.Is(err, webgpu.ErrSurfaceConfigRejected) || dev.Fault() != nil || s.configured || s.state != surfaceUnconfigured {
			t.Fatalf("initial HDR16F fail mismatch: err=%v fault=%v configured=%v state=%d", err, dev.Fault(), s.configured, s.state)
		}
	})

	t.Run("recover_preserves_and_revokes_hdr16f", func(t *testing.T) {
		fake := newFakeWaylandHDRVulkan()
		dev, _, err := openFakeWSIDevice(t, fake, OpenOptions{}, false)
		if err != nil {
			t.Fatal(err)
		}
		defer dev.Close()
		surf, err := dev.CreateSurface(testWaylandTarget())
		if err != nil {
			t.Fatal(err)
		}
		defer dev.ReleaseSurface(surf)

		if err := dev.ConfigureSurfaceColor(surf, hdrCfg); err != nil {
			t.Fatal(err)
		}
		tex, st := dev.CurrentTexture(surf)
		if tex == 0 || st != webgpu.SurfaceStatusOptimal {
			t.Fatalf("initial HDR16F CurrentTexture = (%d, %d)", tex, st)
		}
		cmd := recordMinimalDrawCmd(t, dev, tex, hdrCfg.Format)
		dev.Submit(cmd)
		dev.ReleaseCommandBuffer(cmd)
		fake.failQueuePresent = vkErrorOutOfDateKHR
		if pst := dev.Present(surf); pst != webgpu.SurfaceStatusOutdated {
			t.Fatalf("Present OUT_OF_DATE = %d, want Outdated", pst)
		}
		dev.ReleaseTexture(tex)
		fake.failQueuePresent = vkSuccess

		scBefore := len(fake.observedSwapchainInfos)
		tex2, st2 := dev.CurrentTexture(surf)
		if tex2 == 0 || st2 != webgpu.SurfaceStatusOptimal {
			t.Fatalf("recovered HDR16F CurrentTexture = (%d, %d)", tex2, st2)
		}
		s := dev.handles[uint64(surf)].(*surfaceRes)
		if len(fake.observedSwapchainInfos) != scBefore+1 ||
			fake.observedSwapchainInfos[scBefore].imageFormat != vkFormatR16G16B16A16Sfloat ||
			fake.observedSwapchainInfos[scBefore].imageColorSpace != vkColorSpaceExtendedSRGBLinearEXT ||
			s.activeBundle == nil || s.activeBundle.bpp != 8 ||
			s.activeBundle.format != webgpu.TextureFormatRGBA16Float ||
			s.activeBundle.colorSpace != webgpu.SurfaceColorSpaceExtendedLinearSRGB {
			t.Fatalf("tryRecoverSurfaceLocked lost HDR16F: bundle=%+v infos=%+v", s.activeBundle, fake.observedSwapchainInfos)
		}
		dev.ReleaseTexture(tex2)

		// Revoke HDR16F from driver formats -> recovery marks surfaceLost without faulting device.
		fake.surfaceFormats = []vkSurfaceFormatKHR{
			{format: vkFormatB8G8R8A8Unorm, colorSpace: vkColorSpaceSRGBNonlinearKHR},
		}
		s.state = surfaceNeedRecreate
		tex3, st3 := dev.CurrentTexture(surf)
		if tex3 != 0 || st3 != webgpu.SurfaceStatusLost || s.state != surfaceLost || dev.Fault() != nil {
			t.Fatalf("HDR16F withdrawal on recovery = (tex=%d st=%d state=%d fault=%v), want Lost without fault",
				tex3, st3, s.state, dev.Fault())
		}
	})

	t.Run("same_shape_hdr16f_revocation_degrades_to_surface_lost", func(t *testing.T) {
		fake := newFakeWaylandHDRVulkan()
		dev, _, err := openFakeWSIDevice(t, fake, OpenOptions{}, false)
		if err != nil {
			t.Fatal(err)
		}
		defer dev.Close()
		surf, err := dev.CreateSurface(testWaylandTarget())
		if err != nil {
			t.Fatal(err)
		}
		defer dev.ReleaseSurface(surf)
		if err := dev.ConfigureSurfaceColor(surf, hdrCfg); err != nil {
			t.Fatal(err)
		}
		s := dev.handles[uint64(surf)].(*surfaceRes)
		destroysBefore := fake.destroySwapchainCalls

		fake.surfaceFormats = []vkSurfaceFormatKHR{
			{format: vkFormatB8G8R8A8Unorm, colorSpace: vkColorSpaceSRGBNonlinearKHR},
		}
		resizedHDR := hdrCfg
		resizedHDR.Width = 128
		resizedHDR.Height = 96
		if err := dev.ConfigureSurfaceColor(surf, resizedHDR); err != nil {
			t.Fatalf("same-shape HDR16F revocation err = %v, want nil", err)
		}
		if dev.Fault() != nil || dev.DeviceLost() || s.state != surfaceLost || s.activeBundle != nil ||
			fake.destroySwapchainCalls != destroysBefore+1 {
			t.Fatalf("same-shape HDR16F revocation mismatch: fault=%v lost=%v state=%d bundle=%v destroys=%d/%d",
				dev.Fault(), dev.DeviceLost(), s.state, s.activeBundle, fake.destroySwapchainCalls, destroysBefore+1)
		}
	})

	t.Run("hdr16f_swapchain_bpp8_copy_stride_and_alignment", func(t *testing.T) {
		fake := newFakeWaylandHDRVulkan()
		dev, _, err := openFakeWSIDevice(t, fake, OpenOptions{}, false)
		if err != nil {
			t.Fatal(err)
		}
		defer dev.Close()
		surf, err := dev.CreateSurface(testWaylandTarget())
		if err != nil {
			t.Fatal(err)
		}
		defer dev.ReleaseSurface(surf)

		copyHDRCfg := hdrCfg
		copyHDRCfg.Usage = webgpu.TextureUsageRenderAttachment | webgpu.TextureUsageCopySource
		if err := dev.ConfigureSurfaceColor(surf, copyHDRCfg); err != nil {
			t.Fatal(err)
		}
		tex, st := dev.CurrentTexture(surf)
		if tex == 0 || st != webgpu.SurfaceStatusOptimal {
			t.Fatalf("CurrentTexture = (%d, %d)", tex, st)
		}
		texRes := dev.handles[uint64(tex)].(*imageRes)
		if texRes.bpp != 8 || texRes.vkFormat != vkFormatR16G16B16A16Sfloat {
			t.Fatalf("acquired HDR16F texture bpp=%d vkFormat=%d, want (8, %d)",
				texRes.bpp, texRes.vkFormat, vkFormatR16G16B16A16Sfloat)
		}

		// Valid 8-byte aligned offset and 256-byte row pitch -> bufferRowLength = 256 / 8 = 32 texels.
		readBuf := dev.CreateBuffer(webgpu.BufferDescriptor{
			Usage: webgpu.BufferUsageCopyDestination | webgpu.BufferUsageMapRead,
			Size:  520,
		})
		defer dev.ReleaseBuffer(readBuf)
		fake.observedCopyRegions = nil
		enc := dev.CreateCommandEncoder()
		dev.CopyTextureToBuffer(
			enc,
			webgpu.TextureCopy{Texture: tex},
			webgpu.BufferCopy{Buffer: readBuf, Layout: webgpu.TextureDataLayout{Offset: 8, BytesPerRow: 256, RowsPerImage: 2}},
			webgpu.Extent3D{Width: 2, Height: 2, DepthOrArrayLayers: 1},
		)
		cmd := dev.Finish(enc)
		dev.ReleaseCommandEncoder(enc)
		if cmd == 0 || dev.Fault() != nil {
			t.Fatalf("valid 8-bpp CopyTextureToBuffer failed: cmd=%d fault=%v", cmd, dev.Fault())
		}
		dev.ReleaseCommandBuffer(cmd)
		if len(fake.observedCopyRegions) != 1 || fake.observedCopyRegions[0].bufferRowLength != 32 || fake.observedCopyRegions[0].bufferOffset != 8 {
			t.Fatalf("observed CopyImageToBuffer = %+v, want bufferRowLength=32 bufferOffset=8", fake.observedCopyRegions)
		}

		// Offset=4 is 4-byte aligned (would pass bpp=4) but MUST fail for bpp=8.
		encBadOff := dev.CreateCommandEncoder()
		dev.CopyTextureToBuffer(
			encBadOff,
			webgpu.TextureCopy{Texture: tex},
			webgpu.BufferCopy{Buffer: readBuf, Layout: webgpu.TextureDataLayout{Offset: 4, BytesPerRow: 256, RowsPerImage: 1}},
			webgpu.Extent3D{Width: 1, Height: 1, DepthOrArrayLayers: 1},
		)
		dev.ReleaseCommandEncoder(encBadOff)
		if dev.Fault() == nil {
			t.Fatal("expected CopyTextureToBuffer to reject 4-byte offset on 8-bpp RGBA16Float swapchain")
		}
		resetDeviceHealthyForTest(dev)

		// Width=33 requires 33*8=264 > 256 bytes per row (would pass bpp=4 with 132 <= 256) and MUST fail.
		encBadRow := dev.CreateCommandEncoder()
		dev.CopyTextureToBuffer(
			encBadRow,
			webgpu.TextureCopy{Texture: tex},
			webgpu.BufferCopy{Buffer: readBuf, Layout: webgpu.TextureDataLayout{BytesPerRow: 256, RowsPerImage: 1}},
			webgpu.Extent3D{Width: 33, Height: 1, DepthOrArrayLayers: 1},
		)
		dev.ReleaseCommandEncoder(encBadRow)
		if dev.Fault() == nil {
			t.Fatal("expected CopyTextureToBuffer to reject 256-byte row pitch for 33-texel 8-bpp row")
		}
		resetDeviceHealthyForTest(dev)
		dev.ReleaseTexture(tex)
	})
}

// TestSurfaceWaylandColorManagementCoexistenceAndP3 exercises real Wayland
// wp_color_management_output_v1 alongside Mesa Lavapipe Vulkan WSI on the same
// wl_surface, proving zero surface_exists protocol errors and zero validation errors.
func TestSurfaceWaylandColorManagementCoexistenceAndP3(t *testing.T) {
	p, _, sizer, presCtrl, target, _ := openTestVKNativeWaylandWindow(t, 64, 48)
	requireVulkanLoaderForTest(t, os.Getenv(validationEnv) == "1")
	dev, rep, err := OpenWithOptions(OpenOptions{
		CompatibleSurface:       &target,
		SuppressDiagnosticPrint: true,
		MaxInFlight:             2,
	})
	if errors.Is(err, webgpu.ErrNoAdapter) {
		skipOrFailNoVulkanAdapter(t, err, os.Getenv(validationEnv) == "1")
	}
	if err != nil {
		t.Fatalf("OpenWithOptions(Wayland) failed: %v", err)
	}
	t.Cleanup(func() { dev.Close() })
	if !rep.WaylandWSIEnabled || !rep.SwapchainEnabled {
		t.Fatalf("expected Wayland WSI enabled, rep=%+v", rep)
	}
	if os.Getenv("AMBI_REQUIRE_VK_COLORSPACE") == "1" && !rep.SwapchainColorspaceEnabled {
		t.Fatalf("VK_EXT_swapchain_colorspace not enabled with AMBI_REQUIRE_VK_COLORSPACE=1: rep=%+v", rep)
	}

	// Verify Wayland DisplayManager remains healthy on the shared connection.
	if dm, ok := p.(platform.DisplayManager); ok {
		var ds []platform.DisplayInfo
		postVKNativeWaylandUI(t, p, func() {
			ds = dm.Displays()
		})
		if len(ds) == 0 {
			t.Fatal("Wayland DisplayManager returned no displays")
		}
		t.Logf("coexistence Wayland displays: %+v", ds)
	}

	surf, err := dev.CreateSurface(target)
	if err != nil {
		t.Fatalf("CreateSurface failed: %v", err)
	}
	t.Cleanup(func() { dev.ReleaseSurface(surf) })

	caps := dev.SurfaceCapabilities(surf)
	t.Logf("Wayland Vulkan surface caps: formats=%v colorSpaces=%v alpha=%v colorspaceExt=%v",
		caps.Formats, caps.ColorSpaces, caps.AlphaModes, rep.SwapchainColorspaceEnabled)
	if len(caps.Formats) == 0 || len(caps.ColorSpaces) == 0 {
		t.Fatalf("empty surface caps: %+v", caps)
	}
	if os.Getenv("AMBI_REQUIRE_VK_DISPLAY_P3") == "1" && !slices.Contains(caps.ColorSpaces, webgpu.SurfaceColorSpaceDisplayP3) {
		t.Fatalf("Display P3 missing from Wayland surface caps with AMBI_REQUIRE_VK_DISPLAY_P3=1: %+v", caps)
	}
	hasHDR := slices.Contains(caps.Formats, webgpu.TextureFormatRGBA16Float) &&
		slices.Contains(caps.ColorSpaces, webgpu.SurfaceColorSpaceExtendedLinearSRGB)
	if os.Getenv("AMBI_REQUIRE_VK_HDR") == "1" && !hasHDR {
		t.Fatalf("RGBA16Float/ExtendedLinearSRGB missing from Wayland surface caps with AMBI_REQUIRE_VK_HDR=1: %+v", caps)
	}

	var w, h int
	postVKNativeWaylandUI(t, p, func() {
		w, h = sizer.BufferSize()
	})
	presentCustom := func(build func(tex webgpu.Texture) webgpu.CommandBuffer) {
		t.Helper()
		pf := waitPreparedWaylandFrame(t, p, presCtrl)
		presented := false
		defer func() {
			postVKNativeWaylandUI(t, p, func() {
				presCtrl.CompletePresent(pf, presented)
			})
		}()
		tex, st := dev.CurrentTexture(surf)
		if tex == 0 || (st != webgpu.SurfaceStatusOptimal && st != webgpu.SurfaceStatusSuboptimal) {
			t.Fatalf("CurrentTexture = (%d, %d)", tex, st)
		}
		cmd := build(tex)
		dev.Submit(cmd)
		dev.ReleaseCommandBuffer(cmd)
		pf.BeforePresent()
		pst := dev.Present(surf)
		dev.ReleaseTexture(tex)
		if pst != webgpu.SurfaceStatusOptimal && pst != webgpu.SurfaceStatusSuboptimal {
			t.Fatalf("Present = %d", pst)
		}
		presented = true
	}
	presentOnce := func(fmtChoice webgpu.TextureFormat) {
		t.Helper()
		presentCustom(func(tex webgpu.Texture) webgpu.CommandBuffer {
			return recordMinimalDrawCmd(t, dev, tex, fmtChoice)
		})
	}

	fmtChoice := caps.Formats[0]
	srgbCfg := webgpu.SurfaceConfiguration{
		Format:     fmtChoice,
		Usage:      webgpu.TextureUsageRenderAttachment,
		Width:      uint32(w),
		Height:     uint32(h),
		AlphaMode:  caps.AlphaModes[0],
		ColorSpace: webgpu.SurfaceColorSpaceSRGB,
	}
	if err := dev.ConfigureSurfaceColor(surf, srgbCfg); err != nil {
		t.Fatalf("ConfigureSurfaceColor(sRGB) failed: %v", err)
	}
	presentOnce(fmtChoice)

	if slices.Contains(caps.ColorSpaces, webgpu.SurfaceColorSpaceDisplayP3) {
		p3Cfg := srgbCfg
		p3Cfg.ColorSpace = webgpu.SurfaceColorSpaceDisplayP3
		if err := dev.ConfigureSurfaceColor(surf, p3Cfg); err != nil {
			t.Fatalf("ConfigureSurfaceColor(DisplayP3) failed: %v", err)
		}
		for range 4 {
			presentOnce(fmtChoice)
		}
		// Switch back to sRGB on the same wl_surface cleanly.
		if err := dev.ConfigureSurfaceColor(surf, srgbCfg); err != nil {
			t.Fatalf("ConfigureSurfaceColor(back to sRGB) failed: %v", err)
		}
		presentOnce(fmtChoice)
	}

	hdrCfg := srgbCfg
	hdrCfg.Format = webgpu.TextureFormatRGBA16Float
	hdrCfg.ColorSpace = webgpu.SurfaceColorSpaceExtendedLinearSRGB
	if hasHDR {
		// 1. Pure RenderAttachment HDR16F presentation exercises the 16F PresentSrcKHR template.
		if err := dev.ConfigureSurfaceColor(surf, hdrCfg); err != nil {
			t.Fatalf("ConfigureSurfaceColor(HDR16F) failed: %v", err)
		}
		for range 2 {
			presentOnce(webgpu.TextureFormatRGBA16Float)
		}

		// 2. RenderAttachment|CopySource HDR16F clear with out-of-range linear values and 8-byte FP16 readback.
		hdrCopyCfg := hdrCfg
		hdrCopyCfg.Usage = webgpu.TextureUsageRenderAttachment | webgpu.TextureUsageCopySource
		if err := dev.ConfigureSurfaceColor(surf, hdrCopyCfg); err != nil {
			t.Fatalf("ConfigureSurfaceColor(HDR16F copy) failed: %v", err)
		}
		const bytesPerRow = 256
		readBuf := dev.CreateBuffer(webgpu.BufferDescriptor{
			Usage: webgpu.BufferUsageCopyDestination | webgpu.BufferUsageMapRead,
			Size:  bytesPerRow * 2,
		})
		if readBuf == 0 {
			t.Fatalf("CreateBuffer(HDR16F readback) failed: %v", dev.Fault())
		}
		t.Cleanup(func() {
			if readBuf != 0 {
				dev.ReleaseBuffer(readBuf)
				readBuf = 0
			}
		})

		presentCustom(func(tex webgpu.Texture) webgpu.CommandBuffer {
			view := dev.CreateTextureView(tex)
			if view == 0 {
				t.Fatalf("CreateTextureView(HDR16F) failed: %v", dev.Fault())
			}
			enc := dev.CreateCommandEncoder()
			pass := dev.BeginRenderPass(enc, webgpu.RenderPassDescriptor{
				ColorAttachment: webgpu.RenderPassColorAttachment{
					View:           view,
					LoadOperation:  webgpu.LoadOperationClear,
					StoreOperation: webgpu.StoreOperationStore,
					ClearValue:     webgpu.Color{Red: 1.5, Green: -0.25, Blue: 0.5, Alpha: 1.0},
				},
			})
			dev.EndRenderPass(pass)
			dev.CopyTextureToBuffer(
				enc,
				webgpu.TextureCopy{Texture: tex},
				webgpu.BufferCopy{
					Buffer: readBuf,
					Layout: webgpu.TextureDataLayout{BytesPerRow: bytesPerRow, RowsPerImage: 2},
				},
				webgpu.Extent3D{Width: 2, Height: 2, DepthOrArrayLayers: 1},
			)
			cmd := dev.Finish(enc)
			dev.ReleaseCommandEncoder(enc)
			dev.ReleaseTextureView(view)
			if cmd == 0 {
				t.Fatalf("Finish(HDR16F clear+copy) failed: %v", dev.Fault())
			}
			return cmd
		})

		var readData []byte
		var mapErr error
		dev.MapRead(readBuf, 0, bytesPerRow*2, func(b []byte, err error) {
			mapErr = err
			readData = append([]byte(nil), b...)
		})
		if mapErr != nil || len(readData) != bytesPerRow*2 {
			t.Fatalf("MapRead(HDR16F) = (len=%d, err=%v)", len(readData), mapErr)
		}
		want := [4]float64{1.5, -0.25, 0.5, 1.0}
		for _, off := range []int{0, 8, bytesPerRow, bytesPerRow + 8} {
			for ch, expected := range want {
				bits := binary.LittleEndian.Uint16(readData[off+ch*2:])
				got := float64(decodeFloat16ForTest(bits))
				if !(math.Abs(got-expected) <= 0.001) {
					t.Fatalf("HDR16F readback offset=%d ch=%d got=%g (FP16 %#04x), want %g",
						off, ch, got, bits, expected)
				}
			}
		}
		dev.ReleaseBuffer(readBuf)
		readBuf = 0

		// 3. Switch back to sRGB on the same wl_surface cleanly.
		if err := dev.ConfigureSurfaceColor(surf, srgbCfg); err != nil {
			t.Fatalf("ConfigureSurfaceColor(HDR16F back to sRGB) failed: %v", err)
		}
		presentOnce(fmtChoice)
	} else {
		// Without HDR support, RGBA16Float/ExtendedLinearSRGB is rejected cleanly without poisoning Device.
		if err := dev.ConfigureSurfaceColor(surf, hdrCfg); !errors.Is(err, webgpu.ErrSurfaceConfigRejected) {
			t.Fatalf("RGBA16Float err = %v, want ErrSurfaceConfigRejected", err)
		}
		presentOnce(fmtChoice)
	}

	dev.ReleaseSurface(surf)
	dev.Close()
	if dev.Fault() != nil || dev.DeviceLost() || dev.memAlloc.allocCount != 0 {
		t.Fatalf("post-Close unhealthy: fault=%v lost=%v allocCount=%d", dev.Fault(), dev.DeviceLost(), dev.memAlloc.allocCount)
	}
	if os.Getenv(validationEnv) == "1" {
		enabled, syncVal, errs, warns, detail := dev.ValidationSummary()
		if !enabled || !syncVal || errs != 0 || warns != 0 {
			t.Fatalf("validation failed: enabled=%v syncVal=%v errs=%d warns=%d detail=%s", enabled, syncVal, errs, warns, detail)
		}
	}
}
