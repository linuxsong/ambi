//go:build unix

package ui

import (
	"fmt"
	"net"
	"os"
	"strings"
	"syscall"

	"github.com/linuxsong/ambi/internal/platform/singleinstance"
)

const ownerOnlySockets = true

func agentPeerAllowed(c net.Conn) bool {
	conn, ok := c.(*net.UnixConn)
	return ok && singleinstance.VerifyPeerUID(conn, os.Getuid()) == nil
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

func listenAgentSocket(path string) (net.Listener, error) {
	if !validAgentSocketPath(path) {
		return nil, fmt.Errorf("ui: invalid agent socket path %q", path)
	}
	if err := checkAgentSocket(path); err == nil {
		if err := os.Remove(path); err != nil {
			return nil, fmt.Errorf("ui: remove stale agent socket: %w", err)
		}
	} else if !os.IsNotExist(err) {
		return nil, fmt.Errorf("ui: agent socket: %w", err)
	}
	old := syscall.Umask(0o177)
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	syscall.Umask(old)
	if err != nil {
		return nil, fmt.Errorf("ui: agent socket: %w", err)
	}
	if err := checkAgentSocket(path); err != nil {
		l.SetUnlinkOnClose(false) // Do not unlink a replacement on failure.
		_ = l.Close()
		return nil, fmt.Errorf("ui: agent socket: %w", err)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		_ = l.Close()
		return nil, fmt.Errorf("ui: agent socket: %w", err)
	}
	return l, nil
}
