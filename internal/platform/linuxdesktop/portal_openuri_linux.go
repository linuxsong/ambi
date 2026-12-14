//go:build linux && !android && (amd64 || arm64)

package linuxdesktop

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/godbus/dbus/v5"
	"github.com/linuxsong/ambi/internal/platform"
	"golang.org/x/sys/unix"
)

const (
	openURIInterface        = "org.freedesktop.portal.OpenURI"
	openDirectoryMinVersion = 3
	fileManagerInterface    = "org.freedesktop.FileManager1"
	fileManagerPath         = dbus.ObjectPath("/org/freedesktop/FileManager1")
	fileManagerCallTimeout  = 5 * time.Second
	xdgOpenWaitLimit        = 150 * time.Millisecond
)

func openURIOptions(activationToken string) map[string]dbus.Variant {
	options := map[string]dbus.Variant{}
	if activationToken != "" {
		options["activation_token"] = dbus.MakeVariant(activationToken)
	}
	return options
}

func openURIResponseError(code uint32) error {
	switch code {
	case 0:
		return nil
	case 1:
		return platform.ErrCanceled
	default:
		return fmt.Errorf("linuxdesktop: OpenURI failed (portal response %d)", code)
	}
}

func portalOpenURL(ctx context.Context, rawURL, parentWindow, activationToken string) (handled bool, err error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		return true, platform.ErrCanceled
	}
	conn, err := openPortalSession(ctx)
	if err != nil {
		return false, nil
	}
	defer conn.Close()

	if _, ok := portalInterfaceVersion(ctx, conn, openURIInterface); !ok {
		return false, nil
	}

	code, _, err := callPortalRequest(ctx, conn, openURIInterface+".OpenURI", openURIOptions(activationToken), func(_ string, o map[string]dbus.Variant) []any {
		return []any{parentWindow, rawURL, o}
	})
	if err != nil {
		if isPortalUnavailable(err) {
			return false, nil
		}
		return true, err
	}
	return true, openURIResponseError(code)
}

func openPortalFileDescriptor(path string) (int, error) {
	// Follow links and keep regular files readable without waiting for a FIFO writer.
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err == nil {
		return fd, nil
	}
	// Fallback to O_PATH for directories or files without read permission when the portal only needs path/stat resolution.
	if errors.Is(err, unix.EACCES) || errors.Is(err, unix.EISDIR) || errors.Is(err, unix.EPERM) {
		if pathFD, pathErr := unix.Open(path, unix.O_PATH|unix.O_CLOEXEC, 0); pathErr == nil {
			return pathFD, nil
		}
	}
	return -1, err
}

func portalOpenFile(ctx context.Context, path, parentWindow, activationToken string) (handled bool, err error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		return true, platform.ErrCanceled
	}
	conn, err := openPortalSession(ctx)
	if err != nil {
		return false, nil
	}
	defer conn.Close()

	if _, ok := portalInterfaceVersion(ctx, conn, openURIInterface); !ok {
		return false, nil
	}

	fd, err := openPortalFileDescriptor(path)
	if err != nil {
		return true, fmt.Errorf("linuxdesktop: open %q: %w", path, err)
	}
	defer unix.Close(fd)

	code, _, err := callPortalRequest(ctx, conn, openURIInterface+".OpenFile", openURIOptions(activationToken), func(_ string, o map[string]dbus.Variant) []any {
		return []any{parentWindow, dbus.UnixFD(fd), o}
	})
	if err != nil {
		if isPortalUnavailable(err) {
			return false, nil
		}
		return true, err
	}
	return true, openURIResponseError(code)
}

// openPortalPathFD opens path with O_PATH (which never blocks on a FIFO) for
// Portal OpenDirectory and Trash.TrashFile. xdg-desktop-portal refuses
// O_NOFOLLOW descriptors and resolves descriptors to their target, so callers
// handle symbolic links without the Portal. The descriptor must name the file
// that want (from Lstat) describes; a path replaced in between is refused.
func openPortalPathFD(path string, want os.FileInfo) (int, error) {
	fd, err := unix.Open(path, unix.O_PATH|unix.O_CLOEXEC, 0)
	if err != nil {
		return -1, err
	}
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		_ = unix.Close(fd)
		return -1, err
	}
	if ws, ok := want.Sys().(*syscall.Stat_t); !ok || uint64(st.Dev) != uint64(ws.Dev) || st.Ino != ws.Ino {
		_ = unix.Close(fd)
		return -1, fmt.Errorf("%q changed while it was being opened", path)
	}
	return fd, nil
}

