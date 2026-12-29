package core

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/linuxsong/ambi/internal/corebridge"
	"github.com/linuxsong/ambi/internal/platform"
)

type fdSpyFile struct {
	name       string
	mime       string
	size       int64
	path       string
	closeCalls atomic.Int32
	closeErr   error
	panicMsg   string
	onClose    func()
	onPath     func()
}

func (f *fdSpyFile) Name() string     { return f.name }
func (f *fdSpyFile) MIMEType() string { return f.mime }
func (f *fdSpyFile) Size() int64      { return f.size }
func (f *fdSpyFile) Path() string {
	if f.onPath != nil {
		f.onPath()
	}
	return f.path
}
func (f *fdSpyFile) OpenRead() (io.ReadCloser, error)   { return nil, ErrUnsupported }
func (f *fdSpyFile) OpenWrite() (io.WriteCloser, error) { return nil, ErrUnsupported }
func (f *fdSpyFile) Close() error {
	f.closeCalls.Add(1)
	if f.onClose != nil {
		f.onClose()
	}
	if f.panicMsg != "" {
		panic(f.panicMsg)
	}
	return f.closeErr
}

type fdPathMockPlatform struct {
	platform.Platform
	mu        sync.Mutex
	openCalls int
	saveCalls int
	lastOpen  platform.OpenOptions
	lastSave  platform.SaveOptions
	onOpen    func(ctx context.Context, opts platform.OpenOptions, done func([]string, error))
	onSave    func(ctx context.Context, opts platform.SaveOptions, done func(string, error))
}

func (p *fdPathMockPlatform) OpenFiles(ctx context.Context, opts platform.OpenOptions, done func([]string, error)) {
	p.mu.Lock()
	p.openCalls++
	p.lastOpen = opts
	fn := p.onOpen
	p.mu.Unlock()
	if fn != nil {
		fn(ctx, opts, done)
	}
}

func (p *fdPathMockPlatform) SaveFile(ctx context.Context, opts platform.SaveOptions, done func(string, error)) {
	p.mu.Lock()
	p.saveCalls++
	p.lastSave = opts
	fn := p.onSave
	p.mu.Unlock()
	if fn != nil {
		fn(ctx, opts, done)
	}
}

type fdStreamMockPlatform struct {
	fdPathMockPlatform
	streamOpenCalls int
	streamSaveCalls int
	onStreamOpen    func(ctx context.Context, opts platform.OpenOptions, done func([]platform.FileHandle, error))
	onStreamSave    func(ctx context.Context, opts platform.SaveOptions, done func(platform.FileHandle, error))
}

func (p *fdStreamMockPlatform) OpenFileHandles(ctx context.Context, opts platform.OpenOptions, done func([]platform.FileHandle, error)) {
	p.mu.Lock()
	p.streamOpenCalls++
	p.lastOpen = opts
	fn := p.onStreamOpen
	p.mu.Unlock()
	if fn != nil {
		fn(ctx, opts, done)
	}
}

func (p *fdStreamMockPlatform) SaveFileHandle(ctx context.Context, opts platform.SaveOptions, done func(platform.FileHandle, error)) {
	p.mu.Lock()
	p.streamSaveCalls++
	p.lastSave = opts
	fn := p.onStreamSave
	p.mu.Unlock()
	if fn != nil {
		fn(ctx, opts, done)
	}
}

func fdAbsPath(t *testing.T, rel string) string {
	t.Helper()
	return filepath.Join(t.TempDir(), rel)
}

func newFDTestHC(t *testing.T, app *App, root Element) *headlessCore {
	t.Helper()
	if root == nil {
		root = Div().ID("root").Style(NewStyle().Width(200).Height(120).Build())
	}
	cfg := corebridge.HeadlessConfig{
		Root:   root,
		Width:  200,
		Height: 120,
	}
	if app != nil {
		cfg.App = app
	}
	hc := newHeadlessCore(cfg)
	t.Cleanup(hc.Close)
	return hc
}

func TestFileDialogSuccessDeliversOpenHandlesWithoutSelfCancel(t *testing.T) {
	t.Parallel()
	hc := newFDTestHC(t, nil, nil)
	f1 := &fdSpyFile{name: "a.txt"}
	f2 := &fdSpyFile{name: "b.txt"}
	plat := &fdStreamMockPlatform{
		onStreamOpen: func(_ context.Context, _ platform.OpenOptions, done func([]platform.FileHandle, error)) {
			done([]platform.FileHandle{f1, f2}, nil)
		},
		onStreamSave: func(_ context.Context, _ platform.SaveOptions, done func(platform.FileHandle, error)) {
			done(&fdSpyFile{name: "save.txt"}, nil)
		},
	}
	hc.app.attachPlatform(plat)

	var gotOpen []FileHandle
	var openErr error
	var openCalls int
	hc.app.OpenFiles(context.Background(), OpenFileOptions{Title: "Open", Multiple: true, Parent: hc.win}, func(files []FileHandle, err error) {
		openCalls++
		gotOpen = files
		openErr = err
	})
	hc.Settle()
	if openCalls != 1 || openErr != nil || len(gotOpen) != 2 || gotOpen[0] != f1 || gotOpen[1] != f2 {
		t.Fatalf("OpenFiles = (calls=%d, err=%v, len=%d)", openCalls, openErr, len(gotOpen))
	}
	if f1.closeCalls.Load() != 0 || f2.closeCalls.Load() != 0 {
		t.Fatalf("delivered handles were closed prematurely: f1=%d f2=%d", f1.closeCalls.Load(), f2.closeCalls.Load())
	}
	if hc.win.isBlockedByModalFilePanel() {
		t.Fatal("window remained modal-blocked after completion")
	}

	var gotSave FileHandle
	var saveErr error
	hc.win.Run(func(cx *Cx) {
		cx.SaveFile(context.Background(), SaveFileOptions{Name: "report..v2.csv"}, func(_ *Cx, file FileHandle, err error) {
			gotSave = file
			saveErr = err
		})
	})
	hc.Settle()
	if saveErr != nil || gotSave == nil || gotSave.Name() != "save.txt" {
		t.Fatalf("Cx.SaveFile = (%v, %v)", gotSave, saveErr)
	}
	if gotSave.(*fdSpyFile).closeCalls.Load() != 0 {
		t.Fatal("delivered save handle closed prematurely")
	}
}

func TestFileDialogSyncCancelBeforeImmediateResolveReturnsCanceled(t *testing.T) {
	t.Parallel()
	hc := newFDTestHC(t, nil, nil)
	ctx, cancel := context.WithCancel(context.Background())
	spy := &fdSpyFile{name: "race.txt"}
	plat := &fdStreamMockPlatform{
		onStreamOpen: func(_ context.Context, _ platform.OpenOptions, done func([]platform.FileHandle, error)) {
			// Synchronously cancel callerCtx and resolve immediately before AfterFunc can run.
			cancel()
			done([]platform.FileHandle{spy}, nil)
		},
	}
	hc.app.attachPlatform(plat)

	var gotFiles []FileHandle
	var gotErr error
	hc.app.OpenFiles(ctx, OpenFileOptions{Parent: hc.win}, func(files []FileHandle, err error) {
		gotFiles = files
		gotErr = err
	})
	hc.Settle()
	if !errors.Is(gotErr, ErrCanceled) || gotFiles != nil {
		t.Fatalf("sync cancel + resolve = (%v, %v), want (nil, ErrCanceled)", gotFiles, gotErr)
	}
	if spy.closeCalls.Load() != 1 {
		t.Fatalf("canceled handle close count = %d, want 1", spy.closeCalls.Load())
	}

	// Path rail must also skip constructing LocalFile on synchronous cancel.
	ctx2, cancel2 := context.WithCancel(context.Background())
	pathPlat := &fdPathMockPlatform{
		onOpen: func(_ context.Context, _ platform.OpenOptions, done func([]string, error)) {
			cancel2()
			done([]string{fdAbsPath(t, "skipped.txt")}, nil)
		},
	}
	hc.app.attachPlatform(pathPlat)
	var pathFiles []FileHandle
	var pathErr error
	hc.app.OpenFiles(ctx2, OpenFileOptions{Parent: hc.win}, func(files []FileHandle, err error) {
		pathFiles = files
		pathErr = err
	})
	hc.Settle()
	if !errors.Is(pathErr, ErrCanceled) || pathFiles != nil {
		t.Fatalf("path rail sync cancel = (%v, %v), want (nil, ErrCanceled)", pathFiles, pathErr)
	}
}

func TestFileDialogInterruptCallbackSyncCancelSkipsPlatform(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	cancelFired := false
	root := Div().ID("box").Style(NewStyle().Width(100).Height(80).Build()).OnPointer(func(_ *Cx, ev PointerEvent) bool {
		if ev.Phase == PointerCancel {
			cancelFired = true
			cancel()
		}
		return true
	})
	hc := newFDTestHC(t, nil, root)
	plat := &fdStreamMockPlatform{}
	hc.app.attachPlatform(plat)

	// Establish an active pressed pointer so modal interrupt emits PointerCancel synchronously.
	hc.win.sendPointer(PointerEvent{
		Phase:     PointerDown,
		Type:      PointerMouse,
		PointerID: MousePointerID,
		Primary:   true,
		Button:    PointerButtonPrimary,
		Position:  Point{X: 20, Y: 20},
	})

	var gotErr error
	var gotFiles []FileHandle
	hc.app.OpenFiles(ctx, OpenFileOptions{Parent: hc.win}, func(files []FileHandle, err error) {
		gotFiles = files
		gotErr = err
	})
	if !cancelFired {
		t.Fatal("expected PointerCancel during modal interrupt")
	}
	if plat.streamOpenCalls != 0 || plat.openCalls != 0 {
		t.Fatalf("platform must be skipped when interrupt callback cancels ctx: stream=%d path=%d", plat.streamOpenCalls, plat.openCalls)
	}
	hc.Settle()
	if !errors.Is(gotErr, ErrCanceled) || gotFiles != nil {
		t.Fatalf("result = (%v, %v), want (nil, ErrCanceled)", gotFiles, gotErr)
	}
	if hc.win.isBlockedByModalFilePanel() {
		t.Fatal("modal lock leaked after pre-launch cancel")
	}
}

