package core

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/png"
	"io"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/linuxsong/ambi/internal/corebridge"
	"github.com/linuxsong/ambi/internal/platform"
)

type sharePanicBoundsImage struct {
	boundsCalls atomic.Int32
}

func (p *sharePanicBoundsImage) ColorModel() color.Model { return color.RGBAModel }
func (p *sharePanicBoundsImage) Bounds() image.Rectangle {
	p.boundsCalls.Add(1)
	panic("Bounds must not be called when text/budget fails first")
}
func (p *sharePanicBoundsImage) At(int, int) color.Color { return color.RGBA{} }

type cancelDuringEncodeImage struct {
	cancel func()
	once   sync.Once
}

func (c *cancelDuringEncodeImage) ColorModel() color.Model { return color.RGBAModel }
func (c *cancelDuringEncodeImage) Bounds() image.Rectangle { return image.Rect(0, 0, 16, 16) }
func (c *cancelDuringEncodeImage) At(int, int) color.Color {
	c.once.Do(c.cancel)
	return color.RGBA{R: 12, G: 34, B: 56, A: 255}
}

type blockingCloseReader struct {
	data       []byte
	pos        int
	readCalls  atomic.Int32
	closeCalls atomic.Int32
	closeGate  chan struct{}
	closedCh   chan struct{}
	panicClose bool
	readErr    error
	panicRead  bool
	onRead     func()
}

func (r *blockingCloseReader) Read(p []byte) (int, error) {
	r.readCalls.Add(1)
	if r.onRead != nil {
		r.onRead()
	}
	if r.panicRead {
		panic("read-boom")
	}
	if r.readErr != nil {
		return 0, r.readErr
	}
	if r.pos >= len(r.data) {
		return 0, io.EOF
	}
	n := copy(p, r.data[r.pos:])
	r.pos += n
	if r.pos >= len(r.data) {
		return n, io.EOF
	}
	return n, nil
}

func (r *blockingCloseReader) Close() error {
	if r.closeGate != nil {
		<-r.closeGate
	}
	r.closeCalls.Add(1)
	if r.closedCh != nil {
		select {
		case <-r.closedCh:
		default:
			close(r.closedCh)
		}
	}
	if r.panicClose {
		panic("close-boom")
	}
	return nil
}

// nonConcurrentReader writes a plain int field during Read and Close to let
// -race catch any illegal concurrent Read/Close.
type nonConcurrentReader struct {
	entered    chan struct{}
	release    chan struct{}
	closedCh   chan struct{}
	closeCalls atomic.Int32
	unsyncVal  int
}

func (r *nonConcurrentReader) Read([]byte) (int, error) {
	r.unsyncVal++
	close(r.entered)
	<-r.release
	return 0, io.EOF
}

func (r *nonConcurrentReader) Close() error {
	r.unsyncVal++
	r.closeCalls.Add(1)
	close(r.closedCh)
	return nil
}

// postReadCancelCtx has Done() == nil (never preempts select), starts with
// Err() == nil, and flips Err() to context.Canceled right before Read returns.
// This deterministically hits `case res := <-resCh: if reqCtx.Err() != nil`.
type postReadCancelCtx struct {
	context.Context
	canceled atomic.Bool
}

func (c *postReadCancelCtx) Done() <-chan struct{} { return nil }
func (c *postReadCancelCtx) Err() error {
	if c.canceled.Load() {
		return context.Canceled
	}
	return nil
}

type customStreamFile struct {
	name     string
	mimeType string
	size     int64
	openFn   func() (io.ReadCloser, error)
}

func (f *customStreamFile) Name() string                       { return f.name }
func (f *customStreamFile) MIMEType() string                   { return f.mimeType }
func (f *customStreamFile) Size() int64                        { return f.size }
func (f *customStreamFile) Path() string                       { return "" }
func (f *customStreamFile) OpenRead() (io.ReadCloser, error)   { return f.openFn() }
func (f *customStreamFile) OpenWrite() (io.WriteCloser, error) { return nil, ErrUnsupported }
func (f *customStreamFile) Close() error                       { return nil }

type retainerStreamFile struct {
	customStreamFile
	retainFn func() (platform.ShareStreamFile, error)
}

func newRetainerStreamFile(name, mimeType string, size int64, retainFn func() (platform.ShareStreamFile, error)) *retainerStreamFile {
	r := &retainerStreamFile{retainFn: retainFn}
	r.name = name
	r.mimeType = mimeType
	r.size = size
	return r
}

func (f *retainerStreamFile) RetainShareStream() (platform.ShareStreamFile, error) {
	return f.retainFn()
}

type shareTestPlatformWindow struct {
	platform.Window
	name string
}

func (*shareTestPlatformWindow) SetCursor(platform.Cursor) {}

type probedShellFilePlatform struct {
	asyncTestPlatform
	openFileSupport   platform.CapabilitySupport
	shellFilesSupport platform.CapabilitySupport
}

func (p *probedShellFilePlatform) OpenFileSupport() platform.CapabilitySupport {
	return p.openFileSupport
}

func (p *probedShellFilePlatform) ShellFilesSupport() platform.CapabilitySupport {
	return p.shellFilesSupport
}

func makeShareTestRGBA() *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, 4, 4))
	img.SetRGBA(0, 0, color.RGBA{R: 255, G: 10, B: 20, A: 255})
	return img
}

