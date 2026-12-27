package core

import (
	"math"
	"testing"
	"time"
)

func almostEqual(a, b, eps float32) bool {
	return math.Abs(float64(a-b)) <= float64(eps)
}

func TestColorNormalizationAndEquality(t *testing.T) {
	if Transparent != (Color{}) {
		t.Fatalf("Transparent = %+v, want zero Color{}", Transparent)
	}
	if Transparent != RGBA(0, 0) {
		t.Fatalf("Transparent != RGBA(0, 0)")
	}
	if RGB(0x112233).WithAlpha(0.5) != RGBA(0x112233, 0.5) {
		t.Fatal("RGB.WithAlpha(0.5) must equal RGBA(x, 0.5)")
	}
	if got := RGB(0x112233).WithAlpha(float32(math.Copysign(0, -1))); math.Signbit(float64(got.a)) {
		t.Fatal("negative zero alpha was not normalized to +0.0")
	}

	// Preserve RGB when alpha == 0 to avoid dark gradient fringes.
	zeroAlpha := RGBA(0xff8040, 0)
	if zeroAlpha.r == 0 || zeroAlpha.g == 0 || zeroAlpha.b == 0 {
		t.Fatalf("alpha==0 cleared RGB channels: %+v", zeroAlpha)
	}
	if scaledZero := RGB(0xff8040).ScaleAlpha(0); scaledZero.r == 0 || scaledZero.a != 0 {
		t.Fatalf("ScaleAlpha(0) unexpected result: %+v", scaledZero)
	}
	if got := RGBA(0x4080ff, 0.8).ScaleAlpha(0.5).Resolve(nil); !almostEqual(got.A, 0.4, 1e-6) {
		t.Fatalf("literal ScaleAlpha alpha = %v, want 0.4", got.A)
	}
	if got := RGBA(0x4080ff, 0.8).ScaleAlpha(float32(math.NaN())).Resolve(nil); got.A != 0 || got.R == 0 {
		t.Fatalf("ScaleAlpha(NaN) unexpected result: %+v", got)
	}

	// Semantic alpha modifier idempotence, algebraic composition, and homomorphism.
	if ColorDanger.WithAlpha(0.2).WithAlpha(0.7) != ColorDanger.WithAlpha(0.7) {
		t.Fatal("semantic WithAlpha must be idempotent")
	}
	if ColorDanger.ScaleAlpha(0.3).WithAlpha(0.9) != ColorDanger.WithAlpha(0.9) {
		t.Fatal("semantic WithAlpha must replace ScaleAlpha")
	}
	if !ColorDanger.IsSemantic() || RGB(0x123456).IsSemantic() {
		t.Fatal("IsSemantic mismatch")
	}
	dark := DarkTheme()
	if got := ColorDanger.WithAlpha(0).ScaleAlpha(0.5); got != ColorDanger.WithAlpha(0) || got.Resolve(dark).A != 0 {
		t.Fatalf("ColorDanger.WithAlpha(0).ScaleAlpha(0.5) = %+v (A=%v), want 0", got, got.Resolve(dark).A)
	}
	if got := ColorDanger.WithAlpha(0.4).ScaleAlpha(0.5).Resolve(dark); !almostEqual(got.A, 0.2, 1e-6) {
		t.Fatalf("ColorDanger.WithAlpha(0.4).ScaleAlpha(0.5).A = %v, want 0.2", got.A)
	}
	if got := ColorDanger.ScaleAlpha(0.5).ScaleAlpha(0.5).Resolve(dark); !almostEqual(got.A, 0.25, 1e-6) {
		t.Fatalf("ColorDanger.ScaleAlpha(0.5).ScaleAlpha(0.5).A = %v, want 0.25", got.A)
	}
	if got := ColorScrim.ScaleAlpha(0.5).ScaleAlpha(0.5).Resolve(dark); !almostEqual(got.A, dark.Scrim.Resolve(dark).A*0.25, 1e-6) {
		t.Fatalf("ColorScrim.ScaleAlpha(0.5).ScaleAlpha(0.5).A = %v, want %v", got.A, dark.Scrim.Resolve(dark).A*0.25)
	}
	for _, base := range []Color{
		ColorScrim,
		ColorScrim.WithAlpha(0.4),
		ColorScrim.ScaleAlpha(0.5),
		ColorDanger.WithAlpha(0),
	} {
		for _, f := range []float32{0, 0.5, 1, 2, float32(math.NaN())} {
			lhs := base.ScaleAlpha(f).Resolve(dark)
			rhs := base.Resolve(dark).Color().ScaleAlpha(f).Resolve(dark)
			if !almostEqual(lhs.R, rhs.R, 1e-6) || !almostEqual(lhs.G, rhs.G, 1e-6) || !almostEqual(lhs.B, rhs.B, 1e-6) || !almostEqual(lhs.A, rhs.A, 1e-6) {
				t.Errorf("homomorphism failed for base=%+v f=%v: lhs=%+v rhs=%+v", base, f, lhs, rhs)
			}
		}
	}

	// Clamp non-finite and out-of-range values.
	nan := float32(math.NaN())
	posInf := float32(math.Inf(1))
	negInf := float32(math.Inf(-1))
	if c := RGBA(0xffffff, nan); c.a != 0 {
		t.Fatalf("RGBA NaN alpha = %v, want 0", c.a)
	}
	if c := RGBA(0xffffff, posInf); c.a != 1 {
		t.Fatalf("RGBA +Inf alpha = %v, want 1", c.a)
	}
	if c := RGBA(0xffffff, negInf); c.a != 0 {
		t.Fatalf("RGBA -Inf alpha = %v, want 0", c.a)
	}
}

