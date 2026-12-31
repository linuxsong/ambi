package dev_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image/png"
	"io"
	"net"
	"os"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/linuxsong/ambi/agent"
	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/dev"
)

// Compile-time public API signature locks (D4476 #3, D4663 #S9, ADR-128).
var (
	_ func(*core.App, ...dev.AgentOption) (*dev.AgentServer, error) = dev.AttachAgent
	_ func(*dev.Headless) *agent.Client                             = (*dev.Headless).Agent
)

type devHookComp struct {
	onMount   func(*core.Cx)
	onUnmount func()
}

func (c *devHookComp) Build(*core.Cx) core.Element { return nil }

func (c *devHookComp) OnMount(cx *core.Cx) {
	if c.onMount != nil {
		c.onMount(cx)
	}
}

func (c *devHookComp) OnUnmount() {
	if c.onUnmount != nil {
		c.onUnmount()
	}
}

type blockingWriter struct {
	startedOnce sync.Once
	started     chan struct{}
	release     chan struct{}
	closed      atomic.Bool
}

func newBlockingWriter() *blockingWriter {
	return &blockingWriter{
		started: make(chan struct{}),
		release: make(chan struct{}),
	}
}

func (w *blockingWriter) Write(p []byte) (int, error) {
	w.startedOnce.Do(func() { close(w.started) })
	<-w.release
	if w.closed.Load() {
		return 0, io.ErrClosedPipe
	}
	return len(p), nil
}

func (w *blockingWriter) Close() error {
	if w.closed.CompareAndSwap(false, true) {
		close(w.release)
	}
	return nil
}

func mustHello(t *testing.T, c *agent.Client, caps ...string) agent.HelloResult {
	t.Helper()
	res, err := c.Hello(agent.HelloParams{Client: "dev-test", Capabilities: caps})
	if err != nil {
		t.Fatalf("Hello(%v) failed: %v", caps, err)
	}
	return res
}

func assertAgentErrCode(t *testing.T, err error, want string) {
	t.Helper()
	aerr, ok := errors.AsType[*agent.Error](err)
	if !ok || aerr == nil || aerr.Code != want {
		t.Fatalf("err = %v, want *agent.Error{Code:%q}", err, want)
	}
}

func TestDevAttachAgentLifecycleAndHeadlessCloseGuards(t *testing.T) {
	// 1. AttachAgent rejects nil and closed Apps.
	if srv, err := dev.AttachAgent(nil); err == nil || srv != nil {
		t.Fatalf("AttachAgent(nil) = (%v, %v), want error", srv, err)
	}
	closedH := dev.NewHeadless(core.Div())
	closedApp := closedH.App()
	closedH.Close()
	if srv, err := dev.AttachAgent(closedApp); err == nil || srv != nil {
		t.Fatalf("AttachAgent(closedApp) = (%v, %v), want error", srv, err)
	}

	// 2. Nil and zero-value AgentServer guards.
	var nilSrv *dev.AgentServer
	var zeroSrv dev.AgentServer
	for _, srv := range []*dev.AgentServer{nilSrv, &zeroSrv} {
		if err := srv.Start("stdio"); err == nil {
			t.Fatal("nil/zero AgentServer.Start must fail")
		}
		srv.Serve(nil, nil)
		srv.ServeConn(nil)
		c1, c2 := net.Pipe()
		srv.ServeConn(c1)
		var buf [1]byte
		if _, err := c2.Read(buf[:]); err == nil {
			t.Fatal("nil/zero AgentServer.ServeConn must close non-nil conn")
		}
		_ = c2.Close()
		if err := srv.Close(); err != nil {
			t.Fatalf("nil/zero AgentServer.Close = %v, want nil", err)
		}
	}

	// 3. Live AttachAgent: Start(""), Start(invalid), Start("unix:..."), Serve, ServeConn, Close.
	hLive := dev.NewHeadless(core.Text("Hello").ID("lbl"), dev.WithTitle("Attach Win"))
	defer hLive.Close()

	srv, err := dev.AttachAgent(hLive.App())
	if err != nil {
		t.Fatalf("AttachAgent(live) failed: %v", err)
	}
	if err := srv.Start(""); err != nil {
		t.Fatalf("Start(\"\") = %v, want nil", err)
	}
	if err := srv.Start("bad://spec"); err == nil {
		t.Fatal("Start(bad://spec) must fail")
	}
	var sockPath string
	var clientsToRun []*agent.Client
	if runtime.GOOS != "js" && runtime.GOOS != "windows" {
		sockPath = fmt.Sprintf("/tmp/ambi-dev-%d-%d.sock", os.Getpid(), time.Now().UnixNano())
		t.Cleanup(func() { _ = os.Remove(sockPath) })
		if err := srv.Start("unix:" + sockPath); err != nil {
			t.Fatalf("Start(unix) failed: %v", err)
		}
		connUnix, err := net.Dial("unix", sockPath)
		if err != nil {
			t.Fatalf("dial unix socket failed: %v", err)
		}
		clientsToRun = append(clientsToRun, agent.NewClient(connUnix, connUnix))
	}

	// Connect via ServeConn(net.Pipe) and Serve(io.Pipe) while pumping UI.
	pipeServer, pipeClient := net.Pipe()
	srv.ServeConn(pipeServer)
	clientsToRun = append(clientsToRun, agent.NewClient(pipeClient, pipeClient))

	c2sR, c2sW := io.Pipe()
	s2cR, s2cW := io.Pipe()
	srv.Serve(c2sR, s2cW)
	clientsToRun = append(clientsToRun, agent.NewClient(s2cR, c2sW))

	doneCh := make(chan error, len(clientsToRun))
	runClient := func(c *agent.Client) {
		if _, herr := c.Hello(agent.HelloParams{Client: "attach-probe", Capabilities: []string{agent.CapRead}}); herr != nil {
			doneCh <- herr
			return
		}
		if _, oerr := c.Observe(agent.ObserveParams{}); oerr != nil {
			doneCh <- oerr
			return
		}
		doneCh <- nil
	}
	for _, cl := range clientsToRun {
		go runClient(cl)
	}

	deadline := time.Now().Add(3 * time.Second)
	completed := 0
	for completed < len(clientsToRun) && time.Now().Before(deadline) {
		hLive.Run(nil)
		select {
		case cerr := <-doneCh:
			if cerr != nil {
				t.Fatalf("AttachAgent client call failed: %v", cerr)
			}
			completed++
		case <-time.After(5 * time.Millisecond):
		}
	}
	if completed != len(clientsToRun) {
		t.Fatalf("only %d/%d AttachAgent clients completed", completed, len(clientsToRun))
	}
	for _, cl := range clientsToRun {
		_ = cl.Close()
	}
	if err := srv.Close(); err != nil {
		t.Fatalf("srv.Close failed: %v", err)
	}
	if sockPath != "" {
		if _, statErr := os.Stat(sockPath); !os.IsNotExist(statErr) {
			t.Fatalf("unix socket still exists after Close: %v", statErr)
		}
	}

	// 4. Headless.Agent() guards: nil, zero, closed, and closed-App (agentSrv == nil vs != nil).
	var nilH *dev.Headless
	var zeroH dev.Headless
	nilH.Close()
	zeroH.Close()
	for _, badH := range []*dev.Headless{nilH, &zeroH, closedH} {
		c := badH.Agent()
		if c == nil {
			t.Fatal("Headless.Agent() must never return nil")
		}
		if _, herr := c.Hello(agent.HelloParams{Client: "bad"}); herr == nil {
			t.Fatal("closed/nil Headless.Agent() must return already-closed client")
		}
		_ = c.Close()
	}

	// Shared App closed by owner while peer Headless has agentSrv == nil vs != nil.
	owner1 := dev.NewHeadless(core.Div())
	peerNoSrv := dev.NewHeadlessApp(owner1.App(), dev.WithRoot(core.Div()))
	owner1.Close()
	cNoSrv := peerNoSrv.Agent()
	if cNoSrv == nil {
		t.Fatal("peerNoSrv.Agent() must never return nil")
	}
	if _, herr := cNoSrv.Hello(agent.HelloParams{Client: "closed-app-nil-srv"}); herr == nil {
		t.Fatal("closed App peer (agentSrv == nil) must return already-closed client")
	}
	_ = cNoSrv.Close()
	peerNoSrv.Close()

	owner2 := dev.NewHeadless(core.Div())
	peerWithSrv := dev.NewHeadlessApp(owner2.App(), dev.WithRoot(core.Div()))
	cBefore := peerWithSrv.Agent()
	mustHello(t, cBefore, agent.CapRead)
	owner2.Close()
	cAfter := peerWithSrv.Agent()
	if cAfter == nil {
		t.Fatal("peerWithSrv.Agent() must never return nil")
	}
	if _, herr := cAfter.Hello(agent.HelloParams{Client: "closed-app-with-srv"}); herr == nil {
		t.Fatal("closed App peer (agentSrv != nil) must return already-closed client")
	}
	_ = cBefore.Close()
	_ = cAfter.Close()
	peerWithSrv.Close()

	// 5. Independent client Close() leaves sibling clients healthy.
	cA := hLive.Agent()
	cB := hLive.Agent()
	mustHello(t, cA, agent.CapRead)
	mustHello(t, cB, agent.CapRead)
	if err := cA.Close(); err != nil {
		t.Fatalf("cA.Close failed: %v", err)
	}
	if _, err := cB.Observe(agent.ObserveParams{}); err != nil {
		t.Fatalf("cB.Observe after cA.Close failed: %v", err)
	}
	_ = cB.Close()

	// 6. Build-phase h.Close() panic rolls back h.closed and h.agentSrv so h remains usable.
	closeInBuild := core.NewState(false)
	var hBuild *dev.Headless
	hBuild = dev.NewHeadless(core.Func(func(cx *core.Cx) core.Element {
		if closeInBuild.Get(cx) {
			hBuild.Close()
		}
		return core.Text("alive").ID("alive-lbl")
	}))
	cBuild := hBuild.Agent()
	mustHello(t, cBuild, agent.CapRead)

	closeInBuild.Set(true)
	panicked := false
	func() {
		defer func() {
			if recover() != nil {
				panicked = true
			}
		}()
		hBuild.Frame()
	}()
	if !panicked {
		t.Fatal("expected lifecycle panic when h.Close() is called during Build")
	}
	closeInBuild.Set(false)
	hBuild.Frame()

	if obs, oerr := cBuild.Observe(agent.ObserveParams{}); oerr != nil || obs.Tree == nil {
		t.Fatalf("existing Agent client failed after Build Close rollback: obs=%+v err=%v", obs, oerr)
	}
	cBuild2 := hBuild.Agent()
	mustHello(t, cBuild2, agent.CapRead)
	if _, oerr := cBuild2.Observe(agent.ObserveParams{}); oerr != nil {
		t.Fatalf("fresh Agent client failed after Build Close rollback: %v", oerr)
	}
	_ = cBuild.Close()
	_ = cBuild2.Close()
	hBuild.Close()
}

