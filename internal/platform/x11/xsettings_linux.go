//go:build linux && !android && (amd64 || arm64)

package x11

import (
	"os"
	"slices"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/platform/linuxdesktop"
)

var _ platform.ScrollbarPreferences = (*plat)(nil)
var _ platform.SystemPreferencesSource = (*plat)(nil)
var _ platform.TextScaleBaselineSource = (*plat)(nil)

type x11XSettings struct {
	highContrast  bool
	hasTextScale  bool
	textScale     float32
	hasCaretBlink bool
	caretBlink    time.Duration
	doubleClick   time.Duration
	dragThreshold float32
}

// The XSETTINGS manager (gnome-settings-daemon, xfsettingsd, xsettingsd)
// owns the selection _XSETTINGS_S<screen> and keeps the settings in the
// _XSETTINGS_SETTINGS property of the owner window. The platform watches
// that property (PropertyNotify), the owner's destruction (DestroyNotify)
// and new managers (MANAGER client messages on the root window, selected
// in New with StructureNotifyMask).

// watchXSettings adds StructureNotifyMask to this client's event mask on
// the root window, where MANAGER client messages announce a new settings
// manager, and reads the settings. The mask is shared with Xlib's input
// method watch (PropertyChangeMask for XIM_SERVERS), so it is extended
// rather than replaced; startIM must run first.
func (p *plat) watchXSettings(resDPI float64, hasResDPI bool) {
	var attrs xWindowAttributes
	mask := int64(maskStructure)
	if p.x.getWindowAttributes(p.dpy, p.root, &attrs) != 0 {
		mask |= attrs.YourEventMask
	}
	p.x.selectInput(p.dpy, p.root, mask)
	startData := p.updateXSettings()
	p.startupFontScale = startupFontScaleDivisor(
		isX11GNOMEDesktop(os.Getenv("XDG_CURRENT_DESKTOP"), os.Getenv("DESKTOP_SESSION")),
		resDPI, hasResDPI, startData,
	)
}

// updateXSettings finds the settings manager and reads appearance,
// scrollbar and client-side title bar preferences. Without a manager, the
// appearance is light, animations are enabled, scrollbars remain visible,
// and the title bar uses GTK defaults. The server is grabbed so the owner
// cannot vanish between lookup, XSelectInput and the property read.
func (p *plat) updateXSettings() []byte {
	x := p.x
	x.grabServer(p.dpy)
	owner := x.getSelectionOwner(p.dpy, p.atoms.xsettings)
	if owner != 0 && owner != p.xsettingsOwner {
		x.selectInput(p.dpy, owner, maskPropertyChange|maskStructure)
	}
	prevDark := p.DarkAppearance()
	prevMotion := p.MotionMode(false)
	prevScrollbars := p.ScrollbarPreference()
	prevTitleBar := p.titleBarSettings
	dark, animationsOff := false, false
	scrollbars := platform.ScrollbarAlways
	var titleBar linuxdesktop.TitleBarSettings
	var xs x11XSettings
	var startData []byte
	if owner != 0 {
		if data, _, ok := p.getProperty(owner, p.atoms.xsettingsSettings, false); ok {
			startData = data
			dark = darkSettings(data)
			animationsOff = animationsDisabled(data)
			titleBar = readTitleBarSettings(data)
			if overlayScrolling(data) {
				scrollbars = platform.ScrollbarAutoHide
			}
			xs.highContrast = highContrastSettings(data)
			xs.textScale, xs.hasTextScale = xsettingsTextScale(data)
			xs.caretBlink, xs.hasCaretBlink = xsettingsCaretBlink(data)
			xs.doubleClick = xsettingsDoubleClickInterval(data)
			xs.dragThreshold = xsettingsDragThreshold(data)
		}
	}
	x.ungrabServer(p.dpy)
	x.flush(p.dpy)
	p.xsettingsOwner = owner
	p.titleBarSettings = titleBar
	p.dark, p.animationsOff, p.scrollbarPreference = dark, animationsOff, scrollbars
	p.xsettingsData = xs
	if (p.DarkAppearance() != prevDark || p.MotionMode(false) != prevMotion) && p.appearanceChanged != nil {
		p.appearanceChanged()
	}
	if p.ScrollbarPreference() != prevScrollbars && p.scrollbarPreferenceChanged != nil {
		p.scrollbarPreferenceChanged()
	}
	p.notifyPrefsChanged()
	if titleBar != prevTitleBar {
		for _, w := range slices.Clone(p.order) {
			if w.decoration != nil && !w.closed {
				w.updateDecorationControls()
				w.h.TitleBarChanged()
			}
		}
	}
	return startData
}

