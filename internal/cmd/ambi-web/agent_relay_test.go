//go:build !js

package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func testAgentBundle(mode BundleMode) BundleFiles {
	return AssembleBundleWithMode("Agent Test", mode, []byte("// wasm_exec"), []byte{0, 0x61, 0x73, 0x6d})
}

func TestAgentRelayAuthAndProdRejection(t *testing.T) {
	prodFiles := testAgentBundle(ModeProd)
	prodHTML := string(renderIndexHTMLWithAgent("Prod", ModeProd, prodFiles.AssetNames, &bundleAgentConfig{
		Events:  agentEventsPath,
		Message: agentMessagePath,
		Token:   strings.Repeat("a", 64),
	}))
	if strings.Contains(prodHTML, `"agent"`) || strings.Contains(prodHTML, "/__ambi/agent/") {
		t.Fatalf("ModeProd HTML leaked agent config: %s", prodHTML)
	}

	relay, err := newAgentRelay()
	if err != nil {
		t.Fatal(err)
	}
	defer relay.Close()
	if len(relay.token) != 64 {
		t.Fatalf("token len = %d, want 64 hex chars", len(relay.token))
	}

	prodHandler := newHandlerWithRelay(prodFiles, ModeProd, relay)
	for _, path := range []string{agentEventsPath, agentMessagePath, "/__ambi/agent/ws"} {
		req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8080"+path, nil)
		rec := httptest.NewRecorder()
		prodHandler.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("prod %s status = %d, want 404", path, rec.Code)
		}
	}

	devFiles := testAgentBundle(ModeDev)
	devHandler := newHandlerWithRelay(devFiles, ModeDev, relay)
	{
		req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8080/", nil)
		rec := httptest.NewRecorder()
		devHandler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), relay.token) {
			t.Fatalf("dev index missing injected token: code=%d body=%s", rec.Code, rec.Body.String())
		}
		if rec.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("dev index cache-control = %q, want no-store", rec.Header().Get("Cache-Control"))
		}
	}
	{
		req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8080/__ambi/agent/unknown", nil)
		rec := httptest.NewRecorder()
		devHandler.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("unknown agent subpath status = %d, want 404", rec.Code)
		}
	}
	{
		noRelayHandler := newHandlerWithRelay(devFiles, ModeDev, nil)
		req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8080"+agentEventsPath, nil)
		rec := httptest.NewRecorder()
		noRelayHandler.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("dev without relay status = %d, want 404", rec.Code)
		}
	}

	sseCases := []struct {
		name   string
		method string
		host   string
		token  string
		origin string
		sfs    string
		want   int
	}{
		{"wrong_method", http.MethodPost, "127.0.0.1:8080", relay.token, "", "", http.StatusMethodNotAllowed},
		{"non_loopback_host", http.MethodGet, "example.com:8080", relay.token, "", "", http.StatusForbidden},
		{"bad_token", http.MethodGet, "127.0.0.1:8080", strings.Repeat("b", 64), "", "", http.StatusForbidden},
		{"cross_origin", http.MethodGet, "127.0.0.1:8080", relay.token, "http://evil.example", "", http.StatusForbidden},
		{"cross_site_fetch", http.MethodGet, "127.0.0.1:8080", relay.token, "", "cross-site", http.StatusForbidden},
		{"same_origin_ok", http.MethodGet, "localhost:8080", relay.token, "http://localhost:8080", "same-origin", 0},
		{"ipv6_loopback_ok", http.MethodGet, "[::1]:8080", relay.token, "", "none", 0},
	}
	for _, tc := range sseCases {
		req := httptest.NewRequest(tc.method, "http://"+tc.host+agentEventsPath+"?token="+tc.token, nil)
		req.Host = tc.host
		if tc.origin != "" {
			req.Header.Set("Origin", tc.origin)
		}
		if tc.sfs != "" {
			req.Header.Set("Sec-Fetch-Site", tc.sfs)
		}
		if got := validateSSEAuth(req, relay.token); got != tc.want {
			t.Errorf("validateSSEAuth(%s) = %d, want %d", tc.name, got, tc.want)
		}
	}

	msgCases := []struct {
		name   string
		method string
		host   string
		ctype  string
		token  string
		origin string
		sfs    string
		want   int
	}{
		{"wrong_method", http.MethodGet, "127.0.0.1:8080", "application/json", relay.token, "http://127.0.0.1:8080", "", http.StatusMethodNotAllowed},
		{"non_loopback_host", http.MethodPost, "evil.test", "application/json", relay.token, "http://evil.test", "", http.StatusForbidden},
		{"bad_ctype", http.MethodPost, "127.0.0.1:8080", "text/plain", relay.token, "http://127.0.0.1:8080", "", http.StatusUnsupportedMediaType},
		{"bad_token", http.MethodPost, "127.0.0.1:8080", "application/json", "short", "http://127.0.0.1:8080", "", http.StatusForbidden},
		{"missing_origin", http.MethodPost, "127.0.0.1:8080", "application/json", relay.token, "", "", http.StatusForbidden},
		{"cross_origin", http.MethodPost, "127.0.0.1:8080", "application/json", relay.token, "https://evil.test", "", http.StatusForbidden},
		{"cross_site_fetch", http.MethodPost, "127.0.0.1:8080", "application/json", relay.token, "http://127.0.0.1:8080", "cross-site", http.StatusForbidden},
		{"valid", http.MethodPost, "127.0.0.1:8080", "application/json; charset=utf-8", relay.token, "http://127.0.0.1:8080", "same-origin", 0},
	}
	for _, tc := range msgCases {
		req := httptest.NewRequest(tc.method, "http://"+tc.host+agentMessagePath, nil)
		req.Host = tc.host
		if tc.ctype != "" {
			req.Header.Set("Content-Type", tc.ctype)
		}
		if tc.token != "" {
			req.Header.Set(agentTokenHeader, tc.token)
		}
		if tc.origin != "" {
			req.Header.Set("Origin", tc.origin)
		}
		if tc.sfs != "" {
			req.Header.Set("Sec-Fetch-Site", tc.sfs)
		}
		if got := validateMessageAuth(req, relay.token); got != tc.want {
			t.Errorf("validateMessageAuth(%s) = %d, want %d", tc.name, got, tc.want)
		}
	}

	if isLoopbackHost("") || isLoopbackHost("10.0.0.1:80") {
		t.Fatal("expected non-loopback hosts to be rejected")
	}
	if !isLoopbackHost("[::1]") {
		t.Fatal("expected bracketed [::1] loopback to be accepted")
	}
	if isSameOriginHeader("ftp://127.0.0.1:8080", "127.0.0.1:8080", false) ||
		isSameOriginHeader("https://127.0.0.1:8080", "127.0.0.1:8080", false) ||
		isSameOriginHeader("http://127.0.0.1:8080", "127.0.0.1:8080", true) ||
		isSameOriginHeader("http://127.0.0.1:8080/path", "127.0.0.1:8080", false) {
		t.Fatal("expected invalid or mismatched-scheme origins to be rejected")
	}
	if !isSameOriginHeader("https://127.0.0.1:8080", "127.0.0.1:8080", true) {
		t.Fatal("expected matching https origin to be accepted")
	}

	postWithHeader := func(hdrSession, body string) int {
		req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8080"+agentMessagePath, strings.NewReader(body))
		req.Host = "127.0.0.1:8080"
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set(agentTokenHeader, relay.token)
		req.Header.Set("Origin", "http://127.0.0.1:8080")
		if hdrSession != "" {
			req.Header.Set(agentSessionHeader, hdrSession)
		}
		rec := httptest.NewRecorder()
		devHandler.ServeHTTP(rec, req)
		return rec.Code
	}
	if code := postWithHeader("bad", `{"op":"close","session":1}`); code != http.StatusBadRequest {
		t.Fatalf("bad session header status = %d, want 400", code)
	}
	if code := postWithHeader("", "{"); code != http.StatusBadRequest {
		t.Fatalf("bad json status = %d, want 400", code)
	}
	if code := postWithHeader("", `{"op":"line","session":1,"payload":{"a":1}} {}`); code != http.StatusBadRequest {
		t.Fatalf("trailing json status = %d, want 400", code)
	}
	if code := postWithHeader("", `{"op":"line","session":0,"payload":{"a":1}}`); code != http.StatusBadRequest {
		t.Fatalf("zero session status = %d, want 400", code)
	}
	if code := postWithHeader("", `{"op":"bogus","session":1}`); code != http.StatusBadRequest {
		t.Fatalf("bogus op status = %d, want 400", code)
	}
	if code := postWithHeader("", `{"op":"line","session":1}`); code != http.StatusBadRequest {
		t.Fatalf("empty payload status = %d, want 400", code)
	}
	if code := postWithHeader("", `{"op":"line","session":1,"payload":notjson}`); code != http.StatusBadRequest {
		t.Fatalf("invalid raw payload status = %d, want 400", code)
	}
	if code := postWithHeader("", `{"op":"close","session":1}`); code != http.StatusNoContent {
		t.Fatalf("close missing session status = %d, want 204", code)
	}

	// Verify rejectPost closes active clients on truncated JSON, 413 MaxBytesError, and header/body mismatch.
	peer := relay.attachBrowser()
	newActive := func() *relayClient {
		c1, c2 := net.Pipe()
		t.Cleanup(func() { _ = c2.Close() })
		rc, _, ok := relay.acceptClient(c1)
		if !ok {
			t.Fatal("acceptClient failed")
		}
		return rc
	}
	assertClosedSentinel := func(rc *relayClient, label string) {
		t.Helper()
		select {
		case s := <-rc.sendCh:
			if s != nil {
				t.Fatalf("%s: expected nil close sentinel, got %q", label, s)
			}
		default:
			t.Fatalf("%s: expected close sentinel", label)
		}
		rc.close()
		relay.detachClient(rc.id, rc, false)
	}

	// 1. Truncated JSON with X-Ambi-Agent-Session closes client.
	rcTrunc := newActive()
	if code := postWithHeader(fmt.Sprintf("%d", rcTrunc.id), `{"op":"line","session":`); code != http.StatusBadRequest {
		t.Fatalf("truncated json status = %d, want 400", code)
	}
	assertClosedSentinel(rcTrunc, "truncated")

	// 2. 413 MaxBytesError with X-Ambi-Agent-Session closes client.
	rcBig := newActive()
	overBody := fmt.Sprintf(`{"op":"line","session":%d,"payload":"%s"}`, rcBig.id, strings.Repeat("x", maxAgentPostBodyBytes))
	if code := postWithHeader(fmt.Sprintf("%d", rcBig.id), overBody); code != http.StatusRequestEntityTooLarge {
		t.Fatalf("413 status = %d, want 413", code)
	}
	assertClosedSentinel(rcBig, "413")

	// 3. Header/body session mismatch closes both sessions.
	rcA := newActive()
	rcB := newActive()
	if code := postWithHeader(fmt.Sprintf("%d", rcA.id), fmt.Sprintf(`{"op":"close","session":%d}`, rcB.id)); code != http.StatusBadRequest {
		t.Fatalf("mismatch status = %d, want 400", code)
	}
	assertClosedSentinel(rcA, "mismatch-hdr")
	assertClosedSentinel(rcB, "mismatch-body")

	// 4. Empty payload and unknown op close active client.
	rcEmpty := newActive()
	if code := postWithHeader("", fmt.Sprintf(`{"op":"line","session":%d}`, rcEmpty.id)); code != http.StatusBadRequest {
		t.Fatalf("empty payload status = %d, want 400", code)
	}
	assertClosedSentinel(rcEmpty, "empty-payload")

	relay.detachBrowser(peer)
}

