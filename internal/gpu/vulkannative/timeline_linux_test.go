//go:build linux && !android && (amd64 || arm64)

package vulkannative

import (
	"bytes"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
)

func openFakeDevice(t *testing.T, fake *fakeVulkanState, maxInFlight int) *Device {
	t.Helper()
	dev, _, err := openWithOptionsWith(
		func() (vkProbeAPI, error) { return fake, nil },
		func() (*vkABIScratch, error) { return newVKABIScratch(defaultScratchCap) },
		OpenOptions{SuppressDiagnosticPrint: true, MaxInFlight: maxInFlight},
		&bytes.Buffer{},
		false,
	)
	if err != nil {
		t.Fatalf("openFakeDevice(maxInFlight=%d) failed: %v", maxInFlight, err)
	}
	return dev
}

func submitEmptyCmd(t *testing.T, dev *Device) webgpu.CommandBuffer {
	t.Helper()
	enc := dev.CreateCommandEncoder()
	if enc == 0 {
		t.Fatalf("CreateCommandEncoder failed: %v", dev.Fault())
	}
	cb := dev.Finish(enc)
	dev.ReleaseCommandEncoder(enc)
	if cb == 0 {
		t.Fatalf("Finish failed: %v", dev.Fault())
	}
	dev.Submit(cb)
	return cb
}

func waitCondition(t *testing.T, label string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", label)
}

func TestCommandBufferOwnershipAndFreePool(t *testing.T) {
	t.Run("tombstone_and_delayed_release_after_reuse", func(t *testing.T) {
		fake := newDefaultFakeVulkan()
		dev := openFakeDevice(t, fake, 3)
		defer dev.Close()

		cb1 := submitEmptyCmd(t, dev)
		cb1Res := dev.handles[uint64(cb1)].(*cmdBufRes)
		if !cb1Res.submitted || cb1Res.vkCB != 0 || cb1Res.refs != nil {
			t.Fatalf("submitted cmdBufRes not demoted to tombstone: %+v", cb1Res)
		}
		dev.WaitIdle()
		dev.mu.Lock()
		dev.reapCompletedLocked()
		pooledCount := len(dev.submitRing.freeCBs)
		pooledCB := dev.submitRing.freeCBs[0]
		dev.mu.Unlock()
		if pooledCount != 1 {
			t.Fatalf("freeCBs len = %d, want 1", pooledCount)
		}

		// Reuse pooled CB on a new encoder BEFORE releasing old tombstone cb1.
		enc2 := dev.CreateCommandEncoder()
		reusedCB := dev.handles[uint64(enc2)].(*encoderRes).vkCB
		if reusedCB != pooledCB {
			t.Fatalf("expected reused vkCB %#x, got %#x", pooledCB, reusedCB)
		}
		beforeFree := fake.freeCBCalls
		dev.ReleaseCommandBuffer(cb1)
		if fake.freeCBCalls != beforeFree {
			t.Fatalf("releasing submitted tombstone freed reused CB: %d -> %d", beforeFree, fake.freeCBCalls)
		}
		cb2 := dev.Finish(enc2)
		dev.ReleaseCommandEncoder(enc2)
		dev.Submit(cb2)
		dev.ReleaseCommandBuffer(cb2)
		dev.WaitIdle()
		// Immediate release of already-submitted handle is a no-op.
		cb3 := submitEmptyCmd(t, dev)
		dev.ReleaseCommandBuffer(cb3)
		dev.WaitIdle()
	})

	t.Run("out_of_order_submit_and_pool_cap_8", func(t *testing.T) {
		fake := newDefaultFakeVulkan()
		dev := openFakeDevice(t, fake, 4)
		defer dev.Close()

		const total = maxFreeCBs + 3
		var encs [total]webgpu.CommandEncoder
		var cbs [total]webgpu.CommandBuffer
		for i := range total {
			encs[i] = dev.CreateCommandEncoder()
		}
		for i := total - 1; i >= 0; i-- {
			cbs[i] = dev.Finish(encs[i])
			dev.ReleaseCommandEncoder(encs[i])
		}
		// Submit in reverse creation order while holding slots concurrently.
		for i := total - 1; i >= 0; i-- {
			dev.Submit(cbs[i])
			dev.ReleaseCommandBuffer(cbs[i])
		}
		dev.WaitIdle()
		dev.mu.Lock()
		dev.reapCompletedLocked()
		pooled := len(dev.submitRing.freeCBs)
		dev.mu.Unlock()
		if pooled != maxFreeCBs {
			t.Fatalf("freeCBs len = %d, want cap %d", pooled, maxFreeCBs)
		}
		if fake.freeCBCalls < total-maxFreeCBs {
			t.Fatalf("expected overflow CBs freed (freeCBCalls=%d, want >= %d)", fake.freeCBCalls, total-maxFreeCBs)
		}
	})

	t.Run("abnormal_paths_never_return_cb_to_free_pool", func(t *testing.T) {
		fake := newDefaultFakeVulkan()
		dev := openFakeDevice(t, fake, 2)
		defer dev.Close()

		// 1. Unfinished encoder released directly.
		enc1 := dev.CreateCommandEncoder()
		dev.ReleaseCommandEncoder(enc1)
		// 2. Discarded pending transfer.
		tex := dev.CreateTexture(webgpu.TextureDescriptor{
			Usage:  webgpu.TextureUsageCopyDestination | webgpu.TextureUsageTextureBinding,
			Size:   webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1},
			Format: webgpu.TextureFormatRGBA8Unorm,
		})
		dev.WriteTexture(webgpu.TextureCopy{Texture: tex}, bytes.Repeat([]byte{1}, 64),
			webgpu.TextureDataLayout{BytesPerRow: 16, RowsPerImage: 4},
			webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1})
		dev.mu.Lock()
		dev.discardPendingTransferLocked()
		dev.mu.Unlock()
		// 3. Aborted failed encoder.
		enc2 := dev.CreateCommandEncoder()
		dev.handles[uint64(enc2)].(*encoderRes).failed = true
		if cb := dev.Finish(enc2); cb != 0 {
			t.Fatalf("Finish(failed encoder) returned %d", cb)
		}
		dev.ReleaseCommandEncoder(enc2)
		// 4. Unsubmitted command buffer released.
		enc3 := dev.CreateCommandEncoder()
		unsub := dev.Finish(enc3)
		dev.ReleaseCommandEncoder(enc3)
		dev.ReleaseCommandBuffer(unsub)
		// 5. beginCommandBuffer failure frees CB directly.
		fake.failBeginCB = vkErrorOutOfHostMemory
		if enc4 := dev.CreateCommandEncoder(); enc4 != 0 {
			t.Fatal("expected CreateCommandEncoder failure on beginCommandBuffer OOM")
		}
		fake.failBeginCB = vkSuccess

		dev.mu.Lock()
		poolLen := len(dev.submitRing.freeCBs)
		dev.mu.Unlock()
		if poolLen != 0 {
			t.Fatalf("abnormal CB entered freeCBs: len=%d", poolLen)
		}
		dev.ReleaseTexture(tex)
	})

	t.Run("submit_failure_cleans_sealed_transfer_preserves_user_cmd", func(t *testing.T) {
		for _, failCode := range []int32{vkErrorOutOfDeviceMemory, vkErrorDeviceLost} {
			// Transfer-only path.
			fake1 := newDefaultFakeVulkan()
			t.Cleanup(fake1.freeAllMapped)
			dev1 := openFakeDevice(t, fake1, 2)
			tex1 := dev1.CreateTexture(webgpu.TextureDescriptor{
				Usage:  webgpu.TextureUsageCopyDestination | webgpu.TextureUsageTextureBinding,
				Size:   webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1},
				Format: webgpu.TextureFormatRGBA8Unorm,
			})
			tex1Res := dev1.handles[uint64(tex1)].(*imageRes)
			dev1.WriteTexture(webgpu.TextureCopy{Texture: tex1}, bytes.Repeat([]byte{2}, 64),
				webgpu.TextureDataLayout{BytesPerRow: 16, RowsPerImage: 4},
				webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1})
			beforeFreeCB1 := fake1.freeCBCalls
			fake1.failQueueSubmit = failCode
			dev1.Submit(0)
			if fake1.freeCBCalls != beforeFreeCB1+1 || dev1.pendingTransfer.recording || tex1Res.execLayout != vkImageLayoutUndefined || len(dev1.submitRing.freeCBs) != 0 {
				t.Fatalf("transfer-only fail(%d): freeCB %d->%d rec=%v layout=%d freePool=%d",
					failCode, beforeFreeCB1, fake1.freeCBCalls, dev1.pendingTransfer.recording, tex1Res.execLayout, len(dev1.submitRing.freeCBs))
			}
			dev1.ReleaseTexture(tex1)
			dev1.Close()

			// Transfer + user cmd path: sealed transfer is freed, user cmdBufRes keeps ownership.
			fake2 := newDefaultFakeVulkan()
			t.Cleanup(fake2.freeAllMapped)
			dev2 := openFakeDevice(t, fake2, 2)
			tex2 := dev2.CreateTexture(webgpu.TextureDescriptor{
				Usage:  webgpu.TextureUsageCopyDestination | webgpu.TextureUsageTextureBinding,
				Size:   webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1},
				Format: webgpu.TextureFormatRGBA8Unorm,
			})
			dev2.WriteTexture(webgpu.TextureCopy{Texture: tex2}, bytes.Repeat([]byte{3}, 64),
				webgpu.TextureDataLayout{BytesPerRow: 16, RowsPerImage: 4},
				webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1})
			enc := dev2.CreateCommandEncoder()
			userCB := dev2.Finish(enc)
			dev2.ReleaseCommandEncoder(enc)
			userRes := dev2.handles[uint64(userCB)].(*cmdBufRes)
			origVKCB := userRes.vkCB
			beforeFreeCB2 := fake2.freeCBCalls
			fake2.failQueueSubmit = failCode
			dev2.Submit(userCB)
			if fake2.freeCBCalls != beforeFreeCB2+1 || userRes.submitted || userRes.vkCB != origVKCB || dev2.pendingTransfer.recording {
				t.Fatalf("transfer+user fail(%d): freeCB %d->%d submitted=%v vkCB=%#x/%#x rec=%v",
					failCode, beforeFreeCB2, fake2.freeCBCalls, userRes.submitted, userRes.vkCB, origVKCB, dev2.pendingTransfer.recording)
			}
			dev2.ReleaseCommandBuffer(userCB)
			if fake2.freeCBCalls != beforeFreeCB2+2 {
				t.Fatalf("releasing preserved user cmdBufRes after fail(%d) did not free CB: %d->%d",
					failCode, beforeFreeCB2, fake2.freeCBCalls)
			}
			dev2.ReleaseTexture(tex2)
			dev2.Close()
		}
	})
}

