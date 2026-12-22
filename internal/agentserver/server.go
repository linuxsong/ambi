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
	app        corebridge.AppHandle
	runtime    corebridge.AgentRuntime
	detachHook func()
	actTimeout time.Duration

	mu               sync.Mutex
	stopped          bool
	starting         bool
	transportStarted bool
	sessions         map[*session]struct{}
	listener         net.Listener

	// waiters is accessed exclusively on the UI thread, keyed by window InstanceID.
	waiters map[uint64]*windowWaiters

	closeOnce sync.Once
	closeErr  error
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

// Close immediately closes the listener, detaches the app hook, and tears down
// all active sessions without touching UI-thread-only session fields.
func (s *Server) Close() error {
	s.closeOnce.Do(func() {
		s.mu.Lock()
		s.stopped = true
		ln := s.listener
		s.listener = nil
		sessions := s.takeSessionsLocked()
		detach := s.detachHook
		s.detachHook = nil
		s.mu.Unlock()

		var errs []error
		if ln != nil {
			if err := ln.Close(); err != nil {
				errs = append(errs, err)
			}
		}
		if detach != nil {
			detach()
		}
		for _, sess := range sessions {
			if sess.closeFn != nil {
				sess.closeFn()
			}
		}
		s.closeErr = errors.Join(errs...)
	})
	return s.closeErr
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

// OnAppClosing implements corebridge.AgentHook on the UI thread. It closes the
// listener and gracefully drains sessions, deferring sessions currently inside
// handle() by 100ms until their handler returns.
func (s *Server) OnAppClosing() {
	s.mu.Lock()
	s.stopped = true
	ln := s.listener
	s.listener = nil
	sessions := s.takeSessionsLocked()
	detach := s.detachHook
	s.detachHook = nil
	s.mu.Unlock()

	if ln != nil {
		_ = ln.Close()
	}
	if detach != nil {
		detach()
	}
	for _, sess := range sessions {
		if sess.inHandle > 0 {
			sess.drainTimeout = defaultDrainTimeout
			continue
		}
		if sess.drainFn != nil {
			sess.drainFn(defaultDrainTimeout)
		} else if sess.closeFn != nil {
			sess.closeFn()
		}
		sess.closeUI()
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

func (s *Server) takeSessionsLocked() []*session {
	if len(s.sessions) == 0 {
		return nil
	}
	sessions := make([]*session, 0, len(s.sessions))
	for sess := range s.sessions {
		sessions = append(sessions, sess)
	}
	s.sessions = nil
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
