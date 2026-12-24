package core

import (
	"slices"
	"testing"
)

func TestListIndependentLenContentAndSpliceRing(t *testing.T) {
	t.Parallel()
	app := newApp()
	cx := newCx(app)
	l := NewList(1, 2, 3)
	lenSub := &testSub{}
	contentSub := &testSub{}

	var lenRec, contentRec readRecorder
	lenCx := &Cx{app: app, readTarget: &lenRec}
	contentCx := &Cx{app: app, readTarget: &contentRec}
	if l.Len(lenCx) != 3 {
		t.Fatalf("Len = %d, want 3", l.Len(nil))
	}
	if l.At(contentCx, 1) != 2 {
		t.Fatalf("At(1) = %d, want 2", l.PeekAt(1))
	}
	// Version shares contentSrc with At (1 deduplicated edge).
	_ = l.Version(contentCx)
	if len(contentRec.reads) != 1 {
		t.Fatalf("At and Version should share one content edge, got %d", len(contentRec.reads))
	}
	lenRec.reads[0].dep.depSubscribe(lenSub)
	contentRec.reads[0].dep.depSubscribe(contentSub)

	// Set wakes contentSub only, never lenSub.
	l.Set(1, 20)
	if lenSub.hits != 0 || contentSub.hits != 1 {
		t.Fatalf("Set wake mismatch: len=%d content=%d", lenSub.hits, contentSub.hits)
	}
	if l.peekLenInternal() != 3 {
		t.Fatalf("peekLenInternal mismatch")
	}

	// PeekSlice returns defensive copy; PeekRange stops early.
	cp := l.PeekSlice()
	cp[0] = 999
	if l.PeekAt(0) != 1 {
		t.Fatalf("PeekSlice mutation leaked into List")
	}
	visited := 0
	l.PeekRange(func(i, _ int) bool {
		visited++
		return i < 1
	})
	if visited != 2 {
		t.Fatalf("PeekRange early stop visited %d, want 2", visited)
	}

	// No-op splice records nothing.
	vBefore := l.Version(nil)
	l.Splice(1, 0)
	if l.Version(nil) != vBefore {
		t.Fatalf("no-op Splice must not advance version")
	}

	// Bounds checks.
	assertPanics(t, "List.Set oob", func() { l.Set(3, 1) })
	assertPanics(t, "List.At oob", func() { _ = l.At(nil, -1) })
	assertPanics(t, "List.Splice oob", func() { l.Splice(2, 5) })

	// Exact splice ring boundaries: 256 succeeds, 257 falls back.
	ringList := NewList[int]()
	for i := range defaultListSpliceRingCap {
		ringList.Splice(i, 0, i)
	}
	splices, cur, ok := ringList.SplicesSince(0)
	if !ok || cur != defaultListSpliceRingCap || len(splices) != defaultListSpliceRingCap {
		t.Fatalf("cap=%d SplicesSince(0) = (len=%d cur=%d ok=%v)", defaultListSpliceRingCap, len(splices), cur, ok)
	}
	// Up-to-date query returns nil, cur, true.
	if sp, c, same := ringList.SplicesSince(cur); !same || sp != nil || c != cur {
		t.Fatalf("up-to-date SplicesSince unexpected: %v %d %v", sp, c, same)
	}
	// Overflow by 1 (cap + 1 = 257).
	ringList.Splice(0, 0, -1)
	if _, c, ok := ringList.SplicesSince(0); ok || c != defaultListSpliceRingCap+1 {
		t.Fatalf("cap+1 overflow must return ok=false, got ok=%v cur=%d", ok, c)
	}
	if sp, _, ok := ringList.SplicesSince(1); !ok || len(sp) != defaultListSpliceRingCap {
		t.Fatalf("SplicesSince(1) after 257 edits should still fit ring, ok=%v len=%d", ok, len(sp))
	}
	// Replace resets ring baseline.
	ringList.Replace([]int{10, 20})
	if _, _, ok := ringList.SplicesSince(defaultListSpliceRingCap + 1); ok {
		t.Fatalf("SplicesSince crossing Replace must return ok=false")
	}
	// Ahead version returns ok=false.
	if _, _, ok := ringList.SplicesSince(99999); ok {
		t.Fatalf("SplicesSince ahead version must return ok=false")
	}
	_ = cx
}

type lifeComp struct {
	events *[]string
	name   string
	ic     *InitContext
}

func (c *lifeComp) Build(*Cx) Element { return emptySlotSingleton }
func (c *lifeComp) OnMount(cx *Cx) {
	*c.events = append(*c.events, "mount:"+c.name)
	Effect(cx, func(*Cx) func() {
		*c.events = append(*c.events, "postEffect:"+c.name)
		return func() { *c.events = append(*c.events, "postCleanup:"+c.name) }
	})
}
func (c *lifeComp) OnUnmount() { *c.events = append(*c.events, "unmount:"+c.name) }

