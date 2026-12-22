package core

import "testing"

// Covers R3 1: Batch A->B with mid-batch Is(B)/C2(B) then B->A keeps E(A) clean (0 cleanup / 0 rerun)
// while updating C2(B) accurately.
func TestR3BatchRevertKeepsEffectCleanAndUpdatesMidSubscriber(t *testing.T) {
	t.Parallel()
	app := newApp()
	cx := newCx(app)
	src := NewState("A")
	sel := NewSelector(func(rc ReadContext) string { return src.Get(rc) })

	effRuns, effCleanups := 0, 0
	slot := &componentSlot{}
	Effect(cx.withScope(slot), func(ecx *Cx) func() {
		_ = sel.Is(ecx, "A")
		effRuns++
		return func() { effCleanups++ }
	})
	slot.commitMount(cx)
	if effRuns != 1 || effCleanups != 0 {
		t.Fatalf("initial Effect runs=%d cleanups=%d", effRuns, effCleanups)
	}

	c2 := NewComputed(func(rc ReadContext) bool { return sel.Is(rc, "B") })
	slot2 := &componentSlot{}
	var c2Vals []bool
	eff2Runs := 0
	app.Batch(func() {
		src.Set("B")
		if !sel.Is(cx, "B") {
			t.Fatalf("mid-batch sel.Is(B) should be true")
		}
		Effect(cx.withScope(slot2), func(ecx *Cx) func() {
			c2Vals = append(c2Vals, c2.Get(ecx))
			eff2Runs++
			return nil
		})
		slot2.commitMount(cx)
		// Revert back to A before Batch exits.
		src.Set("A")
	})
	app.drainPost()
	if effRuns != 1 || effCleanups != 0 {
		t.Fatalf("reverted Batch key must keep E(A) clean (0 cleanup/0 rerun): runs=%d cleanups=%d", effRuns, effCleanups)
	}
	if eff2Runs != 2 || len(c2Vals) != 2 || !c2Vals[0] || c2Vals[1] {
		t.Fatalf("mid-batch subscriber C2(B) did not update on revert: vals=%v runs=%d", c2Vals, eff2Runs)
	}
}

// Covers R3 1: orphan graph selA -> selB, selC has no false cycle and delivers broadcasts via outer sink.
func TestR3OrphanSelectorGraphBroadcastsWithoutFalseCycle(t *testing.T) {
	t.Parallel()
	src := NewState(1)
	selA := NewSelector(func(rc ReadContext) int { return src.Get(rc) })
	selB := NewSelector(func(rc ReadContext) bool { return selA.Is(rc, 2) })
	selC := NewSelector(func(rc ReadContext) bool { return selA.Is(rc, 2) })

	var rB, rC readRecorder
	subCtxB := &computedContext{recorder: rB}
	subCtxC := &computedContext{recorder: rC}
	if selB.Is(subCtxB, true) || selC.Is(subCtxC, true) {
		t.Fatalf("initial selB/selC should be false")
	}
	hitB, hitC := 0, 0
	for _, rec := range subCtxB.recorder.reads {
		rec.dep.depSubscribe(&testSub{fn: func(bool) { hitB++ }})
	}
	for _, rec := range subCtxC.recorder.reads {
		rec.dep.depSubscribe(&testSub{fn: func(bool) { hitC++ }})
	}
	// Prime selA with a cold pull after changing src, verifying outer sink flushes selB and selC cleanly.
	src.Set(2)
	if !selA.Is(nil, 2) {
		t.Fatalf("expected selA to match 2")
	}
	if hitB != 1 || hitC != 1 {
		t.Fatalf("orphan selector graph dropped broadcast: hitB=%d hitC=%d", hitB, hitC)
	}
	// Ensure still zero false cycle on subsequent reads.
	if !selB.Is(nil, true) || !selC.Is(nil, true) {
		t.Fatalf("expected selB and selC to match true")
	}
}

