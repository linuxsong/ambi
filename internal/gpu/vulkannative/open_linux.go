//go:build linux && !android && (amd64 || arm64)

package vulkannative

import (
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
	"github.com/linuxsong/ambi/internal/platform"
)

const validationEnv = "AMBI_VK_VALIDATION"

// Available reports whether the system Vulkan loader (libvulkan.so.1) can be
// loaded with the required global entry points.
func Available() bool {
	_, err := defaultVulkanLoader()
	return err == nil
}

// Open selects a compatible Vulkan 1.2 adapter and creates a Device.
func Open() (*Device, error) {
	dev, _, err := OpenWithOptions(OpenOptions{})
	return dev, err
}

// OpenWithOptions initializes Vulkan 1.2, enumerates and filters physical
// devices per AMBI_GPU_ADAPTER and opts, opens a logical device with an
// exclusive ABI scratch buffer and pure-Go memory allocator, and returns a
// read-only OpenReport alongside any error.
func OpenWithOptions(opts OpenOptions) (*Device, *OpenReport, error) {
	return openWithOptionsWith(
		func() (vkProbeAPI, error) {
			loader, err := defaultVulkanLoader()
			if err != nil {
				return nil, err
			}
			return realVKProbeAPI{loader: loader}, nil
		},
		func() (*vkABIScratch, error) {
			return newVKABIScratch(defaultScratchCap)
		},
		opts,
		os.Stderr,
		os.Getenv(validationEnv) == "1",
	)
}

