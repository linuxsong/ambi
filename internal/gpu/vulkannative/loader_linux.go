//go:build linux && !android && (amd64 || arm64)

package vulkannative

import (
	"errors"
	"fmt"
	"sync"

	"github.com/ebitengine/purego"
)

const defaultVulkanLibName = "libvulkan.so.1"

type vkGlobalProcs struct {
	enumerateInstanceVersion             uintptr
	enumerateInstanceLayerProperties     uintptr
	enumerateInstanceExtensionProperties uintptr
	createInstance                       uintptr
}

type wsiInstanceExts struct {
	xlib                bool
	wayland             bool
	swapchainColorspace bool
}

func (w wsiInstanceExts) any() bool {
	return w.xlib || w.wayland
}

type vkInstanceProcs struct {
	destroyInstance                        uintptr
	enumeratePhysicalDevices               uintptr
	getPhysicalDeviceProperties            uintptr
	getPhysicalDeviceProperties2           uintptr
	getPhysicalDeviceFeatures2             uintptr
	getPhysicalDeviceMemoryProperties      uintptr
	getPhysicalDeviceQueueFamilyProps      uintptr
	enumerateDeviceExtensionProperties     uintptr
	getPhysicalDeviceFormatProperties      uintptr
	getPhysicalDeviceFormatProperties2     uintptr
	getPhysicalDeviceImageFormatProps2     uintptr
	createDevice                           uintptr
	getDeviceProcAddr                      uintptr
	createDebugUtilsMessengerEXT           uintptr
	destroyDebugUtilsMessengerEXT          uintptr
	destroySurfaceKHR                      uintptr
	getPhysicalDeviceSurfaceSupportKHR     uintptr
	getPhysicalDeviceSurfaceCapsKHR        uintptr
	getPhysicalDeviceSurfaceFormatsKHR     uintptr
	getPhysicalDeviceSurfaceModesKHR       uintptr
	createXlibSurfaceKHR                   uintptr
	createWaylandSurfaceKHR                uintptr
	getPhysicalDeviceWaylandPresSupportKHR uintptr
}

type vkDeviceProcs struct {
	destroyDevice                uintptr
	getDeviceQueue               uintptr
	queueSubmit                  uintptr
	queueWaitIdle                uintptr
	allocateMemory               uintptr
	freeMemory                   uintptr
	mapMemory                    uintptr
	unmapMemory                  uintptr
	flushMappedMemoryRanges      uintptr
	invalidateMappedMemoryRanges uintptr
	createBuffer                 uintptr
	destroyBuffer                uintptr
	getBufferMemoryRequirements2 uintptr
	bindBufferMemory             uintptr
	createImage                  uintptr
	destroyImage                 uintptr
	getImageMemoryRequirements2  uintptr
	bindImageMemory              uintptr
	createImageView              uintptr
	destroyImageView             uintptr
	createSampler                uintptr
	destroySampler               uintptr
	createShaderModule           uintptr
	destroyShaderModule          uintptr
	createDescriptorSetLayout    uintptr
	destroyDescriptorSetLayout   uintptr
	createPipelineLayout         uintptr
	destroyPipelineLayout        uintptr
	createDescriptorPool         uintptr
	destroyDescriptorPool        uintptr
	allocateDescriptorSets       uintptr
	freeDescriptorSets           uintptr
	updateDescriptorSets         uintptr
	createRenderPass             uintptr
	destroyRenderPass            uintptr
	createFramebuffer            uintptr
	destroyFramebuffer           uintptr
	createGraphicsPipelines      uintptr
	destroyPipeline              uintptr
	createFence                  uintptr
	destroyFence                 uintptr
	waitForFences                uintptr
	resetFences                  uintptr
	getFenceStatus               uintptr
	createSemaphore              uintptr
	destroySemaphore             uintptr
	waitSemaphores               uintptr
	signalSemaphore              uintptr
	getSemaphoreCounterValue     uintptr
	createCommandPool            uintptr
	destroyCommandPool           uintptr
	allocateCommandBuffers       uintptr
	freeCommandBuffers           uintptr
	beginCommandBuffer           uintptr
	endCommandBuffer             uintptr
	cmdPipelineBarrier           uintptr
	cmdCopyBufferToImage         uintptr
	cmdCopyImageToBuffer         uintptr
	cmdCopyImage                 uintptr
	cmdBeginRenderPass           uintptr
	cmdEndRenderPass             uintptr
	cmdBindPipeline              uintptr
	cmdBindDescriptorSets        uintptr
	cmdBindVertexBuffers         uintptr
	cmdSetViewport               uintptr
	cmdSetScissor                uintptr
	cmdDraw                      uintptr
	deviceWaitIdle               uintptr
	createSwapchainKHR           uintptr
	destroySwapchainKHR          uintptr
	getSwapchainImagesKHR        uintptr
	acquireNextImageKHR          uintptr
	queuePresentKHR              uintptr
}

type vkLoader struct {
	libHandle           uintptr
	getInstanceProcAddr uintptr
	global              vkGlobalProcs
}

type procEntry struct {
	name string
	dst  *uintptr
}

var (
	vkLoaderOnce       sync.Once
	vkDefaultLoader    *vkLoader
	vkDefaultLoaderErr error
)

func defaultVulkanLoader() (*vkLoader, error) {
	vkLoaderOnce.Do(func() {
		vkDefaultLoader, vkDefaultLoaderErr = loadVulkan(defaultVulkanLibName)
	})
	return vkDefaultLoader, vkDefaultLoaderErr
}

// loadVulkan opens libPath and resolves only the global Vulkan 1.2 entry points
// without touching the process-wide singleton so tests can probe error paths.
func loadVulkan(libPath string) (*vkLoader, error) {
	lib, err := purego.Dlopen(libPath, purego.RTLD_NOW|purego.RTLD_LOCAL)
	if err != nil {
		return nil, fmt.Errorf("vulkannative: dlopen %s: %w", libPath, err)
	}
	keepLib := false
	defer func() {
		if !keepLib {
			_ = purego.Dlclose(lib)
		}
	}()
	getInstProc, err := purego.Dlsym(lib, "vkGetInstanceProcAddr")
	if err != nil {
		return nil, fmt.Errorf("vulkannative: dlsym vkGetInstanceProcAddr in %s: %w", libPath, err)
	}
	s, err := newVKABIScratch(512)
	if err != nil {
		return nil, err
	}
	defer s.free()

	var global vkGlobalProcs
	entries := []procEntry{
		{"vkEnumerateInstanceVersion", &global.enumerateInstanceVersion},
		{"vkEnumerateInstanceLayerProperties", &global.enumerateInstanceLayerProperties},
		{"vkEnumerateInstanceExtensionProperties", &global.enumerateInstanceExtensionProperties},
		{"vkCreateInstance", &global.createInstance},
	}
	if err := resolveProcTable(getInstProc, 0, entries, s); err != nil {
		return nil, err
	}
	keepLib = true
	return &vkLoader{
		libHandle:           lib,
		getInstanceProcAddr: getInstProc,
		global:              global,
	}, nil
}

