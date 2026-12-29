package core

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"io"
	"strconv"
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
	pathCalls  atomic.Int32
	onPath     func(call int32) string
	closeErr   error
	panicMsg   string
	blockRead  chan struct{}
}

func (f *extSpyFile) Name() string     { return f.name }
func (f *extSpyFile) MIMEType() string { return f.mime }
func (f *extSpyFile) Size() int64      { return f.size }
func (f *extSpyFile) Path() string {
	n := f.pathCalls.Add(1)
	if f.onPath != nil {
		return f.onPath(n)
	}
	return f.path
}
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
	// Layer 2 (drop): Mixed target negotiating Text Move permits Text-only DropMove.
	if op := hc.DragExternalAt(20, 70, uint16(DataFormatText), uint8(DropMove), true); DropOperation(op) != DropMove {
		t.Fatalf("mixed hover with Move-only + Text = %v, want DropMove", DropOperation(op))
	}
	if op := hc.DropExternalAt(20, 70, DataPackage{Text: "only-text", hasText: true}, uint8(DropMove), true); DropOperation(op) != DropMove {
		t.Fatalf("mixed drop with Text-only payload = %v, want DropMove", DropOperation(op))
	}
	// Layer 2 (drop): Even after Text Move hover, Files payload rejects DropMove-only source and closes files.
	if op := hc.DragExternalAt(20, 70, uint16(DataFormatText), uint8(DropMove), true); DropOperation(op) != DropMove {
		t.Fatalf("mixed hover #2 with Move-only + Text = %v, want DropMove", DropOperation(op))
	}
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
	accept := NewState(DataFormatText)
	withOver := NewState(false)
	root := Func(func(cx *Cx) Element {
		zone := Div().ID("zone").
			Style(NewStyle().Width(100).Height(100).Build()).
			OnExternalDrop(accept.Get(cx), func(_ *Cx, _ ExternalDropEvent) bool {
				dropCalls++
				return true
			})
		if withOver.Get(cx) {
			zone = zone.OnExternalDragOver(func(_ *Cx, ev ExternalDropEvent) DropOperation {
				return ev.Allowed
			})
		}
		return zone
	})
	hc, _, _ := newExtTestHeadless(t, root)

	if op := hc.DragExternalAt(20, 20, uint16(DataFormatText), 0, false); DropOperation(op) != DropCopy {
		t.Fatalf("AllowedSet=false hover op = %v, want DropCopy", DropOperation(op))
	}
	if op := hc.DragExternalAt(20, 20, uint16(DataFormatText), uint8(DropNone), true); DropOperation(op) != DropNone {
		t.Fatalf("AllowedSet=true, DropNone hover op = %v, want DropNone", DropOperation(op))
	}
	if op := hc.DropExternalAt(20, 20, DataPackage{Text: "x", hasText: true}, uint8(DropNone), true); DropOperation(op) != DropNone {
		t.Fatalf("AllowedSet=true, DropNone drop op = %v, want DropNone", DropOperation(op))
	}
	if op := hc.DragExternalAt(20, 20, uint16(DataFormatText), uint8(DropMove), true); DropOperation(op) != DropNone {
		t.Fatalf("no-OnExternalDragOver Move hover op = %v, want DropNone", DropOperation(op))
	}
	if op := hc.DropExternalAt(20, 20, DataPackage{Text: "x", hasText: true}, 0, false); DropOperation(op) != DropNone {
		t.Fatalf("no-OnExternalDragOver inherited Move drop op = %v, want DropNone", DropOperation(op))
	}
	if op := hc.DropExternalAt(20, 20, DataPackage{Text: "x", hasText: true}, uint8(DropMove), true); DropOperation(op) != DropNone {
		t.Fatalf("no-OnExternalDragOver direct Move drop op = %v, want DropNone", DropOperation(op))
	}
	if op := hc.DragExternalAt(20, 20, uint16(DataFormatText), uint8(DropLink), true); DropOperation(op) != DropNone {
		t.Fatalf("no-OnExternalDragOver Link hover op = %v, want DropNone", DropOperation(op))
	}
	if op := hc.DropExternalAt(20, 20, DataPackage{Text: "x", hasText: true}, uint8(DropLink), true); DropOperation(op) != DropNone {
		t.Fatalf("no-OnExternalDragOver Link drop op = %v, want DropNone", DropOperation(op))
	}
	if dropCalls != 0 {
		t.Fatalf("dropCalls after rejected ops = %d, want 0", dropCalls)
	}

	if op := hc.DragExternalAt(20, 20, uint16(DataFormatText|DataFormatHTML), uint8(DropCopy|DropMove), true); DropOperation(op) != DropCopy {
		t.Fatalf("no-OnExternalDragOver Copy|Move hover op = %v, want DropCopy", DropOperation(op))
	}
	accept.Set(DataFormatText | DataFormatHTML)
	hc.Frame()
	if hc.win.input.extDrag.matchedFormats != DataFormatText|DataFormatHTML || hc.win.input.extDrag.negotiatedOp != DropCopy {
		t.Fatalf("commit accept change without onDragOver matched=%v negotiatedOp=%v, want Text|HTML, DropCopy", hc.win.input.extDrag.matchedFormats, hc.win.input.extDrag.negotiatedOp)
	}
	if op := hc.DropExternalAt(20, 20, DataPackage{Text: "x", hasText: true}, uint8(DropCopy|DropMove), true); DropOperation(op) != DropCopy {
		t.Fatalf("no-OnExternalDragOver Copy|Move drop op = %v, want DropCopy", DropOperation(op))
	}
	if dropCalls != 1 {
		t.Fatalf("dropCalls after Copy|Move = %d, want 1", dropCalls)
	}

	if op := hc.DropExternalAt(20, 20, DataPackage{Text: "x", hasText: true}, 0, false); DropOperation(op) != DropCopy {
		t.Fatalf("no-OnExternalDragOver direct AllowedSet=false drop op = %v, want DropCopy", DropOperation(op))
	}
	if dropCalls != 2 {
		t.Fatalf("dropCalls after AllowedSet=false drop = %d, want 2", dropCalls)
	}

	withOver.Set(true)
	hc.Frame()
	if op := hc.DragExternalAt(20, 20, uint16(DataFormatText), uint8(DropMove), true); DropOperation(op) != DropMove {
		t.Fatalf("with OnExternalDragOver Move hover op = %v, want DropMove", DropOperation(op))
	}
	withOver.Set(false)
	hc.Frame()
	if hc.win.input.extDrag.negotiatedOp != DropNone {
		t.Fatalf("removing OnExternalDragOver under Move-only negotiatedOp = %v, want DropNone", hc.win.input.extDrag.negotiatedOp)
	}
	zone := findNodeByID(hc.win.pipeline.tree.rootNode(), "zone")
	if zone == nil || zone.flags&flagHasDragOver != 0 {
		t.Fatal("removing OnExternalDragOver under Move-only did not clear flagHasDragOver")
	}
	hc.LeaveExternalDrag()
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
	// P1-4: removing OnExternalDragOver also enqueues an offline Leave: true to the old handler.
	withOver.Set(false)
	hc.Settle()
	if hc.win.input.extDrag.negotiatedOp != DropCopy || hc.win.pipeline.tree.arena.resolve(id).flags&flagHasDragOver == 0 {
		t.Fatalf("after removing onDragOver: op=%v flag=%v, want DropCopy, true",
			hc.win.input.extDrag.negotiatedOp, hc.win.pipeline.tree.arena.resolve(id).flags&flagHasDragOver != 0)
	}
	if leaveCalls != 1 {
		t.Fatalf("removing onDragOver leaveCalls = %d, want 1", leaveCalls)
	}

	// Re-arm withOver and simultaneously change accept (newMatched changes) + remove onDragOver.
	withOver.Set(true)
	acceptState.Set(DataFormatText)
	hc.Settle()
	if op := hc.DragExternalAt(20, 20, uint16(DataFormatText|DataFormatHTML), uint8(DropCopy|DropMove), true); DropOperation(op) != DropMove {
		t.Fatalf("re-hover op = %v, want DropMove", DropOperation(op))
	}
	acceptState.Set(DataFormatText | DataFormatHTML)
	withOver.Set(false)
	hc.Settle()
	if !hc.win.input.extDrag.active || hc.win.input.extDrag.negotiatedOp != DropCopy || leaveCalls != 2 {
		t.Fatalf("simultaneous accept change + remove onDragOver: active=%v op=%v leaveCalls=%d, want true, DropCopy, 2",
			hc.win.input.extDrag.active, hc.win.input.extDrag.negotiatedOp, leaveCalls)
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
	if hc.win.input.extDrag.active || leaveCalls != 3 {
		t.Fatalf("expansion to Copy-only on Move-only source: active=%v leaveCalls=%d, want false, 3", hc.win.input.extDrag.active, leaveCalls)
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
		gotC, hasC, _ := foldNodeCursorOnly(target, false, false, 0, false)
		if !hasC || gotC != CursorGrab {
			t.Fatalf("DragOver over Dragging cursor = (%v,%v), want (CursorGrab,true)", gotC, hasC)
		}
		var ref resolvedStyle
		foldNodeCoreAndStates(target, computeCursorDesiredFlags(target, false, false, 0, false), &ref)
		if ref.cursor != gotC {
			t.Fatalf("style cursor %v != cursor fold %v", ref.cursor, gotC)
		}
		// 2. effDisabled strips flagHasDragOver (via disabledStrippedStateFlags) while preserving flagHasDragging.
		desiredDis := computeCursorDesiredFlags(target, true, false, 0, false)
		if desiredDis&flagHasDragOver != 0 {
			t.Fatalf("effDisabled must strip flagHasDragOver, got %#x", desiredDis)
		}
		if desiredDis&flagHasDragging == 0 {
			t.Fatalf("effDisabled must preserve flagHasDragging, got %#x", desiredDis)
		}
		gotDisC, _, _ := foldNodeCursorOnly(target, true, false, 0, false)
		if gotDisC != CursorGrabbing {
			t.Fatalf("disabled+dragging+dragOver cursor = %v, want CursorGrabbing", gotDisC)
		}
		// 3. ctxHidden strips flagHasDragOver via transientPointerStateFlags.
		desiredHid := computeCursorDesiredFlags(target, false, true, 0, false)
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

func TestExternalDropEventFormatsAndAllowedContract(t *testing.T) {
	t.Parallel()
	var textHoverEvs, textLeaveEvs []ExternalDropEvent
	var textDropEv ExternalDropEvent
	var mixedHoverEvs []ExternalDropEvent
	var mixedDropEv ExternalDropEvent
	mixedReturn := DropCopy | DropMove

	root := Column(
		Div().ID("textOnly").
			Style(NewStyle().Width(100).Height(50).Build()).
			OnExternalDragOver(func(_ *Cx, ev ExternalDropEvent) DropOperation {
				if ev.Leave {
					textLeaveEvs = append(textLeaveEvs, ev)
					return DropNone
				}
				textHoverEvs = append(textHoverEvs, ev)
				return DropMove
			}).
			OnExternalDrop(DataFormatText, func(_ *Cx, ev ExternalDropEvent) bool {
				textDropEv = ev
				return true
			}),
		Div().ID("mixed").
			Style(NewStyle().Width(100).Height(50).Build()).
			OnExternalDragOver(func(_ *Cx, ev ExternalDropEvent) DropOperation {
				if !ev.Leave {
					mixedHoverEvs = append(mixedHoverEvs, ev)
				}
				return mixedReturn
			}).
			OnExternalDrop(DataFormatText|DataFormatFiles, func(_ *Cx, ev ExternalDropEvent) bool {
				mixedDropEv = ev
				_ = closeFilesWithPanicIsolation(ev.Data.Files)
				return true
			}),
	)
	hc, _, _ := newExtTestHeadless(t, root)

	offered := DataFormatText | DataFormatFiles
	permitted := DropCopy | DropMove
	if op := hc.DragExternalAt(20, 20, uint16(offered), uint8(permitted), true); DropOperation(op) != DropMove {
		t.Fatalf("textOnly hover op = %v, want DropMove", DropOperation(op))
	}
	hc.LeaveExternalDrag()
	if len(textHoverEvs) != 1 || textHoverEvs[0].Formats != offered || textHoverEvs[0].Allowed != permitted {
		t.Fatalf("textOnly hover event = %+v, want Formats=%v Allowed=%v", textHoverEvs, offered, permitted)
	}
	if len(textLeaveEvs) != 1 || textLeaveEvs[0].Formats != offered || textLeaveEvs[0].Allowed != permitted || !textLeaveEvs[0].Leave {
		t.Fatalf("textOnly leave event = %+v, want Formats=%v Allowed=%v Leave=true", textLeaveEvs, offered, permitted)
	}

	if op := hc.DragExternalAt(20, 20, uint16(offered), uint8(permitted), true); DropOperation(op) != DropMove {
		t.Fatalf("textOnly re-hover op = %v, want DropMove", DropOperation(op))
	}
	prunedFile := &extSpyFile{name: "pruned.txt", path: "/tmp/pruned.txt"}
	if op := hc.DropExternalAt(20, 20, DataPackage{Text: "hello", hasText: true, Files: []FileHandle{prunedFile}}, uint8(permitted), true); DropOperation(op) != DropMove {
		t.Fatalf("textOnly drop op = %v, want DropMove", DropOperation(op))
	}
	if textDropEv.Formats != DataFormatText || textDropEv.Allowed != permitted || textDropEv.Operation != DropMove || textDropEv.Data.Text != "hello" || len(textDropEv.Data.Files) != 0 {
		t.Fatalf("textOnly drop event = %+v, want Formats=Text Allowed=Copy|Move Op=Move", textDropEv)
	}
	if prunedFile.closeCalls.Load() != 1 {
		t.Fatalf("pruned file closeCalls = %d, want 1", prunedFile.closeCalls.Load())
	}

	mixedReturn = DropMove
	if op := hc.DragExternalAt(20, 70, uint16(offered), uint8(permitted), true); DropOperation(op) != DropNone {
		t.Fatalf("mixed hover returning DropMove with Files offered = %v, want DropNone", DropOperation(op))
	}
	mixedReturn = DropCopy | DropMove
	if op := hc.DragExternalAt(20, 70, uint16(offered), uint8(permitted), true); DropOperation(op) != DropCopy {
		t.Fatalf("mixed hover returning Copy|Move with Files offered = %v, want DropCopy", DropOperation(op))
	}
	if len(mixedHoverEvs) != 2 || mixedHoverEvs[0].Formats != offered || mixedHoverEvs[0].Allowed != permitted {
		t.Fatalf("mixed hover events = %+v, want Formats=%v Allowed=%v", mixedHoverEvs, offered, permitted)
	}
	keptFile := &extSpyFile{name: "kept.txt", path: "/tmp/kept.txt"}
	if op := hc.DropExternalAt(20, 70, DataPackage{Text: "both", hasText: true, Files: []FileHandle{keptFile}}, uint8(permitted), true); DropOperation(op) != DropCopy {
		t.Fatalf("mixed drop op = %v, want DropCopy", DropOperation(op))
	}
	if mixedDropEv.Formats != offered || mixedDropEv.Allowed != permitted || mixedDropEv.Operation != DropCopy {
		t.Fatalf("mixed drop event = %+v, want Formats=%v Allowed=%v Op=Copy", mixedDropEv, offered, permitted)
	}
}

func TestExternalDropRejectedPostDispatchFlushesLeaveAndCursorImmediately(t *testing.T) {
	t.Parallel()
	var leaveCalls int
	rootWithOver := Div().ID("zone").
		Style(NewStyle().Width(100).Height(100).Build()).
		OnExternalDragOver(func(_ *Cx, ev ExternalDropEvent) DropOperation {
			if ev.Leave {
				leaveCalls++
				return DropNone
			}
			return DropCopy
		}).
		OnExternalDrop(DataFormatText, func(_ *Cx, _ ExternalDropEvent) bool {
			return true
		})
	hcOver, _, _ := newExtTestHeadless(t, rootWithOver)
	if op := hcOver.DragExternalAt(20, 20, uint16(DataFormatText), uint8(DropCopy), true); DropOperation(op) != DropCopy {
		t.Fatalf("hover op = %v, want DropCopy", DropOperation(op))
	}
	if op := hcOver.DropExternalAt(20, 20, DataPackage{Text: "x", hasText: true}, uint8(DropNone), true); DropOperation(op) != DropNone {
		t.Fatalf("rejected drop op = %v, want DropNone", DropOperation(op))
	}
	if leaveCalls != 1 || hcOver.win.pipeline.lifecycle.hasPostEvents() {
		t.Fatalf("post-rejected drop: leaveCalls=%d hasPostEvents=%v, want 1, false",
			leaveCalls, hcOver.win.pipeline.lifecycle.hasPostEvents())
	}

	if op := hcOver.DragExternalAt(20, 20, uint16(DataFormatText), uint8(DropCopy), true); DropOperation(op) != DropCopy {
		t.Fatalf("hover #2 op = %v, want DropCopy", DropOperation(op))
	}
	hcOver.win.pipeline.enqueuePostEvent(func() {
		hcOver.win.hide()
	})
	if op := hcOver.DropExternalAt(20, 20, DataPackage{Text: "x", hasText: true}, uint8(DropCopy), true); DropOperation(op) != DropNone {
		t.Fatalf("drop aborted in beginExternalDragDispatch op = %v, want DropNone", DropOperation(op))
	}
	if leaveCalls != 2 || hcOver.win.pipeline.lifecycle.hasPostEvents() || hcOver.win.cursor.dirty || hcOver.win.cursor.committed != CursorDefault {
		t.Fatalf("beginExternalDragDispatch early-exit: leaveCalls=%d hasPost=%v dirty=%v committed=%v",
			leaveCalls, hcOver.win.pipeline.lifecycle.hasPostEvents(), hcOver.win.cursor.dirty, hcOver.win.cursor.committed)
	}

	rootCursorOnly := Div().ID("cursorZone").
		Style(NewStyle().Width(100).Height(100).
			DragOver(NewStyle().Cursor(CursorGrab).Build()).Build()).
		OnExternalDrop(DataFormatText, func(_ *Cx, _ ExternalDropEvent) bool {
			return true
		})
	hcCursor, _, _ := newExtTestHeadless(t, rootCursorOnly)
	hcCursor.win.sendPointer(PointerEvent{
		Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID,
		Primary: true, Position: Point{X: 20, Y: 20},
	})
	if op := hcCursor.DragExternalAt(20, 20, uint16(DataFormatText), uint8(DropCopy), true); DropOperation(op) != DropCopy {
		t.Fatalf("cursorOnly hover op = %v, want DropCopy", DropOperation(op))
	}
	hcCursor.Frame()
	if hcCursor.win.cursor.committed != CursorGrab {
		t.Fatalf("cursor during DragOver = %v, want CursorGrab", hcCursor.win.cursor.committed)
	}
	if op := hcCursor.DropExternalAt(20, 20, DataPackage{Text: "x", hasText: true}, uint8(DropNone), true); DropOperation(op) != DropNone {
		t.Fatalf("cursorOnly rejected drop op = %v, want DropNone", DropOperation(op))
	}
	if hcCursor.win.cursor.dirty || hcCursor.win.cursor.committed != CursorDefault {
		t.Fatalf("cursor after rejected drop: dirty=%v committed=%v, want false, CursorDefault",
			hcCursor.win.cursor.dirty, hcCursor.win.cursor.committed)
	}
}

func TestExternalDragOverSetActiveFalseSurvivesAndDeliversDrop(t *testing.T) {
	t.Parallel()
	var winRef *Window
	var dropCount int
	var gotText string
	var deactivateOnce bool
	root := Div().ID("zone").
		Style(NewStyle().Width(100).Height(100).Build()).
		OnExternalDragOver(func(_ *Cx, ev ExternalDropEvent) DropOperation {
			if !ev.Leave && !deactivateOnce {
				deactivateOnce = true
				winRef.setActive(false)
			}
			return DropCopy
		}).
		OnExternalDrop(DataFormatText, func(_ *Cx, ev ExternalDropEvent) bool {
			dropCount++
			gotText = ev.Data.Text
			return true
		})
	hc, _, _ := newExtTestHeadless(t, root)
	winRef = hc.win

	if op := hc.DragExternalAt(20, 20, uint16(DataFormatText), uint8(DropCopy), true); DropOperation(op) != DropCopy {
		t.Fatalf("hover after setActive(false) = %v, want DropCopy", DropOperation(op))
	}
	if !hc.win.input.extDrag.active {
		t.Fatal("expected extDrag to remain active after setActive(false) in OnExternalDragOver")
	}
	if op := hc.DropExternalAt(20, 20, DataPackage{Text: "inactive-ok", hasText: true}, uint8(DropCopy), true); DropOperation(op) != DropCopy {
		t.Fatalf("drop on inactive window = %v, want DropCopy", DropOperation(op))
	}
	if dropCount != 1 || gotText != "inactive-ok" {
		t.Fatalf("dropCount=%d gotText=%q, want 1, inactive-ok", dropCount, gotText)
	}

	var leaveNotifyCalls, leaveSilentCalls int
	var mode string
	var hc2 *headlessCore
	root2 := Div().ID("zone2").
		Style(NewStyle().Width(100).Height(100).Build()).
		OnExternalDragOver(func(_ *Cx, ev ExternalDropEvent) DropOperation {
			if ev.Leave {
				if mode == "notify" {
					leaveNotifyCalls++
				} else {
					leaveSilentCalls++
				}
				return DropNone
			}
			switch mode {
			case "notify":
				node := findNodeByID(hc2.win.pipeline.tree.rootNode(), "zone2")
				node.flags |= flagDisabled
			case "silent":
				hc2.app.postMu.Lock()
				hc2.app.lifeState = appClosing
				hc2.app.postMu.Unlock()
			}
			return DropCopy
		}).
		OnExternalDrop(DataFormatText, func(_ *Cx, _ ExternalDropEvent) bool { return true })
	hc2, _, _ = newExtTestHeadless(t, root2)

	mode = "notify"
	if op := hc2.DragExternalAt(20, 20, uint16(DataFormatText), uint8(DropCopy), true); DropOperation(op) != DropNone {
		t.Fatalf("invalidated hover op = %v, want DropNone", DropOperation(op))
	}
	if leaveNotifyCalls != 1 {
		t.Fatalf("leaveNotifyCalls = %d, want 1", leaveNotifyCalls)
	}
	node2 := findNodeByID(hc2.win.pipeline.tree.rootNode(), "zone2")
	node2.flags &^= flagDisabled

	mode = "silent"
	if op := hc2.DragExternalAt(20, 20, uint16(DataFormatText), uint8(DropCopy), true); DropOperation(op) != DropNone {
		t.Fatalf("appClosing hover op = %v, want DropNone", DropOperation(op))
	}
	hc2.app.postMu.Lock()
	hc2.app.lifeState = appAlive
	hc2.app.postMu.Unlock()
	if leaveSilentCalls != 0 {
		t.Fatalf("leaveSilentCalls = %d, want 0", leaveSilentCalls)
	}
}

func TestExternalDragCommitRetireUsesFrozenSnapshotOnUnmountHideAndHandlerSwap(t *testing.T) {
	t.Parallel()
	mounted := NewState(true)
	var unmountLeaves []ExternalDropEvent
	var unmountOffline bool
	rootUnmount := Func(func(cx *Cx) Element {
		if !mounted.Get(cx) {
			return Div().Style(NewStyle().Width(100).Height(100).Build())
		}
		return Div().ID("zone").Key("zone").
			Style(NewStyle().Width(80).Height(60).Build()).
			OnExternalDragOver(func(cx *Cx, ev ExternalDropEvent) DropOperation {
				if ev.Leave {
					unmountLeaves = append(unmountLeaves, ev)
					unmountOffline = cx.offline != nil
					return DropNone
				}
				return DropCopy
			}).
			OnExternalDrop(DataFormatText, func(_ *Cx, _ ExternalDropEvent) bool { return true })
	})
	hcA, _, _ := newExtTestHeadless(t, rootUnmount)
	if op := hcA.DragExternalAt(25, 15, uint16(DataFormatText|DataFormatFiles), uint8(DropCopy|DropMove), true); DropOperation(op) != DropCopy {
		t.Fatalf("unmount hover op = %v, want DropCopy", DropOperation(op))
	}
	mounted.Set(false)
	hcA.Frame()
	if len(unmountLeaves) != 1 || !unmountOffline || unmountLeaves[0].TargetSize != (Size{Width: 80, Height: 60}) ||
		unmountLeaves[0].Formats != (DataFormatText|DataFormatFiles) || unmountLeaves[0].Allowed != (DropCopy|DropMove) {
		t.Fatalf("unmount frozen leave = (%+v, offline=%v)", unmountLeaves, unmountOffline)
	}

	hidden := NewState(false)
	var hideLeaves []ExternalDropEvent
	var hideOffline bool
	rootHide := Func(func(cx *Cx) Element {
		return Div().ID("zone").Key("zone").
			Style(NewStyle().Width(90).Height(50).Hidden(hidden.Get(cx)).Build()).
			OnExternalDragOver(func(cx *Cx, ev ExternalDropEvent) DropOperation {
				if ev.Leave {
					hideLeaves = append(hideLeaves, ev)
					hideOffline = cx.offline != nil
					return DropNone
				}
				return DropCopy
			}).
			OnExternalDrop(DataFormatText, func(_ *Cx, _ ExternalDropEvent) bool { return true })
	})
	hcB, _, _ := newExtTestHeadless(t, rootHide)
	if op := hcB.DragExternalAt(20, 10, uint16(DataFormatText), uint8(DropCopy), true); DropOperation(op) != DropCopy {
		t.Fatalf("hide hover op = %v, want DropCopy", DropOperation(op))
	}
	hidden.Set(true)
	hcB.Frame()
	if len(hideLeaves) != 1 || !hideOffline || hideLeaves[0].TargetSize != (Size{Width: 90, Height: 50}) {
		t.Fatalf("hide frozen leave = (%+v, offline=%v), want 1 offline leave with 90x50", hideLeaves, hideOffline)
	}

	swapped := NewState(false)
	var oldLeaves, newCalls int
	var oldOffline bool
	rootSwap := Func(func(cx *Cx) Element {
		if !swapped.Get(cx) {
			return Div().ID("zone").Key("zone").
				Style(NewStyle().Width(100).Height(100).Build()).
				OnExternalDragOver(func(cx *Cx, ev ExternalDropEvent) DropOperation {
					if ev.Leave {
						oldLeaves++
						oldOffline = cx.offline != nil
						return DropNone
					}
					return DropCopy
				}).
				OnExternalDrop(DataFormatText, func(_ *Cx, _ ExternalDropEvent) bool { return true })
		}
		return Div().ID("zone").Key("zone").
			Style(NewStyle().Width(100).Height(100).Build()).
			OnExternalDragOver(func(_ *Cx, _ ExternalDropEvent) DropOperation {
				newCalls++
				return DropNone
			}).
			OnExternalDrop(DataFormatImage, func(_ *Cx, _ ExternalDropEvent) bool { return true })
	})
	hcC, _, _ := newExtTestHeadless(t, rootSwap)
	if op := hcC.DragExternalAt(20, 20, uint16(DataFormatText), uint8(DropCopy), true); DropOperation(op) != DropCopy {
		t.Fatalf("swap hover op = %v, want DropCopy", DropOperation(op))
	}
	swapped.Set(true)
	hcC.Frame()
	if oldLeaves != 1 || !oldOffline || newCalls != 0 {
		t.Fatalf("swap frozen leave: oldLeaves=%d oldOffline=%v newCalls=%d, want 1, true, 0",
			oldLeaves, oldOffline, newCalls)
	}
}

type oversizedTestImage struct {
	bounds image.Rectangle
}

func (o oversizedTestImage) ColorModel() color.Model { return color.RGBAModel }
func (o oversizedTestImage) Bounds() image.Rectangle { return o.bounds }
func (o oversizedTestImage) At(_, _ int) color.Color { return color.RGBA{A: 255} }

func TestHeadlessDropExternalAtImageEncodeValidInvalidAndUnaccepted(t *testing.T) {
	t.Parallel()
	var imgLeaves, imgDrops, textDrops int
	var gotImgSize image.Point
	var gotText string
	root := Column(
		Div().ID("imgZone").
			Style(NewStyle().Width(100).Height(50).Build()).
			OnExternalDragOver(func(_ *Cx, ev ExternalDropEvent) DropOperation {
				if ev.Leave {
					imgLeaves++
					return DropNone
				}
				return DropCopy
			}).
			OnExternalDrop(DataFormatImage, func(_ *Cx, ev ExternalDropEvent) bool {
				imgDrops++
				if ev.Data.Image != nil {
					gotImgSize = ev.Data.Image.Bounds().Size()
				}
				return true
			}),
		Div().ID("textZone").
			Style(NewStyle().Width(100).Height(50).Build()).
			OnExternalDrop(DataFormatText, func(_ *Cx, ev ExternalDropEvent) bool {
				textDrops++
				gotText = ev.Data.Text
				return true
			}),
	)
	hc, _, _ := newExtTestHeadless(t, root)

	validImg := image.NewRGBA(image.Rect(0, 0, 2, 3))
	validImg.SetRGBA(0, 0, color.RGBA{R: 255, A: 255})
	if op := hc.DropExternalAt(20, 20, DataPackage{Image: validImg}, uint8(DropCopy), true); DropOperation(op) != DropCopy {
		t.Fatalf("valid image DropExternalAt op = %v, want DropCopy", DropOperation(op))
	}
	if imgDrops != 1 || gotImgSize != image.Pt(2, 3) {
		t.Fatalf("valid image drop: imgDrops=%d size=%v, want 1, (2,3)", imgDrops, gotImgSize)
	}

	emptyImg := image.NewRGBA(image.Rect(0, 0, 0, 0))
	if op := hc.DragExternalAt(20, 20, uint16(DataFormatImage), uint8(DropCopy), true); DropOperation(op) != DropCopy {
		t.Fatalf("hover before invalid image op = %v, want DropCopy", DropOperation(op))
	}
	if op := hc.DropExternalAt(20, 20, DataPackage{Image: emptyImg}, uint8(DropCopy), true); DropOperation(op) != DropNone {
		t.Fatalf("invalid image on imgZone op = %v, want DropNone", DropOperation(op))
	}
	if imgDrops != 1 || imgLeaves != 1 || hc.win.input.extDrag.active {
		t.Fatalf("invalid image did not retire hover: imgDrops=%d imgLeaves=%d active=%v",
			imgDrops, imgLeaves, hc.win.input.extDrag.active)
	}

	hugeImg := oversizedTestImage{bounds: image.Rect(0, 0, maxPackageImageDim+1, 1)}
	if op := hc.DragExternalAt(20, 20, uint16(DataFormatImage), uint8(DropCopy), true); DropOperation(op) != DropCopy {
		t.Fatalf("hover before oversized image op = %v, want DropCopy", DropOperation(op))
	}
	if op := hc.DropExternalAt(20, 20, DataPackage{Image: hugeImg}, uint8(DropCopy), true); DropOperation(op) != DropNone {
		t.Fatalf("oversized image on imgZone op = %v, want DropNone", DropOperation(op))
	}
	if imgDrops != 1 || imgLeaves != 2 || hc.win.input.extDrag.active {
		t.Fatalf("oversized image did not retire hover: imgDrops=%d imgLeaves=%d active=%v",
			imgDrops, imgLeaves, hc.win.input.extDrag.active)
	}

	if op := hc.DropExternalAt(20, 70, DataPackage{Text: "ok-invalid-img", hasText: true, Image: emptyImg}, uint8(DropCopy), true); DropOperation(op) != DropCopy {
		t.Fatalf("invalid unaccepted image + Text on textZone op = %v, want DropCopy", DropOperation(op))
	}
	if op := hc.DropExternalAt(20, 70, DataPackage{Text: "ok-huge-img", hasText: true, Image: hugeImg}, uint8(DropCopy), true); DropOperation(op) != DropCopy {
		t.Fatalf("oversized unaccepted image + Text on textZone op = %v, want DropCopy", DropOperation(op))
	}
	if textDrops != 2 || gotText != "ok-huge-img" {
		t.Fatalf("textZone drops=%d gotText=%q, want 2, ok-huge-img", textDrops, gotText)
	}
}

func TestExternalDragAbortsActiveEditableSelectionDrag(t *testing.T) {
	t.Parallel()
	state := NewTextFieldState("hello world editable text")
	root := Column(
		EditableText(EditableTextSpec{State: state}).ID("ed").
			Style(NewStyle().Width(120).Height(40).Build()),
		Div().ID("zone").
			Style(NewStyle().Width(120).Height(40).Build()).
			OnExternalDrop(DataFormatText, func(_ *Cx, _ ExternalDropEvent) bool { return true }),
	)
	hc, _, _ := newExtTestHeadless(t, root)
	hc.win.sendPointer(PointerEvent{
		Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID,
		Primary: true, Button: PointerButtonPrimary, Position: Point{X: 10, Y: 20},
	})
	hc.win.sendPointer(PointerEvent{
		Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID,
		Primary: true, Buttons: PointerButtonsPrimary, Position: Point{X: 50, Y: 60},
	})
	hc.Frame()
	if !hc.win.input.editable.drag.active || hc.win.cursor.committed != CursorText {
		t.Fatalf("expected active editable drag with CursorText: active=%v cursor=%v",
			hc.win.input.editable.drag.active, hc.win.cursor.committed)
	}
	if op := hc.DragExternalAt(20, 60, uint16(DataFormatText), uint8(DropCopy), true); DropOperation(op) != DropCopy {
		t.Fatalf("external drag hover op = %v, want DropCopy", DropOperation(op))
	}
	if hc.win.input.editable.drag.active {
		t.Fatal("expected external drag entry to abort active editable selection drag")
	}
	if hc.win.cursor.dirty || hc.win.cursor.committed != CursorDefault {
		t.Fatalf("expected CursorDefault committed after external drag aborted editable drag: dirty=%v committed=%v",
			hc.win.cursor.dirty, hc.win.cursor.committed)
	}
}

func TestExternalDropConfirmedOpPreservesSourceAllowedAndConstrainsFinalOp(t *testing.T) {
	t.Parallel()
	var gotA, gotB ExternalDropEvent
	var dropA, dropB int
	root := Column(
		Div().ID("zoneA").
			Style(NewStyle().Width(100).Height(50).Build()).
			OnExternalDragOver(func(_ *Cx, _ ExternalDropEvent) DropOperation {
				return DropMove
			}).
			OnExternalDrop(DataFormatText|DataFormatFiles, func(_ *Cx, ev ExternalDropEvent) bool {
				dropA++
				gotA = ev
				_ = ev.Data.Close()
				return true
			}),
		Div().ID("zoneB").
			Style(NewStyle().Width(100).Height(50).Build()).
			OnExternalDrop(DataFormatText|DataFormatFiles, func(_ *Cx, ev ExternalDropEvent) bool {
				dropB++
				gotB = ev
				_ = ev.Data.Close()
				return true
			}),
	)
	hc, _, _ := newExtTestHeadless(t, root)

	// 1. Same target: full source Allowed preserved, Operation narrowed by ConfirmedOp=DragMove.
	if op := hc.DragExternalAt(20, 20, uint16(DataFormatText), uint8(DropCopy|DropMove), true); DropOperation(op) != DropMove {
		t.Fatalf("hover zoneA op = %v, want DropMove", DropOperation(op))
	}
	op := hc.win.deliverExternalDrag(platform.ExternalDragEvent{
		Kind:        platform.ExternalDragDrop,
		X:           20,
		Y:           20,
		Formats:     platform.ClipboardText,
		Allowed:     platform.DragCopy | platform.DragMove,
		AllowedSet:  true,
		ConfirmedOp: platform.DragMove,
		Data:        platform.ClipboardData{Text: "move-me", HasText: true},
	})
	if op != platform.DragMove || dropA != 1 || gotA.Allowed != (DropCopy|DropMove) || gotA.Operation != DropMove {
		t.Fatalf("same-target Move drop: op=%v dropA=%d allowed=%v evOp=%v", op, dropA, gotA.Allowed, gotA.Operation)
	}

	// 2. Same target with Files + ConfirmedOp=DragMove: Copy-only & Move => DropNone, file closed without calling onDrop.
	if op := hc.DragExternalAt(20, 20, uint16(DataFormatText), uint8(DropCopy|DropMove), true); DropOperation(op) != DropMove {
		t.Fatalf("hover zoneA #2 op = %v, want DropMove", DropOperation(op))
	}
	rejFile := &extSpyFile{name: "rej.txt"}
	op = hc.win.deliverExternalDrag(platform.ExternalDragEvent{
		Kind:        platform.ExternalDragDrop,
		X:           20,
		Y:           20,
		Formats:     platform.ClipboardFiles,
		Allowed:     platform.DragCopy | platform.DragMove,
		AllowedSet:  true,
		ConfirmedOp: platform.DragMove,
		FileHandles: []platform.FileHandle{rejFile},
	})
	if op != platform.DragNone || dropA != 1 || rejFile.closeCalls.Load() != 1 {
		t.Fatalf("file drop with ConfirmedOp=Move: op=%v dropA=%d closed=%d", op, dropA, rejFile.closeCalls.Load())
	}

	// 3. Re-hit-test to unhovered zoneB with ConfirmedOp=DragMove: rejected (default Copy & Move == None), handle closed.
	if op := hc.DragExternalAt(20, 20, uint16(DataFormatText), uint8(DropCopy|DropMove), true); DropOperation(op) != DropMove {
		t.Fatalf("hover zoneA #3 op = %v, want DropMove", DropOperation(op))
	}
	rehitFile := &extSpyFile{name: "rehit.txt"}
	op = hc.win.deliverExternalDrag(platform.ExternalDragEvent{
		Kind:        platform.ExternalDragDrop,
		X:           20,
		Y:           70,
		Formats:     platform.ClipboardText | platform.ClipboardFiles,
		Allowed:     platform.DragCopy | platform.DragMove,
		AllowedSet:  true,
		ConfirmedOp: platform.DragMove,
		Data:        platform.ClipboardData{Text: "nope", HasText: true},
		FileHandles: []platform.FileHandle{rehitFile},
	})
	if op != platform.DragNone || dropB != 0 || rehitFile.closeCalls.Load() != 1 {
		t.Fatalf("re-hit zoneB ConfirmedOp=Move: op=%v dropB=%d closed=%d", op, dropB, rehitFile.closeCalls.Load())
	}

	// 4. Re-hit-test to unhovered zoneB with ConfirmedOp=DragCopy: accepted with full source Allowed and Operation=DropCopy.
	if op := hc.DragExternalAt(20, 20, uint16(DataFormatText), uint8(DropCopy|DropMove), true); DropOperation(op) != DropMove {
		t.Fatalf("hover zoneA #4 op = %v, want DropMove", DropOperation(op))
	}
	op = hc.win.deliverExternalDrag(platform.ExternalDragEvent{
		Kind:        platform.ExternalDragDrop,
		X:           20,
		Y:           70,
		Formats:     platform.ClipboardText,
		Allowed:     platform.DragCopy | platform.DragMove,
		AllowedSet:  true,
		ConfirmedOp: platform.DragCopy,
		Data:        platform.ClipboardData{Text: "copy-to-b", HasText: true},
	})
	if op != platform.DragCopy || dropB != 1 || gotB.Allowed != (DropCopy|DropMove) || gotB.Operation != DropCopy {
		t.Fatalf("re-hit zoneB ConfirmedOp=Copy: op=%v dropB=%d allowed=%v evOp=%v", op, dropB, gotB.Allowed, gotB.Operation)
	}
}

func TestExternalDragAbortsActiveScrollbarDragAndExtOutPending(t *testing.T) {
	t.Parallel()
	root := Column(
		ScrollView(ScrollViewSpec{
			Axis:  ScrollAxisVertical,
			Child: Div().Style(NewStyle().Width(100).Height(500).Build()),
		}).Style(NewStyle().Width(100).Height(100).Build()),
		Div().ID("extSrc").
			Style(NewStyle().Width(100).Height(40).Build()).
			ExternalDraggable(func(*Cx) (DataPackage, DropOperation) {
				return TextPackage("out"), DropCopy
			}, nil),
		Div().ID("dropZone").
			Style(NewStyle().Width(100).Height(40).Build()).
			OnExternalDrop(DataFormatText, func(_ *Cx, _ ExternalDropEvent) bool { return true }),
	)
	hc, _, _ := newExtTestHeadless(t, root)

	// 1. Start scrollbar thumb drag (thumb sits along right edge X=[90..100], Y=[0..24]).
	hc.win.sendPointer(PointerEvent{
		Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID,
		Primary: true, Button: PointerButtonPrimary, Position: Point{X: 95, Y: 10},
	})
	if !hc.win.scroll.drag.active() {
		t.Fatal("expected active scrollbar thumb drag before external drag entry")
	}
	if op := hc.DragExternalAt(20, 155, uint16(DataFormatText), uint8(DropCopy), true); DropOperation(op) != DropCopy {
		t.Fatalf("external drag hover op = %v, want DropCopy", DropOperation(op))
	}
	if hc.win.scroll.drag.active() {
		t.Fatal("expected external drag entry to cancel active scrollbar drag")
	}
	hc.LeaveExternalDrag()
	hc.win.sendPointer(PointerEvent{
		Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID,
		Primary: true, Button: PointerButtonPrimary, Position: Point{X: 95, Y: 10},
	})

	// 2. Arm ExternalDraggable pending state, then enter external drag -> clears extOutPending.
	hc.win.sendPointer(PointerEvent{
		Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID,
		Primary: true, Button: PointerButtonPrimary, Position: Point{X: 20, Y: 115},
	})
	if !hc.win.input.extOutPending.active {
		t.Fatal("expected extOutPending armed on primary down")
	}
	if op := hc.DragExternalAt(20, 155, uint16(DataFormatText), uint8(DropCopy), true); DropOperation(op) != DropCopy {
		t.Fatalf("external drag hover #2 op = %v, want DropCopy", DropOperation(op))
	}
	if hc.win.input.extOutPending.active {
		t.Fatal("expected external drag entry to clear extOutPending")
	}
}

func TestExternalDragMoveEarlyExitFlushesDeferredLeaveAndOverflowRetiresHover(t *testing.T) {
	t.Parallel()
	var leaveCalls int
	flushMode := NewState(0) // 1 = retireForFlushAbort, 2 = hide
	var hc *headlessCore
	dragOverStyle := NewStyle().Width(100).Height(100).
		DragOver(NewStyle().Cursor(CursorGrab).Build()).Build()

	root := Func(func(cx *Cx) Element {
		mode := flushMode.Get(cx)
		if hc != nil && hc.win.input.flush.phase == flushRunning && mode == 1 {
			hc.win.input.retireForFlushAbort()
		}
		return Div().ID("zone").
			Style(dragOverStyle).
			OnExternalDragOver(func(_ *Cx, ev ExternalDropEvent) DropOperation {
				if ev.Leave {
					leaveCalls++
					return DropNone
				}
				return DropCopy
			}).
			OnExternalDrop(DataFormatText, func(_ *Cx, _ ExternalDropEvent) bool { return true })
	})
	hc, _, _ = newExtTestHeadless(t, root)

	// 1. deliverExternalMove early exit on queue.overflow flushes Leave and cursor immediately.
	hc.win.sendPointer(PointerEvent{
		Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID,
		Primary: true, Position: Point{X: 20, Y: 20},
	})
	if op := hc.DragExternalAt(20, 20, uint16(DataFormatText), uint8(DropCopy), true); DropOperation(op) != DropCopy {
		t.Fatalf("hover #1 op = %v, want DropCopy", DropOperation(op))
	}
	if hc.win.cursor.committed != CursorGrab {
		t.Fatalf("cursor = %v, want CursorGrab", hc.win.cursor.committed)
	}
	hc.win.input.queue.overflow = true
	if op := hc.DragExternalAt(25, 25, uint16(DataFormatText), uint8(DropCopy), true); DropOperation(op) != DropNone {
		t.Fatalf("overflow move op = %v, want DropNone", DropOperation(op))
	}
	if hc.win.input.extDrag.active || leaveCalls != 1 || hc.win.pipeline.lifecycle.hasPostEvents() || hc.win.cursor.dirty || hc.win.cursor.committed != CursorDefault {
		t.Fatalf("move overflow early exit: active=%v leaves=%d hasPost=%v dirty=%v cursor=%v",
			hc.win.input.extDrag.active, leaveCalls, hc.win.pipeline.lifecycle.hasPostEvents(), hc.win.cursor.dirty, hc.win.cursor.committed)
	}
	hc.win.input.queue.overflow = false

	// 2. deliverExternalMove early exit when prepareLogicalFlush invokes retireForFlushAbort.
	if op := hc.DragExternalAt(20, 20, uint16(DataFormatText), uint8(DropCopy), true); DropOperation(op) != DropCopy {
		t.Fatalf("hover #2 op = %v, want DropCopy", DropOperation(op))
	}
	flushMode.Set(1)
	if op := hc.DragExternalAt(25, 25, uint16(DataFormatText), uint8(DropCopy), true); DropOperation(op) != DropNone {
		t.Fatalf("flush-abort move op = %v, want DropNone", DropOperation(op))
	}
	if hc.win.input.extDrag.active || leaveCalls != 2 || hc.win.pipeline.lifecycle.hasPostEvents() || hc.win.cursor.dirty || hc.win.cursor.committed != CursorDefault {
		t.Fatalf("move flushAbort early exit: active=%v leaves=%d hasPost=%v dirty=%v cursor=%v",
			hc.win.input.extDrag.active, leaveCalls, hc.win.pipeline.lifecycle.hasPostEvents(), hc.win.cursor.dirty, hc.win.cursor.committed)
	}

	// 3. deliverExternalMove early exit when prepareLogicalFlush calls w.hide().
	flushMode.Set(0)
	hc.Settle()
	if op := hc.DragExternalAt(20, 20, uint16(DataFormatText), uint8(DropCopy), true); DropOperation(op) != DropCopy {
		t.Fatalf("hover #3 op = %v, want DropCopy", DropOperation(op))
	}
	hc.app.postExternal(func() {
		hc.win.hide()
	})
	if op := hc.DragExternalAt(25, 25, uint16(DataFormatText), uint8(DropCopy), true); DropOperation(op) != DropNone {
		t.Fatalf("hide-in-flush move op = %v, want DropNone", DropOperation(op))
	}
	if hc.win.input.extDrag.active || leaveCalls != 3 || hc.win.pipeline.lifecycle.hasPostEvents() {
		t.Fatalf("move hide early exit: active=%v leaves=%d hasPost=%v, want false, 3, false",
			hc.win.input.extDrag.active, leaveCalls, hc.win.pipeline.lifecycle.hasPostEvents())
	}

	// 4. drainPendingInputs overflow recovery retires active extDrag and flushes Leave.
	hc.win.show()
	flushMode.Set(0)
	hc.Settle()
	if op := hc.DragExternalAt(20, 20, uint16(DataFormatText), uint8(DropCopy), true); DropOperation(op) != DropCopy {
		t.Fatalf("hover #4 op = %v, want DropCopy", DropOperation(op))
	}
	hc.win.input.queue.overflow = true
	hc.win.drainPendingInputsAtSafeExit()
	if hc.win.input.extDrag.active || leaveCalls != 4 || hc.win.pipeline.lifecycle.hasPostEvents() {
		t.Fatalf("drainPendingInputs overflow: active=%v leaves=%d hasPost=%v, want false, 4, false",
			hc.win.input.extDrag.active, leaveCalls, hc.win.pipeline.lifecycle.hasPostEvents())
	}
}

func TestExternalDropStreamPathPanicReturnsDropNoneAndClosesPathHandles(t *testing.T) {
	t.Parallel()
	var dropCalls int
	root := Div().ID("zone").
		Style(NewStyle().Width(100).Height(100).Build()).
		OnExternalDrop(DataFormatFiles, func(_ *Cx, _ ExternalDropEvent) bool {
			dropCalls++
			return true
		})
	hc, errs, mu := newExtTestHeadless(t, root)

	panicSpy := &extSpyFile{
		name: "boom.txt",
		onPath: func(int32) string {
			panic("stream-path-boom")
		},
	}
	otherSpy := &extSpyFile{name: "ok.txt"}
	op := hc.win.deliverExternalDrag(platform.ExternalDragEvent{
		Kind:        platform.ExternalDragDrop,
		X:           20,
		Y:           20,
		Formats:     platform.ClipboardFiles,
		Allowed:     platform.DragCopy,
		AllowedSet:  true,
		Data:        platform.ClipboardData{Files: []string{"/tmp/path-handle.txt"}},
		FileHandles: []platform.FileHandle{panicSpy, otherSpy},
	})
	if op != platform.DragNone || dropCalls != 0 {
		t.Fatalf("stream Path() panic drop: op=%v dropCalls=%d, want DragNone, 0", op, dropCalls)
	}
	if panicSpy.closeCalls.Load() != 1 || otherSpy.closeCalls.Load() != 1 {
		t.Fatalf("stream handles not closed on Path() panic: panicSpy=%d otherSpy=%d",
			panicSpy.closeCalls.Load(), otherSpy.closeCalls.Load())
	}
	mu.Lock()
	gotErrs := append([]error(nil), (*errs)...)
	mu.Unlock()
	if len(gotErrs) == 0 || !strings.Contains(gotErrs[0].Error(), "stream-path-boom") {
		t.Fatalf("expected recorded Path() panic error, got %v", gotErrs)
	}
}

func TestExternalDropStreamPathQueriedOnceNoTOCTOU(t *testing.T) {
	t.Parallel()
	var gotFiles []FileHandle
	root := Div().ID("zone").
		Style(NewStyle().Width(100).Height(100).Build()).
		OnExternalDrop(DataFormatFiles, func(_ *Cx, ev ExternalDropEvent) bool {
			gotFiles = ev.Data.Files
			return true
		})
	hc, _, _ := newExtTestHeadless(t, root)

	toctouSpy := &extSpyFile{
		name: "same.txt",
		onPath: func(call int32) string {
			if call > 1 {
				panic("TOCTOU: Path() called more than once")
			}
			return "/tmp/dir/../same.txt"
		},
	}
	otherSpy := &extSpyFile{name: "other.txt", path: "/tmp/other.txt"}
	op := hc.win.deliverExternalDrag(platform.ExternalDragEvent{
		Kind:        platform.ExternalDragDrop,
		X:           20,
		Y:           20,
		Formats:     platform.ClipboardFiles,
		Allowed:     platform.DragCopy,
		AllowedSet:  true,
		Data:        platform.ClipboardData{Files: []string{"/tmp/./same.txt"}},
		FileHandles: []platform.FileHandle{toctouSpy, otherSpy},
	})
	if op != platform.DragCopy {
		t.Fatalf("op = %v, want DragCopy", op)
	}
	if toctouSpy.pathCalls.Load() != 1 || otherSpy.pathCalls.Load() != 1 {
		t.Fatalf("stream Path() call counts = (%d, %d), want (1, 1)",
			toctouSpy.pathCalls.Load(), otherSpy.pathCalls.Load())
	}
	if len(gotFiles) != 2 || gotFiles[0] != toctouSpy || gotFiles[1] != otherSpy {
		t.Fatalf("unexpected deduped drop files: %+v", gotFiles)
	}
	_ = DataPackage{Files: gotFiles}.Close()
}

func TestExternalDropZeroByteCustomBubblesToAncestorTextTarget(t *testing.T) {
	t.Parallel()
	var outerText string
	var innerCalls int
	root := Div().ID("outer").
		Style(NewStyle().Width(100).Height(100).Build()).
		OnExternalDrop(DataFormatText, func(_ *Cx, ev ExternalDropEvent) bool {
			outerText = ev.Data.Text
			return true
		}).
		Children(
			Div().ID("inner").
				Style(NewStyle().Width(60).Height(60).Build()).
				OnExternalDrop(DataFormatCustom, func(_ *Cx, _ ExternalDropEvent) bool {
					innerCalls++
					return true
				}),
		)
	hc, _, _ := newExtTestHeadless(t, root)

	op := hc.win.deliverExternalDrag(platform.ExternalDragEvent{
		Kind:       platform.ExternalDragDrop,
		X:          20,
		Y:          20,
		Formats:    platform.ClipboardText | platform.ClipboardCustom,
		Allowed:    platform.DragCopy,
		AllowedSet: true,
		Data: platform.ClipboardData{
			Text:    "bubbled-text",
			HasText: true,
			Custom:  map[string][]byte{"application/x-empty": {}},
		},
	})
	if op != platform.DragCopy || innerCalls != 0 || outerText != "bubbled-text" {
		t.Fatalf("0-byte custom bubbling: op=%v innerCalls=%d outerText=%q", op, innerCalls, outerText)
	}
}

func TestExternalDropZeroByteCustomIgnoredOnTextCustomTarget(t *testing.T) {
	t.Parallel()
	var gotText string
	var gotCustom map[string][]byte
	var drops int
	root := Div().ID("zone").
		Style(NewStyle().Width(100).Height(100).Build()).
		OnExternalDrop(DataFormatText|DataFormatCustom, func(_ *Cx, ev ExternalDropEvent) bool {
			drops++
			gotText = ev.Data.Text
			gotCustom = ev.Data.Custom
			return true
		})
	hc, _, _ := newExtTestHeadless(t, root)

	// 1. Reserved/invalid-key zero-byte entries do not poison valid Text on Text|Custom target.
	op := hc.win.deliverExternalDrag(platform.ExternalDragEvent{
		Kind:       platform.ExternalDragDrop,
		X:          20,
		Y:          20,
		Formats:    platform.ClipboardText | platform.ClipboardCustom,
		Allowed:    platform.DragCopy,
		AllowedSet: true,
		Data: platform.ClipboardData{
			Text:    "ok-reserved",
			HasText: true,
			Custom: map[string][]byte{
				"text/plain": {},
				"bad key":    nil,
			},
		},
	})
	if op != platform.DragCopy || drops != 1 || gotText != "ok-reserved" || len(gotCustom) != 0 {
		t.Fatalf("reserved/invalid 0-byte custom: op=%v drops=%d text=%q custom=%v", op, drops, gotText, gotCustom)
	}

	// 2. >64 zero-byte custom entries alongside valid Text still succeed.
	manyEmpty := make(map[string][]byte, platform.MaxCustomFormatsPerPackage+8)
	for i := range platform.MaxCustomFormatsPerPackage + 6 {
		manyEmpty["application/x-empty-"+strconv.Itoa(i)] = nil
	}
	manyEmpty["text/html"] = []byte{}
	manyEmpty["bad key"] = nil
	op = hc.win.deliverExternalDrag(platform.ExternalDragEvent{
		Kind:       platform.ExternalDragDrop,
		X:          20,
		Y:          20,
		Formats:    platform.ClipboardText | platform.ClipboardCustom,
		Allowed:    platform.DragCopy,
		AllowedSet: true,
		Data: platform.ClipboardData{
			Text:    "ok-over64",
			HasText: true,
			Custom:  manyEmpty,
		},
	})
	if op != platform.DragCopy || drops != 2 || gotText != "ok-over64" || len(gotCustom) != 0 {
		t.Fatalf(">64 0-byte custom: op=%v drops=%d text=%q custom=%v", op, drops, gotText, gotCustom)
	}

	// 3. Non-empty reserved/invalid custom key is still rejected.
	op = hc.win.deliverExternalDrag(platform.ExternalDragEvent{
		Kind:       platform.ExternalDragDrop,
		X:          20,
		Y:          20,
		Formats:    platform.ClipboardText | platform.ClipboardCustom,
		Allowed:    platform.DragCopy,
		AllowedSet: true,
		Data: platform.ClipboardData{
			Text:    "reject-me",
			HasText: true,
			Custom:  map[string][]byte{"text/plain": {1}},
		},
	})
	if op != platform.DragNone || drops != 2 {
		t.Fatalf("non-empty reserved custom key: op=%v drops=%d, want DragNone/2", op, drops)
	}
}

func TestExternalDropMoveOnlyFilesInnerBubblesToAncestorTextTarget(t *testing.T) {
	t.Parallel()
	var outerLeaves, outerDrops int
	var outerText string
	var outerOp DropOperation
	var outerFilesLen int
	var innerFilesOvers, innerFilesDrops int
	var innerMixedDrops int
	var innerMixedText string
	var innerMixedOp DropOperation

	root := Row().ID("outer").
		Style(NewStyle().Width(180).Height(100).Build()).
		OnExternalDragOver(func(_ *Cx, ev ExternalDropEvent) DropOperation {
			if ev.Leave {
				outerLeaves++
				return DropNone
			}
			return DropMove
		}).
		OnExternalDrop(DataFormatText, func(_ *Cx, ev ExternalDropEvent) bool {
			outerDrops++
			outerText = ev.Data.Text
			outerOp = ev.Operation
			outerFilesLen = len(ev.Data.Files)
			return true
		}).
		Children(
			Div().ID("inner-files").
				Style(NewStyle().Width(60).Height(60).Build()).
				OnExternalDragOver(func(_ *Cx, _ ExternalDropEvent) DropOperation {
					innerFilesOvers++
					return DropCopy
				}).
				OnExternalDrop(DataFormatFiles, func(_ *Cx, _ ExternalDropEvent) bool {
					innerFilesDrops++
					return true
				}),
			Div().ID("inner-mixed").
				Style(NewStyle().Width(60).Height(60).Build()).
				OnExternalDragOver(func(_ *Cx, ev ExternalDropEvent) DropOperation {
					if ev.Leave {
						return DropNone
					}
					return DropMove
				}).
				OnExternalDrop(DataFormatFiles|DataFormatText, func(_ *Cx, ev ExternalDropEvent) bool {
					innerMixedDrops++
					innerMixedText = ev.Data.Text
					innerMixedOp = ev.Operation
					return true
				}),
		)
	hc, _, _ := newExtTestHeadless(t, root)
	outerID, _ := hc.win.pipeline.tree.lookupByID("outer")
	mixedID, _ := hc.win.pipeline.tree.lookupByID("inner-mixed")

	// 1. Hover outer -> inner-files -> inner-mixed -> outer under Files|Text + DropMove:
	// stays on outer with DropMove, flagHasDragOver preserved, 0 spurious Leave.
	for _, pt := range []Point{{X: 150, Y: 50}, {X: 30, Y: 50}, {X: 90, Y: 50}, {X: 150, Y: 50}} {
		op := hc.DragExternalAt(pt.X, pt.Y, uint16(DataFormatFiles|DataFormatText), uint8(DropMove), true)
		if DropOperation(op) != DropMove {
			t.Fatalf("hover at %v op = %v, want DropMove", pt, DropOperation(op))
		}
		outerNode := hc.win.pipeline.tree.arena.resolve(outerID)
		if outerNode.flags&flagHasDragOver == 0 {
			t.Fatalf("outer lost flagHasDragOver at %v", pt)
		}
	}
	if outerLeaves != 0 || innerFilesOvers != 0 {
		t.Fatalf("spurious hover transition: outerLeaves=%d innerFilesOvers=%d", outerLeaves, innerFilesOvers)
	}

	// 2. Drop {Text: "hello", Files: [spy]} at inner-files and inner-mixed under DropMove:
	// bubbles to outer with DropMove, 0 inner drops, spy closed once.
	spy1 := &extSpyFile{name: "a.txt", path: "/tmp/a.txt"}
	op := hc.DropExternalAt(30, 50, DataPackage{Text: "hello", hasText: true, Files: []FileHandle{spy1}}, uint8(DropMove), true)
	if DropOperation(op) != DropMove || outerDrops != 1 || outerText != "hello" || outerOp != DropMove || outerFilesLen != 0 {
		t.Fatalf("drop at inner-files: op=%v drops=%d text=%q outerOp=%v files=%d",
			DropOperation(op), outerDrops, outerText, outerOp, outerFilesLen)
	}
	if innerFilesDrops != 0 || innerMixedDrops != 0 || spy1.closeCalls.Load() != 1 {
		t.Fatalf("inner-files drop side effects: innerFiles=%d innerMixed=%d spyClose=%d",
			innerFilesDrops, innerMixedDrops, spy1.closeCalls.Load())
	}

	if op := hc.DragExternalAt(90, 50, uint16(DataFormatFiles|DataFormatText), uint8(DropMove), true); DropOperation(op) != DropMove {
		t.Fatalf("hover inner-mixed under Files|Text + Move = %v, want DropMove", DropOperation(op))
	}
	spy2 := &extSpyFile{name: "b.txt", path: "/tmp/b.txt"}
	op = hc.DropExternalAt(90, 50, DataPackage{Text: "hello-mixed", hasText: true, Files: []FileHandle{spy2}}, uint8(DropMove), true)
	if DropOperation(op) != DropMove || outerDrops != 2 || outerText != "hello-mixed" || outerOp != DropMove {
		t.Fatalf("drop at inner-mixed: op=%v drops=%d text=%q outerOp=%v",
			DropOperation(op), outerDrops, outerText, outerOp)
	}
	if innerMixedDrops != 0 || spy2.closeCalls.Load() != 1 {
		t.Fatalf("inner-mixed drop side effects: innerMixed=%d spy2Close=%d", innerMixedDrops, spy2.closeCalls.Load())
	}

	// 3. Allowed = DropNone, AllowedSet = true returns DropNone and closes files.
	if op := hc.DragExternalAt(150, 50, uint16(DataFormatText), uint8(DropNone), true); DropOperation(op) != DropNone {
		t.Fatalf("Allowed=DropNone hover = %v, want DropNone", DropOperation(op))
	}
	spy3 := &extSpyFile{name: "c.txt", path: "/tmp/c.txt"}
	if op := hc.DropExternalAt(30, 50, DataPackage{Text: "none", hasText: true, Files: []FileHandle{spy3}}, uint8(DropNone), true); DropOperation(op) != DropNone {
		t.Fatalf("Allowed=DropNone drop = %v, want DropNone", DropOperation(op))
	}
	if spy3.closeCalls.Load() != 1 || outerDrops != 2 {
		t.Fatalf("Allowed=DropNone side effects: spy3Close=%d outerDrops=%d", spy3.closeCalls.Load(), outerDrops)
	}

	// 4. Text-only Formats = DataFormatText under DropMove transitions outer -> inner-mixed cleanly.
	if op := hc.DragExternalAt(150, 50, uint16(DataFormatText), uint8(DropMove), true); DropOperation(op) != DropMove {
		t.Fatalf("text-only hover on outer = %v, want DropMove", DropOperation(op))
	}
	leavesBefore := outerLeaves
	if op := hc.DragExternalAt(90, 50, uint16(DataFormatText), uint8(DropMove), true); DropOperation(op) != DropMove {
		t.Fatalf("text-only hover on inner-mixed = %v, want DropMove", DropOperation(op))
	}
	if outerLeaves != leavesBefore+1 {
		t.Fatalf("outer -> inner-mixed transition leaves = %d, want %d", outerLeaves, leavesBefore+1)
	}
	if hc.win.pipeline.tree.arena.resolve(outerID).flags&flagHasDragOver != 0 ||
		hc.win.pipeline.tree.arena.resolve(mixedID).flags&flagHasDragOver == 0 {
		t.Fatal("inner-mixed did not receive flagHasDragOver for text-only Move")
	}
	if op := hc.DropExternalAt(90, 50, DataPackage{Text: "text-only", hasText: true}, uint8(DropMove), true); DropOperation(op) != DropMove {
		t.Fatalf("text-only drop on inner-mixed = %v, want DropMove", DropOperation(op))
	}
	if innerMixedDrops != 1 || innerMixedText != "text-only" || innerMixedOp != DropMove || outerDrops != 2 {
		t.Fatalf("text-only inner-mixed drop = (drops=%d text=%q op=%v outerDrops=%d)",
			innerMixedDrops, innerMixedText, innerMixedOp, outerDrops)
	}
}

func TestExternalDragAppClosingRetiresSilently(t *testing.T) {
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
		OnExternalDrop(DataFormatText, func(_ *Cx, _ ExternalDropEvent) bool { return true })
	hc, _, _ := newExtTestHeadless(t, root)

	// Inbound Leave during appClosing retires silently without firing callback.
	if op := hc.DragExternalAt(20, 20, uint16(DataFormatText), uint8(DropCopy), true); DropOperation(op) != DropCopy {
		t.Fatalf("hover #1 op = %v, want DropCopy", DropOperation(op))
	}
	hc.app.lifeState = appClosing
	hc.win.deliverExternalDrag(platform.ExternalDragEvent{Kind: platform.ExternalDragLeave})
	if hc.win.input.extDrag.active || leaveCalls != 0 {
		t.Fatalf("Leave during appClosing: active=%v leaveCalls=%d, want false, 0", hc.win.input.extDrag.active, leaveCalls)
	}

	// Inbound Drop during appClosing also retires silently without firing callback.
	hc.app.lifeState = appAlive
	if op := hc.DragExternalAt(20, 20, uint16(DataFormatText), uint8(DropCopy), true); DropOperation(op) != DropCopy {
		t.Fatalf("hover #2 op = %v, want DropCopy", DropOperation(op))
	}
	hc.app.lifeState = appClosing
	if op := hc.win.deliverExternalDrag(platform.ExternalDragEvent{
		Kind:       platform.ExternalDragDrop,
		X:          20,
		Y:          20,
		Formats:    platform.ClipboardText,
		Allowed:    platform.DragCopy,
		AllowedSet: true,
		Data:       platform.ClipboardData{Text: "closing", HasText: true},
	}); op != platform.DragNone {
		t.Fatalf("Drop during appClosing op = %v, want DragNone", op)
	}
	hc.app.lifeState = appAlive
	hc.Settle()
	if hc.win.input.extDrag.active || leaveCalls != 0 {
		t.Fatalf("Drop during appClosing: active=%v leaveCalls=%d, want false, 0", hc.win.input.extDrag.active, leaveCalls)
	}
}

func TestExternalDragMidFrameHandlerSwapBusyLeaveAndFlushAbortCallOldHandler(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name       string
		flushAbort bool
	}{
		{name: "busy_leave", flushAbort: false},
		{name: "flush_abort", flushAbort: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			swapped := NewState(false)
			var oldLeaves, newCalls int
			var oldOffline bool
			var hc *headlessCore
			root := Func(func(cx *Cx) Element {
				isSwapped := swapped.Get(cx)
				d := Div().ID("zone").Key("zone").
					Style(NewStyle().Width(100).Height(100).Build()).
					OnExternalDrop(DataFormatText, func(_ *Cx, _ ExternalDropEvent) bool { return true })
				if !isSwapped {
					d.OnExternalDragOver(func(cx *Cx, ev ExternalDropEvent) DropOperation {
						if ev.Leave {
							oldLeaves++
							oldOffline = cx.offline != nil
							return DropNone
						}
						return DropCopy
					})
				} else {
					if hc != nil && hc.win.input.extDrag.active {
						if tc.flushAbort && hc.win.input.flush.phase == flushRunning {
							hc.win.input.retireForFlushAbort()
						} else if !tc.flushAbort {
							hc.win.deliverExternalDrag(platform.ExternalDragEvent{Kind: platform.ExternalDragLeave})
						}
					}
					d.OnExternalDragOver(func(_ *Cx, _ ExternalDropEvent) DropOperation {
						newCalls++
						return DropCopy
					})
				}
				return d
			})
			hc, _, _ = newExtTestHeadless(t, root)
			if op := hc.DragExternalAt(20, 20, uint16(DataFormatText), uint8(DropCopy), true); DropOperation(op) != DropCopy {
				t.Fatalf("hover op = %v, want DropCopy", DropOperation(op))
			}
			swapped.Set(true)
			if tc.flushAbort {
				_ = hc.DragExternalAt(25, 25, uint16(DataFormatText), uint8(DropCopy), true)
				hc.Settle()
			} else {
				hc.Frame()
			}
			if oldLeaves != 1 || !oldOffline || newCalls != 0 {
				t.Fatalf("%s: oldLeaves=%d oldOffline=%v newCalls=%d, want 1, true, 0",
					tc.name, oldLeaves, oldOffline, newCalls)
			}
		})
	}
}

