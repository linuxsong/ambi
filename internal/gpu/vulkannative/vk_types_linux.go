//go:build linux && !android && (amd64 || arm64)

package vulkannative

import "structs"

// Linux LP64 Vulkan 1.2 ABI constants and non-exported struct mirrors verified
// against <vulkan/vulkan.h> by TestVulkanABILayoutAgainstHeader.
const (
	vkAPIVersion12 = (1 << 22) | (2 << 12)
	vkTrue         = 1

	vkStructureTypeApplicationInfo                          uint32 = 0
	vkStructureTypeInstanceCreateInfo                       uint32 = 1
	vkStructureTypeDeviceQueueCreateInfo                    uint32 = 2
	vkStructureTypeDeviceCreateInfo                         uint32 = 3
	vkStructureTypeMemoryAllocateInfo                       uint32 = 5
	vkStructureTypeMappedMemoryRange                        uint32 = 6
	vkStructureTypeBufferCreateInfo                         uint32 = 12
	vkStructureTypeImageCreateInfo                          uint32 = 14
	vkStructureTypeCommandPoolCreateInfo                    uint32 = 39
	vkStructureTypeCommandBufferAllocateInfo                uint32 = 40
	vkStructureTypeCommandBufferBeginInfo                   uint32 = 42
	vkStructureTypeMemoryBarrier                            uint32 = 46
	vkStructureTypePhysicalDeviceVulkan12Features           uint32 = 51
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

	vkMaxPhysicalDeviceNameSize = 256
	vkMaxExtensionNameSize      = 256
	vkMaxDescriptionSize        = 256
	vkUUIDSize                  = 16
	vkLUIDSize                  = 8
	vkMaxDriverNameSize         = 256
	vkMaxDriverInfoSize         = 256

	vkQueueGraphicsBit uint32 = 0x00000001

	vkFormatR8Unorm            uint32 = 9
	vkFormatR8G8Unorm          uint32 = 16
	vkFormatR8G8B8A8Unorm      uint32 = 37
	vkFormatB8G8R8A8Unorm      uint32 = 44
	vkFormatR16G16B16A16Sfloat uint32 = 97

	vkFormatFeatureSampledImageBit uint32 = 0x00000001
	vkImageType2D                  uint32 = 1
	vkImageTilingOptimal           uint32 = 0
	vkImageLayoutUndefined         uint32 = 0
	vkSharingModeExclusive         uint32 = 0
	vkSampleCount1Bit              uint32 = 0x00000001

	vkBufferUsageTransferSrcBit   uint32 = 0x00000001
	vkBufferUsageTransferDstBit   uint32 = 0x00000002
	vkBufferUsageUniformBufferBit uint32 = 0x00000010
	vkBufferUsageVertexBufferBit  uint32 = 0x00000080

	vkImageUsageTransferSrcBit     uint32 = 0x00000001
	vkImageUsageTransferDstBit     uint32 = 0x00000002
	vkImageUsageSampledBit         uint32 = 0x00000004
	vkImageUsageColorAttachmentBit uint32 = 0x00000010

	vkCommandBufferLevelPrimary uint32 = 0
	vkCommandBufferUsageOneTime uint32 = 0x00000001

	vkPipelineStageFragmentShaderBit uint32 = 0x00000080
	vkPipelineStageTransferBit       uint32 = 0x00001000
	vkAccessShaderReadBit            uint32 = 0x00000020
	vkAccessTransferWriteBit         uint32 = 0x00001000

	vkDebugUtilsMessageSeverityWarningBitEXT uint32 = 0x00000100
	vkDebugUtilsMessageSeverityErrorBitEXT   uint32 = 0x00001000
	vkDebugUtilsMessageTypeGeneralBitEXT     uint32 = 0x00000001
	vkDebugUtilsMessageTypeValidationBitEXT  uint32 = 0x00000002
	vkDebugUtilsMessageTypePerformanceBitEXT uint32 = 0x00000004

	vkValidationLayerName           = "VK_LAYER_KHRONOS_validation"
	vkExtDebugUtilsName             = "VK_EXT_debug_utils"
	vkExtImageDrmFormatModifierName = "VK_EXT_image_drm_format_modifier"
	vkKhrExternalMemoryFdName       = "VK_KHR_external_memory_fd"
	vkExtExternalMemoryDmaBufName   = "VK_EXT_external_memory_dma_buf"
	vkKhrExternalSemaphoreFdName    = "VK_KHR_external_semaphore_fd"
	vkExtQueueFamilyForeignName     = "VK_EXT_queue_family_foreign"
)

type vkExtent3D struct {
	_      structs.HostLayout
	width  uint32
	height uint32
	depth  uint32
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
	_                                structs.HostLayout
	maxImageDimension1D              uint32
	maxImageDimension2D              uint32
	_                                [28]byte
	maxMemoryAllocationCount         uint32
	_                                [8]byte
	bufferImageGranularity           uint64
	_                                [424]byte
	optimalBufferCopyOffsetAlignment uint64
	_                                [8]byte
	nonCoherentAtomSize              uint64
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

type vkViewport struct {
	_        structs.HostLayout
	x        float32
	y        float32
	width    float32
	height   float32
	minDepth float32
	maxDepth float32
}
