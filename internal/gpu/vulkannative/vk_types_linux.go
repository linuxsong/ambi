//go:build linux && !android && (amd64 || arm64)

package vulkannative

import "structs"

// Linux LP64 Vulkan 1.2 ABI constants and non-exported struct mirrors verified
// against <vulkan/vulkan.h> by TestVulkanABILayoutAgainstHeader.
const (
	vkAPIVersion12 = (1 << 22) | (2 << 12)
	vkTrue         = 1

	vkNotReady                  int32 = 1
	vkTimeout                   int32 = 2
	vkSuboptimalKHR             int32 = 1000001003
	vkErrorFragmentedPool       int32 = -12
	vkErrorUnknown              int32 = -13
	vkErrorOutOfPoolMemory      int32 = -1000069000
	vkErrorSurfaceLostKHR       int32 = -1000000000
	vkErrorNativeWindowInUseKHR int32 = -1000000001
	vkErrorOutOfDateKHR         int32 = -1000001004

	vkStructureTypeApplicationInfo                          uint32 = 0
	vkStructureTypeInstanceCreateInfo                       uint32 = 1
	vkStructureTypeDeviceQueueCreateInfo                    uint32 = 2
	vkStructureTypeDeviceCreateInfo                         uint32 = 3
	vkStructureTypeSubmitInfo                               uint32 = 4
	vkStructureTypeMemoryAllocateInfo                       uint32 = 5
	vkStructureTypeMappedMemoryRange                        uint32 = 6
	vkStructureTypeFenceCreateInfo                          uint32 = 8
	vkStructureTypeSemaphoreCreateInfo                      uint32 = 9
	vkStructureTypeBufferCreateInfo                         uint32 = 12
	vkStructureTypeImageCreateInfo                          uint32 = 14
	vkStructureTypeImageViewCreateInfo                      uint32 = 15
	vkStructureTypeShaderModuleCreateInfo                   uint32 = 16
	vkStructureTypePipelineShaderStageCreateInfo            uint32 = 18
	vkStructureTypePipelineVertexInputStateCreateInfo       uint32 = 19
	vkStructureTypePipelineInputAssemblyStateCreateInfo     uint32 = 20
	vkStructureTypePipelineViewportStateCreateInfo          uint32 = 22
	vkStructureTypePipelineRasterizationStateCreateInfo     uint32 = 23
	vkStructureTypePipelineMultisampleStateCreateInfo       uint32 = 24
	vkStructureTypePipelineColorBlendStateCreateInfo        uint32 = 26
	vkStructureTypePipelineDynamicStateCreateInfo           uint32 = 27
	vkStructureTypeGraphicsPipelineCreateInfo               uint32 = 28
	vkStructureTypePipelineLayoutCreateInfo                 uint32 = 30
	vkStructureTypeSamplerCreateInfo                        uint32 = 31
	vkStructureTypeDescriptorSetLayoutCreateInfo            uint32 = 32
	vkStructureTypeDescriptorPoolCreateInfo                 uint32 = 33
	vkStructureTypeDescriptorSetAllocateInfo                uint32 = 34
	vkStructureTypeWriteDescriptorSet                       uint32 = 35
	vkStructureTypeFramebufferCreateInfo                    uint32 = 37
	vkStructureTypeRenderPassCreateInfo                     uint32 = 38
	vkStructureTypeCommandPoolCreateInfo                    uint32 = 39
	vkStructureTypeCommandBufferAllocateInfo                uint32 = 40
	vkStructureTypeCommandBufferBeginInfo                   uint32 = 42
	vkStructureTypeRenderPassBeginInfo                      uint32 = 43
	vkStructureTypeBufferMemoryBarrier                      uint32 = 44
	vkStructureTypeImageMemoryBarrier                       uint32 = 45
	vkStructureTypeMemoryBarrier                            uint32 = 46
	vkStructureTypePhysicalDeviceVulkan12Features           uint32 = 51
	vkStructureTypeSwapchainCreateInfoKHR                   uint32 = 1000001000
	vkStructureTypePresentInfoKHR                           uint32 = 1000001001
	vkStructureTypeXlibSurfaceCreateInfoKHR                 uint32 = 1000004000
	vkStructureTypeWaylandSurfaceCreateInfoKHR              uint32 = 1000006000
	vkStructureTypePhysicalDeviceFeatures2                  uint32 = 1000059000
	vkStructureTypePhysicalDeviceProperties2                uint32 = 1000059001
	vkStructureTypeFormatProperties2                        uint32 = 1000059002
	vkStructureTypeImageFormatProperties2                   uint32 = 1000059003
	vkStructureTypePhysicalDeviceImageFormatInfo2           uint32 = 1000059004
	vkStructureTypePhysicalDeviceIDProperties               uint32 = 1000071004
	vkStructureTypeMemoryDedicatedRequirements              uint32 = 1000127000
	vkStructureTypeMemoryDedicatedAllocateInfo              uint32 = 1000127001
	vkStructureTypeDebugUtilsMessengerCreateInfoEXT         uint32 = 1000128004
	vkStructureTypeBufferMemoryRequirementsInfo2            uint32 = 1000146000
	vkStructureTypeImageMemoryRequirementsInfo2             uint32 = 1000146001
	vkStructureTypeMemoryRequirements2                      uint32 = 1000146003
	vkStructureTypePhysicalDeviceSamplerYcbcrConversionFeat uint32 = 1000156004
	vkStructureTypeDrmFormatModifierPropertiesListEXT       uint32 = 1000158000
	vkStructureTypePhysicalDeviceMaintenance3Properties     uint32 = 1000168000
	vkStructureTypePhysicalDeviceDriverProperties           uint32 = 1000196000
	vkStructureTypeSemaphoreTypeCreateInfo                  uint32 = 1000207002
	vkStructureTypeTimelineSemaphoreSubmitInfo              uint32 = 1000207003
	vkStructureTypeSemaphoreWaitInfo                        uint32 = 1000207004
	vkStructureTypeSemaphoreSignalInfo                      uint32 = 1000207005
	vkStructureTypeValidationFeaturesEXT                    uint32 = 1000247000
	vkStructureTypeLayerSettingsCreateInfoEXT               uint32 = 1000496000

	vkValidationFeatureEnableSynchronizationValidationEXT uint32 = 4
	vkLayerSettingTypeBool32EXT                           uint32 = 0

	vkMaxPhysicalDeviceNameSize = 256
	vkMaxExtensionNameSize      = 256
	vkMaxDescriptionSize        = 256
	vkUUIDSize                  = 16
	vkLUIDSize                  = 8
	vkMaxDriverNameSize         = 256
	vkMaxDriverInfoSize         = 256

	vkQueueGraphicsBit   uint32 = 0x00000001
	vkQueueFamilyIgnored uint32 = 0xffffffff
	vkWholeSize          uint64 = ^uint64(0)

	vkFormatUndefined          uint32 = 0
	vkFormatR8Unorm            uint32 = 9
	vkFormatR8G8Unorm          uint32 = 16
	vkFormatR8G8B8A8Unorm      uint32 = 37
	vkFormatB8G8R8A8Unorm      uint32 = 44
	vkFormatR16G16B16A16Sfloat uint32 = 97
	vkFormatR32G32B32A32Float  uint32 = 109

	vkFormatFeatureSampledImageBit             uint32 = 0x00000001
	vkFormatFeatureSampledImageFilterLinearBit uint32 = 0x00001000
	vkFormatFeatureColorAttachmentBit          uint32 = 0x00000080
	vkFormatFeatureColorAttachmentBlendBit     uint32 = 0x00000100
	vkFormatFeatureTransferSrcBit              uint32 = 0x00004000
	vkFormatFeatureTransferDstBit              uint32 = 0x00008000
	vkImageType2D                              uint32 = 1
	vkImageViewType2D                          uint32 = 1
	vkImageTilingOptimal                       uint32 = 0
	vkImageLayoutUndefined                     uint32 = 0
	vkImageLayoutGeneral                       uint32 = 1
	vkImageLayoutColorAttachmentOptimal        uint32 = 2
	vkImageLayoutShaderReadOnlyOptimal         uint32 = 5
	vkImageLayoutTransferSrcOptimal            uint32 = 6
	vkImageLayoutTransferDstOptimal            uint32 = 7
	vkImageLayoutPresentSrcKHR                 uint32 = 1000001002
	vkImageAspectColorBit                      uint32 = 0x00000001
	vkComponentSwizzleIdentity                 uint32 = 0
	vkSharingModeExclusive                     uint32 = 0
	vkSampleCount1Bit                          uint32 = 0x00000001

	vkFilterNearest                    uint32 = 0
	vkFilterLinear                     uint32 = 1
	vkSamplerMipmapModeNearest         uint32 = 0
	vkSamplerAddressModeClampToEdge    uint32 = 2
	vkBorderColorFloatTransparentBlack uint32 = 0

	vkBufferUsageTransferSrcBit   uint32 = 0x00000001
	vkBufferUsageTransferDstBit   uint32 = 0x00000002
	vkBufferUsageUniformBufferBit uint32 = 0x00000010
	vkBufferUsageStorageBufferBit uint32 = 0x00000020
	vkBufferUsageVertexBufferBit  uint32 = 0x00000080

	vkImageUsageTransferSrcBit     uint32 = 0x00000001
	vkImageUsageTransferDstBit     uint32 = 0x00000002
	vkImageUsageSampledBit         uint32 = 0x00000004
	vkImageUsageColorAttachmentBit uint32 = 0x00000010

	vkCommandPoolCreateResetCommandBufferBit uint32 = 0x00000002
	vkCommandBufferLevelPrimary              uint32 = 0
	vkCommandBufferUsageOneTime              uint32 = 0x00000001
	vkSubpassContentsInline                  uint32 = 0
	vkSemaphoreTypeBinary                    uint32 = 0
	vkSemaphoreTypeTimeline                  uint32 = 1
	vkSemaphoreWaitAnyBit                    uint32 = 0x00000001

	vkAttachmentLoadOpClear     uint32 = 1
	vkAttachmentStoreOpStore    uint32 = 0
	vkAttachmentLoadOpDontCare  uint32 = 2
	vkAttachmentStoreOpDontCare uint32 = 1

	vkPipelineBindPointGraphics uint32 = 0
	vkSubpassExternal           uint32 = 0xffffffff

	vkDescriptorTypeSampler       uint32 = 0
	vkDescriptorTypeSampledImage  uint32 = 2
	vkDescriptorTypeUniformBuffer uint32 = 6
	vkDescriptorTypeStorageBuffer uint32 = 7

	vkDescriptorPoolCreateFreeDescriptorSetBit uint32 = 0x00000001

	vkShaderStageVertexBit   uint32 = 0x00000001
	vkShaderStageFragmentBit uint32 = 0x00000010

	vkVertexInputRateInstance       uint32 = 1
	vkPrimitiveTopologyTriangleList uint32 = 3
	vkPolygonModeFill               uint32 = 0
	vkCullModeNone                  uint32 = 0
	vkFrontFaceClockwise            uint32 = 1
	vkBlendFactorOne                uint32 = 1
	vkBlendFactorSrcAlpha           uint32 = 6
	vkBlendFactorOneMinusSrcAlpha   uint32 = 7
	vkBlendOpAdd                    uint32 = 0
	vkColorComponentAll             uint32 = 0x0000000f
	vkDynamicStateViewport          uint32 = 0
	vkDynamicStateScissor           uint32 = 1

	vkPipelineStageTopOfPipeBit      uint32 = 0x00000001
	vkPipelineStageVertexInputBit    uint32 = 0x00000004
	vkPipelineStageVertexShaderBit   uint32 = 0x00000008
	vkPipelineStageFragmentShaderBit uint32 = 0x00000080
	vkPipelineStageColorAttachOut    uint32 = 0x00000400
	vkPipelineStageTransferBit       uint32 = 0x00001000
	vkPipelineStageBottomOfPipeBit   uint32 = 0x00002000
	vkPipelineStageHostBit           uint32 = 0x00004000

	vkAccessVertexAttributeReadBit uint32 = 0x00000004
	vkAccessUniformReadBit         uint32 = 0x00000008
	vkAccessShaderReadBit          uint32 = 0x00000020
	vkAccessColorAttachmentReadBit uint32 = 0x00000080
	vkAccessColorAttachmentWrite   uint32 = 0x00000100
	vkAccessTransferReadBit        uint32 = 0x00000800
	vkAccessTransferWriteBit       uint32 = 0x00001000
	vkAccessHostReadBit            uint32 = 0x00002000
	vkAccessHostWriteBit           uint32 = 0x00004000

	vkDebugUtilsMessageSeverityWarningBitEXT uint32 = 0x00000100
	vkDebugUtilsMessageSeverityErrorBitEXT   uint32 = 0x00001000
	vkDebugUtilsMessageTypeGeneralBitEXT     uint32 = 0x00000001
	vkDebugUtilsMessageTypeValidationBitEXT  uint32 = 0x00000002
	vkDebugUtilsMessageTypePerformanceBitEXT uint32 = 0x00000004

	vkColorSpaceSRGBNonlinearKHR      uint32 = 0
	vkColorSpaceDisplayP3NonlinearEXT uint32 = 1000104001
	vkColorSpaceExtendedSRGBLinearEXT uint32 = 1000104002
	vkPresentModeImmediateKHR         uint32 = 0
	vkPresentModeMailboxKHR           uint32 = 1
	vkPresentModeFIFOKHR              uint32 = 2
	vkPresentModeFIFORelaxedKHR       uint32 = 3
	vkSurfaceTransformIdentityBitKHR  uint32 = 0x00000001
	vkCompositeAlphaOpaqueBitKHR      uint32 = 0x00000001
	vkCompositeAlphaInheritBitKHR     uint32 = 0x00000008

	vkValidationLayerName           = "VK_LAYER_KHRONOS_validation"
	vkKhrSurfaceName                = "VK_KHR_surface"
	vkKhrXlibSurfaceName            = "VK_KHR_xlib_surface"
	vkKhrWaylandSurfaceName         = "VK_KHR_wayland_surface"
	vkKhrSwapchainName              = "VK_KHR_swapchain"
	vkExtSwapchainColorspaceName    = "VK_EXT_swapchain_colorspace"
	vkExtDebugUtilsName             = "VK_EXT_debug_utils"
	vkExtValidationFeaturesName     = "VK_EXT_validation_features"
	vkExtLayerSettingsName          = "VK_EXT_layer_settings"
	vkExtImageDrmFormatModifierName = "VK_EXT_image_drm_format_modifier"
	vkKhrExternalMemoryFdName       = "VK_KHR_external_memory_fd"
	vkExtExternalMemoryDmaBufName   = "VK_EXT_external_memory_dma_buf"
	vkKhrExternalSemaphoreFdName    = "VK_KHR_external_semaphore_fd"
	vkExtQueueFamilyForeignName     = "VK_EXT_queue_family_foreign"
)

