package core

import "testing"

func TestR6NonLIFONestedCaptureAndBuildBlock(t *testing.T) {
	t.Parallel()
	app := newApp()
	cx := newCx(app)
	s1a := NewState(1)
	s1b := NewState(2)
	_ = s1a.Get(cx)
	_ = s1b.Get(cx)

	// 1. phaseIdle: cParent -> tr.Track(rcOuter, fn) reading rcInner first, then rcOuter.
	tr1 := NewReadTracker()
	cParent1 := NewComputed(func(rcOuter ReadContext) int {
		tr1.Track(rcOuter, func(rcInner ReadContext) {
			_ = s1a.Get(rcInner)
			_ = s1b.Get(rcOuter)
		})
		return int(tr1.Version(rcOuter))
	})
	_ = cParent1.Peek()
	if app.effectivePhase() != phaseIdle || app.computedDepth != 0 {
		t.Fatalf("depth/phase leaked after inner-then-outer Track: phase=%v depth=%d", app.effectivePhase(), app.computedDepth)
	}

	// 2. phaseIdle: reverse order (rcOuter first, then cChild reading rcInner).
	tr2 := NewReadTracker()
	cChild := NewComputed(func(rcInner ReadContext) int { return s1a.Get(rcInner) * 10 })
	cParent2 := NewComputed(func(rcOuter ReadContext) int {
		v := s1b.Get(rcOuter)
		tr2.Track(rcOuter, func(rcInner ReadContext) {
			v += cChild.Get(rcInner)
		})
		return v
	})
	if got := cParent2.Peek(); got != 12 {
		t.Fatalf("reverse nested got %d, want 12", got)
	}
	if app.effectivePhase() != phaseIdle || app.computedDepth != 0 {
		t.Fatalf("depth/phase leaked after outer-then-inner Track: phase=%v depth=%d", app.effectivePhase(), app.computedDepth)
	}

	// 3. Closure capturing rcOuter inside cChild/selChild (inner-before-outer) must not penetrate or wedge App.
	var capturedOuter ReadContext
	cChildCap := NewComputed(func(ReadContext) int {
		return s1a.Get(capturedOuter) + 3
	})
	selChildCap := NewSelector(func(ReadContext) int {
		return s1b.Get(capturedOuter)
	})
	cOuterCap := NewComputed(func(rcOuter ReadContext) int {
		capturedOuter = rcOuter
		sum := cChildCap.Get(rcOuter)
		if selChildCap.Is(rcOuter, 2) {
			sum += 10
		}
		return sum
	})
	if got := cOuterCap.Peek(); got != 14 {
		t.Fatalf("closure-captured nested got %d, want 14", got)
	}
	if app.effectivePhase() != phaseIdle || app.computedDepth != 0 {
		t.Fatalf("depth/phase leaked after closure-captured nested: phase=%v depth=%d", app.effectivePhase(), app.computedDepth)
	}

	// 4. phaseBuild must still block all unbound/nested Peek entries above.
	sLeaf := NewState(5)
	ubC1 := NewComputed(func(rc ReadContext) int {
		t := NewReadTracker()
		t.Track(rc, func(rcInner ReadContext) { _ = sLeaf.Get(rcInner) })
		return int(t.Version(rc))
	})
	ubSel := NewSelector(func(rc ReadContext) int { return sLeaf.Get(rc) })
	_ = ubC1.Peek()
	_ = ubSel.Is(nil, 5)
	_ = sLeaf.Get(cx)

	app.withPhase(phaseBuild, func() {
		assertLifecyclePanic(t, "Build blocks nested Track Computed.Peek", func() { _ = ubC1.Peek() })
		assertLifecyclePanic(t, "Build blocks unbound Selector.Is(nil)", func() { _ = ubSel.Is(nil, 5) })
	})
	if app.effectivePhase() != phaseIdle || app.computedDepth != 0 {
		t.Fatalf("depth/phase leaked after Build blocks: phase=%v depth=%d", app.effectivePhase(), app.computedDepth)
	}
}

