//go:build linux && !android && (amd64 || arm64)

package vulkannative

import (
	"bytes"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
	"github.com/linuxsong/ambi/internal/platform"
)

const maxIncompleteRetries = 8

var (
	errValidationLayerUnavailable    = errors.New("vulkannative: VK_LAYER_KHRONOS_validation is not installed")
	errDebugUtilsExtUnavailable      = errors.New("vulkannative: VK_EXT_debug_utils is not available")
	errValidationFeaturesUnavailable = errors.New("vulkannative: VK_EXT_validation_features is not available")
)

type formatProbeResult struct {
	format              uint32
	linearFeatures      uint32
	optimalFeatures     uint32
	bufferFeatures      uint32
	imageSupported      bool
	drmModifierLinked   bool
	drmModifierCount    uint32
	drmModifierFeatures uint32
	drmModifierSampled  bool
}

type probeSnapshot struct {
	instanceVersion                    uint32
	deviceName                         string
	vendorID                           uint32
	deviceID                           uint32
	deviceType                         uint32
	maxImageDimension2D                uint32
	apiVersion                         uint32
	driverID                           uint32
	driverName                         string
	driverInfo                         string
	deviceUUID                         [vkUUIDSize]byte
	graphicsQueueFamily                uint32
	timelineSemaphore                  bool
	samplerYcbcrConversion             bool
	memoryTypeCount                    uint32
	memoryHeapCount                    uint32
	maxMemoryAllocationCount           uint32
	maxMemoryAllocationSize            uint64
	nonCoherentAtomSize                uint64
	maxFramebufferWidth                uint32
	maxFramebufferHeight               uint32
	optimalBufferCopyOffsetAlignment   uint64
	optimalBufferCopyRowPitchAlignment uint64
	minUniformBufferOffsetAlignment    uint64
	minStorageBufferOffsetAlignment    uint64
	maxUniformBufferRange              uint32
	maxStorageBufferRange              uint32
	maxVertexInputBindingStride        uint32
	maxVertexInputAttributeOffset      uint32
	maxVertexInputAttributes           uint32
	memProps                           memProperties
	adapterInfo                        webgpu.AdapterInfo
	hasExternalMemoryFd                bool
	hasExternalMemoryDmaBuf            bool
	hasDrmFormatModifier               bool
	hasExternalSemaphoreFd             bool
	hasQueueFamilyForeign              bool
	hasSwapchain                       bool
	channelBFormats                    []formatProbeResult
	validationErrors                   int
	validationWarnings                 int
}

func (s *probeSnapshot) rgba16FloatSupported() bool {
	const required = vkFormatFeatureSampledImageBit |
		vkFormatFeatureSampledImageFilterLinearBit |
		vkFormatFeatureColorAttachmentBit |
		vkFormatFeatureColorAttachmentBlendBit |
		vkFormatFeatureTransferSrcBit |
		vkFormatFeatureTransferDstBit
	for _, format := range s.channelBFormats {
		if format.format == vkFormatR16G16B16A16Sfloat {
			return format.imageSupported && format.optimalFeatures&required == required
		}
	}
	return false
}

func (s *probeSnapshot) channelBFeatures() *ChannelBFeatures {
	formats := make([]FormatFeatureDiagnostic, len(s.channelBFormats))
	for i, f := range s.channelBFormats {
		formats[i] = FormatFeatureDiagnostic{
			Format:              f.format,
			LinearFeatures:      f.linearFeatures,
			OptimalFeatures:     f.optimalFeatures,
			BufferFeatures:      f.bufferFeatures,
			ImageSupported:      f.imageSupported,
			DRMModifierLinked:   f.drmModifierLinked,
			DRMModifierCount:    f.drmModifierCount,
			DRMModifierFeatures: f.drmModifierFeatures,
			DRMModifierSampled:  f.drmModifierSampled,
		}
	}
	return &ChannelBFeatures{
		SamplerYCbCrConversion:  s.samplerYcbcrConversion,
		HasExternalMemoryFD:     s.hasExternalMemoryFd,
		HasExternalMemoryDMABuf: s.hasExternalMemoryDmaBuf,
		HasDRMFormatModifier:    s.hasDrmFormatModifier,
		HasExternalSemaphoreFD:  s.hasExternalSemaphoreFd,
		HasQueueFamilyForeign:   s.hasQueueFamilyForeign,
		Formats:                 formats,
	}
}

func (s *probeSnapshot) deviceUUIDString() string {
	return hex.EncodeToString(s.deviceUUID[:])
}

func probeRuntime(enableValidation bool) (*probeSnapshot, error) {
	loader, err := defaultVulkanLoader()
	if err != nil {
		return nil, err
	}
	return probeRuntimeWith(realVKProbeAPI{loader: loader}, enableValidation)
}

func probeRuntimeWith(api vkProbeAPI, enableValidation bool) (*probeSnapshot, error) {
	s, err := newVKABIScratch(defaultScratchCap)
	if err != nil {
		return nil, err
	}
	return probeRuntimeCore(api, s, enableValidation, false)
}

