package core

import (
	"math"
	"testing"
)

// Covers R2 P0-1: nested unbound Computed and non-idle phase preservation after capturing ownerApp.
func TestR2UnboundComputedPreservesCallerPhase(t *testing.T) {
	t.Parallel()
	app := newApp()
	cx := newCx(app)
	s := NewState(10)
	_ = s.Get(cx)

	child := NewComputed(func(rc ReadContext) int { return s.Get(rc) + 1 })
	parent := NewComputed(func(rc ReadContext) int {
		_ = s.Get(rc)
		_ = child.Get(rc)
		// app.phase must still be phaseComputed here, never reset to phaseIdle.
		s.Set(99)
		return 0
	})
	assertLifecyclePanic(t, "nested unbound Computed write after child bind", func() { _ = parent.Peek() })
	if app.phase != phaseIdle {
		t.Fatalf("app.phase leaked after panic: %s", app.phase)
	}

	// Non-idle phase (phaseStyle) must be preserved when unbound Computed captures app.
	freshChild := NewComputed(func(rc ReadContext) int { return s.Get(rc) * 2 })
	app.withPhase(phaseStyle, func() {
		if got := freshChild.Peek(); got != 20 {
			t.Fatalf("freshChild.Peek() = %d, want 20", got)
		}
		if app.phase != phaseStyle {
			t.Fatalf("app.phase clobbered from phaseStyle to %s", app.phase)
		}
	})
}

// Covers R2 P0-2: both cold->hot Selector broadcastKey desync reproduction paths.
func TestR2SelectorBroadcastKeySyncOnColdToHot(t *testing.T) {
	t.Parallel()
	// Path 1: Effect reads cold Selector then writes upstream State(2), drains, then switches back to 1.
	app1 := newApp()
	cx1 := newCx(app1)
	src := NewState(1)
	sel1 := NewSelector(func(rc ReadContext) int { return src.Get(rc) })
	var obs1 []bool
	flipped := false
	slot1 := &componentSlot{}
	Effect(cx1.withScope(slot1), func(ecx *Cx) func() {
		isOne := sel1.Is(ecx, 1)
		obs1 = append(obs1, isOne)
		if !flipped && isOne {
			flipped = true
			src.Set(2)
		}
		return nil
	})
	slot1.commitMount(cx1)
	app1.drainPost()
	src.Set(1)
	app1.drainPost()
	// Wait: the second run (src=2) sees isOne=false; switching back to src=1 must wake Effect again!
	if len(obs1) != 3 || !obs1[0] || obs1[1] || !obs1[2] {
		t.Fatalf("path 1 observed %v, want [true false true]", obs1)
	}

	// Path 2: cold comp(sel.Is(3)) primed -> cold active.Set(2) -> Effect1(comp) + Effect2(sel.Is(2)) -> active.Set(1).
	app2 := newApp()
	cx2 := newCx(app2)
	active := NewState(3)
	sel2 := NewSelector(func(rc ReadContext) int { return active.Get(rc) })
	comp := NewComputed(func(rc ReadContext) bool { return sel2.Is(rc, 3) })
	if !comp.Peek() {
		t.Fatalf("expected comp initial true")
	}
	active.Set(2)
	slot2 := &componentSlot{}
	eff2Runs := 0
	Effect(cx2.withScope(slot2), func(ecx *Cx) func() {
		_ = comp.Get(ecx)
		return nil
	})
	Effect(cx2.withScope(slot2), func(ecx *Cx) func() {
		_ = sel2.Is(ecx, 2)
		eff2Runs++
		return nil
	})
	slot2.commitMount(cx2)
	if eff2Runs != 1 {
		t.Fatalf("initial eff2Runs=%d, want 1", eff2Runs)
	}
	active.Set(1)
	app2.drainPost()
	if eff2Runs != 2 {
		t.Fatalf("path 2 switching 2->1 failed to wake Effect2: runs=%d, want 2", eff2Runs)
	}
}

