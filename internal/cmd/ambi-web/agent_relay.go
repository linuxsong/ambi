//go:build !js

package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	agentEventsPath    = "/__ambi/agent/events"
	agentMessagePath   = "/__ambi/agent/message"
	agentTokenHeader   = "X-Ambi-Agent-Token" //nolint:gosec // HTTP header name, not a credential.
	agentSessionHeader = "X-Ambi-Agent-Session"

	maxAgentRelayClients       = 4
	maxAgentRelayLineBytes     = 16 << 20
	maxAgentRelayOutboundBytes = 64 << 20
	maxAgentPostBodyBytes      = maxAgentRelayOutboundBytes + (1 << 20)
	maxAgentSSESessionQueueLen = 64
	maxAgentSSEQueueLen        = maxAgentRelayClients * maxAgentSSESessionQueueLen
	maxAgentSSEControlReserve  = 64
	maxAgentSSEQueueBytes      = 64 << 20
	maxAgentClientQueueLen     = 128
	maxAgentClientQueueBytes   = maxAgentRelayOutboundBytes

	agentSSEHeartbeatInterval = 15 * time.Second
)

type enqueueStatus uint8

const (
	enqueueOK enqueueStatus = iota
	enqueueClosing
	enqueueOverflow
)

var (
	errRelayLineTooLarge = errors.New("ambi-web: agent relay line exceeds limit")
	errRelayInvalidJSON  = errors.New("ambi-web: invalid agent relay JSON")
)

type bundleAgentConfig struct {
	Events  string `json:"events"`
	Message string `json:"message"`
	Token   string `json:"token"`
}

type sseEvent struct {
	name    string
	session uint64
	data    string
}

type sseSessionUsage struct {
	bytes int
	count int
}

type ssePeer struct {
	mu          sync.Mutex
	closed      bool
	queuedBytes int
	queuedData  int
	sessions    map[uint64]sseSessionUsage
	ch          chan sseEvent
	done        chan struct{}
	replaced    chan struct{}
}

func newSSEPeer() *ssePeer {
	return &ssePeer{
		sessions: make(map[uint64]sseSessionUsage),
		ch:       make(chan sseEvent, maxAgentSSEQueueLen+maxAgentSSEControlReserve),
		done:     make(chan struct{}),
		replaced: make(chan struct{}),
	}
}

func (p *ssePeer) enqueue(name, data string) bool {
	return p.enqueueSession(name, 0, data)
}

func (p *ssePeer) dataQuotaAllowsLocked(session uint64, size int) bool {
	if size > maxAgentRelayLineBytes || size > maxAgentSSEQueueBytes-p.queuedBytes || p.queuedData >= maxAgentSSEQueueLen {
		return false
	}
	usage := p.sessions[session]
	return usage.count < maxAgentSSESessionQueueLen && size <= maxAgentRelayLineBytes-usage.bytes
}

func (p *ssePeer) enqueueSession(name string, session uint64, data string) bool {
	ev := sseEvent{name: name, session: session, data: data}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return false
	}
	// Control events (session == 0) bypass data quotas and use reserved channel capacity.
	if session == 0 {
		select {
		case p.ch <- ev:
			return true
		default:
			p.closed = true
			close(p.done)
			return false
		}
	}
	size := len(data)
	// Data-plane overflow rejects only the offending session; never close p.done here.
	if !p.dataQuotaAllowsLocked(session, size) {
		return false
	}
	select {
	case p.ch <- ev:
		p.queuedBytes += size
		p.queuedData++
		usage := p.sessions[session]
		usage.bytes += size
		usage.count++
		p.sessions[session] = usage
		return true
	default:
		return false
	}
}

func (p *ssePeer) markDequeued(ev sseEvent) {
	if ev.session == 0 {
		return
	}
	size := len(ev.data)
	p.mu.Lock()
	p.queuedBytes -= size
	if p.queuedBytes < 0 {
		p.queuedBytes = 0
	}
	if p.queuedData > 0 {
		p.queuedData--
	}
	if usage, ok := p.sessions[ev.session]; ok {
		usage.bytes -= size
		if usage.bytes < 0 {
			usage.bytes = 0
		}
		usage.count--
		if usage.count <= 0 {
			delete(p.sessions, ev.session)
		} else {
			p.sessions[ev.session] = usage
		}
	}
	p.mu.Unlock()
}

