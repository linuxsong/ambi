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
	if gotGeneric := darwinDragOperationsToPlatform(nsDragOperationGeneric); gotGeneric != want {
		t.Fatalf("darwinDragOperationsToPlatform(Generic) = %v, want %v", gotGeneric, want)
	}
	if gotMixed := darwinDragOperationsToPlatform(nsDragOperationCopy | nsDragOperationGeneric); gotMixed != want {
		t.Fatalf("darwinDragOperationsToPlatform(Copy|Generic) = %v, want %v", gotMixed, want)
	}
	if darwinDragOperationsToPlatform(0) != platform.DragNone {
		t.Fatal("darwinDragOperationsToPlatform(0) should be DragNone")
	}

	cases := []struct {
		op, allowed platform.DragOperation
		rawMask     uint64
		want        uint64
	}{
		{platform.DragCopy, platform.DragCopy | platform.DragMove, nsDragOperationCopy | nsDragOperationMove, nsDragOperationCopy},
		{platform.DragCopy | platform.DragMove, platform.DragCopy | platform.DragMove, nsDragOperationCopy | nsDragOperationMove, nsDragOperationCopy},
		{platform.DragLink | platform.DragMove, platform.DragLink | platform.DragMove, nsDragOperationLink | nsDragOperationMove, nsDragOperationLink},
		{platform.DragMove, platform.DragCopy | platform.DragMove, nsDragOperationCopy | nsDragOperationMove, nsDragOperationMove},
		{platform.DragLink, platform.DragCopy | platform.DragLink, nsDragOperationCopy | nsDragOperationLink, nsDragOperationLink},
		{platform.DragMove, platform.DragCopy, nsDragOperationCopy, nsDragOperationNone},
		{platform.DragCopy, 0, nsDragOperationNone, nsDragOperationNone},
		{platform.DragNone, platform.DragCopy, nsDragOperationCopy, nsDragOperationNone},
		// AppKit intersection contract for NSDragOperationGeneric (1<<2):
		{platform.DragCopy, want, nsDragOperationGeneric, nsDragOperationGeneric},
		{platform.DragMove, want, nsDragOperationGeneric, nsDragOperationGeneric},
		{platform.DragLink, want, nsDragOperationGeneric, nsDragOperationGeneric},
		{platform.DragCopy, want, nsDragOperationCopy | nsDragOperationGeneric, nsDragOperationCopy},
		{platform.DragMove, want, nsDragOperationCopy | nsDragOperationGeneric, nsDragOperationGeneric},
		// Exact bit absent and Generic absent => None.
		{platform.DragCopy, platform.DragCopy, nsDragOperationMove, nsDragOperationNone},
	}
	for _, tc := range cases {
		if got := platformDragOperationToDarwin(tc.op, tc.allowed, tc.rawMask); got != tc.want {
			t.Errorf("platformDragOperationToDarwin(%v, %v, %#x) = %d, want %d", tc.op, tc.allowed, tc.rawMask, got, tc.want)
		}
	}

	fileCases := []struct {
		op, allowed platform.DragOperation
		rawMask     uint64
		want        uint64
	}{
		{platform.DragCopy, platform.DragCopy | platform.DragMove, nsDragOperationCopy | nsDragOperationMove, nsDragOperationCopy},
		{platform.DragCopy, want, nsDragOperationGeneric, nsDragOperationGeneric},
		{platform.DragCopy, want, nsDragOperationCopy | nsDragOperationGeneric, nsDragOperationCopy},
		{platform.DragMove, want, nsDragOperationGeneric, nsDragOperationNone},
		{platform.DragCopy | platform.DragMove, platform.DragMove, nsDragOperationMove, nsDragOperationNone},
		{platform.DragMove, platform.DragMove, nsDragOperationMove, nsDragOperationNone},
		{platform.DragCopy, 0, nsDragOperationNone, nsDragOperationNone},
		{platform.DragNone, platform.DragCopy, nsDragOperationCopy, nsDragOperationNone},
	}
	for _, tc := range fileCases {
		if got := platformFileDragOperationToDarwin(tc.op, tc.allowed, tc.rawMask); got != tc.want {
			t.Errorf("platformFileDragOperationToDarwin(%v, %v, %#x) = %d, want %d", tc.op, tc.allowed, tc.rawMask, got, tc.want)
		}
	}
}

var (
	testDragViewSpyOnce sync.Once
	clsTestDragViewSpy  objc.Class
	testSpyPBOnce       sync.Once
	clsTestSpyPB        objc.Class
	testSpyPBTypes      objc.ID
	testSpyPBString     objc.ID
	testSpyPBHasString  bool
	testSpyPBObjects    objc.ID
)

func testDragViewSpyClass() objc.Class {
	testDragViewSpyOnce.Do(func() {
		cls, err := objc.RegisterClass("AmbiTestDragViewSpy", objc.GetClass("NSObject"), nil, nil, []objc.MethodDef{
			{Cmd: sel("convertPoint:fromView:"), Fn: func(_ objc.ID, _ objc.SEL, pt nsPoint, _ objc.ID) nsPoint {
				return pt
			}},
		})
		if err != nil {
			panic(err)
		}
		clsTestDragViewSpy = cls
	})
	return clsTestDragViewSpy
}

func testSpyPasteboardClass() objc.Class {
	testSpyPBOnce.Do(func() {
		cls, err := objc.RegisterClass("AmbiTestPasteboardSpy", objc.GetClass("NSObject"), nil, nil, []objc.MethodDef{
			{Cmd: sel("types"), Fn: func(objc.ID, objc.SEL) objc.ID { return testSpyPBTypes }},
			{Cmd: sel("dataForType:"), Fn: func(objc.ID, objc.SEL, objc.ID) objc.ID { return 0 }},
			{Cmd: sel("stringForType:"), Fn: func(_ objc.ID, _ objc.SEL, typ objc.ID) objc.ID {
				if testSpyPBHasString && typ != 0 && nsPasteboardTypeString != 0 && sendBool(typ, "isEqualToString:", nsPasteboardTypeString) {
					return testSpyPBString
				}
				return 0
			}},
			{Cmd: sel("readObjectsForClasses:options:"), Fn: func(objc.ID, objc.SEL, objc.ID, objc.ID) objc.ID {
				return testSpyPBObjects
			}},
		})
		if err != nil {
			panic(err)
		}
		clsTestSpyPB = cls
	})
	return clsTestSpyPB
}

