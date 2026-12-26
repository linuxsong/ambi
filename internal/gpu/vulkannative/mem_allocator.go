package vulkannative

import (
	"errors"
	"fmt"
	"math"
)

// Core Vulkan result codes, memory property bits, and limits shared across
// the pure-Go allocator and Linux ABI verification tables.
const (
	vkSuccess                 int32 = 0
	vkIncomplete              int32 = 5
	vkErrorOutOfHostMemory    int32 = -1
	vkErrorOutOfDeviceMemory  int32 = -2
	vkErrorDeviceLost         int32 = -4
	vkErrorMemoryMapFailed    int32 = -5
	vkErrorIncompatibleDriver int32 = -9
	vkErrorTooManyObjects     int32 = -10
	vkErrorFormatNotSupported int32 = -11

	vkMemoryPropertyDeviceLocalBit     uint32 = 0x00000001
	vkMemoryPropertyHostVisibleBit     uint32 = 0x00000002
	vkMemoryPropertyHostCoherentBit    uint32 = 0x00000004
	vkMemoryPropertyHostCachedBit      uint32 = 0x00000008
	vkMemoryPropertyLazilyAllocatedBit uint32 = 0x00000010
	vkMemoryPropertyProtectedBit       uint32 = 0x00000020
	vkMemoryPropertyForbiddenMask             = vkMemoryPropertyLazilyAllocatedBit | vkMemoryPropertyProtectedBit

	vkMaxMemoryTypes = 32
	vkMaxMemoryHeaps = 16

	defaultDeviceLocalSlabSize uint64 = 32 << 20
	defaultHostSlabSize        uint64 = 8 << 20
	defaultMaxMemoryAllocCount uint32 = 4096
)

var (
	errZeroAllocationSize = errors.New("vulkannative: memory allocation size must be positive")
	errAllocationOverflow = errors.New("vulkannative: memory alignment or size overflow")
	errNoMatchingMemType  = errors.New("vulkannative: no compatible Vulkan memory type")
	errAllocQuotaReached  = errors.New("vulkannative: maxMemoryAllocationCount limit reached")
)

type memBucketPolicy uint8

const (
	memPolicyDeviceLocal memBucketPolicy = iota
	memPolicyHostUpload
	memPolicyHostReadback
)

type memResKind uint8

const (
	memKindBuffer memResKind = iota
	memKindOptimalImage
)

type memBucketKey struct {
	policy       memBucketPolicy
	memTypeIndex uint32
	resKind      memResKind
	coherent     bool
}

type memRange struct {
	offset uint64
	size   uint64
}

type memTypeInfo struct {
	propertyFlags uint32
	heapIndex     uint32
}

type memHeapInfo struct {
	size uint64
}

type memProperties struct {
	memoryTypeCount uint32
	memoryTypes     [vkMaxMemoryTypes]memTypeInfo
	memoryHeapCount uint32
	memoryHeaps     [vkMaxMemoryHeaps]memHeapInfo
}

type memRequirements struct {
	size              uint64
	alignment         uint64
	memoryTypeBits    uint32
	prefersDedicated  bool
	requiresDedicated bool
	dedicatedBuffer   uint64
	dedicatedImage    uint64
}

type memAllocRequest struct {
	size            uint64
	memTypeIndex    uint32
	dedicatedBuffer uint64
	dedicatedImage  uint64
}

type vkMemBackend interface {
	allocateMemory(req memAllocRequest) (uint64, int32)
	freeMemory(mem uint64)
	mapMemory(mem uint64, size uint64) ([]byte, int32)
	unmapMemory(mem uint64)
	flushMappedMemoryRange(mem, offset, size uint64) int32
	invalidateMappedMemoryRange(mem, offset, size uint64) int32
}

type memSlab struct {
	key        memBucketKey
	mem        uint64
	size       uint64
	mapped     []byte
	freeRanges []memRange
	liveAllocs int
}

type memDedicated struct {
	mem      uint64
	size     uint64
	mapped   []byte
	coherent bool
}

