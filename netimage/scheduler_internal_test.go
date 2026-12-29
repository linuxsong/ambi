package netimage

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func waitUntil(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("timed out waiting for scheduler condition")
}

func TestSlotSchedulerFairHostSkip(t *testing.T) {
	// maxGlobal=2, maxPerHost=1: when host A holds 1 slot and host B holds 1 slot,
	// a queued host A waiter is skipped when host B releases so a queued host C
	// waiter acquires fairly without head-of-line starvation.
	s := newSlotScheduler(2, 1)
	ctx := t.Context()

	if err := s.acquire(ctx, "https://a.example"); err != nil {
		t.Fatalf("acquire A1 err = %v", err)
	}
	if err := s.acquire(ctx, "https://b.example"); err != nil {
		t.Fatalf("acquire B1 err = %v", err)
	}

	a2Done := make(chan error, 1)
	go func() {
		a2Done <- s.acquire(ctx, "https://a.example")
	}()
	waitUntil(t, func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return len(s.queue) == 1
	})

	c1Done := make(chan error, 1)
	go func() {
		c1Done <- s.acquire(ctx, "https://c.example")
	}()
	waitUntil(t, func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return len(s.queue) == 2
	})

	// Release B1: A is still at per-host cap (1), so C1 must skip A2 and acquire!
	s.release("https://b.example")
	select {
	case err := <-c1Done:
		if err != nil {
			t.Fatalf("C1 acquire err = %v", err)
		}
	case err := <-a2Done:
		t.Fatalf("A2 unfairly acquired before A1 released (err=%v)", err)
	case <-time.After(2 * time.Second):
		t.Fatal("C1 did not acquire after B1 release")
	}

	// Immediately after C1 acquires, A2 must still be waiting and active counts must be exact.
	select {
	case err := <-a2Done:
		t.Fatalf("A2 became ready while A1 still holds per-host slot (err=%v)", err)
	default:
	}
	s.mu.Lock()
	_, bActive := s.activeByHost["https://b.example"]
	if s.activeGlobal != 2 || s.activeByHost["https://a.example"] != 1 || s.activeByHost["https://c.example"] != 1 || bActive || len(s.queue) != 1 {
		t.Fatalf("unexpected state after C1 acquired: global=%d byHost=%v queue=%d", s.activeGlobal, s.activeByHost, len(s.queue))
	}
	s.mu.Unlock()

	// Now release A1 -> A2 acquires.
	s.release("https://a.example")
	if err := <-a2Done; err != nil {
		t.Fatalf("A2 acquire err = %v", err)
	}

	s.release("https://c.example")
	s.release("https://a.example")

	s.mu.Lock()
	if s.activeGlobal != 0 || len(s.activeByHost) != 0 || len(s.queue) != 0 {
		t.Fatalf("dirty state after release: active=%d byHost=%v queue=%d", s.activeGlobal, s.activeByHost, len(s.queue))
	}
	s.mu.Unlock()
}

