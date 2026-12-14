package ui

import (
	"context"
	"errors"
	"image"
	"image/color"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
)

type memoryFileHandle struct {
	name string
}

func (m memoryFileHandle) Name() string                       { return m.name }
func (m memoryFileHandle) MIMEType() string                   { return "text/plain" }
func (m memoryFileHandle) Size() int64                        { return 0 }
func (m memoryFileHandle) Path() string                       { return "" }
func (m memoryFileHandle) OpenRead() (io.ReadCloser, error)   { return nil, ErrUnsupported }
func (m memoryFileHandle) OpenWrite() (io.WriteCloser, error) { return nil, ErrUnsupported }
func (m memoryFileHandle) Close() error                       { return nil }

type fakeLauncherPlatform struct {
	platform.Platform
	mu         sync.Mutex
	posted     []func()
	notify     chan struct{}
	urls       []string
	files      []string
	from       []platform.Window
	deferReply bool
	pending    []func(error)
	err        error
}

func (f *fakeLauncherPlatform) Post(fn func()) {
	f.mu.Lock()
	f.posted = append(f.posted, fn)
	if f.notify == nil {
		f.notify = make(chan struct{}, 1)
	}
	notify := f.notify
	f.mu.Unlock()
	select {
	case notify <- struct{}{}:
	default:
	}
}

func (f *fakeLauncherPlatform) drain() {
	for {
		f.mu.Lock()
		q := f.posted
		f.posted = nil
		f.mu.Unlock()
		if len(q) == 0 {
			return
		}
		for _, fn := range q {
			fn()
		}
	}
}

func (f *fakeLauncherPlatform) drainWait(t *testing.T, cond func() bool) {
	t.Helper()
	f.mu.Lock()
	if f.notify == nil {
		f.notify = make(chan struct{}, 1)
	}
	notify := f.notify
	f.mu.Unlock()
	deadline := time.NewTimer(2 * time.Second)
	defer deadline.Stop()
	for {
		f.drain()
		if cond() {
			return
		}
		select {
		case <-notify:
		case <-deadline.C:
			t.Fatal("timed out waiting for posted launcher callback")
		}
	}
}

func (f *fakeLauncherPlatform) OpenURL(_ context.Context, url string, from platform.Window, done func(error)) {
	f.urls = append(f.urls, url)
	f.from = append(f.from, from)
	if f.deferReply {
		f.pending = append(f.pending, done)
		return
	}
	f.Post(func() { done(f.err) })
}

func (f *fakeLauncherPlatform) OpenFile(_ context.Context, path string, from platform.Window, done func(error)) {
	f.files = append(f.files, path)
	f.from = append(f.from, from)
	if f.deferReply {
		f.pending = append(f.pending, done)
		return
	}
	f.Post(func() { done(f.err) })
}

type stubLauncherWindow struct {
	platform.Window
}

