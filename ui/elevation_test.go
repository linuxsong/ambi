package ui

import (
	"errors"
	"image"
	"math"
	"reflect"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/scene"
)

func testColorToRGB8(c Color) [3]uint8 {
	return [3]uint8{
		uint8(math.Round(clamp01f64(c.R) * 255)),
		uint8(math.Round(clamp01f64(c.G) * 255)),
		uint8(math.Round(clamp01f64(c.B) * 255)),
	}
}

func testRGB8MaxDiff(a, b [3]uint8) int {
	diff := func(x, y uint8) int {
		if x > y {
			return int(x - y)
		}
		return int(y - x)
	}
	return max(diff(a[0], b[0]), max(diff(a[1], b[1]), diff(a[2], b[2])))
}

func testAssertColorClose(t *testing.T, label string, got, want Color, tol float32) {
	t.Helper()
	if absDiff(got.R, want.R) > tol || absDiff(got.G, want.G) > tol ||
		absDiff(got.B, want.B) > tol || absDiff(got.A, want.A) > tol {
		t.Fatalf("%s = %+v, want %+v (tol=%v)", label, got, want, tol)
	}
}

func testCaptureScreenshot(t *testing.T, h *Headless) *image.RGBA {
	t.Helper()
	img, err := h.Screenshot()
	if errors.Is(err, ErrNoRenderer) {
		t.Skip(err)
	}
	if err != nil {
		t.Fatal(err)
	}
	return img
}

func testPixelRGB8(img *image.RGBA, x, y int) [3]uint8 {
	c := img.RGBAAt(x, y)
	return [3]uint8{c.R, c.G, c.B}
}

func testPixelRGBA8(img *image.RGBA, x, y int) [4]uint8 {
	c := img.RGBAAt(x, y)
	return [4]uint8{c.R, c.G, c.B, c.A}
}

func testRGBA8MaxDiff(a, b [4]uint8) int {
	diff := func(x, y uint8) int {
		if x > y {
			return int(x - y)
		}
		return int(y - x)
	}
	return max(max(diff(a[0], b[0]), diff(a[1], b[1])), max(diff(a[2], b[2]), diff(a[3], b[3])))
}

func findNodeQuad(sc *scene.Scene, b Rect, scale float32) (scene.Quad, bool) {
	want := scene.Rect{X: b.X * scale, Y: b.Y * scale, W: b.Width * scale, H: b.Height * scale}
	for _, q := range sc.Quads {
		if absDiff(q.Bounds.X, want.X) < 0.5 && absDiff(q.Bounds.Y, want.Y) < 0.5 &&
			absDiff(q.Bounds.W, want.W) < 0.5 && absDiff(q.Bounds.H, want.H) < 0.5 {
			return q, true
		}
	}
	return scene.Quad{}, false
}

func TestElevationStylegenLeafExclusionAndShadowPreserved(t *testing.T) {
	t.Parallel()
	excluded := []struct {
		name string
		typ  reflect.Type
	}{
		{"SpinnerElement", reflect.TypeFor[*SpinnerElement]()},
		{"ProgressElement", reflect.TypeFor[*ProgressElement]()},
		{"IconElement", reflect.TypeFor[*IconElement]()},
		{"SliderElement", reflect.TypeFor[*SliderElement]()},
		{"RangeSliderElement", reflect.TypeFor[*RangeSliderElement]()},
	}
	for _, tc := range excluded {
		if _, ok := tc.typ.MethodByName("Elevation"); ok {
			t.Errorf("%s unexpectedly exposes Elevation", tc.name)
		}
		if _, ok := tc.typ.MethodByName("Shadow"); !ok {
			t.Errorf("%s lost Shadow method", tc.name)
		}
	}

	included := []struct {
		name string
		typ  reflect.Type
	}{
		{"DivElement", reflect.TypeFor[*DivElement]()},
		{"TextElement", reflect.TypeFor[*TextElement]()},
		{"ImageElement", reflect.TypeFor[*ImageElement]()},
		{"WebViewElement", reflect.TypeFor[*WebViewElement]()},
		{"ButtonElement", reflect.TypeFor[*ButtonElement]()},
		{"DialogElement", reflect.TypeFor[*DialogElement]()},
		{"PopoverElement", reflect.TypeFor[*PopoverElement]()},
		{"SheetElement", reflect.TypeFor[*SheetElement]()},
		{"SelectElement[string]", reflect.TypeFor[*SelectElement[string]]()},
	}
	for _, tc := range included {
		if _, ok := tc.typ.MethodByName("Elevation"); !ok {
			t.Errorf("%s missing Elevation method", tc.name)
		}
		if _, ok := tc.typ.MethodByName("Shadow"); !ok {
			t.Errorf("%s missing Shadow method", tc.name)
		}
	}
}

func TestElevationThreeTierSurfaceAndClearing(t *testing.T) {
	th := DarkTheme()
	mode := "plain-elev"
	v := newView(func(*Cx) Element {
		card := Div().ID("card").Width(80).Height(40)
		switch mode {
		case "plain-elev":
			card.Elevation(ElevationRaised)
		case "plain-none":
			card.Elevation(ElevationRaised).Elevation(ElevationNone)
		case "default-elev":
			card.defaults = new(Style).defaultBg(th.Surface).Elevation(ElevationFloating)
		case "default-cleared":
			card.defaults = new(Style).defaultBg(th.Surface).Elevation(ElevationFloating)
			card.Elevation(ElevationNone)
		case "explicit-custom":
			card.defaults = new(Style).defaultBg(th.Surface).Elevation(ElevationModal)
			card.Background(RGB(0x334455))
		case "explicit-surface":
			card.defaults = new(Style).defaultBg(th.Surface).Elevation(ElevationModal)
			card.Background(th.Surface)
		case "explicit-clear-fill":
			card.defaults = new(Style).defaultBg(th.Surface).Elevation(ElevationModal)
			card.Background(Color{})
		case "shadow-override":
			card.Elevation(ElevationModal).Shadow(BoxShadow{Offset: Point{Y: 2}, Blur: 5, Color: RGBA(0x112233, 0.5)})
		case "shadow-clear":
			card.Elevation(ElevationModal).Shadow(BoxShadow{})
		}
		return Div().SizeFull().Padding(10).Child(card)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 120, verifyIncremental: true})
	defer h.Close()
	h.Run(func(a *App) { a.SetTheme(th) })
	noErrors(t, h)

	inspect := func() (n *node, sc *scene.Scene, q scene.Quad, hasQ bool) {
		h.do(func() {
			n = h.w.presented.byID.get("card")
			sc = h.w.presented.scene.Clone()
			q, hasQ = findNodeQuad(sc, n.bounds, h.w.scale)
		})
		return
	}

	// 1. plain Div with ElevationRaised: does not occupy sBg; +2% lifted surface, 1 shadow, 1 px highlight.
	n, sc, q, hasQ := inspect()
	if n.style.set[0]&sBg != 0 {
		t.Fatalf("ElevationRaised polluted caller sBg bit: %#x", n.style.set[0])
	}
	if !hasQ || len(sc.Shadows) != 1 {
		t.Fatalf("plain-elev quad=%v shadows=%d", hasQ, len(sc.Shadows))
	}
	wantRaisedFill := tonalLift(th.Surface, 0.02)
	testAssertColorClose(t, "plain-elev fill", Color{q.Fill.R, q.Fill.G, q.Fill.B, q.Fill.A}, wantRaisedFill, 1e-4)
	wantHighlight := blendColorOver(White.WithAlpha(0.08), wantRaisedFill)
	testAssertColorClose(t, "plain-elev border highlight", Color{q.BorderColor.R, q.BorderColor.G, q.BorderColor.B, q.BorderColor.A}, wantHighlight, 1e-4)
	if q.BorderWidth != 1 {
		t.Fatalf("plain-elev borderW = %v, want 1", q.BorderWidth)
	}

	// 2. plain Div cleared with ElevationNone: reverts to transparent, no shadows, no quad.
	update(h, v, func() { mode = "plain-none" })
	noErrors(t, h)
	n, sc, _, hasQ = inspect()
	if n.style.set[0]&sBg != 0 || n.style.set[1]&sElevation == 0 {
		t.Fatalf("plain-none style bits unexpected: %#x", n.style.set)
	}
	if hasQ || len(sc.Shadows) != 0 {
		t.Fatalf("plain-none should be transparent and shadowless: hasQ=%v shadows=%d", hasQ, len(sc.Shadows))
	}

	// 3. Built-in defaultBg + ElevationFloating: does not occupy sBg; uses +4% tonal lift.
	update(h, v, func() { mode = "default-elev" })
	noErrors(t, h)
	n, sc, q, hasQ = inspect()
	if n.style.set[0]&sBg != 0 {
		t.Fatalf("default-elev polluted caller sBg bit: %#x", n.style.set[0])
	}
	if !hasQ || len(sc.Shadows) != 1 {
		t.Fatalf("default-elev quad=%v shadows=%d", hasQ, len(sc.Shadows))
	}
	wantFloatingFill := tonalLift(th.Surface, 0.04)
	testAssertColorClose(t, "default-elev fill", Color{q.Fill.R, q.Fill.G, q.Fill.B, q.Fill.A}, wantFloatingFill, 1e-4)

	// 4. Built-in defaultBg + Elevation(ElevationNone): falls back to opaque th.Surface, NOT transparent!
	update(h, v, func() { mode = "default-cleared" })
	noErrors(t, h)
	n, sc, q, hasQ = inspect()
	if n.style.set[0]&sBg != 0 {
		t.Fatalf("default-cleared polluted caller sBg bit: %#x", n.style.set[0])
	}
	if !hasQ || len(sc.Shadows) != 0 || q.BorderWidth != 0 {
		t.Fatalf("default-cleared quad=%v shadows=%d bw=%v", hasQ, len(sc.Shadows), q.BorderWidth)
	}
	testAssertColorClose(t, "default-cleared fallback fill", Color{q.Fill.R, q.Fill.G, q.Fill.B, q.Fill.A}, th.Surface, 1e-4)

	// 5. Explicit .Bg(custom) strictly beats Elevation and defaultBg, keeping shadow and highlight.
	update(h, v, func() { mode = "explicit-custom" })
	noErrors(t, h)
	_, sc, q, hasQ = inspect()
	if !hasQ || len(sc.Shadows) != 1 || q.BorderWidth != 1 {
		t.Fatalf("explicit-custom quad=%v shadows=%d bw=%v", hasQ, len(sc.Shadows), q.BorderWidth)
	}
	customBg := RGB(0x334455)
	testAssertColorClose(t, "explicit-custom fill", Color{q.Fill.R, q.Fill.G, q.Fill.B, q.Fill.A}, customBg, 1e-4)
	testAssertColorClose(t, "explicit-custom highlight", Color{q.BorderColor.R, q.BorderColor.G, q.BorderColor.B, q.BorderColor.A}, blendColorOver(White.WithAlpha(0.12), customBg), 1e-4)

	// 6. Explicit .Bg(th.Surface) locks unlifted surface even on DarkTheme.
	update(h, v, func() { mode = "explicit-surface" })
	noErrors(t, h)
	_, _, q, _ = inspect()
	testAssertColorClose(t, "explicit-surface fill", Color{q.Fill.R, q.Fill.G, q.Fill.B, q.Fill.A}, th.Surface, 1e-4)

	// 7. Explicit .Bg(Color{}) clears fill to transparent, retaining shadow + highlight.
	update(h, v, func() { mode = "explicit-clear-fill" })
	noErrors(t, h)
	_, sc, q, hasQ = inspect()
	if !hasQ || len(sc.Shadows) != 1 || q.Fill.A != 0 || q.BorderWidth != 1 {
		t.Fatalf("explicit-clear-fill quad=%+v shadows=%d", q, len(sc.Shadows))
	}
	testAssertColorClose(t, "explicit-clear-fill highlight", Color{q.BorderColor.R, q.BorderColor.G, q.BorderColor.B, q.BorderColor.A}, White.WithAlpha(0.12), 1e-4)

	// 8. Explicit .Shadow(custom) overrides Elevation shadow while retaining tonal surface + highlight.
	update(h, v, func() { mode = "shadow-override" })
	noErrors(t, h)
	_, sc, q, _ = inspect()
	if len(sc.Shadows) != 1 || sc.Shadows[0].Blur != 5 {
		t.Fatalf("shadow-override shadows = %+v", sc.Shadows)
	}
	testAssertColorClose(t, "shadow-override fill", Color{q.Fill.R, q.Fill.G, q.Fill.B, q.Fill.A}, tonalLift(th.Surface, 0.06), 1e-4)

	// 9. Explicit .Shadow(BoxShadow{}) clears shadow while retaining tonal surface + highlight.
	update(h, v, func() { mode = "shadow-clear" })
	noErrors(t, h)
	_, sc, q, hasQ = inspect()
	if !hasQ || len(sc.Shadows) != 0 || q.BorderWidth != 1 {
		t.Fatalf("shadow-clear quad=%v shadows=%d bw=%v", hasQ, len(sc.Shadows), q.BorderWidth)
	}
	testAssertColorClose(t, "shadow-clear fill", Color{q.Fill.R, q.Fill.G, q.Fill.B, q.Fill.A}, tonalLift(th.Surface, 0.06), 1e-4)
}

