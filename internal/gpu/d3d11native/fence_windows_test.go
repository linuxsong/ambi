//go:build windows && (amd64 || arm64)

package d3d11native

import (
	"bytes"
	"encoding/binary"
	"errors"
	"flag"
	"fmt"
	"math"
	"os"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unsafe"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
	"golang.org/x/sys/windows"
)

var (
	soakDurationFlag = flag.Duration("d3d11.soak", 0, "optional duration for TestD3D11Soak long run (e.g. 30m)")

	kernel32TestDLL           = windows.NewLazySystemDLL("kernel32.dll")
	procGetProcessHandleCount = kernel32TestDLL.NewProc("GetProcessHandleCount")
)

func getProcessHandleCount(tb testing.TB) uint32 {
	tb.Helper()
	var count uint32
	r1, _, err := procGetProcessHandleCount.Call(uintptr(windows.CurrentProcess()), uintptr(unsafe.Pointer(&count)))
	if r1 == 0 {
		tb.Fatalf("GetProcessHandleCount failed: %v", err)
	}
	return count
}

func openTestDeviceOpts(t *testing.T, opts OpenOptions, hooks *testRuntimeHooks) (*Device, *OpenReport) {
	t.Helper()
	opts.SuppressDiagnosticPrint = true
	dev, rep, err := openWithOptionsHooks(opts, hooks)
	if err != nil {
		if errors.Is(err, webgpu.ErrNoAdapter) || errors.Is(err, ErrUnsupported) {
			if os.Getenv("AMBI_REQUIRE_GPU") == "1" || os.Getenv("AMBI_GUI_TESTS") == "1" {
				t.Fatalf("D3D11 required but OpenWithOptions failed: %v", err)
			}
			t.Skipf("D3D11 unavailable: %v", err)
		}
		t.Fatalf("openWithOptionsHooks failed: %v", err)
	}
	t.Cleanup(func() { dev.Close() })
	return dev, rep
}

func submitEmptyCmd(dev *Device) webgpu.CommandBuffer {
	enc := dev.CreateCommandEncoder()
	cmd := dev.Finish(enc)
	dev.Submit(cmd)
	return cmd
}

func TestD3D11MaxInFlightEpochAndNilReceiver(t *testing.T) {
	var nilDev *Device
	if nilDev.Epoch() != 0 || nilDev.MaxInFlight() != 0 || nilDev.LastSubmittedSeq() != 0 ||
		nilDev.CompletedSeq() != 0 || nilDev.Wakeup() != nil || !nilDev.Closed() ||
		nilDev.Fault() != nil || nilDev.DeviceLost() || nilDev.DestroyForTest() != nil {
		t.Fatal("nil *Device returned unexpected zero/closed contract value")
	}
	nilDev.Close()
	nilDev.WaitIdle()
	nilDev.LoseDevice()
	nilDev.signalStopOnce()
	nilDev.broadcastWaiters()
	nilDev.signalWakeup()
	nilDev.waitForSeq(1)
	nilDev.recordFault(errors.New("ignored"))
	nilDev.latchWaiterFault(nil)
	nilDev.recordDeviceLost(nil, 0)

	cases := []struct {
		in   int
		want int
	}{
		{-1, 1}, {0, 1}, {1, 1}, {2, 2}, {3, 3}, {4, 4}, {99, 4},
	}
	var prevEpoch uint64
	for _, tc := range cases {
		t.Run(fmt.Sprintf("MaxInFlight=%d", tc.in), func(t *testing.T) {
			dev, rep := openTestDeviceOpts(t, OpenOptions{MaxInFlight: tc.in}, nil)
			if dev.MaxInFlight() != tc.want || rep.MaxInFlight != tc.want {
				t.Fatalf("MaxInFlight()=%d rep=%d, want %d", dev.MaxInFlight(), rep.MaxInFlight, tc.want)
			}
			var tracker webgpu.SubmissionTracker = dev
			var epochProv webgpu.DeviceEpochProvider = dev
			if tracker.MaxInFlight() != tc.want || tracker.Wakeup() == nil {
				t.Fatalf("SubmissionTracker contract mismatch: max=%d wakeup=%v", tracker.MaxInFlight(), tracker.Wakeup())
			}
			ep := epochProv.Epoch()
			if ep == 0 || ep <= prevEpoch {
				t.Fatalf("Epoch() = %d, want > %d", ep, prevEpoch)
			}
			prevEpoch = ep
			if dev.Closed() {
				t.Fatal("fresh device reported Closed()==true")
			}
			dev.Close()
			if !dev.Closed() {
				t.Fatal("closed device reported Closed()==false")
			}
			dev.Close() // idempotent
		})
	}
}

func TestD3D11RegisterDeviceRemovedEventAndRollback(t *testing.T) {
	// Warm up one open/close cycle so lazy DLLs and driver pools settle before handle comparison.
	warm, _ := openTestDeviceOpts(t, OpenOptions{MaxInFlight: 3}, nil)
	warm.Close()

	baseHandles := getProcessHandleCount(t)
	var regCalled atomic.Bool
	var failSamples [10]uint32
	for i := range failSamples {
		_, _, err := openWithOptionsHooks(OpenOptions{SuppressDiagnosticPrint: true, MaxInFlight: 3}, &testRuntimeHooks{
			registerDeviceRemoved: func(_ uintptr, ev windows.Handle, _ *uint32) uint32 {
				regCalled.Store(true)
				if ev == 0 {
					t.Error("expected non-zero removedEvent handle passed to RegisterDeviceRemovedEvent")
				}
				return hrOutOfMemory
			},
		})
		if err == nil || !regCalled.Load() {
			t.Fatalf("expected RegisterDeviceRemovedEvent failure rollback, err=%v called=%v", err, regCalled.Load())
		}
		failSamples[i] = getProcessHandleCount(t)
	}
	t.Logf("handles: base=%d failSamples=%v", baseHandles, failSamples)

	var gotCookie uint32
	dev, _ := openTestDeviceOpts(t, OpenOptions{MaxInFlight: 3}, &testRuntimeHooks{
		registerDeviceRemoved: func(dev4 uintptr, ev windows.Handle, cookie *uint32) uint32 {
			hr := dev4RegisterDeviceRemovedEvent(dev4, ev, cookie)
			gotCookie = *cookie
			return hr
		},
	})
	if !dev.removedRegistered || dev.removedCookie != gotCookie || dev.d3dDev4 == 0 {
		t.Fatalf("unexpected device-removed state: registered=%v cookie=%d got=%d dev4=%#x",
			dev.removedRegistered, dev.removedCookie, gotCookie, dev.d3dDev4)
	}
	dev.Close()
	if dev.removedRegistered || dev.d3dDev4 != 0 || dev.waiter.fenceEvent != 0 ||
		dev.waiter.submitEvent != 0 || dev.waiter.stopEvent != 0 || dev.waiter.removedEvent != 0 {
		t.Fatal("Close did not clear removedRegistered/COM/event handles")
	}
	afterOK := getProcessHandleCount(t)
	var samples [20]uint32
	for i := range samples {
		d, _ := openTestDeviceOpts(t, OpenOptions{MaxInFlight: 3}, nil)
		d.Close()
		samples[i] = getProcessHandleCount(t)
	}
	time.Sleep(100 * time.Millisecond)
	settled := getProcessHandleCount(t)
	t.Logf("handles: base=%d afterOK=%d samples=%v settled=%d", baseHandles, afterOK, samples, settled)
	// A real per-device leak would grow linearly across 10 rollback + 20 open/close cycles.
	if failSamples[len(failSamples)-1] > failSamples[0]+2 {
		t.Fatalf("RegisterDeviceRemovedEvent rollback leaked handles monotonically: %v", failSamples)
	}
	if samples[len(samples)-1] > samples[0]+4 && settled > samples[0]+4 {
		t.Fatalf("open/close leaked handles monotonically: base=%d afterOK=%d samples=%v settled=%d",
			baseHandles, afterOK, samples, settled)
	}
}