func TestStopSignalOnceAndOrphanedCompleterScratch(t *testing.T) {
	t.Run("concurrent_close_and_device_lost_signals_once", func(t *testing.T) {
		fake := newDefaultFakeVulkan()
		dev := openFakeDevice(t, fake, 3)
		var wg sync.WaitGroup
		for range 8 {
			wg.Add(2)
			go func() {
				defer wg.Done()
				dev.recordDeviceLost(errors.New("concurrent loss"))
			}()
			go func() {
				defer wg.Done()
				dev.Close()
			}()
		}
		wg.Wait()
		if got := fake.signalSemCallCount(); got != 1 {
			t.Fatalf("vkSignalSemaphore called %d times, want 1", got)
		}
	})

	t.Run("signal_semaphore_errors_do_not_deadlock", func(t *testing.T) {
		for _, tc := range []struct {
			name     string
			code     int32
			wantLost bool
		}{
			{"oom", vkErrorOutOfHostMemory, false},
			{"device_lost", vkErrorDeviceLost, true},
		} {
			t.Run(tc.name, func(t *testing.T) {
				fake := newDefaultFakeVulkan()
				fake.failSignalSem = tc.code
				dev := openFakeDevice(t, fake, 2)
				dev.Close()
				if dev.Fault() == nil || dev.DeviceLost() != tc.wantLost || fake.signalSemCallCount() != 1 {
					t.Fatalf("signal error(%s): fault=%v lost=%v(want %v) calls=%d",
						tc.name, dev.Fault(), dev.DeviceLost(), tc.wantLost, fake.signalSemCallCount())
				}
			})
		}
	})

	t.Run("close_timeout_orphans_completer_and_keeps_its_scratch", func(t *testing.T) {
		fake := newDefaultFakeVulkan()
		fake.semManual = true
		releaseWait := make(chan struct{})
		enteredWait := make(chan struct{}, 1)
		fake.setWaitSemHook(func(_, _ uint64) (int32, bool) {
			select {
			case enteredWait <- struct{}{}:
			default:
			}
			<-releaseWait
			return vkTimeout, true
		})
		fake.setFailSignalSem(vkErrorOutOfHostMemory)
		fake.setFailWaitIdle(vkErrorOutOfDeviceMemory)

		dev := openFakeDevice(t, fake, 2)
		dev.mu.Lock()
		dev.timeline.stopWaitTimeoutHook = func() time.Duration { return 20 * time.Millisecond }
		dev.mu.Unlock()

		cb := submitEmptyCmd(t, dev)
		dev.ReleaseCommandBuffer(cb)
		<-enteredWait

		dev.Close()
		if !dev.submitRing.completerOrphaned || !dev.submitRing.unresolvedInFlight {
			t.Fatalf("expected completerOrphaned && unresolvedInFlight, got orphaned=%v unresolved=%v",
				dev.submitRing.completerOrphaned, dev.submitRing.unresolvedInFlight)
		}
		if dev.scratch != nil {
			t.Fatal("expected owner scratch freed on orphan Close")
		}
		if dev.timeline.completerScratch == nil || dev.timeline.stopSignalScratch == nil {
			t.Fatal("orphan Close freed completerScratch/stopSignalScratch while completer still active")
		}

		// Unblock completer after Close returns so goroutine exits cleanly without UAF.
		close(releaseWait)
		<-dev.timeline.completerDone
		// Safe to release test-retained scratch buffers now that completer exited.
		dev.mu.Lock()
		dev.freeCompleterScratchLocked()
		dev.mu.Unlock()
	})
}

