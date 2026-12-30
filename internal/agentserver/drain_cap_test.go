package agentserver

import (
	"bufio"
	"encoding/json"
	"image"
	"io"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/linuxsong/ambi/agent"
	"github.com/linuxsong/ambi/internal/corebridge"
)

func TestRuntimeCapabilityDowngradeRepeatHelloNoEscalate(t *testing.T) {
	t.Parallel()

	app := newMockApp(false)
	defer app.stop()
	app.maxCap = corebridge.AgentCapSensitive
	app.actions = []corebridge.AgentActionInfo{
		{Name: "act.read", Capability: corebridge.AgentCapRead},
		{Name: "act.interact", Capability: corebridge.AgentCapInteract},
		{Name: "act.mutate", Capability: corebridge.AgentCapMutate},
		{Name: "act.sensitive", Capability: corebridge.AgentCapSensitive},
	}
	w := newMockWindow(1, "main")
	app.windows = []*mockWindow{w}

	var (
		mu               sync.Mutex
		gotObserveRedact bool
		gotObserveMaxCap uint8
		gotScreenRedact  bool
		gotActGranted    uint8
		gotInvokeGranted uint8
	)
	w.observeFn = func(redactPrivate bool, maxActionCap uint8) (corebridge.AgentObserveSnapshot, *corebridge.AgentError) {
		mu.Lock()
		gotObserveRedact = redactPrivate
		gotObserveMaxCap = maxActionCap
		mu.Unlock()
		return corebridge.AgentObserveSnapshot{
			Window: "main",
			Rev:    1,
			Frame:  1,
			Tree:   &corebridge.AgentNodeSnapshot{ID: "root", Role: "window"},
		}, nil
	}
	w.screenFn = func(redactPrivate bool, done func(*image.RGBA, *corebridge.AgentError)) {
		mu.Lock()
		gotScreenRedact = redactPrivate
		mu.Unlock()
		done(image.NewRGBA(image.Rect(0, 0, 2, 2)), nil)
	}
	w.actFn = func(req corebridge.AgentActRequest) corebridge.AgentExecResult {
		mu.Lock()
		gotActGranted = req.GrantedCap
		mu.Unlock()
		return corebridge.AgentExecResult{NextGen: 1, Executed: true}
	}
	w.invokeFn = func(req corebridge.AgentInvokeRequest) corebridge.AgentExecResult {
		mu.Lock()
		gotInvokeGranted = req.GrantedCap
		mu.Unlock()
		return corebridge.AgentExecResult{NextGen: 1, Executed: true}
	}

	srv, err := Attach(app)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = srv.Close() }()

	// Session 1: starts at Sensitive, live-downgraded to Interact, then Read, then raised back.
	c := newPipeClient(t, srv)
	h1, err := c.Hello(agent.HelloParams{Capabilities: []string{agent.CapSensitive}})
	if err != nil || len(h1.Granted) != 4 || len(h1.Actions) != 4 {
		t.Fatalf("initial hello = %+v, err = %v", h1, err)
	}

	// Downgrade live app cap to Interact without calling hello again.
	app.mu.Lock()
	app.maxCap = corebridge.AgentCapInteract
	app.mu.Unlock()

	if _, err := c.Observe(agent.ObserveParams{}); err != nil {
		t.Fatalf("observe after downgrade: %v", err)
	}
	if _, err := c.Screenshot(agent.ScreenshotParams{}); err != nil {
		t.Fatalf("screenshot after downgrade: %v", err)
	}
	if _, err := c.Act(agent.ActParams{Rev: 1, Target: "root", Op: agent.OpActivate}); err != nil {
		t.Fatalf("act at interact cap: %v", err)
	}
	if _, err := c.Invoke(agent.InvokeParams{Action: "act.interact"}); err != nil {
		t.Fatalf("invoke interact action: %v", err)
	}
	if _, err := c.Invoke(agent.InvokeParams{Action: "act.mutate"}); agent.ErrorCode(err) != agent.ErrDenied {
		t.Fatalf("invoke mutate after downgrade = %v, want ErrDenied", err)
	}
	mu.Lock()
	if !gotObserveRedact || gotObserveMaxCap != corebridge.AgentCapInteract || !gotScreenRedact ||
		gotActGranted != corebridge.AgentCapInteract || gotInvokeGranted != corebridge.AgentCapInteract {
		mu.Unlock()
		t.Fatalf("live downgrade cut points mismatch: obs=(%v,%d) screen=%v act=%d invoke=%d",
			gotObserveRedact, gotObserveMaxCap, gotScreenRedact, gotActGranted, gotInvokeGranted)
	}
	mu.Unlock()

	// Downgrade live app cap to Read: Act must now be denied by require().
	app.mu.Lock()
	app.maxCap = corebridge.AgentCapRead
	app.mu.Unlock()
	if _, err := c.Act(agent.ActParams{Rev: 1, Target: "root", Op: agent.OpActivate}); agent.ErrorCode(err) != agent.ErrDenied {
		t.Fatalf("act after read downgrade = %v, want ErrDenied", err)
	}

	// Windowless invokeApp also respects live effectiveGranted().
	app.mu.Lock()
	app.windows = nil
	app.mu.Unlock()
	if _, err := c.Invoke(agent.InvokeParams{Action: "act.interact"}); agent.ErrorCode(err) != agent.ErrDenied {
		t.Fatalf("windowless invoke after read downgrade = %v, want ErrDenied", err)
	}
	app.mu.Lock()
	app.windows = []*mockWindow{w}
	app.maxCap = corebridge.AgentCapSensitive
	app.mu.Unlock()

	// Raising app cap restores up to original negotiated cap (Sensitive), never beyond.
	if _, err := c.Observe(agent.ObserveParams{}); err != nil {
		t.Fatalf("observe after raise: %v", err)
	}
	mu.Lock()
	if gotObserveRedact || gotObserveMaxCap != corebridge.AgentCapSensitive {
		mu.Unlock()
		t.Fatalf("observe after raise = (%v,%d), want (false, Sensitive)", gotObserveRedact, gotObserveMaxCap)
	}
	mu.Unlock()

	// Repeat hello is monotonic non-increasing: downgrading via repeat hello cannot re-escalate.
	hDown, err := c.Hello(agent.HelloParams{Capabilities: []string{agent.CapInteract}})
	if err != nil || len(hDown.Granted) != 2 || len(hDown.Actions) != 2 {
		t.Fatalf("repeat hello downgrade = %+v, err = %v", hDown, err)
	}
	hTryUp, err := c.Hello(agent.HelloParams{Capabilities: []string{agent.CapSensitive}})
	if err != nil || len(hTryUp.Granted) != 2 || len(hTryUp.Actions) != 2 {
		t.Fatalf("repeat hello re-escalate = %+v, want stuck at interact (len 2), err = %v", hTryUp, err)
	}

	// Session 2: negotiated while app cap is Interact; raising app cap later never escalates past Interact.
	app.mu.Lock()
	app.maxCap = corebridge.AgentCapInteract
	app.mu.Unlock()
	c2 := newPipeClient(t, srv)
	h2, err := c2.Hello(agent.HelloParams{Capabilities: []string{agent.CapRead, agent.CapInteract, agent.CapMutate, agent.CapSensitive}})
	if err != nil || len(h2.Granted) != 2 {
		t.Fatalf("session 2 hello = %+v, err = %v", h2, err)
	}
	app.mu.Lock()
	app.maxCap = corebridge.AgentCapSensitive
	app.mu.Unlock()
	if _, err := c2.Invoke(agent.InvokeParams{Action: "act.mutate"}); agent.ErrorCode(err) != agent.ErrDenied {
		t.Fatalf("session 2 invoke mutate after app raise = %v, want ErrDenied", err)
	}
	h2Repeat, err := c2.Hello(agent.HelloParams{Capabilities: []string{agent.CapRead, agent.CapInteract, agent.CapMutate, agent.CapSensitive}})
	if err != nil || len(h2Repeat.Granted) != 2 {
		t.Fatalf("session 2 repeat hello after app raise = %+v, want len 2, err = %v", h2Repeat, err)
	}
}

