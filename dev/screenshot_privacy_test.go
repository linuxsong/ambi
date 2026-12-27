package dev_test

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"math"
	"testing"

	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/dev"
)

func decodePNG(t *testing.T, img *image.RGBA) *image.RGBA {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("png.Encode: %v", err)
	}
	dec, err := png.Decode(&buf)
	if err != nil {
		t.Fatalf("png.Decode: %v", err)
	}
	b := dec.Bounds()
	out := image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			out.Set(x-b.Min.X, y-b.Min.Y, dec.At(x, y))
		}
	}
	return out
}

func assertColorNear(t *testing.T, img *image.RGBA, x, y int, want color.RGBA, tol uint8) {
	t.Helper()
	got := img.RGBAAt(x, y)
	d := func(a, b uint8) uint8 {
		if a > b {
			return a - b
		}
		return b - a
	}
	if d(got.R, want.R) > tol || d(got.G, want.G) > tol || d(got.B, want.B) > tol || d(got.A, want.A) > tol {
		t.Fatalf("pixel(%d,%d) = %+v, want %+v (tol %d)", x, y, got, want, tol)
	}
}

func hasNonBgPixelsInRect(img *image.RGBA, r image.Rectangle, bg color.RGBA, tol uint8) bool {
	d := func(a, b uint8) uint8 {
		if a > b {
			return a - b
		}
		return b - a
	}
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			p := img.RGBAAt(x, y)
			if d(p.R, bg.R) > tol || d(p.G, bg.G) > tol || d(p.B, bg.B) > tol {
				return true
			}
		}
	}
	return false
}

func TestHeadlessScreenshotNormalAndPNGCodec(t *testing.T) {
	canvasDraws := 0
	root := core.Div().Style(core.NewStyle().SizeFull().Background(core.RGB(0xf0f0f0)).Padding(8).Build()).Child(
		core.Column(
			core.Div().Style(core.NewStyle().Width(60).Height(24).Background(core.RGB(0x2266cc)).Build()),
			core.Text("Hello ambi").Style(core.NewStyle().TextColor(core.RGB(0x111111)).FontSize(16).Build()),
			core.Canvas(func(p *core.Painter) {
				canvasDraws++
				p.FillRect(0, 0, 50, 20, core.RGB(0x22aa44))
			}).Style(core.NewStyle().Width(50).Height(20).Build()),
		).Style(core.NewStyle().Gap(6).Build()),
	)

	h := dev.NewHeadless(root, dev.WithSize(160, 120), dev.WithScale(2), dev.WithVerifyIncremental(true))
	defer h.Close()

	drawsBefore := canvasDraws
	img, err := h.Screenshot()
	if err != nil {
		t.Fatalf("Screenshot: %v", err)
	}
	if canvasDraws != drawsBefore {
		t.Fatalf("Screenshot re-invoked Canvas callback: before=%d after=%d", drawsBefore, canvasDraws)
	}
	if img.Bounds().Dx() != 320 || img.Bounds().Dy() != 240 {
		t.Fatalf("HiDPI 2x screenshot size = %v, want 320x240", img.Bounds())
	}
	pngImg := decodePNG(t, img)
	// Backdrop pixel.
	assertColorNear(t, pngImg, 2, 2, color.RGBA{0xf0, 0xf0, 0xf0, 255}, 1)
	// Blue div at (8..68, 8..32) logical -> (16..136, 16..64) physical.
	assertColorNear(t, pngImg, 40, 36, color.RGBA{0x22, 0x66, 0xcc, 255}, 2)
	// Text glyph ink must be visible below the blue div.
	if !hasNonBgPixelsInRect(pngImg, image.Rect(16, 70, 260, 120), color.RGBA{0xf0, 0xf0, 0xf0, 255}, 10) {
		t.Fatal("expected visible rendered text glyph ink")
	}
	// Green canvas at bottom.
	if !hasNonBgPixelsInRect(pngImg, image.Rect(16, 120, 140, 220), color.RGBA{0xf0, 0xf0, 0xf0, 255}, 10) {
		t.Fatal("expected visible Canvas pixels")
	}
}

