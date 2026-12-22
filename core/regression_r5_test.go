package core

import (
	"math"
	"testing"
)

func TestR5ResolvePullAppAndEvalComputedPhaseApp(t *testing.T) {
	t.Parallel()
	app1 := newApp()
	cx1 := newCx(app1)
	s1 := NewState(10)
	_ = s1.Get(cx1)

	// Cold unbound node pulled directly with expectedApp in VerifyReadOnly fails fast without mutating cache;
	// reading through Cx enters VerifyReadOnly cleanly at the entry boundary.
	cold := NewComputed(func(rc ReadContext) int { return s1.Get(rc) + 1 })
	app1.withPhase(phaseVerifyReadOnly, func() {
		assertLifecyclePanic(t, "cold writable pull in VerifyReadOnly", func() {
			_ = cold.pull(nil, "", app1, nil)
		})
	})
	if cold.core.hasValue || cold.core.ownerApp != nil || app1.computedDepth != 0 {
		t.Fatalf("cold node mutated or leaked depth during VerifyReadOnly pull")
	}
	app1.withPhase(phaseVerifyReadOnly, func() {
		if got := cold.Get(cx1); got != 11 {
			t.Fatalf("cold Get(cx1) in VerifyReadOnly = %d, want 11", got)
		}
	})
	if cold.core.hasValue || cold.core.ownerApp != nil || app1.computedDepth != 0 {
		t.Fatalf("cold node mutated during VerifyReadOnly Get(cx1)")
	}

	// evalComputed with expectedApp pushes phaseComputed so first-line Set/Peek are blocked.
	for _, op := range []string{"Set", "Peek"} {
		cFirstLine := NewComputed(func(ReadContext) int {
			if op == "Set" {
				s1.Set(99)
			} else {
				_ = s1.Peek()
			}
			return 1
		})
		assertLifecyclePanic(t, "evalComputed expectedApp first-line "+op, func() {
			_ = evalComputed(&cFirstLine.core, &cFirstLine.value, cFirstLine.equal, cFirstLine.fn, nil, "", app1, nil)
		})
		if app1.effectivePhase() != phaseIdle || app1.computedDepth != 0 || cFirstLine.core.evaluating {
			t.Fatalf("evalComputed leaked phase (%v) depth (%d) or evaluating (%v) after %s panic", app1.effectivePhase(), app1.computedDepth, cFirstLine.core.evaluating, op)
		}
	}

	// checkPeekAllowed before c.evaluating = true prevents permanent fake-cycle wedge.
	cNoWedge := NewComputed(func(rc ReadContext) int { return s1.Get(rc) + 5 })
	app1.withPhase(phaseBuild, func() {
		assertLifecyclePanic(t, "evalComputed Build Peek block", func() {
			_ = evalComputed(&cNoWedge.core, &cNoWedge.value, cNoWedge.equal, cNoWedge.fn, nil, "Computed.Peek", app1, nil)
		})
	})
	if cNoWedge.core.evaluating {
		t.Fatalf("c.evaluating stayed true after checkPeekAllowed panic")
	}
	if got := cNoWedge.Peek(); got != 15 {
		t.Fatalf("cNoWedge.Peek() after Build block = %d, want 15", got)
	}
}

