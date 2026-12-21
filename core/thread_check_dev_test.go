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
}
