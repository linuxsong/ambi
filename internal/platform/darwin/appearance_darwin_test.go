//go:build darwin && !ios && arm64

package darwin

import (
	"math"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ebitengine/purego/objc"

	"github.com/linuxsong/ambi/internal/platform"
)

// TestGUIAppearance compares DarkAppearance with the user's setting and
// checks the change notification by overriding NSApp.appearance, which
// changes NSApp.effectiveAppearance like a system switch does without
// touching the user's preference.
func TestGUIAppearance(t *testing.T) {
	requireGUI(t)
	var calls atomic.Int32
	var system bool
	onMain(t, func() {
		system = gui.DarkAppearance()
		gui.WatchAppearance(func() {
			if !isMainThread() {
				panic("appearance change reported off the main thread")
			}
			calls.Add(1)
		})
	})
	out, _ := exec.Command("defaults", "read", "-g", "AppleInterfaceStyle").Output()
	if want := strings.TrimSpace(string(out)) == "Dark"; system != want {
		t.Errorf("DarkAppearance = %v, AppleInterfaceStyle = %q", system, strings.TrimSpace(string(out)))
	}
	t.Logf("system appearance dark: %v", system)

	force := func(name objc.ID) {
		onMain(t, func() {
			var ap objc.ID
			if name != 0 {
				ap = send(class("NSAppearance"), "appearanceNamed:", name)
			}
			send(gui.nsApp, "setAppearance:", ap)
		})
	}
	defer onMain(t, func() {
		send(gui.nsApp, "setAppearance:", objc.ID(0))
		gui.WatchAppearance(nil)
	})
	check := func(what string, wantCalls int32, wantDark bool) {
		t.Helper()
		waitFor(t, what, 5*time.Second, func() bool { return calls.Load() >= wantCalls })
		var dark bool
		onMain(t, func() { dark = gui.DarkAppearance() })
		if dark != wantDark {
			t.Errorf("%s: DarkAppearance = %v", what, dark)
		}
	}
	if system {
		force(nsAppearanceNameAqua)
	} else {
		force(nsAppearanceNameDarkAqua)
	}
	check("change to the other appearance", 1, !system)
	force(0)
	check("change back to the system appearance", 2, system)
}

