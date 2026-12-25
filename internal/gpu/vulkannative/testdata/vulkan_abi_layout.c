#include <stddef.h>
#include <stdint.h>
#include <vulkan/vulkan.h>

typedef struct {
    const char *name;
    size_t size;
    size_t align;
} AbiStructLayout;

typedef struct {
    const char *struct_name;
    const char *field_name;
    size_t offset;
} AbiFieldOffset;

#define LAYOUT(T) { #T, sizeof(T), _Alignof(T) }
#define FIELD(T, F) { #T, #F, offsetof(T, F) }

static const AbiStructLayout kLayouts[] = {
    LAYOUT(VkExtent3D),
    LAYOUT(VkApplicationInfo),
    LAYOUT(VkInstanceCreateInfo),
    LAYOUT(VkLayerProperties),
    LAYOUT(VkExtensionProperties),
    LAYOUT(VkDebugUtilsMessengerCreateInfoEXT),
    LAYOUT(VkDebugUtilsMessengerCallbackDataEXT),
    LAYOUT(VkPhysicalDeviceLimits),
    LAYOUT(VkPhysicalDeviceSparseProperties),
    LAYOUT(VkPhysicalDeviceProperties),
    LAYOUT(VkPhysicalDeviceProperties2),
    LAYOUT(VkConformanceVersion),
    LAYOUT(VkPhysicalDeviceDriverProperties),
    LAYOUT(VkPhysicalDeviceIDProperties),
    LAYOUT(VkPhysicalDeviceFeatures),
    LAYOUT(VkPhysicalDeviceFeatures2),
    LAYOUT(VkPhysicalDeviceVulkan12Features),
    LAYOUT(VkPhysicalDeviceSamplerYcbcrConversionFeatures),
    LAYOUT(VkQueueFamilyProperties),
    LAYOUT(VkMemoryType),
    LAYOUT(VkMemoryHeap),
    LAYOUT(VkPhysicalDeviceMemoryProperties),
    LAYOUT(VkFormatProperties),
    LAYOUT(VkFormatProperties2),
    LAYOUT(VkDrmFormatModifierPropertiesEXT),
    LAYOUT(VkDrmFormatModifierPropertiesListEXT),
    LAYOUT(VkPhysicalDeviceImageFormatInfo2),
    LAYOUT(VkImageFormatProperties),
    LAYOUT(VkImageFormatProperties2),
    LAYOUT(VkDeviceQueueCreateInfo),
    LAYOUT(VkDeviceCreateInfo),
    LAYOUT(VkCommandPoolCreateInfo),
    LAYOUT(VkCommandBufferAllocateInfo),
    LAYOUT(VkCommandBufferBeginInfo),
    LAYOUT(VkMemoryBarrier),
    LAYOUT(VkViewport),
};