func (p *plat) applyPortalSettings(value linuxdesktop.PortalSettings) {
	prevDark := p.DarkAppearance()
	prevMotion := p.MotionMode(false)
	prevScrollbars := p.ScrollbarPreference()
	p.portalSettings = value
	if (p.DarkAppearance() != prevDark || p.MotionMode(false) != prevMotion) && p.appearanceChanged != nil {
		p.appearanceChanged()
	}
	if p.ScrollbarPreference() != prevScrollbars && p.scrollbarPreferenceChanged != nil {
		p.scrollbarPreferenceChanged()
	}
	p.notifyPrefsChanged()
}

// GTK maps these XSETTINGS names in gdk/x11/gdksettings.c. Preserve
// an explicit empty layout or action separately from a missing setting.
func readTitleBarSettings(data []byte) linuxdesktop.TitleBarSettings {
	var settings linuxdesktop.TitleBarSettings
	settings.Layout, settings.HasLayout = xsettingsString(data, "Gtk/DecorationLayout")
	for _, action := range []struct {
		name        string
		destination *linuxdesktop.TitleBarAction
	}{
		{"Gtk/TitlebarDoubleClick", &settings.DoubleClick},
		{"Gtk/TitlebarMiddleClick", &settings.MiddleClick},
		{"Gtk/TitlebarRightClick", &settings.RightClick},
	} {
		if value, ok := xsettingsString(data, action.name); ok {
			*action.destination = linuxdesktop.ParseTitleBarAction(value)
		}
	}
	return settings
}

// xsettingsEvent handles events about the settings manager; it reports
// whether ev was one.
func (p *plat) xsettingsEvent(ev *xEvent) bool {
	a := ev.any()
	switch {
	case a.Type == evPropertyNotify && a.Window != 0 && a.Window == p.xsettingsOwner:
		if eventAs[xPropertyEvent](ev).Atom == p.atoms.xsettingsSettings {
			p.updateXSettings()
		}
		return true
	case a.Type == evDestroyNotify && a.Window != 0 && (a.Window == p.xsettingsOwner || a.Window == p.cmOwner):
		if a.Window == p.xsettingsOwner {
			p.xsettingsOwner = 0
			p.updateXSettings()
		}
		if a.Window == p.cmOwner {
			p.cmOwner = 0
			p.refreshCompositor()
		}
		return true
	case a.Type == evClientMessage && a.Window == p.root:
		e := eventAs[xClientMessageEvent](ev)
		if e.MessageType == p.atoms.manager && e.Format == 32 {
			switch uint64(e.Data[1]) {
			case p.atoms.xsettings:
				p.updateXSettings()
			case p.atoms.netWMCMSelection:
				p.refreshCompositor()
			}
		}
		return true
	}
	return false
}

// DarkAppearance implements platform.Platform from Portal color-scheme with
// XSETTINGS Net/ThemeName fallback.
func (p *plat) DarkAppearance() bool {
	if p.portalSettings.HasColorScheme {
		return p.portalSettings.Dark
	}
	return p.dark
}

// WatchAppearance implements platform.Platform.
func (p *plat) WatchAppearance(changed func()) { p.appearanceChanged = changed }

// MotionMode implements platform.Platform using Portal reduced-motion /
// enable-animations with XSETTINGS Gtk/EnableAnimations fallback.
func (p *plat) MotionMode(forceReduction bool) platform.MotionMode {
	if forceReduction {
		return platform.MotionInstant
	}
	if p.portalSettings.HasReduced {
		if p.portalSettings.Reduced {
			return platform.MotionWithoutMovement
		}
		return platform.MotionFull
	}
	if p.animationsOff {
		return platform.MotionInstant
	}
	return platform.MotionFull
}

