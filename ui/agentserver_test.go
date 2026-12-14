package ui

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"net"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/linuxsong/ambi/agent"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/scene"
	"github.com/linuxsong/ambi/internal/text"
)

var (
	agentTestReadAct      = NewAction("agentservertest.read", Read)
	agentTestInteractAct  = NewAction("agentservertest.interact", Interact)
	agentTestMutateAct    = NewAction("agentservertest.mutate", Mutate)
	agentTestSensitiveAct = NewAction("agentservertest.sensitive", Sensitive)
	agentTestIntArgAct    = NewActionOf[int]("agentservertest.int_arg", Mutate)
	agentTestStrArgAct    = NewActionOf[string]("agentservertest.str_arg", Mutate)
	agentTestPtrArgAct    = NewActionOf[*int]("agentservertest.ptr_arg", Mutate)
)

type failAfterWriter struct {
	mu      sync.Mutex
	failErr error
}

func (w *failAfterWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return 0, w.failErr
}

type trackingPipeReader struct {
	*io.PipeReader
	closed atomic.Bool
}

func (r *trackingPipeReader) Close() error {
	r.closed.Store(true)
	return r.PipeReader.Close()
}

func TestAgentClientDisconnectTeardown(t *testing.T) {
	v := newView(func(cx *Cx) Element { return Div().Child(Button("b", "B")) })
	h := headless(t, v)

	// Warm up any background test pools before sampling baseline goroutines.
	cr0, sw0 := io.Pipe()
	sr0, cw0 := io.Pipe()
	h.app.serveAgent(sr0, sw0)
	c0 := agent.NewClient(cr0, cw0)
	if _, err := c0.Hello(agent.HelloParams{Client: "warmup"}); err != nil {
		t.Fatal(err)
	}
	cr0.Close()
	cw0.Close()
	waitUntil(t, 2*time.Second, func() bool {
		var sessions int
		h.app.mu.Lock()
		sessions = len(h.app.agentSessions)
		h.app.mu.Unlock()
		return sessions == 0
	})
	baseGoroutines := runtime.NumGoroutine()

	for i := range 25 {
		clientConn, serverConn := net.Pipe()
		h.app.serveAgentConn(serverConn)
		c := agent.NewClient(clientConn, clientConn)
		if _, err := c.Hello(agent.HelloParams{Client: fmt.Sprintf("short-%d", i)}); err != nil {
			t.Fatal(err)
		}
		obs, err := c.Observe(agent.ObserveParams{})
		if err != nil {
			t.Fatal(err)
		}

		waitErr := make(chan error, 1)
		go func() {
			_, err := c.Wait(agent.WaitParams{AfterRev: obs.Rev, TimeoutMS: 60000})
			waitErr <- err
		}()
		waitUntil(t, 2*time.Second, func() bool {
			var n int
			h.do(func() { n = len(h.w.waiters) })
			return n == 1
		})

		// Abruptly disconnect without waiting for the 60s Wait to resolve.
		clientConn.Close()
		if err := <-waitErr; err == nil {
			t.Fatal("wait succeeded after client disconnect")
		}
		waitUntil(t, 2*time.Second, func() bool {
			var waiters, sessions int
			h.do(func() { waiters = len(h.w.waiters) })
			h.app.mu.Lock()
			sessions = len(h.app.agentSessions)
			h.app.mu.Unlock()
			return waiters == 0 && sessions == 0
		})
	}

	// Goroutine count must not grow across 25 short-lived sessions.
	waitUntil(t, 2*time.Second, func() bool {
		return runtime.NumGoroutine() <= baseGoroutines+4
	})

	// Write failure must also tear down the session, close the reader, and clean waiters.
	pr, pw := io.Pipe()
	tr := &trackingPipeReader{PipeReader: pr}
	fw := &failAfterWriter{failErr: errors.New("broken pipe")}
	h.app.serveAgent(tr, fw)
	if _, err := fmt.Fprintln(pw, `{"id":1,"method":"hello","params":{}}`); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 2*time.Second, func() bool {
		var sessions int
		h.app.mu.Lock()
		sessions = len(h.app.agentSessions)
		h.app.mu.Unlock()
		return tr.closed.Load() && sessions == 0
	})
	pw.Close()
}

