package ui

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"

	"github.com/linuxsong/ambi/internal/platform"
)

// OpenedTarget records an outbound shell or share request made in Headless mode.
type OpenedTarget struct {
	Kind string // "url", "open", "reveal", "trash", "share"
	URL  string
	Path string
	File FileHandle
	Data DataPackage
}

// OpenURL opens an absolute non-file URL (such as https:, mailto:, tel:, or a
// custom scheme) using the host system's default handler. Callers must validate
// untrusted URLs against an explicit scheme allowlist before calling.
//
// done runs asynchronously on the UI thread (never re-entrant); when done is
// nil, non-cancel errors are routed to App.OnError. Canceling ctx attempts to
// cancel the request and reports ErrCanceled.
func (a *App) OpenURL(ctx context.Context, rawURL string, done func(err error)) {
	a.openURL(ctx, rawURL, nil, done)
}

func (a *App) openURL(ctx context.Context, rawURL string, fromWin *windowRuntime, done func(err error)) {
	deliver := a.outboundDeliver(done)
	if ctx != nil && ctx.Err() != nil {
		a.post(func() { deliver(ErrCanceled) })
		return
	}
	if err := platform.ValidateExternalURL(rawURL); err != nil {
		a.post(func() { deliver(fmt.Errorf("ui: %w", err)) })
		return
	}
	if a.plat == nil {
		a.dispatchHeadlessShell(ctx, OpenedTarget{Kind: "url", URL: rawURL}, deliver)
		return
	}
	launcher, ok := a.plat.(platform.Launcher)
	if !ok {
		a.post(func() { deliver(ErrUnsupported) })
		return
	}
	from := a.launchSourceWindow(fromWin)
	wrappedDone := a.wrapOutboundCancel(ctx, deliver)
	launcher.OpenURL(ctx, rawURL, from, wrappedDone)
}

// OpenFile opens the file or directory represented by file using its system
// default application. Use LocalFile(path) for a local path. On Windows,
// executables may be launched by the shell.
//
// done runs asynchronously on the UI thread (never re-entrant); when done is
// nil, non-cancel errors are routed to App.OnError. Canceling ctx reports
// ErrCanceled.
func (a *App) OpenFile(ctx context.Context, file FileHandle, done func(err error)) {
	a.openFile(ctx, file, nil, done)
}

func (a *App) openFile(ctx context.Context, file FileHandle, fromWin *windowRuntime, done func(err error)) {
	a.dispatchShellFile(ctx, "OpenFile", "open", fromWin, file, os.Stat, done, func(path string, from platform.Window, deliver func(error)) bool {
		launcher, ok := a.plat.(platform.Launcher)
		if ok {
			launcher.OpenFile(ctx, path, from, a.wrapOutboundCancel(ctx, deliver))
		}
		return ok
	})
}

// RevealFile opens the host file manager showing and, where supported,
// selecting file. Use LocalFile(path) for a local path. Platforms without a
// host file manager (Android, iOS, Web) report ErrUnsupported.
//
// done runs asynchronously on the UI thread (never re-entrant); when done is
// nil, non-cancel errors are routed to App.OnError. Canceling ctx before the
// host call starts reports ErrCanceled; once it has started, its real result is
// reported.
func (a *App) RevealFile(ctx context.Context, file FileHandle, done func(err error)) {
	a.dispatchShellFile(ctx, "RevealFile", "reveal", nil, file, os.Lstat, done, func(path string, from platform.Window, deliver func(error)) bool {
		files, ok := a.plat.(platform.ShellFiles)
		if ok {
			files.RevealFile(ctx, path, from, deliver)
		}
		return ok
	})
}

// TrashFile moves file to the host trash or recycle bin so that it can be
// restored. It never falls back to permanent deletion: when the trash is
// unavailable or (on Linux without a trash service) the file is on another
// filesystem than the user trash, it reports an error and leaves the file in
// place. A symbolic link is moved itself, not its target; inside a Linux
// Flatpak sandbox that is not possible and TrashFile reports ErrUnsupported.
//
// done runs asynchronously on the UI thread (never re-entrant); when done is
// nil, non-cancel errors are routed to App.OnError. Canceling ctx before the
// move starts reports ErrCanceled and leaves the file untouched; once the move
// has started, its real result is reported.
func (a *App) TrashFile(ctx context.Context, file FileHandle, done func(err error)) {
	a.dispatchShellFile(ctx, "TrashFile", "trash", nil, file, os.Lstat, done, func(path string, from platform.Window, deliver func(error)) bool {
		files, ok := a.plat.(platform.ShellFiles)
		if ok {
			files.TrashFile(ctx, path, from, deliver)
		}
		return ok
	})
}

