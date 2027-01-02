package agentserver

import (
	"context"
	"image"
	"io"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/linuxsong/ambi/agent"
	"github.com/linuxsong/ambi/internal/corebridge"
)

type mockApp struct {
	mu sync.Mutex

	name            string
	maxCap          uint8
	hiddenMaxCap    uint8
	actions         []corebridge.AgentActionInfo
	modalBlockerID  string
	modalBlocked    bool
	invokeAppFn     func(action string, rawArg []byte, decodeArg func([]byte, any) error) corebridge.AgentExecResult
	windows         []*mockWindow
	hook            corebridge.AgentHook
	attachHookCalls int
	attachErr       error
	alive           atomic.Bool
	rejectPost      atomic.Bool

	postQueue chan func()
	stopLoop  chan struct{}
	stopOnce  sync.Once
	loopDone  chan struct{}
	syncPost  bool
	onPost    func(fn func()) bool
}

func newMockApp(syncPost bool) *mockApp {
	a := &mockApp{
		name:         "mock-app",
		maxCap:       corebridge.AgentCapMutate,
		hiddenMaxCap: corebridge.AgentCapRead,
		syncPost:     syncPost,
	}
	a.alive.Store(true)
	if !syncPost {
		a.postQueue = make(chan func(), 1024)
		a.stopLoop = make(chan struct{})
		a.loopDone = make(chan struct{})
		go func() {
			defer close(a.loopDone)
			for {
				select {
				case fn := <-a.postQueue:
					fn()
				case <-a.stopLoop:
					return
				}
			}
		}()
	}
	return a
}

func (a *mockApp) stop() {
	a.alive.Store(false)
	if !a.syncPost {
		a.stopOnce.Do(func() {
			close(a.stopLoop)
		})
		<-a.loopDone
	}
}

func (a *mockApp) Post(fn func()) bool {
	if a.onPost != nil {
		return a.onPost(fn)
	}
	if a.rejectPost.Load() || !a.alive.Load() {
		return false
	}
	if a.syncPost {
		fn()
		return true
	}
	select {
	case a.postQueue <- fn:
		return true
	case <-a.stopLoop:
		return false
	}
}

func (a *mockApp) RunSync(ctx context.Context, fn func()) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if fn != nil {
		fn()
	}
	return nil
}

func (a *mockApp) Alive() bool      { return a.alive.Load() }
func (a *mockApp) PlatformApp() any { return a }

func (a *mockApp) RegisterDesktopExtension(string, any) error { return nil }
func (a *mockApp) DesktopExtension(string) (any, bool)        { return nil, false }

func (a *mockApp) AttachAgentHook(hook corebridge.AgentHook) (func(), error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.attachHookCalls++
	if a.attachErr != nil {
		return nil, a.attachErr
	}
	a.hook = hook
	return func() {
		a.mu.Lock()
		a.hook = nil
		a.mu.Unlock()
	}, nil
}

func (a *mockApp) AppName() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.name
}

func (a *mockApp) AgentCapabilities() (uint8, uint8) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.maxCap, a.hiddenMaxCap
}

func (a *mockApp) AgentWindows() []corebridge.AgentWindowInfo {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]corebridge.AgentWindowInfo, 0, len(a.windows))
	for _, w := range a.windows {
		out = append(out, w.Info())
	}
	return out
}

func (a *mockApp) AgentWindow(id string) corebridge.AgentWindow {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, w := range a.windows {
		if id == "" {
			if !w.Info().Closed {
				return w
			}
			continue
		}
		if w.Info().ID == id {
			return w
		}
	}
	return nil
}

func (a *mockApp) AgentActionsUpTo(maxCap uint8) []corebridge.AgentActionInfo {
	a.mu.Lock()
	defer a.mu.Unlock()
	var out []corebridge.AgentActionInfo
	for _, act := range a.actions {
		if act.Capability <= maxCap {
			out = append(out, act)
		}
	}
	return out
}

func (a *mockApp) AgentLookupAction(name string) (corebridge.AgentActionInfo, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, act := range a.actions {
		if act.Name == name {
			return act, true
		}
	}
	return corebridge.AgentActionInfo{}, false
}

func (a *mockApp) AgentAppModalBlocker() (string, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.modalBlockerID, a.modalBlocked
}

func (a *mockApp) AgentInvokeApp(action string, rawArg []byte, decodeArg func([]byte, any) error) corebridge.AgentExecResult {
	a.mu.Lock()
	fn := a.invokeAppFn
	a.mu.Unlock()
	if fn != nil {
		return fn(action, rawArg, decodeArg)
	}
	return corebridge.AgentExecResult{Executed: true}
}

