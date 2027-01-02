//go:build linux && !android && (amd64 || arm64)

package vulkannative

import (
	"bytes"
	"errors"
	"os"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ebitengine/purego"
	"github.com/linuxsong/ambi/internal/gpu/webgpu"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/platform/wayland"
)

func newFakeWSIVulkan() *fakeVulkanState {
	f := newDefaultFakeVulkan()
	f.instanceExts = []string{
		vkExtDebugUtilsName,
		vkExtValidationFeaturesName,
		vkKhrSurfaceName,
		vkKhrXlibSurfaceName,
	}
	f.physDevices[2].extensions = append(f.physDevices[2].extensions, vkKhrSwapchainName)
	f.surfaceCaps = vkSurfaceCapabilitiesKHR{
		minImageCount:           2,
		maxImageCount:           4,
		currentExtent:           vkExtent2D{width: vkExtentSpecialValue, height: vkExtentSpecialValue},
		minImageExtent:          vkExtent2D{width: 1, height: 1},
		maxImageExtent:          vkExtent2D{width: 4096, height: 4096},
		maxImageArrayLayers:     1,
		supportedTransforms:     vkSurfaceTransformIdentityBitKHR,
		currentTransform:        vkSurfaceTransformIdentityBitKHR,
		supportedCompositeAlpha: vkCompositeAlphaOpaqueBitKHR | vkCompositeAlphaInheritBitKHR,
		supportedUsageFlags:     vkImageUsageColorAttachmentBit | vkImageUsageTransferSrcBit | vkImageUsageSampledBit,
	}
	f.surfaceFormats = []vkSurfaceFormatKHR{
		{format: vkFormatB8G8R8A8Unorm, colorSpace: vkColorSpaceSRGBNonlinearKHR},
		{format: vkFormatR8G8B8A8Unorm, colorSpace: vkColorSpaceSRGBNonlinearKHR},
	}
	f.surfacePresentModes = []uint32{vkPresentModeFIFOKHR}
	f.swapchainImgCount = 2
	return f
}

func openFakeWSIDevice(t *testing.T, fake *fakeVulkanState, opts OpenOptions, enableVal bool) (*Device, *OpenReport, error) {
	t.Helper()
	return openWithOptionsWith(
		func() (vkProbeAPI, error) { return fake, nil },
		func() (*vkABIScratch, error) { return newVKABIScratch(defaultScratchCap) },
		opts,
		&bytes.Buffer{},
		enableVal,
	)
}

func testXlibTarget() platform.SurfaceTarget {
	return platform.SurfaceTarget{Kind: platform.SurfaceXlib, XDisplay: 0x1010, XWindow: 0x2020}
}

func resetDeviceHealthyForTest(d *Device) {
	d.faultMu.Lock()
	d.fault = nil
	d.healthState.Store(uint32(deviceHealthy))
	d.faultMu.Unlock()
}

func recordMinimalDrawCmd(t *testing.T, d *Device, tex webgpu.Texture, format webgpu.TextureFormat) webgpu.CommandBuffer {
	t.Helper()
	view := d.CreateTextureView(tex)
	if view == 0 {
		t.Fatalf("CreateTextureView failed: %v", d.Fault())
	}
	enc := d.CreateCommandEncoder()
	if enc == 0 {
		t.Fatalf("CreateCommandEncoder failed: %v", d.Fault())
	}
	pass := d.BeginRenderPass(enc, webgpu.RenderPassDescriptor{
		ColorAttachment: webgpu.RenderPassColorAttachment{
			View:           view,
			LoadOperation:  webgpu.LoadOperationClear,
			StoreOperation: webgpu.StoreOperationStore,
			ClearValue:     webgpu.Color{Red: 0.2, Green: 0.4, Blue: 0.8, Alpha: 1.0},
		},
	})
	if pass == 0 {
		t.Fatalf("BeginRenderPass failed: %v", d.Fault())
	}
	d.EndRenderPass(pass)
	cmd := d.Finish(enc)
	d.ReleaseCommandEncoder(enc)
	d.ReleaseTextureView(view)
	if cmd == 0 {
		t.Fatalf("Finish failed: %v", d.Fault())
	}
	_ = format
	return cmd
}

func TestOpenWithOptionsWSIAndMultiGPU(t *testing.T) {
	t.Run("compatible_surface_nil_8_vs_6_templates", func(t *testing.T) {
		fakeWSI := newFakeWSIVulkan()
		dev, rep, err := openFakeWSIDevice(t, fakeWSI, OpenOptions{}, true)
		if err != nil {
			t.Fatal(err)
		}
		if len(dev.renderPasses) != 8 || !rep.XlibWSIEnabled || !rep.SwapchainEnabled {
			t.Fatalf("expected 8 templates with WSI enabled, got %d rep=(%v,%v)", len(dev.renderPasses), rep.XlibWSIEnabled, rep.SwapchainEnabled)
		}
		for _, want := range []string{vkExtDebugUtilsName, vkExtValidationFeaturesName, vkKhrSurfaceName, vkKhrXlibSurfaceName} {
			if !slices.Contains(fakeWSI.observedInstExts, want) {
				t.Fatalf("instance exts %v missing %s", fakeWSI.observedInstExts, want)
			}
		}
		if !slices.Equal(fakeWSI.observedDevExts, []string{vkKhrSwapchainName}) {
			t.Fatalf("device exts = %v, want [%s]", fakeWSI.observedDevExts, vkKhrSwapchainName)
		}
		dev.Close()

		// Instance has Xlib WSI, device lacks VK_KHR_swapchain -> 6 templates, no swapchain ext.
		fakeNoDev := newFakeWSIVulkan()
		fakeNoDev.physDevices[2].extensions = nil
		dev2, rep2, err := openFakeWSIDevice(t, fakeNoDev, OpenOptions{}, false)
		if err != nil {
			t.Fatal(err)
		}
		if len(dev2.renderPasses) != 6 || !rep2.XlibWSIEnabled || rep2.SwapchainEnabled {
			t.Fatalf("expected 6 templates without device swapchain, got %d rep=(%v,%v)", len(dev2.renderPasses), rep2.XlibWSIEnabled, rep2.SwapchainEnabled)
		}
		if len(fakeNoDev.observedDevExts) != 0 {
			t.Fatalf("expected empty device exts, got %v", fakeNoDev.observedDevExts)
		}
		dev2.Close()

		// Instance lacks Xlib WSI -> graceful degradation to 6 templates.
		fakeNoInst := newDefaultFakeVulkan()
		dev3, rep3, err := openFakeWSIDevice(t, fakeNoInst, OpenOptions{}, false)
		if err != nil {
			t.Fatal(err)
		}
		if len(dev3.renderPasses) != 6 || rep3.XlibWSIEnabled || rep3.SwapchainEnabled {
			t.Fatalf("expected 6 templates without instance WSI, got %d rep=(%v,%v)", len(dev3.renderPasses), rep3.XlibWSIEnabled, rep3.SwapchainEnabled)
		}
		dev3.Close()
	})

	t.Run("invalid_target_missing_ext_and_lifo_probe_surface_destroy", func(t *testing.T) {
		for _, bad := range []platform.SurfaceTarget{
			{Kind: platform.SurfaceMetalLayer, MetalLayer: 1},
			{Kind: platform.SurfaceXlib, XDisplay: 0, XWindow: 1},
			{Kind: platform.SurfaceXlib, XDisplay: 1, XWindow: 0},
		} {
			fake := newFakeWSIVulkan()
			_, rep, err := openFakeWSIDevice(t, fake, OpenOptions{CompatibleSurface: &bad}, false)
			if st, ok := webgpu.StageOf(err); !ok || st != webgpu.StageSurface || rep.ErrorStage != webgpu.StageSurface {
				t.Fatalf("bad target %+v: stage=(%v,%v) err=%v", bad, st, ok, err)
			}
		}

		fakeNoExt := newDefaultFakeVulkan()
		target := testXlibTarget()
		_, _, err := openFakeWSIDevice(t, fakeNoExt, OpenOptions{CompatibleSurface: &target}, false)
		if st, ok := webgpu.StageOf(err); !ok || st != webgpu.StageSurface {
			t.Fatalf("missing instance WSI ext stage=(%v,%v) err=%v", st, ok, err)
		}

		// Probe surface creation failure returns StageSurface.
		fakeFailSurf := newFakeWSIVulkan()
		fakeFailSurf.failCreateXlibSurface = vkErrorOutOfHostMemory
		_, _, err = openFakeWSIDevice(t, fakeFailSurf, OpenOptions{CompatibleSurface: &target}, false)
		if st, ok := webgpu.StageOf(err); !ok || st != webgpu.StageSurface {
			t.Fatalf("probeSurface create fail stage=(%v,%v) err=%v", st, ok, err)
		}

		// Early exit destroys probeSurface before destroyInstance (LIFO, VUID-00629).
		fakeEarly := newFakeWSIVulkan()
		fakeEarly.failEnumPhys = vkErrorOutOfHostMemory
		_, _, err = openFakeWSIDevice(t, fakeEarly, OpenOptions{CompatibleSurface: &target}, false)
		if st, ok := webgpu.StageOf(err); !ok || st != webgpu.StageAdapter {
			t.Fatalf("early exit stage=(%v,%v) err=%v", st, ok, err)
		}
		ds := slices.Index(fakeEarly.events, "destroySurfaceKHR")
		di := slices.Index(fakeEarly.events, "destroyInstance")
		if ds < 0 || di < 0 || ds > di {
			t.Fatalf("LIFO destroy order violated: events=%v", fakeEarly.events)
		}
	})

	t.Run("multi_gpu_and_multiple_graphics_queue_families", func(t *testing.T) {
		target := testXlibTarget()
		fake := newFakeWSIVulkan()
		// Card 0x33 lacks VK_KHR_swapchain; Card 0x44 has swapchain and only gfx family 1 supports surface.
		fake.physDevices[2].extensions = nil
		fake.physDevices = append(fake.physDevices, fakePhysDevice{
			handle:            0x44,
			name:              "present-gpu",
			apiVersion:        vkAPIVersion12,
			timelineSemaphore: true,
			queueFamilyFlags:  []uint32{vkQueueGraphicsBit, vkQueueGraphicsBit},
			extensions:        []string{vkKhrSwapchainName},
		})
		fake.surfaceSupportFunc = func(phys uintptr, family uint32, _ uint64) (uint32, int32) {
			if phys == 0x44 && family == 1 {
				return vkTrue, vkSuccess
			}
			return 0, vkSuccess
		}
		dev, rep, err := openFakeWSIDevice(t, fake, OpenOptions{CompatibleSurface: &target}, false)
		if err != nil {
			t.Fatal(err)
		}
		defer dev.Close()
		if rep.Selected == nil || rep.Selected.Name != "present-gpu" || fake.observedCreateDevFam != 1 {
			t.Fatalf("selected=%+v queueFamily=%d, want present-gpu family=1", rep.Selected, fake.observedCreateDevFam)
		}

		// All candidates incompatible -> StageAdapter + ErrNoAdapter.
		fakeNone := newFakeWSIVulkan()
		fakeNone.surfaceSupportFunc = func(_ uintptr, _ uint32, _ uint64) (uint32, int32) { return 0, vkSuccess }
		_, _, err = openFakeWSIDevice(t, fakeNone, OpenOptions{CompatibleSurface: &target}, false)
		if st, ok := webgpu.StageOf(err); !ok || st != webgpu.StageAdapter || !errors.Is(err, webgpu.ErrNoAdapter) {
			t.Fatalf("all incompatible stage=(%v,%v) err=%v", st, ok, err)
		}
	})
}

func TestRGBA16FloatRejectionKeepsDeviceHealthy(t *testing.T) {
	dev, _, err := openFakeWSIDevice(t, newDefaultFakeVulkan(), OpenOptions{}, false)
	if err != nil {
		t.Fatal(err)
	}
	defer dev.Close()
	if dev.supportsRGBA16Float {
		t.Fatal("fake device unexpectedly supports RGBA16Float")
	}
	texture := dev.CreateTexture(webgpu.TextureDescriptor{
		Usage:  webgpu.TextureUsageRenderAttachment,
		Size:   webgpu.Extent3D{Width: 1, Height: 1, DepthOrArrayLayers: 1},
		Format: webgpu.TextureFormatRGBA16Float,
	})
	if texture != 0 || dev.Fault() != nil {
		t.Fatalf("RGBA16Float rejection=(%d,%v), want non-destructive rejection", texture, dev.Fault())
	}
	byteTexture := dev.CreateTexture(webgpu.TextureDescriptor{
		Usage:  webgpu.TextureUsageRenderAttachment,
		Size:   webgpu.Extent3D{Width: 1, Height: 1, DepthOrArrayLayers: 1},
		Format: webgpu.TextureFormatRGBA8Unorm,
	})
	if byteTexture == 0 || dev.Fault() != nil {
		t.Fatalf("8-bit texture after RGBA16Float rejection=(%d,%v)", byteTexture, dev.Fault())
	}
	dev.ReleaseTexture(byteTexture)

	const code = "rgba16float_rejection_test_shader"
	registerTestShader(t, code, shaderModuleSpec{
		maxVertexEnd: 3,
		resolveSPIRV: func(stage webgpu.ShaderStage, entry string) ([]uint32, bool) {
			if stage == webgpu.ShaderStageVertex && entry == "vs_main" {
				return testStorageVS, true
			}
			if stage == webgpu.ShaderStageFragment && entry == "fs_main" {
				return testStorageFS, true
			}
			return nil, false
		},
	})
	shader := dev.CreateShaderModule(webgpu.ShaderModuleDescriptor{Code: code})
	layout := dev.CreatePipelineLayout(webgpu.PipelineLayoutDescriptor{})
	if shader == 0 || layout == 0 || dev.Fault() != nil {
		t.Fatalf("pipeline prerequisites=(%d,%d,%v)", shader, layout, dev.Fault())
	}
	defer dev.ReleaseShaderModule(shader)
	defer dev.ReleasePipelineLayout(layout)
	desc := webgpu.RenderPipelineDescriptor{
		Layout: layout, Module: shader, VertexEntry: "vs_main", FragmentEntry: "fs_main",
		Format: webgpu.TextureFormatRGBA16Float, SourceFactor: webgpu.BlendFactorOne, WriteMask: webgpu.ColorWriteAll,
	}
	if pipeline := dev.CreateRenderPipeline(desc); pipeline != 0 || dev.Fault() != nil {
		t.Fatalf("RGBA16Float pipeline rejection=(%d,%v), want non-destructive rejection", pipeline, dev.Fault())
	}
	desc.Format = webgpu.TextureFormatRGBA8Unorm
	pipeline8 := dev.CreateRenderPipeline(desc)
	if pipeline8 == 0 || dev.Fault() != nil {
		t.Fatalf("8-bit pipeline after RGBA16Float rejection=(%d,%v)", pipeline8, dev.Fault())
	}
	dev.ReleaseRenderPipeline(pipeline8)
}

