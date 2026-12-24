package core

import (
	"testing"
)

type customReadCtx struct {
	reads int
}

func (c *customReadCtx) recordRead(depNode) { c.reads++ }

type countingDep struct {
	owner     *App
	ver       uint64
	subs      subList
	subHits   int
	unsubHits int
	pullHits  int
	stale     bool
	onPeekRO  func()
}

func (d *countingDep) depOwner() *App { return d.owner }
func (d *countingDep) depValidateOwner(app *App, op string, _ map[depNode]struct{}) {
	checkOwnerMatch(d.owner, app, op)
}
func (d *countingDep) depCollectApp(found **App, op string, _ *map[depNode]struct{}) {
	if d.owner == nil {
		return
	}
	if *found != nil && *found != d.owner {
		panic(lifecyclePhaseError{op: op, phase: "cross-app access"})
	}
	*found = d.owner
}
func (d *countingDep) depBind(app *App, op string) { bindOwnerApp(&d.owner, app, op) }
func (d *countingDep) depAssignOwner(app *App, _ map[depNode]struct{}) {
	if d.owner == nil {
		d.owner = app
	}
}
func (d *countingDep) depVersion() uint64                                  { return d.ver }
func (d *countingDep) depIsStale() bool                                    { return d.stale }
func (d *countingDep) depHasDrift(*map[depNode]struct{}, bool) bool        { return d.stale }
func (d *countingDep) depPull(*notifyPass, string, *App, *computedContext) { d.pullHits++ }
func (d *countingDep) depPeekVersionReadOnly(vrc *verifyReadContext) uint64 {
	if d.onPeekRO != nil {
		d.onPeekRO()
	}
	return d.ver
}
func (d *countingDep) depSubscribe(sub subscriber)   { d.subHits++; d.subs.add(sub) }
func (d *countingDep) depUnsubscribe(sub subscriber) { d.unsubHits++; d.subs.remove(sub) }

func TestIsVerifyReadOnlyMatrix(t *testing.T) {
	t.Parallel()
	app := newApp()
	cx := newCx(app)
	var nilCx *Cx
	var nilVRC *verifyReadContext
	var nilCC *computedContext
	writableCC := &computedContext{app: app}
	readOnlyCC := &computedContext{app: app, readOnly: true, verifyCtx: &verifyReadContext{app: app}}
	vrc := &verifyReadContext{app: app}

	cases := []struct {
		name string
		rc   ReadContext
		want bool
	}{
		{"nil", nil, false},
		{"typed-nil Cx", nilCx, false},
		{"typed-nil verifyReadContext", nilVRC, false},
		{"typed-nil computedContext", nilCC, false},
		{"normal Cx", cx, false},
		{"verifyReadContext", vrc, true},
		{"writable computedContext", writableCC, false},
		{"readOnly computedContext", readOnlyCC, true},
		{"custom ReadContext", &customReadCtx{}, false},
	}
	for _, tc := range cases {
		if got := IsVerifyReadOnly(tc.rc); got != tc.want {
			t.Fatalf("%s: IsVerifyReadOnly = %v, want %v", tc.name, got, tc.want)
		}
	}

	app.withPhase(phaseVerifyReadOnly, func() {
		if !IsVerifyReadOnly(cx) {
			t.Fatalf("Cx during phaseVerifyReadOnly must report true")
		}
		if IsVerifyReadOnly(writableCC) {
			t.Fatalf("writable computedContext must keep IsVerifyReadOnly == false even during phaseVerifyReadOnly")
		}
		if !IsVerifyReadOnly(readOnlyCC) {
			t.Fatalf("readOnly computedContext must report true")
		}
	})

	// IsVerifyReadOnly remains constant from start to end of Computed and ReadTracker callbacks.
	s := NewState(1)
	_ = s.Get(cx)
	var startRO, endRO bool
	c := NewComputed(func(rc ReadContext) int {
		startRO = IsVerifyReadOnly(rc)
		v := s.Get(rc)
		endRO = IsVerifyReadOnly(rc)
		return v
	})
	_ = c.Get(cx)
	if startRO || endRO {
		t.Fatalf("writable Computed saw RO start=%v end=%v", startRO, endRO)
	}
	_ = c.Get(vrc)
	if !startRO || !endRO {
		t.Fatalf("read-only Computed saw RO start=%v end=%v", startRO, endRO)
	}
}

