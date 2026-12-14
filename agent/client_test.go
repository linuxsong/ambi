package agent

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func TestClientInvalidResponseFailsAllPending(t *testing.T) {
	for name, line := range map[string]string{
		"syntax":      `{"id":1,`,
		"missing ID":  `{"result":{}}`,
		"neither":     `{"id":1}`,
		"both":        `{"id":1,"result":{},"error":{"code":"failed"}}`,
		"null result": `{"id":1,"result":null}`,
		"null error":  `{"id":1,"result":{},"error":null}`,
		"wrong error": `{"id":1,"error":true}`,
	} {
		t.Run(name, func(t *testing.T) {
			conn, peer := net.Pipe()
			defer peer.Close()
			c := NewClient(conn, conn)
			defer c.Close()
			if err := peer.SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			errs := make(chan error, 2)
			for range 2 {
				go func() { errs <- c.CallContext(ctx, "windows", nil, nil) }()
			}
			sc := bufio.NewScanner(peer)
			for range 2 {
				if !sc.Scan() {
					t.Fatalf("reading requests: %v", sc.Err())
				}
			}
			if _, err := io.WriteString(peer, line+"\n"); err != nil {
				t.Fatal(err)
			}
			for range 2 {
				if err := <-errs; err == nil || !strings.Contains(err.Error(), "invalid response") {
					t.Fatalf("pending call: %v", err)
				}
			}
			if _, err := peer.Read(make([]byte, 1)); err != io.EOF {
				t.Fatalf("connection still open: %v", err)
			}
			if _, err := c.Windows(); err == nil || !strings.Contains(err.Error(), "invalid response") {
				t.Fatalf("call after malformed response: %v", err)
			}
		})
	}
}

func TestClientReplacesOutputOnlyOnSuccess(t *testing.T) {
	conn, peer := net.Pipe()
	defer peer.Close()
	c := NewClient(conn, conn)
	defer c.Close()
	if err := conn.SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatal(err)
	}
	go func() {
		sc := bufio.NewScanner(peer)
		for _, line := range []string{
			`{"id":1,"result":{"rev":2,"tree":{"role":"button"}}}`,
			`{"id":2,"result":{"rev":3,"busy":"bad"}}`,
			`{"id":3,"error":{"code":"failed","message":"rejected"}}`,
			`{"id":4,"result":{"rev":4}}`,
		} {
			if !sc.Scan() {
				return
			}
			if _, err := io.WriteString(peer, line+"\n"); err != nil {
				return
			}
		}
	}()
	out := ObserveResult{Busy: true, Tasks: 1, Tree: &Node{Label: "old"}}
	if err := c.Call("observe", nil, &out); err != nil || out.Rev != 2 || out.Busy || out.Tasks != 0 ||
		out.Tree == nil || out.Tree.Role != "button" || out.Tree.Label != "" {
		t.Fatalf("reused output: %+v, %v", out, err)
	}
	prev := out
	if err := c.Call("observe", nil, &out); err == nil || out != prev {
		t.Fatalf("partial decode: %+v, %v", out, err)
	}
	if err := c.Call("observe", nil, &out); ErrorCode(err) != ErrFailed || out != prev {
		t.Fatalf("protocol error: %+v, %v", out, err)
	}
	if err := c.Call("observe", nil, out); err == nil {
		t.Fatal("accepted non-pointer output")
	}
}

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

type countCloseConn struct {
	net.Conn
	closes atomic.Int32
}

func (c *countCloseConn) Close() error {
	c.closes.Add(1)
	return c.Conn.Close()
}

