package core

import (
	"math"
	"testing"
)

func TestComputedDiamondGlitchFreeAndCutoff(t *testing.T) {
	t.Parallel()
	app := newApp()
	cx := newCx(app)
	a := NewState(1)
	bRuns, cRuns, dRuns := 0, 0, 0
	b := NewComputed(func(rc ReadContext) int {
		bRuns++
		return a.Get(rc) + 1
	})
	c := NewComputed(func(rc ReadContext) int {
		cRuns++
		return a.Get(rc) * 10
	})
	d := NewComputed(func(rc ReadContext) int {
		dRuns++
		return b.Get(rc) + c.Get(rc)
	})

	// Activate subscription chain via an Effect.
	slot := &componentSlot{}
	seen := make([]int, 0, 4)
	eff := Effect(cx.withScope(slot), func(ecx *Cx) func() {
		seen = append(seen, d.Get(ecx))
		return nil
	})
	slot.commitMount(cx)
	if bRuns != 1 || cRuns != 1 || dRuns != 1 || seen[0] != 12 {
		t.Fatalf("initial: b=%d c=%d d=%d seen=%v", bRuns, cRuns, dRuns, seen)
	}

	a.Set(2)
	app.drainPost()
	if bRuns != 2 || cRuns != 2 || dRuns != 2 || seen[1] != 23 {
		t.Fatalf("after Set(2): b=%d c=%d d=%d seen=%v", bRuns, cRuns, dRuns, seen)
	}
	eff.Dispose()

	// Check -> Clean cutoff when upstream Computed returns equal value.
	flag := NewState(1)
	isPositive := NewComputed(func(rc ReadContext) bool {
		return flag.Get(rc) > 0
	})
	downstreamRuns := 0
	downstream := NewComputed(func(rc ReadContext) int {
		downstreamRuns++
		if isPositive.Get(rc) {
			return 100
		}
		return 0
	})
	if got := downstream.Peek(); got != 100 || downstreamRuns != 1 {
		t.Fatalf("cold Peek = %d runs=%d", got, downstreamRuns)
	}
	flag.Set(99)
	if got := downstream.Peek(); got != 100 || downstreamRuns != 1 {
		t.Fatalf("Check->Clean cutoff failed: got=%d runs=%d", got, downstreamRuns)
	}
	flag.Set(-1)
	if got := downstream.Peek(); got != 0 || downstreamRuns != 2 {
		t.Fatalf("expected recompute after sign flip: got=%d runs=%d", got, downstreamRuns)
	}

	// VerifyReadOnly must not mutate primary cache or attach subscriptions.
	flag.Set(5) // downstream is now stale relative to cached 0
	vrc := &verifyReadContext{app: app}
	if got := downstream.Get(vrc); got != 100 {
		t.Fatalf("verifyReadContext Get = %d, want 100", got)
	}
	if downstream.value != 0 {
		t.Fatalf("verifyReadContext mutated primary cache to %d", downstream.value)
	}
	if isPositive.core.subs.len() != 0 || flag.src.subs.len() != 0 {
		t.Fatalf("cold/verify should leave 0 active upstream subscriptions")
	}

	// Cycle detection.
	var cyc *Computed[int]
	cyc = NewComputed(func(rc ReadContext) int {
		return cyc.Get(rc) + 1
	})
	assertPanics(t, "Computed cycle", func() { _ = cyc.Peek() })

	// Nil constructor guards.
	assertPanics(t, "NewComputed(nil)", func() { NewComputed[int](nil) })
	assertPanics(t, "NewCustomComputed nil fn", func() { NewCustomComputed(func(a, b int) bool { return a == b }, nil) })
	assertPanics(t, "NewCustomComputed nil eq", func() { NewCustomComputed[int](nil, func(ReadContext) int { return 0 }) })
}

