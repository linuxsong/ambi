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
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func testAgentBundle(mode BundleMode) BundleFiles {
	return AssembleBundleWithMode("Agent Test", mode, []byte("// wasm_exec"), []byte{0, 0x61, 0x73, 0x6d})
}

func TestAgentRelayAuthAndProdRejection(t *testing.T) {
	// Prod mode never injects agent metadata and returns 404 for /__ambi/agent/*.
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

	// Dev handler injects agent config into index.html and blocks unknown agent subpaths.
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
		// Nil relay returns 404 for /__ambi/agent/* in dev mode too.
		noRelayHandler := newHandlerWithRelay(devFiles, ModeDev, nil)
		req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8080"+agentEventsPath, nil)
		rec := httptest.NewRecorder()
		noRelayHandler.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("dev without relay status = %d, want 404", rec.Code)
		}
	}

	// Table-driven SSE auth checks.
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

	// Table-driven POST message auth checks.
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

	// Host and Origin edge helpers.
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

	// POST validation edge errors (400 / 413).
	postBody := func(body string) int {
		req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8080"+agentMessagePath, strings.NewReader(body))
		req.Host = "127.0.0.1:8080"
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set(agentTokenHeader, relay.token)
		req.Header.Set("Origin", "http://127.0.0.1:8080")
		rec := httptest.NewRecorder()
		devHandler.ServeHTTP(rec, req)
		return rec.Code
	}
	if code := postBody("{"); code != http.StatusBadRequest {
		t.Fatalf("bad json status = %d, want 400", code)
	}
	if code := postBody(`{"op":"line","session":1,"payload":{"a":1}} {}`); code != http.StatusBadRequest {
		t.Fatalf("trailing json status = %d, want 400", code)
	}
	if code := postBody(`{"op":"line","session":0,"payload":{"a":1}}`); code != http.StatusBadRequest {
		t.Fatalf("zero session status = %d, want 400", code)
	}
	if code := postBody(`{"op":"bogus","session":1}`); code != http.StatusBadRequest {
		t.Fatalf("bogus op status = %d, want 400", code)
	}
	if code := postBody(`{"op":"line","session":1}`); code != http.StatusBadRequest {
		t.Fatalf("empty payload status = %d, want 400", code)
	}
	if code := postBody(`{"op":"line","session":1,"payload":notjson}`); code != http.StatusBadRequest {
		t.Fatalf("invalid raw payload status = %d, want 400", code)
	}
	if code := postBody(`{"op":"close","session":1}`); code != http.StatusNoContent {
		t.Fatalf("close missing session status = %d, want 204", code)
	}
	// Invalid POST targeting an active session closes that session fail-closed.
	c1, c2 := net.Pipe()
	defer func() { _ = c2.Close() }()
	peer := relay.attachBrowser()
	client, _, ok := relay.acceptClient(c1)
	if !ok {
		t.Fatal("acceptClient failed")
	}
	if code := postBody(fmt.Sprintf(`{"op":"line","session":%d}`, client.id)); code != http.StatusBadRequest {
		t.Fatalf("empty payload status = %d, want 400", code)
	}
	// Confirm client was removed from relay and received close sentinel.
	select {
	case sentinel := <-client.sendCh:
		if sentinel != nil {
			t.Fatalf("expected nil close sentinel, got %q", sentinel)
		}
	default:
		t.Fatal("expected close sentinel after 400 on active session")
	}
	client.close()
	// Unknown op on active session also closes it fail-closed.
	c3, c4 := net.Pipe()
	defer func() { _ = c4.Close() }()
	client2, _, ok := relay.acceptClient(c3)
	if !ok {
		t.Fatal("acceptClient 2 failed")
	}
	if code := postBody(fmt.Sprintf(`{"op":"bogus","session":%d}`, client2.id)); code != http.StatusBadRequest {
		t.Fatalf("bogus op status = %d, want 400", code)
	}
	select {
	case sentinel := <-client2.sendCh:
		if sentinel != nil {
			t.Fatalf("expected nil close sentinel, got %q", sentinel)
		}
	default:
		t.Fatal("expected close sentinel after bogus op on active session")
	}
	client2.close()
	relay.detachBrowser(peer)
}