// TestGUIWindowAppearance also covers Increase Contrast when run with it on:
// the close button checks fail if the title bar keeps NSApp's appearance.
func TestGUIWindowAppearance(t *testing.T) {
	requireVisibleGUI(t)
	var calls atomic.Int32
	onMain(t, func() {
		workspace := send(class("NSWorkspace"), "sharedWorkspace")
		t.Logf("Increase Contrast enabled: %v", sendBool(workspace, "accessibilityDisplayShouldIncreaseContrast"))
		send(gui.nsApp, "setAppearance:", send(class("NSAppearance"), "appearanceNamed:", nsAppearanceNameDarkAqua))
	})
	// The app may already be observing from another test. Let the posted
	// notification from setup drain before installing this test's callback.
	onMain(t, func() {
		gui.WatchAppearance(func() { calls.Add(1) })
	})
	t.Cleanup(func() {
		onMain(t, func() {
			gui.WatchAppearance(nil)
			send(gui.nsApp, "setAppearance:", objc.ID(0))
		})
	})

	check := func(w *window, want objc.ID) {
		t.Helper()
		checkAppearanceMatch(t, "window", w.nsWindow, want)
		checkAppearanceMatch(t, "close button", send(w.nsWindow, "standardWindowButton:", uint64(0)), want)
	}
	for _, hidden := range []bool{true, false} {
		var w *window
		onMain(t, func() {
			pw, err := gui.NewWindow(platform.WindowOptions{
				Title: "ambi window appearance", Width: 320, Height: 240, Hidden: hidden,
				Appearance: platform.WindowAppearanceLight,
			}, &recorder{})
			if err != nil {
				panic(err)
			}
			w = pw.(*window)
			check(w, nsAppearanceNameAqua)
			if !gui.DarkAppearance() {
				t.Error("a light window overrode the dark system appearance")
			}
			if sendBool(w.nsWindow, "isVisible") == hidden {
				t.Errorf("unexpected visibility for Hidden=%v", hidden)
			}
		})
		t.Cleanup(func() { onMain(t, w.Close) })
		if hidden {
			onMain(t, func() {
				w.Activate()
				check(w, nsAppearanceNameAqua)
			})
		}
	}
	w := openWindow(t, platform.WindowOptions{Title: "ambi follow appearance", Width: 320, Height: 240}, &recorder{})
	if got := calls.Load(); got != 0 {
		t.Errorf("creating light windows changed the WatchAppearance count to %d", got)
	}
	onMain(t, func() {
		send(gui.nsApp, "setAppearance:", send(class("NSAppearance"), "appearanceNamed:", nsAppearanceNameAqua))
	})
	waitFor(t, "system changed to Aqua", 5*time.Second, func() bool { return calls.Load() > 0 })
	before := calls.Load()
	waitForButton := func(want objc.ID) {
		t.Helper()
		waitFor(t, "AppKit to update the visible close button", 2*time.Second, func() bool {
			var matched bool
			onMain(t, func() {
				button := send(w.nsWindow, "standardWindowButton:", uint64(0))
				matched = sendBool(appearanceMatch(button), "isEqualToString:", want)
			})
			return matched
		})
	}
	onMain(t, func() {
		w.SetAppearance(platform.WindowAppearanceDark)
		checkAppearanceMatch(t, "window", w.nsWindow, nsAppearanceNameDarkAqua)
		if gui.DarkAppearance() {
			t.Error("a dark window overrode the light system appearance")
		}
	})
	waitForButton(nsAppearanceNameDarkAqua)
	onMain(t, func() {
		w.SetAppearance(platform.WindowAppearanceSystem)
		checkAppearanceMatch(t, "window", w.nsWindow, nsAppearanceNameAqua)
	})
	waitForButton(nsAppearanceNameAqua)
	onMain(t, func() {
		if got := calls.Load(); got != before {
			t.Errorf("setting a window appearance changed the WatchAppearance count from %d to %d", before, got)
		}
		send(gui.nsApp, "setAppearance:", send(class("NSAppearance"), "appearanceNamed:", nsAppearanceNameDarkAqua))
	})
	waitFor(t, "system changed to Dark Aqua", 5*time.Second, func() bool { return calls.Load() > before })
	onMain(t, func() { checkAppearanceMatch(t, "window", w.nsWindow, nsAppearanceNameDarkAqua) })
	waitForButton(nsAppearanceNameDarkAqua)
}

func checkAppearanceMatch(t *testing.T, label string, view, want objc.ID) {
	t.Helper()
	got := appearanceMatch(view)
	if !sendBool(got, "isEqualToString:", want) {
		t.Errorf("%s appearance = %q, want %q", label, goString(got), goString(want))
	}
}

func appearanceMatch(view objc.ID) objc.ID {
	contrastAqua := nsString("NSAppearanceNameAccessibilityHighContrastAqua")
	contrastDarkAqua := nsString("NSAppearanceNameAccessibilityHighContrastDarkAqua")
	names := send(class("NSMutableArray"), "array")
	send(names, "addObject:", nsAppearanceNameAqua)
	send(names, "addObject:", nsAppearanceNameDarkAqua)
	send(names, "addObject:", contrastAqua)
	send(names, "addObject:", contrastDarkAqua)
	effective := send(view, "effectiveAppearance")
	match := send(effective, "bestMatchFromAppearancesWithNames:", names)
	if sendBool(match, "isEqualToString:", contrastAqua) {
		return nsAppearanceNameAqua
	}
	if sendBool(match, "isEqualToString:", contrastDarkAqua) {
		return nsAppearanceNameDarkAqua
	}
	return match
}

