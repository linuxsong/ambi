//go:build windows && (amd64 || arm64)

package d3d11native

import (
	"errors"
	"fmt"
	"math"
	"sync"
	"sync/atomic"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
	"golang.org/x/sys/windows"
)

const (
	deferredCOMStackCap = 16
	waitFailed          = windows.WAIT_FAILED
)

var (
	_ webgpu.RenderDevice        = (*Device)(nil)
	_ webgpu.SurfaceDevice       = (*Device)(nil)
	_ webgpu.Device              = (*Device)(nil)
	_ webgpu.SubmissionTracker   = (*Device)(nil)
	_ webgpu.DeviceEpochProvider = (*Device)(nil)
)

var nextDeviceEpoch atomic.Uint64

type deferredCOM struct {
	ptr   uintptr
	seq   uint64
	owner *swapchainBundle
}

type inFlightSlot struct {
	seq uint64
}

type inFlightRing struct {
	slots          [maxInFlightLimit]inFlightSlot
	head           int
	count          int
	cap            int
	deferred       []deferredCOM
	deferredMinSeq uint64
}

func (r *inFlightRing) full() bool {
	return r.count >= r.cap
}

func (r *inFlightRing) oldestSeq() uint64 {
	return r.slots[r.head].seq
}

func (r *inFlightRing) push(seq uint64) {
	idx := (r.head + r.count) % len(r.slots)
	r.slots[idx] = inFlightSlot{seq: seq}
	r.count++
}

func (r *inFlightRing) popDue(completed uint64) {
	for r.count > 0 && r.slots[r.head].seq <= completed {
		r.slots[r.head] = inFlightSlot{}
		r.head = (r.head + 1) % len(r.slots)
		r.count--
	}
}

func (r *inFlightRing) clearSlots() {
	for r.count > 0 {
		r.slots[r.head] = inFlightSlot{}
		r.head = (r.head + 1) % len(r.slots)
		r.count--
	}
	r.head = 0
}

// fenceWaiter owns the four Win32 events, the single background waiter goroutine,
// sequence atomics, wakeup channel, and waiter condition variable.
// Strict lock order: d.mu -> waiter.waitMu -> d.faultMu.
type fenceWaiter struct {
	fenceEvent   windows.Handle // auto-reset
	submitEvent  windows.Handle // auto-reset
	stopEvent    windows.Handle // manual-reset
	removedEvent windows.Handle // manual-reset

	stopOnce sync.Once
	waiterWG sync.WaitGroup

	lastSubmittedSeq atomic.Uint64
	completedSeq     atomic.Uint64
	waiterFaulted    atomic.Bool

	wakeupCh chan struct{}
	waitMu   sync.Mutex
	waitCond *sync.Cond
}

// Epoch returns the immutable, monotonically increasing generation identifier for d.
func (d *Device) Epoch() uint64 {
	if d == nil {
		return 0
	}
	return d.epoch
}

// MaxInFlight returns the normalized in-flight queue depth in [1, 4].
func (d *Device) MaxInFlight() int {
	if d == nil {
		return 0
	}
	return d.inFlight.cap
}

// LastSubmittedSeq returns the highest published submission sequence number.
func (d *Device) LastSubmittedSeq() uint64 {
	if d == nil {
		return 0
	}
	return d.waiter.lastSubmittedSeq.Load()
}

// CompletedSeq returns the highest fence sequence confirmed complete by the waiter.
func (d *Device) CompletedSeq() uint64 {
	if d == nil {
		return 0
	}
	return d.waiter.completedSeq.Load()
}

// Wakeup returns the buffered(1) single-consumer notification channel.
func (d *Device) Wakeup() <-chan struct{} {
	if d == nil {
		return nil
	}
	return d.waiter.wakeupCh
}

// Closed reports whether Close has been initiated on d (or d is nil).
func (d *Device) Closed() bool {
	if d == nil {
		return true
	}
	return deviceCloseState(d.closeState.Load()) != deviceOpen
}

// Fault returns the first latched device error (or StageDeviceLost if lost).
func (d *Device) Fault() error {
	if d == nil {
		return nil
	}
	d.faultMu.Lock()
	err := d.fault
	d.faultMu.Unlock()
	return err
}