func TestColorConstructorsAndResolvedMath(t *testing.T) {
	if c, err := ParseHex("#f80"); err != nil || c.Resolve(nil).HexString() != "#ff8800" {
		t.Fatalf("ParseHex(#f80) = (%+v, %v)", c, err)
	}
	if c, err := ParseHex("#11223380"); err != nil || c.Resolve(nil).HexAlphaString() != "#11223380" {
		t.Fatalf("ParseHex(#11223380) = (%+v, %v)", c, err)
	}
	if Hex("#00ff00").Resolve(nil).HexString() != "#00ff00" {
		t.Fatal("Hex(#00ff00) mismatch")
	}
	for _, bad := range []string{"", "#12", "#12345", "#zzzzzz"} {
		if _, err := ParseHex(bad); err == nil {
			t.Fatalf("ParseHex(%q) expected error", bad)
		}
	}
	func() {
		defer func() {
			if recover() == nil {
				t.Fatal("Hex with invalid input did not panic")
			}
		}()
		_ = Hex("not-a-color")
	}()

	// Round-trip HSV/HSL across all sectors and achromatic input.
	for _, hue := range []float32{-30, 0, 60, 120, 180, 240, 300, 360, float32(math.NaN()), float32(math.Inf(1))} {
		c := HSV(hue, 0.8, 0.9)
		if c.Resolve(nil).A != 1 {
			t.Fatalf("HSV(%v) alpha != 1", hue)
		}
		h2 := HSL(hue, 0.7, 0.5)
		if h2.Resolve(nil).A != 1 {
			t.Fatalf("HSL(%v) alpha != 1", hue)
		}
	}
	if c := HSVA(120, 1, 1, 0); c.r != 0 || c.g != 1 || c.b != 0 || c.a != 0 {
		t.Fatalf("HSVA(120, 1, 1, 0) = %+v", c)
	}
	if c := HSLA(240, 1, 0.5, 0); c.r != 0 || c.g != 0 || c.b != 1 || c.a != 0 {
		t.Fatalf("HSLA(240, 1, 0.5, 0) = %+v", c)
	}

	rc := ResolvedColor{R: 1, G: 0, B: 0, A: 0.5}
	h, s, v := rc.HSV()
	if !almostEqual(h, 0, 1e-3) || !almostEqual(s, 1, 1e-3) || !almostEqual(v, 1, 1e-3) {
		t.Fatalf("HSV(red) = (%v, %v, %v)", h, s, v)
	}
	h, s, l := rc.HSL()
	if !almostEqual(h, 0, 1e-3) || !almostEqual(s, 1, 1e-3) || !almostEqual(l, 0.5, 1e-3) {
		t.Fatalf("HSL(red) = (%v, %v, %v)", h, s, l)
	}
	if gh, gs, gv := (ResolvedColor{R: 0.5, G: 0.5, B: 0.5, A: 1}).HSV(); gh != 0 || gs != 0 || !almostEqual(gv, 0.5, 1e-6) {
		t.Fatalf("achromatic HSV = (%v, %v, %v)", gh, gs, gv)
	}
	if gh, gs, gl := (ResolvedColor{R: 0.5, G: 0.5, B: 0.5, A: 1}).HSL(); gh != 0 || gs != 0 || !almostEqual(gl, 0.5, 1e-6) {
		t.Fatalf("achromatic HSL = (%v, %v, %v)", gh, gs, gl)
	}
	// Green and blue dominant channels for HSV/HSL.
	if gh, _, _ := (ResolvedColor{R: 0, G: 1, B: 0, A: 1}).HSV(); !almostEqual(gh, 120, 1e-3) {
		t.Fatalf("green hue = %v, want 120", gh)
	}
	if bh, _, _ := (ResolvedColor{R: 0, G: 0, B: 1, A: 1}).HSV(); !almostEqual(bh, 240, 1e-3) {
		t.Fatalf("blue hue = %v, want 240", bh)
	}
	if mh, _, _ := (ResolvedColor{R: 1, G: 0, B: 0.5, A: 1}).HSV(); !almostEqual(mh, 330, 1e-3) {
		t.Fatalf("magenta hue = %v, want 330", mh)
	}

	mixed := Black.Resolve(nil).Mix(White.Resolve(nil), 0.25)
	if !almostEqual(mixed.R, 0.25, 1e-6) || !almostEqual(mixed.G, 0.25, 1e-6) || !almostEqual(mixed.B, 0.25, 1e-6) || mixed.A != 1 {
		t.Fatalf("Mix = %+v", mixed)
	}
	if got := rc.WithAlpha(2).Color().Resolve(nil); got.A != 1 {
		t.Fatalf("ResolvedColor.WithAlpha clamp = %+v", got)
	}
}

