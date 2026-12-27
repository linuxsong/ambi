package core

const elevationDarkLuminanceThreshold = 0.2

var (
	elevationLightShadows = [4]BoxShadow{
		ElevationRaised:   {Offset: Point{Y: 1}, Blur: 2, Color: RGBA(0x000000, 0.12)},
		ElevationFloating: {Offset: Point{Y: 4}, Blur: 12, Color: RGBA(0x000000, 0.16)},
		ElevationModal:    {Offset: Point{Y: 12}, Blur: 32, Color: RGBA(0x000000, 0.22)},
	}
	elevationDarkShadows = [4]BoxShadow{
		ElevationRaised:   {Offset: Point{Y: 1}, Blur: 4, Color: RGBA(0x000000, 0.38)},
		ElevationFloating: {Offset: Point{Y: 5}, Blur: 16, Color: RGBA(0x000000, 0.46)},
		ElevationModal:    {Offset: Point{Y: 12}, Blur: 36, Color: RGBA(0x000000, 0.55)},
	}
	elevationTonalLifts = [4]float32{
		ElevationRaised:   0.02,
		ElevationFloating: 0.04,
		ElevationModal:    0.06,
	}
	elevationHighlightAlphas = [4]float32{
		ElevationRaised:   0.08,
		ElevationFloating: 0.10,
		ElevationModal:    0.12,
	}
)

// resolvedElevation holds stack-allocated visual surface, shadow, and inner-border
// parameters derived from a node's resolvedStyle and effective Theme.
type resolvedElevation struct {
	bg                    ResolvedColor
	bgSet                 bool
	innerBorder           ResolvedColor
	innerBorderW          float32
	precompositeHighlight bool
	shadow                BoxShadow     // Color is always materialized literal
	shadowColor           ResolvedColor // resolved literal color of shadow
	shadowSet             bool
	dark                  bool
}

func elevationIndex(elev Elevation) uint8 {
	if elev > ElevationModal {
		return 0
	}
	return uint8(elev)
}

func elevationLightShadow(elev Elevation) BoxShadow {
	return elevationLightShadows[elevationIndex(elev)]
}

func elevationDarkShadow(elev Elevation) BoxShadow {
	return elevationDarkShadows[elevationIndex(elev)]
}

func elevationTonalLift(elev Elevation) float32 {
	return elevationTonalLifts[elevationIndex(elev)]
}

func elevationHighlightAlpha(elev Elevation) float32 {
	return elevationHighlightAlphas[elevationIndex(elev)]
}

func tonalLift(base ResolvedColor, amount float32) ResolvedColor {
	if amount <= 0 || base.A <= 0 {
		return base
	}
	t := clamp01Finite(amount)
	return ResolvedColor{
		R: clamp01Finite(base.R + (1-base.R)*t),
		G: clamp01Finite(base.G + (1-base.G)*t),
		B: clamp01Finite(base.B + (1-base.B)*t),
		A: clamp01Finite(base.A),
	}
}

func firstOpaqueResolved(primary, fallback ResolvedColor) ResolvedColor {
	if primary.A >= 1 {
		return primary
	}
	if fallback.A >= 1 {
		return fallback
	}
	if primary.A > 0 {
		return primary
	}
	if fallback.A > 0 {
		return fallback
	}
	return ResolvedColor{}
}

// elevationBaseSurface computes the effective base surface for Elevation using
// Theme.SurfaceColor(Surface1) (DE-3=A1) composited over Theme.Background.
func elevationBaseSurface(th *Theme) ResolvedColor {
	backdrop := th.Background.Resolve(th)
	if backdrop.A == 0 {
		backdrop = ResolvedColor{R: 1, G: 1, B: 1, A: 1}
	}
	baseSurf := th.SurfaceColor(Surface1).Resolve(th)
	if baseSurf.A == 0 {
		return backdrop
	}
	if baseSurf.A < 1 {
		return blendColorOver(baseSurf, backdrop)
	}
	return baseSurf
}

func resolveElevationSurface(rs *resolvedStyle, elev Elevation, th *Theme, out *resolvedElevation) {
	hasExplicitBg := rs.set[0]&sBg != 0
	if elev == ElevationNone {
		if hasExplicitBg || rs.set[0]&sDefaultBg != 0 {
			out.bg = rs.resolveBg(th)
			out.bgSet = true
		}
		return
	}

	baseSurf := elevationBaseSurface(th)
	classifySurf := baseSurf
	if hasExplicitBg {
		out.bg = rs.resolveBg(th)
		out.bgSet = true
		if out.bg.A > 0 {
			if out.bg.A < 1 {
				classifySurf = blendColorOver(out.bg, baseSurf)
			} else {
				classifySurf = out.bg
			}
		}
		out.dark = !th.HighContrast && relativeLuminance(classifySurf) < elevationDarkLuminanceThreshold
		return
	}

	// Elevation surface wins over sDefaultBg; sDefaultBg never affects dark classification.
	out.dark = !th.HighContrast && relativeLuminance(classifySurf) < elevationDarkLuminanceThreshold
	surf := baseSurf
	if out.dark {
		surf = tonalLift(surf, elevationTonalLift(elev))
	}
	out.bg = surf
	out.bgSet = true
}

func resolveElevationInnerBorder(elev Elevation, th *Theme, out *resolvedElevation) {
	if th.HighContrast {
		c := firstOpaqueResolved(th.BorderStrong.Resolve(th), th.Border.Resolve(th))
		if c.A > 0 {
			out.innerBorder = c
			out.innerBorderW = 1
			out.precompositeHighlight = c.A < 1
		}
		return
	}
	if out.dark {
		if a := elevationHighlightAlpha(elev); a > 0 {
			out.innerBorder = ResolvedColor{R: 1, G: 1, B: 1, A: a}
			out.innerBorderW = 1
			out.precompositeHighlight = true
		}
	}
}

// resolveElevation is the single pure derivation function for surface background
// precedence (explicit Background > Elevation surface > DefaultBackground),
// materialized shadow, and 1 px visual inner border/highlight.
func resolveElevation(rs *resolvedStyle, th *Theme) resolvedElevation {
	if th == nil {
		th = &lightThemeBase
	}
	if rs == nil {
		return resolvedElevation{}
	}

	var out resolvedElevation
	elev := rs.elevationValue()
	resolveElevationSurface(rs, elev, th, &out)

	switch {
	case rs.set[1]&sShadow != 0:
		out.shadow = rs.resolveShadow(th)
	case elev != ElevationNone && !th.HighContrast:
		if out.dark {
			out.shadow = elevationDarkShadow(elev)
		} else {
			out.shadow = elevationLightShadow(elev)
		}
	}
	out.shadowColor = out.shadow.Color.Resolve(th)
	out.shadowSet = out.shadowColor.A > 0

	if elev != ElevationNone {
		resolveElevationInnerBorder(elev, th, &out)
	}
	return out
}
