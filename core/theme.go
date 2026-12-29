package core

import (
	"time"

	"github.com/linuxsong/ambi/internal/themecalc"
)

const (
	defaultFontSize         float32 = 14
	defaultRadiusSmall      float32 = 4
	defaultRadius           float32 = 6
	defaultRadiusLarge      float32 = 8
	defaultRadiusExtraLarge float32 = 12
	defaultControlHeight    float32 = 30

	defaultSpacingExtraSmall float32 = 4
	defaultSpacingSmall      float32 = 8
	defaultSpacingMedium     float32 = 12
	defaultSpacingLarge      float32 = 16
	defaultSpacingExtraLarge float32 = 24

	defaultDurationFast   = 120 * time.Millisecond
	defaultDurationMedium = 200 * time.Millisecond
	defaultDurationSlow   = 300 * time.Millisecond
)

// SurfaceLevel identifies the semantic elevation surface tier (D10).
type SurfaceLevel uint8

const (
	// Surface0 is the base window canvas (falls back to Theme.Background).
	Surface0 SurfaceLevel = iota
	// Surface1 is used for cards, panels, and standard controls (falls back to Theme.Surface).
	Surface1
	// Surface2 is used for raised containers or subtle hover tiers (falls back to Theme.SurfaceHover).
	Surface2
	// Surface3 is used for floating popups, overlays, and the highest surface tier (falls back to Theme.SurfaceActive).
	Surface3
)

// Spacing holds the semantic spacing scale in logical pixels.
type Spacing struct {
	ExtraSmall float32 // default 4
	Small      float32 // default 8
	Medium     float32 // default 12
	Large      float32 // default 16
	ExtraLarge float32 // default 24
}

func defaultSpacing() Spacing {
	return Spacing{
		ExtraSmall: defaultSpacingExtraSmall,
		Small:      defaultSpacingSmall,
		Medium:     defaultSpacingMedium,
		Large:      defaultSpacingLarge,
		ExtraLarge: defaultSpacingExtraLarge,
	}
}

// Theme holds pure-value design tokens used by core and widget packages.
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

	// SelectionInactive is the read-only text selection color when text is unfocused
	// or the window is inactive. Its zero value falls back to Selection.
	SelectionInactive Color
	Scrim             Color // modal backdrop scrim
	Knob              Color // switch thumb and slider knob fill
	HighContrast      bool  // high-contrast / forced-colors mode (disables blurred shadows, strengthens outlines)

	Surfaces [4]Color // optional overrides for Surface0..Surface3; zero entries fall back to Background/Surface/SurfaceHover/SurfaceActive
	Spacing  Spacing  // semantic logical-pixel spacing scale

	FontFamily       FontFamily // default font family for windows and overlays; zero uses FontSansSerif
	FontSize         float32    // default text size in logical pixels
	RadiusSmall      float32    // corner radius of checkboxes, tooltips, and small inline buttons
	Radius           float32    // corner radius of controls
	RadiusLarge      float32    // corner radius of toasts and embedded dialogs
	RadiusExtraLarge float32    // corner radius of modal dialogs
	ControlHeight    float32    // height of buttons, text fields, and selects

	DurationFast   time.Duration // quick feedback and popup entry; <= 0 means 0 ms (instant); LightTheme/DarkTheme default 120 ms
	DurationMedium time.Duration // layout and default animation timing; <= 0 means 0 ms (instant); LightTheme/DarkTheme default 200 ms
	DurationSlow   time.Duration // larger transitions; <= 0 means 0 ms (instant); LightTheme/DarkTheme default 300 ms
	EasingStandard Easing        // transitions between states
	EasingEnter    Easing        // elements appearing
	EasingExit     Easing        // elements leaving
}

// SurfaceColor returns the color for surface tier level.
// Zero entries in Surfaces fall back to Background, Surface, SurfaceHover, and SurfaceActive.
func (t *Theme) SurfaceColor(level SurfaceLevel) Color {
	if t == nil {
		return lightThemeBase.SurfaceColor(level)
	}
	if level <= Surface3 && t.Surfaces[level] != (Color{}) {
		return t.Surfaces[level]
	}
	switch level {
	case Surface0:
		return t.Background
	case Surface1:
		return t.Surface
	case Surface2:
		return t.SurfaceHover
	case Surface3:
		return t.SurfaceActive
	default:
		return t.Surface
	}
}

