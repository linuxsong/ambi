package theme_test

import (
	"math"
	"testing"
	"time"

	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/theme"
)

type presetCase struct {
	name         string
	build        func() *core.Theme
	highContrast bool
}

func allPresets() []presetCase {
	return []presetCase{
		{name: "Light", build: theme.Light, highContrast: false},
		{name: "Dark", build: theme.Dark, highContrast: false},
		{name: "WarmPaper", build: theme.WarmPaper, highContrast: false},
		{name: "Midnight", build: theme.Midnight, highContrast: false},
		{name: "HighContrastLight", build: theme.HighContrastLight, highContrast: true},
		{name: "HighContrastDark", build: theme.HighContrastDark, highContrast: true},
	}
}

type colorSlot struct {
	name             string
	color            core.Color
	allowTranslucent bool
}

func allColorSlots(th *core.Theme, hc bool) []colorSlot {
	return []colorSlot{
		{name: "Background", color: th.Background},
		{name: "Surface", color: th.Surface},
		{name: "SurfaceHover", color: th.SurfaceHover},
		{name: "SurfaceActive", color: th.SurfaceActive},
		{name: "Border", color: th.Border},
		{name: "BorderStrong", color: th.BorderStrong},
		{name: "Text", color: th.Text},
		{name: "TextMuted", color: th.TextMuted},
		{name: "Accent", color: th.Accent},
		{name: "AccentFill", color: th.AccentFill},
		{name: "AccentHover", color: th.AccentHover},
		{name: "AccentActive", color: th.AccentActive},
		{name: "AccentText", color: th.AccentText},
		{name: "Danger", color: th.Danger},
		{name: "DangerFill", color: th.DangerFill},
		{name: "DangerHover", color: th.DangerHover},
		{name: "DangerActive", color: th.DangerActive},
		{name: "DangerText", color: th.DangerText},
		{name: "Success", color: th.Success},
		{name: "SuccessFill", color: th.SuccessFill},
		{name: "Warning", color: th.Warning},
		{name: "WarningFill", color: th.WarningFill},
		{name: "Focus", color: th.Focus, allowTranslucent: !hc},
		{name: "Selection", color: th.Selection, allowTranslucent: !hc},
		{name: "SelectionInactive", color: th.SelectionInactive, allowTranslucent: !hc},
		{name: "Scrim", color: th.Scrim, allowTranslucent: true},
		{name: "Knob", color: th.Knob},
	}
}

func finiteInUnit(v float32) bool {
	return !math.IsNaN(float64(v)) && !math.IsInf(float64(v), 0) && v >= 0 && v <= 1
}

func clamp01(v float32) float64 {
	if math.IsNaN(float64(v)) || v <= 0 {
		return 0
	}
	if v >= 1 {
		return 1
	}
	return float64(v)
}

func blendOver(fg, bg core.ResolvedColor) core.ResolvedColor {
	if fg.A >= 1 {
		return core.ResolvedColor{
			R: float32(clamp01(fg.R)),
			G: float32(clamp01(fg.G)),
			B: float32(clamp01(fg.B)),
			A: 1,
		}
	}
	if fg.A <= 0 {
		return bg
	}
	a := clamp01(fg.A)
	ba := clamp01(bg.A)
	outA := a + ba*(1-a)
	if outA <= 0 {
		return core.ResolvedColor{}
	}
	return core.ResolvedColor{
		R: float32((clamp01(fg.R)*a + clamp01(bg.R)*ba*(1-a)) / outA),
		G: float32((clamp01(fg.G)*a + clamp01(bg.G)*ba*(1-a)) / outA),
		B: float32((clamp01(fg.B)*a + clamp01(bg.B)*ba*(1-a)) / outA),
		A: float32(outA),
	}
}

func channelLuminance(v float32) float64 {
	x := clamp01(v)
	if x <= 0.04045 {
		return x / 12.92
	}
	return math.Pow((x+0.055)/1.055, 2.4)
}

func relLuminance(c core.ResolvedColor) float64 {
	return 0.2126*channelLuminance(c.R) +
		0.7152*channelLuminance(c.G) +
		0.0722*channelLuminance(c.B)
}

func contrastRatio(fg, bg core.Color, th *core.Theme) float64 {
	fr := fg.Resolve(th)
	br := bg.Resolve(th)
	if fr.A < 1 {
		fr = blendOver(fr, br)
	}
	la, lb := relLuminance(fr), relLuminance(br)
	if la < lb {
		la, lb = lb, la
	}
	return (la + 0.05) / (lb + 0.05)
}

func blendedContrast(fg, overlay, bg core.Color, th *core.Theme) float64 {
	br := bg.Resolve(th)
	eff := blendOver(overlay.Resolve(th), br)
	return contrastRatio(fg, eff.Color(), th)
}

