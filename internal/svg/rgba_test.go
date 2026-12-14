package svg

import (
	"bytes"
	"image"
	"image/color"
	"strings"
	"testing"

	"github.com/linuxsong/ambi/internal/paint"
	"github.com/linuxsong/ambi/internal/scene"
)

func assertPremultiplied(t *testing.T, img *image.RGBA) {
	t.Helper()
	if img == nil {
		t.Fatal("nil RGBA image")
	}
	w, h := img.Rect.Dx(), img.Rect.Dy()
	for y := range h {
		for x := range w {
			c := img.RGBAAt(x, y)
			if c.R > c.A || c.G > c.A || c.B > c.A {
				t.Fatalf("non-premultiplied pixel at (%d,%d): %+v", x, y, c)
			}
		}
	}
}

func TestRasterizeRGBAMulticolorBlendingAndPremul(t *testing.T) {
	src := `<svg viewBox="0 0 24 24">
  <rect x="0" y="0" width="16" height="24" fill="#ff0000"/>
  <rect x="8" y="0" width="16" height="24" fill="rgba(0, 0, 255, 0.5)"/>
</svg>`
	v, err := Parse([]byte(src))
	if err != nil {
		t.Fatal(err)
	}
	if v.UsesCurrentColor {
		t.Fatal("UsesCurrentColor = true, want false")
	}
	img := v.RasterizeRGBA(24, 24, false, scene.Color{G: 1, A: 1})
	assertPremultiplied(t, img)

	// Left only: opaque red.
	if got := img.RGBAAt(4, 12); got != (color.RGBA{R: 255, G: 0, B: 0, A: 255}) {
		t.Fatalf("left pixel = %+v, want opaque red", got)
	}
	// Right only: 50% blue premultiplied (R=0, G=0, B=128, A=128).
	if got := img.RGBAAt(20, 12); got.R != 0 || got.G != 0 || got.B < 126 || got.B > 129 || got.B != got.A {
		t.Fatalf("right pixel = %+v, want premultiplied 50%% blue", got)
	}
	// Middle overlap: 50% blue over opaque red => R≈127, G=0, B≈128, A=255.
	mid := img.RGBAAt(12, 12)
	if mid.A != 255 || mid.G != 0 || mid.R < 125 || mid.R > 130 || mid.B < 126 || mid.B > 130 {
		t.Fatalf("overlap pixel = %+v, want ~{127,0,128,255}", mid)
	}

	// RTL horizontal mirror swaps left red and right semi-blue.
	mirrored := v.RasterizeRGBA(24, 24, true, scene.Color{A: 1})
	assertPremultiplied(t, mirrored)
	if got := mirrored.RGBAAt(20, 12); got != (color.RGBA{R: 255, G: 0, B: 0, A: 255}) {
		t.Fatalf("mirrored right pixel = %+v, want opaque red", got)
	}
	if got := mirrored.RGBAAt(4, 12); got.R != 0 || got.B < 126 || got.B != got.A {
		t.Fatalf("mirrored left pixel = %+v, want premultiplied 50%% blue", got)
	}
}

func TestRasterizeRGBACurrentColorAndInternalColorOverride(t *testing.T) {
	// 1. Only internal color attribute -> does NOT depend on external currentColor.
	internalOnly := `<svg viewBox="0 0 24 24" color="#00ff00">
  <rect x="2" y="2" width="20" height="20" fill="currentColor"/>
</svg>`
	vInt, err := Parse([]byte(internalOnly))
	if err != nil {
		t.Fatal(err)
	}
	if vInt.UsesCurrentColor {
		t.Fatal("internal color attribute should resolve currentColor without setting UsesCurrentColor")
	}
	imgInt := vInt.RasterizeRGBA(24, 24, false, scene.Color{R: 1, A: 1})
	assertPremultiplied(t, imgInt)
	if got := imgInt.RGBAAt(12, 12); got != (color.RGBA{R: 0, G: 255, B: 0, A: 255}) {
		t.Fatalf("internal color pixel = %+v, want pure green", got)
	}

	// 2. Mixed: left uses external currentColor, right overrides color="blue" in <g>.
	mixed := `<svg viewBox="0 0 24 24">
  <rect x="0" y="0" width="12" height="24" fill="currentColor" fill-opacity="0.5"/>
  <g color="#0000ff">
    <rect x="12" y="0" width="12" height="24" fill="currentColor"/>
  </g>
</svg>`
	vMix, err := Parse([]byte(mixed))
	if err != nil {
		t.Fatal(err)
	}
	if !vMix.UsesCurrentColor {
		t.Fatal("mixed SVG should set UsesCurrentColor = true")
	}

	// External red (opaque) -> left is 50% red premultiplied, right stays opaque blue.
	imgRed := vMix.RasterizeRGBA(24, 24, false, scene.Color{R: 1, A: 1})
	assertPremultiplied(t, imgRed)
	if got := imgRed.RGBAAt(6, 12); got.R < 126 || got.R > 129 || got.G != 0 || got.B != 0 || got.A != got.R {
		t.Fatalf("external red * 0.5 pixel = %+v, want ~{128,0,0,128}", got)
	}
	if got := imgRed.RGBAAt(18, 12); got != (color.RGBA{R: 0, G: 0, B: 255, A: 255}) {
		t.Fatalf("overridden blue pixel = %+v, want opaque blue", got)
	}

	// External transparent -> left disappears, right stays opaque blue.
	imgTrans := vMix.RasterizeRGBA(24, 24, false, scene.Color{R: 1, A: 0})
	assertPremultiplied(t, imgTrans)
	if got := imgTrans.RGBAAt(6, 12); got != (color.RGBA{}) {
		t.Fatalf("transparent currentColor pixel = %+v, want transparent", got)
	}
	if got := imgTrans.RGBAAt(18, 12); got != (color.RGBA{R: 0, G: 0, B: 255, A: 255}) {
		t.Fatalf("overridden blue pixel with transparent currentColor = %+v, want opaque blue", got)
	}
}

