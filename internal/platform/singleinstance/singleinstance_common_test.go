package singleinstance

import (
	"bufio"
	"errors"
	"net"
	"strings"
	"testing"
	"time"
)

func TestSanitizeKeyAndWindowsNames(t *testing.T) {
	if _, err := sanitizeKey("   "); err == nil {
		t.Fatal("expected error for blank app ID")
	}
	key, err := sanitizeKey("com.example.app")
	if err != nil {
		t.Fatal(err)
	}
	if len(key) != 32 {
		t.Fatalf("sanitizeKey len = %d, want 32 hex chars (128-bit)", len(key))
	}

	mutexName, pipeName := windowsScopeNames("S-1-5-21-100-200-300-1001", 2, key)
	if !strings.Contains(pipeName, "S-1-5-21-100-200-300-1001-s2-"+key) {
		t.Fatalf("pipeName missing SID/session/key: %q", pipeName)
	}
	if !strings.HasPrefix(mutexName, `Local\ambi-si-S-1-5-21-100-200-300-1001-s2-`) {
		t.Fatalf("mutexName mismatch: %q", mutexName)
	}

	longSID := "S-1-5-21-" + strings.Repeat("123456789-", 25)
	_, longPipe := windowsScopeNames(longSID, 7, key)
	if len(longPipe) > 240 {
		t.Fatalf("long pipe name exceeded 240 chars: %d", len(longPipe))
	}
}

func TestServeConnRejectsMalformedAndOversizedPayloads(t *testing.T) {
	t.Run("malformed_json_does_not_ack_ok", func(t *testing.T) {
		server, client := net.Pipe()
		defer client.Close()
		called := false
		go serveConn(server, func(ForwardPayload) { called = true })

		_ = client.SetDeadline(time.Now().Add(2 * time.Second))
		if _, err := client.Write([]byte("{not-json\n")); err != nil {
			t.Fatal(err)
		}
		reply, err := bufio.NewReader(client).ReadString('\n')
		if err == nil && strings.TrimSpace(reply) == "ok" {
			t.Fatalf("malformed payload unexpectedly received ok ack: %q", reply)
		}
		if called {
			t.Fatal("malformed payload invoked onForward")
		}
	})

	t.Run("oversized_payload_rejected", func(t *testing.T) {
		// Exact limit JSON payload succeeds; limit+1 is rejected.
		tooBig := ForwardPayload{URL: strings.Repeat("a", maxForwardPayloadBytes)}
		if _, err := encodeForwardPayload(tooBig); !errors.Is(err, errPayloadTooLarge) {
			t.Fatalf("encodeForwardPayload oversized = %v, want errPayloadTooLarge", err)
		}

		server, client := net.Pipe()
		defer client.Close()
		called := false
		go serveConn(server, func(ForwardPayload) { called = true })

		_ = client.SetDeadline(time.Now().Add(2 * time.Second))
		// Write maxForwardPayloadBytes+1 bytes without closing before reading ack.
		chunk := strings.Repeat("x", 4096)
		go func() {
			for written := 0; written <= maxForwardPayloadBytes; written += len(chunk) {
				if _, err := client.Write([]byte(chunk)); err != nil {
					return
				}
			}
			_, _ = client.Write([]byte("\n"))
		}()
		reply, err := bufio.NewReader(client).ReadString('\n')
		if err == nil && strings.TrimSpace(reply) == "ok" {
			t.Fatalf("oversized payload unexpectedly received ok ack: %q", reply)
		}
		if called {
			t.Fatal("oversized payload invoked onForward")
		}
	})

	t.Run("forwardConn_fails_on_err_ack", func(t *testing.T) {
		server, client := net.Pipe()
		go func() {
			defer server.Close()
			_, _ = bufio.NewReader(server).ReadBytes('\n')
			_, _ = server.Write([]byte("err\n"))
		}()
		if err := forwardConn(client, ForwardPayload{URL: "app://open"}); !errors.Is(err, errInvalidAck) {
			t.Fatalf("forwardConn err = %v, want errInvalidAck", err)
		}
	})
}