func (p *ssePeer) replace() {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return
	}
	p.closed = true
	close(p.replaced)
	close(p.done)
	p.mu.Unlock()
}

func (p *ssePeer) close() {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return
	}
	p.closed = true
	close(p.done)
	p.mu.Unlock()
}

type relayClient struct {
	id        uint64
	conn      net.Conn
	closeOnce sync.Once

	mu              sync.Mutex
	closed          bool
	closing         bool
	closedByBrowser bool
	queuedBytes     int
	sendCh          chan []byte
	done            chan struct{}
}

func newRelayClient(id uint64, conn net.Conn) *relayClient {
	return &relayClient{
		id:     id,
		conn:   conn,
		sendCh: make(chan []byte, maxAgentClientQueueLen),
		done:   make(chan struct{}),
	}
}

func relayPayloadSize(line []byte) int {
	if len(line) == 0 {
		return 0
	}
	if line[len(line)-1] == '\n' {
		return len(line) - 1
	}
	return len(line)
}

func (c *relayClient) closeConn() {
	c.closeOnce.Do(func() {
		_ = c.conn.Close()
	})
}

func (c *relayClient) enqueue(line []byte) enqueueStatus {
	size := relayPayloadSize(line)
	c.mu.Lock()
	if c.closed || c.closing {
		c.mu.Unlock()
		return enqueueClosing
	}
	if size > maxAgentClientQueueBytes-c.queuedBytes {
		c.closed = true
		close(c.done)
		c.mu.Unlock()
		c.closeConn()
		return enqueueOverflow
	}
	select {
	case c.sendCh <- line:
		c.queuedBytes += size
		c.mu.Unlock()
		return enqueueOK
	default:
		c.closed = true
		close(c.done)
		c.mu.Unlock()
		c.closeConn()
		return enqueueOverflow
	}
}

// enqueueClose queues a FIFO nil sentinel so previously accepted 204 responses
// flush to the Unix peer before closing conn. Returns false if it had to force-close.
func (c *relayClient) enqueueClose() bool {
	c.mu.Lock()
	c.closedByBrowser = true
	if c.closed || c.closing {
		c.mu.Unlock()
		return true
	}
	select {
	case c.sendCh <- nil:
		c.closing = true
		c.mu.Unlock()
		return true
	default:
		c.closed = true
		close(c.done)
		c.mu.Unlock()
		c.closeConn()
		return false
	}
}

func (c *relayClient) isClosing() bool {
	c.mu.Lock()
	v := c.closing || c.closed
	c.mu.Unlock()
	return v
}

// closeIfNotClosing aborts conn unless a browser-initiated graceful close
// sentinel has already transferred shutdown ownership to the writer pump.
func (c *relayClient) closeIfNotClosing() bool {
	c.mu.Lock()
	if c.closing {
		c.mu.Unlock()
		return false
	}
	alreadyClosed := c.closed
	if !alreadyClosed {
		c.closed = true
		close(c.done)
	}
	c.mu.Unlock()
	if !alreadyClosed {
		c.closeConn()
	}
	return true
}

func (c *relayClient) wasClosedByBrowser() bool {
	c.mu.Lock()
	v := c.closedByBrowser
	c.mu.Unlock()
	return v
}

func (c *relayClient) markDequeued(line []byte) {
	size := relayPayloadSize(line)
	c.mu.Lock()
	c.queuedBytes -= size
	if c.queuedBytes < 0 {
		c.queuedBytes = 0
	}
	c.mu.Unlock()
}

func (c *relayClient) close() {
	c.mu.Lock()
	if !c.closed {
		c.closed = true
		close(c.done)
	}
	c.mu.Unlock()
	c.closeConn()
}

type agentRelay struct {
	token string

	mu       sync.Mutex
	closed   bool
	nextID   uint64
	browser  *ssePeer
	clients  map[uint64]*relayClient
	listener net.Listener
	stopCh   chan struct{}

	wg sync.WaitGroup
}

