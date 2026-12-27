package core

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/image/bmp"
	"golang.org/x/image/tiff"

	"github.com/linuxsong/ambi/internal/corebridge"
	"github.com/linuxsong/ambi/internal/platform"
)

type stubPlainPlatform struct {
	text       string
	hasText    bool
	readCalls  atomic.Int32
	writeCalls atomic.Int32
}

func (p *stubPlainPlatform) Run(func()) error { return nil }
func (p *stubPlainPlatform) Quit()            {}
func (p *stubPlainPlatform) Post(fn func())   { fn() }
func (p *stubPlainPlatform) NewWindow(platform.WindowOptions, platform.Handler) (platform.Window, error) {
	return nil, ErrUnsupported
}
func (p *stubPlainPlatform) DoubleClickInterval() time.Duration {
	return platform.DefaultDoubleClickInterval
}
func (p *stubPlainPlatform) ReadClipboard() (string, bool) {
	p.readCalls.Add(1)
	return p.text, p.hasText
}
func (p *stubPlainPlatform) WriteClipboard(text string) {
	p.writeCalls.Add(1)
	p.text = text
	p.hasText = true
}
func (p *stubPlainPlatform) OpenFiles(context.Context, platform.OpenOptions, func([]string, error)) {}
func (p *stubPlainPlatform) SaveFile(context.Context, platform.SaveOptions, func(string, error))    {}
func (p *stubPlainPlatform) SetMenus([]platform.Menu, func(string))                                 {}
func (p *stubPlainPlatform) MotionMode(bool) platform.MotionMode                                    { return platform.MotionFull }
func (p *stubPlainPlatform) DarkAppearance() bool                                                   { return false }
func (p *stubPlainPlatform) WatchAppearance(func())                                                 {}
func (p *stubPlainPlatform) SetAppHandler(platform.AppHandler)                                      {}

type stubRichPlatform struct {
	stubPlainPlatform
	formats       platform.ClipboardFormat
	owns          bool
	writeTextCall int
	writeDataCall int
	lastWriteData platform.ClipboardData
	writeErr      error
	clearErr      error
	readData      platform.ClipboardData
	readErr       error
	readCallsRich int
	holdRead      bool
	heldDone      func(platform.ClipboardData, error)
	heldDones     []func(platform.ClipboardData, error)
	dupReadCb     bool
	watcher       func()
	watchSets     int
	watchClears   int
}

func (p *stubRichPlatform) ClipboardFormats() platform.ClipboardFormat { return p.formats }
func (p *stubRichPlatform) OwnsClipboard() bool                        { return p.owns }
func (p *stubRichPlatform) WriteClipboardText(text string) error {
	p.writeTextCall++
	if p.writeErr != nil {
		return p.writeErr
	}
	p.formats = platform.ClipboardText
	p.owns = true
	p.readData = platform.ClipboardData{Text: text, HasText: true}
	return nil
}
func (p *stubRichPlatform) WriteClipboardData(d platform.ClipboardData) error {
	p.writeDataCall++
	p.lastWriteData = d
	if p.writeErr != nil {
		return p.writeErr
	}
	p.formats = platform.ClipboardDataFormats(d)
	p.owns = true
	p.readData = d
	return nil
}
func (p *stubRichPlatform) ReadClipboardData(_ platform.ClipboardFormat, done func(platform.ClipboardData, error)) {
	p.readCallsRich++
	if p.holdRead {
		p.heldDone = done
		p.heldDones = append(p.heldDones, done)
		return
	}
	done(p.readData, p.readErr)
	if p.dupReadCb {
		done(p.readData, p.readErr)
	}
}
func (p *stubRichPlatform) ClearClipboard() error {
	if p.clearErr != nil {
		return p.clearErr
	}
	p.formats = 0
	p.owns = false
	p.readData = platform.ClipboardData{}
	return nil
}
func (p *stubRichPlatform) WatchClipboard(fn func()) {
	p.watcher = fn
	if fn != nil {
		p.watchSets++
	} else {
		p.watchClears++
	}
}

type stubAsyncRichPlatform struct {
	stubRichPlatform
	writeHandler func(platform.ClipboardWriteResult)
}

func (p *stubAsyncRichPlatform) SetClipboardWriteHandler(fn func(platform.ClipboardWriteResult)) {
	p.writeHandler = fn
}

type virtualReadFileHandle struct {
	name     string
	mime     string
	data     []byte
	openErr  error
	closeErr error
	closed   atomic.Int32
}

type errCloseReader struct {
	io.Reader
	closeErr error
}

func (r errCloseReader) Close() error { return r.closeErr }

func (v *virtualReadFileHandle) Name() string                       { return v.name }
func (v *virtualReadFileHandle) MIMEType() string                   { return v.mime }
func (v *virtualReadFileHandle) Size() int64                        { return int64(len(v.data)) }
func (v *virtualReadFileHandle) Path() string                       { return "" }
func (v *virtualReadFileHandle) OpenWrite() (io.WriteCloser, error) { return nil, ErrUnsupported }
func (v *virtualReadFileHandle) Close() error                       { v.closed.Add(1); return nil }
func (v *virtualReadFileHandle) OpenRead() (io.ReadCloser, error) {
	if v.openErr != nil {
		return nil, v.openErr
	}
	return errCloseReader{Reader: bytes.NewReader(v.data), closeErr: v.closeErr}, nil
}

type panicAtImage struct {
	rect image.Rectangle
}

type reentrantCloseWatchPlatform struct {
	stubPlainPlatform
	app         *App
	lastWatch   func()
	detachCount int
}

func (p *reentrantCloseWatchPlatform) WatchClipboard(onChange func()) {
	p.lastWatch = onChange
	if onChange == nil {
		p.detachCount++
		return
	}
	if p.app != nil {
		p.app.closeApp()
	}
}

func (p panicAtImage) ColorModel() color.Model { return color.RGBAModel }
func (p panicAtImage) Bounds() image.Rectangle { return p.rect }
func (p panicAtImage) At(int, int) color.Color { panic("at-pixel-boom") }

type blockingAtImage struct {
	entered chan struct{}
	release chan struct{}
	once    sync.Once
}

func (b *blockingAtImage) ColorModel() color.Model { return color.RGBAModel }
func (b *blockingAtImage) Bounds() image.Rectangle { return image.Rect(0, 0, 2, 2) }
func (b *blockingAtImage) At(int, int) color.Color {
	b.once.Do(func() { close(b.entered) })
	<-b.release
	return color.RGBA{R: 1, G: 2, B: 3, A: 255}
}

func makeSmallRGBA() *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	img.SetRGBA(0, 0, color.RGBA{R: 255, G: 0, B: 0, A: 255})
	img.SetRGBA(1, 1, color.RGBA{R: 0, G: 255, B: 0, A: 255})
	return img
}