func TestClientCloseLifecycle(t *testing.T) {
	// Warm up before goroutine check.
	base := runtime.NumGoroutine()

	a, b := net.Pipe()
	cc := &countCloseConn{Conn: a}
	c := NewClient(cc, cc)

	// Start a blocking call, then close the client.
	errc := make(chan error, 1)
	go func() {
		_, err := c.Wait(WaitParams{TimeoutMS: 60000})
		errc <- err
	}()
	// Give the call a moment to register pending and write to b.
	buf := make([]byte, 256)
	if _, err := b.Read(buf); err != nil {
		t.Fatal(err)
	}

	if err := c.Close(); err != nil {
		t.Fatalf("first Close: %v", err)
	}
	if err := c.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
	if got := cc.closes.Load(); got != 1 {
		t.Fatalf("shared net.Conn closed %d times, want 1", got)
	}
	if err := <-errc; err == nil {
		t.Fatal("pending call succeeded after Close")
	}
	if _, err := c.Windows(); err == nil {
		t.Fatal("call after Close succeeded")
	}
	b.Close()

	// Also verify isStdFile protects os.Stdin / os.Stdout.
	if !isStdFile(os.Stdin, os.Stdin) || isStdFile(cc, os.Stdin) {
		t.Fatal("isStdFile mismatch")
	}

	deadline := time.Now().Add(2 * time.Second)
	for runtime.NumGoroutine() > base+2 {
		if time.Now().After(deadline) {
			t.Fatalf("goroutine leaked after Client.Close: got %d, base %d", runtime.NumGoroutine(), base)
		}
		time.Sleep(time.Millisecond)
	}
}

func TestClientTypedContextMethods(t *testing.T) {
	cr, sw := io.Pipe()
	sr, cw := io.Pipe()
	c := NewClient(cr, cw)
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
			var res any
			switch req.Method {
			case "hello":
				res = HelloResult{Protocol: Protocol, App: "test", Windows: []WindowInfo{{ID: "w1"}}}
			case "windows":
				res = WindowsResult{Windows: []WindowInfo{{ID: "w1"}, {ID: "tp1", Kind: WindowKindTrayPanel, Hidden: true}}}
			case "observe":
				res = ObserveResult{Window: "w1", Rev: 2, Tree: &Node{Role: "window"}}
			case "act":
				res = ActResult{OK: true, Rev: 3}
			case "invoke":
				res = ActResult{OK: true, Rev: 4}
			case "screenshot":
				res = ScreenshotResult{Rev: 4, Width: 10, Height: 20, PNG: []byte{1, 2, 3}}
			case "wait":
				res = WaitResult{Rev: 4}
			}
			raw, _ := json.Marshal(res)
			_ = enc.Encode(Response{ID: req.ID, Result: raw})
		}
	}()

	ctx := context.Background()
	if h, err := c.HelloContext(ctx, HelloParams{Client: "t"}); err != nil || h.Protocol != Protocol {
		t.Fatalf("HelloContext: %+v, %v", h, err)
	}
	if ws, err := c.WindowsContext(ctx); err != nil || len(ws) != 2 || ws[1].Kind != WindowKindTrayPanel {
		t.Fatalf("WindowsContext: %+v, %v", ws, err)
	}
	if obs, err := c.ObserveContext(ctx, ObserveParams{}); err != nil || obs.Rev != 2 {
		t.Fatalf("ObserveContext: %+v, %v", obs, err)
	}
	if act, err := c.ActContext(ctx, ActParams{Rev: 2, Target: "b", Op: OpActivate}); err != nil || act.Rev != 3 {
		t.Fatalf("ActContext: %+v, %v", act, err)
	}
	if inv, err := c.InvokeContext(ctx, InvokeParams{Action: "a.b"}); err != nil || inv.Rev != 4 {
		t.Fatalf("InvokeContext: %+v, %v", inv, err)
	}
	if ss, err := c.ScreenshotContext(ctx, ScreenshotParams{}); err != nil || ss.Width != 10 {
		t.Fatalf("ScreenshotContext: %+v, %v", ss, err)
	}
	if wt, err := c.WaitContext(ctx, WaitParams{}); err != nil || wt.Rev != 4 {
		t.Fatalf("WaitContext: %+v, %v", wt, err)
	}
}
