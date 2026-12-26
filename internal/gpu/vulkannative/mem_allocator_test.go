package vulkannative

import (
	"math"
	"testing"
)

type fakeMemRangeCall struct {
	mem    uint64
	offset uint64
	size   uint64
}

type fakeVKMemBackend struct {
	nextMem     uint64
	allocReqs   []memAllocRequest
	allocErrs   []int32
	freed       []uint64
	mapped      map[uint64][]byte
	mapErr      int32
	mapShort    bool
	unmapped    []uint64
	flushes     []fakeMemRangeCall
	invalidates []fakeMemRangeCall
	flushErr    int32
	invErr      int32
}

func newFakeVKMemBackend() *fakeVKMemBackend {
	return &fakeVKMemBackend{
		nextMem: 1,
		mapped:  make(map[uint64][]byte),
	}
}

func (f *fakeVKMemBackend) allocateMemory(req memAllocRequest) (uint64, int32) {
	f.allocReqs = append(f.allocReqs, req)
	if len(f.allocErrs) > 0 {
		res := f.allocErrs[0]
		f.allocErrs = f.allocErrs[1:]
		if res != vkSuccess {
			return 0, res
		}
	}
	mem := f.nextMem
	f.nextMem++
	return mem, vkSuccess
}

func (f *fakeVKMemBackend) freeMemory(mem uint64) {
	f.freed = append(f.freed, mem)
}

func (f *fakeVKMemBackend) mapMemory(mem, size uint64) ([]byte, int32) {
	if f.mapErr != vkSuccess {
		return nil, f.mapErr
	}
	if f.mapShort {
		return make([]byte, size-1), vkSuccess
	}
	buf := make([]byte, size)
	f.mapped[mem] = buf
	return buf, vkSuccess
}

func (f *fakeVKMemBackend) unmapMemory(mem uint64) {
	f.unmapped = append(f.unmapped, mem)
	delete(f.mapped, mem)
}

func (f *fakeVKMemBackend) flushMappedMemoryRange(mem, offset, size uint64) int32 {
	f.flushes = append(f.flushes, fakeMemRangeCall{mem: mem, offset: offset, size: size})
	return f.flushErr
}

func (f *fakeVKMemBackend) invalidateMappedMemoryRange(mem, offset, size uint64) int32 {
	f.invalidates = append(f.invalidates, fakeMemRangeCall{mem: mem, offset: offset, size: size})
	return f.invErr
}

