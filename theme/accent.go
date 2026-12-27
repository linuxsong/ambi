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
		out = *core.SanitizeTheme(base)
	}
	// Resolve against an immutable snapshot of the original base so semantic
	// inputs such as core.ColorAccent never loop against mutated fields of out.
	ref := out

	raw := accent.Resolve(&ref)
	if !(raw.A > 0) {
		return &out
	}
	raw.A = 1

	surfaceBgs, coreBgs, dark := resolveSurfaces(&ref)
	hc := out.HighContrast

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

	accentFG := ensureContrastFlexible(raw, surfaceBgs, minFgContrast, towardFg, true)
	out.Accent = accentFG.Color()

	fill, hover, active, accentText := deriveAccentFills(raw, accentFG, coreBgs, dark, hc)
	out.AccentFill = fill.Color()
	out.AccentHover = hover.Color()
	out.AccentActive = active.Color()
	out.AccentText = accentText.Color()

	out.Focus = deriveFocusColor(accentFG, dark, hc).Color()
	if hc {
		out.Selection = deriveHighContrastSelection(&ref, raw, accentFG, textCol, coreBgs, dark).Color()
	} else {
		out.Selection = deriveSelectionColor(&ref, raw, textCol, surfaceBgs, coreBgs, dark).Color()
	}
	out.SelectionInactive = deriveSelectionInactive(&ref, textCol, surfaceBgs, coreBgs, dark, hc).Color()
	return &out
}

func resolveSurfaces(ref *core.Theme) (surfaceBgs, coreBgs []core.ResolvedColor, dark bool) {
	bgs := make([]core.ResolvedColor, 0, 8)
	coreCandidates := [4]core.Color{
		ref.SurfaceColor(core.Surface0),
		ref.Background,
		ref.SurfaceColor(core.Surface1),
		ref.Surface,
	}
	for _, c := range coreCandidates {
		bgs = appendUniqueOpaque(bgs, c.Resolve(ref))
	}
	coreLen := len(bgs)

	extCandidates := [4]core.Color{
		ref.SurfaceColor(core.Surface2),
		ref.SurfaceHover,
		ref.SurfaceColor(core.Surface3),
		ref.SurfaceActive,
	}
	for _, c := range extCandidates {
		bgs = appendUniqueOpaque(bgs, c.Resolve(ref))
	}

	if len(bgs) > 0 {
		dark = relativeLuminance(bgs[0]) < darkLuminanceThreshold
	} else if textCol := ref.Text.Resolve(ref); textCol.A > 0 {
		dark = relativeLuminance(textCol) >= darkLuminanceThreshold
	}

	if len(bgs) == 0 {
		bgs = []core.ResolvedColor{defaultInk(!dark)}
	}
	surfaceBgs = bgs
	if coreLen > 0 {
		coreBgs = bgs[:coreLen:coreLen]
	} else {
		coreBgs = bgs
	}
	return surfaceBgs, coreBgs, dark
}

func opaqueWhite() core.ResolvedColor { return core.ResolvedColor{R: 1, G: 1, B: 1, A: 1} }
func opaqueBlack() core.ResolvedColor { return core.ResolvedColor{R: 0, G: 0, B: 0, A: 1} }

func oppositeBW(col core.ResolvedColor) core.ResolvedColor {
	if col == opaqueBlack() {
		return opaqueWhite()
	}
	return opaqueBlack()
}

func farBW(col core.ResolvedColor) core.ResolvedColor {
	if contrastRatio(opaqueBlack(), col) >= contrastRatio(opaqueWhite(), col) {
		return opaqueBlack()
	}
	return opaqueWhite()
}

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
	useLightText := contrastRatio(opaqueWhite(), accentFG) >= contrastRatio(opaqueBlack(), accentFG)
	target := opaqueWhite()
	if useLightText {
		target = opaqueBlack()
	}
	altTarget := oppositeBW(target)
	if minContrastAgainst(target, coreBgs) < nonTextMinRatio &&
		minContrastAgainst(altTarget, coreBgs) > minContrastAgainst(target, coreBgs) {
		useLightText = !useLightText
		target = altTarget
	}

	nudgeForNonText := func(col core.ResolvedColor) core.ResolvedColor {
		cur := minContrastAgainst(col, coreBgs)
		if cur < nonTextMinRatio && minContrastAgainst(target, coreBgs) > cur {
			return ensureContrastAgainst(col, coreBgs, nonTextMinRatio, target, true)
		}
		return col
	}

	seed := nudgeForNonText(accentFG)
	if useLightText {
		fill, hover, active, text = deriveLightTextFills(seed, opaqueWhite(), aaaTargetContrast, dark)
	} else {
		fill, hover, active, text = deriveDarkTextFills(seed, opaqueBlack(), aaaTargetContrast)
	}
	fill = nudgeForNonText(fill)
	hover = nudgeForNonText(hover)
	active = nudgeForNonText(active)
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

