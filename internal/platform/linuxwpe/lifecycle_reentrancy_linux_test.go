//go:build linux && !android && (amd64 || arm64)

package linuxwpe

import (
	"errors"
	"runtime"
	"slices"
	"testing"
	"time"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/linuxsong/ambi/internal/platform"
	"golang.org/x/sys/unix"
)

func testAcquireSharedLease(t *testing.T, ctx uintptr) *nativeDispatchLease {
	t.Helper()
	t.Cleanup(func() {
		sharedLeaseMu.Lock()
		delete(sharedLeases, ctx)
		sharedLeaseMu.Unlock()
	})
	return sharedDispatchLease(ctx)
}

func TestDestroyTeardownOrderAndDetachAndDestroy(t *testing.T) {
	const (
		wvObj   uintptr = 0x1001
		viewObj uintptr = 0x1002
		tlObj   uintptr = 0x1003
		ucmObj  uintptr = 0x1004
		imObj   uintptr = 0x1005
		dlgObj  uintptr = 0x1006
	)

	var trace []string
	var unrefs []uintptr
	var setIMArgs []uintptr
	var cbCalledDuringCancel int
	var hostPresentInWH []bool

	var wh *WindowHosts
	var h *webViewHost

	rt := &Runtime{
		gSignalDisconnect: func(obj, sigID uintptr) {
			trace = append(trace, "disconnect")
			hostPresentInWH = append(hostPresentInWH, wh.HasHost("wv"), wh.hosts["wv"] != nil)
		},
		webkitScriptDialogClose: func(uintptr) {
			trace = append(trace, "dialogClose")
			// Inbound routes must already be severed when cancelRequests runs.
			h.reply(1, true, "", nil)
			_ = h.onLoadFailed(0, 0, 0)
			h.onLoadChanged(webkitLoadStarted)
			if _, ok := callbacks.cursorHandlers[viewObj]; ok {
				t.Error("cursorHandlers still registered during cancelRequests")
			}
			if _, ok := callbacks.cursorLeases[viewObj]; ok {
				t.Error("cursorLeases still registered during cancelRequests")
			}
			imMu.Lock()
			_, imLive := imByObj[imObj]
			imMu.Unlock()
			if imLive {
				t.Error("imByObj still registered during cancelRequests")
			}
		},
		webkitScriptDialogUnref:               func(uintptr) { trace = append(trace, "dialogUnref") },
		webkitUserContentManagerUnregisterMsg: func(uintptr, string, uintptr) { trace = append(trace, "unregisterMsg") },
		webkitUserContentManagerRemoveScripts: func(uintptr) { trace = append(trace, "removeScripts") },
		webkitWebViewStopLoading:              func(uintptr) { trace = append(trace, "StopLoading") },
		webkitWebViewSetIMContext: func(_ uintptr, im uintptr) {
			trace = append(trace, "SetIMContext")
			setIMArgs = append(setIMArgs, im)
		},
		wpeViewFocusOut:    func(uintptr) { trace = append(trace, "FocusOut") },
		wpeViewSetVisible:  func(uintptr, int32) { trace = append(trace, "SetVisible") },
		wpeViewUnmap:       func(uintptr) { trace = append(trace, "Unmap") },
		wpeViewSetToplevel: func(uintptr, uintptr) { trace = append(trace, "SetToplevel") },
		gObjectUnref: func(obj uintptr) {
			trace = append(trace, "unref")
			unrefs = append(unrefs, obj)
		},
	}

	mgr := NewManager(nil)
	mgr.available = true
	mgr.rt = rt
	mgr.activeViews = 1
	wh = mgr.NewWindowHosts(WindowCallbacks{Live: func() bool { return true }})
	im := &imContext{rt: rt, obj: imObj}
	h = &webViewHost{
		wh:         wh,
		mgr:        mgr,
		rt:         rt,
		spec:       platform.HostSpec{ID: "wv", Kind: platform.HostWebView},
		wv:         wvObj,
		wpeView:    viewObj,
		toplevel:   tlObj,
		ucm:        ucmObj,
		worldCName: cStringBytes(wpeFocusWorld),
		focused:    true,
		im:         im,
		sigIDs:     []signalBinding{{obj: wvObj, sigID: 99}},
	}
	im.host = h
	imMu.Lock()
	imByObj[imObj] = im
	imMu.Unlock()
	callbacks.mu.Lock()
	callbacks.cursorHandlers[viewObj] = func(string) {}
	callbacks.cursorLeases[viewObj] = h.lease()
	callbacks.mu.Unlock()
	// Capture local view in cbClean just like connectSignals.
	view := h.wpeView
	h.cbClean = append(h.cbClean, func() {
		trace = append(trace, "cbClean")
		callbacks.mu.Lock()
		delete(callbacks.cursorHandlers, view)
		delete(callbacks.cursorLeases, view)
		callbacks.mu.Unlock()
	})
	h.pendingEvals = map[uintptr]uint64{777: 1}
	callbacks.mu.Lock()
	callbacks.evalAsyncHandlers[777] = func(uintptr, uintptr) { cbCalledDuringCancel++ }
	callbacks.mu.Unlock()
	h.addRequest(webRequestAlert, dlgObj)
	wh.hosts = map[string]*webViewHost{"wv": h}

	if err := wh.HostCommand("wv", platform.WebViewCommand{Kind: platform.WebViewCmdClose}); err != nil {
		t.Fatal(err)
	}
	// Idempotent second destroy and releaseNativeResources.
	h.destroy()
	h.releaseNativeResources()

	wantTrace := []string{
		"disconnect", "cbClean", "dialogClose", "dialogUnref",
		"unregisterMsg", "unregisterMsg", "removeScripts",
		"StopLoading", "SetIMContext", "unref",
		"FocusOut", "SetVisible", "Unmap", "SetToplevel",
		"unref", "unref", "unref",
	}
	if !slices.Equal(trace, wantTrace) {
		t.Fatalf("destroy trace =\n%v\nwant\n%v", trace, wantTrace)
	}
	if !slices.Equal(setIMArgs, []uintptr{0}) {
		t.Fatalf("SetIMContext args = %v, want [0]", setIMArgs)
	}
	if !slices.Equal(unrefs, []uintptr{imObj, wvObj, tlObj, ucmObj}) {
		t.Fatalf("unrefs = %v, want [%#x %#x %#x %#x]", unrefs, imObj, wvObj, tlObj, ucmObj)
	}
	if cbCalledDuringCancel != 0 || mgr.activeViews != 0 {
		t.Fatalf("cbCalledDuringCancel=%d activeViews=%d", cbCalledDuringCancel, mgr.activeViews)
	}
	if !slices.Equal(hostPresentInWH, []bool{false, false}) {
		t.Fatalf("host still in WindowHosts during destroy: %v", hostPresentInWH)
	}

	// Verify SyncHosts removal and WindowHosts.Close also detach before destroy.
	for _, mode := range []string{"sync_remove", "sync_replace", "wh_close"} {
		t.Run(mode, func(t *testing.T) {
			var sawPresent bool
			var wh2 *WindowHosts
			rt2 := &Runtime{
				gSignalDisconnect: func(uintptr, uintptr) {
					sawPresent = wh2.hosts["wv2"] != nil
				},
				gObjectUnref: func(uintptr) {},
			}
			mgr2 := NewManager(nil)
			mgr2.available = true
			mgr2.rt = rt2
			mgr2.probed = true
			mgr2.initErr = platform.ErrUnsupported
			wh2 = mgr2.NewWindowHosts(WindowCallbacks{Live: func() bool { return true }})
			wh2.hosts = map[string]*webViewHost{
				"wv2": {
					wh:     wh2,
					mgr:    mgr2,
					rt:     rt2,
					spec:   platform.HostSpec{ID: "wv2", Kind: platform.HostWebView},
					wv:     0x2001,
					sigIDs: []signalBinding{{obj: 0x2001, sigID: 1}},
				},
			}
			switch mode {
			case "sync_remove":
				wh2.SyncHosts(nil)
			case "sync_replace":
				wh2.SyncHosts([]platform.HostSpec{{
					ID:     "wv2",
					Kind:   platform.HostWebView,
					Config: platform.WebViewConfig{Ephemeral: true},
				}})
			case "wh_close":
				wh2.Close()
			}
			if sawPresent {
				t.Fatalf("%s: host was still in wh.hosts during destroy", mode)
			}
		})
	}
}