func probeRuntimeCore(api vkProbeAPI, s *vkABIScratch, enableValidation, injectBadBarrier bool) (snap *probeSnapshot, retErr error) {
	defer s.free()

	instVersion, err := verifyInstanceVersion(api, s)
	if err != nil {
		return nil, err
	}

	var collector *debugCollector
	var collectorToken uintptr
	if enableValidation {
		if err := ensureValidationSupport(api, s); err != nil {
			return nil, err
		}
		collector = &debugCollector{}
		collectorToken = registerDebugCollector(collector)
		// Unregister runs after vkDestroyInstance so destroy-time validation
		// messages are still captured and checked before returning.
		defer func() {
			if collector != nil {
				errs, warns, text := collector.summary()
				if snap != nil {
					snap.validationErrors = errs
					snap.validationWarnings = warns
				}
				if errs > 0 || warns > 0 {
					vErr := fmt.Errorf("vulkannative: validation reported %d error(s), %d warning(s): %s", errs, warns, text)
					if retErr == nil {
						retErr = vErr
					} else {
						retErr = fmt.Errorf("%w; %w", retErr, vErr)
					}
				}
			}
			unregisterDebugCollector(collectorToken)
		}()
	}

	instance, instAPI, messenger, err := createVulkanInstance(api, s, "ambi-vk-probe", enableValidation, wsiInstanceExts{}, collectorToken)
	if instAPI != nil && instance != 0 {
		defer instAPI.destroyInstance(instance)
	}
	if instAPI != nil && instance != 0 && messenger != 0 {
		defer instAPI.destroyDebugUtilsMessengerEXT(instance, messenger)
	}
	if err != nil {
		return nil, err
	}
	if collector != nil {
		collector.setSyncValEnabled(true)
	}

	selected, err := selectCompatibleDevice(instAPI, instance, s)
	if err != nil {
		return nil, err
	}
	selected.snap.instanceVersion = instVersion

	device, devAPI, err := createVulkanDevice(instAPI, selected.phys, selected.snap.graphicsQueueFamily, false, s)
	if devAPI != nil && device != 0 {
		defer devAPI.destroyDevice(device)
	}
	if err != nil {
		return nil, err
	}

	pool, err := recordBarrierProbe(devAPI, device, selected.snap.graphicsQueueFamily, injectBadBarrier, s)
	if pool != 0 {
		defer devAPI.destroyCommandPool(device, pool)
	}
	if err != nil {
		return nil, err
	}

	return &selected.snap, nil
}

func verifyInstanceVersion(api vkProbeAPI, s *vkABIScratch) (uint32, error) {
	verPtr, verAddr, err := allocStruct[uint32](s)
	if err != nil {
		return 0, err
	}
	if res := api.enumerateInstanceVersion(verAddr); res != vkSuccess {
		return 0, fmt.Errorf("vulkannative: vkEnumerateInstanceVersion: VkResult %d", res)
	}
	if *verPtr < vkAPIVersion12 {
		return 0, fmt.Errorf("vulkannative: Vulkan instance version %#x is below required 1.2", *verPtr)
	}
	return *verPtr, nil
}

func enumerateWithRetry[T any](s *vkABIScratch, opName string, query func(countAddr, itemsAddr uintptr) int32) ([]T, error) {
	countPtr, countAddr, err := allocStruct[uint32](s)
	if err != nil {
		return nil, err
	}
	for range maxIncompleteRetries {
		*countPtr = 0
		if res := query(countAddr, 0); res != vkSuccess {
			return nil, fmt.Errorf("vulkannative: %s(count): VkResult %d", opName, res)
		}
		count := int(*countPtr)
		if count == 0 {
			return nil, nil
		}
		items, itemsAddr, err := allocSlice[T](s, count)
		if err != nil {
			return nil, err
		}
		res := query(countAddr, itemsAddr)
		if res == vkSuccess {
			n := min(int(*countPtr), len(items))
			return items[:n], nil
		}
		if res != vkIncomplete {
			return nil, fmt.Errorf("vulkannative: %s: VkResult %d", opName, res)
		}
	}
	return nil, fmt.Errorf("vulkannative: %s exceeded %d VK_INCOMPLETE retries", opName, maxIncompleteRetries)
}

func ensureValidationSupport(api vkProbeAPI, s *vkABIScratch) error {
	if err := ensureValidationLayer(api, s); err != nil {
		return err
	}
	hasDebugUtils, hasValFeatures, err := queryValidationInstanceExtensions(api, s)
	if err != nil {
		return err
	}
	if !hasDebugUtils {
		return fmt.Errorf("%w: %s", errDebugUtilsExtUnavailable, vkExtDebugUtilsName)
	}
	if !hasValFeatures {
		return fmt.Errorf("%w: %s", errValidationFeaturesUnavailable, vkExtValidationFeaturesName)
	}
	return nil
}

func queryValidationInstanceExtensions(api vkProbeAPI, s *vkABIScratch) (hasDebugUtils, hasValFeatures bool, err error) {
	info, err := queryInstanceExtensions(api, s, true)
	return info.hasDebugUtils, info.hasValFeatures, err
}

type instanceExtSupport struct {
	hasDebugUtils             bool
	hasValFeatures            bool
	hasKHRSurface             bool
	hasKHRXlibSurface         bool
	hasKHRWaylandSurface      bool
	hasExtSwapchainColorspace bool
}

func queryInstanceExtensions(api vkProbeAPI, s *vkABIScratch, scanValidationLayer bool) (instanceExtSupport, error) {
	var out instanceExtSupport
	scan := func(layerAddr uintptr, includeWSI bool) error {
		exts, err := enumerateWithRetry[vkExtensionProperties](s, "vkEnumerateInstanceExtensionProperties", func(countAddr, itemsAddr uintptr) int32 {
			return api.enumerateInstanceExtensionProperties(layerAddr, countAddr, itemsAddr)
		})
		if err != nil {
			return err
		}
		for i := range exts {
			switch vkCString(exts[i].extensionName[:]) {
			case vkExtDebugUtilsName:
				out.hasDebugUtils = true
			case vkExtValidationFeaturesName:
				out.hasValFeatures = true
			case vkKhrSurfaceName:
				if includeWSI {
					out.hasKHRSurface = true
				}
			case vkKhrXlibSurfaceName:
				if includeWSI {
					out.hasKHRXlibSurface = true
				}
			case vkKhrWaylandSurfaceName:
				if includeWSI {
					out.hasKHRWaylandSurface = true
				}
			case vkExtSwapchainColorspaceName:
				if includeWSI {
					out.hasExtSwapchainColorspace = true
				}
			}
		}
		return nil
	}
	if err := scan(0, true); err != nil {
		return instanceExtSupport{}, err
	}
	if scanValidationLayer {
		layerAddr, err := s.writeCString(vkValidationLayerName)
		if err != nil {
			return instanceExtSupport{}, err
		}
		if err := scan(layerAddr, false); err != nil {
			return instanceExtSupport{}, err
		}
	}
	return out, nil
}