func TestFindMemoryTypeAndForbiddenFlags(t *testing.T) {
	var props memProperties
	props.memoryTypeCount = 5
	props.memoryTypes[0] = memTypeInfo{propertyFlags: vkMemoryPropertyDeviceLocalBit | vkMemoryPropertyLazilyAllocatedBit}
	props.memoryTypes[1] = memTypeInfo{propertyFlags: vkMemoryPropertyDeviceLocalBit | vkMemoryPropertyProtectedBit}
	props.memoryTypes[2] = memTypeInfo{propertyFlags: vkMemoryPropertyDeviceLocalBit | vkMemoryPropertyHostVisibleBit} // non-coherent
	props.memoryTypes[3] = memTypeInfo{propertyFlags: vkMemoryPropertyDeviceLocalBit}                                  // pure device local
	props.memoryTypes[4] = memTypeInfo{propertyFlags: vkMemoryPropertyHostVisibleBit | vkMemoryPropertyHostCoherentBit | vkMemoryPropertyHostCachedBit}

	// Must skip forbidden LAZILY_ALLOCATED (0) and PROTECTED (1), prefer pure DEVICE_LOCAL (3) over 2.
	if idx, coh, ok := findMemoryType(props, 0b01111, memPolicyDeviceLocal); !ok || idx != 3 || coh {
		t.Fatalf("DeviceLocal pure = (%d, coh=%v, ok=%v), want (3, false, true)", idx, coh, ok)
	}
	// Falls back to DEVICE_LOCAL|HOST_VISIBLE (2) when pure type masked out.
	if idx, coh, ok := findMemoryType(props, 0b00111, memPolicyDeviceLocal); !ok || idx != 2 || coh {
		t.Fatalf("DeviceLocal fallback = (%d, coh=%v, ok=%v), want (2, false, true)", idx, coh, ok)
	}
	// Only forbidden types available -> must fail.
	if _, _, ok := findMemoryType(props, 0b00011, memPolicyDeviceLocal); ok {
		t.Fatal("findMemoryType accepted LAZILY_ALLOCATED/PROTECTED memory")
	}
	// HostUpload prefers HOST_VISIBLE|COHERENT (4) over non-coherent (2).
	if idx, coh, ok := findMemoryType(props, 0b10100, memPolicyHostUpload); !ok || idx != 4 || !coh {
		t.Fatalf("HostUpload = (%d, coh=%v, ok=%v), want (4, true, true)", idx, coh, ok)
	}
	// HostUpload falls back to non-coherent HOST_VISIBLE (2).
	if idx, coh, ok := findMemoryType(props, 0b00100, memPolicyHostUpload); !ok || idx != 2 || coh {
		t.Fatalf("HostUpload non-coherent = (%d, coh=%v, ok=%v), want (2, false, true)", idx, coh, ok)
	}
	// HostReadback prefers HOST_VISIBLE|COHERENT|CACHED (4).
	if idx, coh, ok := findMemoryType(props, 0b11111, memPolicyHostReadback); !ok || idx != 4 || !coh {
		t.Fatalf("HostReadback = (%d, coh=%v, ok=%v), want (4, true, true)", idx, coh, ok)
	}
	// Verify HostUpload all 3 preference tiers and HostReadback all 4 preference tiers.
	var tierProps memProperties
	tierProps.memoryTypeCount = 5
	tierProps.memoryTypes[0] = memTypeInfo{propertyFlags: vkMemoryPropertyHostVisibleBit}
	tierProps.memoryTypes[1] = memTypeInfo{propertyFlags: vkMemoryPropertyHostVisibleBit | vkMemoryPropertyHostCoherentBit}
	tierProps.memoryTypes[2] = memTypeInfo{propertyFlags: vkMemoryPropertyDeviceLocalBit | vkMemoryPropertyHostVisibleBit | vkMemoryPropertyHostCoherentBit}
	tierProps.memoryTypes[3] = memTypeInfo{propertyFlags: vkMemoryPropertyHostVisibleBit | vkMemoryPropertyHostCachedBit}
	tierProps.memoryTypes[4] = memTypeInfo{propertyFlags: vkMemoryPropertyHostVisibleBit | vkMemoryPropertyHostCoherentBit | vkMemoryPropertyHostCachedBit}
	uploadCases := []struct {
		bits    uint32
		wantIdx uint32
		wantCoh bool
	}{
		{bits: 0b00111, wantIdx: 2, wantCoh: true},
		{bits: 0b00011, wantIdx: 1, wantCoh: true},
		{bits: 0b00001, wantIdx: 0, wantCoh: false},
	}
	for _, tc := range uploadCases {
		idx, coh, ok := findMemoryType(tierProps, tc.bits, memPolicyHostUpload)
		if !ok || idx != tc.wantIdx || coh != tc.wantCoh {
			t.Fatalf("HostUpload(bits=%b) = (%d, %v, %v), want (%d, %v, true)", tc.bits, idx, coh, ok, tc.wantIdx, tc.wantCoh)
		}
	}
	readbackCases := []struct {
		bits    uint32
		wantIdx uint32
		wantCoh bool
	}{
		{bits: 0b11011, wantIdx: 4, wantCoh: true},
		{bits: 0b01011, wantIdx: 3, wantCoh: false},
		{bits: 0b00011, wantIdx: 1, wantCoh: true},
		{bits: 0b00001, wantIdx: 0, wantCoh: false},
	}
	for _, tc := range readbackCases {
		idx, coh, ok := findMemoryType(tierProps, tc.bits, memPolicyHostReadback)
		if !ok || idx != tc.wantIdx || coh != tc.wantCoh {
			t.Fatalf("HostReadback(bits=%b) = (%d, %v, %v), want (%d, %v, true)", tc.bits, idx, coh, ok, tc.wantIdx, tc.wantCoh)
		}
	}
	if _, _, ok := findMemoryType(tierProps, 0, memPolicyHostUpload); ok {
		t.Fatal("expected HostUpload(bits=0) to fail")
	}
	if _, _, ok := findMemoryType(tierProps, 0, memPolicyHostReadback); ok {
		t.Fatal("expected HostReadback(bits=0) to fail")
	}
	// Unknown policy fails cleanly.
	if _, _, ok := findMemoryType(props, 0b11111, memBucketPolicy(99)); ok {
		t.Fatal("expected unknown policy to fail")
	}
}