func TestElevationDarkHeuristicAndHighContrast(t *testing.T) {
	// Light theme with explicit dark surface triggers dark shadow + highlight.
	light := LightTheme()
	var sDarkBg Style
	sDarkBg.Background(RGB(0x16181d)).Elevation(ElevationRaised)
	resDarkOnLight := resolveElevation(&sDarkBg, light, false)
	if !resDarkOnLight.dark || !resDarkOnLight.precompositeHighlight || resDarkOnLight.shadow != darkShadowRaisedPreset {
		t.Fatalf("dark bg on light theme misresolved: %+v", resDarkOnLight)
	}

	// Dark theme with explicit white surface uses light shadow and no highlight.
	dark := DarkTheme()
	var sWhiteBg Style
	sWhiteBg.Background(White).Elevation(ElevationRaised)
	resWhiteOnDark := resolveElevation(&sWhiteBg, dark, false)
	if resWhiteOnDark.dark || resWhiteOnDark.precompositeHighlight || resWhiteOnDark.shadow != shadowSmPreset {
		t.Fatalf("white bg on dark theme misresolved: %+v", resWhiteOnDark)
	}

	// Dynamic BgFrom falls back to th.Background regardless of explicit Bg.
	var sDyn Style
	sDyn.Background(White).Elevation(ElevationRaised)
	if !resolveElevation(&sDyn, dark, true).dark {
		t.Fatal("dynamic BgFrom on DarkTheme should fall back to th.Background (dark)")
	}
	var sDynLight Style
	sDynLight.Background(Black).Elevation(ElevationRaised)
	if resolveElevation(&sDynLight, light, true).dark {
		t.Fatal("dynamic BgFrom on LightTheme should fall back to th.Background (light)")
	}

	// HighContrast disables blurred shadows and tonal lift, enables 1 px BorderStrong (or Border fallback)
	// with zero layout borderW mutation.
	hc := LightTheme()
	hc.HighContrast = true
	hc.BorderStrong = RGB(0x111111)
	if norm := normalizeTheme(hc); !norm.HighContrast {
		t.Fatal("normalizeTheme dropped HighContrast")
	}

	var curTheme = LightTheme()
	v := newView(func(*Cx) Element {
		return Div().Padding(10).Child(
			Div().ID("card").Width(100).Height(50).Padding(8).Elevation(ElevationModal).
				Child(Div().ID("inner").Size(20)),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 120, verifyIncremental: true})
	defer h.Close()
	h.Run(func(a *App) { a.SetTheme(curTheme) })
	noErrors(t, h)

	var normalInnerBounds Rect
	h.do(func() {
		normalInnerBounds = h.w.presented.byID.get("card/inner").bounds
	})

	h.Run(func(a *App) { a.SetTheme(hc) })
	noErrors(t, h)
	h.do(func() {
		card := h.w.presented.byID.get("card")
		inner := h.w.presented.byID.get("card/inner")
		if card.style.borderW != ([4]float32{}) {
			t.Fatalf("HighContrast elevation mutated layout borderW: %v", card.style.borderW)
		}
		if inner.bounds != normalInnerBounds {
			t.Fatalf("HighContrast elevation shifted layout: got %v, want %v", inner.bounds, normalInnerBounds)
		}
		sc := h.w.presented.scene
		if len(sc.Shadows) != 0 {
			t.Fatalf("HighContrast should suppress blurred shadows, got %d", len(sc.Shadows))
		}
		q, ok := findNodeQuad(sc, card.bounds, h.w.scale)
		if !ok || q.BorderWidth != 1 {
			t.Fatalf("HighContrast quad missing 1 px outline: ok=%v q=%+v", ok, q)
		}
		testAssertColorClose(t, "HighContrast outline color", Color{q.BorderColor.R, q.BorderColor.G, q.BorderColor.B, q.BorderColor.A}, hc.BorderStrong, 1e-4)
		testAssertColorClose(t, "HighContrast un-lifted surface", Color{q.Fill.R, q.Fill.G, q.Fill.B, q.Fill.A}, hc.Surface, 1e-4)
	})

	// Fallback from empty BorderStrong to Border.
	hcFallback := DarkTheme()
	hcFallback.HighContrast = true
	hcFallback.BorderStrong = Color{}
	hcFallback.Border = RGB(0xeeeeee)
	var sModal Style
	sModal.Elevation(ElevationModal)
	resHC := resolveElevation(&sModal, hcFallback, false)
	if resHC.innerBorder != hcFallback.Border || resHC.innerBorderW != 1 || resHC.shadowSet || resHC.precompositeHighlight {
		t.Fatalf("HighContrast fallback mismatch: %+v", resHC)
	}

	// Translucent HighContrast outline must enable sRGB over precomposition.
	hcTranslucent := DarkTheme()
	hcTranslucent.HighContrast = true
	hcTranslucent.BorderStrong = RGBA(0x000000, 0.5)
	resHCTrans := resolveElevation(&sModal, hcTranslucent, false)
	if !resHCTrans.precompositeHighlight || resHCTrans.innerBorderW != 1 || resHCTrans.innerBorder != hcTranslucent.BorderStrong {
		t.Fatalf("translucent HighContrast outline must set precompositeHighlight: %+v", resHCTrans)
	}
}

func TestElevationBorderSuppressionBoundaries(t *testing.T) {
	dark := DarkTheme()
	hc := LightTheme()
	hc.HighContrast = true
	hc.BorderStrong = RGB(0x000000)

	type tc struct {
		name     string
		theme    *Theme
		rtl      bool
		useBind  bool
		bindSrc  Color
		setup    func(d *DivElement)
		wantHigh bool
	}
	cases := []tc{
		{
			name:     "explicit uniform border suppresses highlight",
			theme:    dark,
			setup:    func(d *DivElement) { d.Border(1, dark.Border).Elevation(ElevationFloating) },
			wantHigh: false,
		},
		{
			name:     "sheet single-side border suppresses highlight",
			theme:    dark,
			setup:    func(d *DivElement) { d.BorderLeftWidth(1).BorderColor(dark.Border).Elevation(ElevationModal) },
			wantHigh: false,
		},
		{
			name:     "sheet single-side border suppresses high-contrast outline",
			theme:    hc,
			setup:    func(d *DivElement) { d.BorderTopWidth(1).BorderColor(hc.Border).Elevation(ElevationModal) },
			wantHigh: false,
		},
		{
			name:     "logical BorderStartWidth suppresses highlight in RTL",
			theme:    dark,
			rtl:      true,
			setup:    func(d *DivElement) { d.BorderStartWidth(1).BorderColor(dark.Border).Elevation(ElevationRaised) },
			wantHigh: false,
		},
		{
			name:  "explicit BorderWidth(0) does NOT suppress highlight",
			theme: dark,
			setup: func(d *DivElement) {
				d.Border(2, dark.Border).BorderWidth(0).Elevation(ElevationModal)
			},
			wantHigh: true,
		},
		{
			name:  "explicit BorderStartWidth(0) does NOT suppress highlight",
			theme: dark,
			rtl:   true,
			setup: func(d *DivElement) {
				d.BorderStartWidth(2).BorderStartWidth(0).BorderColor(dark.Border).Elevation(ElevationModal)
			},
			wantHigh: true,
		},
		{
			name:  "explicit BorderWidth(0) does NOT suppress high-contrast outline",
			theme: hc,
			setup: func(d *DivElement) {
				d.Border(1, hc.Border).BorderWidth(0).Elevation(ElevationModal)
			},
			wantHigh: true,
		},
		{
			name:     "BorderWidth(1) + BorderColorFrom suppresses highlight",
			theme:    dark,
			useBind:  true,
			bindSrc:  RGB(0xff0000),
			setup:    func(d *DivElement) { d.BorderWidth(1).Elevation(ElevationFloating) },
			wantHigh: false,
		},
		{
			name:     "BorderWidth(0) + BorderColorFrom does NOT suppress highlight",
			theme:    dark,
			useBind:  true,
			bindSrc:  RGB(0xff0000),
			setup:    func(d *DivElement) { d.BorderWidth(0).Elevation(ElevationFloating) },
			wantHigh: true,
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var borderVal Value[Color]
			if c.useBind {
				borderVal.Set(c.bindSrc)
			}
			v := newView(func(*Cx) Element {
				card := Div().ID("card").Width(80).Height(40)
				c.setup(card)
				if c.useBind {
					card.BorderColorFrom(&borderVal)
				}
				root := Div().Padding(10).Child(card)
				if c.rtl {
					root.LayoutDirection(LayoutDirectionRightToLeft)
				}
				return root
			})
			h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 100, verifyIncremental: true})
			defer h.Close()
			h.Run(func(a *App) { a.SetTheme(c.theme) })
			noErrors(t, h)
			h.do(func() {
				n := h.w.presented.byID.get("card")
				q, ok := findNodeQuad(h.w.presented.scene, n.bounds, h.w.scale)
				if !ok {
					t.Fatal("card quad missing")
				}
				if c.wantHigh {
					if q.BorderWidth != 1 {
						t.Fatalf("expected 1 px elevation inner outline, got bw=%v color=%+v", q.BorderWidth, q.BorderColor)
					}
					if c.theme.HighContrast {
						testAssertColorClose(t, "high-contrast border", Color{q.BorderColor.R, q.BorderColor.G, q.BorderColor.B, q.BorderColor.A}, c.theme.BorderStrong, 1e-4)
					} else {
						if q.BorderColor.R <= q.Fill.R {
							t.Fatalf("expected brightened highlight border over fill, got border=%+v fill=%+v", q.BorderColor, q.Fill)
						}
					}
				} else if c.useBind {
					testAssertColorClose(t, "bound border color", Color{q.BorderColor.R, q.BorderColor.G, q.BorderColor.B, q.BorderColor.A}, c.bindSrc, 1e-4)
				} else {
					testAssertColorClose(t, "explicit border color", Color{q.BorderColor.R, q.BorderColor.G, q.BorderColor.B, q.BorderColor.A}, c.theme.Border, 1e-4)
				}
			})
		})
	}
}

