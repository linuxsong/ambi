//go:build windows

package win32

import (
	"errors"
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestUIALandmarkLocaleWindowsSeamAndBridgeRefresh(t *testing.T) {
	origPreferred := uiaPreferredUILanguagesFn
	origFallback := uiaUserDefaultLocaleFn
	t.Cleanup(func() {
		uiaPreferredUILanguagesFn = origPreferred
		uiaUserDefaultLocaleFn = origFallback
	})

	t.Run("resolve_current_landmarks_uses_preferred_and_falls_back_when_empty_or_error", func(t *testing.T) {
		uiaPreferredUILanguagesFn = func() ([]string, error) { return []string{"ja-JP", "en-US"}, nil }
		uiaUserDefaultLocaleFn = func() string { return "de-DE" }
		if got := resolveCurrentUIALandmarks(); got != uiaLandmarkTable["ja"] {
			t.Fatalf("preferred ja-JP = %+v, want ja", got)
		}

		uiaPreferredUILanguagesFn = func() ([]string, error) { return nil, errors.New("unavailable") }
		if got := resolveCurrentUIALandmarks(); got != uiaLandmarkTable["de"] {
			t.Fatalf("error fallback de-DE = %+v, want de", got)
		}

		uiaPreferredUILanguagesFn = func() ([]string, error) { return []string{"", " "}, nil }
		uiaUserDefaultLocaleFn = func() string { return "zh-TW" }
		if got := resolveCurrentUIALandmarks(); got != uiaLandmarkTable["zh-hant"] {
			t.Fatalf("blank preferred fallback zh-TW = %+v, want zh-hant", got)
		}

		uiaUserDefaultLocaleFn = func() string { return "" }
		if got := resolveCurrentUIALandmarks(); got != uiaDefaultLandmarks {
			t.Fatalf("empty fallback = %+v, want en", got)
		}
	})

	t.Run("bridge_initializes_and_refreshes_landmarks_on_locale_change", func(t *testing.T) {
		uiaPreferredUILanguagesFn = func() ([]string, error) { return []string{"en-US"}, nil }
		uiaUserDefaultLocaleFn = func() string { return "" }

		posts := 0
		p := &plat{
			postAX: func() bool {
				posts++
				return true
			},
		}
		wActive := &window{p: p, dpi: 96, ready: true, width: 640, height: 480}
		bActive := newUIABridge(wActive)
		wActive.ax = &accessKitWindow{adapter: bActive}
		if bActive.tree.landmarks != uiaDefaultLandmarks {
			t.Fatalf("initial active bridge landmarks = %+v, want en", bActive.tree.landmarks)
		}

		wInactive := &window{p: p, dpi: 96, ready: true, width: 640, height: 480}
		bInactive := newUIABridge(wInactive)
		wInactive.ax = &accessKitWindow{adapter: bInactive}

		wNoLandmark := &window{p: p, dpi: 96, ready: true, width: 640, height: 480}
		bNoLandmark := newUIABridge(wNoLandmark)
		wNoLandmark.ax = &accessKitWindow{adapter: bNoLandmark}

		p.order = []*window{wActive, wInactive, wNoLandmark}

		rootWithCustom := &platform.AXNode{
			ID: "win", Role: "window", W: 640, H: 480, Checked: -1,
			Children: []*platform.AXNode{
				{ID: "ban", Role: "banner", W: 100, H: 40, Checked: -1},
				{ID: "nav", Role: "navigation", W: 100, H: 40, Checked: -1},
			},
		}
		bActive.state = uiaBridgeActive
		bActive.setRootWithSeq(rootWithCustom, 1)
		bActive.Update()
		bActive.eventQueue = bActive.eventQueue[:0]

		bNoLandmark.state = uiaBridgeActive
		bNoLandmark.setRootWithSeq(&platform.AXNode{
			ID: "win2", Role: "window", W: 640, H: 480, Checked: -1,
			Children: []*platform.AXNode{{ID: "btn", Role: "button", Label: "OK", W: 80, H: 30, Checked: -1}},
		}, 1)
		bNoLandmark.Update()
		bNoLandmark.eventQueue = bNoLandmark.eventQueue[:0]

		// Simulate WM_SETTINGCHANGE("intl") switching UI language to zh-CN.
		uiaPreferredUILanguagesFn = func() ([]string, error) { return []string{"zh-CN"}, nil }
		p.refreshAccessibilityLandmarks()

		zh := uiaLandmarkTable["zh-hans"]
		if bActive.tree.landmarks != zh || bInactive.tree.landmarks != zh || bNoLandmark.tree.landmarks != zh {
			t.Fatalf("landmarks after refresh: active=%+v inactive=%+v noLandmark=%+v, want zh-hans",
				bActive.tree.landmarks, bInactive.tree.landmarks, bNoLandmark.tree.landmarks)
		}
		if !bActive.rootDirty || !wActive.ax.updateNeeded || posts != 1 {
			t.Fatalf("active bridge refresh scheduling: rootDirty=%v updateNeeded=%v posts=%d, want (true, true, 1)",
				bActive.rootDirty, wActive.ax.updateNeeded, posts)
		}
		if bInactive.rootDirty || wInactive.ax.updateNeeded {
			t.Fatalf("inactive bridge must not schedule flush: rootDirty=%v updateNeeded=%v",
				bInactive.rootDirty, wInactive.ax.updateNeeded)
		}
		if bNoLandmark.rootDirty || wNoLandmark.ax.updateNeeded {
			t.Fatalf("active bridge without custom landmarks must not mark rootDirty: rootDirty=%v updateNeeded=%v",
				bNoLandmark.rootDirty, wNoLandmark.ax.updateNeeded)
		}

		bActive.Update()
		if len(bActive.eventQueue) != 1 ||
			bActive.eventQueue[0].kind != uiaEventProperty ||
			bActive.eventQueue[0].propID != uiaPropLocalizedLandmarkType ||
			bActive.eventQueue[0].sender.key.id != "ban" ||
			bActive.eventQueue[0].oldVal != uiaBSTRProp("banner") ||
			bActive.eventQueue[0].newVal != uiaBSTRProp("横幅") {
			t.Fatalf("active bridge eventQueue after locale refresh = %+v", bActive.eventQueue)
		}

		// Pending staged root must not be clobbered by locale refresh.
		bActive.eventQueue = bActive.eventQueue[:0]
		pendingRoot := &platform.AXNode{
			ID: "win", Role: "window", W: 640, H: 480, Checked: -1,
			Children: []*platform.AXNode{{ID: "ban", Role: "banner", Label: "New", W: 100, H: 40, Checked: -1}},
		}
		bActive.setRootWithSeq(pendingRoot, bActive.stagedSeq+1)
		uiaPreferredUILanguagesFn = func() ([]string, error) { return []string{"ko-KR"}, nil }
		p.refreshAccessibilityLandmarks()
		if bActive.stagedRoot != pendingRoot || bActive.tree.landmarks != uiaLandmarkTable["ko"] {
			t.Fatalf("locale refresh clobbered pending stagedRoot or failed to update landmarks")
		}
		// Repeating same locale is a no-op.
		if bActive.refreshLandmarks(uiaLandmarkTable["ko"]) {
			t.Fatal("repeating identical landmarks returned true, want false")
		}
		// Closed bridge ignores refresh safely.
		bActive.state = uiaBridgeClosed
		if bActive.refreshLandmarks(uiaDefaultLandmarks) {
			t.Fatal("closed bridge refresh returned true, want false")
		}
	})
}
