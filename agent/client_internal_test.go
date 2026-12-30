package agent

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

type flakeyWriter struct {
	mu      sync.Mutex
	failOne bool
	failErr error
	w       io.Writer
	closed  atomic.Bool
}

func (f *flakeyWriter) Write(p []byte) (int, error) {
	f.mu.Lock()
	fail := f.failOne
	f.failOne = false
	f.mu.Unlock()
	if fail {
		return 0, f.failErr
	}
	return f.w.Write(p)
}

func (f *flakeyWriter) Close() error {
	f.closed.Store(true)
	if cl, ok := f.w.(io.Closer); ok {
		return cl.Close()
	}
	return nil
}

func TestClientWriteFailureCleansPending(t *testing.T) {
	cr, sw := io.Pipe()
	sr, cw := io.Pipe()
	fw := &flakeyWriter{failOne: true, failErr: errors.New("write boom"), w: cw}
	c := NewClient(cr, fw)
	defer c.Close()

	go func() {
		defer sw.Close()
		enc := json.NewEncoder(sw)
		sc := bufio.NewScanner(sr)
		for sc.Scan() {
			var req Request
			if json.Unmarshal(sc.Bytes(), &req) != nil {
				return
			}
			raw, _ := json.Marshal(WindowsResult{Windows: []WindowInfo{{ID: "w1", Title: "Main"}}})
			_ = enc.Encode(Response{ID: req.ID, Result: raw})
		}
	}()

	if _, err := c.Windows(); err == nil {
		t.Fatal("expected write failure")
	}
	c.mu.Lock()
	pendingAfterFail := len(c.pending)
	c.mu.Unlock()
	if pendingAfterFail != 0 {
		t.Fatalf("pending leaked after write failure: %d", pendingAfterFail)
	}

	ws, err := c.Windows()
	if err != nil || len(ws) != 1 || ws[0].ID != "w1" {
		t.Fatalf("subsequent call failed: ws=%+v err=%v", ws, err)
	}
}

func TestClientCallContextCancelAndTimeout(t *testing.T) {
	cr, sw := io.Pipe()
	sr, cw := io.Pipe()
	c := NewClient(cr, cw)
	defer c.Close()

	// Drain requests without responding yet to test timeout/cancel.
	reply := make(chan int64, 4)
	go func() {
		defer sw.Close()
		enc := json.NewEncoder(sw)
		sc := bufio.NewScanner(sr)
		for sc.Scan() {
			var req Request
			if json.Unmarshal(sc.Bytes(), &req) != nil {
				return
			}
			if req.Method == "late" {
				reply <- req.ID
				continue
			}
			raw, _ := json.Marshal(WindowsResult{Windows: []WindowInfo{{ID: "ok"}}})
			_ = enc.Encode(Response{ID: req.ID, Result: raw})
		}
	}()

	// Pre-canceled context returns before touching streams.
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if err := c.CallContext(canceled, "windows", nil, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("pre-canceled CallContext err = %v", err)
	}

	// Deadline exceeded cleans pending entry.
	ctx, cancelTimeout := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancelTimeout()
	if err := c.CallContext(ctx, "late", nil, nil); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("timed-out CallContext err = %v", err)
	}
	c.mu.Lock()
	nPending := len(c.pending)
	c.mu.Unlock()
	if nPending != 0 {
		t.Fatalf("pending entry leaked after context timeout: %d", nPending)
	}

	// Drain late ID and confirm client still works normally.
	<-reply
	ws, err := c.WindowsContext(context.Background())
	if err != nil || len(ws) != 1 || ws[0].ID != "ok" {
		t.Fatalf("call after timeout failed: ws=%+v err=%v", ws, err)
	}
}