func TestR6VerifyReadOnlyInvariantsAndNestedIsolation(t *testing.T) {
	t.Parallel()
	app := newApp()
	cx := newCx(app)
	s1 := NewState(42)
	_ = s1.Get(cx)

	// 1. Orphan Computed hitting phaseVerifyReadOnly mid-way fails fast with zero leak;
	// explicit verifyReadContext enters read-only at entry and still blocks line-2 Peek.
	ubPeekInRO := NewComputed(func(rc ReadContext) int {
		_ = s1.Get(rc)
		return s1.Peek()
	})
	app.withPhase(phaseVerifyReadOnly, func() {
		assertLifecyclePanic(t, "VerifyReadOnly orphan Computed.Peek mid-way inversion", func() {
			_ = ubPeekInRO.Peek()
		})
		assertLifecyclePanic(t, "VerifyReadOnly explicit vrc Computed line-2 Peek", func() {
			_ = ubPeekInRO.Get(&verifyReadContext{app: app})
		})
	})
	if app.effectivePhase() != phaseIdle || app.computedDepth != 0 || ubPeekInRO.core.ownerApp != nil || ubPeekInRO.core.hasValue {
		t.Fatalf("depth/phase/state leaked after line-2 Peek panic: phase=%v depth=%d owner=%p hasValue=%v", app.effectivePhase(), app.computedDepth, ubPeekInRO.core.ownerApp, ubPeekInRO.core.hasValue)
	}

	// 2. Private invariant: verifyReadContext{app: nil} panics across all read-only entrypoints.
	badVRC := &verifyReadContext{}
	c1 := NewComputed(func(rc ReadContext) int { return s1.Get(rc) })
	sel1 := NewSelector(func(rc ReadContext) int { return s1.Get(rc) })
	tr1 := NewReadTracker()
	assertPanics(t, "Computed.Get(vrc app==nil)", func() { _ = c1.Get(badVRC) })
	assertPanics(t, "Selector.Is(vrc app==nil)", func() { _ = sel1.Is(badVRC, 42) })
	assertPanics(t, "ReadTracker.Version(vrc app==nil)", func() { _ = tr1.Version(badVRC) })
	assertPanics(t, "ReadTracker.Track(vrc app==nil)", func() { tr1.Track(badVRC, func(ReadContext) {}) })

	// 3. Nested withPhase(phaseVerifyReadOnly) inside an active writable Computed fails fast
	// without mutating unbound nodes or leaking depth/evaluating; nesting inside an already
	// active VerifyReadOnly scope remains allowed and side-effect-free.
	sUnbound := NewState(7)
	cChild := NewComputed(func(rc ReadContext) int { return sUnbound.Get(rc) + 1 })
	trNested := NewReadTracker()

	cOuter := NewComputed(func(rc ReadContext) int {
		base := s1.Get(rc)
		app.withPhase(phaseVerifyReadOnly, func() {
			_ = sUnbound.Get(rc)
			_ = cChild.Get(rc)
			trNested.Track(rc, func(trc ReadContext) {
				_ = sUnbound.Get(trc)
			})
		})
		return base
	})
	assertLifecyclePanic(t, "nested withPhase(phaseVerifyReadOnly) inside writable Computed", func() {
		_ = cOuter.Get(cx)
	})
	if sUnbound.src.ownerApp != nil || cChild.core.ownerApp != nil || trNested.ownerApp != nil || len(trNested.deps) != 0 {
		t.Fatalf("rejected nested VerifyReadOnly mutated unbound nodes: sUnbound=%p cChild=%p tr=%p/%d",
			sUnbound.src.ownerApp, cChild.core.ownerApp, trNested.ownerApp, len(trNested.deps))
	}
	if app.effectivePhase() != phaseIdle || app.computedDepth != 0 || cOuter.core.evaluating {
		t.Fatalf("depth/phase/evaluating leaked after rejected nested VerifyReadOnly: phase=%v depth=%d eval=%v", app.effectivePhase(), app.computedDepth, cOuter.core.evaluating)
	}
	app.withPhase(phaseVerifyReadOnly, func() {
		app.withPhase(phaseVerifyReadOnly, func() {
			if got := cChild.Get(&verifyReadContext{app: app}); got != 8 {
				t.Fatalf("nested VerifyReadOnly cChild.Get(vrc) = %d, want 8", got)
			}
		})
	})
	if sUnbound.src.ownerApp != nil || cChild.core.ownerApp != nil || app.effectivePhase() != phaseIdle || app.computedDepth != 0 {
		t.Fatalf("outer+inner VerifyReadOnly mutated state or leaked phase/depth")
	}
}