func TestWindowShareStreamZeroDeadlockRetainerOffUIAndValidateBudget(t *testing.T) {
	t.Run("empty_text_package_and_entry_guards_and_cx_share", func(t *testing.T) {
		var nilWin *Window
		nilWin.Share(t.Context(), TextPackage("x"), Rect{}, func(error) {
			t.Fatal("nil Window.Share must not call done")
		})
		bareWin := &Window{}
		bareWin.Share(t.Context(), TextPackage("x"), Rect{}, func(error) {
			t.Fatal("Window without App must not call done")
		})

		closedApp := NewApp()
		hcClosedApp := newHeadlessCore(corebridge.HeadlessConfig{App: closedApp, Root: Div().ID("c")})
		closedWin := hcClosedApp.win
		hcClosedApp.Close()
		closedApp.closeApp()
		closedWin.Share(t.Context(), TextPackage("x"), Rect{}, func(error) {
			t.Fatal("closed App Window.Share must not call done")
		})

		// Closed window on live shared App reports ErrCanceled asynchronously.
		app := NewApp()
		t.Cleanup(app.closeApp)
		hc1 := newHeadlessCore(corebridge.HeadlessConfig{App: app, Root: Div().ID("w1")})
		w1 := hc1.win
		hc1.Close()
		var closedWinErr error
		w1.Share(t.Context(), TextPackage("x"), Rect{}, func(err error) { closedWinErr = err })
		app.drainExternalPosts()
		if !errors.Is(closedWinErr, ErrCanceled) {
			t.Fatalf("closed window Share err = %v, want ErrCanceled", closedWinErr)
		}

		// Headless TextPackage("") round-trip + validation errors.
		hc := newHeadlessCore(corebridge.HeadlessConfig{App: app, Root: Div().ID("live")})
		t.Cleanup(hc.Close)
		var emptyTextErr error
		hc.win.Share(t.Context(), TextPackage(""), Rect{}, func(err error) { emptyTextErr = err })
		hc.Settle()
		if emptyTextErr != nil {
			t.Fatalf("headless TextPackage(\"\") err = %v", emptyTextErr)
		}
		recs := app.sysOps.Load().headlessAsync.openedTargets
		if len(recs) != 1 || recs[0].kind != "share" || !recs[0].hasText || recs[0].text != "" {
			t.Fatalf("headless TextPackage(\"\") record = %+v", recs)
		}

		// Invalid packages: empty, custom-only, blank URLs, NUL in text/URL/path, nil image.
		badPkgs := []DataPackage{
			{},
			{Custom: map[string][]byte{"application/x-custom": []byte("abc")}},
			URLsPackage("   ", "\t"),
			TextPackage("a\x00b"),
			HTMLPackage("<b>\x00</b>", ""),
			URLsPackage("https://example.com/\x00"),
			FilesPackage(nil, LocalFile("/tmp/a\x00b")),
			ImagePackage((*image.RGBA)(nil)),
		}
		for i, pkg := range badPkgs {
			var gotErr error
			hc.win.Share(t.Context(), pkg, Rect{}, func(err error) { gotErr = err })
			hc.Settle()
			if !errors.Is(gotErr, ErrInvalidInput) {
				t.Fatalf("badPkg[%d] err = %v, want ErrInvalidInput", i, gotErr)
			}
		}

		// Native TextPackage("") passes HasText == true.
		var gotNative platform.ShareData
		appNative := NewApp()
		t.Cleanup(appNative.closeApp)
		appNative.attachPlatform(&asyncTestPlatform{
			shareSupport: platform.CapabilitySupported,
			onShare: func(_ context.Context, _ platform.Window, data platform.ShareData, _ platform.Rect, done func(error)) {
				gotNative = data
				done(nil)
			},
		})
		hcNative := newHeadlessCore(corebridge.HeadlessConfig{App: appNative, Root: Div().ID("nat")})
		t.Cleanup(hcNative.Close)
		var natErr error
		hcNative.win.Share(t.Context(), TextPackage(""), Rect{}, func(err error) { natErr = err })
		hcNative.Settle()
		if natErr != nil || !gotNative.Clipboard.HasText || gotNative.Clipboard.Text != "" {
			t.Fatalf("native TextPackage(\"\") = (err=%v data=%+v)", natErr, gotNative)
		}

		// Cx.Share: nil, offline, live success, canceled, and unmount silent.
		var nilCx *Cx
		nilCx.Share(t.Context(), TextPackage("x"), Rect{}, func(*Cx, error) {
			t.Fatal("nil Cx.Share must not call done")
		})
		offlineCx := &Cx{app: app, win: hc.win, offline: &offlineNodeCtx{}}
		offlineCx.Share(t.Context(), TextPackage("x"), Rect{}, func(*Cx, error) {
			t.Fatal("offline Cx.Share must not call done")
		})

		var cxOKCalls int
		var cxCancelErr error
		canceledCtx, cancelFn := context.WithCancel(t.Context())
		cancelFn()
		hc.win.Run(func(cx *Cx) {
			cx.Share(t.Context(), TextPackage("cx-ok"), Rect{}, func(cbCx *Cx, err error) {
				if cbCx != nil && err == nil {
					cxOKCalls++
				}
			})
		})
		hc.Settle()
		hc.win.Run(func(cx *Cx) {
			cx.Share(canceledCtx, TextPackage("cx-cancel"), Rect{}, func(_ *Cx, err error) {
				cxCancelErr = err
			})
		})
		hc.Settle()
		if cxOKCalls != 1 || !errors.Is(cxCancelErr, ErrCanceled) {
			t.Fatalf("Cx.Share live/cancel = (%d, %v)", cxOKCalls, cxCancelErr)
		}

		// Cx.Share unmount silent while platform share is pending.
		appUnmount := NewApp()
		t.Cleanup(appUnmount.closeApp)
		var holdDone func(error)
		appUnmount.attachPlatform(&asyncTestPlatform{
			shareSupport: platform.CapabilitySupported,
			onShare: func(_ context.Context, _ platform.Window, _ platform.ShareData, _ platform.Rect, done func(error)) {
				holdDone = done
			},
		})
		show := NewState(true)
		var unmountCalls int
		hcUnmount := newHeadlessCore(corebridge.HeadlessConfig{
			App: appUnmount,
			Root: Func(func(cx *Cx) Element {
				if !show.Get(cx) {
					return Div().ID("gone")
				}
				return Mount(func(*InitContext) *asyncMountComp {
					return &asyncMountComp{onMount: func(cx *Cx) {
						cx.Share(t.Context(), TextPackage("unmount"), Rect{}, func(*Cx, error) {
							unmountCalls++
						})
					}}
				})
			}),
		})
		t.Cleanup(hcUnmount.Close)
		if holdDone == nil {
			t.Fatal("expected native Share to be in-flight")
		}
		hcUnmount.Run(func(any) { show.Set(false) })
		holdDone(nil)
		hcUnmount.Settle()
		if unmountCalls != 0 {
			t.Fatalf("unmounted Cx.Share delivered %d times, want 0", unmountCalls)
		}
	})

	t.Run("step1_budget_before_image_clone", func(t *testing.T) {
		hc := newAsyncTestHeadless(t, Div().ID("budget"), nil)
		// Single field > 16 MiB fails ValidateClipboardData before Image.Bounds().
		bigText := strings.Repeat("a", platform.MaxDataPackageBytes+1)
		img1 := &sharePanicBoundsImage{}
		var err1 error
		hc.win.Share(t.Context(), DataPackage{Text: bigText, Image: img1}, Rect{}, func(err error) { err1 = err })
		hc.Settle()
		if !errors.Is(err1, ErrDataTooLarge) || img1.boundsCalls.Load() != 0 {
			t.Fatalf("single-field oversize = (err=%v boundsCalls=%d)", err1, img1.boundsCalls.Load())
		}

		// Cross-field 9 MiB Text + 9 MiB HTML fails cross-field budget before Image.Bounds().
		nineMiB := strings.Repeat("b", 9<<20)
		img2 := &sharePanicBoundsImage{}
		var err2 error
		hc.win.Share(t.Context(), DataPackage{Text: nineMiB, HTML: nineMiB, Image: img2}, Rect{}, func(err error) { err2 = err })
		hc.Settle()
		if !errors.Is(err2, ErrDataTooLarge) || img2.boundsCalls.Load() != 0 {
			t.Fatalf("cross-field Text+HTML oversize = (err=%v boundsCalls=%d)", err2, img2.boundsCalls.Load())
		}

		// Cross-field URLs + localPaths budget exhaustion.
		eightMiB := strings.Repeat("u", 8<<20)
		var err3 error
		hc.win.Share(t.Context(), DataPackage{
			Text:  eightMiB,
			URLs:  []string{"https://example.com/" + eightMiB},
			Files: []FileHandle{LocalFile("/tmp/a")},
		}, Rect{}, func(err error) { err3 = err })
		hc.Settle()
		if !errors.Is(err3, ErrDataTooLarge) {
			t.Fatalf("URLs budget err = %v, want ErrDataTooLarge", err3)
		}

		var err4 error
		hc.win.Share(t.Context(), DataPackage{
			Text:  strings.Repeat("x", platform.MaxDataPackageBytes-2),
			Files: []FileHandle{LocalFile("/tmp/exceed")},
		}, Rect{}, func(err error) { err4 = err })
		hc.Settle()
		if !errors.Is(err4, ErrDataTooLarge) {
			t.Fatalf("localPaths budget err = %v, want ErrDataTooLarge", err4)
		}
	})

	t.Run("resolve_native_share_target_and_step3_retainer", func(t *testing.T) {
		app := NewApp()
		t.Cleanup(app.closeApp)
		hc := newHeadlessCore(corebridge.HeadlessConfig{App: app, Root: Div().ID("target")})
		t.Cleanup(hc.Close)

		// Headless checkHeadlessShareSupport branches.
		s := app.ensureSysOps()
		s.ensureHeadlessAsync().shareSupport = CapabilityUnsupported
		var hErr error
		hc.win.Share(t.Context(), TextPackage("x"), Rect{}, func(err error) { hErr = err })
		hc.Settle()
		if !errors.Is(hErr, ErrUnsupported) {
			t.Fatalf("headless unsupported err = %v", hErr)
		}
		s.ensureHeadlessAsync().shareSupport = CapabilityRequiresPackage
		hc.win.Share(t.Context(), TextPackage("x"), Rect{}, func(err error) { hErr = err })
		hc.Settle()
		if !errors.Is(hErr, ErrUnavailable) {
			t.Fatalf("headless requiresPackage err = %v", hErr)
		}
		s.ensureHeadlessAsync().shareSupport = CapabilitySupported

		// Native platform missing ShareTarget.
		app.attachPlatform(&bareNoCapPlatform{})
		if _, err := resolveNativeShareTarget(app, hc.win, false); !errors.Is(err, ErrUnsupported) {
			t.Fatalf("no ShareTarget err = %v", err)
		}
		// ShareSupport returns Unsupported / RequiresPackage.
		app.attachPlatform(&shareOnlyNoStreamPlatform{support: platform.CapabilityUnsupported})
		if _, err := resolveNativeShareTarget(app, hc.win, false); !errors.Is(err, ErrUnsupported) {
			t.Fatalf("CapabilityUnsupported err = %v", err)
		}
		app.attachPlatform(&shareOnlyNoStreamPlatform{support: platform.CapabilityRequiresPackage})
		if _, err := resolveNativeShareTarget(app, hc.win, false); !errors.Is(err, ErrUnavailable) {
			t.Fatalf("CapabilityRequiresPackage err = %v", err)
		}
		// Streams unsupported when StreamShareTarget missing or false.
		app.attachPlatform(&shareOnlyNoStreamPlatform{support: platform.CapabilitySupported})
		if _, err := resolveNativeShareTarget(app, hc.win, true); !errors.Is(err, ErrUnsupported) {
			t.Fatalf("missing StreamShareTarget err = %v", err)
		}
		app.attachPlatform(&asyncTestPlatform{shareSupport: platform.CapabilitySupported, shareStreams: false})
		if _, err := resolveNativeShareTarget(app, hc.win, true); !errors.Is(err, ErrUnsupported) {
			t.Fatalf("SupportsShareStreams=false err = %v", err)
		}

		// Step 3 Retainer failure and nil OpenRead MUST NOT overwrite active share.
		var activeDone func(error)
		var gotStreams []platform.ShareStreamFile
		app.attachPlatform(&asyncTestPlatform{
			shareSupport: platform.CapabilitySupported,
			shareStreams: true,
			onShare: func(_ context.Context, _ platform.Window, data platform.ShareData, _ platform.Rect, done func(error)) {
				gotStreams = data.StreamFiles
				activeDone = done
			},
		})
		var firstErr error
		hc.win.Share(t.Context(), TextPackage("active"), Rect{}, func(err error) { firstErr = err })
		oldActive := hc.win.share.active
		if oldActive == nil {
			t.Fatal("expected active share")
		}

		retainBoom := errors.New("retain-failed")
		retFail := newRetainerStreamFile("r.bin", "application/octet-stream", 3,
			func() (platform.ShareStreamFile, error) { return platform.ShareStreamFile{}, retainBoom })
		var retErr1 error
		hc.win.Share(t.Context(), FilesPackage(retFail), Rect{}, func(err error) { retErr1 = err })
		app.drainExternalPosts()
		if !errors.Is(retErr1, retainBoom) || hc.win.share.active != oldActive {
			t.Fatalf("retainer err overwrote active: err=%v sameActive=%v", retErr1, hc.win.share.active == oldActive)
		}

		retNilOpen := newRetainerStreamFile("r2.bin", "", 0,
			func() (platform.ShareStreamFile, error) { return platform.ShareStreamFile{}, nil })
		var retErr2 error
		hc.win.Share(t.Context(), FilesPackage(retNilOpen), Rect{}, func(err error) { retErr2 = err })
		app.drainExternalPosts()
		if !errors.Is(retErr2, ErrInvalidInput) || hc.win.share.active != oldActive {
			t.Fatalf("retainer nil OpenRead overwrote active: err=%v sameActive=%v", retErr2, hc.win.share.active == oldActive)
		}

		// Native pure retained stream fast path (zero-copy handoff without reading stream).
		openCalled := false
		retOK := newRetainerStreamFile("fast.txt", "text/plain", 5,
			func() (platform.ShareStreamFile, error) {
				return platform.ShareStreamFile{
					OpenRead: func() (io.ReadCloser, error) {
						openCalled = true
						return io.NopCloser(strings.NewReader("hello")), nil
					},
				}, nil
			})
		var fastErr error
		hc.win.Share(t.Context(), FilesPackage(retOK), Rect{}, func(err error) { fastErr = err })
		if openCalled || len(gotStreams) != 1 || gotStreams[0].Name != "fast.txt" || gotStreams[0].MIMEType != "text/plain" || gotStreams[0].Size != 5 {
			t.Fatalf("native retained fast path mismatch: openCalled=%v streams=%+v", openCalled, gotStreams)
		}
		activeDone(nil)
		hc.Settle()
		if !errors.Is(firstErr, ErrCanceled) || fastErr != nil {
			t.Fatalf("fast path superseded old = %v, new = %v", firstErr, fastErr)
		}

		// Known 0-byte retained stream MUST NOT be overwritten by unknown handle Size() == -1.
		retZero := newRetainerStreamFile("empty.txt", "text/plain", -1,
			func() (platform.ShareStreamFile, error) {
				return platform.ShareStreamFile{
					Size: 0,
					OpenRead: func() (io.ReadCloser, error) {
						return io.NopCloser(strings.NewReader("")), nil
					},
				}, nil
			})
		var zeroErr error
		hc.win.Share(t.Context(), FilesPackage(retZero), Rect{}, func(err error) { zeroErr = err })
		if len(gotStreams) != 1 || gotStreams[0].Size != 0 {
			t.Fatalf("retained known 0-byte stream Size = %d, want 0 (must not overwrite with -1)", gotStreams[0].Size)
		}
		activeDone(nil)
		hc.Settle()
		if zeroErr != nil {
			t.Fatalf("retained 0-byte stream share err = %v", zeroErr)
		}

		// Bridge CapabilitySupport enum mapping: Supported, RequiresPackage, Unsupported, and unknown fail-closed.
		hcFailClosed := newAsyncTestHeadless(t, Div().ID("cap-fail-closed"), nil)
		hcFailClosed.SetShareSupport(99)
		if got := hcFailClosed.app.ShareSupport(); got != CapabilityUnsupported {
			t.Fatalf("SetShareSupport(99) = %v, want CapabilityUnsupported", got)
		}
		hcFailClosed.SetShareSupport(uint8(CapabilityRequiresPackage))
		if got := hcFailClosed.app.ShareSupport(); got != CapabilityRequiresPackage {
			t.Fatalf("SetShareSupport(RequiresPackage) = %v, want CapabilityRequiresPackage", got)
		}
		hcFailClosed.SetShareSupport(uint8(CapabilitySupported))
		if got := hcFailClosed.app.ShareSupport(); got != CapabilitySupported {
			t.Fatalf("SetShareSupport(Supported) = %v, want CapabilitySupported", got)
		}
	})

	t.Run("foreign_close_nonblocking_panic_isolation_and_post_read_cancel", func(t *testing.T) {
		hc := newAsyncTestHeadless(t, Div().ID("stream-close"), nil)

		// (a) blockingCloseRC succeeds: settles BEFORE closeGate opens, inflight==0, pendingOps==0.
		gateA := make(chan struct{})
		closedA := make(chan struct{})
		rcA := &blockingCloseReader{data: []byte("abc"), closeGate: gateA, closedCh: closedA}
		fileA := &customStreamFile{
			name:     "a.txt",
			mimeType: "text/plain",
			openFn:   func() (io.ReadCloser, error) { return rcA, nil },
		}
		var errA error
		hc.win.Share(t.Context(), FilesPackage(fileA), Rect{}, func(err error) { errA = err })
		hc.Settle()
		s := hc.app.sysOps.Load()
		if errA != nil || len(s.inflight) != 0 || s.pendingOps.Load() != 0 {
			t.Fatalf("(a) blocking close stalled: err=%v inflight=%d pending=%d", errA, len(s.inflight), s.pendingOps.Load())
		}
		close(gateA)
		<-closedA
		if rcA.closeCalls.Load() != 1 {
			t.Fatalf("(a) closeCalls = %d, want 1", rcA.closeCalls.Load())
		}

		// (b) OpenRead returns (nonNilRC, err) with blocking Close.
		gateB := make(chan struct{})
		closedB := make(chan struct{})
		rcB := &blockingCloseReader{closeGate: gateB, closedCh: closedB}
		openErrB := errors.New("open-failed")
		gotRC, errB := openShareStreamContext(t.Context(), func() (io.ReadCloser, error) {
			return rcB, openErrB
		})
		if gotRC != nil || !errors.Is(errB, openErrB) {
			t.Fatalf("(b) openShareStreamContext = (%v, %v), want (nil, openErrB)", gotRC, errB)
		}
		close(gateB)
		<-closedB
		if rcB.closeCalls.Load() != 1 {
			t.Fatalf("(b) closeCalls = %d, want 1", rcB.closeCalls.Load())
		}

		// (c) Late-open cancellation race: both lateRC == nil and lateRC != nil.
		ctxC1, cancelC1 := context.WithCancel(t.Context())
		openGateC1 := make(chan struct{})
		openEnteredC1 := make(chan struct{})
		go func() {
			<-openEnteredC1
			cancelC1()
		}()
		if rc, err := openShareStreamContext(ctxC1, func() (io.ReadCloser, error) {
			close(openEnteredC1)
			<-openGateC1
			return nil, nil
		}); rc != nil || !errors.Is(err, ErrCanceled) {
			t.Fatalf("(c1) late-open nil = (%v, %v)", rc, err)
		}
		close(openGateC1)

		ctxC2, cancelC2 := context.WithCancel(t.Context())
		openGateC2 := make(chan struct{})
		openEnteredC2 := make(chan struct{})
		closedC2 := make(chan struct{})
		rcC2 := &blockingCloseReader{closedCh: closedC2}
		go func() {
			<-openEnteredC2
			cancelC2()
		}()
		if rc, err := openShareStreamContext(ctxC2, func() (io.ReadCloser, error) {
			close(openEnteredC2)
			<-openGateC2
			return rcC2, nil
		}); rc != nil || !errors.Is(err, ErrCanceled) {
			t.Fatalf("(c2) late-open non-nil = (%v, %v)", rc, err)
		}
		close(openGateC2)
		<-closedC2
		if rcC2.closeCalls.Load() != 1 {
			t.Fatalf("(c2) closeCalls = %d, want 1", rcC2.closeCalls.Load())
		}

		// (d) Read succeeds while rc.Close() panics: isolated, no crash, closeCalls == 1.
		closedD := make(chan struct{})
		rcD := &blockingCloseReader{data: []byte("ok"), closedCh: closedD, panicClose: true}
		budgetD := 1024
		dataD, errD := readOpenedShareStreamContext(t.Context(), rcD, &budgetD)
		<-closedD
		if errD != nil || string(dataD) != "ok" || rcD.closeCalls.Load() != 1 {
			t.Fatalf("(d) panic Close = (%q, %v, close=%d)", dataD, errD, rcD.closeCalls.Load())
		}

		// (e) Whitebox post-open cancellation gate: readCalls == 0, blocking Close isolated.
		canceledCtx, cancelFn := context.WithCancel(t.Context())
		cancelFn()
		gateE := make(chan struct{})
		closedE := make(chan struct{})
		rcE := &blockingCloseReader{closeGate: gateE, closedCh: closedE}
		budgetE := 1024
		if _, err := readOpenedShareStreamContext(canceledCtx, rcE, &budgetE); !errors.Is(err, ErrCanceled) {
			t.Fatalf("(e) post-open cancel err = %v", err)
		}
		if rcE.readCalls.Load() != 0 {
			t.Fatalf("(e) readCalls = %d, want 0", rcE.readCalls.Load())
		}
		close(gateE)
		<-closedE
		if rcE.closeCalls.Load() != 1 {
			t.Fatalf("(e) closeCalls = %d, want 1", rcE.closeCalls.Load())
		}

		// (f) Deterministic postReadCancelCtx hits `case res := <-resCh: if reqCtx.Err() != nil`.
		prCtx := &postReadCancelCtx{Context: t.Context()}
		closedF := make(chan struct{})
		rcF := &blockingCloseReader{
			data:     []byte("post-read"),
			closedCh: closedF,
			onRead:   func() { prCtx.canceled.Store(true) },
		}
		budgetF := 1024
		if _, err := readOpenedShareStreamContext(prCtx, rcF, &budgetF); !errors.Is(err, ErrCanceled) {
			t.Fatalf("(f) postReadCancelCtx err = %v, want ErrCanceled", err)
		}
		<-closedF
		if rcF.closeCalls.Load() != 1 {
			t.Fatalf("(f) closeCalls = %d, want 1", rcF.closeCalls.Load())
		}

		// (g) Real context.WithCancel vs non-concurrent reader: zero concurrent Read/Close.
		ctxG, cancelG := context.WithCancel(t.Context())
		ncr := &nonConcurrentReader{
			entered:  make(chan struct{}),
			release:  make(chan struct{}),
			closedCh: make(chan struct{}),
		}
		go func() {
			<-ncr.entered
			cancelG()
		}()
		budgetG := 1024
		if _, err := readOpenedShareStreamContext(ctxG, ncr, &budgetG); !errors.Is(err, ErrCanceled) {
			t.Fatalf("(g) canceled Read err = %v, want ErrCanceled", err)
		}
		close(ncr.release)
		<-ncr.closedCh
		if ncr.closeCalls.Load() != 1 {
			t.Fatalf("(g) closeCalls = %d, want 1", ncr.closeCalls.Load())
		}

		// (h) Read error, ErrDataTooLarge, Read panic, OpenRead nil/panic, pre-canceled open.
		for _, tc := range []struct {
			name    string
			rc      *blockingCloseReader
			budget  int
			wantErr error
		}{
			{
				name:    "read-err",
				rc:      &blockingCloseReader{readErr: errors.New("io-fail"), closedCh: make(chan struct{})},
				budget:  16,
				wantErr: nil,
			},
			{
				name:    "too-large",
				rc:      &blockingCloseReader{data: []byte("0123456789"), closedCh: make(chan struct{})},
				budget:  4,
				wantErr: ErrDataTooLarge,
			},
			{
				name:    "read-panic",
				rc:      &blockingCloseReader{panicRead: true, closedCh: make(chan struct{})},
				budget:  16,
				wantErr: nil,
			},
		} {
			b := tc.budget
			_, err := readOpenedShareStreamContext(t.Context(), tc.rc, &b)
			<-tc.rc.closedCh
			if err == nil || (tc.wantErr != nil && !errors.Is(err, tc.wantErr)) {
				t.Fatalf("%s err = %v, want %v", tc.name, err, tc.wantErr)
			}
			if tc.rc.closeCalls.Load() != 1 {
				t.Fatalf("%s closeCalls = %d, want 1", tc.name, tc.rc.closeCalls.Load())
			}
		}

		openCalls := 0
		if _, err := openShareStreamContext(canceledCtx, func() (io.ReadCloser, error) {
			openCalls++
			panic("must not run")
		}); !errors.Is(err, ErrCanceled) || openCalls != 0 {
			t.Fatalf("pre-canceled openShareStreamContext = (%v, calls=%d)", err, openCalls)
		}
		budgetZero := 64
		if _, err := readShareStreamContext(t.Context(), func() (io.ReadCloser, error) {
			return nil, nil
		}, &budgetZero); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("OpenRead (nil, nil) err = %v, want ErrInvalidInput", err)
		}
		if _, err := readShareStreamContext(t.Context(), func() (io.ReadCloser, error) {
			panic("open-boom")
		}, &budgetZero); err == nil || !strings.Contains(err.Error(), "open-boom") {
			t.Fatalf("OpenRead panic err = %v", err)
		}
		// Cover nil reader no-ops on safeCloseReader / abandonReader.
		safeCloseReader(nil)
		abandonReader(nil)
	})

	t.Run("dual_queue_order_cancel_and_prepared_rebind", func(t *testing.T) {
		// Dual queue cancel: neither order leaves phantom OpenedTargets.
		hc := newAsyncTestHeadless(t, Div().ID("qcancel"), nil)
		ctx1, cancel1 := context.WithCancel(t.Context())
		var err1 error
		hc.win.Share(ctx1, TextPackage("ghost1"), Rect{}, func(err error) { err1 = err })
		cancel1()
		hc.Settle()
		if !errors.Is(err1, ErrCanceled) {
			t.Fatalf("queued fast share cancel err = %v", err1)
		}
		if recs := hc.app.sysOps.Load().headlessAsync; recs != nil && len(recs.openedTargets) != 0 {
			t.Fatalf("canceled fast share wrote phantom OpenedTargets: %+v", recs.openedTargets)
		}

		// Native prepared path: local file + retained stream + deferred stream + image.
		sample := filepath.Join(t.TempDir(), "local.txt")
		if err := os.WriteFile(sample, []byte("disk"), 0o600); err != nil {
			t.Fatal(err)
		}
		app := NewApp()
		t.Cleanup(app.closeApp)
		var captured platform.ShareData
		app.attachPlatform(&asyncTestPlatform{
			shareSupport: platform.CapabilitySupported,
			shareStreams: true,
			onShare: func(_ context.Context, _ platform.Window, data platform.ShareData, _ platform.Rect, done func(error)) {
				captured = data
				done(nil)
			},
		})
		hcNat := newHeadlessCore(corebridge.HeadlessConfig{App: app, Root: Div().ID("nat-prep")})
		t.Cleanup(hcNat.Close)

		retStream := newRetainerStreamFile("ret.txt", "text/plain", 0,
			func() (platform.ShareStreamFile, error) {
				return platform.ShareStreamFile{
					Name:     "ret.txt",
					MIMEType: "text/plain",
					OpenRead: func() (io.ReadCloser, error) { return io.NopCloser(strings.NewReader("R")), nil },
				}, nil
			})
		defStream := &customStreamFile{
			name:     "def.txt",
			mimeType: "text/plain",
			openFn:   func() (io.ReadCloser, error) { return io.NopCloser(strings.NewReader("D")), nil },
		}
		pkg := DataPackage{
			Text:  "all",
			Image: makeShareTestRGBA(),
			Files: []FileHandle{LocalFile(sample), retStream, defStream},
		}
		var prepErr error
		hcNat.win.Share(t.Context(), pkg, Rect{X: 1, Y: 2, Width: 30, Height: 40}, func(err error) { prepErr = err })
		hcNat.Settle()
		if prepErr != nil {
			t.Fatalf("native prepared share err = %v", prepErr)
		}
		if captured.Clipboard.Image == nil || len(captured.Clipboard.Image.PNG()) == 0 ||
			len(captured.Clipboard.Files) != 1 || len(captured.StreamFiles) != 2 {
			t.Fatalf("native prepared payload mismatch: %+v", captured)
		}
		rc, err := captured.StreamFiles[0].OpenRead()
		if err != nil {
			t.Fatalf("buffered stream OpenRead err = %v", err)
		}
		b, _ := io.ReadAll(rc)
		_ = rc.Close()
		if string(b) != "R" {
			t.Fatalf("buffered stream 0 = %q, want R", b)
		}

		// Headless prepared path with image + missing local file error + headless->native rebind.
		hcRebind := newAsyncTestHeadless(t, Div().ID("rebind"), nil)
		var missErr error
		hcRebind.win.Share(t.Context(), FilesPackage(LocalFile(filepath.Join(t.TempDir(), "missing.txt"))), Rect{}, func(err error) {
			missErr = err
		})
		hcRebind.Settle()
		if !errors.Is(missErr, os.ErrNotExist) {
			t.Fatalf("missing local share err = %v, want ErrNotExist", missErr)
		}

		// Fast path rebind headless -> native.
		var rebindFastCalled bool
		hcRebind.win.Share(t.Context(), TextPackage("fast-rebind"), Rect{}, func(err error) {
			if err != nil {
				t.Errorf("fast-rebind err = %v", err)
			}
		})
		hcRebind.app.attachPlatform(&asyncTestPlatform{
			shareSupport: platform.CapabilitySupported,
			onShare: func(_ context.Context, _ platform.Window, _ platform.ShareData, _ platform.Rect, done func(error)) {
				rebindFastCalled = true
				done(nil)
			},
		})
		hcRebind.Settle()
		if !rebindFastCalled {
			t.Fatal("fast path headless->native rebind did not dispatch to native")
		}

		// Prepared path rebind headless -> native (without image so pendingImg stays nil).
		hcRebind2 := newAsyncTestHeadless(t, Div().ID("rebind2"), nil)
		var rebindPrepData platform.ShareData
		var rebindPrepErr error
		hcRebind2.win.Share(t.Context(), FilesPackage(LocalFile(sample)), Rect{}, func(err error) { rebindPrepErr = err })
		hcRebind2.app.attachPlatform(&asyncTestPlatform{
			shareSupport: platform.CapabilitySupported,
			onShare: func(_ context.Context, _ platform.Window, data platform.ShareData, _ platform.Rect, done func(error)) {
				rebindPrepData = data
				done(nil)
			},
		})
		hcRebind2.Settle()
		if rebindPrepErr != nil || rebindPrepData.Clipboard.Image != nil || len(rebindPrepData.Clipboard.Files) != 1 {
			t.Fatalf("prepared headless->native rebind = (err=%v data=%+v)", rebindPrepErr, rebindPrepData)
		}

		// Rebind to unsupported platform hits dispatchNativeShareOnUI error exit,
		// and changing headless shareSupport mid-flight hits commitShareFast/Prepared recheck.
		hcRebind3 := newAsyncTestHeadless(t, Div().ID("rebind3"), nil)
		var rebindUnsupErr error
		hcRebind3.win.Share(t.Context(), TextPackage("unsup-rebind"), Rect{}, func(err error) { rebindUnsupErr = err })
		hcRebind3.app.attachPlatform(&bareNoCapPlatform{})
		hcRebind3.Settle()
		if !errors.Is(rebindUnsupErr, ErrUnsupported) {
			t.Fatalf("fast rebind to unsupported platform err = %v", rebindUnsupErr)
		}

		hcRebind4 := newAsyncTestHeadless(t, Div().ID("rebind4"), nil)
		var midFastErr, midPrepErr error
		hcRebind4.win.Share(t.Context(), TextPackage("mid-fast"), Rect{}, func(err error) { midFastErr = err })
		hcRebind4.app.ensureSysOps().ensureHeadlessAsync().shareSupport = CapabilityUnsupported
		hcRebind4.Settle()
		hcRebind4.app.ensureSysOps().ensureHeadlessAsync().shareSupport = CapabilitySupported
		hcRebind4.win.Share(t.Context(), FilesPackage(LocalFile(sample)), Rect{}, func(err error) { midPrepErr = err })
		hcRebind4.app.ensureSysOps().ensureHeadlessAsync().shareSupport = CapabilityRequiresPackage
		hcRebind4.Settle()
		if !errors.Is(midFastErr, ErrUnsupported) || !errors.Is(midPrepErr, ErrUnavailable) {
			t.Fatalf("mid-flight shareSupport change = (fast=%v prep=%v)", midFastErr, midPrepErr)
		}
	})
}

