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
	for _, path := range []string{"", "/", "/tmp/foo/", "@foo", "\x00foo", "a\x00b", longest + "x", longest + "xx", longest[:maxBytes-1] + "é"} {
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
	if peerCredSupported {
		if !agentPeerAllowed(conn) {
			t.Fatal("rejected a same-user Unix peer")
		}
	} else if agentPeerAllowed(conn) {
		t.Fatal("accepted peer when peer credentials are unsupported")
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
	dir, err := os.MkdirTemp("/tmp", "as-") //nolint:usetesting // t.TempDir() can exceed macOS sun_path limit
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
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

	err = srv.Start("unix:" + sockPath)
	if !peerCredSupported {
		if err == nil || !strings.Contains(err.Error(), "unsupported") {
			t.Fatalf("expected unsupported peercred error, got %v", err)
		}
		return
	}
	if err != nil {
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

	// Private-dir listener must not unlink a replacement file on Close.
	privReplace := filepath.Join(dir, "priv-replace.sock")
	pln, err := listenAgentSocket(privReplace)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(privReplace); err != nil {
		_ = pln.Close()
		t.Fatal(err)
	}
	if err := os.WriteFile(privReplace, []byte("keep-priv"), 0o600); err != nil {
		_ = pln.Close()
		t.Fatal(err)
	}
	if err := pln.Close(); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(privReplace); err != nil || string(data) != "keep-priv" {
		t.Fatalf("private-dir Close disturbed replacement file: %q, %v", data, err)
	}
}

func TestAgentUnixSocketSharedDirAndConcurrentStart(t *testing.T) {
	t.Parallel()
	if !peerCredSupported {
		t.Skip("peer credentials unsupported on this unix target")
	}
	dir, err := os.MkdirTemp("/tmp", "as-") //nolint:usetesting // t.TempDir() exceeds macOS sun_path limit with nested private socket subdir
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if isOwnerPrivateDir(dir) {
		t.Fatal("expected 0755 directory to take shared tmpDir+link path")
	}

	// World-writable directory without sticky bit must be rejected BEFORE removeStaleAgentSocket.
	unsafeDir := filepath.Join(dir, "unsafe")
	if err := os.Mkdir(unsafeDir, 0o777); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(unsafeDir, 0o777); err != nil {
		t.Fatal(err)
	}
	unsafeTarget := filepath.Join(unsafeDir, "u.sock")
	if err := os.WriteFile(unsafeTarget, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if ln, err := listenAgentSocket(unsafeTarget); err == nil {
		_ = ln.Close()
		t.Fatal("accepted non-sticky world-writable directory")
	} else if !strings.Contains(err.Error(), "writable without sticky protection") {
		t.Fatalf("expected dir validation before stale probe, got %v", err)
	}
	if data, err := os.ReadFile(unsafeTarget); err != nil || string(data) != "keep" {
		t.Fatalf("unsafe dir file touched: %q, %v", data, err)
	}

	// Symlink to unsafe dir is rejected; owner symlink to 0755 dir is accepted.
	unsafeLink := filepath.Join(dir, "unsafe-link")
	if err := os.Symlink(unsafeDir, unsafeLink); err != nil {
		t.Fatal(err)
	}
	if err := validateSharedSocketDir(unsafeLink); err == nil {
		t.Fatal("accepted symlink to non-sticky world-writable directory")
	}
	goodDir := filepath.Join(dir, "good")
	if err := os.Mkdir(goodDir, 0o755); err != nil {
		t.Fatal(err)
	}
	goodLink := filepath.Join(dir, "good-link")
	if err := os.Symlink(goodDir, goodLink); err != nil {
		t.Fatal(err)
	}
	if err := validateSharedSocketDir(goodLink); err != nil {
		t.Fatalf("rejected owner symlink to 0755 directory: %v", err)
	}
	if err := validateSharedSocketDir(""); err == nil {
		t.Fatal("accepted empty shared socket directory")
	}
	if isOwnerPrivateDir("") {
		t.Fatal("accepted empty private socket directory")
	}

	// Lexical .. path is cleaned so parent directory matches the target directory.
	dotPath := filepath.Join(unsafeDir, "..", "dot.sock")
	dotClean := filepath.Clean(dotPath)
	dln, err := listenAgentSocket(dotPath)
	if err != nil {
		t.Fatalf("cleaned .. path failed: %v", err)
	}
	if dln.Addr().String() != dotClean {
		_ = dln.Close()
		t.Fatalf("dot path Addr() = %q, want %q", dln.Addr().String(), dotClean)
	}
	_ = dln.Close()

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

	// os.Link must never overwrite an existing regular file.
	existing := filepath.Join(dir, "existing")
	if err := os.WriteFile(existing, []byte("untouched"), 0o600); err != nil {
		t.Fatal(err)
	}
	if ln, err := listenViaPrivateTempDir(dir, existing); err == nil {
		_ = ln.Close()
		t.Fatal("listenViaPrivateTempDir overwrote an existing regular file")
	}
	if data, err := os.ReadFile(existing); err != nil || string(data) != "untouched" {
		t.Fatalf("existing regular file mutated: %q, %v", data, err)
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

	// Two independent Server instances racing on the same socket path: exactly one wins
	// and remains dialable.
	app1, app2 := newMockApp(false), newMockApp(false)
	defer app1.stop()
	defer app2.stop()
	app1.windows = []*mockWindow{newMockWindow(1, "w1")}
	app2.windows = []*mockWindow{newMockWindow(2, "w2")}
	srv1, err := Attach(app1)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = srv1.Close() }()
	srv2, err := Attach(app2)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = srv2.Close() }()
	racePath := filepath.Join(dir, "c.sock")
	var (
		wg  sync.WaitGroup
		okN atomic.Int32
	)
	start := make(chan struct{})
	for _, s := range []*Server{srv1, srv2} {
		wg.Go(func() {
			<-start
			if err := s.Start("unix:" + racePath); err == nil {
				okN.Add(1)
			}
		})
	}
	close(start)
	wg.Wait()
	if okN.Load() != 1 {
		t.Fatalf("two-server concurrent Start succeeded %d times, want 1", okN.Load())
	}
	c, err := net.Dial("unix", racePath)
	if err != nil {
		t.Fatalf("winning listener not dialable: %v", err)
	}
	_ = c.Close()

	// Single-server concurrent Start calls: exactly one succeeds.
	app3 := newMockApp(false)
	defer app3.stop()
	srv3, err := Attach(app3)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = srv3.Close() }()
	singlePath := filepath.Join(dir, "one.sock")
	okN.Store(0)
	start2 := make(chan struct{})
	for range 2 {
		wg.Go(func() {
			<-start2
			if err := srv3.Start("unix:" + singlePath); err == nil {
				okN.Add(1)
			}
		})
	}
	close(start2)
	wg.Wait()
	if okN.Load() != 1 {
		t.Fatalf("single-server concurrent Start succeeded %d times, want 1", okN.Load())
	}
}
