package gpu

import (
	"math"
	"testing"
	"unsafe"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
	"github.com/linuxsong/ambi/internal/scene"
)

func TestImageInstanceLayout(t *testing.T) {
	if got := unsafe.Sizeof(imageInstance{}); got != 96 {
		t.Fatalf("unsafe.Sizeof(imageInstance{}) = %d, want 96", got)
	}
	if imageStride != 96 {
		t.Fatalf("imageStride = %d, want 96", imageStride)
	}
	var inst imageInstance
	offsets := []struct {
		name string
		got  uintptr
		want uintptr
	}{
		{"rect", unsafe.Offsetof(inst.rect), 0},
		{"radii", unsafe.Offsetof(inst.radii), 16},
		{"params", unsafe.Offsetof(inst.params), 32},
		{"srcUV", unsafe.Offsetof(inst.srcUV), 48},
		{"clampUV", unsafe.Offsetof(inst.clampUV), 64},
		{"xform", unsafe.Offsetof(inst.xform), 80},
	}
	for _, tc := range offsets {
		if tc.got != tc.want {
			t.Fatalf("offsetof(imageInstance.%s) = %d, want %d", tc.name, tc.got, tc.want)
		}
	}
}

func TestImageFlagsEncoding(t *testing.T) {
	for mask := range uint8(16) {
		for _, nearest := range []bool{false, true} {
			for _, affine := range []bool{false, true} {
				for xform := range uint8(4) {
					encoded := encodeImageFlags(mask, nearest, affine, xform)
					// Must be an exact non-negative integer well below 2^24.
					if encoded < 0 || encoded >= 1024 || float32(uint32(encoded)) != encoded {
						t.Fatalf("flags not exact integer float32: mask=%d nearest=%v affine=%v xform=%d -> %v", mask, nearest, affine, xform, encoded)
					}
					bits := uint32(encoded)
					if bits&0x0f != uint32(mask) {
						t.Fatalf("clipEdgeMask mismatch: got %d want %d", bits&0x0f, mask)
					}
					if ((bits & (1 << imageFlagNearestShift)) != 0) != nearest {
						t.Fatalf("nearest mismatch for bits=%d", bits)
					}
					if ((bits & (1 << imageFlagAffineShift)) != 0) != affine {
						t.Fatalf("hasAffine mismatch for bits=%d", bits)
					}
					if (bits>>imageFlagColorShift)&0x0f != uint32(xform) {
						t.Fatalf("colorXform mismatch for bits=%d", bits)
					}
				}
			}
		}
	}

	// Verify colorXform resolution including unknown ColorSpace fallback to sRGB.
	cases := []struct {
		src  scene.ColorSpace
		dst  webgpu.SurfaceColorSpace
		want uint8
	}{
		{scene.ColorSpaceSRGB, webgpu.SurfaceColorSpaceSRGB, imageColorPassthrough},
		{scene.ColorSpaceDisplayP3, webgpu.SurfaceColorSpaceDisplayP3, imageColorPassthrough},
		{scene.ColorSpaceSRGB, webgpu.SurfaceColorSpaceDisplayP3, imageColorSRGBToP3},
		{scene.ColorSpaceDisplayP3, webgpu.SurfaceColorSpaceSRGB, imageColorP3ToSRGB},
		{scene.ColorSpace(99), webgpu.SurfaceColorSpaceSRGB, imageColorPassthrough},
		{scene.ColorSpace(99), webgpu.SurfaceColorSpaceDisplayP3, imageColorSRGBToP3},
	}
	for _, tc := range cases {
		if got := resolveImageColorXform(tc.src, tc.dst); got != tc.want {
			t.Fatalf("resolveImageColorXform(%d, %d) = %d, want %d", tc.src, tc.dst, got, tc.want)
		}
	}
}

