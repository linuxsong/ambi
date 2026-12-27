package theme_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/dev"
	"github.com/linuxsong/ambi/theme"
)

type slotEntry struct {
	name   string
	style  core.Style
	active bool
}

func flatten58Slots(o core.ComponentStylesOptions) []slotEntry {
	part := func(prefix string, p core.PartStyle, chk, sel, hi bool) []slotEntry {
		return []slotEntry{
			{prefix + ".Base", p.Base, true},
			{prefix + ".Checked", p.Checked, chk},
			{prefix + ".Selected", p.Selected, sel},
			{prefix + ".Highlighted", p.Highlighted, hi},
		}
	}
	slots := []slotEntry{
		{"Tooltip", o.Tooltip, true},
		{"Toast", o.Toast, true},
		{"DialogScrim", o.DialogScrim, true},
		{"DialogCard", o.DialogCard, true},
		{"SheetCard", o.SheetCard, true},
		{"PopoverCard", o.PopoverCard, true},
		{"MenuPopup", o.MenuPopup, true},
		{"SelectPopup", o.SelectPopup, true},
		{"ComboboxPopup", o.ComboboxPopup, true},
		{"CompletionPopup", o.CompletionPopup, true},
	}
	slots = append(slots, part("ToastAction", o.ToastAction, false, false, false)...)
	slots = append(slots, part("ToastClose", o.ToastClose, false, false, false)...)
	slots = append(slots, part("MenuItem", o.MenuItem, true, false, true)...)
	slots = append(slots, part("MenuItemDestructive", o.MenuItemDestructive, false, false, true)...)
	slots = append(slots, part("SelectOption", o.SelectOption, false, true, true)...)
	slots = append(slots, part("ComboboxItem", o.ComboboxItem, false, true, true)...)
	slots = append(slots, part("CompletionItem", o.CompletionItem, false, false, true)...)
	slots = append(slots, part("Tab", o.Tab, false, true, false)...)
	slots = append(slots, part("TabClose", o.TabClose, false, false, false)...)
	slots = append(slots, part("Segment", o.Segment, false, true, false)...)
	slots = append(slots, part("CheckboxBox", o.CheckboxBox, true, false, false)...)
	slots = append(slots, part("RadioCircle", o.RadioCircle, true, false, false)...)
	return slots
}

func componentStylesStructurallyEqual(a, b *core.ComponentStyles) bool {
	app := core.NewApp()
	app.SetComponentStyles(a)
	before := app.ComponentStyles()
	app.SetComponentStyles(b)
	// App.SetComponentStyles keeps the previous pointer iff componentStylesEqual(a, b) is true.
	return app.ComponentStyles() == before
}

