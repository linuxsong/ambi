package ui

import (
	"math"
	"time"
)

const (
	defaultDurationFast   = 120 * time.Millisecond
	defaultDurationMedium = 200 * time.Millisecond
	defaultDurationSlow   = 300 * time.Millisecond
)

// Theme holds design tokens used by the built-in controls and available to
// applications through cx.Theme().
type Theme struct {
	Background    Color // window background
	Surface       Color // controls, cards, popups
	SurfaceHover  Color // Surface under the pointer
	SurfaceActive Color // Surface while pressed
	Border        Color // control borders, dividers, slider track
	BorderStrong  Color // checkbox and radio outlines, scrollbars
	Text          Color // default text
	TextMuted     Color // placeholders, secondary text
	Accent        Color // foreground accent: links, focus borders, icons, indicators
	AccentFill    Color // solid primary buttons and checked control fills (with AccentText)
	AccentHover   Color // AccentFill under the pointer
	AccentActive  Color // AccentFill while pressed
	AccentText    Color // text and marks drawn on AccentFill
	Danger        Color // foreground danger: errors, destructive links/icons, borders
	DangerFill    Color // solid destructive button and badge fill (with DangerText)
	DangerHover   Color // DangerFill under the pointer
	DangerActive  Color // DangerFill while pressed
	DangerText    Color // text and marks drawn on DangerFill
	Success       Color // foreground positive states and confirmations
	SuccessFill   Color // solid success fill (with white text)
	Warning       Color // foreground cautionary states and warnings
	WarningFill   Color // solid warning fill (with white text)
	Focus         Color // keyboard focus ring
	Selection     Color // selected text and list rows

	// SelectionInactive is the read-only text selection color when the text
	// is unfocused or the window is inactive.
	// Its zero value falls back to Selection.
	SelectionInactive Color
	Scrim             Color // modal backdrop scrim
	Knob              Color // switch thumb and slider knob fill
	HighContrast      bool  // high-contrast / forced-colors mode (disables blurred shadows, strengthens outlines)

	FontFamily       FontFamily // default font family for windows and overlays; zero uses FontSansSerif
	FontSize         float32    // default text size in logical pixels
	RadiusSmall      float32    // corner radius of checkboxes, tooltips and small inline buttons
	Radius           float32    // corner radius of controls
	RadiusLarge      float32    // corner radius of toasts and embedded dialogs
	RadiusExtraLarge float32    // corner radius of modal dialogs
	ControlHeight    float32    // height of buttons, text fields and selects

	DurationFast   time.Duration // quick feedback and popup entry; <= 0 means 120 ms
	DurationMedium time.Duration // layout and default animation timing; <= 0 means 200 ms
	DurationSlow   time.Duration // larger transitions; <= 0 means 300 ms
	EasingStandard Easing        // transitions between states
	EasingEnter    Easing        // elements appearing
	EasingExit     Easing        // elements leaving
}

func (t *Theme) durationFast() time.Duration {
	if t.DurationFast > 0 {
		return t.DurationFast
	}
	return defaultDurationFast
}

func (t *Theme) durationMedium() time.Duration {
	if t.DurationMedium > 0 {
		return t.DurationMedium
	}
	return defaultDurationMedium
}

func (t *Theme) durationSlow() time.Duration {
	if t.DurationSlow > 0 {
		return t.DurationSlow
	}
	return defaultDurationSlow
}

// fastTransition applies the theme's standard fast transition.
func (t *Theme) fastTransition(s *Style) {
	s.Transition(t.durationFast()).Ease(t.EasingStandard)
}

// DarkTheme returns a dark theme with the same tokens.
func DarkTheme() *Theme {
	return &Theme{
		Background:        RGB(0x16181d),
		Surface:           RGB(0x1f2229),
		SurfaceHover:      RGB(0x2a2e37),
		SurfaceActive:     RGB(0x343945),
		Border:            RGB(0x343945),
		BorderStrong:      RGB(0x4d5462),
		Text:              RGB(0xe6e8ec),
		TextMuted:         RGB(0x9aa3b2),
		Accent:            RGB(0x5397ff),
		AccentFill:        RGB(0x255ec4),
		AccentHover:       RGB(0x2f6fde),
		AccentActive:      RGB(0x1d4ea6),
		AccentText:        RGB(0xffffff),
		Danger:            RGB(0xff8074),
		DangerFill:        RGB(0xc2362d),
		DangerHover:       RGB(0xd2433a),
		DangerActive:      RGB(0xa82820),
		DangerText:        RGB(0xffffff),
		Success:           RGB(0x3fb950),
		SuccessFill:       RGB(0x1f7f46),
		Warning:           RGB(0xe6a73c),
		WarningFill:       RGB(0xa65e00),
		Focus:             RGBA(0x4c8dff, 0.6),
		Selection:         RGBA(0x4c8dff, 0.3),
		Scrim:             RGBA(0x000000, 0.35),
		Knob:              White,
		FontSize:          14,
		RadiusSmall:       4,
		Radius:            6,
		RadiusLarge:       8,
		RadiusExtraLarge:  12,
		ControlHeight:     30,
		DurationFast:      defaultDurationFast,
		DurationMedium:    defaultDurationMedium,
		DurationSlow:      defaultDurationSlow,
		EasingStandard:    easingPresets[easeOutPreset],
		EasingEnter:       easingPresets[easeOutPreset],
		EasingExit:        easingPresets[easeInPreset],
		SelectionInactive: RGBA(0x8c8c8c, 0.3),
	}
}

