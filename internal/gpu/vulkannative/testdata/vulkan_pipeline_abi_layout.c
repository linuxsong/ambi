#include <stddef.h>
#include <stdint.h>
#include <vulkan/vulkan.h>

typedef struct {
    const char *name;
    size_t size;
    size_t align;
} PipeAbiStructLayout;

typedef struct {
    const char *struct_name;
    const char *field_name;
    size_t offset;
} PipeAbiFieldOffset;

typedef struct {
    const char *name;
    int64_t value;
} PipeAbiConstant;

#define LAYOUT(T) { #T, sizeof(T), _Alignof(T) }
#define FIELD(T, F) { #T, #F, offsetof(T, F) }

static const PipeAbiStructLayout kLayouts[] = {
    LAYOUT(VkShaderModuleCreateInfo),
    LAYOUT(VkDescriptorSetLayoutBinding),
    LAYOUT(VkDescriptorSetLayoutCreateInfo),
    LAYOUT(VkPipelineLayoutCreateInfo),
    LAYOUT(VkAttachmentDescription),
    LAYOUT(VkAttachmentReference),
    LAYOUT(VkSubpassDescription),
    LAYOUT(VkSubpassDependency),
    LAYOUT(VkRenderPassCreateInfo),
    LAYOUT(VkPipelineShaderStageCreateInfo),
    LAYOUT(VkVertexInputBindingDescription),
    LAYOUT(VkVertexInputAttributeDescription),
    LAYOUT(VkPipelineVertexInputStateCreateInfo),
    LAYOUT(VkPipelineInputAssemblyStateCreateInfo),
    LAYOUT(VkPipelineViewportStateCreateInfo),
    LAYOUT(VkPipelineRasterizationStateCreateInfo),
    LAYOUT(VkPipelineMultisampleStateCreateInfo),
    LAYOUT(VkPipelineColorBlendAttachmentState),
    LAYOUT(VkPipelineColorBlendStateCreateInfo),
    LAYOUT(VkPipelineDynamicStateCreateInfo),
    LAYOUT(VkGraphicsPipelineCreateInfo),
};