// DeviceLost reports whether the device has transitioned into the terminal lost state.
func (d *Device) DeviceLost() bool {
	if d == nil {
		return false
	}
	return d.healthState.Load() == uint32(healthLost)
}

// LoseDevice transitions d into the terminal lost state without touching d3dDev.
func (d *Device) LoseDevice() {
	if d == nil {
		return
	}
	d.recordDeviceLost(errors.New("d3d11native: device lost (simulated)"), 0)
}

// DestroyForTest simulates terminal device loss for integration tests without touching d3dDev.
// Matches the webgpu.Device helper contract: returns nil once the lost fault is latched.
func (d *Device) DestroyForTest() error {
	if d == nil {
		return nil
	}
	d.recordDeviceLost(errors.New("d3d11native: device destroyed for test"), 0)
	return nil
}

func (d *Device) signalWakeup() {
	if d == nil || d.waiter.wakeupCh == nil {
		return
	}
	select {
	case d.waiter.wakeupCh <- struct{}{}:
	default:
	}
}

func (d *Device) broadcastWaiters() {
	if d == nil || d.waiter.waitCond == nil {
		return
	}
	d.waiter.waitMu.Lock()
	d.waiter.waitCond.Broadcast()
	d.waiter.waitMu.Unlock()
}

func (d *Device) signalStopOnce() {
	if d == nil {
		return
	}
	d.waiter.stopOnce.Do(func() {
		if d.waiter.stopEvent != 0 {
			_ = windows.SetEvent(d.waiter.stopEvent)
		}
	})
}

func (d *Device) setWinEvent(ev windows.Handle) error {
	if d.hooks != nil && d.hooks.setEvent != nil {
		return d.hooks.setEvent(ev)
	}
	return windows.SetEvent(ev)
}

func (d *Device) waitMultipleEvents(handles []windows.Handle, timeoutMS uint32) (uint32, error) {
	if d.hooks != nil && d.hooks.waitForMultiple != nil {
		return d.hooks.waitForMultiple(handles, timeoutMS)
	}
	return windows.WaitForMultipleObjects(handles, false, timeoutMS)
}

func (d *Device) setFenceEventOnCompletion(target uint64) uint32 {
	if d.hooks != nil && d.hooks.fenceSetEvent != nil {
		return d.hooks.fenceSetEvent(d.fence, target, uintptr(d.waiter.fenceEvent))
	}
	return fenceSetEventOnCompletion(d.fence, target, uintptr(d.waiter.fenceEvent))
}

func (d *Device) getFenceCompletedValue() uint64 {
	if d.hooks != nil && d.hooks.fenceCompleted != nil {
		return d.hooks.fenceCompleted(d.fence)
	}
	return fenceGetCompletedValue(d.fence)
}

func (d *Device) recordFault(err error) {
	if d == nil || err == nil {
		return
	}
	d.faultMu.Lock()
	if d.fault == nil {
		d.fault = webgpu.WrapStage(webgpu.StageDevice, err)
	}
	if d.healthState.Load() == uint32(healthHealthy) {
		d.healthState.Store(uint32(healthFaulted))
	}
	d.faultMu.Unlock()
	d.signalWakeup()
}

func (d *Device) latchWaiterFault(err error) {
	if d == nil {
		return
	}
	if err == nil {
		err = errors.New("d3d11native: fence waiter fault")
	}
	d.faultMu.Lock()
	if d.fault == nil {
		d.fault = webgpu.WrapStage(webgpu.StageDevice, err)
	}
	if d.healthState.Load() == uint32(healthHealthy) {
		d.healthState.Store(uint32(healthFaulted))
	}
	// Publish waiterFaulted strictly after latching fault and healthState under faultMu.
	d.waiter.waiterFaulted.Store(true)
	d.faultMu.Unlock()
	d.broadcastWaiters()
	d.signalWakeup()
}

