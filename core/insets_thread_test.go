//go:build ambi_dev || race

package core

import (
	"sync"
	"testing"

	"github.com/linuxsong/ambi/internal/corebridge"
)

func TestReadSourceClosedWindowCrossThreadRaceFree(t *testing.T) {
	app := NewApp()
	defer app.closeApp()

	hc := newHeadlessCore(corebridge.HeadlessConfig{
		App: app, Width: 80, Height: 60,
		Root: Div().Style(NewStyle().Width(80).Height(60).Build()),
	})
	raceSafe := hc.win.SafeAreaInsetsSource()
	raceWin := hc.win.WindowInsetsSource()

	var wg sync.WaitGroup
	start := make(chan struct{})
	wg.Go(func() {
		<-start
		var pv any
		func() { defer func() { pv = recover() }(); _ = raceSafe.Get(nil) }()
		want := lifecyclePhaseError{op: "WindowInsetsSource.Get", phase: "non-UI thread"}
		if pv != want {
			t.Errorf("off-UI-thread ReadSource.Get panic = %#v, want %#v", pv, want)
		}
	})
	wg.Go(func() {
		<-start
		var pv any
		func() { defer func() { pv = recover() }(); _ = raceWin.Peek() }()
		want := lifecyclePhaseError{op: "WindowInsetsSource.Peek", phase: "non-UI thread"}
		if pv != want {
			t.Errorf("off-UI-thread ReadSource.Peek panic = %#v, want %#v", pv, want)
		}
	})
	close(start)
	hc.Close()
	wg.Wait()
}

func TestApplyInsetsCrossThreadRaceFree(t *testing.T) {
	app := NewApp()
	defer app.closeApp()

	hc := newHeadlessCore(corebridge.HeadlessConfig{
		App: app, Width: 100, Height: 80,
		Root: Div().Style(NewStyle().Width(100).Height(80).Build()),
	})
	w := hc.win

	// Concurrent Close + off-UI-thread applyWindowInsets: checkUIThread runs BEFORE w.closed (0 -race!).
	var wg sync.WaitGroup
	start := make(chan struct{})
	wg.Go(func() {
		<-start
		var pv any
		func() {
			defer func() { pv = recover() }()
			w.applyWindowInsets(WindowInsets{SafeArea: EdgeInsets{Top: 15}})
		}()
		want := lifecyclePhaseError{op: "Window.applyWindowInsets", phase: "non-UI thread"}
		if pv != want {
			t.Errorf("off-UI-thread applyWindowInsets panic = %#v, want %#v", pv, want)
		}
	})
	close(start)
	hc.Close()
	wg.Wait()
}