func TestFileDialogCancelBeforePlatformDoneClosesHandlesAndReturnsCanceled(t *testing.T) {
	t.Parallel()
	hc := newFDTestHC(t, nil, nil)
	hc.HoldFileDialogs(true)
	ctx, cancel := context.WithCancel(context.Background())

	var gotFiles []FileHandle
	var gotErr error
	hc.app.OpenFiles(ctx, OpenFileOptions{Parent: hc.win}, func(files []FileHandle, err error) {
		gotFiles = files
		gotErr = err
	})
	pending := hc.PendingFileDialogs()
	if len(pending) != 1 {
		t.Fatalf("pending len = %d, want 1", len(pending))
	}
	cancel()
	if !pending[0].Canceled() {
		t.Fatal("expected PendingFileDialog.Canceled() == true")
	}
	spy := &fdSpyFile{name: "late.txt"}
	if !pending[0].ResolveOpen([]any{spy}, nil) {
		t.Fatal("first ResolveOpen returned false")
	}
	hc.Settle()
	if !errors.Is(gotErr, ErrCanceled) || gotFiles != nil {
		t.Fatalf("result = (%v, %v), want (nil, ErrCanceled)", gotFiles, gotErr)
	}
	if spy.closeCalls.Load() != 1 {
		t.Fatalf("spy close count = %d, want 1", spy.closeCalls.Load())
	}
}

func TestFileDialogPlatformDoneQueuedBeforeCancelClosesHandlesAndReturnsCanceled(t *testing.T) {
	t.Parallel()
	hc := newFDTestHC(t, nil, nil)
	ctx, cancel := context.WithCancel(context.Background())
	spy := &fdSpyFile{name: "queued.txt"}
	var savedDone func([]platform.FileHandle, error)
	plat := &fdStreamMockPlatform{
		onStreamOpen: func(_ context.Context, _ platform.OpenOptions, done func([]platform.FileHandle, error)) {
			savedDone = done
		},
	}
	hc.app.attachPlatform(plat)

	var gotFiles []FileHandle
	var gotErr error
	hc.app.OpenFiles(ctx, OpenFileOptions{Parent: hc.win}, func(files []FileHandle, err error) {
		gotFiles = files
		gotErr = err
	})
	if savedDone == nil {
		t.Fatal("expected platform callback captured")
	}
	// Platform posts result to extPosts first, then caller cancels BEFORE UI drains extPosts.
	savedDone([]platform.FileHandle{spy}, nil)
	cancel()
	hc.Settle()
	if !errors.Is(gotErr, ErrCanceled) || gotFiles != nil {
		t.Fatalf("queued-before-cancel = (%v, %v), want (nil, ErrCanceled)", gotFiles, gotErr)
	}
	if spy.closeCalls.Load() != 1 {
		t.Fatalf("spy close count = %d, want 1", spy.closeCalls.Load())
	}
}

func TestFileDialogCancelAfterDeliveredDoesNotCloseUserHandles(t *testing.T) {
	t.Parallel()
	hc := newFDTestHC(t, nil, nil)
	ctx, cancel := context.WithCancel(context.Background())
	spy := &fdSpyFile{name: "user-owned.txt"}
	hc.StubOpenFiles([]any{spy}, nil)

	var calls int
	var got []FileHandle
	hc.app.OpenFiles(ctx, OpenFileOptions{Parent: hc.win}, func(files []FileHandle, err error) {
		calls++
		if err != nil {
			t.Errorf("unexpected err: %v", err)
		}
		got = files
	})
	hc.Settle()
	if calls != 1 || len(got) != 1 || got[0] != spy {
		t.Fatalf("delivered = (calls=%d, got=%v)", calls, got)
	}
	cancel()
	hc.Settle()
	if calls != 1 || spy.closeCalls.Load() != 0 {
		t.Fatalf("post-delivery cancel mutated state: calls=%d close=%d", calls, spy.closeCalls.Load())
	}
}

func TestFileDialogOwnerWindowCloseWhileAppAliveDeliversCanceledOnce(t *testing.T) {
	t.Parallel()
	app := NewApp()
	defer app.closeApp()
	hcOwner := newHeadlessCore(corebridge.HeadlessConfig{App: app, Root: Div()})
	hcKeep := newFDTestHC(t, app, Div())
	hcKeep.HoldFileDialogs(true)

	var calls int
	var gotErr error
	var gotOffline bool
	hcOwner.win.Run(func(cx *Cx) {
		cx.OpenFiles(context.Background(), OpenFileOptions{}, func(cbCx *Cx, files []FileHandle, err error) {
			calls++
			gotErr = err
			gotOffline = cbCx != nil && cbCx.offline != nil
			if files != nil {
				t.Errorf("expected nil files, got %v", files)
			}
		})
	})
	pending := hcKeep.PendingFileDialogs()
	if len(pending) != 1 {
		t.Fatalf("pending = %d, want 1", len(pending))
	}
	// Close owner window while App remains alive.
	hcOwner.Close()
	if !pending[0].Canceled() {
		t.Fatal("expected pending dialog canceled after owner window close")
	}
	spy := &fdSpyFile{name: "owner-dead.txt"}
	if !pending[0].ResolveOpen([]any{spy}, nil) {
		t.Fatal("ResolveOpen returned false")
	}
	hcKeep.Settle()
	if calls != 1 || !errors.Is(gotErr, ErrCanceled) || !gotOffline || spy.closeCalls.Load() != 1 {
		t.Fatalf("owner close delivery: calls=%d err=%v offline=%v spyClose=%d", calls, gotErr, gotOffline, spy.closeCalls.Load())
	}
}

func TestFileDialogOwnerNodeUnmountWhileAppAliveDeliversCanceledOnce(t *testing.T) {
	t.Parallel()
	show := NewState(true)
	var savedCx *Cx
	child := Mount(func(*InitContext) *fdOwnerComp {
		return &fdOwnerComp{onRender: func(cx *Cx) {
			if !cx.app.isVerifyReadOnly() {
				savedCx = cx
			}
		}}
	})
	root := Func(func(cx *Cx) Element {
		if !show.Get(cx) {
			return Div()
		}
		return child
	})
	hc := newFDTestHC(t, nil, root)
	hc.HoldFileDialogs(true)

	var calls int
	var gotErr error
	var gotOffline bool
	if savedCx == nil {
		t.Fatal("expected component Cx captured")
	}
	// Open a Cx-scoped dialog using a live callback Cx via buildAsyncCallbackCx on the mounted slot.
	slot := savedCx.scope.(*componentSlot)
	cbCx, ok := hc.win.buildAsyncCallbackCx(slot, slot.ownerNodeID)
	if !ok {
		t.Fatal("buildAsyncCallbackCx failed")
	}
	cbCx.OpenFiles(context.Background(), OpenFileOptions{}, func(rcx *Cx, files []FileHandle, err error) {
		calls++
		gotErr = err
		gotOffline = rcx != nil && rcx.offline != nil
		if files != nil {
			t.Errorf("expected nil files, got %v", files)
		}
	})
	pending := hc.PendingFileDialogs()
	if len(pending) != 1 {
		t.Fatalf("pending = %d, want 1", len(pending))
	}
	// Unmount the owner node while Window & App remain alive.
	show.Set(false)
	hc.Frame()
	if !pending[0].Canceled() {
		t.Fatal("expected pending dialog canceled after owner node unmount")
	}
	spy := &fdSpyFile{name: "unmount.txt"}
	if !pending[0].ResolveOpen([]any{spy}, nil) {
		t.Fatal("ResolveOpen returned false")
	}
	hc.Settle()
	if calls != 1 || !errors.Is(gotErr, ErrCanceled) || !gotOffline || spy.closeCalls.Load() != 1 {
		t.Fatalf("unmount delivery: calls=%d err=%v offline=%v spyClose=%d", calls, gotErr, gotOffline, spy.closeCalls.Load())
	}
}

type fdOwnerComp struct {
	onRender func(*Cx)
}

func (c *fdOwnerComp) Build(cx *Cx) Element {
	if c.onRender != nil {
		c.onRender(cx)
	}
	return Div().ID("owner-child").Style(NewStyle().Width(40).Height(20).Build())
}

func TestFileDialogBareWindowCloseCancelsPanel(t *testing.T) {
	t.Parallel()
	app := NewApp()
	defer app.closeApp()
	hcKeep := newFDTestHC(t, app, Div())

	bare := &Window{id: nextWindowID.Add(1), app: app}
	bare.async.init()
	app.windows = append(app.windows, bare)

	var panelCtxErr func() error
	var savedDone func([]platform.FileHandle, error)
	plat := &fdStreamMockPlatform{
		onStreamOpen: func(ctx context.Context, _ platform.OpenOptions, done func([]platform.FileHandle, error)) {
			panelCtxErr = ctx.Err
			savedDone = done
		},
	}
	app.attachPlatform(plat)

	var gotErr error
	app.OpenFiles(context.Background(), OpenFileOptions{Parent: bare}, func(_ []FileHandle, err error) {
		gotErr = err
	})
	if panelCtxErr == nil || panelCtxErr() != nil {
		t.Fatal("expected live panelCtx before bare window close")
	}
	if pv := app.closeBareWindowCollectPanic(bare); pv != nil {
		t.Fatalf("closeBareWindowCollectPanic panicked: %v", pv)
	}
	if panelCtxErr() == nil {
		t.Fatal("expected bare window close to cancel panelCtx")
	}
	savedDone(nil, nil)
	hcKeep.Settle()
	if !errors.Is(gotErr, ErrCanceled) {
		t.Fatalf("bare window close err = %v, want ErrCanceled", gotErr)
	}
}

