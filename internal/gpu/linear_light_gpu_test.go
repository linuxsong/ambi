//go:build !wasm && !android && !ios

package gpu

import (
	"encoding/binary"
	"image"
	"image/color"
	"math"
	"testing"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
	"github.com/linuxsong/ambi/internal/scene"
)

func linearLightTestHalfToFloat32(bits uint16) float32 {
	sign := uint32(bits>>15) << 31
	exp := int((bits >> 10) & 0x1f)
	frac := uint32(bits & 0x3ff)
	switch exp {
	case 0:
		if frac == 0 {
			return math.Float32frombits(sign)
		}
		v := math.Ldexp(float64(frac), -24)
		if sign != 0 {
			return float32(-v)
		}
		return float32(v)
	case 0x1f:
		if frac == 0 {
			return math.Float32frombits(sign | 0x7f800000)
		}
		return float32(math.NaN())
	default:
		return math.Float32frombits(sign | uint32(exp+112)<<23 | frac<<13)
	}
}

func assertLinearLightHalfPixel(t *testing.T, data []byte, stride, x, y int, want [4]uint16, tolerance int) {
	t.Helper()
	offset := y*stride + x*8
	for channel, expected := range want {
		got := binary.LittleEndian.Uint16(data[offset+channel*2:])
		difference := int(got) - int(expected)
		if difference < 0 {
			difference = -difference
		}
		if difference > tolerance {
			t.Errorf("pixel (%d,%d) channel %d raw half=%#04x, want %#04x (+/- %d)", x, y, channel, got, expected, tolerance)
		}
	}
}

func TestRGBA16FloatLinearQuadSignedHDR(t *testing.T) {
	c := newTestContext(t)
	var sc scene.Scene
	sc.Reset(1, 1, scene.Color{})
	sc.AddQuad(scene.Quad{Bounds: scene.Rect{W: 1, H: 1}, Fill: scene.Color{R: -0.5, G: 2, B: 0.25, A: 1}})
	data := renderRGBA16FloatTestScene(t, c, &sc, nil)
	assertLinearLightHalfPixel(t, data, readbackStrideFor(1, 8), 0, 0, [4]uint16{0xb2d9, 0x44f4, 0x2a83, 0x3c00}, 0)
}

func TestRGBA16FloatLinearGradMaskMidpointAndHDRPremul(t *testing.T) {
	c := newTestContext(t)
	coverage := image.NewAlpha(image.Rect(0, 0, 1, 1))
	coverage.Pix[0] = 255
	t.Run("linear_midpoint", func(t *testing.T) {
		var sc scene.Scene
		sc.Reset(1, 1, scene.Color{})
		sc.AddGradMask(scene.GradMask{
			Src: coverage, Key: 901, GX: 1, Opacity: 1,
			C0: scene.Color{A: 1}, C1: scene.Color{R: 1, G: 1, B: 1, A: 1},
		})
		data := renderRGBA16FloatTestScene(t, c, &sc, nil)
		assertLinearLightHalfPixel(t, data, readbackStrideFor(1, 8), 0, 0, [4]uint16{0x3800, 0x3800, 0x3800, 0x3c00}, 1)
	})
	t.Run("hdr_premultiplied_endpoint", func(t *testing.T) {
		var sc scene.Scene
		sc.Reset(1, 1, scene.Color{})
		sc.AddGradMask(scene.GradMask{
			Src: coverage, Key: 902, Opacity: 1,
			C0: scene.Color{R: 0.75, A: 0.5}, C1: scene.Color{R: 0.75, A: 0.5},
		})
		data := renderRGBA16FloatTestScene(t, c, &sc, nil)
		assertLinearLightHalfPixel(t, data, readbackStrideFor(1, 8), 0, 0, [4]uint16{0x3d13, 0, 0, 0x3800}, 1)
	})
}

