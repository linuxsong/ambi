//go:build linux && !android && (amd64 || arm64)

package vulkannative

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ebitengine/purego"
	"github.com/linuxsong/ambi/internal/gpu/webgpu"
)

const (
	coldCompileChildEnv = "AMBI_VK_COLD_COMPILE_CHILD"
	coldCompileLimit    = 5 * time.Second
	coldCompileTimeout  = 30 * time.Second
)

type pipelineSpec0B struct {
	name          string
	vsEntry       string
	fsEntry       string
	strideBytes   uint32
	premultiplied bool
	layoutIdx     int // 0=layout0, 1=layout01Tex, 2=layout01TexSamp, 3=layoutAtlasCopy
	renderPassIdx int // 0=BGRA8, 1=R8
}

var stage0BPipelines = [7]pipelineSpec0B{
	{name: "quad", vsEntry: "vs_quad", fsEntry: "fs_quad", strideBytes: 96, premultiplied: false, layoutIdx: 0, renderPassIdx: 0},
	{name: "shadow", vsEntry: "vs_shadow", fsEntry: "fs_shadow", strideBytes: 64, premultiplied: false, layoutIdx: 0, renderPassIdx: 0},
	{name: "glyph", vsEntry: "vs_glyph", fsEntry: "fs_glyph", strideBytes: 48, premultiplied: false, layoutIdx: 1, renderPassIdx: 0},
	{name: "gradMask", vsEntry: "vs_grad_mask", fsEntry: "fs_grad_mask", strideBytes: 80, premultiplied: true, layoutIdx: 1, renderPassIdx: 0},
	{name: "image", vsEntry: "vs_image", fsEntry: "fs_image", strideBytes: 144, premultiplied: true, layoutIdx: 2, renderPassIdx: 0},
	{name: "layer", vsEntry: "vs_layer", fsEntry: "fs_layer", strideBytes: 80, premultiplied: true, layoutIdx: 2, renderPassIdx: 0},
	{name: "atlasCopy", vsEntry: "vs_glyph", fsEntry: "fs_atlas", strideBytes: 48, premultiplied: false, layoutIdx: 3, renderPassIdx: 1},
}

func TestPrecompiledSPIRVLookupAndDigest(t *testing.T) {
	if got := embeddedSPIRVSHA256(); got != ExpectedSPIRVSHA256 {
		t.Fatalf("embeddedSPIRVSHA256() = %s, want %s", got, ExpectedSPIRVSHA256)
	}
	if len(precompiledSPIRVModules) != 13 {
		t.Fatalf("len(precompiledSPIRVModules) = %d, want 13", len(precompiledSPIRVModules))
	}
	for i := range precompiledSPIRVModules {
		m := &precompiledSPIRVModules[i]
		words, ok := lookupPrecompiledSPIRV(ExpectedWGSLSHA256, m.stage, m.entry)
		if !ok || !slices.Equal(words, m.words) || len(words) < 5 || words[0] != 0x07230203 {
			t.Fatalf("lookupPrecompiledSPIRV(%s:%s) = (%d words, %v)", m.stageName, m.entry, len(words), ok)
		}
	}
	badWGSL := strings.Repeat("0", 64)
	if badWGSL == ExpectedWGSLSHA256 {
		badWGSL = strings.Repeat("1", 64)
	}
	if words, ok := lookupPrecompiledSPIRV(badWGSL, webgpu.ShaderStageFragment, "fs_quad"); ok || words != nil {
		t.Fatalf("tampered WGSL SHA-256 unexpectedly matched: len=%d ok=%v", len(words), ok)
	}
	if words, ok := lookupPrecompiledSPIRV(ExpectedWGSLSHA256, webgpu.ShaderStageFragment, "fs_missing"); ok || words != nil {
		t.Fatalf("unknown entry unexpectedly matched: len=%d ok=%v", len(words), ok)
	}
	if words, ok := lookupPrecompiledSPIRV(ExpectedWGSLSHA256, webgpu.ShaderStageVertex, "fs_quad"); ok || words != nil {
		t.Fatalf("wrong stage unexpectedly matched: len=%d ok=%v", len(words), ok)
	}
	// Verify lookupPrecompiledSPIRV rejects lookups when embedded SPIR-V words
	// no longer match ExpectedSPIRVSHA256.
	origWord := precompiledSPIRVModules[0].words[0]
	precompiledSPIRVModules[0].words[0] ^= 1
	defer func() { precompiledSPIRVModules[0].words[0] = origWord }()
	if words, ok := lookupPrecompiledSPIRV(ExpectedWGSLSHA256, precompiledSPIRVModules[0].stage, precompiledSPIRVModules[0].entry); ok || words != nil {
		t.Fatalf("tampered embedded SPIR-V unexpectedly matched: len=%d ok=%v", len(words), ok)
	}
}