func TestHeadlessScreenshotPrivacyTextImageCanvasAndOverflow(t *testing.T) {
	publicCanvasDraws := 0
	buildScene := func(secret string) *dev.Headless {
		ed := core.NewTextFieldState(secret)
		root := core.Div().Style(core.NewStyle().SizeFull().Background(core.RGB(0xffffff)).Padding(6).Build()).Child(
			core.Column(
				// Transparent large Private container holding small secret text: blank area must stay white.
				core.Div().Private().Style(core.NewStyle().Width(220).Height(32).Build()).Child(
					core.Text(secret).Style(core.NewStyle().Width(90).TextColor(core.RGB(0xff0000)).Underline(core.UnderlineSolid).Build()),
				),
				// Private box with shadow and focus ring.
				core.Div().Private().Focusable(true).ID("priv-box").Style(core.NewStyle().
					Width(60).Height(22).
					Background(core.RGB(0xdd2222)).
					Shadow(core.BoxShadow{Blur: 4, Spread: 2, Color: core.RGBA(0xff0000, 0.9)}).
					Build()),
				// Private EditableText.
				core.EditableText(core.EditableTextSpec{State: ed}).Private().Style(core.NewStyle().
					Width(120).Height(24).TextColor(core.RGB(0xff0000)).Build()),
				// Private Canvas + Public Canvas side-by-side.
				core.Row(
					core.Canvas(func(p *core.Painter) {
						p.FillRect(0, 0, 40, 20, core.RGB(0xff0000))
					}).Private().Style(core.NewStyle().Width(40).Height(20).Build()),
					core.Canvas(func(p *core.Painter) {
						publicCanvasDraws++
						p.FillRect(0, 0, 40, 20, core.RGB(0x00aa22))
					}).Style(core.NewStyle().Width(40).Height(20).Build()),
				).Style(core.NewStyle().Gap(12).Build()),
				// Transparent host Func wrapping Private text.
				core.Func(func(*core.Cx) core.Element {
					return core.Text(secret).Private().Style(core.NewStyle().Width(90).TextColor(core.RGB(0xff00ff)).Build())
				}),
			).Style(core.NewStyle().Gap(8).Build()),
		)
		h := dev.NewHeadless(root, dev.WithSize(260, 220), dev.WithScale(1), dev.WithVerifyIncremental(true))
		return h
	}

	h1 := buildScene("SECRET-AAA-111")
	defer h1.Close()
	h1.Press(core.KeyTab)
	h1.Frame()

	h2 := buildScene("SECRET-ZZZ-999")
	defer h2.Close()
	h2.Press(core.KeyTab)
	h2.Frame()

	drawsBefore := publicCanvasDraws
	red1, err := h1.ScreenshotRedacted()
	if err != nil {
		t.Fatalf("h1.ScreenshotRedacted: %v", err)
	}
	red2, err := h2.ScreenshotRedacted()
	if err != nil {
		t.Fatalf("h2.ScreenshotRedacted: %v", err)
	}
	// Normal Screenshot after ScreenshotRedacted restores plaintext pixels and still invokes 0 Canvas callbacks.
	plain1, err := h1.Screenshot()
	if err != nil {
		t.Fatalf("h1.Screenshot: %v", err)
	}
	if publicCanvasDraws != drawsBefore {
		t.Fatalf("Screenshot/ScreenshotRedacted re-ran public Canvas: before=%d after=%d", drawsBefore, publicCanvasDraws)
	}

	pngRed1 := decodePNG(t, red1)
	pngRed2 := decodePNG(t, red2)
	pngPlain1 := decodePNG(t, plain1)

	// 1. Two distinct same-width secrets produce byte-identical redacted PNGs (0-bit leak).
	if !bytes.Equal(pngRed1.Pix, pngRed2.Pix) {
		t.Fatal("redacted PNGs differed between two distinct secret texts")
	}
	// 2. No red/magenta secret color pixels leak anywhere in pngRed1 (only white, black, or green public canvas).
	for y := range pngRed1.Bounds().Dy() {
		for x := range pngRed1.Bounds().Dx() {
			p := pngRed1.RGBAAt(x, y)
			if int(p.R) > int(p.G)+20 || int(p.B) > int(p.G)+20 {
				t.Fatalf("secret chromatic pixel leaked at (%d,%d): %+v", x, y, p)
			}
		}
	}
	// 3. Transparent large Private container blank area (x=200, y=14) must stay pure white (not blacked out).
	assertColorNear(t, pngRed1, 200, 14, color.RGBA{255, 255, 255, 255}, 0)
	// 4. Plaintext Screenshot still renders red secret box pixels.
	if bytes.Equal(pngPlain1.Pix, pngRed1.Pix) {
		t.Fatal("plain Screenshot unexpectedly identical to ScreenshotRedacted")
	}
}