func TestCompleterHandshakeTimeoutJumpAndLinearization(t *testing.T) {
	t.Run("early_gpu_completion_before_last_submit_seq_store", func(t *testing.T) {
		fake := newDefaultFakeVulkan()
		fake.semManual = true
		var clampObserved atomic.Bool
		var seq2HookDone = make(chan struct{})
		var seq1Entered = make(chan struct{}, 1)

		fake.setGetSemValHook(func(_ uint64) (uint64, int32, bool) {
			if !clampObserved.Load() {
				// Report seq 2 complete while lastSubmitSeq is still 1 (after seq=2 submit, before Store(2)).
				clampObserved.Store(true)
				return 2, vkSuccess, true
			}
			return 0, 0, false
		})
		fake.setWaitSemHook(func(_, target uint64) (int32, bool) {
			if target == 1 {
				select {
				case seq1Entered <- struct{}{}:
				default:
				}
			}
			return 0, false
		})

		dev := openFakeDevice(t, fake, 3)
		defer dev.Close()
		dev.mu.Lock()
		dev.timeline.afterQueueSubmitHook = func(seq uint64) {
			if seq != 2 {
				return
			}
			// Advance timeline counter to 2 while lastSubmitSeq is still 1.
			fake.advanceSemaphore(dev.timeline.timelineSem, 2)
			// Wait until completer reads val=2 and clamps to pub=1 (or advances to 1).
			waitCondition(t, "completer clamp pass", func() bool { return dev.CompletedSeq() == 1 })
			close(seq2HookDone)
		}
		dev.mu.Unlock()

		cb1 := submitEmptyCmd(t, dev)
		dev.ReleaseCommandBuffer(cb1)
		<-seq1Entered

		cb2 := submitEmptyCmd(t, dev)
		dev.ReleaseCommandBuffer(cb2)
		<-seq2HookDone

		waitCondition(t, "completedSeq reaches 2", func() bool { return dev.CompletedSeq() == 2 })
	})

	t.Run("vk_timeout_retry_and_jump_completion_1_to_4", func(t *testing.T) {
		fake := newDefaultFakeVulkan()
		fake.semManual = true
		var timeouts atomic.Int32
		fake.setWaitSemHook(func(_, _ uint64) (int32, bool) {
			if timeouts.Add(1) <= 2 {
				return vkTimeout, true
			}
			return 0, false
		})
		dev := openFakeDevice(t, fake, 4)
		defer dev.Close()

		for range 4 {
			cb := submitEmptyCmd(t, dev)
			dev.ReleaseCommandBuffer(cb)
		}
		waitCondition(t, "two VK_TIMEOUT retries", func() bool { return timeouts.Load() >= 2 })
		if dev.CompletedSeq() != 0 {
			t.Fatalf("completedSeq advanced on VK_TIMEOUT: %d", dev.CompletedSeq())
		}
		// Jump directly to 4.
		fake.advanceSemaphore(dev.timeline.timelineSem, 4)
		waitCondition(t, "jump completion to 4", func() bool { return dev.CompletedSeq() == 4 })
	})

	t.Run("device_lost_prevents_completed_seq_growth_and_stop_sem_does_not_advance", func(t *testing.T) {
		fake := newDefaultFakeVulkan()
		fake.semManual = true
		dev := openFakeDevice(t, fake, 2)
		cb := submitEmptyCmd(t, dev)
		dev.ReleaseCommandBuffer(cb)
		dev.recordDeviceLost(errors.New("loss before completion"))
		if dev.advanceCompletedSeqIfHealthy(1) {
			t.Fatal("advanceCompletedSeqIfHealthy succeeded after DeviceLost")
		}
		dev.Close()
		if dev.CompletedSeq() != 0 {
			t.Fatalf("stopSem or DeviceLost advanced completedSeq to %d", dev.CompletedSeq())
		}
	})

	t.Run("idle_zero_polling", func(t *testing.T) {
		fake := newDefaultFakeVulkan()
		dev := openFakeDevice(t, fake, 2)
		defer dev.Close()
		beforeWait := fake.waitSemCallCount()
		time.Sleep(30 * time.Millisecond)
		if after := fake.waitSemCallCount(); after != beforeWait {
			t.Fatalf("idle completer polled waitSemaphores: %d -> %d", beforeWait, after)
		}
	})
}