func TestOptionalRGBA16FloatRenderPassInitialization(t *testing.T) {
	const required = vkFormatFeatureSampledImageBit |
		vkFormatFeatureSampledImageFilterLinearBit |
		vkFormatFeatureColorAttachmentBit |
		vkFormatFeatureColorAttachmentBlendBit |
		vkFormatFeatureTransferSrcBit |
		vkFormatFeatureTransferDstBit
	newFake := func() *fakeVulkanState {
		fake := newDefaultFakeVulkan()
		fake.formatFeaturesHook = func(format uint32) uint32 {
			if format == vkFormatR16G16B16A16Sfloat {
				return required
			}
			return vkFormatFeatureSampledImageBit
		}
		return fake
	}
	layouts := [2]uint32{vkImageLayoutColorAttachmentOptimal, vkImageLayoutShaderReadOnlyOptimal}
	countDestroys := func(fake *fakeVulkanState, handle uint64) int {
		count := 0
		for _, destroyed := range fake.destroyedRenderPasses {
			if destroyed == handle {
				count++
			}
		}
		return count
	}

	t.Run("success", func(t *testing.T) {
		fake := newFake()
		dev, _, err := openFakeWSIDevice(t, fake, OpenOptions{}, false)
		if err != nil {
			t.Fatal(err)
		}
		if !dev.supportsRGBA16Float || len(dev.renderPasses) != 8 {
			t.Fatalf("RGBA16Float initialization=(%v,%d), want (true,8)", dev.supportsRGBA16Float, len(dev.renderPasses))
		}
		for _, layout := range layouts {
			key := renderPassKey{format: vkFormatR16G16B16A16Sfloat, finalLayout: layout}
			if _, ok := dev.renderPasses[key]; !ok {
				t.Fatalf("missing render pass %+v", key)
			}
		}
		dev.Close()
		for _, layout := range layouts {
			key := renderPassKey{format: vkFormatR16G16B16A16Sfloat, finalLayout: layout}
			handle := fake.createdRenderPasses[key]
			if handle == 0 || countDestroys(fake, handle) != 1 {
				t.Fatalf("render pass %+v handle=%d destroys=%d, want exactly one", key, handle, countDestroys(fake, handle))
			}
		}
	})

	for _, tc := range []struct {
		name         string
		failedLayout uint32
		result       int32
	}{
		{"first_format_not_supported", vkImageLayoutColorAttachmentOptimal, vkErrorFormatNotSupported},
		{"first_out_of_device_memory", vkImageLayoutColorAttachmentOptimal, vkErrorOutOfDeviceMemory},
		{"second_format_not_supported", vkImageLayoutShaderReadOnlyOptimal, vkErrorFormatNotSupported},
		{"second_out_of_device_memory", vkImageLayoutShaderReadOnlyOptimal, vkErrorOutOfDeviceMemory},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake := newFake()
			fake.createRenderPassHook = func(format, finalLayout uint32) int32 {
				if format == vkFormatR16G16B16A16Sfloat && finalLayout == tc.failedLayout {
					return tc.result
				}
				return vkSuccess
			}
			dev, _, err := openFakeWSIDevice(t, fake, OpenOptions{}, false)
			if err != nil {
				t.Fatalf("optional RGBA16Float initialization blocked 8-bit Open: %v", err)
			}
			if dev.supportsRGBA16Float || len(dev.renderPasses) != 6 || dev.Fault() != nil {
				t.Fatalf("degraded device=(%v,%d,%v), want (false,6,nil)", dev.supportsRGBA16Float, len(dev.renderPasses), dev.Fault())
			}
			for _, layout := range layouts {
				key := renderPassKey{format: vkFormatR16G16B16A16Sfloat, finalLayout: layout}
				if _, ok := dev.renderPasses[key]; ok {
					t.Fatalf("failed initialization left render pass %+v", key)
				}
			}
			created16 := 0
			for key, handle := range fake.createdRenderPasses {
				if key.format != vkFormatR16G16B16A16Sfloat {
					continue
				}
				created16++
				if got := countDestroys(fake, handle); got != 1 {
					t.Fatalf("partially created render pass %+v destroys=%d, want 1", key, got)
				}
			}
			wantCreated := 0
			if tc.failedLayout == vkImageLayoutShaderReadOnlyOptimal {
				wantCreated = 1
			}
			if created16 != wantCreated {
				t.Fatalf("created RGBA16Float render passes=%d, want %d", created16, wantCreated)
			}
			texture8 := dev.CreateTexture(webgpu.TextureDescriptor{
				Usage: webgpu.TextureUsageRenderAttachment, Format: webgpu.TextureFormatRGBA8Unorm,
				Size: webgpu.Extent3D{Width: 1, Height: 1, DepthOrArrayLayers: 1},
			})
			if texture8 == 0 || dev.Fault() != nil {
				t.Fatalf("8-bit texture after optional failure=(%d,%v)", texture8, dev.Fault())
			}
			dev.ReleaseTexture(texture8)
			dev.Close()
		})
	}

	newWaylandHDRFake := func() *fakeVulkanState {
		fake := newFakeWaylandWSIVulkan()
		fake.instanceExts = append(fake.instanceExts, vkExtSwapchainColorspaceName)
		fake.formatFeaturesHook = func(format uint32) uint32 {
			if format == vkFormatR16G16B16A16Sfloat {
				return required
			}
			return vkFormatFeatureSampledImageBit
		}
		return fake
	}
	present16Key := renderPassKey{format: vkFormatR16G16B16A16Sfloat, finalLayout: vkImageLayoutPresentSrcKHR}

	t.Run("wayland_present_template_success_and_destroy", func(t *testing.T) {
		fake := newWaylandHDRFake()
		dev, _, err := openFakeWSIDevice(t, fake, OpenOptions{}, false)
		if err != nil {
			t.Fatal(err)
		}
		if !dev.supportsRGBA16Float || len(dev.renderPasses) != 11 {
			t.Fatalf("RGBA16Float Wayland HDR initialization=(%v,%d), want (true,11)", dev.supportsRGBA16Float, len(dev.renderPasses))
		}
		if dev.renderPasses[present16Key] == 0 {
			t.Fatalf("missing RGBA16Float PresentSrcKHR render pass template")
		}
		dev.Close()
		handle := fake.createdRenderPasses[present16Key]
		if handle == 0 || countDestroys(fake, handle) != 1 {
			t.Fatalf("present render pass handle=%d destroys=%d, want exactly one", handle, countDestroys(fake, handle))
		}
		for _, layout := range layouts {
			key := renderPassKey{format: vkFormatR16G16B16A16Sfloat, finalLayout: layout}
			offHandle := fake.createdRenderPasses[key]
			if offHandle == 0 || countDestroys(fake, offHandle) != 1 {
				t.Fatalf("offscreen render pass %+v handle=%d destroys=%d, want exactly one", key, offHandle, countDestroys(fake, offHandle))
			}
		}
	})

	for _, tc := range []struct {
		name   string
		result int32
	}{
		{"wayland_present_failure_format_not_supported", vkErrorFormatNotSupported},
		{"wayland_present_failure_out_of_device_memory", vkErrorOutOfDeviceMemory},
		{"wayland_present_failure_out_of_host_memory", vkErrorOutOfHostMemory},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake := newWaylandHDRFake()
			fake.createRenderPassHook = func(format, finalLayout uint32) int32 {
				if format == vkFormatR16G16B16A16Sfloat && finalLayout == vkImageLayoutPresentSrcKHR {
					return tc.result
				}
				return vkSuccess
			}
			dev, _, err := openFakeWSIDevice(t, fake, OpenOptions{}, false)
			if err != nil {
				t.Fatalf("optional RGBA16Float present render pass blocked Open: %v", err)
			}
			if !dev.supportsRGBA16Float || len(dev.renderPasses) != 10 || dev.Fault() != nil {
				t.Fatalf("present template failure degraded offscreen RGBA16Float: (%v,%d,%v), want (true,10,nil)",
					dev.supportsRGBA16Float, len(dev.renderPasses), dev.Fault())
			}
			if _, ok := dev.renderPasses[present16Key]; ok {
				t.Fatalf("failed RGBA16Float present render pass left map entry")
			}
			tex16 := dev.CreateTexture(webgpu.TextureDescriptor{
				Usage:  webgpu.TextureUsageRenderAttachment,
				Format: webgpu.TextureFormatRGBA16Float,
				Size:   webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1},
			})
			if tex16 == 0 || dev.Fault() != nil {
				t.Fatalf("offscreen RGBA16Float texture failed after present template failure: (%d,%v)", tex16, dev.Fault())
			}
			dev.ReleaseTexture(tex16)
			dev.Close()
			for _, layout := range layouts {
				key := renderPassKey{format: vkFormatR16G16B16A16Sfloat, finalLayout: layout}
				offHandle := fake.createdRenderPasses[key]
				if offHandle == 0 || countDestroys(fake, offHandle) != 1 {
					t.Fatalf("offscreen render pass %+v handle=%d destroys=%d, want exactly one", key, offHandle, countDestroys(fake, offHandle))
				}
			}
		})
	}

	t.Run("device_lost_propagates_and_destroys_all_templates", func(t *testing.T) {
		lostCases := []struct {
			name         string
			failedLayout uint32
			wantCreated  int
		}{
			{"offscreen_first_layout_device_lost", vkImageLayoutColorAttachmentOptimal, 8},
			{"offscreen_second_layout_device_lost", vkImageLayoutShaderReadOnlyOptimal, 9},
			{"wayland_present_layout_device_lost", vkImageLayoutPresentSrcKHR, 10},
		}
		for _, tc := range lostCases {
			t.Run(tc.name, func(t *testing.T) {
				fake := newWaylandHDRFake()
				fake.createRenderPassHook = func(format, finalLayout uint32) int32 {
					if format == vkFormatR16G16B16A16Sfloat && finalLayout == tc.failedLayout {
						return vkErrorDeviceLost
					}
					return vkSuccess
				}
				dev, _, err := openFakeWSIDevice(t, fake, OpenOptions{}, false)
				if err == nil || dev != nil {
					if dev != nil {
						dev.Close()
					}
					t.Fatalf("%s: expected open failure on VK_ERROR_DEVICE_LOST, got dev=%v err=%v", tc.name, dev, err)
				}
				if len(fake.createdRenderPasses) != tc.wantCreated {
					t.Fatalf("%s: created render passes=%d, want %d", tc.name, len(fake.createdRenderPasses), tc.wantCreated)
				}
				if len(fake.destroyedRenderPasses) != len(fake.createdRenderPasses) {
					t.Fatalf("%s: destroyed render passes=%d, want %d (leak or duplicate destroy)",
						tc.name, len(fake.destroyedRenderPasses), len(fake.createdRenderPasses))
				}
				for key, handle := range fake.createdRenderPasses {
					if got := countDestroys(fake, handle); got != 1 {
						t.Fatalf("%s: render pass %+v handle=%d destroys=%d, want 1", tc.name, key, handle, got)
					}
				}
			})
		}
	})

	t.Run("present_template_capability_gates", func(t *testing.T) {
		gateCases := []struct {
			name     string
			build    func() *fakeVulkanState
			wantLen  int
			want16F  bool
			wantSeen bool
		}{
			{
				name: "xlib_only_with_colorspace_skips_present_16f",
				build: func() *fakeVulkanState {
					fake := newFakeWSIVulkan()
					fake.instanceExts = append(fake.instanceExts, vkExtSwapchainColorspaceName)
					fake.formatFeaturesHook = func(format uint32) uint32 {
						if format == vkFormatR16G16B16A16Sfloat {
							return required
						}
						return vkFormatFeatureSampledImageBit
					}
					return fake
				},
				wantLen: 10,
				want16F: true,
			},
			{
				name: "wayland_without_colorspace_skips_present_16f",
				build: func() *fakeVulkanState {
					fake := newFakeWaylandWSIVulkan()
					fake.formatFeaturesHook = func(format uint32) uint32 {
						if format == vkFormatR16G16B16A16Sfloat {
							return required
						}
						return vkFormatFeatureSampledImageBit
					}
					return fake
				},
				wantLen: 10,
				want16F: true,
			},
			{
				name: "wayland_without_swapchain_skips_present_16f",
				build: func() *fakeVulkanState {
					fake := newWaylandHDRFake()
					fake.physDevices[2].extensions = nil
					return fake
				},
				wantLen: 8,
				want16F: true,
			},
			{
				name: "offscreen_16f_failure_skips_present_16f",
				build: func() *fakeVulkanState {
					fake := newWaylandHDRFake()
					fake.createRenderPassHook = func(format, finalLayout uint32) int32 {
						if format == vkFormatR16G16B16A16Sfloat && finalLayout == vkImageLayoutColorAttachmentOptimal {
							return vkErrorFormatNotSupported
						}
						return vkSuccess
					}
					return fake
				},
				wantLen: 8,
				want16F: false,
			},
		}
		for _, tc := range gateCases {
			t.Run(tc.name, func(t *testing.T) {
				fake := tc.build()
				dev, _, err := openFakeWSIDevice(t, fake, OpenOptions{}, false)
				if err != nil {
					t.Fatal(err)
				}
				if dev.supportsRGBA16Float != tc.want16F || len(dev.renderPasses) != tc.wantLen {
					t.Fatalf("%s: supportsRGBA16Float=%v len=%d, want (%v,%d)",
						tc.name, dev.supportsRGBA16Float, len(dev.renderPasses), tc.want16F, tc.wantLen)
				}
				if _, ok := dev.renderPasses[present16Key]; ok {
					t.Fatalf("%s unexpectedly installed present 16F template", tc.name)
				}
				if _, seen := fake.createdRenderPasses[present16Key]; seen != tc.wantSeen {
					t.Fatalf("%s created present 16F template = %v, want %v", tc.name, seen, tc.wantSeen)
				}
				dev.Close()
			})
		}
	})
}

func TestSurfaceCreateCapsAndConfigure(t *testing.T) {
	t.Run("create_surface_guards_and_support_check", func(t *testing.T) {
		fakeNoWSI := newDefaultFakeVulkan()
		devNoWSI, _, err := openFakeWSIDevice(t, fakeNoWSI, OpenOptions{}, false)
		if err != nil {
			t.Fatal(err)
		}
		defer devNoWSI.Close()
		if h, err := devNoWSI.CreateSurface(testXlibTarget()); h != 0 || err == nil {
			t.Fatalf("CreateSurface without swapchain = (%d, %v)", h, err)
		} else if st, ok := webgpu.StageOf(err); !ok || st != webgpu.StageSurface {
			t.Fatalf("stage=(%v,%v)", st, ok)
		}

		fake := newFakeWSIVulkan()
		dev, _, err := openFakeWSIDevice(t, fake, OpenOptions{}, false)
		if err != nil {
			t.Fatal(err)
		}
		defer dev.Close()

		if h, err := dev.CreateSurface(platform.SurfaceTarget{Kind: platform.SurfaceXlib}); h != 0 || err == nil {
			t.Fatalf("CreateSurface zero handle = (%d, %v)", h, err)
		}
		fake.surfaceSupportFunc = func(_ uintptr, _ uint32, _ uint64) (uint32, int32) { return 0, vkSuccess }
		if h, err := dev.CreateSurface(testXlibTarget()); h != 0 || err == nil {
			t.Fatalf("CreateSurface unsupported queue = (%d, %v)", h, err)
		}
		if fake.destroySurfaceCalls != 1 {
			t.Fatalf("expected failed CreateSurface to destroy vkSurf, calls=%d", fake.destroySurfaceCalls)
		}
		fake.surfaceSupportFunc = nil
		surf, err := dev.CreateSurface(testXlibTarget())
		if err != nil || surf == 0 {
			t.Fatalf("CreateSurface valid failed: (%d, %v)", surf, err)
		}
		dev.ReleaseSurface(surf)
	})

	t.Run("surface_capabilities_filtering_and_errors", func(t *testing.T) {
		fake := newFakeWSIVulkan()
		dev, _, err := openFakeWSIDevice(t, fake, OpenOptions{}, false)
		if err != nil {
			t.Fatal(err)
		}
		defer dev.Close()
		surf, err := dev.CreateSurface(testXlibTarget())
		if err != nil {
			t.Fatal(err)
		}
		defer dev.ReleaseSurface(surf)

		// Non-SRGB ignored; VK_FORMAT_UNDEFINED falls back to BGRA8Unorm.
		fake.surfaceFormats = []vkSurfaceFormatKHR{
			{format: vkFormatR8G8B8A8Unorm, colorSpace: 99},
			{format: vkFormatUndefined, colorSpace: vkColorSpaceSRGBNonlinearKHR},
		}
		fake.surfaceCaps.supportedCompositeAlpha = vkCompositeAlphaOpaqueBitKHR | vkCompositeAlphaInheritBitKHR
		caps := dev.SurfaceCapabilities(surf)
		if fake.presentModesCalls == 0 || !slices.Equal(caps.Formats, []webgpu.TextureFormat{webgpu.TextureFormatBGRA8Unorm}) ||
			!slices.Equal(caps.AlphaModes, []webgpu.AlphaMode{webgpu.AlphaModeAuto, webgpu.AlphaModeOpaque}) {
			t.Fatalf("unexpected caps=%+v presentModesCalls=%d", caps, fake.presentModesCalls)
		}

		// Opaque only.
		fake.surfaceCaps.supportedCompositeAlpha = vkCompositeAlphaOpaqueBitKHR
		caps = dev.SurfaceCapabilities(surf)
		if !slices.Equal(caps.AlphaModes, []webgpu.AlphaMode{webgpu.AlphaModeAuto, webgpu.AlphaModeOpaque}) {
			t.Fatalf("opaque-only alphaModes=%v", caps.AlphaModes)
		}
		// Inherit only (no OPAQUE/PRE_MULTIPLIED/POST_MULTIPLIED): Auto maps to INHERIT, Opaque rejected.
		fake.surfaceCaps.supportedCompositeAlpha = vkCompositeAlphaInheritBitKHR
		caps = dev.SurfaceCapabilities(surf)
		if !slices.Equal(caps.AlphaModes, []webgpu.AlphaMode{webgpu.AlphaModeAuto}) {
			t.Fatalf("inherit-only alphaModes=%v, want [Auto]", caps.AlphaModes)
		}
		fake.surfaceFormats = []vkSurfaceFormatKHR{
			{format: vkFormatB8G8R8A8Unorm, colorSpace: vkColorSpaceSRGBNonlinearKHR},
		}
		fake.surfaceCaps.currentExtent = vkExtent2D{width: 32, height: 32}
		fake.observedSwapchainInfos = nil
		dev.ConfigureSurface(surf, webgpu.SurfaceConfiguration{
			Format: webgpu.TextureFormatBGRA8Unorm, Usage: webgpu.TextureUsageRenderAttachment, Width: 32, Height: 32, AlphaMode: webgpu.AlphaModeAuto,
		})
		if dev.Fault() != nil || len(fake.observedSwapchainInfos) != 1 || fake.observedSwapchainInfos[0].compositeAlpha != vkCompositeAlphaInheritBitKHR {
			t.Fatalf("inherit-only ConfigureSurface(Auto) failed: fault=%v infos=%+v", dev.Fault(), fake.observedSwapchainInfos)
		}
		dev.ConfigureSurface(surf, webgpu.SurfaceConfiguration{
			Format: webgpu.TextureFormatBGRA8Unorm, Usage: webgpu.TextureUsageRenderAttachment, Width: 32, Height: 32, AlphaMode: webgpu.AlphaModeOpaque,
		})
		if dev.Fault() == nil {
			t.Fatal("expected failValidation for AlphaModeOpaque on inherit-only surface")
		}
		resetDeviceHealthyForTest(dev)
		dev.UnconfigureSurface(surf)
		// Neither opaque nor inherit -> zero caps.
		fake.surfaceCaps.supportedCompositeAlpha = 0
		if got := dev.SurfaceCapabilities(surf); got.Formats != nil {
			t.Fatalf("expected nil caps without opaque/inherit, got %+v", got)
		}
		fake.surfaceCaps.supportedCompositeAlpha = vkCompositeAlphaOpaqueBitKHR

		// Missing color attachment usage or FIFO present mode -> zero caps.
		fake.surfaceCaps.supportedUsageFlags = vkImageUsageTransferSrcBit
		if got := dev.SurfaceCapabilities(surf); got.Formats != nil {
			t.Fatalf("expected nil caps without COLOR_ATTACHMENT, got %+v", got)
		}
		fake.surfaceCaps.supportedUsageFlags = vkImageUsageColorAttachmentBit
		fake.surfacePresentModes = []uint32{0}
		if got := dev.SurfaceCapabilities(surf); got.Formats != nil {
			t.Fatalf("expected nil caps without FIFO, got %+v", got)
		}
		fake.surfacePresentModes = []uint32{vkPresentModeFIFOKHR}

		// SURFACE_LOST -> surfaceLost with 0 fault.
		fake.failSurfaceModes = vkErrorSurfaceLostKHR
		if got := dev.SurfaceCapabilities(surf); got.Formats != nil || dev.Fault() != nil {
			t.Fatalf("SURFACE_LOST caps=%+v fault=%v", got, dev.Fault())
		}
		s := dev.handles[uint64(surf)].(*surfaceRes)
		if s.state != surfaceLost {
			t.Fatalf("state=%d, want surfaceLost", s.state)
		}
		// Configure on surfaceLost is a 0-fault noop.
		dev.ConfigureSurface(surf, webgpu.SurfaceConfiguration{
			Format: webgpu.TextureFormatBGRA8Unorm, Usage: webgpu.TextureUsageRenderAttachment, Width: 64, Height: 64,
		})
		if dev.Fault() != nil || s.state != surfaceLost {
			t.Fatalf("Configure on lost: fault=%v state=%d", dev.Fault(), s.state)
		}

		// DEVICE_LOST during present modes query latches DeviceLost.
		fake.failSurfaceModes = vkErrorDeviceLost
		s.state = surfaceUnconfigured
		_ = dev.SurfaceCapabilities(surf)
		if !dev.DeviceLost() {
			t.Fatal("expected DeviceLost from SurfaceCapabilities present modes")
		}
	})

	t.Run("configure_validation_resize_retire_and_races", func(t *testing.T) {
		fake := newFakeWSIVulkan()
		dev, _, err := openFakeWSIDevice(t, fake, OpenOptions{}, false)
		if err != nil {
			t.Fatal(err)
		}
		defer dev.Close()
		surf, err := dev.CreateSurface(testXlibTarget())
		if err != nil {
			t.Fatal(err)
		}
		defer dev.ReleaseSurface(surf)
		s := dev.handles[uint64(surf)].(*surfaceRes)

		// 0x0 arg -> failValidation.
		dev.ConfigureSurface(surf, webgpu.SurfaceConfiguration{
			Format: webgpu.TextureFormatBGRA8Unorm, Usage: webgpu.TextureUsageRenderAttachment, Width: 0, Height: 64,
		})
		if dev.Fault() == nil {
			t.Fatal("expected failValidation for 0x64 configure")
		}
		resetDeviceHealthyForTest(dev)

		// Invalid usage (missing RenderAttachment, disallowed CopyDestination, unsupported driver flag).
		for _, u := range []webgpu.TextureUsage{
			webgpu.TextureUsageCopySource,
			webgpu.TextureUsageRenderAttachment | webgpu.TextureUsageCopyDestination,
		} {
			dev.ConfigureSurface(surf, webgpu.SurfaceConfiguration{
				Format: webgpu.TextureFormatBGRA8Unorm, Usage: u, Width: 64, Height: 64,
			})
			if dev.Fault() == nil {
				t.Fatalf("expected failValidation for usage %#x", u)
			}
			resetDeviceHealthyForTest(dev)
		}
		fake.surfaceCaps.supportedUsageFlags = vkImageUsageColorAttachmentBit
		dev.ConfigureSurface(surf, webgpu.SurfaceConfiguration{
			Format: webgpu.TextureFormatBGRA8Unorm,
			Usage:  webgpu.TextureUsageRenderAttachment | webgpu.TextureUsageCopySource,
			Width:  64, Height: 64,
		})
		if dev.Fault() == nil {
			t.Fatal("expected failValidation when usage exceeds supportedUsageFlags")
		}
		resetDeviceHealthyForTest(dev)
		fake.surfaceCaps.supportedUsageFlags = vkImageUsageColorAttachmentBit | vkImageUsageTransferSrcBit | vkImageUsageSampledBit

		// Initial valid configure with enlarged extent (actual >= cfg) builds at actual extent and oldSwapchain=0.
		fake.surfaceCaps.currentExtent = vkExtent2D{width: 120, height: 90}
		dev.ConfigureSurface(surf, webgpu.SurfaceConfiguration{
			Format: webgpu.TextureFormatBGRA8Unorm, Usage: webgpu.TextureUsageRenderAttachment, Width: 100, Height: 80, AlphaMode: webgpu.AlphaModeAuto,
		})
		if dev.Fault() != nil || s.state != surfaceReady || s.activeBundle == nil ||
			s.activeBundle.width != 120 || s.activeBundle.height != 90 || fake.observedSwapchainInfos[0].oldSwapchain != 0 {
			t.Fatalf("enlarged configure failed: fault=%v state=%d bundle=%+v infos=%+v", dev.Fault(), s.state, s.activeBundle, fake.observedSwapchainInfos)
		}
		oldGen := s.configGen

		// Caps 0x0 retires old bundle, persists new cfg & bumps configGen, enters surfaceMinimized (0 fault).
		fake.surfaceCaps.currentExtent = vkExtent2D{width: 0, height: 0}
		dev.ConfigureSurface(surf, webgpu.SurfaceConfiguration{
			Format: webgpu.TextureFormatRGBA8Unorm, Usage: webgpu.TextureUsageRenderAttachment, Width: 200, Height: 150, AlphaMode: webgpu.AlphaModeOpaque,
		})
		if dev.Fault() != nil || s.state != surfaceMinimized || s.activeBundle != nil ||
			!s.configured || s.cfgWidth != 200 || s.cfgHeight != 150 || s.cfgFormat != webgpu.TextureFormatRGBA8Unorm || s.configGen != oldGen+1 ||
			fake.destroySwapchainCalls != 1 {
			t.Fatalf("0x0 caps configure mismatch: fault=%v state=%d bundle=%v cfg=%dx%d gen=%d/%d destroySC=%d",
				dev.Fault(), s.state, s.activeBundle, s.cfgWidth, s.cfgHeight, s.configGen, oldGen+1, fake.destroySwapchainCalls)
		}

		// Rebuild, then shrink single dim -> retires old bundle, persists new cfg, enters surfaceNeedRecreate (0 fault).
		fake.surfaceCaps.currentExtent = vkExtent2D{width: 200, height: 150}
		dev.ConfigureSurface(surf, webgpu.SurfaceConfiguration{
			Format: webgpu.TextureFormatRGBA8Unorm, Usage: webgpu.TextureUsageRenderAttachment, Width: 200, Height: 150, AlphaMode: webgpu.AlphaModeOpaque,
		})
		if s.state != surfaceReady || s.activeBundle == nil {
			t.Fatalf("expected ready before shrink test, state=%d", s.state)
		}
		oldGen = s.configGen
		fake.surfaceCaps.currentExtent = vkExtent2D{width: 300, height: 100}
		dev.ConfigureSurface(surf, webgpu.SurfaceConfiguration{
			Format: webgpu.TextureFormatBGRA8Unorm, Usage: webgpu.TextureUsageRenderAttachment, Width: 250, Height: 180, AlphaMode: webgpu.AlphaModeOpaque,
		})
		if dev.Fault() != nil || s.state != surfaceNeedRecreate || s.activeBundle != nil ||
			s.cfgWidth != 250 || s.cfgHeight != 180 || s.cfgFormat != webgpu.TextureFormatBGRA8Unorm || s.configGen != oldGen+1 ||
			fake.destroySwapchainCalls != 2 {
			t.Fatalf("single-dim shrink mismatch: fault=%v state=%d bundle=%v cfg=%dx%d gen=%d destroySC=%d",
				dev.Fault(), s.state, s.activeBundle, s.cfgWidth, s.cfgHeight, s.configGen, fake.destroySwapchainCalls)
		}

		// CreateSwapchainKHR race: OUT_OF_DATE -> NeedRecreate (0 fault), SURFACE_LOST -> Lost (0 fault).
		fake.surfaceCaps.currentExtent = vkExtent2D{width: 250, height: 180}
		fake.failCreateSwapchain = vkErrorOutOfDateKHR
		dev.ConfigureSurface(surf, webgpu.SurfaceConfiguration{
			Format: webgpu.TextureFormatBGRA8Unorm, Usage: webgpu.TextureUsageRenderAttachment, Width: 250, Height: 180,
		})
		if dev.Fault() != nil || s.state != surfaceNeedRecreate {
			t.Fatalf("OUT_OF_DATE race: fault=%v state=%d", dev.Fault(), s.state)
		}
		fake.failCreateSwapchain = vkErrorSurfaceLostKHR
		dev.ConfigureSurface(surf, webgpu.SurfaceConfiguration{
			Format: webgpu.TextureFormatBGRA8Unorm, Usage: webgpu.TextureUsageRenderAttachment, Width: 250, Height: 180,
		})
		if dev.Fault() != nil || s.state != surfaceLost {
			t.Fatalf("SURFACE_LOST race: fault=%v state=%d", dev.Fault(), s.state)
		}

		// D4641 same-shape reconfigure with degraded caps degrades only this surface to surfaceLost (0 fault);
		// mismatched shape still calls failValidation.
		fake.failCreateSwapchain = vkSuccess
		s.state = surfaceUnconfigured
		fake.surfaceCaps.supportedUsageFlags = vkImageUsageColorAttachmentBit | vkImageUsageTransferSrcBit
		dev.ConfigureSurface(surf, webgpu.SurfaceConfiguration{
			Format: webgpu.TextureFormatBGRA8Unorm, Usage: webgpu.TextureUsageRenderAttachment | webgpu.TextureUsageCopySource, Width: 64, Height: 64, AlphaMode: webgpu.AlphaModeOpaque,
		})
		if dev.Fault() != nil || s.state != surfaceReady || s.activeBundle == nil {
			t.Fatalf("pre-degrade configure failed: fault=%v state=%d bundle=%v", dev.Fault(), s.state, s.activeBundle)
		}
		fake.surfaceCaps.supportedUsageFlags = vkImageUsageColorAttachmentBit
		dev.ConfigureSurface(surf, webgpu.SurfaceConfiguration{
			Format: webgpu.TextureFormatBGRA8Unorm, Usage: webgpu.TextureUsageRenderAttachment | webgpu.TextureUsageCopySource, Width: 96, Height: 72, AlphaMode: webgpu.AlphaModeOpaque,
		})
		if dev.Fault() != nil || dev.DeviceLost() || s.state != surfaceLost || s.activeBundle != nil {
			t.Fatalf("same-shape degraded caps must mark surfaceLost without device fault: fault=%v lost=%v state=%d bundle=%v",
				dev.Fault(), dev.DeviceLost(), s.state, s.activeBundle)
		}
		s.state = surfaceUnconfigured
		dev.ConfigureSurface(surf, webgpu.SurfaceConfiguration{
			Format: webgpu.TextureFormatRGBA8Unorm, Usage: webgpu.TextureUsageRenderAttachment | webgpu.TextureUsageCopySource, Width: 96, Height: 72, AlphaMode: webgpu.AlphaModeOpaque,
		})
		if dev.Fault() == nil {
			t.Fatal("different-shape degraded caps must still call failValidation")
		}
	})
}

