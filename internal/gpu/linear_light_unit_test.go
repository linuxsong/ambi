package gpu

import (
	"image"
	"math"
	"strings"
	"testing"
	"unsafe"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
	"github.com/linuxsong/ambi/internal/scene"
)

func TestExtendedSRGBChannelToLinear(t *testing.T) {
	threshold := float32(0.04045)
	below := math.Nextafter32(threshold, 0)
	above := math.Nextafter32(threshold, 1)
	for _, tc := range []struct {
		name string
		in   float32
		want float64
	}{
		{"negative_hdr", -0.5, -0.214041140482},
		{"negative_linear", -0.02, -0.02 / 12.92},
		{"zero", 0, 0},
		{"positive_linear", 0.02, 0.02 / 12.92},
		{"below_threshold", below, float64(below) / 12.92},
		{"threshold", threshold, float64(threshold) / 12.92},
		{"above_threshold", above, math.Pow((float64(above)+0.055)/1.055, 2.4)},
		{"positive_hdr", 0.5, 0.214041140482},
		{"one", 1, 1},
		{"above_one", 2.5, 8.35472708085},
		{"finite_fp16_range", 10, 223.826279967},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := extendedSRGBChannelToLinear(tc.in)
			if math.IsNaN(got) || math.Abs(got-tc.want) > 2e-9*max(1, math.Abs(tc.want)) {
				t.Fatalf("extendedSRGBChannelToLinear(%v) = %.12g, want %.12g", tc.in, got, tc.want)
			}
		})
	}
	for _, in := range []float32{-10, -2.5, -above, -threshold, -below, -0.02, 0, 0.02, below, threshold, above, 2.5, 10} {
		positive := extendedSRGBChannelToLinear(in)
		negative := extendedSRGBChannelToLinear(-in)
		if positive != -negative || math.IsNaN(positive) || math.IsNaN(negative) {
			t.Fatalf("odd symmetry failed at %v: E(x)=%v E(-x)=%v", in, positive, negative)
		}
	}
}

func TestWorkingSpaceExtendedLinearAndLegacyClamp(t *testing.T) {
	in := scene.Color{R: -0.5, G: 2, B: 0.25, A: 0.5}
	got := colorForWorkingSpace(in, webgpu.SurfaceColorSpaceExtendedLinearSRGB)
	for i, channel := range []float32{got.R, got.G, got.B} {
		want := float32(extendedSRGBChannelToLinear([]float32{in.R, in.G, in.B}[i]))
		if channel != want {
			t.Errorf("linear channel %d = %v, want %v", i, channel, want)
		}
	}
	if got.A != in.A || got.R >= 0 || got.G <= 1 {
		t.Fatalf("extended linear conversion clamped color or changed alpha: %+v", got)
	}

	if got := srgbChannelToLinear(-0.5); got != 0 {
		t.Fatalf("legacy EOTF negative input = %v, want 0", got)
	}
	if got := linearChannelToSRGB(-1); got != 0 {
		t.Fatalf("legacy OETF negative input = %v, want 0", got)
	}
	if got := linearChannelToSRGB(2); got != 1 {
		t.Fatalf("legacy OETF HDR input = %v, want 1", got)
	}
	p3 := colorForWorkingSpace(scene.Color{R: -0.5, G: 2, B: 0.25, A: 1}, webgpu.SurfaceColorSpaceDisplayP3)
	for i, channel := range []float32{p3.R, p3.G, p3.B} {
		if math.IsNaN(float64(channel)) || channel < 0 || channel > 1 {
			t.Fatalf("legacy P3 channel %d escaped [0,1]: %+v", i, p3)
		}
	}
}

