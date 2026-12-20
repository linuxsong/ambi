package ui

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"io"
	"math"
	"os"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"weak"

	"github.com/linuxsong/ambi/agent"
)

// waiter resolves when a window's semantic rev exceeds afterRev and, if
// idle is set, no frame is pending (and, with tasks, no background task).
type waiter struct {
	afterRev uint64
	afterGen uint64 // with idle: also satisfied once a frame >= afterGen is presented
	idle     bool
	tasks    bool // with idle: wait for background tasks too
	session  *agentSession
	timer    *time.Timer
	done     func(rev uint64, timedOut bool)
	resolved bool
}

func (w *windowRuntime) addWaiter(wt *waiter, timeout time.Duration) {
	w.waiters = append(w.waiters, wt)
	w.resolveWaiters()
	if wt.resolved || timeout <= 0 {
		return
	}
	wt.timer = time.AfterFunc(timeout, func() {
		w.app.post(func() {
			if wt.resolved {
				return
			}
			wt.resolved = true
			wt.timer = nil
			w.removeWaiter(wt)
			if wt.session != nil && wt.session.closed.Load() {
				return
			}
			wt.done(w.semRev, true)
		})
	})
}

func (w *windowRuntime) removeWaiter(target *waiter) {
	for i, wt := range w.waiters {
		if wt == target {
			w.waiters = slices.Delete(w.waiters, i, i+1)
			return
		}
	}
}

func (w *windowRuntime) removeSessionWaiters(s *agentSession) {
	if len(w.waiters) == 0 {
		return
	}
	keep := w.waiters[:0]
	for _, wt := range w.waiters {
		if wt.session == s {
			wt.resolved = true
			if wt.timer != nil {
				wt.timer.Stop()
				wt.timer = nil
			}
			continue
		}
		keep = append(keep, wt)
	}
	clear(w.waiters[len(keep):])
	w.waiters = keep
}

func (w *windowRuntime) clearWaiters() {
	for _, wt := range w.waiters {
		wt.resolved = true
		if wt.timer != nil {
			wt.timer.Stop()
			wt.timer = nil
		}
	}
	clear(w.waiters)
	w.waiters = nil
}

// idle reports no pending work: a stable UI and no background tasks.
func (w *windowRuntime) idle() bool {
	return w.stable() && (w.closed || w.busyTasks() == 0)
}

// busyTasks counts the background work keeping the window busy: its Handle.Go
// and Cx.Task work, image subscriptions, and the app's clipboard work.
func (w *windowRuntime) busyTasks() int32 {
	return w.pending.Load() + w.app.clipWork.Load() + w.imageBusy.Load() + w.iconBusy.Load()
}

// stable reports no pending frame other than the next frame of running
// animations (a spinner may run for long).
func (w *windowRuntime) stable() bool {
	return w.stableWith(false)
}

func (w *windowRuntime) stableWith(allowProducing bool) bool {
	if w.closed {
		return true
	}
	if !allowProducing && w.inProduceFrame() {
		return false
	}
	if allowProducing && w.framePhase != frameIdle && w.framePhase != framePostCommit {
		return false
	}
	return !w.waiterGated() &&
		!w.hasPendingSafeExitWork() &&
		w.commitPhase == phaseIdle &&
		!w.building &&
		w.interPass == nil &&
		len(w.postCommit) == 0 &&
		len(w.pendingHostIMEs) == 0 &&
		((!w.inProduceFrame() && w.frozenTrayPanel()) ||
			!w.app.values.hasPendingDerived() &&
				(!w.needsFrame || w.animOnly))
}

const (
	maxWaiterResolvePasses = 64
	maxClosedWaiterPasses  = 1024

	waiterDrainIdle   uint8 = 0
	waiterDrainNormal uint8 = 1
	waiterDrainClosed uint8 = 2
)

func (w *windowRuntime) waitersReady(allowProducing bool) bool {
	if w.closed {
		return true
	}
	if !allowProducing && w.inProduceFrame() {
		return false
	}
	if allowProducing && w.framePhase != frameIdle && w.framePhase != framePostCommit {
		return false
	}
	return w.commitPhase == phaseIdle &&
		!w.building &&
		w.interPass == nil &&
		len(w.postCommit) == 0 &&
		len(w.pendingHostIMEs) == 0
}

func (wt *waiter) stopResolved() {
	wt.resolved = true
	if wt.timer != nil {
		wt.timer.Stop()
		wt.timer = nil
	}
}

func (w *windowRuntime) waiterReadyNow(wt *waiter, allowProducing bool) bool {
	if w.closed {
		return true
	}
	if w.waiterGated() {
		return false
	}
	stable := w.stableWith(allowProducing)
	idle := stable && w.busyTasks() == 0
	settled := !wt.idle || (wt.tasks && idle) || (!wt.tasks && stable) ||
		(wt.afterGen > 0 && w.presented != nil && w.presented.gen >= wt.afterGen)
	return (wt.afterRev == 0 || w.semRev > wt.afterRev) && settled
}

func (w *windowRuntime) resolveWaiters() {
	w.drainWaiters(false, false)
}

// drainWaiters resolves ready waiters in FIFO order using a single monotonic
// reentrancy state. Deferred restoration never invokes user callbacks on unwind.
func (w *windowRuntime) drainWaiters(allowProducing, onClose bool) {
	prev := w.waiterDrain
	if !onClose && prev != waiterDrainIdle {
		return
	}
	if onClose && prev == waiterDrainClosed {
		return
	}
	if onClose || w.closed {
		w.waiterDrain = waiterDrainClosed
	} else {
		w.waiterDrain = waiterDrainNormal
	}
	defer func() { w.waiterDrain = prev }()

	if w.waiterDrain == waiterDrainClosed {
		w.drainWaitersClosed()
		return
	}
	w.drainWaitersNormal(allowProducing)
}