func TestAgentRelayEndToEndSSEPostAndUnixSocket(t *testing.T) {
	tmp := t.TempDir()
	// macOS limits Unix domain socket paths to 104 bytes, shorter than t.TempDir() paths.
	sockDir, err := os.MkdirTemp("/tmp", "amb-ag-*") //nolint:usetesting // t.TempDir() exceeds macOS 104-byte sun_path limit.
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(sockDir) })
	sockPath := filepath.Join(sockDir, "a.sock")
	files := testAgentBundle(ModeDev)

	// CLI flag validation rejects invalid combinations.
	var out, errBuf bytes.Buffer
	if code := runCLI([]string{"serve", "-mode=prod", "-agent", "-dir", tmp}, &out, &errBuf); code != 2 {
		t.Fatalf("prod -agent exit = %d, want 2", code)
	}
	if code := runCLI([]string{"serve", "-agent-socket", sockPath, "-dir", tmp}, &out, &errBuf); code != 2 {
		t.Fatalf("-agent-socket without -agent exit = %d, want 2", code)
	}
	if err := WriteBundle(tmp, files); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	pr, pw := io.Pipe()
	errCh := make(chan error, 1)
	go func() {
		err := serveBundleWithOptions(ctx, "127.0.0.1:0", files, ModeDev, ServeOptions{
			AgentEnabled: true,
			AgentSocket:  sockPath,
		}, pw)
		_ = pw.Close()
		errCh <- err
	}()

	rd := bufio.NewReader(pr)
	urlLine, err := rd.ReadString('\n')
	if err != nil {
		t.Fatalf("read AMBI_WEB_URL failed: %v (serve err: %v)", err, <-errCh)
	}
	baseURL := strings.TrimPrefix(strings.TrimSpace(urlLine), "AMBI_WEB_URL=")
	sockLine, err := rd.ReadString('\n')
	if err != nil || !strings.HasPrefix(sockLine, "AMBI_WEB_AGENT_SOCKET=") {
		t.Fatalf("unexpected socket line: %q err=%v", sockLine, err)
	}

	// Verify socket permissions are private (0600).
	info, err := os.Stat(sockPath)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("socket perm = %o, want 0600", info.Mode().Perm())
	}

	// Extract token from served index.html.
	indexResp, err := http.Get(baseURL)
	if err != nil {
		t.Fatal(err)
	}
	indexBytes, _ := io.ReadAll(indexResp.Body)
	_ = indexResp.Body.Close()
	token := extractTokenFromHTML(t, indexBytes)

	// Open SSE stream as the simulated browser.
	sseCtx, sseCancel := context.WithCancel(ctx)
	sseReq, err := http.NewRequestWithContext(sseCtx, http.MethodGet, baseURL+strings.TrimPrefix(agentEventsPath, "/")+"?token="+token, nil)
	if err != nil {
		t.Fatal(err)
	}
	sseReq.Header.Set("Sec-Fetch-Site", "same-origin")
	sseResp, err := http.DefaultClient.Do(sseReq)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = sseResp.Body.Close() }()
	if sseResp.StatusCode != http.StatusOK || !strings.HasPrefix(sseResp.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("SSE status=%d ctype=%q", sseResp.StatusCode, sseResp.Header.Get("Content-Type"))
	}
	sseRD := bufio.NewReader(sseResp.Body)
	if ready, err := sseRD.ReadString('\n'); err != nil || !strings.HasPrefix(ready, ": ready") {
		t.Fatalf("unexpected SSE ready line: %q err=%v", ready, err)
	}

	// Connect Unix client (simulating cmd/ambi-agent -socket).
	unixConn, err := net.Dial("unix", sockPath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = unixConn.Close() }()

	openEv, openData := readNextSSEEvent(t, sseRD)
	if openEv != "agent_open" {
		t.Fatalf("event = %q, want agent_open", openEv)
	}
	var openMsg struct {
		Session uint64 `json:"session"`
	}
	if err := json.Unmarshal([]byte(openData), &openMsg); err != nil || openMsg.Session == 0 {
		t.Fatalf("bad agent_open data: %q err=%v", openData, err)
	}

	// Send a large (>512 KiB) JSON line from Unix client to browser SSE.
	bigText := strings.Repeat("Z", 600*1024)
	reqLine := fmt.Sprintf(`{"id":"big","method":"observe","params":{"echo":%q}}`, bigText)
	if _, err := io.WriteString(unixConn, reqLine+"\n"); err != nil {
		t.Fatal(err)
	}
	lineEv, lineData := readNextSSEEvent(t, sseRD)
	if lineEv != "agent_line" {
		t.Fatalf("event = %q, want agent_line", lineEv)
	}
	var forwarded struct {
		Session uint64 `json:"session"`
		Line    string `json:"line"`
	}
	if err := json.Unmarshal([]byte(lineData), &forwarded); err != nil || forwarded.Session != openMsg.Session || forwarded.Line != reqLine {
		t.Fatalf("unexpected forwarded line: session=%d len=%d err=%v", forwarded.Session, len(forwarded.Line), err)
	}

	// Reply with a pretty-printed multi-line large JSON payload via POST (exercises json.Compact).
	replyBody := fmt.Sprintf("{\n  \"op\": \"line\",\n  \"session\": %d,\n  \"payload\": {\n    \"id\": \"big\",\n    \"result\": %q\n  }\n}", openMsg.Session, bigText)
	postReq, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+strings.TrimPrefix(agentMessagePath, "/"), strings.NewReader(replyBody))
	if err != nil {
		t.Fatal(err)
	}
	origin := strings.TrimSuffix(baseURL, "/")
	postReq.Header.Set("Content-Type", "application/json")
	postReq.Header.Set(agentTokenHeader, token)
	postReq.Header.Set("Origin", origin)
	postReq.Header.Set("Sec-Fetch-Site", "same-origin")
	postResp, err := http.DefaultClient.Do(postReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = postResp.Body.Close()
	if postResp.StatusCode != http.StatusNoContent {
		t.Fatalf("POST reply status = %d, want 204", postResp.StatusCode)
	}

	unixRD := bufio.NewReader(unixConn)
	gotReply, err := readBoundedLine(unixRD, maxAgentRelayOutboundBytes)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(gotReply), bigText) {
		t.Fatalf("Unix client reply missing 600 KiB payload (len=%d)", len(gotReply))
	}

	// Canceling SSE immediately closes the attached Unix client.
	sseCancel()
	_ = unixConn.SetReadDeadline(time.Now().Add(2 * time.Second))
	buf := make([]byte, 16)
	if _, err := unixConn.Read(buf); !errors.Is(err, io.EOF) {
		t.Fatalf("expected EOF on Unix client after SSE close, got %v", err)
	}

	cancel()
	if err := <-errCh; err != nil {
		t.Fatalf("serveBundleWithOptions returned %v", err)
	}
}

