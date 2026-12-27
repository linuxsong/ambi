package dev_test

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/dev"
)

type devVirtualFile struct {
	name     string
	mimeType string
	data     []byte
	openErr  error
	readErr  error
	closeErr error
	closed   int
}

func (f *devVirtualFile) Name() string     { return f.name }
func (f *devVirtualFile) MIMEType() string { return f.mimeType }
func (f *devVirtualFile) Size() int64      { return int64(len(f.data)) }
func (f *devVirtualFile) Path() string     { return "" }
func (f *devVirtualFile) Close() error {
	f.closed++
	return nil
}
func (f *devVirtualFile) OpenWrite() (io.WriteCloser, error) { return nil, core.ErrUnsupported }
func (f *devVirtualFile) OpenRead() (io.ReadCloser, error) {
	if f.openErr != nil {
		return nil, f.openErr
	}
	return &devFaultReader{
		r:        bytes.NewReader(f.data),
		readErr:  f.readErr,
		closeErr: f.closeErr,
	}, nil
}

type devFaultReader struct {
	r        *bytes.Reader
	readErr  error
	closeErr error
}

func (r *devFaultReader) Read(p []byte) (int, error) {
	if r.readErr != nil {
		return 0, r.readErr
	}
	return r.r.Read(p)
}

func (r *devFaultReader) Close() error {
	return r.closeErr
}

type devValueFileHandle struct {
	name string
}

func (devValueFileHandle) Name() string                     { return "val.txt" }
func (devValueFileHandle) MIMEType() string                 { return "text/plain" }
func (devValueFileHandle) Size() int64                      { return 1 }
func (devValueFileHandle) Path() string                     { return "/tmp/val.txt" }
func (devValueFileHandle) OpenRead() (io.ReadCloser, error) { return nil, core.ErrUnsupported }
func (devValueFileHandle) OpenWrite() (io.WriteCloser, error) {
	return nil, core.ErrUnsupported
}
func (devValueFileHandle) Close() error { return nil }

func makeTestImage() image.Image {
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	img.SetRGBA(0, 0, color.RGBA{R: 255, G: 0, B: 0, A: 255})
	return img
}

func modKeyForCurrentOS() core.Modifiers {
	if runtime.GOOS == "darwin" {
		return core.ModifierCommand
	}
	return core.ModifierControl
}

func TestHeadlessClipboardNilAndClosedSafe(t *testing.T) {
	var nilH *dev.Headless
	if err := nilH.SetClipboardText("x"); err == nil {
		t.Fatal("nil SetClipboardText must return error")
	}
	if err := nilH.SetClipboardData(core.TextPackage("x")); err == nil {
		t.Fatal("nil SetClipboardData must return error")
	}
	if !nilH.ClipboardData().IsEmpty() {
		t.Fatal("nil ClipboardData must be empty")
	}
	nilH.ClearClipboard()
	nilH.SetClipboardWriteError(core.ErrUnavailable)
	nilH.SetAsyncClipboardMode(true)
	if nilH.SettleAsyncClipboardWrite(nil) {
		t.Fatal("nil SettleAsyncClipboardWrite must return false")
	}

	h := dev.NewHeadless(core.Div())
	h.Close()
	if err := h.SetClipboardText("x"); err == nil {
		t.Fatal("closed SetClipboardText must return error")
	}
	if err := h.SetClipboardData(core.TextPackage("x")); err == nil {
		t.Fatal("closed SetClipboardData must return error")
	}
	if !h.ClipboardData().IsEmpty() {
		t.Fatal("closed ClipboardData must be empty")
	}
	h.ClearClipboard()
	h.SetClipboardWriteError(core.ErrUnavailable)
	h.SetAsyncClipboardMode(true)
	if h.SettleAsyncClipboardWrite(nil) {
		t.Fatal("closed SettleAsyncClipboardWrite must return false")
	}
}