func TestStandaloneVerifyReadContextPushesAppGuard(t *testing.T) {
	t.Parallel()
	app := newApp()
	cx := newCx(app)
	s := NewState(1)
	_ = s.Get(cx)
	tr := NewReadTracker()
	tr.Track(cx, func(rc ReadContext) { _ = s.Get(rc) })
	vrc := &verifyReadContext{app: app}

	// While app.phase is idle, explicit &verifyReadContext{app} pushes app.verifyCtx and computedDepth.
	c := NewComputed(func(rc ReadContext) int {
		if !IsVerifyReadOnly(rc) {
			t.Fatalf("expected IsVerifyReadOnly(rc) == true")
		}
		if !app.isVerifyReadOnly() || app.verifyCtx != vrc {
			t.Fatalf("expected app.verifyCtx to be pushed to standalone vrc")
		}
		assertLifecyclePanic(t, "Reset inside standalone vrc Computed", func() { tr.Reset() })
		assertLifecyclePanic(t, "captured cx Set inside standalone vrc Computed", func() { s.Set(99) })
		_ = s.Get(cx) // captured cx observes pushed verifyCtx and stays read-only
		return s.Get(rc)
	})
	var rec readRecorder
	origReadCx := &Cx{app: app, readTarget: &rec}
	cLeak := NewComputed(func(rc ReadContext) int {
		_ = s.Get(origReadCx)
		return s.Get(rc)
	})
	if got := c.Get(vrc); got != 1 {
		t.Fatalf("c.Get(vrc) = %d, want 1", got)
	}
	if got := cLeak.Get(vrc); got != 1 || len(rec.reads) != 0 {
		t.Fatalf("captured Cx leaked recordRead during standalone vrc: got=%d reads=%d", got, len(rec.reads))
	}
	if app.verifyCtx != nil || app.computedDepth != 0 || app.effectivePhase() != phaseIdle {
		t.Fatalf("app guard leaked after standalone vrc: verifyCtx=%v depth=%d phase=%v", app.verifyCtx, app.computedDepth, app.effectivePhase())
	}

	// Panic inside Track(vrc) and Replace(vrc) restores prevVRC and computedDepth cleanly.
	assertPanics(t, "Track(vrc) panic unwind", func() {
		tr.Track(vrc, func(rc ReadContext) {
			if app.verifyCtx != vrc {
				t.Fatalf("Track(vrc) did not push app.verifyCtx")
			}
			panic("track vrc boom")
		})
	})
	assertPanics(t, "Replace(vrc) panic unwind", func() {
		tr.Replace(vrc, func(rc ReadContext) {
			if app.verifyCtx != vrc {
				t.Fatalf("Replace(vrc) did not push app.verifyCtx")
			}
			panic("replace vrc boom")
		})
	})
	if app.verifyCtx != nil || app.computedDepth != 0 || tr.evaluating {
		t.Fatalf("guard leaked after Track/Replace(vrc) panic: verifyCtx=%v depth=%d eval=%v", app.verifyCtx, app.computedDepth, tr.evaluating)
	}
}

func TestNilAppNonComputedContextReadsBoundReadOnlyNode(t *testing.T) {
	t.Parallel()
	app := newApp()
	cx := newCx(app)
	s := NewState(10)
	cs := NewCustomState(20, func(a, b int) bool { return a == b })
	l := NewList(1, 2, 3)
	ps := newPropsSlot(30)
	_ = s.Get(cx)
	_ = cs.Get(cx)
	_ = l.Len(cx)
	_ = l.At(cx, 0)
	_ = ps.Get(cx)

	c := NewComputed(func(rc ReadContext) int { return s.Get(rc) + 1 })
	sel := NewSelector(func(rc ReadContext) int { return s.Get(rc) })
	tr := NewReadTracker()
	_ = c.Get(cx)
	_ = sel.Is(cx, 10)
	tr.Track(cx, func(rc ReadContext) { _ = s.Get(rc) })
	vBefore := tr.Version(cx)
	s.Set(11)

	var rec readRecorder
	nilAppCx := &Cx{readTarget: &rec}
	custom := &customReadCtx{}
	app.withPhase(phaseVerifyReadOnly, func() {
		for _, rc := range []ReadContext{nilAppCx, custom} {
			if got := s.Get(rc); got != 11 {
				t.Fatalf("State.Get = %d, want 11", got)
			}
			if got := cs.Get(rc); got != 20 {
				t.Fatalf("CustomState.Get = %d, want 20", got)
			}
			if got := l.Len(rc); got != 3 {
				t.Fatalf("List.Len = %d, want 3", got)
			}
			if got := ps.Get(rc); got != 30 {
				t.Fatalf("propsSlot.Get = %d, want 30", got)
			}
			if got := c.Get(rc); got != 12 {
				t.Fatalf("Computed.Get = %d, want 12", got)
			}
			if !sel.Is(rc, 11) {
				t.Fatalf("Selector.Is(11) = false, want true")
			}
			if got := tr.Version(rc); got <= vBefore {
				t.Fatalf("ReadTracker.Version = %d, want > %d", got, vBefore)
			}
		}
	})
	if len(rec.reads) != 0 || custom.reads != 0 {
		t.Fatalf("recordRead called during VerifyReadOnly: rec=%d custom=%d", len(rec.reads), custom.reads)
	}
	if c.value != 11 || sel.activeKey != 10 || tr.version != vBefore {
		t.Fatalf("caches mutated during VerifyReadOnly nil-app reads: c=%d sel=%d tr=%d", c.value, sel.activeKey, tr.version)
	}
}