func TestExternalDropConfirmedOpBubblesAndRechecksMatchAllowed(t *testing.T) {
	t.Parallel()
	t.Run("bubbles_past_inner_files_target_to_outer_text", func(t *testing.T) {
		t.Parallel()
		var outerDrops, innerDrops int
		var gotOuter ExternalDropEvent
		root := Div().ID("outer").
			Style(NewStyle().Width(100).Height(100).Build()).
			OnExternalDragOver(func(_ *Cx, _ ExternalDropEvent) DropOperation {
				return DropMove
			}).
			OnExternalDrop(DataFormatText, func(_ *Cx, ev ExternalDropEvent) bool {
				outerDrops++
				gotOuter = ev
				return true
			}).
			Children(
				Column(
					Div().Style(NewStyle().Width(100).Height(50).Build()),
					Div().ID("inner").
						Style(NewStyle().Width(100).Height(50).Build()).
						OnExternalDrop(DataFormatFiles, func(_ *Cx, ev ExternalDropEvent) bool {
							innerDrops++
							_ = ev.Data.Close()
							return true
						}),
				),
			)
		hc, _, _ := newExtTestHeadless(t, root)

		// Hover outer exposed area so outer negotiates DropMove.
		if op := hc.DragExternalAt(20, 20, uint16(DataFormatText), uint8(DropCopy|DropMove), true); DropOperation(op) != DropMove {
			t.Fatalf("hover outer op = %v, want DropMove", DropOperation(op))
		}
		spyFile := &extSpyFile{name: "ignored.txt"}
		op := hc.win.deliverExternalDrag(platform.ExternalDragEvent{
			Kind:        platform.ExternalDragDrop,
			X:           20,
			Y:           70,
			Formats:     platform.ClipboardText | platform.ClipboardFiles,
			Allowed:     platform.DragCopy | platform.DragMove,
			AllowedSet:  true,
			ConfirmedOp: platform.DragMove,
			Data:        platform.ClipboardData{Text: "bubbled", HasText: true},
			FileHandles: []platform.FileHandle{spyFile},
		})
		if op != platform.DragMove || innerDrops != 0 || outerDrops != 1 {
			t.Fatalf("bubbled drop: op=%v innerDrops=%d outerDrops=%d, want DragMove, 0, 1", op, innerDrops, outerDrops)
		}
		if gotOuter.Data.Text != "bubbled" || len(gotOuter.Data.Files) != 0 || gotOuter.Allowed != (DropCopy|DropMove) || gotOuter.Operation != DropMove {
			t.Fatalf("outer event = %+v, want Text=bubbled Files=0 Allowed=Copy|Move Op=Move", gotOuter)
		}
		if spyFile.closeCalls.Load() != 1 {
			t.Fatalf("unaccepted file closeCalls = %d, want 1", spyFile.closeCalls.Load())
		}
	})

	t.Run("leave_recheck_uses_match_allowed", func(t *testing.T) {
		t.Parallel()
		var hc *headlessCore
		var zoneALeaves, zoneBDrops int
		root := Column(
			Div().ID("zoneA").
				Style(NewStyle().Width(100).Height(50).Build()).
				OnExternalDragOver(func(_ *Cx, ev ExternalDropEvent) DropOperation {
					if ev.Leave {
						zoneALeaves++
						if idB, _ := hc.win.pipeline.tree.lookupByID("zoneB"); idB.Valid() {
							if nB := hc.win.pipeline.tree.arena.resolve(idB); nB != nil && nB.cold != nil && nB.cold.interact != nil && nB.cold.interact.extDnd != nil {
								nB.cold.interact.extDnd.accept = DataFormatFiles
							}
						}
						return DropNone
					}
					return DropCopy
				}).
				OnExternalDrop(DataFormatText, func(_ *Cx, _ ExternalDropEvent) bool { return true }),
			Div().ID("zoneB").
				Style(NewStyle().Width(100).Height(50).Build()).
				OnExternalDrop(DataFormatText, func(_ *Cx, _ ExternalDropEvent) bool {
					zoneBDrops++
					return true
				}),
		)
		hc, _, _ = newExtTestHeadless(t, root)

		if op := hc.DragExternalAt(20, 20, uint16(DataFormatText), uint8(DropCopy|DropMove), true); DropOperation(op) != DropCopy {
			t.Fatalf("hover zoneA op = %v, want DropCopy", DropOperation(op))
		}
		spyFile := &extSpyFile{name: "recheck.txt"}
		op := hc.win.deliverExternalDrag(platform.ExternalDragEvent{
			Kind:        platform.ExternalDragDrop,
			X:           20,
			Y:           70,
			Formats:     platform.ClipboardText | platform.ClipboardFiles,
			Allowed:     platform.DragCopy | platform.DragMove,
			AllowedSet:  true,
			ConfirmedOp: platform.DragMove,
			Data:        platform.ClipboardData{Text: "recheck", HasText: true},
			FileHandles: []platform.FileHandle{spyFile},
		})
		if op != platform.DragNone || zoneALeaves != 1 || zoneBDrops != 0 || spyFile.closeCalls.Load() != 1 {
			t.Fatalf("leave recheck with matchAllowed: op=%v leaves=%d dropsB=%d closed=%d, want DragNone, 1, 0, 1",
				op, zoneALeaves, zoneBDrops, spyFile.closeCalls.Load())
		}
	})
}