func TestSharedGMainContextDualManagerFIFOAndDrainReentrancy(t *testing.T) {
	const sharedCtx uintptr = 0x77001
	lease := testAcquireSharedLease(t, sharedCtx)

	// NewTestManager must remain isolated on ownLease rather than aliasing sharedLeases[1].
	tm := NewTestManager(nil, &fakeGLibOps{timeoutMs: -1})
	if tm.lease() == sharedDispatchLease(1) || tm.bridge.leaseOrOwn() != tm.lease() {
		t.Fatal("NewTestManager leaked onto sharedLeases[1]")
	}
	t.Cleanup(func() {
		sharedLeaseMu.Lock()
		delete(sharedLeases, 1)
		sharedLeaseMu.Unlock()
	})

	var events []string
	var dispatchReturned, releaseReturned bool
	var h3 *webViewHost

	assertDeferredState := func(tag string, b *GLibPpollBridge) {
		t.Helper()
		if lease.depth != 0 || !lease.draining || b.acquired || lease.dispatchOwner != nil {
			t.Fatalf("%s observed bad lease state: depth=%d draining=%v acquired=%v owner=%v",
				tag, lease.depth, lease.draining, b.acquired, lease.dispatchOwner)
		}
	}

	var b1, b2 *GLibPpollBridge
	var m1, m2 *Manager
	var h1, h2 *webViewHost
	var ops1, ops2 *fakeGLibOps

	ops1 = &fakeGLibOps{
		timeoutMs:  -1,
		checkReady: true,
		onDispatch: func() {
			events = append(events, "dispatch_start")
			m2.Close()
			h1.destroy()
			if slices.ContainsFunc(events, func(s string) bool { return len(s) >= 5 && s[:5] == "unref" }) {
				t.Fatalf("unref ran synchronously inside g_main_context_dispatch: %v", events)
			}
			events = append(events, "dispatch_end")
			dispatchReturned = true
		},
	}
	ops2 = &fakeGLibOps{timeoutMs: -1}
	b1 = newGLibPpollBridgeWithLease(ops1, sharedCtx, lease)
	b2 = newGLibPpollBridgeWithLease(ops2, sharedCtx, lease)
	b1.poll = func([]unix.PollFd, *unix.Timespec) (int, error) { return 0, nil }
	b2.poll = func([]unix.PollFd, *unix.Timespec) (int, error) { return 0, nil }

	rt := &Runtime{
		gObjectUnref: func(obj uintptr) {
			if !dispatchReturned || !releaseReturned {
				t.Fatalf("unref(%#x) ran before dispatch/release returned (dispatch=%v release=%v)", obj, dispatchReturned, releaseReturned)
			}
			assertDeferredState("gObjectUnref", b1)
			switch obj {
			case 0x11:
				events = append(events, "unref_h1")
				// Trigger reentrant destroy during drainPending().
				h3.destroy()
			case 0x22:
				events = append(events, "unref_h2")
			case 0x33:
				events = append(events, "unref_h3")
			case 0x200:
				events = append(events, "unref_m2_display")
			}
		},
	}

	m1 = NewManager(nil)
	m1.bindLease(sharedCtx)
	m1.rt, m1.bridge, m1.available, m1.probed = rt, b1, true, true
	m2 = NewManager(nil)
	m2.bindLease(sharedCtx)
	m2.rt, m2.bridge, m2.display, m2.available, m2.probed = rt, b2, 0x200, true, true
	m2.pendingClears = map[uintptr]pendingClearOp{
		1: {done: func(error) {
			assertDeferredState("canceledClear", b1)
			events = append(events, "m2_canceled_clear")
		}},
	}

	if m1.lease() != m2.lease() || m1.bridge.lease != m2.bridge.lease {
		t.Fatal("managers/bridges sharing GMainContext did not share one lease")
	}

	wh1 := m1.NewWindowHosts(WindowCallbacks{})
	wh2 := m2.NewWindowHosts(WindowCallbacks{})
	h1 = &webViewHost{wh: wh1, mgr: m1, rt: rt, wv: 0x11}
	h2 = &webViewHost{wh: wh2, mgr: m2, rt: rt, wv: 0x22}
	h3 = &webViewHost{wh: wh1, mgr: m1, rt: rt, wv: 0x33}
	wh1.hosts = map[string]*webViewHost{"h1": h1, "h3": h3}
	wh2.hosts = map[string]*webViewHost{"h2": h2}

	if _, err := b1.PrepareAndPoll(nil, -1); err != nil {
		t.Fatal(err)
	}
	releaseHook := &hookReleaseOps{
		fakeGLibOps: ops1,
		onRelease: func() {
			if slices.ContainsFunc(events, func(s string) bool { return len(s) >= 5 && s[:5] == "unref" }) {
				t.Fatalf("unref ran before ops.Release returned: %v", events)
			}
			releaseReturned = true
		},
	}
	b1.ops = releaseHook
	b1.CheckAndDispatch()

	want := []string{
		"dispatch_start", "dispatch_end",
		"unref_h2", "unref_m2_display", "m2_canceled_clear",
		"unref_h1", "unref_h3",
	}
	if !slices.Equal(events, want) {
		t.Fatalf("FIFO events =\n%v\nwant\n%v", events, want)
	}
	if ops2.acquireCalls != 1 || ops2.releaseCalls != 1 {
		t.Fatalf("m2 snapBridge.Iterate not pumped once: acq=%d rel=%d", ops2.acquireCalls, ops2.releaseCalls)
	}
}

type hookReleaseOps struct {
	*fakeGLibOps
	onRelease func()
}

func (h *hookReleaseOps) Release(ctx uintptr) {
	h.fakeGLibOps.Release(ctx)
	if h.onRelease != nil {
		h.onRelease()
	}
}

func TestPrepareAndPollCloseBalancesOwnership(t *testing.T) {
	t.Run("with_runtime", func(t *testing.T) {
		const ctx uintptr = 0x77002
		lease := testAcquireSharedLease(t, ctx)
		var seq []string
		ops := &fakeGLibOps{timeoutMs: -1}
		b := newGLibPpollBridgeWithLease(ops, ctx, lease)
		b.poll = func([]unix.PollFd, *unix.Timespec) (int, error) { return 0, nil }
		wrappedOps := &hookReleaseOps{
			fakeGLibOps: ops,
			onRelease: func() {
				seq = append(seq, "release")
			},
		}
		b.ops = wrappedOps
		var mgr *Manager
		rt := &Runtime{
			gObjectUnref: func(obj uintptr) {
				if b.acquired || lease.dispatchOwner != nil {
					t.Fatalf("unref(%#x) ran with acquired=%v owner=%v", obj, b.acquired, lease.dispatchOwner)
				}
				if obj == 0x301 {
					seq = append(seq, "unref_host")
					return
				}
				seq = append(seq, "unref_mgr")
			},
		}
		mgr = NewManager(nil)
		mgr.bindLease(ctx)
		mgr.rt, mgr.bridge, mgr.display, mgr.available, mgr.probed = rt, b, 0x300, true, true
		wh := mgr.NewWindowHosts(WindowCallbacks{Live: func() bool { return true }})
		wh.hosts = map[string]*webViewHost{
			"wv": {wh: wh, mgr: mgr, rt: rt, wv: 0x301},
		}
		mgr.pendingClears = map[uintptr]pendingClearOp{
			1: {done: func(error) { seq = append(seq, "clearDone") }},
		}

		if _, err := mgr.PrepareAndPoll(nil, -1); err != nil {
			t.Fatal(err)
		}
		if ops.acquireCalls != 1 || ops.releaseCalls != 0 {
			t.Fatalf("before Close: acq=%d rel=%d", ops.acquireCalls, ops.releaseCalls)
		}
		mgr.Close()
		mgr.CheckAndDispatch()
		if _, err := mgr.PrepareAndPoll(nil, -1); !errors.Is(err, platform.ErrUnsupported) {
			t.Fatalf("closed Manager.PrepareAndPoll err = %v, want ErrUnsupported", err)
		}
		if ops.acquireCalls != ops.releaseCalls || ops.releaseCalls != 2 {
			t.Fatalf("after Close: acq=%d rel=%d, want 2/2 (Release + Iterate)", ops.acquireCalls, ops.releaseCalls)
		}
		if !slices.Equal(seq, []string{"release", "unref_host", "unref_mgr", "release", "clearDone"}) {
			t.Fatalf("Close seq = %v, want [release unref_host unref_mgr release clearDone]", seq)
		}
	})

	t.Run("test_manager_nil_runtime", func(t *testing.T) {
		ops := &fakeGLibOps{timeoutMs: -1}
		mgr := NewTestManager(nil, ops)
		mgr.bridge.poll = func([]unix.PollFd, *unix.Timespec) (int, error) { return 0, nil }
		if _, err := mgr.PrepareAndPoll(nil, -1); err != nil {
			t.Fatal(err)
		}
		mgr.Close()
		if ops.acquireCalls != 1 || ops.releaseCalls != 1 {
			t.Fatalf("nil-rt PrepareAndPoll->Close: acq=%d rel=%d, want 1/1", ops.acquireCalls, ops.releaseCalls)
		}
	})
}

func TestPollBridgeCrossBridgeAndReleaseReentrancyShortCircuit(t *testing.T) {
	const ctx uintptr = 0x77003
	lease := testAcquireSharedLease(t, ctx)

	var b1, b2 *GLibPpollBridge
	var m1 *Manager
	var ops1, ops2 *fakeGLibOps

	reenterChecks := func(phase string) {
		t.Helper()
		if lease.dispatchOwner != b1 {
			t.Fatalf("%s: dispatchOwner = %v, want b1", phase, lease.dispatchOwner)
		}
		if _, err := b1.PrepareAndPoll(nil, -1); !errors.Is(err, platform.ErrUnsupported) {
			t.Fatalf("%s: b1.PrepareAndPoll err = %v, want ErrUnsupported", phase, err)
		}
		if _, err := b2.PrepareAndPoll(nil, -1); !errors.Is(err, platform.ErrUnsupported) {
			t.Fatalf("%s: b2.PrepareAndPoll err = %v, want ErrUnsupported", phase, err)
		}
		if _, err := b2.Iterate(nil, -1); !errors.Is(err, platform.ErrUnsupported) {
			t.Fatalf("%s: b2.Iterate err = %v, want ErrUnsupported", phase, err)
		}
		b1.CheckAndDispatch()
		b2.CheckAndDispatch()
		b1.Release()
		b2.Release()
		m1.ReleasePoll()
	}

	ops1 = &fakeGLibOps{
		timeoutMs:  -1,
		checkReady: true,
		onDispatch: func() {
			reenterChecks("dispatch")
		},
	}
	ops2 = &fakeGLibOps{timeoutMs: -1, checkReady: true, readyBefore: true, fds: makeFakeFDs(1, 77)}
	wrappedOps1 := &hookReleaseOps{
		fakeGLibOps: ops1,
		onRelease: func() {
			if b1.acquired {
				t.Fatal("b1.acquired was still true inside ops.Release")
			}
			reenterChecks("ops.Release")
		},
	}

	b1 = newGLibPpollBridgeWithLease(wrappedOps1, ctx, lease)
	b2 = newGLibPpollBridgeWithLease(ops2, ctx, lease)
	b1.poll = func([]unix.PollFd, *unix.Timespec) (int, error) { return 0, nil }
	b2.poll = func([]unix.PollFd, *unix.Timespec) (int, error) { return 0, nil }
	m1 = NewManager(nil)
	m1.bindLease(ctx)
	m1.bridge = b1

	if _, err := b1.PrepareAndPoll(nil, -1); err != nil {
		t.Fatal(err)
	}
	if _, err := b2.PrepareAndPoll(nil, -1); err != nil {
		t.Fatal(err)
	}
	b1.CheckAndDispatch()
	if lease.dispatchOwner != nil {
		t.Fatalf("dispatchOwner leaked after CheckAndDispatch: %v", lease.dispatchOwner)
	}
	if ops1.dispatched != 1 || ops1.releaseCalls != 1 || ops2.dispatched != 0 || ops2.releaseCalls != 0 {
		t.Fatalf("reentrant calls leaked: ops1=(d=%d r=%d) ops2=(d=%d r=%d)",
			ops1.dispatched, ops1.releaseCalls, ops2.dispatched, ops2.releaseCalls)
	}
	// b2's prepared state must remain intact after reentrant b2.Iterate() conflict.
	if !b2.acquired || len(b2.lastGSlice) != 1 || !b2.readyBeforePoll {
		t.Fatalf("b2 prepared state clobbered: acquired=%v gslice=%d readyBefore=%v",
			b2.acquired, len(b2.lastGSlice), b2.readyBeforePoll)
	}
	b2.CheckAndDispatch()
	if ops2.dispatched != 1 || ops2.releaseCalls != 1 || ops2.acquireCalls != 1 {
		t.Fatalf("b2 follow-up CheckAndDispatch mismatch: disp=%d acq=%d rel=%d",
			ops2.dispatched, ops2.acquireCalls, ops2.releaseCalls)
	}

	// Non-dispatch ReleasePoll releases b2 cleanly and second Release is no-op.
	if _, err := b2.PrepareAndPoll(nil, -1); err != nil {
		t.Fatal(err)
	}
	m2 := NewManager(nil)
	m2.bindLease(ctx)
	m2.bridge = b2
	m2.ReleasePoll()
	b2.Release()
	if ops2.acquireCalls != 2 || ops2.releaseCalls != 2 {
		t.Fatalf("b2 ReleasePoll mismatch: acq=%d rel=%d", ops2.acquireCalls, ops2.releaseCalls)
	}

	// Zero-value literal GLibPpollBridge falls back to ownLease via leaseOrOwn().
	lit := &GLibPpollBridge{ops: ops2, ctx: 0}
	lit.poll = func([]unix.PollFd, *unix.Timespec) (int, error) { return 0, nil }
	if _, err := lit.Iterate(nil, -1); err != nil {
		t.Fatal(err)
	}
}

