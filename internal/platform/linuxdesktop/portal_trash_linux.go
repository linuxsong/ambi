//go:build linux && !android && (amd64 || arm64)

package linuxdesktop

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/godbus/dbus/v5"
	"github.com/linuxsong/ambi/internal/platform"
	"golang.org/x/sys/unix"
)

const (
	portalTrashInterface = "org.freedesktop.portal.Trash"
	// trashCallTimeout bounds the wait for Portal Trash.TrashFile and gio trash
	// once they have started; the user ctx no longer applies at that point.
	trashCallTimeout = 30 * time.Second
	// maxTrashNames bounds the "name.N.ext" candidates tried in the XDG trash.
	maxTrashNames = 1000
)

// trashEnv holds the host dependencies of trashFile; zero fields use the real
// host.
type trashEnv struct {
	lookPath    func(string) (string, error)
	getenv      func(string) string
	skipPortal  bool
	callTimeout time.Duration
	// beforeRename runs after the .trashinfo entry is written, right before the
	// cancellation check and the rename.
	beforeRename func()
	rename       func(oldPath, newPath string) error
	// flatpakInfo is the file whose presence marks a Flatpak sandbox.
	flatpakInfo string
}

func (e trashEnv) resolve() trashEnv {
	if e.lookPath == nil {
		e.lookPath = exec.LookPath
	}
	if e.getenv == nil {
		e.getenv = os.Getenv
	}
	if e.callTimeout <= 0 {
		e.callTimeout = trashCallTimeout
	}
	if e.rename == nil {
		e.rename = renameNoReplace
	}
	if e.flatpakInfo == "" {
		e.flatpakInfo = "/.flatpak-info"
	}
	return e
}

// trashFile moves path to the trash via Portal Trash.TrashFile, then gio
// trash, then the FreeDesktop Trash 1.0 home trash. A symbolic link skips the
// Portal, which would trash its target; gio and the home trash move the link
// itself. Inside a Flatpak sandbox a symbolic link cannot be trashed: gio goes
// through the Trash portal, which refuses links, and the home trash would be
// the sandbox's own, which the user's file manager never shows. The same
// applies to gio when GIO_USE_PORTALS=1. Those cases report ErrUnsupported.
// ctx is checked right before the host call that moves the file; the real
// result is reported after that.
func trashFile(ctx context.Context, path string, env trashEnv) error {
	env = env.resolve()
	absPath, err := filepath.Abs(path)
	if err != nil {
		return fmt.Errorf("linuxdesktop: trash %q: %w", path, err)
	}
	info, err := os.Lstat(absPath)
	if err != nil {
		return fmt.Errorf("linuxdesktop: trash %q: %w", absPath, err)
	}
	isLink := info.Mode()&os.ModeSymlink != 0
	if isLink {
		if _, err := os.Stat(env.flatpakInfo); err == nil {
			return fmt.Errorf("linuxdesktop: trash %q: a symbolic link cannot be moved to the trash inside a Flatpak sandbox: %w", absPath, platform.ErrUnsupported)
		}
	}
	if !env.skipPortal && !isLink {
		if conn, err := openPortalSession(ctx); err == nil {
			defer conn.Close()
			if _, ok := portalInterfaceVersion(ctx, conn, portalTrashInterface); ok {
				return portalTrash(ctx, conn, absPath, info, env.callTimeout)
			}
		}
	}
	if err := platform.ShellCanceled(ctx); err != nil {
		return err
	}
	if gio, err := env.lookPath("gio"); err == nil {
		if isLink && env.getenv("GIO_USE_PORTALS") == "1" {
			return fmt.Errorf("linuxdesktop: trash %q: gio uses the Trash portal (GIO_USE_PORTALS=1), which cannot move a symbolic link: %w", absPath, platform.ErrUnsupported)
		}
		return gioTrash(ctx, gio, absPath, env.callTimeout)
	}
	return xdgTrash(ctx, absPath, env)
}