func TestPremulColorExtendedLinearHDRAndNonPositiveAlpha(t *testing.T) {
	in := scene.Color{R: 0.75, G: 0.25, B: -0.25, A: 0.5}
	got := premulColorForWorkingSpace(in, webgpu.SurfaceColorSpaceExtendedLinearSRGB)
	if got.R <= in.R || got.R <= 1 {
		t.Fatalf("HDR premultiplied red was clamped: %+v", got)
	}
	if got.G < 0 || got.B >= 0 {
		t.Fatalf("premultiplied channels do not preserve signed EOTF: %+v", got)
	}
	if bits := linearLightTestHalfBits(got.R); bits != 0x3d13 {
		t.Fatalf("HDR premultiplied red half = %#04x, want 0x3d13 (color %+v)", bits, got)
	}
	if got.A != in.A {
		t.Fatalf("alpha changed from %v to %v", in.A, got.A)
	}
	for _, alpha := range []float32{0, -0.5, float32(math.NaN())} {
		original := scene.Color{R: 0.75, G: 0.25, B: -0.25, A: alpha}
		actual := premulColorForWorkingSpace(original, webgpu.SurfaceColorSpaceExtendedLinearSRGB)
		if actual.R != original.R || actual.G != original.G || actual.B != original.B ||
			(math.IsNaN(float64(alpha)) && !math.IsNaN(float64(actual.A))) || (!math.IsNaN(float64(alpha)) && actual.A != alpha) {
			t.Fatalf("non-positive alpha input changed: got %+v want %+v", actual, original)
		}
	}
}

func linearLightTestHalfBits(value float32) uint16 {
	bits := math.Float32bits(value)
	sign := uint16(bits>>16) & 0x8000
	exponent := int((bits>>23)&0xff) - 127 + 15
	mantissa := bits & 0x7fffff
	if exponent <= 0 {
		return sign
	}
	if exponent >= 31 {
		return sign | 0x7c00
	}
	half := sign | uint16(exponent)<<10 | uint16(mantissa>>13)
	remainder := mantissa & 0x1fff
	if remainder > 0x1000 || (remainder == 0x1000 && half&1 != 0) {
		half++
	}
	return half
}

func TestPrepareRejectsInvalidFormatWorkingSpacePairs(t *testing.T) {
	c, _ := recordingContext(t)
	var sc scene.Scene
	sc.Reset(1, 1, scene.Color{})
	for _, tc := range []struct {
		format webgpu.TextureFormat
		space  webgpu.SurfaceColorSpace
		valid  bool
	}{
		{webgpu.TextureFormatRGBA16Float, webgpu.SurfaceColorSpaceExtendedLinearSRGB, true},
		{webgpu.TextureFormatRGBA16Float, webgpu.SurfaceColorSpaceSRGB, false},
		{webgpu.TextureFormatRGBA16Float, webgpu.SurfaceColorSpaceDisplayP3, false},
		{webgpu.TextureFormatRGBA8Unorm, webgpu.SurfaceColorSpaceSRGB, true},
		{webgpu.TextureFormatRGBA8Unorm, webgpu.SurfaceColorSpaceDisplayP3, true},
		{webgpu.TextureFormatRGBA8Unorm, webgpu.SurfaceColorSpaceExtendedLinearSRGB, false},
		{webgpu.TextureFormatBGRA8Unorm, webgpu.SurfaceColorSpaceSRGB, true},
		{webgpu.TextureFormatBGRA8Unorm, webgpu.SurfaceColorSpaceDisplayP3, true},
		{webgpu.TextureFormatBGRA8Unorm, webgpu.SurfaceColorSpaceExtendedLinearSRGB, false},
		{webgpu.TextureFormatRGBA32Float, webgpu.SurfaceColorSpaceExtendedLinearSRGB, false},
	} {
		err := c.prepare(&sc, nil, 1, 1, tc.format, tc.space)
		if tc.valid && err != nil {
			t.Errorf("prepare(format=%d, space=%d) rejected valid pair: %v", tc.format, tc.space, err)
		}
		if !tc.valid && (err == nil || !strings.Contains(err.Error(), "working space")) {
			t.Errorf("prepare(format=%d, space=%d) error = %v, want explicit working-space rejection", tc.format, tc.space, err)
		}
	}
}