func TestManagerPrepareAndPollCheckAndDispatchZeroAllocs(t *testing.T) {
	ops := &fakeGLibOps{timeoutMs: 25, checkReady: false, fds: makeFakeFDs(3, 10)}
	mgr := NewTestManager(nil, ops)
	mgr.bridge.poll = func([]unix.PollFd, *unix.Timespec) (int, error) { return 0, nil }
	base := []unix.PollFd{{Fd: 3, Events: unix.POLLIN}}

	// Warm up before counting allocations.
	_, _ = mgr.PrepareAndPoll(base, 10*time.Millisecond)
	mgr.CheckAndDispatch()

	allocs := testing.AllocsPerRun(50, func() {
		_, _ = mgr.PrepareAndPoll(base, 10*time.Millisecond)
		mgr.CheckAndDispatch()
	})
	if allocs != 0 {
		t.Fatalf("Manager PrepareAndPoll+CheckAndDispatch allocs = %v, want 0", allocs)
	}
	if ops.acquireCalls != ops.releaseCalls {
		t.Fatalf("unbalanced Acquire/Release: %d != %d", ops.acquireCalls, ops.releaseCalls)
	}
}

func TestEnsureInitAndCreateHostRollbackOnReentrantClose(t *testing.T) {
	// 1. Manager.initLocked rollbacks at every C construction step.
	for _, stage := range []string{"disp", "connect_fail", "connect_ok", "webctx", "clip_signal"} {
		t.Run("init_"+stage, func(t *testing.T) {
			const ctx uintptr = 0x77100
			testAcquireSharedLease(t, ctx)
			var m *Manager
			var unrefs []uintptr
			var disconnected uintptr
			rt := &Runtime{
				wpeDisplayHeadlessNew: func() uintptr {
					if stage == "disp" {
						m.Close()
					}
					return 0x10
				},
				wpeDisplayConnect: func(_ uintptr, gerr **GError) int32 {
					if stage == "connect_fail" {
						*gerr = &GError{Code: 1}
						return 0
					}
					if stage == "connect_ok" {
						*gerr = &GError{Code: 2}
						m.Close()
					}
					return 1
				},
				gErrorFree: func(uintptr) {},
				webkitWebContextNew: func() uintptr {
					if stage == "webctx" {
						m.Close()
					}
					return 0x20
				},
				wpeDisplayGetClipboard: func(uintptr) uintptr { return 0x30 },
				gSignalConnectData: func(uintptr, string, uintptr, uintptr, uintptr, uint32) uintptr {
					if stage == "clip_signal" {
						m.Close()
					}
					return 99
				},
				gSignalDisconnect: func(_ uintptr, id uintptr) { disconnected = id },
				gObjectUnref:      func(o uintptr) { unrefs = append(unrefs, o) },
			}
			m = NewManager(nil)
			m.bindLease(ctx)
			mLease := m.lease()
			runInit := func() error {
				mLease.enter()
				defer mLease.leave()
				return m.initLocked(rt, ctx)
			}
			err := runInit()
			if err == nil || m.available {
				t.Fatalf("%s: initLocked err=%v available=%v", stage, err, m.available)
			}
			if stage == "clip_signal" && disconnected != 99 {
				t.Fatalf("clip_signal did not disconnect sigID 99: got %d", disconnected)
			}
			wantUnrefs := map[string][]uintptr{
				"disp":         {0x10},
				"connect_fail": {0x10},
				"connect_ok":   {0x10},
				"webctx":       {0x20, 0x10},
				"clip_signal":  {0x20, 0x10},
			}[stage]
			if !slices.Equal(unrefs, wantUnrefs) {
				t.Fatalf("%s: unrefs=%v, want %v", stage, unrefs, wantUnrefs)
			}
		})
	}

	// 2. persistentSession & ClearWebsiteData reentrant close.
	t.Run("clear_website_data_reentrant_close", func(t *testing.T) {
		var unrefs []uintptr
		var doneErrs []error
		var m *Manager
		rt := &Runtime{
			webkitNetworkSessionNew: func(string, string) uintptr {
				m.Close()
				return 0x501
			},
			webkitNetworkSessionGetDataManager: func(uintptr) uintptr { return 0x502 },
			webkitWebsiteDataManagerClear:      func(uintptr, uint32, int64, uintptr, uintptr, uintptr) {},
			gObjectUnref:                       func(o uintptr) { unrefs = append(unrefs, o) },
		}
		m = NewManager(nil)
		m.probed, m.available, m.rt = true, true, rt
		m.identity = &platform.AppIdentity{ID: "com.example.reenter"}
		m.ClearWebsiteData(func(err error) { doneErrs = append(doneErrs, err) })
		if !slices.Equal(unrefs, []uintptr{0x501}) || len(doneErrs) != 1 || !errors.Is(doneErrs[0], platform.ErrUnsupported) {
			t.Fatalf("session rollback mismatch: unrefs=%v errs=%v", unrefs, doneErrs)
		}

		// Close during getDataManager / gCancellableNew / clearFinish.
		unrefs = nil
		doneErrs = nil
		m2 := NewManager(nil)
		m2.probed, m2.available, m2.session = true, true, 0x600
		m2.rt = &Runtime{
			webkitNetworkSessionGetDataManager: func(uintptr) uintptr { return 0x601 },
			gCancellableNew: func() uintptr {
				m2.Close()
				return 0x602
			},
			webkitWebsiteDataManagerClear: func(uintptr, uint32, int64, uintptr, uintptr, uintptr) {
				t.Fatal("Clear called after Close")
			},
			gObjectUnref: func(o uintptr) { unrefs = append(unrefs, o) },
		}
		m2.ClearWebsiteData(func(err error) { doneErrs = append(doneErrs, err) })
		if !slices.Contains(unrefs, 0x602) || len(doneErrs) != 1 {
			t.Fatalf("cancel rollback mismatch: unrefs=%v errs=%v", unrefs, doneErrs)
		}
	})

	// 3. createHost rollback across pre-publish and post-publish stages.
	preStages := []string{"ephemeral", "ucm", "msg_ambi", "msg_focus", "script", "focus_script", "wv", "settings", "wpeview", "toplevel"}
	for _, stage := range preStages {
		t.Run("create_pre_"+stage, func(t *testing.T) {
			var wh *WindowHosts
			var unrefs []uintptr
			var scriptUnrefs int
			var unreg int
			rt := &Runtime{
				webkitNetworkSessionNewEphemeral: func() uintptr {
					if stage == "ephemeral" {
						wh.Close()
					}
					return 0x101
				},
				webkitUserContentManagerNew: func() uintptr {
					if stage == "ucm" {
						wh.Close()
					}
					return 0x102
				},
				webkitUserContentManagerRegisterMsg: func(_ uintptr, name string, _ uintptr) int32 {
					if stage == "msg_ambi" && name == "ambi" {
						wh.Close()
					}
					if stage == "msg_focus" && name == "ambiFocus" {
						wh.Close()
					}
					return 1
				},
				webkitUserContentManagerUnregisterMsg: func(uintptr, string, uintptr) { unreg++ },
				webkitUserScriptNew: func(string, uint32, uint32, uintptr, uintptr) uintptr {
					if stage == "script" {
						wh.Close()
					}
					return 0x103
				},
				webkitUserScriptNewForWorld: func(string, uint32, uint32, string, uintptr, uintptr) uintptr {
					if stage == "focus_script" {
						wh.Close()
					}
					return 0x104
				},
				webkitUserContentManagerAddScript: func(uintptr, uintptr) {},
				webkitUserScriptUnref:             func(uintptr) { scriptUnrefs++ },
				webkitWebViewGetType:              func() uintptr { return 0x200 },
				gValueInit:                        func(*GValue, uintptr) uintptr { return 0 },
				gValueSetObject:                   func(*GValue, uintptr) {},
				gValueUnset:                       func(*GValue) {},
				gObjectNewWithProps: func(uintptr, uint32, **byte, *GValue) uintptr {
					if stage == "wv" {
						wh.Close()
					}
					return 0x105
				},
				webkitWebViewGetSettings: func(uintptr) uintptr {
					if stage == "settings" {
						wh.Close()
					}
					return 0x106
				},
				webkitSettingsSetJSCanOpenWindows: func(uintptr, int32) {},
				webkitSettingsSetEnableDevExtras:  func(uintptr, int32) {},
				webkitWebViewGetWPEView: func(uintptr) uintptr {
					if stage == "wpeview" {
						wh.Close()
					}
					return 0x107
				},
				wpeDisplayCreateToplevel: func(uintptr, uint32) uintptr {
					if stage == "toplevel" {
						wh.Close()
					}
					return 0x108
				},
				gObjectUnref: func(o uintptr) { unrefs = append(unrefs, o) },
			}
			mgr := NewManager(nil)
			mgr.probed, mgr.available, mgr.rt, mgr.display, mgr.webCtx = true, true, rt, 0x90, 0x91
			wh = mgr.NewWindowHosts(WindowCallbacks{Live: func() bool { return true }})
			spec := platform.HostSpec{ID: "h", Kind: platform.HostWebView, Config: platform.WebViewConfig{Ephemeral: true}}
			if h, err := wh.createHost(spec, 1); h != nil || err == nil {
				t.Fatalf("%s: expected rollback error, got (%v, %v)", stage, h, err)
			}
			wantUnrefs := map[string][]uintptr{
				"ephemeral":    {0x101},
				"ucm":          {0x102, 0x101},
				"msg_ambi":     {0x102, 0x101},
				"msg_focus":    {0x102, 0x101},
				"script":       {0x102, 0x101},
				"focus_script": {0x102, 0x101},
				"wv":           {0x105, 0x102, 0x101},
				"settings":     {0x105, 0x102, 0x101},
				"wpeview":      {0x105, 0x102, 0x101},
				"toplevel":     {0x108, 0x105, 0x102, 0x101},
			}[stage]
			if len(wh.hosts) != 0 || mgr.activeViews != 0 || !slices.Equal(unrefs, wantUnrefs) {
				t.Fatalf("%s: hosts=%v active=%d unrefs=%v want=%v scriptUnrefs=%d unreg=%d",
					stage, wh.hosts, mgr.activeViews, unrefs, wantUnrefs, scriptUnrefs, unreg)
			}
			if stage == "script" && scriptUnrefs != 1 {
				t.Fatalf("script rollback did not unref user script: %d", scriptUnrefs)
			}
			if stage == "focus_script" && scriptUnrefs != 2 {
				t.Fatalf("focus_script rollback did not unref both user scripts: %d", scriptUnrefs)
			}
			if (stage == "msg_ambi" || stage == "msg_focus") && unreg != 2 {
				t.Fatalf("%s rollback unreg=%d, want 2", stage, unreg)
			}
		})
	}

	// Post-publish: reentrant destroy during newIMContext, connectSignals, SetToplevel, Map, SetVisible.
	postStages := []string{"im", "signal", "set_toplevel", "map", "set_visible"}
	for _, stage := range postStages {
		t.Run("create_post_"+stage, func(t *testing.T) {
			var wh *WindowHosts
			var disconnected uintptr
			var unrefs []uintptr
			ptrSize := unsafe.Sizeof(uintptr(0))
			rt := &Runtime{
				webkitNetworkSessionNewEphemeral:      func() uintptr { return 0x201 },
				webkitUserContentManagerNew:           func() uintptr { return 0x202 },
				webkitUserContentManagerRegisterMsg:   func(uintptr, string, uintptr) int32 { return 1 },
				webkitUserContentManagerUnregisterMsg: func(uintptr, string, uintptr) {},
				webkitUserScriptNew:                   func(string, uint32, uint32, uintptr, uintptr) uintptr { return 0x203 },
				webkitUserScriptNewForWorld:           func(string, uint32, uint32, string, uintptr, uintptr) uintptr { return 0x204 },
				webkitUserContentManagerAddScript:     func(uintptr, uintptr) {},
				webkitUserScriptUnref:                 func(uintptr) {},
				webkitWebViewGetType:                  func() uintptr { return 0x300 },
				gValueInit:                            func(*GValue, uintptr) uintptr { return 0 },
				gValueSetObject:                       func(*GValue, uintptr) {},
				gValueUnset:                           func(*GValue) {},
				gObjectNewWithProps: func(gt uintptr, _ uint32, _ **byte, _ *GValue) uintptr {
					if gt == 0x400 {
						if stage == "im" {
							wh.detachAndDestroy("h")
						}
						return 0x209
					}
					return 0x205
				},
				webkitWebViewGetSettings:          func(uintptr) uintptr { return 0x206 },
				webkitSettingsSetJSCanOpenWindows: func(uintptr, int32) {},
				webkitSettingsSetEnableDevExtras:  func(uintptr, int32) {},
				webkitWebViewGetWPEView:           func(uintptr) uintptr { return 0x207 },
				wpeDisplayCreateToplevel:          func(uintptr, uint32) uintptr { return 0x208 },
				webkitIMContextGetType:            func() uintptr { return 0x399 },
				gTypeParent:                       func(uintptr) uintptr { return gTypeObject },
				gTypeQuery: func(gt uintptr, q *GTypeQuery) {
					if gt == gTypeObject {
						*q = GTypeQuery{Type: gTypeObject, ClassSize: uint32(2 * ptrSize)}
					} else {
						*q = GTypeQuery{Type: 0x399, ClassSize: uint32(15 * ptrSize), InstanceSize: 32}
					}
				},
				gTypeRegisterSimple:       func(uintptr, string, uint32, uintptr, uint32, uintptr, uint32) uintptr { return 0x400 },
				webkitWebViewSetIMContext: func(uintptr, uintptr) {},
				gSignalConnectData: func(uintptr, string, uintptr, uintptr, uintptr, uint32) uintptr {
					if stage == "signal" {
						wh.detachAndDestroy("h")
					}
					return 55
				},
				gSignalDisconnect: func(_ uintptr, id uintptr) { disconnected = id },
				wpeViewSetToplevel: func(uintptr, uintptr) {
					if stage == "set_toplevel" {
						wh.detachAndDestroy("h")
					}
				},
				wpeViewMap: func(uintptr) {
					if stage == "map" {
						wh.detachAndDestroy("h")
					}
				},
				wpeViewSetVisible: func(uintptr, int32) {
					if stage == "set_visible" {
						wh.detachAndDestroy("h")
					}
				},
				gObjectUnref: func(o uintptr) { unrefs = append(unrefs, o) },
			}
			mgr := NewManager(nil)
			mgr.probed, mgr.available, mgr.rt, mgr.display, mgr.webCtx = true, true, rt, 0x90, 0x91
			wh = mgr.NewWindowHosts(WindowCallbacks{Live: func() bool { return true }})
			spec := platform.HostSpec{ID: "h", Kind: platform.HostWebView, Config: platform.WebViewConfig{Ephemeral: true}}
			wh.SyncHosts([]platform.HostSpec{spec})
			if stage == "signal" && disconnected != 55 {
				t.Fatalf("signal rollback failed to disconnect 55: got %d", disconnected)
			}
			if mgr.activeViews != 0 || len(wh.failed) != 0 {
				t.Fatalf("%s: active=%d failed=%v", stage, mgr.activeViews, wh.failed)
			}
			if stage == "im" && !slices.Contains(unrefs, 0x209) {
				t.Fatalf("im rollback leaked im obj 0x209: unrefs=%v", unrefs)
			}
		})
	}
}