func TestClientCancelWhileWritingAndWaitingToWrite(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a, b := net.Pipe()
		defer b.Close()
		c := NewClient(a, a)
		defer c.Close()
		call := func(ctx context.Context, method string) <-chan error {
			result := make(chan error, 1)
			go func() { result <- c.CallContext(ctx, method, nil, nil) }()
			synctest.Wait()
			return result
		}
		check := func(result <-chan error, want error, pending int) {
			t.Helper()
			synctest.Wait()
			select {
			case err := <-result:
				if !errors.Is(err, want) {
					t.Fatalf("call returned %v, want %v", err, want)
				}
			default:
				t.Fatal("call still blocked")
			}
			c.mu.Lock()
			defer c.mu.Unlock()
			if len(c.pending) != pending {
				t.Fatalf("pending = %d, want %d", len(c.pending), pending)
			}
		}

		// The peer does not read until both cancellations have returned.
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		first := call(ctx, "first")
		wait, stop := context.WithTimeout(t.Context(), time.Second)
		defer stop()
		second := call(wait, "second")
		time.Sleep(time.Second)
		check(second, context.DeadlineExceeded, 1)
		cancel()
		check(first, context.Canceled, 0)

		// Only the in-flight line may still arrive. Its late response must
		// not interfere with the next call on the same connection.
		third := call(t.Context(), "third")
		dec := json.NewDecoder(b)
		for _, method := range []string{"first", "third"} {
			var req Request
			if err := dec.Decode(&req); err != nil || req.Method != method {
				t.Fatalf("got %+v, %v, want %s", req, err, method)
			}
			if err := json.NewEncoder(b).Encode(Response{ID: req.ID, Result: json.RawMessage("{}")}); err != nil {
				t.Fatal(err)
			}
		}
		check(third, nil, 0)
	})
}

func TestIsStdFile(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	if !isStdFile(os.Stdin, os.Stdin) || isStdFile(a, os.Stdin) {
		t.Fatal("isStdFile mismatch")
	}
}

func mustTempFile(t *testing.T, pattern string) *os.File {
	t.Helper()
	f, err := os.CreateTemp(t.TempDir(), pattern)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	return f
}

func TestNewClientStdStreamSnapshot(t *testing.T) {
	origStdin, origStdout := os.Stdin, os.Stdout
	restoreStd := func() {
		os.Stdin = origStdin
		os.Stdout = origStdout
	}

	t.Run("std files at construction stay open after redirect", func(t *testing.T) {
		defer restoreStd()
		inF := mustTempFile(t, "stdin-*")
		outF := mustTempFile(t, "stdout-*")
		otherIn := mustTempFile(t, "other-in-*")
		otherOut := mustTempFile(t, "other-out-*")

		os.Stdin = inF
		os.Stdout = outF
		c := NewClient(inF, outF)

		os.Stdin = otherIn
		os.Stdout = otherOut
		if c.closeR != nil || c.closeW != nil {
			t.Fatalf("closeR/closeW = %v/%v, want nil/nil for std streams", c.closeR, c.closeW)
		}
		<-c.done
		if err := c.Close(); err != nil {
			t.Fatalf("Close: %v", err)
		}
		var buf [1]byte
		if _, err := inF.Read(buf[:]); err != nil && !errors.Is(err, io.EOF) {
			t.Fatalf("std reader unexpectedly closed: %v", err)
		}
		if _, err := outF.WriteString("ok"); err != nil {
			t.Fatalf("std writer write failed after Close: %v", err)
		}
	})

	t.Run("non-std files close even after globals redirect to them", func(t *testing.T) {
		defer restoreStd()
		inF := mustTempFile(t, "nonstd-in-*")
		outF := mustTempFile(t, "nonstd-out-*")

		c := NewClient(inF, outF)
		os.Stdin = inF
		os.Stdout = outF
		if c.closeR != inF || c.closeW != outF {
			t.Fatalf("closeR/closeW = %v/%v, want %v/%v", c.closeR, c.closeW, inF, outF)
		}
		<-c.done
		if err := c.Close(); err != nil {
			t.Fatalf("Close: %v", err)
		}
		var buf [1]byte
		if _, err := inF.Read(buf[:]); !errors.Is(err, os.ErrClosed) {
			t.Fatalf("non-std reader Read() = %v, want os.ErrClosed", err)
		}
		if _, err := outF.WriteString("x"); !errors.Is(err, os.ErrClosed) {
			t.Fatalf("non-std writer WriteString() = %v, want os.ErrClosed", err)
		}
	})
}

type hookWriter struct {
	w         io.Writer
	canCallFn func() error
	waitFn    func(ctx context.Context, ch <-chan Response) (Response, bool, error)
	shortOne  atomic.Bool
	writeCnt  atomic.Int32
}

func (h *hookWriter) CanCall() error {
	if h.canCallFn != nil {
		return h.canCallFn()
	}
	return nil
}

func (h *hookWriter) WaitResponse(ctx context.Context, ch <-chan Response) (Response, bool, error) {
	if h.waitFn != nil {
		return h.waitFn(ctx, ch)
	}
	select {
	case resp, ok := <-ch:
		return resp, ok, nil
	case <-ctx.Done():
		return Response{}, false, ctx.Err()
	}
}