func TestAlignmentOverflowAndAtomNormalization(t *testing.T) {
	if lcm, ok := lcmChecked(0, 0); !ok || lcm != 1 {
		t.Fatalf("lcmChecked(0, 0) = (%d, %v), want (1, true)", lcm, ok)
	}
	// Non-power-of-two LCM: lcm(64, 96) == 192.
	if lcm, ok := lcmChecked(64, 96); !ok || lcm != 192 {
		t.Fatalf("lcmChecked(64, 96) = (%d, %v), want (192, true)", lcm, ok)
	}
	if _, ok := lcmChecked((1<<63)+1, 5); ok {
		t.Fatal("expected lcmChecked overflow")
	}
	if _, ok := alignUpChecked(math.MaxUint64-2, 16); ok {
		t.Fatal("expected alignUpChecked overflow")
	}
	if got := alignDown(250, 96); got != 192 {
		t.Fatalf("alignDown(250, 96) = %d, want 192", got)
	}
	if got := alignDown(17, 0); got != 17 {
		t.Fatalf("alignDown(17, 0) = %d, want 17", got)
	}

	var props memProperties
	props.memoryTypeCount = 1
	props.memoryTypes[0] = memTypeInfo{propertyFlags: vkMemoryPropertyHostVisibleBit}
	props.memoryHeapCount = 1
	props.memoryHeaps[0] = memHeapInfo{size: 64 << 20}

	be := newFakeVKMemBackend()
	// nonCoherentAtomSize == 0 must normalize to 1.
	a := newMemAllocator(be, memAllocatorConfig{memProps: props, nonCoherentAtomSize: 0})
	if a.nonCoherentAtomSize != 1 || a.maxAllocCount != defaultMaxMemoryAllocCount {
		t.Fatalf("normalized config = (atom=%d, max=%d)", a.nonCoherentAtomSize, a.maxAllocCount)
	}
	// Overflow alignment must fail cleanly without calling backend.
	aOverflow := newMemAllocator(be, memAllocatorConfig{memProps: props, nonCoherentAtomSize: 5})
	if _, _, err := aOverflow.alloc(memRequirements{size: 16, alignment: (1 << 63) + 1, memoryTypeBits: 1}, memPolicyHostUpload, memKindBuffer); err == nil {
		t.Fatal("expected overflow error")
	}
	// Zero size must fail cleanly.
	if _, _, err := a.alloc(memRequirements{size: 0, memoryTypeBits: 1}, memPolicyHostUpload, memKindBuffer); err == nil {
		t.Fatal("expected zero-size error")
	}
	if len(be.allocReqs) != 0 {
		t.Fatalf("unexpected backend allocations: %+v", be.allocReqs)
	}
}

func TestUnifiedMemoryPolicyIsolationAndCoalescing(t *testing.T) {
	var props memProperties
	props.memoryTypeCount = 1
	props.memoryTypes[0] = memTypeInfo{
		propertyFlags: vkMemoryPropertyDeviceLocalBit | vkMemoryPropertyHostVisibleBit | vkMemoryPropertyHostCoherentBit,
		heapIndex:     0,
	}
	props.memoryHeapCount = 1
	props.memoryHeaps[0] = memHeapInfo{size: 64 << 20}

	be := newFakeVKMemBackend()
	a := newMemAllocator(be, memAllocatorConfig{memProps: props, nonCoherentAtomSize: 64})
	defer a.close()

	// DeviceLocal must NOT map; HostUpload MUST persistently map in a separate bucket.
	dl, _, err := a.alloc(memRequirements{size: 256, alignment: 64, memoryTypeBits: 1}, memPolicyDeviceLocal, memKindBuffer)
	if err != nil || dl.mapped != nil {
		t.Fatalf("DeviceLocal alloc = (%+v, %v), want unmapped", dl, err)
	}
	hu, _, err := a.alloc(memRequirements{size: 256, alignment: 64, memoryTypeBits: 1}, memPolicyHostUpload, memKindBuffer)
	if err != nil || len(hu.mapped) != 256 || hu.mem == dl.mem {
		t.Fatalf("HostUpload alloc = (%+v, %v), want separate mapped slab", hu, err)
	}
	// Buffer and OptimalImage must stay isolated in separate buckets.
	img, _, err := a.alloc(memRequirements{size: 256, alignment: 64, memoryTypeBits: 1}, memPolicyDeviceLocal, memKindOptimalImage)
	if err != nil || img.mem == dl.mem {
		t.Fatalf("OptimalImage alloc = (%+v, %v), want separate slab", img, err)
	}
	if a.allocCount != 3 {
		t.Fatalf("allocCount = %d, want 3", a.allocCount)
	}

	// Verify all 4 freeRange coalescing cases: isolated, left, right, both (bridge).
	var ranges []memRange
	insertAndCoalesceRange(&ranges, memRange{offset: 200, size: 100}) // isolated
	insertAndCoalesceRange(&ranges, memRange{offset: 400, size: 100}) // isolated
	insertAndCoalesceRange(&ranges, memRange{offset: 100, size: 100}) // mergeRight -> [100..300)
	insertAndCoalesceRange(&ranges, memRange{offset: 500, size: 100}) // mergeLeft -> [400..600)
	insertAndCoalesceRange(&ranges, memRange{offset: 300, size: 100}) // mergeBoth -> [100..600)
	if len(ranges) != 1 || ranges[0] != (memRange{offset: 100, size: 500}) {
		t.Fatalf("coalesced ranges = %+v, want [{100 500}]", ranges)
	}

	// Verify range carving: prefix+suffix, suffix-only (prefix==0), and prefix-only (suffix==0).
	carved := []memRange{{offset: 0, size: 1000}}
	carveRange(&carved, 0, 256, 128)
	if len(carved) != 2 || carved[0] != (memRange{offset: 0, size: 256}) || carved[1] != (memRange{offset: 384, size: 616}) {
		t.Fatalf("carved = %+v, want [{0 256} {384 616}]", carved)
	}
	carvedTail := []memRange{{offset: 0, size: 512}}
	carveRange(&carvedTail, 0, 256, 256)
	if len(carvedTail) != 1 || carvedTail[0] != (memRange{offset: 0, size: 256}) {
		t.Fatalf("carvedTail = %+v, want [{0 256}]", carvedTail)
	}
}

