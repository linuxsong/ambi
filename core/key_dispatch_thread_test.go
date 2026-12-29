//go:build ambi_dev || race

package core

import (
	"testing"

	"github.com/linuxsong/ambi/internal/corebridge"
)

func TestCxDispatchAndRefActivateCrossThreadPanics(t *testing.T) {
	t.Parallel()

	act := NewAction("thread.dispatch", Mutate)
	cases := []struct {
		name   string
		wantOp string
		call   func(app *App, win *Window, ref *Ref)
	}{
		{
			name:   "Cx_Dispatch",
			wantOp: "Cx.Dispatch",
			call:   func(app *App, win *Window, _ *Ref) { _ = (&Cx{app: app, win: win}).Dispatch(act) },
		},
		{
			name:   "Cx_Dispatch_winOnly",
			wantOp: "Cx.Dispatch",
			call:   func(_ *App, win *Window, _ *Ref) { _ = (&Cx{win: win}).Dispatch(act) },
		},
		{
			name:   "Ref_Activate",
			wantOp: "Ref.Activate",
			call:   func(app *App, win *Window, ref *Ref) { ref.Activate(&Cx{app: app, win: win}) },
		},
		{
			name:   "Ref_Activate_winOnly",
			wantOp: "Ref.Activate",
			call:   func(_ *App, win *Window, ref *Ref) { ref.Activate(&Cx{win: win}) },
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			app := NewApp()
			app.On(act.Handle(func(*Cx) error { return nil }))
			ref := NewRef()
			hc := newTestHeadless(t, corebridge.HeadlessConfig{
				App:    app,
				Width:  120,
				Height: 80,
				Root:   Div().Ref(ref).Focusable(true).Style(NewStyle().Width(50).Height(30).Build()),
			})
			defer hc.Close()

			done := make(chan any, 1)
			go func() {
				defer func() { done <- recover() }()
				tc.call(app, hc.win, ref)
			}()
			got := <-done
			want := lifecyclePhaseError{op: tc.wantOp, phase: "non-UI thread"}
			if got != want {
				t.Fatalf("%s cross-thread panic = %#v, want %#v", tc.name, got, want)
			}
		})
	}
}
