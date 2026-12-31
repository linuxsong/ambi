// Package agentserver serves ambi's Agent protocol v2 over stdio, private
// Unix sockets, or arbitrary io streams using internal/corebridge without
// importing ambi/core or maintaining global runtime state.
package agentserver

import (
	"errors"
	"net"
	"reflect"
	"sync"
	"time"

	"github.com/linuxsong/ambi/internal/corebridge"
)

const (
	defaultActTimeout   = 5 * time.Second
	defaultDrainTimeout = 100 * time.Millisecond
)

// Option configures a Server created by Attach.
type Option func(*Server)

// WithActTimeout overrides the settlement timeout used by act and invoke.
// Non-positive durations are ignored.
func WithActTimeout(d time.Duration) Option {
	return func(s *Server) {
		if d > 0 {
			s.actTimeout = d
		}
	}
}

// Server manages Agent protocol sessions, listeners, and per-window waiters
// for a single corebridge.AppHandle instance.
type Server struct {
	app            corebridge.AppHandle
	runtime        corebridge.AgentRuntime
	actTimeout     time.Duration
	listenSocketFn func(path string) (net.Listener, error)

	mu               sync.Mutex
	stopped          bool
	starting         bool
	startDone        chan struct{}
	transportStarted bool
	sessions         map[*session]struct{}
	listener         net.Listener
	detachHook       func()
	drainTimer       *time.Timer

	// Fields below are accessed exclusively on the UI thread.
	waiters             map[uint64]*windowWaiters
	draining            bool
	phase1WaitersActive bool
	drainDeadline       time.Time
}

// Attach binds a new Server to app and registers its lifecycle hook.
// If app is nil or does not implement corebridge.AgentRuntime, Attach returns
// an error without calling AttachAgentHook.
func Attach(app corebridge.AppHandle, opts ...Option) (*Server, error) {
	if isNilValue(app) {
		return nil, errors.New("agentserver: nil app handle")
	}
	rt, ok := app.(corebridge.AgentRuntime)
	if !ok {
		return nil, errors.New("agentserver: app handle does not implement AgentRuntime")
	}
	s := &Server{
		app:        app,
		runtime:    rt,
		actTimeout: defaultActTimeout,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(s)
		}
	}
	detach, err := app.AttachAgentHook(s)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	if s.stopped {
		s.mu.Unlock()
		if detach != nil {
			detach()
		}
		return s, nil
	}
	s.detachHook = detach
	s.mu.Unlock()
	return s, nil
}

func (s *Server) stopAccepting(waitForStart, detach bool) error {
	s.mu.Lock()
	s.stopped = true
	sd := s.startDone
	s.mu.Unlock()

	if waitForStart && sd != nil {
		<-sd
	}

	s.mu.Lock()
	ln := s.listener
	var detachFn func()
	var timer *time.Timer
	if detach {
		detachFn = s.detachHook
		s.detachHook = nil
		timer = s.drainTimer
		s.drainTimer = nil
	}
	s.mu.Unlock()

	var err error
	if ln != nil {
		err = ln.Close()
		s.clearListener(ln)
	}
	if timer != nil {
		timer.Stop()
	}
	if detachFn != nil {
		detachFn()
	}
	return err
}

func (s *Server) detachAppHookAndStopTimer() {
	s.mu.Lock()
	detachFn := s.detachHook
	s.detachHook = nil
	timer := s.drainTimer
	s.drainTimer = nil
	s.mu.Unlock()
	if timer != nil {
		timer.Stop()
	}
	if detachFn != nil {
		detachFn()
	}
}

// Close immediately closes the listener (waiting for any in-flight Start call),
// detaches the app hook, and tears down all active sessions without touching
// UI-thread-only session fields.
func (s *Server) Close() error {
	err := s.stopAccepting(true, true)
	for _, sess := range s.snapshotSessions() {
		if sess.closeFn != nil {
			sess.closeFn()
		}
	}
	return err
}

// OnWindowAdded implements corebridge.AgentHook. Waiters are lazily allocated
// per window InstanceID, so non-AgentWindow values are safely ignored.
func (s *Server) OnWindowAdded(window any) {
	_, _ = asAgentWindow(window)
}

// OnWindowRemoved implements corebridge.AgentHook and drains all waiters
// attached to the removed window with onClose=true semantics.
func (s *Server) OnWindowRemoved(window any) {
	w, ok := asAgentWindow(window)
	if !ok {
		return
	}
	id := w.Info().InstanceID
	if id == 0 {
		return
	}
	ws := s.waiters[id]
	if ws == nil {
		return
	}
	s.drainWaiters(id, ws, w, true)
}

// OnResolveWaiters implements corebridge.AgentHook. During post_commit exit,
// core reports WaitState() with allowProducing=true semantics.
func (s *Server) OnResolveWaiters(window any) {
	w, ok := asAgentWindow(window)
	if !ok {
		return
	}
	id := w.Info().InstanceID
	if id == 0 {
		return
	}
	ws := s.waiters[id]
	if ws == nil {
		return
	}
	s.drainWaiters(id, ws, w, false)
}

// DrainClose initiates a non-blocking two-phase graceful shutdown on the UI
// thread. Phase 1 keeps the app hook attached up to defaultDrainTimeout so
// in-flight act/invoke settlement waiters can complete; Phase 2 flushes queued
// responses asynchronously on background goroutines.
func (s *Server) DrainClose() {
	s.beginDrainClose(true)
}

