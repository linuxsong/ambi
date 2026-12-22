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
		if err := l.UnixListener.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
			l.closeErr = err
		}
		if err := removeIfSameSocket(l.path, l.info); err != nil {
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
	// Keep room for the trailing NUL, require a filesystem address, and reject trailing slashes.
	return path != "" && path[0] != '@' && path[len(path)-1] != '/' &&
		!strings.ContainsRune(path, 0) && len(path) < len(syscall.RawSockaddrUnix{}.Path)
}

func statOwnedSocket(path string) (os.FileInfo, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if info.Mode()&os.ModeSocket == 0 || !ok || int(st.Uid) != os.Getuid() {
		return nil, fmt.Errorf("%q is not a socket owned by the current user", path)
	}
	return info, nil
}

func checkAgentSocket(path string) error {
	_, err := statOwnedSocket(path)
	return err
}

func isTrustedDirOwner(info os.FileInfo) bool {
	uid := os.Getuid()
	st, ok := info.Sys().(*syscall.Stat_t)
	return ok && uid >= 0 && (st.Uid == uint32(uid) || st.Uid == 0)
}

func isOwnerPrivateDir(dir string) bool {
	if dir == "" {
		return false
	}
	dir = filepath.Clean(dir)
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return false
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	return ok && int(st.Uid) == os.Getuid() && info.Mode().Perm()&0o077 == 0
}

func validateSharedSocketDir(dir string) error {
	if dir == "" {
		return errors.New("agentserver: socket parent directory is empty")
	}
	dir = filepath.Clean(dir)
	linfo, err := os.Lstat(dir)
	if err != nil {
		return fmt.Errorf("agentserver: socket parent directory %q: %w", dir, err)
	}
	info := linfo
	if linfo.Mode()&os.ModeSymlink != 0 {
		if !isTrustedDirOwner(linfo) {
			return fmt.Errorf("agentserver: socket parent symlink %q is owned by an untrusted user", dir)
		}
		info, err = os.Stat(dir)
		if err != nil {
			return fmt.Errorf("agentserver: socket parent directory %q: %w", dir, err)
		}
	}
	if !info.IsDir() {
		return fmt.Errorf("agentserver: socket parent %q is not a directory", dir)
	}
	if !isTrustedDirOwner(info) {
		return fmt.Errorf("agentserver: shared socket directory %q is owned by an untrusted user", dir)
	}
	if info.Mode().Perm()&0o022 != 0 && info.Mode()&os.ModeSticky == 0 {
		return fmt.Errorf("agentserver: shared socket directory %q is writable without sticky protection", dir)
	}
	return nil
}

func removeStaleAgentSocket(path string) error {
	staleInfo, err := statOwnedSocket(path)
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
	if errors.Is(dialErr, os.ErrNotExist) || errors.Is(dialErr, syscall.ENOENT) {
		return nil
	}
	// Fail closed on ambiguous errors (timeout, EACCES, EMFILE, etc.).
	if !errors.Is(dialErr, syscall.ECONNREFUSED) {
		return fmt.Errorf("agentserver: probe existing agent socket %q: %w", path, dialErr)
	}
	if err := removeIfSameSocket(path, staleInfo); err != nil {
		return fmt.Errorf("agentserver: remove stale agent socket: %w", err)
	}
	return nil
}

func listenInPrivateDir(path string) (net.Listener, error) {
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		return nil, fmt.Errorf("agentserver: agent socket: %w", err)
	}
	l.SetUnlinkOnClose(false)
	info, err := statOwnedSocket(path)
	if err != nil {
		_ = l.Close()
		return nil, fmt.Errorf("agentserver: agent socket: %w", err)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		_ = removeIfSameSocket(path, info)
		_ = l.Close()
		return nil, fmt.Errorf("agentserver: agent socket: %w", err)
	}
	return &unlinkUnixListener{UnixListener: l, path: path, info: info}, nil
}

func verifyPublishedSocket(path string, tmpInfo os.FileInfo) error {
	cur, err := os.Lstat(path)
	if err != nil {
		return fmt.Errorf("agentserver: agent socket: %w", err)
	}
	st, ok := cur.Sys().(*syscall.Stat_t)
	if !ok || cur.Mode()&os.ModeSocket == 0 || !os.SameFile(tmpInfo, cur) || int(st.Uid) != os.Getuid() {
		return fmt.Errorf("agentserver: published socket %q does not match expected inode", path)
	}
	return nil
}

func listenViaPrivateTempDir(dir, path string) (net.Listener, error) {
	if err := validateSharedSocketDir(dir); err != nil {
		return nil, err
	}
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
	if err := os.Chmod(tmpDir, 0o700); err != nil {
		return nil, fmt.Errorf("agentserver: chmod private socket dir: %w", err)
	}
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
	// os.Link fails atomically with EEXIST rather than overwriting an existing file or socket.
	if err := os.Link(tmpSock, path); err != nil {
		_ = l.Close()
		return nil, fmt.Errorf("agentserver: publish agent socket: %w", err)
	}
	if err := os.Remove(tmpSock); err != nil {
		_ = l.Close()
		_ = removeIfSameSocket(path, tmpInfo)
		return nil, fmt.Errorf("agentserver: unlink temporary socket: %w", err)
	}
	if err := os.Remove(tmpDir); err != nil {
		_ = l.Close()
		_ = removeIfSameSocket(path, tmpInfo)
		return nil, fmt.Errorf("agentserver: remove temporary socket dir: %w", err)
	}
	cleanupDir = false
	if err := verifyPublishedSocket(path, tmpInfo); err != nil {
		_ = removeIfSameSocket(path, tmpInfo)
		_ = l.Close()
		return nil, err
	}
	return &unlinkUnixListener{UnixListener: l, path: path, info: tmpInfo}, nil
}

func removeIfSameSocket(path string, want os.FileInfo) error {
	cur, err := os.Lstat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	if cur.Mode()&os.ModeSocket == 0 || !os.SameFile(want, cur) {
		return nil
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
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
	path = filepath.Clean(path)
	if !validAgentSocketPath(path) {
		return nil, fmt.Errorf("agentserver: invalid agent socket path %q", path)
	}
	dir := filepath.Dir(path)
	if isOwnerPrivateDir(dir) {
		if err := removeStaleAgentSocket(path); err != nil {
			return nil, err
		}
		return listenInPrivateDir(path)
	}
	if err := validateSharedSocketDir(dir); err != nil {
		return nil, err
	}
	if err := removeStaleAgentSocket(path); err != nil {
		return nil, err
	}
	return listenViaPrivateTempDir(dir, path)
}