func TestReadBoundedLineAndHelperLimits(t *testing.T) {
	// Exact limit passes; limit+1 fails.
	exact := strings.Repeat("a", 64) + "\r\n"
	got, err := readBoundedLine(bufio.NewReaderSize(strings.NewReader(exact), 16), 64)
	if err != nil || len(got) != 64 {
		t.Fatalf("exact readBoundedLine = (len=%d, %v)", len(got), err)
	}
	over := strings.Repeat("b", 65) + "\n"
	if _, err := readBoundedLine(bufio.NewReaderSize(strings.NewReader(over), 16), 64); !errors.Is(err, errRelayLineTooLarge) {
		t.Fatalf("over readBoundedLine = %v, want errRelayLineTooLarge", err)
	}
	// Missing trailing newline at EOF still returns final line, then io.EOF.
	br := bufio.NewReader(strings.NewReader("tail"))
	last, err := readBoundedLine(br, 64)
	if err != nil || string(last) != "tail" {
		t.Fatalf("tail readBoundedLine = (%q, %v)", string(last), err)
	}
	if _, err := readBoundedLine(br, 64); !errors.Is(err, io.EOF) {
		t.Fatalf("second readBoundedLine = %v, want EOF", err)
	}
	// Reject oversized raw outbound payload.
	tooBig := bytes.Repeat([]byte("x"), maxAgentRelayOutboundBytes+1)
	if _, err := normalizeOutboundJSON(tooBig); !errors.Is(err, errRelayLineTooLarge) {
		t.Fatalf("normalizeOutboundJSON(tooBig) = %v", err)
	}
	// Backpressure: ssePeer and relayClient fail closed on count and byte caps, and always close conn.
	peer := newSSEPeer()
	for range maxAgentSSEQueueLen {
		if !peer.enqueue("agent_line", "{}") {
			t.Fatal("ssePeer rejected within capacity")
		}
	}
	if peer.enqueue("agent_line", "{}") {
		t.Fatal("ssePeer accepted beyond capacity")
	}
	peer.close() // idempotent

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
		if !rc.enqueue([]byte("{}\n")) {
			t.Fatal("relayClient rejected within capacity")
		}
	}
	if rc.enqueue([]byte("{}\n")) {
		t.Fatal("relayClient accepted beyond capacity")
	}
	// enqueue overflow must close c1 immediately so blocked readers unblock with EOF/ErrClosedPipe.
	_ = c2.SetReadDeadline(time.Now().Add(time.Second))
	if _, rErr := c2.Read(make([]byte, 8)); rErr == nil {
		t.Fatal("expected peer connection closed after relayClient overflow")
	}
	rc.close() // idempotent

	// relayClient byte budget overflow also closes conn.
	cb1, cb2 := net.Pipe()
	defer func() { _ = cb2.Close() }()
	rcb := newRelayClient(2, cb1)
	chunk33b := bytes.Repeat([]byte("c"), 33<<20)
	if !rcb.enqueue(chunk33b) {
		t.Fatal("relayClient rejected first 33 MiB")
	}
	if rcb.enqueue(chunk33b) {
		t.Fatal("relayClient accepted 66 MiB beyond byte budget")
	}
	_ = cb2.SetReadDeadline(time.Now().Add(time.Second))
	if _, rErr := cb2.Read(make([]byte, 8)); rErr == nil {
		t.Fatal("expected peer connection closed after relayClient byte overflow")
	}
	rcb.close()
}