static const PipeAbiFieldOffset kOffsets[] = {
    FIELD(VkShaderModuleCreateInfo, sType),
    FIELD(VkShaderModuleCreateInfo, pNext),
    FIELD(VkShaderModuleCreateInfo, flags),
    FIELD(VkShaderModuleCreateInfo, codeSize),
    FIELD(VkShaderModuleCreateInfo, pCode),

    FIELD(VkDescriptorSetLayoutBinding, binding),
    FIELD(VkDescriptorSetLayoutBinding, descriptorType),
    FIELD(VkDescriptorSetLayoutBinding, descriptorCount),
    FIELD(VkDescriptorSetLayoutBinding, stageFlags),
    FIELD(VkDescriptorSetLayoutBinding, pImmutableSamplers),

    FIELD(VkDescriptorSetLayoutCreateInfo, sType),
    FIELD(VkDescriptorSetLayoutCreateInfo, pNext),
    FIELD(VkDescriptorSetLayoutCreateInfo, flags),
    FIELD(VkDescriptorSetLayoutCreateInfo, bindingCount),
    FIELD(VkDescriptorSetLayoutCreateInfo, pBindings),

    FIELD(VkPipelineLayoutCreateInfo, sType),
    FIELD(VkPipelineLayoutCreateInfo, pNext),
    FIELD(VkPipelineLayoutCreateInfo, flags),
    FIELD(VkPipelineLayoutCreateInfo, setLayoutCount),
    FIELD(VkPipelineLayoutCreateInfo, pSetLayouts),
    FIELD(VkPipelineLayoutCreateInfo, pushConstantRangeCount),
    FIELD(VkPipelineLayoutCreateInfo, pPushConstantRanges),

    FIELD(VkAttachmentDescription, flags),
    FIELD(VkAttachmentDescription, format),
    FIELD(VkAttachmentDescription, samples),
    FIELD(VkAttachmentDescription, loadOp),
    FIELD(VkAttachmentDescription, storeOp),
    FIELD(VkAttachmentDescription, stencilLoadOp),
    FIELD(VkAttachmentDescription, stencilStoreOp),
    FIELD(VkAttachmentDescription, initialLayout),
    FIELD(VkAttachmentDescription, finalLayout),

    FIELD(VkAttachmentReference, attachment),
    FIELD(VkAttachmentReference, layout),

    FIELD(VkSubpassDescription, flags),
    FIELD(VkSubpassDescription, pipelineBindPoint),
    FIELD(VkSubpassDescription, inputAttachmentCount),
    FIELD(VkSubpassDescription, pInputAttachments),
    FIELD(VkSubpassDescription, colorAttachmentCount),
    FIELD(VkSubpassDescription, pColorAttachments),
    FIELD(VkSubpassDescription, pResolveAttachments),
    FIELD(VkSubpassDescription, pDepthStencilAttachment),
    FIELD(VkSubpassDescription, preserveAttachmentCount),
    FIELD(VkSubpassDescription, pPreserveAttachments),

    FIELD(VkSubpassDependency, srcSubpass),
    FIELD(VkSubpassDependency, dstSubpass),
    FIELD(VkSubpassDependency, srcStageMask),
    FIELD(VkSubpassDependency, dstStageMask),
    FIELD(VkSubpassDependency, srcAccessMask),
    FIELD(VkSubpassDependency, dstAccessMask),
    FIELD(VkSubpassDependency, dependencyFlags),

    FIELD(VkRenderPassCreateInfo, sType),
    FIELD(VkRenderPassCreateInfo, pNext),
    FIELD(VkRenderPassCreateInfo, flags),
    FIELD(VkRenderPassCreateInfo, attachmentCount),
    FIELD(VkRenderPassCreateInfo, pAttachments),
    FIELD(VkRenderPassCreateInfo, subpassCount),
    FIELD(VkRenderPassCreateInfo, pSubpasses),
    FIELD(VkRenderPassCreateInfo, dependencyCount),
    FIELD(VkRenderPassCreateInfo, pDependencies),

    FIELD(VkPipelineShaderStageCreateInfo, sType),
    FIELD(VkPipelineShaderStageCreateInfo, pNext),
    FIELD(VkPipelineShaderStageCreateInfo, flags),
    FIELD(VkPipelineShaderStageCreateInfo, stage),
    FIELD(VkPipelineShaderStageCreateInfo, module),
    FIELD(VkPipelineShaderStageCreateInfo, pName),
    FIELD(VkPipelineShaderStageCreateInfo, pSpecializationInfo),

    FIELD(VkVertexInputBindingDescription, binding),
    FIELD(VkVertexInputBindingDescription, stride),
    FIELD(VkVertexInputBindingDescription, inputRate),

    FIELD(VkVertexInputAttributeDescription, location),
    FIELD(VkVertexInputAttributeDescription, binding),
    FIELD(VkVertexInputAttributeDescription, format),
    FIELD(VkVertexInputAttributeDescription, offset),

    FIELD(VkPipelineVertexInputStateCreateInfo, sType),
    FIELD(VkPipelineVertexInputStateCreateInfo, pNext),
    FIELD(VkPipelineVertexInputStateCreateInfo, flags),
    FIELD(VkPipelineVertexInputStateCreateInfo, vertexBindingDescriptionCount),
    FIELD(VkPipelineVertexInputStateCreateInfo, pVertexBindingDescriptions),
    FIELD(VkPipelineVertexInputStateCreateInfo, vertexAttributeDescriptionCount),
    FIELD(VkPipelineVertexInputStateCreateInfo, pVertexAttributeDescriptions),

    FIELD(VkPipelineInputAssemblyStateCreateInfo, sType),
    FIELD(VkPipelineInputAssemblyStateCreateInfo, pNext),
    FIELD(VkPipelineInputAssemblyStateCreateInfo, flags),
    FIELD(VkPipelineInputAssemblyStateCreateInfo, topology),
    FIELD(VkPipelineInputAssemblyStateCreateInfo, primitiveRestartEnable),

    FIELD(VkPipelineViewportStateCreateInfo, sType),
    FIELD(VkPipelineViewportStateCreateInfo, pNext),
    FIELD(VkPipelineViewportStateCreateInfo, flags),
    FIELD(VkPipelineViewportStateCreateInfo, viewportCount),
    FIELD(VkPipelineViewportStateCreateInfo, pViewports),
    FIELD(VkPipelineViewportStateCreateInfo, scissorCount),
    FIELD(VkPipelineViewportStateCreateInfo, pScissors),

    FIELD(VkPipelineRasterizationStateCreateInfo, sType),
    FIELD(VkPipelineRasterizationStateCreateInfo, pNext),
    FIELD(VkPipelineRasterizationStateCreateInfo, flags),
    FIELD(VkPipelineRasterizationStateCreateInfo, depthClampEnable),
    FIELD(VkPipelineRasterizationStateCreateInfo, rasterizerDiscardEnable),
    FIELD(VkPipelineRasterizationStateCreateInfo, polygonMode),
    FIELD(VkPipelineRasterizationStateCreateInfo, cullMode),
    FIELD(VkPipelineRasterizationStateCreateInfo, frontFace),
    FIELD(VkPipelineRasterizationStateCreateInfo, depthBiasEnable),
    FIELD(VkPipelineRasterizationStateCreateInfo, depthBiasConstantFactor),
    FIELD(VkPipelineRasterizationStateCreateInfo, depthBiasClamp),
    FIELD(VkPipelineRasterizationStateCreateInfo, depthBiasSlopeFactor),
    FIELD(VkPipelineRasterizationStateCreateInfo, lineWidth),

    FIELD(VkPipelineMultisampleStateCreateInfo, sType),
    FIELD(VkPipelineMultisampleStateCreateInfo, pNext),
    FIELD(VkPipelineMultisampleStateCreateInfo, flags),
    FIELD(VkPipelineMultisampleStateCreateInfo, rasterizationSamples),
    FIELD(VkPipelineMultisampleStateCreateInfo, sampleShadingEnable),
    FIELD(VkPipelineMultisampleStateCreateInfo, minSampleShading),
    FIELD(VkPipelineMultisampleStateCreateInfo, pSampleMask),
    FIELD(VkPipelineMultisampleStateCreateInfo, alphaToCoverageEnable),
    FIELD(VkPipelineMultisampleStateCreateInfo, alphaToOneEnable),

    FIELD(VkPipelineColorBlendAttachmentState, blendEnable),
    FIELD(VkPipelineColorBlendAttachmentState, srcColorBlendFactor),
    FIELD(VkPipelineColorBlendAttachmentState, dstColorBlendFactor),
    FIELD(VkPipelineColorBlendAttachmentState, colorBlendOp),
    FIELD(VkPipelineColorBlendAttachmentState, srcAlphaBlendFactor),
    FIELD(VkPipelineColorBlendAttachmentState, dstAlphaBlendFactor),
    FIELD(VkPipelineColorBlendAttachmentState, alphaBlendOp),
    FIELD(VkPipelineColorBlendAttachmentState, colorWriteMask),

    FIELD(VkPipelineColorBlendStateCreateInfo, sType),
    FIELD(VkPipelineColorBlendStateCreateInfo, pNext),
    FIELD(VkPipelineColorBlendStateCreateInfo, flags),
    FIELD(VkPipelineColorBlendStateCreateInfo, logicOpEnable),
    FIELD(VkPipelineColorBlendStateCreateInfo, logicOp),
    FIELD(VkPipelineColorBlendStateCreateInfo, attachmentCount),
    FIELD(VkPipelineColorBlendStateCreateInfo, pAttachments),
    FIELD(VkPipelineColorBlendStateCreateInfo, blendConstants),

    FIELD(VkPipelineDynamicStateCreateInfo, sType),
    FIELD(VkPipelineDynamicStateCreateInfo, pNext),
    FIELD(VkPipelineDynamicStateCreateInfo, flags),
    FIELD(VkPipelineDynamicStateCreateInfo, dynamicStateCount),
    FIELD(VkPipelineDynamicStateCreateInfo, pDynamicStates),

    FIELD(VkGraphicsPipelineCreateInfo, sType),
    FIELD(VkGraphicsPipelineCreateInfo, pNext),
    FIELD(VkGraphicsPipelineCreateInfo, flags),
    FIELD(VkGraphicsPipelineCreateInfo, stageCount),
    FIELD(VkGraphicsPipelineCreateInfo, pStages),
    FIELD(VkGraphicsPipelineCreateInfo, pVertexInputState),
    FIELD(VkGraphicsPipelineCreateInfo, pInputAssemblyState),
    FIELD(VkGraphicsPipelineCreateInfo, pTessellationState),
    FIELD(VkGraphicsPipelineCreateInfo, pViewportState),
    FIELD(VkGraphicsPipelineCreateInfo, pRasterizationState),
    FIELD(VkGraphicsPipelineCreateInfo, pMultisampleState),
    FIELD(VkGraphicsPipelineCreateInfo, pDepthStencilState),
    FIELD(VkGraphicsPipelineCreateInfo, pColorBlendState),
    FIELD(VkGraphicsPipelineCreateInfo, pDynamicState),
    FIELD(VkGraphicsPipelineCreateInfo, layout),
    FIELD(VkGraphicsPipelineCreateInfo, renderPass),
    FIELD(VkGraphicsPipelineCreateInfo, subpass),
    FIELD(VkGraphicsPipelineCreateInfo, basePipelineHandle),
    FIELD(VkGraphicsPipelineCreateInfo, basePipelineIndex),
};

