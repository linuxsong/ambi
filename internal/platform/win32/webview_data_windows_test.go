//go:build windows

package win32

import (
	"errors"
	"runtime"
	"slices"
	"testing"
	"unsafe"
)

func TestWebDataClearEnvironmentLost(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	// Browser exit only needs IUnknown.Release on the environment.
	env, err := newCOMHandler(iidIUnknown, func(_, _ uintptr) uint32 { return 0 })
	if err != nil {
		t.Fatal(err)
	}
	p := &plat{}
	p.webView.environment = env
	p.webView.clearing = make(map[*webDataClear]struct{})
	var failures int
	start := func() *webDataClear {
		r := &webDataClear{p: p, environment: env, done: func(err error) {
			failures++
			if !errors.Is(err, errWebTerminated) || p.uiBusy == 0 {
				t.Errorf("lost environment: err=%v uiBusy=%d", err, p.uiBusy)
			}
		}}
		p.webView.clearing[r] = struct{}{}
		return r
	}
	queued, pending := start(), start()
	waiting := &webDataClear{p: p}
	p.webView.clearing[waiting] = struct{}{}
	p.Post(func() { queued.finish(nil) })
	p.webBrowserExited(env)
	if p.webView.environment != 0 || failures != 0 || queued.environment != 0 || pending.environment != 0 {
		t.Fatal("browser exit must invalidate both requests before dispatching callbacks")
	}

	// Even if COM reuses the address, a new request belongs to the new generation.
	p.webView.environment = env
	waiting.environment = env
	drainWin32Posted(p)
	queued.finish(nil)
	pending.finish(nil)
	if _, live := p.webView.clearing[waiting]; !live || failures != 2 || len(p.webView.clearing) != 1 {
		t.Fatalf("failures=%d outstanding=%d, want two failures and only the replacement", failures, len(p.webView.clearing))
	}
	waiting.finish(nil)
}

func TestWebDataClearCompletesOnce(t *testing.T) {
	p := &plat{}
	p.webView.environment = 1
	calls := 0
	r := &webDataClear{p: p, environment: 1}
	p.webView.clearing = map[*webDataClear]struct{}{r: {}}
	r.done = func(err error) {
		calls++
		if err != nil || p.uiBusy == 0 || len(p.webView.clearing) != 0 {
			t.Fatalf("completion err=%v uiBusy=%d outstanding=%d", err, p.uiBusy, len(p.webView.clearing))
		}
		r.finish(errWebTerminated)
	}
	r.finish(nil)
	r.finish(nil)
	if calls != 1 || p.uiBusy != 0 {
		t.Fatalf("calls=%d uiBusy=%d", calls, p.uiBusy)
	}
}

func TestWebDataClearUnsubscribesAndGuardsReusedEnv(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	var trace []string
	core := newFakeWebCoreSource("dataCore", &trace)
	defer core.close()
	ctrl := newFakeWebControllerSource("dataCtrl", &trace)
	defer ctrl.close()

	ctrl.onGetCore = func() comObject {
		core.obj().call(unknownAddRef)
		return core.obj()
	}

	p := &plat{}
	p.webView.environment = 0x100
	p.webView.clearing = make(map[*webDataClear]struct{})
	r := &webDataClear{p: p, environment: 0x100, controller: ctrl.obj()}
	p.webView.clearing[r] = struct{}{}

	// Retiring the clear request during add_ProcessFailed must immediately unbind
	// the new subscription and return errWebTerminated.
	core.onAdd = func(int, comObject) uint32 {
		delete(p.webView.clearing, r)
		return 0
	}
	if err := r.clearData(); !errors.Is(err, errWebTerminated) || len(core.removed) != 1 || r.failedSub.handler != 0 {
		t.Fatalf("clearData reentrant retire: err=%v removed=%v failedSub=%+v", err, core.removed, r.failedSub)
	}
	// Finish releases retained core and controller in order.
	p.webView.clearing[r] = struct{}{}
	trace = nil
	r.finish(errWebTerminated)
	closeIdx := slices.Index(trace, "dataCtrl:close")
	coreRelIdx := slices.Index(trace, "dataCore:release")
	ctrlRelIdx := slices.Index(trace, "dataCtrl:release")
	if closeIdx < 0 || coreRelIdx <= closeIdx || ctrlRelIdx <= coreRelIdx {
		t.Fatalf("webDataClear finish order invalid: trace=%v", trace)
	}

	// Late ProcessFailed(kind=0) after invalidation resets r.environment must not
	// call webBrowserExited on a reused environment address belonging to a newer clear.
	core2 := newFakeWebCoreSource("dataCore2", nil)
	defer core2.close()
	ctrl2 := newFakeWebControllerSource("dataCtrl2", nil)
	defer ctrl2.close()
	ctrl2.onGetCore = func() comObject {
		core2.obj().call(unknownAddRef)
		return core2.obj()
	}
	var captured comObject
	core2.onAdd = func(method int, handler comObject) uint32 {
		if method == webAddProcessFailed {
			handler.call(unknownAddRef)
			captured = handler
		}
		return 0
	}
	const reusedEnv = comObject(0x200)
	p.webView.environment = reusedEnv
	stale := &webDataClear{p: p, environment: reusedEnv, controller: ctrl2.obj()}
	p.webView.clearing[stale] = struct{}{}
	_ = stale.clearData() // returns ErrUnsupported on fake core without ICoreWebView2_13
	if captured == 0 {
		t.Fatal("failedHandler was not captured from add_ProcessFailed")
	}
	defer captured.release()

	p.invalidateWebDataClears(reusedEnv)
	if stale.environment != 0 {
		t.Fatalf("invalidateWebDataClears did not reset stale.environment: %#x", stale.environment)
	}
	// Simulate a brand-new environment reusing the same COM address and a live clear request.
	p.webView.environment = reusedEnv
	newer := &webDataClear{p: p, environment: reusedEnv}
	p.webView.clearing[newer] = struct{}{}

	args := newFakeWebArgs()
	defer args.close()
	args.u32[webProcessFailedKind] = 0 // BROWSER_PROCESS_EXITED
	captured.call(3, 0, uintptr(unsafe.Pointer(args)))

	if _, live := p.webView.clearing[newer]; !live || p.webView.environment != reusedEnv {
		t.Fatalf("stale failedHandler killed reused environment: env=%#x newerLive=%v", p.webView.environment, live)
	}
	// Reset captured handler before drainWin32Posted runs stale.finish, which releases core2/ctrl2.
	drainWin32Posted(p)
	delete(p.webView.clearing, newer)
	p.webView.environment = 0
}