func TestAgentRelayFIFOCloseAndReplacedAndUnixHardening(t *testing.T) {
	// 1. POST line immediately followed by POST close flushes tail line before closing Unix peer.
	relay, err := newAgentRelay()
	if err != nil {
		t.Fatal(err)
	}
	defer relay.Close()

	peer1 := relay.attachBrowser()
	c1, c2 := net.Pipe()
	defer func() { _ = c2.Close() }()
	client, _, ok := relay.acceptClient(c1)
	if !ok {
		t.Fatal("acceptClient failed")
	}
	relay.startClientPumps(client, peer1)
	relay.deliverToClient(client.id, []byte(`{"id":9,"result":"tail"}`+"\n"))
	relay.closeClient(client.id)

	_ = c2.SetReadDeadline(time.Now().Add(2 * time.Second))
	got, err := io.ReadAll(c2)
	if err != nil || string(got) != `{"id":9,"result":"tail"}`+"\n" {
		t.Fatalf("FIFO close dropped tail: got=%q err=%v", string(got), err)
	}

	// 2. Attaching a second browser replaces the first with agent_replaced.
	peer2 := relay.attachBrowser()
	select {
	case <-peer1.replaced:
	default:
		t.Fatal("expected peer1.replaced closed when peer2 attached")
	}
	relay.detachBrowser(peer2)

	// 3. listenAgentSocket refuses non-socket files and removes owned stale sockets safely.
	sockDir, err := os.MkdirTemp("/tmp", "amb-ag-*") //nolint:usetesting // t.TempDir() exceeds macOS 104-byte sun_path limit.
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(sockDir) })
	regularFile := filepath.Join(sockDir, "regular")
	if err := os.WriteFile(regularFile, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := listenAgentSocket(regularFile); err == nil {
		t.Fatal("listenAgentSocket must refuse regular file")
	}
	// Create socket via private temp dir path (/tmp is sticky shared dir), then close and verify cleanup.
	sockPath := filepath.Join(sockDir, "s.sock")
	_, cleanup, err := listenAgentSocket(sockPath)
	if err != nil {
		t.Fatal(err)
	}
	if info, statErr := os.Stat(sockPath); statErr != nil || info.Mode().Perm() != 0o600 {
		cleanup()
		t.Fatalf("socket stat=%v err=%v", info, statErr)
	}
	cleanup()
	if _, statErr := os.Lstat(sockPath); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("expected socket removed on cleanup, err=%v", statErr)
	}
	// Shared sticky directory (/tmp) exercises validateSharedAgentSocketDir + listenAgentViaPrivateTempDir.
	sharedSock := fmt.Sprintf("/tmp/amb-sh-%d.sock", os.Getpid())
	sln, scleanup, err := listenAgentSocket(sharedSock)
	if err != nil {
		t.Fatalf("listenAgentSocket(shared) failed: %v", err)
	}
	if info, statErr := os.Stat(sharedSock); statErr != nil || info.Mode().Perm() != 0o600 || sln.Addr().String() != sharedSock {
		scleanup()
		t.Fatalf("shared socket stat=%v addr=%v err=%v", info, sln.Addr(), statErr)
	}
	scleanup()
	if _, statErr := os.Lstat(sharedSock); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("expected shared socket removed on cleanup, err=%v", statErr)
	}
	// enqueueClose on a full sendCh falls back to immediate closeConn.
	fc1, fc2 := net.Pipe()
	defer func() { _ = fc2.Close() }()
	frc := newRelayClient(99, fc1)
	for range maxAgentClientQueueLen {
		if !frc.enqueue([]byte("{}\n")) {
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
	for {
		line, err := rd.ReadString('\n')
		if err != nil {
			t.Fatalf("read SSE failed: %v", err)
		}
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			if event != "" {
				return event, data
			}
			continue
		}
		if strings.HasPrefix(line, ":") {
			continue
		}
		if v, ok := strings.CutPrefix(line, "event: "); ok {
			event = v
		} else if v, ok := strings.CutPrefix(line, "data: "); ok {
			data = v
		}
	}
}