static const PipeAbiConstant kConstants[] = {
    { "VK_STRUCTURE_TYPE_SHADER_MODULE_CREATE_INFO", VK_STRUCTURE_TYPE_SHADER_MODULE_CREATE_INFO },
    { "VK_STRUCTURE_TYPE_PIPELINE_SHADER_STAGE_CREATE_INFO", VK_STRUCTURE_TYPE_PIPELINE_SHADER_STAGE_CREATE_INFO },
    { "VK_STRUCTURE_TYPE_PIPELINE_VERTEX_INPUT_STATE_CREATE_INFO", VK_STRUCTURE_TYPE_PIPELINE_VERTEX_INPUT_STATE_CREATE_INFO },
    { "VK_STRUCTURE_TYPE_PIPELINE_INPUT_ASSEMBLY_STATE_CREATE_INFO", VK_STRUCTURE_TYPE_PIPELINE_INPUT_ASSEMBLY_STATE_CREATE_INFO },
    { "VK_STRUCTURE_TYPE_PIPELINE_VIEWPORT_STATE_CREATE_INFO", VK_STRUCTURE_TYPE_PIPELINE_VIEWPORT_STATE_CREATE_INFO },
    { "VK_STRUCTURE_TYPE_PIPELINE_RASTERIZATION_STATE_CREATE_INFO", VK_STRUCTURE_TYPE_PIPELINE_RASTERIZATION_STATE_CREATE_INFO },
    { "VK_STRUCTURE_TYPE_PIPELINE_MULTISAMPLE_STATE_CREATE_INFO", VK_STRUCTURE_TYPE_PIPELINE_MULTISAMPLE_STATE_CREATE_INFO },
    { "VK_STRUCTURE_TYPE_PIPELINE_COLOR_BLEND_STATE_CREATE_INFO", VK_STRUCTURE_TYPE_PIPELINE_COLOR_BLEND_STATE_CREATE_INFO },
    { "VK_STRUCTURE_TYPE_PIPELINE_DYNAMIC_STATE_CREATE_INFO", VK_STRUCTURE_TYPE_PIPELINE_DYNAMIC_STATE_CREATE_INFO },
    { "VK_STRUCTURE_TYPE_GRAPHICS_PIPELINE_CREATE_INFO", VK_STRUCTURE_TYPE_GRAPHICS_PIPELINE_CREATE_INFO },
    { "VK_STRUCTURE_TYPE_PIPELINE_LAYOUT_CREATE_INFO", VK_STRUCTURE_TYPE_PIPELINE_LAYOUT_CREATE_INFO },
    { "VK_STRUCTURE_TYPE_DESCRIPTOR_SET_LAYOUT_CREATE_INFO", VK_STRUCTURE_TYPE_DESCRIPTOR_SET_LAYOUT_CREATE_INFO },
    { "VK_STRUCTURE_TYPE_RENDER_PASS_CREATE_INFO", VK_STRUCTURE_TYPE_RENDER_PASS_CREATE_INFO },
    { "VK_FORMAT_R8_UNORM", VK_FORMAT_R8_UNORM },
    { "VK_FORMAT_B8G8R8A8_UNORM", VK_FORMAT_B8G8R8A8_UNORM },
    { "VK_FORMAT_R32G32B32A32_SFLOAT", VK_FORMAT_R32G32B32A32_SFLOAT },
    { "VK_IMAGE_LAYOUT_UNDEFINED", VK_IMAGE_LAYOUT_UNDEFINED },
    { "VK_IMAGE_LAYOUT_COLOR_ATTACHMENT_OPTIMAL", VK_IMAGE_LAYOUT_COLOR_ATTACHMENT_OPTIMAL },
    { "VK_IMAGE_LAYOUT_SHADER_READ_ONLY_OPTIMAL", VK_IMAGE_LAYOUT_SHADER_READ_ONLY_OPTIMAL },
    { "VK_ATTACHMENT_LOAD_OP_CLEAR", VK_ATTACHMENT_LOAD_OP_CLEAR },
    { "VK_ATTACHMENT_STORE_OP_STORE", VK_ATTACHMENT_STORE_OP_STORE },
    { "VK_ATTACHMENT_LOAD_OP_DONT_CARE", VK_ATTACHMENT_LOAD_OP_DONT_CARE },
    { "VK_ATTACHMENT_STORE_OP_DONT_CARE", VK_ATTACHMENT_STORE_OP_DONT_CARE },
    { "VK_SAMPLE_COUNT_1_BIT", VK_SAMPLE_COUNT_1_BIT },
    { "VK_PIPELINE_BIND_POINT_GRAPHICS", VK_PIPELINE_BIND_POINT_GRAPHICS },
    { "VK_SUBPASS_EXTERNAL", (int64_t)(uint32_t)VK_SUBPASS_EXTERNAL },
    { "VK_PIPELINE_STAGE_COLOR_ATTACHMENT_OUTPUT_BIT", VK_PIPELINE_STAGE_COLOR_ATTACHMENT_OUTPUT_BIT },
    { "VK_ACCESS_COLOR_ATTACHMENT_READ_BIT", VK_ACCESS_COLOR_ATTACHMENT_READ_BIT },
    { "VK_ACCESS_COLOR_ATTACHMENT_WRITE_BIT", VK_ACCESS_COLOR_ATTACHMENT_WRITE_BIT },
    { "VK_ACCESS_TRANSFER_READ_BIT", VK_ACCESS_TRANSFER_READ_BIT },
    { "VK_DESCRIPTOR_TYPE_SAMPLER", VK_DESCRIPTOR_TYPE_SAMPLER },
    { "VK_DESCRIPTOR_TYPE_SAMPLED_IMAGE", VK_DESCRIPTOR_TYPE_SAMPLED_IMAGE },
    { "VK_DESCRIPTOR_TYPE_UNIFORM_BUFFER", VK_DESCRIPTOR_TYPE_UNIFORM_BUFFER },
    { "VK_SHADER_STAGE_VERTEX_BIT", VK_SHADER_STAGE_VERTEX_BIT },
    { "VK_SHADER_STAGE_FRAGMENT_BIT", VK_SHADER_STAGE_FRAGMENT_BIT },
    { "VK_VERTEX_INPUT_RATE_INSTANCE", VK_VERTEX_INPUT_RATE_INSTANCE },
    { "VK_PRIMITIVE_TOPOLOGY_TRIANGLE_LIST", VK_PRIMITIVE_TOPOLOGY_TRIANGLE_LIST },
    { "VK_POLYGON_MODE_FILL", VK_POLYGON_MODE_FILL },
    { "VK_CULL_MODE_NONE", VK_CULL_MODE_NONE },
    { "VK_FRONT_FACE_CLOCKWISE", VK_FRONT_FACE_CLOCKWISE },
    { "VK_BLEND_FACTOR_ONE", VK_BLEND_FACTOR_ONE },
    { "VK_BLEND_FACTOR_SRC_ALPHA", VK_BLEND_FACTOR_SRC_ALPHA },
    { "VK_BLEND_FACTOR_ONE_MINUS_SRC_ALPHA", VK_BLEND_FACTOR_ONE_MINUS_SRC_ALPHA },
    { "VK_BLEND_OP_ADD", VK_BLEND_OP_ADD },
    { "VK_COLOR_COMPONENT_ALL", VK_COLOR_COMPONENT_R_BIT | VK_COLOR_COMPONENT_G_BIT | VK_COLOR_COMPONENT_B_BIT | VK_COLOR_COMPONENT_A_BIT },
    { "VK_DYNAMIC_STATE_VIEWPORT", VK_DYNAMIC_STATE_VIEWPORT },
    { "VK_DYNAMIC_STATE_SCISSOR", VK_DYNAMIC_STATE_SCISSOR },
    { "VK_DRIVER_ID_MESA_LLVMPIPE", VK_DRIVER_ID_MESA_LLVMPIPE },
};

size_t pipe_abi_layout_count(void) { return sizeof(kLayouts) / sizeof(kLayouts[0]); }
const PipeAbiStructLayout *pipe_abi_layout_entries(void) { return kLayouts; }
size_t pipe_abi_offset_count(void) { return sizeof(kOffsets) / sizeof(kOffsets[0]); }
const PipeAbiFieldOffset *pipe_abi_offset_entries(void) { return kOffsets; }
size_t pipe_abi_constant_count(void) { return sizeof(kConstants) / sizeof(kConstants[0]); }
const PipeAbiConstant *pipe_abi_constant_entries(void) { return kConstants; }