// Covers R2 P0-3: Selector.Is must bump bucket.version when updating shared bucket.lastMatch.
func TestR2SelectorSharedBucketVersionBumpNoGlitch(t *testing.T) {
	t.Parallel()
	app := newApp()
	cx := newCx(app)
	active := NewState(1)
	sel := NewSelector(func(rc ReadContext) int { return active.Get(rc) })

	comp2 := NewComputed(func(rc ReadContext) bool { return sel.Is(rc, 1) })
	if !comp2.Peek() {
		t.Fatalf("initial comp2 = false, want true")
	}
	// Keep bucket(1) active so Batch defers reconcile.
	slot := &componentSlot{}
	Effect(cx.withScope(slot), func(ecx *Cx) func() {
		_ = sel.Is(ecx, 1)
		return nil
	})
	slot.commitMount(cx)

	app.Batch(func() {
		active.Set(2)
		if sel.Is(cx, 1) {
			t.Fatalf("sel.Is(cx, 1) inside Batch should report false")
		}
		// Cold reader sharing bucket(1) must observe updated version (false, no glitch).
		if comp2.Peek() {
			t.Fatalf("shared cold comp2 glitched and returned stale true inside Batch")
		}
	})
	app.drainPost()
}

// Covers R2 P0-4: Computed and ReadTracker must not permanently drop updates after peer panic or depth abort.
func TestR2OnInvalidateRecoveryAfterPeerPanic(t *testing.T) {
	t.Parallel()
	// Case A: State -> Computed -> eff2 alongside panicking eff1.
	appA := newApp()
	cxA := newCx(appA)
	sA := NewState(0)
	cA := NewComputed(func(rc ReadContext) int { return sA.Get(rc) * 10 })
	eff2Runs := 0
	slotA := &componentSlot{}
	Effect(cxA.withScope(slotA), func(ecx *Cx) func() {
		if sA.Get(ecx) == 1 {
			panic("peer eff1 boom")
		}
		return nil
	})
	Effect(cxA.withScope(slotA), func(ecx *Cx) func() {
		_ = cA.Get(ecx)
		eff2Runs++
		return nil
	})
	slotA.commitMount(cxA)
	sA.Set(1)
	assertPanics(t, "eff1 panic", func() { appA.drainPost() })
	sA.Set(2)
	appA.drainPost()
	if eff2Runs < 2 {
		t.Fatalf("eff2 permanently silenced after peer panic: runs=%d", eff2Runs)
	}

	// Case B: State -> Computed -> goodSel alongside panicking badSel.
	appB := newApp()
	sB := NewState(0)
	cB := NewComputed(func(rc ReadContext) int { return sB.Get(rc) })
	badSel := NewSelector(func(rc ReadContext) int {
		v := cB.Get(rc)
		if v == 1 {
			panic("badSel boom")
		}
		return v
	})
	goodSel := NewSelector(func(rc ReadContext) int { return cB.Get(rc) })
	var rBad, rGood readRecorder
	_ = badSel.Is(&Cx{app: appB, readTarget: &rBad}, 0)
	_ = goodSel.Is(&Cx{app: appB, readTarget: &rGood}, 0)
	badSub, goodSub := &testSub{}, &testSub{}
	rBad.reads[0].dep.depSubscribe(badSub)
	rGood.reads[0].dep.depSubscribe(goodSub)
	assertPanics(t, "badSel panic", func() { sB.Set(1) })
	sB.Set(2)
	if badSub.hits != 1 || goodSub.hits != 1 {
		t.Fatalf("selectors silenced after panic: bad=%d good=%d", badSub.hits, goodSub.hits)
	}

	// Case C: State -> ReadTracker -> eff with peer panic.
	appC := newApp()
	cxC := newCx(appC)
	sC := NewState(0)
	tr := NewReadTracker()
	tr.Track(cxC, func(rc ReadContext) { _ = sC.Get(rc) })
	trRuns := 0
	slotC := &componentSlot{}
	Effect(cxC.withScope(slotC), func(ecx *Cx) func() {
		if sC.Get(ecx) == 1 {
			panic("tr peer boom")
		}
		return nil
	})
	Effect(cxC.withScope(slotC), func(ecx *Cx) func() {
		_ = tr.Version(ecx)
		trRuns++
		return nil
	})
	slotC.commitMount(cxC)
	sC.Set(1)
	assertPanics(t, "tr peer panic", func() { appC.drainPost() })
	sC.Set(2)
	appC.drainPost()
	if trRuns < 2 {
		t.Fatalf("ReadTracker downstream silenced after peer panic: runs=%d", trRuns)
	}
}