// dispatchShellFile validates a FileHandle-based shell request and hands the
// cleaned path to invoke, which reports false when the platform lacks the
// capability.
func (a *App) dispatchShellFile(
	ctx context.Context,
	op, headlessKind string,
	fromWin *windowRuntime,
	file FileHandle,
	stat func(string) (os.FileInfo, error),
	done func(err error),
	invoke func(path string, from platform.Window, deliver func(error)) bool,
) {
	deliver := a.outboundDeliver(done)
	if ctx != nil && ctx.Err() != nil {
		a.post(func() { deliver(ErrCanceled) })
		return
	}
	if file == nil {
		a.post(func() { deliver(fmt.Errorf("ui: %s requires a non-nil FileHandle", op)) })
		return
	}
	rawPath := file.Path()
	if rawPath == "" {
		a.post(func() { deliver(ErrUnsupported) })
		return
	}
	// filepath.Clean could elide a NUL-tainted segment and redirect the request
	// to a different file, so reject NUL first.
	if strings.IndexByte(rawPath, 0) >= 0 {
		a.post(func() { deliver(fmt.Errorf("ui: %s path contains a NUL byte", op)) })
		return
	}
	clean := filepath.Clean(rawPath)
	if _, err := stat(clean); err != nil {
		a.post(func() { deliver(fmt.Errorf("ui: %s %q: %w", op, clean, err)) })
		return
	}
	if a.plat == nil {
		a.dispatchHeadlessShell(ctx, OpenedTarget{Kind: headlessKind, Path: clean, File: file}, deliver)
		return
	}
	if !invoke(clean, a.launchSourceWindow(fromWin), deliver) {
		a.post(func() { deliver(ErrUnsupported) })
	}
}

// ShareSupport reports whether Window.Share can present a native share sheet:
// CapabilitySupported on macOS and in Headless mode, CapabilityUnsupported on
// Linux desktops, and on Windows the result of probing the active window
// (CapabilityRequiresPackage when the host requires package identity).
func (a *App) ShareSupport() CapabilitySupport {
	if a.plat == nil {
		return CapabilitySupported
	}
	target, ok := a.plat.(platform.ShareTarget)
	if !ok {
		return CapabilityUnsupported
	}
	switch target.ShareSupport(a.launchSourceWindow(nil)) {
	case platform.CapabilitySupported:
		return CapabilitySupported
	case platform.CapabilityRequiresPackage:
		return CapabilityRequiresPackage
	default:
		return CapabilityUnsupported
	}
}