type mockWindow struct {
	mu sync.Mutex

	info        corebridge.AgentWindowInfo
	waitState   corebridge.AgentWindowWaitState
	tree        *corebridge.AgentNodeSnapshot
	focus       string
	flushes     int
	flushFn     func()
	observeFn   func(redactPrivate bool, maxActionCap uint8) (corebridge.AgentObserveSnapshot, *corebridge.AgentError)
	noElementFn func(id string) string
	busyCapFn   func(rev uint64, target, op string) uint8
	actFn       func(req corebridge.AgentActRequest) corebridge.AgentExecResult
	invokeFn    func(req corebridge.AgentInvokeRequest) corebridge.AgentExecResult
	screenFn    func(redactPrivate bool, done func(img *image.RGBA, err *corebridge.AgentError))
}

func newMockWindow(instanceID uint64, id string) *mockWindow {
	return &mockWindow{
		info: corebridge.AgentWindowInfo{
			InstanceID:   instanceID,
			ID:           id,
			Title:        "Window " + id,
			HasPresented: true,
		},
		waitState: corebridge.AgentWindowWaitState{
			HasPresented: true,
			Gen:          1,
			PresentedGen: 1,
			SemRev:       1,
			WaitersReady: true,
			Stable:       true,
		},
		tree: &corebridge.AgentNodeSnapshot{
			ID:   "root",
			Role: "window",
		},
	}
}

func (w *mockWindow) Info() corebridge.AgentWindowInfo {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.info
}

func (w *mockWindow) WaitState() corebridge.AgentWindowWaitState {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.waitState
}

func (w *mockWindow) FlushDiscreteInput() {
	w.mu.Lock()
	w.flushes++
	fn := w.flushFn
	w.mu.Unlock()
	if fn != nil {
		fn()
	}
}

func (w *mockWindow) Observe(redactPrivate bool, maxActionCap uint8) (corebridge.AgentObserveSnapshot, *corebridge.AgentError) {
	w.mu.Lock()
	fn := w.observeFn
	info := w.info
	ws := w.waitState
	tree := w.tree
	focus := w.focus
	w.mu.Unlock()
	if fn != nil {
		return fn(redactPrivate, maxActionCap)
	}
	return corebridge.AgentObserveSnapshot{
		Window:    info.ID,
		Rev:       ws.SemRev,
		Frame:     ws.PresentedGen,
		Focus:     focus,
		BusyTasks: ws.BusyTasks,
		Tree:      tree,
	}, nil
}

func (w *mockWindow) NoElementMessage(id string) string {
	w.mu.Lock()
	fn := w.noElementFn
	w.mu.Unlock()
	if fn != nil {
		return fn(id)
	}
	return "no element " + id
}

func (w *mockWindow) BusyActRequiredCap(rev uint64, target, op string) uint8 {
	w.mu.Lock()
	fn := w.busyCapFn
	w.mu.Unlock()
	if fn != nil {
		return fn(rev, target, op)
	}
	if op == agent.OpSetValue {
		return corebridge.AgentCapMutate
	}
	return corebridge.AgentCapInteract
}

func (w *mockWindow) Act(req corebridge.AgentActRequest) corebridge.AgentExecResult {
	w.mu.Lock()
	fn := w.actFn
	w.mu.Unlock()
	if fn != nil {
		return fn(req)
	}
	return corebridge.AgentExecResult{NextGen: w.WaitState().Gen, Executed: true}
}

func (w *mockWindow) Invoke(req corebridge.AgentInvokeRequest) corebridge.AgentExecResult {
	w.mu.Lock()
	fn := w.invokeFn
	w.mu.Unlock()
	if fn != nil {
		return fn(req)
	}
	return corebridge.AgentExecResult{NextGen: w.WaitState().Gen, Executed: true}
}

func (w *mockWindow) Screenshot(redactPrivate bool, done func(img *image.RGBA, err *corebridge.AgentError)) {
	w.mu.Lock()
	fn := w.screenFn
	w.mu.Unlock()
	if fn != nil {
		fn(redactPrivate, done)
		return
	}
	done(image.NewRGBA(image.Rect(0, 0, 2, 2)), nil)
}

type handleOnlyApp struct {
	attachCalls int
}

func (h *handleOnlyApp) Post(fn func()) bool                        { fn(); return true }
func (h *handleOnlyApp) RunSync(_ context.Context, fn func()) error { fn(); return nil }
func (h *handleOnlyApp) Alive() bool                                { return true }
func (h *handleOnlyApp) PlatformApp() any                           { return h }
func (h *handleOnlyApp) RegisterDesktopExtension(string, any) error { return nil }
func (h *handleOnlyApp) DesktopExtension(string) (any, bool)        { return nil, false }
func (h *handleOnlyApp) AttachAgentHook(corebridge.AgentHook) (func(), error) {
	h.attachCalls++
	return func() {}, nil
}

func newPipeClient(t *testing.T, srv *Server) *agent.Client {
	t.Helper()
	cr, sw := io.Pipe()
	sr, cw := io.Pipe()
	srv.Serve(sr, sw)
	c := agent.NewClient(cr, cw)
	t.Cleanup(func() { _ = c.Close() })
	return c
}

func waitUntil(t *testing.T, timeout time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("condition not met before timeout")
}
