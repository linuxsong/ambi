package core

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/linuxsong/ambi/internal/corebridge"
	"github.com/linuxsong/ambi/internal/platform"
)

type extSpyFile struct {
	name       string
	mime       string
	size       int64
	path       string
	closeCalls atomic.Int32
	openCalls  atomic.Int32
	closeErr   error
	panicMsg   string
	blockRead  chan struct{}
}

func (f *extSpyFile) Name() string     { return f.name }
func (f *extSpyFile) MIMEType() string { return f.mime }
func (f *extSpyFile) Size() int64      { return f.size }
func (f *extSpyFile) Path() string     { return f.path }
func (f *extSpyFile) OpenRead() (io.ReadCloser, error) {
	f.openCalls.Add(1)
	if f.blockRead != nil {
		<-f.blockRead
	}
	return nil, ErrUnsupported
}
func (f *extSpyFile) OpenWrite() (io.WriteCloser, error) { return nil, ErrUnsupported }
func (f *extSpyFile) Close() error {
	f.closeCalls.Add(1)
	if f.panicMsg != "" {
		panic(f.panicMsg)
	}
	return f.closeErr
}

func newExtTestHeadless(t *testing.T, root Element) (*headlessCore, *[]error, *sync.Mutex) {
	t.Helper()
	var mu sync.Mutex
	var errs []error
	app := NewApp()
	app.OnError(func(err error) {
		mu.Lock()
		errs = append(errs, err)
		mu.Unlock()
	})
	hc := newHeadlessCore(corebridge.HeadlessConfig{
		App:    app,
		Root:   root,
		Width:  200,
		Height: 200,
	})
	hc.ownsApp = true
	t.Cleanup(func() { hc.Close() })
	hc.Frame()
	return hc, &errs, &mu
}