func (w *windowRuntime) drainWaitersClosed() {
	w.waiterDrain = waiterDrainClosed
	for range maxClosedWaiterPasses {
		if len(w.waiters) == 0 {
			return
		}
		roundEnd := len(w.waiters)
		for i := 0; i < roundEnd && len(w.waiters) > 0; i++ {
			wt := w.waiters[0]
			w.waiters = slices.Delete(w.waiters, 0, 1)
			if wt.resolved {
				continue
			}
			if wt.session != nil && wt.session.closed.Load() {
				wt.stopResolved()
				continue
			}
			wt.stopResolved()
			wt.done(w.semRev, false)
		}
	}
	if len(w.waiters) > 0 {
		if w.app != nil && !w.app.inShutdown {
			w.app.post(w.resolveWaiters)
		} else {
			w.clearWaiters()
		}
	}
}

func (w *windowRuntime) drainWaitersNormal(allowProducing bool) {
	for range maxWaiterResolvePasses {
		if len(w.waiters) == 0 {
			return
		}
		if w.closed {
			w.drainWaitersClosed()
			return
		}
		if !w.waitersReady(allowProducing) {
			return
		}
		if !w.runWaiterRound(allowProducing) {
			return
		}
	}
	if w.closed {
		w.drainWaitersClosed()
		return
	}
	if len(w.waiters) > 0 {
		if w.app != nil && !w.app.inShutdown {
			w.app.post(w.resolveWaiters)
		} else {
			w.clearWaiters()
		}
	}
}

func (w *windowRuntime) runWaiterRound(allowProducing bool) bool {
	roundEnd := len(w.waiters)
	dispatched := false
	for i := 0; i < roundEnd; {
		if w.closed || !w.waitersReady(allowProducing) {
			return true
		}
		roundEnd = min(roundEnd, len(w.waiters))
		if i >= roundEnd {
			break
		}
		wt := w.waiters[i]
		if wt.resolved {
			w.waiters = slices.Delete(w.waiters, i, i+1)
			roundEnd--
			continue
		}
		if wt.session != nil && wt.session.closed.Load() {
			wt.stopResolved()
			w.waiters = slices.Delete(w.waiters, i, i+1)
			roundEnd--
			continue
		}
		if !w.waiterReadyNow(wt, allowProducing) {
			i++
			continue
		}
		w.waiters = slices.Delete(w.waiters, i, i+1)
		roundEnd--
		dispatched = true
		wt.stopResolved()
		wt.done(w.semRev, false)
	}
	return dispatched
}

// waitTimeout describes what a wait that timed out was still waiting for.
func (w *windowRuntime) waitTimeout(wt *waiter, rev uint64, timeout time.Duration) string {
	var why []string
	if wt.afterRev != 0 && rev <= wt.afterRev {
		why = append(why, fmt.Sprintf("rev is still %d (waiting for > %d)", rev, wt.afterRev))
	}
	if wt.idle && !w.stable() {
		why = append(why, "frames are still pending (the UI keeps changing)")
	}
	if n := w.busyTasks(); wt.tasks && n > 0 {
		why = append(why, fmt.Sprintf("%d background task(s) (Handle.Go, Cx.Task, image sources, clipboard images) still running; "+
			"the app is not stuck: wait with stable instead of idle to observe it meanwhile", n))
	}
	if len(why) == 0 {
		why = append(why, "condition not met")
	}
	return fmt.Sprintf("after %v at rev %d: %s", timeout, rev, strings.Join(why, "; "))
}

const maxAgentReplay = 2048

var agentActTimeout = 5 * time.Second

type agentOperation struct {
	window, target, name string
	rev                  uint64
	arg                  json.RawMessage
}

// A weak identity distinguishes replacements with the same window ID without
// retaining closed windows. A nil instance represents application scope.
type agentIntent struct {
	instance weak.Pointer[windowRuntime]
	digest   [sha256.Size]byte
}

func (op agentOperation) intent(method string, w *windowRuntime) (agentIntent, error) {
	// Normalize object order, whitespace and string escapes. UseNumber keeps
	// distinct large integers intact. Presence distinguishes omission from null.
	var arg any
	if op.arg != nil {
		d := json.NewDecoder(bytes.NewReader(op.arg))
		d.UseNumber()
		if err := d.Decode(&arg); err != nil {
			return agentIntent{}, err
		}
	}
	data, err := json.Marshal([]any{method, op.window, op.rev, op.target, op.name, op.arg != nil, arg})
	if err != nil {
		return agentIntent{}, err
	}
	return agentIntent{instance: weak.Make(w), digest: sha256.Sum256(data)}, nil
}

type agentReplayEntry struct {
	agent.Response
	intent agentIntent
}

type pendingAgentRequest struct {
	intent  agentIntent
	retries []int64
}

type agentReplayCache struct {
	limit   int
	entries map[string]agentReplayEntry
	ring    []string
	head    int
}

func newAgentReplayCache(limit int) *agentReplayCache {
	return &agentReplayCache{
		limit:   limit,
		entries: make(map[string]agentReplayEntry),
	}
}

func (c *agentReplayCache) get(id string) (agentReplayEntry, bool) {
	r, ok := c.entries[id]
	return r, ok
}

func (c *agentReplayCache) put(id string, resp agentReplayEntry) {
	if _, ok := c.entries[id]; ok {
		c.entries[id] = resp
		return
	}
	if len(c.ring) < c.limit {
		c.ring = append(c.ring, id)
		c.entries[id] = resp
		return
	}
	evict := c.ring[c.head]
	delete(c.entries, evict)
	c.ring[c.head] = id
	c.head = (c.head + 1) % c.limit
	c.entries[id] = resp
}

func (c *agentReplayCache) reset() {
	c.entries = nil
	c.ring = nil
	c.head = 0
}

// agentSession serves one Agent connection on the UI thread.
type agentSession struct {
	app     *App
	granted Capability
	hello   bool
	replay  *agentReplayCache
	// pending holds request IDs whose first attempt has not answered yet,
	// with the protocol IDs of retries waiting for that answer.
	pending      map[string]*pendingAgentRequest
	out          func(agent.Response)
	closeFn      func()
	drainFn      func(timeout time.Duration)
	inHandle     int
	drainTimeout time.Duration
	closed       atomic.Bool
}

