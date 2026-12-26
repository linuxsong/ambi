//go:build linux && !android && (amd64 || arm64)

package vulkannative

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"structs"
	"testing"
	"unsafe"

	"github.com/ebitengine/purego"
)

// Test-only Vulkan 1.2 pipeline ABI constants and struct mirrors used solely
// by Stage 0B verification so Stage 0A production files remain untouched.
const (
	vkStructureTypeShaderModuleCreateInfo                 uint32 = 16
	vkStructureTypePipelineShaderStageCreateInfo          uint32 = 18
	vkStructureTypePipelineVertexInputStateCreateInfo     uint32 = 19
	vkStructureTypePipelineInputAssemblyStateCreateInfo   uint32 = 20
	vkStructureTypePipelineViewportStateCreateInfo        uint32 = 22
	vkStructureTypePipelineRasterizationStateCreateInfo   uint32 = 23
	vkStructureTypePipelineMultisampleStateCreateInfo     uint32 = 24
	vkStructureTypePipelineColorBlendStateCreateInfo      uint32 = 26
	vkStructureTypePipelineDynamicStateCreateInfo         uint32 = 27
	vkStructureTypeGraphicsPipelineCreateInfo             uint32 = 28
	vkStructureTypePipelineLayoutCreateInfo               uint32 = 30
	vkStructureTypeDescriptorSetLayoutCreateInfo          uint32 = 32
	vkStructureTypeRenderPassCreateInfo                   uint32 = 38

	vkFormatR8Unorm           uint32 = 9
	vkFormatB8G8R8A8Unorm     uint32 = 44
	vkFormatR32G32B32A32Float uint32 = 109

	vkImageLayoutUndefined              uint32 = 0
	vkImageLayoutColorAttachmentOptimal uint32 = 2
	vkImageLayoutShaderReadOnlyOptimal  uint32 = 5

	vkAttachmentLoadOpClear     uint32 = 1
	vkAttachmentStoreOpStore    uint32 = 0
	vkAttachmentLoadOpDontCare  uint32 = 2
	vkAttachmentStoreOpDontCare uint32 = 1

	vkSampleCount1Bit              uint32 = 1
	vkPipelineBindPointGraphics    uint32 = 0
	vkSubpassExternal              uint32 = 0xffffffff
	vkPipelineStageColorAttachOut  uint32 = 0x00000400
	vkAccessColorAttachmentReadBit uint32 = 0x00000080
	vkAccessColorAttachmentWrite   uint32 = 0x00000100
	vkAccessTransferReadBit        uint32 = 0x00000800

	vkDescriptorTypeSampler       uint32 = 0
	vkDescriptorTypeSampledImage  uint32 = 2
	vkDescriptorTypeUniformBuffer uint32 = 6

	vkShaderStageVertexBit   uint32 = 0x00000001
	vkShaderStageFragmentBit uint32 = 0x00000010

	vkVertexInputRateInstance        uint32 = 1
	vkPrimitiveTopologyTriangleList  uint32 = 3
	vkPolygonModeFill                uint32 = 0
	vkCullModeNone                   uint32 = 0
	vkFrontFaceClockwise             uint32 = 1
	vkBlendFactorOne                 uint32 = 1
	vkBlendFactorSrcAlpha            uint32 = 6
	vkBlendFactorOneMinusSrcAlpha    uint32 = 7
	vkBlendOpAdd                     uint32 = 0
	vkColorComponentAll              uint32 = 0x0000000f
	vkDynamicStateViewport           uint32 = 0
	vkDynamicStateScissor            uint32 = 1
	vkDriverIDMesaLLVMpipe           uint32 = 13
)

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

// vkPipelineTestProcs resolves the 10 device-level functions needed exclusively
// by Stage 0B pipeline compilation tests.
type vkPipelineTestProcs struct {
	createShaderModule          uintptr
	destroyShaderModule         uintptr
	createDescriptorSetLayout   uintptr
	destroyDescriptorSetLayout  uintptr
	createPipelineLayout        uintptr
	destroyPipelineLayout       uintptr
	createRenderPass            uintptr
	destroyRenderPass           uintptr
	createGraphicsPipelines     uintptr
	destroyPipeline             uintptr
}

func loadPipelineTestProcs(getDeviceProcAddr, device uintptr, s *vkABIScratch) (vkPipelineTestProcs, error) {
	var p vkPipelineTestProcs
	entries := []procEntry{
		{"vkCreateShaderModule", &p.createShaderModule},
		{"vkDestroyShaderModule", &p.destroyShaderModule},
		{"vkCreateDescriptorSetLayout", &p.createDescriptorSetLayout},
		{"vkDestroyDescriptorSetLayout", &p.destroyDescriptorSetLayout},
		{"vkCreatePipelineLayout", &p.createPipelineLayout},
		{"vkDestroyPipelineLayout", &p.destroyPipelineLayout},
		{"vkCreateRenderPass", &p.createRenderPass},
		{"vkDestroyRenderPass", &p.destroyRenderPass},
		{"vkCreateGraphicsPipelines", &p.createGraphicsPipelines},
		{"vkDestroyPipeline", &p.destroyPipeline},
	}
	if err := resolveProcTable(getDeviceProcAddr, device, entries, s); err != nil {
		return p, err
	}
	return p, nil
}