type vkOffset2D struct {
	_ structs.HostLayout
	x int32
	y int32
}

type vkExtent2D struct {
	_      structs.HostLayout
	width  uint32
	height uint32
}

type vkRect2D struct {
	_      structs.HostLayout
	offset vkOffset2D
	extent vkExtent2D
}

type vkOffset3D struct {
	_ structs.HostLayout
	x int32
	y int32
	z int32
}

type vkExtent3D struct {
	_      structs.HostLayout
	width  uint32
	height uint32
	depth  uint32
}

type vkComponentMapping struct {
	_ structs.HostLayout
	r uint32
	g uint32
	b uint32
	a uint32
}

type vkImageSubresourceRange struct {
	_              structs.HostLayout
	aspectMask     uint32
	baseMipLevel   uint32
	levelCount     uint32
	baseArrayLayer uint32
	layerCount     uint32
}

type vkImageSubresourceLayers struct {
	_              structs.HostLayout
	aspectMask     uint32
	mipLevel       uint32
	baseArrayLayer uint32
	layerCount     uint32
}

type vkClearValue struct {
	_     structs.HostLayout
	color [4]float32
}

type vkApplicationInfo struct {
	_                  structs.HostLayout
	sType              uint32
	pNext              uintptr
	pApplicationName   uintptr
	applicationVersion uint32
	pEngineName        uintptr
	engineVersion      uint32
	apiVersion         uint32
}