func TestR5MultiDepPullDynamicExpectedAppAndVerifyReadOnlyOrder(t *testing.T) {
	t.Parallel()
	app1 := newApp()
	app2 := newApp()
	cx1 := newCx(app1)
	cx2 := newCx(app2)
	s1 := NewState(1)
	_ = s1.Get(cx1)
	s2 := NewState(2)
	_ = s2.Get(cx2)

	// Unbound parent depends on two unbound children: c1 dynamically binds to app1, c2 reads app2.
	bindFirst := false
	c1 := NewComputed(func(rc ReadContext) int {
		if bindFirst {
			return s1.Get(rc)
		}
		return 10
	})
	bindSecond := false
	c2 := NewComputed(func(rc ReadContext) int {
		if bindSecond {
			return s2.Get(rc)
		}
		return 20
	})
	cParent := NewComputed(func(rc ReadContext) int {
		return c1.Get(rc) + c2.Get(rc)
	})
	if got := cParent.Peek(); got != 30 {
		t.Fatalf("initial cParent.Peek() = %d, want 30", got)
	}
	// Mark c1 and c2 dirty while keeping cParent unbound so depsChanged iterates both.
	bindFirst = true
	bindSecond = true
	c1.core.state = computedDirty
	c2.core.state = computedDirty
	cParent.core.state = computedCheck
	assertLifecyclePanic(t, "multi-dep dynamic expectedApp cross-app", func() { _ = cParent.Peek() })
	if app1.effectivePhase() != phaseIdle || app1.computedDepth != 0 || app2.effectivePhase() != phaseIdle || app2.computedDepth != 0 {
		t.Fatalf("phase leaked after multi-dep cross-app panic: app1=%v/%d app2=%v/%d", app1.effectivePhase(), app1.computedDepth, app2.effectivePhase(), app2.computedDepth)
	}

	// VerifyReadOnly nested inside phaseBuild/phaseComputed must still block unbound Peek and Track(nil).
	sRO := NewState(7)
	ubC := NewComputed(func(rc ReadContext) int { return sRO.Get(rc) + 1 })
	ubSel := NewSelector[any](func(rc ReadContext) any { return sRO.Get(rc) })
	ubTr := NewReadTracker()
	_ = ubC.Peek()
	_ = ubSel.Is(nil, 7)
	ubTr.Track(nil, func(rc ReadContext) { _ = sRO.Get(rc) })
	_ = sRO.Get(cx1) // bind leaf after priming so intermediates remain unbound

	for _, nested := range []framePhase{phaseBuild, phaseComputed} {
		app1.withPhase(phaseVerifyReadOnly, func() {
			app1.withPhase(nested, func() {
				assertLifecyclePanic(t, "VerifyReadOnly+"+nested.String()+" unbound Computed.Peek", func() { _ = ubC.Peek() })
				assertLifecyclePanic(t, "VerifyReadOnly+"+nested.String()+" unbound ReadTracker.Version(nil)", func() { _ = ubTr.Version(nil) })
				assertLifecyclePanic(t, "VerifyReadOnly+"+nested.String()+" unbound ReadTracker.Track(nil)", func() {
					ubTr.Track(nil, func(rc ReadContext) { _ = sRO.Get(rc) })
				})
				// Uncomparable dynamic key must NOT bypass phaseBuild/phaseComputed check in Selector.Is(nil, key).
				uncomp := []int{1, 2}
				assertLifecyclePanic(t, "VerifyReadOnly+"+nested.String()+" Selector.Is(nil, uncomp)", func() {
					_ = ubSel.Is(nil, uncomp)
				})
			})
		})
	}
}

