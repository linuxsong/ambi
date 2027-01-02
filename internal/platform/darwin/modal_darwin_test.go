//go:build darwin && !ios && arm64

package darwin

import (
	"context"
	"errors"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unsafe"

	"github.com/ebitengine/purego/objc"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestValidateWindowCreationOptions(t *testing.T) {
	a := &app{}
	otherApp := &app{}
	validParent := &window{app: a, nsWindow: 1}

	if parent, err := validateWindowCreationOptions(a, platform.WindowOptions{}); err != nil || parent != nil {
		t.Fatalf("default regular options = (%v, %v), want (nil, nil)", parent, err)
	}
	if _, err := validateWindowCreationOptions(a, platform.WindowOptions{Kind: platform.WindowKind(99)}); err == nil {
		t.Fatal("expected error for invalid WindowKind")
	}
	if _, err := validateWindowCreationOptions(a, platform.WindowOptions{Modal: platform.WindowModality(99)}); err == nil {
		t.Fatal("expected error for invalid WindowModality")
	}
	if _, err := validateWindowCreationOptions(a, platform.WindowOptions{Modal: platform.WindowModalityWindow}); err == nil {
		t.Fatal("expected error for WindowModalityWindow without Parent")
	}
	if _, err := validateWindowCreationOptions(a, platform.WindowOptions{Parent: &window{app: otherApp, nsWindow: 1}}); err == nil {
		t.Fatal("expected error for foreign-app parent")
	}
	if _, err := validateWindowCreationOptions(a, platform.WindowOptions{Parent: &window{app: a, nsWindow: 1, closed: true}}); err == nil {
		t.Fatal("expected error for closed parent")
	}
	if _, err := validateWindowCreationOptions(a, platform.WindowOptions{Parent: &window{app: a, nsWindow: 1, panel: &trayPanel{}}}); err == nil {
		t.Fatal("expected error for tray panel parent")
	}
	if parent, err := validateWindowCreationOptions(a, platform.WindowOptions{
		Parent: validParent,
		Kind:   platform.WindowKindUtility,
		Modal:  platform.WindowModalityWindow,
	}); err != nil || parent != validParent {
		t.Fatalf("valid parent+utility+window modal = (%v, %v), want (%v, nil)", parent, err, validParent)
	}
}

func TestWindowUsesNativeSheetAndUtilityHelpers(t *testing.T) {
	a := &app{}
	parent := &window{app: a, nsWindow: 1}

	sheetDialog := &window{parent: parent, kind: platform.WindowKindDialog, modality: platform.WindowModalityWindow, nativeSheet: isNativeSheetOptions(parent, platform.WindowKindDialog, platform.WindowModalityWindow)}
	if !sheetDialog.usesNativeSheet() {
		t.Fatal("Dialog with parent and WindowModalityWindow should use native sheet")
	}
	sheetDialog.parent = nil
	if sheetDialog.usesNativeSheet() {
		t.Fatal("detached sheet with nil parent must stop reporting usesNativeSheet")
	}
	sheetDialog.attach = attachSheetEnding
	if !sheetDialog.isNativeSheetClosingOrHeld() {
		t.Fatal("detached sheet still ending must remain protected by isNativeSheetClosingOrHeld")
	}
	sheetRegular := &window{parent: parent, kind: platform.WindowKindRegular, modality: platform.WindowModalityWindow, nativeSheet: isNativeSheetOptions(parent, platform.WindowKindRegular, platform.WindowModalityWindow)}
	if !sheetRegular.usesNativeSheet() {
		t.Fatal("Regular window with parent and WindowModalityWindow should use native sheet")
	}
	utilityChild := &window{parent: parent, kind: platform.WindowKindUtility, modality: platform.WindowModalityWindow, nativeSheet: isNativeSheetOptions(parent, platform.WindowKindUtility, platform.WindowModalityWindow)}
	if utilityChild.usesNativeSheet() {
		t.Fatal("Utility window must not use native sheet")
	}
	modelessChild := &window{parent: parent, kind: platform.WindowKindDialog, modality: platform.WindowModalityNone, nativeSheet: isNativeSheetOptions(parent, platform.WindowKindDialog, platform.WindowModalityNone)}
	if modelessChild.usesNativeSheet() {
		t.Fatal("WindowModalityNone must not use native sheet")
	}
	appModalDialog := &window{parent: parent, kind: platform.WindowKindDialog, modality: platform.WindowModalityApplication, nativeSheet: isNativeSheetOptions(parent, platform.WindowKindDialog, platform.WindowModalityApplication)}
	if appModalDialog.usesNativeSheet() {
		t.Fatal("WindowModalityApplication must not use native sheet")
	}

	if got := macNormalizeInitialState(platform.WindowOptions{
		Kind:      platform.WindowKindUtility,
		Resizable: true,
		State:     platform.WindowStateMaximized,
	}); got != platform.WindowStateNormal {
		t.Fatalf("utility initial state = %v, want Normal", got)
	}
}

func TestSheetQueueingAndHiddenAncestorGuards(t *testing.T) {
	a := &app{}
	grand := &window{app: a, hidden: true}
	midModal := &window{app: a, parent: grand, hidden: false, kind: platform.WindowKindDialog, modality: platform.WindowModalityWindow, nativeSheet: true, attach: attachSheetActive}
	grand.children = []*window{midModal}
	leaf := &window{app: a, parent: midModal, kind: platform.WindowKindDialog, modality: platform.WindowModalityWindow, nativeSheet: true}
	midModal.children = []*window{leaf}

	if !leaf.hasHiddenModalAncestor() || leaf.canAttachSheetState(false, false, false) {
		t.Fatal("leaf under visible sheet on hidden grandparent must detect hidden modal ancestor and refuse attachment")
	}

	// Positive contrast: clearing grand.hidden makes leaf eligible to attach cleanly.
	grand.hidden = false
	if leaf.hasHiddenModalAncestor() || !leaf.canAttachSheetState(false, false, false) {
		t.Fatalf("positive contrast failed after grand unhid: hasHidden=%v canAttach=%v",
			leaf.hasHiddenModalAncestor(), leaf.canAttachSheetState(false, false, false))
	}

	// Non-modal visible anchor stops the upward hidden walk even when root is hidden.
	grand.hidden = true
	midNonModal := &window{app: a, parent: grand, hidden: false}
	grand.children = append(grand.children, midNonModal)
	leafUnderNonModal := &window{app: a, parent: midNonModal, kind: platform.WindowKindDialog, modality: platform.WindowModalityWindow, nativeSheet: true}
	midNonModal.children = []*window{leafUnderNonModal}
	if leafUnderNonModal.hasHiddenModalAncestor() || !leafUnderNonModal.canAttachSheetState(false, false, false) {
		t.Fatalf("visible non-modal parent should anchor child sheet despite hidden root: hasHidden=%v canAttach=%v",
			leafUnderNonModal.hasHiddenModalAncestor(), leafUnderNonModal.canAttachSheetState(false, false, false))
	}

	// Mixed modality: visible WindowModalityApplication parent also anchors child sheet despite hidden root.
	midAppModal := &window{app: a, parent: grand, hidden: false, kind: platform.WindowKindDialog, modality: platform.WindowModalityApplication}
	leafUnderAppModal := &window{app: a, parent: midAppModal, kind: platform.WindowKindDialog, modality: platform.WindowModalityWindow, nativeSheet: true}
	if leafUnderAppModal.hasHiddenModalAncestor() || !leafUnderAppModal.canAttachSheetState(false, false, false) {
		t.Fatalf("visible app-modal parent should anchor child sheet despite hidden root: hasHidden=%v canAttach=%v",
			leafUnderAppModal.hasHiddenModalAncestor(), leafUnderAppModal.canAttachSheetState(false, false, false))
	}

	// Sibling sheet and AppKit attachedSheet guards with positive/negative contrasts.
	sibling := &window{
		app: a, parent: midNonModal,
		kind: platform.WindowKindDialog, modality: platform.WindowModalityWindow, nativeSheet: true,
		attach: attachSheetActive,
	}
	midNonModal.children = append(midNonModal.children, sibling)
	if !midNonModal.hasBusyChildSheet(leafUnderNonModal) || leafUnderNonModal.canAttachSheetState(false, false, false) {
		t.Fatal("parent with active sibling sheet must refuse concurrent attachment")
	}
	sibling.attach = attachSheetEnding
	if !midNonModal.hasBusyChildSheet(leafUnderNonModal) || leafUnderNonModal.canAttachSheetState(false, false, false) {
		t.Fatal("parent with ending sibling sheet must keep second sheet queued")
	}
	sibling.attach = attachNone
	if leafUnderNonModal.canAttachSheetState(false, true, false) {
		t.Fatal("parent with native attachedSheet must block concurrent sheet attachment")
	}
	if leafUnderNonModal.canAttachSheetState(true, false, false) {
		t.Fatal("miniaturized parent must block sheet attachment")
	}
	if leafUnderNonModal.canAttachSheetState(false, false, true) {
		t.Fatal("external app-modal block must block sheet attachment")
	}
	if !leafUnderNonModal.canAttachSheetState(false, false, false) {
		t.Fatal("sheet should be eligible once sibling, native sheet, miniaturized, and external flags clear")
	}

	// Queued sheet with orthogonal pendingReveal preserves eligibility and clears cleanly on detachTreeOnClose.
	queued := &window{
		app: a, parent: midNonModal,
		kind: platform.WindowKindDialog, modality: platform.WindowModalityWindow, nativeSheet: true,
		attach: attachSheetQueued, pendingReveal: true,
	}
	midNonModal.children = append(midNonModal.children, queued)
	if !queued.canAttachSheetState(false, false, false) {
		t.Fatal("queued sheet should be eligible to attach once sibling clears")
	}
	queued.detachTreeOnClose()
	if queued.pendingReveal || queued.attach != attachNone || queued.parent != nil {
		t.Fatalf("detachTreeOnClose left queued/pendingReveal state: reveal=%v attach=%v parent=%v",
			queued.pendingReveal, queued.attach, queued.parent)
	}
}

func TestFindModalChainAncestorBoundaries(t *testing.T) {
	a := &app{}
	grandOuter := &window{app: a, nsWindow: 101}
	host := &window{app: a, parent: grandOuter, nsWindow: 102, kind: platform.WindowKindRegular}
	midClosedSheet := &window{app: a, parent: host, nsWindow: 103, kind: platform.WindowKindDialog, modality: platform.WindowModalityWindow, nativeSheet: true, closed: true}
	midHandlelessSheet := &window{app: a, parent: midClosedSheet, nsWindow: 0, kind: platform.WindowKindDialog, modality: platform.WindowModalityWindow, nativeSheet: true}
	leafSheet := &window{app: a, parent: midHandlelessSheet, nsWindow: 105, kind: platform.WindowKindDialog, modality: platform.WindowModalityWindow, nativeSheet: true}

	// Skips closed and handleless intermediate sheets along the modal chain to locate host.
	got := leafSheet.findModalChainAncestor(func(p *window) bool {
		return p == host || p == grandOuter || p == midClosedSheet || p == midHandlelessSheet
	})
	if got != host {
		t.Fatalf("findModalChainAncestor with closed/handleless sheets = %v, want host", got)
	}

	// Stops right after inspecting the first non-sheet host anchor even when an outer ancestor matches.
	got = leafSheet.findModalChainAncestor(func(p *window) bool {
		return p == grandOuter
	})
	if got != nil {
		t.Fatalf("findModalChainAncestor crossed non-sheet host anchor into %v, want nil", got)
	}

	// Stops cleanly without invoking match on a closed non-sheet host anchor instead of crossing outside.
	host.closed = true
	got = leafSheet.findModalChainAncestor(func(p *window) bool {
		return true
	})
	if got != nil {
		t.Fatalf("findModalChainAncestor crossed closed non-sheet host anchor into %v, want nil", got)
	}

	// Guard against malformed parent cycles within the step cap.
	cyclicA := &window{app: a, nsWindow: 201, kind: platform.WindowKindDialog, modality: platform.WindowModalityWindow, nativeSheet: true}
	cyclicB := &window{app: a, parent: cyclicA, nsWindow: 202, kind: platform.WindowKindDialog, modality: platform.WindowModalityWindow, nativeSheet: true}
	cyclicA.parent = cyclicB
	if got := cyclicB.findModalChainAncestor(func(*window) bool { return false }); got != nil {
		t.Fatalf("cyclic sheet walk returned %v, want nil", got)
	}
}

func TestBeginNativeFilePanelShuttingDownSyncCancel(t *testing.T) {
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()

	// Normal running loop: canceled ctx defers callback asynchronously via App.Post.
	runningApp := &app{running: true}
	var runningCalls int
	runningApp.beginNativeFilePanel(canceledCtx, nil, 0, func() objc.ID { return 0 }, nil, nil, func() {
		runningCalls++
	}, nil)
	if runningCalls != 0 {
		t.Fatalf("running app ran canceled file panel callback synchronously (%d times), want deferred Post", runningCalls)
	}
	runningApp.drainPostedBatch(func() {})
	if runningCalls != 1 {
		t.Fatalf("draining Post queue delivered %d callbacks, want 1", runningCalls)
	}

	// During shutdown (shuttingDown or !running), both active and already-canceled contexts
	// must deliver cancel synchronously once without relying on Post queue draining.
	for _, tc := range []struct {
		name   string
		newApp func() *app
		ctx    context.Context
	}{
		{name: "shuttingDown/background", newApp: func() *app { return &app{running: false, shuttingDown: true} }, ctx: context.Background()},
		{name: "shuttingDown/canceled", newApp: func() *app { return &app{running: false, shuttingDown: true} }, ctx: canceledCtx},
		{name: "stopped/background", newApp: func() *app { return &app{running: false, shuttingDown: false} }, ctx: context.Background()},
		{name: "stopped/canceled", newApp: func() *app { return &app{running: false, shuttingDown: false} }, ctx: canceledCtx},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := tc.newApp()
			var calls int
			a.beginNativeFilePanel(tc.ctx, nil, 0, func() objc.ID { return 0 }, nil, nil, func() {
				calls++
			}, nil)
			if calls != 1 {
				t.Fatalf("%s delivered %d synchronous callbacks, want 1 without Post queue drain", tc.name, calls)
			}
			a.drainPostedBatch(func() {})
			if calls != 1 {
				t.Fatalf("%s scheduled duplicate queued callback (%d total after drain), want 1", tc.name, calls)
			}
		})
	}
}

