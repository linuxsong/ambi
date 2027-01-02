package core

import (
	"math"
	"testing"
)

func TestR4ThreeHopUnboundExpectedAppAndBuildPhaseBlock(t *testing.T) {
	t.Parallel()
	app1 := newApp()
	app2 := newApp()
	cx1 := newCx(app1)
	cx2 := newCx(app2)

	s1 := NewState(10)
	s1b := NewState(20)
	s2 := NewState(99)

	// Case A: Prime 3-hop chain (c3 -> c2 -> c1 -> s2) while s2 is unbound, then bind s2 to app2.
	// Now c1, c2, and c3 all remain unbound (ownerApp == nil) while their leaf points to app2.
	c1 := NewComputed(func(rc ReadContext) int { return s2.Get(rc) + 1 })
	c2 := NewComputed(func(rc ReadContext) int { return c1.Get(rc) + 1 })
	c3 := NewComputed(func(rc ReadContext) int { return c2.Get(rc) + 1 })
	if got := c3.Peek(); got != 102 {
		t.Fatalf("priming c3.Peek() = %d, want 102", got)
	}
	sel3 := NewSelector(func(rc ReadContext) int { return c3.Get(rc) })
	_ = sel3.Is(nil, 102)
	tr3 := NewReadTracker()
	tr3.Track(nil, func(rc ReadContext) { _ = c3.Get(rc) })

	// Bind s1/s1b to app1 and s2 to app2 AFTER priming the 3-hop unbound chains.
	_ = s1.Get(cx1)
	_ = s1b.Get(cx1)
	_ = s2.Get(cx2)

	// Multi-hop unbound chain reading s2 under app2 phaseBuild must be blocked without binding intermediate nodes.
	app2.withPhase(phaseBuild, func() {
		assertLifecyclePanic(t, "3-hop unbound Computed.Peek in app2 Build", func() { _ = c3.Peek() })
		assertLifecyclePanic(t, "unbound Selector.Is(nil) in app2 Build", func() { _ = sel3.Is(nil, 102) })
		assertLifecyclePanic(t, "unbound ReadTracker.Version(nil) in app2 Build", func() { _ = tr3.Version(nil) })
	})
	if c1.core.ownerApp != nil || c2.core.ownerApp != nil || c3.core.ownerApp != nil {
		t.Fatalf("expected 3-hop unbound computed chain to stay unbound after Build block")
	}
	if sel3.sel.core.ownerApp != nil || tr3.ownerApp != nil {
		t.Fatalf("expected unbound Selector and ReadTracker to stay unbound after Build block")
	}

	// Cross-app propagation: unbound outer computed locks onto app1 via s1, then hits 3-hop c3 -> s2.
	useOther := false
	outer := NewComputed(func(rc ReadContext) int {
		if useOther {
			return c3.Get(rc)
		}
		return s1.Get(rc) + s1b.Get(rc)
	})
	if got := outer.Peek(); got != 30 {
		t.Fatalf("multi-dep outer.Peek() false-positive or wrong value: %d", got)
	}
	useOther = true
	s1.Set(11)
	assertLifecyclePanic(t, "outer cross-app into 3-hop c3", func() { _ = outer.Peek() })
	if c1.core.ownerApp != nil || c2.core.ownerApp != nil || c3.core.ownerApp != nil {
		t.Fatalf("cross-app failure polluted 3-hop unbound chain")
	}

	// Unbound 3-hop chain whose ONLY leaf is s2b (bound after priming) switching to s1 must fail via expectedApp.
	s2b := NewState(99)
	switchToApp1 := false
	cSub := NewComputed(func(rc ReadContext) int {
		if switchToApp1 {
			return s1.Get(rc)
		}
		return s2b.Get(rc)
	})
	cMid := NewComputed(func(rc ReadContext) int { return cSub.Get(rc) })
	cTop := NewComputed(func(rc ReadContext) int { return cMid.Get(rc) })
	if got := cTop.Peek(); got != 99 {
		t.Fatalf("cTop.Peek() = %d, want 99", got)
	}
	_ = s2b.Get(cx2)
	switchToApp1 = true
	s2b.Set(100)
	assertLifecyclePanic(t, "3-hop branch switch expectedApp cross-app", func() { _ = cTop.Peek() })
	if cSub.core.ownerApp != nil || cMid.core.ownerApp != nil || cTop.core.ownerApp != nil {
		t.Fatalf("expectedApp failure polluted unbound nodes")
	}
	if app1.phase != phaseIdle || app2.phase != phaseIdle {
		t.Fatalf("phase leaked after cross-app panics: app1=%v app2=%v", app1.phase, app2.phase)
	}

	// ReadTracker.Track invoked from an unbound Computed preserves symmetric phase restoration.
	trFromUnbound := NewReadTracker()
	cTrack := NewComputed(func(rc ReadContext) int {
		trFromUnbound.Track(rc, func(trc ReadContext) {
			_ = s1.Get(trc)
		})
		return int(trFromUnbound.Version(rc))
	})
	_ = cTrack.Peek()
	if app1.phase != phaseIdle {
		t.Fatalf("phase leaked after Track from unbound Computed: %v", app1.phase)
	}
	// Verify cross-app inside Track from unbound Computed fails cleanly without phase leak.
	cTrackBad := NewComputed(func(rc ReadContext) int {
		_ = s1.Get(rc)
		trBad := NewReadTracker()
		trBad.Track(rc, func(trc ReadContext) {
			_ = s2.Get(trc)
		})
		return 0
	})
	assertLifecyclePanic(t, "Track from unbound Computed cross-app", func() { _ = cTrackBad.Peek() })
	if app1.phase != phaseIdle || app2.phase != phaseIdle {
		t.Fatalf("phase leaked after Track cross-app panic: app1=%v app2=%v", app1.phase, app2.phase)
	}
}