func TestCurrentTextureRecoveryAcquireSlotsAndDetachedGuards(t *testing.T) {
	t.Run("recovery_from_minimized_and_need_recreate", func(t *testing.T) {
		fake := newFakeWSIVulkan()
		dev, _, err := openFakeWSIDevice(t, fake, OpenOptions{}, false)
		if err != nil {
			t.Fatal(err)
		}
		defer dev.Close()
		surf, err := dev.CreateSurface(testXlibTarget())
		if err != nil {
			t.Fatal(err)
		}
		defer dev.ReleaseSurface(surf)
		s := dev.handles[uint64(surf)].(*surfaceRes)

		// Unconfigured -> Error.
		if tex, st := dev.CurrentTexture(surf); tex != 0 || st != webgpu.SurfaceStatusError {
			t.Fatalf("unconfigured CurrentTexture = (%d, %d)", tex, st)
		}

		// Enter Minimized with new cfg 320x240.
		fake.surfaceCaps.currentExtent = vkExtent2D{width: 0, height: 0}
		dev.ConfigureSurface(surf, webgpu.SurfaceConfiguration{
			Format: webgpu.TextureFormatBGRA8Unorm, Usage: webgpu.TextureUsageRenderAttachment, Width: 320, Height: 240,
		})
		if tex, st := dev.CurrentTexture(surf); tex != 0 || st != webgpu.SurfaceStatusOccluded || dev.Fault() != nil {
			t.Fatalf("still 0x0 = (%d, %d, fault=%v)", tex, st, dev.Fault())
		}

		// Still shrunk -> Timeout (0 fault).
		fake.surfaceCaps.currentExtent = vkExtent2D{width: 320, height: 120}
		if tex, st := dev.CurrentTexture(surf); tex != 0 || st != webgpu.SurfaceStatusTimeout || dev.Fault() != nil || s.state != surfaceNeedRecreate {
			t.Fatalf("still shrunk = (%d, %d, state=%d, fault=%v)", tex, st, s.state, dev.Fault())
		}

		// Rebuild race OUT_OF_DATE -> Outdated (0 fault).
		fake.surfaceCaps.currentExtent = vkExtent2D{width: 320, height: 240}
		fake.failCreateSwapchain = vkErrorOutOfDateKHR
		if tex, st := dev.CurrentTexture(surf); tex != 0 || st != webgpu.SurfaceStatusOutdated || dev.Fault() != nil || s.state != surfaceNeedRecreate {
			t.Fatalf("recovery OUT_OF_DATE = (%d, %d, state=%d, fault=%v)", tex, st, s.state, dev.Fault())
		}

		// Restore size -> recovers and acquires at 320x240.
		fake.failCreateSwapchain = vkSuccess
		tex, st := dev.CurrentTexture(surf)
		if tex == 0 || st != webgpu.SurfaceStatusOptimal || s.activeBundle.width != 320 || s.activeBundle.height != 240 {
			t.Fatalf("recovery acquire = (%d, %d, bundle=%+v)", tex, st, s.activeBundle)
		}
		// Re-entrant CurrentTexture while s.acquired != nil -> Error.
		if tex2, st2 := dev.CurrentTexture(surf); tex2 != 0 || st2 != webgpu.SurfaceStatusError {
			t.Fatalf("re-entrant CurrentTexture = (%d, %d)", tex2, st2)
		}
		dev.ReleaseTexture(tex) // Path A

		// Recovery race SURFACE_LOST -> Lost (0 fault), subsequent CurrentTexture -> Lost (0 fault).
		fake.failCreateSwapchain = vkErrorSurfaceLostKHR
		if tex, st := dev.CurrentTexture(surf); tex != 0 || st != webgpu.SurfaceStatusLost || dev.Fault() != nil || s.state != surfaceLost {
			t.Fatalf("recovery SURFACE_LOST = (%d, %d, state=%d, fault=%v)", tex, st, s.state, dev.Fault())
		}
		if tex, st := dev.CurrentTexture(surf); tex != 0 || st != webgpu.SurfaceStatusLost || dev.Fault() != nil {
			t.Fatalf("lost CurrentTexture = (%d, %d, fault=%v)", tex, st, dev.Fault())
		}
	})

	t.Run("recovery_caps_mismatch_returns_lost_without_faulting_device", func(t *testing.T) {
		cases := []struct {
			name   string
			mutate func(f *fakeVulkanState)
		}{
			{
				name:   "missing_fifo",
				mutate: func(f *fakeVulkanState) { f.surfacePresentModes = []uint32{0} },
			},
			{
				name: "missing_format",
				mutate: func(f *fakeVulkanState) {
					f.surfaceFormats = []vkSurfaceFormatKHR{{format: vkFormatR8G8B8A8Unorm, colorSpace: vkColorSpaceSRGBNonlinearKHR}}
				},
			},
			{
				name:   "missing_usage",
				mutate: func(f *fakeVulkanState) { f.surfaceCaps.supportedUsageFlags = vkImageUsageColorAttachmentBit },
			},
			{
				name:   "missing_alpha",
				mutate: func(f *fakeVulkanState) { f.surfaceCaps.supportedCompositeAlpha = vkCompositeAlphaInheritBitKHR },
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				fake := newFakeWSIVulkan()
				dev, _, err := openFakeWSIDevice(t, fake, OpenOptions{}, false)
				if err != nil {
					t.Fatal(err)
				}
				defer dev.Close()
				surf, err := dev.CreateSurface(testXlibTarget())
				if err != nil {
					t.Fatal(err)
				}
				defer dev.ReleaseSurface(surf)
				fake.surfaceCaps.currentExtent = vkExtent2D{width: 64, height: 64}
				dev.ConfigureSurface(surf, webgpu.SurfaceConfiguration{
					Format:    webgpu.TextureFormatBGRA8Unorm,
					Usage:     webgpu.TextureUsageRenderAttachment | webgpu.TextureUsageCopySource,
					Width:     64,
					Height:    64,
					AlphaMode: webgpu.AlphaModeOpaque,
				})
				s := dev.handles[uint64(surf)].(*surfaceRes)
				if s.state != surfaceReady || s.activeBundle == nil {
					t.Fatalf("expected ready before recovery mismatch test, state=%d", s.state)
				}
				s.state = surfaceNeedRecreate
				tc.mutate(fake)
				tex, st := dev.CurrentTexture(surf)
				if tex != 0 || st != webgpu.SurfaceStatusLost || s.state != surfaceLost || s.activeBundle != nil {
					t.Fatalf("%s: got (tex=%d st=%d state=%d bundle=%v), want Lost without bundle", tc.name, tex, st, s.state, s.activeBundle)
				}
				if dev.Fault() != nil || dev.DeviceLost() {
					t.Fatalf("%s poisoned device: fault=%v lost=%v", tc.name, dev.Fault(), dev.DeviceLost())
				}
			})
		}
	})

	t.Run("acquire_slot_reset_order_path_a_wait_recheck_and_oob_index", func(t *testing.T) {
		fake := newFakeWSIVulkan()
		fake.semManual = true
		dev, _, err := openFakeWSIDevice(t, fake, OpenOptions{MaxInFlight: 2}, false)
		if err != nil {
			t.Fatal(err)
		}
		defer dev.Close()
		surf, err := dev.CreateSurface(testXlibTarget())
		if err != nil {
			t.Fatal(err)
		}
		defer dev.ReleaseSurface(surf)
		dev.ConfigureSurface(surf, webgpu.SurfaceConfiguration{
			Format: webgpu.TextureFormatBGRA8Unorm, Usage: webgpu.TextureUsageRenderAttachment, Width: 64, Height: 64,
		})
		s := dev.handles[uint64(surf)].(*surfaceRes)
		bundle := s.activeBundle

		// 1. Out-of-bounds imageIndex leaves fenceArmed=true, waitSeq=0, sets NeedRecreate.
		fake.acquireImageIdx = 99
		if tex, st := dev.CurrentTexture(surf); tex != 0 || st != webgpu.SurfaceStatusError || s.state != surfaceNeedRecreate || !bundle.acquireSlots[0].fenceArmed || bundle.acquireSlots[0].waitSeq != 0 {
			t.Fatalf("OOB index: tex=%d st=%d state=%d slot=%+v", tex, st, s.state, bundle.acquireSlots[0])
		}
		resetDeviceHealthyForTest(dev)
		fake.acquireImageIdx = 0
		s.state = surfaceReady

		// 2. Fill all remaining slots with fenceArmed && waitSeq == 0 -> NeedRecreate (Outdated).
		for i := 1; i < len(bundle.acquireSlots); i++ {
			bundle.acquireSlots[i].fenceArmed = true
			bundle.acquireSlots[i].waitSeq = 0
		}
		if tex, st := dev.CurrentTexture(surf); tex != 0 || st != webgpu.SurfaceStatusOutdated || s.state != surfaceNeedRecreate {
			t.Fatalf("all Path A slots: tex=%d st=%d state=%d", tex, st, s.state)
		}

		// 3. Reset slot 0 to completed waitSeq, verify vkResetFences failure aborts before acquire.
		s.state = surfaceReady
		bundle.acquireSlots[0].waitSeq = 1
		dev.timeline.completedSeq.Store(1)
		fake.failResetFences = vkErrorOutOfHostMemory
		acqBefore := fake.acquireCalls
		if tex, st := dev.CurrentTexture(surf); tex != 0 || st != webgpu.SurfaceStatusError || fake.acquireCalls != acqBefore || s.state != surfaceNeedRecreate {
			t.Fatalf("resetFences fail: tex=%d st=%d acq=%d/%d state=%d", tex, st, fake.acquireCalls, acqBefore, s.state)
		}
		resetDeviceHealthyForTest(dev)
		fake.failResetFences = vkSuccess
		s.state = surfaceReady

		// 4. resetFences clears fenceArmed before acquire; Acquire TIMEOUT keeps fenceArmed=false so next call skips waitForFences.
		fake.failAcquireNextImage = vkTimeout
		if tex, st := dev.CurrentTexture(surf); tex != 0 || st != webgpu.SurfaceStatusTimeout || bundle.acquireSlots[0].fenceArmed {
			t.Fatalf("acquire timeout after reset: tex=%d st=%d armed=%v", tex, st, bundle.acquireSlots[0].fenceArmed)
		}
		waitBefore := fake.waitForFencesCalls
		fake.failAcquireNextImage = vkSuboptimalKHR
		tex, st := dev.CurrentTexture(surf)
		if tex == 0 || st != webgpu.SurfaceStatusSuboptimal || fake.waitForFencesCalls != waitBefore {
			t.Fatalf("next acquire skipped waitForFences mismatch: tex=%d st=%d waits=%d/%d", tex, st, fake.waitForFencesCalls, waitBefore)
		}
		dev.ReleaseTexture(tex)
		// Acquire OUT_OF_DATE and SURFACE_LOST (0 fault) using clean slots.
		s.state = surfaceReady
		bundle.acquireSlots[0].fenceArmed = false
		bundle.acquireSlots[0].waitSeq = 0
		fake.failAcquireNextImage = vkErrorOutOfDateKHR
		if tex, st := dev.CurrentTexture(surf); tex != 0 || st != webgpu.SurfaceStatusOutdated || s.state != surfaceNeedRecreate || dev.Fault() != nil {
			t.Fatalf("acquire OUT_OF_DATE: tex=%d st=%d state=%d fault=%v", tex, st, s.state, dev.Fault())
		}
		s.state = surfaceReady
		bundle.acquireSlots[0].fenceArmed = false
		bundle.acquireSlots[0].waitSeq = 0
		fake.failAcquireNextImage = vkErrorSurfaceLostKHR
		if tex, st := dev.CurrentTexture(surf); tex != 0 || st != webgpu.SurfaceStatusLost || s.state != surfaceLost || dev.Fault() != nil {
			t.Fatalf("acquire SURFACE_LOST: tex=%d st=%d state=%d fault=%v", tex, st, s.state, dev.Fault())
		}
		fake.failAcquireNextImage = vkSuccess
		s.state = surfaceReady

		// 4b. Normal waitForSeq success path (unblocks once CompletedSeq advances).
		for i := range bundle.acquireSlots {
			bundle.acquireSlots[i].fenceArmed = true
			bundle.acquireSlots[i].waitSeq = uint64(5 + i)
		}
		dev.timeline.completedSeq.Store(0)
		go func() {
			time.Sleep(10 * time.Millisecond)
			dev.advanceCompletedSeqIfHealthy(5)
			dev.broadcastWaiters()
		}()
		texWait, stWait := dev.CurrentTexture(surf)
		if texWait == 0 || stWait != webgpu.SurfaceStatusOptimal {
			t.Fatalf("waitForSeq normal acquire failed: tex=%d st=%d", texWait, stWait)
		}
		dev.ReleaseTexture(texWait)
		s.state = surfaceReady

		// 4c. waitForSeq recheck rejects mutated configGen during unlock.
		for i := range bundle.acquireSlots {
			bundle.acquireSlots[i].fenceArmed = true
			bundle.acquireSlots[i].waitSeq = uint64(20 + i)
		}
		go func() {
			time.Sleep(10 * time.Millisecond)
			dev.mu.Lock()
			s.configGen++
			dev.mu.Unlock()
			dev.advanceCompletedSeqIfHealthy(20)
			dev.broadcastWaiters()
		}()
		if texGen, stGen := dev.CurrentTexture(surf); texGen != 0 || stGen != webgpu.SurfaceStatusError {
			t.Fatalf("waitForSeq configGen mismatch must reject: tex=%d st=%d", texGen, stGen)
		}

		// 5. Force waitForSeq path and trigger completerFaulted wakeup -> waitSeq > CompletedSeq rejected (VUID-01779).
		s.state = surfaceReady
		for i := range bundle.acquireSlots {
			bundle.acquireSlots[i].fenceArmed = true
			bundle.acquireSlots[i].waitSeq = uint64(30 + i)
		}
		go func() {
			time.Sleep(15 * time.Millisecond)
			dev.latchAndNotifyCompleterFault(errors.New("simulated completer fault"))
		}()
		if tex, st := dev.CurrentTexture(surf); tex != 0 || st != webgpu.SurfaceStatusError {
			t.Fatalf("completerFaulted wakeup must abort acquire: tex=%d st=%d", tex, st)
		}
	})

	t.Run("detached_and_view_unbind_guards_all_entrypoints", func(t *testing.T) {
		fake := newFakeWSIVulkan()
		dev, _, err := openFakeWSIDevice(t, fake, OpenOptions{}, false)
		if err != nil {
			t.Fatal(err)
		}
		defer dev.Close()
		surf, err := dev.CreateSurface(testXlibTarget())
		if err != nil {
			t.Fatal(err)
		}
		defer dev.ReleaseSurface(surf)
		dev.ConfigureSurface(surf, webgpu.SurfaceConfiguration{
			Format: webgpu.TextureFormatBGRA8Unorm,
			Usage:  webgpu.TextureUsageRenderAttachment | webgpu.TextureUsageCopySource | webgpu.TextureUsageTextureBinding,
			Width:  64, Height: 64,
		})
		tex, st := dev.CurrentTexture(surf)
		if tex == 0 || st != webgpu.SurfaceStatusOptimal {
			t.Fatalf("CurrentTexture = (%d, %d)", tex, st)
		}
		texPtr := dev.handles[uint64(tex)].(*imageRes)
		view := dev.CreateTextureView(tex)
		bgl := dev.CreateBindGroupLayout(webgpu.BindGroupLayoutDescriptor{
			EntryCount: 1,
			Entries: [4]webgpu.BindGroupLayoutEntry{
				{Binding: 0, Visibility: webgpu.ShaderStageFragment, TextureSample: webgpu.TextureSampleFloat},
			},
		})
		bg := dev.CreateBindGroup(webgpu.BindGroupDescriptor{
			Layout:     bgl,
			EntryCount: 1,
			Entries:    [4]webgpu.BindGroupEntry{{Binding: 0, TextureView: view}},
		})
		// Retire bundle while view/bg still exist -> bidirectional unbind clears tv.vkView and bundle.views.
		s := dev.handles[uint64(surf)].(*surfaceRes)
		bundle := s.activeBundle
		tv := dev.handles[uint64(view)].(*imageViewRes)
		if len(bundle.views) != 1 || tv.swapchainBundle != bundle {
			t.Fatalf("expected view registered in bundle.views")
		}
		dev.UnconfigureSurface(surf)
		if len(bundle.views) != 0 || tv.vkView != 0 || tv.swapchainBundle != nil || !texPtr.detached || texPtr.vkImg != 0 {
			t.Fatalf("unbind incomplete: views=%d tv=(%d,%v) tex=(%v,%d)", len(bundle.views), tv.vkView, tv.swapchainBundle, texPtr.detached, texPtr.vkImg)
		}
		// imageRes.destroyLocked guard never calls vkDestroyImage for swapchain textures even if vkImg != 0.
		destroyImgBefore := fake.destroyImageCalls
		texPtr.vkImg = 0xdead
		texPtr.destroyLocked(dev)
		texPtr.vkImg = 0
		if fake.destroyImageCalls != destroyImgBefore {
			t.Fatalf("swapchain imageRes.destroyLocked called vkDestroyImage!")
		}

		// Every entry point rejects detached texture / zero vkView.
		checkFault := func(name string, fn func()) {
			t.Helper()
			resetDeviceHealthyForTest(dev)
			fn()
			if dev.Fault() == nil {
				t.Fatalf("%s accepted detached texture/view", name)
			}
		}
		checkFault("CreateTextureView", func() { _ = dev.CreateTextureView(tex) })
		checkFault("CreateBindGroup", func() {
			_ = dev.CreateBindGroup(webgpu.BindGroupDescriptor{
				Layout:     bgl,
				EntryCount: 1,
				Entries:    [4]webgpu.BindGroupEntry{{Binding: 0, TextureView: view}},
			})
		})
		checkFault("WriteTexture", func() {
			dev.WriteTexture(webgpu.TextureCopy{Texture: tex}, make([]byte, 4), webgpu.TextureDataLayout{}, webgpu.Extent3D{Width: 1, Height: 1, DepthOrArrayLayers: 1})
		})
		checkFault("CopyTextureToBuffer", func() {
			dst := dev.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageCopyDestination | webgpu.BufferUsageMapRead, Size: 256})
			enc := dev.CreateCommandEncoder()
			dev.CopyTextureToBuffer(enc, webgpu.TextureCopy{Texture: tex}, webgpu.BufferCopy{Buffer: dst, Layout: webgpu.TextureDataLayout{BytesPerRow: 256}}, webgpu.Extent3D{Width: 1, Height: 1, DepthOrArrayLayers: 1})
			dev.ReleaseCommandEncoder(enc)
			dev.ReleaseBuffer(dst)
		})
		checkFault("CopyTextureToTexture", func() {
			dst := dev.CreateTexture(webgpu.TextureDescriptor{Usage: webgpu.TextureUsageCopyDestination, Size: webgpu.Extent3D{Width: 64, Height: 64, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatBGRA8Unorm})
			enc := dev.CreateCommandEncoder()
			dev.CopyTextureToTexture(enc, webgpu.TextureCopy{Texture: tex}, webgpu.TextureCopy{Texture: dst}, webgpu.Extent3D{Width: 1, Height: 1, DepthOrArrayLayers: 1})
			dev.ReleaseCommandEncoder(enc)
			dev.ReleaseTexture(dst)
		})
		checkFault("BeginRenderPass", func() {
			enc := dev.CreateCommandEncoder()
			_ = dev.BeginRenderPass(enc, webgpu.RenderPassDescriptor{ColorAttachment: webgpu.RenderPassColorAttachment{View: view}})
			dev.ReleaseCommandEncoder(enc)
		})
		checkFault("SetBindGroup", func() {
			off := dev.CreateTexture(webgpu.TextureDescriptor{Usage: webgpu.TextureUsageRenderAttachment, Size: webgpu.Extent3D{Width: 8, Height: 8, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatBGRA8Unorm})
			offV := dev.CreateTextureView(off)
			enc := dev.CreateCommandEncoder()
			p := dev.BeginRenderPass(enc, webgpu.RenderPassDescriptor{ColorAttachment: webgpu.RenderPassColorAttachment{View: offV}})
			dev.SetBindGroup(p, 0, bg)
			dev.EndRenderPass(p)
			dev.ReleaseCommandEncoder(enc)
			dev.ReleaseTextureView(offV)
			dev.ReleaseTexture(off)
		})
		resetDeviceHealthyForTest(dev)
		dev.ReleaseBindGroup(bg)
		dev.ReleaseBindGroupLayout(bgl)
		dev.ReleaseTextureView(view)
		dev.ReleaseTexture(tex) // still registered -> zero fault!
		if dev.Fault() != nil {
			t.Fatalf("ReleaseTexture after detach faulted: %v", dev.Fault())
		}
	})
}

