package web

import (
	"bytes"
	"errors"
	"io"
	"sync"
)

const (
	// maxAgentSessions caps concurrent JSON-Lines sessions bridged to the Worker.
	maxAgentSessions = 4
	// maxAgentInboundLines caps unread inbound JSON-Lines per session.
	maxAgentInboundLines = 256
	// maxAgentLineBytes caps one inbound JSON line (excluding trailing newline),
	// matching agentserver's scanner limit.
	maxAgentLineBytes = 16 << 20
	// maxAgentOutboundBytes caps one outbound JSON line (excluding trailing newline),
	// matching agentserver's response budget.
	maxAgentOutboundBytes = 64 << 20
)

var (
	errAgentLineTooLarge = errors.New("platform/web: agent line exceeds limit")
	errAgentClosed       = io.ErrClosedPipe
)

type agentConnState uint8

const (
	agentConnOpen agentConnState = iota
	agentConnClosed
)

type webAgentState struct {
	mu      sync.Mutex
	handler func(io.ReadWriteCloser)
	closed  bool
	conns   map[uint64]*webAgentConn

	// Configured once before Platform.Run attaches JS callbacks.
	sendLine  func(connID uint64, line string) bool
	sendClose func(connID uint64)
}

func (s *webAgentState) setHandler(fn func(io.ReadWriteCloser)) {
	s.mu.Lock()
	if !s.closed {
		s.handler = fn
	}
	s.mu.Unlock()
}

func (s *webAgentState) openConn(id uint64) bool {
	if id == 0 {
		return false
	}
	s.mu.Lock()
	if s.closed || s.handler == nil || len(s.conns) >= maxAgentSessions {
		s.mu.Unlock()
		return false
	}
	if s.conns == nil {
		s.conns = make(map[uint64]*webAgentConn, maxAgentSessions)
	}
	if _, exists := s.conns[id]; exists {
		s.mu.Unlock()
		return false
	}
	c := newWebAgentConn(s, id)
	s.conns[id] = c
	fn := s.handler
	s.mu.Unlock()

	// Run the session handler outside s.mu on its own goroutine so blocking reads
	// or re-entrant Close calls never deadlock the Worker callback thread.
	go func() {
		defer func() { _ = c.Close() }()
		fn(c)
	}()
	return true
}

func (s *webAgentState) pushLine(id uint64, raw []byte) bool {
	c := s.lookupConn(id)
	if c == nil {
		return false
	}
	return c.pushInbound(raw)
}

func (s *webAgentState) handleClose(id uint64) {
	s.mu.Lock()
	c := s.conns[id]
	if c != nil {
		delete(s.conns, id)
	}
	s.mu.Unlock()
	if c != nil {
		c.closeLocal()
	}
}

func (s *webAgentState) closeAll() {
	s.mu.Lock()
	s.closed = true
	if len(s.conns) == 0 {
		s.conns = nil
		s.mu.Unlock()
		return
	}
	list := make([]*webAgentConn, 0, len(s.conns))
	for _, c := range s.conns {
		list = append(list, c)
	}
	s.conns = nil
	s.mu.Unlock()

	for _, c := range list {
		c.closeLocal()
	}
}

func (s *webAgentState) lookupConn(id uint64) *webAgentConn {
	s.mu.Lock()
	c := s.conns[id]
	s.mu.Unlock()
	return c
}

func (s *webAgentState) removeConn(id uint64, target *webAgentConn) {
	s.mu.Lock()
	if s.conns[id] == target {
		delete(s.conns, id)
	}
	s.mu.Unlock()
}

func (s *webAgentState) activeConns() int {
	s.mu.Lock()
	n := len(s.conns)
	s.mu.Unlock()
	return n
}

type webAgentConn struct {
	parent  *webAgentState
	id      uint64
	writeMu sync.Mutex

	mu      sync.Mutex
	cond    *sync.Cond
	state   agentConnState
	inLines [][]byte
	inOff   int
	outBuf  []byte
}

func newWebAgentConn(parent *webAgentState, id uint64) *webAgentConn {
	c := &webAgentConn{
		parent: parent,
		id:     id,
		state:  agentConnOpen,
	}
	c.cond = sync.NewCond(&c.mu)
	return c
}