func goldenDefaultOptions() core.ComponentStylesOptions {
	pill := float32(math.Inf(1))
	popup := core.NewStyle().DefaultBackground(core.ColorSurface).Border(1, core.ColorBorder).
		Radius(6).Padding(4).Elevation(core.ElevationFloating).TextColor(core.ColorText).Build()
	selOpt := core.PartStyle{
		Base: core.NewStyle().Radius(4).PaddingX(8).PaddingY(6).TextColor(core.ColorText).Cursor(core.CursorPointer).
			HoverFunc(func(s *core.StyleBuilder) { s.Background(core.ColorSurfaceHover) }).
			ActiveFunc(func(s *core.StyleBuilder) { s.Background(core.ColorSurfaceActive) }).
			FocusFunc(func(s *core.StyleBuilder) { s.BorderColor(core.ColorFocus) }).
			DisabledFunc(func(s *core.StyleBuilder) { s.Opacity(0.45) }).Build(),
		Selected:    core.NewStyle().Background(core.ColorSelection).TextColor(core.ColorText).Build(),
		Highlighted: core.NewStyle().Background(core.ColorSurfaceHover).Build(),
	}
	return core.ComponentStylesOptions{
		Tooltip: core.NewStyle().DefaultBackground(core.ColorSurface).Border(1, core.ColorBorder).Radius(4).PaddingX(8).PaddingY(4).Elevation(core.ElevationRaised).TextColor(core.ColorText).Build(),
		Toast:   core.NewStyle().DefaultBackground(core.ColorSurface).Border(1, core.ColorBorder).Radius(8).PaddingX(12).PaddingY(10).Elevation(core.ElevationFloating).TextColor(core.ColorText).Build(),
		ToastAction: core.PartStyle{
			Base: core.NewStyle().Radius(4).PaddingX(8).PaddingY(4).TextColor(core.ColorAccent).Cursor(core.CursorPointer).
				HoverFunc(func(s *core.StyleBuilder) { s.Background(core.ColorSurfaceHover) }).
				ActiveFunc(func(s *core.StyleBuilder) { s.Background(core.ColorSurfaceActive) }).
				FocusFunc(func(s *core.StyleBuilder) { s.BorderColor(core.ColorFocus) }).
				DisabledFunc(func(s *core.StyleBuilder) { s.Opacity(0.45) }).Build(),
		},
		ToastClose: core.PartStyle{
			Base: core.NewStyle().Radius(4).Padding(4).TextColor(core.ColorTextMuted).Cursor(core.CursorPointer).
				HoverFunc(func(s *core.StyleBuilder) { s.Background(core.ColorSurfaceHover).TextColor(core.ColorText) }).
				ActiveFunc(func(s *core.StyleBuilder) { s.Background(core.ColorSurfaceActive).TextColor(core.ColorText) }).
				FocusFunc(func(s *core.StyleBuilder) { s.BorderColor(core.ColorFocus) }).
				DisabledFunc(func(s *core.StyleBuilder) { s.Opacity(0.45) }).Build(),
		},
		DialogScrim: core.NewStyle().Background(core.ColorScrim).Build(),
		DialogCard:  core.NewStyle().DefaultBackground(core.ColorSurface).Radius(12).Padding(20).Elevation(core.ElevationModal).TextColor(core.ColorText).Build(),
		SheetCard:   core.NewStyle().DefaultBackground(core.ColorSurface).BorderColor(core.ColorBorder).Padding(16).Elevation(core.ElevationModal).TextColor(core.ColorText).Build(),
		PopoverCard: core.NewStyle().DefaultBackground(core.ColorSurface).Border(1, core.ColorBorder).Radius(6).Padding(12).Elevation(core.ElevationFloating).TextColor(core.ColorText).Build(),
		MenuPopup:   popup,
		MenuItem: core.PartStyle{
			Base: core.NewStyle().Radius(4).PaddingX(8).PaddingY(6).TextColor(core.ColorText).Cursor(core.CursorPointer).
				HoverFunc(func(s *core.StyleBuilder) { s.Background(core.ColorSurfaceHover) }).
				ActiveFunc(func(s *core.StyleBuilder) { s.Background(core.ColorSurfaceActive) }).
				FocusFunc(func(s *core.StyleBuilder) { s.BorderColor(core.ColorFocus) }).
				DisabledFunc(func(s *core.StyleBuilder) { s.Opacity(0.45) }).Build(),
			Checked:     core.NewStyle().TextColor(core.ColorAccent).Build(),
			Highlighted: core.NewStyle().Background(core.ColorSurfaceHover).Build(),
		},
		MenuItemDestructive: core.PartStyle{
			Base: core.NewStyle().Radius(4).PaddingX(8).PaddingY(6).TextColor(core.ColorDanger).Cursor(core.CursorPointer).
				HoverFunc(func(s *core.StyleBuilder) { s.Background(core.ColorDangerFill).TextColor(core.ColorDangerText) }).
				ActiveFunc(func(s *core.StyleBuilder) { s.Background(core.ColorDangerActive).TextColor(core.ColorDangerText) }).
				FocusFunc(func(s *core.StyleBuilder) { s.BorderColor(core.ColorFocus) }).
				DisabledFunc(func(s *core.StyleBuilder) { s.Opacity(0.45) }).Build(),
			Highlighted: core.NewStyle().Background(core.ColorDangerFill).TextColor(core.ColorDangerText).Build(),
		},
		SelectPopup:     popup,
		SelectOption:    selOpt,
		ComboboxPopup:   popup,
		ComboboxItem:    selOpt,
		CompletionPopup: popup,
		CompletionItem: core.PartStyle{
			Base: core.NewStyle().Radius(4).PaddingX(8).PaddingY(5).TextColor(core.ColorText).Cursor(core.CursorPointer).
				HoverFunc(func(s *core.StyleBuilder) { s.Background(core.ColorSurfaceHover) }).
				ActiveFunc(func(s *core.StyleBuilder) { s.Background(core.ColorSurfaceActive) }).
				FocusFunc(func(s *core.StyleBuilder) { s.BorderColor(core.ColorFocus) }).
				DisabledFunc(func(s *core.StyleBuilder) { s.Opacity(0.45) }).Build(),
			Highlighted: core.NewStyle().Background(core.ColorSelection).TextColor(core.ColorText).Build(),
		},
		Tab: core.PartStyle{
			Base: core.NewStyle().Radius(6).PaddingX(12).PaddingY(6).TextColor(core.ColorTextMuted).Cursor(core.CursorPointer).
				HoverFunc(func(s *core.StyleBuilder) { s.Background(core.ColorSurfaceHover).TextColor(core.ColorText) }).
				ActiveFunc(func(s *core.StyleBuilder) { s.Background(core.ColorSurfaceActive).TextColor(core.ColorText) }).
				FocusFunc(func(s *core.StyleBuilder) { s.BorderColor(core.ColorFocus) }).
				DisabledFunc(func(s *core.StyleBuilder) { s.Opacity(0.45) }).Build(),
			Selected: core.NewStyle().Background(core.ColorSurface).TextColor(core.ColorText).
				HoverFunc(func(s *core.StyleBuilder) { s.Background(core.ColorSurface).TextColor(core.ColorText) }).Build(),
		},
		TabClose: core.PartStyle{
			Base: core.NewStyle().Radius(4).Padding(2).TextColor(core.ColorTextMuted).Cursor(core.CursorPointer).
				HoverFunc(func(s *core.StyleBuilder) { s.Background(core.ColorSurfaceHover).TextColor(core.ColorText) }).
				ActiveFunc(func(s *core.StyleBuilder) { s.Background(core.ColorSurfaceActive).TextColor(core.ColorText) }).
				FocusFunc(func(s *core.StyleBuilder) { s.BorderColor(core.ColorFocus) }).
				DisabledFunc(func(s *core.StyleBuilder) { s.Opacity(0.45) }).Build(),
		},
		Segment: core.PartStyle{
			Base: core.NewStyle().Radius(5).PaddingX(10).PaddingY(5).TextColor(core.ColorTextMuted).Cursor(core.CursorPointer).
				HoverFunc(func(s *core.StyleBuilder) { s.Background(core.ColorSurfaceHover).TextColor(core.ColorText) }).
				ActiveFunc(func(s *core.StyleBuilder) { s.Background(core.ColorSurfaceActive).TextColor(core.ColorText) }).
				FocusFunc(func(s *core.StyleBuilder) { s.BorderColor(core.ColorFocus) }).
				DisabledFunc(func(s *core.StyleBuilder) { s.Opacity(0.45) }).Build(),
			Selected: core.NewStyle().Background(core.ColorSurface).TextColor(core.ColorText).
				HoverFunc(func(s *core.StyleBuilder) { s.Background(core.ColorSurface).TextColor(core.ColorText) }).Build(),
		},
		CheckboxBox: core.PartStyle{
			Base: core.NewStyle().DefaultBackground(core.ColorSurface).Border(1, core.ColorBorderStrong).Radius(4).
				HoverFunc(func(s *core.StyleBuilder) { s.BorderColor(core.ColorAccent) }).
				ActiveFunc(func(s *core.StyleBuilder) { s.Background(core.ColorSurfaceActive) }).
				FocusFunc(func(s *core.StyleBuilder) { s.BorderColor(core.ColorFocus) }).
				DisabledFunc(func(s *core.StyleBuilder) { s.Opacity(0.45) }).Build(),
			Checked: core.NewStyle().Background(core.ColorAccentFill).BorderColor(core.ColorAccentFill).TextColor(core.ColorAccentText).
				HoverFunc(func(s *core.StyleBuilder) { s.Background(core.ColorAccentHover).BorderColor(core.ColorAccentHover) }).
				ActiveFunc(func(s *core.StyleBuilder) { s.Background(core.ColorAccentActive).BorderColor(core.ColorAccentActive) }).Build(),
		},
		RadioCircle: core.PartStyle{
			Base: core.NewStyle().DefaultBackground(core.ColorSurface).Border(1, core.ColorBorderStrong).Radius(pill).
				HoverFunc(func(s *core.StyleBuilder) { s.BorderColor(core.ColorAccent) }).
				ActiveFunc(func(s *core.StyleBuilder) { s.Background(core.ColorSurfaceActive) }).
				FocusFunc(func(s *core.StyleBuilder) { s.BorderColor(core.ColorFocus) }).
				DisabledFunc(func(s *core.StyleBuilder) { s.Opacity(0.45) }).Build(),
			Checked: core.NewStyle().Background(core.ColorAccentFill).BorderColor(core.ColorAccentFill).TextColor(core.ColorAccentText).
				HoverFunc(func(s *core.StyleBuilder) { s.Background(core.ColorAccentHover).BorderColor(core.ColorAccentHover) }).
				ActiveFunc(func(s *core.StyleBuilder) { s.Background(core.ColorAccentActive).BorderColor(core.ColorAccentActive) }).Build(),
		},
	}
}