func TestRGBA16FloatLinearImageSRGBPremul(t *testing.T) {
	c := newTestContext(t)
	var sc scene.Scene
	sc.Reset(1, 1, scene.Color{})
	sc.AddImage(scene.Image{
		Bounds: scene.Rect{W: 1, H: 1},
		Src:    solidImage(1, 1, color.RGBA{R: 64, G: 32, B: 96, A: 128}),
		Key:    903, Opacity: 1, Filter: scene.FilterNearest, ColorSpace: scene.ColorSpaceSRGB,
	})
	data := renderRGBA16FloatTestScene(t, c, &sc, nil)
	// RGBA8Unorm alpha 128/255 = 0.5019607843 (0x3804), so straight RGB is
	// (0.5, 0.25, 0.75) and linear premultiplied output scales by 128/255.
	assertLinearLightHalfPixel(t, data, readbackStrideFor(1, 8), 0, 0, [4]uint16{0x2ee0, 0x2689, 0x3432, 0x3804}, 1)
}

func TestRGBA16FloatLinearImageP3NegativeAndHDR(t *testing.T) {
	c := newTestContext(t)
	var sc scene.Scene
	sc.Reset(1, 1, scene.Color{})
	sc.AddImage(scene.Image{
		Bounds: scene.Rect{W: 1, H: 1},
		Src:    solidImage(1, 1, color.RGBA{R: 255, A: 255}),
		Key:    904, Opacity: 1, Filter: scene.FilterNearest, ColorSpace: scene.ColorSpaceDisplayP3,
	})
	data := renderRGBA16FloatTestScene(t, c, &sc, nil)
	assertLinearLightHalfPixel(t, data, readbackStrideFor(1, 8), 0, 0, [4]uint16{0x3ce6, 0xa962, 0xa507, 0x3c00}, 1)
}

func TestRGBA16FloatLinearCoveragePrimitiveColors(t *testing.T) {
	linearColor := scene.Color{R: 0.5, G: 0.25, B: -0.5, A: 1}
	want := [4]uint16{0x32d9, 0x2a83, 0xb2d9, 0x3c00}
	t.Run("shadow", func(t *testing.T) {
		c := newTestContext(t)
		var sc scene.Scene
		sc.Reset(8, 8, scene.Color{})
		sc.AddShadow(scene.Shadow{Bounds: scene.Rect{W: 8, H: 8}, Color: linearColor})
		data := renderRGBA16FloatTestScene(t, c, &sc, nil)
		// fs_shadow integrates a 4-tap Gaussian with erf2 approximation, so
		// interior coverage is slightly below 1.0 (~0.9985); verify high
		// coverage and exact signed linear premultiplied RGB scaling.
		offset := 4*readbackStrideFor(8, 8) + 4*8
		rawA := binary.LittleEndian.Uint16(data[offset+6:])
		cov := linearLightTestHalfToFloat32(rawA)
		if cov < 0.99 || cov > 1.0 {
			t.Fatalf("shadow interior coverage=%v (half=%#04x), want in [0.99, 1.0]", cov, rawA)
		}
		wantScaled := [4]uint16{
			linearLightTestHalfBits(cov * float32(extendedSRGBChannelToLinear(linearColor.R))),
			linearLightTestHalfBits(cov * float32(extendedSRGBChannelToLinear(linearColor.G))),
			linearLightTestHalfBits(cov * float32(extendedSRGBChannelToLinear(linearColor.B))),
			rawA,
		}
		assertLinearLightHalfPixel(t, data, readbackStrideFor(8, 8), 4, 4, wantScaled, 1)
	})
	t.Run("glyph", func(t *testing.T) {
		c := newTestContext(t)
		raster := newFakeRaster()
		raster.solid(1, 1, 1, 255)
		var sc scene.Scene
		sc.Reset(1, 1, scene.Color{})
		sc.AddGlyph(scene.Glyph{Key: key(1), X: 0, Y: 1, Color: linearColor})
		data := renderRGBA16FloatTestScene(t, c, &sc, raster)
		assertLinearLightHalfPixel(t, data, readbackStrideFor(1, 8), 0, 0, want, 0)
	})
	t.Run("mask", func(t *testing.T) {
		c := newTestContext(t)
		coverage := image.NewAlpha(image.Rect(0, 0, 1, 1))
		coverage.Pix[0] = 255
		var sc scene.Scene
		sc.Reset(1, 1, scene.Color{})
		sc.AddMask(scene.Mask{Src: coverage, Key: 905, Color: linearColor})
		data := renderRGBA16FloatTestScene(t, c, &sc, nil)
		assertLinearLightHalfPixel(t, data, readbackStrideFor(1, 8), 0, 0, want, 0)
	})
}

