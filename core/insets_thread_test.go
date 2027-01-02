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

	for range 16 {
		unmounted := false
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			App: app, Width: 100, Height: 80,
			Root: Mount(func(*InitContext) *mountHookComp {
				return &mountHookComp{onUnmount: func() { unmounted = true }}
			}),
		})
		w := hc.win
		w.applyWindowInsets(WindowInsets{SafeArea: EdgeInsets{Top: 24}, Keyboard: EdgeInsets{Bottom: 120}})
		raceSafe := w.SafeAreaInsetsSource()
		raceWin := w.WindowInsetsSource()
		raceCx := &Cx{app: app, win: w}
		raceVRC := &verifyReadContext{app: app}

		cases := []struct {
			op string
			fn func()
		}{
			{"WindowInsetsSource.Get", func() { _ = raceSafe.Get(nil) }},
			{"WindowInsetsSource.Get", func() { _ = raceSafe.Get(raceCx) }},
			{"WindowInsetsSource.Get", func() { _ = raceSafe.Get(raceVRC) }},
			{"WindowInsetsSource.Peek", func() { _ = raceWin.Peek() }},
			{"Cx.SafeAreaInsets", func() { _ = raceCx.SafeAreaInsets() }},
			{"Window.SetTitle", func() { w.SetTitle("race") }},
			{"Window.SetMinSize", func() { w.SetMinSize(Size{Width: 50, Height: 50}) }},
			{"Window.SetMaxSize", func() { w.SetMaxSize(Size{Width: 500, Height: 400}) }},
			{"Window.SetSizeLimits", func() { w.SetSizeLimits(Size{Width: 60, Height: 60}, Size{Width: 400, Height: 300}) }},
			{"Window.SetSize", func() { w.SetSize(Size{Width: 200, Height: 150}) }},
			{"Window.SetWindowState", func() { w.setHeadlessWindowState(WindowStateMaximized) }},
			{"Window.State", func() { _ = w.State() }},
			{"Window.SetMaximized", func() { w.SetMaximized(true) }},
			{"Window.SetFullScreen", func() { w.SetFullScreen(true) }},
			{"Window.Minimize", func() { w.Minimize() }},
			{"Window.ToggleMaximize", func() { w.ToggleMaximize() }},
			{"Window.Parent", func() { _ = w.Parent() }},
			{"Window.Children", func() { _ = w.Children() }},
			{"Window.Kind", func() { _ = w.Kind() }},
			{"Window.Modal", func() { _ = w.Modal() }},
		}

		// Concurrent Close() (with OnUnmount toggling app.phase and w.closed) vs all 20 off-UI-thread entries.
		var wg sync.WaitGroup
		start := make(chan struct{})
		for _, tc := range cases {
			wg.Go(func() {
				<-start
				var pv any
				func() { defer func() { pv = recover() }(); tc.fn() }()
				want := lifecyclePhaseError{op: tc.op, phase: "non-UI thread"}
				if pv != want {
					t.Errorf("concurrent off-UI-thread %s panic = %#v, want %#v", tc.op, pv, want)
				}
			})
		}
		close(start)
		hc.Close()
		wg.Wait()
		if !unmounted {
			t.Fatal("expected OnUnmount to execute during Close")
		}

		// Post-close: off-UI-thread callers MUST still fail-fast with non-UI thread (never read w.closed first).
		var postWG sync.WaitGroup
		for _, tc := range cases {
			postWG.Go(func() {
				var pv any
				func() { defer func() { pv = recover() }(); tc.fn() }()
				want := lifecyclePhaseError{op: tc.op, phase: "non-UI thread"}
				if pv != want {
					t.Errorf("post-close off-UI-thread %s panic = %#v, want %#v", tc.op, pv, want)
				}
			})
		}
		postWG.Wait()
	}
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
