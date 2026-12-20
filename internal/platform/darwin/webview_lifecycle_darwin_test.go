//go:build darwin && !ios && arm64

package darwin

import (
	"errors"
	"runtime"
	"testing"
	"unsafe"

	"github.com/ebitengine/purego/objc"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestWebViewStaleNavigation(t *testing.T) {
	h := &webHost{pending: "https://example.com/next", pendingNav: 2}
	h.settleNavigation(1)
	if h.pendingNav != 2 || h.pending == "" {
		t.Fatal("old commit cleared the next recovery target")
	}
}

func TestWebViewCanceledRequests(t *testing.T) {
	a := &app{}
	rec := &webTestHandler{}
	h := &webHost{w: &window{app: a, ready: true, h: rec}, view: 1, requests: map[uint64]webRequest{
		1: {kind: webRequestConfirm}, 2: {kind: webRequestFiles}, 3: {kind: webRequestAlert},
	}}
	h.postEvent(platform.WebViewEvent{Kind: platform.WebViewEventDialog, ReqID: 1})
	h.postEvent(platform.WebViewEvent{Kind: platform.WebViewEventFileChooser, ReqID: 2})
	h.postEvent(platform.WebViewEvent{Kind: platform.WebViewEventDialog, ReqID: 3})
	h.postEvent(platform.WebViewEvent{Kind: platform.WebViewEventEval, ReqID: 1})
	delete(h.requests, 1)
	delete(h.requests, 2)
	for _, run := range a.queue {
		run()
	}
	if len(rec.events) != 2 || rec.events[0].ReqID != 3 || rec.events[1].Kind != platform.WebViewEventEval {
		t.Fatalf("delivered events = %+v", rec.events)
	}
}

func TestWebViewDestroyDetachesDelegateBeforeCancelRequests(t *testing.T) {
	if err := loadRuntime(); err != nil {
		t.Fatalf("loadRuntime: %v", err)
	}
	onAnyMain(t, func() {
		a := &app{}
		w := &window{app: a, ready: true}
		del := send(class("NSObject"), "new")
		h := &webHost{w: w, delegate: del}
		webDelegates[del] = h
		defer delete(webDelegates, del)

		var callbackCalls int
		var delegateWasZero, routeWasRemoved bool
		blk := objc.NewBlock(func(objc.Block) {
			callbackCalls++
			delegateWasZero = h.delegate == 0
			_, stillRouted := webDelegates[del]
			routeWasRemoved = !stillRouted
		})
		h.addRequest(webRequestAlert, blk)
		blk.Release()

		h.destroy()

		if callbackCalls != 1 {
			t.Fatalf("cancelRequests invoked completion %d times, want 1", callbackCalls)
		}
		if !delegateWasZero || !routeWasRemoved {
			t.Fatalf("delegate was still attached during cancelRequests: delegateZero=%v routeRemoved=%v",
				delegateWasZero, routeWasRemoved)
		}
		if len(h.requests) != 0 {
			t.Fatalf("pending requests left after destroy: %d", len(h.requests))
		}
	})
}

func TestWebViewEmptyRegionSnapshotPostsAsynchronously(t *testing.T) {
	if err := loadRuntime(); err != nil {
		t.Fatalf("loadRuntime: %v", err)
	}
	onAnyMain(t, func() {
		a := &app{}
		rec := &webTestHandler{}
		w := &window{app: a, ready: true, scale: 2, h: rec}
		h := &webHost{
			w:    w,
			view: 1,
			spec: platform.HostSpec{
				ID:   "web",
				Mode: platform.HostSnapshot,
				Rect: platform.Rect{X: 10, Y: 20, W: 100, H: 80},
				// Empty Occlude produces an empty capture rect inside SyncHosts.
			},
		}

		h.refreshSnapshot()

		if len(rec.events) != 0 {
			t.Fatalf("empty-region snapshot delivered HostEvent synchronously: %+v", rec.events)
		}
		if h.ready {
			t.Fatal("empty-region snapshot marked host ready synchronously")
		}
		if len(a.queue) != 1 {
			t.Fatalf("queued async completions = %d, want 1", len(a.queue))
		}
		a.queue[0]()
		if !h.ready || len(rec.events) != 1 || rec.events[0].Kind != platform.WebViewEventSnapshot {
			t.Fatalf("after async completion: ready=%v events=%+v", h.ready, rec.events)
		}
	})
}

func TestWebViewLivenessAndShutdownBarriers(t *testing.T) {
	if err := loadRuntime(); err != nil {
		t.Fatalf("loadRuntime: %v", err)
	}

	// 1. HostCommand rejects commands on closed/destroyed windows, shutting-down/dead apps, or zero views.
	for _, tc := range []struct {
		name  string
		setup func(*app, *window, *webHost)
	}{
		{"windowClosed", func(_ *app, w *window, _ *webHost) { w.closed = true }},
		{"windowDestroyed", func(_ *app, w *window, _ *webHost) { w.destroyed = true }},
		{"appShuttingDown", func(a *app, _ *window, _ *webHost) { a.shuttingDown = true }},
		{"appDead", func(a *app, _ *window, _ *webHost) { a.dead.Store(true) }},
		{"zeroView", func(_ *app, _ *window, h *webHost) { h.view = 0 }},
	} {
		t.Run("HostCommand/"+tc.name, func(t *testing.T) {
			onAnyMain(t, func() {
				a := &app{}
				w := &window{app: a, ready: true, webHosts: map[string]*webHost{}}
				h := &webHost{w: w, view: 1, spec: platform.HostSpec{ID: "web"}}
				w.webHosts["web"] = h
				tc.setup(a, w, h)

				err := w.HostCommand("web", platform.WebViewCommand{Kind: platform.WebViewCmdBack})
				if !errors.Is(err, errWebHostClosed) {
					t.Fatalf("HostCommand(%s) = %v, want errWebHostClosed", tc.name, err)
				}
			})
		})
	}

	onAnyMain(t, func() {
		// 2. BeginHostFrame returns nil when inactive, and finish becomes a no-op after close/shutdown.
		a := &app{}
		w := &window{app: a, ready: true, webHosts: map[string]*webHost{}}
		w.webHosts["web"] = &webHost{w: w, view: 1}
		w.closed = true
		if finish := w.BeginHostFrame(nil); finish != nil {
			t.Fatal("BeginHostFrame returned non-nil finish closure on closed window")
		}
		w.closed = false
		a.shuttingDown = true
		if finish := w.BeginHostFrame(nil); finish != nil {
			t.Fatal("BeginHostFrame returned non-nil finish closure while app shutting down")
		}

		// Capture finish closure while live (with a zero-view host so BeginHostFrame touches no ObjC),
		// then close window before calling finish(true) and finish(false).
		a2 := &app{}
		w2 := &window{app: a2, ready: true, webHosts: map[string]*webHost{}}
		h2 := &webHost{
			w:        w2,
			view:     0,
			spec:     platform.HostSpec{ID: "web", Mode: platform.HostLive},
			snapshot: platform.HostImage{Region: platform.Rect{W: 10, H: 10}},
		}
		w2.webHosts["web"] = h2
		finish := w2.BeginHostFrame([]platform.HostSpec{{ID: "web", Mode: platform.HostLive}})
		if finish == nil {
			t.Fatal("BeginHostFrame returned nil on live window with host")
		}
		h2.view = 1
		w2.closed = true
		finish(true)
		finish(false)
		if len(a2.queue) != 0 {
			t.Fatalf("BeginHostFrame finish posted %d callbacks after window close, want 0", len(a2.queue))
		}

		// 3. ClearWebsiteData entry and completion barriers + callbackDepth tracking.
		a3 := &app{shuttingDown: true}
		var called int
		a3.ClearWebsiteData(func(error) { called++ })
		a3.finishClearWebsiteData(func(error) { called++ })
		if called != 0 || len(a3.queue) != 0 {
			t.Fatalf("ClearWebsiteData ran while shuttingDown: called=%d queued=%d", called, len(a3.queue))
		}
		a3.shuttingDown = false
		a3.dead.Store(true)
		a3.ClearWebsiteData(func(error) { called++ })
		a3.finishClearWebsiteData(func(error) { called++ })
		if called != 0 || len(a3.queue) != 0 {
			t.Fatalf("ClearWebsiteData ran while dead: called=%d queued=%d", called, len(a3.queue))
		}

		a4 := &app{}
		var depthInside int
		a4.finishClearWebsiteData(func(err error) {
			if err != nil {
				t.Errorf("unexpected err: %v", err)
			}
			called++
			depthInside = a4.callbackDepth
		})
		if called != 1 || depthInside != 1 || a4.callbackDepth != 0 {
			t.Fatalf("ClearWebsiteData callback tracking: called=%d depthInside=%d depthAfter=%d",
				called, depthInside, a4.callbackDepth)
		}

		// 4. newBlock wraps WebKit completion callbacks with enterCallback/leaveCallback.
		h4 := &webHost{w: &window{app: a4, ready: true}}
		var blockDepth int
		b := h4.newBlock(func(_, _ objc.ID) {
			blockDepth = a4.callbackDepth
		})
		if !invokeForeignBlock(uintptr(b), 0, 0) {
			t.Fatal("invokeForeignBlock returned false for live newBlock")
		}
		if blockDepth != 1 || a4.callbackDepth != 0 || len(h4.blocks) != 0 {
			t.Fatalf("newBlock callback tracking: depthInside=%d depthAfter=%d remainingBlocks=%d",
				blockDepth, a4.callbackDepth, len(h4.blocks))
		}
	})
}

func TestInvokeForeignBlockNilAndZeroInvokeSafety(t *testing.T) {
	if err := loadRuntime(); err != nil {
		t.Fatalf("loadRuntime: %v", err)
	}
	onAnyMain(t, func() {
		// Nil block must be rejected cleanly.
		if foreignBlockInvoke(0) != 0 {
			t.Fatal("foreignBlockInvoke(0) != 0")
		}
		if invokeForeignBlock(0) || invokeForeignBlock(0, 1) {
			t.Fatal("invokeForeignBlock(0) returned true")
		}
		webDecision(0, true)
		webCallHandler(webRequestAlert, 0, true, "", nil)
		webCallHandler(webRequestConfirm, 0, true, "", nil)

		// Non-nil block header with nil invoke pointer must be rejected cleanly.
		type fakeBlockLiteral struct {
			isa      uintptr
			flags    int32
			reserved int32
			invoke   uintptr
		}
		zeroInvoke := fakeBlockLiteral{isa: 0xdeadbeef, invoke: 0}
		ptr := uintptr(unsafe.Pointer(&zeroInvoke))
		if foreignBlockInvoke(ptr) != 0 {
			t.Fatal("foreignBlockInvoke returned non-zero for nil invoke pointer")
		}
		if invokeForeignBlock(ptr) || invokeForeignBlock(ptr, 7) {
			t.Fatal("invokeForeignBlock called nil invoke pointer")
		}
		webDecision(objc.Block(ptr), true)
		webCallHandler(webRequestAlert, objc.Block(ptr), true, "", nil)
		webCallHandler(webRequestConfirm, objc.Block(ptr), true, "", nil)
		runtime.KeepAlive(&zeroInvoke)

		// Real Objective-C blocks with 0 and 1 arguments invoke through the shared helper.
		var voidCalls int
		b0 := objc.NewBlock(func(objc.Block) { voidCalls++ })
		defer b0.Release()
		if !invokeForeignBlock(uintptr(b0)) || voidCalls != 1 {
			t.Fatalf("0-arg invokeForeignBlock failed: calls=%d", voidCalls)
		}

		var gotArgs []uintptr
		b1 := objc.NewBlock(func(_ objc.Block, arg uintptr) { gotArgs = append(gotArgs, arg) })
		defer b1.Release()
		if !invokeForeignBlock(uintptr(b1), 0x1234) {
			t.Fatal("1-arg invokeForeignBlock returned false")
		}
		webDecision(b1, true)
		webDecision(b1, false)
		if len(gotArgs) != 3 || gotArgs[0] != 0x1234 || gotArgs[1] != 1 || gotArgs[2] != 0 {
			t.Fatalf("1-arg invocations = %v, want [0x1234 1 0]", gotArgs)
		}
	})
}