func TestAgentFlushMidwayDowngradeAndHiddenCap(t *testing.T) {
	downgradeOnMount := core.NewState(false)
	clicks := 0
	var appRef *core.App

	h := dev.NewHeadless(core.Func(func(cx *core.Cx) core.Element {
		children := []core.Element{
			core.WithSemantics(
				core.NewSemantics().Role(core.RoleButton).OnActivate(func(*core.Cx) {
					clicks++
				}).Build(),
				core.Div().ID("act-btn"),
			),
		}
		if downgradeOnMount.Get(cx) {
			children = append(children, core.Mount(func(*core.InitContext) *devHookComp {
				return &devHookComp{onMount: func(*core.Cx) {
					appRef.SetAgentCapability(core.Read)
				}}
			}))
		}
		return core.Column(children...)
	}))
	defer h.Close()
	appRef = h.App()
	appRef.SetAgentCapability(core.Mutate)

	c := h.Agent()
	defer c.Close()
	hello1 := mustHello(t, c, agent.CapRead, agent.CapInteract, agent.CapMutate, agent.CapSensitive)
	if len(hello1.Granted) != 3 || hello1.Granted[len(hello1.Granted)-1] != agent.CapMutate {
		t.Fatalf("initial Granted = %v, want up to mutate", hello1.Granted)
	}

	// Inactive window still accepts Act when visible and cap is satisfied.
	h.SetWindowActive(false)
	obs, err := c.Observe(agent.ObserveParams{})
	if err != nil {
		t.Fatalf("Observe failed: %v", err)
	}
	if res, aerr := c.Act(agent.ActParams{Rev: obs.Rev, Target: "act-btn", Op: agent.OpActivate}); aerr != nil || !res.OK || clicks != 1 {
		t.Fatalf("inactive Act = (%+v, %v) clicks=%d", res, aerr, clicks)
	}

	// Out-of-range SetAgentHiddenWindowCapability clamps safely without panicking.
	appRef.SetAgentHiddenWindowCapability(core.Capability(99))
	appRef.SetAgentHiddenWindowCapability(core.Read)

	// Mid-flush downgrade: pending state mounts a component whose OnMount downgrades App cap to Read.
	obs, err = c.Observe(agent.ObserveParams{})
	if err != nil {
		t.Fatalf("Observe failed: %v", err)
	}
	downgradeOnMount.Set(true)
	_, actErr := c.Act(agent.ActParams{Rev: obs.Rev, Target: "act-btn", Op: agent.OpActivate})
	assertAgentErrCode(t, actErr, agent.ErrDenied)
	if clicks != 1 {
		t.Fatalf("clicks after mid-flush downgrade = %d, want 1", clicks)
	}

	// Raising App cap to Sensitive later must NOT escalate past previously negotiated Mutate,
	// and repeat Hello is monotonic non-increasing.
	appRef.SetAgentCapability(core.Sensitive)
	hello2 := mustHello(t, c, agent.CapRead, agent.CapInteract, agent.CapMutate, agent.CapSensitive)
	if len(hello2.Granted) != 3 || hello2.Granted[len(hello2.Granted)-1] != agent.CapMutate {
		t.Fatalf("repeat Hello escalated past Mutate: %v", hello2.Granted)
	}
	hello3 := mustHello(t, c, agent.CapInteract)
	if len(hello3.Granted) != 2 || hello3.Granted[len(hello3.Granted)-1] != agent.CapInteract {
		t.Fatalf("repeat Hello(Interact) = %v, want up to interact", hello3.Granted)
	}
	hello4 := mustHello(t, c, agent.CapMutate)
	if len(hello4.Granted) != 2 || hello4.Granted[len(hello4.Granted)-1] != agent.CapInteract {
		t.Fatalf("repeat Hello(Mutate) after downgrade to Interact escalated: %v", hello4.Granted)
	}
}