func TestSlotSchedulerCancelAndGrantRace(t *testing.T) {
	ctx := t.Context()
	s := newSlotScheduler(1, 1)
	if err := s.acquire(ctx, "https://a.example"); err != nil {
		t.Fatalf("acquire 1 err = %v", err)
	}

	// Already canceled context rejected before queuing.
	preCanceled, preCancel := context.WithCancel(ctx)
	preCancel()
	if err := s.acquire(preCanceled, "https://a.example"); !errors.Is(err, context.Canceled) {
		t.Fatalf("pre-canceled acquire err = %v, want context.Canceled", err)
	}

	// Queued waiter canceled while waiting is cleanly removed.
	qCtx, qCancel := context.WithCancel(ctx)
	qErr := make(chan error, 1)
	go func() {
		qErr <- s.acquire(qCtx, "https://a.example")
	}()
	waitUntil(t, func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return len(s.queue) == 1
	})
	qCancel()
	if err := <-qErr; !errors.Is(err, context.Canceled) {
		t.Fatalf("queued cancel err = %v, want context.Canceled", err)
	}

	// Codex P1-1 deterministic race window: waiter transitions Queued -> Granted
	// in releaseLocked, then closeAll() fires before finishGrantedWaiter re-locks.
	// finishGrantedWaiter must detect s.closed, release the granted slot, and return ErrClosed.
	s2 := newSlotScheduler(1, 1)
	if err := s2.acquire(ctx, "https://x.example"); err != nil {
		t.Fatalf("s2 acquire err = %v", err)
	}
	w := &slotWaiter{host: "https://x.example", ch: make(chan struct{})}
	s2.mu.Lock()
	s2.enqueueLocked(w)
	s2.releaseLocked("https://x.example") // grants w and closes w.ch
	if w.state != waiterGranted || s2.activeGlobal != 1 {
		t.Fatalf("expected w granted with activeGlobal=1, got state=%v active=%d", w.state, s2.activeGlobal)
	}
	s2.mu.Unlock()

	s2.closeAll()
	if err := s2.finishGrantedWaiter(ctx, w); !errors.Is(err, ErrClosed) {
		t.Fatalf("finishGrantedWaiter after closeAll err = %v, want ErrClosed", err)
	}
	s2.mu.Lock()
	if s2.activeGlobal != 0 || len(s2.activeByHost) != 0 {
		t.Fatalf("slot leaked after closeAll race: active=%d byHost=%v", s2.activeGlobal, s2.activeByHost)
	}
	s2.mu.Unlock()

	// Also verify canceled ctx winning after waiterGranted in finishCanceledWaiter releases the slot.
	s3 := newSlotScheduler(1, 1)
	if err := s3.acquire(ctx, "https://y.example"); err != nil {
		t.Fatalf("s3 acquire err = %v", err)
	}
	w3 := &slotWaiter{host: "https://y.example", ch: make(chan struct{})}
	c3, cancel3 := context.WithCancel(ctx)
	s3.mu.Lock()
	s3.enqueueLocked(w3)
	s3.releaseLocked("https://y.example")
	s3.mu.Unlock()
	cancel3()
	if err := s3.finishCanceledWaiter(c3, w3); !errors.Is(err, context.Canceled) {
		t.Fatalf("finishCanceledWaiter on granted waiter err = %v, want context.Canceled", err)
	}
	s3.mu.Lock()
	if s3.activeGlobal != 0 || len(s3.activeByHost) != 0 {
		t.Fatalf("slot leaked in finishCanceledWaiter: active=%d byHost=%v", s3.activeGlobal, s3.activeByHost)
	}
	s3.mu.Unlock()

	// removeQueuedLocked edge cases: nil and already-removed return false.
	s.mu.Lock()
	if s.removeQueuedLocked(nil, waiterCanceled) {
		t.Fatal("removeQueuedLocked(nil) = true")
	}
	orphan := &slotWaiter{state: waiterQueued}
	if s.removeQueuedLocked(orphan, waiterCanceled) {
		t.Fatal("removeQueuedLocked(orphan) = true")
	}
	s.mu.Unlock()

	s.release("https://a.example")

	// Concurrent -race stress of acquire/release/cancel.
	sr := newSlotScheduler(2, 1)
	var wg sync.WaitGroup
	for i := range 24 {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			rctx, rcancel := context.WithTimeout(ctx, time.Duration(2+id%5)*time.Millisecond)
			defer rcancel()
			host := "https://h1.example"
			if id%2 == 1 {
				host = "https://h2.example"
			}
			if err := sr.acquire(rctx, host); err == nil {
				time.Sleep(time.Millisecond)
				sr.release(host)
			}
		}(i)
	}
	wg.Wait()
	sr.mu.Lock()
	if sr.activeGlobal != 0 || len(sr.activeByHost) != 0 || len(sr.queue) != 0 {
		t.Fatalf("race stress left dirty state: active=%d byHost=%v queue=%d", sr.activeGlobal, sr.activeByHost, len(sr.queue))
	}
	sr.mu.Unlock()
}

