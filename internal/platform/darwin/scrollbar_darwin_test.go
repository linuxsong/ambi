//go:build darwin && !ios && arm64

package darwin

import (
	"sync/atomic"
	"testing"
	"time"

	"github.com/ebitengine/purego/objc"
	"github.com/linuxsong/ambi/internal/platform"
)

func TestScrollerStylePreference(t *testing.T) {
	for _, tc := range []struct {
		style int64
		want  platform.ScrollbarPreference
	}{
		{0, platform.ScrollbarAlways},
		{1, platform.ScrollbarAutoHide},
		{-1, platform.ScrollbarAlways},
		{2, platform.ScrollbarAlways},
	} {
		if got := scrollerStylePreference(tc.style); got != tc.want {
			t.Errorf("scroller style %d: %v, want %v", tc.style, got, tc.want)
		}
	}
}

func TestGUIScrollbarPreferenceNotification(t *testing.T) {
	requireGUI(t)
	var calls atomic.Int32
	callback := func() {
		if !isMainThread() {
			t.Error("scrollbar setting notification ran off the main thread")
		}
		calls.Add(1)
	}
	post := func() {
		center := send(class("NSNotificationCenter"), "defaultCenter")
		send(center, "postNotificationName:object:", nsPreferredScrollerStyleDidChange, objc.ID(0))
	}
	onMain(t, func() {
		gui.WatchScrollbarPreference(callback)
		gui.WatchScrollbarPreference(callback)
		post()
		if calls.Load() != 0 {
			t.Error("reported preference from inside AppKit's notification")
		}
	})
	defer onMain(t, func() { gui.WatchScrollbarPreference(nil) })
	waitFor(t, "scrollbar setting notification", 5*time.Second, func() bool { return calls.Load() >= 1 })
	onMain(t, func() {
		gui.WatchScrollbarPreference(nil)
		post()
	})
	onMain(t, func() {
		if got := calls.Load(); got != 1 {
			t.Errorf("change handler called %d times; want once", got)
		}
		t.Logf("preferred scrollbar style on this display: %v", gui.ScrollbarPreference())
	})
}