func TestD3D11RemovedEventIdleAndInFlight(t *testing.T) {
	t.Run("idle_removed_reason_zero_still_loses_device", func(t *testing.T) {
		var once atomic.Bool
		dev, _ := openTestDeviceOpts(t, OpenOptions{MaxInFlight: 2}, &testRuntimeHooks{
			waitForMultiple: func(handles []windows.Handle, _ uint32) (uint32, error) {
				if once.CompareAndSwap(false, true) {
					return waitObject0 + 1, nil // removedEvent in idle state
				}
				return waitObject0, nil
			},
			getRemovedReason: func(_ uintptr) uint32 { return 0 },
		})
		dev.waiter.waiterWG.Wait()
		if !dev.DeviceLost() || dev.removedReason.Load() != 0 {
			t.Fatalf("expected DeviceLost with reason 0, lost=%v reason=%#x", dev.DeviceLost(), dev.removedReason.Load())
		}
		if st, ok := webgpu.StageOf(dev.Fault()); !ok || st != webgpu.StageDeviceLost {
			t.Fatalf("Fault stage = (%v, %v), want StageDeviceLost (err=%v)", st, ok, dev.Fault())
		}
	})

	t.Run("inflight_removed_preserves_nonzero_reason", func(t *testing.T) {
		var inFlightFired atomic.Bool
		dev, _ := openTestDeviceOpts(t, OpenOptions{MaxInFlight: 2}, &testRuntimeHooks{
			waitForMultiple: func(handles []windows.Handle, timeoutMS uint32) (uint32, error) {
				if len(handles) == 3 && !inFlightFired.Load() {
					// Distinguish inFlight [stop, removed, fence] from idle [stop, removed, submit] via real wait timeout=0 check or call sequence.
					res, err := windows.WaitForMultipleObjects(handles, false, timeoutMS)
					if err != nil || res == waitObject0+2 {
						return res, err
					}
					return res, err
				}
				return windows.WaitForMultipleObjects(handles, false, timeoutMS)
			},
			getRemovedReason: func(_ uintptr) uint32 { return dxgiErrorDeviceHung },
		})
		// Trigger in-flight wait by submitting once, then force removedEvent directly on the manual-reset event.
		dev.mu.Lock()
		ev := dev.waiter.removedEvent
		dev.mu.Unlock()
		inFlightFired.Store(true)
		_ = windows.SetEvent(ev)
		dev.waiter.waiterWG.Wait()
		if !dev.DeviceLost() || dev.removedReason.Load() != dxgiErrorDeviceHung {
			t.Fatalf("expected DeviceLost reason=%#x, got lost=%v reason=%#x",
				dxgiErrorDeviceHung, dev.DeviceLost(), dev.removedReason.Load())
		}
		// Subsequent LoseDevice with reason=0 MUST NOT overwrite non-zero removedReason.
		dev.LoseDevice()
		if dev.removedReason.Load() != dxgiErrorDeviceHung {
			t.Fatalf("LoseDevice overwrote non-zero removedReason: got %#x want %#x",
				dev.removedReason.Load(), dxgiErrorDeviceHung)
		}
	})

	t.Run("inflight_wait_removed_event_direct", func(t *testing.T) {
		var hitInFlight atomic.Bool
		var removedEv windows.Handle
		dev, _ := openTestDeviceOpts(t, OpenOptions{MaxInFlight: 2}, &testRuntimeHooks{
			fenceSetEvent: func(_ uintptr, _ uint64, fenceEv uintptr) uint32 {
				hitInFlight.Store(true)
				if removedEv != 0 {
					_ = windows.SetEvent(removedEv)
				}
				return 0
			},
			waitForMultiple: func(handles []windows.Handle, timeoutMS uint32) (uint32, error) {
				if hitInFlight.Load() {
					return waitObject0 + 1, nil // removedEvent while waiting in-flight
				}
				return windows.WaitForMultipleObjects(handles, false, timeoutMS)
			},
			getRemovedReason: func(_ uintptr) uint32 { return dxgiErrorDeviceReset },
		})
		removedEv = dev.waiter.removedEvent
		cmd := submitEmptyCmd(dev)
		dev.ReleaseCommandBuffer(cmd)
		dev.WaitIdle()
		dev.waiter.waiterWG.Wait()
		if !hitInFlight.Load() || !dev.DeviceLost() || dev.removedReason.Load() != dxgiErrorDeviceReset {
			t.Fatalf("in-flight removedEvent failed: hit=%v lost=%v reason=%#x",
				hitInFlight.Load(), dev.DeviceLost(), dev.removedReason.Load())
		}
	})
}

func TestD3D11FenceSentinelJumpClampAndSpuriousWakeup(t *testing.T) {
	t.Run("uint64_max_does_not_write_completed_seq", func(t *testing.T) {
		dev, _ := openTestDeviceOpts(t, OpenOptions{MaxInFlight: 3}, &testRuntimeHooks{
			fenceCompleted:   func(_ uintptr) uint64 { return math.MaxUint64 },
			getRemovedReason: func(_ uintptr) uint32 { return dxgiErrorDriverIntern },
		})
		cmd := submitEmptyCmd(dev)
		dev.ReleaseCommandBuffer(cmd)
		dev.WaitIdle()
		dev.waiter.waiterWG.Wait()
		if !dev.DeviceLost() || dev.CompletedSeq() != 0 {
			t.Fatalf("UINT64_MAX sentinel: lost=%v completed=%d, want true/0", dev.DeviceLost(), dev.CompletedSeq())
		}
	})

	t.Run("jump_completion_clamps_to_last_submitted", func(t *testing.T) {
		dev, _ := openTestDeviceOpts(t, OpenOptions{MaxInFlight: 4}, &testRuntimeHooks{
			fenceCompleted: func(_ uintptr) uint64 { return 999 },
		})
		cmd1 := submitEmptyCmd(dev)
		cmd2 := submitEmptyCmd(dev)
		dev.ReleaseCommandBuffer(cmd1)
		dev.ReleaseCommandBuffer(cmd2)
		dev.WaitIdle()
		if dev.CompletedSeq() != dev.LastSubmittedSeq() || dev.CompletedSeq() != 2 {
			t.Fatalf("clamp failed: completed=%d lastSubmitted=%d, want 2/2",
				dev.CompletedSeq(), dev.LastSubmittedSeq())
		}
		if dev.Fault() != nil {
			t.Fatalf("unexpected fault: %v", dev.Fault())
		}
	})

	t.Run("spurious_raw_val_less_than_target_latches_waiter_fault_zero_spin", func(t *testing.T) {
		var completedCalls atomic.Int32
		dev, _ := openTestDeviceOpts(t, OpenOptions{MaxInFlight: 3}, &testRuntimeHooks{
			fenceCompleted: func(_ uintptr) uint64 {
				completedCalls.Add(1)
				return 0 // < target(1)
			},
		})
		cmd := submitEmptyCmd(dev)
		dev.WaitIdle()
		dev.waiter.waiterWG.Wait()
		if completedCalls.Load() != 1 {
			t.Fatalf("expected zero-spin single GetCompletedValue call, got %d", completedCalls.Load())
		}
		if !dev.waiter.waiterFaulted.Load() || deviceHealthState(dev.healthState.Load()) != healthFaulted || dev.DeviceLost() {
			t.Fatalf("unexpected health state: waiterFaulted=%v health=%d lost=%v",
				dev.waiter.waiterFaulted.Load(), dev.healthState.Load(), dev.DeviceLost())
		}
		if dev.CompletedSeq() != 0 || dev.Fault() == nil {
			t.Fatalf("completed=%d fault=%v, want 0 and non-nil", dev.CompletedSeq(), dev.Fault())
		}
		// Subsequent Submit and MapRead must be blocked.
		cmd2 := submitEmptyCmd(dev)
		if cmd2 != 0 {
			t.Fatalf("expected Finish()==0 on waiter-faulted device, got %d", cmd2)
		}
		rb := dev.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageMapRead | webgpu.BufferUsageCopyDestination, Size: 16})
		if rb != 0 {
			t.Fatal("expected CreateBuffer()==0 on waiter-faulted device")
		}
		var mapErr error
		dev.MapRead(0, 0, 0, func(_ []byte, err error) { mapErr = err })
		if mapErr == nil {
			t.Fatal("expected MapRead error on waiter-faulted device")
		}
		dev.ReleaseCommandBuffer(cmd)
	})
}