func ensureValidationLayer(api vkProbeAPI, s *vkABIScratch) error {
	layers, err := enumerateWithRetry[vkLayerProperties](s, "vkEnumerateInstanceLayerProperties", api.enumerateInstanceLayerProperties)
	if err != nil {
		return err
	}
	for i := range layers {
		if vkCString(layers[i].layerName[:]) == vkValidationLayerName {
			return nil
		}
	}
	return errValidationLayerUnavailable
}

func createVulkanInstance(api vkProbeAPI, s *vkABIScratch, appName string, enableValidation bool, wsi wsiInstanceExts, collectorToken uintptr) (uintptr, vkInstanceAPI, uint64, error) {
	appNameAddr, err := s.writeCString(appName)
	if err != nil {
		return 0, nil, 0, err
	}
	app, appAddr, err := allocStruct[vkApplicationInfo](s)
	if err != nil {
		return 0, nil, 0, err
	}
	*app = vkApplicationInfo{
		sType:            vkStructureTypeApplicationInfo,
		pApplicationName: appNameAddr,
		pEngineName:      appNameAddr,
		apiVersion:       vkAPIVersion12,
	}

	info, infoAddr, err := allocStruct[vkInstanceCreateInfo](s)
	if err != nil {
		return 0, nil, 0, err
	}
	*info = vkInstanceCreateInfo{
		sType:            vkStructureTypeInstanceCreateInfo,
		pApplicationInfo: appAddr,
	}

	extNames := make([]string, 0, 6)
	if enableValidation {
		extNames = append(extNames, vkExtDebugUtilsName, vkExtValidationFeaturesName)
	}
	if wsi.any() {
		extNames = append(extNames, vkKhrSurfaceName)
	}
	if wsi.xlib {
		extNames = append(extNames, vkKhrXlibSurfaceName)
	}
	if wsi.wayland {
		extNames = append(extNames, vkKhrWaylandSurfaceName)
	}
	if wsi.any() && wsi.swapchainColorspace {
		extNames = append(extNames, vkExtSwapchainColorspaceName)
	}
	if len(extNames) > 0 {
		extPtrs, extPtrsAddr, err := allocSlice[uintptr](s, len(extNames))
		if err != nil {
			return 0, nil, 0, err
		}
		for i, name := range extNames {
			extAddr, err := s.writeCString(name)
			if err != nil {
				return 0, nil, 0, err
			}
			extPtrs[i] = extAddr
		}
		info.enabledExtensionCount = uint32(len(extNames))
		info.ppEnabledExtensionNames = extPtrsAddr
	}

	var debugInfoAddr uintptr
	if enableValidation {
		debugInfoAddr, err = attachValidationCreateInfo(info, s, collectorToken)
		if err != nil {
			return 0, nil, 0, err
		}
	}

	instPtr, instAddr, err := allocStruct[uintptr](s)
	if err != nil {
		return 0, nil, 0, err
	}
	if res := api.createInstance(infoAddr, 0, instAddr); res != vkSuccess {
		if res == vkErrorIncompatibleDriver {
			return 0, nil, 0, webgpu.WrapStage(webgpu.StageAdapter, fmt.Errorf("%w: vkCreateInstance: VK_ERROR_INCOMPATIBLE_DRIVER (-9)", webgpu.ErrNoAdapter))
		}
		return 0, nil, 0, fmt.Errorf("vulkannative: vkCreateInstance: VkResult %d", res)
	}
	instance := *instPtr
	instAPI, err := api.loadInstance(instance, enableValidation, wsi, s)
	if err != nil {
		return 0, nil, 0, err
	}
	if !enableValidation {
		return instance, instAPI, 0, nil
	}

	msgPtr, msgAddr, err := allocStruct[uint64](s)
	if err != nil {
		return instance, instAPI, 0, err
	}
	if res := instAPI.createDebugUtilsMessengerEXT(instance, debugInfoAddr, msgAddr); res != vkSuccess {
		return instance, instAPI, 0, fmt.Errorf("vulkannative: vkCreateDebugUtilsMessengerEXT: VkResult %d", res)
	}
	return instance, instAPI, *msgPtr, nil
}

func attachValidationCreateInfo(info *vkInstanceCreateInfo, s *vkABIScratch, collectorToken uintptr) (uintptr, error) {
	layerStr, err := s.writeCString(vkValidationLayerName)
	if err != nil {
		return 0, err
	}
	layerPtrs, layerPtrsAddr, err := allocSlice[uintptr](s, 1)
	if err != nil {
		return 0, err
	}
	layerPtrs[0] = layerStr

	enabledFeats, enabledFeatsAddr, err := allocSlice[uint32](s, 1)
	if err != nil {
		return 0, err
	}
	enabledFeats[0] = vkValidationFeatureEnableSynchronizationValidationEXT

	dbgInfo, dbgInfoAddr, err := allocStruct[vkDebugUtilsMessengerCreateInfoEXT](s)
	if err != nil {
		return 0, err
	}
	*dbgInfo = vkDebugUtilsMessengerCreateInfoEXT{
		sType:           vkStructureTypeDebugUtilsMessengerCreateInfoEXT,
		pNext:           0,
		messageSeverity: vkDebugUtilsMessageSeverityWarningBitEXT | vkDebugUtilsMessageSeverityErrorBitEXT,
		messageType:     vkDebugUtilsMessageTypeValidationBitEXT | vkDebugUtilsMessageTypePerformanceBitEXT,
		pfnUserCallback: ensureDebugCallback(),
		pUserData:       collectorToken,
	}

	valFeats, valFeatsAddr, err := allocStruct[vkValidationFeaturesEXT](s)
	if err != nil {
		return 0, err
	}
	*valFeats = vkValidationFeaturesEXT{
		sType:                         vkStructureTypeValidationFeaturesEXT,
		pNext:                         dbgInfoAddr,
		enabledValidationFeatureCount: 1,
		pEnabledValidationFeatures:    enabledFeatsAddr,
	}

	// Chain order: VkInstanceCreateInfo -> VkValidationFeaturesEXT -> VkDebugUtilsMessengerCreateInfoEXT -> 0.
	// Enabled extensions are assembled once by createVulkanInstance so WSI extensions are preserved.
	info.pNext = valFeatsAddr
	info.enabledLayerCount = 1
	info.ppEnabledLayerNames = layerPtrsAddr
	return dbgInfoAddr, nil
}