type slowBlockingWriter struct {
	started   chan struct{}
	startOnce sync.Once
	block     chan struct{}
	closed    chan struct{}
	once      sync.Once
}

func newSlowBlockingWriter() *slowBlockingWriter {
	return &slowBlockingWriter{
		started: make(chan struct{}),
		block:   make(chan struct{}),
		closed:  make(chan struct{}),
	}
}

func (w *slowBlockingWriter) Write(p []byte) (int, error) {
	w.startOnce.Do(func() { close(w.started) })
	select {
	case <-w.block:
		return len(p), nil
	case <-w.closed:
		return 0, io.ErrClosedPipe
	}
}

func (w *slowBlockingWriter) Close() error {
	w.once.Do(func() { close(w.closed) })
	return nil
}

type gatedPipeWriter struct {
	w           io.WriteCloser
	started     chan struct{}
	startOnce   sync.Once
	release     chan struct{}
	releaseOnce sync.Once
	closed      chan struct{}
	closeOnce   sync.Once
}

func newGatedPipeWriter(w io.WriteCloser) *gatedPipeWriter {
	return &gatedPipeWriter{
		w:       w,
		started: make(chan struct{}),
		release: make(chan struct{}),
		closed:  make(chan struct{}),
	}
}

func (g *gatedPipeWriter) Write(p []byte) (int, error) {
	g.startOnce.Do(func() { close(g.started) })
	select {
	case <-g.closed:
		return 0, io.ErrClosedPipe
	default:
	}
	select {
	case <-g.release:
		return g.w.Write(p)
	case <-g.closed:
		return 0, io.ErrClosedPipe
	}
}

func (g *gatedPipeWriter) unblock() {
	g.releaseOnce.Do(func() { close(g.release) })
}

func (g *gatedPipeWriter) Close() error {
	g.closeOnce.Do(func() { close(g.closed) })
	return g.w.Close()
}