func TestSubmitWSIInjectionPresentAndTeardownOrder(t *testing.T) {
	t.Run("pure_and_extended_paths_draw0_preinit_and_multi_surface_reject", func(t *testing.T) {
		fake := newFakeWSIVulkan()
		dev, _, err := openFakeWSIDevice(t, fake, OpenOptions{MaxInFlight: 2}, false)
		if err != nil {
			t.Fatal(err)
		}
		defer dev.Close()
		surf1, err := dev.CreateSurface(testXlibTarget())
		if err != nil {
			t.Fatal(err)
		}
		defer dev.ReleaseSurface(surf1)

		// 1. Pure RenderAttachment: single CB, no presentCB, equal-length timeline arrays.
		dev.ConfigureSurface(surf1, webgpu.SurfaceConfiguration{
			Format: webgpu.TextureFormatBGRA8Unorm, Usage: webgpu.TextureUsageRenderAttachment, Width: 32, Height: 32,
		})
		tex1, _ := dev.CurrentTexture(surf1)
		cmd1 := recordMinimalDrawCmd(t, dev, tex1, webgpu.TextureFormatBGRA8Unorm)
		fake.observedSubmitCBCounts = nil
		fake.observedWaitDstStages = nil
		dev.Submit(cmd1)
		dev.ReleaseCommandBuffer(cmd1)
		if len(fake.observedSubmitCBCounts) != 1 || fake.observedSubmitCBCounts[0] != 1 ||
			len(fake.observedWaitDstStages) != 1 || fake.observedWaitDstStages[0] != vkPipelineStageColorAttachOut ||
			len(fake.observedWaitSemVals) != 1 || len(fake.observedSigSemVals) != 2 {
			t.Fatalf("pure submit mismatch: cbs=%v stages=%v wvals=%v svals=%v",
				fake.observedSubmitCBCounts, fake.observedWaitDstStages, fake.observedWaitSemVals, fake.observedSigSemVals)
		}
		// Submit(0) & offscreen do not consume WSI semaphores.
		waitsBefore := len(fake.observedWaitDstStages)
		dev.Submit(0)
		offBuf := dev.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageCopyDestination | webgpu.BufferUsageUniform, Size: 64})
		dev.WriteBuffer(offBuf, 0, make([]byte, 4))
		dev.Submit(0)
		if len(fake.observedWaitDstStages) != waitsBefore {
			t.Fatalf("Submit(0) injected WSI wait: %v", fake.observedWaitDstStages)
		}
		if st := dev.Present(surf1); st != webgpu.SurfaceStatusOptimal {
			t.Fatalf("Present = %d, want Optimal", st)
		}
		dev.ReleaseTexture(tex1)
		dev.ReleaseBuffer(offBuf)
		if dev.Fault() != nil {
			t.Fatalf("unexpected fault after pure path: %v", dev.Fault())
		}

		// 2. Extended usage: Anchor (1) SetPipeline + SetBindGroup + Draw(0) -> presentCB transitions UNDEFINED -> PRESENT_SRC_KHR.
		dev.ConfigureSurface(surf1, webgpu.SurfaceConfiguration{
			Format: webgpu.TextureFormatBGRA8Unorm,
			Usage:  webgpu.TextureUsageRenderAttachment | webgpu.TextureUsageCopySource | webgpu.TextureUsageTextureBinding,
			Width:  32, Height: 32,
		})
		const sampleCode = "wsi_sample_test_shader"
		registerTestShader(t, sampleCode, shaderModuleSpec{
			maxVertexEnd: 3,
			bindings: []vkBindingTarget{
				{group: 0, binding: 0, kind: bindingTexture, stages: webgpu.ShaderStageFragment, textureSample: webgpu.TextureSampleFloat},
			},
			resolveSPIRV: func(stage webgpu.ShaderStage, entry string) ([]uint32, bool) {
				if stage == webgpu.ShaderStageVertex && entry == "vs_main" {
					return testStorageVS, true
				}
				if stage == webgpu.ShaderStageFragment && entry == "fs_main" {
					return testStorageFS, true
				}
				return nil, false
			},
		})
		smSample := dev.CreateShaderModule(webgpu.ShaderModuleDescriptor{Code: sampleCode})
		tex2, _ := dev.CurrentTexture(surf1)
		view2 := dev.CreateTextureView(tex2)
		bgl := dev.CreateBindGroupLayout(webgpu.BindGroupLayoutDescriptor{
			EntryCount: 1,
			Entries:    [4]webgpu.BindGroupLayoutEntry{{Binding: 0, Visibility: webgpu.ShaderStageFragment, TextureSample: webgpu.TextureSampleFloat}},
		})
		plSample := dev.CreatePipelineLayout(webgpu.PipelineLayoutDescriptor{
			BindGroupLayoutCount: 1, BindGroupLayouts: [2]webgpu.BindGroupLayout{bgl},
		})
		pipeSample := dev.CreateRenderPipeline(webgpu.RenderPipelineDescriptor{
			Layout: plSample, Module: smSample, VertexEntry: "vs_main", FragmentEntry: "fs_main",
			Format: webgpu.TextureFormatBGRA8Unorm, SourceFactor: webgpu.BlendFactorOne, WriteMask: webgpu.ColorWriteAll,
		})
		bg := dev.CreateBindGroup(webgpu.BindGroupDescriptor{
			Layout: bgl, EntryCount: 1, Entries: [4]webgpu.BindGroupEntry{{Binding: 0, TextureView: view2}},
		})
		off := dev.CreateTexture(webgpu.TextureDescriptor{Usage: webgpu.TextureUsageRenderAttachment, Size: webgpu.Extent3D{Width: 16, Height: 16, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatBGRA8Unorm})
		offV := dev.CreateTextureView(off)
		enc := dev.CreateCommandEncoder()
		p := dev.BeginRenderPass(enc, webgpu.RenderPassDescriptor{ColorAttachment: webgpu.RenderPassColorAttachment{View: offV}})
		dev.SetPipeline(p, pipeSample)
		dev.SetBindGroup(p, 0, bg)
		dev.Draw(p, 0, 1, 0, 0)
		dev.EndRenderPass(p)
		cmdDraw0 := dFinishAndRelease(t, dev, enc)
		fake.observedBarriers = nil
		fake.observedSubmitCBCounts = nil
		fake.observedWaitDstStages = nil
		dev.Submit(cmdDraw0)
		dev.ReleaseCommandBuffer(cmdDraw0)
		wantWaitStage := vkPipelineStageColorAttachOut | vkPipelineStageTransferBit | vkPipelineStageFragmentShaderBit
		if len(fake.observedSubmitCBCounts) != 1 || fake.observedSubmitCBCounts[0] != 2 || fake.observedWaitDstStages[0] != wantWaitStage {
			t.Fatalf("Draw(0) extended submit mismatch: cbs=%v stages=%v want=%#x", fake.observedSubmitCBCounts, fake.observedWaitDstStages, wantWaitStage)
		}
		if len(fake.observedBarriers) == 0 || fake.observedBarriers[len(fake.observedBarriers)-1].oldLayout != vkImageLayoutUndefined || fake.observedBarriers[len(fake.observedBarriers)-1].newLayout != vkImageLayoutPresentSrcKHR {
			t.Fatalf("Draw(0) expected UNDEFINED->PRESENT_SRC_KHR barrier, got %+v", fake.observedBarriers)
		}
		if st := dev.Present(surf1); st != webgpu.SurfaceStatusOptimal {
			t.Fatalf("Present(draw0) = %d", st)
		}
		dev.ReleaseBindGroup(bg)
		dev.ReleaseTextureView(view2)
		dev.ReleaseTexture(tex2)

		// 2b. Extended usage: Anchor (2b) offscreen Draw(3) sampling swapchainView WITHOUT prior RenderPass -> swapchainNeedsPreInit.
		texS, _ := dev.CurrentTexture(surf1)
		viewS := dev.CreateTextureView(texS)
		bgS := dev.CreateBindGroup(webgpu.BindGroupDescriptor{
			Layout: bgl, EntryCount: 1, Entries: [4]webgpu.BindGroupEntry{{Binding: 0, TextureView: viewS}},
		})
		encS := dev.CreateCommandEncoder()
		pS := dev.BeginRenderPass(encS, webgpu.RenderPassDescriptor{ColorAttachment: webgpu.RenderPassColorAttachment{View: offV}})
		dev.SetPipeline(pS, pipeSample)
		dev.SetBindGroup(pS, 0, bgS)
		dev.Draw(pS, 3, 1, 0, 0)
		dev.EndRenderPass(pS)
		if dev.hasPendingTransferLocked() {
			t.Fatal("swapchain sampled Draw(3) must not enter global pendingTransfer")
		}
		cmdS := dFinishAndRelease(t, dev, encS)
		fake.observedBarriers = nil
		fake.observedSubmitCBCounts = nil
		fake.observedWaitDstStages = nil
		dev.Submit(cmdS)
		dev.ReleaseCommandBuffer(cmdS)
		if len(fake.observedSubmitCBCounts) != 1 || fake.observedSubmitCBCounts[0] != 3 || fake.observedWaitDstStages[0]&vkPipelineStageFragmentShaderBit == 0 {
			t.Fatalf("sampled Draw(3) pre-init mismatch: cbs=%v stages=%v", fake.observedSubmitCBCounts, fake.observedWaitDstStages)
		}
		if len(fake.observedBarriers) < 2 || fake.observedBarriers[0].oldLayout != vkImageLayoutUndefined || fake.observedBarriers[len(fake.observedBarriers)-1].newLayout != vkImageLayoutPresentSrcKHR || fake.observedBarriers[len(fake.observedBarriers)-1].oldLayout == vkImageLayoutUndefined {
			t.Fatalf("sampled Draw(3) barriers mismatch: %+v", fake.observedBarriers)
		}
		if st := dev.Present(surf1); st != webgpu.SurfaceStatusOptimal {
			t.Fatalf("Present(draw3 sample) = %d", st)
		}
		dev.ReleaseBindGroup(bgS)
		dev.ReleaseRenderPipeline(pipeSample)
		dev.ReleasePipelineLayout(plSample)
		dev.ReleaseShaderModule(smSample)
		dev.ReleaseBindGroupLayout(bgl)
		dev.ReleaseTextureView(viewS)
		dev.ReleaseTexture(texS)
		dev.ReleaseTextureView(offV)
		dev.ReleaseTexture(off)

		// 3. Extended usage: Anchor (2) CopyTextureToBuffer WITHOUT prior RenderPass -> swapchainNeedsPreInit in transferCB (NOT global pendingTransfer).
		tex3, _ := dev.CurrentTexture(surf1)
		dstBuf := dev.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageCopyDestination | webgpu.BufferUsageMapRead, Size: 256})
		enc3 := dev.CreateCommandEncoder()
		dev.CopyTextureToBuffer(enc3, webgpu.TextureCopy{Texture: tex3}, webgpu.BufferCopy{Buffer: dstBuf, Layout: webgpu.TextureDataLayout{BytesPerRow: 256}}, webgpu.Extent3D{Width: 4, Height: 1, DepthOrArrayLayers: 1})
		if dev.hasPendingTransferLocked() {
			t.Fatal("swapchain CopyTextureToBuffer must not enter global pendingTransfer")
		}
		cmd3 := dFinishAndRelease(t, dev, enc3)
		fake.observedBarriers = nil
		fake.observedSubmitCBCounts = nil
		dev.Submit(cmd3)
		dev.ReleaseCommandBuffer(cmd3)
		if len(fake.observedSubmitCBCounts) != 1 || fake.observedSubmitCBCounts[0] != 3 {
			t.Fatalf("pre-init extended submit expected 3 CBs [transfer,user,present], got %v", fake.observedSubmitCBCounts)
		}
		if len(fake.observedBarriers) < 2 || fake.observedBarriers[0].oldLayout != vkImageLayoutUndefined || fake.observedBarriers[len(fake.observedBarriers)-1].newLayout != vkImageLayoutPresentSrcKHR || fake.observedBarriers[len(fake.observedBarriers)-1].oldLayout == vkImageLayoutUndefined {
			t.Fatalf("pre-init barriers mismatch: %+v", fake.observedBarriers)
		}
		// Reject duplicate Submit of already-submitted swapchain texture.
		encDup := dev.CreateCommandEncoder()
		dev.CopyTextureToBuffer(encDup, webgpu.TextureCopy{Texture: tex3}, webgpu.BufferCopy{Buffer: dstBuf, Layout: webgpu.TextureDataLayout{BytesPerRow: 256}}, webgpu.Extent3D{Width: 1, Height: 1, DepthOrArrayLayers: 1})
		cmdDup := dFinishAndRelease(t, dev, encDup)
		dev.Submit(cmdDup)
		if dev.Fault() == nil {
			t.Fatal("expected duplicate swapchain Submit rejection")
		}
		resetDeviceHealthyForTest(dev)
		dev.ReleaseCommandBuffer(cmdDup)
		if st := dev.Present(surf1); st != webgpu.SurfaceStatusOptimal {
			t.Fatalf("Present(pre-init) = %d", st)
		}
		dev.ReleaseTexture(tex3)
		dev.ReleaseBuffer(dstBuf)

		// 4. presentCB alloc failure AFTER sealPendingTransferLocked succeeds with non-empty sealed.refs
		// must release both sealed transfer CB and its retained refs.
		sTmp := dev.handles[uint64(surf1)].(*surfaceRes)
		sTmp.state = surfaceUnconfigured
		dev.ConfigureSurface(surf1, webgpu.SurfaceConfiguration{
			Format: webgpu.TextureFormatBGRA8Unorm,
			Usage:  webgpu.TextureUsageRenderAttachment | webgpu.TextureUsageCopySource | webgpu.TextureUsageTextureBinding,
			Width:  32, Height: 32,
		})
		tex4, _ := dev.CurrentTexture(surf1)
		dst4 := dev.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageCopyDestination | webgpu.BufferUsageMapRead, Size: 256})
		offWriteTex := dev.CreateTexture(webgpu.TextureDescriptor{
			Usage:  webgpu.TextureUsageCopyDestination | webgpu.TextureUsageTextureBinding,
			Size:   webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1},
			Format: webgpu.TextureFormatRGBA8Unorm,
		})
		enc4 := dev.CreateCommandEncoder()
		dev.CopyTextureToBuffer(enc4, webgpu.TextureCopy{Texture: tex4}, webgpu.BufferCopy{Buffer: dst4, Layout: webgpu.TextureDataLayout{BytesPerRow: 256}}, webgpu.Extent3D{Width: 1, Height: 1, DepthOrArrayLayers: 1})
		cmd4 := dFinishAndRelease(t, dev, enc4)
		dev.submitRing.freeCBs = nil
		freeBefore := fake.freeCBCalls
		fake.allocCBCalls = 0
		fake.failAllocCBN = 2 // #1 WriteTexture pendingTransfer CB succeeds, #2 presentCB fails
		fake.failAllocCB = vkErrorOutOfHostMemory
		dev.WriteTexture(
			webgpu.TextureCopy{Texture: offWriteTex},
			make([]byte, 4*4*4),
			webgpu.TextureDataLayout{BytesPerRow: 16},
			webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1},
		)
		if len(dev.pendingTransfer.refs) == 0 {
			t.Fatal("expected non-empty pendingTransfer.refs after WriteTexture")
		}
		dev.Submit(cmd4)
		fake.failAllocCBN = 0
		fake.failAllocCB = vkSuccess
		if fake.allocCBCalls != 2 || fake.freeCBCalls != freeBefore+1 {
			t.Fatalf("presentCB alloc fail must seal then free transferCB: allocs=%d frees=%d/%d", fake.allocCBCalls, fake.freeCBCalls, freeBefore+1)
		}
		if dev.Fault() == nil || sTmp.state != surfaceNeedRecreate || dev.hasPendingTransferLocked() {
			t.Fatalf("presentCB alloc fail mismatch: fault=%v state=%d pending=%v", dev.Fault(), sTmp.state, dev.hasPendingTransferLocked())
		}
		resetDeviceHealthyForTest(dev)
		dev.ReleaseTexture(offWriteTex)
		resetDeviceHealthyForTest(dev)
		// Hit presentCB begin/end failure directly to verify CB free and error latch.
		cmd4Ptr := dev.handles[uint64(cmd4)].(*cmdBufRes)
		tex4Ptr := dev.handles[uint64(tex4)].(*imageRes)
		wsiT := &submitWSITarget{surface: sTmp, bundle: sTmp.activeBundle, tex: tex4Ptr, waitDstStage: vkPipelineStageColorAttachOut}
		for _, mode := range []string{"begin", "end"} {
			resetDeviceHealthyForTest(dev)
			if mode == "begin" {
				fake.failBeginCB = vkErrorOutOfHostMemory
			} else {
				fake.failEndCB = vkErrorOutOfHostMemory
			}
			dev.mu.Lock()
			cb, ok := dev.recordSwapchainPresentTransitionLocked(cmd4Ptr, wsiT)
			dev.mu.Unlock()
			fake.failBeginCB = vkSuccess
			fake.failEndCB = vkSuccess
			if ok || cb != 0 || dev.Fault() == nil {
				t.Fatalf("presentCB %s fail expected false/0/fault: ok=%v cb=%d fault=%v", mode, ok, cb, dev.Fault())
			}
		}
		resetDeviceHealthyForTest(dev)
		dev.ReleaseCommandBuffer(cmd4)
		dev.ReleaseTexture(tex4)
		dev.ReleaseBuffer(dst4)

		// 4b. createSwapchainBundleLocked rolls back cleanly when sync object creation fails.
		fake.createFenceHook = func(uint64) int32 { return vkErrorOutOfHostMemory }
		dev.ConfigureSurface(surf1, webgpu.SurfaceConfiguration{
			Format: webgpu.TextureFormatBGRA8Unorm, Usage: webgpu.TextureUsageRenderAttachment, Width: 32, Height: 32,
		})
		fake.createFenceHook = nil
		if dev.Fault() == nil {
			t.Fatal("expected fault when createFence fails during swapchain creation")
		}
		resetDeviceHealthyForTest(dev)

		// 5. Reject multi-surface single Submit.
		surf2, err := dev.CreateSurface(platform.SurfaceTarget{Kind: platform.SurfaceXlib, XDisplay: 0x1010, XWindow: 0x3030})
		if err != nil {
			t.Fatal(err)
		}
		defer dev.ReleaseSurface(surf2)
		dev.ConfigureSurface(surf1, webgpu.SurfaceConfiguration{Format: webgpu.TextureFormatBGRA8Unorm, Usage: webgpu.TextureUsageRenderAttachment, Width: 16, Height: 16})
		dev.ConfigureSurface(surf2, webgpu.SurfaceConfiguration{Format: webgpu.TextureFormatBGRA8Unorm, Usage: webgpu.TextureUsageRenderAttachment, Width: 16, Height: 16})
		tA, _ := dev.CurrentTexture(surf1)
		tB, _ := dev.CurrentTexture(surf2)
		vA := dev.CreateTextureView(tA)
		vB := dev.CreateTextureView(tB)
		encM := dev.CreateCommandEncoder()
		pA := dev.BeginRenderPass(encM, webgpu.RenderPassDescriptor{ColorAttachment: webgpu.RenderPassColorAttachment{View: vA}})
		dev.EndRenderPass(pA)
		pB := dev.BeginRenderPass(encM, webgpu.RenderPassDescriptor{ColorAttachment: webgpu.RenderPassColorAttachment{View: vB}})
		dev.EndRenderPass(pB)
		cmdM := dFinishAndRelease(t, dev, encM)
		dev.Submit(cmdM)
		if dev.Fault() == nil {
			t.Fatal("expected multi-surface Submit rejection")
		}
		resetDeviceHealthyForTest(dev)
		dev.ReleaseCommandBuffer(cmdM)
		dev.ReleaseTextureView(vA)
		dev.ReleaseTextureView(vB)
		dev.ReleaseTexture(tA)
		dev.ReleaseTexture(tB)
	})

	t.Run("present_statuses_bare_present_path_ab_and_6step_order", func(t *testing.T) {
		fake := newFakeWSIVulkan()
		dev, _, err := openFakeWSIDevice(t, fake, OpenOptions{}, false)
		if err != nil {
			t.Fatal(err)
		}
		surf, err := dev.CreateSurface(testXlibTarget())
		if err != nil {
			t.Fatal(err)
		}
		cfg := webgpu.SurfaceConfiguration{Format: webgpu.TextureFormatBGRA8Unorm, Usage: webgpu.TextureUsageRenderAttachment, Width: 32, Height: 32}
		dev.ConfigureSurface(surf, cfg)
		s := dev.handles[uint64(surf)].(*surfaceRes)

		// Bare Present without Submit -> Error, NeedRecreate, 0 present call.
		tex, _ := dev.CurrentTexture(surf)
		if st := dev.Present(surf); st != webgpu.SurfaceStatusError || s.state != surfaceNeedRecreate || fake.presentCalls != 0 {
			t.Fatalf("bare Present: st=%d state=%d calls=%d", st, s.state, fake.presentCalls)
		}
		dev.ReleaseTexture(tex)

		// Path B: Submit without Present -> ReleaseTexture marks NeedRecreate.
		dev.ConfigureSurface(surf, cfg)
		tex, _ = dev.CurrentTexture(surf)
		cmd := recordMinimalDrawCmd(t, dev, tex, cfg.Format)
		dev.Submit(cmd)
		dev.ReleaseCommandBuffer(cmd)
		dev.ReleaseTexture(tex)
		if s.state != surfaceNeedRecreate || s.acquired != nil {
			t.Fatalf("Path B ReleaseTexture: state=%d acquired=%v", s.state, s.acquired)
		}

		// vkQueueSubmit failure keeps fenceArmed=true, waitSeq=0 and sets NeedRecreate.
		dev.ConfigureSurface(surf, cfg)
		tex, _ = dev.CurrentTexture(surf)
		cmd = recordMinimalDrawCmd(t, dev, tex, cfg.Format)
		fake.failQueueSubmit = vkErrorOutOfHostMemory
		dev.Submit(cmd)
		fake.failQueueSubmit = vkSuccess
		if s.state != surfaceNeedRecreate || !s.activeBundle.acquireSlots[0].fenceArmed || s.activeBundle.acquireSlots[0].waitSeq != 0 {
			t.Fatalf("submit fail mismatch: state=%d slot=%+v", s.state, s.activeBundle.acquireSlots[0])
		}
		resetDeviceHealthyForTest(dev)
		dev.ReleaseCommandBuffer(cmd)
		dev.ReleaseTexture(tex)

		// Suboptimal and OutOfDate present statuses (0 fault).
		for _, tc := range []struct {
			vkRes     int32
			wantSt    webgpu.SurfaceStatus
			wantState surfaceState
		}{
			{vkSuboptimalKHR, webgpu.SurfaceStatusSuboptimal, surfaceReady},
			{vkErrorOutOfDateKHR, webgpu.SurfaceStatusOutdated, surfaceNeedRecreate},
			{vkErrorSurfaceLostKHR, webgpu.SurfaceStatusLost, surfaceLost},
		} {
			s.state = surfaceUnconfigured
			dev.ConfigureSurface(surf, cfg)
			tFrame, _ := dev.CurrentTexture(surf)
			cFrame := recordMinimalDrawCmd(t, dev, tFrame, cfg.Format)
			dev.Submit(cFrame)
			dev.ReleaseCommandBuffer(cFrame)
			fake.failQueuePresent = tc.vkRes
			if st := dev.Present(surf); st != tc.wantSt || s.state != tc.wantState || dev.Fault() != nil {
				t.Fatalf("present vkRes=%d: got=(%d,state=%d,fault=%v) want=(%d,%d)", tc.vkRes, st, s.state, dev.Fault(), tc.wantSt, tc.wantState)
			}
			dev.ReleaseTexture(tFrame)
		}
		fake.failQueuePresent = vkSuccess

		// Assert exact 6-step teardown sequence on ReleaseSurface.
		s.state = surfaceUnconfigured
		dev.ConfigureSurface(surf, cfg)
		tLast, _ := dev.CurrentTexture(surf)
		vLast := dev.CreateTextureView(tLast)
		enc := dev.CreateCommandEncoder()
		p := dev.BeginRenderPass(enc, webgpu.RenderPassDescriptor{ColorAttachment: webgpu.RenderPassColorAttachment{View: vLast}})
		dev.EndRenderPass(p)
		cmdLast := dFinishAndRelease(t, dev, enc)
		dev.Submit(cmdLast)
		dev.ReleaseCommandBuffer(cmdLast)
		dev.WaitIdle()
		fake.events = nil
		dev.ReleaseSurface(surf)
		dev.ReleaseTextureView(vLast)
		dev.ReleaseTexture(tLast)
		idx := func(ev string) int { return slices.Index(fake.events, ev) }
		qwi, dfb, div, dsc, dsem, dsur := idx("queueWaitIdle"), idx("destroyFramebuffer"), idx("destroyImageView"), idx("destroySwapchainKHR"), idx("destroySemaphore"), idx("destroySurfaceKHR")
		if qwi < 0 || dfb < 0 || div < 0 || dsc < 0 || dsem < 0 || dsur < 0 ||
			!(qwi < dfb && dfb < div && div < dsc && dsc < dsem && dsem < dsur) {
			t.Fatalf("6-step teardown order violated: events=%v", fake.events)
		}
		dev.Close()
	})

	t.Run("retire_active_bundle_converges_completion_and_signals_wakeup", func(t *testing.T) {
		fake := newFakeWSIVulkan()
		fake.semManual = true
		dev, _, err := openFakeWSIDevice(t, fake, OpenOptions{}, false)
		if err != nil {
			t.Fatal(err)
		}
		defer dev.Close()
		surf, err := dev.CreateSurface(testXlibTarget())
		if err != nil {
			t.Fatal(err)
		}
		defer dev.ReleaseSurface(surf)
		dev.ConfigureSurface(surf, webgpu.SurfaceConfiguration{
			Format: webgpu.TextureFormatBGRA8Unorm, Usage: webgpu.TextureUsageRenderAttachment, Width: 16, Height: 16,
		})
		tex, st := dev.CurrentTexture(surf)
		if tex == 0 || st != webgpu.SurfaceStatusOptimal {
			t.Fatalf("CurrentTexture = (%d, %d)", tex, st)
		}
		cmd := recordMinimalDrawCmd(t, dev, tex, webgpu.TextureFormatBGRA8Unorm)
		dev.Submit(cmd)
		dev.ReleaseCommandBuffer(cmd)
		dev.ReleaseTexture(tex)
		// Drain any prior wakeup signal while submission is still pending under semManual.
		select {
		case <-dev.Wakeup():
		default:
		}
		if dev.CompletedSeq() != 0 || dev.submitRing.inFlight.count != 1 {
			t.Fatalf("expected pending submission before retire: completed=%d inFlight=%d", dev.CompletedSeq(), dev.submitRing.inFlight.count)
		}
		dev.UnconfigureSurface(surf)
		if dev.CompletedSeq() != dev.LastSubmittedSeq() || dev.submitRing.inFlight.count != 0 {
			t.Fatalf("retire did not converge idle state: completed=%d/%d inFlight=%d",
				dev.CompletedSeq(), dev.LastSubmittedSeq(), dev.submitRing.inFlight.count)
		}
		select {
		case <-dev.Wakeup():
		default:
			t.Fatal("retireActiveBundleLocked did not signal Wakeup() after advancing completedSeq")
		}
	})
}

