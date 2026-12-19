package darwin

import (
	"math"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestPresentSlotPoolCapAndSlowPathFallback(t *testing.T) {
	const (
		staticCap = 4
		slowCap   = 3
	)
	var nextHandle atomic.Uintptr
	var blockInits atomic.Int64
	pool := newPresentSlotPool(staticCap, slowCap, func(s *presentSlot) uintptr {
		blockInits.Add(1)
		return nextHandle.Add(1)
	})
	if got := blockInits.Load(); got != staticCap {
		t.Fatalf("initial block inits = %d, want %d", got, staticCap)
	}

	// Nil and zero guards.
	var nilPool *presentSlotPool
	if s := nilPool.acquire(1, 1); s != nil {
		t.Fatalf("nil pool acquire = %v, want nil", s)
	}
	if s := pool.acquire(0, 1); s != nil {
		t.Fatalf("zero windowToken acquire = %v, want nil", s)
	}
	if s := pool.acquire(1, 0); s != nil {
		t.Fatalf("zero frameID acquire = %v, want nil", s)
	}
	if wt, fid := (*presentSlot)(nil).consume(); wt != 0 || fid != 0 {
		t.Fatalf("nil slot consume = (%d, %d), want (0, 0)", wt, fid)
	}

	// 1..cap hit static pre-allocated path.
	acquired := make([]*presentSlot, 0, staticCap+slowCap)
	for i := 0; i < staticCap; i++ {
		s := pool.acquire(uint64(100+i), uint64(i+1))
		if s == nil || s.slow || s.handler == 0 {
			t.Fatalf("slot %d = %+v, want static non-nil slot", i, s)
		}
		acquired = append(acquired, s)
	}
	if pool.slowAllocHits.Load() != 0 || pool.overflowDrops.Load() != 0 {
		t.Fatalf("unexpected slow/drop counts at cap: slow=%d drop=%d", pool.slowAllocHits.Load(), pool.overflowDrops.Load())
	}

	// cap+1 .. cap+slowCap trigger bounded slow path.
	for i := 0; i < slowCap; i++ {
		s := pool.acquire(uint64(200+i), uint64(10+i))
		if s == nil || !s.slow || s.handler == 0 {
			t.Fatalf("slow slot %d = %+v, want slow non-nil slot", i, s)
		}
		acquired = append(acquired, s)
	}
	if pool.slowAllocHits.Load() != slowCap || blockInits.Load() != staticCap+slowCap {
		t.Fatalf("slowAllocHits=%d blockInits=%d, want %d/%d",
			pool.slowAllocHits.Load(), blockInits.Load(), slowCap, staticCap+slowCap)
	}

	// Exceeding staticCap + slowCap degrades gracefully without panic.
	if over := pool.acquire(999, 999); over != nil {
		t.Fatalf("expected nil on cap+slowCap+1 overflow, got %+v", over)
	}
	if pool.overflowDrops.Load() != 1 {
		t.Fatalf("overflowDrops = %d, want 1", pool.overflowDrops.Load())
	}

	// Consume one static slot -> reused without touching slow path.
	wt, fid := acquired[1].consume()
	if wt != 101 || fid != 2 {
		t.Fatalf("consumed static slot = (%d, %d), want (101, 2)", wt, fid)
	}
	reusedStatic := pool.acquire(301, 31)
	if reusedStatic == nil || reusedStatic.slow || pool.slowAllocHits.Load() != slowCap {
		t.Fatalf("expected reused static slot without slow hit, got %+v (slowHits=%d)",
			reusedStatic, pool.slowAllocHits.Load())
	}

	// Consume a slow slot while static slots are all full -> slow slot reused without new block init.
	wt, fid = acquired[staticCap].consume()
	if wt != 200 || fid != 10 {
		t.Fatalf("consumed slow slot = (%d, %d), want (200, 10)", wt, fid)
	}
	reusedSlow := pool.acquire(302, 32)
	if reusedSlow == nil || !reusedSlow.slow || blockInits.Load() != staticCap+slowCap {
		t.Fatalf("expected reused slow slot without allocating new handler, got %+v (inits=%d)",
			reusedSlow, blockInits.Load())
	}
	if wt, fid := reusedStatic.consume(); wt != 301 || fid != 31 {
		t.Fatalf("consumed reused static = (%d, %d), want (301, 31)", wt, fid)
	}
	if wt, fid := reusedSlow.consume(); wt != 302 || fid != 32 {
		t.Fatalf("consumed reused slow = (%d, %d), want (302, 32)", wt, fid)
	}
	for i, s := range acquired {
		if i == 1 || i == staticCap {
			continue
		}
		s.consume()
	}

	zeroCap := newPresentSlotPool(0, 0, nil)
	if s := zeroCap.acquire(1, 1); s != nil || zeroCap.overflowDrops.Load() != 1 {
		t.Fatalf("zeroCap acquire = %+v drops=%d, want nil drops=1", s, zeroCap.overflowDrops.Load())
	}
}

func TestPresentSlotPoolAbortAndReclaimOver96(t *testing.T) {
	pool := newPresentSlotPool(presentSlotStaticCap, presentSlotSlowCap, func(*presentSlot) uintptr { return 1 })
	binder := &layerBinder{windowToken: 17, slots: pool}
	metalLayerPendingBindings.Store(0)
	t.Cleanup(func() { metalLayerPendingBindings.Store(0) })

	// Over 96 aborts (32 static + 64 slow = 96 total) must reclaim slots and not exhaust.
	const abortCount = presentSlotStaticCap + presentSlotSlowCap + 60
	for i := uint64(1); i <= abortCount; i++ {
		binder.PrepareAcquire(i)
		if metalLayerPendingBindings.Load() != 1 {
			t.Fatalf("iter %d: metalLayerPendingBindings = %d, want 1", i, metalLayerPendingBindings.Load())
		}
		fid := binder.takePending()
		if fid != i || metalLayerPendingBindings.Load() != 0 {
			t.Fatalf("iter %d: takePending=%d pendingCount=%d", i, fid, metalLayerPendingBindings.Load())
		}
		drawablePtr := uintptr(0x1000 + i)
		s := pool.acquireDrawable(binder.windowToken, fid, drawablePtr)
		if s == nil {
			t.Fatalf("iter %d: acquireDrawable exhausted at abort #%d", i, i)
		}
		// Abort before Present -> CancelAcquire must return the slot.
		binder.CancelAcquire(fid)
	}
	if pool.overflowDrops.Load() != 0 {
		t.Fatalf("overflowDrops = %d, want 0 after aborts", pool.overflowDrops.Load())
	}
	if pool.cancels.Load() != abortCount {
		t.Fatalf("cancels = %d, want %d", pool.cancels.Load(), abortCount)
	}

	// Next normal submission still succeeds and verifies drawable-pointer matching.
	binder.PrepareAcquire(9001)
	fid := binder.takePending()
	s := pool.acquireDrawable(binder.windowToken, fid, 0xABCD)
	if s == nil {
		t.Fatal("normal submit after >96 aborts failed to acquire slot")
	}
	// Stale callback carrying wrong drawable must not steal the rebound slot.
	if wt, got := s.consumeIfDrawable(0xBEEF); wt != 0 || got != 0 {
		t.Fatalf("mismatched drawable consumed slot: (%d, %d)", wt, got)
	}
	if wt, got := s.consumeIfDrawable(0xABCD); wt != 17 || got != 9001 {
		t.Fatalf("matching drawable consume = (%d, %d), want (17, 9001)", wt, got)
	}

	// CancelAcquire only cancels matching pending submitID (never a newer submitID).
	binder.PrepareAcquire(501)
	binder.PrepareAcquire(502)
	binder.CancelAcquire(501)
	if got := binder.takePending(); got != 502 {
		t.Fatalf("CancelAcquire(501) disturbed newer submitID 502: got %d", got)
	}

	// Stale slots held past staleSlotTimeout are reclaimed even when full.
	small := newPresentSlotPool(2, 0, func(*presentSlot) uintptr { return 1 })
	t0 := int64(time.Second)
	s1 := small.acquireDrawableAt(1, 1, 0x1, t0)
	s2 := small.acquireDrawableAt(1, 2, 0x2, t0)
	if s1 == nil || s2 == nil {
		t.Fatal("expected initial small pool slots")
	}
	tLater := t0 + int64(staleSlotTimeout) + int64(time.Millisecond)
	reclaimed := small.acquireDrawableAt(1, 3, 0x3, tLater)
	if reclaimed == nil || small.staleReclaims.Load() != 1 {
		t.Fatalf("expected stale reclaim on timeout, got %+v reclaims=%d", reclaimed, small.staleReclaims.Load())
	}
	reclaimed.consume()
	small.cancelWindow(1)
}

func TestPresentSlotPoolDefaultCapAndConcurrentRace(t *testing.T) {
	pool := newPresentSlotPool(presentSlotStaticCap, presentSlotSlowCap, func(s *presentSlot) uintptr {
		return 1
	})
	var wg sync.WaitGroup
	var completed atomic.Uint64
	for g := 0; g < 16; g++ {
		wg.Add(1)
		go func(gid uint64) {
			defer wg.Done()
			for i := uint64(1); i <= 400; i++ {
				win := gid + 1
				frame := i
				s := pool.acquire(win, frame)
				if s == nil {
					continue
				}
				gotWin, gotFrame := s.consume()
				if gotWin != win || gotFrame != frame {
					t.Errorf("mismatched consume: got (%d,%d), want (%d,%d)", gotWin, gotFrame, win, frame)
					return
				}
				completed.Add(1)
			}
		}(uint64(g))
	}
	wg.Wait()
	if completed.Load() == 0 {
		t.Fatal("expected concurrent slots to complete")
	}
}

func TestPresentedTimestampConversion(t *testing.T) {
	base := time.Now()
	mediaNow := 12345.678901

	// Positive delta (future scanout +24.5ms) and negative delta (just presented -1.25ms).
	for _, deltaSec := range []float64{0.0245, -0.00125, 0} {
		ts, ok := presentedTimestamp(base, mediaNow, mediaNow+deltaSec)
		if !ok {
			t.Fatalf("delta=%v unexpected failure", deltaSec)
		}
		want := base.Add(time.Duration(math.Round(deltaSec * 1e9)))
		if diff := ts.Sub(want); diff < -time.Microsecond || diff > time.Microsecond {
			t.Fatalf("delta=%v diff=%v > 1us", deltaSec, diff)
		}
	}

	invalid := []struct {
		mediaNow, presented float64
	}{
		{mediaNow, 0},
		{mediaNow, -1},
		{0, mediaNow},
		{mediaNow, math.NaN()},
		{math.NaN(), mediaNow},
		{mediaNow, math.Inf(1)},
		{mediaNow, mediaNow + 15},
		{mediaNow, mediaNow - 15},
	}
	for _, tc := range invalid {
		if ts, ok := presentedTimestamp(base, tc.mediaNow, tc.presented); ok || !ts.IsZero() {
			t.Fatalf("invalid(%v, %v) = (%v, %v), want zero/false", tc.mediaNow, tc.presented, ts, ok)
		}
	}

	// Verify mediaClockConverter calibration, recalibration after simulated sleep, and zero allocs.
	var clk mediaClockConverter
	if ts, ok := clk.convert(base, 100.0, nil); ok || !ts.IsZero() {
		t.Fatalf("nil sampler should return zero/false, got (%v, %v)", ts, ok)
	}
	baseMedia := 5000.0
	t0 := time.Now()
	sampleMedia := func() float64 {
		return baseMedia + time.Since(t0).Seconds()
	}
	clk.ensure(sampleMedia)
	if a := clk.anchor.Load(); a == nil {
		t.Fatal("expected anchor to be calibrated")
	}
	a := clk.anchor.Load()
	nowSample := time.Now()
	targetMedia := a.media + nowSample.Sub(a.host).Seconds() + 0.016
	ts, ok := clk.convert(nowSample, targetMedia, sampleMedia)
	if !ok {
		t.Fatal("expected valid conversion with calibrated anchor")
	}
	if diff := ts.Sub(nowSample.Add(16 * time.Millisecond)); diff < -time.Microsecond || diff > time.Microsecond {
		t.Fatalf("anchor convert diff = %v > 1us", diff)
	}
	// Invalid inputs.
	if ts, ok := clk.convert(nowSample, 0, sampleMedia); ok || !ts.IsZero() {
		t.Fatalf("zero presentedTime should fail, got (%v, %v)", ts, ok)
	}
	if ts, ok := clk.convert(nowSample, a.media+100.0, sampleMedia); ok || !ts.IsZero() {
		t.Fatalf("out-of-range presentedTime should fail after recalibration, got (%v, %v)", ts, ok)
	}
	// Simulated sleep jump triggers recalibration cleanly.
	baseMedia += 5.0
	sleptMedia := baseMedia + time.Since(t0).Seconds()
	if ts, ok := clk.convert(time.Now(), sleptMedia, sampleMedia); !ok || ts.IsZero() {
		t.Fatalf("post-sleep recalibration failed: (%v, %v)", ts, ok)
	}
	postSleepAnchor := clk.anchor.Load()
	steadyNow := time.Now()
	steadyTarget := postSleepAnchor.media + steadyNow.Sub(postSleepAnchor.host).Seconds() + 0.016
	if allocs := testing.AllocsPerRun(100, func() {
		clk.convert(steadyNow, steadyTarget, sampleMedia)
	}); allocs != 0 {
		t.Fatalf("mediaClockConverter.convert steady-state allocs = %v, want 0", allocs)
	}
}

func TestLayerBinderRegistryFeedbackQueueAndZeroAllocs(t *testing.T) {
	var reg layerBinderRegistry
	binder := &layerBinder{windowToken: 7}
	binder.PrepareAcquire(42)
	reg.register(0x12345678, binder)
	if got := reg.lookup(0x12345678); got != binder {
		t.Fatalf("lookup mismatch: %v", got)
	}
	if reg.lookup(0) != nil || reg.lookup(0x9999) != nil {
		t.Fatal("unexpected non-nil lookup")
	}
	if fid := binder.takePending(); fid != 42 || binder.takePending() != 0 {
		t.Fatalf("takePending = %d (second=%d), want 42 then 0", fid, binder.takePending())
	}
	(*layerBinder)(nil).PrepareAcquire(5)
	if (*layerBinder)(nil).takePending() != 0 {
		t.Fatal("nil binder takePending should be 0")
	}

	// Verify feedbackQueue ring -> overflow -> drop and single wake per non-empty batch.
	var q presentationFeedbackQueue
	var wakes atomic.Int64
	wake := func() { wakes.Add(1) }

	totalPushes := feedbackRingCap + feedbackOverflowCap + 10
	for i := 1; i <= totalPushes; i++ {
		q.push(1, platform.PresentationFeedback{FrameID: uint64(i)}, wake)
	}
	if wakes.Load() != 1 {
		t.Fatalf("wakes = %d, want 1 coalesced wake", wakes.Load())
	}
	if q.dropped.Load() != 10 {
		t.Fatalf("dropped = %d, want 10", q.dropped.Load())
	}
	var handled []uint64
	buf := q.drain(nil, func(_ uint64, fb platform.PresentationFeedback) {
		handled = append(handled, fb.FrameID)
	})
	if len(handled) != feedbackRingCap+feedbackOverflowCap {
		t.Fatalf("drained %d items, want %d", len(handled), feedbackRingCap+feedbackOverflowCap)
	}
	// After empty drain, a new push wakes again.
	q.push(1, platform.PresentationFeedback{FrameID: 9999}, wake)
	if wakes.Load() != 2 {
		t.Fatalf("wakes after drain = %d, want 2", wakes.Load())
	}
	buf = q.drain(buf, func(uint64, platform.PresentationFeedback) {})

	// Unregister clears entry; zero pointers are safe no-ops.
	reg.register(0, nil)
	reg.unregister(0)
	reg.unregister(0x12345678)
	if reg.lookup(0x12345678) != nil {
		t.Fatal("lookup after unregister should be nil")
	}

	// Zero-pending fast path & steady-state hot path allocate zero bytes.
	reg.register(0xCAFEBABE, binder)
	pool := newPresentSlotPool(presentSlotStaticCap, presentSlotSlowCap, func(*presentSlot) uintptr { return 1 })
	noopWake := func() {}
	noopHandle := func(uint64, platform.PresentationFeedback) {}
	metalLayerPendingBindings.Store(0)
	allocs := testing.AllocsPerRun(200, func() {
		if metalLayerPendingBindings.Load() != 0 {
			b := reg.lookup(0xCAFEBABE)
			_ = b.takePending()
		}
		b := reg.lookup(0xCAFEBABE)
		b.PrepareAcquire(10)
		fid := b.takePending()
		slot := pool.acquireDrawable(b.windowToken, fid, 0x1234)
		wt, gotFID := slot.consumeIfDrawable(0x1234)
		q.push(wt, platform.PresentationFeedback{FrameID: gotFID}, noopWake)
		buf = q.drain(buf, noopHandle)
	})
	if allocs != 0 {
		t.Fatalf("hot path allocs/run = %v, want 0", allocs)
	}
	zeroPendingAllocs := testing.AllocsPerRun(200, func() {
		if metalLayerPendingBindings.Load() != 0 {
			t.Fatal("unexpected non-zero pending bindings")
		}
	})
	if zeroPendingAllocs != 0 {
		t.Fatalf("zero-pending gate allocs = %v, want 0", zeroPendingAllocs)
	}
}

func TestPresentSlotPoolABAPreventsStaleConsumeAndCancel(t *testing.T) {
	pool := newPresentSlotPool(1, 0, nil)
	s := pool.acquireDrawableAt(11, 101, 0xABCD, 1000)
	if s == nil {
		t.Fatal("initial acquireDrawableAt returned nil")
	}
	// Snapshot generation from initial allocation.
	staleBound := s.stateGen.Load()
	if slotState(staleBound) != slotBound {
		t.Fatalf("slotState = %d, want slotBound", slotState(staleBound))
	}

	// Consume and immediately reacquire the exact same slot with the same
	// drawable/token/frameID: generation must advance so staleBound never matches.
	if wt, fid := s.consumeIfDrawable(0xABCD); wt != 11 || fid != 101 {
		t.Fatalf("consumeIfDrawable = (%d, %d), want (11, 101)", wt, fid)
	}
	s2 := pool.acquireDrawableAt(11, 101, 0xABCD, 2000)
	if s2 != s {
		t.Fatal("expected single static slot reuse")
	}
	curBound := s2.stateGen.Load()
	if curBound == staleBound {
		t.Fatalf("generation failed to advance across free+reacquire: %#x == %#x", curBound, staleBound)
	}

	// Simulate an interrupted stale CAS attempting to claim slotConsuming with
	// the old generation word; it must fail leaving curBound intact.
	if s.stateGen.CompareAndSwap(staleBound, slotWithState(staleBound, slotConsuming)) {
		t.Fatal("stale CAS succeeded across generation boundary (ABA vulnerability)")
	}
	if got := s.stateGen.Load(); got != curBound {
		t.Fatalf("stateGen = %#x, want %#x", got, curBound)
	}

	// Concurrent cancelWindow + reacquire: stale slot pointer / stale generation
	// consume must not touch the newly bound frame, even if the drawable pointer matches.
	pool.cancelWindow(11)
	if got := slotState(s.stateGen.Load()); got != slotFree {
		t.Fatalf("state after cancelWindow = %d, want slotFree", got)
	}
	s3 := pool.acquireDrawableAt(22, 202, 0xABCD, int64(staleSlotTimeout)+3000)
	if s3 != s {
		t.Fatal("expected single static slot reuse after cancelWindow")
	}
	gen3 := s3.stateGen.Load()

	// Stale reclaim check: when acquiredNano is old enough, tryReclaimSlot advances gen
	// and consumes cleanly; verify next acquire sees strictly higher generation.
	busy, ok := pool.tryReclaimSlot(s3, int64(staleSlotTimeout)*3)
	if !ok {
		t.Fatal("expected tryReclaimSlot to succeed on stale slot")
	}
	if slotGen(busy) <= slotGen(gen3) {
		t.Fatalf("reclaimed gen = %d, want > %d", slotGen(busy), slotGen(gen3))
	}
	bindSlot(s3, busy, 33, 303, 0xDCBA, int64(staleSlotTimeout)*4)
	if wt, fid := s3.consumeIfDrawable(0xDCBA); wt != 33 || fid != 303 {
		t.Fatalf("consume after reclaim = (%d, %d), want (33, 303)", wt, fid)
	}
}

func TestDeliverFrameConsumesPendingResetPrediction(t *testing.T) {
	rec := &recorder{}
	a := &app{pasteboardReads: 1}
	w := &window{
		app:                    a,
		h:                      rec,
		pendingResetPrediction: true,
	}

	// While pasteboardReads > 0, deliverFrame returns early and retains pendingResetPrediction.
	w.deliverFrame(platform.FrameInfo{Interval: 16 * time.Millisecond})
	if !w.pendingResetPrediction {
		t.Fatal("pendingResetPrediction cleared while pasteboardReads > 0")
	}
	if rec.frames != 0 {
		t.Fatalf("Frame delivered while pasteboardReads > 0: frames=%d", rec.frames)
	}

	// Once pasteboardReads returns to 0, deliverFrame sets ResetPrediction and clears the flag.
	a.pasteboardReads = 0
	w.deliverFrame(platform.FrameInfo{Interval: 16 * time.Millisecond})
	if w.pendingResetPrediction {
		t.Fatal("pendingResetPrediction not cleared after Frame delivery")
	}
	if rec.frames != 1 || !rec.info.ResetPrediction {
		t.Fatalf("deliverFrame did not forward ResetPrediction: frames=%d info=%+v", rec.frames, rec.info)
	}

	// Subsequent frame delivery leaves ResetPrediction false.
	w.deliverFrame(platform.FrameInfo{Interval: 16 * time.Millisecond})
	if rec.frames != 2 || rec.info.ResetPrediction {
		t.Fatalf("subsequent deliverFrame kept ResetPrediction=true: frames=%d info=%+v", rec.frames, rec.info)
	}
}