func goldenCompactOptions() core.ComponentStylesOptions {
	pill := float32(math.Inf(1))
	popup := core.NewStyle().DefaultBackground(core.ColorSurface).Border(1, core.ColorBorder).
		Radius(4).Padding(2).Elevation(core.ElevationFloating).TextColor(core.ColorText).Build()
	selOpt := core.PartStyle{
		Base: core.NewStyle().Radius(3).PaddingX(6).PaddingY(3).TextColor(core.ColorText).Cursor(core.CursorPointer).
			HoverFunc(func(s *core.StyleBuilder) { s.Background(core.ColorSurfaceHover) }).
			ActiveFunc(func(s *core.StyleBuilder) { s.Background(core.ColorSurfaceActive) }).
			FocusFunc(func(s *core.StyleBuilder) { s.BorderColor(core.ColorFocus) }).
			DisabledFunc(func(s *core.StyleBuilder) { s.Opacity(0.45) }).Build(),
		Selected:    core.NewStyle().Background(core.ColorSelection).TextColor(core.ColorText).Build(),
		Highlighted: core.NewStyle().Background(core.ColorSurfaceHover).Build(),
	}
	return core.ComponentStylesOptions{
		Tooltip: core.NewStyle().DefaultBackground(core.ColorSurface).Border(1, core.ColorBorder).Radius(3).PaddingX(6).PaddingY(3).Elevation(core.ElevationRaised).TextColor(core.ColorText).Build(),
		Toast:   core.NewStyle().DefaultBackground(core.ColorSurface).Border(1, core.ColorBorder).Radius(6).PaddingX(10).PaddingY(6).Elevation(core.ElevationFloating).TextColor(core.ColorText).Build(),
		ToastAction: core.PartStyle{
			Base: core.NewStyle().Radius(3).PaddingX(6).PaddingY(2).TextColor(core.ColorAccent).Cursor(core.CursorPointer).
				HoverFunc(func(s *core.StyleBuilder) { s.Background(core.ColorSurfaceHover) }).
				ActiveFunc(func(s *core.StyleBuilder) { s.Background(core.ColorSurfaceActive) }).
				FocusFunc(func(s *core.StyleBuilder) { s.BorderColor(core.ColorFocus) }).
				DisabledFunc(func(s *core.StyleBuilder) { s.Opacity(0.45) }).Build(),
		},
		ToastClose: core.PartStyle{
			Base: core.NewStyle().Radius(3).Padding(2).TextColor(core.ColorTextMuted).Cursor(core.CursorPointer).
				HoverFunc(func(s *core.StyleBuilder) { s.Background(core.ColorSurfaceHover).TextColor(core.ColorText) }).
				ActiveFunc(func(s *core.StyleBuilder) { s.Background(core.ColorSurfaceActive).TextColor(core.ColorText) }).
				FocusFunc(func(s *core.StyleBuilder) { s.BorderColor(core.ColorFocus) }).
				DisabledFunc(func(s *core.StyleBuilder) { s.Opacity(0.45) }).Build(),
		},
		DialogScrim: core.NewStyle().Background(core.ColorScrim).Build(),
		DialogCard:  core.NewStyle().DefaultBackground(core.ColorSurface).Radius(8).Padding(14).Elevation(core.ElevationModal).TextColor(core.ColorText).Build(),
		SheetCard:   core.NewStyle().DefaultBackground(core.ColorSurface).BorderColor(core.ColorBorder).Padding(12).Elevation(core.ElevationModal).TextColor(core.ColorText).Build(),
		PopoverCard: core.NewStyle().DefaultBackground(core.ColorSurface).Border(1, core.ColorBorder).Radius(4).Padding(8).Elevation(core.ElevationFloating).TextColor(core.ColorText).Build(),
		MenuPopup:   popup,
		MenuItem: core.PartStyle{
			Base: core.NewStyle().Radius(3).PaddingX(6).PaddingY(3).TextColor(core.ColorText).Cursor(core.CursorPointer).
				HoverFunc(func(s *core.StyleBuilder) { s.Background(core.ColorSurfaceHover) }).
				ActiveFunc(func(s *core.StyleBuilder) { s.Background(core.ColorSurfaceActive) }).
				FocusFunc(func(s *core.StyleBuilder) { s.BorderColor(core.ColorFocus) }).
				DisabledFunc(func(s *core.StyleBuilder) { s.Opacity(0.45) }).Build(),
			Checked:     core.NewStyle().TextColor(core.ColorAccent).Build(),
			Highlighted: core.NewStyle().Background(core.ColorSurfaceHover).Build(),
		},
		MenuItemDestructive: core.PartStyle{
			Base: core.NewStyle().Radius(3).PaddingX(6).PaddingY(3).TextColor(core.ColorDanger).Cursor(core.CursorPointer).
				HoverFunc(func(s *core.StyleBuilder) { s.Background(core.ColorDangerFill).TextColor(core.ColorDangerText) }).
				ActiveFunc(func(s *core.StyleBuilder) { s.Background(core.ColorDangerActive).TextColor(core.ColorDangerText) }).
				FocusFunc(func(s *core.StyleBuilder) { s.BorderColor(core.ColorFocus) }).
				DisabledFunc(func(s *core.StyleBuilder) { s.Opacity(0.45) }).Build(),
			Highlighted: core.NewStyle().Background(core.ColorDangerFill).TextColor(core.ColorDangerText).Build(),
		},
		SelectPopup:     popup,
		SelectOption:    selOpt,
		ComboboxPopup:   popup,
		ComboboxItem:    selOpt,
		CompletionPopup: popup,
		CompletionItem: core.PartStyle{
			Base: core.NewStyle().Radius(3).PaddingX(6).PaddingY(3).TextColor(core.ColorText).Cursor(core.CursorPointer).
				HoverFunc(func(s *core.StyleBuilder) { s.Background(core.ColorSurfaceHover) }).
				ActiveFunc(func(s *core.StyleBuilder) { s.Background(core.ColorSurfaceActive) }).
				FocusFunc(func(s *core.StyleBuilder) { s.BorderColor(core.ColorFocus) }).
				DisabledFunc(func(s *core.StyleBuilder) { s.Opacity(0.45) }).Build(),
			Highlighted: core.NewStyle().Background(core.ColorSelection).TextColor(core.ColorText).Build(),
		},
		Tab: core.PartStyle{
			Base: core.NewStyle().Radius(4).PaddingX(8).PaddingY(4).TextColor(core.ColorTextMuted).Cursor(core.CursorPointer).
				HoverFunc(func(s *core.StyleBuilder) { s.Background(core.ColorSurfaceHover).TextColor(core.ColorText) }).
				ActiveFunc(func(s *core.StyleBuilder) { s.Background(core.ColorSurfaceActive).TextColor(core.ColorText) }).
				FocusFunc(func(s *core.StyleBuilder) { s.BorderColor(core.ColorFocus) }).
				DisabledFunc(func(s *core.StyleBuilder) { s.Opacity(0.45) }).Build(),
			Selected: core.NewStyle().Background(core.ColorSurface).TextColor(core.ColorText).
				HoverFunc(func(s *core.StyleBuilder) { s.Background(core.ColorSurface).TextColor(core.ColorText) }).Build(),
		},
		TabClose: core.PartStyle{
			Base: core.NewStyle().Radius(3).Padding(1).TextColor(core.ColorTextMuted).Cursor(core.CursorPointer).
				HoverFunc(func(s *core.StyleBuilder) { s.Background(core.ColorSurfaceHover).TextColor(core.ColorText) }).
				ActiveFunc(func(s *core.StyleBuilder) { s.Background(core.ColorSurfaceActive).TextColor(core.ColorText) }).
				FocusFunc(func(s *core.StyleBuilder) { s.BorderColor(core.ColorFocus) }).
				DisabledFunc(func(s *core.StyleBuilder) { s.Opacity(0.45) }).Build(),
		},
		Segment: core.PartStyle{
			Base: core.NewStyle().Radius(4).PaddingX(8).PaddingY(3).TextColor(core.ColorTextMuted).Cursor(core.CursorPointer).
				HoverFunc(func(s *core.StyleBuilder) { s.Background(core.ColorSurfaceHover).TextColor(core.ColorText) }).
				ActiveFunc(func(s *core.StyleBuilder) { s.Background(core.ColorSurfaceActive).TextColor(core.ColorText) }).
				FocusFunc(func(s *core.StyleBuilder) { s.BorderColor(core.ColorFocus) }).
				DisabledFunc(func(s *core.StyleBuilder) { s.Opacity(0.45) }).Build(),
			Selected: core.NewStyle().Background(core.ColorSurface).TextColor(core.ColorText).
				HoverFunc(func(s *core.StyleBuilder) { s.Background(core.ColorSurface).TextColor(core.ColorText) }).Build(),
		},
		CheckboxBox: core.PartStyle{
			Base: core.NewStyle().DefaultBackground(core.ColorSurface).Border(1, core.ColorBorderStrong).Radius(3).
				HoverFunc(func(s *core.StyleBuilder) { s.BorderColor(core.ColorAccent) }).
				ActiveFunc(func(s *core.StyleBuilder) { s.Background(core.ColorSurfaceActive) }).
				FocusFunc(func(s *core.StyleBuilder) { s.BorderColor(core.ColorFocus) }).
				DisabledFunc(func(s *core.StyleBuilder) { s.Opacity(0.45) }).Build(),
			Checked: core.NewStyle().Background(core.ColorAccentFill).BorderColor(core.ColorAccentFill).TextColor(core.ColorAccentText).
				HoverFunc(func(s *core.StyleBuilder) { s.Background(core.ColorAccentHover).BorderColor(core.ColorAccentHover) }).
				ActiveFunc(func(s *core.StyleBuilder) { s.Background(core.ColorAccentActive).BorderColor(core.ColorAccentActive) }).Build(),
		},
		RadioCircle: core.PartStyle{
			Base: core.NewStyle().DefaultBackground(core.ColorSurface).Border(1, core.ColorBorderStrong).Radius(pill).
				HoverFunc(func(s *core.StyleBuilder) { s.BorderColor(core.ColorAccent) }).
				ActiveFunc(func(s *core.StyleBuilder) { s.Background(core.ColorSurfaceActive) }).
				FocusFunc(func(s *core.StyleBuilder) { s.BorderColor(core.ColorFocus) }).
				DisabledFunc(func(s *core.StyleBuilder) { s.Opacity(0.45) }).Build(),
			Checked: core.NewStyle().Background(core.ColorAccentFill).BorderColor(core.ColorAccentFill).TextColor(core.ColorAccentText).
				HoverFunc(func(s *core.StyleBuilder) { s.Background(core.ColorAccentHover).BorderColor(core.ColorAccentHover) }).
				ActiveFunc(func(s *core.StyleBuilder) { s.Background(core.ColorAccentActive).BorderColor(core.ColorAccentActive) }).Build(),
		},
	}
}