// Covers R3 1: propsSlot.updateInReconcile during phaseBuild defers postHook until withPhase exits.
func TestR3PhaseBuildDefersPostHookUntilExit(t *testing.T) {
	t.Parallel()
	app := newApp()
	cx := newCx(app)
	m1 := MountWith(1, func(_ *InitContext, props ReadSource[int]) *propsComp {
		return &propsComp{label: NewComputed(func(rc ReadContext) string {
			if props.Get(rc) == 1 {
				return "one"
			}
			return "two"
		})}
	})
	slot := newComponentSlot(m1)
	comp := slot.comp.(*propsComp)
	effRuns := 0
	Effect(cx.withScope(slot), func(ecx *Cx) func() {
		_ = comp.label.Get(ecx)
		effRuns++
		return nil
	})
	slot.commitMount(cx)

	postCalls := 0
	app.postHook = func() { postCalls++ }
	m2 := MountWith(2, func(_ *InitContext, _ ReadSource[int]) *propsComp { return nil })
	app.withPhase(phaseBuild, func() {
		if !slot.updatePropsFromMounted(m2.updateProps) {
			t.Fatalf("expected propsSlot update to return true")
		}
		if postCalls != 0 {
			t.Fatalf("postHook must NOT fire synchronously during phaseBuild, got %d", postCalls)
		}
	})
	if postCalls != 1 {
		t.Fatalf("expected postHook exactly once after phaseBuild exit, got %d", postCalls)
	}
	app.drainPost()
	if effRuns != 2 {
		t.Fatalf("Effect did not run after phaseBuild exit flush: runs=%d", effRuns)
	}
}

// Covers R3 2: unbound Peek()/Is(nil)/Version(nil)/Track(nil) are blocked in phaseBuild and phaseComputed.
func TestR3UnboundPeekBlockedInForbiddenPhases(t *testing.T) {
	t.Parallel()
	app := newApp()
	cx := newCx(app)
	s := NewState(10)
	_ = s.Get(cx)

	for _, ph := range []framePhase{phaseBuild, phaseComputed} {
		ubComp := NewComputed(func(rc ReadContext) int { return s.Get(rc) + 1 })
		ubSel := NewSelector(func(rc ReadContext) int { return s.Get(rc) })
		ubTr := NewReadTracker()
		ubTr.Track(nil, func(rc ReadContext) {
			// Leave unbound first via plain Track of nothing; read bound s inside forbidden phase below.
		})
		app.withPhase(ph, func() {
			assertLifecyclePanic(t, "unbound Computed.Peek/"+ph.String(), func() { _ = ubComp.Peek() })
			assertLifecyclePanic(t, "unbound Selector.Is(nil)/"+ph.String(), func() { _ = ubSel.Is(nil, 10) })
			assertLifecyclePanic(t, "unbound ReadTracker.Track(nil)/"+ph.String(), func() {
				ubTr.Track(nil, func(rc ReadContext) { _ = s.Get(rc) })
			})
		})
	}

	// Verify unbound ReadTracker.Version(nil) with a pre-bound State dependency also panics in Build/Computed.
	ubBoundTr := NewReadTracker()
	ubBoundTr.Track(nil, func(rc ReadContext) { _ = s.Get(rc) })
	for _, ph := range []framePhase{phaseBuild, phaseComputed} {
		app.withPhase(ph, func() {
			assertLifecyclePanic(t, "ReadTracker.Version(nil)/"+ph.String(), func() { _ = ubBoundTr.Version(nil) })
		})
	}
}

