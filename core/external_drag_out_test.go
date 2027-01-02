package core

import (
	"context"
	"errors"
	"image"
	"image/color"
	"io/fs"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/linuxsong/ambi/internal/corebridge"
	"github.com/linuxsong/ambi/internal/platform"
)

type extDragMockPlatform struct {
	stubPlainPlatform
	mu        sync.Mutex
	calls     int
	lastCtx   context.Context
	lastData  platform.ClipboardData
	lastAllow platform.DragOperation
	lastDone  func(platform.DragOperation)
	onStart   func(ctx context.Context, w platform.Window, d platform.ClipboardData, allowed platform.DragOperation, done func(platform.DragOperation)) error
}

func (p *extDragMockPlatform) StartExternalDrag(
	ctx context.Context,
	w platform.Window,
	d platform.ClipboardData,
	allowed platform.DragOperation,
	done func(platform.DragOperation),
) error {
	p.mu.Lock()
	p.calls++
	p.lastCtx = ctx
	p.lastData = d
	p.lastAllow = allowed
	p.lastDone = done
	fn := p.onStart
	p.mu.Unlock()
	if fn != nil {
		return fn(ctx, w, d, allowed, done)
	}
	return nil
}

func newExtDragOutTestHC(t *testing.T, plat platform.Platform, root Element) (*headlessCore, *[]error, *sync.Mutex) {
	t.Helper()
	var mu sync.Mutex
	var errs []error
	app := NewApp()
	app.plat = plat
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

func startPrimaryMouseDrag(w *Window, start, end Point) {
	w.sendPointer(PointerEvent{
		Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID,
		Primary: true, Button: PointerButtonPrimary, Position: start,
	})
	w.sendPointer(PointerEvent{
		Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID,
		Primary: true, Buttons: PointerButtonsPrimary, Position: end,
	})
}

func TestExternalDraggableSecondaryChordUpPreservesPrimaryPending(t *testing.T) {
	t.Parallel()
	plat := &extDragMockPlatform{}
	root := Div().ID("src").
		Style(NewStyle().Width(100).Height(100).Build()).
		ExternalDraggable(func(*Cx) (DataPackage, DropOperation) {
			return DataPackage{Text: "chord", hasText: true}, DropCopy
		}, nil)
	hc, _, _ := newExtDragOutTestHC(t, plat, root)

	// Primary down arms extOutPending.
	hc.win.sendPointer(PointerEvent{
		Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID,
		Primary: true, Button: PointerButtonPrimary, Position: Point{X: 20, Y: 20},
	})
	if !hc.win.input.extOutPending.active {
		t.Fatal("expected extOutPending armed on primary down")
	}
	// Secondary chord Down + Up MUST NOT clear Primary extOutPending.
	hc.win.sendPointer(PointerEvent{
		Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID,
		Primary: true, Button: PointerButtonSecondary, Position: Point{X: 20, Y: 20},
	})
	hc.win.sendPointer(PointerEvent{
		Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID,
		Primary: true, Button: PointerButtonSecondary, Position: Point{X: 20, Y: 20},
	})
	if !hc.win.input.extOutPending.active {
		t.Fatal("secondary chord Up cleared primary extOutPending")
	}
	// Moving primary past drag threshold starts external drag.
	hc.win.sendPointer(PointerEvent{
		Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID,
		Primary: true, Buttons: PointerButtonsPrimary, Position: Point{X: 40, Y: 40},
	})
	if plat.calls != 1 {
		t.Fatalf("StartExternalDrag calls = %d, want 1", plat.calls)
	}
	plat.lastDone(platform.DragCopy)
	hc.Settle()
}

func TestExternalDraggableStartErrorRollsBackSessionAndFlags(t *testing.T) {
	t.Parallel()
	wantErr := errors.New("os drag refused")
	failFirst := true
	plat := &extDragMockPlatform{
		onStart: func(context.Context, platform.Window, platform.ClipboardData, platform.DragOperation, func(platform.DragOperation)) error {
			if failFirst {
				failFirst = false
				return wantErr
			}
			return nil
		},
	}
	fileA := &spyFileHandle{name: "a.txt", path: "/tmp/a.txt"}
	fileB := &spyFileHandle{name: "b.txt", path: "/tmp/b.txt"}
	attempt := 0
	endCalls := 0
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	img.SetRGBA(0, 0, color.RGBA{R: 10, G: 20, B: 30, A: 255})
	root := Div().ID("src").
		Style(NewStyle().Width(100).Height(100).
			Dragging(NewStyle().Background(ColorAccent).Build()).Build()).
		ExternalDraggable(func(*Cx) (DataPackage, DropOperation) {
			attempt++
			if attempt == 1 {
				return DataPackage{Files: []FileHandle{fileA}, Image: img}, DropCopy
			}
			return DataPackage{Files: []FileHandle{fileB}}, DropCopy
		}, func(_ *Cx, _ DropOperation) {
			endCalls++
		})
	hc, errs, mu := newExtDragOutTestHC(t, plat, root)
	id, _ := hc.win.pipeline.tree.lookupByID("src")

	startPrimaryMouseDrag(hc.win, Point{X: 20, Y: 20}, Point{X: 40, Y: 40})
	if hc.app.hasActiveExternalDragOut() || len(hc.app.extDragOuts) != 0 {
		t.Fatalf("failed StartExternalDrag leaked session: active=%v len=%d", hc.app.hasActiveExternalDragOut(), len(hc.app.extDragOuts))
	}
	if hc.win.pipeline.tree.arena.resolve(id).flags&flagHasDragging != 0 {
		t.Fatal("failed StartExternalDrag leaked flagHasDragging")
	}
	if plat.lastCtx.Err() == nil {
		t.Fatal("failed StartExternalDrag did not cancel opCtx")
	}
	if fileA.closeCalls.Load() != 1 || endCalls != 0 {
		t.Fatalf("rollback fileA closed=%d endCalls=%d, want 1, 0", fileA.closeCalls.Load(), endCalls)
	}
	mu.Lock()
	gotErrs := append([]error(nil), (*errs)...)
	mu.Unlock()
	if len(gotErrs) != 1 || !errors.Is(gotErrs[0], wantErr) {
		t.Fatalf("recorded errors = %v, want %v", gotErrs, wantErr)
	}

	// Subsequent drag must start cleanly after rollback.
	hc.win.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Primary: true, Button: PointerButtonPrimary, Position: Point{X: 40, Y: 40}})
	startPrimaryMouseDrag(hc.win, Point{X: 20, Y: 20}, Point{X: 40, Y: 40})
	if plat.calls != 2 || !hc.app.hasActiveExternalDragOut() {
		t.Fatalf("subsequent drag calls=%d active=%v, want 2, true", plat.calls, hc.app.hasActiveExternalDragOut())
	}
	plat.lastDone(platform.DragCopy)
	hc.Settle()
	if fileB.closeCalls.Load() != 1 || endCalls != 1 {
		t.Fatalf("second drag fileB closed=%d endCalls=%d, want 1, 1", fileB.closeCalls.Load(), endCalls)
	}
}

func TestExternalDraggableStartPanicUnregistersAndCloses(t *testing.T) {
	t.Parallel()
	plat := &extDragMockPlatform{
		onStart: func(context.Context, platform.Window, platform.ClipboardData, platform.DragOperation, func(platform.DragOperation)) error {
			panic("platform drag crash")
		},
	}
	fileA := &spyFileHandle{name: "panic.txt", path: "/tmp/panic.txt"}
	endCalls := 0
	root := Div().ID("src").
		Style(NewStyle().Width(100).Height(100).Build()).
		ExternalDraggable(func(*Cx) (DataPackage, DropOperation) {
			return DataPackage{Files: []FileHandle{fileA}}, DropCopy
		}, func(_ *Cx, _ DropOperation) {
			endCalls++
		})
	hc, _, _ := newExtDragOutTestHC(t, plat, root)
	id, _ := hc.win.pipeline.tree.lookupByID("src")

	var recovered any
	func() {
		defer func() { recovered = recover() }()
		startPrimaryMouseDrag(hc.win, Point{X: 20, Y: 20}, Point{X: 40, Y: 40})
	}()
	if recovered != "platform drag crash" {
		t.Fatalf("recovered panic = %v, want platform drag crash", recovered)
	}
	if hc.app.hasActiveExternalDragOut() || len(hc.app.extDragOuts) != 0 {
		t.Fatalf("panic leaked session: active=%v len=%d", hc.app.hasActiveExternalDragOut(), len(hc.app.extDragOuts))
	}
	if hc.win.pipeline.tree.arena.resolve(id).flags&flagHasDragging != 0 {
		t.Fatal("panic leaked flagHasDragging")
	}
	if fileA.closeCalls.Load() != 1 || endCalls != 0 {
		t.Fatalf("panic rollback: fileA closed=%d endCalls=%d, want 1, 0", fileA.closeCalls.Load(), endCalls)
	}
	if plat.lastCtx.Err() == nil {
		t.Fatal("panic rollback did not cancel opCtx")
	}
}

