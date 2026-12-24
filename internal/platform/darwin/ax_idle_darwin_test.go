//go:build darwin && !ios && arm64

package darwin

import (
	"slices"
	"testing"
	"time"

	"github.com/ebitengine/purego/objc"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestAXIdleZeroWakeupsWithoutExternalProbe(t *testing.T) {
	onAnyMain(t, func() {
		a := &app{}
		pubChanged := 0
		h := &darwinAccessKitTestHandler{
			darwinLifecycleStubHandler: &darwinLifecycleStubHandler{},
			onPubChanged: func() {
				pubChanged++
			},
		}
		w := &window{
			app:   a,
			h:     h,
			ready: true,
			scale: 1,
		}
		tree := &platform.AXNode{
			ID: "root", Role: "window", Label: "Idle", Checked: -1, W: 320, H: 240,
			Children: []*platform.AXNode{{
				ID: "btn", Role: "button", Label: "OK", Checked: -1, X: 10, Y: 10, W: 80, H: 24,
				Actions: []string{"press"},
			}},
		}

		// Before any external query, native accessibility stays inactive and
		// performs no tree build, no pool churn, and no UI queue wakeup.
		if w.PublishesAccessibility() {
			t.Error("PublishesAccessibility() = true before any external query")
		}
		w.SetAccessibility(tree)
		w.refreshAXFrames()
		w.axTextSelected("field")
		w.notifyWebHostsAXChanged()

		a.mu.Lock()
		queued := len(a.queue)
		a.mu.Unlock()
		if w.ax.installed || len(w.ax.nodes) != 0 || pubChanged != 0 || queued != 0 {
			t.Errorf("unprobed native AX state: installed=%v nodes=%d pubChanged=%d queued=%d, want false/0/0/0",
				w.ax.installed, len(w.ax.nodes), pubChanged, queued)
		}

		// Explicit activation notifies the handler once; a window without an
		// ObjC view stops before publishing.
		w.closed = true
		w.ensureAXActive()
		if pubChanged != 0 {
			t.Errorf("closed window ensureAXActive triggered handler %d times, want 0", pubChanged)
		}
		w.closed = false
		w.ax.updateNeeded = false
		w.ensureAXActive()
		a.mu.Lock()
		queued = len(a.queue)
		a.mu.Unlock()
		if !w.PublishesAccessibility() || pubChanged != 1 || queued != 0 {
			t.Errorf("after ensureAXActive: publishes=%v pubChanged=%d queued=%d, want true/1/0",
				w.PublishesAccessibility(), pubChanged, queued)
		}

		// Sticky per-window activation must not re-notify on repeat calls.
		w.ensureAXActive()
		if pubChanged != 1 {
			t.Errorf("repeat ensureAXActive notified %d times, want 1", pubChanged)
		}

		// Teardown clears all native AX lifecycle flags cleanly.
		w.clearAX()
		if w.ax.active || w.ax.activating || w.ax.inQuery || w.ax.publishing || w.ax.updateNeeded || w.ax.posted {
			t.Errorf("clearAX left state flags set: %+v", w.ax)
		}
	})
}

func TestGUIAXOnDemandActivation(t *testing.T) {
	useDefaultAccessibility(t)
	requireGUI(t)

	makeLazyWindow := func(title, label string, focused bool) (*window, *lazyAXHandler) {
		h := &lazyAXHandler{
			tree: &platform.AXNode{
				ID: "root", Role: "window", Label: title, Checked: -1, W: 320, H: 240,
				Children: []*platform.AXNode{{
					ID: "btn", Role: "button", Label: label, Checked: -1, Focused: focused,
					X: 20, Y: 24, W: 100, H: 32, Actions: []string{"focus", "press"},
				}},
			},
		}
		var w *window
		onMain(t, func() {
			pw, err := gui.NewWindow(platform.WindowOptions{Title: title, Width: 320, Height: 240, Hidden: true}, h)
			if err != nil {
				panic(err)
			}
			w = pw.(*window)
			h.win = w
		})
		t.Cleanup(func() { onMain(t, w.Close) })
		return w, h
	}

	queueLen := func(w *window) int {
		w.app.mu.Lock()
		defer w.app.mu.Unlock()
		return len(w.app.queue)
	}

	t.Run("ChildrenActivationAndNoUpfrontWork", func(t *testing.T) {
		w, h := makeLazyWindow("Native AX children", "OnDemand", true)
		onMain(t, func() {
			if w.accessKit != nil {
				t.Errorf("expected built-in NSAccessibility backend")
				return
			}
			if w.PublishesAccessibility() {
				t.Errorf("new window reported PublishesAccessibility() == true before any query")
				return
			}
			w.frameRequested = true
			w.runFrame()
			w.frameRequested = true
			w.runFrame()
			if w.PublishesAccessibility() || h.pubChanged != 0 || h.treesBuilt != 0 || w.ax.installed || len(w.ax.nodes) != 0 {
				t.Errorf("ordinary frames activated or built AX tree: publishes=%v pubChanged=%d treesBuilt=%d installed=%v nodes=%d",
					w.PublishesAccessibility(), h.pubChanged, h.treesBuilt, w.ax.installed, len(w.ax.nodes))
			}
			// Focused query on an unfocused window must not activate AX.
			if focused := send(w.view, "accessibilityFocusedUIElement"); focused != 0 {
				t.Errorf("unfocused window accessibilityFocusedUIElement = %#x, want 0", focused)
			}
			if w.PublishesAccessibility() || h.pubChanged != 0 {
				t.Errorf("unfocused focus query activated AX: publishes=%v pubChanged=%d",
					w.PublishesAccessibility(), h.pubChanged)
			}
		})

		exerciseAccessKitFocus(t, w)
		onMain(t, func() {
			if w.PublishesAccessibility() || h.pubChanged != 0 || h.treesBuilt != 0 {
				t.Errorf("focus change activated AX prematurely: publishes=%v pubChanged=%d treesBuilt=%d",
					w.PublishesAccessibility(), h.pubChanged, h.treesBuilt)
				return
			}
			btn := axElementWithRole(w.view, "AXButton")
			if btn == 0 {
				t.Errorf("first accessibilityChildren query returned no AXButton")
				return
			}
			if got := goString(send(btn, "accessibilityTitle")); got != "OnDemand" {
				t.Errorf("button title = %q, want OnDemand", got)
			}
			if !w.PublishesAccessibility() || h.pubChanged != 1 || h.treesBuilt != 1 {
				t.Errorf("after first query: publishes=%v pubChanged=%d treesBuilt=%d, want true/1/1",
					w.PublishesAccessibility(), h.pubChanged, h.treesBuilt)
			}
			if w.timer != 0 || queueLen(w) != 0 {
				t.Errorf("synchronous activation left timer=%#x queue=%d, want 0/0", w.timer, queueLen(w))
			}
			if focused := send(w.view, "accessibilityFocusedUIElement"); focused != btn {
				t.Errorf("focused element = %#x, want button %#x", focused, btn)
			}
			vp := msgConvRect(w.view, sel("convertRect:toView:"), nsRect{Origin: nsPoint{X: 30, Y: 36}, Size: nsSize{W: 1, H: 1}}, 0)
			sp := msgPointToPt(w.nsWindow, sel("convertPointToScreen:"), vp.Origin)
			if hit := send(w.view, "accessibilityHitTest:", sp); hit != btn {
				t.Errorf("hit test = %#x, want button %#x", hit, btn)
			}
			if h.pubChanged != 1 {
				t.Errorf("subsequent queries triggered AccessibilityPublicationChanged %d times, want 1", h.pubChanged)
			}
		})
	})

	t.Run("HitTestActivation", func(t *testing.T) {
		w, h := makeLazyWindow("Native AX hit", "HitMe", false)
		onMain(t, func() {
			if w.PublishesAccessibility() {
				t.Errorf("expected inactive before HitTest")
				return
			}
			vp := msgConvRect(w.view, sel("convertRect:toView:"), nsRect{Origin: nsPoint{X: 40, Y: 36}, Size: nsSize{W: 1, H: 1}}, 0)
			sp := msgPointToPt(w.nsWindow, sel("convertPointToScreen:"), vp.Origin)
			hit := send(w.view, "accessibilityHitTest:", sp)
			if hit == 0 || goString(send(hit, "accessibilityTitle")) != "HitMe" {
				t.Errorf("first HitTest = %#x title=%q, want HitMe", hit, goString(send(hit, "accessibilityTitle")))
				return
			}
			if !w.PublishesAccessibility() || h.pubChanged != 1 || h.treesBuilt != 1 || w.timer != 0 || queueLen(w) != 0 {
				t.Errorf("publishes=%v pubChanged=%d treesBuilt=%d timer=%#x queue=%d, want true/1/1/0/0",
					w.PublishesAccessibility(), h.pubChanged, h.treesBuilt, w.timer, queueLen(w))
			}
		})
	})

	t.Run("FocusedElementActivation", func(t *testing.T) {
		w, h := makeLazyWindow("Native AX focus", "FocusMe", true)
		exerciseAccessKitFocus(t, w)
		onMain(t, func() {
			if w.PublishesAccessibility() {
				t.Errorf("expected inactive before Focused query")
				return
			}
			focused := send(w.view, "accessibilityFocusedUIElement")
			if focused == 0 || goString(send(focused, "accessibilityTitle")) != "FocusMe" {
				t.Errorf("first accessibilityFocusedUIElement = %#x title=%q, want FocusMe",
					focused, goString(send(focused, "accessibilityTitle")))
				return
			}
			if !w.PublishesAccessibility() || h.pubChanged != 1 || h.treesBuilt != 1 || w.timer != 0 || queueLen(w) != 0 {
				t.Errorf("publishes=%v pubChanged=%d treesBuilt=%d timer=%#x queue=%d, want true/1/1/0/0",
					w.PublishesAccessibility(), h.pubChanged, h.treesBuilt, w.timer, queueLen(w))
			}
		})
	})

	t.Run("InFrameDeferredFallback", func(t *testing.T) {
		w, h := makeLazyWindow("Native AX in-frame", "Deferred", false)
		onMain(t, func() {
			var btnInFrame objc.ID
			h.onFrame = func() {
				if h.pubChanged == 0 {
					btnInFrame = axElementWithRole(w.view, "AXButton")
				}
			}
			w.frameRequested = true
			w.runFrame()
			h.onFrame = nil
			if h.pubChanged != 1 || !w.PublishesAccessibility() {
				t.Errorf("reentrant query: pubChanged=%d publishes=%v, want 1/true", h.pubChanged, w.PublishesAccessibility())
				return
			}
			if btnInFrame != 0 || h.treesBuilt != 0 {
				t.Errorf("reentrant query should defer Frame build: btnInFrame=%#x treesBuilt=%d", btnInFrame, h.treesBuilt)
			}
		})
		waitFor(t, "deferred tree after in-frame activation", 2*time.Second, func() (done bool) {
			onMain(t, func() {
				done = axElementWithRole(w.view, "AXButton") != 0 && h.treesBuilt == 1
			})
			return done
		})
	})
}

func TestGUIAXHitTestDeepDFS(t *testing.T) {
	useDefaultAccessibility(t)
	requireGUI(t)

	w := openWindow(t, platform.WindowOptions{Title: "Native AX deep hit test", Width: 320, Height: 240, Hidden: true}, &recorder{})
	leafBack := &platform.AXNode{ID: "back-leaf", Role: "button", Label: "BackLeaf", Checked: -1,
		X: 20, Y: 20, W: 100, H: 80, Actions: []string{"press"}}
	backContainer := &platform.AXNode{ID: "back-group", Role: "group", Checked: -1,
		// Intentionally zero-sized parent: descendants must still hit-test.
		Children: []*platform.AXNode{leafBack}}
	leafFront := &platform.AXNode{ID: "front-leaf", Role: "button", Label: "FrontLeaf", Checked: -1,
		X: 60, Y: 40, W: 80, H: 40, Actions: []string{"press"}}
	nestedFront := &platform.AXNode{ID: "front-group", Role: "group", Checked: -1,
		X: 50, Y: 30, W: 100, H: 60, Children: []*platform.AXNode{leafFront}}
	overlayLeaf := &platform.AXNode{ID: "overlay-leaf", Role: "button", Label: "OverlayLeaf", Checked: -1,
		X: 180, Y: 60, W: 70, H: 36, Actions: []string{"press"}}
	overlayParent := &platform.AXNode{ID: "overlay", Role: "dialog", Checked: -1,
		// Popover descendant extends outside parent rect.
		X: 10, Y: 10, W: 10, H: 10, Children: []*platform.AXNode{overlayLeaf}}
	emptyBox := &platform.AXNode{ID: "empty", Role: "button", Label: "Empty", Checked: -1,
		X: 20, Y: 150, W: 0, H: 30, Actions: []string{"press"}}

	onMain(t, func() {
		w.SetAccessibility(&platform.AXNode{
			ID: "root", Role: "window", Checked: -1, W: 320, H: 240,
			Children: []*platform.AXNode{backContainer, nestedFront, overlayParent, emptyBox},
		})
		toScreen := func(x, y float64) nsPoint {
			pt := msgConvPoint(w.view, sel("convertPoint:toView:"), nsPoint{X: x, Y: y}, 0)
			return msgPointToPt(w.nsWindow, sel("convertPointToScreen:"), pt)
		}
		hitID := func(x, y float64) (objc.ID, string) {
			el := send(w.view, "accessibilityHitTest:", toScreen(x, y))
			if el == 0 {
				return 0, ""
			}
			return el, goString(send(el, "accessibilityIdentifier"))
		}

		// Deep leaf inside zero-sized parent hits where not covered.
		if _, id := hitID(30, 30); id != "back-leaf" {
			t.Errorf("hit (30,30) = %q, want back-leaf", id)
		}
		// Overlapping later sibling's deep descendant wins over back-leaf.
		if _, id := hitID(70, 50); id != "front-leaf" {
			t.Errorf("hit (70,50) = %q, want front-leaf", id)
		}
		// Inside front-group outside front-leaf hits front-group.
		if _, id := hitID(55, 35); id != "front-group" {
			t.Errorf("hit (55,35) = %q, want front-group", id)
		}
		// Descendant drawn outside its parent's bounds still wins.
		if _, id := hitID(190, 75); id != "overlay-leaf" {
			t.Errorf("hit (190,75) = %q, want overlay-leaf", id)
		}
		// Empty-rect node is skipped and falls back to the content view.
		if el, _ := hitID(20, 160); el != w.view {
			t.Errorf("hit on empty node = %#x, want view %#x", el, w.view)
		}
		// Blank point inside view returns view; outside view returns 0.
		if el, _ := hitID(290, 210); el != w.view {
			t.Errorf("hit on blank area = %#x, want view %#x", el, w.view)
		}
		if el, _ := hitID(500, 500); el != 0 {
			t.Errorf("hit outside view = %#x, want 0", el)
		}
	})
}

func TestGUIAXWebViewClipAndClose(t *testing.T) {
	useDefaultAccessibility(t)
	requireGUI(t)

	w := openWindow(t, platform.WindowOptions{Title: "Native AX WebView clip and close", Width: 320, Height: 240, Hidden: true}, &recorder{})
	webRect := platform.Rect{X: 100, Y: 60, W: 160, H: 120}
	spec := platform.HostSpec{
		ID: "web", Kind: platform.HostWebView, Mode: platform.HostLive, Focus: true,
		Rect: webRect, Clip: platform.Rect{X: 120, Y: 60, W: 140, H: 120},
		Config: platform.WebViewConfig{Ephemeral: true},
	}
	tree := &platform.AXNode{
		ID: "root", Role: "window", Checked: -1, W: 320, H: 240,
		Children: []*platform.AXNode{
			{ID: "btn-a", Role: "button", Label: "BtnA", Checked: -1, Focused: true, X: 10, Y: 60, W: 80, H: 30, Actions: []string{"focus", "press"}},
			{ID: "web", Role: "webview", Checked: -1},
			{ID: "btn-b", Role: "button", Label: "BtnB", Checked: -1, X: 270, Y: 60, W: 40, H: 30, Actions: []string{"press"}},
		},
	}
	toScreen := func(x, y float64) nsPoint {
		pt := msgConvPoint(w.view, sel("convertPoint:toView:"), nsPoint{X: x, Y: y}, 0)
		return msgPointToPt(w.nsWindow, sel("convertPointToScreen:"), pt)
	}

	onMain(t, func() {
		w.SyncHosts([]platform.HostSpec{spec})
		h := w.webHosts["web"]
		if h == nil || h.view == 0 {
			t.Fatalf("WKWebView host was not created")
		}
		// Hitting the visible WebView must forward to WKWebView without
		// activating the native AX tree.
		native := send(h.view, "accessibilityHitTest:", toScreen(180, 90))
		if native == 0 {
			native = h.view
		}
		if got := send(w.view, "accessibilityHitTest:", toScreen(180, 90)); got != native {
			t.Errorf("hit inside visible WebView = %#x, want %#x", got, native)
		}
		if w.PublishesAccessibility() {
			t.Errorf("WebView hit test prematurely activated native AX tree")
		}

		// Native bridge keeps the WKWebView in its semantic sibling slot.
		w.SetAccessibility(tree)
		kids := axArray(send(w.view, "accessibilityChildren"))
		if len(kids) != 3 || goString(send(kids[0], "accessibilityTitle")) != "BtnA" ||
			kids[1] != h.view || goString(send(kids[2], "accessibilityTitle")) != "BtnB" {
			t.Errorf("native sibling order mismatch: kids=%v web=%#x", kids, h.view)
		}
	})

	exerciseAccessKitFocus(t, w)
	onMain(t, func() {
		h := w.webHosts["web"]
		if h == nil {
			t.Fatal("WKWebView missing")
		}
		if got := send(w.view, "accessibilityFocusedUIElement"); got != h.view {
			t.Errorf("focused element with active WebView = %#x, want %#x", got, h.view)
		}

		// Clipping the WebView to an empty rect must return first responder to
		// w.view and schedule removal of the WebView stand-in from AX children.
		clipped := spec
		clipped.Focus = false
		clipped.Clip = platform.Rect{}
		w.SyncHosts([]platform.HostSpec{clipped})
		if w.webResponder() != nil || !w.viewFocused() {
			t.Errorf("clipping first-responder WebView did not restore view focus (webResponder=%v viewFocused=%v)",
				w.webResponder(), w.viewFocused())
		}
		kids := axArray(send(w.view, "accessibilityChildren"))
		if slices.Contains(kids, h.view) {
			t.Errorf("clipped WebView remained in native accessibility children")
		}
		if got := send(w.view, "accessibilityFocusedUIElement"); goString(send(got, "accessibilityTitle")) != "BtnA" {
			t.Errorf("focused element after clipping WebView = %#x (%q), want BtnA", got, goString(send(got, "accessibilityTitle")))
		}

		// Restoring visibility then closing via HostCommand must also refresh
		// the native AX tree and drop the stand-in.
		w.SyncHosts([]platform.HostSpec{spec})
		if kids := axArray(send(w.view, "accessibilityChildren")); !slices.Contains(kids, h.view) {
			t.Errorf("restored WebView missing from native accessibility children")
		}
		if err := w.HostCommand("web", platform.WebViewCommand{Kind: platform.WebViewCmdClose}); err != nil {
			t.Fatalf("WebViewCmdClose: %v", err)
		}
		if kids := axArray(send(w.view, "accessibilityChildren")); slices.Contains(kids, h.view) {
			t.Errorf("closed WebView remained in native accessibility children")
		}
	})
}