// OnAppClosing implements corebridge.AgentHook on the UI thread. It closes the
// listener, sweeps waiters, and begins non-blocking background session drains
// without waiting for future frame commits.
func (s *Server) OnAppClosing() {
	s.beginDrainClose(false)
}

func (s *Server) beginDrainClose(waitForExecWaiters bool) {
	if s.drainDeadline.IsZero() {
		s.drainDeadline = time.Now().Add(defaultDrainTimeout)
	}
	s.draining = true
	allowWaiters := waitForExecWaiters && s.app != nil && s.app.Alive()
	s.phase1WaitersActive = allowWaiters
	_ = s.stopAccepting(false, false)
	s.sweepWaitersForDrain(allowWaiters)

	hasPhase1 := false
	for _, sess := range s.snapshotSessions() {
		if sess.stopReadFn != nil {
			sess.stopReadFn()
		}
		if sess.inHandle > 0 || (allowWaiters && sess.pendingExecWaiters > 0) {
			sess.drainPending = true
			hasPhase1 = true
			continue
		}
		s.enterSessionPhase2Drain(sess, s.drainDeadline)
	}
	if hasPhase1 && allowWaiters {
		s.armPhase1DrainTimer(s.drainDeadline)
		return
	}
	s.phase1WaitersActive = false
	s.detachAppHookAndStopTimer()
}

func (s *Server) enterSessionPhase2Drain(sess *session, deadline time.Time) {
	sess.drainPending = false
	if sess.startDrainFn != nil {
		sess.startDrainFn(deadline)
	} else if sess.closeFn != nil {
		sess.closeFn()
	}
	sess.closeUI()
}

func (s *Server) hasPendingPhase1Sessions() bool {
	for _, sess := range s.snapshotSessions() {
		if sess.drainPending {
			return true
		}
	}
	return false
}

func (s *Server) maybeAdvanceSessionDrain(sess *session) {
	if sess == nil || !sess.drainPending || sess.inHandle > 0 || (s.phase1WaitersActive && sess.pendingExecWaiters > 0) {
		return
	}
	s.enterSessionPhase2Drain(sess, s.drainDeadline)
	if !s.hasPendingPhase1Sessions() {
		s.phase1WaitersActive = false
		s.detachAppHookAndStopTimer()
		s.sweepWaitersForDrain(false)
	}
}

func (s *Server) armPhase1DrainTimer(deadline time.Time) {
	s.mu.Lock()
	if s.drainTimer != nil {
		s.mu.Unlock()
		return
	}
	wait := max(time.Until(deadline), 0)
	s.drainTimer = time.AfterFunc(wait, func() {
		if s.app == nil || !s.app.Post(func() { s.finishDrainPhase1Timeout() }) {
			s.detachAppHookAndStopTimer()
			for _, sess := range s.snapshotSessions() {
				if sess.closeFn != nil {
					sess.closeFn()
				}
			}
		}
	})
	s.mu.Unlock()
}

func (s *Server) finishDrainPhase1Timeout() {
	s.phase1WaitersActive = false
	s.sweepWaitersForDrain(false)
	for _, sess := range s.snapshotSessions() {
		if !sess.drainPending {
			continue
		}
		if sess.inHandle > 0 {
			if sess.startDrainFn != nil {
				sess.startDrainFn(s.drainDeadline)
			} else if sess.closeFn != nil {
				sess.closeFn()
			}
			continue
		}
		s.enterSessionPhase2Drain(sess, s.drainDeadline)
	}
	s.detachAppHookAndStopTimer()
}

func (s *Server) sweepWaitersForDrain(allowExecWaiters bool) {
	for id, ws := range s.waiters {
		keep := ws.waiters[:0]
		for _, wt := range ws.waiters {
			keepWaiter := wt.session != nil && !wt.session.closed.Load() &&
				((wt.execSettlement && allowExecWaiters) || (!wt.execSettlement && wt.session.inHandle > 0))
			if !keepWaiter {
				wt.stopResolved()
				continue
			}
			keep = append(keep, wt)
		}
		clear(ws.waiters[len(keep):])
		ws.waiters = keep
		s.pruneWindowWaiters(id, ws)
	}
}

func (s *Server) registerSession(sess *session) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopped {
		return false
	}
	if s.sessions == nil {
		s.sessions = make(map[*session]struct{})
	}
	s.sessions[sess] = struct{}{}
	return true
}

func (s *Server) unregisterSession(sess *session) {
	s.mu.Lock()
	delete(s.sessions, sess)
	s.mu.Unlock()
}

func (s *Server) snapshotSessions() []*session {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.sessions) == 0 {
		return nil
	}
	sessions := make([]*session, 0, len(s.sessions))
	for sess := range s.sessions {
		sessions = append(sessions, sess)
	}
	return sessions
}

func asAgentWindow(window any) (corebridge.AgentWindow, bool) {
	if isNilValue(window) {
		return nil, false
	}
	w, ok := window.(corebridge.AgentWindow)
	if !ok {
		return nil, false
	}
	return w, true
}

func isNilValue(v any) bool {
	if v == nil {
		return true
	}
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Pointer, reflect.Interface, reflect.Slice, reflect.Map, reflect.Func, reflect.Chan:
		return rv.IsNil()
	default:
		return false
	}
}
