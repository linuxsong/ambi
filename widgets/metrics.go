package widgets

import "github.com/linuxsong/ambi/core"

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
}

func resolveControlMetrics(th *core.Theme, sz core.ControlSize) controlMetrics {
	const textScale float32 = 1
	switch sz {
	case core.ControlSizeCompact:
		return controlMetrics{
			minHeight:    max(th.ControlHeight-6, 22) * textScale,
			fontSize:     max(th.FontSize-2, 11) * textScale,
			buttonPadX:   8,
			subtlePadX:   6,
			gap:          4,
			radius:       max(th.Radius-2, 4),
			checkboxSize: 14,
			checkboxMinH: 18,
			switchWidth:  28,
			switchHeight: 16,
			spinnerSize:  12 * textScale,
		}
	case core.ControlSizeLarge:
		return controlMetrics{
			minHeight:    (th.ControlHeight + 8) * textScale,
			fontSize:     (th.FontSize + 1) * textScale,
			buttonPadX:   16,
			subtlePadX:   10,
			gap:          8,
			radius:       th.Radius + 2,
			checkboxSize: 18,
			checkboxMinH: 24,
			switchWidth:  36,
			switchHeight: 20,
			spinnerSize:  16 * textScale,
		}
	default:
		return controlMetrics{
			minHeight:    th.ControlHeight * textScale,
			fontSize:     th.FontSize * textScale,
			buttonPadX:   12,
			subtlePadX:   8,
			gap:          6,
			radius:       th.Radius,
			checkboxSize: 16,
			checkboxMinH: 20,
			switchWidth:  32,
			switchHeight: 18,
			spinnerSize:  14 * textScale,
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