func TestR6NodeAppVsExpectedAppNoBackfill(t *testing.T) {
	t.Parallel()
	app1 := newApp()
	app2 := newApp()
	cx1 := newCx(app1)
	cx2 := newCx(app2)

	s2 := NewState(2)
	sUnbound := NewState(10)
	useUnbound := false
	cMid := NewComputed(func(rc ReadContext) int { return sUnbound.Get(rc) + 1 })
	cTop := NewComputed(func(rc ReadContext) int {
		if useUnbound {
			return cMid.Get(rc)
		}
		return s2.Get(rc)
	})
	// Prime while s2 is unbound so cTop stays unbound.
	if got := cTop.Peek(); got != 2 {
		t.Fatalf("initial cTop.Peek() = %d, want 2", got)
	}
	_ = s2.Get(cx2)
	useUnbound = true
	s2.Set(3)
	// cTop sees nodeApp=app2 from its old dep s2 (passed as expectedApp), then switches to unbound cMid/sUnbound.
	// expectedApp must NOT backfill onto cTop, cMid, or sUnbound.
	if got := cTop.Peek(); got != 11 {
		t.Fatalf("switched cTop.Peek() = %d, want 11", got)
	}
	if cTop.core.ownerApp != nil || cMid.core.ownerApp != nil || sUnbound.src.ownerApp != nil {
		t.Fatalf("expectedApp backfilled ownerApp: cTop=%p cMid=%p sUnbound=%p",
			cTop.core.ownerApp, cMid.core.ownerApp, sUnbound.src.ownerApp)
	}
	// All three can now be cleanly bound into app1.
	if got := cTop.Get(cx1); got != 11 {
		t.Fatalf("cTop.Get(cx1) = %d, want 11", got)
	}
	if cTop.core.ownerApp != app1 || cMid.core.ownerApp != app1 || sUnbound.src.ownerApp != app1 {
		t.Fatalf("failed to bind switched unbound chain to app1")
	}
}

func TestR6SchedulePostIfReadyNoDoubleNoStarvation(t *testing.T) {
	t.Parallel()
	// 1. Batch and withPhase(phaseBuild) with both pendingEffects and pendingSel invoke postHook exactly once.
	app := newApp()
	cx := newCx(app)
	src := NewState(0)
	sel := NewSelector(func(rc ReadContext) int { return src.Get(rc) })
	slot := &componentSlot{}
	Effect(cx.withScope(slot), func(ecx *Cx) func() {
		_ = sel.Is(ecx, 0)
		return nil
	})
	slot.commitMount(cx)
	app.drainPost()

	postCalls := 0
	app.postHook = func() { postCalls++ }
	app.Batch(func() {
		src.Set(1)
		app.post(func() {})
	})
	if postCalls != 1 {
		t.Fatalf("Batch exit with pendingSel+pendingEffects+postQueue called postHook %d times, want 1", postCalls)
	}
	app.drainPost()

	ps := newPropsSlot(0)
	ps.src.ownerApp = app
	psSel := NewSelector(func(rc ReadContext) int { return ps.Get(rc) })
	slot2 := &componentSlot{}
	Effect(cx.withScope(slot2), func(ecx *Cx) func() {
		_ = psSel.Is(ecx, 0)
		return nil
	})
	slot2.commitMount(cx)
	app.drainPost()

	postCalls = 0
	app.withPhase(phaseBuild, func() {
		ps.updateInReconcile(1)
		app.post(func() {})
	})
	if postCalls != 1 {
		t.Fatalf("withPhase(phaseBuild) exit called postHook %d times, want 1", postCalls)
	}
	app.drainPost()

	// 2. ReadTracker.Track(cx, fn) enqueueing an Effect calls postHook exactly once.
	effSrc := NewState(0)
	effSel := NewSelector(func(rc ReadContext) int { return effSrc.Get(rc) })
	slot3 := &componentSlot{}
	Effect(cx.withScope(slot3), func(ecx *Cx) func() {
		_ = effSel.Is(ecx, 0)
		return nil
	})
	slot3.commitMount(cx)
	app.drainPost()
	assertPanics(t, "stage effSel dirty", func() {
		app.Batch(func() {
			effSrc.Set(1)
			panic("stage")
		})
	})
	effSel.sel.queued = false
	app.pendingSel = nil
	app.postScheduled = false
	postCalls = 0
	tr := NewReadTracker()
	tr.Track(cx, func(rc ReadContext) {
		_ = effSel.Is(rc, 1)
	})
	if postCalls != 1 {
		t.Fatalf("ReadTracker.Track(cx) called postHook %d times, want 1", postCalls)
	}
	app.drainPost()

	// 3. Work posted while cOuter.Peek() holds computedDepth > 0 is deferred until depth returns to 0 and never starves.
	ran := false
	postCalls = 0
	cOuter := NewComputed(func(rc ReadContext) int {
		v := src.Get(rc)
		app.post(func() { ran = true })
		if postCalls != 0 {
			t.Fatalf("postHook fired prematurely while computedDepth=%d", app.computedDepth)
		}
		return v
	})
	_ = cOuter.Peek()
	if postCalls != 1 {
		t.Fatalf("deferred post during cOuter.Peek() was starved or double-scheduled: postCalls=%d", postCalls)
	}
	app.drainPost()
	if !ran {
		t.Fatalf("deferred post callback did not execute on drainPost")
	}
}