// Per connection, including UI posts, waiters and the line being written.
// The byte limit matches the client scanner's maximum response line.
const (
	maxAgentInFlight      = 256
	maxAgentResponses     = 128
	maxAgentResponseBytes = 64 << 20
)

type agentBudget struct {
	inFlight, responses, bytes int
}

func (b *agentBudget) accept() bool {
	if b.inFlight >= maxAgentInFlight {
		return false
	}
	b.inFlight++
	return true
}

func (b *agentBudget) enqueue(size int) bool {
	if b.responses >= maxAgentResponses || size > maxAgentResponseBytes-b.bytes {
		return false
	}
	b.responses++
	b.bytes += size
	return true
}

func (b *agentBudget) written(size int) {
	b.inFlight--
	b.responses--
	b.bytes -= size
}

// serveAgent reads requests from r and writes responses to w until r ends.
func (a *App) serveAgent(r io.Reader, w io.Writer) {
	a.serveAgentWithClose(r, w, func() { closeAgentStreams(r, w) })
}

func (a *App) serveAgentWithClose(r io.Reader, w io.Writer, closeStreams func()) {
	var (
		mu        sync.Mutex
		cond      = sync.NewCond(&mu)
		queue     [][]byte
		budget    agentBudget
		draining  bool
		closed    bool
		closeOnce sync.Once
		writeDone = make(chan struct{})
	)
	s := &agentSession{
		app:     a,
		granted: Read,
		replay:  newAgentReplayCache(maxAgentReplay),
	}
	teardown := func() {
		closeOnce.Do(func() {
			s.closed.Store(true)
			mu.Lock()
			closed = true
			queue = nil
			cond.Broadcast()
			mu.Unlock()
			if closeStreams != nil {
				closeStreams()
			}
			a.unregisterAgentSession(s)
			a.post(func() { s.closeUI() })
		})
	}
	// Charge the exact JSON Lines size until Write completes. Neither a
	// blocked Write nor a slow transport Close may hold up the UI.
	s.out = func(resp agent.Response) {
		if s.closed.Load() {
			return
		}
		line, err := json.Marshal(resp)
		line = append(line, '\n')
		mu.Lock()
		defer mu.Unlock()
		if closed || draining {
			return
		}
		if err != nil || !budget.enqueue(len(line)) {
			closed = true
			s.closed.Store(true)
			go teardown()
			return
		}
		queue = append(queue, line)
		cond.Signal()
	}
	s.closeFn = teardown
	s.drainFn = func(timeout time.Duration) {
		s.closed.Store(true)
		mu.Lock()
		draining = true
		cond.Broadcast()
		mu.Unlock()
		if timeout > 0 {
			timer := time.NewTimer(timeout)
			select {
			case <-writeDone:
				timer.Stop()
			case <-timer.C:
			}
		}
		teardown()
	}
	if !a.registerAgentSession(s) {
		close(writeDone)
		teardown()
		return
	}
	go func() {
		defer close(writeDone)
		defer teardown()
		for {
			mu.Lock()
			for len(queue) == 0 && !closed && !draining {
				cond.Wait()
			}
			if closed || (draining && len(queue) == 0) {
				mu.Unlock()
				return
			}
			line := queue[0]
			queue[0] = nil
			if len(queue) == 1 {
				queue = queue[:0]
			} else {
				queue = queue[1:]
			}
			mu.Unlock()
			if n, err := w.Write(line); err != nil || n != len(line) {
				return
			}
			mu.Lock()
			budget.written(len(line))
			mu.Unlock()
		}
	}()
	go func() {
		defer teardown()
		sc := bufio.NewScanner(r)
		sc.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)
		for sc.Scan() {
			mu.Lock()
			accepted := !closed && !draining && budget.accept()
			mu.Unlock()
			if !accepted {
				return
			}
			var req agent.Request
			if err := json.Unmarshal(sc.Bytes(), &req); err != nil {
				s.out(agent.Response{Error: &agent.Error{Code: agent.ErrBadRequest, Message: err.Error()}})
				continue
			}
			a.post(func() { s.handle(req) })
		}
	}()
}

func closeAgentStreams(r io.Reader, w io.Writer) {
	var rc io.Closer
	if c, ok := r.(io.Closer); ok && !isStdFile(r, os.Stdin) {
		rc = c
		_ = c.Close()
	}
	if c, ok := w.(io.Closer); ok && !isStdFile(w, os.Stdout) && !sameCloser(rc, c) {
		_ = c.Close()
	}
}

func isStdFile(v any, std *os.File) bool {
	f, ok := v.(*os.File)
	return ok && f == std
}

func sameCloser(a, b io.Closer) bool {
	if a == nil || b == nil {
		return false
	}
	ta, tb := reflect.TypeOf(a), reflect.TypeOf(b)
	return ta == tb && ta.Comparable() && a == b
}

func (s *agentSession) closeUI() {
	s.pending = nil
	if s.replay != nil {
		s.replay.reset()
	}
	if s.app != nil {
		s.app.eachRuntime(func(w *windowRuntime) {
			w.removeSessionWaiters(s)
		})
	}
}

func (s *agentSession) fail(req agent.Request, code, msg string) {
	s.out(agent.Response{ID: req.ID, Error: &agent.Error{Code: code, Message: msg}})
}

func (s *agentSession) ok(req agent.Request, v any) {
	raw, err := json.Marshal(v)
	if err != nil {
		s.fail(req, agent.ErrFailed, err.Error())
		return
	}
	s.out(agent.Response{ID: req.ID, Result: raw})
}

func (s *agentSession) windowList() []agent.WindowInfo {
	out := make([]agent.WindowInfo, 0, len(s.app.windows))
	for _, w := range s.app.windows {
		info := agent.WindowInfo{
			ID:     w.id,
			Title:  w.title,
			Hidden: w.hidden,
		}
		switch w.kind {
		case WindowKindDialog:
			info.Kind = agent.WindowKindDialog
		case WindowKindUtility:
			info.Kind = agent.WindowKindUtility
		}
		if w.parent != nil && !w.parent.closed {
			info.Parent = w.parent.id
		}
		switch w.modality {
		case WindowModalityWindow:
			info.Modal = agent.WindowModalWindow
		case WindowModalityApplication:
			info.Modal = agent.WindowModalApplication
		}
		out = append(out, info)
	}
	for _, t := range s.app.trays {
		if t.panel != nil && t.panel.rt != nil && !t.panel.rt.closed {
			rt := t.panel.rt
			out = append(out, agent.WindowInfo{
				ID:     rt.id,
				Title:  rt.title,
				Kind:   agent.WindowKindTrayPanel,
				Hidden: rt.hidden,
			})
		}
	}
	return out
}

