package core

import (
	"errors"
	"math"
	"testing"
)

type opacity float32
type radians float64
type myComplex64 complex64
type myComplex128 complex128

type blankFieldStruct struct {
	_  any
	_  float64
	ID int
}

// Covers P0-1: named float/complex equality and Selector.normalizeKey.
func TestNamedFloatAndComplexEqualityAndSelector(t *testing.T) {
	t.Parallel()
	nan32 := opacity(math.NaN())
	nan64 := radians(math.NaN())
	nanC64 := myComplex64(complex(float32(math.NaN()), 1))
	nanC128 := myComplex128(complex(math.NaN(), 1))

	sOp := NewState(opacity(0.25))
	opHits := 0
	sOp.src.depSubscribe(&testSub{fn: func(bool) { opHits++ }})
	sOp.Set(opacity(0.75))
	if sOp.Peek() != opacity(0.75) || opHits != 1 {
		t.Fatalf("named float32 Set swallowed update: val=%v hits=%d", sOp.Peek(), opHits)
	}
	sOp.Set(nan32)
	sOp.Set(nan32)
	if opHits != 2 {
		t.Fatalf("named float32 NaN->NaN should skip: hits=%d", opHits)
	}

	sRad := NewState(radians(1.0))
	sRad.Set(radians(2.0))
	if sRad.Peek() != radians(2.0) {
		t.Fatalf("named float64 Set swallowed update: %v", sRad.Peek())
	}
	sRad.Set(nan64)
	sRad.Set(nan64)

	sC64 := NewState(myComplex64(complex(1, 2)))
	sC64.Set(myComplex64(complex(1, 3)))
	if sC64.Peek() != myComplex64(complex(1, 3)) {
		t.Fatalf("named complex64 Set swallowed update: %v", sC64.Peek())
	}
	c64Hits := 0
	sC64.src.depSubscribe(&testSub{fn: func(bool) { c64Hits++ }})
	sC64.Set(nanC64)
	sC64.Set(myComplex64(complex(float32(math.NaN()), 2)))
	if c64Hits != 2 {
		t.Fatalf("named complex64 NaN imag change should notify: hits=%d", c64Hits)
	}

	sC128 := NewState(myComplex128(complex(1, 2)))
	sC128.Set(myComplex128(complex(2, 2)))
	if sC128.Peek() != myComplex128(complex(2, 2)) {
		t.Fatalf("named complex128 Set swallowed update: %v", sC128.Peek())
	}
	c128Hits := 0
	sC128.src.depSubscribe(&testSub{fn: func(bool) { c128Hits++ }})
	sC128.Set(nanC128)
	sC128.Set(myComplex128(complex(math.NaN(), 2)))
	if c128Hits != 2 {
		t.Fatalf("named complex128 NaN imag change should notify: hits=%d", c128Hits)
	}

	// Verify equalAnyWithKind for named float/complex (propsSlot path).
	if equalAnyWithKind(cmpFloat32, opacity(0.2), opacity(0.8)) {
		t.Fatalf("equalAnyWithKind failed on unequal named float32")
	}
	if equalAnyWithKind(cmpFloat64, radians(1), radians(2)) {
		t.Fatalf("equalAnyWithKind failed on unequal named float64")
	}
	if equalAnyWithKind(cmpComplex64, nanC64, myComplex64(complex(float32(math.NaN()), 2))) {
		t.Fatalf("equalAnyWithKind failed on unequal named complex64")
	}
	if equalAnyWithKind(cmpComplex128, nanC128, myComplex128(complex(math.NaN(), 2))) {
		t.Fatalf("equalAnyWithKind failed on unequal named complex128")
	}

	// Named float and named complex Selector normalization (-0.0 -> +0.0).
	negZero32 := opacity(math.Copysign(0, -1))
	selOp := NewSelector(func(rc ReadContext) opacity { return sOp.Get(rc) })
	sOp.Set(negZero32)
	if !selOp.Is(nil, opacity(0)) {
		t.Fatalf("named float32 Selector did not normalize -0.0")
	}
	negZeroC := myComplex128(complex(math.Copysign(0, -1), math.Copysign(0, -1)))
	selC := NewSelector(func(rc ReadContext) myComplex128 { return sC128.Get(rc) })
	sC128.Set(negZeroC)
	if !selC.Is(nil, myComplex128(complex(0, 0))) {
		t.Fatalf("named complex128 Selector did not normalize -0.0")
	}
	negZeroC64 := myComplex64(complex(float32(math.Copysign(0, -1)), float32(math.Copysign(0, -1))))
	selC64 := NewSelector(func(rc ReadContext) myComplex64 { return sC64.Get(rc) })
	sC64.Set(negZeroC64)
	if !selC64.Is(nil, myComplex64(complex(0, 0))) {
		t.Fatalf("named complex64 Selector did not normalize -0.0")
	}
}