func TestAll27SemanticTokensAndCycleBreaking(t *testing.T) {
	dark := DarkTheme()
	light := LightTheme()
	tokens := []struct {
		name string
		c    Color
		want Color
	}{
		{"Background", ColorBackground, dark.Background},
		{"Surface", ColorSurface, dark.Surface},
		{"SurfaceHover", ColorSurfaceHover, dark.SurfaceHover},
		{"SurfaceActive", ColorSurfaceActive, dark.SurfaceActive},
		{"Border", ColorBorder, dark.Border},
		{"BorderStrong", ColorBorderStrong, dark.BorderStrong},
		{"Text", ColorText, dark.Text},
		{"TextMuted", ColorTextMuted, dark.TextMuted},
		{"Accent", ColorAccent, dark.Accent},
		{"AccentFill", ColorAccentFill, dark.AccentFill},
		{"AccentHover", ColorAccentHover, dark.AccentHover},
		{"AccentActive", ColorAccentActive, dark.AccentActive},
		{"AccentText", ColorAccentText, dark.AccentText},
		{"Danger", ColorDanger, dark.Danger},
		{"DangerFill", ColorDangerFill, dark.DangerFill},
		{"DangerHover", ColorDangerHover, dark.DangerHover},
		{"DangerActive", ColorDangerActive, dark.DangerActive},
		{"DangerText", ColorDangerText, dark.DangerText},
		{"Success", ColorSuccess, dark.Success},
		{"SuccessFill", ColorSuccessFill, dark.SuccessFill},
		{"Warning", ColorWarning, dark.Warning},
		{"WarningFill", ColorWarningFill, dark.WarningFill},
		{"Focus", ColorFocus, dark.Focus},
		{"Selection", ColorSelection, dark.Selection},
		{"SelectionInactive", ColorSelectionInactive, dark.SelectionInactive},
		{"Scrim", ColorScrim, dark.Scrim},
		{"Knob", ColorKnob, dark.Knob},
	}
	for _, tc := range tokens {
		if got := tc.c.Resolve(dark); got != tc.want.Resolve(dark) {
			t.Errorf("%s: got %+v, want %+v", tc.name, got, tc.want.Resolve(dark))
		}
		if gotNil := tc.c.Resolve(nil); gotNil != tc.c.Resolve(light) {
			t.Errorf("%s nil fallback mismatch: got %+v, want %+v", tc.name, gotNil, tc.c.Resolve(light))
		}
	}

	// ColorSelectionInactive falls back to Selection when zero.
	fallback := DarkTheme()
	fallback.SelectionInactive = Color{}
	if got := ColorSelectionInactive.Resolve(fallback); got != fallback.Selection.Resolve(fallback) {
		t.Fatalf("SelectionInactive fallback = %+v, want %+v", got, fallback.Selection.Resolve(fallback))
	}

	// Self-loop and multi-step cycle break safely using LightTheme literal fallback.
	selfLoop := DarkTheme()
	selfLoop.Surface = ColorSurface
	if got := ColorSurface.Resolve(selfLoop); got != light.Surface.Resolve(light) {
		t.Fatalf("self-loop Surface = %+v, want light fallback %+v", got, light.Surface.Resolve(light))
	}

	multiLoop := DarkTheme()
	multiLoop.Surface = ColorBackground.ScaleAlpha(0.5)
	multiLoop.Background = ColorSurface
	if got := ColorSurface.Resolve(multiLoop); !almostEqual(got.A, 0.5, 1e-6) {
		t.Fatalf("multi-step cycle Surface alpha = %v, want 0.5", got.A)
	}

	// Invalid token ID returns zero ResolvedColor cleanly.
	if got := (Color{token: 31}).Resolve(dark); got != (ResolvedColor{}) {
		t.Fatalf("invalid token = %+v, want zero", got)
	}
	if got := resolveTokenColor(dark, colorTokenCount+1, 0); got != (ResolvedColor{}) {
		t.Fatalf("out-of-range token = %+v, want zero", got)
	}

	// Semantic alpha scaling uses theme token alpha.
	if got := ColorScrim.ScaleAlpha(0.5).Resolve(dark); !almostEqual(got.A, dark.Scrim.Resolve(dark).A*0.5, 1e-6) {
		t.Fatalf("Scrim.ScaleAlpha(0.5).A = %v, want %v", got.A, dark.Scrim.Resolve(dark).A*0.5)
	}
	if got := ColorScrim.WithAlpha(0.2).Resolve(dark); !almostEqual(got.A, 0.2, 1e-6) {
		t.Fatalf("Scrim.WithAlpha(0.2).A = %v, want 0.2", got.A)
	}
}

