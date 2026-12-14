//go:build unix

package singleinstance

import (
	"errors"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"syscall"
	"testing"
	"time"
)

func TestProtocolPipe(t *testing.T) {
	server, client := net.Pipe()
	gotCh := make(chan ForwardPayload, 1)
	go serveConn(server, func(p ForwardPayload) {
		gotCh <- p
	})

	want := ForwardPayload{
		Arguments:        []string{"--open", "doc.txt"},
		WorkingDirectory: "/tmp/work",
		URL:              "myapp://open/42",
		ActivationToken:  "xdg-token-123",
	}
	if err := forwardConn(client, want); err != nil {
		t.Fatalf("forwardConn: %v", err)
	}
	select {
	case got := <-gotCh:
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("forwarded payload = %+v, want %+v", got, want)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for forwarded payload")
	}
}

func TestAcquireAndForward(t *testing.T) {
	dir, err := os.MkdirTemp("", "s")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	gotCh := make(chan ForwardPayload, 2)
	lock, forwarded, err := acquireInDir(dir, "com.example.testapp", ForwardPayload{Arguments: []string{"primary"}}, func(p ForwardPayload) {
		gotCh <- p
	})
	if err != nil || forwarded || lock == nil {
		t.Fatalf("primary acquire: lock=%v forwarded=%v err=%v", lock, forwarded, err)
	}
	defer lock.Close()

	want := ForwardPayload{
		Arguments:        []string{"--open", "doc.txt"},
		WorkingDirectory: "/tmp/work",
		URL:              "myapp://open/42",
		ActivationToken:  "xdg-token-123",
	}
	lock2, forwarded2, err := acquireInDir(dir, "com.example.testapp", want, nil)
	if errors.Is(err, syscall.EPERM) {
		if os.Getenv("AMBI_REQUIRE_SOCKETS") == "1" {
			t.Fatalf("live unix socket connect blocked while AMBI_REQUIRE_SOCKETS=1: %v", err)
		}
		t.Logf("sandbox blocked unix socket connect (%v); verifying lock release instead", err)
		if err := lock.Close(); err != nil {
			t.Fatalf("close lock: %v", err)
		}
		lock3, forwarded3, err3 := acquireInDir(dir, "com.example.testapp", ForwardPayload{}, nil)
		if err3 != nil || forwarded3 || lock3 == nil {
			t.Fatalf("re-acquire after close: lock=%v forwarded=%v err=%v", lock3, forwarded3, err3)
		}
		_ = lock3.Close()
		t.Skip("live unix socket connect blocked by sandbox (EPERM)")
	}
	if err != nil || !forwarded2 || lock2 != nil {
		t.Fatalf("secondary acquire: lock=%v forwarded=%v err=%v", lock2, forwarded2, err)
	}

	select {
	case got := <-gotCh:
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("forwarded payload = %+v, want %+v", got, want)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for forwarded payload")
	}

	if err := lock.Close(); err != nil {
		t.Fatalf("close lock: %v", err)
	}

	// Verify flock lock file is preserved across Close (eliminating inode unlink race),
	// while the socket file is removed.
	key, _ := sanitizeKey("com.example.testapp")
	lockPath := filepath.Join(dir, "si-"+key+".lock")
	if _, err := os.Stat(lockPath); err != nil {
		t.Fatalf("lock file removed after Close (flock inode race): %v", err)
	}
	if ulock, ok := lock.(*unixLock); ok && ulock.sockPath != "" {
		if _, err := os.Stat(ulock.sockPath); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("socket file still exists after Close: %v", err)
		}
	}

	// After the primary releases the lock, a new instance can acquire it.
	lock3, forwarded3, err := acquireInDir(dir, "com.example.testapp", ForwardPayload{}, nil)
	if err != nil || forwarded3 || lock3 == nil {
		t.Fatalf("re-acquire after close: lock=%v forwarded=%v err=%v", lock3, forwarded3, err)
	}
	_ = lock3.Close()
}