func TestClipboardHeadlessAllFormatsEmptyTextVirtualBudgetAndClear(t *testing.T) {
	hc := newAsyncTestHeadless(t, Div(), nil)
	app := hc.app

	// Nil receiver guards.
	var nilApp *App
	if !errors.Is(nilApp.WriteClipboard(TextPackage("x")), ErrUnavailable) ||
		!errors.Is(nilApp.ClearClipboard(), ErrUnavailable) ||
		nilApp.ClipboardFormats() != 0 ||
		nilApp.OwnsClipboard() {
		t.Fatal("nil App clipboard guards failed")
	}
	nilApp.ReadClipboard(context.Background(), DataFormatText, func(DataPackage, error) {})
	nilApp.OnClipboardChange(func(DataFormat) {})()
	nilApp.attachPlatform(nil)
	if nilApp.isAsyncClipboardBackend() {
		t.Fatal("nilApp.isAsyncClipboardBackend must be false")
	}
	nilApp.cancelClipboardImageOnUI(nil)
	var nilOp *clipboardReadOp
	nilOp.releasePending()
	nilOp.abortLifecycle()

	// Empty DataPackage rejected with ErrInvalidInput.
	if err := app.WriteClipboard(DataPackage{}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("WriteClipboard(empty) = %v, want ErrInvalidInput", err)
	}
	// Empty initial formats & ownership.
	if app.ClipboardFormats() != 0 || app.OwnsClipboard() {
		t.Fatalf("initial formats=%v owns=%t", app.ClipboardFormats(), app.OwnsClipboard())
	}

	// TextPackage("") is non-empty and round-trips HasText=true.
	var changeLog []DataFormat
	unsub := app.OnClipboardChange(func(f DataFormat) { changeLog = append(changeLog, f) })
	if err := app.WriteClipboard(TextPackage("")); err != nil {
		t.Fatalf("WriteClipboard(empty text) = %v", err)
	}
	if app.ClipboardFormats() != DataFormatText || !app.OwnsClipboard() {
		t.Fatalf("after empty text: formats=%v owns=%t", app.ClipboardFormats(), app.OwnsClipboard())
	}
	var gotPkg DataPackage
	var gotErr error
	app.ReadClipboard(context.Background(), DataFormatText, func(pkg DataPackage, err error) {
		gotPkg, gotErr = pkg, err
	})
	hc.Settle()
	if gotErr != nil || !gotPkg.hasText || gotPkg.Text != "" || gotPkg.Formats() != DataFormatText {
		t.Fatalf("empty text roundtrip = (%+v, %v)", gotPkg, gotErr)
	}

	// All 6 formats + zero raw handle caching (caller handle NOT closed; each read synthesizes fresh handle).
	dir := t.TempDir()
	diskPath := filepath.Join(dir, "clip.txt")
	if err := os.WriteFile(diskPath, []byte("disk-bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	callerDisk := LocalFile(diskPath)
	callerVirt := &virtualReadFileHandle{name: "virt.txt", mime: "text/plain", data: []byte("virt-bytes")}
	img := makeSmallRGBA()
	fullPkg := DataPackage{
		Text:      "hi",
		hasText:   true,
		HTML:      "<b>hi</b>",
		Image:     img,
		URLs:      []string{"https://ambi.test"},
		Files:     []FileHandle{nil, callerDisk, callerVirt},
		Custom:    map[string][]byte{"application/x-ambi": {7, 8}},
		Sensitive: true,
	}
	if err := app.WriteClipboard(fullPkg); err != nil {
		t.Fatalf("WriteClipboard(all 6 formats) = %v", err)
	}
	// Caller handles MUST NOT be closed by WriteClipboard!
	if callerVirt.closed.Load() != 0 {
		t.Fatalf("WriteClipboard closed caller virtual handle: %d", callerVirt.closed.Load())
	}
	if rc, err := callerDisk.OpenRead(); err != nil {
		t.Fatalf("WriteClipboard closed caller local handle: %v", err)
	} else {
		_ = rc.Close()
	}
	_ = callerDisk.Close()

	allFmt := DataFormatText | DataFormatHTML | DataFormatImage | DataFormatURLs | DataFormatFiles | DataFormatCustom
	if app.ClipboardFormats() != allFmt {
		t.Fatalf("ClipboardFormats = %v, want %v", app.ClipboardFormats(), allFmt)
	}

	// Read twice independently: closing handles from read #1 must NOT affect read #2.
	var r1, r2 DataPackage
	app.ReadClipboard(context.Background(), allFmt, func(pkg DataPackage, err error) {
		if err != nil {
			t.Errorf("read1 err = %v", err)
		}
		r1 = pkg
	})
	app.ReadClipboard(context.Background(), allFmt, func(pkg DataPackage, err error) {
		if err != nil {
			t.Errorf("read2 err = %v", err)
		}
		r2 = pkg
	})
	hc.Settle()
	if len(r1.Files) != 2 || len(r2.Files) != 2 || !r1.Sensitive || r1.HTML != "<b>hi</b>" || r1.Image == nil || r2.Image == nil {
		t.Fatalf("all-format read mismatch: r1=%+v r2=%+v", r1, r2)
	}
	// Image snapshots are deep-copied on ingest and return (P2-5): mutating the
	// caller's source image or read #1's returned image must NOT taint read #2.
	img.SetRGBA(0, 0, color.RGBA{R: 1, G: 2, B: 3, A: 255})
	if r1RGBA, ok := r1.Image.(*image.RGBA); !ok {
		t.Fatalf("r1.Image = %T, want *image.RGBA", r1.Image)
	} else {
		if r1RGBA.RGBAAt(0, 0) != (color.RGBA{R: 255, G: 0, B: 0, A: 255}) {
			t.Fatalf("source image mutation tainted snapshot: %+v", r1RGBA.RGBAAt(0, 0))
		}
		r1RGBA.SetRGBA(0, 0, color.RGBA{R: 9, G: 8, B: 7, A: 255})
	}
	if r2RGBA, ok := r2.Image.(*image.RGBA); !ok || r2RGBA.RGBAAt(0, 0) != (color.RGBA{R: 255, G: 0, B: 0, A: 255}) {
		t.Fatalf("returned image mutation tainted second read: %T %+v", r2.Image, r2.Image)
	}
	// Verify virtual handle metadata, read, OpenWrite ErrUnsupported, Close, post-close fs.ErrClosed.
	vh1 := r1.Files[1]
	if vh1.Name() != "virt.txt" || vh1.MIMEType() != "text/plain" || vh1.Size() != 10 || vh1.Path() != "" {
		t.Fatalf("memFileHandle metadata = (%q, %q, %d, %q)", vh1.Name(), vh1.MIMEType(), vh1.Size(), vh1.Path())
	}
	if _, err := vh1.OpenWrite(); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("memFileHandle OpenWrite = %v, want ErrUnsupported", err)
	}
	if rc, err := vh1.OpenRead(); err != nil {
		t.Fatal(err)
	} else {
		b, _ := io.ReadAll(rc)
		_ = rc.Close()
		if string(b) != "virt-bytes" {
			t.Fatalf("memFileHandle content = %q", b)
		}
	}
	_ = r1.Close()
	if _, err := vh1.OpenRead(); !errors.Is(err, fs.ErrClosed) {
		t.Fatalf("closed memFileHandle OpenRead = %v, want fs.ErrClosed", err)
	}
	if _, err := vh1.OpenWrite(); !errors.Is(err, fs.ErrClosed) {
		t.Fatalf("closed memFileHandle OpenWrite = %v, want fs.ErrClosed", err)
	}
	// r2's handles remain completely usable after r1.Close()!
	if rc, err := r2.Files[1].OpenRead(); err != nil {
		t.Fatalf("r2 virtual handle broken by r1.Close(): %v", err)
	} else {
		b, _ := io.ReadAll(rc)
		_ = rc.Close()
		if string(b) != "virt-bytes" {
			t.Fatalf("r2 virtual content = %q", b)
		}
	}
	_ = r2.Close()

	// Virtual handle package-wide 16 MiB budget exceeded -> ErrDataTooLarge, previous clipboard preserved.
	halfBig := bytes.Repeat([]byte{'a'}, platform.MaxDataPackageBytes/2+1)
	errOver := app.WriteClipboard(FilesPackage(
		&virtualReadFileHandle{name: "big1", data: halfBig},
		&virtualReadFileHandle{name: "big2", data: halfBig},
	))
	if !errors.Is(errOver, ErrDataTooLarge) {
		t.Fatalf("virtual handles >16MiB err = %v, want ErrDataTooLarge", errOver)
	}
	if app.ClipboardFormats() != allFmt {
		t.Fatal("failed oversized virtual write clobbered previous clipboard")
	}
	// Virtual handle OpenRead error & rc.Close() error propagation.
	errOpen := errors.New("open-fail")
	if err := app.WriteClipboard(FilesPackage(&virtualReadFileHandle{name: "bad-open", openErr: errOpen})); !errors.Is(err, errOpen) {
		t.Fatalf("virtual openErr = %v, want %v", err, errOpen)
	}
	errClose := errors.New("close-fail")
	if err := app.WriteClipboard(FilesPackage(&virtualReadFileHandle{name: "bad-close", data: []byte("ok"), closeErr: errClose})); !errors.Is(err, errClose) {
		t.Fatalf("virtual closeErr = %v, want %v", err, errClose)
	}

	// want == 0 returns empty DataPackage cleanly; nil done and nil ctx handled.
	var nilCtx context.Context
	app.ReadClipboard(nilCtx, 0, func(pkg DataPackage, err error) {
		if err != nil || !pkg.IsEmpty() {
			t.Errorf("want=0 read = (%+v, %v)", pkg, err)
		}
	})
	app.ReadClipboard(context.Background(), DataFormatText, nil)
	hc.Settle()

	// ClearClipboard clears formats & ownership and fires OnClipboardChange; unsubscribe stops future notifications.
	if err := app.ClearClipboard(); err != nil {
		t.Fatalf("ClearClipboard = %v", err)
	}
	if app.ClipboardFormats() != 0 || app.OwnsClipboard() {
		t.Fatalf("after ClearClipboard: formats=%v owns=%t", app.ClipboardFormats(), app.OwnsClipboard())
	}
	countBeforeUnsub := len(changeLog)
	unsub()
	unsub() // idempotent
	_ = app.WriteClipboard(TextPackage("after-unsub"))
	if len(changeLog) != countBeforeUnsub {
		t.Fatalf("unsubscribed listener fired: %v", changeLog)
	}

	// Subscriber unsubscribing sibling mid-notification skips unsubscribed sibling cleanly.
	var sub2Fired bool
	var unsub2 func()
	unsub1 := app.OnClipboardChange(func(DataFormat) { unsub2() })
	unsub2 = app.OnClipboardChange(func(DataFormat) { sub2Fired = true })
	_ = app.WriteClipboard(TextPackage("reentrant-unsub"))
	unsub1()
	if sub2Fired {
		t.Fatal("unsubscribed sibling still fired in notifyClipboardChange")
	}
	// OnClipboardChange(nil) is a no-op.
	app.OnClipboardChange(nil)()
}

func TestClipboardSensitiveTextNeverUsesPlainFastPath(t *testing.T) {
	hc := newAsyncTestHeadless(t, Div(), nil)
	app := hc.app
	plat := &stubRichPlatform{}
	app.attachPlatform(plat)

	// Non-sensitive plain text uses WriteClipboardText fast path.
	if err := app.WriteClipboard(TextPackage("public")); err != nil {
		t.Fatal(err)
	}
	if plat.writeTextCall != 1 || plat.writeDataCall != 0 {
		t.Fatalf("plain text calls: text=%d data=%d, want 1/0", plat.writeTextCall, plat.writeDataCall)
	}

	// Sensitive plain text MUST bypass WriteClipboardText and use WriteClipboardData with Sensitive=true, HasText=true!
	sens := TextPackage("s3cr3t")
	sens.Sensitive = true
	if err := app.WriteClipboard(sens); err != nil {
		t.Fatal(err)
	}
	if plat.writeTextCall != 1 || plat.writeDataCall != 1 || !plat.lastWriteData.Sensitive || !plat.lastWriteData.HasText || plat.lastWriteData.Text != "s3cr3t" {
		t.Fatalf("sensitive text calls: text=%d data=%d payload=%+v", plat.writeTextCall, plat.writeDataCall, plat.lastWriteData)
	}

	// Native platform rejects virtual FileHandle without local path.
	if err := app.WriteClipboard(FilesPackage(&virtualReadFileHandle{name: "v"})); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("native virtual FileHandle err = %v, want ErrUnsupported", err)
	}

	// Write errors preserve previous last snapshot & fail cleanly without firing OnClipboardChange.
	plat.writeErr = ErrUnavailable
	if err := app.WriteClipboard(TextPackage("fail-text")); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("WriteClipboardText err = %v", err)
	}
	if err := app.WriteClipboard(ImagePackage(makeSmallRGBA())); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("WriteClipboardData(image) err = %v", err)
	}
	if len(app.clipboard.activeImages) != 0 {
		t.Fatalf("failed image write leaked activeImages: %d", len(app.clipboard.activeImages))
	}
	plat.writeErr = nil
	plat.clearErr = ErrUnavailable
	if err := app.ClearClipboard(); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("ClearClipboard err = %v", err)
	}
	plat.clearErr = nil
	if err := app.ClearClipboard(); err != nil {
		t.Fatalf("ClearClipboard ok = %v", err)
	}
	if app.clipboard.hasLast || app.OwnsClipboard() {
		t.Fatalf("after sync ClearClipboard: hasLast=%t owns=%t", app.clipboard.hasLast, app.OwnsClipboard())
	}

	// Sync backend read when OwnsClipboard()==true && hasLast==true uses last snapshot without calling platform ReadClipboardData.
	dir := t.TempDir()
	fPath := filepath.Join(dir, "sync.txt")
	_ = os.WriteFile(fPath, []byte("x"), 0o600)
	if err := app.WriteClipboard(DataPackage{Text: "owned", hasText: true, Files: []FileHandle{nil, LocalFile(fPath)}}); err != nil {
		t.Fatal(err)
	}
	var gotOwned DataPackage
	app.ReadClipboard(context.Background(), DataFormatText, func(pkg DataPackage, err error) {
		if err != nil {
			t.Errorf("owned read err = %v", err)
		}
		gotOwned = pkg
	})
	hc.Settle()
	if plat.readCallsRich != 0 || gotOwned.Text != "owned" || len(gotOwned.Files) != 0 {
		t.Fatalf("owned sync read: platCalls=%d got=%+v", plat.readCallsRich, gotOwned)
	}

	// hasLast == false (e.g. after attachPlatform rebind while platform claims owns=true) MUST fall through to cb.ReadClipboardData!
	plat.owns = true
	plat.readData = platform.ClipboardData{Text: "from-plat", HasText: true, Files: []string{"", fPath}, Custom: map[string][]byte{"application/x-k": {1}}}
	app.attachPlatform(plat)
	var gotRebind DataPackage
	app.ReadClipboard(context.Background(), DataFormatText|DataFormatFiles|DataFormatCustom, func(pkg DataPackage, err error) {
		if err != nil {
			t.Errorf("rebind read err = %v", err)
		}
		gotRebind = pkg
	})
	hc.Settle()
	if plat.readCallsRich != 1 || gotRebind.Text != "from-plat" || len(gotRebind.Files) != 1 || len(gotRebind.Custom) != 1 {
		t.Fatalf("hasLast=false fallthrough failed: platCalls=%d got=%+v", plat.readCallsRich, gotRebind)
	}
	_ = gotRebind.Close()

	// ClipboardWatcher attach 0->1, external change clears last when !owns, rebind reattaches, unsubscribe 1->0 detaches.
	var watchedFmts []DataFormat
	unsubW := app.OnClipboardChange(func(f DataFormat) { watchedFmts = append(watchedFmts, f) })
	if plat.watchSets != 1 || !app.clipboard.watcherAttached {
		t.Fatalf("watcher not attached: sets=%d attached=%t", plat.watchSets, app.clipboard.watcherAttached)
	}
	plat.owns = false
	plat.formats = platform.ClipboardHTML
	plat.watcher()
	if len(watchedFmts) != 1 || watchedFmts[0] != DataFormatHTML || app.clipboard.hasLast {
		t.Fatalf("watcher notification mismatch: fmts=%v hasLast=%t", watchedFmts, app.clipboard.hasLast)
	}
	clearsBeforeRebind := plat.watchClears
	plat2 := &stubRichPlatform{}
	app.attachPlatform(plat2)
	if plat.watchClears != clearsBeforeRebind+1 || plat2.watchSets != 1 {
		t.Fatalf("attachPlatform rebind watcher mismatch: oldClears=%d->%d newSets=%d", clearsBeforeRebind, plat.watchClears, plat2.watchSets)
	}
	unsubW()
	if plat2.watchClears != 1 || app.clipboard.watcherAttached {
		t.Fatalf("unsubscribe did not detach watcher: clears=%d attached=%t", plat2.watchClears, app.clipboard.watcherAttached)
	}
}