func TestCompleterFaultQuarantineAndWaiterUnblock(t *testing.T) {
	t.Run("completer_oom_quarantines_then_waitidle_retires_without_deadlock", func(t *testing.T) {
		fake := newDefaultFakeVulkan()
		fake.semManual = true
		fake.failWaitSem = vkErrorOutOfDeviceMemory
		dev := openFakeDevice(t, fake, 2)
		defer dev.Close()

		tex := dev.CreateTexture(webgpu.TextureDescriptor{
			Usage:  webgpu.TextureUsageCopyDestination | webgpu.TextureUsageTextureBinding,
			Size:   webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1},
			Format: webgpu.TextureFormatRGBA8Unorm,
		})
		cb := submitEmptyCmd(t, dev)
		dev.ReleaseCommandBuffer(cb)
		waitCondition(t, "completerFaulted", func() bool { return dev.timeline.completerFaulted.Load() })

		beforeDestroy := fake.destroyImageCalls
		dev.ReleaseTexture(tex)
		if fake.destroyImageCalls != beforeDestroy {
			t.Fatalf("texture destroyed while quarantined after completer OOM: %d -> %d",
				beforeDestroy, fake.destroyImageCalls)
		}
		if dev.Fault() == nil || dev.DeviceLost() {
			t.Fatalf("unexpected fault/lost: fault=%v lost=%v", dev.Fault(), dev.DeviceLost())
		}

		// WaitIdle succeeds and must retire the slot even though completerFaulted is true.
		dev.WaitIdle()
		if dev.submitRing.inFlight.count != 0 || len(dev.submitRing.retiredQuarantine) != 0 {
			t.Fatalf("WaitIdle failed to retire quarantined slot: inFlight=%d retired=%d",
				dev.submitRing.inFlight.count, len(dev.submitRing.retiredQuarantine))
		}
		if fake.destroyImageCalls != beforeDestroy+1 || len(dev.submitRing.freeCBs) != 0 {
			t.Fatalf("post-fault WaitIdle mismatch: destroyImg=%d(+%d) freeCBs=%d",
				fake.destroyImageCalls, fake.destroyImageCalls-beforeDestroy, len(dev.submitRing.freeCBs))
		}
		if dev.Fault() == nil {
			t.Fatal("WaitIdle cleared sticky completer fault")
		}
	})

	t.Run("waiters_unblock_on_completer_fault", func(t *testing.T) {
		fake := newDefaultFakeVulkan()
		fake.semManual = true
		dev := openFakeDevice(t, fake, 1)
		defer dev.Close()

		buf := dev.CreateBuffer(webgpu.BufferDescriptor{
			Usage: webgpu.BufferUsageCopyDestination | webgpu.BufferUsageMapRead,
			Size:  4 * 256,
		})
		rt := dev.CreateTexture(webgpu.TextureDescriptor{
			Usage:  webgpu.TextureUsageRenderAttachment | webgpu.TextureUsageCopySource,
			Size:   webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1},
			Format: webgpu.TextureFormatRGBA8Unorm,
		})
		enc := dev.CreateCommandEncoder()
		dev.CopyTextureToBuffer(enc,
			webgpu.TextureCopy{Texture: rt},
			webgpu.BufferCopy{Buffer: buf, Layout: webgpu.TextureDataLayout{BytesPerRow: 256, RowsPerImage: 4}},
			webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1})
		cb := dev.Finish(enc)
		dev.ReleaseCommandEncoder(enc)
		dev.Submit(cb)
		dev.ReleaseCommandBuffer(cb)

		extraEnc := dev.CreateCommandEncoder()
		extraCB := dev.Finish(extraEnc)
		dev.ReleaseCommandEncoder(extraEnc)

		mapErrCh := make(chan error, 1)
		writeDone := make(chan struct{})
		submitDone := make(chan struct{})

		go func() {
			dev.MapRead(buf, 0, 4, func(_ []byte, err error) { mapErrCh <- err })
		}()
		go func() {
			dev.WriteBuffer(buf, 0, []byte{1, 2, 3, 4})
			close(writeDone)
		}()
		go func() {
			dev.Submit(extraCB)
			close(submitDone)
		}()

		// Give all three waiters time to enter waitForSeq and release d.mu.
		time.Sleep(30 * time.Millisecond)
		var waitersUnlocked bool
		dev.mu.Lock()
		waitersUnlocked = !dev.timeline.completerFaulted.Load() && dev.submitRing.inFlight.count == 1
		dev.mu.Unlock()
		if !waitersUnlocked {
			t.Fatal("expected waiters blocked with inFlight=1 and no fault yet")
		}
		select {
		case err := <-mapErrCh:
			t.Fatalf("MapRead exited before completer fault: %v", err)
		case <-writeDone:
			t.Fatal("WriteBuffer exited before completer fault")
		case <-submitDone:
			t.Fatal("full-slot Submit exited before completer fault")
		default:
		}

		// Trigger real runCompleter() fault path via fake vkWaitSemaphores OOM.
		fake.setFailWaitSem(vkErrorOutOfDeviceMemory)

		select {
		case err := <-mapErrCh:
			if err == nil {
				t.Fatal("expected MapRead error after completer fault")
			}
		case <-time.After(2 * time.Second):
			t.Fatal("MapRead waiter hung after completer fault")
		}
		select {
		case <-writeDone:
		case <-time.After(2 * time.Second):
			t.Fatal("WriteBuffer waiter hung after completer fault")
		}
		select {
		case <-submitDone:
		case <-time.After(2 * time.Second):
			t.Fatal("full-slot Submit waiter hung after completer fault")
		}
		if !dev.timeline.completerFaulted.Load() || dev.Fault() == nil {
			t.Fatalf("expected completerFaulted=true and non-nil Fault: faulted=%v fault=%v",
				dev.timeline.completerFaulted.Load(), dev.Fault())
		}
		dev.ReleaseCommandBuffer(extraCB)
		dev.ReleaseTexture(rt)
		dev.ReleaseBuffer(buf)
	})

	t.Run("completer_wait_and_counter_error_branches", func(t *testing.T) {
		t.Run("wait_semaphores_device_lost", func(t *testing.T) {
			fake := newDefaultFakeVulkan()
			fake.semManual = true
			fake.setFailWaitSem(vkErrorDeviceLost)
			dev := openFakeDevice(t, fake, 2)
			cb := submitEmptyCmd(t, dev)
			dev.ReleaseCommandBuffer(cb)
			waitCondition(t, "DeviceLost from waitSemaphores", dev.DeviceLost)
			if dev.CompletedSeq() != 0 || fake.signalSemCallCount() != 1 {
				t.Fatalf("waitSem DEVICE_LOST mismatch: completed=%d signalCalls=%d",
					dev.CompletedSeq(), fake.signalSemCallCount())
			}
			dev.Close()
		})

		for _, tc := range []struct {
			name         string
			code         int32
			wantLost     bool
			wantCFaulted bool
		}{
			{"get_counter_device_lost", vkErrorDeviceLost, true, false},
			{"get_counter_oom_host", vkErrorOutOfHostMemory, false, true},
			{"get_counter_oom_device", vkErrorOutOfDeviceMemory, false, true},
		} {
			t.Run(tc.name, func(t *testing.T) {
				fake := newDefaultFakeVulkan()
				fake.semManual = true
				fake.setFailGetSemVal(tc.code)
				dev := openFakeDevice(t, fake, 2)
				cb := submitEmptyCmd(t, dev)
				dev.ReleaseCommandBuffer(cb)
				fake.advanceSemaphore(dev.timeline.timelineSem, 1)
				waitCondition(t, tc.name, func() bool {
					return dev.DeviceLost() == tc.wantLost && dev.timeline.completerFaulted.Load() == tc.wantCFaulted && dev.Fault() != nil
				})
				if dev.CompletedSeq() != 0 {
					t.Fatalf("%s unexpectedly advanced completedSeq to %d", tc.name, dev.CompletedSeq())
				}
				dev.Close()
			})
		}
	})

	t.Run("p1_2_unresolved_inflight_clearing_and_lost_ordering", func(t *testing.T) {
		t.Run("reap_early_exit_clears_unresolved_and_drains_quarantine", func(t *testing.T) {
			fake := newDefaultFakeVulkan()
			fake.semManual = true
			dev := openFakeDevice(t, fake, 2)
			defer dev.Close()
			dev.mu.Lock()
			dev.submitRing.unresolvedInFlight = true
			qBuf := &bufferRes{vkBuf: 7777, refs: 1}
			dev.releaseRefLocked(qBuf)
			before := fake.destroyBufferCalls
			dev.reapCompletedLocked()
			stillUnresolved := dev.submitRing.unresolvedInFlight
			dev.mu.Unlock()
			if stillUnresolved || fake.destroyBufferCalls != before+1 || qBuf.vkBuf != 0 {
				t.Fatalf("reap early exit did not clear/drain: unresolved=%v destroyBuf=%d->%d",
					stillUnresolved, before, fake.destroyBufferCalls)
			}
		})

		t.Run("waitidle_early_exit_clears_unresolved_and_drains_quarantine", func(t *testing.T) {
			fake := newDefaultFakeVulkan()
			fake.semManual = true
			fake.setFailWaitIdle(vkErrorOutOfDeviceMemory)
			dev := openFakeDevice(t, fake, 2)
			defer dev.Close()
			dev.mu.Lock()
			dev.submitRing.unresolvedInFlight = true
			qBuf := &bufferRes{vkBuf: 7778, refs: 1}
			dev.releaseRefLocked(qBuf)
			before := fake.destroyBufferCalls
			dev.mu.Unlock()
			dev.WaitIdle()
			if dev.submitRing.unresolvedInFlight || fake.destroyBufferCalls != before+1 || qBuf.vkBuf != 0 {
				t.Fatalf("waitIdle early exit did not clear/drain: unresolved=%v destroyBuf=%d->%d",
					dev.submitRing.unresolvedInFlight, before, fake.destroyBufferCalls)
			}
		})

		t.Run("waitidle_oom_with_concurrent_device_lost_skips_unresolved", func(t *testing.T) {
			fake := newDefaultFakeVulkan()
			fake.semManual = true
			dev := openFakeDevice(t, fake, 2)
			cb := submitEmptyCmd(t, dev)
			dev.ReleaseCommandBuffer(cb)
			fake.setFailWaitIdle(vkErrorOutOfDeviceMemory)
			fake.setGetSemValHook(func(uint64) (uint64, int32, bool) {
				dev.latchDeviceLost(errors.New("concurrent loss during poll"))
				return 0, vkErrorUnknown, true
			})
			dev.mu.Lock()
			now := time.Unix(0, 0)
			dev.timeline.nowHook = func() time.Time { return now }
			dev.timeline.sleepHook = func(d time.Duration) { now = now.Add(d) }
			dev.mu.Unlock()
			dev.WaitIdle()
			if !dev.DeviceLost() || dev.submitRing.unresolvedInFlight {
				t.Fatalf("WaitIdle mis-marked unresolvedInFlight after concurrent loss: lost=%v unresolved=%v",
					dev.DeviceLost(), dev.submitRing.unresolvedInFlight)
			}
			dev.Close()
		})

		t.Run("waitidle_poll_unknown_but_completer_finished_skips_unresolved", func(t *testing.T) {
			fake := newDefaultFakeVulkan()
			fake.semManual = true
			dev := openFakeDevice(t, fake, 2)
			defer dev.Close()
			cb := submitEmptyCmd(t, dev)
			dev.ReleaseCommandBuffer(cb)
			fake.setFailWaitIdle(vkErrorOutOfDeviceMemory)
			fake.setGetSemValHook(func(uint64) (uint64, int32, bool) {
				// Simulate completer finishing seq 1 concurrently while WaitIdle poll returns unknown.
				dev.advanceCompletedSeqIfHealthy(1)
				return 0, vkErrorUnknown, true
			})
			dev.mu.Lock()
			now := time.Unix(0, 0)
			dev.timeline.nowHook = func() time.Time { return now }
			dev.timeline.sleepHook = func(d time.Duration) { now = now.Add(d) }
			dev.mu.Unlock()
			dev.WaitIdle()
			if dev.submitRing.unresolvedInFlight || dev.submitRing.inFlight.count != 0 || dev.CompletedSeq() != 1 {
				t.Fatalf("WaitIdle mis-marked unresolved when completer finished concurrently: unresolved=%v inFlight=%d completed=%d",
					dev.submitRing.unresolvedInFlight, dev.submitRing.inFlight.count, dev.CompletedSeq())
			}
		})

		t.Run("wait_for_completer_exit_waitidle_success_clears_unresolved", func(t *testing.T) {
			fake := newDefaultFakeVulkan()
			fake.semManual = true
			fake.setFailSignalSem(vkErrorOutOfHostMemory)
			enteredWait := make(chan struct{}, 1)
			fake.setWaitSemHook(func(_, _ uint64) (int32, bool) {
				select {
				case enteredWait <- struct{}{}:
				default:
				}
				return 0, false
			})
			dev := openFakeDevice(t, fake, 2)
			fake.setWaitIdleHook(func() (int32, bool) {
				fake.advanceSemaphore(dev.timeline.timelineSem, 1)
				return vkSuccess, true
			})
			cb := submitEmptyCmd(t, dev)
			dev.ReleaseCommandBuffer(cb)
			<-enteredWait

			dev.mu.Lock()
			dev.submitRing.unresolvedInFlight = true
			dev.closeState.Store(uint32(deviceClosingDraining))
			dev.mu.Unlock()
			dev.signalStopOnce()
			if dev.timeline.stopSignalRes != vkErrorOutOfHostMemory {
				t.Fatalf("stopSignalRes = %d, want %d", dev.timeline.stopSignalRes, vkErrorOutOfHostMemory)
			}

			// Assert directly BEFORE Close()/finishCloseLocked() masks state.
			orphaned := dev.waitForCompleterExit(dev.timeline.completerDone)
			if orphaned || dev.submitRing.unresolvedInFlight || dev.CompletedSeq() != 1 {
				t.Fatalf("waitForCompleterExit did not clear unresolved before Close: orphaned=%v unresolved=%v completed=%d",
					orphaned, dev.submitRing.unresolvedInFlight, dev.CompletedSeq())
			}
			dev.mu.Lock()
			dev.reapCompletedLocked()
			dev.closeState.Store(uint32(deviceClosingAwaitingReads))
			dev.finishCloseLocked()
			dev.mu.Unlock()
		})
	})

	t.Run("map_read_non_coherent_invalidates_only_after_wait", func(t *testing.T) {
		fake := newDefaultFakeVulkan()
		fake.semManual = true
		fake.memTypeFlags = vkMemoryPropertyDeviceLocalBit | vkMemoryPropertyHostVisibleBit
		fake.nonCoherentAtom = 64
		t.Cleanup(fake.freeAllMapped)
		dev := openFakeDevice(t, fake, 2)
		defer dev.Close()

		buf := dev.CreateBuffer(webgpu.BufferDescriptor{
			Usage: webgpu.BufferUsageCopyDestination | webgpu.BufferUsageMapRead,
			Size:  4 * 256,
		})
		rt := dev.CreateTexture(webgpu.TextureDescriptor{
			Usage:  webgpu.TextureUsageRenderAttachment | webgpu.TextureUsageCopySource,
			Size:   webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1},
			Format: webgpu.TextureFormatRGBA8Unorm,
		})
		enc := dev.CreateCommandEncoder()
		dev.CopyTextureToBuffer(enc,
			webgpu.TextureCopy{Texture: rt},
			webgpu.BufferCopy{Buffer: buf, Layout: webgpu.TextureDataLayout{BytesPerRow: 256, RowsPerImage: 4}},
			webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1})
		cb := dev.Finish(enc)
		dev.ReleaseCommandEncoder(enc)
		dev.Submit(cb)
		dev.ReleaseCommandBuffer(cb)

		done := make(chan error, 1)
		go func() {
			dev.MapRead(buf, 0, 4, func(_ []byte, err error) { done <- err })
		}()
		time.Sleep(25 * time.Millisecond)
		dev.mu.Lock()
		invBefore := fake.invalidateCalls
		dev.mu.Unlock()
		if invBefore != 0 {
			t.Fatalf("MapRead called invalidateRange before completion: %d", invBefore)
		}
		fake.advanceSemaphore(dev.timeline.timelineSem, 1)
		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("MapRead failed after completion: %v", err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("MapRead timed out after completion")
		}
		if fake.invalidateCalls != 1 {
			t.Fatalf("invalidateCalls after completion = %d, want 1", fake.invalidateCalls)
		}
		dev.ReleaseTexture(rt)
		dev.ReleaseBuffer(buf)
	})
}