// Covers P0-2: multi-hop Cold->Hot activate() / depIsStale() and Effect reading Cold Computed then writing State.
func TestMultiHopColdActivationAndEffectColdComputedWrite(t *testing.T) {
	t.Parallel()
	app := newApp()
	cx := newCx(app)

	s := NewState(1)
	a := NewComputed(func(rc ReadContext) int { return s.Get(rc) * 10 })
	b := NewComputed(func(rc ReadContext) int { return a.Get(rc) + 1 })

	// Prime both Computed nodes while cold.
	if got := b.Peek(); got != 11 {
		t.Fatalf("initial b.Peek() = %d, want 11", got)
	}
	// Mutate upstream while both A and B are cold.
	s.Set(2)
	// Activate B directly via Effect without pulling A or B first.
	slot := &componentSlot{}
	seen := 0
	eff := Effect(cx.withScope(slot), func(ecx *Cx) func() {
		seen = b.Get(ecx)
		return nil
	})
	slot.commitMount(cx)
	if seen != 21 {
		t.Fatalf("cold->hot B got %d, want 21", seen)
	}
	s.Set(3)
	app.drainPost()
	if seen != 31 {
		t.Fatalf("subsequent update on B got %d, want 31", seen)
	}
	eff.Dispose()

	// Also verify ReadTracker multi-hop cold->hot activation.
	s2 := NewState(1)
	ca := NewComputed(func(rc ReadContext) int { return s2.Get(rc) * 2 })
	tr := NewReadTracker()
	tr.Track(cx, func(rc ReadContext) { _ = ca.Get(rc) })
	v0 := tr.Version(cx)
	s2.Set(5)
	// Activate tracker directly by subscribing an Effect.
	slot2 := &componentSlot{}
	trRuns := 0
	eff2 := Effect(cx.withScope(slot2), func(ecx *Cx) func() {
		_ = tr.Version(ecx)
		trRuns++
		return nil
	})
	slot2.commitMount(cx)
	if tr.Version(nil) <= v0 || trRuns != 1 {
		t.Fatalf("cold->hot ReadTracker stale: v=%d v0=%d runs=%d", tr.Version(nil), v0, trRuns)
	}
	s2.Set(6)
	app.drainPost()
	if trRuns != 2 {
		t.Fatalf("ReadTracker did not fire after reactivation: runs=%d", trRuns)
	}
	eff2.Dispose()

	// Effect first run reads a Cold Computed and writes its upstream State -> must re-run and observe new value.
	src := NewState(1)
	cold := NewComputed(func(rc ReadContext) int { return src.Get(rc) * 100 })
	var observed []int
	slot3 := &componentSlot{}
	Effect(cx.withScope(slot3), func(ecx *Cx) func() {
		v := cold.Get(ecx)
		observed = append(observed, v)
		if v == 100 {
			src.Set(2)
		}
		return nil
	})
	slot3.commitMount(cx)
	app.drainPost()
	if len(observed) != 2 || observed[0] != 100 || observed[1] != 200 {
		t.Fatalf("Effect reading cold Computed then writing State observed %v, want [100 200]", observed)
	}
}