func TestClipboardPlainFallbackMixedWantReturnsText(t *testing.T) {
	hc := newAsyncTestHeadless(t, Div(), nil)
	app := hc.app
	plat := &stubPlainPlatform{text: "plain-only", hasText: true}
	app.attachPlatform(plat)

	// Privacy guard: ClipboardFormats & OwnsClipboard never call ReadClipboard on fallback platforms.
	if app.ClipboardFormats() != 0 || app.OwnsClipboard() || plat.readCalls.Load() != 0 {
		t.Fatalf("fallback probe leaked read: fmt=%v owns=%t reads=%d", app.ClipboardFormats(), app.OwnsClipboard(), plat.readCalls.Load())
	}

	// Write non-text rejected with ErrUnsupported; plain text writes directly with 0 writes to last.
	if err := app.WriteClipboard(HTMLPackage("<b>x</b>", "")); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("fallback HTML write = %v, want ErrUnsupported", err)
	}
	if err := app.WriteClipboard(TextPackage("updated")); err != nil {
		t.Fatalf("fallback text write = %v", err)
	}
	if app.clipboard.hasLast || plat.text != "updated" {
		t.Fatalf("fallback write touched last or missed plat: hasLast=%t text=%q", app.clipboard.hasLast, plat.text)
	}

	// want without DataFormatText skips plat.ReadClipboard() and returns ErrUnsupported!
	var imgErr error
	app.ReadClipboard(context.Background(), DataFormatImage, func(_ DataPackage, err error) { imgErr = err })
	hc.Settle()
	if !errors.Is(imgErr, ErrUnsupported) || plat.readCalls.Load() != 0 {
		t.Fatalf("fallback image read: err=%v reads=%d, want ErrUnsupported/0", imgErr, plat.readCalls.Load())
	}

	// Mixed want (DataFormatText | DataFormatHTML) returns available plain text cleanly!
	var mixedPkg DataPackage
	var mixedErr error
	app.ReadClipboard(context.Background(), DataFormatText|DataFormatHTML, func(pkg DataPackage, err error) {
		mixedPkg, mixedErr = pkg, err
	})
	hc.Settle()
	if mixedErr != nil || !mixedPkg.hasText || mixedPkg.Text != "updated" || plat.readCalls.Load() != 1 {
		t.Fatalf("fallback mixed read: pkg=%+v err=%v reads=%d", mixedPkg, mixedErr, plat.readCalls.Load())
	}

	// Oversized plain fallback text returns ErrDataTooLarge.
	plat.text = strings.Repeat("x", platform.MaxDataPackageBytes+1)
	var bigErr error
	app.ReadClipboard(context.Background(), DataFormatText, func(_ DataPackage, err error) { bigErr = err })
	hc.Settle()
	if !errors.Is(bigErr, ErrDataTooLarge) {
		t.Fatalf("fallback oversized read err = %v, want ErrDataTooLarge", bigErr)
	}

	// ClearClipboard writes "" on fallback with 0 writes to last.
	if err := app.ClearClipboard(); err != nil || plat.text != "" || app.clipboard.hasLast {
		t.Fatalf("fallback ClearClipboard: text=%q hasLast=%t", plat.text, app.clipboard.hasLast)
	}
}

func TestHeadlessClipboardSyncAsyncModeSwitchNoSplitBrain(t *testing.T) {
	hc := newAsyncTestHeadless(t, Div(), nil)
	app := hc.app
	if app.isAsyncClipboardBackend() {
		t.Fatal("initial headless clipboard must be sync")
	}
	mem := app.clipboard.ensureMem(app)

	// 1. Sync mode write "A" (0 writes to last).
	if err := app.WriteClipboard(TextPackage("A")); err != nil {
		t.Fatal(err)
	}
	if app.clipboard.hasLast {
		t.Fatal("headless sync write must NOT touch last")
	}

	// 2. Switch to async mode, write "B", verify confirmed stays "A" until settled.
	mem.setAsyncMode(true)
	mem.setAsyncMode(true) // idempotent
	if !app.isAsyncClipboardBackend() {
		t.Fatal("headless async mode must report isAsyncClipboardBackend()==true")
	}
	if err := app.WriteClipboard(TextPackage("B")); err != nil {
		t.Fatal(err)
	}
	var beforeSettle DataPackage
	app.ReadClipboard(context.Background(), DataFormatText, func(pkg DataPackage, _ error) { beforeSettle = pkg })
	hc.Settle()
	if beforeSettle.Text != "A" {
		t.Fatalf("async write committed prematurely: got %q, want A", beforeSettle.Text)
	}
	if !mem.settleAsyncWrite(nil) {
		t.Fatal("expected queued async write")
	}

	// 3. Queue a second async write "STALE", switch back to sync mode, write "C",
	//    then settle stale queued write: old modeGen MUST NOT overwrite "C"!
	if err := app.WriteClipboard(TextPackage("STALE")); err != nil {
		t.Fatal(err)
	}
	mem.setAsyncMode(false)
	var afterSwitch DataPackage
	app.ReadClipboard(context.Background(), DataFormatText, func(pkg DataPackage, _ error) { afterSwitch = pkg })
	hc.Settle()
	if afterSwitch.Text != "B" {
		t.Fatalf("switch back to sync read stale value %q, want B", afterSwitch.Text)
	}
	if err := app.WriteClipboard(TextPackage("C")); err != nil {
		t.Fatal(err)
	}
	var staleDiag []error
	app.OnError(func(err error) { staleDiag = append(staleDiag, err) })
	if !mem.settleAsyncWrite(nil) {
		t.Fatal("expected stale queued write to drain")
	}
	if mem.settleAsyncWrite(nil) {
		t.Fatal("empty queue should return false")
	}
	var afterSttle DataPackage
	app.ReadClipboard(context.Background(), DataFormatText, func(pkg DataPackage, _ error) { afterSttle = pkg })
	hc.Settle()
	if afterSttle.Text != "C" {
		t.Fatalf("stale modeGen settlement clobbered sync value: got %q, want C", afterSttle.Text)
	}
	if len(staleDiag) != 1 || !errors.Is(staleDiag[0], ErrCanceled) {
		t.Fatalf("stale modeGen settlement diag = %v, want ErrCanceled", staleDiag)
	}
}

func TestAsyncClipboardW1OkW2FailAndClear(t *testing.T) {
	hc := newAsyncTestHeadless(t, Div(), nil)
	app := hc.app
	mem := app.clipboard.ensureMem(app)
	mem.setAsyncMode(true)

	var changes []DataFormat
	var errs []error
	app.OnClipboardChange(func(f DataFormat) { changes = append(changes, f) })
	app.OnError(func(err error) { errs = append(errs, err) })

	// W1(ok) -> W2(fail): preserves W1, only W1 triggers OnClipboardChange, W2 reports App.OnError.
	if err := app.WriteClipboard(TextPackage("W1")); err != nil {
		t.Fatal(err)
	}
	if err := app.WriteClipboard(HTMLPackage("<b>W2</b>", "")); err != nil {
		t.Fatal(err)
	}
	if len(changes) != 0 {
		t.Fatalf("async writes fired OnClipboardChange before settlement: %v", changes)
	}
	mem.settleAsyncWrite(nil)            // W1 succeeds
	mem.settleAsyncWrite(ErrUnavailable) // W2 fails
	hc.Settle()
	if len(changes) != 1 || changes[0] != DataFormatText {
		t.Fatalf("changes = %v, want [DataFormatText]", changes)
	}
	if len(errs) != 1 || !errors.Is(errs[0], ErrUnavailable) {
		t.Fatalf("errs = %v, want [ErrUnavailable]", errs)
	}
	if app.ClipboardFormats() != DataFormatText || !app.OwnsClipboard() {
		t.Fatalf("W2(fail) corrupted W1 state: fmt=%v owns=%t", app.ClipboardFormats(), app.OwnsClipboard())
	}

	// Async Clear(fail) preserves W1; Async Clear(ok) clears unconditionally.
	if err := app.ClearClipboard(); err != nil {
		t.Fatal(err)
	}
	mem.settleAsyncWrite(ErrPermissionDenied)
	hc.Settle()
	if !app.OwnsClipboard() || len(changes) != 1 || len(errs) != 2 {
		t.Fatalf("failed async clear corrupted state: owns=%t changes=%v errs=%v", app.OwnsClipboard(), changes, errs)
	}
	if err := app.ClearClipboard(); err != nil {
		t.Fatal(err)
	}
	mem.settleAsyncWrite(nil)
	hc.Settle()
	if app.OwnsClipboard() || app.ClipboardFormats() != 0 || len(changes) != 2 || changes[1] != 0 {
		t.Fatalf("succeeded async clear state mismatch: owns=%t fmt=%v changes=%v", app.OwnsClipboard(), app.ClipboardFormats(), changes)
	}

	// Synchronous injected writeErr fails both write and clear immediately.
	mem.writeErr = ErrUnavailable
	if err := app.WriteClipboard(TextPackage("blocked")); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("injected writeErr write = %v", err)
	}
	if err := app.ClearClipboard(); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("injected writeErr clear = %v", err)
	}
	mem.writeErr = nil

	// External set/clear on memClipboard resets owns=false.
	mem.setExternal(clipboardSnapshot{text: "ext", hasText: true})
	if app.OwnsClipboard() || app.ClipboardFormats() != DataFormatText {
		t.Fatalf("setExternal state mismatch: owns=%t fmt=%v", app.OwnsClipboard(), app.ClipboardFormats())
	}
	mem.clearExternal()
	if app.ClipboardFormats() != 0 {
		t.Fatalf("clearExternal formats = %v", app.ClipboardFormats())
	}

	// Native AsyncClipboard platform: write/clear never touch last or fire OnClipboardChange before handler callback.
	asyncPlat := &stubAsyncRichPlatform{}
	app.attachPlatform(asyncPlat)
	if err := app.WriteClipboard(TextPackage("web-text")); err != nil {
		t.Fatal(err)
	}
	if err := app.WriteClipboard(HTMLPackage("<i>web</i>", "")); err != nil {
		t.Fatal(err)
	}
	if err := app.ClearClipboard(); err != nil {
		t.Fatal(err)
	}
	if app.clipboard.hasLast || len(changes) != 2 {
		t.Fatalf("native async platform touched last (%t) or fired early changes (%v)", app.clipboard.hasLast, changes)
	}
	asyncPlat.writeHandler(platform.ClipboardWriteResult{Kind: platform.ClipboardWriteSet, Formats: platform.ClipboardText})
	asyncPlat.writeHandler(platform.ClipboardWriteResult{Kind: platform.ClipboardWriteSet, Err: ErrUnavailable})
	hc.Settle()
	if len(changes) != 3 || len(errs) != 3 {
		t.Fatalf("native async handler counts: changes=%d errs=%d", len(changes), len(errs))
	}
}

