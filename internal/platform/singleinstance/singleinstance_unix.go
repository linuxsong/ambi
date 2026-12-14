//go:build unix

package singleinstance

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"

	"golang.org/x/sys/unix"
)

// Keep the original fields for older peers. Only POSIX strings that JSON
// would repair need a second, byte-preserving representation.
type plainPayload ForwardPayload

type unixPayload struct {
	plainPayload
	ArgumentBytes  map[int][]byte `json:"argument_bytes,omitempty"`
	DirectoryBytes []byte         `json:"working_directory_bytes,omitempty"`
}

func (p ForwardPayload) MarshalJSON() ([]byte, error) {
	wire := unixPayload{plainPayload: plainPayload(p)}
	for i, arg := range p.Arguments {
		if !utf8.ValidString(arg) {
			if wire.ArgumentBytes == nil {
				wire.ArgumentBytes = make(map[int][]byte)
			}
			wire.ArgumentBytes[i] = []byte(arg)
		}
	}
	if !utf8.ValidString(p.WorkingDirectory) {
		wire.DirectoryBytes = []byte(p.WorkingDirectory)
	}
	return json.Marshal(wire)
}

func (p *ForwardPayload) UnmarshalJSON(data []byte) error {
	var wire unixPayload
	if err := json.Unmarshal(data, &wire); err != nil {
		return err
	}
	for i, arg := range wire.ArgumentBytes {
		if i < 0 || i >= len(wire.Arguments) {
			return fmt.Errorf("singleinstance: invalid argument index %d", i)
		}
		wire.Arguments[i] = string(arg)
	}
	if wire.DirectoryBytes != nil {
		wire.WorkingDirectory = string(wire.DirectoryBytes)
	}
	*p = ForwardPayload(wire.plainPayload)
	return nil
}

type unixLock struct {
	lockFile  *os.File
	sockPath  string
	ln        net.Listener
	closeOnce sync.Once
	wg        sync.WaitGroup
}

func (l *unixLock) Close() error {
	var err error
	l.closeOnce.Do(func() {
		if l.ln != nil {
			err = l.ln.Close()
		}
		l.wg.Wait()
		if l.sockPath != "" {
			_ = os.Remove(l.sockPath)
		}
		if l.lockFile != nil {
			// Do not remove the lock file after unlocking: unlinking creates a
			// classic flock inode race between waiting secondary instances.
			_ = syscall.Flock(int(l.lockFile.Fd()), syscall.LOCK_UN)
			_ = l.lockFile.Close()
		}
	})
	return err
}

func fallbackRuntimeDir() string {
	base := "/tmp"
	if resolved, err := filepath.EvalSymlinks(base); err == nil && resolved != "" {
		base = resolved
	} else if td := os.TempDir(); td != "" {
		base = td
	}
	return filepath.Join(base, fmt.Sprintf("ambi-si-%d", os.Getuid()))
}

// validateOrCreatePrivateDir ensures dir exists, is not a symlink, is owned by
// the current user, and is restricted to 0700 (no group/other access).
func validateOrCreatePrivateDir(dir string) error {
	if err := os.Mkdir(dir, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	fd, err := unix.Open(dir, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return fmt.Errorf("singleinstance: private dir %q: %w", dir, err)
	}
	defer func() { _ = unix.Close(fd) }()

	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFDIR {
		return fmt.Errorf("singleinstance: %q is not a directory", dir)
	}
	if int(st.Uid) != os.Getuid() {
		return fmt.Errorf("singleinstance: %q is owned by uid %d, want %d", dir, st.Uid, os.Getuid())
	}
	if st.Mode&0o077 != 0 {
		if err := unix.Fchmod(fd, 0o700); err != nil {
			return fmt.Errorf("singleinstance: chmod %q: %w", dir, err)
		}
		if err := unix.Fstat(fd, &st); err != nil {
			return err
		}
		if st.Mode&0o077 != 0 {
			return fmt.Errorf("singleinstance: %q retains unsafe permissions %#o", dir, st.Mode&0o777)
		}
	}
	return nil
}

// ensureAcquireDir accepts an already-private directory owned by the current
// user, or creates a UID-isolated 0700 subdirectory inside a shared temp dir
// (such as /tmp). Symlinks are rejected outright.
func ensureAcquireDir(dir string) (string, error) {
	fi, err := os.Lstat(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			if err := validateOrCreatePrivateDir(dir); err != nil {
				return "", err
			}
			return dir, nil
		}
		return "", err
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return "", fmt.Errorf("singleinstance: runtime dir %q must not be a symlink", dir)
	}
	if !fi.IsDir() {
		return "", fmt.Errorf("singleinstance: runtime dir %q is not a directory", dir)
	}
	if err := validateOrCreatePrivateDir(dir); err == nil {
		return dir, nil
	}
	// Shared directory (e.g. /tmp owned by root with sticky bit): isolate per UID.
	if fi.Mode()&os.ModeSticky != 0 || dir == "/tmp" {
		sub := filepath.Join(dir, fmt.Sprintf("ambi-si-%d", os.Getuid()))
		if err := validateOrCreatePrivateDir(sub); err != nil {
			return "", err
		}
		return sub, nil
	}
	return "", fmt.Errorf("singleinstance: unsafe runtime dir %q", dir)
}

