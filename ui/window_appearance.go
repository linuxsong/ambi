package ui

import "github.com/linuxsong/ambi/internal/platform"

// WindowAppearance controls the light or dark appearance of native windows.
type WindowAppearance uint8

const (
	// WindowAppearanceDefault inherits the enclosing appearance. At the
	// application level the enclosing appearance is the system's, so Default
	// and System are equivalent. A future window-level option can use Default
	// to inherit the application's choice and System to follow the system.
	WindowAppearanceDefault WindowAppearance = iota
	// WindowAppearanceSystem follows the system appearance explicitly.
	WindowAppearanceSystem
	// WindowAppearanceLight uses the light appearance.
	WindowAppearanceLight
	// WindowAppearanceDark uses the dark appearance.
	WindowAppearanceDark
)

// String returns "system", "light", "dark", or "default" for any other value.
func (ap WindowAppearance) String() string {
	switch ap {
	case WindowAppearanceSystem:
		return "system"
	case WindowAppearanceLight:
		return "light"
	case WindowAppearanceDark:
		return "dark"
	default:
		return "default"
	}
}

// SetWindowAppearance sets the native appearance of existing and future
// windows on supported platforms. Values outside the defined range act as
// WindowAppearanceDefault. Use SetTheme to change ambi's content colors.
func (a *App) SetWindowAppearance(ap WindowAppearance) {
	before := a.resolvedWindowAppearance()
	a.windowAppearance = ap
	resolved := a.resolvedWindowAppearance()
	if before == resolved {
		return
	}
	a.eachRuntime(func(w *windowRuntime) {
		if native, ok := w.plat.(platform.AppearanceWindow); ok {
			native.SetAppearance(resolved)
		}
	})
}

// WindowAppearance returns the last value passed to SetWindowAppearance, or
// WindowAppearanceDefault if it has never been set.
func (a *App) WindowAppearance() WindowAppearance { return a.windowAppearance }

func (a *App) resolvedWindowAppearance() platform.WindowAppearance {
	switch a.windowAppearance {
	case WindowAppearanceLight:
		return platform.WindowAppearanceLight
	case WindowAppearanceDark:
		return platform.WindowAppearanceDark
	default:
		return platform.WindowAppearanceSystem
	}
}