func TestUnboundGraphReachingReadOnlyAppRoutesReadOnly(t *testing.T) {
	t.Parallel()
	app := newApp()
	cx := newCx(app)
	s := NewState(5)
	c := NewComputed(func(rc ReadContext) int { return s.Get(rc) * 2 })
	sel := NewSelector[any](func(rc ReadContext) any { return s.Get(rc) })
	tr := NewReadTracker()

	_ = c.Peek()
	_ = sel.Is(nil, 5)
	tr.Track(nil, func(rc ReadContext) { _ = s.Get(rc) })
	v0 := tr.Version(nil)
	_ = s.Get(cx) // bind leaf only; intermediates remain unbound
	s.Set(6)

	app.withPhase(phaseVerifyReadOnly, func() {
		if got := c.Peek(); got != 12 {
			t.Fatalf("c.Peek() = %d, want 12", got)
		}
		if !sel.Is(nil, 6) {
			t.Fatalf("sel.Is(nil, 6) = false, want true")
		}
		if sel.Is(nil, []int{1}) {
			t.Fatalf("sel.Is(nil, uncomp) = true, want false")
		}
		if got := tr.Version(nil); got <= v0 {
			t.Fatalf("tr.Version(nil) = %d, want > %d", got, v0)
		}
		tr.Track(nil, func(rc ReadContext) {
			if !IsVerifyReadOnly(rc) {
				t.Fatalf("Track(nil) on dep-bound tracker must set IsVerifyReadOnly")
			}
			_ = c.Get(rc)
		})
		tr.Replace(nil, func(rc ReadContext) {
			if !IsVerifyReadOnly(rc) {
				t.Fatalf("Replace(nil) on dep-bound tracker must set IsVerifyReadOnly")
			}
			_ = s.Get(rc)
		})
	})
	if c.core.ownerApp != nil || c.value != 10 || sel.sel.core.ownerApp != nil || tr.ownerApp != nil || len(tr.deps) != 1 || app.computedDepth != 0 {
		t.Fatalf("dep-bound VerifyReadOnly mutated state or leaked depth: c=%p/%d sel=%p tr=%p/%d depth=%d",
			c.core.ownerApp, c.value, sel.sel.core.ownerApp, tr.ownerApp, len(tr.deps), app.computedDepth)
	}
}

func TestMidEvaluationVerifyReadOnlyFailFastAndDeepGuards(t *testing.T) {
	t.Parallel()
	app := newApp()
	cx := newCx(app)
	s := NewState(3)
	_ = s.Get(cx)
	cs := NewCustomState(4, func(a, b int) bool { return a == b })
	_ = cs.Get(cx)
	l := NewList(1, 2)
	_ = l.Len(cx)
	ps := newPropsSlot(5)
	_ = ps.Get(cx)

	c := NewComputed(func(rc ReadContext) int { return s.Get(rc) + 1 })
	sel := NewSelector(func(rc ReadContext) int { return s.Get(rc) })
	tr := NewReadTracker()
	_ = c.Get(cx)
	_ = sel.Is(cx, 3)
	tr.Track(cx, func(rc ReadContext) { _ = s.Get(rc) })

	// 1. Orphan entries fail fast when encountering a read-only App mid-way.
	oComp := NewComputed(func(rc ReadContext) int { return s.Get(rc) })
	oSel := NewSelector(func(rc ReadContext) int { return s.Get(rc) })
	oTr := NewReadTracker()
	app.withPhase(phaseVerifyReadOnly, func() {
		assertLifecyclePanic(t, "orphan Computed.Peek", func() { _ = oComp.Peek() })
		assertLifecyclePanic(t, "orphan Selector.Is(nil)", func() { _ = oSel.Is(nil, 3) })
		assertLifecyclePanic(t, "orphan ReadTracker.Track(nil)", func() { oTr.Track(nil, func(rc ReadContext) { _ = s.Get(rc) }) })
		assertLifecyclePanic(t, "orphan ReadTracker.Replace(nil)", func() { oTr.Replace(nil, func(rc ReadContext) { _ = s.Get(rc) }) })
	})
	if app.computedDepth != 0 || oComp.core.evaluating || oSel.sel.core.evaluating || oTr.evaluating || len(oTr.deps) != 0 {
		t.Fatalf("orphan mid-way VerifyReadOnly leaked state")
	}

	// 2. Leaked writable *computedContext is rejected by checkWritableComputedContext during VerifyReadOnly.
	leakedCC := &computedContext{app: app}
	app.withPhase(phaseVerifyReadOnly, func() {
		assertLifecyclePanic(t, "State.Get(leakedCC)", func() { _ = s.Get(leakedCC) })
		assertLifecyclePanic(t, "CustomState.Get(leakedCC)", func() { _ = cs.Get(leakedCC) })
		assertLifecyclePanic(t, "List.Len(leakedCC)", func() { _ = l.Len(leakedCC) })
		assertLifecyclePanic(t, "propsSlot.Get(leakedCC)", func() { _ = ps.Get(leakedCC) })
		assertLifecyclePanic(t, "Computed.Get(leakedCC)", func() { _ = c.Get(leakedCC) })
		assertLifecyclePanic(t, "Selector.Is(leakedCC)", func() { _ = sel.Is(leakedCC, 3) })
		assertLifecyclePanic(t, "ReadTracker.Version(leakedCC)", func() { _ = tr.Version(leakedCC) })
		assertLifecyclePanic(t, "ReadTracker.Track(leakedCC)", func() { tr.Track(leakedCC, func(ReadContext) {}) })
		assertLifecyclePanic(t, "ReadTracker.Replace(leakedCC)", func() { tr.Replace(leakedCC, func(ReadContext) {}) })
	})

	// 3. Writable internal paths fail fast without setting evaluating or marking clean cache dirty.
	eff := &effectNode{app: app, deps: []depRecord{{dep: &c.core, version: c.core.version}}}
	sel.sel.activeSubs = 1
	c.core.state = computedClean
	app.withPhase(phaseVerifyReadOnly, func() {
		assertLifecyclePanic(t, "resolvePullApp in VerifyReadOnly", func() {
			_, _ = resolvePullApp(app, nil, nil, "", "Computed", nil)
		})
		assertLifecyclePanic(t, "depsChanged in VerifyReadOnly", func() {
			_, _ = c.core.depsChanged(nil, "", app, nil)
		})
		assertLifecyclePanic(t, "evalComputed in VerifyReadOnly", func() {
			_ = evalComputed(&c.core, &c.value, c.equal, c.fn, nil, "", app, nil)
		})
		assertLifecyclePanic(t, "ReadTracker.pull in VerifyReadOnly", func() {
			tr.pull(nil, "", app, nil)
		})
		assertLifecyclePanic(t, "effectNode.checkDepsChanged in VerifyReadOnly", func() {
			_ = eff.checkDepsChanged()
		})
		assertLifecyclePanic(t, "Selector.reconcileFn in VerifyReadOnly", func() {
			var p notifyPass
			sel.sel.reconcileFn(&p, nil)
		})
	})
	if c.core.state != computedClean || c.core.evaluating || tr.evaluating {
		t.Fatalf("deep writable guards mutated state: c.state=%v c.eval=%v tr.eval=%v", c.core.state, c.core.evaluating, tr.evaluating)
	}
}