func resolveProcTable(getter, obj uintptr, entries []procEntry, s *vkABIScratch) error {
	for _, entry := range entries {
		nameAddr, err := s.writeCString(entry.name)
		if err != nil {
			return err
		}
		sym, _, _ := purego.SyscallN(getter, obj, nameAddr)
		if sym == 0 {
			return fmt.Errorf("vulkannative: missing Vulkan symbol %s", entry.name)
		}
		*entry.dst = sym
	}
	return nil
}

func loadInstanceProcsWith(getter, instance uintptr, enableValidation bool, wsi wsiInstanceExts, s *vkABIScratch) (vkInstanceProcs, error) {
	var p vkInstanceProcs
	required := []procEntry{
		{"vkDestroyInstance", &p.destroyInstance},
		{"vkEnumeratePhysicalDevices", &p.enumeratePhysicalDevices},
		{"vkGetPhysicalDeviceProperties", &p.getPhysicalDeviceProperties},
		{"vkGetPhysicalDeviceProperties2", &p.getPhysicalDeviceProperties2},
		{"vkGetPhysicalDeviceFeatures2", &p.getPhysicalDeviceFeatures2},
		{"vkGetPhysicalDeviceMemoryProperties", &p.getPhysicalDeviceMemoryProperties},
		{"vkGetPhysicalDeviceQueueFamilyProperties", &p.getPhysicalDeviceQueueFamilyProps},
		{"vkEnumerateDeviceExtensionProperties", &p.enumerateDeviceExtensionProperties},
		{"vkGetPhysicalDeviceFormatProperties", &p.getPhysicalDeviceFormatProperties},
		{"vkGetPhysicalDeviceFormatProperties2", &p.getPhysicalDeviceFormatProperties2},
		{"vkGetPhysicalDeviceImageFormatProperties2", &p.getPhysicalDeviceImageFormatProps2},
		{"vkCreateDevice", &p.createDevice},
		{"vkGetDeviceProcAddr", &p.getDeviceProcAddr},
	}
	if err := resolveProcTable(getter, instance, required, s); err != nil {
		return p, err
	}
	// Per the Vulkan Loader contract, extension functions return NULL when the
	// extension is not enabled on the instance.
	if enableValidation {
		debugEntries := []procEntry{
			{"vkCreateDebugUtilsMessengerEXT", &p.createDebugUtilsMessengerEXT},
			{"vkDestroyDebugUtilsMessengerEXT", &p.destroyDebugUtilsMessengerEXT},
		}
		if err := resolveProcTable(getter, instance, debugEntries, s); err != nil {
			return p, err
		}
	}
	if wsi.any() {
		wsiEntries := []procEntry{
			{"vkDestroySurfaceKHR", &p.destroySurfaceKHR},
			{"vkGetPhysicalDeviceSurfaceSupportKHR", &p.getPhysicalDeviceSurfaceSupportKHR},
			{"vkGetPhysicalDeviceSurfaceCapabilitiesKHR", &p.getPhysicalDeviceSurfaceCapsKHR},
			{"vkGetPhysicalDeviceSurfaceFormatsKHR", &p.getPhysicalDeviceSurfaceFormatsKHR},
			{"vkGetPhysicalDeviceSurfacePresentModesKHR", &p.getPhysicalDeviceSurfaceModesKHR},
		}
		if err := resolveProcTable(getter, instance, wsiEntries, s); err != nil {
			return p, err
		}
	}
	if wsi.xlib {
		xlibEntries := []procEntry{
			{"vkCreateXlibSurfaceKHR", &p.createXlibSurfaceKHR},
		}
		if err := resolveProcTable(getter, instance, xlibEntries, s); err != nil {
			return p, err
		}
	}
	if wsi.wayland {
		waylandEntries := []procEntry{
			{"vkCreateWaylandSurfaceKHR", &p.createWaylandSurfaceKHR},
			{"vkGetPhysicalDeviceWaylandPresentationSupportKHR", &p.getPhysicalDeviceWaylandPresSupportKHR},
		}
		if err := resolveProcTable(getter, instance, waylandEntries, s); err != nil {
			return p, err
		}
	}
	return p, nil
}