func (h *hookWriter) Write(p []byte) (int, error) {
	h.writeCnt.Add(1)
	if h.shortOne.CompareAndSwap(true, false) {
		if len(p) > 1 {
			return len(p) - 1, nil
		}
		return 0, nil
	}
	return h.w.Write(p)
}

func (h *hookWriter) Close() error {
	if cl, ok := h.w.(io.Closer); ok {
		return cl.Close()
	}
	return nil
}

func TestClientPreCallCheckerResponseWaiterAndShortWrite(t *testing.T) {
	t.Run("CanCall short-circuits before locking or writing", func(t *testing.T) {
		cr, sw := io.Pipe()
		sr, cw := io.Pipe()
		defer sw.Close()
		defer sr.Close()
		sentinel := errors.New("reentrant call blocked")
		hw := &hookWriter{
			w:         cw,
			canCallFn: func() error { return sentinel },
		}
		c := NewClient(cr, hw)
		defer c.Close()

		if _, err := c.Windows(); !errors.Is(err, sentinel) {
			t.Fatalf("Windows() err = %v, want %v", err, sentinel)
		}
		if hw.writeCnt.Load() != 0 {
			t.Fatalf("writeCnt = %d, want 0", hw.writeCnt.Load())
		}
		c.mu.Lock()
		pending := len(c.pending)
		c.mu.Unlock()
		if pending != 0 {
			t.Fatalf("pending = %d, want 0", pending)
		}
	})

	t.Run("short write returns io.ErrShortWrite and cleans pending", func(t *testing.T) {
		cr, sw := io.Pipe()
		sr, cw := io.Pipe()
		defer sw.Close()
		defer sr.Close()
		hw := &hookWriter{w: cw}
		hw.shortOne.Store(true)
		c := NewClient(cr, hw)
		defer c.Close()

		if _, err := c.Windows(); !errors.Is(err, io.ErrShortWrite) {
			t.Fatalf("Windows() err = %v, want io.ErrShortWrite", err)
		}
		c.mu.Lock()
		pending := len(c.pending)
		c.mu.Unlock()
		if pending != 0 {
			t.Fatalf("pending = %d, want 0", pending)
		}
	})

	t.Run("out-of-order concurrent WaitResponse matches IDs and cleans cancel/closed", func(t *testing.T) {
		cr, sw := io.Pipe()
		sr, cw := io.Pipe()
		var forceFalse atomic.Bool
		hw := &hookWriter{
			w: cw,
			waitFn: func(ctx context.Context, ch <-chan Response) (Response, bool, error) {
				if forceFalse.CompareAndSwap(true, false) {
					return Response{}, false, nil
				}
				select {
				case resp, ok := <-ch:
					return resp, ok, nil
				case <-ctx.Done():
					return Response{}, false, ctx.Err()
				}
			},
		}
		c := NewClient(cr, hw)
		defer c.Close()

		reqs := make(chan Request, 8)
		go func() {
			sc := bufio.NewScanner(sr)
			for sc.Scan() {
				var req Request
				if json.Unmarshal(sc.Bytes(), &req) != nil {
					return
				}
				reqs <- req
			}
			close(reqs)
		}()

		// Concurrent out-of-order replies must route to the right caller.
		res1 := make(chan string, 1)
		res2 := make(chan string, 1)
		go func() {
			var out string
			if err := c.Call("first", nil, &out); err != nil {
				res1 <- "ERR:" + err.Error()
				return
			}
			res1 <- out
		}()
		req1 := <-reqs
		go func() {
			var out string
			if err := c.Call("second", nil, &out); err != nil {
				res2 <- "ERR:" + err.Error()
				return
			}
			res2 <- out
		}()
		req2 := <-reqs

		enc := json.NewEncoder(sw)
		raw2, _ := json.Marshal("resp-" + req2.Method)
		raw1, _ := json.Marshal("resp-" + req1.Method)
		_ = enc.Encode(Response{ID: req2.ID, Result: raw2})
		_ = enc.Encode(Response{ID: req1.ID, Result: raw1})

		if got1, got2 := <-res1, <-res2; got1 != "resp-first" || got2 != "resp-second" {
			t.Fatalf("got (%q, %q), want (resp-first, resp-second)", got1, got2)
		}

		// Context cancel via WaitResponse cleans pending.
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Millisecond)
		defer cancel()
		if err := c.CallContext(ctx, "hang", nil, nil); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("hang CallContext err = %v, want DeadlineExceeded", err)
		}
		<-reqs
		c.mu.Lock()
		if len(c.pending) != 0 {
			c.mu.Unlock()
			t.Fatalf("pending leaked after waiter ctx cancel")
		}
		c.mu.Unlock()

		// WaitResponse returning ok=false while c.err==nil cleans pending and falls back.
		forceFalse.Store(true)
		if err := c.Call("drop", nil, nil); err == nil || err.Error() != "agent: connection closed" {
			t.Fatalf("drop Call err = %v, want fallback connection closed", err)
		}
		<-reqs
		c.mu.Lock()
		if len(c.pending) != 0 {
			c.mu.Unlock()
			t.Fatalf("pending leaked after ok=false")
		}
		c.mu.Unlock()

		// Closing stream sets c.err and fails active WaitResponse with !ok.
		closedCall := make(chan error, 1)
		go func() {
			closedCall <- c.Call("closing", nil, nil)
		}()
		<-reqs
		_ = sw.Close()
		if err := <-closedCall; err == nil {
			t.Fatal("expected error when peer closes stream")
		}
		c.mu.Lock()
		pendingEnd := len(c.pending)
		c.mu.Unlock()
		if pendingEnd != 0 {
			t.Fatalf("pending = %d after stream close, want 0", pendingEnd)
		}
	})

	t.Run("WaitResponse panic cleans pending entry", func(t *testing.T) {
		cr, sw := io.Pipe()
		sr, cw := io.Pipe()
		defer sw.Close()
		defer sr.Close()
		hw := &hookWriter{
			w: cw,
			waitFn: func(context.Context, <-chan Response) (Response, bool, error) {
				panic("waiter boom")
			},
		}
		c := NewClient(cr, hw)
		defer c.Close()

		go func() {
			sc := bufio.NewScanner(sr)
			for sc.Scan() {
			}
		}()

		panicked := false
		func() {
			defer func() {
				if r := recover(); r != nil {
					panicked = true
				}
			}()
			_ = c.Call("windows", nil, nil)
		}()
		if !panicked {
			t.Fatal("expected panic from WaitResponse")
		}
		c.mu.Lock()
		pending := len(c.pending)
		c.mu.Unlock()
		if pending != 0 {
			t.Fatalf("pending = %d after WaitResponse panic, want 0", pending)
		}
	})
}