func makeTinyPNGBytes(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	img.SetRGBA(0, 0, color.RGBA{R: 255, G: 0, B: 0, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("png.Encode failed: %v", err)
	}
	return buf.Bytes()
}

func TestExternalDropSingleOwnershipTokenOnAcceptNoDoubleClose(t *testing.T) {
	t.Parallel()
	var received []FileHandle
	root := Div().ID("zone").
		Style(NewStyle().Width(100).Height(100).Build()).
		OnExternalDrop(DataFormatFiles, func(_ *Cx, ev ExternalDropEvent) bool {
			received = ev.Data.Files
			return true
		})
	hc, _, _ := newExtTestHeadless(t, root)

	fileA := &extSpyFile{name: "a.txt", path: "/tmp/a.txt"}
	fileB := &extSpyFile{name: "b.txt", path: "/tmp/b.txt"}
	op := hc.win.deliverExternalDrag(platform.ExternalDragEvent{
		Kind:        platform.ExternalDragDrop,
		X:           20,
		Y:           20,
		Formats:     platform.ClipboardFiles,
		Allowed:     platform.DragCopy,
		AllowedSet:  true,
		FileHandles: []platform.FileHandle{fileA, fileB},
	})
	if op != platform.DragCopy {
		t.Fatalf("drop op = %v, want DragCopy", op)
	}
	if len(received) != 2 {
		t.Fatalf("received %d files, want 2", len(received))
	}
	if fileA.closeCalls.Load() != 0 || fileB.closeCalls.Load() != 0 {
		t.Fatalf("accepted files closed prematurely: a=%d b=%d", fileA.closeCalls.Load(), fileB.closeCalls.Load())
	}
	// Caller now closes its owned handles once.
	for _, fh := range received {
		_ = fh.Close()
	}
	if fileA.closeCalls.Load() != 1 || fileB.closeCalls.Load() != 1 {
		t.Fatalf("close counts after caller close: a=%d b=%d, want 1, 1", fileA.closeCalls.Load(), fileB.closeCalls.Load())
	}
}

func TestExternalDropPanicClosesHandlesOnceAndReturnsDropNoneToPlatform(t *testing.T) {
	t.Parallel()
	root := Div().ID("zone").
		Style(NewStyle().Width(100).Height(100).Build()).
		OnExternalDrop(DataFormatFiles, func(_ *Cx, _ ExternalDropEvent) bool {
			panic("drop handler boom")
		})
	hc, errs, mu := newExtTestHeadless(t, root)

	fileA := &extSpyFile{name: "p.txt", path: "/tmp/p.txt"}
	op := hc.win.deliverExternalDrag(platform.ExternalDragEvent{
		Kind:        platform.ExternalDragDrop,
		X:           20,
		Y:           20,
		Formats:     platform.ClipboardFiles,
		Allowed:     platform.DragCopy,
		AllowedSet:  true,
		FileHandles: []platform.FileHandle{fileA},
	})
	if op != platform.DragNone {
		t.Fatalf("drop op after panic = %v, want DragNone", op)
	}
	if got := fileA.closeCalls.Load(); got != 1 {
		t.Fatalf("file close count after drop panic = %d, want 1", got)
	}
	mu.Lock()
	gotErrs := append([]error(nil), (*errs)...)
	mu.Unlock()
	if len(gotErrs) != 1 || !strings.Contains(gotErrs[0].Error(), "drop handler boom") {
		t.Fatalf("expected 1 recorded panic error, got %v", gotErrs)
	}
}

func TestExternalDropClosePanicStillReturnsDropNone(t *testing.T) {
	t.Parallel()
	root := Div().ID("zone").
		Style(NewStyle().Width(100).Height(100).Build()).
		OnExternalDrop(DataFormatFiles, func(_ *Cx, _ ExternalDropEvent) bool {
			return false
		})
	hc, errs, mu := newExtTestHeadless(t, root)

	fileBad := &extSpyFile{name: "bad.txt", path: "/tmp/bad.txt", panicMsg: "close boom"}
	fileGood := &extSpyFile{name: "good.txt", path: "/tmp/good.txt"}
	op := hc.win.deliverExternalDrag(platform.ExternalDragEvent{
		Kind:        platform.ExternalDragDrop,
		X:           20,
		Y:           20,
		Formats:     platform.ClipboardFiles,
		Allowed:     platform.DragCopy,
		AllowedSet:  true,
		FileHandles: []platform.FileHandle{fileBad, fileGood},
	})
	if op != platform.DragNone {
		t.Fatalf("drop op = %v, want DragNone", op)
	}
	if fileBad.closeCalls.Load() != 1 || fileGood.closeCalls.Load() != 1 {
		t.Fatalf("close counts: bad=%d good=%d, want 1, 1", fileBad.closeCalls.Load(), fileGood.closeCalls.Load())
	}
	mu.Lock()
	gotErrs := append([]error(nil), (*errs)...)
	mu.Unlock()
	if len(gotErrs) != 1 || !strings.Contains(gotErrs[0].Error(), "close boom") {
		t.Fatalf("expected close panic recorded via App.OnError, got %v", gotErrs)
	}
}

func TestExternalDropFinalLeaveReentryAbortsBeforeOnDrop(t *testing.T) {
	t.Parallel()
	var dropCalled int
	var hc *headlessCore
	root := Div().ID("zone").
		Style(NewStyle().Width(100).Height(100).Build()).
		OnExternalDragOver(func(_ *Cx, ev ExternalDropEvent) DropOperation {
			if ev.Leave {
				hc.win.hide()
			}
			return DropCopy
		}).
		OnExternalDrop(DataFormatFiles, func(_ *Cx, _ ExternalDropEvent) bool {
			dropCalled++
			return true
		})
	hc, _, _ = newExtTestHeadless(t, root)

	if op := hc.DragExternalAt(20, 20, uint16(DataFormatFiles), uint8(DropCopy), true); DropOperation(op) != DropCopy {
		t.Fatalf("hover op = %v, want DropCopy", DropOperation(op))
	}
	fileA := &extSpyFile{name: "reentry.txt", path: "/tmp/reentry.txt"}
	op := hc.win.deliverExternalDrag(platform.ExternalDragEvent{
		Kind:        platform.ExternalDragDrop,
		X:           20,
		Y:           20,
		Formats:     platform.ClipboardFiles,
		Allowed:     platform.DragCopy,
		AllowedSet:  true,
		FileHandles: []platform.FileHandle{fileA},
	})
	if op != platform.DragNone {
		t.Fatalf("drop op after final-leave Hide = %v, want DragNone", op)
	}
	if dropCalled != 0 {
		t.Fatalf("onDrop called %d times after final-leave Hide, want 0", dropCalled)
	}
	if got := fileA.closeCalls.Load(); got != 1 {
		t.Fatalf("file close count = %d, want 1", got)
	}
}

func TestExternalDragLeaveDuringProducingFrameDefersCallbackToPostEvents(t *testing.T) {
	t.Parallel()
	var leaveCalls int
	var leaveDuringFrame bool
	triggerLeave := NewState(false)
	var hc *headlessCore

	root := Func(func(cx *Cx) Element {
		if triggerLeave.Get(cx) && hc != nil && hc.win.input.extDrag.active {
			hc.win.deliverExternalDrag(platform.ExternalDragEvent{Kind: platform.ExternalDragLeave})
		}
		return Div().ID("zone").
			Style(NewStyle().Width(100).Height(100).Build()).
			OnExternalDragOver(func(_ *Cx, ev ExternalDropEvent) DropOperation {
				if ev.Leave {
					leaveCalls++
					if hc.win.pipeline.producingFrame {
						leaveDuringFrame = true
					}
				}
				return DropCopy
			}).
			OnExternalDrop(DataFormatText, func(_ *Cx, _ ExternalDropEvent) bool { return true })
	})
	hc, _, _ = newExtTestHeadless(t, root)

	if op := hc.DragExternalAt(20, 20, uint16(DataFormatText), uint8(DropCopy), true); DropOperation(op) != DropCopy {
		t.Fatalf("hover op = %v, want DropCopy", DropOperation(op))
	}
	triggerLeave.Set(true)
	hc.Frame()
	if leaveDuringFrame {
		t.Fatal("Leave callback ran synchronously inside producingFrame")
	}
	if hc.win.input.extDrag.active {
		t.Fatal("extDrag must already be retired after Leave during producingFrame")
	}
	if leaveCalls != 1 {
		t.Fatalf("deferred leaveCalls = %d, want 1", leaveCalls)
	}
}

func TestExternalDragFlushAbortDefersLeaveWithoutReentry(t *testing.T) {
	t.Parallel()
	var leaveCalls int
	var syncDuringAbort bool
	var duringProducingFrame bool
	abortNow := NewState(false)
	var hc *headlessCore

	root := Func(func(cx *Cx) Element {
		if abortNow.Get(cx) && hc != nil && hc.win.input.flush.phase == flushRunning {
			before := leaveCalls
			hc.win.input.retireForFlushAbort()
			if leaveCalls != before {
				syncDuringAbort = true
			}
		}
		return Div().ID("zone").
			Style(NewStyle().Width(100).Height(100).Build()).
			OnExternalDragOver(func(_ *Cx, ev ExternalDropEvent) DropOperation {
				if ev.Leave {
					leaveCalls++
					if hc.win.pipeline.producingFrame {
						duringProducingFrame = true
					}
				}
				return DropCopy
			}).
			OnExternalDrop(DataFormatText, func(_ *Cx, _ ExternalDropEvent) bool { return true })
	})
	hc, _, _ = newExtTestHeadless(t, root)

	if op := hc.DragExternalAt(20, 20, uint16(DataFormatText), uint8(DropCopy), true); DropOperation(op) != DropCopy {
		t.Fatalf("hover op = %v, want DropCopy", DropOperation(op))
	}
	abortNow.Set(true)
	// Trigger a discrete flush (via DragExternalAt) whose Phase 1 invokes retireForFlushAbort.
	_ = hc.DragExternalAt(25, 25, uint16(DataFormatText), uint8(DropCopy), true)
	hc.Settle()
	if syncDuringAbort || duringProducingFrame {
		t.Fatalf("retireForFlushAbort reentered Leave synchronously: syncDuringAbort=%v duringProducingFrame=%v", syncDuringAbort, duringProducingFrame)
	}
	if leaveCalls != 1 {
		t.Fatalf("deferred leaveCalls after flush abort = %d, want 1", leaveCalls)
	}
	if hc.win.input.extDrag.active {
		t.Fatal("extDrag must remain inactive after flush abort")
	}
}

func TestExternalDropRejectsEmptyAndNULFilePaths(t *testing.T) {
	t.Parallel()
	var dropCalls int
	root := Div().ID("zone").
		Style(NewStyle().Width(100).Height(100).Build()).
		OnExternalDrop(DataFormatFiles, func(_ *Cx, _ ExternalDropEvent) bool {
			dropCalls++
			return true
		})
	hc, _, _ := newExtTestHeadless(t, root)

	// 1. Empty string path in ClipboardData.Files must be rejected (never LocalFile(".")).
	if op := hc.win.deliverExternalDrag(platform.ExternalDragEvent{
		Kind:       platform.ExternalDragDrop,
		X:          20,
		Y:          20,
		Formats:    platform.ClipboardFiles,
		Allowed:    platform.DragCopy,
		AllowedSet: true,
		Data:       platform.ClipboardData{Files: []string{""}},
	}); op != platform.DragNone {
		t.Fatalf("empty path drop op = %v, want DragNone", op)
	}
	// 2. NUL byte in ClipboardData.Files must be rejected.
	if op := hc.win.deliverExternalDrag(platform.ExternalDragEvent{
		Kind:       platform.ExternalDragDrop,
		X:          20,
		Y:          20,
		Formats:    platform.ClipboardFiles,
		Allowed:    platform.DragCopy,
		AllowedSet: true,
		Data:       platform.ClipboardData{Files: []string{"/tmp/ok.txt", "/tmp/bad\x00.txt"}},
	}); op != platform.DragNone {
		t.Fatalf("NUL path drop op = %v, want DragNone", op)
	}
	// 3. NUL byte in streaming FileHandle.Path() must be rejected and handle closed once.
	badStream := &extSpyFile{name: "bad", path: "/tmp/stream\x00bad"}
	if op := hc.win.deliverExternalDrag(platform.ExternalDragEvent{
		Kind:        platform.ExternalDragDrop,
		X:           20,
		Y:           20,
		Formats:     platform.ClipboardFiles,
		Allowed:     platform.DragCopy,
		AllowedSet:  true,
		FileHandles: []platform.FileHandle{badStream},
	}); op != platform.DragNone {
		t.Fatalf("NUL stream path drop op = %v, want DragNone", op)
	}
	if badStream.closeCalls.Load() != 1 || dropCalls != 0 {
		t.Fatalf("badStream closed=%d dropCalls=%d, want 1, 0", badStream.closeCalls.Load(), dropCalls)
	}
}

func TestExternalDragDropSeqNeverResetsToZero(t *testing.T) {
	t.Parallel()
	root := Div().ID("zone").
		Style(NewStyle().Width(100).Height(100).Build()).
		OnExternalDrop(DataFormatText, func(_ *Cx, _ ExternalDropEvent) bool { return true })
	hc, _, _ := newExtTestHeadless(t, root)

	hc.DragExternalAt(20, 20, uint16(DataFormatText), uint8(DropCopy), true)
	seq1 := hc.win.input.extDrag.dropSeq
	if seq1 == 0 {
		t.Fatal("dropSeq must be non-zero after first hover")
	}
	hc.LeaveExternalDrag()
	seq2 := hc.win.input.extDrag.dropSeq
	if seq2 <= seq1 {
		t.Fatalf("dropSeq after Leave = %d, want > %d", seq2, seq1)
	}
	// Verify wraparound boundary skips zero.
	if got := nextExternalDropSeq(^uint64(0)); got != 1 {
		t.Fatalf("nextExternalDropSeq(maxUint64) = %d, want 1", got)
	}
}

func TestExternalDragOverCallbackHideCannotReactivateHoverState(t *testing.T) {
	t.Parallel()
	var hc *headlessCore
	root := Div().ID("zone").
		Style(NewStyle().Width(100).Height(100).Build()).
		OnExternalDragOver(func(_ *Cx, ev ExternalDropEvent) DropOperation {
			if !ev.Leave {
				hc.win.hide()
			}
			return DropCopy
		}).
		OnExternalDrop(DataFormatText, func(_ *Cx, _ ExternalDropEvent) bool { return true })
	hc, _, _ = newExtTestHeadless(t, root)

	if op := hc.DragExternalAt(20, 20, uint16(DataFormatText), uint8(DropCopy), true); DropOperation(op) != DropNone {
		t.Fatalf("op after Hide inside OnExternalDragOver = %v, want DropNone", DropOperation(op))
	}
	if hc.win.input.extDrag.active {
		t.Fatal("extDrag must stay inactive after Hide inside OnExternalDragOver")
	}
	id, _ := hc.win.pipeline.tree.lookupByID("zone")
	n := hc.win.pipeline.tree.arena.resolve(id)
	if n.flags&flagHasDragOver != 0 {
		t.Fatal("flagHasDragOver must be cleared after Hide inside OnExternalDragOver")
	}
}

func TestExternalDragOldTargetLeaveMutationCannotReachStaleNewTarget(t *testing.T) {
	t.Parallel()
	disableB := NewState(false)
	var bOverCalls int
	var hc *headlessCore

	root := Func(func(cx *Cx) Element {
		return Column(
			Div().ID("a").
				Style(NewStyle().Width(100).Height(50).Build()).
				OnExternalDragOver(func(_ *Cx, ev ExternalDropEvent) DropOperation {
					if ev.Leave {
						disableB.Set(true)
						hc.win.pipeline.executeFramePipeline(hc.app, true)
					}
					return DropCopy
				}).
				OnExternalDrop(DataFormatText, func(_ *Cx, _ ExternalDropEvent) bool { return true }),
			Div().ID("b").Disabled(disableB.Get(cx)).
				Style(NewStyle().Width(100).Height(50).Build()).
				OnExternalDragOver(func(_ *Cx, _ ExternalDropEvent) DropOperation {
					bOverCalls++
					return DropCopy
				}).
				OnExternalDrop(DataFormatText, func(_ *Cx, _ ExternalDropEvent) bool { return true }),
		)
	})
	hc, _, _ = newExtTestHeadless(t, root)

	if op := hc.DragExternalAt(20, 20, uint16(DataFormatText), uint8(DropCopy), true); DropOperation(op) != DropCopy {
		t.Fatalf("hover A op = %v, want DropCopy", DropOperation(op))
	}
	// Move to B: A's Leave disables B and commits a frame -> move must abort before entering stale B.
	if op := hc.DragExternalAt(20, 70, uint16(DataFormatText), uint8(DropCopy), true); DropOperation(op) != DropNone {
		t.Fatalf("hover B op after A Leave disabled B = %v, want DropNone", DropOperation(op))
	}
	if bOverCalls != 0 {
		t.Fatalf("stale target B OnExternalDragOver called %d times, want 0", bOverCalls)
	}
}

func TestExternalDropOnlyDivNotDroppedInPhase1(t *testing.T) {
	t.Parallel()
	var gotText string
	// Pure OnExternalDrop Div with no other pointer/click handlers must preserve interactCold.
	root := Div().
		Style(NewStyle().Width(100).Height(100).Build()).
		OnExternalDrop(DataFormatText, func(_ *Cx, ev ExternalDropEvent) bool {
			gotText = ev.Data.Text
			return true
		})
	hc, _, _ := newExtTestHeadless(t, root)
	n := hc.win.pipeline.tree.rootNode()
	if n == nil || n.cold == nil || n.cold.interact == nil || n.cold.interact.extDnd == nil {
		t.Fatal("external-drop-only Div lost extDnd during Phase 1 reconciliation")
	}
	op := hc.DropExternalAt(20, 20, DataPackage{Text: "hello", hasText: true}, uint8(DropCopy), true)
	if DropOperation(op) != DropCopy || gotText != "hello" {
		t.Fatalf("drop op=%v text=%q, want DropCopy, hello", DropOperation(op), gotText)
	}
}

func TestExternalDropTwoLayerMixedFilesPolicy(t *testing.T) {
	t.Parallel()
	var textOnlyDrops, mixedDrops int
	root := Column(
		// Target 1 accepts Text only -> Move allowed even when drag advertises Files|Text.
		Div().ID("textOnly").
			Style(NewStyle().Width(100).Height(50).Build()).
			OnExternalDragOver(func(_ *Cx, ev ExternalDropEvent) DropOperation {
				return ev.Allowed
			}).
			OnExternalDrop(DataFormatText, func(_ *Cx, _ ExternalDropEvent) bool {
				textOnlyDrops++
				return true
			}),
		// Target 2 accepts Text|Files -> Copy-only whenever Files matched or delivered.
		Div().ID("mixed").
			Style(NewStyle().Width(100).Height(50).Build()).
			OnExternalDragOver(func(_ *Cx, ev ExternalDropEvent) DropOperation {
				return ev.Allowed
			}).
			OnExternalDrop(DataFormatText|DataFormatFiles, func(_ *Cx, _ ExternalDropEvent) bool {
				mixedDrops++
				return true
			}),
	)
	hc, _, _ := newExtTestHeadless(t, root)

	// Layer 1 (hover): Text-only target permits DropMove when drag offers Files|Text.
	if op := hc.DragExternalAt(20, 20, uint16(DataFormatText|DataFormatFiles), uint8(DropMove), true); DropOperation(op) != DropMove {
		t.Fatalf("textOnly hover op = %v, want DropMove", DropOperation(op))
	}
	// Layer 2 (drop): Text-only target prunes Files (closing them) and still permits DropMove.
	prunedFile := &extSpyFile{name: "pruned.txt", path: "/tmp/pruned.txt"}
	if op := hc.DropExternalAt(20, 20, DataPackage{Text: "hi", hasText: true, Files: []FileHandle{prunedFile}}, uint8(DropMove), true); DropOperation(op) != DropMove {
		t.Fatalf("textOnly drop op = %v, want DropMove", DropOperation(op))
	}
	if textOnlyDrops != 1 || prunedFile.closeCalls.Load() != 1 {
		t.Fatalf("textOnlyDrops=%d prunedClosed=%d, want 1, 1", textOnlyDrops, prunedFile.closeCalls.Load())
	}

	// Layer 1 (hover): Mixed target with Files matched rejects DropMove-only source.
	if op := hc.DragExternalAt(20, 70, uint16(DataFormatText|DataFormatFiles), uint8(DropMove), true); DropOperation(op) != DropNone {
		t.Fatalf("mixed hover with Move-only + Files = %v, want DropNone", DropOperation(op))
	}
	// Layer 2 (drop): Mixed target receiving Text-only payload without Files permits DropMove.
	if op := hc.DropExternalAt(20, 70, DataPackage{Text: "only-text", hasText: true}, uint8(DropMove), true); DropOperation(op) != DropMove {
		t.Fatalf("mixed drop with Text-only payload = %v, want DropMove", DropOperation(op))
	}
	// Layer 2 (drop): Mixed target receiving Files payload rejects DropMove-only source and closes files.
	rejectedFile := &extSpyFile{name: "rej.txt", path: "/tmp/rej.txt"}
	if op := hc.DropExternalAt(20, 70, DataPackage{Text: "t", hasText: true, Files: []FileHandle{rejectedFile}}, uint8(DropMove), true); DropOperation(op) != DropNone {
		t.Fatalf("mixed drop with Move-only + Files = %v, want DropNone", DropOperation(op))
	}
	if mixedDrops != 1 || rejectedFile.closeCalls.Load() != 1 {
		t.Fatalf("mixedDrops=%d rejectedClosed=%d, want 1, 1", mixedDrops, rejectedFile.closeCalls.Load())
	}
}

func TestExternalDropPresenceAwareAllowedNone(t *testing.T) {
	t.Parallel()
	var dropCalls int
	root := Div().ID("zone").
		Style(NewStyle().Width(100).Height(100).Build()).
		OnExternalDrop(DataFormatText, func(_ *Cx, _ ExternalDropEvent) bool {
			dropCalls++
			return true
		})
	hc, _, _ := newExtTestHeadless(t, root)

	// AllowedSet=false + Allowed=0 defaults to DropCopy.
	if op := hc.DragExternalAt(20, 20, uint16(DataFormatText), 0, false); DropOperation(op) != DropCopy {
		t.Fatalf("AllowedSet=false hover op = %v, want DropCopy", DropOperation(op))
	}
	// AllowedSet=true + Allowed=DropNone explicitly rejects hover and drop.
	if op := hc.DragExternalAt(20, 20, uint16(DataFormatText), uint8(DropNone), true); DropOperation(op) != DropNone {
		t.Fatalf("AllowedSet=true, DropNone hover op = %v, want DropNone", DropOperation(op))
	}
	if op := hc.DropExternalAt(20, 20, DataPackage{Text: "x", hasText: true}, uint8(DropNone), true); DropOperation(op) != DropNone {
		t.Fatalf("AllowedSet=true, DropNone drop op = %v, want DropNone", DropOperation(op))
	}
	if dropCalls != 0 {
		t.Fatalf("dropCalls = %d, want 0", dropCalls)
	}
	// AllowedSet=false + Allowed=0 on Drop inherits active hover's allowed (DropMove).
	if op := hc.DragExternalAt(20, 20, uint16(DataFormatText), uint8(DropMove), true); DropOperation(op) != DropMove {
		t.Fatalf("hover Move op = %v, want DropMove", DropOperation(op))
	}
	if op := hc.DropExternalAt(20, 20, DataPackage{Text: "x", hasText: true}, 0, false); DropOperation(op) != DropMove {
		t.Fatalf("drop AllowedSet=false inherited op = %v, want DropMove", DropOperation(op))
	}
	if dropCalls != 1 {
		t.Fatalf("dropCalls = %d, want 1", dropCalls)
	}
}

func TestExternalDropPureStreamFileHandlesNotTreatedEmpty(t *testing.T) {
	t.Parallel()
	var gotCount int
	var gotFormats DataFormat
	root := Div().ID("zone").
		Style(NewStyle().Width(100).Height(100).Build()).
		OnExternalDrop(DataFormatFiles, func(_ *Cx, ev ExternalDropEvent) bool {
			gotCount = len(ev.Data.Files)
			gotFormats = ev.Formats
			_ = closeFilesWithPanicIsolation(ev.Data.Files)
			return true
		})
	hc, _, _ := newExtTestHeadless(t, root)

	// Pathless virtual stream handle (like Web File System Access) with empty ClipboardData.
	streamOnly := &extSpyFile{name: "virtual.bin", mime: "application/octet-stream", size: 42}
	op := hc.win.deliverExternalDrag(platform.ExternalDragEvent{
		Kind:        platform.ExternalDragDrop,
		X:           20,
		Y:           20,
		Formats:     platform.ClipboardFiles,
		Allowed:     platform.DragCopy,
		AllowedSet:  true,
		FileHandles: []platform.FileHandle{streamOnly},
	})
	if op != platform.DragCopy || gotCount != 1 || gotFormats != DataFormatFiles {
		t.Fatalf("stream-only drop op=%v count=%d formats=%v, want DragCopy, 1, Files", op, gotCount, gotFormats)
	}
	if streamOnly.closeCalls.Load() != 1 {
		t.Fatalf("streamOnly closeCalls = %d, want 1", streamOnly.closeCalls.Load())
	}
}

func TestExternalDropValidatesBeforeCloningAndDedupsPaths(t *testing.T) {
	t.Parallel()
	var gotFiles []FileHandle
	var gotImage image.Image
	root := Div().ID("zone").
		Style(NewStyle().Width(100).Height(100).Build()).
		OnExternalDrop(DataFormatFiles|DataFormatImage, func(_ *Cx, ev ExternalDropEvent) bool {
			gotFiles = ev.Data.Files
			gotImage = ev.Data.Image
			return true
		})
	hc, _, _ := newExtTestHeadless(t, root)

	// 1. Oversized ImageBytes fails ValidateReadableClipboardDataForFormats before cloning.
	oversized := make([]byte, platform.MaxClipboardImageBytes+1)
	streamH := &extSpyFile{name: "x.txt", path: "/tmp/x.txt"}
	if op := hc.win.deliverExternalDrag(platform.ExternalDragEvent{
		Kind:        platform.ExternalDragDrop,
		X:           20,
		Y:           20,
		Formats:     platform.ClipboardImage | platform.ClipboardFiles,
		Allowed:     platform.DragCopy,
		AllowedSet:  true,
		Data:        platform.ClipboardData{ImageBytes: oversized, ImageType: "image/png"},
		FileHandles: []platform.FileHandle{streamH},
	}); op != platform.DragNone {
		t.Fatalf("oversized image drop op = %v, want DragNone", op)
	}
	if streamH.closeCalls.Load() != 1 {
		t.Fatalf("stream handle not closed on validation rejection: %d", streamH.closeCalls.Load())
	}

	// 2. Duplicate cleaned paths across FileHandles and Data.Files are deduplicated (stream wins, dup closed).
	dupStream := &extSpyFile{name: "dup.txt", path: "/tmp/sub/../dup.txt"}
	dupStream2 := &extSpyFile{name: "dup2.txt", path: "/tmp/dup.txt"}
	op := hc.win.deliverExternalDrag(platform.ExternalDragEvent{
		Kind:        platform.ExternalDragDrop,
		X:           20,
		Y:           20,
		Formats:     platform.ClipboardFiles | platform.ClipboardImage,
		Allowed:     platform.DragCopy,
		AllowedSet:  true,
		Data:        platform.ClipboardData{Files: []string{"/tmp/dup.txt", "/tmp/other.txt"}, ImageBytes: makeTinyPNGBytes(t), ImageType: "image/png"},
		FileHandles: []platform.FileHandle{dupStream, dupStream2},
	})
	if op != platform.DragCopy {
		t.Fatalf("dedup drop op = %v, want DragCopy", op)
	}
	if len(gotFiles) != 2 || gotImage == nil {
		t.Fatalf("gotFiles=%d gotImage=%v, want 2 files + non-nil image", len(gotFiles), gotImage != nil)
	}
	if dupStream.closeCalls.Load() != 0 || dupStream2.closeCalls.Load() != 1 {
		t.Fatalf("dedup close counts: kept=%d pruned=%d, want 0, 1", dupStream.closeCalls.Load(), dupStream2.closeCalls.Load())
	}
	_ = closeFilesWithPanicIsolation(gotFiles)
}

func TestExternalDropPartitionAndSliceTamperSafety(t *testing.T) {
	t.Parallel()
	root := Div().ID("zone").
		Style(NewStyle().Width(100).Height(100).Build()).
		OnExternalDrop(DataFormatFiles|DataFormatURLs|DataFormatCustom, func(_ *Cx, ev ExternalDropEvent) bool {
			// Tamper with every mutable container in the delivered copy, then reject.
			if len(ev.Data.Files) > 0 {
				ev.Data.Files[0] = nil
			}
			if len(ev.Data.URLs) > 0 {
				ev.Data.URLs[0] = "tampered"
			}
			if b := ev.Data.Custom["app/x"]; len(b) > 0 {
				b[0] = 0xFF
			}
			return false
		})
	hc, _, _ := newExtTestHeadless(t, root)

	fileA := &extSpyFile{name: "tamper.txt", path: "/tmp/tamper.txt"}
	customBytes := []byte{1, 2, 3}
	op := hc.win.deliverExternalDrag(platform.ExternalDragEvent{
		Kind:        platform.ExternalDragDrop,
		X:           20,
		Y:           20,
		Formats:     platform.ClipboardFiles | platform.ClipboardURLs | platform.ClipboardCustom,
		Allowed:     platform.DragCopy,
		AllowedSet:  true,
		Data:        platform.ClipboardData{URLs: []string{"https://example.com"}, Custom: map[string][]byte{"app/x": customBytes}},
		FileHandles: []platform.FileHandle{fileA},
	})
	if op != platform.DragNone {
		t.Fatalf("rejected tampered drop op = %v, want DragNone", op)
	}
	if got := fileA.closeCalls.Load(); got != 1 {
		t.Fatalf("tampered rejected file close count = %d, want 1", got)
	}
	if customBytes[0] != 1 {
		t.Fatalf("caller custom slice mutated: %v", customBytes)
	}
}

func TestExternalDragBusyGateReusesAppSideEffectBusyPredicate(t *testing.T) {
	t.Parallel()
	var overCalls int
	root := Div().ID("zone").
		Style(NewStyle().Width(100).Height(100).Build()).
		OnExternalDragOver(func(_ *Cx, _ ExternalDropEvent) DropOperation {
			overCalls++
			return DropCopy
		}).
		OnExternalDrop(DataFormatText, func(_ *Cx, _ ExternalDropEvent) bool { return true })
	hc, _, _ := newExtTestHeadless(t, root)

	// Simulate another window producing a frame -> App.isEngineBusyForSideEffects() is true.
	otherWin := newHeadlessCore(corebridge.HeadlessConfig{
		App:    hc.app,
		Root:   Div().Style(NewStyle().Width(50).Height(50).Build()),
		Width:  100,
		Height: 100,
	})
	defer otherWin.Close()
	otherWin.win.pipeline.producingFrame = true
	defer func() { otherWin.win.pipeline.producingFrame = false }()

	if op := hc.DragExternalAt(20, 20, uint16(DataFormatText), uint8(DropCopy), true); DropOperation(op) != DropNone {
		t.Fatalf("move while sibling producingFrame = %v, want DropNone", DropOperation(op))
	}
	if overCalls != 0 {
		t.Fatalf("overCalls while busy = %d, want 0", overCalls)
	}
}

func TestExternalDragBusyDropRetiresHoverAndClearsFlag(t *testing.T) {
	t.Parallel()
	var leaveCalls int
	root := Div().ID("zone").
		Style(NewStyle().Width(100).Height(100).Build()).
		OnExternalDragOver(func(_ *Cx, ev ExternalDropEvent) DropOperation {
			if ev.Leave {
				leaveCalls++
			}
			return DropCopy
		}).
		OnExternalDrop(DataFormatFiles, func(_ *Cx, _ ExternalDropEvent) bool { return true })
	hc, _, _ := newExtTestHeadless(t, root)

	if op := hc.DragExternalAt(20, 20, uint16(DataFormatFiles), uint8(DropCopy), true); DropOperation(op) != DropCopy {
		t.Fatalf("hover op = %v, want DropCopy", DropOperation(op))
	}
	id, _ := hc.win.pipeline.tree.lookupByID("zone")
	if hc.win.pipeline.tree.arena.resolve(id).flags&flagHasDragOver == 0 {
		t.Fatal("expected flagHasDragOver set before busy drop")
	}

	// Mark window busy during Drop -> must retire hover, clear flag, close files, defer Leave.
	hc.win.pipeline.producingFrame = true
	busyFile := &extSpyFile{name: "busy.txt", path: "/tmp/busy.txt"}
	op := hc.win.deliverExternalDrag(platform.ExternalDragEvent{
		Kind:        platform.ExternalDragDrop,
		X:           20,
		Y:           20,
		Formats:     platform.ClipboardFiles,
		Allowed:     platform.DragCopy,
		AllowedSet:  true,
		FileHandles: []platform.FileHandle{busyFile},
	})
	hc.win.pipeline.producingFrame = false

	if op != platform.DragNone {
		t.Fatalf("busy drop op = %v, want DragNone", op)
	}
	if busyFile.closeCalls.Load() != 1 {
		t.Fatalf("busy drop file close count = %d, want 1", busyFile.closeCalls.Load())
	}
	if hc.win.input.extDrag.active || hc.win.pipeline.tree.arena.resolve(id).flags&flagHasDragOver != 0 {
		t.Fatal("busy drop must retire extDrag and clear flagHasDragOver immediately")
	}
	hc.Settle()
	if leaveCalls != 1 {
		t.Fatalf("deferred leaveCalls after busy drop = %d, want 1", leaveCalls)
	}
}

func TestExternalDragSurvivesWindowDeactivateButRetiresOnHideAndModal(t *testing.T) {
	t.Parallel()
	var leaveCalls, dropCalls int
	root := Div().ID("zone").
		Style(NewStyle().Width(100).Height(100).Build()).
		OnExternalDragOver(func(_ *Cx, ev ExternalDropEvent) DropOperation {
			if ev.Leave {
				leaveCalls++
			}
			return DropCopy
		}).
		OnExternalDrop(DataFormatText, func(_ *Cx, _ ExternalDropEvent) bool {
			dropCalls++
			return true
		})
	hc, _, _ := newExtTestHeadless(t, root)

	// 1. Deactivating window (background visible window) MUST NOT kill external drag!
	hc.win.setActive(false)
	if op := hc.DragExternalAt(20, 20, uint16(DataFormatText), uint8(DropCopy), true); DropOperation(op) != DropCopy {
		t.Fatalf("background visible window hover op = %v, want DropCopy", DropOperation(op))
	}
	// Re-deactivating while hovering must preserve extDrag.
	hc.win.setActive(true)
	hc.win.setActive(false)
	if !hc.win.input.extDrag.active {
		t.Fatal("setActive(false) retired active external drag")
	}
	if op := hc.DropExternalAt(20, 20, DataPackage{Text: "bg", hasText: true}, uint8(DropCopy), true); DropOperation(op) != DropCopy || dropCalls != 1 {
		t.Fatalf("background drop op=%v dropCalls=%d, want DropCopy, 1", DropOperation(op), dropCalls)
	}

	// 2. Hide MUST retire active external drag and notify Leave.
	hc.win.setActive(true)
	if op := hc.DragExternalAt(20, 20, uint16(DataFormatText), uint8(DropCopy), true); DropOperation(op) != DropCopy {
		t.Fatalf("hover before Hide op = %v, want DropCopy", DropOperation(op))
	}
	leavesBeforeHide := leaveCalls
	hc.win.hide()
	hc.Settle()
	if hc.win.input.extDrag.active || leaveCalls != leavesBeforeHide+1 {
		t.Fatalf("Hide retirement: active=%v leaveDelta=%d, want false, 1", hc.win.input.extDrag.active, leaveCalls-leavesBeforeHide)
	}

	// 3. Modal file panel MUST retire active external drag and notify Leave.
	hc.win.show()
	hc.Settle()
	if op := hc.DragExternalAt(20, 20, uint16(DataFormatText), uint8(DropCopy), true); DropOperation(op) != DropCopy {
		t.Fatalf("hover before modal op = %v, want DropCopy", DropOperation(op))
	}
	leavesBeforeModal := leaveCalls
	hc.HoldFileDialogs(true)
	hc.app.OpenFiles(context.Background(), OpenFileOptions{Parent: hc.win}, func([]FileHandle, error) {})
	hc.Settle()
	if hc.win.input.extDrag.active || leaveCalls != leavesBeforeModal+1 {
		t.Fatalf("modal retirement: active=%v leaveDelta=%d, want false, 1", hc.win.input.extDrag.active, leaveCalls-leavesBeforeModal)
	}
	hc.PendingFileDialogs()[0].CompleteNativeClose()
	hc.Settle()
}

func TestExternalDragRetireOnCommitAcceptShrinkAndExpansion(t *testing.T) {
	t.Parallel()
	acceptState := NewState(DataFormatText)
	withOver := NewState(true)
	var leaveCalls int

	root := Func(func(cx *Cx) Element {
		d := Div().ID("zone").
			Style(NewStyle().Width(100).Height(100).Build()).
			OnExternalDrop(acceptState.Get(cx), func(_ *Cx, _ ExternalDropEvent) bool { return true })
		if withOver.Get(cx) {
			d.OnExternalDragOver(func(_ *Cx, ev ExternalDropEvent) DropOperation {
				if ev.Leave {
					leaveCalls++
				}
				return DropMove
			})
		}
		return d
	})
	hc, _, _ := newExtTestHeadless(t, root)
	id, _ := hc.win.pipeline.tree.lookupByID("zone")

	// Hover with Text|Files and allowed=DropCopy|DropMove; accept=Text -> negotiatedOp=DropMove, flagHasDragOver=1.
	if op := hc.DragExternalAt(20, 20, uint16(DataFormatText|DataFormatFiles), uint8(DropCopy|DropMove), true); DropOperation(op) != DropMove {
		t.Fatalf("initial hover op = %v, want DropMove", DropOperation(op))
	}
	if hc.win.pipeline.tree.arena.resolve(id).flags&flagHasDragOver == 0 {
		t.Fatal("expected flagHasDragOver set")
	}

	// Expansion: accept grows to Text|Files -> Copy-only invalidates negotiated DropMove -> flagHasDragOver clears!
	acceptState.Set(DataFormatText | DataFormatFiles)
	hc.Frame()
	if !hc.win.input.extDrag.active || hc.win.input.extDrag.negotiatedOp != DropNone {
		t.Fatalf("after expansion: active=%v op=%v, want true, DropNone", hc.win.input.extDrag.active, hc.win.input.extDrag.negotiatedOp)
	}
	if hc.win.pipeline.tree.arena.resolve(id).flags&flagHasDragOver != 0 {
		t.Fatal("expected flagHasDragOver cleared when expansion constrained DropMove to DropNone")
	}

	// Removing onDragOver while active recomputes default negotiatedOp=DropCopy -> flagHasDragOver restores!
	withOver.Set(false)
	hc.Frame()
	if hc.win.input.extDrag.negotiatedOp != DropCopy || hc.win.pipeline.tree.arena.resolve(id).flags&flagHasDragOver == 0 {
		t.Fatalf("after removing onDragOver: op=%v flag=%v, want DropCopy, true",
			hc.win.input.extDrag.negotiatedOp, hc.win.pipeline.tree.arena.resolve(id).flags&flagHasDragOver != 0)
	}

	// Shrink to disjoint format (Image) -> retires hover on commit.
	acceptState.Set(DataFormatImage)
	hc.Frame()
	if hc.win.input.extDrag.active || hc.win.pipeline.tree.arena.resolve(id).flags&flagHasDragOver != 0 {
		t.Fatal("shrink to disjoint accept must retire extDrag and clear flagHasDragOver")
	}

	// Expansion on Move-only source (allowed=DropMove) from Text -> Text|Files makes newEffAllowed=DropNone -> retires & notifies Leave.
	acceptState.Set(DataFormatText)
	withOver.Set(true)
	hc.Frame()
	if op := hc.DragExternalAt(20, 20, uint16(DataFormatText|DataFormatFiles), uint8(DropMove), true); DropOperation(op) != DropMove {
		t.Fatalf("move-only hover op = %v, want DropMove", DropOperation(op))
	}
	acceptState.Set(DataFormatText | DataFormatFiles)
	hc.Settle()
	if hc.win.input.extDrag.active || leaveCalls != 1 {
		t.Fatalf("expansion to Copy-only on Move-only source: active=%v leaveCalls=%d, want false, 1", hc.win.input.extDrag.active, leaveCalls)
	}
}

func TestExternalDragSyncDragOverFlagSingleWriter(t *testing.T) {
	t.Parallel()
	reject := false
	dragOverStyle := NewStyle().Width(100).Height(100).
		Background(ColorSurface).
		DragOver(NewStyle().Background(ColorAccent).Cursor(CursorGrab).Build()).Build()
	root := Div().ID("zone").
		Style(dragOverStyle).
		OnExternalDragOver(func(_ *Cx, _ ExternalDropEvent) DropOperation {
			if reject {
				return DropNone
			}
			return DropCopy
		}).
		OnExternalDrop(DataFormatText, func(_ *Cx, _ ExternalDropEvent) bool { return true })
	hc, _, _ := newExtTestHeadless(t, root)
	id, _ := hc.win.pipeline.tree.lookupByID("zone")
	n := hc.win.pipeline.tree.arena.resolve(id)

	// Accept -> isDragOverFlagTarget true -> bit 28 set and dirtyStyle marked.
	hc.DragExternalAt(20, 20, uint16(DataFormatText), uint8(DropCopy), true)
	if !hc.win.input.isDragOverFlagTarget(id) || n.flags&flagHasDragOver == 0 {
		t.Fatal("expected flagHasDragOver set on accepted hover")
	}
	hc.Frame()
	if n.cold.dynStyle.lastStateFlags&flagHasDragOver == 0 {
		t.Fatalf("resolved dynStyle missing flagHasDragOver: %#x", n.cold.dynStyle.lastStateFlags)
	}

	// Reject on same target -> isDragOverFlagTarget false -> syncDragOverFlag clears bit 28.
	reject = true
	hc.DragExternalAt(25, 25, uint16(DataFormatText), uint8(DropCopy), true)
	if hc.win.input.isDragOverFlagTarget(id) || n.flags&flagHasDragOver != 0 {
		t.Fatal("expected flagHasDragOver cleared when onDragOver returns DropNone")
	}
}

func TestCursorFoldIncludesDragOverAndDisabledMask(t *testing.T) {
	t.Parallel()
	var singleRef, chainRef Ref
	s0 := NewStyle().Width(100).Height(60).Cursor(CursorDefault).
		Hover(NewStyle().Cursor(CursorPointer).Build()).
		Disabled(NewStyle().Cursor(CursorResizeEW).Build()).Build()
	s1 := NewStyle().
		Dragging(NewStyle().Cursor(CursorGrabbing).Build()).
		DragOver(NewStyle().Cursor(CursorGrab).Build()).Build()

	hc, _, _ := newExtTestHeadless(t, Column(
		Div().Ref(&singleRef).Style(NewStyle().Width(80).Height(40).
			Hover(NewStyle().Cursor(CursorPointer).Build()).
			Disabled(NewStyle().Cursor(CursorResizeNS).Build()).
			Dragging(NewStyle().Cursor(CursorGrabbing).Build()).
			DragOver(NewStyle().Cursor(CursorGrab).Build()).Build()),
		Div().Ref(&chainRef).Style(s0, s1),
	))

	tree := hc.win.pipeline.tree
	for _, target := range []*RenderNode{
		tree.arena.resolve(singleRef.NodeID()),
		tree.arena.resolve(chainRef.NodeID()),
	} {
		origFlags := target.flags
		// 1. DragOver has highest specificity over Dragging.
		target.flags = (origFlags &^ (flagHasHover | flagHasFocus | flagHasActive | flagHasDragging | flagHasDragOver | flagDisabled)) | flagHasDragging | flagHasDragOver
		gotC, hasC, _ := foldNodeCursorOnly(target, false, false, false)
		if !hasC || gotC != CursorGrab {
			t.Fatalf("DragOver over Dragging cursor = (%v,%v), want (CursorGrab,true)", gotC, hasC)
		}
		var ref resolvedStyle
		foldNodeCoreAndStates(target, computeCursorDesiredFlags(target, false, false, false), &ref)
		if ref.cursor != gotC {
			t.Fatalf("style cursor %v != cursor fold %v", ref.cursor, gotC)
		}
		// 2. effDisabled strips flagHasDragOver (via disabledStrippedStateFlags) while preserving flagHasDragging.
		desiredDis := computeCursorDesiredFlags(target, true, false, false)
		if desiredDis&flagHasDragOver != 0 {
			t.Fatalf("effDisabled must strip flagHasDragOver, got %#x", desiredDis)
		}
		if desiredDis&flagHasDragging == 0 {
			t.Fatalf("effDisabled must preserve flagHasDragging, got %#x", desiredDis)
		}
		gotDisC, _, _ := foldNodeCursorOnly(target, true, false, false)
		if gotDisC != CursorGrabbing {
			t.Fatalf("disabled+dragging+dragOver cursor = %v, want CursorGrabbing", gotDisC)
		}
		// 3. ctxHidden strips flagHasDragOver via transientPointerStateFlags.
		desiredHid := computeCursorDesiredFlags(target, false, true, false)
		if desiredHid&flagHasDragOver != 0 {
			t.Fatalf("ctxHidden must strip flagHasDragOver, got %#x", desiredHid)
		}
		target.flags = origFlags
	}
}

func TestExternalDropIncrementalOracle(t *testing.T) {
	t.Parallel()
	accept := NewState(DataFormatText)
	root := Func(func(cx *Cx) Element {
		return Div().ID("zone").
			Style(NewStyle().Width(100).Height(100).
				Background(ColorSurface).
				DragOver(NewStyle().Background(ColorAccent).Build()).Build()).
			OnExternalDrop(accept.Get(cx), func(_ *Cx, _ ExternalDropEvent) bool { return true }).
			OnExternalDragOver(func(_ *Cx, _ ExternalDropEvent) DropOperation { return DropCopy })
	})
	hc, errs, mu := newExtTestHeadless(t, root)
	hc.win.pipeline.verifyIncremental = true

	if op := hc.DragExternalAt(20, 20, uint16(DataFormatText), uint8(DropCopy), true); DropOperation(op) != DropCopy {
		t.Fatalf("hover op = %v, want DropCopy", DropOperation(op))
	}
	hc.Frame()
	accept.Set(DataFormatText | DataFormatFiles)
	hc.Frame()
	hc.LeaveExternalDrag()
	hc.Frame()
	mu.Lock()
	gotErrs := append([]error(nil), (*errs)...)
	mu.Unlock()
	if len(gotErrs) != 0 {
		t.Fatalf("unexpected incremental oracle errors: %v", gotErrs)
	}
}