type dummyResource struct {
	events *[]string
	label  string
}

func (d *dummyResource) activate(*Cx) { *d.events = append(*d.events, "resActivate:"+d.label) }
func (d *dummyResource) dispose()     { *d.events = append(*d.events, "resDispose:"+d.label) }

func TestComponentTwoPhaseActivationLIFOAndDiscard(t *testing.T) {
	t.Parallel()
	app := newApp()
	cx := newCx(app)
	var events []string
	m := Mount(func(ic *InitContext) *lifeComp {
		ic.registerScopeResource(&dummyResource{events: &events, label: "r1"})
		Effect(ic, func(*Cx) func() {
			events = append(events, "eff1")
			return func() { events = append(events, "cleanup1") }
		})
		Effect(ic, func(*Cx) func() {
			events = append(events, "eff2")
			return func() { events = append(events, "cleanup2") }
		})
		return &lifeComp{events: &events, name: "A", ic: ic}
	}).Key("k/1").GlobalKey(NewGlobalKey()).ID("id1").ScopeID("scope1")

	slot := newComponentSlot(m)
	if len(events) != 0 {
		t.Fatalf("Phase A init must run zero side effects, got %v", events)
	}
	slot.commitMount(cx)
	wantMount := []string{"mount:A", "resActivate:r1", "eff1", "eff2"}
	if !slices.Equal(events, wantMount) {
		t.Fatalf("commitMount order = %v, want %v", events, wantMount)
	}
	app.drainPost()
	if events[len(events)-1] != "postEffect:A" {
		t.Fatalf("OnMount-registered Effect should run via drainPost, got %v", events)
	}
	events = nil
	slot.commitUnmount()
	wantUnmount := []string{"postCleanup:A", "cleanup2", "cleanup1", "resDispose:r1", "unmount:A"}
	if !slices.Equal(events, wantUnmount) {
		t.Fatalf("commitUnmount LIFO order = %v, want %v", events, wantUnmount)
	}
	// Idempotent second unmount.
	events = nil
	slot.commitUnmount()
	if len(events) != 0 {
		t.Fatalf("second commitUnmount must be idempotent, got %v", events)
	}

	// Uncommitted discard triggers zero cleanup and zero OnUnmount.
	var discardEvents []string
	discardSlot := newComponentSlot(Mount(func(ic *InitContext) *lifeComp {
		Effect(ic, func(*Cx) func() {
			discardEvents = append(discardEvents, "shouldNotRun")
			return func() { discardEvents = append(discardEvents, "shouldNotCleanup") }
		})
		return &lifeComp{events: &discardEvents, name: "D"}
	}))
	discardSlot.discard()
	discardSlot.commitMount(cx)
	if len(discardEvents) != 0 {
		t.Fatalf("discarded slot must run zero callbacks, got %v", discardEvents)
	}

	// Empty-argument contracts.
	assertPanics(t, "Mount(nil)", func() { Mount[*lifeComp](nil) })
	assertPanics(t, "MountWith(nil)", func() { MountWith[int, *lifeComp](1, nil) })
	assertPanics(t, "Effect(nil scope)", func() { Effect(nil, func(*Cx) func() { return nil }) })
	if Func(nil) != emptySlotSingleton {
		t.Fatalf("Func(nil) must return emptySlotSingleton")
	}
	if got := Effect(&InitContext{}, nil); got != (EffectHandle{}) {
		t.Fatalf("Effect(scope, nil) must return zero handle")
	}
}

type uncompProps struct {
	Label   string
	OnClick func()
}

type propsComp struct {
	label *Computed[string]
}

func (p *propsComp) Build(cx *Cx) Element {
	_ = p.label.Get(cx)
	return emptySlotSingleton
}

func TestMountWithUncomparablePropsProjection(t *testing.T) {
	t.Parallel()
	app := newApp()
	cx := newCx(app)
	var projRuns int
	var comp *propsComp
	m1 := MountWith(uncompProps{Label: "Save", OnClick: func() {}}, func(_ *InitContext, props ReadSource[uncompProps]) *propsComp {
		comp = &propsComp{
			label: NewComputed(func(rc ReadContext) string {
				projRuns++
				return props.Get(rc).Label
			}),
		}
		return comp
	})
	slot := newComponentSlot(m1)
	if got := comp.label.Get(cx); got != "Save" || projRuns != 1 {
		t.Fatalf("initial projection = %q runs=%d", got, projRuns)
	}
	// New uncomparable callback with same Label: propsSlot notifies, but projected Computed
	// stays equal ("Save") so version does not change.
	m2 := MountWith(uncompProps{Label: "Save", OnClick: func() {}}, func(_ *InitContext, props ReadSource[uncompProps]) *propsComp { return nil })
	vBefore := comp.label.core.version
	if !slot.updatePropsFromMounted(m2.updateProps) {
		t.Fatalf("uncomparable props should trigger propsSlot update")
	}
	if got := comp.label.Peek(); got != "Save" || comp.label.core.version != vBefore {
		t.Fatalf("projected label version should remain %d, got %d (%q)", vBefore, comp.label.core.version, got)
	}
}

