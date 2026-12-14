//go:build unix

package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/linuxsong/ambi/agent"
)

func TestExecReapsChild(t *testing.T) {
	for _, tt := range []struct {
		name, reply, wantCode string
	}{
		{"handshake failure", `echo '{"id":1,"error":{"code":"denied","message":"refused"}}'`, agent.ErrDenied},
		{"success", `echo '{"id":1,"result":{"protocol":"ambi.agent/2"}}'
read -r request
echo '{"id":2,"result":{"windows":[]}}'`, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			// Keep the shell alive after its response until the CLI cleans up.
			cmd := "echo $$ > child.pid\nread -r request\n" + tt.reply + "\nread -r request"
			err := execute("", cmd, agent.CapRead, options{timeout: 3 * time.Second}, []string{"windows"})
			if (err != nil) != (tt.wantCode != "") || agent.ErrorCode(err) != tt.wantCode {
				t.Fatalf("execute returned %v, want code %q", err, tt.wantCode)
			}
			data, err := os.ReadFile("child.pid")
			if err != nil {
				t.Fatal(err)
			}
			pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
			if err != nil {
				t.Fatal(err)
			}
			if err := syscall.Kill(pid, 0); !errors.Is(err, syscall.ESRCH) {
				t.Fatalf("child %d was not reaped: %v", pid, err)
			}
		})
	}
}

func TestSocketDeadline(t *testing.T) {
	for _, stall := range []string{"hello", "write", "wait", "observe", "screenshot"} {
		t.Run(stall, func(t *testing.T) {
			t.Chdir(t.TempDir())
			ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: "agent.sock", Net: "unix"})
			if err != nil {
				t.Fatal(err)
			}
			defer ln.Close()
			deadline := time.Now().Add(3 * time.Second)
			ln.SetDeadline(deadline)
			o := options{timeout: 250 * time.Millisecond}
			if stall == "write" {
				// Make the wait request larger than the socket buffer.
				o.window = strings.Repeat("w", 1<<20)
			}
			done := make(chan error, 1)
			go func() {
				done <- execute("agent.sock", "", agent.CapRead, o, []string{"screenshot", "shot.png"})
			}()
			conn, err := ln.Accept()
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			conn.SetDeadline(deadline)
			dec, enc := json.NewDecoder(conn), json.NewEncoder(conn)
			for _, method := range []string{"hello", "wait", "observe", "screenshot"} {
				if stall == "write" && method == "wait" {
					break
				}
				var req agent.Request
				if err := dec.Decode(&req); err != nil || req.Method != method {
					t.Fatalf("want %s, got %q: %v", method, req.Method, err)
				}
				if method == stall {
					if err := dec.Decode(&req); !errors.Is(err, io.EOF) {
						t.Fatalf("expected socket close, got %v", err)
					}
					break
				}
				result := json.RawMessage(`{}`)
				if method == "observe" {
					result = json.RawMessage(`{"window":"w1"}`)
				}
				if err := enc.Encode(agent.Response{ID: req.ID, Result: result}); err != nil {
					t.Fatal(err)
				}
			}
			select {
			case err := <-done:
				if !errors.Is(err, context.DeadlineExceeded) {
					t.Fatalf("execute returned %v", err)
				}
			case <-time.After(time.Until(deadline)):
				t.Fatal("command did not return after timeout")
			}
			if _, err := os.Stat("shot.png"); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("unexpected screenshot: %v", err)
			}
		})
	}
}
