package dev_test

import (
	"bytes"
	"image"
	"math"
	"testing"

	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/dev"
)

func clamp01(v float32) float32 {
	if math.IsNaN(float64(v)) || v <= 0 {
		return 0
	}
	if v >= 1 {
		return 1
	}
	return v
}

func refTonalLift(base core.ResolvedColor, amount float32) core.ResolvedColor {
	if amount <= 0 || base.A <= 0 {
		return base
	}
	t := clamp01(amount)
	return core.ResolvedColor{
		R: clamp01(base.R + (1-base.R)*t),
		G: clamp01(base.G + (1-base.G)*t),
		B: clamp01(base.B + (1-base.B)*t),
		A: clamp01(base.A),
	}
}

func refBlendColorOver(fg, bg core.ResolvedColor) core.ResolvedColor {
	if fg.A >= 1 {
		return core.ResolvedColor{R: clamp01(fg.R), G: clamp01(fg.G), B: clamp01(fg.B), A: 1}
	}
	if fg.A <= 0 {
		return bg
	}
	a := float64(clamp01(fg.A))
	ba := float64(clamp01(bg.A))
	outA := a + ba*(1-a)
	if outA <= 0 {
		return core.ResolvedColor{}
	}
	return core.ResolvedColor{
		R: clamp01(float32((float64(clamp01(fg.R))*a + float64(clamp01(bg.R))*ba*(1-a)) / outA)),
		G: clamp01(float32((float64(clamp01(fg.G))*a + float64(clamp01(bg.G))*ba*(1-a)) / outA)),
		B: clamp01(float32((float64(clamp01(fg.B))*a + float64(clamp01(bg.B))*ba*(1-a)) / outA)),
		A: clamp01(float32(outA)),
	}
}

func elevResolvedToPremulRGBA(c core.ResolvedColor) [4]uint8 {
	a := clamp01(c.A)
	return [4]uint8{
		uint8(math.Round(float64(clamp01(c.R)*a) * 255)),
		uint8(math.Round(float64(clamp01(c.G)*a) * 255)),
		uint8(math.Round(float64(clamp01(c.B)*a) * 255)),
		uint8(math.Round(float64(a) * 255)),
	}
}

func elevRGBADiffMax(a, b [4]uint8) int {
	m := 0
	for i := range 4 {
		d := int(a[i]) - int(b[i])
		if d < 0 {
			d = -d
		}
		if d > m {
			m = d
		}
	}
	return m
}

func elevPixelAt(img *image.RGBA, x, y int) [4]uint8 {
	off := img.PixOffset(x, y)
	return [4]uint8{img.Pix[off], img.Pix[off+1], img.Pix[off+2], img.Pix[off+3]}
}

func screenshotWithTheme(t *testing.T, th *core.Theme, root core.Element, w, h float32) *image.RGBA {
	t.Helper()
	app := core.NewApp()
	app.SetTheme(th)
	hd := dev.NewHeadlessApp(app, dev.WithRoot(root), dev.WithSize(w, h), dev.WithScale(1))
	defer hd.Close()
	img, err := hd.Screenshot()
	if err != nil {
		t.Fatalf("Headless.Screenshot: %v", err)
	}
	return img
}

