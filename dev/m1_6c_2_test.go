package dev_test

import (
	"context"
	"errors"
	"io"
	"math"
	"sync/atomic"
	"testing"

	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/dev"
)

type devSpyFile struct {
	name       string
	mime       string
	size       int64
	path       string
	closeCalls atomic.Int32
	openCalls  atomic.Int32
	blockRead  chan struct{}
}

func (f *devSpyFile) Name() string     { return f.name }
func (f *devSpyFile) MIMEType() string { return f.mime }
func (f *devSpyFile) Size() int64      { return f.size }
func (f *devSpyFile) Path() string     { return f.path }
func (f *devSpyFile) OpenRead() (io.ReadCloser, error) {
	f.openCalls.Add(1)
	if f.blockRead != nil {
		<-f.blockRead
	}
	return nil, core.ErrUnsupported
}
func (f *devSpyFile) OpenWrite() (io.WriteCloser, error) { return nil, core.ErrUnsupported }
func (f *devSpyFile) Close() error {
	f.closeCalls.Add(1)
	return nil
}

type devValFile struct {
	id         int
	closeCalls *atomic.Int32
}

func (f devValFile) Name() string                       { return "val.txt" }
func (f devValFile) MIMEType() string                   { return "" }
func (f devValFile) Size() int64                        { return 0 }
func (f devValFile) Path() string                       { return "" }
func (f devValFile) OpenRead() (io.ReadCloser, error)   { return nil, core.ErrUnsupported }
func (f devValFile) OpenWrite() (io.WriteCloser, error) { return nil, core.ErrUnsupported }
func (f devValFile) Close() error {
	if f.closeCalls != nil {
		f.closeCalls.Add(1)
	}
	return nil
}

type devNaNValFile struct {
	tag        float64
	closeCalls *atomic.Int32
}

func (f devNaNValFile) Name() string                       { return "nan.txt" }
func (f devNaNValFile) MIMEType() string                   { return "" }
func (f devNaNValFile) Size() int64                        { return 0 }
func (f devNaNValFile) Path() string                       { return "" }
func (f devNaNValFile) OpenRead() (io.ReadCloser, error)   { return nil, core.ErrUnsupported }
func (f devNaNValFile) OpenWrite() (io.WriteCloser, error) { return nil, core.ErrUnsupported }
func (f devNaNValFile) Close() error {
	if f.closeCalls != nil {
		f.closeCalls.Add(1)
	}
	return nil
}

type devCloseCountComp struct {
	unmounts *atomic.Int32
}

func (c *devCloseCountComp) Build(*core.Cx) core.Element {
	return core.Div().ID("root").Style(core.NewStyle().Width(200).Height(120).Build())
}

func (c *devCloseCountComp) OnUnmount() {
	c.unmounts.Add(1)
}

