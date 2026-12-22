//go:build !ambi_dev && !race

package core

import "testing"

func TestStateSetCmpDirectZeroAllocs(t *testing.T) {
	s := NewState(0)
	toggle := false
	allocs := testing.AllocsPerRun(100, func() {
		toggle = !toggle
		if toggle {
			s.Set(1)
		} else {
			s.Set(2)
		}
	})
	if allocs != 0 {
		t.Fatalf("cmpDirect State.Set allocated %v allocs/op, want 0", allocs)
	}
}

func TestEscapePathSegmentFastPathZeroAllocs(t *testing.T) {
	const seg = "plain-segment-without-special-chars"
	allocs := testing.AllocsPerRun(100, func() {
		_ = EscapePathSegment(seg)
	})
	if allocs != 0 {
		t.Fatalf("EscapePathSegment fast path allocated %v allocs/op, want 0", allocs)
	}
}

func TestComputedGetAndSelectorIsZeroAllocs(t *testing.T) {
	app := newApp()
	cx := newCx(app)
	s := NewState(42)
	c := NewComputed(func(rc ReadContext) int { return s.Get(rc) * 2 })
	sel := NewSelector(func(rc ReadContext) int { return s.Get(rc) })
	var rec readRecorder
	subCx := &Cx{app: app, readTarget: &rec}
	_ = c.Get(subCx)
	_ = sel.Is(subCx, 42)
	// Activate both so they remain hot/clean during steady-state reads.
	noop := &testSub{}
	for _, r := range rec.reads {
		r.dep.depSubscribe(noop)
	}
	// Steady-state reads with an untracked/already-bound Cx (no new dep allocation).
	readCx := newCx(app)
	cAllocs := testing.AllocsPerRun(100, func() {
		_ = c.Get(readCx)
	})
	if cAllocs != 0 {
		t.Fatalf("steady-state Computed.Get(cx) allocated %v allocs/op, want 0", cAllocs)
	}
	selAllocs := testing.AllocsPerRun(100, func() {
		_ = sel.Is(readCx, 42)
	})
	if selAllocs != 0 {
		t.Fatalf("steady-state Selector.Is(cx, k) allocated %v allocs/op, want 0", selAllocs)
	}
	_ = cx
}

func TestMountedNilCheckZeroAllocs(t *testing.T) {
	m := Mount(func(*InitContext) *lifeComp { return &lifeComp{} })
	mp := &m
	var mNil *Mounted[*lifeComp]
	var elVal Element = m
	var elPtr Element = mp
	var elNil Element = mNil
	valAllocs := testing.AllocsPerRun(100, func() {
		if isNilElement(elVal) {
			t.Fatal("value Mounted must not be nil")
		}
	})
	ptrAllocs := testing.AllocsPerRun(100, func() {
		if isNilElement(elPtr) {
			t.Fatal("non-nil *Mounted must not be nil")
		}
	})
	nilAllocs := testing.AllocsPerRun(100, func() {
		if !isNilElement(elNil) {
			t.Fatal("typed-nil *Mounted must be nil")
		}
	})
	if valAllocs != 0 || ptrAllocs != 0 || nilAllocs != 0 {
		t.Fatalf("Mounted isNilElement allocs: val=%v ptr=%v nil=%v, want all 0", valAllocs, ptrAllocs, nilAllocs)
	}
}