func (s *agentSession) handle(req agent.Request) {
	if s.closed.Load() {
		return
	}
	s.inHandle++
	defer func() {
		s.inHandle--
		if s.inHandle == 0 && s.drainTimeout > 0 && s.drainFn != nil {
			d := s.drainTimeout
			s.drainTimeout = 0
			s.drainFn(d)
		}
	}()
	if req.Method != "hello" {
		if e := s.require(Read); e != nil {
			s.fail(req, e.Code, e.Message)
			return
		}
	}
	switch req.Method {
	case "hello":
		var p agent.HelloParams
		if !s.decode(req, &p) {
			return
		}
		s.hello = true
		s.granted = Read
		for _, c := range p.Capabilities {
			if cp, ok := parseCapability(c); ok && cp <= s.app.agentMax && cp > s.granted {
				s.granted = cp
			}
		}
		res := agent.HelloResult{
			Protocol: agent.Protocol,
			App:      s.app.name,
			Windows:  s.windowList(),
			Actions:  s.app.actionsUpTo(s.granted),
		}
		for c := Read; c <= s.granted; c++ {
			res.Granted = append(res.Granted, c.String())
		}
		s.ok(req, res)
	case "windows":
		var p struct{}
		if !s.decode(req, &p) {
			return
		}
		s.ok(req, agent.WindowsResult{Windows: s.windowList()})
	case "observe":
		var p agent.ObserveParams
		if !s.decode(req, &p) {
			return
		}
		w := s.app.window(p.Window)
		if w == nil || w.closed || w.presented == nil {
			s.fail(req, agent.ErrNotFound, "no presented window")
			return
		}
		w.flushDiscreteInput()
		if w.closed || w.presented == nil {
			s.fail(req, agent.ErrNotFound, "no presented window")
			return
		}
		tree := w.presented.windowSem()
		if s.granted < Sensitive {
			tree = w.presented.publicSem()
		}
		if p.Root != "" {
			if tree = tree.Find(p.Root); tree == nil {
				s.fail(req, agent.ErrNotFound, w.presented.noElement(p.Root))
				return
			}
		}
		tasks := int(w.busyTasks())
		s.ok(req, agent.ObserveResult{Window: w.id, Rev: w.semRev, Frame: w.presented.gen, Focus: w.presented.effectiveFocus(w.focus), Tree: tree.Prune(p.MaxDepth),
			Busy: tasks > 0, Tasks: tasks})
	case "screenshot":
		var p agent.ScreenshotParams
		if !s.decode(req, &p) {
			return
		}
		w := s.app.window(p.Window)
		if w == nil || w.closed || w.presented == nil {
			s.fail(req, agent.ErrNotFound, "no presented window")
			return
		}
		w.flushDiscreteInput()
		if w.closed || w.presented == nil {
			s.fail(req, agent.ErrNotFound, "no presented window")
			return
		}
		f := w.presented
		if s.granted < Sensitive {
			// Exit ghosts can outlive the last private node in the frame.
			if sc := f.scene.Redacted(); sc != f.scene {
				redacted := *f
				redacted.scene = sc
				f = &redacted
			}
		}
		rev := w.semRev
		w.screenshotFrame(f, func(f *frame) {
			if s.closed.Load() {
				return
			}
			s.app.executor.renderScreenshot(w, f.scene, func(img *image.RGBA, err error) {
				if s.closed.Load() {
					return
				}
				if err != nil {
					s.fail(req, agent.ErrFailed, err.Error())
					return
				}
				var buf bytes.Buffer
				if err := png.Encode(&buf, img); err != nil {
					s.fail(req, agent.ErrFailed, err.Error())
					return
				}
				b := img.Bounds()
				s.ok(req, agent.ScreenshotResult{Rev: rev, Width: b.Dx(), Height: b.Dy(), PNG: buf.Bytes()})
			})
		})
	case "wait":
		var p agent.WaitParams
		if !s.decode(req, &p) {
			return
		}
		w := s.app.window(p.Window)
		if w == nil {
			s.fail(req, agent.ErrNotFound, "no window")
			return
		}
		timeout := time.Duration(p.TimeoutMS) * time.Millisecond
		if timeout <= 0 {
			timeout = 5 * time.Second
		}
		wt := &waiter{afterRev: p.AfterRev, idle: p.Idle || p.Stable, tasks: p.Idle, session: s}
		wt.done = func(rev uint64, timedOut bool) {
			if timedOut {
				s.fail(req, agent.ErrTimeout, w.waitTimeout(wt, rev, timeout))
				return
			}
			if w.closed && p.AfterRev != 0 && rev <= p.AfterRev {
				s.fail(req, agent.ErrNotFound, "window closed")
				return
			}
			s.ok(req, agent.WaitResult{Rev: rev})
		}
		w.addWaiter(wt, timeout)
	case "act":
		var p agent.ActParams
		if !s.decode(req, &p) {
			return
		}
		op := agentOperation{window: p.Window, target: p.Target, name: p.Op, rev: p.Rev, arg: p.Value}
		s.once(req, p.RequestID, op, func(w *windowRuntime) (uint64, *agent.Error) { return s.act(w, p) }, nil)
	case "invoke":
		var p agent.InvokeParams
		if !s.decode(req, &p) {
			return
		}
		op := agentOperation{window: p.Window, target: p.Target, name: p.Action, arg: p.Arg}
		s.once(req, p.RequestID, op, func(w *windowRuntime) (uint64, *agent.Error) { return s.invoke(w, p) },
			func() *agent.Error { return s.invokeApp(p) })
	default:
		s.fail(req, agent.ErrBadRequest, "unknown method "+req.Method)
	}
}