func TestThemeSurfacesTextRolesAndNormalize(t *testing.T) {
	th := LightTheme()
	if th.Spacing != (Spacing{ExtraSmall: 4, Small: 8, Medium: 12, Large: 16, ExtraLarge: 24}) {
		t.Fatalf("unexpected default Spacing: %+v", th.Spacing)
	}
	if th.SurfaceColor(Surface0) != th.Background ||
		th.SurfaceColor(Surface1) != th.Surface ||
		th.SurfaceColor(Surface2) != th.SurfaceHover ||
		th.SurfaceColor(Surface3) != th.SurfaceActive {
		t.Fatal("default Surfaces mismatch")
	}

	// Default themes keep Surfaces zero so overrides to Background/Surface stay linked.
	if th.Surfaces != ([4]Color{}) || DarkTheme().Surfaces != ([4]Color{}) {
		t.Fatal("default themes must leave Surfaces zero-valued")
	}
	customLight := LightTheme()
	customLight.Background = RGB(0x102030)
	customLight.Surface = RGB(0x405060)
	if customLight.SurfaceColor(Surface0) != customLight.Background || customLight.SurfaceColor(Surface1) != customLight.Surface {
		t.Fatal("LightTheme SurfaceColor did not follow modified Background/Surface")
	}
	customDark := DarkTheme()
	customDark.Background = RGB(0x010203)
	customDark.Surface = RGB(0x040506)
	if customDark.SurfaceColor(Surface0) != customDark.Background || customDark.SurfaceColor(Surface1) != customDark.Surface {
		t.Fatal("DarkTheme SurfaceColor did not follow modified Background/Surface")
	}
	th.Surfaces[Surface1] = RGB(0xabcdef)
	if th.SurfaceColor(Surface1) != RGB(0xabcdef) {
		t.Fatal("explicit Surfaces override must take precedence")
	}
	th.Surfaces = [4]Color{}
	if th.SurfaceColor(Surface0) != th.Background ||
		th.SurfaceColor(Surface1) != th.Surface ||
		th.SurfaceColor(Surface2) != th.SurfaceHover ||
		th.SurfaceColor(Surface3) != th.SurfaceActive ||
		th.SurfaceColor(SurfaceLevel(99)) != th.Surface {
		t.Fatal("zero Surfaces fallback mismatch")
	}
	var nilTheme *Theme
	if nilTheme.SurfaceColor(Surface0) != th.Background {
		t.Fatal("nil theme SurfaceColor fallback mismatch")
	}

	// Text role resolution.
	sz, lh, wt := th.ResolveTextRole(TextRoleDisplay)
	if sz != 28 || lh != 1.2 || wt != Bold {
		t.Fatalf("Display = (%v, %v, %v)", sz, lh, wt)
	}
	for _, tc := range []struct {
		role   TextRole
		sz, lh float32
		wt     Weight
	}{
		{TextRoleTitleLarge, 22, 1.25, Bold},
		{TextRoleTitle, 18, 1.3, Bold},
		{TextRoleHeadline, 16, 1.35, Semibold},
		{TextRoleBodyStrong, 14, 0, Semibold},
		{TextRoleBody, 14, 0, Regular},
		{TextRoleCaption, 12, 1.3, Regular},
		{TextRoleInherit, 0, 0, 0},
	} {
		gsz, glh, gwt := th.ResolveTextRole(tc.role)
		if gsz != tc.sz || glh != tc.lh || gwt != tc.wt {
			t.Errorf("role %d = (%v, %v, %v), want (%v, %v, %v)", tc.role, gsz, glh, gwt, tc.sz, tc.lh, tc.wt)
		}
	}
	small := &Theme{FontSize: 10}
	if ssz, _, _ := small.ResolveTextRole(TextRoleCaption); ssz != 10 {
		t.Fatalf("small Caption size = %v, want 10", ssz)
	}
	mid := &Theme{FontSize: 12}
	if msz, _, _ := mid.ResolveTextRole(TextRoleCaption); msz != 11 {
		t.Fatalf("mid Caption size = %v, want 11", msz)
	}

	// normalizeTheme cleans NaN, ±Inf, zero/negative font size, negative radii/height/spacing/durations.
	nan := float32(math.NaN())
	inf := float32(math.Inf(1))
	ninf := float32(math.Inf(-1))
	dirty := &Theme{
		FontSize:         0,
		ControlHeight:    -10,
		RadiusSmall:      nan,
		Radius:           -1,
		RadiusLarge:      inf,
		RadiusExtraLarge: ninf,
		Spacing: Spacing{
			ExtraSmall: nan,
			Small:      -2,
			Medium:     inf,
			Large:      ninf,
			ExtraLarge: float32(math.Copysign(0, -1)),
		},
		Accent:         RGB(0x112233),
		Danger:         RGB(0xaa0000),
		Success:        RGB(0x00aa00),
		Warning:        RGB(0xaa6600),
		Background:     Color{r: nan, g: inf, b: ninf, a: 2},
		Surfaces:       [4]Color{{r: -1, g: 0.5, b: 0.5, a: 1}},
		DurationFast:   -time.Millisecond,
		DurationMedium: 0,
		DurationSlow:   -time.Second,
	}
	clean := normalizeTheme(dirty)
	if clean.FontSize != defaultFontSize ||
		clean.ControlHeight != defaultControlHeight ||
		clean.RadiusSmall != defaultRadiusSmall ||
		clean.Radius != defaultRadius ||
		clean.RadiusLarge != defaultRadiusLarge ||
		clean.RadiusExtraLarge != defaultRadiusExtraLarge {
		t.Fatalf("dirty metrics not sanitized: %+v", clean)
	}
	if clean.Spacing != (Spacing{ExtraSmall: 4, Small: 8, Medium: 12, Large: 16, ExtraLarge: 0}) ||
		math.Signbit(float64(clean.Spacing.ExtraLarge)) {
		t.Fatalf("dirty spacing not sanitized: %+v", clean.Spacing)
	}
	if clean.DurationFast != 0 || clean.DurationMedium != 0 || clean.DurationSlow != 0 {
		t.Fatalf("non-positive durations must normalize to 0: %v %v %v", clean.DurationFast, clean.DurationMedium, clean.DurationSlow)
	}
	if def := normalizeTheme(nil); def.DurationFast != defaultDurationFast || def.DurationMedium != defaultDurationMedium || def.DurationSlow != defaultDurationSlow {
		t.Fatalf("normalizeTheme(nil) durations = %v/%v/%v, want defaults", def.DurationFast, def.DurationMedium, def.DurationSlow)
	}
	if clean.AccentFill != dirty.Accent || clean.DangerFill != dirty.Danger || clean.DangerText != White ||
		clean.SuccessFill != dirty.Success || clean.WarningFill != dirty.Warning {
		t.Fatalf("fill fallbacks mismatch: %+v", clean)
	}
	if clean.Background.r != 0 || clean.Background.g != 1 || clean.Background.b != 0 || clean.Background.a != 1 {
		t.Fatalf("Background color not sanitized: %+v", clean.Background)
	}
	if normalizeTheme(nil).FontSize != defaultFontSize {
		t.Fatal("normalizeTheme(nil) mismatch")
	}
	if zeroHeight := normalizeTheme(&Theme{ControlHeight: 0}); zeroHeight.ControlHeight != defaultControlHeight {
		t.Fatalf("ControlHeight 0 normalized to %v, want %v", zeroHeight.ControlHeight, defaultControlHeight)
	}

	// Verify blendColorOver branches directly.
	if b := blendColorOver(ResolvedColor{R: 1, A: 1}, ResolvedColor{B: 1, A: 1}); b.R != 1 || b.A != 1 {
		t.Fatalf("opaque blend = %+v", b)
	}
	if b := blendColorOver(ResolvedColor{R: 1, A: 0}, ResolvedColor{B: 1, A: 1}); b.B != 1 || b.A != 1 {
		t.Fatalf("transparent fg blend = %+v", b)
	}
	if b := blendColorOver(ResolvedColor{R: 1, A: 0.5}, ResolvedColor{B: 1, A: 0}); !almostEqual(b.A, 0.5, 1e-6) {
		t.Fatalf("translucent over transparent blend = %+v", b)
	}
}