func TestFileDialogCrossWindowOwnerCloseUnblocksParentOnNativeDismiss(t *testing.T) {
	t.Parallel()
	app := NewApp()
	defer app.closeApp()
	hcOwner := newHeadlessCore(corebridge.HeadlessConfig{App: app, Root: Div()})
	hcParent := newFDTestHC(t, app, Div())
	hcParent.HoldFileDialogs(true)

	var calls int
	var gotErr error
	hcOwner.win.Run(func(cx *Cx) {
		cx.OpenFiles(context.Background(), OpenFileOptions{Parent: hcParent.win}, func(_ *Cx, _ []FileHandle, err error) {
			calls++
			gotErr = err
		})
	})
	if !hcParent.win.isBlockedByModalFilePanel() || hcOwner.win.isBlockedByModalFilePanel() {
		t.Fatal("expected parent blocked and owner unblocked")
	}
	pending := hcParent.PendingFileDialogs()
	if len(pending) != 1 {
		t.Fatalf("pending = %d, want 1", len(pending))
	}
	// Closing owner cancels panel, but parent MUST stay blocked until native dismissal completes.
	hcOwner.Close()
	if !pending[0].Canceled() {
		t.Fatal("expected pending dialog canceled after owner close")
	}
	if !hcParent.win.isBlockedByModalFilePanel() {
		t.Fatal("parent must remain modal-blocked until native dismiss")
	}
	pending[0].CompleteNativeClose()
	hcParent.Settle()
	if hcParent.win.isBlockedByModalFilePanel() {
		t.Fatal("parent remained modal-blocked after native dismiss")
	}
	if calls != 1 || !errors.Is(gotErr, ErrCanceled) {
		t.Fatalf("cross-window close delivery = (calls=%d, err=%v), want (1, ErrCanceled)", calls, gotErr)
	}
}

func TestAppCloseAbortsAllAsyncServicesSilently(t *testing.T) {
	t.Parallel()
	app := NewApp()
	hc := newHeadlessCore(corebridge.HeadlessConfig{App: app, Root: Div()})
	unconsumed := &fdSpyFile{name: "unconsumed.txt"}
	hc.HoldFileDialogs(true)

	var doneCalls int
	app.OpenFiles(context.Background(), OpenFileOptions{Parent: hc.win}, func([]FileHandle, error) {
		doneCalls++
	})
	hc.StubOpenFiles([]any{unconsumed}, nil)
	pend := hc.PendingFileDialogs()[0]

	app.closeApp()
	if doneCalls != 0 {
		t.Fatalf("App.Close must abort file dialogs silently, got doneCalls=%d", doneCalls)
	}
	if unconsumed.closeCalls.Load() != 1 {
		t.Fatalf("unconsumed stub handle close count = %d, want 1", unconsumed.closeCalls.Load())
	}
	// Stale ResolveOpen after App.Close returns false and does not close caller's handle.
	late := &fdSpyFile{name: "late.txt"}
	if pend.ResolveOpen([]any{late}, nil) || late.closeCalls.Load() != 0 {
		t.Fatalf("stale ResolveOpen after App.Close behaved unexpectedly: close=%d", late.closeCalls.Load())
	}
}

func TestUnownedFileDialogRejectsLaterWindowDialog(t *testing.T) {
	t.Parallel()
	hc := newFDTestHC(t, nil, nil)
	hc.HoldFileDialogs(true)

	hc.app.OpenFiles(context.Background(), OpenFileOptions{Parent: nil}, func([]FileHandle, error) {})
	var secondErr error
	hc.app.OpenFiles(context.Background(), OpenFileOptions{Parent: hc.win}, func(_ []FileHandle, err error) {
		secondErr = err
	})
	hc.Settle()
	if !errors.Is(secondErr, ErrUnavailable) {
		t.Fatalf("window dialog while unowned active = %v, want ErrUnavailable", secondErr)
	}
}

func TestWindowFileDialogRejectsLaterUnownedDialog(t *testing.T) {
	t.Parallel()
	hc := newFDTestHC(t, nil, nil)
	hc.HoldFileDialogs(true)

	hc.app.OpenFiles(context.Background(), OpenFileOptions{Parent: hc.win}, func([]FileHandle, error) {})
	var secondErr error
	hc.app.SaveFile(context.Background(), SaveFileOptions{Parent: nil}, func(_ FileHandle, err error) {
		secondErr = err
	})
	hc.Settle()
	if !errors.Is(secondErr, ErrUnavailable) {
		t.Fatalf("unowned dialog while window dialog active = %v, want ErrUnavailable", secondErr)
	}
}

func TestFileDialogBackendSingleGlobalSlotReturnsUnavailable(t *testing.T) {
	t.Parallel()
	app := NewApp()
	defer app.closeApp()
	hc1 := newFDTestHC(t, app, Div())
	hc2 := newFDTestHC(t, app, Div())

	// Simulate Win32/Web single-global-slot backend returning ErrUnavailable for a second window.
	var busy bool
	var w1Done func([]string, error)
	plat := &fdPathMockPlatform{
		onOpen: func(_ context.Context, _ platform.OpenOptions, done func([]string, error)) {
			if busy {
				done(nil, fmt.Errorf("single global slot busy: %w", platform.ErrUnavailable))
				return
			}
			busy = true
			w1Done = done
		},
	}
	app.attachPlatform(plat)

	var w1Err, w2Err error
	app.OpenFiles(context.Background(), OpenFileOptions{Parent: hc1.win}, func(_ []FileHandle, err error) {
		w1Err = err
	})
	app.OpenFiles(context.Background(), OpenFileOptions{Parent: hc2.win}, func(_ []FileHandle, err error) {
		w2Err = err
	})
	hc2.Settle()
	if !errors.Is(w2Err, ErrUnavailable) {
		t.Fatalf("w2 err = %v, want ErrUnavailable", w2Err)
	}
	if hc2.win.isBlockedByModalFilePanel() {
		t.Fatal("w2 must not remain modal-blocked after backend ErrUnavailable")
	}
	if !hc1.win.isBlockedByModalFilePanel() {
		t.Fatal("w1 must remain modal-blocked while its dialog is open")
	}
	w1Done(nil, nil)
	hc1.Settle()
	if w1Err != nil || hc1.win.isBlockedByModalFilePanel() {
		t.Fatalf("w1 finish: err=%v blocked=%v", w1Err, hc1.win.isBlockedByModalFilePanel())
	}
}

func TestFileDialogRejectsEmptyAndNULPathElements(t *testing.T) {
	t.Parallel()
	hc := newFDTestHC(t, nil, nil)
	good := fdAbsPath(t, "good.txt")
	for _, tc := range []struct {
		name  string
		paths []string
	}{
		{"empty-element", []string{good, ""}},
		{"nul-element", []string{good, good + "\x00tail"}},
		{"relative-element", []string{"relative/file.txt"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			subHC := newFDTestHC(t, nil, nil)
			plat := &fdPathMockPlatform{
				onOpen: func(_ context.Context, _ platform.OpenOptions, done func([]string, error)) {
					done(tc.paths, nil)
				},
			}
			subHC.app.attachPlatform(plat)
			var got []FileHandle
			var gotErr error
			subHC.app.OpenFiles(context.Background(), OpenFileOptions{Parent: subHC.win}, func(files []FileHandle, err error) {
				got = files
				gotErr = err
			})
			subHC.Settle()
			if !errors.Is(gotErr, ErrInvalidInput) || got != nil {
				t.Fatalf("%s = (%v, %v), want (nil, ErrInvalidInput)", tc.name, got, gotErr)
			}
		})
	}

	// SaveFile rejects NUL and relative paths too, and deduplicates OpenFiles cleaned paths.
	platSave := &fdPathMockPlatform{
		onSave: func(_ context.Context, _ platform.SaveOptions, done func(string, error)) {
			done(good+"\x00bad", nil)
		},
		onOpen: func(_ context.Context, _ platform.OpenOptions, done func([]string, error)) {
			done([]string{good, filepath.Join(filepath.Dir(good), ".", filepath.Base(good))}, nil)
		},
	}
	hc.app.attachPlatform(platSave)
	var saveErr error
	hc.app.SaveFile(context.Background(), SaveFileOptions{Parent: hc.win}, func(_ FileHandle, err error) {
		saveErr = err
	})
	hc.Settle()
	if !errors.Is(saveErr, ErrInvalidInput) {
		t.Fatalf("SaveFile NUL path err = %v, want ErrInvalidInput", saveErr)
	}
	var dedupFiles []FileHandle
	var dedupErr error
	hc.app.OpenFiles(context.Background(), OpenFileOptions{Parent: hc.win}, func(files []FileHandle, err error) {
		dedupFiles = files
		dedupErr = err
	})
	hc.Settle()
	if dedupErr != nil || len(dedupFiles) != 1 || dedupFiles[0].Path() != filepath.Clean(good) {
		t.Fatalf("dedup path rail = (%v, %v)", dedupFiles, dedupErr)
	}
	_ = dedupFiles[0].Close()
}

func TestFileDialogStreamAndResolveDedupAndRejectNULPath(t *testing.T) {
	t.Parallel()
	hc := newFDTestHC(t, nil, nil)
	hc.HoldFileDialogs(true)

	// 1. ResolveOpen deduplicates duplicate handle references and drops nil.
	f1 := &fdSpyFile{name: "dup.txt", path: "/tmp/dup.txt"}
	var got []FileHandle
	var gotErr error
	hc.app.OpenFiles(context.Background(), OpenFileOptions{Parent: hc.win}, func(files []FileHandle, err error) {
		got = files
		gotErr = err
	})
	p1 := hc.PendingFileDialogs()[0]
	if !p1.ResolveOpen([]any{f1, nil, f1}, nil) {
		t.Fatal("ResolveOpen returned false")
	}
	hc.Settle()
	if gotErr != nil || len(got) != 1 || got[0] != f1 || f1.closeCalls.Load() != 0 {
		t.Fatalf("ResolveOpen dedup = (%v, %v, close=%d)", got, gotErr, f1.closeCalls.Load())
	}

	// 2. ResolveOpen rejects any handle whose non-empty Path() contains NUL and closes all handles once.
	good := &fdSpyFile{name: "ok.txt", path: "/tmp/ok.txt"}
	bad := &fdSpyFile{name: "bad.txt", path: "/tmp/a\x00b.txt"}
	var badErr error
	hc.app.OpenFiles(context.Background(), OpenFileOptions{Parent: hc.win}, func(files []FileHandle, err error) {
		if files != nil {
			t.Errorf("expected nil files on NUL reject")
		}
		badErr = err
	})
	p2 := hc.PendingFileDialogs()[0]
	if !p2.ResolveOpen([]any{good, bad, bad}, nil) {
		t.Fatal("ResolveOpen NUL case returned false")
	}
	hc.Settle()
	if !errors.Is(badErr, ErrInvalidInput) || good.closeCalls.Load() != 1 || bad.closeCalls.Load() != 1 {
		t.Fatalf("NUL reject = (err=%v, goodClose=%d, badClose=%d)", badErr, good.closeCalls.Load(), bad.closeCalls.Load())
	}
}