func TestRGBA16FloatLinearNestedLayerNoDoubleGamma(t *testing.T) {
	c := newTestContext(t)
	var sc scene.Scene
	sc.Reset(1, 1, scene.Color{})
	bounds := scene.Rect{W: 1, H: 1}
	sc.PushLayer(plainLayer(bounds, 1))
	sc.PushLayer(plainLayer(bounds, 1))
	sc.AddQuad(scene.Quad{Bounds: bounds, Fill: scene.Color{R: 0.5, G: 0.5, B: 0.5, A: 1}})
	sc.PopLayer()
	sc.PopLayer()
	data := renderRGBA16FloatTestScene(t, c, &sc, nil)
	assertLinearLightHalfPixel(t, data, readbackStrideFor(1, 8), 0, 0, [4]uint16{0x32d9, 0x32d9, 0x32d9, 0x3c00}, 0)
	if got := c.Stats().LayerPasses; got != 2 {
		t.Fatalf("LayerPasses=%d, want 2", got)
	}
	for _, page := range c.pages {
		if page.tex.format != webgpu.TextureFormatRGBA16Float {
			t.Fatalf("layer page format=%d, want RGBA16Float", page.tex.format)
		}
	}
}

func linearLightReadHalfRGBA(data []byte, stride, x, y int) [4]float32 {
	offset := y*stride + x*8
	return [4]float32{
		linearLightTestHalfToFloat32(binary.LittleEndian.Uint16(data[offset:])),
		linearLightTestHalfToFloat32(binary.LittleEndian.Uint16(data[offset+2:])),
		linearLightTestHalfToFloat32(binary.LittleEndian.Uint16(data[offset+4:])),
		linearLightTestHalfToFloat32(binary.LittleEndian.Uint16(data[offset+6:])),
	}
}

