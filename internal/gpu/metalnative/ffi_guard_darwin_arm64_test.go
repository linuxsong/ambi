//go:build darwin && arm64 && !ios

package metalnative

import (
	"sync/atomic"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestMetalNativeCompletionCallbacksGuardFFIPanics(t *testing.T) {
	t.Run("CmdBufCompleted", func(t *testing.T) {
		id := deviceRegistry.nextID.Add(1)
		d := &Device{
			id:      id,
			epoch:   id,
			closeCh: make(chan struct{}),
		}
		deviceRegistry.mu.Lock()
		deviceRegistry.devices[id] = d
		deviceRegistry.mu.Unlock()
		defer unregisterDevice(id)

		defer platform.ResetProcessFFIFatalForTest()
		g := platform.NewFFIGuard(nil)
		defer g.DisarmWatchdog()
		platform.BeginActiveFFIGuard(g)
		defer platform.EndActiveFFIGuard(g)

		entered := make(chan struct{})
		release := make(chan struct{})
		gate := func(uint64, uint64, uint64, <-chan struct{}) {
			close(entered)
			<-release
			panic("metal-cmdbuf-ffi-boom")
		}
		testCompletionGate.Store(&gate)
		defer testCompletionGate.Store(nil)

		blk := &completionBlockLiteral{devID: id, epoch: id, seq: 1}
		done := make(chan struct{})
		go func() {
			onCmdBufCompleted(blk, 0)
			close(done)
		}()
		<-entered

		// Wait() must NOT return before CatchActiveFFIPanic has latched g.Tripped().
		trippedAtWait := make(chan bool, 1)
		go func() {
			d.activeHandlers.Wait()
			trippedAtWait <- g.Tripped()
		}()
		close(release)
		if !<-trippedAtWait {
			t.Fatal("d.activeHandlers.Wait() returned before CatchActiveFFIPanic latched g.Tripped()")
		}
		<-done

		if !g.Tripped() || g.Fatal().Value != "metal-cmdbuf-ffi-boom" {
			t.Fatalf("onCmdBufCompleted guard fatal = %#v, want metal-cmdbuf-ffi-boom", g.Fatal())
		}
	})

	t.Run("PresentCmdBufCompleted", func(t *testing.T) {
		id := deviceRegistry.nextID.Add(1)
		var msgSendCalls atomic.Int32
		rt := &mtlRuntime{
			selRelease: 0x9999,
			traceMsgSend: func(uintptr) {
				msgSendCalls.Add(1)
			},
		}
		d := &Device{
			id:      id,
			epoch:   id,
			rt:      rt,
			closeCh: make(chan struct{}),
		}
		d.present.init(2)
		d.present.pending = append(d.present.pending, pendingPresent{
			seq:      7,
			drawable: 0x1111,
			cb:       0x2222,
		})
		deviceRegistry.mu.Lock()
		deviceRegistry.devices[id] = d
		deviceRegistry.mu.Unlock()
		defer unregisterDevice(id)

		defer platform.ResetProcessFFIFatalForTest()
		g := platform.NewFFIGuard(nil)
		defer g.DisarmWatchdog()
		platform.BeginActiveFFIGuard(g)
		defer platform.EndActiveFFIGuard(g)

		entered := make(chan struct{})
		release := make(chan struct{})
		testSurfaceHooks.Store(&surfaceTestHooks{
			beforePresentFinish: func() {
				close(entered)
				<-release
				panic("metal-present-ffi-boom")
			},
		})
		defer testSurfaceHooks.Store(nil)

		blk := &completionBlockLiteral{devID: id, epoch: id, seq: 7}
		done := make(chan struct{})
		go func() {
			onPresentCmdBufCompleted(blk, 0)
			close(done)
		}()
		<-entered

		// Both activeHandlers.Wait() and drainPresent(false) must observe g.Tripped() == true on return.
		trippedAtWait := make(chan bool, 1)
		go func() {
			d.activeHandlers.Wait()
			trippedAtWait <- g.Tripped()
		}()
		trippedAtDrain := make(chan bool, 1)
		go func() {
			d.drainPresent(false)
			trippedAtDrain <- g.Tripped()
		}()

		close(release)
		if !<-trippedAtWait {
			t.Fatal("d.activeHandlers.Wait() returned before CatchActiveFFIPanic latched g.Tripped()")
		}
		if !<-trippedAtDrain {
			t.Fatal("d.drainPresent() returned before CatchActiveFFIPanic latched g.Tripped()")
		}
		<-done

		if got := msgSendCalls.Load(); got != 0 {
			t.Fatalf("handlePresentCompletion emitted %d objc_msgSend calls during FFI panic unwind, want 0", got)
		}
		if !g.Tripped() || g.Fatal().Value != "metal-present-ffi-boom" {
			t.Fatalf("onPresentCmdBufCompleted guard fatal = %#v, want metal-present-ffi-boom", g.Fatal())
		}
		d.present.mu.Lock()
		busy := d.present.busyLocked()
		d.present.mu.Unlock()
		if busy {
			t.Fatal("presentTracker remained busy after recovered panic")
		}
	})

	t.Run("TrippedEntryShortCircuitsCmdBufPresentAndDrainReleaseBatch", func(t *testing.T) {
		id := deviceRegistry.nextID.Add(1)
		var msgSendCalls atomic.Int32
		rt := &mtlRuntime{
			selRelease: 0x9999,
			selStatus:  0x8888,
			traceMsgSend: func(uintptr) {
				msgSendCalls.Add(1)
			},
		}
		d := &Device{
			id:      id,
			epoch:   id,
			rt:      rt,
			closeCh: make(chan struct{}),
		}
		d.inFlight.init(2)
		d.present.init(2)
		d.present.pending = append(d.present.pending, pendingPresent{
			seq:      9,
			drawable: 0x1111,
			cb:       0x2222,
		})
		deviceRegistry.mu.Lock()
		deviceRegistry.devices[id] = d
		deviceRegistry.mu.Unlock()
		defer unregisterDevice(id)

		defer platform.ResetProcessFFIFatalForTest()
		g := platform.NewFFIGuard(nil)
		defer g.DisarmWatchdog()
		platform.BeginActiveFFIGuard(g)
		defer platform.EndActiveFFIGuard(g)

		// 1. Mid-callback trip during testCompletionGate skips mtlCmdBuf msgU64 and handleCompletion.
		gate := func(uint64, uint64, uint64, <-chan struct{}) {
			g.Catch("mid-cmdbuf-trip")
		}
		testCompletionGate.Store(&gate)
		defer testCompletionGate.Store(nil)
		onCmdBufCompleted(&completionBlockLiteral{devID: id, epoch: id, seq: 1}, 0xdead)
		testCompletionGate.Store(nil)

		// 2. Pre-tripped entries short-circuit before retainActiveDevice / msgU64.
		onCmdBufCompleted(&completionBlockLiteral{devID: id, epoch: id, seq: 2}, 0xdead)
		onPresentCmdBufCompleted(&completionBlockLiteral{devID: id, epoch: id, seq: 9}, 0xdead)

		// 3. drainCompletedSlots skips releaseBatch when tripped even with non-zero native handles.
		d.inFlight.mu.Lock()
		d.inFlight.slots[0] = inFlightSlot{
			seq:    1,
			done:   true,
			status: mtlCommandBufferStatusCompleted,
			cb:     0x3333,
		}
		d.inFlight.head = 0
		d.inFlight.count = 1
		d.inFlight.mu.Unlock()
		d.drainCompletedSlots()

		if got := msgSendCalls.Load(); got != 0 {
			t.Fatalf("tripped metalnative completion/drain emitted %d objc_msgSend calls, want 0", got)
		}
	})

	t.Run("ForeignFFITripWakeupUnblocksAllWaitersAndSkipsReleaseBatch", func(t *testing.T) {
		id := deviceRegistry.nextID.Add(1)
		var msgSendCalls atomic.Int32
		rt := &mtlRuntime{
			selRelease: 0x9999,
			traceMsgSend: func(uintptr) {
				msgSendCalls.Add(1)
			},
		}
		d := &Device{
			id:      id,
			epoch:   id,
			rt:      rt,
			closeCh: make(chan struct{}),
		}
		d.inFlight.init(1)
		d.present.init(2)
		d.unregisterFFIWakeup = platform.RegisterFFITripWakeup(d.wakeOnFFITrip)
		defer d.unregisterFFIWakeup()

		// Fill inFlight ring to cap=1 and mark present tracker busy so all 4 waiters block.
		d.inFlight.mu.Lock()
		d.inFlight.pushLocked(inFlightSlot{seq: 1, cb: 0x1111})
		d.inFlight.deferred = append(d.inFlight.deferred, deferredObj{seq: 1, obj: 0x2222})
		d.inFlight.mu.Unlock()
		d.present.mu.Lock()
		d.present.pending = append(d.present.pending, pendingPresent{seq: 1, drawable: 0x3333, cb: 0x4444})
		d.present.mu.Unlock()

		defer platform.ResetProcessFFIFatalForTest()
		g := platform.NewFFIGuard(nil)
		defer g.DisarmWatchdog()
		platform.BeginActiveFFIGuard(g)
		defer platform.EndActiveFFIGuard(g)

		ringRes := make(chan bool, 1)
		seqRes := make(chan bool, 1)
		inFlightDone := make(chan struct{})
		presentDone := make(chan struct{})

		go func() { ringRes <- d.waitForRingSlot() }()
		go func() { seqRes <- d.waitForSeq(1) }()
		go func() {
			d.drainInFlight(false)
			close(inFlightDone)
		}()
		go func() {
			d.drainPresent(false)
			close(presentDone)
		}()

		// Give goroutines a moment to enter cond.Wait, then trip from a foreign source with zero Metal callbacks.
		time.Sleep(5 * time.Millisecond)
		start := time.Now()
		g.Catch("foreign-ffi-trip-wake")

		deadline := time.After(50 * time.Millisecond)
		for _, wait := range []struct {
			name string
			fn   func() bool
		}{
			{"waitForRingSlot", func() bool {
				select {
				case ok := <-ringRes:
					if ok {
						t.Errorf("waitForRingSlot returned true after FFI trip")
					}
					return true
				case <-deadline:
					return false
				}
			}},
			{"waitForSeq", func() bool {
				select {
				case ok := <-seqRes:
					if ok {
						t.Errorf("waitForSeq returned true after FFI trip")
					}
					return true
				case <-deadline:
					return false
				}
			}},
			{"drainInFlight", func() bool {
				select {
				case <-inFlightDone:
					return true
				case <-deadline:
					return false
				}
			}},
			{"drainPresent", func() bool {
				select {
				case <-presentDone:
					return true
				case <-deadline:
					return false
				}
			}},
		} {
			if !wait.fn() {
				t.Fatalf("%s did not unblock within 50ms of foreign FFI trip (elapsed %v)", wait.name, time.Since(start))
			}
		}

		// Closing drain paths and flushDeferred(true) must emit zero objc_msgSend releaseBatch once tripped.
		d.flushDeferred(true)
		d.drainInFlight(true)
		d.drainPresent(true)
		if got := msgSendCalls.Load(); got != 0 {
			t.Fatalf("tripped metalnative flush/drain emitted %d objc_msgSend calls, want 0", got)
		}
	})

	t.Run("PresentCmdBufTrippedBeforeStatusOrFinishRecordsNoFaultAndNoRelease", func(t *testing.T) {
		id := deviceRegistry.nextID.Add(1)
		var msgSendCalls atomic.Int32
		rt := &mtlRuntime{
			selRelease: 0x9999,
			selStatus:  0x8888,
			traceMsgSend: func(uintptr) {
				msgSendCalls.Add(1)
			},
		}
		d := &Device{
			id:      id,
			epoch:   id,
			rt:      rt,
			closeCh: make(chan struct{}),
		}
		d.inFlight.init(2)
		d.present.init(2)
		d.present.pending = append(d.present.pending,
			pendingPresent{seq: 11, drawable: 0x1111, cb: 0x2222},
			pendingPresent{seq: 12, drawable: 0x3333, cb: 0x4444},
		)
		deviceRegistry.mu.Lock()
		deviceRegistry.devices[id] = d
		deviceRegistry.mu.Unlock()
		defer unregisterDevice(id)

		defer platform.ResetProcessFFIFatalForTest()
		g := platform.NewFFIGuard(nil)
		defer g.DisarmWatchdog()
		platform.BeginActiveFFIGuard(g)
		defer platform.EndActiveFFIGuard(g)

		// Case A: trip right before handlePresentCompletionCore checks status/fault (e.g. non-panic trip in beforePresentFinish).
		testSurfaceHooks.Store(&surfaceTestHooks{
			beforePresentFinish: func() {
				g.Catch("trip-before-present-status-fault")
			},
		})
		defer testSurfaceHooks.Store(nil)
		onPresentCmdBufCompleted(&completionBlockLiteral{devID: id, epoch: id, seq: 11}, 0)
		testSurfaceHooks.Store(nil)

		if d.isFaulted() {
			t.Fatalf("onPresentCmdBufCompleted recorded spurious fault on tripped guard: %v", d.fault)
		}

		// Case B: already tripped on entry with non-zero mtlCmdBuf: must wake & return before msgU64 and before fault/release.
		onPresentCmdBufCompleted(&completionBlockLiteral{devID: id, epoch: id, seq: 12}, 0xdead)
		if d.isFaulted() {
			t.Fatalf("pre-tripped onPresentCmdBufCompleted recorded spurious fault: %v", d.fault)
		}
		if got := msgSendCalls.Load(); got != 0 {
			t.Fatalf("tripped onPresentCmdBufCompleted emitted %d objc_msgSend calls, want 0", got)
		}
	})
}