func goldenHighContrastOptions() core.ComponentStylesOptions {
	pill := float32(math.Inf(1))
	popup := core.NewStyle().DefaultBackground(core.ColorSurface).Border(2, core.ColorBorderStrong).
		Radius(6).Padding(4).Elevation(core.ElevationNone).TextColor(core.ColorText).Build()
	selOpt := core.PartStyle{
		Base: core.NewStyle().Border(2, core.Transparent).Radius(4).PaddingX(8).PaddingY(6).TextColor(core.ColorText).Cursor(core.CursorPointer).
			HoverFunc(func(s *core.StyleBuilder) { s.Background(core.ColorSurfaceHover).BorderColor(core.ColorBorderStrong) }).
			ActiveFunc(func(s *core.StyleBuilder) { s.Background(core.ColorSurfaceActive).BorderColor(core.ColorBorderStrong) }).
			FocusFunc(func(s *core.StyleBuilder) { s.BorderColor(core.ColorFocus) }).
			DisabledFunc(func(s *core.StyleBuilder) { s.TextColor(core.ColorTextMuted) }).Build(),
		Selected:    core.NewStyle().Background(core.ColorSelection).BorderColor(core.ColorBorderStrong).TextColor(core.ColorText).Build(),
		Highlighted: core.NewStyle().Background(core.ColorSurfaceHover).BorderColor(core.ColorBorderStrong).Build(),
	}
	return core.ComponentStylesOptions{
		Tooltip: core.NewStyle().DefaultBackground(core.ColorSurface).Border(2, core.ColorBorderStrong).Radius(4).PaddingX(8).PaddingY(4).Elevation(core.ElevationNone).TextColor(core.ColorText).Build(),
		Toast:   core.NewStyle().DefaultBackground(core.ColorSurface).Border(2, core.ColorBorderStrong).Radius(8).PaddingX(12).PaddingY(10).Elevation(core.ElevationNone).TextColor(core.ColorText).Build(),
		ToastAction: core.PartStyle{
			Base: core.NewStyle().Border(2, core.ColorBorderStrong).Radius(4).PaddingX(8).PaddingY(4).TextColor(core.ColorAccent).Cursor(core.CursorPointer).
				HoverFunc(func(s *core.StyleBuilder) { s.Background(core.ColorSurfaceHover) }).
				ActiveFunc(func(s *core.StyleBuilder) { s.Background(core.ColorSurfaceActive) }).
				FocusFunc(func(s *core.StyleBuilder) { s.BorderColor(core.ColorFocus) }).
				DisabledFunc(func(s *core.StyleBuilder) { s.TextColor(core.ColorTextMuted).BorderColor(core.ColorBorder) }).Build(),
		},
		ToastClose: core.PartStyle{
			Base: core.NewStyle().Border(2, core.ColorBorderStrong).Radius(4).Padding(4).TextColor(core.ColorText).Cursor(core.CursorPointer).
				HoverFunc(func(s *core.StyleBuilder) { s.Background(core.ColorSurfaceHover) }).
				ActiveFunc(func(s *core.StyleBuilder) { s.Background(core.ColorSurfaceActive) }).
				FocusFunc(func(s *core.StyleBuilder) { s.BorderColor(core.ColorFocus) }).
				DisabledFunc(func(s *core.StyleBuilder) { s.TextColor(core.ColorTextMuted).BorderColor(core.ColorBorder) }).Build(),
		},
		DialogScrim: core.NewStyle().Background(core.ColorScrim).Build(),
		DialogCard:  core.NewStyle().DefaultBackground(core.ColorSurface).Border(2, core.ColorBorderStrong).Radius(12).Padding(20).Elevation(core.ElevationNone).TextColor(core.ColorText).Build(),
		SheetCard:   core.NewStyle().DefaultBackground(core.ColorSurface).BorderColor(core.ColorBorderStrong).Padding(16).Elevation(core.ElevationNone).TextColor(core.ColorText).Build(),
		PopoverCard: core.NewStyle().DefaultBackground(core.ColorSurface).Border(2, core.ColorBorderStrong).Radius(6).Padding(12).Elevation(core.ElevationNone).TextColor(core.ColorText).Build(),
		MenuPopup:   popup,
		MenuItem: core.PartStyle{
			Base: core.NewStyle().Border(2, core.Transparent).Radius(4).PaddingX(8).PaddingY(6).TextColor(core.ColorText).Cursor(core.CursorPointer).
				HoverFunc(func(s *core.StyleBuilder) { s.Background(core.ColorSurfaceHover).BorderColor(core.ColorBorderStrong) }).
				ActiveFunc(func(s *core.StyleBuilder) { s.Background(core.ColorSurfaceActive).BorderColor(core.ColorBorderStrong) }).
				FocusFunc(func(s *core.StyleBuilder) { s.BorderColor(core.ColorFocus) }).
				DisabledFunc(func(s *core.StyleBuilder) { s.TextColor(core.ColorTextMuted) }).Build(),
			Checked:     core.NewStyle().TextColor(core.ColorAccent).Build(),
			Highlighted: core.NewStyle().Background(core.ColorSelection).BorderColor(core.ColorBorderStrong).TextColor(core.ColorText).Build(),
		},
		MenuItemDestructive: core.PartStyle{
			Base: core.NewStyle().Border(2, core.ColorDanger).Radius(4).PaddingX(8).PaddingY(6).TextColor(core.ColorDanger).Cursor(core.CursorPointer).
				HoverFunc(func(s *core.StyleBuilder) {
					s.Background(core.ColorDangerFill).BorderColor(core.ColorBorderStrong).TextColor(core.ColorDangerText)
				}).
				ActiveFunc(func(s *core.StyleBuilder) {
					s.Background(core.ColorDangerActive).BorderColor(core.ColorBorderStrong).TextColor(core.ColorDangerText)
				}).
				FocusFunc(func(s *core.StyleBuilder) { s.BorderColor(core.ColorFocus) }).
				DisabledFunc(func(s *core.StyleBuilder) { s.TextColor(core.ColorTextMuted).BorderColor(core.ColorBorder) }).Build(),
			Highlighted: core.NewStyle().Background(core.ColorDangerFill).BorderColor(core.ColorBorderStrong).TextColor(core.ColorDangerText).Build(),
		},
		SelectPopup:     popup,
		SelectOption:    selOpt,
		ComboboxPopup:   popup,
		ComboboxItem:    selOpt,
		CompletionPopup: popup,
		CompletionItem: core.PartStyle{
			Base: core.NewStyle().Border(2, core.Transparent).Radius(4).PaddingX(8).PaddingY(5).TextColor(core.ColorText).Cursor(core.CursorPointer).
				HoverFunc(func(s *core.StyleBuilder) { s.Background(core.ColorSurfaceHover).BorderColor(core.ColorBorderStrong) }).
				ActiveFunc(func(s *core.StyleBuilder) { s.Background(core.ColorSurfaceActive).BorderColor(core.ColorBorderStrong) }).
				FocusFunc(func(s *core.StyleBuilder) { s.BorderColor(core.ColorFocus) }).
				DisabledFunc(func(s *core.StyleBuilder) { s.TextColor(core.ColorTextMuted) }).Build(),
			Highlighted: core.NewStyle().Background(core.ColorSelection).BorderColor(core.ColorBorderStrong).TextColor(core.ColorText).Build(),
		},
		Tab: core.PartStyle{
			Base: core.NewStyle().Border(2, core.ColorBorder).Radius(6).PaddingX(12).PaddingY(6).TextColor(core.ColorTextMuted).Cursor(core.CursorPointer).
				HoverFunc(func(s *core.StyleBuilder) {
					s.Background(core.ColorSurfaceHover).BorderColor(core.ColorBorderStrong).TextColor(core.ColorText)
				}).
				ActiveFunc(func(s *core.StyleBuilder) {
					s.Background(core.ColorSurfaceActive).BorderColor(core.ColorBorderStrong).TextColor(core.ColorText)
				}).
				FocusFunc(func(s *core.StyleBuilder) { s.BorderColor(core.ColorFocus) }).
				DisabledFunc(func(s *core.StyleBuilder) { s.TextColor(core.ColorTextMuted).BorderColor(core.ColorBorder) }).Build(),
			Selected: core.NewStyle().Background(core.ColorSurface).BorderColor(core.ColorBorderStrong).TextColor(core.ColorText).
				HoverFunc(func(s *core.StyleBuilder) {
					s.Background(core.ColorSurface).BorderColor(core.ColorBorderStrong).TextColor(core.ColorText)
				}).Build(),
		},
		TabClose: core.PartStyle{
			Base: core.NewStyle().Border(2, core.ColorBorderStrong).Radius(4).Padding(2).TextColor(core.ColorText).Cursor(core.CursorPointer).
				HoverFunc(func(s *core.StyleBuilder) { s.Background(core.ColorSurfaceHover) }).
				ActiveFunc(func(s *core.StyleBuilder) { s.Background(core.ColorSurfaceActive) }).
				FocusFunc(func(s *core.StyleBuilder) { s.BorderColor(core.ColorFocus) }).
				DisabledFunc(func(s *core.StyleBuilder) { s.TextColor(core.ColorTextMuted).BorderColor(core.ColorBorder) }).Build(),
		},
		Segment: core.PartStyle{
			Base: core.NewStyle().Border(2, core.ColorBorder).Radius(5).PaddingX(10).PaddingY(5).TextColor(core.ColorTextMuted).Cursor(core.CursorPointer).
				HoverFunc(func(s *core.StyleBuilder) {
					s.Background(core.ColorSurfaceHover).BorderColor(core.ColorBorderStrong).TextColor(core.ColorText)
				}).
				ActiveFunc(func(s *core.StyleBuilder) {
					s.Background(core.ColorSurfaceActive).BorderColor(core.ColorBorderStrong).TextColor(core.ColorText)
				}).
				FocusFunc(func(s *core.StyleBuilder) { s.BorderColor(core.ColorFocus) }).
				DisabledFunc(func(s *core.StyleBuilder) { s.TextColor(core.ColorTextMuted).BorderColor(core.ColorBorder) }).Build(),
			Selected: core.NewStyle().Background(core.ColorSurface).BorderColor(core.ColorBorderStrong).TextColor(core.ColorText).
				HoverFunc(func(s *core.StyleBuilder) {
					s.Background(core.ColorSurface).BorderColor(core.ColorBorderStrong).TextColor(core.ColorText)
				}).Build(),
		},
		CheckboxBox: core.PartStyle{
			Base: core.NewStyle().DefaultBackground(core.ColorSurface).Border(2, core.ColorBorderStrong).Radius(4).
				HoverFunc(func(s *core.StyleBuilder) { s.Background(core.ColorSurfaceHover).BorderColor(core.ColorAccent) }).
				ActiveFunc(func(s *core.StyleBuilder) { s.Background(core.ColorSurfaceActive).BorderColor(core.ColorAccent) }).
				FocusFunc(func(s *core.StyleBuilder) { s.BorderColor(core.ColorFocus) }).
				DisabledFunc(func(s *core.StyleBuilder) { s.BorderColor(core.ColorBorder) }).Build(),
			Checked: core.NewStyle().Background(core.ColorAccentFill).BorderColor(core.ColorBorderStrong).TextColor(core.ColorAccentText).
				HoverFunc(func(s *core.StyleBuilder) { s.Background(core.ColorAccentHover).BorderColor(core.ColorBorderStrong) }).
				ActiveFunc(func(s *core.StyleBuilder) { s.Background(core.ColorAccentActive).BorderColor(core.ColorBorderStrong) }).Build(),
		},
		RadioCircle: core.PartStyle{
			Base: core.NewStyle().DefaultBackground(core.ColorSurface).Border(2, core.ColorBorderStrong).Radius(pill).
				HoverFunc(func(s *core.StyleBuilder) { s.Background(core.ColorSurfaceHover).BorderColor(core.ColorAccent) }).
				ActiveFunc(func(s *core.StyleBuilder) { s.Background(core.ColorSurfaceActive).BorderColor(core.ColorAccent) }).
				FocusFunc(func(s *core.StyleBuilder) { s.BorderColor(core.ColorFocus) }).
				DisabledFunc(func(s *core.StyleBuilder) { s.BorderColor(core.ColorBorder) }).Build(),
			Checked: core.NewStyle().Background(core.ColorAccentFill).BorderColor(core.ColorBorderStrong).TextColor(core.ColorAccentText).
				HoverFunc(func(s *core.StyleBuilder) { s.Background(core.ColorAccentHover).BorderColor(core.ColorBorderStrong) }).
				ActiveFunc(func(s *core.StyleBuilder) { s.Background(core.ColorAccentActive).BorderColor(core.ColorBorderStrong) }).Build(),
		},
	}
}