func TestDarwinDraggingMoveAndPerformDropAllowedSet(t *testing.T) {
	if err := loadRuntime(); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	fileA := filepath.Join(dir, "a.txt")
	if err := os.WriteFile(fileA, []byte("a"), 0644); err != nil {
		t.Fatal(err)
	}

	onAnyMain(t, func() {
		var pb, dragInfo, spyView objc.ID
		withPool(func() {
			pb = send(objc.ID(testSpyPasteboardClass()), "new")
			dragInfo = send(objc.ID(testDraggingInfoClass()), "new")
			spyView = send(objc.ID(testDragViewSpyClass()), "new")
		})
		defer withPool(func() {
			testSpyPBTypes = 0
			testSpyPBString = 0
			testSpyPBHasString = false
			testSpyPBObjects = 0
			if spyView != 0 {
				send(spyView, "release")
			}
			if dragInfo != 0 {
				send(dragInfo, "release")
			}
			if pb != 0 {
				send(pb, "release")
			}
		})

		rec := &dragRecorder{
			recorder: &recorder{},
			reply: func(ev platform.ExternalDragEvent) platform.DragOperation {
				if ev.Kind == platform.ExternalDragLeave {
					return platform.DragNone
				}
				return platform.DragMove | platform.DragCopy
			},
		}
		win := &window{app: &app{}, ready: true, view: spyView, h: rec}
		testDragPB = pb
		testDragLoc = nsPoint{X: 42, Y: 24}

		// 1. Explicit allowed == 0 emits AllowedSet: true, Allowed: DragNone and rejects with nsDragOperationNone.
		withPool(func() {
			testSpyPBTypes = send(class("NSArray"), "arrayWithObject:", nsPasteboardTypeString)
			testSpyPBString = nsString("hello")
			testSpyPBHasString = true
			testSpyPBObjects = 0
			testDragMask = nsDragOperationNone
			if gotOp := win.draggingMove(dragInfo); gotOp != nsDragOperationNone {
				t.Errorf("draggingMove(allowed=0) = %d, want nsDragOperationNone", gotOp)
				return
			}
			if len(rec.events) != 1 || !rec.events[0].AllowedSet || rec.events[0].Allowed != platform.DragNone {
				t.Errorf("draggingMove(allowed=0) event = %+v, want AllowedSet=true Allowed=DragNone", rec.events)
				return
			}
			if win.performDragOperation(dragInfo) {
				t.Error("performDragOperation(allowed=0) = true, want false")
				return
			}
			if len(rec.events) != 2 || !rec.events[1].AllowedSet || rec.events[1].Allowed != platform.DragNone {
				t.Errorf("performDragOperation(allowed=0) event = %+v", rec.events)
				return
			}
		})

		// 2. HasText dominance: empty string + file URL with Move-only allowed must treat payload as non-pure-file and accept Move.
		rec.events = nil
		withPool(func() {
			types := send(class("NSMutableArray"), "array")
			send(types, "addObject:", nsPasteboardTypeFileURL)
			send(types, "addObject:", nsPasteboardTypeString)
			testSpyPBTypes = types
			testSpyPBString = nsString("")
			testSpyPBHasString = true
			testSpyPBObjects = send(class("NSArray"), "arrayWithObject:", send(class("NSURL"), "fileURLWithPath:", nsString(fileA)))
			testDragMask = nsDragOperationMove
			if gotOp := win.draggingMove(dragInfo); gotOp != nsDragOperationMove {
				t.Errorf("draggingMove(empty text + file, Move) = %d, want nsDragOperationMove", gotOp)
				return
			}
			if !win.performDragOperation(dragInfo) {
				t.Error("performDragOperation(HasText=true Text=\"\" + file, Move-only) = false, want true")
				return
			}
			if len(rec.events) != 2 {
				t.Errorf("expected 2 events, got %d: %+v", len(rec.events), rec.events)
				return
			}
			dropEv := rec.events[1]
			if !dropEv.AllowedSet || dropEv.Allowed != platform.DragMove || !dropEv.Data.HasText || dropEv.Data.Text != "" || len(dropEv.Data.Files) != 1 {
				t.Errorf("drop event = %+v, want AllowedSet=true Allowed=Move HasText=true Text=\"\" Files=[%q]", dropEv, fileA)
			}
		})

		// 3. NSDragOperationGeneric alone offers Copy|Move|Link; handler picking Copy returns nsDragOperationGeneric and accepts drop.
		wantAll := platform.DragCopy | platform.DragMove | platform.DragLink
		rec.reply = func(ev platform.ExternalDragEvent) platform.DragOperation {
			if ev.Kind == platform.ExternalDragLeave {
				return platform.DragNone
			}
			return platform.DragCopy
		}
		rec.events = nil
		withPool(func() {
			testSpyPBTypes = send(class("NSArray"), "arrayWithObject:", nsPasteboardTypeString)
			testSpyPBString = nsString("generic-text")
			testSpyPBHasString = true
			testSpyPBObjects = 0
			testDragMask = nsDragOperationGeneric
			if gotOp := win.draggingMove(dragInfo); gotOp != nsDragOperationGeneric {
				t.Errorf("draggingMove(Generic) = %d, want nsDragOperationGeneric(%d)", gotOp, nsDragOperationGeneric)
				return
			}
			if !win.performDragOperation(dragInfo) {
				t.Error("performDragOperation(Generic) = false, want true")
				return
			}
			if len(rec.events) != 2 || rec.events[0].Allowed != wantAll || rec.events[1].Allowed != wantAll {
				t.Errorf("Generic events = %+v, want Allowed=Copy|Move|Link", rec.events)
			}
		})

		// 4. NSDragOperationCopy | NSDragOperationGeneric prefers exact nsDragOperationCopy when handler selects Copy.
		rec.events = nil
		withPool(func() {
			testSpyPBTypes = send(class("NSArray"), "arrayWithObject:", nsPasteboardTypeString)
			testSpyPBString = nsString("copy-or-generic")
			testSpyPBHasString = true
			testSpyPBObjects = 0
			testDragMask = nsDragOperationCopy | nsDragOperationGeneric
			if gotOp := win.draggingMove(dragInfo); gotOp != nsDragOperationCopy {
				t.Errorf("draggingMove(Copy|Generic) = %d, want nsDragOperationCopy(%d)", gotOp, nsDragOperationCopy)
				return
			}
			if !win.performDragOperation(dragInfo) {
				t.Error("performDragOperation(Copy|Generic) = false, want true")
			}
		})

		// 5. Pure file drop with NSDragOperationGeneric alone maps to nsDragOperationGeneric and accepts drop.
		rec.events = nil
		withPool(func() {
			testSpyPBTypes = send(class("NSArray"), "arrayWithObject:", nsPasteboardTypeFileURL)
			testSpyPBString = 0
			testSpyPBHasString = false
			testSpyPBObjects = send(class("NSArray"), "arrayWithObject:", send(class("NSURL"), "fileURLWithPath:", nsString(fileA)))
			testDragMask = nsDragOperationGeneric
			if gotOp := win.draggingMove(dragInfo); gotOp != nsDragOperationGeneric {
				t.Errorf("draggingMove(file-only, Generic) = %d, want nsDragOperationGeneric(%d)", gotOp, nsDragOperationGeneric)
				return
			}
			if !win.performDragOperation(dragInfo) {
				t.Error("performDragOperation(file-only, Generic) = false, want true")
				return
			}
			if len(rec.events) != 2 || rec.events[0].Allowed != wantAll || len(rec.events[1].Data.Files) != 1 {
				t.Errorf("file-only Generic events = %+v, want Allowed=Copy|Move|Link and 1 file", rec.events)
			}
		})
	})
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
			mainFail(err)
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
			mainFail(err)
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
			mainFail(err)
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
		picker   objc.ID
		delegate objc.ID
		rect     nsRect
	}
	shows := make(chan shown, 8)
	results := make(chan error, 8)
	onMain(t, func() {
		// Do not retain picker here: tests must exercise production's sole strong
		// reference across AppKit delegate unwinding (especially with NSZombieEnabled=YES).
		gui.showSharePicker = func(picker objc.ID, rect nsRect) {
			shows <- shown{picker: picker, delegate: send(picker, "delegate"), rect: rect}
		}
	})
	share := func(ctx context.Context, data platform.ShareData) {
		onMain(t, func() {
			gui.Share(ctx, w, data, platform.Rect{X: 10, Y: 20, W: 30, H: 40}, func(err error) { results <- err })
		})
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

	// Dismissing the picker reports ErrCanceled and defers releasing both picker
	// and delegate until the top-level safepoint instead of inside the callback stack.
	share(context.Background(), platform.ShareData{Clipboard: platform.ClipboardData{Text: "dismiss"}})
	first := <-shows
	if first.rect != (nsRect{Origin: nsPoint{X: 10, Y: 20}, Size: nsSize{W: 30, H: 40}}) {
		t.Fatalf("picker rect = %+v", first.rect)
	}
	var firstDeferred, firstDelCleared bool
	onMain(t, func() {
		send(first.delegate, "sharingServicePicker:didChooseSharingService:", first.picker, objc.ID(0))
		firstDeferred = slices.Contains(gui.pendingReleases, first.picker) && slices.Contains(gui.pendingReleases, first.delegate)
		firstDelCleared = send(first.picker, "delegate") == 0
	})
	if !firstDeferred || !firstDelCleared {
		t.Fatalf("dismiss callback release/delegate state: deferred=%v delCleared=%v", firstDeferred, firstDelCleared)
	}
	if err := <-results; !errors.Is(err, platform.ErrCanceled) {
		t.Fatalf("dismissed Share = %v", err)
	}
	waitFor(t, "dismissed share deferred releases drained", 2*time.Second, func() (ok bool) {
		onMain(t, func() { ok = len(gui.pendingReleases) == 0 })
		return ok
	})

	// Choosing a service waits for the service to report completion, and both
	// picker and service/delegate releases stay deferred past callback return.
	share(context.Background(), platform.ShareData{Clipboard: platform.ClipboardData{Text: "send"}})
	second := <-shows
	var service objc.ID
	var pickerDeferred, serviceDeferred bool
	onMain(t, func() {
		service = send(send(class("NSObject"), "alloc"), "init")
		send(second.delegate, "sharingServicePicker:didChooseSharingService:", second.picker, service)
		// Drop the test's retain so shareSession holds the sole reference to service.
		send(service, "release")
		pickerDeferred = slices.Contains(gui.pendingReleases, second.picker)
	})
	if !pickerDeferred {
		t.Fatal("chosen service did not defer picker release past callback return")
	}
	select {
	case err := <-results:
		t.Fatalf("Share reported %v before the service finished", err)
	case <-time.After(50 * time.Millisecond):
	}
	onMain(t, func() {
		send(second.delegate, "sharingService:didShareItems:", service, objc.ID(0))
		serviceDeferred = slices.Contains(gui.pendingReleases, service) && slices.Contains(gui.pendingReleases, second.delegate)
	})
	if !serviceDeferred {
		t.Fatal("didShareItems did not defer service/delegate release past callback return")
	}
	if err := <-results; err != nil {
		t.Fatalf("completed Share = %v", err)
	}
	waitFor(t, "completed share deferred releases drained", 2*time.Second, func() (ok bool) {
		onMain(t, func() { ok = len(gui.pendingReleases) == 0 })
		return ok
	})

	// A newer Share on the same window cancels the open one, and canceling ctx
	// ends a visible picker.
	ctx, cancelShown := context.WithCancel(context.Background())
	share(ctx, platform.ShareData{Clipboard: platform.ClipboardData{Text: "old"}})
	<-shows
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
	// Closing the window ends the newest session and clears its delegate before
	// the deferred release drains.
	var newestDelCleared bool
	onMain(t, func() {
		w.Close()
		newestDelCleared = slices.Contains(gui.pendingReleases, newest.picker) && send(newest.picker, "delegate") == 0
	})
	if !newestDelCleared {
		t.Fatal("closing window did not clear newest picker delegate before deferred release")
	}
	if err := <-results; !errors.Is(err, platform.ErrCanceled) {
		t.Fatalf("Share after window close = %v", err)
	}
	waitFor(t, "closed window share deferred releases drained", 2*time.Second, func() (ok bool) {
		onMain(t, func() { ok = len(gui.pendingReleases) == 0 })
		return ok
	})
}