// revealFile shows path in the file manager via Portal OpenURI.OpenDirectory
// (>= v3), then org.freedesktop.FileManager1.ShowItems, then xdg-open on the
// parent directory. A symbolic link skips OpenDirectory, which would show its
// target. ctx is checked right before each host call; a Portal request still
// waiting for its response is closed when ctx ends.
func revealFile(ctx context.Context, path, parentWindow, activationToken string, lookPath func(string) (string, error)) error {
	absPath, err := filepath.Abs(path)
	if err != nil {
		return fmt.Errorf("linuxdesktop: reveal %q: %w", path, err)
	}
	info, err := os.Lstat(absPath)
	if err != nil {
		return fmt.Errorf("linuxdesktop: reveal %q: %w", absPath, err)
	}
	if conn, err := openPortalSession(ctx); err == nil {
		defer conn.Close()
		if ver, ok := portalInterfaceVersion(ctx, conn, openURIInterface); ok && ver >= openDirectoryMinVersion && info.Mode()&os.ModeSymlink == 0 {
			fd, err := openPortalPathFD(absPath, info)
			if err != nil {
				return fmt.Errorf("linuxdesktop: reveal %q: %w", absPath, err)
			}
			defer unix.Close(fd)
			if err := platform.ShellCanceled(ctx); err != nil {
				return err
			}
			code, _, err := callPortalRequest(ctx, conn, openURIInterface+".OpenDirectory", openURIOptions(activationToken), func(_ string, o map[string]dbus.Variant) []any {
				return []any{parentWindow, dbus.UnixFD(fd), o}
			})
			if err != nil {
				return err
			}
			return openURIResponseError(code)
		}
		if err := platform.ShellCanceled(ctx); err != nil {
			return err
		}
		callCtx, cancel := context.WithTimeout(context.Background(), fileManagerCallTimeout)
		err := conn.Object(fileManagerInterface, fileManagerPath).
			CallWithContext(callCtx, fileManagerInterface+".ShowItems", 0, []string{platform.FormatFileURI(absPath)}, activationToken).Err
		cancel()
		if err == nil {
			return nil
		}
		if !isPortalUnavailable(err) {
			return fmt.Errorf("linuxdesktop: FileManager1.ShowItems: %w", err)
		}
	}
	return launchXDGOpen(ctx, filepath.Dir(absPath), activationToken, lookPath)
}

func launchXDGOpen(ctx context.Context, target, activationToken string, lookPath func(string) (string, error)) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		return platform.ErrCanceled
	}
	if lookPath == nil {
		lookPath = exec.LookPath
	}
	bin, err := lookPath("xdg-open")
	if err != nil {
		return fmt.Errorf("linuxdesktop: xdg-open unavailable: %w", platform.ErrUnsupported)
	}
	cmd := exec.Command(bin, target)
	if activationToken != "" {
		cmd.Env = append(os.Environ(), "XDG_ACTIVATION_TOKEN="+activationToken)
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("linuxdesktop: xdg-open: %w", err)
	}
	// Always reap the child process even if it stays alive after launching the target app.
	waitCh := make(chan error, 1)
	go func() {
		waitCh <- cmd.Wait()
	}()

	timer := time.NewTimer(xdgOpenWaitLimit)
	defer timer.Stop()

	// xdg-open has started: report its real result rather than ctx.
	select {
	case err := <-waitCh:
		if err != nil {
			return fmt.Errorf("linuxdesktop: xdg-open: %w", err)
		}
		return nil
	case <-timer.C:
		return nil
	}
}

func (p *Services) openOutboundTarget(ctx context.Context, target, parentWindow, activationToken string, isFile bool, done func(error)) {
	if done == nil {
		return
	}
	if ctx != nil && ctx.Err() != nil {
		p.post(func() { done(platform.ErrCanceled) })
		return
	}
	if strings.TrimSpace(target) == "" || strings.ContainsRune(target, '\x00') {
		p.post(func() { done(errors.New("linuxdesktop: empty or invalid target")) })
		return
	}
	usePortal := portalOpenURL
	if isFile {
		// Bind the path before dispatch so both backends see the same file
		// and xdg-open cannot interpret a leading dash as an option.
		path, err := filepath.Abs(target)
		if err != nil {
			p.post(func() { done(fmt.Errorf("linuxdesktop: open %q: %w", target, err)) })
			return
		}
		target, usePortal = path, portalOpenFile
	}

	var once sync.Once
	finished := make(chan struct{})
	report := func(err error) {
		once.Do(func() {
			close(finished)
			if ctx != nil && ctx.Err() != nil && err == nil {
				err = platform.ErrCanceled
			}
			p.post(func() { done(err) })
		})
	}
	if ctx != nil && ctx.Done() != nil {
		go func() {
			select {
			case <-ctx.Done():
				report(platform.ErrCanceled)
			case <-finished:
			}
		}()
	}

	go func() {
		if handled, err := usePortal(ctx, target, parentWindow, activationToken); handled {
			report(err)
			return
		}
		report(launchXDGOpen(ctx, target, activationToken, exec.LookPath))
	}()
}