func TestLavapipeSevenPipelinesColdCompileUnder5s(t *testing.T) {
	if os.Getenv(coldCompileChildEnv) != "1" {
		requireVulkanLoaderForTest(t, false)
		exe, err := os.Executable()
		if err != nil {
			t.Fatalf("os.Executable: %v", err)
		}
		ctx, cancel := context.WithTimeout(t.Context(), coldCompileTimeout)
		defer cancel()
		cmd := exec.CommandContext(ctx, exe, "-test.v", "-test.run=^TestLavapipeSevenPipelinesColdCompileUnder5s$")
		cmd.Env = replaceEnv(replaceEnv(os.Environ(), coldCompileChildEnv, "1"), "MESA_SHADER_CACHE_DISABLE", "true")
		out, err := cmd.CombinedOutput()
		text := string(out)
		if text != "" {
			t.Logf("cold-compile subprocess output:\n%s", strings.TrimSpace(text))
		}
		if ctx.Err() != nil {
			t.Fatalf("Lavapipe 7-pipeline cold-compile subprocess timed out after %s: %v", coldCompileTimeout, ctx.Err())
		}
		if err != nil {
			t.Fatalf("Lavapipe 7-pipeline cold-compile subprocess failed: %v", err)
		}
		if strings.Contains(text, "--- SKIP: TestLavapipeSevenPipelinesColdCompileUnder5s") {
			t.Skip("Lavapipe Vulkan 1.2 ICD unavailable in subprocess; set AMBI_REQUIRE_VULKAN=1 to require")
		}
		if !strings.Contains(text, "--- PASS: TestLavapipeSevenPipelinesColdCompileUnder5s") {
			t.Fatalf("cold-compile subprocess exited 0 without PASS line")
		}
		return
	}

	loader := requireVulkanLoaderForTest(t, false)
	elapsed, snap, err := runSevenPipelinesCheck(loader, false, true)
	if errors.Is(err, webgpu.ErrNoAdapter) {
		skipOrFailNoVulkanAdapter(t, err, false)
	}
	if err != nil {
		t.Fatalf("Lavapipe 7-pipeline cold compile failed: %v", err)
	}
	t.Logf("Lavapipe 7-pipeline cold compile elapsed: %v (%.2f ms) device=%q driver=%q(%d)",
		elapsed, float64(elapsed.Microseconds())/1000.0, snap.deviceName, snap.driverName, snap.driverID)
	if elapsed >= coldCompileLimit {
		t.Fatalf("Lavapipe 7-pipeline cold compile took %v >= %v limit", elapsed, coldCompileLimit)
	}
}

func TestLavapipeSevenPipelinesValidationClean(t *testing.T) {
	loader := requireVulkanLoaderForTest(t, true)
	elapsed, snap, err := runSevenPipelinesCheck(loader, true, false)
	if errors.Is(err, webgpu.ErrNoAdapter) {
		skipOrFailNoVulkanAdapter(t, err, true)
	}
	if errors.Is(err, errValidationLayerUnavailable) {
		if os.Getenv("AMBI_REQUIRE_VULKAN") == "1" || os.Getenv("AMBI_VK_VALIDATION") == "1" {
			t.Fatalf("VK_LAYER_KHRONOS_validation required but missing: %v", err)
		}
		t.Skip("VK_LAYER_KHRONOS_validation not installed; set AMBI_REQUIRE_VULKAN=1 to require")
	}
	if err != nil {
		t.Fatalf("Lavapipe 7-pipeline validation check failed: %v", err)
	}
	if snap.validationErrors != 0 || snap.validationWarnings != 0 {
		t.Fatalf("expected 0 validation errors/warnings, got %d error(s), %d warning(s)",
			snap.validationErrors, snap.validationWarnings)
	}
	t.Logf("Vulkan 7-pipeline validation clean (0 errors, 0 warnings) elapsed=%v device=%q driver=%q(%d)",
		elapsed, snap.deviceName, snap.driverName, snap.driverID)
}

