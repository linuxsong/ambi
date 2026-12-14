package ui

import (
	"io"
	"net"
	"strings"
	"testing"
	"time"
)

func TestAgentBackpressureBudget(t *testing.T) {
	var b agentBudget
	for range maxAgentInFlight {
		if !b.accept() {
			t.Fatal("rejected an in-flight request within the limit")
		}
	}
	if b.accept() {
		t.Fatal("accepted in-flight limit + 1")
	}
	for range maxAgentResponses {
		if !b.enqueue(1) {
			t.Fatal("rejected a response within the count limit")
		}
	}
	if b.enqueue(1) {
		t.Fatal("accepted response count limit + 1")
	}
	for range maxAgentResponses {
		b.written(1)
	}
	if !b.accept() || !b.enqueue(maxAgentResponseBytes-1) || !b.enqueue(1) {
		t.Fatal("failed to reuse capacity at the exact byte limit")
	}
	if b.enqueue(1) {
		t.Fatal("accepted response byte limit + 1")
	}
	b.written(maxAgentResponseBytes - 1)
	b.written(1)
	if b.enqueue(maxAgentResponseBytes+1) || !b.enqueue(maxAgentResponseBytes) {
		t.Fatal("single-response byte boundary or reuse failed")
	}
}

// Leave UI work queued to exercise admission, then run it against a peer
// that reads only the first byte. The writer must still own its reservation.
func TestAgentBackpressureSlowPeer(t *testing.T) {
	for _, drain := range []bool{false, true} {
		name, limit := "in-flight", maxAgentInFlight
		if drain {
			name, limit = "writing", maxAgentResponses
		}
		t.Run(name, func(t *testing.T) {
			a := &App{}
			peer, server := net.Pipe()
			defer peer.Close()
			defer server.Close()
			must(t, peer.SetDeadline(time.Now().Add(5*time.Second)))
			a.serveAgentConn(server)
			const line = "{\"id\":1,\"method\":\"windows\"}\n"
			send := func(n int) {
				t.Helper()
				_, err := io.WriteString(peer, strings.Repeat(line, n))
				must(t, err)
			}
			take := func(n int) []func() {
				t.Helper()
				waitUntil(t, 3*time.Second, func() bool {
					a.mu.Lock()
					defer a.mu.Unlock()
					return len(a.queue) == n
				})
				a.mu.Lock()
				work := a.queue
				a.queue = nil
				a.mu.Unlock()
				return work
			}
			send(limit)
			work := take(limit)
			if drain {
				work[0]()
				_, err := peer.Read(make([]byte, 1))
				must(t, err)
				for _, fn := range work[1:] {
					fn()
				}
			}
			a.mu.Lock()
			active := len(a.agentSessions)
			a.mu.Unlock()
			if active != 1 {
				t.Fatal("session closed at exact capacity")
			}
			send(1)
			if drain {
				take(1)[0]()
			}
			waitUntil(t, 3*time.Second, func() bool {
				a.mu.Lock()
				defer a.mu.Unlock()
				return len(a.agentSessions) == 0
			})
			if _, err := peer.Read(make([]byte, 1)); err != io.EOF {
				t.Fatalf("peer not disconnected at capacity + 1: %v", err)
			}
		})
	}
}