func TestComputedAndReadTrackerHotColdAndPanicRecovery(t *testing.T) {
	t.Parallel()
	app := newApp()
	cx := newCx(app)
	s := NewState(1)
	failNext := false
	c := NewComputed(func(rc ReadContext) int {
		v := s.Get(rc)
		if failNext {
			panic("boom")
		}
		return v * 10
	})

	slot := &componentSlot{}
	eff := Effect(cx.withScope(slot), func(ecx *Cx) func() {
		_ = c.Get(ecx)
		return nil
	})
	slot.commitMount(cx)
	if s.src.subs.len() != 1 {
		t.Fatalf("active Computed should attach 1 push edge on State, got %d", s.src.subs.len())
	}

	// Cold unsubscribe leaves zero active push edges on upstream State.
	eff.Dispose()
	if s.src.subs.len() != 0 {
		t.Fatalf("disposing last subscriber must detach upstream edge, got %d", s.src.subs.len())
	}
	s.Set(3)
	if got := c.Peek(); got != 30 {
		t.Fatalf("cold Computed.Peek() = %d, want 30", got)
	}

	// Reactivate 0 -> 1 and verify push works again.
	slot2 := &componentSlot{}
	observed := 0
	eff2 := Effect(cx.withScope(slot2), func(ecx *Cx) func() {
		observed = c.Get(ecx)
		return nil
	})
	slot2.commitMount(cx)
	if s.src.subs.len() != 1 || observed != 30 {
		t.Fatalf("reactivation failed: subs=%d observed=%d", s.src.subs.len(), observed)
	}
	s.Set(4)
	app.drainPost()
	if observed != 40 {
		t.Fatalf("post-reactivation push failed: observed=%d", observed)
	}
	eff2.Dispose()

	// Panic recovery inside Computed must keep state dirty and restore phase/evaluating.
	failNext = true
	s.Set(5)
	assertPanics(t, "Computed callback panic", func() { _ = c.Peek() })
	if app.phase != phaseIdle {
		t.Fatalf("phase leaked after Computed panic: %s", app.phase)
	}
	failNext = false
	if got := c.Peek(); got != 50 {
		t.Fatalf("Computed did not recover after panic: got %d, want 50", got)
	}

	// ReadTracker: union accumulation, Reset preserves version & downstream subs, Hot/Cold, VerifyReadOnly, panic recovery.
	tr := NewReadTracker()
	x := NewState(1)
	y := NewState(10)
	tr.Track(cx, func(rc ReadContext) { _ = x.Get(rc) })
	tr.Track(cx, func(rc ReadContext) { _ = y.Get(rc) })
	v0 := tr.Version(cx)

	// Attach Effect to activate tracker.
	slot3 := &componentSlot{}
	trHits := 0
	eff3 := Effect(cx.withScope(slot3), func(ecx *Cx) func() {
		_ = tr.Version(ecx)
		trHits++
		return nil
	})
	slot3.commitMount(cx)
	if x.src.subs.len() != 1 || y.src.subs.len() != 1 {
		t.Fatalf("active ReadTracker should subscribe both x and y")
	}

	// Delete-only Track(nil) does not drop x or y.
	tr.Track(cx, func(ReadContext) {})
	x.Set(2)
	app.drainPost()
	if trHits != 2 || tr.Version(nil) <= v0 {
		t.Fatalf("ReadTracker lost edge after empty Track: hits=%d", trHits)
	}
	v1 := tr.Version(nil)

	// Reset clears upstream edges but preserves monotonic version and downstream subs.
	tr.Reset()
	if x.src.subs.len() != 0 || y.src.subs.len() != 0 {
		t.Fatalf("Reset must unsubscribe upstream deps: x=%d y=%d", x.src.subs.len(), y.src.subs.len())
	}
	if tr.Version(nil) != v1 || tr.subs.len() != 1 {
		t.Fatalf("Reset must preserve version (%d vs %d) and downstream subs (%d)", tr.Version(nil), v1, tr.subs.len())
	}
	tr.Track(cx, func(rc ReadContext) { _ = x.Get(rc) })
	if x.src.subs.len() != 1 {
		t.Fatalf("Track while active must subscribe new dep")
	}
	eff3.Dispose()
	if x.src.subs.len() != 0 {
		t.Fatalf("deactivating ReadTracker must unsubscribe upstream dep")
	}
	x.Set(3)
	if tr.Version(nil) <= v1 {
		t.Fatalf("cold ReadTracker.Version(nil) did not advance on upstream change")
	}

	// Phase gate and panic recovery inside ReadTracker.Track.
	assertLifecyclePanic(t, "ReadTracker.Track forbidden write", func() {
		tr.Track(cx, func(ReadContext) { x.Set(99) })
	})
	assertLifecyclePanic(t, "ReadTracker.Track forbidden Peek", func() {
		tr.Track(cx, func(ReadContext) { _ = x.Peek() })
	})
	assertPanics(t, "ReadTracker.Track panic recovery", func() {
		tr.Track(cx, func(ReadContext) { panic("track boom") })
	})
	if app.phase != phaseIdle {
		t.Fatalf("phase leaked after ReadTracker.Track panic: %s", app.phase)
	}

	// VerifyReadOnly Track must not mutate deps or attach edges.
	trRO := NewReadTracker()
	z := NewState(7)
	vrc := &verifyReadContext{app: app}
	trRO.Track(vrc, func(rc ReadContext) { _ = z.Get(rc) })
	if len(trRO.deps) != 0 || z.src.subs.len() != 0 {
		t.Fatalf("verifyReadContext Track must not mutate deps or subscribe")
	}

	// ReadTracker.Version(verifyReadContext) covers State, Computed, ReadTracker, and Selector depPeekVersionReadOnly.
	base := NewState(1)
	derived := NewComputed(func(rc ReadContext) int { return base.Get(rc) * 2 })
	inner := NewReadTracker()
	inner.Track(cx, func(rc ReadContext) { _ = base.Get(rc) })
	sel := NewSelector(func(rc ReadContext) int { return base.Get(rc) })
	combo := NewReadTracker()
	combo.Track(cx, func(rc ReadContext) {
		_ = base.Get(rc)
		_ = derived.Get(rc)
		_ = inner.Version(rc)
		_ = sel.Is(rc, 1)
	})
	vBefore := combo.Version(cx)
	if got := combo.Version(&verifyReadContext{app: app}); got != vBefore {
		t.Fatalf("unchanged verifyReadContext Version = %d, want %d", got, vBefore)
	}
	base.Set(2)
	if got := combo.Version(&verifyReadContext{app: app}); got <= vBefore {
		t.Fatalf("stale verifyReadContext Version = %d, want > %d", got, vBefore)
	}
	if derived.value != 2 {
		t.Fatalf("verifyReadContext Version mutated Computed cache to %d", derived.value)
	}
}