func TestExternalDropMalformedImagePartialTolerance(t *testing.T) {
	t.Parallel()
	var drops, leaves int
	var gotEv ExternalDropEvent
	root := Div().ID("zone").
		Style(NewStyle().Width(100).Height(100).Build()).
		OnExternalDragOver(func(_ *Cx, ev ExternalDropEvent) DropOperation {
			if ev.Leave {
				leaves++
				return DropNone
			}
			return DropCopy
		}).
		OnExternalDrop(DataFormatText|DataFormatImage, func(_ *Cx, ev ExternalDropEvent) bool {
			drops++
			gotEv = ev
			return true
		})
	hc, _, _ := newExtTestHeadless(t, root)

	// 1. Malformed ImageBytes alongside valid Text drops the broken image and delivers Text.
	op := hc.win.deliverExternalDrag(platform.ExternalDragEvent{
		Kind:       platform.ExternalDragDrop,
		X:          20,
		Y:          20,
		Formats:    platform.ClipboardText | platform.ClipboardImage,
		Allowed:    platform.DragCopy,
		AllowedSet: true,
		Data: platform.ClipboardData{
			Text:       "keep-text",
			HasText:    true,
			ImageBytes: []byte("not-a-valid-png"),
			ImageType:  "image/png",
		},
	})
	if op != platform.DragCopy || drops != 1 || gotEv.Data.Text != "keep-text" || gotEv.Data.Image != nil || gotEv.Formats != DataFormatText {
		t.Fatalf("malformed ImageBytes + Text: op=%v drops=%d text=%q img=%v formats=%v",
			op, drops, gotEv.Data.Text, gotEv.Data.Image, gotEv.Formats)
	}

	// 2. Malformed ImageBytes alone leaves an empty package -> returns DragNone and retires hover.
	if hop := hc.DragExternalAt(20, 20, uint16(DataFormatImage), uint8(DropCopy), true); DropOperation(hop) != DropCopy {
		t.Fatalf("hover before malformed-only image op = %v, want DropCopy", DropOperation(hop))
	}
	op = hc.win.deliverExternalDrag(platform.ExternalDragEvent{
		Kind:       platform.ExternalDragDrop,
		X:          20,
		Y:          20,
		Formats:    platform.ClipboardImage,
		Allowed:    platform.DragCopy,
		AllowedSet: true,
		Data: platform.ClipboardData{
			ImageBytes: []byte("not-a-valid-png"),
			ImageType:  "image/png",
		},
	})
	if op != platform.DragNone || drops != 1 || leaves != 1 || hc.win.input.extDrag.active {
		t.Fatalf("malformed ImageBytes only: op=%v drops=%d leaves=%d active=%v, want DragNone, 1, 1, false",
			op, drops, leaves, hc.win.input.extDrag.active)
	}

	// 3. Malformed PendingImage alongside valid Text drops the image and delivers Text.
	emptyImg := image.NewRGBA(image.Rect(0, 0, 0, 0))
	op = hc.win.deliverExternalDrag(platform.ExternalDragEvent{
		Kind:       platform.ExternalDragDrop,
		X:          20,
		Y:          20,
		Formats:    platform.ClipboardText | platform.ClipboardImage,
		Allowed:    platform.DragCopy,
		AllowedSet: true,
		Data: platform.ClipboardData{
			Text:    "keep-text-pending",
			HasText: true,
			Image:   &readyPendingImage{img: emptyImg},
		},
	})
	if op != platform.DragCopy || drops != 2 || gotEv.Data.Text != "keep-text-pending" || gotEv.Data.Image != nil {
		t.Fatalf("malformed PendingImage + Text: op=%v drops=%d text=%q img=%v",
			op, drops, gotEv.Data.Text, gotEv.Data.Image)
	}

	// 4. Valid PendingImage alongside Text delivers both representations.
	validImg := image.NewRGBA(image.Rect(0, 0, 2, 2))
	validImg.SetRGBA(0, 0, color.RGBA{G: 255, A: 255})
	op = hc.win.deliverExternalDrag(platform.ExternalDragEvent{
		Kind:       platform.ExternalDragDrop,
		X:          20,
		Y:          20,
		Formats:    platform.ClipboardText | platform.ClipboardImage,
		Allowed:    platform.DragCopy,
		AllowedSet: true,
		Data: platform.ClipboardData{
			Text:    "both-ok",
			HasText: true,
			Image:   &readyPendingImage{img: validImg},
		},
	})
	if op != platform.DragCopy || drops != 3 || gotEv.Data.Text != "both-ok" || gotEv.Data.Image == nil || gotEv.Data.Image.Bounds().Size() != image.Pt(2, 2) {
		t.Fatalf("valid PendingImage + Text: op=%v drops=%d text=%q img=%v",
			op, drops, gotEv.Data.Text, gotEv.Data.Image)
	}

	// 5. Malformed PendingImage alone returns DragNone.
	op = hc.win.deliverExternalDrag(platform.ExternalDragEvent{
		Kind:       platform.ExternalDragDrop,
		X:          20,
		Y:          20,
		Formats:    platform.ClipboardImage,
		Allowed:    platform.DragCopy,
		AllowedSet: true,
		Data:       platform.ClipboardData{Image: &readyPendingImage{img: emptyImg}},
	})
	if op != platform.DragNone || drops != 3 {
		t.Fatalf("malformed PendingImage only: op=%v drops=%d, want DragNone, 3", op, drops)
	}
}

