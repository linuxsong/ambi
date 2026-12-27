//go:build windows && (amd64 || arm64) && ambi_metrics

package win32

import (
	"runtime"
	"sync/atomic"
	"testing"
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
	"golang.org/x/sys/windows"
)

func TestWin32UIANativeStage1Metrics(t *testing.T) {
	// Not parallel: swaps process-wide active platform, observer, and env var.
	t.Setenv("AMBI_WIN32_UIA", "1")
	t.Setenv("AMBI_ACCESSKIT", "")

	var axCount atomic.Int64
	platform.RegisterExternalEventObserver(func(kind platform.ExternalEventKind) {
		if kind == platform.ExternalEventAccessibility {
			axCount.Add(1)
		}
	})
	t.Cleanup(func() { platform.RegisterExternalEventObserver(nil) })

	prevListen := uiaClientsListening
	uiaClientsListening = func() bool { return true }
	t.Cleanup(func() { uiaClientsListening = prevListen })

	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	p, w, stop := newUIATestHiddenWindow(t, platform.WindowOptions{
		Title:  "UIA Metrics",
		Width:  320,
		Height: 200,
		Hidden: true,
	}, &recorder{})
	installSkipDisconnectAllGuard(t, p)
	defer stop()

	if w.ax == nil {
		t.Fatal("expected native uiaBridge on w.ax")
	}
	if _, ok := w.ax.adapter.(*uiaBridge); !ok {
		t.Fatalf("adapter type = %T, want *uiaBridge", w.ax.adapter)
	}

	root := &platform.AXNode{
		ID: "win", Role: "window", Label: "Metrics", W: 320, H: 200, Checked: -1,
		Children: []*platform.AXNode{
			{ID: "btn", Role: "button", Label: "OK", W: 80, H: 28, Checked: -1},
		},
	}

	// Unactivated path must perform zero allocations, zero wmAmbiAX posts, and
	// leave the COM node pool completely empty.
	w.hidden = false
	p.postAX = func() bool {
		t.Error("unactivated SetAccessibility posted wmAmbiAX")
		return true
	}
	allocs := testing.AllocsPerRun(100, func() {
		w.SetAccessibility(root)
		w.syncAccessibilityFocus()
		w.accessibilityScaleChanged()
		p.flushAccessibility()
		if res := w.Announce("ignored", false); res != platform.AnnounceUnsupported {
			t.Fatalf("Announce = %v, want AnnounceUnsupported", res)
		}
	})
	w.hidden = true
	if allocs != 0 {
		t.Fatalf("unactivated UIA allocs/op = %v, want 0", allocs)
	}
	if w.PublishesAccessibility() || w.ax.updateNeeded || p.axFlushPosted {
		t.Fatalf("unactivated state mutated: publishes=%v updateNeeded=%v posted=%v",
			w.PublishesAccessibility(), w.ax.updateNeeded, p.axFlushPosted)
	}
	if n := uiaNodePool.activeCount(); n != 0 {
		t.Fatalf("unactivated COM node pool activeCount = %d, want 0", n)
	}
	if got := axCount.Load(); got != 0 {
		t.Fatalf("external AX observer fired before WM_GETOBJECT: %d", got)
	}
	p.postAX = nil

	// Root WM_GETOBJECT(-25) triggers ExternalEventAccessibility attribution.
	if err := triggerRealWMGetObject(w.hwnd); err != nil {
		t.Fatalf("real WM_GETOBJECT(-25) failed: %v", err)
	}
	if axCount.Load() == 0 {
		t.Fatal("ExternalEventAccessibility observer was not notified on WM_GETOBJECT(-25)")
	}
	// Verify STA-rejected path also records ExternalEventAccessibility on -25.
	beforeReject := axCount.Load()
	w2 := &window{
		p: &plat{
			windows: make(map[uintptr]*window),
			uia:     uiaPlatformState{state: uiaPlatformSTARejected},
		},
		ready: true,
	}
	w2.ax = &accessKitWindow{adapter: newUIABridge(w2)}
	if _, ok := w2.handleWMGetObject(0, ^uintptr(24)); ok {
		t.Fatal("STARejected window should reject WM_GETOBJECT(-25)")
	}
	if axCount.Load() <= beforeReject {
		t.Fatal("STARejected WM_GETOBJECT(-25) did not attribute ExternalEventAccessibility")
	}

	// Verify Invoke / Value / RangeValue COM inbound calls attribute ExternalEventAccessibility.
	minV, maxV := 0.0, 100.0
	b := w.ax.adapter.(*uiaBridge)
	w.SetAccessibility(&platform.AXNode{
		ID: "win", Role: "window", Label: "Metrics", W: 320, H: 200, Checked: -1,
		Children: []*platform.AXNode{
			{ID: "btn", Role: "button", Label: "OK", Actions: []string{"press"}, W: 80, H: 28, Checked: -1},
			{ID: "txt", Role: "textfield", Label: "Name", Value: "hi", Actions: []string{"set_value"}, W: 120, H: 28, Checked: -1},
			{ID: "rng", Role: "slider", Label: "Vol", Value: "10", Min: &minV, Max: &maxV, Actions: []string{"set_value"}, W: 120, H: 24, Checked: -1},
		},
	})
	p.axFlushPosted = false
	p.flushAccessibility()

	callAttr := func(name, id string, slot int, fn func(obj comObject) uint32) {
		t.Helper()
		rec := b.tree.nodes[uiaNodeKey{id: id}]
		if rec == nil {
			t.Fatalf("missing node %q", id)
		}
		base, err := b.ensureCOM(rec)
		if err != nil {
			t.Fatalf("ensureCOM(%s): %v", id, err)
		}
		before := axCount.Load()
		obj := comObject(base + uintptr(slot)*unsafe.Sizeof(uintptr(0)))
		if hr := fn(obj); hr != 0 {
			t.Fatalf("%s hr=%#x, want 0", name, hr)
		}
		if axCount.Load() <= before {
			t.Fatalf("%s did not attribute ExternalEventAccessibility", name)
		}
	}
	callAttr("Invoke", "btn", uiaSlotInvoke, func(obj comObject) uint32 {
		return obj.call(3)
	})
	callAttr("Value.get_Value", "txt", uiaSlotValue, func(obj comObject) uint32 {
		var bstr uintptr
		hr := obj.call(4, uintptr(unsafe.Pointer(&bstr)))
		if bstr != 0 {
			call(procUiaSysFreeString, bstr)
		}
		return hr
	})
	callAttr("RangeValue.get_Value", "rng", uiaSlotRangeValue, func(obj comObject) uint32 {
		var val float64
		return obj.call(4, uintptr(unsafe.Pointer(&val)))
	})
	p.runPosted()

	w.Close()
	p.flushPendingDestroys()
	p.flushAccessibility()
	uiaDrainPools(t)
	stop()
	uiaAssertPoolsEmpty(t)
}

