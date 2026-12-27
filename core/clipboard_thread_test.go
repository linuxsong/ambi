//go:build ambi_dev || race

package core

import (
	"sync"
	"testing"

	"github.com/linuxsong/ambi/internal/corebridge"
)

func assertCrossThreadPanic(t *testing.T, wantOp string, fn func()) {
	t.Helper()
	done := make(chan any, 1)
	go func() {
		defer func() { done <- recover() }()
		fn()
	}()
	got := <-done
	want := lifecyclePhaseError{op: wantOp, phase: "non-UI thread"}
	if got != want {
		t.Fatalf("%s cross-thread panic = %#v, want %#v", wantOp, got, want)
	}
}

func TestClipboardAndDeliverPasteCrossThreadGuards(t *testing.T) {
	t.Parallel()
	hc := newAsyncTestHeadless(t, Div(), nil)
	app := hc.app
	win := hc.win

	unsub := app.OnClipboardChange(func(DataFormat) {})
	defer unsub()

	assertCrossThreadPanic(t, "Window.deliverPaste", func() {
		win.deliverPaste(textPasteData("x"))
	})
	assertCrossThreadPanic(t, "App.attachPlatform", func() {
		app.attachPlatform(nil)
	})
	assertCrossThreadPanic(t, "App.OnClipboardChange.unsubscribe", func() {
		unsub()
	})
	assertCrossThreadPanic(t, "Headless.SetClipboardData", func() {
		_ = hc.SetClipboardData(corebridge.ClipboardDataDTO{Text: "x", HasText: true})
	})
	assertCrossThreadPanic(t, "Headless.ClipboardData", func() {
		_ = hc.ClipboardData()
	})
	assertCrossThreadPanic(t, "Headless.ClearClipboardExternal", func() {
		hc.ClearClipboardExternal()
	})
	assertCrossThreadPanic(t, "Headless.SetClipboardWriteError", func() {
		hc.SetClipboardWriteError(ErrUnavailable)
	})
	assertCrossThreadPanic(t, "Headless.EnableAsyncClipboardMode", func() {
		hc.EnableAsyncClipboardMode(true)
	})
	assertCrossThreadPanic(t, "Headless.SettleAsyncClipboardWrite", func() {
		_ = hc.SettleAsyncClipboardWrite(nil)
	})

	// Concurrent non-UI calls racing with UI-thread platform rebind and window close
	// must panic cleanly with lifecyclePhaseError and remain 100% -race clean (P1-4).
	hcRace := newHeadlessCore(corebridge.HeadlessConfig{Width: 200, Height: 120})
	start := make(chan struct{})
	var wg sync.WaitGroup
	errs := make(chan any, 2)
	wg.Go(func() {
		<-start
		defer func() { errs <- recover() }()
		hcRace.win.deliverPaste(textPasteData("race"))
	})
	wg.Go(func() {
		<-start
		defer func() { errs <- recover() }()
		hcRace.app.attachPlatform(&stubPlainPlatform{})
	})
	close(start)
	hcRace.app.attachPlatform(&stubPlainPlatform{})
	hcRace.Close()
	wg.Wait()
	close(errs)
	for pv := range errs {
		lpe, ok := pv.(lifecyclePhaseError)
		if !ok || lpe.phase != "non-UI thread" {
			t.Fatalf("concurrent cross-thread panic = %#v, want non-UI thread lifecyclePhaseError", pv)
		}
	}
}