func TestLinearImageOpcodesAndFlagEncoding(t *testing.T) {
	if imageColorSRGBToLinear != 3 || imageColorP3ToLinear != 4 {
		t.Fatalf("linear opcodes changed: sRGB=%d P3=%d", imageColorSRGBToLinear, imageColorP3ToLinear)
	}
	for _, tc := range []struct {
		src  scene.ColorSpace
		dst  webgpu.SurfaceColorSpace
		want uint8
	}{
		{scene.ColorSpaceSRGB, webgpu.SurfaceColorSpaceSRGB, 0},
		{scene.ColorSpaceSRGB, webgpu.SurfaceColorSpaceDisplayP3, 1},
		{scene.ColorSpaceDisplayP3, webgpu.SurfaceColorSpaceSRGB, 2},
		{scene.ColorSpaceDisplayP3, webgpu.SurfaceColorSpaceDisplayP3, 0},
		{scene.ColorSpaceSRGB, webgpu.SurfaceColorSpaceExtendedLinearSRGB, 3},
		{scene.ColorSpace(99), webgpu.SurfaceColorSpaceExtendedLinearSRGB, 3},
		{scene.ColorSpaceDisplayP3, webgpu.SurfaceColorSpaceExtendedLinearSRGB, 4},
	} {
		if got := resolveImageColorXform(tc.src, tc.dst); got != tc.want {
			t.Errorf("resolveImageColorXform(%d, %d) = %d, want %d", tc.src, tc.dst, got, tc.want)
		}
	}
	for _, tc := range []struct {
		opcode uint8
		want   float32
	}{
		{0, 0x0f | 1<<4 | 1<<5 | 0x0f<<10 | 1<<14},
		{1, 0x0f | 1<<4 | 1<<5 | 1<<6 | 0x0f<<10 | 1<<14},
		{2, 0x0f | 1<<4 | 1<<5 | 2<<6 | 0x0f<<10 | 1<<14},
		{3, 0x0f | 1<<4 | 1<<5 | 3<<6 | 0x0f<<10 | 1<<14},
		{4, 0x0f | 1<<4 | 1<<5 | 4<<6 | 0x0f<<10 | 1<<14},
	} {
		got := encodeAffineImageFlags(0x0f, true, tc.opcode, 0x0f, true)
		if got != tc.want || got >= 32768 || float32(uint32(got)) != got {
			t.Errorf("opcode %d flags = %v (%#x), want %v (%#x)", tc.opcode, got, uint32(got), tc.want, uint32(tc.want))
		}
	}
}

func TestLinearLightInstanceAndSceneLayoutGuards(t *testing.T) {
	for _, tc := range []struct {
		name string
		got  uintptr
		want uintptr
	}{
		{"Quad", unsafe.Sizeof(quadInstance{}), 96},
		{"Glyph", unsafe.Sizeof(glyphInstance{}), 48},
		{"GradMask", unsafe.Sizeof(gradMaskInstance{}), 80},
		{"Shadow", unsafe.Sizeof(shadowInstance{}), 64},
		{"Image", unsafe.Sizeof(imageInstance{}), 144},
		{"Layer", unsafe.Sizeof(layerInstance{}), 80},
		{"scene.Color", unsafe.Sizeof(scene.Color{}), 16},
		{"scene.Image", unsafe.Sizeof(scene.Image{}), 104},
		{"scene.GradMask", unsafe.Sizeof(scene.GradMask{}), 72},
		{"scene.GlyphKey", unsafe.Sizeof(scene.GlyphKey{}), 16},
	} {
		if tc.got != tc.want {
			t.Errorf("unsafe.Sizeof(%s) = %d, want %d", tc.name, tc.got, tc.want)
		}
	}
}