func TestCursorPrevAndIMGetPreeditReentrantDestroy(t *testing.T) {
	callbacks.ensureInit()
	const viewObj uintptr = 0x8801
	const wvObj uintptr = 0x8802
	const imObj uintptr = 0x8803

	// 1. trampCursorVFunc holds shared lease across prev and goString.
	var unrefCount int
	var cursorEvents int
	var depthInPrev int
	mgr := NewManager(nil)
	mgr.available = true
	lease := mgr.lease()
	rt := &Runtime{
		gObjectUnref: func(uintptr) {
			if lease.depth != 0 || !lease.draining {
				t.Fatalf("unref ran while cursor prev active: depth=%d draining=%v", lease.depth, lease.draining)
			}
			unrefCount++
		},
	}
	h := &webViewHost{mgr: mgr, rt: rt, wv: wvObj, wpeView: viewObj}
	var prevCalled bool
	prevCB := purego.NewCallback(func(v, namePtr uintptr) uintptr {
		prevCalled = true
		depthInPrev = lease.depth
		h.destroy()
		if unrefCount != 0 {
			t.Fatal("host unreffed inside cursor prev callback")
		}
		return 0
	})
	callbacks.mu.Lock()
	origPrev := callbacks.prevCursorVFunc
	callbacks.prevCursorVFunc = prevCB
	callbacks.cursorHandlers[viewObj] = func(name string) {
		cursorEvents++
		h.onCursorChanged(name)
	}
	callbacks.cursorLeases[viewObj] = lease
	callbacks.mu.Unlock()
	t.Cleanup(func() {
		callbacks.mu.Lock()
		callbacks.prevCursorVFunc = origPrev
		delete(callbacks.cursorHandlers, viewObj)
		delete(callbacks.cursorLeases, viewObj)
		callbacks.mu.Unlock()
	})
	cName := cStringBytes("pointer")
	purego.SyscallN(callbacks.trampCursorVFunc, viewObj, uintptr(unsafe.Pointer(&cName[0])))
	runtime.KeepAlive(cName)
	if !prevCalled || depthInPrev < 1 || unrefCount != 1 || cursorEvents != 1 {
		t.Fatalf("cursor prev test: prev=%v depth=%d unref=%d events=%d", prevCalled, depthInPrev, unrefCount, cursorEvents)
	}

	// 2. imVTable.getPreedit rollback on reentrant destroy at gStrdup, underlineNew, gListAppend, and list==0.
	initIMVTable()
	for _, stage := range []string{"strdup", "underline", "list_destroy", "list_nil"} {
		t.Run("getPreedit_"+stage, func(t *testing.T) {
			var gFreeCalls, gListFreeCalls, ulFreeCalls, hostUnrefs int
			var ih *webViewHost
			var st *imContext
			imMgr := NewManager(nil)
			imLease := imMgr.lease()
			imRT := &Runtime{
				gStrdup: func(string) uintptr {
					if stage == "strdup" {
						ih.destroy()
						if hostUnrefs != 0 {
							t.Fatal("unref ran inside gStrdup")
						}
					}
					return 0x901
				},
				webkitIMUnderlineNew: func(uint32, uint32) uintptr {
					if stage == "underline" {
						ih.destroy()
						if hostUnrefs != 0 {
							t.Fatal("unref ran inside webkitIMUnderlineNew")
						}
					}
					return 0x902
				},
				gListAppend: func(uintptr, uintptr) uintptr {
					if stage == "list_destroy" {
						ih.destroy()
						if hostUnrefs != 0 {
							t.Fatal("unref ran inside gListAppend")
						}
						return 0x903
					}
					if stage == "list_nil" {
						return 0
					}
					return 0x903
				},
				gFree:                 func(uintptr) { gFreeCalls++ },
				gListFree:             func(uintptr) { gListFreeCalls++ },
				webkitIMUnderlineFree: func(uintptr) { ulFreeCalls++ },
				gObjectUnref: func(obj uintptr) {
					if imLease.depth != 0 || !imLease.draining {
						t.Fatalf("unref(%#x) ran with depth=%d draining=%v", obj, imLease.depth, imLease.draining)
					}
					if obj == wvObj {
						hostUnrefs++
					}
				},
			}
			ih = &webViewHost{mgr: imMgr, rt: imRT, wv: wvObj}
			st = &imContext{
				rt: imRT, host: ih, obj: imObj + uintptr(len(stage)),
				currentPreedit: "abc", underlineStart: 0, underlineEnd: 3, currentCursorPos: 1,
			}
			ih.im = st
			imMu.Lock()
			imByObj[st.obj] = st
			imMu.Unlock()
			t.Cleanup(func() {
				imMu.Lock()
				delete(imByObj, st.obj)
				imMu.Unlock()
			})

			outText, outUL := uintptr(0xdead), uintptr(0xbeef)
			outCursor := uint32(99)
			purego.SyscallN(imVTable.getPreedit, st.obj,
				uintptr(unsafe.Pointer(&outText)),
				uintptr(unsafe.Pointer(&outUL)),
				uintptr(unsafe.Pointer(&outCursor)))
			if outText != 0 || outUL != 0 || outCursor != 0 || gFreeCalls != 1 {
				t.Fatalf("%s: out=(%#x,%#x,%d) gFree=%d", stage, outText, outUL, outCursor, gFreeCalls)
			}
			if (stage == "underline" || stage == "list_destroy" || stage == "list_nil") && ulFreeCalls != 1 {
				t.Fatalf("%s: ulFree=%d, want 1", stage, ulFreeCalls)
			}
			if stage == "list_destroy" && gListFreeCalls != 1 {
				t.Fatalf("list_destroy: gListFree=%d, want 1", gListFreeCalls)
			}
		})
	}

	// 3. emitTextInput & handleIME reentrant destroy during inputPurpose/preedit.
	t.Run("im_emit_and_handle_reentrant", func(t *testing.T) {
		var events int
		var imh *webViewHost
		imRT := &Runtime{
			webkitIMContextGetInputPurpose: func(uintptr) uint32 {
				imh.destroy()
				return webkitInputPurposeFreeForm
			},
			gSignalLookup:   func(string, uintptr) uint32 { return 1 },
			gValueInit:      func(*GValue, uintptr) uintptr { return 0 },
			gValueSetObject: func(*GValue, uintptr) {},
			gSignalEmitv: func(*GValue, uint32, uint32, *GValue) {
				imh.destroy()
			},
			gValueUnset:  func(*GValue) {},
			gObjectUnref: func(uintptr) {},
		}
		wh := NewManager(nil).NewWindowHosts(WindowCallbacks{
			Handler: func() platform.Handler {
				return &testEvalHandler{onEvent: func(platform.WebViewEvent) { events++ }}
			},
		})
		imh = &webViewHost{wh: wh, mgr: wh.mgr, rt: imRT, wv: 0x10}
		st := &imContext{rt: imRT, host: imh, obj: 0x20, focused: true}
		imh.im = st
		st.emitTextInput()
		if events != 0 {
			t.Fatalf("emitTextInput posted after destroy: %d", events)
		}

		// handleIME Preedit -> Commit reentrancy.
		imh2 := &webViewHost{wh: wh, mgr: wh.mgr, rt: imRT, wv: 0x11}
		st2 := &imContext{rt: imRT, host: imh2, obj: 0x21}
		imh2.im = st2
		imh = imh2
		if !st2.handleIME(platform.HostIMEEvent{Kind: platform.HostIMEPreedit, Text: "a", Caret: 1}) {
			t.Fatal("handleIME Preedit returned false")
		}
		if !imh2.destroyed {
			t.Fatal("expected imh2 destroyed during preedit-started")
		}
	})
}

