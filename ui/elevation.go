package ui

import (
	"time"

	"github.com/linuxsong/ambi/internal/scene"
)

var (
	darkShadowRaisedPreset   = BoxShadow{Offset: Point{Y: 1}, Blur: 4, Color: RGBA(0x000000, 0.38)}
	darkShadowFloatingPreset = BoxShadow{Offset: Point{Y: 5}, Blur: 16, Color: RGBA(0x000000, 0.46)}
	darkShadowModalPreset    = BoxShadow{Offset: Point{Y: 12}, Blur: 36, Color: RGBA(0x000000, 0.55)}
)

// resolvedElevation holds the theme-aware visual result of resolving a Style's
// Elevation without modifying the Style's original declaration bits.
type resolvedElevation struct {
	bg                    Color
	bgSet                 bool
	innerBorder           Color
	innerBorderW          float32
	precompositeHighlight bool
	shadow                BoxShadow
	shadowSet             bool
	dark                  bool
}

func elevationLightShadow(level Elevation) BoxShadow {
	switch level {
	case ElevationRaised:
		return shadowSmPreset
	case ElevationFloating:
		return shadowMdPreset
	case ElevationModal:
		return shadowLgPreset
	default:
		return BoxShadow{}
	}
}

func elevationDarkShadow(level Elevation) BoxShadow {
	switch level {
	case ElevationRaised:
		return darkShadowRaisedPreset
	case ElevationFloating:
		return darkShadowFloatingPreset
	case ElevationModal:
		return darkShadowModalPreset
	default:
		return BoxShadow{}
	}
}

func elevationTonalLift(level Elevation) float32 {
	switch level {
	case ElevationRaised:
		return 0.02
	case ElevationFloating:
		return 0.04
	case ElevationModal:
		return 0.06
	default:
		return 0
	}
}

func elevationHighlightAlpha(level Elevation) float32 {
	switch level {
	case ElevationRaised:
		return 0.08
	case ElevationFloating:
		return 0.10
	case ElevationModal:
		return 0.12
	default:
		return 0
	}
}

func tonalLift(base Color, amount float32) Color {
	if amount <= 0 || base.A <= 0 {
		return base
	}
	t := float32(clamp01f64(amount))
	return Color{
		R: base.R + (1-base.R)*t,
		G: base.G + (1-base.G)*t,
		B: base.B + (1-base.B)*t,
		A: base.A,
	}
}

// effectiveElevationSurfaceBase returns the surface base color used to classify
// dark mode (< 0.2 relative luminance). Priority: dynamic BgFrom falls back to
// th.Background; otherwise explicit fixed .Bg -> internal .defaultBg -> th.Surface.
func effectiveElevationSurfaceBase(s *Style, th *Theme, hasDynBg bool) Color {
	if th == nil {
		th = LightTheme()
	}
	backdrop := firstOpaque(th.Background, White)
	themeSurface := th.Surface
	if themeSurface.A == 0 {
		themeSurface = backdrop
	} else if themeSurface.A < 1 {
		themeSurface = blendColorOver(themeSurface, backdrop)
	}
	if hasDynBg {
		return backdrop
	}
	if s != nil {
		if s.set[0]&sBg != 0 {
			if s.bg.A > 0 {
				if s.bg.A < 1 {
					return blendColorOver(s.bg, themeSurface)
				}
				return s.bg
			}
			return themeSurface
		}
		if s.set[0]&sDefaultBg != 0 {
			if s.bg.A > 0 {
				if s.bg.A < 1 {
					return blendColorOver(s.bg, backdrop)
				}
				return s.bg
			}
			return themeSurface
		}
	}
	return themeSurface
}

func elevationIsDarkSurface(s *Style, th *Theme, hasDynBg bool) bool {
	return relativeLuminance(effectiveElevationSurfaceBase(s, th, hasDynBg)) < 0.2
}