// Covers P0-3 and P0-6: multiple cold readers on the same Selector key and distinct complex NaN buckets.
func TestSelectorSharedColdBucketsAndComplexNaNIsolation(t *testing.T) {
	t.Parallel()
	app := newApp()
	cx := newCx(app)
	active := NewState(1)
	sel := NewSelector(func(rc ReadContext) int { return active.Get(rc) })

	// Two separate cold reads for the same key before either subscribes.
	var r1, r2 readRecorder
	_ = sel.Is(&Cx{app: app, readTarget: &r1}, 1)
	_ = sel.Is(&Cx{app: app, readTarget: &r2}, 1)
	// Also test activating two independently created selectorKeyNodes for the same key.
	b1 := &selectorKeyNode[int]{parent: sel, key: 1}
	b2 := &selectorKeyNode[int]{parent: sel, key: 1}
	sub1, sub2 := &testSub{}, &testSub{}
	b1.depSubscribe(sub1)
	b2.depSubscribe(sub2)
	active.Set(2)
	if sub1.hits != 1 || sub2.hits != 1 {
		t.Fatalf("both chained buckets must wake: sub1=%d sub2=%d", sub1.hits, sub2.hits)
	}
	b1.depUnsubscribe(sub1)
	active.Set(1)
	if sub1.hits != 1 || sub2.hits != 2 {
		t.Fatalf("unlinking b1 must leave b2 active: sub1=%d sub2=%d", sub1.hits, sub2.hits)
	}
	b2.depUnsubscribe(sub2)
	if len(sel.buckets) != 0 || active.src.subs.len() != 0 {
		t.Fatalf("expected clean detach after unlinking both buckets")
	}

	// Complex NaN keys with different imaginary parts must use separate specialBuckets.
	nan := math.NaN()
	k1 := complex(nan, 1)
	k2 := complex(nan, 2)
	cs := NewState(k1)
	csel := NewSelector(func(rc ReadContext) complex128 { return cs.Get(rc) })
	var cr1, cr2 readRecorder
	_ = csel.Is(&Cx{app: app, readTarget: &cr1}, k1)
	_ = csel.Is(&Cx{app: app, readTarget: &cr2}, k2)
	csub1, csub2 := &testSub{}, &testSub{}
	cr1.reads[0].dep.depSubscribe(csub1)
	cr2.reads[0].dep.depSubscribe(csub2)
	if csel.nanBucket != nil || len(csel.specialBuckets) != 2 {
		t.Fatalf("complex NaN must use specialBuckets, not nanBucket (len=%d)", len(csel.specialBuckets))
	}
	cs.Set(k2)
	if csub1.hits != 1 || csub2.hits != 1 {
		t.Fatalf("k1->k2 should wake both k1 and k2 specialBuckets: %d %d", csub1.hits, csub2.hits)
	}
	// Switching to a third NaN key (nan, 3) should wake k2 only, not k1.
	cs.Set(complex(nan, 3))
	if csub1.hits != 1 || csub2.hits != 2 {
		t.Fatalf("k2->k3 should wake k2 only: csub1=%d csub2=%d", csub1.hits, csub2.hits)
	}
	cr1.reads[0].dep.depUnsubscribe(csub1)
	cr2.reads[0].dep.depUnsubscribe(csub2)
	if len(csel.specialBuckets) != 0 {
		t.Fatalf("expected specialBuckets empty after detach")
	}

	// Chained scalar NaN buckets.
	fs := NewState(nan)
	fsel := NewSelector(func(rc ReadContext) float64 { return fs.Get(rc) })
	if !fsel.Is(nil, nan) {
		t.Fatalf("expected scalar NaN selector primed")
	}
	nb1 := &selectorKeyNode[float64]{parent: fsel, key: nan, special: true}
	nb2 := &selectorKeyNode[float64]{parent: fsel, key: nan, special: true}
	ns1, ns2 := &testSub{}, &testSub{}
	nb1.depSubscribe(ns1)
	nb2.depSubscribe(ns2)
	fs.Set(1.0)
	if ns1.hits != 1 || ns2.hits != 1 {
		t.Fatalf("chained NaN buckets must both wake: %d %d", ns1.hits, ns2.hits)
	}
	nb1.depUnsubscribe(ns1)
	nb2.depUnsubscribe(ns2)
	if fsel.nanBucket != nil {
		t.Fatalf("nanBucket must be nil after detach")
	}
	_ = cx
}