func TestPresetsCompletenessSurfacesAndTokens(t *testing.T) {
	t.Parallel()
	levels := [4]core.SurfaceLevel{core.Surface0, core.Surface1, core.Surface2, core.Surface3}

	for _, tc := range allPresets() {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			th := tc.build()
			if th == nil {
				t.Fatal("preset returned nil")
			}
			if th.HighContrast != tc.highContrast {
				t.Fatalf("HighContrast = %v, want %v", th.HighContrast, tc.highContrast)
			}

			// All 27 semantic color slots must be non-zero, literal, finite in [0, 1],
			// and opaque unless translucent is permitted for that slot.
			slots := allColorSlots(th, tc.highContrast)
			if len(slots) != 27 {
				t.Fatalf("expected 27 semantic color slots, got %d", len(slots))
			}
			for _, s := range slots {
				if s.color == (core.Color{}) {
					t.Errorf("%s is zero Color{}", s.name)
				}
				if s.color.IsSemantic() {
					t.Errorf("%s must be literal, got semantic token", s.name)
				}
				r := s.color.Resolve(th)
				if !finiteInUnit(r.R) || !finiteInUnit(r.G) || !finiteInUnit(r.B) || !finiteInUnit(r.A) {
					t.Errorf("%s resolved out of [0,1]: %+v", s.name, r)
				}
				if !s.allowTranslucent && r.A != 1 {
					t.Errorf("%s alpha = %v, want 1", s.name, r.A)
				}
			}

			// Surfaces single-source-of-truth contract.
			if th.Surfaces != ([4]core.Color{}) {
				t.Errorf("Surfaces must remain zero-valued across all 4 slots, got %v", th.Surfaces)
			}
			if got := th.SurfaceColor(core.Surface0); got != th.Background {
				t.Errorf("SurfaceColor(Surface0) = %v, want Background %v", got, th.Background)
			}
			if got := th.SurfaceColor(core.Surface1); got != th.Surface {
				t.Errorf("SurfaceColor(Surface1) = %v, want Surface %v", got, th.Surface)
			}
			var resolved [4]core.ResolvedColor
			for i, lvl := range levels {
				c := th.SurfaceColor(lvl)
				if c == (core.Color{}) || c.IsSemantic() {
					t.Errorf("SurfaceColor(%d) invalid: %+v", lvl, c)
				}
				resolved[i] = c.Resolve(th)
				if resolved[i].A != 1 {
					t.Errorf("SurfaceColor(%d) alpha = %v, want 1", lvl, resolved[i].A)
				}
			}
			for i := range levels {
				for j := i + 1; j < len(levels); j++ {
					if resolved[i] == resolved[j] {
						t.Errorf("Surface%d and Surface%d share identical color %+v", i, j, resolved[i])
					}
				}
			}

			// Rewriting Background/Surface propagates dynamically via SurfaceColor.
			linked := tc.build()
			linked.Background = core.RGB(0x112233)
			linked.Surface = core.RGB(0x445566)
			if linked.SurfaceColor(core.Surface0) != linked.Background {
				t.Errorf("SurfaceColor(Surface0) did not follow modified Background")
			}
			if linked.SurfaceColor(core.Surface1) != linked.Surface {
				t.Errorf("SurfaceColor(Surface1) did not follow modified Surface")
			}

			// Non-color token monotonicity (FontFamily zero and Easing zero/EaseOut are valid).
			sp := th.Spacing
			if !(0 < sp.ExtraSmall && sp.ExtraSmall < sp.Small && sp.Small < sp.Medium && sp.Medium < sp.Large && sp.Large < sp.ExtraLarge) {
				t.Errorf("Spacing not strictly increasing: %+v", sp)
			}
			if !(0 < th.RadiusSmall && th.RadiusSmall < th.Radius && th.Radius < th.RadiusLarge && th.RadiusLarge < th.RadiusExtraLarge) {
				t.Errorf("Radii not strictly increasing: %g < %g < %g < %g",
					th.RadiusSmall, th.Radius, th.RadiusLarge, th.RadiusExtraLarge)
			}
			if th.FontSize <= 0 {
				t.Errorf("FontSize = %g, want > 0", th.FontSize)
			}
			if th.ControlHeight <= 0 {
				t.Errorf("ControlHeight = %g, want > 0", th.ControlHeight)
			}
			if !(0 < th.DurationFast && th.DurationFast <= th.DurationMedium && th.DurationMedium <= th.DurationSlow) {
				t.Errorf("Durations out of order: fast=%v medium=%v slow=%v",
					th.DurationFast, th.DurationMedium, th.DurationSlow)
			}
		})
	}
}

func TestPresetsWCAGContrast(t *testing.T) {
	t.Parallel()
	type pair struct {
		name   string
		fg, bg core.Color
		min    float64
	}

	for _, tc := range allPresets() {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			th := tc.build()
			textMin := 4.5
			if tc.highContrast {
				textMin = 7.0
			}

			pairs := []pair{
				{"Text/Background", th.Text, th.Background, textMin},
				{"Text/Surface", th.Text, th.Surface, textMin},
				{"Text/SurfaceHover", th.Text, th.SurfaceHover, textMin},
				{"Text/SurfaceActive", th.Text, th.SurfaceActive, textMin},
				{"Text/Surface0", th.Text, th.SurfaceColor(core.Surface0), textMin},
				{"Text/Surface1", th.Text, th.SurfaceColor(core.Surface1), textMin},
				{"Text/Surface2", th.Text, th.SurfaceColor(core.Surface2), textMin},
				{"Text/Surface3", th.Text, th.SurfaceColor(core.Surface3), textMin},

				{"TextMuted/Background", th.TextMuted, th.Background, textMin},
				{"TextMuted/Surface", th.TextMuted, th.Surface, textMin},
				{"Accent/Background", th.Accent, th.Background, textMin},
				{"Accent/Surface", th.Accent, th.Surface, textMin},
				{"Danger/Background", th.Danger, th.Background, textMin},
				{"Danger/Surface", th.Danger, th.Surface, textMin},
				{"Success/Background", th.Success, th.Background, textMin},
				{"Success/Surface", th.Success, th.Surface, textMin},
				{"Warning/Background", th.Warning, th.Background, textMin},
				{"Warning/Surface", th.Warning, th.Surface, textMin},

				{"AccentText/AccentFill", th.AccentText, th.AccentFill, textMin},
				{"AccentText/AccentHover", th.AccentText, th.AccentHover, textMin},
				{"AccentText/AccentActive", th.AccentText, th.AccentActive, textMin},
				{"DangerText/DangerFill", th.DangerText, th.DangerFill, textMin},
				{"DangerText/DangerHover", th.DangerText, th.DangerHover, textMin},
				{"DangerText/DangerActive", th.DangerText, th.DangerActive, textMin},
				{"White/SuccessFill", core.White, th.SuccessFill, textMin},
				{"White/WarningFill", core.White, th.WarningFill, textMin},
			}

			if tc.highContrast {
				pairs = append(pairs,
					pair{"Border/Background", th.Border, th.Background, 3.0},
					pair{"Border/Surface", th.Border, th.Surface, 3.0},
					pair{"BorderStrong/Background", th.BorderStrong, th.Background, 3.0},
					pair{"BorderStrong/Surface", th.BorderStrong, th.Surface, 3.0},
					pair{"Focus/Background", th.Focus, th.Background, 3.0},
					pair{"Focus/Surface", th.Focus, th.Surface, 3.0},
					pair{"Selection/Background", th.Selection, th.Background, 3.0},
					pair{"Selection/Surface", th.Selection, th.Surface, 3.0},
					pair{"AccentFill/Background", th.AccentFill, th.Background, 3.0},
					pair{"AccentFill/Surface", th.AccentFill, th.Surface, 3.0},
				)
			}

			for _, p := range pairs {
				if r := contrastRatio(p.fg, p.bg, th); r < p.min {
					t.Errorf("%s contrast = %.3f < %.1f (fg=%s bg=%s)",
						p.name, r, p.min,
						p.fg.Resolve(th).HexAlphaString(),
						p.bg.Resolve(th).HexAlphaString())
				}
			}

			// Text over Selection is capped by the 3x7=21 WCAG product identity in high-contrast mode.
			for _, bg := range []struct {
				name  string
				color core.Color
			}{
				{"Background", th.Background},
				{"Surface", th.Surface},
			} {
				if r := blendedContrast(th.Text, th.Selection, bg.color, th); r < 4.5 {
					t.Errorf("Text on Selection/%s contrast = %.3f < 4.5", bg.name, r)
				}
				if r := blendedContrast(th.Text, th.SelectionInactive, bg.color, th); r < textMin {
					t.Errorf("Text on SelectionInactive/%s contrast = %.3f < %.1f", bg.name, r, textMin)
				}
			}
		})
	}
}