type vkInstanceCreateInfo struct {
	_                       structs.HostLayout
	sType                   uint32
	pNext                   uintptr
	flags                   uint32
	pApplicationInfo        uintptr
	enabledLayerCount       uint32
	ppEnabledLayerNames     uintptr
	enabledExtensionCount   uint32
	ppEnabledExtensionNames uintptr
}

type vkValidationFeaturesEXT struct {
	_                              structs.HostLayout
	sType                          uint32
	pNext                          uintptr
	enabledValidationFeatureCount  uint32
	pEnabledValidationFeatures     uintptr
	disabledValidationFeatureCount uint32
	pDisabledValidationFeatures    uintptr
}

type vkLayerSettingEXT struct {
	_           structs.HostLayout
	pLayerName  uintptr
	pSetting    uintptr
	settingType uint32
	valueCount  uint32
	pValues     uintptr
}

type vkLayerSettingsCreateInfoEXT struct {
	_            structs.HostLayout
	sType        uint32
	pNext        uintptr
	settingCount uint32
	pSettings    uintptr
}

type vkLayerProperties struct {
	_                     structs.HostLayout
	layerName             [vkMaxExtensionNameSize]byte
	specVersion           uint32
	implementationVersion uint32
	description           [vkMaxDescriptionSize]byte
}