func TestAgentRelaySlowCloseSlotCapAndConcurrentWaitGroup(t *testing.T) {
	relay, err := newAgentRelay()
	if err != nil {
		t.Fatal(err)
	}
	peer := relay.attachBrowser()

	// Fill all 4 client slots; keep client 1 blocked on a slow net.Pipe writer.
	clients := make([]*relayClient, 0, maxAgentRelayClients)
	peers := make([]net.Conn, 0, maxAgentRelayClients)
	for range maxAgentRelayClients {
		c1, c2 := net.Pipe()
		rc, _, ok := relay.acceptClient(c1)
		if !ok {
			t.Fatal("acceptClient failed")
		}
		relay.startClientPumps(rc, peer)
		clients = append(clients, rc)
		peers = append(peers, c2)
	}
	defer func() {
		for _, p := range peers {
			_ = p.Close()
		}
	}()

	// Queue a tail write on client 0 without reading from peers[0], then call closeClient(0).
	relay.deliverToClient(clients[0].id, []byte(`{"id":1}`+"\n"))
	relay.closeClient(clients[0].id)

	// Closing client must stay in r.clients so a 5th connection cannot bypass maxAgentRelayClients.
	extra1, extra2 := net.Pipe()
	defer func() { _ = extra2.Close() }()
	if _, _, ok := relay.acceptClient(extra1); ok {
		_ = extra1.Close()
		t.Fatal("closing client left r.clients prematurely and allowed slot cap bypass")
	}
	_ = extra1.Close()

	// Late deliverToClient while closing returns enqueueClosing and must NOT force-kill tail flush.
	if st := clients[0].enqueue([]byte(`{"id":2}` + "\n")); st != enqueueClosing {
		t.Fatalf("late enqueue status = %d, want enqueueClosing", st)
	}
	relay.deliverToClient(clients[0].id, []byte(`{"id":3}`+"\n"))

	// Calling relay.Close() unblocks the stuck writer immediately without deadlocking.
	done := make(chan struct{})
	go func() {
		relay.Close()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("relay.Close() deadlocked on closing client with blocked pipe write")
	}

	// Browser-initiated close must not emit agent_close back to the browser.
	select {
	case ev := <-peer.ch:
		if ev.name == "agent_close" && strings.Contains(ev.data, fmt.Sprintf("%d", clients[0].id)) {
			t.Fatalf("unexpected agent_close emitted for browser-closed session: %+v", ev)
		}
	default:
	}

	// Concurrent ServeSocket + Close() must not panic on sync.WaitGroup.
	for range 20 {
		r2, err := newAgentRelay()
		if err != nil {
			t.Fatal(err)
		}
		l1, l2 := newPipeListener()
		ctx, cancel := context.WithCancel(context.Background())
		go r2.ServeSocket(ctx, l1)
		time.Sleep(time.Millisecond)
		go r2.Close()
		cancel()
		_ = l2()
		r2.Close()
	}
}