func TestSaveFileUserCancelReturnsNilNilBeforePathValidation(t *testing.T) {
	t.Parallel()
	hc := newFDTestHC(t, nil, nil)
	plat := &fdPathMockPlatform{
		onSave: func(_ context.Context, _ platform.SaveOptions, done func(string, error)) {
			done("", nil)
		},
	}
	hc.app.attachPlatform(plat)

	var gotFile FileHandle
	var gotErr error
	var called bool
	hc.app.SaveFile(context.Background(), SaveFileOptions{Parent: hc.win}, func(file FileHandle, err error) {
		called = true
		gotFile = file
		gotErr = err
	})
	hc.Settle()
	if !called || gotFile != nil || gotErr != nil {
		t.Fatalf("SaveFile user cancel = (called=%v, file=%v, err=%v), want (true, nil, nil)", called, gotFile, gotErr)
	}
}

func TestStubFileDialogUnconsumedHandlesClosedOnAppClose(t *testing.T) {
	t.Parallel()
	hc := newHeadlessCore(corebridge.HeadlessConfig{Root: Div()})
	openF := &fdSpyFile{name: "open-unconsumed"}
	saveF := &fdSpyFile{name: "save-unconsumed"}
	errF := &fdSpyFile{name: "err-immediate"}
	hc.StubOpenFiles([]any{openF}, nil)
	hc.StubSaveFile(saveF, nil)
	// Non-nil error on StubOpenFiles closes files immediately on enqueue.
	hc.StubOpenFiles([]any{errF}, ErrUnavailable)
	if errF.closeCalls.Load() != 1 {
		t.Fatalf("errF closeCalls = %d, want 1", errF.closeCalls.Load())
	}
	if openF.closeCalls.Load() != 0 || saveF.closeCalls.Load() != 0 {
		t.Fatal("queued handles closed prematurely")
	}
	hc.Close()
	if openF.closeCalls.Load() != 1 || saveF.closeCalls.Load() != 1 {
		t.Fatalf("unconsumed close counts: open=%d save=%d, want 1/1", openF.closeCalls.Load(), saveF.closeCalls.Load())
	}
	// Stubbing on closed or nil headlessCore closes passed handles immediately.
	closedF := &fdSpyFile{name: "closed-hc"}
	hc.StubOpenFiles([]any{closedF}, nil)
	var nilHC *headlessCore
	nilF := &fdSpyFile{name: "nil-hc"}
	nilHC.StubSaveFile(nilF, nil)
	if closedF.closeCalls.Load() != 1 || nilF.closeCalls.Load() != 1 {
		t.Fatalf("closed/nil stub close counts: closed=%d nil=%d, want 1/1", closedF.closeCalls.Load(), nilF.closeCalls.Load())
	}
}

func TestPendingFileDialogDuplicateResolveDoesNotCloseDeliveredHandle(t *testing.T) {
	t.Parallel()
	hc := newFDTestHC(t, nil, nil)
	hc.HoldFileDialogs(true)
	var appErrs []error
	hc.app.OnError(func(err error) { appErrs = append(appErrs, err) })

	var calls int
	hc.app.OpenFiles(context.Background(), OpenFileOptions{Parent: hc.win}, func(_ []FileHandle, _ error) {
		calls++
	})
	pend := hc.PendingFileDialogs()[0]
	first := &fdSpyFile{name: "first"}
	second := &fdSpyFile{name: "second"}
	// Wrong-kind ResolveSave fails without settling or closing.
	if pend.ResolveSave(second, nil) {
		t.Fatal("ResolveSave on open dialog must return false")
	}
	if second.closeCalls.Load() != 0 {
		t.Fatal("mismatched ResolveSave closed caller handle")
	}
	if !pend.ResolveOpen([]any{first}, nil) {
		t.Fatal("first ResolveOpen returned false")
	}
	if pend.ResolveOpen([]any{second}, nil) {
		t.Fatal("duplicate ResolveOpen must return false")
	}
	hc.Settle()
	if calls != 1 || first.closeCalls.Load() != 0 || second.closeCalls.Load() != 0 {
		t.Fatalf("calls=%d firstClose=%d secondClose=%d", calls, first.closeCalls.Load(), second.closeCalls.Load())
	}
	if len(appErrs) < 2 {
		t.Fatalf("expected diagnostic App.OnError records, got %v", appErrs)
	}
}

func TestFileDialogDuplicateMockPlatformCallbackRecordsErrorWithoutClosingHandles(t *testing.T) {
	t.Parallel()
	hc := newFDTestHC(t, nil, nil)
	var appErrs []error
	hc.app.OnError(func(err error) { appErrs = append(appErrs, err) })

	first := &fdSpyFile{name: "first"}
	second := &fdSpyFile{name: "second"}
	plat := &fdStreamMockPlatform{
		onStreamOpen: func(_ context.Context, _ platform.OpenOptions, done func([]platform.FileHandle, error)) {
			done([]platform.FileHandle{first}, nil)
			done([]platform.FileHandle{second}, nil)
		},
	}
	hc.app.attachPlatform(plat)

	var calls int
	hc.app.OpenFiles(context.Background(), OpenFileOptions{Parent: hc.win}, func(files []FileHandle, err error) {
		calls++
		if err != nil || len(files) != 1 || files[0] != first {
			t.Errorf("unexpected first delivery: %v %v", files, err)
		}
	})
	hc.Settle()
	if calls != 1 || first.closeCalls.Load() != 0 || second.closeCalls.Load() != 0 {
		t.Fatalf("duplicate mock callback: calls=%d firstClose=%d secondClose=%d", calls, first.closeCalls.Load(), second.closeCalls.Load())
	}
	if !slices.ContainsFunc(appErrs, func(err error) bool { return errors.Is(err, errDuplicateFileDialogCallback) }) {
		t.Fatalf("expected errDuplicateFileDialogCallback in %v", appErrs)
	}
}

func TestFileDialogReservesBeforeModalInterruptFlush(t *testing.T) {
	t.Parallel()
	var hc *headlessCore
	var reentrantErr error
	root := Div().ID("box").Style(NewStyle().Width(100).Height(80).Build()).OnPointer(func(_ *Cx, ev PointerEvent) bool {
		if ev.Phase == PointerCancel {
			hc.app.OpenFiles(context.Background(), OpenFileOptions{Parent: hc.win}, func(_ []FileHandle, err error) {
				reentrantErr = err
			})
		}
		return true
	})
	hc = newFDTestHC(t, nil, root)
	hc.HoldFileDialogs(true)

	hc.win.sendPointer(PointerEvent{
		Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID,
		Primary: true, Button: PointerButtonPrimary, Position: Point{X: 10, Y: 10},
	})
	hc.app.OpenFiles(context.Background(), OpenFileOptions{Parent: hc.win}, func([]FileHandle, error) {})
	hc.Settle()
	if !errors.Is(reentrantErr, ErrUnavailable) {
		t.Fatalf("reentrant OpenFiles during modal interrupt = %v, want ErrUnavailable", reentrantErr)
	}
	if len(hc.PendingFileDialogs()) != 1 {
		t.Fatalf("expected only first dialog reserved, got %d", len(hc.PendingFileDialogs()))
	}
}

func TestFileDialogPhaseLifecycleAndPreCancelPrecedence(t *testing.T) {
	t.Parallel()
	hc := newFDTestHC(t, nil, nil)

	// Pre-canceled ctx strictly wins over invalid Parent and invalid Options.
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	otherApp := NewApp()
	defer otherApp.closeApp()
	otherHC := newFDTestHC(t, otherApp, Div())

	var openErr, saveErr error
	hc.app.OpenFiles(canceledCtx, OpenFileOptions{
		Title:           "bad\x00title",
		AllowedSuffixes: []string{"\x00"},
		Parent:          otherHC.win,
	}, func(_ []FileHandle, err error) { openErr = err })
	hc.app.SaveFile(canceledCtx, SaveFileOptions{
		Name:   "../escape",
		Parent: otherHC.win,
	}, func(_ FileHandle, err error) { saveErr = err })
	hc.Settle()
	if !errors.Is(openErr, ErrCanceled) || !errors.Is(saveErr, ErrCanceled) {
		t.Fatalf("pre-cancel precedence = (%v, %v), want ErrCanceled/ErrCanceled", openErr, saveErr)
	}

	// Calling OpenFiles during Build phase panics with lifecyclePhaseError.
	var buildPanic any
	hc.app.withPhase(phaseBuild, func() {
		buildPanic = callRecover(func() {
			hc.app.OpenFiles(context.Background(), OpenFileOptions{}, func([]FileHandle, error) {})
		})
	})
	if _, ok := buildPanic.(lifecyclePhaseError); !ok {
		t.Fatalf("OpenFiles during phaseBuild panic = %T (%v), want lifecyclePhaseError", buildPanic, buildPanic)
	}

	// Offline Cx safely no-ops without launching a dialog.
	offlineCx := &Cx{app: hc.app, win: hc.win, offline: &offlineNodeCtx{}}
	hc.HoldFileDialogs(true)
	offlineCx.OpenFiles(context.Background(), OpenFileOptions{}, func(*Cx, []FileHandle, error) {
		t.Error("offline Cx.OpenFiles must not run callback")
	})
	offlineCx.SaveFile(context.Background(), SaveFileOptions{}, func(*Cx, FileHandle, error) {
		t.Error("offline Cx.SaveFile must not run callback")
	})
	if len(hc.PendingFileDialogs()) != 0 {
		t.Fatal("offline Cx created pending dialog")
	}
}