func loadDeviceProcsWith(getter, device uintptr, enableSwapchain bool, s *vkABIScratch) (vkDeviceProcs, error) {
	var p vkDeviceProcs
	entries := []procEntry{
		{"vkDestroyDevice", &p.destroyDevice},
		{"vkGetDeviceQueue", &p.getDeviceQueue},
		{"vkQueueSubmit", &p.queueSubmit},
		{"vkQueueWaitIdle", &p.queueWaitIdle},
		{"vkAllocateMemory", &p.allocateMemory},
		{"vkFreeMemory", &p.freeMemory},
		{"vkMapMemory", &p.mapMemory},
		{"vkUnmapMemory", &p.unmapMemory},
		{"vkFlushMappedMemoryRanges", &p.flushMappedMemoryRanges},
		{"vkInvalidateMappedMemoryRanges", &p.invalidateMappedMemoryRanges},
		{"vkCreateBuffer", &p.createBuffer},
		{"vkDestroyBuffer", &p.destroyBuffer},
		{"vkGetBufferMemoryRequirements2", &p.getBufferMemoryRequirements2},
		{"vkBindBufferMemory", &p.bindBufferMemory},
		{"vkCreateImage", &p.createImage},
		{"vkDestroyImage", &p.destroyImage},
		{"vkGetImageMemoryRequirements2", &p.getImageMemoryRequirements2},
		{"vkBindImageMemory", &p.bindImageMemory},
		{"vkCreateImageView", &p.createImageView},
		{"vkDestroyImageView", &p.destroyImageView},
		{"vkCreateSampler", &p.createSampler},
		{"vkDestroySampler", &p.destroySampler},
		{"vkCreateShaderModule", &p.createShaderModule},
		{"vkDestroyShaderModule", &p.destroyShaderModule},
		{"vkCreateDescriptorSetLayout", &p.createDescriptorSetLayout},
		{"vkDestroyDescriptorSetLayout", &p.destroyDescriptorSetLayout},
		{"vkCreatePipelineLayout", &p.createPipelineLayout},
		{"vkDestroyPipelineLayout", &p.destroyPipelineLayout},
		{"vkCreateDescriptorPool", &p.createDescriptorPool},
		{"vkDestroyDescriptorPool", &p.destroyDescriptorPool},
		{"vkAllocateDescriptorSets", &p.allocateDescriptorSets},
		{"vkFreeDescriptorSets", &p.freeDescriptorSets},
		{"vkUpdateDescriptorSets", &p.updateDescriptorSets},
		{"vkCreateRenderPass", &p.createRenderPass},
		{"vkDestroyRenderPass", &p.destroyRenderPass},
		{"vkCreateFramebuffer", &p.createFramebuffer},
		{"vkDestroyFramebuffer", &p.destroyFramebuffer},
		{"vkCreateGraphicsPipelines", &p.createGraphicsPipelines},
		{"vkDestroyPipeline", &p.destroyPipeline},
		{"vkCreateFence", &p.createFence},
		{"vkDestroyFence", &p.destroyFence},
		{"vkWaitForFences", &p.waitForFences},
		{"vkResetFences", &p.resetFences},
		{"vkGetFenceStatus", &p.getFenceStatus},
		{"vkCreateSemaphore", &p.createSemaphore},
		{"vkDestroySemaphore", &p.destroySemaphore},
		{"vkWaitSemaphores", &p.waitSemaphores},
		{"vkSignalSemaphore", &p.signalSemaphore},
		{"vkGetSemaphoreCounterValue", &p.getSemaphoreCounterValue},
		{"vkCreateCommandPool", &p.createCommandPool},
		{"vkDestroyCommandPool", &p.destroyCommandPool},
		{"vkAllocateCommandBuffers", &p.allocateCommandBuffers},
		{"vkFreeCommandBuffers", &p.freeCommandBuffers},
		{"vkBeginCommandBuffer", &p.beginCommandBuffer},
		{"vkEndCommandBuffer", &p.endCommandBuffer},
		{"vkCmdPipelineBarrier", &p.cmdPipelineBarrier},
		{"vkCmdCopyBufferToImage", &p.cmdCopyBufferToImage},
		{"vkCmdCopyImageToBuffer", &p.cmdCopyImageToBuffer},
		{"vkCmdCopyImage", &p.cmdCopyImage},
		{"vkCmdBeginRenderPass", &p.cmdBeginRenderPass},
		{"vkCmdEndRenderPass", &p.cmdEndRenderPass},
		{"vkCmdBindPipeline", &p.cmdBindPipeline},
		{"vkCmdBindDescriptorSets", &p.cmdBindDescriptorSets},
		{"vkCmdBindVertexBuffers", &p.cmdBindVertexBuffers},
		{"vkCmdSetViewport", &p.cmdSetViewport},
		{"vkCmdSetScissor", &p.cmdSetScissor},
		{"vkCmdDraw", &p.cmdDraw},
		{"vkDeviceWaitIdle", &p.deviceWaitIdle},
	}
	if err := resolveProcTable(getter, device, entries, s); err != nil {
		return p, err
	}
	if enableSwapchain {
		wsiEntries := []procEntry{
			{"vkCreateSwapchainKHR", &p.createSwapchainKHR},
			{"vkDestroySwapchainKHR", &p.destroySwapchainKHR},
			{"vkGetSwapchainImagesKHR", &p.getSwapchainImagesKHR},
			{"vkAcquireNextImageKHR", &p.acquireNextImageKHR},
			{"vkQueuePresentKHR", &p.queuePresentKHR},
		}
		if err := resolveProcTable(getter, device, wsiEntries, s); err != nil {
			return p, err
		}
	}
	return p, nil
}

type vkProbeAPI interface {
	enumerateInstanceVersion(outAddr uintptr) int32
	enumerateInstanceLayerProperties(countAddr, propsAddr uintptr) int32
	enumerateInstanceExtensionProperties(layerAddr, countAddr, propsAddr uintptr) int32
	createInstance(infoAddr, allocAddr, outInstanceAddr uintptr) int32
	// loadInstance must destroy instance and return a nil API on failure so
	// callers never invoke zero proc pointers or leak the handle.
	loadInstance(instance uintptr, enableValidation bool, wsi wsiInstanceExts, s *vkABIScratch) (vkInstanceAPI, error)
}

type vkInstanceAPI interface {
	destroyInstance(instance uintptr)
	createDebugUtilsMessengerEXT(instance, infoAddr, outAddr uintptr) int32
	destroyDebugUtilsMessengerEXT(instance uintptr, messenger uint64)
	destroySurfaceKHR(instance uintptr, surface uint64)
	getPhysicalDeviceSurfaceSupportKHR(phys uintptr, queueFamily uint32, surface uint64, outSupportedAddr uintptr) int32
	getPhysicalDeviceSurfaceCapabilitiesKHR(phys uintptr, surface uint64, outCapsAddr uintptr) int32
	getPhysicalDeviceSurfaceFormatsKHR(phys uintptr, surface uint64, countAddr, formatsAddr uintptr) int32
	getPhysicalDeviceSurfacePresentModesKHR(phys uintptr, surface uint64, countAddr, modesAddr uintptr) int32
	createXlibSurfaceKHR(instance, infoAddr, outSurfaceAddr uintptr) int32
	createWaylandSurfaceKHR(instance, infoAddr, outSurfaceAddr uintptr) int32
	getPhysicalDeviceWaylandPresentationSupportKHR(phys uintptr, queueFamily uint32, display uintptr) uint32
	enumeratePhysicalDevices(instance, countAddr, devsAddr uintptr) int32
	getPhysicalDeviceProperties(phys, propsAddr uintptr)
	getPhysicalDeviceProperties2(phys, props2Addr uintptr)
	getPhysicalDeviceFeatures2(phys, feats2Addr uintptr)
	getPhysicalDeviceMemoryProperties(phys, memPropsAddr uintptr)
	getPhysicalDeviceQueueFamilyProperties(phys, countAddr, propsAddr uintptr)
	enumerateDeviceExtensionProperties(phys, layerAddr, countAddr, propsAddr uintptr) int32
	getPhysicalDeviceFormatProperties(phys uintptr, format uint32, propsAddr uintptr)
	getPhysicalDeviceFormatProperties2(phys uintptr, format uint32, props2Addr uintptr)
	getPhysicalDeviceImageFormatProperties2(phys, infoAddr, propsAddr uintptr) int32
	createDevice(phys, infoAddr, outDevAddr uintptr) int32
	// loadDevice must destroy device and return a nil API on failure so callers
	// never invoke zero proc pointers or leak the handle.
	loadDevice(device uintptr, enableSwapchain bool, s *vkABIScratch) (vkDeviceAPI, error)
}