func TestAgentRelayDoubleDataLineSixtyFourMiBAndReplacedPriority(t *testing.T) {
	// 1. Exactly 64 MiB valid outbound payload passes normalizeOutboundJSON -> relayClient -> net.Pipe.
	relay, err := newAgentRelay()
	if err != nil {
		t.Fatal(err)
	}
	defer relay.Close()
	peer := relay.attachBrowser()

	payloadLen := maxAgentRelayOutboundBytes - 2 // surrounding quotes make raw JSON exactly 64 MiB
	full64 := make([]byte, maxAgentRelayOutboundBytes)
	full64[0] = '"'
	full64[len(full64)-1] = '"'
	for i := 1; i <= payloadLen; i++ {
		full64[i] = 'a'
	}
	line64, err := normalizeOutboundJSON(full64)
	if err != nil || len(line64) != maxAgentRelayOutboundBytes+1 {
		t.Fatalf("normalizeOutboundJSON(64MiB) len=%d err=%v", len(line64), err)
	}
	c1, c2 := net.Pipe()
	defer func() { _ = c2.Close() }()
	rc, _, ok := relay.acceptClient(c1)
	if !ok {
		t.Fatal("acceptClient failed")
	}
	relay.startClientPumps(rc, peer)
	if st := rc.enqueue(line64); st != enqueueOK {
		t.Fatalf("64 MiB exact payload enqueue status = %d, want enqueueOK", st)
	}
	relay.closeClient(rc.id)
	_ = c2.SetReadDeadline(time.Now().Add(10 * time.Second))
	got64, err := io.ReadAll(c2)
	if err != nil || len(got64) != len(line64) {
		t.Fatalf("64 MiB delivery len=%d want=%d err=%v", len(got64), len(line64), err)
	}

	// 2. Invalid UTF-8 and bare '\r' disconnect only the offending session, keeping sibling session alive.
	s1a, s1b := net.Pipe()
	defer func() { _ = s1b.Close() }()
	s2a, s2b := net.Pipe()
	defer func() { _ = s2b.Close() }()
	badClient, _, ok := relay.acceptClient(s1a)
	if !ok {
		t.Fatal("acceptClient bad failed")
	}
	goodClient, _, ok := relay.acceptClient(s2a)
	if !ok {
		t.Fatal("acceptClient good failed")
	}
	relay.startClientPumps(badClient, peer)
	relay.startClientPumps(goodClient, peer)

	if utf8ValidNoNewlines([]byte("a\rb")) || utf8ValidNoNewlines([]byte{0xff, 0xfe}) {
		t.Fatal("utf8ValidNoNewlines accepted invalid line")
	}
	_, _ = s1b.Write([]byte("{\"x\":\"\xff\"}\n"))
	_ = s1b.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, rErr := s1b.Read(make([]byte, 8)); !errors.Is(rErr, io.EOF) {
		t.Fatalf("expected invalid UTF-8 session closed, got %v", rErr)
	}
	_, _ = io.WriteString(s2b, `{"ok":true}`+"\n")
	ev := <-peer.ch
	if ev.name == "agent_close" {
		ev = <-peer.ch
	}
	if ev.name != "agent_line" || ev.session != goodClient.id || ev.data != `{"ok":true}` {
		t.Fatalf("sibling session disrupted: %+v", ev)
	}
	_ = s2b.Close()

	// 3. agent_replaced takes priority over queued SSE events in handleEvents.
	r3, err := newAgentRelay()
	if err != nil {
		t.Fatal(err)
	}
	defer r3.Close()
	rec := newFlushRecorder()
	sseCtx, sseCancel := context.WithCancel(context.Background())
	defer sseCancel()
	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8080"+agentEventsPath+"?token="+r3.token, nil).WithContext(sseCtx)
	req.Host = "127.0.0.1:8080"
	handlerDone := make(chan struct{})
	go func() {
		defer close(handlerDone)
		r3.handleEvents(rec, req)
	}()
	// Wait until browser SSE attaches.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		r3.mu.Lock()
		has := r3.browser != nil
		r3.mu.Unlock()
		if has {
			break
		}
		time.Sleep(2 * time.Millisecond)
	}
	peerNew := r3.attachBrowser()
	<-handlerDone
	if !strings.Contains(rec.body.String(), "event: agent_replaced\ndata: {}\n\n") {
		t.Fatalf("missing agent_replaced event in SSE stream: %q", rec.body.String())
	}
	r3.detachBrowser(peerNew)
}