// TestElevationHighContrastBordersTransparentAndSheetScreenshotPixels preserves all
// raster pixel assertions migrated out of core/elevation_test.go per ADR-128 Q3.
func TestElevationHighContrastBordersTransparentAndSheetScreenshotPixels(t *testing.T) {
	t.Parallel()

	cardStyle := core.NewStyle().Absolute().Left(40).Top(30).Width(80).Height(50).Elevation(core.ElevationModal).Build()
	buildCard := func() core.Element {
		return core.Div().Style(core.NewStyle().Width(200).Height(140).Build()).Child(
			core.Div().ID("card").Style(cardStyle),
		)
	}

	// 1. Dark Modal: tonalLift surface + precomposited 1px highlight + darkened shadow below card.
	dark := core.DarkTheme()
	imgDark := screenshotWithTheme(t, dark, buildCard(), 200, 140)
	wantSurf := refTonalLift(dark.Surface.Resolve(dark), 0.06)
	wantEdge := refBlendColorOver(core.ResolvedColor{R: 1, G: 1, B: 1, A: 0.12}, wantSurf)
	centerPx := elevPixelAt(imgDark, 80, 55)
	edgePx := elevPixelAt(imgDark, 40, 55)
	shadowPx := elevPixelAt(imgDark, 80, 92) // below bottom edge (y=80), inside dark Modal shadow
	darkBgPx := elevResolvedToPremulRGBA(dark.Background.Resolve(dark))
	if d := elevRGBADiffMax(centerPx, elevResolvedToPremulRGBA(wantSurf)); d > 2 {
		t.Fatalf("dark Modal center pixel = %v, want ~%v", centerPx, elevResolvedToPremulRGBA(wantSurf))
	}
	if d := elevRGBADiffMax(edgePx, elevResolvedToPremulRGBA(wantEdge)); d > 2 {
		t.Fatalf("dark Modal 1px highlight edge pixel = %v, want ~%v", edgePx, elevResolvedToPremulRGBA(wantEdge))
	}
	if shadowPx[0] >= darkBgPx[0] || shadowPx[1] >= darkBgPx[1] || shadowPx[2] >= darkBgPx[2] {
		t.Fatalf("expected darkened shadow pixel below dark Modal card: got %v vs bg %v", shadowPx, darkBgPx)
	}

	// 2. HighContrast: opaque BorderStrong edge and pure background outside (zero shadow).
	hc := core.LightTheme()
	hc.HighContrast = true
	hc.BorderStrong = core.RGB(0xff0000)
	imgHC := screenshotWithTheme(t, hc, buildCard(), 200, 140)
	if d := elevRGBADiffMax(elevPixelAt(imgHC, 40, 55), elevResolvedToPremulRGBA(core.RGB(0xff0000).Resolve(nil))); d > 2 {
		t.Fatalf("HC edge pixel = %v, want opaque red BorderStrong", elevPixelAt(imgHC, 40, 55))
	}
	hcBgPx := elevResolvedToPremulRGBA(hc.Background.Resolve(hc))
	if d := elevRGBADiffMax(elevPixelAt(imgHC, 80, 92), hcBgPx); d > 1 {
		t.Fatalf("HC outside pixel = %v, want pure background %v (zero shadow)", elevPixelAt(imgHC, 80, 92), hcBgPx)
	}

	// 3. HighContrast translucent fallback border precomposites over surface.
	hcBothSemi := core.LightTheme()
	hcBothSemi.HighContrast = true
	hcBothSemi.BorderStrong = core.RGBA(0x112233, 0.5)
	hcBothSemi.Border = core.RGBA(0x445566, 0.4)
	imgHCSemi := screenshotWithTheme(t, hcBothSemi, buildCard(), 200, 140)
	wantSemiEdge := refBlendColorOver(hcBothSemi.BorderStrong.Resolve(hcBothSemi), hcBothSemi.Surface.Resolve(hcBothSemi))
	if d := elevRGBADiffMax(elevPixelAt(imgHCSemi, 40, 55), elevResolvedToPremulRGBA(wantSemiEdge)); d > 2 {
		t.Fatalf("HC translucent edge pixel = %v, want precomposited ~%v", elevPixelAt(imgHCSemi, 40, 55), elevResolvedToPremulRGBA(wantSemiEdge))
	}

	// 4. Background(Transparent).Elevation(Floating) must not early-return; emits 1px inner border.
	transCard := core.Div().Style(core.NewStyle().Width(120).Height(120).Build()).Child(
		core.Div().Style(core.NewStyle().Absolute().Left(20).Top(20).Width(60).Height(40).
			Background(core.Transparent).Elevation(core.ElevationFloating).Build()),
	)
	imgTransHC := screenshotWithTheme(t, hc, transCard, 120, 120)
	if d := elevRGBADiffMax(elevPixelAt(imgTransHC, 20, 40), elevResolvedToPremulRGBA(core.RGB(0xff0000).Resolve(nil))); d > 2 {
		t.Fatalf("transparent background + HC elevation edge was dropped (early-return bug): got %v want red", elevPixelAt(imgTransHC, 20, 40))
	}
	if d := elevRGBADiffMax(elevPixelAt(imgTransHC, 50, 40), hcBgPx); d > 1 {
		t.Fatalf("transparent background interior should expose window bg %v, got %v", hcBgPx, elevPixelAt(imgTransHC, 50, 40))
	}

	// 5. Single-edge Sheet border suppresses derived inner border; BorderWidth(0) & transparent border do NOT.
	sheetRoot := core.Div().Style(core.NewStyle().Width(160).Height(120).Build()).Child(
		core.Div().Style(core.NewStyle().Absolute().Left(20).Top(20).Width(80).Height(50).
			BorderLeftWidth(1).BorderColor(core.RGB(0x00ff00)).Elevation(core.ElevationModal).Build()),
	)
	imgSheet := screenshotWithTheme(t, dark, sheetRoot, 160, 120)
	if d := elevRGBADiffMax(elevPixelAt(imgSheet, 20, 45), elevResolvedToPremulRGBA(core.RGB(0x00ff00).Resolve(nil))); d > 2 {
		t.Fatalf("Sheet left edge pixel = %v, want green", elevPixelAt(imgSheet, 20, 45))
	}
	if d := elevRGBADiffMax(elevPixelAt(imgSheet, 99, 45), elevResolvedToPremulRGBA(wantSurf)); d > 2 {
		t.Fatalf("Sheet right edge must suppress inner border and match surface %v, got %v",
			elevResolvedToPremulRGBA(wantSurf), elevPixelAt(imgSheet, 99, 45))
	}

	for _, tc := range []struct {
		name  string
		style core.Style
	}{
		{"BorderWidthZero", core.NewStyle().Absolute().Left(20).Top(20).Width(60).Height(40).BorderWidth(0).BorderColor(core.RGB(0x00ff00)).Elevation(core.ElevationModal).Build()},
		{"TransparentBorder", core.NewStyle().Absolute().Left(20).Top(20).Width(60).Height(40).Border(1, core.Transparent).Elevation(core.ElevationModal).Build()},
	} {
		img := screenshotWithTheme(t, dark, core.Div().Style(core.NewStyle().Width(120).Height(100).Build()).Child(core.Div().Style(tc.style)), 120, 100)
		if d := elevRGBADiffMax(elevPixelAt(img, 20, 40), elevResolvedToPremulRGBA(wantEdge)); d > 2 {
			t.Fatalf("%s must NOT suppress derived inner border: got %v want ~%v", tc.name, elevPixelAt(img, 20, 40), elevResolvedToPremulRGBA(wantEdge))
		}
	}
}

