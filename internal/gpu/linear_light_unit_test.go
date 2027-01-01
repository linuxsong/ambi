package gpu

import (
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