// Share opens the host share sheet for pkg, anchored at anchor in window
// logical coordinates (top-left origin). An empty or non-finite anchor falls
// back to the focused element's bounds or the window center. Text, HTML, URLs,
// Image, and Files with a local path are shared; Custom data is not.
//
// done runs exactly once, asynchronously on the UI thread (never re-entrant);
// when done is nil, non-cancel errors are routed to App.OnError. nil means the
// host reported completion. On macOS that is a sharing service finishing; on
// Windows it is the DataPackage ShareCompleted event, or, on Windows builds
// without ShareCanceled, the data being handed to the share broker. User
// dismissal, canceling ctx, closing the window, and a newer Share on the same
// window report ErrCanceled. Canceling a sheet that is already visible closes
// it on macOS 13 and later; on Windows and older macOS the sheet stays until the
// user closes it. Platforms without a share sheet (Linux desktops) report
// ErrUnsupported. Share does nothing on a nil Window.
func (w *Window) Share(ctx context.Context, pkg DataPackage, anchor Rect, done func(err error)) {
	if w == nil || w.rt == nil {
		return
	}
	rt := w.rt
	a := rt.app
	deliver := a.outboundDeliver(done)
	fail := func(err error) { a.post(func() { deliver(err) }) }
	if ctx != nil && ctx.Err() != nil {
		fail(ErrCanceled)
		return
	}
	if rt.closed || rt.closing || rt.detached || (a.plat != nil && rt.plat == nil) {
		fail(errors.New("ui: Share target window is closed"))
		return
	}
	if pkg.IsEmpty() {
		fail(errors.New("ui: Share requires a non-empty DataPackage"))
		return
	}
	if err := validateDataPackage(pkg); err != nil {
		fail(err)
		return
	}
	data, err := shareData(pkg)
	if err != nil {
		fail(err)
		return
	}
	if a.plat == nil {
		a.dispatchHeadlessShell(ctx, OpenedTarget{Kind: "share", Data: pkg}, deliver)
		return
	}
	target, ok := a.plat.(platform.ShareTarget)
	if !ok {
		fail(ErrUnsupported)
		return
	}
	if pkg.Image != nil {
		if ctx == nil {
			ctx = context.Background()
		}
		parent := ctx
		var cancel context.CancelCauseFunc
		ctx, cancel = context.WithCancelCause(parent)
		img := a.encodePackageImage(pkg.Image, cancel)
		data.Clipboard.Image = img
		stopCancel := context.AfterFunc(parent, img.Cancel)
		report := deliver
		finish := func(err error) {
			stopCancel()
			if parent.Err() != nil {
				err = ErrCanceled
			} else if cause := context.Cause(ctx); cause != nil {
				err = cause
			}
			cancel(nil)
			if err != nil {
				img.Cancel()
			}
			report(err)
		}
		deliver = func(err error) {
			// An early host acknowledgment cannot establish PNG success.
			if err == nil {
				select {
				case <-img.Done():
				default:
					go func() {
						select {
						case <-img.Done():
						case <-ctx.Done():
						}
						a.post(func() { finish(nil) })
					}()
					return
				}
			}
			finish(err)
		}
	}
	target.Share(ctx, rt.plat, data, normalizeShareAnchor(rt, anchor), deliver)
}

// shareData converts pkg to the platform payload, sharing files that have a
// local path by path and the rest as streams.
func shareData(pkg DataPackage) (platform.ShareData, error) {
	var data platform.ShareData
	// Host string APIs (HSTRING, NSString) truncate or reject NUL bytes.
	if strings.IndexByte(pkg.Text, 0) >= 0 || strings.IndexByte(pkg.HTML, 0) >= 0 {
		return data, errors.New("ui: Share text contains a NUL byte")
	}
	data.Clipboard.Text = pkg.Text
	data.Clipboard.HTML = pkg.HTML
	for _, raw := range pkg.URLs {
		if strings.IndexByte(raw, 0) >= 0 {
			return data, errors.New("ui: Share URL contains a NUL byte")
		}
		if u := strings.TrimSpace(raw); u != "" {
			data.Clipboard.URLs = append(data.Clipboard.URLs, u)
		}
	}
	for _, f := range pkg.Files {
		if f == nil {
			continue
		}
		path := f.Path()
		if path == "" {
			data.StreamFiles = append(data.StreamFiles, platform.ShareStreamFile{
				Name:     f.Name(),
				MIMEType: f.MIMEType(),
				Size:     f.Size(),
				OpenRead: f.OpenRead,
			})
			continue
		}
		if strings.IndexByte(path, 0) >= 0 {
			return data, errors.New("ui: Share file path contains a NUL byte")
		}
		clean := filepath.Clean(path)
		if _, err := os.Stat(clean); err != nil {
			return data, fmt.Errorf("ui: Share %q: %w", clean, err)
		}
		data.Clipboard.Files = append(data.Clipboard.Files, clean)
	}
	if pkg.Text == "" && pkg.HTML == "" && pkg.Image == nil && len(data.Clipboard.URLs) == 0 &&
		len(data.Clipboard.Files) == 0 && len(data.StreamFiles) == 0 {
		return data, errors.New("ui: Share package has no shareable content (Custom data is not shared)")
	}
	return data, nil
}

