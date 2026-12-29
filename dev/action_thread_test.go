//go:build ambi_dev || race

package dev_test

import (
	"strings"
	"sync"
	"testing"

	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/dev"
)

func expectCrossThreadPanic(t *testing.T, wantSubstr string, fn func()) {
	t.Helper()
	done := make(chan any, 1)
	go func() {
		defer func() { done <- recover() }()
		fn()
	}()
	got := <-done
	if got == nil {
		t.Fatalf("expected cross-thread panic containing %q, got none", wantSubstr)
	}
	var msg string
	switch v := got.(type) {
	case error:
		msg = v.Error()
	case string:
		msg = v
	}
	if !strings.Contains(msg, wantSubstr) {
		t.Fatalf("cross-thread panic = %T(%v), want substring %q", got, got, wantSubstr)
	}
}

func TestHeadlessActionsAndPerformActionCrossThreadPanics(t *testing.T) {
	act := core.NewAction("thread.test", core.Read)
	boxStyle := core.NewStyle().Width(100).Height(32).Build()
	root := core.WithSemantics(
		core.NewSemantics().Role(core.RoleButton).Label("Btn").Build(),
		core.Div().ID("btn").Style(boxStyle).Focusable(true).
			OnClick(func(*core.Cx) {}),
	)

	h := dev.NewHeadless(root)
	h.App().RegisterActions(act)

	// 1. Live window: non-UI goroutine must fail fast via checkUIThread.
	expectCrossThreadPanic(t, "Headless.Actions", func() {
		_ = h.Actions()
	})
	expectCrossThreadPanic(t, "Headless.PerformAction", func() {
		_ = h.PerformAction("btn", "activate", "")
	})

	// 2. Closed window: checkUIThread runs before isClosed(), so cross-thread calls still panic.
	h.Close()
	expectCrossThreadPanic(t, "Headless.Actions", func() {
		_ = h.Actions()
	})
	expectCrossThreadPanic(t, "Headless.PerformAction", func() {
		_ = h.PerformAction("btn", "activate", "")
	})

	// 3. Concurrent Close() on UI thread with cross-thread Actions/PerformAction must be race-free.
	for range 8 {
		hc := dev.NewHeadless(root)
		hc.App().RegisterActions(act)
		start := make(chan struct{})
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			defer func() { _ = recover() }()
			<-start
			_ = hc.Actions()
		}()
		go func() {
			defer wg.Done()
			defer func() { _ = recover() }()
			<-start
			_ = hc.PerformAction("btn", "activate", "")
		}()
		close(start)
		hc.Close()
		wg.Wait()
	}
}
