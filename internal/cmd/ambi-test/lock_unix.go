//go:build unix

package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

func hasKernelProcessLock() bool { return true }

func atomicDowngradeOS() bool { return true }

func defaultExclusiveLockPath() string {
	uid := os.Getuid()
	if xdg := strings.TrimSpace(os.Getenv("XDG_RUNTIME_DIR")); xdg != "" {
		candDir := filepath.Join(filepath.Clean(xdg), "ambi-test")
		if err := ensurePrivateUIDDir(candDir, uid); err == nil {
			return filepath.Join(candDir, "exclusive.lock")
		}
	}
	// Never fall back to per-session $TMPDIR on macOS (different shells get
	// distinct $TMPDIR values and would silently stop locking against each other).
	return filepath.Join(fmt.Sprintf("/tmp/ambi-test-%d", uid), "exclusive.lock")
}

func ensureLockDirOS(dir string) error {
	uid := os.Getuid()
	if info, err := os.Lstat(dir); err == nil && info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("lock directory %s must be a real directory, not a symlink", dir)
	}
	if isDefaultPrivateLockDir(dir, uid) {
		return ensurePrivateUIDDir(dir, uid)
	}
	return ensureExternalLockDir(dir)
}

func defaultPrivateLockDirs(uid int) []string {
	dirs := []string{
		fmt.Sprintf("/tmp/ambi-test-%d", uid),
		fmt.Sprintf("/private/tmp/ambi-test-%d", uid),
	}
	if xdg := strings.TrimSpace(os.Getenv("XDG_RUNTIME_DIR")); xdg != "" {
		dirs = append(dirs, filepath.Join(filepath.Clean(xdg), "ambi-test"))
	}
	return dirs
}

func isDefaultPrivateLockDir(dir string, uid int) bool {
	cleanDir := filepath.Clean(dir)
	resolvedDir, dirErr := filepath.EvalSymlinks(cleanDir)
	for _, cand := range defaultPrivateLockDirs(uid) {
		if info, err := os.Lstat(cand); err == nil && info.Mode()&os.ModeSymlink != 0 {
			// A symlinked default path (for example $XDG_RUNTIME_DIR/ambi-test
			// pointing to a shared external directory) is never treated as our
			// private UID lock dir, so explicit locks inside its target dir do
			// not get chmod 0700 or UID-rejected.
			continue
		}
		if cleanDir == cand {
			return true
		}
		if dirErr == nil {
			var resolvedCand string
			if evalCand, err := filepath.EvalSymlinks(cand); err == nil {
				resolvedCand = evalCand
			} else if os.IsNotExist(err) {
				if evalParent, pErr := filepath.EvalSymlinks(filepath.Dir(cand)); pErr == nil {
					resolvedCand = filepath.Join(evalParent, filepath.Base(cand))
				}
			}
			if resolvedCand != "" && resolvedDir == resolvedCand {
				return true
			}
		}
	}
	return false
}

func ensureExternalLockDir(dir string) error {
	if _, err := os.Lstat(dir); errors.Is(err, os.ErrNotExist) {
		if err := os.MkdirAll(dir, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
			return err
		}
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return fmt.Errorf("lock directory %s must be a real directory, not a symlink", dir)
	}
	return nil
}

func ensurePrivateUIDDir(dir string, uid int) error {
	if _, err := os.Lstat(dir); errors.Is(err, os.ErrNotExist) {
		if err := os.MkdirAll(dir, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
			return err
		}
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return fmt.Errorf("lock directory %s must be a real directory, not a symlink", dir)
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return fmt.Errorf("lock directory %s: cannot inspect owner", dir)
	}
	if int(st.Uid) != uid {
		return fmt.Errorf("lock directory %s owned by uid %d, want %d", dir, st.Uid, uid)
	}
	if info.Mode().Perm() != 0o700 {
		if err := os.Chmod(dir, 0o700); err != nil {
			return err
		}
	}
	return nil
}

func setCloseOnExecOS(f *os.File) {
	syscall.CloseOnExec(int(f.Fd()))
}

func tryLockFileOS(f *os.File, exclusive bool) (bool, error) {
	how := syscall.LOCK_SH | syscall.LOCK_NB
	if exclusive {
		how = syscall.LOCK_EX | syscall.LOCK_NB
	}
	for {
		err := syscall.Flock(int(f.Fd()), how)
		if err == nil {
			return true, nil
		}
		if errors.Is(err, syscall.EINTR) {
			continue
		}
		if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN) {
			return false, nil
		}
		return false, err
	}
}

func unlockFileOS(f *os.File) error {
	for {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		if !errors.Is(err, syscall.EINTR) {
			return err
		}
	}
}