func replaceEnv(env []string, key, value string) []string {
	prefix := key + "="
	out := make([]string, 0, len(env)+1)
	replaced := false
	for _, entry := range env {
		if strings.HasPrefix(entry, prefix) {
			if !replaced {
				out = append(out, prefix+value)
				replaced = true
			}
			continue
		}
		out = append(out, entry)
	}
	if !replaced {
		out = append(out, prefix+value)
	}
	return out
}

func isLavapipeDevice(snap probeSnapshot) bool {
	if snap.driverID == vkDriverIDMesaLLVMpipe {
		return true
	}
	name := strings.ToLower(snap.deviceName)
	return strings.Contains(name, "llvmpipe") || strings.Contains(name, "lavapipe")
}

func selectPipelineTestDevice(instAPI vkInstanceAPI, instance uintptr, preferLavapipe bool, s *vkABIScratch) (selectedDevice, error) {
	handles, err := enumerateWithRetry[uintptr](s, "vkEnumeratePhysicalDevices", func(countAddr, itemsAddr uintptr) int32 {
		return instAPI.enumeratePhysicalDevices(instance, countAddr, itemsAddr)
	})
	if err != nil {
		return selectedDevice{}, err
	}
	if len(handles) == 0 {
		return selectedDevice{}, webgpu.WrapStage(webgpu.StageAdapter, fmt.Errorf("%w: no Vulkan physical devices found", webgpu.ErrNoAdapter))
	}
	var fallback selectedDevice
	hasFallback := false
	for _, phys := range handles {
		devCand, cand, err := inspectPhysicalDevice(instAPI, phys, 0, nil, s)
		if err != nil {
			return selectedDevice{}, err
		}
		if !cand.compatible {
			continue
		}
		if isLavapipeDevice(devCand.snap) {
			return devCand, nil
		}
		if !hasFallback {
			fallback = devCand
			hasFallback = true
		}
	}
	if preferLavapipe && os.Getenv("AMBI_REQUIRE_VULKAN") == "1" {
		return selectedDevice{}, webgpu.WrapStage(webgpu.StageAdapter, fmt.Errorf("%w: Lavapipe Vulkan 1.2 device not found", webgpu.ErrNoAdapter))
	}
	if preferLavapipe && os.Getenv("AMBI_REQUIRE_GPU") != "1" {
		return selectedDevice{}, webgpu.WrapStage(webgpu.StageAdapter, fmt.Errorf("%w: Lavapipe Vulkan 1.2 device not found", webgpu.ErrNoAdapter))
	}
	if hasFallback {
		return fallback, nil
	}
	return selectedDevice{}, webgpu.WrapStage(webgpu.StageAdapter, fmt.Errorf("%w: no compatible Vulkan 1.2 device found", webgpu.ErrNoAdapter))
}

