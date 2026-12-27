//go:build linux && !android && (amd64 || arm64)

package vulkannative

import (
	"fmt"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"
)

const (
	maxFreeCBs            = 8
	completerScratchCap   = 256
	stopSignalScratchCap  = 32
	timelinePollBudget    = 500 * time.Millisecond
	timelinePollStepInit  = 100 * time.Microsecond
	timelinePollStepMid   = 1 * time.Millisecond
	timelinePollStepMax   = 5 * time.Millisecond
	defaultStopWaitBudget = 500 * time.Millisecond
)

// timelineState groups the Vulkan 1.2 timeline semaphore, stop semaphore,
// completer goroutine lifecycle, waiter condition variable, and isolated C heap
// scratch buffers. Lock order is strictly d.mu -> waitMu -> faultMu.
type timelineState struct {
	timelineSem uint64
	stopSem     uint64

	lastSubmitSeq atomic.Uint64
	completedSeq  atomic.Uint64
	wakeupCh      chan struct{}

	stopRequested    atomic.Bool
	stopSignalOnce   sync.Once
	stopSignalRes    int32
	completerDone    chan struct{}
	completerFaulted atomic.Bool
	completerStarted bool

	waitMu   sync.Mutex
	waitCond *sync.Cond

	// Thread-isolated C heap scratch buffers: completerScratch belongs solely
	// to runCompleter; stopSignalScratch belongs solely to stopSignalOnce.Do.
	completerScratch      *vkABIScratch
	completerWaitValsAddr uintptr
	completerWaitInfoAddr uintptr
	completerOutValAddr   uintptr

	stopSignalScratch     *vkABIScratch
	stopSignalScratchAddr uintptr

	// Test hooks; set before first Submit (or protect closure state with atomics/mutex).
	afterQueueSubmitHook func(seq uint64)
	stopWaitTimeoutHook  func() time.Duration
	nowHook              func() time.Time
	sleepHook            func(time.Duration)
}

type inFlightSlot struct {
	seq        uint64
	transferCB uintptr
	userCB     uintptr
	presentCB  uintptr
	refs       []refCountedRes
}

type inFlightRing struct {
	slots [maxInFlightLimit]inFlightSlot
	head  int
	count int
	cap   int
}

func (r *inFlightRing) oldestSeq() uint64 {
	return r.slots[r.head].seq
}

func (r *inFlightRing) push(slot inFlightSlot) {
	idx := (r.head + r.count) % len(r.slots)
	r.slots[idx] = slot
	r.count++
}

func (r *inFlightRing) popDue(confirmedSeq uint64, dst *[maxInFlightLimit]inFlightSlot) int {
	n := 0
	for r.count > 0 && r.slots[r.head].seq <= confirmedSeq {
		dst[n] = r.slots[r.head]
		r.slots[r.head] = inFlightSlot{}
		r.head = (r.head + 1) % len(r.slots)
		r.count--
		n++
	}
	return n
}

func (r *inFlightRing) popAll(dst *[maxInFlightLimit]inFlightSlot) int {
	n := 0
	for r.count > 0 {
		dst[n] = r.slots[r.head]
		r.slots[r.head] = inFlightSlot{}
		r.head = (r.head + 1) % len(r.slots)
		r.count--
		n++
	}
	r.head = 0
	return n
}

type deferredRelease struct {
	seq uint64
	fn  func()
}

// submitRingState owns the device-wide command pool (RESET_COMMAND_BUFFER_BIT),
// the multi-slot in-flight submission ring, the healthy-CB reuse pool, deferred
// owner-thread callbacks, and quarantine state (#102). Guarded strictly by d.mu.
type submitRingState struct {
	cmdPool uint64

	inFlight inFlightRing
	freeCBs  []uintptr

	deferredReleases []deferredRelease
	deferredMinSeq   uint64

	retiredQuarantine  []refCountedRes
	quarantineCBs      []uintptr
	unresolvedInFlight bool
	completerOrphaned  bool
	wsiOrphaned        bool
}

// MaxInFlight returns the normalized in-flight submission slot limit in [1, 4].
func (d *Device) MaxInFlight() int {
	if d == nil {
		return 0
	}
	return d.submitRing.inFlight.cap
}