func TestR4NoGlitchComputedPeekDuringSelectorFlush(t *testing.T) {
	t.Parallel()
	// Bound app graph: LIFO flushSelectors runs sel2 before sel1; sel2's subscriber calls
	// c1.Peek() while c1 is still computedClean && active (depending on un-reconciled sel1).
	app := newApp()
	cx := newCx(app)
	src := NewState(1)
	_ = src.Get(cx)

	sel1 := NewSelector(func(rc ReadContext) int { return src.Get(rc) })
	c1 := NewComputed(func(rc ReadContext) bool { return sel1.Is(rc, 2) })
	var rC1 readRecorder
	if c1.Get(&Cx{app: app, readTarget: &rC1}) {
		t.Fatalf("initial c1 should be false")
	}
	rC1.reads[0].dep.depSubscribe(&testSub{})

	observedBound := false
	sel2 := NewSelector(func(rc ReadContext) int { return src.Get(rc) })
	var r2 readRecorder
	_ = sel2.Is(&Cx{app: app, readTarget: &r2}, 1)
	r2.reads[0].dep.depSubscribe(&testSub{fn: func(bool) {
		observedBound = c1.Peek()
	}})

	src.Set(2)
	if !observedBound {
		t.Fatalf("bound selector subscriber saw glitchy c1.Peek() == false, want true")
	}

	// Orphan graph: ownerApp == nil never takes the clean/active fast path.
	oSrc := NewState(1)
	oSel1 := NewSelector(func(rc ReadContext) int { return oSrc.Get(rc) })
	oC1 := NewComputed(func(rc ReadContext) bool { return oSel1.Is(rc, 2) })
	oHot := &computedContext{}
	if oC1.Get(oHot) {
		t.Fatalf("initial oC1 should be false")
	}
	for _, rec := range oHot.recorder.reads {
		rec.dep.depSubscribe(&testSub{})
	}
	observedOrphan := false
	oSel2 := NewSelector(func(rc ReadContext) int { return oSrc.Get(rc) })
	oSelCtx := &computedContext{}
	_ = oSel2.Is(oSelCtx, 1)
	for _, rec := range oSelCtx.recorder.reads {
		rec.dep.depSubscribe(&testSub{fn: func(bool) {
			observedOrphan = oC1.Peek()
		}})
	}
	oSrc.Set(2)
	if !observedOrphan {
		t.Fatalf("orphan selector subscriber saw glitchy oC1.Peek() == false, want true")
	}
}