func TestPresetsReturnIndependentCopies(t *testing.T) {
	t.Parallel()
	for _, tc := range allPresets() {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			first := tc.build()
			second := tc.build()
			origAccent := second.Accent
			origBg := second.Background
			origSpacing := second.Spacing
			origFontSize := second.FontSize

			first.Accent = core.RGB(0x123456)
			first.Background = core.RGB(0x654321)
			first.Surfaces[0] = core.RGB(0xabcdef)
			first.Spacing.Small = 999
			first.FontSize = 42
			first.HighContrast = !first.HighContrast

			if second.Accent != origAccent || second.Background != origBg ||
				second.Surfaces[0] != (core.Color{}) || second.Spacing != origSpacing ||
				second.FontSize != origFontSize || second.HighContrast != tc.highContrast {
				t.Fatalf("mutating first copy affected second copy")
			}
		})
	}
}

func TestWithAccentEdgesAndImmutability(t *testing.T) {
	t.Parallel()

	// nil base falls back to Light().
	fromNil := theme.WithAccent(nil, core.RGB(0x7c3aed))
	light := theme.Light()
	if fromNil.Background != light.Background || fromNil.Text != light.Text {
		t.Fatalf("WithAccent(nil, ...) did not fall back to Light()")
	}
	assertDerivedAccentLiteral(t, fromNil)

	// Zero, transparent, and NaN-alpha inputs preserve base accent tokens and copy independence.
	for _, tc := range []struct {
		name   string
		accent core.Color
	}{
		{"Transparent", core.Transparent},
		{"Zero", core.Color{}},
		{"ZeroAlphaRGB", core.RGBA(0xff0000, 0)},
		{"NaNAlpha", core.RGBA(0xff0000, float32(math.NaN()))},
		{"NegInfAlpha", core.RGBA(0xff0000, float32(math.Inf(-1)))},
		{"SemanticZeroAlpha", core.ColorAccent.WithAlpha(0)},
	} {
		t.Run("noop/"+tc.name, func(t *testing.T) {
			t.Parallel()
			base := theme.Dark()
			orig := *base
			got := theme.WithAccent(base, tc.accent)
			if got == base {
				t.Fatal("WithAccent returned the base pointer instead of a copy")
			}
			if *got != orig {
				t.Fatalf("noop accent mutated tokens: got=%+v want=%+v", got, orig)
			}
			got.Accent = core.RGB(0x010203)
			if *base != orig {
				t.Fatal("mutating returned copy changed base")
			}
		})
	}

	// Translucent input and +Inf alpha are promoted to opaque finite derivation.
	semiBase := theme.Light()
	semiOut := theme.WithAccent(semiBase, core.RGBA(0x7c3aed, 0.4))
	if semiOut.Accent.Resolve(semiOut).A != 1 || semiOut.AccentFill.Resolve(semiOut).A != 1 {
		t.Fatalf("translucent accent was not promoted to opaque: accent=%v fill=%v",
			semiOut.Accent.Resolve(semiOut), semiOut.AccentFill.Resolve(semiOut))
	}
	assertDerivedAccentLiteral(t, semiOut)
	posInfOut := theme.WithAccent(theme.Light(), core.RGBA(0xff0000, float32(math.Inf(1))))
	if posInfOut.Accent.Resolve(posInfOut).A != 1 || posInfOut.AccentFill.Resolve(posInfOut).A != 1 {
		t.Fatalf("+Inf alpha accent was not promoted to opaque: accent=%v fill=%v",
			posInfOut.Accent.Resolve(posInfOut), posInfOut.AccentFill.Resolve(posInfOut))
	}
	assertDerivedAccentLiteral(t, posInfOut)
	assertAccentContrast(t, posInfOut, false)

	// Semantic accent inputs must not produce semantic self-references in derived slots.
	for _, sem := range []struct {
		name  string
		color core.Color
	}{
		{"ColorAccent", core.ColorAccent},
		{"ColorSuccess", core.ColorSuccess},
	} {
		t.Run("semantic/"+sem.name, func(t *testing.T) {
			t.Parallel()
			base := theme.Midnight()
			orig := *base
			got := theme.WithAccent(base, sem.color)
			assertDerivedAccentLiteral(t, got)
			assertAccentContrast(t, got, false)
			if *base != orig {
				t.Fatal("WithAccent mutated base theme")
			}
		})
	}

	// Custom base with unset Surfaces, zero SelectionInactive, and low-contrast SelectionInactive
	// must not treat unset Surfaces as black or fall back SelectionInactive to Selection.
	custom := theme.Light()
	custom.Surfaces = [4]core.Color{}
	custom.SelectionInactive = core.Color{}
	customOut := theme.WithAccent(custom, core.RGB(0x9333ea))
	assertDerivedAccentLiteral(t, customOut)
	assertAccentContrast(t, customOut, false)
	if customOut.SelectionInactive == (core.Color{}) || customOut.SelectionInactive == customOut.Selection {
		t.Fatalf("SelectionInactive was not protected with neutral non-zero value: %+v", customOut.SelectionInactive)
	}

	// Zero and low-contrast SelectionInactive across dark and high-contrast bases.
	for _, sc := range []struct {
		name     string
		base     func() *core.Theme
		inactive core.Color
		hc       bool
	}{
		{"DarkZeroInactive", theme.Dark, core.Color{}, false},
		{"DarkTranslucentBadInactive", theme.Dark, core.RGBA(0xffffff, 0.8), false},
		{"DarkOpaqueBadInactive", theme.Dark, core.White, false},
		{"HCLightZeroInactive", theme.HighContrastLight, core.Color{}, true},
		{"HCDarkZeroInactive", theme.HighContrastDark, core.Color{}, true},
		{"HCDarkBadInactive", theme.HighContrastDark, core.White, true},
	} {
		t.Run("inactive/"+sc.name, func(t *testing.T) {
			t.Parallel()
			b := sc.base()
			b.SelectionInactive = sc.inactive
			got := theme.WithAccent(b, core.RGB(0x2563eb))
			assertDerivedAccentLiteral(t, got)
			assertAccentContrast(t, got, sc.hc)
		})
	}

	// HighContrastDark must pair bright AccentFill with black AccentText.
	hcDarkOut := theme.WithAccent(theme.HighContrastDark(), core.RGB(0x2563eb))
	if hcDarkOut.AccentText != core.Black {
		t.Errorf("HighContrastDark WithAccent AccentText = %v, want Black", hcDarkOut.AccentText)
	}

	// Explicit Surfaces override in custom base must be respected when calibrating Accent.
	explicit := theme.Light()
	explicit.Surfaces[core.Surface2] = core.RGB(0xc5cdd8)
	explicitOut := theme.WithAccent(explicit, core.RGB(0xfacc15))
	if r := contrastRatio(explicitOut.Accent, explicitOut.SurfaceColor(core.Surface2), explicitOut); r < 4.5 {
		t.Errorf("Accent against explicit Surfaces[2] contrast = %.3f < 4.5", r)
	}

	// Transparent Background falls back safely to light polarity without panicking or NaN.
	noBg := theme.Light()
	noBg.Background = core.Transparent
	noBg.Surface = core.Transparent
	noBg.Text = core.Transparent
	noBgOut := theme.WithAccent(noBg, core.RGB(0x2563eb))
	assertDerivedAccentLiteral(t, noBgOut)
}