// Covers R3 2: shared App.verifyCtx deduplicates diamond Computed to 1 eval, preserves interface nil,
// and keeps read-only mode through nested getReadOnly.
func TestR3SharedVerifyCtxDiamondAndInterfaceNil(t *testing.T) {
	t.Parallel()
	app := newApp()
	cx := newCx(app)
	s := NewState(1)
	_ = s.Get(cx)
	aRuns := 0
	a := NewComputed(func(rc ReadContext) int {
		aRuns++
		return s.Get(rc) * 10
	})
	b := NewComputed(func(rc ReadContext) int { return a.Get(rc) + 1 })
	c := NewComputed(func(rc ReadContext) int { return a.Get(rc) + 2 })
	_ = b.Peek()
	_ = c.Peek()

	nilFlag := NewState(false)
	_ = nilFlag.Get(cx)
	ifaceComp := NewComputed[error](func(rc ReadContext) error {
		if nilFlag.Get(rc) {
			return nil
		}
		return compErr{code: 7}
	})
	if ifaceComp.Peek() == nil {
		t.Fatalf("expected non-nil error initially")
	}

	s.Set(2)
	nilFlag.Set(true)
	aRuns = 0
	app.withPhase(phaseVerifyReadOnly, func() {
		if gotB := b.Get(cx); gotB != 21 {
			t.Fatalf("b.Get(cx) in VerifyReadOnly = %d, want 21", gotB)
		}
		if gotC := c.Get(cx); gotC != 22 {
			t.Fatalf("c.Get(cx) in VerifyReadOnly = %d, want 22", gotC)
		}
		if gotA := a.Peek(); gotA != 20 {
			t.Fatalf("a.Peek() in VerifyReadOnly = %d, want 20", gotA)
		}
		if aRuns != 1 {
			t.Fatalf("shared App.verifyCtx should evaluate diamond root a once, got %d", aRuns)
		}
		if gotErr := ifaceComp.Peek(); gotErr != nil {
			t.Fatalf("unbound/bound interface nil in VerifyReadOnly = %v, want nil", gotErr)
		}
	})
	if a.value != 10 || ifaceComp.value == nil {
		t.Fatalf("VerifyReadOnly mutated primary caches: a=%d iface=%v", a.value, ifaceComp.value)
	}
	// Orphan interface nil Computed rejects mid-evaluation VerifyReadOnly inversion;
	// explicit verifyReadContext and dep-bound Peek route read-only without mutating.
	ubNil := NewComputed[error](func(rc ReadContext) error {
		if nilFlag.Get(rc) {
			return nil
		}
		return compErr{code: 9}
	})
	app.withPhase(phaseVerifyReadOnly, func() {
		assertLifecyclePanic(t, "orphan interface nil Peek in VerifyReadOnly", func() {
			_ = ubNil.Peek()
		})
		if got := ubNil.Get(&verifyReadContext{app: app}); got != nil {
			t.Fatalf("orphan interface nil Get(vrc) = %v, want nil", got)
		}
	})
	if ubNil.core.hasValue || ubNil.core.ownerApp != nil || app.computedDepth != 0 {
		t.Fatalf("unbound interface nil Computed mutated during VerifyReadOnly")
	}
	nilFlag.Set(false)
	depNil := NewComputed[error](func(rc ReadContext) error {
		if nilFlag.Get(rc) {
			return nil
		}
		return compErr{code: 7}
	})
	if got := depNil.Peek(); got == nil {
		t.Fatalf("initial depNil.Peek() = nil, want non-nil")
	}
	nilFlag.Set(true)
	depNil.core.ownerApp = nil // keep depNil unbound while its recorded dep reaches app
	app.withPhase(phaseVerifyReadOnly, func() {
		if got := depNil.Peek(); got != nil {
			t.Fatalf("dep-bound interface nil Peek = %v, want nil", got)
		}
	})
	if depNil.core.ownerApp != nil || depNil.value == nil {
		t.Fatalf("dep-bound interface nil Computed mutated during VerifyReadOnly")
	}
}

