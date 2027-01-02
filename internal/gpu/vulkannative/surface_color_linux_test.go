//go:build linux && !android && (amd64 || arm64)

package vulkannative

import (
	"errors"
	"os"
	"slices"
	"testing"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
	"github.com/linuxsong/ambi/internal/platform"
)

const (
	vkColorSpaceDisplayP3LinearEXT    uint32 = 1000104003
	vkColorSpaceExtendedSRGBLinearEXT uint32 = 1000104002
	vkColorSpacePassThroughEXT        uint32 = 1000104013
)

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
	t.Run("wayland_filters_non_stage3c_and_enforces_exact_pairs", func(t *testing.T) {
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
		wantFormats := []webgpu.TextureFormat{webgpu.TextureFormatBGRA8Unorm, webgpu.TextureFormatRGBA8Unorm}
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
			{"rgba16f_extended_linear_stage4d", webgpu.TextureFormatRGBA16Float, webgpu.SurfaceColorSpaceExtendedLinearSRGB},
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

	var w, h int
	postVKNativeWaylandUI(t, p, func() {
		w, h = sizer.BufferSize()
	})
	presentOnce := func(fmtChoice webgpu.TextureFormat) {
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
		cmd := recordMinimalDrawCmd(t, dev, tex, fmtChoice)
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

	// Verify RGBA16Float is rejected cleanly without poisoning shared Device or breaking wl_surface.
	badCfg := srgbCfg
	badCfg.Format = webgpu.TextureFormatRGBA16Float
	badCfg.ColorSpace = webgpu.SurfaceColorSpaceExtendedLinearSRGB
	if err := dev.ConfigureSurfaceColor(surf, badCfg); !errors.Is(err, webgpu.ErrSurfaceConfigRejected) {
		t.Fatalf("RGBA16Float err = %v, want ErrSurfaceConfigRejected", err)
	}
	presentOnce(fmtChoice)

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
