package themecalc

import (
	"math"
	"slices"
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

// AccentInputs holds resolved base-theme colors needed to derive WCAG-calibrated
// accent, focus, and selection tokens.
type AccentInputs struct {
	RawAccent                 RGBA
	CoreCandidates            [4]RGBA
	ExtCandidates             [4]RGBA
	Text                      RGBA
	Surface1                  RGBA
	Surface                   RGBA
	FallbackSelection         RGBA
	HasSelectionInactive      bool
	FallbackSelectionInactive RGBA
	HighContrast              bool
}

// AccentTokens holds the derived accent, focus, and selection color slots.
type AccentTokens struct {
	Accent            RGBA
	AccentFill        RGBA
	AccentHover       RGBA
	AccentActive      RGBA
	AccentText        RGBA
	Focus             RGBA
	Selection         RGBA
	SelectionInactive RGBA
}

// DeriveAccentTokens computes WCAG 2.2 calibrated accent, focus, and selection
// tokens from in. It returns ok == false when RawAccent has non-positive or NaN alpha.
func DeriveAccentTokens(in AccentInputs) (AccentTokens, bool) {
	raw := in.RawAccent
	if !(raw.A > 0) {
		return AccentTokens{}, false
	}
	raw.A = 1

	surfaceBgs, coreBgs, dark := resolveSurfaces(in)
	hc := in.HighContrast

	textCol := in.Text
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

	accentFG := EnsureContrastFlexible(raw, surfaceBgs, minFgContrast, towardFg, true)
	fill, hover, active, accentText := deriveAccentFills(raw, accentFG, coreBgs, dark, hc)

	var sel RGBA
	if hc {
		sel = deriveHighContrastSelection(in, raw, accentFG, textCol, coreBgs, dark)
	} else {
		sel = deriveSelectionColor(in, raw, textCol, surfaceBgs, coreBgs, dark)
	}
	return AccentTokens{
		Accent:            accentFG,
		AccentFill:        fill,
		AccentHover:       hover,
		AccentActive:      active,
		AccentText:        accentText,
		Focus:             deriveFocusColor(accentFG, dark, hc),
		Selection:         sel,
		SelectionInactive: deriveSelectionInactive(in, textCol, surfaceBgs, coreBgs, dark, hc),
	}, true
}

func resolveSurfaces(in AccentInputs) (surfaceBgs, coreBgs []RGBA, dark bool) {
	bgs := make([]RGBA, 0, 8)
	for _, col := range in.CoreCandidates {
		bgs = appendUniqueOpaque(bgs, col)
	}
	coreLen := len(bgs)
	for _, col := range in.ExtCandidates {
		bgs = appendUniqueOpaque(bgs, col)
	}

	if len(bgs) > 0 {
		dark = RelativeLuminance(bgs[0]) < darkLuminanceThreshold
	} else if in.Text.A > 0 {
		dark = RelativeLuminance(in.Text) >= darkLuminanceThreshold
	}

	if len(bgs) == 0 {
		bgs = []RGBA{defaultInk(!dark)}
	}
	surfaceBgs = bgs
	if coreLen > 0 {
		coreBgs = bgs[:coreLen:coreLen]
	} else {
		coreBgs = bgs
	}
	return surfaceBgs, coreBgs, dark
}

func opaqueWhite() RGBA { return RGBA{R: 1, G: 1, B: 1, A: 1} }
func opaqueBlack() RGBA { return RGBA{R: 0, G: 0, B: 0, A: 1} }

func oppositeBW(col RGBA) RGBA {
	if col == opaqueBlack() {
		return opaqueWhite()
	}
	return opaqueBlack()
}

func farBW(col RGBA) RGBA {
	if ContrastRatio(opaqueBlack(), col) >= ContrastRatio(opaqueWhite(), col) {
		return opaqueBlack()
	}
	return opaqueWhite()
}

func defaultInk(dark bool) RGBA {
	if dark {
		return opaqueWhite()
	}
	return opaqueBlack()
}

func appendUniqueOpaque(dst []RGBA, col RGBA) []RGBA {
	if !(col.A > 0) {
		return dst
	}
	col.A = 1
	if slices.Contains(dst, col) {
		return dst
	}
	return append(dst, col)
}

func deriveAccentFills(
	raw, accentFG RGBA,
	coreBgs []RGBA,
	dark, hc bool,
) (fill, hover, active, text RGBA) {
	if hc {
		return deriveHighContrastFills(accentFG, coreBgs, dark)
	}
	darkInk := RGB(0x0b0f17)
	if ContrastRatio(opaqueWhite(), raw) >= 3.2 {
		return deriveLightTextFills(raw, opaqueWhite(), aaTargetContrast, dark)
	}
	return deriveDarkTextFills(raw, darkInk, aaTargetContrast)
}

func deriveLightTextFills(
	seed, ink RGBA,
	minContrast float64,
	dark bool,
) (fill, hover, active, text RGBA) {
	fill = EnsureContrastAgainst(seed, []RGBA{ink}, minContrast, opaqueBlack(), false)
	hover = fill.Mix(opaqueBlack(), 0.10)
	active = fill.Mix(opaqueBlack(), 0.22)
	if dark {
		hoverCand := fill.Mix(opaqueWhite(), 0.10)
		if ContrastRatio(ink, hoverCand) >= minContrast {
			hover = hoverCand
		}
		active = fill.Mix(opaqueBlack(), 0.18)
	}
	hover = EnsureContrastAgainst(hover, []RGBA{ink}, minContrast, opaqueBlack(), false)
	active = EnsureContrastAgainst(active, []RGBA{ink}, minContrast, opaqueBlack(), false)
	return fill, hover, active, ink
}

func deriveDarkTextFills(
	seed, ink RGBA,
	minContrast float64,
) (fill, hover, active, text RGBA) {
	fill = EnsureContrastAgainst(seed, []RGBA{ink}, minContrast, opaqueWhite(), false)
	hoverCand := fill.Mix(opaqueBlack(), 0.08)
	if ContrastRatio(ink, hoverCand) >= minContrast {
		hover = hoverCand
		activeCand := fill.Mix(opaqueBlack(), 0.16)
		if ContrastRatio(ink, activeCand) >= minContrast {
			active = activeCand
		} else {
			active = hover
		}
		return fill, hover, active, ink
	}
	hover = EnsureContrastAgainst(fill.Mix(opaqueWhite(), 0.12), []RGBA{ink}, minContrast, opaqueWhite(), false)
	active = EnsureContrastAgainst(fill.Mix(opaqueWhite(), 0.22), []RGBA{ink}, minContrast, opaqueWhite(), false)
	return fill, hover, active, ink
}

func deriveHighContrastFills(
	accentFG RGBA,
	coreBgs []RGBA,
	dark bool,
) (fill, hover, active, text RGBA) {
	useLightText := ContrastRatio(opaqueWhite(), accentFG) >= ContrastRatio(opaqueBlack(), accentFG)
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

	nudgeForNonText := func(col RGBA) RGBA {
		cur := minContrastAgainst(col, coreBgs)
		if cur < nonTextMinRatio && minContrastAgainst(target, coreBgs) > cur {
			return EnsureContrastAgainst(col, coreBgs, nonTextMinRatio, target, true)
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

func deriveFocusColor(accentFG RGBA, dark, hc bool) RGBA {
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
	base, textCol RGBA,
	bgs []RGBA,
	alphas []float32,
	minRatio float64,
) (RGBA, bool) {
	for _, alpha := range alphas {
		if !(alpha > 0) {
			continue
		}
		cand := base.WithAlpha(alpha)
		if textContrastOK(textCol, cand, bgs, minRatio) {
			return cand, true
		}
	}
	return RGBA{}, false
}

func deriveSelectionColor(
	in AccentInputs,
	raw, textCol RGBA,
	surfaceBgs, coreBgs []RGBA,
	dark bool,
) RGBA {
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
	fallback := in.FallbackSelection
	if fallback.A > 0 && textContrastOK(textCol, fallback, coreBgs, selectionAAContrast) {
		return fallback
	}
	return ensureOpaqueTextBackground(raw, textCol, coreBgs[0], selectionAAContrast)
}

func deriveHighContrastSelection(
	in AccentInputs,
	raw, accentFG, textCol RGBA,
	coreBgs []RGBA,
	dark bool,
) RGBA {
	start := in.Surface1
	if !(start.A > 0) {
		start = in.Surface
	}
	if !(start.A > 0) {
		start = coreBgs[0]
	}
	start.A = 1

	var targetBuf [5]RGBA
	targetBuf[0] = accentFG
	targetBuf[1] = raw
	targetBuf[2] = defaultInk(!dark)
	targetBuf[3] = defaultInk(dark)
	targets := targetBuf[:4]
	if mid, ok := maxGapContrastGray(coreBgs); ok {
		targetBuf[4] = mid
		targets = targetBuf[:5]
	}

	var bestCand RGBA
	var bestTxt float64
	hasBest := false
	for _, target := range targets {
		cand := EnsureContrastAgainst(start, coreBgs, nonTextMinRatio, target, true)
		if minContrastAgainst(cand, coreBgs) < 3.0 {
			continue
		}
		if ContrastRatio(textCol, cand) < selectionAAContrast {
			cand = refineSelectionForText(cand, textCol, coreBgs, target)
		}
		txt := ContrastRatio(textCol, cand)
		if txt >= selectionAAContrast {
			return cand
		}
		if !hasBest || txt > bestTxt+1e-3 {
			bestCand = cand
			bestTxt = txt
			hasBest = true
		}
	}

	fallback := in.FallbackSelection
	if fallback.A >= 1 &&
		minContrastAgainst(fallback, coreBgs) >= 3.0 &&
		ContrastRatio(textCol, fallback) >= selectionAAContrast {
		return fallback
	}
	if hasBest {
		return bestCand
	}
	return EnsureContrastFlexible(start, coreBgs, nonTextMinRatio, defaultInk(dark), true)
}

func refineSelectionForText(
	cand, textCol RGBA,
	coreBgs []RGBA,
	target RGBA,
) RGBA {
	far := farBW(textCol)
	best := cand
	bestTxt := ContrastRatio(textCol, cand)
	for _, toward := range [3]RGBA{target, far, oppositeBW(far)} {
		c2 := EnsureContrastAgainst(cand, []RGBA{textCol}, selectionAAContrast, toward, false)
		if minContrastAgainst(c2, coreBgs) < 3.0 {
			continue
		}
		txt := ContrastRatio(textCol, c2)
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
	in AccentInputs,
	textCol RGBA,
	surfaceBgs, coreBgs []RGBA,
	dark, hc bool,
) RGBA {
	minContrast := selectionAAContrast
	if hc {
		minContrast = selectionAAAContrast
	}

	sel := in.FallbackSelectionInactive
	if !in.HasSelectionInactive || !(sel.A > 0) || (hc && sel.A < 1) {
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
		if ContrastRatio(textCol, sel) >= minContrast {
			return sel
		}
	}
	return ensureOpaqueTextBackground(defaultSelectionInactive(dark, hc), textCol, coreBgs[0], minContrast)
}

func defaultSelectionInactive(dark, hc bool) RGBA {
	switch {
	case hc && dark:
		return RGB(0x3a404d)
	case hc:
		return RGB(0xd2d8e2)
	case dark:
		return RGBAHex(0x8c8c8c, 0.3)
	default:
		return RGBAHex(0x808080, 0.25)
	}
}

func ensureOpaqueTextBackground(
	seed, textCol, baseBg RGBA,
	minContrast float64,
) RGBA {
	seed.A = 1
	if ContrastRatio(textCol, seed) >= minContrast {
		return seed
	}
	target := farBW(textCol)
	if ContrastRatio(textCol, baseBg) >= minContrast {
		target = baseBg
	}
	return EnsureContrastAgainst(seed, []RGBA{textCol}, minContrast, target, false)
}

func textContrastOK(textCol, overlay RGBA, bgs []RGBA, minRatio float64) bool {
	for _, bg := range bgs {
		eff := overlay
		if eff.A < 1 {
			eff = blendColorOver(eff, bg)
		}
		if ContrastRatio(textCol, eff) < minRatio {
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
func blendColorOver(fg, bg RGBA) RGBA {
	if fg.A >= 1 {
		return RGBA{R: float32(clamp01f64(fg.R)), G: float32(clamp01f64(fg.G)), B: float32(clamp01f64(fg.B)), A: 1}
	}
	if fg.A <= 0 {
		return bg
	}
	alpha := clamp01f64(fg.A)
	bgAlpha := clamp01f64(bg.A)
	outA := alpha + bgAlpha*(1-alpha)
	if outA <= 0 {
		return RGBA{}
	}
	return RGBA{
		R: float32((clamp01f64(fg.R)*alpha + clamp01f64(bg.R)*bgAlpha*(1-alpha)) / outA),
		G: float32((clamp01f64(fg.G)*alpha + clamp01f64(bg.G)*bgAlpha*(1-alpha)) / outA),
		B: float32((clamp01f64(fg.B)*alpha + clamp01f64(bg.B)*bgAlpha*(1-alpha)) / outA),
		A: float32(outA),
	}
}

func srgbChannelLuminance(v float32) float64 {
	norm := clamp01f64(v)
	if norm <= 0.04045 {
		return norm / 12.92
	}
	return math.Pow((norm+0.055)/1.055, 2.4)
}

// RelativeLuminance returns the WCAG 2.2 relative luminance of col in [0, 1].
func RelativeLuminance(col RGBA) float64 {
	return 0.2126*srgbChannelLuminance(col.R) +
		0.7152*srgbChannelLuminance(col.G) +
		0.0722*srgbChannelLuminance(col.B)
}

func grayForLuminance(lum float64) RGBA {
	if math.IsNaN(lum) || lum <= 0 {
		lum = 0
	} else if lum >= 1 {
		lum = 1
	}
	var val float64
	if lum <= 0.04045/12.92 {
		val = lum * 12.92
	} else {
		val = 1.055*math.Pow(lum, 1.0/2.4) - 0.055
	}
	fv := float32(val)
	return RGBA{R: fv, G: fv, B: fv, A: 1}
}

func maxGapContrastGray(peers []RGBA) (RGBA, bool) {
	if len(peers) < 2 {
		return RGBA{}, false
	}
	lums := make([]float64, len(peers))
	for idx, peer := range peers {
		lums[idx] = RelativeLuminance(peer)
	}
	slices.Sort(lums)
	bestGap := -1.0
	var bestLum float64
	for idx := range len(lums) - 1 {
		gap := (lums[idx+1] + 0.05) / (lums[idx] + 0.05)
		if gap > bestGap {
			bestGap = gap
			bestLum = math.Sqrt((lums[idx]+0.05)*(lums[idx+1]+0.05)) - 0.05
		}
	}
	return grayForLuminance(bestLum), true
}

// ContrastRatio returns the WCAG 2.2 luminance contrast ratio in [1, 21].
// Translucent foreground colors are composited over bg first.
func ContrastRatio(fg, bg RGBA) float64 {
	if fg.A < 1 {
		fg = blendColorOver(fg, bg)
	}
	la, lb := RelativeLuminance(fg), RelativeLuminance(bg)
	if la < lb {
		la, lb = lb, la
	}
	return (la + 0.05) / (lb + 0.05)
}

func minContrastAgainst(fg RGBA, bgs []RGBA) float64 {
	best := math.MaxFloat64
	for _, bg := range bgs {
		best = min(best, ContrastRatio(fg, bg))
	}
	return best
}

func contrastScore(col RGBA, peers []RGBA, colorIsFg bool) float64 {
	col.A = 1
	if colorIsFg {
		return minContrastAgainst(col, peers)
	}
	best := math.MaxFloat64
	for _, fg := range peers {
		best = min(best, ContrastRatio(fg, col))
	}
	return best
}

// EnsureContrastAgainst moves col linearly toward target until it meets minRatio
// against every color in peers (18-step bisection).
func EnsureContrastAgainst(
	col RGBA,
	peers []RGBA,
	minRatio float64,
	target RGBA,
	colorIsFg bool,
) RGBA {
	col.A = 1
	if contrastScore(col, peers, colorIsFg) >= minRatio {
		return col
	}
	target.A = 1
	if contrastScore(target, peers, colorIsFg) < minRatio {
		return target
	}
	lo, hi := float32(0), float32(1)
	for range 18 {
		mid := (lo + hi) * 0.5
		if contrastScore(col.Mix(target, mid), peers, colorIsFg) >= minRatio {
			hi = mid
		} else {
			lo = mid
		}
	}
	if hi == 1 {
		return target
	}
	out := col.Mix(target, hi)
	out.A = 1
	return out
}

// EnsureContrastFlexible tries preferredTarget first, then the opposite polarity,
// and finally selects the globally best candidate (including the largest-gap gray)
// when no candidate can meet minRatio against every peer.
func EnsureContrastFlexible(
	col RGBA,
	peers []RGBA,
	minRatio float64,
	preferredTarget RGBA,
	colorIsFg bool,
) RGBA {
	col.A = 1
	if contrastScore(col, peers, colorIsFg) >= minRatio {
		return col
	}
	preferredTarget.A = 1
	if contrastScore(preferredTarget, peers, colorIsFg) >= minRatio {
		return EnsureContrastAgainst(col, peers, minRatio, preferredTarget, colorIsFg)
	}
	alt := oppositeBW(preferredTarget)
	if contrastScore(alt, peers, colorIsFg) >= minRatio {
		return EnsureContrastAgainst(col, peers, minRatio, alt, colorIsFg)
	}

	var candBuf [4]RGBA
	candBuf[0] = col
	count := 1
	if mid, ok := maxGapContrastGray(peers); ok {
		candBuf[count] = mid
		count++
	}
	candBuf[count] = preferredTarget
	candBuf[count+1] = alt
	count += 2

	best := candBuf[0]
	bestScore := contrastScore(best, peers, colorIsFg)
	for _, cand := range candBuf[1:count] {
		if score := contrastScore(cand, peers, colorIsFg); score > bestScore {
			best = cand
			bestScore = score
		}
	}
	return best
}