func TestNonCoherentSlabAndDedicatedFlushTruncate(t *testing.T) {
	var props memProperties
	props.memoryTypeCount = 1
	props.memoryTypes[0] = memTypeInfo{propertyFlags: vkMemoryPropertyHostVisibleBit, heapIndex: 0}
	props.memoryHeapCount = 1
	props.memoryHeaps[0] = memHeapInfo{size: 8 << 20} // slab = 1 MiB

	be := newFakeVKMemBackend()
	a := newMemAllocator(be, memAllocatorConfig{memProps: props, nonCoherentAtomSize: 96})
	defer a.close()

	b1, _, err := a.alloc(memRequirements{size: 100, alignment: 64, memoryTypeBits: 1}, memPolicyHostUpload, memKindBuffer)
	if err != nil {
		t.Fatal(err)
	}
	b2, _, err := a.alloc(memRequirements{size: 50, alignment: 64, memoryTypeBits: 1}, memPolicyHostUpload, memKindBuffer)
	if err != nil {
		t.Fatal(err)
	}
	if b1.mem != b2.mem || b1.allocSize%96 != 0 || b2.offset%96 != 0 || b2.offset%64 != 0 || b1.allocationSize%96 != 0 {
		t.Fatalf("non-coherent alignment violated: b1=%+v b2=%+v", b1, b2)
	}
	// Zero-length flush/invalidate must skip backend call.
	if res := a.flushRange(b1, 0, 0); res != vkSuccess || len(be.flushes) != 0 {
		t.Fatalf("expected zero-length flush skipped: res=%d flushes=%v", res, be.flushes)
	}
	if res := a.invalidateRange(b1, 0, 0); res != vkSuccess || len(be.invalidates) != 0 {
		t.Fatalf("expected zero-length invalidate skipped: res=%d inv=%v", res, be.invalidates)
	}
	if res := a.flushRange(b1, 5, 20); res != vkSuccess || len(be.flushes) != 1 || be.flushes[0].offset != 0 || be.flushes[0].size != 96 {
		t.Fatalf("unexpected slab flush: res=%d flushes=%+v", res, be.flushes)
	}
	if res := a.invalidateRange(b2, 10, 10); res != vkSuccess || len(be.invalidates) != 1 || be.invalidates[0].offset != b2.offset || be.invalidates[0].size != 96 {
		t.Fatalf("unexpected slab invalidate: res=%d inv=%+v", res, be.invalidates)
	}

	// Dedicated allocation (requiresDedicated / prefersDedicated / > slabSize/2)
	// must pass dedicated handle when required/preferred and clamp flush end to allocationSize.
	dedReq := memRequirements{
		size:              200,
		alignment:         64,
		memoryTypeBits:    1,
		requiresDedicated: true,
		dedicatedBuffer:   0xbeef,
	}
	db, _, err := a.alloc(dedReq, memPolicyHostReadback, memKindBuffer)
	if err != nil {
		t.Fatal(err)
	}
	if be.allocReqs[len(be.allocReqs)-1].dedicatedBuffer != 0xbeef || db.allocationSize != 200 {
		t.Fatalf("dedicated req/size mismatch: req=%+v block=%+v", be.allocReqs[len(be.allocReqs)-1], db)
	}
	// Range [150, 200) aligns down to 96 and clamps end to allocationSize 200 (size 104).
	if res := a.flushRange(db, 150, 50); res != vkSuccess {
		t.Fatalf("dedicated flush failed: %d", res)
	}
	lastFlush := be.flushes[len(be.flushes)-1]
	if lastFlush.offset != 96 || lastFlush.size != 104 {
		t.Fatalf("dedicated clamped flush = %+v, want {offset:96 size:104}", lastFlush)
	}

	// Unmapped block (even non-coherent) and out-of-bounds/overflow offsets must skip backend calls.
	unmappedBlk := &memBlock{mem: 42, offset: 0, size: 64, allocSize: 64, allocationSize: 64, coherent: false}
	if _, _, ok := a.computeNonCoherentRange(unmappedBlk, 0, 64); ok {
		t.Fatal("expected unmapped block to skip non-coherent range sync")
	}
	if res := a.flushRange(unmappedBlk, 0, 64); res != vkSuccess {
		t.Fatalf("expected unmapped flush skipped, got %d", res)
	}
	if _, _, ok := a.computeNonCoherentRange(b1, math.MaxUint64, 16); ok {
		t.Fatal("expected start offset overflow to skip")
	}
	if _, _, ok := a.computeNonCoherentRange(b1, b1.allocSize, 16); ok {
		t.Fatal("expected start >= limitEnd to skip")
	}
	if off, sz, ok := a.computeNonCoherentRange(b1, 0, math.MaxUint64); !ok || off != b1.offset || sz != b1.allocSize {
		t.Fatalf("expected end overflow clamped to block end: off=%d sz=%d ok=%v", off, sz, ok)
	}
	clampBlk := &memBlock{
		mem:            77,
		offset:         math.MaxUint64 - 16,
		size:           16,
		allocSize:      16,
		allocationSize: math.MaxUint64,
		coherent:       false,
		mapped:         make([]byte, 16),
	}
	if off, sz, ok := a.computeNonCoherentRange(clampBlk, 0, 16); !ok || off+sz != math.MaxUint64 {
		t.Fatalf("expected alignedEnd overflow clamped to limitEnd: off=%d sz=%d ok=%v", off, sz, ok)
	}

	// Self-selected dedicated allocation (> slabSize/2 with prefers=false, requires=false)
	// must still propagate dedicatedBuffer handle.
	bigBuf, _, err := a.alloc(memRequirements{size: (1 << 20), alignment: 64, memoryTypeBits: 1, dedicatedBuffer: 0x1234}, memPolicyHostUpload, memKindBuffer)
	if err != nil || bigBuf.dedicated == nil || be.allocReqs[len(be.allocReqs)-1].dedicatedBuffer != 0x1234 {
		t.Fatalf("self-selected dedicated buffer failed: blk=%+v req=%+v err=%v", bigBuf, be.allocReqs[len(be.allocReqs)-1], err)
	}
	a.free(bigBuf)

	// prefersDedicated with image handle also goes dedicated.
	imgDed, _, err := a.alloc(memRequirements{size: 128, memoryTypeBits: 1, prefersDedicated: true, dedicatedImage: 0xcafe}, memPolicyHostUpload, memKindOptimalImage)
	if err != nil || be.allocReqs[len(be.allocReqs)-1].dedicatedImage != 0xcafe {
		t.Fatalf("prefersDedicated image failed: blk=%+v err=%v", imgDed, err)
	}
	a.free(imgDed)
	a.free(db)
	a.free(b1)
	a.free(b2)
}