type selectedDevice struct {
	phys uintptr
	snap probeSnapshot
}

func enumerateDeviceCandidates(instAPI vkInstanceAPI, instance uintptr, probeSurface uint64, probeTarget *platform.SurfaceTarget, s *vkABIScratch) ([]selectedDevice, []vulkanAdapterCandidate, error) {
	handles, err := enumerateWithRetry[uintptr](s, "vkEnumeratePhysicalDevices", func(countAddr, itemsAddr uintptr) int32 {
		return instAPI.enumeratePhysicalDevices(instance, countAddr, itemsAddr)
	})
	if err != nil {
		return nil, nil, err
	}
	if len(handles) == 0 {
		return nil, nil, nil
	}
	devices := make([]selectedDevice, len(handles))
	candidates := make([]vulkanAdapterCandidate, len(handles))
	for i, phys := range handles {
		dev, cand, err := inspectPhysicalDevice(instAPI, phys, probeSurface, probeTarget, s)
		if err != nil {
			return nil, nil, err
		}
		devices[i] = dev
		candidates[i] = cand
	}
	return devices, candidates, nil
}

func selectCompatibleDevice(instAPI vkInstanceAPI, instance uintptr, s *vkABIScratch) (selectedDevice, error) {
	devices, candidates, err := enumerateDeviceCandidates(instAPI, instance, 0, nil, s)
	if err != nil {
		return selectedDevice{}, err
	}
	if len(candidates) == 0 {
		return selectedDevice{}, webgpu.WrapStage(webgpu.StageAdapter, fmt.Errorf("%w: no Vulkan physical devices found", webgpu.ErrNoAdapter))
	}
	for i, cand := range candidates {
		if cand.compatible {
			return devices[i], nil
		}
	}
	return selectedDevice{}, webgpu.WrapStage(webgpu.StageAdapter, fmt.Errorf("%w: no Vulkan 1.2 device with timelineSemaphore and graphics queue", webgpu.ErrNoAdapter))
}

func buildAdapterInfo(name, driverName, driverInfo string, vendorID, deviceID, deviceType, maxDim, driverID uint32, hasDriverProps bool) webgpu.AdapterInfo {
	adType, software, virtual := classifyVulkanAdapter(deviceType, name, driverName, driverID, hasDriverProps)
	return webgpu.AdapterInfo{
		Name:                  name,
		Driver:                driverName,
		Description:           driverInfo,
		Backend:               webgpu.BackendVulkan,
		Type:                  adType,
		Software:              software,
		Virtual:               virtual,
		VendorID:              vendorID,
		DeviceID:              deviceID,
		MaxTextureDimension2D: maxDim,
	}
}

func queryPhysicalDeviceProps2(instAPI vkInstanceAPI, phys uintptr, s *vkABIScratch) (*vkPhysicalDeviceProperties2, *vkPhysicalDeviceDriverProperties, *vkPhysicalDeviceIDProperties, *vkPhysicalDeviceMaintenance3Properties, error) {
	maint3, maint3Addr, err := allocStruct[vkPhysicalDeviceMaintenance3Properties](s)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	maint3.sType = vkStructureTypePhysicalDeviceMaintenance3Properties

	idProps, idPropsAddr, err := allocStruct[vkPhysicalDeviceIDProperties](s)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	idProps.sType = vkStructureTypePhysicalDeviceIDProperties
	idProps.pNext = maint3Addr

	drvProps, drvPropsAddr, err := allocStruct[vkPhysicalDeviceDriverProperties](s)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	drvProps.sType = vkStructureTypePhysicalDeviceDriverProperties
	drvProps.pNext = idPropsAddr

	props2, props2Addr, err := allocStruct[vkPhysicalDeviceProperties2](s)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	props2.sType = vkStructureTypePhysicalDeviceProperties2
	props2.pNext = drvPropsAddr
	instAPI.getPhysicalDeviceProperties2(phys, props2Addr)
	return props2, drvProps, idProps, maint3, nil
}

func copyMemProps(src *vkPhysicalDeviceMemoryProperties) memProperties {
	var dst memProperties
	dst.memoryTypeCount = min(src.memoryTypeCount, uint32(len(dst.memoryTypes)))
	for i := range int(dst.memoryTypeCount) {
		dst.memoryTypes[i] = memTypeInfo{
			propertyFlags: src.memoryTypes[i].propertyFlags,
			heapIndex:     src.memoryTypes[i].heapIndex,
		}
	}
	dst.memoryHeapCount = min(src.memoryHeapCount, uint32(len(dst.memoryHeaps)))
	for i := range int(dst.memoryHeapCount) {
		dst.memoryHeaps[i] = memHeapInfo{
			size: src.memoryHeaps[i].size,
		}
	}
	return dst
}