func TestRasterizeRGBAOpacityIsolationFillStrokeAndGroup(t *testing.T) {
	// Single leaf with both fill and stroke inside opacity="0.5":
	// opaque blue stroke over opaque red fill, isolated before applying 0.5 opacity.
	// On the stroke center (x=4, y=12), final pixel must be pure 50% blue (R=0), NOT red bleeding through.
	leafIso := `<svg viewBox="0 0 24 24">
  <g opacity="0.5">
    <rect x="4" y="4" width="16" height="16" fill="#ff0000" stroke="#0000ff" stroke-width="4"/>
  </g>
</svg>`
	vLeaf, err := Parse([]byte(leafIso))
	if err != nil {
		t.Fatal(err)
	}
	imgLeaf := vLeaf.RasterizeRGBA(24, 24, false, scene.Color{A: 1})
	assertPremultiplied(t, imgLeaf)
	strokePx := imgLeaf.RGBAAt(4, 12)
	if strokePx.R != 0 || strokePx.G != 0 || strokePx.B < 126 || strokePx.B > 129 || strokePx.A != strokePx.B {
		t.Fatalf("isolated leaf stroke pixel = %+v, want pure 50%% blue (no fill bleed)", strokePx)
	}
	fillPx := imgLeaf.RGBAAt(12, 12)
	if fillPx.G != 0 || fillPx.B != 0 || fillPx.R < 126 || fillPx.R > 129 || fillPx.A != fillPx.R {
		t.Fatalf("isolated leaf interior pixel = %+v, want pure 50%% red", fillPx)
	}

	// Multi-child group opacity isolation: two overlapping opaque rects under opacity="0.5".
	groupIso := `<svg viewBox="0 0 24 24">
  <g opacity="0.5">
    <rect x="0" y="0" width="24" height="24" fill="#ff0000"/>
    <rect x="0" y="0" width="24" height="24" fill="#00ff00"/>
  </g>
</svg>`
	vGrp, err := Parse([]byte(groupIso))
	if err != nil {
		t.Fatal(err)
	}
	imgGrp := vGrp.RasterizeRGBA(24, 24, false, scene.Color{A: 1})
	assertPremultiplied(t, imgGrp)
	if got := imgGrp.RGBAAt(12, 12); got.R != 0 || got.B != 0 || got.G < 126 || got.G > 129 || got.A != got.G {
		t.Fatalf("group-isolated pixel = %+v, want pure 50%% green (red fully occluded before group opacity)", got)
	}

	// Multi-child group opacity isolation over an existing non-empty destination:
	// exercises blendRGBAOver when both dst and isolated src are semi-transparent.
	groupOverBg := `<svg viewBox="0 0 24 24">
  <rect x="0" y="0" width="24" height="24" fill="rgba(0, 0, 255, 0.5)"/>
  <g opacity="0.5">
    <rect x="0" y="0" width="24" height="24" fill="#ff0000"/>
    <rect x="0" y="0" width="24" height="24" fill="#00ff00"/>
  </g>
</svg>`
	vOver, err := Parse([]byte(groupOverBg))
	if err != nil {
		t.Fatal(err)
	}
	imgOver := vOver.RasterizeRGBA(24, 24, false, scene.Color{A: 1})
	assertPremultiplied(t, imgOver)
	// 50% green (0,128,0,128) over 50% blue (0,0,128,128) => (0,128,64,192).
	if got := imgOver.RGBAAt(12, 12); got.R != 0 || got.G < 126 || got.G > 129 || got.B < 62 || got.B > 66 || got.A < 190 || got.A > 194 {
		t.Fatalf("semi-transparent group over semi-transparent bg = %+v, want ~{0,128,64,192}", got)
	}
}