// ResolveTextRole returns the logical font size, line height multiplier
// (0 for default font metrics), and font weight for semantic typographic role r.
func (t *Theme) ResolveTextRole(role TextRole) (fontSize, lineHeight float32, weight Weight) {
	base := resolveThemeFontSize(t)
	switch role {
	case TextRoleDisplay:
		return sanitizePositiveMetric(base*2, base), 1.2, Bold
	case TextRoleTitleLarge:
		return sanitizePositiveMetric(base+8, base), 1.25, Bold
	case TextRoleTitle:
		return sanitizePositiveMetric(base+4, base), 1.3, Bold
	case TextRoleHeadline:
		return sanitizePositiveMetric(base+2, base), 1.35, Semibold
	case TextRoleBodyStrong:
		return base, 0, Semibold
	case TextRoleBody:
		return base, 0, Regular
	case TextRoleCaption:
		sz := base - 2
		if sz < 11 {
			sz = 11
		}
		if sz > base {
			sz = base
		}
		return sanitizePositiveMetric(sz, base), 1.3, Regular
	default:
		return 0, 0, 0
	}
}

func resolveThemeFontSize(th *Theme) float32 {
	if th != nil && isFinite(th.FontSize) && th.FontSize > 0 {
		return th.FontSize
	}
	return defaultFontSize
}

func makeLightTheme() Theme {
	return Theme{
		Background:        RGB(0xf6f7f9),
		Surface:           RGB(0xffffff),
		SurfaceHover:      RGB(0xeef1f5),
		SurfaceActive:     RGB(0xe2e7ee),
		Border:            RGB(0xd5dbe3),
		BorderStrong:      RGB(0xaab4c2),
		Text:              RGB(0x1d2330),
		TextMuted:         RGB(0x5d6778),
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
		SelectionInactive: RGBA(0x808080, 0.25),
		Scrim:             RGBA(0x000000, 0.35),
		Knob:              White,
		Spacing:           defaultSpacing(),
		FontSize:          defaultFontSize,
		RadiusSmall:       defaultRadiusSmall,
		Radius:            defaultRadius,
		RadiusLarge:       defaultRadiusLarge,
		RadiusExtraLarge:  defaultRadiusExtraLarge,
		ControlHeight:     defaultControlHeight,
		DurationFast:      defaultDurationFast,
		DurationMedium:    defaultDurationMedium,
		DurationSlow:      defaultDurationSlow,
		EasingStandard:    easingPresets[easeOutPreset],
		EasingEnter:       easingPresets[easeOutPreset],
		EasingExit:        easingPresets[easeInPreset],
	}
}

func makeDarkTheme() Theme {
	return Theme{
		Background:        RGB(0x16181d),
		Surface:           RGB(0x1f2229),
		SurfaceHover:      RGB(0x2a2e37),
		SurfaceActive:     RGB(0x343945),
		Border:            RGB(0x343945),
		BorderStrong:      RGB(0x4d5462),
		Text:              RGB(0xe6e8ec),
		TextMuted:         RGB(0x9aa3b2),
		Accent:            RGB(0x64a3ff),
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
		SelectionInactive: RGBA(0x8c8c8c, 0.3),
		Scrim:             RGBA(0x000000, 0.35),
		Knob:              White,
		Spacing:           defaultSpacing(),
		FontSize:          defaultFontSize,
		RadiusSmall:       defaultRadiusSmall,
		Radius:            defaultRadius,
		RadiusLarge:       defaultRadiusLarge,
		RadiusExtraLarge:  defaultRadiusExtraLarge,
		ControlHeight:     defaultControlHeight,
		DurationFast:      defaultDurationFast,
		DurationMedium:    defaultDurationMedium,
		DurationSlow:      defaultDurationSlow,
		EasingStandard:    easingPresets[easeOutPreset],
		EasingEnter:       easingPresets[easeOutPreset],
		EasingExit:        easingPresets[easeInPreset],
	}
}

