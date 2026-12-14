package e2e

import (
	"context"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestWindowsAgentSocketTree(t *testing.T) {
	todo := build(t, "examples/todo")
	cli := build(t, "cmd/ambi-agent")
	path := filepath.Join(t.TempDir(), "a.sock")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	app := exec.CommandContext(ctx, todo, "-file", "")
	app.Env = append(os.Environ(), "AMBI_AGENT=unix:"+path)
	stderr := &lockedBuffer{}
	app.Stderr = stderr
	if err := app.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		app.Process.Kill()
		app.Wait()
	}()
	for {
		conn, err := net.DialTimeout("unix", path, 100*time.Millisecond)
		if err == nil {
			conn.Close()
			break
		}
		if ctx.Err() != nil {
			t.Fatalf("app did not open the socket: %v\n%s", err, stderr)
		}
		time.Sleep(25 * time.Millisecond)
	}
	out, err := exec.CommandContext(ctx, cli, "-socket", path, "tree").CombinedOutput()
	if err != nil || !strings.Contains(string(out), "#todo/new ") {
		t.Fatalf("ambi-agent -socket tree: %v\n%s\napp stderr:\n%s", err, out, stderr)
	}
}
