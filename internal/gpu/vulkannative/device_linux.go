//go:build linux && !android && (amd64 || arm64)

package vulkannative

import (
	"errors"
	"fmt"
	"sync"
	"sync/atomic"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
)

type deviceCloseState uint32

const (
	deviceOpen deviceCloseState = iota
	deviceClosingDraining
	deviceClosed
)

type deviceHealthState uint32

const (
	deviceHealthy deviceHealthState = iota
	deviceFaulted
	deviceLost
)

type vkOwnedBuffer struct {
	handle uint64
	block  *memBlock
}

type vkOwnedImage struct {
	handle uint64
	block  *memBlock
}

type deviceLimits struct {
	maxMemoryAllocationCount uint32
	nonCoherentAtomSize      uint64
	maxMemoryAllocationSize  uint64
}

// Device owns a Vulkan 1.2 instance, logical device, exclusive FFI scratch
// buffer, pure-Go memory allocator, and tracked Stage 1A-1 child objects.
// Lock order is strictly d.mu -> d.faultMu; faultMu never guards Vulkan calls.
type Device struct {
	mu sync.Mutex

	closeState  atomic.Uint32
	healthState atomic.Uint32
	faultMu     sync.Mutex
	fault       error

	instance       uintptr
	instFn         vkInstanceAPI
	messenger      uint64
	collectorToken uintptr
	collector      *debugCollector
	physDevice     uintptr
	device         uintptr
	devFn          vkDeviceAPI
	scratch        *vkABIScratch

	memAlloc     *memAllocator
	ownedBuffers map[uint64]*vkOwnedBuffer
	ownedImages  map[uint64]*vkOwnedImage

	limits      deviceLimits
	adapterInfo webgpu.AdapterInfo
	report      *OpenReport
}

func newVulkanDevice(
	instance uintptr,
	instFn vkInstanceAPI,
	messenger uint64,
	collectorToken uintptr,
	collector *debugCollector,
	selected selectedDevice,
	device uintptr,
	devFn vkDeviceAPI,
	devScratch *vkABIScratch,
	report *OpenReport,
) *Device {
	backend := &linuxVKMemBackend{
		devAPI:  devFn,
		device:  device,
		scratch: devScratch,
	}
	limits := deviceLimits{
		maxMemoryAllocationCount: selected.snap.maxMemoryAllocationCount,
		nonCoherentAtomSize:      selected.snap.nonCoherentAtomSize,
		maxMemoryAllocationSize:  selected.snap.maxMemoryAllocationSize,
	}
	alloc := newMemAllocator(backend, memAllocatorConfig{
		memProps:            selected.snap.memProps,
		maxAllocCount:       limits.maxMemoryAllocationCount,
		nonCoherentAtomSize: limits.nonCoherentAtomSize,
		maxAllocSize:        limits.maxMemoryAllocationSize,
	})
	return &Device{
		instance:       instance,
		instFn:         instFn,
		messenger:      messenger,
		collectorToken: collectorToken,
		collector:      collector,
		physDevice:     selected.phys,
		device:         device,
		devFn:          devFn,
		scratch:        devScratch,
		memAlloc:       alloc,
		ownedBuffers:   make(map[uint64]*vkOwnedBuffer),
		ownedImages:    make(map[uint64]*vkOwnedImage),
		limits:         limits,
		adapterInfo:    selected.snap.adapterInfo,
		report:         report,
	}
}

// AdapterInfo returns metadata for the selected Vulkan physical device.
func (d *Device) AdapterInfo() webgpu.AdapterInfo {
	if d == nil {
		return webgpu.AdapterInfo{}
	}
	return d.adapterInfo
}

// OpenReport returns the read-only diagnostic report captured when opening d.
func (d *Device) OpenReport() *OpenReport {
	if d == nil {
		return nil
	}
	return d.report
}

// Fault returns the first uncaptured error latched on d, without blocking on d.mu.
func (d *Device) Fault() error {
	if d == nil {
		return nil
	}
	d.faultMu.Lock()
	err := d.fault
	d.faultMu.Unlock()
	return err
}

// DeviceLost reports whether d has latched VK_ERROR_DEVICE_LOST.
func (d *Device) DeviceLost() bool {
	return d != nil && d.healthState.Load() == uint32(deviceLost)
}

func (d *Device) recordFault(err error) {
	if err == nil {
		return
	}
	d.faultMu.Lock()
	if d.fault == nil {
		d.fault = err
	}
	if d.healthState.Load() == uint32(deviceHealthy) {
		d.healthState.Store(uint32(deviceFaulted))
	}
	d.faultMu.Unlock()
}