func TestR6ReadTrackerAtomicityAndPrecheckOrder(t *testing.T) {
	t.Parallel()
	app1 := newApp()
	app2 := newApp()
	cx1 := newCx(app1)
	cx2 := newCx(app2)

	s1 := NewState(1)
	s2 := NewState(2)
	sUnbound := NewState(3)

	// Tracker stays unbound while its existing dep s1 is bound to app1.
	t1 := NewReadTracker()
	t1.Track(nil, func(rc ReadContext) { _ = s1.Get(rc) })
	_ = s1.Get(cx1)
	_ = s2.Get(cx2)

	assertLifecyclePanic(t, "Track(nil) sUnbound then cross-app s2", func() {
		t1.Track(nil, func(rc ReadContext) {
			_ = sUnbound.Get(rc)
			_ = s2.Get(rc)
		})
	})
	if sUnbound.src.ownerApp != nil || t1.ownerApp != nil {
		t.Fatalf("cross-app failure polluted sUnbound (%p) or t1 (%p)", sUnbound.src.ownerApp, t1.ownerApp)
	}

	// Reentrant Track and Build checkPeekAllowed must not bind unbound t1.
	assertPanics(t, "reentrant Track", func() {
		t1.Track(nil, func(ReadContext) {
			t1.Track(nil, func(ReadContext) {})
		})
	})
	if t1.ownerApp != nil {
		t.Fatalf("reentrant Track bound unbound t1 to %p", t1.ownerApp)
	}
	app1.withPhase(phaseBuild, func() {
		assertLifecyclePanic(t, "Track(nil) blocked in Build", func() {
			t1.Track(nil, func(ReadContext) {})
		})
	})
	if t1.ownerApp != nil {
		t.Fatalf("Build-blocked Track bound unbound t1 to %p", t1.ownerApp)
	}
	if app1.effectivePhase() != phaseIdle || app1.computedDepth != 0 {
		t.Fatalf("depth/phase leaked after ReadTracker checks: phase=%v depth=%d", app1.effectivePhase(), app1.computedDepth)
	}
}

func TestR6OrphanClearQueuedMarksResidualSelectorsCheckOnly(t *testing.T) {
	t.Parallel()
	// Fully orphan graph (ownerApp == nil): src -> {selRest, selPanic}.
	// LIFO pops selPanic first; its panic leaves selRest inside localSink until clearQueued() runs.
	src := NewState(0)
	shouldPanic := true
	selRest := NewSelector(func(rc ReadContext) int { return src.Get(rc) })
	downComp := NewComputed(func(rc ReadContext) bool { return selRest.Is(rc, 0) })
	subCtx := &computedContext{}
	if !downComp.Get(subCtx) {
		t.Fatalf("initial downComp should be true")
	}
	downComp.core.depSubscribe(&testSub{})

	selPanic := NewSelector(func(rc ReadContext) int {
		v := src.Get(rc)
		if v == 1 && shouldPanic {
			panic("orphan selector boom")
		}
		return v
	})
	panicCtx := &computedContext{}
	_ = selPanic.Is(panicCtx, 0)
	for _, rec := range panicCtx.recorder.reads {
		rec.dep.depSubscribe(&testSub{})
	}

	assertPanics(t, "orphan notifyPass panic", func() { src.Set(1) })
	if selRest.sel.queued || selPanic.sel.queued {
		t.Fatalf("clearQueued left queued flags set: rest=%v panic=%v", selRest.sel.queued, selPanic.sel.queued)
	}
	if downComp.core.state != computedCheck {
		t.Fatalf("residual orphan selector downstream was not marked computedCheck: got %v", downComp.core.state)
	}

	// Binding into app afterwards must reconcile and observe the latest value with zero glitch.
	shouldPanic = false
	app := newApp()
	if downComp.Get(newCx(app)) {
		t.Fatalf("downComp returned stale true after orphan panic abort + depBind")
	}
}