func TestMultiSlotFullLoopBindGroupBufferTaggingAndNoFalseWakeup(t *testing.T) {
	t.Run("submit_does_not_signal_wakeup_and_empty_submit0_noop", func(t *testing.T) {
		fake := newDefaultFakeVulkan()
		fake.semManual = true
		dev := openFakeDevice(t, fake, 1)
		defer dev.Close()

		dev.Submit(0)
		if dev.LastSubmittedSeq() != 0 {
			t.Fatalf("empty Submit(0) advanced seq to %d", dev.LastSubmittedSeq())
		}
		cb := submitEmptyCmd(t, dev)
		dev.ReleaseCommandBuffer(cb)
		select {
		case <-dev.Wakeup():
			t.Fatal("Submit prematurely signaled Wakeup before CompletedSeq advanced")
		case <-time.After(20 * time.Millisecond):
		}
		fake.advanceSemaphore(dev.timeline.timelineSem, 1)
		select {
		case <-dev.Wakeup():
		case <-time.After(2 * time.Second):
			t.Fatal("Wakeup not signaled after CompletedSeq advanced")
		}
	})

	t.Run("k1_k3_k4_full_slot_waits_and_reaps", func(t *testing.T) {
		for _, k := range []int{1, 3, 4} {
			fake := newDefaultFakeVulkan()
			fake.semManual = true
			dev := openFakeDevice(t, fake, k)
			for range k {
				cb := submitEmptyCmd(t, dev)
				dev.ReleaseCommandBuffer(cb)
			}
			// Prepare one more command buffer that must wait on full ring.
			enc := dev.CreateCommandEncoder()
			extra := dev.Finish(enc)
			dev.ReleaseCommandEncoder(enc)
			submitted := make(chan struct{})
			go func() {
				dev.Submit(extra)
				close(submitted)
			}()
			select {
			case <-submitted:
				t.Fatalf("K=%d Submit did not wait when ring full", k)
			case <-time.After(20 * time.Millisecond):
			}
			fake.advanceSemaphore(dev.timeline.timelineSem, 1)
			select {
			case <-submitted:
			case <-time.After(2 * time.Second):
				t.Fatalf("K=%d Submit stayed blocked after oldest slot completed", k)
			}
			dev.ReleaseCommandBuffer(extra)
			fake.advanceSemaphore(dev.timeline.timelineSem, uint64(k+1))
			waitCondition(t, "all slots completed", func() bool { return dev.CompletedSeq() == uint64(k+1) })
			dev.Close()
		}
	})

	t.Run("write_buffer_zero_length_returns_before_wait", func(t *testing.T) {
		fake := newDefaultFakeVulkan()
		fake.semManual = true
		dev := openFakeDevice(t, fake, 2)
		defer dev.Close()

		buf := dev.CreateBuffer(webgpu.BufferDescriptor{
			Usage: webgpu.BufferUsageCopyDestination | webgpu.BufferUsageMapRead,
			Size:  4 * 256,
		})
		rt := dev.CreateTexture(webgpu.TextureDescriptor{
			Usage:  webgpu.TextureUsageRenderAttachment | webgpu.TextureUsageCopySource,
			Size:   webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1},
			Format: webgpu.TextureFormatRGBA8Unorm,
		})
		enc := dev.CreateCommandEncoder()
		dev.CopyTextureToBuffer(enc,
			webgpu.TextureCopy{Texture: rt},
			webgpu.BufferCopy{Buffer: buf, Layout: webgpu.TextureDataLayout{BytesPerRow: 256, RowsPerImage: 4}},
			webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1})
		cb := dev.Finish(enc)
		dev.ReleaseCommandEncoder(enc)
		dev.Submit(cb)
		dev.ReleaseCommandBuffer(cb)

		// Must return immediately without waiting on in-flight submission.
		done := make(chan struct{})
		go func() {
			dev.WriteBuffer(buf, 0, nil)
			dev.WriteBuffer(buf, 0, []byte{})
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Fatal("zero-length WriteBuffer blocked on in-flight buffer")
		}
		if dev.Fault() != nil {
			t.Fatalf("unexpected fault on valid zero-length WriteBuffer: %v", dev.Fault())
		}
		// Validation must still reject invalid zero-length writes before early return.
		dev.WriteBuffer(buf, 4*256+1, nil)
		if dev.Fault() == nil {
			t.Fatal("expected validation fault for out-of-range zero-length WriteBuffer")
		}
		dev.ReleaseTexture(rt)
		dev.ReleaseBuffer(buf)
	})

	t.Run("indirect_bind_group_buffer_last_submit_seq_wait", func(t *testing.T) {
		fake := newDefaultFakeVulkan()
		fake.semManual = true
		dev := openFakeDevice(t, fake, 2)
		defer dev.Close()

		const code = "test-indirect-bg-seq"
		registerTestShader(t, code, testStorageShaderSpec())
		bgl := dev.CreateBindGroupLayout(webgpu.BindGroupLayoutDescriptor{
			EntryCount: 1,
			Entries: [4]webgpu.BindGroupLayoutEntry{
				{Binding: 0, Visibility: webgpu.ShaderStageFragment, Buffer: webgpu.BufferBindingReadOnlyStorage},
			},
		})
		ssbo := dev.CreateBuffer(webgpu.BufferDescriptor{
			Usage: webgpu.BufferUsageStorage | webgpu.BufferUsageCopyDestination,
			Size:  16,
		})
		bg := dev.CreateBindGroup(webgpu.BindGroupDescriptor{
			Layout: bgl, EntryCount: 1,
			Entries: [4]webgpu.BindGroupEntry{{Binding: 0, Buffer: ssbo, Offset: 0, Size: 16}},
		})
		rt := dev.CreateTexture(webgpu.TextureDescriptor{
			Usage:  webgpu.TextureUsageRenderAttachment,
			Size:   webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1},
			Format: webgpu.TextureFormatRGBA8Unorm,
		})
		view := dev.CreateTextureView(rt)
		enc := dev.CreateCommandEncoder()
		rp := dev.BeginRenderPass(enc, webgpu.RenderPassDescriptor{
			ColorAttachment: webgpu.RenderPassColorAttachment{View: view, LoadOperation: webgpu.LoadOperationClear, StoreOperation: webgpu.StoreOperationStore},
		})
		dev.SetBindGroup(rp, 0, bg)
		dev.EndRenderPass(rp)
		cb := dev.Finish(enc)
		dev.ReleaseCommandEncoder(enc)
		dev.Submit(cb)
		dev.ReleaseCommandBuffer(cb)

		if got := dev.handles[uint64(ssbo)].(*bufferRes).lastSubmitSeq; got != 1 {
			t.Fatalf("indirect bindGroup buffer lastSubmitSeq = %d, want 1", got)
		}
		writeDone := make(chan struct{})
		go func() {
			dev.WriteBuffer(ssbo, 0, []byte{1, 2, 3, 4})
			close(writeDone)
		}()
		select {
		case <-writeDone:
			t.Fatal("WriteBuffer did not wait for indirect bindGroup submission")
		case <-time.After(20 * time.Millisecond):
		}
		fake.advanceSemaphore(dev.timeline.timelineSem, 1)
		select {
		case <-writeDone:
		case <-time.After(2 * time.Second):
			t.Fatal("WriteBuffer stayed blocked after completion")
		}
		dev.ReleaseTextureView(view)
		dev.ReleaseTexture(rt)
		dev.ReleaseBindGroup(bg)
		dev.ReleaseBuffer(ssbo)
		dev.ReleaseBindGroupLayout(bgl)
	})
}