// normalizeShareAnchor returns a non-empty anchor inside the window, falling
// back to the focused node bounds or the window center.
func normalizeShareAnchor(rt *windowRuntime, anchor Rect) platform.Rect {
	r := anchor
	if r.Empty() || !isFiniteRect(r) {
		if fn := rt.focusedNode(); fn != nil && !fn.bounds.Empty() && isFiniteRect(fn.bounds) {
			r = rt.presented.windowBounds(fn)
		} else {
			r = Rect{X: rt.width / 2, Y: rt.height / 2, Width: 1, Height: 1}
		}
	}
	if rt.width > 0 && rt.height > 0 {
		r.X = min(max(r.X, 0), max(rt.width-1, 0))
		r.Y = min(max(r.Y, 0), max(rt.height-1, 0))
		r.Width = max(min(r.Width, rt.width-r.X), 1)
		r.Height = max(min(r.Height, rt.height-r.Y), 1)
	}
	return platform.Rect{X: r.X, Y: r.Y, W: r.Width, H: r.Height}
}

func isFiniteRect(r Rect) bool {
	for _, v := range [...]float32{r.X, r.Y, r.Width, r.Height} {
		if math.IsNaN(float64(v)) || math.IsInf(float64(v), 0) {
			return false
		}
	}
	return true
}

// OpenURL forwards to App.OpenURL, defaulting a nil ctx to cx.WindowContext()
// when called from a window context.
func (cx *Cx) OpenURL(ctx context.Context, rawURL string, done func(err error)) {
	ctx, from := cx.outboundWindow(ctx)
	cx.App().openURL(ctx, rawURL, from, done)
}

// OpenFile forwards to App.OpenFile, defaulting a nil ctx to cx.WindowContext()
// when called from a window context.
func (cx *Cx) OpenFile(ctx context.Context, file FileHandle, done func(err error)) {
	ctx, from := cx.outboundWindow(ctx)
	cx.App().openFile(ctx, file, from, done)
}

func (cx *Cx) outboundWindow(ctx context.Context) (context.Context, *windowRuntime) {
	if cx.w == nil || cx.w.detached {
		return ctx, nil
	}
	if ctx == nil {
		ctx = cx.WindowContext()
	}
	return ctx, cx.w
}

func (a *App) outboundDeliver(done func(err error)) func(error) {
	return func(err error) {
		if done != nil {
			done(err)
			return
		}
		if err != nil && !errors.Is(err, ErrCanceled) {
			a.reportError(err)
		}
	}
}

func (a *App) launchSourceWindow(fromWin *windowRuntime) platform.Window {
	if fromWin != nil && !fromWin.closed && fromWin.plat != nil {
		return fromWin.plat
	}
	if aw := a.dispatchWindow(); aw != nil && !aw.closed {
		return aw.plat
	}
	return nil
}

func (a *App) dispatchHeadlessShell(ctx context.Context, target OpenedTarget, deliver func(error)) {
	wrapped := a.wrapOutboundCancel(ctx, deliver)
	a.post(func() {
		if ctx != nil && ctx.Err() != nil {
			wrapped(ErrCanceled)
			return
		}
		a.headlessOpened = append(a.headlessOpened, target)
		wrapped(nil)
	})
}

func (a *App) wrapOutboundCancel(ctx context.Context, deliver func(error)) func(error) {
	var once atomic.Bool
	var stopWatch func() bool
	if ctx != nil && ctx.Done() != nil {
		stopWatch = context.AfterFunc(ctx, func() {
			a.post(func() {
				if once.CompareAndSwap(false, true) {
					deliver(ErrCanceled)
				}
			})
		})
	}
	return func(err error) {
		if stopWatch != nil {
			stopWatch()
		}
		if !once.CompareAndSwap(false, true) {
			return
		}
		if ctx != nil && ctx.Err() != nil {
			err = ErrCanceled
		}
		deliver(err)
	}
}

// OpenedTargets returns a snapshot of outbound shell targets recorded in
// Headless mode.
func (h *Headless) OpenedTargets() []OpenedTarget {
	var out []OpenedTarget
	h.do(func() {
		out = slices.Clone(h.app.headlessOpened)
	})
	return out
}

// ClearOpenedTargets clears the recorded outbound shell targets in Headless mode.
func (h *Headless) ClearOpenedTargets() {
	h.do(func() {
		h.app.headlessOpened = nil
	})
}