func TestComponentStylesPresetsExact58SlotMatrix(t *testing.T) {
	t.Parallel()

	// Self-test equality detector: mutating 1 property (or sDefaultBg->sBg) must report unequal.
	mutated := goldenDefaultOptions()
	mutated.Tooltip = core.NewStyle().Background(core.ColorSurface).Border(1, core.ColorBorder).
		Radius(4).PaddingX(8).PaddingY(4).Elevation(core.ElevationRaised).TextColor(core.ColorText).Build()
	if componentStylesStructurallyEqual(theme.DefaultComponentStyles(), core.NewComponentStyles(mutated)) {
		t.Fatal("self-check failed: Background vs DefaultBackground mismatch was not detected")
	}

	cases := []struct {
		name  string
		build func() *core.ComponentStyles
		want  core.ComponentStylesOptions
	}{
		{"Default", theme.DefaultComponentStyles, goldenDefaultOptions()},
		{"Compact", theme.CompactComponentStyles, goldenCompactOptions()},
		{"HighContrast", theme.HighContrastComponentStyles, goldenHighContrastOptions()},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := tc.build()
			if got == nil {
				t.Fatal("preset returned nil")
			}
			if got != tc.build() {
				t.Fatal("preset did not return cached pointer across repeated calls")
			}

			slots := flatten58Slots(got.Options())
			if len(slots) != 58 {
				t.Fatalf("expected 58 slots, got %d", len(slots))
			}
			activeCount, zeroCount := 0, 0
			for _, sl := range slots {
				if sl.active {
					activeCount++
					if sl.style.IsZero() {
						t.Errorf("active slot %s must be non-zero", sl.name)
					}
				} else {
					zeroCount++
					if !sl.style.IsZero() {
						t.Errorf("inactive slot %s must be strictly zero", sl.name)
					}
				}
			}
			if activeCount != 34 || zeroCount != 24 {
				t.Fatalf("slot partition = %d active / %d zero, want 34 / 24", activeCount, zeroCount)
			}

			// Structural equality against complete 58-slot golden options (including all interaction states).
			wantHandle := core.NewComponentStyles(tc.want)
			if !componentStylesStructurallyEqual(got, wantHandle) {
				// Diagnose exact mismatched slot(s) for crystal-clear failure output.
				wantSlots := flatten58Slots(tc.want)
				for i := range slots {
					a := core.NewComponentStyles(core.ComponentStylesOptions{Tooltip: slots[i].style})
					b := core.NewComponentStyles(core.ComponentStylesOptions{Tooltip: wantSlots[i].style})
					if !componentStylesStructurallyEqual(a, b) {
						t.Errorf("slot %s diverges from golden specification", slots[i].name)
					}
				}
				t.Fatalf("%s preset does not match golden 58-slot specification", tc.name)
			}
		})
	}
}