func TestResolveFilePanelCompletionState(t *testing.T) {
	t.Run("normal completion", func(t *testing.T) {
		var st atomic.Int32
		runCancel, runOK := resolveFilePanelCompletionState(context.Background(), &st)
		if runCancel || !runOK || st.Load() != panelStateDone {
			t.Fatalf("got (%v, %v, state=%d), want (false, true, %d)", runCancel, runOK, st.Load(), panelStateDone)
		}
	})

	t.Run("canceled context before posted cancelNow forces ErrCanceled on OK", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		var st atomic.Int32
		runCancel, runOK := resolveFilePanelCompletionState(ctx, &st)
		if !runCancel || runOK || st.Load() != panelStateDone {
			t.Fatalf("got (%v, %v, state=%d), want (true, false, %d)", runCancel, runOK, st.Load(), panelStateDone)
		}
		if st.CompareAndSwap(panelStateOpen, panelStateCanceling) {
			t.Fatal("expected subsequent CAS to see done state")
		}
	})

	t.Run("canceling state transitions to done and requests cancel delivery", func(t *testing.T) {
		var st atomic.Int32
		st.Store(panelStateCanceling)
		runCancel, runOK := resolveFilePanelCompletionState(context.Background(), &st)
		if !runCancel || runOK || st.Load() != panelStateDone {
			t.Fatalf("got (%v, %v, state=%d), want (true, false, %d)", runCancel, runOK, st.Load(), panelStateDone)
		}
	})

	t.Run("already done state avoids duplicate callback", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		var st atomic.Int32
		st.Store(panelStateDone)
		runCancel, runOK := resolveFilePanelCompletionState(ctx, &st)
		if runCancel || runOK || st.Load() != panelStateDone {
			t.Fatalf("got (%v, %v, state=%d), want (false, false, %d)", runCancel, runOK, st.Load(), panelStateDone)
		}
	})
}

var (
	testSheetHostOnce           sync.Once
	testSheetHostClass          objc.Class
	testMiniSheetHostOnce       sync.Once
	testMiniSheetHostClass      objc.Class
	testMiniaturizedQueryCalls  int
	testAttachedSheetQueryCalls int
	testEndSheetCalls           []objc.ID
	testSheetEvents             []string
	testRemoveChildCalls        []objc.ID
	testOrderOutCalls           []objc.ID
	testCloseHostCalls          []objc.ID
	testEndSheetHook            func(parent, sheet objc.ID)
	testCloseHostHook           func(host objc.ID)
	testFilePanelOnce           sync.Once
	testFilePanelClass          objc.Class
	testPanelBeginSheet         int
	testPanelBeginWindow        int
	testPanelCancelCalls        int
	testPanelBlocks             = map[objc.ID]objc.ID{}
	testPanelSheetParents       = map[objc.ID]objc.ID{}
	testPanelOnCancel           func(panel objc.ID)
)

func registerTestSheetHostSpy() objc.Class {
	testSheetHostOnce.Do(func() {
		cls, err := objc.RegisterClass("AmbiTestSheetHostSpy", objc.GetClass("NSObject"), nil, nil, []objc.MethodDef{
			{Cmd: sel("endSheet:"), Fn: func(self objc.ID, _ objc.SEL, sheet objc.ID) {
				testEndSheetCalls = append(testEndSheetCalls, sheet)
				testSheetEvents = append(testSheetEvents, "endSheet")
				if testEndSheetHook != nil {
					testEndSheetHook(self, sheet)
				}
			}},
			{Cmd: sel("removeChildWindow:"), Fn: func(_ objc.ID, _ objc.SEL, child objc.ID) {
				testRemoveChildCalls = append(testRemoveChildCalls, child)
			}},
			{Cmd: sel("orderOut:"), Fn: func(self objc.ID, _ objc.SEL, _ objc.ID) {
				testOrderOutCalls = append(testOrderOutCalls, self)
			}},
			{Cmd: sel("frame"), Fn: func(objc.ID, objc.SEL) nsRect { return nsRect{} }},
			{Cmd: sel("frameRectForContentRect:"), Fn: func(_ objc.ID, _ objc.SEL, r nsRect) nsRect { return r }},
			{Cmd: sel("contentRectForFrameRect:"), Fn: func(_ objc.ID, _ objc.SEL, r nsRect) nsRect { return r }},
			{Cmd: sel("setFrame:display:"), Fn: func(objc.ID, objc.SEL, nsRect, bool) {}},
			{Cmd: sel("center"), Fn: func(objc.ID, objc.SEL) {}},
			{Cmd: sel("setContentMinSize:"), Fn: func(objc.ID, objc.SEL, nsSize) {}},
			{Cmd: sel("setContentMaxSize:"), Fn: func(objc.ID, objc.SEL, nsSize) {}},
			{Cmd: sel("makeKeyAndOrderFront:"), Fn: func(objc.ID, objc.SEL, objc.ID) {}},
			{Cmd: sel("deminiaturize:"), Fn: func(objc.ID, objc.SEL, objc.ID) {}},
			{Cmd: sel("attachedSheet"), Fn: func(objc.ID, objc.SEL) objc.ID {
				testAttachedSheetQueryCalls++
				return 0
			}},
			{Cmd: sel("toggleFullScreen:"), Fn: func(objc.ID, objc.SEL, objc.ID) {}},
			{Cmd: sel("styleMask"), Fn: func(objc.ID, objc.SEL) uint64 { return 0 }},
			{Cmd: sel("screen"), Fn: func(objc.ID, objc.SEL) objc.ID { return 0 }},
			{Cmd: sel("isMiniaturized"), Fn: func(objc.ID, objc.SEL) bool {
				testMiniaturizedQueryCalls++
				return false
			}},
			{Cmd: sel("occlusionState"), Fn: func(objc.ID, objc.SEL) uint64 { return occlusionVisible }},
			{Cmd: sel("close"), Fn: func(self objc.ID, _ objc.SEL) {
				testCloseHostCalls = append(testCloseHostCalls, self)
				testSheetEvents = append(testSheetEvents, "close")
				if testCloseHostHook != nil {
					testCloseHostHook(self)
				}
			}},
		})
		if err != nil {
			panic(err)
		}
		testSheetHostClass = cls
	})
	return testSheetHostClass
}

func registerTestMiniaturizedSheetHostSpy() objc.Class {
	testMiniSheetHostOnce.Do(func() {
		base := registerTestSheetHostSpy()
		cls, err := objc.RegisterClass("AmbiTestMiniSheetHostSpy", base, nil, nil, []objc.MethodDef{
			{Cmd: sel("isMiniaturized"), Fn: func(objc.ID, objc.SEL) bool {
				testMiniaturizedQueryCalls++
				return true
			}},
		})
		if err != nil {
			panic(err)
		}
		testMiniSheetHostClass = cls
	})
	return testMiniSheetHostClass
}

type sheetVisRecorder struct {
	platform.Handler
	visEvents   []bool
	closedCount int
	focusCalls  int
	dragEvents  []platform.ExternalDragEvent
	eventOrder  []string
	onClosed    func()
	onDrag      func(platform.ExternalDragEvent)
}

func (r *sheetVisRecorder) VisibilityChanged(visible bool) {
	r.visEvents = append(r.visEvents, visible)
	if visible {
		r.eventOrder = append(r.eventOrder, "vis:true")
	} else {
		r.eventOrder = append(r.eventOrder, "vis:false")
	}
}

func (r *sheetVisRecorder) FocusChanged(bool) { r.focusCalls++ }
func (r *sheetVisRecorder) Closed() {
	r.closedCount++
	r.eventOrder = append(r.eventOrder, "closed")
	if r.onClosed != nil {
		r.onClosed()
	}
}
func (r *sheetVisRecorder) ExternalDrag(_ platform.Window, e platform.ExternalDragEvent) platform.DragOperation {
	r.dragEvents = append(r.dragEvents, e)
	if e.Kind == platform.ExternalDragLeave {
		r.eventOrder = append(r.eventOrder, "dragLeave")
	}
	if r.onDrag != nil {
		r.onDrag(e)
	}
	return platform.DragNone
}
func (r *sheetVisRecorder) Frame(platform.FrameInfo) {}

func registerTestFilePanelSpy() objc.Class {
	testFilePanelOnce.Do(func() {
		cls, err := objc.RegisterClass("AmbiTestFilePanelSpy", objc.GetClass("NSObject"), nil, nil, []objc.MethodDef{
			{Cmd: sel("setAppearance:"), Fn: func(objc.ID, objc.SEL, objc.ID) {}},
			{Cmd: sel("sheetParent"), Fn: func(self objc.ID, _ objc.SEL) objc.ID { return testPanelSheetParents[self] }},
			{Cmd: sel("cancel:"), Fn: func(self objc.ID, _ objc.SEL, _ objc.ID) {
				testPanelCancelCalls++
				if testPanelOnCancel != nil {
					testPanelOnCancel(self)
				}
			}},
			{Cmd: sel("beginWithCompletionHandler:"), Fn: func(self objc.ID, _ objc.SEL, block objc.Block) {
				testPanelBeginWindow++
				if block != 0 {
					testPanelBlocks[self] = send(objc.ID(block), "copy")
				}
			}},
			{Cmd: sel("beginSheetModalForWindow:completionHandler:"), Fn: func(self objc.ID, _ objc.SEL, parent objc.ID, block objc.Block) {
				testPanelBeginSheet++
				testPanelSheetParents[self] = parent
				if block != 0 {
					testPanelBlocks[self] = send(objc.ID(block), "copy")
				}
			}},
		})
		if err != nil {
			panic(err)
		}
		testFilePanelClass = cls
	})
	return testFilePanelClass
}

func resetTestFilePanelSpyState() {
	for id, blk := range testPanelBlocks {
		if blk != 0 {
			send(blk, "release")
		}
		delete(testPanelBlocks, id)
	}
	clear(testPanelSheetParents)
	testPanelBeginSheet = 0
	testPanelBeginWindow = 0
	testPanelCancelCalls = 0
	testPanelOnCancel = nil
}

func invokeTestFilePanelCompletion(panel objc.ID, response int64, releaseBlock bool) bool {
	blk := testPanelBlocks[panel]
	if blk == 0 {
		return false
	}
	var ok bool
	withPool(func() {
		ok = invokeForeignBlock(uintptr(blk), uintptr(response))
	})
	if releaseBlock {
		delete(testPanelBlocks, panel)
		send(blk, "release")
	}
	return ok
}