type memBlock struct {
	mem            uint64
	offset         uint64
	size           uint64
	allocSize      uint64
	allocationSize uint64
	memTypeIndex   uint32
	coherent       bool
	mapped         []byte
	slab           *memSlab
	dedicated      *memDedicated
	freed          bool
}

type memAllocatorConfig struct {
	memProps            memProperties
	maxAllocCount       uint32
	nonCoherentAtomSize uint64
	maxAllocSize        uint64
	onReclaim           func()
}

type memAllocator struct {
	backend             vkMemBackend
	buckets             map[memBucketKey][]*memSlab
	dedicated           map[uint64]*memDedicated
	allocCount          uint32
	maxAllocCount       uint32
	nonCoherentAtomSize uint64
	maxAllocSize        uint64
	memProps            memProperties
	onReclaim           func()
}

func newMemAllocator(backend vkMemBackend, cfg memAllocatorConfig) *memAllocator {
	maxCount := cfg.maxAllocCount
	if maxCount == 0 {
		maxCount = defaultMaxMemoryAllocCount
	}
	atom := cfg.nonCoherentAtomSize
	if atom == 0 {
		atom = 1
	}
	return &memAllocator{
		backend:             backend,
		buckets:             make(map[memBucketKey][]*memSlab),
		dedicated:           make(map[uint64]*memDedicated),
		maxAllocCount:       maxCount,
		nonCoherentAtomSize: atom,
		maxAllocSize:        cfg.maxAllocSize,
		memProps:            cfg.memProps,
		onReclaim:           cfg.onReclaim,
	}
}

type memPref struct {
	required uint32
	forbid   uint32
}

func findMemoryType(props memProperties, typeBits uint32, policy memBucketPolicy) (memType uint32, coherent, ok bool) {
	var prefs []memPref
	switch policy {
	case memPolicyDeviceLocal:
		prefs = []memPref{
			{required: vkMemoryPropertyDeviceLocalBit, forbid: vkMemoryPropertyHostVisibleBit},
			{required: vkMemoryPropertyDeviceLocalBit},
		}
	case memPolicyHostUpload:
		prefs = []memPref{
			{required: vkMemoryPropertyDeviceLocalBit | vkMemoryPropertyHostVisibleBit | vkMemoryPropertyHostCoherentBit},
			{required: vkMemoryPropertyHostVisibleBit | vkMemoryPropertyHostCoherentBit},
			{required: vkMemoryPropertyHostVisibleBit},
		}
	case memPolicyHostReadback:
		prefs = []memPref{
			{required: vkMemoryPropertyHostVisibleBit | vkMemoryPropertyHostCoherentBit | vkMemoryPropertyHostCachedBit},
			{required: vkMemoryPropertyHostVisibleBit | vkMemoryPropertyHostCachedBit},
			{required: vkMemoryPropertyHostVisibleBit | vkMemoryPropertyHostCoherentBit},
			{required: vkMemoryPropertyHostVisibleBit},
		}
	default:
		return 0, false, false
	}

	count := min(int(props.memoryTypeCount), len(props.memoryTypes))
	for _, pref := range prefs {
		for i := range count {
			if typeBits&(uint32(1)<<uint32(i)) == 0 {
				continue
			}
			flags := props.memoryTypes[i].propertyFlags
			if flags&vkMemoryPropertyForbiddenMask != 0 {
				continue
			}
			if pref.forbid != 0 && flags&pref.forbid != 0 {
				continue
			}
			if flags&pref.required == pref.required {
				return uint32(i), flags&vkMemoryPropertyHostCoherentBit != 0, true
			}
		}
	}
	return 0, false, false
}

func gcd(a, b uint64) uint64 {
	for b != 0 {
		a, b = b, a%b
	}
	return a
}

func lcmChecked(a, b uint64) (uint64, bool) {
	if a == 0 {
		a = 1
	}
	if b == 0 {
		b = 1
	}
	g := gcd(a, b)
	q := a / g
	if q > math.MaxUint64/b {
		return 0, false
	}
	return q * b, true
}