func TestWithAccentConvergenceCases(t *testing.T) {
	t.Parallel()

	// 1. Only Surfaces[0..3] set (dark) and transparent Background + dark Surface.
	t.Run("SurfacesOnlyDark", func(t *testing.T) {
		t.Parallel()
		base := theme.Dark()
		base.Background = core.Transparent
		base.Surface = core.Transparent
		base.SurfaceHover = core.Transparent
		base.SurfaceActive = core.Transparent
		base.Surfaces = [4]core.Color{
			core.RGB(0x101216),
			core.RGB(0x181b21),
			core.RGB(0x22262f),
			core.RGB(0x2b303c),
		}
		got := theme.WithAccent(base, core.RGB(0x2563eb))
		assertDerivedAccentLiteral(t, got)
		for i, lvl := range [4]core.SurfaceLevel{core.Surface0, core.Surface1, core.Surface2, core.Surface3} {
			if r := contrastRatio(got.Accent, got.SurfaceColor(lvl), got); r < 4.5 {
				t.Errorf("Accent/Surface%d contrast = %.3f < 4.5", i, r)
			}
			if r := blendedContrast(got.Text, got.Selection, got.SurfaceColor(lvl), got); r < 4.5 {
				t.Errorf("Text on Selection/Surface%d contrast = %.3f < 4.5", i, r)
			}
		}
	})

	t.Run("TransparentBackgroundDarkSurface", func(t *testing.T) {
		t.Parallel()
		base := theme.Dark()
		base.Background = core.Transparent
		base.Surface = core.RGB(0x16181d)
		base.SurfaceHover = core.Transparent
		base.SurfaceActive = core.Transparent
		got := theme.WithAccent(base, core.RGB(0x1d4ed8))
		assertDerivedAccentLiteral(t, got)
		if r := contrastRatio(got.Accent, got.Surface, got); r < 4.5 {
			t.Errorf("Accent/Surface contrast = %.3f < 4.5", r)
		}
		if r := blendedContrast(got.Text, got.Selection, got.Surface, got); r < 4.5 {
			t.Errorf("Text on Selection/Surface contrast = %.3f < 4.5", r)
		}
	})

	// 2. High-contrast theme with explicit Surfaces[0..1] overrides.
	t.Run("HighContrastExplicitSurfaces01", func(t *testing.T) {
		t.Parallel()
		base := theme.HighContrastDark()
		base.Surfaces[core.Surface0] = core.RGB(0x04060a)
		base.Surfaces[core.Surface1] = core.RGB(0x10141c)
		got := theme.WithAccent(base, core.RGB(0x3b82f6))
		assertDerivedAccentLiteral(t, got)
		for _, lvl := range [2]core.SurfaceLevel{core.Surface0, core.Surface1} {
			surf := got.SurfaceColor(lvl)
			if r := contrastRatio(got.Accent, surf, got); r < 7.0 {
				t.Errorf("Accent/Surface%d contrast = %.3f < 7.0", lvl, r)
			}
			if r := contrastRatio(got.Selection, surf, got); r < 3.0 {
				t.Errorf("Selection/Surface%d contrast = %.3f < 3.0", lvl, r)
			}
			if r := blendedContrast(got.Text, got.Selection, surf, got); r < 4.5 {
				t.Errorf("Text on Selection/Surface%d contrast = %.3f < 4.5", lvl, r)
			}
		}
		assertAccentContrast(t, got, true)
	})

	// 3. Mid-gray themes straddling the 0.179 luminance threshold.
	// 0x767676 (L ~= 0.181 >= 0.179) classifies as light so preferredTarget is Black,
	// which fails on 0x404040; ensureContrastFlexible flips to White (>= 4.5 on all 4 surfaces).
	t.Run("MidGrayDarkWhiteText", func(t *testing.T) {
		t.Parallel()
		base := theme.Dark()
		base.Background = core.RGB(0x767676)
		base.Surface = core.RGB(0x555555)
		base.SurfaceHover = core.RGB(0x4a4a4a)
		base.SurfaceActive = core.RGB(0x404040)
		base.Text = core.White
		got := theme.WithAccent(base, core.RGB(0x2563eb))
		assertDerivedAccentLiteral(t, got)
		for i, lvl := range [4]core.SurfaceLevel{core.Surface0, core.Surface1, core.Surface2, core.Surface3} {
			if r := contrastRatio(got.Accent, got.SurfaceColor(lvl), got); r < 4.5 {
				t.Errorf("Accent/Surface%d contrast = %.3f < 4.5", i, r)
			}
		}
	})

	// 0x757575 (L ~= 0.178 < 0.179) classifies as dark so preferredTarget is White,
	// which fails on 0xb4b4b4; ensureContrastFlexible flips to Black (>= 4.5 on all 4 surfaces).
	t.Run("MidGrayLightBlackText", func(t *testing.T) {
		t.Parallel()
		base := theme.Light()
		base.Background = core.RGB(0x757575)
		base.Surface = core.RGB(0x9a9a9a)
		base.SurfaceHover = core.RGB(0xa8a8a8)
		base.SurfaceActive = core.RGB(0xb4b4b4)
		base.Text = core.Black
		got := theme.WithAccent(base, core.RGB(0x2563eb))
		assertDerivedAccentLiteral(t, got)
		for i, lvl := range [4]core.SurfaceLevel{core.Surface0, core.Surface1, core.Surface2, core.Surface3} {
			if r := contrastRatio(got.Accent, got.SurfaceColor(lvl), got); r < 4.5 {
				t.Errorf("Accent/Surface%d contrast = %.3f < 4.5", i, r)
			}
		}
	})

	// 4. Mixed black/white dual surfaces and [Black, #757575, White] triple surfaces.
	t.Run("MixedBlackWhiteDualSurfaces", func(t *testing.T) {
		t.Parallel()
		base := theme.Light()
		base.Background = core.Black
		base.Surface = core.White
		base.SurfaceHover = core.White
		base.SurfaceActive = core.White
		base.Text = core.Black
		got := theme.WithAccent(base, core.RGB(0x000000))
		assertDerivedAccentLiteral(t, got)
		rBlack := contrastRatio(got.Accent, core.Black, got)
		rWhite := contrastRatio(got.Accent, core.White, got)
		if rBlack < 4.5 || rWhite < 4.5 {
			t.Errorf("mixed black/white Accent contrast = (black=%.3f, white=%.3f), want both >= 4.5", rBlack, rWhite)
		}
	})

	t.Run("MixedTripleSurfaces", func(t *testing.T) {
		t.Parallel()
		base := theme.Light()
		base.Background = core.Black
		base.Surface = core.RGB(0x757575)
		base.SurfaceHover = core.White
		base.SurfaceActive = core.White
		base.Text = core.Black
		got := theme.WithAccent(base, core.RGB(0x000000))
		assertDerivedAccentLiteral(t, got)
		minR := min(
			contrastRatio(got.Accent, core.Black, got),
			contrastRatio(got.Accent, core.RGB(0x757575), got),
			contrastRatio(got.Accent, core.White, got),
		)
		if minR <= 1.05 {
			t.Errorf("triple-surface Accent collapsed near 1:1 (min=%.3f)", minR)
		}
	})

	// 5. WithAccent(Dark(), White) must keep Text legible over Selection across all 4 surface levels.
	t.Run("DarkWhiteAccentAllSurfacesSelection", func(t *testing.T) {
		t.Parallel()
		got := theme.WithAccent(theme.Dark(), core.White)
		assertDerivedAccentLiteral(t, got)
		for i, lvl := range [4]core.SurfaceLevel{core.Surface0, core.Surface1, core.Surface2, core.Surface3} {
			if r := blendedContrast(got.Text, got.Selection, got.SurfaceColor(lvl), got); r < 4.5 {
				t.Errorf("Text on Selection/Surface%d contrast = %.3f < 4.5", i, r)
			}
		}
	})

	// 6. Light() and Midnight() with HighContrast = true satisfy full AAA + 3:1 invariants.
	for _, tc := range []struct {
		name string
		base func() *core.Theme
	}{
		{"LightHighContrast", theme.Light},
		{"MidnightHighContrast", theme.Midnight},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			base := tc.base()
			base.HighContrast = true
			got := theme.WithAccent(base, core.RGB(0x2563eb))
			assertDerivedAccentLiteral(t, got)
			assertAccentContrast(t, got, true)
		})
	}

	// 7. Dark() with HighContrast = true is physically capped by CR(Text, Surface) ~= 12.98 < 13.5.
	t.Run("DarkHighContrastProductCap", func(t *testing.T) {
		t.Parallel()
		base := theme.Dark()
		base.HighContrast = true
		got := theme.WithAccent(base, core.RGB(0x2563eb))
		assertDerivedAccentLiteral(t, got)
		for _, bg := range []core.Color{got.Background, got.Surface} {
			if r := contrastRatio(got.Accent, bg, got); r < 7.0 {
				t.Errorf("Accent/%v contrast = %.3f < 7.0", bg, r)
			}
			if r := contrastRatio(got.Selection, bg, got); r < 3.0 {
				t.Errorf("Selection/%v contrast = %.3f < 3.0", bg, r)
			}
			if r := blendedContrast(got.Text, got.Selection, bg, got); r < 4.2 {
				t.Errorf("Text on Selection/%v contrast = %.3f < 4.2", bg, r)
			}
			if r := blendedContrast(got.Text, got.SelectionInactive, bg, got); r < 7.0 {
				t.Errorf("Text on SelectionInactive/%v contrast = %.3f < 7.0", bg, r)
			}
			for _, st := range []struct {
				name  string
				color core.Color
			}{
				{"AccentFill", got.AccentFill},
				{"AccentHover", got.AccentHover},
				{"AccentActive", got.AccentActive},
			} {
				if r := contrastRatio(st.color, bg, got); r < 3.0 {
					t.Errorf("%s/%v contrast = %.3f < 3.0", st.name, bg, r)
				}
			}
		}
		if got.Selection.Resolve(got).A != 1 {
			t.Errorf("Selection alpha = %v, want 1", got.Selection.Resolve(got).A)
		}
		if got.SelectionInactive.Resolve(got).A != 1 {
			t.Errorf("SelectionInactive alpha = %v, want 1", got.SelectionInactive.Resolve(got).A)
		}
		if r := contrastRatio(got.AccentText, got.AccentFill, got); r < 7.0 {
			t.Errorf("AccentText/AccentFill contrast = %.3f < 7.0", r)
		}
	})
}