func TestExternalDropStreamPathReentryAbortsBeforeConsuming(t *testing.T) {
	t.Parallel()
	var hc *headlessCore
	var drops int
	root := Div().ID("zone").
		Style(NewStyle().Width(100).Height(100).Build()).
		OnExternalDragOver(func(_ *Cx, _ ExternalDropEvent) DropOperation {
			return DropCopy
		}).
		OnExternalDrop(DataFormatFiles, func(_ *Cx, ev ExternalDropEvent) bool {
			drops++
			_ = ev.Data.Close()
			return true
		})
	hc, _, _ = newExtTestHeadless(t, root)

	if op := hc.DragExternalAt(20, 20, uint16(DataFormatFiles), uint8(DropCopy), true); DropOperation(op) != DropCopy {
		t.Fatalf("hover op = %v, want DropCopy", DropOperation(op))
	}
	reenterSpy := &extSpyFile{
		name: "reenter.txt",
		onPath: func(int32) string {
			hc.win.hide()
			return "/tmp/reenter.txt"
		},
	}
	peerSpy := &extSpyFile{name: "peer.txt", path: "/tmp/peer.txt"}
	op := hc.win.deliverExternalDrag(platform.ExternalDragEvent{
		Kind:        platform.ExternalDragDrop,
		X:           20,
		Y:           20,
		Formats:     platform.ClipboardFiles,
		Allowed:     platform.DragCopy,
		AllowedSet:  true,
		Data:        platform.ClipboardData{Files: []string{"/tmp/local-path.txt"}},
		FileHandles: []platform.FileHandle{reenterSpy, peerSpy},
	})
	if op != platform.DragNone || drops != 0 {
		t.Fatalf("reentrant Path() hide drop: op=%v drops=%d, want DragNone, 0", op, drops)
	}
	if reenterSpy.closeCalls.Load() != 1 || peerSpy.closeCalls.Load() != 1 || hc.win.input.extDrag.active {
		t.Fatalf("reentrant Path() cleanup: reenter=%d peer=%d active=%v, want 1, 1, false",
			reenterSpy.closeCalls.Load(), peerSpy.closeCalls.Load(), hc.win.input.extDrag.active)
	}
}