func inspectPhysicalDevice(instAPI vkInstanceAPI, phys uintptr, probeSurface uint64, probeTarget *platform.SurfaceTarget, s *vkABIScratch) (selectedDevice, vulkanAdapterCandidate, error) {
	// Check apiVersion using plain Vulkan 1.0 Properties first so older 1.1
	// devices are recorded as rejected before chaining Vulkan 1.2 structs.
	props1, props1Addr, err := allocStruct[vkPhysicalDeviceProperties](s)
	if err != nil {
		return selectedDevice{}, vulkanAdapterCandidate{}, err
	}
	instAPI.getPhysicalDeviceProperties(phys, props1Addr)
	basicInfo := buildAdapterInfo(
		vkCString(props1.deviceName[:]), "", "",
		props1.vendorID, props1.deviceID, props1.deviceType,
		props1.limits.maxImageDimension2D, 0, false,
	)
	if props1.apiVersion < vkAPIVersion12 {
		return selectedDevice{}, vulkanAdapterCandidate{
			info:        basicInfo,
			compatible:  false,
			rejectCause: fmt.Sprintf("Vulkan apiVersion %#x is below required 1.2", props1.apiVersion),
			rejectStage: webgpu.StageAdapter,
		}, nil
	}

	props2, drvProps, idProps, maint3, err := queryPhysicalDeviceProps2(instAPI, phys, s)
	if err != nil {
		return selectedDevice{}, vulkanAdapterCandidate{}, err
	}
	devName := vkCString(props2.properties.deviceName[:])
	drvName := vkCString(drvProps.driverName[:])
	drvInfo := vkCString(drvProps.driverInfo[:])
	info := buildAdapterInfo(
		devName, drvName, drvInfo,
		props2.properties.vendorID, props2.properties.deviceID, props2.properties.deviceType,
		props2.properties.limits.maxImageDimension2D, drvProps.driverID, drvProps.driverID != 0,
	)

	ycbcrFeats, ycbcrFeatsAddr, err := allocStruct[vkPhysicalDeviceSamplerYcbcrConversionFeatures](s)
	if err != nil {
		return selectedDevice{}, vulkanAdapterCandidate{}, err
	}
	ycbcrFeats.sType = vkStructureTypePhysicalDeviceSamplerYcbcrConversionFeat

	vk12Feats, vk12FeatsAddr, err := allocStruct[vkPhysicalDeviceVulkan12Features](s)
	if err != nil {
		return selectedDevice{}, vulkanAdapterCandidate{}, err
	}
	vk12Feats.sType = vkStructureTypePhysicalDeviceVulkan12Features
	vk12Feats.pNext = ycbcrFeatsAddr

	feats2, feats2Addr, err := allocStruct[vkPhysicalDeviceFeatures2](s)
	if err != nil {
		return selectedDevice{}, vulkanAdapterCandidate{}, err
	}
	feats2.sType = vkStructureTypePhysicalDeviceFeatures2
	feats2.pNext = vk12FeatsAddr
	instAPI.getPhysicalDeviceFeatures2(phys, feats2Addr)

	if vk12Feats.timelineSemaphore != vkTrue {
		return selectedDevice{}, vulkanAdapterCandidate{
			info:        info,
			compatible:  false,
			rejectCause: "missing Vulkan 1.2 timelineSemaphore feature",
			rejectStage: webgpu.StageAdapter,
		}, nil
	}

	gfxFamilies, err := findGraphicsQueueFamilies(instAPI, phys, s)
	if err != nil {
		return selectedDevice{}, vulkanAdapterCandidate{}, err
	}
	if len(gfxFamilies) == 0 {
		return selectedDevice{}, vulkanAdapterCandidate{
			info:        info,
			compatible:  false,
			rejectCause: "no graphics queue family",
			rejectStage: webgpu.StageAdapter,
		}, nil
	}

	rawMemProps, rawMemPropsAddr, err := allocStruct[vkPhysicalDeviceMemoryProperties](s)
	if err != nil {
		return selectedDevice{}, vulkanAdapterCandidate{}, err
	}
	instAPI.getPhysicalDeviceMemoryProperties(phys, rawMemPropsAddr)

	extNames, err := enumerateDeviceExtensionNames(instAPI, phys, s)
	if err != nil {
		return selectedDevice{}, vulkanAdapterCandidate{}, err
	}
	hasSwapchain := slices.Contains(extNames, vkKhrSwapchainName)
	gfxFamily := gfxFamilies[0]
	if probeSurface != 0 {
		if !hasSwapchain {
			return selectedDevice{}, vulkanAdapterCandidate{
				info:        info,
				compatible:  false,
				rejectCause: "missing VK_KHR_swapchain extension",
				rejectStage: webgpu.StageAdapter,
			}, nil
		}
		matchedFamily, ok, suppErr := findSurfaceGraphicsQueueFamily(instAPI, phys, gfxFamilies, probeSurface, probeTarget, s)
		if suppErr != nil {
			return selectedDevice{}, vulkanAdapterCandidate{}, suppErr
		}
		if !ok {
			return selectedDevice{}, vulkanAdapterCandidate{
				info:        info,
				compatible:  false,
				rejectCause: "no graphics queue family supports surface",
				rejectStage: webgpu.StageAdapter,
			}, nil
		}
		if probeTarget != nil && probeTarget.Kind == platform.SurfaceWayland {
			reason, compatErr := checkWaylandProbeCompatibility(instAPI, phys, drvProps.driverID, probeSurface, s)
			if compatErr != nil {
				return selectedDevice{}, vulkanAdapterCandidate{}, compatErr
			}
			if reason != "" {
				return selectedDevice{}, vulkanAdapterCandidate{
					info:        info,
					compatible:  false,
					rejectCause: reason,
					rejectStage: webgpu.StageAdapter,
				}, nil
			}
		}
		gfxFamily = matchedFamily
	}
	hasDRMMod := slices.Contains(extNames, vkExtImageDrmFormatModifierName)
	formats, err := probeChannelBFormats(instAPI, phys, hasDRMMod, s)
	if err != nil {
		return selectedDevice{}, vulkanAdapterCandidate{}, err
	}

	snap := probeSnapshot{
		deviceName:                         devName,
		vendorID:                           props2.properties.vendorID,
		deviceID:                           props2.properties.deviceID,
		deviceType:                         props2.properties.deviceType,
		maxImageDimension2D:                props2.properties.limits.maxImageDimension2D,
		apiVersion:                         props2.properties.apiVersion,
		driverID:                           drvProps.driverID,
		driverName:                         drvName,
		driverInfo:                         drvInfo,
		deviceUUID:                         idProps.deviceUUID,
		graphicsQueueFamily:                gfxFamily,
		timelineSemaphore:                  true,
		samplerYcbcrConversion:             ycbcrFeats.samplerYcbcrConversion == vkTrue,
		memoryTypeCount:                    rawMemProps.memoryTypeCount,
		memoryHeapCount:                    rawMemProps.memoryHeapCount,
		maxMemoryAllocationCount:           props2.properties.limits.maxMemoryAllocationCount,
		maxMemoryAllocationSize:            maint3.maxMemoryAllocationSize,
		nonCoherentAtomSize:                props2.properties.limits.nonCoherentAtomSize,
		maxFramebufferWidth:                props2.properties.limits.maxFramebufferWidth,
		maxFramebufferHeight:               props2.properties.limits.maxFramebufferHeight,
		optimalBufferCopyOffsetAlignment:   props2.properties.limits.optimalBufferCopyOffsetAlignment,
		optimalBufferCopyRowPitchAlignment: props2.properties.limits.optimalBufferCopyRowPitchAlignment,
		minUniformBufferOffsetAlignment:    props2.properties.limits.minUniformBufferOffsetAlignment,
		minStorageBufferOffsetAlignment:    props2.properties.limits.minStorageBufferOffsetAlignment,
		maxUniformBufferRange:              props2.properties.limits.maxUniformBufferRange,
		maxStorageBufferRange:              props2.properties.limits.maxStorageBufferRange,
		maxVertexInputBindingStride:        props2.properties.limits.maxVertexInputBindingStride,
		maxVertexInputAttributeOffset:      props2.properties.limits.maxVertexInputAttributeOffset,
		maxVertexInputAttributes:           props2.properties.limits.maxVertexInputAttributes,
		memProps:                           copyMemProps(rawMemProps),
		adapterInfo:                        info,
		hasExternalMemoryFd:                slices.Contains(extNames, vkKhrExternalMemoryFdName),
		hasExternalMemoryDmaBuf:            slices.Contains(extNames, vkExtExternalMemoryDmaBufName),
		hasDrmFormatModifier:               hasDRMMod,
		hasExternalSemaphoreFd:             slices.Contains(extNames, vkKhrExternalSemaphoreFdName),
		hasQueueFamilyForeign:              slices.Contains(extNames, vkExtQueueFamilyForeignName),
		hasSwapchain:                       hasSwapchain,
		channelBFormats:                    formats,
	}
	return selectedDevice{phys: phys, snap: snap}, vulkanAdapterCandidate{info: info, compatible: true}, nil
}

