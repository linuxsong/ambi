//go:build windows && (amd64 || arm64) && ambi_metrics

package accesskit

import (
	"sync/atomic"
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
)

func wmGetObjLParam(id int32) uintptr {
	return uintptr(uint32(id))
}

func TestWindowsAccessKitActionExternalEventNotification(t *testing.T) {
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
		lib, _ := newStubWindowsLibrary(nil, nil, nil, nil)
		var posted []func()
		h := &windowsStubHandler{}
		a := lib.NewWindowsAdapter(0x1001, true, 1, WindowsAdapterOptions{}, h, func(fn func()) { posted = append(posted, fn) }, nil)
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
		_, ok := a.HandleWMGetObject(0, wmGetObjLParam(uiaRootObjectID))
		if !ok {
			t.Fatal("HandleWMGetObject failed to activate adapter")
		}
		btnID := a.mapper.byKey[nodeKey{id: "btn"}].node.id

		resetCounts()
		_ = dispatchWindowsAction(lib, &nativeActionRequest{action: actionClick, target: btnID}, a.registration.token)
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
		lib, _ := newStubWindowsLibrary(nil, nil, nil, nil)
		a := lib.NewWindowsAdapter(0x1002, true, 1, WindowsAdapterOptions{}, &windowsStubHandler{}, func(func()) {}, nil)
		token := a.registration.token

		// Stale / unknown token.
		resetCounts()
		_ = dispatchWindowsAction(lib, &nativeActionRequest{action: actionClick, target: 1}, 0xdeadbeef)
		if axCount.Load() != 1 || otherCount.Load() != 0 {
			t.Fatalf("stale token: ax=%d other=%d, want 1/0", axCount.Load(), otherCount.Load())
		}

		// Nil request.
		resetCounts()
		_ = dispatchWindowsAction(lib, nil, token)
		if axCount.Load() != 1 || otherCount.Load() != 0 {
			t.Fatalf("nil request: ax=%d other=%d, want 1/0", axCount.Load(), otherCount.Load())
		}

		// Closed adapter.
		a.Close()
		resetCounts()
		_ = dispatchWindowsAction(lib, &nativeActionRequest{action: actionClick, target: 1}, token)
		if axCount.Load() != 1 || otherCount.Load() != 0 {
			t.Fatalf("closed adapter: ax=%d other=%d, want 1/0", axCount.Load(), otherCount.Load())
		}
	})

	t.Run("wm_getobject_valid_counts_once_without_activation_double_count", func(t *testing.T) {
		lib, wmCalls := newStubWindowsLibrary(nil, nil, nil, nil)
		activated := 0
		a := lib.NewWindowsAdapter(0x1003, true, 1, WindowsAdapterOptions{}, &windowsStubHandler{}, func(func()) {}, func() {
			activated++
		})
		defer a.Close()

		a.SetRoot(&platform.AXNode{ID: "win", Role: "window", Label: "Main", Checked: -1})
		resetCounts()
		res, ok := a.HandleWMGetObject(0, wmGetObjLParam(uiaRootObjectID))
		if !ok || res == 0 || activated != 1 || *wmCalls != 1 {
			t.Fatalf("HandleWMGetObject(UIA) = (%#x, %v) activated=%d calls=%d", res, ok, activated, *wmCalls)
		}
		if axCount.Load() != 1 || otherCount.Load() != 0 {
			t.Fatalf("HandleWMGetObject activation counts: ax=%d other=%d, want 1/0", axCount.Load(), otherCount.Load())
		}

		resetCounts()
		if _, ok := a.HandleWMGetObject(0, wmGetObjLParam(objIDClient)); !ok {
			t.Fatal("HandleWMGetObject(OBJID_CLIENT) failed")
		}
		if axCount.Load() != 1 || otherCount.Load() != 0 {
			t.Fatalf("HandleWMGetObject(OBJID_CLIENT) counts: ax=%d other=%d, want 1/0", axCount.Load(), otherCount.Load())
		}
	})

	t.Run("wm_getobject_rejected_and_internal_update_do_not_count", func(t *testing.T) {
		lib, _ := newStubWindowsLibrary(nil, nil, nil, nil)
		a := lib.NewWindowsAdapter(0x1004, true, 1, WindowsAdapterOptions{}, &windowsStubHandler{}, func(func()) {}, nil)
		defer a.Close()

		a.SetRoot(&platform.AXNode{ID: "win", Role: "window", Label: "Main", Checked: -1})
		resetCounts()

		// Non-target lParam (negative OBJID other than UIA root / OBJID_CLIENT).
		if _, ok := a.HandleWMGetObject(0, ^uintptr(0)); ok {
			t.Fatal("expected non-target lParam to be rejected")
		}
		// Busy lease rejection.
		a.leaseEnter()
		if _, ok := a.HandleWMGetObject(0, wmGetObjLParam(uiaRootObjectID)); ok {
			t.Fatal("expected leaseBusy HandleWMGetObject to be rejected")
		}
		a.leaseLeave(false, a.freeFunc(), deleteWindowsToken)

		// Internal Update and buildWindowsUpdate must not count.
		a.Update()
		_ = buildWindowsUpdate(a.registration.token)

		// Closed rejection.
		a.Close()
		if _, ok := a.HandleWMGetObject(0, wmGetObjLParam(uiaRootObjectID)); ok {
			t.Fatal("expected closed HandleWMGetObject to be rejected")
		}

		if axCount.Load() != 0 || otherCount.Load() != 0 {
			t.Fatalf("rejected WM_GETOBJECT or internal updates counted: ax=%d other=%d, want 0/0",
				axCount.Load(), otherCount.Load())
		}
	})
}
