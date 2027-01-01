//go:build darwin && !ios && arm64

package darwin

import (
	"fmt"
	"testing"

	"github.com/ebitengine/purego/objc"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestDisplayCacheLifecycleAndSelfHeal(t *testing.T) {
	var nilApp *app
	nilApp.invalidateDisplayCache()
	noDelegate := &app{}
	noDelegate.observeDisplayChanges()
	noDelegate.unobserveDisplayChanges()
	if noDelegate.screenObserverActive {
		t.Fatal("zero delegate activated display observer")
	}
	if err := loadRuntime(); err != nil {
		t.Fatal(err)
	}
	if nsKeyScreenNumber == 0 {
		t.Fatal("nsKeyScreenNumber was not retained by loadRuntime")
	}
	if cgID, ok := macScreenNumber(0); ok || cgID != 0 {
		t.Fatalf("macScreenNumber(0) = (%d, %v), want (0, false)", cgID, ok)
	}

	d1 := platform.DisplayInfo{
		ID:            "disp-1",
		Primary:       true,
		Bounds:        platform.Rect{X: 0, Y: 0, W: 1440, H: 900},
		HasBounds:     true,
		WorkArea:      platform.Rect{X: 0, Y: 25, W: 1440, H: 875},
		HasWorkArea:   true,
		Scale:         2,
		RefreshRateHz: 120,
	}
	d2 := platform.DisplayInfo{
		ID:            "disp-2",
		Bounds:        platform.Rect{X: 1440, Y: 0, W: 1920, H: 1080},
		HasBounds:     true,
		WorkArea:      platform.Rect{X: 1440, Y: 25, W: 1920, H: 1055},
		HasWorkArea:   true,
		Scale:         1,
		RefreshRateHz: 60,
	}

	enumCalls := 0
	var curDisplays []platform.DisplayInfo
	var curPrimaryH float64
	var curByCGID map[uint32]int

	a := &app{
		enumerateDisplays: func() ([]platform.DisplayInfo, float64, map[uint32]int) {
			enumCalls++
			return curDisplays, curPrimaryH, curByCGID
		},
	}
	curDisplays = []platform.DisplayInfo{d1, d2}
	curPrimaryH = 900
	curByCGID = map[uint32]int{11: 0, 22: 1}

	var err error
	onAnyMain(t, func() {
		// Cold miss on unknown cgID refreshes exactly once (no double refresh).
		displays, ph, idx := a.cachedDisplaysForCGID(999)
		if enumCalls != 1 || len(displays) != 2 || ph != 900 || idx != -1 {
			err = fmt.Errorf("cold unknown miss: enum=%d len=%d ph=%v idx=%d", enumCalls, len(displays), ph, idx)
			return
		}

		// Warm hit does not re-enumerate.
		displays, ph, idx = a.cachedDisplaysForCGID(22)
		if enumCalls != 1 || len(displays) != 2 || ph != 900 || idx != 1 {
			err = fmt.Errorf("warm hit: enum=%d len=%d ph=%v idx=%d", enumCalls, len(displays), ph, idx)
			return
		}
		if id := a.cachedDisplayIDForCGID(11); id != "disp-1" || enumCalls != 1 {
			err = fmt.Errorf("cachedDisplayIDForCGID(11) = %q enum=%d", id, enumCalls)
			return
		}

		// Non-zero cgID miss on valid cache triggers one self-heal refresh.
		curByCGID = map[uint32]int{11: 0, 22: 1, 33: 1}
		_, _, idx = a.cachedDisplaysForCGID(33)
		if enumCalls != 2 || idx != 1 {
			err = fmt.Errorf("self-heal hit: enum=%d idx=%d, want (2, 1)", enumCalls, idx)
			return
		}

		// Persistent miss falls back to macScreenUUID(cgID) after a single refresh.
		if got := a.cachedDisplayIDForCGID(777); got != macScreenUUID(777) || enumCalls != 3 {
			err = fmt.Errorf("persistent miss fallback = %q enum=%d", got, enumCalls)
			return
		}

		// Displays() refreshes and returns a defensive clone.
		cloned := a.Displays()
		if enumCalls != 4 || len(cloned) != 2 {
			err = fmt.Errorf("Displays() enum=%d len=%d", enumCalls, len(cloned))
			return
		}
		cloned[0].ID = "mutated"
		if a.displayCache.displays[0].ID != "disp-1" {
			err = fmt.Errorf("Displays() clone mutated cache: %q", a.displayCache.displays[0].ID)
			return
		}

		// WatchDisplays(nil) clears callback without disabling cache invalidation.
		watched := 0
		a.WatchDisplays(func() { watched++ })
		a.WatchDisplays(nil)
		a.handleScreenParametersChanged()
		if watched != 0 || a.displayCache.valid || a.displayCache.displays != nil || a.displayCache.byCGID != nil || a.displayCache.primaryH != 0 {
			err = fmt.Errorf("invalidation after WatchDisplays(nil) failed: watched=%d cache=%+v", watched, a.displayCache)
			return
		}

		// Failed/empty refresh atomically clears all cache fields.
		_, _, _ = a.cachedDisplaysForCGID(11)
		if !a.displayCache.valid {
			err = fmt.Errorf("expected valid cache before failure test")
			return
		}
		curDisplays = nil
		curPrimaryH = 0
		curByCGID = nil
		if got := a.Displays(); got != nil || a.displayCache.valid || a.displayCache.displays != nil || a.displayCache.byCGID != nil || a.displayCache.primaryH != 0 {
			err = fmt.Errorf("empty refresh did not clear cache: got=%v cache=%+v", got, a.displayCache)
			return
		}

		// minimalTeardownOnFatal clears cache purely in Go.
		curDisplays = []platform.DisplayInfo{d1}
		curPrimaryH = 900
		curByCGID = map[uint32]int{11: 0}
		_, _, _ = a.cachedDisplaysForCGID(11)
		a.delegate = objc.ID(1)
		a.screenObserverActive = true
		a.minimalTeardownOnFatal()
		if a.displayCache.valid || a.displayCache.displays != nil || a.displayCache.byCGID != nil || a.displayCache.primaryH != 0 {
			err = fmt.Errorf("minimalTeardownOnFatal left dirty cache: %+v", a.displayCache)
			return
		}
		if !a.screenObserverActive {
			err = fmt.Errorf("minimalTeardownOnFatal mutated display observer state")
			return
		}
		a.delegate = 0
		a.screenObserverActive = false

		// Build index strictly after NormalizeDisplays removes duplicates.
		raw := []platform.DisplayInfo{d1, d1, d2}
		norm := platform.NormalizeDisplays(raw)
		idToCGID := map[string]uint32{"disp-1": 11, "disp-2": 22}
		idxMap := buildDisplayCGIDIndex(norm, idToCGID)
		if len(idxMap) != 2 || idxMap[11] != 0 || idxMap[22] != 1 {
			err = fmt.Errorf("buildDisplayCGIDIndex = %+v", idxMap)
			return
		}

		// Nil app fallback uses live query safely.
		wNoApp := &window{}
		if got, _, _ := wNoApp.displaysForScreen(0); len(got) == 0 {
			err = fmt.Errorf("nil-app displaysForScreen(0) returned empty")
			return
		}
		if got := wNoApp.displayIDForScreen(0); got != "" {
			err = fmt.Errorf("displayIDForScreen(0) = %q, want empty", got)
		}
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestDisplayCacheShutdownClearsAfterWindowClose(t *testing.T) {
	if err := loadRuntime(); err != nil {
		t.Fatal(err)
	}
	var err error
	onAnyMain(t, func() {
		withPool(func() {
			if err = registerClasses(); err != nil {
				return
			}
			enumCalls := 0
			d := platform.DisplayInfo{
				ID:          "disp-shutdown",
				Primary:     true,
				Bounds:      platform.Rect{X: 0, Y: 0, W: 1280, H: 800},
				HasBounds:   true,
				WorkArea:    platform.Rect{X: 0, Y: 25, W: 1280, H: 775},
				HasWorkArea: true,
				Scale:       2,
			}
			a := &app{
				enumerateDisplays: func() ([]platform.DisplayInfo, float64, map[uint32]int) {
					enumCalls++
					return []platform.DisplayInfo{d}, 800, map[uint32]int{1: 0}
				},
			}
			a.delegate = send(objc.ID(clsAppDelegate), "new")
			a.observeDisplayChanges()
			a.observeDisplayChanges()
			if !a.screenObserverActive {
				err = fmt.Errorf("observeDisplayChanges did not register observers")
				return
			}
			defer a.unobserveDisplayChanges()
			rect := nsRect{Size: nsSize{W: 320, H: 240}}
			nsWin := send(send(class("NSWindow"), "alloc"), "initWithContentRect:styleMask:backing:defer:",
				rect, uint64(styleTitled|styleClosable), uint64(backingBuffered), false)
			if nsWin == 0 {
				err = fmt.Errorf("NSWindow creation failed")
				return
			}
			send(nsWin, "setReleasedWhenClosed:", false)
			view := send(send(objc.ID(clsView), "alloc"), "initWithFrame:", rect)
			delegate := send(objc.ID(clsWindowDelegate), "new")
			send(nsWin, "setContentView:", view)
			w := &window{
				app:      a,
				h:        &recorder{},
				nsWindow: nsWin,
				view:     view,
				delegate: delegate,
				ready:    true,
				phase:    phaseIdle,
			}
			delegateWindows[delegate] = w
			viewWindows[view] = w
			a.trackWindow(w)

			// shutdown() closes w (which calls refreshPlacement() and would populate displayCache),
			// then clears displayCache after FlushPendingDestroys, share drain, and pendingReleases.
			a.shutdown()
			if enumCalls == 0 {
				err = fmt.Errorf("expected window close refreshPlacement to enumerate displays")
				return
			}
			if !w.hasPlacement {
				err = fmt.Errorf("expected window placement to be captured during close")
				return
			}
			if a.displayCache.valid || a.displayCache.displays != nil || a.displayCache.byCGID != nil || a.displayCache.primaryH != 0 {
				err = fmt.Errorf("shutdown left populated displayCache: %+v", a.displayCache)
				return
			}
			if a.screenObserverActive {
				err = fmt.Errorf("shutdown left display observers registered")
				return
			}
			a.unobserveDisplayChanges()
			if w.Placement() == "" {
				err = fmt.Errorf("Placement() returned empty for valid macSavedPlacement")
				return
			}

			// Mirror the supported second Run preamble and prove both notification
			// names reach WatchDisplays after re-registration.
			a.shuttingDown = false
			a.prepareOutboundForRun()
			a.observeDisplayChanges()
			a.running = true
			if !a.screenObserverActive {
				err = fmt.Errorf("second run did not re-register display observers")
				return
			}
			watched := 0
			a.WatchDisplays(func() { watched++ })
			previousApp := theApp
			// A process singleton left by an earlier test keeps its delegate on the
			// global NSNotificationCenter; both delegates forward to the global
			// theApp, so pause the previous observers to count exactly one delivery.
			restorePrevious := previousApp != nil && previousApp != a && previousApp.screenObserverActive
			if restorePrevious {
				previousApp.unobserveDisplayChanges()
			}
			theApp = a
			defer func() {
				a.WatchDisplays(nil)
				a.running = false
				a.unobserveDisplayChanges()
				theApp = previousApp
				if restorePrevious {
					previousApp.observeDisplayChanges()
				}
			}()
			for i, name := range []string{
				"NSApplicationDidChangeScreenParametersNotification",
				"NSScreenColorSpaceDidChangeNotification",
			} {
				a.displayCache = displaySnapshot{valid: true}
				nc := send(class("NSNotificationCenter"), "defaultCenter")
				send(nc, "postNotificationName:object:", nsString(name), objc.ID(0))
				a.drainPostedBatch(func() {})
				if a.displayCache.valid || watched != i+1 {
					err = fmt.Errorf("second run %s: cacheValid=%v watched=%d, want false/%d", name, a.displayCache.valid, watched, i+1)
					return
				}
			}
		})
	})
	if err != nil {
		t.Fatal(err)
	}
}