func openWithOptionsWith(
	loadAPI func() (vkProbeAPI, error),
	newScratch func() (*vkABIScratch, error),
	opts OpenOptions,
	diagWriter io.Writer,
	enableValidation bool,
) (*Device, *OpenReport, error) {
	filterRaw, maxInFlight := normalizeOpenOptions(opts)
	filter := parseAdapterFilter(filterRaw)
	rep := &OpenReport{
		FormatVersion: DiagnosticReportVersion,
		Backend:       webgpu.BackendVulkan,
		AdapterFilter: filter.raw,
		MaxInFlight:   maxInFlight,
	}
	finishErr := func(stage webgpu.Stage, err error) (*Device, *OpenReport, error) {
		tagged := webgpu.ForceStage(stage, err)
		rep.ErrorStage = stage
		rep.Error = tagged.Error()
		emitDiagnosticReportTo(diagWriter, rep, opts.SuppressDiagnosticPrint)
		return nil, rep, tagged
	}

	if opts.CompatibleSurface != nil {
		if err := validateSurfaceTarget(*opts.CompatibleSurface); err != nil {
			return finishErr(webgpu.StageSurface, err)
		}
	}
	if webgpu.ConsumeFault(webgpu.FaultInstance) {
		return finishErr(webgpu.StageLibrary, errors.New("gpu: Vulkan instance init failed (injected fault)"))
	}
	api, err := loadAPI()
	if err != nil {
		return finishErr(webgpu.StageLibrary, err)
	}
	probeScratch, err := newScratch()
	if err != nil {
		return finishErr(webgpu.StageLibrary, err)
	}
	defer probeScratch.free()

	if _, err := verifyInstanceVersion(api, probeScratch); err != nil {
		return finishErr(webgpu.StageLibrary, err)
	}

	if enableValidation {
		if err := ensureValidationLayer(api, probeScratch); err != nil {
			return finishErr(webgpu.StageLibrary, err)
		}
	}
	instExts, extErr := queryInstanceExtensions(api, probeScratch, enableValidation)
	if extErr != nil && opts.CompatibleSurface != nil {
		return finishErr(webgpu.StageSurface, extErr)
	}
	if extErr != nil && enableValidation {
		return finishErr(webgpu.StageLibrary, extErr)
	}
	wsi := wsiInstanceExts{
		xlib:                extErr == nil && instExts.hasKHRSurface && instExts.hasKHRXlibSurface,
		wayland:             extErr == nil && instExts.hasKHRSurface && instExts.hasKHRWaylandSurface,
		swapchainColorspace: extErr == nil && instExts.hasKHRSurface && (instExts.hasKHRXlibSurface || instExts.hasKHRWaylandSurface) && instExts.hasExtSwapchainColorspace,
	}
	if opts.CompatibleSurface != nil {
		switch opts.CompatibleSurface.Kind {
		case platform.SurfaceXlib:
			if !wsi.xlib {
				return finishErr(webgpu.StageSurface, errors.New("vulkannative: VK_KHR_surface or VK_KHR_xlib_surface is unavailable"))
			}
		case platform.SurfaceWayland:
			if !wsi.wayland {
				return finishErr(webgpu.StageSurface, errors.New("vulkannative: VK_KHR_surface or VK_KHR_wayland_surface is unavailable"))
			}
		default:
			return finishErr(webgpu.StageSurface, fmt.Errorf("vulkannative: unsupported surface kind %d", opts.CompatibleSurface.Kind))
		}
	}

	var collector *debugCollector
	var collectorToken uintptr
	keepInstance := false
	if enableValidation {
		if !instExts.hasDebugUtils {
			return finishErr(webgpu.StageLibrary, fmt.Errorf("%w: %s", errDebugUtilsExtUnavailable, vkExtDebugUtilsName))
		}
		if !instExts.hasValFeatures {
			return finishErr(webgpu.StageLibrary, fmt.Errorf("%w: %s", errValidationFeaturesUnavailable, vkExtValidationFeaturesName))
		}
		collector = &debugCollector{}
		collectorToken = registerDebugCollector(collector)
		defer func() {
			if !keepInstance && collectorToken != 0 {
				unregisterDebugCollector(collectorToken)
			}
		}()
	}

	instance, instAPI, messenger, err := createVulkanInstance(api, probeScratch, "ambi", enableValidation, wsi, collectorToken)
	defer func() {
		if keepInstance {
			return
		}
		if instAPI != nil && instance != 0 && messenger != 0 {
			instAPI.destroyDebugUtilsMessengerEXT(instance, messenger)
		}
		if instAPI != nil && instance != 0 {
			instAPI.destroyInstance(instance)
		}
	}()
	if err != nil {
		stage := webgpu.StageLibrary
		if errors.Is(err, webgpu.ErrNoAdapter) {
			stage = webgpu.StageAdapter
		}
		return finishErr(stage, err)
	}
	if collector != nil {
		collector.setSyncValEnabled(true)
	}

	var probeSurface uint64
	if opts.CompatibleSurface != nil {
		probeSurface, err = createSurfaceWithScratch(instAPI, instance, *opts.CompatibleSurface, probeScratch)
		if err != nil {
			return finishErr(webgpu.StageSurface, err)
		}
		// Registered after destroyInstance defer so LIFO teardown destroys probeSurface first (VUID-00629).
		defer func() {
			if probeSurface != 0 {
				instAPI.destroySurfaceKHR(instance, probeSurface)
			}
		}()
	}

	if webgpu.ConsumeFault(webgpu.FaultAdapter) {
		return finishErr(webgpu.StageAdapter, fmt.Errorf("%w: Vulkan adapter enumeration failed (injected fault)", webgpu.ErrNoAdapter))
	}
	devices, candidates, err := enumerateDeviceCandidates(instAPI, instance, probeSurface, opts.CompatibleSurface, probeScratch)
	if err != nil {
		return finishErr(webgpu.StageAdapter, fmt.Errorf("%w: %w", webgpu.ErrNoAdapter, err))
	}
	if len(candidates) == 0 {
		return finishErr(webgpu.StageAdapter, fmt.Errorf("%w: no Vulkan physical devices found", webgpu.ErrNoAdapter))
	}

	planned, diags := planVulkanCandidates(candidates, filter, opts)
	rep.Candidates = diags
	if len(planned) == 0 {
		return finishErr(webgpu.StageAdapter, fmt.Errorf("%w: %s", webgpu.ErrNoAdapter, FormatCandidateSummary(diags)))
	}

	dev, selectedIdx, openErr := openFirstPlannedDevice(instAPI, devices, planned, diags, probeScratch, newScratch, wsi, maxInFlight)
	if openErr != nil {
		return finishErr(webgpu.StageDevice, openErr)
	}

	sel := devices[selectedIdx]
	selInfo := sel.snap.adapterInfo
	rep.Selected = &selInfo
	rep.DeviceUUID = sel.snap.deviceUUIDString()
	rep.MaxMemoryAllocationCount = sel.snap.maxMemoryAllocationCount
	rep.NonCoherentAtomSize = sel.snap.nonCoherentAtomSize
	rep.MaxMemoryAllocationSize = sel.snap.maxMemoryAllocationSize
	rep.ChannelBFeatures = sel.snap.channelBFeatures()
	rep.XlibWSIEnabled = dev.wsiCaps.hasXlibWSI
	rep.WaylandWSIEnabled = dev.wsiCaps.hasWaylandWSI
	rep.SwapchainEnabled = dev.wsiCaps.hasSwapchain
	rep.SwapchainColorspaceEnabled = dev.wsiCaps.hasSwapchainColorspace

	dev.instance = instance
	dev.instFn = instAPI
	dev.messenger = messenger
	dev.collectorToken = collectorToken
	dev.collector = collector
	dev.report = rep
	keepInstance = true

	emitDiagnosticReportTo(diagWriter, rep, opts.SuppressDiagnosticPrint)
	return dev, rep, nil
}