func (d *Device) recordDeviceLost(err error) {
	d.faultMu.Lock()
	if d.fault == nil && err != nil {
		d.fault = err
	}
	d.healthState.Store(uint32(deviceLost))
	d.faultMu.Unlock()
}

func (d *Device) recordVKResult(op string, res int32) {
	if res == vkSuccess {
		return
	}
	err := fmt.Errorf("vulkannative: %s: VkResult %d", op, res)
	if res == vkErrorDeviceLost {
		d.recordDeviceLost(err)
		return
	}
	d.recordFault(err)
}

// WaitIdle waits for queued device work to finish when d is open and not lost.
func (d *Device) WaitIdle() {
	if d == nil {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closeState.Load() != uint32(deviceOpen) || d.DeviceLost() || d.devFn == nil || d.device == 0 {
		return
	}
	res := d.devFn.deviceWaitIdle(d.device)
	d.recordVKResult("vkDeviceWaitIdle", res)
}

// Close idempotently drains the device (unless lost), destroys tracked child
// objects, releases all allocator memory, destroys device/messenger/instance,
// unregisters the debug collector, and frees the exclusive ABI scratch buffer.
func (d *Device) Close() {
	if d == nil {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closeState.Load() != uint32(deviceOpen) {
		return
	}
	d.closeState.Store(uint32(deviceClosingDraining))

	if !d.DeviceLost() && d.devFn != nil && d.device != 0 {
		res := d.devFn.deviceWaitIdle(d.device)
		d.recordVKResult("vkDeviceWaitIdle", res)
	}

	d.destroyOwnedResourcesLocked()
	if d.memAlloc != nil {
		d.memAlloc.close()
	}
	if d.devFn != nil && d.device != 0 {
		d.devFn.destroyDevice(d.device)
		d.device = 0
	}
	if d.instFn != nil && d.instance != 0 {
		if d.messenger != 0 {
			d.instFn.destroyDebugUtilsMessengerEXT(d.instance, d.messenger)
			d.messenger = 0
		}
		d.instFn.destroyInstance(d.instance)
		d.instance = 0
	}
	if d.collectorToken != 0 {
		unregisterDebugCollector(d.collectorToken)
		d.collectorToken = 0
	}
	if d.scratch != nil {
		d.scratch.free()
		d.scratch = nil
	}
	d.closeState.Store(uint32(deviceClosed))
}

func (d *Device) destroyOwnedResourcesLocked() {
	for handle, owned := range d.ownedBuffers {
		delete(d.ownedBuffers, handle)
		if d.devFn != nil && d.device != 0 {
			d.devFn.destroyBuffer(d.device, owned.handle)
		}
		if d.memAlloc != nil {
			d.memAlloc.free(owned.block)
		}
	}
	for handle, owned := range d.ownedImages {
		delete(d.ownedImages, handle)
		if d.devFn != nil && d.device != 0 {
			d.devFn.destroyImage(d.device, owned.handle)
		}
		if d.memAlloc != nil {
			d.memAlloc.free(owned.block)
		}
	}
}

func (d *Device) createBufferWithMemory(size uint64, usage uint32, policy memBucketPolicy) (*vkOwnedBuffer, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closeState.Load() != uint32(deviceOpen) {
		return nil, errors.New("vulkannative: device is closed")
	}

	buf, res, err := d.vkCreateBufferLocked(size, usage)
	if err != nil {
		d.recordVKResult("vkCreateBuffer", res)
		return nil, err
	}
	req, err := d.vkGetBufferMemReq2Locked(buf)
	if err != nil {
		d.devFn.destroyBuffer(d.device, buf)
		return nil, err
	}
	blk, res, err := d.memAlloc.alloc(req, policy, memKindBuffer)
	if err != nil {
		d.devFn.destroyBuffer(d.device, buf)
		d.recordVKResult("vkAllocateMemory", res)
		return nil, err
	}
	if res := d.devFn.bindBufferMemory(d.device, buf, blk.mem, blk.offset); res != vkSuccess {
		d.devFn.destroyBuffer(d.device, buf)
		d.memAlloc.free(blk)
		d.recordVKResult("vkBindBufferMemory", res)
		return nil, fmt.Errorf("vulkannative: vkBindBufferMemory: VkResult %d", res)
	}

	owned := &vkOwnedBuffer{handle: buf, block: blk}
	d.ownedBuffers[buf] = owned
	return owned, nil
}

func (d *Device) destroyBuffer(owned *vkOwnedBuffer) {
	if d == nil || owned == nil {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if _, exists := d.ownedBuffers[owned.handle]; !exists {
		return
	}
	delete(d.ownedBuffers, owned.handle)
	if d.devFn != nil && d.device != 0 {
		d.devFn.destroyBuffer(d.device, owned.handle)
	}
	if d.memAlloc != nil {
		d.memAlloc.free(owned.block)
	}
}

func (d *Device) createImageWithMemory(width, height, format, usage uint32) (*vkOwnedImage, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closeState.Load() != uint32(deviceOpen) {
		return nil, errors.New("vulkannative: device is closed")
	}

	img, res, err := d.vkCreateOptimalImageLocked(width, height, format, usage)
	if err != nil {
		d.recordVKResult("vkCreateImage", res)
		return nil, err
	}
	req, err := d.vkGetImageMemReq2Locked(img)
	if err != nil {
		d.devFn.destroyImage(d.device, img)
		return nil, err
	}
	blk, res, err := d.memAlloc.alloc(req, memPolicyDeviceLocal, memKindOptimalImage)
	if err != nil {
		d.devFn.destroyImage(d.device, img)
		d.recordVKResult("vkAllocateMemory", res)
		return nil, err
	}
	if res := d.devFn.bindImageMemory(d.device, img, blk.mem, blk.offset); res != vkSuccess {
		d.devFn.destroyImage(d.device, img)
		d.memAlloc.free(blk)
		d.recordVKResult("vkBindImageMemory", res)
		return nil, fmt.Errorf("vulkannative: vkBindImageMemory: VkResult %d", res)
	}

	owned := &vkOwnedImage{handle: img, block: blk}
	d.ownedImages[img] = owned
	return owned, nil
}

func (d *Device) destroyImage(owned *vkOwnedImage) {
	if d == nil || owned == nil {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if _, exists := d.ownedImages[owned.handle]; !exists {
		return
	}
	delete(d.ownedImages, owned.handle)
	if d.devFn != nil && d.device != 0 {
		d.devFn.destroyImage(d.device, owned.handle)
	}
	if d.memAlloc != nil {
		d.memAlloc.free(owned.block)
	}
}

func (d *Device) flushMemoryRange(block *memBlock, relOffset, size uint64) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closeState.Load() != uint32(deviceOpen) {
		return errors.New("vulkannative: device is closed")
	}
	res := d.memAlloc.flushRange(block, relOffset, size)
	if res != vkSuccess {
		d.recordVKResult("vkFlushMappedMemoryRanges", res)
		return fmt.Errorf("vulkannative: vkFlushMappedMemoryRanges: VkResult %d", res)
	}
	return nil
}

func (d *Device) invalidateMemoryRange(block *memBlock, relOffset, size uint64) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closeState.Load() != uint32(deviceOpen) {
		return errors.New("vulkannative: device is closed")
	}
	res := d.memAlloc.invalidateRange(block, relOffset, size)
	if res != vkSuccess {
		d.recordVKResult("vkInvalidateMappedMemoryRanges", res)
		return fmt.Errorf("vulkannative: vkInvalidateMappedMemoryRanges: VkResult %d", res)
	}
	return nil
}

func (d *Device) vkCreateBufferLocked(size uint64, usage uint32) (uint64, int32, error) {
	defer d.scratch.reset()
	info, infoAddr, err := allocStruct[vkBufferCreateInfo](d.scratch)
	if err != nil {
		return 0, vkErrorOutOfHostMemory, err
	}
	*info = vkBufferCreateInfo{
		sType:       vkStructureTypeBufferCreateInfo,
		size:        size,
		usage:       usage,
		sharingMode: vkSharingModeExclusive,
	}
	out, outAddr, err := allocStruct[uint64](d.scratch)
	if err != nil {
		return 0, vkErrorOutOfHostMemory, err
	}
	if res := d.devFn.createBuffer(d.device, infoAddr, outAddr); res != vkSuccess {
		return 0, res, fmt.Errorf("vulkannative: vkCreateBuffer: VkResult %d", res)
	}
	return *out, vkSuccess, nil
}

func (d *Device) vkGetBufferMemReq2Locked(buf uint64) (memRequirements, error) {
	defer d.scratch.reset()
	info, infoAddr, err := allocStruct[vkBufferMemoryRequirementsInfo2](d.scratch)
	if err != nil {
		return memRequirements{}, err
	}
	*info = vkBufferMemoryRequirementsInfo2{
		sType:  vkStructureTypeBufferMemoryRequirementsInfo2,
		buffer: buf,
	}
	ded, dedAddr, err := allocStruct[vkMemoryDedicatedRequirements](d.scratch)
	if err != nil {
		return memRequirements{}, err
	}
	*ded = vkMemoryDedicatedRequirements{
		sType: vkStructureTypeMemoryDedicatedRequirements,
	}
	req2, req2Addr, err := allocStruct[vkMemoryRequirements2](d.scratch)
	if err != nil {
		return memRequirements{}, err
	}
	*req2 = vkMemoryRequirements2{
		sType: vkStructureTypeMemoryRequirements2,
		pNext: dedAddr,
	}
	d.devFn.getBufferMemoryRequirements2(d.device, infoAddr, req2Addr)
	req := memRequirements{
		size:              req2.memoryRequirements.size,
		alignment:         req2.memoryRequirements.alignment,
		memoryTypeBits:    req2.memoryRequirements.memoryTypeBits,
		prefersDedicated:  ded.prefersDedicatedAllocation == vkTrue,
		requiresDedicated: ded.requiresDedicatedAllocation == vkTrue,
	}
	if req.prefersDedicated || req.requiresDedicated {
		req.dedicatedBuffer = buf
	}
	return req, nil
}

func (d *Device) vkCreateOptimalImageLocked(width, height, format, usage uint32) (uint64, int32, error) {
	defer d.scratch.reset()
	info, infoAddr, err := allocStruct[vkImageCreateInfo](d.scratch)
	if err != nil {
		return 0, vkErrorOutOfHostMemory, err
	}
	// Lock tiling to VK_IMAGE_TILING_OPTIMAL so images placed in memKindOptimalImage
	// never alias linear tiling granularity requirements.
	*info = vkImageCreateInfo{
		sType:         vkStructureTypeImageCreateInfo,
		imageType:     vkImageType2D,
		format:        format,
		extent:        vkExtent3D{width: width, height: height, depth: 1},
		mipLevels:     1,
		arrayLayers:   1,
		samples:       vkSampleCount1Bit,
		tiling:        vkImageTilingOptimal,
		usage:         usage,
		sharingMode:   vkSharingModeExclusive,
		initialLayout: vkImageLayoutUndefined,
	}
	out, outAddr, err := allocStruct[uint64](d.scratch)
	if err != nil {
		return 0, vkErrorOutOfHostMemory, err
	}
	if res := d.devFn.createImage(d.device, infoAddr, outAddr); res != vkSuccess {
		return 0, res, fmt.Errorf("vulkannative: vkCreateImage: VkResult %d", res)
	}
	return *out, vkSuccess, nil
}

func (d *Device) vkGetImageMemReq2Locked(img uint64) (memRequirements, error) {
	defer d.scratch.reset()
	info, infoAddr, err := allocStruct[vkImageMemoryRequirementsInfo2](d.scratch)
	if err != nil {
		return memRequirements{}, err
	}
	*info = vkImageMemoryRequirementsInfo2{
		sType: vkStructureTypeImageMemoryRequirementsInfo2,
		image: img,
	}
	ded, dedAddr, err := allocStruct[vkMemoryDedicatedRequirements](d.scratch)
	if err != nil {
		return memRequirements{}, err
	}
	*ded = vkMemoryDedicatedRequirements{
		sType: vkStructureTypeMemoryDedicatedRequirements,
	}
	req2, req2Addr, err := allocStruct[vkMemoryRequirements2](d.scratch)
	if err != nil {
		return memRequirements{}, err
	}
	*req2 = vkMemoryRequirements2{
		sType: vkStructureTypeMemoryRequirements2,
		pNext: dedAddr,
	}
	d.devFn.getImageMemoryRequirements2(d.device, infoAddr, req2Addr)
	req := memRequirements{
		size:              req2.memoryRequirements.size,
		alignment:         req2.memoryRequirements.alignment,
		memoryTypeBits:    req2.memoryRequirements.memoryTypeBits,
		prefersDedicated:  ded.prefersDedicatedAllocation == vkTrue,
		requiresDedicated: ded.requiresDedicatedAllocation == vkTrue,
	}
	if req.prefersDedicated || req.requiresDedicated {
		req.dedicatedImage = img
	}
	return req, nil
}