func TestWSIOrphanedAndSoftVsHardDeviceLost(t *testing.T) {
	t.Run("wsi_orphaned_blocks_all_4_entrypoints_and_close_destroy", func(t *testing.T) {
		for _, mode := range []string{"retire_qwi_oom", "retire_fence_timeout", "acquire_fence_timeout"} {
			t.Run(mode, func(t *testing.T) {
				fake := newFakeWSIVulkan()
				dev, _, err := openFakeWSIDevice(t, fake, OpenOptions{}, false)
				if err != nil {
					t.Fatal(err)
				}
				surf, err := dev.CreateSurface(testXlibTarget())
				if err != nil {
					t.Fatal(err)
				}
				dev.ConfigureSurface(surf, webgpu.SurfaceConfiguration{
					Format: webgpu.TextureFormatBGRA8Unorm, Usage: webgpu.TextureUsageRenderAttachment, Width: 32, Height: 32,
				})
				s := dev.handles[uint64(surf)].(*surfaceRes)
				switch mode {
				case "retire_qwi_oom":
					tView, _ := dev.CurrentTexture(surf)
					_ = dev.CreateTextureView(tView)
					fake.failQueueWaitIdle = vkErrorOutOfHostMemory
					dev.UnconfigureSurface(surf)
				case "retire_fence_timeout":
					s.activeBundle.acquireSlots[0].fenceArmed = true
					fake.failWaitForFences = vkTimeout
					dev.UnconfigureSurface(surf)
				default:
					s.activeBundle.acquireSlots[0].fenceArmed = true
					s.activeBundle.acquireSlots[0].waitSeq = 1
					dev.timeline.completedSeq.Store(1)
					fake.failWaitForFences = vkTimeout
					_, _ = dev.CurrentTexture(surf)
				}
				if !dev.submitRing.wsiOrphaned || !dev.submitRing.unresolvedInFlight {
					t.Fatalf("%s did not set wsiOrphaned+unresolvedInFlight", mode)
				}
				// Reap/timeline must never clear wsiOrphaned.
				dev.mu.Lock()
				dev.reapCompletedLocked()
				cleared := dev.clearResolvedInFlightLocked(100)
				dev.mu.Unlock()
				if cleared || !dev.submitRing.wsiOrphaned || !dev.submitRing.unresolvedInFlight {
					t.Fatalf("timeline cleared wsiOrphaned!")
				}
				// Non-lost faulted WaitIdle + ReleaseSurface + Close -> 0 vkDestroy*/vkFreeCommandBuffers.
				fake.events = nil
				fake.waitIdleCalls = 0
				dev.WaitIdle()
				dev.ReleaseSurface(surf)
				dev.Close()
				if fake.waitIdleCalls != 0 {
					t.Fatalf("WaitIdle ran despite wsiOrphaned: calls=%d", fake.waitIdleCalls)
				}
				for _, ev := range fake.events {
					if ev == "freeCommandBuffers" || len(ev) >= 7 && ev[:7] == "destroy" {
						t.Fatalf("wsiOrphaned performed forbidden teardown %q in %v", ev, fake.events)
					}
				}
			})
		}

		// Overlay DEVICE_LOST on wsiOrphaned -> Close() still skips drainAllOnLostLocked and all vkDestroy*.
		fake := newFakeWSIVulkan()
		dev, _, err := openFakeWSIDevice(t, fake, OpenOptions{}, false)
		if err != nil {
			t.Fatal(err)
		}
		dev.mu.Lock()
		dev.submitRing.wsiOrphaned = true
		dev.submitRing.unresolvedInFlight = true
		dev.mu.Unlock()
		dev.recordDeviceLost(errors.New("overlay hardware loss"))
		fake.events = nil
		dev.Close()
		for _, ev := range fake.events {
			if ev == "freeCommandBuffers" || len(ev) >= 7 && ev[:7] == "destroy" {
				t.Fatalf("overlay DEVICE_LOST + wsiOrphaned performed forbidden teardown %q in %v", ev, fake.events)
			}
		}

		// Present DEVICE_LOST latches native hardware loss.
		fakeP := newFakeWSIVulkan()
		devP, _, err := openFakeWSIDevice(t, fakeP, OpenOptions{}, false)
		if err != nil {
			t.Fatal(err)
		}
		surfP, _ := devP.CreateSurface(testXlibTarget())
		devP.ConfigureSurface(surfP, webgpu.SurfaceConfiguration{
			Format: webgpu.TextureFormatBGRA8Unorm, Usage: webgpu.TextureUsageRenderAttachment, Width: 16, Height: 16,
		})
		tP, _ := devP.CurrentTexture(surfP)
		cP := recordMinimalDrawCmd(t, devP, tP, webgpu.TextureFormatBGRA8Unorm)
		devP.Submit(cP)
		devP.ReleaseCommandBuffer(cP)
		fakeP.failQueuePresent = vkErrorDeviceLost
		if st := devP.Present(surfP); st != webgpu.SurfaceStatusError || !devP.DeviceLost() || !devP.nativeDeviceLost.Load() {
			t.Fatalf("Present DEVICE_LOST: st=%d lost=%v native=%v", st, devP.DeviceLost(), devP.nativeDeviceLost.Load())
		}
		devP.ReleaseTexture(tP)
		devP.ReleaseSurface(surfP)
		devP.Close()

		// Acquire waitForFences / resetFences / acquireNextImageKHR / retire DEVICE_LOST latch native loss.
		for _, kind := range []string{"wait_fence", "reset_fence", "acquire", "retire_qwi", "retire_fence"} {
			fakeF := newFakeWSIVulkan()
			devF, _, err := openFakeWSIDevice(t, fakeF, OpenOptions{}, false)
			if err != nil {
				t.Fatal(err)
			}
			surfF, _ := devF.CreateSurface(testXlibTarget())
			devF.ConfigureSurface(surfF, webgpu.SurfaceConfiguration{
				Format: webgpu.TextureFormatBGRA8Unorm, Usage: webgpu.TextureUsageRenderAttachment, Width: 16, Height: 16,
			})
			sF := devF.handles[uint64(surfF)].(*surfaceRes)
			switch kind {
			case "wait_fence":
				sF.activeBundle.acquireSlots[0].fenceArmed = true
				sF.activeBundle.acquireSlots[0].waitSeq = 1
				devF.timeline.completedSeq.Store(1)
				fakeF.failWaitForFences = vkErrorDeviceLost
				_, _ = devF.CurrentTexture(surfF)
			case "reset_fence":
				sF.activeBundle.acquireSlots[0].fenceArmed = true
				sF.activeBundle.acquireSlots[0].waitSeq = 1
				devF.timeline.completedSeq.Store(1)
				fakeF.failResetFences = vkErrorDeviceLost
				_, _ = devF.CurrentTexture(surfF)
			case "acquire":
				fakeF.failAcquireNextImage = vkErrorDeviceLost
				_, _ = devF.CurrentTexture(surfF)
			case "retire_qwi":
				fakeF.failQueueWaitIdle = vkErrorDeviceLost
				devF.UnconfigureSurface(surfF)
			case "retire_fence":
				sF.activeBundle.acquireSlots[0].fenceArmed = true
				fakeF.failWaitForFences = vkErrorDeviceLost
				devF.UnconfigureSurface(surfF)
			}
			if !devF.nativeDeviceLost.Load() {
				t.Fatalf("%s DEVICE_LOST did not latch nativeDeviceLost", kind)
			}
			devF.ReleaseSurface(surfF)
			devF.Close()
		}

		// retireActiveBundleLocked triggering DEVICE_LOST must abort callers via unusableLocked()
		// without recreating a swapchain; after destroying activeBundle, surface enters
		// surfaceNeedRecreate, never overwrites to surfaceLost, and never leaves the
		// contradictory (surfaceReady, activeBundle == nil) state.
		for _, path := range []string{"configure_normal", "configure_same_shape_degraded", "recover_normal", "recover_degraded"} {
			t.Run("retire_unusable_guard_"+path, func(t *testing.T) {
				fakeU := newFakeWSIVulkan()
				devU, _, err := openFakeWSIDevice(t, fakeU, OpenOptions{}, false)
				if err != nil {
					t.Fatal(err)
				}
				surfU, _ := devU.CreateSurface(testXlibTarget())
				cfgU := webgpu.SurfaceConfiguration{
					Format:    webgpu.TextureFormatBGRA8Unorm,
					Usage:     webgpu.TextureUsageRenderAttachment | webgpu.TextureUsageCopySource,
					Width:     64,
					Height:    64,
					AlphaMode: webgpu.AlphaModeOpaque,
				}
				fakeU.surfaceCaps.currentExtent = vkExtent2D{width: 64, height: 64}
				devU.ConfigureSurface(surfU, cfgU)
				sU := devU.handles[uint64(surfU)].(*surfaceRes)
				scCountBefore := len(fakeU.observedSwapchainInfos)
				oldGen := sU.configGen
				fakeU.failQueueWaitIdle = vkErrorDeviceLost
				switch path {
				case "configure_normal":
					devU.ConfigureSurface(surfU, cfgU)
					// Destroying activeBundle must transition into surfaceNeedRecreate, never
					// overwrite to surfaceLost, and never leave (surfaceReady, activeBundle == nil).
					if !devU.nativeDeviceLost.Load() || len(fakeU.observedSwapchainInfos) != scCountBefore || sU.configGen != oldGen || sU.state != surfaceNeedRecreate || sU.activeBundle != nil {
						t.Fatalf("%s mismatch: native=%v scs=%d/%d gen=%d/%d state=%d activeBundle=%v (want surfaceNeedRecreate with nil activeBundle, never surfaceLost or surfaceReady)",
							path, devU.nativeDeviceLost.Load(), len(fakeU.observedSwapchainInfos), scCountBefore, sU.configGen, oldGen, sU.state, sU.activeBundle != nil)
					}
				case "configure_same_shape_degraded":
					fakeU.surfaceCaps.supportedUsageFlags = vkImageUsageColorAttachmentBit
					devU.ConfigureSurface(surfU, cfgU)
					// Destroying activeBundle must transition into surfaceNeedRecreate, never
					// overwrite to surfaceLost, and never leave (surfaceReady, activeBundle == nil).
					if !devU.nativeDeviceLost.Load() || sU.state != surfaceNeedRecreate || sU.activeBundle != nil {
						t.Fatalf("%s mismatch: native=%v state=%d activeBundle=%v (want surfaceNeedRecreate with nil activeBundle, never surfaceLost or surfaceReady)",
							path, devU.nativeDeviceLost.Load(), sU.state, sU.activeBundle != nil)
					}
				case "recover_normal":
					sU.state = surfaceNeedRecreate
					tex, st := devU.CurrentTexture(surfU)
					if tex != 0 || st != webgpu.SurfaceStatusError || !devU.nativeDeviceLost.Load() || len(fakeU.observedSwapchainInfos) != scCountBefore || sU.state != surfaceNeedRecreate {
						t.Fatalf("%s mismatch: tex=%d st=%d native=%v scs=%d/%d state=%d",
							path, tex, st, devU.nativeDeviceLost.Load(), len(fakeU.observedSwapchainInfos), scCountBefore, sU.state)
					}
				case "recover_degraded":
					sU.state = surfaceNeedRecreate
					fakeU.surfaceCaps.supportedUsageFlags = vkImageUsageColorAttachmentBit
					tex, st := devU.CurrentTexture(surfU)
					if tex != 0 || st != webgpu.SurfaceStatusError || !devU.nativeDeviceLost.Load() || sU.state != surfaceNeedRecreate {
						t.Fatalf("%s mismatch: tex=%d st=%d native=%v state=%d (must not overwrite to surfaceLost)",
							path, tex, st, devU.nativeDeviceLost.Load(), sU.state)
					}
				}
				devU.ReleaseSurface(surfU)
				devU.Close()
			})
		}
	})

	t.Run("soft_loss_idle_clean_close_vs_oom_orphan", func(t *testing.T) {
		// Idle soft loss: Close() drains cleanly with 0 leak and never advances completedSeq.
		fake := newFakeWSIVulkan()
		fake.semManual = true
		dev, _, err := openFakeWSIDevice(t, fake, OpenOptions{}, false)
		if err != nil {
			t.Fatal(err)
		}
		surf, err := dev.CreateSurface(testXlibTarget())
		if err != nil {
			t.Fatal(err)
		}
		dev.ConfigureSurface(surf, webgpu.SurfaceConfiguration{
			Format: webgpu.TextureFormatBGRA8Unorm, Usage: webgpu.TextureUsageRenderAttachment, Width: 16, Height: 16,
		})
		tex, _ := dev.CurrentTexture(surf)
		cmd := recordMinimalDrawCmd(t, dev, tex, webgpu.TextureFormatBGRA8Unorm)
		dev.Submit(cmd)
		dev.ReleaseCommandBuffer(cmd)
		dev.ReleaseTexture(tex)

		completedBefore := dev.CompletedSeq()
		if err := dev.DestroyForTest(); err != nil {
			t.Fatal(err)
		}
		if !dev.DeviceLost() || dev.nativeDeviceLost.Load() {
			t.Fatalf("DestroyForTest flags mismatch: lost=%v native=%v", dev.DeviceLost(), dev.nativeDeviceLost.Load())
		}
		if st, ok := webgpu.StageOf(dev.Fault()); !ok || st != webgpu.StageDeviceLost {
			t.Fatalf("DestroyForTest fault stage=(%v,%v)", st, ok)
		}
		// Unconfigure/ReleaseSurface still destroy VkSurfaceKHR under soft loss.
		fake.events = nil
		dev.Close()
		if dev.CompletedSeq() != completedBefore {
			t.Fatalf("soft loss advanced completedSeq: %d -> %d", completedBefore, dev.CompletedSeq())
		}
		if !slices.Contains(fake.events, "destroySwapchainKHR") || !slices.Contains(fake.events, "destroySurfaceKHR") || !slices.Contains(fake.events, "destroyDevice") {
			t.Fatalf("soft loss idle Close did not cleanly destroy WSI+device: events=%v", fake.events)
		}

		// Soft loss + vkDeviceWaitIdle OOM with unresolved in-flight work -> controlled orphan (#102).
		fake2 := newFakeWSIVulkan()
		fake2.semManual = true
		dev2, _, err := openFakeWSIDevice(t, fake2, OpenOptions{}, false)
		if err != nil {
			t.Fatal(err)
		}
		tex2 := dev2.CreateTexture(webgpu.TextureDescriptor{
			Usage:  webgpu.TextureUsageCopyDestination | webgpu.TextureUsageTextureBinding,
			Size:   webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1},
			Format: webgpu.TextureFormatRGBA8Unorm,
		})
		dev2.WriteTexture(webgpu.TextureCopy{Texture: tex2}, make([]byte, 4*4*4), webgpu.TextureDataLayout{BytesPerRow: 16}, webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1})
		dev2.Submit(0)
		dev2.LoseDevice()
		fake2.failWaitIdle = vkErrorOutOfHostMemory
		dev2.timeline.nowHook = func() time.Time { return time.Now().Add(time.Second) }
		fake2.events = nil
		dev2.Close()
		if !dev2.submitRing.unresolvedInFlight || slices.Contains(fake2.events, "destroyDevice") {
			t.Fatalf("soft loss OOM Close must orphan (#102): unresolved=%v events=%v", dev2.submitRing.unresolvedInFlight, fake2.events)
		}

		// Soft loss + vkDeviceWaitIdle OOM BUT timeline counter confirms completion -> clean retire without advancing completedSeq.
		fake3 := newFakeWSIVulkan()
		fake3.semManual = true
		dev3, _, err := openFakeWSIDevice(t, fake3, OpenOptions{}, false)
		if err != nil {
			t.Fatal(err)
		}
		tex3 := dev3.CreateTexture(webgpu.TextureDescriptor{
			Usage:  webgpu.TextureUsageCopyDestination | webgpu.TextureUsageTextureBinding,
			Size:   webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1},
			Format: webgpu.TextureFormatRGBA8Unorm,
		})
		dev3.WriteTexture(webgpu.TextureCopy{Texture: tex3}, make([]byte, 4*4*4), webgpu.TextureDataLayout{BytesPerRow: 16}, webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1})
		dev3.Submit(0)
		fake3.advanceSemaphore(dev3.timeline.timelineSem, dev3.LastSubmittedSeq())
		dev3.LoseDevice()
		fake3.failWaitIdle = vkErrorOutOfHostMemory
		fake3.events = nil
		completed3 := dev3.CompletedSeq()
		dev3.Close()
		if dev3.submitRing.unresolvedInFlight || !slices.Contains(fake3.events, "destroyDevice") || dev3.CompletedSeq() != completed3 {
			t.Fatalf("soft loss poll-confirmed Close must cleanly destroy without advancing completedSeq: unresolved=%v completed=%d/%d events=%v",
				dev3.submitRing.unresolvedInFlight, dev3.CompletedSeq(), completed3, fake3.events)
		}
	})

	t.Run("fake_wsi_active_race_check", func(t *testing.T) {
		fake := newFakeWSIVulkan()
		dev, _, err := openFakeWSIDevice(t, fake, OpenOptions{MaxInFlight: 2}, false)
		if err != nil {
			t.Fatal(err)
		}
		surf, err := dev.CreateSurface(testXlibTarget())
		if err != nil {
			t.Fatal(err)
		}
		dev.ConfigureSurface(surf, webgpu.SurfaceConfiguration{
			Format: webgpu.TextureFormatBGRA8Unorm, Usage: webgpu.TextureUsageRenderAttachment, Width: 32, Height: 32,
		})
		stop := make(chan struct{})
		var wg sync.WaitGroup
		wg.Go(func() {
			for {
				select {
				case <-stop:
					return
				case <-dev.Wakeup():
				default:
					_ = dev.Fault()
					_ = dev.DeviceLost()
					_ = dev.CompletedSeq()
				}
			}
		})
		for range 32 {
			tex, st := dev.CurrentTexture(surf)
			if tex == 0 || st != webgpu.SurfaceStatusOptimal {
				close(stop)
				wg.Wait()
				t.Fatalf("race loop CurrentTexture = (%d, %d)", tex, st)
			}
			cmd := recordMinimalDrawCmd(t, dev, tex, webgpu.TextureFormatBGRA8Unorm)
			dev.Submit(cmd)
			dev.ReleaseCommandBuffer(cmd)
			if pst := dev.Present(surf); pst != webgpu.SurfaceStatusOptimal {
				close(stop)
				wg.Wait()
				t.Fatalf("race loop Present = %d", pst)
			}
			dev.ReleaseTexture(tex)
		}
		close(stop)
		wg.Wait()
		dev.ReleaseSurface(surf)
		dev.Close()
	})
}