func TestOpenURLValidationAndHeadless(t *testing.T) {
	h := headless(t, emptyView())

	valid := []string{
		"https://example.com/docs?q=a+b#sec",
		"mailto:dev@example.com",
		"tel:+1-555-0100",
		"myapp://open/item/42",
	}
	var gotErrs []error
	var syncCall bool
	h.Run(func(a *App) {
		inCall := true
		for _, u := range valid {
			a.OpenURL(context.Background(), u, func(err error) {
				if inCall {
					syncCall = true
				}
				gotErrs = append(gotErrs, err)
			})
		}
		inCall = false
	})
	h.Settle()
	if syncCall {
		t.Fatal("OpenURL invoked done synchronously")
	}
	for i, err := range gotErrs {
		if err != nil {
			t.Fatalf("valid URL %q returned error %v", valid[i], err)
		}
	}
	targets := h.OpenedTargets()
	if len(targets) != len(valid) {
		t.Fatalf("OpenedTargets len = %d, want %d", len(targets), len(valid))
	}
	for i, u := range valid {
		if targets[i].Kind != "url" || targets[i].URL != u {
			t.Fatalf("target[%d] = %+v, want kind=url URL=%q", i, targets[i], u)
		}
	}
	h.ClearOpenedTargets()
	if len(h.OpenedTargets()) != 0 {
		t.Fatal("ClearOpenedTargets did not clear targets")
	}

	invalid := []string{
		"",
		"   ",
		" https://example.com",
		"https://example.com ",
		"https://example.com\n",
		"https://example.com/\x00a",
		"https://example.com/\x7fa",
		"example.com/no-scheme",
		"://missing-scheme",
		`C:\Users\ada\doc.txt`,
		"c:/tmp/doc.txt",
		"file:///tmp/secret.txt",
		"FILE://localhost/tmp/secret.txt",
	}
	for _, bad := range invalid {
		var err error
		inCall := true
		var ranSync bool
		h.Run(func(a *App) {
			a.OpenURL(nil, bad, func(e error) {
				if inCall {
					ranSync = true
				}
				err = e
			})
			inCall = false
		})
		h.Settle()
		if ranSync {
			t.Fatalf("OpenURL(%q) ran done synchronously", bad)
		}
		if err == nil {
			t.Fatalf("OpenURL(%q) unexpectedly succeeded", bad)
		}
	}
	if len(h.OpenedTargets()) != 0 {
		t.Fatalf("invalid URLs were recorded: %+v", h.OpenedTargets())
	}

	// nil done routes validation errors (but not ErrCanceled) to App.OnError.
	h.Run(func(a *App) {
		a.OpenURL(context.Background(), "file:///etc/passwd", nil)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		a.OpenURL(ctx, "https://example.com", nil)
	})
	h.Settle()
	errs := h.Errors()
	if len(errs) != 1 {
		t.Fatalf("Errors = %v, want exactly 1 error (for file: URL)", errs)
	}
}

func TestOpenURLCancellationAndCxHelper(t *testing.T) {
	h := headless(t, newView(func(cx *Cx) Element {
		return Div().ID("root").Child(
			Button("open", "Open").OnClick(func(cx *Cx) {
				cx.OpenURL(nil, "https://example.com/cx", nil)
			}),
		)
	}))
	if err := h.Click("root/open"); err != nil {
		t.Fatal(err)
	}
	targets := h.OpenedTargets()
	if len(targets) != 1 || targets[0].URL != "https://example.com/cx" {
		t.Fatalf("Cx.OpenURL targets = %+v", targets)
	}
	h.ClearOpenedTargets()

	// Canceling ctx before the posted closure runs cancels without recording.
	var cancelErr error
	h.Run(func(a *App) {
		ctx, cancel := context.WithCancel(context.Background())
		a.OpenURL(ctx, "https://example.com/canceled", func(err error) { cancelErr = err })
		cancel()
	})
	h.Settle()
	if !errors.Is(cancelErr, ErrCanceled) || len(h.OpenedTargets()) != 0 {
		t.Fatalf("canceled OpenURL: err=%v targets=%+v", cancelErr, h.OpenedTargets())
	}

	// A detached (no-window) Cx with nil ctx still opens (does not use canceledContext).
	var detachedErr error
	h.Run(func(a *App) {
		(&Cx{w: a.appContext()}).OpenURL(nil, "https://example.com/detached", func(err error) {
			detachedErr = err
		})
	})
	h.Settle()
	if detachedErr != nil || len(h.OpenedTargets()) != 1 {
		t.Fatalf("detached Cx.OpenURL: err=%v targets=%+v", detachedErr, h.OpenedTargets())
	}
	h.ClearOpenedTargets()

	// Closing the window cancels a nil-ctx Cx.OpenURL via cx.WindowContext().
	var winCx *Cx
	h.Run(func(a *App) {
		winCx = &Cx{w: h.w, view: h.w.root}
		h.w.closeRuntime()
		winCx.OpenURL(nil, "https://example.com/after-close", func(err error) { cancelErr = err })
	})
	h.Settle()
	if !errors.Is(cancelErr, ErrCanceled) || len(h.OpenedTargets()) != 0 {
		t.Fatalf("closed window Cx.OpenURL: err=%v targets=%+v", cancelErr, h.OpenedTargets())
	}
}