// TestElevationPrivateShadowRedactedPixels verifies that Elevation-derived shadows
// on a Private node emit a private shadow mask and redact cleanly to opaque black.
func TestElevationPrivateShadowRedactedPixels(t *testing.T) {
	t.Parallel()

	buildPrivateElevated := func(label string, fill core.Color) *dev.Headless {
		app := core.NewApp()
		app.SetTheme(core.DarkTheme())
		root := core.Div().Style(core.NewStyle().Width(260).Height(220).Background(core.RGB(0xffffff)).Build()).Child(
			core.Div().Private().Style(core.NewStyle().
				Absolute().Left(80).Top(70).Width(80).Height(50).
				Background(fill).
				Elevation(core.ElevationModal).
				Build()).Child(
				core.Text(label).Style(core.NewStyle().TextColor(core.RGB(0xff0000)).Build()),
			),
		)
		return dev.NewHeadlessApp(app, dev.WithRoot(root), dev.WithSize(260, 220), dev.WithScale(1))
	}

	h1 := buildPrivateElevated("SECRET-A", core.RGB(0x224466))
	defer h1.Close()
	h2 := buildPrivateElevated("SECRET-B", core.RGB(0x664422))
	defer h2.Close()

	red1, err := h1.ScreenshotRedacted()
	if err != nil {
		t.Fatalf("h1.ScreenshotRedacted: %v", err)
	}
	red2, err := h2.ScreenshotRedacted()
	if err != nil {
		t.Fatalf("h2.ScreenshotRedacted: %v", err)
	}
	if !bytes.Equal(red1.Pix, red2.Pix) {
		t.Fatal("redacted Private Elevation screenshots differ across distinct secrets")
	}
	// Card interior (120,95) and Elevation-derived shadow below card (120,132) must both be opaque black.
	wantBlack := [4]uint8{0, 0, 0, 255}
	if got := elevPixelAt(red1, 120, 95); got != wantBlack {
		t.Fatalf("redacted Private Elevation interior (120,95) = %v, want black", got)
	}
	if got := elevPixelAt(red1, 120, 132); got != wantBlack {
		t.Fatalf("redacted Private Elevation shadow (120,132) = %v, want black", got)
	}
	// Far background (5,5) lies outside dark Modal 3*sigma=54px shadow extent (left>=26, top>=28) and remains white.
	if got := elevPixelAt(red1, 5, 5); got != ([4]uint8{255, 255, 255, 255}) {
		t.Fatalf("far background (5,5) = %v, want white", got)
	}

	// Background(Transparent).Elevation(Floating) on a Private node also emits inner border + shadow masks.
	buildPrivateTransElevated := func(label string) *dev.Headless {
		app := core.NewApp()
		app.SetTheme(core.DarkTheme())
		root := core.Div().Style(core.NewStyle().Width(200).Height(180).Background(core.RGB(0xffffff)).Build()).Child(
			core.Div().Private().Style(core.NewStyle().
				Absolute().Left(60).Top(50).Width(80).Height(50).
				Background(core.Transparent).
				Elevation(core.ElevationFloating).
				Build()).Child(
				core.Text(label).Style(core.NewStyle().TextColor(core.RGB(0xff0000)).Build()),
			),
		)
		return dev.NewHeadlessApp(app, dev.WithRoot(root), dev.WithSize(200, 180), dev.WithScale(1))
	}
	ht1 := buildPrivateTransElevated("TRANS-SECRET-1")
	defer ht1.Close()
	ht2 := buildPrivateTransElevated("TRANS-SECRET-2")
	defer ht2.Close()
	rt1, err := ht1.ScreenshotRedacted()
	if err != nil {
		t.Fatalf("ht1.ScreenshotRedacted: %v", err)
	}
	rt2, err := ht2.ScreenshotRedacted()
	if err != nil {
		t.Fatalf("ht2.ScreenshotRedacted: %v", err)
	}
	if !bytes.Equal(rt1.Pix, rt2.Pix) {
		t.Fatal("redacted Private Transparent Elevation screenshots differ across distinct secrets")
	}
	// Card box (100,75) and Floating shadow below card (100,108) must be opaque black; far corner (5,5) stays white.
	if got := elevPixelAt(rt1, 100, 75); got != wantBlack {
		t.Fatalf("redacted Private Transparent Elevation box (100,75) = %v, want black", got)
	}
	if got := elevPixelAt(rt1, 100, 108); got != wantBlack {
		t.Fatalf("redacted Private Transparent Elevation shadow (100,108) = %v, want black", got)
	}
	if got := elevPixelAt(rt1, 5, 5); got != ([4]uint8{255, 255, 255, 255}) {
		t.Fatalf("redacted Private Transparent Elevation far background (5,5) = %v, want white", got)
	}
}