func TestHeapBoundsAndTinyHeapFallbackToDedicated(t *testing.T) {
	var props memProperties
	props.memoryTypeCount = 3
	props.memoryTypes[0] = memTypeInfo{propertyFlags: vkMemoryPropertyDeviceLocalBit, heapIndex: 99} // out of bounds heapIndex
	props.memoryTypes[1] = memTypeInfo{propertyFlags: vkMemoryPropertyDeviceLocalBit, heapIndex: 0}
	props.memoryTypes[2] = memTypeInfo{propertyFlags: vkMemoryPropertyDeviceLocalBit, heapIndex: 1}
	props.memoryHeapCount = 2
	props.memoryHeaps[0] = memHeapInfo{size: 512} // eighth = 64 < effAlign 256 -> dedicated
	props.memoryHeaps[1] = memHeapInfo{size: 0}   // zero heapSize skips heap/8 clamp

	be := newFakeVKMemBackend()
	a := newMemAllocator(be, memAllocatorConfig{memProps: props, maxAllocSize: 1024})
	defer a.close()

	// Out-of-bounds heapIndex skips heap/8 clamp and uses maxAllocSize (1024).
	b0, _, err := a.alloc(memRequirements{size: 128, alignment: 64, memoryTypeBits: 0b001}, memPolicyDeviceLocal, memKindBuffer)
	if err != nil || b0.slab == nil || b0.allocationSize != 1024 {
		t.Fatalf("oob heapIndex alloc = (%+v, %v), want slab size 1024", b0, err)
	}
	// Tiny heap falls back cleanly to dedicated allocation and forwards dedicatedImage handle.
	b1, _, err := a.alloc(memRequirements{size: 128, alignment: 256, memoryTypeBits: 0b010, dedicatedImage: 0x5678}, memPolicyDeviceLocal, memKindOptimalImage)
	if err != nil || b1.dedicated == nil || b1.allocationSize != 128 || be.allocReqs[len(be.allocReqs)-1].dedicatedImage != 0x5678 {
		t.Fatalf("tiny heap alloc = (%+v, %v), want dedicated size 128 with image handle", b1, err)
	}
	// Zero heapSize also skips heap/8 clamp and uses maxAllocSize (1024).
	b2, _, err := a.alloc(memRequirements{size: 128, alignment: 64, memoryTypeBits: 0b100}, memPolicyDeviceLocal, memKindBuffer)
	if err != nil || b2.slab == nil || b2.allocationSize != 1024 {
		t.Fatalf("zero heapSize alloc = (%+v, %v), want slab size 1024", b2, err)
	}
}