func TestRGBA16FloatLinearGlyphContrastCompensation(t *testing.T) {
	const rawByte = 128
	const rawCov = float32(rawByte) / 255.0 // 0.5019607843 (nearest R8Unorm to 0.5)
	rationalCov := func(k float32) float32 {
		return (rawCov * (k + 1)) / (rawCov*k + 1)
	}

	t.Run("small_black_glyph_14px_boosted_to_two_thirds", func(t *testing.T) {
		c := newTestContext(t)
		raster := newFakeRaster()
		raster.solid(1, 4, 4, rawByte)

		// Over transparent background: output alpha directly equals compensated coverage.
		var sc scene.Scene
		sc.Reset(8, 8, scene.Color{})
		sc.AddGlyph(scene.Glyph{
			Key:   scene.GlyphKey{Face: 1, Glyph: 1, Size: 14},
			X:     2,
			Y:     6,
			Color: black,
		})
		data := renderRGBA16FloatTestScene(t, c, &sc, raster)
		got := linearLightReadHalfRGBA(data, readbackStrideFor(8, 8), 3, 3)
		wantCov := rationalCov(1.0) // 256/383 ~= 0.6684073 (vs 2/3 ~= 0.6666667 for exact 0.5)
		if math.Abs(float64(got[3]-wantCov)) > 0.002 {
			t.Fatalf("14px black glyph alpha = %.6f, want %.6f (+/- 0.002)", got[3], wantCov)
		}
		if math.Abs(float64(got[3]-2.0/3.0)) > 0.003 {
			t.Fatalf("14px black glyph alpha = %.6f, expected near 2/3", got[3])
		}
		if got[0] != 0 || got[1] != 0 || got[2] != 0 {
			t.Fatalf("14px black glyph over transparent RGB = %v, want 0", got[:3])
		}

		// Over opaque white background: linear-light blend yields 1 - compensated coverage.
		var onWhite scene.Scene
		onWhite.Reset(8, 8, white)
		onWhite.AddGlyph(scene.Glyph{
			Key:   scene.GlyphKey{Face: 1, Glyph: 1, Size: 14},
			X:     2,
			Y:     6,
			Color: black,
		})
		whiteData := renderRGBA16FloatTestScene(t, c, &onWhite, raster)
		gotOnWhite := linearLightReadHalfRGBA(whiteData, readbackStrideFor(8, 8), 3, 3)
		wantGray := 1 - wantCov
		for ch := range 3 {
			if math.Abs(float64(gotOnWhite[ch]-wantGray)) > 0.002 {
				t.Errorf("14px black on white ch %d = %.6f, want %.6f", ch, gotOnWhite[ch], wantGray)
			}
		}
	})

	t.Run("mid_size_black_glyph_24px_half_ramp", func(t *testing.T) {
		c := newTestContext(t)
		raster := newFakeRaster()
		raster.solid(2, 4, 4, rawByte)
		var sc scene.Scene
		sc.Reset(8, 8, scene.Color{})
		sc.AddGlyph(scene.Glyph{
			Key:   scene.GlyphKey{Face: 1, Glyph: 2, Size: 24},
			X:     2,
			Y:     6,
			Color: black,
		})
		data := renderRGBA16FloatTestScene(t, c, &sc, raster)
		got := linearLightReadHalfRGBA(data, readbackStrideFor(8, 8), 3, 3)
		wantCov := rationalCov(0.5)
		if math.Abs(float64(got[3]-wantCov)) > 0.002 {
			t.Fatalf("24px black glyph alpha = %.6f, want %.6f (+/- 0.002)", got[3], wantCov)
		}
	})

	t.Run("large_black_glyph_32px_unchanged", func(t *testing.T) {
		c := newTestContext(t)
		raster := newFakeRaster()
		raster.solid(3, 4, 4, rawByte)
		var sc scene.Scene
		sc.Reset(8, 8, scene.Color{})
		sc.AddGlyph(scene.Glyph{
			Key:   scene.GlyphKey{Face: 1, Glyph: 3, Size: 32},
			X:     2,
			Y:     6,
			Color: black,
		})
		data := renderRGBA16FloatTestScene(t, c, &sc, raster)
		wantHalf := linearLightTestHalfBits(rawCov)
		assertLinearLightHalfPixel(t, data, readbackStrideFor(8, 8), 3, 3, [4]uint16{0, 0, 0, wantHalf}, 1)
	})

	t.Run("white_and_hdr_14px_glyphs_unchanged", func(t *testing.T) {
		c := newTestContext(t)
		raster := newFakeRaster()
		raster.solid(4, 4, 4, rawByte)
		wantRawHalf := linearLightTestHalfBits(rawCov)

		var scWhite scene.Scene
		scWhite.Reset(8, 8, scene.Color{})
		scWhite.AddGlyph(scene.Glyph{
			Key:   scene.GlyphKey{Face: 1, Glyph: 4, Size: 14},
			X:     2,
			Y:     6,
			Color: white,
		})
		dataWhite := renderRGBA16FloatTestScene(t, c, &scWhite, raster)
		assertLinearLightHalfPixel(t, dataWhite, readbackStrideFor(8, 8), 3, 3, [4]uint16{wantRawHalf, wantRawHalf, wantRawHalf, wantRawHalf}, 1)

		hdrCol := scene.Color{R: 2, G: 2, B: 2, A: 1}
		var scHDR scene.Scene
		scHDR.Reset(8, 8, scene.Color{})
		scHDR.AddGlyph(scene.Glyph{
			Key:   scene.GlyphKey{Face: 1, Glyph: 4, Size: 14},
			X:     2,
			Y:     6,
			Color: hdrCol,
		})
		dataHDR := renderRGBA16FloatTestScene(t, c, &scHDR, raster)
		linHDR := float32(extendedSRGBChannelToLinear(2))
		wantHDRHalf := linearLightTestHalfBits(linHDR * rawCov)
		assertLinearLightHalfPixel(t, dataHDR, readbackStrideFor(8, 8), 3, 3, [4]uint16{wantHDRHalf, wantHDRHalf, wantHDRHalf, wantRawHalf}, 2)
	})

	t.Run("black_geometric_mask_zero_distortion", func(t *testing.T) {
		c := newTestContext(t)
		mask := image.NewAlpha(image.Rect(0, 0, 4, 4))
		for i := range mask.Pix {
			mask.Pix[i] = rawByte
		}
		var sc scene.Scene
		sc.Reset(8, 8, scene.Color{})
		sc.AddMask(scene.Mask{Src: mask, Key: 910, X: 2, Y: 2, Color: black})
		data := renderRGBA16FloatTestScene(t, c, &sc, nil)
		wantRawHalf := linearLightTestHalfBits(rawCov)
		assertLinearLightHalfPixel(t, data, readbackStrideFor(8, 8), 3, 3, [4]uint16{0, 0, 0, wantRawHalf}, 1)
	})

	t.Run("small_black_glyph_with_rounded_clip_preserves_both_params", func(t *testing.T) {
		c := newTestContext(t)
		raster := newFakeRaster()
		raster.solid(6, 12, 12, rawByte)
		var sc scene.Scene
		sc.Reset(16, 16, scene.Color{})
		clipRect := scene.Rect{X: 2, Y: 2, W: 12, H: 12}
		sc.PushRoundedClip(clipRect, [4]float32{4, 4, 4, 4})
		sc.AddGlyph(scene.Glyph{
			Key:   scene.GlyphKey{Face: 1, Glyph: 6, Size: 14},
			X:     2,
			Y:     14,
			Color: black,
		})
		sc.PopClip()
		data := renderRGBA16FloatTestScene(t, c, &sc, raster)
		stride := readbackStrideFor(16, 16)
		center := linearLightReadHalfRGBA(data, stride, 8, 8)
		wantCov := rationalCov(1.0)
		if math.Abs(float64(center[3]-wantCov)) > 0.002 {
			t.Fatalf("clipped center alpha = %.6f, want %.6f", center[3], wantCov)
		}
		corner := linearLightReadHalfRGBA(data, stride, 2, 2)
		if corner[3] != 0 {
			t.Fatalf("rounded-clip exterior corner alpha = %.6f, want 0", corner[3])
		}
	})

	t.Run("encoded_srgb_and_display_p3_glyphs_bitwise_unchanged", func(t *testing.T) {
		c := newTestContext(t)
		raster := newFakeRaster()
		raster.solid(5, 4, 4, rawByte)
		for _, tc := range []struct {
			name  string
			space webgpu.SurfaceColorSpace
		}{
			{"srgb", webgpu.SurfaceColorSpaceSRGB},
			{"display_p3", webgpu.SurfaceColorSpaceDisplayP3},
		} {
			t.Run(tc.name, func(t *testing.T) {
				var scTransparent scene.Scene
				scTransparent.Reset(8, 8, scene.Color{})
				scTransparent.AddGlyph(scene.Glyph{
					Key:   scene.GlyphKey{Face: 1, Glyph: 5, Size: 14},
					X:     2,
					Y:     6,
					Color: black,
				})
				imgT := renderWithWorkingSpaceRaster(t, c, &scTransparent, raster, tc.space)
				if got := imgT.RGBAAt(3, 3); got != (color.RGBA{R: 0, G: 0, B: 0, A: rawByte}) {
					t.Fatalf("%s transparent bg pixel = %v, want {0 0 0 %d}", tc.name, got, rawByte)
				}

				var scWhite scene.Scene
				scWhite.Reset(8, 8, white)
				scWhite.AddGlyph(scene.Glyph{
					Key:   scene.GlyphKey{Face: 1, Glyph: 5, Size: 14},
					X:     2,
					Y:     6,
					Color: black,
				})
				imgW := renderWithWorkingSpaceRaster(t, c, &scWhite, raster, tc.space)
				// Over white: dst*(1-128/255) = 255 * 127/255 = 127 exactly.
				if got := imgW.RGBAAt(3, 3); got != (color.RGBA{R: 127, G: 127, B: 127, A: 255}) {
					t.Fatalf("%s white bg pixel = %v, want {127 127 127 255}", tc.name, got)
				}
			})
		}
	})
}