func TestExternalDraggableHeadlessRejectsArbitraryStreamWithoutBlockingRead(t *testing.T) {
	t.Parallel()
	// Arbitrary stream whose OpenRead blocks forever on unclosed channel (simulating Web reader deadlock).
	blockCh := make(chan struct{})
	blockingStream := &spyFileHandle{name: "web.bin", size: 128, blockRead: blockCh}
	localFirst := &spyFileHandle{name: "first.txt", path: "/tmp/first.txt"}
	endCalls := 0
	var payload DataPackage

	root := Div().ID("src").
		Style(NewStyle().Width(100).Height(100).Build()).
		ExternalDraggable(func(*Cx) (DataPackage, DropOperation) {
			return payload, DropCopy
		}, func(_ *Cx, _ DropOperation) {
			endCalls++
		})
	hc, _, _ := newExtDragOutTestHC(t, nil, root)
	id, _ := hc.win.pipeline.tree.lookupByID("src")

	// 1. Arbitrary external stream rejected with ErrUnsupported without calling OpenRead().
	payload = DataPackage{Files: []FileHandle{localFirst, blockingStream}}
	_, _, err := hc.TriggerExternalDragNode(uint64(id), uint8(DropCopy))
	if !errors.Is(err, ErrUnsupported) {
		t.Fatalf("arbitrary stream err = %v, want ErrUnsupported", err)
	}
	if blockingStream.openCalls.Load() != 0 {
		t.Fatalf("OpenRead called %d times on arbitrary stream, want 0", blockingStream.openCalls.Load())
	}
	if localFirst.closeCalls.Load() != 1 || blockingStream.closeCalls.Load() != 1 || endCalls != 0 {
		t.Fatalf("rollback counts: local=%d stream=%d end=%d, want 1, 1, 0",
			localFirst.closeCalls.Load(), blockingStream.closeCalls.Load(), endCalls)
	}

	// 2. Trusted *memFileHandle and path handle succeed with zero OpenRead calls and deep-copied bytes.
	memSrc := &memFileHandle{name: "note.txt", mimeType: "text/plain", data: []byte("hello")}
	payload = DataPackage{Files: []FileHandle{LocalFile("/tmp/ok.txt"), memSrc}}
	rawSnap, allowed, err := hc.TriggerExternalDragNode(uint64(id), uint8(DropCopy))
	if err != nil || DropOperation(allowed) != DropCopy {
		t.Fatalf("trusted handles failed: allowed=%v err=%v", allowed, err)
	}
	snap := rawSnap.(DataPackage)
	if len(snap.Files) != 2 || !memSrc.closed.Load() || endCalls != 1 {
		t.Fatalf("snap files=%d memClosed=%v endCalls=%d", len(snap.Files), memSrc.closed.Load(), endCalls)
	}
	_ = closeFilesWithPanicIsolation(snap.Files)

	// 3. Closed *memFileHandle fails with fs.ErrClosed; oversized fails with ErrDataTooLarge.
	closedMem := &memFileHandle{name: "closed.txt", data: []byte("x")}
	closedMem.closed.Store(true)
	payload = DataPackage{Files: []FileHandle{closedMem}}
	if _, _, err := hc.TriggerExternalDragNode(uint64(id), uint8(DropCopy)); !errors.Is(err, fs.ErrClosed) {
		t.Fatalf("closed memFileHandle err = %v, want fs.ErrClosed", err)
	}
	hugeMem := &memFileHandle{name: "huge.bin", data: make([]byte, platform.MaxDataPackageBytes+1)}
	payload = DataPackage{Files: []FileHandle{hugeMem}}
	if _, _, err := hc.TriggerExternalDragNode(uint64(id), uint8(DropCopy)); !errors.Is(err, ErrDataTooLarge) {
		t.Fatalf("oversized memFileHandle err = %v, want ErrDataTooLarge", err)
	}
}

func TestExternalDraggableHeadlessProviderReentryReturnsUnavailable(t *testing.T) {
	t.Parallel()
	var hc *headlessCore
	var reentryErr error
	var id NodeID
	root := Div().ID("src").
		Style(NewStyle().Width(100).Height(100).Build()).
		ExternalDraggable(func(*Cx) (DataPackage, DropOperation) {
			_, _, reentryErr = hc.TriggerExternalDragNode(uint64(id), uint8(DropCopy))
			return DataPackage{Text: "ok", hasText: true}, DropCopy
		}, nil)
	hc, _, _ = newExtDragOutTestHC(t, nil, root)
	id, _ = hc.win.pipeline.tree.lookupByID("src")

	_, _, err := hc.TriggerExternalDragNode(uint64(id), uint8(DropCopy))
	if err != nil {
		t.Fatalf("outer trigger err = %v, want nil", err)
	}
	if !errors.Is(reentryErr, ErrUnavailable) {
		t.Fatalf("reentrant trigger err = %v, want ErrUnavailable", reentryErr)
	}
}

func TestExternalDraggableNativeRejectsPathlessVirtualHandle(t *testing.T) {
	t.Parallel()
	plat := &extDragMockPlatform{}
	virtualFile := &spyFileHandle{name: "virtual.bin", path: ""}
	root := Div().ID("src").
		Style(NewStyle().Width(100).Height(100).Build()).
		ExternalDraggable(func(*Cx) (DataPackage, DropOperation) {
			return DataPackage{Files: []FileHandle{virtualFile}}, DropCopy
		}, nil)
	hc, errs, mu := newExtDragOutTestHC(t, plat, root)

	startPrimaryMouseDrag(hc.win, Point{X: 20, Y: 20}, Point{X: 40, Y: 40})
	if plat.calls != 0 {
		t.Fatalf("StartExternalDrag called %d times for pathless handle, want 0", plat.calls)
	}
	if virtualFile.closeCalls.Load() != 1 {
		t.Fatalf("virtualFile closeCalls = %d, want 1", virtualFile.closeCalls.Load())
	}
	mu.Lock()
	gotErrs := append([]error(nil), (*errs)...)
	mu.Unlock()
	if len(gotErrs) != 1 || !errors.Is(gotErrs[0], ErrUnsupported) {
		t.Fatalf("recorded errors = %v, want ErrUnsupported", gotErrs)
	}
}