static const AbiFieldOffset kOffsets[] = {
    FIELD(VkExtent3D, width),
    FIELD(VkExtent3D, height),
    FIELD(VkExtent3D, depth),

    FIELD(VkApplicationInfo, sType),
    FIELD(VkApplicationInfo, pNext),
    FIELD(VkApplicationInfo, pApplicationName),
    FIELD(VkApplicationInfo, applicationVersion),
    FIELD(VkApplicationInfo, pEngineName),
    FIELD(VkApplicationInfo, engineVersion),
    FIELD(VkApplicationInfo, apiVersion),

    FIELD(VkInstanceCreateInfo, sType),
    FIELD(VkInstanceCreateInfo, pNext),
    FIELD(VkInstanceCreateInfo, flags),
    FIELD(VkInstanceCreateInfo, pApplicationInfo),
    FIELD(VkInstanceCreateInfo, enabledLayerCount),
    FIELD(VkInstanceCreateInfo, ppEnabledLayerNames),
    FIELD(VkInstanceCreateInfo, enabledExtensionCount),
    FIELD(VkInstanceCreateInfo, ppEnabledExtensionNames),

    FIELD(VkLayerProperties, layerName),
    FIELD(VkLayerProperties, specVersion),
    FIELD(VkLayerProperties, implementationVersion),
    FIELD(VkLayerProperties, description),

    FIELD(VkExtensionProperties, extensionName),
    FIELD(VkExtensionProperties, specVersion),

    FIELD(VkDebugUtilsMessengerCreateInfoEXT, sType),
    FIELD(VkDebugUtilsMessengerCreateInfoEXT, pNext),
    FIELD(VkDebugUtilsMessengerCreateInfoEXT, flags),
    FIELD(VkDebugUtilsMessengerCreateInfoEXT, messageSeverity),
    FIELD(VkDebugUtilsMessengerCreateInfoEXT, messageType),
    FIELD(VkDebugUtilsMessengerCreateInfoEXT, pfnUserCallback),
    FIELD(VkDebugUtilsMessengerCreateInfoEXT, pUserData),

    FIELD(VkDebugUtilsMessengerCallbackDataEXT, sType),
    FIELD(VkDebugUtilsMessengerCallbackDataEXT, pNext),
    FIELD(VkDebugUtilsMessengerCallbackDataEXT, flags),
    FIELD(VkDebugUtilsMessengerCallbackDataEXT, pMessageIdName),
    FIELD(VkDebugUtilsMessengerCallbackDataEXT, messageIdNumber),
    FIELD(VkDebugUtilsMessengerCallbackDataEXT, pMessage),
    FIELD(VkDebugUtilsMessengerCallbackDataEXT, queueLabelCount),
    FIELD(VkDebugUtilsMessengerCallbackDataEXT, pQueueLabels),
    FIELD(VkDebugUtilsMessengerCallbackDataEXT, cmdBufLabelCount),
    FIELD(VkDebugUtilsMessengerCallbackDataEXT, pCmdBufLabels),
    FIELD(VkDebugUtilsMessengerCallbackDataEXT, objectCount),
    FIELD(VkDebugUtilsMessengerCallbackDataEXT, pObjects),

    FIELD(VkPhysicalDeviceLimits, maxImageDimension1D),
    FIELD(VkPhysicalDeviceLimits, maxImageDimension2D),
    FIELD(VkPhysicalDeviceLimits, maxMemoryAllocationCount),
    FIELD(VkPhysicalDeviceLimits, bufferImageGranularity),
    FIELD(VkPhysicalDeviceLimits, optimalBufferCopyOffsetAlignment),
    FIELD(VkPhysicalDeviceLimits, nonCoherentAtomSize),

    FIELD(VkPhysicalDeviceSparseProperties, residencyStandard2DBlockShape),
    FIELD(VkPhysicalDeviceSparseProperties, residencyStandard2DMultisampleBlockShape),
    FIELD(VkPhysicalDeviceSparseProperties, residencyStandard3DBlockShape),
    FIELD(VkPhysicalDeviceSparseProperties, residencyAlignedMipSize),
    FIELD(VkPhysicalDeviceSparseProperties, residencyNonResidentStrict),

    FIELD(VkPhysicalDeviceProperties, apiVersion),
    FIELD(VkPhysicalDeviceProperties, driverVersion),
    FIELD(VkPhysicalDeviceProperties, vendorID),
    FIELD(VkPhysicalDeviceProperties, deviceID),
    FIELD(VkPhysicalDeviceProperties, deviceType),
    FIELD(VkPhysicalDeviceProperties, deviceName),
    FIELD(VkPhysicalDeviceProperties, pipelineCacheUUID),
    FIELD(VkPhysicalDeviceProperties, limits),
    FIELD(VkPhysicalDeviceProperties, sparseProperties),

    FIELD(VkPhysicalDeviceProperties2, sType),
    FIELD(VkPhysicalDeviceProperties2, pNext),
    FIELD(VkPhysicalDeviceProperties2, properties),

    FIELD(VkConformanceVersion, major),
    FIELD(VkConformanceVersion, minor),
    FIELD(VkConformanceVersion, subminor),
    FIELD(VkConformanceVersion, patch),

    FIELD(VkPhysicalDeviceDriverProperties, sType),
    FIELD(VkPhysicalDeviceDriverProperties, pNext),
    FIELD(VkPhysicalDeviceDriverProperties, driverID),
    FIELD(VkPhysicalDeviceDriverProperties, driverName),
    FIELD(VkPhysicalDeviceDriverProperties, driverInfo),
    FIELD(VkPhysicalDeviceDriverProperties, conformanceVersion),

    FIELD(VkPhysicalDeviceIDProperties, sType),
    FIELD(VkPhysicalDeviceIDProperties, pNext),
    FIELD(VkPhysicalDeviceIDProperties, deviceUUID),
    FIELD(VkPhysicalDeviceIDProperties, driverUUID),
    FIELD(VkPhysicalDeviceIDProperties, deviceLUID),
    FIELD(VkPhysicalDeviceIDProperties, deviceNodeMask),
    FIELD(VkPhysicalDeviceIDProperties, deviceLUIDValid),

    FIELD(VkPhysicalDeviceFeatures2, sType),
    FIELD(VkPhysicalDeviceFeatures2, pNext),
    FIELD(VkPhysicalDeviceFeatures2, features),

    FIELD(VkPhysicalDeviceVulkan12Features, sType),
    FIELD(VkPhysicalDeviceVulkan12Features, pNext),
    FIELD(VkPhysicalDeviceVulkan12Features, samplerMirrorClampToEdge),
    FIELD(VkPhysicalDeviceVulkan12Features, drawIndirectCount),
    FIELD(VkPhysicalDeviceVulkan12Features, storageBuffer8BitAccess),
    FIELD(VkPhysicalDeviceVulkan12Features, uniformAndStorageBuffer8BitAccess),
    FIELD(VkPhysicalDeviceVulkan12Features, storagePushConstant8),
    FIELD(VkPhysicalDeviceVulkan12Features, shaderBufferInt64Atomics),
    FIELD(VkPhysicalDeviceVulkan12Features, shaderSharedInt64Atomics),
    FIELD(VkPhysicalDeviceVulkan12Features, shaderFloat16),
    FIELD(VkPhysicalDeviceVulkan12Features, shaderInt8),
    FIELD(VkPhysicalDeviceVulkan12Features, descriptorIndexing),
    FIELD(VkPhysicalDeviceVulkan12Features, shaderInputAttachmentArrayDynamicIndexing),
    FIELD(VkPhysicalDeviceVulkan12Features, shaderUniformTexelBufferArrayDynamicIndexing),
    FIELD(VkPhysicalDeviceVulkan12Features, shaderStorageTexelBufferArrayDynamicIndexing),
    FIELD(VkPhysicalDeviceVulkan12Features, shaderUniformBufferArrayNonUniformIndexing),
    FIELD(VkPhysicalDeviceVulkan12Features, shaderSampledImageArrayNonUniformIndexing),
    FIELD(VkPhysicalDeviceVulkan12Features, shaderStorageBufferArrayNonUniformIndexing),
    FIELD(VkPhysicalDeviceVulkan12Features, shaderStorageImageArrayNonUniformIndexing),
    FIELD(VkPhysicalDeviceVulkan12Features, shaderInputAttachmentArrayNonUniformIndexing),
    FIELD(VkPhysicalDeviceVulkan12Features, shaderUniformTexelBufferArrayNonUniformIndexing),
    FIELD(VkPhysicalDeviceVulkan12Features, shaderStorageTexelBufferArrayNonUniformIndexing),
    FIELD(VkPhysicalDeviceVulkan12Features, descriptorBindingUniformBufferUpdateAfterBind),
    FIELD(VkPhysicalDeviceVulkan12Features, descriptorBindingSampledImageUpdateAfterBind),
    FIELD(VkPhysicalDeviceVulkan12Features, descriptorBindingStorageImageUpdateAfterBind),
    FIELD(VkPhysicalDeviceVulkan12Features, descriptorBindingStorageBufferUpdateAfterBind),
    FIELD(VkPhysicalDeviceVulkan12Features, descriptorBindingUniformTexelBufferUpdateAfterBind),
    FIELD(VkPhysicalDeviceVulkan12Features, descriptorBindingStorageTexelBufferUpdateAfterBind),
    FIELD(VkPhysicalDeviceVulkan12Features, descriptorBindingUpdateUnusedWhilePending),
    FIELD(VkPhysicalDeviceVulkan12Features, descriptorBindingPartiallyBound),
    FIELD(VkPhysicalDeviceVulkan12Features, descriptorBindingVariableDescriptorCount),
    FIELD(VkPhysicalDeviceVulkan12Features, runtimeDescriptorArray),
    FIELD(VkPhysicalDeviceVulkan12Features, samplerFilterMinmax),
    FIELD(VkPhysicalDeviceVulkan12Features, scalarBlockLayout),
    FIELD(VkPhysicalDeviceVulkan12Features, imagelessFramebuffer),
    FIELD(VkPhysicalDeviceVulkan12Features, uniformBufferStandardLayout),
    FIELD(VkPhysicalDeviceVulkan12Features, shaderSubgroupExtendedTypes),
    FIELD(VkPhysicalDeviceVulkan12Features, separateDepthStencilLayouts),
    FIELD(VkPhysicalDeviceVulkan12Features, hostQueryReset),
    FIELD(VkPhysicalDeviceVulkan12Features, timelineSemaphore),
    FIELD(VkPhysicalDeviceVulkan12Features, bufferDeviceAddress),
    FIELD(VkPhysicalDeviceVulkan12Features, bufferDeviceAddressCaptureReplay),
    FIELD(VkPhysicalDeviceVulkan12Features, bufferDeviceAddressMultiDevice),
    FIELD(VkPhysicalDeviceVulkan12Features, vulkanMemoryModel),
    FIELD(VkPhysicalDeviceVulkan12Features, vulkanMemoryModelDeviceScope),
    FIELD(VkPhysicalDeviceVulkan12Features, vulkanMemoryModelAvailabilityVisibilityChains),
    FIELD(VkPhysicalDeviceVulkan12Features, shaderOutputViewportIndex),
    FIELD(VkPhysicalDeviceVulkan12Features, shaderOutputLayer),
    FIELD(VkPhysicalDeviceVulkan12Features, subgroupBroadcastDynamicId),

    FIELD(VkPhysicalDeviceSamplerYcbcrConversionFeatures, sType),
    FIELD(VkPhysicalDeviceSamplerYcbcrConversionFeatures, pNext),
    FIELD(VkPhysicalDeviceSamplerYcbcrConversionFeatures, samplerYcbcrConversion),

    FIELD(VkQueueFamilyProperties, queueFlags),
    FIELD(VkQueueFamilyProperties, queueCount),
    FIELD(VkQueueFamilyProperties, timestampValidBits),
    FIELD(VkQueueFamilyProperties, minImageTransferGranularity),

    FIELD(VkMemoryType, propertyFlags),
    FIELD(VkMemoryType, heapIndex),

    FIELD(VkMemoryHeap, size),
    FIELD(VkMemoryHeap, flags),

    FIELD(VkPhysicalDeviceMemoryProperties, memoryTypeCount),
    FIELD(VkPhysicalDeviceMemoryProperties, memoryTypes),
    FIELD(VkPhysicalDeviceMemoryProperties, memoryHeapCount),
    FIELD(VkPhysicalDeviceMemoryProperties, memoryHeaps),

    FIELD(VkFormatProperties, linearTilingFeatures),
    FIELD(VkFormatProperties, optimalTilingFeatures),
    FIELD(VkFormatProperties, bufferFeatures),

    FIELD(VkFormatProperties2, sType),
    FIELD(VkFormatProperties2, pNext),
    FIELD(VkFormatProperties2, formatProperties),

    FIELD(VkDrmFormatModifierPropertiesEXT, drmFormatModifier),
    FIELD(VkDrmFormatModifierPropertiesEXT, drmFormatModifierPlaneCount),
    FIELD(VkDrmFormatModifierPropertiesEXT, drmFormatModifierTilingFeatures),

    FIELD(VkDrmFormatModifierPropertiesListEXT, sType),
    FIELD(VkDrmFormatModifierPropertiesListEXT, pNext),
    FIELD(VkDrmFormatModifierPropertiesListEXT, drmFormatModifierCount),
    FIELD(VkDrmFormatModifierPropertiesListEXT, pDrmFormatModifierProperties),

    FIELD(VkPhysicalDeviceImageFormatInfo2, sType),
    FIELD(VkPhysicalDeviceImageFormatInfo2, pNext),
    FIELD(VkPhysicalDeviceImageFormatInfo2, format),
    FIELD(VkPhysicalDeviceImageFormatInfo2, type),
    FIELD(VkPhysicalDeviceImageFormatInfo2, tiling),
    FIELD(VkPhysicalDeviceImageFormatInfo2, usage),
    FIELD(VkPhysicalDeviceImageFormatInfo2, flags),

    FIELD(VkImageFormatProperties, maxExtent),
    FIELD(VkImageFormatProperties, maxMipLevels),
    FIELD(VkImageFormatProperties, maxArrayLayers),
    FIELD(VkImageFormatProperties, sampleCounts),
    FIELD(VkImageFormatProperties, maxResourceSize),

    FIELD(VkImageFormatProperties2, sType),
    FIELD(VkImageFormatProperties2, pNext),
    FIELD(VkImageFormatProperties2, imageFormatProperties),

    FIELD(VkDeviceQueueCreateInfo, sType),
    FIELD(VkDeviceQueueCreateInfo, pNext),
    FIELD(VkDeviceQueueCreateInfo, flags),
    FIELD(VkDeviceQueueCreateInfo, queueFamilyIndex),
    FIELD(VkDeviceQueueCreateInfo, queueCount),
    FIELD(VkDeviceQueueCreateInfo, pQueuePriorities),

    FIELD(VkDeviceCreateInfo, sType),
    FIELD(VkDeviceCreateInfo, pNext),
    FIELD(VkDeviceCreateInfo, flags),
    FIELD(VkDeviceCreateInfo, queueCreateInfoCount),
    FIELD(VkDeviceCreateInfo, pQueueCreateInfos),
    FIELD(VkDeviceCreateInfo, enabledLayerCount),
    FIELD(VkDeviceCreateInfo, ppEnabledLayerNames),
    FIELD(VkDeviceCreateInfo, enabledExtensionCount),
    FIELD(VkDeviceCreateInfo, ppEnabledExtensionNames),
    FIELD(VkDeviceCreateInfo, pEnabledFeatures),

    FIELD(VkCommandPoolCreateInfo, sType),
    FIELD(VkCommandPoolCreateInfo, pNext),
    FIELD(VkCommandPoolCreateInfo, flags),
    FIELD(VkCommandPoolCreateInfo, queueFamilyIndex),

    FIELD(VkCommandBufferAllocateInfo, sType),
    FIELD(VkCommandBufferAllocateInfo, pNext),
    FIELD(VkCommandBufferAllocateInfo, commandPool),
    FIELD(VkCommandBufferAllocateInfo, level),
    FIELD(VkCommandBufferAllocateInfo, commandBufferCount),

    FIELD(VkCommandBufferBeginInfo, sType),
    FIELD(VkCommandBufferBeginInfo, pNext),
    FIELD(VkCommandBufferBeginInfo, flags),
    FIELD(VkCommandBufferBeginInfo, pInheritanceInfo),

    FIELD(VkMemoryBarrier, sType),
    FIELD(VkMemoryBarrier, pNext),
    FIELD(VkMemoryBarrier, srcAccessMask),
    FIELD(VkMemoryBarrier, dstAccessMask),

    FIELD(VkViewport, x),
    FIELD(VkViewport, y),
    FIELD(VkViewport, width),
    FIELD(VkViewport, height),
    FIELD(VkViewport, minDepth),
    FIELD(VkViewport, maxDepth),
};