func TestGlyphLinearContrastBounds(t *testing.T) {
	nan := float32(math.NaN())
	posInf := float32(math.Inf(1))
	negInf := float32(math.Inf(-1))
	negLumaPosCol := scene.Color{R: 0.5, G: 0.1, B: -0.5, A: 1}
	negLumaPosWant := float32(1.0 - (0.2126*0.5+0.7152*0.1+0.0722*(-0.5))/0.5)

	cases := []struct {
		name   string
		col    scene.Color
		sizePx float32
		want   float32
	}{
		{"black_12px", scene.Color{R: 0, G: 0, B: 0, A: 1}, 12, 1},
		{"black_16px", scene.Color{R: 0, G: 0, B: 0, A: 1}, 16, 1},
		{"black_24px_ramp", scene.Color{R: 0, G: 0, B: 0, A: 1}, 24, 0.5},
		{"black_32px_zero", scene.Color{R: 0, G: 0, B: 0, A: 1}, 32, 0},
		{"black_48px_zero", scene.Color{R: 0, G: 0, B: 0, A: 1}, 48, 0},
		{"dark_gray_l025_16px", scene.Color{R: 0.25, G: 0.25, B: 0.25, A: 1}, 16, 0.5},
		{"dark_gray_l025_24px", scene.Color{R: 0.25, G: 0.25, B: 0.25, A: 1}, 24, 0.25},
		{"light_gray_l050_zero", scene.Color{R: 0.5, G: 0.5, B: 0.5, A: 1}, 16, 0},
		{"white_l100_zero", scene.Color{R: 1, G: 1, B: 1, A: 1}, 14, 0},
		{"hdr_l200_zero", scene.Color{R: 2, G: 2, B: 2, A: 1}, 14, 0},
		{"extended_negative_channel_nonneg_luma", negLumaPosCol, 16, negLumaPosWant},
		{"extended_negative_luma_clamped_zero", scene.Color{R: -0.5, G: -0.2, B: 0.1, A: 1}, 16, 1},
		{"nan_r_guard", scene.Color{R: nan, G: 0, B: 0, A: 1}, 14, 0},
		{"nan_g_guard", scene.Color{R: 0, G: nan, B: 0, A: 1}, 14, 0},
		{"nan_b_guard", scene.Color{R: 0, G: 0, B: nan, A: 1}, 14, 0},
		{"pos_inf_r_guard", scene.Color{R: posInf, G: 0, B: 0, A: 1}, 14, 0},
		{"neg_inf_g_guard", scene.Color{R: 0, G: negInf, B: 0, A: 1}, 14, 0},
		{"pos_inf_b_guard", scene.Color{R: 0, G: 0, B: posInf, A: 1}, 14, 0},
		{"size_zero_guard", scene.Color{R: 0, G: 0, B: 0, A: 1}, 0, 0},
		{"size_negative_guard", scene.Color{R: 0, G: 0, B: 0, A: 1}, -1, 0},
		{"size_nan_guard", scene.Color{R: 0, G: 0, B: 0, A: 1}, nan, 0},
		{"size_pos_inf_guard", scene.Color{R: 0, G: 0, B: 0, A: 1}, posInf, 0},
		{"size_neg_inf_guard", scene.Color{R: 0, G: 0, B: 0, A: 1}, negInf, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := glyphLinearContrast(tc.col, tc.sizePx)
			if math.IsNaN(float64(got)) || math.Abs(float64(got-tc.want)) > 1e-6 {
				t.Fatalf("glyphLinearContrast(%+v, %v) = %v, want %v", tc.col, tc.sizePx, got, tc.want)
			}
		})
	}
}

type linearToneBucketRaster struct {
	*fakeRaster
}

func (*linearToneBucketRaster) GlyphToneBuckets(uint32) bool { return true }