func TestExternalDraggableNestedInsideOnDragSingleStart(t *testing.T) {
	t.Parallel()
	plat := &extDragMockPlatform{}
	var outerInAppStarts, innerInAppStarts int
	root := Column(
		// Case 1: Outer OnDrag + Inner ExternalDraggable -> dragging inner starts ONLY external drag.
		Div().ID("outerDrag").
			Style(NewStyle().Width(100).Height(60).Build()).
			OnDrag(func(_ *Cx, ev DragEvent) {
				if ev.Phase == DragStart {
					outerInAppStarts++
				}
			}).
			Children(
				Div().ID("innerExt").
					Style(NewStyle().Width(60).Height(40).Build()).
					ExternalDraggable(func(*Cx) (DataPackage, DropOperation) {
						return DataPackage{Text: "inner-ext", hasText: true}, DropCopy
					}, nil),
			),
		// Case 2: Outer ExternalDraggable + Inner OnDrag -> dragging inner starts ONLY in-app drag.
		Div().ID("outerExt").
			Style(NewStyle().Width(100).Height(60).Build()).
			ExternalDraggable(func(*Cx) (DataPackage, DropOperation) {
				return DataPackage{Text: "outer-ext", hasText: true}, DropCopy
			}, nil).
			Children(
				Div().ID("innerDrag").
					Style(NewStyle().Width(60).Height(40).Build()).
					OnDrag(func(_ *Cx, ev DragEvent) {
						if ev.Phase == DragStart {
							innerInAppStarts++
						}
					}),
			),
	)
	hc, _, _ := newExtDragOutTestHC(t, plat, root)

	startPrimaryMouseDrag(hc.win, Point{X: 15, Y: 15}, Point{X: 35, Y: 15})
	if plat.calls != 1 || outerInAppStarts != 0 {
		t.Fatalf("case 1: extCalls=%d outerInAppStarts=%d, want 1, 0", plat.calls, outerInAppStarts)
	}
	plat.lastDone(platform.DragCopy)
	hc.win.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Primary: true, Button: PointerButtonPrimary, Position: Point{X: 35, Y: 15}})
	hc.Settle()

	startPrimaryMouseDrag(hc.win, Point{X: 15, Y: 75}, Point{X: 35, Y: 75})
	if plat.calls != 1 || innerInAppStarts != 1 {
		t.Fatalf("case 2: extCalls=%d innerInAppStarts=%d, want 1, 1", plat.calls, innerInAppStarts)
	}
}

func TestExternalDraggableConcurrentPrimaryPointerFirstPendingWins(t *testing.T) {
	t.Parallel()
	plat := &extDragMockPlatform{}
	var startedFrom string
	root := Column(
		Div().ID("a").
			Style(NewStyle().Width(100).Height(50).Build()).
			ExternalDraggable(func(*Cx) (DataPackage, DropOperation) {
				startedFrom = "a"
				return DataPackage{Text: "a", hasText: true}, DropCopy
			}, nil),
		Div().ID("b").
			Style(NewStyle().Width(100).Height(50).Build()).
			ExternalDraggable(func(*Cx) (DataPackage, DropOperation) {
				startedFrom = "b"
				return DataPackage{Text: "b", hasText: true}, DropCopy
			}, nil),
	)
	hc, _, _ := newExtDragOutTestHC(t, plat, root)

	// Mouse primary down on A arms extOutPending first.
	hc.win.sendPointer(PointerEvent{
		Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID,
		Primary: true, Button: PointerButtonPrimary, Position: Point{X: 20, Y: 20},
	})
	// Concurrent touch primary down on B must not overwrite A's pending arm.
	hc.win.sendPointer(PointerEvent{
		Phase: PointerDown, Type: PointerTouch, PointerID: 7,
		Primary: true, Button: PointerButtonPrimary, Position: Point{X: 20, Y: 70},
	})
	// Moving touch past threshold must not start B.
	hc.win.sendPointer(PointerEvent{
		Phase: PointerMove, Type: PointerTouch, PointerID: 7,
		Primary: true, Buttons: PointerButtonsPrimary, Position: Point{X: 50, Y: 70},
	})
	if plat.calls != 0 {
		t.Fatalf("touch hijacked mouse pending drag: calls=%d", plat.calls)
	}
	// Moving mouse past threshold starts A.
	hc.win.sendPointer(PointerEvent{
		Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID,
		Primary: true, Buttons: PointerButtonsPrimary, Position: Point{X: 50, Y: 20},
	})
	if plat.calls != 1 || startedFrom != "a" {
		t.Fatalf("started calls=%d from=%q, want 1, a", plat.calls, startedFrom)
	}
	plat.lastDone(platform.DragCopy)
	hc.Settle()
}

func TestExternalDraggableHeadlessTriggerAfterHideShow(t *testing.T) {
	t.Parallel()
	reenterHideShow := false
	var hc *headlessCore
	var endChosen DropOperation
	fileReenter := &spyFileHandle{name: "r.txt", path: "/tmp/r.txt"}

	root := Div().ID("src").
		Style(NewStyle().Width(100).Height(100).
			Dragging(NewStyle().Background(ColorAccent).Build()).Build()).
		ExternalDraggable(func(*Cx) (DataPackage, DropOperation) {
			if reenterHideShow {
				hc.win.hide()
				hc.win.show()
				return DataPackage{Files: []FileHandle{fileReenter}}, DropCopy
			}
			return DataPackage{Text: "after-show", hasText: true}, DropCopy | DropMove
		}, func(_ *Cx, chosen DropOperation) {
			endChosen = chosen
		})
	hc, _, _ = newExtDragOutTestHC(t, nil, root)
	id, _ := hc.win.pipeline.tree.lookupByID("src")

	// Historical Hide + Show increments hideGen; subsequent TriggerExternalDragNode MUST succeed!
	hc.win.hide()
	hc.win.show()
	hc.Settle()
	rawSnap, allowed, err := hc.TriggerExternalDragNode(uint64(id), uint8(DropMove))
	if err != nil || DropOperation(allowed) != DropCopy|DropMove || endChosen != DropMove {
		t.Fatalf("trigger after Hide+Show: allowed=%v endChosen=%v err=%v", allowed, endChosen, err)
	}
	if snap := rawSnap.(DataPackage); snap.Text != "after-show" {
		t.Fatalf("snap.Text = %q, want after-show", snap.Text)
	}
	if hc.win.pipeline.tree.arena.resolve(id).flags&flagHasDragging != 0 {
		t.Fatal("flagHasDragging must be cleared after TriggerExternalDragNode completes")
	}

	// Reentrant Hide + Show INSIDE provider MUST cancel and close files.
	reenterHideShow = true
	if _, _, err := hc.TriggerExternalDragNode(uint64(id), uint8(DropCopy)); !errors.Is(err, ErrCanceled) {
		t.Fatalf("reentrant Hide+Show err = %v, want ErrCanceled", err)
	}
	if fileReenter.closeCalls.Load() != 1 {
		t.Fatalf("fileReenter closeCalls = %d, want 1", fileReenter.closeCalls.Load())
	}
}

func TestExternalDraggableRetireAllAndCtrlClickGuards(t *testing.T) {
	t.Parallel()
	plat := &extDragMockPlatform{}
	root := Div().ID("src").
		Style(NewStyle().Width(100).Height(100).Build()).
		ExternalDraggable(func(*Cx) (DataPackage, DropOperation) {
			return DataPackage{Text: "x", hasText: true}, DropCopy
		}, nil)
	hc, _, _ := newExtDragOutTestHC(t, plat, root)

	// 1. Ctrl+Primary context-menu trigger must not arm extOutPending.
	hc.win.input.ctrlPrimaryContextMenu = true
	hc.win.sendPointer(PointerEvent{
		Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID,
		Primary: true, Button: PointerButtonPrimary, Modifiers: ModifierControl, Position: Point{X: 20, Y: 20},
	})
	if hc.win.input.extOutPending.active {
		t.Fatal("Ctrl+Primary context menu trigger armed extOutPending")
	}
	hc.win.sendPointer(PointerEvent{
		Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID,
		Primary: true, Button: PointerButtonPrimary, Modifiers: ModifierControl, Position: Point{X: 20, Y: 20},
	})
	hc.win.input.ctrlPrimaryContextMenu = false

	// 2. retireAll (via setActive(false)) clears armed extOutPending.
	hc.win.sendPointer(PointerEvent{
		Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID,
		Primary: true, Button: PointerButtonPrimary, Position: Point{X: 20, Y: 20},
	})
	if !hc.win.input.extOutPending.active {
		t.Fatal("expected extOutPending armed")
	}
	hc.win.setActive(false)
	if hc.win.input.extOutPending.active {
		t.Fatal("retireAll did not clear extOutPending")
	}
	hc.win.setActive(true)

	// 3. Single-button cancel for Secondary preserves Primary extOutPending; Primary cancel clears it.
	hc.win.sendPointer(PointerEvent{
		Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID,
		Primary: true, Button: PointerButtonPrimary, Position: Point{X: 20, Y: 20},
	})
	hc.win.sendPointer(PointerEvent{
		Phase: PointerCancel, Type: PointerMouse, PointerID: MousePointerID,
		Primary: true, Button: PointerButtonSecondary, Position: Point{X: 20, Y: 20},
	})
	if !hc.win.input.extOutPending.active {
		t.Fatal("secondary single-button cancel cleared primary extOutPending")
	}
	hc.win.sendPointer(PointerEvent{
		Phase: PointerCancel, Type: PointerMouse, PointerID: MousePointerID,
		Primary: true, Button: PointerButtonPrimary, Position: Point{X: 20, Y: 20},
	})
	if hc.win.input.extOutPending.active {
		t.Fatal("primary single-button cancel did not clear extOutPending")
	}
	if plat.calls != 0 {
		t.Fatalf("unexpected StartExternalDrag calls = %d", plat.calls)
	}
}

