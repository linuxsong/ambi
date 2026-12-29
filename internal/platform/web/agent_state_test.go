package web

import (
	"bytes"
	"errors"
	"io"
	"sync"
	"testing"
	"time"
)

func TestWebAgentStateSessionCapAndEcho(t *testing.T) {
	var mu sync.Mutex
	var sentLines []string
	var closedIDs []uint64
	ready := make(chan io.ReadWriteCloser, maxAgentSessions)

	st := &webAgentState{
		sendLine: func(connID uint64, line string) bool {
			mu.Lock()
			sentLines = append(sentLines, line)
			mu.Unlock()
			return true
		},
		sendClose: func(connID uint64) {
			mu.Lock()
			closedIDs = append(closedIDs, connID)
			mu.Unlock()
		},
	}
	st.setHandler(func(c io.ReadWriteCloser) {
		ready <- c
		buf := make([]byte, 1024)
		for {
			n, err := c.Read(buf)
			if n > 0 {
				if _, werr := c.Write(buf[:n]); werr != nil {
					return
				}
			}
			if err != nil {
				return
			}
		}
	})

	// Reject zero ID and duplicate ID while honoring maxAgentSessions.
	if st.openConn(0) {
		t.Fatal("openConn(0) must fail")
	}
	for id := uint64(1); id <= maxAgentSessions; id++ {
		if !st.openConn(id) {
			t.Fatalf("openConn(%d) failed", id)
		}
	}
	if st.openConn(1) {
		t.Fatal("duplicate openConn(1) must fail")
	}
	if st.openConn(maxAgentSessions + 1) {
		t.Fatal("openConn beyond maxAgentSessions must fail")
	}
	if st.activeConns() != maxAgentSessions {
		t.Fatalf("activeConns = %d, want %d", st.activeConns(), maxAgentSessions)
	}

	// Drain opened connections and push fragmented + CRLF + empty lines.
	for range maxAgentSessions {
		<-ready
	}
	if !st.pushLine(1, []byte("")) {
		t.Fatal("empty line should be ignored")
	}
	if !st.pushLine(1, []byte(`{"id":"1"}`+"\r\n")) {
		t.Fatal("pushLine CRLF failed")
	}
	if st.pushLine(999, []byte(`{"id":"x"}`)) {
		t.Fatal("pushLine for missing conn must fail")
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		n := len(sentLines)
		mu.Unlock()
		if n >= 1 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	mu.Lock()
	if len(sentLines) != 1 || sentLines[0] != `{"id":"1"}` {
		t.Fatalf("sentLines = %v, want [{\"id\":\"1\"}]", sentLines)
	}
	mu.Unlock()

	// handleClose removes one slot and unblocks its reader without sending agentClose.
	st.handleClose(1)
	if st.activeConns() != maxAgentSessions-1 {
		t.Fatalf("activeConns after handleClose = %d", st.activeConns())
	}
	st.handleClose(1) // idempotent on already removed id

	// closeAll closes all remaining connections and rejects new opens.
	st.closeAll()
	if st.activeConns() != 0 {
		t.Fatalf("activeConns after closeAll = %d, want 0", st.activeConns())
	}
	if st.openConn(10) {
		t.Fatal("openConn after closeAll must fail")
	}
	st.setHandler(nil)
	st.closeAll() // idempotent when empty

	mu.Lock()
	_ = closedIDs
	mu.Unlock()
}

func TestWebAgentConnLimitsAndPartialIO(t *testing.T) {
	closed := make(chan uint64, 4)
	var sent []string
	failSend := false
	st := &webAgentState{
		sendLine: func(_ uint64, line string) bool {
			if failSend {
				return false
			}
			sent = append(sent, line)
			return true
		},
		sendClose: func(id uint64) { closed <- id },
	}
	c := newWebAgentConn(st, 7)
	st.conns = map[uint64]*webAgentConn{7: c}

	// Partial Read across small buffer.
	if !c.pushInbound([]byte("hello")) {
		t.Fatal("pushInbound hello failed")
	}
	if n, err := c.Read(nil); n != 0 || err != nil {
		t.Fatalf("Read(nil) = (%d, %v), want (0, nil)", n, err)
	}
	small := make([]byte, 3)
	n, err := c.Read(small)
	if err != nil || string(small[:n]) != "hel" {
		t.Fatalf("first Read = (%q, %v)", small[:n], err)
	}
	n, err = c.Read(small)
	if err != nil || string(small[:n]) != "lo\n" {
		t.Fatalf("second Read = (%q, %v)", small[:n], err)
	}

	// Partial Write buffering across chunks and CRLF stripping.
	if n, err := c.Write(nil); n != 0 || err != nil {
		t.Fatalf("Write(nil) = (%d, %v)", n, err)
	}
	if _, err := c.Write([]byte(`{"a":1}` + "\r")); err != nil {
		t.Fatalf("first Write failed: %v", err)
	}
	if len(sent) != 0 {
		t.Fatalf("partial write emitted prematurely: %v", sent)
	}
	if _, err := c.Write([]byte("\n" + `{"b":2}` + "\n\n")); err != nil {
		t.Fatalf("second Write failed: %v", err)
	}
	if len(sent) != 2 || sent[0] != `{"a":1}` || sent[1] != `{"b":2}` {
		t.Fatalf("sent = %v", sent)
	}

	// Embedded newline fails closed.
	if c.pushInbound([]byte("a\nb")) {
		t.Fatal("embedded newline must fail closed")
	}
	if <-closed != 7 {
		t.Fatal("expected sendClose(7)")
	}
	if _, err := c.Read(small); !errors.Is(err, io.EOF) {
		t.Fatalf("Read after close = %v, want EOF", err)
	}
	if _, err := c.Write([]byte("x\n")); !errors.Is(err, errAgentClosed) {
		t.Fatalf("Write after close = %v, want errAgentClosed", err)
	}
	// Second Close is a no-op.
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}

	// Inbound line count cap (256 allowed, 257 fails closed).
	c2 := newWebAgentConn(st, 8)
	st.conns[8] = c2
	for i := range maxAgentInboundLines {
		if !c2.pushInbound([]byte("ok")) {
			t.Fatalf("line %d rejected unexpectedly", i)
		}
	}
	if c2.pushInbound([]byte("overflow")) {
		t.Fatal("line 257 must fail closed")
	}
	if <-closed != 8 {
		t.Fatal("expected sendClose(8)")
	}

	// Inbound line byte cap (maxAgentLineBytes allowed, +1 fails closed).
	c3 := newWebAgentConn(st, 9)
	st.conns[9] = c3
	exact := bytes.Repeat([]byte("a"), maxAgentLineBytes)
	if !c3.pushInbound(exact) {
		t.Fatal("exact maxAgentLineBytes line should succeed")
	}
	over := bytes.Repeat([]byte("b"), maxAgentLineBytes+1)
	if c3.pushInbound(over) {
		t.Fatal("line > maxAgentLineBytes must fail closed")
	}
	if <-closed != 9 {
		t.Fatal("expected sendClose(9)")
	}

	// sendLine failure fails closed.
	failSend = true
	c4 := newWebAgentConn(st, 10)
	st.conns[10] = c4
	if _, err := c4.Write([]byte("boom\n")); !errors.Is(err, errAgentClosed) {
		t.Fatalf("Write with failing sendLine = %v, want errAgentClosed", err)
	}
	if <-closed != 10 {
		t.Fatal("expected sendClose(10)")
	}

	// Outbound line byte cap fails closed without allocating past the limit.
	failSend = false
	c5 := newWebAgentConn(st, 11)
	st.conns[11] = c5
	bigOut := make([]byte, maxAgentOutboundBytes+2)
	if _, err := c5.Write(bigOut); !errors.Is(err, errAgentLineTooLarge) {
		t.Fatalf("oversized Write = %v, want errAgentLineTooLarge", err)
	}
	if <-closed != 11 {
		t.Fatal("expected sendClose(11)")
	}

	// Unterminated chunk exceeding maxAgentOutboundBytes fails closed.
	c6 := newWebAgentConn(st, 12)
	st.conns[12] = c6
	c6.outBuf = make([]byte, maxAgentOutboundBytes)
	if _, err := c6.Write([]byte("x")); !errors.Is(err, errAgentLineTooLarge) {
		t.Fatalf("unterminated oversized Write = %v, want errAgentLineTooLarge", err)
	}
	if <-closed != 12 {
		t.Fatal("expected sendClose(12)")
	}

	// Terminated line exceeding maxAgentOutboundBytes fails closed.
	c7 := newWebAgentConn(st, 13)
	st.conns[13] = c7
	c7.outBuf = make([]byte, maxAgentOutboundBytes)
	if _, err := c7.Write([]byte("x\n")); !errors.Is(err, errAgentLineTooLarge) {
		t.Fatalf("terminated oversized Write = %v, want errAgentLineTooLarge", err)
	}
	if <-closed != 13 {
		t.Fatal("expected sendClose(13)")
	}
}