func runSevenPipelinesCheck(loader *vkLoader, enableValidation, preferLavapipe bool) (elapsed time.Duration, snap *probeSnapshot, retErr error) {
	// Pre-size C heap scratch large enough for all 13 SPIR-V payloads and
	// pipeline create structs so zero Go pointers ever enter C structs.
	s, err := newVKABIScratch(256 * 1024)
	if err != nil {
		return 0, nil, err
	}
	defer s.free()

	api := realVKProbeAPI{loader: loader}
	instVersion, err := verifyInstanceVersion(api, s)
	if err != nil {
		return 0, nil, err
	}

	var collector *debugCollector
	var collectorToken uintptr
	if enableValidation {
		if err := ensureValidationSupport(api, s); err != nil {
			return 0, nil, err
		}
		collector = &debugCollector{}
		collectorToken = registerDebugCollector(collector)
		defer func() {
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
			unregisterDebugCollector(collectorToken)
		}()
	}

	instance, instAPI, messenger, err := createVulkanInstance(api, s, "ambi-vk-pipeline-test", enableValidation, wsiInstanceExts{}, collectorToken)
	if instAPI != nil && instance != 0 {
		defer instAPI.destroyInstance(instance)
	}
	if instAPI != nil && instance != 0 && messenger != 0 {
		defer instAPI.destroyDebugUtilsMessengerEXT(instance, messenger)
	}
	if err != nil {
		return 0, nil, err
	}
	if collector != nil {
		collector.setSyncValEnabled(true)
	}

	selected, err := selectPipelineTestDevice(instAPI, instance, preferLavapipe, s)
	if err != nil {
		return 0, nil, err
	}
	selected.snap.instanceVersion = instVersion
	snap = &selected.snap

	device, devAPI, err := createVulkanDevice(instAPI, selected.phys, selected.snap.graphicsQueueFamily, false, s)
	if devAPI != nil && device != 0 {
		defer devAPI.destroyDevice(device)
	}
	if err != nil {
		return 0, snap, err
	}

	realInst, ok := instAPI.(realVKInstanceAPI)
	if !ok {
		return 0, snap, errors.New("unexpected vkInstanceAPI implementation")
	}
	procs, err := loadPipelineTestProcs(realInst.procs.getDeviceProcAddr, device, s)
	if err != nil {
		return 0, snap, err
	}

	// Build 2 RenderPasses: BGRA8_UNORM (6 main pipelines) and R8_UNORM (atlasCopy).
	var renderPasses [2]uint64
	defer func() {
		for i := len(renderPasses) - 1; i >= 0; i-- {
			if renderPasses[i] != 0 {
				_, _, _ = purego.SyscallN(procs.destroyRenderPass, device, uintptr(renderPasses[i]), 0)
			}
		}
	}()
	for idx, format := range [2]uint32{vkFormatB8G8R8A8Unorm, vkFormatR8Unorm} {
		rp, err := createTestRenderPass(procs, device, format, vkImageLayoutShaderReadOnlyOptimal, s)
		if err != nil {
			return 0, snap, err
		}
		renderPasses[idx] = rp
	}

	// Build 4 DescriptorSetLayouts and 4 PipelineLayouts mirroring pipeline.go.
	var dsls [4]uint64
	defer func() {
		for i := len(dsls) - 1; i >= 0; i-- {
			if dsls[i] != 0 {
				_, _, _ = purego.SyscallN(procs.destroyDescriptorSetLayout, device, uintptr(dsls[i]), 0)
			}
		}
	}()
	dsls, err = createTestDescriptorSetLayouts(procs, device, s)
	if err != nil {
		return 0, snap, err
	}

	var pls [4]uint64
	defer func() {
		for i := len(pls) - 1; i >= 0; i-- {
			if pls[i] != 0 {
				_, _, _ = purego.SyscallN(procs.destroyPipelineLayout, device, uintptr(pls[i]), 0)
			}
		}
	}()
	pls, err = createTestPipelineLayouts(procs, device, dsls, s)
	if err != nil {
		return 0, snap, err
	}

	// Time only 13x vkCreateShaderModule + 7x vkCreateGraphicsPipelines (pipelineCache = 0).
	shaderMods := make(map[string]uint64, len(precompiledSPIRVModules))
	defer func() {
		for _, mod := range shaderMods {
			if mod != 0 {
				_, _, _ = purego.SyscallN(procs.destroyShaderModule, device, uintptr(mod), 0)
			}
		}
	}()
	var pipelines [len(stage0BPipelines)]uint64
	defer func() {
		for i := len(pipelines) - 1; i >= 0; i-- {
			if pipelines[i] != 0 {
				_, _, _ = purego.SyscallN(procs.destroyPipeline, device, uintptr(pipelines[i]), 0)
			}
		}
	}()

	start := time.Now()
	for i := range precompiledSPIRVModules {
		m := &precompiledSPIRVModules[i]
		mod, err := createTestShaderModule(procs, device, m.words, s)
		if err != nil {
			return 0, snap, fmt.Errorf("create shader module %s:%s: %w", m.stageName, m.entry, err)
		}
		shaderMods[m.stageName+":"+m.entry] = mod
	}
	for i, spec := range stage0BPipelines {
		vsMod := shaderMods["vertex:"+spec.vsEntry]
		fsMod := shaderMods["fragment:"+spec.fsEntry]
		if vsMod == 0 || fsMod == 0 {
			return 0, snap, fmt.Errorf("missing shader module for pipeline %s", spec.name)
		}
		pipe, err := createTestGraphicsPipeline(procs, device, spec, vsMod, fsMod, pls[spec.layoutIdx], renderPasses[spec.renderPassIdx], s)
		if err != nil {
			return 0, snap, fmt.Errorf("create pipeline %s: %w", spec.name, err)
		}
		pipelines[i] = pipe
	}
	elapsed = time.Since(start)
	return elapsed, snap, nil
}