func addChecked(a, b uint64) (uint64, bool) {
	if a > math.MaxUint64-b {
		return 0, false
	}
	return a + b, true
}

func alignUpChecked(v, align uint64) (uint64, bool) {
	if align <= 1 {
		return v, true
	}
	rem := v % align
	if rem == 0 {
		return v, true
	}
	return addChecked(v, align-rem)
}

func alignDown(v, align uint64) uint64 {
	if align <= 1 {
		return v
	}
	return v - v%align
}

func isRetryableAllocResult(res int32) bool {
	return res == vkErrorOutOfHostMemory || res == vkErrorOutOfDeviceMemory || res == vkErrorTooManyObjects
}

func (a *memAllocator) computeSlabSize(policy memBucketPolicy, memTypeIndex uint32, effAlign uint64) (uint64, bool) {
	base := defaultHostSlabSize
	if policy == memPolicyDeviceLocal {
		base = defaultDeviceLocalSlabSize
	}
	if a.maxAllocSize > 0 && base > a.maxAllocSize {
		base = a.maxAllocSize
	}
	heapIdx := a.memProps.memoryTypes[memTypeIndex].heapIndex
	if heapIdx < a.memProps.memoryHeapCount && int(heapIdx) < len(a.memProps.memoryHeaps) {
		if heapSize := a.memProps.memoryHeaps[heapIdx].size; heapSize > 0 {
			if eighth := heapSize / 8; eighth < base {
				base = eighth
			}
		}
	}
	if effAlign > 1 {
		base = alignDown(base, effAlign)
	}
	if base == 0 || base < effAlign {
		return 0, false
	}
	return base, true
}

func (a *memAllocator) alloc(req memRequirements, policy memBucketPolicy, resKind memResKind) (*memBlock, int32, error) {
	if req.size == 0 {
		return nil, vkErrorOutOfDeviceMemory, errZeroAllocationSize
	}
	memType, coherent, ok := findMemoryType(a.memProps, req.memoryTypeBits, policy)
	if !ok {
		return nil, vkErrorOutOfDeviceMemory, fmt.Errorf("%w (bits=%#x policy=%d)", errNoMatchingMemType, req.memoryTypeBits, policy)
	}

	reqAlign := max(req.alignment, 1)
	effAlign := reqAlign
	allocSize := req.size
	if !coherent {
		var lcmOK, sizeOK bool
		effAlign, lcmOK = lcmChecked(reqAlign, a.nonCoherentAtomSize)
		allocSize, sizeOK = alignUpChecked(req.size, a.nonCoherentAtomSize)
		if !lcmOK || !sizeOK {
			return nil, vkErrorOutOfDeviceMemory, errAllocationOverflow
		}
	}

	needMap := policy != memPolicyDeviceLocal
	slabSize, slabOK := a.computeSlabSize(policy, memType, effAlign)
	forceDedicated := req.requiresDedicated || req.prefersDedicated
	if forceDedicated || !slabOK || allocSize > slabSize/2 {
		dedReq := memAllocRequest{
			size:            req.size,
			memTypeIndex:    memType,
			dedicatedBuffer: req.dedicatedBuffer,
			dedicatedImage:  req.dedicatedImage,
		}
		return a.allocDedicatedWithRetry(dedReq, coherent, needMap)
	}

	key := memBucketKey{
		policy:       policy,
		memTypeIndex: memType,
		resKind:      resKind,
		coherent:     coherent,
	}
	return a.allocSlabWithRetry(key, slabSize, effAlign, allocSize, req.size, needMap)
}

func (a *memAllocator) allocDedicatedWithRetry(req memAllocRequest, coherent, needMap bool) (*memBlock, int32, error) {
	blk, res, err := a.tryAllocDedicated(req, coherent, needMap)
	if err == nil || !isRetryableAllocResult(res) {
		return blk, res, err
	}
	// Single non-recursive reclaim pass on quota/OOM; DEVICE_LOST never retries.
	if a.onReclaim != nil {
		a.onReclaim()
	}
	a.reclaimIdleSlabs()
	return a.tryAllocDedicated(req, coherent, needMap)
}