func TestFileDialogOptionValidationAndDirectoryRouting(t *testing.T) {
	t.Parallel()
	hc := newFDTestHC(t, nil, nil)
	otherApp := NewApp()
	defer otherApp.closeApp()
	otherHC := newFDTestHC(t, otherApp, Div())

	checkInvalidOpen := func(name string, opts OpenFileOptions) {
		t.Helper()
		var got error
		hc.app.OpenFiles(context.Background(), opts, func(_ []FileHandle, err error) { got = err })
		hc.Settle()
		if !errors.Is(got, ErrInvalidInput) {
			t.Errorf("%s: got %v, want ErrInvalidInput", name, got)
		}
	}
	checkInvalidSave := func(name string, opts SaveFileOptions) {
		t.Helper()
		var got error
		hc.app.SaveFile(context.Background(), opts, func(_ FileHandle, err error) { got = err })
		hc.Settle()
		if !errors.Is(got, ErrInvalidInput) {
			t.Errorf("%s: got %v, want ErrInvalidInput", name, got)
		}
	}

	checkInvalidOpen("cross-app-parent", OpenFileOptions{Parent: otherHC.win})
	checkInvalidOpen("nul-title", OpenFileOptions{Title: "a\x00b", Parent: hc.win})
	checkInvalidOpen("empty-suffix", OpenFileOptions{AllowedSuffixes: []string{""}, Parent: hc.win})
	checkInvalidOpen("dot-suffix", OpenFileOptions{AllowedSuffixes: []string{"."}, Parent: hc.win})
	checkInvalidOpen("slash-suffix", OpenFileOptions{AllowedSuffixes: []string{"a/b"}, Parent: hc.win})
	checkInvalidSave("nul-dir", SaveFileOptions{Directory: "/tmp\x00x", Parent: hc.win})
	checkInvalidSave("slash-name", SaveFileOptions{Name: "a/b.txt", Parent: hc.win})
	checkInvalidSave("backslash-name", SaveFileOptions{Name: `a\b.txt`, Parent: hc.win})
	checkInvalidSave("dot-name", SaveFileOptions{Name: ".", Parent: hc.win})
	checkInvalidSave("dotdot-name", SaveFileOptions{Name: "..", Parent: hc.win})

	// Suffix normalization, dedup, caller-slice mutation isolation, and Directories -> path rail routing.
	plat := &fdStreamMockPlatform{}
	plat.onOpen = func(_ context.Context, _ platform.OpenOptions, done func([]string, error)) {
		done([]string{t.TempDir()}, nil)
	}
	hc.app.attachPlatform(plat)
	rawSuffixes := []string{".PNG", "png", "JPG"}
	var dirFiles []FileHandle
	var dirErr error
	hc.app.OpenFiles(context.Background(), OpenFileOptions{
		Title:           "Pick Dir",
		Directories:     true,
		AllowedSuffixes: rawSuffixes,
		Parent:          hc.win,
	}, func(files []FileHandle, err error) {
		dirFiles = files
		dirErr = err
	})
	rawSuffixes[0] = "MUTATED"
	hc.Settle()
	if dirErr != nil || len(dirFiles) != 1 {
		t.Fatalf("Directories OpenFiles = (%v, %v)", dirFiles, dirErr)
	}
	if plat.openCalls != 1 || plat.streamOpenCalls != 0 {
		t.Fatalf("Directories must route to path rail: path=%d stream=%d", plat.openCalls, plat.streamOpenCalls)
	}
	if !slices.Equal(plat.lastOpen.AllowedSuffixes, []string{".png", ".jpg"}) {
		t.Fatalf("normalized suffixes = %v, want [.png .jpg]", plat.lastOpen.AllowedSuffixes)
	}
	if plat.lastOpen.Appearance != platform.WindowAppearanceSystem {
		t.Fatalf("Appearance = %v, want WindowAppearanceSystem", plat.lastOpen.Appearance)
	}
	if dirFiles[0].Size() != -1 {
		t.Fatalf("directory handle Size = %d, want -1", dirFiles[0].Size())
	}
	if _, err := dirFiles[0].OpenRead(); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("directory OpenRead = %v, want ErrUnsupported", err)
	}
	_ = dirFiles[0].Close()
}

func TestFileDialogTokenHandoffShallowCopyAndPanicIsolation(t *testing.T) {
	t.Parallel()
	hc := newFDTestHC(t, nil, nil)
	hc.HoldFileDialogs(true)

	// 1. Shallow-copy isolation on handoff.
	f1 := &fdSpyFile{name: "f1"}
	f2 := &fdSpyFile{name: "f2"}
	callerSlice := []any{f1, f2}
	var delivered []FileHandle
	hc.app.OpenFiles(context.Background(), OpenFileOptions{Parent: hc.win}, func(files []FileHandle, err error) {
		if err != nil {
			t.Errorf("unexpected err: %v", err)
		}
		delivered = files
	})
	p1 := hc.PendingFileDialogs()[0]
	p1.ResolveOpen(callerSlice, nil)
	callerSlice[0] = nil
	hc.Settle()
	if len(delivered) != 2 || delivered[0] != f1 || delivered[1] != f2 {
		t.Fatalf("shallow copy isolation failed: %v", delivered)
	}
	if p1.Canceled() {
		t.Fatal("normally settled PendingFileDialog must report Canceled() == false")
	}

	// 2. Panic isolation when closing rejected handles: second handle still closes, done still gets ErrCanceled, first panic re-thrown.
	ctx, cancel := context.WithCancel(context.Background())
	pBoom := &fdSpyFile{name: "boom", panicMsg: "close-boom"}
	pSurvivor := &fdSpyFile{name: "survivor"}
	var gotErr error
	hc.app.OpenFiles(ctx, OpenFileOptions{Parent: hc.win}, func(_ []FileHandle, err error) {
		gotErr = err
	})
	p2 := hc.PendingFileDialogs()[0]
	cancel()
	p2.ResolveOpen([]any{pBoom, pSurvivor}, nil)
	pv := callRecover(hc.Settle)
	if pv != "close-boom" {
		t.Fatalf("panic = %v, want close-boom", pv)
	}
	if pBoom.closeCalls.Load() != 1 || pSurvivor.closeCalls.Load() != 1 {
		t.Fatalf("close counts: boom=%d survivor=%d, want 1/1", pBoom.closeCalls.Load(), pSurvivor.closeCalls.Load())
	}
	if !errors.Is(gotErr, ErrCanceled) {
		t.Fatalf("done err = %v, want ErrCanceled", gotErr)
	}
	if !p2.Canceled() {
		t.Fatal("canceled PendingFileDialog must report Canceled() == true after settlement")
	}
}

func TestFileDialogCloseReentrantAppShutdownSilencesDone(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		panicMsg string
	}{
		{name: "no_panic"},
		{name: "with_panic", panicMsg: "reentrant-close-boom"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			hc := newFDTestHC(t, nil, nil)
			hc.HoldFileDialogs(true)

			ctx, cancel := context.WithCancel(context.Background())
			doneCalls := 0
			hc.app.OpenFiles(ctx, OpenFileOptions{Parent: hc.win}, func([]FileHandle, error) {
				doneCalls++
			})
			pend := hc.PendingFileDialogs()[0]
			reentrantFile := &fdSpyFile{
				name:     "close-app.txt",
				panicMsg: tc.panicMsg,
				onClose: func() {
					hc.app.closeApp()
				},
			}
			cancel()
			pend.ResolveOpen([]any{reentrantFile}, nil)
			pv := callRecover(hc.Settle)
			if tc.panicMsg == "" {
				if pv != nil {
					t.Fatalf("unexpected panic: %v", pv)
				}
			} else if pv != tc.panicMsg {
				t.Fatalf("panic = %v, want %q", pv, tc.panicMsg)
			}
			if doneCalls != 0 {
				t.Fatalf("doneCalls = %d after reentrant App.Close in Close(), want 0", doneCalls)
			}
			if got := reentrantFile.closeCalls.Load(); got != 1 {
				t.Fatalf("reentrantFile closeCalls = %d, want 1", got)
			}
		})
	}
}

func TestFileDialogPathReentrantAppShutdownSilencesDoneAndReleasesHandles(t *testing.T) {
	t.Parallel()
	hc := newFDTestHC(t, nil, nil)
	hc.HoldFileDialogs(true)

	doneCalls := 0
	hc.app.OpenFiles(context.Background(), OpenFileOptions{Parent: hc.win}, func([]FileHandle, error) {
		doneCalls++
	})
	pend := hc.PendingFileDialogs()[0]
	reentrantFile := &fdSpyFile{
		name: "path-close-app.txt",
		path: "/tmp/path-close-app.txt",
		onPath: func() {
			hc.app.closeApp()
		},
	}
	pend.ResolveOpen([]any{reentrantFile}, nil)
	hc.Settle()
	if doneCalls != 0 {
		t.Fatalf("doneCalls = %d after reentrant App.Close in Path(), want 0", doneCalls)
	}
	if got := reentrantFile.closeCalls.Load(); got != 1 {
		t.Fatalf("framework must close unreleased handle once on Path() App.Close, got %d", got)
	}
}