// Covers P0-4, P0-5, P1-2, P1-6, P2-4, P2-5.
func TestEffectCheckCleanListLateBindEnvScopeAndDisposedSlot(t *testing.T) {
	t.Parallel()
	app := newApp()
	cx := newCx(app)

	// P0-4: MountWith uncomparable props projected via Computed to Effect => 0 cleanup / 0 rerun.
	var comp *propsComp
	m1 := MountWith(uncompProps{Label: "Save", OnClick: func() {}}, func(_ *InitContext, props ReadSource[uncompProps]) *propsComp {
		comp = &propsComp{
			label: NewComputed(func(rc ReadContext) string { return props.Get(rc).Label }),
		}
		return comp
	})
	slot := newComponentSlot(m1)
	effRuns, effCleanups := 0, 0
	Effect(cx.withScope(slot), func(ecx *Cx) func() {
		_ = comp.label.Get(ecx)
		effRuns++
		return func() { effCleanups++ }
	})
	slot.commitMount(cx)
	if effRuns != 1 || effCleanups != 0 {
		t.Fatalf("initial Effect runs=%d cleanups=%d", effRuns, effCleanups)
	}
	m2 := MountWith(uncompProps{Label: "Save", OnClick: func() {}}, func(_ *InitContext, _ ReadSource[uncompProps]) *propsComp { return nil })
	slot.updatePropsFromMounted(m2.updateProps)
	app.drainPost()
	if effRuns != 1 || effCleanups != 0 {
		t.Fatalf("Effect must Check->Clean cutoff without cleanup/rerun: runs=%d cleanups=%d", effRuns, effCleanups)
	}
	m3 := MountWith(uncompProps{Label: "Submit", OnClick: func() {}}, func(_ *InitContext, _ ReadSource[uncompProps]) *propsComp { return nil })
	slot.updatePropsFromMounted(m3.updateProps)
	app.drainPost()
	if effRuns != 2 || effCleanups != 1 {
		t.Fatalf("Effect must rerun when projected label changes: runs=%d cleanups=%d", effRuns, effCleanups)
	}

	// P0-5: List -> Cold Computed -> Effect late binding sets l.ownerApp and enforces phases.
	list := NewList(1, 2)
	listLen := NewComputed(func(rc ReadContext) int { return list.Len(rc) })
	_ = listLen.Peek() // cold, unbound
	if list.ownerApp != nil {
		t.Fatalf("cold List should stay unbound")
	}
	listSlot := &componentSlot{}
	seenLen := 0
	Effect(cx.withScope(listSlot), func(ecx *Cx) func() {
		seenLen = listLen.Get(ecx)
		return nil
	})
	listSlot.commitMount(cx)
	if list.ownerApp != app || seenLen != 2 {
		t.Fatalf("List late bind failed: owner=%v len=%d", list.ownerApp, seenLen)
	}
	list.Splice(2, 0, 3)
	app.drainPost()
	if seenLen != 3 {
		t.Fatalf("List splice after late bind did not trigger Effect: got %d", seenLen)
	}
	app.withPhase(phaseBuild, func() {
		assertLifecyclePanic(t, "late-bound List.Set in Build", func() { list.Set(0, 99) })
	})

	// P1-2: Effect retains scope and env across reruns + typed-nil Scope panics + phase check precedes nil fn no-op.
	var typedNilCx *Cx
	var typedNilIC *InitContext
	assertPanics(t, "Effect typed-nil *Cx", func() { Effect(typedNilCx, func(*Cx) func() { return nil }) })
	assertPanics(t, "Effect typed-nil *InitContext", func() { Effect(typedNilIC, func(*Cx) func() { return nil }) })
	app.withPhase(phaseBuild, func() {
		assertLifecyclePanic(t, "Effect(cx, nil) in Build", func() { Effect(cx, nil) })
	})

	envKey := NewEnvironmentKey("default")
	envDep := &sourceCore{}
	trigger := NewState(0)
	envVal := ""
	nestedRan := 0
	envSlot := &componentSlot{}
	envCx := cx.withScope(envSlot).withEnv(envKey.id, "theme-dark", envDep)
	Effect(envCx, func(ecx *Cx) func() {
		v := trigger.Get(ecx)
		envVal = ReadEnvironment(ecx, envKey)
		if v == 1 {
			Effect(ecx, func(*Cx) func() {
				nestedRan++
				return nil
			})
		}
		return nil
	})
	envSlot.commitMount(envCx)
	trigger.Set(1)
	app.drainPost()
	if envVal != "theme-dark" || nestedRan != 1 {
		t.Fatalf("Effect lost env/scope on rerun: env=%q nestedRan=%d", envVal, nestedRan)
	}

	// P2-5: registerScopeResource after unmount must reject and mark Effect disposed.
	envSlot.commitUnmount()
	lateRan := 0
	lateHandle := Effect(cx.withScope(envSlot), func(*Cx) func() {
		lateRan++
		return nil
	})
	app.drainPost()
	if lateRan != 0 || !lateHandle.node.disposed {
		t.Fatalf("Effect on unmounted slot must not run: ran=%d disposed=%v", lateRan, lateHandle.node.disposed)
	}

	// P2-4: contentSrc observer sees updated lenDep version during Splice.
	l2 := NewList(1)
	sawLenVer := uint64(0)
	l2.contentDep.depSubscribe(&testSub{fn: func(bool) { sawLenVer = l2.lenDep.src.version }})
	l2.Splice(1, 0, 2)
	if sawLenVer != 1 {
		t.Fatalf("contentSrc observer saw stale lenDep version %d, want 1", sawLenVer)
	}
}