func (a *memAllocator) tryAllocDedicated(req memAllocRequest, coherent, needMap bool) (*memBlock, int32, error) {
	if a.allocCount >= a.maxAllocCount {
		return nil, vkErrorTooManyObjects, errAllocQuotaReached
	}
	mem, res := a.backend.allocateMemory(req)
	if res != vkSuccess {
		return nil, res, fmt.Errorf("vulkannative: vkAllocateMemory(dedicated): VkResult %d", res)
	}
	a.allocCount++

	var mapped []byte
	if needMap {
		var mapErr error
		mapped, res, mapErr = a.mapAllocation(mem, req.size)
		if mapErr != nil {
			a.releaseMemRecord(mem, nil)
			return nil, res, mapErr
		}
	}

	rec := &memDedicated{
		mem:      mem,
		size:     req.size,
		mapped:   mapped,
		coherent: coherent,
	}
	a.dedicated[mem] = rec
	return &memBlock{
		mem:            mem,
		offset:         0,
		size:           req.size,
		allocSize:      req.size,
		allocationSize: req.size,
		memTypeIndex:   req.memTypeIndex,
		coherent:       coherent,
		mapped:         mapped,
		dedicated:      rec,
	}, vkSuccess, nil
}

func (a *memAllocator) allocSlabWithRetry(key memBucketKey, slabSize, effAlign, allocSize, reqSize uint64, needMap bool) (*memBlock, int32, error) {
	if blk := a.tryCarveExistingSlab(key, effAlign, allocSize, reqSize); blk != nil {
		return blk, vkSuccess, nil
	}
	blk, res, err := a.allocateSlabAndCarve(key, slabSize, effAlign, allocSize, reqSize, needMap)
	if err == nil || !isRetryableAllocResult(res) {
		return blk, res, err
	}
	// Single non-recursive reclaim pass: let caller return retired blocks,
	// rescan existing slabs before releasing empty ones, then retry once.
	if a.onReclaim != nil {
		a.onReclaim()
	}
	if reused := a.tryCarveExistingSlab(key, effAlign, allocSize, reqSize); reused != nil {
		return reused, vkSuccess, nil
	}
	a.reclaimIdleSlabs()
	return a.allocateSlabAndCarve(key, slabSize, effAlign, allocSize, reqSize, needMap)
}

func (a *memAllocator) tryCarveExistingSlab(key memBucketKey, effAlign, allocSize, reqSize uint64) *memBlock {
	slabs := a.buckets[key]
	for _, s := range slabs {
		idx, off, ok := findAlignedRange(s.freeRanges, effAlign, allocSize)
		if !ok {
			continue
		}
		carveRange(&s.freeRanges, idx, off, allocSize)
		s.liveAllocs++
		var mapped []byte
		if s.mapped != nil {
			mapped = s.mapped[off : off+reqSize]
		}
		return &memBlock{
			mem:            s.mem,
			offset:         off,
			size:           reqSize,
			allocSize:      allocSize,
			allocationSize: s.size,
			memTypeIndex:   key.memTypeIndex,
			coherent:       key.coherent,
			mapped:         mapped,
			slab:           s,
		}
	}
	return nil
}

func (a *memAllocator) allocateSlabAndCarve(key memBucketKey, slabSize, effAlign, allocSize, reqSize uint64, needMap bool) (*memBlock, int32, error) {
	if a.allocCount >= a.maxAllocCount {
		return nil, vkErrorTooManyObjects, errAllocQuotaReached
	}
	mem, res := a.backend.allocateMemory(memAllocRequest{
		size:         slabSize,
		memTypeIndex: key.memTypeIndex,
	})
	if res != vkSuccess {
		return nil, res, fmt.Errorf("vulkannative: vkAllocateMemory(slab): VkResult %d", res)
	}
	a.allocCount++

	var mapped []byte
	if needMap {
		var mapErr error
		mapped, res, mapErr = a.mapAllocation(mem, slabSize)
		if mapErr != nil {
			a.releaseMemRecord(mem, nil)
			return nil, res, mapErr
		}
	}

	s := &memSlab{
		key:        key,
		mem:        mem,
		size:       slabSize,
		mapped:     mapped,
		freeRanges: []memRange{{offset: 0, size: slabSize}},
	}
	a.buckets[key] = append(a.buckets[key], s)
	return a.tryCarveExistingSlab(key, effAlign, allocSize, reqSize), vkSuccess, nil
}