type countingWindowsApp struct {
	*mockApp
	windowsCalls atomic.Int32
}

func (a *countingWindowsApp) AgentWindows() []corebridge.AgentWindowInfo {
	a.windowsCalls.Add(1)
	return a.mockApp.AgentWindows()
}

func TestHandleActSetValuePreAuthBeforeBusy(t *testing.T) {
	t.Parallel()

	app := newMockApp(false)
	defer app.stop()
	app.maxCap = corebridge.AgentCapMutate
	app.hiddenMaxCap = corebridge.AgentCapInteract

	visWin := newMockWindow(1, "visible")
	visWin.waitState.BusyForAgent = true
	hidWin := newMockWindow(2, "hidden")
	hidWin.info.Hidden = true
	hidWin.waitState.BusyForAgent = true

	var actCalls atomic.Int32
	recordAct := func(corebridge.AgentActRequest) corebridge.AgentExecResult {
		actCalls.Add(1)
		return corebridge.AgentExecResult{Executed: true}
	}
	visWin.actFn = recordAct
	hidWin.actFn = recordAct
	app.windows = []*mockWindow{visWin, hidWin}

	srv, err := Attach(app)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = srv.Close() }()

	// 1. Visible busy window + CapInteract session -> set_value returns ErrDenied (not busy ErrFailed).
	cInteract := newPipeClient(t, srv)
	if _, err := cInteract.Hello(agent.HelloParams{Capabilities: []string{agent.CapRead, agent.CapInteract}}); err != nil {
		t.Fatal(err)
	}
	if _, err := cInteract.Act(agent.ActParams{
		Window: "visible", Rev: 1, Target: "ed", Op: agent.OpSetValue, Value: json.RawMessage(`"hi"`),
	}); agent.ErrorCode(err) != agent.ErrDenied {
		t.Fatalf("visible busy set_value under CapInteract = %v, want ErrDenied", err)
	}

	// 2. Hidden busy window (hiddenMax=Interact) + CapMutate session -> set_value returns ErrDenied.
	cMutate := newPipeClient(t, srv)
	if _, err := cMutate.Hello(agent.HelloParams{Capabilities: []string{agent.CapRead, agent.CapInteract, agent.CapMutate}}); err != nil {
		t.Fatal(err)
	}
	if _, err := cMutate.Act(agent.ActParams{
		Window: "hidden", Rev: 1, Target: "ed", Op: agent.OpSetValue, Value: json.RawMessage(`"hi"`),
	}); agent.ErrorCode(err) != agent.ErrDenied {
		t.Fatalf("hidden busy set_value under CapMutate (hiddenMax=Interact) = %v, want ErrDenied", err)
	}

	// 3. Visible busy window + CapMutate session -> passes preAuth and returns transient busy ErrFailed.
	if _, err := cMutate.Act(agent.ActParams{
		Window: "visible", Rev: 1, Target: "ed", Op: agent.OpSetValue, Value: json.RawMessage(`"hi"`),
	}); agent.ErrorCode(err) != agent.ErrFailed {
		t.Fatalf("visible busy set_value under CapMutate = %v, want ErrFailed (busy)", err)
	}

	if got := actCalls.Load(); got != 0 {
		t.Fatalf("w.actFn calls = %d, want 0", got)
	}
}