func TestHotSlabRetentionQuotaRetryAndDeviceLostNoRetry(t *testing.T) {
	var props memProperties
	props.memoryTypeCount = 1
	props.memoryTypes[0] = memTypeInfo{propertyFlags: vkMemoryPropertyDeviceLocalBit, heapIndex: 0}
	props.memoryHeapCount = 1
	props.memoryHeaps[0] = memHeapInfo{size: 8192} // slab = 1024

	be := newFakeVKMemBackend()
	a := newMemAllocator(be, memAllocatorConfig{memProps: props, maxAllocCount: 2})

	// Fill 2 slabs (400B each fits 2 per 1024B slab -> 3rd opens slab 2).
	b1, _, err := a.alloc(memRequirements{size: 400, memoryTypeBits: 1}, memPolicyDeviceLocal, memKindBuffer)
	if err != nil {
		t.Fatal(err)
	}
	b2, _, err := a.alloc(memRequirements{size: 400, memoryTypeBits: 1}, memPolicyDeviceLocal, memKindBuffer)
	if err != nil {
		t.Fatal(err)
	}
	b3, _, err := a.alloc(memRequirements{size: 400, memoryTypeBits: 1}, memPolicyDeviceLocal, memKindBuffer)
	if err != nil {
		t.Fatal(err)
	}
	if a.allocCount != 2 {
		t.Fatalf("allocCount = %d, want 2", a.allocCount)
	}

	// Free b1 & b2 (slab 1 empty -> kept as 1 hot empty slab), then free b3 (slab 2 empty -> freed immediately).
	a.free(b1)
	a.free(b2)
	if a.allocCount != 2 {
		t.Fatalf("expected 1 hot empty slab retained, allocCount=%d", a.allocCount)
	}
	a.free(b3)
	if a.allocCount != 1 {
		t.Fatalf("expected second empty slab immediately freed, allocCount=%d", a.allocCount)
	}

	// Fill both quota slots again so onReclaim can prove rescanning existing slab succeeds.
	c1, _, err := a.alloc(memRequirements{size: 400, memoryTypeBits: 1}, memPolicyDeviceLocal, memKindBuffer)
	if err != nil {
		t.Fatal(err)
	}
	c2, _, err := a.alloc(memRequirements{size: 400, memoryTypeBits: 1}, memPolicyDeviceLocal, memKindBuffer)
	if err != nil {
		t.Fatal(err)
	}
	c3, _, err := a.alloc(memRequirements{size: 400, memoryTypeBits: 1}, memPolicyDeviceLocal, memKindBuffer)
	if err != nil {
		t.Fatal(err)
	}
	c4, _, err := a.alloc(memRequirements{size: 400, memoryTypeBits: 1}, memPolicyDeviceLocal, memKindBuffer)
	if err != nil {
		t.Fatal(err)
	}
	reclaimed := 0
	a.onReclaim = func() {
		reclaimed++
		a.free(c1)
	}
	// Quota reached (2/2) -> onReclaim frees c1 -> rescan reuses slab 1 without new vkAllocateMemory.
	c5, _, err := a.alloc(memRequirements{size: 400, memoryTypeBits: 1}, memPolicyDeviceLocal, memKindBuffer)
	if err != nil || reclaimed != 1 || a.allocCount != 2 {
		t.Fatalf("onReclaim reuse failed: err=%v reclaimed=%d allocCount=%d", err, reclaimed, a.allocCount)
	}

	// Dedicated alloc under full quota fails after single reclaim pass (non-recursive).
	reclaimed = 0
	a.onReclaim = func() { reclaimed++ }
	if _, res, err := a.alloc(memRequirements{size: 900, memoryTypeBits: 1}, memPolicyDeviceLocal, memKindBuffer); err == nil || res != vkErrorTooManyObjects || reclaimed != 1 {
		t.Fatalf("expected quota failure after 1 reclaim, got res=%d reclaimed=%d err=%v", res, reclaimed, err)
	}

	// Free c2/c3/c4/c5 so slabs become empty, then trigger dedicated alloc under quota -> reclaimIdleSlabs frees them and retry succeeds.
	a.free(c2)
	a.free(c3)
	a.free(c4)
	a.free(c5)
	a.onReclaim = nil
	if a.allocCount != 1 {
		t.Fatalf("expected 1 hot empty slab before dedicated retry, got %d", a.allocCount)
	}
	a.maxAllocCount = 1
	ded, _, err := a.alloc(memRequirements{size: 900, memoryTypeBits: 1}, memPolicyDeviceLocal, memKindBuffer)
	if err != nil || ded.dedicated == nil || a.allocCount != 1 {
		t.Fatalf("dedicated retry via reclaimIdleSlabs failed: ded=%+v allocCount=%d err=%v", ded, a.allocCount, err)
	}
	a.free(ded)

	// VK_ERROR_DEVICE_LOST must NEVER trigger onReclaim or retry.
	a.maxAllocCount = 4
	reclaimed = 0
	a.onReclaim = func() { reclaimed++ }
	be.allocErrs = []int32{vkErrorDeviceLost, vkSuccess}
	if _, res, err := a.alloc(memRequirements{size: 200, memoryTypeBits: 1}, memPolicyDeviceLocal, memKindBuffer); err == nil || res != vkErrorDeviceLost || reclaimed != 0 {
		t.Fatalf("DEVICE_LOST must not retry: res=%d reclaimed=%d err=%v", res, reclaimed, err)
	}

	// Retryable OOM error triggers reclaim + retry once and succeeds.
	be.allocErrs = []int32{vkErrorOutOfDeviceMemory, vkSuccess}
	okBlk, _, err := a.alloc(memRequirements{size: 200, memoryTypeBits: 1}, memPolicyDeviceLocal, memKindBuffer)
	if err != nil || okBlk == nil || reclaimed != 1 {
		t.Fatalf("OOM retry failed: blk=%+v reclaimed=%d err=%v", okBlk, reclaimed, err)
	}

	// Dedicated OOM retry success, exhausted retry cap (1 reclaim, 2 alloc calls), and DEVICE_LOST no-retry.
	reclaimed = 0
	be.allocReqs = nil
	be.allocErrs = []int32{vkErrorOutOfDeviceMemory, vkSuccess}
	dedRetryOK, _, err := a.alloc(memRequirements{size: 900, memoryTypeBits: 1}, memPolicyDeviceLocal, memKindBuffer)
	if err != nil || dedRetryOK.dedicated == nil || reclaimed != 1 || len(be.allocReqs) != 2 {
		t.Fatalf("dedicated OOM retry failed: blk=%+v reclaimed=%d allocCalls=%d err=%v", dedRetryOK, reclaimed, len(be.allocReqs), err)
	}
	a.free(dedRetryOK)

	for _, retryErr := range []int32{vkErrorOutOfDeviceMemory, vkErrorOutOfHostMemory, vkErrorTooManyObjects} {
		reclaimed = 0
		be.allocReqs = nil
		be.allocErrs = []int32{retryErr, retryErr}
		if _, res, err := a.alloc(memRequirements{size: 900, memoryTypeBits: 1}, memPolicyDeviceLocal, memKindBuffer); err == nil || res != retryErr || reclaimed != 1 || len(be.allocReqs) != 2 {
			t.Fatalf("dedicated exhausted(%d): res=%d reclaimed=%d allocCalls=%d err=%v", retryErr, res, reclaimed, len(be.allocReqs), err)
		}
	}

	reclaimed = 0
	be.allocReqs = nil
	be.allocErrs = []int32{vkErrorDeviceLost, vkSuccess}
	if _, res, err := a.alloc(memRequirements{size: 900, memoryTypeBits: 1}, memPolicyDeviceLocal, memKindBuffer); err == nil || res != vkErrorDeviceLost || reclaimed != 0 || len(be.allocReqs) != 1 {
		t.Fatalf("dedicated DEVICE_LOST must not retry: res=%d reclaimed=%d allocCalls=%d err=%v", res, reclaimed, len(be.allocReqs), err)
	}

	// free(nil), double-free idempotency, and close()-then-free(dedicated) must never double-free backend memory.
	a.free(nil)
	danglingDed, _, err := a.alloc(memRequirements{size: 900, memoryTypeBits: 1}, memPolicyDeviceLocal, memKindBuffer)
	if err != nil {
		t.Fatal(err)
	}
	be.freed = nil
	a.free(danglingDed)
	a.free(danglingDed)
	if len(be.freed) != 1 {
		t.Fatalf("double free called freeMemory %d times, want 1", len(be.freed))
	}

	legacyDed, _, err := a.alloc(memRequirements{size: 900, memoryTypeBits: 1}, memPolicyDeviceLocal, memKindBuffer)
	if err != nil {
		t.Fatal(err)
	}
	be.freed = nil
	a.close()
	freedOnClose := len(be.freed)
	a.free(legacyDed)
	if len(be.freed) != freedOnClose {
		t.Fatalf("free after close triggered duplicate freeMemory: before=%d after=%d", freedOnClose, len(be.freed))
	}
	if a.allocCount != 0 {
		t.Fatalf("close leaked allocations: allocCount=%d", a.allocCount)
	}
}