func TestWithAccentExtremeMatrix(t *testing.T) {
	t.Parallel()
	bases := []presetCase{
		{name: "Light", build: theme.Light, highContrast: false},
		{name: "Dark", build: theme.Dark, highContrast: false},
		{name: "HighContrastLight", build: theme.HighContrastLight, highContrast: true},
		{name: "HighContrastDark", build: theme.HighContrastDark, highContrast: true},
	}
	accents := []struct {
		name  string
		color core.Color
	}{
		{"BrightYellow", core.RGB(0xfacc15)},
		{"DeepViolet", core.RGB(0x4c1d95)},
		{"White", core.White},
		{"Black", core.Black},
	}

	for _, b := range bases {
		for _, a := range accents {
			t.Run(b.name+"/"+a.name, func(t *testing.T) {
				t.Parallel()
				base := b.build()
				orig := *base
				got := theme.WithAccent(base, a.color)
				if *base != orig {
					t.Fatal("WithAccent mutated base theme")
				}
				assertDerivedAccentLiteral(t, got)
				assertAccentContrast(t, got, b.highContrast)
			})
		}
	}
}

func assertDerivedAccentLiteral(t *testing.T, th *core.Theme) {
	t.Helper()
	derived := []struct {
		name  string
		color core.Color
	}{
		{"Accent", th.Accent},
		{"AccentFill", th.AccentFill},
		{"AccentHover", th.AccentHover},
		{"AccentActive", th.AccentActive},
		{"AccentText", th.AccentText},
		{"Focus", th.Focus},
		{"Selection", th.Selection},
		{"SelectionInactive", th.SelectionInactive},
	}
	for _, d := range derived {
		if d.color == (core.Color{}) {
			t.Errorf("derived %s is zero", d.name)
		}
		if d.color.IsSemantic() {
			t.Errorf("derived %s must be literal, got semantic", d.name)
		}
		r := d.color.Resolve(th)
		if !finiteInUnit(r.R) || !finiteInUnit(r.G) || !finiteInUnit(r.B) || !finiteInUnit(r.A) {
			t.Errorf("derived %s resolved out of [0,1]: %+v", d.name, r)
		}
	}
}

