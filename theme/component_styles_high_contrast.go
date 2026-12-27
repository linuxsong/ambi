package theme

import (
	"math"
	"sync"

	"github.com/linuxsong/ambi/core"
)

var (
	highContrastComponentStylesOnce sync.Once
	highContrastComponentStylesVal  *core.ComponentStyles
)

// HighContrastComponentStyles returns a cached, immutable 58-slot high-contrast
// ComponentStyles preset using ElevationNone, opaque DefaultBackground surfaces,
// and persistent 2 px semantic borders (without four-side BorderWidth on SheetCard).
func HighContrastComponentStyles() *core.ComponentStyles {
	highContrastComponentStylesOnce.Do(func() {
		highContrastComponentStylesVal = buildHighContrastComponentStyles()
	})
	return highContrastComponentStylesVal
}

func highContrastPopupStyle() core.Style {
	return core.NewStyle().
		DefaultBackground(core.ColorSurface).
		Border(2, core.ColorBorderStrong).
		Radius(6).
		Padding(4).
		Elevation(core.ElevationNone).
		TextColor(core.ColorText).
		Build()
}

func highContrastSelectOptionPartStyle() core.PartStyle {
	return core.PartStyle{
		Base: core.NewStyle().
			Border(2, core.Transparent).
			Radius(4).
			PaddingX(8).
			PaddingY(6).
			TextColor(core.ColorText).
			Cursor(core.CursorPointer).
			HoverFunc(func(s *core.StyleBuilder) { s.Background(core.ColorSurfaceHover).BorderColor(core.ColorBorderStrong) }).
			ActiveFunc(func(s *core.StyleBuilder) { s.Background(core.ColorSurfaceActive).BorderColor(core.ColorBorderStrong) }).
			FocusFunc(func(s *core.StyleBuilder) { s.BorderColor(core.ColorFocus) }).
			DisabledFunc(func(s *core.StyleBuilder) { s.TextColor(core.ColorTextMuted) }).
			Build(),
		Selected: core.NewStyle().
			Background(core.ColorSelection).
			BorderColor(core.ColorBorderStrong).
			TextColor(core.ColorText).
			Build(),
		Highlighted: core.NewStyle().
			Background(core.ColorSurfaceHover).
			BorderColor(core.ColorBorderStrong).
			Build(),
	}
}

