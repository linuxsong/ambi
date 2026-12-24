//go:build darwin && !ios && arm64 && ambi_metrics

package darwin

import (
	"sync/atomic"
	"testing"

	"github.com/ebitengine/purego/objc"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestAXExternalEventNotification(t *testing.T) {
	if err := loadRuntime(); err != nil {
		t.Fatalf("loadRuntime: %v", err)
	}
	if err := registerClasses(); err != nil {
		t.Fatalf("registerClasses: %v", err)
	}

	var axEvents atomic.Uint64
	var otherEvents atomic.Uint64
	platform.RegisterExternalEventObserver(func(kind platform.ExternalEventKind) {
		if kind == platform.ExternalEventAccessibility {
			axEvents.Add(1)
			return
		}
		otherEvents.Add(1)
	})
	t.Cleanup(func() { platform.RegisterExternalEventObserver(nil) })

	onAnyMain(t, func() {
		var nsApp, nsWin, view objc.ID
		rect := nsRect{Size: nsSize{W: 240, H: 160}}
		withPool(func() {
			nsApp = send(class("NSApplication"), "sharedApplication")
			nsWin = send(send(class("NSWindow"), "alloc"), "initWithContentRect:styleMask:backing:defer:",
				rect, uint64(styleTitled), uint64(backingBuffered), false)
			send(nsWin, "setReleasedWhenClosed:", false)
			view = send(send(objc.ID(clsView), "alloc"), "initWithFrame:", rect)
			send(nsWin, "setContentView:", view)
			send(nsWin, "makeFirstResponder:", view)
		})
		a := &app{nsApp: nsApp}
		pubChanged := 0
		h := &darwinAccessKitTestHandler{
			darwinLifecycleStubHandler: &darwinLifecycleStubHandler{},
			onPubChanged: func() {
				pubChanged++
			},
		}
		w := &window{
			app:           a,
			h:             h,
			nsWindow:      nsWin,
			view:          view,
			hidden:        true,
			ready:         true,
			scale:         1,
			focusReported: true,
		}
		viewWindows[view] = w
		defer func() {
			w.closed = true
			w.clearAX()
			delete(viewWindows, view)
			withPool(func() {
				send(nsWin, "setContentView:", objc.ID(0))
				send(view, "release")
				send(nsWin, "close")
				send(nsWin, "release")
			})
		}()

		tree := &platform.AXNode{
			ID: "root", Role: "window", Label: "Metrics", Checked: -1, W: 240, H: 160,
			Children: []*platform.AXNode{
				{ID: "btn", Role: "button", Label: "Run", Checked: -1, X: 10, Y: 10, W: 80, H: 24, Actions: []string{"press", "focus"}},
				{ID: "sld", Role: "slider", Label: "Level", Value: "1", Checked: -1, X: 10, Y: 40, W: 120, H: 20, Actions: []string{"increment", "decrement"}},
				{ID: "txt", Role: "textfield", Label: "Note", Value: "hello", Checked: -1, X: 10, Y: 70, W: 140, H: 24, Actions: []string{"focus", "set_value"}},
			},
		}
		before := axEvents.Load()
		w.SetAccessibility(tree)
		w.refreshAXFrames()
		w.axTextSelected("txt")
		if got := axEvents.Load() - before; got != 0 || w.PublishesAccessibility() || pubChanged != 0 {
			t.Errorf("idle native AX window: axEvents=%d publishes=%v pubChanged=%d, want 0/false/0",
				got, w.PublishesAccessibility(), pubChanged)
		}

		// Three exported view query entry points.
		_ = send(view, "accessibilityChildren")
		if got := axEvents.Load() - before; got != 1 || !w.PublishesAccessibility() || pubChanged != 1 {
			t.Errorf("after accessibilityChildren: axEvents=%d publishes=%v pubChanged=%d, want 1/true/1",
				got, w.PublishesAccessibility(), pubChanged)
		}
		_ = send(view, "accessibilityFocusedUIElement")
		_ = send(view, "accessibilityHitTest:", nsPoint{X: 20, Y: 20})
		if got := axEvents.Load() - before; got != 3 || pubChanged != 1 {
			t.Errorf("after 3 view queries: axEvents=%d pubChanged=%d, want 3/1", got, pubChanged)
		}

		// Element action and text callbacks all record ExternalEventAccessibility
		// and post to the owning window's local app queue.
		btnEl := w.ax.nodes[axKey{id: "btn"}].el
		sldEl := w.ax.nodes[axKey{id: "sld"}].el
		txtEl := w.ax.nodes[axKey{id: "txt"}].el

		_ = sendBool(btnEl, "accessibilityPerformPress")
		_ = sendBool(sldEl, "accessibilityPerformIncrement")
		_ = sendBool(sldEl, "accessibilityPerformDecrement")
		send(btnEl, "setAccessibilityFocused:", true)
		_ = send(txtEl, "accessibilityValue")
		send(txtEl, "setAccessibilityValue:", nsString("world"))
		if got := axEvents.Load() - before; got != 9 {
			t.Errorf("after action and text callbacks: axEvents=%d, want 9", got)
		}
		a.mu.Lock()
		queued := len(a.queue)
		a.mu.Unlock()
		if queued != 5 {
			t.Errorf("local app queue len = %d, want 5 (press, inc, dec, focus, set_value)", queued)
		}

		// Once closed, view queries and element callbacks emit no further events.
		w.closed = true
		_ = send(view, "accessibilityChildren")
		_ = send(view, "accessibilityFocusedUIElement")
		_ = send(view, "accessibilityHitTest:", nsPoint{X: 20, Y: 20})
		_ = sendBool(btnEl, "accessibilityPerformPress")
		_ = sendBool(sldEl, "accessibilityPerformIncrement")
		send(btnEl, "setAccessibilityFocused:", true)
		_ = send(txtEl, "accessibilityValue")
		send(txtEl, "setAccessibilityValue:", nsString("ignored"))
		if got := axEvents.Load() - before; got != 9 {
			t.Errorf("closed window emitted extra AX events: got %d, want 9", got)
		}
	})

	if got := otherEvents.Load(); got != 0 {
		t.Errorf("unexpected non-AX external events recorded: %d", got)
	}
}

func TestGUIAXExternalEventNotification(t *testing.T) {
	useDefaultAccessibility(t)
	requireGUI(t)

	var axEvents atomic.Uint64
	platform.RegisterExternalEventObserver(func(kind platform.ExternalEventKind) {
		if kind == platform.ExternalEventAccessibility {
			axEvents.Add(1)
		}
	})
	t.Cleanup(func() { platform.RegisterExternalEventObserver(nil) })

	h := &lazyAXHandler{
		tree: &platform.AXNode{
			ID: "root", Role: "window", Label: "GUI AX Metrics", Checked: -1, W: 320, H: 240,
			Children: []*platform.AXNode{{
				ID: "btn", Role: "button", Label: "Act", Checked: -1, Focused: true,
				X: 20, Y: 20, W: 90, H: 28, Actions: []string{"focus", "press"},
			}},
		},
	}
	var w *window
	onMain(t, func() {
		pw, err := gui.NewWindow(platform.WindowOptions{Title: "GUI AX Metrics", Width: 320, Height: 240, Hidden: true}, h)
		if err != nil {
			panic(err)
		}
		w = pw.(*window)
		h.win = w
	})
	t.Cleanup(func() { onMain(t, w.Close) })
	exerciseAccessKitFocus(t, w)

	onMain(t, func() {
		before := axEvents.Load()
		w.frameRequested = true
		w.runFrame()
		if got := axEvents.Load() - before; got != 0 || w.PublishesAccessibility() || h.pubChanged != 0 {
			t.Errorf("unprobed GUI window: axEvents=%d publishes=%v pubChanged=%d, want 0/false/0",
				got, w.PublishesAccessibility(), h.pubChanged)
		}

		kids := axArray(send(w.view, "accessibilityChildren"))
		if len(kids) != 1 || !w.PublishesAccessibility() || h.pubChanged != 1 {
			t.Errorf("first children probe failed: kids=%d publishes=%v pubChanged=%d",
				len(kids), w.PublishesAccessibility(), h.pubChanged)
			return
		}
		_ = send(w.view, "accessibilityFocusedUIElement")
		vp := msgConvRect(w.view, sel("convertRect:toView:"), nsRect{Origin: nsPoint{X: 30, Y: 30}, Size: nsSize{W: 1, H: 1}}, 0)
		sp := msgPointToPt(w.nsWindow, sel("convertPointToScreen:"), vp.Origin)
		_ = send(w.view, "accessibilityHitTest:", sp)
		_ = sendBool(kids[0], "accessibilityPerformPress")
		if got := axEvents.Load() - before; got != 4 || h.pubChanged != 1 {
			t.Errorf("GUI native AX probes: axEvents=%d pubChanged=%d, want 4/1", got, h.pubChanged)
		}
	})
}