// Covers R2 P0-5: phaseVerifyReadOnly leaves primary caches untouched and returns live read-only values.
func TestR2VerifyReadOnlyNoMutationAndLiveReturn(t *testing.T) {
	t.Parallel()
	app := newApp()
	cx := newCx(app)
	s := NewState(1)
	_ = s.Get(cx)
	staleComp := NewComputed(func(rc ReadContext) int { return s.Get(rc) * 10 })
	if staleComp.Peek() != 10 {
		t.Fatalf("expected 10")
	}
	staleSel := NewSelector(func(rc ReadContext) int { return s.Get(rc) })
	if !staleSel.Is(nil, 1) {
		t.Fatalf("expected sel == 1")
	}
	s.Set(2)

	// Orphan ReadTracker.Track(nil, ...) rejects mid-evaluation VerifyReadOnly inversion.
	tr := NewReadTracker()
	app.withPhase(phaseVerifyReadOnly, func() {
		assertLifecyclePanic(t, "orphan Track(nil) hitting VerifyReadOnly", func() {
			tr.Track(nil, func(rc ReadContext) {
				_ = staleComp.Get(rc)
			})
		})
		// Valid read-only entry via verifyReadContext returns live values without mutating caches.
		tr.Track(&verifyReadContext{app: app}, func(rc ReadContext) {
			if got := staleComp.Get(rc); got != 20 {
				t.Fatalf("staleComp in Track(vrc) RO = %d, want 20", got)
			}
			if !staleSel.Is(rc, 2) {
				t.Fatalf("staleSel in Track(vrc) RO should match 2")
			}
		})
	})
	if staleComp.value != 10 || staleSel.activeKey != 1 || len(tr.deps) != 0 || app.computedDepth != 0 {
		t.Fatalf("VerifyReadOnly mutated caches or leaked depth: comp=%d sel=%d deps=%d depth=%d", staleComp.value, staleSel.activeKey, len(tr.deps), app.computedDepth)
	}

	// Orphan Computed.Peek() and Selector.Is(nil, k) reject mid-evaluation VerifyReadOnly inversion;
	// explicit verifyReadContext and unbound nodes with a bound dependency route read-only at entry.
	ubComp := NewComputed(func(rc ReadContext) int { return s.Get(rc) * 5 })
	ubSel := NewSelector(func(rc ReadContext) int { return s.Get(rc) })
	app.withPhase(phaseVerifyReadOnly, func() {
		assertLifecyclePanic(t, "orphan Computed.Peek() hitting VerifyReadOnly", func() {
			_ = ubComp.Peek()
		})
		assertLifecyclePanic(t, "orphan Selector.Is(nil, 2) hitting VerifyReadOnly", func() {
			_ = ubSel.Is(nil, 2)
		})
		if got := ubComp.Get(&verifyReadContext{app: app}); got != 10 {
			t.Fatalf("orphan Computed.Get(vrc) = %d, want 10", got)
		}
		if !ubSel.Is(&verifyReadContext{app: app}, 2) {
			t.Fatalf("orphan Selector.Is(vrc, 2) = false, want true")
		}
	})
	if ubComp.core.ownerApp != nil || ubComp.core.hasValue || ubComp.core.evaluating || app.computedDepth != 0 {
		t.Fatalf("unbound Computed mutated or leaked during VerifyReadOnly: owner=%v hasValue=%v eval=%v depth=%d", ubComp.core.ownerApp, ubComp.core.hasValue, ubComp.core.evaluating, app.computedDepth)
	}
	if ubSel.sel.core.ownerApp != nil || ubSel.hasBroadcast || ubSel.sel.core.evaluating {
		t.Fatalf("unbound Selector mutated or leaked during VerifyReadOnly")
	}

	// Unbound nodes primed before binding leaf s2 still route read-only cleanly at entry.
	s2 := NewState(2)
	depComp := NewComputed(func(rc ReadContext) int { return s2.Get(rc) * 5 })
	depSel := NewSelector(func(rc ReadContext) int { return s2.Get(rc) })
	_ = depComp.Peek()
	_ = depSel.Is(nil, 2)
	_ = s2.Get(cx)
	s2.Set(4)
	app.withPhase(phaseVerifyReadOnly, func() {
		if got := depComp.Peek(); got != 20 {
			t.Fatalf("dep-bound Computed.Peek() in VerifyReadOnly = %d, want 20", got)
		}
		if !depSel.Is(nil, 4) {
			t.Fatalf("dep-bound Selector.Is(nil, 4) in VerifyReadOnly = false, want true")
		}
	})
	if depComp.core.ownerApp != nil || depComp.value != 10 || depSel.sel.core.ownerApp != nil || depSel.activeKey != 2 {
		t.Fatalf("dep-bound nodes mutated during VerifyReadOnly: comp=%p/%d sel=%p/%d", depComp.core.ownerApp, depComp.value, depSel.sel.core.ownerApp, depSel.activeKey)
	}
}

