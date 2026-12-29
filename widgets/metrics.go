package widgets

import (
	"math"

	"github.com/linuxsong/ambi/core"
)

type controlMetrics struct {
	minHeight    float32
	fontSize     float32
	buttonPadX   float32
	subtlePadX   float32
	gap          float32
	radius       float32
	checkboxSize float32
	checkboxMinH float32
	switchWidth  float32
	switchHeight float32
	spinnerSize  float32
	badgeMinSize float32
}

func roundControlPx(v float32) float32 {
	return float32(math.Round(float64(v)))
}

// resolveControlMetrics derives control geometry and unscaled base font size
// from th, sz, and textScale. Derived heights and vector spinner/badge bounds
// scale with max(1, textScale), while fontSize stays unscaled because core's
// text layout engine applies layoutTextScale once (ADR-074 §4.1).
func resolveControlMetrics(th *core.Theme, sz core.ControlSize, textScale float32) controlMetrics {
	scale := float32(1)
	if textScale > 1 && !math.IsNaN(float64(textScale)) && !math.IsInf(float64(textScale), 0) {
		scale = textScale
	}
	badgeMin := roundControlPx(18 * scale)
	switch sz {
	case core.ControlSizeCompact:
		return controlMetrics{
			minHeight:    roundControlPx(max(th.ControlHeight-6, 22) * scale),
			fontSize:     max(th.FontSize-2, 11),
			buttonPadX:   8,
			subtlePadX:   6,
			gap:          4,
			radius:       max(th.Radius-2, 4),
			checkboxSize: 14,
			checkboxMinH: roundControlPx(18 * scale),
			switchWidth:  28,
			switchHeight: 16,
			spinnerSize:  roundControlPx(12 * scale),
			badgeMinSize: badgeMin,
		}
	case core.ControlSizeLarge:
		return controlMetrics{
			minHeight:    roundControlPx((th.ControlHeight + 8) * scale),
			fontSize:     th.FontSize + 1,
			buttonPadX:   16,
			subtlePadX:   10,
			gap:          8,
			radius:       th.Radius + 2,
			checkboxSize: 18,
			checkboxMinH: roundControlPx(24 * scale),
			switchWidth:  36,
			switchHeight: 20,
			spinnerSize:  roundControlPx(16 * scale),
			badgeMinSize: badgeMin,
		}
	default:
		return controlMetrics{
			minHeight:    roundControlPx(th.ControlHeight * scale),
			fontSize:     th.FontSize,
			buttonPadX:   12,
			subtlePadX:   8,
			gap:          6,
			radius:       th.Radius,
			checkboxSize: 16,
			checkboxMinH: roundControlPx(20 * scale),
			switchWidth:  32,
			switchHeight: 18,
			spinnerSize:  roundControlPx(14 * scale),
			badgeMinSize: badgeMin,
		}
	}
}

// blendOver composites straight-alpha foreground fg over background bg.
func blendOver(fg, bg core.ResolvedColor) core.ResolvedColor {
	a := float64(clamp01(fg.A))
	ba := float64(clamp01(bg.A))
	inv := 1 - a
	outA := a + ba*inv
	if outA <= 0 {
		return core.ResolvedColor{}
	}
	return core.ResolvedColor{
		R: clamp01(float32((float64(fg.R)*a + float64(bg.R)*ba*inv) / outA)),
		G: clamp01(float32((float64(fg.G)*a + float64(bg.G)*ba*inv) / outA)),
		B: clamp01(float32((float64(fg.B)*a + float64(bg.B)*ba*inv) / outA)),
		A: clamp01(float32(outA)),
	}
}