func createTestRenderPass(procs vkPipelineTestProcs, device uintptr, format, finalLayout uint32, s *vkABIScratch) (uint64, error) {
	attach, attachAddr, err := allocStruct[vkAttachmentDescription](s)
	if err != nil {
		return 0, err
	}
	*attach = vkAttachmentDescription{
		format:         format,
		samples:        vkSampleCount1Bit,
		loadOp:         vkAttachmentLoadOpClear,
		storeOp:        vkAttachmentStoreOpStore,
		stencilLoadOp:  vkAttachmentLoadOpDontCare,
		stencilStoreOp: vkAttachmentStoreOpDontCare,
		initialLayout:  vkImageLayoutUndefined,
		finalLayout:    finalLayout,
	}
	ref, refAddr, err := allocStruct[vkAttachmentReference](s)
	if err != nil {
		return 0, err
	}
	*ref = vkAttachmentReference{
		attachment: 0,
		layout:     vkImageLayoutColorAttachmentOptimal,
	}
	subpass, subpassAddr, err := allocStruct[vkSubpassDescription](s)
	if err != nil {
		return 0, err
	}
	*subpass = vkSubpassDescription{
		pipelineBindPoint:    vkPipelineBindPointGraphics,
		colorAttachmentCount: 1,
		pColorAttachments:    refAddr,
	}
	deps, depsAddr, err := allocSlice[vkSubpassDependency](s, 2)
	if err != nil {
		return 0, err
	}
	deps[0] = vkSubpassDependency{
		srcSubpass:    vkSubpassExternal,
		dstSubpass:    0,
		srcStageMask:  vkPipelineStageFragmentShaderBit | vkPipelineStageColorAttachOut | vkPipelineStageTransferBit,
		dstStageMask:  vkPipelineStageColorAttachOut,
		srcAccessMask: vkAccessShaderReadBit | vkAccessColorAttachmentWrite | vkAccessTransferWriteBit,
		dstAccessMask: vkAccessColorAttachmentReadBit | vkAccessColorAttachmentWrite,
	}
	deps[1] = vkSubpassDependency{
		srcSubpass:    0,
		dstSubpass:    vkSubpassExternal,
		srcStageMask:  vkPipelineStageColorAttachOut,
		dstStageMask:  vkPipelineStageFragmentShaderBit | vkPipelineStageTransferBit,
		srcAccessMask: vkAccessColorAttachmentWrite,
		dstAccessMask: vkAccessShaderReadBit | vkAccessTransferReadBit,
	}
	rpInfo, rpInfoAddr, err := allocStruct[vkRenderPassCreateInfo](s)
	if err != nil {
		return 0, err
	}
	*rpInfo = vkRenderPassCreateInfo{
		sType:           vkStructureTypeRenderPassCreateInfo,
		attachmentCount: 1,
		pAttachments:    attachAddr,
		subpassCount:    1,
		pSubpasses:      subpassAddr,
		dependencyCount: 2,
		pDependencies:   depsAddr,
	}
	outPtr, outAddr, err := allocStruct[uint64](s)
	if err != nil {
		return 0, err
	}
	res, _, _ := purego.SyscallN(procs.createRenderPass, device, rpInfoAddr, 0, outAddr)
	if int32(res) != vkSuccess {
		return 0, fmt.Errorf("vkCreateRenderPass: VkResult %d", int32(res))
	}
	return *outPtr, nil
}