func TestWindowShareDualLeaseMultiWindowCloseReadyImageAndActiveClear(t *testing.T) {
	t.Run("drain_external_posts_four_way_semantics", func(t *testing.T) {
		// Nil and empty queue drainExternalPosts.
		var nilApp *App
		nilApp.drainExternalPosts()
		emptyApp := NewApp()
		t.Cleanup(emptyApp.closeApp)
		emptyApp.drainExternalPosts()

		// Windowless App preserves single-batch anti-starvation (hadWindows == false).
		var wlOrder []string
		emptyApp.postExternal(func() {
			wlOrder = append(wlOrder, "a")
			emptyApp.postExternal(func() { wlOrder = append(wlOrder, "b") })
		})
		emptyApp.drainExternalPosts()
		if !slices.Equal(wlOrder, []string{"a"}) {
			t.Fatalf("windowless anti-starvation broken: got %v, want [a]", wlOrder)
		}
		emptyApp.drainExternalPosts()
		if !slices.Equal(wlOrder, []string{"a", "b"}) {
			t.Fatalf("windowless second drain = %v, want [a b]", wlOrder)
		}

		// hasDrainableAppExternalPosts early-exit branches: closed, live windows, VerifyReadOnly.
		hcLive := newAsyncTestHeadless(t, Div().ID("has-win"), nil)
		if hcLive.app.hasDrainableAppExternalPosts() {
			t.Fatal("hasDrainableAppExternalPosts must be false while live window exists")
		}
		emptyApp.verifyCtx = &verifyReadContext{app: emptyApp}
		if emptyApp.hasDrainableAppExternalPosts() {
			t.Fatal("hasDrainableAppExternalPosts must be false in VerifyReadOnly")
		}
		emptyApp.verifyCtx = nil
		deadApp := NewApp()
		deadApp.closeApp()
		if deadApp.hasDrainableAppExternalPosts() {
			t.Fatal("hasDrainableAppExternalPosts must be false on closed App")
		}

		// Route 1a: Top-level Close() on shared App's sole window never calls done
		// synchronously; app.drainExternalPosts() delivers ErrCanceled asynchronously.
		app1 := NewApp()
		t.Cleanup(app1.closeApp)
		hc1 := newHeadlessCore(corebridge.HeadlessConfig{App: app1, Root: Div().ID("r1")})
		inClose := false
		var syncInClose bool
		var err1 error
		var calls1 int
		hc1.win.Share(t.Context(), TextPackage("top-close"), Rect{}, func(err error) {
			if inClose {
				syncInClose = true
			}
			calls1++
			err1 = err
		})
		inClose = true
		hc1.Close()
		inClose = false
		if syncInClose || calls1 != 0 {
			t.Fatalf("top-level Close invoked Share done synchronously: sync=%v calls=%d", syncInClose, calls1)
		}
		app1.drainExternalPosts()
		if calls1 != 1 || !errors.Is(err1, ErrCanceled) || app1.sysOps.Load().pendingOps.Load() != 0 {
			t.Fatalf("top-level Close follow-up drain = (calls=%d err=%v pending=%d)", calls1, err1, app1.sysOps.Load().pendingOps.Load())
		}

		// Route 1b: Top-level Close() then opening a new window delivers ErrCanceled on first frame.
		app1b := NewApp()
		t.Cleanup(app1b.closeApp)
		hc1b := newHeadlessCore(corebridge.HeadlessConfig{App: app1b, Root: Div().ID("r1b")})
		var calls1b int
		var err1b error
		hc1b.win.Share(t.Context(), TextPackage("new-win"), Rect{}, func(err error) {
			calls1b++
			err1b = err
		})
		hc1b.Close()
		hc1bNew := newHeadlessCore(corebridge.HeadlessConfig{App: app1b, Root: Div().ID("r1b-new")})
		t.Cleanup(hc1bNew.Close)
		hc1bNew.Settle()
		if calls1b != 1 || !errors.Is(err1b, ErrCanceled) {
			t.Fatalf("new window after sole-window close = (calls=%d err=%v)", calls1b, err1b)
		}

		// Route 1c: Top-level Close() then app.closeApp() silently drops & releases leases.
		app1c := NewApp()
		hc1c := newHeadlessCore(corebridge.HeadlessConfig{App: app1c, Root: Div().ID("r1c")})
		var calls1c int
		hc1c.win.Share(t.Context(), TextPackage("app-close"), Rect{}, func(error) { calls1c++ })
		hc1c.Close()
		app1c.closeApp()
		if calls1c != 0 || app1c.sysOps.Load().pendingOps.Load() != 0 {
			t.Fatalf("closeApp after sole-window close = (calls=%d pending=%d)", calls1c, app1c.sysOps.Load().pendingOps.Load())
		}

		// Route 2: Callback inside drainExternalPosts closes shared App's last window;
		// drainExternalPosts drains follow-up ErrCanceled AFTER Close() returns, and
		// callback can safely open a new window or call closeApp().
		app2 := NewApp()
		t.Cleanup(app2.closeApp)
		hc2 := newHeadlessCore(corebridge.HeadlessConfig{App: app2, Root: Div().ID("r2")})
		var cbSync bool
		var cbCalls int
		var cbErr error
		var openedWin *headlessCore
		app2.OpenURL(t.Context(), "https://example.com/cb-close", func(error) {
			hc2.win.Share(t.Context(), TextPackage("in-cb"), Rect{}, func(err error) {
				if inClose {
					cbSync = true
				}
				cbCalls++
				cbErr = err
				openedWin = newHeadlessCore(corebridge.HeadlessConfig{App: app2, Root: Div().ID("reopened")})
			})
			inClose = true
			hc2.Close()
			inClose = false
		})
		app2.drainExternalPosts()
		if openedWin != nil {
			t.Cleanup(openedWin.Close)
		}
		if cbSync || cbCalls != 1 || !errors.Is(cbErr, ErrCanceled) || app2.sysOps.Load().pendingOps.Load() != 0 {
			t.Fatalf("callback-stack last-window close = (sync=%v calls=%d err=%v pending=%d)",
				cbSync, cbCalls, cbErr, app2.sysOps.Load().pendingOps.Load())
		}

		// Route 2b: Callback inside drainExternalPosts closes last window and ErrCanceled callback calls closeApp().
		app2b := NewApp()
		hc2b := newHeadlessCore(corebridge.HeadlessConfig{App: app2b, Root: Div().ID("r2b")})
		var cb2bCalls int
		app2b.OpenURL(t.Context(), "https://example.com/cb-close-app", func(error) {
			hc2b.win.Share(t.Context(), TextPackage("in-cb-closeapp"), Rect{}, func(err error) {
				cb2bCalls++
				if errors.Is(err, ErrCanceled) {
					app2b.closeApp()
				}
			})
			hc2b.Close()
		})
		app2b.drainExternalPosts()
		if cb2bCalls != 1 || app2b.isAlive() || app2b.sysOps.Load().pendingOps.Load() != 0 {
			t.Fatalf("callback-stack closeApp = (calls=%d alive=%v pending=%d)", cb2bCalls, app2b.isAlive(), app2b.sysOps.Load().pendingOps.Load())
		}

		// Multi-window close W1 settles via sibling W2 Settle().
		appMulti := NewApp()
		t.Cleanup(appMulti.closeApp)
		m1 := newHeadlessCore(corebridge.HeadlessConfig{App: appMulti, Root: Div().ID("m1")})
		m2 := newHeadlessCore(corebridge.HeadlessConfig{App: appMulti, Root: Div().ID("m2")})
		t.Cleanup(m2.Close)
		var m1Err error
		m1.win.Share(t.Context(), TextPackage("multi"), Rect{}, func(err error) { m1Err = err })
		m1.Close()
		m2.Settle()
		if !errors.Is(m1Err, ErrCanceled) || appMulti.sysOps.Load().pendingOps.Load() != 0 {
			t.Fatalf("multi-window close W1 = (err=%v pending=%d)", m1Err, appMulti.sysOps.Load().pendingOps.Load())
		}
	})

	t.Run("ready_pending_image_and_encode_frozen_png", func(t *testing.T) {
		img := makeShareTestRGBA()
		data, err := encodeFrozenPNGContext(t.Context(), img, platform.MaxClipboardImageBytes)
		if err != nil || len(data) == 0 {
			t.Fatalf("encodeFrozenPNGContext success = (%d, %v)", len(data), err)
		}
		if _, err := png.Decode(bytes.NewReader(data)); err != nil {
			t.Fatalf("encoded PNG invalid: %v", err)
		}

		var a platform.PendingImage = &readyPendingImage{png: data, img: img}
		var b platform.PendingImage = &readyPendingImage{png: data, img: img}
		aSame := a
		if a == b || a != aSame {
			t.Fatal("readyPendingImage pointer comparison failed")
		}
		select {
		case <-a.Done():
		default:
			t.Fatal("readyPendingImage.Done must be closed")
		}
		if !bytes.Equal(a.PNG(), data) || a.Image() != img {
			t.Fatal("readyPendingImage PNG/Image mismatch")
		}
		a.Cancel()

		// encodeFrozenPNGContext error exits: pre-canceled, limit exceeded (16 B), cancel mid-encode.
		canceledCtx, cancelFn := context.WithCancel(t.Context())
		cancelFn()
		if _, err := encodeFrozenPNGContext(canceledCtx, img, platform.MaxClipboardImageBytes); !errors.Is(err, ErrCanceled) {
			t.Fatalf("pre-canceled encodeFrozenPNGContext err = %v", err)
		}
		if _, err := encodeFrozenPNGContext(t.Context(), img, 16); !errors.Is(err, ErrDataTooLarge) {
			t.Fatalf("limit=16 encodeFrozenPNGContext err = %v, want ErrDataTooLarge", err)
		}
		midCtx, midCancel := context.WithCancel(t.Context())
		if _, err := encodeFrozenPNGContext(midCtx, &cancelDuringEncodeImage{cancel: midCancel}, platform.MaxClipboardImageBytes); !errors.Is(err, ErrCanceled) {
			t.Fatalf("mid-encode cancel err = %v, want ErrCanceled", err)
		}
	})

	t.Run("normalize_share_anchor_and_supersede_and_share_support", func(t *testing.T) {
		app := NewApp()
		t.Cleanup(app.closeApp)
		var gotAnchors []platform.Rect
		var holdDone []func(error)
		app.attachPlatform(&asyncTestPlatform{
			shareSupport: platform.CapabilitySupported,
			onShare: func(_ context.Context, _ platform.Window, _ platform.ShareData, anchor platform.Rect, done func(error)) {
				gotAnchors = append(gotAnchors, anchor)
				holdDone = append(holdDone, done)
			},
		})
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			App:    app,
			Width:  200,
			Height: 100,
			Root:   Div().ID("focus-target").Focusable(true).Style(NewStyle().Width(40).Height(20).Build()),
		})
		t.Cleanup(hc.Close)

		// Level 1: explicit out-of-bounds anchor clamped to [0, viewW) x [0, viewH).
		hc.win.Share(t.Context(), TextPackage("l1"), Rect{X: -10, Y: 95, Width: 500, Height: 50}, nil)
		// Level 2: empty/NaN anchor falls back to focused node bounds.
		info, err := hc.Inspect("focus-target")
		if err != nil {
			t.Fatalf("Inspect focus-target: %v", err)
		}
		hc.Focus(info.NodeID)
		hc.Frame()
		hc.win.Share(t.Context(), TextPackage("l2"), Rect{X: float32(math.NaN()), Y: 0, Width: 10, Height: 10}, nil)
		// Level 3: no focus -> window center (100, 50, 1, 1).
		hc.Blur()
		hc.Frame()
		hc.win.Share(t.Context(), TextPackage("l3"), Rect{}, nil)

		if len(gotAnchors) != 3 {
			t.Fatalf("expected 3 anchors, got %d", len(gotAnchors))
		}
		if gotAnchors[0] != (platform.Rect{X: 0, Y: 95, W: 200, H: 5}) {
			t.Fatalf("Level 1 clamped anchor = %+v", gotAnchors[0])
		}
		if gotAnchors[1].W != 40 || gotAnchors[1].H != 20 {
			t.Fatalf("Level 2 focused anchor = %+v, want 40x20", gotAnchors[1])
		}
		if gotAnchors[2] != (platform.Rect{X: 100, Y: 50, W: 1, H: 1}) {
			t.Fatalf("Level 3 center anchor = %+v", gotAnchors[2])
		}
		for _, d := range holdDone {
			d(nil)
		}
		hc.Settle()

		// Slow image superseded by newer text share via cancelActiveShare.
		hcSup := newAsyncTestHeadless(t, Div().ID("sup"), nil)
		var oldErr, newErr error
		hcSup.win.Share(t.Context(), ImagePackage(makeShareTestRGBA()), Rect{}, func(err error) { oldErr = err })
		hcSup.win.Share(t.Context(), TextPackage("winner"), Rect{}, func(err error) { newErr = err })
		hcSup.Settle()
		if !errors.Is(oldErr, ErrCanceled) || newErr != nil {
			t.Fatalf("superseded image share = (old=%v new=%v)", oldErr, newErr)
		}

		// App.ShareSupport: nil, closed, VerifyReadOnly, cold headless (sysOps stays nil),
		// configured headless, native missing ShareTarget, native all 3 enum values.
		var nilApp *App
		if nilApp.ShareSupport() != CapabilityUnsupported {
			t.Fatal("nil App.ShareSupport must be Unsupported")
		}
		coldApp := NewApp()
		t.Cleanup(coldApp.closeApp)
		if coldApp.ShareSupport() != CapabilitySupported || coldApp.sysOps.Load() != nil {
			t.Fatalf("cold headless ShareSupport = %v sysOps=%v", coldApp.ShareSupport(), coldApp.sysOps.Load())
		}
		coldApp.verifyCtx = &verifyReadContext{app: coldApp}
		if coldApp.ShareSupport() != CapabilityUnsupported {
			t.Fatal("VerifyReadOnly ShareSupport must be Unsupported")
		}
		coldApp.verifyCtx = nil
		coldApp.ensureSysOps().ensureHeadlessAsync().shareSupport = CapabilityRequiresPackage
		if coldApp.ShareSupport() != CapabilityRequiresPackage {
			t.Fatal("configured headless ShareSupport mismatch")
		}
		coldApp.attachPlatform(&bareNoCapPlatform{})
		if coldApp.ShareSupport() != CapabilityUnsupported {
			t.Fatal("platform without ShareTarget must be Unsupported")
		}
		for _, tc := range []struct {
			in   platform.CapabilitySupport
			want CapabilitySupport
		}{
			{platform.CapabilitySupported, CapabilitySupported},
			{platform.CapabilityRequiresPackage, CapabilityRequiresPackage},
			{platform.CapabilityUnsupported, CapabilityUnsupported},
			{platform.CapabilitySupport(99), CapabilityUnsupported},
		} {
			coldApp.attachPlatform(&asyncTestPlatform{shareSupport: tc.in})
			if got := coldApp.ShareSupport(); got != tc.want {
				t.Fatalf("ShareSupport(%v) = %v, want %v", tc.in, got, tc.want)
			}
		}
		coldApp.closeApp()
		if coldApp.ShareSupport() != CapabilityUnsupported {
			t.Fatal("closed App ShareSupport must be Unsupported")
		}
	})
}

