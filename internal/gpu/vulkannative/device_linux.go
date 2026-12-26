//go:build linux && !android && (amd64 || arm64)

package vulkannative

import (
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
)

var _ webgpu.RenderDevice = (*Device)(nil)

type deviceCloseState uint32

const (
	deviceOpen deviceCloseState = iota
	deviceClosingDraining
	deviceClosingAwaitingReads
	deviceClosed
)

type deviceHealthState uint32

const (
	deviceHealthy deviceHealthState = iota
	deviceFaulted
	deviceLost
)

const (
	fencePollBudget      = 500 * time.Millisecond
	fencePollStepInitial = 100 * time.Microsecond
	fencePollStepMid     = 1 * time.Millisecond
	fencePollStepMax     = 5 * time.Millisecond
)

type refCountedRes interface {
	refsPtr() *uint32
	destroyLocked(d *Device)
}

type renderPassKey struct {
	format      uint32
	finalLayout uint32
}

type fbKey struct {
	view        uint64
	format      uint32
	finalLayout uint32
	width       uint32
	height      uint32
}

type descPoolQuota struct {
	maxSets        uint32
	uniformBuffers uint32
	storageBuffers uint32
	sampledImages  uint32
	samplers       uint32
}

var defaultDescPoolQuota = descPoolQuota{
	maxSets:        32,
	uniformBuffers: 64,
	storageBuffers: 64,
	sampledImages:  64,
	samplers:       64,
}

type descPoolChunk struct {
	vkPool uint64
}

type k1SlotState struct {
	cmdPool                 uint64
	submitFence             uint64
	inFlightFencePending    bool
	inFlightCmds            []*cmdBufRes
	inFlightInitTextures    []*imageRes
	retiredQuarantine       []refCountedRes
	quarantineCBs           []uintptr
	teardownAbortedInFlight bool

	// Test hooks; zero values use real Vulkan calls and wall clock.
	pollStatusHook func(fence uint64) int32
	nowHook        func() time.Time
	sleepHook      func(time.Duration)
}

type pendingTransferState struct {
	vkCB             uintptr
	recording        bool
	dirtyDstTextures map[*imageRes]struct{}
	recordingLayouts map[*imageRes]uint32
	refs             []refCountedRes
}

type mappedReadNode struct {
	buf  *bufferRes
	prev *mappedReadNode
}

type deviceLimits struct {
	graphicsQueueFamily                uint32
	maxImageDimension2D                uint32
	maxFramebufferWidth                uint32
	maxFramebufferHeight               uint32
	optimalBufferCopyOffsetAlignment   uint64
	optimalBufferCopyRowPitchAlignment uint64
	minUniformBufferOffsetAlignment    uint64
	minStorageBufferOffsetAlignment    uint64
	maxUniformBufferRange              uint32
	maxStorageBufferRange              uint32
	maxVertexInputBindingStride        uint32
	maxVertexInputAttributeOffset      uint32
	maxVertexInputAttributes           uint32
	maxMemoryAllocationCount           uint32
	nonCoherentAtomSize                uint64
	maxMemoryAllocationSize            uint64
}