func TestR4ReadTrackerResetRules(t *testing.T) {
	t.Parallel()
	app := newApp()
	cx := newCx(app)
	s := NewState(1)
	_ = s.Get(cx)

	tr := NewReadTracker()
	tr.Track(cx, func(rc ReadContext) { _ = s.Get(rc) })

	// Allowed in Build and Computed phases.
	app.withPhase(phaseBuild, func() {
		tr.Reset()
	})
	tr.Track(cx, func(rc ReadContext) { _ = s.Get(rc) })
	app.withPhase(phaseComputed, func() {
		tr.Reset()
	})

	// Forbidden in VerifyReadOnly for both bound tracker and unbound tracker with bound upstream.
	tr.Track(cx, func(rc ReadContext) { _ = s.Get(rc) })
	app.withPhase(phaseVerifyReadOnly, func() {
		assertLifecyclePanic(t, "bound ReadTracker.Reset in VerifyReadOnly", func() { tr.Reset() })
	})
	ubTr := NewReadTracker()
	ubTr.Track(nil, func(rc ReadContext) { _ = s.Get(rc) })
	app.withPhase(phaseVerifyReadOnly, func() {
		assertLifecyclePanic(t, "unbound ReadTracker.Reset with bound dep in VerifyReadOnly", func() { ubTr.Reset() })
	})

	// Reentrant Reset during Track evaluation must panic.
	assertPanics(t, "reentrant ReadTracker.Reset", func() {
		tr.Track(cx, func(rc ReadContext) {
			_ = s.Get(rc)
			tr.Reset()
		})
	})
}