func colorFromThemeCalc(col themecalc.RGBA) Color {
	return ResolvedColor{R: col.R, G: col.G, B: col.B, A: col.A}.Color()
}

func rgbaToThemeCalc(col ResolvedColor) themecalc.RGBA {
	return themecalc.RGBA{R: col.R, G: col.G, B: col.B, A: col.A}
}

func makeHighContrastTheme(dark bool) Theme {
	pal := themecalc.HighContrastPalette(dark)
	return Theme{
		Background:        colorFromThemeCalc(pal.Background),
		Surface:           colorFromThemeCalc(pal.Surface),
		SurfaceHover:      colorFromThemeCalc(pal.SurfaceHover),
		SurfaceActive:     colorFromThemeCalc(pal.SurfaceActive),
		Border:            colorFromThemeCalc(pal.Border),
		BorderStrong:      colorFromThemeCalc(pal.BorderStrong),
		Text:              colorFromThemeCalc(pal.Text),
		TextMuted:         colorFromThemeCalc(pal.TextMuted),
		Accent:            colorFromThemeCalc(pal.Accent),
		AccentFill:        colorFromThemeCalc(pal.AccentFill),
		AccentHover:       colorFromThemeCalc(pal.AccentHover),
		AccentActive:      colorFromThemeCalc(pal.AccentActive),
		AccentText:        colorFromThemeCalc(pal.AccentText),
		Danger:            colorFromThemeCalc(pal.Danger),
		DangerFill:        colorFromThemeCalc(pal.DangerFill),
		DangerHover:       colorFromThemeCalc(pal.DangerHover),
		DangerActive:      colorFromThemeCalc(pal.DangerActive),
		DangerText:        colorFromThemeCalc(pal.DangerText),
		Success:           colorFromThemeCalc(pal.Success),
		SuccessFill:       colorFromThemeCalc(pal.SuccessFill),
		Warning:           colorFromThemeCalc(pal.Warning),
		WarningFill:       colorFromThemeCalc(pal.WarningFill),
		Focus:             colorFromThemeCalc(pal.Focus),
		Selection:         colorFromThemeCalc(pal.Selection),
		SelectionInactive: colorFromThemeCalc(pal.SelectionInactive),
		Scrim:             colorFromThemeCalc(pal.Scrim),
		Knob:              colorFromThemeCalc(pal.Knob),
		HighContrast:      true,
		Spacing:           defaultSpacing(),
		FontSize:          defaultFontSize,
		RadiusSmall:       defaultRadiusSmall,
		Radius:            defaultRadius,
		RadiusLarge:       defaultRadiusLarge,
		RadiusExtraLarge:  defaultRadiusExtraLarge,
		ControlHeight:     defaultControlHeight,
		DurationFast:      defaultDurationFast,
		DurationMedium:    defaultDurationMedium,
		DurationSlow:      defaultDurationSlow,
		EasingStandard:    easingPresets[easeOutPreset],
		EasingEnter:       easingPresets[easeOutPreset],
		EasingExit:        easingPresets[easeInPreset],
	}
}

