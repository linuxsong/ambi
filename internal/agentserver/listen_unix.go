//go:build unix

package agentserver

import (
	"fmt"
	"net"
	"os"
	"strings"
	"sync"
	"syscall"
)

// unixUmaskMu serializes process-wide umask changes around ListenUnix so
// concurrent Server.Start calls cannot race and expose a permissive socket mode.
var unixUmaskMu sync.Mutex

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

func listenUnixWithUmask(path string) (*net.UnixListener, error) {
	unixUmaskMu.Lock()
	defer unixUmaskMu.Unlock()
	old := syscall.Umask(0o177)
	defer syscall.Umask(old)
	return net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
}

func listenAgentSocket(path string) (net.Listener, error) {
	if !validAgentSocketPath(path) {
		return nil, fmt.Errorf("agentserver: invalid agent socket path %q", path)
	}
	if err := checkAgentSocket(path); err == nil {
		if err := os.Remove(path); err != nil {
			return nil, fmt.Errorf("agentserver: remove stale agent socket: %w", err)
		}
	} else if !os.IsNotExist(err) {
		return nil, fmt.Errorf("agentserver: agent socket: %w", err)
	}
	l, err := listenUnixWithUmask(path)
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
