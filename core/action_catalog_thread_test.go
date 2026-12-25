//go:build ambi_dev || race

package core

import "testing"

func TestAgentActionCatalogCrossThreadPanics(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name   string
		wantOp string
		call   func(h *appBridgeHandle)
	}{
		{
			name:   "AgentActionsUpTo",
			wantOp: "AgentActionCatalog.AgentActionsUpTo",
			call:   func(h *appBridgeHandle) { _ = h.AgentActionsUpTo(0) },
		},
		{
			name:   "AgentLookupAction",
			wantOp: "AgentActionCatalog.AgentLookupAction",
			call:   func(h *appBridgeHandle) { _, _ = h.AgentLookupAction("nav.next") },
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			app := NewApp()
			defer app.closeApp()
			handle := app.newBridgeHandle().(*appBridgeHandle)
			done := make(chan any, 1)
			go func() {
				defer func() {
					done <- recover()
				}()
				tc.call(handle)
			}()
			got := <-done
			want := lifecyclePhaseError{op: tc.wantOp, phase: "non-UI thread"}
			if got != want {
				t.Fatalf("%s cross-thread panic = %#v, want %#v", tc.name, got, want)
			}
		})
	}
}