func (s *agentSession) decode(req agent.Request, v any) bool {
	if len(req.Params) == 0 {
		return true
	}
	if err := json.Unmarshal(req.Params, v); err != nil {
		s.fail(req, agent.ErrBadRequest, err.Error())
		return false
	}
	return true
}

// once coalesces identical attempts and replays settled results while they
// remain in the session FIFO. With no default window, invoke can run at
// application scope and answer immediately with rev 0.
func (s *agentSession) once(req agent.Request, requestID string, operation agentOperation, op func(w *windowRuntime) (uint64, *agent.Error), noWindow func() *agent.Error) {
	w := s.app.window(operation.window)
	var pending *pendingAgentRequest
	if requestID != "" {
		intent, err := operation.intent(req.Method, w)
		if err != nil {
			s.fail(req, agent.ErrBadRequest, err.Error())
			return
		}
		const conflict = "request_id already used for a different operation"
		if prev, ok := s.replay.get(requestID); ok {
			if prev.intent != intent {
				s.fail(req, agent.ErrBadRequest, conflict)
				return
			}
			prev.ID = req.ID
			s.out(prev.Response)
			return
		}
		if first := s.pending[requestID]; first != nil {
			if first.intent != intent {
				s.fail(req, agent.ErrBadRequest, conflict)
				return
			}
			first.retries = append(first.retries, req.ID)
			return
		}
		if s.pending == nil {
			s.pending = map[string]*pendingAgentRequest{}
		}
		pending = &pendingAgentRequest{intent: intent}
		s.pending[requestID] = pending
	}
	record := func(resp agent.Response) {
		s.out(resp)
		if requestID == "" {
			return
		}
		// Only operations that ran and settled (or returned business ErrFailed)
		// are replayed; rejections (stale rev, denied, not found, timeout, ...)
		// may succeed when retried later.
		if resp.Error == nil || resp.Error.Code == agent.ErrFailed {
			s.replay.put(requestID, agentReplayEntry{Response: resp, intent: pending.intent})
		}
		delete(s.pending, requestID)
		for _, id := range pending.retries {
			resp.ID = id
			s.out(resp)
		}
	}
	if w == nil && operation.window == "" && noWindow != nil {
		if e := noWindow(); e != nil {
			record(agent.Response{ID: req.ID, Error: e})
			return
		}
		raw, _ := json.Marshal(agent.ActResult{OK: true})
		record(agent.Response{ID: req.ID, Result: raw})
		return
	}
	if w == nil || w.closed || w.presented == nil {
		record(agent.Response{ID: req.ID, Error: &agent.Error{Code: agent.ErrNotFound, Message: "no presented window"}})
		return
	}
	if w.isBusyForAgent() {
		record(agent.Response{ID: req.ID, Error: &agent.Error{Code: agent.ErrFailed, Message: "window is busy"}})
		return
	}
	nextGen, e := op(w)
	if !w.closed && w.frozenTrayPanel() && (e == nil || e.Code == agent.ErrFailed) {
		if w.isBusyForAgent() {
			if e == nil {
				e = &agent.Error{Code: agent.ErrFailed, Message: "window is busy"}
			}
			record(agent.Response{ID: req.ID, Error: e})
			return
		}
		if w.needsFrame || w.app.values.hasPendingDerived() {
			w.produceFrame(true)
		}
		if !w.closed && w.frozenTrayPanel() && !w.isBusyForAgent() {
			w.freezeTrayPanelScheduling()
		}
	}
	if e != nil {
		record(agent.Response{ID: req.ID, Error: e})
		return
	}
	// Answer once the frame showing the result is presented (or nothing
	// changed); unrelated background tasks and continuous animations must not
	// block the reply.
	timeout := agentActTimeout
	var wt *waiter
	wt = &waiter{afterGen: nextGen, idle: true, tasks: false, session: s, done: func(rev uint64, timedOut bool) {
		if timedOut {
			record(agent.Response{ID: req.ID, Error: &agent.Error{
				Code:    agent.ErrTimeout,
				Message: w.waitTimeout(wt, rev, timeout),
			}})
			return
		}
		// A failed build consumes a generation but keeps the old frame.
		// Check at settlement so an OnError recovery can still commit.
		if w.gen >= nextGen && w.presented.gen < nextGen {
			record(agent.Response{ID: req.ID, Error: &agent.Error{
				Code:    agent.ErrFailed,
				Message: "the action may have run, but its frame failed to commit",
			}})
			return
		}
		raw, _ := json.Marshal(agent.ActResult{OK: true, Rev: rev})
		record(agent.Response{ID: req.ID, Result: raw})
	}}
	w.addWaiter(wt, timeout)
}

func (s *agentSession) require(c Capability) *agent.Error {
	if !s.hello {
		return &agent.Error{Code: agent.ErrDenied, Message: "call hello first"}
	}
	if c > s.granted {
		return &agent.Error{Code: agent.ErrDenied, Message: "requires capability " + c.String()}
	}
	return nil
}

// requireOn is require for operating on w: on a hidden window the capability
// is also limited by SetAgentHiddenWindowCapability.
func (s *agentSession) requireOn(w *windowRuntime, c Capability) *agent.Error {
	if e := s.require(c); e != nil {
		return e
	}
	if w.hidden && c > s.app.agentHiddenMax {
		return &agent.Error{Code: agent.ErrDenied, Message: fmt.Sprintf(
			"window %s is hidden: capability is limited to %s (App.SetAgentHiddenWindowCapability)",
			w.id, s.app.agentHiddenMax)}
	}
	return nil
}

// actMinCap returns the minimum capability any call with op requires before
// inspecting target-specific state or cross-window modal blocks.
func actMinCap(op string) Capability {
	if op == agent.OpSetValue {
		return Mutate
	}
	return Interact
}