func TestHeadlessClipboardFormatsExternalChangeAndFiles(t *testing.T) {
	h := dev.NewHeadless(core.Div())
	defer h.Close()

	var changes []core.DataFormat
	unsub := h.App().OnClipboardChange(func(f core.DataFormat) {
		changes = append(changes, f)
	})
	defer unsub()

	// Empty text via SetClipboardText preserves HasText == true and clears ownership;
	// oversized text propagates core.ErrDataTooLarge (P2-4).
	if err := h.SetClipboardText(strings.Repeat("a", (16<<20)+1)); !errors.Is(err, core.ErrDataTooLarge) {
		t.Fatalf("oversized SetClipboardText = %v, want ErrDataTooLarge", err)
	}
	if err := h.SetClipboardText(""); err != nil {
		t.Fatalf("SetClipboardText(\"\"): %v", err)
	}
	if h.App().OwnsClipboard() {
		t.Fatal("external SetClipboardText must clear OwnsClipboard")
	}
	if got := h.App().ClipboardFormats(); got != core.DataFormatText {
		t.Fatalf("ClipboardFormats after empty text = %v, want DataFormatText", got)
	}
	emptySnap := h.ClipboardData()
	if emptySnap.IsEmpty() || emptySnap.Formats() != core.DataFormatText || emptySnap.Text != "" {
		t.Fatalf("empty text snapshot = %+v", emptySnap)
	}

	// All 6 formats including local and virtual file handles (plus nil/typed-nil/value handles).
	tmpPath := filepath.Join(t.TempDir(), "local.txt")
	if err := os.WriteFile(tmpPath, []byte("local-body"), 0o600); err != nil {
		t.Fatal(err)
	}
	localH := core.LocalFile(tmpPath)
	defer func() { _ = localH.Close() }()
	vf := &devVirtualFile{
		name:     "memo.txt",
		mimeType: "text/plain",
		data:     []byte("virtual-body"),
	}
	var typedNil *devVirtualFile

	srcImg := makeTestImage().(*image.RGBA)
	rich := core.DataPackage{
		Text:  "rich-text",
		HTML:  "<b>rich</b>",
		Image: srcImg,
		URLs:  []string{"https://example.com"},
		Files: []core.FileHandle{nil, typedNil, localH, vf, devValueFileHandle{name: "v"}},
		Custom: map[string][]byte{
			"application/x-ambi-test": []byte("payload"),
		},
		Sensitive: true,
	}
	if err := h.SetClipboardData(rich); err != nil {
		t.Fatalf("SetClipboardData rich: %v", err)
	}
	// Mutating the caller's source image after SetClipboardData must NOT taint internal snapshot (P2-5).
	srcImg.SetRGBA(0, 0, color.RGBA{R: 1, G: 2, B: 3, A: 255})
	if vf.closed != 0 {
		t.Fatalf("SetClipboardData must retain caller FileHandle, closed=%d", vf.closed)
	}
	wantFormats := core.DataFormatText | core.DataFormatHTML | core.DataFormatImage |
		core.DataFormatURLs | core.DataFormatFiles | core.DataFormatCustom
	if got := h.App().ClipboardFormats(); got != wantFormats {
		t.Fatalf("ClipboardFormats = %v, want %v", got, wantFormats)
	}

	snap := h.ClipboardData()
	defer func() { _ = snap.Close() }()
	if snap.Text != "rich-text" || snap.HTML != "<b>rich</b>" || snap.Image == nil ||
		len(snap.URLs) != 1 || snap.URLs[0] != "https://example.com" ||
		string(snap.Custom["application/x-ambi-test"]) != "payload" || !snap.Sensitive {
		t.Fatalf("unexpected rich snapshot: %+v", snap)
	}
	// Verify snapshot image retains original red pixel and mutating returned image does NOT taint subsequent reads (P2-5).
	gotRGBA, ok := snap.Image.(*image.RGBA)
	if !ok || gotRGBA.RGBAAt(0, 0) != (color.RGBA{R: 255, G: 0, B: 0, A: 255}) {
		t.Fatalf("snapshot image tainted by source mutation: %T %+v", snap.Image, snap.Image)
	}
	gotRGBA.SetRGBA(0, 0, color.RGBA{R: 10, G: 20, B: 30, A: 255})
	snapAgain := h.ClipboardData()
	defer func() { _ = snapAgain.Close() }()
	if againRGBA, ok := snapAgain.Image.(*image.RGBA); !ok || againRGBA.RGBAAt(0, 0) != (color.RGBA{R: 255, G: 0, B: 0, A: 255}) {
		t.Fatalf("returned image mutation tainted internal snapshot: %T %+v", snapAgain.Image, snapAgain.Image)
	}
	if len(snap.Files) != 3 {
		t.Fatalf("len(snap.Files) = %d, want 3", len(snap.Files))
	}
	if snap.Files[0].Path() != tmpPath {
		t.Fatalf("snap.Files[0].Path() = %q, want %q", snap.Files[0].Path(), tmpPath)
	}
	// Exercise every method and closed guard on the read-only virtual handle returned by ClipboardData.
	gotVF := snap.Files[1]
	if gotVF.Name() != "memo.txt" || gotVF.MIMEType() != "text/plain" || gotVF.Size() != 12 || gotVF.Path() != "" {
		t.Fatalf("unexpected virtual file meta: name=%q mime=%q size=%d path=%q",
			gotVF.Name(), gotVF.MIMEType(), gotVF.Size(), gotVF.Path())
	}
	if _, err := gotVF.OpenWrite(); !errors.Is(err, core.ErrUnsupported) {
		t.Fatalf("virtual file OpenWrite = %v, want ErrUnsupported", err)
	}
	rc, err := gotVF.OpenRead()
	if err != nil {
		t.Fatalf("virtual file OpenRead: %v", err)
	}
	body, err := io.ReadAll(rc)
	_ = rc.Close()
	if err != nil || string(body) != "virtual-body" {
		t.Fatalf("virtual file body = %q err=%v", string(body), err)
	}
	if err := gotVF.Close(); err != nil {
		t.Fatalf("virtual file Close: %v", err)
	}
	if _, err := gotVF.OpenRead(); !errors.Is(err, fs.ErrClosed) {
		t.Fatalf("closed virtual OpenRead = %v, want fs.ErrClosed", err)
	}
	if _, err := gotVF.OpenWrite(); !errors.Is(err, fs.ErrClosed) {
		t.Fatalf("closed virtual OpenWrite = %v, want fs.ErrClosed", err)
	}

	// Virtual file read/open/close/oversize errors propagate without replacing confirmed state.
	openBoom := errors.New("open-boom")
	if err := h.SetClipboardData(core.FilesPackage(&devVirtualFile{openErr: openBoom})); !errors.Is(err, openBoom) {
		t.Fatalf("openErr = %v, want %v", err, openBoom)
	}
	readBoom := errors.New("read-boom")
	if err := h.SetClipboardData(core.FilesPackage(&devVirtualFile{readErr: readBoom})); !errors.Is(err, readBoom) {
		t.Fatalf("readErr = %v, want %v", err, readBoom)
	}
	closeBoom := errors.New("close-boom")
	if err := h.SetClipboardData(core.FilesPackage(&devVirtualFile{data: []byte("ok"), closeErr: closeBoom})); !errors.Is(err, closeBoom) {
		t.Fatalf("closeErr = %v, want %v", err, closeBoom)
	}
	oversize := make([]byte, (16<<20)+1)
	if err := h.SetClipboardData(core.FilesPackage(&devVirtualFile{data: oversize})); !errors.Is(err, core.ErrDataTooLarge) {
		t.Fatalf("oversize err = %v, want ErrDataTooLarge", err)
	}

	// ClearClipboard clears contents and notifies subscribers.
	h.ClearClipboard()
	if !h.ClipboardData().IsEmpty() || h.App().ClipboardFormats() != 0 {
		t.Fatal("ClearClipboard did not clear contents")
	}
	if len(changes) != 3 || changes[0] != core.DataFormatText || changes[1] != wantFormats || changes[2] != 0 {
		t.Fatalf("OnClipboardChange sequence = %v", changes)
	}
}