// Epoch returns the monotonically increasing generation identifier for d (starting at 1).
func (d *Device) Epoch() uint64 {
	if d == nil {
		return 0
	}
	return d.epoch
}

// LastSubmittedSeq returns the sequence number of the latest successful Submit.
func (d *Device) LastSubmittedSeq() uint64 {
	if d == nil {
		return 0
	}
	return d.timeline.lastSubmitSeq.Load()
}

// CompletedSeq returns the highest confirmed completed sequence number without locking.
func (d *Device) CompletedSeq() uint64 {
	if d == nil {
		return 0
	}
	return d.timeline.completedSeq.Load()
}

// Wakeup returns a single-consumer buffered(1) channel signaled when
// CompletedSeq advances, a fault/loss occurs, or Close begins.
func (d *Device) Wakeup() <-chan struct{} {
	if d == nil {
		return nil
	}
	return d.timeline.wakeupCh
}

func (d *Device) signalWakeup() {
	if d == nil || d.timeline.wakeupCh == nil {
		return
	}
	select {
	case d.timeline.wakeupCh <- struct{}{}:
	default:
	}
}

func (d *Device) broadcastWaiters() {
	d.timeline.waitMu.Lock()
	d.timeline.waitCond.Broadcast()
	d.timeline.waitMu.Unlock()
}

func (d *Device) waitForSeq(target uint64) {
	d.timeline.waitMu.Lock()
	for d.timeline.completedSeq.Load() < target &&
		d.closeState.Load() == uint32(deviceOpen) &&
		!d.DeviceLost() &&
		!d.isFaulted() &&
		!d.timeline.completerFaulted.Load() {
		d.timeline.waitCond.Wait()
	}
	d.timeline.waitMu.Unlock()
}

// advanceCompletedSeqIfHealthy linearizes completedSeq against DeviceLost under
// the leaf lock faultMu so completedSeq never advances once loss is visible.
func (d *Device) advanceCompletedSeqIfHealthy(seq uint64) bool {
	if seq == 0 {
		return false
	}
	d.faultMu.Lock()
	if d.healthState.Load() == uint32(deviceLost) {
		d.faultMu.Unlock()
		return false
	}
	cur := d.timeline.completedSeq.Load()
	advanced := false
	for seq > cur {
		if d.timeline.completedSeq.CompareAndSwap(cur, seq) {
			advanced = true
			break
		}
		cur = d.timeline.completedSeq.Load()
	}
	d.faultMu.Unlock()
	return advanced
}

func (d *Device) signalStopOnce() {
	d.timeline.stopRequested.Store(true)
	d.broadcastWaiters()
	d.signalWakeup()
	d.timeline.stopSignalOnce.Do(func() {
		if d.timeline.stopSem == 0 || d.devFn == nil || d.device == 0 ||
			d.timeline.stopSignalScratch == nil || d.timeline.stopSignalScratchAddr == 0 {
			return
		}
		// Never acquire locks or re-enter recordDeviceLost/signalStopOnce inside Do.
		d.timeline.stopSignalRes = d.devFn.signalSemaphore(d.device, d.timeline.stopSignalScratchAddr)
	})
	res := d.timeline.stopSignalRes
	if res != vkSuccess {
		err := fmt.Errorf("vulkannative: vkSignalSemaphore(stopSem): VkResult %d", res)
		if res == vkErrorDeviceLost {
			d.latchDeviceLost(err)
		} else {
			d.latchFault(err)
		}
		d.broadcastWaiters()
		d.signalWakeup()
	}
}

