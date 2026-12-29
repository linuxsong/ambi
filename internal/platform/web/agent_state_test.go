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
		defer func() { _ = c.Close() }()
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
		t.Fatal("duplicate openConn(1) must return false")
	}
	// Duplicate openConn reclaims the old slot so Go and JS converge on closed.
	if st.activeConns() != maxAgentSessions-1 {
		t.Fatalf("activeConns after duplicate openConn(1) = %d, want %d", st.activeConns(), maxAgentSessions-1)
	}
	if !st.openConn(1) {
		t.Fatal("re-opening reclaimed id 1 failed")
	}
	if st.openConn(maxAgentSessions + 1) {
		t.Fatal("openConn beyond maxAgentSessions must fail")
	}
	if st.activeConns() != maxAgentSessions {
		t.Fatalf("activeConns = %d, want %d", st.activeConns(), maxAgentSessions)
	}

	// Drain opened connections (4 initial + 1 reopened id 1) and push fragmented + CRLF + empty lines.
	for range maxAgentSessions + 1 {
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

	// Inbound total byte budget (2 x 9 MiB > 16 MiB fails closed; reading frees budget).
	c3b := newWebAgentConn(st, 90)
	st.conns[90] = c3b
	nineMB := bytes.Repeat([]byte("m"), 9<<20)
	if !c3b.pushInbound(nineMB) {
		t.Fatal("first 9 MiB inbound line should succeed")
	}
	if c3b.pushInbound(nineMB) {
		t.Fatal("cumulative 18 MiB inbound bytes must fail closed")
	}
	if <-closed != 90 {
		t.Fatal("expected sendClose(90)")
	}
	c3c := newWebAgentConn(st, 91)
	st.conns[91] = c3c
	if !c3c.pushInbound(nineMB) {
		t.Fatal("pushInbound 9 MiB failed")
	}
	drainBuf := make([]byte, (9<<20)+1)
	if _, err := io.ReadFull(c3c, drainBuf); err != nil {
		t.Fatalf("ReadFull 9 MiB failed: %v", err)
	}
	if !c3c.pushInbound(nineMB) {
		t.Fatal("pushInbound after Read should reuse freed byte budget")
	}
	_ = c3c.Close()
	<-closed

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

	// Split CRLF right at maxAgentOutboundBytes: Write(64 MiB + "\r") then Write("\n") succeeds.
	c7b := newWebAgentConn(st, 130)
	st.conns[130] = c7b
	sent = nil
	fullCR := make([]byte, maxAgentOutboundBytes+1)
	for i := range maxAgentOutboundBytes {
		fullCR[i] = 'z'
	}
	fullCR[maxAgentOutboundBytes] = '\r'
	if n, err := c7b.Write(fullCR); err != nil || n != len(fullCR) || len(sent) != 0 {
		t.Fatalf("split CR chunk Write = (%d, %v) sent=%d", n, err, len(sent))
	}
	if n, err := c7b.Write([]byte("\n")); err != nil || n != 1 || len(sent) != 1 || len(sent[0]) != maxAgentOutboundBytes {
		t.Fatalf("split LF chunk Write = (%d, %v) sentLen=%d", n, err, len(sent))
	}
	_ = c7b.Close()
	<-closed

	// Multi-line batch Write exceeding maxAgentOutboundBytes in total but within per-line cap succeeds.
	c8 := newWebAgentConn(st, 14)
	st.conns[14] = c8
	sent = nil
	halfLine := bytes.Repeat([]byte("a"), (33 << 20))
	batch := make([]byte, 0, len(halfLine)*2+2)
	batch = append(batch, halfLine...)
	batch = append(batch, '\n')
	batch = append(batch, halfLine...)
	batch = append(batch, '\n')
	if n, err := c8.Write(batch); err != nil || n != len(batch) || len(sent) != 2 {
		t.Fatalf("multi-line batch Write = (%d, %v) sent=%d, want 2 lines", n, err, len(sent))
	}
	_ = c8.Close()
	<-closed
}

func TestWebAgentAsyncOwnershipAndPanicClose(t *testing.T) {
	closed := make(chan uint64, 4)
	sent := make(chan string, 2)
	returned := make(chan struct{})
	st := &webAgentState{
		sendLine: func(_ uint64, line string) bool {
			sent <- line
			return true
		},
		sendClose: func(id uint64) { closed <- id },
	}
	// Non-blocking handler returns immediately while spawning reader/writer (like agentserver.Server.Serve).
	st.setHandler(func(conn io.ReadWriteCloser) {
		go func() {
			defer func() { _ = conn.Close() }()
			buf := make([]byte, 128)
			n, err := conn.Read(buf)
			if err == nil && n > 0 {
				_, _ = conn.Write(buf[:n])
			}
		}()
		close(returned)
	})
	if !st.openConn(1) {
		t.Fatal("openConn(1) failed")
	}
	<-returned
	if st.activeConns() != 1 {
		t.Fatalf("conn closed prematurely when async handler returned: active=%d", st.activeConns())
	}
	if !st.pushLine(1, []byte(`{"id":1}`)) {
		t.Fatal("pushLine after async handler return failed")
	}
	if got := <-sent; got != `{"id":1}` {
		t.Fatalf("got %q, want {\"id\":1}", got)
	}
	if <-closed != 1 {
		t.Fatal("expected sendClose(1) when async goroutine exited")
	}

	// Panic inside runAgentSessionHandler still closes conn before re-panicking.
	panicConn := newWebAgentConn(st, 2)
	st.conns = map[uint64]*webAgentConn{2: panicConn}
	func() {
		defer func() {
			if r := recover(); r == nil {
				t.Fatal("expected panic to propagate")
			}
		}()
		runAgentSessionHandler(panicConn, func(io.ReadWriteCloser) {
			panic("handler boom")
		})
	}()
	if <-closed != 2 {
		t.Fatal("expected sendClose(2) on handler panic")
	}
}
