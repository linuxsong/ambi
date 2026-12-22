package theme

import (
	"math"
	"slices"

	"github.com/linuxsong/ambi/core"
)

const (
	// darkLuminanceThreshold is the WCAG equal-contrast midpoint between black and white.
	darkLuminanceThreshold = 0.179

	aaTargetContrast  = 4.6
	aaaTargetContrast = 7.05
	nonTextMinRatio   = 3.05

	selectionAAContrast  = 4.5
	selectionAAAContrast = 7.0
)

// WithAccent returns a new copy of base with its accent, focus, and selection
// tokens derived from accent and calibrated for WCAG contrast against the base
// surfaces. When base is nil, Light() is used. When accent resolves to a zero,
// transparent, or NaN-alpha color, the returned copy keeps the base accent family.
// All derived token slots written to the returned theme are literal colors.
func WithAccent(base *core.Theme, accent core.Color) *core.Theme {
	var out core.Theme
	if base == nil {
		out = *Light()
	} else {
		out = *base
	}
	// Resolve against an immutable snapshot of the original base so semantic
	// inputs such as core.ColorAccent never loop against mutated fields of out.
	ref := out

	raw := accent.Resolve(&ref)
	if !(raw.A > 0) {
		return &out
	}
	raw.A = 1

	dark := isDarkBase(&ref)
	hc := out.HighContrast

	surfaceBgs := collectSurfaceBackgrounds(&ref, dark)
	coreBgs := collectCoreBackgrounds(&ref, dark)
	textCol := ref.Text.Resolve(&ref)
	if !(textCol.A > 0) {
		textCol = defaultInk(dark)
	}

	minFgContrast := aaTargetContrast
	towardFg := opaqueBlack()
	if dark {
		towardFg = opaqueWhite()
	}
	if hc {
		minFgContrast = aaaTargetContrast
	}

	accentFG := ensureContrastAgainst(raw, surfaceBgs, minFgContrast, towardFg, true)
	out.Accent = accentFG.Color()

	fill, hover, active, accentText := deriveAccentFills(raw, accentFG, coreBgs, dark, hc)
	out.AccentFill = fill.Color()
	out.AccentHover = hover.Color()
	out.AccentActive = active.Color()
	out.AccentText = accentText.Color()

	out.Focus = deriveFocusColor(accentFG, dark, hc).Color()
	out.Selection = deriveSelectionColor(&ref, raw, accentFG, textCol, coreBgs, dark, hc).Color()
	out.SelectionInactive = deriveSelectionInactive(&ref, textCol, coreBgs, dark, hc).Color()
	return &out
}

func isDarkBase(ref *core.Theme) bool {
	bg := ref.Background.Resolve(ref)
	if !(bg.A > 0) {
		return false
	}
	return relativeLuminance(bg) < darkLuminanceThreshold
}

func opaqueWhite() core.ResolvedColor { return core.ResolvedColor{R: 1, G: 1, B: 1, A: 1} }
func opaqueBlack() core.ResolvedColor { return core.ResolvedColor{R: 0, G: 0, B: 0, A: 1} }

func defaultInk(dark bool) core.ResolvedColor {
	if dark {
		return opaqueWhite()
	}
	return opaqueBlack()
}

func appendUniqueOpaque(dst []core.ResolvedColor, c core.ResolvedColor) []core.ResolvedColor {
	if !(c.A > 0) {
		return dst
	}
	c.A = 1
	if slices.Contains(dst, c) {
		return dst
	}
	return append(dst, c)
}

func collectCoreBackgrounds(ref *core.Theme, dark bool) []core.ResolvedColor {
	bgs := make([]core.ResolvedColor, 0, 2)
	bgs = appendUniqueOpaque(bgs, ref.Background.Resolve(ref))
	bgs = appendUniqueOpaque(bgs, ref.Surface.Resolve(ref))
	if len(bgs) == 0 {
		return []core.ResolvedColor{defaultInk(!dark)}
	}
	return bgs
}

