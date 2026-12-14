package ui

import (
	"context"
	"slices"
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
)

type appearanceTestWindow struct {
	fakeWindow
	applied []platform.WindowAppearance
}

func (w *appearanceTestWindow) SetAppearance(ap platform.WindowAppearance) {
	w.applied = append(w.applied, ap)
}

type windowAppearanceTestPlatform struct {
	menuTestPlatform
	next platform.Window
	open platform.OpenOptions
	save platform.SaveOptions
}

func (p *windowAppearanceTestPlatform) NewWindow(opts platform.WindowOptions, _ platform.Handler) (platform.Window, error) {
	p.options = opts
	return p.next, nil
}

func (p *windowAppearanceTestPlatform) DarkAppearance() bool   { return true }
func (p *windowAppearanceTestPlatform) WatchAppearance(func()) {}

func (p *windowAppearanceTestPlatform) OpenFiles(_ context.Context, opts platform.OpenOptions, _ func([]string, error)) {
	p.open = opts
}

func (p *windowAppearanceTestPlatform) SaveFile(_ context.Context, opts platform.SaveOptions, _ func(string, error)) {
	p.save = opts
}

func TestWindowAppearance(t *testing.T) {
	p := &windowAppearanceTestPlatform{}
	app := newApp(p, nil)
	app.watchSystemPreferences()
	systemChanges := 0
	app.OnSystemPreferencesChange(func(SystemPreferences) { systemChanges++ })

	open := func(w platform.Window, want platform.WindowAppearance) {
		t.Helper()
		p.next = w
		app.OpenWindow(WindowOptions{}, newView(func(*Cx) Element { return Div() }))
		if p.options.Appearance != want {
			t.Fatalf("new window appearance = %v, want %v", p.options.Appearance, want)
		}
	}
	if got := app.WindowAppearance(); got != WindowAppearanceDefault {
		t.Fatalf("initial WindowAppearance = %v", got)
	}
	first, second, later := &appearanceTestWindow{}, &appearanceTestWindow{}, &appearanceTestWindow{}
	open(first, platform.WindowAppearanceSystem)
	open(second, platform.WindowAppearanceSystem)
	open(&fakeWindow{}, platform.WindowAppearanceSystem)

	set := func(ap WindowAppearance) {
		t.Helper()
		app.SetWindowAppearance(ap)
		if app.WindowAppearance() != ap {
			t.Fatalf("WindowAppearance = %v, want raw value %v", app.WindowAppearance(), ap)
		}
		if app.SystemPreferences().Appearance != AppearanceDark || systemChanges != 0 {
			t.Fatalf("system appearance = %v, callback count = %d", app.SystemPreferences().Appearance, systemChanges)
		}
	}
	set(WindowAppearanceSystem)
	set(WindowAppearanceDefault)
	set(WindowAppearanceLight)
	set(WindowAppearanceLight)
	set(WindowAppearanceDark)
	open(later, platform.WindowAppearanceDark)
	app.OpenFiles(context.Background(), OpenFileOptions{}, nil)
	app.SaveFile(context.Background(), SaveFileOptions{}, nil)
	if p.open.Appearance != platform.WindowAppearanceDark || p.save.Appearance != platform.WindowAppearanceDark {
		t.Fatalf("file panel appearances = %v, %v", p.open.Appearance, p.save.Appearance)
	}
	set(WindowAppearance(255))
	open(&fakeWindow{}, platform.WindowAppearanceSystem)
	set(WindowAppearanceDefault)
	set(WindowAppearanceSystem)

	want := []platform.WindowAppearance{platform.WindowAppearanceLight, platform.WindowAppearanceDark, platform.WindowAppearanceSystem}
	for i, w := range []*appearanceTestWindow{first, second, later} {
		expected := want
		if w == later {
			expected = want[2:]
		}
		if !slices.Equal(w.applied, expected) {
			t.Errorf("window %d updates = %v, want %v", i, w.applied, expected)
		}
	}
}