func TestFileDialogPathReentrantCancelParentOwnerAndAppClose(t *testing.T) {
	t.Parallel()

	t.Run("caller_cancel", func(t *testing.T) {
		t.Parallel()
		hc := newFDTestHC(t, nil, nil)
		hc.HoldFileDialogs(true)

		ctx, cancel := context.WithCancel(context.Background())
		var doneCalls, successCalls int
		var gotErr error
		hc.app.OpenFiles(ctx, OpenFileOptions{Parent: hc.win}, func(files []FileHandle, err error) {
			doneCalls++
			gotErr = err
			if err == nil && len(files) > 0 {
				successCalls++
			}
		})
		pend := hc.PendingFileDialogs()[0]
		reentrantFile := &fdSpyFile{
			name:   "cancel.txt",
			path:   "/tmp/cancel.txt",
			onPath: cancel,
		}
		pend.ResolveOpen([]any{reentrantFile}, nil)
		hc.Settle()
		if doneCalls != 1 || successCalls != 0 || !errors.Is(gotErr, ErrCanceled) {
			t.Fatalf("caller_cancel: done=%d success=%d err=%v, want 1/0/ErrCanceled", doneCalls, successCalls, gotErr)
		}
		if !pend.Canceled() || reentrantFile.closeCalls.Load() != 1 {
			t.Fatalf("caller_cancel state: canceled=%v closeCalls=%d", pend.Canceled(), reentrantFile.closeCalls.Load())
		}
	})

	t.Run("close_non_owning_parent", func(t *testing.T) {
		t.Parallel()
		app := NewApp()
		defer app.closeApp()
		hcOwner := newHeadlessCore(corebridge.HeadlessConfig{App: app, Root: Div()})
		t.Cleanup(func() { hcOwner.Close() })
		hcOwner.Frame()
		hcParent := newHeadlessCore(corebridge.HeadlessConfig{App: app, Root: Div()})
		hcParent.Frame()
		hcOwner.HoldFileDialogs(true)

		var doneCalls, successCalls int
		var gotErr error
		hcOwner.win.Run(func(cx *Cx) {
			cx.OpenFiles(context.Background(), OpenFileOptions{Parent: hcParent.win}, func(_ *Cx, files []FileHandle, err error) {
				doneCalls++
				gotErr = err
				if err == nil && len(files) > 0 {
					successCalls++
				}
			})
		})
		pend := hcOwner.PendingFileDialogs()[0]
		reentrantFile := &fdSpyFile{
			name: "parent-close.txt",
			path: "/tmp/parent-close.txt",
			onPath: func() {
				hcParent.Close()
			},
		}
		pend.ResolveOpen([]any{reentrantFile}, nil)
		hcOwner.Settle()
		if doneCalls != 1 || successCalls != 0 || !errors.Is(gotErr, ErrCanceled) {
			t.Fatalf("close_non_owning_parent: done=%d success=%d err=%v, want 1/0/ErrCanceled", doneCalls, successCalls, gotErr)
		}
		if reentrantFile.closeCalls.Load() != 1 || !app.canAcceptWindow() {
			t.Fatalf("close_non_owning_parent state: closeCalls=%d appAlive=%v", reentrantFile.closeCalls.Load(), app.canAcceptWindow())
		}
	})

	t.Run("close_cx_owner", func(t *testing.T) {
		t.Parallel()
		app := NewApp()
		defer app.closeApp()
		hcOwner := newHeadlessCore(corebridge.HeadlessConfig{App: app, Root: Div()})
		hcOwner.Frame()
		hcParent := newHeadlessCore(corebridge.HeadlessConfig{App: app, Root: Div()})
		t.Cleanup(func() { hcParent.Close() })
		hcParent.Frame()
		hcParent.HoldFileDialogs(true)

		var doneCalls, successCalls int
		var gotErr error
		hcOwner.win.Run(func(cx *Cx) {
			cx.OpenFiles(context.Background(), OpenFileOptions{Parent: hcParent.win}, func(_ *Cx, files []FileHandle, err error) {
				doneCalls++
				gotErr = err
				if err == nil && len(files) > 0 {
					successCalls++
				}
			})
		})
		pend := hcParent.PendingFileDialogs()[0]
		reentrantFile := &fdSpyFile{
			name: "owner-close.txt",
			path: "/tmp/owner-close.txt",
			onPath: func() {
				hcOwner.Close()
			},
		}
		pend.ResolveOpen([]any{reentrantFile}, nil)
		hcParent.Settle()
		if doneCalls != 1 || successCalls != 0 || !errors.Is(gotErr, ErrCanceled) {
			t.Fatalf("close_cx_owner: done=%d success=%d err=%v, want 1/0/ErrCanceled", doneCalls, successCalls, gotErr)
		}
		if reentrantFile.closeCalls.Load() != 1 || !app.canAcceptWindow() {
			t.Fatalf("close_cx_owner state: closeCalls=%d appAlive=%v", reentrantFile.closeCalls.Load(), app.canAcceptWindow())
		}
	})

	t.Run("close_app", func(t *testing.T) {
		t.Parallel()
		hc := newFDTestHC(t, nil, nil)
		hc.HoldFileDialogs(true)

		var doneCalls int
		hc.app.OpenFiles(context.Background(), OpenFileOptions{Parent: hc.win}, func([]FileHandle, error) {
			doneCalls++
		})
		pend := hc.PendingFileDialogs()[0]
		reentrantFile := &fdSpyFile{
			name: "app-close.txt",
			path: "/tmp/app-close.txt",
			onPath: func() {
				hc.app.closeApp()
			},
		}
		pend.ResolveOpen([]any{reentrantFile}, nil)
		hc.Settle()
		if doneCalls != 0 || reentrantFile.closeCalls.Load() != 1 {
			t.Fatalf("close_app: done=%d closeCalls=%d, want 0/1", doneCalls, reentrantFile.closeCalls.Load())
		}
	})
}

func TestFileDialogCrossAppParentDoesNotWakeForeignWindow(t *testing.T) {
	t.Parallel()
	hcA := newFDTestHC(t, nil, nil)
	hcB := newFDTestHC(t, nil, nil)
	var foreignWakes atomic.Int32
	hcB.win.setOnNeedsFrame(func() {
		foreignWakes.Add(1)
	})

	var invalidParentErr error
	hcA.app.OpenFiles(context.Background(), OpenFileOptions{Parent: hcB.win}, func(_ []FileHandle, err error) {
		invalidParentErr = err
	})
	hcA.Settle()
	if !errors.Is(invalidParentErr, ErrInvalidInput) {
		t.Fatalf("cross-app parent err = %v, want ErrInvalidInput", invalidParentErr)
	}

	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	var preCanceledErr error
	hcA.app.OpenFiles(canceledCtx, OpenFileOptions{Parent: hcB.win}, func(_ []FileHandle, err error) {
		preCanceledErr = err
	})
	hcA.Settle()
	if !errors.Is(preCanceledErr, ErrCanceled) {
		t.Fatalf("pre-canceled cross-app parent err = %v, want ErrCanceled", preCanceledErr)
	}
	if got := foreignWakes.Load(); got != 0 {
		t.Fatalf("foreign app window was woken %d times, want 0", got)
	}
}

func TestFileDialogCancelKeepsModalReservationUntilNativeClose(t *testing.T) {
	t.Parallel()
	hc := newFDTestHC(t, nil, nil)
	hc.HoldFileDialogs(true)
	ctx, cancel := context.WithCancel(context.Background())

	var gotErr error
	hc.app.OpenFiles(ctx, OpenFileOptions{Parent: hc.win}, func(_ []FileHandle, err error) {
		gotErr = err
	})
	pend := hc.PendingFileDialogs()[0]
	cancel()
	hc.Settle()
	// Still blocked until native close finishes.
	if !hc.win.isBlockedByModalFilePanel() {
		t.Fatal("window unblocked before native close completed")
	}
	var busyErr error
	hc.app.OpenFiles(context.Background(), OpenFileOptions{Parent: hc.win}, func(_ []FileHandle, err error) {
		busyErr = err
	})
	hc.Settle()
	if !errors.Is(busyErr, ErrUnavailable) {
		t.Fatalf("concurrent open while closing = %v, want ErrUnavailable", busyErr)
	}
	pend.CompleteNativeClose()
	hc.Settle()
	if hc.win.isBlockedByModalFilePanel() || !errors.Is(gotErr, ErrCanceled) {
		t.Fatalf("after native close: blocked=%v err=%v", hc.win.isBlockedByModalFilePanel(), gotErr)
	}
}

func TestSettleDoesNotDeadlockOnHeldFileDialog(t *testing.T) {
	t.Parallel()
	hc := newFDTestHC(t, nil, nil)
	hc.HoldFileDialogs(true)
	hc.app.OpenFiles(context.Background(), OpenFileOptions{Parent: hc.win}, func([]FileHandle, error) {})
	if hc.hasPendingAsyncWork() {
		t.Fatal("held file dialog must not increment Settle async wait counters")
	}
	hc.Settle()
	if len(hc.PendingFileDialogs()) != 1 {
		t.Fatal("expected held dialog still pending after Settle")
	}
	reqs := hc.FileDialogRequests()
	if len(reqs) != 1 || reqs[0].Kind != "open" || reqs[0].ParentWindowID != hc.win.id {
		t.Fatalf("FileDialogRequests = %+v", reqs)
	}
	hc.ClearFileDialogRequests()
	if len(hc.FileDialogRequests()) != 0 {
		t.Fatal("ClearFileDialogRequests did not clear")
	}
}

