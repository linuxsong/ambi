//go:build darwin && !ios && arm64

package darwin

import (
	"errors"
	"image"
	"runtime"
	"sync"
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
		rec := &webTestHandler{}
		w := &window{app: a, ready: true, scale: 2, h: rec, webHosts: map[string]*webHost{}}
		del := send(class("NSObject"), "new")
		h := &webHost{
			w:        w,
			view:     1,
			delegate: del,
			spec:     platform.HostSpec{ID: "web", Mode: platform.HostSnapshot, Occlude: platform.Rect{W: 20, H: 10}},
		}
		w.webHosts["web"] = h
		webDelegates[del] = h
		defer delete(webDelegates, del)

		var callbackCalls int
		var delegateWasZero, routeWasRemoved, hostWasRemoved, serialAdvanced bool
		var reentrantCloseErr error
		var snapDone func()
		var serialBefore uint64

		blk := objc.NewBlock(func(objc.Block) {
			callbackCalls++
			delegateWasZero = h.delegate == 0
			_, stillRouted := webDelegates[del]
			routeWasRemoved = !stillRouted
			_, stillInMap := w.webHosts["web"]
			hostWasRemoved = !stillInMap
			serialAdvanced = h.serial > serialBefore

			// Even if an in-flight snapshot callback fires synchronously inside
			// cancelRequests (including with a non-zero view check bypassed),
			// serial invalidation must drop it without delivering HostEvent.
			h.view = 1
			snapDone()
			h.view = 0

			// Reentrant Close inside cancelRequests must see the host already
			// detached and never destroy a second time.
			reentrantCloseErr = w.HostCommand("web", platform.WebViewCommand{Kind: platform.WebViewCmdClose})
		})
		h.addRequest(webRequestAlert, blk)
		blk.Release()

		// Queue an in-flight snapshot completion (dialogOpen forces async Post without WebKit).
		h.refreshSnapshot()
		if len(a.queue) != 1 {
			mainFatalf("queued snapshot callbacks = %d, want 1", len(a.queue))
		}
		snapDone = a.queue[0]
		a.queue = nil
		serialBefore = h.serial
		// Zero synthetic non-ObjC view handle so destroy does not send stopLoading to ID 1.
		h.view = 0

		if err := w.HostCommand("web", platform.WebViewCommand{Kind: platform.WebViewCmdClose}); err != nil {
			mainFatalf("HostCommand(Close) = %v", err)
		}

		if callbackCalls != 1 {
			mainFatalf("cancelRequests invoked completion %d times, want 1", callbackCalls)
		}
		if !delegateWasZero || !routeWasRemoved || !hostWasRemoved || !serialAdvanced {
			mainFatalf("destroy ordering invariant failed: delegateZero=%v routeRemoved=%v hostRemoved=%v serialAdvanced=%v",
				delegateWasZero, routeWasRemoved, hostWasRemoved, serialAdvanced)
		}
		if !errors.Is(reentrantCloseErr, platform.ErrUnsupported) {
			mainFatalf("reentrant Close err = %v, want ErrUnsupported", reentrantCloseErr)
		}
		if len(rec.events) != 0 || h.ready {
			mainFatalf("in-flight snapshot escaped during destroy: events=%+v ready=%v", rec.events, h.ready)
		}
		if len(h.requests) != 0 {
			mainFatalf("pending requests left after destroy: %d", len(h.requests))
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
			mainFatalf("empty-region snapshot delivered HostEvent synchronously: %+v", rec.events)
		}
		if h.ready {
			mainFail("empty-region snapshot marked host ready synchronously")
		}
		if len(a.queue) != 1 {
			mainFatalf("queued async completions = %d, want 1", len(a.queue))
		}
		a.queue[0]()
		if !h.ready || len(rec.events) != 1 || rec.events[0].Kind != platform.WebViewEventSnapshot {
			mainFatalf("after async completion: ready=%v events=%+v", h.ready, rec.events)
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
					mainFatalf("HostCommand(%s) = %v, want errWebHostClosed", tc.name, err)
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
			mainFail("BeginHostFrame returned non-nil finish closure on closed window")
		}
		w.closed = false
		a.shuttingDown = true
		if finish := w.BeginHostFrame(nil); finish != nil {
			mainFail("BeginHostFrame returned non-nil finish closure while app shutting down")
		}

		// Capture finish closure while live (with a zero-view host so BeginHostFrame touches no ObjC),
		// then close window before calling finish(true) and finish(false). Both HostLive (with non-nil
		// snapshot pixels) and HostSnapshot (ready && !composited) would emit snapshotEvent if the
		// !w.webActive() barrier were absent.
		a2 := &app{}
		w2 := &window{app: a2, ready: true, scale: 2, webHosts: map[string]*webHost{}}
		liveSpec := platform.HostSpec{ID: "live", Mode: platform.HostLive}
		snapSpec := platform.HostSpec{ID: "snap", Mode: platform.HostSnapshot, Occlude: platform.Rect{W: 10, H: 10}}
		hLive := &webHost{
			w:    w2,
			view: 0,
			spec: liveSpec,
			snapshot: platform.HostImage{
				Pixels: image.NewRGBA(image.Rect(0, 0, 1, 1)),
				Region: platform.Rect{W: 10, H: 10},
			},
		}
		hSnap := &webHost{
			w:     w2,
			view:  0,
			spec:  snapSpec,
			ready: true,
			snapshot: platform.HostImage{
				Pixels: image.NewRGBA(image.Rect(0, 0, 1, 1)),
				Region: platform.Rect{W: 10, H: 10},
			},
		}
		hSnap.capture = hSnap.captureRect(snapSpec)
		w2.webHosts["live"] = hLive
		w2.webHosts["snap"] = hSnap
		finish := w2.BeginHostFrame([]platform.HostSpec{liveSpec, snapSpec})
		if finish == nil {
			mainFail("BeginHostFrame returned nil on live window with hosts")
		}
		hLive.view = 1
		hSnap.view = 1
		w2.closed = true
		finish(true)
		finish(false)
		if len(a2.queue) != 0 || hLive.snapshot.Pixels == nil || hSnap.composited {
			mainFatalf("BeginHostFrame finish ran after window close: queued=%d livePixels=%v snapComposited=%v",
				len(a2.queue), hLive.snapshot.Pixels != nil, hSnap.composited)
		}

		// 2b. SyncHosts and CaptureHost liveness barriers.
		aSync := &app{shuttingDown: true}
		wSync := &window{app: aSync, ready: true, webHosts: map[string]*webHost{"keep": {}}}
		wSync.SyncHosts(nil)
		if _, ok := wSync.webHosts["keep"]; !ok {
			mainFail("SyncHosts mutated webHosts while app was shutting down")
		}

		aCap := &app{shuttingDown: true}
		wCap := &window{app: aCap, ready: true, scale: 2, webHosts: map[string]*webHost{}}
		wCap.webHosts["web"] = &webHost{
			w:        wCap,
			view:     1,
			spec:     platform.HostSpec{ID: "web", Clip: platform.Rect{W: 20, H: 20}, Rect: platform.Rect{W: 20, H: 20}},
			requests: map[uint64]webRequest{1: {kind: webRequestAlert}},
		}
		var capCalls int
		wCap.CaptureHost("web", func(img platform.HostImage) {
			capCalls++
			if img.Pixels != nil {
				t.Errorf("CaptureHost returned pixels while shutting down")
			}
		})
		if capCalls != 1 || len(aCap.queue) != 0 {
			mainFatalf("CaptureHost did not short-circuit on inactive app: calls=%d queued=%d", capCalls, len(aCap.queue))
		}

		// 3. ClearWebsiteData settles asynchronously while the loop is running and
		// shutting down, and falls back synchronously once the loop has stopped/died.
		aRunShut := &app{running: true, shuttingDown: true}
		var asyncErrs []error
		aRunShut.ClearWebsiteData(func(err error) { asyncErrs = append(asyncErrs, err) })
		if len(asyncErrs) != 0 || len(aRunShut.queue) != 1 {
			mainFatalf("ClearWebsiteData while running+shuttingDown ran synchronously: errs=%v queued=%d", asyncErrs, len(aRunShut.queue))
		}
		aRunShut.queue[0]()
		aRunShut.shutdown()
		if len(asyncErrs) != 1 || !errors.Is(asyncErrs[0], errWebHostClosed) || len(aRunShut.webDataClears) != 0 {
			mainFatalf("ClearWebsiteData async shutdown settlement: errs=%v remaining=%d", asyncErrs, len(aRunShut.webDataClears))
		}

		// If shutdown clears the queue before the posted closure drains,
		// cancelAllWebDataClears still settles done exactly once.
		aRunDrop := &app{running: true, shuttingDown: true}
		var dropErrs []error
		aRunDrop.ClearWebsiteData(func(err error) { dropErrs = append(dropErrs, err) })
		if len(dropErrs) != 0 || len(aRunDrop.queue) != 1 {
			mainFatalf("ClearWebsiteData while running+shuttingDown did not enqueue: errs=%v queued=%d", dropErrs, len(aRunDrop.queue))
		}
		aRunDrop.shutdown()
		if len(dropErrs) != 1 || !errors.Is(dropErrs[0], errWebHostClosed) || len(aRunDrop.webDataClears) != 0 {
			mainFatalf("ClearWebsiteData fallback after queue drop: errs=%v remaining=%d", dropErrs, len(aRunDrop.webDataClears))
		}

		// Once the loop is no longer running or is marked dead, settle synchronously so done is never lost.
		a3 := &app{shuttingDown: true}
		var errCalls []error
		a3.ClearWebsiteData(func(err error) { errCalls = append(errCalls, err) })
		if len(errCalls) != 1 || !errors.Is(errCalls[0], errWebHostClosed) || len(a3.queue) != 0 {
			mainFatalf("ClearWebsiteData while stopped+shuttingDown: calls=%v queued=%d", errCalls, len(a3.queue))
		}
		a3.shuttingDown = false
		a3.dead.Store(true)
		a3.ClearWebsiteData(func(err error) { errCalls = append(errCalls, err) })
		if len(errCalls) != 2 || !errors.Is(errCalls[1], errWebHostClosed) || len(a3.queue) != 0 {
			mainFatalf("ClearWebsiteData while dead: calls=%v queued=%d", errCalls, len(a3.queue))
		}

		// In-flight ClearWebsiteData settled by shutdown must not fire a second time when WebKit finishes late.
		aInFlight := &app{}
		var inFlightErrs []error
		reqInFlight := aInFlight.startWebDataClear(func(err error) { inFlightErrs = append(inFlightErrs, err) })
		aInFlight.shutdown()
		aInFlight.finishClearWebsiteData(reqInFlight)
		if len(inFlightErrs) != 1 || !errors.Is(inFlightErrs[0], errWebHostClosed) || len(aInFlight.webDataClears) != 0 {
			mainFatalf("in-flight ClearWebsiteData across shutdown: errs=%v remaining=%d", inFlightErrs, len(aInFlight.webDataClears))
		}

		a4 := &app{}
		var called, depthInside int
		reqLive := a4.startWebDataClear(func(err error) {
			if err != nil {
				t.Errorf("unexpected err: %v", err)
			}
			called++
			depthInside = a4.callbackDepth
		})
		a4.finishClearWebsiteData(reqLive)
		a4.cancelAllWebDataClears()
		if called != 1 || depthInside != 1 || a4.callbackDepth != 0 || len(a4.webDataClears) != 0 {
			mainFatalf("ClearWebsiteData callback tracking: called=%d depthInside=%d depthAfter=%d remaining=%d",
				called, depthInside, a4.callbackDepth, len(a4.webDataClears))
		}

		// 4. newBlock wraps WebKit completion callbacks with enterCallback/leaveCallback.
		h4 := &webHost{w: &window{app: a4, ready: true}}
		var blockDepth int
		b := h4.newBlock(func(_, _ objc.ID) {
			blockDepth = a4.callbackDepth
		})
		if !invokeForeignBlock(uintptr(b), 0, 0) {
			mainFail("invokeForeignBlock returned false for live newBlock")
		}
		if blockDepth != 1 || a4.callbackDepth != 0 || len(h4.blocks) != 0 {
			mainFatalf("newBlock callback tracking: depthInside=%d depthAfter=%d remainingBlocks=%d",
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
			mainFail("foreignBlockInvoke(0) != 0")
		}
		if invokeForeignBlock(0) || invokeForeignBlock(0, 1) {
			mainFail("invokeForeignBlock(0) returned true")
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
		var pin runtime.Pinner
		pin.Pin(&zeroInvoke)
		defer pin.Unpin()
		ptr := uintptr(unsafe.Pointer(&zeroInvoke))
		if foreignBlockInvoke(ptr) != 0 {
			mainFail("foreignBlockInvoke returned non-zero for nil invoke pointer")
		}
		if invokeForeignBlock(ptr) || invokeForeignBlock(ptr, 7) {
			mainFail("invokeForeignBlock called nil invoke pointer")
		}
		webDecision(objc.Block(ptr), true)
		webCallHandler(webRequestAlert, objc.Block(ptr), true, "", nil)
		webCallHandler(webRequestConfirm, objc.Block(ptr), true, "", nil)

		// Real Objective-C blocks with 0 and 1 arguments invoke through the shared helper.
		var voidCalls int
		b0 := objc.NewBlock(func(objc.Block) { voidCalls++ })
		defer b0.Release()
		if !invokeForeignBlock(uintptr(b0)) || voidCalls != 1 {
			mainFatalf("0-arg invokeForeignBlock failed: calls=%d", voidCalls)
		}

		var gotArgs []uintptr
		b1 := objc.NewBlock(func(_ objc.Block, arg uintptr) { gotArgs = append(gotArgs, arg) })
		defer b1.Release()
		if !invokeForeignBlock(uintptr(b1), 0x1234) {
			mainFail("1-arg invokeForeignBlock returned false")
		}
		webDecision(b1, true)
		webDecision(b1, false)
		if len(gotArgs) != 3 || gotArgs[0] != 0x1234 || gotArgs[1] != 1 || gotArgs[2] != 0 {
			mainFatalf("1-arg invocations = %v, want [0x1234 1 0]", gotArgs)
		}
	})
}