func TestHandleActIdleSetValueDefersMutatePreAuth(t *testing.T) {
	t.Parallel()

	app := newMockApp(false)
	defer app.stop()
	app.maxCap = corebridge.AgentCapMutate
	app.hiddenMaxCap = corebridge.AgentCapInteract

	visWin := newMockWindow(1, "visible")
	hidWin := newMockWindow(2, "hidden")
	hidWin.info.Hidden = true

	var actCalls atomic.Int32
	var nextErr atomic.Pointer[corebridge.AgentError]
	actFn := func(req corebridge.AgentActRequest) corebridge.AgentExecResult {
		actCalls.Add(1)
		if req.Op != agent.OpSetValue {
			t.Errorf("unexpected op = %q, want %q", req.Op, agent.OpSetValue)
		}
		return corebridge.AgentExecResult{Err: nextErr.Load()}
	}
	visWin.actFn = actFn
	hidWin.actFn = actFn
	app.windows = []*mockWindow{visWin, hidWin}

	srv, err := Attach(app)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = srv.Close() }()

	// 1. CapRead on idle window still fails base Interact preAuth before entering w.Act (ADR-004).
	cRead := newPipeClient(t, srv)
	if _, err := cRead.Hello(agent.HelloParams{Capabilities: []string{agent.CapRead}}); err != nil {
		t.Fatal(err)
	}
	if _, err := cRead.Act(agent.ActParams{
		Window: "visible", Rev: 99, Target: "missing", Op: agent.OpSetValue, Value: json.RawMessage(`"hi"`),
	}); agent.ErrorCode(err) != agent.ErrDenied {
		t.Fatalf("idle visible set_value under CapRead = %v, want ErrDenied", err)
	}
	if got := actCalls.Load(); got != 0 {
		t.Fatalf("CapRead must not enter w.Act: actCalls=%d", got)
	}

	// 2. Idle visible window + CapInteract defers Mutate check to w.Act so stale/not_found/disabled/denied
	//    follow ADR-004 and D3424 #1 ordering instead of premature ErrDenied.
	cInteract := newPipeClient(t, srv)
	if _, err := cInteract.Hello(agent.HelloParams{Capabilities: []string{agent.CapRead, agent.CapInteract}}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		code string
	}{
		{"stale", corebridge.AgentErrStale},
		{"not_found", corebridge.AgentErrNotFound},
		{"disabled", corebridge.AgentErrDisabled},
		{"denied", corebridge.AgentErrDenied},
	} {
		nextErr.Store(&corebridge.AgentError{Code: tc.code, Message: tc.name})
		if _, err := cInteract.Act(agent.ActParams{
			Window: "visible", Rev: 1, Target: "ed", Op: agent.OpSetValue, Value: json.RawMessage(`"hi"`),
		}); agent.ErrorCode(err) != tc.code {
			t.Fatalf("idle visible set_value (%s) = %v, want %s", tc.name, err, tc.code)
		}
	}
	if got := actCalls.Load(); got != 4 {
		t.Fatalf("idle visible CapInteract set_value actCalls = %d, want 4", got)
	}

	// 3. Idle hidden window (hiddenMax=Interact) + CapMutate also defers Mutate to w.Act.
	cMutate := newPipeClient(t, srv)
	if _, err := cMutate.Hello(agent.HelloParams{Capabilities: []string{agent.CapRead, agent.CapInteract, agent.CapMutate}}); err != nil {
		t.Fatal(err)
	}
	nextErr.Store(&corebridge.AgentError{Code: corebridge.AgentErrStale, Message: "stale"})
	if _, err := cMutate.Act(agent.ActParams{
		Window: "hidden", Rev: 99, Target: "ed", Op: agent.OpSetValue, Value: json.RawMessage(`"hi"`),
	}); agent.ErrorCode(err) != agent.ErrStale {
		t.Fatalf("idle hidden set_value under CapMutate (hiddenMax=Interact) = %v, want ErrStale", err)
	}
	if got := actCalls.Load(); got != 5 {
		t.Fatalf("idle hidden set_value actCalls = %d, want 5", got)
	}

	// 4. Transitioning to BusyForAgent re-enables pre-auth OpSetValue -> Mutate before busy ErrFailed.
	visWin.mu.Lock()
	visWin.waitState.BusyForAgent = true
	visWin.mu.Unlock()
	if _, err := cInteract.Act(agent.ActParams{
		Window: "visible", Rev: 99, Target: "missing", Op: agent.OpSetValue, Value: json.RawMessage(`"hi"`),
	}); agent.ErrorCode(err) != agent.ErrDenied {
		t.Fatalf("busy visible set_value under CapInteract = %v, want ErrDenied", err)
	}
	if got := actCalls.Load(); got != 5 {
		t.Fatalf("busy preAuth must not call w.Act: actCalls=%d", got)
	}

	// 5. Busy window exact target capability probe via BusyActRequiredCap (Secure set_value -> Sensitive,
	//    OnClick activate -> Mutate, unknown op -> busy ErrFailed; none enter replay cache or invoke w.Act).
	visWin.mu.Lock()
	visWin.busyCapFn = func(_ uint64, target, op string) uint8 {
		switch {
		case target == "sec-ed" && op == agent.OpSetValue:
			return corebridge.AgentCapSensitive
		case target == "click-btn" && op == agent.OpActivate:
			return corebridge.AgentCapMutate
		default:
			return corebridge.AgentCapInteract
		}
	}
	visWin.mu.Unlock()
	if _, err := cMutate.Act(agent.ActParams{
		Window: "visible", Rev: 1, Target: "sec-ed", Op: agent.OpSetValue, Value: json.RawMessage(`"pw"`), RequestID: "busy-sec-req",
	}); agent.ErrorCode(err) != agent.ErrDenied {
		t.Fatalf("busy Secure set_value under CapMutate = %v, want ErrDenied", err)
	}
	if _, err := cInteract.Act(agent.ActParams{
		Window: "visible", Rev: 1, Target: "click-btn", Op: agent.OpActivate, RequestID: "busy-click-req",
	}); agent.ErrorCode(err) != agent.ErrDenied {
		t.Fatalf("busy OnClick activate under CapInteract = %v, want ErrDenied", err)
	}
	if _, err := cInteract.Act(agent.ActParams{
		Window: "visible", Rev: 1, Target: "click-btn", Op: "bogus",
	}); agent.ErrorCode(err) != agent.ErrFailed {
		t.Fatalf("busy unknown op under CapInteract = %v, want ErrFailed (busy)", err)
	}
	if got := actCalls.Load(); got != 5 {
		t.Fatalf("busy exact probe must not invoke w.Act: actCalls=%d", got)
	}
}