func TestNestedSheetParentCloseAndCycleGuard(t *testing.T) {
	if err := loadRuntime(); err != nil {
		t.Fatal(err)
	}
	hostCls := registerTestSheetHostSpy()
	onAnyMain(t, func() {
		var hosts []objc.ID
		makeHost := func() objc.ID {
			var id objc.ID
			withPool(func() { id = send(send(objc.ID(hostCls), "alloc"), "init") })
			hosts = append(hosts, id)
			return id
		}
		defer withPool(func() {
			for _, id := range hosts {
				send(id, "release")
			}
		})

		a := &app{running: true}
		newSheet := func(parent *window) *window {
			s := &window{
				app:         a,
				h:           &sheetVisRecorder{},
				nsWindow:    makeHost(),
				parent:      parent,
				kind:        platform.WindowKindDialog,
				modality:    platform.WindowModalityWindow,
				nativeSheet: true,
				attach:      attachSheetActive,
				sheetHeld:   true,
			}
			s.destroyHolds.Add(1)
			parent.children = append(parent.children, s)
			return s
		}
		testEndSheetCalls = nil
		testRemoveChildCalls = nil
		testCloseHostCalls = nil
		testSheetEvents = nil
		testEndSheetHook = nil
		testCloseHostHook = nil
		root := &window{app: a, h: &sheetVisRecorder{}, nsWindow: makeHost()}
		sheet1 := newSheet(root)
		sheet2 := newSheet(sheet1)
		sheet3 := newSheet(sheet2)

		// Closing root must emit endSheet: bottom-up (sheet3 -> sheet2 -> sheet1)
		// before clearing sheet1.parent, while preserving closing/held protection.
		root.detachTreeOnClose()
		wantOrder := []objc.ID{sheet3.nsWindow, sheet2.nsWindow, sheet1.nsWindow}
		if !slices.Equal(testEndSheetCalls, wantOrder) {
			t.Errorf("endSheet: order = %v, want %v", testEndSheetCalls, wantOrder)
			return
		}
		for name, s := range map[string]*window{"sheet1": sheet1, "sheet2": sheet2, "sheet3": sheet3} {
			if s.attach != attachSheetEnding || !s.isNativeSheetClosingOrHeld() {
				t.Errorf("%s state after root detach: attach=%v nativeSheet=%v held=%v",
					name, s.attach, s.nativeSheet, s.sheetHeld)
			}
		}
		if sheet1.usesNativeSheet() {
			t.Error("detached sheet1 must report usesNativeSheet()==false while keeping isNativeSheetClosingOrHeld()==true")
		}
		if sheet1.parent != nil || len(root.children) != 0 {
			t.Errorf("root detach did not clear direct edge: sheet1.parent=%v root.children=%d", sheet1.parent, len(root.children))
			return
		}

		// sheet1.Close while running must enter the guarded branch despite parent == nil,
		// deferring native close and keeping its destroy hold until onSheetEnded fires.
		sheet1.Close()
		sheet2.Close()
		sheet3.Close()
		for name, s := range map[string]*window{"sheet1": sheet1, "sheet2": sheet2, "sheet3": sheet3} {
			if !s.closed || !s.destroyPending || s.destroyHolds.Load() != 1 || !s.sheetHeld {
				t.Errorf("%s bypassed sheet close guard: closed=%v pending=%v holds=%d sheetHeld=%v",
					name, s.closed, s.destroyPending, s.destroyHolds.Load(), s.sheetHeld)
			}
		}
		sheet3.onSheetEnded(sheet2)
		sheet2.onSheetEnded(sheet1)
		sheet1.onSheetEnded(root)
		for name, s := range map[string]*window{"sheet1": sheet1, "sheet2": sheet2, "sheet3": sheet3} {
			if s.attach != attachNone || s.sheetHeld || s.destroyHolds.Load() != 0 {
				t.Errorf("%s did not release hold onSheetEnded: attach=%v sheetHeld=%v holds=%d",
					name, s.attach, s.sheetHeld, s.destroyHolds.Load())
			}
		}

		// Reentrancy during phase-2 endSheet(S1, S2): root.closed is already true,
		// validateWindowCreationOptions rejects root, endSheet runs [S2, S1] before
		// a single root.nsWindow close, and Closed fires once with zero FocusChanged.
		testEndSheetCalls = nil
		testCloseHostCalls = nil
		testSheetEvents = nil
		rootRec := &sheetVisRecorder{}
		rReent := &window{app: a, ready: true, h: rootRec, nsWindow: makeHost()}
		s1Reent := newSheet(rReent)
		s1Reent.ready = true
		s2Reent := newSheet(s1Reent)
		s2Reent.ready = true
		var reentParentErr error
		testEndSheetHook = func(parent, sheet objc.ID) {
			if parent == s1Reent.nsWindow && sheet == s2Reent.nsWindow {
				if !rReent.closed {
					t.Error("root.closed must be true before phase-2 endSheet outbound")
				}
				rReent.Close()
				rReent.Hide()
				_, reentParentErr = validateWindowCreationOptions(a, platform.WindowOptions{Parent: rReent})
				s1Reent.Activate()
			}
		}
		rReent.Close()
		testEndSheetHook = nil
		if reentParentErr == nil {
			t.Error("validateWindowCreationOptions accepted closing root during endSheet")
		}
		if !slices.Equal(testEndSheetCalls, []objc.ID{s2Reent.nsWindow, s1Reent.nsWindow}) {
			t.Errorf("reentrant endSheet order = %v, want [S2 S1]", testEndSheetCalls)
		}
		if len(testCloseHostCalls) != 1 || testCloseHostCalls[0] != rReent.nsWindow {
			t.Errorf("root close calls = %v, want single root close", testCloseHostCalls)
		}
		if !slices.Equal(testSheetEvents, []string{"endSheet", "endSheet", "close"}) {
			t.Errorf("detach/close order = %v, want [endSheet endSheet close]", testSheetEvents)
		}
		if rootRec.closedCount != 1 || rootRec.focusCalls != 0 {
			t.Errorf("root callbacks: closed=%d focus=%d, want (1, 0)", rootRec.closedCount, rootRec.focusCalls)
		}

		// Direct modeless child attached to active sheet S is detached without
		// walking past an independent modeless child B to detach D.
		testRemoveChildCalls = nil
		rMix := &window{app: a, nsWindow: makeHost()}
		sMix := newSheet(rMix)
		mDirect := &window{app: a, parent: sMix, nsWindow: makeHost(), attach: attachChildWindow}
		bIndep := &window{app: a, parent: sMix, nsWindow: makeHost(), attach: attachNone}
		dUnderB := &window{app: a, parent: bIndep, nsWindow: makeHost(), attach: attachChildWindow}
		sMix.children = append(sMix.children, mDirect, bIndep)
		bIndep.children = []*window{dUnderB}
		rMix.detachTreeOnClose()
		if mDirect.attach != attachNone || !slices.Equal(testRemoveChildCalls, []objc.ID{mDirect.nsWindow}) {
			t.Errorf("direct modeless child on active sheet not detached cleanly: attach=%v calls=%v", mDirect.attach, testRemoveChildCalls)
		}
		if dUnderB.attach != attachChildWindow || dUnderB.parent != bIndep {
			t.Errorf("root close detached modeless child D from B: attach=%v parent=%v", dUnderB.attach, dUnderB.parent)
		}

		// Non-modal child window keeps its own active sheet when root closes.
		root2 := &window{app: a}
		nonModal := &window{app: a, parent: root2, attach: attachNone}
		root2.children = []*window{nonModal}
		childSheet := newSheet(nonModal)
		root2.detachTreeOnClose()
		if nonModal.parent != nil || childSheet.attach != attachSheetActive {
			t.Errorf("non-modal child sheet unexpectedly detached: nonModal.parent=%v childSheet.attach=%v",
				nonModal.parent, childSheet.attach)
		}

		// Malformed cyclic child/parent graph with live native handles must terminate cleanly and transition to ending.
		cycA := &window{app: a, nsWindow: makeHost(), nativeSheet: true, attach: attachSheetActive}
		cycB := &window{app: a, parent: cycA, nsWindow: makeHost(), nativeSheet: true, attach: attachSheetActive}
		cycA.parent = cycB
		cycA.children = []*window{cycB}
		cycB.children = []*window{cycA}
		cycA.detachChildAttachmentsForHideOrTransition()
		cycA.detachTreeOnClose()
		if cycA.attach != attachSheetEnding || cycB.attach != attachSheetEnding {
			t.Errorf("cyclic detach did not transition both nodes to ending: a=%v b=%v", cycA.attach, cycB.attach)
		}

		// Handleless cyclic graph has no native peer and must reset straight to attachNone and release holds.
		cycNoPeerA := &window{app: a, nativeSheet: true, attach: attachSheetActive, sheetHeld: true}
		cycNoPeerB := &window{app: a, parent: cycNoPeerA, nativeSheet: true, attach: attachSheetActive, sheetHeld: true}
		cycNoPeerA.destroyHolds.Add(1)
		cycNoPeerB.destroyHolds.Add(1)
		cycNoPeerA.parent = cycNoPeerB
		cycNoPeerA.children = []*window{cycNoPeerB}
		cycNoPeerB.children = []*window{cycNoPeerA}
		cycNoPeerA.detachChildAttachmentsForHideOrTransition()
		cycNoPeerA.detachTreeOnClose()
		if cycNoPeerA.attach != attachNone || cycNoPeerA.sheetHeld || cycNoPeerA.destroyHolds.Load() != 0 ||
			cycNoPeerB.attach != attachNone || cycNoPeerB.sheetHeld || cycNoPeerB.destroyHolds.Load() != 0 {
			t.Errorf("handleless cyclic detach leaked sheet state: a=(%v,%v,%d) b=(%v,%v,%d)",
				cycNoPeerA.attach, cycNoPeerA.sheetHeld, cycNoPeerA.destroyHolds.Load(),
				cycNoPeerB.attach, cycNoPeerB.sheetHeld, cycNoPeerB.destroyHolds.Load())
		}
	})
}