func TestAllGoToCAndCToGoReentrantGuards(t *testing.T) {
	// 1. onBufferRendered rejects visible == false and destroys mid-import.
	t.Run("onBufferRendered", func(t *testing.T) {
		imports := 0
		var h *webViewHost
		rt := &Runtime{
			wpeBufferGetWidth:       func(uintptr) int32 { return 2 },
			wpeBufferGetHeight:      func(uintptr) int32 { return 2 },
			wpeBufferSHMGetType:     func() uintptr { return 1 },
			wpeBufferSHMGetFormat:   func(uintptr) uint32 { return wpePixelFormatARGB8888 },
			wpeBufferDMABufGetType:  func() uintptr { return 2 },
			gTypeCheckInstanceIsA:   func(uintptr, uintptr) int32 { return 1 },
			wpeBufferImportToPixels: func(uintptr, **GError) uintptr { imports++; h.destroy(); return 0x77 },
			gBytesGetData:           func(uintptr, *uintptr) uintptr { return 0 },
			gObjectUnref:            func(uintptr) {},
		}
		h = &webViewHost{rt: rt, wv: 0x10, visible: false}
		h.onBufferRendered(0x1)
		if imports != 0 {
			t.Fatalf("visible=false imported buffer: %d", imports)
		}
		h.visible = true
		h.onBufferRendered(0x1)
		if imports != 1 || !h.destroyed {
			t.Fatalf("visible=true destroy mid-import: imports=%d destroyed=%v", imports, h.destroyed)
		}
	})

	// 2. onDecidePolicy NavigationAction & Response both force Ignore after destroy inside allows().
	for _, policyType := range []uint32{webkitPolicyDecisionNavigationAction, webkitPolicyDecisionResponse} {
		t.Run("decidePolicy", func(t *testing.T) {
			var used, ignored int
			var h *webViewHost
			uri := cStringBytes("https://example.com/")
			rt := &Runtime{
				webkitPolicyDecisionUse:             func(uintptr) { used++ },
				webkitPolicyDecisionIgnore:          func(uintptr) { ignored++ },
				webkitNavPolicyDecisionGetAction:    func(uintptr) uintptr { return 1 },
				webkitNavActionGetRequest:           func(uintptr) uintptr { return 2 },
				webkitURIRequestGetURI:              func(uintptr) uintptr { return uintptr(unsafe.Pointer(&uri[0])) },
				webkitRespPolicyDecisionIsMainFrame: func(uintptr) int32 { return 1 },
				webkitRespPolicyDecisionGetResponse: func(uintptr) uintptr { return 3 },
				webkitURIResponseGetURI:             func(uintptr) uintptr { return uintptr(unsafe.Pointer(&uri[0])) },
				webkitRespPolicyDecisionIsMIMESupp:  func(uintptr) int32 { return 1 },
				gObjectUnref:                        func(uintptr) {},
			}
			wh := NewManager(nil).NewWindowHosts(WindowCallbacks{
				Handler: func() platform.Handler {
					return &reenterNavPolicyHandler{onAllow: func() bool { h.destroy(); return true }}
				},
			})
			h = &webViewHost{wh: wh, mgr: wh.mgr, rt: rt, wv: 0x10}
			if !h.onDecidePolicy(0x1, policyType) || used != 0 || ignored != 1 {
				t.Fatalf("policyType=%d used=%d ignored=%d", policyType, used, ignored)
			}
			runtime.KeepAlive(uri)
		})
	}

	// 3. navigate, key Paste, activateContextMenu Paste, pointer+dispatchWPEEvent, clipboard unref order.
	t.Run("commands_and_inputs", func(t *testing.T) {
		var loaded, pasted, keyCreated, viewEvents, evUnrefs int
		var closeOnSetClip bool
		var h *webViewHost
		var clipTrace []string
		rt := &Runtime{
			webkitWebViewLoadURI:            func(uintptr, string) { loaded++ },
			webkitWebViewExecEditingCommand: func(uintptr, string) { pasted++ },
			wpeEventKeyboardNew:             func(uint32, uintptr, uint32, uint32, uint32, uint32, uint32) uintptr { keyCreated++; return 0x44 },
			wpeEventPointerMoveNew:          func(uint32, uintptr, uint32, uint32, uint32, float64, float64, float64, float64) uintptr { return 0x45 },
			wpeViewEvent: func(uintptr, uintptr) {
				viewEvents++
				h.destroy()
				clipTrace = append(clipTrace, "in_event")
			},
			wpeEventUnref: func(uintptr) {
				evUnrefs++
				clipTrace = append(clipTrace, "event_unref")
			},
			wpeClipboardContentNew:    func() uintptr { return 0x55 },
			wpeClipboardContentSetTxt: func(uintptr, string) {},
			wpeClipboardContentUnref:  func(uintptr) { clipTrace = append(clipTrace, "clip_unref") },
			wpeClipboardSetContent: func(uintptr, uintptr) {
				if closeOnSetClip {
					h.mgr.Close()
				}
			},
			gObjectUnref: func(o uintptr) { clipTrace = append(clipTrace, "host_or_mgr_unref") },
		}
		mgr := NewManager(nil)
		mgr.rt, mgr.available, mgr.clip = rt, true, 0x66
		mgr.clipboard = ClipboardCallbacks{
			ReadText: func() (string, bool) {
				h.destroy()
				return "x", true
			},
		}
		wh := mgr.NewWindowHosts(WindowCallbacks{
			Handler: func() platform.Handler {
				return &reenterNavPolicyHandler{onAllow: func() bool { h.destroy(); return true }}
			},
		})
		h = &webViewHost{wh: wh, mgr: mgr, rt: rt, wv: 0x10, wpeView: 0x20}
		if err := h.navigate("https://example.com"); err == nil || loaded != 0 || h.pending != "" {
			t.Fatalf("navigate after destroy: err=%v loaded=%d pending=%q", err, loaded, h.pending)
		}

		// key Paste destroys inside ReadText -> must not call wpeEventKeyboardNew.
		h = &webViewHost{wh: wh, mgr: mgr, rt: rt, wv: 0x10, wpeView: 0x20}
		h.key(platform.KeyEvent{Down: true, Key: "v", Mods: platform.ModCtrl})
		if keyCreated != 0 {
			t.Fatalf("key Paste created event after destroy: %d", keyCreated)
		}

		// activateContextMenu Paste destroys inside ReadText -> must not ExecEditingCommand.
		h = &webViewHost{wh: wh, mgr: mgr, rt: rt, wv: 0x10, wpeView: 0x20}
		h.ctxMenu = &pendingContextMenu{
			reqID:   1,
			obj:     0x77,
			actions: map[uint32]contextMenuActionEntry{1: {stock: webkitContextMenuActionPaste}},
		}
		h.activateContextMenu(1, true, 1)
		if pasted != 0 {
			t.Fatalf("context menu Paste ran after destroy: %d", pasted)
		}

		// pointer ensureEnter destroys inside wpeViewEvent -> event_unref runs before deferred host unref.
		clipTrace = nil
		h = &webViewHost{wh: wh, mgr: mgr, rt: rt, wv: 0x10, wpeView: 0x20}
		h.pointer(platform.PointerEvent{Phase: platform.PointerMove, X: 1, Y: 2})
		if viewEvents != 1 || evUnrefs != 1 || !slices.Equal(clipTrace, []string{"in_event", "event_unref", "host_or_mgr_unref"}) {
			t.Fatalf("dispatchWPEEvent order mismatch: views=%d unrefs=%d trace=%v", viewEvents, evUnrefs, clipTrace)
		}

		// setWPEClipboardText unrefs content before Manager unref drained on lease.leave().
		clipTrace = nil
		closeOnSetClip = true
		mgr.display = 0x99
		mgr.setWPEClipboardText("hello", true)
		if !slices.Equal(clipTrace, []string{"clip_unref", "host_or_mgr_unref"}) {
			t.Fatalf("clipboard unref order = %v, want [clip_unref host_or_mgr_unref]", clipTrace)
		}
	})

	// 3b. Additional Go->C and C->Go reentrant destroy coverage (reload, eval,
	// notify, create, scriptMessage, scriptDialog, fileChooser, clipboard callbacks).
	t.Run("remaining_callbacks", func(t *testing.T) {
		var posted, reloaded, dlgMsgCalls, dlgRefs, fcMultCalls, fcRefs, clipWrites int
		var h *webViewHost
		var mgr *Manager
		cURI := cStringBytes("https://example.com/")
		cTitle := cStringBytes("title")
		cMsg := cStringBytes("msg")
		rt := &Runtime{
			webkitWebViewGetURI: func(uintptr) uintptr {
				h.destroy()
				return uintptr(unsafe.Pointer(&cURI[0]))
			},
			webkitWebViewReload: func(uintptr) { reloaded++ },
			webkitWebViewGetTitle: func(uintptr) uintptr {
				h.destroy()
				return uintptr(unsafe.Pointer(&cTitle[0]))
			},
			webkitWebViewEvaluateJS: func(uintptr, string, int64, uintptr, uintptr, uintptr, uintptr, uintptr) {},
			webkitWebViewEvaluateJSFinish: func(uintptr, uintptr, **GError) uintptr {
				h.destroy()
				return 0x80
			},
			webkitNavActionGetRequest: func(uintptr) uintptr {
				h.destroy()
				return 1
			},
			webkitURIRequestGetURI:    func(uintptr) uintptr { return uintptr(unsafe.Pointer(&cURI[0])) },
			jscValueIsString:          func(uintptr) int32 { return 1 },
			jscValueToString:          func(uintptr) uintptr { return uintptr(unsafe.Pointer(&cMsg[0])) },
			gFree:                     func(uintptr) { h.destroy() },
			webkitScriptDialogGetType: func(uintptr) uint32 { return webkitScriptDialogAlert },
			webkitScriptDialogGetMessage: func(uintptr) uintptr {
				dlgMsgCalls++
				h.destroy()
				return 0
			},
			webkitScriptDialogRef: func(uintptr) uintptr { dlgRefs++; return 1 },
			webkitFileChooserGetSelectMultiple: func(uintptr) int32 {
				fcMultCalls++
				h.destroy()
				return 0
			},
			gObjectRef:                func(uintptr) uintptr { fcRefs++; return 1 },
			gObjectUnref:              func(uintptr) {},
			wpeClipboardGetContent:    func(uintptr) uintptr { mgr.Close(); return 0x90 },
			wpeClipboardContentGetTxt: func(uintptr) uintptr { return uintptr(unsafe.Pointer(&cMsg[0])) },
			wpeClipboardSetContent:    func(uintptr, uintptr) {},
		}
		mgr = NewManager(nil)
		mgr.rt, mgr.available, mgr.clip = rt, true, 0x70
		mgr.clipboard = ClipboardCallbacks{WriteText: func(string) { clipWrites++ }}
		wh := mgr.NewWindowHosts(WindowCallbacks{
			Handler: func() platform.Handler {
				return &testEvalHandler{onEvent: func(platform.WebViewEvent) { posted++ }}
			},
		})
		reset := func() *webViewHost {
			h = &webViewHost{wh: wh, mgr: mgr, rt: rt, wv: 0x10, wpeView: 0x20, terminated: true}
			return h
		}
		if err := reset().reload(); !errors.Is(err, platform.ErrUnsupported) || reloaded != 0 {
			t.Fatalf("reload after destroy: err=%v reloaded=%d", err, reloaded)
		}
		reset().onNotifyURI()
		reset().onNotifyTitle()
		_ = reset().onCreate(1)
		reset().onScriptMessage(1, false)
		dlgHost := reset()
		dlgHost.terminated = false
		_ = dlgHost.onScriptDialog(1)
		if !dlgHost.destroyed || dlgMsgCalls != 1 || dlgRefs != 0 {
			t.Fatalf("onScriptDialog reentrancy: destroyed=%v msgCalls=%d refs=%d", dlgHost.destroyed, dlgMsgCalls, dlgRefs)
		}
		fcHost := reset()
		fcHost.terminated = false
		_ = fcHost.onFileChooser(1)
		if !fcHost.destroyed || fcMultCalls != 1 || fcRefs != 0 {
			t.Fatalf("onFileChooser reentrancy: destroyed=%v multCalls=%d refs=%d", fcHost.destroyed, fcMultCalls, fcRefs)
		}
		evHost := reset()
		evHost.terminated = false
		evHost.finishEvalCallback(1, 1, rt, 0x10, 0x11)
		mgr.onWPEClipboardChanged(0x70)
		runtime.KeepAlive(cURI)
		runtime.KeepAlive(cTitle)
		runtime.KeepAlive(cMsg)
		if posted != 0 || clipWrites != 0 {
			t.Fatalf("unexpected side effects after destroy: posted=%d clipWrites=%d",
				posted, clipWrites)
		}

		// writeClipboardText closes manager during WriteText -> skips setWPEClipboardText.
		mgr2 := NewManager(nil)
		mgr2.rt, mgr2.available, mgr2.clip = rt, true, 0x71
		mgr2.clipboard = ClipboardCallbacks{WriteText: func(string) { mgr2.Close() }}
		mgr2.writeClipboardText("abc")
		if !mgr2.closed {
			t.Fatal("expected mgr2 closed")
		}
	})

	// 4. onOptionMenu / onContextMenu destroy during closePopups must not retain menu.
	t.Run("popup_close_reentrancy", func(t *testing.T) {
		var refs, unrefs int
		var h *webViewHost
		rt := &Runtime{
			gObjectRef:   func(uintptr) uintptr { refs++; return 1 },
			gObjectUnref: func(uintptr) { unrefs++ },
			webkitOptionMenuClose: func(uintptr) {
				h.destroy()
			},
			webkitOptionMenuGetNItems:        func(uintptr) uint32 { return 1 },
			webkitOptionMenuGetItem:          func(uintptr, uint32) uintptr { return 1 },
			webkitOptionMenuItemGetLabel:     func(uintptr) uintptr { return 0 },
			webkitOptionMenuItemIsGroupLabel: func(uintptr) int32 { return 0 },
			webkitOptionMenuItemIsEnabled:    func(uintptr) int32 { return 1 },
			webkitOptionMenuItemIsSelected:   func(uintptr) int32 { return 0 },
		}
		h = &webViewHost{rt: rt, wv: 0x10, optMenu: &pendingOptionMenu{obj: 0x20}}
		if h.onOptionMenu(0x30, 0) || refs != 0 {
			t.Fatalf("onOptionMenu retained menu on destroyed host: refs=%d", refs)
		}
		h = &webViewHost{rt: rt, wv: 0x10, optMenu: &pendingOptionMenu{obj: 0x20}}
		if !h.onContextMenu(0x30, 0) || refs != 0 {
			t.Fatalf("onContextMenu retained menu on destroyed host: refs=%d", refs)
		}
		_ = unrefs
	})

	// 5. sync / applyScale / onLoadChanged / onProcessTerminated reentrancy & wh.Close() in SyncScale.
	t.Run("sync_load_terminated", func(t *testing.T) {
		var wh *WindowHosts
		var scaleCalls, focusInCalls, termEvents int
		var h *webViewHost
		rt := &Runtime{
			wpeToplevelScaleChanged: func(uintptr, float64) {
				scaleCalls++
				wh.Close()
			},
			wpeViewFocusOut:       func(uintptr) { h.destroy() },
			wpeViewFocusIn:        func(uintptr) { focusInCalls++; h.destroy() },
			webkitOptionMenuClose: func(uintptr) { h.destroy() },
			webkitWebViewGetURI:   func(uintptr) uintptr { t.Fatal("url called on destroyed host"); return 0 },
			gObjectUnref:          func(uintptr) {},
		}
		mgr := NewManager(nil)
		wh = mgr.NewWindowHosts(WindowCallbacks{
			Handler: func() platform.Handler {
				return &testEvalHandler{onEvent: func(ev platform.WebViewEvent) {
					if ev.Kind == platform.WebViewEventTerminated {
						termEvents++
					}
				}}
			},
		})
		h = &webViewHost{wh: wh, mgr: mgr, rt: rt, wv: 0x10, wpeView: 0x20, toplevel: 0x30, scale: 1, focused: true}
		h.optMenu = &pendingOptionMenu{obj: 0x40}
		h.onLoadChanged(webkitLoadStarted)
		if !h.destroyed {
			t.Fatal("expected destroy inside onLoadChanged closePopups")
		}

		h2 := &webViewHost{wh: wh, mgr: mgr, rt: rt, wv: 0x11, wpeView: 0x21, toplevel: 0x31, scale: 1, focused: false}
		h = h2
		h2.sync(platform.HostSpec{Mode: platform.HostLive, Rect: platform.Rect{W: 100, H: 100}, Focus: true}, 1)
		if focusInCalls != 1 || !h2.destroyed || h2.focused {
			t.Fatalf("sync focusIn reentrancy: calls=%d destroyed=%v focused=%v", focusInCalls, h2.destroyed, h2.focused)
		}

		h3 := &webViewHost{wh: wh, mgr: mgr, rt: rt, wv: 0x12, wpeView: 0x22, toplevel: 0x32, scale: 1, focused: true}
		h3.optMenu = &pendingOptionMenu{obj: 0x41}
		h = h3
		h3.onProcessTerminated(0)
		if !h3.destroyed || termEvents != 0 {
			t.Fatalf("onProcessTerminated destroyed=%v emitted=%d", h3.destroyed, termEvents)
		}

		wh.hosts = map[string]*webViewHost{
			"a": {wh: wh, mgr: mgr, rt: rt, toplevel: 1, scale: 1},
			"b": {wh: wh, mgr: mgr, rt: rt, toplevel: 2, scale: 1},
		}
		wh.SyncScale(2)
		if scaleCalls != 1 {
			t.Fatalf("SyncScale did not stop after wh.Close(): calls=%d", scaleCalls)
		}
	})
}

