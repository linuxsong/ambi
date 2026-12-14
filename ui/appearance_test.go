package ui

import (
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
)

type themeProbe struct{ bg Color }

func (v *themeProbe) Render(cx *Cx) Element {
	v.bg = cx.Theme().Background
	return Div().Background(v.bg)
}

func TestSystemAppearanceHeadless(t *testing.T) {
	v := &themeProbe{}
	w := NewHeadless(v, HeadlessOptions{})
	defer w.Close()
	var seen []Appearance
	w.Run(func(app *App) {
		if ap := app.SystemPreferences().Appearance; ap != AppearanceLight {
			t.Errorf("headless default appearance = %v", ap)
		}
		app.OnSystemPreferencesChange(func(p SystemPreferences) {
			seen = append(seen, p.Appearance)
		})
	})
	w.Settle()
	if v.bg != LightTheme().Background {
		t.Fatalf("background %v, want light", v.bg)
	}
	w.SetSystemPreferences(SystemPreferences{Appearance: AppearanceDark})
	if v.bg != DarkTheme().Background {
		t.Errorf("background %v after dark, want dark", v.bg)
	}
	w.SetSystemPreferences(SystemPreferences{Appearance: AppearanceDark}) // unchanged: no callback
	w.SetSystemPreferences(SystemPreferences{Appearance: AppearanceLight})
	if v.bg != LightTheme().Background {
		t.Errorf("background %v after light, want light", v.bg)
	}
	if len(seen) != 2 || seen[0] != AppearanceDark || seen[1] != AppearanceLight {
		t.Errorf("callbacks %v, want [dark light]", seen)
	}
	var ap Appearance
	w.Run(func(app *App) { ap = app.SystemPreferences().Appearance })
	if ap != AppearanceLight || ap.String() != "light" || AppearanceDark.String() != "dark" {
		t.Errorf("SystemPreferences.Appearance = %v", ap)
	}
}

type scrollbarPreferenceSource struct {
	platform.Platform
	changed func()
	value   platform.ScrollbarPreference
}

func (p *scrollbarPreferenceSource) WatchScrollbarPreference(changed func()) { p.changed = changed }

func (p *scrollbarPreferenceSource) ScrollbarPreference() platform.ScrollbarPreference {
	if p.changed == nil {
		panic("scrollbar preference read before subscription")
	}
	return p.value
}

func TestScrollbarPreferenceSubscription(t *testing.T) {
	s := &scrollbarPreferenceSource{value: platform.ScrollbarAutoHide}
	a := &App{plat: s}
	a.watchScrollbarPreference()
	if !a.scrollbarPolicyKnown || a.scrollbarPreference != platform.ScrollbarAutoHide {
		t.Fatal("initial preference was not published")
	}
	s.value = platform.ScrollbarAlways
	s.changed()
	if !a.scrollbarPolicyKnown || a.scrollbarPreference != platform.ScrollbarAlways {
		t.Fatal("updated preference was not published")
	}
}