type vkDeviceAPI interface {
	destroyDevice(device uintptr)
	getDeviceQueue(device uintptr, family, index uint32, outQueueAddr uintptr)
	queueSubmit(queue uintptr, submitCount uint32, submitsAddr uintptr, fence uint64) int32
	queueWaitIdle(queue uintptr) int32
	allocateMemory(device, infoAddr, outMemAddr uintptr) int32
	freeMemory(device uintptr, mem uint64)
	mapMemory(device uintptr, mem, offset, size uint64, flags uint32, outDataAddr uintptr) int32
	unmapMemory(device uintptr, mem uint64)
	flushMappedMemoryRanges(device uintptr, count uint32, rangesAddr uintptr) int32
	invalidateMappedMemoryRanges(device uintptr, count uint32, rangesAddr uintptr) int32
	createBuffer(device, infoAddr, outBufAddr uintptr) int32
	destroyBuffer(device uintptr, buf uint64)
	getBufferMemoryRequirements2(device, infoAddr, reqAddr uintptr)
	bindBufferMemory(device uintptr, buf, mem, offset uint64) int32
	createImage(device, infoAddr, outImgAddr uintptr) int32
	destroyImage(device uintptr, img uint64)
	getImageMemoryRequirements2(device, infoAddr, reqAddr uintptr)
	bindImageMemory(device uintptr, img, mem, offset uint64) int32
	createImageView(device, infoAddr, outViewAddr uintptr) int32
	destroyImageView(device uintptr, view uint64)
	createSampler(device, infoAddr, outSamplerAddr uintptr) int32
	destroySampler(device uintptr, sampler uint64)
	createShaderModule(device, infoAddr, outModAddr uintptr) int32
	destroyShaderModule(device uintptr, mod uint64)
	createDescriptorSetLayout(device, infoAddr, outLayoutAddr uintptr) int32
	destroyDescriptorSetLayout(device uintptr, layout uint64)
	createPipelineLayout(device, infoAddr, outLayoutAddr uintptr) int32
	destroyPipelineLayout(device uintptr, layout uint64)
	createDescriptorPool(device, infoAddr, outPoolAddr uintptr) int32
	destroyDescriptorPool(device uintptr, pool uint64)
	allocateDescriptorSets(device, infoAddr, outSetsAddr uintptr) int32
	freeDescriptorSets(device uintptr, pool uint64, count uint32, setsAddr uintptr) int32
	updateDescriptorSets(device uintptr, writeCount uint32, writesAddr uintptr, copyCount uint32, copiesAddr uintptr)
	createRenderPass(device, infoAddr, outPassAddr uintptr) int32
	destroyRenderPass(device uintptr, pass uint64)
	createFramebuffer(device, infoAddr, outFBAddr uintptr) int32
	destroyFramebuffer(device uintptr, fb uint64)
	createGraphicsPipelines(device uintptr, cache uint64, count uint32, infosAddr, outPipesAddr uintptr) int32
	destroyPipeline(device uintptr, pipe uint64)
	createFence(device, infoAddr, outFenceAddr uintptr) int32
	destroyFence(device uintptr, fence uint64)
	waitForFences(device uintptr, count uint32, fencesAddr uintptr, waitAll uint32, timeout uint64) int32
	resetFences(device uintptr, count uint32, fencesAddr uintptr) int32
	getFenceStatus(device uintptr, fence uint64) int32
	createSemaphore(device, infoAddr, outSemAddr uintptr) int32
	destroySemaphore(device uintptr, sem uint64)
	waitSemaphores(device, waitInfoAddr uintptr, timeout uint64) int32
	signalSemaphore(device, signalInfoAddr uintptr) int32
	getSemaphoreCounterValue(device uintptr, sem uint64, outValAddr uintptr) int32
	createCommandPool(device, infoAddr, outPoolAddr uintptr) int32
	destroyCommandPool(device uintptr, pool uint64)
	allocateCommandBuffers(device, infoAddr, outCBAddr uintptr) int32
	freeCommandBuffers(device uintptr, pool uint64, count uint32, cbsAddr uintptr)
	beginCommandBuffer(cb, infoAddr uintptr) int32
	endCommandBuffer(cb uintptr) int32
	cmdPipelineBarrier(cb uintptr, srcStage, dstStage, depFlags, memCount uint32, memAddr uintptr, bufCount uint32, bufAddr uintptr, imgCount uint32, imgAddr uintptr)
	cmdCopyBufferToImage(cb uintptr, srcBuf, dstImg uint64, dstLayout, regionCount uint32, regionsAddr uintptr)
	cmdCopyImageToBuffer(cb uintptr, srcImg uint64, srcLayout uint32, dstBuf uint64, regionCount uint32, regionsAddr uintptr)
	cmdCopyImage(cb uintptr, srcImg uint64, srcLayout uint32, dstImg uint64, dstLayout, regionCount uint32, regionsAddr uintptr)
	cmdBeginRenderPass(cb, beginInfoAddr uintptr, contents uint32)
	cmdEndRenderPass(cb uintptr)
	cmdBindPipeline(cb uintptr, bindPoint uint32, pipe uint64)
	cmdBindDescriptorSets(cb uintptr, bindPoint uint32, layout uint64, firstSet, setCount uint32, setsAddr uintptr, dynCount uint32, dynAddr uintptr)
	cmdBindVertexBuffers(cb uintptr, firstBinding, bindingCount uint32, buffersAddr, offsetsAddr uintptr)
	cmdSetViewport(cb uintptr, firstViewport, count uint32, viewportsAddr uintptr)
	cmdSetScissor(cb uintptr, firstScissor, count uint32, scissorsAddr uintptr)
	cmdDraw(cb uintptr, vertexCount, instanceCount, firstVertex, firstInstance uint32)
	deviceWaitIdle(device uintptr) int32
	createSwapchainKHR(device, infoAddr, outSwapchainAddr uintptr) int32
	destroySwapchainKHR(device uintptr, swapchain uint64)
	getSwapchainImagesKHR(device uintptr, swapchain uint64, countAddr, imagesAddr uintptr) int32
	acquireNextImageKHR(device uintptr, swapchain, timeout, sem, fence uint64, outImageIndexAddr uintptr) int32
	queuePresentKHR(queue, presentInfoAddr uintptr) int32
}

type realVKProbeAPI struct {
	loader *vkLoader
}

func (a realVKProbeAPI) enumerateInstanceVersion(outAddr uintptr) int32 {
	r, _, _ := purego.SyscallN(a.loader.global.enumerateInstanceVersion, outAddr)
	return int32(r)
}

func (a realVKProbeAPI) enumerateInstanceLayerProperties(countAddr, propsAddr uintptr) int32 {
	r, _, _ := purego.SyscallN(a.loader.global.enumerateInstanceLayerProperties, countAddr, propsAddr)
	return int32(r)
}

func (a realVKProbeAPI) enumerateInstanceExtensionProperties(layerAddr, countAddr, propsAddr uintptr) int32 {
	r, _, _ := purego.SyscallN(a.loader.global.enumerateInstanceExtensionProperties, layerAddr, countAddr, propsAddr)
	return int32(r)
}

func (a realVKProbeAPI) createInstance(infoAddr, allocAddr, outInstanceAddr uintptr) int32 {
	r, _, _ := purego.SyscallN(a.loader.global.createInstance, infoAddr, allocAddr, outInstanceAddr)
	return int32(r)
}