func runtimeDir() (string, error) {
	if dir := strings.TrimSpace(os.Getenv("XDG_RUNTIME_DIR")); dir != "" {
		if fi, err := os.Lstat(dir); err == nil && fi.Mode()&os.ModeSymlink == 0 && fi.IsDir() {
			if err := validateOrCreatePrivateDir(dir); err == nil {
				return dir, nil
			}
		}
	}
	fb := fallbackRuntimeDir()
	if err := validateOrCreatePrivateDir(fb); err != nil {
		return "", err
	}
	return fb, nil
}

func verifyPeerUID(conn net.Conn) error {
	sc, ok := conn.(syscall.Conn)
	if !ok {
		return nil // non-fd connections (such as net.Pipe in protocol tests)
	}
	return VerifyPeerUID(sc, os.Getuid())
}

// VerifyPeerUID checks the kernel credentials of a connected Unix socket.
func VerifyPeerUID(sc syscall.Conn, uid int) error {
	raw, err := sc.SyscallConn()
	if err != nil {
		return err
	}
	var peerUID int
	var credErr error
	if err := raw.Control(func(fd uintptr) {
		peerUID, credErr = peerUIDFromFD(int(fd))
	}); err != nil {
		return err
	}
	if credErr != nil {
		return credErr
	}
	if peerUID != uid {
		return fmt.Errorf("singleinstance: peer uid %d != %d", peerUID, uid)
	}
	return nil
}

// Acquire attempts to become the primary instance for appID in the default
// runtime directory. If another primary instance is already running, it sends
// payload to that instance and returns (nil, true, nil).
func Acquire(appID string, payload ForwardPayload, onForward func(ForwardPayload)) (Lock, bool, error) {
	dir, err := runtimeDir()
	if err != nil {
		return nil, false, err
	}
	return acquireInDir(dir, appID, payload, onForward)
}

func acquireInDir(dir, appID string, payload ForwardPayload, onForward func(ForwardPayload)) (Lock, bool, error) {
	key, err := sanitizeKey(appID)
	if err != nil {
		return nil, false, err
	}
	safeDir, err := ensureAcquireDir(dir)
	if err != nil {
		return nil, false, err
	}
	lockPath := filepath.Join(safeDir, "si-"+key+".lock")
	sockPath := filepath.Join(safeDir, "si-"+key+".sock")
	if len(sockPath) >= 100 {
		// Unix domain socket paths are limited to ~104 bytes on macOS and 108 on Linux.
		// Keep lockPath in safeDir and isolate the fallback socket inside a UID-owned 0700 directory.
		fb := fallbackRuntimeDir()
		if err := validateOrCreatePrivateDir(fb); err != nil {
			return nil, false, err
		}
		dirSum := sha256.Sum256([]byte(safeDir))
		sockPath = filepath.Join(fb, "si-"+key[:20]+"-"+hex.EncodeToString(dirSum[:4])+".sock")
	}

	fd, err := unix.Open(lockPath, unix.O_CREAT|unix.O_RDWR|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0o600)
	if err != nil {
		return nil, false, err
	}
	f := os.NewFile(uintptr(fd), lockPath)
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN) {
			if err := forwardUnix(sockPath, payload); err != nil {
				return nil, false, err
			}
			return nil, true, nil
		}
		return nil, false, err
	}

	_ = os.Remove(sockPath)
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		_ = f.Close()
		return nil, false, err
	}
	_ = os.Chmod(sockPath, 0o600)

	l := &unixLock{lockFile: f, sockPath: sockPath, ln: ln}
	l.wg.Add(1)
	go l.serve(onForward)
	return l, false, nil
}

func (l *unixLock) serve(onForward func(ForwardPayload)) {
	defer l.wg.Done()
	for {
		conn, err := l.ln.Accept()
		if err != nil {
			return
		}
		serveConn(conn, onForward)
	}
}

func forwardUnix(sockPath string, payload ForwardPayload) error {
	deadline := time.Now().Add(2 * time.Second)
	for {
		conn, err := net.DialTimeout("unix", sockPath, 500*time.Millisecond)
		if err == nil {
			return forwardConn(conn, payload)
		}
		if errors.Is(err, syscall.EPERM) || errors.Is(err, syscall.EACCES) {
			return err
		}
		if time.Now().After(deadline) {
			return err
		}
		time.Sleep(15 * time.Millisecond)
	}
}