func TestElevationDynamicAndTransitionBorderOutline(t *testing.T) {
	dark := DarkTheme()
	hc := LightTheme()
	hc.HighContrast = true
	hc.BorderStrong = RGB(0x000000)

	for _, tm := range []struct {
		name  string
		theme *Theme
		want  Color
	}{
		{name: "dark", theme: dark, want: blendColorOver(White.WithAlpha(0.08), tonalLift(dark.Surface, 0.02))},
		{name: "high-contrast", theme: hc, want: hc.BorderStrong},
	} {
		t.Run(tm.name+"/BorderColorFrom-Transparent-toggle", func(t *testing.T) {
			var borderSrc Value[Color]
			borderSrc.Set(Transparent)

			v := newView(func(*Cx) Element {
				return Div().Padding(10).Child(
					Div().ID("card").Width(80).Height(40).
						Elevation(ElevationRaised).
						BorderWidth(1).
						BorderColorFrom(&borderSrc),
				)
			})
			h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 120, verifyIncremental: true})
			defer h.Close()
			h.Run(func(a *App) { a.SetTheme(tm.theme) })
			noErrors(t, h)

			checkQuad := func(wantBorder Color, label string) {
				h.do(func() {
					n := h.w.presented.byID.get("card")
					q, ok := findNodeQuad(h.w.presented.scene, n.bounds, h.w.scale)
					if !ok || q.BorderWidth != 1 {
						t.Fatalf("%s missing 1 px quad: ok=%v q=%+v", label, ok, q)
					}
					testAssertColorClose(t, label, Color{q.BorderColor.R, q.BorderColor.G, q.BorderColor.B, q.BorderColor.A}, wantBorder, 1e-4)
				})
			}

			// Start Transparent -> must render Elevation outline/highlight, not suppress it.
			checkQuad(tm.want, "initial transparent BorderColorFrom")

			// Switch to opaque green -> explicit green border suppresses outline.
			opaqueBorder := RGB(0x22cc44)
			h.do(func() { borderSrc.Set(opaqueBorder) })
			noErrors(t, h)
			checkQuad(opaqueBorder, "opaque BorderColorFrom")

			// Switch back to Transparent -> outline/highlight returns immediately.
			h.do(func() { borderSrc.Set(Transparent) })
			noErrors(t, h)
			checkQuad(tm.want, "returned transparent BorderColorFrom")
		})

		t.Run(tm.name+"/HoverStyle-Transition-Delay-transparent-border", func(t *testing.T) {
			opaqueHover := RGB(0xff4444)
			v := newView(func(*Cx) Element {
				return Div().ID("root").Padding(10).Child(
					Div().ID("delayed").Width(80).Height(40).
						Elevation(ElevationRaised).
						BorderWidth(1).
						BorderColor(Transparent).
						Transition(200 * time.Millisecond).
						Delay(100 * time.Millisecond).
						HoverStyle(func(s *Style) { s.BorderColor(opaqueHover) }),
				)
			})
			h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 120, ManualClock: true, verifyIncremental: true})
			defer h.Close()
			h.Run(func(a *App) { a.SetTheme(tm.theme) })
			h.Advance(time.Second)
			noErrors(t, h)

			// Trigger Hover; during the 100ms delay period borderC stays Transparent, so inner outline stays visible.
			if err := h.Hover("root/delayed"); err != nil {
				t.Fatal(err)
			}
			h.Advance(50 * time.Millisecond)
			noErrors(t, h)
			h.do(func() {
				n := h.w.presented.byID.get("root/delayed")
				q, _ := findNodeQuad(h.w.presented.scene, n.bounds, h.w.scale)
				testAssertColorClose(t, "delay phase keeps outline", Color{q.BorderColor.R, q.BorderColor.G, q.BorderColor.B, q.BorderColor.A}, tm.want, 1e-4)
			})

			// Once interpolation begins (t=180ms), sampled borderC.A > 0 suppresses the fallback outline.
			h.Advance(130 * time.Millisecond)
			noErrors(t, h)
			h.do(func() {
				n := h.w.presented.byID.get("root/delayed")
				q, _ := findNodeQuad(h.w.presented.scene, n.bounds, h.w.scale)
				if q.BorderColor.R <= 0.1 || q.BorderColor.A <= 0.05 || q.BorderColor.A >= 0.98 {
					t.Fatalf("mid transition expected active partial red border, got %+v", q.BorderColor)
				}
			})

			// Complete transition -> reaches opaqueHover.
			h.Advance(200 * time.Millisecond)
			noErrors(t, h)
			h.do(func() {
				n := h.w.presented.byID.get("root/delayed")
				q, _ := findNodeQuad(h.w.presented.scene, n.bounds, h.w.scale)
				testAssertColorClose(t, "end transition border", Color{q.BorderColor.R, q.BorderColor.G, q.BorderColor.B, q.BorderColor.A}, opaqueHover, 1e-4)
			})

			// Unhover (with Delay 100ms): still opaque during delay, returns to inner outline after completion.
			h.HoverAt(190, 110)
			h.Advance(50 * time.Millisecond)
			noErrors(t, h)
			h.do(func() {
				n := h.w.presented.byID.get("root/delayed")
				q, ok := findNodeQuad(h.w.presented.scene, n.bounds, h.w.scale)
				if !ok {
					t.Fatal("delayed quad missing during unhover delay")
				}
				testAssertColorClose(t, "unhover delay phase border", Color{q.BorderColor.R, q.BorderColor.G, q.BorderColor.B, q.BorderColor.A}, opaqueHover, 1e-4)
			})
			h.Advance(350 * time.Millisecond)
			noErrors(t, h)
			h.do(func() {
				n := h.w.presented.byID.get("root/delayed")
				q, _ := findNodeQuad(h.w.presented.scene, n.bounds, h.w.scale)
				testAssertColorClose(t, "unhover completed restored outline", Color{q.BorderColor.R, q.BorderColor.G, q.BorderColor.B, q.BorderColor.A}, tm.want, 1e-4)
			})
		})
	}
}