func TestSanitizeAndNormalizeThemeDirtyFieldsAndSemanticCycles(t *testing.T) {
	t.Parallel()

	// Q1=A palette parity with package theme defaults.
	light := LightTheme()
	dark := DarkTheme()
	if light.TextMuted != RGB(0x5d6778) {
		t.Fatalf("LightTheme().TextMuted = %+v, want #5d6778", light.TextMuted)
	}
	if dark.Accent != RGB(0x64a3ff) {
		t.Fatalf("DarkTheme().Accent = %+v, want #64a3ff", dark.Accent)
	}

	// nil inputs return fresh independent LightTheme copies.
	sanNil := SanitizeTheme(nil)
	normNil := NormalizeTheme(nil)
	if *sanNil != *light || *normNil != *light {
		t.Fatal("SanitizeTheme(nil) and NormalizeTheme(nil) must return LightTheme copies")
	}
	sanNil.FontSize = 99
	if LightTheme().FontSize != defaultFontSize {
		t.Fatal("mutating SanitizeTheme(nil) affected LightTheme")
	}

	nan := float32(math.NaN())
	posInf := float32(math.Inf(1))
	negInf := float32(math.Inf(-1))
	negZero := float32(math.Copysign(0, -1))

	dirty := &Theme{
		// Semantic mutual and self cycles must be preserved without breaking cycles
		// during sanitization; Color.Resolve breaks them with bounded bitmask O(1).
		Background:    ColorSurface,
		Surface:       ColorBackground,
		SurfaceHover:  ColorSurfaceHover, // self cycle
		SurfaceActive: Color{token: colorTokenSurfaceActive, alphaMode: alphaReplace, a: posInf},
		Border:        Color{r: nan, g: posInf, b: negInf, a: 2},
		BorderStrong:  Color{token: colorTokenBorderStrong, alphaMode: alphaScale, a: nan},
		Text:          RGB(0x112233),
		Accent:        RGB(0x224488),
		Danger:        RGB(0xaa1111),
		Success:       RGB(0x118833),
		Warning:       RGB(0x996600),
		// Leave all 7 fallback-synthesized slots zero to verify SanitizeTheme vs NormalizeTheme.
		Surfaces: [4]Color{
			{r: -1, g: nan, b: posInf, a: 1.5},
			ColorSurface,
		},
		Spacing: Spacing{
			ExtraSmall: nan,
			Small:      -4,
			Medium:     posInf,
			Large:      negInf,
			ExtraLarge: negZero,
		},
		FontSize:         negInf,
		RadiusSmall:      nan,
		Radius:           -1,
		RadiusLarge:      posInf,
		RadiusExtraLarge: negZero,
		ControlHeight:    0,
		DurationFast:     -5 * time.Millisecond,
		DurationMedium:   0,
		DurationSlow:     250 * time.Millisecond,
	}

	san := SanitizeTheme(dirty)
	if san == dirty {
		t.Fatal("SanitizeTheme must return a new copy")
	}
	// Semantic cycles are preserved verbatim (sanitized modifiers only).
	if san.Background != ColorSurface || san.Surface != ColorBackground || san.SurfaceHover != ColorSurfaceHover {
		t.Fatalf("SanitizeTheme broke semantic cycle references: bg=%+v surf=%+v hover=%+v",
			san.Background, san.Surface, san.SurfaceHover)
	}
	if san.SurfaceActive != ColorSurfaceActive.WithAlpha(1) || san.BorderStrong != ColorBorderStrong.ScaleAlpha(0) {
		t.Fatalf("semantic alpha modifiers not sanitized: active=%+v borderStrong=%+v",
			san.SurfaceActive, san.BorderStrong)
	}
	if san.Border != (Color{r: 0, g: 1, b: 0, a: 1}) {
		t.Fatalf("literal Border channels not sanitized: %+v", san.Border)
	}
	if san.Surfaces[0] != (Color{r: 0, g: 0, b: 1, a: 1}) || san.Surfaces[1] != ColorSurface {
		t.Fatalf("Surfaces not sanitized: %+v", san.Surfaces)
	}
	// SanitizeTheme must NOT synthesize the 7 unset fallback semantic colors.
	if san.AccentFill != (Color{}) || san.DangerFill != (Color{}) || san.DangerHover != (Color{}) ||
		san.DangerActive != (Color{}) || san.DangerText != (Color{}) ||
		san.SuccessFill != (Color{}) || san.WarningFill != (Color{}) {
		t.Fatalf("SanitizeTheme unexpectedly synthesized unset fallback colors: %+v", san)
	}
	// Metrics and durations are sanitized to finite valid values.
	if san.FontSize != defaultFontSize || san.ControlHeight != defaultControlHeight ||
		san.RadiusSmall != defaultRadiusSmall || san.Radius != defaultRadius ||
		san.RadiusLarge != defaultRadiusLarge || san.RadiusExtraLarge != 0 ||
		math.Signbit(float64(san.RadiusExtraLarge)) {
		t.Fatalf("SanitizeTheme metrics mismatch: %+v", san)
	}
	if san.Spacing != (Spacing{ExtraSmall: 4, Small: 8, Medium: 12, Large: 16, ExtraLarge: 0}) ||
		math.Signbit(float64(san.Spacing.ExtraLarge)) {
		t.Fatalf("SanitizeTheme spacing mismatch: %+v", san.Spacing)
	}
	if san.DurationFast != 0 || san.DurationMedium != 0 || san.DurationSlow != 250*time.Millisecond {
		t.Fatalf("SanitizeTheme durations mismatch: %v %v %v", san.DurationFast, san.DurationMedium, san.DurationSlow)
	}

	// Resolving cyclic tokens against sanitized theme terminates with finite [0, 1] values.
	for _, tok := range []Color{ColorBackground, ColorSurface, ColorSurfaceHover} {
		rc := tok.Resolve(san)
		if !isFinite(rc.R) || !isFinite(rc.G) || !isFinite(rc.B) || !isFinite(rc.A) ||
			rc.R < 0 || rc.R > 1 || rc.G < 0 || rc.G > 1 || rc.B < 0 || rc.B > 1 || rc.A < 0 || rc.A > 1 {
			t.Fatalf("cyclic token resolved non-finite/out-of-range: %+v", rc)
		}
	}

	// NormalizeTheme performs SanitizeTheme plus the 7 semantic fallbacks.
	norm := NormalizeTheme(dirty)
	if norm.AccentFill != dirty.Accent ||
		norm.DangerFill != dirty.Danger ||
		norm.DangerHover != dirty.Danger ||
		norm.DangerActive != dirty.Danger ||
		norm.DangerText != White ||
		norm.SuccessFill != dirty.Success ||
		norm.WarningFill != dirty.Warning {
		t.Fatalf("NormalizeTheme fallback synthesis mismatch: %+v", norm)
	}
	if norm.Background != ColorSurface || norm.Surface != ColorBackground {
		t.Fatal("NormalizeTheme must preserve semantic references")
	}
}