func collectSurfaceBackgrounds(ref *core.Theme, dark bool) []core.ResolvedColor {
	bgs := make([]core.ResolvedColor, 0, 6)
	bgs = appendUniqueOpaque(bgs, ref.Background.Resolve(ref))
	bgs = appendUniqueOpaque(bgs, ref.Surface.Resolve(ref))
	levels := [4]core.SurfaceLevel{core.Surface0, core.Surface1, core.Surface2, core.Surface3}
	for _, level := range levels {
		bgs = appendUniqueOpaque(bgs, ref.SurfaceColor(level).Resolve(ref))
	}
	if len(bgs) == 0 {
		return []core.ResolvedColor{defaultInk(!dark)}
	}
	return bgs
}

func deriveAccentFills(
	raw, accentFG core.ResolvedColor,
	coreBgs []core.ResolvedColor,
	dark, hc bool,
) (fill, hover, active, text core.ResolvedColor) {
	if hc {
		return deriveHighContrastFills(accentFG, coreBgs, dark)
	}
	darkInk := core.RGB(0x0b0f17).Resolve(nil)
	if contrastRatio(opaqueWhite(), raw) >= 3.2 {
		return deriveLightTextFills(raw, opaqueWhite(), aaTargetContrast, dark)
	}
	return deriveDarkTextFills(raw, darkInk, aaTargetContrast)
}

func deriveLightTextFills(
	seed, ink core.ResolvedColor,
	minContrast float64,
	dark bool,
) (fill, hover, active, text core.ResolvedColor) {
	fill = ensureContrastAgainst(seed, []core.ResolvedColor{ink}, minContrast, opaqueBlack(), false)
	hover = fill.Mix(opaqueBlack(), 0.10)
	active = fill.Mix(opaqueBlack(), 0.22)
	if dark {
		hoverCand := fill.Mix(opaqueWhite(), 0.10)
		if contrastRatio(ink, hoverCand) >= minContrast {
			hover = hoverCand
		}
		active = fill.Mix(opaqueBlack(), 0.18)
	}
	hover = ensureContrastAgainst(hover, []core.ResolvedColor{ink}, minContrast, opaqueBlack(), false)
	active = ensureContrastAgainst(active, []core.ResolvedColor{ink}, minContrast, opaqueBlack(), false)
	return fill, hover, active, ink
}

func deriveDarkTextFills(
	seed, ink core.ResolvedColor,
	minContrast float64,
) (fill, hover, active, text core.ResolvedColor) {
	fill = ensureContrastAgainst(seed, []core.ResolvedColor{ink}, minContrast, opaqueWhite(), false)
	hoverCand := fill.Mix(opaqueBlack(), 0.08)
	if contrastRatio(ink, hoverCand) >= minContrast {
		hover = hoverCand
		activeCand := fill.Mix(opaqueBlack(), 0.16)
		if contrastRatio(ink, activeCand) >= minContrast {
			active = activeCand
		} else {
			active = hover
		}
		return fill, hover, active, ink
	}
	hover = ensureContrastAgainst(fill.Mix(opaqueWhite(), 0.12), []core.ResolvedColor{ink}, minContrast, opaqueWhite(), false)
	active = ensureContrastAgainst(fill.Mix(opaqueWhite(), 0.22), []core.ResolvedColor{ink}, minContrast, opaqueWhite(), false)
	return fill, hover, active, ink
}

func deriveHighContrastFills(
	accentFG core.ResolvedColor,
	coreBgs []core.ResolvedColor,
	dark bool,
) (fill, hover, active, text core.ResolvedColor) {
	// High-contrast mode seeds fills from the calibrated accentFG so the fill
	// starts above AAA contrast against the background (automatically >= 3:1).
	whiteRatio := contrastRatio(opaqueWhite(), accentFG)
	blackRatio := contrastRatio(opaqueBlack(), accentFG)
	var target core.ResolvedColor
	if whiteRatio >= blackRatio {
		fill, hover, active, text = deriveLightTextFills(accentFG, opaqueWhite(), aaaTargetContrast, dark)
		target = opaqueBlack()
	} else {
		fill, hover, active, text = deriveDarkTextFills(accentFG, opaqueBlack(), aaaTargetContrast)
		target = opaqueWhite()
	}
	// Guarantee non-text 3:1 contrast against Background and Surface even on
	// unusual custom high-contrast base themes without reducing contrast vs text.
	if minContrastAgainst(fill, coreBgs) < nonTextMinRatio {
		fill = ensureContrastAgainst(fill, coreBgs, nonTextMinRatio, target, true)
	}
	return fill, hover, active, text
}