func TestReadOnlyEvaluatingCycleGuards(t *testing.T) {
	t.Parallel()
	app := newApp()
	cx := newCx(app)
	s := NewState(1)
	_ = s.Get(cx)
	vrc := &verifyReadContext{app: app}

	var selfComp *Computed[int]
	selfComp = NewComputed(func(rc ReadContext) int {
		_ = s.Get(rc)
		assertPanics(t, "evalReadOnlyWithCache active evaluating cycle", func() {
			_ = selfComp.Get(vrc)
		})
		return 10
	})
	if got := selfComp.Get(cx); got != 10 {
		t.Fatalf("selfComp.Get(cx) = %d, want 10", got)
	}

	var selfSel *Selector[int]
	selfSel = NewSelector(func(rc ReadContext) int {
		_ = s.Get(rc)
		assertPanics(t, "Selector evalReadOnly active evaluating cycle", func() {
			_ = selfSel.Is(vrc, 1)
		})
		return 1
	})
	if !selfSel.Is(cx, 1) {
		t.Fatalf("selfSel.Is(cx, 1) = false, want true")
	}

	tr := NewReadTracker()
	tr.Track(cx, func(rc ReadContext) {
		_ = s.Get(rc)
		assertPanics(t, "ReadTracker depPeekVersionReadOnly active evaluating cycle", func() {
			_ = tr.Version(vrc)
		})
	})
	tr.Replace(cx, func(rc ReadContext) {
		_ = s.Get(rc)
		assertPanics(t, "ReadTracker Replace depPeekVersionReadOnly active evaluating cycle", func() {
			_ = tr.Version(vrc)
		})
	})
	if app.verifyCtx != nil || app.computedDepth != 0 || selfComp.core.evaluating || selfSel.sel.core.evaluating || tr.evaluating {
		t.Fatalf("state leaked after RO cycle checks: verifyCtx=%v depth=%d cEval=%v sEval=%v trEval=%v",
			app.verifyCtx, app.computedDepth, selfComp.core.evaluating, selfSel.sel.core.evaluating, tr.evaluating)
	}

	// depPeekVersionReadOnly sets t.evaluating so reentrant Track/Replace is rejected as a cycle.
	trPeek := NewReadTracker()
	reent := &countingDep{owner: app, ver: 1}
	reent.onPeekRO = func() {
		assertPanics(t, "depPeekVersionReadOnly reentrant Track", func() {
			trPeek.Track(vrc, func(ReadContext) {})
		})
		assertPanics(t, "depPeekVersionReadOnly reentrant Replace", func() {
			trPeek.Replace(vrc, func(ReadContext) {})
		})
	}
	trPeek.Replace(cx, func(rc ReadContext) { rc.recordRead(reent) })
	_ = trPeek.Version(vrc)
	if trPeek.evaluating || app.verifyCtx != nil || app.computedDepth != 0 {
		t.Fatalf("state leaked after depPeekVersionReadOnly reentry check: eval=%v verifyCtx=%v depth=%d",
			trPeek.evaluating, app.verifyCtx, app.computedDepth)
	}
}

