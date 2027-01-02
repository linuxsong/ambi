//go:build linux && !android && (amd64 || arm64) && ambi_metrics

package accesskit

import (
	"sync/atomic"
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestUnixAccessKitActionExternalEventNotification(t *testing.T) {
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

	newUnixTestAdapter := func(h platform.Handler, post func(func())) (*Library, *UnixAdapter) {
		var lib Library
		stubCommonProcedures(&lib.common)
		lib.platform.newAdapter = func(_, token, _, _, _, _ uintptr) uintptr { return token }
		lib.platform.freeAdapter = func(uintptr) {}
		lib.platform.updateIfActive = func(_, _, token uintptr) { _ = buildUnixUpdate(token) }
		lib.platform.updateWindowFocus = func(uintptr, bool) {}
		lib.platform.setWindowBounds = func(uintptr, rect, rect) {}
		a := lib.NewUnixAdapter(h, 1, post, func() {}, nil)
		a.monitor = &registryMonitor{stop: func() {}}
		return &lib, a
	}

	t.Run("valid_action_counts_once", func(t *testing.T) {
		var posted []func()
		post := func(fn func()) { posted = append(posted, fn) }
		drain := func() {
			for len(posted) > 0 {
				batch := posted
				posted = nil
				for _, fn := range batch {
					fn()
				}
			}
		}
		h := &unixActionRecorder{}
		lib, a := newUnixTestAdapter(h, post)
		defer a.Close()

		r := a.registration
		notifyUnixPublication(r.token, true)
		drain()
		a.monitor.notify(1, true)
		drain()

		root := windowTree(&platform.AXNode{ID: "button", Role: "button", Actions: []string{"press"}, Checked: -1})
		a.SetRoot(root)
		a.Update()
		btnID := a.mapper.byKey[nodeKey{id: "button"}].node.id

		resetCounts()
		dispatchUnixAction(lib, &nativeActionRequest{action: actionClick, target: btnID}, r.token)
		drain()
		if len(h.pressed) != 1 {
			t.Fatalf("pressed = %v, want [button]", h.pressed)
		}
		if axCount.Load() != 1 || otherCount.Load() != 0 {
			t.Fatalf("valid action counts: ax=%d other=%d, want 1/0", axCount.Load(), otherCount.Load())
		}
	})

	t.Run("invalid_and_stale_actions_count_once", func(t *testing.T) {
		var posted []func()
		h := &unixActionRecorder{}
		lib, a := newUnixTestAdapter(h, func(fn func()) { posted = append(posted, fn) })
		r := a.registration
		token := r.token

		// Stale / unknown token.
		resetCounts()
		dispatchUnixAction(lib, &nativeActionRequest{action: actionClick, target: 1}, 0xdeadbeef)
		if axCount.Load() != 1 || otherCount.Load() != 0 {
			t.Fatalf("stale token: ax=%d other=%d, want 1/0", axCount.Load(), otherCount.Load())
		}

		// Active token with nil snapshot.
		resetCounts()
		dispatchUnixAction(lib, &nativeActionRequest{action: actionClick, target: 1}, token)
		if axCount.Load() != 1 || otherCount.Load() != 0 {
			t.Fatalf("nil snapshot: ax=%d other=%d, want 1/0", axCount.Load(), otherCount.Load())
		}

		// Invalid action payload (copy() returns false).
		resetCounts()
		dispatchUnixAction(lib, &nativeActionRequest{action: actionSetValue, target: 1}, token)
		if axCount.Load() != 1 || otherCount.Load() != 0 {
			t.Fatalf("invalid action: ax=%d other=%d, want 1/0", axCount.Load(), otherCount.Load())
		}

		// Closed registration.
		a.Close()
		resetCounts()
		dispatchUnixAction(lib, &nativeActionRequest{action: actionClick, target: 1}, token)
		if axCount.Load() != 1 || otherCount.Load() != 0 {
			t.Fatalf("closed adapter: ax=%d other=%d, want 1/0", axCount.Load(), otherCount.Load())
		}
		if len(posted) != 0 {
			t.Fatalf("unexpected posted callbacks: %d", len(posted))
		}
	})

	t.Run("internal_update_does_not_count", func(t *testing.T) {
		var posted []func()
		post := func(fn func()) { posted = append(posted, fn) }
		drain := func() {
			for len(posted) > 0 {
				batch := posted
				posted = nil
				for _, fn := range batch {
					fn()
				}
			}
		}
		_, a := newUnixTestAdapter(&unixActionRecorder{}, post)
		defer a.Close()

		r := a.registration
		notifyUnixPublication(r.token, true)
		drain()
		a.monitor.notify(1, true)
		drain()

		resetCounts()
		root := windowTree(&platform.AXNode{ID: "button", Role: "button", Label: "v1", Checked: -1})
		a.SetRoot(root)
		a.Update()
		_ = buildUnixUpdate(r.token)
		if axCount.Load() != 0 || otherCount.Load() != 0 {
			t.Fatalf("internal update counted external events: ax=%d other=%d, want 0/0",
				axCount.Load(), otherCount.Load())
		}
	})
}