func TestR4LocalSinkPanicAndUnwindSurvival(t *testing.T) {
	t.Parallel()
	// Exercise all 6 localSink read entries with a panicking selector and a peer Effect.
	entries := []struct {
		name string
	}{
		{"Computed.Get"},
		{"Computed.Peek"},
		{"Selector.Is"},
		{"Selector.Is(nil)"},
		{"ReadTracker.Version(cx)"},
		{"ReadTracker.Version(nil)"},
	}
	for _, tc := range entries {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			app := newApp()
			cx := newCx(app)
			peerSrc := NewState(0)
			peerSel := NewSelector(func(rc ReadContext) int { return peerSrc.Get(rc) })
			peerRuns := 0
			slot := &componentSlot{}
			effH := Effect(cx.withScope(slot), func(ecx *Cx) func() {
				_ = peerSel.Is(ecx, 0)
				peerRuns++
				return nil
			})
			slot.commitMount(cx)
			if peerRuns != 1 {
				t.Fatalf("initial peerRuns = %d, want 1", peerRuns)
			}

			// Stage peerSel as dirty with broadcastKey == 0 without running flushSelectors.
			assertPanics(t, "stage peerSel dirty", func() {
				app.Batch(func() {
					peerSrc.Set(1)
					panic("stage unwind")
				})
			})
			// Drop staged pendingSel entry so localSink in pullWithLocalSink pulls peerSel directly
			// and receives peerEff into localSink.effects before panicking.
			peerSel.sel.queued = false
			app.pendingSel = nil
			app.postScheduled = false

			shouldPanic := true
			boomSel := NewSelector(func(rc ReadContext) int {
				_ = peerSel.Is(rc, 1)
				if shouldPanic {
					panic("boom in localSink")
				}
				return 1
			})

			scheduled := 0
			app.postHook = func() { scheduled++ }

			switch tc.name {
			case "Computed.Get":
				c := NewComputed(func(rc ReadContext) int {
					_ = peerSel.Is(rc, 1)
					if shouldPanic {
						panic("computed get boom")
					}
					return 1
				})
				assertPanics(t, tc.name+" panic", func() { _ = c.Get(cx) })
			case "Computed.Peek":
				c := NewComputed(func(rc ReadContext) int {
					_ = peerSel.Is(rc, 1)
					if shouldPanic {
						panic("computed peek boom")
					}
					return 1
				})
				assertPanics(t, tc.name+" panic", func() { _ = c.Peek() })
			case "Selector.Is":
				assertPanics(t, tc.name+" panic", func() { _ = boomSel.Is(cx, 1) })
			case "Selector.Is(nil)":
				assertPanics(t, tc.name+" panic", func() { _ = boomSel.Is(nil, 1) })
			case "ReadTracker.Version(cx)":
				tr := NewReadTracker()
				shouldPanic = false
				tr.Track(cx, func(rc ReadContext) {
					_ = peerSel.Is(rc, 0)
					_ = boomSel.Is(rc, 0)
				})
				// Restage peerSel dirty with broadcastKey == 0 so tr.Version(cx) pulls peerSel into localSink before boomSel panics.
				peerSel.sel.core.state = computedDirty
				peerSel.broadcastKey = 0
				boomSel.sel.core.state = computedDirty
				tr.state = computedDirty
				shouldPanic = true
				assertPanics(t, tc.name+" panic", func() { _ = tr.Version(cx) })
			case "ReadTracker.Version(nil)":
				tr := NewReadTracker()
				shouldPanic = false
				tr.Track(cx, func(rc ReadContext) {
					_ = peerSel.Is(rc, 0)
					_ = boomSel.Is(rc, 0)
				})
				peerSel.sel.core.state = computedDirty
				peerSel.broadcastKey = 0
				boomSel.sel.core.state = computedDirty
				tr.state = computedDirty
				shouldPanic = true
				assertPanics(t, tc.name+" panic", func() { _ = tr.Version(nil) })
			}

			if scheduled == 0 || len(app.pendingEffects) == 0 {
				t.Fatalf("%s: peer Effect not drained/scheduled on localSink panic (scheduled=%d pending=%d)", tc.name, scheduled, len(app.pendingEffects))
			}
			shouldPanic = false
			app.drainPost()
			if peerRuns != 2 || effH.node.queueKind != effQueueNone {
				t.Fatalf("%s: peer Effect did not run after localSink panic: runs=%d queueKind=%v", tc.name, peerRuns, effH.node.queueKind)
			}
			// Verify subsequent transitions still propagate cleanly.
			peerSrc.Set(0)
			app.drainPost()
			if peerRuns != 3 {
				t.Fatalf("%s: peer Effect deadlocked on subsequent transition: runs=%d, want 3", tc.name, peerRuns)
			}
		})
	}

	// Batch and withPhase panic unwinding must skip user Selector callbacks while keeping work scheduled.
	t.Run("BatchAndWithPhaseUnwindSkipSelector", func(t *testing.T) {
		t.Parallel()
		app := newApp()
		src := NewState(0)
		selCalls := 0
		sel := NewSelector(func(rc ReadContext) int {
			selCalls++
			return src.Get(rc)
		})
		var rec readRecorder
		_ = sel.Is(&Cx{app: app, readTarget: &rec}, 0)
		rec.reads[0].dep.depSubscribe(&testSub{})
		selCalls = 0

		scheduled := 0
		app.postHook = func() { scheduled++ }
		assertPanics(t, "Batch panic", func() {
			app.Batch(func() {
				src.Set(1)
				panic("batch boom")
			})
		})
		if selCalls != 0 || scheduled != 1 || len(app.pendingSel) != 1 {
			t.Fatalf("Batch unwind must skip Selector and schedule pending work: selCalls=%d scheduled=%d pendingSel=%d", selCalls, scheduled, len(app.pendingSel))
		}
		app.drainPost()
		if selCalls != 1 {
			t.Fatalf("Selector did not run on subsequent drainPost: %d", selCalls)
		}

		selCalls = 0
		scheduled = 0
		ps := newPropsSlot(0)
		ps.src.ownerApp = app
		psSel := NewSelector(func(rc ReadContext) int {
			selCalls++
			return ps.Get(rc)
		})
		var psRec readRecorder
		_ = psSel.Is(&Cx{app: app, readTarget: &psRec}, 0)
		psRec.reads[0].dep.depSubscribe(&testSub{})
		selCalls = 0
		assertPanics(t, "withPhase panic", func() {
			app.withPhase(phaseBuild, func() {
				ps.updateInReconcile(2)
				panic("build boom")
			})
		})
		if selCalls != 0 || scheduled != 1 || len(app.pendingSel) != 1 {
			t.Fatalf("withPhase unwind must skip Selector and schedule pending work: selCalls=%d scheduled=%d pendingSel=%d", selCalls, scheduled, len(app.pendingSel))
		}
		app.drainPost()
		if selCalls != 1 {
			t.Fatalf("Selector did not run after withPhase unwind drainPost: %d", selCalls)
		}
	})

	// drainPost panic unwinding preserves remaining postQueue items and non-disposed effects while skipping disposed ones.
	t.Run("DrainPostPreservesRemainingQueueAndEffects", func(t *testing.T) {
		t.Parallel()
		app := newApp()
		cx := newCx(app)
		scheduled := 0
		app.postHook = func() { scheduled++ }

		var postOrder []int
		app.post(func() { panic("post 0 boom") })
		app.post(func() { postOrder = append(postOrder, 1) })
		app.post(func() { postOrder = append(postOrder, 2) })
		scheduled = 0
		assertPanics(t, "drainPost postQueue panic", func() { app.drainPost() })
		if scheduled != 1 {
			t.Fatalf("drainPost must reschedule remaining postQueue items, scheduled=%d", scheduled)
		}
		app.drainPost()
		if len(postOrder) != 2 || postOrder[0] != 1 || postOrder[1] != 2 {
			t.Fatalf("remaining postQueue order = %v, want [1 2]", postOrder)
		}

		var effOrder []int
		var hDisposed EffectHandle
		effSlot := &componentSlot{}
		effCx := cx.withScope(effSlot)
		Effect(effCx, func(*Cx) func() {
			hDisposed.Dispose()
			panic("eff 0 boom")
		})
		Effect(effCx, func(*Cx) func() {
			effOrder = append(effOrder, 1)
			return nil
		})
		hDisposed = Effect(effCx, func(*Cx) func() {
			effOrder = append(effOrder, 2)
			return nil
		})
		effSlot.mounted = true
		for _, eff := range effSlot.effects {
			eff.app = app
			eff.activated = true
			eff.state = computedDirty
			app.enqueueReaction(eff)
		}
		scheduled = 0
		assertPanics(t, "drainPost effect panic", func() { app.drainPost() })
		if scheduled != 1 {
			t.Fatalf("drainPost must reschedule remaining effects, scheduled=%d", scheduled)
		}
		app.drainPost()
		if len(effOrder) != 1 || effOrder[0] != 1 {
			t.Fatalf("remaining effects = %v, want [1] (disposed effect skipped)", effOrder)
		}
		if hDisposed.node.queueKind != effQueueNone {
			t.Fatalf("disposed effect must keep queueKind=effQueueNone after panic recovery")
		}
	})
}