// Device owns a Vulkan 1.2 instance, logical device, graphics queue, K=1
// submission slot, pure-Go memory allocator, descriptor pools, render-pass
// templates, framebuffer cache, and tracked RenderDevice handles.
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
	queue          uintptr
	devFn          vkDeviceAPI
	scratch        *vkABIScratch

	memAlloc         *memAllocator
	nextHandle       uint64
	handles          map[uint64]any
	reading          *mappedReadNode
	k1Slot           k1SlotState
	pendingTransfer  pendingTransferState
	renderPasses     map[renderPassKey]uint64
	framebufferCache map[fbKey]uint64
	descPools        []*descPoolChunk
	descQuota        descPoolQuota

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
) (*Device, error) {
	backend := &linuxVKMemBackend{
		devAPI:  devFn,
		device:  device,
		scratch: devScratch,
	}
	limits := deviceLimits{
		graphicsQueueFamily:                selected.snap.graphicsQueueFamily,
		maxImageDimension2D:                selected.snap.maxImageDimension2D,
		maxFramebufferWidth:                selected.snap.maxFramebufferWidth,
		maxFramebufferHeight:               selected.snap.maxFramebufferHeight,
		optimalBufferCopyOffsetAlignment:   selected.snap.optimalBufferCopyOffsetAlignment,
		optimalBufferCopyRowPitchAlignment: selected.snap.optimalBufferCopyRowPitchAlignment,
		minUniformBufferOffsetAlignment:    selected.snap.minUniformBufferOffsetAlignment,
		minStorageBufferOffsetAlignment:    selected.snap.minStorageBufferOffsetAlignment,
		maxUniformBufferRange:              selected.snap.maxUniformBufferRange,
		maxStorageBufferRange:              selected.snap.maxStorageBufferRange,
		maxVertexInputBindingStride:        selected.snap.maxVertexInputBindingStride,
		maxVertexInputAttributeOffset:      selected.snap.maxVertexInputAttributeOffset,
		maxVertexInputAttributes:           selected.snap.maxVertexInputAttributes,
		maxMemoryAllocationCount:           selected.snap.maxMemoryAllocationCount,
		nonCoherentAtomSize:                selected.snap.nonCoherentAtomSize,
		maxMemoryAllocationSize:            selected.snap.maxMemoryAllocationSize,
	}
	alloc := newMemAllocator(backend, memAllocatorConfig{
		memProps:            selected.snap.memProps,
		maxAllocCount:       limits.maxMemoryAllocationCount,
		nonCoherentAtomSize: limits.nonCoherentAtomSize,
		maxAllocSize:        limits.maxMemoryAllocationSize,
	})
	d := &Device{
		instance:         instance,
		instFn:           instFn,
		messenger:        messenger,
		collectorToken:   collectorToken,
		collector:        collector,
		physDevice:       selected.phys,
		device:           device,
		devFn:            devFn,
		scratch:          devScratch,
		memAlloc:         alloc,
		nextHandle:       1,
		handles:          make(map[uint64]any, 64),
		renderPasses:     make(map[renderPassKey]uint64, 6),
		framebufferCache: make(map[fbKey]uint64, 16),
		descQuota:        defaultDescPoolQuota,
		limits:           limits,
		adapterInfo:      selected.snap.adapterInfo,
		report:           report,
	}

	if err := d.initDeviceObjectsLocked(); err != nil {
		// Unwind only objects created inside newVulkanDevice; caller owns
		// devScratch and VkDevice teardown on error.
		d.destroyInitObjectsLocked()
		alloc.close()
		return nil, err
	}
	return d, nil
}

func (d *Device) initDeviceObjectsLocked() error {
	queue, err := d.vkGetDeviceQueueLocked(d.limits.graphicsQueueFamily)
	if err != nil {
		return err
	}
	d.queue = queue

	pool, err := d.vkCreateCommandPoolLocked(d.limits.graphicsQueueFamily)
	if err != nil {
		return err
	}
	d.k1Slot.cmdPool = pool

	fence, err := d.vkCreateFenceLocked()
	if err != nil {
		return err
	}
	d.k1Slot.submitFence = fence

	formats := [3]uint32{vkFormatR8Unorm, vkFormatR8G8B8A8Unorm, vkFormatB8G8R8A8Unorm}
	layouts := [2]uint32{vkImageLayoutColorAttachmentOptimal, vkImageLayoutShaderReadOnlyOptimal}
	for _, format := range formats {
		for _, finalLayout := range layouts {
			rp, rpErr := d.vkCreateRenderPassTemplateLocked(format, finalLayout)
			if rpErr != nil {
				return rpErr
			}
			d.renderPasses[renderPassKey{format: format, finalLayout: finalLayout}] = rp
		}
	}
	return nil
}