func applyAccentTokensToTheme(th *Theme, accent Color) {
	ref := *th
	inputs := themecalc.AccentInputs{
		RawAccent: rgbaToThemeCalc(accent.Resolve(&ref)),
		CoreCandidates: [4]themecalc.RGBA{
			rgbaToThemeCalc(ref.SurfaceColor(Surface0).Resolve(&ref)),
			rgbaToThemeCalc(ref.Background.Resolve(&ref)),
			rgbaToThemeCalc(ref.SurfaceColor(Surface1).Resolve(&ref)),
			rgbaToThemeCalc(ref.Surface.Resolve(&ref)),
		},
		ExtCandidates: [4]themecalc.RGBA{
			rgbaToThemeCalc(ref.SurfaceColor(Surface2).Resolve(&ref)),
			rgbaToThemeCalc(ref.SurfaceHover.Resolve(&ref)),
			rgbaToThemeCalc(ref.SurfaceColor(Surface3).Resolve(&ref)),
			rgbaToThemeCalc(ref.SurfaceActive.Resolve(&ref)),
		},
		Text:                      rgbaToThemeCalc(ref.Text.Resolve(&ref)),
		Surface1:                  rgbaToThemeCalc(ref.SurfaceColor(Surface1).Resolve(&ref)),
		Surface:                   rgbaToThemeCalc(ref.Surface.Resolve(&ref)),
		FallbackSelection:         rgbaToThemeCalc(ref.Selection.Resolve(&ref)),
		HasSelectionInactive:      ref.SelectionInactive != (Color{}),
		FallbackSelectionInactive: rgbaToThemeCalc(ref.SelectionInactive.Resolve(&ref)),
		HighContrast:              ref.HighContrast,
	}
	tokens, ok := themecalc.DeriveAccentTokens(inputs)
	if !ok {
		return
	}
	th.Accent = colorFromThemeCalc(tokens.Accent)
	th.AccentFill = colorFromThemeCalc(tokens.AccentFill)
	th.AccentHover = colorFromThemeCalc(tokens.AccentHover)
	th.AccentActive = colorFromThemeCalc(tokens.AccentActive)
	th.AccentText = colorFromThemeCalc(tokens.AccentText)
	th.Focus = colorFromThemeCalc(tokens.Focus)
	th.Selection = colorFromThemeCalc(tokens.Selection)
	th.SelectionInactive = colorFromThemeCalc(tokens.SelectionInactive)
}

// ThemeForPreferences builds a built-in Theme adapted to p (light or dark base,
// high-contrast / forced-colors palette overrides, and optional WCAG-calibrated
// system accent tokens).
func ThemeForPreferences(p SystemPreferences) *Theme {
	p = normalizeSystemPreferences(p)
	dark := p.Appearance == AppearanceDark
	var th Theme
	switch {
	case p.HighContrast || p.ForcedColors:
		th = makeHighContrastTheme(dark)
	case dark:
		th = makeDarkTheme()
	default:
		th = makeLightTheme()
	}
	if p.HasAccentColor {
		applyAccentTokensToTheme(&th, p.AccentColor)
	}
	return &th
}

// lightThemeBase is an unexported immutable literal fallback used by Color.Resolve(nil)
// and cycle-breaking so resolution performs zero heap allocations.
var lightThemeBase = makeLightTheme()

// LightTheme returns a new copy of the default light theme.
func LightTheme() *Theme {
	t := makeLightTheme()
	return &t
}

// DarkTheme returns a new copy of the default dark theme.
func DarkTheme() *Theme {
	t := makeDarkTheme()
	return &t
}

func sanitizePositiveMetric(v, fallback float32) float32 {
	if !isFinite(v) || v <= 0 {
		return fallback
	}
	return v
}

func sanitizeNonNegativeMetric(v, fallback float32) float32 {
	if !isFinite(v) || v < 0 {
		return fallback
	}
	if v == 0 {
		return 0
	}
	return v
}