func TestGUIFilePanelAppearance(t *testing.T) {
	requireGUI(t)
	onMain(t, func() {
		for _, panel := range []objc.ID{send(class("NSOpenPanel"), "openPanel"), send(class("NSSavePanel"), "savePanel")} {
			if panel == 0 {
				t.Error("could not create file panel")
				continue
			}
			setWindowAppearance(panel, platform.WindowAppearanceLight)
			checkAppearanceMatch(t, "light file panel", panel, nsAppearanceNameAqua)
			setWindowAppearance(panel, platform.WindowAppearanceDark)
			checkAppearanceMatch(t, "dark file panel", panel, nsAppearanceNameDarkAqua)
			setWindowAppearance(panel, platform.WindowAppearanceSystem)
			if send(panel, "appearance") != 0 {
				t.Error("file panel retained an appearance override")
			}
		}
	})
}

func TestDarwinSystemPreferences(t *testing.T) {
	requireGUI(t)
	var snap platform.SystemPreferencesSnapshot
	var calls atomic.Int32
	onMain(t, func() {
		snap = gui.SystemPreferences()
		gui.WatchSystemPreferences(func() {
			if !isMainThread() {
				panic("WatchSystemPreferences reported off the main thread")
			}
			calls.Add(1)
		})
	})
	t.Cleanup(func() {
		onMain(t, func() {
			gui.WatchSystemPreferences(nil)
			send(gui.nsApp, "setAppearance:", objc.ID(0))
		})
	})
	if snap.TextScale != 1.0 || snap.DragThreshold != 4.0 || snap.DoubleClickInterval <= 0 || !snap.HasFullKeyboard || !snap.HasAccent {
		t.Fatalf("darwin SystemPreferences unexpected baseline: %+v", snap)
	}
	t.Logf("darwin SystemPreferences: dark=%v accent=%v fka=%v hc=%v rt=%v motion=%v voiceOver=%v dbl=%v blink=%v",
		snap.Dark, snap.AccentRGBA, snap.FullKeyboardAccess, snap.HighContrast,
		snap.ReducedTransparency, snap.MotionMode, snap.ScreenReaderActive,
		snap.DoubleClickInterval, snap.CaretBlinkInterval)

	onMain(t, func() {
		target := nsAppearanceNameDarkAqua
		if snap.Dark {
			target = nsAppearanceNameAqua
		}
		send(gui.nsApp, "setAppearance:", send(class("NSAppearance"), "appearanceNamed:", target))
	})
	waitFor(t, "WatchSystemPreferences appearance callback", 5*time.Second, func() bool {
		return calls.Load() >= 1
	})
	var next platform.SystemPreferencesSnapshot
	onMain(t, func() { next = gui.SystemPreferences() })
	if next.Dark == snap.Dark {
		t.Fatalf("SystemPreferences().Dark did not flip after appearance switch: %v -> %v", snap.Dark, next.Dark)
	}
}

func TestDarwinCaretBlinkRules(t *testing.T) {
	if got := darwinCaretBlinkInterval(false, 0, false, 0); got != 560*time.Millisecond {
		t.Fatalf("unset blink period = %v, want 560ms", got)
	}
	if got := darwinCaretBlinkInterval(true, 10000, false, 0); got != 0 {
		t.Fatalf("huge On period = %v, want 0 (steady)", got)
	}
	if got := darwinCaretBlinkInterval(true, 600000, true, 560); got != 0 {
		t.Fatalf("huge On with Off = %v, want 0 (steady)", got)
	}
	if got := darwinCaretBlinkInterval(true, 560, true, 0); got != 0 {
		t.Fatalf("Off=0 = %v, want 0 (steady)", got)
	}
	if got := darwinCaretBlinkInterval(true, 400, true, 600); got != 500*time.Millisecond {
		t.Fatalf("On=400 Off=600 = %v, want 500ms", got)
	}
	if got := darwinCaretBlinkInterval(true, 440, false, 0); got != 500*time.Millisecond {
		t.Fatalf("On=440 only = %v, want 500ms", got)
	}
	if got := darwinCaretBlinkInterval(false, 0, true, 440); got != 500*time.Millisecond {
		t.Fatalf("Off=440 only = %v, want 500ms", got)
	}
}