func TestVulkanPipelineABILayoutAgainstHeader(t *testing.T) {
	cc := requireCC(t)
	probe := exec.CommandContext(t.Context(), cc, "-E", "-x", "c", "-")
	probe.Stdin = bytes.NewBufferString("#include <vulkan/vulkan.h>\n")
	if out, err := probe.CombinedOutput(); err != nil {
		if os.Getenv("AMBI_REQUIRE_VULKAN") == "1" {
			t.Fatalf("<vulkan/vulkan.h> required with AMBI_REQUIRE_VULKAN=1: %v: %s", err, out)
		}
		t.Skip("libvulkan-dev headers not installed; set AMBI_REQUIRE_VULKAN=1 to require")
	}

	soPath := filepath.Join(t.TempDir(), "vulkan_pipeline_abi_layout.so")
	if out, err := exec.CommandContext(t.Context(), cc, "-shared", "-fPIC", "-Wall", "-Wextra", "-Werror", "-o", soPath, "testdata/vulkan_pipeline_abi_layout.c").CombinedOutput(); err != nil {
		t.Fatalf("compile vulkan_pipeline_abi_layout.c: %v: %s", err, out)
	}
	lib, err := purego.Dlopen(soPath, purego.RTLD_NOW|purego.RTLD_LOCAL)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = purego.Dlclose(lib) }()

	wantLayouts, wantOffsets, wantConsts := goPipelineABITable()

	checkCount := func(name string) int {
		sym, err := purego.Dlsym(lib, name)
		if err != nil {
			t.Fatalf("dlsym %s: %v", name, err)
		}
		n, _, _ := purego.SyscallN(sym)
		return int(n)
	}
	getPtr := func(name string) uintptr {
		sym, err := purego.Dlsym(lib, name)
		if err != nil {
			t.Fatalf("dlsym %s: %v", name, err)
		}
		ptr, _, _ := purego.SyscallN(sym)
		return ptr
	}

	nLayouts := checkCount("pipe_abi_layout_count")
	cLayouts := unsafe.Slice((*cStructLayout)(addrToUnsafePtr(getPtr("pipe_abi_layout_entries"))), nLayouts)
	if nLayouts != len(wantLayouts) {
		t.Fatalf("layout count = %d, want %d", nLayouts, len(wantLayouts))
	}
	for _, entry := range cLayouts {
		name := readCStringBounded(entry.name, 128)
		want, ok := wantLayouts[name]
		if !ok {
			t.Fatalf("missing Go layout entry for %s", name)
		}
		if entry.size != want.size || entry.align != want.align {
			t.Fatalf("layout %s: C=(size=%d, align=%d) Go=(size=%d, align=%d)",
				name, entry.size, entry.align, want.size, want.align)
		}
	}

	nOffsets := checkCount("pipe_abi_offset_count")
	cOffsets := unsafe.Slice((*cFieldOffset)(addrToUnsafePtr(getPtr("pipe_abi_offset_entries"))), nOffsets)
	if nOffsets != len(wantOffsets) {
		t.Fatalf("offset count = %d, want %d", nOffsets, len(wantOffsets))
	}
	for _, entry := range cOffsets {
		key := readCStringBounded(entry.structName, 128) + "." + readCStringBounded(entry.fieldName, 128)
		want, ok := wantOffsets[key]
		if !ok {
			t.Fatalf("missing Go offset entry for %s", key)
		}
		if entry.offset != want {
			t.Fatalf("offset %s: C=%d Go=%d", key, entry.offset, want)
		}
	}

	nConsts := checkCount("pipe_abi_constant_count")
	cConsts := unsafe.Slice((*cConstant)(addrToUnsafePtr(getPtr("pipe_abi_constant_entries"))), nConsts)
	if nConsts != len(wantConsts) {
		t.Fatalf("constant count = %d, want %d", nConsts, len(wantConsts))
	}
	for _, entry := range cConsts {
		name := readCStringBounded(entry.name, 128)
		want, ok := wantConsts[name]
		if !ok {
			t.Fatalf("missing Go constant entry for %s", name)
		}
		if entry.value != want {
			t.Fatalf("constant %s: C=%d Go=%d", name, entry.value, want)
		}
	}
}

