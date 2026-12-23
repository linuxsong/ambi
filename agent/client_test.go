package agent_test

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/linuxsong/ambi/agent"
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
			c := agent.NewClient(conn, conn)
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
	c := agent.NewClient(conn, conn)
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
	out := agent.ObserveResult{Busy: true, Tasks: 1, Tree: &agent.Node{Label: "old"}}
	if err := c.Call("observe", nil, &out); err != nil || out.Rev != 2 || out.Busy || out.Tasks != 0 ||
		out.Tree == nil || out.Tree.Role != "button" || out.Tree.Label != "" {
		t.Fatalf("reused output: %+v, %v", out, err)
	}
	prev := out
	if err := c.Call("observe", nil, &out); err == nil || out != prev {
		t.Fatalf("partial decode: %+v, %v", out, err)
	}
	if err := c.Call("observe", nil, &out); agent.ErrorCode(err) != agent.ErrFailed || out != prev {
		t.Fatalf("protocol error: %+v, %v", out, err)
	}
	if err := c.Call("observe", nil, out); err == nil {
		t.Fatal("accepted non-pointer output")
	}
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
	c := agent.NewClient(cc, cc)

	// Start a blocking call, then close the client.
	errc := make(chan error, 1)
	go func() {
		_, err := c.Wait(agent.WaitParams{TimeoutMS: 60000})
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
	c := agent.NewClient(cr, cw)
	defer c.Close()

	go func() {
		defer sw.Close()
		enc := json.NewEncoder(sw)
		sc := bufio.NewScanner(sr)
		for sc.Scan() {
			var req agent.Request
			if json.Unmarshal(sc.Bytes(), &req) != nil {
				return
			}
			var res any
			switch req.Method {
			case "hello":
				res = agent.HelloResult{Protocol: agent.Protocol, App: "test", Windows: []agent.WindowInfo{{ID: "w1"}}}
			case "windows":
				res = agent.WindowsResult{Windows: []agent.WindowInfo{{ID: "w1"}, {ID: "tp1", Kind: agent.WindowKindTrayPanel, Hidden: true}}}
			case "observe":
				res = agent.ObserveResult{Window: "w1", Rev: 2, Tree: &agent.Node{Role: "window"}}
			case "act":
				res = agent.ActResult{OK: true, Rev: 3}
			case "invoke":
				res = agent.ActResult{OK: true, Rev: 4}
			case "screenshot":
				res = agent.ScreenshotResult{Rev: 4, Width: 10, Height: 20, PNG: []byte{1, 2, 3}}
			case "wait":
				res = agent.WaitResult{Rev: 4}
			}
			raw, _ := json.Marshal(res)
			_ = enc.Encode(agent.Response{ID: req.ID, Result: raw})
		}
	}()

	ctx := context.Background()
	if h, err := c.HelloContext(ctx, agent.HelloParams{Client: "t"}); err != nil || h.Protocol != agent.Protocol {
		t.Fatalf("HelloContext: %+v, %v", h, err)
	}
	if ws, err := c.WindowsContext(ctx); err != nil || len(ws) != 2 || ws[1].Kind != agent.WindowKindTrayPanel {
		t.Fatalf("WindowsContext: %+v, %v", ws, err)
	}
	if obs, err := c.ObserveContext(ctx, agent.ObserveParams{}); err != nil || obs.Rev != 2 {
		t.Fatalf("ObserveContext: %+v, %v", obs, err)
	}
	if act, err := c.ActContext(ctx, agent.ActParams{Rev: 2, Target: "b", Op: agent.OpActivate}); err != nil || act.Rev != 3 {
		t.Fatalf("ActContext: %+v, %v", act, err)
	}
	if inv, err := c.InvokeContext(ctx, agent.InvokeParams{Action: "a.b"}); err != nil || inv.Rev != 4 {
		t.Fatalf("InvokeContext: %+v, %v", inv, err)
	}
	if ss, err := c.ScreenshotContext(ctx, agent.ScreenshotParams{}); err != nil || ss.Width != 10 {
		t.Fatalf("ScreenshotContext: %+v, %v", ss, err)
	}
	if wt, err := c.WaitContext(ctx, agent.WaitParams{}); err != nil || wt.Rev != 4 {
		t.Fatalf("WaitContext: %+v, %v", wt, err)
	}
}