var (
	testResponderViewOnce  sync.Once
	testResponderViewClass objc.Class
	testResponderViewErr   error
)

func loadTestResponderViewClass() (objc.Class, error) {
	testResponderViewOnce.Do(func() {
		testResponderViewClass, testResponderViewErr = objc.RegisterClass(
			"AmbiTestWebResponderView",
			objc.GetClass("NSView"),
			nil,
			nil,
			[]objc.MethodDef{
				{Cmd: sel("acceptsFirstResponder"), Fn: func(objc.ID, objc.SEL) bool { return true }},
				{Cmd: sel("stopLoading"), Fn: func(objc.ID, objc.SEL) {}},
				{Cmd: sel("setNavigationDelegate:"), Fn: func(objc.ID, objc.SEL, objc.ID) {}},
				{Cmd: sel("setUIDelegate:"), Fn: func(objc.ID, objc.SEL, objc.ID) {}},
			},
		)
	})
	return testResponderViewClass, testResponderViewErr
}

func TestWebViewDestroyRestoresFirstResponderAfterHostDetached(t *testing.T) {
	if err := loadRuntime(); err != nil {
		t.Fatalf("loadRuntime: %v", err)
	}
	onAnyMain(t, func() {
		cls, err := loadTestResponderViewClass()
		if err != nil {
			mainFatalf("register test responder view: %v", err)
		}
		var nsWin, contentView, container, hostView, childView objc.ID
		withPool(func() {
			send(class("NSApplication"), "sharedApplication")
			rect := nsRect{Size: nsSize{W: 200, H: 120}}
			nsWin = send(send(class("NSWindow"), "alloc"), "initWithContentRect:styleMask:backing:defer:",
				rect, uint64(styleTitled), uint64(backingBuffered), true)
			send(nsWin, "setReleasedWhenClosed:", false)
			contentView = send(send(objc.ID(cls), "alloc"), "initWithFrame:", rect)
			send(nsWin, "setContentView:", contentView)

			container = send(send(class("NSView"), "alloc"), "initWithFrame:", rect)
			hostView = send(send(objc.ID(cls), "alloc"), "initWithFrame:", rect)
			childView = send(send(objc.ID(cls), "alloc"), "initWithFrame:", rect)
			send(hostView, "addSubview:", childView)
			send(container, "addSubview:", hostView)
			send(contentView, "addSubview:", container)
			send(nsWin, "makeFirstResponder:", childView)
		})
		defer withPool(func() {
			send(childView, "release")
			send(nsWin, "setContentView:", objc.ID(0))
			send(contentView, "release")
			send(nsWin, "close")
			send(nsWin, "release")
		})

		if got := send(nsWin, "firstResponder"); got != childView {
			mainFatalf("initial firstResponder = %#x, want childView %#x", got, childView)
		}

		a := &app{}
		w := &window{
			app:      a,
			nsWindow: nsWin,
			view:     contentView,
			ready:    true,
			webHosts: map[string]*webHost{},
		}
		h := &webHost{
			w:         w,
			container: container,
			view:      hostView,
			spec:      platform.HostSpec{ID: "web"},
		}
		w.webHosts["web"] = h
		w.observedWebFocus = h

		if err := w.HostCommand("web", platform.WebViewCommand{Kind: platform.WebViewCmdClose}); err != nil {
			mainFatalf("HostCommand(Close) = %v", err)
		}
		if got := send(nsWin, "firstResponder"); got != contentView {
			mainFatalf("firstResponder after Close = %#x, want window contentView %#x", got, contentView)
		}
		if w.observedWebFocus != nil {
			mainFatalf("observedWebFocus still points to destroyed host: %p", w.observedWebFocus)
		}
	})
}