func TestElevationSharedEntryDivTextImageWebViewAndWithTheme(t *testing.T) {
	dark := DarkTheme()
	rgba := image.NewRGBA(image.Rect(0, 0, 16, 16))
	for i := 0; i < len(rgba.Pix); i += 4 {
		rgba.Pix[i], rgba.Pix[i+1], rgba.Pix[i+2], rgba.Pix[i+3] = 40, 80, 120, 255
	}
	img := NewImage(rgba)

	v := newView(func(*Cx) Element {
		return Div().Column().Gap(8).Padding(10).Child(
			Div().ID("d").Width(60).Height(24).Elevation(ElevationFloating),
			Text("Tag").ID("t").Padding(4).Elevation(ElevationFloating),
			Image(img).ID("i").Width(32).Height(24).Padding(4).Elevation(ElevationFloating),
			WebView("w").Width(60).Height(24).Elevation(ElevationFloating),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 220, Height: 220, verifyIncremental: true})
	defer h.Close()
	h.Run(func(a *App) { a.SetTheme(dark) })
	noErrors(t, h)

	wantFill := tonalLift(dark.Surface, 0.04)
	wantHighlight := blendColorOver(White.WithAlpha(0.10), wantFill)

	h.do(func() {
		sc := h.w.presented.scene
		if len(sc.Shadows) != 4 {
			t.Fatalf("expected 4 elevation shadows across Div/Text/Image/WebView, got %d", len(sc.Shadows))
		}
		for _, id := range []string{"d", "t", "i", "w"} {
			n := h.w.presented.byID.get(id)
			if n == nil {
				t.Fatalf("missing node %q", id)
			}
			if n.style.set[0]&sBg != 0 {
				t.Fatalf("%s unexpectedly occupied caller sBg bit: %#x", id, n.style.set[0])
			}
			q, ok := findNodeQuad(sc, n.bounds, h.w.scale)
			if !ok {
				t.Fatalf("%s missing surface quad", id)
			}
			testAssertColorClose(t, id+" fill", Color{q.Fill.R, q.Fill.G, q.Fill.B, q.Fill.A}, wantFill, 1e-4)
			testAssertColorClose(t, id+" highlight", Color{q.BorderColor.R, q.BorderColor.G, q.BorderColor.B, q.BorderColor.A}, wantHighlight, 1e-4)
			if q.BorderWidth != 1 {
				t.Fatalf("%s borderWidth = %v, want 1", id, q.BorderWidth)
			}
		}
	})

	// Simulate scoped local dark theme during build without storing *Theme on node.
	var scopedNode *node
	st := &elemState{}
	b := &builder{
		th:  dark,
		now: time.Unix(100, 0),
		f:   &frame{},
	}
	scopedStyle := Style{}
	scopedStyle.Elevation(ElevationModal)
	scopedNode = &node{nodeBuild: &nodeBuild{kind: kindDiv, style: scopedStyle}}
	b.prepareBuildStyle(scopedNode, &scopedNode.style, st, true)
	if scopedNode.style.set[0]&sBg != 0 {
		t.Fatal("scoped build mutated original sBg declaration bit")
	}
	elev := resolveElevation(&scopedNode.style, b.th, false)
	testAssertColorClose(t, "scoped local dark modal fill", elev.bg, tonalLift(dark.Surface, 0.06), 1e-4)
	if !elev.dark || !elev.precompositeHighlight || elev.shadow != darkShadowModalPreset {
		t.Fatalf("scoped local dark modal elevation mismatch: %+v", elev)
	}
}

func TestElevationOwnInkAndCulling(t *testing.T) {
	clearShadow := false
	zoom := false
	v := newView(func(*Cx) Element {
		card := Div().ID("card").Width(60).Height(40).Elevation(ElevationModal)
		if clearShadow {
			card.Shadow(BoxShadow{})
		}
		wrap := Div().ID("wrap").Padding(30).Child(card)
		if zoom {
			wrap.ContentTransform(Transform{Scale: 2})
		}
		return Div().ID("root").OverflowHidden().Width(200).Height(140).Child(wrap)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 140, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	captureInk := func() (ink hitExtent, bounds Rect) {
		h.do(func() {
			n := h.w.presented.byID.get("root/wrap/card")
			ink = n.ownInk(h.w.scale)
			bounds = n.bounds
		})
		return
	}

	elevInk, elevBounds := captureInk()
	plainInk := hitExtent{elevBounds.X - 1, elevBounds.Y - 1, elevBounds.X + elevBounds.Width + 1, elevBounds.Y + elevBounds.Height + 1}
	// Modal dark shadow has Blur: 36 -> 1.5*36 = 54 px expansion + 12 offset.
	if elevInk.x0 > elevBounds.X-50 || elevInk.y1 < elevBounds.Y+elevBounds.Height+60 {
		t.Fatalf("elevated ownInk %+v did not cover dark/light shadow envelope for bounds %+v", elevInk, elevBounds)
	}

	// Clearing shadow with Shadow(BoxShadow{}) shrinks ownInk back to plain bounds.
	update(h, v, func() { clearShadow = true })
	noErrors(t, h)
	clearedInk, _ := captureInk()
	if clearedInk != plainInk {
		t.Fatalf("cleared ownInk = %+v, want plain ink %+v", clearedInk, plainInk)
	}

	// ContentTransform zoom=2 scales elevation shadow ink by 2x.
	update(h, v, func() { clearShadow = false; zoom = true })
	noErrors(t, h)
	zoomedInk, zoomedBounds := captureInk()
	if zoomedInk.x0 > zoomedBounds.X-100 || zoomedInk.y1 < zoomedBounds.Y+zoomedBounds.Height+120 {
		t.Fatalf("zoomed ownInk %+v did not scale shadow envelope by 2x for %+v", zoomedInk, zoomedBounds)
	}

	// Culling check: elevated card pushed outside a clipping viewport and slid back in.
	var offset float32 = 300
	cullView := newView(func(*Cx) Element {
		return Div().ID("clip").Size(80).OverflowHidden().Child(
			Div().ID("elev").Absolute().Left(0).Top(offset).Size(40).Elevation(ElevationModal),
		)
	})
	ch := NewHeadless(cullView, HeadlessOptions{Width: 100, Height: 100, verifyIncremental: true})
	defer ch.Close()
	noErrors(t, ch)
	update(ch, cullView, func() { offset = 10 })
	noErrors(t, ch)
}

func TestShadowMinimumPhysicalExtent(t *testing.T) {
	for _, tc := range []struct {
		blur, spread, zoom, scale, margin float32
	}{
		{0, 0, 1, 1, 0.6},
		{0.1, -0.05, 2, 2, 0.2},
		{0.4, 0, 0.5, 2, 0.3},
		{1, 0, 2, 2, 3},
	} {
		n := &node{nodeBuild: &nodeBuild{}}
		n.zoom, n.bounds = tc.zoom, Rect{Width: 20, Height: 10}
		n.style.Shadow(BoxShadow{Blur: tc.blur, Spread: tc.spread, Color: Black})
		ink := n.ownInk(tc.scale)
		if absDiff(ink.x0, -1-tc.margin) > 1e-5 || absDiff(ink.y1, 11+tc.margin) > 1e-5 {
			t.Fatalf("%+v: ink=%+v", tc, ink)
		}
	}
}

func TestElevationShadowFringeSurvivesClip(t *testing.T) {
	// Only the top fringe of the shadow intersects the 40 px viewport.
	for _, elevated := range []bool{false, true} {
		func() {
			top := float32(40)
			v := newView(func(*Cx) Element {
				card := Div().Absolute().Top(top).Left(5).Size(10).Opacity(0.5).
					Shadow(BoxShadow{Offset: Point{Y: 0.125}, Spread: -0.25, Color: Black})
				if elevated {
					card.Elevation(ElevationRaised)
				}
				return Div().Size(40).OverflowHidden().Child(card)
			})
			h := NewHeadless(v, HeadlessOptions{Width: 40, Height: 40, verifyIncremental: true})
			defer h.Close()
			noErrors(t, h)
			var sc *scene.Scene
			h.do(func() { sc = h.w.presented.scene.Clone() })
			if len(sc.Shadows) != 1 || absDiff(sc.Shadows[0].Extent().Y, 39.775) > 1e-5 {
				t.Fatalf("elevated=%v: shadows=%+v", elevated, sc.Shadows)
			}
			// drawnExtent adds a pixel for filtering above the 0.225 px fringe.
			if len(sc.Layers) != 1 || absDiff(sc.Layers[0].Bounds.H, 1.225) > 1e-5 {
				t.Fatalf("elevated=%v: layers=%+v", elevated, sc.Layers)
			}
			update(h, v, func() { top = 50 })
			noErrors(t, h)
			if got := layerCount(h); got != 0 {
				t.Fatalf("fully clipped shadow retained %d layers", got)
			}
		}()
	}
}

func TestShadowCullUnderShrinkingScaleEffect(t *testing.T) {
	v := newView(func(*Cx) Element {
		return Div().Size(40).OverflowHidden().Child(
			Div().Size(320).Shrink(0).ScaleEffect(0.125).EffectOrigin(0, 0).Child(
				Div().Absolute().Left(8).Top(323).Size(16).Shadow(BoxShadow{Color: Black}),
			),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 40, Height: 40, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)
	var shadows []scene.Shadow
	h.do(func() { shadows = h.w.presented.scene.Shadows })
	if len(shadows) != 1 || absDiff(shadows[0].Extent().Y, 39.775) > 1e-5 {
		t.Fatalf("shadow fringe at 40.375 - 0.6 lost: %+v", shadows)
	}
}

func TestElevationHoverTransitionAndRepaintGuard(t *testing.T) {
	dark := DarkTheme()
	var bgVal Value[Color]
	bgVal.Set(RGB(0x223344))

	v := newView(func(*Cx) Element {
		elevHover := Div().ID("elev-hover").Width(80).Height(40).
			Elevation(ElevationRaised).Transition(200 * time.Millisecond).
			HoverStyle(func(s *Style) { s.Elevation(ElevationFloating) })
		elevHover.defaults = new(Style).defaultBg(dark.Surface)

		elevNoneToRaised := Div().ID("none-to-raised").Width(80).Height(40).
			Elevation(ElevationNone).Transition(200 * time.Millisecond).
			HoverStyle(func(s *Style) { s.Elevation(ElevationRaised) })

		bgOnlyHover := Div().ID("bg-hover").Width(80).Height(40).
			Elevation(ElevationRaised).
			HoverStyle(func(s *Style) { s.Background(RGB(0x3a4050)) })

		bgFromCard := Div().ID("bg-from").Width(80).Height(40).
			Elevation(ElevationRaised).BackgroundFrom(&bgVal).Transition(200 * time.Millisecond)

		return Div().ID("root").Column().Gap(8).Padding(10).Child(elevHover, elevNoneToRaised, bgOnlyHover, bgFromCard)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 240, Height: 240, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	h.Run(func(a *App) { a.SetTheme(dark) })
	h.Advance(time.Second)
	noErrors(t, h)

	// 1. Hovering elev-hover transitions smoothly from +2% to +4% and updates shadow.
	if err := h.Hover("root/elev-hover"); err != nil {
		t.Fatal(err)
	}
	noErrors(t, h)
	var midR, endR float32
	h.Advance(100 * time.Millisecond)
	noErrors(t, h)
	h.do(func() {
		n := h.w.presented.byID.get("root/elev-hover")
		q, _ := findNodeQuad(h.w.presented.scene, n.bounds, h.w.scale)
		midR = q.Fill.R
		if len(h.w.presented.colorTargets) == 0 {
			t.Fatal("expected active colorTargets during elevation HoverStyle transition")
		}
	})
	h.Advance(300 * time.Millisecond)
	noErrors(t, h)
	h.do(func() {
		n := h.w.presented.byID.get("root/elev-hover")
		q, _ := findNodeQuad(h.w.presented.scene, n.bounds, h.w.scale)
		endR = q.Fill.R
	})
	raisedFill := tonalLift(dark.Surface, 0.02)
	floatingFill := tonalLift(dark.Surface, 0.04)
	if !(midR > raisedFill.R && midR < floatingFill.R) {
		t.Fatalf("elev-hover mid transition R=%v, want strictly between %v and %v", midR, raisedFill.R, floatingFill.R)
	}
	if absDiff(endR, floatingFill.R) > 1e-3 {
		t.Fatalf("elev-hover end transition R=%v, want %v", endR, floatingFill.R)
	}

	// 2. Hovering none-to-raised starts from Transparent at t=0 without jumping straight to Raised fill.
	if err := h.Hover("root/none-to-raised"); err != nil {
		t.Fatal(err)
	}
	noErrors(t, h)
	h.do(func() {
		n := h.w.presented.byID.get("root/none-to-raised")
		if q, ok := findNodeQuad(h.w.presented.scene, n.bounds, h.w.scale); ok && q.Fill.A > 0.05 {
			t.Fatalf("none-to-raised jumped to alpha %v at t=0 instead of starting transparent", q.Fill.A)
		}
	})
	h.Advance(100 * time.Millisecond)
	noErrors(t, h)
	h.do(func() {
		n := h.w.presented.byID.get("root/none-to-raised")
		q, ok := findNodeQuad(h.w.presented.scene, n.bounds, h.w.scale)
		if !ok || q.Fill.A <= 0.1 || q.Fill.A >= 0.95 {
			t.Fatalf("none-to-raised mid alpha = %v (ok=%v), want intermediate", q.Fill.A, ok)
		}
	})
	h.Advance(300 * time.Millisecond)
	noErrors(t, h)

	// Clear hover off none-to-raised (which changes Elevation on hover exit) and settle its exit transition
	// so the next hover strictly exercises paint-only HoverStyle(.Bg) on root/bg-hover.
	h.HoverAt(230, 230)
	h.Advance(300 * time.Millisecond)
	noErrors(t, h)

	// 3. HoverStyle changing only Bg while preserving Elevation hits tryPaintFrame repaint!
	if err := h.Hover("root/bg-hover"); err != nil {
		t.Fatal(err)
	}
	noErrors(t, h)
	h.do(func() {
		f := h.w.presented
		if !f.repainted {
			t.Fatal("expected HoverStyle(.Bg) on elevated Div to use paint-only repaint")
		}
		n := f.byID.get("root/bg-hover")
		q, _ := findNodeQuad(f.scene, n.bounds, h.w.scale)
		wantFill := RGB(0x3a4050)
		wantBorder := blendColorOver(White.WithAlpha(0.08), wantFill)
		testAssertColorClose(t, "bg-hover fill", Color{q.Fill.R, q.Fill.G, q.Fill.B, q.Fill.A}, wantFill, 1e-4)
		testAssertColorClose(t, "bg-hover highlight", Color{q.BorderColor.R, q.BorderColor.G, q.BorderColor.B, q.BorderColor.A}, wantBorder, 1e-4)
	})

	// 4. BgFrom + Transition updates fill and precomposited highlight during repaint.
	h.do(func() { bgVal.Set(RGB(0x667788)) })
	h.Advance(80 * time.Millisecond)
	noErrors(t, h)
	h.do(func() {
		n := h.w.presented.byID.get("root/bg-from")
		q, _ := findNodeQuad(h.w.presented.scene, n.bounds, h.w.scale)
		if q.Fill.R <= RGB(0x223344).R || q.Fill.R >= RGB(0x667788).R {
			t.Fatalf("bg-from mid fill R=%v not between start and end", q.Fill.R)
		}
		midFill := Color{q.Fill.R, q.Fill.G, q.Fill.B, q.Fill.A}
		wantBorder := blendColorOver(White.WithAlpha(0.08), midFill)
		testAssertColorClose(t, "bg-from mid highlight", Color{q.BorderColor.R, q.BorderColor.G, q.BorderColor.B, q.BorderColor.A}, wantBorder, 1e-4)
	})
}

func TestElevationGPUPixelsRegression(t *testing.T) {
	t.Run("light-and-dark-surfaces-shadows-and-highlight", func(t *testing.T) {
		dark := DarkTheme()
		light := LightTheme()

		renderCards := func(th *Theme) (img *image.RGBA, cards [3]Rect, bg [3]uint8) {
			v := newView(func(*Cx) Element {
				return Div().ID("root").Row().Gap(24).Padding(30).Child(
					Div().ID("raised").Size(60).Elevation(ElevationRaised),
					Div().ID("floating").Size(60).Elevation(ElevationFloating),
					Div().ID("modal").Size(60).Elevation(ElevationModal),
				)
			})
			h := NewHeadless(v, HeadlessOptions{Width: 320, Height: 160, Scale: 1})
			defer h.Close()
			h.Run(func(a *App) { a.SetTheme(th) })
			noErrors(t, h)
			img = testCaptureScreenshot(t, h)
			h.do(func() {
				cards[0] = h.w.presented.byID.get("root/raised").bounds
				cards[1] = h.w.presented.byID.get("root/floating").bounds
				cards[2] = h.w.presented.byID.get("root/modal").bounds
			})
			bg = testColorToRGB8(th.Background)
			return
		}

		// LightTheme: flat th.Surface, visible bottom shadow, no highlight border.
		lImg, lCards, lBg := renderCards(light)
		if got := testPixelRGBA8(lImg, 4, 4); testRGBA8MaxDiff(got, [4]uint8{246, 247, 249, 255}) > 1 {
			t.Errorf("light background RGBA=%v, want {246 247 249 255}", got)
		}
		for i, c := range lCards {
			centerRGBA := testPixelRGBA8(lImg, int(c.X+c.Width/2), int(c.Y+c.Height/2))
			if testRGBA8MaxDiff(centerRGBA, [4]uint8{255, 255, 255, 255}) > 2 {
				t.Errorf("light card %d center RGBA=%v, want {255 255 255 255}", i, centerRGBA)
			}
			center := testPixelRGB8(lImg, int(c.X+c.Width/2), int(c.Y+c.Height/2))
			topEdge := testPixelRGB8(lImg, int(c.X+c.Width/2), int(c.Y))
			if testRGB8MaxDiff(topEdge, center) > 2 {
				t.Errorf("light card %d topEdge=%v differs from center=%v (unexpected highlight)", i, topEdge, center)
			}
		}
		shadowPx := testPixelRGB8(lImg, int(lCards[2].X+lCards[2].Width/2), int(lCards[2].Y+lCards[2].Height+4))
		if shadowPx[0] >= lBg[0]-5 {
			t.Errorf("light modal shadow pixel=%v not darker than bg=%v", shadowPx, lBg)
		}

		// DarkTheme: stepped tonal lift, enhanced shadow, 1 px sRGB over precomposited highlight.
		dImg, dCards, dBg := renderCards(dark)
		if got := testPixelRGBA8(dImg, 4, 4); testRGBA8MaxDiff(got, [4]uint8{22, 24, 29, 255}) > 1 {
			t.Errorf("dark background RGBA=%v, want {22 24 29 255}", got)
		}
		wantDarkCenterRGBA := [3][4]uint8{
			{35, 38, 45, 255}, // Raised (+2% over #1f2229)
			{40, 43, 50, 255}, // Floating (+4% over #1f2229)
			{44, 47, 54, 255}, // Modal (+6% over #1f2229)
		}
		wantDarkTopEdgeRGBA := [3][4]uint8{
			{53, 56, 62, 255}, // 8% White over Raised
			{61, 64, 70, 255}, // 10% White over Floating
			{70, 72, 78, 255}, // 12% White over Modal
		}
		var centers [3][3]uint8
		for i, c := range dCards {
			centerRGBA := testPixelRGBA8(dImg, int(c.X+c.Width/2), int(c.Y+c.Height/2))
			if testRGBA8MaxDiff(centerRGBA, wantDarkCenterRGBA[i]) > 2 {
				t.Errorf("dark card %d center RGBA=%v, want fixed %v", i, centerRGBA, wantDarkCenterRGBA[i])
			}
			topEdgeRGBA := testPixelRGBA8(dImg, int(c.X+c.Width/2), int(c.Y))
			if testRGBA8MaxDiff(topEdgeRGBA, wantDarkTopEdgeRGBA[i]) > 3 {
				t.Errorf("dark card %d topEdge RGBA=%v, want fixed %v", i, topEdgeRGBA, wantDarkTopEdgeRGBA[i])
			}
			centers[i] = [3]uint8{centerRGBA[0], centerRGBA[1], centerRGBA[2]}
		}
		if !(centers[0][0] < centers[1][0] && centers[1][0] < centers[2][0]) {
			t.Errorf("dark tonal surface centers not strictly ascending: %v", centers)
		}
		dShadowPx := testPixelRGB8(dImg, int(dCards[2].X+dCards[2].Width/2), int(dCards[2].Y+dCards[2].Height+6))
		if int(dBg[0])-int(dShadowPx[0]) < 6 {
			t.Errorf("dark modal shadow pixel=%v barely darker than bg=%v", dShadowPx, dBg)
		}
	})

	t.Run("dark-scrim-dialog-and-high-contrast", func(t *testing.T) {
		dark := DarkTheme()
		// DarkTheme + Scrim(0.35) + Modal card (Dialog simulation)
		v := newView(func(*Cx) Element {
			return Div().ID("root").SizeFull().Background(dark.Background).Child(
				Overlay("scrim").Child(
					Div().ID("dialog").Width(120).Height(80).Elevation(ElevationModal).
						Child(Div().ID("child").Size(20)),
				),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 240, Height: 180, Scale: 1})
		defer h.Close()
		h.Run(func(a *App) { a.SetTheme(dark) })
		noErrors(t, h)
		img := testCaptureScreenshot(t, h)
		var dlgBounds Rect
		h.do(func() { dlgBounds = h.w.presented.byID.get("root/scrim/dialog").bounds })
		scrimRGB := testPixelRGB8(img, 10, 10)
		edgeRGB := testPixelRGB8(img, int(dlgBounds.X+dlgBounds.Width/2), int(dlgBounds.Y))
		if int(edgeRGB[0])-int(scrimRGB[0]) < 35 {
			t.Errorf("dark dialog top highlight over scrim insufficiently separated: edge=%v scrim=%v", edgeRGB, scrimRGB)
		}

		// HighContrast (light & dark): no shadows, no tonal lift, 1 px BorderStrong outline, zero layout shift.
		hc := LightTheme()
		hc.HighContrast = true
		hc.BorderStrong = RGB(0x000000)

		hcV := newView(func(*Cx) Element {
			return Div().Padding(30).Child(
				Div().ID("card").Width(80).Height(60).Padding(10).Elevation(ElevationModal).
					Child(Div().ID("inner").Size(20)),
			)
		})
		hcH := NewHeadless(hcV, HeadlessOptions{Width: 200, Height: 160, Scale: 1})
		defer hcH.Close()
		hcH.Run(func(a *App) { a.SetTheme(hc) })
		noErrors(t, hcH)
		hcImg := testCaptureScreenshot(t, hcH)
		var cardB Rect
		hcH.do(func() { cardB = hcH.w.presented.byID.get("card").bounds })
		if got := testPixelRGBA8(hcImg, int(cardB.X+cardB.Width/2), int(cardB.Y)); testRGBA8MaxDiff(got, [4]uint8{0, 0, 0, 255}) > 2 {
			t.Errorf("HighContrast top edge RGBA=%v, want {0 0 0 255}", got)
		}
		if got := testPixelRGBA8(hcImg, int(cardB.X+cardB.Width/2), int(cardB.Y+cardB.Height/2)); testRGBA8MaxDiff(got, [4]uint8{255, 255, 255, 255}) > 2 {
			t.Errorf("HighContrast center RGBA=%v, want {255 255 255 255}", got)
		}
		if got := testPixelRGBA8(hcImg, int(cardB.X+cardB.Width/2), int(cardB.Y+cardB.Height+5)); testRGBA8MaxDiff(got, [4]uint8{246, 247, 249, 255}) > 1 {
			t.Errorf("HighContrast below RGBA=%v, want clean background {246 247 249 255}", got)
		}

		// Translucent HighContrast outline precomposites against DarkTheme.Surface (RGB(0x1f2229) -> {16 17 21 255}).
		hcTrans := DarkTheme()
		hcTrans.HighContrast = true
		hcTrans.BorderStrong = RGBA(0x000000, 0.5)
		hcTH := NewHeadless(hcV, HeadlessOptions{Width: 200, Height: 160, Scale: 1})
		defer hcTH.Close()
		hcTH.Run(func(a *App) { a.SetTheme(hcTrans) })
		noErrors(t, hcTH)
		hcTImg := testCaptureScreenshot(t, hcTH)
		var cardTB Rect
		hcTH.do(func() { cardTB = hcTH.w.presented.byID.get("card").bounds })
		if got := testPixelRGBA8(hcTImg, int(cardTB.X+cardTB.Width/2), int(cardTB.Y)); testRGBA8MaxDiff(got, [4]uint8{16, 17, 21, 255}) > 3 {
			t.Errorf("translucent HighContrast top edge RGBA=%v, want precomposited {16 17 21 255}", got)
		}
	})

	t.Run("bgfrom-transition-sheet-clear-and-asymmetric-radii", func(t *testing.T) {
		dark := DarkTheme()
		var srcBg Value[Color]
		srcBg.Set(RGB(0x182030))

		v := newView(func(*Cx) Element {
			bgCard := Div().ID("bgfrom").Width(60).Height(50).Elevation(ElevationFloating).BackgroundFrom(&srcBg).Transition(200 * time.Millisecond)
			sheetCard := Div().ID("sheet").Width(60).Height(50).Elevation(ElevationModal).BorderLeftWidth(1).BorderColor(RGB(0xee5544))
			sheetCard.defaults = new(Style).defaultBg(dark.Surface)

			flatCard := Div().ID("flat").Width(60).Height(50).Elevation(ElevationNone)
			flatCard.defaults = new(Style).defaultBg(dark.Surface)

			noShadowCard := Div().ID("noshadow").Width(60).Height(50).Elevation(ElevationModal).Shadow(BoxShadow{})
			asymCard := Div().ID("asym").Width(70).Height(50).Elevation(ElevationModal).
				RadiusTopLeft(18).RadiusTopRight(4).RadiusBottomRight(12).RadiusBottomLeft(0)

			return Div().Padding(24).Column().Gap(20).Child(
				Div().Row().Gap(20).Child(bgCard, sheetCard, flatCard),
				Div().Row().Gap(20).Child(noShadowCard, asymCard),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 360, Height: 240, Scale: 1, ManualClock: true, verifyIncremental: true})
		defer h.Close()
		h.Run(func(a *App) { a.SetTheme(dark) })
		h.Advance(time.Second)
		noErrors(t, h)

		// Trigger BgFrom + Transition and sample mid-frame highlight precomposited over interpolated fill.
		h.do(func() { srcBg.Set(RGB(0x506080)) })
		h.Advance(80 * time.Millisecond)
		noErrors(t, h)

		img := testCaptureScreenshot(t, h)
		var bgB, sheetB, flatB, noShB, asymB Rect
		h.do(func() {
			bgB = h.w.presented.byID.get("bgfrom").bounds
			sheetB = h.w.presented.byID.get("sheet").bounds
			flatB = h.w.presented.byID.get("flat").bounds
			noShB = h.w.presented.byID.get("noshadow").bounds
			asymB = h.w.presented.byID.get("asym").bounds
		})

		// 1. BgFrom + Transition mid-frame center & precomposited 1 px top highlight
		midCenter := testPixelRGB8(img, int(bgB.X+bgB.Width/2), int(bgB.Y+bgB.Height/2))
		midFillColor := RGB(0).WithAlpha(1)
		midFillColor.R = float32(midCenter[0]) / 255.0
		midFillColor.G = float32(midCenter[1]) / 255.0
		midFillColor.B = float32(midCenter[2]) / 255.0
		wantMidTop := testColorToRGB8(blendColorOver(White.WithAlpha(0.10), midFillColor))
		gotMidTop := testPixelRGB8(img, int(bgB.X+bgB.Width/2), int(bgB.Y))
		if testRGB8MaxDiff(gotMidTop, wantMidTop) > 4 {
			t.Errorf("BgFrom+Transition mid highlight=%v, want %v (center=%v)", gotMidTop, wantMidTop, midCenter)
		}

		// 2. Sheet single-edge border: left edge is red border; top & right edges match surface (no highlight).
		sheetCenter := testPixelRGB8(img, int(sheetB.X+sheetB.Width/2), int(sheetB.Y+sheetB.Height/2))
		sheetLeft := testPixelRGB8(img, int(sheetB.X), int(sheetB.Y+sheetB.Height/2))
		sheetTop := testPixelRGB8(img, int(sheetB.X+sheetB.Width/2), int(sheetB.Y))
		if testRGB8MaxDiff(sheetLeft, testColorToRGB8(RGB(0xee5544))) > 3 {
			t.Errorf("sheet left border=%v, want red", sheetLeft)
		}
		if testRGB8MaxDiff(sheetTop, sheetCenter) > 2 {
			t.Errorf("sheet top edge=%v leaked highlight over center=%v", sheetTop, sheetCenter)
		}

		// 3. ElevationNone with defaultBg: flat opaque th.Surface, no highlight, no shadow below.
		flatCenter := testPixelRGB8(img, int(flatB.X+flatB.Width/2), int(flatB.Y+flatB.Height/2))
		flatTop := testPixelRGB8(img, int(flatB.X+flatB.Width/2), int(flatB.Y))
		flatBelow := testPixelRGB8(img, int(flatB.X+flatB.Width/2), int(flatB.Y+flatB.Height+3))
		if testRGB8MaxDiff(flatCenter, testColorToRGB8(dark.Surface)) > 2 {
			t.Errorf("ElevationNone center=%v, want flat dark.Surface=%v", flatCenter, testColorToRGB8(dark.Surface))
		}
		if testRGB8MaxDiff(flatTop, flatCenter) > 2 {
			t.Errorf("ElevationNone top edge=%v unexpectedly differed from center=%v", flatTop, flatCenter)
		}
		if testRGB8MaxDiff(flatBelow, testColorToRGB8(dark.Background)) > 1 {
			t.Errorf("ElevationNone below=%v unexpectedly showed shadow vs bg=%v", flatBelow, testColorToRGB8(dark.Background))
		}

		// 4. Shadow(BoxShadow{}) with ElevationModal: no shadow below, keeps +6% tonal surface & 1 px highlight.
		noShCenter := testPixelRGB8(img, int(noShB.X+noShB.Width/2), int(noShB.Y+noShB.Height/2))
		noShTop := testPixelRGB8(img, int(noShB.X+noShB.Width/2), int(noShB.Y))
		noShBelow := testPixelRGB8(img, int(noShB.X+noShB.Width/2), int(noShB.Y+noShB.Height+4))
		wantModalSurf := testColorToRGB8(tonalLift(dark.Surface, 0.06))
		if testRGB8MaxDiff(noShCenter, wantModalSurf) > 2 {
			t.Errorf("Shadow({}) center=%v, want lifted surface=%v", noShCenter, wantModalSurf)
		}
		if noShTop[0] <= noShCenter[0]+12 {
			t.Errorf("Shadow({}) lost 1 px highlight: top=%v center=%v", noShTop, noShCenter)
		}
		if testRGB8MaxDiff(noShBelow, testColorToRGB8(dark.Background)) > 1 {
			t.Errorf("Shadow({}) below=%v unexpectedly kept shadow vs bg=%v", noShBelow, testColorToRGB8(dark.Background))
		}

		// 5. Asymmetric per-corner radii: large TL corner cuts out (x+1,y+1), square BL corner fills (x+1,y+h-2), top straight highlight present.
		asymCenter := testPixelRGB8(img, int(asymB.X+asymB.Width/2), int(asymB.Y+asymB.Height/2))
		asymTLOuter := testPixelRGB8(img, int(asymB.X+1), int(asymB.Y+1))
		asymBLSquare := testPixelRGB8(img, int(asymB.X+1), int(asymB.Y+asymB.Height-2))
		asymTopMid := testPixelRGB8(img, int(asymB.X+asymB.Width/2), int(asymB.Y))
		if testRGB8MaxDiff(asymTLOuter, asymCenter) < 12 {
			t.Errorf("asymmetric TL rounded corner (1,1) = %v too close to center %v", asymTLOuter, asymCenter)
		}
		if testRGB8MaxDiff(asymBLSquare, asymCenter) > 4 {
			t.Errorf("asymmetric BL square corner (1,h-2) = %v, want center %v", asymBLSquare, asymCenter)
		}
		if asymTopMid[0] <= asymCenter[0]+12 {
			t.Errorf("asymmetric card top highlight=%v not brighter than center=%v", asymTopMid, asymCenter)
		}
	})

	t.Run("zoomed-clip-and-shadow", func(t *testing.T) {
		light := LightTheme()
		v := newView(func(*Cx) Element {
			return Div().ID("root").Padding(20).Child(
				Div().ID("clip").OverflowHidden().Width(180).Height(150).Child(
					Div().ID("zoom").ContentTransform(Transform{Scale: 2}).Padding(10).Child(
						Div().ID("card").Width(50).Height(40).Elevation(ElevationModal),
					),
				),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 260, Height: 220, Scale: 1})
		defer h.Close()
		h.Run(func(a *App) { a.SetTheme(light) })
		noErrors(t, h)
		var clipB, cardB Rect
		h.do(func() {
			clipB = h.w.presented.byID.get("root/clip").bounds
			cardB = h.w.presented.byID.get("root/clip/zoom/card").bounds
			shadows := h.w.presented.scene.Shadows
			if len(shadows) != 1 {
				t.Fatalf("zoomed modal shadows count = %d, want 1", len(shadows))
			}
			sh := shadows[0]
			if sh.Blur != 64 {
				t.Errorf("zoomed modal shadow Blur = %v, want 64", sh.Blur)
			}
			if gotOffsetY := sh.Bounds.Y - cardB.Y*h.w.scale; absDiff(gotOffsetY, 24) > 0.5 {
				t.Errorf("zoomed modal shadow Y offset = %v, want 24", gotOffsetY)
			}
		})
		img := testCaptureScreenshot(t, h)
		if got := testPixelRGBA8(img, int(cardB.X+cardB.Width/2), int(cardB.Y+cardB.Height/2)); testRGBA8MaxDiff(got, [4]uint8{255, 255, 255, 255}) > 2 {
			t.Errorf("zoomed elevated card center RGBA=%v, want {255 255 255 255}", got)
		}
		// Inside zoomed clip below card: scaled 2x Modal shadow noticeably darkens light background.
		inClipShadowY := int(cardB.Y + cardB.Height + 12)
		if float32(inClipShadowY) >= clipB.Y+clipB.Height-2 {
			t.Fatalf("expected shadow sample y=%d strictly inside clip bottom=%v", inClipShadowY, clipB.Y+clipB.Height)
		}
		inClipShadow := testPixelRGBA8(img, int(cardB.X+cardB.Width/2), inClipShadowY)
		if inClipShadow[3] != 255 || inClipShadow[0] >= 235 {
			t.Errorf("zoomed in-clip shadow RGBA=%v, expected darkened shadow (<235) over {246 247 249 255}", inClipShadow)
		}
		// Outside OverflowHidden clip box: scaled shadow footprint must be strictly clipped away.
		outBelow := testPixelRGBA8(img, int(cardB.X+cardB.Width/2), int(clipB.Y+clipB.Height+4))
		if testRGBA8MaxDiff(outBelow, [4]uint8{246, 247, 249, 255}) > 1 {
			t.Errorf("below clip outer RGBA=%v leaked scaled shadow, want clean {246 247 249 255}", outBelow)
		}
		outRight := testPixelRGBA8(img, int(clipB.X+clipB.Width+4), int(cardB.Y+cardB.Height/2))
		if testRGBA8MaxDiff(outRight, [4]uint8{246, 247, 249, 255}) > 1 {
			t.Errorf("right of clip outer RGBA=%v leaked scaled shadow, want clean {246 247 249 255}", outRight)
		}
	})
}

func TestElevationMemoDarkToHighContrast(t *testing.T) {
	dark := DarkTheme()
	hc := DarkTheme()
	hc.HighContrast = true
	hc.Surface = RGB(0x000000)
	hc.BorderStrong = RGB(0xffffff)

	var gap float32 = 10
	v := newView(func(*Cx) Element {
		plain := Div().ID("plain-elev").Width(80).Height(50).Elevation(ElevationRaised)
		trans := Div().ID("trans-elev").Width(80).Height(50).Elevation(ElevationRaised).Transition(200 * time.Millisecond)
		if !memoizable(plain) {
			t.Fatalf("plain non-transition Elevation Div must stay memoizable")
		}
		if memoizable(trans) {
			t.Fatalf("Elevation + Transition Div must be excluded from elemMemo")
		}
		return Div().ID("root").Row().Gap(gap).Child(plain, trans)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 240, Height: 120, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	h.Run(func(a *App) { a.SetTheme(dark) })
	h.Advance(time.Second)
	noErrors(t, h)

	// Sibling/root layout update in DarkTheme reuses plain-elev via elemMemo.
	var reusedBefore int
	h.do(func() { reusedBefore = h.w.reusedElems })
	update(h, v, func() { gap = 12 })
	noErrors(t, h)
	h.do(func() {
		if h.w.reusedElems <= reusedBefore {
			t.Fatalf("plain non-transition Elevation did not reuse elemMemo under DarkTheme (%d -> %d)", reusedBefore, h.w.reusedElems)
		}
		reusedBefore = h.w.reusedElems
	})

	// Switch DarkTheme() -> HighContrast keeping identical textStyle (FontFamily/FontSize unchanged).
	h.Run(func(a *App) { a.SetTheme(hc) })
	noErrors(t, h)
	h.do(func() {
		plainN := h.w.presented.byID.get("root/plain-elev")
		plainQ, ok := findNodeQuad(h.w.presented.scene, plainN.bounds, h.w.scale)
		if !ok {
			t.Fatal("plain-elev quad missing")
		}
		testAssertColorClose(t, "memo plain HighContrast fill", Color{plainQ.Fill.R, plainQ.Fill.G, plainQ.Fill.B, plainQ.Fill.A}, hc.Surface, 1e-4)
		testAssertColorClose(t, "memo plain HighContrast border", Color{plainQ.BorderColor.R, plainQ.BorderColor.G, plainQ.BorderColor.B, plainQ.BorderColor.A}, hc.BorderStrong, 1e-4)
		if len(h.w.presented.scene.Shadows) != 0 {
			t.Fatalf("HighContrast should suppress shadows, got %d", len(h.w.presented.scene.Shadows))
		}
		transN := h.w.presented.byID.get("root/trans-elev")
		transQ, _ := findNodeQuad(h.w.presented.scene, transN.bounds, h.w.scale)
		if transQ.Fill.R <= 0.05 {
			t.Fatalf("trans-elev jumped immediately to black at t=0 instead of starting transition from dark surface: %+v", transQ.Fill)
		}
	})

	// Mid-transition sibling update: plain-elev reuses elemMemo while trans-elev rebuilds cleanly and advances transition.
	h.Advance(100 * time.Millisecond)
	noErrors(t, h)
	h.do(func() { reusedBefore = h.w.reusedElems })
	update(h, v, func() { gap = 14 })
	noErrors(t, h)
	h.do(func() {
		if h.w.reusedElems <= reusedBefore {
			t.Fatalf("plain non-transition Elevation did not reuse elemMemo under HighContrast (%d -> %d)", reusedBefore, h.w.reusedElems)
		}
		transN := h.w.presented.byID.get("root/trans-elev")
		transQ, _ := findNodeQuad(h.w.presented.scene, transN.bounds, h.w.scale)
		wantStart := tonalLift(dark.Surface, 0.02)
		if transQ.Fill.R <= hc.Surface.R+0.01 || transQ.Fill.R >= wantStart.R-0.005 {
			t.Fatalf("trans-elev mid fill R=%v not smoothly between %v and %v", transQ.Fill.R, hc.Surface.R, wantStart.R)
		}
	})

	h.Advance(200 * time.Millisecond)
	noErrors(t, h)
	h.do(func() {
		transN := h.w.presented.byID.get("root/trans-elev")
		transQ, _ := findNodeQuad(h.w.presented.scene, transN.bounds, h.w.scale)
		testAssertColorClose(t, "trans-elev end HighContrast fill", Color{transQ.Fill.R, transQ.Fill.G, transQ.Fill.B, transQ.Fill.A}, hc.Surface, 1e-4)
		testAssertColorClose(t, "trans-elev end HighContrast border", Color{transQ.BorderColor.R, transQ.BorderColor.G, transQ.BorderColor.B, transQ.BorderColor.A}, hc.BorderStrong, 1e-4)
	})
}

func TestElevationShadowOnlyOpacityTransition(t *testing.T) {
	const ms = time.Millisecond
	for _, tc := range []struct {
		name    string
		top     float32
		shadow  *BoxShadow
		delay   time.Duration
		visible bool
	}{
		{"elevated", -42, nil, 0, true},
		{"explicit delayed", -60, &BoxShadow{Offset: Point{Y: 30}, Color: Black}, 20 * ms, true},
		{"cleared", -42, &BoxShadow{}, 0, false},
		{"fully clipped", -120, nil, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			opacity := float32(1)
			v := newView(func(*Cx) Element {
				card := Div().ID("card").Absolute().Top(tc.top).Left(10).Width(60).Height(40).
					Elevation(ElevationFloating).Opacity(opacity).Transition(100 * ms).Delay(tc.delay).Ease(Linear)
				if tc.shadow != nil {
					card.Shadow(*tc.shadow)
				}
				return Div().SizeFull().OverflowHidden().Child(card)
			})
			h := NewHeadless(v, HeadlessOptions{Width: 100, Height: 100, ManualClock: true})
			defer h.Close()
			alpha := func() float32 {
				sc := h.w.presented.scene
				if len(sc.Shadows) == 0 {
					return 0
				}
				a := sc.Shadows[0].Color.A
				for _, layer := range sc.Layers {
					a *= layer.Opacity
				}
				return a
			}
			start := alpha()
			card := presentedNode(h, "card")
			if (start > 0) != tc.visible || !card.bounds.Intersect(h.w.presented.visible(card)).Empty() {
				t.Fatalf("expected a clipped card with shadow visibility %v, alpha=%v", tc.visible, start)
			}
			update(h, v, func() { opacity = 0 })
			if !tc.visible {
				if h.Animating() || !h.w.presented.delayWakeAt.IsZero() {
					t.Fatal("invisible shadow drove a transition")
				}
				return
			}
			if tc.delay > 0 {
				if h.Animating() || h.w.presented.delayWakeAt.IsZero() {
					t.Fatal("expected a single delay wake for the shadow")
				}
				h.Advance(tc.delay)
			}
			if !h.Animating() || alpha() != start {
				t.Fatalf("start alpha=%v, want %v, moving=%v", alpha(), start, h.Animating())
			}
			h.Advance(50 * ms)
			if !h.Animating() || !close01(alpha(), start/2) {
				t.Fatalf("midpoint alpha=%v, want %v, moving=%v", alpha(), start/2, h.Animating())
			}
			h.Advance(50 * ms)
			if h.Animating() || alpha() != 0 {
				t.Fatalf("end alpha=%v, moving=%v", alpha(), h.Animating())
			}
			noErrors(t, h)
		})
	}
}

func TestElevationPlatformBehavior(t *testing.T) {
	// Verify Elevation works cleanly under reduced motion (instant completion on non-macOS / instant mode).
	v := newView(func(*Cx) Element {
		return Div().ID("card").Width(60).Height(40).Elevation(ElevationRaised).Transition(200 * time.Millisecond).
			HoverStyle(func(s *Style) { s.Elevation(ElevationModal) })
	})
	h := NewHeadless(v, HeadlessOptions{Width: 120, Height: 100, verifyIncremental: true})
	defer h.Close()
	setTestMotionMode(h, platform.MotionInstant)
	h.Run(func(a *App) { a.SetTheme(DarkTheme()) })
	noErrors(t, h)
	if err := h.Hover("card"); err != nil {
		t.Fatal(err)
	}
	noErrors(t, h)
	h.do(func() {
		n := h.w.presented.byID.get("card")
		q, _ := findNodeQuad(h.w.presented.scene, n.bounds, h.w.scale)
		testAssertColorClose(t, "instant motion modal fill", Color{q.Fill.R, q.Fill.G, q.Fill.B, q.Fill.A}, tonalLift(DarkTheme().Surface, 0.06), 1e-4)
	})
}

func TestElevationWithThemeRepaintUsesScopedTheme(t *testing.T) {
	dark := DarkTheme()
	v := newView(func(*Cx) Element {
		return Div().ID("root").Padding(10).Child(
			WithTheme(dark, func(*Cx) Element {
				return Div().ID("card").Width(80).Height(40).
					Elevation(ElevationRaised).
					Transition(200*time.Millisecond).
					Border(1, dark.Border).
					HoverStyle(func(s *Style) { s.BorderColor(dark.Accent) })
			}),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 120, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	h.Run(func(a *App) { a.SetTheme(LightTheme()) })
	h.Advance(time.Second)
	noErrors(t, h)

	if err := h.Hover("root/card"); err != nil {
		t.Fatal(err)
	}
	h.Advance(100 * time.Millisecond)
	noErrors(t, h)

	wantFill := tonalLift(dark.Surface, 0.02)
	h.do(func() {
		n := h.w.presented.byID.get("root/card")
		if n == nil {
			t.Fatal("missing scoped elevated card")
		}
		q, ok := findNodeQuad(h.w.presented.scene, n.bounds, h.w.scale)
		if !ok {
			t.Fatal("missing quad for scoped elevated card")
		}
		testAssertColorClose(t, "scoped dark card fill after repaint hover", Color{q.Fill.R, q.Fill.G, q.Fill.B, q.Fill.A}, wantFill, 1e-4)
	})
}