// LightTheme returns the default light theme.
func LightTheme() *Theme {
	return &Theme{
		Background:        RGB(0xf6f7f9),
		Surface:           RGB(0xffffff),
		SurfaceHover:      RGB(0xeef1f5),
		SurfaceActive:     RGB(0xe2e7ee),
		Border:            RGB(0xd5dbe3),
		BorderStrong:      RGB(0xaab4c2),
		Text:              RGB(0x1d2330),
		TextMuted:         RGB(0x646e7e),
		Accent:            RGB(0x2864cc),
		AccentFill:        RGB(0x2f6fde),
		AccentHover:       RGB(0x285fc0),
		AccentActive:      RGB(0x214f9f),
		AccentText:        RGB(0xffffff),
		Danger:            RGB(0xb6281e),
		DangerFill:        RGB(0xc8382c),
		DangerHover:       RGB(0xb32f24),
		DangerActive:      RGB(0x9b261d),
		DangerText:        RGB(0xffffff),
		Success:           RGB(0x1c7c48),
		SuccessFill:       RGB(0x1e824c),
		Warning:           RGB(0x9e5900),
		WarningFill:       RGB(0xa65e00),
		Focus:             RGBA(0x2f6fde, 0.55),
		Selection:         RGBA(0x2f6fde, 0.25),
		Scrim:             RGBA(0x000000, 0.35),
		Knob:              White,
		FontSize:          14,
		RadiusSmall:       4,
		Radius:            6,
		RadiusLarge:       8,
		RadiusExtraLarge:  12,
		ControlHeight:     30,
		DurationFast:      defaultDurationFast,
		DurationMedium:    defaultDurationMedium,
		DurationSlow:      defaultDurationSlow,
		EasingStandard:    easingPresets[easeOutPreset],
		EasingEnter:       easingPresets[easeOutPreset],
		EasingExit:        easingPresets[easeInPreset],
		SelectionInactive: RGBA(0x808080, 0.25),
	}
}

// blendColorOver composites straight-alpha foreground fg over background bg.
func blendColorOver(fg, bg Color) Color {
	if fg.A >= 1 {
		return Color{R: fg.R, G: fg.G, B: fg.B, A: 1}
	}
	if fg.A <= 0 {
		return bg
	}
	a := clamp01f64(fg.A)
	ba := clamp01f64(bg.A)
	outA := a + ba*(1-a)
	if outA <= 0 {
		return Color{}
	}
	return Color{
		R: float32((clamp01f64(fg.R)*a + clamp01f64(bg.R)*ba*(1-a)) / outA),
		G: float32((clamp01f64(fg.G)*a + clamp01f64(bg.G)*ba*(1-a)) / outA),
		B: float32((clamp01f64(fg.B)*a + clamp01f64(bg.B)*ba*(1-a)) / outA),
		A: float32(outA),
	}
}

func srgbChannelLuminance(v float32) float64 {
	x := clamp01f64(v)
	if x <= 0.04045 {
		return x / 12.92
	}
	return math.Pow((x+0.055)/1.055, 2.4)
}

func relativeLuminance(c Color) float64 {
	return 0.2126*srgbChannelLuminance(c.R) +
		0.7152*srgbChannelLuminance(c.G) +
		0.0722*srgbChannelLuminance(c.B)
}

// contrastRatio returns the WCAG 2.2 luminance contrast ratio in [1, 21]
// between foreground fg and background bg. Translucent foreground colors
// (fg.A < 1) are composited over bg before measuring luminance.
func contrastRatio(fg, bg Color) float64 {
	if fg.A < 1 {
		fg = blendColorOver(fg, bg)
	}
	la, lb := relativeLuminance(fg), relativeLuminance(bg)
	if la < lb {
		la, lb = lb, la
	}
	return (la + 0.05) / (lb + 0.05)
}

