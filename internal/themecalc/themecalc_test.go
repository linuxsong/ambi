package themecalc_test

import (
	"math"
	"testing"

	"github.com/linuxsong/ambi/internal/themecalc"
)

func TestHighContrastPalettesAndAccentDerivation(t *testing.T) {
	t.Parallel()
	for _, dark := range []bool{false, true} {
		pal := themecalc.HighContrastPalette(dark)
		if ratio := themecalc.ContrastRatio(pal.Text, pal.Background); ratio < 7.0 {
			t.Fatalf("dark=%t Text/Background contrast = %.2f, want >= 7.0", dark, ratio)
		}
		if ratio := themecalc.ContrastRatio(pal.Accent, pal.Background); ratio < 7.0 {
			t.Fatalf("dark=%t Accent/Background contrast = %.2f, want >= 7.0", dark, ratio)
		}
		if ratio := themecalc.ContrastRatio(pal.AccentText, pal.AccentFill); ratio < 7.0 {
			t.Fatalf("dark=%t AccentText/AccentFill contrast = %.2f, want >= 7.0", dark, ratio)
		}

		inputs := themecalc.AccentInputs{
			RawAccent:                 themecalc.RGB(0x2563eb),
			CoreCandidates:            [4]themecalc.RGBA{pal.Background, pal.Background, pal.Surface, pal.Surface},
			ExtCandidates:             [4]themecalc.RGBA{pal.SurfaceHover, pal.SurfaceHover, pal.SurfaceActive, pal.SurfaceActive},
			Text:                      pal.Text,
			Surface1:                  pal.Surface,
			Surface:                   pal.Surface,
			FallbackSelection:         pal.Selection,
			HasSelectionInactive:      true,
			FallbackSelectionInactive: pal.SelectionInactive,
			HighContrast:              true,
		}
		tokens, ok := themecalc.DeriveAccentTokens(inputs)
		if !ok {
			t.Fatalf("dark=%t DeriveAccentTokens returned ok=false", dark)
		}
		if ratio := themecalc.ContrastRatio(tokens.Accent, pal.Background); ratio < 7.0 {
			t.Fatalf("dark=%t derived Accent/Background contrast = %.2f, want >= 7.0", dark, ratio)
		}
		if ratio := themecalc.ContrastRatio(tokens.AccentText, tokens.AccentFill); ratio < 7.0 {
			t.Fatalf("dark=%t derived AccentText/AccentFill contrast = %.2f, want >= 7.0", dark, ratio)
		}
	}

	if _, ok := themecalc.DeriveAccentTokens(themecalc.AccentInputs{RawAccent: themecalc.RGBA{R: 1, A: 0}}); ok {
		t.Fatal("transparent RawAccent must return ok=false")
	}
	if _, ok := themecalc.DeriveAccentTokens(themecalc.AccentInputs{RawAccent: themecalc.RGBA{R: 1, A: float32(math.NaN())}}); ok {
		t.Fatal("NaN-alpha RawAccent must return ok=false")
	}
	if got := themecalc.Clamp01Finite(float32(math.NaN())); got != 0 {
		t.Fatalf("Clamp01Finite(NaN) = %v, want 0", got)
	}
	if got := themecalc.Clamp01Finite(2); got != 1 {
		t.Fatalf("Clamp01Finite(2) = %v, want 1", got)
	}
	mixed := themecalc.RGB(0x000000).Mix(themecalc.RGB(0xffffff), 0.5)
	if mixed.R < 0.49 || mixed.R > 0.51 || mixed.A != 1 {
		t.Fatalf("Mix midpoint = %+v, want ~0.5 gray", mixed)
	}
}