func TestSheetDetachAndAttachmentQualificationBoundaries(t *testing.T) {
	if err := loadRuntime(); err != nil {
		t.Fatal(err)
	}
	hostCls := registerTestSheetHostSpy()
	miniCls := registerTestMiniaturizedSheetHostSpy()
	onAnyMain(t, func() {
		var hosts []objc.ID
		makeObj := func(cls objc.Class) objc.ID {
			var id objc.ID
			withPool(func() { id = send(send(objc.ID(cls), "alloc"), "init") })
			hosts = append(hosts, id)
			return id
		}
		defer withPool(func() {
			for _, id := range hosts {
				send(id, "release")
			}
		})
		a := &app{running: true}

		// 1. Pure-Go short-circuit in canHostNativeAttachments skips ObjC isMiniaturized.
		for _, tc := range []struct {
			name string
			win  *window
		}{
			{"nil", nil},
			{"panel", &window{panel: &trayPanel{}, nsWindow: makeObj(hostCls)}},
			{"closed", &window{closed: true, nsWindow: makeObj(hostCls)}},
			{"destroyed", &window{destroyed: true, nsWindow: makeObj(hostCls)}},
			{"hidden", &window{hidden: true, nsWindow: makeObj(hostCls)}},
			{"no-handle", &window{}},
			{"fullscreen-transition", &window{phase: phaseEnteringFullScreen, nsWindow: makeObj(hostCls)}},
			{"ending-sheet", &window{nativeSheet: true, attach: attachSheetEnding, nsWindow: makeObj(hostCls)}},
		} {
			testMiniaturizedQueryCalls = 0
			if tc.win.canHostNativeAttachments() {
				t.Errorf("%s unexpectedly qualified as native attachment host", tc.name)
			}
			if testMiniaturizedQueryCalls != 0 {
				t.Errorf("%s queried ObjC isMiniaturized %d times, want 0", tc.name, testMiniaturizedQueryCalls)
			}
		}
		// Positive/negative contrasts with ready=false prove canHostNativeAttachments
		// avoids w.live() and queries isMiniaturized only after pure-Go checks pass.
		testMiniaturizedQueryCalls = 0
		if !(&window{nsWindow: makeObj(hostCls)}).canHostNativeAttachments() || testMiniaturizedQueryCalls != 1 {
			t.Errorf("ready=false live host check failed: queryCalls=%d, want 1", testMiniaturizedQueryCalls)
		}
		testMiniaturizedQueryCalls = 0
		if (&window{nsWindow: makeObj(miniCls)}).canHostNativeAttachments() || testMiniaturizedQueryCalls != 1 {
			t.Errorf("ready=false miniaturized host check failed: queryCalls=%d, want 1", testMiniaturizedQueryCalls)
		}

		// 2. Dead-peer / missing-peer reconcileNativeAttachment and endSheet each reset
		// active sheets directly without issuing endSheet:, while leaving attachSheetEnding untouched.
		newDeadPeerCases := func() []struct {
			name   string
			parent *window
			sheet  *window
		} {
			return []struct {
				name   string
				parent *window
				sheet  *window
			}{
				{
					name:   "nil-parent",
					parent: nil,
					sheet:  &window{app: a, nsWindow: makeObj(hostCls), nativeSheet: true, attach: attachSheetActive, sheetHeld: true},
				},
				{
					name:   "dead-parent",
					parent: &window{app: a, nsWindow: makeObj(hostCls), destroyed: true},
					sheet:  &window{app: a, nsWindow: makeObj(hostCls), nativeSheet: true, attach: attachSheetActive, sheetHeld: true},
				},
				{
					name:   "handleless-parent",
					parent: &window{app: a},
					sheet:  &window{app: a, nsWindow: makeObj(hostCls), nativeSheet: true, attach: attachSheetActive, sheetHeld: true},
				},
				{
					name:   "dead-sheet",
					parent: &window{app: a, nsWindow: makeObj(hostCls)},
					sheet:  &window{app: a, nsWindow: makeObj(hostCls), destroyed: true, nativeSheet: true, attach: attachSheetActive, sheetHeld: true},
				},
			}
		}
		for _, tc := range newDeadPeerCases() {
			tc.sheet.parent = tc.parent
			tc.sheet.destroyHolds.Add(1)
			testEndSheetCalls = nil
			tc.sheet.reconcileNativeAttachment()
			if tc.sheet.attach != attachNone || tc.sheet.sheetHeld || tc.sheet.destroyHolds.Load() != 0 || len(testEndSheetCalls) != 0 {
				t.Errorf("reconcileNativeAttachment(%s) did not reset without endSheet: attach=%v held=%v holds=%d calls=%v",
					tc.name, tc.sheet.attach, tc.sheet.sheetHeld, tc.sheet.destroyHolds.Load(), testEndSheetCalls)
			}
		}
		for _, tc := range newDeadPeerCases() {
			tc.sheet.parent = tc.parent
			tc.sheet.destroyHolds.Add(1)
			testEndSheetCalls = nil
			tc.sheet.endSheet()
			if tc.sheet.attach != attachNone || tc.sheet.sheetHeld || tc.sheet.destroyHolds.Load() != 0 || len(testEndSheetCalls) != 0 {
				t.Errorf("endSheet(%s) did not reset without endSheet: attach=%v held=%v holds=%d calls=%v",
					tc.name, tc.sheet.attach, tc.sheet.sheetHeld, tc.sheet.destroyHolds.Load(), testEndSheetCalls)
			}
		}

		// In-flight attachSheetEnding with nil parent must keep ending state and hold intact.
		ending := &window{app: a, nsWindow: makeObj(hostCls), nativeSheet: true, attach: attachSheetEnding, sheetHeld: true}
		ending.destroyHolds.Add(1)
		ending.reconcileNativeAttachment()
		ending.endSheet()
		if ending.attach != attachSheetEnding || !ending.sheetHeld || ending.destroyHolds.Load() != 1 {
			t.Errorf("reconcile/endSheet disturbed ending sheet: attach=%v held=%v holds=%d",
				ending.attach, ending.sheetHeld, ending.destroyHolds.Load())
		}

		// Queued sheet with nil parent clears to attachNone; with hidden parent stays queued.
		qNil := &window{app: a, nsWindow: makeObj(hostCls), nativeSheet: true, attach: attachSheetQueued}
		qNil.reconcileNativeAttachment()
		if qNil.attach != attachNone {
			t.Errorf("queued sheet with nil parent = %v, want attachNone", qNil.attach)
		}
		hiddenParent := &window{app: a, nsWindow: makeObj(hostCls), hidden: true}
		qWait := &window{app: a, parent: hiddenParent, nsWindow: makeObj(hostCls), nativeSheet: true, attach: attachSheetQueued}
		qWait.reconcileNativeAttachment()
		if qWait.attach != attachSheetQueued {
			t.Errorf("queued sheet with hidden parent cleared early: %v", qWait.attach)
		}
		qWait.hidden = true
		qWait.reconcileNativeAttachment()
		if qWait.attach != attachNone {
			t.Errorf("hidden queued sheet was not cleared: %v", qWait.attach)
		}

		// 3. Miniaturized sheet itself cannot attach; non-sheet child checks host & self.
		liveParent := &window{app: a, nsWindow: makeObj(hostCls)}
		miniSheet := &window{
			app: a, parent: liveParent, nsWindow: makeObj(miniCls),
			kind: platform.WindowKindDialog, modality: platform.WindowModalityWindow, nativeSheet: true,
		}
		if miniSheet.canAttachSheetNow() {
			t.Error("miniaturized sheet reported eligible to attach")
		}
		miniChild := &window{app: a, parent: liveParent, nsWindow: makeObj(miniCls)}
		if miniChild.canAttachChildNow() {
			t.Error("miniaturized child reported eligible to attach")
		}

		// 4. willEnterFullScreen / willExitFullScreen write transition phase before endSheet:.
		for _, tc := range []struct {
			name      string
			enter     bool
			wantPhase darwinGeometryPhase
		}{
			{"enter", true, phaseEnteringFullScreen},
			{"exit", false, phaseExitingFullScreen},
		} {
			parent := &window{
				app:                   a,
				h:                     &sheetVisRecorder{},
				nsWindow:              makeObj(hostCls),
				beforeFullScreenFrame: optionalRect{valid: true},
				ready:                 true,
			}
			sheet := &window{
				app: a, h: &sheetVisRecorder{}, parent: parent, nsWindow: makeObj(hostCls),
				kind: platform.WindowKindDialog, modality: platform.WindowModalityWindow,
				nativeSheet: true, attach: attachSheetActive, sheetHeld: true, ready: true,
			}
			sheet.destroyHolds.Add(1)
			parent.children = []*window{sheet}
			var observedPhase darwinGeometryPhase
			testEndSheetHook = func(pNS, sNS objc.ID) {
				if pNS == parent.nsWindow && sNS == sheet.nsWindow {
					observedPhase = parent.phase
					sheet.onSheetEnded(parent)
				}
			}
			if tc.enter {
				parent.willEnterFullScreen()
			} else {
				parent.phase = phaseFullScreen
				parent.willExitFullScreen()
			}
			testEndSheetHook = nil
			if observedPhase != tc.wantPhase || sheet.attach != attachNone || sheet.sheetHeld {
				t.Errorf("%s transition order wrong: observedPhase=%v want=%v sheetAttach=%v held=%v",
					tc.name, observedPhase, tc.wantPhase, sheet.attach, sheet.sheetHeld)
			}
		}

		// 5. finishHide orderOut: and endSheet: exact receiver/count/order across all 5 states + synchronous onSheetEnded.
		testFinishHide := func(name string, w *window, hook func(objc.ID, objc.ID), wantEndSheet, wantOrderOut []objc.ID, wantAttach windowAttachState, wantHeld bool) {
			testOrderOutCalls = nil
			testEndSheetCalls = nil
			testEndSheetHook = hook
			w.finishHide()
			testEndSheetHook = nil
			if !slices.Equal(testEndSheetCalls, wantEndSheet) || !slices.Equal(testOrderOutCalls, wantOrderOut) ||
				w.attach != wantAttach || w.sheetHeld != wantHeld {
				t.Errorf("finishHide(%s): endSheet=%v(want %v) orderOut=%v(want %v) attach=%v(want %v) held=%v(want %v)",
					name, testEndSheetCalls, wantEndSheet, testOrderOutCalls, wantOrderOut, w.attach, wantAttach, w.sheetHeld, wantHeld)
			}
		}
		regular := &window{app: a, h: &sheetVisRecorder{}, nsWindow: makeObj(hostCls), ready: true}
		testFinishHide("regular", regular, nil, nil, []objc.ID{regular.nsWindow}, attachNone, false)

		peer := &window{app: a, nsWindow: makeObj(hostCls)}
		activeLive := &window{app: a, h: &sheetVisRecorder{}, parent: peer, nsWindow: makeObj(hostCls), nativeSheet: true, attach: attachSheetActive, sheetHeld: true, ready: true}
		activeLive.destroyHolds.Add(1)
		testFinishHide("active-live-peer", activeLive, nil, []objc.ID{activeLive.nsWindow}, nil, attachSheetEnding, true)

		activeNoPeer := &window{app: a, h: &sheetVisRecorder{}, parent: &window{app: a}, nsWindow: makeObj(hostCls), nativeSheet: true, attach: attachSheetActive, sheetHeld: true, ready: true}
		activeNoPeer.destroyHolds.Add(1)
		testFinishHide("active-no-peer", activeNoPeer, nil, nil, []objc.ID{activeNoPeer.nsWindow}, attachNone, false)

		endingHide := &window{app: a, h: &sheetVisRecorder{}, parent: peer, nsWindow: makeObj(hostCls), nativeSheet: true, attach: attachSheetEnding, sheetHeld: true, ready: true}
		endingHide.destroyHolds.Add(1)
		testFinishHide("ending-sheet", endingHide, nil, nil, nil, attachSheetEnding, true)

		queuedHide := &window{app: a, h: &sheetVisRecorder{}, parent: peer, nsWindow: makeObj(hostCls), nativeSheet: true, attach: attachSheetQueued, ready: true}
		testFinishHide("queued-sheet", queuedHide, nil, nil, nil, attachNone, false)

		activeSyncEnd := &window{app: a, h: &sheetVisRecorder{}, parent: peer, nsWindow: makeObj(hostCls), nativeSheet: true, attach: attachSheetActive, sheetHeld: true, ready: true}
		activeSyncEnd.destroyHolds.Add(1)
		testFinishHide("active-sync-onSheetEnded", activeSyncEnd, func(_, _ objc.ID) {
			activeSyncEnd.onSheetEnded(peer)
		}, []objc.ID{activeSyncEnd.nsWindow}, nil, attachNone, false)

		// 6. focusDeepestAttachedSheet skips destroyed windows without querying attachedSheet.
		deadWin := &window{app: a, nsWindow: makeObj(hostCls), destroyed: true}
		testAttachedSheetQueryCalls = 0
		deadWin.focusDeepestAttachedSheet()
		if testAttachedSheetQueryCalls != 0 {
			t.Errorf("destroyed window queried attachedSheet %d times, want 0", testAttachedSheetQueryCalls)
		}

		// 7. SetFullScreen rollback uses isGeomIdle() so firstShow preserves beforeFullScreenFrame
		// while an idle window clears it when toggleFullScreen: does not enter full screen.
		fsWin := &window{
			app: a, h: &sheetVisRecorder{}, nsWindow: makeObj(hostCls),
			ready: true, resizable: true, kind: platform.WindowKindRegular,
		}
		tok := fsWin.firstShow.begin()
		if fsWin.isGeomIdle() {
			t.Error("window reported isGeomIdle()==true during active firstShow")
		}
		fsWin.SetFullScreen(true)
		if !fsWin.beforeFullScreenFrame.valid {
			t.Error("SetFullScreen cleared beforeFullScreenFrame while firstShow was active")
		}
		fsWin.firstShow.end(tok)
		fsWin.restoreFrame = optionalRect{rect: nsRect{Size: nsSize{W: 400, H: 300}}, valid: true}
		fsWin.beforeFullScreenFrame = optionalRect{}
		fsWin.SetFullScreen(true)
		if fsWin.beforeFullScreenFrame.valid {
			t.Error("idle SetFullScreen did not roll back beforeFullScreenFrame after no-op toggleFullScreen:")
		}
	})
}

func TestDarwinCloseDragLeaveSingleDuringReentrantExit(t *testing.T) {
	if err := loadRuntime(); err != nil {
		t.Fatal(err)
	}
	hostCls := registerTestSheetHostSpy()
	onAnyMain(t, func() {
		var nsWin objc.ID
		withPool(func() { nsWin = send(send(objc.ID(hostCls), "alloc"), "init") })
		defer withPool(func() { send(nsWin, "release") })

		rec := &sheetVisRecorder{}
		w := &window{
			app:           &app{},
			h:             rec,
			nsWindow:      nsWin,
			ready:         true,
			hidden:        true,
			extDragActive: true,
		}
		testCloseHostHook = func(host objc.ID) {
			if host == nsWin {
				w.draggingExited()
			}
		}
		w.Close()
		testCloseHostHook = nil

		if !slices.Equal(rec.eventOrder, []string{"dragLeave", "closed"}) || len(rec.dragEvents) != 1 || rec.closedCount != 1 {
			t.Errorf("close drag leave order/counts = (order=%v drags=%d closed=%d), want ([dragLeave closed], 1, 1)",
				rec.eventOrder, len(rec.dragEvents), rec.closedCount)
		}

		// prepareForDragOperation and performDragOperation must not clear
		// extDragActive when !w.live().
		wDead := &window{ready: false, extDragActive: true}
		if wDead.prepareForDragOperation(0) || !wDead.extDragActive {
			t.Error("prepareForDragOperation mutated extDragActive while !live")
		}
		if wDead.performDragOperation(0) || !wDead.extDragActive {
			t.Error("performDragOperation mutated extDragActive while !live")
		}
	})
}