func TestReadBoundedLineAndHelperLimits(t *testing.T) {
	exact := strings.Repeat("a", 64) + "\r\n"
	got, err := readBoundedLine(bufio.NewReaderSize(strings.NewReader(exact), 16), 64)
	if err != nil || len(got) != 64 {
		t.Fatalf("exact readBoundedLine = (len=%d, %v)", len(got), err)
	}
	over := strings.Repeat("b", 65) + "\n"
	if _, err := readBoundedLine(bufio.NewReaderSize(strings.NewReader(over), 16), 64); !errors.Is(err, errRelayLineTooLarge) {
		t.Fatalf("over readBoundedLine = %v, want errRelayLineTooLarge", err)
	}
	br := bufio.NewReader(strings.NewReader("tail"))
	last, err := readBoundedLine(br, 64)
	if err != nil || string(last) != "tail" {
		t.Fatalf("tail readBoundedLine = (%q, %v)", string(last), err)
	}
	if _, err := readBoundedLine(br, 64); !errors.Is(err, io.EOF) {
		t.Fatalf("second readBoundedLine = %v, want EOF", err)
	}
	tooBig := bytes.Repeat([]byte("x"), maxAgentRelayOutboundBytes+1)
	if _, err := normalizeOutboundJSON(tooBig); !errors.Is(err, errRelayLineTooLarge) {
		t.Fatalf("normalizeOutboundJSON(tooBig) = %v", err)
	}

	peer := newSSEPeer()
	for range maxAgentSSEQueueLen {
		if !peer.enqueue("agent_line", "{}") {
			t.Fatal("ssePeer rejected within capacity")
		}
	}
	if peer.enqueue("agent_line", "{}") {
		t.Fatal("ssePeer accepted beyond capacity")
	}
	peer.close()

	peerBytes := newSSEPeer()
	chunk33 := strings.Repeat("s", 33<<20)
	if !peerBytes.enqueue("agent_line", chunk33) {
		t.Fatal("ssePeer rejected first 33 MiB")
	}
	if peerBytes.enqueue("agent_line", chunk33) {
		t.Fatal("ssePeer accepted 66 MiB beyond byte budget")
	}
	peerBytes.replace()
	peerBytes.close()

	c1, c2 := net.Pipe()
	defer func() { _ = c2.Close() }()
	rc := newRelayClient(1, c1)
	for range maxAgentClientQueueLen {
		if rc.enqueue([]byte("{}\n")) != enqueueOK {
			t.Fatal("relayClient rejected within capacity")
		}
	}
	if rc.enqueue([]byte("{}\n")) != enqueueOverflow {
		t.Fatal("relayClient accepted beyond capacity")
	}
	_ = c2.SetReadDeadline(time.Now().Add(time.Second))
	if _, rErr := c2.Read(make([]byte, 8)); rErr == nil {
		t.Fatal("expected peer closed after relayClient overflow")
	}
	rc.close()

	cb1, cb2 := net.Pipe()
	defer func() { _ = cb2.Close() }()
	rcb := newRelayClient(2, cb1)
	chunk33b := bytes.Repeat([]byte("c"), 33<<20)
	if rcb.enqueue(chunk33b) != enqueueOK {
		t.Fatal("relayClient rejected first 33 MiB")
	}
	if rcb.enqueue(chunk33b) != enqueueOverflow {
		t.Fatal("relayClient accepted 66 MiB beyond byte budget")
	}
	_ = cb2.SetReadDeadline(time.Now().Add(time.Second))
	if _, rErr := cb2.Read(make([]byte, 8)); rErr == nil {
		t.Fatal("expected peer closed after relayClient byte overflow")
	}
	rcb.close()

	fc1, fc2 := net.Pipe()
	defer func() { _ = fc2.Close() }()
	frc := newRelayClient(99, fc1)
	for range maxAgentClientQueueLen {
		if frc.enqueue([]byte("{}\n")) != enqueueOK {
			t.Fatal("enqueue within cap failed")
		}
	}
	if frc.enqueueClose() {
		t.Fatal("enqueueClose on full queue must return false")
	}
	_ = fc2.SetReadDeadline(time.Now().Add(time.Second))
	if _, rErr := fc2.Read(make([]byte, 8)); rErr == nil {
		t.Fatal("expected peer closed on full enqueueClose")
	}
	frc.close()
}