func TestRasterizeRGBAClipPathDefsUseStyleAndRegionParity(t *testing.T) {
	src := `<svg viewBox="0 0 32 32">
  <style>
    .accent { fill: currentColor; }
    .ring { fill: none; stroke: #00ff00; stroke-width: 4; }
  </style>
  <defs>
    <clipPath id="left-half"><rect x="0" y="0" width="16" height="32"/></clipPath>
    <clipPath id="circle-clip"><circle cx="16" cy="16" r="14"/></clipPath>
    <symbol id="badge" viewBox="0 0 10 10">
      <rect x="0" y="0" width="10" height="10" fill="#ff0000"/>
    </symbol>
  </defs>
  <g clip-path="url(#circle-clip)">
    <use href="#badge" width="32" height="32" clip-path="url(#left-half)"/>
    <rect x="16" y="0" width="16" height="32" class="accent"/>
    <circle cx="16" cy="16" r="10" class="ring"/>
  </g>
</svg>`
	v, err := Parse([]byte(src))
	if err != nil {
		t.Fatal(err)
	}
	if !v.UsesCurrentColor {
		t.Fatal("expected UsesCurrentColor = true")
	}
	cur := scene.Color{R: 0, G: 0, B: 1, A: 1}
	full := v.RasterizeRGBA(32, 32, false, cur)
	assertPremultiplied(t, full)

	// Corner outside circle clip must be transparent.
	if got := full.RGBAAt(1, 1); got.A != 0 {
		t.Fatalf("corner outside clipPath = %+v, want transparent", got)
	}
	// Left interior inside both clips: opaque red.
	if got := full.RGBAAt(12, 16); got != (color.RGBA{R: 255, G: 0, B: 0, A: 255}) {
		t.Fatalf("left interior = %+v, want opaque red", got)
	}
	// Right interior: currentColor blue.
	if got := full.RGBAAt(20, 16); got != (color.RGBA{R: 0, G: 0, B: 255, A: 255}) {
		t.Fatalf("right interior = %+v, want opaque blue", got)
	}
	// Green ring at top (16, 6): opaque green.
	if got := full.RGBAAt(16, 6); got.G < 250 || got.R > 5 || got.B > 5 || got.A != 255 {
		t.Fatalf("ring pixel = %+v, want opaque green", got)
	}

	// Verify RasterizeRGBARegion matches RasterizeRGBA across tiles (allowing at
	// most 1-LSB rounding on anti-aliased edges clipped by x/image/vector).
	absDiff := func(a, b uint8) int {
		if a > b {
			return int(a - b)
		}
		return int(b - a)
	}
	for _, sub := range []image.Rectangle{
		image.Rect(0, 0, 16, 16),
		image.Rect(16, 0, 32, 16),
		image.Rect(0, 16, 16, 32),
		image.Rect(16, 16, 32, 32),
		image.Rect(7, 5, 25, 27),
	} {
		tile := v.RasterizeRGBARegion(32, 32, false, cur, sub)
		assertPremultiplied(t, tile)
		if tile.Rect.Dx() != sub.Dx() || tile.Rect.Dy() != sub.Dy() {
			t.Fatalf("tile %v size mismatch: %v", sub, tile.Rect)
		}
		for y := range sub.Dy() {
			for x := range sub.Dx() {
				got := tile.RGBAAt(x, y)
				want := full.RGBAAt(sub.Min.X+x, sub.Min.Y+y)
				if absDiff(got.R, want.R) > 1 || absDiff(got.G, want.G) > 1 || absDiff(got.B, want.B) > 1 || absDiff(got.A, want.A) > 1 {
					t.Fatalf("tile %v pixel (%d,%d) = %+v, want %+v (±1)", sub, x, y, got, want)
				}
			}
		}
	}
}