func TestDarwinAppearanceDefaultsTypeGuardAndCurrentRetention(t *testing.T) {
	if err := loadRuntime(); err != nil {
		t.Fatal(err)
	}
	onAnyMain(t, func() {
		withPool(func() {
			numCls := class("NSNumber")
			arr := send(class("NSArray"), "array")
			dict := send(class("NSDictionary"), "dictionary")
			date := send(class("NSDate"), "date")
			dataObj := send(class("NSData"), "data")
			decNaN := send(class("NSDecimalNumber"), "notANumber")
			for _, tc := range []struct {
				name   string
				obj    objc.ID
				want   float64
				wantOK bool
			}{
				{"nil", 0, 0, false},
				{"number-int", send(numCls, "numberWithInt:", 400), 400, true},
				{"number-float", send(numCls, "numberWithDouble:", 560.5), 560.5, true},
				{"number-zero", send(numCls, "numberWithDouble:", 0), 0, true},
				{"number-nan", send(numCls, "numberWithDouble:", math.NaN()), 0, false},
				{"number-pos-inf", send(numCls, "numberWithDouble:", math.Inf(1)), 0, false},
				{"number-neg-inf", send(numCls, "numberWithDouble:", math.Inf(-1)), 0, false},
				{"decimal-nan", decNaN, 0, false},
				{"string-numeric", nsString("400"), 0, false},
				{"string-text", nsString("steady"), 0, false},
				{"array", arr, 0, false},
				{"dict", dict, 0, false},
				{"date", date, 0, false},
				{"data", dataObj, 0, false},
			} {
				got, ok := defaultsBlinkPeriodMs(tc.obj)
				if ok != tc.wantOK || got != tc.want {
					t.Errorf("%s: got (%v, %v), want (%v, %v)", tc.name, got, ok, tc.want, tc.wantOK)
				}
			}

			// Keep a freshly allocated NSAppearance solely owned by NSAppearance.currentAppearance
			// so replacing currentAppearance without retaining prev would trigger MRC UAF / zombie.
			prevSaved := send(class("NSAppearance"), "currentAppearance")
			if prevSaved != 0 {
				send(prevSaved, "retain")
				defer func() {
					send(class("NSAppearance"), "setCurrentAppearance:", prevSaved)
					send(prevSaved, "release")
				}()
			} else {
				defer send(class("NSAppearance"), "setCurrentAppearance:", objc.ID(0))
			}

			var custom objc.ID
			withPool(func() {
				custom = send(send(class("NSAppearance"), "alloc"), "initWithAppearanceNamed:bundle:", nsAppearanceNameDarkAqua, objc.ID(0))
				if custom == 0 {
					t.Error("failed to allocate NSAppearance")
					return
				}
				send(class("NSAppearance"), "setCurrentAppearance:", custom)
				send(custom, "release")
			})
			if custom == 0 {
				return
			}
			aqua := send(class("NSAppearance"), "appearanceNamed:", nsAppearanceNameAqua)
			var inside, after objc.ID
			withCurrentAppearance(aqua, func() {
				inside = send(class("NSAppearance"), "currentAppearance")
			})
			after = send(class("NSAppearance"), "currentAppearance")
			if inside != aqua {
				t.Errorf("currentAppearance inside = %#x, want Aqua %#x", inside, aqua)
			}
			if after != custom {
				t.Errorf("currentAppearance after = %#x, want restored %#x", after, custom)
			}
		})
	})
}
