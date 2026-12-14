//go:build unix

package ui

import (
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/linuxsong/ambi/internal/platform/singleinstance"
	"golang.org/x/sys/unix"
)

func TestAgentUnixSocketPath(t *testing.T) {
	maxBytes := len(syscall.RawSockaddrUnix{}.Path) - 1
	longest := "/tmp/" + strings.Repeat("x", maxBytes-5)
	for _, path := range []string{"", "@foo", "\x00foo", "a\x00b", longest + "x", longest + "xx", longest[:maxBytes-1] + "é"} {
		if validAgentSocketPath(path) {
			t.Fatalf("accepted invalid socket path %q", path)
		}
		if l, err := listenAgentSocket(path); err == nil {
			l.Close()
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
	must(t, os.WriteFile(file, []byte("keep"), 0o600))
	must(t, os.Symlink(file, link))
	for _, path := range []string{file, link} {
		if err := checkAgentSocket(path); err == nil {
			t.Fatalf("accepted non-socket %q", path)
		}
		if l, err := listenAgentSocket(path); err == nil {
			l.Close()
			t.Fatalf("replaced non-socket %q", path)
		}
		data, err := os.ReadFile(path)
		if err != nil || string(data) != "keep" {
			t.Fatalf("changed existing path %q: %q, %v", path, data, err)
		}
	}
}

func TestAgentUnixSocketPeerCredentials(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	if agentPeerAllowed(a) {
		t.Fatal("accepted a connection without kernel credentials")
	}
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM, 0)
	must(t, err)
	defer unix.Close(fds[1])
	file := os.NewFile(uintptr(fds[0]), "agent")
	defer file.Close()
	conn, err := net.FileConn(file)
	must(t, err)
	defer conn.Close()
	if !agentPeerAllowed(conn) {
		t.Fatal("rejected a same-user Unix peer")
	}
	if err := singleinstance.VerifyPeerUID(conn.(*net.UnixConn), os.Getuid()+1); err == nil {
		t.Fatal("accepted a mismatched peer UID")
	}
	must(t, conn.Close())
	if agentPeerAllowed(conn) {
		t.Fatal("accepted a closed connection")
	}
}