func createTestDSL(procs vkPipelineTestProcs, device uintptr, bindings []vkDescriptorSetLayoutBinding, s *vkABIScratch) (uint64, error) {
	cBindings, cBindingsAddr, err := allocSlice[vkDescriptorSetLayoutBinding](s, len(bindings))
	if err != nil {
		return 0, err
	}
	copy(cBindings, bindings)
	info, infoAddr, err := allocStruct[vkDescriptorSetLayoutCreateInfo](s)
	if err != nil {
		return 0, err
	}
	*info = vkDescriptorSetLayoutCreateInfo{
		sType:        vkStructureTypeDescriptorSetLayoutCreateInfo,
		bindingCount: uint32(len(bindings)),
		pBindings:    cBindingsAddr,
	}
	outPtr, outAddr, err := allocStruct[uint64](s)
	if err != nil {
		return 0, err
	}
	res, _, _ := purego.SyscallN(procs.createDescriptorSetLayout, device, infoAddr, 0, outAddr)
	if int32(res) != vkSuccess {
		return 0, fmt.Errorf("vkCreateDescriptorSetLayout: VkResult %d", int32(res))
	}
	return *outPtr, nil
}

func createTestDescriptorSetLayouts(procs vkPipelineTestProcs, device uintptr, s *vkABIScratch) ([4]uint64, error) {
	var out [4]uint64
	ok := false
	defer func() {
		if ok {
			return
		}
		for i := len(out) - 1; i >= 0; i-- {
			if out[i] != 0 {
				_, _, _ = purego.SyscallN(procs.destroyDescriptorSetLayout, device, uintptr(out[i]), 0)
			}
		}
	}()
	defs := [4][]vkDescriptorSetLayoutBinding{
		// g0: uniform viewport (VS) + mask_tex sampled image (FS)
		{
			{binding: 0, descriptorType: vkDescriptorTypeUniformBuffer, descriptorCount: 1, stageFlags: vkShaderStageVertexBit},
			{binding: 1, descriptorType: vkDescriptorTypeSampledImage, descriptorCount: 1, stageFlags: vkShaderStageFragmentBit},
		},
		// g0Viewport: uniform viewport (VS)
		{
			{binding: 0, descriptorType: vkDescriptorTypeUniformBuffer, descriptorCount: 1, stageFlags: vkShaderStageVertexBit},
		},
		// g1Tex: tex sampled image (FS)
		{
			{binding: 0, descriptorType: vkDescriptorTypeSampledImage, descriptorCount: 1, stageFlags: vkShaderStageFragmentBit},
		},
		// g1TexSampler: tex sampled image (FS) + samp sampler (FS)
		{
			{binding: 0, descriptorType: vkDescriptorTypeSampledImage, descriptorCount: 1, stageFlags: vkShaderStageFragmentBit},
			{binding: 1, descriptorType: vkDescriptorTypeSampler, descriptorCount: 1, stageFlags: vkShaderStageFragmentBit},
		},
	}
	for i, bindings := range defs {
		dsl, err := createTestDSL(procs, device, bindings, s)
		if err != nil {
			return [4]uint64{}, err
		}
		out[i] = dsl
	}
	ok = true
	return out, nil
}

func createTestPipelineLayouts(procs vkPipelineTestProcs, device uintptr, dsls [4]uint64, s *vkABIScratch) ([4]uint64, error) {
	var out [4]uint64
	ok := false
	defer func() {
		if ok {
			return
		}
		for i := len(out) - 1; i >= 0; i-- {
			if out[i] != 0 {
				_, _, _ = purego.SyscallN(procs.destroyPipelineLayout, device, uintptr(out[i]), 0)
			}
		}
	}()
	sets := [4][]uint64{
		{dsls[0]},          // layout0
		{dsls[0], dsls[2]}, // layout01Tex
		{dsls[0], dsls[3]}, // layout01TexSamp
		{dsls[1], dsls[2]}, // layoutAtlasCopy
	}
	for i, list := range sets {
		cSets, cSetsAddr, err := allocSlice[uint64](s, len(list))
		if err != nil {
			return [4]uint64{}, err
		}
		copy(cSets, list)
		info, infoAddr, err := allocStruct[vkPipelineLayoutCreateInfo](s)
		if err != nil {
			return [4]uint64{}, err
		}
		*info = vkPipelineLayoutCreateInfo{
			sType:          vkStructureTypePipelineLayoutCreateInfo,
			setLayoutCount: uint32(len(list)),
			pSetLayouts:    cSetsAddr,
		}
		outPtr, outAddr, err := allocStruct[uint64](s)
		if err != nil {
			return [4]uint64{}, err
		}
		res, _, _ := purego.SyscallN(procs.createPipelineLayout, device, infoAddr, 0, outAddr)
		if int32(res) != vkSuccess {
			return [4]uint64{}, fmt.Errorf("vkCreatePipelineLayout[%d]: VkResult %d", i, int32(res))
		}
		out[i] = *outPtr
	}
	ok = true
	return out, nil
}