func sanitizeThemeValue(t Theme) Theme {
	t.Background = sanitizeColor(t.Background)
	t.Surface = sanitizeColor(t.Surface)
	t.SurfaceHover = sanitizeColor(t.SurfaceHover)
	t.SurfaceActive = sanitizeColor(t.SurfaceActive)
	t.Border = sanitizeColor(t.Border)
	t.BorderStrong = sanitizeColor(t.BorderStrong)
	t.Text = sanitizeColor(t.Text)
	t.TextMuted = sanitizeColor(t.TextMuted)
	t.Accent = sanitizeColor(t.Accent)
	t.AccentFill = sanitizeColor(t.AccentFill)
	t.AccentHover = sanitizeColor(t.AccentHover)
	t.AccentActive = sanitizeColor(t.AccentActive)
	t.AccentText = sanitizeColor(t.AccentText)
	t.Danger = sanitizeColor(t.Danger)
	t.DangerFill = sanitizeColor(t.DangerFill)
	t.DangerHover = sanitizeColor(t.DangerHover)
	t.DangerActive = sanitizeColor(t.DangerActive)
	t.DangerText = sanitizeColor(t.DangerText)
	t.Success = sanitizeColor(t.Success)
	t.SuccessFill = sanitizeColor(t.SuccessFill)
	t.Warning = sanitizeColor(t.Warning)
	t.WarningFill = sanitizeColor(t.WarningFill)
	t.Focus = sanitizeColor(t.Focus)
	t.Selection = sanitizeColor(t.Selection)
	t.SelectionInactive = sanitizeColor(t.SelectionInactive)
	t.Scrim = sanitizeColor(t.Scrim)
	t.Knob = sanitizeColor(t.Knob)
	for i := range t.Surfaces {
		t.Surfaces[i] = sanitizeColor(t.Surfaces[i])
	}

	t.Spacing = Spacing{
		ExtraSmall: sanitizeNonNegativeMetric(t.Spacing.ExtraSmall, defaultSpacingExtraSmall),
		Small:      sanitizeNonNegativeMetric(t.Spacing.Small, defaultSpacingSmall),
		Medium:     sanitizeNonNegativeMetric(t.Spacing.Medium, defaultSpacingMedium),
		Large:      sanitizeNonNegativeMetric(t.Spacing.Large, defaultSpacingLarge),
		ExtraLarge: sanitizeNonNegativeMetric(t.Spacing.ExtraLarge, defaultSpacingExtraLarge),
	}

	t.FontSize = sanitizePositiveMetric(t.FontSize, defaultFontSize)
	t.RadiusSmall = sanitizeNonNegativeMetric(t.RadiusSmall, defaultRadiusSmall)
	t.Radius = sanitizeNonNegativeMetric(t.Radius, defaultRadius)
	t.RadiusLarge = sanitizeNonNegativeMetric(t.RadiusLarge, defaultRadiusLarge)
	t.RadiusExtraLarge = sanitizeNonNegativeMetric(t.RadiusExtraLarge, defaultRadiusExtraLarge)
	t.ControlHeight = sanitizePositiveMetric(t.ControlHeight, defaultControlHeight)

	t.DurationFast = max(0, t.DurationFast)
	t.DurationMedium = max(0, t.DurationMedium)
	t.DurationSlow = max(0, t.DurationSlow)
	return t
}

func normalizeThemeValue(t Theme) Theme {
	t = sanitizeThemeValue(t)

	t.AccentFill = firstNonTransparent(t.AccentFill, t.Accent)
	t.DangerFill = firstNonTransparent(t.DangerFill, t.Danger)
	t.DangerHover = firstNonTransparent(t.DangerHover, t.DangerFill)
	t.DangerActive = firstNonTransparent(t.DangerActive, t.DangerFill)
	t.DangerText = firstNonTransparent(t.DangerText, t.AccentText, White)
	t.SuccessFill = firstNonTransparent(t.SuccessFill, t.Success)
	t.WarningFill = firstNonTransparent(t.WarningFill, t.Warning)
	return t
}

// SanitizeTheme returns a copy of th with all color channels, spacing, radii,
// typography, control metrics, and animation durations sanitized to finite valid
// values without synthesizing unset fallback semantic colors. Semantic color
// references are preserved and resolve safely with bounded cycle breaking via
// Color.Resolve. When th is nil, a fresh LightTheme copy is returned.
func SanitizeTheme(th *Theme) *Theme {
	if th == nil {
		return LightTheme()
	}
	out := sanitizeThemeValue(*th)
	return &out
}

// NormalizeTheme returns a fully normalized copy of th (SanitizeTheme plus
// fallback synthesis for unset AccentFill, DangerFill, DangerHover, DangerActive,
// DangerText, SuccessFill, and WarningFill tokens, matching App.SetTheme).
// When th is nil, a fresh LightTheme copy is returned.
func NormalizeTheme(th *Theme) *Theme {
	if th == nil {
		return LightTheme()
	}
	out := normalizeThemeValue(*th)
	return &out
}

// normalizeTheme returns a sanitized copy of th, falling back to LightTheme when th is nil.
func normalizeTheme(th *Theme) *Theme {
	return NormalizeTheme(th)
}