func TestR4EffectCleanupWriteAndPanicSurvival(t *testing.T) {
	t.Parallel()
	app := newApp()
	cx := newCx(app)

	// Cleanup writing the tracked State must not trigger an infinite rerun loop.
	s := NewState(0)
	runs := 0
	slot1 := &componentSlot{}
	Effect(cx.withScope(slot1), func(ecx *Cx) func() {
		v := s.Get(ecx)
		runs++
		return func() {
			if v < 5 {
				s.Set(v + 10)
			}
		}
	})
	slot1.commitMount(cx)
	app.drainPost()
	if runs != 1 {
		t.Fatalf("initial runs = %d, want 1", runs)
	}
	s.Set(1)
	app.drainPost()
	if runs != 2 {
		t.Fatalf("cleanup writing tracked State must not loop: runs=%d, want 2", runs)
	}
	if len(app.errLedger.entries) != 0 {
		t.Fatalf("unexpected diagnostics: %v", app.errLedger.entries)
	}

	// Cleanup panic must preserve all previous dependencies so subsequent state changes still rerun the effect.
	sPanic := NewState(0)
	panicOnCleanup := true
	pRuns := 0
	slot2 := &componentSlot{}
	Effect(cx.withScope(slot2), func(ecx *Cx) func() {
		_ = sPanic.Get(ecx)
		pRuns++
		return func() {
			if panicOnCleanup {
				panicOnCleanup = false
				panic("cleanup boom")
			}
		}
	})
	slot2.commitMount(cx)
	app.drainPost()
	if pRuns != 1 {
		t.Fatalf("initial pRuns = %d, want 1", pRuns)
	}
	sPanic.Set(1)
	assertPanics(t, "cleanup panic", func() { app.drainPost() })
	sPanic.Set(2)
	app.drainPost()
	if pRuns != 2 {
		t.Fatalf("Effect lost dependencies after cleanup panic: pRuns=%d, want 2", pRuns)
	}
}