func TestExternalDraggableConflictNoElementMutationAndOracleClean(t *testing.T) {
	t.Parallel()
	withConflict := NewState(true)
	tick := NewState(0)
	var lastDiv *DivElement

	root := Func(func(cx *Cx) Element {
		_ = tick.Get(cx)
		d := Div().ID("both").
			Style(NewStyle().Width(100).Height(100).Build()).
			ExternalDraggable(func(*Cx) (DataPackage, DropOperation) {
				return DataPackage{Text: "x", hasText: true}, DropCopy
			}, nil)
		if withConflict.Get(cx) {
			d.OnDrag(func(*Cx, DragEvent) {})
		}
		lastDiv = d
		return d
	})
	hc, errs, mu := newExtDragOutTestHC(t, nil, root)
	hc.win.pipeline.verifyIncremental = true

	// Conflict reported exactly once on first reconcile and never mutated DivElement.interact.extDnd.
	if lastDiv.interact.extDnd.conflictReported {
		t.Fatal("reconcile mutated DivElement.interact.extDnd.conflictReported")
	}
	// Re-rendering with same conflict stays deduped and passes incremental oracle cleanly.
	tick.Set(1)
	hc.Frame()
	mu.Lock()
	count1 := len(*errs)
	mu.Unlock()
	if count1 != 1 || !errors.Is((*errs)[0], errConflictDragAndExternalDrag) {
		t.Fatalf("conflict errors = %v, want 1 errConflictDragAndExternalDrag", *errs)
	}

	// Resolving conflict clears conflictReported; reintroducing conflict reports a second time.
	withConflict.Set(false)
	hc.Frame()
	withConflict.Set(true)
	hc.Frame()
	mu.Lock()
	count2 := len(*errs)
	mu.Unlock()
	if count2 != 2 {
		t.Fatalf("conflict errors after resolve+reintroduce = %d, want 2", count2)
	}
}

func TestExternalDraggableProviderReentryCloseWindowAndAppNoLeak(t *testing.T) {
	t.Parallel()
	// Case A: Provider closes non-ownsApp window while App lives.
	t.Run("close_window", func(t *testing.T) {
		t.Parallel()
		plat := &extDragMockPlatform{}
		app := NewApp()
		app.plat = plat
		defer app.closeApp()
		fileA := &spyFileHandle{name: "w.txt", path: "/tmp/w.txt"}
		var hc *headlessCore
		root := Div().ID("src").
			Style(NewStyle().Width(100).Height(100).Build()).
			ExternalDraggable(func(*Cx) (DataPackage, DropOperation) {
				hc.Close()
				return DataPackage{Files: []FileHandle{fileA}}, DropCopy
			}, nil)
		hc = newHeadlessCore(corebridge.HeadlessConfig{App: app, Root: root, Width: 200, Height: 200})
		hc.Frame()
		startPrimaryMouseDrag(hc.win, Point{X: 20, Y: 20}, Point{X: 40, Y: 40})
		if plat.calls != 0 || fileA.closeCalls.Load() != 1 || app.hasActiveExternalDragOut() {
			t.Fatalf("close_window leak: calls=%d closed=%d active=%v", plat.calls, fileA.closeCalls.Load(), app.hasActiveExternalDragOut())
		}
	})

	// Case B: Provider closes App.
	t.Run("close_app", func(t *testing.T) {
		t.Parallel()
		plat := &extDragMockPlatform{}
		fileA := &spyFileHandle{name: "a.txt", path: "/tmp/a.txt"}
		var hc *headlessCore
		root := Div().ID("src").
			Style(NewStyle().Width(100).Height(100).Build()).
			ExternalDraggable(func(*Cx) (DataPackage, DropOperation) {
				hc.app.closeApp()
				return DataPackage{Files: []FileHandle{fileA}}, DropCopy
			}, nil)
		hc, _, _ = newExtDragOutTestHC(t, plat, root)
		startPrimaryMouseDrag(hc.win, Point{X: 20, Y: 20}, Point{X: 40, Y: 40})
		if plat.calls != 0 || fileA.closeCalls.Load() != 1 || hc.app.hasActiveExternalDragOut() {
			t.Fatalf("close_app leak: calls=%d closed=%d active=%v", plat.calls, fileA.closeCalls.Load(), hc.app.hasActiveExternalDragOut())
		}
	})
}

func TestExternalDraggablePathReentryCloseWindowAndAppNoLeak(t *testing.T) {
	t.Parallel()
	img := image.NewNRGBA(image.Rect(0, 0, 2, 2))
	img.Set(0, 0, color.NRGBA{R: 255, A: 255})

	t.Run("native_close_window", func(t *testing.T) {
		t.Parallel()
		plat := &extDragMockPlatform{}
		app := NewApp()
		app.plat = plat
		defer app.closeApp()
		var hc *headlessCore
		fileA := &spyFileHandle{
			name: "pw.txt",
			onPath: func(int32) string {
				hc.Close()
				return "/tmp/pw.txt"
			},
		}
		root := Div().ID("src").
			Style(NewStyle().Width(100).Height(100).Build()).
			ExternalDraggable(func(*Cx) (DataPackage, DropOperation) {
				return DataPackage{Image: img, Files: []FileHandle{fileA}}, DropCopy
			}, nil)
		hc = newHeadlessCore(corebridge.HeadlessConfig{App: app, Root: root, Width: 200, Height: 200})
		hc.Frame()
		startPrimaryMouseDrag(hc.win, Point{X: 20, Y: 20}, Point{X: 40, Y: 40})
		if plat.calls != 0 || fileA.closeCalls.Load() != 1 || app.hasActiveExternalDragOut() || len(app.clipboard.activeImages) != 0 {
			t.Fatalf("native_close_window leak: calls=%d closed=%d active=%v imgs=%d",
				plat.calls, fileA.closeCalls.Load(), app.hasActiveExternalDragOut(), len(app.clipboard.activeImages))
		}
	})

	t.Run("native_close_app", func(t *testing.T) {
		t.Parallel()
		plat := &extDragMockPlatform{}
		var hc *headlessCore
		fileA := &spyFileHandle{
			name: "pa.txt",
			onPath: func(int32) string {
				hc.app.closeApp()
				return "/tmp/pa.txt"
			},
		}
		root := Div().ID("src").
			Style(NewStyle().Width(100).Height(100).Build()).
			ExternalDraggable(func(*Cx) (DataPackage, DropOperation) {
				return DataPackage{Image: img, Files: []FileHandle{fileA}}, DropCopy
			}, nil)
		hc, _, _ = newExtDragOutTestHC(t, plat, root)
		startPrimaryMouseDrag(hc.win, Point{X: 20, Y: 20}, Point{X: 40, Y: 40})
		if plat.calls != 0 || fileA.closeCalls.Load() != 1 || hc.app.hasActiveExternalDragOut() || len(hc.app.clipboard.activeImages) != 0 {
			t.Fatalf("native_close_app leak: calls=%d closed=%d active=%v imgs=%d",
				plat.calls, fileA.closeCalls.Load(), hc.app.hasActiveExternalDragOut(), len(hc.app.clipboard.activeImages))
		}
	})

	t.Run("headless_close_window", func(t *testing.T) {
		t.Parallel()
		app := NewApp()
		defer app.closeApp()
		var hc *headlessCore
		fileA := &spyFileHandle{
			name: "hpw.txt",
			onPath: func(int32) string {
				hc.Close()
				return "/tmp/hpw.txt"
			},
		}
		root := Div().ID("src").
			Style(NewStyle().Width(100).Height(100).Build()).
			ExternalDraggable(func(*Cx) (DataPackage, DropOperation) {
				return DataPackage{Files: []FileHandle{fileA}}, DropCopy
			}, nil)
		hc = newHeadlessCore(corebridge.HeadlessConfig{App: app, Root: root, Width: 200, Height: 200})
		hc.Frame()
		srcID, _ := hc.win.pipeline.tree.lookupByID("src")
		_, _, err := hc.TriggerExternalDragNode(uint64(srcID), uint8(DropCopy))
		if !errors.Is(err, ErrCanceled) {
			t.Fatalf("headless_close_window err = %v, want ErrCanceled", err)
		}
		if fileA.closeCalls.Load() != 1 || app.hasActiveExternalDragOut() {
			t.Fatalf("headless_close_window leak: closed=%d active=%v", fileA.closeCalls.Load(), app.hasActiveExternalDragOut())
		}
	})

	t.Run("headless_close_app", func(t *testing.T) {
		t.Parallel()
		var hc *headlessCore
		fileA := &spyFileHandle{
			name: "hpa.txt",
			onPath: func(int32) string {
				hc.app.closeApp()
				return "/tmp/hpa.txt"
			},
		}
		root := Div().ID("src").
			Style(NewStyle().Width(100).Height(100).Build()).
			ExternalDraggable(func(*Cx) (DataPackage, DropOperation) {
				return DataPackage{Files: []FileHandle{fileA}}, DropCopy
			}, nil)
		hc, _, _ = newExtDragOutTestHC(t, nil, root)
		srcID, _ := hc.win.pipeline.tree.lookupByID("src")
		_, _, err := hc.TriggerExternalDragNode(uint64(srcID), uint8(DropCopy))
		if !errors.Is(err, ErrCanceled) {
			t.Fatalf("headless_close_app err = %v, want ErrCanceled", err)
		}
		if fileA.closeCalls.Load() != 1 || hc.app.hasActiveExternalDragOut() {
			t.Fatalf("headless_close_app leak: closed=%d active=%v", fileA.closeCalls.Load(), hc.app.hasActiveExternalDragOut())
		}
	})
}

