//go:build linux && !android && (amd64 || arm64)

package linuxdesktop

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/platform/sni"
)

// ParentWindowResult carries a resolved Portal parent_window identifier, an
// optional X11 XID for external chooser --attach fallback, and an optional
// Release callback run on the UI thread after the file chooser completes.
type ParentWindowResult struct {
	PortalID    string
	AttachX11ID uint64
	Release     func()
}

// Services owns the running file choosers and status items of a desktop.
type Services struct {
	backend    string
	post       func(func())
	AppHandler platform.AppHandler
	// ResolveParentWindow resolves an optional parent window on the UI thread
	// before opening file chooser dialogs, invoking done on the UI thread.
	ResolveParentWindow func(ctx context.Context, parent platform.Window, done func(ParentWindowResult, error))
	dialogs             []*os.Process
	closed              bool
	trayInit            bool
	trayMonitor         *sni.Monitor
	trayErr             error
	trays               []*tray

	cancelPortal   context.CancelFunc
	dates          portalDatePreferences
	localeChanged  func()
	atspiActive    bool
	atspiChanged   func(bool)
	notify         notificationServicesState
	ownOutbound    platform.OutboundBarrier
	sharedOutbound *platform.OutboundBarrier
}

// ATSPIActive reports whether any live AT-SPI listener is currently attached.
func (s *Services) ATSPIActive() bool {
	if s == nil {
		return false
	}
	return s.atspiActive
}

// WatchATSPI registers a UI-thread callback invoked when live AT-SPI listener
// presence changes between active and inactive.
func (s *Services) WatchATSPI(changed func(bool)) {
	if s != nil {
		s.atspiChanged = changed
	}
}

// New binds the services to the window backend's UI queue.
func New(backend string, post func(func())) *Services {
	return &Services{backend: backend, post: post}
}

// PostFunc returns the UI-thread poster bound to s, or nil when s is nil.
func (s *Services) PostFunc() func(func()) {
	if s == nil {
		return nil
	}
	return s.post
}

// BindOutboundBarrier binds s to the host platform's single OutboundBarrier so
// promoted Services methods share quit/shutdown/abort state without splitting.
func (s *Services) BindOutboundBarrier(b *platform.OutboundBarrier) {
	if s != nil {
		s.sharedOutbound = b
	}
}

func (s *Services) outboundBarrier() *platform.OutboundBarrier {
	if s.sharedOutbound != nil {
		return s.sharedOutbound
	}
	return &s.ownOutbound
}

func (p *Services) postUI(fn func()) {
	if fn == nil || p.post == nil {
		return
	}
	p.post(fn)
}

func (p *Services) resolveParent(ctx context.Context, parent platform.Window, done func(ParentWindowResult, error)) {
	if parent == nil || p.ResolveParentWindow == nil {
		done(ParentWindowResult{}, nil)
		return
	}
	p.ResolveParentWindow(ctx, parent, done)
}

// Close stops the settings watcher, notification bus connection, outstanding
// dialogs and status items. It runs on the UI thread.
func (p *Services) Close() {
	p.outboundBarrier().BeginShutdown()
	p.closed = true
	if p.cancelPortal != nil {
		p.cancelPortal()
	}
	p.closeNotifications()
	for _, d := range p.dialogs {
		d.Kill()
	}
	p.dialogs = nil
	p.closeTrays()
	if p.sharedOutbound == nil {
		p.ownOutbound.DrainOnShutdown(nil)
		p.ownOutbound.MarkDead()
	}
}

// SetAppHandler installs the application's desktop event receiver.
func (p *Services) SetAppHandler(h platform.AppHandler) { p.AppHandler = h }

// RunExternalURL synchronously validates and opens rawURL via
// org.freedesktop.portal.OpenURI, falling back to xdg-open. It performs no
// internal barrier tracking so platform hosts can own a single barrier.
func (p *Services) RunExternalURL(ctx context.Context, rawURL, parentWindow, activationToken string) error {
	if strings.TrimSpace(rawURL) == "" || strings.ContainsRune(rawURL, '\x00') {
		return errors.New("linuxdesktop: empty or invalid target")
	}
	if err := platform.ShellCanceled(ctx); err != nil {
		return err
	}
	if handled, err := portalOpenURL(ctx, rawURL, parentWindow, activationToken); handled {
		return err
	}
	return launchXDGOpen(ctx, rawURL, activationToken, exec.LookPath)
}