func TestGlyphLinearToneSuppressionAndEviction(t *testing.T) {
	t.Run("linear_space_forces_tone_zero_and_eviction_keeps_active", func(t *testing.T) {
		c, _ := recordingContext(t)
		c.atlas.initial, c.atlas.max = 32, 32
		base := newFakeRaster()
		base.solid(1, 14, 14, 128)
		base.solid(2, 14, 14, 128)
		base.solid(3, 14, 14, 128)
		base.solid(4, 14, 14, 128)
		base.solid(5, 14, 14, 128)
		r := &linearToneBucketRaster{fakeRaster: base}

		// Prime the atlas with 4 glyphs filling the 32x32 atlas (each cell 15x15).
		var warm scene.Scene
		warm.Reset(64, 64, scene.Color{})
		for id := uint32(1); id <= 4; id++ {
			warm.AddGlyph(scene.Glyph{
				Key:   scene.GlyphKey{Face: 1, Glyph: id, Size: 14},
				X:     float32(id * 8),
				Y:     20,
				Color: white, // Would take Tone=3 in encoded spaces.
			})
		}
		if err := c.prepare(&warm, r, 64, 64, webgpu.TextureFormatRGBA16Float, webgpu.SurfaceColorSpaceExtendedLinearSRGB); err != nil {
			t.Fatalf("warm prepare: %v", err)
		}
		for k := range r.calls {
			if k.Tone != 0 {
				t.Fatalf("linear working space rasterized non-zero tone key %+v", k)
			}
		}
		if len(c.atlas.entries) != 4 {
			t.Fatalf("warm atlas entries = %d, want 4", len(c.atlas.entries))
		}

		// Next frame draws white + black glyph 1 (must share Tone=0) plus new glyph 5,
		// triggering evictGlyphsMode with workingSpace == ExtendedLinearSRGB.
		var sc scene.Scene
		sc.Reset(64, 64, scene.Color{})
		sc.AddGlyph(scene.Glyph{Key: scene.GlyphKey{Face: 1, Glyph: 1, Size: 14}, X: 2, Y: 20, Color: white})
		sc.AddGlyph(scene.Glyph{Key: scene.GlyphKey{Face: 1, Glyph: 1, Size: 14}, X: 18, Y: 20, Color: black})
		sc.AddGlyph(scene.Glyph{Key: scene.GlyphKey{Face: 1, Glyph: 5, Size: 14}, X: 34, Y: 20, Color: black})

		callsBefore := r.calls[scene.GlyphKey{Face: 1, Glyph: 1, Size: 14, Tone: 0}]
		if err := c.prepare(&sc, r, 64, 64, webgpu.TextureFormatRGBA16Float, webgpu.SurfaceColorSpaceExtendedLinearSRGB); err != nil {
			t.Fatalf("evicting prepare: %v", err)
		}
		if c.Stats().AtlasEvictions == 0 {
			t.Fatal("expected atlas eviction to trigger")
		}
		k1 := scene.GlyphKey{Face: 1, Glyph: 1, Size: 14, Tone: 0}
		if r.calls[k1] != callsBefore {
			t.Fatalf("active glyph 1 was re-rasterized after eviction: calls=%d want %d", r.calls[k1], callsBefore)
		}
		if _, ok := c.atlas.entries[k1]; !ok {
			t.Fatalf("eviction dropped active linear glyph %+v", k1)
		}
		for k := range c.atlas.entries {
			if k.Tone != 0 {
				t.Fatalf("unexpected non-zero tone entry %+v in linear working space", k)
			}
		}
		if len(c.glyphData) != 3 {
			t.Fatalf("glyphData len = %d, want 3", len(c.glyphData))
		}
		if c.glyphData[0].uv[3] != 0 {
			t.Fatalf("white glyph uv[3] = %v, want 0", c.glyphData[0].uv[3])
		}
		if c.glyphData[1].uv[3] != 1 {
			t.Fatalf("14px black glyph uv[3] = %v, want 1", c.glyphData[1].uv[3])
		}
		if c.glyphData[2].uv[3] != 1 {
			t.Fatalf("14px black glyph 5 uv[3] = %v, want 1", c.glyphData[2].uv[3])
		}

		// Direct evictGlyphsMode call keeps active Tone=0 linear glyphs and
		// emits uv[3]==0 for every atlas-copy redraw instance.
		c.cache.frame++
		if err := c.evictGlyphsMode(&sc, r, nil, webgpu.SurfaceColorSpaceExtendedLinearSRGB); err != nil {
			t.Fatalf("direct evictGlyphsMode: %v", err)
		}
		if len(c.glyphData) == 0 {
			t.Fatal("direct evictGlyphsMode produced 0 redraw instances")
		}
		for i, inst := range c.glyphData {
			if inst.uv[3] != 0 {
				t.Fatalf("atlas redraw instance %d uv[3] = %v, want 0", i, inst.uv[3])
			}
		}
		if _, ok := c.atlas.entries[k1]; !ok {
			t.Fatalf("direct evictGlyphsMode dropped active linear glyph %+v", k1)
		}
	})

	t.Run("encoded_spaces_preserve_tone_buckets_and_zero_contrast", func(t *testing.T) {
		for _, tc := range []struct {
			name  string
			space webgpu.SurfaceColorSpace
		}{
			{"srgb", webgpu.SurfaceColorSpaceSRGB},
			{"display_p3", webgpu.SurfaceColorSpaceDisplayP3},
		} {
			t.Run(tc.name, func(t *testing.T) {
				c, _ := recordingContext(t)
				base := newFakeRaster()
				base.solid(1, 8, 8, 128)
				r := &linearToneBucketRaster{fakeRaster: base}
				var sc scene.Scene
				sc.Reset(64, 64, scene.Color{})
				sc.AddGlyph(scene.Glyph{Key: scene.GlyphKey{Face: 1, Glyph: 1, Size: 14}, X: 2, Y: 20, Color: black})
				sc.AddGlyph(scene.Glyph{Key: scene.GlyphKey{Face: 1, Glyph: 1, Size: 14}, X: 18, Y: 20, Color: white})
				if err := c.prepare(&sc, r, 64, 64, webgpu.TextureFormatRGBA8Unorm, tc.space); err != nil {
					t.Fatalf("prepare: %v", err)
				}
				k0 := scene.GlyphKey{Face: 1, Glyph: 1, Size: 14, Tone: 0}
				k3 := scene.GlyphKey{Face: 1, Glyph: 1, Size: 14, Tone: 3}
				if _, ok := c.atlas.entries[k0]; !ok {
					t.Fatalf("missing Tone=0 entry in %s", tc.name)
				}
				if _, ok := c.atlas.entries[k3]; !ok {
					t.Fatalf("missing Tone=3 entry in %s", tc.name)
				}
				for i, inst := range c.glyphData {
					if inst.uv[3] != 0 {
						t.Fatalf("encoded %s glyph %d uv[3] = %v, want 0", tc.name, i, inst.uv[3])
					}
				}
				c.cache.frame++
				if err := c.evictGlyphsMode(&sc, r, nil, tc.space); err != nil {
					t.Fatalf("evictGlyphsMode: %v", err)
				}
				if _, ok := c.atlas.entries[k3]; !ok {
					t.Fatalf("evictGlyphsMode dropped Tone=3 entry in %s", tc.name)
				}
			})
		}
	})
}

