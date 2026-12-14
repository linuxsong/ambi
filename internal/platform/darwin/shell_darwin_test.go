//go:build darwin && !ios && arm64

package darwin

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/png"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ebitengine/purego/objc"
	"github.com/linuxsong/ambi/internal/platform"
)

func TestDarwinDragOperationMapping(t *testing.T) {
	mask := nsDragOperationCopy | nsDragOperationLink | nsDragOperationMove
	got := darwinDragOperationsToPlatform(mask)
	want := platform.DragCopy | platform.DragLink | platform.DragMove
	if got != want {
		t.Fatalf("darwinDragOperationsToPlatform(%#x) = %v, want %v", mask, got, want)
	}
	if darwinDragOperationsToPlatform(0) != platform.DragNone {
		t.Fatal("darwinDragOperationsToPlatform(0) should be DragNone")
	}

	cases := []struct {
		op, allowed platform.DragOperation
		want        uint64
	}{
		{platform.DragCopy, platform.DragCopy | platform.DragMove, nsDragOperationCopy},
		{platform.DragCopy | platform.DragMove, platform.DragCopy | platform.DragMove, nsDragOperationCopy},
		{platform.DragLink | platform.DragMove, platform.DragLink | platform.DragMove, nsDragOperationLink},
		{platform.DragMove, platform.DragCopy | platform.DragMove, nsDragOperationMove},
		{platform.DragLink, platform.DragCopy | platform.DragLink, nsDragOperationLink},
		{platform.DragMove, platform.DragCopy, nsDragOperationNone},
		{platform.DragCopy, 0, nsDragOperationCopy},
		{platform.DragNone, platform.DragCopy, nsDragOperationNone},
	}
	for _, tc := range cases {
		if got := platformDragOperationToDarwin(tc.op, tc.allowed); got != tc.want {
			t.Errorf("platformDragOperationToDarwin(%v, %v) = %d, want %d", tc.op, tc.allowed, got, tc.want)
		}
	}

	fileCases := []struct {
		op, allowed platform.DragOperation
		want        uint64
	}{
		{platform.DragCopy, platform.DragCopy | platform.DragMove, nsDragOperationCopy},
		{platform.DragCopy | platform.DragMove, platform.DragMove, nsDragOperationNone},
		{platform.DragMove, platform.DragMove, nsDragOperationNone},
		{platform.DragNone, platform.DragCopy, nsDragOperationNone},
	}
	for _, tc := range fileCases {
		if got := platformFileDragOperationToDarwin(tc.op, tc.allowed); got != tc.want {
			t.Errorf("platformFileDragOperationToDarwin(%v, %v) = %d, want %d", tc.op, tc.allowed, got, tc.want)
		}
	}
}

func TestDarwinLauncherCancelAndValidation(t *testing.T) {
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := validateOpenURLInput(canceledCtx, "https://example.com"); !errors.Is(err, platform.ErrCanceled) {
		t.Fatalf("validateOpenURLInput(canceled) = %v, want ErrCanceled", err)
	}
	if err := validateOpenFileInput(canceledCtx, "/tmp/a.txt"); !errors.Is(err, platform.ErrCanceled) {
		t.Fatalf("validateOpenFileInput(canceled) = %v, want ErrCanceled", err)
	}
	if err := validateOpenURLInput(context.Background(), "   "); err == nil {
		t.Fatal("validateOpenURLInput accepted blank URL")
	}
	if err := validateOpenURLInput(context.Background(), "https://example.com/\x00a"); err == nil {
		t.Fatal("validateOpenURLInput accepted NUL byte")
	}
	if err := validateOpenFileInput(context.Background(), ""); err == nil {
		t.Fatal("validateOpenFileInput accepted empty path")
	}
}

