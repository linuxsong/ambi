//go:build unix && !js

package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
)

const staleSocketProbeTimeout = 50 * time.Millisecond

type unlinkAgentListener struct {
	*net.UnixListener
	path      string
	info      os.FileInfo
	closeOnce sync.Once
	closeErr  error
}

func (l *unlinkAgentListener) Addr() net.Addr {
	return &net.UnixAddr{Name: l.path, Net: "unix"}
}

func (l *unlinkAgentListener) Close() error {
	l.closeOnce.Do(func() {
		if err := l.UnixListener.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
			l.closeErr = err
		}
		if err := removeIfSameAgentSocket(l.path, l.info); err != nil {
			l.closeErr = errors.Join(l.closeErr, err)
		}
	})
	return l.closeErr
}

func validAgentSocketPath(path string) bool {
	return path != "" && path[0] != '@' && path[len(path)-1] != '/' &&
		!strings.ContainsRune(path, 0) && len(path) < len(syscall.RawSockaddrUnix{}.Path)
}

func statOwnedAgentSocket(path string) (os.FileInfo, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if info.Mode()&os.ModeSocket == 0 || !ok || int(st.Uid) != os.Getuid() {
		return nil, fmt.Errorf("ambi-web: %q is not a socket owned by the current user", path)
	}
	return info, nil
}

func isTrustedAgentDirOwner(info os.FileInfo) bool {
	uid := os.Getuid()
	st, ok := info.Sys().(*syscall.Stat_t)
	return ok && uid >= 0 && (st.Uid == uint32(uid) || st.Uid == 0)
}

func isOwnerPrivateAgentDir(dir string) bool {
	info, err := os.Lstat(filepath.Clean(dir))
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return false
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	return ok && int(st.Uid) == os.Getuid() && info.Mode().Perm()&0o077 == 0
}

func validateSharedAgentSocketDir(dir string) error {
	dir = filepath.Clean(dir)
	linfo, err := os.Lstat(dir)
	if err != nil {
		return fmt.Errorf("ambi-web: -agent-socket parent directory unavailable: %s", dir)
	}
	info := linfo
	if linfo.Mode()&os.ModeSymlink != 0 {
		if !isTrustedAgentDirOwner(linfo) {
			return fmt.Errorf("ambi-web: socket parent symlink %q is owned by an untrusted user", dir)
		}
		info, err = os.Stat(dir)
		if err != nil {
			return fmt.Errorf("ambi-web: -agent-socket parent directory unavailable: %s", dir)
		}
	}
	if !info.IsDir() {
		return fmt.Errorf("ambi-web: -agent-socket parent %q is not a directory", dir)
	}
	if !isTrustedAgentDirOwner(info) {
		return fmt.Errorf("ambi-web: shared socket directory %q is owned by an untrusted user", dir)
	}
	if info.Mode().Perm()&0o022 != 0 && info.Mode()&os.ModeSticky == 0 {
		return fmt.Errorf("ambi-web: shared socket directory %q is writable without sticky protection", dir)
	}
	return nil
}

