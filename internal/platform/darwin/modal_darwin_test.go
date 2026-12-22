//go:build darwin && !ios && arm64

package darwin

import (
	"context"
	"sync/atomic"
	"testing"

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
	if !sheetDialog.usesNativeSheet() {
		t.Fatal("nativeSheet flag must remain immutable after parent is cleared")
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

	if !leaf.hasHiddenModalAncestor() || leaf.canAttachSheetState(false, false) {
		t.Fatal("leaf under visible sheet on hidden grandparent must detect hidden modal ancestor and refuse attachment")
	}

	// Positive contrast: clearing grand.hidden makes leaf eligible to attach cleanly.
	grand.hidden = false
	if leaf.hasHiddenModalAncestor() || !leaf.canAttachSheetState(false, false) {
		t.Fatalf("positive contrast failed after grand unhid: hasHidden=%v canAttach=%v",
			leaf.hasHiddenModalAncestor(), leaf.canAttachSheetState(false, false))
	}

	// Non-modal visible anchor stops the upward hidden walk even when root is hidden.
	grand.hidden = true
	midNonModal := &window{app: a, parent: grand, hidden: false}
	grand.children = append(grand.children, midNonModal)
	leafUnderNonModal := &window{app: a, parent: midNonModal, kind: platform.WindowKindDialog, modality: platform.WindowModalityWindow, nativeSheet: true}
	midNonModal.children = []*window{leafUnderNonModal}
	if leafUnderNonModal.hasHiddenModalAncestor() || !leafUnderNonModal.canAttachSheetState(false, false) {
		t.Fatalf("visible non-modal parent should anchor child sheet despite hidden root: hasHidden=%v canAttach=%v",
			leafUnderNonModal.hasHiddenModalAncestor(), leafUnderNonModal.canAttachSheetState(false, false))
	}

	// Mixed modality: visible WindowModalityApplication parent also anchors child sheet despite hidden root.
	midAppModal := &window{app: a, parent: grand, hidden: false, kind: platform.WindowKindDialog, modality: platform.WindowModalityApplication}
	leafUnderAppModal := &window{app: a, parent: midAppModal, kind: platform.WindowKindDialog, modality: platform.WindowModalityWindow, nativeSheet: true}
	if leafUnderAppModal.hasHiddenModalAncestor() || !leafUnderAppModal.canAttachSheetState(false, false) {
		t.Fatalf("visible app-modal parent should anchor child sheet despite hidden root: hasHidden=%v canAttach=%v",
			leafUnderAppModal.hasHiddenModalAncestor(), leafUnderAppModal.canAttachSheetState(false, false))
	}

	// Sibling sheet and AppKit attachedSheet guards with positive/negative contrasts.
	sibling := &window{
		app: a, parent: midNonModal,
		kind: platform.WindowKindDialog, modality: platform.WindowModalityWindow, nativeSheet: true,
		attach: attachSheetActive,
	}
	midNonModal.children = append(midNonModal.children, sibling)
	if !midNonModal.hasBusyChildSheet(leafUnderNonModal) || leafUnderNonModal.canAttachSheetState(false, false) {
		t.Fatal("parent with active sibling sheet must refuse concurrent attachment")
	}
	sibling.attach = attachSheetEnding
	if !midNonModal.hasBusyChildSheet(leafUnderNonModal) || leafUnderNonModal.canAttachSheetState(false, false) {
		t.Fatal("parent with ending sibling sheet must keep second sheet queued")
	}
	sibling.attach = attachNone
	if leafUnderNonModal.canAttachSheetState(false, true) {
		t.Fatal("parent with native attachedSheet must block concurrent sheet attachment")
	}
	if leafUnderNonModal.canAttachSheetState(true, false) {
		t.Fatal("miniaturized parent must block sheet attachment")
	}
	if !leafUnderNonModal.canAttachSheetState(false, false) {
		t.Fatal("sheet should be eligible once sibling, native sheet, and miniaturized flags clear")
	}

	// Queued sheet with orthogonal pendingReveal preserves eligibility and clears cleanly on detachTreeOnClose.
	queued := &window{
		app: a, parent: midNonModal,
		kind: platform.WindowKindDialog, modality: platform.WindowModalityWindow, nativeSheet: true,
		attach: attachSheetQueued, pendingReveal: true,
	}
	midNonModal.children = append(midNonModal.children, queued)
	if !queued.canAttachSheetState(false, false) {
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
		if runCancel || !runOK || st.Load() != 1 {
			t.Fatalf("got (%v, %v, state=%d), want (false, true, 1)", runCancel, runOK, st.Load())
		}
	})

	t.Run("canceled context before posted cancelNow forces ErrCanceled on OK", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		var st atomic.Int32
		runCancel, runOK := resolveFilePanelCompletionState(ctx, &st)
		if !runCancel || runOK || st.Load() != 2 {
			t.Fatalf("got (%v, %v, state=%d), want (true, false, 2)", runCancel, runOK, st.Load())
		}
		// Subsequent queued cancelNow check fails CAS cleanly without duplicate callback.
		if st.CompareAndSwap(0, 2) {
			t.Fatal("expected subsequent CAS to see canceled state")
		}
	})

	t.Run("window close already moved state to 2 avoids synchronous reentry", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		var st atomic.Int32
		st.Store(2)
		runCancel, runOK := resolveFilePanelCompletionState(ctx, &st)
		if runCancel || runOK || st.Load() != 2 {
			t.Fatalf("got (%v, %v, state=%d), want (false, false, 2)", runCancel, runOK, st.Load())
		}
	})
}