func TestDevFileDialogStubsHoldResolveOwnershipAndRequestClose(t *testing.T) {
	t.Parallel()
	var rootUnmounts atomic.Int32
	h := dev.NewHeadless(
		core.Mount(func(*core.InitContext) *devCloseCountComp {
			return &devCloseCountComp{unmounts: &rootUnmounts}
		}),
		dev.WithSize(200, 120),
	)
	defer h.Close()
	h.Frame()

	// 1. Preset FIFO stub for OpenFiles and SaveFile + request history.
	openSpy := &devSpyFile{name: "open.txt", path: "/tmp/open.txt"}
	saveSpy := &devSpyFile{name: "save.txt", path: "/tmp/save.txt"}
	unconsumedSpy := &devSpyFile{name: "unused.txt", path: "/tmp/unused.txt"}
	h.StubOpenFiles([]core.FileHandle{openSpy}, nil)
	h.StubSaveFile(saveSpy, nil)
	h.StubOpenFiles([]core.FileHandle{unconsumedSpy}, nil)

	var gotOpen []core.FileHandle
	var openErr error
	h.App().OpenFiles(context.Background(), core.OpenFileOptions{
		Title:           "Pick",
		Multiple:        true,
		AllowedSuffixes: []string{".TXT"},
		Parent:          h.Window(),
	}, func(files []core.FileHandle, err error) {
		gotOpen = files
		openErr = err
	})
	var gotSave core.FileHandle
	var saveErr error
	h.Settle()
	if openErr != nil || len(gotOpen) != 1 || openSpy.closeCalls.Load() != 0 {
		t.Fatalf("stub open: err=%v len=%d closed=%d", openErr, len(gotOpen), openSpy.closeCalls.Load())
	}
	_ = gotOpen[0].Close()

	h.App().SaveFile(context.Background(), core.SaveFileOptions{
		Title:  "Save",
		Name:   "out.csv",
		Parent: h.Window(),
	}, func(file core.FileHandle, err error) {
		gotSave = file
		saveErr = err
	})
	h.Settle()
	if saveErr != nil || gotSave == nil || saveSpy.closeCalls.Load() != 0 {
		t.Fatalf("stub save: err=%v got=%v closed=%d", saveErr, gotSave, saveSpy.closeCalls.Load())
	}
	_ = gotSave.Close()

	reqs := h.FileDialogRequests()
	if len(reqs) != 2 || reqs[0].Kind != "open" || reqs[0].Title != "Pick" || reqs[1].Kind != "save" || reqs[1].Name != "out.csv" {
		t.Fatalf("unexpected FileDialogRequests: %+v", reqs)
	}
	h.ClearFileDialogRequests()
	if len(h.FileDialogRequests()) != 0 {
		t.Fatal("ClearFileDialogRequests did not clear history")
	}

	// 2. HoldFileDialogs + RequestClose blocked while modal + ResolveOpen duplicate safety.
	h.HoldFileDialogs(true)
	// Consume the queued unconsumedSpy first or open a new SaveFile which bypasses openQueue.
	var heldSaveErr error
	h.App().SaveFile(context.Background(), core.SaveFileOptions{Title: "Held", Name: "a.txt", Parent: h.Window()}, func(file core.FileHandle, err error) {
		heldSaveErr = err
		if file != nil {
			_ = file.Close()
		}
	})
	pending := h.PendingFileDialogs()
	if len(pending) != 1 || pending[0].Request().Kind != "save" || pending[0].Canceled() {
		t.Fatalf("unexpected pending dialogs: %d", len(pending))
	}
	// RequestClose must be blocked while modal file panel is active.
	h.RequestClose()
	if rootUnmounts.Load() != 0 || h.Window().Context().Err() != nil || unconsumedSpy.closeCalls.Load() != 0 {
		t.Fatalf("RequestClose closed window while modal file panel was active: unmounts=%d ctxErr=%v unconsumedClosed=%d",
			rootUnmounts.Load(), h.Window().Context().Err(), unconsumedSpy.closeCalls.Load())
	}
	heldSpy := &devSpyFile{name: "held.txt", path: "/tmp/held.txt"}
	if !pending[0].ResolveSave(heldSpy, nil) {
		t.Fatal("first ResolveSave returned false")
	}
	// Duplicate ResolveSave returns false and MUST NOT close dupSpy!
	dupSpy := &devSpyFile{name: "dup.txt", path: "/tmp/dup.txt"}
	if pending[0].ResolveSave(dupSpy, nil) {
		t.Fatal("duplicate ResolveSave returned true")
	}
	if dupSpy.closeCalls.Load() != 0 {
		t.Fatalf("duplicate ResolveSave closed caller handle: %d", dupSpy.closeCalls.Load())
	}
	h.Settle()
	if heldSaveErr != nil || heldSpy.closeCalls.Load() != 1 {
		t.Fatalf("held save err=%v closed=%d, want nil, 1", heldSaveErr, heldSpy.closeCalls.Load())
	}
	if pending[0].Canceled() {
		t.Fatal("normally settled save PendingFileDialog reported Canceled() == true")
	}

	// Held OpenFiles via ResolveOpen + CompleteNativeClose on canceled dialog.
	h2 := dev.NewHeadless(
		core.Div().Style(core.NewStyle().Width(100).Height(60).Build()),
		dev.WithSize(100, 60),
	)
	defer h2.Close()
	h2.Frame()
	h2.HoldFileDialogs(true)
	var heldOpenCount int
	h2.App().OpenFiles(context.Background(), core.OpenFileOptions{Title: "HeldOpen", Parent: h2.Window()}, func(files []core.FileHandle, err error) {
		if err == nil {
			heldOpenCount = len(files)
			for _, fh := range files {
				_ = fh.Close()
			}
		}
	})
	openPending := h2.PendingFileDialogs()
	if len(openPending) != 1 {
		t.Fatalf("openPending len = %d, want 1", len(openPending))
	}
	openHeldSpy := &devSpyFile{name: "hopen.txt", path: "/tmp/hopen.txt"}
	if !openPending[0].ResolveOpen([]core.FileHandle{openHeldSpy}, nil) {
		t.Fatal("ResolveOpen returned false")
	}
	h2.Settle()
	if heldOpenCount != 1 || openHeldSpy.closeCalls.Load() != 1 {
		t.Fatalf("heldOpenCount=%d closed=%d, want 1, 1", heldOpenCount, openHeldSpy.closeCalls.Load())
	}
	if openPending[0].Canceled() {
		t.Fatal("normally settled open PendingFileDialog reported Canceled() == true")
	}
	ctxCancel, cancel := context.WithCancel(context.Background())
	var cancelErr error
	h2.App().OpenFiles(ctxCancel, core.OpenFileOptions{Title: "CancelMe", Parent: h2.Window()}, func(_ []core.FileHandle, err error) {
		cancelErr = err
	})
	cancelPending := h2.PendingFileDialogs()
	cancel()
	h2.Settle()
	if len(cancelPending) != 1 || !cancelPending[0].Canceled() {
		t.Fatal("expected canceled pending dialog")
	}
	cancelPending[0].CompleteNativeClose()
	h2.Settle()
	if !errors.Is(cancelErr, core.ErrCanceled) {
		t.Fatalf("cancelErr = %v, want ErrCanceled", cancelErr)
	}
	if !cancelPending[0].Canceled() {
		t.Fatal("canceled PendingFileDialog reported Canceled() == false after CompleteNativeClose")
	}

	// Now modal panel is dismissed -> RequestClose closes the window and ownsApp cleans up unconsumedSpy!
	h.RequestClose()
	if rootUnmounts.Load() != 1 || !errors.Is(h.Window().Context().Err(), context.Canceled) || unconsumedSpy.closeCalls.Load() != 1 {
		t.Fatalf("RequestClose after modal dismiss: unmounts=%d ctxErr=%v unconsumedClosed=%d, want 1, Canceled, 1",
			rootUnmounts.Load(), h.Window().Context().Err(), unconsumedSpy.closeCalls.Load())
	}

	// 3. Nil Headless stubs close passed handles safely.
	var nilH *dev.Headless
	nilOpen := &devSpyFile{name: "nil-open.txt", path: "/tmp/nil-open.txt"}
	nilSave := &devSpyFile{name: "nil-save.txt", path: "/tmp/nil-save.txt"}
	nilH.StubOpenFiles([]core.FileHandle{nilOpen}, nil)
	nilH.StubSaveFile(nilSave, nil)
	if nilOpen.closeCalls.Load() != 1 || nilSave.closeCalls.Load() != 1 {
		t.Fatalf("nil Headless stub close counts: open=%d save=%d, want 1, 1", nilOpen.closeCalls.Load(), nilSave.closeCalls.Load())
	}
	var valCloseCalls, nanCloseCalls atomic.Int32
	dupVal := devValFile{id: 42, closeCalls: &valCloseCalls}
	nanVal := devNaNValFile{tag: math.NaN(), closeCalls: &nanCloseCalls}
	nilH.StubOpenFiles([]core.FileHandle{dupVal, dupVal, nanVal, nanVal}, nil)
	if valCloseCalls.Load() != 1 || nanCloseCalls.Load() != 1 {
		t.Fatalf("value FileHandle dedup close counts: val=%d nan=%d, want 1, 1", valCloseCalls.Load(), nanCloseCalls.Load())
	}
	var nilPending *dev.PendingFileDialog
	if nilPending.Canceled() || nilPending.ResolveOpen(nil, nil) || nilPending.ResolveSave(nil, nil) {
		t.Fatal("nil PendingFileDialog returned unexpected true")
	}
	nilPending.CompleteNativeClose()
	nilH.RequestClose()
	nilH.HoldFileDialogs(true)
	_ = nilH.PendingFileDialogs()
	_ = nilH.FileDialogRequests()
	nilH.ClearFileDialogRequests()
	_ = nilH.DragExternalAt(0, 0, core.DataFormatText)
	nilH.LeaveExternalDrag()
}