func TestExternalDraggablePreservesExplicitEmptyTextHasText(t *testing.T) {
	t.Parallel()
	plat := &extDragMockPlatform{}
	root := Div().ID("src").
		Style(NewStyle().Width(100).Height(100).Build()).
		ExternalDraggable(func(*Cx) (DataPackage, DropOperation) {
			return DataPackage{Text: "", hasText: true}, DropCopy
		}, nil)
	hc, _, _ := newExtDragOutTestHC(t, plat, root)

	startPrimaryMouseDrag(hc.win, Point{X: 20, Y: 20}, Point{X: 40, Y: 40})
	if plat.calls != 1 {
		t.Fatalf("StartExternalDrag calls = %d, want 1", plat.calls)
	}
	if !plat.lastData.HasText || plat.lastData.Text != "" {
		t.Fatalf("ClipboardData HasText=%v Text=%q, want true, \"\"", plat.lastData.HasText, plat.lastData.Text)
	}
	plat.lastDone(platform.DragCopy)
	hc.Settle()
}

func TestExternalDraggableWindowCloseCancelingWaitsForOSDone(t *testing.T) {
	t.Parallel()
	plat := &extDragMockPlatform{}
	app := NewApp()
	app.plat = plat
	defer app.closeApp()

	fileA := &spyFileHandle{name: "wait.txt", path: "/tmp/wait.txt"}
	endCalls := 0
	hc1 := newHeadlessCore(corebridge.HeadlessConfig{App: app, Root: Div().ID("src1").
		Style(NewStyle().Width(100).Height(100).Build()).
		ExternalDraggable(func(*Cx) (DataPackage, DropOperation) {
			return DataPackage{Files: []FileHandle{fileA}}, DropCopy
		}, func(_ *Cx, _ DropOperation) {
			endCalls++
		}), Width: 200, Height: 200})
	hc1.Frame()
	hc2 := newHeadlessCore(corebridge.HeadlessConfig{App: app, Root: Div().ID("src2").
		Style(NewStyle().Width(100).Height(100).Build()).
		ExternalDraggable(func(*Cx) (DataPackage, DropOperation) {
			return DataPackage{Text: "w2", hasText: true}, DropCopy
		}, nil), Width: 200, Height: 200})
	defer hc2.Close()
	hc2.Frame()

	startPrimaryMouseDrag(hc1.win, Point{X: 20, Y: 20}, Point{X: 40, Y: 40})
	if plat.calls != 1 {
		t.Fatalf("StartExternalDrag calls = %d, want 1", plat.calls)
	}

	// Close hc1 while OS drag is still running: enters extOutCanceling, cancels opCtx, keeps files open.
	hc1.Close()
	if plat.lastCtx.Err() == nil {
		t.Fatal("window close did not cancel opCtx")
	}
	if fileA.closeCalls.Load() != 0 {
		t.Fatalf("window close closed files before OS done: %d", fileA.closeCalls.Load())
	}
	if !app.hasActiveExternalDragOut() {
		t.Fatal("canceling session must still block new external drags until OS done")
	}
	id2, _ := hc2.win.pipeline.tree.lookupByID("src2")
	if _, _, err := hc2.TriggerExternalDragNode(uint64(id2), uint8(DropCopy)); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("sibling drag during canceling err = %v, want ErrUnavailable", err)
	}

	// OS done arrives -> closes files once, removes session, does NOT call onEnd, unblocks sibling.
	plat.lastDone(platform.DragCopy)
	hc2.Settle()
	if fileA.closeCalls.Load() != 1 || endCalls != 0 || app.hasActiveExternalDragOut() {
		t.Fatalf("after OS done: closed=%d endCalls=%d active=%v, want 1, 0, false",
			fileA.closeCalls.Load(), endCalls, app.hasActiveExternalDragOut())
	}
	if _, _, err := hc2.TriggerExternalDragNode(uint64(id2), uint8(DropCopy)); err != nil {
		t.Fatalf("sibling drag after OS done err = %v, want nil", err)
	}
}

func TestExternalDraggableCrossWindowSingleSessionGuard(t *testing.T) {
	t.Parallel()
	plat := &extDragMockPlatform{}
	app := NewApp()
	app.plat = plat
	defer app.closeApp()

	hc1 := newHeadlessCore(corebridge.HeadlessConfig{App: app, Root: Div().ID("s1").
		Style(NewStyle().Width(100).Height(100).Build()).
		ExternalDraggable(func(*Cx) (DataPackage, DropOperation) {
			return DataPackage{Text: "w1", hasText: true}, DropCopy
		}, nil), Width: 200, Height: 200})
	defer hc1.Close()
	hc1.Frame()
	hc2 := newHeadlessCore(corebridge.HeadlessConfig{App: app, Root: Div().ID("s2").
		Style(NewStyle().Width(100).Height(100).Build()).
		ExternalDraggable(func(*Cx) (DataPackage, DropOperation) {
			return DataPackage{Text: "w2", hasText: true}, DropCopy
		}, nil), Width: 200, Height: 200})
	defer hc2.Close()
	hc2.Frame()

	startPrimaryMouseDrag(hc1.win, Point{X: 20, Y: 20}, Point{X: 40, Y: 40})
	// Pointer drag on window 2 must be blocked while window 1 drag is active.
	startPrimaryMouseDrag(hc2.win, Point{X: 20, Y: 20}, Point{X: 40, Y: 40})
	if plat.calls != 1 {
		t.Fatalf("cross-window StartExternalDrag calls = %d, want 1", plat.calls)
	}
	id2, _ := hc2.win.pipeline.tree.lookupByID("s2")
	if _, _, err := hc2.TriggerExternalDragNode(uint64(id2), uint8(DropCopy)); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("cross-window headless trigger err = %v, want ErrUnavailable", err)
	}
	plat.lastDone(platform.DragCopy)
	hc1.Settle()
}