// ScrollbarPreference implements platform.ScrollbarPreferences from Portal
// overlay-scrolling with XSETTINGS Gtk/OverlayScrolling fallback.
func (p *plat) ScrollbarPreference() platform.ScrollbarPreference {
	if p.portalSettings.HasScrollbar {
		return p.portalSettings.Scrollbar
	}
	return p.scrollbarPreference
}

// WatchScrollbarPreference uses the same XSETTINGS/Portal event loop as appearance.
func (p *plat) WatchScrollbarPreference(changed func()) { p.scrollbarPreferenceChanged = changed }

// DoubleClickInterval returns Portal double-click with XSETTINGS
// Net/DoubleClickTime fallback, clamped to [100ms, 2s] and defaulting to DefaultDoubleClickInterval.
func (p *plat) DoubleClickInterval() time.Duration {
	if p == nil {
		return platform.DefaultDoubleClickInterval
	}
	if p.portalSettings.DoubleClickInterval > 0 {
		return platform.ClampDoubleClickInterval(p.portalSettings.DoubleClickInterval)
	}
	if p.xsettingsData.doubleClick > 0 {
		return platform.ClampDoubleClickInterval(p.xsettingsData.doubleClick)
	}
	return platform.DefaultDoubleClickInterval
}

// StartupTextScaleFactor returns GNOME's frozen startup font scale divisor B
// when startup Xft.dpi already included text-scaling-factor (1 on other desktops).
func (p *plat) StartupTextScaleFactor() float32 {
	if p == nil || !(p.startupFontScale > 0) {
		return 1
	}
	return p.startupFontScale
}

// SystemPreferences implements platform.SystemPreferencesSource with Portal
// primary values and per-field XSETTINGS fallback.
func (p *plat) SystemPreferences() platform.SystemPreferencesSnapshot {
	ps := p.portalSettings
	xs := p.xsettingsData

	hc := xs.highContrast
	if ps.HasContrast {
		hc = ps.HighContrast
	}

	ts := float32(1.0)
	if ps.HasTextScale {
		ts = ps.TextScale
	} else if xs.hasTextScale {
		ts = xs.textScale
	}

	drag := float32(4.0)
	if ps.DragThreshold > 0 {
		drag = ps.DragThreshold
	} else if xs.dragThreshold > 0 {
		drag = xs.dragThreshold
	}

	caret := time.Duration(-1)
	if ps.HasCaretBlink {
		caret = ps.CaretBlinkInterval
	} else if xs.hasCaretBlink {
		caret = xs.caretBlink
	}

	atspi := p.Services != nil && p.Services.ATSPIActive()

	return platform.SystemPreferencesSnapshot{
		Dark:                p.DarkAppearance(),
		AccentRGBA:          ps.AccentRGBA,
		HasAccent:           ps.HasAccent,
		MotionMode:          p.MotionMode(false),
		HighContrast:        hc,
		TextScale:           ts,
		DoubleClickInterval: p.DoubleClickInterval(),
		DragThreshold:       drag,
		CaretBlinkInterval:  caret,
		FullKeyboardAccess:  true,
		ScreenReaderActive:  ps.ScreenReaderEnabled || atspi,
	}
}

// WatchSystemPreferences implements platform.SystemPreferencesSource.
func (p *plat) WatchSystemPreferences(changed func()) {
	p.prefsChanged = changed
	p.lastPrefSnap = p.SystemPreferences()
	p.hasLastPref = true
}

func (p *plat) notifyPrefsChanged() {
	if p.prefsChanged == nil {
		return
	}
	platform.NoteExternalEvent(platform.ExternalEventSystemPref)
	next := p.SystemPreferences()
	if !p.hasLastPref || next != p.lastPrefSnap {
		p.lastPrefSnap = next
		p.hasLastPref = true
		p.prefsChanged()
	}
}