func TestSelectorFanoutNaNAndUncomparableError(t *testing.T) {
	t.Parallel()
	app := newApp()
	cx := newCx(app)
	active := NewState(10)
	sel := NewSelector(func(rc ReadContext) int { return active.Get(rc) })

	const totalKeys = 1000
	subs := make([]*testSub, totalKeys)
	keyDeps := make([]depNode, totalKeys)
	for i := range totalKeys {
		subs[i] = &testSub{}
		var rec readRecorder
		subCx := &Cx{app: app, readTarget: &rec}
		_ = sel.Is(subCx, i)
		for _, r := range rec.reads {
			r.dep.depSubscribe(subs[i])
			keyDeps[i] = r.dep
		}
	}

	active.Set(42)
	woken := 0
	for i, s := range subs {
		if s.hits > 0 {
			woken++
			if i != 10 && i != 42 {
				t.Fatalf("unexpected wake for bucket %d", i)
			}
		}
	}
	if woken != 2 {
		t.Fatalf("Selector fanout woke %d buckets, want exactly 2", woken)
	}

	// Batch 42 -> 99 -> 42 must coalesce with zero wakeups.
	for i := range subs {
		subs[i].hits = 0
	}
	app.Batch(func() {
		active.Set(99)
		active.Set(42)
	})
	for i, s := range subs {
		if s.hits != 0 {
			t.Fatalf("Batch coalesced Selector woke bucket %d (%d hits)", i, s.hits)
		}
	}

	// Dispose all Effect/bucket subscriptions to verify full detachBucket cleanup.
	slot := &componentSlot{}
	eff := Effect(cx.withScope(slot), func(ecx *Cx) func() {
		_ = sel.Is(ecx, 42)
		return nil
	})
	slot.commitMount(cx)
	eff.Dispose()
	for i, s := range subs {
		keyDeps[i].depUnsubscribe(s)
	}
	if len(sel.buckets) != 0 || active.src.subs.len() != 0 {
		t.Fatalf("expected full Selector cleanup: buckets=%d upstreamSubs=%d", len(sel.buckets), active.src.subs.len())
	}

	// Float64 Selector: -0.0 normalization, NaN slot with zero map leak, and detach cleanup.
	nan := math.NaN()
	fState := NewState(nan)
	fSel := NewSelector(func(rc ReadContext) float64 { return fState.Get(rc) })
	var fRec readRecorder
	fCx := &Cx{app: app, readTarget: &fRec}
	if !fSel.Is(fCx, nan) {
		t.Fatalf("NaN selector should match NaN")
	}
	if len(fSel.buckets) != 0 {
		t.Fatalf("NaN must never be inserted into map buckets")
	}
	fSub := &testSub{}
	for _, r := range fRec.reads {
		r.dep.depSubscribe(fSub)
	}
	fState.Set(nan)
	if fSub.hits != 0 {
		t.Fatalf("NaN -> NaN should not wake bucket")
	}
	fState.Set(math.Copysign(0, -1))
	if fSub.hits != 1 {
		t.Fatalf("NaN -> -0.0 should wake NaN bucket")
	}
	if !fSel.Is(nil, 0.0) {
		t.Fatalf("-0.0 should match +0.0")
	}
	for _, r := range fRec.reads {
		r.dep.depUnsubscribe(fSub)
	}
	if fSel.nanBucket != nil || fState.src.subs.len() != 0 {
		t.Fatalf("NaN bucket did not detach cleanly")
	}

	// Composite-float Selector with NaN uses specialBuckets and detaches cleanly.
	pState := NewState(idFloatPair{ID: 1, Val: nan})
	pSel := NewSelector(func(rc ReadContext) idFloatPair { return pState.Get(rc) })
	var pRec readRecorder
	pCx := &Cx{app: app, readTarget: &pRec}
	if !pSel.Is(pCx, idFloatPair{ID: 1, Val: nan}) {
		t.Fatalf("composite NaN selector should match equal ID+NaN")
	}
	if len(pSel.buckets) != 0 {
		t.Fatalf("composite NaN must not enter map buckets")
	}
	pSub := &testSub{}
	for _, r := range pRec.reads {
		r.dep.depSubscribe(pSub)
	}
	pState.Set(idFloatPair{ID: 2, Val: nan})
	if pSub.hits != 1 {
		t.Fatalf("composite NaN ID change should wake specialBucket, got %d", pSub.hits)
	}
	for _, r := range pRec.reads {
		r.dep.depUnsubscribe(pSub)
	}
	if len(pSel.specialBuckets) != 0 {
		t.Fatalf("specialBuckets did not detach cleanly")
	}

	// Selector[error]: uncomparable dynamic error never panics.
	errState := NewState[error](uncompErr{[]string{"a"}})
	errSel := NewSelector(func(rc ReadContext) error { return errState.Get(rc) })
	if errSel.Is(cx, uncompErr{[]string{"a"}}) {
		t.Fatalf("uncomparable dynamic error key must return false without panicking")
	}
	errState.Set(compErr{code: 5})
	if !errSel.Is(cx, compErr{code: 5}) {
		t.Fatalf("comparable error key should match")
	}
	assertPanics(t, "NewSelector(nil)", func() { NewSelector[int](nil) })
}