func TestRasterizeRGBABoundsAndEdgeCases(t *testing.T) {
	var nilVec *Vector
	if got := nilVec.RasterizeRGBA(16, 16, false, scene.Color{A: 1}); got != nil {
		t.Fatalf("nil vector rasterized non-nil: %v", got)
	}
	v, err := Parse([]byte(`<svg viewBox="0 0 24 24"><rect x="2" y="2" width="20" height="20" fill="red"/><g opacity="0"><rect width="24" height="24" fill="blue"/></g><rect transform="scale(0)" width="10" height="10" fill="green"/></svg>`))
	if err != nil {
		t.Fatal(err)
	}
	if v.RasterizeRGBA(0, 24, false, scene.Color{A: 1}) != nil ||
		v.RasterizeRGBA(24, 0, false, scene.Color{A: 1}) != nil ||
		v.RasterizeRGBA(paint.MaxSize+1, 24, false, scene.Color{A: 1}) != nil {
		t.Fatal("invalid dimensions did not return nil")
	}
	if v.RasterizeRGBARegion(24, 24, false, scene.Color{A: 1}, image.Rect(30, 30, 40, 40)) != nil {
		t.Fatal("disjoint region did not return nil")
	}

	// Degenerate zero-sized viewBox returns blank RGBA without crashing.
	zeroVB, err := Parse([]byte(`<svg viewBox="0 0 0 0"><rect width="10" height="10" fill="red"/></svg>`))
	if err != nil {
		t.Fatal(err)
	}
	blank := zeroVB.RasterizeRGBA(16, 16, false, scene.Color{A: 1})
	if blank == nil || blank.Rect != image.Rect(0, 0, 16, 16) || blank.RGBAAt(8, 8).A != 0 {
		t.Fatalf("zero viewBox RGBA = %v", blank)
	}

	// Non-finite / out-of-range currentColor channels are clamped safely.
	img := v.RasterizeRGBA(16, 16, false, scene.Color{R: 2, G: -1, B: 0.5, A: 2})
	assertPremultiplied(t, img)
}

func TestNaturalSizeAspectRatio(t *testing.T) {
	cases := []struct {
		name  string
		src   string
		wantW float32
		wantH float32
	}{
		{"width-only-wide-viewbox", `<svg width="200" viewBox="0 0 100 50"/>`, 200, 100},
		{"height-only-wide-viewbox", `<svg height="100" viewBox="0 0 100 50"/>`, 200, 100},
		{"width-only-tall-viewbox", `<svg width="30" viewBox="0 0 10 40"/>`, 30, 120},
		{"height-only-tall-viewbox", `<svg height="120" viewBox="0 0 10 40"/>`, 30, 120},
		{"explicit-both-override-ratio", `<svg width="200" height="80" viewBox="0 0 100 50"/>`, 200, 80},
		{"viewbox-only", `<svg viewBox="0 0 100 50"/>`, 100, 50},
		{"width-only-no-viewbox", `<svg width="40"/>`, 40, 40},
		{"height-only-no-viewbox", `<svg height="36"/>`, 36, 36},
		{"zero-viewbox-width-fallback", `<svg width="40" viewBox="0 0 0 50"/>`, 40, 50},
		{"zero-viewbox-height-fallback", `<svg height="50" viewBox="0 0 40 0"/>`, 40, 50},
		{"neither-attr-nor-viewbox", `<svg/>`, 24, 24},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			v, err := Parse([]byte(tc.src))
			if err != nil {
				t.Fatalf("Parse failed: %v", err)
			}
			w, h := v.NaturalSize()
			if w != tc.wantW || h != tc.wantH {
				t.Fatalf("NaturalSize = (%v, %v), want (%v, %v)", w, h, tc.wantW, tc.wantH)
			}
		})
	}
	// Non-finite overflow in width * vbH / vbW falls back cleanly to 24x24.
	huge := &Vector{Width: 1e35, HasViewBox: true, ViewBox: [4]float64{0, 0, 1e-10, 1e10}}
	if w, h := huge.NaturalSize(); w != 24 || h != 24 {
		t.Fatalf("overflow NaturalSize = (%v, %v), want (24, 24)", w, h)
	}
}