func openFirstPlannedDevice(
	instAPI vkInstanceAPI,
	devices []selectedDevice,
	planned []int,
	diags []CandidateDiagnostic,
	probeScratch *vkABIScratch,
	newScratch func() (*vkABIScratch, error),
	wsi wsiInstanceExts,
	maxInFlight int,
) (*Device, int, error) {
	var deepestErr error
	for _, idx := range planned {
		if webgpu.ConsumeFault(webgpu.FaultDevice) {
			err := errors.New("gpu: Vulkan logical device creation failed (injected fault)")
			diags[idx].Status = "failed"
			diags[idx].Reason = "injected device creation fault"
			diags[idx].Stage = webgpu.StageDevice
			deepestErr = err
			continue
		}
		sel := devices[idx]
		enableSwapchain := wsi.any() && sel.snap.hasSwapchain
		vkDev, devAPI, err := createVulkanDevice(instAPI, sel.phys, sel.snap.graphicsQueueFamily, enableSwapchain, probeScratch)
		if err != nil {
			diags[idx].Status = "failed"
			diags[idx].Reason = err.Error()
			diags[idx].Stage = webgpu.StageDevice
			deepestErr = err
			continue
		}
		// Device owns its own exclusive scratch buffer, never sharing probeScratch.
		devScratch, scratchErr := newScratch()
		if scratchErr != nil {
			devAPI.destroyDevice(vkDev)
			diags[idx].Status = "failed"
			diags[idx].Reason = scratchErr.Error()
			diags[idx].Stage = webgpu.StageDevice
			deepestErr = scratchErr
			continue
		}
		wsiCaps := deviceWSICaps{
			hasXlibWSI:             wsi.xlib,
			hasWaylandWSI:          wsi.wayland,
			hasSwapchain:           enableSwapchain,
			hasSwapchainColorspace: wsi.any() && wsi.swapchainColorspace,
		}
		dev, devErr := newVulkanDevice(0, nil, 0, 0, nil, sel, vkDev, devAPI, devScratch, nil, maxInFlight, wsiCaps)
		if devErr != nil {
			devScratch.free()
			devAPI.destroyDevice(vkDev)
			diags[idx].Status = "failed"
			diags[idx].Reason = devErr.Error()
			diags[idx].Stage = webgpu.StageDevice
			deepestErr = devErr
			continue
		}
		diags[idx].Status = "selected"
		markUntriedCandidates(diags)
		return dev, idx, nil
	}
	if deepestErr == nil {
		deepestErr = errors.New("vulkannative: no candidate device could be opened")
	}
	return nil, -1, fmt.Errorf("%w: %s", deepestErr, FormatCandidateSummary(diags))
}