type trackedReadCloser struct {
	readFn    func([]byte) (int, error)
	closeErr  error
	closes    atomic.Int32
	closed    chan struct{}
	closeOnce sync.Once
}

func newTrackedReadCloser(readFn func([]byte) (int, error), closeErr error) *trackedReadCloser {
	return &trackedReadCloser{
		readFn:   readFn,
		closeErr: closeErr,
		closed:   make(chan struct{}),
	}
}

func (r *trackedReadCloser) Read(p []byte) (int, error) { return r.readFn(p) }

func (r *trackedReadCloser) Close() error {
	r.closes.Add(1)
	r.closeOnce.Do(func() { close(r.closed) })
	return r.closeErr
}

type trackedWriteCloser struct {
	wrote     chan struct{}
	wroteOnce sync.Once
	closeErr  error
	closes    atomic.Int32
	closed    chan struct{}
	closeOnce sync.Once
}

func newTrackedWriteCloser(closeErr error) *trackedWriteCloser {
	return &trackedWriteCloser{
		wrote:    make(chan struct{}),
		closeErr: closeErr,
		closed:   make(chan struct{}),
	}
}

func (w *trackedWriteCloser) Write(p []byte) (int, error) {
	w.wroteOnce.Do(func() { close(w.wrote) })
	return len(p), nil
}

func (w *trackedWriteCloser) Close() error {
	w.closes.Add(1)
	w.closeOnce.Do(func() { close(w.closed) })
	return w.closeErr
}

func waitClosed(t *testing.T, name string, ch <-chan struct{}) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for %s to close", name)
	}
}

func TestClientReadExitClosesStreams(t *testing.T) {
	t.Run("peer EOF closes streams once", func(t *testing.T) {
		r := newTrackedReadCloser(func([]byte) (int, error) { return 0, io.EOF }, nil)
		w := newTrackedWriteCloser(nil)
		c := agent.NewClient(r, w)
		waitClosed(t, "reader", r.closed)
		waitClosed(t, "writer", w.closed)
		if err := c.Close(); err != nil {
			t.Fatalf("Close after EOF: %v", err)
		}
		if r.closes.Load() != 1 || w.closes.Load() != 1 {
			t.Fatalf("close counts: r=%d w=%d, want 1/1", r.closes.Load(), w.closes.Load())
		}
	})

	t.Run("reader error fails pending and closes streams", func(t *testing.T) {
		readErr := errors.New("boom read")
		release := make(chan struct{})
		r := newTrackedReadCloser(func([]byte) (int, error) {
			<-release
			return 0, readErr
		}, nil)
		w := newTrackedWriteCloser(nil)
		c := agent.NewClient(r, w)

		callErr := make(chan error, 1)
		go func() {
			_, err := c.Windows()
			callErr <- err
		}()
		select {
		case <-w.wrote:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for request write")
		}
		close(release)

		select {
		case err := <-callErr:
			if !errors.Is(err, readErr) {
				t.Fatalf("pending call error = %v, want %v", err, readErr)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for pending call failure")
		}
		waitClosed(t, "reader", r.closed)
		waitClosed(t, "writer", w.closed)
		if err := c.Close(); err != nil {
			t.Fatalf("Close after reader error: %v", err)
		}
		if r.closes.Load() != 1 || w.closes.Load() != 1 {
			t.Fatalf("close counts: r=%d w=%d, want 1/1", r.closes.Load(), w.closes.Load())
		}
	})

	t.Run("subsequent Close returns first close error", func(t *testing.T) {
		closeErrR := errors.New("close r")
		closeErrW := errors.New("close w")
		r := newTrackedReadCloser(func([]byte) (int, error) { return 0, io.EOF }, closeErrR)
		w := newTrackedWriteCloser(closeErrW)
		c := agent.NewClient(r, w)
		waitClosed(t, "reader", r.closed)
		waitClosed(t, "writer", w.closed)

		for i := range 2 {
			err := c.Close()
			if !errors.Is(err, closeErrR) || !errors.Is(err, closeErrW) {
				t.Fatalf("Close call %d error = %v, want both %v and %v", i+1, err, closeErrR, closeErrW)
			}
		}
		if r.closes.Load() != 1 || w.closes.Load() != 1 {
			t.Fatalf("close counts: r=%d w=%d, want 1/1", r.closes.Load(), w.closes.Load())
		}
	})
}

func TestErrorCode(t *testing.T) {
	var typedNil *agent.Error
	cases := []struct {
		name string
		err  error
		want string
	}{
		{"nil", nil, ""},
		{"typed nil", typedNil, ""},
		{"wrapped typed nil", fmt.Errorf("wrap: %w", typedNil), ""},
		{"direct", &agent.Error{Code: agent.ErrFailed, Message: "failed"}, agent.ErrFailed},
		{"multi-layer wrap", fmt.Errorf("outer: %w", fmt.Errorf("inner: %w", &agent.Error{Code: agent.ErrStale})), agent.ErrStale},
		{"joined", errors.Join(errors.New("other"), &agent.Error{Code: agent.ErrTimeout}), agent.ErrTimeout},
		{"plain error", errors.New("plain"), ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := agent.ErrorCode(tc.err); got != tc.want {
				t.Fatalf("ErrorCode(%v) = %q, want %q", tc.err, got, tc.want)
			}
		})
	}
}