func TestRasterizeRGBADeepNestingBoundedMemoryAndTiling(t *testing.T) {
	// 1. Tight bounding boxes keep offscreen allocations tiny when a small
	// graphic sits inside deep opacity + clipPath nesting on a large canvas.
	var smallNest strings.Builder
	smallNest.WriteString(`<svg viewBox="0 0 1024 1024"><defs><clipPath id="c"><rect x="100" y="100" width="24" height="24"/></clipPath></defs>`)
	const smallDepth = 18
	for i := range smallDepth {
		if i%2 == 0 {
			smallNest.WriteString(`<g opacity="0.95">`)
		} else {
			smallNest.WriteString(`<g clip-path="url(#c)">`)
		}
	}
	smallNest.WriteString(`<rect x="104" y="104" width="16" height="16" fill="#ff0000"/>`)
	smallNest.WriteString(`<rect x="108" y="108" width="12" height="12" fill="#0000ff" stroke="#00ff00" stroke-width="2"/>`)
	for range smallDepth {
		smallNest.WriteString(`</g>`)
	}
	smallNest.WriteString(`</svg>`)

	vSmall, err := Parse([]byte(smallNest.String()))
	if err != nil {
		t.Fatalf("Parse smallNest failed: %v", err)
	}
	imgSmall, statsSmall := vSmall.rasterizeRGBARegionWithStats(1024, 1024, false, scene.Color{A: 1}, image.Rect(0, 0, 1024, 1024), defaultMaxRGBAOffscreenBytes)
	assertPremultiplied(t, imgSmall)
	if statsSmall.budgetExceeded {
		t.Fatal("small nested SVG unexpectedly exceeded offscreen budget")
	}
	// A full-canvas buffer at 1024x1024 would be 4 MiB per layer (72 MiB total);
	// tight bounding boxes must stay far below a single 1 MiB tile.
	if statsSmall.peakOffscreen == 0 || statsSmall.peakOffscreen > 256<<10 {
		t.Fatalf("small nested peakOffscreen = %d bytes, want > 0 and <= 256 KiB", statsSmall.peakOffscreen)
	}
	if c := imgSmall.RGBAAt(105, 105); c.A == 0 || c.R == 0 {
		t.Fatalf("expected visible red fill at (105,105), got %+v", c)
	}
	if c := imgSmall.RGBAAt(500, 500); c.A != 0 {
		t.Fatalf("expected transparent outside tight box at (500,500), got %+v", c)
	}

	// 2. Full-canvas deep nesting (16 layers over 1024x1024 = 64 MiB untiled)
	// automatically tiles into <= 512x512 regions so peak offscreen bytes stay
	// bounded by <= 16 MiB (1 MiB/layer) with zero seams across tile edges.
	var fullNest strings.Builder
	fullNest.WriteString(`<svg viewBox="0 0 1024 1024"><defs><clipPath id="fc"><rect x="10" y="10" width="1004" height="1004"/></clipPath></defs>`)
	const fullDepth = 16
	for i := range fullDepth {
		if i%3 == 0 {
			fullNest.WriteString(`<g clip-path="url(#fc)">`)
		} else {
			fullNest.WriteString(`<g opacity="0.96">`)
		}
	}
	fullNest.WriteString(`<rect x="0" y="0" width="1024" height="1024" fill="#ff0000"/>`)
	fullNest.WriteString(`<rect x="256" y="256" width="512" height="512" fill="#0000ff" fill-opacity="0.5"/>`)
	for range fullDepth {
		fullNest.WriteString(`</g>`)
	}
	fullNest.WriteString(`</svg>`)

	vFull, err := Parse([]byte(fullNest.String()))
	if err != nil {
		t.Fatalf("Parse fullNest failed: %v", err)
	}
	imgFull, statsFull := vFull.rasterizeRGBARegionWithStats(1024, 1024, false, scene.Color{A: 1}, image.Rect(0, 0, 1024, 1024), defaultMaxRGBAOffscreenBytes)
	assertPremultiplied(t, imgFull)
	if !statsFull.tiled {
		t.Fatal("expected full-canvas deep nesting to engage tiled RGBA rasterization")
	}
	if statsFull.budgetExceeded {
		t.Fatal("tiled deep nesting should stay within default 64 MiB offscreen budget")
	}
	maxExpectedTilePeak := fullDepth * rgbaOffscreenTileSize * rgbaOffscreenTileSize * 4
	if statsFull.peakOffscreen <= 0 || statsFull.peakOffscreen > maxExpectedTilePeak {
		t.Fatalf("tiled peakOffscreen = %d, want in (0, %d]", statsFull.peakOffscreen, maxExpectedTilePeak)
	}
	// Verify tile seam continuity right across x=512 and y=512 inside the overlap region.
	seamA := imgFull.RGBAAt(511, 511)
	seamB := imgFull.RGBAAt(512, 511)
	seamC := imgFull.RGBAAt(511, 512)
	seamD := imgFull.RGBAAt(512, 512)
	if seamA.A == 0 || seamA != seamB || seamA != seamC || seamA != seamD {
		t.Fatalf("tile seam mismatch across (511..512, 511..512): %+v %+v %+v %+v", seamA, seamB, seamC, seamD)
	}
	// Verify clipped border outside [10, 1014) remains transparent.
	if c := imgFull.RGBAAt(5, 5); c.A != 0 {
		t.Fatalf("pixel outside clipPath at (5,5) = %+v, want transparent", c)
	}

	// 3. Tight custom offscreen budget exercises the graceful cap-exceeded slow path
	// for isolated dual-paint leaves, opacity groups, and clipPath nodes without panic.
	budgetSVG := `<svg viewBox="0 0 64 64">
  <defs><clipPath id="bc"><rect x="0" y="0" width="64" height="64"/></clipPath></defs>
  <g opacity="0.5">
    <rect x="0" y="0" width="64" height="64" fill="#ff0000" stroke="#00ff00" stroke-width="2"/>
    <rect x="16" y="16" width="32" height="32" fill="#0000ff"/>
  </g>
  <g clip-path="url(#bc)"><rect x="0" y="0" width="64" height="64" fill="#00ff00"/></g>
</svg>`
	vBudget, err := Parse([]byte(budgetSVG))
	if err != nil {
		t.Fatal(err)
	}
	// 64x64x4 = 16384 bytes > 1024 byte cap -> triggers budgetExceeded on all three paths.
	imgCap, statsCap := vBudget.rasterizeRGBARegionWithStats(64, 64, false, scene.Color{A: 1}, image.Rect(0, 0, 64, 64), 1024)
	assertPremultiplied(t, imgCap)
	if !statsCap.budgetExceeded {
		t.Fatal("expected budgetExceeded=true when offscreen cap is smaller than target box")
	}
	if statsCap.peakOffscreen > 1024 {
		t.Fatalf("peakOffscreen = %d exceeded custom 1024-byte cap", statsCap.peakOffscreen)
	}
}