func TestHeadlessScreenshotPrivacyRoundedAndInsetClip(t *testing.T) {
	root := core.Div().Style(core.NewStyle().SizeFull().Background(core.RGB(0xffffff)).Padding(10).Build()).Child(
		// Rounded container with border (triggers PushInsetClip) + OverflowHidden wrapping overflowing Private content.
		core.Div().Style(core.NewStyle().
			Width(120).Height(120).
			Background(core.RGB(0xeeeeee)).
			Border(4, core.RGB(0x336699)).
			Radius(28).
			OverflowHidden().
			Build()).Child(
			core.Div().Private().Style(core.NewStyle().Width(200).Height(200).Background(core.RGB(0xff0000)).Build()).Child(
				core.Text("OVERFLOWING-LONG-SECRET-TEXT").Style(core.NewStyle().TextColor(core.RGB(0xff00ff)).Build()),
			),
		),
	)

	h := dev.NewHeadless(root, dev.WithSize(160, 160), dev.WithScale(1), dev.WithVerifyIncremental(true))
	defer h.Close()

	red, err := h.ScreenshotRedacted()
	if err != nil {
		t.Fatalf("ScreenshotRedacted: %v", err)
	}
	pngImg := decodePNG(t, red)
	// Center interior of clipped rounded container is solid black.
	assertColorNear(t, pngImg, 70, 70, color.RGBA{0, 0, 0, 255}, 0)
	// Outer 4 corners of container bounding box (10..130, 10..130) must remain white (no square black bleed).
	for _, pt := range [][2]int{{12, 12}, {127, 12}, {12, 127}, {127, 127}} {
		assertColorNear(t, pngImg, pt[0], pt[1], color.RGBA{255, 255, 255, 255}, 1)
	}
	// Overflow region outside right edge (145, 70) must remain white.
	assertColorNear(t, pngImg, 145, 70, color.RGBA{255, 255, 255, 255}, 0)
}

func TestHeadlessScreenshotPrivacyLayerOpacityAndSelfOpacity(t *testing.T) {
	buildRoot := func(secretRGB uint32) core.Element {
		return core.Div().Style(core.NewStyle().SizeFull().Background(core.RGB(0xffffff)).Padding(10).Build()).Child(
			core.Row(
				// 1. Self-translucent Private node: Opacity(0.4) must still redact to solid black (0,0,0,255).
				core.Div().Private().Style(core.NewStyle().
					Width(44).Height(44).
					Background(core.RGB(secretRGB)).
					Opacity(0.4).
					Build()),
				// 2. Non-private translucent ancestor (Opacity 0.5) wrapping Private node:
				// secret pixels omitted (0-bit leak), black composited at 0.5 over white -> (~128,128,128,255).
				core.Div().Style(core.NewStyle().
					Width(44).Height(44).
					Opacity(0.5).
					Build()).Child(
					core.Div().Private().Style(core.NewStyle().
						Width(44).Height(44).
						Background(core.RGB(secretRGB)).
						Build()),
				),
				// 3. Rotated & scaled ancestor layer wrapping Private node.
				core.Div().Style(core.NewStyle().
					Width(44).Height(44).
					RotationEffect(float32(math.Pi/6)).
					ScaleEffect(1.1).
					Build()).Child(
					core.Div().Private().Style(core.NewStyle().
						Width(44).Height(44).
						Background(core.RGB(secretRGB)).
						Build()),
				),
			).Style(core.NewStyle().Gap(16).Build()),
		)
	}

	h1 := dev.NewHeadless(buildRoot(0xff0000), dev.WithSize(220, 90), dev.WithScale(1), dev.WithVerifyIncremental(true))
	defer h1.Close()
	h2 := dev.NewHeadless(buildRoot(0x00ff88), dev.WithSize(220, 90), dev.WithScale(1), dev.WithVerifyIncremental(true))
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
		t.Fatal("redacted pixels differed between two secret colors under opacity/rotation layers")
	}
	pngImg := decodePNG(t, red1)
	// Self-opacity Private box center (10+22, 10+22) = (32, 32) -> solid black.
	assertColorNear(t, pngImg, 32, 32, color.RGBA{0, 0, 0, 255}, 0)
	// Ancestor Opacity(0.5) Private box center (10+44+16+22, 32) = (92, 32) -> 50% black over white (~128).
	assertColorNear(t, pngImg, 92, 32, color.RGBA{128, 128, 128, 255}, 2)
	// Rotated Private box center (10+44+16+44+16+22, 32) = (152, 32) -> solid black.
	assertColorNear(t, pngImg, 152, 32, color.RGBA{0, 0, 0, 255}, 0)
}