func firstOpaque(colors ...Color) Color {
	for _, c := range colors {
		if c.A != 0 {
			return c
		}
	}
	return Color{}
}

// normalizeTheme returns a copy of t with NaN/-0 floats normalized and legacy
// zero-valued fill and danger button tokens defaulted from existing Theme fields.
func normalizeTheme(t *Theme) *Theme {
	if t == nil {
		return LightTheme()
	}
	out := normalizeThemeValue(*t)
	return &out
}

func minContrastAgainst(fg Color, bgs []Color) float64 {
	best := math.MaxFloat64
	for _, bg := range bgs {
		if r := contrastRatio(fg, bg); r < best {
			best = r
		}
	}
	return best
}

// ensureContrastAgainst moves c linearly toward target until fg achieves at
// least minRatio contrast against every background in bgs (18-step bisection).
func ensureContrastAgainst(c Color, bgs []Color, minRatio float64, target Color, fgIsColor bool) Color {
	check := func(col Color) float64 {
		col.A = 1
		if fgIsColor {
			return minContrastAgainst(col, bgs)
		}
		best := math.MaxFloat64
		for _, fg := range bgs {
			if r := contrastRatio(fg, col); r < best {
				best = r
			}
		}
		return best
	}
	c.A = 1
	if check(c) >= minRatio {
		return c
	}
	if check(target) < minRatio {
		return target
	}
	lo, hi := float32(0), float32(1)
	for range 18 {
		mid := (lo + hi) * 0.5
		cand := c.Mix(target, mid)
		if check(cand) >= minRatio {
			hi = mid
		} else {
			lo = mid
		}
	}
	out := c.Mix(target, hi)
	out.A = 1
	return out
}

func selectionContrastOK(th *Theme, sel Color) bool {
	baseSurface := blendColorOver(th.Surface, th.Background)
	for _, bg := range []Color{th.Background, th.Surface} {
		selBg := blendColorOver(sel, bg)
		if contrastRatio(th.Text, selBg) < 4.5 {
			return false
		}
		for _, alpha := range []float32{0.12, 0.16} {
			dangerChecked := blendColorOver(th.Danger.WithAlpha(alpha), baseSurface)
			overSel := blendColorOver(dangerChecked, selBg)
			if contrastRatio(th.Danger, overSel) < 4.5 {
				return false
			}
		}
	}
	return true
}

func applyHighContrastPreset(th *Theme, dark bool) {
	if dark {
		th.Background = RGB(0x000000)
		th.Surface = RGB(0x0a0a0c)
		th.SurfaceHover = RGB(0x1b1e24)
		th.SurfaceActive = RGB(0x282d36)
		th.Border = RGB(0x9ca3af)
		th.BorderStrong = RGB(0xffffff)
		th.Text = RGB(0xffffff)
		th.TextMuted = RGB(0xd6dce5)
		th.Accent = RGB(0x7ab8ff)
		th.AccentFill = RGB(0x11499e)
		th.AccentHover = RGB(0x1a5cc2)
		th.AccentActive = RGB(0x0b3880)
		th.AccentText = RGB(0xffffff)
		th.Danger = RGB(0xff948a)
		th.DangerFill = RGB(0x9e1c17)
		th.DangerHover = RGB(0xb8241d)
		th.DangerActive = RGB(0x80130f)
		th.DangerText = RGB(0xffffff)
		th.Success = RGB(0x52e068)
		th.SuccessFill = RGB(0x116b36)
		th.Warning = RGB(0xf5c04f)
		th.WarningFill = RGB(0x8c4e00)
		th.Focus = RGB(0xffe066)
		th.Selection = RGB(0x123873)
		th.SelectionInactive = RGB(0x3a404d)
		th.Scrim = RGBA(0x000000, 0.6)
		return
	}
	th.Background = RGB(0xffffff)
	th.Surface = RGB(0xffffff)
	th.SurfaceHover = RGB(0xe6eaf0)
	th.SurfaceActive = RGB(0xd4dce6)
	th.Border = RGB(0x525866)
	th.BorderStrong = RGB(0x000000)
	th.Text = RGB(0x000000)
	th.TextMuted = RGB(0x2e3440)
	th.Accent = RGB(0x003eb3)
	th.AccentFill = RGB(0x003399)
	th.AccentHover = RGB(0x002673)
	th.AccentActive = RGB(0x001a52)
	th.AccentText = RGB(0xffffff)
	th.Danger = RGB(0xa8120c)
	th.DangerFill = RGB(0x9e1c17)
	th.DangerHover = RGB(0x84140f)
	th.DangerActive = RGB(0x6b0e0a)
	th.DangerText = RGB(0xffffff)
	th.Success = RGB(0x0c6332)
	th.SuccessFill = RGB(0x0d6e37)
	th.Warning = RGB(0x7c4300)
	th.WarningFill = RGB(0x824700)
	th.Focus = RGB(0x0044cc)
	th.Selection = RGB(0xb8d4ff)
	th.SelectionInactive = RGB(0xd4dce6)
	th.Scrim = RGBA(0x000000, 0.5)
}

