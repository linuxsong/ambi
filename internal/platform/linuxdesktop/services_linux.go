//go:build linux && !android && (amd64 || arm64)

package linuxdesktop

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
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

	cancelPortal  context.CancelFunc
	dates         portalDatePreferences
	localeChanged func()
	atspiActive   bool
	atspiChanged  func(bool)
	notify        notificationServicesState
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
}

// SetAppHandler installs the application's desktop event receiver.
func (p *Services) SetAppHandler(h platform.AppHandler) { p.AppHandler = h }

// OpenExternalURL opens rawURL via org.freedesktop.portal.OpenURI when available,
// falling back to xdg-open. done is posted to the UI thread.
func (p *Services) OpenExternalURL(ctx context.Context, rawURL, parentWindow, activationToken string, done func(error)) {
	p.openOutboundTarget(ctx, rawURL, parentWindow, activationToken, false, done)
}

// OpenExternalFile opens path via org.freedesktop.portal.OpenURI.OpenFile when
// available, falling back to xdg-open. done is posted to the UI thread.
func (p *Services) OpenExternalFile(ctx context.Context, path, parentWindow, activationToken string, done func(error)) {
	p.openOutboundTarget(ctx, path, parentWindow, activationToken, true, done)
}

// RevealExternalFile shows path in the file manager (Portal OpenDirectory,
// then FileManager1.ShowItems, then xdg-open on the parent directory). done is
// posted to the UI thread exactly once.
func (p *Services) RevealExternalFile(ctx context.Context, path, parentWindow, activationToken string, done func(error)) {
	p.runShellFile(ctx, path, done, func() error {
		return revealFile(ctx, path, parentWindow, activationToken, exec.LookPath)
	})
}

// TrashExternalFile moves path to the trash (Portal Trash.TrashFile, then gio
// trash, then a FreeDesktop Trash 1.0 same-filesystem rename) and never deletes
// it permanently. done is posted to the UI thread exactly once.
func (p *Services) TrashExternalFile(ctx context.Context, path string, done func(error)) {
	p.runShellFile(ctx, path, done, func() error {
		return trashFile(ctx, path, trashEnv{})
	})
}

func (p *Services) runShellFile(ctx context.Context, path string, done func(error), op func() error) {
	if path == "" || strings.ContainsRune(path, '\x00') {
		op = func() error { return errors.New("linuxdesktop: empty or invalid path") }
	}
	platform.RunShellOperation(ctx, p.post, done, op)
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