func (d *Device) destroyInitObjectsLocked() {
	if d.devFn == nil || d.device == 0 {
		return
	}
	for key, rp := range d.renderPasses {
		delete(d.renderPasses, key)
		if rp != 0 {
			d.devFn.destroyRenderPass(d.device, rp)
		}
	}
	if d.k1Slot.submitFence != 0 {
		d.devFn.destroyFence(d.device, d.k1Slot.submitFence)
		d.k1Slot.submitFence = 0
	}
	if d.k1Slot.cmdPool != 0 {
		d.devFn.destroyCommandPool(d.device, d.k1Slot.cmdPool)
		d.k1Slot.cmdPool = 0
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

// ValidationSummary reports whether validation and synchronization validation
// were enabled on d along with captured error/warning counts and details.
// Safe to call after Close().
func (d *Device) ValidationSummary() (enabled, syncValEnabled bool, errs, warns int, detail string) {
	if d == nil {
		return false, false, 0, 0, ""
	}
	d.mu.Lock()
	col := d.collector
	d.mu.Unlock()
	if col == nil {
		return false, false, 0, 0, ""
	}
	syncValEnabled, errs, warns, detail = col.detailedSummary()
	return true, syncValEnabled, errs, warns, detail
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

func (d *Device) isFaulted() bool {
	return d != nil && d.healthState.Load() != uint32(deviceHealthy)
}

func (d *Device) recordFault(err error) {
	if err == nil {
		return
	}
	wrapped := webgpu.WrapStage(webgpu.StageDevice, err)
	d.faultMu.Lock()
	if d.fault == nil {
		d.fault = wrapped
	}
	if d.healthState.Load() == uint32(deviceHealthy) {
		d.healthState.Store(uint32(deviceFaulted))
	}
	d.faultMu.Unlock()
}

func (d *Device) recordDeviceLost(err error) {
	if err == nil {
		err = errors.New("vulkannative: device lost")
	}
	wrapped := webgpu.ForceStage(webgpu.StageDeviceLost, err)
	d.faultMu.Lock()
	if d.fault == nil {
		d.fault = wrapped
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

func (d *Device) failValidation(format string, args ...any) {
	d.recordFault(fmt.Errorf("vulkannative: "+format, args...))
}

func (d *Device) hasNativeDeviceLocked() bool {
	return d.devFn != nil && d.device != 0
}

func (d *Device) unusableLocked() bool {
	return d.closeState.Load() != uint32(deviceOpen) || d.isFaulted() || d.k1Slot.inFlightFencePending
}

func (d *Device) registerLocked(v any) uint64 {
	id := d.nextHandle
	d.nextHandle++
	d.handles[id] = v
	return id
}

func lookup[T any](d *Device, id uint64, op string) (T, bool) {
	var zero T
	if id == 0 {
		d.failValidation("%s invalid handle 0", op)
		return zero, false
	}
	v, ok := d.handles[id]
	if !ok {
		d.failValidation("%s invalid or released handle %d", op, id)
		return zero, false
	}
	res, ok := v.(T)
	if !ok {
		d.failValidation("%s handle %d has mismatched type", op, id)
		return zero, false
	}
	return res, true
}

func (d *Device) retainRefLocked(r refCountedRes) {
	if r == nil {
		return
	}
	*r.refsPtr()++
}

func (d *Device) releaseRefLocked(r refCountedRes) {
	if r == nil {
		return
	}
	p := r.refsPtr()
	if *p == 0 {
		return
	}
	*p--
	if *p != 0 {
		return
	}
	// While a submission fence is unresolved, quarantine the entire parent
	// object without decrementing its child references or destroying handles.
	if d.k1Slot.inFlightFencePending {
		d.k1Slot.retiredQuarantine = append(d.k1Slot.retiredQuarantine, r)
		return
	}
	r.destroyLocked(d)
}

func (d *Device) freeOrQuarantineCBLocked(cb uintptr) {
	if cb == 0 {
		return
	}
	if d.k1Slot.inFlightFencePending {
		d.k1Slot.quarantineCBs = append(d.k1Slot.quarantineCBs, cb)
		return
	}
	d.vkFreeOneCommandBufferLocked(cb)
}

func isTerminalFenceResult(res int32) bool {
	return res == vkSuccess || res == vkErrorDeviceLost
}

func (d *Device) pollFenceStatusLocked() int32 {
	if d.k1Slot.pollStatusHook != nil {
		return d.k1Slot.pollStatusHook(d.k1Slot.submitFence)
	}
	return d.devFn.getFenceStatus(d.device, d.k1Slot.submitFence)
}

func (d *Device) pollFenceUntilDoneLocked() int32 {
	nowFn := time.Now
	if d.k1Slot.nowHook != nil {
		nowFn = d.k1Slot.nowHook
	}
	sleepFn := time.Sleep
	if d.k1Slot.sleepHook != nil {
		sleepFn = d.k1Slot.sleepHook
	}
	deadline := nowFn().Add(fencePollBudget)
	step := fencePollStepInitial
	var lastRes int32
	for {
		res := d.pollFenceStatusLocked()
		lastRes = res
		if isTerminalFenceResult(res) {
			return res
		}
		if res != vkNotReady {
			d.recordVKResult("vkGetFenceStatus", res)
		}
		now := nowFn()
		if !now.Before(deadline) {
			return lastRes
		}
		wait := min(step, deadline.Sub(now))
		sleepFn(wait)
		if step < fencePollStepMid {
			step = fencePollStepMid
		} else if step < fencePollStepMax {
			step = fencePollStepMax
		}
	}
}

func (d *Device) drainInFlightLocked(advanceLayouts bool) {
	d.k1Slot.inFlightFencePending = false

	initTex := d.k1Slot.inFlightInitTextures
	d.k1Slot.inFlightInitTextures = nil
	if advanceLayouts {
		for _, tex := range initTex {
			if tex != nil {
				tex.execLayout = tex.steadyLayout
			}
		}
		if d.k1Slot.submitFence != 0 && d.devFn != nil && d.device != 0 {
			res := d.vkResetSubmitFenceLocked()
			d.recordVKResult("vkResetFences", res)
		}
	}

	// Drain in strict order: inFlightCmds -> inFlightInitTextures ->
	// quarantineCBs -> retiredQuarantine, clearing slots to nil before [:0].
	cmds := d.k1Slot.inFlightCmds
	d.k1Slot.inFlightCmds = nil
	for i, cmd := range cmds {
		cmds[i] = nil
		d.releaseRefLocked(cmd)
	}
	d.k1Slot.inFlightCmds = cmds[:0]

	for i, tex := range initTex {
		initTex[i] = nil
		d.releaseRefLocked(tex)
	}
	d.k1Slot.inFlightInitTextures = initTex[:0]

	cbs := d.k1Slot.quarantineCBs
	d.k1Slot.quarantineCBs = nil
	for i, cb := range cbs {
		cbs[i] = 0
		d.vkFreeOneCommandBufferLocked(cb)
	}
	d.k1Slot.quarantineCBs = cbs[:0]

	retired := d.k1Slot.retiredQuarantine
	d.k1Slot.retiredQuarantine = nil
	for i, r := range retired {
		retired[i] = nil
		// refs already reached 0 on enqueue (guarding against duplicate
		// queueing), so destroy directly instead of calling releaseRefLocked.
		r.destroyLocked(d)
	}
	d.k1Slot.retiredQuarantine = retired[:0]
}

func (d *Device) drainPendingFenceLocked() {
	if !d.k1Slot.inFlightFencePending || d.devFn == nil || d.device == 0 {
		return
	}
	res := d.devFn.deviceWaitIdle(d.device)
	if isTerminalFenceResult(res) {
		if res == vkErrorDeviceLost {
			d.recordVKResult("vkDeviceWaitIdle", res)
		}
		d.drainInFlightLocked(res == vkSuccess)
		return
	}
	d.recordVKResult("vkDeviceWaitIdle", res)
	pollRes := d.pollFenceUntilDoneLocked()
	if isTerminalFenceResult(pollRes) {
		if pollRes == vkErrorDeviceLost {
			d.recordVKResult("vkGetFenceStatus", pollRes)
		}
		d.drainInFlightLocked(pollRes == vkSuccess)
	}
}

// WaitIdle waits for queued device work to finish when d is open and not lost.
// Faulted (non-lost) devices still allow WaitIdle so an unresolved OOM fence
// can drain safely without clearing the sticky fault.
func (d *Device) WaitIdle() {
	if d == nil {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closeState.Load() != uint32(deviceOpen) || d.DeviceLost() || d.devFn == nil || d.device == 0 {
		return
	}
	if d.k1Slot.inFlightFencePending {
		d.drainPendingFenceLocked()
		return
	}
	res := d.devFn.deviceWaitIdle(d.device)
	d.recordVKResult("vkDeviceWaitIdle", res)
}

// Close idempotently drains the device (unless lost or awaiting active MapRead
// callbacks), destroys tracked child objects in DAG order, releases allocator
// memory, destroys Vulkan handles, unregisters the debug collector, and frees
// the exclusive ABI scratch buffer.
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

	if d.k1Slot.inFlightFencePending {
		if !d.DeviceLost() {
			d.drainPendingFenceLocked()
		} else {
			d.drainInFlightLocked(false)
		}
	} else if !d.DeviceLost() && d.devFn != nil && d.device != 0 {
		res := d.devFn.deviceWaitIdle(d.device)
		d.recordVKResult("vkDeviceWaitIdle", res)
	}

	d.closeState.Store(uint32(deviceClosingAwaitingReads))
	if d.reading != nil {
		return
	}
	d.finishCloseLocked()
}

func (d *Device) finishCloseLocked() {
	if d.k1Slot.inFlightFencePending {
		// Controlled Orphan (#102): fence state remains indeterminate after OOM
		// and bounded vkGetFenceStatus polling, so skip every Vulkan teardown
		// call and leave driver reclamation to process exit.
		d.orphanOnCloseLocked()
		return
	}

	d.discardPendingTransferLocked()

	// First pass closes any active render pass so its handle is removed from
	// d.handles before the resource release pass runs.
	for _, v := range d.handles {
		if enc, ok := v.(*encoderRes); ok {
			enc.closeActivePassLocked(d, false)
		}
	}
	for id, v := range d.handles {
		delete(d.handles, id)
		d.releaseHandleValueLocked(v)
	}

	d.destroyAllFramebuffersLocked()
	d.destroyDescPoolsLocked()
	d.destroyInitObjectsLocked()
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

func (d *Device) orphanOnCloseLocked() {
	if d.collectorToken != 0 {
		unregisterDebugCollector(d.collectorToken)
		d.collectorToken = 0
	}
	if d.scratch != nil {
		d.scratch.free()
		d.scratch = nil
	}
	clear(d.handles)
	d.handles = nil
	clear(d.framebufferCache)
	d.framebufferCache = nil
	clear(d.renderPasses)
	d.renderPasses = nil
	clear(d.descPools)
	d.descPools = nil
	clear(d.k1Slot.inFlightCmds)
	d.k1Slot.inFlightCmds = nil
	clear(d.k1Slot.inFlightInitTextures)
	d.k1Slot.inFlightInitTextures = nil
	clear(d.k1Slot.retiredQuarantine)
	d.k1Slot.retiredQuarantine = nil
	clear(d.k1Slot.quarantineCBs)
	d.k1Slot.quarantineCBs = nil
	clear(d.pendingTransfer.refs)
	d.pendingTransfer = pendingTransferState{}
	d.k1Slot.teardownAbortedInFlight = true
	d.closeState.Store(uint32(deviceClosed))
}

func (d *Device) vkGetDeviceQueueLocked(family uint32) (uintptr, error) {
	defer d.scratch.reset()
	out, outAddr, err := allocStruct[uintptr](d.scratch)
	if err != nil {
		return 0, err
	}
	d.devFn.getDeviceQueue(d.device, family, 0, outAddr)
	if *out == 0 {
		return 0, errors.New("vulkannative: vkGetDeviceQueue returned null queue")
	}
	return *out, nil
}

func (d *Device) vkCreateCommandPoolLocked(family uint32) (uint64, error) {
	defer d.scratch.reset()
	info, infoAddr, err := allocStruct[vkCommandPoolCreateInfo](d.scratch)
	if err != nil {
		return 0, err
	}
	*info = vkCommandPoolCreateInfo{
		sType:            vkStructureTypeCommandPoolCreateInfo,
		flags:            vkCommandPoolCreateResetCommandBufferBit,
		queueFamilyIndex: family,
	}
	out, outAddr, err := allocStruct[uint64](d.scratch)
	if err != nil {
		return 0, err
	}
	if res := d.devFn.createCommandPool(d.device, infoAddr, outAddr); res != vkSuccess {
		return 0, fmt.Errorf("vulkannative: vkCreateCommandPool: VkResult %d", res)
	}
	return *out, nil
}

func (d *Device) vkCreateFenceLocked() (uint64, error) {
	defer d.scratch.reset()
	info, infoAddr, err := allocStruct[vkFenceCreateInfo](d.scratch)
	if err != nil {
		return 0, err
	}
	*info = vkFenceCreateInfo{sType: vkStructureTypeFenceCreateInfo}
	out, outAddr, err := allocStruct[uint64](d.scratch)
	if err != nil {
		return 0, err
	}
	if res := d.devFn.createFence(d.device, infoAddr, outAddr); res != vkSuccess {
		return 0, fmt.Errorf("vulkannative: vkCreateFence: VkResult %d", res)
	}
	return *out, nil
}

func (d *Device) vkResetSubmitFenceLocked() int32 {
	defer d.scratch.reset()
	fencePtr, fenceAddr, err := allocStruct[uint64](d.scratch)
	if err != nil {
		return vkErrorOutOfHostMemory
	}
	*fencePtr = d.k1Slot.submitFence
	return d.devFn.resetFences(d.device, 1, fenceAddr)
}

func (d *Device) vkWaitSubmitFenceLocked() int32 {
	defer d.scratch.reset()
	fencePtr, fenceAddr, err := allocStruct[uint64](d.scratch)
	if err != nil {
		return vkErrorOutOfHostMemory
	}
	*fencePtr = d.k1Slot.submitFence
	return d.devFn.waitForFences(d.device, 1, fenceAddr, vkTrue, ^uint64(0))
}

func (d *Device) vkAllocOneCommandBufferLocked() (uintptr, int32, error) {
	defer d.scratch.reset()
	info, infoAddr, err := allocStruct[vkCommandBufferAllocateInfo](d.scratch)
	if err != nil {
		return 0, vkErrorOutOfHostMemory, err
	}
	*info = vkCommandBufferAllocateInfo{
		sType:              vkStructureTypeCommandBufferAllocateInfo,
		commandPool:        d.k1Slot.cmdPool,
		level:              vkCommandBufferLevelPrimary,
		commandBufferCount: 1,
	}
	out, outAddr, err := allocStruct[uintptr](d.scratch)
	if err != nil {
		return 0, vkErrorOutOfHostMemory, err
	}
	if res := d.devFn.allocateCommandBuffers(d.device, infoAddr, outAddr); res != vkSuccess {
		return 0, res, fmt.Errorf("vulkannative: vkAllocateCommandBuffers: VkResult %d", res)
	}
	return *out, vkSuccess, nil
}

func (d *Device) vkFreeOneCommandBufferLocked(cb uintptr) {
	if cb == 0 || d.devFn == nil || d.device == 0 || d.k1Slot.cmdPool == 0 {
		return
	}
	defer d.scratch.reset()
	cbPtr, cbAddr, err := allocStruct[uintptr](d.scratch)
	if err != nil {
		return
	}
	*cbPtr = cb
	d.devFn.freeCommandBuffers(d.device, d.k1Slot.cmdPool, 1, cbAddr)
}

func (d *Device) vkBeginOneTimeCBLocked(cb uintptr) int32 {
	defer d.scratch.reset()
	info, infoAddr, err := allocStruct[vkCommandBufferBeginInfo](d.scratch)
	if err != nil {
		return vkErrorOutOfHostMemory
	}
	*info = vkCommandBufferBeginInfo{
		sType: vkStructureTypeCommandBufferBeginInfo,
		flags: vkCommandBufferUsageOneTime,
	}
	return d.devFn.beginCommandBuffer(cb, infoAddr)
}

func (d *Device) vkCreateRenderPassTemplateLocked(format, finalLayout uint32) (uint64, error) {
	defer d.scratch.reset()
	attach, attachAddr, err := allocStruct[vkAttachmentDescription](d.scratch)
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
	ref, refAddr, err := allocStruct[vkAttachmentReference](d.scratch)
	if err != nil {
		return 0, err
	}
	*ref = vkAttachmentReference{
		attachment: 0,
		layout:     vkImageLayoutColorAttachmentOptimal,
	}
	subpass, subpassAddr, err := allocStruct[vkSubpassDescription](d.scratch)
	if err != nil {
		return 0, err
	}
	*subpass = vkSubpassDescription{
		pipelineBindPoint:    vkPipelineBindPointGraphics,
		colorAttachmentCount: 1,
		pColorAttachments:    refAddr,
	}
	deps, depsAddr, err := allocSlice[vkSubpassDependency](d.scratch, 2)
	if err != nil {
		return 0, err
	}
	deps[0] = vkSubpassDependency{
		srcSubpass:    vkSubpassExternal,
		dstSubpass:    0,
		srcStageMask:  vkPipelineStageFragmentShaderBit | vkPipelineStageColorAttachOut | vkPipelineStageTransferBit,
		dstStageMask:  vkPipelineStageColorAttachOut,
		srcAccessMask: vkAccessShaderReadBit | vkAccessColorAttachmentWrite | vkAccessTransferReadBit | vkAccessTransferWriteBit,
		dstAccessMask: vkAccessColorAttachmentReadBit | vkAccessColorAttachmentWrite,
	}
	deps[1] = vkSubpassDependency{
		srcSubpass:    0,
		dstSubpass:    vkSubpassExternal,
		srcStageMask:  vkPipelineStageColorAttachOut,
		dstStageMask:  vkPipelineStageFragmentShaderBit | vkPipelineStageColorAttachOut | vkPipelineStageTransferBit,
		srcAccessMask: vkAccessColorAttachmentWrite,
		dstAccessMask: vkAccessShaderReadBit | vkAccessColorAttachmentReadBit | vkAccessColorAttachmentWrite | vkAccessTransferReadBit | vkAccessTransferWriteBit,
	}
	rpInfo, rpInfoAddr, err := allocStruct[vkRenderPassCreateInfo](d.scratch)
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
	out, outAddr, err := allocStruct[uint64](d.scratch)
	if err != nil {
		return 0, err
	}
	if res := d.devFn.createRenderPass(d.device, rpInfoAddr, outAddr); res != vkSuccess {
		return 0, fmt.Errorf("vulkannative: vkCreateRenderPass(fmt=%d, layout=%d): VkResult %d", format, finalLayout, res)
	}
	return *out, nil
}
