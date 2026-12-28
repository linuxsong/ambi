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
}