func (d *Device) recordDeviceLost(err error, reason uint32) {
	if d == nil {
		return
	}
	if err == nil {
		err = errors.New("d3d11native: device lost")
	}
	d.faultMu.Lock()
	if reason != 0 || d.removedReason.Load() == 0 {
		d.removedReason.Store(reason)
	}
	if stage, ok := webgpu.StageOf(d.fault); d.fault == nil || !ok || stage != webgpu.StageDeviceLost {
		d.fault = webgpu.ForceStage(webgpu.StageDeviceLost, err)
	}
	d.healthState.Store(uint32(healthLost))
	d.faultMu.Unlock()
	d.signalStopOnce()
	d.broadcastWaiters()
	d.signalWakeup()
}

func (d *Device) recordHRFault(op string, hr uint32) {
	if isDeviceLostHRESULT(hr) {
		reason := d.queryRemovedReason()
		d.recordDeviceLost(fmt.Errorf("%w (removedReason=%#x)", hrErr(op, hr), reason), reason)
		return
	}
	d.recordFault(hrErr(op, hr))
}

func (d *Device) queryRemovedReason() uint32 {
	if d.hooks != nil && d.hooks.getRemovedReason != nil {
		return d.hooks.getRemovedReason(d.d3dDev)
	}
	if d.d3dDev == 0 {
		return 0
	}
	return devGetDeviceRemovedReason(d.d3dDev)
}

func (d *Device) runFenceWaiter() {
	defer d.waiter.waiterWG.Done()
	idleHandles := [3]windows.Handle{d.waiter.stopEvent, d.waiter.removedEvent, d.waiter.submitEvent}
	inFlightHandles := [3]windows.Handle{d.waiter.stopEvent, d.waiter.removedEvent, d.waiter.fenceEvent}
	for {
		// Exit only on terminal DeviceLost (or stopEvent in wait helpers) so Close()
		// can drain published submissions during deviceClosingDraining without deadlocking.
		if d.DeviceLost() {
			return
		}
		last := d.waiter.lastSubmittedSeq.Load()
		comp := d.waiter.completedSeq.Load()
		if last <= comp {
			if !d.waitIdleEvents(idleHandles[:]) {
				return
			}
			continue
		}
		target := comp + 1
		hr := d.setFenceEventOnCompletion(target)
		if int32(hr) < 0 {
			if isDeviceLostHRESULT(hr) {
				reason := d.queryRemovedReason()
				d.recordDeviceLost(fmt.Errorf("%w (removedReason=%#x)", hrErr("ID3D11Fence.SetEventOnCompletion", hr), reason), reason)
			} else {
				d.latchWaiterFault(hrErr("ID3D11Fence.SetEventOnCompletion", hr))
			}
			return
		}
		if !d.waitInFlightEvents(inFlightHandles[:], target) {
			return
		}
	}
}

func (d *Device) waitIdleEvents(handles []windows.Handle) bool {
	res, err := d.waitMultipleEvents(handles, windows.INFINITE)
	if err != nil || res == waitFailed {
		d.latchWaiterFault(fmt.Errorf("d3d11native: WaitForMultipleObjects(idle) failed (res=%#x err=%w)", res, err))
		return false
	}
	switch res {
	case waitObject0:
		return false
	case waitObject0 + 1:
		reason := d.queryRemovedReason()
		d.recordDeviceLost(fmt.Errorf("d3d11native: device removed event signaled (removedReason=%#x)", reason), reason)
		return false
	case waitObject0 + 2:
		return true
	default:
		d.latchWaiterFault(fmt.Errorf("d3d11native: WaitForMultipleObjects(idle) unexpected result %#x", res))
		return false
	}
}

func (d *Device) waitInFlightEvents(handles []windows.Handle, target uint64) bool {
	res, err := d.waitMultipleEvents(handles, windows.INFINITE)
	if err != nil || res == waitFailed {
		d.latchWaiterFault(fmt.Errorf("d3d11native: WaitForMultipleObjects(inFlight) failed (res=%#x err=%w)", res, err))
		return false
	}
	switch res {
	case waitObject0:
		return false
	case waitObject0 + 1:
		reason := d.queryRemovedReason()
		d.recordDeviceLost(fmt.Errorf("d3d11native: device removed event signaled (removedReason=%#x)", reason), reason)
		return false
	case waitObject0 + 2:
		return d.handleFenceSignaled(target)
	default:
		d.latchWaiterFault(fmt.Errorf("d3d11native: WaitForMultipleObjects(inFlight) unexpected result %#x", res))
		return false
	}
}

