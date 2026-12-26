//go:build linux && !android && (amd64 || arm64)

package vulkannative

import (
	"math"
	"unsafe"
)

// linuxVKMemBackend adapts vkDeviceAPI to memAllocator's vkMemBackend interface.
// Callers must hold Device.mu; every leaf FFI call resets scratch before returning.
type linuxVKMemBackend struct {
	devAPI  vkDeviceAPI
	device  uintptr
	scratch *vkABIScratch
}

func (b *linuxVKMemBackend) allocateMemory(req memAllocRequest) (uint64, int32) {
	defer b.scratch.reset()
	info, infoAddr, err := allocStruct[vkMemoryAllocateInfo](b.scratch)
	if err != nil {
		return 0, vkErrorOutOfHostMemory
	}
	*info = vkMemoryAllocateInfo{
		sType:           vkStructureTypeMemoryAllocateInfo,
		allocationSize:  req.size,
		memoryTypeIndex: req.memTypeIndex,
	}
	if req.dedicatedBuffer != 0 || req.dedicatedImage != 0 {
		ded, dedAddr, err := allocStruct[vkMemoryDedicatedAllocateInfo](b.scratch)
		if err != nil {
			return 0, vkErrorOutOfHostMemory
		}
		*ded = vkMemoryDedicatedAllocateInfo{
			sType:  vkStructureTypeMemoryDedicatedAllocateInfo,
			image:  req.dedicatedImage,
			buffer: req.dedicatedBuffer,
		}
		info.pNext = dedAddr
	}
	memPtr, memAddr, err := allocStruct[uint64](b.scratch)
	if err != nil {
		return 0, vkErrorOutOfHostMemory
	}
	res := b.devAPI.allocateMemory(b.device, infoAddr, memAddr)
	if res != vkSuccess {
		return 0, res
	}
	return *memPtr, vkSuccess
}

func (b *linuxVKMemBackend) freeMemory(mem uint64) {
	b.devAPI.freeMemory(b.device, mem)
}

func (b *linuxVKMemBackend) mapMemory(mem, size uint64) ([]byte, int32) {
	if size > uint64(math.MaxInt) {
		return nil, vkErrorMemoryMapFailed
	}
	defer b.scratch.reset()
	ptrOut, ptrAddr, err := allocStruct[uintptr](b.scratch)
	if err != nil {
		return nil, vkErrorOutOfHostMemory
	}
	res := b.devAPI.mapMemory(b.device, mem, 0, size, 0, ptrAddr)
	if res != vkSuccess {
		return nil, res
	}
	if *ptrOut == 0 {
		return nil, vkErrorMemoryMapFailed
	}
	return unsafe.Slice((*byte)(addrToUnsafePtr(*ptrOut)), int(size)), vkSuccess
}

func (b *linuxVKMemBackend) unmapMemory(mem uint64) {
	b.devAPI.unmapMemory(b.device, mem)
}

func (b *linuxVKMemBackend) flushMappedMemoryRange(mem, offset, size uint64) int32 {
	defer b.scratch.reset()
	rng, rngAddr, err := allocStruct[vkMappedMemoryRange](b.scratch)
	if err != nil {
		return vkErrorOutOfHostMemory
	}
	*rng = vkMappedMemoryRange{
		sType:  vkStructureTypeMappedMemoryRange,
		memory: mem,
		offset: offset,
		size:   size,
	}
	return b.devAPI.flushMappedMemoryRanges(b.device, 1, rngAddr)
}

func (b *linuxVKMemBackend) invalidateMappedMemoryRange(mem, offset, size uint64) int32 {
	defer b.scratch.reset()
	rng, rngAddr, err := allocStruct[vkMappedMemoryRange](b.scratch)
	if err != nil {
		return vkErrorOutOfHostMemory
	}
	*rng = vkMappedMemoryRange{
		sType:  vkStructureTypeMappedMemoryRange,
		memory: mem,
		offset: offset,
		size:   size,
	}
	return b.devAPI.invalidateMappedMemoryRanges(b.device, 1, rngAddr)
}