func TestReadTrackerReplaceColdActiveAndBatchSelector(t *testing.T) {
	t.Parallel()
	app := newApp()
	cx := newCx(app)

	// 1. Cold tracker: old dependency change before Replace is not swallowed.
	a := NewState(1)
	b := NewState(2)
	tr := NewReadTracker()
	tr.Replace(cx, func(rc ReadContext) { _ = a.Get(rc) })
	v0 := tr.Version(cx)
	a.Set(10)
	tr.Replace(cx, func(rc ReadContext) { _ = b.Get(rc) })
	if tr.Version(cx) <= v0 {
		t.Fatalf("cold Replace swallowed prior dependency change: v0=%d v1=%d", v0, tr.Version(cx))
	}

	// 2. Active tracker: shared dependency is never unsubscribed/resubscribed during Replace.
	dShared := &countingDep{owner: app, ver: 1}
	dOld := &countingDep{owner: app, ver: 1}
	dNew := &countingDep{owner: app, ver: 1}
	trHot := NewReadTracker()
	trHot.Replace(cx, func(rc ReadContext) {
		rc.recordRead(dShared)
		rc.recordRead(dOld)
	})
	sub := &testSub{}
	trHot.depSubscribe(sub)
	if dShared.subHits != 1 || dOld.subHits != 1 {
		t.Fatalf("initial subscribe counts mismatch: shared=%d old=%d", dShared.subHits, dOld.subHits)
	}
	trHot.Replace(cx, func(rc ReadContext) {
		rc.recordRead(dShared)
		rc.recordRead(dNew)
	})
	if dShared.subHits != 1 || dShared.unsubHits != 0 || dOld.unsubHits != 1 || dNew.subHits != 1 {
		t.Fatalf("active Replace churned shared dep: shared=%d/%d old=%d/%d new=%d/%d",
			dShared.subHits, dShared.unsubHits, dOld.subHits, dOld.unsubHits, dNew.subHits, dNew.unsubHits)
	}
	if dShared.pullHits != 0 || dOld.pullHits != 0 || dNew.pullHits != 0 {
		t.Fatalf("Replace unexpectedly called depPull: shared=%d old=%d new=%d",
			dShared.pullHits, dOld.pullHits, dNew.pullHits)
	}
	// Discarded dirty Computed callback is never re-executed by Replace.
	oldSrc := NewState(1)
	oldCompRuns := 0
	oldComp := NewComputed(func(rc ReadContext) int {
		oldCompRuns++
		return oldSrc.Get(rc) * 3
	})
	trDrop := NewReadTracker()
	trDrop.Replace(cx, func(rc ReadContext) { _ = oldComp.Get(rc) })
	vDrop := trDrop.version
	oldSrc.Set(2)
	trDrop.Replace(cx, func(rc ReadContext) { _ = b.Get(rc) })
	if oldCompRuns != 1 || trDrop.version <= vDrop {
		t.Fatalf("Replace re-executed discarded Computed or missed drift: runs=%d ver=%d/%d", oldCompRuns, trDrop.version, vDrop)
	}
	// Subscribe-new-before-unsubscribe-old order prevents transient deactivation on shared ancestor.
	leaf := &countingDep{owner: app, ver: 1}
	sharedMid := NewComputed(func(rc ReadContext) int {
		rc.recordRead(leaf)
		return int(leaf.ver)
	})
	oldMid := NewComputed(func(rc ReadContext) int { return sharedMid.Get(rc) + 1 })
	newMid := NewComputed(func(rc ReadContext) int { return sharedMid.Get(rc) + 2 })
	trOrder := NewReadTracker()
	orderSub := &testSub{}
	trOrder.depSubscribe(orderSub)
	trOrder.Replace(cx, func(rc ReadContext) { _ = oldMid.Get(rc) })
	if leaf.subHits != 1 || leaf.unsubHits != 0 {
		t.Fatalf("initial order setup mismatch: sub=%d unsub=%d", leaf.subHits, leaf.unsubHits)
	}
	trOrder.Replace(cx, func(rc ReadContext) { _ = newMid.Get(rc) })
	if leaf.subHits != 1 || leaf.unsubHits != 0 {
		t.Fatalf("Replace unsubscribed old before subscribing new: leaf sub=%d unsub=%d", leaf.subHits, leaf.unsubHits)
	}
	// Replace with nil when old dep is clean keeps version unchanged; when stale advances version and notifies.
	vClean := trHot.version
	trHot.Replace(cx, nil)
	if trHot.version != vClean || sub.hits != 0 || dShared.unsubHits != 1 || dNew.unsubHits != 1 {
		t.Fatalf("clean Replace(nil) mutated version or notified: ver=%d/%d hits=%d", trHot.version, vClean, sub.hits)
	}
	trHot.Replace(cx, func(rc ReadContext) { rc.recordRead(dOld) })
	dOld.stale = true
	trHot.state = computedCheck
	trHot.Replace(cx, nil)
	if trHot.version <= vClean || sub.hits != 1 {
		t.Fatalf("stale active Replace(nil) failed to advance/notify: ver=%d/%d hits=%d", trHot.version, vClean, sub.hits)
	}
	// Cold tracker with stale dependency (without onInvalidate) still detects drift.
	vCold := trHot.version
	trHot.depUnsubscribe(sub)
	trHot.Replace(cx, func(rc ReadContext) { rc.recordRead(dOld) })
	trHot.Replace(cx, nil)
	if trHot.version <= vCold {
		t.Fatalf("stale cold Replace(nil) failed to advance version: ver=%d/%d", trHot.version, vCold)
	}

	// 3. Batch with pending Selector: Replace still detects drift and notifies downstream.
	src := NewState(0)
	other := NewState(0)
	sel := NewSelector(func(rc ReadContext) int { return src.Get(rc) })
	trSel := NewReadTracker()
	trSel.Replace(cx, func(rc ReadContext) { _ = sel.Is(rc, 0) })
	vSel0 := trSel.Version(cx)
	selSub := &testSub{}
	trSel.depSubscribe(selSub)
	app.Batch(func() {
		src.Set(1)
		trSel.Replace(cx, func(rc ReadContext) { _ = other.Get(rc) })
	})
	if trSel.version <= vSel0 || selSub.hits != 1 {
		t.Fatalf("Batch pending Selector Replace missed drift: ver=%d/%d hits=%d", trSel.version, vSel0, selSub.hits)
	}

	// 4. Two keys sharing the same Selector core do not mask the second key's drift.
	src2 := NewState(1)
	sel2 := NewSelector(func(rc ReadContext) int { return src2.Get(rc) })
	trTwoKeys := NewReadTracker()
	trTwoKeys.Replace(cx, func(rc ReadContext) {
		_ = sel2.Is(rc, 1)
		_ = sel2.Is(rc, 2)
	})
	vTwo := trTwoKeys.version
	// Simulate stale core state with changed second key record.
	trTwoKeys.deps[1].version = 1
	sel2.sel.core.state = computedClean
	trTwoKeys.Replace(cx, func(rc ReadContext) { _ = other.Get(rc) })
	if trTwoKeys.version <= vTwo {
		t.Fatalf("two selectorKeyNodes sharing core missed second key drift")
	}

	// 5. Map-backed depIndex (> linearDepCap) across Replace preserves exact diff semantics.
	states := make([]*State[int], linearDepCap+3)
	for i := range states {
		states[i] = NewState(i)
	}
	trBig := NewReadTracker()
	bigSub := &testSub{}
	trBig.depSubscribe(bigSub)
	trBig.Replace(cx, func(rc ReadContext) {
		for i := range linearDepCap + 2 {
			_ = states[i].Get(rc)
		}
	})
	if trBig.depIndex == nil {
		t.Fatalf("expected depIndex map for > linearDepCap deps")
	}
	trBig.Replace(cx, func(rc ReadContext) {
		for i := 1; i < len(states); i++ {
			_ = states[i].Get(rc)
		}
	})
	if states[0].src.subs.len() != 0 || states[len(states)-1].src.subs.len() != 1 || states[1].src.subs.len() != 1 {
		t.Fatalf("big Replace diff subscription mismatch")
	}

	// 6. Nested ReadTracker and List dependencies exercise depHasDrift on both nodes (plus cycle dedup).
	lDrift := NewList(1, 2)
	_ = lDrift.Len(cx)
	innerTr := NewReadTracker()
	innerTr.Track(cx, func(rc ReadContext) { _ = lDrift.Len(rc) })
	outerTr := NewReadTracker()
	outerTr.Replace(cx, func(rc ReadContext) {
		_ = lDrift.Len(rc)
		_ = innerTr.Version(rc)
	})
	vOuterClean := outerTr.version
	outerTr.Replace(cx, func(rc ReadContext) {
		_ = lDrift.Len(rc)
		_ = innerTr.Version(rc)
	})
	if outerTr.version != vOuterClean {
		t.Fatalf("clean nested ReadTracker + List Replace unexpectedly bumped version")
	}
	lDrift.Splice(2, 0, 3)
	outerTr.Replace(cx, func(rc ReadContext) { _ = other.Get(rc) })
	if outerTr.version <= vOuterClean {
		t.Fatalf("nested ReadTracker + List Replace missed drift")
	}
	cycTr := NewReadTracker()
	cycTr.deps = []depRecord{{dep: cycTr, version: 0}}
	var driftSeen map[depNode]struct{}
	if cycTr.depHasDrift(&driftSeen, true) {
		t.Fatalf("self-referential clean ReadTracker should report false drift without looping")
	}

	// 7. computedCore.depHasDrift detects deep drift on both cold and active (walkActive) paths.
	sDeep := NewState(1)
	cInner := NewComputed(func(rc ReadContext) int { return sDeep.Get(rc) + 1 })
	cOuter := NewComputed(func(rc ReadContext) int { return cInner.Get(rc) + 1 })
	_ = cOuter.Peek() // cold graph
	var cSeen map[depNode]struct{}
	if cOuter.core.depHasDrift(&cSeen, false) {
		t.Fatalf("clean cold Computed reported drift")
	}
	sDeep.Set(2)
	cSeen = nil
	if !cOuter.core.depHasDrift(&cSeen, false) {
		t.Fatalf("cold Computed failed to detect deep drift")
	}
	// Reset to clean & active, then test walkActive recursion with deep stale child.
	_ = cOuter.Peek()
	cSub := &testSub{}
	cOuter.core.depSubscribe(cSub)
	sDeep.Set(3)
	// Restore cOuter/cInner clean flags so only walkActive reaches sDeep.
	cOuter.core.state = computedClean
	cInner.core.state = computedClean
	cSeen = nil
	if cOuter.core.depHasDrift(&cSeen, false) {
		t.Fatalf("active Computed with walkActive=false should short-circuit clean")
	}
	cSeen = nil
	if !cOuter.core.depHasDrift(&cSeen, true) {
		t.Fatalf("active Computed with walkActive=true failed to detect deep drift")
	}
	cOuter.core.depUnsubscribe(cSub)

	// 8. Pure orphan tracker notifies active downstream subscriber via sink.init(nil).
	oA := NewState(1)
	oB := NewState(2)
	trOrphan := NewReadTracker()
	trOrphan.Replace(nil, func(rc ReadContext) { _ = oA.Get(rc) })
	orphanSub := &testSub{}
	trOrphan.depSubscribe(orphanSub)
	vOrphan := trOrphan.version
	oA.Set(9)
	if orphanSub.hits != 1 {
		t.Fatalf("oA.Set(9) did not notify orphanSub: hits=%d", orphanSub.hits)
	}
	orphanSub.hits = 0
	trOrphan.Replace(nil, func(rc ReadContext) { _ = oB.Get(rc) })
	if trOrphan.ownerApp != nil || trOrphan.version <= vOrphan || orphanSub.hits != 1 {
		t.Fatalf("orphan Replace notification failed: owner=%p ver=%d/%d hits=%d",
			trOrphan.ownerApp, trOrphan.version, vOrphan, orphanSub.hits)
	}
}