func pickAlphaCandidate(
	base, textCol core.ResolvedColor,
	bgs []core.ResolvedColor,
	alphas []float32,
	minRatio float64,
) (core.ResolvedColor, bool) {
	for _, alpha := range alphas {
		if !(alpha > 0) {
			continue
		}
		cand := base.WithAlpha(alpha)
		if textContrastOK(textCol, cand, bgs, minRatio) {
			return cand, true
		}
	}
	return core.ResolvedColor{}, false
}

func deriveSelectionColor(
	ref *core.Theme,
	raw, textCol core.ResolvedColor,
	surfaceBgs, coreBgs []core.ResolvedColor,
	dark bool,
) core.ResolvedColor {
	baseAlpha := float32(0.25)
	if dark {
		baseAlpha = 0.30
	}
	alphas := [...]float32{baseAlpha, 0.22, 0.18, 0.14, 0.10, 0.08, 0.05, 0.03, 0.02, 0.01}
	if cand, ok := pickAlphaCandidate(raw, textCol, surfaceBgs, alphas[:], selectionAAContrast); ok {
		return cand
	}
	if cand, ok := pickAlphaCandidate(raw, textCol, coreBgs, alphas[:], selectionAAContrast); ok {
		return cand
	}
	fallback := ref.Selection.Resolve(ref)
	if fallback.A > 0 && textContrastOK(textCol, fallback, coreBgs, selectionAAContrast) {
		return fallback
	}
	return ensureOpaqueTextBackground(raw, textCol, coreBgs[0], selectionAAContrast)
}

func deriveHighContrastSelection(
	ref *core.Theme,
	raw, accentFG, textCol core.ResolvedColor,
	coreBgs []core.ResolvedColor,
	dark bool,
) core.ResolvedColor {
	start := ref.SurfaceColor(core.Surface1).Resolve(ref)
	if !(start.A > 0) {
		start = ref.Surface.Resolve(ref)
	}
	if !(start.A > 0) {
		start = coreBgs[0]
	}
	start.A = 1

	var targetBuf [5]core.ResolvedColor
	targetBuf[0] = accentFG
	targetBuf[1] = raw
	targetBuf[2] = defaultInk(!dark)
	targetBuf[3] = defaultInk(dark)
	targets := targetBuf[:4]
	if mid, ok := maxGapContrastGray(coreBgs); ok {
		targetBuf[4] = mid
		targets = targetBuf[:5]
	}

	var bestCand core.ResolvedColor
	var bestTxt float64
	hasBest := false
	// Move just past 3:1 against Background and Surface while preserving at
	// least 4.5:1 contrast for regular Text drawn over Selection.
	for _, target := range targets {
		cand := ensureContrastAgainst(start, coreBgs, nonTextMinRatio, target, true)
		if minContrastAgainst(cand, coreBgs) < 3.0 {
			continue
		}
		if contrastRatio(textCol, cand) < selectionAAContrast {
			cand = refineSelectionForText(cand, textCol, coreBgs, target)
		}
		txt := contrastRatio(textCol, cand)
		if txt >= selectionAAContrast {
			return cand
		}
		if !hasBest || txt > bestTxt+1e-3 {
			bestCand = cand
			bestTxt = txt
			hasBest = true
		}
	}

	fallback := ref.Selection.Resolve(ref)
	if fallback.A >= 1 &&
		minContrastAgainst(fallback, coreBgs) >= 3.0 &&
		contrastRatio(textCol, fallback) >= selectionAAContrast {
		return fallback
	}
	if hasBest {
		return bestCand
	}
	return ensureContrastFlexible(start, coreBgs, nonTextMinRatio, defaultInk(dark), true)
}

func refineSelectionForText(
	cand, textCol core.ResolvedColor,
	coreBgs []core.ResolvedColor,
	target core.ResolvedColor,
) core.ResolvedColor {
	far := farBW(textCol)
	best := cand
	bestTxt := contrastRatio(textCol, cand)
	for _, toward := range [3]core.ResolvedColor{target, far, oppositeBW(far)} {
		c2 := ensureContrastAgainst(cand, []core.ResolvedColor{textCol}, selectionAAContrast, toward, false)
		if minContrastAgainst(c2, coreBgs) < 3.0 {
			continue
		}
		txt := contrastRatio(textCol, c2)
		if txt >= selectionAAContrast {
			return c2
		}
		if txt > bestTxt+1e-3 {
			best = c2
			bestTxt = txt
		}
	}
	return best
}