func (a *memAllocator) mapAllocation(mem, size uint64) ([]byte, int32, error) {
	if size > uint64(math.MaxInt) {
		return nil, vkErrorMemoryMapFailed, fmt.Errorf("vulkannative: map size %d exceeds int", size)
	}
	mapped, res := a.backend.mapMemory(mem, size)
	if res != vkSuccess {
		return nil, res, fmt.Errorf("vulkannative: vkMapMemory: VkResult %d", res)
	}
	if uint64(len(mapped)) < size {
		a.backend.unmapMemory(mem)
		return nil, vkErrorMemoryMapFailed, fmt.Errorf("vulkannative: vkMapMemory returned short slice %d < %d", len(mapped), size)
	}
	return mapped[:int(size)], vkSuccess, nil
}

func (a *memAllocator) releaseMemRecord(mem uint64, mapped *[]byte) {
	if mapped != nil && *mapped != nil {
		*mapped = nil
		a.backend.unmapMemory(mem)
	}
	if mem != 0 {
		a.backend.freeMemory(mem)
		if a.allocCount > 0 {
			a.allocCount--
		}
	}
}

func (a *memAllocator) free(b *memBlock) {
	if b == nil || b.freed {
		return
	}
	b.freed = true
	b.mapped = nil
	if b.dedicated != nil {
		rec := b.dedicated
		b.dedicated = nil
		if _, exists := a.dedicated[rec.mem]; exists {
			delete(a.dedicated, rec.mem)
			a.releaseMemRecord(rec.mem, &rec.mapped)
			rec.mem = 0
		}
		return
	}
	s := b.slab
	if s == nil {
		return
	}
	b.slab = nil
	insertAndCoalesceRange(&s.freeRanges, memRange{offset: b.offset, size: b.allocSize})
	s.liveAllocs--
	if s.liveAllocs != 0 {
		return
	}
	slabs := a.buckets[s.key]
	idleCount := 0
	for _, cand := range slabs {
		if cand.liveAllocs == 0 {
			idleCount++
		}
	}
	// Keep at most one hot empty slab per bucket; release any extra empty slab immediately.
	if idleCount <= 1 {
		return
	}
	for i, cand := range slabs {
		if cand != s {
			continue
		}
		copy(slabs[i:], slabs[i+1:])
		slabs[len(slabs)-1] = nil
		a.buckets[s.key] = slabs[:len(slabs)-1]
		a.releaseMemRecord(s.mem, &s.mapped)
		s.mem = 0
		return
	}
}

func (a *memAllocator) reclaimIdleSlabs() {
	for key, slabs := range a.buckets {
		kept := slabs[:0]
		for _, s := range slabs {
			if s.liveAllocs == 0 {
				a.releaseMemRecord(s.mem, &s.mapped)
				continue
			}
			kept = append(kept, s)
		}
		if len(kept) == 0 {
			delete(a.buckets, key)
			continue
		}
		clear(slabs[len(kept):])
		a.buckets[key] = kept
	}
}

func (a *memAllocator) close() {
	for key, slabs := range a.buckets {
		for _, s := range slabs {
			a.releaseMemRecord(s.mem, &s.mapped)
			s.mem = 0
		}
		delete(a.buckets, key)
	}
	for mem, rec := range a.dedicated {
		delete(a.dedicated, mem)
		a.releaseMemRecord(rec.mem, &rec.mapped)
		rec.mem = 0
	}
}