func TestAgentRequiresHelloBeforeAllMethods(t *testing.T) {
	v := newView(func(cx *Cx) Element {
		return Div().ID("root").
			On(agentTestReadAct.Handle(func(*Cx) error { return nil })).
			Child(Button("b", "B").OnClick(func(*Cx) {}))
	})
	h := headless(t, v)
	c := h.Agent()

	if _, err := c.Windows(); agent.ErrorCode(err) != agent.ErrDenied {
		t.Fatalf("windows before hello: %v", err)
	}
	if _, err := c.Observe(agent.ObserveParams{}); agent.ErrorCode(err) != agent.ErrDenied {
		t.Fatalf("observe before hello: %v", err)
	}
	if _, err := c.Screenshot(agent.ScreenshotParams{}); agent.ErrorCode(err) != agent.ErrDenied {
		t.Fatalf("screenshot before hello: %v", err)
	}
	if _, err := c.Wait(agent.WaitParams{TimeoutMS: 50}); agent.ErrorCode(err) != agent.ErrDenied {
		t.Fatalf("wait before hello: %v", err)
	}
	if _, err := c.Act(agent.ActParams{Rev: 1, Target: "root/b", Op: agent.OpActivate}); agent.ErrorCode(err) != agent.ErrDenied {
		t.Fatalf("act before hello: %v", err)
	}
	if _, err := c.Invoke(agent.InvokeParams{Action: agentTestReadAct.Name()}); agent.ErrorCode(err) != agent.ErrDenied {
		t.Fatalf("invoke before hello: %v", err)
	}
	var out any
	if err := c.Call("unknown_method", nil, &out); agent.ErrorCode(err) != agent.ErrDenied {
		t.Fatalf("unknown method before hello: %v", err)
	}

	if _, err := c.Hello(agent.HelloParams{Client: "after"}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Observe(agent.ObserveParams{}); err != nil {
		t.Fatalf("observe after hello: %v", err)
	}
}

func TestAgentOnceDoesNotWaitForBackgroundTasks(t *testing.T) {
	release := make(chan struct{})
	defer func() {
		select {
		case <-release:
		default:
			close(release)
		}
	}()
	selected := 0
	var taskStarted atomic.Bool
	v := newView(func(cx *Cx) Element {
		if !taskStarted.Swap(true) {
			cx.Handle().Go(func() func(*Cx) {
				<-release
				return nil
			})
		}
		return Div().ID("root").Child(
			List("list", Slice([]string{"a", "b"}, func(s string) string { return s }), func(_ *Cx, s string, _ int) Element {
				return Text(s)
			}).RowHeight(24).Height(80).Selected(selected).OnSelect(func(_ *Cx, i int) { selected = i }),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 300, Height: 200})
	defer h.Close()

	c := h.Agent()
	if _, err := c.Hello(agent.HelloParams{Client: "bg", Capabilities: []string{agent.CapInteract}}); err != nil {
		t.Fatal(err)
	}
	obs, err := c.Observe(agent.ObserveParams{})
	if err != nil {
		t.Fatal(err)
	}
	if !obs.Busy || obs.Tasks == 0 {
		t.Fatalf("expected busy window, got busy=%v tasks=%d", obs.Busy, obs.Tasks)
	}

	start := time.Now()
	res, err := c.Act(agent.ActParams{Rev: obs.Rev, Target: "root/list/b", Op: agent.OpSelect})
	if err != nil {
		t.Fatalf("act with background task failed: %v", err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("act waited %v for unrelated background task", elapsed)
	}
	if !res.OK || selected != 1 {
		t.Fatalf("act result = %+v, selected = %d", res, selected)
	}
	close(release)
}

func TestAgentOnceTimeoutDoesNotForgeReplay(t *testing.T) {
	origTimeout := agentActTimeout
	agentActTimeout = 30 * time.Millisecond
	defer func() { agentActTimeout = origTimeout }()

	fonts, err := text.NewFontSystem(text.Options{})
	if err != nil {
		t.Fatal(err)
	}
	app := newApp(nil, fonts)
	app.instantHeadless = true
	var clicks atomic.Int32
	v := newView(func(cx *Cx) Element {
		return Div().ID("root").Child(Button("b", fmt.Sprint(clicks.Load())).OnClick(func(*Cx) { clicks.Add(1) }))
	})
	w := app.openHeadless(WindowOptions{Width: 200, Height: 100}, v)
	w.produceFrame(true)

	var autoProduce atomic.Bool
	stop := make(chan struct{})
	loopDone := make(chan struct{})
	go func() {
		defer close(loopDone)
		for {
			select {
			case <-stop:
				return
			case <-app.wake:
			}
			for {
				app.mu.Lock()
				q := app.queue
				app.queue = nil
				app.mu.Unlock()
				if len(q) == 0 {
					break
				}
				for _, fn := range q {
					fn()
				}
				if autoProduce.Load() && w.needsFrame {
					w.produceFrame(true)
					w.resolveWaiters()
				}
			}
		}
	}()
	defer func() {
		app.closeAgentSessions()
		close(stop)
		<-loopDone
	}()

	cr, sw := io.Pipe()
	sr, cw := io.Pipe()
	app.serveAgent(sr, sw)
	c := agent.NewClient(cr, cw)
	defer func() {
		cr.Close()
		cw.Close()
	}()

	if _, err := c.Hello(agent.HelloParams{Client: "timeout", Capabilities: []string{agent.CapMutate}}); err != nil {
		t.Fatal(err)
	}
	obs, err := c.Observe(agent.ObserveParams{})
	if err != nil {
		t.Fatal(err)
	}

	// Hold frame production so the first act times out. Send a concurrent retry
	// with the same request_id to verify both receive ErrTimeout and nothing is replayed.
	var sess *agentSession
	app.mu.Lock()
	for s := range app.agentSessions {
		sess = s
	}
	app.mu.Unlock()

	err1 := make(chan error, 1)
	err2 := make(chan error, 1)
	go func() {
		_, err := c.Act(agent.ActParams{Rev: obs.Rev, Target: "root/b", Op: agent.OpActivate, RequestID: "r-timeout"})
		err1 <- err
	}()
	waitUntil(t, 2*time.Second, func() bool {
		ch := make(chan bool, 1)
		app.post(func() {
			_, ok := sess.pending["r-timeout"]
			ch <- ok
		})
		return <-ch
	})
	go func() {
		_, err := c.Act(agent.ActParams{Rev: obs.Rev, Target: "root/b", Op: agent.OpActivate, RequestID: "r-timeout"})
		err2 <- err
	}()

	if e1 := <-err1; agent.ErrorCode(e1) != agent.ErrTimeout {
		t.Fatalf("first attempt err = %v, want timeout", e1)
	}
	if e2 := <-err2; agent.ErrorCode(e2) != agent.ErrTimeout {
		t.Fatalf("concurrent retry err = %v, want timeout", e2)
	}
	if got := clicks.Load(); got != 1 {
		t.Fatalf("clicks after timed-out attempt = %d, want 1", got)
	}

	// Now allow frames to settle; retrying the same request_id with old obs.Rev
	// must flush the prior timed-out mutation (returning ErrStale rather than
	// replaying a forged OK result), and after re-observing it must run again.
	autoProduce.Store(true)
	if _, err := c.Act(agent.ActParams{Rev: obs.Rev, Target: "root/b", Op: agent.OpActivate, RequestID: "r-timeout"}); agent.ErrorCode(err) != agent.ErrStale {
		t.Fatalf("stale retry after timeout recovery: err=%v, want stale", err)
	}
	obs2, err := c.Observe(agent.ObserveParams{})
	if err != nil || obs2.Rev <= obs.Rev {
		t.Fatalf("observe after recovery: obs=%+v err=%v", obs2, err)
	}
	res, err := c.Act(agent.ActParams{Rev: obs2.Rev, Target: "root/b", Op: agent.OpActivate, RequestID: "r-timeout"})
	if err != nil || !res.OK || clicks.Load() != 2 {
		t.Fatalf("retry after recovery: res=%+v err=%v clicks=%d", res, err, clicks.Load())
	}
	// A subsequent retry hits the real settled replay entry.
	res2, err := c.Act(agent.ActParams{Rev: obs2.Rev, Target: "root/b", Op: agent.OpActivate, RequestID: "r-timeout"})
	if err != nil || !res2.OK || res2.Rev != res.Rev || clicks.Load() != 2 {
		t.Fatalf("settled replay: res=%+v err=%v clicks=%d", res2, err, clicks.Load())
	}
}

func TestAgentReplayBoundedWindowAndCoverage(t *testing.T) {
	// Direct cache unit checks for same-key update, cap/cap+1 eviction, and reset.
	cache := newAgentReplayCache(2)
	cache.put("a", agentReplayEntry{Response: agent.Response{ID: 1}})
	cache.put("a", agentReplayEntry{Response: agent.Response{ID: 10}}) // overwrite existing key
	if r, ok := cache.get("a"); !ok || r.ID != 10 {
		t.Fatalf("overwrite get(a) = %+v, %v", r, ok)
	}
	cache.put("b", agentReplayEntry{Response: agent.Response{ID: 2}})
	cache.put("c", agentReplayEntry{Response: agent.Response{ID: 3}}) // evicts "a"
	if _, ok := cache.get("a"); ok {
		t.Fatal("oldest key a was not evicted at cap+1")
	}
	if r, ok := cache.get("b"); !ok || r.ID != 2 {
		t.Fatalf("get(b) = %+v, %v", r, ok)
	}
	cache.reset()
	if _, ok := cache.get("b"); ok {
		t.Fatal("reset did not clear cache")
	}

	// End-to-end session replay window test at exact maxAgentReplay (2048) and 2049.
	runs := 0
	v := newView(func(cx *Cx) Element {
		return Div().ID("root").On(agentTestMutateAct.Handle(func(*Cx) error {
			runs++
			return nil
		}))
	})
	h := headless(t, v)
	c := h.Agent()
	if _, err := c.Hello(agent.HelloParams{Client: "replay-cap", Capabilities: []string{agent.CapMutate}}); err != nil {
		t.Fatal(err)
	}

	for i := range maxAgentReplay {
		if _, err := c.Invoke(agent.InvokeParams{Action: agentTestMutateAct.Name(), RequestID: fmt.Sprintf("k-%d", i)}); err != nil {
			t.Fatalf("invoke %d: %v", i, err)
		}
	}
	if runs != maxAgentReplay {
		t.Fatalf("runs = %d, want %d", runs, maxAgentReplay)
	}
	// At exact cap, both oldest (k-0) and newest (k-2047) are still cached.
	for _, id := range []string{"k-0", fmt.Sprintf("k-%d", maxAgentReplay-1)} {
		if _, err := c.Invoke(agent.InvokeParams{Action: agentTestMutateAct.Name(), RequestID: id}); err != nil {
			t.Fatalf("replay %s: %v", id, err)
		}
	}
	if runs != maxAgentReplay {
		t.Fatalf("runs after cap replay = %d, want %d", runs, maxAgentReplay)
	}

	// Pushing cap+1 evicts k-0 while keeping k-1..k-2048.
	if _, err := c.Invoke(agent.InvokeParams{Action: agentTestMutateAct.Name(), RequestID: fmt.Sprintf("k-%d", maxAgentReplay)}); err != nil {
		t.Fatal(err)
	}
	if runs != maxAgentReplay+1 {
		t.Fatalf("runs at cap+1 = %d, want %d", runs, maxAgentReplay+1)
	}
	for _, id := range []string{"k-1", fmt.Sprintf("k-%d", maxAgentReplay)} {
		if _, err := c.Invoke(agent.InvokeParams{Action: agentTestMutateAct.Name(), RequestID: id}); err != nil {
			t.Fatalf("replay %s after eviction: %v", id, err)
		}
	}
	if runs != maxAgentReplay+1 {
		t.Fatalf("k-1 or k-%d was unexpectedly evicted: runs=%d", maxAgentReplay, runs)
	}
	// k-0 was evicted so invoking with k-0 runs again.
	if _, err := c.Invoke(agent.InvokeParams{Action: agentTestMutateAct.Name(), RequestID: "k-0"}); err != nil {
		t.Fatal(err)
	}
	if runs != maxAgentReplay+2 {
		t.Fatalf("evicted k-0 did not re-run: runs=%d", runs)
	}
}

func TestAgentInvokePermissionsAndHiddenWindow(t *testing.T) {
	readRuns, interactRuns, mutateRuns := 0, 0, 0
	showModal := false
	v := newView(func(cx *Cx) Element {
		root := Div().ID("root").
			On(agentTestReadAct.Handle(func(*Cx) error { readRuns++; return nil })).
			On(agentTestInteractAct.Handle(func(*Cx) error { interactRuns++; return nil })).
			Child(Div().ID("item").Role(RoleButton).Focusable().
				On(agentTestMutateAct.Handle(func(*Cx) error { mutateRuns++; return nil })))
		if showModal {
			root.Child(Overlay("dlg").Child(Button("ok", "OK")))
		}
		return root
	})
	h := headless(t, v)
	c := h.Agent()
	if _, err := c.Hello(agent.HelloParams{Client: "perm", Capabilities: []string{agent.CapMutate}}); err != nil {
		t.Fatal(err)
	}

	// Hide window; default SetAgentHiddenWindowCapability is Read.
	h.do(func() { h.Window().Hide() })
	if _, err := c.Invoke(agent.InvokeParams{Action: agentTestReadAct.Name()}); err != nil || readRuns != 1 {
		t.Fatalf("read invoke on hidden window: err=%v runs=%d", err, readRuns)
	}
	for _, p := range []agent.InvokeParams{
		{Action: agentTestInteractAct.Name()},
		{Action: agentTestInteractAct.Name(), Target: "root/item"},
		{Action: agentTestMutateAct.Name(), Target: "root/item"},
	} {
		if _, err := c.Invoke(p); agent.ErrorCode(err) != agent.ErrDenied {
			t.Fatalf("hidden invoke %+v at Read cap: got %v, want denied", p, err)
		}
	}
	if interactRuns != 0 || mutateRuns != 0 {
		t.Fatalf("hidden invokes ran handlers: interact=%d mutate=%d", interactRuns, mutateRuns)
	}

	// Raise hidden window limit to Interact: Interact (with or without Target) works; Mutate is denied.
	h.Run(func(a *App) { a.SetAgentHiddenWindowCapability(Interact) })
	if _, err := c.Invoke(agent.InvokeParams{Action: agentTestInteractAct.Name(), Target: "root/item"}); err != nil || interactRuns != 1 {
		t.Fatalf("hidden invoke with target at Interact cap: err=%v runs=%d", err, interactRuns)
	}
	if _, err := c.Invoke(agent.InvokeParams{Action: agentTestMutateAct.Name(), Target: "root/item"}); agent.ErrorCode(err) != agent.ErrDenied || mutateRuns != 0 {
		t.Fatalf("hidden mutate invoke at Interact cap: err=%v runs=%d", err, mutateRuns)
	}

	// Show window with modal: invoking on target behind modal returns ErrDisabled.
	h.do(func() { h.Window().Activate(); showModal = true; h.w.invalidate(v) })
	h.Settle()
	if _, err := c.Invoke(agent.InvokeParams{Action: agentTestMutateAct.Name(), Target: "root/item"}); agent.ErrorCode(err) != agent.ErrDisabled || mutateRuns != 0 {
		t.Fatalf("invoke behind modal: err=%v runs=%d", err, mutateRuns)
	}
}

func TestAgentHelloActionsFilteredByGrantedCapability(t *testing.T) {
	h := headless(t, emptyView())
	h.Run(func(a *App) {
		a.SetAgentCapability(Sensitive)
		a.RegisterActions(agentTestReadAct, agentTestInteractAct, agentTestMutateAct, agentTestSensitiveAct)
	})

	hasAction := func(list []agent.ActionInfo, name string) bool {
		return slices.ContainsFunc(list, func(a agent.ActionInfo) bool { return a.Name == name })
	}

	for _, tc := range []struct {
		req     string
		want    []string
		forbids []string
	}{
		{
			req:     agent.CapRead,
			want:    []string{agentTestReadAct.Name()},
			forbids: []string{agentTestInteractAct.Name(), agentTestMutateAct.Name(), agentTestSensitiveAct.Name()},
		},
		{
			req:     agent.CapInteract,
			want:    []string{agentTestReadAct.Name(), agentTestInteractAct.Name()},
			forbids: []string{agentTestMutateAct.Name(), agentTestSensitiveAct.Name()},
		},
		{
			req:     agent.CapMutate,
			want:    []string{agentTestReadAct.Name(), agentTestInteractAct.Name(), agentTestMutateAct.Name()},
			forbids: []string{agentTestSensitiveAct.Name()},
		},
		{
			req:  agent.CapSensitive,
			want: []string{agentTestReadAct.Name(), agentTestInteractAct.Name(), agentTestMutateAct.Name(), agentTestSensitiveAct.Name()},
		},
	} {
		c := h.Agent()
		res, err := c.Hello(agent.HelloParams{Client: "cap-" + tc.req, Capabilities: []string{tc.req}})
		if err != nil {
			t.Fatal(err)
		}
		for _, w := range tc.want {
			if !hasAction(res.Actions, w) {
				t.Errorf("%s: missing expected action %q", tc.req, w)
			}
		}
		for _, f := range tc.forbids {
			if hasAction(res.Actions, f) {
				t.Errorf("%s: leaked higher-capability action %q", tc.req, f)
			}
		}
	}
}

func TestActionOfRejectsNilAndNullArgs(t *testing.T) {
	intRuns, strRuns, ptrRuns := 0, 0, 0
	var lastPtr *int

	intHandler := agentTestIntArgAct.Handle(func(_ *Cx, v int) error {
		intRuns++
		return nil
	})
	strHandler := agentTestStrArgAct.Handle(func(_ *Cx, v string) error {
		strRuns++
		return nil
	})
	ptrHandler := agentTestPtrArgAct.Handle(func(_ *Cx, v *int) error {
		ptrRuns++
		lastPtr = v
		return nil
	})

	// Direct nil / empty / non-nullable null arguments must fail without calling fn.
	for _, err := range []error{
		intHandler.run(nil, nil),
		intHandler.run(nil, json.RawMessage("")),
		intHandler.run(nil, json.RawMessage("null")),
		strHandler.run(nil, nil),
		strHandler.run(nil, json.RawMessage("  ")),
		strHandler.run(nil, json.RawMessage("null")),
	} {
		if !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("expected ErrInvalidInput, got %v", err)
		}
	}
	if err := intHandler.run(nil, "wrong-type"); err == nil {
		t.Fatal("wrong Go type accepted")
	}
	if err := intHandler.run(nil, json.RawMessage(`"not-an-int"`)); err == nil {
		t.Fatal("bad JSON accepted")
	}
	if intRuns != 0 || strRuns != 0 {
		t.Fatalf("handler ran on missing/invalid args: int=%d str=%d", intRuns, strRuns)
	}

	// Nullable *T still rejects nil/empty arg, but allows explicit JSON null and valid values.
	if err := ptrHandler.run(nil, nil); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("nil arg on pointer action: %v", err)
	}
	if err := ptrHandler.run(nil, json.RawMessage("null")); err != nil || ptrRuns != 1 || lastPtr != nil {
		t.Fatalf("explicit null on pointer action: err=%v runs=%d ptr=%v", err, ptrRuns, lastPtr)
	}

	// Headless Dispatch with rawCall{arg: nil} must not trigger OnError or call fn.
	v := newView(func(cx *Cx) Element {
		return Div().ID("root").On(intHandler).On(strHandler).On(ptrHandler)
	})
	h := headless(t, v)
	if err := h.Dispatch(rawCall{meta: agentTestIntArgAct.meta}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("Dispatch missing arg: %v", err)
	}
	if err := h.Dispatch(agentTestIntArgAct.With(7)); err != nil || intRuns != 1 {
		t.Fatalf("Dispatch typed arg: err=%v runs=%d", err, intRuns)
	}
	noErrors(t, h)

	// Agent Invoke without arg, with null, or wrong JSON type must return ErrBadRequest.
	c := h.Agent()
	if _, err := c.Hello(agent.HelloParams{Client: "args", Capabilities: []string{agent.CapMutate}}); err != nil {
		t.Fatal(err)
	}
	for _, arg := range []json.RawMessage{nil, json.RawMessage("null"), json.RawMessage(`"bad"`)} {
		_, err := c.Invoke(agent.InvokeParams{Action: agentTestIntArgAct.Name(), Arg: arg})
		if agent.ErrorCode(err) != agent.ErrBadRequest {
			t.Fatalf("invoke int action with %q: got %v, want bad_request", bytes.TrimSpace(arg), err)
		}
	}
	h.do(func() {
		s := &agentSession{app: h.app, granted: Mutate, hello: true, replay: newAgentReplayCache(maxAgentReplay)}
		if _, e := s.invoke(h.w, agent.InvokeParams{Action: agentTestIntArgAct.Name(), Arg: json.RawMessage("   ")}); e == nil || e.Code != agent.ErrBadRequest {
			t.Fatalf("invoke with whitespace arg: got %+v, want bad_request", e)
		}
	})
	if intRuns != 1 {
		t.Fatalf("int handler ran on invalid Agent invokes: runs=%d", intRuns)
	}
	if _, err := c.Invoke(agent.InvokeParams{Action: agentTestIntArgAct.Name(), Arg: json.RawMessage(`42`)}); err != nil || intRuns != 2 {
		t.Fatalf("invoke int action with valid arg: err=%v runs=%d", err, intRuns)
	}
	noErrors(t, h)
}

func TestAgentWindowsQueryWithoutReHello(t *testing.T) {
	var secondWin *Window
	var tray *Tray
	v := newView(func(cx *Cx) Element {
		return Div().ID("root").
			On(agentTestInteractAct.Handle(func(*Cx) error { return nil })).
			On(agentTestMutateAct.Handle(func(*Cx) error { return nil }))
	})
	h := headless(t, v)
	h.Run(func(a *App) {
		a.SetQuitOnLastWindowClosed(false)
		var err error
		tray, err = a.NewTray(TrayOptions{
			Icon:  trayIcon(),
			Panel: &TrayPanelOptions{Root: emptyView()},
		})
		if err != nil {
			t.Fatal(err)
		}
	})

	c := h.Agent()
	defer c.Close()
	hello, err := c.Hello(agent.HelloParams{Client: "win-query", Capabilities: []string{agent.CapInteract}})
	if err != nil || len(hello.Windows) != 1 || hello.Windows[0].Hidden {
		t.Fatalf("initial hello windows: %+v, err=%v", hello.Windows, err)
	}

	ws, err := c.Windows()
	if err != nil || len(ws) != 1 || ws[0].ID != hello.Windows[0].ID {
		t.Fatalf("initial windows() = %+v, err=%v", ws, err)
	}

	// Dynamically open a second window, hide the first, and open a tray panel.
	v2 := newView(func(cx *Cx) Element {
		return Div().ID("root2").
			On(agentTestInteractAct.Handle(func(*Cx) error { return nil })).
			On(agentTestMutateAct.Handle(func(*Cx) error { return nil }))
	})
	h.Run(func(a *App) {
		h.Window().Hide()
		secondWin = a.OpenWindow(WindowOptions{Title: "Second"}, v2)
		tray.OpenPanel()
	})

	ws2, err := c.Windows()
	if err != nil || len(ws2) != 3 {
		t.Fatalf("windows() after dynamic changes = %+v, err=%v", ws2, err)
	}
	if !ws2[0].Hidden || ws2[1].Title != "Second" || ws2[2].Kind != agent.WindowKindTrayPanel || ws2[2].Hidden {
		t.Fatalf("unexpected windows() state: %+v", ws2)
	}

	// Session capability (CapInteract) must remain preserved without re-hello.
	if _, err := c.Invoke(agent.InvokeParams{Window: ws2[1].ID, Action: agentTestInteractAct.Name()}); err != nil {
		t.Fatalf("interact invoke after windows(): %v", err)
	}
	if _, err := c.Invoke(agent.InvokeParams{Window: ws2[1].ID, Action: agentTestMutateAct.Name()}); agent.ErrorCode(err) != agent.ErrDenied {
		t.Fatalf("mutate invoke should still be denied after windows(): %v", err)
	}

	// Close second window and hide tray panel; windows() reflects updates immediately.
	h.Run(func(a *App) {
		secondWin.Close()
		tray.ClosePanel()
	})
	ws3, err := c.Windows()
	if err != nil || len(ws3) != 2 || !ws3[1].Hidden || ws3[1].Kind != agent.WindowKindTrayPanel {
		t.Fatalf("windows() after closing second and hiding panel: %+v, err=%v", ws3, err)
	}
}

func waitUntil(t *testing.T, d time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(d)
	for {
		if cond() {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("condition not met within %v", d)
		}
		time.Sleep(time.Millisecond)
	}
}

func startPausedAgentHarness(t *testing.T, view func(*Cx) Element) (*App, *windowRuntime, *agent.Client, *atomic.Bool, *agentSession) {
	t.Helper()
	fonts, err := text.NewFontSystem(text.Options{})
	if err != nil {
		t.Fatal(err)
	}
	app := newApp(nil, fonts)
	app.instantHeadless = true
	w := app.openHeadless(WindowOptions{Width: 200, Height: 120}, newView(view))
	w.produceFrame(true)

	var autoProduce atomic.Bool
	stop := make(chan struct{})
	loopDone := make(chan struct{})
	go func() {
		defer close(loopDone)
		for {
			select {
			case <-stop:
				return
			case <-app.wake:
			}
			for {
				app.mu.Lock()
				q := app.queue
				app.queue = nil
				app.mu.Unlock()
				if len(q) == 0 {
					break
				}
				for _, fn := range q {
					fn()
				}
				if autoProduce.Load() && w.needsFrame {
					w.produceFrame(true)
					w.resolveWaiters()
				}
			}
		}
	}()

	cr, sw := io.Pipe()
	sr, cw := io.Pipe()
	app.serveAgent(sr, sw)
	c := agent.NewClient(cr, cw)
	t.Cleanup(func() {
		cr.Close()
		cw.Close()
		app.closeAgentSessions()
		close(stop)
		<-loopDone
	})
	if _, err := c.Hello(agent.HelloParams{Client: "harness", Capabilities: []string{agent.CapMutate}}); err != nil {
		t.Fatal(err)
	}
	var sess *agentSession
	app.mu.Lock()
	for s := range app.agentSessions {
		sess = s
	}
	app.mu.Unlock()
	return app, w, c, &autoProduce, sess
}

func TestAgentDiscreteFlushObserveAndScreenshot(t *testing.T) {
	state := 0
	app, w, c, _, _ := startPausedAgentHarness(t, func(*Cx) Element {
		bg := RGB(0xff0000)
		label := "red"
		if state > 0 {
			bg = RGB(0x0000ff)
			label = "blue"
		}
		return Div().ID("root").Width(200).Height(120).Background(bg).Child(
			Button("b", label).OnClick(func(*Cx) { state++ }),
		)
	})
	rev0 := w.semRev

	// Queue an uncommitted discrete key that switches red -> blue without producing a frame.
	done := make(chan struct{})
	app.post(func() {
		w.setFocus("root/b", true)
		if !w.key(platform.KeyEvent{Down: true, Key: "enter"}) {
			t.Error("enter key not handled")
		}
		if !w.discreteInputPending || w.semRev != rev0 {
			t.Errorf("before observe: pending=%v rev=%d->%d", w.discreteInputPending, rev0, w.semRev)
		}
		close(done)
	})
	<-done

	obs, err := c.Observe(agent.ObserveParams{})
	if err != nil {
		t.Fatal(err)
	}
	if obs.Rev <= rev0 {
		t.Fatalf("Observe did not flush discrete input: rev %d -> %d", rev0, obs.Rev)
	}
	if btn := obs.Tree.Find("root/b"); btn == nil || btn.Label != "blue" {
		t.Fatalf("Observe tree not updated after flush: %+v", btn)
	}
	checkCleared := make(chan bool, 1)
	app.post(func() { checkCleared <- w.discreteInputPending })
	if <-checkCleared {
		t.Fatal("Observe re-armed discreteInputPending")
	}
}

type agentScreenshotExec struct {
	observingExecutor
}

func (agentScreenshotExec) renderScreenshot(_ *windowRuntime, sc *scene.Scene, done func(*image.RGBA, error)) {
	img := image.NewRGBA(image.Rect(0, 0, max(1, sc.Width), max(1, sc.Height)))
	if len(sc.Quads) > 0 {
		fill := sc.Quads[0].Fill
		c := color.RGBA{
			R: uint8(clampf(fill.R, 0, 1) * 255),
			G: uint8(clampf(fill.G, 0, 1) * 255),
			B: uint8(clampf(fill.B, 0, 1) * 255),
			A: uint8(clampf(fill.A, 0, 1) * 255),
		}
		for y := 0; y < img.Bounds().Dy(); y++ {
			for x := 0; x < img.Bounds().Dx(); x++ {
				img.SetRGBA(x, y, c)
			}
		}
	}
	done(img, nil)
}

func TestAgentDiscreteFlushScreenshotAndMidFlushClose(t *testing.T) {
	step := 0
	app, w, c, _, sess := startPausedAgentHarness(t, func(*Cx) Element {
		switch step {
		case 0:
			return Div().ID("root").Width(200).Height(120).Background(RGB(0xff0000)).Child(
				Button("b", "step0").OnClick(func(*Cx) { step = 1 }),
			)
		case 1:
			return Div().ID("root").Width(200).Height(120).Background(RGB(0x00ff00)).Child(
				Button("b", "step1").OnClick(func(*Cx) { step = 2 }),
			)
		default:
			// Force buildFrame error during flush so OnError closes the window.
			return Div().ID("root").Child(Div().ID("dup"), Div().ID("dup"))
		}
	})

	// 1. Trigger step 0 -> 1 via discrete key without presenting a frame, then Screenshot.
	var rev0 uint64
	synced := make(chan struct{})
	app.post(func() {
		app.executor = agentScreenshotExec{}
		rev0 = w.semRev
		w.setFocus("root/b", true)
		w.key(platform.KeyEvent{Down: true, Key: "enter"})
		close(synced)
	})
	<-synced

	shot, err := c.Screenshot(agent.ScreenshotParams{})
	if err != nil {
		t.Fatal(err)
	}
	if shot.Rev <= rev0 {
		t.Fatalf("Screenshot rev did not advance across flush: %d -> %d", rev0, shot.Rev)
	}
	img, err := png.Decode(bytes.NewReader(shot.PNG))
	if err != nil {
		t.Fatal(err)
	}
	r, g, b, _ := img.At(180, 100).RGBA()
	if r > 0 || g == 0 || b > 0 {
		t.Fatalf("Screenshot pixels = (%d,%d,%d), want green after flush", r, g, b)
	}

	// 2. If flush closes the window (build failure -> OnError -> w.closeRuntime), observe & screenshot must return ErrNotFound.
	app.OnError(func(error) {
		w.closeRuntime()
	})
	var obsResps, shotResps, closedShotResps []agent.Response
	closedDone := make(chan struct{})
	app.post(func() {
		app.SetQuitOnLastWindowClosed(false)
		w.setFocus("root/b", true)
		w.key(platform.KeyEvent{Down: true, Key: "enter"}) // step = 2 (will fail build + close window during flush)

		var out []agent.Response
		oldOut := sess.out
		sess.out = func(resp agent.Response) { out = append(out, resp) }
		sess.handle(agent.Request{ID: 101, Method: "observe"})
		obsResps = slices.Clone(out)
		out = nil
		// Window is now closed even though w.presented != nil: screenshot must also return ErrNotFound.
		pWin, _ := json.Marshal(agent.ScreenshotParams{Window: w.id})
		sess.handle(agent.Request{ID: 102, Method: "screenshot", Params: pWin})
		closedShotResps = slices.Clone(out)
		out = nil

		// Also verify mid-flush close triggered inside screenshot itself.
		step = 0
		w2 := app.openHeadless(WindowOptions{Width: 200, Height: 120}, newView(func(*Cx) Element {
			if step == 0 {
				return Div().ID("root").Child(Button("b2", "step0").OnClick(func(*Cx) { step = 1 }))
			}
			return Div().ID("root").Child(Div().ID("dup"), Div().ID("dup"))
		}))
		w2.produceFrame(true)
		app.OnError(func(error) { w2.closeRuntime() })
		w2.setFocus("root/b2", true)
		w2.key(platform.KeyEvent{Down: true, Key: "enter"}) // step = 1 -> next flush closes w2
		pWin2, _ := json.Marshal(agent.ScreenshotParams{Window: w2.id})
		sess.handle(agent.Request{ID: 103, Method: "screenshot", Params: pWin2})
		shotResps = slices.Clone(out)
		sess.out = oldOut
		close(closedDone)
	})
	<-closedDone
	if len(obsResps) != 1 || obsResps[0].Error == nil || obsResps[0].Error.Code != agent.ErrNotFound {
		t.Fatalf("observe when flush closes window = %+v, want ErrNotFound", obsResps)
	}
	if len(closedShotResps) != 1 || closedShotResps[0].Error == nil || closedShotResps[0].Error.Code != agent.ErrNotFound {
		t.Fatalf("screenshot on closed window = %+v, want ErrNotFound", closedShotResps)
	}
	if len(shotResps) != 1 || shotResps[0].Error == nil || shotResps[0].Error.Code != agent.ErrNotFound {
		t.Fatalf("screenshot when flush closes window = %+v, want ErrNotFound", shotResps)
	}
}

func TestAgentInvokeDynamicActionAndPermissions(t *testing.T) {
	dynAct := NewAction("agentservertest.dynamic", Mutate)
	showPanel := false
	dynRuns := 0

	h := headless(t, newView(func(*Cx) Element {
		col := Div().ID("root").Column().Child(
			Button("open", "Open").OnClick(func(*Cx) { showPanel = true }),
			Button("mut", "Mutate").OnClick(func(*Cx) {}),
			Button("dis", "Disabled").Disabled(true).OnClick(func(*Cx) {}),
		)
		if showPanel {
			col = col.On(dynAct.Handle(func(*Cx) error {
				dynRuns++
				return nil
			}))
		}
		return col
	}))

	h.do(func() {
		w := h.w
		// 1. ValidateAct (92-2B): same-window disabled precedes actNodeCap (ErrDisabled);
		// enabled insufficient-cap target returns ErrDenied; ErrNotFound precedes actMinCap.
		interactSess := &agentSession{app: h.app, granted: Interact, hello: true}
		if _, err := interactSess.act(w, agent.ActParams{Rev: w.semRev, Target: "root/dis", Op: agent.OpActivate}); err == nil || err.Code != agent.ErrDisabled {
			t.Fatalf("unauthorized activate on disabled Mutate button = %v, want ErrDisabled", err)
		}
		if _, err := interactSess.act(w, agent.ActParams{Rev: w.semRev, Target: "root/mut", Op: agent.OpActivate}); err == nil || err.Code != agent.ErrDenied {
			t.Fatalf("unauthorized activate on enabled Mutate button = %v, want ErrDenied", err)
		}
		if _, err := interactSess.act(w, agent.ActParams{Rev: w.semRev, Target: "root/missing", Op: agent.OpSetValue, Value: []byte(`"x"`)}); err == nil || err.Code != agent.ErrNotFound {
			t.Fatalf("OpSetValue on missing target with Interact cap = %v, want ErrNotFound", err)
		}

		// 2. Trigger Open so next flush mounts dynAct (currently lookupAction == nil).
		sendDiscreteClick(w, elementCenter(t, w, "root/open"))
		if h.app.lookupAction(dynAct.Name()) != nil {
			t.Fatal("dynamic action already registered before flush")
		}
		revBefore := w.semRev

		// Both same-window ErrDisabled and ErrDenied precede flush (0 unauthorized state flush).
		if _, err := interactSess.act(w, agent.ActParams{Rev: revBefore, Target: "root/dis", Op: agent.OpActivate}); err == nil || err.Code != agent.ErrDisabled {
			t.Fatalf("pending-flush disabled Mutate button = %v, want ErrDisabled", err)
		}
		if _, err := interactSess.act(w, agent.ActParams{Rev: revBefore, Target: "root/mut", Op: agent.OpActivate}); err == nil || err.Code != agent.ErrDenied {
			t.Fatalf("pending-flush enabled Mutate button = %v, want ErrDenied", err)
		}
		// Static op validation (ErrBadRequest) also precedes flush, while actNodeCap ErrDenied precedes ErrBadRequest.
		mutateSessPre := &agentSession{app: h.app, granted: Mutate, hello: true}
		for _, bad := range []agent.ActParams{
			{Rev: revBefore, Target: "root/mut", Op: agent.OpToggle},
			{Rev: revBefore, Target: "root/mut", Op: "bogus"},
			{Rev: revBefore, Target: "root/mut", Op: agent.OpContextMenu},
			{Rev: revBefore, Target: "root/mut", Op: agent.OpSetValue, Value: []byte(`"x"`)},
		} {
			if _, err := mutateSessPre.act(w, bad); err == nil || err.Code != agent.ErrBadRequest {
				t.Fatalf("pre-flush static check op=%q = %v, want ErrBadRequest", bad.Op, err)
			}
		}
		if _, err := interactSess.act(w, agent.ActParams{Rev: revBefore, Target: "root/mut", Op: agent.OpSetValue, Value: []byte(`"x"`)}); err == nil || err.Code != agent.ErrDenied {
			t.Fatalf("Interact OpSetValue on non-value Mutate button = %v, want ErrDenied", err)
		}
		if w.semRev != revBefore || h.app.lookupAction(dynAct.Name()) != nil {
			t.Fatal("same-window pre-flush error triggered unauthorized flush")
		}

		// Unauthenticated session calling unregistered dynamic action must get ErrDenied without flushing.
		noHello := &agentSession{app: h.app, granted: Read, hello: false}
		if _, err := noHello.invoke(w, agent.InvokeParams{Action: dynAct.Name()}); err == nil || err.Code != agent.ErrDenied {
			t.Fatalf("unauthenticated invoke dynamic = %v, want ErrDenied", err)
		}
		if w.semRev != revBefore {
			t.Fatal("unauthenticated invoke triggered flush")
		}

		// Interact-only session flushes to discover dynAct, then fails requireOn(Mutate) with ErrDenied.
		if _, err := interactSess.invoke(w, agent.InvokeParams{Action: dynAct.Name()}); err == nil || err.Code != agent.ErrDenied {
			t.Fatalf("Interact session invoke Mutate dynamic = %v, want ErrDenied", err)
		}
		if dynRuns != 0 || w.semRev == revBefore {
			t.Fatalf("post-flush permission check: dynRuns=%d rev=%d->%d", dynRuns, revBefore, w.semRev)
		}

		// Re-queue Open via fresh view state or reset and test Mutate success across flush!
	})

	// Fresh window verifying Mutate session invokes dynamic action mounted during entry flush.
	showPanel = false
	dynRuns = 0
	h2 := headless(t, newView(func(*Cx) Element {
		col := Div().ID("root").Column().Child(
			Button("open", "Open").OnClick(func(*Cx) { showPanel = true }),
		)
		if showPanel {
			col = col.On(dynAct.Handle(func(*Cx) error {
				dynRuns++
				return nil
			}))
		}
		return col
	}))
	h2.do(func() {
		w := h2.w
		sendDiscreteClick(w, elementCenter(t, w, "root/open"))
		mutateSess := &agentSession{app: h2.app, granted: Mutate, hello: true}
		if _, err := mutateSess.invoke(w, agent.InvokeParams{Action: dynAct.Name()}); err != nil {
			t.Fatalf("Mutate invoke dynamic across flush failed: %v", err)
		}
		if dynRuns != 1 {
			t.Fatalf("dynRuns = %d, want 1", dynRuns)
		}
	})
	noErrors(t, h2)
	noErrors(t, h)

	// Cross-window modalBlock maintains ErrDenied priority over ErrDisabled without flushing.
	h3 := headless(t, newView(func(*Cx) Element {
		return Div().ID("root").Column().Child(
			Button("mut", "Mutate").OnClick(func(*Cx) {}),
			Button("dis", "Disabled").Disabled(true).OnClick(func(*Cx) {}),
		)
	}))
	var modalChild *Window
	h3.Run(func(a *App) {
		modalChild = a.OpenWindow(WindowOptions{
			Title: "Modal", Parent: h3.Window(), Kind: WindowKindDialog, Modal: WindowModalityWindow,
		}, newView(func(*Cx) Element { return Div() }))
	})
	h3.do(func() {
		w := h3.w
		interactSess := &agentSession{app: h3.app, granted: Interact, hello: true}
		mutateSess := &agentSession{app: h3.app, granted: Mutate, hello: true}
		for _, target := range []string{"root/mut", "root/dis"} {
			if _, err := interactSess.act(w, agent.ActParams{Rev: w.semRev, Target: target, Op: agent.OpActivate}); err == nil || err.Code != agent.ErrDenied {
				t.Fatalf("cross-window modal interact act on %s = %v, want ErrDenied", target, err)
			}
		}
		if _, err := mutateSess.act(w, agent.ActParams{Rev: w.semRev, Target: "root/mut", Op: agent.OpActivate}); err == nil || err.Code != agent.ErrDisabled {
			t.Fatalf("cross-window modal mutate act = %v, want ErrDisabled", err)
		}
	})
	if modalChild != nil {
		modalChild.Close()
	}
	noErrors(t, h3)

	// P2 #3: ReadOnly ColorPicker bars (valueActions{set: nil}) reject OpSetValue with ErrBadRequest before flushing.
	cpLabel := "before"
	hcp := headless(t, newView(func(*Cx) Element {
		return Div().ID("root").Column().Child(
			Text(cpLabel).ID("lbl"),
			Button("bump", "Bump").OnClick(func(*Cx) { cpLabel = "after" }),
			ColorPicker("cp", RGB(0xff0000)).ReadOnly(true).Alpha(true),
		)
	}))
	hcp.do(func() {
		w := hcp.w
		sendDiscreteClick(w, elementCenter(t, w, "root/bump"))
		rev0 := w.semRev
		mutateSess := &agentSession{app: hcp.app, granted: Mutate, hello: true}
		for _, barID := range []string{"root/cp/hue", "root/cp/alpha"} {
			if _, err := mutateSess.act(w, agent.ActParams{Rev: rev0, Target: barID, Op: agent.OpSetValue, Value: []byte(`"180"`)}); err == nil || err.Code != agent.ErrBadRequest {
				t.Fatalf("readOnly %s OpSetValue = %v, want ErrBadRequest", barID, err)
			}
		}
		if lbl := w.presented.byID.get("root/lbl"); w.semRev != rev0 || lbl == nil || lbl.text != "before" {
			t.Fatalf("readOnly ColorPicker OpSetValue flushed unexpectedly: rev %d->%d lbl=%+v", rev0, w.semRev, lbl)
		}
	})
	noErrors(t, hcp)
}

func TestAgentOnceNextGenAndConcurrentReplayAcrossFlush(t *testing.T) {
	origTimeout := agentActTimeout
	agentActTimeout = 2 * time.Second
	defer func() { agentActTimeout = origTimeout }()

	// Unsemantic padding change via discrete click bumps w.gen on flush while keeping w.semRev identical.
	pad := float32(0)
	var actCount, invCount atomic.Int32
	invAct := NewAction("agentservertest.nextgen.invoke", Mutate)

	app, w, c, autoProduce, sess := startPausedAgentHarness(t, func(*Cx) Element {
		return Div().ID("root").Padding(pad).Child(
			Button("pad", "Pad").OnClick(func(*Cx) { pad += 4 }),
			Button("target", "Go").OnClick(func(*Cx) { actCount.Add(1) }),
			Div().ID("actHost").On(invAct.Handle(func(*Cx) error {
				invCount.Add(1)
				return nil
			})),
		)
	})

	// 1. Trigger non-semantic discrete click (w.needsFrame = true, discreteInputPending = true), keep autoProduce=false.
	var startGen uint64
	var obsRev uint64
	synced := make(chan struct{})
	app.post(func() {
		// Commit initial focus first so the subsequent padding change preserves semHash.
		w.setFocus("root/pad", true)
		w.produceFrame(true)
		startGen = w.gen
		obsRev = w.semRev
		w.key(platform.KeyEvent{Down: true, Key: "enter"})
		close(synced)
	})
	<-synced

	type resErr struct {
		res agent.ActResult
		err error
	}
	ch1 := make(chan resErr, 1)
	ch2 := make(chan resErr, 1)
	go func() {
		res, err := c.Act(agent.ActParams{Rev: obsRev, Target: "root/target", Op: agent.OpActivate, RequestID: "conc-act"})
		ch1 <- resErr{res, err}
	}()
	waitUntil(t, time.Second, func() bool {
		ch := make(chan bool, 1)
		app.post(func() {
			_, pending := sess.pending["conc-act"]
			ch <- pending
		})
		return <-ch
	})
	go func() {
		res, err := c.Act(agent.ActParams{Rev: obsRev, Target: "root/target", Op: agent.OpActivate, RequestID: "conc-act"})
		ch2 <- resErr{res, err}
	}()
	waitUntil(t, time.Second, func() bool {
		ch := make(chan int, 1)
		app.post(func() { ch <- len(sess.pending["conc-act"].retries) })
		return <-ch == 1
	})

	// Verify entry flush bumped w.gen (startGen+1), yet neither caller woke early!
	genCh := make(chan uint64, 1)
	app.post(func() { genCh <- w.gen })
	if gotGen := <-genCh; gotGen != startGen+1 {
		t.Fatalf("entry flush gen = %d, want %d", gotGen, startGen+1)
	}
	select {
	case r := <-ch1:
		t.Fatalf("first Act woke up before result frame (nextGen race): %+v", r)
	case r := <-ch2:
		t.Fatalf("concurrent Act woke up before result frame: %+v", r)
	case <-time.After(30 * time.Millisecond):
	}

	// Produce the result frame; both must receive the same settled response with actCount==1.
	autoProduce.Store(true)
	app.post(func() {})
	r1, r2 := <-ch1, <-ch2
	if r1.err != nil || r2.err != nil || !r1.res.OK || !r2.res.OK || r1.res.Rev != r2.res.Rev || actCount.Load() != 1 {
		t.Fatalf("concurrent Act across flush: r1=%+v r2=%+v count=%d", r1, r2, actCount.Load())
	}

	// 2. Concurrent invoke across flush (bumps gen G -> G+1 on semantic change too).
	autoProduce.Store(false)
	readyInv := make(chan struct{})
	app.post(func() {
		startGen = w.gen
		w.setFocus("root/pad", true)
		w.key(platform.KeyEvent{Down: true, Key: "enter"})
		close(readyInv)
	})
	<-readyInv

	ic1, ic2 := make(chan resErr, 1), make(chan resErr, 1)
	go func() {
		res, err := c.Invoke(agent.InvokeParams{Action: invAct.Name(), Target: "root/actHost", RequestID: "conc-inv"})
		ic1 <- resErr{res, err}
	}()
	waitUntil(t, time.Second, func() bool {
		ch := make(chan bool, 1)
		app.post(func() { _, ok := sess.pending["conc-inv"]; ch <- ok })
		return <-ch
	})
	go func() {
		res, err := c.Invoke(agent.InvokeParams{Action: invAct.Name(), Target: "root/actHost", RequestID: "conc-inv"})
		ic2 <- resErr{res, err}
	}()
	waitUntil(t, time.Second, func() bool {
		ch := make(chan int, 1)
		app.post(func() { ch <- len(sess.pending["conc-inv"].retries) })
		return <-ch == 1
	})
	select {
	case r := <-ic1:
		t.Fatalf("first Invoke woke up before result frame: %+v", r)
	case <-time.After(30 * time.Millisecond):
	}
	autoProduce.Store(true)
	app.post(func() {})
	ir1, ir2 := <-ic1, <-ic2
	if ir1.err != nil || ir2.err != nil || !ir1.res.OK || !ir2.res.OK || ir1.res.Rev != ir2.res.Rev || invCount.Load() != 1 {
		t.Fatalf("concurrent Invoke across flush: r1=%+v r2=%+v count=%d", ir1, ir2, invCount.Load())
	}
}

func TestAgentErrorPathPropagatesMarkDiscreteInput(t *testing.T) {
	failAct := NewAction("agentservertest.fail.dirty", Mutate)
	boom := errors.New("boom")

	for _, viaInvoke := range []bool{false, true} {
		label := &Value[string]{value: "init"}
		keySaw := ""
		h := headless(t, newView(func(cx *Cx) Element {
			cur := label.Get(cx)
			return Div().ID("root").Column().On(failAct.Handle(func(*Cx) error {
				label.Set("dirty-on-error")
				return boom
			})).OnKeyDown(func(*Cx, KeyEvent) bool {
				keySaw = cur
				return true
			}).Child(
				Button("b", cur).Action(failAct),
				Div().ID("host"),
			)
		}))
		h.app.OnError(func(error) {})
		h.do(func() {
			w := h.w
			sess := &agentSession{app: h.app, granted: Mutate, hello: true}
			var err *agent.Error
			if viaInvoke {
				_, err = sess.invoke(w, agent.InvokeParams{Action: failAct.Name(), Target: "root/host"})
			} else {
				_, err = sess.act(w, agent.ActParams{Rev: w.semRev, Target: "root/b", Op: agent.OpActivate})
			}
			if err == nil || err.Code != agent.ErrFailed {
				t.Fatalf("viaInvoke=%v err=%v, want ErrFailed", viaInvoke, err)
			}
			if !w.discreteInputPending || !w.hasPendingDiscreteFlush() {
				t.Fatalf("viaInvoke=%v error path did not propagate markDiscreteInput: pending=%v flush=%v",
					viaInvoke, w.discreteInputPending, w.hasPendingDiscreteFlush())
			}
			w.setFocus("root/b", true)
			w.key(platform.KeyEvent{Down: true, Key: "k"})
		})
		if keySaw != "dirty-on-error" {
			t.Fatalf("viaInvoke=%v subsequent key saw %q, want %q", viaInvoke, keySaw, "dirty-on-error")
		}
	}
}

func TestAgentHiddenWindowAndFrozenTrayPanelFlush(t *testing.T) {
	// 1. Authorized hidden window runs flushDiscreteInput on Observe / Invoke / Screenshot.
	count := 0
	hiddenAct := NewAction("agentservertest.hidden.inc", Mutate)
	h := headless(t, newView(func(*Cx) Element {
		return Div().ID("root").Child(
			Button("b", fmt.Sprint(count)).OnClick(func(*Cx) { count++ }),
			Div().ID("h").On(hiddenAct.Handle(func(*Cx) error { count += 10; return nil })),
		)
	}))
	h.Run(func(a *App) { a.SetAgentHiddenWindowCapability(Mutate) })
	h.Window().Hide()

	h.do(func() {
		w := h.w
		if !w.hidden {
			t.Fatal("expected hidden window")
		}
		sess := &agentSession{app: h.app, granted: Mutate, hello: true}
		var out []agent.Response
		sess.out = func(resp agent.Response) { out = append(out, resp) }

		rev0 := w.semRev
		if _, err := sess.act(w, agent.ActParams{Rev: rev0, Target: "root/b", Op: agent.OpActivate}); err != nil {
			t.Fatalf("hidden act 1: %v", err)
		}
		if !w.discreteInputPending {
			t.Fatal("hidden act did not set discreteInputPending")
		}
		out = nil
		sess.handle(agent.Request{ID: 1, Method: "observe"})
		if len(out) != 1 || out[0].Error != nil {
			t.Fatalf("hidden observe failed: %+v", out)
		}
		var obs agent.ObserveResult
		if err := json.Unmarshal(out[0].Result, &obs); err != nil {
			t.Fatal(err)
		}
		if obs.Rev <= rev0 || obs.Tree.Find("root/b").Label != "1" || w.discreteInputPending {
			t.Fatalf("hidden observe did not flush cleanly: obs=%+v pending=%v", obs, w.discreteInputPending)
		}

		// Second act followed immediately by invoke must flush the button click first.
		if _, err := sess.act(w, agent.ActParams{Rev: obs.Rev, Target: "root/b", Op: agent.OpActivate}); err != nil {
			t.Fatalf("hidden act 2: %v", err)
		}
		if _, err := sess.invoke(w, agent.InvokeParams{Action: hiddenAct.Name(), Target: "root/h"}); err != nil {
			t.Fatalf("hidden invoke: %v", err)
		}
		if count != 12 {
			t.Fatalf("hidden count = %d, want 12", count)
		}
		// Invoke marked discreteInputPending; Screenshot entry flush commits it without re-arming pending.
		revBeforeShot := w.semRev
		sess.handle(agent.Request{ID: 2, Method: "screenshot"})
		if w.semRev <= revBeforeShot || w.discreteInputPending {
			t.Fatalf("hidden screenshot did not flush: rev %d->%d pending=%v", revBeforeShot, w.semRev, w.discreteInputPending)
		}
	})

	// 2. Frozen tray panel: resetForTrayPanelClose settles Derived values,
	// freezeTrayPanelScheduling clears discreteInputPending, entry flush is skipped when frozen,
	// and once's trailing produceFrame(true) still commits + re-freezes Act.
	ht := headless(t, emptyView())
	src := &Value[int]{value: 10}
	drv := Derive(func(at ReadContext) int { return src.Get(at) * 3 })
	panelCount := 0
	trayFailAct := NewAction("agentservertest.tray.fail", Mutate)
	var tr *Tray
	ht.Run(func(a *App) {
		a.SetAgentHiddenWindowCapability(Mutate)
		var err error
		tr, err = a.NewTray(TrayOptions{Icon: trayIcon()})
		if err != nil {
			t.Fatal(err)
		}
		tr.SetPanel(&TrayPanelOptions{
			Root: newView(func(cx *Cx) Element {
				return Div().ID("panelRoot").Column().On(trayFailAct.Handle(func(*Cx) error {
					panelCount++
					return errors.New("boom")
				})).Child(
					Text(fmt.Sprintf("d=%d:c=%d", drv.Get(cx), panelCount)).ID("txt"),
					Div().ID("ps").Width(120).Height(20).OnDrag(func(_ *Cx, e DragEvent) {
						if e.Phase == DragCancel {
							src.Set(20) // marks Derived dirty without setting needsFrame
						}
					}),
					Button("pb", "P").OnClick(func(*Cx) { panelCount++ }),
				)
			}),
		})
	})
	if err := ht.OpenTrayPanel(0); err != nil {
		t.Fatal(err)
	}
	pw, err := ht.TrayPanelWindow(0)
	if err != nil {
		t.Fatal(err)
	}
	// Start dragging inside panel without releasing, then close so
	// resetForTrayPanelClose triggers DragCancel -> pending Derived, and settles it cleanly.
	b := mustBounds(t, pw, "panelRoot/ps")
	pw.do(func() {
		x := b.X + sliderKnob/2 + 0.7*(b.Width-sliderKnob)
		pw.w.pointer(platform.PointerEvent{Phase: platform.PointerDown, X: x, Y: b.Y + b.Height/2, Button: platform.PointerButtonPrimary, Clicks: 1})
		pw.w.pointer(platform.PointerEvent{Phase: platform.PointerMove, X: x, Y: b.Y + b.Height/2, Button: platform.PointerButtonPrimary})
	})
	ht.Run(func(*App) { tr.ClosePanel() })
	pw.do(func() {
		if !pw.w.frozenTrayPanel() {
			t.Fatal("expected tray panel to be frozen after close")
		}
		if pw.w.discreteInputPending {
			t.Fatal("freezeTrayPanelScheduling left discreteInputPending set")
		}
		if pw.w.app.values.hasPendingDerived() {
			t.Fatal("resetForTrayPanelClose left pending Derived unresolved")
		}
		if txt := pw.w.presented.byID.get("panelRoot/txt"); txt == nil || txt.text != "d=60:c=0" {
			t.Fatalf("tray panel text after close = %+v, want d=60:c=0", txt)
		}

		// Frozen tray panel skips entry flushDiscreteInput during Observe.
		pw.w.markDirty()
		pw.w.discreteInputPending = true
		genBeforeObs := pw.w.gen
		sess := &agentSession{app: ht.app, granted: Mutate, hello: true}
		var out []agent.Response
		sess.out = func(resp agent.Response) { out = append(out, resp) }
		pRaw, _ := json.Marshal(agent.ObserveParams{Window: pw.w.id})
		sess.handle(agent.Request{ID: 10, Method: "observe", Params: pRaw})
		if len(out) != 1 || out[0].Error != nil || pw.w.gen != genBeforeObs {
			t.Fatalf("frozen tray observe flushed or failed: gen %d->%d out=%+v", genBeforeObs, pw.w.gen, out)
		}
		pw.w.freezeTrayPanelScheduling()
	})

	// Authorized Agent Act on frozen tray panel still commits via once trailing produceFrame(true) and clears discreteInputPending.
	c := ht.Agent()
	if _, err := c.Hello(agent.HelloParams{Client: "tray", Capabilities: []string{agent.CapMutate}}); err != nil {
		t.Fatal(err)
	}
	obsTray, err := c.Observe(agent.ObserveParams{Window: pw.w.id})
	if err != nil {
		t.Fatal(err)
	}
	resTray, err := c.Act(agent.ActParams{Window: pw.w.id, Rev: obsTray.Rev, Target: "panelRoot/pb", Op: agent.OpActivate})
	if err != nil || !resTray.OK || panelCount != 1 {
		t.Fatalf("frozen tray Act = %+v err=%v panelCount=%d", resTray, err, panelCount)
	}
	pw.do(func() {
		if pw.w.discreteInputPending || !pw.w.frozenTrayPanel() {
			t.Fatalf("after frozen tray Act: pending=%v frozen=%v", pw.w.discreteInputPending, pw.w.frozenTrayPanel())
		}
	})

	// P2 #1: ErrFailed after mutating state on a frozen tray panel commits visibly before returning error.
	if _, err := c.Invoke(agent.InvokeParams{Window: pw.w.id, Action: trayFailAct.Name(), Target: "panelRoot"}); agent.ErrorCode(err) != agent.ErrFailed {
		t.Fatalf("frozen tray fail invoke = %v, want ErrFailed", err)
	}
	obsAfterFail, err := c.Observe(agent.ObserveParams{Window: pw.w.id})
	if err != nil {
		t.Fatal(err)
	}
	if txt := obsAfterFail.Tree.Find("panelRoot/txt"); txt == nil || txt.Label != "d=60:c=2" {
		t.Fatalf("frozen tray after ErrFailed observe = %+v, want d=60:c=2", txt)
	}
	pw.do(func() {
		if pw.w.discreteInputPending || !pw.w.frozenTrayPanel() {
			t.Fatalf("after frozen tray ErrFailed: pending=%v frozen=%v", pw.w.discreteInputPending, pw.w.frozenTrayPanel())
		}
	})

	// P2 #1: Preflight rejection on frozen tray panel via once (e.g. Read-only ErrDenied) must NOT flush pending dirty frame.
	readClient := ht.Agent()
	if _, err := readClient.Hello(agent.HelloParams{Client: "tray-read", Capabilities: []string{agent.CapRead}}); err != nil {
		t.Fatal(err)
	}
	pw.do(func() {
		panelCount = 5
		pw.w.markDirty()
	})
	if _, err := readClient.Act(agent.ActParams{Window: pw.w.id, Rev: obsAfterFail.Rev, Target: "panelRoot/pb", Op: agent.OpActivate}); agent.ErrorCode(err) != agent.ErrDenied {
		t.Fatalf("read-only Act on frozen tray = %v, want ErrDenied", err)
	}
	if _, err := readClient.Invoke(agent.InvokeParams{Window: pw.w.id, Action: trayFailAct.Name(), Target: "panelRoot"}); agent.ErrorCode(err) != agent.ErrDenied {
		t.Fatalf("read-only Invoke on frozen tray = %v, want ErrDenied", err)
	}
	pw.do(func() {
		txt := pw.w.presented.byID.get("panelRoot/txt")
		if !pw.w.needsFrame || txt == nil || txt.text != "d=60:c=2" {
			t.Fatalf("frozen tray preflight ErrDenied committed dirty frame: needsFrame=%v txt=%+v", pw.w.needsFrame, txt)
		}
		panelCount = 2
		pw.w.produceFrame(true)
		pw.w.freezeTrayPanelScheduling()
	})
	noErrors(t, ht)

	// P2 #2: Synchronous OnError re-opening tray panel during produceFrame(true) must NOT re-freeze via freezeTrayPanelScheduling.
	reopenAct := NewAction("agentservertest.tray.reopen", Mutate)
	badScroll := false
	htErr := headless(t, emptyView())
	var tr2 *Tray
	var errCount atomic.Int32
	htErr.Run(func(a *App) {
		a.SetAgentHiddenWindowCapability(Mutate)
		var err error
		tr2, err = a.NewTray(TrayOptions{Icon: trayIcon()})
		if err != nil {
			t.Fatal(err)
		}
		tr2.SetPanel(&TrayPanelOptions{
			Root: newView(func(cx *Cx) Element {
				col := Div().ID("panelRoot").Column().On(reopenAct.Handle(func(*Cx) error {
					badScroll = true
					return nil
				})).Child(Text("ok").ID("txt"))
				if badScroll {
					// Trigger build error synchronously in produceFrame(true) to invoke App.OnError.
					return col.Child(Div().OverflowYScroll())
				}
				return col
			}),
		})
	})
	if err := htErr.OpenTrayPanel(0); err != nil {
		t.Fatal(err)
	}
	pw2, err := htErr.TrayPanelWindow(0)
	if err != nil {
		t.Fatal(err)
	}
	htErr.Run(func(a *App) {
		tr2.ClosePanel()
		a.OnError(func(error) {
			errCount.Add(1)
			badScroll = false
			tr2.OpenPanel()
			pw2.w.invalidate(pw2.w.root)
			pw2.w.discreteInputPending = true
		})
	})
	pw2.do(func() {
		if !pw2.w.frozenTrayPanel() {
			t.Fatal("expected tray panel to be frozen before invoke")
		}
		sess := &agentSession{app: htErr.app, granted: Mutate, hello: true}
		var out []agent.Response
		sess.out = func(resp agent.Response) { out = append(out, resp) }
		pRaw, _ := json.Marshal(agent.InvokeParams{Window: pw2.w.id, Action: reopenAct.Name(), Target: "panelRoot"})
		sess.handle(agent.Request{ID: 1, Method: "invoke", Params: pRaw})
		if errCount.Load() != 1 {
			t.Fatalf("errCount after once = %d, want 1", errCount.Load())
		}
		if len(out) != 0 {
			t.Fatalf("invoke answered before re-opened follow-up frame: %+v", out)
		}
		if pw2.w.frozenTrayPanel() || !pw2.w.needsFrame || !pw2.w.discreteInputPending {
			t.Fatalf("after OnError re-open: frozen=%v needsFrame=%v pending=%v",
				pw2.w.frozenTrayPanel(), pw2.w.needsFrame, pw2.w.discreteInputPending)
		}
		pw2.w.produceFrame(true)
		if len(out) != 1 || out[0].Error != nil {
			t.Fatalf("frozen tray reopen invoke response = %+v", out)
		}
	})
	if errCount.Load() != 1 {
		t.Fatalf("errCount after follow-up frame = %d, want 1", errCount.Load())
	}
	noErrors(t, h)
	noErrors(t, ht)
	noErrors(t, htErr)
}