func deriveFocusColor(accentFG core.ResolvedColor, dark, hc bool) core.ResolvedColor {
	if hc {
		return accentFG.WithAlpha(1)
	}
	alpha := float32(0.55)
	if dark {
		alpha = 0.60
	}
	return accentFG.WithAlpha(alpha)
}

func deriveSelectionColor(
	ref *core.Theme,
	raw, accentFG, textCol core.ResolvedColor,
	coreBgs []core.ResolvedColor,
	dark, hc bool,
) core.ResolvedColor {
	if hc {
		return deriveHighContrastSelection(ref, raw, accentFG, textCol, coreBgs, dark)
	}
	baseAlpha := float32(0.25)
	if dark {
		baseAlpha = 0.30
	}
	alphas := [...]float32{baseAlpha, 0.22, 0.18, 0.14, 0.10, 0.08, 0.05}
	for _, alpha := range alphas {
		cand := raw.WithAlpha(alpha)
		if textContrastOK(textCol, cand, coreBgs, selectionAAContrast) {
			return cand
		}
	}
	fallback := ref.Selection.Resolve(ref)
	if fallback.A > 0 && textContrastOK(textCol, fallback, coreBgs, selectionAAContrast) {
		return fallback
	}
	return raw.WithAlpha(0.05)
}

func deriveHighContrastSelection(
	ref *core.Theme,
	raw, accentFG, textCol core.ResolvedColor,
	coreBgs []core.ResolvedColor,
	dark bool,
) core.ResolvedColor {
	start := ref.Surface.Resolve(ref)
	if !(start.A > 0) {
		start = coreBgs[0]
	}
	start.A = 1

	// Move just past 3:1 against Background and Surface while preserving at
	// least 4.5:1 contrast for regular Text drawn over Selection.
	targets := [...]core.ResolvedColor{accentFG, raw, defaultInk(!dark), defaultInk(dark)}
	for _, target := range targets {
		cand := ensureContrastAgainst(start, coreBgs, nonTextMinRatio, target, true)
		if minContrastAgainst(cand, coreBgs) >= 3.0 &&
			textContrastOK(textCol, cand, coreBgs, selectionAAContrast) {
			return cand
		}
	}
	fallback := ref.Selection.Resolve(ref)
	if fallback.A > 0 {
		fallback.A = 1
		return fallback
	}
	return ensureContrastAgainst(start, coreBgs, nonTextMinRatio, defaultInk(dark), true)
}

func deriveSelectionInactive(
	ref *core.Theme,
	textCol core.ResolvedColor,
	coreBgs []core.ResolvedColor,
	dark, hc bool,
) core.ResolvedColor {
	minContrast := selectionAAContrast
	if hc {
		minContrast = selectionAAAContrast
	}

	sel := ref.SelectionInactive.Resolve(ref)
	if ref.SelectionInactive == (core.Color{}) || !(sel.A > 0) {
		sel = defaultSelectionInactive(dark, hc)
	}
	if textContrastOK(textCol, sel, coreBgs, minContrast) {
		return sel
	}
	if !hc && sel.A < 1 {
		for _, scale := range [...]float32{0.8, 0.6, 0.4, 0.25, 0.15} {
			cand := sel.WithAlpha(sel.A * scale)
			if textContrastOK(textCol, cand, coreBgs, minContrast) {
				return cand
			}
		}
	}
	// Neutral fallback moving toward the base surface guarantees legibility
	// without tinting unfocused selection with the accent hue.
	neutral := defaultSelectionInactive(dark, hc)
	neutral.A = 1
	target := coreBgs[0]
	return ensureContrastAgainst(neutral, []core.ResolvedColor{textCol}, minContrast, target, false)
}

