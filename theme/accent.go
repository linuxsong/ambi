package theme

import (
	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/internal/themecalc"
)

func toCalcRGBA(col core.ResolvedColor) themecalc.RGBA {
	return themecalc.RGBA{R: col.R, G: col.G, B: col.B, A: col.A}
}

func fromCalcRGBA(col themecalc.RGBA) core.Color {
	return core.ResolvedColor{R: col.R, G: col.G, B: col.B, A: col.A}.Color()
}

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
	inputs := themecalc.AccentInputs{
		RawAccent: toCalcRGBA(accent.Resolve(&ref)),
		CoreCandidates: [4]themecalc.RGBA{
			toCalcRGBA(ref.SurfaceColor(core.Surface0).Resolve(&ref)),
			toCalcRGBA(ref.Background.Resolve(&ref)),
			toCalcRGBA(ref.SurfaceColor(core.Surface1).Resolve(&ref)),
			toCalcRGBA(ref.Surface.Resolve(&ref)),
		},
		ExtCandidates: [4]themecalc.RGBA{
			toCalcRGBA(ref.SurfaceColor(core.Surface2).Resolve(&ref)),
			toCalcRGBA(ref.SurfaceHover.Resolve(&ref)),
			toCalcRGBA(ref.SurfaceColor(core.Surface3).Resolve(&ref)),
			toCalcRGBA(ref.SurfaceActive.Resolve(&ref)),
		},
		Text:                      toCalcRGBA(ref.Text.Resolve(&ref)),
		Surface1:                  toCalcRGBA(ref.SurfaceColor(core.Surface1).Resolve(&ref)),
		Surface:                   toCalcRGBA(ref.Surface.Resolve(&ref)),
		FallbackSelection:         toCalcRGBA(ref.Selection.Resolve(&ref)),
		HasSelectionInactive:      ref.SelectionInactive != (core.Color{}),
		FallbackSelectionInactive: toCalcRGBA(ref.SelectionInactive.Resolve(&ref)),
		HighContrast:              out.HighContrast,
	}
	tokens, ok := themecalc.DeriveAccentTokens(inputs)
	if !ok {
		return &out
	}
	out.Accent = fromCalcRGBA(tokens.Accent)
	out.AccentFill = fromCalcRGBA(tokens.AccentFill)
	out.AccentHover = fromCalcRGBA(tokens.AccentHover)
	out.AccentActive = fromCalcRGBA(tokens.AccentActive)
	out.AccentText = fromCalcRGBA(tokens.AccentText)
	out.Focus = fromCalcRGBA(tokens.Focus)
	out.Selection = fromCalcRGBA(tokens.Selection)
	out.SelectionInactive = fromCalcRGBA(tokens.SelectionInactive)
	return &out
}