func deriveAccentTokens(th *Theme, raw Color, dark, hc bool) {
	raw.A = 1
	minFgContrast := 4.6
	towardFg := Black
	if dark {
		towardFg = White
	}
	if hc {
		minFgContrast = 7.0
	}
	backgrounds := []Color{th.Background, th.Surface}
	if dark {
		// Modal has the brightest built-in surface, including the lower elevations.
		backgrounds = append(backgrounds, tonalLift(th.Surface, elevationTonalLift(ElevationModal)))
	}
	th.Accent = ensureContrastAgainst(raw, backgrounds, minFgContrast, towardFg, true)

	btnContrast := 4.6
	darkInk := RGB(0x0b0f17)
	if hc {
		btnContrast = 7.0
		darkInk = Black
		// Use the calibrated accent so even white on light (or black on
		// dark) remains distinguishable from the surrounding surface.
		raw = th.Accent
	}

	if contrastRatio(White, raw) >= 3.2 {
		th.AccentText = White
		fill := ensureContrastAgainst(raw, []Color{White}, btnContrast, Black, false)
		var hover, active Color
		if dark {
			hoverCand := fill.Mix(White, 0.10)
			if contrastRatio(White, hoverCand) >= btnContrast {
				hover = hoverCand
			} else {
				hover = fill.Mix(Black, 0.10)
			}
			active = fill.Mix(Black, 0.18)
		} else {
			hover = fill.Mix(Black, 0.10)
			active = fill.Mix(Black, 0.22)
		}
		th.AccentFill = fill
		th.AccentHover = ensureContrastAgainst(hover, []Color{White}, btnContrast, Black, false)
		th.AccentActive = ensureContrastAgainst(active, []Color{White}, btnContrast, Black, false)
	} else {
		th.AccentText = darkInk
		fill := ensureContrastAgainst(raw, []Color{darkInk}, btnContrast, White, false)
		hoverCand := fill.Mix(Black, 0.08)
		var hover, active Color
		if contrastRatio(darkInk, hoverCand) >= btnContrast {
			hover = hoverCand
			activeCand := fill.Mix(Black, 0.16)
			if contrastRatio(darkInk, activeCand) >= btnContrast {
				active = activeCand
			} else {
				active = hover
			}
		} else {
			hover = ensureContrastAgainst(fill.Mix(White, 0.12), []Color{darkInk}, btnContrast, White, false)
			active = ensureContrastAgainst(fill.Mix(White, 0.22), []Color{darkInk}, btnContrast, White, false)
		}
		th.AccentFill = fill
		th.AccentHover = hover
		th.AccentActive = active
	}

	if hc {
		th.Focus = th.Accent
		// Move just past 3:1 against both surfaces, leaving contrast for
		// the regular text drawn over selection. Allow for 8-bit rounding.
		sel := ensureContrastAgainst(th.Surface, []Color{th.Background, th.Surface}, 3.1, th.Accent, true)
		if selectionContrastOK(th, sel) {
			th.Selection = sel
		}
		return
	}

	focusAlpha := float32(0.55)
	if dark {
		focusAlpha = 0.60
	}
	th.Focus = th.Accent.WithAlpha(focusAlpha)

	baseAlpha := float32(0.25)
	if dark {
		baseAlpha = 0.30
	}
	for _, alpha := range []float32{baseAlpha, 0.22, 0.18, 0.14, 0.10} {
		if cand := raw.WithAlpha(alpha); selectionContrastOK(th, cand) {
			th.Selection = cand
			return
		}
	}
}

// ThemeForPreferences builds a built-in Theme adapted to p (light or dark base,
// optional WCAG-adjusted system accent color, and high-contrast / forced-colors
// palette overrides).
func ThemeForPreferences(p SystemPreferences) *Theme {
	p = normalizeSystemPreferences(p)
	dark := p.Appearance == AppearanceDark
	var th *Theme
	if dark {
		th = DarkTheme()
	} else {
		th = LightTheme()
	}
	hc := p.HighContrast || p.ForcedColors
	if hc {
		th.HighContrast = true
		applyHighContrastPreset(th, dark)
	}
	if p.HasAccentColor {
		deriveAccentTokens(th, p.AccentColor, dark, hc)
	}
	return th
}