func findGraphicsQueueFamilies(instAPI vkInstanceAPI, phys uintptr, s *vkABIScratch) ([]uint32, error) {
	countPtr, countAddr, err := allocStruct[uint32](s)
	if err != nil {
		return nil, err
	}
	instAPI.getPhysicalDeviceQueueFamilyProperties(phys, countAddr, 0)
	if *countPtr == 0 {
		return nil, nil
	}
	families, familiesAddr, err := allocSlice[vkQueueFamilyProperties](s, int(*countPtr))
	if err != nil {
		return nil, err
	}
	instAPI.getPhysicalDeviceQueueFamilyProperties(phys, countAddr, familiesAddr)
	n := min(int(*countPtr), len(families))
	var out []uint32
	for i := range n {
		if families[i].queueCount > 0 && families[i].queueFlags&vkQueueGraphicsBit != 0 {
			out = append(out, uint32(i))
		}
	}
	return out, nil
}

func isMesaVKDriver(driverID uint32) bool {
	switch driverID {
	case 3, 6, 13, 18, 19, 20, 22, 23, 24, 25, 26, 28, 29: // Mesa VkDriverId values in Vulkan-Headers 1.4.357
		return true
	default:
		return false
	}
}

func mesaOptionTrue(value string) bool {
	switch strings.ToLower(value) {
	case "1", "y", "yes", "t", "true":
		return true
	default:
		return false
	}
}

func validateWaylandPresentEnv(driverID uint32, modes []uint32, presentOverride, headlessOpt string) string {
	if !slices.Contains(modes, vkPresentModeFIFOKHR) {
		return "surface does not advertise VK_PRESENT_MODE_FIFO_KHR"
	}
	if !isMesaVKDriver(driverID) {
		return ""
	}
	if mesaOptionTrue(headlessOpt) {
		return fmt.Sprintf("MESA_VK_WSI_HEADLESS_SWAPCHAIN=%q replaces Wayland presentation with a headless swapchain", headlessOpt)
	}
	var overrideMode uint32
	var overrideLabel string
	switch presentOverride {
	case "mailbox":
		overrideMode = vkPresentModeMailboxKHR
		overrideLabel = "MAILBOX"
	case "immediate":
		overrideMode = vkPresentModeImmediateKHR
		overrideLabel = "IMMEDIATE"
	case "relaxed":
		overrideMode = vkPresentModeFIFORelaxedKHR
		overrideLabel = "FIFO_RELAXED"
	default:
		return ""
	}
	if slices.Contains(modes, overrideMode) {
		return fmt.Sprintf("MESA_VK_WSI_PRESENT_MODE=%q selects %s; Wayland requires FIFO", presentOverride, overrideLabel)
	}
	return ""
}

func checkWaylandProbeCompatibility(instAPI vkInstanceAPI, phys uintptr, driverID uint32, probeSurface uint64, s *vkABIScratch) (string, error) {
	// Never call s.reset() here: enumerateDeviceCandidates holds handles allocated in s.
	modes, err := enumerateWithRetry[uint32](s, "vkGetPhysicalDeviceSurfacePresentModesKHR", func(countAddr, itemsAddr uintptr) int32 {
		return instAPI.getPhysicalDeviceSurfacePresentModesKHR(phys, probeSurface, countAddr, itemsAddr)
	})
	if err != nil {
		return "", err
	}
	return validateWaylandPresentEnv(
		driverID,
		modes,
		os.Getenv("MESA_VK_WSI_PRESENT_MODE"),
		os.Getenv("MESA_VK_WSI_HEADLESS_SWAPCHAIN"),
	), nil
}

