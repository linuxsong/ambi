//go:build unix

package agentserver

import (
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/linuxsong/ambi/agent"
	"golang.org/x/sys/unix"
)

func TestAgentUnixSocketPathAndPermissions(t *testing.T) {
	t.Parallel()
	maxBytes := len(syscall.RawSockaddrUnix{}.Path) - 1
	longest := "/tmp/" + strings.Repeat("x", maxBytes-5)
	for _, path := range []string{"", "@foo", "\x00foo", "a\x00b", longest + "x", longest + "xx", longest[:maxBytes-1] + "é"} {
		if validAgentSocketPath(path) {
			t.Fatalf("accepted invalid socket path %q", path)
		}
		if l, err := listenAgentSocket(path); err == nil {
			_ = l.Close()
			t.Fatalf("listened on invalid socket path %q", path)
		}
	}
	for _, path := range []string{"/tmp/app.sock", "app.sock", longest} {
		if !validAgentSocketPath(path) {
			t.Fatalf("rejected valid socket path %q", path)
		}
	}
	dir := t.TempDir()
	file, link := filepath.Join(dir, "file"), filepath.Join(dir, "link")
	if err := os.WriteFile(file, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(file, link); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{file, link} {
		if err := checkAgentSocket(path); err == nil {
			t.Fatalf("accepted non-socket %q", path)
		}
		if l, err := listenAgentSocket(path); err == nil {
			_ = l.Close()
			t.Fatalf("replaced non-socket %q", path)
		}
		data, err := os.ReadFile(path)
		if err != nil || string(data) != "keep" {
			t.Fatalf("changed existing path %q: %q, %v", path, data, err)
		}
	}
}

func TestAgentUnixSocketPeerCredentials(t *testing.T) {
	t.Parallel()
	a, b := net.Pipe()
	defer func() { _ = a.Close() }()
	defer func() { _ = b.Close() }()
	if agentPeerAllowed(a) {
		t.Fatal("accepted a connection without kernel credentials")
	}
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = unix.Close(fds[1]) }()
	file := os.NewFile(uintptr(fds[0]), "agent")
	defer func() { _ = file.Close() }()
	conn, err := net.FileConn(file)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	if !agentPeerAllowed(conn) {
		t.Fatal("rejected a same-user Unix peer")
	}
	if err := verifyPeerUID(conn.(*net.UnixConn), os.Getuid()+1); err == nil {
		t.Fatal("accepted a mismatched peer UID")
	}
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	if agentPeerAllowed(conn) {
		t.Fatal("accepted a closed connection")
	}
}

func TestAgentUnixSocketEndToEnd(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	sockPath := filepath.Join(dir, "a.sock")

	app := newMockApp(false)
	defer app.stop()
	app.windows = []*mockWindow{newMockWindow(1, "main")}
	srv, err := Attach(app)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = srv.Close() }()

	if err := srv.Start("unix:" + sockPath); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(sockPath)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("socket mode = %v, %v; want 0600", info, err)
	}
	conn, err := net.Dial("unix", sockPath)
	if err != nil {
		t.Fatal(err)
	}
	c := agent.NewClient(conn, conn)
	defer func() { _ = c.Close() }()
	res, err := c.Hello(agent.HelloParams{Client: "unix-e2e"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Protocol != agent.Protocol || len(res.Windows) != 1 {
		t.Fatalf("unexpected hello over unix socket: %+v", res)
	}
	obs, err := c.Observe(agent.ObserveParams{})
	if err != nil {
		t.Fatal(err)
	}
	if obs.Window != "main" || obs.Tree == nil {
		t.Fatalf("unexpected observe over unix socket: %+v", obs)
	}
}
