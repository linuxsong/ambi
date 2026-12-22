//go:build unix

package agentserver

import (
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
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
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if !isOwnerPrivateDir(dir) {
		t.Fatal("expected 0700 directory to take owner-private bind path")
	}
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
	// Active socket must not be overwritten.
	if l2, err := listenAgentSocket(sockPath); err == nil {
		_ = l2.Close()
		t.Fatal("listenAgentSocket overwrote an active listener")
	} else if !strings.Contains(err.Error(), "already active") {
		t.Fatalf("unexpected active socket error: %v", err)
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

func TestAgentUnixSocketSharedDirAndConcurrentStart(t *testing.T) {
	t.Parallel()
	dir, err := os.MkdirTemp("/tmp", "as-") //nolint:usetesting // t.TempDir() exceeds macOS sun_path limit with nested private socket subdir
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if isOwnerPrivateDir(dir) {
		t.Fatal("expected 0755 directory to take shared tmpDir+rename path")
	}

	// Normal shared-dir bind: Addr() returns final path, mode is 0600, Close unlinks.
	sockPath := filepath.Join(dir, "s.sock")
	ln, err := listenAgentSocket(sockPath)
	if err != nil {
		t.Fatal(err)
	}
	if got := ln.Addr().String(); got != sockPath {
		_ = ln.Close()
		t.Fatalf("listener Addr() = %q, want %q", got, sockPath)
	}
	if info, err := os.Lstat(sockPath); err != nil || info.Mode().Perm() != 0o600 {
		_ = ln.Close()
		t.Fatalf("shared-dir socket mode = %v, %v; want 0600", info, err)
	}
	conn, err := net.Dial("unix", sockPath)
	if err != nil {
		_ = ln.Close()
		t.Fatal(err)
	}
	_ = conn.Close()
	if err := ln.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(sockPath); !os.IsNotExist(err) {
		t.Fatalf("expected socket unlinked on Close, got %v", err)
	}

	// Replacing path before Close must not delete the replacement file.
	replacePath := filepath.Join(dir, "r.sock")
	ln2, err := listenAgentSocket(replacePath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(replacePath); err != nil {
		_ = ln2.Close()
		t.Fatal(err)
	}
	if err := os.WriteFile(replacePath, []byte("new-owner"), 0o600); err != nil {
		_ = ln2.Close()
		t.Fatal(err)
	}
	if err := ln2.Close(); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(replacePath); err != nil || string(data) != "new-owner" {
		t.Fatalf("Close disturbed replacement file: %q, %v", data, err)
	}

	// Concurrent Start calls: exactly one succeeds.
	app := newMockApp(false)
	defer app.stop()
	srv, err := Attach(app)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = srv.Close() }()
	racePath := filepath.Join(dir, "c.sock")
	var (
		wg  sync.WaitGroup
		okN atomic.Int32
	)
	start := make(chan struct{})
	for range 2 {
		wg.Go(func() {
			<-start
			if err := srv.Start("unix:" + racePath); err == nil {
				okN.Add(1)
			}
		})
	}
	close(start)
	wg.Wait()
	if okN.Load() != 1 {
		t.Fatalf("concurrent Start succeeded %d times, want 1", okN.Load())
	}
}