func TestClipboardImageActiveSetCleanedAfterSuccessAndDecodeMatrix(t *testing.T) {
	hc := newAsyncTestHeadless(t, Div(), nil)
	app := hc.app

	// 1. Background PNG encoding removes itself from activeImages BEFORE ci.Done() closes!
	ci := encodeClipboardImage(app, makeSmallRGBA())
	<-ci.Done()
	if err := ci.encodeErr(); err != nil {
		t.Fatalf("encodeErr = %v", err)
	}
	pngBytes := ci.PNG()
	if len(pngBytes) == 0 || ci.Image() == nil {
		t.Fatal("encoded PNG or Image missing")
	}
	// Because postExternal ran BEFORE close(ci.done), a single Settle/drainExternalPosts MUST observe len(activeImages)==0.
	hc.Settle()
	if len(app.clipboard.activeImages) != 0 {
		t.Fatalf("activeImages not cleaned after success: %d", len(app.clipboard.activeImages))
	}

	// 2. Encode panic in At() recovers, reports App.OnError, cleans activeImages, PNG()==nil.
	var gotErrs []error
	app.OnError(func(err error) { gotErrs = append(gotErrs, err) })
	ciPanic := encodeClipboardImage(app, panicAtImage{rect: image.Rect(0, 0, 2, 2)})
	<-ciPanic.Done()
	hc.Settle()
	if ciPanic.PNG() != nil || ciPanic.encodeErr() == nil || len(app.clipboard.activeImages) != 0 || len(gotErrs) != 1 {
		t.Fatalf("panic encode state: png=%d err=%v active=%d diag=%v", len(ciPanic.PNG()), ciPanic.encodeErr(), len(app.clipboard.activeImages), gotErrs)
	}

	// 3. Encode error on bare non-headless App falls back to stderr cleanly.
	bareApp := NewApp()
	var stderrBuf bytes.Buffer
	bareApp.setStderrOut(&stderrBuf)
	ciBare := encodeClipboardImage(bareApp, panicAtImage{rect: image.Rect(0, 0, 2, 2)})
	<-ciBare.Done()
	if !strings.Contains(stderrBuf.String(), "clipboard image encode panic") {
		t.Fatalf("bare app encode error did not fall back to stderr: %q", stderrBuf.String())
	}
	bareApp.closeApp()

	// 4. Cancel during encoding returns ErrCanceled and boundedCancelWriter aborts on cancel/limit.
	blk := &blockingAtImage{entered: make(chan struct{}), release: make(chan struct{})}
	ciCancel := encodeClipboardImage(app, blk)
	<-blk.entered
	app.cancelClipboardImageOnUI(ciCancel)
	close(blk.release)
	<-ciCancel.Done()
	if !errors.Is(ciCancel.encodeErr(), ErrCanceled) || ciCancel.PNG() != nil {
		t.Fatalf("canceled image err=%v png=%d", ciCancel.encodeErr(), len(ciCancel.PNG()))
	}
	// 4b. Direct platform PendingImage.Cancel() while At() stays blocked MUST still
	// enqueue activeImages removal BEFORE closing ci.Done() (P1-1 single-winner hook).
	blkDirect := &blockingAtImage{entered: make(chan struct{}), release: make(chan struct{})}
	ciDirect := encodeClipboardImage(app, blkDirect)
	<-blkDirect.entered
	if len(app.clipboard.activeImages) != 1 {
		t.Fatalf("expected 1 active image before direct Cancel, got %d", len(app.clipboard.activeImages))
	}
	ciDirect.Cancel()
	// Do NOT release blkDirect.release yet: prove deterministically (P2-3) that
	// activeImages deletion was ALREADY enqueued onto extPosts BEFORE close(ci.done)
	// by inspecting extPosts.queue and running one synchronous drainExternalPosts().
	<-ciDirect.Done()
	app.postMu.Lock()
	queuedPosts := len(app.extPosts.queue)
	app.postMu.Unlock()
	if queuedPosts == 0 || len(app.clipboard.activeImages) != 1 {
		close(blkDirect.release)
		t.Fatalf("expected queued delete before drain: queued=%d active=%d", queuedPosts, len(app.clipboard.activeImages))
	}
	app.drainExternalPosts()
	if len(app.clipboard.activeImages) != 0 || !errors.Is(ciDirect.encodeErr(), ErrCanceled) {
		close(blkDirect.release)
		t.Fatalf("direct Cancel leaked activeImages=%d err=%v", len(app.clipboard.activeImages), ciDirect.encodeErr())
	}
	close(blkDirect.release)
	// Verify boundedCancelWriter cancel & limit paths directly.
	var stCanceled atomic.Uint32
	stCanceled.Store(uint32(clipImageCanceled))
	bwCancel := boundedCancelWriter{state: &stCanceled, limit: 16}
	if _, err := bwCancel.Write([]byte("a")); !errors.Is(err, ErrCanceled) {
		t.Fatalf("boundedCancelWriter canceled err = %v", err)
	}
	var stEnc atomic.Uint32
	bwLimit := boundedCancelWriter{state: &stEnc, limit: 2}
	if _, err := bwLimit.Write([]byte("abc")); !errors.Is(err, ErrDataTooLarge) {
		t.Fatalf("boundedCancelWriter limit err = %v", err)
	}

	// 5. decodeClipboardImage supports all 4 contract MIMEs + rejects empty, >64MiB, bad MIME, corrupt, oversized header.
	src := makeSmallRGBA()
	var pngBuf, jpgBuf, bmpBuf, tiffBuf bytes.Buffer
	if err := png.Encode(&pngBuf, src); err != nil {
		t.Fatal(err)
	}
	if err := jpeg.Encode(&jpgBuf, src, nil); err != nil {
		t.Fatal(err)
	}
	if err := bmp.Encode(&bmpBuf, src); err != nil {
		t.Fatal(err)
	}
	if err := tiff.Encode(&tiffBuf, src, nil); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		mime string
		data []byte
	}{
		{"image/png", pngBuf.Bytes()},
		{"image/jpeg", jpgBuf.Bytes()},
		{"image/bmp", bmpBuf.Bytes()},
		{"image/tiff", tiffBuf.Bytes()},
	} {
		dec, err := decodeClipboardImage(tc.data, tc.mime)
		if err != nil || dec.Bounds().Dx() != 2 || dec.Bounds().Dy() != 2 {
			t.Fatalf("decodeClipboardImage(%s) = (%v, %v)", tc.mime, dec, err)
		}
	}
	if _, err := decodeClipboardImage(nil, "image/png"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("empty decode err = %v, want ErrInvalidInput", err)
	}
	if _, err := decodeClipboardImage(make([]byte, platform.MaxClipboardImageBytes+1), "image/png"); !errors.Is(err, ErrDataTooLarge) {
		t.Fatalf(">64MiB decode err = %v, want ErrDataTooLarge", err)
	}
	if _, err := decodeClipboardImage(pngBuf.Bytes(), "image/webp"); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("webp decode err = %v, want ErrUnsupported", err)
	}
	if _, err := decodeClipboardImage([]byte("not-a-png"), "image/png"); err == nil {
		t.Fatal("corrupt png should fail DecodeConfig")
	}
	// Crafted PNG header claiming 9000x1 (with valid IHDR CRC) fails DecodeConfig pre-check with ErrDataTooLarge.
	hugePNG := patchPNGIHDRDims(pngBuf.Bytes(), 9000, 1)
	if _, err := decodeClipboardImage(hugePNG, "image/png"); !errors.Is(err, ErrDataTooLarge) {
		t.Fatalf("huge header PNG err = %v, want ErrDataTooLarge", err)
	}
	// Zero-dimension config and decoder panic are guarded cleanly in decodeClipboardImageWith.
	if _, err := decodeClipboardImageWith(
		[]byte{1},
		func(io.Reader) (image.Config, error) { return image.Config{Width: 0, Height: 2}, nil },
		png.Decode,
	); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("zero-dim decode err = %v, want ErrInvalidInput", err)
	}
	if _, err := decodeClipboardImageWith(
		[]byte{1},
		func(io.Reader) (image.Config, error) { return image.Config{Width: 2, Height: 2}, nil },
		func(io.Reader) (image.Image, error) { panic("decoder-crash") },
	); err == nil || !strings.Contains(err.Error(), "decoder-crash") {
		t.Fatalf("panicking decoder err = %v", err)
	}

	// 6. Platform async read with image decoding (success, decode error releasing sibling files, duplicate callback ignored).
	plat := &stubRichPlatform{}
	app.attachPlatform(plat)
	dir := t.TempDir()
	sibFile := filepath.Join(dir, "sib.txt")
	_ = os.WriteFile(sibFile, []byte("s"), 0o600)

	plat.readData = platform.ClipboardData{
		Text:       "with-img",
		HasText:    true,
		HTML:       "<i>i</i>",
		URLs:       []string{"https://img.test"},
		Files:      []string{sibFile},
		ImageBytes: pngBuf.Bytes(),
		ImageType:  "image/png",
	}
	plat.dupReadCb = true
	var imgReadCalls int
	var imgPkg DataPackage
	app.ReadClipboard(context.Background(), DataFormatText|DataFormatHTML|DataFormatURLs|DataFormatFiles|DataFormatImage, func(pkg DataPackage, err error) {
		imgReadCalls++
		if err != nil {
			t.Errorf("image read err = %v", err)
		}
		imgPkg = pkg
	})
	hc.Settle()
	if imgReadCalls != 1 || imgPkg.Image == nil || imgPkg.Text != "with-img" || len(imgPkg.Files) != 1 {
		t.Fatalf("async image read mismatch: calls=%d pkg=%+v", imgReadCalls, imgPkg)
	}
	_ = imgPkg.Close()

	// Decode failure closes sibling files before user error callback runs.
	plat.dupReadCb = false
	plat.readData = platform.ClipboardData{
		Files:      []string{sibFile},
		ImageBytes: []byte("corrupt-png"),
		ImageType:  "image/png",
	}
	var decFailErr error
	app.ReadClipboard(context.Background(), DataFormatFiles|DataFormatImage, func(pkg DataPackage, err error) {
		if len(pkg.Files) != 0 {
			t.Errorf("failed read leaked Files: %+v", pkg.Files)
		}
		decFailErr = err
	})
	hc.Settle()
	if decFailErr == nil {
		t.Fatal("corrupt image read expected decode error")
	}

	// Platform error & invalid readable custom key propagate cleanly.
	plat.readErr = ErrUnavailable
	var platReadErr error
	app.ReadClipboard(context.Background(), DataFormatText, func(_ DataPackage, err error) { platReadErr = err })
	hc.Settle()
	if !errors.Is(platReadErr, ErrUnavailable) {
		t.Fatalf("platform readErr = %v, want ErrUnavailable", platReadErr)
	}
	plat.readErr = nil
	plat.readData = platform.ClipboardData{Custom: map[string][]byte{"text/plain": {1}}}
	var badKeyErr error
	app.ReadClipboard(context.Background(), DataFormatCustom, func(_ DataPackage, err error) { badKeyErr = err })
	hc.Settle()
	if badKeyErr == nil {
		t.Fatal("invalid readable custom key expected error")
	}
}

func slicesCloneBytes(b []byte) []byte {
	out := make([]byte, len(b))
	copy(out, b)
	return out
}

func patchPNGIHDRDims(src []byte, w, h uint32) []byte {
	out := slicesCloneBytes(src)
	binary.BigEndian.PutUint32(out[16:20], w)
	binary.BigEndian.PutUint32(out[20:24], h)
	crc := crc32.ChecksumIEEE(out[12:29])
	binary.BigEndian.PutUint32(out[29:33], crc)
	return out
}