func buildHighContrastComponentStyles() *core.ComponentStyles {
	popup := highContrastPopupStyle()
	pillRadius := float32(math.Inf(1))
	return core.NewComponentStyles(core.ComponentStylesOptions{
		Tooltip: core.NewStyle().
			DefaultBackground(core.ColorSurface).
			Border(2, core.ColorBorderStrong).
			Radius(4).
			PaddingX(8).
			PaddingY(4).
			Elevation(core.ElevationNone).
			TextColor(core.ColorText).
			Build(),
		Toast: core.NewStyle().
			DefaultBackground(core.ColorSurface).
			Border(2, core.ColorBorderStrong).
			Radius(8).
			PaddingX(12).
			PaddingY(10).
			Elevation(core.ElevationNone).
			TextColor(core.ColorText).
			Build(),
		ToastAction: core.PartStyle{
			Base: core.NewStyle().
				Border(2, core.ColorBorderStrong).
				Radius(4).
				PaddingX(8).
				PaddingY(4).
				TextColor(core.ColorAccent).
				Cursor(core.CursorPointer).
				HoverFunc(func(s *core.StyleBuilder) { s.Background(core.ColorSurfaceHover) }).
				ActiveFunc(func(s *core.StyleBuilder) { s.Background(core.ColorSurfaceActive) }).
				FocusFunc(func(s *core.StyleBuilder) { s.BorderColor(core.ColorFocus) }).
				DisabledFunc(func(s *core.StyleBuilder) { s.TextColor(core.ColorTextMuted).BorderColor(core.ColorBorder) }).
				Build(),
		},
		ToastClose: core.PartStyle{
			Base: core.NewStyle().
				Border(2, core.ColorBorderStrong).
				Radius(4).
				Padding(4).
				TextColor(core.ColorText).
				Cursor(core.CursorPointer).
				HoverFunc(func(s *core.StyleBuilder) { s.Background(core.ColorSurfaceHover) }).
				ActiveFunc(func(s *core.StyleBuilder) { s.Background(core.ColorSurfaceActive) }).
				FocusFunc(func(s *core.StyleBuilder) { s.BorderColor(core.ColorFocus) }).
				DisabledFunc(func(s *core.StyleBuilder) { s.TextColor(core.ColorTextMuted).BorderColor(core.ColorBorder) }).
				Build(),
		},
		DialogScrim: core.NewStyle().
			Background(core.ColorScrim).
			Build(),
		DialogCard: core.NewStyle().
			DefaultBackground(core.ColorSurface).
			Border(2, core.ColorBorderStrong).
			Radius(12).
			Padding(20).
			Elevation(core.ElevationNone).
			TextColor(core.ColorText).
			Build(),
		SheetCard: core.NewStyle().
			DefaultBackground(core.ColorSurface).
			BorderColor(core.ColorBorderStrong).
			Padding(16).
			Elevation(core.ElevationNone).
			TextColor(core.ColorText).
			Build(),
		PopoverCard: core.NewStyle().
			DefaultBackground(core.ColorSurface).
			Border(2, core.ColorBorderStrong).
			Radius(6).
			Padding(12).
			Elevation(core.ElevationNone).
			TextColor(core.ColorText).
			Build(),
		MenuPopup: popup,
		MenuItem: core.PartStyle{
			Base: core.NewStyle().
				Border(2, core.Transparent).
				Radius(4).
				PaddingX(8).
				PaddingY(6).
				TextColor(core.ColorText).
				Cursor(core.CursorPointer).
				HoverFunc(func(s *core.StyleBuilder) { s.Background(core.ColorSurfaceHover).BorderColor(core.ColorBorderStrong) }).
				ActiveFunc(func(s *core.StyleBuilder) { s.Background(core.ColorSurfaceActive).BorderColor(core.ColorBorderStrong) }).
				FocusFunc(func(s *core.StyleBuilder) { s.BorderColor(core.ColorFocus) }).
				DisabledFunc(func(s *core.StyleBuilder) { s.TextColor(core.ColorTextMuted) }).
				Build(),
			Checked: core.NewStyle().
				TextColor(core.ColorAccent).
				Build(),
			Highlighted: core.NewStyle().
				Background(core.ColorSelection).
				BorderColor(core.ColorBorderStrong).
				TextColor(core.ColorText).
				Build(),
		},
		MenuItemDestructive: core.PartStyle{
			Base: core.NewStyle().
				Border(2, core.ColorDanger).
				Radius(4).
				PaddingX(8).
				PaddingY(6).
				TextColor(core.ColorDanger).
				Cursor(core.CursorPointer).
				HoverFunc(func(s *core.StyleBuilder) {
					s.Background(core.ColorDangerFill).BorderColor(core.ColorBorderStrong).TextColor(core.ColorDangerText)
				}).
				ActiveFunc(func(s *core.StyleBuilder) {
					s.Background(core.ColorDangerActive).BorderColor(core.ColorBorderStrong).TextColor(core.ColorDangerText)
				}).
				FocusFunc(func(s *core.StyleBuilder) { s.BorderColor(core.ColorFocus) }).
				DisabledFunc(func(s *core.StyleBuilder) { s.TextColor(core.ColorTextMuted).BorderColor(core.ColorBorder) }).
				Build(),
			Highlighted: core.NewStyle().
				Background(core.ColorDangerFill).
				BorderColor(core.ColorBorderStrong).
				TextColor(core.ColorDangerText).
				Build(),
		},
		SelectPopup:     popup,
		SelectOption:    highContrastSelectOptionPartStyle(),
		ComboboxPopup:   popup,
		ComboboxItem:    highContrastSelectOptionPartStyle(),
		CompletionPopup: popup,
		CompletionItem: core.PartStyle{
			Base: core.NewStyle().
				Border(2, core.Transparent).
				Radius(4).
				PaddingX(8).
				PaddingY(5).
				TextColor(core.ColorText).
				Cursor(core.CursorPointer).
				HoverFunc(func(s *core.StyleBuilder) { s.Background(core.ColorSurfaceHover).BorderColor(core.ColorBorderStrong) }).
				ActiveFunc(func(s *core.StyleBuilder) { s.Background(core.ColorSurfaceActive).BorderColor(core.ColorBorderStrong) }).
				FocusFunc(func(s *core.StyleBuilder) { s.BorderColor(core.ColorFocus) }).
				DisabledFunc(func(s *core.StyleBuilder) { s.TextColor(core.ColorTextMuted) }).
				Build(),
			Highlighted: core.NewStyle().
				Background(core.ColorSelection).
				BorderColor(core.ColorBorderStrong).
				TextColor(core.ColorText).
				Build(),
		},
		Tab: core.PartStyle{
			Base: core.NewStyle().
				Border(2, core.ColorBorder).
				Radius(6).
				PaddingX(12).
				PaddingY(6).
				TextColor(core.ColorTextMuted).
				Cursor(core.CursorPointer).
				HoverFunc(func(s *core.StyleBuilder) {
					s.Background(core.ColorSurfaceHover).BorderColor(core.ColorBorderStrong).TextColor(core.ColorText)
				}).
				ActiveFunc(func(s *core.StyleBuilder) {
					s.Background(core.ColorSurfaceActive).BorderColor(core.ColorBorderStrong).TextColor(core.ColorText)
				}).
				FocusFunc(func(s *core.StyleBuilder) { s.BorderColor(core.ColorFocus) }).
				DisabledFunc(func(s *core.StyleBuilder) { s.TextColor(core.ColorTextMuted).BorderColor(core.ColorBorder) }).
				Build(),
			Selected: core.NewStyle().
				Background(core.ColorSurface).
				BorderColor(core.ColorBorderStrong).
				TextColor(core.ColorText).
				HoverFunc(func(s *core.StyleBuilder) {
					s.Background(core.ColorSurface).BorderColor(core.ColorBorderStrong).TextColor(core.ColorText)
				}).
				Build(),
		},
		TabClose: core.PartStyle{
			Base: core.NewStyle().
				Border(2, core.ColorBorderStrong).
				Radius(4).
				Padding(2).
				TextColor(core.ColorText).
				Cursor(core.CursorPointer).
				HoverFunc(func(s *core.StyleBuilder) { s.Background(core.ColorSurfaceHover) }).
				ActiveFunc(func(s *core.StyleBuilder) { s.Background(core.ColorSurfaceActive) }).
				FocusFunc(func(s *core.StyleBuilder) { s.BorderColor(core.ColorFocus) }).
				DisabledFunc(func(s *core.StyleBuilder) { s.TextColor(core.ColorTextMuted).BorderColor(core.ColorBorder) }).
				Build(),
		},
		Segment: core.PartStyle{
			Base: core.NewStyle().
				Border(2, core.ColorBorder).
				Radius(5).
				PaddingX(10).
				PaddingY(5).
				TextColor(core.ColorTextMuted).
				Cursor(core.CursorPointer).
				HoverFunc(func(s *core.StyleBuilder) {
					s.Background(core.ColorSurfaceHover).BorderColor(core.ColorBorderStrong).TextColor(core.ColorText)
				}).
				ActiveFunc(func(s *core.StyleBuilder) {
					s.Background(core.ColorSurfaceActive).BorderColor(core.ColorBorderStrong).TextColor(core.ColorText)
				}).
				FocusFunc(func(s *core.StyleBuilder) { s.BorderColor(core.ColorFocus) }).
				DisabledFunc(func(s *core.StyleBuilder) { s.TextColor(core.ColorTextMuted).BorderColor(core.ColorBorder) }).
				Build(),
			Selected: core.NewStyle().
				Background(core.ColorSurface).
				BorderColor(core.ColorBorderStrong).
				TextColor(core.ColorText).
				HoverFunc(func(s *core.StyleBuilder) {
					s.Background(core.ColorSurface).BorderColor(core.ColorBorderStrong).TextColor(core.ColorText)
				}).
				Build(),
		},
		CheckboxBox: core.PartStyle{
			Base: core.NewStyle().
				DefaultBackground(core.ColorSurface).
				Border(2, core.ColorBorderStrong).
				Radius(4).
				HoverFunc(func(s *core.StyleBuilder) { s.Background(core.ColorSurfaceHover).BorderColor(core.ColorAccent) }).
				ActiveFunc(func(s *core.StyleBuilder) { s.Background(core.ColorSurfaceActive).BorderColor(core.ColorAccent) }).
				FocusFunc(func(s *core.StyleBuilder) { s.BorderColor(core.ColorFocus) }).
				DisabledFunc(func(s *core.StyleBuilder) { s.BorderColor(core.ColorBorder) }).
				Build(),
			Checked: core.NewStyle().
				Background(core.ColorAccentFill).
				BorderColor(core.ColorBorderStrong).
				TextColor(core.ColorAccentText).
				HoverFunc(func(s *core.StyleBuilder) { s.Background(core.ColorAccentHover).BorderColor(core.ColorBorderStrong) }).
				ActiveFunc(func(s *core.StyleBuilder) { s.Background(core.ColorAccentActive).BorderColor(core.ColorBorderStrong) }).
				Build(),
		},
		RadioCircle: core.PartStyle{
			Base: core.NewStyle().
				DefaultBackground(core.ColorSurface).
				Border(2, core.ColorBorderStrong).
				Radius(pillRadius).
				HoverFunc(func(s *core.StyleBuilder) { s.Background(core.ColorSurfaceHover).BorderColor(core.ColorAccent) }).
				ActiveFunc(func(s *core.StyleBuilder) { s.Background(core.ColorSurfaceActive).BorderColor(core.ColorAccent) }).
				FocusFunc(func(s *core.StyleBuilder) { s.BorderColor(core.ColorFocus) }).
				DisabledFunc(func(s *core.StyleBuilder) { s.BorderColor(core.ColorBorder) }).
				Build(),
			Checked: core.NewStyle().
				Background(core.ColorAccentFill).
				BorderColor(core.ColorBorderStrong).
				TextColor(core.ColorAccentText).
				HoverFunc(func(s *core.StyleBuilder) { s.Background(core.ColorAccentHover).BorderColor(core.ColorBorderStrong) }).
				ActiveFunc(func(s *core.StyleBuilder) { s.Background(core.ColorAccentActive).BorderColor(core.ColorBorderStrong) }).
				Build(),
		},
	})
}