func newAgentRelay() (*agentRelay, error) {
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return nil, err
	}
	return &agentRelay{
		token:   hex.EncodeToString(raw[:]),
		clients: make(map[uint64]*relayClient, maxAgentRelayClients),
		stopCh:  make(chan struct{}),
	}, nil
}

func (r *agentRelay) clientConfig() *bundleAgentConfig {
	return &bundleAgentConfig{
		Events:  agentEventsPath,
		Message: agentMessagePath,
		Token:   r.token,
	}
}

func (r *agentRelay) attachBrowser() *ssePeer {
	peer := newSSEPeer()
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		peer.close()
		return nil
	}
	oldBrowser := r.browser
	r.browser = peer
	oldClients := r.drainClientsLocked()
	r.mu.Unlock()

	if oldBrowser != nil {
		oldBrowser.replace()
	}
	for _, c := range oldClients {
		c.close()
	}
	return peer
}

func (r *agentRelay) detachBrowser(peer *ssePeer) {
	r.mu.Lock()
	if r.browser != peer {
		r.mu.Unlock()
		return
	}
	r.browser = nil
	oldClients := r.drainClientsLocked()
	r.mu.Unlock()

	peer.close()
	for _, c := range oldClients {
		c.close()
	}
}

func (r *agentRelay) drainClientsLocked() []*relayClient {
	if len(r.clients) == 0 {
		return nil
	}
	out := make([]*relayClient, 0, len(r.clients))
	for _, c := range r.clients {
		out = append(out, c)
	}
	clear(r.clients)
	return out
}

func (r *agentRelay) acceptClient(conn net.Conn) (*relayClient, *ssePeer, bool) {
	r.mu.Lock()
	if r.closed || r.browser == nil || len(r.clients) >= maxAgentRelayClients {
		r.mu.Unlock()
		return nil, nil, false
	}
	r.nextID++
	c := newRelayClient(r.nextID, conn)
	r.clients[c.id] = c
	peer := r.browser
	r.mu.Unlock()
	return c, peer, true
}

func (r *agentRelay) detachClient(id uint64, target *relayClient, notifyBrowser bool) {
	r.mu.Lock()
	cur := r.clients[id]
	if cur != target {
		r.mu.Unlock()
		return
	}
	delete(r.clients, id)
	peer := r.browser
	r.mu.Unlock()

	target.close()
	if notifyBrowser && !target.wasClosedByBrowser() && peer != nil {
		if !peer.enqueue("agent_close", `{"session":`+strconv.FormatUint(id, 10)+`}`) {
			r.detachBrowser(peer)
		}
	}
}

func (r *agentRelay) deliverToClient(id uint64, line []byte) {
	r.mu.Lock()
	c := r.clients[id]
	r.mu.Unlock()
	if c == nil {
		return
	}
	if c.enqueue(line) == enqueueOverflow {
		r.detachClient(id, c, true)
	}
}

func (r *agentRelay) closeClient(id uint64) {
	r.mu.Lock()
	c := r.clients[id]
	r.mu.Unlock()
	// Keep c in r.clients until its pumps exit and detachClient removes it, so
	// shutdown()/detachBrowser() still supervise closing clients and enforce the slot cap.
	if c != nil {
		_ = c.enqueueClose()
	}
}

func (r *agentRelay) shutdown() {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return
	}
	r.closed = true
	close(r.stopCh)
	ln := r.listener
	r.listener = nil
	peer := r.browser
	r.browser = nil
	clients := r.drainClientsLocked()
	r.mu.Unlock()

	if ln != nil {
		_ = ln.Close()
	}
	if peer != nil {
		peer.close()
	}
	for _, c := range clients {
		c.close()
	}
}

func (r *agentRelay) Close() {
	r.shutdown()
	r.wg.Wait()
}

func (r *agentRelay) ServeSocket(ctx context.Context, ln net.Listener) {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		_ = ln.Close()
		return
	}
	r.listener = ln
	// Register both goroutines before releasing r.mu so concurrent Close() cannot race wg.Wait().
	r.wg.Add(2)
	r.mu.Unlock()

	go func() {
		defer r.wg.Done()
		select {
		case <-ctx.Done():
			r.shutdown()
		case <-r.stopCh:
		}
	}()

	go func() {
		defer r.wg.Done()
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			c, peer, ok := r.acceptClient(conn)
			if !ok {
				_ = conn.Close()
				continue
			}
			if !peer.enqueue("agent_open", `{"session":`+strconv.FormatUint(c.id, 10)+`}`) {
				r.detachClient(c.id, c, false)
				r.detachBrowser(peer)
				continue
			}
			r.startClientPumps(c, peer)
		}
	}()
}