func mat3Inv(m [3][3]float64) [3][3]float64 {
	det := m[0][0]*(m[1][1]*m[2][2]-m[1][2]*m[2][1]) -
		m[0][1]*(m[1][0]*m[2][2]-m[1][2]*m[2][0]) +
		m[0][2]*(m[1][0]*m[2][1]-m[1][1]*m[2][0])
	return [3][3]float64{
		{
			(m[1][1]*m[2][2] - m[1][2]*m[2][1]) / det,
			(m[0][2]*m[2][1] - m[0][1]*m[2][2]) / det,
			(m[0][1]*m[1][2] - m[0][2]*m[1][1]) / det,
		},
		{
			(m[1][2]*m[2][0] - m[1][0]*m[2][2]) / det,
			(m[0][0]*m[2][2] - m[0][2]*m[2][0]) / det,
			(m[0][2]*m[1][0] - m[0][0]*m[1][2]) / det,
		},
		{
			(m[1][0]*m[2][1] - m[1][1]*m[2][0]) / det,
			(m[0][1]*m[2][0] - m[0][0]*m[2][1]) / det,
			(m[0][0]*m[1][1] - m[0][1]*m[1][0]) / det,
		},
	}
}

func mat3Mul(a, b [3][3]float64) [3][3]float64 {
	var r [3][3]float64
	for i := range 3 {
		for j := range 3 {
			r[i][j] = a[i][0]*b[0][j] + a[i][1]*b[1][j] + a[i][2]*b[2][j]
		}
	}
	return r
}

func rgbToXYZMatrix(rx, ry, gx, gy, bx, by, wx, wy float64) [3][3]float64 {
	col := [3][3]float64{
		{rx / ry, gx / gy, bx / by},
		{1, 1, 1},
		{(1 - rx - ry) / ry, (1 - gx - gy) / gy, (1 - bx - by) / by},
	}
	inv := mat3Inv(col)
	whiteXYZ := [3]float64{wx / wy, 1, (1 - wx - wy) / wy}
	var s [3]float64
	for i := range 3 {
		s[i] = inv[i][0]*whiteXYZ[0] + inv[i][1]*whiteXYZ[1] + inv[i][2]*whiteXYZ[2]
	}
	return [3][3]float64{
		{col[0][0] * s[0], col[0][1] * s[1], col[0][2] * s[2]},
		{col[1][0] * s[0], col[1][1] * s[1], col[1][2] * s[2]},
		{col[2][0] * s[0], col[2][1] * s[1], col[2][2] * s[2]},
	}
}

func TestColorXformD65MatricesAndRoundtrip(t *testing.T) {
	srgbToXYZ := rgbToXYZMatrix(0.64, 0.33, 0.30, 0.60, 0.15, 0.06, 0.3127, 0.3290)
	p3ToXYZ := rgbToXYZMatrix(0.68, 0.32, 0.265, 0.69, 0.15, 0.06, 0.3127, 0.3290)
	derivedS2P := mat3Mul(mat3Inv(p3ToXYZ), srgbToXYZ)
	derivedP2S := mat3Mul(mat3Inv(srgbToXYZ), p3ToXYZ)

	shaderS2P := [3][3]float64{
		{0.82246197, 0.17753803, 0.0},
		{0.03319420, 0.96680580, 0.0},
		{0.01708263, 0.07239744, 0.91051993},
	}
	shaderP2S := [3][3]float64{
		{1.22494018, -0.22494018, 0.0},
		{-0.04205695, 1.04205695, 0.0},
		{-0.01963755, -0.07863605, 1.09827360},
	}

	for i := range 3 {
		var s2pSum, p2sSum float64
		for j := range 3 {
			s2pSum += shaderS2P[i][j]
			p2sSum += shaderP2S[i][j]
			if d := math.Abs(shaderS2P[i][j] - derivedS2P[i][j]); d > 1e-6 {
				t.Fatalf("sRGB->P3[%d][%d] = %.8f, CIE derived %.8f (diff=%.2e)", i, j, shaderS2P[i][j], derivedS2P[i][j], d)
			}
			if d := math.Abs(shaderP2S[i][j] - derivedP2S[i][j]); d > 1e-6 {
				t.Fatalf("P3->sRGB[%d][%d] = %.8f, CIE derived %.8f (diff=%.2e)", i, j, shaderP2S[i][j], derivedP2S[i][j], d)
			}
		}
		if math.Abs(s2pSum-1) > 1e-7 || math.Abs(p2sSum-1) > 1e-7 {
			t.Fatalf("matrix row %d sum != 1: s2p=%.9f p2s=%.9f", i, s2pSum, p2sSum)
		}
	}

	rt := mat3Mul(shaderP2S, shaderS2P)
	for i := range 3 {
		for j := range 3 {
			want := 0.0
			if i == j {
				want = 1.0
			}
			if d := math.Abs(rt[i][j] - want); d > 1e-6 {
				t.Fatalf("roundtrip[%d][%d] = %.8f, want %.1f (diff=%.2e)", i, j, rt[i][j], want, d)
			}
		}
	}
}