func TestD3D11WaiterErrorsAndWaitIdleContracts(t *testing.T) {
	t.Run("wait_failed_in_idle_and_inflight", func(t *testing.T) {
		devIdle, _ := openTestDeviceOpts(t, OpenOptions{MaxInFlight: 2}, &testRuntimeHooks{
			waitForMultiple: func(_ []windows.Handle, _ uint32) (uint32, error) {
				return waitFailed, errors.New("WAIT_FAILED idle")
			},
		})
		devIdle.waiter.waiterWG.Wait()
		if !devIdle.waiter.waiterFaulted.Load() || devIdle.Fault() == nil {
			t.Fatalf("idle WAIT_FAILED did not latch waiter fault: faulted=%v err=%v", devIdle.waiter.waiterFaulted.Load(), devIdle.Fault())
		}

		var inFlight atomic.Bool
		devRun, _ := openTestDeviceOpts(t, OpenOptions{MaxInFlight: 2}, &testRuntimeHooks{
			fenceSetEvent: func(_ uintptr, _ uint64, _ uintptr) uint32 {
				inFlight.Store(true)
				return 0
			},
			waitForMultiple: func(handles []windows.Handle, timeoutMS uint32) (uint32, error) {
				if inFlight.Load() {
					return 0x77, nil // unexpected wait result
				}
				return windows.WaitForMultipleObjects(handles, false, timeoutMS)
			},
		})
		cmd := submitEmptyCmd(devRun)
		devRun.ReleaseCommandBuffer(cmd)
		devRun.WaitIdle()
		devRun.waiter.waiterWG.Wait()
		if !inFlight.Load() || !devRun.waiter.waiterFaulted.Load() || devRun.Fault() == nil {
			t.Fatalf("in-flight unexpected wait result failed: inFlight=%v faulted=%v err=%v",
				inFlight.Load(), devRun.waiter.waiterFaulted.Load(), devRun.Fault())
		}
	})

	t.Run("health_faulted_without_waiter_fault_drains_inflight_and_immediate", func(t *testing.T) {
		releaseCh := make(chan struct{})
		enteredCh := make(chan struct{}, 1)
		var blockedOnce atomic.Bool
		var capturedFenceEv atomic.Uintptr
		var sigCalls atomic.Int32
		dev, _ := openTestDeviceOpts(t, OpenOptions{MaxInFlight: 3}, &testRuntimeHooks{
			fenceSignal: func(ctx4, fence uintptr, val uint64) uint32 {
				if sigCalls.Add(1) == 2 {
					return hrOutOfMemory
				}
				return ctx4Signal(ctx4, fence, val)
			},
			fenceSetEvent: func(fence uintptr, val uint64, ev uintptr) uint32 {
				capturedFenceEv.Store(ev)
				return fenceSetEventOnCompletion(fence, val, ev)
			},
			waitForMultiple: func(handles []windows.Handle, timeoutMS uint32) (uint32, error) {
				if ev := windows.Handle(capturedFenceEv.Load()); ev != 0 && handles[2] == ev && blockedOnce.CompareAndSwap(false, true) {
					select {
					case enteredCh <- struct{}{}:
					default:
					}
					<-releaseCh
				}
				return windows.WaitForMultipleObjects(handles, false, timeoutMS)
			},
		})
		cmd := submitEmptyCmd(dev)
		dev.ReleaseCommandBuffer(cmd)
		<-enteredCh
		// Trigger non-lost healthFaulted while waiter is healthy and seq=1 is in flight.
		dev.recordFault(errors.New("non-lost owner fault"))
		if dev.waiter.waiterFaulted.Load() || deviceHealthState(dev.healthState.Load()) != healthFaulted {
			t.Fatal("expected healthFaulted with healthy waiter")
		}
		doneWait := make(chan struct{})
		go func() {
			dev.WaitIdle()
			close(doneWait)
		}()
		select {
		case <-doneWait:
			t.Fatal("WaitIdle returned prematurely before in-flight work completed on healthy waiter")
		case <-time.After(15 * time.Millisecond):
		}
		close(releaseCh)
		<-doneWait
		if dev.CompletedSeq() != 1 {
			t.Fatalf("CompletedSeq() = %d, want 1 after WaitIdle drain", dev.CompletedSeq())
		}
		// Now set immediatePending=true while healthFaulted && !waiterFaulted; first signal returns OOM, second drains without occupying a slot.
		dev.mu.Lock()
		dev.immediatePending = true
		dev.mu.Unlock()
		dev.WaitIdle()
		if !dev.immediatePending || dev.CompletedSeq() != 1 {
			t.Fatalf("failed WaitIdle signal did not preserve immediatePending: pending=%v completed=%d", dev.immediatePending, dev.CompletedSeq())
		}
		dev.WaitIdle()
		if dev.immediatePending || dev.CompletedSeq() != 2 || dev.inFlight.count != 0 {
			t.Fatalf("WaitIdle drain failed: pending=%v completed=%d count=%d", dev.immediatePending, dev.CompletedSeq(), dev.inFlight.count)
		}
	})

	t.Run("set_event_submit_failure_and_waiter_faulted_waitidle_skips_signal", func(t *testing.T) {
		var sigCalls atomic.Int32
		dev, _ := openTestDeviceOpts(t, OpenOptions{MaxInFlight: 2}, &testRuntimeHooks{
			fenceSignal: func(ctx4, fence uintptr, val uint64) uint32 {
				sigCalls.Add(1)
				return ctx4Signal(ctx4, fence, val)
			},
			setEvent: func(_ windows.Handle) error {
				return errors.New("injected SetEvent(submit) failure")
			},
		})
		cmd := submitEmptyCmd(dev)
		if !dev.waiter.waiterFaulted.Load() || deviceHealthState(dev.healthState.Load()) != healthFaulted {
			t.Fatalf("expected waiterFaulted + healthFaulted, waiter=%v health=%d",
				dev.waiter.waiterFaulted.Load(), dev.healthState.Load())
		}
		dev.mu.Lock()
		cb, ok := dev.lookupCmdBufLocked(cmd)
		inFlightCount := dev.inFlight.count
		imm := dev.immediatePending
		dev.mu.Unlock()
		if !ok || !cb.submitted || inFlightCount != 1 || imm {
			t.Fatalf("post-SetEvent-fail state mismatch: ok=%v submitted=%v count=%d imm=%v", ok, cb.submitted, inFlightCount, imm)
		}
		before := sigCalls.Load()
		dev.WaitIdle()
		if sigCalls.Load() != before {
			t.Fatalf("WaitIdle signaled fence despite waiterFaulted=true (%d -> %d)", before, sigCalls.Load())
		}
		dev.ReleaseCommandBuffer(cmd)
	})

	t.Run("nil_err_fallback_in_latch_and_record_device_lost", func(t *testing.T) {
		d1, _ := openTestDeviceOpts(t, OpenOptions{MaxInFlight: 1}, nil)
		d1.latchWaiterFault(nil)
		if d1.Fault() == nil || !d1.waiter.waiterFaulted.Load() {
			t.Fatalf("latchWaiterFault(nil) did not synthesize non-nil error: %v", d1.Fault())
		}
		// Upgrading healthFaulted -> healthLost via recordDeviceLost(nil, 0) must yield StageDeviceLost.
		d1.recordDeviceLost(nil, 0)
		if st, ok := webgpu.StageOf(d1.Fault()); !ok || st != webgpu.StageDeviceLost {
			t.Fatalf("recordDeviceLost(nil, 0) stage = (%v, %v), want StageDeviceLost (err=%v)", st, ok, d1.Fault())
		}
	})
}

func TestD3D11InFlightRingBackpressureAndConcurrentCloseLose(t *testing.T) {
	t.Run("full_ring_backpressure_waits_for_oldest", func(t *testing.T) {
		releaseCh := make(chan struct{})
		enteredCh := make(chan struct{}, 1)
		var blocked atomic.Bool
		var fenceEv atomic.Uintptr
		dev, _ := openTestDeviceOpts(t, OpenOptions{MaxInFlight: 2}, &testRuntimeHooks{
			fenceSetEvent: func(fence uintptr, val uint64, ev uintptr) uint32 {
				fenceEv.Store(ev)
				return fenceSetEventOnCompletion(fence, val, ev)
			},
			waitForMultiple: func(handles []windows.Handle, timeoutMS uint32) (uint32, error) {
				if ev := windows.Handle(fenceEv.Load()); ev != 0 && handles[2] == ev && blocked.CompareAndSwap(false, true) {
					enteredCh <- struct{}{}
					<-releaseCh
				}
				return windows.WaitForMultipleObjects(handles, false, timeoutMS)
			},
		})
		cmd1 := submitEmptyCmd(dev)
		cmd2 := submitEmptyCmd(dev)
		<-enteredCh
		dev.mu.Lock()
		full := dev.inFlight.full()
		dev.mu.Unlock()
		if !full {
			t.Fatal("expected inFlightRing to be full at K=2")
		}
		enc3 := dev.CreateCommandEncoder()
		cmd3 := dev.Finish(enc3)
		done3 := make(chan struct{})
		go func() {
			dev.Submit(cmd3)
			close(done3)
		}()
		select {
		case <-done3:
			t.Fatal("Submit(cmd3) bypassed full inFlightRing backpressure")
		case <-time.After(15 * time.Millisecond):
		}
		close(releaseCh)
		<-done3
		dev.ReleaseCommandBuffer(cmd1)
		dev.ReleaseCommandBuffer(cmd2)
		dev.ReleaseCommandBuffer(cmd3)
		dev.WaitIdle()
		if dev.CompletedSeq() != 3 || dev.inFlight.count != 0 {
			t.Fatalf("after drain: completed=%d count=%d, want 3/0", dev.CompletedSeq(), dev.inFlight.count)
		}
	})

	t.Run("concurrent_close_lose_destroy_race_free", func(t *testing.T) {
		for range 24 {
			dev, _ := openTestDeviceOpts(t, OpenOptions{MaxInFlight: 3}, nil)
			var wg sync.WaitGroup
			wg.Add(3)
			go func() {
				defer wg.Done()
				dev.Close()
			}()
			go func() {
				defer wg.Done()
				dev.LoseDevice()
			}()
			go func() {
				defer wg.Done()
				if err := dev.DestroyForTest(); err != nil {
					t.Errorf("DestroyForTest() = %v, want nil", err)
				}
			}()
			wg.Wait()
			if !dev.Closed() || dev.Fault() == nil || !dev.DeviceLost() {
				t.Fatalf("post-race state: closed=%v lost=%v fault=%v", dev.Closed(), dev.DeviceLost(), dev.Fault())
			}
		}
	})
}