func (a realVKProbeAPI) loadInstance(instance uintptr, enableValidation bool, wsi wsiInstanceExts, s *vkABIScratch) (vkInstanceAPI, error) {
	if instance == 0 {
		return nil, errors.New("vulkannative: null VkInstance")
	}
	procs, err := loadInstanceProcsWith(a.loader.getInstanceProcAddr, instance, enableValidation, wsi, s)
	if err != nil {
		if procs.destroyInstance != 0 {
			_, _, _ = purego.SyscallN(procs.destroyInstance, instance, 0)
		}
		return nil, err
	}
	return realVKInstanceAPI{procs: procs}, nil
}

type realVKInstanceAPI struct {
	procs vkInstanceProcs
}

func (a realVKInstanceAPI) destroyInstance(instance uintptr) {
	_, _, _ = purego.SyscallN(a.procs.destroyInstance, instance, 0)
}

func (a realVKInstanceAPI) createDebugUtilsMessengerEXT(instance, infoAddr, outAddr uintptr) int32 {
	r, _, _ := purego.SyscallN(a.procs.createDebugUtilsMessengerEXT, instance, infoAddr, 0, outAddr)
	return int32(r)
}

func (a realVKInstanceAPI) destroyDebugUtilsMessengerEXT(instance uintptr, messenger uint64) {
	_, _, _ = purego.SyscallN(a.procs.destroyDebugUtilsMessengerEXT, instance, uintptr(messenger), 0)
}

func (a realVKInstanceAPI) destroySurfaceKHR(instance uintptr, surface uint64) {
	_, _, _ = purego.SyscallN(a.procs.destroySurfaceKHR, instance, uintptr(surface), 0)
}

func (a realVKInstanceAPI) getPhysicalDeviceSurfaceSupportKHR(phys uintptr, queueFamily uint32, surface uint64, outSupportedAddr uintptr) int32 {
	r, _, _ := purego.SyscallN(a.procs.getPhysicalDeviceSurfaceSupportKHR, phys, uintptr(queueFamily), uintptr(surface), outSupportedAddr)
	return int32(r)
}

func (a realVKInstanceAPI) getPhysicalDeviceSurfaceCapabilitiesKHR(phys uintptr, surface uint64, outCapsAddr uintptr) int32 {
	r, _, _ := purego.SyscallN(a.procs.getPhysicalDeviceSurfaceCapsKHR, phys, uintptr(surface), outCapsAddr)
	return int32(r)
}

func (a realVKInstanceAPI) getPhysicalDeviceSurfaceFormatsKHR(phys uintptr, surface uint64, countAddr, formatsAddr uintptr) int32 {
	r, _, _ := purego.SyscallN(a.procs.getPhysicalDeviceSurfaceFormatsKHR, phys, uintptr(surface), countAddr, formatsAddr)
	return int32(r)
}

func (a realVKInstanceAPI) getPhysicalDeviceSurfacePresentModesKHR(phys uintptr, surface uint64, countAddr, modesAddr uintptr) int32 {
	r, _, _ := purego.SyscallN(a.procs.getPhysicalDeviceSurfaceModesKHR, phys, uintptr(surface), countAddr, modesAddr)
	return int32(r)
}

func (a realVKInstanceAPI) createXlibSurfaceKHR(instance, infoAddr, outSurfaceAddr uintptr) int32 {
	r, _, _ := purego.SyscallN(a.procs.createXlibSurfaceKHR, instance, infoAddr, 0, outSurfaceAddr)
	return int32(r)
}

func (a realVKInstanceAPI) createWaylandSurfaceKHR(instance, infoAddr, outSurfaceAddr uintptr) int32 {
	r, _, _ := purego.SyscallN(a.procs.createWaylandSurfaceKHR, instance, infoAddr, 0, outSurfaceAddr)
	return int32(r)
}

func (a realVKInstanceAPI) getPhysicalDeviceWaylandPresentationSupportKHR(phys uintptr, queueFamily uint32, display uintptr) uint32 {
	r, _, _ := purego.SyscallN(a.procs.getPhysicalDeviceWaylandPresSupportKHR, phys, uintptr(queueFamily), display)
	return uint32(r)
}

func (a realVKInstanceAPI) enumeratePhysicalDevices(instance, countAddr, devsAddr uintptr) int32 {
	r, _, _ := purego.SyscallN(a.procs.enumeratePhysicalDevices, instance, countAddr, devsAddr)
	return int32(r)
}

func (a realVKInstanceAPI) getPhysicalDeviceProperties(phys, propsAddr uintptr) {
	_, _, _ = purego.SyscallN(a.procs.getPhysicalDeviceProperties, phys, propsAddr)
}

func (a realVKInstanceAPI) getPhysicalDeviceProperties2(phys, props2Addr uintptr) {
	_, _, _ = purego.SyscallN(a.procs.getPhysicalDeviceProperties2, phys, props2Addr)
}

func (a realVKInstanceAPI) getPhysicalDeviceFeatures2(phys, feats2Addr uintptr) {
	_, _, _ = purego.SyscallN(a.procs.getPhysicalDeviceFeatures2, phys, feats2Addr)
}

func (a realVKInstanceAPI) getPhysicalDeviceMemoryProperties(phys, memPropsAddr uintptr) {
	_, _, _ = purego.SyscallN(a.procs.getPhysicalDeviceMemoryProperties, phys, memPropsAddr)
}

func (a realVKInstanceAPI) getPhysicalDeviceQueueFamilyProperties(phys, countAddr, propsAddr uintptr) {
	_, _, _ = purego.SyscallN(a.procs.getPhysicalDeviceQueueFamilyProps, phys, countAddr, propsAddr)
}

func (a realVKInstanceAPI) enumerateDeviceExtensionProperties(phys, layerAddr, countAddr, propsAddr uintptr) int32 {
	r, _, _ := purego.SyscallN(a.procs.enumerateDeviceExtensionProperties, phys, layerAddr, countAddr, propsAddr)
	return int32(r)
}

func (a realVKInstanceAPI) getPhysicalDeviceFormatProperties(phys uintptr, format uint32, propsAddr uintptr) {
	_, _, _ = purego.SyscallN(a.procs.getPhysicalDeviceFormatProperties, phys, uintptr(format), propsAddr)
}

func (a realVKInstanceAPI) getPhysicalDeviceFormatProperties2(phys uintptr, format uint32, props2Addr uintptr) {
	_, _, _ = purego.SyscallN(a.procs.getPhysicalDeviceFormatProperties2, phys, uintptr(format), props2Addr)
}

func (a realVKInstanceAPI) getPhysicalDeviceImageFormatProperties2(phys, infoAddr, propsAddr uintptr) int32 {
	r, _, _ := purego.SyscallN(a.procs.getPhysicalDeviceImageFormatProps2, phys, infoAddr, propsAddr)
	return int32(r)
}

func (a realVKInstanceAPI) createDevice(phys, infoAddr, outDevAddr uintptr) int32 {
	r, _, _ := purego.SyscallN(a.procs.createDevice, phys, infoAddr, 0, outDevAddr)
	return int32(r)
}