func TestHeadlessAgentCooperativePumpConcurrentRaceStress(t *testing.T) {
	var w1Hits, w2Hits atomic.Int64
	w1State := core.NewState(0)
	w2State := core.NewState(0)
	pingAct := core.NewAction("stress.ping", core.Interact)

	h1 := dev.NewHeadless(core.Func(func(cx *core.Cx) core.Element {
		v := w1State.Get(cx)
		return core.WithSemantics(
			core.NewSemantics().Role(core.RoleButton).Label(fmt.Sprintf("w1-%d", v)).OnActivate(func(*core.Cx) {
				w1Hits.Add(1)
				w1State.Set(w1State.Peek() + 1)
			}).Build(),
			core.Div().ID("w1-btn").On(pingAct.Handle(func(*core.Cx) error { return nil })),
		)
	}), dev.WithTitle("Stress 1"))
	defer h1.Close()

	h2 := dev.NewHeadlessApp(h1.App(), dev.WithTitle("Stress 2"), dev.WithRoot(core.Func(func(cx *core.Cx) core.Element {
		v := w2State.Get(cx)
		return core.WithSemantics(
			core.NewSemantics().Role(core.RoleButton).Label(fmt.Sprintf("w2-%d", v)).OnActivate(func(*core.Cx) {
				w2Hits.Add(1)
				w2State.Set(w2State.Peek() + 1)
			}).Build(),
			core.Div().ID("w2-btn").On(pingAct.Handle(func(*core.Cx) error { return nil })),
		)
	})))
	defer h2.Close()

	cUI := h1.Agent()
	defer cUI.Close()
	hello := mustHello(t, cUI, agent.CapMutate)
	if len(hello.Windows) != 2 {
		t.Fatalf("Windows = %+v, want 2", hello.Windows)
	}
	w1ID, w2ID := hello.Windows[0].ID, hello.Windows[1].ID

	const workers = 8
	clients := make([]*agent.Client, workers)
	for i := range workers {
		if i%2 == 0 {
			clients[i] = h1.Agent()
		} else {
			clients[i] = h2.Agent()
		}
		cl := clients[i]
		t.Cleanup(func() { _ = cl.Close() })
		mustHello(t, cl, agent.CapMutate)
	}

	var wg sync.WaitGroup
	errCh := make(chan error, workers)
	for idx := range workers {
		wg.Add(1)
		go func(workerIdx int, client *agent.Client) {
			defer wg.Done()
			targetWin := w1ID
			targetEl := "w1-btn"
			if workerIdx%2 == 1 {
				targetWin = w2ID
				targetEl = "w2-btn"
			}
			for iter := range 10 {
				obs, oerr := client.Observe(agent.ObserveParams{Window: targetWin})
				if oerr != nil {
					errCh <- fmt.Errorf("worker %d observe %d: %w", workerIdx, iter, oerr)
					return
				}
				if _, ierr := client.Invoke(agent.InvokeParams{Window: targetWin, Action: "stress.ping", Target: targetEl}); ierr != nil {
					errCh <- fmt.Errorf("worker %d invoke %d: %w", workerIdx, iter, ierr)
					return
				}
				// Concurrent workers may observe stale rev if another worker mutated the same window; retry on stale.
				if _, aerr := client.Act(agent.ActParams{Window: targetWin, Rev: obs.Rev, Target: targetEl, Op: agent.OpActivate}); aerr != nil {
					if ae, ok := errors.AsType[*agent.Error](aerr); !ok || ae.Code != agent.ErrStale {
						errCh <- fmt.Errorf("worker %d act %d: %w", workerIdx, iter, aerr)
						return
					}
				}
			}
		}(idx, clients[idx])
	}

	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()

	// UI goroutine concurrently runs cooperative client calls while pumping shared App.
	for {
		select {
		case <-done:
			goto finished
		default:
		}
		if _, err := cUI.Windows(); err != nil {
			t.Fatalf("UI Windows() failed: %v", err)
		}
		if _, err := cUI.Observe(agent.ObserveParams{Window: w2ID}); err != nil {
			t.Fatalf("UI Observe(w2) failed: %v", err)
		}
		time.Sleep(time.Millisecond)
	}

finished:
	close(errCh)
	for err := range errCh {
		t.Fatalf("concurrent worker error: %v", err)
	}
	if w1Hits.Load() == 0 || w2Hits.Load() == 0 {
		t.Fatalf("expected mutations on both windows, got w1=%d w2=%d", w1Hits.Load(), w2Hits.Load())
	}
}

func TestHeadlessAgentPumpWallTimerAndContinuousAnimNoSpin(t *testing.T) {
	// 1. Wall-clock Cx.After wakes UI-thread Wait via ExtWakeCh without spinning.
	status := core.NewState("waiting")
	taskDone := core.NewState(false)
	h := dev.NewHeadless(core.Func(func(cx *core.Cx) core.Element {
		return core.Column(
			core.Text(status.Get(cx)).ID("status-txt"),
			core.WithSemantics(
				core.NewSemantics().Role(core.RoleButton).OnActivate(func(cbCx *core.Cx) {
					cbCx.After(25*time.Millisecond, func(*core.Cx) {
						status.Set("timer-fired")
					})
				}).Build(),
				core.Div().ID("arm-timer-btn"),
			),
			core.WithSemantics(
				core.NewSemantics().Role(core.RoleButton).OnActivate(func(cbCx *core.Cx) {
					cbCx.Task("short-task", func(core.TaskContext) func(*core.Cx) {
						time.Sleep(15 * time.Millisecond)
						return func(*core.Cx) {
							taskDone.Set(true)
						}
					})
				}).Build(),
				core.Div().ID("arm-task-btn"),
			),
		)
	}))
	defer h.Close()

	c := h.Agent()
	defer c.Close()
	mustHello(t, c, agent.CapMutate)

	obs0, err := c.Observe(agent.ObserveParams{})
	if err != nil {
		t.Fatalf("Observe failed: %v", err)
	}
	if _, err := c.Act(agent.ActParams{Rev: obs0.Rev, Target: "arm-timer-btn", Op: agent.OpActivate}); err != nil {
		t.Fatalf("arm-timer Act failed: %v", err)
	}
	rendersBefore := h.Counters().Renders
	waitRes, err := c.Wait(agent.WaitParams{AfterRev: obs0.Rev, Idle: true, TimeoutMS: 2000})
	if err != nil || waitRes.Rev <= obs0.Rev {
		t.Fatalf("wall timer Wait = (%+v, %v), want rev > %d", waitRes, err, obs0.Rev)
	}
	if status.Peek() != "timer-fired" {
		t.Fatalf("status = %q, want timer-fired", status.Peek())
	}
	// At most 1-2 frames rendered for the timer firing (zero spin).
	if delta := h.Counters().Renders - rendersBefore; delta > 3 {
		t.Fatalf("excessive renders during wall-clock timer Wait: delta=%d", delta)
	}

	// 2. Async task + Wait(Idle: true) settles cleanly and does not spin while waiting.
	obs1, err := c.Observe(agent.ObserveParams{})
	if err != nil {
		t.Fatalf("Observe failed: %v", err)
	}
	if _, err := c.Act(agent.ActParams{Rev: obs1.Rev, Target: "arm-task-btn", Op: agent.OpActivate}); err != nil {
		t.Fatalf("arm-task Act failed: %v", err)
	}
	if _, err := c.Wait(agent.WaitParams{Idle: true, TimeoutMS: 2000}); err != nil {
		t.Fatalf("task Wait(Idle) failed: %v", err)
	}
	if !taskDone.Peek() {
		t.Fatal("expected async task completion before Wait(Idle) returned")
	}

	// 3. Waiting for an unmet revision blocks on ExtWakeCh without spinning frames.
	rendersIdle := h.Counters().Renders
	_, timeoutErr := c.Wait(agent.WaitParams{AfterRev: obs1.Rev + 999, TimeoutMS: 60})
	assertAgentErrCode(t, timeoutErr, agent.ErrTimeout)
	if got := h.Counters().Renders; got != rendersIdle {
		t.Fatalf("spurious frames rendered during idle Wait: before=%d after=%d", rendersIdle, got)
	}
}