func TestServerDrainCloseTwoPhaseNonBlockingAndInHandle(t *testing.T) {
	t.Parallel()

	t.Run("phase1_keeps_hook_discards_new_requests_and_settles_exec_waiter", func(t *testing.T) {
		t.Parallel()
		app := newMockApp(false)
		defer app.stop()
		w := newMockWindow(1, "main")
		w.waitState.WaitersReady = false
		w.waitState.Stable = false
		app.windows = []*mockWindow{w}

		srv, err := Attach(app)
		if err != nil {
			t.Fatal(err)
		}
		cr, sw := io.Pipe()
		sr, cw := io.Pipe()
		srv.Serve(sr, sw)
		c := agent.NewClient(cr, cw)
		defer c.Close()

		if _, err := c.Hello(agent.HelloParams{Capabilities: []string{agent.CapInteract}}); err != nil {
			t.Fatal(err)
		}
		w.mu.Lock()
		w.actFn = func(corebridge.AgentActRequest) corebridge.AgentExecResult {
			return corebridge.AgentExecResult{NextGen: 2, Executed: true}
		}
		w.mu.Unlock()

		actRes := make(chan error, 1)
		go func() {
			res, err := c.Act(agent.ActParams{Rev: 1, Target: "root", Op: agent.OpActivate})
			if err == nil && !res.OK {
				actRes <- io.ErrUnexpectedEOF
				return
			}
			actRes <- err
		}()
		waitUntil(t, time.Second, func() bool {
			done := make(chan bool, 1)
			app.Post(func() {
				done <- len(srv.waiters) == 1 && len(srv.waiters[1].waiters) == 1
			})
			return <-done
		})

		// Trigger DrainClose on UI thread: Phase 1 keeps hook attached and marks readClosed.
		drainStarted := make(chan bool, 1)
		app.Post(func() {
			srv.DrainClose()
			app.mu.Lock()
			hookAttached := app.hook != nil
			app.mu.Unlock()
			drainStarted <- hookAttached && srv.phase1WaitersActive
		})
		if !<-drainStarted {
			t.Fatal("expected hook attached and phase1WaitersActive=true during Phase 1")
		}

		// Client sends another request line AND then closes write side (EOF) during Phase 1:
		// reader must discard the new line and exit without tearing down the write queue.
		extraSent := make(chan struct{})
		go func() {
			_, _ = cw.Write([]byte(`{"id":999,"method":"windows"}` + "\n"))
			_ = cw.Close()
			close(extraSent)
		}()
		<-extraSent
		time.Sleep(15 * time.Millisecond)

		// Commit frame 2 and resolve waiters: Act must receive OK, then server advances to Phase 2 & detaches hook.
		app.Post(func() {
			w.mu.Lock()
			w.waitState.Gen = 2
			w.waitState.PresentedGen = 2
			w.waitState.SemRev = 2
			w.waitState.WaitersReady = true
			w.waitState.Stable = true
			w.mu.Unlock()
			srv.OnResolveWaiters(w)
		})
		if err := <-actRes; err != nil {
			t.Fatalf("in-flight Act failed during Phase 1 drain: %v", err)
		}
		waitUntil(t, time.Second, func() bool {
			app.mu.Lock()
			detached := app.hook == nil
			app.mu.Unlock()
			return detached && len(srv.snapshotSessions()) == 0
		})
	})

	t.Run("inHandle_with_pendingExecWaiters_onAppClosing_and_phase1Timeout", func(t *testing.T) {
		t.Parallel()

		// (a) OnAppClosing while inHandle > 0 && pendingExecWaiters > 0 + addWaiter during !phase1WaitersActive.
		app1 := newMockApp(false)
		defer app1.stop()
		w1 := newMockWindow(1, "main")
		w1.waitState.WaitersReady = false
		w1.waitState.Stable = false
		app1.windows = []*mockWindow{w1}
		srv1, err := Attach(app1)
		if err != nil {
			t.Fatal(err)
		}
		c1 := newPipeClient(t, srv1)
		if _, err := c1.Hello(agent.HelloParams{Capabilities: []string{agent.CapInteract}}); err != nil {
			t.Fatal(err)
		}
		var callNum atomic.Int32
		w1.mu.Lock()
		w1.actFn = func(corebridge.AgentActRequest) corebridge.AgentExecResult {
			if callNum.Add(1) == 2 {
				// Inside handle() while first act's execSettlement waiter is still pending.
				srv1.OnAppClosing()
				return corebridge.AgentExecResult{NextGen: 1, Executed: true}
			}
			return corebridge.AgentExecResult{NextGen: 2, Executed: true}
		}
		w1.mu.Unlock()

		firstErr := make(chan error, 1)
		go func() {
			_, err := c1.Act(agent.ActParams{Rev: 1, Target: "root", Op: agent.OpActivate})
			firstErr <- err
		}()
		waitUntil(t, time.Second, func() bool {
			ch := make(chan bool, 1)
			app1.Post(func() {
				ch <- len(srv1.waiters) == 1 && len(srv1.waiters[1].waiters) == 1
			})
			return <-ch
		})
		secondRes, err := c1.Act(agent.ActParams{Rev: 1, Target: "root", Op: agent.OpFocus})
		if err != nil || !secondRes.OK {
			t.Fatalf("second act during OnAppClosing = (%+v, %v), want OK", secondRes, err)
		}
		<-firstErr
		waitUntil(t, time.Second, func() bool {
			ch := make(chan bool, 1)
			app1.Post(func() { ch <- len(srv1.waiters) == 0 && len(srv1.snapshotSessions()) == 0 })
			return <-ch
		})

		// (b) Phase 1 timeout while inHandle > 0 && pendingExecWaiters > 0.
		app2 := newMockApp(false)
		defer app2.stop()
		w2 := newMockWindow(2, "main")
		w2.waitState.WaitersReady = false
		w2.waitState.Stable = false
		app2.windows = []*mockWindow{w2}
		srv2, err := Attach(app2)
		if err != nil {
			t.Fatal(err)
		}
		c2 := newPipeClient(t, srv2)
		if _, err := c2.Hello(agent.HelloParams{Capabilities: []string{agent.CapInteract}}); err != nil {
			t.Fatal(err)
		}
		var callNum2 atomic.Int32
		w2.mu.Lock()
		w2.actFn = func(corebridge.AgentActRequest) corebridge.AgentExecResult {
			if callNum2.Add(1) == 2 {
				srv2.DrainClose()
				srv2.finishDrainPhase1Timeout()
				return corebridge.AgentExecResult{NextGen: 1, Executed: true}
			}
			return corebridge.AgentExecResult{NextGen: 2, Executed: true}
		}
		w2.mu.Unlock()

		firstErr2 := make(chan error, 1)
		go func() {
			_, err := c2.Act(agent.ActParams{Rev: 1, Target: "root", Op: agent.OpActivate})
			firstErr2 <- err
		}()
		waitUntil(t, time.Second, func() bool {
			ch := make(chan bool, 1)
			app2.Post(func() {
				ch <- len(srv2.waiters) == 1 && len(srv2.waiters[2].waiters) == 1
			})
			return <-ch
		})
		secondErr2 := make(chan error, 1)
		go func() {
			_, err := c2.Act(agent.ActParams{Rev: 1, Target: "root", Op: agent.OpFocus})
			secondErr2 <- err
		}()
		<-firstErr2
		<-secondErr2
		waitUntil(t, time.Second, func() bool {
			ch := make(chan bool, 1)
			app2.Post(func() {
				app2.mu.Lock()
				detached := app2.hook == nil
				app2.mu.Unlock()
				ch <- detached && len(srv2.waiters) == 0 && len(srv2.snapshotSessions()) == 0
			})
			return <-ch
		})
	})

	t.Run("onWaiterTimeout_decrements_pendingExecWaiters_and_advances_drain", func(t *testing.T) {
		t.Parallel()
		app := newMockApp(false)
		defer app.stop()
		w := newMockWindow(1, "main")
		w.waitState.WaitersReady = false
		w.waitState.Stable = false
		app.windows = []*mockWindow{w}
		srv, err := Attach(app, WithActTimeout(25*time.Millisecond))
		if err != nil {
			t.Fatal(err)
		}
		c := newPipeClient(t, srv)
		if _, err := c.Hello(agent.HelloParams{Capabilities: []string{agent.CapInteract}}); err != nil {
			t.Fatal(err)
		}
		w.mu.Lock()
		w.actFn = func(corebridge.AgentActRequest) corebridge.AgentExecResult {
			return corebridge.AgentExecResult{NextGen: 2, Executed: true}
		}
		w.mu.Unlock()

		actErr := make(chan error, 1)
		go func() {
			_, err := c.Act(agent.ActParams{Rev: 1, Target: "root", Op: agent.OpActivate})
			actErr <- err
		}()
		waitUntil(t, time.Second, func() bool {
			ch := make(chan bool, 1)
			app.Post(func() { ch <- len(srv.waiters) == 1 && len(srv.waiters[1].waiters) == 1 })
			return <-ch
		})
		app.Post(func() { srv.DrainClose() })
		if err := <-actErr; agent.ErrorCode(err) != agent.ErrTimeout {
			t.Fatalf("expected ErrTimeout from onWaiterTimeout, got %v", err)
		}
		waitUntil(t, time.Second, func() bool {
			app.mu.Lock()
			detached := app.hook == nil
			app.mu.Unlock()
			return detached && len(srv.snapshotSessions()) == 0
		})
	})

	t.Run("phase1_timer_post_failure_fallback_detaches_and_closes_sessions", func(t *testing.T) {
		t.Parallel()
		app := newMockApp(false)
		defer app.stop()
		w := newMockWindow(1, "main")
		w.waitState.WaitersReady = false
		w.waitState.Stable = false
		app.windows = []*mockWindow{w}
		srv, err := Attach(app)
		if err != nil {
			t.Fatal(err)
		}
		c := newPipeClient(t, srv)
		if _, err := c.Hello(agent.HelloParams{Capabilities: []string{agent.CapInteract}}); err != nil {
			t.Fatal(err)
		}
		w.mu.Lock()
		w.actFn = func(corebridge.AgentActRequest) corebridge.AgentExecResult {
			return corebridge.AgentExecResult{NextGen: 2, Executed: true}
		}
		w.mu.Unlock()

		actErr := make(chan error, 1)
		go func() {
			_, err := c.Act(agent.ActParams{Rev: 1, Target: "root", Op: agent.OpActivate})
			actErr <- err
		}()
		waitUntil(t, time.Second, func() bool {
			ch := make(chan bool, 1)
			app.Post(func() { ch <- len(srv.waiters) == 1 && len(srv.waiters[1].waiters) == 1 })
			return <-ch
		})
		armed := make(chan struct{})
		app.Post(func() {
			srv.drainDeadline = time.Now().Add(15 * time.Millisecond)
			srv.DrainClose()
			app.rejectPost.Store(true)
			close(armed)
		})
		<-armed
		<-actErr
		waitUntil(t, time.Second, func() bool {
			app.mu.Lock()
			detached := app.hook == nil
			app.mu.Unlock()
			return detached && len(srv.snapshotSessions()) == 0
		})
	})

	t.Run("three_slow_blocking_writers_nonblocking_UI_and_shared_deadline", func(t *testing.T) {
		t.Parallel()
		app := newMockApp(false)
		defer app.stop()
		w := newMockWindow(1, "main")
		app.windows = []*mockWindow{w}
		srv, err := Attach(app)
		if err != nil {
			t.Fatal(err)
		}

		const n = 3
		writers := make([]*slowBlockingWriter, n)
		readers := make([]*io.PipeWriter, n)
		for i := range n {
			sr, cw := io.Pipe()
			sw := newSlowBlockingWriter()
			writers[i] = sw
			readers[i] = cw
			srv.Serve(sr, sw)
			// Queue one response line into each writer so runSessionWriter blocks inside Write().
			if _, err := cw.Write([]byte(`{"id":1,"method":"hello","params":{}}` + "\n")); err != nil {
				t.Fatal(err)
			}
		}
		// Wait until all 3 sessions are registered and have handled hello.
		waitUntil(t, time.Second, func() bool {
			ch := make(chan bool, 1)
			app.Post(func() {
				sessions := srv.snapshotSessions()
				if len(sessions) != n {
					ch <- false
					return
				}
				for _, s := range sessions {
					if !s.hello {
						ch <- false
						return
					}
				}
				ch <- true
			})
			return <-ch
		})
		for idx, sw := range writers {
			select {
			case <-sw.started:
			case <-time.After(time.Second):
				t.Fatalf("writer %d did not enter Write() before DrainClose", idx)
			}
		}

		// Also push a line and close client writer during Phase 2 to exercise reader exit during draining.
		start := time.Now()
		uiDone := make(chan time.Duration, 1)
		app.Post(func() {
			t0 := time.Now()
			srv.DrainClose()
			uiDone <- time.Since(t0)
		})
		uiElapsed := <-uiDone
		if uiElapsed > 40*time.Millisecond {
			t.Fatalf("DrainClose blocked UI thread for %v, want << 100ms", uiElapsed)
		}
		for _, cw := range readers {
			_, _ = cw.Write([]byte(`{"id":2,"method":"windows"}` + "\n"))
			_ = cw.Close()
		}
		waitUntil(t, time.Second, func() bool {
			return len(srv.snapshotSessions()) == 0
		})
		totalElapsed := time.Since(start)
		if totalElapsed >= 280*time.Millisecond {
			t.Fatalf("3 slow writers took %v, expected shared 100ms deadline (not serialized 300ms)", totalElapsed)
		}
	})

	t.Run("phase2_client_eof_preserves_flushing_queue", func(t *testing.T) {
		t.Parallel()
		baseApp := newMockApp(false)
		app := &countingWindowsApp{mockApp: baseApp}
		defer app.stop()
		w := newMockWindow(1, "main")
		app.windows = []*mockWindow{w}
		srv, err := Attach(app)
		if err != nil {
			t.Fatal(err)
		}
		cr, sw := io.Pipe()
		gw := newGatedPipeWriter(sw)
		sr, cw := io.Pipe()
		srv.Serve(sr, gw)
		defer cr.Close()

		// 1. Send hello and wait until runSessionWriter is blocked inside gw.Write() with response 1.
		if _, err := cw.Write([]byte(`{"id":1,"method":"hello","params":{}}` + "\n")); err != nil {
			t.Fatal(err)
		}
		select {
		case <-gw.started:
		case <-time.After(time.Second):
			t.Fatal("timed out waiting for writer to block on response 1")
		}

		// 2. Enqueue a second request (windows) so response 2 sits in state.queue while response 1 is blocked.
		// handleHello already called AgentWindows() once, so wait for the second call from handleWindows.
		if _, err := cw.Write([]byte(`{"id":2,"method":"windows"}` + "\n")); err != nil {
			t.Fatal(err)
		}
		waitUntil(t, time.Second, func() bool {
			return app.windowsCalls.Load() >= 2
		})
		// Barrier on FIFO UI loop ensures handleWindows finished enqueueResponse into state.queue.
		enqueued := make(chan struct{})
		app.Post(func() { close(enqueued) })
		<-enqueued

		drained := make(chan struct{})
		app.Post(func() {
			srv.DrainClose()
			close(drained)
		})
		<-drained
		// Client closes write side (EOF) during Phase 2 before unblocking writes; Phase 2 must preserve state.queue.
		_ = cw.Close()
		time.Sleep(10 * time.Millisecond)
		gw.unblock()

		sc := bufio.NewScanner(cr)
		for _, wantID := range []int64{1, 2} {
			if !sc.Scan() {
				t.Fatalf("expected response id=%d after client EOF during Phase 2, err=%v", wantID, sc.Err())
			}
			var resp agent.Response
			if err := json.Unmarshal(sc.Bytes(), &resp); err != nil || resp.ID != wantID || resp.Error != nil {
				t.Fatalf("unexpected response for wantID=%d: %+v err=%v", wantID, resp, err)
			}
		}
	})
}