func (d *Device) handleFenceSignaled(target uint64) bool {
	rawVal := d.getFenceCompletedValue()
	if rawVal == math.MaxUint64 {
		reason := d.queryRemovedReason()
		d.recordDeviceLost(fmt.Errorf("d3d11native: ID3D11Fence.GetCompletedValue returned UINT64_MAX (removedReason=%#x)", reason), reason)
		return false
	}
	if rawVal < target {
		d.latchWaiterFault(fmt.Errorf("d3d11native: fence completed=%d < target=%d", rawVal, target))
		return false
	}
	d.faultMu.Lock()
	if d.healthState.Load() == uint32(healthLost) {
		d.faultMu.Unlock()
		return false
	}
	pub := d.waiter.lastSubmittedSeq.Load()
	clamped := min(rawVal, pub)
	cur := d.waiter.completedSeq.Load()
	advanced := clamped > cur
	if advanced {
		d.waiter.completedSeq.Store(clamped)
	}
	d.faultMu.Unlock()
	if advanced {
		d.broadcastWaiters()
		d.signalWakeup()
	}
	return true
}

// signalFenceAsyncLocked executes strict publication ordering:
// ctx4Signal == S_OK -> ctxFlush -> lastSubmittedSeq.Store(target) -> SetEvent(submitEvent).
// committed is true once the GPU signal and lastSubmittedSeq publication have succeeded,
// even if SetEvent(submitEvent) subsequently fails and latches waiterFaulted.
func (d *Device) signalFenceAsyncLocked() (seq uint64, committed bool, err error) {
	curLast := d.waiter.lastSubmittedSeq.Load()
	if curLast >= math.MaxUint64-1 {
		err = errors.New("d3d11native: fence sequence exhausted")
		d.recordDeviceLost(err, d.queryRemovedReason())
		return 0, false, err
	}
	target := curLast + 1
	var sigHR uint32
	if d.hooks != nil && d.hooks.fenceSignal != nil {
		sigHR = d.hooks.fenceSignal(d.d3dCtx4, d.fence, target)
	} else {
		sigHR = ctx4Signal(d.d3dCtx4, d.fence, target)
	}
	if int32(sigHR) < 0 {
		d.recordHRFault("ID3D11DeviceContext4.Signal", sigHR)
		return 0, false, d.Fault()
	}
	ctxFlush(d.d3dCtx)
	d.waiter.lastSubmittedSeq.Store(target)
	d.immediatePending = false
	if evErr := d.setWinEvent(d.waiter.submitEvent); evErr != nil {
		err = fmt.Errorf("d3d11native: SetEvent(submit) failed: %w", evErr)
		d.latchWaiterFault(err)
		return target, true, err
	}
	return target, true, nil
}

// waitForSeq blocks until completedSeq >= target, close begins, the device is lost,
// or waiterFaulted is latched. It intentionally omits !isFaulted() so healthFaulted
// devices with a healthy waiter can still drain in-flight work during WaitIdle.
func (d *Device) waitForSeq(target uint64) {
	if d == nil || d.waiter.waitCond == nil {
		return
	}
	d.waiter.waitMu.Lock()
	for d.waiter.completedSeq.Load() < target &&
		d.closeState.Load() == uint32(deviceOpen) &&
		!d.DeviceLost() &&
		!d.waiter.waiterFaulted.Load() {
		d.waiter.waitCond.Wait()
	}
	d.waiter.waitMu.Unlock()
}

// waitForDrain blocks during Close() until completedSeq >= target, the device
// is lost, or waiterFaulted is latched. Unlike waitForSeq, it intentionally
// continues waiting while closeState is deviceClosingDraining.
func (d *Device) waitForDrain(target uint64) {
	if d == nil || d.waiter.waitCond == nil {
		return
	}
	d.waiter.waitMu.Lock()
	for d.waiter.completedSeq.Load() < target &&
		!d.DeviceLost() &&
		!d.waiter.waiterFaulted.Load() {
		d.waiter.waitCond.Wait()
	}
	d.waiter.waitMu.Unlock()
}

