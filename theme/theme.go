package theme

import (
	"time"

	"github.com/linuxsong/ambi/core"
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

func applyDefaultTokens(th *core.Theme) {
	th.Spacing = core.Spacing{
		ExtraSmall: defaultSpacingExtraSmall,
		Small:      defaultSpacingSmall,
		Medium:     defaultSpacingMedium,
		Large:      defaultSpacingLarge,
		ExtraLarge: defaultSpacingExtraLarge,
	}
	th.FontSize = defaultFontSize
	th.RadiusSmall = defaultRadiusSmall
	th.Radius = defaultRadius
	th.RadiusLarge = defaultRadiusLarge
	th.RadiusExtraLarge = defaultRadiusExtraLarge
	th.ControlHeight = defaultControlHeight
	th.DurationFast = defaultDurationFast
	th.DurationMedium = defaultDurationMedium
	th.DurationSlow = defaultDurationSlow
	th.EasingStandard = core.EaseOut
	th.EasingEnter = core.EaseOut
	th.EasingExit = core.EaseIn
}

// Light returns a new copy of the modern native light preset theme.
func Light() *core.Theme {
	th := &core.Theme{
		Background:        core.RGB(0xf6f7f9),
		Surface:           core.RGB(0xffffff),
		SurfaceHover:      core.RGB(0xeef1f5),
		SurfaceActive:     core.RGB(0xe2e7ee),
		Border:            core.RGB(0xd5dbe3),
		BorderStrong:      core.RGB(0xaab4c2),
		Text:              core.RGB(0x1d2330),
		TextMuted:         core.RGB(0x5d6778),
		Accent:            core.RGB(0x2864cc),
		AccentFill:        core.RGB(0x2f6fde),
		AccentHover:       core.RGB(0x285fc0),
		AccentActive:      core.RGB(0x214f9f),
		AccentText:        core.RGB(0xffffff),
		Danger:            core.RGB(0xb6281e),
		DangerFill:        core.RGB(0xc8382c),
		DangerHover:       core.RGB(0xb32f24),
		DangerActive:      core.RGB(0x9b261d),
		DangerText:        core.RGB(0xffffff),
		Success:           core.RGB(0x1c7c48),
		SuccessFill:       core.RGB(0x1e824c),
		Warning:           core.RGB(0x9e5900),
		WarningFill:       core.RGB(0xa65e00),
		Focus:             core.RGBA(0x2f6fde, 0.55),
		Selection:         core.RGBA(0x2f6fde, 0.25),
		SelectionInactive: core.RGBA(0x808080, 0.25),
		Scrim:             core.RGBA(0x000000, 0.35),
		Knob:              core.White,
	}
	applyDefaultTokens(th)
	return th
}

// Dark returns a new copy of the charcoal developer-tool dark preset theme.
func Dark() *core.Theme {
	th := &core.Theme{
		Background:        core.RGB(0x16181d),
		Surface:           core.RGB(0x1f2229),
		SurfaceHover:      core.RGB(0x2a2e37),
		SurfaceActive:     core.RGB(0x343945),
		Border:            core.RGB(0x343945),
		BorderStrong:      core.RGB(0x4d5462),
		Text:              core.RGB(0xe6e8ec),
		TextMuted:         core.RGB(0x9aa3b2),
		Accent:            core.RGB(0x5397ff),
		AccentFill:        core.RGB(0x255ec4),
		AccentHover:       core.RGB(0x2f6fde),
		AccentActive:      core.RGB(0x1d4ea6),
		AccentText:        core.RGB(0xffffff),
		Danger:            core.RGB(0xff8074),
		DangerFill:        core.RGB(0xc2362d),
		DangerHover:       core.RGB(0xd2433a),
		DangerActive:      core.RGB(0xa82820),
		DangerText:        core.RGB(0xffffff),
		Success:           core.RGB(0x3fb950),
		SuccessFill:       core.RGB(0x1f7f46),
		Warning:           core.RGB(0xe6a73c),
		WarningFill:       core.RGB(0xa65e00),
		Focus:             core.RGBA(0x4c8dff, 0.6),
		Selection:         core.RGBA(0x4c8dff, 0.3),
		SelectionInactive: core.RGBA(0x8c8c8c, 0.3),
		Scrim:             core.RGBA(0x000000, 0.35),
		Knob:              core.White,
	}
	applyDefaultTokens(th)
	return th
}

// WarmPaper returns a new copy of the warm off-white reading preset theme.
func WarmPaper() *core.Theme {
	th := &core.Theme{
		Background:        core.RGB(0xf5efe4),
		Surface:           core.RGB(0xfdfaf3),
		SurfaceHover:      core.RGB(0xebe3d3),
		SurfaceActive:     core.RGB(0xdfd5c1),
		Border:            core.RGB(0xd5cab6),
		BorderStrong:      core.RGB(0xa3957f),
		Text:              core.RGB(0x241f18),
		TextMuted:         core.RGB(0x5e5548),
		Accent:            core.RGB(0x1b606e),
		AccentFill:        core.RGB(0x1f6a79),
		AccentHover:       core.RGB(0x185663),
		AccentActive:      core.RGB(0x12434d),
		AccentText:        core.RGB(0xffffff),
		Danger:            core.RGB(0xa82a20),
		DangerFill:        core.RGB(0xb83227),
		DangerHover:       core.RGB(0x9e2920),
		DangerActive:      core.RGB(0x832018),
		DangerText:        core.RGB(0xffffff),
		Success:           core.RGB(0x236f3d),
		SuccessFill:       core.RGB(0x257440),
		Warning:           core.RGB(0x8a4f00),
		WarningFill:       core.RGB(0x915400),
		Focus:             core.RGBA(0x1f6a79, 0.55),
		Selection:         core.RGBA(0x1f6a79, 0.22),
		SelectionInactive: core.RGBA(0x786e5f, 0.22),
		Scrim:             core.RGBA(0x1f1912, 0.35),
		Knob:              core.RGB(0xfffdf8),
	}
	applyDefaultTokens(th)
	return th
}

// Midnight returns a new copy of the deep-indigo night preset theme.
func Midnight() *core.Theme {
	th := &core.Theme{
		Background:        core.RGB(0x0e1525),
		Surface:           core.RGB(0x162036),
		SurfaceHover:      core.RGB(0x1f2d4a),
		SurfaceActive:     core.RGB(0x293a5e),
		Border:            core.RGB(0x2c3f66),
		BorderStrong:      core.RGB(0x456091),
		Text:              core.RGB(0xe4ecfa),
		TextMuted:         core.RGB(0x93a8cc),
		Accent:            core.RGB(0x4ec4e8),
		AccentFill:        core.RGB(0x146d91),
		AccentHover:       core.RGB(0x197fa8),
		AccentActive:      core.RGB(0x105b7a),
		AccentText:        core.RGB(0xffffff),
		Danger:            core.RGB(0xff8589),
		DangerFill:        core.RGB(0xb8323e),
		DangerHover:       core.RGB(0xc93b47),
		DangerActive:      core.RGB(0x9d2732),
		DangerText:        core.RGB(0xffffff),
		Success:           core.RGB(0x46d18d),
		SuccessFill:       core.RGB(0x1b7a4f),
		Warning:           core.RGB(0xf0b54a),
		WarningFill:       core.RGB(0x9e5b00),
		Focus:             core.RGBA(0x38bdf8, 0.6),
		Selection:         core.RGBA(0x38bdf8, 0.28),
		SelectionInactive: core.RGBA(0x8899b5, 0.28),
		Scrim:             core.RGBA(0x050811, 0.45),
		Knob:              core.RGB(0xf2f7ff),
	}
	applyDefaultTokens(th)
	return th
}

// HighContrastLight returns a new copy of the WCAG AAA high-contrast light preset theme.
func HighContrastLight() *core.Theme {
	th := &core.Theme{
		Background:        core.RGB(0xf4f6fa),
		Surface:           core.RGB(0xffffff),
		SurfaceHover:      core.RGB(0xe4e9f2),
		SurfaceActive:     core.RGB(0xd0d8e6),
		Border:            core.RGB(0x4a5261),
		BorderStrong:      core.RGB(0x000000),
		Text:              core.RGB(0x000000),
		TextMuted:         core.RGB(0x2a303b),
		Accent:            core.RGB(0x003eb3),
		AccentFill:        core.RGB(0x003399),
		AccentHover:       core.RGB(0x002673),
		AccentActive:      core.RGB(0x001a52),
		AccentText:        core.RGB(0xffffff),
		Danger:            core.RGB(0x99110b),
		DangerFill:        core.RGB(0x99110b),
		DangerHover:       core.RGB(0x7d0d08),
		DangerActive:      core.RGB(0x610906),
		DangerText:        core.RGB(0xffffff),
		Success:           core.RGB(0x0a5c2e),
		SuccessFill:       core.RGB(0x0a5c2e),
		Warning:           core.RGB(0x733d00),
		WarningFill:       core.RGB(0x733d00),
		Focus:             core.RGB(0x003cb3),
		Selection:         core.RGB(0x3b7cf2),
		SelectionInactive: core.RGB(0xd2d8e2),
		Scrim:             core.RGBA(0x000000, 0.5),
		Knob:              core.White,
		HighContrast:      true,
	}
	applyDefaultTokens(th)
	return th
}

// HighContrastDark returns a new copy of the WCAG AAA high-contrast dark preset theme.
func HighContrastDark() *core.Theme {
	th := &core.Theme{
		Background:        core.RGB(0x000000),
		Surface:           core.RGB(0x0d0f14),
		SurfaceHover:      core.RGB(0x1c2029),
		SurfaceActive:     core.RGB(0x2b313e),
		Border:            core.RGB(0xa3abbb),
		BorderStrong:      core.RGB(0xffffff),
		Text:              core.RGB(0xffffff),
		TextMuted:         core.RGB(0xd9dfe8),
		Accent:            core.RGB(0x8ac2ff),
		AccentFill:        core.RGB(0x7ab8ff),
		AccentHover:       core.RGB(0x9bcaff),
		AccentActive:      core.RGB(0x5aa3fa),
		AccentText:        core.RGB(0x000000),
		Danger:            core.RGB(0xff9b92),
		DangerFill:        core.RGB(0x941511),
		DangerHover:       core.RGB(0xa61914),
		DangerActive:      core.RGB(0x750e0a),
		DangerText:        core.RGB(0xffffff),
		Success:           core.RGB(0x5ce672),
		SuccessFill:       core.RGB(0x0b5c2d),
		Warning:           core.RGB(0xf7c552),
		WarningFill:       core.RGB(0x854900),
		Focus:             core.RGB(0xffe066),
		Selection:         core.RGB(0x2663c7),
		SelectionInactive: core.RGB(0x3a404d),
		Scrim:             core.RGBA(0x000000, 0.6),
		Knob:              core.White,
		HighContrast:      true,
	}
	applyDefaultTokens(th)
	return th
}
