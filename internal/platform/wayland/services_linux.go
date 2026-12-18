//go:build linux && !android && (amd64 || arm64)

package wayland

import (
	"time"

	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/platform/linuxdesktop"
)

var _ platform.ScrollbarPreferences = (*Platform)(nil)
var _ platform.SystemPreferencesSource = (*Platform)(nil)

func (p *Platform) startDesktopServices() {
	p.Services = linuxdesktop.New("wayland", p.Post)
	p.Services.ParentWindow = p.portalParentWindow
	p.Services.WatchATSPI(func(bool) { p.notifyPrefsChanged() })
	p.Services.StartPortal(func(value linuxdesktop.PortalSettings) {
		previous := p.settings
		p.settings = value
		if (previous.Dark != value.Dark || previous.Reduced != value.Reduced) && p.appearanceChanged != nil {
			p.appearanceChanged()
		}
		if previous.Scrollbar != value.Scrollbar && p.scrollbarChanged != nil {
			p.scrollbarChanged()
		}
		p.notifyPrefsChanged()
		if previous.TitleBar != value.TitleBar {
			for _, w := range p.windows {
				if w.current.csd {
					w.handler.TitleBarChanged()
				}
			}
		}
	})
}

// portalParentWindow reserves the FileChooser parent_window hook on Wayland.
// Returning "" omits parent anchoring until ADR-069 Stage 4 wires asynchronous
// xdg_foreign (zxdg_exporter_v2) surface handle export.
func (p *Platform) portalParentWindow() string { return "" }

func (s *Platform) DarkAppearance() bool           { return s.settings.Dark }
func (s *Platform) WatchAppearance(changed func()) { s.appearanceChanged = changed }
func (s *Platform) ScrollbarPreference() platform.ScrollbarPreference {
	return s.settings.Scrollbar
}
func (s *Platform) WatchScrollbarPreference(changed func()) { s.scrollbarChanged = changed }
func (s *Platform) MotionMode(forceReduction bool) platform.MotionMode {
	if s.settings.Reduced || forceReduction {
		return platform.MotionWithoutMovement
	}
	return platform.MotionFull
}

// SystemPreferences implements platform.SystemPreferencesSource from Wayland Portal settings.
func (p *Platform) SystemPreferences() platform.SystemPreferencesSnapshot {
	ts := float32(1.0)
	if p.settings.HasTextScale {
		ts = p.settings.TextScale
	}
	drag := float32(4.0)
	if p.settings.DragThreshold > 0 {
		drag = p.settings.DragThreshold
	}
	caret := time.Duration(-1)
	if p.settings.HasCaretBlink {
		caret = p.settings.CaretBlinkInterval
	}
	atspi := p.Services != nil && p.Services.ATSPIActive()
	return platform.SystemPreferencesSnapshot{
		Dark:                p.DarkAppearance(),
		AccentRGBA:          p.settings.AccentRGBA,
		HasAccent:           p.settings.HasAccent,
		MotionMode:          p.MotionMode(false),
		HighContrast:        p.settings.HighContrast,
		TextScale:           ts,
		DoubleClickInterval: p.DoubleClickInterval(),
		DragThreshold:       drag,
		CaretBlinkInterval:  caret,
		FullKeyboardAccess:  true,
		ScreenReaderActive:  p.settings.ScreenReaderEnabled || atspi,
	}
}

// WatchSystemPreferences implements platform.SystemPreferencesSource.
func (p *Platform) WatchSystemPreferences(changed func()) {
	p.prefsChanged = changed
	p.lastPrefSnap = p.SystemPreferences()
	p.hasLastPref = true
}

func (p *Platform) notifyPrefsChanged() {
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