func TestRasterizeRGBAShearStrokeBoundsNoClipping(t *testing.T) {
	// Compare an isolated offscreen rendering (opacity=0.5, dual-paint leaf, or
	// clipPath) against a direct no-offscreen baseline where opacity is applied
	// per pixel afterwards. Any tight-bounds or strokeShape culling undercount
	// leaves visible pixels in ref that go missing in got.
	assertMatchesScaledBaseline := func(t *testing.T, name string, w, h int, refSVG, offscreenSVG string, opacity float64) *image.RGBA {
		t.Helper()
		vRef, err := Parse([]byte(refSVG))
		if err != nil {
			t.Fatalf("%s parse ref: %v", name, err)
		}
		vGot, err := Parse([]byte(offscreenSVG))
		if err != nil {
			t.Fatalf("%s parse offscreen: %v", name, err)
		}
		ref := vRef.RasterizeRGBA(w, h, false, scene.Color{A: 1})
		got := vGot.RasterizeRGBA(w, h, false, scene.Color{A: 1})
		assertPremultiplied(t, ref)
		assertPremultiplied(t, got)
		op255 := to8(opacity)
		nonZero := 0
		for y := range h {
			for x := range w {
				rc := ref.RGBAAt(x, y)
				gc := got.RGBAAt(x, y)
				wantR := uint8((uint32(rc.R)*op255 + 127) / 255)
				wantG := uint8((uint32(rc.G)*op255 + 127) / 255)
				wantB := uint8((uint32(rc.B)*op255 + 127) / 255)
				wantA := uint8((uint32(rc.A)*op255 + 127) / 255)
				if wantA > 0 {
					nonZero++
				}
				if gc.R != wantR || gc.G != wantG || gc.B != wantB || gc.A != wantA {
					t.Fatalf("%s pixel (%d,%d) = %+v, want %+v (ref=%+v)", name, x, y, gc, color.RGBA{wantR, wantG, wantB, wantA}, rc)
				}
			}
		}
		if nonZero == 0 {
			t.Fatalf("%s produced empty baseline", name)
		}
		return got
	}

	// 1. Strong anisotropic shear: scale(10, 1) skewX(45) has row norm rx = 10*sqrt(2) ~= 14.142
	// vs column norm maxAxisScale = hypot(10, 1) ~= 10.05. A round-cap stroke of width 20 at x=200
	// reaches x = 200 + 141.42 = 341.42 (30+ px beyond the old column-norm clip at ~311).
	t.Run("scale-10-1-skewX-45-round-cap-group-opacity", func(t *testing.T) {
		body := `<line x1="0" y1="0" x2="0.1" y2="0" transform="translate(200,50) scale(10,1) skewX(45)" stroke="#ff0000" stroke-width="20" stroke-linecap="round"/>
<rect x="0" y="0" width="2" height="2" fill="#0000ff"/>`
		refSVG := `<svg viewBox="0 0 400 100">` + body + `</svg>`
		offSVG := `<svg viewBox="0 0 400 100"><g opacity="0.5">` + body + `</g></svg>`
		got := assertMatchesScaledBaseline(t, "round-cap-group", 400, 100, refSVG, offSVG, 0.5)
		// Verify the sheared far-right tip past x=312 (clipped under old maxAxisScale) is intact.
		if c := got.RGBAAt(335, 57); c.A == 0 {
			t.Fatalf("sheared round-cap tip at (335,57) was clipped: %+v", c)
		}
	})

	// 2. CapSquare + JoinMiter (miterLimit=6) under shear in dual-paint isolated leaf & clipPath.
	t.Run("scale-10-1-skewX-45-square-miter-clipPath-dual-paint", func(t *testing.T) {
		geom := `<polyline points="-2,4 0,0 2,4" transform="translate(200,50) scale(10,1) skewX(45)" fill="#00aa00" stroke="#ff0000" stroke-width="10" stroke-linecap="square" stroke-linejoin="miter" stroke-miterlimit="6"/>`
		refSVG := `<svg viewBox="0 0 480 120">` + geom + `</svg>`
		dualOffSVG := `<svg viewBox="0 0 480 120"><g opacity="0.5">` + geom + `</g></svg>`
		clipOffSVG := `<svg viewBox="0 0 480 120"><defs><clipPath id="full"><rect x="0" y="0" width="480" height="120"/></clipPath></defs><g clip-path="url(#full)" opacity="0.5">` + geom + `</g></svg>`
		assertMatchesScaledBaseline(t, "dual-paint-miter-square", 480, 120, refSVG, dualOffSVG, 0.5)
		assertMatchesScaledBaseline(t, "clipPath-miter-square", 480, 120, refSVG, clipOffSVG, 0.5)
	})

	// 3. Small anisotropic scale (< 1): scale(0.5, 0.2) skewX(45) ensures the +1 px physical
	// anti-aliasing pad is kept outside linearRadii multiplication so edge pixels are never trimmed.
	t.Run("small-scale-0.5-0.2-skewX-45-aa-pad", func(t *testing.T) {
		body := `<polyline points="-20,-10 0,10 20,-10" transform="translate(32,32) scale(0.5,0.2) skewX(45)" fill="none" stroke="#ff00aa" stroke-width="2" stroke-linecap="square" stroke-linejoin="miter" stroke-miterlimit="6"/>
<rect x="0" y="0" width="1" height="1" fill="#00ff00"/>`
		refSVG := `<svg viewBox="0 0 64 64">` + body + `</svg>`
		offSVG := `<svg viewBox="0 0 64 64"><g opacity="0.5">` + body + `</g></svg>`
		assertMatchesScaledBaseline(t, "small-scale-shear", 64, 64, refSVG, offSVG, 0.5)
	})

	// 4. Tiled large-canvas rendering (1024x1024 -> 512x512 tiles): a sheared stroke centered in
	// the left tile at x=390 reaches x=531.42 across the x=512 tile seam. Under the old
	// column-norm culling (390+110.55=500.55 < 512), strokeShape culled the entire right tile.
	t.Run("tiled-1024-shear-stroke-crosses-512-seam", func(t *testing.T) {
		var b strings.Builder
		b.WriteString(`<svg viewBox="0 0 1024 1024">`)
		const depth = 16
		for range depth {
			b.WriteString(`<g opacity="0.96">`)
		}
		b.WriteString(`<line x1="0" y1="0" x2="0.1" y2="0" transform="translate(390,512) scale(10,1) skewX(45)" stroke="#ff0000" stroke-width="20" stroke-linecap="round"/>`)
		b.WriteString(`<rect x="0" y="0" width="1024" height="1024" fill="#0000ff" fill-opacity="0.1"/>`)
		for range depth {
			b.WriteString(`</g>`)
		}
		b.WriteString(`</svg>`)

		v, err := Parse([]byte(b.String()))
		if err != nil {
			t.Fatalf("parse tiled shear SVG: %v", err)
		}
		full, stats := v.rasterizeRGBARegionWithStats(1024, 1024, false, scene.Color{A: 1}, image.Rect(0, 0, 1024, 1024), defaultMaxRGBAOffscreenBytes)
		assertPremultiplied(t, full)
		if !stats.tiled {
			t.Fatal("expected tiled rendering for 16-layer 1024x1024 SVG")
		}
		// Compare the seam window [380, 550) x [490, 540) against a direct untiled sub-region render.
		seam := image.Rect(380, 490, 550, 540)
		direct, directStats := v.rasterizeRGBARegionWithStats(1024, 1024, false, scene.Color{A: 1}, seam, defaultMaxRGBAOffscreenBytes)
		if directStats.tiled {
			t.Fatal("small seam sub-region unexpectedly tiled")
		}
		// Verify pixels well inside the right tile past x=512 (e.g. x=525, y=519) have red stroke ink.
		rightTip := full.RGBAAt(525, 519)
		if rightTip.R <= rightTip.B {
			t.Fatalf("sheared stroke missing in right tile at (525,519): %+v", rightTip)
		}
		absDiff := func(a, b uint8) int {
			if a > b {
				return int(a - b)
			}
			return int(b - a)
		}
		for y := range seam.Dy() {
			for x := range seam.Dx() {
				got := full.RGBAAt(seam.Min.X+x, seam.Min.Y+y)
				want := direct.RGBAAt(x, y)
				// Allow at most 1-LSB rounding from x/image/vector float32 coordinate
				// shifts between the full-canvas tile view and the shifted sub-region.
				if absDiff(got.R, want.R) > 1 || absDiff(got.G, want.G) > 1 || absDiff(got.B, want.B) > 1 || absDiff(got.A, want.A) > 1 {
					t.Fatalf("tiled seam mismatch at (%d,%d): got=%+v want=%+v (±1)", seam.Min.X+x, seam.Min.Y+y, got, want)
				}
			}
		}
	})
}