type reenterNavPolicyHandler struct {
	testEvalHandler
	onAllow func() bool
}

func (r *reenterNavPolicyHandler) HostAllowNavigation(string, string) bool {
	if r.onAllow != nil {
		return r.onAllow()
	}
	return true
}

func TestReleaseOwnedPanicClearsDispatchOwner(t *testing.T) {
	const ctx uintptr = 0x77201
	lease := testAcquireSharedLease(t, ctx)
	var ownerInPending *GLibPpollBridge
	shouldPanic := true
	baseOps := &fakeGLibOps{timeoutMs: -1, checkReady: true}
	ops := &hookReleaseOps{
		fakeGLibOps: baseOps,
		onRelease: func() {
			if shouldPanic {
				shouldPanic = false
				lease.runOrDefer(func() {
					ownerInPending = lease.dispatchOwner
				})
				panic("release-boom")
			}
		},
	}
	b := newGLibPpollBridgeWithLease(ops, ctx, lease)
	b.poll = func([]unix.PollFd, *unix.Timespec) (int, error) { return 0, nil }

	if _, err := b.PrepareAndPoll(nil, -1); err != nil {
		t.Fatal(err)
	}
	var gotPanic any
	func() {
		defer func() { gotPanic = recover() }()
		b.CheckAndDispatch()
	}()
	if gotPanic != "release-boom" {
		t.Fatalf("panic = %v, want release-boom", gotPanic)
	}
	if b.acquired || lease.dispatchOwner != nil || ownerInPending != nil {
		t.Fatalf("after panic: acquired=%v owner=%v ownerInPending=%v", b.acquired, lease.dispatchOwner, ownerInPending)
	}
	if _, err := b.PrepareAndPoll(nil, -1); err != nil {
		t.Fatalf("subsequent PrepareAndPoll failed: %v", err)
	}
	b.CheckAndDispatch()
	if baseOps.acquireCalls != 2 || baseOps.releaseCalls != 2 {
		t.Fatalf("post-panic cycle mismatch: acq=%d rel=%d", baseOps.acquireCalls, baseOps.releaseCalls)
	}
}