func (d *Device) initTimelineObjectsLocked() error {
	tlSem, err := d.vkCreateTimelineSemaphoreLocked(0)
	if err != nil {
		return err
	}
	d.timeline.timelineSem = tlSem

	stopSem, err := d.vkCreateTimelineSemaphoreLocked(0)
	if err != nil {
		return err
	}
	d.timeline.stopSem = stopSem

	cScratch, err := newVKABIScratch(completerScratchCap)
	if err != nil {
		return err
	}
	d.timeline.completerScratch = cScratch
	sems, semsAddr, err := allocSlice[uint64](cScratch, 2)
	if err != nil {
		return err
	}
	sems[0] = d.timeline.timelineSem
	sems[1] = d.timeline.stopSem
	vals, valsAddr, err := allocSlice[uint64](cScratch, 2)
	if err != nil {
		return err
	}
	vals[1] = 1
	waitInfo, waitInfoAddr, err := allocStruct[vkSemaphoreWaitInfo](cScratch)
	if err != nil {
		return err
	}
	*waitInfo = vkSemaphoreWaitInfo{
		sType:          vkStructureTypeSemaphoreWaitInfo,
		flags:          vkSemaphoreWaitAnyBit,
		semaphoreCount: 2,
		pSemaphores:    semsAddr,
		pValues:        valsAddr,
	}
	_, outValAddr, err := allocStruct[uint64](cScratch)
	if err != nil {
		return err
	}
	d.timeline.completerWaitValsAddr = valsAddr
	d.timeline.completerWaitInfoAddr = waitInfoAddr
	d.timeline.completerOutValAddr = outValAddr

	sScratch, err := newVKABIScratch(stopSignalScratchCap)
	if err != nil {
		return err
	}
	d.timeline.stopSignalScratch = sScratch
	sigInfo, sigInfoAddr, err := allocStruct[vkSemaphoreSignalInfo](sScratch)
	if err != nil {
		return err
	}
	*sigInfo = vkSemaphoreSignalInfo{
		sType:     vkStructureTypeSemaphoreSignalInfo,
		semaphore: d.timeline.stopSem,
		value:     1,
	}
	d.timeline.stopSignalScratchAddr = sigInfoAddr
	return nil
}

func (d *Device) destroyTimelineObjectsLocked() {
	if d.devFn != nil && d.device != 0 {
		if d.timeline.timelineSem != 0 {
			d.devFn.destroySemaphore(d.device, d.timeline.timelineSem)
			d.timeline.timelineSem = 0
		}
		if d.timeline.stopSem != 0 {
			d.devFn.destroySemaphore(d.device, d.timeline.stopSem)
			d.timeline.stopSem = 0
		}
	}
	d.freeCompleterScratchLocked()
}

func (d *Device) freeCompleterScratchLocked() {
	if d.timeline.completerScratch != nil {
		d.timeline.completerScratch.free()
		d.timeline.completerScratch = nil
		d.timeline.completerWaitValsAddr = 0
		d.timeline.completerWaitInfoAddr = 0
		d.timeline.completerOutValAddr = 0
	}
	if d.timeline.stopSignalScratch != nil {
		d.timeline.stopSignalScratch.free()
		d.timeline.stopSignalScratch = nil
		d.timeline.stopSignalScratchAddr = 0
	}
}

func (d *Device) shouldCompleterExit() bool {
	return d.timeline.stopRequested.Load() ||
		d.closeState.Load() != uint32(deviceOpen) ||
		d.DeviceLost()
}

func (d *Device) runCompleter() {
	defer func() {
		d.broadcastWaiters()
		d.signalWakeup()
		close(d.timeline.completerDone)
	}()
	for {
		target, ok := d.nextCompleterTarget()
		if !ok {
			return
		}
		res := d.waitCompleterSemaphores(target)
		if res == vkTimeout {
			continue
		}
		if res == vkErrorDeviceLost {
			d.recordDeviceLost(fmt.Errorf("vulkannative: vkWaitSemaphores: VkResult %d", res))
			return
		}
		if res != vkSuccess {
			d.latchAndNotifyCompleterFault(fmt.Errorf("vulkannative: vkWaitSemaphores: VkResult %d", res))
			return
		}
		if d.shouldCompleterExit() {
			return
		}
		if !d.readAndAdvanceTimeline() {
			return
		}
	}
}

func (d *Device) nextCompleterTarget() (uint64, bool) {
	d.timeline.waitMu.Lock()
	defer d.timeline.waitMu.Unlock()
	for {
		if d.shouldCompleterExit() {
			return 0, false
		}
		submitted := d.timeline.lastSubmitSeq.Load()
		completed := d.timeline.completedSeq.Load()
		if submitted > completed {
			return completed + 1, true
		}
		d.timeline.waitCond.Wait()
	}
}

func (d *Device) waitCompleterSemaphores(target uint64) int32 {
	vals := unsafe.Slice((*uint64)(addrToUnsafePtr(d.timeline.completerWaitValsAddr)), 2)
	vals[0] = target
	vals[1] = 1
	return d.devFn.waitSemaphores(d.device, d.timeline.completerWaitInfoAddr, ^uint64(0))
}