func mustPipe(t *testing.T) (*os.File, *os.File) {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = r.Close()
		_ = w.Close()
	})
	return r, w
}

func waitFileClosed(t *testing.T, name string, f *os.File) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		_, err := f.Stat()
		if errors.Is(err, os.ErrClosed) {
			return
		}
		if err != nil {
			t.Fatalf("%s.Stat() = %v, want os.ErrClosed", name, err)
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s to close", name)
		}
		time.Sleep(time.Millisecond)
	}
}

func TestClientStdStreamSnapshot(t *testing.T) {
	origStdin, origStdout := os.Stdin, os.Stdout
	restoreStd := func() {
		os.Stdin = origStdin
		os.Stdout = origStdout
	}

	t.Run("std streams at construction stay open after redirect", func(t *testing.T) {
		defer restoreStd()
		inR, inW := mustPipe(t)
		_, outW := mustPipe(t)
		otherInR, _ := mustPipe(t)
		_, otherOutW := mustPipe(t)

		os.Stdin = inR
		os.Stdout = outW
		c := agent.NewClient(inR, outW)

		os.Stdin = otherInR
		os.Stdout = otherOutW
		if err := inW.Close(); err != nil {
			t.Fatal(err)
		}
		if _, err := c.Windows(); err == nil {
			t.Fatal("Windows succeeded after stdin EOF")
		}
		if err := c.Close(); err != nil {
			t.Fatalf("Close: %v", err)
		}
		if _, err := inR.Stat(); err != nil {
			t.Fatalf("std reader unexpectedly closed: %v", err)
		}
		if _, err := outW.Stat(); err != nil {
			t.Fatalf("std writer unexpectedly closed: %v", err)
		}
		if _, err := outW.WriteString("ok"); err != nil {
			t.Fatalf("std writer write failed after Close: %v", err)
		}
	})

	t.Run("non-std pipes close even after globals redirect to them", func(t *testing.T) {
		defer restoreStd()
		inR, inW := mustPipe(t)
		_, outW := mustPipe(t)

		c := agent.NewClient(inR, outW)
		os.Stdin = inR
		os.Stdout = outW
		if err := inW.Close(); err != nil {
			t.Fatal(err)
		}
		waitFileClosed(t, "non-std reader", inR)
		waitFileClosed(t, "non-std writer", outW)
		if err := c.Close(); err != nil {
			t.Fatalf("Close: %v", err)
		}
	})
}