type countingPendingImage struct {
	readyPendingImage
	imageCalls atomic.Int32
}

func (c *countingPendingImage) Image() image.Image {
	c.imageCalls.Add(1)
	return c.readyPendingImage.Image()
}

func TestExternalDropPendingImageGetterCalledOnce(t *testing.T) {
	t.Parallel()
	var drops int
	var gotEv ExternalDropEvent
	root := Div().ID("zone").
		Style(NewStyle().Width(100).Height(100).Build()).
		OnExternalDrop(DataFormatText|DataFormatImage, func(_ *Cx, ev ExternalDropEvent) bool {
			drops++
			gotEv = ev
			return true
		})
	hc, _, _ := newExtTestHeadless(t, root)

	// 1. Valid PendingImage: Image() getter must be called strictly once.
	validImg := image.NewRGBA(image.Rect(0, 0, 2, 2))
	validImg.SetRGBA(0, 0, color.RGBA{B: 255, A: 255})
	cntValid := &countingPendingImage{}
	cntValid.img = validImg
	op := hc.win.deliverExternalDrag(platform.ExternalDragEvent{
		Kind:       platform.ExternalDragDrop,
		X:          20,
		Y:          20,
		Formats:    platform.ClipboardImage,
		Allowed:    platform.DragCopy,
		AllowedSet: true,
		Data:       platform.ClipboardData{Image: cntValid},
	})
	if op != platform.DragCopy || drops != 1 || gotEv.Data.Image == nil {
		t.Fatalf("valid countingPendingImage drop: op=%v drops=%d img=%v", op, drops, gotEv.Data.Image)
	}
	if calls := cntValid.imageCalls.Load(); calls != 1 {
		t.Fatalf("valid PendingImage.Image() calls = %d, want 1", calls)
	}

	// 2. Nil-returning PendingImage alongside Text: Image() getter still called strictly once.
	cntNil := &countingPendingImage{}
	op = hc.win.deliverExternalDrag(platform.ExternalDragEvent{
		Kind:       platform.ExternalDragDrop,
		X:          20,
		Y:          20,
		Formats:    platform.ClipboardText | platform.ClipboardImage,
		Allowed:    platform.DragCopy,
		AllowedSet: true,
		Data: platform.ClipboardData{
			Text:    "fallback",
			HasText: true,
			Image:   cntNil,
		},
	})
	if op != platform.DragCopy || drops != 2 || gotEv.Data.Text != "fallback" || gotEv.Data.Image != nil {
		t.Fatalf("nil countingPendingImage + Text: op=%v drops=%d text=%q img=%v", op, drops, gotEv.Data.Text, gotEv.Data.Image)
	}
	if calls := cntNil.imageCalls.Load(); calls != 1 {
		t.Fatalf("nil PendingImage.Image() calls = %d, want 1", calls)
	}

	// 3. Text-only drop on Text|Image target exercises no-image path cleanly.
	op = hc.win.deliverExternalDrag(platform.ExternalDragEvent{
		Kind:       platform.ExternalDragDrop,
		X:          20,
		Y:          20,
		Formats:    platform.ClipboardText,
		Allowed:    platform.DragCopy,
		AllowedSet: true,
		Data:       platform.ClipboardData{Text: "text-only", HasText: true},
	})
	if op != platform.DragCopy || drops != 3 || gotEv.Data.Text != "text-only" || gotEv.Data.Image != nil {
		t.Fatalf("text-only on Text|Image target: op=%v drops=%d text=%q img=%v", op, drops, gotEv.Data.Text, gotEv.Data.Image)
	}
}