func assertAccentContrast(t *testing.T, th *core.Theme, hc bool) {
	t.Helper()
	textMin := 4.5
	if hc {
		textMin = 7.0
	}
	for _, bg := range []struct {
		name  string
		color core.Color
	}{
		{"Background", th.Background},
		{"Surface", th.Surface},
	} {
		if r := contrastRatio(th.Accent, bg.color, th); r < textMin {
			t.Errorf("Accent/%s contrast = %.3f < %.1f", bg.name, r, textMin)
		}
		if r := blendedContrast(th.Text, th.Selection, bg.color, th); r < 4.5 {
			t.Errorf("Text on Selection/%s contrast = %.3f < 4.5", bg.name, r)
		}
		if r := blendedContrast(th.Text, th.SelectionInactive, bg.color, th); r < textMin {
			t.Errorf("Text on SelectionInactive/%s contrast = %.3f < %.1f", bg.name, r, textMin)
		}
		if hc {
			if r := contrastRatio(th.Focus, bg.color, th); r < 3.0 {
				t.Errorf("Focus/%s contrast = %.3f < 3.0", bg.name, r)
			}
			if r := contrastRatio(th.Selection, bg.color, th); r < 3.0 {
				t.Errorf("Selection/%s contrast = %.3f < 3.0", bg.name, r)
			}
			if r := contrastRatio(th.AccentFill, bg.color, th); r < 3.0 {
				t.Errorf("AccentFill/%s contrast = %.3f < 3.0", bg.name, r)
			}
			if r := contrastRatio(th.AccentHover, bg.color, th); r < 3.0 {
				t.Errorf("AccentHover/%s contrast = %.3f < 3.0", bg.name, r)
			}
			if r := contrastRatio(th.AccentActive, bg.color, th); r < 3.0 {
				t.Errorf("AccentActive/%s contrast = %.3f < 3.0", bg.name, r)
			}
		}
	}
	if hc && th.Focus.Resolve(th).A != 1 {
		t.Errorf("high-contrast Focus alpha = %v, want 1", th.Focus.Resolve(th).A)
	}
	if hc && th.Selection.Resolve(th).A != 1 {
		t.Errorf("high-contrast Selection alpha = %v, want 1", th.Selection.Resolve(th).A)
	}
	if hc && th.SelectionInactive.Resolve(th).A != 1 {
		t.Errorf("high-contrast SelectionInactive alpha = %v, want 1", th.SelectionInactive.Resolve(th).A)
	}
	for _, state := range []struct {
		name  string
		color core.Color
	}{
		{"AccentFill", th.AccentFill},
		{"AccentHover", th.AccentHover},
		{"AccentActive", th.AccentActive},
	} {
		if r := contrastRatio(th.AccentText, state.color, th); r < textMin {
			t.Errorf("AccentText/%s contrast = %.3f < %.1f", state.name, r, textMin)
		}
	}
	if th.SelectionInactive == (core.Color{}) {
		t.Error("SelectionInactive must not be zero")
	}
}

func TestCoreAndThemeDefaultPalettesExactParity(t *testing.T) {
	t.Parallel()
	if got, want := *core.LightTheme(), *theme.Light(); got != want {
		t.Fatalf("core.LightTheme() != theme.Light():\ncore=%+v\ntheme=%+v", got, want)
	}
	if got, want := *core.DarkTheme(), *theme.Dark(); got != want {
		t.Fatalf("core.DarkTheme() != theme.Dark():\ncore=%+v\ntheme=%+v", got, want)
	}
}