func normalizeAgentInboundLine(raw []byte) ([]byte, bool) {
	if bytes.HasSuffix(raw, []byte("\n")) {
		raw = raw[:len(raw)-1]
	}
	if bytes.HasSuffix(raw, []byte("\r")) {
		raw = raw[:len(raw)-1]
	}
	if len(raw) > maxAgentLineBytes {
		return nil, false
	}
	if len(raw) == 0 {
		return nil, true
	}
	if bytes.ContainsAny(raw, "\r\n") {
		return nil, false
	}
	line := make([]byte, len(raw)+1)
	copy(line, raw)
	line[len(raw)] = '\n'
	return line, true
}

func (c *webAgentConn) pushInbound(raw []byte) bool {
	line, ok := normalizeAgentInboundLine(raw)
	if !ok {
		_ = c.Close()
		return false
	}
	if len(line) == 0 {
		return true
	}
	c.mu.Lock()
	if c.state != agentConnOpen || len(c.inLines) >= maxAgentInboundLines {
		c.mu.Unlock()
		_ = c.Close()
		return false
	}
	c.inLines = append(c.inLines, line)
	c.cond.Signal()
	c.mu.Unlock()
	return true
}

func (c *webAgentConn) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for len(c.inLines) == 0 && c.state == agentConnOpen {
		c.cond.Wait()
	}
	if len(c.inLines) == 0 {
		return 0, io.EOF
	}
	cur := c.inLines[0]
	n := copy(p, cur[c.inOff:])
	c.inOff += n
	if c.inOff >= len(cur) {
		c.inLines[0] = nil
		c.inLines = c.inLines[1:]
		if len(c.inLines) == 0 {
			c.inLines = nil
		}
		c.inOff = 0
	}
	return n, nil
}

func (c *webAgentConn) drainOutboundLines(p []byte) ([]string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.state != agentConnOpen {
		return nil, errAgentClosed
	}
	if len(p) > maxAgentOutboundBytes+2 || len(c.outBuf) > maxAgentOutboundBytes+2-len(p) {
		return nil, errAgentLineTooLarge
	}
	c.outBuf = append(c.outBuf, p...)
	var lines []string
	for {
		idx := bytes.IndexByte(c.outBuf, '\n')
		if idx < 0 {
			break
		}
		raw := c.outBuf[:idx]
		if bytes.HasSuffix(raw, []byte("\r")) {
			raw = raw[:len(raw)-1]
		}
		if len(raw) > maxAgentOutboundBytes {
			return nil, errAgentLineTooLarge
		}
		if len(raw) > 0 {
			lines = append(lines, string(raw))
		}
		rest := len(c.outBuf) - (idx + 1)
		copy(c.outBuf, c.outBuf[idx+1:])
		c.outBuf = c.outBuf[:rest]
	}
	if len(c.outBuf) > maxAgentOutboundBytes {
		return nil, errAgentLineTooLarge
	}
	if len(c.outBuf) == 0 {
		c.outBuf = nil
	}
	return lines, nil
}

func (c *webAgentConn) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	// writeMu serializes outbound line ordering across concurrent writers while
	// keeping c.mu released during sendLine callbacks.
	c.writeMu.Lock()
	defer c.writeMu.Unlock()

	lines, err := c.drainOutboundLines(p)
	if err != nil {
		if errors.Is(err, errAgentLineTooLarge) {
			_ = c.Close()
		}
		return 0, err
	}
	for _, line := range lines {
		if c.parent.sendLine == nil || !c.parent.sendLine(c.id, line) {
			_ = c.Close()
			return 0, errAgentClosed
		}
	}
	return len(p), nil
}

func (c *webAgentConn) closeLocal() bool {
	c.mu.Lock()
	if c.state == agentConnClosed {
		c.mu.Unlock()
		return false
	}
	c.state = agentConnClosed
	c.inLines = nil
	c.inOff = 0
	c.outBuf = nil
	c.cond.Broadcast()
	c.mu.Unlock()
	return true
}

func (c *webAgentConn) Close() error {
	if !c.closeLocal() {
		return nil
	}
	c.parent.removeConn(c.id, c)
	if c.parent.sendClose != nil {
		c.parent.sendClose(c.id)
	}
	return nil
}