func TestR5VerifyReadOnlyCachePreCheckTempBindAndTrack(t *testing.T) {
	t.Parallel()
	app1 := newApp()
	app2 := newApp()
	cx1 := newCx(app1)
	cx2 := newCx(app2)
	s1 := NewState(10)
	s2 := NewState(20)

	// Prime unbound nodes with s1 before binding s1 to app1 and s2 to app2.
	ubC := NewComputed(func(rc ReadContext) int { return s1.Get(rc) })
	ubSel := NewSelector(func(rc ReadContext) int { return s1.Get(rc) })
	ubTr := NewReadTracker()
	_ = ubC.Peek()
	_ = ubSel.Is(nil, 10)
	ubTr.Track(nil, func(rc ReadContext) { _ = s1.Get(rc) })
	_ = s1.Get(cx1)
	_ = s2.Get(cx2)

	// Populate vrc1.checks with ubC/ubTr under app1 first, then prove app2 vrc checks BEFORE cache lookup.
	vrc1 := &verifyReadContext{app: app1}
	if got := ubC.Get(vrc1); got != 10 {
		t.Fatalf("ubC.Get(vrc1) = %d, want 10", got)
	}
	if vrc1.app != app1 {
		t.Fatalf("vrc1.app changed unexpectedly: got %p", vrc1.app)
	}
	// Reading app2 state inside a Computed that already resolved ubC via vrcNil must fail cross-app.
	vrcWithCheck := &verifyReadContext{app: app2}
	assertLifecyclePanic(t, "unbound Computed with cached check vs app2 vrc", func() { _ = ubC.Get(vrcWithCheck) })
	assertLifecyclePanic(t, "unbound Selector vs app2 vrc", func() { _ = ubSel.Is(vrcWithCheck, 10) })
	assertLifecyclePanic(t, "unbound ReadTracker vs app2 vrc", func() { _ = ubTr.Version(vrcWithCheck) })
	assertLifecyclePanic(t, "unbound ReadTracker.Track(app2 vrc)", func() {
		ubTr.Track(vrcWithCheck, func(ReadContext) {})
	})
	// Direct cache hit guard: even if vrc2.checks already holds an entry for ubC, owner check runs first.
	preVal := 999
	vrcWithCheck.checks = map[depNode]any{&ubC.core: &preVal}
	assertLifecyclePanic(t, "pre-cached evalReadOnlyWithCache cross-app", func() { _ = ubC.Get(vrcWithCheck) })
	vrcWithCheck.checks = map[depNode]any{ubTr: uint64(999)}
	assertLifecyclePanic(t, "pre-cached depPeekVersionReadOnly cross-app", func() { _ = ubTr.Version(vrcWithCheck) })

	// sourceCore and listDepNode depPeekVersionReadOnly must tolerate nil vrc and guard cross-app vrc.
	_ = s1.src.depPeekVersionReadOnly(nil)
	l1 := NewList(1, 2)
	_ = l1.Len(cx1)
	_ = l1.contentDep.depPeekVersionReadOnly(nil)
	assertLifecyclePanic(t, "sourceCore.depPeekVersionReadOnly cross-app", func() {
		_ = s1.src.depPeekVersionReadOnly(&verifyReadContext{app: app2})
	})
	assertLifecyclePanic(t, "listDepNode.depPeekVersionReadOnly cross-app", func() {
		_ = l1.contentDep.depPeekVersionReadOnly(&verifyReadContext{app: app2})
	})

	// ReadTracker.Track from VerifyReadOnly parentCC must enforce cross-app without partial binding.
	trClean := NewReadTracker()
	parentRO := computedContext{readOnly: true, verifyCtx: &verifyReadContext{app: app1}}
	assertLifecyclePanic(t, "Track from VerifyReadOnly parentCC cross-app", func() {
		trClean.Track(&parentRO, func(rc ReadContext) {
			_ = s2.Get(rc)
		})
	})
	if trClean.ownerApp != nil || len(trClean.deps) != 0 {
		t.Fatalf("failed Track from VerifyReadOnly parentCC mutated tracker")
	}

	// trackFromUnboundComputed must capture parentCC before validateAndBindWithDeps so conflict leaves zero pollution.
	trNoPollute := NewReadTracker()
	parentUnbound := computedContext{expectedApp: app2}
	assertLifecyclePanic(t, "trackFromUnboundComputed expectedApp conflict", func() {
		trNoPollute.Track(&parentUnbound, func(rc ReadContext) {
			_ = s1.Get(rc)
		})
	})
	if trNoPollute.ownerApp != nil || len(trNoPollute.deps) != 0 {
		t.Fatalf("trackFromUnboundComputed half-committed tracker before parentCC.captureApp check")
	}
	if app1.effectivePhase() != phaseIdle || app1.computedDepth != 0 || app2.effectivePhase() != phaseIdle || app2.computedDepth != 0 {
		t.Fatalf("phase leaked after Track tests: app1=%v/%d app2=%v/%d", app1.effectivePhase(), app1.computedDepth, app2.effectivePhase(), app2.computedDepth)
	}
}