func (a *memAllocator) flushRange(b *memBlock, relOffset, size uint64) int32 {
	alignedOff, alignedSize, ok := a.computeNonCoherentRange(b, relOffset, size)
	if !ok {
		return vkSuccess
	}
	return a.backend.flushMappedMemoryRange(b.mem, alignedOff, alignedSize)
}

func (a *memAllocator) invalidateRange(b *memBlock, relOffset, size uint64) int32 {
	alignedOff, alignedSize, ok := a.computeNonCoherentRange(b, relOffset, size)
	if !ok {
		return vkSuccess
	}
	return a.backend.invalidateMappedMemoryRange(b.mem, alignedOff, alignedSize)
}

func (a *memAllocator) computeNonCoherentRange(b *memBlock, relOffset, size uint64) (alignedOff, alignedSize uint64, ok bool) {
	if b == nil || b.freed || b.coherent || size == 0 || b.mem == 0 || len(b.mapped) == 0 {
		return 0, 0, false
	}
	limitEnd, ok := addChecked(b.offset, b.allocSize)
	if !ok || limitEnd > b.allocationSize {
		limitEnd = b.allocationSize
	}
	start, ok := addChecked(b.offset, relOffset)
	if !ok || start >= limitEnd {
		return 0, 0, false
	}
	end, ok := addChecked(start, size)
	if !ok || end > limitEnd {
		end = limitEnd
	}
	alignedStart := alignDown(start, a.nonCoherentAtomSize)
	alignedEnd, ok := alignUpChecked(end, a.nonCoherentAtomSize)
	if !ok || alignedEnd > limitEnd {
		alignedEnd = limitEnd
	}
	if alignedEnd <= alignedStart {
		return 0, 0, false
	}
	return alignedStart, alignedEnd - alignedStart, true
}

func findAlignedRange(ranges []memRange, align, size uint64) (idx int, alignedOffset uint64, ok bool) {
	for i, r := range ranges {
		aligned, alignOK := alignUpChecked(r.offset, align)
		if !alignOK {
			continue
		}
		pad := aligned - r.offset
		if pad > r.size {
			continue
		}
		if r.size-pad >= size {
			return i, aligned, true
		}
	}
	return -1, 0, false
}

func carveRange(ranges *[]memRange, idx int, alignedOffset, size uint64) {
	rs := *ranges
	r := rs[idx]
	prefix := alignedOffset - r.offset
	end := alignedOffset + size
	rEnd := r.offset + r.size
	suffix := rEnd - end
	switch {
	case prefix == 0 && suffix == 0:
		rs = append(rs[:idx], rs[idx+1:]...)
		*ranges = rs
	case prefix == 0:
		rs[idx] = memRange{offset: end, size: suffix}
	case suffix == 0:
		rs[idx] = memRange{offset: r.offset, size: prefix}
	default:
		rs[idx] = memRange{offset: r.offset, size: prefix}
		right := memRange{offset: end, size: suffix}
		rs = append(rs, memRange{})
		copy(rs[idx+2:], rs[idx+1:])
		rs[idx+1] = right
		*ranges = rs
	}
}

func insertAndCoalesceRange(ranges *[]memRange, r memRange) {
	if r.size == 0 {
		return
	}
	rs := *ranges
	idx := 0
	for idx < len(rs) && rs[idx].offset < r.offset {
		idx++
	}
	mergeLeft := idx > 0 && rs[idx-1].offset+rs[idx-1].size == r.offset
	mergeRight := idx < len(rs) && r.offset+r.size == rs[idx].offset
	switch {
	case mergeLeft && mergeRight:
		rs[idx-1].size += r.size + rs[idx].size
		rs = append(rs[:idx], rs[idx+1:]...)
		*ranges = rs
	case mergeLeft:
		rs[idx-1].size += r.size
	case mergeRight:
		rs[idx].offset = r.offset
		rs[idx].size += r.size
	default:
		rs = append(rs, memRange{})
		copy(rs[idx+1:], rs[idx:])
		rs[idx] = r
		*ranges = rs
	}
}