typedef struct {
    const char *name;
    int64_t value;
} AbiConstant;

static const AbiConstant kConstants[] = {
    { "VK_API_VERSION_1_2", VK_API_VERSION_1_2 },
    { "VK_TRUE", VK_TRUE },
    { "VK_SUCCESS", VK_SUCCESS },
    { "VK_INCOMPLETE", VK_INCOMPLETE },
    { "VK_ERROR_INCOMPATIBLE_DRIVER", VK_ERROR_INCOMPATIBLE_DRIVER },
    { "VK_ERROR_FORMAT_NOT_SUPPORTED", VK_ERROR_FORMAT_NOT_SUPPORTED },
    { "VK_STRUCTURE_TYPE_APPLICATION_INFO", VK_STRUCTURE_TYPE_APPLICATION_INFO },
    { "VK_STRUCTURE_TYPE_INSTANCE_CREATE_INFO", VK_STRUCTURE_TYPE_INSTANCE_CREATE_INFO },
    { "VK_STRUCTURE_TYPE_DEVICE_QUEUE_CREATE_INFO", VK_STRUCTURE_TYPE_DEVICE_QUEUE_CREATE_INFO },
    { "VK_STRUCTURE_TYPE_DEVICE_CREATE_INFO", VK_STRUCTURE_TYPE_DEVICE_CREATE_INFO },
    { "VK_STRUCTURE_TYPE_COMMAND_POOL_CREATE_INFO", VK_STRUCTURE_TYPE_COMMAND_POOL_CREATE_INFO },
    { "VK_STRUCTURE_TYPE_COMMAND_BUFFER_ALLOCATE_INFO", VK_STRUCTURE_TYPE_COMMAND_BUFFER_ALLOCATE_INFO },
    { "VK_STRUCTURE_TYPE_COMMAND_BUFFER_BEGIN_INFO", VK_STRUCTURE_TYPE_COMMAND_BUFFER_BEGIN_INFO },
    { "VK_STRUCTURE_TYPE_MEMORY_BARRIER", VK_STRUCTURE_TYPE_MEMORY_BARRIER },
    { "VK_STRUCTURE_TYPE_PHYSICAL_DEVICE_VULKAN_1_2_FEATURES", VK_STRUCTURE_TYPE_PHYSICAL_DEVICE_VULKAN_1_2_FEATURES },
    { "VK_STRUCTURE_TYPE_PHYSICAL_DEVICE_FEATURES_2", VK_STRUCTURE_TYPE_PHYSICAL_DEVICE_FEATURES_2 },
    { "VK_STRUCTURE_TYPE_PHYSICAL_DEVICE_PROPERTIES_2", VK_STRUCTURE_TYPE_PHYSICAL_DEVICE_PROPERTIES_2 },
    { "VK_STRUCTURE_TYPE_FORMAT_PROPERTIES_2", VK_STRUCTURE_TYPE_FORMAT_PROPERTIES_2 },
    { "VK_STRUCTURE_TYPE_IMAGE_FORMAT_PROPERTIES_2", VK_STRUCTURE_TYPE_IMAGE_FORMAT_PROPERTIES_2 },
    { "VK_STRUCTURE_TYPE_PHYSICAL_DEVICE_IMAGE_FORMAT_INFO_2", VK_STRUCTURE_TYPE_PHYSICAL_DEVICE_IMAGE_FORMAT_INFO_2 },
    { "VK_STRUCTURE_TYPE_PHYSICAL_DEVICE_ID_PROPERTIES", VK_STRUCTURE_TYPE_PHYSICAL_DEVICE_ID_PROPERTIES },
    { "VK_STRUCTURE_TYPE_DEBUG_UTILS_MESSENGER_CREATE_INFO_EXT", VK_STRUCTURE_TYPE_DEBUG_UTILS_MESSENGER_CREATE_INFO_EXT },
    { "VK_STRUCTURE_TYPE_PHYSICAL_DEVICE_SAMPLER_YCBCR_CONVERSION_FEATURES", VK_STRUCTURE_TYPE_PHYSICAL_DEVICE_SAMPLER_YCBCR_CONVERSION_FEATURES },
    { "VK_STRUCTURE_TYPE_DRM_FORMAT_MODIFIER_PROPERTIES_LIST_EXT", VK_STRUCTURE_TYPE_DRM_FORMAT_MODIFIER_PROPERTIES_LIST_EXT },
    { "VK_STRUCTURE_TYPE_PHYSICAL_DEVICE_DRIVER_PROPERTIES", VK_STRUCTURE_TYPE_PHYSICAL_DEVICE_DRIVER_PROPERTIES },
    { "VK_FORMAT_R8G8_UNORM", VK_FORMAT_R8G8_UNORM },
    { "VK_FORMAT_R16G16B16A16_SFLOAT", VK_FORMAT_R16G16B16A16_SFLOAT },
    { "VK_FORMAT_FEATURE_SAMPLED_IMAGE_BIT", VK_FORMAT_FEATURE_SAMPLED_IMAGE_BIT },
    { "VK_QUEUE_GRAPHICS_BIT", VK_QUEUE_GRAPHICS_BIT },
    { "VK_IMAGE_TYPE_2D", VK_IMAGE_TYPE_2D },
    { "VK_IMAGE_TILING_OPTIMAL", VK_IMAGE_TILING_OPTIMAL },
    { "VK_IMAGE_USAGE_SAMPLED_BIT", VK_IMAGE_USAGE_SAMPLED_BIT },
    { "VK_COMMAND_BUFFER_LEVEL_PRIMARY", VK_COMMAND_BUFFER_LEVEL_PRIMARY },
    { "VK_COMMAND_BUFFER_USAGE_ONE_TIME_SUBMIT_BIT", VK_COMMAND_BUFFER_USAGE_ONE_TIME_SUBMIT_BIT },
    { "VK_PIPELINE_STAGE_FRAGMENT_SHADER_BIT", VK_PIPELINE_STAGE_FRAGMENT_SHADER_BIT },
    { "VK_PIPELINE_STAGE_TRANSFER_BIT", VK_PIPELINE_STAGE_TRANSFER_BIT },
    { "VK_ACCESS_SHADER_READ_BIT", VK_ACCESS_SHADER_READ_BIT },
    { "VK_ACCESS_TRANSFER_WRITE_BIT", VK_ACCESS_TRANSFER_WRITE_BIT },
    { "VK_DEBUG_UTILS_MESSAGE_SEVERITY_WARNING_BIT_EXT", VK_DEBUG_UTILS_MESSAGE_SEVERITY_WARNING_BIT_EXT },
    { "VK_DEBUG_UTILS_MESSAGE_SEVERITY_ERROR_BIT_EXT", VK_DEBUG_UTILS_MESSAGE_SEVERITY_ERROR_BIT_EXT },
    { "VK_DEBUG_UTILS_MESSAGE_TYPE_GENERAL_BIT_EXT", VK_DEBUG_UTILS_MESSAGE_TYPE_GENERAL_BIT_EXT },
    { "VK_DEBUG_UTILS_MESSAGE_TYPE_VALIDATION_BIT_EXT", VK_DEBUG_UTILS_MESSAGE_TYPE_VALIDATION_BIT_EXT },
    { "VK_DEBUG_UTILS_MESSAGE_TYPE_PERFORMANCE_BIT_EXT", VK_DEBUG_UTILS_MESSAGE_TYPE_PERFORMANCE_BIT_EXT },
};

size_t abi_layout_count(void) { return sizeof(kLayouts) / sizeof(kLayouts[0]); }
const AbiStructLayout *abi_layout_entries(void) { return kLayouts; }
size_t abi_offset_count(void) { return sizeof(kOffsets) / sizeof(kOffsets[0]); }
const AbiFieldOffset *abi_offset_entries(void) { return kOffsets; }
size_t abi_constant_count(void) { return sizeof(kConstants) / sizeof(kConstants[0]); }
const AbiConstant *abi_constant_entries(void) { return kConstants; }