func TestDetachedSheetVisibilityABAPermutations(t *testing.T) {
	if err := loadRuntime(); err != nil {
		t.Fatal(err)
	}
	hostCls := registerTestSheetHostSpy()
	onAnyMain(t, func() {
		var hosts []objc.ID
		makeHost := func() objc.ID {
			var id objc.ID
			withPool(func() { id = send(send(objc.ID(hostCls), "alloc"), "init") })
			hosts = append(hosts, id)
			return id
		}
		defer withPool(func() {
			for _, id := range hosts {
				send(id, "release")
			}
		})

		newWin := func(a *app, parent *window, nativeSheet bool, attach windowAttachState, held bool) (*window, *sheetVisRecorder) {
			rec := &sheetVisRecorder{}
			nsWin := makeHost()
			w := &window{
				app:         a,
				h:           rec,
				nsWindow:    nsWin,
				parent:      parent,
				kind:        platform.WindowKindDialog,
				nativeSheet: nativeSheet,
				attach:      attach,
				sheetHeld:   held,
				ready:       true,
				hidden:      false,
			}
			w.occlusionArgs = [2]uintptr{uintptr(nsWin), uintptr(selOcclusionState)}
			if nativeSheet {
				w.modality = platform.WindowModalityWindow
			}
			if held {
				w.destroyHolds.Add(1)
			}
			if parent != nil {
				parent.children = append(parent.children, w)
			}
			return w, rec
		}

		// 1. root.Close() + same-turn S1.Activate() (unheld, attachNone) -> [].
		a1 := &app{running: true, nsApp: send(class("NSApplication"), "sharedApplication")}
		r1, _ := newWin(a1, nil, false, attachNone, false)
		s1, rec1 := newWin(a1, r1, true, attachNone, false)
		r1.Close()
		s1.Activate()
		a1.drainPostedBatch(func() {})
		if len(rec1.visEvents) != 0 {
			t.Errorf("same-turn Close+Activate vis = %v, want []", rec1.visEvents)
		}

		// 2. root.Close() + same-turn S1.Activate(); S1.Hide() -> [false].
		a2 := &app{running: true, nsApp: a1.nsApp}
		r2, _ := newWin(a2, nil, false, attachNone, false)
		s2, rec2 := newWin(a2, r2, true, attachNone, false)
		r2.Close()
		s2.Activate()
		s2.Hide()
		a2.drainPostedBatch(func() {})
		if !slices.Equal(rec2.visEvents, []bool{false}) {
			t.Errorf("same-turn Close+Activate+Hide vis = %v, want [false]", rec2.visEvents)
		}

		// 3. Ending sheet Activate() -> onSheetEnded -> Post -> [false, true].
		a3 := &app{running: true, nsApp: a1.nsApp}
		r3, _ := newWin(a3, nil, false, attachNone, false)
		s3, rec3 := newWin(a3, r3, true, attachSheetActive, true)
		r3.Close()
		s3.Activate()
		a3.drainPostedBatch(func() {})
		s3.cachedOcclusion.Store(0)
		s3.onSheetEnded(r3)
		if s3.cachedOcclusion.Load()&occlusionVisible == 0 {
			t.Error("onSheetEnded did not refresh cachedOcclusion")
		}
		a3.drainPostedBatch(func() {})
		if !slices.Equal(rec3.visEvents, []bool{false, true}) {
			t.Errorf("ending Activate+onSheetEnded vis = %v, want [false true]", rec3.visEvents)
		}

		// 4. S1.Hide() -> S1.Activate() -> root.Close() -> [] (hadPendingReveal suppresses hide notify).
		a4 := &app{running: true, nsApp: a1.nsApp}
		r4, _ := newWin(a4, nil, false, attachNone, false)
		s4, rec4 := newWin(a4, r4, true, attachSheetActive, true)
		s4.Hide()
		rec4.visEvents = nil
		s4.Activate()
		r4.Close()
		a4.drainPostedBatch(func() {})
		if len(rec4.visEvents) != 0 || s4.pendingHideNotify {
			t.Errorf("Hide+Activate+Close vis = %v pendingHide=%v, want ([], false)", rec4.visEvents, s4.pendingHideNotify)
		}

		// 5. 3-level visible root -> S1 -> S2: closing root does not re-attach S2 onto hidden S1.
		a5 := &app{running: true, nsApp: a1.nsApp}
		r5, _ := newWin(a5, nil, false, attachNone, false)
		s51, _ := newWin(a5, r5, true, attachSheetActive, true)
		s52, _ := newWin(a5, s51, true, attachSheetActive, true)
		r5.Close()
		s52.onSheetEnded(s51)
		if s52.attach != attachNone {
			t.Errorf("nested sheet S2 re-attached onto hidden S1: attach=%v", s52.attach)
		}

		// 6. app.running == false: root.Close() -> S1.Activate() -> onSheetEnded keeps deferred Activate.
		a6 := &app{running: false, nsApp: a1.nsApp}
		r6, _ := newWin(a6, nil, false, attachNone, false)
		s6, rec6 := newWin(a6, r6, true, attachSheetActive, true)
		r6.Close()
		s6.Activate()
		s6.onSheetEnded(r6)
		a6.drainPostedBatch(func() {})
		if s6.hidden || !slices.Equal(rec6.visEvents, []bool{false, true}) {
			t.Errorf("stopped-app deferred Activate failed: hidden=%v vis=%v, want (false, [false true])", s6.hidden, rec6.visEvents)
		}

		// 7. syncOcclusion zero-arg guard and actsAsNativeSheet guards across window ops.
		wZero := &window{nsWindow: 1}
		wZero.syncOcclusion()
		testOrderOutCalls = nil
		endingSheet := &window{
			app: a1, h: &sheetVisRecorder{}, nsWindow: makeHost(),
			ready: true, nativeSheet: true, attach: attachSheetEnding,
			resizable: true, kind: platform.WindowKindRegular,
		}
		endingSheet.finishHide()
		if len(testOrderOutCalls) != 0 {
			t.Errorf("finishHide called orderOut on ending sheet: %v", testOrderOutCalls)
		}
		endingSheet.hidden = false
		endingSheet.phase = phaseIdle
		endingSheet.placement = macSavedPlacement{}
		endingSheet.hasPlacement = false
		endingSheet.refreshPlacement()
		if endingSheet.hasPlacement {
			t.Error("refreshPlacement mutated placement on ending sheet")
		}
		if endingSheet.canMaximize() || endingSheet.canFullScreen() || endingSheet.shouldZoom(nsRect{}) {
			t.Error("ending sheet allowed maximize/fullscreen/zoom")
		}
		endingSheet.SetMaximized(true)
		endingSheet.SetFullScreen(true)
		endingSheet.Minimize()
		endingSheet.titleBar = &overlayTitleBar{area: platform.TitleBarArea{Height: 30}, mouseDown: makeHost()}
		endingSheet.BeginMove()
		if endingSheet.titleBar.mouseDown == 0 {
			t.Error("BeginMove consumed mouseDown on ending sheet")
		}
		endingSheet.titleBar.mouseDown = 0
	})
}

func TestResolveFilePanelParentHidden(t *testing.T) {
	if err := loadRuntime(); err != nil {
		t.Fatal(err)
	}
	a := &app{running: true}
	other := &app{}
	hidden := &window{app: a, nsWindow: 10, hidden: true}
	if ownerID, sheetID, err := a.resolveFilePanelParent(hidden); err != nil || ownerID != 10 || sheetID != 0 {
		t.Fatalf("hidden parent = (owner=%#x, sheet=%#x, %v), want (10, 0, nil)", ownerID, sheetID, err)
	}
	for _, tc := range []struct {
		name   string
		attach windowAttachState
	}{
		{"queued-sheet", attachSheetQueued},
		{"ending-sheet", attachSheetEnding},
	} {
		sh := &window{app: a, nsWindow: 15, parent: hidden, nativeSheet: true, attach: tc.attach}
		if ownerID, sheetID, err := a.resolveFilePanelParent(sh); err != nil || ownerID != 15 || sheetID != 0 {
			t.Fatalf("%s parent = (owner=%#x, sheet=%#x, %v), want (15, 0, nil)", tc.name, ownerID, sheetID, err)
		}
	}
	visible := &window{app: a, nsWindow: 11}
	if ownerID, sheetID, err := a.resolveFilePanelParent(visible); err != nil || ownerID != 11 || sheetID != 11 {
		t.Fatalf("visible parent = (owner=%#x, sheet=%#x, %v), want (11, 11, nil)", ownerID, sheetID, err)
	}
	if ownerID, sheetID, err := a.resolveFilePanelParent(nil); err != nil || ownerID != 0 || sheetID != 0 {
		t.Fatalf("nil parent = (owner=%#x, sheet=%#x, %v), want (0, 0, nil)", ownerID, sheetID, err)
	}
	for _, bad := range []platform.Window{
		&window{app: other, nsWindow: 12},
		&window{app: a, nsWindow: 13, closed: true},
		&window{app: a, nsWindow: 14, panel: &trayPanel{}},
	} {
		if ownerID, sheetID, err := a.resolveFilePanelParent(bad); err == nil || ownerID != 0 || sheetID != 0 {
			t.Fatalf("invalid parent %+v = (owner=%#x, sheet=%#x, %v), want (0, 0, error)", bad, ownerID, sheetID, err)
		}
	}

	panelCls := registerTestFilePanelSpy()
	onAnyMain(t, func() {
		resetTestFilePanelSpyState()
		var panels []objc.ID
		defer withPool(func() {
			resetTestFilePanelSpyState()
			for _, p := range panels {
				send(p, "release")
			}
		})
		makePanel := func() objc.ID {
			p := send(send(objc.ID(panelCls), "alloc"), "init")
			panels = append(panels, p)
			return p
		}

		// Part 1: Different non-nil parents are isolated; physical dismissal clears only the canceled slot.
		otherHidden := &window{app: a, nsWindow: 16, hidden: true}
		var hiddenCanceled, otherCanceled int
		a.beginNativeFilePanel(context.Background(), hidden, 0, makePanel, nil, nil, func() {
			hiddenCanceled++
		}, nil)
		a.beginNativeFilePanel(context.Background(), otherHidden, 0, makePanel, nil, nil, func() {
			otherCanceled++
		}, nil)
		if testPanelBeginWindow != 2 || testPanelBeginSheet != 0 {
			t.Errorf("expected both hidden-parent panels to use beginWithCompletionHandler: win=%d sheet=%d",
				testPanelBeginWindow, testPanelBeginSheet)
			return
		}
		hiddenPanel := a.activeFilePanel(hidden.nsWindow)
		otherPanel := a.activeFilePanel(otherHidden.nsWindow)
		if hiddenPanel == 0 || otherPanel == 0 || hiddenPanel == otherPanel {
			t.Errorf("file panel slots collided: hidden=%#x other=%#x", hiddenPanel, otherPanel)
			return
		}

		// After the hidden parent becomes visible, a second request must still be rejected as busy.
		hidden.hidden = false
		var dupErr error
		a.beginNativeFilePanel(context.Background(), hidden, 0, makePanel, nil, nil, nil, func(err error) {
			dupErr = err
		})
		a.drainPostedBatch(func() {})
		if !errors.Is(dupErr, errFilePanelShown) || !errors.Is(dupErr, platform.ErrUnavailable) {
			t.Errorf("duplicate file panel after parent unhide err = %v, want %v (ErrUnavailable)", dupErr, errFilePanelShown)
			return
		}

		// An unowned panel request conflicts with any open window-scoped panel (total-order exclusion).
		var unownedConflictErr error
		a.beginNativeFilePanel(context.Background(), nil, 0, makePanel, nil, nil, nil, func(err error) {
			unownedConflictErr = err
		})
		a.drainPostedBatch(func() {})
		if !errors.Is(unownedConflictErr, errFilePanelShown) || !errors.Is(unownedConflictErr, platform.ErrUnavailable) {
			t.Errorf("unowned panel while window panel active err = %v, want errFilePanelShown", unownedConflictErr)
			return
		}

		// Closing hidden sends cancel: and waits for physical completionHandler before releasing the slot.
		a.cancelFilePanelForWindow(hidden)
		a.drainPostedBatch(func() {})
		if hiddenCanceled != 0 || otherCanceled != 0 || testPanelCancelCalls != 1 || a.activeFilePanel(hidden.nsWindow) == 0 {
			t.Errorf("expected slot held until physical completion: hidden=%d other=%d cancelCalls=%d slot=%#x",
				hiddenCanceled, otherCanceled, testPanelCancelCalls, a.activeFilePanel(hidden.nsWindow))
			return
		}
		if !invokeTestFilePanelCompletion(hiddenPanel, 0, true) {
			t.Error("failed to invoke hiddenPanel completion block")
			return
		}
		a.drainPostedBatch(func() {})
		if hiddenCanceled != 1 || otherCanceled != 0 || a.activeFilePanel(hidden.nsWindow) != 0 || a.activeFilePanel(otherHidden.nsWindow) == 0 {
			t.Errorf("physical completion state mismatch: hidden=%d other=%d hiddenSlot=%#x otherSlot=%#x",
				hiddenCanceled, otherCanceled, a.activeFilePanel(hidden.nsWindow), a.activeFilePanel(otherHidden.nsWindow))
			return
		}
		a.cancelFilePanelForWindow(otherHidden)
		if !invokeTestFilePanelCompletion(otherPanel, 0, true) {
			t.Error("failed to invoke otherPanel completion block")
			return
		}
		a.drainPostedBatch(func() {})
		if otherCanceled != 1 || len(a.filePanels) != 0 {
			t.Errorf("otherHidden completion failed: other=%d len=%d", otherCanceled, len(a.filePanels))
			return
		}

		// Part 2: An active parent==nil unowned panel blocks subsequent window-scoped panels.
		var unownedCanceled int
		a.beginNativeFilePanel(context.Background(), nil, 0, makePanel, nil, nil, func() {
			unownedCanceled++
		}, nil)
		unownedPanel := a.activeFilePanel(0)
		if unownedPanel == 0 {
			t.Error("expected unowned panel in slot 0")
			return
		}
		var winConflictErr error
		a.beginNativeFilePanel(context.Background(), otherHidden, 0, makePanel, nil, nil, nil, func(err error) {
			winConflictErr = err
		})
		a.drainPostedBatch(func() {})
		if !errors.Is(winConflictErr, errFilePanelShown) || !errors.Is(winConflictErr, platform.ErrUnavailable) {
			t.Errorf("window panel while unowned panel active err = %v, want errFilePanelShown", winConflictErr)
			return
		}
		a.cancelAllFilePanels()
		if !invokeTestFilePanelCompletion(unownedPanel, 0, true) {
			t.Error("failed to invoke unownedPanel completion block")
			return
		}
		if unownedCanceled != 1 || len(a.filePanels) != 0 {
			t.Errorf("cancelAllFilePanels did not drain unowned slot: unowned=%d len=%d", unownedCanceled, len(a.filePanels))
		}
	})
}