func TestWithAccentDirtyBaseSparseTransparentNoOpAndNilBase(t *testing.T) {
	t.Parallel()

	// nil base + Transparent accent returns a Light() copy.
	nilTrans := theme.WithAccent(nil, core.Transparent)
	if *nilTrans != *theme.Light() {
		t.Fatalf("WithAccent(nil, Transparent) != theme.Light(): got=%+v", nilTrans)
	}

	// Sparse valid custom base (AccentFill/DangerFill unset) + Transparent or NaN-alpha accent
	// must stay an exact field-by-field no-op copy without synthesizing unset fallback tokens.
	sparse := theme.Light()
	sparse.AccentFill = core.Color{}
	sparse.DangerFill = core.Color{}
	sparse.DangerHover = core.Color{}
	sparse.DangerActive = core.Color{}
	sparse.DangerText = core.Color{}
	sparse.SuccessFill = core.Color{}
	sparse.WarningFill = core.Color{}
	origSparse := *sparse

	for _, tc := range []struct {
		name   string
		accent core.Color
	}{
		{"Transparent", core.Transparent},
		{"NaNAlpha", core.RGBA(0xff0000, float32(math.NaN()))},
	} {
		got := theme.WithAccent(sparse, tc.accent)
		if got == sparse {
			t.Fatalf("%s: returned base pointer instead of independent copy", tc.name)
		}
		if *got != origSparse {
			t.Fatalf("%s: sparse valid base mutated or synthesized unset tokens:\ngot=%+v\nwant=%+v",
				tc.name, got, origSparse)
		}
	}

	// Dirty base (NaN/±Inf/negative metrics & durations + mutual semantic cycle Surface <-> Background)
	// must be sanitized via core.SanitizeTheme for both transparent and valid accents without synthesizing
	// unrelated unset fallback slots.
	nan := float32(math.NaN())
	posInf := float32(math.Inf(1))
	negInf := float32(math.Inf(-1))
	dirty := theme.Light()
	dirty.Background = core.ColorSurface
	dirty.Surface = core.ColorBackground
	dirty.FontSize = -4
	dirty.ControlHeight = nan
	dirty.RadiusSmall = negInf
	dirty.Radius = -2
	dirty.RadiusLarge = posInf
	dirty.RadiusExtraLarge = nan
	dirty.Spacing = core.Spacing{
		ExtraSmall: nan,
		Small:      -1,
		Medium:     posInf,
		Large:      negInf,
		ExtraLarge: float32(math.Copysign(0, -1)),
	}
	dirty.DurationFast = -10 * time.Millisecond
	dirty.DurationMedium = -20 * time.Millisecond
	dirty.DurationSlow = -30 * time.Millisecond
	dirty.DangerFill = core.Color{}
	dirty.SuccessFill = core.Color{}
	dirty.WarningFill = core.Color{}

	cleanNoop := theme.WithAccent(dirty, core.Transparent)
	if cleanNoop.FontSize != 14 || cleanNoop.ControlHeight != 30 ||
		cleanNoop.RadiusSmall != 4 || cleanNoop.Radius != 6 ||
		cleanNoop.RadiusLarge != 8 || cleanNoop.RadiusExtraLarge != 12 ||
		cleanNoop.DurationFast != 0 || cleanNoop.DurationMedium != 0 || cleanNoop.DurationSlow != 0 {
		t.Fatalf("WithAccent(dirty, Transparent) did not sanitize metrics/durations: %+v", cleanNoop)
	}
	if cleanNoop.DangerFill != (core.Color{}) || cleanNoop.SuccessFill != (core.Color{}) || cleanNoop.WarningFill != (core.Color{}) {
		t.Fatalf("WithAccent(dirty, Transparent) synthesized unrelated unset fallback slots")
	}
	if cleanNoop.Background != core.ColorSurface || cleanNoop.Surface != core.ColorBackground {
		t.Fatal("WithAccent(dirty, Transparent) broke preserved semantic references")
	}

	cleanDerived := theme.WithAccent(dirty, core.RGB(0x2563eb))
	if cleanDerived.FontSize != 14 || cleanDerived.ControlHeight != 30 || cleanDerived.DurationFast != 0 {
		t.Fatalf("WithAccent(dirty, valid) did not sanitize metrics/durations: %+v", cleanDerived)
	}
	if cleanDerived.DangerFill != (core.Color{}) || cleanDerived.SuccessFill != (core.Color{}) || cleanDerived.WarningFill != (core.Color{}) {
		t.Fatalf("WithAccent(dirty, valid) synthesized unrelated unset fallback slots")
	}
	assertDerivedAccentLiteral(t, cleanDerived)
	assertAccentContrast(t, cleanDerived, false)
}

func TestThemeForPreferencesMatchesThemePackage(t *testing.T) {
	t.Parallel()
	if got, want := core.ThemeForPreferences(core.SystemPreferences{Appearance: core.AppearanceLight}), theme.Light(); *got != *want {
		t.Fatalf("Light ThemeForPreferences mismatch:\ngot  %+v\nwant %+v", *got, *want)
	}
	if got, want := core.ThemeForPreferences(core.SystemPreferences{Appearance: core.AppearanceDark}), theme.Dark(); *got != *want {
		t.Fatalf("Dark ThemeForPreferences mismatch:\ngot  %+v\nwant %+v", *got, *want)
	}
	if got, want := core.ThemeForPreferences(core.SystemPreferences{Appearance: core.AppearanceLight, HighContrast: true}), theme.HighContrastLight(); *got != *want {
		t.Fatalf("HighContrastLight ThemeForPreferences mismatch:\ngot  %+v\nwant %+v", *got, *want)
	}
	if got, want := core.ThemeForPreferences(core.SystemPreferences{Appearance: core.AppearanceLight, ForcedColors: true}), theme.HighContrastLight(); *got != *want {
		t.Fatalf("ForcedColors Light ThemeForPreferences mismatch:\ngot  %+v\nwant %+v", *got, *want)
	}
	if got, want := core.ThemeForPreferences(core.SystemPreferences{Appearance: core.AppearanceDark, HighContrast: true}), theme.HighContrastDark(); *got != *want {
		t.Fatalf("HighContrastDark ThemeForPreferences mismatch:\ngot  %+v\nwant %+v", *got, *want)
	}
	if got, want := core.ThemeForPreferences(core.SystemPreferences{Appearance: core.AppearanceDark, ForcedColors: true}), theme.HighContrastDark(); *got != *want {
		t.Fatalf("ForcedColors Dark ThemeForPreferences mismatch:\ngot  %+v\nwant %+v", *got, *want)
	}

	accents := []core.Color{
		core.RGB(0x2563eb),
		core.RGB(0xfacc15),
		core.RGB(0x7c3aed),
		core.RGB(0xef4444),
		core.RGBA(0x10b981, 0.4),
	}
	bases := []struct {
		name       string
		appearance core.Appearance
		hc         bool
		build      func() *core.Theme
	}{
		{"Light", core.AppearanceLight, false, theme.Light},
		{"Dark", core.AppearanceDark, false, theme.Dark},
		{"HighContrastLight", core.AppearanceLight, true, theme.HighContrastLight},
		{"HighContrastDark", core.AppearanceDark, true, theme.HighContrastDark},
	}
	for _, base := range bases {
		for _, accent := range accents {
			got := core.ThemeForPreferences(core.SystemPreferences{
				Appearance:     base.appearance,
				HighContrast:   base.hc,
				HasAccentColor: true,
				AccentColor:    accent,
			})
			want := theme.WithAccent(base.build(), accent)
			if *got != *want {
				t.Fatalf("%s accent=%+v mismatch between ThemeForPreferences and theme.WithAccent", base.name, accent)
			}
			assertAccentContrast(t, got, base.hc)
			if base.hc {
				if ratio := contrastRatio(got.Accent, got.Background, got); ratio < 7.0 {
					t.Fatalf("%s accent=%+v Accent/Background contrast = %.2f, want >= 7.0", base.name, accent, ratio)
				}
				if ratio := contrastRatio(got.AccentText, got.AccentFill, got); ratio < 7.0 {
					t.Fatalf("%s accent=%+v AccentText/AccentFill contrast = %.2f, want >= 7.0", base.name, accent, ratio)
				}
			}
		}
	}

	// Semantic and transparent accent inputs are ignored by ThemeForPreferences.
	if got, want := core.ThemeForPreferences(core.SystemPreferences{
		Appearance:     core.AppearanceDark,
		HasAccentColor: true,
		AccentColor:    core.ColorAccent,
	}), theme.Dark(); *got != *want {
		t.Fatal("semantic accent in ThemeForPreferences was not ignored")
	}
	if got, want := core.ThemeForPreferences(core.SystemPreferences{
		Appearance:     core.AppearanceDark,
		HasAccentColor: true,
		AccentColor:    core.RGBA(0x2563eb, 0),
	}), theme.Dark(); *got != *want {
		t.Fatal("transparent accent in ThemeForPreferences was not ignored")
	}
}