func TestHeadlessAgentReentrantCallbackAndCtxCancel(t *testing.T) {
	var c *agent.Client
	var reentrantErr error

	h := dev.NewHeadless(core.WithSemantics(
		core.NewSemantics().Role(core.RoleButton).OnActivate(func(*core.Cx) {
			_, reentrantErr = c.Observe(agent.ObserveParams{})
		}).Build(),
		core.Div().ID("reent-btn"),
	))
	defer h.Close()

	c = h.Agent()
	defer c.Close()
	mustHello(t, c, agent.CapMutate)

	// 1. Reentrant Agent call inside Act callback fails fast without deadlock; outer Act succeeds.
	obs, err := c.Observe(agent.ObserveParams{})
	if err != nil {
		t.Fatalf("Observe failed: %v", err)
	}
	res, err := c.Act(agent.ActParams{Rev: obs.Rev, Target: "reent-btn", Op: agent.OpActivate})
	if err != nil || !res.OK {
		t.Fatalf("outer Act = (%+v, %v), want OK", res, err)
	}
	if reentrantErr == nil || !strings.Contains(reentrantErr.Error(), "reentrantly") {
		t.Fatalf("reentrantErr = %v, want reentrant error", reentrantErr)
	}

	// 2. Reentrant Agent calls inside Window.Run and App.Batch fail fast without deadlock.
	var runReentErr, batchReentErr error
	if !h.Window().Run(func(*core.Cx) {
		_, runReentErr = c.Observe(agent.ObserveParams{})
	}) {
		t.Fatal("Window.Run returned false")
	}
	if runReentErr == nil || !strings.Contains(runReentErr.Error(), "reentrantly") {
		t.Fatalf("Window.Run reentrantErr = %v, want reentrant error", runReentErr)
	}
	h.App().Batch(func() {
		_, batchReentErr = c.Observe(agent.ObserveParams{})
	})
	if batchReentErr == nil || !strings.Contains(batchReentErr.Error(), "reentrantly") {
		t.Fatalf("Batch reentrantErr = %v, want reentrant error", batchReentErr)
	}

	// 3. Context cancellation on UI thread WaitResponse unblocks promptly and keeps client healthy.
	preCanceled, cancelPre := context.WithCancel(context.Background())
	cancelPre()
	if _, cerr := c.ObserveContext(preCanceled, agent.ObserveParams{}); !errors.Is(cerr, context.Canceled) {
		t.Fatalf("UI pre-canceled ObserveContext = %v, want context.Canceled", cerr)
	}
	ctxUI, cancelUI := context.WithCancel(context.Background())
	go func() {
		time.Sleep(25 * time.Millisecond)
		cancelUI()
	}()
	if _, cerr := c.WaitContext(ctxUI, agent.WaitParams{AfterRev: obs.Rev + 100, TimeoutMS: 5000}); !errors.Is(cerr, context.Canceled) {
		t.Fatalf("UI WaitContext cancel = %v, want context.Canceled", cerr)
	}
	if _, err := c.Observe(agent.ObserveParams{}); err != nil {
		t.Fatalf("Observe after UI ctx cancel failed: %v", err)
	}

	// 4. Context cancellation on background goroutine waitResponseBlocking.
	cBg := h.Agent()
	defer cBg.Close()
	mustHello(t, cBg, agent.CapRead)
	ctxBg, cancelBg := context.WithCancel(context.Background())
	bgErrCh := make(chan error, 1)
	go func() {
		_, werr := cBg.WaitContext(ctxBg, agent.WaitParams{AfterRev: obs.Rev + 100, TimeoutMS: 5000})
		bgErrCh <- werr
	}()
	time.Sleep(25 * time.Millisecond)
	cancelBg()
	if cerr := <-bgErrCh; !errors.Is(cerr, context.Canceled) {
		t.Fatalf("BG WaitContext cancel = %v, want context.Canceled", cerr)
	}
}

func TestHeadlessAgentCloseUnmountPanicStillDrains(t *testing.T) {
	h := dev.NewHeadless(core.Column(
		core.Text("bye").ID("bye-lbl"),
		core.Mount(func(*core.InitContext) *devHookComp {
			return &devHookComp{onUnmount: func() {
				panic("unmount boom")
			}}
		}),
	))

	c := h.Agent()
	defer c.Close()
	mustHello(t, c, agent.CapRead)
	if _, err := c.Observe(agent.ObserveParams{}); err != nil {
		t.Fatalf("pre-close Observe failed: %v", err)
	}

	var recovered any
	func() {
		defer func() { recovered = recover() }()
		h.Close()
	}()
	if recovered != "unmount boom" {
		t.Fatalf("recovered panic = %v, want \"unmount boom\"", recovered)
	}

	// Server was drained despite the unmount panic; subsequent calls fail promptly with closed error.
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if _, err := c.ObserveContext(ctx, agent.ObserveParams{}); err == nil {
		t.Fatal("expected Observe after unmount-panic Close to fail")
	}
}