func findSurfaceGraphicsQueueFamily(instAPI vkInstanceAPI, phys uintptr, gfxFamilies []uint32, surface uint64, probeTarget *platform.SurfaceTarget, s *vkABIScratch) (uint32, bool, error) {
	supportedPtr, supportedAddr, err := allocStruct[uint32](s)
	if err != nil {
		return 0, false, err
	}
	for _, fam := range gfxFamilies {
		if probeTarget != nil && probeTarget.Kind == platform.SurfaceWayland &&
			instAPI.getPhysicalDeviceWaylandPresentationSupportKHR(phys, fam, probeTarget.WaylandDisplay) != vkTrue {
			continue
		}
		*supportedPtr = 0
		res := instAPI.getPhysicalDeviceSurfaceSupportKHR(phys, fam, surface, supportedAddr)
		if res != vkSuccess {
			return 0, false, fmt.Errorf("vulkannative: vkGetPhysicalDeviceSurfaceSupportKHR(family=%d): VkResult %d", fam, res)
		}
		if *supportedPtr == vkTrue {
			return fam, true, nil
		}
	}
	return 0, false, nil
}

func enumerateDeviceExtensionNames(instAPI vkInstanceAPI, phys uintptr, s *vkABIScratch) ([]string, error) {
	exts, err := enumerateWithRetry[vkExtensionProperties](s, "vkEnumerateDeviceExtensionProperties", func(countAddr, itemsAddr uintptr) int32 {
		return instAPI.enumerateDeviceExtensionProperties(phys, 0, countAddr, itemsAddr)
	})
	if err != nil {
		return nil, err
	}
	names := make([]string, len(exts))
	for i := range exts {
		names[i] = vkCString(exts[i].extensionName[:])
	}
	return names, nil
}

func probeChannelBFormats(instAPI vkInstanceAPI, phys uintptr, hasDRMModifier bool, s *vkABIScratch) ([]formatProbeResult, error) {
	targets := []uint32{vkFormatR8G8Unorm, vkFormatR16G16B16A16Sfloat}
	results := make([]formatProbeResult, 0, len(targets))
	for _, format := range targets {
		res, err := probeSingleFormat(instAPI, phys, format, hasDRMModifier, s)
		if err != nil {
			return nil, err
		}
		results = append(results, res)
	}
	return results, nil
}

func probeSingleFormat(instAPI vkInstanceAPI, phys uintptr, format uint32, hasDRMModifier bool, s *vkABIScratch) (formatProbeResult, error) {
	fmtProps, fmtPropsAddr, err := allocStruct[vkFormatProperties](s)
	if err != nil {
		return formatProbeResult{}, err
	}
	instAPI.getPhysicalDeviceFormatProperties(phys, format, fmtPropsAddr)

	fmtProps2, fmtProps2Addr, err := allocStruct[vkFormatProperties2](s)
	if err != nil {
		return formatProbeResult{}, err
	}
	*fmtProps2 = vkFormatProperties2{sType: vkStructureTypeFormatProperties2}

	var modList *vkDrmFormatModifierPropertiesListEXT
	if hasDRMModifier {
		var modListAddr uintptr
		modList, modListAddr, err = allocStruct[vkDrmFormatModifierPropertiesListEXT](s)
		if err != nil {
			return formatProbeResult{}, err
		}
		*modList = vkDrmFormatModifierPropertiesListEXT{
			sType: vkStructureTypeDrmFormatModifierPropertiesListEXT,
		}
		fmtProps2.pNext = modListAddr
	}
	instAPI.getPhysicalDeviceFormatProperties2(phys, format, fmtProps2Addr)

	imgInfo, imgInfoAddr, err := allocStruct[vkPhysicalDeviceImageFormatInfo2](s)
	if err != nil {
		return formatProbeResult{}, err
	}
	*imgInfo = vkPhysicalDeviceImageFormatInfo2{
		sType:     vkStructureTypePhysicalDeviceImageFormatInfo2,
		format:    format,
		imageType: vkImageType2D,
		tiling:    vkImageTilingOptimal,
		usage:     vkImageUsageSampledBit,
	}
	if format == vkFormatR16G16B16A16Sfloat {
		imgInfo.usage |= vkImageUsageColorAttachmentBit | vkImageUsageTransferSrcBit | vkImageUsageTransferDstBit
	}
	imgProps2, imgProps2Addr, err := allocStruct[vkImageFormatProperties2](s)
	if err != nil {
		return formatProbeResult{}, err
	}
	*imgProps2 = vkImageFormatProperties2{sType: vkStructureTypeImageFormatProperties2}

	imgRes := instAPI.getPhysicalDeviceImageFormatProperties2(phys, imgInfoAddr, imgProps2Addr)
	if imgRes != vkSuccess && imgRes != vkErrorFormatNotSupported {
		return formatProbeResult{}, fmt.Errorf("vulkannative: vkGetPhysicalDeviceImageFormatProperties2(format=%d): VkResult %d", format, imgRes)
	}

	out := formatProbeResult{
		format:            format,
		linearFeatures:    fmtProps.linearTilingFeatures,
		optimalFeatures:   fmtProps.optimalTilingFeatures,
		bufferFeatures:    fmtProps.bufferFeatures,
		imageSupported:    imgRes == vkSuccess,
		drmModifierLinked: hasDRMModifier,
	}
	if modList != nil && modList.drmFormatModifierCount > 0 {
		modProps, modPropsAddr, err := allocSlice[vkDrmFormatModifierPropertiesEXT](s, int(modList.drmFormatModifierCount))
		if err != nil {
			return formatProbeResult{}, err
		}
		modList.pDrmFormatModifierProperties = modPropsAddr
		instAPI.getPhysicalDeviceFormatProperties2(phys, format, fmtProps2Addr)
		n := min(int(modList.drmFormatModifierCount), len(modProps))
		for i := range n {
			out.drmModifierFeatures |= modProps[i].drmFormatModifierTilingFeatures
		}
		out.drmModifierCount = uint32(n)
		out.drmModifierSampled = out.drmModifierFeatures&vkFormatFeatureSampledImageBit != 0
	}
	return out, nil
}