func TestOpenFileValidationAndHeadless(t *testing.T) {
	dir := t.TempDir()
	filePath := filepath.Join(dir, "note.txt")
	if err := os.WriteFile(filePath, []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	dirtyPath := filepath.Join(dir, ".", "sub", "..", "note.txt")

	h := headless(t, newView(func(cx *Cx) Element {
		return Div().ID("root").Child(
			Button("open-file", "Open File").OnClick(func(cx *Cx) {
				cx.OpenFile(nil, LocalFile(dirtyPath), nil)
			}),
		)
	}))

	// Valid file via Cx.OpenFile.
	if err := h.Click("root/open-file"); err != nil {
		t.Fatal(err)
	}
	targets := h.OpenedTargets()
	if len(targets) != 1 || targets[0].Kind != "open" || targets[0].Path != filePath {
		t.Fatalf("OpenedTargets after file = %+v, want clean path %q", targets, filePath)
	}
	h.ClearOpenedTargets()

	// Valid directory handle via App.OpenFile.
	var dirErr error
	h.Run(func(a *App) {
		a.OpenFile(context.Background(), LocalFile(dir), func(err error) { dirErr = err })
	})
	h.Settle()
	if dirErr != nil || len(h.OpenedTargets()) != 1 || h.OpenedTargets()[0].Path != dir {
		t.Fatalf("OpenFile directory: err=%v targets=%+v", dirErr, h.OpenedTargets())
	}
	h.ClearOpenedTargets()

	// nil handle, non-path handle, and missing file.
	var nilErr, memErr, missingErr error
	h.Run(func(a *App) {
		a.OpenFile(context.Background(), nil, func(err error) { nilErr = err })
		a.OpenFile(context.Background(), memoryFileHandle{name: "mem.txt"}, func(err error) { memErr = err })
		a.OpenFile(context.Background(), LocalFile(filepath.Join(dir, "missing.txt")), func(err error) { missingErr = err })
	})
	h.Settle()
	if nilErr == nil {
		t.Fatal("expected error for nil FileHandle")
	}
	if !errors.Is(memErr, ErrUnsupported) {
		t.Fatalf("non-path FileHandle error = %v, want ErrUnsupported", memErr)
	}
	if !errors.Is(missingErr, fs.ErrNotExist) {
		t.Fatalf("missing file error = %v, want fs.ErrNotExist", missingErr)
	}
	if len(h.OpenedTargets()) != 0 {
		t.Fatalf("failed OpenFile calls recorded: %+v", h.OpenedTargets())
	}
}

func TestOpenURLAndFilePlatformLauncher(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "a.md")
	if err := os.WriteFile(path, []byte("# hi"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Platform without Launcher reports ErrUnsupported asynchronously.
	noLaunchPlat := &fakeFileDialogPlatform{}
	appNoLaunch := newApp(noLaunchPlat, nil)
	var unsupportedURL, unsupportedFile error
	appNoLaunch.OpenURL(nil, "https://example.com", func(err error) { unsupportedURL = err })
	appNoLaunch.OpenFile(nil, LocalFile(path), func(err error) { unsupportedFile = err })
	noLaunchPlat.drain()
	if !errors.Is(unsupportedURL, ErrUnsupported) || !errors.Is(unsupportedFile, ErrUnsupported) {
		t.Fatalf("non-launcher errors = (%v, %v), want ErrUnsupported", unsupportedURL, unsupportedFile)
	}

	// Fake Launcher platform forwards source window and enforces single-completion on cancel.
	plat := &fakeLauncherPlatform{deferReply: true, notify: make(chan struct{}, 1)}
	a := newApp(plat, nil)
	winPlat := &stubLauncherWindow{}
	rt := newWindowRuntime(a, "w1", WindowOptions{}, emptyView())
	rt.plat = winPlat
	rt.winActive.value = true
	a.windows = append(a.windows, rt)

	ctx, cancel := context.WithCancel(context.Background())
	var calls int
	var gotErr error
	a.OpenURL(ctx, "https://example.com/slow", func(err error) {
		calls++
		gotErr = err
	})
	if !reflect.DeepEqual(plat.urls, []string{"https://example.com/slow"}) || len(plat.from) != 1 || plat.from[0] != winPlat {
		t.Fatalf("launcher args: urls=%v from=%v", plat.urls, plat.from)
	}
	cancel()
	plat.drainWait(t, func() bool { return calls == 1 })
	if calls != 1 || !errors.Is(gotErr, ErrCanceled) {
		t.Fatalf("after cancel: calls=%d err=%v", calls, gotErr)
	}
	// Late platform completion must be ignored (at-most-once invariant).
	plat.pending[0](nil)
	plat.drain()
	if calls != 1 {
		t.Fatalf("duplicate callback after cancel: calls=%d", calls)
	}

	plat.deferReply = false
	var fileErr error
	a.OpenFile(context.Background(), LocalFile(path), func(err error) { fileErr = err })
	plat.drain()
	if fileErr != nil || !reflect.DeepEqual(plat.files, []string{path}) {
		t.Fatalf("OpenFile launcher: err=%v files=%v", fileErr, plat.files)
	}
}

type dropPostLauncherPlatform struct {
	*fakeLauncherPlatform
	dropPost    atomic.Bool
	postDropped chan struct{}
	postQueued  chan struct{}
}

func (p *dropPostLauncherPlatform) Post(fn func()) {
	if p.dropPost.Load() {
		select {
		case p.postDropped <- struct{}{}:
		default:
		}
		return
	}
	p.fakeLauncherPlatform.Post(fn)
	if p.postQueued != nil {
		select {
		case p.postQueued <- struct{}{}:
		default:
		}
	}
}

func TestOpenURLCancelAfterFuncDoesNotPreemptSettledUIResult(t *testing.T) {
	t.Run("dropped-cancel-post-does-not-swallow-shutdown-flush", func(t *testing.T) {
		base := &fakeLauncherPlatform{deferReply: true}
		plat := &dropPostLauncherPlatform{
			fakeLauncherPlatform: base,
			postDropped:          make(chan struct{}, 1),
		}
		a := newApp(plat, nil)

		ctx, cancel := context.WithCancel(context.Background())
		var calls int
		var gotErr error
		a.OpenURL(ctx, "https://example.com/drop-race", func(err error) {
			calls++
			gotErr = err
		})
		if len(base.pending) != 1 {
			t.Fatalf("pending = %d, want 1", len(base.pending))
		}

		// Simulate quit/shutdown dropping late Post calls while context cancels.
		plat.dropPost.Store(true)
		cancel()
		select {
		case <-plat.postDropped:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for AfterFunc Post attempt")
		}

		// Platform shutdown flush running on UI thread must still claim once and deliver.
		base.pending[0](ErrCanceled)
		if calls != 1 || !errors.Is(gotErr, ErrCanceled) {
			t.Fatalf("shutdown flush swallowed after dropped AfterFunc Post: calls=%d err=%v", calls, gotErr)
		}
	})

	t.Run("queued-cancel-does-not-drop-already-invoked-ui-completion", func(t *testing.T) {
		base := &fakeLauncherPlatform{deferReply: true}
		plat := &dropPostLauncherPlatform{
			fakeLauncherPlatform: base,
			postQueued:           make(chan struct{}, 1),
		}
		a := newApp(plat, nil)

		ctx, cancel := context.WithCancel(context.Background())
		var calls int
		var gotErr error
		a.OpenURL(ctx, "https://example.com/queue-race", func(err error) {
			calls++
			gotErr = err
		})
		cancel()
		select {
		case <-plat.postQueued:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for AfterFunc to enqueue cancel")
		}

		// Direct UI-thread settlement running before the queued AfterFunc task
		// claims delivery cleanly; draining the queued task later is a no-op.
		base.pending[0](nil)
		base.drain()
		if calls != 1 || !errors.Is(gotErr, ErrCanceled) {
			t.Fatalf("race completion mismatch: calls=%d err=%v", calls, gotErr)
		}
	})
}

// fakeShellSharePlatform records ShellFiles and ShareTarget calls. With
// deferReply set, replies wait in pending until the test sends them.
type fakeShellSharePlatform struct {
	fakeLauncherPlatform
	reveals, trashes []string
	support          platform.CapabilitySupport
	supportWin       platform.Window
	shares           []recordedShare
}

type recordedShare struct {
	window platform.Window
	data   platform.ShareData
	anchor platform.Rect
}

func (f *fakeShellSharePlatform) reply(done func(error)) {
	if f.deferReply {
		f.pending = append(f.pending, done)
		return
	}
	err := f.err
	f.Post(func() { done(err) })
}

func (f *fakeShellSharePlatform) RevealFile(_ context.Context, path string, from platform.Window, done func(error)) {
	f.reveals = append(f.reveals, path)
	f.from = append(f.from, from)
	f.reply(done)
}

func (f *fakeShellSharePlatform) TrashFile(_ context.Context, path string, from platform.Window, done func(error)) {
	f.trashes = append(f.trashes, path)
	f.from = append(f.from, from)
	f.reply(done)
}

func (f *fakeShellSharePlatform) ShareSupport(w platform.Window) platform.CapabilitySupport {
	f.supportWin = w
	return f.support
}

func (f *fakeShellSharePlatform) Share(_ context.Context, w platform.Window, data platform.ShareData, anchor platform.Rect, done func(error)) {
	f.shares = append(f.shares, recordedShare{window: w, data: data, anchor: anchor})
	f.reply(done)
}

func TestRevealAndTrashFileHeadless(t *testing.T) {
	h := headless(t, emptyView())
	dir := t.TempDir()
	// A trailing space is part of the name: trimming it would target another file.
	path := filepath.Join(dir, "report ")
	if err := os.WriteFile(path, []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := LocalFile(path).Path(); got != path {
		t.Fatalf("LocalFile(%q).Path() = %q", path, got)
	}

	var revealErr, trashErr error
	called := false
	h.Run(func(a *App) {
		a.RevealFile(context.Background(), LocalFile(filepath.Join(dir, ".", "report ")), func(err error) { called, revealErr = true, err })
		a.TrashFile(context.Background(), LocalFile(path), func(err error) { called, trashErr = true, err })
		if called {
			t.Error("done ran synchronously")
		}
	})
	h.Settle()
	if revealErr != nil || trashErr != nil {
		t.Fatalf("headless errors = (%v, %v)", revealErr, trashErr)
	}
	want := []OpenedTarget{{Kind: "reveal", Path: path}, {Kind: "trash", Path: path}}
	if got := h.OpenedTargets(); len(got) != 2 || got[0].Kind != want[0].Kind || got[0].Path != path || got[1].Kind != want[1].Kind || got[1].Path != path {
		t.Fatalf("OpenedTargets = %+v", got)
	}
	h.ClearOpenedTargets()

	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	errs := make([]error, 5)
	h.Run(func(a *App) {
		a.TrashFile(canceled, LocalFile(path), func(err error) { errs[0] = err })
		a.TrashFile(context.Background(), nil, func(err error) { errs[1] = err })
		a.TrashFile(context.Background(), memoryFileHandle{name: "virtual.bin"}, func(err error) { errs[2] = err })
		a.TrashFile(context.Background(), LocalFile(filepath.Join(dir, "missing")), func(err error) { errs[3] = err })
		a.RevealFile(context.Background(), LocalFile(dir+"/x\x00/../report "), func(err error) { errs[4] = err })
	})
	h.Settle()
	if !errors.Is(errs[0], ErrCanceled) || errs[1] == nil || !errors.Is(errs[2], ErrUnsupported) ||
		!errors.Is(errs[3], fs.ErrNotExist) || errs[4] == nil {
		t.Fatalf("validation errors = %v", errs)
	}
	if got := h.OpenedTargets(); len(got) != 0 {
		t.Fatalf("rejected requests were recorded: %+v", got)
	}

	// A dangling symlink can be trashed: the link itself is the target.
	if runtime.GOOS != "js" && runtime.GOOS != "windows" {
		link := filepath.Join(dir, "dangling")
		if err := os.Symlink(filepath.Join(dir, "nowhere"), link); err != nil {
			t.Fatal(err)
		}
		var linkErr error
		h.Run(func(a *App) {
			a.TrashFile(context.Background(), LocalFile(link), func(err error) { linkErr = err })
		})
		h.Settle()
		if linkErr != nil || len(h.OpenedTargets()) != 1 {
			t.Fatalf("dangling symlink: err=%v targets=%+v", linkErr, h.OpenedTargets())
		}
	}
}

func TestRevealAndTrashFilePlatform(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "keep.txt")
	if err := os.WriteFile(path, []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}

	noShell := &fakeLauncherPlatform{}
	var revealErr, trashErr error
	aNoShell := newApp(noShell, nil)
	aNoShell.RevealFile(nil, LocalFile(path), func(err error) { revealErr = err })
	aNoShell.TrashFile(nil, LocalFile(path), func(err error) { trashErr = err })
	noShell.drain()
	if !errors.Is(revealErr, ErrUnsupported) || !errors.Is(trashErr, ErrUnsupported) {
		t.Fatalf("without ShellFiles = (%v, %v), want ErrUnsupported", revealErr, trashErr)
	}

	plat := &fakeShellSharePlatform{}
	plat.deferReply = true
	a := newApp(plat, nil)
	winPlat := &stubLauncherWindow{}
	rt := newWindowRuntime(a, "w1", WindowOptions{}, emptyView())
	rt.plat = winPlat
	rt.winActive.value = true
	a.windows = append(a.windows, rt)

	// Once the platform has the request, a later cancellation does not replace
	// its real result: a file that was moved must not be reported as canceled.
	ctx, cancel := context.WithCancel(context.Background())
	calls := 0
	a.TrashFile(ctx, LocalFile(path), func(err error) { calls++; trashErr = err })
	a.RevealFile(ctx, LocalFile(path), func(err error) { calls++; revealErr = err })
	cancel()
	plat.drain()
	if calls != 0 {
		t.Fatalf("cancellation was reported before the platform result (calls=%d)", calls)
	}
	if !reflect.DeepEqual(plat.trashes, []string{path}) || !reflect.DeepEqual(plat.reveals, []string{path}) ||
		len(plat.from) != 2 || plat.from[0] != winPlat {
		t.Fatalf("platform calls: trash=%v reveal=%v from=%v", plat.trashes, plat.reveals, plat.from)
	}
	plat.pending[0](nil)
	plat.pending[1](errors.New("no file manager"))
	if calls != 2 || trashErr != nil || revealErr == nil {
		t.Fatalf("results: calls=%d trash=%v reveal=%v", calls, trashErr, revealErr)
	}
}

func TestWindowShareHeadless(t *testing.T) {
	h := headless(t, emptyView())
	if got := h.app.ShareSupport(); got != CapabilitySupported {
		t.Fatalf("headless ShareSupport = %v", got)
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "a.txt")
	if err := os.WriteFile(path, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	errs := make([]error, 5)
	h.Run(func(a *App) {
		w := h.Window()
		w.Share(context.Background(), DataPackage{}, Rect{}, func(err error) { errs[0] = err })
		w.Share(context.Background(), DataPackage{Custom: map[string][]byte{"application/x-ambi": {1}}}, Rect{}, func(err error) { errs[1] = err })
		w.Share(context.Background(), FilesPackage(LocalFile(filepath.Join(dir, "missing"))), Rect{}, func(err error) { errs[2] = err })
		w.Share(context.Background(), TextPackage("a\x00b"), Rect{}, func(err error) { errs[3] = err })
		canceled, cancel := context.WithCancel(context.Background())
		cancel()
		w.Share(canceled, TextPackage("x"), Rect{}, func(err error) { errs[4] = err })
	})
	h.Settle()
	if errs[0] == nil || errs[1] == nil || !errors.Is(errs[2], fs.ErrNotExist) || errs[3] == nil || !errors.Is(errs[4], ErrCanceled) {
		t.Fatalf("invalid shares = %v", errs)
	}

	pkg := DataPackage{Text: "look", URLs: []string{"https://example.com"}, Files: []FileHandle{LocalFile(path)}}
	var shareErr error
	h.Run(func(a *App) {
		h.Window().Share(context.Background(), pkg, Rect{}, func(err error) { shareErr = err })
	})
	h.Settle()
	if got := h.OpenedTargets(); shareErr != nil || len(got) != 1 || got[0].Kind != "share" || got[0].Data.Text != "look" {
		t.Fatalf("share: err=%v targets=%+v", shareErr, got)
	}
}

func TestShellShareImageEncoderFailureAndCancellation(t *testing.T) {
	for _, canceled := range []bool{false, true} {
		plat := &fakeShellSharePlatform{}
		a := newApp(plat, nil)
		rt := newWindowRuntime(a, "w1", WindowOptions{}, emptyView())
		rt.plat = &stubLauncherWindow{}
		a.onError = func(err error) { t.Errorf("unexpected OnError: %v", err) }
		ctx, cancel := context.WithCancel(context.Background())
		var img image.Image = brokenPackageImage{Image: testImage(2, 2)}
		gate := make(chan struct{})
		if canceled {
			img = gatedImage{testImage(2, 2), gate}
			plat.err = ErrCanceled
		}
		var replies []error
		rt.handle.Share(ctx, DataPackage{Text: "caption", Image: img}, Rect{}, func(err error) {
			replies = append(replies, err)
		})
		if canceled {
			cancel()
			plat.drain()
		}
		close(gate)
		pending := plat.shares[0].data.Clipboard.Image
		plat.drainWait(t, func() bool { return len(replies) != 0 && a.clipWork.Load() == 0 })
		cancel()
		if len(replies) != 1 || replies[0] == nil || pending.PNG() != nil {
			t.Fatalf("canceled=%t: replies=%v, expected one failure and no PNG", canceled, replies)
		}
		if canceled && !errors.Is(replies[0], ErrCanceled) || !canceled && !strings.Contains(replies[0].Error(), "broken At") {
			t.Fatalf("canceled=%t: error=%v", canceled, replies[0])
		}
	}
}

func TestWindowSharePlatform(t *testing.T) {
	plat := &fakeShellSharePlatform{support: platform.CapabilityRequiresPackage}
	a := newApp(plat, nil)
	winPlat := &stubLauncherWindow{}
	rt := newWindowRuntime(a, "w1", WindowOptions{Width: 400, Height: 300}, emptyView())
	rt.plat = winPlat
	rt.winActive.value = true
	a.windows = append(a.windows, rt)

	if got := a.ShareSupport(); got != CapabilityRequiresPackage || plat.supportWin != winPlat {
		t.Fatalf("ShareSupport = %v probed %v", got, plat.supportWin)
	}

	// Anchors: a non-finite anchor falls back to the focused node, an empty one
	// without focus to the window center, and others are clamped to the window.
	focused := &node{nodeBuild: &nodeBuild{}, bounds: Rect{X: 25, Y: 50, Width: 80, Height: 32}}
	rt.focus = "btn"
	rt.presented = &frame{byID: nodeIndex{base: map[string]*node{"btn": focused}}}
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	img.Set(0, 0, color.RGBA{G: 200, A: 255})
	var shareErr error
	shareCalls := 0
	rt.handle.Share(context.Background(), DataPackage{
		Text:  "share",
		Image: img,
		Files: []FileHandle{memoryFileHandle{name: "stream.txt"}},
	}, Rect{X: float32(math.NaN()), Width: 10, Height: 10}, func(err error) { shareCalls++; shareErr = err })
	plat.drainWait(t, func() bool { return shareCalls != 0 })
	if shareErr != nil || shareCalls != 1 || len(plat.shares) != 1 {
		t.Fatalf("share: err=%v calls=%d platform=%d", shareErr, shareCalls, len(plat.shares))
	}
	call := plat.shares[0]
	if call.window != winPlat || call.anchor != (platform.Rect{X: 25, Y: 50, W: 80, H: 32}) {
		t.Fatalf("share call window=%v anchor=%+v", call.window, call.anchor)
	}
	if call.data.Clipboard.Image == nil || len(call.data.StreamFiles) != 1 || call.data.StreamFiles[0].Name != "stream.txt" {
		t.Fatalf("share data = %+v", call.data)
	}
	select {
	case <-call.data.Clipboard.Image.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("share image was not encoded")
	}

	rt.focus = ""
	rt.handle.Share(context.Background(), TextPackage("center"), Rect{}, func(error) {})
	rt.handle.Share(context.Background(), TextPackage("clamped"), Rect{X: -10, Y: 500, Width: 999, Height: 50}, func(error) {})
	plat.drain()
	if got := plat.shares[1].anchor; got != (platform.Rect{X: 200, Y: 150, W: 1, H: 1}) {
		t.Fatalf("center anchor = %+v", got)
	}
	if got := plat.shares[2].anchor; got != (platform.Rect{X: 0, Y: 299, W: 400, H: 1}) {
		t.Fatalf("clamped anchor = %+v", got)
	}

	// The platform result reaches done unchanged; non-cancel errors without a
	// callback go to OnError.
	plat.err = ErrCanceled
	rt.handle.Share(context.Background(), TextPackage("dismissed"), Rect{}, func(err error) { shareErr = err })
	plat.drain()
	if !errors.Is(shareErr, ErrCanceled) {
		t.Fatalf("dismissed share = %v", shareErr)
	}
	var reported []error
	a.onError = func(err error) { reported = append(reported, err) }
	plat.err = errors.New("broker failed")
	rt.handle.Share(context.Background(), TextPackage("failing"), Rect{}, nil)
	plat.drain()
	if len(reported) != 1 {
		t.Fatalf("OnError got %v", reported)
	}

	noShare := &fakeLauncherPlatform{}
	aNoShare := newApp(noShare, nil)
	rtNoShare := newWindowRuntime(aNoShare, "w0", WindowOptions{}, emptyView())
	rtNoShare.plat = &stubLauncherWindow{}
	var unsupported error
	rtNoShare.handle.Share(context.Background(), TextPackage("x"), Rect{}, func(err error) { unsupported = err })
	noShare.drain()
	if aNoShare.ShareSupport() != CapabilityUnsupported || !errors.Is(unsupported, ErrUnsupported) {
		t.Fatalf("without ShareTarget: support=%v err=%v", aNoShare.ShareSupport(), unsupported)
	}
}