func TestHeadlessAgentCloseInCallbackAndAppClosingDrain(t *testing.T) {
	// 1. Shared App: h1.Agent() invokes Act on h2 whose OnMount closes h1.
	// Phase 1 non-blocking drain must keep h2's exec waiter alive and deliver ActResult{OK: true}.
	owner := dev.NewHeadless(core.Div(), dev.WithTitle("Owner"))
	defer owner.Close()

	h1 := dev.NewHeadlessApp(owner.App(), dev.WithTitle("H1"), dev.WithRoot(core.Text("h1").ID("h1-lbl")))

	mountCloseH1 := core.NewState(false)
	h2 := dev.NewHeadlessApp(owner.App(), dev.WithTitle("H2"), dev.WithRoot(core.Func(func(cx *core.Cx) core.Element {
		children := []core.Element{
			core.WithSemantics(
				core.NewSemantics().Role(core.RoleButton).OnActivate(func(*core.Cx) {
					mountCloseH1.Set(true)
				}).Build(),
				core.Div().ID("h2-btn"),
			),
		}
		if mountCloseH1.Get(cx) {
			children = append(children, core.Mount(func(*core.InitContext) *devHookComp {
				return &devHookComp{onMount: func(*core.Cx) {
					h1.Close()
				}}
			}))
		}
		return core.Column(children...)
	})))
	defer h2.Close()

	c1 := h1.Agent()
	defer c1.Close()
	hello := mustHello(t, c1, agent.CapMutate)
	var w2ID string
	for _, win := range hello.Windows {
		if win.Title == "H2" {
			w2ID = win.ID
		}
	}
	if w2ID == "" {
		t.Fatalf("missing H2 in windows: %+v", hello.Windows)
	}
	obs2, err := c1.Observe(agent.ObserveParams{Window: w2ID})
	if err != nil {
		t.Fatalf("Observe(H2) failed: %v", err)
	}
	actRes, err := c1.Act(agent.ActParams{Window: w2ID, Rev: obs2.Rev, Target: "h2-btn", Op: agent.OpActivate})
	if err != nil || !actRes.OK {
		t.Fatalf("Act on H2 closing H1 in OnMount = (%+v, %v), want OK", actRes, err)
	}
	// After Phase 2 drain completes, further calls on c1 fail as closed.
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if _, err := c1.ObserveContext(ctx, agent.ObserveParams{Window: w2ID}); err == nil {
		t.Fatal("expected c1 to be closed after H1 DrainClose")
	}

	// 2. Solo Headless owning App: Act callback closes hSolo (destroying App).
	// WaitResponse transitions to waitResponseBlocking (!AppCanAttach) and receives flushed OK.
	var hSolo *dev.Headless
	hSolo = dev.NewHeadless(core.WithSemantics(
		core.NewSemantics().Role(core.RoleButton).OnActivate(func(*core.Cx) {
			hSolo.Close()
		}).Build(),
		core.Div().ID("self-close-btn"),
	))
	cSolo := hSolo.Agent()
	defer cSolo.Close()
	mustHello(t, cSolo, agent.CapMutate)
	obsSolo, err := cSolo.Observe(agent.ObserveParams{})
	if err != nil {
		t.Fatalf("Observe(solo) failed: %v", err)
	}
	soloRes, err := cSolo.Act(agent.ActParams{Rev: obsSolo.Rev, Target: "self-close-btn", Op: agent.OpActivate})
	if err != nil || !soloRes.OK {
		t.Fatalf("self-closing Act = (%+v, %v), want OK", soloRes, err)
	}
	ctx2, cancel2 := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel2()
	if _, err := cSolo.ObserveContext(ctx2, agent.ObserveParams{}); err == nil {
		t.Fatal("expected cSolo to be closed after App closing drain")
	}
}

func TestAgentOnAppClosing100msDrainAndReplay2048(t *testing.T) {
	// 1. Multiple slow blocking writers: OnAppClosing / DrainClose returns immediately on UI thread (<< 100ms).
	hSlow := dev.NewHeadless(core.Text("slow").ID("slow-lbl"))
	srv, err := dev.AttachAgent(hSlow.App())
	if err != nil {
		t.Fatalf("AttachAgent failed: %v", err)
	}

	writers := make([]*blockingWriter, 3)
	pipeWriters := make([]*io.PipeWriter, 3)
	for i := range writers {
		r, w := io.Pipe()
		bw := newBlockingWriter()
		writers[i] = bw
		pipeWriters[i] = w
		srv.Serve(r, bw)
		// Send a hello request so each session writer blocks in bw.Write on the response.
		go func(pw *io.PipeWriter) {
			_, _ = io.WriteString(pw, `{"id":1,"method":"hello","params":{"client":"slow"}}`+"\n")
		}(w)
	}
	defer func() {
		for i := range writers {
			_ = writers[i].Close()
			_ = pipeWriters[i].Close()
		}
	}()

	// Pump until all 3 slow writers have started blocking inside Write.
	waitDeadline := time.Now().Add(2 * time.Second)
	for _, bw := range writers {
		for {
			hSlow.Run(nil)
			select {
			case <-bw.started:
				goto nextWriter
			case <-time.After(2 * time.Millisecond):
				if time.Now().After(waitDeadline) {
					t.Fatal("timed out waiting for slow writer to start")
				}
			}
		}
	nextWriter:
	}

	start := time.Now()
	hSlow.Close()
	elapsed := time.Since(start)
	if elapsed >= 80*time.Millisecond {
		t.Fatalf("hSlow.Close() blocked UI thread for %v (want << 100ms non-blocking drain)", elapsed)
	}

	// 2. 2048 / 2049 FIFO replay cache verification.
	execCount := 0
	hReplay := dev.NewHeadless(core.WithSemantics(
		core.NewSemantics().Role(core.RoleButton).OnActivate(func(*core.Cx) {
			execCount++
		}).Build(),
		core.Div().ID("rep-btn"),
	))
	defer hReplay.Close()

	c := hReplay.Agent()
	defer c.Close()
	mustHello(t, c, agent.CapMutate)
	obs, err := c.Observe(agent.ObserveParams{})
	if err != nil {
		t.Fatalf("Observe failed: %v", err)
	}

	// Request 0 executes once and replays from cache.
	if _, err := c.Act(agent.ActParams{Rev: obs.Rev, Target: "rep-btn", Op: agent.OpActivate, RequestID: "req-0"}); err != nil {
		t.Fatalf("req-0 failed: %v", err)
	}
	if _, err := c.Act(agent.ActParams{Rev: obs.Rev, Target: "rep-btn", Op: agent.OpActivate, RequestID: "req-0"}); err != nil {
		t.Fatalf("req-0 replay failed: %v", err)
	}
	if execCount != 1 {
		t.Fatalf("execCount after req-0 replay = %d, want 1", execCount)
	}

	// Fill 2048 more distinct request IDs ("req-1" .. "req-2048") to evict "req-0" FIFO.
	for i := 1; i <= 2048; i++ {
		reqID := fmt.Sprintf("req-%d", i)
		if _, err := c.Act(agent.ActParams{Rev: obs.Rev, Target: "rep-btn", Op: agent.OpActivate, RequestID: reqID}); err != nil {
			t.Fatalf("%s failed: %v", reqID, err)
		}
	}
	if execCount != 2049 {
		t.Fatalf("execCount after 2049 distinct reqs = %d, want 2049", execCount)
	}

	// "req-2048" is still cached; "req-0" was evicted and re-executes.
	if _, err := c.Act(agent.ActParams{Rev: obs.Rev, Target: "rep-btn", Op: agent.OpActivate, RequestID: "req-2048"}); err != nil {
		t.Fatalf("req-2048 replay failed: %v", err)
	}
	if execCount != 2049 {
		t.Fatalf("req-2048 should have replayed from cache, execCount = %d", execCount)
	}
	if _, err := c.Act(agent.ActParams{Rev: obs.Rev, Target: "rep-btn", Op: agent.OpActivate, RequestID: "req-0"}); err != nil {
		t.Fatalf("req-0 post-eviction failed: %v", err)
	}
	if execCount != 2050 {
		t.Fatalf("req-0 should have evicted at 2049th entry, execCount = %d, want 2050", execCount)
	}
}