func TestExternalDraggableCloseAppForceCloseWithLateDoneRace(t *testing.T) {
	t.Parallel()
	plat := &extDragMockPlatform{}
	fileA := &spyFileHandle{name: "race.txt", path: "/tmp/race.txt"}
	var endCalls atomic.Int32
	root := Div().ID("src").
		Style(NewStyle().Width(100).Height(100).Build()).
		ExternalDraggable(func(*Cx) (DataPackage, DropOperation) {
			return DataPackage{Files: []FileHandle{fileA}}, DropCopy
		}, func(_ *Cx, _ DropOperation) {
			endCalls.Add(1)
		})
	hc, _, _ := newExtDragOutTestHC(t, plat, root)

	startPrimaryMouseDrag(hc.win, Point{X: 20, Y: 20}, Point{X: 40, Y: 40})
	doneFn := plat.lastDone
	var wg sync.WaitGroup
	wg.Go(func() {
		doneFn(platform.DragCopy)
	})
	hc.app.closeApp()
	wg.Wait()

	if fileA.closeCalls.Load() != 1 {
		t.Fatalf("race fileA closeCalls = %d, want 1", fileA.closeCalls.Load())
	}
	if endCalls.Load() != 0 {
		t.Fatalf("endCalls during App.Close = %d, want 0", endCalls.Load())
	}
}

func TestExternalDraggableDuplicateDoneIdempotent(t *testing.T) {
	t.Parallel()
	plat := &extDragMockPlatform{}
	fileA := &spyFileHandle{name: "dup.txt", path: "/tmp/dup.txt"}
	endCalls := 0
	root := Div().ID("src").
		Style(NewStyle().Width(100).Height(100).Build()).
		ExternalDraggable(func(*Cx) (DataPackage, DropOperation) {
			return DataPackage{Files: []FileHandle{fileA}}, DropCopy
		}, func(_ *Cx, _ DropOperation) {
			endCalls++
		})
	hc, errs, mu := newExtDragOutTestHC(t, plat, root)

	startPrimaryMouseDrag(hc.win, Point{X: 20, Y: 20}, Point{X: 40, Y: 40})
	plat.lastDone(platform.DragCopy)
	plat.lastDone(platform.DragCopy)
	hc.Settle()

	if fileA.closeCalls.Load() != 1 || endCalls != 1 {
		t.Fatalf("duplicate done: closed=%d endCalls=%d, want 1, 1", fileA.closeCalls.Load(), endCalls)
	}
	mu.Lock()
	gotErrs := append([]error(nil), (*errs)...)
	mu.Unlock()
	if len(gotErrs) != 1 || !strings.Contains(gotErrs[0].Error(), "duplicate external drag done") {
		t.Fatalf("duplicate done errors = %v, want 1 duplicate done error", gotErrs)
	}
}

func TestExternalDraggableDisabledSourceClearsStyleWithoutCancelingSession(t *testing.T) {
	t.Parallel()
	plat := &extDragMockPlatform{}
	disabled := NewState(false)
	fileA := &spyFileHandle{name: "dis.txt", path: "/tmp/dis.txt"}
	var endChosen DropOperation
	root := Func(func(cx *Cx) Element {
		return Div().ID("src").Disabled(disabled.Get(cx)).
			Style(NewStyle().Width(100).Height(100).
				Dragging(NewStyle().Background(ColorAccent).Build()).Build()).
			ExternalDraggable(func(*Cx) (DataPackage, DropOperation) {
				return DataPackage{Files: []FileHandle{fileA}}, DropCopy
			}, func(_ *Cx, chosen DropOperation) {
				endChosen = chosen
			})
	})
	hc, _, _ := newExtDragOutTestHC(t, plat, root)
	id, _ := hc.win.pipeline.tree.lookupByID("src")

	startPrimaryMouseDrag(hc.win, Point{X: 20, Y: 20}, Point{X: 40, Y: 40})
	if hc.win.pipeline.tree.arena.resolve(id).flags&flagHasDragging == 0 {
		t.Fatal("expected flagHasDragging set while running")
	}

	// Disable source mid-drag -> clears flagHasDragging, keeps session running and files open.
	disabled.Set(true)
	hc.Frame()
	if hc.win.pipeline.tree.arena.resolve(id).flags&flagHasDragging != 0 {
		t.Fatal("expected flagHasDragging cleared when source became Disabled")
	}
	if plat.lastCtx.Err() != nil || fileA.closeCalls.Load() != 0 || !hc.app.hasActiveExternalDragOut() {
		t.Fatalf("Disabled canceled session prematurely: ctxErr=%v closed=%d active=%v",
			plat.lastCtx.Err(), fileA.closeCalls.Load(), hc.app.hasActiveExternalDragOut())
	}

	// Re-enable before OS done -> restores flagHasDragging; OS done finishes normally.
	disabled.Set(false)
	hc.Frame()
	if hc.win.pipeline.tree.arena.resolve(id).flags&flagHasDragging == 0 {
		t.Fatal("expected flagHasDragging restored after re-enabling source")
	}
	plat.lastDone(platform.DragCopy)
	hc.Settle()
	if fileA.closeCalls.Load() != 1 || endChosen != DropCopy {
		t.Fatalf("after OS done: closed=%d endChosen=%v, want 1, DropCopy", fileA.closeCalls.Load(), endChosen)
	}
}

func TestExternalDraggableUnmountKeepsFilesUntilOSDone(t *testing.T) {
	t.Parallel()
	plat := &extDragMockPlatform{}
	mounted := NewState(true)
	fileA := &spyFileHandle{name: "unmount.txt", path: "/tmp/unmount.txt"}
	endCalls := 0
	root := Func(func(cx *Cx) Element {
		if !mounted.Get(cx) {
			return Column().Style(NewStyle().Width(100).Height(100).Build())
		}
		return Column(
			Div().ID("src").Key("src").
				Style(NewStyle().Width(100).Height(100).Build()).
				ExternalDraggable(func(*Cx) (DataPackage, DropOperation) {
					return DataPackage{Files: []FileHandle{fileA}}, DropCopy
				}, func(_ *Cx, _ DropOperation) {
					endCalls++
				}),
		).Style(NewStyle().Width(100).Height(100).Build())
	})
	hc, _, _ := newExtDragOutTestHC(t, plat, root)

	startPrimaryMouseDrag(hc.win, Point{X: 20, Y: 20}, Point{X: 40, Y: 40})
	mounted.Set(false)
	hc.Frame()
	// Unmount keeps session running and files open until OS done.
	if plat.lastCtx.Err() != nil || fileA.closeCalls.Load() != 0 || !hc.app.hasActiveExternalDragOut() {
		t.Fatalf("unmount closed files or canceled session early: ctxErr=%v closed=%d active=%v",
			plat.lastCtx.Err(), fileA.closeCalls.Load(), hc.app.hasActiveExternalDragOut())
	}

	plat.lastDone(platform.DragCopy)
	hc.Settle()
	if fileA.closeCalls.Load() != 1 || endCalls != 0 || hc.app.hasActiveExternalDragOut() {
		t.Fatalf("after OS done on unmounted source: closed=%d endCalls=%d active=%v, want 1, 0, false",
			fileA.closeCalls.Load(), endCalls, hc.app.hasActiveExternalDragOut())
	}
}

