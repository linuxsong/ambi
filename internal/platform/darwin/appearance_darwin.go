//go:build darwin && !ios && arm64

package darwin

import (
	"math"
	"time"

	"github.com/ebitengine/purego/objc"

	"github.com/linuxsong/ambi/internal/platform"
)

var _ platform.AppearanceWindow = (*window)(nil)

// SetAppearance implements platform.AppearanceWindow.
func (w *window) SetAppearance(appearance platform.WindowAppearance) {
	assertMain("SetAppearance")
	if w.live() {
		withPool(func() { setWindowAppearance(w.nsWindow, appearance) })
	}
}

// AppKit may report a view appearance change synchronously inside this
// call. The view's handler posts the title bar update.
//
// Fixed appearances use plain Aqua and Dark Aqua even with Increase
// Contrast on, as Chromium and Electron do. A high-contrast appearance
// named by its undocumented full name makes the window's effective
// appearance high contrast, but the title bar keeps NSApp's light or dark
// appearance (D1888).
func setWindowAppearance(window objc.ID, appearance platform.WindowAppearance) {
	var native objc.ID
	switch appearance {
	case platform.WindowAppearanceLight:
		native = send(class("NSAppearance"), "appearanceNamed:", nsAppearanceNameAqua)
	case platform.WindowAppearanceDark:
		native = send(class("NSAppearance"), "appearanceNamed:", nsAppearanceNameDarkAqua)
	}
	send(window, "setAppearance:", native)
}

// DarkAppearance reports whether NSApp's effective appearance is a dark one
// (Dark Aqua, including its high-contrast variant). It follows the system
// setting, including automatic switching, unless the process overrides
// NSApp.appearance.
func (a *app) DarkAppearance() bool {
	assertMain("DarkAppearance")
	dark := false
	withPool(func() {
		appearance := send(a.nsApp, "effectiveAppearance")
		if appearance == 0 {
			return
		}
		names := send(class("NSMutableArray"), "array")
		send(names, "addObject:", nsAppearanceNameAqua)
		send(names, "addObject:", nsAppearanceNameDarkAqua)
		best := send(appearance, "bestMatchFromAppearancesWithNames:", names)
		dark = best != 0 && sendBool(best, "isEqualToString:", nsAppearanceNameDarkAqua)
	})
	return dark
}

// WatchAppearance observes NSApp.effectiveAppearance and the workspace's
// accessibility display options. Both observers use the app delegate.
func (a *app) WatchAppearance(changed func()) {
	assertMain("WatchAppearance")
	a.appearanceChanged = changed
	if changed != nil {
		a.installDisplayObservers()
	} else if a.prefsChanged == nil {
		a.uninstallDisplayObservers()
	}
}

func (a *app) installDisplayObservers() {
	if a.observingAppearance {
		return
	}
	a.observingAppearance = true
	withPool(func() {
		send(a.nsApp, "addObserver:forKeyPath:options:context:",
			a.delegate, nsString(appearanceKeyPath), uint64(0), uintptr(0))
		workspace := send(class("NSWorkspace"), "sharedWorkspace")
		center := send(workspace, "notificationCenter")
		send(center, "addObserver:selector:name:object:", a.delegate, sel("accessibilityDisplayOptionsDidChange:"),
			nsString("NSWorkspaceAccessibilityDisplayOptionsDidChangeNotification"), workspace)
	})
}

func (a *app) uninstallDisplayObservers() {
	if !a.observingAppearance {
		return
	}
	a.observingAppearance = false
	withPool(func() {
		send(a.nsApp, "removeObserver:forKeyPath:", a.delegate, nsString(appearanceKeyPath))
		workspace := send(class("NSWorkspace"), "sharedWorkspace")
		center := send(workspace, "notificationCenter")
		send(center, "removeObserver:name:object:", a.delegate,
			nsString("NSWorkspaceAccessibilityDisplayOptionsDidChangeNotification"), workspace)
	})
}

const (
	appearanceKeyPath = "effectiveAppearance"
	voiceOverKeyPath  = "voiceOverEnabled"

	darwinDefaultCaretBlinkMs    = 560.0
	darwinSteadyBlinkThresholdMs = 10000.0
)

// initVoiceOverObserver caches NSWorkspace.isVoiceOverEnabled and observes KVO
// updates on NSWorkspace.sharedWorkspace. Runs on the main thread after
// theApp is published; shared by Announce and SystemPreferences so removing
// WatchSystemPreferences never detaches the process-wide VoiceOver observer.
func (a *app) initVoiceOverObserver() {
	if a.observingVoiceOver {
		return
	}
	a.observingVoiceOver = true
	withPool(func() {
		workspace := send(class("NSWorkspace"), "sharedWorkspace")
		if workspace == 0 {
			return
		}
		a.voiceOverEnabled = sendBool(workspace, "isVoiceOverEnabled")
		send(workspace, "addObserver:forKeyPath:options:context:",
			a.delegate, nsString(voiceOverKeyPath), uint64(0), uintptr(0))
	})
}