func TestLeaseDrainPendingAndReleaseNativeResourcesPanicSafety(t *testing.T) {
	// 1. drainPending runs remaining tasks (including nested appends) and rethrows first panic;
	// non-busy runOrDefer preserves FIFO through drainPending.
	var lease nativeDispatchLease
	var order []string
	var gotPanic any
	func() {
		defer func() { gotPanic = recover() }()
		lease.runOrDefer(func() {
			order = append(order, "fn1")
			lease.runOrDefer(func() {
				order = append(order, "fn2")
			})
			lease.runOrDefer(func() {
				order = append(order, "fn3")
				panic("second-panic")
			})
			panic("first-panic")
		})
	}()
	if gotPanic != "first-panic" || !slices.Equal(order, []string{"fn1", "fn2", "fn3"}) {
		t.Fatalf("drainPending panic=%v order=%v", gotPanic, order)
	}
	if lease.draining || lease.depth != 0 || len(lease.pending) != 0 {
		t.Fatalf("lease state dirty after panic: draining=%v depth=%d pending=%d", lease.draining, lease.depth, len(lease.pending))
	}

	// 2. im.unref() panic must still unref wv, toplevel, and ucm once and stay idempotent.
	var unrefs []uintptr
	rt := &Runtime{
		gObjectUnref: func(obj uintptr) {
			unrefs = append(unrefs, obj)
			if obj == 0x901 {
				panic("im-unref-boom")
			}
		},
	}
	h := &webViewHost{
		rt:       rt,
		im:       &imContext{rt: rt, obj: 0x901},
		wv:       0x902,
		toplevel: 0x903,
		ucm:      0x904,
	}
	var gotUnrefPanic any
	func() {
		defer func() { gotUnrefPanic = recover() }()
		h.releaseNativeResources()
	}()
	if gotUnrefPanic != "im-unref-boom" {
		t.Fatalf("releaseNativeResources panic = %v, want im-unref-boom", gotUnrefPanic)
	}
	if !slices.Equal(unrefs, []uintptr{0x901, 0x902, 0x903, 0x904}) {
		t.Fatalf("unrefs after im panic = %v, want [0x901 0x902 0x903 0x904]", unrefs)
	}
	h.releaseNativeResources()
	if len(unrefs) != 4 {
		t.Fatalf("second releaseNativeResources was not idempotent: %v", unrefs)
	}
}

func TestClearWebsiteDataAsyncCallbackAndEvalPaths(t *testing.T) {
	// 1. ClearWebsiteData async callback: normal, close during cancel unref, close during ClearFinish.
	for _, mode := range []string{"ok", "close_in_cancel_unref", "close_in_finish"} {
		t.Run("clear_"+mode, func(t *testing.T) {
			var m *Manager
			var cbID uintptr
			var gotErrs []error
			var freedErrs int
			rt := &Runtime{
				webkitNetworkSessionGetDataManager: func(uintptr) uintptr { return 0x701 },
				gCancellableNew:                    func() uintptr { return 0x702 },
				gObjectUnref: func(obj uintptr) {
					if obj == 0x702 && mode == "close_in_cancel_unref" {
						m.Close()
					}
				},
				webkitWebsiteDataManagerClear: func(_ uintptr, _ uint32, _ int64, _ uintptr, _ uintptr, id uintptr) {
					cbID = id
				},
				webkitWebsiteDataManagerClearFinish: func(_ uintptr, _ uintptr, gerr **GError) int32 {
					if mode == "close_in_finish" {
						*gerr = &GError{Code: 9}
						m.Close()
					}
					return 1
				},
				gErrorFree: func(uintptr) { freedErrs++ },
			}
			m = NewManager(nil)
			m.probed, m.available, m.rt, m.session = true, true, rt, 0x700
			m.ClearWebsiteData(func(err error) { gotErrs = append(gotErrs, err) })
			if cbID == 0 {
				t.Fatal("clear callback id not registered")
			}
			purego.SyscallN(callbacks.trampClearAsync, 0x701, 0x703, cbID)
			if len(gotErrs) != 1 {
				t.Fatalf("%s: gotErrs=%v, want len 1", mode, gotErrs)
			}
			if mode == "ok" && gotErrs[0] != nil {
				t.Fatalf("ok mode returned error: %v", gotErrs[0])
			}
			if mode != "ok" && !errors.Is(gotErrs[0], platform.ErrCanceled) {
				t.Fatalf("%s: err=%v, want ErrCanceled", mode, gotErrs[0])
			}
			if mode == "close_in_finish" && freedErrs != 1 {
				t.Fatalf("close_in_finish did not free GError: %d", freedErrs)
			}
		})
	}

	// 2. h.eval() registration and trampEvalAsync execution (normal JSON + destroy mid-Finish).
	jsonBytes := cStringBytes(`"ok"`)
	var cbID uintptr
	var events []platform.WebViewEvent
	var destroyInFinish bool
	var h *webViewHost
	rt := &Runtime{
		webkitWebViewEvaluateJS: func(_ uintptr, _ string, _ int64, _ uintptr, _ uintptr, _ uintptr, _ uintptr, id uintptr) {
			cbID = id
		},
		webkitWebViewEvaluateJSFinish: func(uintptr, uintptr, **GError) uintptr {
			if destroyInFinish {
				h.destroy()
			}
			return 0x880
		},
		jscValueToJSON: func(uintptr, uint32) uintptr { return uintptr(unsafe.Pointer(&jsonBytes[0])) },
		gFree:          func(uintptr) {},
		gObjectUnref:   func(uintptr) {},
	}
	wh := NewManager(nil).NewWindowHosts(WindowCallbacks{
		Handler: func() platform.Handler {
			return &testEvalHandler{onEvent: func(ev platform.WebViewEvent) { events = append(events, ev) }}
		},
	})
	h = &webViewHost{wh: wh, mgr: wh.mgr, rt: rt, wv: 0x10}
	if err := h.eval("1+1", 7); err != nil || cbID == 0 {
		t.Fatalf("eval failed: err=%v cbID=%d", err, cbID)
	}
	purego.SyscallN(callbacks.trampEvalAsync, 0x10, 0x11, cbID)
	runtime.KeepAlive(jsonBytes)
	if len(events) != 1 || events[0].Kind != platform.WebViewEventEval || events[0].Result != `"ok"` {
		t.Fatalf("eval events = %+v, want single result \"ok\"", events)
	}
	destroyInFinish = true
	cbID = 0
	if err := h.eval("2+2", 8); err != nil || cbID == 0 {
		t.Fatalf("second eval failed: err=%v cbID=%d", err, cbID)
	}
	purego.SyscallN(callbacks.trampEvalAsync, 0x10, 0x12, cbID)
	if len(events) != 1 || !h.destroyed {
		t.Fatalf("destroy mid-Finish leaked event: events=%+v destroyed=%v", events, h.destroyed)
	}

	// 3. AddTestScaleHost handles reentrant wh.Close() inside detachAndDestroy without nil-map panic.
	whScale := NewManager(nil).NewWindowHosts(WindowCallbacks{})
	whScale.hosts = map[string]*webViewHost{
		"s": {wh: whScale, mgr: whScale.mgr, rt: &Runtime{
			gSignalDisconnect: func(uintptr, uintptr) { whScale.Close() },
			gObjectUnref:      func(uintptr) {},
		}, wv: 0x10, sigIDs: []signalBinding{{obj: 0x10, sigID: 1}}},
	}
	whScale.AddTestScaleHost("s", 1, nil)
	if !whScale.closed {
		t.Fatal("expected whScale closed")
	}
}

func TestDestroyFrontTeardownAndReleaseWPEViewPanicSafety(t *testing.T) {
	// 1. Panic in gSignalDisconnect during destroy() still runs cbClean, im.detach,
	// cancelRequests, activeViews--, and unrefs im/wv/toplevel/ucm once.
	var cbCleaned, canceledDialog bool
	var unrefs []uintptr
	rt := &Runtime{
		gSignalDisconnect: func(uintptr, uintptr) {
			panic("disc-boom")
		},
		webkitScriptDialogClose: func(uintptr) { canceledDialog = true },
		gObjectUnref:            func(obj uintptr) { unrefs = append(unrefs, obj) },
	}
	mgr := NewManager(nil)
	mgr.activeViews = 1
	im := &imContext{rt: rt, obj: 0xA01}
	h := &webViewHost{
		mgr:      mgr,
		rt:       rt,
		wv:       0xA02,
		toplevel: 0xA03,
		ucm:      0xA04,
		im:       im,
		sigIDs:   []signalBinding{{obj: 0xA02, sigID: 7}},
		cbClean:  []func(){func() { cbCleaned = true }},
	}
	im.host = h
	imMu.Lock()
	imByObj[im.obj] = im
	imMu.Unlock()
	h.addRequest(webRequestAlert, 0xA05)

	var gotPanic any
	func() {
		defer func() { gotPanic = recover() }()
		h.destroy()
	}()
	imMu.Lock()
	_, imStillRegistered := imByObj[0xA01]
	imMu.Unlock()
	if gotPanic != "disc-boom" || !h.destroyed || mgr.activeViews != 0 ||
		!cbCleaned || imStillRegistered || !canceledDialog ||
		!slices.Equal(unrefs, []uintptr{0xA01, 0xA02, 0xA03, 0xA04}) {
		t.Fatalf("destroy panic mismatch: panic=%v destroyed=%v active=%d cb=%v imReg=%v dlg=%v unrefs=%v",
			gotPanic, h.destroyed, mgr.activeViews, cbCleaned, imStillRegistered, canceledDialog, unrefs)
	}

	// 2. Panic in wpeViewFocusOut still runs SetVisible(0), Unmap, SetToplevel(0),
	// and unrefs wv/toplevel/ucm once.
	var viewSteps []string
	unrefs = nil
	rtView := &Runtime{
		wpeViewFocusOut:    func(uintptr) { viewSteps = append(viewSteps, "focusOut"); panic("focusout-boom") },
		wpeViewSetVisible:  func(_ uintptr, v int32) { viewSteps = append(viewSteps, "setVisible") },
		wpeViewUnmap:       func(uintptr) { viewSteps = append(viewSteps, "unmap") },
		wpeViewSetToplevel: func(uintptr, uintptr) { viewSteps = append(viewSteps, "setToplevel") },
		gObjectUnref:       func(obj uintptr) { unrefs = append(unrefs, obj) },
	}
	hView := &webViewHost{
		rt:       rtView,
		wpeView:  0xB01,
		focused:  true,
		wv:       0xB02,
		toplevel: 0xB03,
		ucm:      0xB04,
	}
	gotPanic = nil
	func() {
		defer func() { gotPanic = recover() }()
		hView.releaseNativeResources()
	}()
	if gotPanic != "focusout-boom" ||
		!slices.Equal(viewSteps, []string{"focusOut", "setVisible", "unmap", "setToplevel"}) ||
		!slices.Equal(unrefs, []uintptr{0xB02, 0xB03, 0xB04}) {
		t.Fatalf("wpeView panic mismatch: panic=%v steps=%v unrefs=%v", gotPanic, viewSteps, unrefs)
	}
}