func portalTrash(ctx context.Context, conn *dbus.Conn, absPath string, info os.FileInfo, timeout time.Duration) error {
	fd, err := openPortalPathFD(absPath, info)
	if err != nil {
		return fmt.Errorf("linuxdesktop: trash %q: %w", absPath, err)
	}
	defer unix.Close(fd)
	if err := platform.ShellCanceled(ctx); err != nil {
		return err
	}
	callCtx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	var result uint32
	err = conn.Object(portalName, portalPath).
		CallWithContext(callCtx, portalTrashInterface+".TrashFile", 0, dbus.UnixFD(fd)).Store(&result)
	switch {
	case callCtx.Err() != nil:
		return fmt.Errorf("linuxdesktop: Portal Trash.TrashFile gave no answer within %v; %q may or may not have been moved", timeout, absPath)
	case err != nil:
		return fmt.Errorf("linuxdesktop: Portal Trash.TrashFile: %w", err)
	case result != 1:
		return fmt.Errorf("linuxdesktop: Portal Trash.TrashFile refused %q (the trash may be unavailable or need 0700 permissions)", absPath)
	}
	return nil
}

func gioTrash(ctx context.Context, gio, absPath string, timeout time.Duration) error {
	if err := platform.ShellCanceled(ctx); err != nil {
		return err
	}
	runCtx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	var out bytes.Buffer
	cmd := exec.CommandContext(runCtx, gio, "trash", "--", absPath)
	cmd.Stdout = &out
	cmd.Stderr = &out
	cmd.WaitDelay = time.Second
	err := cmd.Run()
	switch {
	case err == nil:
		return nil
	case runCtx.Err() != nil:
		return fmt.Errorf("linuxdesktop: gio trash gave no answer within %v; %q may or may not have been moved", timeout, absPath)
	case strings.TrimSpace(out.String()) != "":
		return fmt.Errorf("linuxdesktop: gio trash %q: %w (%s)", absPath, err, strings.TrimSpace(out.String()))
	default:
		return fmt.Errorf("linuxdesktop: gio trash %q: %w", absPath, err)
	}
}