func TestComponentStylesPresetsZeroInteractionLayoutJitter(t *testing.T) {
	t.Parallel()

	type partSpec struct {
		name  string
		part  core.PartStyle
		flags []core.PartStyleFlags
	}
	collectParts := func(o core.ComponentStylesOptions) []partSpec {
		return []partSpec{
			{"ToastAction", o.ToastAction, []core.PartStyleFlags{0}},
			{"ToastClose", o.ToastClose, []core.PartStyleFlags{0}},
			{"MenuItem", o.MenuItem, []core.PartStyleFlags{0, core.PartChecked, core.PartHighlighted}},
			{"MenuItemDestructive", o.MenuItemDestructive, []core.PartStyleFlags{0, core.PartHighlighted}},
			{"SelectOption", o.SelectOption, []core.PartStyleFlags{0, core.PartSelected, core.PartHighlighted}},
			{"ComboboxItem", o.ComboboxItem, []core.PartStyleFlags{0, core.PartSelected, core.PartHighlighted}},
			{"CompletionItem", o.CompletionItem, []core.PartStyleFlags{0, core.PartHighlighted}},
			{"Tab", o.Tab, []core.PartStyleFlags{0, core.PartSelected | core.PartNoSelectedBaseHover}},
			{"TabClose", o.TabClose, []core.PartStyleFlags{0}},
			{"Segment", o.Segment, []core.PartStyleFlags{0, core.PartSelected | core.PartNoSelectedBaseHover}},
			{"CheckboxBox", o.CheckboxBox, []core.PartStyleFlags{0, core.PartChecked}},
			{"RadioCircle", o.RadioCircle, []core.PartStyleFlags{0, core.PartChecked}},
		}
	}

	presets := []struct {
		name string
		cs   *core.ComponentStyles
		th   *core.Theme
	}{
		{"Default", theme.DefaultComponentStyles(), theme.Light()},
		{"Compact", theme.CompactComponentStyles(), theme.Dark()},
		{"HighContrast", theme.HighContrastComponentStyles(), theme.HighContrastDark()},
	}

	for _, pr := range presets {
		t.Run(pr.name, func(t *testing.T) {
			t.Parallel()
			parts := collectParts(pr.cs.Options())
			disabled := core.NewState(false)
			children := make([]core.Element, 0, 24)
			ids := make([]string, 0, 24)
			for _, ps := range parts {
				for idx, fl := range ps.flags {
					id := ps.name + "-" + string(rune('0'+idx))
					ids = append(ids, id)
					st := core.PreparePartStyle(ps.part, core.PartStyle{}, fl)
					children = append(children, core.Func(func(cx *core.Cx) core.Element {
						return core.Div().ID(id).Focusable(true).Disabled(disabled.Get(cx)).
							Style(st).Child(core.Text("Item"))
					}))
				}
			}

			app := core.NewApp()
			app.SetTheme(pr.th)
			h := dev.NewHeadlessApp(app, dev.WithRoot(core.Column(children...)), dev.WithSize(400, 1200))
			defer h.Close()

			baseBounds := make(map[string]core.Rect, len(ids))
			for _, id := range ids {
				info, err := dev.Inspect(h, id)
				if err != nil {
					t.Fatalf("Inspect(%s): %v", id, err)
				}
				baseBounds[id] = info.Bounds
			}

			// Hover, press (active), release, focus each part and assert 0 px layout jitter.
			for _, id := range ids {
				info, _ := dev.Inspect(h, id)
				center := info.Bounds.Center()
				layoutsBefore := h.Counters().Layouts
				h.SendPointer(core.PointerEvent{
					Phase:     core.PointerMove,
					Type:      core.PointerMouse,
					PointerID: core.MousePointerID,
					Position:  center,
				})
				h.Frame()
				if after, _ := dev.Inspect(h, id); after.Bounds != baseBounds[id] {
					t.Fatalf("%s hover layout jitter: %+v vs %+v", id, after.Bounds, baseBounds[id])
				}
				h.SendPointer(core.PointerEvent{
					Phase:     core.PointerDown,
					Type:      core.PointerMouse,
					PointerID: core.MousePointerID,
					Button:    core.PointerButtonPrimary,
					Buttons:   core.PointerButtonsPrimary,
					Position:  center,
				})
				h.Frame()
				if after, _ := dev.Inspect(h, id); after.Bounds != baseBounds[id] {
					t.Fatalf("%s active layout jitter: %+v vs %+v", id, after.Bounds, baseBounds[id])
				}
				h.SendPointer(core.PointerEvent{
					Phase:     core.PointerUp,
					Type:      core.PointerMouse,
					PointerID: core.MousePointerID,
					Button:    core.PointerButtonPrimary,
					Position:  center,
				})
				h.Frame()
				h.Focus(info.NodeID)
				h.Frame()
				if after, _ := dev.Inspect(h, id); after.Bounds != baseBounds[id] {
					t.Fatalf("%s focus layout jitter: %+v vs %+v", id, after.Bounds, baseBounds[id])
				}
				if h.Counters().Layouts != layoutsBefore {
					t.Fatalf("%s interaction state triggered relayout (%d -> %d)", id, layoutsBefore, h.Counters().Layouts)
				}
			}

			// Disabled state must also keep 0 px layout jitter.
			h.Run(func(*core.App) { disabled.Set(true) })
			for _, id := range ids {
				if after, _ := dev.Inspect(h, id); after.Bounds != baseBounds[id] {
					t.Fatalf("%s disabled layout jitter: %+v vs %+v", id, after.Bounds, baseBounds[id])
				}
			}
		})
	}
}