func TestDarwinCancelWaitsForCompletionHandlerBeforeReleasingSlot(t *testing.T) {
	if err := loadRuntime(); err != nil {
		t.Fatal(err)
	}
	panelCls := registerTestFilePanelSpy()
	onAnyMain(t, func() {
		resetTestFilePanelSpyState()
		var panels []objc.ID
		defer withPool(func() {
			resetTestFilePanelSpyState()
			for _, p := range panels {
				send(p, "release")
			}
		})
		makePanel := func() objc.ID {
			p := send(send(objc.ID(panelCls), "alloc"), "init")
			panels = append(panels, p)
			return p
		}

		a := &app{running: true}
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		var cancelCount, okCount int
		a.beginNativeFilePanel(ctx, nil, 0, makePanel, nil, func(objc.ID, int64) {
			okCount++
		}, func() {
			cancelCount++
		}, nil)
		panel := a.activeFilePanel(0)
		if panel == 0 {
			t.Error("expected open panel in slot 0")
			return
		}

		cancel()
		// Drain AfterFunc posted cancelNow.
		deadline := time.Now().Add(2 * time.Second)
		for testPanelCancelCalls == 0 && time.Now().Before(deadline) {
			a.drainPostedBatch(func() {})
			time.Sleep(time.Millisecond)
		}
		if testPanelCancelCalls != 1 || cancelCount != 0 || a.activeFilePanel(0) != panel {
			t.Errorf("while canceling: cancelCalls=%d cancelCount=%d slot=%#x", testPanelCancelCalls, cancelCount, a.activeFilePanel(0))
			return
		}
		// A concurrent request while canceling must still be rejected as busy.
		var busyErr error
		a.beginNativeFilePanel(context.Background(), nil, 0, makePanel, nil, nil, nil, func(err error) {
			busyErr = err
		})
		a.drainPostedBatch(func() {})
		if !errors.Is(busyErr, platform.ErrUnavailable) {
			t.Errorf("re-request during cancel err = %v, want ErrUnavailable", busyErr)
			return
		}
		// Invoke completion twice (even with NSModalResponseOK) to verify once-only cancel delivery.
		if !invokeTestFilePanelCompletion(panel, 1, false) {
			t.Error("first completion invocation failed")
			return
		}
		if !invokeTestFilePanelCompletion(panel, 1, true) {
			t.Error("second completion invocation failed")
			return
		}
		if cancelCount != 1 || okCount != 0 || a.activeFilePanel(0) != 0 {
			t.Errorf("after completion: cancelCount=%d okCount=%d slot=%#x", cancelCount, okCount, a.activeFilePanel(0))
		}

		// Sheet-attached panel: async cancel calls endSheet:, while synchronous completion inside cancel: skips endSheet:.
		hostCls := registerTestSheetHostSpy()
		var host objc.ID
		withPool(func() { host = send(send(objc.ID(hostCls), "alloc"), "init") })
		defer withPool(func() { send(host, "release") })

		testEndSheetCalls = nil
		visibleWin := &window{app: a, nsWindow: host}
		var asyncSheetCancels int
		a.beginNativeFilePanel(context.Background(), visibleWin, 0, makePanel, nil, nil, func() {
			asyncSheetCancels++
		}, nil)
		sheetPanel1 := a.activeFilePanel(host)
		a.cancelFilePanelForWindow(visibleWin)
		if len(testEndSheetCalls) != 1 || testEndSheetCalls[0] != sheetPanel1 {
			t.Errorf("async sheet cancel endSheet calls = %v, want [%#x]", testEndSheetCalls, sheetPanel1)
			return
		}
		if !invokeTestFilePanelCompletion(sheetPanel1, 0, true) {
			t.Error("sheetPanel1 completion failed")
			return
		}
		a.drainPostedBatch(func() {})
		if asyncSheetCancels != 1 || a.activeFilePanel(host) != 0 {
			t.Errorf("sheetPanel1 completion mismatch: cancels=%d slot=%#x", asyncSheetCancels, a.activeFilePanel(host))
			return
		}

		testEndSheetCalls = nil
		var syncSheetCancels int
		testPanelOnCancel = func(panel objc.ID) {
			invokeTestFilePanelCompletion(panel, 0, true)
		}
		a.beginNativeFilePanel(context.Background(), visibleWin, 0, makePanel, nil, nil, func() {
			syncSheetCancels++
		}, nil)
		a.cancelFilePanelForWindow(visibleWin)
		testPanelOnCancel = nil
		a.drainPostedBatch(func() {})
		if len(testEndSheetCalls) != 0 || syncSheetCancels != 1 || a.activeFilePanel(host) != 0 {
			t.Errorf("sync sheet cancel mismatch: endSheet=%v cancels=%d slot=%#x", testEndSheetCalls, syncSheetCancels, a.activeFilePanel(host))
		}
	})
}

func TestDarwinCancelThenShutdownSettlesOnce(t *testing.T) {
	if err := loadRuntime(); err != nil {
		t.Fatal(err)
	}
	panelCls := registerTestFilePanelSpy()
	onAnyMain(t, func() {
		resetTestFilePanelSpyState()
		var panels []objc.ID
		defer withPool(func() {
			resetTestFilePanelSpyState()
			for _, p := range panels {
				send(p, "release")
			}
		})
		makePanel := func() objc.ID {
			p := send(send(objc.ID(panelCls), "alloc"), "init")
			panels = append(panels, p)
			return p
		}

		a := &app{running: true}
		w := &window{app: a, nsWindow: 21, hidden: true}
		var cancelCount int
		a.beginNativeFilePanel(context.Background(), w, 0, makePanel, nil, nil, func() {
			cancelCount++
		}, nil)
		panel := a.activeFilePanel(w.nsWindow)
		a.cancelFilePanelForWindow(w)
		if cancelCount != 0 || a.activeFilePanel(w.nsWindow) != panel {
			t.Errorf("before shutdown: cancelCount=%d slot=%#x", cancelCount, a.activeFilePanel(w.nsWindow))
			return
		}
		a.shutdown()
		if cancelCount != 1 || len(a.filePanels) != 0 {
			t.Errorf("after shutdown: cancelCount=%d len=%d", cancelCount, len(a.filePanels))
			return
		}
		// Late completion block after shutdown must not re-fire cancel.
		if !invokeTestFilePanelCompletion(panel, 0, true) {
			t.Error("late completion invocation failed")
			return
		}
		if cancelCount != 1 {
			t.Errorf("late completion fired duplicate cancel: count=%d", cancelCount)
		}
	})
}

func TestDarwinDeferredCancelDeliveredOnShutdownBeforePostDrain(t *testing.T) {
	if err := loadRuntime(); err != nil {
		t.Fatal(err)
	}
	panelCls := registerTestFilePanelSpy()
	onAnyMain(t, func() {
		resetTestFilePanelSpyState()
		var panels []objc.ID
		defer withPool(func() {
			resetTestFilePanelSpyState()
			for _, p := range panels {
				send(p, "release")
			}
		})
		makePanel := func() objc.ID {
			p := send(send(objc.ID(panelCls), "alloc"), "init")
			panels = append(panels, p)
			return p
		}

		a := &app{running: true}
		w := &window{app: a, nsWindow: 22, hidden: true}
		var cancelCount int
		a.beginNativeFilePanel(context.Background(), w, 0, makePanel, nil, nil, func() {
			cancelCount++
		}, nil)
		panel := a.activeFilePanel(w.nsWindow)
		// Window close defers cancel callback; physical completion posts flushPendingFilePanelCancel.
		a.cancelFilePanelForWindow(w)
		if !invokeTestFilePanelCompletion(panel, 0, true) {
			t.Error("completion invocation failed")
			return
		}
		if cancelCount != 0 || len(a.pendingFilePanelCancels) != 1 {
			t.Errorf("expected deferred cancel queued: cancelCount=%d pending=%d", cancelCount, len(a.pendingFilePanelCancels))
			return
		}
		// Shutdown clears a.queue without draining Post, yet drainPendingFilePanelCancels delivers once.
		a.shutdown()
		if cancelCount != 1 || len(a.pendingFilePanelCancels) != 0 {
			t.Errorf("after shutdown: cancelCount=%d pending=%d", cancelCount, len(a.pendingFilePanelCancels))
		}
	})
}

func TestDarwinWindowCloseWhileCancelingDefersCallback(t *testing.T) {
	if err := loadRuntime(); err != nil {
		t.Fatal(err)
	}
	panelCls := registerTestFilePanelSpy()
	onAnyMain(t, func() {
		resetTestFilePanelSpyState()
		var panels []objc.ID
		defer withPool(func() {
			resetTestFilePanelSpyState()
			for _, p := range panels {
				send(p, "release")
			}
		})
		makePanel := func() objc.ID {
			p := send(send(objc.ID(panelCls), "alloc"), "init")
			panels = append(panels, p)
			return p
		}

		a := &app{running: true}
		w := &window{app: a, nsWindow: 23, hidden: true}
		ctx, cancel := context.WithCancel(context.Background())
		var cancelCount int
		a.beginNativeFilePanel(ctx, w, 0, makePanel, nil, nil, func() {
			cancelCount++
		}, nil)
		panel := a.activeFilePanel(w.nsWindow)
		// 1. Context cancel moves slot from Open -> Canceling with deferCancel == false.
		cancel()
		deadline := time.Now().Add(2 * time.Second)
		for testPanelCancelCalls == 0 && time.Now().Before(deadline) {
			a.drainPostedBatch(func() {})
			time.Sleep(time.Millisecond)
		}
		if testPanelCancelCalls != 1 || cancelCount != 0 {
			t.Errorf("after ctx cancel: cancelCalls=%d cancelCount=%d, want 1, 0", testPanelCancelCalls, cancelCount)
			return
		}
		// 2. Window close while already Canceling must still mark deferCancel = true.
		a.cancelFilePanelForWindow(w)
		if !invokeTestFilePanelCompletion(panel, 0, true) {
			t.Error("completion invocation failed")
			return
		}
		if cancelCount != 0 || len(a.pendingFilePanelCancels) != 1 {
			t.Errorf("window close during Canceling did not defer callback: cancelCount=%d pending=%d", cancelCount, len(a.pendingFilePanelCancels))
			return
		}
		a.drainPostedBatch(func() {})
		if cancelCount != 1 || len(a.pendingFilePanelCancels) != 0 {
			t.Errorf("after drain: cancelCount=%d pending=%d, want 1, 0", cancelCount, len(a.pendingFilePanelCancels))
		}
	})
}

type panicVisibilityHandler struct {
	recorder
	panicOnce bool
	visTrue   int
}

func (h *panicVisibilityHandler) VisibilityChanged(visible bool) {
	if visible {
		h.visTrue++
		if h.panicOnce {
			h.panicOnce = false
			panic("darwin_sheet_reveal_boom")
		}
	}
}

var (
	testSheetSpyOnce sync.Once
	testSheetSpyCls  objc.Class
	testBeginSheets  int

	testLevelSpyOnce       sync.Once
	testLevelSpyCls        objc.Class
	testLevelSpyLevels     = map[objc.ID]int64{}
	testLevelSpyWinNums    = map[objc.ID]int64{}
	testLevelSpyOrderBelow = map[objc.ID][]int64{}
)

func registerTestLevelWindowSpy() objc.Class {
	testLevelSpyOnce.Do(func() {
		var err error
		testLevelSpyCls, err = objc.RegisterClass("AmbiTestLevelSpyWindow", objc.GetClass("NSObject"), nil, nil, []objc.MethodDef{
			{Cmd: sel("level"), Fn: func(self objc.ID, _ objc.SEL) int64 { return testLevelSpyLevels[self] }},
			{Cmd: sel("setLevel:"), Fn: func(self objc.ID, _ objc.SEL, lvl int64) { testLevelSpyLevels[self] = lvl }},
			{Cmd: sel("windowNumber"), Fn: func(self objc.ID, _ objc.SEL) int64 { return testLevelSpyWinNums[self] }},
			{Cmd: sel("orderWindow:relativeTo:"), Fn: func(self objc.ID, _ objc.SEL, _ int64, rel int64) {
				testLevelSpyOrderBelow[self] = append(testLevelSpyOrderBelow[self], rel)
			}},
			{Cmd: sel("orderFront:"), Fn: func(objc.ID, objc.SEL, objc.ID) {}},
			{Cmd: sel("standardWindowButton:"), Fn: func(objc.ID, objc.SEL, uint64) objc.ID { return 0 }},
		})
		if err != nil {
			panic(err)
		}
	})
	return testLevelSpyCls
}

func registerTestSheetWindowSpy() objc.Class {
	testSheetSpyOnce.Do(func() {
		var err error
		testSheetSpyCls, err = objc.RegisterClass("AmbiTestSheetSpyWindow", objc.GetClass("NSObject"), nil, nil, []objc.MethodDef{
			{Cmd: sel("isMiniaturized"), Fn: func(objc.ID, objc.SEL) bool { return false }},
			{Cmd: sel("attachedSheet"), Fn: func(objc.ID, objc.SEL) objc.ID { return 0 }},
			{Cmd: sel("occlusionState"), Fn: func(objc.ID, objc.SEL) uint64 { return occlusionVisible }},
			{Cmd: sel("standardWindowButton:"), Fn: func(objc.ID, objc.SEL, uint64) objc.ID { return 0 }},
			{Cmd: sel("setContentMinSize:"), Fn: func(objc.ID, objc.SEL, nsSize) {}},
			{Cmd: sel("setContentMaxSize:"), Fn: func(objc.ID, objc.SEL, nsSize) {}},
			{Cmd: sel("beginSheet:completionHandler:"), Fn: func(_ objc.ID, _ objc.SEL, _ objc.ID, _ objc.Block) {
				testBeginSheets++
			}},
		})
		if err != nil {
			panic(err)
		}
	})
	return testSheetSpyCls
}