func TestModalFileDialogBlocksAllSevenInputChannelsIncludingPaste(t *testing.T) {
	t.Parallel()
	st := NewTextFieldState("init")
	var ptrCount, keyCount, wheelCount, clickCount, dropCount int
	root := Column(
		Div().ID("btn").Focusable(true).
			Style(NewStyle().Width(100).Height(24).Build()).
			OnPointer(func(*Cx, PointerEvent) bool { ptrCount++; return true }).
			OnClick(func(*Cx) { clickCount++ }),
		Div().ID("scroll").
			Style(NewStyle().Width(100).Height(24).OverflowYScroll().Build()).
			OnWheel(func(*Cx, WheelEvent) bool { wheelCount++; return true }).
			Children(Div().Style(NewStyle().Width(100).Height(200).Build())),
		EditableText(EditableTextSpec{State: st}).ID("ed").Style(NewStyle().Width(100).Height(24).Build()),
		Div().ID("drop").
			Style(NewStyle().Width(100).Height(32).Build()).
			OnExternalDrop(DataFormatFiles|DataFormatText, func(_ *Cx, ev ExternalDropEvent) bool {
				dropCount++
				_ = closeFilesWithPanicIsolation(ev.Data.Files)
				return true
			}),
	).OnKeyDown(func(*Cx, KeyEvent) bool { keyCount++; return true })
	hc := newFDTestHC(t, nil, root)
	edID, _ := hc.win.pipeline.tree.lookupByID("ed")
	hc.Focus(uint64(edID))
	hc.Settle()
	hc.HoldFileDialogs(true)

	hc.app.OpenFiles(context.Background(), OpenFileOptions{Parent: hc.win}, func([]FileHandle, error) {})

	// 1. Pointer
	hc.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Primary: true, Button: PointerButtonPrimary, Position: Point{X: 10, Y: 10}})
	// 2. Key
	hc.win.sendKey(KeyEvent{Key: KeyF2})
	// 3. Text
	hc.win.sendText("xyz")
	// 4. Wheel
	hc.win.sendWheel(WheelEvent{Position: Point{X: 10, Y: 36}, Delta: Point{Y: 20}})
	// 5. Semantic action
	if hc.win.performSemanticAction("btn", "press", "") {
		t.Fatal("semantic action succeeded during modal file panel")
	}
	// 6. Native paste
	hc.win.deliverPaste(platform.PasteData{Text: "pasted", HasText: true})
	// 7. Inbound external drag & drop
	blockedFile := &fdSpyFile{path: "/tmp/blocked.txt"}
	if op := hc.win.deliverExternalDrag(platform.ExternalDragEvent{
		Kind:       platform.ExternalDragMove,
		X:          10,
		Y:          85,
		Formats:    platform.ClipboardFiles,
		Allowed:    platform.DragCopy,
		AllowedSet: true,
	}); op != platform.DragNone {
		t.Fatalf("external drag move op = %v during modal panel, want DragNone", op)
	}
	if op := hc.win.deliverExternalDrag(platform.ExternalDragEvent{
		Kind:        platform.ExternalDragDrop,
		X:           10,
		Y:           85,
		Formats:     platform.ClipboardFiles,
		Allowed:     platform.DragCopy,
		AllowedSet:  true,
		FileHandles: []platform.FileHandle{blockedFile},
	}); op != platform.DragNone {
		t.Fatalf("external drop op = %v during modal panel, want DragNone", op)
	}

	hc.Settle()
	if ptrCount != 0 || keyCount != 0 || wheelCount != 0 || clickCount != 0 || dropCount != 0 || st.PeekText() != "init" {
		t.Fatalf("blocked channels leaked: ptr=%d key=%d wheel=%d click=%d drop=%d text=%q", ptrCount, keyCount, wheelCount, clickCount, dropCount, st.PeekText())
	}
	if got := blockedFile.closeCalls.Load(); got != 1 {
		t.Fatalf("blocked drop file closed %d times, want 1", got)
	}
	// Dismiss dialog -> channels unblock cleanly.
	hc.PendingFileDialogs()[0].CompleteNativeClose()
	hc.Settle()
	// 2. Key (while "ed" is focused, bubbles to Column)
	hc.win.sendKey(KeyEvent{Key: KeyF2})
	// 3. Text
	hc.win.sendText("xyz")
	// 4. Wheel
	hc.win.sendWheel(WheelEvent{Position: Point{X: 10, Y: 36}, Delta: Point{Y: 20}})
	// 5. Semantic action ("press" -> OnClick)
	if !hc.win.performSemanticAction("btn", "press", "") {
		t.Fatal("semantic action press failed after modal dismiss")
	}
	// 6. Native paste
	hc.win.deliverPaste(platform.PasteData{Text: "!", HasText: true})
	// 1. Pointer (after text/paste so focus shift does not affect "ed")
	hc.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Primary: true, Button: PointerButtonPrimary, Position: Point{X: 10, Y: 10}})
	hc.win.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Primary: true, Button: PointerButtonPrimary, Position: Point{X: 10, Y: 10}})
	hc.Settle()
	if st.PeekText() != "initxyz!" {
		t.Fatalf("text+paste after modal dismiss = %q, want initxyz!", st.PeekText())
	}
	if ptrCount == 0 || keyCount != 1 || wheelCount != 1 || clickCount != 1 {
		t.Fatalf("post-dismiss positive channels failed: ptr=%d key=%d wheel=%d click=%d", ptrCount, keyCount, wheelCount, clickCount)
	}
	// 7. Inbound external drag & drop
	unblockedFile := &fdSpyFile{path: "/tmp/unblocked.txt"}
	if op := hc.win.deliverExternalDrag(platform.ExternalDragEvent{
		Kind:        platform.ExternalDragDrop,
		X:           10,
		Y:           85,
		Formats:     platform.ClipboardFiles,
		Allowed:     platform.DragCopy,
		AllowedSet:  true,
		FileHandles: []platform.FileHandle{unblockedFile},
	}); op != platform.DragCopy {
		t.Fatalf("external drop op after dismiss = %v, want DragCopy", op)
	}
	if dropCount != 1 || unblockedFile.closeCalls.Load() != 1 {
		t.Fatalf("post-dismiss drop count=%d closed=%d, want 1, 1", dropCount, unblockedFile.closeCalls.Load())
	}
}

func TestModalFileDialogRetiresActiveScrollbarDrag(t *testing.T) {
	t.Parallel()
	ctrl := NewScrollController()
	hc := newScrollbarTestHeadless(t, ScrollView(ScrollViewSpec{
		Axis:       ScrollAxisVertical,
		Controller: ctrl,
		Child:      Div().Style(NewStyle().Width(100).Height(500).Build()),
	}).Style(NewStyle().Width(100).Height(100).Build()), 150, 150, 1, nil)
	hc.HoldFileDialogs(true)

	if len(hc.win.pipeline.render.presentedScrollbars().axes) != 1 {
		t.Fatalf("presented scrollbar axes = %d, want 1", len(hc.win.pipeline.render.presentedScrollbars().axes))
	}
	hc.win.sendPointer(PointerEvent{
		Phase:     PointerDown,
		Type:      PointerMouse,
		PointerID: MousePointerID,
		Primary:   true,
		Button:    PointerButtonPrimary,
		Position:  Point{X: 91, Y: 10},
	})
	if !hc.win.scroll.drag.active() || hc.win.scroll.drag.mode != scrollbarDragThumb {
		t.Fatalf("expected active scrollbar thumb drag before modal open, got %+v", hc.win.scroll.drag)
	}

	hc.app.OpenFiles(context.Background(), OpenFileOptions{Parent: hc.win}, func([]FileHandle, error) {})
	if hc.win.scroll.drag.active() {
		t.Fatalf("modal file dialog failed to retire active scrollbar drag: %+v", hc.win.scroll.drag)
	}
	hc.win.sendPointer(PointerEvent{
		Phase:     PointerMove,
		Type:      PointerMouse,
		PointerID: MousePointerID,
		Primary:   true,
		Position:  Point{X: 91, Y: 48},
	})
	if ctrl.Offset().Y != 0 {
		t.Fatalf("scroll offset moved during modal panel: %v, want 0", ctrl.Offset().Y)
	}
	hc.PendingFileDialogs()[0].CompleteNativeClose()
	hc.Settle()
	hc.win.sendPointer(PointerEvent{
		Phase:     PointerMove,
		Type:      PointerMouse,
		PointerID: MousePointerID,
		Primary:   true,
		Position:  Point{X: 91, Y: 60},
	})
	if hc.win.scroll.drag.active() || ctrl.Offset().Y != 0 {
		t.Fatalf("retired scrollbar drag resumed after modal dismiss: active=%v offset=%v", hc.win.scroll.drag.active(), ctrl.Offset().Y)
	}
}

func TestModalFileDialogInterruptWakesHostForDragOverOnlyStyleClear(t *testing.T) {
	t.Parallel()
	hc := newFDTestHC(t, nil,
		Div().ID("zone").
			Style(NewStyle().Width(120).Height(60).
				DragOver(NewStyle().Background(ColorAccent).Build()).Build()).
			OnExternalDrop(DataFormatText, func(*Cx, ExternalDropEvent) bool { return true }),
	)
	hc.HoldFileDialogs(true)
	zoneID, err := hc.win.pipeline.tree.lookupByID("zone")
	if err != nil {
		t.Fatalf("lookup zone: %v", err)
	}
	var wakes atomic.Int32
	hc.win.setOnNeedsFrame(func() { wakes.Add(1) })

	hoverZone := func() {
		if op := hc.win.deliverExternalDrag(platform.ExternalDragEvent{
			Kind:       platform.ExternalDragMove,
			X:          20,
			Y:          20,
			Formats:    platform.ClipboardText,
			Allowed:    platform.DragCopy,
			AllowedSet: true,
		}); op != platform.DragCopy {
			t.Fatalf("hover op = %v, want DragCopy", op)
		}
		node := hc.win.pipeline.tree.arena.resolve(zoneID)
		if node == nil || node.flags&flagHasDragOver == 0 {
			t.Fatal("expected flagHasDragOver set before modal interrupt")
		}
		hc.Frame()
	}

	// 1. Normal (non-flushRunning) branch.
	hoverZone()
	wakes.Store(0)
	hc.app.OpenFiles(context.Background(), OpenFileOptions{Parent: hc.win}, func([]FileHandle, error) {})
	if wakes.Load() == 0 {
		t.Fatal("normal modal interrupt did not wake host after clearing .DragOver style")
	}
	if node := hc.win.pipeline.tree.arena.resolve(zoneID); node == nil || node.flags&flagHasDragOver != 0 {
		t.Fatal("flagHasDragOver not cleared on normal modal interrupt")
	}
	hc.PendingFileDialogs()[0].CompleteNativeClose()
	hc.Settle()

	// 2. flushRunning branch delegates to retireForFlushAbort() and preserves extNeedWake.
	hoverZone()
	wakes.Store(0)
	hc.win.input.flush.phase = flushRunning
	hc.app.OpenFiles(context.Background(), OpenFileOptions{Parent: hc.win}, func([]FileHandle, error) {})
	aborted := hc.win.input.flush.aborted
	hc.win.input.flush = discreteFlushState{}
	if !aborted {
		t.Fatal("flushRunning modal interrupt did not set flush.aborted")
	}
	if wakes.Load() == 0 {
		t.Fatal("flushRunning modal interrupt did not wake host after clearing .DragOver style")
	}
	if node := hc.win.pipeline.tree.arena.resolve(zoneID); node == nil || node.flags&flagHasDragOver != 0 {
		t.Fatal("flagHasDragOver not cleared on flushRunning modal interrupt")
	}
	hc.PendingFileDialogs()[0].CompleteNativeClose()
	hc.Settle()
}