func TestHeadlessClipboardAsyncModeW1OkW2FailAndWriteError(t *testing.T) {
	h := dev.NewHeadless(core.Div())
	defer h.Close()

	// Synchronous write error injection.
	h.SetClipboardWriteError(core.ErrUnavailable)
	if err := h.App().WriteClipboard(core.TextPackage("blocked")); !errors.Is(err, core.ErrUnavailable) {
		t.Fatalf("injected write error = %v, want ErrUnavailable", err)
	}
	h.SetClipboardWriteError(nil)

	// Async mode: W1(ok) -> W2(fail) keeps W1 confirmed, triggers OnClipboardChange once,
	// and reports W2 failure as a window/app error.
	var changes []core.DataFormat
	unsub := h.App().OnClipboardChange(func(f core.DataFormat) {
		changes = append(changes, f)
	})
	defer unsub()

	h.SetAsyncClipboardMode(true)
	if err := h.App().WriteClipboard(core.TextPackage("W1")); err != nil {
		t.Fatalf("W1 write: %v", err)
	}
	if err := h.App().WriteClipboard(core.TextPackage("W2")); err != nil {
		t.Fatalf("W2 write: %v", err)
	}
	if !h.ClipboardData().IsEmpty() {
		t.Fatal("unsettled async writes must not update confirmed ClipboardData")
	}
	if !h.SettleAsyncClipboardWrite(nil) {
		t.Fatal("expected W1 settlement")
	}
	if got := h.ClipboardData().Text; got != "W1" || !h.App().OwnsClipboard() {
		t.Fatalf("after W1(ok): text=%q owns=%t", got, h.App().OwnsClipboard())
	}
	errBefore := len(h.Errors())
	if !h.SettleAsyncClipboardWrite(core.ErrPermissionDenied) {
		t.Fatal("expected W2 settlement")
	}
	if got := h.ClipboardData().Text; got != "W1" {
		t.Fatalf("after W2(fail): text=%q, want W1 preserved", got)
	}
	if len(changes) != 1 || changes[0] != core.DataFormatText {
		t.Fatalf("OnClipboardChange after W1(ok)->W2(fail) = %v, want [Text]", changes)
	}
	if len(h.Errors()) != errBefore+1 {
		t.Fatalf("expected W2 error recorded: %v", h.Errors())
	}
	if h.SettleAsyncClipboardWrite(nil) {
		t.Fatal("no more pending async writes should exist")
	}

	// Async Clear settles cleanly.
	if err := h.App().ClearClipboard(); err != nil {
		t.Fatalf("async ClearClipboard: %v", err)
	}
	if !h.SettleAsyncClipboardWrite(nil) {
		t.Fatal("expected Clear settlement")
	}
	if !h.ClipboardData().IsEmpty() || h.App().OwnsClipboard() {
		t.Fatal("after async Clear(ok): clipboard must be empty and unowned")
	}
}