func TestExternalDraggableCapturePointerClearsPending(t *testing.T) {
	t.Parallel()
	plat := &extDragMockPlatform{}
	var capHandle CaptureHandle
	captureOnMove := true
	root := Column(
		Div().ID("src").
			Style(NewStyle().Width(100).Height(100).Build()).
			OnPointer(func(cx *Cx, ev PointerEvent) bool {
				if ev.Phase == PointerMove && captureOnMove && !capHandle.Valid() {
					capHandle = cx.CapturePointer(ev.Target, ev.PointerID, nil)
				}
				return false
			}).
			ExternalDraggable(func(*Cx) (DataPackage, DropOperation) {
				return TextPackage("captured"), DropCopy
			}, nil),
	).Style(NewStyle().Width(100).Height(100).Build())
	hc, _, _ := newExtDragOutTestHC(t, plat, root)

	hc.win.sendPointer(PointerEvent{
		Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID,
		Primary: true, Button: PointerButtonPrimary, Position: Point{X: 20, Y: 20},
	})
	if !hc.win.input.extOutPending.active {
		t.Fatal("expected extOutPending armed on primary PointerDown")
	}
	hc.win.sendPointer(PointerEvent{
		Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID,
		Primary: true, Buttons: PointerButtonsPrimary, Position: Point{X: 21, Y: 20},
	})
	if !capHandle.Valid() || hc.win.input.extOutPending.active {
		t.Fatalf("capturePointer did not clear extOutPending: capValid=%v pending=%v",
			capHandle.Valid(), hc.win.input.extOutPending.active)
	}
	captureOnMove = false
	hc.win.releasePointer(capHandle)
	hc.win.sendPointer(PointerEvent{
		Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID,
		Primary: true, Buttons: PointerButtonsPrimary, Position: Point{X: 60, Y: 60},
	})
	if plat.calls != 0 {
		t.Fatalf("expected no ExternalDraggable start after capture cleared pending, got %d", plat.calls)
	}
	hc.win.sendPointer(PointerEvent{
		Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID,
		Primary: true, Button: PointerButtonPrimary, Position: Point{X: 60, Y: 60},
	})

	var cap2 CaptureHandle
	root2 := Div().ID("capTarget").
		Style(NewStyle().Width(100).Height(100).Build()).
		OnPointer(func(cx *Cx, ev PointerEvent) bool {
			if ev.Phase == PointerDown && ev.Button == PointerButtonSecondary {
				cap2 = cx.CapturePointer(ev.Target, ev.PointerID, nil)
			}
			return false
		})
	hc2, _, _ := newExtDragOutTestHC(t, plat, root2)
	hc2.win.sendPointer(PointerEvent{
		Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID,
		Primary: true, Button: PointerButtonSecondary, Position: Point{X: 20, Y: 20},
	})
	if !cap2.Valid() {
		t.Fatal("expected secondary button to capture pointer")
	}
	hc2.win.input.extOutPending = externalDragOutPending{
		active:    true,
		pointerID: MousePointerID,
		typ:       PointerMouse,
		button:    PointerButtonPrimary,
	}
	hc2.win.sendPointer(PointerEvent{
		Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID,
		Primary: true, Button: PointerButtonPrimary, Position: Point{X: 20, Y: 20},
	})
	if hc2.win.input.extOutPending.active {
		t.Fatal("handleCapturedDown primary button did not clear extOutPending")
	}
}

func TestExternalDraggableStartClearsPrimaryPressActiveFlagAndSuppressesClick(t *testing.T) {
	t.Parallel()
	activeStyle := NewStyle().Width(100).Height(100).
		Background(ColorSurface).
		Active(NewStyle().Background(ColorAccent).Build()).Build()

	t.Run("same_node", func(t *testing.T) {
		t.Parallel()
		plat := &extDragMockPlatform{}
		var clicks, dblClicks int
		root := Div().ID("src").
			Style(activeStyle).
			OnClick(func(*Cx) { clicks++ }).
			OnDoubleClick(func(*Cx) { dblClicks++ }).
			ExternalDraggable(func(*Cx) (DataPackage, DropOperation) {
				return TextPackage("drag-same"), DropCopy
			}, nil)
		hc, _, _ := newExtDragOutTestHC(t, plat, root)
		id, _ := hc.win.pipeline.tree.lookupByID("src")

		hc.win.sendPointer(PointerEvent{
			Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID,
			Primary: true, Button: PointerButtonPrimary, Position: Point{X: 20, Y: 20},
		})
		if hc.win.pipeline.tree.arena.resolve(id).flags&flagHasActive == 0 {
			t.Fatal("expected flagHasActive set on PointerDown")
		}
		hc.win.sendPointer(PointerEvent{
			Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID,
			Primary: true, Buttons: PointerButtonsPrimary, Position: Point{X: 40, Y: 40},
		})
		if plat.calls != 1 {
			t.Fatalf("StartExternalDrag calls = %d, want 1", plat.calls)
		}
		flags := hc.win.pipeline.tree.arena.resolve(id).flags
		if flags&flagHasActive != 0 || flags&flagHasDragging == 0 {
			t.Fatalf("after drag start: hasActive=%v hasDragging=%v, want false, true",
				flags&flagHasActive != 0, flags&flagHasDragging != 0)
		}
		plat.lastDone(platform.DragCopy)
		hc.Settle()
		hc.win.sendPointer(PointerEvent{
			Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID,
			Primary: true, Button: PointerButtonPrimary, Position: Point{X: 20, Y: 20},
		})
		if clicks != 0 || dblClicks != 0 || hc.win.pipeline.tree.arena.resolve(id).flags&flagHasActive != 0 {
			t.Fatalf("same_node post-drag Up: clicks=%d dblClicks=%d active=%v",
				clicks, dblClicks, hc.win.pipeline.tree.arena.resolve(id).flags&flagHasActive != 0)
		}
	})

	t.Run("ancestor_click_active", func(t *testing.T) {
		t.Parallel()
		plat := &extDragMockPlatform{}
		var clicks, dblClicks int
		root := Div().ID("parent").
			Style(activeStyle).
			OnClick(func(*Cx) { clicks++ }).
			OnDoubleClick(func(*Cx) { dblClicks++ }).
			Children(
				Div().ID("child").
					Style(NewStyle().Width(80).Height(80).Build()).
					ExternalDraggable(func(*Cx) (DataPackage, DropOperation) {
						return TextPackage("drag-child"), DropCopy
					}, nil),
			)
		hc, _, _ := newExtDragOutTestHC(t, plat, root)
		parentID, _ := hc.win.pipeline.tree.lookupByID("parent")
		childID, _ := hc.win.pipeline.tree.lookupByID("child")

		hc.win.sendPointer(PointerEvent{
			Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID,
			Primary: true, Button: PointerButtonPrimary, Position: Point{X: 20, Y: 20},
		})
		if hc.win.pipeline.tree.arena.resolve(parentID).flags&flagHasActive == 0 {
			t.Fatal("expected parent flagHasActive set on PointerDown")
		}
		hc.win.sendPointer(PointerEvent{
			Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID,
			Primary: true, Buttons: PointerButtonsPrimary, Position: Point{X: 40, Y: 40},
		})
		if plat.calls != 1 {
			t.Fatalf("StartExternalDrag calls = %d, want 1", plat.calls)
		}
		if hc.win.pipeline.tree.arena.resolve(parentID).flags&flagHasActive != 0 {
			t.Fatal("expected parent flagHasActive cleared when child external drag started")
		}
		if hc.win.pipeline.tree.arena.resolve(childID).flags&flagHasDragging == 0 {
			t.Fatal("expected child flagHasDragging set")
		}
		plat.lastDone(platform.DragCopy)
		hc.Settle()
		hc.win.sendPointer(PointerEvent{
			Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID,
			Primary: true, Button: PointerButtonPrimary, Position: Point{X: 20, Y: 20},
		})
		if clicks != 0 || dblClicks != 0 {
			t.Fatalf("ancestor post-drag Up fired clicks=%d dblClicks=%d, want 0, 0", clicks, dblClicks)
		}
	})
}