func TestCloseAppWithPendingClipboardImageNoDeadlockAndLifecycleCancel(t *testing.T) {
	// 1. finishCloseApp with active encoding image + pending appRead + attached watcher/async platform does NOT deadlock.
	app := NewApp()
	plat := &stubAsyncRichPlatform{}
	plat.holdRead = true
	app.attachPlatform(plat)
	app.OnClipboardChange(func(DataFormat) {})

	blk := &blockingAtImage{entered: make(chan struct{}), release: make(chan struct{})}
	ci := encodeClipboardImage(app, blk)
	<-blk.entered

	app.ReadClipboard(context.Background(), DataFormatText, func(DataPackage, error) {
		t.Error("closed App read callback must not run")
	})

	doneClose := make(chan struct{})
	go func() {
		// Unblock encoder slightly after closeApp starts; closeApp MUST cancel ci without holding postMu.
		<-ci.Done()
		close(blk.release)
	}()
	app.closeApp()
	close(doneClose)
	<-doneClose
	if plat.watchClears == 0 || plat.writeHandler != nil {
		t.Fatalf("closeAll did not detach platform callbacks: watchClears=%d handlerSet=%t", plat.watchClears, plat.writeHandler != nil)
	}
	// Late platform callback after closeApp is ignored safely.
	plat.heldDone(platform.ClipboardData{Text: "late"}, nil)
	if app.clipboard.pendingReads.Load() != 0 {
		t.Fatalf("pendingReads leaked after closeApp: %d", app.clipboard.pendingReads.Load())
	}

	// 2. Context cancellation (pre-canceled AND mid-flight AfterFunc) settles with ErrCanceled.
	hc := newAsyncTestHeadless(t, Div(), nil)
	rich := &stubRichPlatform{holdRead: true}
	hc.app.attachPlatform(rich)

	preCtx, preCancel := context.WithCancel(context.Background())
	preCancel()
	var preErr error
	hc.app.ReadClipboard(preCtx, DataFormatText, func(_ DataPackage, err error) { preErr = err })
	hc.Settle()
	if !errors.Is(preErr, ErrCanceled) {
		t.Fatalf("pre-canceled ReadClipboard err = %v, want ErrCanceled", preErr)
	}

	midCtx, midCancel := context.WithCancel(context.Background())
	var midErr error
	hc.app.ReadClipboard(midCtx, DataFormatText, func(_ DataPackage, err error) { midErr = err })
	midCancel()
	hc.Settle()
	if !errors.Is(midErr, ErrCanceled) {
		t.Fatalf("mid-flight canceled ReadClipboard err = %v, want ErrCanceled", midErr)
	}
	// Late platform callback after mid-flight cancel is ignored.
	rich.heldDone(platform.ClipboardData{Text: "late"}, nil)

	// 3. Component unmount cancels Cx.ReadClipboard even when platform NEVER replies, so Settle converges immediately!
	show := NewState(true)
	var siblingDone int
	var unmountedCalled int
	var childCx *Cx
	var siblingCx *Cx
	el := Func(func(cx *Cx) Element {
		return Column(
			Mount(func(ic *InitContext) *mountHookComp {
				return &mountHookComp{onMount: func(c *Cx) { siblingCx = c }}
			}),
			func() Element {
				if !show.Get(cx) {
					return Div()
				}
				return Mount(func(ic *InitContext) *mountHookComp {
					return &mountHookComp{onMount: func(c *Cx) { childCx = c }}
				})
			}(),
		)
	})
	hcComp := newAsyncTestHeadless(t, el, nil)
	neverPlat := &stubRichPlatform{holdRead: true}
	hcComp.app.attachPlatform(neverPlat)

	// Verify Cx write/clear/formats/owns + ReadClipboard.
	if err := childCx.WriteClipboard(TextPackage("cx-txt")); err != nil {
		t.Fatal(err)
	}
	if childCx.ClipboardFormats() != DataFormatText || !childCx.OwnsClipboard() {
		t.Fatalf("Cx formats=%v owns=%t", childCx.ClipboardFormats(), childCx.OwnsClipboard())
	}
	if err := childCx.ClearClipboard(); err != nil {
		t.Fatal(err)
	}
	// Start pending Cx.ReadClipboard on BOTH childCx AND siblingCx (both held while child unmounts!)
	// so cancelByOwner iterates over siblingCx's op and skips it without harming siblingCx!
	var nilCtx context.Context
	childCx.ReadClipboard(nilCtx, DataFormatText, func(_ *Cx, _ DataPackage, _ error) {
		unmountedCalled++
	})
	childHeld := neverPlat.heldDone
	siblingCx.ReadClipboard(context.Background(), DataFormatText, func(_ *Cx, pkg DataPackage, err error) {
		if err == nil && pkg.Text == "sib-ok" {
			siblingDone++
		}
	})
	siblingHeld := neverPlat.heldDone
	// Unmount child component: cancelByOwner must cancel childCx's clipRead WITHOUT harming siblingCx!
	show.Set(false)
	hcComp.SettleSync()
	if unmountedCalled != 0 || hcComp.win.async.pending.Load() != 1 {
		t.Fatalf("after child unmount: unmounted=%d pending=%d, want 0/1", unmountedCalled, hcComp.win.async.pending.Load())
	}
	// Now resolve siblingCx's read and confirm Settle converges cleanly!
	siblingHeld(platform.ClipboardData{Text: "sib-ok", HasText: true}, nil)
	hcComp.Settle()
	if unmountedCalled != 0 || siblingDone != 1 || hcComp.win.async.pending.Load() != 0 {
		t.Fatalf("unmount cancel mismatch: unmounted=%d sibling=%d pending=%d", unmountedCalled, siblingDone, hcComp.win.async.pending.Load())
	}
	// Late callback after unmount does nothing.
	childHeld(platform.ClipboardData{Text: "too-late"}, nil)

	// Cx.ReadClipboard error callback delivery + dead owner early-return + cx.app==nil win fallback.
	var cxErrGot error
	neverPlat.holdRead = false
	neverPlat.readErr = ErrUnavailable
	winOnlyCx := &Cx{win: hcComp.win} // cx.app == nil falls back to cx.win.app
	winOnlyCx.ReadClipboard(context.Background(), DataFormatText, func(_ *Cx, _ DataPackage, err error) {
		cxErrGot = err
	})
	hcComp.Settle()
	if !errors.Is(cxErrGot, ErrUnavailable) {
		t.Fatalf("Cx.ReadClipboard error callback = %v, want ErrUnavailable", cxErrGot)
	}
	// Dead component slot on childCx rejected by resolveAsyncOwner.
	childCx.ReadClipboard(context.Background(), DataFormatText, func(*Cx, DataPackage, error) {
		t.Error("dead slot Cx.ReadClipboard must not run")
	})

	// attachPlatform rebind from AsyncClipboard -> nil detaches AsyncClipboard handler cleanly.
	asyncP := &stubAsyncRichPlatform{}
	hcComp.app.attachPlatform(asyncP)
	if asyncP.writeHandler == nil {
		t.Fatal("attachPlatform did not bind AsyncClipboard handler")
	}
	hcComp.app.attachPlatform(nil)
	if asyncP.writeHandler != nil {
		t.Fatal("attachPlatform(nil) did not detach old AsyncClipboard handler")
	}

	// 4. Offline Cx guards and forbidden Build phase panics.
	offlineCx := &Cx{app: hcComp.app, win: hcComp.win, offline: &offlineNodeCtx{}}
	if !errors.Is(offlineCx.WriteClipboard(TextPackage("x")), ErrUnavailable) ||
		!errors.Is(offlineCx.ClearClipboard(), ErrUnavailable) ||
		offlineCx.ClipboardFormats() != 0 ||
		offlineCx.OwnsClipboard() {
		t.Fatal("offline Cx clipboard guards failed")
	}
	offlineCx.ReadClipboard(context.Background(), DataFormatText, func(*Cx, DataPackage, error) {
		t.Error("offline Cx.ReadClipboard must not run")
	})

	// Nil Cx guards.
	var nilCx *Cx
	if !errors.Is(nilCx.WriteClipboard(TextPackage("x")), ErrUnavailable) ||
		!errors.Is(nilCx.ClearClipboard(), ErrUnavailable) ||
		nilCx.ClipboardFormats() != 0 ||
		nilCx.OwnsClipboard() {
		t.Fatal("nil Cx clipboard guards failed")
	}
	nilCx.ReadClipboard(context.Background(), DataFormatText, func(*Cx, DataPackage, error) {})

	// Build phase panics on WriteClipboard, ClearClipboard, ReadClipboard, ClipboardFormats, OwnsClipboard, OnClipboardChange.
	for _, tc := range []struct {
		name string
		fn   func(*Cx)
	}{
		{"App.WriteClipboard", func(c *Cx) { _ = c.app.WriteClipboard(TextPackage("x")) }},
		{"App.ClearClipboard", func(c *Cx) { _ = c.app.ClearClipboard() }},
		{"App.ReadClipboard", func(c *Cx) { c.app.ReadClipboard(context.Background(), DataFormatText, func(DataPackage, error) {}) }},
		{"App.ClipboardFormats", func(c *Cx) { _ = c.app.ClipboardFormats() }},
		{"App.OwnsClipboard", func(c *Cx) { _ = c.app.OwnsClipboard() }},
		{"App.OnClipboardChange", func(c *Cx) { _ = c.app.OnClipboardChange(func(DataFormat) {}) }},
		{"Cx.WriteClipboard", func(c *Cx) { _ = c.WriteClipboard(TextPackage("x")) }},
		{"Cx.ClearClipboard", func(c *Cx) { _ = c.ClearClipboard() }},
		{"Cx.ReadClipboard", func(c *Cx) { c.ReadClipboard(context.Background(), DataFormatText, func(*Cx, DataPackage, error) {}) }},
		{"Cx.ClipboardFormats", func(c *Cx) { _ = c.ClipboardFormats() }},
		{"Cx.OwnsClipboard", func(c *Cx) { _ = c.OwnsClipboard() }},
	} {
		t.Run("build_phase_panic_"+tc.name, func(t *testing.T) {
			pv := callRecover(func() {
				_ = newHeadlessCore(corebridge.HeadlessConfig{
					Root: Func(func(cx *Cx) Element {
						tc.fn(cx)
						return Div()
					}),
				})
			})
			if pv == nil {
				t.Fatalf("%s did not panic during Build", tc.name)
			}
		})
	}

	// Verify readClipboardForWindow honors nil/closed guards and Window close cancels pending clipReads.
	hcWinClose := newHeadlessCore(corebridge.HeadlessConfig{Root: Div()})
	neverPlat2 := &stubRichPlatform{holdRead: true}
	hcWinClose.app.attachPlatform(neverPlat2)
	hcWinClose.app.readClipboardForWindow(hcWinClose.win, 1, nil, nil, DataFormatText, func(DataPackage, error) {
		t.Error("closed window readClipboardForWindow must not run")
	})
	hcWinClose.Close()
	if hcWinClose.win.async.pending.Load() != 0 {
		t.Fatalf("window close leaked clipRead pending: %d", hcWinClose.win.async.pending.Load())
	}
	hcWinClose.app.readClipboardForWindow(hcWinClose.win, 1, nil, nil, DataFormatText, func(DataPackage, error) {})

	// Exercise closed-App guards, late notifications, mid-notification close, and readOp race edges.
	closedApp := NewApp()
	closedUnsub := closedApp.OnClipboardChange(func(DataFormat) {
		closedApp.closeApp()
	})
	closedApp.OnClipboardChange(func(DataFormat) {
		t.Error("second subscriber must not run after first closes app")
	})
	// Trigger notifyClipboardChange -> first subscriber closes app -> loop aborts before second subscriber.
	_ = closedApp.WriteClipboard(TextPackage("trigger-close"))
	// Unsubscribe after app closed is a safe no-op.
	closedUnsub()
	// Closed app API calls all return unavailable/zero/no-op safely.
	if !errors.Is(closedApp.WriteClipboard(TextPackage("x")), ErrUnavailable) ||
		!errors.Is(closedApp.ClearClipboard(), ErrUnavailable) ||
		closedApp.ClipboardFormats() != 0 ||
		closedApp.OwnsClipboard() {
		t.Fatal("closed App clipboard guards failed")
	}
	closedApp.ReadClipboard(context.Background(), DataFormatText, func(DataPackage, error) {})
	closedApp.OnClipboardChange(func(DataFormat) {})()
	closedApp.onPlatformClipboardChanged()
	closedApp.onAsyncClipboardWriteResult(platform.ClipboardWriteResult{})
	closedApp.notifyClipboardChange()
	closedApp.reportBackgroundClipboardError(ErrCanceled, false)

	// P1-3: unsubscribe() enforces checkWriteAllowed BEFORE consuming unsubOnce.
	unsubHC := newAsyncTestHeadless(t, Div(), nil)
	unsub := unsubHC.app.OnClipboardChange(func(DataFormat) {})
	unsubHC.app.withPhase(phaseBuild, func() {
		if pv := callRecover(unsub); pv == nil {
			t.Fatal("unsubscribe during phaseBuild must panic with lifecyclePhaseError")
		}
	})
	// Because checkWriteAllowed ran before unsubOnce.Do, a subsequent valid call still unsubscribes.
	unsub()
	if len(unsubHC.app.clipboard.changeSubs) != 0 {
		t.Fatalf("valid unsubscribe after rejected call left %d subs", len(unsubHC.app.clipboard.changeSubs))
	}

	// P2-1: WatchClipboard reentrantly closing App must detach platform watcher callback cleanly.
	reentApp := NewApp()
	reentPlat := &reentrantCloseWatchPlatform{app: reentApp}
	reentApp.attachPlatform(reentPlat)
	_ = reentApp.OnClipboardChange(func(DataFormat) {})
	if reentPlat.lastWatch != nil || reentPlat.detachCount == 0 {
		t.Fatalf("reentrant WatchClipboard close left callback attached: lastWatch=%t detaches=%d", reentPlat.lastWatch != nil, reentPlat.detachCount)
	}

	// P2-2: finishUI unconditionally overrides a queued platform error with ErrCanceled when ctx is canceled.
	cancelHC := newAsyncTestHeadless(t, Div(), nil)
	cancelPlat := &stubRichPlatform{holdRead: true}
	cancelHC.app.attachPlatform(cancelPlat)
	rCtx, rCancel := context.WithCancel(context.Background())
	var cancelOverrideErr error
	cancelHC.app.ReadClipboard(rCtx, DataFormatText, func(_ DataPackage, err error) {
		cancelOverrideErr = err
	})
	cancelPlat.heldDone(platform.ClipboardData{}, ErrUnavailable)
	rCancel()
	cancelHC.Settle()
	if !errors.Is(cancelOverrideErr, ErrCanceled) {
		t.Fatalf("canceled ctx after queued platform error = %v, want ErrCanceled", cancelOverrideErr)
	}

	// Direct readOp race edges: setStopWatch when already settled, decodeImageAndDeliver settled/consumed,
	// finishUI duplicate settlement, ctx canceled before drain, dead slot / closed app / invalid buildAsyncCallbackCx.
	edgeHC := newAsyncTestHeadless(t, Div(), nil)
	var stopCalled bool
	settledOp := &clipboardReadOp{app: edgeHC.app}
	settledOp.settled.Store(true)
	settledOp.setStopWatch(func() bool { stopCalled = true; return true })
	if !stopCalled {
		t.Fatal("setStopWatch on already-settled op did not invoke stop")
	}
	// decodeImageAndDeliver when settled before decode, deliverDecodedImage settled after decode, and pre-consumed tok.
	var tinyPNG bytes.Buffer
	_ = png.Encode(&tinyPNG, makeSmallRGBA())
	hDec1 := &testFileHandle{name: "dec1"}
	settledOp.decodeImageAndDeliver(newInboundOwnership(FilesPackage(hDec1)), tinyPNG.Bytes(), "image/png")
	if hDec1.closedCnt.Load() != 1 {
		t.Fatalf("settled decodeImageAndDeliver did not close handle: %d", hDec1.closedCnt.Load())
	}
	settledOp.deliverDecodedImage(newInboundOwnership(DataPackage{}), makeSmallRGBA())
	// Pre-consumed token before decode completes: handOff returns ok=false.
	liveOp := &clipboardReadOp{app: edgeHC.app}
	consumedTok := newInboundOwnership(DataPackage{})
	consumedTok.commitUserOwned()
	liveOp.decodeImageAndDeliver(consumedTok, tinyPNG.Bytes(), "image/png")
	// Settle mid-decode via cancel-before-deliver helper: build op whose settled turns true after decode.
	// Also test finishUI duplicate settlement, ctx canceled before finishUI, dead slot, and dead buildAsyncCallbackCx.
	dupTok := newInboundOwnership(FilesPackage(&testFileHandle{name: "dup"}))
	dupTok.markQueued()
	settledOp.finishUI(dupTok, nil) // hits !op.settled.CompareAndSwap

	ctxCancel, cancelFn := context.WithCancel(context.Background())
	cancelFn()
	var ctxDoneErr error
	ctxOp := &clipboardReadOp{
		app:     edgeHC.app,
		ctx:     ctxCancel,
		appDone: func(_ DataPackage, err error) { ctxDoneErr = err },
	}
	ctxTok := newInboundOwnership(DataPackage{})
	ctxTok.markQueued()
	ctxOp.finishUI(ctxTok, nil) // hits err == nil && op.ctx.Err() != nil
	if !errors.Is(ctxDoneErr, ErrCanceled) {
		t.Fatalf("finishUI late ctx cancel = %v, want ErrCanceled", ctxDoneErr)
	}

	deadSlot := &componentSlot{}
	deadSlot.dead.Store(true)
	deadSlotOp := &clipboardReadOp{app: edgeHC.app, win: edgeHC.win, slot: deadSlot}
	deadTok := newInboundOwnership(DataPackage{})
	deadTok.markQueued()
	deadSlotOp.finishUI(deadTok, nil) // hits dead slot guard

	unmountedSlot := &componentSlot{ownerNodeID: 999999}
	badCxOp := &clipboardReadOp{
		app:         edgeHC.app,
		win:         edgeHC.win,
		ownerNodeID: 999999,
		slot:        unmountedSlot,
		cxDone:      func(*Cx, DataPackage, error) { t.Error("invalid cbCx must not invoke cxDone") },
	}
	badCxTok := newInboundOwnership(DataPackage{})
	badCxTok.markQueued()
	badCxOp.finishUI(badCxTok, nil) // hits !buildAsyncCallbackCx guard
}