func TestHeadlessEditableTextCopyCutPasteEndToEnd(t *testing.T) {
	st := core.NewTextFieldState("hello world")
	h := dev.NewHeadless(
		core.EditableText(core.EditableTextSpec{
			State: st,
		}).ID("ed").Style(core.NewStyle().Width(240).Height(36).Build()),
		dev.WithVerifyIncremental(true),
	)
	defer h.Close()

	info, err := dev.Inspect(h, "ed")
	if err != nil {
		t.Fatal(err)
	}
	h.Focus(info.NodeID)
	h.Settle()

	mod := modKeyForCurrentOS()
	// Select all + Copy.
	h.Press("a", mod)
	h.Press("c", mod)
	if got := h.ClipboardData().Text; got != "hello world" || !h.App().OwnsClipboard() {
		t.Fatalf("after Mod+C: text=%q owns=%t", got, h.App().OwnsClipboard())
	}

	// Cut clears field and updates clipboard.
	h.Press("x", mod)
	if got, _, _, ok := h.FieldText("ed"); !ok || got != "" {
		t.Fatalf("after Mod+X: field=%q ok=%t", got, ok)
	}

	// External clipboard update followed by Mod+V pastes asynchronously and settles cleanly.
	if err := h.SetClipboardText("from-outside"); err != nil {
		t.Fatalf("SetClipboardText: %v", err)
	}
	h.SendKey(core.KeyEvent{Key: "v", Modifiers: mod})
	h.Settle()
	if got, _, _, ok := h.FieldText("ed"); !ok || got != "from-outside" {
		t.Fatalf("after Mod+V: field=%q ok=%t, want from-outside", got, ok)
	}
	if err := h.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental: %v", err)
	}
}