func TestManagerCloseFrontAndCleanupPanicSafety(t *testing.T) {
	// 1. Front panic in wh.Close() (and cancel panic) still closes remaining window,
	// unrefs session/webCtx/display once, and delivers ErrCanceled to all clear callbacks.
	t.Run("front_wh_and_cancel_panic", func(t *testing.T) {
		var unrefs []uintptr
		var cancelErrs []error
		rt := &Runtime{
			gSignalDisconnect: func(obj, _ uintptr) {
				if obj == 0xC01 {
					panic("wh-close-boom")
				}
			},
			gCancellableCancel: func(uintptr) { panic("cancel-boom") },
			gObjectUnref:       func(obj uintptr) { unrefs = append(unrefs, obj) },
		}
		mgr := NewManager(nil)
		mgr.rt, mgr.available = rt, true
		mgr.session, mgr.webCtx, mgr.display = 0xC10, 0xC11, 0xC12
		wh1 := mgr.NewWindowHosts(WindowCallbacks{})
		wh1.hosts = map[string]*webViewHost{
			"h1": {wh: wh1, mgr: mgr, rt: rt, wv: 0xC01, sigIDs: []signalBinding{{obj: 0xC01, sigID: 1}}},
		}
		wh2 := mgr.NewWindowHosts(WindowCallbacks{})
		wh2.hosts = map[string]*webViewHost{
			"h2": {wh: wh2, mgr: mgr, rt: rt, wv: 0xC02},
		}
		mgr.pendingClears = map[uintptr]pendingClearOp{
			1: {cancel: 0xC20, done: func(err error) { cancelErrs = append(cancelErrs, err) }},
			2: {done: func(err error) { cancelErrs = append(cancelErrs, err) }},
		}

		var gotPanic any
		func() {
			defer func() { gotPanic = recover() }()
			mgr.Close()
		}()
		if gotPanic != "wh-close-boom" {
			t.Fatalf("panic = %v, want wh-close-boom", gotPanic)
		}
		for _, wantObj := range []uintptr{0xC01, 0xC02, 0xC10, 0xC11, 0xC12, 0xC20} {
			if slices.Contains(unrefs, wantObj) {
				continue
			}
			t.Fatalf("missing unref for %#x in %v", wantObj, unrefs)
		}
		if len(unrefs) != 6 || len(cancelErrs) != 2 ||
			!errors.Is(cancelErrs[0], platform.ErrCanceled) || !errors.Is(cancelErrs[1], platform.ErrCanceled) {
			t.Fatalf("front panic teardown mismatch: unrefs=%v cancelErrs=%v", unrefs, cancelErrs)
		}
	})

	// 2. Cleanup panic in first gObjectUnref(session) and canceledClears[0].done
	// still unrefs webCtx/display and delivers ErrCanceled to canceledClears[1].done.
	t.Run("cleanup_unref_and_done_panic", func(t *testing.T) {
		var unrefs []uintptr
		var done1Err error
		rt := &Runtime{
			gObjectUnref: func(obj uintptr) {
				unrefs = append(unrefs, obj)
				if obj == 0xD10 {
					panic("session-unref-boom")
				}
			},
		}
		mgr := NewManager(nil)
		mgr.rt, mgr.available = rt, true
		mgr.session, mgr.webCtx, mgr.display = 0xD10, 0xD11, 0xD12
		mgr.pendingClears = map[uintptr]pendingClearOp{
			1: {done: func(error) { panic("done0-boom") }},
			2: {done: func(err error) { done1Err = err }},
		}

		var gotPanic any
		func() {
			defer func() { gotPanic = recover() }()
			mgr.Close()
		}()
		if gotPanic != "session-unref-boom" {
			t.Fatalf("panic = %v, want session-unref-boom", gotPanic)
		}
		if !slices.Equal(unrefs, []uintptr{0xD10, 0xD11, 0xD12}) || !errors.Is(done1Err, platform.ErrCanceled) {
			t.Fatalf("cleanup panic mismatch: unrefs=%v done1Err=%v", unrefs, done1Err)
		}
	})
}

func TestWindowHostsClosePanicSafety(t *testing.T) {
	var unrefs []uintptr
	var sawDetached bool
	var wh *WindowHosts
	rt := &Runtime{
		gSignalDisconnect: func(obj, _ uintptr) {
			sawDetached = wh.hosts == nil && wh.failed == nil && len(wh.mgr.windows) == 0
			if obj == 0xE01 {
				panic("host-a-boom")
			}
		},
		gObjectUnref: func(obj uintptr) {
			unrefs = append(unrefs, obj)
		},
	}
	mgr := NewManager(nil)
	wh = mgr.NewWindowHosts(WindowCallbacks{})
	wh.failed = map[string]*platform.WebViewEvent{"err": {}}
	wh.hosts = map[string]*webViewHost{
		"a": {wh: wh, mgr: mgr, rt: rt, wv: 0xE01, sigIDs: []signalBinding{{obj: 0xE01, sigID: 1}}},
		"b": {wh: wh, mgr: mgr, rt: rt, wv: 0xE02, sigIDs: []signalBinding{{obj: 0xE02, sigID: 2}}},
	}

	var gotPanic any
	func() {
		defer func() { gotPanic = recover() }()
		wh.Close()
	}()
	if gotPanic != "host-a-boom" {
		t.Fatalf("panic = %v, want host-a-boom", gotPanic)
	}
	if !sawDetached || wh.hosts != nil || wh.failed != nil || len(mgr.windows) != 0 {
		t.Fatalf("window state not detached before destroy: sawDetached=%v hosts=%v failed=%v windows=%d",
			sawDetached, wh.hosts, wh.failed, len(mgr.windows))
	}
	if !slices.Equal(unrefs, []uintptr{0xE01, 0xE02}) {
		t.Fatalf("unrefs = %v, want [0xE01 0xE02]", unrefs)
	}
}

func TestDetachClipboardPanicCleansLocalStateAndCallback(t *testing.T) {
	const cbID uintptr = 0xE100
	var gotPanic any
	rt := &Runtime{
		gSignalDisconnect: func(uintptr, uintptr) {
			panic("clip-disc-boom")
		},
	}
	mgr := NewManager(nil)
	mgr.rt = rt
	mgr.clip = 0xE10
	mgr.clipSigID = 42
	mgr.clipCBID = cbID
	callbacks.mu.Lock()
	callbacks.notifyHandlers[cbID] = func(uintptr, uintptr) {}
	callbacks.mu.Unlock()

	func() {
		defer func() { gotPanic = recover() }()
		mgr.detachClipboard()
	}()
	callbacks.mu.Lock()
	_, stillRegistered := callbacks.notifyHandlers[cbID]
	callbacks.mu.Unlock()
	if gotPanic != "clip-disc-boom" || mgr.clip != 0 || mgr.clipSigID != 0 || mgr.clipCBID != 0 || stillRegistered {
		t.Fatalf("detachClipboard state leaked: panic=%v clip=%#x sig=%d cb=%d reg=%v",
			gotPanic, mgr.clip, mgr.clipSigID, mgr.clipCBID, stillRegistered)
	}
}

func TestCancelRequestsAndPopupsPanicSafety(t *testing.T) {
	// 1. pendingOptionMenu.close / pendingContextMenu.close / closePopups:
	// panics in optionMenuClose, gVariantUnref, and gAction unref must not skip remaining unrefs.
	t.Run("popups_and_cancel_requests", func(t *testing.T) {
		var objUnrefs, varUnrefs []uintptr
		var optClosed, dlgClosed, dlgUnreffed, confirmSet, promptSet, fcSelected, fcCanceled int
		rt := &Runtime{
			webkitOptionMenuClose: func(uintptr) {
				optClosed++
				panic("opt-close-boom")
			},
			gVariantUnref: func(v uintptr) {
				varUnrefs = append(varUnrefs, v)
				if v == 0xF10 {
					panic("var-unref-boom")
				}
			},
			gObjectUnref: func(obj uintptr) {
				objUnrefs = append(objUnrefs, obj)
				if obj == 0xF20 {
					panic("gact-unref-boom")
				}
			},
			webkitScriptDialogConfirmSet: func(uintptr, int32) {
				confirmSet++
				panic("confirm-set-boom")
			},
			webkitScriptDialogPromptSetText: func(uintptr, string) {
				promptSet++
				panic("prompt-set-boom")
			},
			webkitScriptDialogClose: func(uintptr) {
				dlgClosed++
				panic("dlg-close-boom")
			},
			webkitScriptDialogUnref: func(uintptr) {
				dlgUnreffed++
			},
			webkitFileChooserSelectFiles: func(uintptr, **byte) {
				fcSelected++
				panic("fc-select-boom")
			},
			webkitFileChooserCancel: func(uintptr) {
				fcCanceled++
				panic("fc-cancel-boom")
			},
		}
		h := &webViewHost{
			rt:      rt,
			optMenu: &pendingOptionMenu{obj: 0xF01},
			ctxMenu: &pendingContextMenu{
				obj: 0xF02,
				actions: map[uint32]contextMenuActionEntry{
					1: {target: 0xF10, gaction: 0xF20},
				},
			},
		}
		h.addRequest(webRequestConfirm, 0xF31)
		h.addRequest(webRequestFiles, 0xF32)

		var gotPanic any
		func() {
			defer func() { gotPanic = recover() }()
			h.cancelRequests()
		}()
		if gotPanic != "opt-close-boom" {
			t.Fatalf("cancelRequests panic = %v, want opt-close-boom", gotPanic)
		}
		if optClosed != 1 || h.optMenu != nil || h.ctxMenu != nil || len(h.requests) != 0 {
			t.Fatalf("popup/request state leaked: optClosed=%d opt=%v ctx=%v reqs=%d",
				optClosed, h.optMenu, h.ctxMenu, len(h.requests))
		}
		if confirmSet != 1 || dlgClosed != 1 || dlgUnreffed != 1 || fcCanceled != 1 {
			t.Fatalf("request teardown incomplete: confirm=%d dlgClosed=%d dlgUnref=%d fcCanceled=%d",
				confirmSet, dlgClosed, dlgUnreffed, fcCanceled)
		}
		if !slices.Equal(varUnrefs, []uintptr{0xF10}) {
			t.Fatalf("varUnrefs = %v, want [0xF10]", varUnrefs)
		}
		for _, wantObj := range []uintptr{0xF01, 0xF20, 0xF02, 0xF32} {
			if !slices.Contains(objUnrefs, wantObj) {
				t.Fatalf("missing objUnref for %#x in %v", wantObj, objUnrefs)
			}
		}

		// 2. finishRequest prompt (ok=true) and files (ok=true, len(paths)>0) still close/unref on panic.
		objUnrefs, dlgClosed, dlgUnreffed = nil, 0, 0
		gotPanic = nil
		func() {
			defer func() { gotPanic = recover() }()
			h.finishRequest(webRequest{kind: webRequestPrompt, obj: 0xF41}, true, "hi", nil)
		}()
		if gotPanic != "prompt-set-boom" || promptSet != 1 || dlgClosed != 1 || dlgUnreffed != 1 {
			t.Fatalf("prompt finishRequest panic mismatch: panic=%v prompt=%d close=%d unref=%d",
				gotPanic, promptSet, dlgClosed, dlgUnreffed)
		}

		gotPanic = nil
		func() {
			defer func() { gotPanic = recover() }()
			h.finishRequest(webRequest{kind: webRequestFiles, obj: 0xF42}, true, "", []string{"/tmp/a"})
		}()
		if gotPanic != "fc-select-boom" || fcSelected != 1 || !slices.Equal(objUnrefs, []uintptr{0xF42}) {
			t.Fatalf("files finishRequest panic mismatch: panic=%v sel=%d unrefs=%v",
				gotPanic, fcSelected, objUnrefs)
		}
	})
}