func (d *Device) readAndAdvanceTimeline() bool {
	res := d.devFn.getSemaphoreCounterValue(d.device, d.timeline.timelineSem, d.timeline.completerOutValAddr)
	if res == vkErrorDeviceLost {
		d.recordDeviceLost(fmt.Errorf("vulkannative: vkGetSemaphoreCounterValue: VkResult %d", res))
		return false
	}
	if res != vkSuccess {
		d.latchAndNotifyCompleterFault(fmt.Errorf("vulkannative: vkGetSemaphoreCounterValue: VkResult %d", res))
		return false
	}
	val := *(*uint64)(addrToUnsafePtr(d.timeline.completerOutValAddr))
	// Clamp to published lastSubmitSeq when GPU completes ahead of the owner's
	// Store; the owner's imminent Store+Broadcast wakes us on the next waitMu check.
	pub := d.timeline.lastSubmitSeq.Load()
	if val > pub {
		val = pub
	}
	if d.advanceCompletedSeqIfHealthy(val) {
		d.broadcastWaiters()
		d.signalWakeup()
	}
	return true
}

func (d *Device) waitForCompleterExit(doneCh chan struct{}) bool {
	if d.timeline.stopSignalRes == vkSuccess {
		<-doneCh
		return false
	}
	select {
	case <-doneCh:
		return false
	default:
	}

	// Best-effort WaitIdle to unblock completer when stopSem signal failed with OOM.
	d.mu.Lock()
	if !d.nativeDeviceLost.Load() && !d.submitRing.wsiOrphaned && !d.submitRing.completerOrphaned && d.devFn != nil && d.device != 0 {
		res := d.devFn.deviceWaitIdle(d.device)
		if res == vkSuccess {
			d.advanceCompletedSeqIfHealthy(d.timeline.lastSubmitSeq.Load())
			if !d.nativeDeviceLost.Load() && !d.submitRing.wsiOrphaned && !d.submitRing.completerOrphaned {
				d.submitRing.unresolvedInFlight = false
			}
		} else {
			d.recordVKResult("vkDeviceWaitIdle(stop)", res)
		}
	}
	d.mu.Unlock()

	budget := defaultStopWaitBudget
	if d.timeline.stopWaitTimeoutHook != nil {
		budget = d.timeline.stopWaitTimeoutHook()
	}
	timer := time.NewTimer(budget)
	defer timer.Stop()
	select {
	case <-doneCh:
		return false
	case <-timer.C:
		select {
		case <-doneCh:
			return false
		default:
			// Do not mutate d.submitRing without d.mu; caller publishes orphan state under d.mu.
			return true
		}
	}
}

func (d *Device) pollSemaphoreCounterLocked() (uint64, int32) {
	defer d.scratch.reset()
	out, outAddr, err := allocStruct[uint64](d.scratch)
	if err != nil {
		return 0, vkErrorOutOfHostMemory
	}
	res := d.devFn.getSemaphoreCounterValue(d.device, d.timeline.timelineSem, outAddr)
	if res != vkSuccess {
		return 0, res
	}
	return *out, vkSuccess
}

func (d *Device) pollTimelineUntilDoneLocked(target uint64) (uint64, int32) {
	nowFn := time.Now
	if d.timeline.nowHook != nil {
		nowFn = d.timeline.nowHook
	}
	sleepFn := time.Sleep
	if d.timeline.sleepHook != nil {
		sleepFn = d.timeline.sleepHook
	}
	deadline := nowFn().Add(timelinePollBudget)
	step := timelinePollStepInit
	var lastVal uint64
	var lastRes int32
	for {
		val, res := d.pollSemaphoreCounterLocked()
		lastRes = res
		if res == vkErrorDeviceLost {
			return lastVal, res
		}
		if res == vkSuccess {
			if val > lastVal {
				lastVal = val
			}
			if val >= target {
				return val, vkSuccess
			}
		} else {
			d.recordVKResult("vkGetSemaphoreCounterValue", res)
		}
		now := nowFn()
		if !now.Before(deadline) {
			return lastVal, lastRes
		}
		wait := min(step, deadline.Sub(now))
		sleepFn(wait)
		if step < timelinePollStepMid {
			step = timelinePollStepMid
		} else if step < timelinePollStepMax {
			step = timelinePollStepMax
		}
	}
}