func TestBatchEffectsSelfDisposeAndMaxDepth(t *testing.T) {
	t.Parallel()
	t.Run("parallel_app_1", func(t *testing.T) {
		t.Parallel()
		app := newApp()
		cx := newCx(app)
		a := NewState(0)
		b := NewState(0)
		runs := 0
		slot := &componentSlot{}
		Effect(cx.withScope(slot), func(ecx *Cx) func() {
			_ = a.Get(ecx)
			_ = b.Get(ecx)
			runs++
			return nil
		})
		slot.commitMount(cx)
		if runs != 1 {
			t.Fatalf("expected initial run=1, got %d", runs)
		}
		postCalls := 0
		app.postHook = func() { postCalls++ }
		cx.Batch(func() {
			a.Set(1)
			b.Set(2)
			app.Batch(func() {
				a.Set(3)
			})
		})
		if postCalls != 1 {
			t.Fatalf("expected single postHook schedule after nested Batch, got %d", postCalls)
		}
		app.drainPost()
		if runs != 2 {
			t.Fatalf("expected single coalesced Effect run after Batch, got %d", runs)
		}
	})

	t.Run("parallel_app_2_self_dispose", func(t *testing.T) {
		t.Parallel()
		app := newApp()
		cx := newCx(app)
		s := NewState(0)
		runs, cleanups := 0, 0
		var handle EffectHandle
		slot := &componentSlot{}
		handle = Effect(cx.withScope(slot), func(ecx *Cx) func() {
			v := s.Get(ecx)
			runs++
			if v == 1 {
				handle.Dispose()
			}
			return func() { cleanups++ }
		})
		slot.commitMount(cx)
		s.Set(1)
		app.drainPost()
		if runs != 2 || cleanups != 2 {
			t.Fatalf("self-dispose should run returned cleanup once: runs=%d cleanups=%d", runs, cleanups)
		}
		s.Set(2)
		app.drainPost()
		if runs != 2 {
			t.Fatalf("disposed Effect must not rerun, got %d", runs)
		}
	})

	t.Run("cascade_depth_32_ok_33_diag", func(t *testing.T) {
		t.Parallel()
		runDrainDepth := func(maxCascades int, wantDiag bool) {
			app := newApp()
			cx := newCx(app)
			s := NewState(-1)
			slot := &componentSlot{}
			Effect(cx.withScope(slot), func(ecx *Cx) func() {
				v := s.Get(ecx)
				if v >= 0 && v < maxCascades {
					s.Set(v + 1)
				}
				return nil
			})
			slot.commitMount(cx)
			s.Set(0)
			app.drainPost()
			if (len(app.errLedger.entries) > 0) != wantDiag {
				t.Fatalf("maxCascades=%d diagnostics=%v wantDiag=%v", maxCascades, app.errLedger.entries, wantDiag)
			}
		}
		// 31 cascades => 32 total flush rounds (depth 0..31) => OK.
		runDrainDepth(maxEffectFlushDepth-1, false)
		// 32 cascades => 33rd round attempted at depth==32 => diagnostic recorded.
		runDrainDepth(maxEffectFlushDepth, true)
	})

	t.Run("post_queue_and_background_effect", func(t *testing.T) {
		t.Parallel()
		app := newApp()
		cx := newCx(app)
		ran := false
		if !app.post(func() { ran = true }) {
			t.Fatalf("app.post returned false")
		}
		if ran {
			t.Fatalf("app.post must wait for drainPost")
		}
		app.drainPost()
		if !ran {
			t.Fatalf("app.post callback did not run on drainPost")
		}
		// Pure background Effect driven solely by State.Set -> postHook -> drainPost.
		bg := NewState(1)
		got := 0
		slot := &componentSlot{}
		Effect(cx.withScope(slot), func(ecx *Cx) func() {
			got = bg.Get(ecx)
			return nil
		})
		slot.commitMount(cx)
		scheduled := 0
		app.postHook = func() { scheduled++ }
		bg.Set(99)
		if scheduled != 1 {
			t.Fatalf("expected background Effect to trigger postHook once, got %d", scheduled)
		}
		app.drainPost()
		if got != 99 {
			t.Fatalf("background Effect got %d, want 99", got)
		}
	})
}