func hasActiveBorderWidth(s *Style) bool {
	for _, w := range s.borderW {
		if w > 0 {
			return true
		}
	}
	if s.set[1]&(sBorderStart|sBorderEnd) != 0 {
		lv := s.layoutRareValues()
		if lv.borderLogical[0] > 0 || lv.borderLogical[1] > 0 {
			return true
		}
	}
	return false
}

func hasActiveBorder(s *Style) bool {
	return s != nil && hasActiveBorderWidth(s) && s.set[0]&sBorderC != 0 && s.borderC.A > 0
}

// resolveElevation computes the theme-aware background fill, shadow, and visual
// inner outline for s under th without modifying s's declaration bits.
func resolveElevation(s *Style, th *Theme, hasDynBg bool) resolvedElevation {
	if th == nil {
		th = LightTheme()
	}
	var out resolvedElevation
	if s == nil {
		return out
	}

	elev := s.elevationValue()
	isDark := false
	if elev != ElevationNone {
		isDark = !th.HighContrast && elevationIsDarkSurface(s, th, hasDynBg)
		out.dark = isDark
	}

	// Three-tier background priority:
	// explicit .Bg() > Elevation surface color > built-in flat defaultBg.
	switch {
	case s.set[0]&sBg != 0:
		out.bg = s.bg
		out.bgSet = true
	case elev != ElevationNone:
		baseSurface := th.Surface
		if baseSurface.A == 0 {
			baseSurface = firstOpaque(th.Background, White)
		}
		if !th.HighContrast && isDark {
			baseSurface = tonalLift(baseSurface, elevationTonalLift(elev))
		}
		out.bg = baseSurface
		out.bgSet = true
	case s.set[0]&sDefaultBg != 0:
		out.bg = s.bg
		out.bgSet = true
	}

	// Shadow priority: explicit .Shadow() (including BoxShadow{}) > Elevation shadow.
	switch {
	case s.set[1]&sShadow != 0:
		out.shadow = s.shadowValue()
	case elev != ElevationNone && !th.HighContrast:
		if isDark {
			out.shadow = elevationDarkShadow(elev)
		} else {
			out.shadow = elevationLightShadow(elev)
		}
	}
	out.shadowSet = out.shadow.Color.A > 0

	// Purely visual 1 px inner outline / highlight candidates (draw-time visibility
	// is gated on the evaluated post-binding/transition border style in paintNode).
	if elev != ElevationNone {
		switch {
		case th.HighContrast:
			if c := firstOpaque(th.BorderStrong, th.Border); c.A > 0 {
				out.innerBorder = c
				out.innerBorderW = 1
				out.precompositeHighlight = c.A < 1
			}
		case isDark:
			if a := elevationHighlightAlpha(elev); a > 0 {
				out.innerBorder = White.WithAlpha(a)
				out.innerBorderW = 1
				out.precompositeHighlight = true
			}
		}
	}
	return out
}

func (f *frame) dynamicElevationBackground(n *node) bool {
	pb := n.paintBindings()
	return pb != nil && (pb.bg != nil && f.paintStateMask(n)&sBg == 0 || len(pb.styles) > 0)
}

// prepareBuildStyle is the shared Elevation entry point across Div, Text, Image,
// and WebView. It preserves s's original declaration bits while feeding resolved
// elevation background targets into transition animation when allowAnimate is true.
func (b *builder) prepareBuildStyle(n *node, s *Style, st *elemState, allowAnimate bool) (animOpacity float32, moving, effectMoving bool, wakeAt time.Time, target Style, hasTarget bool) {
	if !allowAnimate || n.hidden || st == nil || s.set[0]&sTransition == 0 || s.transition <= 0 || (n.hasPaintBindings() && n.id != "") {
		return -1, false, false, time.Time{}, Style{}, false
	}
	targetSet, targetBG, targetBorder, targetText, targetMotion := s.set, s.bg, s.borderC, s.textColor, s.motion
	targetBg, targetBgSet := s.bg, s.set[0]&(sBg|sDefaultBg) != 0
	if s.set[1]&sElevation != 0 {
		elev := resolveElevation(s, b.th, b.f.dynamicElevationBackground(n))
		targetBg, targetBgSet = elev.bg, elev.bgSet
	}
	animOpacity, moving, effectMoving, wakeAt = b.stageStyleTransition(s, st, targetBg, targetBgSet)
	if moving || !wakeAt.IsZero() {
		target = *s
		target.set, target.bg, target.borderC, target.textColor = targetSet, targetBG, targetBorder, targetText
		target.motion = targetMotion
		hasTarget = true
	}
	return animOpacity, moving, effectMoving, wakeAt, target, hasTarget
}