func (d *Device) isQuarantinedLocked() bool {
	return d.submitRing.unresolvedInFlight ||
		d.submitRing.wsiOrphaned ||
		d.submitRing.completerOrphaned ||
		(d.submitRing.inFlight.count > 0 && d.timeline.completerFaulted.Load() && !d.nativeDeviceLost.Load())
}

func (d *Device) canPoolReturnedCBLocked() bool {
	return d.closeState.Load() == uint32(deviceOpen) &&
		!d.DeviceLost() &&
		!d.isFaulted() &&
		!d.isQuarantinedLocked()
}

func (d *Device) acquireCommandBufferLocked() (uintptr, int32, error) {
	if n := len(d.submitRing.freeCBs); n > 0 {
		cb := d.submitRing.freeCBs[n-1]
		d.submitRing.freeCBs[n-1] = 0
		d.submitRing.freeCBs = d.submitRing.freeCBs[:n-1]
		return cb, vkSuccess, nil
	}
	return d.vkAllocOneCommandBufferLocked()
}

func (d *Device) returnOrFreeCBLocked(cb uintptr, canPool bool) {
	if cb == 0 {
		return
	}
	if canPool && len(d.submitRing.freeCBs) < maxFreeCBs {
		d.submitRing.freeCBs = append(d.submitRing.freeCBs, cb)
		return
	}
	d.freeOrQuarantineCBLocked(cb)
}

func (d *Device) freeAllPooledCBsLocked() {
	cbs := d.submitRing.freeCBs
	d.submitRing.freeCBs = nil
	for i, cb := range cbs {
		cbs[i] = 0
		d.vkFreeOneCommandBufferLocked(cb)
	}
}

func (d *Device) retireSlotLocked(slot *inFlightSlot, canPoolCB bool) {
	if slot.transferCB != 0 {
		cb := slot.transferCB
		slot.transferCB = 0
		d.returnOrFreeCBLocked(cb, canPoolCB)
	}
	if slot.userCB != 0 {
		cb := slot.userCB
		slot.userCB = 0
		d.returnOrFreeCBLocked(cb, canPoolCB)
	}
	if slot.presentCB != 0 {
		cb := slot.presentCB
		slot.presentCB = 0
		d.returnOrFreeCBLocked(cb, canPoolCB)
	}
	for i, r := range slot.refs {
		slot.refs[i] = nil
		d.releaseRefLocked(r)
	}
	slot.refs = nil
}

func (d *Device) drainQuarantineLocked() {
	if d.submitRing.wsiOrphaned || d.submitRing.completerOrphaned {
		return
	}
	cbs := d.submitRing.quarantineCBs
	d.submitRing.quarantineCBs = nil
	for i, cb := range cbs {
		cbs[i] = 0
		d.vkFreeOneCommandBufferLocked(cb)
	}
	d.submitRing.quarantineCBs = cbs[:0]

	retired := d.submitRing.retiredQuarantine
	d.submitRing.retiredQuarantine = nil
	for i, r := range retired {
		retired[i] = nil
		// Refs already reached 0 on enqueue; destroy directly.
		r.destroyLocked(d)
	}
	d.submitRing.retiredQuarantine = retired[:0]
}

// reapCompletedLocked performs two-phase retirement of completed slots and
// runs due deferredReleases callbacks. Early-exits in O(1) when nothing is due.
func (d *Device) reapCompletedLocked() {
	completed := d.CompletedSeq()
	hasDueSlot := d.submitRing.inFlight.count > 0 && d.submitRing.inFlight.oldestSeq() <= completed
	hasDueDeferred := len(d.submitRing.deferredReleases) > 0 && d.submitRing.deferredMinSeq <= completed
	if !hasDueSlot && !hasDueDeferred {
		if d.clearResolvedInFlightLocked(completed) {
			d.drainQuarantineLocked()
		}
		return
	}

	var due [maxInFlightLimit]inFlightSlot
	n := d.submitRing.inFlight.popDue(completed, &due)

	// Retirement is decoupled from freeCBs admission so confirmed slots drain
	// even while faulted or closing; only healthy open devices reuse CBs.
	canPoolCB := d.canPoolReturnedCBLocked()
	for i := range n {
		d.retireSlotLocked(&due[i], canPoolCB)
	}

	_ = d.clearResolvedInFlightLocked(completed)
	if !d.isQuarantinedLocked() && d.submitRing.inFlight.count == 0 {
		d.drainQuarantineLocked()
	}
	if hasDueDeferred {
		d.runDueDeferredReleasesLocked(completed)
	}
}