func TestDevDragExternalAtOmittedDefaultsCopyAndExplicitDropNoneRejects(t *testing.T) {
	t.Parallel()
	dragOverStyle := core.NewStyle().Width(120).Height(80).
		Background(core.ColorSurface).
		DragOver(core.NewStyle().Background(core.ColorAccent).Cursor(core.CursorGrab).Build()).Build()
	var leaveCalls int
	h := dev.NewHeadless(
		core.Div().ID("zone").
			Style(dragOverStyle).
			OnExternalDragOver(func(_ *core.Cx, ev core.ExternalDropEvent) core.DropOperation {
				if ev.Leave {
					leaveCalls++
				}
				return ev.Allowed
			}).
			OnExternalDrop(core.DataFormatText, func(_ *core.Cx, _ core.ExternalDropEvent) bool { return true }),
		dev.WithSize(200, 120),
	)
	defer h.Close()
	h.Frame()

	// 0 allowed args -> defaults to DropCopy and applies DragOver style.
	if op := h.DragExternalAt(20, 20, core.DataFormatText); op != core.DropCopy {
		t.Fatalf("omitted allowed op = %v, want DropCopy", op)
	}
	h.Frame()
	info, err := dev.Inspect(h, "zone")
	if err != nil || info.Style.Cursor != core.CursorGrab {
		t.Fatalf("DragOver cursor inspect = (%v, %v), want CursorGrab", info.Style.Cursor, err)
	}

	// 1 allowed arg = DropNone -> explicit rejection (AllowedSet=true).
	if op := h.DragExternalAt(20, 20, core.DataFormatText, core.DropNone); op != core.DropNone {
		t.Fatalf("explicit DropNone op = %v, want DropNone", op)
	}
	if leaveCalls != 1 {
		t.Fatalf("leaveCalls after DropNone = %d, want 1", leaveCalls)
	}

	// 1 allowed arg = DropMove -> verbatim negotiation + LeaveExternalDrag.
	if op := h.DragExternalAt(20, 20, core.DataFormatText, core.DropMove); op != core.DropMove {
		t.Fatalf("explicit DropMove op = %v, want DropMove", op)
	}
	h.LeaveExternalDrag()
	if leaveCalls != 2 {
		t.Fatalf("leaveCalls after LeaveExternalDrag = %d, want 2", leaveCalls)
	}

	// 2 allowed args -> panics.
	var panicked bool
	func() {
		defer func() { panicked = recover() != nil }()
		_ = h.DragExternalAt(20, 20, core.DataFormatText, core.DropCopy, core.DropMove)
	}()
	if !panicked {
		t.Fatal("DragExternalAt with >1 allowed args did not panic")
	}
}