func TestHeadlessCoreBridgeClipboard(t *testing.T) {
	hc := newHeadlessCore(corebridge.HeadlessConfig{Width: 200, Height: 120})
	// Before mem is created: ClipboardData and SettleAsyncClipboardWrite return zero/false.
	if got := hc.ClipboardData(); got.HasText || got.Text != "" {
		t.Fatalf("initial ClipboardData = %+v", got)
	}
	if hc.SettleAsyncClipboardWrite(nil) {
		t.Fatal("initial SettleAsyncClipboardWrite must return false")
	}

	// Empty DTO fails validation.
	if err := hc.SetClipboardData(corebridge.ClipboardDataDTO{}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("empty DTO err = %v, want ErrInvalidInput", err)
	}
	// Oversized virtual file fails with ErrDataTooLarge.
	if err := hc.SetClipboardData(corebridge.ClipboardDataDTO{
		Files: []corebridge.ClipboardFileDTO{{Name: "big.bin", Data: make([]byte, maxClipboardVirtualFileBytes+1)}},
	}); !errors.Is(err, ErrDataTooLarge) {
		t.Fatalf("oversize DTO err = %v, want ErrDataTooLarge", err)
	}

	// Rich DTO with both local path and virtual file round-trips without touching app.clipboard.last.
	if err := hc.SetClipboardData(corebridge.ClipboardDataDTO{
		Text:    "hello",
		HasText: true,
		HTML:    "<i>hi</i>",
		URLs:    []string{"https://ambi.dev"},
		Files: []corebridge.ClipboardFileDTO{
			{Path: "/tmp/local.txt"},
			{Name: "virt.txt", MIMEType: "text/plain", Data: []byte("abc")},
		},
		Custom:    map[string][]byte{"application/x-test": []byte("v")},
		Sensitive: true,
	}); err != nil {
		t.Fatalf("SetClipboardData rich: %v", err)
	}
	if hc.app.clipboard.hasLast {
		t.Fatal("headless SetClipboardData must never write app.clipboard.last")
	}
	got := hc.ClipboardData()
	if got.Text != "hello" || !got.HasText || len(got.Files) != 2 || got.Files[0].Path != "/tmp/local.txt" || string(got.Files[1].Data) != "abc" {
		t.Fatalf("ClipboardData round-trip = %+v", got)
	}

	// Write error injection, async mode toggle, settle, and external clear.
	hc.SetClipboardWriteError(ErrUnavailable)
	if err := hc.app.WriteClipboard(TextPackage("x")); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("injected writeErr = %v, want ErrUnavailable", err)
	}
	hc.SetClipboardWriteError(nil)
	hc.EnableAsyncClipboardMode(true)
	if err := hc.app.WriteClipboard(TextPackage("async-v")); err != nil {
		t.Fatalf("async write: %v", err)
	}
	if !hc.SettleAsyncClipboardWrite(nil) || hc.ClipboardData().Text != "async-v" {
		t.Fatalf("after settle: %+v", hc.ClipboardData())
	}
	hc.ClearClipboardExternal()
	if got := hc.ClipboardData(); got.HasText || got.Text != "" {
		t.Fatalf("after ClearClipboardExternal: %+v", got)
	}

	// P2-3: nil receiver safe no-op and forbidden-phase panics across all 6 bridge clipboard methods.
	var nilHC *headlessCore
	if err := nilHC.SetClipboardData(corebridge.ClipboardDataDTO{Text: "x", HasText: true}); !errors.Is(err, errHeadlessClosed) {
		t.Fatalf("nil SetClipboardData = %v, want errHeadlessClosed", err)
	}
	if got := nilHC.ClipboardData(); got.HasText || got.Text != "" {
		t.Fatalf("nil ClipboardData = %+v", got)
	}
	nilHC.ClearClipboardExternal()
	nilHC.SetClipboardWriteError(ErrUnavailable)
	nilHC.EnableAsyncClipboardMode(true)
	if nilHC.SettleAsyncClipboardWrite(nil) {
		t.Fatal("nil SettleAsyncClipboardWrite must return false")
	}

	hc.app.withPhase(phaseBuild, func() {
		for _, tc := range []struct {
			name string
			fn   func()
		}{
			{"SetClipboardData", func() { _ = hc.SetClipboardData(corebridge.ClipboardDataDTO{Text: "x", HasText: true}) }},
			{"ClipboardData", func() { _ = hc.ClipboardData() }},
			{"ClearClipboardExternal", func() { hc.ClearClipboardExternal() }},
			{"SetClipboardWriteError", func() { hc.SetClipboardWriteError(ErrUnavailable) }},
			{"EnableAsyncClipboardMode", func() { hc.EnableAsyncClipboardMode(true) }},
			{"SettleAsyncClipboardWrite", func() { _ = hc.SettleAsyncClipboardWrite(nil) }},
		} {
			if pv := callRecover(tc.fn); pv == nil {
				t.Fatalf("bridge %s during phaseBuild must panic", tc.name)
			}
		}
	})

	// Closed headlessCore guards all 6 bridge methods safely.
	hc.Close()
	if err := hc.SetClipboardData(corebridge.ClipboardDataDTO{Text: "x", HasText: true}); !errors.Is(err, errHeadlessClosed) {
		t.Fatalf("closed SetClipboardData = %v, want errHeadlessClosed", err)
	}
	if got := hc.ClipboardData(); got.HasText || got.Text != "" {
		t.Fatalf("closed ClipboardData = %+v", got)
	}
	hc.ClearClipboardExternal()
	hc.SetClipboardWriteError(ErrUnavailable)
	hc.EnableAsyncClipboardMode(false)
	if hc.SettleAsyncClipboardWrite(nil) {
		t.Fatal("closed SettleAsyncClipboardWrite must return false")
	}
}