func TestExternalDragOverPropagatesThroughInteractionScope(t *testing.T) {
	t.Parallel()
	disabled := NewState(false)
	root := Func(func(cx *Cx) Element {
		return Div().ID("scope").
			InteractionScope(true).
			Disabled(disabled.Get(cx)).
			Style(NewStyle().Width(100).Height(100).Build()).
			OnExternalDrop(DataFormatText, func(_ *Cx, _ ExternalDropEvent) bool { return true }).
			Children(
				Div().ID("child").
					InheritInteractionState(true).
					Style(NewStyle().Width(80).Height(80).
						Background(ColorSurface).
						DragOver(NewStyle().Background(ColorAccent).Cursor(CursorGrab).Build()).
						Build()),
			)
	})
	hc, _, _ := newExtTestHeadless(t, root)
	childID, _ := hc.win.pipeline.tree.lookupByID("child")
	childBg := func() ResolvedColor {
		n := hc.win.pipeline.tree.arena.resolve(childID)
		rs, _ := n.effectiveResolvedStyle()
		return rs.bg
	}
	wantSurface := ColorSurface.Resolve(hc.app.Theme())
	wantAccent := ColorAccent.Resolve(hc.app.Theme())

	if got := childBg(); got != wantSurface {
		t.Fatalf("initial child bg = %+v, want surface %+v", got, wantSurface)
	}

	// 1. External drag hover over static InteractionScope propagates flagHasDragOver to InheritInteractionState child.
	if op := hc.DragExternalAt(20, 20, uint16(DataFormatText), uint8(DropCopy), true); DropOperation(op) != DropCopy {
		t.Fatalf("DragExternalAt op = %v, want DropCopy", DropOperation(op))
	}
	hc.Frame()
	if got := childBg(); got != wantAccent {
		t.Fatalf("dragOver child bg = %+v, want accent %+v", got, wantAccent)
	}
	childNode := hc.win.pipeline.tree.arena.resolve(childID)
	if cur, hasCur, _ := foldNodeCursorOnly(childNode, false, false, flagHasDragOver, false); !hasCur || cur != CursorGrab {
		t.Fatalf("dragOver inherited cursor = (%v, %v), want (CursorGrab, true)", cur, hasCur)
	}

	// 2. LeaveExternalDrag clears flagHasDragOver and propagates inhInteraction to restore base style.
	hc.LeaveExternalDrag()
	hc.Frame()
	if got := childBg(); got != wantSurface {
		t.Fatalf("after Leave child bg = %+v, want surface %+v", got, wantSurface)
	}

	// 3. Disabled InteractionScope strips flagHasDragOver even if set directly via helper.
	scopeID, _ := hc.win.pipeline.tree.lookupByID("scope")
	scopeNode := hc.win.pipeline.tree.arena.resolve(scopeID)
	scopeNode.flags |= flagHasDragOver
	if got := nodeScopeInteractionFlags(scopeNode, 0, true, false); got&flagHasDragOver != 0 {
		t.Fatalf("disabled nodeScopeInteractionFlags kept flagHasDragOver: %#x", got)
	}
	scopeNode.flags &^= flagHasDragOver
	disabled.Set(true)
	hc.Frame()
	if got := childBg(); got != wantSurface {
		t.Fatalf("disabled scope child bg = %+v, want surface %+v", got, wantSurface)
	}
}