func TestD3D11CommandBufferTombstoneAndPoolReset(t *testing.T) {
	dev, _ := openTestDeviceOpts(t, OpenOptions{MaxInFlight: 2}, nil)
	cmd := submitEmptyCmd(dev)
	dev.mu.Lock()
	cb, ok := dev.lookupCmdBufLocked(cmd)
	dev.mu.Unlock()
	if !ok || !cb.submitted {
		t.Fatalf("expected submitted tombstone in d.handles, ok=%v submitted=%v", ok, cb.submitted)
	}
	// Second submit of tombstone must fault without consuming handle.
	dev.Submit(cmd)
	dev.mu.Lock()
	_, stillHeld := dev.handles[uint64(cmd)]
	dev.mu.Unlock()
	if !stillHeld || dev.Fault() == nil {
		t.Fatalf("resubmit tombstone: stillHeld=%v fault=%v", stillHeld, dev.Fault())
	}
	dev.ReleaseCommandBuffer(cmd)
	dev.mu.Lock()
	poolLen := len(dev.cmdBufPool)
	var pooledSubmitted bool
	if poolLen > 0 {
		pooledSubmitted = dev.cmdBufPool[poolLen-1].submitted
	}
	dev.mu.Unlock()
	if poolLen == 0 || pooledSubmitted {
		t.Fatalf("returned cmdBuf pool state: len=%d submitted=%v", poolLen, pooledSubmitted)
	}

	// Submit blocked in full-ring wait woken by Close must exit cleanly without consuming handle.
	releaseCh := make(chan struct{})
	enteredCh := make(chan struct{}, 1)
	var blocked atomic.Bool
	var fenceEv atomic.Uintptr
	dev2, _ := openTestDeviceOpts(t, OpenOptions{MaxInFlight: 1}, &testRuntimeHooks{
		fenceSetEvent: func(fence uintptr, val uint64, ev uintptr) uint32 {
			fenceEv.Store(ev)
			return fenceSetEventOnCompletion(fence, val, ev)
		},
		waitForMultiple: func(handles []windows.Handle, timeoutMS uint32) (uint32, error) {
			if ev := windows.Handle(fenceEv.Load()); ev != 0 && handles[2] == ev && blocked.CompareAndSwap(false, true) {
				enteredCh <- struct{}{}
				<-releaseCh
			}
			return windows.WaitForMultipleObjects(handles, false, timeoutMS)
		},
	})
	c1 := submitEmptyCmd(dev2)
	<-enteredCh
	enc2 := dev2.CreateCommandEncoder()
	c2 := dev2.Finish(enc2)
	done2 := make(chan struct{})
	go func() {
		dev2.Submit(c2)
		close(done2)
	}()
	time.Sleep(15 * time.Millisecond)
	closeDone := make(chan struct{})
	go func() {
		dev2.Close()
		close(closeDone)
	}()
	time.Sleep(10 * time.Millisecond)
	close(releaseCh)
	<-done2
	<-closeDone
	dev2.ReleaseCommandBuffer(c1)
	dev2.ReleaseCommandBuffer(c2)
	if !dev2.Closed() {
		t.Fatal("expected dev2 closed")
	}
}

func TestD3D11DeferredCOMStackAndOverflowSlowPath(t *testing.T) {
	// Test both exact stack capacity cap=16 (0 allocs on non-cover builds) and cap+1=17 overflow slow path.
	makeDummyBuf := func(t *testing.T, dev *Device) uintptr {
		t.Helper()
		desc := d3d11BufferDesc{ByteWidth: 64, Usage: d3d11UsageDefault, BindFlags: d3d11BindVertexBuf}
		var ptr uintptr
		if hr := devCreateBuffer(dev.d3dDev, &desc, nil, &ptr); int32(hr) < 0 || ptr == 0 {
			t.Fatalf("devCreateBuffer failed: %#x", hr)
		}
		return ptr
	}

	dev, _ := openTestDeviceOpts(t, OpenOptions{MaxInFlight: 2}, nil)
	// First submit seq=1 so CompletedSeq advances to 1.
	cmd := submitEmptyCmd(dev)
	dev.ReleaseCommandBuffer(cmd)
	dev.WaitIdle()
	baseHandles := getProcessHandleCount(t)

	// 1. cap=16: queue 16 deferred buffers at seq=2 (> completed=1), then advance completedSeq to 2 and reap.
	var bufs16 [deferredCOMStackCap]uintptr
	for i := range bufs16 {
		bufs16[i] = makeDummyBuf(t, dev)
	}
	dev.mu.Lock()
	for _, ptr := range bufs16 {
		dev.deferReleaseCOMLocked(ptr, 2)
	}
	if len(dev.inFlight.deferred) != deferredCOMStackCap || dev.inFlight.deferredMinSeq != 2 {
		dev.mu.Unlock()
		t.Fatalf("cap=16 deferred len=%d minSeq=%d", len(dev.inFlight.deferred), dev.inFlight.deferredMinSeq)
	}
	// Premature reap must retain all 16.
	dev.reapCompletedLocked()
	if len(dev.inFlight.deferred) != deferredCOMStackCap {
		dev.mu.Unlock()
		t.Fatalf("premature reap dropped deferred items: len=%d", len(dev.inFlight.deferred))
	}
	dev.waiter.completedSeq.Store(2)
	dev.reapCompletedLocked()
	rem := len(dev.inFlight.deferred)
	minSeq := dev.inFlight.deferredMinSeq
	dev.mu.Unlock()
	if rem != 0 || minSeq != 0 {
		t.Fatalf("cap=16 reap left len=%d minSeq=%d", rem, minSeq)
	}

	// Verify 0 allocs/op on exact cap=16 reap path (non-cover builds) using pre-created batches.
	if testing.CoverMode() == "" {
		const rounds = 2
		var batches [rounds][deferredCOMStackCap]uintptr
		for r := range rounds {
			for i := range batches[r] {
				batches[r][i] = makeDummyBuf(t, dev)
			}
		}
		roundIdx := 0
		allocs := testing.AllocsPerRun(1, func() {
			dev.mu.Lock()
			seq := uint64(10 + roundIdx)
			for _, ptr := range batches[roundIdx] {
				dev.deferReleaseCOMLocked(ptr, seq)
			}
			roundIdx++
			dev.waiter.completedSeq.Store(seq)
			dev.reapCompletedLocked()
			dev.mu.Unlock()
		})
		if allocs != 0 {
			t.Fatalf("cap=16 reapCompletedLocked allocs/op = %v, want 0", allocs)
		}
	}

	// 2. cap+1=17: hits the explicit overflow = append(overflow, item.ptr) slow path, then cross-frame reuse to seq=4.
	var bufs17 [deferredCOMStackCap + 1]uintptr
	for i := range bufs17 {
		bufs17[i] = makeDummyBuf(t, dev)
	}
	futurePtr := makeDummyBuf(t, dev)
	dev.mu.Lock()
	dev.waiter.completedSeq.Store(20)
	for _, ptr := range bufs17 {
		dev.deferReleaseCOMLocked(ptr, 21)
	}
	dev.deferReleaseCOMLocked(futurePtr, 22)
	dev.waiter.completedSeq.Store(21)
	dev.reapCompletedLocked()
	if len(dev.inFlight.deferred) != 1 || dev.inFlight.deferred[0].ptr != futurePtr || dev.inFlight.deferredMinSeq != 22 {
		dev.mu.Unlock()
		t.Fatalf("cap+1=17 reap left len=%d minSeq=%d", len(dev.inFlight.deferred), dev.inFlight.deferredMinSeq)
	}
	dev.waiter.completedSeq.Store(22)
	dev.reapCompletedLocked()
	if len(dev.inFlight.deferred) != 0 || dev.inFlight.deferredMinSeq != 0 {
		dev.mu.Unlock()
		t.Fatalf("cross-frame reuse reap left len=%d minSeq=%d", len(dev.inFlight.deferred), dev.inFlight.deferredMinSeq)
	}
	dev.mu.Unlock()

	if after := getProcessHandleCount(t); after > baseHandles {
		t.Fatalf("deferred COM cap=16/17 leaked handles: before=%d after=%d", baseHandles, after)
	}
}

