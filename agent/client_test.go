package agent_test

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net"
	"runtime"
	"strings"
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