func defaultSelectionInactive(dark, hc bool) core.ResolvedColor {
	switch {
	case hc && dark:
		return core.RGB(0x3a404d).Resolve(nil)
	case hc:
		return core.RGB(0xd2d8e2).Resolve(nil)
	case dark:
		return core.RGBA(0x8c8c8c, 0.3).Resolve(nil)
	default:
		return core.RGBA(0x808080, 0.25).Resolve(nil)
	}
}

func textContrastOK(textCol, overlay core.ResolvedColor, bgs []core.ResolvedColor, minRatio float64) bool {
	for _, bg := range bgs {
		eff := overlay
		if eff.A < 1 {
			eff = blendColorOver(eff, bg)
		}
		if contrastRatio(textCol, eff) < minRatio {
			return false
		}
	}
	return true
}

func clamp01f64(v float32) float64 {
	if math.IsNaN(float64(v)) || v <= 0 {
		return 0
	}
	if v >= 1 {
		return 1
	}
	return float64(v)
}

// blendColorOver composites straight-alpha foreground fg over background bg.
func blendColorOver(fg, bg core.ResolvedColor) core.ResolvedColor {
	if fg.A >= 1 {
		return core.ResolvedColor{R: float32(clamp01f64(fg.R)), G: float32(clamp01f64(fg.G)), B: float32(clamp01f64(fg.B)), A: 1}
	}
	if fg.A <= 0 {
		return bg
	}
	a := clamp01f64(fg.A)
	ba := clamp01f64(bg.A)
	outA := a + ba*(1-a)
	if outA <= 0 {
		return core.ResolvedColor{}
	}
	return core.ResolvedColor{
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

func relativeLuminance(c core.ResolvedColor) float64 {
	return 0.2126*srgbChannelLuminance(c.R) +
		0.7152*srgbChannelLuminance(c.G) +
		0.0722*srgbChannelLuminance(c.B)
}

// contrastRatio returns the WCAG 2.2 luminance contrast ratio in [1, 21].
// Translucent foreground colors are composited over bg first.
func contrastRatio(fg, bg core.ResolvedColor) float64 {
	if fg.A < 1 {
		fg = blendColorOver(fg, bg)
	}
	la, lb := relativeLuminance(fg), relativeLuminance(bg)
	if la < lb {
		la, lb = lb, la
	}
	return (la + 0.05) / (lb + 0.05)
}

func minContrastAgainst(fg core.ResolvedColor, bgs []core.ResolvedColor) float64 {
	best := math.MaxFloat64
	for _, bg := range bgs {
		best = min(best, contrastRatio(fg, bg))
	}
	return best
}

// ensureContrastAgainst moves c linearly toward target until it meets minRatio
// against every color in peers (18-step bisection).
func ensureContrastAgainst(
	c core.ResolvedColor,
	peers []core.ResolvedColor,
	minRatio float64,
	target core.ResolvedColor,
	colorIsFg bool,
) core.ResolvedColor {
	check := func(col core.ResolvedColor) float64 {
		col.A = 1
		if colorIsFg {
			return minContrastAgainst(col, peers)
		}
		best := math.MaxFloat64
		for _, fg := range peers {
			best = min(best, contrastRatio(fg, col))
		}
		return best
	}
	c.A = 1
	if check(c) >= minRatio {
		return c
	}
	target.A = 1
	if check(target) < minRatio {
		return target
	}
	lo, hi := float32(0), float32(1)
	for range 18 {
		mid := (lo + hi) * 0.5
		if check(c.Mix(target, mid)) >= minRatio {
			hi = mid
		} else {
			lo = mid
		}
	}
	out := c.Mix(target, hi)
	out.A = 1
	return out
}
