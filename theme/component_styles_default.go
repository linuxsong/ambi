package theme

import (
	"math"
	"sync"

	"github.com/linuxsong/ambi/core"
)

var (
	defaultComponentStylesOnce sync.Once
	defaultComponentStylesVal  *core.ComponentStyles
)

// DefaultComponentStyles returns a cached, immutable 58-slot standard-density
// ComponentStyles preset using semantic core.Color tokens and ADR-101 Elevation.
func DefaultComponentStyles() *core.ComponentStyles {
	defaultComponentStylesOnce.Do(func() {
		defaultComponentStylesVal = buildDefaultComponentStyles()
	})
	return defaultComponentStylesVal
}

func defaultPopupStyle() core.Style {
	return core.NewStyle().
		DefaultBackground(core.ColorSurface).
		Border(1, core.ColorBorder).
		Radius(6).
		Padding(4).
		Elevation(core.ElevationFloating).
		TextColor(core.ColorText).
		Build()
}

func defaultSelectOptionPartStyle() core.PartStyle {
	return core.PartStyle{
		Base: core.NewStyle().
			Radius(4).
			PaddingX(8).
			PaddingY(6).
			TextColor(core.ColorText).
			Cursor(core.CursorPointer).
			HoverFunc(func(s *core.StyleBuilder) { s.Background(core.ColorSurfaceHover) }).
			ActiveFunc(func(s *core.StyleBuilder) { s.Background(core.ColorSurfaceActive) }).
			FocusFunc(func(s *core.StyleBuilder) { s.BorderColor(core.ColorFocus) }).
			DisabledFunc(func(s *core.StyleBuilder) { s.Opacity(0.45) }).
			Build(),
		Selected: core.NewStyle().
			Background(core.ColorSelection).
			TextColor(core.ColorText).
			Build(),
		Highlighted: core.NewStyle().
			Background(core.ColorSurfaceHover).
			Build(),
	}
}