func TestOutboundOpenURLOffUIShellFileAndF03CancelRecheck(t *testing.T) {
	t.Run("nil_and_closed_app_and_cx_outbound_guards", func(t *testing.T) {
		var nilApp *App
		nilApp.OpenURL(t.Context(), "https://example.com", nil)
		nilApp.OpenFile(t.Context(), LocalFile("/tmp/a"), nil)
		nilApp.RevealFile(t.Context(), LocalFile("/tmp/a"), nil)
		nilApp.TrashFile(t.Context(), LocalFile("/tmp/a"), nil)

		closedApp := NewApp()
		closedApp.closeApp()
		closedApp.OpenURL(t.Context(), "https://example.com", func(error) { t.Fatal("closed OpenURL") })
		closedApp.OpenFile(t.Context(), LocalFile("/tmp/a"), func(error) { t.Fatal("closed OpenFile") })
		closedApp.RevealFile(t.Context(), LocalFile("/tmp/a"), func(error) { t.Fatal("closed RevealFile") })
		closedApp.TrashFile(t.Context(), LocalFile("/tmp/a"), func(error) { t.Fatal("closed TrashFile") })

		var nilCx *Cx
		nilCx.OpenURL(t.Context(), "https://example.com", nil)
		nilCx.OpenFile(t.Context(), LocalFile("/tmp/a"), nil)
		nilCx.RevealFile(t.Context(), LocalFile("/tmp/a"), nil)
		nilCx.TrashFile(t.Context(), LocalFile("/tmp/a"), nil)

		hc := newAsyncTestHeadless(t, Div().ID("cx-out"), nil)
		off := &Cx{app: hc.app, win: hc.win, offline: &offlineNodeCtx{}}
		off.OpenURL(t.Context(), "https://example.com", nil)
		off.OpenFile(t.Context(), LocalFile("/tmp/a"), nil)
		off.RevealFile(t.Context(), LocalFile("/tmp/a"), nil)
		off.TrashFile(t.Context(), LocalFile("/tmp/a"), nil)

		sample := filepath.Join(t.TempDir(), "cx-file.txt")
		if err := os.WriteFile(sample, []byte("hi"), 0o600); err != nil {
			t.Fatal(err)
		}
		var cxURL, cxOpen, cxReveal, cxTrash int
		hc.win.Run(func(cx *Cx) {
			cx.OpenURL(t.Context(), "https://example.com/cx", func(c *Cx, err error) {
				if c != nil && err == nil {
					cxURL++
				}
			})
			cx.OpenFile(t.Context(), LocalFile(sample), func(c *Cx, err error) {
				if c != nil && err == nil {
					cxOpen++
				}
			})
			cx.RevealFile(t.Context(), LocalFile(sample), func(c *Cx, err error) {
				if c != nil && err == nil {
					cxReveal++
				}
			})
			cx.TrashFile(t.Context(), LocalFile(sample), func(c *Cx, err error) {
				if c != nil && err == nil {
					cxTrash++
				}
			})
		})
		hc.Settle()
		if cxURL != 1 || cxOpen != 1 || cxReveal != 1 || cxTrash != 1 {
			t.Fatalf("Cx outbound counts = (%d,%d,%d,%d), want (1,1,1,1)", cxURL, cxOpen, cxReveal, cxTrash)
		}
	})

	t.Run("open_url_validation_cancel_rebind", func(t *testing.T) {
		hc := newAsyncTestHeadless(t, Div().ID("url"), nil)

		// Pre-canceled and invalid URLs.
		canceledCtx, cancelFn := context.WithCancel(t.Context())
		cancelFn()
		var errCancel, errBad, errFileScheme error
		hc.app.OpenURL(canceledCtx, "https://example.com", func(err error) { errCancel = err })
		hc.app.OpenURL(t.Context(), "   ", func(err error) { errBad = err })
		hc.app.OpenURL(t.Context(), "file:///etc/passwd", func(err error) { errFileScheme = err })
		hc.Settle()
		if !errors.Is(errCancel, ErrCanceled) || !errors.Is(errBad, ErrInvalidInput) || !errors.Is(errFileScheme, ErrInvalidInput) {
			t.Fatalf("OpenURL validation = (%v, %v, %v)", errCancel, errBad, errFileScheme)
		}

		// Queued cancel does not record phantom OpenedTarget.
		ctxQ, cancelQ := context.WithCancel(t.Context())
		var errQ error
		hc.app.OpenURL(ctxQ, "https://example.com/cancel-q", func(err error) { errQ = err })
		cancelQ()
		hc.Settle()
		if !errors.Is(errQ, ErrCanceled) {
			t.Fatalf("queued OpenURL cancel = %v", errQ)
		}
		if stub := hc.app.sysOps.Load().headlessAsync; stub != nil && len(stub.openedTargets) != 0 {
			t.Fatalf("canceled OpenURL recorded phantom target: %+v", stub.openedTargets)
		}

		// Native missing Launcher.
		hc.app.attachPlatform(&bareNoCapPlatform{})
		var errNoLauncher error
		hc.app.OpenURL(t.Context(), "https://example.com/nol", func(err error) { errNoLauncher = err })
		hc.Settle()
		if !errors.Is(errNoLauncher, ErrUnsupported) {
			t.Fatalf("no Launcher OpenURL = %v, want ErrUnsupported", errNoLauncher)
		}

		// Native supported Launcher.
		var gotURL string
		hc.app.attachPlatform(&asyncTestPlatform{
			onOpenURL: func(_ context.Context, rawURL string, _ platform.Window, done func(error)) {
				gotURL = rawURL
				done(nil)
			},
		})
		var okErr error
		hc.app.OpenURL(t.Context(), "https://example.com/native", func(err error) { okErr = err })
		hc.Settle()
		if okErr != nil || gotURL != "https://example.com/native" {
			t.Fatalf("native OpenURL = (%q, %v)", gotURL, okErr)
		}

		// Headless pending -> rebind to native supported and unsupported Launcher.
		hc.app.attachPlatform(nil)
		var rebindOK error
		hc.app.OpenURL(t.Context(), "https://example.com/rebind-ok", func(err error) { rebindOK = err })
		hc.app.attachPlatform(&asyncTestPlatform{
			onOpenURL: func(_ context.Context, rawURL string, _ platform.Window, done func(error)) {
				gotURL = rawURL
				done(nil)
			},
		})
		hc.Settle()
		if rebindOK != nil || gotURL != "https://example.com/rebind-ok" {
			t.Fatalf("rebind supported OpenURL = (%q, %v)", gotURL, rebindOK)
		}

		hc.app.attachPlatform(nil)
		var rebindUnsup error
		hc.app.OpenURL(t.Context(), "https://example.com/rebind-unsup", func(err error) { rebindUnsup = err })
		hc.app.attachPlatform(&bareNoCapPlatform{})
		hc.Settle()
		if !errors.Is(rebindUnsup, ErrUnsupported) {
			t.Fatalf("rebind unsupported OpenURL = %v, want ErrUnsupported", rebindUnsup)
		}
	})

	t.Run("shell_file_validation_stat_cancel_symlink_and_rebind", func(t *testing.T) {
		dir := t.TempDir()
		sample := filepath.Join(dir, "doc.txt")
		if err := os.WriteFile(sample, []byte("hello"), 0o600); err != nil {
			t.Fatal(err)
		}

		// statPathContext pre-canceled does not invoke statFn.
		canceledCtx, cancelFn := context.WithCancel(t.Context())
		cancelFn()
		statCalls := 0
		if err := statPathContext(canceledCtx, func(string) (os.FileInfo, error) {
			statCalls++
			panic("must not stat")
		}, sample); !errors.Is(err, ErrCanceled) || statCalls != 0 {
			t.Fatalf("statPathContext pre-canceled = (%v, calls=%d)", err, statCalls)
		}

		hc := newAsyncTestHeadless(t, Div().ID("shell"), nil)

		// Validation errors: canceled, nil, typed-nil, virtual (empty path), NUL byte, missing file.
		var eCancel, eNil, eTypedNil, eVirt, eNul, eMiss error
		hc.app.OpenFile(canceledCtx, LocalFile(sample), func(err error) { eCancel = err })
		hc.app.OpenFile(t.Context(), nil, func(err error) { eNil = err })
		hc.app.OpenFile(t.Context(), (*localFileHandle)(nil), func(err error) { eTypedNil = err })
		hc.app.RevealFile(t.Context(), &customStreamFile{name: "v"}, func(err error) { eVirt = err })
		hc.app.TrashFile(t.Context(), LocalFile("/tmp/bad\x00file"), func(err error) { eNul = err })
		hc.app.OpenFile(t.Context(), LocalFile(filepath.Join(dir, "nope.txt")), func(err error) { eMiss = err })
		hc.Settle()
		if !errors.Is(eCancel, ErrCanceled) || !errors.Is(eNil, ErrInvalidInput) ||
			!errors.Is(eTypedNil, ErrInvalidInput) || !errors.Is(eVirt, ErrUnsupported) ||
			!errors.Is(eNul, ErrInvalidInput) || !errors.Is(eMiss, os.ErrNotExist) {
			t.Fatalf("shell file validations = (%v, %v, %v, %v, %v, %v)", eCancel, eNil, eTypedNil, eVirt, eNul, eMiss)
		}

		// Blocked shellLstatFn canceled immediately releases workerLease with 0 platform calls.
		origLstat := shellLstatFn
		entered := make(chan struct{})
		release := make(chan struct{})
		shellLstatFn = func(p string) (os.FileInfo, error) {
			close(entered)
			<-release
			return origLstat(p)
		}
		t.Cleanup(func() { shellLstatFn = origLstat })

		ctxBlk, cancelBlk := context.WithCancel(t.Context())
		var blkErr error
		hc.app.TrashFile(ctxBlk, LocalFile(sample), func(err error) { blkErr = err })
		<-entered
		cancelBlk()
		hc.Settle()
		if !errors.Is(blkErr, ErrCanceled) || hc.app.sysOps.Load().pendingOps.Load() != 0 {
			t.Fatalf("blocked shellLstatFn cancel = (err=%v pending=%d)", blkErr, hc.app.sysOps.Load().pendingOps.Load())
		}
		close(release)
		shellLstatFn = origLstat

		// Dangling symlink: OpenFile uses os.Stat (ErrNotExist), RevealFile/TrashFile use os.Lstat (succeed).
		if runtime.GOOS != "js" {
			link := filepath.Join(dir, "dangling")
			if err := os.Symlink(filepath.Join(dir, "nonexistent-target"), link); err == nil {
				var eOpenLink, eRevealLink, eTrashLink error
				hc.app.OpenFile(t.Context(), LocalFile(link), func(err error) { eOpenLink = err })
				hc.app.RevealFile(t.Context(), LocalFile(link), func(err error) { eRevealLink = err })
				hc.app.TrashFile(t.Context(), LocalFile(link), func(err error) { eTrashLink = err })
				hc.Settle()
				if !errors.Is(eOpenLink, os.ErrNotExist) || eRevealLink != nil || eTrashLink != nil {
					t.Fatalf("dangling symlink = (open=%v reveal=%v trash=%v)", eOpenLink, eRevealLink, eTrashLink)
				}
			}
		}

		// Native unsupported short-circuits before stat; native supported invokes OpenFile/RevealFile/TrashFile.
		hc.app.attachPlatform(&bareNoCapPlatform{})
		var eNoOpen, eNoReveal error
		hc.app.OpenFile(t.Context(), LocalFile(sample), func(err error) { eNoOpen = err })
		hc.app.RevealFile(t.Context(), LocalFile(sample), func(err error) { eNoReveal = err })
		hc.Settle()
		if !errors.Is(eNoOpen, ErrUnsupported) || !errors.Is(eNoReveal, ErrUnsupported) {
			t.Fatalf("native unsupported shell files = (%v, %v)", eNoOpen, eNoReveal)
		}

		var gotOpen, gotReveal, gotTrash string
		hc.app.attachPlatform(&asyncTestPlatform{
			onOpenFile:   func(_ context.Context, p string, _ platform.Window, done func(error)) { gotOpen = p; done(nil) },
			onRevealFile: func(_ context.Context, p string, _ platform.Window, done func(error)) { gotReveal = p; done(nil) },
			onTrashFile:  func(_ context.Context, p string, _ platform.Window, done func(error)) { gotTrash = p; done(nil) },
		})
		hc.app.OpenFile(t.Context(), LocalFile(sample), nil)
		hc.app.RevealFile(t.Context(), LocalFile(sample), nil)
		hc.app.TrashFile(t.Context(), LocalFile(sample), nil)
		hc.Settle()
		if gotOpen != sample || gotReveal != sample || gotTrash != sample {
			t.Fatalf("native shell files = (%q, %q, %q)", gotOpen, gotReveal, gotTrash)
		}

		// Headless pending -> rebind to unsupported platform finishes with ErrUnsupported.
		hc.app.attachPlatform(nil)
		var eRebindOpen, eRebindReveal, eRebindTrash error
		hc.app.OpenFile(t.Context(), LocalFile(sample), func(err error) { eRebindOpen = err })
		hc.app.RevealFile(t.Context(), LocalFile(sample), func(err error) { eRebindReveal = err })
		hc.app.TrashFile(t.Context(), LocalFile(sample), func(err error) { eRebindTrash = err })
		hc.app.attachPlatform(&bareNoCapPlatform{})
		hc.Settle()
		if !errors.Is(eRebindOpen, ErrUnsupported) || !errors.Is(eRebindReveal, ErrUnsupported) || !errors.Is(eRebindTrash, ErrUnsupported) {
			t.Fatalf("rebind unsupported shell files = (%v, %v, %v)", eRebindOpen, eRebindReveal, eRebindTrash)
		}
	})

	t.Run("shell_file_capability_probe_short_circuit", func(t *testing.T) {
		dir := t.TempDir()
		sample := filepath.Join(dir, "probe-sample.txt")
		if err := os.WriteFile(sample, []byte("ok"), 0o600); err != nil {
			t.Fatal(err)
		}

		origStat, origLstat := shellStatFn, shellLstatFn
		var statCalls, lstatCalls atomic.Int32
		shellStatFn = func(p string) (os.FileInfo, error) {
			statCalls.Add(1)
			return origStat(p)
		}
		shellLstatFn = func(p string) (os.FileInfo, error) {
			lstatCalls.Add(1)
			return origLstat(p)
		}
		t.Cleanup(func() {
			shellStatFn = origStat
			shellLstatFn = origLstat
		})

		hc := newAsyncTestHeadless(t, Div().ID("shell-probe"), nil)

		// Platforms implementing Launcher + ShellFiles whose optional capability probe
		// returns any non-Supported value must short-circuit to ErrUnsupported without
		// spawning off-UI os.Stat/os.Lstat or invoking platform file methods.
		for _, support := range []platform.CapabilitySupport{
			platform.CapabilityUnsupported,
			platform.CapabilityRequiresPackage,
			platform.CapabilitySupport(99),
		} {
			statCalls.Store(0)
			lstatCalls.Store(0)
			var urlCalls, platFileCalls atomic.Int32
			plat := &probedShellFilePlatform{
				openFileSupport:   support,
				shellFilesSupport: support,
			}
			plat.onOpenURL = func(_ context.Context, _ string, _ platform.Window, done func(error)) {
				urlCalls.Add(1)
				done(nil)
			}
			plat.onOpenFile = func(_ context.Context, _ string, _ platform.Window, done func(error)) {
				platFileCalls.Add(1)
				done(nil)
			}
			plat.onRevealFile = func(_ context.Context, _ string, _ platform.Window, done func(error)) {
				platFileCalls.Add(1)
				done(nil)
			}
			plat.onTrashFile = func(_ context.Context, _ string, _ platform.Window, done func(error)) {
				platFileCalls.Add(1)
				done(nil)
			}
			if l, ok := resolveNativeOpenFile(plat); l != nil || ok {
				t.Fatalf("support=%v resolveNativeOpenFile = (%v, %v), want (nil, false)", support, l, ok)
			}
			if sf, ok := resolveNativeShellFiles(plat); sf != nil || ok {
				t.Fatalf("support=%v resolveNativeShellFiles = (%v, %v), want (nil, false)", support, sf, ok)
			}
			hc.app.attachPlatform(plat)

			var openErr, revealErr, trashErr, urlErr error
			hc.app.OpenFile(t.Context(), LocalFile("/tmp/a"), func(err error) { openErr = err })
			hc.app.RevealFile(t.Context(), LocalFile("/tmp/a"), func(err error) { revealErr = err })
			hc.app.TrashFile(t.Context(), LocalFile("/tmp/a"), func(err error) { trashErr = err })
			hc.app.OpenURL(t.Context(), "https://example.com/probe", func(err error) { urlErr = err })
			hc.Settle()

			if !errors.Is(openErr, ErrUnsupported) || !errors.Is(revealErr, ErrUnsupported) || !errors.Is(trashErr, ErrUnsupported) {
				t.Fatalf("support=%v errs = (open=%v reveal=%v trash=%v), want ErrUnsupported",
					support, openErr, revealErr, trashErr)
			}
			if statCalls.Load() != 0 || lstatCalls.Load() != 0 || platFileCalls.Load() != 0 {
				t.Fatalf("support=%v bypassed short-circuit: stat=%d lstat=%d platFile=%d",
					support, statCalls.Load(), lstatCalls.Load(), platFileCalls.Load())
			}
			if urlErr != nil || urlCalls.Load() != 1 {
				t.Fatalf("support=%v OpenURL affected: err=%v calls=%d", support, urlErr, urlCalls.Load())
			}
		}

		// Independent probe matrix: OpenFileSupport and ShellFilesSupport control their
		// respective operations orthogonally, and default (no probe) stays supported.
		for _, tc := range []struct {
			name             string
			plat             platform.Platform
			wantOpenUnsup    bool
			wantShellUnsup   bool
			wantStatCalls    int32
			wantLstatCalls   int32
			wantPlatFileHits int32
		}{
			{
				name: "open_unsupported_shell_supported",
				plat: &probedShellFilePlatform{
					openFileSupport:   platform.CapabilityUnsupported,
					shellFilesSupport: platform.CapabilitySupported,
				},
				wantOpenUnsup:    true,
				wantShellUnsup:   false,
				wantStatCalls:    0,
				wantLstatCalls:   2,
				wantPlatFileHits: 2,
			},
			{
				name: "open_supported_shell_unsupported",
				plat: &probedShellFilePlatform{
					openFileSupport:   platform.CapabilitySupported,
					shellFilesSupport: platform.CapabilityUnsupported,
				},
				wantOpenUnsup:    false,
				wantShellUnsup:   true,
				wantStatCalls:    1,
				wantLstatCalls:   0,
				wantPlatFileHits: 1,
			},
			{
				name: "both_explicitly_supported",
				plat: &probedShellFilePlatform{
					openFileSupport:   platform.CapabilitySupported,
					shellFilesSupport: platform.CapabilitySupported,
				},
				wantStatCalls:    1,
				wantLstatCalls:   2,
				wantPlatFileHits: 3,
			},
			{
				name:             "default_without_probe_supported",
				plat:             &asyncTestPlatform{},
				wantStatCalls:    1,
				wantLstatCalls:   2,
				wantPlatFileHits: 3,
			},
			{
				name:             "missing_interfaces_short_circuit",
				plat:             &bareNoCapPlatform{},
				wantOpenUnsup:    true,
				wantShellUnsup:   true,
				wantStatCalls:    0,
				wantLstatCalls:   0,
				wantPlatFileHits: 0,
			},
		} {
			statCalls.Store(0)
			lstatCalls.Store(0)
			var hits atomic.Int32
			attachHooks := func(a *asyncTestPlatform) {
				a.onOpenFile = func(_ context.Context, _ string, _ platform.Window, done func(error)) { hits.Add(1); done(nil) }
				a.onRevealFile = func(_ context.Context, _ string, _ platform.Window, done func(error)) { hits.Add(1); done(nil) }
				a.onTrashFile = func(_ context.Context, _ string, _ platform.Window, done func(error)) { hits.Add(1); done(nil) }
			}
			switch p := tc.plat.(type) {
			case *probedShellFilePlatform:
				attachHooks(&p.asyncTestPlatform)
			case *asyncTestPlatform:
				attachHooks(p)
			}
			l, openOK := resolveNativeOpenFile(tc.plat)
			if tc.wantOpenUnsup && (l != nil || openOK) {
				t.Fatalf("%s resolveNativeOpenFile = (%v, %v), want (nil, false)", tc.name, l, openOK)
			}
			if !tc.wantOpenUnsup && (l == nil || !openOK) {
				t.Fatalf("%s resolveNativeOpenFile = (%v, %v), want (non-nil, true)", tc.name, l, openOK)
			}
			sf, shellOK := resolveNativeShellFiles(tc.plat)
			if tc.wantShellUnsup && (sf != nil || shellOK) {
				t.Fatalf("%s resolveNativeShellFiles = (%v, %v), want (nil, false)", tc.name, sf, shellOK)
			}
			if !tc.wantShellUnsup && (sf == nil || !shellOK) {
				t.Fatalf("%s resolveNativeShellFiles = (%v, %v), want (non-nil, true)", tc.name, sf, shellOK)
			}
			hc.app.attachPlatform(tc.plat)

			var openErr, revealErr, trashErr error
			hc.app.OpenFile(t.Context(), LocalFile(sample), func(err error) { openErr = err })
			hc.app.RevealFile(t.Context(), LocalFile(sample), func(err error) { revealErr = err })
			hc.app.TrashFile(t.Context(), LocalFile(sample), func(err error) { trashErr = err })
			hc.Settle()

			if tc.wantOpenUnsup != errors.Is(openErr, ErrUnsupported) {
				t.Fatalf("%s OpenFile err = %v, wantUnsup=%v", tc.name, openErr, tc.wantOpenUnsup)
			}
			if tc.wantShellUnsup != errors.Is(revealErr, ErrUnsupported) || tc.wantShellUnsup != errors.Is(trashErr, ErrUnsupported) {
				t.Fatalf("%s ShellFiles errs = (reveal=%v trash=%v), wantUnsup=%v", tc.name, revealErr, trashErr, tc.wantShellUnsup)
			}
			if statCalls.Load() != tc.wantStatCalls || lstatCalls.Load() != tc.wantLstatCalls || hits.Load() != tc.wantPlatFileHits {
				t.Fatalf("%s counts = (stat=%d lstat=%d hits=%d), want (%d,%d,%d)",
					tc.name, statCalls.Load(), lstatCalls.Load(), hits.Load(),
					tc.wantStatCalls, tc.wantLstatCalls, tc.wantPlatFileHits)
			}
		}

		// Headless -> native rebind to probed-unsupported platform settles ErrUnsupported
		// in commitShellFileOnUI without invoking platform file methods.
		hc.app.attachPlatform(nil)
		var rebindHits atomic.Int32
		var rebindOpen, rebindReveal, rebindTrash error
		hc.app.OpenFile(t.Context(), LocalFile(sample), func(err error) { rebindOpen = err })
		hc.app.RevealFile(t.Context(), LocalFile(sample), func(err error) { rebindReveal = err })
		hc.app.TrashFile(t.Context(), LocalFile(sample), func(err error) { rebindTrash = err })
		rebindPlat := &probedShellFilePlatform{
			openFileSupport:   platform.CapabilityUnsupported,
			shellFilesSupport: platform.CapabilityUnsupported,
		}
		rebindPlat.onOpenFile = func(_ context.Context, _ string, _ platform.Window, done func(error)) { rebindHits.Add(1); done(nil) }
		rebindPlat.onRevealFile = func(_ context.Context, _ string, _ platform.Window, done func(error)) { rebindHits.Add(1); done(nil) }
		rebindPlat.onTrashFile = func(_ context.Context, _ string, _ platform.Window, done func(error)) { rebindHits.Add(1); done(nil) }
		hc.app.attachPlatform(rebindPlat)
		hc.Settle()
		if !errors.Is(rebindOpen, ErrUnsupported) || !errors.Is(rebindReveal, ErrUnsupported) || !errors.Is(rebindTrash, ErrUnsupported) || rebindHits.Load() != 0 {
			t.Fatalf("rebind probed-unsupported = (open=%v reveal=%v trash=%v hits=%d)",
				rebindOpen, rebindReveal, rebindTrash, rebindHits.Load())
		}
	})

	t.Run("enter_input_dispatch_record_last_input_and_launch_source_window_6_levels", func(t *testing.T) {
		app := NewApp()
		t.Cleanup(app.closeApp)
		hc1 := newHeadlessCore(corebridge.HeadlessConfig{App: app, Root: Div().ID("box1").Style(NewStyle().Width(100).Height(100).Build())})
		hc2 := newHeadlessCore(corebridge.HeadlessConfig{App: app, Root: Div().ID("box2").Style(NewStyle().Width(100).Height(100).Build())})
		hc3 := newHeadlessCore(corebridge.HeadlessConfig{App: app, Root: Div().ID("box3").Style(NewStyle().Width(100).Height(100).Build())})
		t.Cleanup(hc1.Close)
		t.Cleanup(hc2.Close)
		t.Cleanup(hc3.Close)

		p1 := &shareTestPlatformWindow{name: "p1"}
		p2 := &shareTestPlatformWindow{name: "p2"}
		p3 := &shareTestPlatformWindow{name: "p3"}
		hc1.win.plat, hc2.win.plat, hc3.win.plat = p1, p2, p3

		// SendPointer PointerDown / PointerMove hits enterInputDispatch -> recordLastInputWindow;
		// repeated move hits same-window fast return; PointerLeave / PointerCancel ignored.
		hc2.SendPointer(corebridge.PointerInput{
			Phase: corebridge.PointerPhaseDown, Type: corebridge.PointerTypeMouse, Primary: true,
			Button: corebridge.PointerButtonPrimary, Buttons: corebridge.PointerButtonsPrimary,
			PositionX: 10, PositionY: 10,
		})
		hc2.SendPointer(corebridge.PointerInput{
			Phase: corebridge.PointerPhaseMove, Type: corebridge.PointerTypeMouse, Primary: true,
			PositionX: 12, PositionY: 12,
		})
		if app.sysOps.Load().lastInputWin != hc2.win {
			t.Fatal("PointerDown/Move did not record lastInputWin")
		}
		hc1.SendPointer(corebridge.PointerInput{
			Phase: corebridge.PointerPhaseLeave, Type: corebridge.PointerTypeMouse, Primary: true,
			PositionX: 10, PositionY: 10,
		})
		hc1.SendPointer(corebridge.PointerInput{
			Phase: corebridge.PointerPhaseCancel, Type: corebridge.PointerTypeMouse, Primary: true,
			PositionX: 10, PositionY: 10,
		})
		if app.sysOps.Load().lastInputWin != hc2.win {
			t.Fatal("PointerLeave/Cancel must not overwrite lastInputWin")
		}

		// Level 1: explicit live from.
		if got := app.launchSourceWindow(hc3.win); got != p3 {
			t.Fatalf("Level 1 launchSourceWindow = %v, want p3", got)
		}
		// Level 2: first visible active window (hc1 is active).
		hc1.win.active, hc2.win.active, hc3.win.active = true, false, false
		if got := app.launchSourceWindow(nil); got != p1 {
			t.Fatalf("Level 2 launchSourceWindow = %v, want p1", got)
		}
		// Level 3: visible lastInputWin (hc2) when no visible active window.
		hc1.win.active = false
		if got := app.launchSourceWindow(nil); got != p2 {
			t.Fatalf("Level 3 launchSourceWindow = %v, want p2", got)
		}
		// Level 4: first visible live window (hc1) when lastInputWin is hidden.
		hc2.win.hidden = true
		if got := app.launchSourceWindow(nil); got != p1 {
			t.Fatalf("Level 4 launchSourceWindow = %v, want p1", got)
		}
		// Level 5a: all hidden -> active window (hc3).
		hc1.win.hidden, hc3.win.hidden = true, true
		hc3.win.active = true
		if got := app.launchSourceWindow(nil); got != p3 {
			t.Fatalf("Level 5a launchSourceWindow = %v, want p3", got)
		}
		// Level 5b: all hidden, none active -> lastInputWin (hc2).
		hc3.win.active = false
		if got := app.launchSourceWindow(nil); got != p2 {
			t.Fatalf("Level 5b launchSourceWindow = %v, want p2", got)
		}
		// Level 5c: all hidden, none active, no lastInputWin -> first live window (hc1).
		app.sysOps.Load().lastInputWin = nil
		if got := app.launchSourceWindow(nil); got != p1 {
			t.Fatalf("Level 5c launchSourceWindow = %v, want p1", got)
		}
		// Level 6: no live windows -> nil.
		hc1.win.closed, hc2.win.closed, hc3.win.closed = true, true, true
		if got := app.launchSourceWindow(nil); got != nil {
			t.Fatalf("Level 6 launchSourceWindow = %v, want nil", got)
		}
		// Restore closed flag so t.Cleanup(Close) runs cleanly.
		hc1.win.closed, hc2.win.closed, hc3.win.closed = false, false, false

		// recordLastInputWindow on closed App does not trigger ensureSysOps().
		closedApp := NewApp()
		closedApp.closeApp()
		closedApp.recordLastInputWindow(hc1.win)
		if closedApp.sysOps.Load() != nil {
			t.Fatal("recordLastInputWindow on closed App must not allocate sysOps")
		}
	})
}