func TestMapMemoryFailureRollsBackAllocCount(t *testing.T) {
	var props memProperties
	props.memoryTypeCount = 1
	props.memoryTypes[0] = memTypeInfo{propertyFlags: vkMemoryPropertyHostVisibleBit | vkMemoryPropertyHostCoherentBit, heapIndex: 0}
	props.memoryHeapCount = 1
	props.memoryHeaps[0] = memHeapInfo{size: 8 << 20}

	be := newFakeVKMemBackend()
	a := newMemAllocator(be, memAllocatorConfig{memProps: props})
	defer a.close()

	be.mapErr = vkErrorMemoryMapFailed
	if _, res, err := a.alloc(memRequirements{size: 128, memoryTypeBits: 1}, memPolicyHostUpload, memKindBuffer); err == nil || res != vkErrorMemoryMapFailed || a.allocCount != 0 || len(be.freed) != 1 {
		t.Fatalf("slab map failure rollback: res=%d allocCount=%d freed=%v err=%v", res, a.allocCount, be.freed, err)
	}

	// Dedicated short slice must unmap + free and roll back allocCount.
	be.mapErr = vkSuccess
	be.mapShort = true
	if _, res, err := a.alloc(memRequirements{size: 128, memoryTypeBits: 1, requiresDedicated: true}, memPolicyHostUpload, memKindBuffer); err == nil || res != vkErrorMemoryMapFailed || a.allocCount != 0 || len(be.unmapped) != 1 || len(be.freed) != 2 {
		t.Fatalf("dedicated short-map rollback: res=%d allocCount=%d unmapped=%v freed=%v err=%v", res, a.allocCount, be.unmapped, be.freed, err)
	}

	// Size exceeding math.MaxInt must be rejected before calling backend mapMemory.
	if _, res, err := a.mapAllocation(1, uint64(math.MaxInt)+1); err == nil || res != vkErrorMemoryMapFailed {
		t.Fatalf("oversized mapAllocation = (%d, %v), want vkErrorMemoryMapFailed", res, err)
	}
}