func TestD3D11SameStagingCoversPrevAndAllResourceDeferredRelease(t *testing.T) {
	releaseCh := make(chan struct{})
	enteredCh := make(chan struct{}, 1)
	var gateOn atomic.Bool
	var fenceEv atomic.Uintptr
	dev, _ := openTestDeviceOpts(t, OpenOptions{MaxInFlight: 4}, &testRuntimeHooks{
		fenceSetEvent: func(fence uintptr, val uint64, ev uintptr) uint32 {
			fenceEv.Store(ev)
			return fenceSetEventOnCompletion(fence, val, ev)
		},
		waitForMultiple: func(handles []windows.Handle, timeoutMS uint32) (uint32, error) {
			if ev := windows.Handle(fenceEv.Load()); ev != 0 && handles[2] == ev && gateOn.Load() {
				select {
				case enteredCh <- struct{}{}:
				default:
				}
				<-releaseCh
			}
			return windows.WaitForMultipleObjects(handles, false, timeoutMS)
		},
	})
	src := dev.CreateTexture(webgpu.TextureDescriptor{
		Usage: webgpu.TextureUsageCopySource | webgpu.TextureUsageCopyDestination | webgpu.TextureUsageRenderAttachment,
		Size:  webgpu.Extent3D{Width: 8, Height: 8, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatBGRA8Unorm,
	})
	rb := dev.CreateBuffer(webgpu.BufferDescriptor{
		Usage: webgpu.BufferUsageMapRead | webgpu.BufferUsageCopyDestination, Size: 256 * 8,
	})

	gateOn.Store(true)
	// seq=1: initial 2x1 copy.
	e1 := dev.CreateCommandEncoder()
	dev.CopyTextureToBuffer(e1,
		webgpu.TextureCopy{Texture: src},
		webgpu.BufferCopy{Buffer: rb, Layout: webgpu.TextureDataLayout{BytesPerRow: 256}},
		webgpu.Extent3D{Width: 2, Height: 1, DepthOrArrayLayers: 1})
	c1 := dev.Finish(e1)
	dev.Submit(c1)
	<-enteredCh
	dev.mu.Lock()
	rbRes, _ := dev.lookupBufferLocked(rb)
	st1 := rbRes.readbackOps[0].stagingTex
	dev.mu.Unlock()

	// seq=2: sameStagingLayout while seq=1 is STILL in-flight MUST allocate new stagingTex and defer st1.
	e2 := dev.CreateCommandEncoder()
	dev.CopyTextureToBuffer(e2,
		webgpu.TextureCopy{Texture: src},
		webgpu.BufferCopy{Buffer: rb, Layout: webgpu.TextureDataLayout{BytesPerRow: 256}},
		webgpu.Extent3D{Width: 2, Height: 1, DepthOrArrayLayers: 1})
	c2 := dev.Finish(e2)
	dev.Submit(c2)
	dev.mu.Lock()
	st2 := rbRes.readbackOps[0].stagingTex
	defCountAfterSame := len(dev.inFlight.deferred)
	dev.mu.Unlock()
	if st2 == st1 || defCountAfterSame != 1 {
		t.Fatalf("sameStagingLayout in-flight isolation failed: st1=%#x st2=%#x deferred=%d", st1, st2, defCountAfterSame)
	}

	// seq=3: coversPrevStaging (4x2) while seq=2 is in-flight MUST defer st2.
	e3 := dev.CreateCommandEncoder()
	dev.CopyTextureToBuffer(e3,
		webgpu.TextureCopy{Texture: src},
		webgpu.BufferCopy{Buffer: rb, Layout: webgpu.TextureDataLayout{BytesPerRow: 256}},
		webgpu.Extent3D{Width: 4, Height: 2, DepthOrArrayLayers: 1})
	c3 := dev.Finish(e3)
	dev.Submit(c3)
	dev.mu.Lock()
	st3 := rbRes.readbackOps[0].stagingTex
	defCountAfterCover := len(dev.inFlight.deferred)
	dev.mu.Unlock()
	if st3 == st2 || defCountAfterCover != 2 {
		t.Fatalf("coversPrevStaging in-flight isolation failed: st2=%#x st3=%#x deferred=%d", st2, st3, defCountAfterCover)
	}

	// A14: Build resources (uniform chunk + cross-chunk fallbackCB + vb + view + pipeline) and release while seq=4 is in flight.
	rtView := dev.CreateTextureView(src)
	vb := dev.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageVertex | webgpu.BufferUsageCopyDestination, Size: 96})
	ub := dev.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageUniform | webgpu.BufferUsageCopyDestination, Size: 2 * uniformChunkBytes})
	maskTex := dev.CreateTexture(webgpu.TextureDescriptor{
		Usage: webgpu.TextureUsageTextureBinding | webgpu.TextureUsageCopyDestination,
		Size:  webgpu.Extent3D{Width: 4, Height: 4, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatRGBA32Float,
	})
	maskView := dev.CreateTextureView(maskTex)
	bgl0 := dev.CreateBindGroupLayout(webgpu.BindGroupLayoutDescriptor{
		EntryCount: 2,
		Entries: [4]webgpu.BindGroupLayoutEntry{
			{Binding: 0, Visibility: webgpu.ShaderStageVertex, Buffer: webgpu.BufferBindingUniform},
			{Binding: 1, Visibility: webgpu.ShaderStageFragment, TextureSample: webgpu.TextureSampleUnfilterableFloat},
		},
	})
	pl := dev.CreatePipelineLayout(webgpu.PipelineLayoutDescriptor{
		BindGroupLayoutCount: 1, BindGroupLayouts: [2]webgpu.BindGroupLayout{bgl0},
	})
	bgCross := dev.CreateBindGroup(webgpu.BindGroupDescriptor{
		Layout: bgl0, EntryCount: 2,
		Entries: [4]webgpu.BindGroupEntry{
			{Binding: 0, Buffer: ub, Offset: uniformChunkBytes - 256, Size: 512}, // crosses 64 KiB chunk -> fallbackCB
			{Binding: 1, TextureView: maskView},
		},
	})
	expect, _ := lookupPipelineExpectation("vs_quad", "fs_quad")
	attrs := make([]webgpu.VertexAttribute, expect.attrCount)
	for i := range attrs {
		attrs[i] = webgpu.VertexAttribute{Offset: uint64(i * 16), ShaderLocation: uint32(i)}
	}
	dev.mu.Lock()
	plObj, _ := dev.lookupPipelineLayoutLocked(pl)
	pipe := dev.buildPipelineLocked(webgpu.RenderPipelineDescriptor{
		Label: "a14_pipe", Layout: pl, Format: webgpu.TextureFormatBGRA8Unorm,
		ArrayStride: expect.stride, Attributes: attrs,
		SourceFactor: webgpu.BlendFactorSourceAlpha, WriteMask: webgpu.ColorWriteAll,
	}, expect, plObj)
	dev.mu.Unlock()
	if pipe == 0 || bgCross == 0 {
		t.Fatalf("setup failed: pipe=%d bgCross=%d fault=%v", pipe, bgCross, dev.Fault())
	}

	e4 := dev.CreateCommandEncoder()
	pass := dev.BeginRenderPass(e4, webgpu.RenderPassDescriptor{
		ColorAttachment: webgpu.RenderPassColorAttachment{View: rtView, LoadOperation: webgpu.LoadOperationClear, StoreOperation: webgpu.StoreOperationStore},
	})
	dev.SetPipeline(pass, pipe)
	dev.SetBindGroup(pass, 0, bgCross)
	dev.SetVertexBuffer(pass, 0, vb, 0, 96)
	dev.Draw(pass, 6, 1, 0, 0)
	dev.EndRenderPass(pass)
	c4 := dev.Finish(e4)
	dev.Submit(c4)

	// Release every API handle while seq=4 is still in-flight; all COM pointers must defer until seq=4 completes.
	dev.ReleaseCommandBuffer(c1)
	dev.ReleaseCommandBuffer(c2)
	dev.ReleaseCommandBuffer(c3)
	dev.ReleaseCommandBuffer(c4)
	dev.ReleaseBindGroup(bgCross)
	dev.ReleaseRenderPipeline(pipe)
	dev.ReleasePipelineLayout(pl)
	dev.ReleaseBindGroupLayout(bgl0)
	dev.ReleaseBuffer(vb)
	dev.ReleaseBuffer(ub)
	dev.ReleaseBuffer(rb)
	dev.ReleaseTextureView(maskView)
	dev.ReleaseTexture(maskTex)
	dev.ReleaseTextureView(rtView)
	dev.ReleaseTexture(src)

	dev.mu.Lock()
	defBeforeDrain := len(dev.inFlight.deferred)
	dev.mu.Unlock()
	// Expect >= 10 deferred COM objects (st1, st2, st3, fallbackCB, 2 cbChunks, vb, maskTex, maskView, src, rtView, vs, ps, il).
	if defBeforeDrain < 10 {
		t.Fatalf("expected >= 10 deferred COM objects while seq=4 in-flight, got %d", defBeforeDrain)
	}
	gateOn.Store(false)
	close(releaseCh)
	dev.WaitIdle()
	dev.mu.Lock()
	defAfterDrain := len(dev.inFlight.deferred)
	dev.mu.Unlock()
	if defAfterDrain != 0 {
		t.Fatalf("deferred COM queue not drained after WaitIdle: len=%d", defAfterDrain)
	}
}