type vkExtensionProperties struct {
	_             structs.HostLayout
	extensionName [vkMaxExtensionNameSize]byte
	specVersion   uint32
}

type vkDebugUtilsMessengerCreateInfoEXT struct {
	_               structs.HostLayout
	sType           uint32
	pNext           uintptr
	flags           uint32
	messageSeverity uint32
	messageType     uint32
	pfnUserCallback uintptr
	pUserData       uintptr
}

type vkDebugUtilsMessengerCallbackDataEXT struct {
	_                structs.HostLayout
	sType            uint32
	pNext            uintptr
	flags            uint32
	pMessageIdName   uintptr
	messageIdNumber  int32
	pMessage         uintptr
	queueLabelCount  uint32
	pQueueLabels     uintptr
	cmdBufLabelCount uint32
	pCmdBufLabels    uintptr
	objectCount      uint32
	pObjects         uintptr
}

// vkPhysicalDeviceLimits preserves the exact LP64 size (504 B) and 8-byte
// alignment anchor required by VkPhysicalDeviceProperties.limits (offset 296).
type vkPhysicalDeviceLimits struct {
	_                                  structs.HostLayout
	maxImageDimension1D                uint32
	maxImageDimension2D                uint32
	_                                  [16]byte
	maxUniformBufferRange              uint32
	maxStorageBufferRange              uint32
	_                                  [4]byte
	maxMemoryAllocationCount           uint32
	_                                  [8]byte
	bufferImageGranularity             uint64
	_                                  [72]byte
	maxVertexInputAttributes           uint32
	_                                  [4]byte
	maxVertexInputAttributeOffset      uint32
	maxVertexInputBindingStride        uint32
	_                                  [176]byte
	minUniformBufferOffsetAlignment    uint64
	minStorageBufferOffsetAlignment    uint64
	_                                  [28]byte
	maxFramebufferWidth                uint32
	maxFramebufferHeight               uint32
	_                                  [108]byte
	optimalBufferCopyOffsetAlignment   uint64
	optimalBufferCopyRowPitchAlignment uint64
	nonCoherentAtomSize                uint64
}

type vkPhysicalDeviceSparseProperties struct {
	_                                     structs.HostLayout
	residencyStandard2DBlockShape         uint32
	residencyStandard2DMultisampleBlockSh uint32
	residencyStandard3DBlockShape         uint32
	residencyAlignedMipSize               uint32
	residencyNonResidentStrict            uint32
}

type vkPhysicalDeviceProperties struct {
	_                 structs.HostLayout
	apiVersion        uint32
	driverVersion     uint32
	vendorID          uint32
	deviceID          uint32
	deviceType        uint32
	deviceName        [vkMaxPhysicalDeviceNameSize]byte
	pipelineCacheUUID [vkUUIDSize]byte
	limits            vkPhysicalDeviceLimits
	sparseProperties  vkPhysicalDeviceSparseProperties
}

type vkPhysicalDeviceProperties2 struct {
	_          structs.HostLayout
	sType      uint32
	pNext      uintptr
	properties vkPhysicalDeviceProperties
}

type vkConformanceVersion struct {
	_        structs.HostLayout
	major    uint8
	minor    uint8
	subminor uint8
	patch    uint8
}

type vkPhysicalDeviceDriverProperties struct {
	_                  structs.HostLayout
	sType              uint32
	pNext              uintptr
	driverID           uint32
	driverName         [vkMaxDriverNameSize]byte
	driverInfo         [vkMaxDriverInfoSize]byte
	conformanceVersion vkConformanceVersion
}

type vkPhysicalDeviceIDProperties struct {
	_               structs.HostLayout
	sType           uint32
	pNext           uintptr
	deviceUUID      [vkUUIDSize]byte
	driverUUID      [vkUUIDSize]byte
	deviceLUID      [vkLUIDSize]byte
	deviceNodeMask  uint32
	deviceLUIDValid uint32
}

type vkPhysicalDeviceMaintenance3Properties struct {
	_                       structs.HostLayout
	sType                   uint32
	pNext                   uintptr
	maxPerSetDescriptors    uint32
	maxMemoryAllocationSize uint64
}

type vkPhysicalDeviceFeatures struct {
	_ structs.HostLayout
	_ [55]uint32
}

type vkPhysicalDeviceFeatures2 struct {
	_        structs.HostLayout
	sType    uint32
	pNext    uintptr
	features vkPhysicalDeviceFeatures
}

