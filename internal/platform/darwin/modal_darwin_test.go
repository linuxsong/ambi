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

	sheetDialog := &window{parent: parent, kind: platform.WindowKindDialog, modality: platform.WindowModalityWindow}
	if !sheetDialog.usesNativeSheet() {
		t.Fatal("Dialog with parent and WindowModalityWindow should use native sheet")
	}
	sheetRegular := &window{parent: parent, kind: platform.WindowKindRegular, modality: platform.WindowModalityWindow}
	if !sheetRegular.usesNativeSheet() {
		t.Fatal("Regular window with parent and WindowModalityWindow should use native sheet")
	}
	utilityChild := &window{parent: parent, kind: platform.WindowKindUtility, modality: platform.WindowModalityWindow}
	if utilityChild.usesNativeSheet() {
		t.Fatal("Utility window must not use native sheet")
	}
	modelessChild := &window{parent: parent, kind: platform.WindowKindDialog, modality: platform.WindowModalityNone}
	if modelessChild.usesNativeSheet() {
		t.Fatal("WindowModalityNone must not use native sheet")
	}
	appModalDialog := &window{parent: parent, kind: platform.WindowKindDialog, modality: platform.WindowModalityApplication}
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
	midModal := &window{app: a, parent: grand, hidden: false, kind: platform.WindowKindDialog, modality: platform.WindowModalityWindow, attach: attachSheetActive}
	grand.children = []*window{midModal}
	leaf := &window{app: a, parent: midModal, kind: platform.WindowKindDialog, modality: platform.WindowModalityWindow}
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
	leafUnderNonModal := &window{app: a, parent: midNonModal, kind: platform.WindowKindDialog, modality: platform.WindowModalityWindow}
	midNonModal.children = []*window{leafUnderNonModal}
	if leafUnderNonModal.hasHiddenModalAncestor() || !leafUnderNonModal.canAttachSheetState(false, false) {
		t.Fatalf("visible non-modal parent should anchor child sheet despite hidden root: hasHidden=%v canAttach=%v",
			leafUnderNonModal.hasHiddenModalAncestor(), leafUnderNonModal.canAttachSheetState(false, false))
	}

	// Mixed modality: visible WindowModalityApplication parent also anchors child sheet despite hidden root.
	midAppModal := &window{app: a, parent: grand, hidden: false, kind: platform.WindowKindDialog, modality: platform.WindowModalityApplication}
	leafUnderAppModal := &window{app: a, parent: midAppModal, kind: platform.WindowKindDialog, modality: platform.WindowModalityWindow}
	if leafUnderAppModal.hasHiddenModalAncestor() || !leafUnderAppModal.canAttachSheetState(false, false) {
		t.Fatalf("visible app-modal parent should anchor child sheet despite hidden root: hasHidden=%v canAttach=%v",
			leafUnderAppModal.hasHiddenModalAncestor(), leafUnderAppModal.canAttachSheetState(false, false))
	}

	// Sibling sheet and AppKit attachedSheet guards with positive/negative contrasts.
	sibling := &window{
		app: a, parent: midNonModal,
		kind: platform.WindowKindDialog, modality: platform.WindowModalityWindow,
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
		kind: platform.WindowKindDialog, modality: platform.WindowModalityWindow,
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

	// During shutdown (shuttingDown or !running): delivers cancel synchronously so queue clear cannot drop it.
	for _, tc := range []struct {
		name string
		app  *app
	}{
		{name: "shuttingDown", app: &app{running: false, shuttingDown: true}},
		{name: "stopped", app: &app{running: false, shuttingDown: false}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls int
			tc.app.beginNativeFilePanel(context.Background(), nil, 0, func() objc.ID { return 0 }, nil, nil, func() {
				calls++
			}, nil)
			if calls != 1 {
				t.Fatalf("%s delivered %d synchronous callbacks, want 1", tc.name, calls)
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