func (r *agentRelay) startClientPumps(c *relayClient, peer *ssePeer) {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		c.close()
		return
	}
	r.wg.Add(2)
	r.mu.Unlock()

	go func() {
		defer r.wg.Done()
		defer c.close()
		defer r.detachClient(c.id, c, true)
		for {
			select {
			case <-c.done:
				return
			case line := <-c.sendCh:
				if line == nil {
					return
				}
				c.markDequeued(line)
				if _, err := c.conn.Write(line); err != nil {
					return
				}
			}
		}
	}()
	go func() {
		defer r.wg.Done()
		defer func() {
			if c.closeIfNotClosing() {
				r.detachClient(c.id, c, true)
			}
		}()
		br := bufio.NewReaderSize(c.conn, 64*1024)
		for {
			line, err := readBoundedLine(br, maxAgentRelayLineBytes)
			if c.isClosing() || err != nil {
				return
			}
			if len(line) == 0 {
				continue
			}
			if !utf8ValidNoNewlines(line) || !json.Valid(line) {
				return
			}
			// Forward raw JSON via a two-data-line SSE event (1.0x size, zero re-escaping).
			// Data-plane overflow rejects only this session via enqueueSession returning false.
			if !peer.enqueueSession("agent_line", c.id, string(line)) {
				return
			}
		}
	}()
}

func utf8ValidNoNewlines(line []byte) bool {
	return !bytes.ContainsAny(line, "\r\n") && utf8.Valid(line)
}

func readBoundedLine(r *bufio.Reader, limit int) ([]byte, error) {
	var acc []byte
	for {
		frag, err := r.ReadSlice('\n')
		if len(frag) > limit+2 || len(acc) > limit+2-len(frag) {
			return nil, errRelayLineTooLarge
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			acc = append(acc, frag...)
			continue
		}
		if err != nil && !errors.Is(err, io.EOF) {
			return nil, err
		}
		if errors.Is(err, io.EOF) && len(acc) == 0 && len(frag) == 0 {
			return nil, io.EOF
		}
		line := frag
		if len(acc) > 0 {
			acc = append(acc, frag...)
			line = acc
		}
		line = bytes.TrimSuffix(line, []byte("\n"))
		line = bytes.TrimSuffix(line, []byte("\r"))
		if len(line) > limit {
			return nil, errRelayLineTooLarge
		}
		return line, nil
	}
}

func isLoopbackHost(host string) bool {
	if host == "" {
		return false
	}
	h := host
	if parsedHost, _, err := net.SplitHostPort(host); err == nil {
		h = parsedHost
	} else if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
		h = host[1 : len(host)-1]
	}
	if strings.EqualFold(h, "localhost") {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

func isSameOriginHeader(origin, reqHost string, wantTLS bool) bool {
	u, err := url.Parse(origin)
	if err != nil || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		return false
	}
	wantScheme := "http"
	if wantTLS {
		wantScheme = "https"
	}
	if u.Scheme != wantScheme {
		return false
	}
	return strings.EqualFold(u.Host, reqHost)
}

func checkAgentToken(got, want string) bool {
	if len(got) != len(want) || want == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(got), []byte(want)) == 1
}

func validateSSEAuth(r *http.Request, token string) int {
	if r.Method != http.MethodGet {
		return http.StatusMethodNotAllowed
	}
	if !isLoopbackHost(r.Host) {
		return http.StatusForbidden
	}
	if !checkAgentToken(r.URL.Query().Get("token"), token) {
		return http.StatusForbidden
	}
	if origin := r.Header.Get("Origin"); origin != "" && !isSameOriginHeader(origin, r.Host, r.TLS != nil) {
		return http.StatusForbidden
	}
	if sfs := r.Header.Get("Sec-Fetch-Site"); sfs != "" && sfs != "same-origin" && sfs != "none" {
		return http.StatusForbidden
	}
	return 0
}