// Covers P0-7, P0-8, P1-1.
func TestPanicQueuedResetReadTrackerPullAndSubListReentrantNotify(t *testing.T) {
	t.Parallel()
	app := newApp()
	cx := newCx(app)

	// P0-7: Selector panic during flush must clear queued flag for remaining selectors in same pass.
	s := NewState(0)
	badSel := NewSelector(func(rc ReadContext) int {
		v := s.Get(rc)
		if v == 1 {
			panic("selector boom")
		}
		return v
	})
	goodSel := NewSelector(func(rc ReadContext) int { return s.Get(rc) })
	badSub, goodSub := &testSub{}, &testSub{}
	var rBad, rGood readRecorder
	_ = badSel.Is(&Cx{app: app, readTarget: &rBad}, 0)
	_ = goodSel.Is(&Cx{app: app, readTarget: &rGood}, 0)
	rBad.reads[0].dep.depSubscribe(badSub)
	rGood.reads[0].dep.depSubscribe(goodSub)
	assertPanics(t, "selector panic in Set", func() { s.Set(1) })
	if badSel.sel.queued || goodSel.sel.queued {
		t.Fatalf("queued flag leaked after Selector panic: bad=%v good=%v", badSel.sel.queued, goodSel.sel.queued)
	}
	s.Set(2)
	if badSub.hits != 1 || goodSub.hits != 1 {
		t.Fatalf("selectors did not recover after panic: bad=%d good=%d", badSub.hits, goodSub.hits)
	}

	// P0-7: Effect panic in drainPendingEffects must not leave peer Effect stuck queued.
	es := NewState(0)
	peerRuns := 0
	slot := &componentSlot{}
	Effect(cx.withScope(slot), func(ecx *Cx) func() {
		if es.Get(ecx) == 1 {
			panic("effect boom")
		}
		return nil
	})
	Effect(cx.withScope(slot), func(ecx *Cx) func() {
		_ = es.Get(ecx)
		peerRuns++
		return nil
	})
	slot.commitMount(cx)
	es.Set(1)
	assertPanics(t, "effect panic in drainPost", func() { app.drainPost() })
	es.Set(2)
	app.drainPost()
	if peerRuns != 2 {
		t.Fatalf("peer Effect stuck queued after panic: runs=%d, want 2", peerRuns)
	}

	// P0-8: ReadTracker.pull panic in dep[1] must not swallow dep[0]'s version change.
	d0 := NewState(1)
	boom := false
	d1 := NewComputed(func(rc ReadContext) int {
		if boom {
			panic("dep1 boom")
		}
		return 10
	})
	tr := NewReadTracker()
	tr.Track(cx, func(rc ReadContext) {
		_ = d0.Get(rc)
		_ = d1.Get(rc)
	})
	v0 := tr.Version(cx)
	boom = true
	d0.Set(2)
	d1.core.state = computedDirty
	assertPanics(t, "ReadTracker.pull mid panic", func() { _ = tr.Version(nil) })
	boom = false
	if tr.Version(nil) <= v0 {
		t.Fatalf("ReadTracker.pull swallowed d0 change after d1 panic")
	}

	// P1-1: subList.notify snapshot safety (> 16 subscribers heap path + reentrant unsubscribe).
	var sl subList
	const count = 20
	subs := make([]*testSub, count)
	hits := 0
	for i := range count {
		idx := i
		subs[idx] = &testSub{fn: func(bool) {
			hits++
			if idx == 0 {
				sl.remove(subs[0])
				sl.remove(subs[1])
			}
		}}
		sl.add(subs[idx])
	}
	var pass notifyPass
	sl.notify(&pass, true)
	if hits != count {
		t.Fatalf("reentrant subList.notify missed subscribers: hits=%d want=%d", hits, count)
	}
}