func TestDevAgentRedactedScreenshotReuse(t *testing.T) {
	green := core.RGB(0x00FF00)
	red := core.RGB(0xFF0000)
	root := core.Row(
		core.Div().ID("pub-box").Style(core.NewStyle().Width(40).Height(40).Background(green).Build()),
		core.Div().ID("priv-box").Private().Style(core.NewStyle().Width(40).Height(40).Background(red).Build()),
	).Style(core.NewStyle().Width(80).Height(40).Build())

	h := dev.NewHeadless(root, dev.WithSize(80, 40))
	defer h.Close()
	h.App().SetAgentCapability(core.Sensitive)

	// 1. Read-level session receives redacted screenshot (public green intact, private red masked to opaque black).
	cRead := h.Agent()
	defer cRead.Close()
	mustHello(t, cRead, agent.CapRead)
	shotRed, err := cRead.Screenshot(agent.ScreenshotParams{})
	if err != nil {
		t.Fatalf("Read Screenshot failed: %v", err)
	}
	imgRed, err := png.Decode(bytes.NewReader(shotRed.PNG))
	if err != nil {
		t.Fatalf("decode redacted PNG failed: %v", err)
	}
	rPub, gPub, bPub, aPub := imgRed.At(20, 20).RGBA()
	rPriv, gPriv, bPriv, aPriv := imgRed.At(60, 20).RGBA()
	if rPub != 0 || gPub != 0xffff || bPub != 0 || aPub != 0xffff {
		t.Fatalf("redacted public pixel = (%x,%x,%x,%x), want green", rPub, gPub, bPub, aPub)
	}
	if rPriv != 0 || gPriv != 0 || bPriv != 0 || aPriv != 0xffff {
		t.Fatalf("redacted private pixel = (%x,%x,%x,%x), want opaque black mask", rPriv, gPriv, bPriv, aPriv)
	}

	// 2. Sensitive-level session receives unredacted screenshot (private red visible).
	cSens := h.Agent()
	defer cSens.Close()
	mustHello(t, cSens, agent.CapSensitive)
	shotFull, err := cSens.Screenshot(agent.ScreenshotParams{})
	if err != nil {
		t.Fatalf("Sensitive Screenshot failed: %v", err)
	}
	imgFull, err := png.Decode(bytes.NewReader(shotFull.PNG))
	if err != nil {
		t.Fatalf("decode full PNG failed: %v", err)
	}
	rPriv2, gPriv2, bPriv2, aPriv2 := imgFull.At(60, 20).RGBA()
	if rPriv2 != 0xffff || gPriv2 != 0 || bPriv2 != 0 || aPriv2 != 0xffff {
		t.Fatalf("unredacted private pixel = (%x,%x,%x,%x), want red", rPriv2, gPriv2, bPriv2, aPriv2)
	}
}

func TestDevAttachAgentRootComputedCheckCleanResolvesAct(t *testing.T) {
	raw := core.NewState(0)
	parity := core.NewComputed(func(rc core.ReadContext) int {
		return raw.Get(rc) % 2
	})
	activatedCh := make(chan struct{})

	h := dev.NewHeadless(core.Column(
		core.Each([]int{0}, func(int) string { return "k" }, func(cx *core.Cx, _, _ int) core.Element {
			_ = parity.Get(cx)
			return core.Div()
		}),
		core.WithSemantics(
			core.NewSemantics().Role(core.RoleButton).OnActivate(func(*core.Cx) {
				raw.Set(2)
				close(activatedCh)
			}).Build(),
			core.Div().ID("parity-btn"),
		),
	))
	defer h.Close()
	h.App().SetAgentCapability(core.Mutate)

	srv, err := dev.AttachAgent(h.App())
	if err != nil {
		t.Fatalf("AttachAgent failed: %v", err)
	}
	defer func() { _ = srv.Close() }()

	pipeServer, pipeClient := net.Pipe()
	srv.ServeConn(pipeServer)
	client := agent.NewClient(pipeClient, pipeClient)
	defer func() { _ = client.Close() }()

	type obsOutcome struct {
		res agent.ObserveResult
		err error
	}
	obsCh := make(chan obsOutcome, 1)
	go func() {
		if _, herr := client.Hello(agent.HelloParams{
			Client:       "parity-e2e",
			Capabilities: []string{agent.CapRead, agent.CapInteract, agent.CapMutate},
		}); herr != nil {
			obsCh <- obsOutcome{err: herr}
			return
		}
		res, oerr := client.Observe(agent.ObserveParams{})
		obsCh <- obsOutcome{res: res, err: oerr}
	}()

	var obs agent.ObserveResult
	obsDone := false
	for obsDeadline := time.Now().Add(2 * time.Second); !obsDone && time.Now().Before(obsDeadline); {
		h.Run(nil)
		select {
		case out := <-obsCh:
			if out.err != nil {
				t.Fatalf("Hello/Observe failed: %v", out.err)
			}
			obs = out.res
			obsDone = true
		case <-time.After(2 * time.Millisecond):
		}
	}
	if !obsDone {
		t.Fatal("timed out waiting for Hello/Observe")
	}

	type actOutcome struct {
		res agent.ActResult
		err error
	}
	actCh := make(chan actOutcome, 1)
	go func() {
		res, aerr := client.Act(agent.ActParams{
			Rev:    obs.Rev,
			Target: "parity-btn",
			Op:     agent.OpActivate,
		})
		actCh <- actOutcome{res: res, err: aerr}
	}()

	actDispatched := false
	for actDeadline := time.Now().Add(2 * time.Second); !actDispatched && time.Now().Before(actDeadline); {
		h.Run(nil)
		select {
		case <-activatedCh:
			actDispatched = true
		case <-time.After(2 * time.Millisecond):
		}
	}
	if !actDispatched {
		t.Fatal("timed out waiting for Act handler execution")
	}

	// Single Frame() converges rootSub computedCheck -> computedClean and must resolve Act immediately.
	h.Frame()
	select {
	case out := <-actCh:
		if out.err != nil || !out.res.OK {
			t.Fatalf("Act after rootSub Check->Clean Frame() = (%+v, %v), want OK", out.res, out.err)
		}
	case <-time.After(1 * time.Second):
		t.Fatal("Act timed out after single Frame() converging rootSub computedCheck -> computedClean")
	}
}