type vkPhysicalDeviceVulkan12Features struct {
	_                                              structs.HostLayout
	sType                                          uint32
	pNext                                          uintptr
	samplerMirrorClampToEdge                       uint32
	drawIndirectCount                              uint32
	storageBuffer8BitAccess                        uint32
	uniformAndStorageBuffer8BitAccess              uint32
	storagePushConstant8                           uint32
	shaderBufferInt64Atomics                       uint32
	shaderSharedInt64Atomics                       uint32
	shaderFloat16                                  uint32
	shaderInt8                                     uint32
	descriptorIndexing                             uint32
	shaderInputAttachmentArrayDynamicIndexing      uint32
	shaderUniformTexelBufferArrayDynamicIndexing   uint32
	shaderStorageTexelBufferArrayDynamicIndexing   uint32
	shaderUniformBufferArrayNonUniformIndexing     uint32
	shaderSampledImageArrayNonUniformIndexing      uint32
	shaderStorageBufferArrayNonUniformIndexing     uint32
	shaderStorageImageArrayNonUniformIndexing      uint32
	shaderInputAttachmentArrayNonUniformIndexing   uint32
	shaderUniformTexelBufferArrayNonUniformIndexin uint32
	shaderStorageTexelBufferArrayNonUniformIndexin uint32
	descriptorBindingUniformBufferUpdateAfterBind  uint32
	descriptorBindingSampledImageUpdateAfterBind   uint32
	descriptorBindingStorageImageUpdateAfterBind   uint32
	descriptorBindingStorageBufferUpdateAfterBind  uint32
	descriptorBindingUniformTexelBufferUpdateAfter uint32
	descriptorBindingStorageTexelBufferUpdateAfter uint32
	descriptorBindingUpdateUnusedWhilePending      uint32
	descriptorBindingPartiallyBound                uint32
	descriptorBindingVariableDescriptorCount       uint32
	runtimeDescriptorArray                         uint32
	samplerFilterMinmax                            uint32
	scalarBlockLayout                              uint32
	imagelessFramebuffer                           uint32
	uniformBufferStandardLayout                    uint32
	shaderSubgroupExtendedTypes                    uint32
	separateDepthStencilLayouts                    uint32
	hostQueryReset                                 uint32
	timelineSemaphore                              uint32
	bufferDeviceAddress                            uint32
	bufferDeviceAddressCaptureReplay               uint32
	bufferDeviceAddressMultiDevice                 uint32
	vulkanMemoryModel                              uint32
	vulkanMemoryModelDeviceScope                   uint32
	vulkanMemoryModelAvailabilityVisibilityChains  uint32
	shaderOutputViewportIndex                      uint32
	shaderOutputLayer                              uint32
	subgroupBroadcastDynamicId                     uint32
}

type vkPhysicalDeviceSamplerYcbcrConversionFeatures struct {
	_                      structs.HostLayout
	sType                  uint32
	pNext                  uintptr
	samplerYcbcrConversion uint32
}

type vkQueueFamilyProperties struct {
	_                           structs.HostLayout
	queueFlags                  uint32
	queueCount                  uint32
	timestampValidBits          uint32
	minImageTransferGranularity vkExtent3D
}

type vkMemoryType struct {
	_             structs.HostLayout
	propertyFlags uint32
	heapIndex     uint32
}

type vkMemoryHeap struct {
	_     structs.HostLayout
	size  uint64
	flags uint32
}

type vkPhysicalDeviceMemoryProperties struct {
	_               structs.HostLayout
	memoryTypeCount uint32
	memoryTypes     [vkMaxMemoryTypes]vkMemoryType
	memoryHeapCount uint32
	memoryHeaps     [vkMaxMemoryHeaps]vkMemoryHeap
}

type vkMemoryAllocateInfo struct {
	_               structs.HostLayout
	sType           uint32
	pNext           uintptr
	allocationSize  uint64
	memoryTypeIndex uint32
}

type vkMemoryDedicatedAllocateInfo struct {
	_      structs.HostLayout
	sType  uint32
	pNext  uintptr
	image  uint64
	buffer uint64
}

type vkMemoryRequirements struct {
	_              structs.HostLayout
	size           uint64
	alignment      uint64
	memoryTypeBits uint32
}

type vkMemoryRequirements2 struct {
	_                  structs.HostLayout
	sType              uint32
	pNext              uintptr
	memoryRequirements vkMemoryRequirements
}

type vkMemoryDedicatedRequirements struct {
	_                           structs.HostLayout
	sType                       uint32
	pNext                       uintptr
	prefersDedicatedAllocation  uint32
	requiresDedicatedAllocation uint32
}

type vkBufferMemoryRequirementsInfo2 struct {
	_      structs.HostLayout
	sType  uint32
	pNext  uintptr
	buffer uint64
}

type vkImageMemoryRequirementsInfo2 struct {
	_     structs.HostLayout
	sType uint32
	pNext uintptr
	image uint64
}

type vkMappedMemoryRange struct {
	_      structs.HostLayout
	sType  uint32
	pNext  uintptr
	memory uint64
	offset uint64
	size   uint64
}

type vkBufferCreateInfo struct {
	_                     structs.HostLayout
	sType                 uint32
	pNext                 uintptr
	flags                 uint32
	size                  uint64
	usage                 uint32
	sharingMode           uint32
	queueFamilyIndexCount uint32
	pQueueFamilyIndices   uintptr
}

type vkImageCreateInfo struct {
	_                     structs.HostLayout
	sType                 uint32
	pNext                 uintptr
	flags                 uint32
	imageType             uint32
	format                uint32
	extent                vkExtent3D
	mipLevels             uint32
	arrayLayers           uint32
	samples               uint32
	tiling                uint32
	usage                 uint32
	sharingMode           uint32
	queueFamilyIndexCount uint32
	pQueueFamilyIndices   uintptr
	initialLayout         uint32
}