func TestReadTrackerReplaceDeferredWriteAfterRead(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name  string
		setup func(cx *Cx, tr *ReadTracker) (mutate func(), verify func(t *testing.T))
	}{
		{
			name: "unbound State written after read in Replace",
			setup: func(cx *Cx, tr *ReadTracker) (func(), func(*testing.T)) {
				u := NewState(1)
				return func() {
						tr.Replace(cx, func(rc ReadContext) {
							_ = u.Get(rc)
							u.Set(2)
						})
					}, func(t *testing.T) {
						t.Helper()
						if u.Peek() != 2 {
							t.Fatalf("u.Peek() = %d, want 2", u.Peek())
						}
					}
			},
		},
		{
			name: "cold Computed depending on unbound State written after read in Replace",
			setup: func(cx *Cx, tr *ReadTracker) (func(), func(*testing.T)) {
				u := NewState(1)
				cu := NewComputed(func(rc ReadContext) int { return u.Get(rc) * 10 })
				return func() {
						tr.Replace(cx, func(rc ReadContext) {
							_ = cu.Get(rc)
							u.Set(2)
						})
					}, func(t *testing.T) {
						t.Helper()
						if got := cu.Peek(); got != 20 {
							t.Fatalf("cu.Peek() = %d, want 20", got)
						}
					}
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			app := newApp()
			cx := newCx(app)
			seed := NewState(0)
			tr := NewReadTracker()
			tr.Replace(cx, func(rc ReadContext) { _ = seed.Get(rc) })
			vInit := tr.Version(cx)

			downComp := NewComputed(func(rc ReadContext) uint64 { return tr.Version(rc) })
			if got := downComp.Get(cx); got != vInit {
				t.Fatalf("initial downComp = %d, want %d", got, vInit)
			}
			downComp.core.depSubscribe(&testSub{})

			effRuns := 0
			var effVer uint64
			slot := &componentSlot{}
			Effect(cx.withScope(slot), func(ecx *Cx) func() {
				effVer = tr.Version(ecx)
				effRuns++
				return nil
			})
			slot.commitMount(cx)
			if effRuns != 1 || effVer != vInit {
				t.Fatalf("initial effect = runs:%d ver:%d, want 1/%d", effRuns, effVer, vInit)
			}

			mutate, verify := tc.setup(cx, tr)
			mutate()
			if tr.state != computedCheck {
				t.Fatalf("tr.state after deferred write-after-read = %v, want computedCheck", tr.state)
			}
			if downComp.core.state != computedCheck {
				t.Fatalf("downstream Computed not notified: state=%v", downComp.core.state)
			}
			app.drainPost()
			if effRuns != 2 || effVer <= vInit {
				t.Fatalf("downstream Effect missed deferred write: runs=%d ver=%d/%d", effRuns, effVer, vInit)
			}
			if got := downComp.Get(cx); got != effVer || got <= vInit {
				t.Fatalf("downstream Computed missed deferred write: got=%d effVer=%d vInit=%d", got, effVer, vInit)
			}
			verify(t)
		})
	}
}