func dFinishAndRelease(t *testing.T, d *Device, enc webgpu.CommandEncoder) webgpu.CommandBuffer {
	t.Helper()
	cmd := d.Finish(enc)
	d.ReleaseCommandEncoder(enc)
	if cmd == 0 {
		t.Fatalf("Finish failed: %v", d.Fault())
	}
	return cmd
}

type testXlibLib struct {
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

func openTestXlibWindow(t *testing.T, w, h uint32) (*testXlibLib, platform.SurfaceTarget) {
	t.Helper()
	if os.Getenv("DISPLAY") == "" {
		if os.Getenv("AMBI_REQUIRE_VULKAN") == "1" {
			t.Fatal("DISPLAY not set with AMBI_REQUIRE_VULKAN=1")
		}
		t.Skip("DISPLAY not set")
	}
	lib, err := purego.Dlopen("libX11.so.6", purego.RTLD_NOW|purego.RTLD_GLOBAL)
	if err != nil {
		t.Skipf("libX11 unavailable: %v", err)
	}
	x := &testXlibLib{}
	for name, fn := range map[string]any{
		"XInitThreads": &x.initThreads, "XOpenDisplay": &x.open, "XDefaultRootWindow": &x.root,
		"XCreateSimpleWindow": &x.create, "XMapWindow": &x.mapWindow, "XResizeWindow": &x.resize,
		"XSync": &x.sync, "XDestroyWindow": &x.destroy, "XCloseDisplay": &x.close,
	} {
		purego.RegisterLibFunc(fn, lib, name)
	}
	x.initThreads()
	dpy := x.open(nil)
	if dpy == 0 {
		t.Fatal("XOpenDisplay failed")
	}
	win := x.create(dpy, x.root(dpy), 0, 0, w, h, 0, 0, 0)
	x.mapWindow(dpy, win)
	x.sync(dpy, 0)
	t.Cleanup(func() {
		x.destroy(dpy, win)
		x.close(dpy)
	})
	return x, platform.SurfaceTarget{Kind: platform.SurfaceXlib, XDisplay: dpy, XWindow: win}
}

func TestSurfaceXlibLavapipeValidationAndPixels(t *testing.T) {
	x, target := openTestXlibWindow(t, 64, 48)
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
		t.Fatalf("OpenWithOptions(CompatibleSurface) failed: %v", err)
	}
	if !rep.XlibWSIEnabled || !rep.SwapchainEnabled {
		dev.Close()
		t.Fatalf("expected WSI enabled on Lavapipe Xlib, rep=%+v", rep)
	}
	surf, err := dev.CreateSurface(target)
	if err != nil {
		dev.Close()
		t.Fatalf("CreateSurface failed: %v", err)
	}
	caps := dev.SurfaceCapabilities(surf)
	if len(caps.Formats) == 0 || len(caps.AlphaModes) == 0 {
		dev.ReleaseSurface(surf)
		dev.Close()
		t.Fatalf("empty surface caps: %+v", caps)
	}
	fmtChoice := caps.Formats[0]

	// 1. Pure RenderAttachment path (200 frames + zero leak check).
	dev.ConfigureSurface(surf, webgpu.SurfaceConfiguration{
		Format: fmtChoice, Usage: webgpu.TextureUsageRenderAttachment, Width: 64, Height: 48, AlphaMode: caps.AlphaModes[0],
	})
	for i := range 200 {
		tex, st := dev.CurrentTexture(surf)
		if tex == 0 || (st != webgpu.SurfaceStatusOptimal && st != webgpu.SurfaceStatusSuboptimal) {
			t.Fatalf("frame %d CurrentTexture = (%d, %d)", i, tex, st)
		}
		cmd := recordMinimalDrawCmd(t, dev, tex, fmtChoice)
		dev.Submit(cmd)
		dev.ReleaseCommandBuffer(cmd)
		pst := dev.Present(surf)
		dev.ReleaseTexture(tex)
		if pst != webgpu.SurfaceStatusOptimal && pst != webgpu.SurfaceStatusSuboptimal {
			t.Fatalf("frame %d Present = %d", i, pst)
		}
	}

	// 2. Extended usage: RenderPass -> CopyTextureToBuffer pixel check (<= 1 LSB).
	dev.ConfigureSurface(surf, webgpu.SurfaceConfiguration{
		Format: fmtChoice,
		Usage:  webgpu.TextureUsageRenderAttachment | webgpu.TextureUsageCopySource | webgpu.TextureUsageTextureBinding,
		Width:  64, Height: 48, AlphaMode: caps.AlphaModes[0],
	})
	readBuf := dev.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageCopyDestination | webgpu.BufferUsageMapRead, Size: 256})
	texExt, st := dev.CurrentTexture(surf)
	if texExt == 0 || (st != webgpu.SurfaceStatusOptimal && st != webgpu.SurfaceStatusSuboptimal) {
		t.Fatalf("extended CurrentTexture = (%d, %d)", texExt, st)
	}
	viewExt := dev.CreateTextureView(texExt)
	encExt := dev.CreateCommandEncoder()
	p := dev.BeginRenderPass(encExt, webgpu.RenderPassDescriptor{
		ColorAttachment: webgpu.RenderPassColorAttachment{
			View:           viewExt,
			LoadOperation:  webgpu.LoadOperationClear,
			StoreOperation: webgpu.StoreOperationStore,
			ClearValue:     webgpu.Color{Red: 1.0, Green: 0.0, Blue: 0.0, Alpha: 1.0},
		},
	})
	dev.EndRenderPass(p)
	dev.CopyTextureToBuffer(encExt, webgpu.TextureCopy{Texture: texExt}, webgpu.BufferCopy{Buffer: readBuf, Layout: webgpu.TextureDataLayout{BytesPerRow: 256}}, webgpu.Extent3D{Width: 1, Height: 1, DepthOrArrayLayers: 1})
	cmdExt := dFinishAndRelease(t, dev, encExt)
	dev.Submit(cmdExt)
	dev.ReleaseCommandBuffer(cmdExt)
	if pst := dev.Present(surf); pst != webgpu.SurfaceStatusOptimal && pst != webgpu.SurfaceStatusSuboptimal {
		t.Fatalf("extended Present = %d", pst)
	}
	dev.ReleaseTextureView(viewExt)
	dev.ReleaseTexture(texExt)

	var gotPixel [4]byte
	var mapErr error
	dev.MapRead(readBuf, 0, 4, func(b []byte, err error) {
		mapErr = err
		copy(gotPixel[:], b)
	})
	if mapErr != nil {
		t.Fatalf("MapRead failed: %v", mapErr)
	}
	wantR, wantB := uint8(255), uint8(0)
	if fmtChoice == webgpu.TextureFormatBGRA8Unorm {
		wantR, wantB = 0, 255 // BGRA memory order for (1, 0, 0, 1)
	}
	diff := func(a, b uint8) int {
		if a > b {
			return int(a - b)
		}
		return int(b - a)
	}
	if diff(gotPixel[0], wantR) > 1 || diff(gotPixel[1], 0) > 1 || diff(gotPixel[2], wantB) > 1 || diff(gotPixel[3], 255) > 1 {
		t.Fatalf("extended readback pixel mismatch for format %d: got=%v want=[%d 0 %d 255]", fmtChoice, gotPixel, wantR, wantB)
	}

	// 3. Extended usage without prior RenderPass (swapchainNeedsPreInit path).
	texPre, _ := dev.CurrentTexture(surf)
	encPre := dev.CreateCommandEncoder()
	dev.CopyTextureToBuffer(encPre, webgpu.TextureCopy{Texture: texPre}, webgpu.BufferCopy{Buffer: readBuf, Layout: webgpu.TextureDataLayout{BytesPerRow: 256}}, webgpu.Extent3D{Width: 1, Height: 1, DepthOrArrayLayers: 1})
	cmdPre := dFinishAndRelease(t, dev, encPre)
	dev.Submit(cmdPre)
	dev.ReleaseCommandBuffer(cmdPre)
	if pst := dev.Present(surf); pst != webgpu.SurfaceStatusOptimal && pst != webgpu.SurfaceStatusSuboptimal {
		t.Fatalf("pre-init Present = %d", pst)
	}
	dev.ReleaseTexture(texPre)

	// 4. Resize and present again.
	x.resize(target.XDisplay, target.XWindow, 96, 72)
	x.sync(target.XDisplay, 0)
	dev.ConfigureSurface(surf, webgpu.SurfaceConfiguration{
		Format: fmtChoice, Usage: webgpu.TextureUsageRenderAttachment, Width: 96, Height: 72, AlphaMode: caps.AlphaModes[0],
	})
	texR, _ := dev.CurrentTexture(surf)
	cmdR := recordMinimalDrawCmd(t, dev, texR, fmtChoice)
	dev.Submit(cmdR)
	dev.ReleaseCommandBuffer(cmdR)
	if pst := dev.Present(surf); pst != webgpu.SurfaceStatusOptimal && pst != webgpu.SurfaceStatusSuboptimal {
		t.Fatalf("resized Present = %d", pst)
	}
	dev.ReleaseTexture(texR)

	dev.ReleaseBuffer(readBuf)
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
	// Concurrent stress sanity check under -race.
	var wg sync.WaitGroup
	var done atomic.Bool
	wg.Go(func() {
		for !done.Load() {
			_ = dev.Fault()
			_ = dev.DeviceLost()
		}
	})
	done.Store(true)
	wg.Wait()
}