// RunExternalFile synchronously validates and opens path via
// org.freedesktop.portal.OpenURI.OpenFile, falling back to xdg-open. It
// performs no internal barrier tracking so platform hosts can own a single barrier.
func (p *Services) RunExternalFile(ctx context.Context, path, parentWindow, activationToken string) error {
	if strings.TrimSpace(path) == "" || strings.ContainsRune(path, '\x00') {
		return errors.New("linuxdesktop: empty or invalid target")
	}
	if err := platform.ShellCanceled(ctx); err != nil {
		return err
	}
	// Bind the path before dispatch so both backends see the same file
	// and xdg-open cannot interpret a leading dash as an option.
	absPath, err := filepath.Abs(path)
	if err != nil {
		return fmt.Errorf("linuxdesktop: open %q: %w", path, err)
	}
	if handled, err := portalOpenFile(ctx, absPath, parentWindow, activationToken); handled {
		return err
	}
	return launchXDGOpen(ctx, absPath, activationToken, exec.LookPath)
}

// RunRevealExternalFile synchronously validates and shows path in the file
// manager without trimming spaces so trailing-space filenames remain valid.
func (p *Services) RunRevealExternalFile(ctx context.Context, path, parentWindow, activationToken string) error {
	if path == "" || strings.ContainsRune(path, '\x00') {
		return errors.New("linuxdesktop: empty or invalid path")
	}
	if err := platform.ShellCanceled(ctx); err != nil {
		return err
	}
	return revealFile(ctx, path, parentWindow, activationToken, exec.LookPath)
}

// RunTrashExternalFile synchronously validates and moves path to the trash
// without trimming spaces so trailing-space filenames remain valid and empty
// paths never resolve to os.Getwd().
func (p *Services) RunTrashExternalFile(ctx context.Context, path string) error {
	if path == "" || strings.ContainsRune(path, '\x00') {
		return errors.New("linuxdesktop: empty or invalid path")
	}
	if err := platform.ShellCanceled(ctx); err != nil {
		return err
	}
	return trashFile(ctx, path, trashEnv{})
}

// OpenExternalURL opens rawURL via org.freedesktop.portal.OpenURI when available,
// falling back to xdg-open. done is posted to the UI thread.
func (p *Services) OpenExternalURL(ctx context.Context, rawURL, parentWindow, activationToken string, done func(error)) {
	p.outboundBarrier().RunOperation(ctx, p.post, done, func(opCtx context.Context) error {
		return p.RunExternalURL(opCtx, rawURL, parentWindow, activationToken)
	})
}

// OpenExternalFile opens path via org.freedesktop.portal.OpenURI.OpenFile when
// available, falling back to xdg-open. done is posted to the UI thread.
func (p *Services) OpenExternalFile(ctx context.Context, path, parentWindow, activationToken string, done func(error)) {
	p.outboundBarrier().RunOperation(ctx, p.post, done, func(opCtx context.Context) error {
		return p.RunExternalFile(opCtx, path, parentWindow, activationToken)
	})
}

// RevealExternalFile shows path in the file manager (Portal OpenDirectory,
// then FileManager1.ShowItems, then xdg-open on the parent directory). done is
// posted to the UI thread exactly once.
func (p *Services) RevealExternalFile(ctx context.Context, path, parentWindow, activationToken string, done func(error)) {
	p.outboundBarrier().RunOperation(ctx, p.post, done, func(opCtx context.Context) error {
		return p.RunRevealExternalFile(opCtx, path, parentWindow, activationToken)
	})
}

// TrashExternalFile moves path to the trash (Portal Trash.TrashFile, then gio
// trash, then a FreeDesktop Trash 1.0 same-filesystem rename) and never deletes
// it permanently. done is posted to the UI thread exactly once.
func (p *Services) TrashExternalFile(ctx context.Context, path string, done func(error)) {
	p.outboundBarrier().RunOperation(ctx, p.post, done, func(opCtx context.Context) error {
		return p.RunTrashExternalFile(opCtx, path)
	})
}

// OpenFiles implements platform.Platform via org.freedesktop.portal.FileChooser
// when available, falling back to zenity or kdialog. done is posted to the UI
// thread. Without a Portal or dialog binary it reports platform.ErrUnsupported.
func (p *Services) OpenFiles(ctx context.Context, opts platform.OpenOptions, done func(paths []string, err error)) {
	if done == nil {
		return
	}
	if p.closed || (ctx != nil && ctx.Err() != nil) {
		p.post(func() { done(nil, platform.ErrCanceled) })
		return
	}
	opts.AllowedSuffixes = slices.Clone(opts.AllowedSuffixes)
	p.runFileChooser(ctx, opts.Parent,
		func(attachX11ID uint64) (string, []string) {
			return dialogCommandWithAttach(opts, attachX11ID, exec.LookPath)
		},
		func(parentWindow string) ([]string, bool, error) {
			return portalOpenFiles(ctx, parentWindow, opts)
		},
		done,
	)
}

