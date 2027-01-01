//go:build darwin && !ios && arm64

package darwin

import (
	"math"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ebitengine/purego/objc"
	"github.com/linuxsong/ambi/internal/platform"
)

func TestGUIDisplayDarwin(t *testing.T) {
	requireGUI(t)

	var displays []platform.DisplayInfo
	var legacy []screenInfo
	var legacyPrimaryH, primaryH float64
	onMain(t, func() {
		displays = gui.Displays()
		_, primaryH, _ = queryMacDisplays(0)
		legacy, legacyPrimaryH = queryAppKitScreens()
	})
	if len(displays) == 0 {
		t.Fatal("Displays() returned empty list on active macOS session")
	}
	if len(legacy) != len(displays) || legacyPrimaryH != primaryH {
		t.Fatalf("queryAppKitScreens mismatch: len=%d/%d primaryH=%v/%v", len(legacy), len(displays), legacyPrimaryH, primaryH)
	}
	seen := make(map[string]struct{}, len(displays))
	primaryCount := 0
	for i, d := range displays {
		if d.ID == "" {
			t.Fatalf("display[%d] has empty ID: %+v", i, d)
		}
		if _, dup := seen[d.ID]; dup {
			t.Fatalf("duplicate display ID %q in %+v", d.ID, displays)
		}
		seen[d.ID] = struct{}{}
		if d.Primary {
			primaryCount++
		}
		if !d.HasBounds || d.Bounds.Empty() || !d.HasWorkArea || d.WorkArea.Empty() {
			t.Fatalf("display[%d] invalid geometry: %+v", i, d)
		}
		if d.Scale <= 0 {
			t.Fatalf("display[%d] invalid scale: %+v", i, d)
		}
		if d.HDRHeadroom < 1 || math.IsNaN(float64(d.HDRHeadroom)) || math.IsInf(float64(d.HDRHeadroom), 0) {
			t.Fatalf("display[%d] invalid HDR headroom: %+v", i, d)
		}
		if d.ColorGamut > platform.ColorGamutRec2020 {
			t.Fatalf("display[%d] invalid color gamut: %+v", i, d)
		}
		if d.SDRWhiteNits != 0 {
			t.Fatalf("display[%d] reported SDR white nits without a platform source: %+v", i, d)
		}
		if legacy[i].frame != d.Bounds || legacy[i].visible != d.WorkArea {
			t.Fatalf("queryAppKitScreens[%d] diverged from Displays(): %+v vs %+v", i, legacy[i], d)
		}
	}
	if primaryCount != 1 {
		t.Fatalf("primaryCount = %d, want 1 in %+v", primaryCount, displays)
	}

	// Verify both display notifications invalidate the cache and deliver
	// WatchDisplays on the main thread; WatchDisplays(nil) is idempotent.
	var calls atomic.Int32
	t.Cleanup(func() {
		onMain(t, func() {
			gui.WatchDisplays(nil)
			gui.WatchDisplays(nil)
		})
	})
	onMain(t, func() {
		gui.WatchDisplays(func() {
			if !isMainThread() {
				panic("WatchDisplays reported off the main thread")
			}
			calls.Add(1)
		})
	})
	for i, name := range []string{
		"NSApplicationDidChangeScreenParametersNotification",
		"NSScreenColorSpaceDidChangeNotification",
	} {
		onMain(t, func() {
			gui.displayCache = displaySnapshot{valid: true}
			nc := send(class("NSNotificationCenter"), "defaultCenter")
			send(nc, "postNotificationName:object:", nsString(name), objc.ID(0))
			if gui.displayCache.valid {
				mainFatalf("%s did not invalidate display cache", name)
			}
		})
		wantCalls := int32(i + 1)
		waitFor(t, "WatchDisplays "+name, 5*time.Second, func() bool {
			return calls.Load() >= wantCalls
		})
	}

	// Hidden window creation and close ownership checks (never uses visible-only assertions).
	var win platform.Window
	var idBeforeClose string
	var idAfterClose string
	onMain(t, func() {
		var err error
		win, err = gui.NewWindow(platform.WindowOptions{
			Title:  "display-test",
			Width:  320,
			Height: 240,
			Hidden: true,
		}, &darwinLifecycleStubHandler{})
		if err != nil {
			mainFatalf("NewWindow failed: %v", err)
		}
		idBeforeClose = win.(platform.WindowDisplay).DisplayID()
		win.Close()
		idAfterClose = win.(platform.WindowDisplay).DisplayID()
	})
	if idBeforeClose != "" {
		if _, ok := seen[idBeforeClose]; !ok {
			t.Fatalf("hidden window DisplayID() = %q not present in Displays() %v", idBeforeClose, seen)
		}
	}
	if idAfterClose != "" {
		t.Fatalf("closed window DisplayID() = %q, want empty", idAfterClose)
	}
}