type hookPendingImage struct {
	readyPendingImage
	onImage func() image.Image
}

func (h *hookPendingImage) Image() image.Image {
	if h.onImage != nil {
		return h.onImage()
	}
	return h.readyPendingImage.Image()
}

func TestExternalDropDecodeImagePanicRecoveredLocally(t *testing.T) {
	t.Parallel()
	var drops int
	var gotEv ExternalDropEvent
	root := Div().ID("zone").
		Style(NewStyle().Width(100).Height(100).Build()).
		OnExternalDrop(DataFormatText|DataFormatImage|DataFormatFiles, func(_ *Cx, ev ExternalDropEvent) bool {
			drops++
			gotEv = ev
			_ = ev.Data.Close()
			return true
		})
	hc, _, _ := newExtTestHeadless(t, root)

	// 1. Panicking PendingImage.Image() alongside valid Text drops only the image and delivers Text.
	panicImg := &hookPendingImage{
		onImage: func() image.Image { panic("pending-image-boom") },
	}
	op := hc.win.deliverExternalDrag(platform.ExternalDragEvent{
		Kind:       platform.ExternalDragDrop,
		X:          20,
		Y:          20,
		Formats:    platform.ClipboardText | platform.ClipboardImage,
		Allowed:    platform.DragCopy,
		AllowedSet: true,
		Data: platform.ClipboardData{
			Text:    "survived-panic",
			HasText: true,
			Image:   panicImg,
		},
	})
	if op != platform.DragCopy || drops != 1 || gotEv.Data.Text != "survived-panic" || gotEv.Data.Image != nil {
		t.Fatalf("panicking PendingImage + Text: op=%v drops=%d text=%q img=%v",
			op, drops, gotEv.Data.Text, gotEv.Data.Image)
	}

	// 2. Panicking PendingImage.Image() alone yields DragNone without leaking handles or panicking.
	op = hc.win.deliverExternalDrag(platform.ExternalDragEvent{
		Kind:       platform.ExternalDragDrop,
		X:          20,
		Y:          20,
		Formats:    platform.ClipboardImage,
		Allowed:    platform.DragCopy,
		AllowedSet: true,
		Data:       platform.ClipboardData{Image: panicImg},
	})
	if op != platform.DragNone || drops != 1 {
		t.Fatalf("panicking PendingImage alone: op=%v drops=%d, want DragNone, 1", op, drops)
	}
}

