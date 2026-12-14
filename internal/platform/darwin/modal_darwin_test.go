//go:build darwin && !ios && arm64

package darwin

import (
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