func (a *app) refreshVoiceOverEnabled() {
	withPool(func() {
		workspace := send(class("NSWorkspace"), "sharedWorkspace")
		if workspace != 0 {
			a.voiceOverEnabled = sendBool(workspace, "isVoiceOverEnabled")
		}
	})
}

func darwinCaretBlinkInterval(hasOn bool, onMs float64, hasOff bool, offMs float64) time.Duration {
	if hasOff && offMs <= 0 {
		return 0
	}
	if hasOn && onMs >= darwinSteadyBlinkThresholdMs {
		return 0
	}
	if hasOn && onMs <= 0 && !hasOff {
		return time.Duration(darwinDefaultCaretBlinkMs) * time.Millisecond
	}
	switch {
	case hasOn && hasOff && onMs > 0 && offMs > 0:
		return time.Duration(math.Round((onMs+offMs)/2)) * time.Millisecond
	case hasOn && onMs > 0:
		return time.Duration(math.Round((onMs+darwinDefaultCaretBlinkMs)/2)) * time.Millisecond
	case hasOff && offMs > 0:
		return time.Duration(math.Round((darwinDefaultCaretBlinkMs+offMs)/2)) * time.Millisecond
	default:
		return time.Duration(darwinDefaultCaretBlinkMs) * time.Millisecond
	}
}

// SystemPreferences reads host macOS appearance, accent color, accessibility
// display flags, VoiceOver state, blink period, double-click interval, and Full
// Keyboard Access state.
func (a *app) SystemPreferences() platform.SystemPreferencesSnapshot {
	assertMain("SystemPreferences")
	snap := platform.SystemPreferencesSnapshot{
		Dark:                a.DarkAppearance(),
		MotionMode:          a.MotionMode(false),
		TextScale:           1.0,
		DoubleClickInterval: a.DoubleClickInterval(),
		DragThreshold:       4.0,
		CaretBlinkInterval:  -1,
		HasFullKeyboard:     true,
		FullKeyboardAccess:  true,
	}
	withPool(func() {
		if a.nsApp != 0 {
			snap.FullKeyboardAccess = sendBool(a.nsApp, "isFullKeyboardAccessEnabled")
		}
		workspace := send(class("NSWorkspace"), "sharedWorkspace")
		if workspace != 0 {
			snap.HighContrast = sendBool(workspace, "accessibilityDisplayShouldIncreaseContrast")
			snap.ReducedTransparency = sendBool(workspace, "accessibilityDisplayShouldReduceTransparency")
			snap.ScreenReaderActive = sendBool(workspace, "isVoiceOverEnabled")
		}
		// Resolve controlAccentColor against NSApp's effective appearance so
		// Aqua / Dark Aqua dynamic accents match the app appearance.
		prevApp := send(class("NSAppearance"), "currentAppearance")
		if a.nsApp != 0 {
			if eff := send(a.nsApp, "effectiveAppearance"); eff != 0 {
				send(class("NSAppearance"), "setCurrentAppearance:", eff)
			}
		}
		accent := send(class("NSColor"), "controlAccentColor")
		if accent != 0 {
			if srgb := send(class("NSColorSpace"), "sRGBColorSpace"); srgb != 0 {
				if conv := send(accent, "colorUsingColorSpace:", srgb); conv != 0 {
					snap.AccentRGBA = [4]float32{
						float32(msgF64(conv, sel("redComponent"))),
						float32(msgF64(conv, sel("greenComponent"))),
						float32(msgF64(conv, sel("blueComponent"))),
						1,
					}
					snap.HasAccent = true
				}
			}
		}
		send(class("NSAppearance"), "setCurrentAppearance:", prevApp)

		defaults := send(class("NSUserDefaults"), "standardUserDefaults")
		if defaults != 0 {
			objOn := send(defaults, "objectForKey:", nsString("NSTextInsertionPointBlinkPeriodOn"))
			objOff := send(defaults, "objectForKey:", nsString("NSTextInsertionPointBlinkPeriodOff"))
			var hasOn, hasOff bool
			var onMs, offMs float64
			if objOn != 0 {
				hasOn = true
				onMs = msgF64(objOn, sel("doubleValue"))
			}
			if objOff != 0 {
				hasOff = true
				offMs = msgF64(objOff, sel("doubleValue"))
			}
			snap.CaretBlinkInterval = darwinCaretBlinkInterval(hasOn, onMs, hasOff, offMs)
		} else {
			snap.CaretBlinkInterval = time.Duration(darwinDefaultCaretBlinkMs) * time.Millisecond
		}
	})
	return snap
}

