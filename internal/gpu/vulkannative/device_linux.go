//go:build linux && !android && (amd64 || arm64)

package vulkannative

import (
	"errors"
	"fmt"
	"sync"
	"sync/atomic"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
)

var (
	_ webgpu.Device                   = (*Device)(nil)
	_ webgpu.RenderDevice             = (*Device)(nil)
	_ webgpu.SurfaceDevice            = (*Device)(nil)
	_ webgpu.SurfaceColorConfigurator = (*Device)(nil)
	_ webgpu.SubmissionTracker        = (*Device)(nil)
	_ webgpu.DeviceEpochProvider      = (*Device)(nil)
)

type deviceWSICaps struct {
	hasXlibWSI             bool
	hasWaylandWSI          bool
	hasSwapchain           bool
	hasSwapchainColorspace bool
}

func (c deviceWSICaps) supportsWaylandHDRSwapchain() bool {
	return c.hasSwapchain && c.hasWaylandWSI && c.hasSwapchainColorspace
}

var nextDeviceEpoch atomic.Uint64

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

// Device owns a Vulkan 1.2 instance, logical device, graphics queue,
// multi-slot timeline semaphore submission ring, pure-Go memory allocator,
// descriptor pools, render-pass templates, framebuffer cache, and tracked
// RenderDevice handles.
// Lock order is strictly d.mu -> d.timeline.waitMu -> d.faultMu; faultMu is a
// leaf lock that never guards Vulkan calls or nested locks.
type Device struct {
	mu sync.Mutex

	epoch            uint64
	closeState       atomic.Uint32
	healthState      atomic.Uint32
	nativeDeviceLost atomic.Bool
	faultMu          sync.Mutex
	fault            error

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
	timeline         timelineState
	submitRing       submitRingState
	pendingTransfer  pendingTransferState
	renderPasses     map[renderPassKey]uint64
	framebufferCache map[fbKey]uint64
	descPools        []*descPoolChunk
	descQuota        descPoolQuota

	limits              deviceLimits
	wsiCaps             deviceWSICaps
	adapterInfo         webgpu.AdapterInfo
	report              *OpenReport
	supportsRGBA16Float bool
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
	maxInFlight int,
	wsiCaps deviceWSICaps,
) (*Device, error) {
	if maxInFlight <= defaultMaxInFlight {
		maxInFlight = defaultMaxInFlight
	} else if maxInFlight > maxInFlightLimit {
		maxInFlight = maxInFlightLimit
	}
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
	rpCap := 6
	if wsiCaps.hasSwapchain {
		rpCap = 8
	}
	supportsRGBA16Float := selected.snap.rgba16FloatSupported()
	if supportsRGBA16Float {
		rpCap += 2
		if wsiCaps.supportsWaylandHDRSwapchain() {
			rpCap++
		}
	}
	d := &Device{
		epoch:               nextDeviceEpoch.Add(1),
		instance:            instance,
		instFn:              instFn,
		messenger:           messenger,
		collectorToken:      collectorToken,
		collector:           collector,
		physDevice:          selected.phys,
		device:              device,
		devFn:               devFn,
		scratch:             devScratch,
		nextHandle:          1,
		handles:             make(map[uint64]any, 64),
		renderPasses:        make(map[renderPassKey]uint64, rpCap),
		framebufferCache:    make(map[fbKey]uint64, 16),
		descQuota:           defaultDescPoolQuota,
		limits:              limits,
		wsiCaps:             wsiCaps,
		adapterInfo:         selected.snap.adapterInfo,
		report:              report,
		supportsRGBA16Float: supportsRGBA16Float,
	}
	d.timeline.wakeupCh = make(chan struct{}, 1)
	d.timeline.waitCond = sync.NewCond(&d.timeline.waitMu)
	d.submitRing.inFlight.cap = maxInFlight
	d.memAlloc = newMemAllocator(backend, memAllocatorConfig{
		memProps:            selected.snap.memProps,
		maxAllocCount:       limits.maxMemoryAllocationCount,
		nonCoherentAtomSize: limits.nonCoherentAtomSize,
		maxAllocSize:        limits.maxMemoryAllocationSize,
		onReclaim:           d.reapCompletedLocked,
	})

	if err := d.initDeviceObjectsLocked(); err != nil {
		// Unwind only objects created inside newVulkanDevice; caller owns
		// devScratch and VkDevice teardown on error.
		d.destroyInitObjectsLocked()
		d.memAlloc.close()
		return nil, err
	}
	d.timeline.completerDone = make(chan struct{})
	d.timeline.completerStarted = true
	go d.runCompleter()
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
	d.submitRing.cmdPool = pool

	if err := d.initTimelineObjectsLocked(); err != nil {
		return err
	}

	formats := [3]uint32{vkFormatR8Unorm, vkFormatR8G8B8A8Unorm, vkFormatB8G8R8A8Unorm}
	layouts := [2]uint32{vkImageLayoutColorAttachmentOptimal, vkImageLayoutShaderReadOnlyOptimal}
	for _, format := range formats {
		for _, finalLayout := range layouts {
			rp, _, rpErr := d.vkCreateRenderPassTemplateLocked(format, finalLayout)
			if rpErr != nil {
				return rpErr
			}
			d.renderPasses[renderPassKey{format: format, finalLayout: finalLayout}] = rp
		}
	}
	if d.wsiCaps.hasSwapchain {
		presentFormats := [2]uint32{vkFormatR8G8B8A8Unorm, vkFormatB8G8R8A8Unorm}
		for _, format := range presentFormats {
			rp, _, rpErr := d.vkCreateRenderPassTemplateLocked(format, vkImageLayoutPresentSrcKHR)
			if rpErr != nil {
				return rpErr
			}
			d.renderPasses[renderPassKey{format: format, finalLayout: vkImageLayoutPresentSrcKHR}] = rp
		}
	}
	if d.supportsRGBA16Float {
		if err := d.initOptionalRGBA16FloatRenderPassesLocked(layouts); err != nil {
			return err
		}
	}
	if d.supportsRGBA16Float && d.wsiCaps.supportsWaylandHDRSwapchain() {
		rp, res, rpErr := d.vkCreateRenderPassTemplateLocked(vkFormatR16G16B16A16Sfloat, vkImageLayoutPresentSrcKHR)
		if rpErr == nil {
			d.renderPasses[renderPassKey{format: vkFormatR16G16B16A16Sfloat, finalLayout: vkImageLayoutPresentSrcKHR}] = rp
		} else if res == vkErrorDeviceLost {
			return rpErr
		}
	}
	return nil
}