type pipeListener struct {
	ch     chan net.Conn
	closed chan struct{}
}

func newPipeListener() (*pipeListener, func() error) {
	l := &pipeListener{
		ch:     make(chan net.Conn),
		closed: make(chan struct{}),
	}
	return l, l.Close
}

func (l *pipeListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.ch:
		return c, nil
	case <-l.closed:
		return nil, net.ErrClosed
	}
}

func (l *pipeListener) Close() error {
	select {
	case <-l.closed:
	default:
		close(l.closed)
	}
	return nil
}

func (l *pipeListener) Addr() net.Addr { return &net.TCPAddr{} }

type flushRecorder struct {
	hdr  http.Header
	code int
	body bytes.Buffer
}

func newFlushRecorder() *flushRecorder {
	return &flushRecorder{hdr: make(http.Header)}
}

func (f *flushRecorder) Header() http.Header        { return f.hdr }
func (f *flushRecorder) WriteHeader(statusCode int) { f.code = statusCode }
func (f *flushRecorder) Write(p []byte) (int, error) {
	return f.body.Write(p)
}
func (f *flushRecorder) Flush() {}

func extractTokenFromHTML(t *testing.T, htmlBytes []byte) string {
	t.Helper()
	const marker = `<script type="application/json" id="ambi-bundle-assets">`
	_, rest, ok := bytes.Cut(htmlBytes, []byte(marker))
	if !ok {
		t.Fatalf("missing #ambi-bundle-assets in %s", string(htmlBytes))
	}
	jsonBytes, _, ok := bytes.Cut(rest, []byte("</script>"))
	if !ok {
		t.Fatal("unterminated #ambi-bundle-assets")
	}
	var obj struct {
		Agent struct {
			Token string `json:"token"`
		} `json:"agent"`
	}
	if err := json.Unmarshal(jsonBytes, &obj); err != nil {
		t.Fatal(err)
	}
	if len(obj.Agent.Token) != 64 {
		t.Fatalf("extracted token = %q", obj.Agent.Token)
	}
	return obj.Agent.Token
}

func readNextSSEEvent(t *testing.T, rd *bufio.Reader) (event, data string) {
	t.Helper()
	var dataLines []string
	for {
		line, err := rd.ReadString('\n')
		if err != nil {
			t.Fatalf("read SSE failed: %v", err)
		}
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			if event != "" {
				return event, strings.Join(dataLines, "\n")
			}
			continue
		}
		if strings.HasPrefix(line, ":") {
			continue
		}
		if v, ok := strings.CutPrefix(line, "event: "); ok {
			event = v
		} else if v, ok := strings.CutPrefix(line, "data: "); ok {
			dataLines = append(dataLines, v)
		}
	}
}