type reentrantRebindWatchPlatform struct {
	stubPlainPlatform
	app         *App
	nextPlat    platform.Platform
	onDetach    func()
	lastWatch   func()
	detachCount int
}

func (p *reentrantRebindWatchPlatform) WatchClipboard(onChange func()) {
	p.lastWatch = onChange
	if onChange == nil {
		p.detachCount++
		if p.onDetach != nil {
			fn := p.onDetach
			p.onDetach = nil
			fn()
		}
		return
	}
	if p.nextPlat != nil {
		next := p.nextPlat
		p.nextPlat = nil
		p.app.attachPlatform(next)
	}
}

func TestClipboardR2ImageCloneRacePanicAndSplitBrainPrevention(t *testing.T) {
	// 1. P1-1 (-race): Mutating caller RGBA pixels immediately after WriteClipboard
	//    on BOTH sync and async native mocks has 0 data race and preserves original
	//    pixels in encoded PNG and read-back snapshots.
	for _, asyncBackend := range []bool{false, true} {
		name := "sync"
		if asyncBackend {
			name = "async"
		}
		t.Run(name+"_image_mutation_race_free", func(t *testing.T) {
			hc := newAsyncTestHeadless(t, Div(), nil)
			app := hc.app
			var rich *stubRichPlatform
			if asyncBackend {
				ap := &stubAsyncRichPlatform{}
				rich = &ap.stubRichPlatform
				app.attachPlatform(ap)
			} else {
				rich = &stubRichPlatform{}
				app.attachPlatform(rich)
			}

			src := makeSmallRGBA() // (0,0) = red (255,0,0,255)
			if err := app.WriteClipboard(ImagePackage(src)); err != nil {
				t.Fatalf("WriteClipboard image: %v", err)
			}
			// Mutate source pixels immediately while background PNG encoding is running!
			for i := range src.Pix {
				src.Pix[i] = 0x11
			}
			ci, ok := rich.lastWriteData.Image.(*clipboardImage)
			if !ok || ci == nil {
				t.Fatalf("expected *clipboardImage pending handle, got %T", rich.lastWriteData.Image)
			}
			pngBytes := ci.PNG()
			if len(pngBytes) == 0 {
				t.Fatal("expected non-empty PNG bytes")
			}
			decImg, err := decodeClipboardImage(pngBytes, "image/png")
			if err != nil {
				t.Fatalf("decode PNG: %v", err)
			}
			r, g, b, a := decImg.At(0, 0).RGBA()
			if r>>8 != 255 || g>>8 != 0 || b>>8 != 0 || a>>8 != 255 {
				t.Fatalf("encoded PNG tainted by caller mutation: rgba=(%d,%d,%d,%d)", r>>8, g>>8, b>>8, a>>8)
			}
			if !asyncBackend {
				var readBack DataPackage
				app.ReadClipboard(context.Background(), DataFormatImage, func(pkg DataPackage, readErr error) {
					if readErr != nil {
						t.Errorf("ReadClipboard err: %v", readErr)
					}
					readBack = pkg
				})
				hc.Settle()
				rr, gg, bb, aa := readBack.Image.At(0, 0).RGBA()
				if rr>>8 != 255 || gg>>8 != 0 || bb>>8 != 0 || aa>>8 != 255 {
					t.Fatalf("sync read-back tainted by caller mutation: rgba=(%d,%d,%d,%d)", rr>>8, gg>>8, bb>>8, aa>>8)
				}
			}
		})
	}

	// 2. P1-1: panicAtImage fails cleanly with ErrInvalidInput at ingress across
	//    headless WriteClipboard, bridge SetClipboardData, and native rich WriteClipboard,
	//    leaving prior clipboard intact, 0 activeImages, and 0 OS writes.
	hcPanic := newAsyncTestHeadless(t, Div(), nil)
	if err := hcPanic.app.WriteClipboard(TextPackage("keep-headless")); err != nil {
		t.Fatal(err)
	}
	if err := hcPanic.app.WriteClipboard(ImagePackage(panicAtImage{rect: image.Rect(0, 0, 2, 2)})); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("headless panicAtImage WriteClipboard = %v, want ErrInvalidInput", err)
	}
	if err := hcPanic.SetClipboardData(corebridge.ClipboardDataDTO{Image: panicAtImage{rect: image.Rect(0, 0, 2, 2)}}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("bridge panicAtImage SetClipboardData = %v, want ErrInvalidInput", err)
	}
	if got := hcPanic.ClipboardData().Text; got != "keep-headless" {
		t.Fatalf("headless clipboard corrupted after panicAtImage: %q", got)
	}

	nativePlat := &stubRichPlatform{}
	hcPanic.app.attachPlatform(nativePlat)
	if err := hcPanic.app.WriteClipboard(TextPackage("keep-native")); err != nil {
		t.Fatal(err)
	}
	if err := hcPanic.app.WriteClipboard(ImagePackage(panicAtImage{rect: image.Rect(0, 0, 2, 2)})); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("native panicAtImage WriteClipboard = %v, want ErrInvalidInput", err)
	}
	if nativePlat.writeDataCall != 0 || len(hcPanic.app.clipboard.activeImages) != 0 || hcPanic.app.clipboard.last.text != "keep-native" {
		t.Fatalf("native panicAtImage left dirty state: writes=%d active=%d last=%q",
			nativePlat.writeDataCall, len(hcPanic.app.clipboard.activeImages), hcPanic.app.clipboard.last.text)
	}

	// 3. P1-2: Pending/failed image encoding never serves stale last.image or split-brain.
	hcSB := newAsyncTestHeadless(t, Div(), nil)
	sbPlat := &stubRichPlatform{}
	hcSB.app.attachPlatform(sbPlat)
	// First write an image on sync backend.
	if err := hcSB.app.WriteClipboard(DataPackage{Text: "cap", hasText: true, Image: makeSmallRGBA()}); err != nil {
		t.Fatal(err)
	}
	// Replace lastPendingImg with a controlled in-flight image to test:
	// (a) encoding still pending -> ReadClipboard(Image) falls back to platform ReadClipboardData.
	inFlight := &clipboardImage{done: make(chan struct{})}
	hcSB.app.clipboard.lastPendingImg = inFlight
	sbPlat.readData = platform.ClipboardData{Text: "cap", HasText: true} // platform reports no image
	readsBefore := sbPlat.readCallsRich
	var pendingReadPkg DataPackage
	hcSB.app.ReadClipboard(context.Background(), DataFormatImage, func(pkg DataPackage, err error) {
		if err != nil {
			t.Errorf("pending image fallback read err: %v", err)
		}
		pendingReadPkg = pkg
	})
	hcSB.Settle()
	if sbPlat.readCallsRich != readsBefore+1 || pendingReadPkg.Image != nil {
		t.Fatalf("pending image read did not fall back to platform: reads=%d->%d img=%v", readsBefore, sbPlat.readCallsRich, pendingReadPkg.Image)
	}

	// (b) Completed-and-successful pending image still allows fast path before UI cleanup drains.
	doneOK := &clipboardImage{done: make(chan struct{})}
	doneOK.state.Store(uint32(clipImageDone))
	close(doneOK.done)
	hcSB.app.clipboard.lastPendingImg = doneOK
	readsBefore = sbPlat.readCallsRich
	var okFastPkg DataPackage
	hcSB.app.ReadClipboard(context.Background(), DataFormatImage, func(pkg DataPackage, err error) {
		if err != nil {
			t.Errorf("completed fast-path read err: %v", err)
		}
		okFastPkg = pkg
	})
	hcSB.Settle()
	if sbPlat.readCallsRich != readsBefore || okFastPkg.Image == nil {
		t.Fatalf("completed image read missed fast path: reads=%d->%d img=%v", readsBefore, sbPlat.readCallsRich, okFastPkg.Image)
	}

	// (c) Failed/canceled encoding clears last.image and lastPendingImg via onTerminal UI cleanup
	//     so subsequent ReadClipboard(DataFormatImage) never returns stale image (no split-brain).
	blkFail := &blockingAtImage{entered: make(chan struct{}), release: make(chan struct{})}
	ciFail := encodeClipboardImage(hcSB.app, blkFail)
	<-blkFail.entered
	hcSB.app.clipboard.last.image = makeSmallRGBA()
	hcSB.app.clipboard.lastPendingImg = ciFail
	sbPlat.formats = platform.ClipboardText // platform reports no image
	ciFail.Cancel()
	<-ciFail.Done()
	close(blkFail.release)
	hcSB.Settle()
	if hcSB.app.clipboard.last.image != nil || hcSB.app.clipboard.lastPendingImg != nil {
		t.Fatalf("failed/canceled image did not clear last.image/lastPendingImg: img=%v pending=%v",
			hcSB.app.clipboard.last.image, hcSB.app.clipboard.lastPendingImg)
	}
	var afterFailPkg DataPackage
	hcSB.app.ReadClipboard(context.Background(), DataFormatImage, func(pkg DataPackage, err error) {
		if err != nil {
			t.Errorf("post-fail read err: %v", err)
		}
		afterFailPkg = pkg
	})
	hcSB.Settle()
	if afterFailPkg.Image != nil {
		t.Fatal("ReadClipboard(DataFormatImage) returned stale image after encode failure/cancel")
	}

	// 4. P2-1: ensureClipboardWatcherAttached handles reentrant rebind and reentrant close cleanly
	//    without overwriting the new platform's watcherAttached flag.
	rebindApp := NewApp()
	defer rebindApp.closeApp()
	p2 := &stubRichPlatform{}
	p1 := &reentrantRebindWatchPlatform{app: rebindApp, nextPlat: p2}
	rebindApp.attachPlatform(p1)
	unsubRebind := rebindApp.OnClipboardChange(func(DataFormat) {})
	if p1.lastWatch != nil || p1.detachCount == 0 {
		t.Fatalf("old platform p1 leaked watcher after reentrant rebind: lastWatch=%t detaches=%d", p1.lastWatch != nil, p1.detachCount)
	}
	if p2.watcher == nil || !rebindApp.clipboard.watcherAttached {
		t.Fatalf("new platform p2 lost watcher after reentrant rebind: watcher=%t attached=%t", p2.watcher != nil, rebindApp.clipboard.watcherAttached)
	}
	// Also test attachPlatform reentrant close from WatchClipboard when changeSubs already populated.
	closeOnAttachApp := NewApp()
	_ = closeOnAttachApp.OnClipboardChange(func(DataFormat) {})
	closePlat := &reentrantCloseWatchPlatform{app: closeOnAttachApp}
	closeOnAttachApp.attachPlatform(closePlat)
	if closePlat.lastWatch != nil || closePlat.detachCount == 0 {
		t.Fatalf("attachPlatform reentrant close leaked watcher: lastWatch=%t detaches=%d", closePlat.lastWatch != nil, closePlat.detachCount)
	}
	// Also test attachPlatform old.WatchClipboard(nil) reentrantly rebinding to p3 -> a.plat != p early return.
	p3 := &stubRichPlatform{}
	pOld := &reentrantRebindWatchPlatform{
		app: rebindApp,
		onDetach: func() {
			rebindApp.attachPlatform(p3)
		},
	}
	rebindApp.attachPlatform(pOld)
	pSkipped := &stubRichPlatform{}
	rebindApp.attachPlatform(pSkipped) // pOld.WatchClipboard(nil) rebinds to p3, so pSkipped must not overwrite p3!
	if rebindApp.plat != p3 || p3.watcher == nil || pSkipped.watcher != nil {
		t.Fatalf("reentrant detach rebind mismatch: platIsP3=%t p3Watch=%t skippedWatch=%t",
			rebindApp.plat == p3, p3.watcher != nil, pSkipped.watcher != nil)
	}
	unsubRebind()

	// Platform without ClipboardWatcher leaves watcherAttached false cleanly.
	plainWatchApp := NewApp()
	defer plainWatchApp.closeApp()
	plainWatchApp.attachPlatform(&stubPlainPlatform{})
	unsubPlain := plainWatchApp.OnClipboardChange(func(DataFormat) {})
	if plainWatchApp.clipboard.watcherAttached {
		t.Fatal("non-watcher platform must leave watcherAttached=false")
	}
	unsubPlain()
}