func TestExecSettlementWaitsForStableAcrossTwoFrames(t *testing.T) {
	t.Parallel()

	// Direct unit check on waiterReadyNow: PresentedGen >= NextGen with Stable=false must NOT resolve.
	if waiterReadyNow(
		corebridge.AgentWindowWaitState{HasPresented: true, Gen: 2, PresentedGen: 2, SemRev: 1, Stable: false},
		&waiter{idle: true, tasks: false, execSettlement: true},
	) {
		t.Fatal("waiterReadyNow must require Stable=true even when PresentedGen >= NextGen")
	}
	if !waiterReadyNow(
		corebridge.AgentWindowWaitState{HasPresented: true, Gen: 3, PresentedGen: 3, SemRev: 2, Stable: true},
		&waiter{idle: true, tasks: false, execSettlement: true},
	) {
		t.Fatal("waiterReadyNow must resolve once Stable=true")
	}

	app := newMockApp(false)
	defer app.stop()
	w := newMockWindow(1, "main")
	w.waitState.Stable = false
	w.waitState.WaitersReady = true
	w.actFn = func(corebridge.AgentActRequest) corebridge.AgentExecResult {
		return corebridge.AgentExecResult{NextGen: 2, Executed: true}
	}
	app.windows = []*mockWindow{w}

	srv, err := Attach(app)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = srv.Close() }()

	c := newPipeClient(t, srv)
	if _, err := c.Hello(agent.HelloParams{Capabilities: []string{agent.CapInteract}}); err != nil {
		t.Fatal(err)
	}

	type actOut struct {
		res agent.ActResult
		err error
	}
	done := make(chan actOut, 1)
	go func() {
		res, err := c.Act(agent.ActParams{Rev: 1, Target: "btn", Op: agent.OpActivate})
		done <- actOut{res: res, err: err}
	}()
	waitUntil(t, time.Second, func() bool {
		ch := make(chan bool, 1)
		app.Post(func() {
			ch <- len(srv.waiters) == 1 && len(srv.waiters[1].waiters) == 1
		})
		return <-ch
	})

	// Frame 1 commits NextGen=2, but follow-up work (e.g. OpFocus / OnMount) keeps Stable=false.
	// Waiter MUST stay pending and not return stale Rev=1 early.
	stillPending := make(chan bool, 1)
	app.Post(func() {
		w.mu.Lock()
		w.waitState.Gen = 2
		w.waitState.PresentedGen = 2
		w.waitState.SemRev = 1
		w.waitState.Stable = false
		w.waitState.WaitersReady = true
		w.mu.Unlock()
		srv.OnResolveWaiters(w)
		stillPending <- len(srv.waiters) == 1 && len(srv.waiters[1].waiters) == 1
	})
	if !<-stillPending {
		t.Fatal("frame 1 with PresentedGen>=NextGen and Stable=false resolved exec waiter prematurely")
	}
	select {
	case out := <-done:
		t.Fatalf("Act returned prematurely after frame 1 before Stable=true: %+v", out)
	case <-time.After(20 * time.Millisecond):
	}

	// Frame 2 finishes semantic settlement (SemRev=2, Stable=true) -> waiter resolves with Rev=2.
	app.Post(func() {
		w.mu.Lock()
		w.waitState.Gen = 3
		w.waitState.PresentedGen = 3
		w.waitState.SemRev = 2
		w.waitState.Stable = true
		w.waitState.WaitersReady = true
		w.mu.Unlock()
		srv.OnResolveWaiters(w)
	})
	select {
	case out := <-done:
		if out.err != nil || !out.res.OK || out.res.Rev != 2 {
			t.Fatalf("Act after frame 2 settlement = %+v, want OK/Rev=2", out)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for Act after Stable=true")
	}
}
