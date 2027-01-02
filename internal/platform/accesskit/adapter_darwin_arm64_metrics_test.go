//go:build darwin && !ios && arm64 && ambi_metrics

package accesskit

import (
	"sync/atomic"
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
)

type macOSActionMetricsHandler struct {
	platform.Handler
	actions []string
}

func (h *macOSActionMetricsHandler) AXAction(id, action string) {
	h.actions = append(h.actions, id+":"+action)
}

func TestMacOSAccessKitActionExternalEventNotification(t *testing.T) {
	var axCount atomic.Int64
	var otherCount atomic.Int64
	platform.RegisterExternalEventObserver(func(kind platform.ExternalEventKind) {
		if kind == platform.ExternalEventAccessibility {
			axCount.Add(1)
		} else {
			otherCount.Add(1)
		}
	})
	t.Cleanup(func() { platform.RegisterExternalEventObserver(nil) })

	resetCounts := func() {
		axCount.Store(0)
		otherCount.Store(0)
	}

	t.Run("valid_action_counts_once", func(t *testing.T) {
		resetCounts()
		lib, _, _, _ := newStubMacOSLibrary(nil, nil, nil)
		var posted []func()
		h := &macOSActionMetricsHandler{}
		a := lib.NewAdapter(0xfeed, true, 1, h, func(fn func()) { posted = append(posted, fn) }, nil)
		defer a.Close()

		root := &platform.AXNode{
			ID:      "win",
			Role:    "window",
			Label:   "Main",
			Checked: -1,
			Children: []*platform.AXNode{
				{ID: "btn", Role: "button", Label: "OK", Actions: []string{"press"}, Checked: -1},
			},
		}
		a.SetRoot(root)
		_ = a.Children()
		btnID := a.mapper.byKey[nodeKey{id: "btn"}].node.id

		resetCounts()
		handleAction(lib, &nativeActionRequest{action: actionClick, target: btnID}, a.token)
		if len(posted) != 1 {
			t.Fatalf("posted callbacks = %d, want 1", len(posted))
		}
		for _, fn := range posted {
			fn()
		}
		if len(h.actions) != 1 || h.actions[0] != "btn:press" {
			t.Fatalf("actions = %v, want [btn:press]", h.actions)
		}
		if axCount.Load() != 1 || otherCount.Load() != 0 {
			t.Fatalf("valid action counts: ax=%d other=%d, want 1/0", axCount.Load(), otherCount.Load())
		}
	})

	t.Run("invalid_and_stale_actions_count_once", func(t *testing.T) {
		resetCounts()
		lib, _, _, _ := newStubMacOSLibrary(nil, nil, nil)
		freed := 0
		lib.common.actionRequestFree = func(*nativeActionRequest) { freed++ }
		a := lib.NewAdapter(0xfeed, true, 1, &platformHandlerStub{}, func(func()) {}, nil)
		token := a.token
		root := &platform.AXNode{ID: "win", Role: "window", Label: "Main", Checked: -1}
		a.SetRoot(root)
		_ = a.Children()

		// Unknown / stale token.
		resetCounts()
		handleAction(lib, &nativeActionRequest{action: actionClick, target: 1}, 0xdeadbeef)
		if axCount.Load() != 1 || otherCount.Load() != 0 || freed != 1 {
			t.Fatalf("stale token: ax=%d other=%d freed=%d, want 1/0/1", axCount.Load(), otherCount.Load(), freed)
		}

		// Empty / invalid action payload (copy() returns false).
		resetCounts()
		handleAction(lib, &nativeActionRequest{action: actionSetValue, target: 1}, token)
		if axCount.Load() != 1 || otherCount.Load() != 0 {
			t.Fatalf("empty payload: ax=%d other=%d, want 1/0", axCount.Load(), otherCount.Load())
		}

		// Unknown target node (mapper.action returns false).
		resetCounts()
		handleAction(lib, &nativeActionRequest{action: actionClick, target: 999999}, token)
		if axCount.Load() != 1 || otherCount.Load() != 0 {
			t.Fatalf("unmapped action: ax=%d other=%d, want 1/0", axCount.Load(), otherCount.Load())
		}

		// Closed adapter token (token removed on Close).
		a.Close()
		resetCounts()
		handleAction(lib, &nativeActionRequest{action: actionClick, target: 1}, token)
		if axCount.Load() != 1 || otherCount.Load() != 0 {
			t.Fatalf("closed adapter: ax=%d other=%d, want 1/0", axCount.Load(), otherCount.Load())
		}
	})

	t.Run("query_methods_do_not_double_count", func(t *testing.T) {
		resetCounts()
		lib, _, _, _ := newStubMacOSLibrary(nil, nil, nil)
		a := lib.NewAdapter(0xfeed, true, 1, &platformHandlerStub{}, func(func()) {}, nil)
		defer a.Close()

		root := &platform.AXNode{ID: "win", Role: "window", Label: "Main", Checked: -1}
		a.SetRoot(root)
		a.Update()
		_ = a.Children()
		_ = a.Focus()
		_ = a.HitTest(10, 20)
		a.SetRoot(&platform.AXNode{ID: "win", Role: "window", Label: "Updated", Checked: -1})
		a.Update()
		_ = buildUpdate(lib, a.token)

		if axCount.Load() != 0 || otherCount.Load() != 0 {
			t.Fatalf("queries and internal updates counted external events: ax=%d other=%d, want 0/0",
				axCount.Load(), otherCount.Load())
		}
	})
}