func TestDarwinModalCanBecomeKeyWindowUnit(t *testing.T) {
	if unsafe.Sizeof(uintptr(0)) == 8 {
		// Verify modalBlockScope + windowLevelDemoted + savedWindowLevel pack cleanly into the 7 B padding hole.
		gap := unsafe.Offsetof(window{}.parent) - unsafe.Offsetof(window{}.modalBlocked)
		if gap != 8 {
			t.Fatalf("darwin.window padding hole broken: offset(parent)-offset(modalBlocked) = %d, want 8 (+0 B)", gap)
		}
	}

	t.Run("four_state_refuses_key_truth_table", func(t *testing.T) {
		w := &window{nsWindow: 100, modalBlocked: true}
		cases := []struct {
			name        string
			scope       platform.ModalBlockScope
			activeSheet bool
			wantRefuse  bool
		}{
			{"none_no_sheet", platform.ModalBlockNone, false, false},
			{"none_with_sheet", platform.ModalBlockNone, true, false},
			{"direct_sheet_with_active_sheet", platform.ModalBlockDirectSheetHost, true, false},
			{"direct_sheet_without_active_sheet", platform.ModalBlockDirectSheetHost, false, true},
			{"descendant_non_sheet_with_sheet", platform.ModalBlockDescendantNonSheet, true, true},
			{"descendant_non_sheet_without_sheet", platform.ModalBlockDescendantNonSheet, false, true},
			{"app_external_with_sheet", platform.ModalBlockAppExternal, true, true},
			{"app_external_without_sheet", platform.ModalBlockAppExternal, false, true},
			{"unknown_scope_fail_closed", platform.ModalBlockScope(99), true, true},
		}
		for _, tc := range cases {
			if got := w.refusesKeyForModalState(tc.scope, tc.activeSheet); got != tc.wantRefuse {
				t.Errorf("%s: refusesKeyForModalState(%v, %v) = %v, want %v", tc.name, tc.scope, tc.activeSheet, got, tc.wantRefuse)
			}
		}
		// Unblocked, tray panel, closed, or destroyed never refuse key via modal gate.
		if (&window{nsWindow: 100, modalBlocked: false}).refusesKeyForModalState(platform.ModalBlockAppExternal, false) {
			t.Error("unblocked window must not refuse key")
		}
		if (&window{nsWindow: 100, modalBlocked: true, panel: &trayPanel{}}).refusesKeyForModalState(platform.ModalBlockAppExternal, false) {
			t.Error("tray panel must not refuse key via regular modal gate")
		}
		if (&window{nsWindow: 100, modalBlocked: true, closed: true}).refusesKeyForModalState(platform.ModalBlockAppExternal, false) {
			t.Error("closed window must not refuse key")
		}
	})

	t.Run("has_own_active_direct_native_sheet", func(t *testing.T) {
		a := &app{filePanels: make(map[objc.ID]*filePanelSlot)}
		host := &window{app: a, nsWindow: 200}
		if host.hasOwnActiveDirectNativeSheet() {
			t.Fatal("host with no child sheet or file panel must return false")
		}
		// Ending or queued sheet does not count as active.
		child := &window{app: a, parent: host, nsWindow: 201, kind: platform.WindowKindDialog, modality: platform.WindowModalityWindow, nativeSheet: true, attach: attachSheetQueued}
		host.children = []*window{child}
		if host.hasOwnActiveDirectNativeSheet() {
			t.Fatal("queued sheet must not count as active")
		}
		child.attach = attachSheetEnding
		if host.hasOwnActiveDirectNativeSheet() {
			t.Fatal("ending sheet must not count as active")
		}
		child.attach = attachSheetActive
		if !host.hasOwnActiveDirectNativeSheet() {
			t.Fatal("active direct native sheet must return true")
		}
		child.attach = attachNone

		// Unowned file panel (sheetParentID == 0) does NOT count; owned open sheet file panel DOES count.
		a.filePanels[0] = &filePanelSlot{panel: 900, sheetParentID: 0}
		if host.hasOwnActiveDirectNativeSheet() {
			t.Fatal("unowned file panel must not count as host's direct sheet")
		}
		ownedSlot := &filePanelSlot{panel: 901, sheetParentID: host.nsWindow}
		a.filePanels[host.nsWindow] = ownedSlot
		if !host.hasOwnActiveDirectNativeSheet() {
			t.Fatal("open owned file panel sheet must count as direct sheet")
		}
		ownedSlot.state.Store(panelStateDone)
		if host.hasOwnActiveDirectNativeSheet() {
			t.Fatal("done file panel slot must not count as active")
		}
	})

	t.Run("external_modal_sheet_gate_dual_app_modal_and_nested_mixed_sheets", func(t *testing.T) {
		a := &app{filePanels: make(map[objc.ID]*filePanelSlot)}
		winP := &window{app: a, nsWindow: 300}
		winS1 := &window{app: a, parent: winP, nsWindow: 301, kind: platform.WindowKindDialog, modality: platform.WindowModalityWindow, nativeSheet: true, attach: attachSheetQueued}
		winP.children = []*window{winS1}
		winQ0 := &window{app: a, nsWindow: 310, kind: platform.WindowKindDialog, modality: platform.WindowModalityApplication}
		winQ1 := &window{app: a, nsWindow: 311, kind: platform.WindowKindDialog, modality: platform.WindowModalityApplication}

		// Before Q1 is appended to a.windows, newly opening Q1 has no higher blocker over Q0.
		a.windows = []*window{winP, winS1, winQ0}
		if got := a.higherPriorityModalBlockerFor(winQ1); got != nil {
			t.Fatalf("newly opening AppModal Q1 blocker = %v, want nil", got)
		}
		// Once Q1 is appended after Q0, Q0 is ordered below Q1 and Q1 has no blocker.
		a.windows = append(a.windows, winQ1)
		if got := a.higherPriorityModalBlockerFor(winQ0); got != winQ1 {
			t.Fatalf("older AppModal Q0 blocker = %v, want Q1", got)
		}
		if got := a.higherPriorityModalBlockerFor(winQ1); got != nil {
			t.Fatalf("newest AppModal Q1 blocker = %v, want nil", got)
		}

		// Platform reconcile before core unblocks AppExternal (e.g., unowned file panel callback not yet processed):
		// S1 with modalBlockScope == AppExternal MUST stay blocked even after Q0/Q1 close.
		winQ0.closed = true
		winQ1.closed = true
		winS1.modalBlocked = true
		winS1.modalBlockScope = platform.ModalBlockAppExternal
		if !winS1.isSheetAttachBlockedByExternalModal() {
			t.Fatal("S1 with AppExternal scope must remain blocked from attaching")
		}
		a.reconcileQueuedSheets()
		if winS1.attach != attachSheetQueued {
			t.Fatalf("reconcileQueuedSheets prematurely attached S1 while AppExternal: attach=%v", winS1.attach)
		}

		// Nested sheet unblock: S1 transitions AppExternal -> DirectSheetHost => NOT externally blocked.
		winS1.modalBlockScope = platform.ModalBlockDirectSheetHost
		if winS1.isSheetAttachBlockedByExternalModal() {
			t.Fatal("DirectSheetHost must NOT externally block S1 sheet attachment")
		}

		// Mixed descendant sheet (P -> S1(Sheet) -> U(Utility, WindowModal)):
		// S1 transitions AppExternal -> DescendantNonSheet => NOT externally blocked, yet still refuses key!
		winS1.modalBlockScope = platform.ModalBlockDescendantNonSheet
		if winS1.isSheetAttachBlockedByExternalModal() {
			t.Fatal("DescendantNonSheet must NOT externally block S1 sheet attachment")
		}
		if !winS1.refusesKeyForModal() {
			t.Fatal("S1 in DescendantNonSheet must still refuse key window")
		}
	})

	t.Run("darwin_demote_level_for_blocker_truth_table", func(t *testing.T) {
		cases := []struct {
			cur, blk   int64
			wantLevel  int64
			wantDemote bool
		}{
			{3, 0, 0, true},
			{5, 3, 3, true},
			{0, 0, 0, false},
			{-1, 0, -1, false},
		}
		for _, tc := range cases {
			gotLevel, gotDemote := darwinDemoteLevelForBlocker(tc.cur, tc.blk)
			if gotLevel != tc.wantLevel || gotDemote != tc.wantDemote {
				t.Errorf("darwinDemoteLevelForBlocker(%d, %d) = (%d, %v), want (%d, %v)",
					tc.cur, tc.blk, gotLevel, gotDemote, tc.wantLevel, tc.wantDemote)
			}
		}
	})

	t.Run("set_modal_block_scope_panic_rollback_and_finalize_clears_ns_windows", func(t *testing.T) {
		if err := loadRuntime(); err != nil {
			t.Fatal(err)
		}
		spyCls := registerTestSheetWindowSpy()

		var pv any
		var rolledBackBlocked bool
		var rolledBackScope platform.ModalBlockScope
		var pendingRevealBeforeRetry, pendingRevealAfterRetry bool
		var visTrueBeforeRetry, visTrueAfterRetry int
		var childAttachBeforeRetry, childAttachAfterRetry windowAttachState
		var retryBlocked bool
		var retryScope platform.ModalBlockScope
		var leakedNSWindow bool

		onAnyMain(t, func() {
			withPool(func() {
				testBeginSheets = 0
				pObj := send(send(objc.ID(spyCls), "alloc"), "init")
				s1Obj := send(send(objc.ID(spyCls), "alloc"), "init")
				s2Obj := send(send(objc.ID(spyCls), "alloc"), "init")
				defer func() {
					send(s2Obj, "release")
					send(s1Obj, "release")
					send(pObj, "release")
				}()

				a := &app{}
				h1 := &panicVisibilityHandler{panicOnce: true}
				h2 := &recorder{}
				winP := &window{app: a, nsWindow: pObj, ready: true}
				winS1 := &window{
					app: a, h: h1, parent: winP, nsWindow: s1Obj, ready: true,
					kind: platform.WindowKindDialog, modality: platform.WindowModalityWindow,
					nativeSheet: true, attach: attachSheetQueued, pendingReveal: true,
					modalBlocked: true, modalBlockScope: platform.ModalBlockAppExternal,
				}
				winS2 := &window{
					app: a, h: h2, parent: winS1, nsWindow: s2Obj, ready: true,
					kind: platform.WindowKindDialog, modality: platform.WindowModalityWindow,
					nativeSheet: true, attach: attachNone,
				}
				winP.children = []*window{winS1}
				winS1.children = []*window{winS2}

				// Unblocking S1 from AppExternal -> DirectSheetHost attaches S1, panics inside
				// VisibilityChanged(true) before reconcileChildAttachments runs, keeps pendingReveal
				// set and rolls back S1's local modalBlocked/modalBlockScope, and retry replays both
				// VisibilityChanged(true) and reconcileChildAttachments to attach S2.
				func() {
					defer func() { pv = recover() }()
					winS1.SetModalBlockScope(platform.ModalBlockDirectSheetHost)
				}()
				rolledBackBlocked = winS1.modalBlocked
				rolledBackScope = winS1.modalBlockScope
				pendingRevealBeforeRetry = winS1.pendingReveal
				visTrueBeforeRetry = h1.visTrue
				childAttachBeforeRetry = winS2.attach

				winS1.SetModalBlockScope(platform.ModalBlockDirectSheetHost)
				retryBlocked = winS1.modalBlocked
				retryScope = winS1.modalBlockScope
				pendingRevealAfterRetry = winS1.pendingReveal
				visTrueAfterRetry = h1.visTrue
				childAttachAfterRetry = winS2.attach

				// finalize() must clear nsWindows even when renderAbandoned == true (prevent UAF).
				abandonedApp := &app{}
				abandonedApp.MarkRenderThreadAbandoned()
				fakeID := objc.ID(0xdeadbeef)
				aw := &window{
					app:            abandonedApp,
					nsWindow:       fakeID,
					destroyPending: true,
				}
				nsWindows[fakeID] = aw
				aw.finalize()
				_, leakedNSWindow = nsWindows[fakeID]
				delete(nsWindows, fakeID)
			})
		})

		if pv != "darwin_sheet_reveal_boom" {
			t.Fatalf("expected darwin_sheet_reveal_boom panic, got %v", pv)
		}
		if !rolledBackBlocked || rolledBackScope != platform.ModalBlockAppExternal {
			t.Fatalf("SetModalBlockScope failed to roll back on panic: blocked=%v scope=%v",
				rolledBackBlocked, rolledBackScope)
		}
		if !pendingRevealBeforeRetry || visTrueBeforeRetry != 1 {
			t.Fatalf("panic inside VisibilityChanged(true) lost pendingReveal: pending=%v visTrue=%d",
				pendingRevealBeforeRetry, visTrueBeforeRetry)
		}
		if childAttachBeforeRetry != attachNone {
			t.Fatalf("S2 unexpectedly attached before retry: %v", childAttachBeforeRetry)
		}
		if !retryBlocked || retryScope != platform.ModalBlockDirectSheetHost ||
			pendingRevealAfterRetry || visTrueAfterRetry != 2 || childAttachAfterRetry != attachSheetActive {
			t.Fatalf("retry after panic did not replay visibility and child attachment: blocked=%v scope=%v pending=%v visTrue=%d s2Attach=%v",
				retryBlocked, retryScope, pendingRevealAfterRetry, visTrueAfterRetry, childAttachAfterRetry)
		}
		if leakedNSWindow {
			t.Fatal("finalize() leaked nsWindows entry when renderAbandoned=true")
		}
	})

	t.Run("utility_level_pre_sync_recovery_and_bidirectional_app_modal_switch", func(t *testing.T) {
		if err := loadRuntime(); err != nil {
			t.Fatal(err)
		}
		spyCls := registerTestLevelWindowSpy()

		var (
			preSyncDemotedLvl, preSyncRecoveredLvl int64
			preSyncDemotedFlagAfter                bool
			uLvlUnderQ1, uLvlUnderQ2               int64
			q1LvlUnderQ2, q1LvlRestored            int64
			uLvlRestoredToQ1, uLvlRestoredFinal    int64
			uHighLvlL0, uHighLvlL3, uHighLvlFinal  int64
			uOrderBelowQ2, uOrderBelowQ1           bool
		)

		onAnyMain(t, func() {
			withPool(func() {
				clear(testLevelSpyLevels)
				clear(testLevelSpyWinNums)
				clear(testLevelSpyOrderBelow)
				mkWin := func(lvl, winNum int64) objc.ID {
					id := send(send(objc.ID(spyCls), "alloc"), "init")
					testLevelSpyLevels[id] = lvl
					testLevelSpyWinNums[id] = winNum
					return id
				}
				uPreID := mkWin(3, 101)
				qPreID := mkWin(0, 102)
				uID := mkWin(3, 201)
				uHighID := mkWin(5, 202)
				q1ID := mkWin(3, 203)
				q2ID := mkWin(0, 204)
				defer func() {
					for _, id := range []objc.ID{q2ID, q1ID, uHighID, uID, qPreID, uPreID} {
						send(id, "release")
					}
				}()

				// (a) Pre-sync demotion without SetModalBlockScope recovers when Q closes/hides.
				aPre := &app{running: true}
				qPre := &window{app: aPre, nsWindow: qPreID, kind: platform.WindowKindDialog, modality: platform.WindowModalityApplication}
				uPre := &window{app: aPre, nsWindow: uPreID, kind: platform.WindowKindUtility}
				aPre.windows = []*window{qPre, uPre}
				// Simulate initWindow pre-sync demotion before core ever calls SetModalBlockScope.
				uPre.syncUtilityLevelForModalScope(platform.ModalBlockAppExternal)
				preSyncDemotedLvl = testLevelSpyLevels[uPreID]
				// Q hides/closes before core calls SetModalBlockScope on U.
				qPre.closed = true
				qPre.notifyAppModalVisibilityOrCloseEnded()
				preSyncRecoveredLvl = testLevelSpyLevels[uPreID]
				preSyncDemotedFlagAfter = uPre.windowLevelDemoted

				// (b) Bidirectional AppModal identity switch: Q1(Utility L3) -> Q2(Dialog L0) -> close Q2 -> Q1(L3) -> close Q1.
				a := &app{running: true}
				u := &window{app: a, nsWindow: uID, kind: platform.WindowKindUtility}
				uHigh := &window{app: a, nsWindow: uHighID, kind: platform.WindowKindUtility}
				q1 := &window{app: a, nsWindow: q1ID, kind: platform.WindowKindUtility, modality: platform.WindowModalityApplication}
				q2 := &window{app: a, nsWindow: q2ID, kind: platform.WindowKindDialog, modality: platform.WindowModalityApplication}
				a.windows = []*window{u, uHigh, q1}
				u.SetModalBlockScope(platform.ModalBlockAppExternal)
				uHigh.SetModalBlockScope(platform.ModalBlockAppExternal)
				uLvlUnderQ1 = testLevelSpyLevels[uID]

				// Open Q2(L0): both Q1(L3), U(L3), and UHigh(L5) must demote to L0 and U orders below Q2.
				a.windows = append(a.windows, q2)
				a.reconcileAppModalUtilityLevels()
				q1.SetModalBlockScope(platform.ModalBlockAppExternal)
				uLvlUnderQ2 = testLevelSpyLevels[uID]
				q1LvlUnderQ2 = testLevelSpyLevels[q1ID]
				uHighLvlL0 = testLevelSpyLevels[uHighID]
				uOrderBelowQ2 = slices.Contains(testLevelSpyOrderBelow[uID], 204)

				// Hide Q2(L0) and unblock Q1(L3): Q1 recovers to L3, U recovers to L3 (below Q1), UHigh adjusts L0 -> L3.
				testLevelSpyOrderBelow[uID] = nil
				q2.hidden = true
				q2.notifyAppModalVisibilityOrCloseEnded()
				q1.SetModalBlockScope(platform.ModalBlockNone)
				q1LvlRestored = testLevelSpyLevels[q1ID]
				uLvlRestoredToQ1 = testLevelSpyLevels[uID]
				uHighLvlL3 = testLevelSpyLevels[uHighID]
				uOrderBelowQ1 = slices.Contains(testLevelSpyOrderBelow[uID], 203)

				// Close Q1(L3) and unblock U / UHigh: both restore to original L3 and L5.
				q1.closed = true
				u.SetModalBlockScope(platform.ModalBlockNone)
				uHigh.SetModalBlockScope(platform.ModalBlockNone)
				uLvlRestoredFinal = testLevelSpyLevels[uID]
				uHighLvlFinal = testLevelSpyLevels[uHighID]
			})
		})

		if preSyncDemotedLvl != 0 || preSyncRecoveredLvl != 3 || preSyncDemotedFlagAfter {
			t.Fatalf("pre-sync recovery failed: demoted=%d recovered=%d stillDemoted=%v",
				preSyncDemotedLvl, preSyncRecoveredLvl, preSyncDemotedFlagAfter)
		}
		if uLvlUnderQ1 != 3 || uLvlUnderQ2 != 0 || q1LvlUnderQ2 != 0 || uHighLvlL0 != 0 || !uOrderBelowQ2 {
			t.Fatalf("Q1->Q2 switch failed: uQ1=%d uQ2=%d q1Q2=%d uHighL0=%d belowQ2=%v",
				uLvlUnderQ1, uLvlUnderQ2, q1LvlUnderQ2, uHighLvlL0, uOrderBelowQ2)
		}
		if q1LvlRestored != 3 || uLvlRestoredToQ1 != 3 || uHighLvlL3 != 3 || !uOrderBelowQ1 {
			t.Fatalf("Q2->Q1 reverse switch failed: q1=%d u=%d uHigh=%d belowQ1=%v",
				q1LvlRestored, uLvlRestoredToQ1, uHighLvlL3, uOrderBelowQ1)
		}
		if uLvlRestoredFinal != 3 || uHighLvlFinal != 5 {
			t.Fatalf("final restore failed: u=%d uHigh=%d, want 3 and 5", uLvlRestoredFinal, uHighLvlFinal)
		}
	})

	t.Run("file_panel_parent_modal_block_guard", func(t *testing.T) {
		if err := loadRuntime(); err != nil {
			t.Fatal(err)
		}
		panelCls := registerTestFilePanelSpy()
		onAnyMain(t, func() {
			resetTestFilePanelSpyState()
			defer resetTestFilePanelSpyState()

			a := &app{running: true, filePanels: make(map[objc.ID]*filePanelSlot)}
			p := &window{app: a, nsWindow: 500}
			c := &window{app: a, parent: p, nsWindow: 501}
			s := &window{app: a, parent: p, nsWindow: 502, kind: platform.WindowKindDialog, modality: platform.WindowModalityWindow}
			q := &window{app: a, nsWindow: 503, kind: platform.WindowKindDialog, modality: platform.WindowModalityApplication}
			a.windows = []*window{p, c}

			makePanel := func() objc.ID {
				var id objc.ID
				withPool(func() { id = send(send(objc.ID(panelCls), "alloc"), "init") })
				return id
			}
			tryOpen := func(parent *window) error {
				var got error
				a.beginNativeFilePanel(context.Background(), parent, 0, makePanel, nil, nil, nil, func(err error) {
					got = err
				})
				a.drainPostedBatch(func() {})
				return got
			}

			// 1. Blocked by AppExternal scope -> rejected.
			p.modalBlockScope = platform.ModalBlockAppExternal
			if err := tryOpen(p); !errors.Is(err, errFilePanelShown) {
				t.Errorf("AppExternal parent err = %v, want errFilePanelShown", err)
			}
			// 2. Blocked by DescendantNonSheet scope -> rejected.
			p.modalBlockScope = platform.ModalBlockDescendantNonSheet
			if err := tryOpen(p); !errors.Is(err, errFilePanelShown) {
				t.Errorf("DescendantNonSheet parent err = %v, want errFilePanelShown", err)
			}
			// 3. Blocked by local active AppModal -> rejected even if scope is None.
			p.modalBlockScope = platform.ModalBlockNone
			a.windows = append(a.windows, q)
			if err := tryOpen(p); !errors.Is(err, errFilePanelShown) {
				t.Errorf("local AppModal parent err = %v, want errFilePanelShown", err)
			}
			a.windows = []*window{p, c}
			// 4. Blocked by active WindowModal descendant -> rejected.
			a.windows = append(a.windows, s)
			if err := tryOpen(p); !errors.Is(err, errFilePanelShown) {
				t.Errorf("active WindowModal child parent err = %v, want errFilePanelShown", err)
			}
			a.windows = []*window{p, c}
			// 5. Blocked by descendant file panel -> rejected.
			a.filePanels[c.nsWindow] = &filePanelSlot{panel: 999, sheetParentID: c.nsWindow}
			if err := tryOpen(p); !errors.Is(err, errFilePanelShown) {
				t.Errorf("descendant file panel parent err = %v, want errFilePanelShown", err)
			}
			delete(a.filePanels, c.nsWindow)
			// 6. Core pre-synced DirectSheetHost with no competing modal/panel -> allowed!
			p.modalBlocked = true
			p.modalBlockScope = platform.ModalBlockDirectSheetHost
			if err := tryOpen(p); err != nil {
				t.Errorf("core pre-synced DirectSheetHost parent err = %v, want nil", err)
			}
			if panel := a.activeFilePanel(p.nsWindow); panel != 0 {
				invokeTestFilePanelCompletion(panel, 0, true)
			}
		})
	})

	t.Run("unowned_file_panel_pre_sync_completion_restores_utility_and_queued_sheet", func(t *testing.T) {
		if err := loadRuntime(); err != nil {
			t.Fatal(err)
		}
		panelCls := registerTestFilePanelSpy()
		levelSpyCls := registerTestLevelWindowSpy()
		sheetSpyCls := registerTestSheetWindowSpy()

		var (
			demotedLvl, restoredLvl int64
			stillDemoted            bool
			sheetAttachBefore       windowAttachState
			sheetAttachAfter        windowAttachState
			panelRegistered         bool
			panelCompleted          bool
			panelErr                error
		)

		onAnyMain(t, func() {
			resetTestFilePanelSpyState()
			defer resetTestFilePanelSpyState()
			withPool(func() {
				clear(testLevelSpyLevels)
				clear(testLevelSpyWinNums)
				clear(testLevelSpyOrderBelow)
				testBeginSheets = 0

				uID := send(send(objc.ID(levelSpyCls), "alloc"), "init")
				pID := send(send(objc.ID(sheetSpyCls), "alloc"), "init")
				sID := send(send(objc.ID(sheetSpyCls), "alloc"), "init")
				defer func() {
					send(sID, "release")
					send(pID, "release")
					send(uID, "release")
				}()
				testLevelSpyLevels[uID] = 3
				testLevelSpyWinNums[uID] = 301

				a := &app{running: true, filePanels: make(map[objc.ID]*filePanelSlot)}
				winU := &window{app: a, nsWindow: uID, kind: platform.WindowKindUtility, ready: true}
				winP := &window{app: a, nsWindow: pID, ready: true}
				winS := &window{
					app: a, h: &recorder{}, parent: winP, nsWindow: sID, ready: true,
					kind: platform.WindowKindDialog, modality: platform.WindowModalityWindow,
					nativeSheet: true, attach: attachNone,
				}
				winP.children = []*window{winS}
				a.windows = []*window{winU, winP, winS}

				makePanel := func() objc.ID {
					var id objc.ID
					withPool(func() { id = send(send(objc.ID(panelCls), "alloc"), "init") })
					return id
				}
				// Open an unowned (ownerID == 0, sheetParentID == 0) native file panel.
				a.beginNativeFilePanel(context.Background(), nil, 0, makePanel, nil,
					func(objc.ID, int64) { panelCompleted = true },
					func() { panelCompleted = true },
					func(err error) { panelErr = err },
				)
				if a.filePanels[0] == nil {
					return
				}
				panelRegistered = true

				// Pre-sync (without core SetModalBlockScope): Utility demotes to L0 and
				// Sheet queues as attachSheetQueued under filePanels[0].
				a.reconcileAppModalUtilityLevels()
				demotedLvl = testLevelSpyLevels[uID]
				winS.reconcileNativeAttachment()
				sheetAttachBefore = winS.attach

				// Unowned file panel completes: completion handler deletes filePanels[0]
				// and triggers onFilePanelClosedReconcile(0, 0), restoring Utility level
				// immediately and posting reconcileQueuedSheets to attach winS.
				invokeTestFilePanelCompletion(a.filePanels[0].panel, 0, true)
				restoredLvl = testLevelSpyLevels[uID]
				stillDemoted = winU.windowLevelDemoted
				a.drainPostedBatch(func() {})
				sheetAttachAfter = winS.attach
			})
		})

		if panelErr != nil {
			t.Fatalf("unexpected unowned file panel err: %v", panelErr)
		}
		if !panelRegistered {
			t.Fatal("expected unowned file panel registered at filePanels[0]")
		}
		if !panelCompleted {
			t.Fatal("expected unowned file panel completion handler to run")
		}
		if demotedLvl != 0 || restoredLvl != 3 || stillDemoted {
			t.Fatalf("unowned file panel Utility pre-sync recovery failed: demoted=%d restored=%d stillDemoted=%v",
				demotedLvl, restoredLvl, stillDemoted)
		}
		if sheetAttachBefore != attachSheetQueued || sheetAttachAfter != attachSheetActive {
			t.Fatalf("unowned file panel queued sheet recovery failed: before=%v after=%v, want queued->active",
				sheetAttachBefore, sheetAttachAfter)
		}
	})
}