func TestHeadlessScreenshotPrivacySiblingZOrderAndOverlay(t *testing.T) {
	root := core.Div().Style(core.NewStyle().SizeFull().Background(core.RGB(0xffffff)).Build()).Children(
		core.Div().Style(core.NewStyle().Width(140).Height(120).Opacity(0.5).Build()).Children(
			// Bottom public blue.
			core.Div().Style(core.NewStyle().Absolute().Inset(0).Background(core.RGB(0x0000ff)).Build()),
			// Middle private red.
			core.Div().Private().Style(core.NewStyle().Absolute().Inset(20).Background(core.RGB(0xff0000)).Build()),
			// Top public green badge inside the same parent layer.
			core.Div().Style(core.NewStyle().Absolute().Inset(40).Background(core.RGB(0x00ff00)).Build()),
		),
		// Non-private Overlay floating above the private area at (24, 24) in pure yellow.
		core.Overlay(core.OverlaySpec{
			Position: &core.Point{X: 24, Y: 24},
			Content: func(*core.Cx) core.Element {
				return core.Div().Style(core.NewStyle().Width(12).Height(12).Background(core.RGB(0xffff00)).Build())
			},
		}),
		// Private container hosting a child Overlay: overlay inherits Private and redacts to black.
		core.Div().Private().Style(core.NewStyle().Width(10).Height(10).Build()).Child(
			core.Overlay(core.OverlaySpec{
				Position: &core.Point{X: 150, Y: 20},
				Content: func(*core.Cx) core.Element {
					return core.Div().Style(core.NewStyle().Width(30).Height(30).Background(core.RGB(0xff00aa)).Build())
				},
			}),
		),
	)

	h := dev.NewHeadless(root, dev.WithSize(200, 140), dev.WithScale(1), dev.WithVerifyIncremental(true))
	defer h.Close()

	red, err := h.ScreenshotRedacted()
	if err != nil {
		t.Fatalf("ScreenshotRedacted: %v", err)
	}
	pngImg := decodePNG(t, red)
	// Bottom blue at (10,10) under Opacity(0.5) over white -> (~128,128,255).
	assertColorNear(t, pngImg, 10, 10, color.RGBA{128, 128, 255, 255}, 2)
	// Middle private mask at (105, 30) under Opacity(0.5) over white -> (~128,128,128).
	assertColorNear(t, pngImg, 105, 30, color.RGBA{128, 128, 128, 255}, 2)
	// Top green badge at (60, 60) above private mask under Opacity(0.5) over white -> (~128,255,128).
	assertColorNear(t, pngImg, 60, 60, color.RGBA{128, 255, 128, 255}, 2)
	// Non-private Overlay at (30, 30) sits on top unredacted in yellow.
	assertColorNear(t, pngImg, 30, 30, color.RGBA{255, 255, 0, 255}, 1)
	// Private-hosted Overlay at (165, 35) inherits Private and redacts to solid black.
	assertColorNear(t, pngImg, 165, 35, color.RGBA{0, 0, 0, 255}, 0)
}

func TestHeadlessScreenshotSharedAppMultiWindowAndErrors(t *testing.T) {
	app := core.NewApp()
	h1 := dev.NewHeadlessApp(app,
		dev.WithRoot(core.Div().Style(core.NewStyle().SizeFull().Background(core.RGB(0x11aa22)).Build())),
		dev.WithSize(80, 60),
	)
	img1, err := h1.Screenshot()
	if err != nil {
		t.Fatalf("h1.Screenshot: %v", err)
	}
	assertColorNear(t, decodePNG(t, img1), 10, 10, color.RGBA{0x11, 0xaa, 0x22, 255}, 1)

	// Creating second window on shared App must NOT break h1 and must render independently.
	h2 := dev.NewHeadlessApp(app,
		dev.WithRoot(core.Div().Style(core.NewStyle().SizeFull().Background(core.RGB(0x2244dd)).Build())),
		dev.WithSize(80, 60),
	)
	img2, err := h2.Screenshot()
	if err != nil {
		t.Fatalf("h2.Screenshot: %v", err)
	}
	assertColorNear(t, decodePNG(t, img2), 10, 10, color.RGBA{0x22, 0x44, 0xdd, 255}, 1)

	// Closing h1 releases only h1; h1 errors post-close while h2 continues working.
	h1.Close()
	if _, err := h1.Screenshot(); err == nil {
		t.Fatal("expected error calling Screenshot on closed h1")
	}
	if _, err := h1.ScreenshotRedacted(); err == nil {
		t.Fatal("expected error calling ScreenshotRedacted on closed h1")
	}
	img2After, err := h2.ScreenshotRedacted()
	if err != nil {
		t.Fatalf("h2.ScreenshotRedacted after h1.Close: %v", err)
	}
	assertColorNear(t, decodePNG(t, img2After), 10, 10, color.RGBA{0x22, 0x44, 0xdd, 255}, 1)

	h2.Close()
	if _, err := h2.Screenshot(); err == nil {
		t.Fatal("expected error calling Screenshot on closed h2")
	}
}