func TestUnixPrivateRuntimeDirAndSymlinkRejection(t *testing.T) {
	// Symlink directory must be rejected.
	parent := t.TempDir()
	realDir := filepath.Join(parent, "real")
	if err := os.Mkdir(realDir, 0o700); err != nil {
		t.Fatal(err)
	}
	linkDir := filepath.Join(parent, "link")
	if err := os.Symlink(realDir, linkDir); err != nil {
		t.Fatal(err)
	}
	if _, _, err := acquireInDir(linkDir, "com.example.symlink", ForwardPayload{}, nil); err == nil {
		t.Fatal("expected acquireInDir to reject symlink runtime dir")
	}

	// Over-permissive owned dir gets tightened to 0700 or rejected safely.
	permDir := filepath.Join(parent, "perm")
	if err := os.Mkdir(permDir, 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.Chmod(permDir, 0o755)
	if err := validateOrCreatePrivateDir(permDir); err != nil {
		t.Fatalf("validateOrCreatePrivateDir on owned 0755 dir: %v", err)
	}
	fi, err := os.Stat(permDir)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o700 {
		t.Fatalf("directory perm = %#o, want 0o700", fi.Mode().Perm())
	}

	// Fallback runtimeDir when XDG_RUNTIME_DIR is empty isolates under UID-owned 0700 dir.
	t.Setenv("XDG_RUNTIME_DIR", "")
	rt, err := runtimeDir()
	if err != nil {
		t.Fatalf("runtimeDir fallback: %v", err)
	}
	rtInfo, err := os.Lstat(rt)
	if err != nil {
		t.Fatal(err)
	}
	if rtInfo.Mode()&os.ModeSymlink != 0 || !rtInfo.IsDir() || rtInfo.Mode().Perm() != 0o700 {
		t.Fatalf("fallback runtimeDir mode = %v, want non-symlink 0700 dir", rtInfo.Mode())
	}

	// Verify peer UID check on live Unix socket when permitted by environment.
	sockDir, err := os.MkdirTemp("/tmp", "si-p")
	if err != nil {
		sockDir, err = os.MkdirTemp("", "si-p")
		if err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() { _ = os.RemoveAll(sockDir) })
	sockPath := filepath.Join(sockDir, "peer.sock")
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	peerErrCh := make(chan error, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			peerErrCh <- err
			return
		}
		defer conn.Close()
		peerErrCh <- verifyPeerUID(conn)
	}()
	client, err := net.DialTimeout("unix", sockPath, time.Second)
	if errors.Is(err, syscall.EPERM) && os.Getenv("AMBI_REQUIRE_SOCKETS") != "1" {
		t.Skip("live unix socket connect blocked by sandbox (EPERM)")
	}
	if err != nil {
		t.Fatalf("dial peer socket: %v", err)
	}
	_ = client.Close()
	if perr := <-peerErrCh; perr != nil {
		t.Fatalf("verifyPeerUID failed for same-UID peer: %v", perr)
	}
}

func TestAcquireCleansStaleSocketAndRejectsEmptyID(t *testing.T) {
	if _, _, err := Acquire("   ", ForwardPayload{}, nil); err == nil {
		t.Fatal("expected error for empty app ID")
	}
	dir := t.TempDir()
	key, err := sanitizeKey("com.example.stale")
	if err != nil {
		t.Fatal(err)
	}
	staleSock := filepath.Join(dir, "si-"+key+".sock")
	if err := os.WriteFile(staleSock, []byte("stale"), 0o600); err != nil {
		t.Fatal(err)
	}
	lock, forwarded, err := acquireInDir(dir, "com.example.stale", ForwardPayload{}, nil)
	if err != nil || forwarded || lock == nil {
		t.Fatalf("stale socket acquire: lock=%v forwarded=%v err=%v", lock, forwarded, err)
	}
	_ = lock.Close()
}