func TestAffineTileSharedSplitsPopcountOne(t *testing.T) {
	// Test multiple source dimensions, fractional SrcRects, and destination scales
	// including cases where narrow edge tiles collapse to zero local width.
	configs := []struct {
		srcW, srcH int
		step       int
		sx0, sy0   float64
		sx1, sy1   float64
		dstW, dstH float32
	}{
		{600, 300, 254, 0, 0, 600, 300, 360, 180},
		{1020, 777, 254, 17.3, 41.7, 991.6, 750.2, 513.7, 297.3},
		{8200, 1025, 254, 0, 0, 8200, 1025, 1920.5, 431.25},
		{600, 300, 62, 0.25, 0.75, 599.5, 299.25, 127.3, 63.7},
		{2000, 2000, 254, 100, 100, 1900, 1900, 1.5, 1.5},
	}

	tileOwns := func(p tileDrawPlan, lx, ly float32) bool {
		m := p.clipEdgeMask
		return (m&imageClipLeft == 0 || lx >= p.localBounds[0]) &&
			(m&imageClipRight == 0 || lx < p.localBounds[2]) &&
			(m&imageClipTop == 0 || ly >= p.localBounds[1]) &&
			(m&imageClipBottom == 0 || ly < p.localBounds[3])
	}

	for idx, cfg := range configs {
		grid := tileGridSpec{
			srcW: cfg.srcW, srcH: cfg.srcH, step: cfg.step,
			cols: (cfg.srcW + cfg.step - 1) / cfg.step,
			rows: (cfg.srcH + cfg.step - 1) / cfg.step,
			sx0:  cfg.sx0, sy0: cfg.sy0, sx1: cfg.sx1, sy1: cfg.sy1,
			dstX: 12.5, dstY: -7.25, dstW: float64(cfg.dstW), dstH: float64(cfg.dstH),
			wholeW: cfg.dstW, wholeH: cfg.dstH,
		}
		xSpans := planTileAxisSpans(cfg.srcW, cfg.step, cfg.sx0, cfg.sx1, grid.dstX, grid.dstW, 0, 4096, false, nil)
		ySpans := planTileAxisSpans(cfg.srcH, cfg.step, cfg.sy0, cfg.sy1, grid.dstY, grid.dstH, 0, 4096, false, nil)
		plans := appendTilePlans(nil, grid, xSpans, ySpans, false)
		if len(plans) == 0 {
			t.Fatalf("cfg %d produced 0 plans", idx)
		}

		// Collect every split coordinate and test its ULP neighborhood [-2..+2].
		xs := make([]float32, 0, len(xSpans)*2)
		for _, s := range xSpans {
			xs = append(xs, s.local0, s.local1)
		}
		ys := make([]float32, 0, len(ySpans)*2)
		for _, s := range ySpans {
			ys = append(ys, s.local0, s.local1)
		}
		xs = append(xs, cfg.dstW*0.5)
		ys = append(ys, cfg.dstH*0.5)

		for _, xBase := range xs {
			x := xBase
			for range 2 {
				x = math.Nextafter32(x, -1)
			}
			for range 5 {
				for _, yBase := range ys {
					y := yBase
					for range 2 {
						y = math.Nextafter32(y, -1)
					}
					for range 5 {
						// Even outside [0, wholeW]x[0, wholeH], every point in the
						// plane must be claimed by exactly one tile (outer SDF handles
						// exterior fade consistently across the shared whole frame).
						pop := 0
						for _, p := range plans {
							if tileOwns(p, x, y) {
								pop++
							}
						}
						if pop != 1 {
							t.Fatalf("cfg %d at (%g, %g): popcount=%d, want 1 (plans=%d)", idx, x, y, pop, len(plans))
						}
						y = math.Nextafter32(y, float32(math.Inf(1)))
					}
				}
				x = math.Nextafter32(x, float32(math.Inf(1)))
			}
		}
	}
}