func TestDeferredReleasesAndMemAllocReclaim(t *testing.T) {
	t.Run("out_of_order_deferred_releases_no_head_of_line_blocking", func(t *testing.T) {
		fake := newDefaultFakeVulkan()
		fake.semManual = true
		dev := openFakeDevice(t, fake, 2)
		defer dev.Close()

		var ran []int
		dev.mu.Lock()
		dev.deferReleaseLocked(2, func() { ran = append(ran, 2) })
		dev.deferReleaseLocked(1, func() { ran = append(ran, 1) })
		if dev.submitRing.deferredMinSeq != 1 {
			dev.mu.Unlock()
			t.Fatalf("deferredMinSeq = %d, want 1", dev.submitRing.deferredMinSeq)
		}
		dev.timeline.completedSeq.Store(1)
		dev.reapCompletedLocked()
		minAfter := dev.submitRing.deferredMinSeq
		rem := len(dev.submitRing.deferredReleases)
		// Calling again at completed=1 must take the O(1) early-exit path.
		dev.reapCompletedLocked()
		dev.mu.Unlock()

		if len(ran) != 1 || ran[0] != 1 || rem != 1 || minAfter != 2 {
			t.Fatalf("out-of-order deferred reap mismatch: ran=%v rem=%d minAfter=%d", ran, rem, minAfter)
		}
		// Close drains remaining deferred release.
		dev.Close()
		if len(ran) != 2 || ran[1] != 2 {
			t.Fatalf("Close did not drain remaining deferred release: ran=%v", ran)
		}
	})

	t.Run("deferred_releases_stack_cap_8_and_overflow_9", func(t *testing.T) {
		for _, count := range []int{8, 9} {
			fake := newDefaultFakeVulkan()
			fake.semManual = true
			dev := openFakeDevice(t, fake, 2)
			var ran []int
			dev.mu.Lock()
			for i := range count {
				idx := i + 1
				dev.deferReleaseLocked(1, func() { ran = append(ran, idx) })
			}
			dev.timeline.completedSeq.Store(1)
			dev.reapCompletedLocked()
			rem := len(dev.submitRing.deferredReleases)
			dev.mu.Unlock()
			if len(ran) != count || rem != 0 {
				t.Fatalf("count=%d: ran=%d rem=%d, want %d and 0", count, len(ran), rem, count)
			}
			for i := range count {
				if ran[i] != i+1 {
					t.Fatalf("count=%d: ran[%d]=%d, want %d", count, i, ran[i], i+1)
				}
			}
			dev.Close()
		}
	})

	t.Run("mem_alloc_on_reclaim_retries_oom_after_reaping", func(t *testing.T) {
		fake := newDefaultFakeVulkan()
		fake.semManual = true
		fake.heapSize = 64 << 10 // 8 KiB DeviceLocal slab
		dev := openFakeDevice(t, fake, 2)
		defer dev.Close()

		// Fill [0..4096) persistently, then [4096..6144) in-flight so [6144..8192)
		// leaves only 2048 B free until oldBuf retires and coalesces to 4096 B.
		fake.bufReqSize = 4096
		fillBuf := dev.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageVertex, Size: 4096})
		fake.bufReqSize = 2048
		oldBuf := dev.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageVertex, Size: 2048})
		if fillBuf == 0 || oldBuf == 0 {
			t.Fatalf("setup buffers failed: %v", dev.Fault())
		}
		oldBufRes := dev.handles[uint64(oldBuf)].(*bufferRes)
		enc := dev.CreateCommandEncoder()
		dev.mu.Lock()
		dev.handles[uint64(enc)].(*encoderRes).addRefLocked(dev, oldBufRes)
		dev.mu.Unlock()
		cb := dev.Finish(enc)
		dev.ReleaseCommandEncoder(enc)
		dev.Submit(cb)
		dev.ReleaseCommandBuffer(cb)
		dev.ReleaseBuffer(oldBuf)

		var reclaimCalled atomic.Bool
		origReclaim := dev.memAlloc.onReclaim
		dev.memAlloc.onReclaim = func() {
			reclaimCalled.Store(true)
			fake.advanceSemaphore(dev.timeline.timelineSem, 1)
			waitCondition(t, "completedSeq=1 inside onReclaim", func() bool { return dev.CompletedSeq() == 1 })
			origReclaim()
		}

		// Force slab allocation OOM so CreateBuffer MUST invoke onReclaim(),
		// retire oldBuf, coalesce [4096..8192), and carve reqBuf successfully.
		fake.bufReqSize = 4096
		fake.failAllocMem = vkErrorOutOfDeviceMemory
		reqBuf := dev.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageVertex, Size: 4096})
		if !reclaimCalled.Load() || reqBuf == 0 {
			t.Fatalf("onReclaim retry mismatch: called=%v reqBuf=%d fault=%v", reclaimCalled.Load(), reqBuf, dev.Fault())
		}
		dev.ReleaseBuffer(reqBuf)
		dev.ReleaseBuffer(fillBuf)
	})
}