func newFakeWaylandWSIVulkan() *fakeVulkanState {
	f := newFakeWSIVulkan()
	f.instanceExts = []string{
		vkExtDebugUtilsName,
		vkExtValidationFeaturesName,
		vkKhrSurfaceName,
		vkKhrWaylandSurfaceName,
	}
	return f
}

func testWaylandTarget() platform.SurfaceTarget {
	return platform.SurfaceTarget{Kind: platform.SurfaceWayland, WaylandDisplay: 0x3030, WaylandSurface: 0x4040}
}

type zeroWaylandSurfaceAPI struct {
	*fakeVulkanState
}

func (zeroWaylandSurfaceAPI) createWaylandSurfaceKHR(_, _, outSurfaceAddr uintptr) int32 {
	*(*uint64)(addrToUnsafePtr(outSurfaceAddr)) = 0
	return vkSuccess
}

func countString(items []string, target string) int {
	n := 0
	for _, s := range items {
		if s == target {
			n++
		}
	}
	return n
}

func TestSurfaceWaylandFakePaths(t *testing.T) {
	t.Run("mesa_driver_and_present_env_matrix", func(t *testing.T) {
		mesaIDs := []uint32{3, 6, 13, 18, 19, 20, 22, 23, 24, 25, 26, 28, 29}
		for _, id := range mesaIDs {
			if !isMesaVKDriver(id) {
				t.Fatalf("isMesaVKDriver(%d) = false, want true", id)
			}
		}
		for _, id := range []uint32{0, 1, 2, 4, 10} {
			if isMesaVKDriver(id) {
				t.Fatalf("isMesaVKDriver(%d) = true, want false", id)
			}
		}

		for _, v := range []string{"1", "y", "Y", "yes", "YES", "t", "T", "true", "True"} {
			if !mesaOptionTrue(v) {
				t.Fatalf("mesaOptionTrue(%q) = false, want true", v)
			}
		}
		for _, v := range []string{"", "0", "n", "no", "false", " true", "true "} {
			if mesaOptionTrue(v) {
				t.Fatalf("mesaOptionTrue(%q) = true, want false", v)
			}
		}

		envCases := []struct {
			name     string
			driverID uint32
			modes    []uint32
			present  string
			headless string
			wantRej  bool
		}{
			{name: "missing_fifo_non_mesa", driverID: 4, modes: []uint32{vkPresentModeMailboxKHR}, wantRej: true},
			{name: "missing_fifo_mesa", driverID: vkDriverIDMesaLLVMpipe, modes: []uint32{vkPresentModeImmediateKHR}, wantRej: true},
			{name: "non_mesa_ignores_envs", driverID: 4, modes: []uint32{vkPresentModeFIFOKHR, vkPresentModeMailboxKHR}, present: "mailbox", headless: "true"},
			{name: "mesa_headless_true", driverID: vkDriverIDMesaLLVMpipe, modes: []uint32{vkPresentModeFIFOKHR}, headless: "TRUE", wantRej: true},
			{name: "mesa_mailbox_supported", driverID: vkDriverIDMesaLLVMpipe, modes: []uint32{vkPresentModeFIFOKHR, vkPresentModeMailboxKHR}, present: "mailbox", wantRej: true},
			{name: "mesa_mailbox_unsupported", driverID: vkDriverIDMesaLLVMpipe, modes: []uint32{vkPresentModeFIFOKHR}, present: "mailbox"},
			{name: "mesa_immediate_supported", driverID: vkDriverIDMesaLLVMpipe, modes: []uint32{vkPresentModeFIFOKHR, vkPresentModeImmediateKHR}, present: "immediate", wantRej: true},
			{name: "mesa_relaxed_supported", driverID: vkDriverIDMesaLLVMpipe, modes: []uint32{vkPresentModeFIFOKHR, vkPresentModeFIFORelaxedKHR}, present: "relaxed", wantRej: true},
			{name: "mesa_fifo_ok", driverID: vkDriverIDMesaLLVMpipe, modes: []uint32{vkPresentModeFIFOKHR, vkPresentModeMailboxKHR}, present: "fifo"},
			{name: "mesa_uppercase_ignored", driverID: vkDriverIDMesaLLVMpipe, modes: []uint32{vkPresentModeFIFOKHR, vkPresentModeMailboxKHR}, present: "MAILBOX"},
		}
		for _, tc := range envCases {
			t.Run(tc.name, func(t *testing.T) {
				got := validateWaylandPresentEnv(tc.driverID, tc.modes, tc.present, tc.headless)
				if (got != "") != tc.wantRej {
					t.Fatalf("validateWaylandPresentEnv(%d, %v, %q, %q) = %q, wantRej=%v",
						tc.driverID, tc.modes, tc.present, tc.headless, got, tc.wantRej)
				}
			})
		}

		t.Setenv("MESA_VK_WSI_DEBUG", "nowlts")
		t.Setenv("MESA_VK_WSI_PRESENT_MODE", "fifo")
		t.Setenv("MESA_VK_WSI_HEADLESS_SWAPCHAIN", "")
		if got := validateWaylandPresentEnv(vkDriverIDMesaLLVMpipe, []uint32{vkPresentModeFIFOKHR}, "fifo", ""); got != "" {
			t.Fatalf("MESA_VK_WSI_DEBUG=nowlts with fifo must pass, got %q", got)
		}
	})

	t.Run("create_surface_order_single_wsi_and_errors", func(t *testing.T) {
		var nilDev *Device
		if h, err := nilDev.CreateSurface(testWaylandTarget()); h != 0 || err == nil {
			t.Fatalf("nil device CreateSurface = (%d, %v)", h, err)
		}

		// Wayland-only instance: VK_KHR_surface enabled exactly once; Xlib rejected.
		fakeWL := newFakeWaylandWSIVulkan()
		devWL, repWL, err := openFakeWSIDevice(t, fakeWL, OpenOptions{}, true)
		if err != nil {
			t.Fatal(err)
		}
		if len(devWL.renderPasses) != 8 || repWL.XlibWSIEnabled || !repWL.WaylandWSIEnabled || !repWL.SwapchainEnabled {
			t.Fatalf("wayland-only open mismatch: templates=%d rep=%+v", len(devWL.renderPasses), repWL)
		}
		if n := countString(fakeWL.observedInstExts, vkKhrSurfaceName); n != 1 {
			t.Fatalf("VK_KHR_surface count = %d in %v, want 1", n, fakeWL.observedInstExts)
		}
		// Invalid target returns StageSurface BEFORE touching WaylandPresentationSupportKHR.
		for _, bad := range []platform.SurfaceTarget{
			{Kind: platform.SurfaceMetalLayer, MetalLayer: 1},
			{Kind: platform.SurfaceWayland, WaylandDisplay: 0, WaylandSurface: 1},
			{Kind: platform.SurfaceWayland, WaylandDisplay: 1, WaylandSurface: 0},
			{Kind: platform.SurfaceXlib, XDisplay: 0, XWindow: 1},
		} {
			fakeWL.waylandPresSupportCalls = 0
			fakeWL.createWaylandSurfCalls = 0
			if h, err := devWL.CreateSurface(bad); h != 0 || err == nil {
				t.Fatalf("CreateSurface(%+v) succeeded: (%d, %v)", bad, h, err)
			} else if st, ok := webgpu.StageOf(err); !ok || st != webgpu.StageSurface {
				t.Fatalf("CreateSurface(%+v) stage=(%v,%v) err=%v", bad, st, ok, err)
			}
			if fakeWL.waylandPresSupportCalls != 0 || fakeWL.createWaylandSurfCalls != 0 {
				t.Fatalf("bad target %+v invoked WSI procs: pres=%d create=%d", bad, fakeWL.waylandPresSupportCalls, fakeWL.createWaylandSurfCalls)
			}
		}
		// Valid Xlib target rejected when instance only enabled Wayland WSI.
		if h, err := devWL.CreateSurface(testXlibTarget()); h != 0 || err == nil {
			t.Fatalf("wayland-only CreateSurface(xlib) = (%d, %v)", h, err)
		}
		// Wayland presentation support false skips vkCreateWaylandSurfaceKHR.
		fakeWL.waylandPresSupportFunc = func(uintptr, uint32, uintptr) uint32 { return 0 }
		fakeWL.createWaylandSurfCalls = 0
		if h, err := devWL.CreateSurface(testWaylandTarget()); h != 0 || err == nil || fakeWL.createWaylandSurfCalls != 0 {
			t.Fatalf("unsupported Wayland queue: h=%d err=%v createCalls=%d", h, err, fakeWL.createWaylandSurfCalls)
		}
		fakeWL.waylandPresSupportFunc = nil
		// vkCreateWaylandSurfaceKHR failure and null handle return StageSurface.
		fakeWL.failCreateWaylandSurface = vkErrorOutOfHostMemory
		if h, err := devWL.CreateSurface(testWaylandTarget()); h != 0 || err == nil {
			t.Fatalf("createWaylandSurfaceKHR error = (%d, %v)", h, err)
		}
		fakeWL.failCreateWaylandSurface = vkSuccess
		sZero, err := newVKABIScratch(256)
		if err != nil {
			t.Fatal(err)
		}
		defer sZero.free()
		zeroAPI := zeroWaylandSurfaceAPI{fakeVulkanState: fakeWL}
		if _, err := createWaylandSurfaceWithScratch(zeroAPI, 0x100, testWaylandTarget(), sZero); err == nil {
			t.Fatal("expected createWaylandSurfaceWithScratch to reject null surface")
		}
		// vkGetPhysicalDeviceSurfaceSupportKHR false and error destroy created vkSurf.
		fakeWL.surfaceSupportFunc = func(uintptr, uint32, uint64) (uint32, int32) { return 0, vkSuccess }
		fakeWL.destroySurfaceCalls = 0
		if h, err := devWL.CreateSurface(testWaylandTarget()); h != 0 || err == nil || fakeWL.destroySurfaceCalls != 1 {
			t.Fatalf("surfaceSupport=0: h=%d err=%v destroyCalls=%d", h, err, fakeWL.destroySurfaceCalls)
		}
		fakeWL.surfaceSupportFunc = func(uintptr, uint32, uint64) (uint32, int32) { return 0, vkErrorSurfaceLostKHR }
		if h, err := devWL.CreateSurface(testWaylandTarget()); h != 0 || err == nil || fakeWL.destroySurfaceCalls != 2 {
			t.Fatalf("surfaceSupport err: h=%d err=%v destroyCalls=%d", h, err, fakeWL.destroySurfaceCalls)
		}
		fakeWL.surfaceSupportFunc = nil
		// Direct helper call covers default branch and zero-surface return check.
		sTmp, err := newVKABIScratch(256)
		if err != nil {
			t.Fatal(err)
		}
		defer sTmp.free()
		if _, err := createSurfaceWithScratch(fakeWL, 0x100, platform.SurfaceTarget{Kind: platform.SurfaceCanvas, CanvasID: 1}, sTmp); err == nil {
			t.Fatal("expected createSurfaceWithScratch to reject SurfaceCanvas")
		}
		surf, err := devWL.CreateSurface(testWaylandTarget())
		if err != nil || surf == 0 {
			t.Fatalf("CreateSurface(wayland) failed: (%d, %v)", surf, err)
		}
		devWL.ReleaseSurface(surf)
		// Closed device returns StageSurface.
		devWL.Close()
		if h, err := devWL.CreateSurface(testWaylandTarget()); h != 0 || err == nil {
			t.Fatalf("closed device CreateSurface = (%d, %v)", h, err)
		}

		// Xlib-only instance rejects valid Wayland target.
		fakeXL := newFakeWSIVulkan()
		devXL, repXL, err := openFakeWSIDevice(t, fakeXL, OpenOptions{}, false)
		if err != nil {
			t.Fatal(err)
		}
		if !repXL.XlibWSIEnabled || repXL.WaylandWSIEnabled {
			t.Fatalf("xlib-only flags mismatch: %+v", repXL)
		}
		if h, err := devXL.CreateSurface(testWaylandTarget()); h != 0 || err == nil {
			t.Fatalf("xlib-only CreateSurface(wayland) = (%d, %v)", h, err)
		}
		devXL.Close()

		// Dual WSI enables VK_KHR_surface exactly once.
		fakeBoth := newFakeWSIVulkan()
		fakeBoth.instanceExts = append(fakeBoth.instanceExts, vkKhrWaylandSurfaceName)
		devBoth, repBoth, err := openFakeWSIDevice(t, fakeBoth, OpenOptions{}, false)
		if err != nil {
			t.Fatal(err)
		}
		if !repBoth.XlibWSIEnabled || !repBoth.WaylandWSIEnabled || !repBoth.SwapchainEnabled {
			t.Fatalf("dual WSI flags mismatch: %+v", repBoth)
		}
		if n := countString(fakeBoth.observedInstExts, vkKhrSurfaceName); n != 1 {
			t.Fatalf("dual WSI VK_KHR_surface count = %d in %v, want 1", n, fakeBoth.observedInstExts)
		}
		devBoth.Close()

		// Wayland-only instance without device VK_KHR_swapchain degrades to 6 templates.
		fakeNoSC := newFakeWaylandWSIVulkan()
		fakeNoSC.physDevices[2].extensions = nil
		devNoSC, repNoSC, err := openFakeWSIDevice(t, fakeNoSC, OpenOptions{}, false)
		if err != nil {
			t.Fatal(err)
		}
		if len(devNoSC.renderPasses) != 6 || !repNoSC.WaylandWSIEnabled || repNoSC.SwapchainEnabled {
			t.Fatalf("no-swapchain wayland mismatch: templates=%d rep=%+v", len(devNoSC.renderPasses), repNoSC)
		}
		if h, err := devNoSC.CreateSurface(testWaylandTarget()); h != 0 || err == nil {
			t.Fatalf("CreateSurface without swapchain = (%d, %v)", h, err)
		}
		devNoSC.Close()
	})

	t.Run("open_compatible_surface_multi_gpu_env_and_lifo", func(t *testing.T) {
		wlTarget := testWaylandTarget()

		// Missing VK_KHR_wayland_surface -> StageSurface.
		fakeMissing := newFakeWSIVulkan()
		_, _, err := openFakeWSIDevice(t, fakeMissing, OpenOptions{CompatibleSurface: &wlTarget}, false)
		if st, ok := webgpu.StageOf(err); !ok || st != webgpu.StageSurface {
			t.Fatalf("missing wayland ext stage=(%v,%v) err=%v", st, ok, err)
		}

		// Probe surface creation error -> StageSurface.
		fakeFail := newFakeWaylandWSIVulkan()
		fakeFail.failCreateWaylandSurface = vkErrorOutOfHostMemory
		_, _, err = openFakeWSIDevice(t, fakeFail, OpenOptions{CompatibleSurface: &wlTarget}, false)
		if st, ok := webgpu.StageOf(err); !ok || st != webgpu.StageSurface {
			t.Fatalf("probe surface fail stage=(%v,%v) err=%v", st, ok, err)
		}

		// Early exit destroys probeSurface before destroyInstance (LIFO, VUID-00629).
		fakeLIFO := newFakeWaylandWSIVulkan()
		fakeLIFO.failEnumPhys = vkErrorOutOfHostMemory
		_, _, err = openFakeWSIDevice(t, fakeLIFO, OpenOptions{CompatibleSurface: &wlTarget}, false)
		if st, ok := webgpu.StageOf(err); !ok || st != webgpu.StageAdapter {
			t.Fatalf("early exit stage=(%v,%v) err=%v", st, ok, err)
		}
		ds := slices.Index(fakeLIFO.events, "destroySurfaceKHR")
		di := slices.Index(fakeLIFO.events, "destroyInstance")
		if ds < 0 || di < 0 || ds > di {
			t.Fatalf("LIFO destroy order violated: events=%v", fakeLIFO.events)
		}

		// Multi-GPU: card 0x33 is Mesa (rejected by MESA_VK_WSI_PRESENT_MODE=mailbox),
		// card 0x44 is non-Mesa (driverID=4) and only gfx family 1 passes both Wayland and surface checks.
		t.Setenv("MESA_VK_WSI_PRESENT_MODE", "mailbox")
		t.Setenv("MESA_VK_WSI_HEADLESS_SWAPCHAIN", "")
		fakeMulti := newFakeWaylandWSIVulkan()
		fakeMulti.surfacePresentModes = []uint32{vkPresentModeFIFOKHR, vkPresentModeMailboxKHR}
		fakeMulti.physDevices = append(fakeMulti.physDevices, fakePhysDevice{
			handle:            0x44,
			name:              "non-mesa-present-gpu",
			apiVersion:        vkAPIVersion12,
			driverID:          4,
			timelineSemaphore: true,
			queueFamilyFlags:  []uint32{vkQueueGraphicsBit, vkQueueGraphicsBit},
			extensions:        []string{vkKhrSwapchainName},
		})
		fakeMulti.waylandPresSupportFunc = func(phys uintptr, family uint32, _ uintptr) uint32 {
			if phys == 0x33 || (phys == 0x44 && family == 1) {
				return vkTrue
			}
			return 0
		}
		fakeMulti.surfaceSupportFunc = func(phys uintptr, family uint32, _ uint64) (uint32, int32) {
			if phys == 0x33 || (phys == 0x44 && family == 1) {
				return vkTrue, vkSuccess
			}
			return 0, vkSuccess
		}
		dev, rep, err := openFakeWSIDevice(t, fakeMulti, OpenOptions{CompatibleSurface: &wlTarget}, false)
		if err != nil {
			t.Fatalf("multi-GPU open failed: %v", err)
		}
		if rep.Selected == nil || rep.Selected.Name != "non-mesa-present-gpu" || fakeMulti.observedCreateDevFam != 1 {
			t.Fatalf("selected=%+v family=%d, want non-mesa-present-gpu family=1", rep.Selected, fakeMulti.observedCreateDevFam)
		}
		dev.Close()

		// Present-modes query error in checkWaylandProbeCompatibility -> StageAdapter.
		fakeModesErr := newFakeWaylandWSIVulkan()
		fakeModesErr.failSurfaceModes = vkErrorSurfaceLostKHR
		_, _, err = openFakeWSIDevice(t, fakeModesErr, OpenOptions{CompatibleSurface: &wlTarget}, false)
		if st, ok := webgpu.StageOf(err); !ok || st != webgpu.StageAdapter {
			t.Fatalf("present modes query error stage=(%v,%v) err=%v", st, ok, err)
		}

		// Queue passes WaylandPresentationSupportKHR but fails SurfaceSupportKHR -> StageAdapter.
		t.Setenv("MESA_VK_WSI_PRESENT_MODE", "")
		fakeHalf := newFakeWaylandWSIVulkan()
		fakeHalf.surfaceSupportFunc = func(uintptr, uint32, uint64) (uint32, int32) { return 0, vkSuccess }
		_, _, err = openFakeWSIDevice(t, fakeHalf, OpenOptions{CompatibleSurface: &wlTarget}, false)
		if st, ok := webgpu.StageOf(err); !ok || st != webgpu.StageAdapter || !errors.Is(err, webgpu.ErrNoAdapter) {
			t.Fatalf("half-support stage=(%v,%v) err=%v", st, ok, err)
		}
	})

	t.Run("extent_clamping_path_ab_and_6step_teardown", func(t *testing.T) {
		fake := newFakeWaylandWSIVulkan()
		dev, _, err := openFakeWSIDevice(t, fake, OpenOptions{}, false)
		if err != nil {
			t.Fatal(err)
		}
		surf, err := dev.CreateSurface(testWaylandTarget())
		if err != nil {
			t.Fatal(err)
		}
		s := dev.handles[uint64(surf)].(*surfaceRes)

		// currentExtent == 0xFFFFFFFF clamps to [minImageExtent, maxImageExtent].
		fake.surfaceCaps.currentExtent = vkExtent2D{width: vkExtentSpecialValue, height: vkExtentSpecialValue}
		fake.surfaceCaps.minImageExtent = vkExtent2D{width: 16, height: 12}
		fake.surfaceCaps.maxImageExtent = vkExtent2D{width: 128, height: 96}
		dev.ConfigureSurface(surf, webgpu.SurfaceConfiguration{
			Format: webgpu.TextureFormatBGRA8Unorm, Usage: webgpu.TextureUsageRenderAttachment, Width: 8, Height: 64,
		})
		if dev.Fault() != nil || s.state != surfaceReady || s.activeBundle.width != 16 || s.activeBundle.height != 64 {
			t.Fatalf("clamped min mismatch: fault=%v state=%d bundle=%+v", dev.Fault(), s.state, s.activeBundle)
		}
		// Exceeding maxImageExtent clamps below requested -> surfaceNeedRecreate.
		dev.ConfigureSurface(surf, webgpu.SurfaceConfiguration{
			Format: webgpu.TextureFormatBGRA8Unorm, Usage: webgpu.TextureUsageRenderAttachment, Width: 256, Height: 64,
		})
		if dev.Fault() != nil || s.state != surfaceNeedRecreate || s.activeBundle != nil {
			t.Fatalf("clamped max mismatch: fault=%v state=%d bundle=%v", dev.Fault(), s.state, s.activeBundle)
		}

		// Restore valid caps and verify Path A & Path B release plus 6-step teardown order.
		fake.surfaceCaps.maxImageExtent = vkExtent2D{width: 1024, height: 1024}
		cfg := webgpu.SurfaceConfiguration{
			Format: webgpu.TextureFormatBGRA8Unorm, Usage: webgpu.TextureUsageRenderAttachment, Width: 64, Height: 48,
		}
		dev.ConfigureSurface(surf, cfg)
		texA, stA := dev.CurrentTexture(surf)
		if texA == 0 || stA != webgpu.SurfaceStatusOptimal {
			t.Fatalf("Path A CurrentTexture = (%d, %d)", texA, stA)
		}
		dev.ReleaseTexture(texA)
		if s.state != surfaceNeedRecreate || s.acquired != nil {
			t.Fatalf("Path A release mismatch: state=%d acquired=%v", s.state, s.acquired)
		}

		dev.ConfigureSurface(surf, cfg)
		texB, _ := dev.CurrentTexture(surf)
		cmdB := recordMinimalDrawCmd(t, dev, texB, cfg.Format)
		dev.Submit(cmdB)
		dev.ReleaseCommandBuffer(cmdB)
		dev.ReleaseTexture(texB)
		if s.state != surfaceNeedRecreate || s.acquired != nil {
			t.Fatalf("Path B release mismatch: state=%d acquired=%v", s.state, s.acquired)
		}

		dev.ConfigureSurface(surf, cfg)
		tLast, _ := dev.CurrentTexture(surf)
		vLast := dev.CreateTextureView(tLast)
		enc := dev.CreateCommandEncoder()
		p := dev.BeginRenderPass(enc, webgpu.RenderPassDescriptor{ColorAttachment: webgpu.RenderPassColorAttachment{View: vLast}})
		dev.EndRenderPass(p)
		cmdLast := dFinishAndRelease(t, dev, enc)
		dev.Submit(cmdLast)
		dev.ReleaseCommandBuffer(cmdLast)
		dev.WaitIdle()
		fake.events = nil
		dev.ReleaseSurface(surf)
		dev.ReleaseTextureView(vLast)
		dev.ReleaseTexture(tLast)
		idx := func(ev string) int { return slices.Index(fake.events, ev) }
		qwi, dfb, div, dsc, dsem, dsur := idx("queueWaitIdle"), idx("destroyFramebuffer"), idx("destroyImageView"), idx("destroySwapchainKHR"), idx("destroySemaphore"), idx("destroySurfaceKHR")
		if qwi < 0 || dfb < 0 || div < 0 || dsc < 0 || dsem < 0 || dsur < 0 ||
			!(qwi < dfb && dfb < div && div < dsc && dsc < dsem && dsem < dsur) {
			t.Fatalf("6-step teardown order violated: events=%v", fake.events)
		}
		dev.Close()
	})
}