func TestComponentStylesHighContrastOpaqueAndScopeIntegration(t *testing.T) {
	t.Parallel()

	// Verify all 9 HighContrast surfaces stay opaque (bg.A == 1) and ElevationNone on both HC themes,
	// with SheetCard keeping zero four-side BorderWidths and the other 8 carrying 2 px borders.
	for _, thCase := range []struct {
		name string
		th   *core.Theme
	}{
		{"HighContrastLight", theme.HighContrastLight()},
		{"HighContrastDark", theme.HighContrastDark()},
	} {
		t.Run(thCase.name, func(t *testing.T) {
			t.Parallel()
			hc := theme.HighContrastComponentStyles()
			app := core.NewApp()
			app.SetTheme(thCase.th)
			app.SetComponentStyles(hc)

			root := core.Func(func(cx *core.Cx) core.Element {
				o := cx.ComponentStyles().Options()
				return core.Column(
					core.Div().ID("Tooltip").Style(o.Tooltip).Child(core.Text("t")),
					core.Div().ID("Toast").Style(o.Toast).Child(core.Text("t")),
					core.Div().ID("DialogCard").Style(o.DialogCard).Child(core.Text("t")),
					core.Div().ID("SheetCard").Style(o.SheetCard).Child(core.Text("t")),
					core.Div().ID("PopoverCard").Style(o.PopoverCard).Child(core.Text("t")),
					core.Div().ID("MenuPopup").Style(o.MenuPopup).Child(core.Text("t")),
					core.Div().ID("SelectPopup").Style(o.SelectPopup).Child(core.Text("t")),
					core.Div().ID("ComboboxPopup").Style(o.ComboboxPopup).Child(core.Text("t")),
					core.Div().ID("CompletionPopup").Style(o.CompletionPopup).Child(core.Text("t")),
				)
			})
			h := dev.NewHeadlessApp(app, dev.WithRoot(root), dev.WithSize(400, 600), dev.WithVerifyIncremental(true))
			defer h.Close()

			wantSurf := thCase.th.Surface.Resolve(thCase.th)
			for _, id := range []string{
				"Tooltip", "Toast", "DialogCard", "SheetCard", "PopoverCard",
				"MenuPopup", "SelectPopup", "ComboboxPopup", "CompletionPopup",
			} {
				info, err := dev.Inspect(h, id)
				if err != nil {
					t.Fatalf("Inspect(%s): %v", id, err)
				}
				if info.Style.Background.A != 1 || info.Style.Background != wantSurf {
					t.Fatalf("%s background = %+v, want opaque Surface %+v", id, info.Style.Background, wantSurf)
				}
				if info.Style.Elevation != core.ElevationNone {
					t.Fatalf("%s elevation = %v, want ElevationNone", id, info.Style.Elevation)
				}
				if id == "SheetCard" {
					if info.Style.BorderWidths != ([4]float32{}) {
						t.Fatalf("SheetCard must NOT set four-side BorderWidth, got %+v", info.Style.BorderWidths)
					}
				} else if info.Style.BorderWidths != ([4]float32{2, 2, 2, 2}) {
					t.Fatalf("%s BorderWidths = %+v, want [2 2 2 2]", id, info.Style.BorderWidths)
				}
			}

			// Verify WithComponentStyles / WithComponentStylesReplace / PreparePartStyle end-to-end.
			override := core.NewComponentStyles(core.ComponentStylesOptions{
				Tooltip: core.NewStyle().Background(core.ColorAccentFill).Build(),
			})
			scopedRoot := core.Column(
				core.WithComponentStyles(override,
					core.Func(func(cx *core.Cx) core.Element {
						o := cx.ComponentStyles().Options()
						return core.Column(
							core.Div().ID("scoped-tooltip").Style(o.Tooltip).Child(core.Text("x")),
							core.Div().ID("scoped-tab").Style(
								core.PreparePartStyle(o.Tab, core.PartStyle{}, core.PartSelected|core.PartNoSelectedBaseHover|core.PartSkipHoverActive),
							).Child(core.Text("tab")),
						)
					}),
				),
				core.WithComponentStylesReplace(theme.CompactComponentStyles(),
					core.Func(func(cx *core.Cx) core.Element {
						o := cx.ComponentStyles().Options()
						return core.Div().ID("replaced-dialog").Style(o.DialogCard).Child(core.Text("d"))
					}),
				),
			)
			h2 := dev.NewHeadlessApp(app, dev.WithRoot(scopedRoot), dev.WithSize(400, 400), dev.WithVerifyIncremental(true))
			defer h2.Close()

			stInfo, err := dev.Inspect(h2, "scoped-tooltip")
			if err != nil || stInfo.Style.Background != thCase.th.AccentFill.Resolve(thCase.th) {
				t.Fatalf("WithComponentStyles override failed: info=%+v err=%v", stInfo, err)
			}
			repInfo, err := dev.Inspect(h2, "replaced-dialog")
			if err != nil || repInfo.Style.Elevation != core.ElevationModal || repInfo.Style.CornerRadii != ([4]float32{8, 8, 8, 8}) {
				t.Fatalf("WithComponentStylesReplace(Compact) failed: info=%+v err=%v", repInfo, err)
			}
			if err := h2.VerifyIncremental(); err != nil {
				t.Fatalf("VerifyIncremental: %v", err)
			}
		})
	}
}

func TestComponentStylesPresetsConcurrent(t *testing.T) {
	t.Parallel()
	const workers = 16
	var wg sync.WaitGroup
	wg.Add(workers)
	for range workers {
		go func() {
			defer wg.Done()
			d := theme.DefaultComponentStyles()
			c := theme.CompactComponentStyles()
			h := theme.HighContrastComponentStyles()
			if d == nil || c == nil || h == nil {
				t.Error("preset returned nil concurrently")
				return
			}
			if d.Options().Tooltip.IsZero() || c.Options().Tooltip.IsZero() || h.Options().Tooltip.IsZero() {
				t.Error("preset Tooltip was zero concurrently")
			}
		}()
	}
	wg.Wait()
}

func TestComponentStylesPresetsDoNotShareBuildHelpers(t *testing.T) {
	t.Parallel()

	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	fset := token.NewFileSet()
	funcDecls := map[string]*ast.FuncDecl{}
	varDecls := map[string]*ast.ValueSpec{}
	exportedFuncs := map[string]bool{}

	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, filepath.Clean(name), nil, 0)
		if err != nil {
			t.Fatalf("ParseFile(%s): %v", name, err)
		}
		for _, decl := range file.Decls {
			switch d := decl.(type) {
			case *ast.FuncDecl:
				if d.Recv == nil {
					funcDecls[d.Name.Name] = d
					if d.Name.IsExported() {
						exportedFuncs[d.Name.Name] = true
					}
				}
			case *ast.GenDecl:
				if d.Tok != token.VAR {
					continue
				}
				for _, sp := range d.Specs {
					vs, ok := sp.(*ast.ValueSpec)
					if !ok {
						continue
					}
					for _, id := range vs.Names {
						varDecls[id.Name] = vs
					}
				}
			}
		}
	}

	// Lock X-16 / Q9=A: package theme must NOT export ForPreferences or ForAppearance.
	for _, forbidden := range []string{"ForPreferences", "ForAppearance"} {
		if exportedFuncs[forbidden] {
			t.Fatalf("X-16 violation: package theme must not export %s", forbidden)
		}
	}

	// Build transitive package-level Func/Var identifier closure for each preset entry.
	// Inspecting all *ast.Ident (excluding selector RHS) catches both direct calls and
	// function-value indirections (e.g. fn := sharedHelper).
	collectClosure := func(root string) map[string]bool {
		visited := map[string]bool{}
		queue := []string{root}
		for len(queue) > 0 {
			sym := queue[0]
			queue = queue[1:]
			if visited[sym] {
				continue
			}
			visited[sym] = true
			var node ast.Node
			if fd, ok := funcDecls[sym]; ok {
				node = fd.Body
			} else if vs, ok := varDecls[sym]; ok {
				node = vs
			}
			if node == nil {
				continue
			}
			var scan func(n ast.Node)
			scan = func(n ast.Node) {
				if n == nil {
					return
				}
				switch x := n.(type) {
				case *ast.SelectorExpr:
					// Traverse only X; Sel is a field/method/qualified name, not a package ident.
					scan(x.X)
					return
				case *ast.CompositeLit:
					// Only skip KeyValueExpr.Key for explicit non-Map/non-Array struct literals;
					// map/array composite literals can reference package symbols in their keys.
					scan(x.Type)
					_, isMap := x.Type.(*ast.MapType)
					_, isArray := x.Type.(*ast.ArrayType)
					skipStructFieldKey := x.Type != nil && !isMap && !isArray
					for _, elt := range x.Elts {
						if kv, ok := elt.(*ast.KeyValueExpr); ok {
							if !skipStructFieldKey {
								scan(kv.Key)
							}
							scan(kv.Value)
							continue
						}
						scan(elt)
					}
					return
				case *ast.Ident:
					if _, isFunc := funcDecls[x.Name]; isFunc && !visited[x.Name] {
						queue = append(queue, x.Name)
					}
					if _, isVar := varDecls[x.Name]; isVar && !visited[x.Name] {
						queue = append(queue, x.Name)
					}
					return
				}
				ast.Inspect(n, func(child ast.Node) bool {
					if child == n || child == nil {
						return true
					}
					switch child.(type) {
					case *ast.SelectorExpr, *ast.CompositeLit, *ast.Ident:
						scan(child)
						return false
					}
					return true
				})
			}
			scan(node)
		}
		return visited
	}

	sDefault := collectClosure("DefaultComponentStyles")
	sCompact := collectClosure("CompactComponentStyles")
	sHC := collectClosure("HighContrastComponentStyles")

	checkDisjoint := func(nameA string, a map[string]bool, nameB string, b map[string]bool) {
		for sym := range a {
			if b[sym] {
				t.Errorf("presets %s and %s share package symbol %q (breaks per-preset DCE isolation)", nameA, nameB, sym)
			}
		}
	}
	checkDisjoint("Default", sDefault, "Compact", sCompact)
	checkDisjoint("Default", sDefault, "HighContrast", sHC)
	checkDisjoint("Compact", sCompact, "HighContrast", sHC)

	forbiddenRefs := []string{
		"Light", "Dark", "WarmPaper", "Midnight", "HighContrastLight", "HighContrastDark", "WithAccent",
		"GapExtraSmall", "GapSmall", "GapMedium", "GapLarge", "GapExtraLarge",
		"PaddingExtraSmall", "PaddingSmall", "PaddingMedium", "PaddingLarge", "PaddingExtraLarge",
		"FlexGrow", "WidthFull", "HeightFull", "SizeFull",
		"AlignItemsStart", "AlignItemsCenter", "AlignItemsEnd", "AlignItemsStretch",
		"JustifyContentStart", "JustifyContentCenter", "JustifyContentEnd", "JustifyContentSpaceBetween",
	}
	for _, entry := range []struct {
		name string
		syms map[string]bool
	}{
		{"Default", sDefault},
		{"Compact", sCompact},
		{"HighContrast", sHC},
	} {
		for _, bad := range forbiddenRefs {
			if entry.syms[bad] {
				t.Errorf("%s ComponentStyles closure unexpectedly references %s", entry.name, bad)
			}
		}
	}
}