func TestSlotSchedulerCloseAll(t *testing.T) {
	s := newSlotScheduler(1, 0)
	ctx := t.Context()
	if err := s.acquire(ctx, ""); err != nil {
		t.Fatalf("acquire 1 err = %v", err)
	}

	qErr := make(chan error, 1)
	go func() {
		qErr <- s.acquireAfter(ctx, 32<<20, nil)
	}()
	waitUntil(t, func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return len(s.queue) == 1 && s.queuedEncodedBytes == 32<<20
	})

	// Second queued waiter pushes queuedEncodedBytes to 64 MiB -> backpressure engages.
	qErr2 := make(chan error, 1)
	go func() {
		qErr2 <- s.acquireAfter(ctx, 32<<20, nil)
	}()
	waitUntil(t, func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return len(s.queue) == 2 && s.queuedEncodedBytes == 64<<20
	})

	bpErr := make(chan error, 1)
	go func() {
		bpErr <- s.waitBackpressure(ctx)
	}()
	waitUntil(t, func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return len(s.bpQueue) == 1
	})

	// closeAll wakes both slot waiters and backpressure waiters with ErrClosed and zeroes queuedEncodedBytes.
	s.closeAll()
	s.closeAll() // idempotent

	for name, ch := range map[string]chan error{"q1": qErr, "q2": qErr2, "bp": bpErr} {
		if err := <-ch; !errors.Is(err, ErrClosed) {
			t.Fatalf("%s err = %v, want ErrClosed", name, err)
		}
	}

	// Post-close acquires immediately return ErrClosed and still invoke onEnqueued.
	var called atomic.Int32
	if err := s.acquireAfter(ctx, 1024, func() { called.Add(1) }); !errors.Is(err, ErrClosed) {
		t.Fatalf("post-close acquireAfter err = %v, want ErrClosed", err)
	}
	if called.Load() != 1 {
		t.Fatalf("onEnqueued called %d times, want 1", called.Load())
	}
	if err := s.waitBackpressure(ctx); !errors.Is(err, ErrClosed) {
		t.Fatalf("post-close waitBackpressure err = %v, want ErrClosed", err)
	}

	s.release("")
	s.mu.Lock()
	if s.activeGlobal != 0 || s.queuedEncodedBytes != 0 || len(s.queue) != 0 || len(s.bpQueue) != 0 {
		t.Fatalf("dirty state after closeAll: active=%d bytes=%d q=%d bp=%d", s.activeGlobal, s.queuedEncodedBytes, len(s.queue), len(s.bpQueue))
	}
	s.mu.Unlock()
}