func removeIfSameAgentSocket(path string, want os.FileInfo) error {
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

func removeStaleAgentSocket(path string) error {
	staleInfo, err := statOwnedAgentSocket(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	dialer := net.Dialer{Timeout: staleSocketProbeTimeout}
	probe, dErr := dialer.DialContext(context.Background(), "unix", path)
	if dErr == nil {
		_ = probe.Close()
		return fmt.Errorf("ambi-web: -agent-socket already in use: %s", path)
	}
	if errors.Is(dErr, os.ErrNotExist) || errors.Is(dErr, syscall.ENOENT) {
		return nil
	}
	// Fail closed on ambiguous errors; only unlink owned sockets confirmed ECONNREFUSED.
	if !errors.Is(dErr, syscall.ECONNREFUSED) {
		return fmt.Errorf("ambi-web: probe existing socket %s: %w", path, dErr)
	}
	return removeIfSameAgentSocket(path, staleInfo)
}

func listenAgentInPrivateDir(path string) (net.Listener, error) {
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		return nil, fmt.Errorf("ambi-web: listen unix %s: %w", path, err)
	}
	l.SetUnlinkOnClose(false)
	info, err := statOwnedAgentSocket(path)
	if err != nil {
		_ = l.Close()
		return nil, err
	}
	if err := os.Chmod(path, 0o600); err != nil {
		_ = removeIfSameAgentSocket(path, info)
		_ = l.Close()
		return nil, fmt.Errorf("ambi-web: chmod socket %s: %w", path, err)
	}
	return &unlinkAgentListener{UnixListener: l, path: path, info: info}, nil
}

func listenAgentViaPrivateTempDir(dir, path string) (net.Listener, error) {
	tmpDir, err := os.MkdirTemp(dir, ".a")
	if err != nil {
		return nil, fmt.Errorf("ambi-web: create private socket dir: %w", err)
	}
	cleanupDir := true
	defer func() {
		if cleanupDir {
			_ = os.RemoveAll(tmpDir)
		}
	}()
	if err := os.Chmod(tmpDir, 0o700); err != nil {
		return nil, fmt.Errorf("ambi-web: chmod private socket dir: %w", err)
	}
	tmpSock := filepath.Join(tmpDir, "s")
	if !validAgentSocketPath(tmpSock) {
		return nil, fmt.Errorf("ambi-web: temporary socket path %q exceeds platform limit", tmpSock)
	}
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: tmpSock, Net: "unix"})
	if err != nil {
		return nil, fmt.Errorf("ambi-web: listen unix %s: %w", tmpSock, err)
	}
	l.SetUnlinkOnClose(false)
	if err := os.Chmod(tmpSock, 0o600); err != nil {
		_ = l.Close()
		return nil, fmt.Errorf("ambi-web: chmod socket %s: %w", tmpSock, err)
	}
	tmpInfo, err := os.Lstat(tmpSock)
	if err != nil {
		_ = l.Close()
		return nil, fmt.Errorf("ambi-web: stat socket %s: %w", tmpSock, err)
	}
	// os.Link fails atomically with EEXIST instead of exposing a race window on chmod.
	if err := os.Link(tmpSock, path); err != nil {
		_ = l.Close()
		return nil, fmt.Errorf("ambi-web: publish socket %s: %w", path, err)
	}
	if err := os.Remove(tmpSock); err != nil {
		_ = l.Close()
		_ = removeIfSameAgentSocket(path, tmpInfo)
		return nil, fmt.Errorf("ambi-web: unlink temp socket: %w", err)
	}
	if err := os.Remove(tmpDir); err != nil {
		_ = l.Close()
		_ = removeIfSameAgentSocket(path, tmpInfo)
		return nil, fmt.Errorf("ambi-web: remove temp socket dir: %w", err)
	}
	cleanupDir = false
	cur, err := os.Lstat(path)
	if err != nil {
		_ = removeIfSameAgentSocket(path, tmpInfo)
		_ = l.Close()
		return nil, fmt.Errorf("ambi-web: stat published socket %q: %w", path, err)
	}
	st, ok := cur.Sys().(*syscall.Stat_t)
	if !ok || cur.Mode()&os.ModeSocket == 0 || !os.SameFile(tmpInfo, cur) || int(st.Uid) != os.Getuid() {
		_ = removeIfSameAgentSocket(path, tmpInfo)
		_ = l.Close()
		return nil, fmt.Errorf("ambi-web: published socket %q does not match expected inode", path)
	}
	return &unlinkAgentListener{UnixListener: l, path: path, info: tmpInfo}, nil
}

func listenAgentSocket(socketPath string) (net.Listener, func(), error) {
	if socketPath == "" {
		return nil, nil, errors.New("ambi-web: empty -agent-socket path")
	}
	absPath, err := filepath.Abs(socketPath)
	if err != nil {
		return nil, nil, fmt.Errorf("ambi-web: resolve -agent-socket: %w", err)
	}
	absPath = filepath.Clean(absPath)
	if !validAgentSocketPath(absPath) {
		return nil, nil, fmt.Errorf("ambi-web: invalid -agent-socket path %q", absPath)
	}
	dir := filepath.Dir(absPath)
	var ln net.Listener
	if isOwnerPrivateAgentDir(dir) {
		if err := removeStaleAgentSocket(absPath); err != nil {
			return nil, nil, err
		}
		ln, err = listenAgentInPrivateDir(absPath)
	} else {
		if err := validateSharedAgentSocketDir(dir); err != nil {
			return nil, nil, err
		}
		if err := removeStaleAgentSocket(absPath); err != nil {
			return nil, nil, err
		}
		ln, err = listenAgentViaPrivateTempDir(dir, absPath)
	}
	if err != nil {
		return nil, nil, err
	}
	return ln, func() { _ = ln.Close() }, nil
}