// Covers P1-3, P1-4, P1-5, P2-1, P2-2.
func TestInterfaceNilEnvUnboundOwnerCaptureVerifyCycleAndBlankFields(t *testing.T) {
	t.Parallel()
	app1 := newApp()
	app2 := newApp()
	cx1 := newCx(app1)
	cx2 := newCx(app2)

	// P1-3: interface EnvironmentKey[error] supports explicit nil value.
	errDefault := errors.New("default")
	errKey := NewEnvironmentKey[error](errDefault)
	envEl := WithEnvironment(errKey, nil, &stubElem{}).(*envElement)
	if !envEl.equal(nil, nil) || envEl.equal(nil, errDefault) {
		t.Fatalf("interface envElement.equal failed for nil")
	}
	envCx := cx1.withEnv(errKey.id, nil, nil)
	if got := ReadEnvironment(envCx, errKey); got != nil {
		t.Fatalf("ReadEnvironment returned %v, want explicit nil", got)
	}

	// P1-4: unbound Computed inherits ownerApp from upstream and refuses cross-App without polluting unbound deps.
	sApp1 := NewState(1)
	_ = sApp1.Get(cx1)
	sUnbound := NewState(2)
	sApp2 := NewState(3)
	_ = sApp2.Get(cx2)
	badComp := NewComputed(func(rc ReadContext) int {
		return sApp1.Get(rc) + sUnbound.Get(rc) + sApp2.Get(rc)
	})
	assertLifecyclePanic(t, "unbound Computed cross-app conflict", func() { _ = badComp.Peek() })
	if badComp.core.ownerApp != nil || sUnbound.src.ownerApp != nil {
		t.Fatalf("failed cross-app bind polluted ownerApp")
	}

	// Two-phase depBind on existing Cold Computed graph.
	coldInner := NewComputed(func(rc ReadContext) int { return sApp1.Get(rc) })
	_ = coldInner.Peek() // inherits app1 cleanly
	if coldInner.core.ownerApp != app1 {
		t.Fatalf("cold Computed did not inherit upstream ownerApp")
	}
	assertLifecyclePanic(t, "cold Computed rejected by app2", func() { _ = coldInner.Get(cx2) })

	// D4481: orphan ReadTracker.Track(nil, fn) rejects mid-evaluation VerifyReadOnly inversion;
	// explicit verifyReadContext or a tracker already reaching app1 enters read-only at entry.
	roTracker := NewReadTracker()
	app1.withPhase(phaseVerifyReadOnly, func() {
		assertLifecyclePanic(t, "orphan Track(nil) hitting VerifyReadOnly", func() {
			roTracker.Track(nil, func(rc ReadContext) { _ = sApp1.Get(rc) })
		})
		roTracker.Track(&verifyReadContext{app: app1}, func(rc ReadContext) {
			if !IsVerifyReadOnly(rc) {
				t.Fatalf("expected IsVerifyReadOnly(rc) == true under verifyReadContext")
			}
			_ = sApp1.Get(rc)
		})
	})
	if len(roTracker.deps) != 0 || app1.computedDepth != 0 {
		t.Fatalf("Track during VerifyReadOnly mutated deps=%d or leaked depth=%d", len(roTracker.deps), app1.computedDepth)
	}
	boundDepState := NewState(1)
	boundDepTracker := NewReadTracker()
	boundDepTracker.Track(nil, func(rc ReadContext) { _ = boundDepState.Get(rc) })
	_ = boundDepState.Get(cx1) // bind leaf only; tracker remains unbound
	app1.withPhase(phaseVerifyReadOnly, func() {
		boundDepTracker.Track(nil, func(rc ReadContext) {
			if !IsVerifyReadOnly(rc) {
				t.Fatalf("expected IsVerifyReadOnly(rc) == true for tracker reaching read-only app")
			}
			_ = sApp1.Get(rc)
		})
	})
	if boundDepTracker.ownerApp != nil || len(boundDepTracker.deps) != 1 || app1.computedDepth != 0 {
		t.Fatalf("bound-dep Track(nil) in VerifyReadOnly mutated state: owner=%p deps=%d depth=%d", boundDepTracker.ownerApp, len(boundDepTracker.deps), app1.computedDepth)
	}

	// P1-5: ReadTracker.depPeekVersionReadOnly catches cycles via vrc.checks sentinel.
	cycTr := NewReadTracker()
	cycTr.deps = []depRecord{{dep: cycTr, version: 0}}
	assertPanics(t, "ReadTracker verifyReadContext cycle", func() {
		_ = cycTr.Version(&verifyReadContext{app: app1})
	})

	// P2-1: struct blank field '_' is ignored in cmp classification and equality.
	if got := classifyCmpKind[blankFieldStruct](); got != cmpDirect {
		t.Fatalf("blankFieldStruct classified as %d, want cmpDirect", got)
	}
	if !valuesEqual(blankFieldStruct{ID: 1}, blankFieldStruct{ID: 1}) {
		t.Fatalf("blankFieldStruct valuesEqual mismatch")
	}

	// P2-2: typed-nil *Cx enforces Peek phase checks.
	var nilCx *Cx
	app1.withPhase(phaseBuild, func() {
		assertLifecyclePanic(t, "State.Get((*Cx)(nil)) in Build", func() { _ = sApp1.Get(nilCx) })
		assertLifecyclePanic(t, "Computed.Get((*Cx)(nil)) in Build", func() { _ = coldInner.Get(nilCx) })
	})
}
