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

func hasSolidBlackInRect(img *image.RGBA, r image.Rectangle) bool {
	r = r.Intersect(img.Bounds())
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			if img.RGBAAt(x, y) == (color.RGBA{0, 0, 0, 255}) {
				return true
			}
		}
	}
	return false
}

func assertHasSolidBlackInRect(t *testing.T, img *image.RGBA, r image.Rectangle, label string) {
	t.Helper()
	if !hasSolidBlackInRect(img, r) {
		t.Fatalf("%s: expected solid black RGBA(0,0,0,255) pixel inside %v, found none", label, r)
	}
}

func toImgRect(r core.Rect) image.Rectangle {
	return image.Rect(int(math.Floor(float64(r.X))), int(math.Floor(float64(r.Y))), int(math.Ceil(float64(r.X+r.Width))), int(math.Ceil(float64(r.Y+r.Height))))
}

func TestHeadlessScreenshotPrivacyTextImageCanvasAndOverflow(t *testing.T) {
	publicCanvasDraws := 0
	buildScene := func(secret string) *dev.Headless {
		ed := core.NewTextFieldState(secret)
		root := core.Div().Style(core.NewStyle().SizeFull().Background(core.RGB(0xffffff)).Padding(6).Build()).Child(
			core.Column(
				// Transparent large Private container holding small secret text: blank area must stay white.
				core.Div().Private().Style(core.NewStyle().Width(220).Height(26).Build()).Child(
					core.Text(secret).ID("priv-text").Style(core.NewStyle().Width(110).TextColor(core.RGB(0xff0000)).Underline(core.UnderlineSolid).Build()),
				),
				// Narrow unclipped Private Text (single unbreakable monospace token, no MaxLines truncation)
				// whose glyphs genuinely overflow n.bounds horizontally to the right with identical line width
				// across equal-length secrets.
				core.Text("OVERFLOW"+secret+"TAIL").Private().ID("priv-overflow").Style(core.NewStyle().
					Width(28).FontFamily(core.FontFamilies(core.FontMonospace)).TextColor(core.RGB(0xff0000)).Build()),
				// Private box with shadow and focus ring.
				core.Div().Private().Focusable(true).ID("priv-box").Style(core.NewStyle().
					Width(60).Height(22).
					Background(core.RGB(0xdd2222)).
					Shadow(core.BoxShadow{Blur: 4, Spread: 2, Color: core.RGBA(0xff0000, 0.9)}).
					Build()),
				// Private EditableText.
				core.EditableText(core.EditableTextSpec{State: ed}).Private().ID("priv-edit").Style(core.NewStyle().
					Width(120).Height(24).TextColor(core.RGB(0xff0000)).Build()),
				// Private Canvas + Public Canvas side-by-side.
				core.Row(
					core.Canvas(func(p *core.Painter) {
						p.FillRect(0, 0, 40, 20, core.RGB(0xff0000))
					}).Private().ID("priv-canvas").Style(core.NewStyle().Width(40).Height(20).Build()),
					core.Canvas(func(p *core.Painter) {
						publicCanvasDraws++
						p.FillRect(0, 0, 40, 20, core.RGB(0x00aa22))
					}).ID("pub-canvas").Style(core.NewStyle().Width(40).Height(20).Build()),
				).Style(core.NewStyle().Gap(12).Build()),
				// Transparent host Func wrapping Private text.
				core.Func(func(*core.Cx) core.Element {
					return core.Text(secret).Private().ID("priv-func-text").Style(core.NewStyle().Width(110).TextColor(core.RGB(0xff00ff)).Build())
				}),
			).Style(core.NewStyle().Gap(8).Build()),
		)
		return dev.NewHeadless(root, dev.WithSize(280, 240), dev.WithScale(1), dev.WithVerifyIncremental(true))
	}

	h1 := buildScene("SECRETAAA111")
	defer h1.Close()
	h1.Press(core.KeyTab)
	h1.Frame()

	h2 := buildScene("SECRETZZZ999")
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
	// 3. P1-5 positive black-mask presence assertions across all private element regions + overflow proof.
	inspectBounds := func(id string) core.Rect {
		info, err := dev.Inspect(h1, id)
		if err != nil {
			t.Fatalf("Inspect(%q): %v", id, err)
		}
		return info.Bounds
	}
	textRect := toImgRect(inspectBounds("priv-text"))
	assertHasSolidBlackInRect(t, pngRed1, textRect, "private text & underline")

	ovBounds := inspectBounds("priv-overflow")
	ovRightRect := image.Rect(int(math.Ceil(float64(ovBounds.X+ovBounds.Width)))+4, int(ovBounds.Y), int(ovBounds.X+ovBounds.Width)+90, int(math.Ceil(float64(ovBounds.Y+ovBounds.Height))))
	// First prove plaintext actually painted red glyph pixels past the narrow right bound.
	if !hasNonBgPixelsInRect(pngPlain1, ovRightRect, color.RGBA{255, 255, 255, 255}, 20) {
		t.Fatalf("plaintext narrow unclipped text did not overflow past right bound %v", ovRightRect)
	}
	assertHasSolidBlackInRect(t, pngRed1, ovRightRect, "private unclipped text right overflow")

	boxBounds := inspectBounds("priv-box")
	boxImgRect := toImgRect(boxBounds)
	assertHasSolidBlackInRect(t, pngRed1, boxImgRect, "private box interior")
	// Shadow & focus-ring outer band outside box right edge (dx = +1..+6).
	shadowRingBand := image.Rect(boxImgRect.Max.X+1, boxImgRect.Min.Y, boxImgRect.Max.X+6, boxImgRect.Max.Y)
	assertHasSolidBlackInRect(t, pngRed1, shadowRingBand, "private box shadow/focus-ring outer extent")

	assertHasSolidBlackInRect(t, pngRed1, toImgRect(inspectBounds("priv-edit")), "private EditableText")
	assertHasSolidBlackInRect(t, pngRed1, toImgRect(inspectBounds("priv-canvas")), "private Canvas")
	assertHasSolidBlackInRect(t, pngRed1, toImgRect(inspectBounds("priv-func-text")), "private Func-hosted Text")

	// Public green Canvas stays visible green (not redacted).
	pubCanvasRect := toImgRect(inspectBounds("pub-canvas"))
	assertColorNear(t, pngRed1, (pubCanvasRect.Min.X+pubCanvasRect.Max.X)/2, (pubCanvasRect.Min.Y+pubCanvasRect.Max.Y)/2, color.RGBA{0x00, 0xaa, 0x22, 255}, 2)

	// 4. Transparent large Private container blank area (x=200, y=14) must stay pure white (not blacked out).
	assertColorNear(t, pngRed1, 200, 14, color.RGBA{255, 255, 255, 255}, 0)
	// 5. Plaintext Screenshot still renders red secret box pixels.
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
				// 3. RotationEffect/ScaleEffect style box wrapping Private node (core layer transform
				// wiring is deferred to the animation phase; scene-level rotated/perspective redaction
				// geometry is verified in internal/swscreenshot).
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

	// P1-3: private fault modal shell Close escape button remains visible and unredacted
	// while private background content is still redacted to solid black.
	t.Run("PrivateFaultModalEscapeCloseVisible", func(t *testing.T) {
		crash := core.NewState(false)
		hFault := dev.NewHeadless(
			core.Div().Style(core.NewStyle().SizeFull().Background(core.RGB(0xffffff)).Build()).Children(
				core.Div().Private().ID("priv-bg").Style(core.NewStyle().Width(80).Height(60).Background(core.RGB(0xff0000)).Build()),
				core.Div().Private().Child(
					core.Overlay(core.OverlaySpec{
						Modal: true,
						Scrim: true,
						Content: func(*core.Cx) core.Element {
							return core.ErrorBoundary(
								func(cx *core.Cx) core.Element {
									if crash.Get(cx) {
										panic("private-fault-modal-boom")
									}
									return core.Div().Style(core.NewStyle().Width(60).Height(40).Background(core.RGB(0x00ff00)).Build())
								},
								func(error, func()) core.Element {
									return core.Div().Style(core.NewStyle().Width(80).Height(30).Background(core.RGB(0xdddddd)).Build())
								},
							)
						},
					}),
				),
			),
			dev.WithSize(260, 160),
			dev.WithScale(1),
			dev.WithVerifyIncremental(true),
		)
		defer hFault.Close()
		crash.Set(true)
		hFault.Frame()
		if !hFault.ModalActive() {
			t.Fatal("expected private fault modal active after boundary crash")
		}
		var closeBounds core.Rect
		var walk func(n core.SemNode)
		walk = func(n core.SemNode) {
			if n.Label() == "Close" && !n.Bounds().Empty() {
				closeBounds = n.Bounds()
				return
			}
			for ch := range n.Children() {
				walk(ch)
			}
		}
		walk(hFault.SemanticTree().Root())
		if closeBounds.Empty() {
			t.Fatal("failed to locate shell Close escape button bounds in SemanticTree")
		}
		plainImg, err := hFault.Screenshot()
		if err != nil {
			t.Fatalf("fault plain Screenshot: %v", err)
		}
		redImg, err := hFault.ScreenshotRedacted()
		if err != nil {
			t.Fatalf("fault ScreenshotRedacted: %v", err)
		}
		pngPlain := decodePNG(t, plainImg)
		pngRed := decodePNG(t, redImg)

		// Private background under scrim must contain zero red secret pixels and match black-under-scrim (achromatic).
		bgPix := pngRed.RGBAAt(20, 20)
		if bgPix.R != bgPix.G || bgPix.G != bgPix.B {
			t.Fatalf("private background under fault modal scrim leaked color: %+v", bgPix)
		}
		// Shell Close button region must be pixel-identical between plain Screenshot and ScreenshotRedacted
		// and must NOT be obliterated into a solid black block.
		cr := toImgRect(closeBounds).Intersect(pngRed.Bounds())
		nonBlackCount := 0
		for y := cr.Min.Y; y < cr.Max.Y; y++ {
			for x := cr.Min.X; x < cr.Max.X; x++ {
				rp := pngRed.RGBAAt(x, y)
				pp := pngPlain.RGBAAt(x, y)
				if rp != pp {
					t.Fatalf("shell Close button pixel(%d,%d) redacted=%+v != plain=%+v", x, y, rp, pp)
				}
				if rp != (color.RGBA{0, 0, 0, 255}) {
					nonBlackCount++
				}
			}
		}
		if nonBlackCount == 0 {
			t.Fatalf("shell Close button region %v was blacked out", cr)
		}
	})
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

// T24 (end-to-end screenshot part): Private plain Text and Rich with UnderlineWavy
// show visible wavy pixels in normal Screenshot, are fully masked in ScreenshotRedacted,
// and yield byte-identical redacted images for equal-width secrets.
func TestHeadlessScreenshotPrivacyWavyUnderline(t *testing.T) {
	build := func(secret string) *dev.Headless {
		mono := core.FontFamilies(core.FontMonospace)
		root := core.Div().Style(core.NewStyle().SizeFull().Background(core.RGB(0xffffff)).Padding(12).Build()).Child(
			core.Column(
				core.Text(secret).Private().ID("priv-plain-wavy").Style(core.NewStyle().
					Width(180).FontFamily(mono).FontSize(16).
					TextColor(core.RGB(0xff0000)).
					Underline(core.UnderlineWavy).
					Build()),
				core.Rich(
					core.Span(secret).Underline(core.UnderlineWavy),
				).Private().ID("priv-rich-wavy").Style(core.NewStyle().
					Width(180).FontFamily(mono).FontSize(16).
					TextColor(core.RGB(0xff0000)).
					Build()),
			).Style(core.NewStyle().Gap(16).Build()),
		)
		return dev.NewHeadless(root, dev.WithSize(240, 120), dev.WithScale(1), dev.WithVerifyIncremental(true))
	}

	h1 := build("SECRETAAA111")
	defer h1.Close()
	h2 := build("SECRETZZZ999")
	defer h2.Close()

	plain1, err := h1.Screenshot()
	if err != nil {
		t.Fatalf("h1.Screenshot: %v", err)
	}
	red1, err := h1.ScreenshotRedacted()
	if err != nil {
		t.Fatalf("h1.ScreenshotRedacted: %v", err)
	}
	red2, err := h2.ScreenshotRedacted()
	if err != nil {
		t.Fatalf("h2.ScreenshotRedacted: %v", err)
	}

	// Control: normal screenshot must contain red pixels from the private wavy text/underline.
	hasRed := func(img *image.RGBA) bool {
		b := img.Bounds()
		for y := b.Min.Y; y < b.Max.Y; y++ {
			for x := b.Min.X; x < b.Max.X; x++ {
				p := img.RGBAAt(x, y)
				if p.R > 180 && p.G < 120 && p.B < 120 {
					return true
				}
			}
		}
		return false
	}
	if !hasRed(plain1) {
		t.Fatal("normal screenshot missing expected red private wavy text pixels")
	}
	// Redacted screenshot must leak zero red pixels and contain solid black mask blocks.
	if hasRed(red1) {
		t.Fatal("redacted screenshot leaked red private wavy pixels")
	}
	assertHasSolidBlackInRect(t, red1, image.Rect(12, 12, 192, 100), "private wavy redaction mask")

	// Equal-width different secrets must produce byte-identical redacted images.
	if !bytes.Equal(red1.Pix, red2.Pix) {
		t.Fatal("redacted screenshots differed for equal-width secrets with UnderlineWavy")
	}
}
