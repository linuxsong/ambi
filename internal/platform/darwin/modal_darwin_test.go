//go:build darwin && !ios && arm64

package darwin

import (
	"context"
	"sync/atomic"
	"testing"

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
	mid := &window{app: a, parent: grand, hidden: false}
	grand.children = []*window{mid}
	leaf := &window{app: a, parent: mid, kind: platform.WindowKindDialog, modality: platform.WindowModalityWindow}
	mid.children = []*window{leaf}

	if !leaf.hasHiddenAncestor() {
		t.Fatal("expected leaf under hidden grandparent to detect hidden ancestor")
	}
	if leaf.canAttachSheetNow() {
		t.Fatal("sheet with hidden ancestor must not attach")
	}

	grand.hidden = false
	if leaf.hasHiddenAncestor() {
		t.Fatal("expected hidden ancestor to clear when grandparent unhides")
	}

	sibling := &window{
		app: a, parent: mid,
		kind: platform.WindowKindDialog, modality: platform.WindowModalityWindow,
		attach: attachSheetActive,
	}
	mid.children = append(mid.children, sibling)
	if !mid.hasBusyChildSheet(leaf) {
		t.Fatal("parent with active sibling sheet must report busy")
	}
	sibling.attach = attachSheetEnding
	if !mid.hasBusyChildSheet(leaf) {
		t.Fatal("parent with ending sibling sheet must remain busy until ending completes")
	}
	sibling.attach = attachNone
	if mid.hasBusyChildSheet(leaf) {
		t.Fatal("parent should clear busy once sibling completes dismissal")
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