func createVulkanDevice(instAPI vkInstanceAPI, phys uintptr, queueFamily uint32, enableSwapchain bool, s *vkABIScratch) (uintptr, vkDeviceAPI, error) {
	prio, prioAddr, err := allocStruct[float32](s)
	if err != nil {
		return 0, nil, err
	}
	*prio = 1.0

	qInfo, qInfoAddr, err := allocStruct[vkDeviceQueueCreateInfo](s)
	if err != nil {
		return 0, nil, err
	}
	*qInfo = vkDeviceQueueCreateInfo{
		sType:            vkStructureTypeDeviceQueueCreateInfo,
		queueFamilyIndex: queueFamily,
		queueCount:       1,
		pQueuePriorities: prioAddr,
	}

	vk12Feats, vk12FeatsAddr, err := allocStruct[vkPhysicalDeviceVulkan12Features](s)
	if err != nil {
		return 0, nil, err
	}
	*vk12Feats = vkPhysicalDeviceVulkan12Features{
		sType:             vkStructureTypePhysicalDeviceVulkan12Features,
		timelineSemaphore: vkTrue,
	}

	devInfo, devInfoAddr, err := allocStruct[vkDeviceCreateInfo](s)
	if err != nil {
		return 0, nil, err
	}
	*devInfo = vkDeviceCreateInfo{
		sType:                vkStructureTypeDeviceCreateInfo,
		pNext:                vk12FeatsAddr,
		queueCreateInfoCount: 1,
		pQueueCreateInfos:    qInfoAddr,
	}
	if enableSwapchain {
		extStr, err := s.writeCString(vkKhrSwapchainName)
		if err != nil {
			return 0, nil, err
		}
		extPtrs, extPtrsAddr, err := allocSlice[uintptr](s, 1)
		if err != nil {
			return 0, nil, err
		}
		extPtrs[0] = extStr
		devInfo.enabledExtensionCount = 1
		devInfo.ppEnabledExtensionNames = extPtrsAddr
	}

	devPtr, devAddr, err := allocStruct[uintptr](s)
	if err != nil {
		return 0, nil, err
	}
	if res := instAPI.createDevice(phys, devInfoAddr, devAddr); res != vkSuccess {
		return 0, nil, fmt.Errorf("vulkannative: vkCreateDevice: VkResult %d", res)
	}
	device := *devPtr
	devAPI, err := instAPI.loadDevice(device, enableSwapchain, s)
	if err != nil {
		return 0, nil, err
	}
	return device, devAPI, nil
}

func recordBarrierProbe(devAPI vkDeviceAPI, device uintptr, queueFamily uint32, injectBadBarrier bool, s *vkABIScratch) (uint64, error) {
	queuePtr, queueAddr, err := allocStruct[uintptr](s)
	if err != nil {
		return 0, err
	}
	devAPI.getDeviceQueue(device, queueFamily, 0, queueAddr)
	if *queuePtr == 0 {
		return 0, errors.New("vulkannative: vkGetDeviceQueue returned null queue")
	}

	poolInfo, poolInfoAddr, err := allocStruct[vkCommandPoolCreateInfo](s)
	if err != nil {
		return 0, err
	}
	*poolInfo = vkCommandPoolCreateInfo{
		sType:            vkStructureTypeCommandPoolCreateInfo,
		queueFamilyIndex: queueFamily,
	}
	poolPtr, poolAddr, err := allocStruct[uint64](s)
	if err != nil {
		return 0, err
	}
	if res := devAPI.createCommandPool(device, poolInfoAddr, poolAddr); res != vkSuccess {
		return 0, fmt.Errorf("vulkannative: vkCreateCommandPool: VkResult %d", res)
	}
	pool := *poolPtr

	allocInfo, allocInfoAddr, err := allocStruct[vkCommandBufferAllocateInfo](s)
	if err != nil {
		return pool, err
	}
	*allocInfo = vkCommandBufferAllocateInfo{
		sType:              vkStructureTypeCommandBufferAllocateInfo,
		commandPool:        pool,
		level:              vkCommandBufferLevelPrimary,
		commandBufferCount: 1,
	}
	cbPtr, cbAddr, err := allocStruct[uintptr](s)
	if err != nil {
		return pool, err
	}
	if res := devAPI.allocateCommandBuffers(device, allocInfoAddr, cbAddr); res != vkSuccess {
		return pool, fmt.Errorf("vulkannative: vkAllocateCommandBuffers: VkResult %d", res)
	}
	cb := *cbPtr

	beginInfo, beginInfoAddr, err := allocStruct[vkCommandBufferBeginInfo](s)
	if err != nil {
		return pool, err
	}
	*beginInfo = vkCommandBufferBeginInfo{
		sType: vkStructureTypeCommandBufferBeginInfo,
		flags: vkCommandBufferUsageOneTime,
	}
	if res := devAPI.beginCommandBuffer(cb, beginInfoAddr); res != vkSuccess {
		return pool, fmt.Errorf("vulkannative: vkBeginCommandBuffer: VkResult %d", res)
	}

	barrier, barrierAddr, err := allocStruct[vkMemoryBarrier](s)
	if err != nil {
		return pool, err
	}
	*barrier = vkMemoryBarrier{
		sType:         vkStructureTypeMemoryBarrier,
		srcAccessMask: vkAccessTransferWriteBit,
		dstAccessMask: vkAccessShaderReadBit,
	}
	srcStage := vkPipelineStageTransferBit
	if injectBadBarrier {
		// Deliberately violate VUID-vkCmdPipelineBarrier-srcStageMask-03937
		// to prove VK_EXT_debug_utils captures real validation errors.
		srcStage = 0
	}
	devAPI.cmdPipelineBarrier(cb, srcStage, vkPipelineStageFragmentShaderBit, 0, 1, barrierAddr, 0, 0, 0, 0)

	if res := devAPI.endCommandBuffer(cb); res != vkSuccess {
		return pool, fmt.Errorf("vulkannative: vkEndCommandBuffer: VkResult %d", res)
	}
	if res := devAPI.deviceWaitIdle(device); res != vkSuccess {
		return pool, fmt.Errorf("vulkannative: vkDeviceWaitIdle: VkResult %d", res)
	}
	return pool, nil
}

func vkCString(b []byte) string {
	head, _, _ := bytes.Cut(b, []byte{0})
	return string(head)
}