// WaitIdle drains any pending immediate writes (without occupying a ring slot)
// and waits for all published submissions to complete.
func (d *Device) WaitIdle() {
	if d == nil {
		return
	}
	d.mu.Lock()
	if d.closeState.Load() != uint32(deviceOpen) || d.DeviceLost() {
		d.mu.Unlock()
		return
	}
	if d.waiter.waiterFaulted.Load() {
		d.reapCompletedLocked()
		d.mu.Unlock()
		return
	}
	if d.immediatePending {
		_, _, _ = d.signalFenceAsyncLocked()
		if d.waiter.waiterFaulted.Load() || d.DeviceLost() {
			d.reapCompletedLocked()
			d.mu.Unlock()
			return
		}
	}
	target := d.waiter.lastSubmittedSeq.Load()
	if target > d.waiter.completedSeq.Load() {
		d.mu.Unlock()
		d.waitForSeq(target)
		d.mu.Lock()
	}
	d.reapCompletedLocked()
	d.mu.Unlock()
}

func (d *Device) releaseCOMObj(ptr uintptr) {
	if ptr == 0 {
		return
	}
	if d.hooks != nil && d.hooks.releaseCOM != nil {
		d.hooks.releaseCOM(ptr)
		return
	}
	comRelease(ptr)
}

func (d *Device) releaseCOMSlice(ptrs []uintptr) {
	for _, ptr := range ptrs {
		d.releaseCOMObj(ptr)
	}
}

func (d *Device) deferReleaseCOMLocked(ptr uintptr, seq uint64) {
	d.deferReleaseBundleCOMLocked(ptr, seq, nil)
}

func (d *Device) deferReleaseBundleCOMLocked(ptr uintptr, seq uint64, owner *swapchainBundle) {
	if ptr == 0 {
		return
	}
	// Swapchain-owned COM pointers must never be released while holding d.mu.
	if owner == nil && seq <= d.CompletedSeq() {
		d.releaseCOMObj(ptr)
		return
	}
	if len(d.inFlight.deferred) == 0 || seq < d.inFlight.deferredMinSeq {
		d.inFlight.deferredMinSeq = seq
	}
	d.inFlight.deferred = append(d.inFlight.deferred, deferredCOM{ptr: ptr, seq: seq, owner: owner})
}

// extractCompletedSwapchainCOMsLocked removes completed swapchain-owned deferred
// COM entries matching owner (or all swapchain-owned entries when owner is nil)
// so callers can release them outside d.mu.
func (d *Device) extractCompletedSwapchainCOMsLocked(owner *swapchainBundle, out *[]uintptr) {
	d.extractSwapchainCOMsLocked(owner, true, d.CompletedSeq(), out)
}

// extractDeferredSwapchainCOMsLocked removes deferred COM pointers owned by
// owner (or all swapchain-owned entries when owner is nil) and appends them to out.
func (d *Device) extractDeferredSwapchainCOMsLocked(owner *swapchainBundle, out *[]uintptr) {
	d.extractSwapchainCOMsLocked(owner, false, 0, out)
}

func (d *Device) extractSwapchainCOMsLocked(owner *swapchainBundle, completedOnly bool, completed uint64, out *[]uintptr) {
	list := d.inFlight.deferred
	if len(list) == 0 {
		return
	}
	kept := list[:0]
	minSeq := uint64(math.MaxUint64)
	for _, item := range list {
		ownerMatch := (owner == nil && item.owner != nil) || (owner != nil && item.owner == owner)
		due := !completedOnly || item.seq <= completed
		if ownerMatch && due {
			if item.ptr != 0 {
				*out = append(*out, item.ptr)
			}
			continue
		}
		kept = append(kept, item)
		if item.seq < minSeq {
			minSeq = item.seq
		}
	}
	clear(list[len(kept):])
	d.inFlight.deferred = kept
	if len(kept) == 0 {
		d.inFlight.deferredMinSeq = 0
	} else {
		d.inFlight.deferredMinSeq = minSeq
	}
}

