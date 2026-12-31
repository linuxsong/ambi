package calendar

import (
	"math"

	"github.com/linuxsong/ambi/core"
)

type controlMetrics struct {
	baseHeight float32
	minHeight  float32
	fontSize   float32
	radius     float32
}

func roundControlPx(v float32) float32 {
	return float32(math.Round(float64(v)))
}

func resolveControlMetrics(th *core.Theme, sz core.ControlSize, textScale float32) controlMetrics {
	scale := float32(1)
	if textScale > 1 && !math.IsNaN(float64(textScale)) && !math.IsInf(float64(textScale), 0) {
		scale = textScale
	}
	var baseH, fontSize, radius float32
	switch sz {
	case core.ControlSizeCompact:
		baseH = max(th.ControlHeight-6, 22)
		fontSize = max(th.FontSize-2, 11)
		radius = max(th.Radius-2, 4)
	case core.ControlSizeLarge:
		baseH = th.ControlHeight + 8
		fontSize = th.FontSize + 1
		radius = th.Radius + 2
	default:
		baseH = th.ControlHeight
		fontSize = th.FontSize
		radius = th.Radius
	}
	return controlMetrics{
		baseHeight: baseH,
		minHeight:  roundControlPx(baseH * scale),
		fontSize:   fontSize,
		radius:     radius,
	}
}
