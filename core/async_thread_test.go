//go:build ambi_dev || race

package core

import "testing"

func TestWindowRunCrossThreadPanic(t *testing.T) {
	t.Parallel()
	hc := newAsyncTestHeadless(t, Div(), nil)
	done := make(chan any, 1)
	go func() {
		defer func() { done <- recover() }()
		_ = hc.win.Run(func(*Cx) {})
	}()
	got := <-done
	want := lifecyclePhaseError{op: "Window.Run", phase: "non-UI thread"}
	if got != want {
		t.Fatalf("Window.Run cross-thread panic = %#v, want %#v", got, want)
	}
}