// The GPU clamps sigma to 0.2 physical pixels. Give Shadow.Extent the
// equivalent blur so its three-sigma bounds include the same 0.6 px fringe.
const minBoxShadowBlur = 0.4

func coverBoxShadowInk(e *hitExtent, b Rect, k, scale float32, sh BoxShadow) {
	if sh.Color.A <= 0 {
		return
	}
	x, y := k*sh.Offset.X, k*sh.Offset.Y
	d := max(0, k*sh.Spread+1.5*max(k*sh.Blur, minBoxShadowBlur/scale))
	e.cover(b.X+x-d, b.Y+y-d, b.X+x+b.Width+d, b.Y+y+b.Height+d)
}

func (b *builder) emitBoxShadow(sc *scene.Scene, n *node, radii [4]float32, sh BoxShadow, ls float32, opacity float32) {
	r := n.bounds
	r.X, r.Y = r.X+n.zoom*sh.Offset.X, r.Y+n.zoom*sh.Offset.Y
	sc.AddShadow(scene.Shadow{
		Bounds: b.phys(r),
		Radii:  scaleStyleRadii(radii, ls),
		Blur:   max(sh.Blur*ls, minBoxShadowBlur/sc.Transform().Scale),
		Spread: sh.Spread * ls,
		Color:  toSceneColor(sh.Color, opacity),
	})
}

//go:noinline
func (b *builder) paintElevatedNode(sc *scene.Scene, n *node, s *Style, dyn paintNodeDyn, fadeScrim bool, fxAlpha, ls, opacity float32) {
	var hasDynBg bool
	declStyle := s
	if b.f.colorTargets != nil {
		if target, ok := b.f.colorTargets[n]; ok {
			declStyle = &target
		}
	}
	if dyn.hasDyn {
		hasDynBg = dyn.elevDynBg
		if declStyle == s {
			if override, ok := b.f.paintOverrides[n]; ok {
				declStyle = &override
			} else {
				declStyle = &n.style
			}
		}
	} else {
		hasDynBg = b.f.dynamicElevationBackground(n)
	}
	elev := resolveElevation(declStyle, b.th, hasDynBg)
	fill := elev.bg
	if s.set[0]&sBg != 0 {
		fill = s.bg
	}
	if fadeScrim {
		fill.A *= fxAlpha
	}
	if elev.shadowSet {
		b.emitBoxShadow(sc, n, s.radii, elev.shadow, ls, opacity)
	}
	if elev.innerBorderW > 0 && !hasActiveBorder(s) {
		borderC := elev.innerBorder
		if elev.precompositeHighlight {
			borderC = blendColorOver(elev.innerBorder, fill)
		}
		sc.AddQuad(scene.Quad{
			Bounds:      b.phys(n.bounds),
			Fill:        toSceneColor(fill, opacity),
			BorderColor: toSceneColor(borderC, opacity),
			BorderWidth: elev.innerBorderW * ls,
			Radii:       scaleStyleRadii(s.radii, ls),
		})
	} else if !uniformEdges(s.borderW) {
		b.paintEdgeBorder(sc, n, s, fill, opacity)
	} else if fill.A > 0 || (s.borderW[0] > 0 && s.borderC.A > 0 && s.set[0]&sBorderC != 0) {
		sc.AddQuad(scene.Quad{
			Bounds:      b.phys(n.bounds),
			Fill:        toSceneColor(fill, opacity),
			BorderColor: toSceneColor(s.borderC, opacity),
			BorderWidth: s.borderW[0] * ls,
			Radii:       scaleStyleRadii(s.radii, ls),
		})
	}
}