func TestLinearMasksZeroContrast(t *testing.T) {
	c, _ := recordingContext(t)
	mask := image.NewAlpha(image.Rect(0, 0, 4, 4))
	for i := range mask.Pix {
		mask.Pix[i] = 128
	}
	raster := newFakeRaster()
	raster.solid(1, 4, 4, 128)
	var sc scene.Scene
	sc.Reset(32, 32, scene.Color{})
	sc.AddMask(scene.Mask{Src: mask, Key: 701, X: 2, Y: 2, Color: black})
	sc.AddMask(scene.Mask{Src: mask, Key: 702, X: 10, Y: 2, Color: scene.Color{R: 0.1, G: 0.1, B: 0.1, A: 0.5}})
	sc.AddGlyph(scene.Glyph{Key: scene.GlyphKey{Face: 1, Glyph: 1, Size: 14}, X: 2, Y: 20, Color: black})

	if err := c.prepare(&sc, raster, 32, 32, webgpu.TextureFormatRGBA16Float, webgpu.SurfaceColorSpaceExtendedLinearSRGB); err != nil {
		t.Fatalf("prepare: %v", err)
	}
	if len(c.maskData) != 2 {
		t.Fatalf("maskData len = %d, want 2", len(c.maskData))
	}
	for i, inst := range c.maskData {
		if inst.uv[3] != 0 {
			t.Fatalf("CmdMasks instance %d uv[3] = %v, want 0", i, inst.uv[3])
		}
	}
	if len(c.glyphData) != 1 || c.glyphData[0].uv[3] != 1 {
		t.Fatalf("positive control glyph uv[3] = %+v, want 1", c.glyphData)
	}
}