// Covers R2 P1-1, P1-3, P1-4, and P2 edge cases.
func TestR2ShortCircuitSignbitBatchPanicAndBucketSnapshot(t *testing.T) {
	t.Parallel()
	app := newApp()
	cx := newCx(app)

	// P1-1: Effect conditional guard short-circuits before pulling zombie child dependency.
	item := NewState[*string](nil)
	initName := "alpha"
	item.Set(&initName)
	hasItem := NewComputed(func(rc ReadContext) bool { return item.Get(rc) != nil })
	itemName := NewComputed(func(rc ReadContext) string { return *item.Get(rc) })
	slot := &componentSlot{}
	seenName := ""
	Effect(cx.withScope(slot), func(ecx *Cx) func() {
		if hasItem.Get(ecx) {
			seenName = itemName.Get(ecx)
		} else {
			seenName = "<none>"
		}
		return nil
	})
	slot.commitMount(cx)
	if seenName != "alpha" {
		t.Fatalf("initial seenName = %q, want alpha", seenName)
	}
	item.Set(nil)
	app.drainPost()
	if seenName != "<none>" {
		t.Fatalf("after nil item, seenName = %q, want <none>", seenName)
	}

	// P1-3: math.Signbit confirms -0.0 normalization for named complex64 and complex128.
	negZeroC128 := myComplex128(complex(math.Copysign(0, -1), math.Copysign(0, -1)))
	sC128 := NewState(negZeroC128)
	selC128 := NewSelector(func(rc ReadContext) myComplex128 { return sC128.Get(rc) })
	_ = selC128.Is(nil, myComplex128(0))
	if math.Signbit(real(complex128(selC128.activeKey))) || math.Signbit(imag(complex128(selC128.activeKey))) {
		t.Fatalf("named complex128 activeKey kept negative zero: %v", selC128.activeKey)
	}
	negZeroC64 := myComplex64(complex(float32(math.Copysign(0, -1)), float32(math.Copysign(0, -1))))
	sC64 := NewState(negZeroC64)
	selC64 := NewSelector(func(rc ReadContext) myComplex64 { return sC64.Get(rc) })
	_ = selC64.Is(nil, myComplex64(0))
	if math.Signbit(float64(real(complex64(selC64.activeKey)))) || math.Signbit(float64(imag(complex64(selC64.activeKey)))) {
		t.Fatalf("named complex64 activeKey kept negative zero: %v", selC64.activeKey)
	}

	// P1-4: Batch containing panicking badSel must still schedule peer effA via defer.
	appB := newApp()
	cxB := newCx(appB)
	sGood := NewState(0)
	sBad := NewState(0)
	effARuns := 0
	slotB := &componentSlot{}
	Effect(cxB.withScope(slotB), func(ecx *Cx) func() {
		_ = sGood.Get(ecx)
		effARuns++
		return nil
	})
	slotB.commitMount(cxB)
	badSel := NewSelector(func(rc ReadContext) int {
		v := sBad.Get(rc)
		if v == 1 {
			panic("batch badSel boom")
		}
		return v
	})
	var rBad readRecorder
	_ = badSel.Is(&Cx{app: appB, readTarget: &rBad}, 0)
	rBad.reads[0].dep.depSubscribe(&testSub{})
	scheduled := 0
	appB.postHook = func() { scheduled++ }
	assertPanics(t, "Batch with badSel panic", func() {
		appB.Batch(func() {
			sGood.Set(1)
			sBad.Set(1)
		})
	})
	if scheduled == 0 || !appB.postScheduled {
		t.Fatalf("flushAfterBatch failed to schedule peer effA after panic: scheduled=%d postScheduled=%v", scheduled, appB.postScheduled)
	}
	appB.drainPost()
	if effARuns != 2 {
		t.Fatalf("effA starved after Batch badSel panic: runs=%d, want 2", effARuns)
	}

	// P2-1: notifyBucketForKey snapshot safety with > 4 chained buckets and reentrant unsubscribe.
	appS := newApp()
	sS := NewState(1)
	selS := NewSelector(func(rc ReadContext) int { return sS.Get(rc) })
	_ = selS.Is(nil, 1)
	const nBuckets = 6
	nodes := make([]*selectorKeyNode[int], nBuckets)
	bSubs := make([]*testSub, nBuckets)
	bHits := 0
	for i := range nBuckets {
		idx := i
		nodes[idx] = &selectorKeyNode[int]{parent: selS, key: 1}
		bSubs[idx] = &testSub{fn: func(bool) {
			bHits++
			// Head node is index nBuckets-1 (attachBucket prepends).
			if idx == nBuckets-1 {
				nodes[nBuckets-1].depUnsubscribe(bSubs[nBuckets-1])
				nodes[nBuckets-2].depUnsubscribe(bSubs[nBuckets-2])
			}
		}}
		nodes[idx].depSubscribe(bSubs[idx])
	}
	// Duplicate attachBucket must be idempotent.
	selS.attachBucket(nodes[2])
	sS.Set(2)
	if bHits < nBuckets-1 {
		t.Fatalf("notifyBucketForKey snapshot missed buckets: hits=%d", bHits)
	}
	for i := range nBuckets {
		nodes[i].depUnsubscribe(bSubs[i])
	}
	// Also cover P2-3: commitMount on unmounted slot is ignored.
	slotB.commitUnmount()
	slotB.commitMount(cxB)
	if slotB.mounted {
		t.Fatalf("unmounted slot must not remount")
	}
	// P2: direct depSubscribe on multi-hop cold Computed/ReadTracker hits depIsStale() without prior pull.
	sM := NewState(1)
	cA := NewComputed(func(rc ReadContext) int { return sM.Get(rc) + 1 })
	cB := NewComputed(func(rc ReadContext) int { return cA.Get(rc) + 1 })
	_ = cB.Peek()
	trM := NewReadTracker()
	trM.Track(cx, func(rc ReadContext) { _ = cA.Get(rc) })
	sM.Set(2)
	cB.core.depSubscribe(&testSub{})
	if cB.core.state != computedCheck {
		t.Fatalf("expected cB computedCheck via depIsStale(), got %d", cB.core.state)
	}
	trM.depSubscribe(&testSub{})
	if trM.state != computedCheck {
		t.Fatalf("expected trM computedCheck via depIsStale(), got %d", trM.state)
	}
	_ = appS
}