// actNodeCap returns the exact capability required to run op on n when n
// supports op.
func (w *windowRuntime) actNodeCap(n *node, op string) (Capability, bool) {
	switch op {
	case agent.OpActivate:
		if !n.pressable() {
			return 0, false
		}
		if act, ok := n.action.(builtinTextMenuAction); ok && act.id == "" {
			target := w.focusBeforeMenuBar()
			if target == nil {
				target = w.focusedTextNode()
			}
			return target.textMenuCap(), true
		}
		return activateCap(n), true
	case agent.OpToggle:
		if !n.pressable() || n.checked < 0 {
			return 0, false
		}
		return activateCap(n), true
	case agent.OpSelect, agent.OpDeselect, agent.OpFocus, agent.OpScrollTo, agent.OpContextMenu:
		return Interact, true
	case agent.OpExpand, agent.OpCollapse:
		if !n.expandable() {
			return 0, false
		}
		list, _ := n.collectionItem()
		if list != nil && list.tree != nil {
			return Interact, true
		}
		return activateCap(n), true
	case agent.OpSetValue:
		if n.kind == kindTextField && n.tf.secure {
			return Sensitive, true
		}
		return Mutate, true
	default:
		return 0, false
	}
}

// validateAct performs read-only authorization, modal, revision, target, and static op checks for act.
func (s *agentSession) validateAct(w *windowRuntime, p agent.ActParams) (*node, nodeValue, *agent.Error) {
	if e := s.requireOn(w, Interact); e != nil {
		return nil, nodeValue{}, e
	}
	if blocker, byFP := w.modalBlock(); blocker != nil || byFP {
		if e := s.requireOn(w, actMinCap(p.Op)); e != nil {
			return nil, nodeValue{}, e
		}
		if p.Rev == w.semRev {
			if n := w.presented.byID.get(p.Target); n != nil && !n.isHidden() {
				if need, ok := w.actNodeCap(n, p.Op); ok {
					if e := s.requireOn(w, need); e != nil {
						return nil, nodeValue{}, e
					}
				}
			}
		}
		return nil, nodeValue{}, &agent.Error{Code: agent.ErrDisabled, Message: w.modalBlockedMessage(blocker, byFP)}
	}
	if p.Rev != w.semRev {
		return nil, nodeValue{}, &agent.Error{Code: agent.ErrStale, Message: fmt.Sprintf("rev %d is not current (%d); observe again", p.Rev, w.semRev)}
	}
	n := w.presented.byID.get(p.Target)
	if n == nil || n.isHidden() {
		return nil, nodeValue{}, &agent.Error{Code: agent.ErrNotFound, Message: w.presented.noElement(p.Target)}
	}
	if n.disabled && (p.Op != agent.OpContextMenu || !n.allowsContextMenu()) {
		return nil, nodeValue{}, &agent.Error{Code: agent.ErrDisabled, Message: p.Target + " is disabled"}
	}
	if w.presented.blocked(n) {
		return nil, nodeValue{}, &agent.Error{Code: agent.ErrDisabled, Message: p.Target + " is behind a modal dialog"}
	}
	if need, ok := w.actNodeCap(n, p.Op); ok {
		if e := s.requireOn(w, need); e != nil {
			return nil, nodeValue{}, e
		}
	}
	if err := w.presented.actOpError(n, p.Target, p.Op); err != nil {
		return nil, nodeValue{}, err
	}
	if p.Op != agent.OpSetValue {
		return n, nodeValue{}, nil
	}
	var v string
	if err := json.Unmarshal(p.Value, &v); err != nil || bytes.Equal(bytes.TrimSpace(p.Value), []byte("null")) {
		return nil, nodeValue{}, &agent.Error{Code: agent.ErrBadRequest, Message: "value must be a string"}
	}
	value, err := n.parseNodeValue(v)
	return n, value, err
}

func (f *frame) actOpError(n *node, target, op string) *agent.Error {
	switch op {
	case agent.OpActivate, agent.OpToggle:
		if op == agent.OpToggle && n.checked < 0 {
			return &agent.Error{Code: agent.ErrBadRequest, Message: target + " cannot " + op}
		}
		if n.isBusy() {
			return &agent.Error{Code: agent.ErrDisabled, Message: target + " is busy"}
		}
		if !n.pressable() {
			return &agent.Error{Code: agent.ErrBadRequest, Message: target + " cannot " + op}
		}
	case agent.OpSelect, agent.OpDeselect:
		if list, _ := n.collectionItem(); list == nil || !list.selectable || op == agent.OpDeselect && list.multi == nil {
			return &agent.Error{Code: agent.ErrBadRequest, Message: target + " cannot " + op}
		}
	case agent.OpExpand, agent.OpCollapse:
		if n.expanded == 0 {
			return &agent.Error{Code: agent.ErrBadRequest, Message: target + " cannot " + op}
		}
		if n.isBusy() {
			return &agent.Error{Code: agent.ErrDisabled, Message: target + " is busy"}
		}
		if !n.expandable() {
			return &agent.Error{Code: agent.ErrBadRequest, Message: target + " cannot " + op}
		}
	case agent.OpFocus:
		if !n.semanticFocusable() {
			return &agent.Error{Code: agent.ErrBadRequest, Message: target + " is not focusable"}
		}
	case agent.OpSetValue:
		if msg := n.staticSetValueError(); msg != "" {
			return &agent.Error{Code: agent.ErrBadRequest, Message: msg}
		}
	case agent.OpScrollTo:
	case agent.OpContextMenu:
		if _, _, ok := f.contextMenuTarget(n); !ok {
			return &agent.Error{Code: agent.ErrBadRequest, Message: target + " has no context menu"}
		}
	default:
		return &agent.Error{Code: agent.ErrBadRequest, Message: "unknown op " + op}
	}
	return nil
}

func (n *node) liveSelectionState() (*listSpec, int, bool, collectionItemStatus) {
	list, i, status := n.liveCollectionItemState()
	if status != collectionItemOK {
		return list, i, false, status
	}
	if list.multi != nil {
		return list, i, list.multi.s.Has(list.key(i)), collectionItemOK
	}
	return list, i, list.selected == i, collectionItemOK
}