func TestD3D11MapReadFastPathWaitAndDirectOKReentry(t *testing.T) {
	t.Run("fast_path_ignores_unrelated_immediate_pending", func(t *testing.T) {
		var sigCalls atomic.Int32
		dev, _ := openTestDeviceOpts(t, OpenOptions{MaxInFlight: 3}, &testRuntimeHooks{
			fenceSignal: func(ctx4, fence uintptr, val uint64) uint32 {
				sigCalls.Add(1)
				return ctx4Signal(ctx4, fence, val)
			},
		})
		src := dev.CreateTexture(webgpu.TextureDescriptor{
			Usage: webgpu.TextureUsageCopySource | webgpu.TextureUsageCopyDestination,
			Size:  webgpu.Extent3D{Width: 64, Height: 1, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatRGBA8Unorm,
		})
		defer dev.ReleaseTexture(src)
		want := make([]byte, 256)
		for i := range want {
			want[i] = byte(i)
		}
		dev.WriteTexture(webgpu.TextureCopy{Texture: src}, want, webgpu.TextureDataLayout{BytesPerRow: 256}, webgpu.Extent3D{Width: 64, Height: 1, DepthOrArrayLayers: 1})
		rb := dev.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageMapRead | webgpu.BufferUsageCopyDestination, Size: 256})
		defer dev.ReleaseBuffer(rb)
		enc := dev.CreateCommandEncoder()
		dev.CopyTextureToBuffer(enc,
			webgpu.TextureCopy{Texture: src},
			webgpu.BufferCopy{Buffer: rb, Layout: webgpu.TextureDataLayout{BytesPerRow: 256, RowsPerImage: 1}},
			webgpu.Extent3D{Width: 64, Height: 1, DepthOrArrayLayers: 1})
		cmd := dev.Finish(enc)
		dev.Submit(cmd)
		dev.ReleaseCommandBuffer(cmd)
		dev.WaitIdle()

		// Dirty immediatePending with an unrelated buffer write; MapRead on completed rb MUST NOT signal a fence.
		unrelated := dev.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageVertex | webgpu.BufferUsageCopyDestination, Size: 16})
		defer dev.ReleaseBuffer(unrelated)
		dev.WriteBuffer(unrelated, 0, []byte{1, 2, 3, 4})
		before := sigCalls.Load()
		var got []byte
		dev.MapRead(rb, 0, 256, func(data []byte, err error) {
			if err != nil {
				t.Fatalf("MapRead fast path err: %v", err)
			}
			got = append([]byte(nil), data...)
		})
		if sigCalls.Load() != before || !bytes.Equal(got, want) {
			t.Fatalf("fast path violated: sigCalls %d->%d equal=%v", before, sigCalls.Load(), bytes.Equal(got, want))
		}
	})

	t.Run("a13_directOK_reentry_close_and_panic", func(t *testing.T) {
		for _, doPanic := range []bool{false, true} {
			name := "close"
			if doPanic {
				name = "close_and_panic"
			}
			t.Run(name, func(t *testing.T) {
				var events []string
				dev, _ := openTestDeviceOpts(t, OpenOptions{MaxInFlight: 2}, &testRuntimeHooks{
					unmapResource: func(ctx, res uintptr, subres uint32) {
						events = append(events, "unmap")
						ctxUnmap(ctx, res, subres)
					},
				})
				src := dev.CreateTexture(webgpu.TextureDescriptor{
					Usage: webgpu.TextureUsageCopySource | webgpu.TextureUsageCopyDestination,
					Size:  webgpu.Extent3D{Width: 64, Height: 1, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatRGBA8Unorm,
				})
				row := make([]byte, 256)
				row[0] = 0x5A
				dev.WriteTexture(webgpu.TextureCopy{Texture: src}, row, webgpu.TextureDataLayout{BytesPerRow: 256}, webgpu.Extent3D{Width: 64, Height: 1, DepthOrArrayLayers: 1})
				rb := dev.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageMapRead | webgpu.BufferUsageCopyDestination, Size: 256})
				enc := dev.CreateCommandEncoder()
				dev.CopyTextureToBuffer(enc,
					webgpu.TextureCopy{Texture: src},
					webgpu.BufferCopy{Buffer: rb, Layout: webgpu.TextureDataLayout{BytesPerRow: 256, RowsPerImage: 1}},
					webgpu.Extent3D{Width: 64, Height: 1, DepthOrArrayLayers: 1})
				cmd := dev.Finish(enc)
				dev.Submit(cmd)
				dev.ReleaseCommandBuffer(cmd)
				dev.ReleaseTexture(src)

				func() {
					defer func() {
						r := recover()
						if doPanic && r == nil {
							t.Fatal("expected panic to propagate")
						}
						if !doPanic && r != nil {
							t.Fatalf("unexpected panic: %v", r)
						}
					}()
					dev.MapRead(rb, 0, 256, func(data []byte, err error) {
						if err != nil || data[0] != 0x5A {
							t.Fatalf("directOK MapRead mismatch: err=%v b0=%#x", err, data[0])
						}
						events = append(events, "callback_close")
						dev.Close()
						if deviceCloseState(dev.closeState.Load()) != deviceClosingAwaitingReads {
							t.Fatalf("expected ClosingAwaitingReads inside directOK callback, got %d", dev.closeState.Load())
						}
						if doPanic {
							panic("boom-in-directOK")
						}
					})
				}()
				if !slices.Equal(events, []string{"callback_close", "unmap"}) {
					t.Fatalf("event order = %v, want [callback_close unmap]", events)
				}
				if deviceCloseState(dev.closeState.Load()) != deviceClosed {
					t.Fatalf("expected deviceClosed after callback exit, got %d", dev.closeState.Load())
				}
			})
		}
	})

	t.Run("inflight_wait_woken_by_close_returns_error", func(t *testing.T) {
		releaseCh := make(chan struct{})
		enteredCh := make(chan struct{}, 1)
		var blocked atomic.Bool
		var fenceEv atomic.Uintptr
		dev, _ := openTestDeviceOpts(t, OpenOptions{MaxInFlight: 2}, &testRuntimeHooks{
			fenceSetEvent: func(fence uintptr, val uint64, ev uintptr) uint32 {
				fenceEv.Store(ev)
				return fenceSetEventOnCompletion(fence, val, ev)
			},
			waitForMultiple: func(handles []windows.Handle, timeoutMS uint32) (uint32, error) {
				if ev := windows.Handle(fenceEv.Load()); ev != 0 && handles[2] == ev && blocked.CompareAndSwap(false, true) {
					enteredCh <- struct{}{}
					<-releaseCh
				}
				return windows.WaitForMultipleObjects(handles, false, timeoutMS)
			},
		})
		src := dev.CreateTexture(webgpu.TextureDescriptor{
			Usage: webgpu.TextureUsageCopySource | webgpu.TextureUsageCopyDestination,
			Size:  webgpu.Extent3D{Width: 4, Height: 1, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatRGBA8Unorm,
		})
		rb := dev.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageMapRead | webgpu.BufferUsageCopyDestination, Size: 256})
		enc := dev.CreateCommandEncoder()
		dev.CopyTextureToBuffer(enc,
			webgpu.TextureCopy{Texture: src},
			webgpu.BufferCopy{Buffer: rb, Layout: webgpu.TextureDataLayout{BytesPerRow: 256, RowsPerImage: 1}},
			webgpu.Extent3D{Width: 4, Height: 1, DepthOrArrayLayers: 1})
		cmd := dev.Finish(enc)
		dev.Submit(cmd)
		<-enteredCh

		mapDone := make(chan error, 1)
		go func() {
			dev.MapRead(rb, 0, 16, func(_ []byte, err error) {
				mapDone <- err
			})
		}()
		time.Sleep(15 * time.Millisecond)
		closeDone := make(chan struct{})
		go func() {
			dev.Close()
			close(closeDone)
		}()
		time.Sleep(10 * time.Millisecond)
		close(releaseCh)
		if err := <-mapDone; err == nil {
			t.Fatal("expected MapRead error when Close interrupts in-flight wait")
		}
		<-closeDone
	})
}

func TestD3D11IdleZeroWakeupAndZeroAllocSteadyState(t *testing.T) {
	var idleWaits atomic.Int32
	dev, _ := openTestDeviceOpts(t, OpenOptions{MaxInFlight: 3}, &testRuntimeHooks{
		waitForMultiple: func(handles []windows.Handle, timeoutMS uint32) (uint32, error) {
			idleWaits.Add(1)
			return windows.WaitForMultipleObjects(handles, false, timeoutMS)
		},
	})
	// Allow initial idle wait to park, then verify zero spurious wakeups while idle.
	time.Sleep(50 * time.Millisecond)
	before := idleWaits.Load()
	time.Sleep(80 * time.Millisecond)
	if after := idleWaits.Load(); after != before {
		t.Fatalf("idle fenceWaiter woke spuriously: %d -> %d", before, after)
	}
	select {
	case <-dev.Wakeup():
		t.Fatal("unexpected Wakeup() signal while completely idle")
	default:
	}

	// Steady-state Submit + ReleaseCommandBuffer (paired) must stay 0 allocs/op on non-cover builds.
	devNoHook, _ := openTestDeviceOpts(t, OpenOptions{MaxInFlight: 3}, nil)
	for range 16 {
		cmd := submitEmptyCmd(devNoHook)
		devNoHook.ReleaseCommandBuffer(cmd)
	}
	devNoHook.WaitIdle()
	if testing.CoverMode() == "" {
		allocs := testing.AllocsPerRun(100, func() {
			cmd := submitEmptyCmd(devNoHook)
			devNoHook.ReleaseCommandBuffer(cmd)
		})
		if allocs != 0 {
			t.Fatalf("steady-state Submit+ReleaseCommandBuffer allocs/op = %v, want 0", allocs)
		}
	}
	devNoHook.WaitIdle()
	if devNoHook.Fault() != nil {
		t.Fatalf("unexpected fault: %v", devNoHook.Fault())
	}
}

func BenchmarkD3D11SubmitRelease(b *testing.B) {
	for _, k := range []int{1, 3, 4} {
		b.Run(fmt.Sprintf("K=%d", k), func(b *testing.B) {
			dev, _, err := OpenWithOptions(OpenOptions{MaxInFlight: k, SuppressDiagnosticPrint: true})
			if err != nil {
				if errors.Is(err, webgpu.ErrNoAdapter) || errors.Is(err, ErrUnsupported) {
					b.Skipf("D3D11 unavailable: %v", err)
				}
				b.Fatalf("OpenWithOptions(K=%d): %v", k, err)
			}
			defer dev.Close()
			for range max(4, k) {
				cmd := submitEmptyCmd(dev)
				dev.ReleaseCommandBuffer(cmd)
			}
			dev.WaitIdle()
			b.ReportAllocs()
			b.ResetTimer()
			for range b.N {
				cmd := submitEmptyCmd(dev)
				dev.ReleaseCommandBuffer(cmd)
			}
			dev.WaitIdle()
		})
	}
}

