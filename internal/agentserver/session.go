package agentserver

import (
	"bufio"
	"encoding/json"
	"io"
	"net"
	"os"
	"reflect"
	"sync"
	"sync/atomic"
	"time"

	"github.com/linuxsong/ambi/agent"
	"github.com/linuxsong/ambi/internal/corebridge"
)

// Per-connection backpressure limits, including UI posts, waiters, and the
// response line currently being written. The byte limit matches the client
// scanner's maximum response line.
const (
	maxAgentInFlight      = 256
	maxAgentResponses     = 128
	maxAgentResponseBytes = 64 << 20
	maxScannerBytes       = 16 << 20
)

type agentBudget struct {
	inFlight  int
	responses int
	bytes     int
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

// session serves one Agent connection on the UI thread.
type session struct {
	server             *Server
	granted            uint8
	hello              bool
	replay             *replayCache
	pending            map[string]*pendingRequest
	out                func(agent.Response)
	closeFn            func()
	stopReadFn         func()
	startDrainFn       func(deadline time.Time)
	inHandle           int
	pendingExecWaiters int
	drainPending       bool
	closed             atomic.Bool
}

type sessionIO struct {
	mu         sync.Mutex
	cond       *sync.Cond
	queue      [][]byte
	budget     agentBudget
	readClosed bool
	draining   bool
	closed     bool
	drainOnce  sync.Once
	closeOnce  sync.Once
	writeDone  chan struct{}
}

// Serve serves one Agent protocol session over r and w until EOF, error, or
// server shutdown. os.Stdin and os.Stdout are never closed; shared closers are
// closed only once.
func (s *Server) Serve(r io.Reader, w io.Writer) {
	s.serveWithClose(r, w, func() { closeAgentStreams(r, w) })
}

// ServeConn serves one Agent protocol session on c and closes c on teardown.
func (s *Server) ServeConn(c net.Conn) {
	s.serveWithClose(c, c, func() { _ = c.Close() })
}

func (s *Server) serveWithClose(r io.Reader, w io.Writer, closeStreams func()) {
	state := &sessionIO{writeDone: make(chan struct{})}
	state.cond = sync.NewCond(&state.mu)
	sess := &session{
		server:  s,
		granted: corebridge.AgentCapRead,
		replay:  newReplayCache(maxAgentReplay),
	}
	teardown := func() {
		state.closeOnce.Do(func() {
			sess.closed.Store(true)
			state.mu.Lock()
			state.closed = true
			state.queue = nil
			state.cond.Broadcast()
			state.mu.Unlock()
			if closeStreams != nil {
				closeStreams()
			}
			s.unregisterSession(sess)
			_ = s.app.Post(func() { sess.closeUI() })
		})
	}
	sess.out = func(resp agent.Response) {
		s.enqueueResponse(sess, state, resp, teardown)
	}
	sess.closeFn = teardown
	sess.stopReadFn = func() {
		state.mu.Lock()
		state.readClosed = true
		state.mu.Unlock()
	}
	sess.startDrainFn = func(deadline time.Time) {
		sess.closed.Store(true)
		state.mu.Lock()
		state.readClosed = true
		state.draining = true
		state.cond.Broadcast()
		state.mu.Unlock()
		state.drainOnce.Do(func() {
			go finishSessionDrain(state, deadline, teardown)
		})
	}
	if !s.registerSession(sess) {
		close(state.writeDone)
		teardown()
		return
	}
	go runSessionWriter(w, state, teardown)
	go s.runSessionReader(r, sess, state, teardown)
}

func (s *Server) enqueueResponse(sess *session, state *sessionIO, resp agent.Response, teardown func()) {
	if sess.closed.Load() {
		return
	}
	line, err := json.Marshal(resp)
	line = append(line, '\n')
	state.mu.Lock()
	defer state.mu.Unlock()
	if state.closed || state.draining {
		return
	}
	if err != nil || !state.budget.enqueue(len(line)) {
		state.closed = true
		sess.closed.Store(true)
		// Run teardown asynchronously so a slow Close never blocks the UI thread.
		go teardown()
		return
	}
	state.queue = append(state.queue, line)
	state.cond.Signal()
}

func finishSessionDrain(state *sessionIO, deadline time.Time, teardown func()) {
	if wait := time.Until(deadline); wait > 0 {
		timer := time.NewTimer(wait)
		select {
		case <-state.writeDone:
			timer.Stop()
		case <-timer.C:
		}
	}
	teardown()
}

func runSessionWriter(w io.Writer, state *sessionIO, teardown func()) {
	defer close(state.writeDone)
	defer teardown()
	for {
		line, ok := nextQueuedLine(state)
		if !ok {
			return
		}
		if n, err := w.Write(line); err != nil || n != len(line) {
			return
		}
		state.mu.Lock()
		state.budget.written(len(line))
		state.mu.Unlock()
	}
}

func nextQueuedLine(state *sessionIO) ([]byte, bool) {
	state.mu.Lock()
	defer state.mu.Unlock()
	for len(state.queue) == 0 && !state.closed && !state.draining {
		state.cond.Wait()
	}
	if state.closed || (state.draining && len(state.queue) == 0) {
		return nil, false
	}
	line := state.queue[0]
	state.queue[0] = nil
	if len(state.queue) == 1 {
		state.queue = state.queue[:0]
	} else {
		state.queue = state.queue[1:]
	}
	return line, true
}

func (s *Server) runSessionReader(r io.Reader, sess *session, state *sessionIO, teardown func()) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), maxScannerBytes)
	for sc.Scan() {
		state.mu.Lock()
		if state.closed || state.draining {
			state.mu.Unlock()
			return
		}
		if state.readClosed {
			state.mu.Unlock()
			continue
		}
		accepted := state.budget.accept()
		state.mu.Unlock()
		if !accepted {
			teardown()
			return
		}
		var req agent.Request
		if err := json.Unmarshal(sc.Bytes(), &req); err != nil {
			sess.out(agent.Response{Error: &agent.Error{Code: agent.ErrBadRequest, Message: err.Error()}})
			continue
		}
		if !s.app.Post(func() { sess.handle(req) }) {
			break
		}
	}
	state.mu.Lock()
	shouldTeardown := !state.closed && !state.draining && !state.readClosed
	state.mu.Unlock()
	if shouldTeardown {
		teardown()
	}
}

func (sess *session) closeUI() {
	sess.pending = nil
	if sess.replay != nil {
		sess.replay.reset()
	}
	if sess.server != nil {
		sess.server.removeSessionWaiters(sess)
	}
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