func createTestShaderModule(procs vkPipelineTestProcs, device uintptr, words []uint32, s *vkABIScratch) (uint64, error) {
	cWords, cWordsAddr, err := allocSlice[uint32](s, len(words))
	if err != nil {
		return 0, err
	}
	copy(cWords, words)
	info, infoAddr, err := allocStruct[vkShaderModuleCreateInfo](s)
	if err != nil {
		return 0, err
	}
	*info = vkShaderModuleCreateInfo{
		sType:    vkStructureTypeShaderModuleCreateInfo,
		codeSize: uint64(len(words) * 4),
		pCode:    cWordsAddr,
	}
	outPtr, outAddr, err := allocStruct[uint64](s)
	if err != nil {
		return 0, err
	}
	res, _, _ := purego.SyscallN(procs.createShaderModule, device, infoAddr, 0, outAddr)
	if int32(res) != vkSuccess {
		return 0, fmt.Errorf("vkCreateShaderModule: VkResult %d", int32(res))
	}
	return *outPtr, nil
}

func createTestGraphicsPipeline(procs vkPipelineTestProcs, device uintptr, spec pipelineSpec0B, vsMod, fsMod, layout, renderPass uint64, s *vkABIScratch) (uint64, error) {
	vsNameAddr, err := s.writeCString(spec.vsEntry)
	if err != nil {
		return 0, err
	}
	fsNameAddr, err := s.writeCString(spec.fsEntry)
	if err != nil {
		return 0, err
	}
	stages, stagesAddr, err := allocSlice[vkPipelineShaderStageCreateInfo](s, 2)
	if err != nil {
		return 0, err
	}
	stages[0] = vkPipelineShaderStageCreateInfo{
		sType:  vkStructureTypePipelineShaderStageCreateInfo,
		stage:  vkShaderStageVertexBit,
		module: vsMod,
		pName:  vsNameAddr,
	}
	stages[1] = vkPipelineShaderStageCreateInfo{
		sType:  vkStructureTypePipelineShaderStageCreateInfo,
		stage:  vkShaderStageFragmentBit,
		module: fsMod,
		pName:  fsNameAddr,
	}

	binding, bindingAddr, err := allocStruct[vkVertexInputBindingDescription](s)
	if err != nil {
		return 0, err
	}
	*binding = vkVertexInputBindingDescription{
		binding:   0,
		stride:    spec.strideBytes,
		inputRate: vkVertexInputRateInstance,
	}
	attrCount := int(spec.strideBytes / 16)
	attrs, attrsAddr, err := allocSlice[vkVertexInputAttributeDescription](s, attrCount)
	if err != nil {
		return 0, err
	}
	for i := range attrCount {
		attrs[i] = vkVertexInputAttributeDescription{
			location: uint32(i),
			binding:  0,
			format:   vkFormatR32G32B32A32Float,
			offset:   uint32(i * 16),
		}
	}
	vertexInput, vertexInputAddr, err := allocStruct[vkPipelineVertexInputStateCreateInfo](s)
	if err != nil {
		return 0, err
	}
	*vertexInput = vkPipelineVertexInputStateCreateInfo{
		sType:                           vkStructureTypePipelineVertexInputStateCreateInfo,
		vertexBindingDescriptionCount:   1,
		pVertexBindingDescriptions:      bindingAddr,
		vertexAttributeDescriptionCount: uint32(attrCount),
		pVertexAttributeDescriptions:    attrsAddr,
	}

	inputAsm, inputAsmAddr, err := allocStruct[vkPipelineInputAssemblyStateCreateInfo](s)
	if err != nil {
		return 0, err
	}
	*inputAsm = vkPipelineInputAssemblyStateCreateInfo{
		sType:    vkStructureTypePipelineInputAssemblyStateCreateInfo,
		topology: vkPrimitiveTopologyTriangleList,
	}

	vpState, vpStateAddr, err := allocStruct[vkPipelineViewportStateCreateInfo](s)
	if err != nil {
		return 0, err
	}
	*vpState = vkPipelineViewportStateCreateInfo{
		sType:         vkStructureTypePipelineViewportStateCreateInfo,
		viewportCount: 1,
		scissorCount:  1,
	}

	raster, rasterAddr, err := allocStruct[vkPipelineRasterizationStateCreateInfo](s)
	if err != nil {
		return 0, err
	}
	*raster = vkPipelineRasterizationStateCreateInfo{
		sType:       vkStructureTypePipelineRasterizationStateCreateInfo,
		polygonMode: vkPolygonModeFill,
		cullMode:    vkCullModeNone,
		frontFace:   vkFrontFaceClockwise,
		lineWidth:   1.0,
	}

	msaa, msaaAddr, err := allocStruct[vkPipelineMultisampleStateCreateInfo](s)
	if err != nil {
		return 0, err
	}
	*msaa = vkPipelineMultisampleStateCreateInfo{
		sType:                vkStructureTypePipelineMultisampleStateCreateInfo,
		rasterizationSamples: vkSampleCount1Bit,
	}

	srcFactor := vkBlendFactorSrcAlpha
	if spec.premultiplied {
		srcFactor = vkBlendFactorOne
	}
	blendAttach, blendAttachAddr, err := allocStruct[vkPipelineColorBlendAttachmentState](s)
	if err != nil {
		return 0, err
	}
	*blendAttach = vkPipelineColorBlendAttachmentState{
		blendEnable:         vkTrue,
		srcColorBlendFactor: srcFactor,
		dstColorBlendFactor: vkBlendFactorOneMinusSrcAlpha,
		colorBlendOp:        vkBlendOpAdd,
		srcAlphaBlendFactor: vkBlendFactorOne,
		dstAlphaBlendFactor: vkBlendFactorOneMinusSrcAlpha,
		alphaBlendOp:        vkBlendOpAdd,
		colorWriteMask:      vkColorComponentAll,
	}

	colorBlend, colorBlendAddr, err := allocStruct[vkPipelineColorBlendStateCreateInfo](s)
	if err != nil {
		return 0, err
	}
	*colorBlend = vkPipelineColorBlendStateCreateInfo{
		sType:           vkStructureTypePipelineColorBlendStateCreateInfo,
		attachmentCount: 1,
		pAttachments:    blendAttachAddr,
	}

	dynStates, dynStatesAddr, err := allocSlice[uint32](s, 2)
	if err != nil {
		return 0, err
	}
	dynStates[0] = vkDynamicStateViewport
	dynStates[1] = vkDynamicStateScissor
	dynState, dynStateAddr, err := allocStruct[vkPipelineDynamicStateCreateInfo](s)
	if err != nil {
		return 0, err
	}
	*dynState = vkPipelineDynamicStateCreateInfo{
		sType:             vkStructureTypePipelineDynamicStateCreateInfo,
		dynamicStateCount: 2,
		pDynamicStates:    dynStatesAddr,
	}

	gpInfo, gpInfoAddr, err := allocStruct[vkGraphicsPipelineCreateInfo](s)
	if err != nil {
		return 0, err
	}
	*gpInfo = vkGraphicsPipelineCreateInfo{
		sType:               vkStructureTypeGraphicsPipelineCreateInfo,
		stageCount:          2,
		pStages:             stagesAddr,
		pVertexInputState:   vertexInputAddr,
		pInputAssemblyState: inputAsmAddr,
		pViewportState:      vpStateAddr,
		pRasterizationState: rasterAddr,
		pMultisampleState:   msaaAddr,
		pColorBlendState:    colorBlendAddr,
		pDynamicState:       dynStateAddr,
		layout:              layout,
		renderPass:          renderPass,
		basePipelineIndex:   -1,
	}

	outPtr, outAddr, err := allocStruct[uint64](s)
	if err != nil {
		return 0, err
	}
	res, _, _ := purego.SyscallN(procs.createGraphicsPipelines, device, 0, 1, gpInfoAddr, 0, outAddr)
	if int32(res) != vkSuccess {
		return 0, fmt.Errorf("vkCreateGraphicsPipelines: VkResult %d", int32(res))
	}
	return *outPtr, nil
}
