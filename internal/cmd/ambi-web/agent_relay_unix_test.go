//go:build unix && !js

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
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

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
	rawSock := strings.TrimPrefix(strings.TrimSpace(sockLine), "AMBI_WEB_AGENT_SOCKET=")
	var reportedSock string
	if err := json.Unmarshal([]byte(rawSock), &reportedSock); err != nil {
		t.Fatalf("unmarshal AMBI_WEB_AGENT_SOCKET=%q: %v", rawSock, err)
	}
	if !filepath.IsAbs(reportedSock) || reportedSock != filepath.Clean(sockPath) {
		t.Fatalf("reported socket = %q, want clean absolute %q", reportedSock, filepath.Clean(sockPath))
	}

	info, err := os.Stat(sockPath)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("socket perm = %o, want 0600", info.Mode().Perm())
	}

	indexResp, err := http.Get(baseURL)
	if err != nil {
		t.Fatal(err)
	}
	indexBytes, _ := io.ReadAll(indexResp.Body)
	_ = indexResp.Body.Close()
	token := extractTokenFromHTML(t, indexBytes)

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

	// Send a large 12 MiB JSON line containing <, >, &, and quotes to verify 1.0x unescaped two-data-line SSE framing.
	pattern := `<tag attr="v">&`
	bigText := strings.Repeat(pattern, (12<<20)/len(pattern))
	reqLine := fmt.Sprintf(`{"id":1,"method":"observe","params":{"echo":%s}}`, mustMarshalString(t, bigText))
	if _, err := io.WriteString(unixConn, reqLine+"\n"); err != nil {
		t.Fatal(err)
	}
	lineEv, lineData := readNextSSEEvent(t, sseRD)
	if lineEv != "agent_line" {
		t.Fatalf("event = %q, want agent_line", lineEv)
	}
	sessionStr, rawJSON, ok := strings.Cut(lineData, "\n")
	if !ok || sessionStr != fmt.Sprintf("%d", openMsg.Session) || rawJSON != reqLine {
		t.Fatalf("two-data-line SSE mismatch: ok=%t session=%q len=%d wantLen=%d", ok, sessionStr, len(rawJSON), len(reqLine))
	}
	if !strings.Contains(rawJSON, `<tag attr=\"v\">&`) {
		t.Fatalf("two-data-line SSE escaped raw HTML characters unexpectedly")
	}

	// Reply with a pretty-printed multi-line payload via POST carrying X-Ambi-Agent-Session.
	replyBody := fmt.Sprintf("{\n  \"op\": \"line\",\n  \"session\": %d,\n  \"payload\": {\n    \"id\": 1,\n    \"result\": %s\n  }\n}", openMsg.Session, mustMarshalString(t, strings.Repeat("Z", 600*1024)))
	postReq, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+strings.TrimPrefix(agentMessagePath, "/"), strings.NewReader(replyBody))
	if err != nil {
		t.Fatal(err)
	}
	origin := strings.TrimSuffix(baseURL, "/")
	postReq.Header.Set("Content-Type", "application/json")
	postReq.Header.Set(agentTokenHeader, token)
	postReq.Header.Set(agentSessionHeader, fmt.Sprintf("%d", openMsg.Session))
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
	if !strings.Contains(string(gotReply), strings.Repeat("Z", 600*1024)) {
		t.Fatalf("Unix client reply missing 600 KiB payload (len=%d)", len(gotReply))
	}

	// Canceling SSE immediately closes the attached Unix client.
	sseCancel()
	_ = unixConn.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := unixConn.Read(make([]byte, 16)); !errors.Is(err, io.EOF) {
		t.Fatalf("expected EOF on Unix client after SSE close, got %v", err)
	}

	cancel()
	if err := <-errCh; err != nil {
		t.Fatalf("serveBundleWithOptions returned %v", err)
	}
}

func TestAgentRelayUnixSocketHardening(t *testing.T) {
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
}

func mustMarshalString(t *testing.T, s string) string {
	t.Helper()
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(s); err != nil {
		t.Fatal(err)
	}
	return strings.TrimSuffix(buf.String(), "\n")
}