func TestNestedSheetParentCloseAndCycleGuard(t *testing.T) {
	if err := loadRuntime(); err != nil {
		t.Fatal(err)
	}
	onAnyMain(t, func() {
		a := &app{running: true}
		newSheet := func(parent *window) *window {
			s := &window{
				app:         a,
				h:           &darwinLifecycleStubHandler{},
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
		root := &window{app: a, h: &darwinLifecycleStubHandler{}}
		sheet1 := newSheet(root)
		sheet2 := newSheet(sheet1)
		sheet3 := newSheet(sheet2)

		// Closing root must detach sheet3 -> sheet2 -> sheet1 bottom-up before
		// clearing sheet1.parent, while keeping immutable nativeSheet intact.
		root.detachTreeOnClose()
		for name, s := range map[string]*window{"sheet1": sheet1, "sheet2": sheet2, "sheet3": sheet3} {
			if s.attach != attachSheetEnding || !s.usesNativeSheet() || !s.isNativeSheetClosingOrHeld() {
				t.Errorf("%s state after root detach: attach=%v nativeSheet=%v held=%v",
					name, s.attach, s.usesNativeSheet(), s.sheetHeld)
			}
		}
		if sheet1.parent != nil || len(root.children) != 0 {
			t.Fatalf("root detach did not clear direct edge: sheet1.parent=%v root.children=%d", sheet1.parent, len(root.children))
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

		// Malformed cyclic child/parent graph must terminate cleanly.
		cycA := &window{app: a, nativeSheet: true, attach: attachSheetActive}
		cycB := &window{app: a, parent: cycA, nativeSheet: true, attach: attachSheetActive}
		cycA.parent = cycB
		cycA.children = []*window{cycB}
		cycB.children = []*window{cycA}
		cycA.detachChildAttachmentsForHideOrTransition()
		cycA.detachTreeOnClose()
		if cycA.attach != attachSheetEnding || cycB.attach != attachSheetEnding {
			t.Errorf("cyclic detach did not transition both nodes to ending: a=%v b=%v", cycA.attach, cycB.attach)
		}
	})
}

func TestResolveFilePanelParentHidden(t *testing.T) {
	a := &app{}
	other := &app{}
	hidden := &window{app: a, nsWindow: 10, hidden: true}
	if id, err := a.resolveFilePanelParent(hidden); err != nil || id != 0 {
		t.Fatalf("hidden parent = (%#x, %v), want (0, nil)", id, err)
	}
	visible := &window{app: a, nsWindow: 11}
	if id, err := a.resolveFilePanelParent(visible); err != nil || id != 11 {
		t.Fatalf("visible parent = (%#x, %v), want (11, nil)", id, err)
	}
	for _, bad := range []platform.Window{
		&window{app: other, nsWindow: 12},
		&window{app: a, nsWindow: 13, closed: true},
		&window{app: a, nsWindow: 14, panel: &trayPanel{}},
	} {
		if id, err := a.resolveFilePanelParent(bad); err == nil || id != 0 {
			t.Fatalf("invalid parent %+v = (%#x, %v), want (0, error)", bad, id, err)
		}
	}
}