func TestDevAgentActCapabilityMatrix(t *testing.T) {
	interactAct := core.NewAction("e2e.cap.interact", core.Interact)
	mutateAct := core.NewAction("e2e.cap.mutate", core.Mutate)
	sensAct := core.NewAction("e2e.cap.sensitive", core.Sensitive)
	var runs []string

	h := dev.NewHeadless(core.Column(
		core.Div().ID("pure-interact").Action(interactAct).
			On(interactAct.Handle(func(*core.Cx) error { runs = append(runs, "pure-interact"); return nil })),
		core.Div().ID("click-only").OnClick(func(*core.Cx) { runs = append(runs, "click-only") }),
		core.WithSemantics(
			core.NewSemantics().Role(core.RoleButton).OnActivate(func(*core.Cx) {
				runs = append(runs, "sem-activate")
			}).Build(),
			core.Div().ID("sem-activate"),
		),
		core.Div().ID("hybrid-interact").
			OnClick(func(*core.Cx) { runs = append(runs, "hybrid-int-click") }).
			Action(interactAct).
			On(interactAct.Handle(func(*core.Cx) error { runs = append(runs, "hybrid-int-act"); return nil })),
		core.Div().ID("hybrid-sens").
			OnClick(func(*core.Cx) { runs = append(runs, "hybrid-sens-click") }).
			Action(sensAct).
			On(sensAct.Handle(func(*core.Cx) error { runs = append(runs, "hybrid-sens-act"); return nil })),
		core.WithSemantics(
			core.NewSemantics().Role(core.RoleCheckbox).Checked(core.TriStateFalse).Build(),
			core.Div().ID("toggle-click").OnClick(func(*core.Cx) { runs = append(runs, "toggle-click") }),
		),
		core.WithSemantics(
			core.NewSemantics().Role(core.RoleButton).Expanded(false).OnActivate(func(*core.Cx) {
				runs = append(runs, "exp-onactivate")
			}).Build(),
			core.Div().ID("exp-onactivate"),
		),
		core.WithSemantics(
			core.NewSemantics().Role(core.RoleButton).Expanded(false).OnExpand(func(*core.Cx, bool) {
				runs = append(runs, "exp-explicit")
			}).Build(),
			core.Div().ID("exp-explicit").Action(mutateAct),
		),
		core.Div().ID("plain-nonact"),
	))
	defer h.Close()
	h.App().SetAgentCapability(core.Sensitive)

	cInteract := h.Agent()
	defer cInteract.Close()
	mustHello(t, cInteract, agent.CapRead, agent.CapInteract)

	cMutate := h.Agent()
	defer cMutate.Close()
	mustHello(t, cMutate, agent.CapRead, agent.CapInteract, agent.CapMutate)

	cSensitive := h.Agent()
	defer cSensitive.Close()
	mustHello(t, cSensitive, agent.CapRead, agent.CapInteract, agent.CapMutate, agent.CapSensitive)

	obs, err := cInteract.Observe(agent.ObserveParams{})
	if err != nil {
		t.Fatalf("Observe failed: %v", err)
	}
	rev := obs.Rev

	// Allowed under Interact: pure Interact Action and explicit OnExpand.
	if res, aerr := cInteract.Act(agent.ActParams{Rev: rev, Target: "pure-interact", Op: agent.OpActivate}); aerr != nil || !res.OK {
		t.Fatalf("pure-interact under Interact = (%+v, %v), want OK", res, aerr)
	}
	if res, aerr := cInteract.Act(agent.ActParams{Rev: rev, Target: "exp-explicit", Op: agent.OpExpand}); aerr != nil || !res.OK {
		t.Fatalf("exp-explicit under Interact = (%+v, %v), want OK", res, aerr)
	}

	// Non-activatable node returns ErrBadRequest (not ErrDenied) under both Interact and Mutate.
	_, err = cInteract.Act(agent.ActParams{Rev: rev, Target: "plain-nonact", Op: agent.OpActivate})
	assertAgentErrCode(t, err, agent.ErrBadRequest)
	_, err = cMutate.Act(agent.ActParams{Rev: rev, Target: "plain-nonact", Op: agent.OpActivate})
	assertAgentErrCode(t, err, agent.ErrBadRequest)

	// Denied under Interact, allowed under Mutate.
	for _, tc := range []struct {
		target string
		op     string
	}{
		{"click-only", agent.OpActivate},
		{"sem-activate", agent.OpActivate},
		{"hybrid-interact", agent.OpActivate},
		{"toggle-click", agent.OpToggle},
		{"exp-onactivate", agent.OpExpand},
	} {
		_, err = cInteract.Act(agent.ActParams{Rev: rev, Target: tc.target, Op: tc.op})
		assertAgentErrCode(t, err, agent.ErrDenied)
		if res, aerr := cMutate.Act(agent.ActParams{Rev: rev, Target: tc.target, Op: tc.op}); aerr != nil || !res.OK {
			t.Fatalf("%s(%s) under Mutate = (%+v, %v), want OK", tc.target, tc.op, res, aerr)
		}
	}

	// Hybrid OnClick + Sensitive Action: denied under Interact and Mutate, allowed under Sensitive.
	_, err = cInteract.Act(agent.ActParams{Rev: rev, Target: "hybrid-sens", Op: agent.OpActivate})
	assertAgentErrCode(t, err, agent.ErrDenied)
	_, err = cMutate.Act(agent.ActParams{Rev: rev, Target: "hybrid-sens", Op: agent.OpActivate})
	assertAgentErrCode(t, err, agent.ErrDenied)
	if res, aerr := cSensitive.Act(agent.ActParams{Rev: rev, Target: "hybrid-sens", Op: agent.OpActivate}); aerr != nil || !res.OK {
		t.Fatalf("hybrid-sens under Sensitive = (%+v, %v), want OK", res, aerr)
	}

	wantRuns := []string{
		"pure-interact", "exp-explicit",
		"click-only", "sem-activate",
		"hybrid-int-click", "hybrid-int-act",
		"toggle-click", "exp-onactivate",
		"hybrid-sens-click", "hybrid-sens-act",
	}
	if !slices.Equal(runs, wantRuns) {
		t.Fatalf("runs = %v, want %v", runs, wantRuns)
	}
}