func TestClipboardR3TOCTOUBoundsImageAllEntries(t *testing.T) {
	newGrow := func() *toctouBoundsImage {
		return &toctouBoundsImage{
			first:  image.Rect(0, 0, 2, 2),
			later:  image.Rect(0, 0, 20000, 20000),
			pixelC: color.RGBA{R: 77, G: 88, B: 99, A: 255},
		}
	}
	newShrink := func() *toctouBoundsImage {
		return &toctouBoundsImage{
			first: image.Rect(0, 0, 9000, 1),
			later: image.Rect(0, 0, 2, 2),
		}
	}

	// 1. Headless WriteClipboard.
	hc := newAsyncTestHeadless(t, Div(), nil)
	if err := hc.app.WriteClipboard(ImagePackage(newGrow())); err != nil {
		t.Fatalf("headless TOCTOU grow write: %v", err)
	}
	got := hc.ClipboardData().Image
	if got == nil || got.Bounds() != image.Rect(0, 0, 2, 2) {
		t.Fatalf("headless TOCTOU grow bounds = %v, want 2x2", got)
	}
	if err := hc.app.WriteClipboard(ImagePackage(newShrink())); !errors.Is(err, ErrDataTooLarge) {
		t.Fatalf("headless TOCTOU shrink write = %v, want ErrDataTooLarge", err)
	}

	// 2. Bridge SetClipboardData.
	if err := hc.SetClipboardData(corebridge.ClipboardDataDTO{Image: newGrow()}); err != nil {
		t.Fatalf("bridge TOCTOU grow SetClipboardData: %v", err)
	}
	gotBridge := hc.ClipboardData().Image
	if gotBridge == nil || gotBridge.Bounds() != image.Rect(0, 0, 2, 2) {
		t.Fatalf("bridge TOCTOU grow bounds = %v, want 2x2", gotBridge)
	}
	if err := hc.SetClipboardData(corebridge.ClipboardDataDTO{Image: newShrink()}); !errors.Is(err, ErrDataTooLarge) {
		t.Fatalf("bridge TOCTOU shrink SetClipboardData = %v, want ErrDataTooLarge", err)
	}

	// 3. Native rich WriteClipboard.
	rich := &stubRichPlatform{}
	hc.app.attachPlatform(rich)
	if err := hc.app.WriteClipboard(ImagePackage(newGrow())); err != nil {
		t.Fatalf("native TOCTOU grow write: %v", err)
	}
	if rich.lastWriteData.Image == nil || rich.lastWriteData.Image.Image().Bounds() != image.Rect(0, 0, 2, 2) {
		t.Fatalf("native TOCTOU grow PendingImage bounds = %v, want 2x2", rich.lastWriteData.Image)
	}
	if err := hc.app.WriteClipboard(ImagePackage(newShrink())); !errors.Is(err, ErrDataTooLarge) {
		t.Fatalf("native TOCTOU shrink write = %v, want ErrDataTooLarge", err)
	}
}

type mutatingAtImage struct {
	rect   image.Rectangle
	fired  bool
	onAt   func()
	pixelC color.RGBA
}

func (m *mutatingAtImage) ColorModel() color.Model { return color.RGBAModel }
func (m *mutatingAtImage) Bounds() image.Rectangle { return m.rect }
func (m *mutatingAtImage) At(int, int) color.Color {
	if !m.fired {
		m.fired = true
		if m.onAt != nil {
			m.onAt()
		}
	}
	return m.pixelC
}

type alternatingPathFileHandle struct {
	firstPath string
	laterPath string
	pathCalls atomic.Int32
	openCalls atomic.Int32
}

func (f *alternatingPathFileHandle) Name() string     { return "alt.txt" }
func (f *alternatingPathFileHandle) MIMEType() string { return "text/plain" }
func (f *alternatingPathFileHandle) Size() int64      { return 0 }
func (f *alternatingPathFileHandle) Path() string {
	if f.pathCalls.Add(1) == 1 {
		return f.firstPath
	}
	return f.laterPath
}
func (f *alternatingPathFileHandle) OpenRead() (io.ReadCloser, error) {
	f.openCalls.Add(1)
	return nil, ErrUnsupported
}
func (f *alternatingPathFileHandle) OpenWrite() (io.WriteCloser, error) { return nil, ErrUnsupported }
func (f *alternatingPathFileHandle) Close() error                       { return nil }

func TestClipboardR4PrepareDataPackageSingleFreeze(t *testing.T) {
	// 1. Custom image.Image.At() mutating pkg.Custom to exceed MaxDataPackageBytes
	//    must be caught by prepareDataPackage and reject with ErrDataTooLarge across
	//    headless WriteClipboard, bridge SetClipboardData, and native rich WriteClipboard.
	oversize := make([]byte, platform.MaxDataPackageBytes+1)
	hc := newAsyncTestHeadless(t, Div(), nil)
	if err := hc.app.WriteClipboard(TextPackage("keep-r4")); err != nil {
		t.Fatal(err)
	}

	customHeadless := map[string][]byte{"application/x-seed": {1}}
	imgHeadless := &mutatingAtImage{
		rect:   image.Rect(0, 0, 2, 2),
		pixelC: color.RGBA{R: 10, G: 20, B: 30, A: 255},
		onAt: func() {
			customHeadless["application/x-oversize"] = oversize
		},
	}
	if err := hc.app.WriteClipboard(DataPackage{Image: imgHeadless, Custom: customHeadless}); !errors.Is(err, ErrDataTooLarge) {
		t.Fatalf("headless mutating At() WriteClipboard = %v, want ErrDataTooLarge", err)
	}
	if got := hc.ClipboardData().Text; got != "keep-r4" {
		t.Fatalf("headless clipboard corrupted after mutating At(): %q", got)
	}

	customBridge := map[string][]byte{"application/x-seed": {1}}
	imgBridge := &mutatingAtImage{
		rect:   image.Rect(0, 0, 2, 2),
		pixelC: color.RGBA{R: 10, G: 20, B: 30, A: 255},
		onAt: func() {
			customBridge["application/x-oversize"] = oversize
		},
	}
	if err := hc.SetClipboardData(corebridge.ClipboardDataDTO{Image: imgBridge, Custom: customBridge}); !errors.Is(err, ErrDataTooLarge) {
		t.Fatalf("bridge mutating At() SetClipboardData = %v, want ErrDataTooLarge", err)
	}
	if got := hc.ClipboardData().Text; got != "keep-r4" {
		t.Fatalf("headless clipboard corrupted after bridge mutating At(): %q", got)
	}

	// Valid At() mutation into pkg.Custom is captured consistently in the frozen snapshot.
	customSmall := map[string][]byte{}
	imgSmall := &mutatingAtImage{
		rect:   image.Rect(0, 0, 2, 2),
		pixelC: color.RGBA{R: 1, G: 2, B: 3, A: 255},
		onAt: func() {
			customSmall["application/x-from-at"] = []byte{9, 8, 7}
		},
	}
	if err := hc.app.WriteClipboard(DataPackage{Image: imgSmall, Custom: customSmall}); err != nil {
		t.Fatalf("headless valid At() mutation WriteClipboard = %v", err)
	}
	if got := hc.ClipboardData().Custom["application/x-from-at"]; !bytes.Equal(got, []byte{9, 8, 7}) {
		t.Fatalf("frozen snapshot missed valid At() custom mutation: %v", got)
	}

	// 2. Alternating FileHandle.Path() (short on 1st call, >16 MiB on 2nd call):
	//    Path() must be queried strictly once so validated value == written value.
	hugePath := strings.Repeat("p", platform.MaxDataPackageBytes+1)
	hHeadless := &alternatingPathFileHandle{firstPath: "/tmp/ok-r4.txt", laterPath: hugePath}
	if err := hc.app.WriteClipboard(FilesPackage(hHeadless)); err != nil {
		t.Fatalf("headless alternating Path() write = %v", err)
	}
	if hHeadless.pathCalls.Load() != 1 {
		t.Fatalf("headless alternating Path() called %d times, want 1", hHeadless.pathCalls.Load())
	}
	if files := hc.ClipboardData().Files; len(files) != 1 || files[0].Path != "/tmp/ok-r4.txt" {
		t.Fatalf("headless stored file path mismatch: %+v", files)
	}

	// First call oversized -> rejected immediately with 1 Path() call and 0 OpenRead() calls.
	hOver := &alternatingPathFileHandle{firstPath: hugePath, laterPath: "/tmp/short.txt"}
	if err := hc.app.WriteClipboard(FilesPackage(hOver)); !errors.Is(err, ErrDataTooLarge) {
		t.Fatalf("oversized first Path() write = %v, want ErrDataTooLarge", err)
	}
	if hOver.pathCalls.Load() != 1 || hOver.openCalls.Load() != 0 {
		t.Fatalf("oversized first Path() calls = (path=%d, open=%d), want (1, 0)", hOver.pathCalls.Load(), hOver.openCalls.Load())
	}

	// 3. Native rich backend: mutating At() rejects with 0 OS writes; alternating Path() calls Path() once;
	//    virtual empty-Path handle fails ErrUnsupported with 1 Path() call and 0 OpenRead() calls.
	rich := &stubRichPlatform{}
	hc.app.attachPlatform(rich)
	customNative := map[string][]byte{"application/x-seed": {1}}
	imgNative := &mutatingAtImage{
		rect:   image.Rect(0, 0, 2, 2),
		pixelC: color.RGBA{R: 10, G: 20, B: 30, A: 255},
		onAt: func() {
			customNative["application/x-oversize"] = oversize
		},
	}
	if err := hc.app.WriteClipboard(DataPackage{Image: imgNative, Custom: customNative}); !errors.Is(err, ErrDataTooLarge) {
		t.Fatalf("native mutating At() WriteClipboard = %v, want ErrDataTooLarge", err)
	}
	if rich.writeDataCall != 0 || len(hc.app.clipboard.activeImages) != 0 {
		t.Fatalf("native mutating At() leaked write=%d active=%d", rich.writeDataCall, len(hc.app.clipboard.activeImages))
	}

	hNative := &alternatingPathFileHandle{firstPath: "/tmp/native-r4.txt", laterPath: hugePath}
	if err := hc.app.WriteClipboard(FilesPackage(hNative)); err != nil {
		t.Fatalf("native alternating Path() write = %v", err)
	}
	if hNative.pathCalls.Load() != 1 {
		t.Fatalf("native alternating Path() called %d times, want 1", hNative.pathCalls.Load())
	}
	if len(rich.lastWriteData.Files) != 1 || rich.lastWriteData.Files[0] != "/tmp/native-r4.txt" {
		t.Fatalf("native written file paths mismatch: %+v", rich.lastWriteData.Files)
	}

	hVirtual := &alternatingPathFileHandle{firstPath: "", laterPath: "/tmp/late.txt"}
	if err := hc.app.WriteClipboard(FilesPackage(hVirtual)); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("native virtual empty-Path write = %v, want ErrUnsupported", err)
	}
	if hVirtual.pathCalls.Load() != 1 || hVirtual.openCalls.Load() != 0 {
		t.Fatalf("native virtual Path() calls = (path=%d, open=%d), want (1, 0)", hVirtual.pathCalls.Load(), hVirtual.openCalls.Load())
	}
}