func (a realVKInstanceAPI) loadDevice(device uintptr, enableSwapchain bool, s *vkABIScratch) (vkDeviceAPI, error) {
	if device == 0 {
		return nil, errors.New("vulkannative: null VkDevice")
	}
	procs, err := loadDeviceProcsWith(a.procs.getDeviceProcAddr, device, enableSwapchain, s)
	if err != nil {
		if procs.destroyDevice != 0 {
			_, _, _ = purego.SyscallN(procs.destroyDevice, device, 0)
		}
		return nil, err
	}
	return realVKDeviceAPI{procs: procs}, nil
}

type realVKDeviceAPI struct {
	procs vkDeviceProcs
}

func (a realVKDeviceAPI) destroyDevice(device uintptr) {
	_, _, _ = purego.SyscallN(a.procs.destroyDevice, device, 0)
}

func (a realVKDeviceAPI) getDeviceQueue(device uintptr, family, index uint32, outQueueAddr uintptr) {
	_, _, _ = purego.SyscallN(a.procs.getDeviceQueue, device, uintptr(family), uintptr(index), outQueueAddr)
}

func (a realVKDeviceAPI) queueSubmit(queue uintptr, submitCount uint32, submitsAddr uintptr, fence uint64) int32 {
	r, _, _ := purego.SyscallN(a.procs.queueSubmit, queue, uintptr(submitCount), submitsAddr, uintptr(fence))
	return int32(r)
}

func (a realVKDeviceAPI) queueWaitIdle(queue uintptr) int32 {
	r, _, _ := purego.SyscallN(a.procs.queueWaitIdle, queue)
	return int32(r)
}

func (a realVKDeviceAPI) allocateMemory(device, infoAddr, outMemAddr uintptr) int32 {
	r, _, _ := purego.SyscallN(a.procs.allocateMemory, device, infoAddr, 0, outMemAddr)
	return int32(r)
}

func (a realVKDeviceAPI) freeMemory(device uintptr, mem uint64) {
	_, _, _ = purego.SyscallN(a.procs.freeMemory, device, uintptr(mem), 0)
}

func (a realVKDeviceAPI) mapMemory(device uintptr, mem, offset, size uint64, flags uint32, outDataAddr uintptr) int32 {
	r, _, _ := purego.SyscallN(a.procs.mapMemory, device, uintptr(mem), uintptr(offset), uintptr(size), uintptr(flags), outDataAddr)
	return int32(r)
}

func (a realVKDeviceAPI) unmapMemory(device uintptr, mem uint64) {
	_, _, _ = purego.SyscallN(a.procs.unmapMemory, device, uintptr(mem))
}

func (a realVKDeviceAPI) flushMappedMemoryRanges(device uintptr, count uint32, rangesAddr uintptr) int32 {
	r, _, _ := purego.SyscallN(a.procs.flushMappedMemoryRanges, device, uintptr(count), rangesAddr)
	return int32(r)
}

func (a realVKDeviceAPI) invalidateMappedMemoryRanges(device uintptr, count uint32, rangesAddr uintptr) int32 {
	r, _, _ := purego.SyscallN(a.procs.invalidateMappedMemoryRanges, device, uintptr(count), rangesAddr)
	return int32(r)
}

func (a realVKDeviceAPI) createBuffer(device, infoAddr, outBufAddr uintptr) int32 {
	r, _, _ := purego.SyscallN(a.procs.createBuffer, device, infoAddr, 0, outBufAddr)
	return int32(r)
}

func (a realVKDeviceAPI) destroyBuffer(device uintptr, buf uint64) {
	_, _, _ = purego.SyscallN(a.procs.destroyBuffer, device, uintptr(buf), 0)
}

func (a realVKDeviceAPI) getBufferMemoryRequirements2(device, infoAddr, reqAddr uintptr) {
	_, _, _ = purego.SyscallN(a.procs.getBufferMemoryRequirements2, device, infoAddr, reqAddr)
}

func (a realVKDeviceAPI) bindBufferMemory(device uintptr, buf, mem, offset uint64) int32 {
	r, _, _ := purego.SyscallN(a.procs.bindBufferMemory, device, uintptr(buf), uintptr(mem), uintptr(offset))
	return int32(r)
}

func (a realVKDeviceAPI) createImage(device, infoAddr, outImgAddr uintptr) int32 {
	r, _, _ := purego.SyscallN(a.procs.createImage, device, infoAddr, 0, outImgAddr)
	return int32(r)
}

func (a realVKDeviceAPI) destroyImage(device uintptr, img uint64) {
	_, _, _ = purego.SyscallN(a.procs.destroyImage, device, uintptr(img), 0)
}

func (a realVKDeviceAPI) getImageMemoryRequirements2(device, infoAddr, reqAddr uintptr) {
	_, _, _ = purego.SyscallN(a.procs.getImageMemoryRequirements2, device, infoAddr, reqAddr)
}

func (a realVKDeviceAPI) bindImageMemory(device uintptr, img, mem, offset uint64) int32 {
	r, _, _ := purego.SyscallN(a.procs.bindImageMemory, device, uintptr(img), uintptr(mem), uintptr(offset))
	return int32(r)
}

func (a realVKDeviceAPI) createImageView(device, infoAddr, outViewAddr uintptr) int32 {
	r, _, _ := purego.SyscallN(a.procs.createImageView, device, infoAddr, 0, outViewAddr)
	return int32(r)
}

func (a realVKDeviceAPI) destroyImageView(device uintptr, view uint64) {
	_, _, _ = purego.SyscallN(a.procs.destroyImageView, device, uintptr(view), 0)
}

func (a realVKDeviceAPI) createSampler(device, infoAddr, outSamplerAddr uintptr) int32 {
	r, _, _ := purego.SyscallN(a.procs.createSampler, device, infoAddr, 0, outSamplerAddr)
	return int32(r)
}

func (a realVKDeviceAPI) destroySampler(device uintptr, sampler uint64) {
	_, _, _ = purego.SyscallN(a.procs.destroySampler, device, uintptr(sampler), 0)
}

func (a realVKDeviceAPI) createShaderModule(device, infoAddr, outModAddr uintptr) int32 {
	r, _, _ := purego.SyscallN(a.procs.createShaderModule, device, infoAddr, 0, outModAddr)
	return int32(r)
}

func (a realVKDeviceAPI) destroyShaderModule(device uintptr, mod uint64) {
	_, _, _ = purego.SyscallN(a.procs.destroyShaderModule, device, uintptr(mod), 0)
}

func (a realVKDeviceAPI) createDescriptorSetLayout(device, infoAddr, outLayoutAddr uintptr) int32 {
	r, _, _ := purego.SyscallN(a.procs.createDescriptorSetLayout, device, infoAddr, 0, outLayoutAddr)
	return int32(r)
}