// SaveFile implements platform.Platform like OpenFiles via XDG Desktop Portal
// with zenity/kdialog fallback.
func (p *Services) SaveFile(ctx context.Context, opts platform.SaveOptions, done func(path string, err error)) {
	if done == nil {
		return
	}
	if p.closed || (ctx != nil && ctx.Err() != nil) {
		p.post(func() { done("", platform.ErrCanceled) })
		return
	}
	opts.AllowedSuffixes = slices.Clone(opts.AllowedSuffixes)
	p.runFileChooser(ctx, opts.Parent,
		func(attachX11ID uint64) (string, []string) {
			return saveDialogCommandWithAttach(opts, attachX11ID, exec.LookPath)
		},
		func(parentWindow string) ([]string, bool, error) {
			path, handled, err := portalSaveFile(ctx, parentWindow, opts)
			if path == "" {
				return nil, handled, err
			}
			return []string{path}, handled, err
		},
		func(paths []string, err error) {
			path := ""
			if len(paths) > 0 {
				path = paths[0]
			}
			done(path, err)
		},
	)
}

func (p *Services) runFileChooser(
	ctx context.Context,
	parent platform.Window,
	buildFallback func(attachX11ID uint64) (string, []string),
	runPortal func(parentWindow string) ([]string, bool, error),
	done func([]string, error),
) {
	p.resolveParent(ctx, parent, func(res ParentWindowResult, err error) {
		var releaseOnce sync.Once
		release := func() {
			releaseOnce.Do(func() {
				if res.Release != nil {
					res.Release()
				}
			})
		}
		if err != nil {
			release()
			p.post(func() { done(nil, err) })
			return
		}
		if p.closed || (ctx != nil && ctx.Err() != nil) {
			release()
			p.post(func() { done(nil, platform.ErrCanceled) })
			return
		}
		name, args := buildFallback(res.AttachX11ID)
		go func() {
			if paths, handled, portalErr := runPortal(res.PortalID); handled {
				p.post(func() {
					release()
					done(paths, portalErr)
				})
				return
			}
			if ctx != nil && ctx.Err() != nil {
				p.post(func() {
					release()
					done(nil, platform.ErrCanceled)
				})
				return
			}
			p.post(func() {
				if p.closed {
					release()
					done(nil, platform.ErrCanceled)
					return
				}
				p.runDialog(ctx, name, args, func(paths []string, dlgErr error) {
					release()
					done(paths, dlgErr)
				})
			})
		}()
	})
}

// runDialog runs chooser name (empty: none installed) and posts the paths
// it prints, nil when cancelled.
func (p *Services) runDialog(ctx context.Context, name string, args []string, done func(paths []string, err error)) {
	if ctx != nil && ctx.Err() != nil {
		p.post(func() { done(nil, platform.ErrCanceled) })
		return
	}
	if name == "" {
		p.post(func() { done(nil, platform.ErrUnsupported) })
		return
	}
	cmd := exec.Command(name, args...)
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := cmd.Start(); err != nil {
		p.post(func() { done(nil, err) })
		return
	}
	proc := cmd.Process
	p.dialogs = append(p.dialogs, proc)

	var stopOnce sync.Once
	waitDone := make(chan struct{})
	if ctx != nil && ctx.Done() != nil {
		go func() {
			select {
			case <-ctx.Done():
				_ = proc.Kill()
			case <-waitDone:
			}
		}()
	}

	go func() {
		err := cmd.Wait()
		stopOnce.Do(func() { close(waitDone) })
		var paths []string
		var exit *exec.ExitError
		switch {
		case ctx != nil && ctx.Err() != nil:
			err = platform.ErrCanceled
		case errors.As(err, &exit) && exit.ExitCode() == 1:
			err = nil // cancelled
		case err == nil:
			paths = dialogPaths(out.Bytes())
		}
		p.post(func() {
			p.dialogs = slices.DeleteFunc(p.dialogs, func(d *os.Process) bool { return d == proc })
			done(paths, err)
		})
	}()
}