func resolveSoakDuration(t *testing.T) time.Duration {
	t.Helper()
	if *soakDurationFlag > 0 {
		return *soakDurationFlag
	}
	raw := os.Getenv("AMBI_D3D11_SOAK_DURATION")
	if raw == "" {
		return 0
	}
	d, err := time.ParseDuration(raw)
	if err != nil {
		t.Fatalf("invalid AMBI_D3D11_SOAK_DURATION=%q: %v", raw, err)
	}
	return d
}

func TestD3D11Soak(t *testing.T) {
	dur := resolveSoakDuration(t)
	dev, _ := openTestDeviceOpts(t, OpenOptions{MaxInFlight: 3}, nil)

	rt := dev.CreateTexture(webgpu.TextureDescriptor{
		Usage: webgpu.TextureUsageRenderAttachment | webgpu.TextureUsageCopySource,
		Size:  webgpu.Extent3D{Width: 32, Height: 32, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatBGRA8Unorm,
	})
	defer dev.ReleaseTexture(rt)
	rtView := dev.CreateTextureView(rt)
	defer dev.ReleaseTextureView(rtView)
	rb := dev.CreateBuffer(webgpu.BufferDescriptor{
		Usage: webgpu.BufferUsageMapRead | webgpu.BufferUsageCopyDestination, Size: 256 * 32,
	})
	defer dev.ReleaseBuffer(rb)
	ub := dev.CreateBuffer(webgpu.BufferDescriptor{
		Usage: webgpu.BufferUsageUniform | webgpu.BufferUsageCopyDestination, Size: 16,
	})
	defer dev.ReleaseBuffer(ub)

	var vp [16]byte
	runFrame := func(frame int) {
		binary.LittleEndian.PutUint32(vp[0:4], math.Float32bits(float32(frame%256)))
		dev.WriteBuffer(ub, 0, vp[:])
		enc := dev.CreateCommandEncoder()
		pass := dev.BeginRenderPass(enc, webgpu.RenderPassDescriptor{
			ColorAttachment: webgpu.RenderPassColorAttachment{
				View: rtView, LoadOperation: webgpu.LoadOperationClear, StoreOperation: webgpu.StoreOperationStore,
				ClearValue: webgpu.Color{Red: float64(frame%10) / 10, Green: 0.25, Blue: 0.5, Alpha: 1},
			},
		})
		dev.EndRenderPass(pass)
		if frame%16 == 0 {
			dev.CopyTextureToBuffer(enc,
				webgpu.TextureCopy{Texture: rt},
				webgpu.BufferCopy{Buffer: rb, Layout: webgpu.TextureDataLayout{BytesPerRow: 256, RowsPerImage: 32}},
				webgpu.Extent3D{Width: 32, Height: 32, DepthOrArrayLayers: 1})
		}
		cmd := dev.Finish(enc)
		if cmd == 0 {
			t.Fatalf("frame %d Finish failed: %v", frame, dev.Fault())
		}
		dev.Submit(cmd)
		dev.ReleaseCommandBuffer(cmd)
	}

	// Warm up before taking baseline handle count.
	for i := range 32 {
		runFrame(i)
	}
	dev.WaitIdle()
	baseHandles := getProcessHandleCount(t)

	frames := 0
	if dur > 0 {
		deadline := time.Now().Add(dur)
		for time.Now().Before(deadline) {
			runFrame(frames)
			frames++
		}
	} else {
		const defaultFrames = 600
		for range defaultFrames {
			runFrame(frames)
			frames++
		}
	}
	dev.WaitIdle()
	if dev.Fault() != nil || dev.CompletedSeq() != dev.LastSubmittedSeq() {
		t.Fatalf("soak ended unhealthy: frames=%d completed=%d last=%d fault=%v",
			frames, dev.CompletedSeq(), dev.LastSubmittedSeq(), dev.Fault())
	}
	afterHandles := getProcessHandleCount(t)
	if afterHandles > baseHandles+4 {
		t.Fatalf("soak leaked OS handles over %d frames: before=%d after=%d", frames, baseHandles, afterHandles)
	}
	t.Logf("TestD3D11Soak passed: frames=%d dur=%v handles=%d->%d completed=%d",
		frames, dur, baseHandles, afterHandles, dev.CompletedSeq())
}

func TestD3D11DestroyForTestContract(t *testing.T) {
	dev, _ := openTestDeviceOpts(t, OpenOptions{MaxInFlight: 2}, nil)
	if err := dev.DestroyForTest(); err != nil {
		t.Fatalf("DestroyForTest() = %v, want nil", err)
	}
	if !dev.DeviceLost() {
		t.Fatal("expected DeviceLost() == true after DestroyForTest()")
	}
	ferr := dev.Fault()
	if ferr == nil {
		t.Fatal("expected non-nil Fault() after DestroyForTest()")
	}
	if st, ok := webgpu.StageOf(ferr); !ok || st != webgpu.StageDeviceLost {
		t.Fatalf("Fault() stage = (%v, %v), want StageDeviceLost (err=%v)", st, ok, ferr)
	}
}

func TestD3D11CloseDrainAndNonBlockingStates(t *testing.T) {
	t.Run("healthy_close_drains_inflight_and_immediate_and_rejects_concurrent", func(t *testing.T) {
		releaseCh := make(chan struct{})
		enteredCh := make(chan struct{}, 1)
		var gateOn atomic.Bool
		var fenceEv atomic.Uintptr
		dev, _ := openTestDeviceOpts(t, OpenOptions{MaxInFlight: 3}, &testRuntimeHooks{
			fenceSetEvent: func(fence uintptr, val uint64, ev uintptr) uint32 {
				fenceEv.Store(ev)
				return fenceSetEventOnCompletion(fence, val, ev)
			},
			waitForMultiple: func(handles []windows.Handle, timeoutMS uint32) (uint32, error) {
				if ev := windows.Handle(fenceEv.Load()); ev != 0 && handles[2] == ev && gateOn.Load() {
					select {
					case enteredCh <- struct{}{}:
					default:
					}
					<-releaseCh
				}
				return windows.WaitForMultipleObjects(handles, false, timeoutMS)
			},
		})
		gateOn.Store(true)
		vb := dev.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageVertex | webgpu.BufferUsageCopyDestination, Size: 16})
		rb := dev.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageMapRead | webgpu.BufferUsageCopyDestination, Size: 16})
		enc2 := dev.CreateCommandEncoder()
		c2 := dev.Finish(enc2)
		c1 := submitEmptyCmd(dev)
		<-enteredCh
		// Record an immediate default-buffer write while seq=1 is in flight and leave immediatePending=true
		// so Close() itself must emit seq=2 and drain both seq=1 and seq=2.
		dev.WriteBuffer(vb, 0, []byte{1, 2, 3, 4})
		dev.ReleaseBuffer(vb)
		dev.ReleaseCommandBuffer(c1)
		dev.mu.Lock()
		defWhileInFlight := len(dev.inFlight.deferred)
		immBeforeClose := dev.immediatePending
		dev.mu.Unlock()
		if defWhileInFlight != 1 || !immBeforeClose {
			t.Fatalf("expected WriteBuffer+ReleaseBuffer to defer 1 COM object with immediatePending=true, got def=%d imm=%v", defWhileInFlight, immBeforeClose)
		}

		closeDone := make(chan struct{})
		go func() {
			dev.Close()
			close(closeDone)
		}()
		deadline := time.Now().Add(2 * time.Second)
		for deviceCloseState(dev.closeState.Load()) != deviceClosingDraining {
			if time.Now().After(deadline) {
				t.Fatal("Close did not enter deviceClosingDraining")
			}
			time.Sleep(time.Millisecond)
		}
		select {
		case <-closeDone:
			t.Fatal("healthy Close returned before draining in-flight GPU work")
		case <-time.After(15 * time.Millisecond):
		}

		// Concurrent Submit and MapRead during Close drain must reject immediately without blocking.
		dev.Submit(c2)
		var mapErr error
		dev.MapRead(rb, 0, 16, func(_ []byte, err error) { mapErr = err })
		if mapErr == nil {
			t.Fatal("expected MapRead during Close drain to return closed error")
		}
		dev.mu.Lock()
		_, c2StillHeld := dev.handles[uint64(c2)]
		dev.mu.Unlock()
		if !c2StillHeld {
			t.Fatal("Submit during Close drain must not consume command buffer handle")
		}

		gateOn.Store(false)
		close(releaseCh)
		<-closeDone
		if dev.CompletedSeq() != dev.LastSubmittedSeq() || dev.CompletedSeq() < 2 || dev.immediatePending {
			t.Fatalf("Close did not finish draining: completed=%d last=%d imm=%v",
				dev.CompletedSeq(), dev.LastSubmittedSeq(), dev.immediatePending)
		}
		if len(dev.inFlight.deferred) != 0 || !dev.Closed() || dev.d3dDev != 0 || dev.waiter.stopEvent != 0 {
			t.Fatalf("Close left residual state: deferred=%d closed=%v dev=%#x stop=%#x",
				len(dev.inFlight.deferred), dev.Closed(), dev.d3dDev, dev.waiter.stopEvent)
		}
		dev.ReleaseCommandBuffer(c2)
		dev.ReleaseBuffer(rb)
	})

	t.Run("lost_close_skips_drain_without_blocking", func(t *testing.T) {
		releaseCh := make(chan struct{})
		enteredCh := make(chan struct{}, 1)
		var fenceEv atomic.Uintptr
		dev, _ := openTestDeviceOpts(t, OpenOptions{MaxInFlight: 2}, &testRuntimeHooks{
			fenceSetEvent: func(fence uintptr, val uint64, ev uintptr) uint32 {
				fenceEv.Store(ev)
				return fenceSetEventOnCompletion(fence, val, ev)
			},
			waitForMultiple: func(handles []windows.Handle, timeoutMS uint32) (uint32, error) {
				if ev := windows.Handle(fenceEv.Load()); ev != 0 && handles[2] == ev {
					select {
					case enteredCh <- struct{}{}:
					default:
					}
					<-releaseCh
				}
				return windows.WaitForMultipleObjects(handles, false, timeoutMS)
			},
		})
		cmd := submitEmptyCmd(dev)
		dev.ReleaseCommandBuffer(cmd)
		<-enteredCh
		dev.LoseDevice()
		closeDone := make(chan struct{})
		go func() {
			dev.Close()
			close(closeDone)
		}()
		// Unblock hook right after confirming Close does not wait for completion advancement.
		close(releaseCh)
		select {
		case <-closeDone:
		case <-time.After(2 * time.Second):
			t.Fatal("Close blocked after LoseDevice")
		}
		if dev.CompletedSeq() != 0 || !dev.Closed() {
			t.Fatalf("lost Close state: completed=%d closed=%v", dev.CompletedSeq(), dev.Closed())
		}
	})

	t.Run("waiter_faulted_close_skips_drain_without_blocking", func(t *testing.T) {
		dev, _ := openTestDeviceOpts(t, OpenOptions{MaxInFlight: 2}, &testRuntimeHooks{
			fenceSetEvent: func(_ uintptr, _ uint64, _ uintptr) uint32 { return hrOutOfMemory },
		})
		cmd := submitEmptyCmd(dev)
		dev.ReleaseCommandBuffer(cmd)
		dev.WaitIdle()
		if !dev.waiter.waiterFaulted.Load() {
			t.Fatal("expected waiterFaulted == true")
		}
		closeDone := make(chan struct{})
		go func() {
			dev.Close()
			close(closeDone)
		}()
		select {
		case <-closeDone:
		case <-time.After(2 * time.Second):
			t.Fatal("Close blocked on waiterFaulted device")
		}
		if !dev.Closed() {
			t.Fatal("expected closed")
		}
	})
}