func (a realVKDeviceAPI) destroyDescriptorSetLayout(device uintptr, layout uint64) {
	_, _, _ = purego.SyscallN(a.procs.destroyDescriptorSetLayout, device, uintptr(layout), 0)
}

func (a realVKDeviceAPI) createPipelineLayout(device, infoAddr, outLayoutAddr uintptr) int32 {
	r, _, _ := purego.SyscallN(a.procs.createPipelineLayout, device, infoAddr, 0, outLayoutAddr)
	return int32(r)
}

func (a realVKDeviceAPI) destroyPipelineLayout(device uintptr, layout uint64) {
	_, _, _ = purego.SyscallN(a.procs.destroyPipelineLayout, device, uintptr(layout), 0)
}

func (a realVKDeviceAPI) createDescriptorPool(device, infoAddr, outPoolAddr uintptr) int32 {
	r, _, _ := purego.SyscallN(a.procs.createDescriptorPool, device, infoAddr, 0, outPoolAddr)
	return int32(r)
}

func (a realVKDeviceAPI) destroyDescriptorPool(device uintptr, pool uint64) {
	_, _, _ = purego.SyscallN(a.procs.destroyDescriptorPool, device, uintptr(pool), 0)
}

func (a realVKDeviceAPI) allocateDescriptorSets(device, infoAddr, outSetsAddr uintptr) int32 {
	r, _, _ := purego.SyscallN(a.procs.allocateDescriptorSets, device, infoAddr, outSetsAddr)
	return int32(r)
}

func (a realVKDeviceAPI) freeDescriptorSets(device uintptr, pool uint64, count uint32, setsAddr uintptr) int32 {
	r, _, _ := purego.SyscallN(a.procs.freeDescriptorSets, device, uintptr(pool), uintptr(count), setsAddr)
	return int32(r)
}

func (a realVKDeviceAPI) updateDescriptorSets(device uintptr, writeCount uint32, writesAddr uintptr, copyCount uint32, copiesAddr uintptr) {
	_, _, _ = purego.SyscallN(a.procs.updateDescriptorSets, device, uintptr(writeCount), writesAddr, uintptr(copyCount), copiesAddr)
}

func (a realVKDeviceAPI) createRenderPass(device, infoAddr, outPassAddr uintptr) int32 {
	r, _, _ := purego.SyscallN(a.procs.createRenderPass, device, infoAddr, 0, outPassAddr)
	return int32(r)
}

func (a realVKDeviceAPI) destroyRenderPass(device uintptr, pass uint64) {
	_, _, _ = purego.SyscallN(a.procs.destroyRenderPass, device, uintptr(pass), 0)
}

func (a realVKDeviceAPI) createFramebuffer(device, infoAddr, outFBAddr uintptr) int32 {
	r, _, _ := purego.SyscallN(a.procs.createFramebuffer, device, infoAddr, 0, outFBAddr)
	return int32(r)
}

func (a realVKDeviceAPI) destroyFramebuffer(device uintptr, fb uint64) {
	_, _, _ = purego.SyscallN(a.procs.destroyFramebuffer, device, uintptr(fb), 0)
}

func (a realVKDeviceAPI) createGraphicsPipelines(device uintptr, cache uint64, count uint32, infosAddr, outPipesAddr uintptr) int32 {
	r, _, _ := purego.SyscallN(a.procs.createGraphicsPipelines, device, uintptr(cache), uintptr(count), infosAddr, 0, outPipesAddr)
	return int32(r)
}

func (a realVKDeviceAPI) destroyPipeline(device uintptr, pipe uint64) {
	_, _, _ = purego.SyscallN(a.procs.destroyPipeline, device, uintptr(pipe), 0)
}

func (a realVKDeviceAPI) createFence(device, infoAddr, outFenceAddr uintptr) int32 {
	r, _, _ := purego.SyscallN(a.procs.createFence, device, infoAddr, 0, outFenceAddr)
	return int32(r)
}

func (a realVKDeviceAPI) destroyFence(device uintptr, fence uint64) {
	_, _, _ = purego.SyscallN(a.procs.destroyFence, device, uintptr(fence), 0)
}

func (a realVKDeviceAPI) waitForFences(device uintptr, count uint32, fencesAddr uintptr, waitAll uint32, timeout uint64) int32 {
	r, _, _ := purego.SyscallN(a.procs.waitForFences, device, uintptr(count), fencesAddr, uintptr(waitAll), uintptr(timeout))
	return int32(r)
}

func (a realVKDeviceAPI) resetFences(device uintptr, count uint32, fencesAddr uintptr) int32 {
	r, _, _ := purego.SyscallN(a.procs.resetFences, device, uintptr(count), fencesAddr)
	return int32(r)
}

func (a realVKDeviceAPI) getFenceStatus(device uintptr, fence uint64) int32 {
	r, _, _ := purego.SyscallN(a.procs.getFenceStatus, device, uintptr(fence))
	return int32(r)
}

func (a realVKDeviceAPI) createSemaphore(device, infoAddr, outSemAddr uintptr) int32 {
	r, _, _ := purego.SyscallN(a.procs.createSemaphore, device, infoAddr, 0, outSemAddr)
	return int32(r)
}

func (a realVKDeviceAPI) destroySemaphore(device uintptr, sem uint64) {
	_, _, _ = purego.SyscallN(a.procs.destroySemaphore, device, uintptr(sem), 0)
}

func (a realVKDeviceAPI) waitSemaphores(device, waitInfoAddr uintptr, timeout uint64) int32 {
	r, _, _ := purego.SyscallN(a.procs.waitSemaphores, device, waitInfoAddr, uintptr(timeout))
	return int32(r)
}

func (a realVKDeviceAPI) signalSemaphore(device, signalInfoAddr uintptr) int32 {
	r, _, _ := purego.SyscallN(a.procs.signalSemaphore, device, signalInfoAddr)
	return int32(r)
}

func (a realVKDeviceAPI) getSemaphoreCounterValue(device uintptr, sem uint64, outValAddr uintptr) int32 {
	r, _, _ := purego.SyscallN(a.procs.getSemaphoreCounterValue, device, uintptr(sem), outValAddr)
	return int32(r)
}

func (a realVKDeviceAPI) createCommandPool(device, infoAddr, outPoolAddr uintptr) int32 {
	r, _, _ := purego.SyscallN(a.procs.createCommandPool, device, infoAddr, 0, outPoolAddr)
	return int32(r)
}

func (a realVKDeviceAPI) destroyCommandPool(device uintptr, pool uint64) {
	_, _, _ = purego.SyscallN(a.procs.destroyCommandPool, device, uintptr(pool), 0)
}

func (a realVKDeviceAPI) allocateCommandBuffers(device, infoAddr, outCBAddr uintptr) int32 {
	r, _, _ := purego.SyscallN(a.procs.allocateCommandBuffers, device, infoAddr, outCBAddr)
	return int32(r)
}

