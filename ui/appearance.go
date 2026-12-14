package ui

import "github.com/linuxsong/ambi/internal/platform"

// Appearance is the system's light or dark preference.
type Appearance uint8

const (
	AppearanceLight Appearance = iota
	AppearanceDark
)

// String returns "light" or "dark".
func (ap Appearance) String() string {
	if ap == AppearanceDark {
		return "dark"
	}
	return "light"
}

func (a *App) watchScrollbarPreference() {
	if source, ok := a.plat.(platform.ScrollbarPreferences); ok {
		source.WatchScrollbarPreference(func() {
			defer a.leaveUIThread(a.enterUIThread())
			if idleProbeEnabled {
				idleProbeRecordExternal(idleExtSystemPref)
			}
			a.setScrollbarPreference(source.ScrollbarPreference())
		})
		a.setScrollbarPreference(source.ScrollbarPreference())
	}
}

// setScrollbarPreference also supplies the policy in manual-clock tests.
func (a *App) setScrollbarPreference(preference platform.ScrollbarPreference) {
	if a.plat == nil && a.clock == nil {
		return
	}
	if a.scrollbarPolicyKnown && a.scrollbarPreference == preference {
		return
	}
	a.scrollbarPolicyKnown = true
	a.scrollbarPreference = preference
	a.eachRuntime(func(w *windowRuntime) {
		w.scrollbarPreferenceChanged()
	})
}