func TestExternalDraggableMovePanicClearsExtOutPending(t *testing.T) {
	t.Parallel()
	plat := &extDragMockPlatform{}
	panicMove := true
	root := Div().ID("src").
		Style(NewStyle().Width(100).Height(100).Build()).
		OnPointer(func(_ *Cx, ev PointerEvent) bool {
			if ev.Phase == PointerMove && panicMove {
				panic("ext-out-move-boom")
			}
			return false
		}).
		ExternalDraggable(func(*Cx) (DataPackage, DropOperation) {
			return TextPackage("should-not-start"), DropCopy
		}, nil)
	hc, _, _ := newExtDragOutTestHC(t, plat, root)

	hc.win.sendPointer(PointerEvent{
		Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID,
		Primary: true, Button: PointerButtonPrimary, Position: Point{X: 20, Y: 20},
	})
	if !hc.win.input.extOutPending.active {
		t.Fatal("expected extOutPending armed on primary down")
	}
	var gotPanic any
	func() {
		defer func() { gotPanic = recover() }()
		hc.win.sendPointer(PointerEvent{
			Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID,
			Primary: true, Buttons: PointerButtonsPrimary, Position: Point{X: 22, Y: 20},
		})
	}()
	panicMove = false
	if gotPanic != "ext-out-move-boom" {
		t.Fatalf("move panic = %v, want ext-out-move-boom", gotPanic)
	}
	if hc.win.input.extOutPending.active {
		t.Fatal("abortDragOnMovePanic did not clear extOutPending")
	}
	hc.win.sendPointer(PointerEvent{
		Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID,
		Primary: true, Buttons: PointerButtonsPrimary, Position: Point{X: 60, Y: 60},
	})
	if plat.calls != 0 {
		t.Fatalf("StartExternalDrag calls after move panic = %d, want 0", plat.calls)
	}
}

func TestExternalDraggableLateDoneAfterWindowCloseDoesNotWakeClosedWindow(t *testing.T) {
	t.Parallel()
	plat := &extDragMockPlatform{}
	app := NewApp()
	app.plat = plat
	defer app.closeApp()

	root := Div().ID("src").
		Style(NewStyle().Width(100).Height(100).Build()).
		ExternalDraggable(func(*Cx) (DataPackage, DropOperation) {
			return TextPackage("late-done"), DropCopy
		}, nil)
	hc := newHeadlessCore(corebridge.HeadlessConfig{
		App:    app,
		Root:   root,
		Width:  200,
		Height: 200,
	})
	hc.Frame()
	startPrimaryMouseDrag(hc.win, Point{X: 20, Y: 20}, Point{X: 40, Y: 40})
	if plat.calls != 1 {
		t.Fatalf("StartExternalDrag calls = %d, want 1", plat.calls)
	}
	var wakes atomic.Int32
	hc.win.setOnNeedsFrame(func() { wakes.Add(1) })
	hc.Close()
	wakes.Store(0)

	doneCh := make(chan struct{})
	go func() {
		defer close(doneCh)
		plat.lastDone(platform.DragCopy)
		plat.lastDone(platform.DragCopy)
	}()
	<-doneCh
	if wakes.Load() != 0 {
		t.Fatalf("late external drag done woke closed window %d times, want 0", wakes.Load())
	}
}

func TestExternalDraggableDoneOnNeedsFramePanicStillClosesFilesAndCallsOnEnd(t *testing.T) {
	t.Parallel()
	plat := &extDragMockPlatform{}
	spyFile := &spyFileHandle{name: "done-panic.txt", path: "/tmp/done-panic.txt"}
	var endCalls int
	var gotOp DropOperation
	root := Div().ID("src").
		Style(NewStyle().Width(100).Height(100).Build()).
		ExternalDraggable(func(*Cx) (DataPackage, DropOperation) {
			return DataPackage{Files: []FileHandle{spyFile}}, DropCopy
		}, func(_ *Cx, op DropOperation) {
			endCalls++
			gotOp = op
		})
	hc, _, _ := newExtDragOutTestHC(t, plat, root)

	startPrimaryMouseDrag(hc.win, Point{X: 20, Y: 20}, Point{X: 40, Y: 40})
	if plat.calls != 1 {
		t.Fatalf("StartExternalDrag calls = %d, want 1", plat.calls)
	}

	plat.lastDone(platform.DragCopy)
	hc.win.setOnNeedsFrame(func() {
		panic("needs-frame-boom")
	})
	gotPanic := callRecover(hc.Settle)
	if gotPanic != "needs-frame-boom" {
		t.Fatalf("panic = %v, want needs-frame-boom", gotPanic)
	}
	if spyFile.closeCalls.Load() != 1 || endCalls != 1 || gotOp != DropCopy || hc.app.hasActiveExternalDragOut() {
		t.Fatalf("post-panic cleanup: closeCalls=%d endCalls=%d gotOp=%v active=%v",
			spyFile.closeCalls.Load(), endCalls, gotOp, hc.app.hasActiveExternalDragOut())
	}
}

func TestExternalDraggableHeadlessSilentCancelOnDropNoneOrEmptyPackage(t *testing.T) {
	t.Parallel()
	var payload DataPackage
	var allowedRet DropOperation
	var endCalls int
	root := Div().ID("src").
		Style(NewStyle().Width(100).Height(100).Build()).
		ExternalDraggable(func(*Cx) (DataPackage, DropOperation) {
			return payload, allowedRet
		}, func(_ *Cx, _ DropOperation) {
			endCalls++
		})
	hc, _, _ := newExtDragOutTestHC(t, nil, root)
	id, _ := hc.win.pipeline.tree.lookupByID("src")

	// 1. allowed == DropNone silently cancels and closes any owned files.
	spy1 := &spyFileHandle{name: "drop-none.txt", path: "/tmp/drop-none.txt"}
	payload = DataPackage{Files: []FileHandle{spy1}}
	allowedRet = DropNone
	raw, allowed, err := hc.TriggerExternalDragNode(uint64(id), uint8(DropCopy))
	if err != nil || allowed != 0 || !raw.(DataPackage).IsEmpty() {
		t.Fatalf("DropNone trigger: raw=%+v allowed=%v err=%v, want empty, 0, nil", raw, allowed, err)
	}
	if spy1.closeCalls.Load() != 1 || endCalls != 0 || hc.app.hasActiveExternalDragOut() || hc.app.extDragOutStarting {
		t.Fatalf("DropNone state: closed=%d endCalls=%d active=%v starting=%v",
			spy1.closeCalls.Load(), endCalls, hc.app.hasActiveExternalDragOut(), hc.app.extDragOutStarting)
	}

	// 2. Unknown operation bits masked to DropNone also silently cancel and close files.
	spy2 := &spyFileHandle{name: "masked-none.txt", path: "/tmp/masked-none.txt"}
	payload = DataPackage{Text: "masked", hasText: true, Files: []FileHandle{spy2}}
	allowedRet = DropOperation(0x80)
	raw, allowed, err = hc.TriggerExternalDragNode(uint64(id), uint8(DropCopy))
	if err != nil || allowed != 0 || !raw.(DataPackage).IsEmpty() || spy2.closeCalls.Load() != 1 || endCalls != 0 {
		t.Fatalf("masked DropNone: raw=%+v allowed=%v err=%v closed=%d endCalls=%d",
			raw, allowed, err, spy2.closeCalls.Load(), endCalls)
	}

	// 3. Empty DataPackage with non-empty allowed silently cancels.
	payload = DataPackage{}
	allowedRet = DropCopy
	raw, allowed, err = hc.TriggerExternalDragNode(uint64(id), uint8(DropCopy))
	if err != nil || allowed != 0 || !raw.(DataPackage).IsEmpty() || endCalls != 0 {
		t.Fatalf("empty DataPackage: raw=%+v allowed=%v err=%v endCalls=%d", raw, allowed, err, endCalls)
	}

	// 4. Malformed non-empty payload still surfaces prepareDataPackage error and closes files.
	spy3 := &spyFileHandle{name: "bad-img.txt", path: "/tmp/bad-img.txt"}
	payload = DataPackage{
		Image: image.NewRGBA(image.Rect(0, 0, 0, 0)),
		Files: []FileHandle{spy3},
	}
	allowedRet = DropCopy
	if _, _, err := hc.TriggerExternalDragNode(uint64(id), uint8(DropCopy)); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("malformed payload err = %v, want ErrInvalidInput", err)
	}
	if spy3.closeCalls.Load() != 1 || endCalls != 0 {
		t.Fatalf("malformed payload cleanup: closed=%d endCalls=%d, want 1, 0", spy3.closeCalls.Load(), endCalls)
	}
}