// xdgTrash moves absPath into the home trash ($XDG_DATA_HOME/Trash) following
// the FreeDesktop Trash 1.0 specification: the .trashinfo entry is reserved
// with O_EXCL, the file is renamed without replacing anything, and files on
// another filesystem are refused rather than copied and deleted.
func xdgTrash(ctx context.Context, absPath string, env trashEnv) error {
	if err := platform.ShellCanceled(ctx); err != nil {
		return err
	}
	dataHome := env.getenv("XDG_DATA_HOME")
	if dataHome == "" {
		home := env.getenv("HOME")
		if home == "" {
			return fmt.Errorf("linuxdesktop: trash %q: HOME is not set: %w", absPath, platform.ErrUnavailable)
		}
		dataHome = filepath.Join(home, ".local", "share")
	}
	if !filepath.IsAbs(dataHome) {
		return fmt.Errorf("linuxdesktop: trash %q: XDG_DATA_HOME %q is not absolute", absPath, dataHome)
	}
	trashDir := filepath.Join(filepath.Clean(dataHome), "Trash")
	filesDir := filepath.Join(trashDir, "files")
	infoDir := filepath.Join(trashDir, "info")
	if absPath == trashDir || strings.HasPrefix(absPath, trashDir+"/") || strings.HasPrefix(trashDir, absPath+"/") || absPath == "/" {
		return fmt.Errorf("linuxdesktop: cannot trash %q: it is or contains the trash", absPath)
	}
	if err := os.MkdirAll(dataHome, 0o700); err != nil {
		return fmt.Errorf("linuxdesktop: trash %q: %w", absPath, err)
	}
	for _, dir := range [...]string{trashDir, filesDir, infoDir} {
		if err := ensurePrivateDir(dir); err != nil {
			return fmt.Errorf("linuxdesktop: trash %q: %w", absPath, err)
		}
	}
	srcInfo, err := os.Lstat(absPath)
	if err != nil {
		return fmt.Errorf("linuxdesktop: trash %q: %w", absPath, err)
	}
	filesInfo, err := os.Stat(filesDir)
	if err != nil {
		return fmt.Errorf("linuxdesktop: trash %q: %w", absPath, err)
	}
	if srcInfo.Sys().(*syscall.Stat_t).Dev != filesInfo.Sys().(*syscall.Stat_t).Dev {
		return fmt.Errorf("linuxdesktop: trash %q: the file is on another filesystem than %q: %w", absPath, trashDir, unix.EXDEV)
	}

	payload := fmt.Sprintf("[Trash Info]\nPath=%s\nDeletionDate=%s\n",
		escapeTrashInfoPath(absPath), time.Now().Format("2006-01-02T15:04:05"))
	base := filepath.Base(absPath)
	ext := filepath.Ext(base)
	stem := strings.TrimSuffix(base, ext)
	if stem == "" {
		stem, ext = base, ""
	}
	for i := 1; i <= maxTrashNames; i++ {
		name := base
		if i > 1 {
			name = stem + "." + strconv.Itoa(i) + ext
		}
		infoPath := filepath.Join(infoDir, name+".trashinfo")
		f, err := os.OpenFile(infoPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		if err != nil {
			return fmt.Errorf("linuxdesktop: trash %q: %w", absPath, err)
		}
		_, werr := f.WriteString(payload)
		if cerr := f.Close(); werr == nil {
			werr = cerr
		}
		if werr != nil {
			_ = os.Remove(infoPath)
			return fmt.Errorf("linuxdesktop: trash %q: write %q: %w", absPath, infoPath, werr)
		}
		if env.beforeRename != nil {
			env.beforeRename()
		}
		if err := platform.ShellCanceled(ctx); err != nil {
			_ = os.Remove(infoPath)
			return err
		}
		err = env.rename(absPath, filepath.Join(filesDir, name))
		if err == nil {
			return nil
		}
		_ = os.Remove(infoPath)
		if !errors.Is(err, fs.ErrExist) {
			return fmt.Errorf("linuxdesktop: trash %q: %w", absPath, err)
		}
	}
	return fmt.Errorf("linuxdesktop: trash %q: no free name among %d candidates in %q", absPath, maxTrashNames, filesDir)
}

// ensurePrivateDir creates dir with mode 0700 when missing and requires an
// existing dir to be a real directory owned by the user with mode 0700.
func ensurePrivateDir(dir string) error {
	if err := os.Mkdir(dir, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("%q is not a directory", dir)
	}
	if st, ok := info.Sys().(*syscall.Stat_t); ok && int(st.Uid) != os.Geteuid() {
		return fmt.Errorf("%q is not owned by the current user", dir)
	}
	if info.Mode().Perm() != 0o700 {
		return fmt.Errorf("%q has permissions %04o, want 0700", dir, info.Mode().Perm())
	}
	return nil
}

// renameNoReplace renames oldPath to newPath and fails with EEXIST instead of
// replacing an existing newPath. Filesystems without RENAME_NOREPLACE fall back
// to an existence check followed by rename.
func renameNoReplace(oldPath, newPath string) error {
	err := unix.Renameat2(unix.AT_FDCWD, oldPath, unix.AT_FDCWD, newPath, unix.RENAME_NOREPLACE)
	if !errors.Is(err, unix.EINVAL) && !errors.Is(err, unix.ENOSYS) {
		return err
	}
	if _, err := os.Lstat(newPath); err == nil {
		return unix.EEXIST
	}
	return os.Rename(oldPath, newPath)
}

func escapeTrashInfoPath(p string) string {
	var b strings.Builder
	b.Grow(len(p))
	const hex = "0123456789ABCDEF"
	for i := 0; i < len(p); i++ {
		c := p[i]
		if c == '/' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') ||
			(c >= '0' && c <= '9') || c == '-' || c == '.' || c == '_' || c == '~' {
			b.WriteByte(c)
			continue
		}
		b.WriteByte('%')
		b.WriteByte(hex[c>>4])
		b.WriteByte(hex[c&0x0F])
	}
	return b.String()
}
