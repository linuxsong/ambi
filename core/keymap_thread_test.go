//go:build ambi_dev || race

package core

import "testing"

func TestAppKeyAndActionCrossThreadPanics(t *testing.T) {
	t.Parallel()
	act := NewAction("nav.next", Interact)
	h := act.Handle(func(*Cx) error { return nil })
	b := Key("mod-n", act)
	k := Keystroke{Modifiers: modKey(), Key: "n"}

	cases := []struct {
		name   string
		wantOp string
		call   func(a *App)
	}{
		{name: "RegisterActions", wantOp: "App.RegisterActions", call: func(a *App) { a.RegisterActions(act) }},
		{name: "On", wantOp: "App.On", call: func(a *App) { a.On(h) }},
		{name: "BindKeys", wantOp: "App.BindKeys", call: func(a *App) { _ = a.BindKeys(b) }},
		{name: "SetKeyBindings", wantOp: "App.SetKeyBindings", call: func(a *App) { _ = a.SetKeyBindings(b) }},
		{name: "KeyBindings", wantOp: "App.KeyBindings", call: func(a *App) { _ = a.KeyBindings() }},
		{name: "KeyUses", wantOp: "App.KeyUses", call: func(a *App) { _ = a.KeyUses(k) }},
		{name: "KeyConflicts", wantOp: "App.KeyConflicts", call: func(a *App) { _ = a.KeyConflicts() }},
		{name: "PreviewKeyBindings", wantOp: "App.PreviewKeyBindings", call: func(a *App) { _ = a.PreviewKeyBindings(b) }},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			app := NewApp()
			done := make(chan any, 1)
			go func() {
				defer func() {
					done <- recover()
				}()
				tc.call(app)
			}()
			got := <-done
			want := lifecyclePhaseError{op: tc.wantOp, phase: "non-UI thread"}
			if got != want {
				t.Fatalf("%s cross-thread panic = %#v, want %#v", tc.name, got, want)
			}
		})
	}
}