func TestDevDropExternalAtAndDropFilesOwnership(t *testing.T) {
	t.Parallel()
	var dropped []string
	h := dev.NewHeadless(
		core.Column(
			core.Div().ID("zone").
				Style(core.NewStyle().Width(120).Height(60).Build()).
				OnExternalDragOver(func(_ *core.Cx, ev core.ExternalDropEvent) core.DropOperation {
					return ev.Allowed
				}).
				OnExternalDrop(core.DataFormatFiles|core.DataFormatText, func(_ *core.Cx, ev core.ExternalDropEvent) bool {
					for _, fh := range ev.Data.Files {
						dropped = append(dropped, fh.Name())
						_ = fh.Close()
					}
					return true
				}),
			core.Div().ID("hiddenZone").
				Style(core.NewStyle().Width(120).Height(40).Hidden(true).Build()),
		),
		dev.WithSize(200, 120),
	)
	defer h.Close()
	h.Frame()

	// 1. DropExternalAt 0 allowed inherits hover's allowed (DropMove for Text).
	if op := h.DragExternalAt(20, 20, core.DataFormatText, core.DropMove); op != core.DropMove {
		t.Fatalf("hover Move op = %v, want DropMove", op)
	}
	if op := h.DropExternalAt(20, 20, core.TextPackage("hi")); op != core.DropMove {
		t.Fatalf("drop omitted allowed inherited op = %v, want DropMove", op)
	}

	// 2. DropExternalAt 1 allowed = DropNone rejects and closes files.
	rejFile := &devSpyFile{name: "rej.txt", path: "/tmp/rej.txt"}
	if op := h.DropExternalAt(20, 20, core.DataPackage{Files: []core.FileHandle{rejFile}}, core.DropNone); op != core.DropNone {
		t.Fatalf("explicit DropNone drop op = %v, want DropNone", op)
	}
	if rejFile.closeCalls.Load() != 1 {
		t.Fatalf("rejFile closeCalls = %d, want 1", rejFile.closeCalls.Load())
	}

	// 3. DropExternalAt 2 allowed closes files BEFORE panicking!
	panicFile := &devSpyFile{name: "panic.txt", path: "/tmp/panic.txt"}
	var panicked bool
	func() {
		defer func() { panicked = recover() != nil }()
		_ = h.DropExternalAt(20, 20, core.DataPackage{Files: []core.FileHandle{panicFile}}, core.DropCopy, core.DropMove)
	}()
	if !panicked || panicFile.closeCalls.Load() != 1 {
		t.Fatalf("2-arg DropExternalAt panicked=%v closed=%d, want true, 1", panicked, panicFile.closeCalls.Load())
	}

	// 4. Nil Headless DropExternalAt closes files and returns DropNone.
	var nilH *dev.Headless
	nilFile := &devSpyFile{name: "nil.txt", path: "/tmp/nil.txt"}
	if op := nilH.DropExternalAt(10, 10, core.DataPackage{Files: []core.FileHandle{nilFile}}); op != core.DropNone {
		t.Fatalf("nil DropExternalAt op = %v, want DropNone", op)
	}
	if nilFile.closeCalls.Load() != 1 {
		t.Fatalf("nilFile closeCalls = %d, want 1", nilFile.closeCalls.Load())
	}

	// 5. DropFiles & DropFilesPath happy path + early error cleanup.
	zoneInfo, err := dev.Inspect(h, "zone")
	if err != nil {
		t.Fatalf("Inspect zone failed: %v", err)
	}
	okFile1 := &devSpyFile{name: "one.txt", path: "/tmp/one.txt"}
	if err := h.DropFiles("zone", okFile1); err != nil {
		t.Fatalf("DropFiles failed: %v", err)
	}
	okFile2 := &devSpyFile{name: "two.txt", path: "/tmp/two.txt"}
	if err := h.DropFilesPath(zoneInfo.Path, okFile2); err != nil {
		t.Fatalf("DropFilesPath failed: %v", err)
	}
	if len(dropped) != 2 || dropped[0] != "one.txt" || dropped[1] != "two.txt" {
		t.Fatalf("dropped = %v, want [one.txt two.txt]", dropped)
	}

	missFile := &devSpyFile{name: "miss.txt", path: "/tmp/miss.txt"}
	if err := h.DropFiles("missing", missFile); err == nil || missFile.closeCalls.Load() != 1 {
		t.Fatalf("DropFiles missing: err=%v closed=%d, want err, 1", err, missFile.closeCalls.Load())
	}
	hidFile := &devSpyFile{name: "hid.txt", path: "/tmp/hid.txt"}
	if err := h.DropFiles("hiddenZone", hidFile); err == nil || hidFile.closeCalls.Load() != 1 {
		t.Fatalf("DropFiles hidden: err=%v closed=%d, want err, 1", err, hidFile.closeCalls.Load())
	}
	badPathFile := &devSpyFile{name: "badpath.txt", path: "/tmp/badpath.txt"}
	if err := h.DropFilesPath("div[99]", badPathFile); err == nil || badPathFile.closeCalls.Load() != 1 {
		t.Fatalf("DropFilesPath bad path: err=%v closed=%d, want err, 1", err, badPathFile.closeCalls.Load())
	}
	nilDropFile1 := &devSpyFile{name: "nd1.txt", path: "/tmp/nd1.txt"}
	nilDropFile2 := &devSpyFile{name: "nd2.txt", path: "/tmp/nd2.txt"}
	if err := nilH.DropFiles("zone", nilDropFile1); err == nil || nilDropFile1.closeCalls.Load() != 1 {
		t.Fatalf("nil DropFiles: err=%v closed=%d", err, nilDropFile1.closeCalls.Load())
	}
	if err := nilH.DropFilesPath(zoneInfo.Path, nilDropFile2); err == nil || nilDropFile2.closeCalls.Load() != 1 {
		t.Fatalf("nil DropFilesPath: err=%v closed=%d", err, nilDropFile2.closeCalls.Load())
	}
}