func goPipelineABITable() (map[string]goStructLayout, map[string]uintptr, map[string]int64) {
	var (
		sm   vkShaderModuleCreateInfo
		dslb vkDescriptorSetLayoutBinding
		dsl  vkDescriptorSetLayoutCreateInfo
		pl   vkPipelineLayoutCreateInfo
		ad   vkAttachmentDescription
		ar   vkAttachmentReference
		sd   vkSubpassDescription
		dep  vkSubpassDependency
		rp   vkRenderPassCreateInfo
		pss  vkPipelineShaderStageCreateInfo
		vib  vkVertexInputBindingDescription
		via  vkVertexInputAttributeDescription
		pvi  vkPipelineVertexInputStateCreateInfo
		pia  vkPipelineInputAssemblyStateCreateInfo
		pvp  vkPipelineViewportStateCreateInfo
		prs  vkPipelineRasterizationStateCreateInfo
		pms  vkPipelineMultisampleStateCreateInfo
		pcba vkPipelineColorBlendAttachmentState
		pcbs vkPipelineColorBlendStateCreateInfo
		pds  vkPipelineDynamicStateCreateInfo
		gpci vkGraphicsPipelineCreateInfo
	)

	layouts := map[string]goStructLayout{
		"VkShaderModuleCreateInfo":               {unsafe.Sizeof(sm), unsafe.Alignof(sm)},
		"VkDescriptorSetLayoutBinding":           {unsafe.Sizeof(dslb), unsafe.Alignof(dslb)},
		"VkDescriptorSetLayoutCreateInfo":        {unsafe.Sizeof(dsl), unsafe.Alignof(dsl)},
		"VkPipelineLayoutCreateInfo":             {unsafe.Sizeof(pl), unsafe.Alignof(pl)},
		"VkAttachmentDescription":                {unsafe.Sizeof(ad), unsafe.Alignof(ad)},
		"VkAttachmentReference":                  {unsafe.Sizeof(ar), unsafe.Alignof(ar)},
		"VkSubpassDescription":                   {unsafe.Sizeof(sd), unsafe.Alignof(sd)},
		"VkSubpassDependency":                    {unsafe.Sizeof(dep), unsafe.Alignof(dep)},
		"VkRenderPassCreateInfo":                 {unsafe.Sizeof(rp), unsafe.Alignof(rp)},
		"VkPipelineShaderStageCreateInfo":        {unsafe.Sizeof(pss), unsafe.Alignof(pss)},
		"VkVertexInputBindingDescription":        {unsafe.Sizeof(vib), unsafe.Alignof(vib)},
		"VkVertexInputAttributeDescription":      {unsafe.Sizeof(via), unsafe.Alignof(via)},
		"VkPipelineVertexInputStateCreateInfo":   {unsafe.Sizeof(pvi), unsafe.Alignof(pvi)},
		"VkPipelineInputAssemblyStateCreateInfo": {unsafe.Sizeof(pia), unsafe.Alignof(pia)},
		"VkPipelineViewportStateCreateInfo":      {unsafe.Sizeof(pvp), unsafe.Alignof(pvp)},
		"VkPipelineRasterizationStateCreateInfo": {unsafe.Sizeof(prs), unsafe.Alignof(prs)},
		"VkPipelineMultisampleStateCreateInfo":   {unsafe.Sizeof(pms), unsafe.Alignof(pms)},
		"VkPipelineColorBlendAttachmentState":    {unsafe.Sizeof(pcba), unsafe.Alignof(pcba)},
		"VkPipelineColorBlendStateCreateInfo":    {unsafe.Sizeof(pcbs), unsafe.Alignof(pcbs)},
		"VkPipelineDynamicStateCreateInfo":       {unsafe.Sizeof(pds), unsafe.Alignof(pds)},
		"VkGraphicsPipelineCreateInfo":           {unsafe.Sizeof(gpci), unsafe.Alignof(gpci)},
	}

	offsets := map[string]uintptr{
		"VkShaderModuleCreateInfo.sType":    unsafe.Offsetof(sm.sType),
		"VkShaderModuleCreateInfo.pNext":    unsafe.Offsetof(sm.pNext),
		"VkShaderModuleCreateInfo.flags":    unsafe.Offsetof(sm.flags),
		"VkShaderModuleCreateInfo.codeSize": unsafe.Offsetof(sm.codeSize),
		"VkShaderModuleCreateInfo.pCode":    unsafe.Offsetof(sm.pCode),

		"VkDescriptorSetLayoutBinding.binding":            unsafe.Offsetof(dslb.binding),
		"VkDescriptorSetLayoutBinding.descriptorType":     unsafe.Offsetof(dslb.descriptorType),
		"VkDescriptorSetLayoutBinding.descriptorCount":    unsafe.Offsetof(dslb.descriptorCount),
		"VkDescriptorSetLayoutBinding.stageFlags":         unsafe.Offsetof(dslb.stageFlags),
		"VkDescriptorSetLayoutBinding.pImmutableSamplers": unsafe.Offsetof(dslb.pImmutableSamplers),

		"VkDescriptorSetLayoutCreateInfo.sType":        unsafe.Offsetof(dsl.sType),
		"VkDescriptorSetLayoutCreateInfo.pNext":        unsafe.Offsetof(dsl.pNext),
		"VkDescriptorSetLayoutCreateInfo.flags":        unsafe.Offsetof(dsl.flags),
		"VkDescriptorSetLayoutCreateInfo.bindingCount": unsafe.Offsetof(dsl.bindingCount),
		"VkDescriptorSetLayoutCreateInfo.pBindings":    unsafe.Offsetof(dsl.pBindings),

		"VkPipelineLayoutCreateInfo.sType":                  unsafe.Offsetof(pl.sType),
		"VkPipelineLayoutCreateInfo.pNext":                  unsafe.Offsetof(pl.pNext),
		"VkPipelineLayoutCreateInfo.flags":                  unsafe.Offsetof(pl.flags),
		"VkPipelineLayoutCreateInfo.setLayoutCount":         unsafe.Offsetof(pl.setLayoutCount),
		"VkPipelineLayoutCreateInfo.pSetLayouts":            unsafe.Offsetof(pl.pSetLayouts),
		"VkPipelineLayoutCreateInfo.pushConstantRangeCount": unsafe.Offsetof(pl.pushConstantRangeCount),
		"VkPipelineLayoutCreateInfo.pPushConstantRanges":    unsafe.Offsetof(pl.pPushConstantRanges),

		"VkAttachmentDescription.flags":          unsafe.Offsetof(ad.flags),
		"VkAttachmentDescription.format":         unsafe.Offsetof(ad.format),
		"VkAttachmentDescription.samples":        unsafe.Offsetof(ad.samples),
		"VkAttachmentDescription.loadOp":         unsafe.Offsetof(ad.loadOp),
		"VkAttachmentDescription.storeOp":        unsafe.Offsetof(ad.storeOp),
		"VkAttachmentDescription.stencilLoadOp":  unsafe.Offsetof(ad.stencilLoadOp),
		"VkAttachmentDescription.stencilStoreOp": unsafe.Offsetof(ad.stencilStoreOp),
		"VkAttachmentDescription.initialLayout":  unsafe.Offsetof(ad.initialLayout),
		"VkAttachmentDescription.finalLayout":    unsafe.Offsetof(ad.finalLayout),

		"VkAttachmentReference.attachment": unsafe.Offsetof(ar.attachment),
		"VkAttachmentReference.layout":     unsafe.Offsetof(ar.layout),

		"VkSubpassDescription.flags":                   unsafe.Offsetof(sd.flags),
		"VkSubpassDescription.pipelineBindPoint":       unsafe.Offsetof(sd.pipelineBindPoint),
		"VkSubpassDescription.inputAttachmentCount":    unsafe.Offsetof(sd.inputAttachmentCount),
		"VkSubpassDescription.pInputAttachments":       unsafe.Offsetof(sd.pInputAttachments),
		"VkSubpassDescription.colorAttachmentCount":    unsafe.Offsetof(sd.colorAttachmentCount),
		"VkSubpassDescription.pColorAttachments":       unsafe.Offsetof(sd.pColorAttachments),
		"VkSubpassDescription.pResolveAttachments":     unsafe.Offsetof(sd.pResolveAttachments),
		"VkSubpassDescription.pDepthStencilAttachment": unsafe.Offsetof(sd.pDepthStencilAttachment),
		"VkSubpassDescription.preserveAttachmentCount": unsafe.Offsetof(sd.preserveAttachmentCount),
		"VkSubpassDescription.pPreserveAttachments":    unsafe.Offsetof(sd.pPreserveAttachments),

		"VkSubpassDependency.srcSubpass":      unsafe.Offsetof(dep.srcSubpass),
		"VkSubpassDependency.dstSubpass":      unsafe.Offsetof(dep.dstSubpass),
		"VkSubpassDependency.srcStageMask":    unsafe.Offsetof(dep.srcStageMask),
		"VkSubpassDependency.dstStageMask":    unsafe.Offsetof(dep.dstStageMask),
		"VkSubpassDependency.srcAccessMask":   unsafe.Offsetof(dep.srcAccessMask),
		"VkSubpassDependency.dstAccessMask":   unsafe.Offsetof(dep.dstAccessMask),
		"VkSubpassDependency.dependencyFlags": unsafe.Offsetof(dep.dependencyFlags),

		"VkRenderPassCreateInfo.sType":           unsafe.Offsetof(rp.sType),
		"VkRenderPassCreateInfo.pNext":           unsafe.Offsetof(rp.pNext),
		"VkRenderPassCreateInfo.flags":           unsafe.Offsetof(rp.flags),
		"VkRenderPassCreateInfo.attachmentCount": unsafe.Offsetof(rp.attachmentCount),
		"VkRenderPassCreateInfo.pAttachments":    unsafe.Offsetof(rp.pAttachments),
		"VkRenderPassCreateInfo.subpassCount":    unsafe.Offsetof(rp.subpassCount),
		"VkRenderPassCreateInfo.pSubpasses":      unsafe.Offsetof(rp.pSubpasses),
		"VkRenderPassCreateInfo.dependencyCount": unsafe.Offsetof(rp.dependencyCount),
		"VkRenderPassCreateInfo.pDependencies":   unsafe.Offsetof(rp.pDependencies),

		"VkPipelineShaderStageCreateInfo.sType":               unsafe.Offsetof(pss.sType),
		"VkPipelineShaderStageCreateInfo.pNext":               unsafe.Offsetof(pss.pNext),
		"VkPipelineShaderStageCreateInfo.flags":               unsafe.Offsetof(pss.flags),
		"VkPipelineShaderStageCreateInfo.stage":               unsafe.Offsetof(pss.stage),
		"VkPipelineShaderStageCreateInfo.module":              unsafe.Offsetof(pss.module),
		"VkPipelineShaderStageCreateInfo.pName":               unsafe.Offsetof(pss.pName),
		"VkPipelineShaderStageCreateInfo.pSpecializationInfo": unsafe.Offsetof(pss.pSpecializationInfo),

		"VkVertexInputBindingDescription.binding":   unsafe.Offsetof(vib.binding),
		"VkVertexInputBindingDescription.stride":    unsafe.Offsetof(vib.stride),
		"VkVertexInputBindingDescription.inputRate": unsafe.Offsetof(vib.inputRate),

		"VkVertexInputAttributeDescription.location": unsafe.Offsetof(via.location),
		"VkVertexInputAttributeDescription.binding":  unsafe.Offsetof(via.binding),
		"VkVertexInputAttributeDescription.format":   unsafe.Offsetof(via.format),
		"VkVertexInputAttributeDescription.offset":   unsafe.Offsetof(via.offset),

		"VkPipelineVertexInputStateCreateInfo.sType":                           unsafe.Offsetof(pvi.sType),
		"VkPipelineVertexInputStateCreateInfo.pNext":                           unsafe.Offsetof(pvi.pNext),
		"VkPipelineVertexInputStateCreateInfo.flags":                           unsafe.Offsetof(pvi.flags),
		"VkPipelineVertexInputStateCreateInfo.vertexBindingDescriptionCount":   unsafe.Offsetof(pvi.vertexBindingDescriptionCount),
		"VkPipelineVertexInputStateCreateInfo.pVertexBindingDescriptions":      unsafe.Offsetof(pvi.pVertexBindingDescriptions),
		"VkPipelineVertexInputStateCreateInfo.vertexAttributeDescriptionCount": unsafe.Offsetof(pvi.vertexAttributeDescriptionCount),
		"VkPipelineVertexInputStateCreateInfo.pVertexAttributeDescriptions":    unsafe.Offsetof(pvi.pVertexAttributeDescriptions),

		"VkPipelineInputAssemblyStateCreateInfo.sType":                  unsafe.Offsetof(pia.sType),
		"VkPipelineInputAssemblyStateCreateInfo.pNext":                  unsafe.Offsetof(pia.pNext),
		"VkPipelineInputAssemblyStateCreateInfo.flags":                  unsafe.Offsetof(pia.flags),
		"VkPipelineInputAssemblyStateCreateInfo.topology":               unsafe.Offsetof(pia.topology),
		"VkPipelineInputAssemblyStateCreateInfo.primitiveRestartEnable": unsafe.Offsetof(pia.primitiveRestartEnable),

		"VkPipelineViewportStateCreateInfo.sType":         unsafe.Offsetof(pvp.sType),
		"VkPipelineViewportStateCreateInfo.pNext":         unsafe.Offsetof(pvp.pNext),
		"VkPipelineViewportStateCreateInfo.flags":         unsafe.Offsetof(pvp.flags),
		"VkPipelineViewportStateCreateInfo.viewportCount": unsafe.Offsetof(pvp.viewportCount),
		"VkPipelineViewportStateCreateInfo.pViewports":    unsafe.Offsetof(pvp.pViewports),
		"VkPipelineViewportStateCreateInfo.scissorCount":  unsafe.Offsetof(pvp.scissorCount),
		"VkPipelineViewportStateCreateInfo.pScissors":     unsafe.Offsetof(pvp.pScissors),

		"VkPipelineRasterizationStateCreateInfo.sType":                   unsafe.Offsetof(prs.sType),
		"VkPipelineRasterizationStateCreateInfo.pNext":                   unsafe.Offsetof(prs.pNext),
		"VkPipelineRasterizationStateCreateInfo.flags":                   unsafe.Offsetof(prs.flags),
		"VkPipelineRasterizationStateCreateInfo.depthClampEnable":        unsafe.Offsetof(prs.depthClampEnable),
		"VkPipelineRasterizationStateCreateInfo.rasterizerDiscardEnable": unsafe.Offsetof(prs.rasterizerDiscardEnable),
		"VkPipelineRasterizationStateCreateInfo.polygonMode":             unsafe.Offsetof(prs.polygonMode),
		"VkPipelineRasterizationStateCreateInfo.cullMode":                unsafe.Offsetof(prs.cullMode),
		"VkPipelineRasterizationStateCreateInfo.frontFace":               unsafe.Offsetof(prs.frontFace),
		"VkPipelineRasterizationStateCreateInfo.depthBiasEnable":         unsafe.Offsetof(prs.depthBiasEnable),
		"VkPipelineRasterizationStateCreateInfo.depthBiasConstantFactor": unsafe.Offsetof(prs.depthBiasConstantFactor),
		"VkPipelineRasterizationStateCreateInfo.depthBiasClamp":          unsafe.Offsetof(prs.depthBiasClamp),
		"VkPipelineRasterizationStateCreateInfo.depthBiasSlopeFactor":    unsafe.Offsetof(prs.depthBiasSlopeFactor),
		"VkPipelineRasterizationStateCreateInfo.lineWidth":               unsafe.Offsetof(prs.lineWidth),

		"VkPipelineMultisampleStateCreateInfo.sType":                 unsafe.Offsetof(pms.sType),
		"VkPipelineMultisampleStateCreateInfo.pNext":                 unsafe.Offsetof(pms.pNext),
		"VkPipelineMultisampleStateCreateInfo.flags":                 unsafe.Offsetof(pms.flags),
		"VkPipelineMultisampleStateCreateInfo.rasterizationSamples":  unsafe.Offsetof(pms.rasterizationSamples),
		"VkPipelineMultisampleStateCreateInfo.sampleShadingEnable":   unsafe.Offsetof(pms.sampleShadingEnable),
		"VkPipelineMultisampleStateCreateInfo.minSampleShading":      unsafe.Offsetof(pms.minSampleShading),
		"VkPipelineMultisampleStateCreateInfo.pSampleMask":           unsafe.Offsetof(pms.pSampleMask),
		"VkPipelineMultisampleStateCreateInfo.alphaToCoverageEnable": unsafe.Offsetof(pms.alphaToCoverageEnable),
		"VkPipelineMultisampleStateCreateInfo.alphaToOneEnable":      unsafe.Offsetof(pms.alphaToOneEnable),

		"VkPipelineColorBlendAttachmentState.blendEnable":         unsafe.Offsetof(pcba.blendEnable),
		"VkPipelineColorBlendAttachmentState.srcColorBlendFactor": unsafe.Offsetof(pcba.srcColorBlendFactor),
		"VkPipelineColorBlendAttachmentState.dstColorBlendFactor": unsafe.Offsetof(pcba.dstColorBlendFactor),
		"VkPipelineColorBlendAttachmentState.colorBlendOp":        unsafe.Offsetof(pcba.colorBlendOp),
		"VkPipelineColorBlendAttachmentState.srcAlphaBlendFactor": unsafe.Offsetof(pcba.srcAlphaBlendFactor),
		"VkPipelineColorBlendAttachmentState.dstAlphaBlendFactor": unsafe.Offsetof(pcba.dstAlphaBlendFactor),
		"VkPipelineColorBlendAttachmentState.alphaBlendOp":        unsafe.Offsetof(pcba.alphaBlendOp),
		"VkPipelineColorBlendAttachmentState.colorWriteMask":      unsafe.Offsetof(pcba.colorWriteMask),

		"VkPipelineColorBlendStateCreateInfo.sType":           unsafe.Offsetof(pcbs.sType),
		"VkPipelineColorBlendStateCreateInfo.pNext":           unsafe.Offsetof(pcbs.pNext),
		"VkPipelineColorBlendStateCreateInfo.flags":           unsafe.Offsetof(pcbs.flags),
		"VkPipelineColorBlendStateCreateInfo.logicOpEnable":   unsafe.Offsetof(pcbs.logicOpEnable),
		"VkPipelineColorBlendStateCreateInfo.logicOp":         unsafe.Offsetof(pcbs.logicOp),
		"VkPipelineColorBlendStateCreateInfo.attachmentCount": unsafe.Offsetof(pcbs.attachmentCount),
		"VkPipelineColorBlendStateCreateInfo.pAttachments":    unsafe.Offsetof(pcbs.pAttachments),
		"VkPipelineColorBlendStateCreateInfo.blendConstants":  unsafe.Offsetof(pcbs.blendConstants),

		"VkPipelineDynamicStateCreateInfo.sType":             unsafe.Offsetof(pds.sType),
		"VkPipelineDynamicStateCreateInfo.pNext":             unsafe.Offsetof(pds.pNext),
		"VkPipelineDynamicStateCreateInfo.flags":             unsafe.Offsetof(pds.flags),
		"VkPipelineDynamicStateCreateInfo.dynamicStateCount": unsafe.Offsetof(pds.dynamicStateCount),
		"VkPipelineDynamicStateCreateInfo.pDynamicStates":    unsafe.Offsetof(pds.pDynamicStates),

		"VkGraphicsPipelineCreateInfo.sType":               unsafe.Offsetof(gpci.sType),
		"VkGraphicsPipelineCreateInfo.pNext":               unsafe.Offsetof(gpci.pNext),
		"VkGraphicsPipelineCreateInfo.flags":               unsafe.Offsetof(gpci.flags),
		"VkGraphicsPipelineCreateInfo.stageCount":          unsafe.Offsetof(gpci.stageCount),
		"VkGraphicsPipelineCreateInfo.pStages":             unsafe.Offsetof(gpci.pStages),
		"VkGraphicsPipelineCreateInfo.pVertexInputState":   unsafe.Offsetof(gpci.pVertexInputState),
		"VkGraphicsPipelineCreateInfo.pInputAssemblyState": unsafe.Offsetof(gpci.pInputAssemblyState),
		"VkGraphicsPipelineCreateInfo.pTessellationState":  unsafe.Offsetof(gpci.pTessellationState),
		"VkGraphicsPipelineCreateInfo.pViewportState":      unsafe.Offsetof(gpci.pViewportState),
		"VkGraphicsPipelineCreateInfo.pRasterizationState": unsafe.Offsetof(gpci.pRasterizationState),
		"VkGraphicsPipelineCreateInfo.pMultisampleState":   unsafe.Offsetof(gpci.pMultisampleState),
		"VkGraphicsPipelineCreateInfo.pDepthStencilState":  unsafe.Offsetof(gpci.pDepthStencilState),
		"VkGraphicsPipelineCreateInfo.pColorBlendState":    unsafe.Offsetof(gpci.pColorBlendState),
		"VkGraphicsPipelineCreateInfo.pDynamicState":       unsafe.Offsetof(gpci.pDynamicState),
		"VkGraphicsPipelineCreateInfo.layout":              unsafe.Offsetof(gpci.layout),
		"VkGraphicsPipelineCreateInfo.renderPass":          unsafe.Offsetof(gpci.renderPass),
		"VkGraphicsPipelineCreateInfo.subpass":             unsafe.Offsetof(gpci.subpass),
		"VkGraphicsPipelineCreateInfo.basePipelineHandle":  unsafe.Offsetof(gpci.basePipelineHandle),
		"VkGraphicsPipelineCreateInfo.basePipelineIndex":   unsafe.Offsetof(gpci.basePipelineIndex),
	}

	consts := map[string]int64{
		"VK_STRUCTURE_TYPE_SHADER_MODULE_CREATE_INFO":                 int64(vkStructureTypeShaderModuleCreateInfo),
		"VK_STRUCTURE_TYPE_PIPELINE_SHADER_STAGE_CREATE_INFO":         int64(vkStructureTypePipelineShaderStageCreateInfo),
		"VK_STRUCTURE_TYPE_PIPELINE_VERTEX_INPUT_STATE_CREATE_INFO":   int64(vkStructureTypePipelineVertexInputStateCreateInfo),
		"VK_STRUCTURE_TYPE_PIPELINE_INPUT_ASSEMBLY_STATE_CREATE_INFO": int64(vkStructureTypePipelineInputAssemblyStateCreateInfo),
		"VK_STRUCTURE_TYPE_PIPELINE_VIEWPORT_STATE_CREATE_INFO":       int64(vkStructureTypePipelineViewportStateCreateInfo),
		"VK_STRUCTURE_TYPE_PIPELINE_RASTERIZATION_STATE_CREATE_INFO":  int64(vkStructureTypePipelineRasterizationStateCreateInfo),
		"VK_STRUCTURE_TYPE_PIPELINE_MULTISAMPLE_STATE_CREATE_INFO":    int64(vkStructureTypePipelineMultisampleStateCreateInfo),
		"VK_STRUCTURE_TYPE_PIPELINE_COLOR_BLEND_STATE_CREATE_INFO":    int64(vkStructureTypePipelineColorBlendStateCreateInfo),
		"VK_STRUCTURE_TYPE_PIPELINE_DYNAMIC_STATE_CREATE_INFO":        int64(vkStructureTypePipelineDynamicStateCreateInfo),
		"VK_STRUCTURE_TYPE_GRAPHICS_PIPELINE_CREATE_INFO":             int64(vkStructureTypeGraphicsPipelineCreateInfo),
		"VK_STRUCTURE_TYPE_PIPELINE_LAYOUT_CREATE_INFO":               int64(vkStructureTypePipelineLayoutCreateInfo),
		"VK_STRUCTURE_TYPE_DESCRIPTOR_SET_LAYOUT_CREATE_INFO":         int64(vkStructureTypeDescriptorSetLayoutCreateInfo),
		"VK_STRUCTURE_TYPE_RENDER_PASS_CREATE_INFO":                   int64(vkStructureTypeRenderPassCreateInfo),
		"VK_FORMAT_R8_UNORM":                                          int64(vkFormatR8Unorm),
		"VK_FORMAT_B8G8R8A8_UNORM":                                    int64(vkFormatB8G8R8A8Unorm),
		"VK_FORMAT_R32G32B32A32_SFLOAT":                               int64(vkFormatR32G32B32A32Float),
		"VK_IMAGE_LAYOUT_UNDEFINED":                                   int64(vkImageLayoutUndefined),
		"VK_IMAGE_LAYOUT_COLOR_ATTACHMENT_OPTIMAL":                    int64(vkImageLayoutColorAttachmentOptimal),
		"VK_IMAGE_LAYOUT_SHADER_READ_ONLY_OPTIMAL":                    int64(vkImageLayoutShaderReadOnlyOptimal),
		"VK_ATTACHMENT_LOAD_OP_CLEAR":                                 int64(vkAttachmentLoadOpClear),
		"VK_ATTACHMENT_STORE_OP_STORE":                                int64(vkAttachmentStoreOpStore),
		"VK_ATTACHMENT_LOAD_OP_DONT_CARE":                             int64(vkAttachmentLoadOpDontCare),
		"VK_ATTACHMENT_STORE_OP_DONT_CARE":                            int64(vkAttachmentStoreOpDontCare),
		"VK_SAMPLE_COUNT_1_BIT":                                       int64(vkSampleCount1Bit),
		"VK_PIPELINE_BIND_POINT_GRAPHICS":                             int64(vkPipelineBindPointGraphics),
		"VK_SUBPASS_EXTERNAL":                                         int64(vkSubpassExternal),
		"VK_PIPELINE_STAGE_COLOR_ATTACHMENT_OUTPUT_BIT":               int64(vkPipelineStageColorAttachOut),
		"VK_ACCESS_COLOR_ATTACHMENT_READ_BIT":                         int64(vkAccessColorAttachmentReadBit),
		"VK_ACCESS_COLOR_ATTACHMENT_WRITE_BIT":                        int64(vkAccessColorAttachmentWrite),
		"VK_ACCESS_TRANSFER_READ_BIT":                                 int64(vkAccessTransferReadBit),
		"VK_DESCRIPTOR_TYPE_SAMPLER":                                  int64(vkDescriptorTypeSampler),
		"VK_DESCRIPTOR_TYPE_SAMPLED_IMAGE":                            int64(vkDescriptorTypeSampledImage),
		"VK_DESCRIPTOR_TYPE_UNIFORM_BUFFER":                           int64(vkDescriptorTypeUniformBuffer),
		"VK_SHADER_STAGE_VERTEX_BIT":                                  int64(vkShaderStageVertexBit),
		"VK_SHADER_STAGE_FRAGMENT_BIT":                                int64(vkShaderStageFragmentBit),
		"VK_VERTEX_INPUT_RATE_INSTANCE":                               int64(vkVertexInputRateInstance),
		"VK_PRIMITIVE_TOPOLOGY_TRIANGLE_LIST":                         int64(vkPrimitiveTopologyTriangleList),
		"VK_POLYGON_MODE_FILL":                                        int64(vkPolygonModeFill),
		"VK_CULL_MODE_NONE":                                           int64(vkCullModeNone),
		"VK_FRONT_FACE_CLOCKWISE":                                     int64(vkFrontFaceClockwise),
		"VK_BLEND_FACTOR_ONE":                                         int64(vkBlendFactorOne),
		"VK_BLEND_FACTOR_SRC_ALPHA":                                   int64(vkBlendFactorSrcAlpha),
		"VK_BLEND_FACTOR_ONE_MINUS_SRC_ALPHA":                         int64(vkBlendFactorOneMinusSrcAlpha),
		"VK_BLEND_OP_ADD":                                             int64(vkBlendOpAdd),
		"VK_COLOR_COMPONENT_ALL":                                      int64(vkColorComponentAll),
		"VK_DYNAMIC_STATE_VIEWPORT":                                   int64(vkDynamicStateViewport),
		"VK_DYNAMIC_STATE_SCISSOR":                                    int64(vkDynamicStateScissor),
		"VK_DRIVER_ID_MESA_LLVMPIPE":                                  int64(vkDriverIDMesaLLVMpipe),
	}

	return layouts, offsets, consts
}