func TestAsyncPasteDoesNotCommitAfterModalPanelOpens(t *testing.T) {
	t.Parallel()
	st := NewTextFieldState("base")
	root := EditableText(EditableTextSpec{State: st}).ID("ed").Style(NewStyle().Width(120).Height(32).Build())
	hc := newFDTestHC(t, nil, root)
	edID, _ := hc.win.pipeline.tree.lookupByID("ed")
	hc.Focus(uint64(edID))
	hc.Settle()

	// Capture a valid pasteContext before modal file panel opens.
	pc := pasteContext{
		targetID: edID,
		state:    st,
		epoch:    hc.win.focus.activeEdit.pasteEpoch,
		editRev:  st.pasteEditRev,
		focusSeq: hc.win.focus.pendingSeq,
	}
	hc.HoldFileDialogs(true)
	hc.app.OpenFiles(context.Background(), OpenFileOptions{Parent: hc.win}, func([]FileHandle, error) {})

	// Both during modal and after modal closes, the pre-modal async paste context MUST be invalid (epoch bumped).
	ap := &pendingAsyncPaste{pasteContext: pc, text: "stale-paste"}
	_ = hc.win.dispatchAsyncPasteSync(ap)
	hc.PendingFileDialogs()[0].CompleteNativeClose()
	hc.Settle()
	_ = hc.win.dispatchAsyncPasteSync(ap)
	if st.PeekText() != "base" {
		t.Fatalf("stale async paste committed: %q", st.PeekText())
	}
}

func TestUnownedFileDialogInterruptsAllLiveWindows(t *testing.T) {
	t.Parallel()
	app := NewApp()
	defer app.closeApp()
	var c1, c2 int
	mkRoot := func(cnt *int) Element {
		return Div().ID("box").Style(NewStyle().Width(100).Height(80).Build()).OnPointer(func(_ *Cx, ev PointerEvent) bool {
			if ev.Phase == PointerCancel {
				*cnt++
			}
			return true
		})
	}
	hc1 := newFDTestHC(t, app, mkRoot(&c1))
	hc2 := newFDTestHC(t, app, mkRoot(&c2))
	hc1.HoldFileDialogs(true)

	down := PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Primary: true, Button: PointerButtonPrimary, Position: Point{X: 10, Y: 10}}
	hc1.win.sendPointer(down)
	hc2.win.sendPointer(down)

	app.OpenFiles(context.Background(), OpenFileOptions{Parent: nil}, func([]FileHandle, error) {})
	if c1 != 1 || c2 != 1 {
		t.Fatalf("expected both windows interrupted: c1=%d c2=%d", c1, c2)
	}
	if !hc1.win.isBlockedByModalFilePanel() || !hc2.win.isBlockedByModalFilePanel() {
		t.Fatal("expected both windows blocked by unowned modal file panel")
	}
}

func TestRequestCloseModalBlockAndOwnsAppCleanShutdown(t *testing.T) {
	t.Parallel()
	// Single-window ownsApp == true: blocked while modal open, closes window + App once dismissed.
	hc := newHeadlessCore(corebridge.HeadlessConfig{Root: Div()})
	hc.HoldFileDialogs(true)
	hc.app.OpenFiles(context.Background(), OpenFileOptions{Parent: hc.win}, func([]FileHandle, error) {})

	hc.RequestClose()
	if hc.isClosed() || !hc.app.canAcceptWindow() {
		t.Fatal("RequestClose closed window despite active modal file panel")
	}
	hc.PendingFileDialogs()[0].CompleteNativeClose()
	hc.Settle()
	hc.RequestClose()
	if !hc.isClosed() || hc.app.canAcceptWindow() {
		t.Fatalf("RequestClose did not shut down ownsApp cleanly: closed=%v alive=%v", hc.isClosed(), hc.app.canAcceptWindow())
	}

	// Shared App (ownsApp == false): RequestClose closes only this window and keeps App alive.
	sharedApp := NewApp()
	defer sharedApp.closeApp()
	hcShared := newHeadlessCore(corebridge.HeadlessConfig{App: sharedApp, Root: Div()})
	hcShared.RequestClose()
	if !hcShared.isClosed() || !sharedApp.canAcceptWindow() {
		t.Fatalf("shared RequestClose: closed=%v appAlive=%v, want true/true", hcShared.isClosed(), sharedApp.canAcceptWindow())
	}
}

func TestFileDialogLateCallbackAfterWindowCloseDoesNotWakeClosedWindows(t *testing.T) {
	t.Parallel()
	var capturedDone func([]platform.FileHandle, error)
	plat := &fdStreamMockPlatform{
		onStreamOpen: func(_ context.Context, _ platform.OpenOptions, done func([]platform.FileHandle, error)) {
			capturedDone = done
		},
	}
	app := NewApp()
	app.plat = plat
	defer app.closeApp()

	hcParent := newHeadlessCore(corebridge.HeadlessConfig{App: app, Root: Div().Style(NewStyle().Width(80).Height(80).Build())})
	var opened bool
	hcOwner := newHeadlessCore(corebridge.HeadlessConfig{
		App: app,
		Root: Div().ID("btn").Style(NewStyle().Width(80).Height(80).Build()).OnClick(func(cx *Cx) {
			opened = true
			cx.OpenFiles(context.Background(), OpenFileOptions{Parent: hcParent.win}, func(*Cx, []FileHandle, error) {})
		}),
	})
	hcParent.Frame()
	hcOwner.Frame()
	hcOwner.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Primary: true, Button: PointerButtonPrimary, Position: Point{X: 10, Y: 10}})
	hcOwner.win.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Primary: true, Button: PointerButtonPrimary, Position: Point{X: 10, Y: 10}})
	if !opened || capturedDone == nil {
		t.Fatalf("expected OpenFileHandles started: opened=%v done=%v", opened, capturedDone != nil)
	}
	var parentWakes, ownerWakes atomic.Int32
	hcParent.win.setOnNeedsFrame(func() { parentWakes.Add(1) })
	hcOwner.win.setOnNeedsFrame(func() { ownerWakes.Add(1) })
	hcParent.Close()
	hcOwner.Close()
	parentWakes.Store(0)
	ownerWakes.Store(0)

	doneCh := make(chan struct{})
	go func() {
		defer close(doneCh)
		capturedDone(nil, nil)
	}()
	<-doneCh
	if parentWakes.Load() != 0 || ownerWakes.Load() != 0 {
		t.Fatalf("late file dialog callback woke closed windows: parent=%d owner=%d, want 0, 0",
			parentWakes.Load(), ownerWakes.Load())
	}
}

func TestFileDialogStreamHandlePathPanicReleasesAndDeliversErr(t *testing.T) {
	t.Parallel()

	t.Run("delivers_err_and_closes_all_handles", func(t *testing.T) {
		t.Parallel()
		var capturedDone func([]platform.FileHandle, error)
		plat := &fdStreamMockPlatform{
			onStreamOpen: func(_ context.Context, _ platform.OpenOptions, done func([]platform.FileHandle, error)) {
				capturedDone = done
			},
		}
		app := NewApp()
		app.plat = plat
		defer app.closeApp()

		hc := newHeadlessCore(corebridge.HeadlessConfig{App: app, Root: Div()})
		defer hc.Close()
		hc.Frame()

		var doneCalls int
		var gotFiles []FileHandle
		var gotErr error
		app.OpenFiles(context.Background(), OpenFileOptions{Parent: hc.win}, func(files []FileHandle, err error) {
			doneCalls++
			gotFiles = files
			gotErr = err
		})
		if capturedDone == nil {
			t.Fatal("expected OpenFileHandles started")
		}
		panicFile := &fdSpyFile{
			name: "boom.txt",
			onPath: func() {
				panic("fd-path-boom")
			},
		}
		peerFile := &fdSpyFile{name: "peer.txt", path: "/tmp/peer.txt"}
		capturedDone([]platform.FileHandle{panicFile, peerFile}, nil)
		hc.Settle()

		if doneCalls != 1 || gotFiles != nil || !errors.Is(gotErr, ErrInvalidInput) || !strings.Contains(gotErr.Error(), "fd-path-boom") {
			t.Fatalf("done callback = (calls=%d files=%v err=%v), want 1, nil, ErrInvalidInput(fd-path-boom)",
				doneCalls, gotFiles, gotErr)
		}
		if panicFile.closeCalls.Load() != 1 || peerFile.closeCalls.Load() != 1 {
			t.Fatalf("handles not closed on Path() panic: panic=%d peer=%d, want 1, 1",
				panicFile.closeCalls.Load(), peerFile.closeCalls.Load())
		}
		if hc.win.isBlockedByModalFilePanel() {
			t.Fatal("modal file panel lock must be released after Path() panic")
		}
	})

	t.Run("app_close_inside_path_panic_stays_silent_d4474", func(t *testing.T) {
		t.Parallel()
		var capturedDone func([]platform.FileHandle, error)
		plat := &fdStreamMockPlatform{
			onStreamOpen: func(_ context.Context, _ platform.OpenOptions, done func([]platform.FileHandle, error)) {
				capturedDone = done
			},
		}
		app := NewApp()
		app.plat = plat
		defer app.closeApp()

		hc := newHeadlessCore(corebridge.HeadlessConfig{App: app, Root: Div()})
		hc.Frame()

		var doneCalls int
		app.OpenFiles(context.Background(), OpenFileOptions{Parent: hc.win}, func(_ []FileHandle, _ error) {
			doneCalls++
		})
		panicFile := &fdSpyFile{
			name: "close-boom.txt",
			onPath: func() {
				app.closeApp()
				panic("fd-path-close-boom")
			},
		}
		peerFile := &fdSpyFile{name: "peer2.txt", path: "/tmp/peer2.txt"}
		capturedDone([]platform.FileHandle{panicFile, peerFile}, nil)
		hc.Settle()

		if doneCalls != 0 {
			t.Fatalf("doneCalls after app.closeApp inside Path() panic = %d, want 0 (D4474 #2)", doneCalls)
		}
		if panicFile.closeCalls.Load() != 1 || peerFile.closeCalls.Load() != 1 {
			t.Fatalf("handles not closed after app.closeApp + Path() panic: panic=%d peer=%d, want 1, 1",
				panicFile.closeCalls.Load(), peerFile.closeCalls.Load())
		}
	})
}