func TestDevTriggerExternalDragNonBlockingAndReentryGuard(t *testing.T) {
	t.Parallel()
	var h *dev.Headless
	var reentryErr error
	var mode string
	var endChosen core.DropOperation
	blockCh := make(chan struct{})
	blockingStream := &devSpyFile{name: "stream.bin", size: 64, blockRead: blockCh}

	h = dev.NewHeadless(
		core.Div().ID("src").
			Style(core.NewStyle().Width(120).Height(80).
				Background(core.ColorSurface).
				Dragging(core.NewStyle().Background(core.ColorAccent).Build()).Build()).
			ExternalDraggable(func(*core.Cx) (core.DataPackage, core.DropOperation) {
				switch mode {
				case "reentry":
					_, _, reentryErr = h.TriggerExternalDrag("src", core.DropCopy)
					return core.TextPackage("outer"), core.DropCopy
				case "blocking":
					return core.DataPackage{Files: []core.FileHandle{core.LocalFile("/tmp/ok.txt"), blockingStream}}, core.DropCopy
				default:
					return core.DataPackage{
						Text:  "dragged",
						Files: []core.FileHandle{core.LocalFile("/tmp/drag.txt")},
					}, core.DropCopy | core.DropMove
				}
			}, func(_ *core.Cx, chosen core.DropOperation) {
				endChosen = chosen
			}),
		dev.WithSize(200, 120),
	)
	defer h.Close()
	h.Frame()

	// 1. TriggerExternalDrag & TriggerExternalDragPath happy paths.
	srcInfo, err := dev.Inspect(h, "src")
	if err != nil {
		t.Fatalf("Inspect src failed: %v", err)
	}
	pkg, allowed, err := h.TriggerExternalDrag("src", core.DropMove)
	if err != nil || allowed != core.DropCopy|core.DropMove || endChosen != core.DropMove || pkg.Text != "dragged" || len(pkg.Files) != 1 {
		t.Fatalf("TriggerExternalDrag: pkg=%+v allowed=%v endChosen=%v err=%v", pkg, allowed, endChosen, err)
	}
	_ = pkg.Files[0].Close()

	h.SetWindowActive(false)
	h.SetWindowActive(true)
	pkg2, allowed2, err := h.TriggerExternalDragPath(srcInfo.Path, core.DropCopy)
	if err != nil || allowed2 != core.DropCopy|core.DropMove || endChosen != core.DropCopy {
		t.Fatalf("TriggerExternalDragPath: allowed=%v endChosen=%v err=%v", allowed2, endChosen, err)
	}
	_ = pkg2.Files[0].Close()

	var nilH *dev.Headless
	if _, _, err := nilH.TriggerExternalDrag("src", core.DropCopy); err == nil {
		t.Fatal("nil TriggerExternalDrag must return error")
	}
	if _, _, err := nilH.TriggerExternalDragPath(srcInfo.Path, core.DropCopy); err == nil {
		t.Fatal("nil TriggerExternalDragPath must return error")
	}

	// 2. Reentrant TriggerExternalDrag inside provider returns ErrUnavailable.
	mode = "reentry"
	if _, _, err := h.TriggerExternalDrag("src", core.DropCopy); err != nil {
		t.Fatalf("outer TriggerExternalDrag err = %v", err)
	}
	if !errors.Is(reentryErr, core.ErrUnavailable) {
		t.Fatalf("reentrant TriggerExternalDrag err = %v, want ErrUnavailable", reentryErr)
	}

	// 3. Blocking arbitrary external FileHandle returns ErrUnsupported with 0 OpenRead() calls
	//    (critical non-deadlock guarantee on both native and js/wasm).
	mode = "blocking"
	if _, _, err := h.TriggerExternalDrag("src", core.DropCopy); !errors.Is(err, core.ErrUnsupported) {
		t.Fatalf("blocking stream TriggerExternalDrag err = %v, want ErrUnsupported", err)
	}
	if blockingStream.openCalls.Load() != 0 || blockingStream.closeCalls.Load() != 1 {
		t.Fatalf("blockingStream openCalls=%d closeCalls=%d, want 0, 1", blockingStream.openCalls.Load(), blockingStream.closeCalls.Load())
	}
}