func validateMessageAuth(r *http.Request, token string) int {
	if r.Method != http.MethodPost {
		return http.StatusMethodNotAllowed
	}
	if !isLoopbackHost(r.Host) {
		return http.StatusForbidden
	}
	ct, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || ct != "application/json" {
		return http.StatusUnsupportedMediaType
	}
	if !checkAgentToken(r.Header.Get(agentTokenHeader), token) {
		return http.StatusForbidden
	}
	origin := r.Header.Get("Origin")
	if origin == "" || !isSameOriginHeader(origin, r.Host, r.TLS != nil) {
		return http.StatusForbidden
	}
	if sfs := r.Header.Get("Sec-Fetch-Site"); sfs != "" && sfs != "same-origin" {
		return http.StatusForbidden
	}
	return 0
}

func (r *agentRelay) handleEvents(w http.ResponseWriter, req *http.Request) {
	if status := validateSSEAuth(req, r.token); status != 0 {
		http.Error(w, http.StatusText(status), status)
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		return
	}
	peer := r.attachBrowser()
	if peer == nil {
		http.Error(w, http.StatusText(http.StatusServiceUnavailable), http.StatusServiceUnavailable)
		return
	}
	defer r.detachBrowser(peer)

	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	if _, err := io.WriteString(w, ": ready\n\n"); err != nil {
		return
	}
	flusher.Flush()

	ticker := time.NewTicker(agentSSEHeartbeatInterval)
	defer ticker.Stop()

	for {
		// Prioritize terminal signals ahead of queued events so agent_replaced fires immediately.
		select {
		case <-peer.replaced:
			writeSSEReplaced(w, flusher)
			return
		case <-peer.done:
			writeSSEReplacedIfSet(w, flusher, peer)
			return
		default:
		}
		select {
		case <-req.Context().Done():
			return
		case <-peer.replaced:
			writeSSEReplaced(w, flusher)
			return
		case <-peer.done:
			writeSSEReplacedIfSet(w, flusher, peer)
			return
		case ev := <-peer.ch:
			peer.markDequeued(ev)
			if err := writeSSEEvent(w, ev); err != nil {
				return
			}
			flusher.Flush()
		case <-ticker.C:
			if _, err := io.WriteString(w, ": ping\n\n"); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}

func writeSSEEvent(w io.Writer, ev sseEvent) error {
	if ev.session != 0 {
		_, err := io.WriteString(w, "event: "+ev.name+"\ndata: "+strconv.FormatUint(ev.session, 10)+"\ndata: "+ev.data+"\n\n")
		return err
	}
	_, err := io.WriteString(w, "event: "+ev.name+"\ndata: "+ev.data+"\n\n")
	return err
}

func writeSSEReplaced(w io.Writer, flusher http.Flusher) {
	_, _ = io.WriteString(w, "event: agent_replaced\ndata: {}\n\n")
	flusher.Flush()
}

func writeSSEReplacedIfSet(w io.Writer, flusher http.Flusher, peer *ssePeer) {
	select {
	case <-peer.replaced:
		writeSSEReplaced(w, flusher)
	default:
	}
}

type agentPostMsg struct {
	Op      string          `json:"op"`
	Session uint64          `json:"session"`
	Payload json.RawMessage `json:"payload"`
}

func normalizeOutboundJSON(raw json.RawMessage) ([]byte, error) {
	if len(raw) == 0 {
		return nil, errRelayInvalidJSON
	}
	if len(raw) > maxAgentRelayOutboundBytes {
		return nil, errRelayLineTooLarge
	}
	data := []byte(raw)
	if bytes.ContainsAny(data, "\r\n") {
		var buf bytes.Buffer
		if err := json.Compact(&buf, data); err != nil {
			return nil, errRelayInvalidJSON
		}
		data = buf.Bytes()
	} else if !json.Valid(data) {
		return nil, errRelayInvalidJSON
	}
	if len(data) > maxAgentRelayOutboundBytes {
		return nil, errRelayLineTooLarge
	}
	line := make([]byte, len(data)+1)
	copy(line, data)
	line[len(data)] = '\n'
	return line, nil
}

func (r *agentRelay) rejectPost(w http.ResponseWriter, status int, hdrSession, bodySession uint64) {
	if hdrSession != 0 {
		r.closeClient(hdrSession)
	}
	if bodySession != 0 && bodySession != hdrSession {
		r.closeClient(bodySession)
	}
	http.Error(w, http.StatusText(status), status)
}

func parseAgentSessionHeader(raw string) (uint64, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return 0, true
	}
	id, err := strconv.ParseUint(trimmed, 10, 64)
	if err != nil || id == 0 {
		return 0, false
	}
	return id, true
}

func (r *agentRelay) handleMessage(w http.ResponseWriter, req *http.Request) {
	if status := validateMessageAuth(req, r.token); status != 0 {
		http.Error(w, http.StatusText(status), status)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	hdrSession, hdrOK := parseAgentSessionHeader(req.Header.Get(agentSessionHeader))
	if !hdrOK {
		http.Error(w, http.StatusText(http.StatusBadRequest), http.StatusBadRequest)
		return
	}
	req.Body = http.MaxBytesReader(w, req.Body, maxAgentPostBodyBytes)
	dec := json.NewDecoder(req.Body)
	var msg agentPostMsg
	if err := dec.Decode(&msg); err != nil {
		status := http.StatusBadRequest
		if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
			status = http.StatusRequestEntityTooLarge
		}
		r.rejectPost(w, status, hdrSession, msg.Session)
		return
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		r.rejectPost(w, http.StatusBadRequest, hdrSession, msg.Session)
		return
	}
	if msg.Session == 0 || (hdrSession != 0 && hdrSession != msg.Session) {
		r.rejectPost(w, http.StatusBadRequest, hdrSession, msg.Session)
		return
	}
	switch msg.Op {
	case "line":
		line, err := normalizeOutboundJSON(msg.Payload)
		if err != nil {
			status := http.StatusBadRequest
			if errors.Is(err, errRelayLineTooLarge) {
				status = http.StatusRequestEntityTooLarge
			}
			r.rejectPost(w, status, hdrSession, msg.Session)
			return
		}
		r.deliverToClient(msg.Session, line)
	case "close":
		r.closeClient(msg.Session)
	default:
		r.rejectPost(w, http.StatusBadRequest, hdrSession, msg.Session)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func injectAgentConfigIntoIndexHTML(indexHTML []byte, cfg *bundleAgentConfig) []byte {
	if cfg == nil {
		return indexHTML
	}
	const marker = `<script type="application/json" id="ambi-bundle-assets">`
	start := bytes.Index(indexHTML, []byte(marker))
	if start < 0 {
		return indexHTML
	}
	jsonStart := start + len(marker)
	jsonEndRel := bytes.Index(indexHTML[jsonStart:], []byte("</script>"))
	if jsonEndRel < 0 {
		return indexHTML
	}
	jsonEnd := jsonStart + jsonEndRel
	var obj map[string]any
	if err := json.Unmarshal(indexHTML[jsonStart:jsonEnd], &obj); err != nil || obj == nil {
		return indexHTML
	}
	obj["agent"] = cfg
	encoded, err := json.Marshal(obj)
	if err != nil {
		return indexHTML
	}
	out := make([]byte, 0, len(indexHTML)+len(encoded))
	out = append(out, indexHTML[:jsonStart]...)
	out = append(out, encoded...)
	out = append(out, indexHTML[jsonEnd:]...)
	return out
}

func serveAgentRoutes(relay *agentRelay, w http.ResponseWriter, r *http.Request) bool {
	if !strings.HasPrefix(r.URL.Path, "/__ambi/agent/") {
		return false
	}
	if relay == nil {
		http.NotFound(w, r)
		return true
	}
	switch r.URL.Path {
	case agentEventsPath:
		relay.handleEvents(w, r)
	case agentMessagePath:
		relay.handleMessage(w, r)
	default:
		http.NotFound(w, r)
	}
	return true
}

func formatAgentSocketReadyLine(socketPath string) string {
	return "AMBI_WEB_AGENT_SOCKET=" + strconv.Quote(socketPath) + "\n"
}