func (s *agentSession) act(w *windowRuntime, p agent.ActParams) (uint64, *agent.Error) {
	if w == nil || w.closed || w.presented == nil {
		return 0, &agent.Error{Code: agent.ErrNotFound, Message: "no presented window"}
	}
	if _, _, e := s.validateAct(w, p); e != nil {
		return 0, e
	}
	w.flushDiscreteInput()
	if w.closed || w.presented == nil {
		return 0, &agent.Error{Code: agent.ErrNotFound, Message: "no presented window"}
	}
	n, setVal, e := s.validateAct(w, p)
	if e != nil {
		return 0, e
	}
	nextGen := w.gen + 1
	marks := w.discreteFlushSnapshot()
	defer w.markDiscreteInput(marks)
	switch p.Op {
	case agent.OpActivate, agent.OpToggle:
		if err := w.press(n); err != nil {
			return 0, actionError(err)
		}
	case agent.OpSelect, agent.OpDeselect:
		want := p.Op == agent.OpSelect
		list, _, selected, status := n.liveSelectionState()
		if err := collectionStatusError(status); err != nil {
			return 0, actionError(err)
		}
		isSinglePopup := want && list.popup != nil && list.popup.onSelect != nil && list.multi == nil
		if selected == want && !isSinglePopup {
			return nextGen, nil
		}
		w.dismissFrom(n)
		// OnDismiss can close the window, change selection or move the item.
		if w.closed {
			return 0, &agent.Error{Code: agent.ErrNotFound, Message: "no presented window"}
		}
		list, i, selected, status := n.liveSelectionState()
		if err := collectionStatusError(status); err != nil {
			return 0, actionError(err)
		}
		isSinglePopup = want && list.popup != nil && list.popup.onSelect != nil && list.multi == nil
		if selected == want && !isSinglePopup {
			return nextGen, nil
		}
		cx := w.nodeContext(n)
		list.commitRowSelect(cx, i, want)
		w.afterHandler(n.owner, causeAgent, n.id)
	case agent.OpExpand, agent.OpCollapse:
		if err := w.setNodeExpanded(n, p.Op == agent.OpExpand); err != nil {
			return 0, actionError(err)
		}
	case agent.OpFocus:
		if err := w.focusSemantic(n); err != nil {
			return 0, actionError(err)
		}
	case agent.OpSetValue:
		if e := w.applyNodeValue(n, setVal); e != nil {
			return 0, e
		}
	case agent.OpScrollTo:
		w.scrollIntoView(n)
	case agent.OpContextMenu:
		if !w.openContextMenu(n) {
			return 0, &agent.Error{Code: agent.ErrBadRequest, Message: p.Target + " has no context menu"}
		}
	}
	return nextGen, nil
}

func (n *node) staticSetValueError() string {
	if edit := n.valueActions(); edit != nil {
		if edit.set == nil {
			return n.id + " rejected the value"
		}
		return ""
	}
	switch {
	case n.attrs != nil && (n.attrs.dateSegment != nil || n.attrs.semReadOnly):
		return n.id + " has no value setter"
	case n.kind == kindTextField && n.tf.readOnly:
		return n.id + " is read-only"
	case n.kind != kindTextField && n.slider == nil && n.sel == nil:
		return n.id + " has no value"
	}
	return ""
}

type nodeValue struct {
	text   string
	number float64
	key    string
	clear  bool
}

// parseNodeValue validates built-in formats without dismissing a layer or
// calling a handler. Custom setters validate and apply their own format.
func (n *node) parseNodeValue(v string) (nodeValue, *agent.Error) {
	value := nodeValue{text: v}
	switch {
	case n.valueActions() != nil:
	case n.kind == kindTextField && n.tf.number != nil:
		f, ok := parseNumber(v)
		if !ok {
			return value, &agent.Error{Code: agent.ErrBadRequest, Message: fmt.Sprintf("%q is not a number", v)}
		}
		value.number = f
	case n.slider != nil:
		f, err := strconv.ParseFloat(strings.TrimSpace(v), 32)
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
			return value, &agent.Error{Code: agent.ErrBadRequest, Message: fmt.Sprintf("%q is not a number", v)}
		}
		value.number = f
	case n.sel != nil:
		key, clearSel, errCode := n.sel.resolve(v)
		if errCode == "disabled" {
			return value, &agent.Error{Code: agent.ErrDisabled, Message: "option is disabled on " + n.id}
		}
		if errCode != "" {
			if n.private {
				return value, &agent.Error{Code: agent.ErrBadRequest, Message: "value is not a valid option of " + n.id}
			}
			return value, &agent.Error{Code: agent.ErrBadRequest, Message: fmt.Sprintf("%q is not an option of %s", v, n.id)}
		}
		value.key, value.clear = key, clearSel
	}
	return value, nil
}

// setNodeValue is the accessibility entry point. Agent validates the same
// value both before and after flushing discrete input.
func (w *windowRuntime) setNodeValue(n *node, v string) *agent.Error {
	if msg := n.staticSetValueError(); msg != "" {
		return &agent.Error{Code: agent.ErrBadRequest, Message: msg}
	}
	value, err := n.parseNodeValue(v)
	if err != nil {
		return err
	}
	return w.applyNodeValue(n, value)
}

