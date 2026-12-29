package widgets

import "github.com/linuxsong/ambi/core"

type controlMetrics struct {
	fontSize    float32
	radius      float32
	spinnerSize float32
}

func resolveControlMetrics(th *core.Theme, sz core.ControlSize) controlMetrics {
	const textScale float32 = 1
	switch sz {
	case core.ControlSizeCompact:
		return controlMetrics{
			fontSize:    max(th.FontSize-2, 11) * textScale,
			radius:      max(th.Radius-2, 4),
			spinnerSize: 12 * textScale,
		}
	case core.ControlSizeLarge:
		return controlMetrics{
			fontSize:    (th.FontSize + 1) * textScale,
			radius:      th.Radius + 2,
			spinnerSize: 16 * textScale,
		}
	default:
		return controlMetrics{
			fontSize:    th.FontSize * textScale,
			radius:      th.Radius,
			spinnerSize: 14 * textScale,
		}
	}
}