func TestClientWritingReleasedDuringWaitResponseInternal(t *testing.T) {
	cr, sw := io.Pipe()
	sr, cw := io.Pipe()

	inWait := make(chan struct{})
	releaseWait := make(chan struct{})
	var c *Client
	var writingLenInWait atomic.Int32
	writingLenInWait.Store(-1)

	hw := &hookWriter{
		w: cw,
		waitFn: func(ctx context.Context, ch <-chan Response) (Response, bool, error) {
			if writingLenInWait.CompareAndSwap(-1, int32(len(c.writing))) {
				close(inWait)
				<-releaseWait
			}
			select {
			case resp, ok := <-ch:
				return resp, ok, nil
			case <-ctx.Done():
				return Response{}, false, ctx.Err()
			}
		},
	}
	c = NewClient(cr, hw)
	defer c.Close()

	go func() {
		defer sw.Close()
		enc := json.NewEncoder(sw)
		sc := bufio.NewScanner(sr)
		for sc.Scan() {
			var req Request
			if json.Unmarshal(sc.Bytes(), &req) != nil {
				return
			}
			raw, _ := json.Marshal(req.Method)
			_ = enc.Encode(Response{ID: req.ID, Result: raw})
		}
	}()

	firstErr := make(chan error, 1)
	go func() {
		var out string
		firstErr <- c.Call("first", nil, &out)
	}()
	<-inWait
	if got := writingLenInWait.Load(); got != 0 {
		t.Fatalf("len(c.writing) during WaitResponse = %d, want 0", got)
	}
	// A second concurrent call must be able to acquire writing and complete
	// while the first call is still inside WaitResponse.
	var secondOut string
	if err := c.Call("second", nil, &secondOut); err != nil || secondOut != "second" {
		t.Fatalf("second Call = (%q, %v), want (second, nil)", secondOut, err)
	}
	close(releaseWait)
	if err := <-firstErr; err != nil {
		t.Fatalf("first Call err = %v", err)
	}
}