func (w *windowRuntime) applyNodeValue(n *node, value nodeValue) *agent.Error {
	v := value.text
	if edit := n.valueActions(); edit != nil {
		if !edit.set(w.nodeContext(n), v) {
			return &agent.Error{Code: agent.ErrBadRequest, Message: n.id + " rejected the value"}
		}
		w.dismissFrom(n)
		w.afterHandler(n.owner, causeAgent, n.id)
		return nil
	}
	w.dismissFrom(n)
	if n.kind == kindTextField && n.tf.number != nil {
		w.numberSet(n, value.number)
		return nil
	}
	if n.slider != nil {
		if n.slider.set == nil {
			return &agent.Error{Code: agent.ErrBadRequest, Message: n.id + " is read-only"}
		}
		n.slider.set(w.nodeContext(n), float32(value.number), false)
		w.afterHandler(n.owner, causeAgent, n.id)
		return nil
	}
	if n.sel != nil {
		if w.closed {
			return &agent.Error{Code: agent.ErrNotFound, Message: "no presented window"}
		}
		if n.sel.apply != nil {
			if ok, errCode := n.sel.apply(w.nodeContext(n), value.key, value.clear); !ok {
				switch errCode {
				case "disabled":
					return &agent.Error{Code: agent.ErrDisabled, Message: "option is disabled on " + n.id}
				case "not_found":
					return &agent.Error{Code: agent.ErrNotFound, Message: "option is no longer available"}
				default:
					return &agent.Error{Code: agent.ErrBadRequest, Message: "value is not a valid option of " + n.id}
				}
			}
		}
		w.afterHandler(n.owner, causeAgent, n.id)
		return nil
	}
	v = sanitizeFor(n, v)
	var after func(cx *Cx)
	if c := n.tf.combo; c != nil {
		c.state.close() // not typed: no list
		// Only Combobox treats an exact match as a selection. Search
		// suggestions are accepted by the user, never by setting text.
		if c.onSelect != nil {
			if i := slices.Index(c.options, v); i >= 0 {
				after = func(cx *Cx) { c.onSelect(cx, i) }
			}
		}
	}
	w.commitFieldText(n, v, causeAgent, true, after)
	return nil
}

// activateCap is the capability activating n needs.
func activateCap(n *node) Capability {
	if n.opensCollectionItem() {
		return Mutate
	}
	need := Mutate
	if n.selectRow {
		need = Interact
	} else if n.action != nil && n.onClick == nil && n.toggle == nil {
		return n.action.actionCap()
	}
	if n.action != nil {
		need = max(need, n.action.actionCap())
	}
	return need
}

func (s *agentSession) invoke(w *windowRuntime, p agent.InvokeParams) (uint64, *agent.Error) {
	if w == nil || w.closed || w.presented == nil {
		return 0, &agent.Error{Code: agent.ErrNotFound, Message: "no presented window"}
	}
	meta := s.app.lookupAction(p.Action)
	if meta == nil {
		// Unregistered actions may be mounted by a pending discrete flush; require
		// Read parity with observe/screenshot before flushing.
		if e := s.requireOn(w, Read); e != nil {
			return 0, e
		}
	} else {
		if e := s.requireOn(w, meta.cap); e != nil {
			return 0, e
		}
		if blocker, byFP := w.modalBlock(); blocker != nil || byFP {
			return 0, &agent.Error{Code: agent.ErrDisabled, Message: w.modalBlockedMessage(blocker, byFP)}
		}
	}
	w.flushDiscreteInput()
	if w.closed || w.presented == nil {
		return 0, &agent.Error{Code: agent.ErrNotFound, Message: "no presented window"}
	}
	meta = s.app.lookupAction(p.Action)
	if meta == nil {
		return 0, &agent.Error{Code: agent.ErrNotFound, Message: "no action " + p.Action}
	}
	if e := s.requireOn(w, meta.cap); e != nil {
		return 0, e
	}
	if blocker, byFP := w.modalBlock(); blocker != nil || byFP {
		return 0, &agent.Error{Code: agent.ErrDisabled, Message: w.modalBlockedMessage(blocker, byFP)}
	}
	from := w.focusedNode()
	if p.Target != "" {
		from = w.presented.byID.get(p.Target)
		if from == nil || from.isHidden() {
			return 0, &agent.Error{Code: agent.ErrNotFound, Message: w.presented.noElement(p.Target)}
		}
		if w.presented.blocked(from) {
			return 0, &agent.Error{Code: agent.ErrDisabled, Message: p.Target + " is behind a modal dialog"}
		}
	}
	if from == nil {
		from = w.rootElement()
	}
	raw := rawCall{meta: meta, arg: p.Arg}
	if err := w.checkIndirect(from, raw); err != nil {
		return 0, actionError(err)
	}
	call, err := raw.prepare()
	if err != nil {
		return 0, actionError(err)
	}
	nextGen := w.gen + 1
	marks := w.discreteFlushSnapshot()
	defer w.markDiscreteInput(marks)
	if p.Target != "" {
		w.dismissFrom(from)
	}
	if err := w.dispatchIndirect(from, call); err != nil {
		return 0, actionError(err)
	}
	return nextGen, nil
}

// invokeApp dispatches an action to the application-level handlers while
// no window is open (ADR-011).
func (s *agentSession) invokeApp(p agent.InvokeParams) *agent.Error {
	meta := s.app.lookupAction(p.Action)
	if meta == nil {
		return &agent.Error{Code: agent.ErrNotFound, Message: "no action " + p.Action}
	}
	if e := s.require(meta.cap); e != nil {
		return e
	}
	if appModal := s.app.activeAppModal(); appModal != nil {
		top := s.app.topmostModalTarget(appModal)
		return &agent.Error{Code: agent.ErrDisabled, Message: fmt.Sprintf("application is blocked by modal window %s", top.id)}
	}
	if p.Target != "" {
		return &agent.Error{Code: agent.ErrNotFound, Message: "no window is open for target " + p.Target}
	}
	call, err := (rawCall{meta: meta, arg: p.Arg}).prepare()
	if err != nil {
		return actionError(err)
	}
	if err := s.app.dispatchApp(call); err != nil {
		return actionError(err)
	}
	return nil
}

func actionError(err error) *agent.Error {
	var nh ErrNoHandler
	if errors.As(err, &nh) || errors.Is(err, errGridItemGone) {
		return &agent.Error{Code: agent.ErrNotFound, Message: err.Error()}
	}
	if errors.Is(err, errCollectionItemDisabled) {
		return &agent.Error{Code: agent.ErrDisabled, Message: err.Error()}
	}
	var mb errModalBlocked
	if errors.As(err, &mb) {
		return &agent.Error{Code: agent.ErrDisabled, Message: err.Error()}
	}
	var ae actionArgError
	if errors.As(err, &ae) {
		return &agent.Error{Code: agent.ErrBadRequest, Message: err.Error()}
	}
	return &agent.Error{Code: agent.ErrFailed, Message: err.Error()}
}