func TestGUIDarwinShareNewestWins(t *testing.T) {
	requireGUI(t)
	var w *window
	onMain(t, func() {
		pw, err := gui.NewWindow(platform.WindowOptions{Title: "ambi share order", Width: 360, Height: 240, Hidden: true}, &recorder{allowClose: true})
		if err != nil {
			mainFail(err)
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
	type shown struct {
		picker   objc.ID
		delegate objc.ID
	}
	shows := make(chan shown, 4)
	results := make(chan result, 4)
	onMain(t, func() {
		gui.showSharePicker = func(picker objc.ID, _ nsRect) {
			shows <- shown{picker: picker, delegate: send(picker, "delegate")}
		}
	})
	share := func(name string, d platform.ClipboardData) {
		onMain(t, func() {
			gui.Share(context.Background(), w, platform.ShareData{Clipboard: d}, platform.Rect{X: 1, Y: 1, W: 4, H: 4}, func(err error) { results <- result{name, err} })
		})
	}

	// An image share still encoding is superseded by a later text share: its
	// PendingImage is canceled immediately, it reports ErrCanceled once, and it
	// is never shown.
	img := newFakeImage()
	share("image", platform.ClipboardData{Image: img})
	share("text", platform.ClipboardData{Text: "newer"})
	shownPicker := <-shows
	if !img.canceled.Load() {
		t.Fatal("superseded share did not cancel its PendingImage")
	}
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
	onMain(t, func() {
		send(shownPicker.delegate, "sharingServicePicker:didChooseSharingService:", shownPicker.picker, objc.ID(0))
	})
	if r := <-results; r.name != "text" || !errors.Is(r.err, platform.ErrCanceled) {
		t.Fatalf("dismissed newest share = %+v", r)
	}
	waitFor(t, "newest-wins share deferred releases drained", 2*time.Second, func() (ok bool) {
		onMain(t, func() { ok = len(gui.pendingReleases) == 0 })
		return ok
	})
}

func TestGUIDarwinSharePickerPresentsAndCancels(t *testing.T) {
	requireVisibleGUI(t)
	var w *window
	onMain(t, func() {
		pw, err := gui.NewWindow(platform.WindowOptions{Title: "ambi share picker", Width: 360, Height: 240, Hidden: true}, &recorder{allowClose: true})
		if err != nil {
			mainFail(err)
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
		onMain(t, func() { n = len(gui.share.sessions) })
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
				"text+html":  {Text: "plain", HTML: "<b>x</b>"},
				"empty-text": {HasText: true},
				"html":       {HTML: "<b>x</b>"},
				"all":        {Text: "t", URLs: []string{"https://example.com"}, Files: []string{file}},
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
	if counts["text+html"] != 1 || counts["empty-text"] != 1 || counts["html"] != 1 || counts["all"] != 3 || counts["image"] != 1 {
		t.Fatalf("item counts = %v", counts)
	}
}

func TestDarwinShareItemsEmptyHasText(t *testing.T) {
	if err := loadRuntime(); err != nil {
		t.Fatalf("loadRuntime: %v", err)
	}
	onAnyMain(t, func() {
		withPool(func() {
			items, err := shareItems(platform.ClipboardData{HasText: true}, nil)
			if err != nil {
				t.Errorf("shareItems({HasText: true}) error = %v", err)
			} else if got := uint64(send(items, "count")); got != 1 {
				t.Errorf("shareItems({HasText: true}) count = %d, want 1", got)
			} else if s := goString(send(items, "objectAtIndex:", uint64(0))); s != "" {
				t.Errorf("shareItems({HasText: true})[0] = %q, want empty string", s)
			}

			itemsTextHTML, err := shareItems(platform.ClipboardData{HasText: true, HTML: "<b>x</b>"}, nil)
			if err != nil {
				t.Errorf("shareItems({HasText: true, HTML}) error = %v", err)
			} else if got := uint64(send(itemsTextHTML, "count")); got != 1 {
				t.Errorf("shareItems({HasText: true, HTML}) count = %d, want 1", got)
			} else if s := goString(send(itemsTextHTML, "objectAtIndex:", uint64(0))); s != "" {
				t.Errorf("shareItems({HasText: true, HTML})[0] = %q, want empty string", s)
			}

			itemsHTML, err := shareItems(platform.ClipboardData{HTML: "<b>x</b>"}, nil)
			if err != nil {
				t.Errorf("shareItems({HTML}) error = %v", err)
			} else if got := uint64(send(itemsHTML, "count")); got != 1 {
				t.Errorf("shareItems({HTML}) count = %d, want 1", got)
			} else if s := goString(send(itemsHTML, "objectAtIndex:", uint64(0))); s != "<b>x</b>" {
				t.Errorf("shareItems({HTML})[0] = %q, want <b>x</b>", s)
			}

			if _, err := shareItems(platform.ClipboardData{}, nil); err == nil {
				t.Error("shareItems({}) unexpectedly succeeded")
			}
		})
	})
}

var (
	testShareSpyOnce     sync.Once
	testSharePickerClass objc.Class
	testShareDelClass    objc.Class
	testShareCloseCalls  int
	testShareDeallocs    []objc.ID
)

func registerTestShareSpies() (objc.Class, objc.Class) {
	testShareSpyOnce.Do(func() {
		if err := loadRuntime(); err != nil {
			panic(err)
		}
		var err error
		testSharePickerClass, err = objc.RegisterClass("AmbiTestSharePickerSpy", objc.GetClass("NSObject"), nil, nil, []objc.MethodDef{
			{Cmd: sel("setDelegate:"), Fn: func(objc.ID, objc.SEL, objc.ID) {}},
			{Cmd: sel("close"), Fn: func(objc.ID, objc.SEL) { testShareCloseCalls++ }},
			{Cmd: sel("dealloc"), Fn: func(self objc.ID, cmd objc.SEL) {
				testShareDeallocs = append(testShareDeallocs, self)
				msgSuperVoid(&objcSuper{receiver: self, class: testSharePickerClass}, cmd)
			}},
		})
		if err != nil {
			panic(err)
		}
		testShareDelClass, err = objc.RegisterClass("AmbiTestShareDelegateSpy", objc.GetClass("NSObject"), nil, nil, []objc.MethodDef{
			{Cmd: sel("dealloc"), Fn: func(self objc.ID, cmd objc.SEL) {
				testShareDeallocs = append(testShareDeallocs, self)
				msgSuperVoid(&objcSuper{receiver: self, class: testShareDelClass}, cmd)
			}},
		})
		if err != nil {
			panic(err)
		}
	})
	return testSharePickerClass, testShareDelClass
}

type reentrantCancelImage struct {
	*fakeImage
	onCancel func()
}

func (r *reentrantCancelImage) Cancel() {
	r.canceled.Store(true)
	if r.onCancel != nil {
		r.onCancel()
	}
	r.finish(nil)
}

func TestDarwinShareDeferredReleaseAndShutdown(t *testing.T) {
	pickerCls, delCls := registerTestShareSpies()
	onAnyMain(t, func() {
		// 1. Running app: sharePickerChose(_, 0) never calls close and defers
		// releasing picker and delegate until the top-level reclaim safepoint.
		testShareCloseCalls = 0
		testShareDeallocs = nil
		a := &app{running: true, share: shareState{sessions: map[objc.ID]*shareSession{}}}
		picker := send(send(objc.ID(pickerCls), "alloc"), "init")
		del := send(send(objc.ID(delCls), "alloc"), "init")
		var gotErr error
		s := &shareSession{picker: picker, delegate: del, done: func(err error) { gotErr = err }}
		a.share.sessions[del] = s

		a.sharePickerChose(del, 0)
		if testShareCloseCalls != 0 {
			t.Errorf("sharePickerChose(_, 0) called picker.close %d times, want 0", testShareCloseCalls)
		}
		if len(testShareDeallocs) != 0 {
			t.Errorf("picker/delegate deallocated synchronously inside sharePickerChose: %v", testShareDeallocs)
		}
		if !slices.Contains(a.pendingReleases, picker) || !slices.Contains(a.pendingReleases, del) {
			t.Errorf("pendingReleases missing picker/delegate: %v", a.pendingReleases)
		}
		a.drainPostedBatch(func() {})
		if !errors.Is(gotErr, platform.ErrCanceled) {
			t.Errorf("dismissed share done err = %v, want ErrCanceled", gotErr)
		}
		a.drainReclaimSafepoint()
		if len(testShareDeallocs) != 2 || len(a.pendingReleases) != 0 {
			t.Errorf("safepoint did not release picker and delegate: deallocs=%v pending=%v", testShareDeallocs, a.pendingReleases)
		}

		// 2. Stopped app without run loop: releaseDeferred uses caller autorelease
		// pool rather than synchronously deallocating inside the callback frame.
		testShareCloseCalls = 0
		testShareDeallocs = nil
		var deallocsBeforePoolDrain int
		withPool(func() {
			aStopped := &app{share: shareState{sessions: map[objc.ID]*shareSession{}}}
			p2 := send(send(objc.ID(pickerCls), "alloc"), "init")
			d2 := send(send(objc.ID(delCls), "alloc"), "init")
			svc := send(send(objc.ID(delCls), "alloc"), "init")
			aStopped.share.sessions[d2] = &shareSession{picker: p2, delegate: d2}
			aStopped.sharePickerChose(d2, svc)
			send(svc, "release")
			if len(testShareDeallocs) != 0 {
				t.Errorf("picker deallocated inside stopped sharePickerChose: %v", testShareDeallocs)
			}
			aStopped.finishShareForDelegate(d2, nil)
			deallocsBeforePoolDrain = len(testShareDeallocs)
		})
		if deallocsBeforePoolDrain != 0 {
			t.Errorf("objects deallocated synchronously before outer pool drain: %d", deallocsBeforePoolDrain)
		}
		if len(testShareDeallocs) != 3 {
			t.Errorf("outer pool drain released %d objects, want 3", len(testShareDeallocs))
		}

		// 3. shutdown() cancels active pending requests/sessions and ignores a
		// stale presentShare closure that fires afterwards.
		testShareCloseCalls = 0
		testShareDeallocs = nil
		aShut := &app{running: true}
		win := &window{app: aShut, ready: true, view: 1, nsWindow: 1}
		pShut := send(send(objc.ID(pickerCls), "alloc"), "init")
		dShut := send(send(objc.ID(delCls), "alloc"), "init")
		var activeDone, textPendingDone, imgPendingDone []error
		aShut.share.sessions = map[objc.ID]*shareSession{
			dShut: {win: win, picker: pShut, delegate: dShut, done: func(err error) { activeDone = append(activeDone, err) }},
		}
		aShut.Share(context.Background(), win, platform.ShareData{Clipboard: platform.ClipboardData{Text: "queued"}}, platform.Rect{}, func(err error) {
			textPendingDone = append(textPendingDone, err)
		})
		img := newFakeImage()
		aShut.Share(context.Background(), win, platform.ShareData{Clipboard: platform.ClipboardData{Image: img}}, platform.Rect{}, func(err error) {
			imgPendingDone = append(imgPendingDone, err)
		})
		imgGen := aShut.share.gen
		aShut.running = false
		aShut.shutdown()
		if !img.canceled.Load() {
			t.Error("shutdown did not cancel PendingImage for pending share")
		}
		if len(textPendingDone) != 1 || !errors.Is(textPendingDone[0], platform.ErrCanceled) {
			t.Errorf("text pending share after shutdown = %v, want [ErrCanceled]", textPendingDone)
		}
		if len(imgPendingDone) != 1 || !errors.Is(imgPendingDone[0], platform.ErrCanceled) {
			t.Errorf("image pending share after shutdown = %v, want [ErrCanceled]", imgPendingDone)
		}
		if len(activeDone) != 1 || !errors.Is(activeDone[0], platform.ErrCanceled) {
			t.Errorf("superseded active share callback dropped by shutdown = %v, want [ErrCanceled]", activeDone)
		}
		// Trigger a real stale presentShare after shutdown; it must be a no-op.
		aShut.presentShare(context.Background(), win, imgGen, platform.ClipboardData{Image: img}, nil, platform.Rect{}, func(err error) {
			imgPendingDone = append(imgPendingDone, err)
		})
		aShut.drainShareCompletions()
		if len(imgPendingDone) != 1 {
			t.Errorf("stale presentShare after shutdown fired duplicate callback: %v", imgPendingDone)
		}

		// Separate window active session survives until shutdown itself.
		aShut2 := &app{running: true}
		win2 := &window{app: aShut2, ready: true, view: 1, nsWindow: 1}
		pShut2 := send(send(objc.ID(pickerCls), "alloc"), "init")
		dShut2 := send(send(objc.ID(delCls), "alloc"), "init")
		var activeOnlyDone []error
		aShut2.share.sessions = map[objc.ID]*shareSession{
			dShut2: {win: win2, picker: pShut2, delegate: dShut2, done: func(err error) { activeOnlyDone = append(activeOnlyDone, err) }},
		}
		aShut2.running = false
		aShut2.shutdown()
		if len(activeOnlyDone) != 1 || !errors.Is(activeOnlyDone[0], platform.ErrCanceled) {
			t.Errorf("active share session after shutdown = %v, want [ErrCanceled]", activeOnlyDone)
		}
		if len(aShut.share.pending) != 0 || len(aShut.share.sessions) != 0 || len(aShut.share.completions) != 0 || len(aShut2.share.sessions) != 0 {
			t.Errorf("share state not emptied by shutdown: pending=%d s1=%d comp=%d s2=%d",
				len(aShut.share.pending), len(aShut.share.sessions), len(aShut.share.completions), len(aShut2.share.sessions))
		}

		// 4. Decided completion results (nil, native error, ErrUnsupported) are
		// preserved verbatim across shutdown instead of overwritten by ErrCanceled.
		nativeErr := errors.New("native sharing failed")
		aPreserve := &app{running: true, share: shareState{sessions: map[objc.ID]*shareSession{}}}
		winP := &window{app: aPreserve, ready: true, view: 1, nsWindow: 1}
		pOk := send(send(objc.ID(pickerCls), "alloc"), "init")
		dOk := send(send(objc.ID(delCls), "alloc"), "init")
		pErr := send(send(objc.ID(pickerCls), "alloc"), "init")
		dErr := send(send(objc.ID(delCls), "alloc"), "init")
		var gotOk, gotNative, gotUnsup []error
		aPreserve.share.sessions[dOk] = &shareSession{win: winP, picker: pOk, delegate: dOk, done: func(err error) { gotOk = append(gotOk, err) }}
		aPreserve.share.sessions[dErr] = &shareSession{win: winP, picker: pErr, delegate: dErr, done: func(err error) { gotNative = append(gotNative, err) }}
		aPreserve.finishShareForDelegate(dOk, nil)
		aPreserve.finishShareForDelegate(dErr, nativeErr)
		aPreserve.Share(context.Background(), winP, platform.ShareData{StreamFiles: []platform.ShareStreamFile{{Name: "v"}}}, platform.Rect{}, func(err error) {
			gotUnsup = append(gotUnsup, err)
		})
		aPreserve.running = false
		aPreserve.shutdown()
		if len(gotOk) != 1 || gotOk[0] != nil {
			t.Errorf("shutdown overwrote success result: %v", gotOk)
		}
		if len(gotNative) != 1 || !errors.Is(gotNative[0], nativeErr) {
			t.Errorf("shutdown overwrote native error: %v", gotNative)
		}
		if len(gotUnsup) != 1 || !errors.Is(gotUnsup[0], platform.ErrUnsupported) {
			t.Errorf("shutdown overwrote ErrUnsupported: %v", gotUnsup)
		}

		// 5. During shutdown, reentrant and retry Share calls are rejected
		// without enqueuing, invoking done, or looping.
		aReent := &app{running: true, share: shareState{sessions: map[objc.ID]*shareSession{}}}
		winR := &window{app: aReent, ready: true, view: 1, nsWindow: 1}
		pR := send(send(objc.ID(pickerCls), "alloc"), "init")
		dR := send(send(objc.ID(delCls), "alloc"), "init")
		var nestedCalls, retryCalls int
		aReent.share.sessions[dR] = &shareSession{
			win: winR, picker: pR, delegate: dR,
			done: func(error) {
				for range 5 {
					aReent.Share(context.Background(), winR, platform.ShareData{Clipboard: platform.ClipboardData{Text: "nested"}}, platform.Rect{}, func(error) {
						nestedCalls++
					})
				}
				retryCalls++
			},
		}
		aReent.running = false
		aReent.shutdown()
		if retryCalls != 1 || nestedCalls != 0 || len(aReent.share.completions) != 0 || len(aReent.share.pending) != 0 {
			t.Errorf("shutdown reentrant Share was not rejected cleanly: retries=%d nested=%d comp=%d pending=%d",
				retryCalls, nestedCalls, len(aReent.share.completions), len(aReent.share.pending))
		}

		// 6. PendingImage.Cancel synchronously closing the window reentrantly must
		// settle done exactly once.
		aCancelReent := &app{running: true}
		winCObj := send(send(objc.ID(pickerCls), "alloc"), "init")
		defer withPool(func() { send(winCObj, "release") })
		winC := &window{app: aCancelReent, ready: true, view: 1, nsWindow: winCObj, panel: &trayPanel{}, h: &darwinLifecycleStubHandler{}}
		var reentDoneCalls int
		cbImg := &reentrantCancelImage{
			fakeImage: newFakeImage(),
			onCancel:  func() { winC.Close() },
		}
		aCancelReent.Share(context.Background(), winC, platform.ShareData{Clipboard: platform.ClipboardData{Image: cbImg}}, platform.Rect{}, func(error) {
			reentDoneCalls++
		})
		aCancelReent.cancelShareSessionsForWindow(winC)
		aCancelReent.drainPostedBatch(func() {})
		if !cbImg.canceled.Load() || reentDoneCalls != 1 {
			t.Errorf("reentrant Cancel close: canceled=%v calls=%d, want (true, 1)", cbImg.canceled.Load(), reentDoneCalls)
		}

		// 7. A PendingImage shared across two windows is canceled only after the
		// last active Share referencing it ends via ctxDone -> Post -> main thread.
		aShared := &app{running: true}
		wShared1 := &window{app: aShared, ready: true, view: 1, nsWindow: 1}
		wShared2 := &window{app: aShared, ready: true, view: 1, nsWindow: 2}
		sharedImg := newFakeImage()
		ctx1, cancelCtx1 := context.WithCancel(context.Background())
		var sharedDone1, sharedDone2 int
		aShared.Share(ctx1, wShared1, platform.ShareData{Clipboard: platform.ClipboardData{Image: sharedImg}}, platform.Rect{}, func(error) {
			sharedDone1++
		})
		aShared.Share(context.Background(), wShared2, platform.ShareData{Clipboard: platform.ClipboardData{Image: sharedImg}}, platform.Rect{}, func(error) {
			sharedDone2++
		})
		cancelCtx1()
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			aShared.mu.Lock()
			qLen := len(aShared.queue)
			aShared.mu.Unlock()
			if qLen > 0 {
				break
			}
			time.Sleep(time.Millisecond)
		}
		aShared.mu.Lock()
		qLen := len(aShared.queue)
		aShared.mu.Unlock()
		if qLen == 0 {
			t.Error("ctxDone goroutine did not post cancelPendingShare")
			return
		}
		aShared.drainPostedBatch(func() {})
		if sharedImg.canceled.Load() || sharedDone1 != 0 {
			t.Errorf("after drain 1: canceled=%v done1=%d, want (false, 0)", sharedImg.canceled.Load(), sharedDone1)
		}
		aShared.drainPostedBatch(func() {})
		if sharedImg.canceled.Load() || sharedDone1 != 1 {
			t.Errorf("after drain 2: canceled=%v done1=%d, want (false, 1)", sharedImg.canceled.Load(), sharedDone1)
		}
		aShared.cancelShareSessionsForWindow(wShared2)
		aShared.drainPostedBatch(func() {})
		if !sharedImg.canceled.Load() || sharedDone2 != 1 {
			t.Errorf("after drain 3: canceled=%v done2=%d, want (true, 1)", sharedImg.canceled.Load(), sharedDone2)
		}
		sharedImg.finish(nil)

		// 8. Replacing an active picker inside shutdownHook under the same outer
		// withPool boundary Run() uses releases all objects cleanly with zero leaks.
		testShareCloseCalls = 0
		testShareDeallocs = nil
		aHook := &app{running: false, share: shareState{sessions: map[objc.ID]*shareSession{}}}
		pHook := send(send(objc.ID(pickerCls), "alloc"), "init")
		dHook := send(send(objc.ID(delCls), "alloc"), "init")
		aHook.share.sessions[dHook] = &shareSession{picker: pHook, delegate: dHook}
		withPool(func() {
			aHook.finishShareForDelegate(dHook, nil)
			aHook.shutdown()
		})
		if len(testShareDeallocs) != 2 || len(aHook.pendingReleases) != 0 {
			t.Errorf("shutdownHook pool did not release picker/delegate: deallocs=%v pending=%v", testShareDeallocs, aHook.pendingReleases)
		}
	})
}

var testShareCloseHook func()

func TestDarwinShareEdgeContracts(t *testing.T) {
	pickerCls, delCls := registerTestShareSpies()
	_ = pickerCls
	var closeHookClass objc.Class
	var err error
	closeHookClass = objc.GetClass("AmbiTestShareCloseHookPicker")
	if closeHookClass == 0 {
		closeHookClass, err = objc.RegisterClass("AmbiTestShareCloseHookPicker", objc.GetClass("NSObject"), nil, nil, []objc.MethodDef{
			{Cmd: sel("setDelegate:"), Fn: func(objc.ID, objc.SEL, objc.ID) {}},
			{Cmd: sel("close"), Fn: func(objc.ID, objc.SEL) {
				if testShareCloseHook != nil {
					testShareCloseHook()
				}
			}},
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	onAnyMain(t, func() {
		// 1. Single-batch drain prevents run-loop starvation, and panic preserves
		// remaining queued completions and re-schedules draining.
		aBatch := &app{running: true}
		winB := &window{app: aBatch, ready: true, view: 1, nsWindow: 1}
		var order []string
		aBatch.enqueueShareCompletion(func(error) {
			order = append(order, "first")
			aBatch.Share(context.Background(), winB, platform.ShareData{StreamFiles: []platform.ShareStreamFile{{Name: "v"}}}, platform.Rect{}, func(error) {
				order = append(order, "third")
			})
		}, nil)
		aBatch.enqueueShareCompletion(func(error) {
			order = append(order, "second")
		}, nil)
		aBatch.drainShareCompletions()
		if !slices.Equal(order, []string{"first", "second"}) || len(aBatch.share.completions) != 1 {
			t.Errorf("single-batch drain = (%v, rem=%d), want ([first second], 1)", order, len(aBatch.share.completions))
		}
		aBatch.drainPostedBatch(func() {})
		if !slices.Equal(order, []string{"first", "second", "third"}) || len(aBatch.share.completions) != 0 {
			t.Errorf("follow-up drain = (%v, rem=%d), want ([first second third], 0)", order, len(aBatch.share.completions))
		}

		aPanic := &app{running: true}
		var afterPanic int
		aPanic.enqueueShareCompletion(func(error) { panic("boom") }, nil)
		aPanic.enqueueShareCompletion(func(error) { afterPanic++ }, nil)
		func() {
			defer func() { _ = recover() }()
			aPanic.drainShareCompletions()
		}()
		if aPanic.share.draining || aPanic.callbackDepth != 0 || afterPanic != 0 || len(aPanic.share.completions) != 1 {
			t.Errorf("post-panic drain state: draining=%v depth=%d after=%d rem=%d",
				aPanic.share.draining, aPanic.callbackDepth, afterPanic, len(aPanic.share.completions))
		}
		aPanic.drainPostedBatch(func() {})
		if afterPanic != 1 || len(aPanic.share.completions) != 0 {
			t.Errorf("remaining completion after panic not drained: after=%d rem=%d", afterPanic, len(aPanic.share.completions))
		}

		// 2. img.Cancel() reentrantly starting a new Share on the same window
		// (including reusing the same PendingImage) must keep the new Share live
		// and preserve FIFO completion order.
		aSame := &app{running: true}
		winS := &window{app: aSame, ready: true, view: 1, nsWindow: 1}
		var sameOrder []string
		var imgSame *reentrantCancelImage
		imgSame = &reentrantCancelImage{
			fakeImage: newFakeImage(),
			onCancel: func() {
				aSame.Share(context.Background(), winS, platform.ShareData{Clipboard: platform.ClipboardData{Image: imgSame}}, platform.Rect{}, func(error) {
					sameOrder = append(sameOrder, "new-same-img")
				})
			},
		}
		aSame.Share(context.Background(), winS, platform.ShareData{Clipboard: platform.ClipboardData{Image: imgSame}}, platform.Rect{}, func(error) {
			sameOrder = append(sameOrder, "old")
		})
		aSame.Share(context.Background(), winS, platform.ShareData{Clipboard: platform.ClipboardData{Text: "mid"}}, platform.Rect{}, func(error) {
			sameOrder = append(sameOrder, "mid")
		})
		if len(aSame.share.pending) != 1 {
			t.Errorf("reentrant Share during Cancel did not remain registered: pending=%d", len(aSame.share.pending))
		}
		aSame.cancelShareSessionsForWindow(winS)
		aSame.drainPostedBatch(func() {})
		if !slices.Equal(sameOrder, []string{"old", "mid", "new-same-img"}) {
			t.Errorf("reentrant Cancel Share order = %v, want [old mid new-same-img]", sameOrder)
		}

		// 3. Reentrant endShare inside picker.close preserves FIFO completion order.
		aClose := &app{running: true, share: shareState{sessions: map[objc.ID]*shareSession{}}}
		var closeOrder []string
		p1 := send(send(objc.ID(closeHookClass), "alloc"), "init")
		d1 := send(send(objc.ID(delCls), "alloc"), "init")
		p2 := send(send(objc.ID(pickerCls), "alloc"), "init")
		d2 := send(send(objc.ID(delCls), "alloc"), "init")
		s1 := &shareSession{picker: p1, delegate: d1, done: func(error) { closeOrder = append(closeOrder, "s1") }}
		s2 := &shareSession{picker: p2, delegate: d2, done: func(error) { closeOrder = append(closeOrder, "s2") }}
		aClose.share.sessions[d1] = s1
		aClose.share.sessions[d2] = s2
		testShareCloseHook = func() { aClose.endShare(s2, platform.ErrCanceled) }
		aClose.endShare(s1, platform.ErrCanceled)
		testShareCloseHook = nil
		aClose.drainPostedBatch(func() {})
		aClose.drainReclaimSafepoint()
		if !slices.Equal(closeOrder, []string{"s1", "s2"}) {
			t.Errorf("picker.close reentrant endShare order = %v, want [s1 s2]", closeOrder)
		}

		// 4. Early validation error before Run() delivers once posted queue drains.
		aPreRun := &app{}
		var preRunErr error
		aPreRun.Share(context.Background(), nil, platform.ShareData{}, platform.Rect{}, func(err error) {
			preRunErr = err
		})
		aPreRun.drainPostedBatch(func() {})
		if preRunErr == nil {
			t.Error("pre-Run Share error callback did not drain")
		}

		// 5. gen stays strictly monotonic across two consecutive Run cycles and
		// the second Run drains completions cleanly.
		aReuse := &app{running: true}
		winReuse := &window{app: aReuse, ready: true, view: 1, nsWindow: 1}
		aReuse.Share(context.Background(), winReuse, platform.ShareData{Clipboard: platform.ClipboardData{Text: "r1"}}, platform.Rect{}, nil)
		genRun1 := aReuse.share.gen
		aReuse.running = false
		aReuse.shutdown()

		aReuse.shuttingDown = false
		aReuse.dead.Store(false)
		aReuse.running = true
		var run2Done error
		aReuse.Share(context.Background(), winReuse, platform.ShareData{Clipboard: platform.ClipboardData{Text: "r2"}}, platform.Rect{}, func(err error) {
			run2Done = err
		})
		if aReuse.share.gen <= genRun1 {
			t.Errorf("share.gen did not stay monotonic across Run cycles: run1=%d run2=%d", genRun1, aReuse.share.gen)
		}
		aReuse.cancelShareSessionsForWindow(winReuse)
		aReuse.drainPostedBatch(func() {})
		if !errors.Is(run2Done, platform.ErrCanceled) {
			t.Errorf("second Run completion = %v, want ErrCanceled", run2Done)
		}
	})
}

func TestDarwinOutboundBarrierQuitShutdownAndReset(t *testing.T) {
	if err := loadRuntime(); err != nil {
		t.Fatalf("loadRuntime: %v", err)
	}
	drainApp := func(a *app) {
		a.drainPostedBatch(func() {})
	}

	t.Run("pre-Run-preserved-and-validation-settles-once", func(t *testing.T) {
		onAnyMain(t, func() {
			a := &app{}
			var preErr, badURLErr, badFileErr, badRevealErr, badTrashErr error
			var preCalls, badURLCalls, badFileCalls, badRevealCalls, badTrashCalls int
			a.openWorkspace = func(_ objc.ID, report func(error)) {
				report(nil)
				// Duplicate completion from NSWorkspace must not deliver twice.
				report(errors.New("duplicate"))
			}
			a.OpenURL(context.Background(), "https://example.com/pre", nil, func(err error) {
				preCalls++
				preErr = err
			})
			a.OpenURL(context.Background(), "   ", nil, func(err error) {
				badURLCalls++
				badURLErr = err
			})
			a.OpenFile(context.Background(), "", nil, func(err error) {
				badFileCalls++
				badFileErr = err
			})
			a.RevealFile(context.Background(), "", nil, func(err error) {
				badRevealCalls++
				badRevealErr = err
			})
			a.TrashFile(context.Background(), "", nil, func(err error) {
				badTrashCalls++
				badTrashErr = err
			})
			// First Run sees dead == false and must NOT reset pending pre-Run work.
			a.prepareOutboundForRun()
			if a.outbound.PendingCount() != 5 {
				t.Errorf("first prepareOutboundForRun dropped pre-Run pending: got %d, want 5", a.outbound.PendingCount())
			}
			drainApp(a)
			if preCalls != 1 || preErr != nil {
				t.Errorf("pre-Run OpenURL = (calls=%d err=%v), want (1, nil)", preCalls, preErr)
			}
			for name, got := range map[string]struct {
				calls int
				err   error
			}{
				"badURL":    {badURLCalls, badURLErr},
				"badFile":   {badFileCalls, badFileErr},
				"badReveal": {badRevealCalls, badRevealErr},
				"badTrash":  {badTrashCalls, badTrashErr},
			} {
				if got.calls != 1 || got.err == nil {
					t.Errorf("%s = (calls=%d err=%v), want (1, non-nil)", name, got.calls, got.err)
				}
			}

			// Pre-Run Quit must also survive the first prepareOutboundForRun.
			aPreQuit := &app{}
			var openCalled bool
			aPreQuit.openWorkspace = func(objc.ID, func(error)) { openCalled = true }
			aPreQuit.Quit()
			aPreQuit.prepareOutboundForRun()
			if !aPreQuit.outbound.IsQuitting() {
				t.Error("first prepareOutboundForRun cleared pre-Run Quit state")
			}
			var canceledErr error
			aPreQuit.OpenURL(context.Background(), "https://example.com/after-pre-quit", nil, func(err error) {
				canceledErr = err
			})
			// Fire-and-forget while Quitting performs zero side effects.
			aPreQuit.OpenURL(context.Background(), "https://example.com/ff-quit", nil, nil)
			drainApp(aPreQuit)
			if openCalled || !errors.Is(canceledErr, platform.ErrCanceled) {
				t.Errorf("pre-Run Quit failed: openCalled=%v err=%v", openCalled, canceledErr)
			}
		})
	})

	t.Run("shutdown-drain-ffi-abort-and-second-run-reset", func(t *testing.T) {
		onAnyMain(t, func() {
			a := &app{}
			var reports []func(error)
			a.openWorkspace = func(_ objc.ID, report func(error)) { reports = append(reports, report) }
			var got1, got2 error
			var calls1, calls2 int
			a.OpenURL(context.Background(), "https://example.com/1", nil, func(err error) {
				calls1++
				got1 = err
			})
			a.OpenURL(context.Background(), "https://example.com/2", nil, func(err error) {
				calls2++
				got2 = err
			})
			// Settle #1 before shutdown; leave #2 pending until DrainOnShutdown.
			reports[0](nil)
			a.shutdown()
			if calls1 != 1 || got1 != nil || calls2 != 1 || !errors.Is(got2, platform.ErrCanceled) {
				t.Errorf("shutdown drain = (1:%d/%v, 2:%d/%v)", calls1, got1, calls2, got2)
			}
			if !a.dead.Load() || !a.outbound.IsShuttingDown() || a.outbound.PendingCount() != 0 {
				t.Errorf("post-shutdown state unexpected: dead=%v shutting=%v pending=%d",
					a.dead.Load(), a.outbound.IsShuttingDown(), a.outbound.PendingCount())
			}

			// Quit while dead is an atomic no-op (no queue insertion, no phase regression).
			a.Quit()
			if len(a.queue) != 0 {
				t.Errorf("Quit while dead enqueued %d callback(s)", len(a.queue))
			}

			// Second Run sees wasDead == true and resets outbound to Open.
			a.shuttingDown = false
			a.prepareOutboundForRun()
			if a.outbound.IsQuitting() || a.outbound.IsShuttingDown() {
				t.Error("second prepareOutboundForRun did not reset outbound barrier")
			}
			// Stale Run-1 completion arriving after Reset must neither re-invoke Run-1 nor pollute Run-2.
			reports[1](nil)
			if calls2 != 1 || !errors.Is(got2, platform.ErrCanceled) || a.outbound.PendingCount() != 0 {
				t.Errorf("stale Run-1 completion leaked into Run-2: calls2=%d err2=%v pending=%d",
					calls2, got2, a.outbound.PendingCount())
			}
			var run2Err error
			var run2Calls int
			a.OpenURL(context.Background(), "https://example.com/r2", nil, func(err error) {
				run2Calls++
				run2Err = err
			})
			// Fire-and-forget in Open executes side effect.
			var ffRan bool
			a.openWorkspace = func(_ objc.ID, report func(error)) {
				ffRan = true
				report(nil)
			}
			a.OpenURL(context.Background(), "https://example.com/r2-ff", nil, nil)
			if !ffRan {
				t.Error("fire-and-forget OpenURL did not execute in Open phase")
			}
			a.shutdown()
			if run2Calls != 1 || !errors.Is(run2Err, platform.ErrCanceled) {
				t.Errorf("run2 shutdown = (calls=%d err=%v), want (1, ErrCanceled)", run2Calls, run2Err)
			}

			// drainOutboundOnShutdown stops before invoking subsequent callbacks when ffiTripped() turns true.
			aFFI := &app{}
			defer platform.ResetProcessFFIFatalForTest()
			g := platform.NewFFIGuard(nil)
			defer g.DisarmWatchdog()
			aFFI.ffi = g
			var ffiOrder []int
			aFFI.openWorkspace = func(objc.ID, func(error)) {}
			aFFI.OpenURL(context.Background(), "https://example.com/f1", nil, func(error) {
				ffiOrder = append(ffiOrder, 1)
				g.Catch("darwin-drain-boom")
			})
			aFFI.OpenURL(context.Background(), "https://example.com/f2", nil, func(error) {
				ffiOrder = append(ffiOrder, 2)
			})
			aFFI.drainOutboundOnShutdown()
			platform.ResetProcessFFIFatalForTest()
			if !slices.Equal(ffiOrder, []int{1}) {
				t.Errorf("drainOutboundOnShutdown ignored ffiTripped: order=%v", ffiOrder)
			}

			// abortFromFFI and minimalTeardownOnFatal discard pending handles with zero callbacks.
			aAbort := &app{}
			var abortRan bool
			aAbort.openWorkspace = func(objc.ID, func(error)) {}
			aAbort.OpenURL(context.Background(), "https://example.com/abort", nil, func(error) { abortRan = true })
			aAbort.abortFromFFI()
			aAbort.minimalTeardownOnFatal()
			if abortRan || aAbort.outbound.PendingCount() != 0 || !aAbort.outbound.IsShuttingDown() {
				t.Errorf("abortFromFFI/minimalTeardownOnFatal leaked callback or pending: ran=%v pending=%d",
					abortRan, aAbort.outbound.PendingCount())
			}

			// Quit() after BeginShutdown() (including inside drainOutboundOnShutdown) or abortFromFFI() never enqueues.
			aPostShutdown := &app{}
			aPostShutdown.openWorkspace = func(objc.ID, func(error)) {}
			aPostShutdown.OpenURL(context.Background(), "https://example.com/ps", nil, func(error) {
				aPostShutdown.Quit()
			})
			aPostShutdown.outbound.BeginShutdown()
			aPostShutdown.Quit()
			if len(aPostShutdown.queue) != 0 {
				t.Errorf("Quit after BeginShutdown enqueued %d callback(s)", len(aPostShutdown.queue))
			}
			aPostShutdown.drainOutboundOnShutdown()
			if len(aPostShutdown.queue) != 0 {
				t.Errorf("Quit inside drainOutboundOnShutdown enqueued %d callback(s)", len(aPostShutdown.queue))
			}
			aAbort.Quit()
			if len(aAbort.queue) != 0 {
				t.Errorf("Quit after abortFromFFI enqueued %d callback(s)", len(aAbort.queue))
			}
		})
	})

	t.Run("concurrent-quit-between-begin-and-nsworkspace", func(t *testing.T) {
		tmpFile := filepath.Join(t.TempDir(), "shell-target.txt")
		if err := os.WriteFile(tmpFile, []byte("ok"), 0o600); err != nil {
			t.Fatal(err)
		}
		onAnyMain(t, func() {
			for _, tc := range []struct {
				name      string
				triggerAt int32
				invoke    func(a *app, ctx context.Context, done func(error))
			}{
				{
					name:      "OpenURL",
					triggerAt: 3,
					invoke: func(a *app, ctx context.Context, done func(error)) {
						a.OpenURL(ctx, "https://example.com/q", nil, done)
					},
				},
				{
					name:      "OpenFile",
					triggerAt: 3,
					invoke:    func(a *app, ctx context.Context, done func(error)) { a.OpenFile(ctx, tmpFile, nil, done) },
				},
				{
					name:      "RevealFile-after-lstat",
					triggerAt: 3,
					invoke:    func(a *app, ctx context.Context, done func(error)) { a.RevealFile(ctx, tmpFile, nil, done) },
				},
				{
					name:      "RevealFile-before-nsworkspace",
					triggerAt: 4,
					invoke:    func(a *app, ctx context.Context, done func(error)) { a.RevealFile(ctx, tmpFile, nil, done) },
				},
				{
					name:      "TrashFile-after-lstat",
					triggerAt: 3,
					invoke:    func(a *app, ctx context.Context, done func(error)) { a.TrashFile(ctx, tmpFile, nil, done) },
				},
				{
					name:      "TrashFile-before-nsworkspace",
					triggerAt: 4,
					invoke:    func(a *app, ctx context.Context, done func(error)) { a.TrashFile(ctx, tmpFile, nil, done) },
				},
			} {
				for _, withDone := range []bool{true, false} {
					a := &app{}
					var wsCalled bool
					a.openWorkspace = func(objc.ID, func(error)) { wsCalled = true }
					a.revealWorkspace = func(objc.ID) { wsCalled = true }
					a.trashWorkspace = func(objc.ID, func(error)) { wsCalled = true }

					baseCtx, cancel := context.WithCancel(context.Background())
					gc := &darwinQuitGateCtx{
						Context:   baseCtx,
						triggerAt: tc.triggerAt,
						onTrigger: a.Quit,
					}
					var gotErr error
					var calls int
					var done func(error)
					if withDone {
						done = func(err error) {
							calls++
							gotErr = err
						}
					}
					tc.invoke(a, gc, done)
					cancel()
					drainApp(a)
					if got := gc.checks.Load(); got != tc.triggerAt {
						t.Errorf("%s (withDone=%v): ctx.Err() checks = %d, want %d", tc.name, withDone, got, tc.triggerAt)
					}
					if wsCalled {
						t.Errorf("%s (withDone=%v): NSWorkspace called despite concurrent Quit before dispatch", tc.name, withDone)
					}
					if withDone && (calls != 1 || !errors.Is(gotErr, platform.ErrCanceled)) {
						t.Errorf("%s: done = (calls=%d err=%v), want (1, ErrCanceled)", tc.name, calls, gotErr)
					}
				}
			}
		})
	})
}

type darwinQuitGateCtx struct {
	context.Context
	checks    atomic.Int32
	triggerAt int32
	once      sync.Once
	onTrigger func()
}

func (c *darwinQuitGateCtx) Err() error {
	if c.checks.Add(1) == c.triggerAt {
		c.once.Do(c.onTrigger)
	}
	return c.Context.Err()
}