// Covers R3 1 (R2 P1-1) & R3 3 (cross-app failed eval preserves old value, List lazy ring, Mounted isNilElem).
func TestR3NotifyPassPanicPreservesPeerEffectAndCrossAppValue(t *testing.T) {
	t.Parallel()
	app := newApp()
	cx := newCx(app)
	s := NewState(0)
	peerRuns := 0
	slot := &componentSlot{}
	// Attach badSel first and goodSel second so LIFO popSelector runs goodSel (enqueueing
	// peer Effect into pass.effects) before badSel panics in the same notifyPass.flush().
	badSel := NewSelector(func(rc ReadContext) int {
		v := s.Get(rc)
		if v == 1 {
			panic("sel panic in flush")
		}
		return v
	})
	var rBad readRecorder
	_ = badSel.Is(&Cx{app: app, readTarget: &rBad}, 0)
	rBad.reads[0].dep.depSubscribe(&testSub{})

	goodSel := NewSelector(func(rc ReadContext) int { return s.Get(rc) })
	Effect(cx.withScope(slot), func(ecx *Cx) func() {
		_ = goodSel.Is(ecx, 0)
		peerRuns++
		return nil
	})
	slot.commitMount(cx)

	scheduled := 0
	app.postHook = func() { scheduled++ }
	assertPanics(t, "notifyPass.flush with badSel panic", func() { s.Set(1) })
	if scheduled == 0 || len(app.pendingEffects) == 0 {
		t.Fatalf("peer Effect lost on notifyPass.flush panic: scheduled=%d pending=%d", scheduled, len(app.pendingEffects))
	}
	app.drainPost()
	if peerRuns != 2 {
		t.Fatalf("peer Effect did not execute after panic: runs=%d, want 2", peerRuns)
	}

	// Cross-app failure during evalComputed preserves previous cached value.
	app2 := newApp()
	cx2 := newCx(app2)
	s2 := NewState(99)
	_ = s2.Get(cx2)
	switchToOther := false
	sLocal := NewState(5)
	_ = sLocal.Get(cx)
	cKeep := NewComputed(func(rc ReadContext) int {
		if switchToOther {
			return s2.Get(rc)
		}
		return sLocal.Get(rc)
	})
	if got := cKeep.Peek(); got != 5 {
		t.Fatalf("initial cKeep = %d, want 5", got)
	}
	switchToOther = true
	sLocal.Set(6)
	assertLifecyclePanic(t, "cross-app evalComputed", func() { _ = cKeep.Peek() })
	if cKeep.value != 5 {
		t.Fatalf("failed cross-app evalComputed overwrote cached value to %d, want 5", cKeep.value)
	}

	// Empty List keeps ring nil until first edit; Mounted[C] uses pointer nilCheckable
	// and value nonNilValueElement for zero-reflection checks.
	empty := NewList[int]()
	if empty.ring != nil {
		t.Fatalf("fresh List must lazily allocate splice ring")
	}
	m := Mount(func(*InitContext) *lifeComp { return &lifeComp{} })
	var nv nonNilValueElement = m
	_ = nv
	var ncNil nilCheckable = (*Mounted[*lifeComp])(nil)
	var ncPtr nilCheckable = &m
	if !ncNil.isNilElem() || !isNilElement((*Mounted[*lifeComp])(nil)) {
		t.Fatalf("typed-nil *Mounted must report isNilElem() == true")
	}
	if ncPtr.isNilElem() || isNilElement(&m) || isNilElement(m) {
		t.Fatalf("non-nil Mounted pointer and value must report isNilElem() == false")
	}
	// OnMount self-unmount stops subsequent resource/effect activation.
	var actEvents []string
	var selfSlot *componentSlot
	selfComp := &unmountInMountComp{onMount: func() { selfSlot.commitUnmount() }}
	selfSlot = &componentSlot{
		comp:      selfComp,
		resources: []scopedLifecycle{&dummyResource{events: &actEvents, label: "skip"}},
		effects:   []*effectNode{{fn: func(*Cx) func() { actEvents = append(actEvents, "skipEff"); return nil }}},
	}
	selfSlot.commitMount(cx)
	if len(actEvents) != 1 || actEvents[0] != "resDispose:skip" {
		t.Fatalf("unmount inside OnMount must halt remaining activations, got %v", actEvents)
	}
}

type unmountInMountComp struct {
	onMount func()
}

func (u *unmountInMountComp) Build(*Cx) Element { return emptySlotSingleton }
func (u *unmountInMountComp) OnMount(*Cx)       { u.onMount() }