func (d *Device) reapCompletedLocked() {
	completed := d.CompletedSeq()
	d.inFlight.popDue(completed)
	if len(d.inFlight.deferred) == 0 || d.inFlight.deferredMinSeq > completed {
		return
	}
	var stackBuf [deferredCOMStackCap]uintptr
	n := 0
	var overflow []uintptr
	list := d.inFlight.deferred
	kept := list[:0]
	minSeq := uint64(math.MaxUint64)
	for _, item := range list {
		// Never release swapchain-owned COM pointers while holding d.mu.
		if item.owner == nil && item.seq <= completed {
			if n < len(stackBuf) {
				stackBuf[n] = item.ptr
				n++
			} else {
				overflow = append(overflow, item.ptr)
			}
			continue
		}
		kept = append(kept, item)
		if item.seq < minSeq {
			minSeq = item.seq
		}
	}
	clear(list[len(kept):])
	d.inFlight.deferred = kept
	if len(kept) == 0 {
		d.inFlight.deferredMinSeq = 0
	} else {
		d.inFlight.deferredMinSeq = minSeq
	}
	for i := range n {
		d.releaseCOMObj(stackBuf[i])
	}
	for _, ptr := range overflow {
		d.releaseCOMObj(ptr)
	}
}

// Close extracts and releases all owner != nil swapchain entries outside d.mu
// before finishCloseLocked calls drainAllDeferredCOMLocked.
func (d *Device) drainAllDeferredCOMLocked() {
	list := d.inFlight.deferred
	d.inFlight.deferred = nil
	d.inFlight.deferredMinSeq = 0
	for i := range list {
		ptr := list[i].ptr
		list[i] = deferredCOM{}
		d.releaseCOMObj(ptr)
	}
}

func markSeqMax(dst *uint64, seq uint64) {
	if seq > *dst {
		*dst = seq
	}
}

func markTexSeq(tex *textureRes, seq uint64) {
	if tex == nil {
		return
	}
	markSeqMax(&tex.lastSubmitSeq, seq)
	if tex.swapchain != nil {
		markSeqMax(&tex.swapchain.lastSubmitSeq, seq)
	}
}

func markViewSeq(v *textureViewRes, seq uint64) {
	if v == nil {
		return
	}
	markSeqMax(&v.lastSubmitSeq, seq)
	if v.swapchain != nil {
		markSeqMax(&v.swapchain.lastSubmitSeq, seq)
	}
	markTexSeq(v.tex, seq)
}

func markCmdBufResourcesSeqLocked(cmds []recordedCmd, seq uint64) {
	for i := range cmds {
		cmd := &cmds[i]
		switch cmd.kind {
		case cmdRenderPass:
			markPassResourcesSeqLocked(cmd.pass, seq)
		case cmdCopyTexToTex:
			markTexSeq(cmd.texCopy.srcTex, seq)
			markTexSeq(cmd.texCopy.dstTex, seq)
		case cmdCopyTexToBuf:
			markTexSeq(cmd.copy.srcTex, seq)
			if cmd.copy.dstBuf != nil {
				markSeqMax(&cmd.copy.dstBuf.lastSubmitSeq, seq)
			}
		}
	}
}

func markPassResourcesSeqLocked(pass *renderPassRes, seq uint64) {
	if pass == nil {
		return
	}
	markViewSeq(pass.rtvView, seq)
	for i := range pass.ops {
		op := &pass.ops[i]
		if op.pipe != nil {
			markSeqMax(&op.pipe.lastSubmitSeq, seq)
		}
		if op.vb != nil {
			markSeqMax(&op.vb.lastSubmitSeq, seq)
		}
		if op.group == nil {
			continue
		}
		for j := range op.group.entryCount {
			e := &op.group.entries[j]
			if e.buf != nil {
				markSeqMax(&e.buf.lastSubmitSeq, seq)
			}
			markViewSeq(e.view, seq)
		}
	}
}