func TestExternalDropAbortsWhenDropSeqAdvancesMidReentry(t *testing.T) {
	t.Parallel()
	t.Run("stream_path_reentry_leave_advances_drop_seq", func(t *testing.T) {
		t.Parallel()
		var hc *headlessCore
		var drops int
		root := Div().ID("zone").
			Style(NewStyle().Width(100).Height(100).Build()).
			OnExternalDragOver(func(_ *Cx, _ ExternalDropEvent) DropOperation {
				return DropCopy
			}).
			OnExternalDrop(DataFormatFiles, func(_ *Cx, ev ExternalDropEvent) bool {
				drops++
				_ = ev.Data.Close()
				return true
			})
		hc, _, _ = newExtTestHeadless(t, root)

		if op := hc.DragExternalAt(20, 20, uint16(DataFormatFiles), uint8(DropCopy), true); DropOperation(op) != DropCopy {
			t.Fatalf("hover op = %v, want DropCopy", DropOperation(op))
		}
		seqBefore := hc.win.input.extDrag.dropSeq
		reenterSpy := &extSpyFile{
			name: "seq-leave.txt",
			onPath: func(int32) string {
				hc.LeaveExternalDrag()
				return "/tmp/seq-leave.txt"
			},
		}
		peerSpy := &extSpyFile{name: "peer.txt", path: "/tmp/peer.txt"}
		op := hc.win.deliverExternalDrag(platform.ExternalDragEvent{
			Kind:        platform.ExternalDragDrop,
			X:           20,
			Y:           20,
			Formats:     platform.ClipboardFiles,
			Allowed:     platform.DragCopy,
			AllowedSet:  true,
			Data:        platform.ClipboardData{Files: []string{"/tmp/local-seq.txt"}},
			FileHandles: []platform.FileHandle{reenterSpy, peerSpy},
		})
		if op != platform.DragNone || drops != 0 {
			t.Fatalf("dropSeq advance during Path(): op=%v drops=%d, want DragNone, 0", op, drops)
		}
		if hc.win.input.extDrag.dropSeq == seqBefore {
			t.Fatalf("expected dropSeq to advance from %d", seqBefore)
		}
		if reenterSpy.closeCalls.Load() != 1 || peerSpy.closeCalls.Load() != 1 {
			t.Fatalf("handles not closed on dropSeq abort: reenter=%d peer=%d, want 1, 1",
				reenterSpy.closeCalls.Load(), peerSpy.closeCalls.Load())
		}
	})

	t.Run("image_getter_reentry_new_drop_advances_drop_seq", func(t *testing.T) {
		t.Parallel()
		var hc *headlessCore
		var drops int
		root := Div().ID("zone").
			Style(NewStyle().Width(100).Height(100).Build()).
			OnExternalDragOver(func(_ *Cx, _ ExternalDropEvent) DropOperation {
				return DropCopy
			}).
			OnExternalDrop(DataFormatText|DataFormatImage, func(_ *Cx, _ ExternalDropEvent) bool {
				drops++
				return true
			})
		hc, _, _ = newExtTestHeadless(t, root)

		if op := hc.DragExternalAt(20, 20, uint16(DataFormatText|DataFormatImage), uint8(DropCopy), true); DropOperation(op) != DropCopy {
			t.Fatalf("hover op = %v, want DropCopy", DropOperation(op))
		}
		validImg := image.NewRGBA(image.Rect(0, 0, 2, 2))
		reenterImg := &hookPendingImage{
			onImage: func() image.Image {
				_ = hc.win.deliverExternalDrag(platform.ExternalDragEvent{
					Kind:       platform.ExternalDragDrop,
					X:          20,
					Y:          20,
					Formats:    platform.ClipboardText,
					Allowed:    platform.DragCopy,
					AllowedSet: true,
					Data:       platform.ClipboardData{Text: "nested", HasText: true},
				})
				return validImg
			},
		}
		op := hc.win.deliverExternalDrag(platform.ExternalDragEvent{
			Kind:       platform.ExternalDragDrop,
			X:          20,
			Y:          20,
			Formats:    platform.ClipboardText | platform.ClipboardImage,
			Allowed:    platform.DragCopy,
			AllowedSet: true,
			Data: platform.ClipboardData{
				Text:    "outer",
				HasText: true,
				Image:   reenterImg,
			},
		})
		if op != platform.DragNone || drops != 0 {
			t.Fatalf("dropSeq advance during Image(): op=%v drops=%d, want DragNone, 0", op, drops)
		}
	})
}