func (d *Device) initOptionalRGBA16FloatRenderPassesLocked(layouts [2]uint32) error {
	for _, finalLayout := range layouts {
		rp, res, err := d.vkCreateRenderPassTemplateLocked(vkFormatR16G16B16A16Sfloat, finalLayout)
		if err == nil {
			d.renderPasses[renderPassKey{format: vkFormatR16G16B16A16Sfloat, finalLayout: finalLayout}] = rp
			continue
		}
		for _, createdLayout := range layouts {
			key := renderPassKey{format: vkFormatR16G16B16A16Sfloat, finalLayout: createdLayout}
			created, ok := d.renderPasses[key]
			if !ok {
				continue
			}
			delete(d.renderPasses, key)
			if created != 0 {
				d.devFn.destroyRenderPass(d.device, created)
			}
		}
		d.supportsRGBA16Float = false
		if res == vkErrorDeviceLost {
			return err
		}
		return nil
	}
	return nil
}

func (d *Device) destroyInitObjectsLocked() {
	if d.devFn != nil && d.device != 0 {
		for key, rp := range d.renderPasses {
			delete(d.renderPasses, key)
			if rp != 0 {
				d.devFn.destroyRenderPass(d.device, rp)
			}
		}
	}
	d.destroyTimelineObjectsLocked()
	if d.devFn != nil && d.device != 0 && d.submitRing.cmdPool != 0 {
		d.devFn.destroyCommandPool(d.device, d.submitRing.cmdPool)
		d.submitRing.cmdPool = 0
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

func (d *Device) latchFault(err error) {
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

func (d *Device) latchCompleterFault(err error) {
	if err == nil {
		err = errors.New("vulkannative: timeline completer failed")
	}
	wrapped := webgpu.WrapStage(webgpu.StageDevice, err)
	d.faultMu.Lock()
	if d.fault == nil {
		d.fault = wrapped
	}
	if d.healthState.Load() == uint32(deviceHealthy) {
		d.healthState.Store(uint32(deviceFaulted))
	}
	// Set completerFaulted strictly after latching fault and healthState under faultMu.
	d.timeline.completerFaulted.Store(true)
	d.faultMu.Unlock()
}

func (d *Device) latchAndNotifyCompleterFault(err error) {
	d.latchCompleterFault(err)
	d.broadcastWaiters()
	d.signalWakeup()
}

func (d *Device) latchDeviceLost(err error) {
	if err == nil {
		err = errors.New("vulkannative: device lost")
	}
	wrapped := webgpu.ForceStage(webgpu.StageDeviceLost, err)
	d.faultMu.Lock()
	if d.fault == nil {
		d.fault = wrapped
	}
	d.nativeDeviceLost.Store(true)
	d.healthState.Store(uint32(deviceLost))
	d.faultMu.Unlock()
}

func (d *Device) latchSoftDeviceLost(err error) {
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

func (d *Device) recordFault(err error) {
	if err == nil {
		return
	}
	d.latchFault(err)
	d.broadcastWaiters()
	d.signalWakeup()
}

func (d *Device) recordDeviceLost(err error) {
	d.latchDeviceLost(err)
	d.signalStopOnce()
	d.broadcastWaiters()
	d.signalWakeup()
}

func (d *Device) recordSoftDeviceLost(err error) {
	d.latchSoftDeviceLost(err)
	d.signalStopOnce()
	d.broadcastWaiters()
	d.signalWakeup()
}

// LoseDevice marks d lost for tests without asserting native hardware loss.
func (d *Device) LoseDevice() {
	if d == nil {
		return
	}
	d.recordSoftDeviceLost(errors.New("gpu: Vulkan device lost"))
}

// DestroyForTest marks d lost for integration tests without asserting native hardware loss.
func (d *Device) DestroyForTest() error {
	if d != nil {
		d.recordSoftDeviceLost(errors.New("gpu: Vulkan device destroyed for test"))
	}
	return nil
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
	return d.closeState.Load() != uint32(deviceOpen) || d.isFaulted() || d.isQuarantinedLocked()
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
	// While submissions remain unresolved or quarantined, keep the entire parent
	// object without decrementing its child references or destroying handles.
	if d.isQuarantinedLocked() {
		d.submitRing.retiredQuarantine = append(d.submitRing.retiredQuarantine, r)
		return
	}
	r.destroyLocked(d)
}

func (d *Device) freeOrQuarantineCBLocked(cb uintptr) {
	if cb == 0 {
		return
	}
	if d.isQuarantinedLocked() {
		d.submitRing.quarantineCBs = append(d.submitRing.quarantineCBs, cb)
		return
	}
	d.vkFreeOneCommandBufferLocked(cb)
}

func (d *Device) waitIdleLocked() {
	if d.submitRing.wsiOrphaned || d.submitRing.completerOrphaned || d.devFn == nil || d.device == 0 {
		return
	}
	res := d.devFn.deviceWaitIdle(d.device)
	if res == vkSuccess {
		d.completeIdleWaitLocked(d.timeline.lastSubmitSeq.Load())
		return
	}
	d.recordVKResult("vkDeviceWaitIdle", res)
	if res == vkErrorDeviceLost {
		return
	}
	target := d.timeline.lastSubmitSeq.Load()
	if d.submitRing.inFlight.count == 0 && d.timeline.completedSeq.Load() >= target {
		d.clearIdleQuarantineIfSafeLocked()
		return
	}
	val, pollRes := d.pollTimelineUntilDoneLocked(target)
	if pollRes == vkErrorDeviceLost {
		d.recordVKResult("vkGetSemaphoreCounterValue", pollRes)
		return
	}
	if pollRes == vkSuccess && val >= target {
		d.completeIdleWaitLocked(target)
		return
	}
	if d.nativeDeviceLost.Load() {
		return
	}
	if val > 0 {
		clamped := min(val, target)
		if d.advanceCompletedSeqIfHealthy(clamped) {
			d.broadcastWaiters()
			d.signalWakeup()
		}
	}
	d.reapCompletedLocked()
	// Re-check after reaping in case completer finished concurrently during polling.
	if d.submitRing.inFlight.count == 0 && d.timeline.completedSeq.Load() >= d.timeline.lastSubmitSeq.Load() {
		d.clearIdleQuarantineIfSafeLocked()
		return
	}
	d.submitRing.unresolvedInFlight = true
}

func (d *Device) completeIdleWaitLocked(target uint64) {
	advanced := d.advanceCompletedSeqIfHealthy(target)
	if !d.nativeDeviceLost.Load() {
		if d.DeviceLost() {
			d.retireIdleOnSoftLossLocked()
		} else {
			if !d.submitRing.wsiOrphaned && !d.submitRing.completerOrphaned {
				d.submitRing.unresolvedInFlight = false
			}
			d.reapCompletedLocked()
			if d.submitRing.inFlight.count == 0 && !d.submitRing.wsiOrphaned && !d.submitRing.completerOrphaned {
				d.drainQuarantineLocked()
			}
		}
	}
	if advanced {
		d.broadcastWaiters()
		d.signalWakeup()
	}
}

func (d *Device) cannotDrainIdleLocked() bool {
	return d.submitRing.wsiOrphaned || d.submitRing.completerOrphaned || d.nativeDeviceLost.Load()
}

func (d *Device) clearIdleQuarantineIfSafeLocked() {
	if d.cannotDrainIdleLocked() {
		return
	}
	d.submitRing.unresolvedInFlight = false
	d.drainQuarantineLocked()
}

func (d *Device) retireIdleOnSoftLossLocked() {
	if d.cannotDrainIdleLocked() {
		return
	}
	var all [maxInFlightLimit]inFlightSlot
	n := d.submitRing.inFlight.popAll(&all)
	d.submitRing.unresolvedInFlight = false
	for i := range n {
		d.retireSlotLocked(&all[i], false)
	}
	if !d.isQuarantinedLocked() && d.submitRing.inFlight.count == 0 {
		d.drainQuarantineLocked()
	}
}

func (d *Device) drainBeforeCloseLocked() {
	if d.submitRing.wsiOrphaned || d.submitRing.completerOrphaned {
		return
	}
	if !d.nativeDeviceLost.Load() {
		d.waitIdleLocked()
	}
	if d.nativeDeviceLost.Load() {
		d.drainAllOnLostLocked()
	}
}

// WaitIdle waits for queued device work to finish when d is open and not lost.
// Faulted (non-lost) devices still allow WaitIdle so unresolved submissions can
// drain safely without clearing the sticky fault.
func (d *Device) WaitIdle() {
	if d == nil {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closeState.Load() != uint32(deviceOpen) || d.DeviceLost() || d.devFn == nil || d.device == 0 {
		return
	}
	d.waitIdleLocked()
}

// Close idempotently stops the timeline completer, drains in-flight work
// (unless lost or orphaned), awaits active MapRead callbacks via
// deviceClosingAwaitingReads, destroys tracked resources in DAG order, and
// frees C heap scratch buffers.
func (d *Device) Close() {
	if d == nil {
		return
	}
	d.mu.Lock()
	if d.closeState.Load() != uint32(deviceOpen) {
		d.mu.Unlock()
		return
	}
	d.closeState.Store(uint32(deviceClosingDraining))
	started := d.timeline.completerStarted
	doneCh := d.timeline.completerDone
	d.mu.Unlock()

	d.signalStopOnce()
	d.signalWakeup()

	orphaned := false
	if started {
		orphaned = d.waitForCompleterExit(doneCh)
	}

	d.mu.Lock()
	defer d.mu.Unlock()
	if orphaned {
		d.submitRing.completerOrphaned = true
		d.submitRing.unresolvedInFlight = true
	}
	d.reapCompletedLocked()
	if !d.submitRing.completerOrphaned && !d.submitRing.wsiOrphaned {
		d.drainBeforeCloseLocked()
	}
	d.closeState.Store(uint32(deviceClosingAwaitingReads))
	if d.reading != nil {
		return
	}
	d.finishCloseLocked()
}

func (d *Device) finishCloseLocked() {
	if d.submitRing.unresolvedInFlight || d.submitRing.completerOrphaned || d.submitRing.wsiOrphaned || d.submitRing.inFlight.count > 0 {
		// Controlled Orphan (#102): work, WSI wait, or completer state remains
		// indeterminate, so skip Vulkan teardown calls until process exit.
		d.orphanOnCloseLocked()
		return
	}

	d.discardPendingTransferLocked()

	// First pass closes active render passes, then retires all surfaces
	// deterministically before regular resources and framebufferCache.
	for _, v := range d.handles {
		if enc, ok := v.(*encoderRes); ok {
			enc.closeActivePassLocked(d, false)
		}
	}
	for id, v := range d.handles {
		surf, ok := v.(*surfaceRes)
		if !ok {
			continue
		}
		delete(d.handles, id)
		d.destroySurfaceLocked(surf)
		if d.submitRing.wsiOrphaned || d.submitRing.completerOrphaned {
			d.orphanOnCloseLocked()
			return
		}
	}
	for id, v := range d.handles {
		delete(d.handles, id)
		d.releaseHandleValueLocked(v)
	}
	d.drainQuarantineLocked()
	d.drainAllDeferredReleasesLocked()
	d.freeAllPooledCBsLocked()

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
	// Never free completerScratch or stopSignalScratch while an orphaned
	// completer goroutine may still be executing against them.
	if !d.submitRing.completerOrphaned {
		d.freeCompleterScratchLocked()
	}
	for _, v := range d.handles {
		if surf, ok := v.(*surfaceRes); ok {
			surf.orphanGoStateLocked()
		}
	}
	clear(d.handles)
	d.handles = nil
	clear(d.framebufferCache)
	d.framebufferCache = nil
	clear(d.renderPasses)
	d.renderPasses = nil
	clear(d.descPools)
	d.descPools = nil
	clear(d.submitRing.freeCBs)
	d.submitRing.freeCBs = nil
	clear(d.submitRing.deferredReleases)
	d.submitRing.deferredReleases = nil
	d.submitRing.deferredMinSeq = 0
	clear(d.submitRing.retiredQuarantine)
	d.submitRing.retiredQuarantine = nil
	clear(d.submitRing.quarantineCBs)
	d.submitRing.quarantineCBs = nil
	d.submitRing.inFlight.popAll(&[maxInFlightLimit]inFlightSlot{})
	clear(d.pendingTransfer.refs)
	d.pendingTransfer = pendingTransferState{}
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

func (d *Device) vkAllocOneCommandBufferLocked() (uintptr, int32, error) {
	defer d.scratch.reset()
	info, infoAddr, err := allocStruct[vkCommandBufferAllocateInfo](d.scratch)
	if err != nil {
		return 0, vkErrorOutOfHostMemory, err
	}
	*info = vkCommandBufferAllocateInfo{
		sType:              vkStructureTypeCommandBufferAllocateInfo,
		commandPool:        d.submitRing.cmdPool,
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
	if cb == 0 || d.devFn == nil || d.device == 0 || d.submitRing.cmdPool == 0 {
		return
	}
	defer d.scratch.reset()
	cbPtr, cbAddr, err := allocStruct[uintptr](d.scratch)
	if err != nil {
		return
	}
	*cbPtr = cb
	d.devFn.freeCommandBuffers(d.device, d.submitRing.cmdPool, 1, cbAddr)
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

func (d *Device) vkCreateRenderPassTemplateLocked(format, finalLayout uint32) (uint64, int32, error) {
	defer d.scratch.reset()
	attach, attachAddr, err := allocStruct[vkAttachmentDescription](d.scratch)
	if err != nil {
		return 0, vkSuccess, err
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
		return 0, vkSuccess, err
	}
	*ref = vkAttachmentReference{
		attachment: 0,
		layout:     vkImageLayoutColorAttachmentOptimal,
	}
	subpass, subpassAddr, err := allocStruct[vkSubpassDescription](d.scratch)
	if err != nil {
		return 0, vkSuccess, err
	}
	*subpass = vkSubpassDescription{
		pipelineBindPoint:    vkPipelineBindPointGraphics,
		colorAttachmentCount: 1,
		pColorAttachments:    refAddr,
	}
	deps, depsAddr, err := allocSlice[vkSubpassDependency](d.scratch, 2)
	if err != nil {
		return 0, vkSuccess, err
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
	// Keep subpass dependencies identical across all templates (including PRESENT_SRC_KHR)
	// so pipelines created from ShaderReadOnlyOptimal templates stay render-pass compatible (VUID-02684).
	rpInfo, rpInfoAddr, err := allocStruct[vkRenderPassCreateInfo](d.scratch)
	if err != nil {
		return 0, vkSuccess, err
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
		return 0, vkSuccess, err
	}
	if res := d.devFn.createRenderPass(d.device, rpInfoAddr, outAddr); res != vkSuccess {
		return 0, res, fmt.Errorf("vulkannative: vkCreateRenderPass(fmt=%d, layout=%d): VkResult %d", format, finalLayout, res)
	}
	return *out, vkSuccess, nil
}