func newUIATestHiddenWindow(t *testing.T, opts platform.WindowOptions, h platform.Handler) (*plat, *window, func()) {
	t.Helper()
	if err := findProcs(requiredProcs); err != nil {
		t.Fatalf("findProcs: %v", err)
	}
	inst := call(procGetModuleHandleW, 0)
	if err := registerClasses(inst); err != nil {
		t.Fatalf("registerClasses: %v", err)
	}
	p := &plat{
		instance: inst,
		windows:  make(map[uintptr]*window),
		running:  true,
	}
	p.setThread(windows.GetCurrentThreadId())
	if !active.CompareAndSwap(nil, p) {
		t.Fatal("another win32 plat was unexpectedly active")
	}
	if err := p.initCOM(); err != nil {
		p.setThread(0)
		active.CompareAndSwap(p, nil)
		t.Fatalf("initCOM: %v", err)
	}
	opts.Hidden = true
	wRaw, err := p.NewWindow(opts, h)
	if err != nil {
		p.shutdown()
		t.Fatalf("NewWindow: %v", err)
	}
	w := wRaw.(*window)
	stopped := false
	stop := func() {
		if stopped {
			return
		}
		stopped = true
		if !w.closed {
			w.Close()
		}
		p.shutdown()
	}
	return p, w, stop
}