func TestGUIDarwinLauncherAndNSURL(t *testing.T) {
	requireGUI(t)

	t.Cleanup(func() {
		onMain(t, func() { gui.openWorkspace = nil })
	})

	type launchCall struct {
		abs    string
		path   string
		isFile bool
	}
	seen := make(chan launchCall, 2)
	var syncErr error
	onMain(t, func() {
		gui.openWorkspace = func(nsurl objc.ID, report func(error)) {
			c := launchCall{
				abs:    goString(send(nsurl, "absoluteString")),
				isFile: sendBool(nsurl, "isFileURL"),
			}
			if c.isFile {
				c.path = goString(send(nsurl, "path"))
			}
			seen <- c
			go func() { report(nil) }()
		}
		var err error
		if err = nil; true {
			gui.OpenURL(context.Background(), "https://example.com/path?a=1#frag", nil, func(e error) {
				assertMain("OpenURL done")
				syncErr = e
				seen <- launchCall{abs: "done"}
			})
			if len(seen) > 1 {
				t.Error("OpenURL invoked done synchronously")
			}
		}
		_ = err
	})
	var gotCall launchCall
	for range 2 {
		c := <-seen
		if c.abs == "done" {
			continue
		}
		gotCall = c
	}
	if syncErr != nil || gotCall.abs != "https://example.com/path?a=1#frag" || gotCall.isFile {
		t.Fatalf("OpenURL launch = (%+v, err=%v)", gotCall, syncErr)
	}

	tmpDir := t.TempDir()
	sample := filepath.Join(tmpDir, "测试 file.txt")
	fileDone := make(chan error, 1)
	onMain(t, func() {
		gui.OpenFile(context.Background(), sample, nil, func(e error) {
			assertMain("OpenFile done")
			fileDone <- e
		})
	})
	c := <-seen
	if err := <-fileDone; err != nil {
		t.Fatalf("OpenFile(mocked) err = %v", err)
	}
	if !c.isFile || c.path != sample {
		t.Fatalf("OpenFile NSURL = %+v, want file path %q", c, sample)
	}

	// Unhook and invoke real NSWorkspace with a non-existent path so macOS
	// invokes completionHandler with NSError without launching any external app
	// or showing Finder error alerts (gui.suppressWorkspacePrompts disables
	// NSWorkspaceOpenConfiguration.promptsUserIfNeeded in tests).
	onMain(t, func() {
		if cfgClass := class("NSWorkspaceOpenConfiguration"); cfgClass != 0 {
			withPool(func() {
				defCfg := openWorkspaceConfiguration(cfgClass, false)
				if sendBool(defCfg, "respondsToSelector:", sel("promptsUserIfNeeded")) &&
					!sendBool(defCfg, "promptsUserIfNeeded") {
					t.Error("default NSWorkspaceOpenConfiguration unexpectedly disabled promptsUserIfNeeded")
				}
				quietCfg := openWorkspaceConfiguration(cfgClass, true)
				if sendBool(quietCfg, "respondsToSelector:", sel("promptsUserIfNeeded")) &&
					sendBool(quietCfg, "promptsUserIfNeeded") {
					t.Error("suppressWorkspacePrompts did not disable promptsUserIfNeeded")
				}
				if sendBool(quietCfg, "respondsToSelector:", sel("activates")) &&
					sendBool(quietCfg, "activates") {
					t.Error("suppressWorkspacePrompts did not disable activates")
				}
			})
		}
		gui.openWorkspace = nil
		missing := filepath.Join(tmpDir, "nonexistent-target.ambi")
		gui.OpenFile(context.Background(), missing, nil, func(e error) {
			assertMain("OpenFile real NSWorkspace done")
			fileDone <- e
		})
	})
	select {
	case err := <-fileDone:
		if err == nil {
			t.Fatal("real NSWorkspace OpenFile on missing file unexpectedly succeeded")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("real NSWorkspace OpenFile completionHandler timed out")
	}
}

var (
	testDragClassOnce sync.Once
	clsTestDragInfo   objc.Class
	testDragPB        objc.ID
	testDragLoc       nsPoint
	testDragMask      uint64
)

func testDraggingInfoClass() objc.Class {
	testDragClassOnce.Do(func() {
		cls, err := objc.RegisterClass("AmbiTestDraggingInfo", objc.GetClass("NSObject"), nil, nil, []objc.MethodDef{
			{Cmd: sel("draggingPasteboard"), Fn: func(objc.ID, objc.SEL) objc.ID { return testDragPB }},
			{Cmd: sel("draggingLocation"), Fn: func(objc.ID, objc.SEL) nsPoint { return testDragLoc }},
			{Cmd: sel("draggingSourceOperationMask"), Fn: func(objc.ID, objc.SEL) uint64 { return testDragMask }},
		})
		if err != nil {
			panic(err)
		}
		clsTestDragInfo = cls
	})
	return clsTestDragInfo
}

type dragRecorder struct {
	*recorder
	events []platform.ExternalDragEvent
	reply  func(platform.ExternalDragEvent) platform.DragOperation
}

func (d *dragRecorder) ExternalDrag(_ platform.Window, e platform.ExternalDragEvent) platform.DragOperation {
	d.events = append(d.events, e)
	if d.reply != nil {
		return d.reply(e)
	}
	return platform.DragNone
}

func TestGUIDarwinExternalDragDestination(t *testing.T) {
	requireGUI(t)

	dir := t.TempDir()
	fileA := filepath.Join(dir, "alpha 空格.txt")
	fileB := filepath.Join(dir, "中文文档.md")
	if err := os.WriteFile(fileA, []byte("a"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fileB, []byte("b"), 0644); err != nil {
		t.Fatal(err)
	}

	h := &dragRecorder{
		recorder: &recorder{allowClose: true},
		reply: func(e platform.ExternalDragEvent) platform.DragOperation {
			if e.Kind == platform.ExternalDragLeave || e.Formats&platform.ClipboardFiles == 0 {
				return platform.DragNone
			}
			return platform.DragCopy
		},
	}

	var pw platform.Window
	var w *window
	var pb, dragInfo objc.ID
	var registeredFileURL, wantsPeriodic bool
	var respondsAll bool

	onMain(t, func() {
		var err error
		pw, err = gui.NewWindow(platform.WindowOptions{Title: "ambi ext drag", Width: 400, Height: 300, Hidden: true}, h)
		if err != nil {
			t.Fatal(err)
		}
		w = pw.(*window)
		registeredTypes := send(w.view, "registeredDraggedTypes")
		registeredFileURL = sendBool(registeredTypes, "containsObject:", nsPasteboardTypeFileURL)
		wantsPeriodic = sendBool(w.view, "wantsPeriodicDraggingUpdates")
		respondsAll = true
		for _, s := range []string{
			"draggingEntered:",
			"draggingUpdated:",
			"draggingExited:",
			"prepareForDragOperation:",
			"performDragOperation:",
			"wantsPeriodicDraggingUpdates",
		} {
			if !sendBool(w.view, "respondsToSelector:", sel(s)) {
				respondsAll = false
			}
		}

		pb = send(class("NSPasteboard"), "pasteboardWithUniqueName")
		dragInfo = send(objc.ID(testDraggingInfoClass()), "new")
	})
	t.Cleanup(func() {
		onMain(t, func() {
			if dragInfo != 0 {
				send(dragInfo, "release")
			}
			if pb != 0 {
				send(pb, "releaseGlobally")
			}
			if pw != nil && !w.closed {
				pw.Close()
			}
		})
	})

	if !registeredFileURL || wantsPeriodic || !respondsAll {
		t.Fatalf("registration: fileURL=%v wantsPeriodic=%v respondsAll=%v", registeredFileURL, wantsPeriodic, respondsAll)
	}

	// Non-file pasteboard URL ("https://...") must not report ClipboardFiles.
	var opNonFile uint64
	onMain(t, func() {
		withPool(func() {
			send(pb, "clearContents")
			webURL := send(class("NSURL"), "URLWithString:", nsString("https://example.com/not-a-file"))
			arr := send(class("NSArray"), "arrayWithObject:", webURL)
			send(pb, "writeObjects:", arr)
		})
		testDragPB = pb
		testDragMask = nsDragOperationCopy | nsDragOperationLink
		testDragLoc = msgConvPoint(w.view, sel("convertPoint:toView:"), nsPoint{X: 100, Y: 50}, objc.ID(0))
		opNonFile = uint64(send(w.view, "draggingEntered:", dragInfo))
	})
	if opNonFile != nsDragOperationNone {
		t.Fatalf("non-file URL draggingEntered returned %d, want %d", opNonFile, nsDragOperationNone)
	}
	if len(h.events) != 1 || h.events[0].Formats&platform.ClipboardFiles != 0 || h.events[0].Formats != platform.ClipboardURLs {
		t.Fatalf("non-file URL event = %+v", h.events)
	}

	// Real file URLs with flipped-Y coordinate conversion verification.
	var enterOp, updateOp uint64
	var prepOK, dropOK bool
	onMain(t, func() {
		h.events = nil
		withPool(func() {
			send(pb, "clearContents")
			u1 := send(class("NSURL"), "fileURLWithPath:", nsString(fileA))
			u2 := send(class("NSURL"), "fileURLWithPath:", nsString(fileB))
			arr := send(class("NSMutableArray"), "array")
			send(arr, "addObject:", u1)
			send(arr, "addObject:", u2)
			send(pb, "writeObjects:", arr)
		})
		testDragMask = nsDragOperationCopy | nsDragOperationLink
		testDragLoc = msgConvPoint(w.view, sel("convertPoint:toView:"), nsPoint{X: 120, Y: 80}, objc.ID(0))
		enterOp = uint64(send(w.view, "draggingEntered:", dragInfo))

		testDragLoc = msgConvPoint(w.view, sel("convertPoint:toView:"), nsPoint{X: 200, Y: 150}, objc.ID(0))
		updateOp = uint64(send(w.view, "draggingUpdated:", dragInfo))
		send(w.view, "draggingExited:", dragInfo)

		enterOp = uint64(send(w.view, "draggingEntered:", dragInfo))
		prepOK = sendBool(w.view, "prepareForDragOperation:", dragInfo)
		dropOK = sendBool(w.view, "performDragOperation:", dragInfo)
	})
	if enterOp != nsDragOperationCopy || updateOp != nsDragOperationCopy || !prepOK || !dropOK {
		t.Fatalf("drag sequence ops = (%d, %d, prep=%v, drop=%v)", enterOp, updateOp, prepOK, dropOK)
	}
	if len(h.events) != 5 {
		t.Fatalf("expected 5 drag events, got %d: %+v", len(h.events), h.events)
	}
	e0 := h.events[0]
	if e0.Kind != platform.ExternalDragMove || math.Abs(float64(e0.X-120)) > 0.5 || math.Abs(float64(e0.Y-80)) > 0.5 {
		t.Fatalf("enter event = %+v, want Move near (120, 80)", e0)
	}
	if e0.Formats != platform.ClipboardFiles || e0.Allowed != (platform.DragCopy|platform.DragLink) || len(e0.Data.Files) != 0 {
		t.Fatalf("enter event payload mismatch: %+v", e0)
	}
	if h.events[1].Kind != platform.ExternalDragMove || math.Abs(float64(h.events[1].X-200)) > 0.5 || math.Abs(float64(h.events[1].Y-150)) > 0.5 {
		t.Fatalf("update event = %+v, want Move near (200, 150)", h.events[1])
	}
	if h.events[2].Kind != platform.ExternalDragLeave {
		t.Fatalf("exit event = %+v, want Leave", h.events[2])
	}
	dropEv := h.events[4]
	if dropEv.Kind != platform.ExternalDragDrop {
		t.Fatalf("drop event = %+v, want Drop", dropEv)
	}
	slices.Sort(dropEv.Data.Files)
	wantFiles := []string{fileA, fileB}
	slices.Sort(wantFiles)
	if !reflect.DeepEqual(dropEv.Data.Files, wantFiles) {
		t.Fatalf("dropped files = %v, want %v", dropEv.Data.Files, wantFiles)
	}

	// Move-only file drags are rejected during hover, and Drop rejection returns false.
	var moveOp uint64
	var rejectedDrop bool
	onMain(t, func() {
		testDragMask = nsDragOperationMove
		moveOp = uint64(send(w.view, "draggingEntered:", dragInfo))
		send(w.view, "draggingExited:", dragInfo)

		origReply := h.reply
		h.reply = func(e platform.ExternalDragEvent) platform.DragOperation {
			if e.Kind == platform.ExternalDragDrop {
				return platform.DragNone
			}
			return platform.DragCopy
		}
		testDragMask = nsDragOperationCopy | nsDragOperationMove
		_ = send(w.view, "draggingEntered:", dragInfo)
		rejectedDrop = sendBool(w.view, "performDragOperation:", dragInfo)
		h.reply = origReply
	})
	if moveOp != nsDragOperationNone || rejectedDrop {
		t.Fatalf("Move-only / rejected Drop = (moveOp=%d, rejectedDrop=%v), want (0, false)", moveOp, rejectedDrop)
	}

	// Closing a window mid-drag must synthesize ExternalDragLeave before closing.
	onMain(t, func() {
		h.events = nil
		_ = send(w.view, "draggingEntered:", dragInfo)
		pw.Close()
	})
	if len(h.events) != 2 || h.events[1].Kind != platform.ExternalDragLeave {
		t.Fatalf("close during hover events = %+v, want [Move Leave]", h.events)
	}
}

var (
	spyOwnerOnce sync.Once
	clsSpyOwner  objc.Class
	spyProvides  atomic.Int32
	spyDataMap   map[string][]byte
)

func testSpyPasteboardOwnerClass() objc.Class {
	spyOwnerOnce.Do(func() {
		cls, err := objc.RegisterClass("AmbiTestSpyPasteboardOwner", objc.GetClass("NSObject"), nil, nil, []objc.MethodDef{
			{Cmd: sel("pasteboard:provideDataForType:"), Fn: func(_ objc.ID, _ objc.SEL, pb, typ objc.ID) {
				spyProvides.Add(1)
				name := goString(typ)
				if b, ok := spyDataMap[name]; ok {
					send(pb, "setData:forType:", nsData(b), typ)
				}
			}},
		})
		if err != nil {
			panic(err)
		}
		clsSpyOwner = cls
	})
	return clsSpyOwner
}

func TestGUIDarwinExternalDragMultiFormatAndPrivacy(t *testing.T) {
	requireGUI(t)

	h := &dragRecorder{
		recorder: &recorder{allowClose: true},
		reply: func(e platform.ExternalDragEvent) platform.DragOperation {
			if e.Kind == platform.ExternalDragLeave {
				return platform.DragNone
			}
			if e.Allowed&platform.DragMove != 0 {
				return platform.DragMove
			}
			return platform.DragCopy
		},
	}

	var pw platform.Window
	var w *window
	var pb, dragInfo, spyOwner objc.ID
	var customType = "com.ambi.test.drag.custom"

	onMain(t, func() {
		var err error
		pw, err = gui.NewWindow(platform.WindowOptions{Title: "ambi rich drag", Width: 400, Height: 300, Hidden: true}, h)
		if err != nil {
			t.Fatal(err)
		}
		w = pw.(*window)
		pb = send(class("NSPasteboard"), "pasteboardWithUniqueName")
		dragInfo = send(objc.ID(testDraggingInfoClass()), "new")
		spyOwner = send(objc.ID(testSpyPasteboardOwnerClass()), "new")
	})
	t.Cleanup(func() {
		onMain(t, func() {
			if spyOwner != 0 {
				send(spyOwner, "release")
			}
			if dragInfo != 0 {
				send(dragInfo, "release")
			}
			if pb != 0 {
				send(pb, "releaseGlobally")
			}
			if pw != nil && !w.closed {
				pw.Close()
			}
		})
	})

	// D1145 privacy guarantee: promise owner must NOT receive provideDataForType:
	// during ClipboardFormats() or draggingEntered:/draggingUpdated:.
	var hoverOp, updateOp uint64
	var dropOK bool
	var formatsCheck platform.ClipboardFormat
	var hoverProvides, dropProvides int32
	onMain(t, func() {
		spyProvides.Store(0)
		withPool(func() {
			strName := goString(nsPasteboardTypeString)
			htmlName := goString(nsPasteboardTypeHTML)
			urlName := goString(nsPasteboardTypeURL)
			spyDataMap = map[string][]byte{
				strName:    []byte("spy text"),
				htmlName:   []byte("<b>spy</b>"),
				urlName:    []byte("https://ambi.invalid/spy"),
				customType: {0x0a, 0x0b},
			}
			types := send(class("NSMutableArray"), "array")
			send(types, "addObject:", nsPasteboardTypeString)
			send(types, "addObject:", nsPasteboardTypeHTML)
			send(types, "addObject:", nsPasteboardTypeURL)
			send(types, "addObject:", nsString(customType))
			send(pb, "declareTypes:owner:", types, spyOwner)
		})

		gui.pasteboard = func() objc.ID { return pb }
		defer func() {
			gui.pasteboard = func() objc.ID { return send(class("NSPasteboard"), "generalPasteboard") }
		}()
		formatsCheck = gui.ClipboardFormats()

		testDragPB = pb
		testDragMask = nsDragOperationCopy | nsDragOperationMove
		testDragLoc = msgConvPoint(w.view, sel("convertPoint:toView:"), nsPoint{X: 80, Y: 60}, objc.ID(0))
		hoverOp = uint64(send(w.view, "draggingEntered:", dragInfo))
		updateOp = uint64(send(w.view, "draggingUpdated:", dragInfo))
		hoverProvides = spyProvides.Load()

		dropOK = sendBool(w.view, "performDragOperation:", dragInfo)
		dropProvides = spyProvides.Load()
	})

	wantMask := platform.ClipboardText | platform.ClipboardHTML | platform.ClipboardURLs | platform.ClipboardCustom
	if formatsCheck != wantMask {
		t.Fatalf("ClipboardFormats on promised pb = %b, want %b", formatsCheck, wantMask)
	}
	if hoverProvides != 0 {
		t.Fatalf("D1145 privacy violation: hover/ClipboardFormats resolved %d promised types (want 0)", hoverProvides)
	}
	if hoverOp != nsDragOperationMove || updateOp != nsDragOperationMove || !dropOK || dropProvides == 0 {
		t.Fatalf("rich drag result = (hover=%d update=%d drop=%v dropProvides=%d)", hoverOp, updateOp, dropOK, dropProvides)
	}
	if len(h.events) != 3 {
		t.Fatalf("expected 3 drag events, got %d: %+v", len(h.events), h.events)
	}
	dropData := h.events[2].Data
	if dropData.Text != "spy text" || dropData.HTML != "<b>spy</b>" ||
		!reflect.DeepEqual(dropData.URLs, []string{"https://ambi.invalid/spy"}) ||
		!bytes.Equal(dropData.Custom[customType], []byte{0x0a, 0x0b}) {
		t.Fatalf("dropped rich data mismatch: %+v", dropData)
	}

	// Oversized drop payload (>16 MiB) must emit ExternalDragLeave and return false.
	var oversizedDrop bool
	onMain(t, func() {
		h.events = nil
		withPool(func() {
			types := send(class("NSArray"), "arrayWithObject:", nsString(customType))
			send(pb, "declareTypes:owner:", types, objc.ID(0))
			oversized := make([]byte, platform.MaxDataPackageBytes+1)
			send(pb, "setData:forType:", nsData(oversized), nsString(customType))
		})
		_ = send(w.view, "draggingEntered:", dragInfo)
		oversizedDrop = sendBool(w.view, "performDragOperation:", dragInfo)
	})
	if oversizedDrop {
		t.Fatalf("oversized drop unexpectedly returned true")
	}
	if len(h.events) != 2 || h.events[1].Kind != platform.ExternalDragLeave {
		t.Fatalf("oversized drop events = %+v, want [Move Leave]", h.events)
	}

	// Partial oversized custom + valid Text must still deliver Text.
	var partialOK bool
	onMain(t, func() {
		h.events = nil
		withPool(func() {
			types := send(class("NSMutableArray"), "array")
			send(types, "addObject:", nsPasteboardTypeString)
			send(types, "addObject:", nsString(customType))
			send(pb, "declareTypes:owner:", types, objc.ID(0))
			send(pb, "setString:forType:", nsString("partial survive"), nsPasteboardTypeString)
			send(pb, "setData:forType:", nsData(make([]byte, platform.MaxDataPackageBytes+1)), nsString(customType))
		})
		_ = send(w.view, "draggingEntered:", dragInfo)
		partialOK = sendBool(w.view, "performDragOperation:", dragInfo)
	})
	if !partialOK || len(h.events) != 2 || h.events[1].Data.Text != "partial survive" || len(h.events[1].Data.Custom) != 0 {
		t.Fatalf("partial oversized drop = (ok=%v events=%+v)", partialOK, h.events)
	}

	// Mixed Files+Text must preserve DragMove instead of forcing Copy-only.
	var mixedHover uint64
	var mixedDrop bool
	onMain(t, func() {
		h.events = nil
		withPool(func() {
			objs := send(class("NSArray"), "arrayWithObject:", send(class("NSURL"), "fileURLWithPath:", nsString("/tmp/mixed.txt")))
			send(pb, "clearContents")
			sendBool(pb, "writeObjects:", objs)
			types := send(class("NSArray"), "arrayWithObject:", nsPasteboardTypeString)
			send(pb, "addTypes:owner:", types, objc.ID(0))
			sendBool(pb, "setString:forType:", nsString("mixed text"), nsPasteboardTypeString)
		})
		testDragMask = nsDragOperationCopy | nsDragOperationMove
		mixedHover = uint64(send(w.view, "draggingEntered:", dragInfo))
		mixedDrop = sendBool(w.view, "performDragOperation:", dragInfo)
	})
	if mixedHover != nsDragOperationMove || !mixedDrop || len(h.events) != 2 ||
		len(h.events[1].Data.Files) != 1 || h.events[1].Data.Text != "mixed text" {
		t.Fatalf("mixed Files+Text drop = (hover=%d drop=%v events=%+v)", mixedHover, mixedDrop, h.events)
	}
}

func TestGUIDarwinRevealAndTrashFile(t *testing.T) {
	requireGUI(t)
	t.Cleanup(func() {
		onMain(t, func() { gui.revealWorkspace, gui.trashWorkspace = nil, nil })
	})
	dir := t.TempDir()
	path := filepath.Join(dir, "reveal me ")
	if err := os.WriteFile(path, []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	urlPath := func(urls objc.ID) string {
		return goString(send(send(urls, "objectAtIndex:", uint64(0)), "path"))
	}

	results := make(chan error, 8)
	var revealed, trashed string
	var trashReport func(error)
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	onMain(t, func() {
		gui.revealWorkspace = func(urls objc.ID) { revealed = urlPath(urls) }
		gui.trashWorkspace = func(urls objc.ID, report func(error)) { trashed, trashReport = urlPath(urls), report }
		gui.RevealFile(context.Background(), path, nil, func(err error) { results <- err })
		gui.TrashFile(context.Background(), path, nil, func(err error) { results <- err })
		gui.RevealFile(canceled, path, nil, func(err error) { results <- err })
		gui.TrashFile(context.Background(), filepath.Join(dir, "missing"), nil, func(err error) { results <- err })
	})
	if err := <-results; err != nil || revealed != path {
		t.Fatalf("RevealFile = %v, revealed %q", err, revealed)
	}
	if err := <-results; !errors.Is(err, platform.ErrCanceled) {
		t.Fatalf("canceled RevealFile = %v", err)
	}
	if err := <-results; !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("missing TrashFile = %v", err)
	}
	if trashed != path || trashReport == nil {
		t.Fatalf("TrashFile passed %q to NSWorkspace", trashed)
	}
	// The completion handler result is reported as is.
	trashReport(nil)
	if err := <-results; err != nil {
		t.Fatalf("TrashFile = %v", err)
	}

	var userCanceled, failure error
	onMain(t, func() {
		withPool(func() {
			userCanceled = nsErrorToError(send(class("NSError"), "errorWithDomain:code:userInfo:", nsString(nsCocoaErrorDomain), int64(nsUserCancelledError), objc.ID(0)), "x")
			failure = nsErrorToError(send(class("NSError"), "errorWithDomain:code:userInfo:", nsString(nsCocoaErrorDomain), int64(4), objc.ID(0)), "x")
		})
	})
	if !errors.Is(userCanceled, platform.ErrCanceled) || failure == nil || errors.Is(failure, platform.ErrCanceled) {
		t.Fatalf("nsErrorToError = (%v, %v)", userCanceled, failure)
	}
}

func TestGUIDarwinShare(t *testing.T) {
	requireGUI(t)
	t.Cleanup(func() { onMain(t, func() { gui.showSharePicker = nil }) })
	h := &recorder{allowClose: true}
	var w *window
	onMain(t, func() {
		pw, err := gui.NewWindow(platform.WindowOptions{Title: "ambi share", Width: 360, Height: 240, Hidden: true}, h)
		if err != nil {
			t.Fatal(err)
		}
		w = pw.(*window)
	})
	t.Cleanup(func() {
		onMain(t, func() {
			if !w.closed {
				w.Close()
			}
		})
	})
	var support platform.CapabilitySupport
	onMain(t, func() { support = gui.ShareSupport(w) })
	if support != platform.CapabilitySupported {
		t.Fatalf("ShareSupport = %v", support)
	}

	type shown struct {
		picker objc.ID
		rect   nsRect
	}
	shows := make(chan shown, 8)
	results := make(chan error, 8)
	onMain(t, func() {
		gui.showSharePicker = func(picker objc.ID, rect nsRect) { shows <- shown{send(picker, "retain"), rect} }
	})
	share := func(ctx context.Context, data platform.ShareData) {
		onMain(t, func() {
			gui.Share(ctx, w, data, platform.Rect{X: 10, Y: 20, W: 30, H: 40}, func(err error) { results <- err })
		})
	}
	delegateOf := func(picker objc.ID) (d objc.ID) {
		onMain(t, func() { d = send(picker, "delegate") })
		return d
	}

	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	share(canceled, platform.ShareData{Clipboard: platform.ClipboardData{Text: "x"}})
	share(context.Background(), platform.ShareData{StreamFiles: []platform.ShareStreamFile{{Name: "v"}}})
	if err := <-results; !errors.Is(err, platform.ErrCanceled) {
		t.Fatalf("canceled Share = %v", err)
	}
	if err := <-results; !errors.Is(err, platform.ErrUnsupported) {
		t.Fatalf("stream Share = %v", err)
	}

	// Dismissing the picker reports ErrCanceled.
	share(context.Background(), platform.ShareData{Clipboard: platform.ClipboardData{Text: "dismiss"}})
	first := <-shows
	if first.rect != (nsRect{Origin: nsPoint{X: 10, Y: 20}, Size: nsSize{W: 30, H: 40}}) {
		t.Fatalf("picker rect = %+v", first.rect)
	}
	firstDelegate := delegateOf(first.picker)
	onMain(t, func() { send(firstDelegate, "sharingServicePicker:didChooseSharingService:", first.picker, objc.ID(0)) })
	if err := <-results; !errors.Is(err, platform.ErrCanceled) {
		t.Fatalf("dismissed Share = %v", err)
	}

	// Choosing a service waits for the service to report completion.
	share(context.Background(), platform.ShareData{Clipboard: platform.ClipboardData{Text: "send"}})
	second := <-shows
	d := delegateOf(second.picker)
	var service objc.ID
	onMain(t, func() {
		service = send(send(class("NSObject"), "alloc"), "init")
		send(d, "sharingServicePicker:didChooseSharingService:", second.picker, service)
	})
	select {
	case err := <-results:
		t.Fatalf("Share reported %v before the service finished", err)
	case <-time.After(50 * time.Millisecond):
	}
	onMain(t, func() {
		send(d, "sharingService:didShareItems:", service, objc.ID(0))
		send(service, "release")
	})
	if err := <-results; err != nil {
		t.Fatalf("completed Share = %v", err)
	}

	// A newer Share on the same window cancels the open one, and canceling ctx
	// ends a visible picker.
	ctx, cancelShown := context.WithCancel(context.Background())
	share(ctx, platform.ShareData{Clipboard: platform.ClipboardData{Text: "old"}})
	old := <-shows
	defer onMain(t, func() { send(old.picker, "release") })
	share(context.Background(), platform.ShareData{Clipboard: platform.ClipboardData{Text: "new"}})
	newest := <-shows
	if err := <-results; !errors.Is(err, platform.ErrCanceled) {
		t.Fatalf("replaced Share = %v", err)
	}
	cancelShown()
	select {
	case err := <-results:
		t.Fatalf("canceling a finished Share reported again: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	// Closing the window ends the newest session.
	onMain(t, func() { w.Close() })
	if err := <-results; !errors.Is(err, platform.ErrCanceled) {
		t.Fatalf("Share after window close = %v", err)
	}
	onMain(t, func() {
		if d := send(newest.picker, "delegate"); d != 0 {
			t.Errorf("picker keeps delegate %#x after the session ended", d)
		}
	})
	for _, p := range []objc.ID{first.picker, second.picker, newest.picker} {
		onMain(t, func() { send(p, "release") })
	}
}

func TestGUIDarwinShareNewestWins(t *testing.T) {
	requireGUI(t)
	var w *window
	onMain(t, func() {
		pw, err := gui.NewWindow(platform.WindowOptions{Title: "ambi share order", Width: 360, Height: 240, Hidden: true}, &recorder{allowClose: true})
		if err != nil {
			t.Fatal(err)
		}
		w = pw.(*window)
	})
	t.Cleanup(func() {
		onMain(t, func() {
			gui.showSharePicker = nil
			w.Close()
		})
	})
	type result struct {
		name string
		err  error
	}
	shows := make(chan objc.ID, 4)
	results := make(chan result, 4)
	onMain(t, func() {
		gui.showSharePicker = func(picker objc.ID, _ nsRect) { shows <- send(picker, "retain") }
	})
	share := func(name string, d platform.ClipboardData) {
		onMain(t, func() {
			gui.Share(context.Background(), w, platform.ShareData{Clipboard: d}, platform.Rect{X: 1, Y: 1, W: 4, H: 4}, func(err error) { results <- result{name, err} })
		})
	}

	// An image share still encoding is superseded by a later text share: it
	// reports ErrCanceled once encoding ends and is never shown.
	img := newFakeImage()
	share("image", platform.ClipboardData{Image: img})
	share("text", platform.ClipboardData{Text: "newer"})
	picker := <-shows
	defer onMain(t, func() { send(picker, "release") })
	img.finish(testPNG(t))
	if r := <-results; r.name != "image" || !errors.Is(r.err, platform.ErrCanceled) {
		t.Fatalf("first result = %+v, want the superseded image share canceled", r)
	}
	select {
	case <-shows:
		t.Fatal("a superseded share was shown")
	case r := <-results:
		t.Fatalf("the newest share ended early: %+v", r)
	case <-time.After(100 * time.Millisecond):
	}
	var d objc.ID
	onMain(t, func() { d = send(picker, "delegate") })
	onMain(t, func() { send(d, "sharingServicePicker:didChooseSharingService:", picker, objc.ID(0)) })
	if r := <-results; r.name != "text" || !errors.Is(r.err, platform.ErrCanceled) {
		t.Fatalf("dismissed newest share = %+v", r)
	}
}

func TestGUIDarwinSharePickerPresentsAndCancels(t *testing.T) {
	requireVisibleGUI(t)
	var w *window
	onMain(t, func() {
		pw, err := gui.NewWindow(platform.WindowOptions{Title: "ambi share picker", Width: 360, Height: 240, Hidden: true}, &recorder{allowClose: true})
		if err != nil {
			t.Fatal(err)
		}
		w = pw.(*window)
	})
	t.Cleanup(func() { onMain(t, func() { w.Close() }) })
	ctx, cancel := context.WithCancel(context.Background())
	results := make(chan error, 2)
	onMain(t, func() {
		gui.Share(ctx, w, platform.ShareData{Clipboard: platform.ClipboardData{Text: "real picker"}}, platform.Rect{X: 20, Y: 20, W: 40, H: 20}, func(err error) { results <- err })
	})
	waitFor(t, "picker session", 2*time.Second, func() bool {
		n := 0
		onMain(t, func() { n = len(gui.shareSessions) })
		return n == 1
	})
	cancel()
	select {
	case err := <-results:
		if !errors.Is(err, platform.ErrCanceled) {
			t.Fatalf("canceled picker = %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("canceling a presented picker did not report")
	}
}

func TestGUIDarwinShareItems(t *testing.T) {
	requireGUI(t)
	dir := t.TempDir()
	file := filepath.Join(dir, "a.txt")
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	counts := map[string]uint64{}
	onMain(t, func() {
		withPool(func() {
			for name, d := range map[string]platform.ClipboardData{
				"text+html": {Text: "plain", HTML: "<b>x</b>"},
				"html":      {HTML: "<b>x</b>"},
				"all":       {Text: "t", URLs: []string{"https://example.com"}, Files: []string{file}},
			} {
				items, err := shareItems(d, nil)
				if err != nil {
					t.Errorf("%s: %v", name, err)
					continue
				}
				counts[name] = uint64(send(items, "count"))
			}
			items, err := shareItems(platform.ClipboardData{}, buf.Bytes())
			if err == nil {
				counts["image"] = uint64(send(items, "count"))
			}
			if _, err := shareItems(platform.ClipboardData{}, nil); err == nil {
				t.Error("shareItems accepted an empty payload")
			}
		})
	})
	if counts["text+html"] != 1 || counts["html"] != 1 || counts["all"] != 3 || counts["image"] != 1 {
		t.Fatalf("item counts = %v", counts)
	}
}