type vkImageViewCreateInfo struct {
	_                structs.HostLayout
	sType            uint32
	pNext            uintptr
	flags            uint32
	image            uint64
	viewType         uint32
	format           uint32
	components       vkComponentMapping
	subresourceRange vkImageSubresourceRange
}

type vkSamplerCreateInfo struct {
	_                       structs.HostLayout
	sType                   uint32
	pNext                   uintptr
	flags                   uint32
	magFilter               uint32
	minFilter               uint32
	mipmapMode              uint32
	addressModeU            uint32
	addressModeV            uint32
	addressModeW            uint32
	mipLodBias              float32
	anisotropyEnable        uint32
	maxAnisotropy           float32
	compareEnable           uint32
	compareOp               uint32
	minLod                  float32
	maxLod                  float32
	borderColor             uint32
	unnormalizedCoordinates uint32
}

type vkShaderModuleCreateInfo struct {
	_        structs.HostLayout
	sType    uint32
	pNext    uintptr
	flags    uint32
	codeSize uint64
	pCode    uintptr
}

type vkDescriptorSetLayoutBinding struct {
	_                  structs.HostLayout
	binding            uint32
	descriptorType     uint32
	descriptorCount    uint32
	stageFlags         uint32
	pImmutableSamplers uintptr
}

type vkDescriptorSetLayoutCreateInfo struct {
	_            structs.HostLayout
	sType        uint32
	pNext        uintptr
	flags        uint32
	bindingCount uint32
	pBindings    uintptr
}

type vkDescriptorPoolSize struct {
	_               structs.HostLayout
	descriptorType  uint32
	descriptorCount uint32
}

type vkDescriptorPoolCreateInfo struct {
	_             structs.HostLayout
	sType         uint32
	pNext         uintptr
	flags         uint32
	maxSets       uint32
	poolSizeCount uint32
	pPoolSizes    uintptr
}

type vkDescriptorSetAllocateInfo struct {
	_                  structs.HostLayout
	sType              uint32
	pNext              uintptr
	descriptorPool     uint64
	descriptorSetCount uint32
	pSetLayouts        uintptr
}

type vkDescriptorImageInfo struct {
	_           structs.HostLayout
	sampler     uint64
	imageView   uint64
	imageLayout uint32
}

type vkDescriptorBufferInfo struct {
	_      structs.HostLayout
	buffer uint64
	offset uint64
	rng    uint64
}

type vkWriteDescriptorSet struct {
	_                structs.HostLayout
	sType            uint32
	pNext            uintptr
	dstSet           uint64
	dstBinding       uint32
	dstArrayElement  uint32
	descriptorCount  uint32
	descriptorType   uint32
	pImageInfo       uintptr
	pBufferInfo      uintptr
	pTexelBufferView uintptr
}

type vkPipelineLayoutCreateInfo struct {
	_                      structs.HostLayout
	sType                  uint32
	pNext                  uintptr
	flags                  uint32
	setLayoutCount         uint32
	pSetLayouts            uintptr
	pushConstantRangeCount uint32
	pPushConstantRanges    uintptr
}

type vkAttachmentDescription struct {
	_              structs.HostLayout
	flags          uint32
	format         uint32
	samples        uint32
	loadOp         uint32
	storeOp        uint32
	stencilLoadOp  uint32
	stencilStoreOp uint32
	initialLayout  uint32
	finalLayout    uint32
}

type vkAttachmentReference struct {
	_          structs.HostLayout
	attachment uint32
	layout     uint32
}

type vkSubpassDescription struct {
	_                       structs.HostLayout
	flags                   uint32
	pipelineBindPoint       uint32
	inputAttachmentCount    uint32
	pInputAttachments       uintptr
	colorAttachmentCount    uint32
	pColorAttachments       uintptr
	pResolveAttachments     uintptr
	pDepthStencilAttachment uintptr
	preserveAttachmentCount uint32
	pPreserveAttachments    uintptr
}

type vkSubpassDependency struct {
	_               structs.HostLayout
	srcSubpass      uint32
	dstSubpass      uint32
	srcStageMask    uint32
	dstStageMask    uint32
	srcAccessMask   uint32
	dstAccessMask   uint32
	dependencyFlags uint32
}

type vkRenderPassCreateInfo struct {
	_               structs.HostLayout
	sType           uint32
	pNext           uintptr
	flags           uint32
	attachmentCount uint32
	pAttachments    uintptr
	subpassCount    uint32
	pSubpasses      uintptr
	dependencyCount uint32
	pDependencies   uintptr
}

type vkFramebufferCreateInfo struct {
	_               structs.HostLayout
	sType           uint32
	pNext           uintptr
	flags           uint32
	renderPass      uint64
	attachmentCount uint32
	pAttachments    uintptr
	width           uint32
	height          uint32
	layers          uint32
}

type vkRenderPassBeginInfo struct {
	_           structs.HostLayout
	sType       uint32
	pNext       uintptr
	renderPass  uint64
	framebuffer uint64
	renderArea  vkRect2D
	clearCount  uint32
	pClearVals  uintptr
}

type vkPipelineShaderStageCreateInfo struct {
	_                   structs.HostLayout
	sType               uint32
	pNext               uintptr
	flags               uint32
	stage               uint32
	module              uint64
	pName               uintptr
	pSpecializationInfo uintptr
}

type vkVertexInputBindingDescription struct {
	_         structs.HostLayout
	binding   uint32
	stride    uint32
	inputRate uint32
}

type vkVertexInputAttributeDescription struct {
	_        structs.HostLayout
	location uint32
	binding  uint32
	format   uint32
	offset   uint32
}

