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
		if _, err := inF.Stat(); err != nil {
			t.Fatalf("std reader unexpectedly closed: %v", err)
		}
		if _, err := outF.Stat(); err != nil {
			t.Fatalf("std writer unexpectedly closed: %v", err)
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
		if _, err := inF.Stat(); !errors.Is(err, os.ErrClosed) {
			t.Fatalf("non-std reader Stat() = %v, want os.ErrClosed", err)
		}
		if _, err := outF.Stat(); !errors.Is(err, os.ErrClosed) {
			t.Fatalf("non-std writer Stat() = %v, want os.ErrClosed", err)
		}
	})
}
