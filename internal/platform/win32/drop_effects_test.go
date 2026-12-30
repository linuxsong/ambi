package win32

import (
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestWin32DropEffectMapping(t *testing.T) {
	mask := dropEffectCopy | dropEffectMove | dropEffectLink
	want := platform.DragCopy | platform.DragMove | platform.DragLink
	if got := winDropEffectsToPlatform(mask); got != want {
		t.Fatalf("winDropEffectsToPlatform(%#x) = %v, want %v", mask, got, want)
	}
	if winDropEffectsToPlatform(0) != platform.DragNone {
		t.Fatal("winDropEffectsToPlatform(0) should be DragNone")
	}

	cases := []struct {
		op, allowed platform.DragOperation
		want        uint32
	}{
		{platform.DragCopy, platform.DragCopy | platform.DragMove, dropEffectCopy},
		{platform.DragCopy | platform.DragMove, platform.DragCopy | platform.DragMove, dropEffectCopy},
		{platform.DragLink | platform.DragMove, platform.DragLink | platform.DragMove, dropEffectLink},
		{platform.DragMove, platform.DragCopy | platform.DragMove, dropEffectMove},
		{platform.DragLink, platform.DragCopy | platform.DragLink, dropEffectLink},
		{platform.DragMove, platform.DragCopy, dropEffectNone},
		{platform.DragCopy, 0, dropEffectNone},
		{platform.DragNone, platform.DragCopy, dropEffectNone},
	}
	for _, tc := range cases {
		if got := platformDragOperationToWinEffect(tc.op, tc.allowed); got != tc.want {
			t.Errorf("platformDragOperationToWinEffect(%v, %v) = %d, want %d", tc.op, tc.allowed, got, tc.want)
		}
	}

	fileCases := []struct {
		op, allowed platform.DragOperation
		want        uint32
	}{
		{platform.DragCopy, platform.DragCopy | platform.DragMove, dropEffectCopy},
		{platform.DragCopy | platform.DragMove, platform.DragMove, dropEffectNone},
		{platform.DragMove, platform.DragMove, dropEffectNone},
		{platform.DragCopy, 0, dropEffectNone},
		{platform.DragNone, platform.DragCopy, dropEffectNone},
	}
	for _, tc := range fileCases {
		if got := platformFileDragOperationToWinEffect(tc.op, tc.allowed); got != tc.want {
			t.Errorf("platformFileDragOperationToWinEffect(%v, %v) = %d, want %d", tc.op, tc.allowed, got, tc.want)
		}
	}

	emptyTextWithFiles := platform.ClipboardData{Text: "", HasText: true, Files: []string{"/a"}}
	if !winDropHasNonFile(emptyTextWithFiles) {
		t.Fatal("winDropHasNonFile must treat HasText=true empty string + Files as non-file-dominant")
	}
	if got := winDropEffectForData(platform.DragMove, platform.DragMove, emptyTextWithFiles); got != dropEffectMove {
		t.Fatalf("winDropEffectForData(Move, Move, HasText+Files) = %d, want %d", got, dropEffectMove)
	}
	pureFiles := platform.ClipboardData{Files: []string{"/a"}}
	if winDropHasNonFile(pureFiles) {
		t.Fatal("winDropHasNonFile returned true for pure files")
	}
	if got := winDropEffectForData(platform.DragMove, platform.DragMove, pureFiles); got != dropEffectNone {
		t.Fatalf("winDropEffectForData(Move, Move, pureFiles) = %d, want %d", got, dropEffectNone)
	}
	if got := winDropEffectForData(platform.DragCopy, platform.DragCopy|platform.DragMove, pureFiles); got != dropEffectCopy {
		t.Fatalf("winDropEffectForData(Copy, Copy|Move, pureFiles) = %d, want %d", got, dropEffectCopy)
	}
	if !winDropHasNonFile(platform.ClipboardData{}) {
		t.Fatal("winDropHasNonFile must return true when Files is empty")
	}

	moveEv := newWinDropMoveEvent(12, 34, platform.ClipboardText, winDropEffectsToPlatform(dropEffectNone))
	if !moveEv.AllowedSet || moveEv.Allowed != platform.DragNone || moveEv.Kind != platform.ExternalDragMove {
		t.Fatalf("newWinDropMoveEvent = %+v, want AllowedSet=true Allowed=DragNone Move", moveEv)
	}
	dropEv := newWinDropEvent(12, 34, platform.ClipboardText|platform.ClipboardFiles, platform.DragMove, emptyTextWithFiles)
	if !dropEv.AllowedSet || dropEv.Allowed != platform.DragMove || dropEv.Kind != platform.ExternalDragDrop || !dropEv.Data.HasText {
		t.Fatalf("newWinDropEvent = %+v, want AllowedSet=true Allowed=DragMove Drop HasText=true", dropEv)
	}
}
