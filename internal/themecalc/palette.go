package themecalc

import "math"

// RGBA is a concrete straight-alpha sRGB color with normalized channels in [0, 1].
type RGBA struct {
	R, G, B, A float32
}

// Clamp01Finite clamps v to [0, 1], mapping NaN and negative values to 0.
func Clamp01Finite(v float32) float32 {
	if math.IsNaN(float64(v)) || v <= 0 {
		return 0
	}
	if v >= 1 {
		return 1
	}
	return v
}

// RGB returns an opaque color from 0xRRGGBB.
func RGB(hex uint32) RGBA {
	return RGBAHex(hex, 1)
}

// RGBAHex returns a color from 0xRRGGBB and alpha clamped to [0, 1].
func RGBAHex(hex uint32, alpha float32) RGBA {
	return RGBA{
		R: float32((hex>>16)&0xff) / 255,
		G: float32((hex>>8)&0xff) / 255,
		B: float32(hex&0xff) / 255,
		A: Clamp01Finite(alpha),
	}
}

// WithAlpha returns c with normalized channels and alpha replaced by a clamped to [0, 1].
func (c RGBA) WithAlpha(a float32) RGBA {
	return RGBA{
		R: Clamp01Finite(c.R),
		G: Clamp01Finite(c.G),
		B: Clamp01Finite(c.B),
		A: Clamp01Finite(a),
	}
}

// Mix linearly interpolates from c to other by t clamped to [0, 1].
func (c RGBA) Mix(other RGBA, t float32) RGBA {
	k := Clamp01Finite(t)
	r0, g0, b0, a0 := Clamp01Finite(c.R), Clamp01Finite(c.G), Clamp01Finite(c.B), Clamp01Finite(c.A)
	r1, g1, b1, a1 := Clamp01Finite(other.R), Clamp01Finite(other.G), Clamp01Finite(other.B), Clamp01Finite(other.A)
	return RGBA{
		R: Clamp01Finite(r0 + (r1-r0)*k),
		G: Clamp01Finite(g0 + (g1-g0)*k),
		B: Clamp01Finite(b0 + (b1-b0)*k),
		A: Clamp01Finite(a0 + (a1-a0)*k),
	}
}

// Palette holds the 27 semantic color slots of a built-in theme palette.
type Palette struct {
	Background        RGBA
	Surface           RGBA
	SurfaceHover      RGBA
	SurfaceActive     RGBA
	Border            RGBA
	BorderStrong      RGBA
	Text              RGBA
	TextMuted         RGBA
	Accent            RGBA
	AccentFill        RGBA
	AccentHover       RGBA
	AccentActive      RGBA
	AccentText        RGBA
	Danger            RGBA
	DangerFill        RGBA
	DangerHover       RGBA
	DangerActive      RGBA
	DangerText        RGBA
	Success           RGBA
	SuccessFill       RGBA
	Warning           RGBA
	WarningFill       RGBA
	Focus             RGBA
	Selection         RGBA
	SelectionInactive RGBA
	Scrim             RGBA
	Knob              RGBA
}

// HighContrastPalette returns the WCAG AAA high-contrast base color palette.
func HighContrastPalette(dark bool) Palette {
	if dark {
		return Palette{
			Background:        RGB(0x000000),
			Surface:           RGB(0x0d0f14),
			SurfaceHover:      RGB(0x1c2029),
			SurfaceActive:     RGB(0x2b313e),
			Border:            RGB(0xa3abbb),
			BorderStrong:      RGB(0xffffff),
			Text:              RGB(0xffffff),
			TextMuted:         RGB(0xd9dfe8),
			Accent:            RGB(0x8ac2ff),
			AccentFill:        RGB(0x7ab8ff),
			AccentHover:       RGB(0x9bcaff),
			AccentActive:      RGB(0x5aa3fa),
			AccentText:        RGB(0x000000),
			Danger:            RGB(0xff9b92),
			DangerFill:        RGB(0x941511),
			DangerHover:       RGB(0xa61914),
			DangerActive:      RGB(0x750e0a),
			DangerText:        RGB(0xffffff),
			Success:           RGB(0x5ce672),
			SuccessFill:       RGB(0x0b5c2d),
			Warning:           RGB(0xf7c552),
			WarningFill:       RGB(0x854900),
			Focus:             RGB(0xffe066),
			Selection:         RGB(0x2663c7),
			SelectionInactive: RGB(0x3a404d),
			Scrim:             RGBAHex(0x000000, 0.6),
			Knob:              RGB(0xffffff),
		}
	}
	return Palette{
		Background:        RGB(0xf4f6fa),
		Surface:           RGB(0xffffff),
		SurfaceHover:      RGB(0xe4e9f2),
		SurfaceActive:     RGB(0xd0d8e6),
		Border:            RGB(0x4a5261),
		BorderStrong:      RGB(0x000000),
		Text:              RGB(0x000000),
		TextMuted:         RGB(0x2a303b),
		Accent:            RGB(0x003eb3),
		AccentFill:        RGB(0x003399),
		AccentHover:       RGB(0x002673),
		AccentActive:      RGB(0x001a52),
		AccentText:        RGB(0xffffff),
		Danger:            RGB(0x99110b),
		DangerFill:        RGB(0x99110b),
		DangerHover:       RGB(0x7d0d08),
		DangerActive:      RGB(0x610906),
		DangerText:        RGB(0xffffff),
		Success:           RGB(0x0a5c2e),
		SuccessFill:       RGB(0x0a5c2e),
		Warning:           RGB(0x733d00),
		WarningFill:       RGB(0x733d00),
		Focus:             RGB(0x003cb3),
		Selection:         RGB(0x3b7cf2),
		SelectionInactive: RGB(0xd2d8e2),
		Scrim:             RGBAHex(0x000000, 0.5),
		Knob:              RGB(0xffffff),
	}
}
