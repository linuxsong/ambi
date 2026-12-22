//go:build unix

package agentserver

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"
)

const activeSocketProbeTimeout = 50 * time.Millisecond

type unlinkUnixListener struct {
	*net.UnixListener
	path      string
	info      os.FileInfo
	closeOnce sync.Once
	closeErr  error
}

func (l *unlinkUnixListener) Addr() net.Addr {
	return &net.UnixAddr{Name: l.path, Net: "unix"}
}

func (l *unlinkUnixListener) Close() error {
	l.closeOnce.Do(func() {
		l.closeErr = l.UnixListener.Close()
		cur, err := os.Lstat(l.path)
		if err != nil || cur.Mode()&os.ModeSocket == 0 || !os.SameFile(l.info, cur) {
			return
		}
		if err := os.Remove(l.path); err != nil && !errors.Is(err, os.ErrNotExist) {
			l.closeErr = errors.Join(l.closeErr, err)
		}
	})
	return l.closeErr
}

func agentPeerAllowed(c net.Conn) bool {
	conn, ok := c.(*net.UnixConn)
	return ok && verifyPeerUID(conn, os.Getuid()) == nil
}

func verifyPeerUID(conn *net.UnixConn, wantUID int) error {
	raw, err := conn.SyscallConn()
	if err != nil {
		return err
	}
	var (
		uid     int
		credErr error
	)
	if err := raw.Control(func(fd uintptr) {
		uid, credErr = peerUIDFromFD(int(fd))
	}); err != nil {
		return err
	}
	if credErr != nil {
		return credErr
	}
	if uid != wantUID {
		return fmt.Errorf("agentserver: peer uid %d does not match %d", uid, wantUID)
	}
	return nil
}

func validAgentSocketPath(path string) bool {
	// Keep room for the trailing NUL and require a filesystem address.
	return path != "" && path[0] != '@' && !strings.ContainsRune(path, 0) && len(path) < len(syscall.RawSockaddrUnix{}.Path)
}

func checkAgentSocket(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if info.Mode()&os.ModeSocket == 0 || !ok || int(st.Uid) != os.Getuid() {
		return fmt.Errorf("%q is not a socket owned by the current user", path)
	}
	return nil
}

func isOwnerPrivateDir(dir string) bool {
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return false
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	return ok && int(st.Uid) == os.Getuid() && info.Mode().Perm()&0o077 == 0
}

func removeStaleAgentSocket(path string) error {
	err := checkAgentSocket(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("agentserver: agent socket: %w", err)
	}
	dialer := net.Dialer{Timeout: activeSocketProbeTimeout}
	conn, dialErr := dialer.DialContext(context.Background(), "unix", path)
	if dialErr == nil {
		_ = conn.Close()
		return fmt.Errorf("agentserver: agent socket %q is already active", path)
	}
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("agentserver: remove stale agent socket: %w", err)
	}
	return nil
}

func listenInPrivateDir(path string) (net.Listener, error) {
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		return nil, fmt.Errorf("agentserver: agent socket: %w", err)
	}
	if err := checkAgentSocket(path); err != nil {
		l.SetUnlinkOnClose(false) // Do not unlink a replacement on failure.
		_ = l.Close()
		return nil, fmt.Errorf("agentserver: agent socket: %w", err)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		_ = l.Close()
		return nil, fmt.Errorf("agentserver: agent socket: %w", err)
	}
	return l, nil
}

func listenViaPrivateTempDir(dir, path string) (net.Listener, error) {
	tmpDir, err := os.MkdirTemp(dir, ".a")
	if err != nil {
		return nil, fmt.Errorf("agentserver: create private socket dir: %w", err)
	}
	cleanupDir := true
	defer func() {
		if cleanupDir {
			_ = os.RemoveAll(tmpDir)
		}
	}()
	tmpSock := filepath.Join(tmpDir, "s")
	if !validAgentSocketPath(tmpSock) {
		return nil, fmt.Errorf("agentserver: temporary socket path %q exceeds platform limit", tmpSock)
	}
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: tmpSock, Net: "unix"})
	if err != nil {
		return nil, fmt.Errorf("agentserver: agent socket: %w", err)
	}
	l.SetUnlinkOnClose(false)
	if err := os.Chmod(tmpSock, 0o600); err != nil {
		_ = l.Close()
		return nil, fmt.Errorf("agentserver: agent socket: %w", err)
	}
	tmpInfo, err := os.Lstat(tmpSock)
	if err != nil {
		_ = l.Close()
		return nil, fmt.Errorf("agentserver: agent socket: %w", err)
	}
	if err := os.Rename(tmpSock, path); err != nil {
		_ = l.Close()
		return nil, fmt.Errorf("agentserver: publish agent socket: %w", err)
	}
	if err := os.Remove(tmpDir); err != nil {
		_ = l.Close()
		_ = removeIfSameSocket(path, tmpInfo)
		return nil, fmt.Errorf("agentserver: remove temporary socket dir: %w", err)
	}
	cleanupDir = false
	if err := checkAgentSocket(path); err != nil {
		_ = l.Close()
		return nil, fmt.Errorf("agentserver: agent socket: %w", err)
	}
	return &unlinkUnixListener{UnixListener: l, path: path, info: tmpInfo}, nil
}

func removeIfSameSocket(path string, want os.FileInfo) error {
	cur, err := os.Lstat(path)
	if err == nil && cur.Mode()&os.ModeSocket != 0 && os.SameFile(want, cur) {
		return os.Remove(path)
	}
	return nil
}

func listenAgentSocket(path string) (net.Listener, error) {
	if !peerCredSupported {
		return nil, fmt.Errorf("agentserver: peer credential check unsupported on %s", runtime.GOOS)
	}
	if !validAgentSocketPath(path) {
		return nil, fmt.Errorf("agentserver: invalid agent socket path %q", path)
	}
	if err := removeStaleAgentSocket(path); err != nil {
		return nil, err
	}
	dir := filepath.Dir(path)
	if isOwnerPrivateDir(dir) {
		return listenInPrivateDir(path)
	}
	return listenViaPrivateTempDir(dir, path)
}