var (
	testLayerSpyOnce     sync.Once
	testLayerSpyClass    objc.Class
	testLayerTxFlagCalls []bool
)

func loadTestLayerSpyClass() (objc.Class, error) {
	var err error
	testLayerSpyOnce.Do(func() {
		testLayerSpyClass, err = objc.RegisterClass(
			"AmbiTestWebTxLayerSpy",
			objc.GetClass("NSObject"),
			nil,
			nil,
			[]objc.MethodDef{
				{Cmd: sel("setPresentsWithTransaction:"), Fn: func(_ objc.ID, _ objc.SEL, on bool) {
					testLayerTxFlagCalls = append(testLayerTxFlagCalls, on)
				}},
			},
		)
	})
	return testLayerSpyClass, err
}

func TestWebViewCmdCloseResetsWebTransaction(t *testing.T) {
	if err := loadRuntime(); err != nil {
		t.Fatalf("loadRuntime: %v", err)
	}
	onAnyMain(t, func() {
		cls, err := loadTestLayerSpyClass()
		if err != nil {
			t.Errorf("register layer spy: %v", err)
			return
		}
		var layer objc.ID
		withPool(func() {
			layer = send(send(objc.ID(cls), "alloc"), "init")
		})
		defer withPool(func() { send(layer, "release") })
		testLayerTxFlagCalls = nil

		a := &app{}
		w := &window{
			app:            a,
			ready:          true,
			layer:          layer,
			webTransaction: true,
			webHosts:       map[string]*webHost{},
		}
		h1 := &webHost{w: w, spec: platform.HostSpec{ID: "w1"}}
		h2 := &webHost{w: w, spec: platform.HostSpec{ID: "w2"}}
		w.webHosts["w1"] = h1
		w.webHosts["w2"] = h2
		w.webOrder = []*webHost{h1, h2}

		if err := w.HostCommand("w1", platform.WebViewCommand{Kind: platform.WebViewCmdClose}); err != nil {
			t.Errorf("close w1: %v", err)
			return
		}
		if !w.webTransaction || len(testLayerTxFlagCalls) != 0 {
			t.Errorf("closing non-last host reset webTransaction prematurely: tx=%v calls=%v", w.webTransaction, testLayerTxFlagCalls)
			return
		}
		if err := w.HostCommand("w2", platform.WebViewCommand{Kind: platform.WebViewCmdClose}); err != nil {
			t.Errorf("close w2: %v", err)
			return
		}
		if w.webTransaction || len(testLayerTxFlagCalls) != 1 || testLayerTxFlagCalls[0] {
			t.Errorf("closing last host did not reset webTransaction: tx=%v calls=%v", w.webTransaction, testLayerTxFlagCalls)
			return
		}
	})
}