func TestR4NotifyPassBindAppCrossAppGuard(t *testing.T) {
	t.Parallel()
	app1 := newApp()
	app2 := newApp()
	cx1 := newCx(app1)

	orphan := NewState(0)
	eff1Runs := 0
	slot1 := &componentSlot{}
	effH := Effect(cx1.withScope(slot1), func(*Cx) func() {
		eff1Runs++
		return nil
	})
	slot1.commitMount(cx1)
	app1.drainPost()
	eff1Runs = 0

	// Attach eff1 (app1) and sel2 (app2) directly to an unbound source so notifyPass.bindApp
	// encounters the cross-app conflict during notification fanout.
	sel2 := NewSelector(func(rc ReadContext) int { return orphan.Get(rc) })
	sel2.sel.core.ownerApp = app2
	sel2.sel.activeSubs = 1
	sel2.activeKey = 0
	sel2.broadcastKey = 0
	sel2.hasBroadcast = true
	sel2.sel.core.hasValue = true
	orphan.src.depSubscribe(effH.node)
	orphan.src.depSubscribe(&sel2.sel)

	assertLifecyclePanic(t, "orphan notify crossing app1 and app2", func() { orphan.Set(1) })
	app1.drainPost()
	if eff1Runs != 1 {
		t.Fatalf("app1 Effect should survive cross-app panic on orphan state, got runs=%d", eff1Runs)
	}
	if len(app2.pendingSel) != 0 || len(app2.pendingEffects) != 0 {
		t.Fatalf("app2 polluted by cross-app notify")
	}

	// Verify publishActiveKey calls sink.bindApp BEFORE mutating broadcastKey.
	sel2.activeKey = 1
	pass1 := newNotifyPass(app1)
	assertLifecyclePanic(t, "publishActiveKey cross-app guard", func() {
		sel2.publishActiveKey(&pass1)
	})
	if sel2.broadcastKey != 0 {
		t.Fatalf("sel2 broadcastKey mutated despite cross-app guard: got %d want 0", sel2.broadcastKey)
	}
}

func TestR4InitContextSealedAndRectInsetFinite(t *testing.T) {
	t.Parallel()
	var leaked *InitContext
	m := Mount(func(ic *InitContext) *lifeComp {
		leaked = ic
		return &lifeComp{}
	})
	_ = newComponentSlot(m)
	assertPanics(t, "sealed InitContext Effect(ic, nil)", func() {
		_ = Effect(leaked, nil)
	})
	assertPanics(t, "sealed InitContext Effect(ic, fn)", func() {
		_ = Effect(leaked, func(*Cx) func() { return nil })
	})
	assertPanics(t, "sealed InitContext registerScopeResource", func() {
		leaked.registerScopeResource(&dummyResource{})
	})

	// Non-finite inputs and overflowing Inset results must return zero Rect.
	base := Rect{X: 1, Y: 2, Width: 10, Height: 20}
	cases := []struct {
		name   string
		rect   Rect
		amount float32
	}{
		{"+Inf amount", base, float32(math.Inf(1))},
		{"-Inf amount", base, float32(math.Inf(-1))},
		{"NaN amount", base, float32(math.NaN())},
		{"-MaxFloat32 overflow", base, -math.MaxFloat32},
		{"+Inf rect X", Rect{X: float32(math.Inf(1)), Width: 10, Height: 10}, 1},
		{"-MaxFloat32 position overflow", Rect{X: -math.MaxFloat32, Width: 10, Height: 10}, -1e38},
	}
	for _, tc := range cases {
		if got := tc.rect.Inset(tc.amount); got != (Rect{}) {
			t.Fatalf("%s: Inset(%v) = %+v, want zero Rect", tc.name, tc.amount, got)
		}
	}
}