func TestHighContrastPresetFrozenGoldenBaselines(t *testing.T) {
	t.Parallel()
	wantSpacing := core.Spacing{
		ExtraSmall: 4,
		Small:      8,
		Medium:     12,
		Large:      16,
		ExtraLarge: 24,
	}
	cases := []struct {
		name string
		got  *core.Theme
		want core.Theme
	}{
		{
			name: "HighContrastLight",
			got:  theme.HighContrastLight(),
			want: core.Theme{
				Background:        core.RGB(0xf4f6fa),
				Surface:           core.RGB(0xffffff),
				SurfaceHover:      core.RGB(0xe4e9f2),
				SurfaceActive:     core.RGB(0xd0d8e6),
				Border:            core.RGB(0x4a5261),
				BorderStrong:      core.RGB(0x000000),
				Text:              core.RGB(0x000000),
				TextMuted:         core.RGB(0x2a303b),
				Accent:            core.RGB(0x003eb3),
				AccentFill:        core.RGB(0x003399),
				AccentHover:       core.RGB(0x002673),
				AccentActive:      core.RGB(0x001a52),
				AccentText:        core.RGB(0xffffff),
				Danger:            core.RGB(0x99110b),
				DangerFill:        core.RGB(0x99110b),
				DangerHover:       core.RGB(0x7d0d08),
				DangerActive:      core.RGB(0x610906),
				DangerText:        core.RGB(0xffffff),
				Success:           core.RGB(0x0a5c2e),
				SuccessFill:       core.RGB(0x0a5c2e),
				Warning:           core.RGB(0x733d00),
				WarningFill:       core.RGB(0x733d00),
				Focus:             core.RGB(0x003cb3),
				Selection:         core.RGB(0x3b7cf2),
				SelectionInactive: core.RGB(0xd2d8e2),
				Scrim:             core.RGBA(0x000000, 0.5),
				Knob:              core.RGB(0xffffff),
				Spacing:           wantSpacing,
				FontSize:          14,
				RadiusSmall:       4,
				Radius:            6,
				RadiusLarge:       8,
				RadiusExtraLarge:  12,
				ControlHeight:     30,
				DurationFast:      120 * time.Millisecond,
				DurationMedium:    200 * time.Millisecond,
				DurationSlow:      300 * time.Millisecond,
				EasingStandard:    core.EaseOut,
				EasingEnter:       core.EaseOut,
				EasingExit:        core.EaseIn,
				HighContrast:      true,
			},
		},
		{
			name: "HighContrastDark",
			got:  theme.HighContrastDark(),
			want: core.Theme{
				Background:        core.RGB(0x000000),
				Surface:           core.RGB(0x0d0f14),
				SurfaceHover:      core.RGB(0x1c2029),
				SurfaceActive:     core.RGB(0x2b313e),
				Border:            core.RGB(0xa3abbb),
				BorderStrong:      core.RGB(0xffffff),
				Text:              core.RGB(0xffffff),
				TextMuted:         core.RGB(0xd9dfe8),
				Accent:            core.RGB(0x8ac2ff),
				AccentFill:        core.RGB(0x7ab8ff),
				AccentHover:       core.RGB(0x9bcaff),
				AccentActive:      core.RGB(0x5aa3fa),
				AccentText:        core.RGB(0x000000),
				Danger:            core.RGB(0xff9b92),
				DangerFill:        core.RGB(0x941511),
				DangerHover:       core.RGB(0xa61914),
				DangerActive:      core.RGB(0x750e0a),
				DangerText:        core.RGB(0xffffff),
				Success:           core.RGB(0x5ce672),
				SuccessFill:       core.RGB(0x0b5c2d),
				Warning:           core.RGB(0xf7c552),
				WarningFill:       core.RGB(0x854900),
				Focus:             core.RGB(0xffe066),
				Selection:         core.RGB(0x2663c7),
				SelectionInactive: core.RGB(0x3a404d),
				Scrim:             core.RGBA(0x000000, 0.6),
				Knob:              core.RGB(0xffffff),
				Spacing:           wantSpacing,
				FontSize:          14,
				RadiusSmall:       4,
				Radius:            6,
				RadiusLarge:       8,
				RadiusExtraLarge:  12,
				ControlHeight:     30,
				DurationFast:      120 * time.Millisecond,
				DurationMedium:    200 * time.Millisecond,
				DurationSlow:      300 * time.Millisecond,
				EasingStandard:    core.EaseOut,
				EasingEnter:       core.EaseOut,
				EasingExit:        core.EaseIn,
				HighContrast:      true,
			},
		},
	}
	for _, tc := range cases {
		if *tc.got != tc.want {
			t.Fatalf("%s frozen golden baseline mismatch:\ngot  %+v\nwant %+v", tc.name, *tc.got, tc.want)
		}
	}
}