func TestResolveTextRoleExtremeFiniteGuard(t *testing.T) {
	t.Parallel()

	extreme := &Theme{FontSize: 3e38}
	sz, lh, wt := extreme.ResolveTextRole(TextRoleDisplay)
	if !isFinite(sz) || sz != 3e38 || lh != 1.2 || wt != Bold {
		t.Fatalf("ResolveTextRole(Display) on 3e38 = (%v, %v, %v), want finite 3e38", sz, lh, wt)
	}
	for _, role := range []TextRole{
		TextRoleDisplay,
		TextRoleTitleLarge,
		TextRoleTitle,
		TextRoleHeadline,
		TextRoleBodyStrong,
		TextRoleBody,
		TextRoleCaption,
	} {
		rsz, _, _ := extreme.ResolveTextRole(role)
		if !isFinite(rsz) || rsz <= 0 {
			t.Fatalf("ResolveTextRole(%d) on 3e38 returned non-finite/non-positive %v", role, rsz)
		}
	}

	// Style inheritance + Canvas Painter.layoutText with extreme Theme.FontSize + TextRoleDisplay
	// stay safe and finite.
	app := NewApp()
	th := LightTheme()
	th.FontSize = 3e38
	app.SetTheme(th)
	tree := newTreeStore(app)
	pipe := newFramePipeline(tree, nil)
	var mw, mh float32
	root := Column(
		Div().Style(NewStyle().TextRole(TextRoleDisplay).Build()).Child(
			Text("Display").ID("extreme-role-txt"),
		),
		Canvas(func(p *Painter) {
			mw, mh = p.MeasureText("Hi", TextStyle{Role: TextRoleDisplay})
			p.DrawText(0, 0, "Hi", TextStyle{Role: TextRoleDisplay})
		}).Style(NewStyle().Width(200).Height(80).Build()),
	)
	pipe.runSyncFrame(root, 200, 120, 1)
	if !isFinite(mw) || !isFinite(mh) {
		t.Fatalf("Canvas MeasureText with extreme TextRoleDisplay produced non-finite size: (%v, %v)", mw, mh)
	}
	if roleNode := findNodeByID(tree.rootNode(), "extreme-role-txt"); roleNode == nil || roleNode.cold == nil || roleNode.cold.text == nil ||
		!isFinite(roleNode.cold.text.fontSize) || roleNode.cold.text.fontSize != 3e38 {
		t.Fatalf("extreme TextRoleDisplay inherited unexpected fontSize: %+v", roleNode)
	}
}