func TestD3D11ImmediateWriteDeferredReleaseAndReapOnOwnerEntry(t *testing.T) {
	t.Run("write_buffer_and_write_texture_three_branches_defer_until_waitidle", func(t *testing.T) {
		dev, _ := openTestDeviceOpts(t, OpenOptions{MaxInFlight: 3}, nil)
		// Uniform dynamic writes touch only CPU shadow memory and must not bump lastSubmitSeq.
		ub := dev.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageUniform | webgpu.BufferUsageCopyDestination, Size: 16})
		dev.WriteBuffer(ub, 0, []byte{1, 2, 3, 4})
		dev.mu.Lock()
		ubRes, _ := dev.lookupBufferLocked(ub)
		ubSeq := ubRes.lastSubmitSeq
		dev.mu.Unlock()
		if ubSeq != 0 {
			t.Fatalf("roleUniformDynamic WriteBuffer bumped lastSubmitSeq to %d, want 0", ubSeq)
		}
		dev.ReleaseBuffer(ub)

		// Default buffer WriteBuffer + immediate ReleaseBuffer must defer COM release.
		vb := dev.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageVertex | webgpu.BufferUsageCopyDestination, Size: 16})
		dev.WriteBuffer(vb, 0, []byte{5, 6, 7, 8})
		dev.ReleaseBuffer(vb)

		// WriteTexture Branch 1 (tightly packed single row), Branch 2 (full padded rows), Branch 3 (truncated final row).
		tex1 := dev.CreateTexture(webgpu.TextureDescriptor{
			Usage: webgpu.TextureUsageCopyDestination, Size: webgpu.Extent3D{Width: 4, Height: 1, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatRGBA8Unorm,
		})
		dev.WriteTexture(webgpu.TextureCopy{Texture: tex1}, make([]byte, 16), webgpu.TextureDataLayout{BytesPerRow: 16}, webgpu.Extent3D{Width: 4, Height: 1, DepthOrArrayLayers: 1})
		dev.ReleaseTexture(tex1)

		tex2 := dev.CreateTexture(webgpu.TextureDescriptor{
			Usage: webgpu.TextureUsageCopyDestination, Size: webgpu.Extent3D{Width: 4, Height: 2, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatRGBA8Unorm,
		})
		dev.WriteTexture(webgpu.TextureCopy{Texture: tex2}, make([]byte, 64), webgpu.TextureDataLayout{BytesPerRow: 32}, webgpu.Extent3D{Width: 4, Height: 2, DepthOrArrayLayers: 1})
		dev.ReleaseTexture(tex2)

		tex3 := dev.CreateTexture(webgpu.TextureDescriptor{
			Usage: webgpu.TextureUsageCopyDestination, Size: webgpu.Extent3D{Width: 4, Height: 2, DepthOrArrayLayers: 1}, Format: webgpu.TextureFormatRGBA8Unorm,
		})
		dev.WriteTexture(webgpu.TextureCopy{Texture: tex3}, make([]byte, 32+16), webgpu.TextureDataLayout{BytesPerRow: 32}, webgpu.Extent3D{Width: 4, Height: 2, DepthOrArrayLayers: 1})
		dev.ReleaseTexture(tex3)

		dev.mu.Lock()
		defBefore := len(dev.inFlight.deferred)
		immBefore := dev.immediatePending
		dev.mu.Unlock()
		if !immBefore || defBefore != 4 {
			t.Fatalf("expected immediatePending=true and 4 deferred COM objects (vb+tex1+tex2+tex3), got imm=%v def=%d", immBefore, defBefore)
		}
		dev.WaitIdle()
		dev.mu.Lock()
		defAfter := len(dev.inFlight.deferred)
		dev.mu.Unlock()
		if defAfter != 0 {
			t.Fatalf("deferred COM objects not released after WaitIdle: len=%d", defAfter)
		}
	})

	t.Run("reap_on_release_handle_and_mapread_entry", func(t *testing.T) {
		makeDummy := func(dev *Device) uintptr {
			desc := d3d11BufferDesc{ByteWidth: 64, Usage: d3d11UsageDefault, BindFlags: d3d11BindVertexBuf}
			var ptr uintptr
			if hr := devCreateBuffer(dev.d3dDev, &desc, nil, &ptr); int32(hr) < 0 || ptr == 0 {
				t.Fatalf("devCreateBuffer failed: %#x", hr)
			}
			return ptr
		}
		dev, _ := openTestDeviceOpts(t, OpenOptions{MaxInFlight: 2}, nil)
		c1 := submitEmptyCmd(dev)
		dev.ReleaseCommandBuffer(c1)
		dev.WaitIdle()
		comp := dev.CompletedSeq()

		// 1. Completed deferred item is reaped by ReleaseBuffer(other).
		other := dev.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageVertex | webgpu.BufferUsageCopyDestination, Size: 16})
		dev.mu.Lock()
		dev.inFlight.deferred = append(dev.inFlight.deferred, deferredCOM{ptr: makeDummy(dev), seq: comp})
		dev.inFlight.deferredMinSeq = comp
		dev.mu.Unlock()
		dev.ReleaseBuffer(other)
		dev.mu.Lock()
		if len(dev.inFlight.deferred) != 0 {
			dev.mu.Unlock()
			t.Fatalf("releaseHandle did not reap completed deferred COM: len=%d", len(dev.inFlight.deferred))
		}
		dev.mu.Unlock()

		// 2. Completed deferred item is reaped by MapRead entry.
		rb := dev.CreateBuffer(webgpu.BufferDescriptor{Usage: webgpu.BufferUsageMapRead | webgpu.BufferUsageCopyDestination, Size: 16})
		dev.mu.Lock()
		dev.inFlight.deferred = append(dev.inFlight.deferred, deferredCOM{ptr: makeDummy(dev), seq: comp})
		dev.inFlight.deferredMinSeq = comp
		dev.mu.Unlock()
		dev.MapRead(rb, 0, 0, func(_ []byte, err error) {
			if err != nil {
				t.Fatalf("MapRead err: %v", err)
			}
		})
		dev.mu.Lock()
		if len(dev.inFlight.deferred) != 0 {
			dev.mu.Unlock()
			t.Fatalf("MapRead did not reap completed deferred COM: len=%d", len(dev.inFlight.deferred))
		}
		dev.mu.Unlock()
		dev.ReleaseBuffer(rb)
	})
}