func TestRadioCircleCheckedSchemeAParityContrastAndNoActiveLeak(t *testing.T) {
	t.Parallel()

	// 1. RadioCircle.Checked must be structurally identical to CheckboxBox.Checked across all 3 presets.
	presets := []struct {
		name         string
		cs           *core.ComponentStyles
		highContrast bool
	}{
		{"Default", theme.DefaultComponentStyles(), false},
		{"Compact", theme.CompactComponentStyles(), false},
		{"HighContrast", theme.HighContrastComponentStyles(), true},
	}
	for _, pr := range presets {
		o := pr.cs.Options()
		radioWrap := core.NewComponentStyles(core.ComponentStylesOptions{Tooltip: o.RadioCircle.Checked})
		checkWrap := core.NewComponentStyles(core.ComponentStylesOptions{Tooltip: o.CheckboxBox.Checked})
		if !componentStylesStructurallyEqual(radioWrap, checkWrap) {
			t.Fatalf("%s: RadioCircle.Checked must match CheckboxBox.Checked field-for-field", pr.name)
		}
	}

	// 2. Across all 6 official themes and all 3 presets, verify live Canvas Painter.TextColor()
	// reads AccentText, Background tracks AccentFill -> AccentHover -> AccentActive with zero
	// Base.Active SurfaceActive leak, HighContrast keeps 2 px BorderStrong, and WCAG contrast holds.
	for _, thCase := range allPresets() {
		for _, pr := range presets {
			t.Run(thCase.name+"/"+pr.name, func(t *testing.T) {
				t.Parallel()
				th := thCase.build()
				st := core.PreparePartStyle(pr.cs.Options().RadioCircle, core.PartStyle{}, core.PartChecked)

				var dotColor core.ResolvedColor
				app := core.NewApp()
				app.SetTheme(th)
				root := core.Div().ID("radio-checked").Style(
					core.NewStyle().Apply(st).Size(20).Build(),
				).Child(
					core.Canvas(func(p *core.Painter) {
						dotColor = p.TextColor()
					}).Style(core.NewStyle().SizeFull().Build()),
				)
				h := dev.NewHeadlessApp(app, dev.WithRoot(root), dev.WithSize(100, 100), dev.WithVerifyIncremental(true))
				defer h.Close()

				wantDot := th.AccentText.Resolve(th)
				if dotColor != wantDot {
					t.Fatalf("checked radio Painter.TextColor() = %+v, want AccentText %+v", dotColor, wantDot)
				}

				info, err := dev.Inspect(h, "radio-checked")
				if err != nil {
					t.Fatalf("Inspect(radio-checked): %v", err)
				}
				if info.Style.Background != th.AccentFill.Resolve(th) {
					t.Fatalf("rest bg = %+v, want AccentFill %+v", info.Style.Background, th.AccentFill.Resolve(th))
				}
				wantBorderWidth := [4]float32{1, 1, 1, 1}
				wantRestBorder := th.AccentFill.Resolve(th)
				wantHoverBorder := th.AccentHover.Resolve(th)
				wantActiveBorder := th.AccentActive.Resolve(th)
				if pr.highContrast {
					wantBorderWidth = [4]float32{2, 2, 2, 2}
					wantRestBorder = th.BorderStrong.Resolve(th)
					wantHoverBorder = th.BorderStrong.Resolve(th)
					wantActiveBorder = th.BorderStrong.Resolve(th)
				}
				if info.Style.BorderWidths != wantBorderWidth || info.Style.BorderColor != wantRestBorder {
					t.Fatalf("rest border = (%+v, %+v), want (%+v, %+v)",
						info.Style.BorderWidths, info.Style.BorderColor, wantBorderWidth, wantRestBorder)
				}

				// Hover state: AccentHover fill, no SurfaceHover leak.
				center := info.Bounds.Center()
				h.SendPointer(core.PointerEvent{
					Phase:     core.PointerMove,
					Type:      core.PointerMouse,
					PointerID: core.MousePointerID,
					Position:  center,
				})
				h.Frame()
				hoverInfo, _ := dev.Inspect(h, "radio-checked")
				if hoverInfo.Style.Background != th.AccentHover.Resolve(th) || hoverInfo.Style.BorderColor != wantHoverBorder {
					t.Fatalf("hover state = (bg=%+v border=%+v), want (bg=%+v border=%+v)",
						hoverInfo.Style.Background, hoverInfo.Style.BorderColor,
						th.AccentHover.Resolve(th), wantHoverBorder)
				}

				// Active (pressed) state: AccentActive fill, strictly zero Base.Active SurfaceActive leak.
				h.SendPointer(core.PointerEvent{
					Phase:     core.PointerDown,
					Type:      core.PointerMouse,
					PointerID: core.MousePointerID,
					Button:    core.PointerButtonPrimary,
					Buttons:   core.PointerButtonsPrimary,
					Position:  center,
				})
				h.Frame()
				activeInfo, _ := dev.Inspect(h, "radio-checked")
				if activeInfo.Style.Background != th.AccentActive.Resolve(th) || activeInfo.Style.BorderColor != wantActiveBorder {
					t.Fatalf("active state = (bg=%+v border=%+v), want (bg=%+v border=%+v) (no SurfaceActive leak)",
						activeInfo.Style.Background, activeInfo.Style.BorderColor,
						th.AccentActive.Resolve(th), wantActiveBorder)
				}

				// Contrast verification for dotColor against Fill/Hover/Active backgrounds.
				minRatio := 4.5
				if thCase.highContrast {
					minRatio = 7.0
				}
				for _, bg := range []struct {
					name string
					col  core.ResolvedColor
				}{
					{"AccentFill", info.Style.Background},
					{"AccentHover", hoverInfo.Style.Background},
					{"AccentActive", activeInfo.Style.Background},
				} {
					if r := contrastRatio(dotColor.Color(), bg.col.Color(), th); r < minRatio {
						t.Errorf("dot vs %s contrast = %.3f < %.1f", bg.name, r, minRatio)
					}
				}
			})
		}
	}
}
