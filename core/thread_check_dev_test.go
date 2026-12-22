//go:build ambi_dev || race

package core

import "testing"

func TestCrossThreadWriteAndPeekPanic(t *testing.T) {
	app := newApp()
	cx := newCx(app)
	s := NewState(10)
	_ = s.Get(cx)

	runOffThread := func(label string, fn func()) {
		t.Helper()
		done := make(chan any, 1)
		go func() {
			defer func() { done <- recover() }()
			fn()
		}()
		r := <-done
		lpe, ok := r.(lifecyclePhaseError)
		if !ok || !lpe.isLifecyclePhaseError() {
			t.Fatalf("%s: expected lifecyclePhaseError from off-thread call, got %T (%v)", label, r, r)
		}
	}

	runOffThread("State.Set", func() { s.Set(20) })
	runOffThread("State.Peek", func() { _ = s.Peek() })
	runOffThread("State.Get(nil)", func() { _ = s.Get(nil) })

	list := NewList(1, 2, 3)
	_ = list.Len(cx)
	runOffThread("List.SplicesSince", func() { _, _, _ = list.SplicesSince(0) })

	// Unbound nodes with a bound leaf must reject off-thread VerifyReadOnly reads.
	sUnbound := NewState(5)
	ubC2 := NewComputed(func(rc ReadContext) int { return sUnbound.Get(rc) + 1 })
	ubSel2 := NewSelector(func(rc ReadContext) int { return sUnbound.Get(rc) })
	ubTr2 := NewReadTracker()
	_ = ubC2.Peek()
	_ = ubSel2.Is(nil, 5)
	ubTr2.Track(nil, func(rc ReadContext) { _ = sUnbound.Get(rc) })
	_ = sUnbound.Get(cx)
	vrc := &verifyReadContext{app: app}
	runOffThread("VerifyReadOnly unbound Computed.Get", func() { _ = ubC2.Get(vrc) })
	runOffThread("VerifyReadOnly unbound Selector.Is", func() { _ = ubSel2.Is(vrc, 5) })
	runOffThread("VerifyReadOnly unbound ReadTracker.Version", func() { _ = ubTr2.Version(vrc) })
	runOffThread("VerifyReadOnly unbound ReadTracker.Track", func() { ubTr2.Track(vrc, func(ReadContext) {}) })
	runOffThread("unbound Computed.Peek leaf check", func() { _ = ubC2.Peek() })
}