type waylandVKNativeHandler struct {
	mu      sync.Mutex
	resized bool
	bufW    int
	bufH    int
	sizer   platform.BufferSizer
}

func (h *waylandVKNativeHandler) Frame(platform.FrameInfo) {}
func (h *waylandVKNativeHandler) Resized(_, _, _ float32) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.sizer != nil {
		h.bufW, h.bufH = h.sizer.BufferSize()
		if h.bufW > 0 && h.bufH > 0 {
			h.resized = true
		}
	}
}
func (h *waylandVKNativeHandler) StateChanged()    {}
func (h *waylandVKNativeHandler) Moved()           {}
func (h *waylandVKNativeHandler) TitleBarChanged() {}
func (h *waylandVKNativeHandler) WindowRegionAt(float32, float32) platform.WindowRegion {
	return platform.WindowRegionClient
}
func (h *waylandVKNativeHandler) Pointer(platform.PointerEvent)     {}
func (h *waylandVKNativeHandler) Scroll(platform.ScrollEvent)       {}
func (h *waylandVKNativeHandler) Key(platform.KeyEvent) bool        { return false }
func (h *waylandVKNativeHandler) Text(string)                       {}
func (h *waylandVKNativeHandler) Preedit(platform.PreeditEvent)     {}
func (h *waylandVKNativeHandler) IMECommit(platform.IMECommitEvent) {}
func (h *waylandVKNativeHandler) ReplaceText(int, int, string)      {}
func (h *waylandVKNativeHandler) SelectText(int, int)               {}
func (h *waylandVKNativeHandler) TextState() (platform.TextState, bool) {
	return platform.TextState{}, false
}
func (h *waylandVKNativeHandler) TextRect(int, int) (float32, float32, float32, float32, bool) {
	return 0, 0, 0, 0, false
}
func (h *waylandVKNativeHandler) TextIndexAt(float32, float32) int { return -1 }
func (h *waylandVKNativeHandler) FocusChanged(bool)                {}
func (h *waylandVKNativeHandler) VisibilityChanged(bool)           {}
func (h *waylandVKNativeHandler) CloseRequested() bool             { return true }
func (h *waylandVKNativeHandler) Closed()                          {}
func (h *waylandVKNativeHandler) AXAction(string, string)          {}
func (h *waylandVKNativeHandler) HostEvent(string, any)            {}

func postVKNativeWaylandUI(t *testing.T, p platform.Platform, fn func()) {
	t.Helper()
	done := make(chan struct{})
	p.Post(func() {
		defer close(done)
		fn()
	})
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for Wayland UI thread callback")
	}
}

func openTestVKNativeWaylandWindow(t *testing.T, w, h float32) (
	platform.Platform,
	platform.Window,
	platform.BufferSizer,
	platform.PresentationController,
	platform.SurfaceTarget,
	*waylandVKNativeHandler,
) {
	t.Helper()
	if os.Getenv("WAYLAND_DISPLAY") == "" {
		if os.Getenv("AMBI_REQUIRE_VULKAN") == "1" {
			t.Fatal("WAYLAND_DISPLAY not set with AMBI_REQUIRE_VULKAN=1")
		}
		t.Skip("WAYLAND_DISPLAY not set")
	}
	p, err := wayland.New(func(target platform.SurfaceTarget) error {
		if target.Kind != platform.SurfaceWayland || target.WaylandDisplay == 0 || target.WaylandSurface == 0 {
			return errors.New("invalid Wayland probe surface target")
		}
		return nil
	})
	if err != nil {
		t.Fatalf("wayland.New failed: %v", err)
	}
	handler := &waylandVKNativeHandler{}
	readyCh := make(chan error, 1)
	runDone := make(chan error, 1)
	var (
		win      platform.Window
		sizer    platform.BufferSizer
		presCtrl platform.PresentationController
		target   platform.SurfaceTarget
	)
	go func() {
		runDone <- p.Run(func() {
			nw, winErr := p.NewWindow(platform.WindowOptions{
				Title: "ambi-vk-wayland-3b", Width: w, Height: h, Resizable: true,
			}, handler)
			if winErr != nil {
				readyCh <- winErr
				p.Quit()
				return
			}
			var _ interface{ Close() } = nw
			bs, okBS := nw.(platform.BufferSizer)
			pc, okPC := nw.(platform.PresentationController)
			if !okBS || !okPC {
				nw.Close()
				readyCh <- errors.New("wayland window missing BufferSizer or PresentationController")
				p.Quit()
				return
			}
			handler.mu.Lock()
			handler.sizer = bs
			handler.mu.Unlock()
			win, sizer, presCtrl = nw, bs, pc
			target = nw.Target()
			readyCh <- nil
		})
	}()
	if err := <-readyCh; err != nil {
		<-runDone
		t.Fatalf("Wayland window setup failed: %v", err)
	}
	t.Cleanup(func() {
		p.Post(func() {
			if win != nil {
				win.Close()
			}
			p.Quit()
		})
		if runErr := <-runDone; runErr != nil {
			t.Errorf("wayland Run exited with error: %v", runErr)
		}
	})

	deadline := time.Now().Add(5 * time.Second)
	for {
		var configured bool
		var bw, bh int
		postVKNativeWaylandUI(t, p, func() {
			bw, bh = sizer.BufferSize()
			handler.mu.Lock()
			configured = handler.resized
			handler.mu.Unlock()
		})
		if configured && bw > 0 && bh > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for Wayland initial configure (resized=%v buf=%dx%d)", configured, bw, bh)
		}
		time.Sleep(5 * time.Millisecond)
	}
	return p, win, sizer, presCtrl, target, handler
}

func waitPreparedWaylandFrame(t *testing.T, p platform.Platform, presCtrl platform.PresentationController) platform.PresentationFrame {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		var pf platform.PresentationFrame
		postVKNativeWaylandUI(t, p, func() {
			pf = presCtrl.PreparePresent()
		})
		if pf != nil {
			return pf
		}
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for non-nil PreparePresent frame")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestSurfaceWaylandLavapipeValidationAndPixels(t *testing.T) {
	p, win, sizer, presCtrl, target, _ := openTestVKNativeWaylandWindow(t, 64, 48)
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
		t.Fatalf("OpenWithOptions(Wayland CompatibleSurface) failed: %v", err)
	}
	t.Cleanup(func() { dev.Close() })
	if !rep.WaylandWSIEnabled || !rep.SwapchainEnabled {
		t.Fatalf("expected Wayland WSI enabled on Lavapipe Wayland, rep=%+v", rep)
	}
	surf, err := dev.CreateSurface(target)
	if err != nil {
		t.Fatalf("CreateSurface(Wayland) failed: %v", err)
	}
	t.Cleanup(func() { dev.ReleaseSurface(surf) })
	caps := dev.SurfaceCapabilities(surf)
	if len(caps.Formats) == 0 || len(caps.AlphaModes) == 0 {
		t.Fatalf("empty Wayland surface caps: %+v", caps)
	}
	fmtChoice := caps.Formats[0]

	var initW, initH int
	postVKNativeWaylandUI(t, p, func() {
		initW, initH = sizer.BufferSize()
	})
	if initW <= 0 || initH <= 0 {
		t.Fatalf("invalid initial Wayland BufferSize: %dx%d", initW, initH)
	}

	presentOne := func(build func(tex webgpu.Texture) webgpu.CommandBuffer) webgpu.SurfaceStatus {
		pf := waitPreparedWaylandFrame(t, p, presCtrl)
		presented := false
		defer func() {
			postVKNativeWaylandUI(t, p, func() {
				presCtrl.CompletePresent(pf, presented)
			})
		}()
		tex, st := dev.CurrentTexture(surf)
		if tex == 0 || (st != webgpu.SurfaceStatusOptimal && st != webgpu.SurfaceStatusSuboptimal) {
			return st
		}
		cmd := build(tex)
		dev.Submit(cmd)
		dev.ReleaseCommandBuffer(cmd)
		pf.BeforePresent()
		pst := dev.Present(surf)
		dev.ReleaseTexture(tex)
		presented = pst == webgpu.SurfaceStatusOptimal || pst == webgpu.SurfaceStatusSuboptimal
		return pst
	}

	// 1. Pure RenderAttachment path (200 frames + zero leak check).
	dev.ConfigureSurface(surf, webgpu.SurfaceConfiguration{
		Format: fmtChoice, Usage: webgpu.TextureUsageRenderAttachment,
		Width: uint32(initW), Height: uint32(initH), AlphaMode: caps.AlphaModes[0],
	})
	for i := range 200 {
		pst := presentOne(func(tex webgpu.Texture) webgpu.CommandBuffer {
			return recordMinimalDrawCmd(t, dev, tex, fmtChoice)
		})
		if pst != webgpu.SurfaceStatusOptimal && pst != webgpu.SurfaceStatusSuboptimal {
			t.Fatalf("frame %d Present = %d", i, pst)
		}
	}

	// 2. Extended usage: RenderPass -> CopyTextureToBuffer pixel check (<= 1 LSB).
	dev.ConfigureSurface(surf, webgpu.SurfaceConfiguration{
		Format: fmtChoice,
		Usage:  webgpu.TextureUsageRenderAttachment | webgpu.TextureUsageCopySource | webgpu.TextureUsageTextureBinding,
		Width:  uint32(initW), Height: uint32(initH), AlphaMode: caps.AlphaModes[0],
	})
	readBuf := dev.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageCopyDestination | webgpu.BufferUsageMapRead, Size: 256})
	t.Cleanup(func() { dev.ReleaseBuffer(readBuf) })
	pstExt := presentOne(func(texExt webgpu.Texture) webgpu.CommandBuffer {
		viewExt := dev.CreateTextureView(texExt)
		encExt := dev.CreateCommandEncoder()
		rp := dev.BeginRenderPass(encExt, webgpu.RenderPassDescriptor{
			ColorAttachment: webgpu.RenderPassColorAttachment{
				View:           viewExt,
				LoadOperation:  webgpu.LoadOperationClear,
				StoreOperation: webgpu.StoreOperationStore,
				ClearValue:     webgpu.Color{Red: 1.0, Green: 0.0, Blue: 0.0, Alpha: 1.0},
			},
		})
		dev.EndRenderPass(rp)
		dev.CopyTextureToBuffer(encExt, webgpu.TextureCopy{Texture: texExt}, webgpu.BufferCopy{Buffer: readBuf, Layout: webgpu.TextureDataLayout{BytesPerRow: 256}}, webgpu.Extent3D{Width: 1, Height: 1, DepthOrArrayLayers: 1})
		cmd := dFinishAndRelease(t, dev, encExt)
		dev.ReleaseTextureView(viewExt)
		return cmd
	})
	if pstExt != webgpu.SurfaceStatusOptimal && pstExt != webgpu.SurfaceStatusSuboptimal {
		t.Fatalf("extended Present = %d", pstExt)
	}

	var gotPixel [4]byte
	var mapErr error
	dev.MapRead(readBuf, 0, 4, func(b []byte, err error) {
		mapErr = err
		copy(gotPixel[:], b)
	})
	if mapErr != nil {
		t.Fatalf("MapRead failed: %v", mapErr)
	}
	wantR, wantB := uint8(255), uint8(0)
	if fmtChoice == webgpu.TextureFormatBGRA8Unorm {
		wantR, wantB = 0, 255
	}
	absDiff := func(a, b uint8) int {
		if a > b {
			return int(a - b)
		}
		return int(b - a)
	}
	if absDiff(gotPixel[0], wantR) > 1 || absDiff(gotPixel[1], 0) > 1 || absDiff(gotPixel[2], wantB) > 1 || absDiff(gotPixel[3], 255) > 1 {
		t.Fatalf("extended Wayland readback pixel mismatch for format %d: got=%v want=[%d 0 %d 255]", fmtChoice, gotPixel, wantR, wantB)
	}

	// 3. Extended usage without prior RenderPass (swapchainNeedsPreInit path).
	pstPre := presentOne(func(texPre webgpu.Texture) webgpu.CommandBuffer {
		encPre := dev.CreateCommandEncoder()
		dev.CopyTextureToBuffer(encPre, webgpu.TextureCopy{Texture: texPre}, webgpu.BufferCopy{Buffer: readBuf, Layout: webgpu.TextureDataLayout{BytesPerRow: 256}}, webgpu.Extent3D{Width: 1, Height: 1, DepthOrArrayLayers: 1})
		return dFinishAndRelease(t, dev, encPre)
	})
	if pstPre != webgpu.SurfaceStatusOptimal && pstPre != webgpu.SurfaceStatusSuboptimal {
		t.Fatalf("pre-init Present = %d", pstPre)
	}

	// 4. Resize via SetSize and present again using the updated BufferSize.
	postVKNativeWaylandUI(t, p, func() {
		if rs, ok := win.(interface{ SetSize(float32, float32) }); ok {
			rs.SetSize(96, 72)
		}
	})
	var newW, newH int
	deadline := time.Now().Add(2 * time.Second)
	for {
		postVKNativeWaylandUI(t, p, func() {
			newW, newH = sizer.BufferSize()
		})
		if (newW != initW || newH != initH) && newW > 0 && newH > 0 {
			break
		}
		if time.Now().After(deadline) {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if newW <= 0 || newH <= 0 {
		t.Fatalf("invalid resized Wayland BufferSize: %dx%d", newW, newH)
	}
	dev.ConfigureSurface(surf, webgpu.SurfaceConfiguration{
		Format: fmtChoice, Usage: webgpu.TextureUsageRenderAttachment,
		Width: uint32(newW), Height: uint32(newH), AlphaMode: caps.AlphaModes[0],
	})
	pstR := presentOne(func(texR webgpu.Texture) webgpu.CommandBuffer {
		return recordMinimalDrawCmd(t, dev, texR, fmtChoice)
	})
	if pstR != webgpu.SurfaceStatusOptimal && pstR != webgpu.SurfaceStatusSuboptimal {
		t.Fatalf("resized Present = %d", pstR)
	}

	dev.ReleaseBuffer(readBuf)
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