func buildDefaultComponentStyles() *core.ComponentStyles {
	popup := defaultPopupStyle()
	pillRadius := float32(math.Inf(1))
	return core.NewComponentStyles(core.ComponentStylesOptions{
		Tooltip: core.NewStyle().
			DefaultBackground(core.ColorSurface).
			Border(1, core.ColorBorder).
			Radius(4).
			PaddingX(8).
			PaddingY(4).
			Elevation(core.ElevationRaised).
			TextColor(core.ColorText).
			Build(),
		Toast: core.NewStyle().
			DefaultBackground(core.ColorSurface).
			Border(1, core.ColorBorder).
			Radius(8).
			PaddingX(12).
			PaddingY(10).
			Elevation(core.ElevationFloating).
			TextColor(core.ColorText).
			Build(),
		ToastAction: core.PartStyle{
			Base: core.NewStyle().
				Radius(4).
				PaddingX(8).
				PaddingY(4).
				TextColor(core.ColorAccent).
				Cursor(core.CursorPointer).
				HoverFunc(func(s *core.StyleBuilder) { s.Background(core.ColorSurfaceHover) }).
				ActiveFunc(func(s *core.StyleBuilder) { s.Background(core.ColorSurfaceActive) }).
				FocusFunc(func(s *core.StyleBuilder) { s.BorderColor(core.ColorFocus) }).
				DisabledFunc(func(s *core.StyleBuilder) { s.Opacity(0.45) }).
				Build(),
		},
		ToastClose: core.PartStyle{
			Base: core.NewStyle().
				Radius(4).
				Padding(4).
				TextColor(core.ColorTextMuted).
				Cursor(core.CursorPointer).
				HoverFunc(func(s *core.StyleBuilder) { s.Background(core.ColorSurfaceHover).TextColor(core.ColorText) }).
				ActiveFunc(func(s *core.StyleBuilder) { s.Background(core.ColorSurfaceActive).TextColor(core.ColorText) }).
				FocusFunc(func(s *core.StyleBuilder) { s.BorderColor(core.ColorFocus) }).
				DisabledFunc(func(s *core.StyleBuilder) { s.Opacity(0.45) }).
				Build(),
		},
		DialogScrim: core.NewStyle().
			Background(core.ColorScrim).
			Build(),
		DialogCard: core.NewStyle().
			DefaultBackground(core.ColorSurface).
			Radius(12).
			Padding(20).
			Elevation(core.ElevationModal).
			TextColor(core.ColorText).
			Build(),
		SheetCard: core.NewStyle().
			DefaultBackground(core.ColorSurface).
			BorderColor(core.ColorBorder).
			Padding(16).
			Elevation(core.ElevationModal).
			TextColor(core.ColorText).
			Build(),
		PopoverCard: core.NewStyle().
			DefaultBackground(core.ColorSurface).
			Border(1, core.ColorBorder).
			Radius(6).
			Padding(12).
			Elevation(core.ElevationFloating).
			TextColor(core.ColorText).
			Build(),
		MenuPopup: popup,
		MenuItem: core.PartStyle{
			Base: core.NewStyle().
				Radius(4).
				PaddingX(8).
				PaddingY(6).
				TextColor(core.ColorText).
				Cursor(core.CursorPointer).
				HoverFunc(func(s *core.StyleBuilder) { s.Background(core.ColorSurfaceHover) }).
				ActiveFunc(func(s *core.StyleBuilder) { s.Background(core.ColorSurfaceActive) }).
				FocusFunc(func(s *core.StyleBuilder) { s.BorderColor(core.ColorFocus) }).
				DisabledFunc(func(s *core.StyleBuilder) { s.Opacity(0.45) }).
				Build(),
			Checked: core.NewStyle().
				TextColor(core.ColorAccent).
				Build(),
			Highlighted: core.NewStyle().
				Background(core.ColorSurfaceHover).
				Build(),
		},
		MenuItemDestructive: core.PartStyle{
			Base: core.NewStyle().
				Radius(4).
				PaddingX(8).
				PaddingY(6).
				TextColor(core.ColorDanger).
				Cursor(core.CursorPointer).
				HoverFunc(func(s *core.StyleBuilder) { s.Background(core.ColorDangerFill).TextColor(core.ColorDangerText) }).
				ActiveFunc(func(s *core.StyleBuilder) { s.Background(core.ColorDangerActive).TextColor(core.ColorDangerText) }).
				FocusFunc(func(s *core.StyleBuilder) { s.BorderColor(core.ColorFocus) }).
				DisabledFunc(func(s *core.StyleBuilder) { s.Opacity(0.45) }).
				Build(),
			Highlighted: core.NewStyle().
				Background(core.ColorDangerFill).
				TextColor(core.ColorDangerText).
				Build(),
		},
		SelectPopup:     popup,
		SelectOption:    defaultSelectOptionPartStyle(),
		ComboboxPopup:   popup,
		ComboboxItem:    defaultSelectOptionPartStyle(),
		CompletionPopup: popup,
		CompletionItem: core.PartStyle{
			Base: core.NewStyle().
				Radius(4).
				PaddingX(8).
				PaddingY(5).
				TextColor(core.ColorText).
				Cursor(core.CursorPointer).
				HoverFunc(func(s *core.StyleBuilder) { s.Background(core.ColorSurfaceHover) }).
				ActiveFunc(func(s *core.StyleBuilder) { s.Background(core.ColorSurfaceActive) }).
				FocusFunc(func(s *core.StyleBuilder) { s.BorderColor(core.ColorFocus) }).
				DisabledFunc(func(s *core.StyleBuilder) { s.Opacity(0.45) }).
				Build(),
			Highlighted: core.NewStyle().
				Background(core.ColorSelection).
				TextColor(core.ColorText).
				Build(),
		},
		Tab: core.PartStyle{
			Base: core.NewStyle().
				Radius(6).
				PaddingX(12).
				PaddingY(6).
				TextColor(core.ColorTextMuted).
				Cursor(core.CursorPointer).
				HoverFunc(func(s *core.StyleBuilder) { s.Background(core.ColorSurfaceHover).TextColor(core.ColorText) }).
				ActiveFunc(func(s *core.StyleBuilder) { s.Background(core.ColorSurfaceActive).TextColor(core.ColorText) }).
				FocusFunc(func(s *core.StyleBuilder) { s.BorderColor(core.ColorFocus) }).
				DisabledFunc(func(s *core.StyleBuilder) { s.Opacity(0.45) }).
				Build(),
			Selected: core.NewStyle().
				Background(core.ColorSurface).
				TextColor(core.ColorText).
				HoverFunc(func(s *core.StyleBuilder) { s.Background(core.ColorSurface).TextColor(core.ColorText) }).
				Build(),
		},
		TabClose: core.PartStyle{
			Base: core.NewStyle().
				Radius(4).
				Padding(2).
				TextColor(core.ColorTextMuted).
				Cursor(core.CursorPointer).
				HoverFunc(func(s *core.StyleBuilder) { s.Background(core.ColorSurfaceHover).TextColor(core.ColorText) }).
				ActiveFunc(func(s *core.StyleBuilder) { s.Background(core.ColorSurfaceActive).TextColor(core.ColorText) }).
				FocusFunc(func(s *core.StyleBuilder) { s.BorderColor(core.ColorFocus) }).
				DisabledFunc(func(s *core.StyleBuilder) { s.Opacity(0.45) }).
				Build(),
		},
		Segment: core.PartStyle{
			Base: core.NewStyle().
				Radius(5).
				PaddingX(10).
				PaddingY(5).
				TextColor(core.ColorTextMuted).
				Cursor(core.CursorPointer).
				HoverFunc(func(s *core.StyleBuilder) { s.Background(core.ColorSurfaceHover).TextColor(core.ColorText) }).
				ActiveFunc(func(s *core.StyleBuilder) { s.Background(core.ColorSurfaceActive).TextColor(core.ColorText) }).
				FocusFunc(func(s *core.StyleBuilder) { s.BorderColor(core.ColorFocus) }).
				DisabledFunc(func(s *core.StyleBuilder) { s.Opacity(0.45) }).
				Build(),
			Selected: core.NewStyle().
				Background(core.ColorSurface).
				TextColor(core.ColorText).
				HoverFunc(func(s *core.StyleBuilder) { s.Background(core.ColorSurface).TextColor(core.ColorText) }).
				Build(),
		},
		CheckboxBox: core.PartStyle{
			Base: core.NewStyle().
				DefaultBackground(core.ColorSurface).
				Border(1, core.ColorBorderStrong).
				Radius(4).
				HoverFunc(func(s *core.StyleBuilder) { s.BorderColor(core.ColorAccent) }).
				ActiveFunc(func(s *core.StyleBuilder) { s.Background(core.ColorSurfaceActive) }).
				FocusFunc(func(s *core.StyleBuilder) { s.BorderColor(core.ColorFocus) }).
				DisabledFunc(func(s *core.StyleBuilder) { s.Opacity(0.45) }).
				Build(),
			Checked: core.NewStyle().
				Background(core.ColorAccentFill).
				BorderColor(core.ColorAccentFill).
				TextColor(core.ColorAccentText).
				HoverFunc(func(s *core.StyleBuilder) { s.Background(core.ColorAccentHover).BorderColor(core.ColorAccentHover) }).
				ActiveFunc(func(s *core.StyleBuilder) { s.Background(core.ColorAccentActive).BorderColor(core.ColorAccentActive) }).
				Build(),
		},
		RadioCircle: core.PartStyle{
			Base: core.NewStyle().
				DefaultBackground(core.ColorSurface).
				Border(1, core.ColorBorderStrong).
				Radius(pillRadius).
				HoverFunc(func(s *core.StyleBuilder) { s.BorderColor(core.ColorAccent) }).
				ActiveFunc(func(s *core.StyleBuilder) { s.Background(core.ColorSurfaceActive) }).
				FocusFunc(func(s *core.StyleBuilder) { s.BorderColor(core.ColorFocus) }).
				DisabledFunc(func(s *core.StyleBuilder) { s.Opacity(0.45) }).
				Build(),
			Checked: core.NewStyle().
				Background(core.ColorAccentFill).
				BorderColor(core.ColorAccentFill).
				TextColor(core.ColorAccentText).
				HoverFunc(func(s *core.StyleBuilder) { s.Background(core.ColorAccentHover).BorderColor(core.ColorAccentHover) }).
				ActiveFunc(func(s *core.StyleBuilder) { s.Background(core.ColorAccentActive).BorderColor(core.ColorAccentActive) }).
				Build(),
		},
	})
}