func TestShortStrokeRGBARegion(t *testing.T) {
	for _, size := range []int{32, 512, 513} {
		v, r := shortStrokeVector(t, size)
		cur := scene.Color{A: 1}
		full, stats := v.rasterizeRGBARegionWithStats(size, size, false, cur, image.Rect(0, 0, size, size), 512*512*4)
		if stats.tiled != (size > 512) || stats.budgetExceeded {
			t.Fatalf("size %d: stats=%+v", size, stats)
		}
		if size == 513 {
			offset, st := v.rasterizeRGBARegionWithStats(size, size, false, cur, image.Rect(0, 1, size, size), 512*512*4)
			if !st.tiled || st.budgetExceeded || full.RGBAAt(512, 20).A != 128 || !bytes.Equal(offset.Pix, full.Pix[full.Stride:]) {
				t.Fatalf("tiled redraw at nonzero origin: stats=%+v seam pixel=%v", st, full.RGBAAt(512, 20))
			}
		}
		part := v.RasterizeRGBARegion(size, size, false, cur, r)
		if part.Rect != r.Sub(r.Min) {
			t.Fatalf("region bounds = %v", part.Rect)
		}
		for y := range r.Dy() {
			for x := range r.Dx() {
				a, b := full.RGBAAt(x+r.Min.X, y+r.Min.Y), part.RGBAAt(x, y)
				if a != b {
					t.Fatalf("size %d at (%d,%d) full=%v region=%v", size, x, y, a, b)
				}
			}
		}
		if a, b := part.RGBAAt(4, 11), part.RGBAAt(9, 9); a != (color.RGBA{R: 128, A: 128}) || b != (color.RGBA{}) {
			t.Fatalf("size %d diamond tip=%v corner=%v", size, a, b)
		}
	}
}