func TestDevAgentIdleSetValueOrdering(t *testing.T) {
	editState := core.NewTextFieldState("hello")
	h := dev.NewHeadless(core.Column(
		core.EditableText(core.EditableTextSpec{State: editState}).ID("ed"),
		core.WithSemantics(core.NewSemantics().Role(core.RoleTextField).OnSetValue(func(*core.Cx, string) bool { return true }).Build(),
			core.Div().ID("dis-ed").Disabled(true),
		),
	))
	defer h.Close()

	cRead := h.Agent()
	defer cRead.Close()
	mustHello(t, cRead, agent.CapRead)

	cInteract := h.Agent()
	defer cInteract.Close()
	mustHello(t, cInteract, agent.CapRead, agent.CapInteract)

	obs, err := cInteract.Observe(agent.ObserveParams{})
	if err != nil {
		t.Fatalf("Observe failed: %v", err)
	}
	rev := obs.Rev

	// CapRead still fails base Interact preAuth before Stale/NotFound/Disabled.
	_, err = cRead.Act(agent.ActParams{
		Rev: rev + 99, Target: "missing", Op: agent.OpSetValue, Value: []byte(`"x"`),
	})
	assertAgentErrCode(t, err, agent.ErrDenied)

	// CapInteract on idle window follows ADR-004 & D3424 #1: Stale -> NotFound -> Disabled -> Denied.
	_, err = cInteract.Act(agent.ActParams{
		Rev: rev + 99, Target: "dis-ed", Op: agent.OpSetValue, Value: []byte(`"x"`),
	})
	assertAgentErrCode(t, err, agent.ErrStale)

	_, err = cInteract.Act(agent.ActParams{
		Rev: rev, Target: "missing", Op: agent.OpSetValue, Value: []byte(`"x"`),
	})
	assertAgentErrCode(t, err, agent.ErrNotFound)

	_, err = cInteract.Act(agent.ActParams{
		Rev: rev, Target: "dis-ed", Op: agent.OpSetValue, Value: []byte(`"x"`),
	})
	assertAgentErrCode(t, err, agent.ErrDisabled)

	_, err = cInteract.Act(agent.ActParams{
		Rev: rev, Target: "ed", Op: agent.OpSetValue, Value: []byte(`"x"`),
	})
	assertAgentErrCode(t, err, agent.ErrDenied)

	// Idle unknown op follows D3424 #1: CapRead(Denied) -> Stale -> NotFound -> Disabled -> BadRequest.
	_, err = cRead.Act(agent.ActParams{Rev: rev + 99, Target: "missing", Op: "bogus"})
	assertAgentErrCode(t, err, agent.ErrDenied)
	_, err = cInteract.Act(agent.ActParams{Rev: rev + 99, Target: "missing", Op: "bogus"})
	assertAgentErrCode(t, err, agent.ErrStale)
	_, err = cInteract.Act(agent.ActParams{Rev: rev, Target: "missing", Op: "bogus"})
	assertAgentErrCode(t, err, agent.ErrNotFound)
	_, err = cInteract.Act(agent.ActParams{Rev: rev, Target: "dis-ed", Op: "bogus"})
	assertAgentErrCode(t, err, agent.ErrDisabled)
	_, err = cInteract.Act(agent.ActParams{Rev: rev, Target: "ed", Op: "bogus"})
	assertAgentErrCode(t, err, agent.ErrBadRequest)
}

func TestDevAgentActTwoFrameSettlementNoStale(t *testing.T) {
	mounted := core.NewState(false)
	status := core.NewState("initial")
	followHits := 0

	h := dev.NewHeadless(core.Func(func(cx *core.Cx) core.Element {
		items := []core.Element{
			core.WithSemantics(core.NewSemantics().Role(core.RoleButton).Label("Trigger").OnActivate(func(*core.Cx) {
				mounted.Set(true)
			}).Build(), core.Div().ID("trigger")),
			core.Text(status.Get(cx)).ID("status"),
			core.WithSemantics(core.NewSemantics().Role(core.RoleButton).Label("Follow").OnActivate(func(*core.Cx) {
				followHits++
			}).Build(), core.Div().ID("follow")),
		}
		if mounted.Get(cx) {
			items = append(items, core.Mount(func(*core.InitContext) *devHookComp {
				return &devHookComp{onMount: func(*core.Cx) {
					status.Set("settled-frame-2")
				}}
			}))
		}
		return core.Column(items...)
	}))
	defer h.Close()

	c := h.Agent()
	defer c.Close()
	mustHello(t, c, agent.CapRead, agent.CapInteract, agent.CapMutate)

	obs0, err := c.Observe(agent.ObserveParams{})
	if err != nil {
		t.Fatalf("Observe failed: %v", err)
	}
	res1, err := c.Act(agent.ActParams{Rev: obs0.Rev, Target: "trigger", Op: agent.OpActivate})
	if err != nil || !res1.OK {
		t.Fatalf("Act(trigger) = (%+v, %v), want OK", res1, err)
	}
	obs1, err := c.Observe(agent.ObserveParams{})
	if err != nil {
		t.Fatalf("post-act Observe failed: %v", err)
	}
	if st := obs1.Tree.Find("status"); st == nil || st.Label != "settled-frame-2" {
		t.Fatalf("status after Act = %+v, want settled-frame-2", st)
	}
	if res1.Rev != obs1.Rev {
		t.Fatalf("Act returned premature Rev=%d before 2-frame settled Rev=%d", res1.Rev, obs1.Rev)
	}
	// Immediate follow-up Act using res1.Rev must succeed without ErrStale.
	res2, err := c.Act(agent.ActParams{Rev: res1.Rev, Target: "follow", Op: agent.OpActivate})
	if err != nil || !res2.OK || followHits != 1 {
		t.Fatalf("follow-up Act(res1.Rev) = (%+v, %v) hits=%d, want OK/1", res2, err, followHits)
	}
}

func TestDevAgentOnSetValueRejectNotCachedInReplay(t *testing.T) {
	calls := 0
	accept := false
	h := dev.NewHeadless(
		core.WithSemantics(
			core.NewSemantics().
				Role(core.RoleTextField).
				OnSetValue(func(*core.Cx, string) bool {
					calls++
					return accept
				}).
				Build(),
			core.Div().ID("field").Style(core.NewStyle().Width(100).Height(24).Build()),
		),
	)
	defer h.Close()

	c := h.Agent()
	defer c.Close()
	mustHello(t, c, agent.CapRead, agent.CapInteract, agent.CapMutate)

	obs, err := c.Observe(agent.ObserveParams{})
	if err != nil {
		t.Fatalf("Observe failed: %v", err)
	}

	// First attempt rejected by OnSetValue returning false -> ErrBadRequest and NOT cached in replay.
	_, err = c.Act(agent.ActParams{
		Rev: obs.Rev, Target: "field", Op: agent.OpSetValue,
		Value: []byte(`"bad"`), RequestID: "set-req-1",
	})
	assertAgentErrCode(t, err, agent.ErrBadRequest)
	if calls != 1 {
		t.Fatalf("calls after rejected set_value = %d, want 1", calls)
	}

	// Replaying the same RequestID after fixing acceptance MUST re-execute rather than replay cached error.
	accept = true
	res, err := c.Act(agent.ActParams{
		Rev: obs.Rev, Target: "field", Op: agent.OpSetValue,
		Value: []byte(`"good"`), RequestID: "set-req-1",
	})
	if err != nil || !res.OK {
		t.Fatalf("replayed set_value after accept=true = (%+v, %v), want OK", res, err)
	}
	if calls != 2 {
		t.Fatalf("calls after replayed accepted set_value = %d, want 2", calls)
	}

	// Subsequent replay of the accepted RequestID hits replay cache without executing again.
	res2, err := c.Act(agent.ActParams{
		Rev: obs.Rev, Target: "field", Op: agent.OpSetValue,
		Value: []byte(`"good"`), RequestID: "set-req-1",
	})
	if err != nil || !res2.OK || calls != 2 {
		t.Fatalf("cached replay = (%+v, %v) calls=%d, want OK/2", res2, err, calls)
	}
}