type vkPipelineVertexInputStateCreateInfo struct {
	_                               structs.HostLayout
	sType                           uint32
	pNext                           uintptr
	flags                           uint32
	vertexBindingDescriptionCount   uint32
	pVertexBindingDescriptions      uintptr
	vertexAttributeDescriptionCount uint32
	pVertexAttributeDescriptions    uintptr
}

type vkPipelineInputAssemblyStateCreateInfo struct {
	_                      structs.HostLayout
	sType                  uint32
	pNext                  uintptr
	flags                  uint32
	topology               uint32
	primitiveRestartEnable uint32
}

type vkPipelineViewportStateCreateInfo struct {
	_             structs.HostLayout
	sType         uint32
	pNext         uintptr
	flags         uint32
	viewportCount uint32
	pViewports    uintptr
	scissorCount  uint32
	pScissors     uintptr
}

type vkPipelineRasterizationStateCreateInfo struct {
	_                       structs.HostLayout
	sType                   uint32
	pNext                   uintptr
	flags                   uint32
	depthClampEnable        uint32
	rasterizerDiscardEnable uint32
	polygonMode             uint32
	cullMode                uint32
	frontFace               uint32
	depthBiasEnable         uint32
	depthBiasConstantFactor float32
	depthBiasClamp          float32
	depthBiasSlopeFactor    float32
	lineWidth               float32
}

type vkPipelineMultisampleStateCreateInfo struct {
	_                     structs.HostLayout
	sType                 uint32
	pNext                 uintptr
	flags                 uint32
	rasterizationSamples  uint32
	sampleShadingEnable   uint32
	minSampleShading      float32
	pSampleMask           uintptr
	alphaToCoverageEnable uint32
	alphaToOneEnable      uint32
}

type vkPipelineColorBlendAttachmentState struct {
	_                   structs.HostLayout
	blendEnable         uint32
	srcColorBlendFactor uint32
	dstColorBlendFactor uint32
	colorBlendOp        uint32
	srcAlphaBlendFactor uint32
	dstAlphaBlendFactor uint32
	alphaBlendOp        uint32
	colorWriteMask      uint32
}

type vkPipelineColorBlendStateCreateInfo struct {
	_               structs.HostLayout
	sType           uint32
	pNext           uintptr
	flags           uint32
	logicOpEnable   uint32
	logicOp         uint32
	attachmentCount uint32
	pAttachments    uintptr
	blendConstants  [4]float32
}

type vkPipelineDynamicStateCreateInfo struct {
	_                 structs.HostLayout
	sType             uint32
	pNext             uintptr
	flags             uint32
	dynamicStateCount uint32
	pDynamicStates    uintptr
}

type vkGraphicsPipelineCreateInfo struct {
	_                   structs.HostLayout
	sType               uint32
	pNext               uintptr
	flags               uint32
	stageCount          uint32
	pStages             uintptr
	pVertexInputState   uintptr
	pInputAssemblyState uintptr
	pTessellationState  uintptr
	pViewportState      uintptr
	pRasterizationState uintptr
	pMultisampleState   uintptr
	pDepthStencilState  uintptr
	pColorBlendState    uintptr
	pDynamicState       uintptr
	layout              uint64
	renderPass          uint64
	subpass             uint32
	basePipelineHandle  uint64
	basePipelineIndex   int32
}

type vkFormatProperties struct {
	_                     structs.HostLayout
	linearTilingFeatures  uint32
	optimalTilingFeatures uint32
	bufferFeatures        uint32
}

type vkFormatProperties2 struct {
	_                structs.HostLayout
	sType            uint32
	pNext            uintptr
	formatProperties vkFormatProperties
}

type vkDrmFormatModifierPropertiesEXT struct {
	_                               structs.HostLayout
	drmFormatModifier               uint64
	drmFormatModifierPlaneCount     uint32
	drmFormatModifierTilingFeatures uint32
}

type vkDrmFormatModifierPropertiesListEXT struct {
	_                            structs.HostLayout
	sType                        uint32
	pNext                        uintptr
	drmFormatModifierCount       uint32
	pDrmFormatModifierProperties uintptr
}

type vkPhysicalDeviceImageFormatInfo2 struct {
	_         structs.HostLayout
	sType     uint32
	pNext     uintptr
	format    uint32
	imageType uint32
	tiling    uint32
	usage     uint32
	flags     uint32
}

type vkImageFormatProperties struct {
	_               structs.HostLayout
	maxExtent       vkExtent3D
	maxMipLevels    uint32
	maxArrayLayers  uint32
	sampleCounts    uint32
	maxResourceSize uint64
}

type vkImageFormatProperties2 struct {
	_                     structs.HostLayout
	sType                 uint32
	pNext                 uintptr
	imageFormatProperties vkImageFormatProperties
}

type vkDeviceQueueCreateInfo struct {
	_                structs.HostLayout
	sType            uint32
	pNext            uintptr
	flags            uint32
	queueFamilyIndex uint32
	queueCount       uint32
	pQueuePriorities uintptr
}

type vkDeviceCreateInfo struct {
	_                       structs.HostLayout
	sType                   uint32
	pNext                   uintptr
	flags                   uint32
	queueCreateInfoCount    uint32
	pQueueCreateInfos       uintptr
	enabledLayerCount       uint32
	ppEnabledLayerNames     uintptr
	enabledExtensionCount   uint32
	ppEnabledExtensionNames uintptr
	pEnabledFeatures        uintptr
}

type vkFenceCreateInfo struct {
	_     structs.HostLayout
	sType uint32
	pNext uintptr
	flags uint32
}