func TestDecodeQueueEncodedByteBackpressure(t *testing.T) {
	ctx := t.Context()
	netSched := newSlotScheduler(4, 4)
	decodeSched := newSlotScheduler(1, 0)

	// 1. Nil-safe ReleaseOnce, nil-ctx waitBackpressure, and exact single release across repeated calls.
	var nilLease *netLease
	nilLease.ReleaseOnce()
	(&netLease{}).ReleaseOnce()
	var nilCtx context.Context
	if err := decodeSched.waitBackpressure(nilCtx); err != nil {
		t.Fatalf("waitBackpressure(nil) err = %v", err)
	}

	lease0, err := acquireNetWithBackpressure(ctx, "https://a.example", netSched, decodeSched)
	if err != nil {
		t.Fatalf("initial acquireNetWithBackpressure err = %v", err)
	}
	// Immediate decode grant invokes lease0.ReleaseOnce() exactly once; subsequent ReleaseOnce is no-op.
	if err := decodeSched.acquireAfter(ctx, 32<<20, lease0.ReleaseOnce); err != nil {
		t.Fatalf("immediate acquireAfter err = %v", err)
	}
	lease0.ReleaseOnce()
	netSched.mu.Lock()
	if netSched.activeGlobal != 0 {
		t.Fatalf("netSched.activeGlobal = %d, want 0 after immediate decode handoff", netSched.activeGlobal)
	}
	netSched.mu.Unlock()

	// 2. Single 32 MiB image at queuedEncodedBytes == 0 never deadlocks even when decode is saturated.
	if !decodeSched.allowNewFetch() {
		t.Fatal("allowNewFetch must be true when queuedEncodedBytes == 0")
	}

	// 3. Fill decode queue to 64 MiB - 1 B (still allowed), then +1 B reaches exact 64 MiB (backpressure engages).
	lease1, err := acquireNetWithBackpressure(ctx, "https://a.example", netSched, decodeSched)
	if err != nil {
		t.Fatalf("lease1 err = %v", err)
	}
	q1Done := make(chan error, 1)
	go func() {
		q1Done <- decodeSched.acquireAfter(ctx, maxQueuedEncodedBytes-1, lease1.ReleaseOnce)
	}()
	waitUntil(t, func() bool {
		decodeSched.mu.Lock()
		defer decodeSched.mu.Unlock()
		return decodeSched.queuedEncodedBytes == maxQueuedEncodedBytes-1
	})
	if !decodeSched.allowNewFetch() {
		t.Fatal("64 MiB - 1 B must still allow new fetch")
	}
	// Verify lease1 was released upon enqueuing into decode queue.
	netSched.mu.Lock()
	if netSched.activeGlobal != 0 {
		t.Fatalf("lease1 was not released on enqueue: net active=%d", netSched.activeGlobal)
	}
	netSched.mu.Unlock()

	// Push to 96 MiB (64MiB-1 + 32MiB+1 = 96 MiB) with a cancelable waiter so we can test 96 -> 64 MiB zero thundering herd.
	wHighCtx, wHighCancel := context.WithCancel(ctx)
	qHighDone := make(chan error, 1)
	go func() {
		qHighDone <- decodeSched.acquireAfter(wHighCtx, (32<<20)+1, nil) // nil callback also verifies L1b nil-safety
	}()
	waitUntil(t, func() bool {
		decodeSched.mu.Lock()
		defer decodeSched.mu.Unlock()
		return decodeSched.queuedEncodedBytes == 96<<20
	})
	if decodeSched.allowNewFetch() {
		t.Fatal("96 MiB must engage backpressure")
	}

	// Pre-canceled context returns ctx.Err() immediately under backpressure.
	preCanceled, preCancel := context.WithCancel(ctx)
	preCancel()
	if err := decodeSched.waitBackpressure(preCanceled); !errors.Is(err, context.Canceled) {
		t.Fatalf("waitBackpressure(preCanceled) err = %v, want context.Canceled", err)
	}

	// Add a 1-byte waiter so canceling wHigh drops 96 MiB -> 64 MiB (still >= 64 MiB: must NOT wake bpWaiter!).
	qOneDone := make(chan error, 1)
	go func() {
		qOneDone <- decodeSched.acquireAfter(ctx, 1, nil)
	}()
	waitUntil(t, func() bool {
		decodeSched.mu.Lock()
		defer decodeSched.mu.Unlock()
		return decodeSched.queuedEncodedBytes == (96<<20)+1
	})

	// Waiter blocked on backpressure.
	bpDone := make(chan *netLease, 1)
	bpErr := make(chan error, 1)
	go func() {
		l, err := acquireNetWithBackpressure(ctx, "https://b.example", netSched, decodeSched)
		if err != nil {
			bpErr <- err
			return
		}
		bpDone <- l
	}()
	waitUntil(t, func() bool {
		decodeSched.mu.Lock()
		defer decodeSched.mu.Unlock()
		return len(decodeSched.bpQueue) == 1
	})

	// Cancel wHigh: 96 MiB + 1 -> 64 MiB (still >= 64 MiB), bpQueue must stay asleep (zero thundering herd).
	wHighCancel()
	if err := <-qHighDone; !errors.Is(err, context.Canceled) {
		t.Fatalf("qHighDone err = %v, want context.Canceled", err)
	}
	decodeSched.mu.Lock()
	if decodeSched.queuedEncodedBytes != maxQueuedEncodedBytes || len(decodeSched.bpQueue) != 1 {
		t.Fatalf("high-water cancel woke backpressure prematurely: bytes=%d bpQueue=%d", decodeSched.queuedEncodedBytes, len(decodeSched.bpQueue))
	}
	decodeSched.mu.Unlock()

	// Also verify canceling a backpressure waiter cleans bpQueue cleanly.
	bpCancelCtx, bpCancel := context.WithCancel(ctx)
	bpCancelErr := make(chan error, 1)
	go func() {
		bpCancelErr <- decodeSched.waitBackpressure(bpCancelCtx)
	}()
	waitUntil(t, func() bool {
		decodeSched.mu.Lock()
		defer decodeSched.mu.Unlock()
		return len(decodeSched.bpQueue) == 2
	})
	bpCancel()
	if err := <-bpCancelErr; !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled waitBackpressure err = %v, want context.Canceled", err)
	}

	// Releasing active decode slot hands off to q1 (64 MiB - 1), dropping queuedEncodedBytes to 1 B (< 64 MiB) -> wakes bpDone!
	decodeSched.release("")
	if err := <-q1Done; err != nil {
		t.Fatalf("q1Done err = %v", err)
	}
	select {
	case l := <-bpDone:
		l.ReleaseOnce()
	case err := <-bpErr:
		t.Fatalf("bpErr = %v", err)
	case <-time.After(2 * time.Second):
		t.Fatal("backpressure waiter did not wake after queuedEncodedBytes dropped below 64 MiB")
	}

	// Drain remaining decode waiters.
	decodeSched.release("")
	if err := <-qOneDone; err != nil {
		t.Fatalf("qOneDone err = %v", err)
	}
	decodeSched.release("")

	// 4. Verify acquireNetWithBackpressure propagates netSched.acquire errors and releases net slot if decodeSched closes after net acquire.
	nsClosed := newSlotScheduler(1, 1)
	dsOpen := newSlotScheduler(1, 0)
	nsClosed.closeAll()
	if _, err := acquireNetWithBackpressure(ctx, "https://closed.example", nsClosed, dsOpen); !errors.Is(err, ErrClosed) {
		t.Fatalf("acquireNetWithBackpressure with closed netSched err = %v, want ErrClosed", err)
	}

	ns2 := newSlotScheduler(1, 1)
	ds2 := newSlotScheduler(1, 0)
	if err := ds2.acquire(ctx, ""); err != nil {
		t.Fatalf("ds2 acquire err = %v", err)
	}
	if err := ns2.acquire(ctx, "https://c.example"); err != nil {
		t.Fatalf("ns2 acquire err = %v", err)
	}
	netClosedErr := make(chan error, 1)
	go func() {
		_, err := acquireNetWithBackpressure(ctx, "https://c.example", ns2, ds2)
		netClosedErr <- err
	}()
	waitUntil(t, func() bool {
		ns2.mu.Lock()
		defer ns2.mu.Unlock()
		return len(ns2.queue) == 1
	})
	// Close decodeSched while goroutine is waiting in netSched, then release netSched so it acquires net, sees !allowNewFetch, releases net, loops to waitBackpressure -> ErrClosed!
	ds2.closeAll()
	ns2.release("https://c.example")
	if err := <-netClosedErr; !errors.Is(err, ErrClosed) {
		t.Fatalf("net acquire after decode close err = %v, want ErrClosed", err)
	}
	ns2.mu.Lock()
	if ns2.activeGlobal != 0 || len(ns2.activeByHost) != 0 {
		t.Fatalf("net slot leaked after decode close: active=%d byHost=%v", ns2.activeGlobal, ns2.activeByHost)
	}
	ns2.mu.Unlock()
}