func TestTemplateFillStrokeOpacity(t *testing.T) {
	for _, tc := range []struct {
		name, group, leaf     string
		stroke, overlap, fill uint8
	}{
		{"element", "", "opacity='.5'", 128, 128, 128},
		{"one child", "opacity='.5'", "", 128, 128, 128},
		{"paint weights", "", "opacity='.5' fill-opacity='.5' stroke-opacity='.5'", 64, 96, 64},
		{"nested", "opacity='.5'", "opacity='.5' fill-opacity='.5'", 64, 64, 32},
		{"clipped", "", "opacity='.5' clip-path='url(#c)'", 128, 128, 128},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v, err := Parse([]byte(`<svg viewBox="0 0 24 24"><defs><clipPath id="c"><rect width="12" height="24"/></clipPath></defs>
			<g ` + tc.group + `><rect x="4" y="4" width="16" height="16" fill="red" stroke="blue" stroke-width="4" ` + tc.leaf + `/></g></svg>`))
			if err != nil {
				t.Fatal(err)
			}
			m := v.RasterizeTemplate(24, 24, false)
			img := v.RasterizeRGBA(24, 24, false, scene.Color{A: 1})
			for x, want := range map[int]uint8{2: tc.stroke, 4: tc.overlap, 10: tc.fill} {
				if got := m.AlphaAt(x, 12).A; got != want {
					t.Errorf("x=%d got %d want %d", x, got, want)
				}
			}
			for i, a := range m.Pix {
				if b := img.Pix[4*i+3]; a != b {
					t.Fatalf("at (%d,%d) template=%d RGBA alpha=%d", i%24, i/24, a, b)
				}
			}
		})
	}
}

func TestRasterizeRGBACurrentColorPrecision(t *testing.T) {
	const rect = `<rect width="4" height="4" fill="currentColor" fill-opacity=".5"/>`
	v, err := Parse([]byte(`<svg viewBox="0 0 4 4">` + strings.Repeat(rect, 128) + `</svg>`))
	if err != nil {
		t.Fatal(err)
	}
	for _, alpha := range []float32{.003, .005, .003} {
		c := scene.Color{R: 1, A: alpha}
		full := v.RasterizeRGBA(4, 4, false, c)
		sub := v.RasterizeRGBARegion(4, 4, false, c, image.Rect(1, 1, 3, 3))
		got := full.RGBAAt(1, 1)
		if (got.A == 0) != (alpha == .003) || sub.RGBAAt(0, 0) != got {
			t.Fatalf("alpha=%v: full=%v region=%v", alpha, got, sub.RGBAAt(0, 0))
		}
	}
}