func TestR5AbortedSelectorMarksDownstreamCheckOnly(t *testing.T) {
	t.Parallel()
	// 1. Panic inside flushSelectors marks downstream Computed/ReadTracker/Effect computedCheck
	// without re-queueing the panicking Selector or causing glitchy reads.
	app := newApp()
	cx := newCx(app)
	src := NewState(0)
	_ = src.Get(cx)
	shouldPanic := true
	badSel := NewSelector(func(rc ReadContext) int {
		v := src.Get(rc)
		if v == 1 && shouldPanic {
			panic("selector boom in flush")
		}
		return v
	})
	downComp := NewComputed(func(rc ReadContext) bool { return badSel.Is(rc, 0) })
	var rComp readRecorder
	if !downComp.Get(&Cx{app: app, readTarget: &rComp}) {
		t.Fatalf("initial downComp should be true")
	}
	rComp.reads[0].dep.depSubscribe(&testSub{})
	downTr := NewReadTracker()
	downTr.Track(cx, func(rc ReadContext) { _ = badSel.Is(rc, 0) })
	downTr.depSubscribe(&testSub{})
	effRuns := 0
	slot := &componentSlot{}
	effH := Effect(cx.withScope(slot), func(ecx *Cx) func() {
		_ = badSel.Is(ecx, 0)
		effRuns++
		return nil
	})
	slot.commitMount(cx)

	assertPanics(t, "flushSelectors panic", func() { src.Set(1) })
	if len(app.pendingSel) != 0 {
		t.Fatalf("panicking selector must not be re-enqueued into pendingSel, got %d", len(app.pendingSel))
	}
	if downComp.core.state != computedCheck || downTr.state != computedCheck || effH.node.state != computedCheck {
		t.Fatalf("downstream nodes not marked computedCheck: comp=%v tr=%v eff=%v", downComp.core.state, downTr.state, effH.node.state)
	}
	// Subsequent drainPost must NOT re-run the crashed selector.
	app.drainPost()
	// Once recovered, pulling downComp must observe the updated value with zero glitch.
	shouldPanic = false
	if downComp.Peek() {
		t.Fatalf("downComp.Peek() returned stale true after selector panic abort")
	}
	if effRuns < 1 {
		t.Fatalf("unexpected effRuns=%d", effRuns)
	}

	// 2. publishActiveKey half-way panic (state is already computedClean) still marks downstream computedCheck.
	appA := newApp()
	appB := newApp()
	selCross := NewSelector(func(rc ReadContext) int { return 1 })
	selCross.sel.core.ownerApp = appB
	selCross.sel.core.state = computedClean
	selCross.sel.core.hasValue = true
	selCross.sel.activeSubs = 1
	selCross.activeKey = 2
	selCross.broadcastKey = 1
	selCross.hasBroadcast = true
	downCross := NewComputed(func(rc ReadContext) bool { return selCross.Is(rc, 1) })
	downCross.core.state = computedClean
	bNode := &selectorKeyNode[int]{parent: selCross, key: 1, attached: true}
	bNode.subs.add(&downCross.core)
	selCross.buckets = map[int]*selectorKeyNode[int]{1: bNode}
	passA := newNotifyPass(appA)
	passA.inlineSels[0] = &selCross.sel
	passA.selCount = 1
	selCross.sel.reconcileFn = func(pass *notifyPass, markSeen map[subscriber]struct{}) {
		if pass == nil {
			selCross.markBucketsCheckOnly(markSeen)
			return
		}
		selCross.publishActiveKey(pass)
	}
	assertLifecyclePanic(t, "publishActiveKey cross-app panic", func() { passA.flushSelectors() })
	if downCross.core.state != computedCheck {
		t.Fatalf("publishActiveKey panic must mark downstream computedCheck, got %v", downCross.core.state)
	}

	// 3. Nested Selector cycle and specialBuckets/nanBucket marking must not stack overflow.
	type pairF struct {
		id int
		v  float64
	}
	nan := math.NaN()
	selCycleA := NewSelector(func(ReadContext) float64 { return nan })
	selCycleB := NewSelector(func(ReadContext) pairF { return pairF{id: 1, v: nan} })
	nanKey := &selectorKeyNode[float64]{parent: selCycleA, key: nan, special: true, attached: true}
	nanKey.subs.add(&selCycleB.sel)
	selCycleA.nanBucket = nanKey
	specKey := &selectorKeyNode[pairF]{parent: selCycleB, key: pairF{id: 1, v: nan}, special: true, attached: true}
	specKey.subs.add(&selCycleA.sel)
	downLeaf := &computedCore{state: computedClean}
	specKey.subs.add(downLeaf)
	selCycleB.specialBuckets = []*selectorKeyNode[pairF]{specKey}
	selCycleA.sel.core.state = computedClean
	selCycleB.sel.core.state = computedClean
	selCycleA.sel.markSubsCheckOnly(nil)
	if selCycleB.sel.core.state != computedCheck || downLeaf.state != computedCheck {
		t.Fatalf("nested selector cycle mark failed: selB=%v leaf=%v", selCycleB.sel.core.state, downLeaf.state)
	}

	// 4. maxEffectFlushDepth clearing pendingSel marks downstream computedCheck using shared seen map.
	appDepth := newApp()
	selDepth := NewSelector(func(ReadContext) int { return 0 })
	leafDepth := &computedCore{state: computedClean}
	depthBucket := &selectorKeyNode[int]{parent: selDepth, key: 0, attached: true}
	depthBucket.subs.add(leafDepth)
	selDepth.buckets = map[int]*selectorKeyNode[int]{0: depthBucket}
	selDepth.sel.queued = false
	sDepth := NewState(0)
	_ = sDepth.Get(newCx(appDepth))
	depthSlot := &componentSlot{}
	depthEff := Effect(newCx(appDepth).withScope(depthSlot), func(ecx *Cx) func() {
		v := sDepth.Get(ecx)
		if v <= maxEffectFlushDepth+2 {
			sDepth.Set(v + 1)
		}
		if v == maxEffectFlushDepth {
			selDepth.sel.queued = true
			appDepth.pendingSel = append(appDepth.pendingSel, &selDepth.sel)
		}
		return nil
	})
	depthSlot.commitMount(newCx(appDepth))
	appDepth.drainPost()
	_ = depthEff
	if leafDepth.state != computedCheck || selDepth.sel.queued {
		t.Fatalf("maxEffectFlushDepth must mark pendingSel downstream computedCheck and clear queued: state=%v queued=%v", leafDepth.state, selDepth.sel.queued)
	}
}