func (a realVKDeviceAPI) freeCommandBuffers(device uintptr, pool uint64, count uint32, cbsAddr uintptr) {
	_, _, _ = purego.SyscallN(a.procs.freeCommandBuffers, device, uintptr(pool), uintptr(count), cbsAddr)
}

func (a realVKDeviceAPI) beginCommandBuffer(cb, infoAddr uintptr) int32 {
	r, _, _ := purego.SyscallN(a.procs.beginCommandBuffer, cb, infoAddr)
	return int32(r)
}

func (a realVKDeviceAPI) endCommandBuffer(cb uintptr) int32 {
	r, _, _ := purego.SyscallN(a.procs.endCommandBuffer, cb)
	return int32(r)
}

func (a realVKDeviceAPI) cmdPipelineBarrier(cb uintptr, srcStage, dstStage, depFlags, memCount uint32, memAddr uintptr, bufCount uint32, bufAddr uintptr, imgCount uint32, imgAddr uintptr) {
	_, _, _ = purego.SyscallN(
		a.procs.cmdPipelineBarrier,
		cb,
		uintptr(srcStage),
		uintptr(dstStage),
		uintptr(depFlags),
		uintptr(memCount),
		memAddr,
		uintptr(bufCount),
		bufAddr,
		uintptr(imgCount),
		imgAddr,
	)
}

func (a realVKDeviceAPI) cmdCopyBufferToImage(cb uintptr, srcBuf, dstImg uint64, dstLayout, regionCount uint32, regionsAddr uintptr) {
	_, _, _ = purego.SyscallN(a.procs.cmdCopyBufferToImage, cb, uintptr(srcBuf), uintptr(dstImg), uintptr(dstLayout), uintptr(regionCount), regionsAddr)
}

func (a realVKDeviceAPI) cmdCopyImageToBuffer(cb uintptr, srcImg uint64, srcLayout uint32, dstBuf uint64, regionCount uint32, regionsAddr uintptr) {
	_, _, _ = purego.SyscallN(a.procs.cmdCopyImageToBuffer, cb, uintptr(srcImg), uintptr(srcLayout), uintptr(dstBuf), uintptr(regionCount), regionsAddr)
}

func (a realVKDeviceAPI) cmdCopyImage(cb uintptr, srcImg uint64, srcLayout uint32, dstImg uint64, dstLayout, regionCount uint32, regionsAddr uintptr) {
	_, _, _ = purego.SyscallN(a.procs.cmdCopyImage, cb, uintptr(srcImg), uintptr(srcLayout), uintptr(dstImg), uintptr(dstLayout), uintptr(regionCount), regionsAddr)
}

func (a realVKDeviceAPI) cmdBeginRenderPass(cb, beginInfoAddr uintptr, contents uint32) {
	_, _, _ = purego.SyscallN(a.procs.cmdBeginRenderPass, cb, beginInfoAddr, uintptr(contents))
}

func (a realVKDeviceAPI) cmdEndRenderPass(cb uintptr) {
	_, _, _ = purego.SyscallN(a.procs.cmdEndRenderPass, cb)
}

func (a realVKDeviceAPI) cmdBindPipeline(cb uintptr, bindPoint uint32, pipe uint64) {
	_, _, _ = purego.SyscallN(a.procs.cmdBindPipeline, cb, uintptr(bindPoint), uintptr(pipe))
}

func (a realVKDeviceAPI) cmdBindDescriptorSets(cb uintptr, bindPoint uint32, layout uint64, firstSet, setCount uint32, setsAddr uintptr, dynCount uint32, dynAddr uintptr) {
	_, _, _ = purego.SyscallN(a.procs.cmdBindDescriptorSets, cb, uintptr(bindPoint), uintptr(layout), uintptr(firstSet), uintptr(setCount), setsAddr, uintptr(dynCount), dynAddr)
}

func (a realVKDeviceAPI) cmdBindVertexBuffers(cb uintptr, firstBinding, bindingCount uint32, buffersAddr, offsetsAddr uintptr) {
	_, _, _ = purego.SyscallN(a.procs.cmdBindVertexBuffers, cb, uintptr(firstBinding), uintptr(bindingCount), buffersAddr, offsetsAddr)
}

func (a realVKDeviceAPI) cmdSetViewport(cb uintptr, firstViewport, count uint32, viewportsAddr uintptr) {
	_, _, _ = purego.SyscallN(a.procs.cmdSetViewport, cb, uintptr(firstViewport), uintptr(count), viewportsAddr)
}

func (a realVKDeviceAPI) cmdSetScissor(cb uintptr, firstScissor, count uint32, scissorsAddr uintptr) {
	_, _, _ = purego.SyscallN(a.procs.cmdSetScissor, cb, uintptr(firstScissor), uintptr(count), scissorsAddr)
}

func (a realVKDeviceAPI) cmdDraw(cb uintptr, vertexCount, instanceCount, firstVertex, firstInstance uint32) {
	_, _, _ = purego.SyscallN(a.procs.cmdDraw, cb, uintptr(vertexCount), uintptr(instanceCount), uintptr(firstVertex), uintptr(firstInstance))
}

func (a realVKDeviceAPI) deviceWaitIdle(device uintptr) int32 {
	r, _, _ := purego.SyscallN(a.procs.deviceWaitIdle, device)
	return int32(r)
}

func (a realVKDeviceAPI) createSwapchainKHR(device, infoAddr, outSwapchainAddr uintptr) int32 {
	r, _, _ := purego.SyscallN(a.procs.createSwapchainKHR, device, infoAddr, 0, outSwapchainAddr)
	return int32(r)
}

func (a realVKDeviceAPI) destroySwapchainKHR(device uintptr, swapchain uint64) {
	_, _, _ = purego.SyscallN(a.procs.destroySwapchainKHR, device, uintptr(swapchain), 0)
}

func (a realVKDeviceAPI) getSwapchainImagesKHR(device uintptr, swapchain uint64, countAddr, imagesAddr uintptr) int32 {
	r, _, _ := purego.SyscallN(a.procs.getSwapchainImagesKHR, device, uintptr(swapchain), countAddr, imagesAddr)
	return int32(r)
}

func (a realVKDeviceAPI) acquireNextImageKHR(device uintptr, swapchain, timeout, sem, fence uint64, outImageIndexAddr uintptr) int32 {
	r, _, _ := purego.SyscallN(a.procs.acquireNextImageKHR, device, uintptr(swapchain), uintptr(timeout), uintptr(sem), uintptr(fence), outImageIndexAddr)
	return int32(r)
}

func (a realVKDeviceAPI) queuePresentKHR(queue, presentInfoAddr uintptr) int32 {
	r, _, _ := purego.SyscallN(a.procs.queuePresentKHR, queue, presentInfoAddr)
	return int32(r)
}