type vkSemaphoreCreateInfo struct {
	_     structs.HostLayout
	sType uint32
	pNext uintptr
	flags uint32
}

type vkSemaphoreTypeCreateInfo struct {
	_             structs.HostLayout
	sType         uint32
	pNext         uintptr
	semaphoreType uint32
	initialValue  uint64
}

type vkTimelineSemaphoreSubmitInfo struct {
	_                         structs.HostLayout
	sType                     uint32
	pNext                     uintptr
	waitSemaphoreValueCount   uint32
	pWaitSemaphoreValues      uintptr
	signalSemaphoreValueCount uint32
	pSignalSemaphoreValues    uintptr
}

type vkSemaphoreWaitInfo struct {
	_              structs.HostLayout
	sType          uint32
	pNext          uintptr
	flags          uint32
	semaphoreCount uint32
	pSemaphores    uintptr
	pValues        uintptr
}

type vkSemaphoreSignalInfo struct {
	_         structs.HostLayout
	sType     uint32
	pNext     uintptr
	semaphore uint64
	value     uint64
}

type vkSubmitInfo struct {
	_                    structs.HostLayout
	sType                uint32
	pNext                uintptr
	waitSemaphoreCount   uint32
	pWaitSemaphores      uintptr
	pWaitDstStageMask    uintptr
	commandBufferCount   uint32
	pCommandBuffers      uintptr
	signalSemaphoreCount uint32
	pSignalSemaphores    uintptr
}

type vkCommandPoolCreateInfo struct {
	_                structs.HostLayout
	sType            uint32
	pNext            uintptr
	flags            uint32
	queueFamilyIndex uint32
}

type vkCommandBufferAllocateInfo struct {
	_                  structs.HostLayout
	sType              uint32
	pNext              uintptr
	commandPool        uint64
	level              uint32
	commandBufferCount uint32
}

type vkCommandBufferBeginInfo struct {
	_                structs.HostLayout
	sType            uint32
	pNext            uintptr
	flags            uint32
	pInheritanceInfo uintptr
}

type vkMemoryBarrier struct {
	_             structs.HostLayout
	sType         uint32
	pNext         uintptr
	srcAccessMask uint32
	dstAccessMask uint32
}

type vkBufferMemoryBarrier struct {
	_                   structs.HostLayout
	sType               uint32
	pNext               uintptr
	srcAccessMask       uint32
	dstAccessMask       uint32
	srcQueueFamilyIndex uint32
	dstQueueFamilyIndex uint32
	buffer              uint64
	offset              uint64
	size                uint64
}

type vkImageMemoryBarrier struct {
	_                   structs.HostLayout
	sType               uint32
	pNext               uintptr
	srcAccessMask       uint32
	dstAccessMask       uint32
	oldLayout           uint32
	newLayout           uint32
	srcQueueFamilyIndex uint32
	dstQueueFamilyIndex uint32
	image               uint64
	subresourceRange    vkImageSubresourceRange
}

type vkBufferImageCopy struct {
	_                 structs.HostLayout
	bufferOffset      uint64
	bufferRowLength   uint32
	bufferImageHeight uint32
	imageSubresource  vkImageSubresourceLayers
	imageOffset       vkOffset3D
	imageExtent       vkExtent3D
}

type vkImageCopy struct {
	_              structs.HostLayout
	srcSubresource vkImageSubresourceLayers
	srcOffset      vkOffset3D
	dstSubresource vkImageSubresourceLayers
	dstOffset      vkOffset3D
	extent         vkExtent3D
}

type vkViewport struct {
	_        structs.HostLayout
	x        float32
	y        float32
	width    float32
	height   float32
	minDepth float32
	maxDepth float32
}

type vkXlibSurfaceCreateInfoKHR struct {
	_      structs.HostLayout
	sType  uint32
	pNext  uintptr
	flags  uint32
	dpy    uintptr
	window uint64
}

type vkWaylandSurfaceCreateInfoKHR struct {
	_       structs.HostLayout
	sType   uint32
	pNext   uintptr
	flags   uint32
	display uintptr
	surface uintptr
}

type vkSurfaceCapabilitiesKHR struct {
	_                       structs.HostLayout
	minImageCount           uint32
	maxImageCount           uint32
	currentExtent           vkExtent2D
	minImageExtent          vkExtent2D
	maxImageExtent          vkExtent2D
	maxImageArrayLayers     uint32
	supportedTransforms     uint32
	currentTransform        uint32
	supportedCompositeAlpha uint32
	supportedUsageFlags     uint32
}

type vkSurfaceFormatKHR struct {
	_          structs.HostLayout
	format     uint32
	colorSpace uint32
}

type vkSwapchainCreateInfoKHR struct {
	_                     structs.HostLayout
	sType                 uint32
	pNext                 uintptr
	flags                 uint32
	surface               uint64
	minImageCount         uint32
	imageFormat           uint32
	imageColorSpace       uint32
	imageExtent           vkExtent2D
	imageArrayLayers      uint32
	imageUsage            uint32
	imageSharingMode      uint32
	queueFamilyIndexCount uint32
	pQueueFamilyIndices   uintptr
	preTransform          uint32
	compositeAlpha        uint32
	presentMode           uint32
	clipped               uint32
	oldSwapchain          uint64
}

type vkPresentInfoKHR struct {
	_                  structs.HostLayout
	sType              uint32
	pNext              uintptr
	waitSemaphoreCount uint32
	pWaitSemaphores    uintptr
	swapchainCount     uint32
	pSwapchains        uintptr
	pImageIndices      uintptr
	pResults           uintptr
}