func TestLavapipeMultiSlotCrossFrameExecLayout(t *testing.T) {
	dev := openValidatedLavapipe(t)
	if dev.MaxInFlight() != 3 {
		t.Fatalf("openValidatedLavapipe MaxInFlight = %d, want 3", dev.MaxInFlight())
	}

	tex := dev.CreateTexture(webgpu.TextureDescriptor{
		Usage:  webgpu.TextureUsageCopyDestination | webgpu.TextureUsageCopySource | webgpu.TextureUsageTextureBinding,
		Size:   webgpu.Extent3D{Width: 8, Height: 4, DepthOrArrayLayers: 1},
		Format: webgpu.TextureFormatRGBA8Unorm,
	})
	defer dev.ReleaseTexture(tex)
	texRes := dev.handles[uint64(tex)].(*imageRes)

	red := bytes.Repeat([]byte{255, 0, 0, 255}, 8*4)
	dev.WriteTexture(webgpu.TextureCopy{Texture: tex}, red,
		webgpu.TextureDataLayout{BytesPerRow: 32, RowsPerImage: 4},
		webgpu.Extent3D{Width: 8, Height: 4, DepthOrArrayLayers: 1})
	dev.Submit(0)
	if texRes.execLayout != texRes.steadyLayout {
		t.Fatalf("frame 1 submit did not advance execLayout: %d != %d", texRes.execLayout, texRes.steadyLayout)
	}
	// Immediately update half the texture in frame 2 without waiting for frame 1.
	blueHalf := bytes.Repeat([]byte{0, 0, 255, 255}, 4*4)
	dev.WriteTexture(webgpu.TextureCopy{Texture: tex, Origin: webgpu.Origin3D{X: 4, Y: 0}}, blueHalf,
		webgpu.TextureDataLayout{BytesPerRow: 16, RowsPerImage: 4},
		webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1})
	dev.Submit(0)

	px := readbackTexPixel0(t, dev, tex, 8)
	if !bytes.Equal(px[0:4], []byte{255, 0, 0, 255}) || !bytes.Equal(px[16:20], []byte{0, 0, 255, 255}) {
		t.Fatalf("cross-frame execLayout corrupted pixels: (0,0)=%v (4,0)=%v", px[0:4], px[16:20])
	}
	if dev.CompletedSeq() != dev.LastSubmittedSeq() {
		t.Fatalf("completed=%d != submitted=%d", dev.CompletedSeq(), dev.LastSubmittedSeq())
	}
}

