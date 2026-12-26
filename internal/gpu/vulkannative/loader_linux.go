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

type vkInstanceProcs struct {
	destroyInstance                    uintptr
	enumeratePhysicalDevices           uintptr
	getPhysicalDeviceProperties        uintptr
	getPhysicalDeviceProperties2       uintptr
	getPhysicalDeviceFeatures2         uintptr
	getPhysicalDeviceMemoryProperties  uintptr
	getPhysicalDeviceQueueFamilyProps  uintptr
	enumerateDeviceExtensionProperties uintptr
	getPhysicalDeviceFormatProperties  uintptr
	getPhysicalDeviceFormatProperties2 uintptr
	getPhysicalDeviceImageFormatProps2 uintptr
	createDevice                       uintptr
	getDeviceProcAddr                  uintptr
	createDebugUtilsMessengerEXT       uintptr
	destroyDebugUtilsMessengerEXT      uintptr
}

type vkDeviceProcs struct {
	destroyDevice                uintptr
	getDeviceQueue               uintptr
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
	createCommandPool            uintptr
	destroyCommandPool           uintptr
	allocateCommandBuffers       uintptr
	beginCommandBuffer           uintptr
	endCommandBuffer             uintptr
	cmdPipelineBarrier           uintptr
	deviceWaitIdle               uintptr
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

func loadInstanceProcsWith(getter, instance uintptr, enableValidation bool, s *vkABIScratch) (vkInstanceProcs, error) {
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
	return p, nil
}

func loadDeviceProcsWith(getter, device uintptr, s *vkABIScratch) (vkDeviceProcs, error) {
	var p vkDeviceProcs
	entries := []procEntry{
		{"vkDestroyDevice", &p.destroyDevice},
		{"vkGetDeviceQueue", &p.getDeviceQueue},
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
		{"vkCreateCommandPool", &p.createCommandPool},
		{"vkDestroyCommandPool", &p.destroyCommandPool},
		{"vkAllocateCommandBuffers", &p.allocateCommandBuffers},
		{"vkBeginCommandBuffer", &p.beginCommandBuffer},
		{"vkEndCommandBuffer", &p.endCommandBuffer},
		{"vkCmdPipelineBarrier", &p.cmdPipelineBarrier},
		{"vkDeviceWaitIdle", &p.deviceWaitIdle},
	}
	if err := resolveProcTable(getter, device, entries, s); err != nil {
		return p, err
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
	loadInstance(instance uintptr, enableValidation bool, s *vkABIScratch) (vkInstanceAPI, error)
}

type vkInstanceAPI interface {
	destroyInstance(instance uintptr)
	createDebugUtilsMessengerEXT(instance, infoAddr, outAddr uintptr) int32
	destroyDebugUtilsMessengerEXT(instance uintptr, messenger uint64)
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
	loadDevice(device uintptr, s *vkABIScratch) (vkDeviceAPI, error)
}

type vkDeviceAPI interface {
	destroyDevice(device uintptr)
	getDeviceQueue(device uintptr, family, index uint32, outQueueAddr uintptr)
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
	createCommandPool(device, infoAddr, outPoolAddr uintptr) int32
	destroyCommandPool(device uintptr, pool uint64)
	allocateCommandBuffers(device, infoAddr, outCBAddr uintptr) int32
	beginCommandBuffer(cb, infoAddr uintptr) int32
	endCommandBuffer(cb uintptr) int32
	cmdPipelineBarrier(cb uintptr, srcStage, dstStage, depFlags, memCount uint32, memAddr uintptr, bufCount uint32, bufAddr uintptr, imgCount uint32, imgAddr uintptr)
	deviceWaitIdle(device uintptr) int32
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

func (a realVKProbeAPI) loadInstance(instance uintptr, enableValidation bool, s *vkABIScratch) (vkInstanceAPI, error) {
	if instance == 0 {
		return nil, errors.New("vulkannative: null VkInstance")
	}
	procs, err := loadInstanceProcsWith(a.loader.getInstanceProcAddr, instance, enableValidation, s)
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

func (a realVKInstanceAPI) loadDevice(device uintptr, s *vkABIScratch) (vkDeviceAPI, error) {
	if device == 0 {
		return nil, errors.New("vulkannative: null VkDevice")
	}
	procs, err := loadDeviceProcsWith(a.procs.getDeviceProcAddr, device, s)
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

func (a realVKDeviceAPI) deviceWaitIdle(device uintptr) int32 {
	r, _, _ := purego.SyscallN(a.procs.deviceWaitIdle, device)
	return int32(r)
}