func TestReadTrackerReplaceOwnerIsolationAndCrossApp(t *testing.T) {
	t.Parallel()
	app1 := newApp()
	app2 := newApp()
	cx1 := newCx(app1)
	cx2 := newCx(app2)

	// 1. Discarded old unbound dep is never polluted with new ownerApp.
	sOld := NewState(1)
	sNew := NewState(2)
	tr := NewReadTracker()
	tr.Replace(nil, func(rc ReadContext) { _ = sOld.Get(rc) })
	tr.Replace(cx1, func(rc ReadContext) { _ = sNew.Get(rc) })
	if sOld.src.ownerApp != nil || sNew.src.ownerApp != app1 || tr.ownerApp != app1 {
		t.Fatalf("Replace polluted old dep: sOld=%p sNew=%p tr=%p", sOld.src.ownerApp, sNew.src.ownerApp, tr.ownerApp)
	}

	// 2. oldDepApp does not backfill unbound tracker or new unbound dep (matches TestR6NodeAppVsExpectedAppNoBackfill).
	s2 := NewState(10)
	sUnbound := NewState(20)
	trNoBackfill := NewReadTracker()
	trNoBackfill.Replace(nil, func(rc ReadContext) { _ = s2.Get(rc) })
	_ = s2.Get(cx2)
	trNoBackfill.Replace(nil, func(rc ReadContext) { _ = sUnbound.Get(rc) })
	if trNoBackfill.ownerApp != nil || sUnbound.src.ownerApp != nil {
		t.Fatalf("Replace backfilled oldDepApp: tr=%p sUnbound=%p", trNoBackfill.ownerApp, sUnbound.src.ownerApp)
	}

	// 3. Replace inside unbound parent computedContext does not backfill parentCC via oldDepApp.
	s2b := NewState(30)
	parentCC := &computedContext{}
	trNoParentBackfill := NewReadTracker()
	trNoParentBackfill.Replace(nil, func(rc ReadContext) { _ = s2b.Get(rc) })
	_ = s2b.Get(cx2) // bind leaf only; trNoParentBackfill stays unbound
	trNoParentBackfill.Replace(parentCC, func(rc ReadContext) { _ = sUnbound.Get(rc) })
	if parentCC.capturedApp != nil || trNoParentBackfill.ownerApp != nil || sUnbound.src.ownerApp != nil {
		t.Fatalf("Replace backfilled parentCC via oldDepApp: parent=%p tr=%p sUnbound=%p",
			parentCC.capturedApp, trNoParentBackfill.ownerApp, sUnbound.src.ownerApp)
	}

	// 4. Cross-app errors inside fn, sink, or parentCC fail cleanly without mutating tracker or new unbound deps.
	sBound1 := NewState(5)
	_ = sBound1.Get(cx1)
	sFresh := NewState(6)
	trCross := NewReadTracker()
	trCross.Replace(cx1, func(rc ReadContext) { _ = sBound1.Get(rc) })
	vBefore := trCross.version
	assertLifecyclePanic(t, "Replace fn cross-app", func() {
		trCross.Replace(cx1, func(rc ReadContext) {
			_ = sFresh.Get(rc)
			_ = s2.Get(rc)
		})
	})
	if sFresh.src.ownerApp != nil || len(trCross.deps) != 1 || trCross.version != vBefore {
		t.Fatalf("cross-app Replace polluted state: sFresh=%p deps=%d ver=%d/%d", sFresh.src.ownerApp, len(trCross.deps), trCross.version, vBefore)
	}

	// parentCC constraintApp conflict with oldDepApp.
	s2c := NewState(40)
	trParentConflict := NewReadTracker()
	trParentConflict.Replace(nil, func(rc ReadContext) { _ = s2c.Get(rc) })
	_ = s2c.Get(cx2) // bind leaf only; trParentConflict stays unbound
	assertLifecyclePanic(t, "Replace parentCC constraintApp cross-app", func() {
		trParentConflict.Replace(&computedContext{expectedApp: app1}, func(ReadContext) {})
	})
	if trParentConflict.ownerApp != nil || len(trParentConflict.deps) != 1 {
		t.Fatalf("parentCC conflict Replace mutated tracker")
	}

	// sink cross-app conflict detected before mutating version/deps.
	sDirty := NewState(1)
	trSinkConflict := NewReadTracker()
	trSinkConflict.Replace(nil, func(rc ReadContext) { _ = sDirty.Get(rc) })
	_ = sDirty.Get(cx1) // bind leaf only; trSinkConflict stays unbound
	trSinkConflict.depSubscribe(&testSub{})
	sDirty.Set(2)
	sink2 := newNotifyPass(app2)
	parentBadSink := &computedContext{sink: &sink2}
	vSinkBefore := trSinkConflict.version
	assertLifecyclePanic(t, "Replace sink cross-app", func() {
		defer parentBadSink.finish(false)
		trSinkConflict.Replace(parentBadSink, func(rc ReadContext) { _ = sBound1.Get(rc) })
	})
	if trSinkConflict.version != vSinkBefore || trSinkConflict.ownerApp != nil || len(trSinkConflict.deps) != 1 || app1.computedDepth != 0 {
		t.Fatalf("sink cross-app conflict mutated tracker or leaked depth: ver=%d/%d owner=%p deps=%d depth=%d",
			trSinkConflict.version, vSinkBefore, trSinkConflict.ownerApp, len(trSinkConflict.deps), app1.computedDepth)
	}

	// 5. Read-only Replace(nil, fn) fills vrc and unwinds cleanly on panic; Replace(vrc, nil) is a no-op.
	app1.withPhase(phaseVerifyReadOnly, func() {
		assertPanics(t, "Replace(nil) RO panic unwind", func() {
			trCross.Replace(nil, func(rc ReadContext) {
				if !IsVerifyReadOnly(rc) {
					t.Fatalf("expected IsVerifyReadOnly(rc) == true")
				}
				trCross.Reset()
			})
		})
		trCross.Replace(&verifyReadContext{app: app1}, nil)
	})
	if trCross.evaluating || app1.computedDepth != 0 || app1.verifyCtx != nil || len(trCross.deps) != 1 {
		t.Fatalf("RO Replace leaked or mutated tracker: eval=%v depth=%d deps=%d", trCross.evaluating, app1.computedDepth, len(trCross.deps))
	}
}

func TestMountedTypedNilWhenNoPanic(t *testing.T) {
	t.Parallel()
	var nilMounted *Mounted[*lifeComp]
	m := Mount(func(*InitContext) *lifeComp { return &lifeComp{} })
	if !isNilElement(nilMounted) {
		t.Fatalf("isNilElement((*Mounted)(nil)) = false, want true")
	}
	if isNilElement(&m) || isNilElement(m) {
		t.Fatalf("non-nil *Mounted and Mounted value must not be nil")
	}
	if got := When(true, nilMounted); got != emptySlotSingleton {
		t.Fatalf("When(true, (*Mounted)(nil)) = %#v, want emptySlotSingleton", got)
	}
}