func TestLavapipeDeviceLostCloseZeroValidationErrors(t *testing.T) {
	dev := openValidatedLavapipe(t)
	tex := dev.CreateTexture(webgpu.TextureDescriptor{
		Usage:  webgpu.TextureUsageCopyDestination | webgpu.TextureUsageTextureBinding,
		Size:   webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1},
		Format: webgpu.TextureFormatRGBA8Unorm,
	})
	dev.WriteTexture(webgpu.TextureCopy{Texture: tex}, bytes.Repeat([]byte{9}, 64),
		webgpu.TextureDataLayout{BytesPerRow: 16, RowsPerImage: 4},
		webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1})
	dev.Submit(0)
	waitCondition(t, "lavapipe submit completed before simulated loss", func() bool {
		return dev.CompletedSeq() == dev.LastSubmittedSeq()
	})
	dev.ReleaseTexture(tex)
	dev.recordDeviceLost(errors.New("simulated native device loss"))
	if !dev.DeviceLost() || dev.Fault() == nil {
		t.Fatalf("expected DeviceLost and Fault set: lost=%v fault=%v", dev.DeviceLost(), dev.Fault())
	}
	dev.Close()
	if dev.closeState.Load() != uint32(deviceClosed) {
		t.Fatalf("expected deviceClosed after lost Close, got %d", dev.closeState.Load())
	}
}