func deriveSelectionInactive(
	ref *core.Theme,
	textCol core.ResolvedColor,
	surfaceBgs, coreBgs []core.ResolvedColor,
	dark, hc bool,
) core.ResolvedColor {
	minContrast := selectionAAContrast
	if hc {
		minContrast = selectionAAAContrast
	}

	sel := ref.SelectionInactive.Resolve(ref)
	if ref.SelectionInactive == (core.Color{}) || !(sel.A > 0) || (hc && sel.A < 1) {
		sel = defaultSelectionInactive(dark, hc)
	}
	if !hc && sel.A < 1 {
		alphas := [6]float32{
			sel.A * 1.0,
			sel.A * 0.8,
			sel.A * 0.6,
			sel.A * 0.4,
			sel.A * 0.25,
			sel.A * 0.15,
		}
		if cand, ok := pickAlphaCandidate(sel, textCol, surfaceBgs, alphas[:], minContrast); ok {
			return cand
		}
		if cand, ok := pickAlphaCandidate(sel, textCol, coreBgs, alphas[:], minContrast); ok {
			return cand
		}
	} else {
		sel.A = 1
		if contrastRatio(textCol, sel) >= minContrast {
			return sel
		}
	}
	return ensureOpaqueTextBackground(defaultSelectionInactive(dark, hc), textCol, coreBgs[0], minContrast)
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

func ensureOpaqueTextBackground(
	seed, textCol, baseBg core.ResolvedColor,
	minContrast float64,
) core.ResolvedColor {
	seed.A = 1
	if contrastRatio(textCol, seed) >= minContrast {
		return seed
	}
	target := farBW(textCol)
	if contrastRatio(textCol, baseBg) >= minContrast {
		target = baseBg
	}
	return ensureContrastAgainst(seed, []core.ResolvedColor{textCol}, minContrast, target, false)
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

func grayForLuminance(lum float64) core.ResolvedColor {
	if math.IsNaN(lum) || lum <= 0 {
		lum = 0
	} else if lum >= 1 {
		lum = 1
	}
	var v float64
	if lum <= 0.04045/12.92 {
		v = lum * 12.92
	} else {
		v = 1.055*math.Pow(lum, 1.0/2.4) - 0.055
	}
	fv := float32(v)
	return core.ResolvedColor{R: fv, G: fv, B: fv, A: 1}
}

func maxGapContrastGray(peers []core.ResolvedColor) (core.ResolvedColor, bool) {
	if len(peers) < 2 {
		return core.ResolvedColor{}, false
	}
	lums := make([]float64, len(peers))
	for i, p := range peers {
		lums[i] = relativeLuminance(p)
	}
	slices.Sort(lums)
	bestGap := -1.0
	var bestLum float64
	for i := range len(lums) - 1 {
		gap := (lums[i+1] + 0.05) / (lums[i] + 0.05)
		if gap > bestGap {
			bestGap = gap
			bestLum = math.Sqrt((lums[i]+0.05)*(lums[i+1]+0.05)) - 0.05
		}
	}
	return grayForLuminance(bestLum), true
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

func contrastScore(col core.ResolvedColor, peers []core.ResolvedColor, colorIsFg bool) float64 {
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

// ensureContrastAgainst moves c linearly toward target until it meets minRatio
// against every color in peers (18-step bisection).
func ensureContrastAgainst(
	c core.ResolvedColor,
	peers []core.ResolvedColor,
	minRatio float64,
	target core.ResolvedColor,
	colorIsFg bool,
) core.ResolvedColor {
	c.A = 1
	if contrastScore(c, peers, colorIsFg) >= minRatio {
		return c
	}
	target.A = 1
	if contrastScore(target, peers, colorIsFg) < minRatio {
		return target
	}
	lo, hi := float32(0), float32(1)
	for range 18 {
		mid := (lo + hi) * 0.5
		if contrastScore(c.Mix(target, mid), peers, colorIsFg) >= minRatio {
			hi = mid
		} else {
			lo = mid
		}
	}
	if hi == 1 {
		return target
	}
	out := c.Mix(target, hi)
	out.A = 1
	return out
}

// ensureContrastFlexible tries preferredTarget first, then the opposite polarity,
// and finally selects the globally best candidate (including the largest-gap gray)
// when no candidate can meet minRatio against every peer.
func ensureContrastFlexible(
	c core.ResolvedColor,
	peers []core.ResolvedColor,
	minRatio float64,
	preferredTarget core.ResolvedColor,
	colorIsFg bool,
) core.ResolvedColor {
	c.A = 1
	if contrastScore(c, peers, colorIsFg) >= minRatio {
		return c
	}
	preferredTarget.A = 1
	if contrastScore(preferredTarget, peers, colorIsFg) >= minRatio {
		return ensureContrastAgainst(c, peers, minRatio, preferredTarget, colorIsFg)
	}
	alt := oppositeBW(preferredTarget)
	if contrastScore(alt, peers, colorIsFg) >= minRatio {
		return ensureContrastAgainst(c, peers, minRatio, alt, colorIsFg)
	}

	var candBuf [4]core.ResolvedColor
	candBuf[0] = c
	n := 1
	if mid, ok := maxGapContrastGray(peers); ok {
		candBuf[n] = mid
		n++
	}
	candBuf[n] = preferredTarget
	candBuf[n+1] = alt
	n += 2

	best := candBuf[0]
	bestScore := contrastScore(best, peers, colorIsFg)
	for _, cand := range candBuf[1:n] {
		if score := contrastScore(cand, peers, colorIsFg); score > bestScore {
			best = cand
			bestScore = score
		}
	}
	return best
}