// WatchSystemPreferences observes system appearance, accent color, display
// accessibility options, VoiceOver, and defaults changes on the main thread.
func (a *app) WatchSystemPreferences(changed func()) {
	assertMain("WatchSystemPreferences")
	a.prefsChanged = changed
	if changed == nil {
		a.hasLastPref = false
		if a.observingPrefs {
			a.observingPrefs = false
			withPool(func() {
				nc := send(class("NSNotificationCenter"), "defaultCenter")
				if nc != 0 {
					send(nc, "removeObserver:name:object:", a.delegate,
						nsString("NSSystemColorsDidChangeNotification"), objc.ID(0))
					defaults := send(class("NSUserDefaults"), "standardUserDefaults")
					send(nc, "removeObserver:name:object:", a.delegate,
						nsString("NSUserDefaultsDidChangeNotification"), defaults)
				}
			})
		}
		if a.appearanceChanged == nil {
			a.uninstallDisplayObservers()
		}
		return
	}
	a.installDisplayObservers()
	a.initVoiceOverObserver()
	if !a.observingPrefs {
		a.observingPrefs = true
		withPool(func() {
			nc := send(class("NSNotificationCenter"), "defaultCenter")
			if nc != 0 {
				send(nc, "addObserver:selector:name:object:", a.delegate, sel("systemColorsDidChange:"),
					nsString("NSSystemColorsDidChangeNotification"), objc.ID(0))
				defaults := send(class("NSUserDefaults"), "standardUserDefaults")
				if defaults != 0 {
					send(nc, "addObserver:selector:name:object:", a.delegate, sel("userDefaultsDidChange:"),
						nsString("NSUserDefaultsDidChangeNotification"), defaults)
				}
			}
		})
	}
	a.lastPrefSnap = a.SystemPreferences()
	a.hasLastPref = true
}

// observeAppearance is the delegate's observeValueForKeyPath: method. KVO
// reports from inside AppKit's appearance update, so handlers run from the
// posted queue afterwards. VoiceOver status refreshes directly on the main
// thread (or posts to it if delivered off-thread) and notifies preferences.
func observeAppearance(_ objc.ID, _ objc.SEL, keyPath, _, _ objc.ID, _ uintptr) {
	if theApp == nil {
		return
	}
	var key string
	withPool(func() {
		key = goString(keyPath)
	})
	switch key {
	case appearanceKeyPath:
		if !isMainThread() {
			return
		}
		platform.NoteExternalEvent(platform.ExternalEventSystemPref)
		theApp.Post(theApp.handleAppearanceOrPrefsChange)
	case voiceOverKeyPath:
		platform.NoteExternalEvent(platform.ExternalEventSystemPref)
		if isMainThread() {
			theApp.refreshVoiceOverEnabled()
			theApp.Post(theApp.checkSystemPreferencesChanged)
		} else {
			theApp.Post(func() {
				theApp.refreshVoiceOverEnabled()
				theApp.checkSystemPreferencesChanged()
			})
		}
	}
}

func (a *app) reportAppearanceChange() {
	if fn := a.appearanceChanged; fn != nil {
		fn()
	}
}

func (a *app) handleAppearanceOrPrefsChange() {
	a.reportAppearanceChange()
	a.checkSystemPreferencesChanged()
}

func (a *app) checkSystemPreferencesChanged() {
	if a.prefsChanged == nil {
		return
	}
	platform.NoteExternalEvent(platform.ExternalEventSystemPref)
	next := a.SystemPreferences()
	if !a.hasLastPref || next != a.lastPrefSnap {
		a.lastPrefSnap = next
		a.hasLastPref = true
		a.prefsChanged()
	}
}

func (a *app) checkFullKeyboardAccessChanged() {
	if a.prefsChanged == nil {
		return
	}
	if !a.hasLastPref {
		a.checkSystemPreferencesChanged()
		return
	}
	if a.nsApp == 0 {
		return
	}
	var fka bool
	withPool(func() {
		fka = sendBool(a.nsApp, "isFullKeyboardAccessEnabled")
	})
	if !a.lastPrefSnap.HasFullKeyboard || a.lastPrefSnap.FullKeyboardAccess != fka {
		a.lastPrefSnap.HasFullKeyboard = true
		a.lastPrefSnap.FullKeyboardAccess = fka
		a.prefsChanged()
	}
}