func (d *Device) clearResolvedInFlightLocked(completed uint64) bool {
	if !d.submitRing.unresolvedInFlight || d.submitRing.completerOrphaned || d.submitRing.wsiOrphaned || d.nativeDeviceLost.Load() {
		return false
	}
	if d.submitRing.inFlight.count != 0 || completed < d.timeline.lastSubmitSeq.Load() {
		return false
	}
	d.submitRing.unresolvedInFlight = false
	return true
}

// deferReleaseLocked schedules a non-reentrant cleanup callback to run once
// CompletedSeq() >= seq. fn must not acquire d.mu or call locked Device methods.
func (d *Device) deferReleaseLocked(seq uint64, fn func()) {
	if fn == nil {
		return
	}
	if len(d.submitRing.deferredReleases) == 0 || seq < d.submitRing.deferredMinSeq {
		d.submitRing.deferredMinSeq = seq
	}
	d.submitRing.deferredReleases = append(d.submitRing.deferredReleases, deferredRelease{
		seq: seq,
		fn:  fn,
	})
}

func (d *Device) runDueDeferredReleasesLocked(completed uint64) {
	list := d.submitRing.deferredReleases
	var stackFns [8]func()
	dueFns := stackFns[:0]
	kept := list[:0]
	minSeq := ^uint64(0)
	for _, item := range list {
		if item.seq <= completed {
			dueFns = append(dueFns, item.fn)
			continue
		}
		kept = append(kept, item)
		if item.seq < minSeq {
			minSeq = item.seq
		}
	}
	clear(list[len(kept):])
	d.submitRing.deferredReleases = kept
	if len(kept) == 0 {
		d.submitRing.deferredMinSeq = 0
	} else {
		d.submitRing.deferredMinSeq = minSeq
	}
	for _, fn := range dueFns {
		if fn != nil {
			fn()
		}
	}
}

func (d *Device) drainAllDeferredReleasesLocked() {
	list := d.submitRing.deferredReleases
	d.submitRing.deferredReleases = nil
	d.submitRing.deferredMinSeq = 0
	for i := range list {
		fn := list[i].fn
		list[i].fn = nil
		if fn != nil {
			fn()
		}
	}
}

func (d *Device) drainAllOnLostLocked() {
	if d.submitRing.wsiOrphaned || d.submitRing.completerOrphaned || !d.nativeDeviceLost.Load() {
		return
	}
	d.submitRing.unresolvedInFlight = false
	var all [maxInFlightLimit]inFlightSlot
	n := d.submitRing.inFlight.popAll(&all)
	for i := range n {
		d.retireSlotLocked(&all[i], false)
	}
	d.freeAllPooledCBsLocked()
	d.drainQuarantineLocked()
}

func (d *Device) vkCreateTimelineSemaphoreLocked(initialValue uint64) (uint64, error) {
	defer d.scratch.reset()
	typeInfo, typeAddr, err := allocStruct[vkSemaphoreTypeCreateInfo](d.scratch)
	if err != nil {
		return 0, err
	}
	*typeInfo = vkSemaphoreTypeCreateInfo{
		sType:         vkStructureTypeSemaphoreTypeCreateInfo,
		semaphoreType: vkSemaphoreTypeTimeline,
		initialValue:  initialValue,
	}
	info, infoAddr, err := allocStruct[vkSemaphoreCreateInfo](d.scratch)
	if err != nil {
		return 0, err
	}
	*info = vkSemaphoreCreateInfo{
		sType: vkStructureTypeSemaphoreCreateInfo,
		pNext: typeAddr,
	}
	out, outAddr, err := allocStruct[uint64](d.scratch)
	if err != nil {
		return 0, err
	}
	if res := d.devFn.createSemaphore(d.device, infoAddr, outAddr); res != vkSuccess {
		return 0, fmt.Errorf("vulkannative: vkCreateSemaphore(timeline): VkResult %d", res)
	}
	return *out, nil
}
