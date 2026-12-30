package gpu

import (
	"image"
	"math"
	"testing"
	"unsafe"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
	"github.com/linuxsong/ambi/internal/gpu/webgputest"
	"github.com/linuxsong/ambi/internal/platform"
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
				for xform := range uint8(16) {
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

func makeRotSkewMatrix(deg, skewDeg float64) [4]float32 {
	rad := deg * math.Pi / 180
	c, s := math.Cos(rad), math.Sin(rad)
	k := math.Tan(skewDeg * math.Pi / 180)
	// R(deg) * SkewX(skewDeg) = [c, c*k - s; s, s*k + c]
	return [4]float32{float32(c), float32(c*k - s), float32(s), float32(s*k + c)}
}

func TestAffineBoxCertifiedEnvelopeCounterexamples(t *testing.T) {
	// Verify all four counterexamples plus a regular rotation matrix produce
	// certified boxes covering every screen-space corner and both FMA/non-FMA
	// determinant candidates without underestimating residual error.
	rotSkew := makeRotSkewMatrix(37, 89.90)
	cases := []struct {
		name        string
		rect        [4]float32
		local       [4]float32
		m           [4]float32
		mask        uint8
		vpW, vpH    int
		wantBarrier bool
	}{
		{
			name:  "diag_1000_001",
			rect:  [4]float32{10, 20, 600, 300},
			local: [4]float32{254, 0, 508, 254},
			m:     [4]float32{1000, 0, 0, 0.01},
			mask:  imageClipLeft | imageClipRight | imageClipBottom,
			vpW:   800, vpH: 400,
		},
		{
			name:  "near_singular_w16000",
			rect:  [4]float32{5, 5, 16000, 128},
			local: [4]float32{4000, 0, 8000, 128},
			m:     [4]float32{0.72650236, 0.72512656, 0.68716395, 0.68861556},
			mask:  imageClipLeft | imageClipRight,
			vpW:   1024, vpH: 1024,
		},
		{
			name:  "cond_1e6_params_w_det",
			rect:  [4]float32{20, 20, 512, 256},
			local: [4]float32{254, 0, 508, 254},
			m:     [4]float32{1.37, 1.6303, 1.1371, 1.3531498},
			mask:  imageClipLeft | imageClipRight | imageClipBottom,
			vpW:   1024, vpH: 1024,
			wantBarrier: true,
		},
		{
			name:  "rot37_skew89_90",
			rect:  [4]float32{10, 10, 512, 200},
			local: [4]float32{254, 0, 508, 200},
			m:     rotSkew,
			mask:  imageClipLeft | imageClipRight,
			vpW:   1024, vpH: 1024,
			wantBarrier: true,
		},
		{
			name:  "three_contraction_same_sign_1",
			rect:  [4]float32{10, 10, 512, 256},
			local: [4]float32{254, 0, 508, 254},
			m:     [4]float32{4.1041484, 4.3014035, 9.108707, 9.546533},
			mask:  imageClipLeft | imageClipRight | imageClipBottom,
			vpW:   1024, vpH: 1024,
			wantBarrier: true,
		},
		{
			name:  "three_contraction_same_sign_2",
			rect:  [4]float32{10, 10, 512, 256},
			local: [4]float32{254, 0, 508, 254},
			m:     [4]float32{0.53770238, 1.0820836, 1.416487, 2.850586},
			mask:  imageClipLeft | imageClipRight | imageClipBottom,
			vpW:   1024, vpH: 1024,
		},
		{
			name:  "rho1_fma_contraction",
			rect:  [4]float32{10, 10, 512, 256},
			local: [4]float32{254, 0, 508, 254},
			m:     [4]float32{2.5376036, 4.8964205, 5.912582, 11.408692},
			mask:  imageClipLeft | imageClipRight | imageClipBottom,
			vpW:   1024, vpH: 1024,
		},
		{
			name:  "whole_clip_large_neg_origin",
			rect:  [4]float32{-169999504, 100, 100000, 200},
			local: [4]float32{99900, 0, 100000, 200},
			m:     [4]float32{1700, 0, 0, 1.7},
			mask:  imageClipLeft,
			vpW:   512, vpH: 500,
			wantBarrier: true,
		},
		{
			name:  "whole_clip_large_pos_origin",
			rect:  [4]float32{1073741824, -536869920, 536871232, 536870432},
			local: [4]float32{536870400, 536869920, 536871232, 536870432},
			m:     [4]float32{-1, -1, 0, 1},
			mask:  imageClipLeft | imageClipTop,
			vpW:   512, vpH: 512,
			wantBarrier: true,
		},
		{
			name:  "regular_rot45_tight",
			rect:  [4]float32{100, 40, 600, 300},
			local: [4]float32{254, 0, 508, 254},
			m:     [4]float32{0.70710677, -0.70710677, 0.70710677, 0.70710677},
			mask:  imageClipLeft | imageClipRight | imageClipBottom,
			vpW:   1024, vpH: 1024,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			box, slack, barrier, ok := affineBoxAndSlack(tc.rect, tc.local, tc.m, tc.mask, tc.vpW, tc.vpH)
			if !ok {
				t.Fatalf("affineBoxAndSlack rejected valid matrix %+v", tc.m)
			}
			if tc.wantBarrier && !barrier {
				t.Fatalf("expected barrier=true for ill-conditioned matrix, got slack=%v", slack)
			}
			if tc.name == "regular_rot45_tight" && barrier {
				t.Fatalf("regular rot45 unexpectedly escalated to barrier")
			}
			// Every true screen corner of localBounds must lie inside the box.
			for _, pt := range [4][2]float64{
				{float64(tc.local[0]), float64(tc.local[1])},
				{float64(tc.local[2]), float64(tc.local[1])},
				{float64(tc.local[0]), float64(tc.local[3])},
				{float64(tc.local[2]), float64(tc.local[3])},
			} {
				px := float64(tc.rect[0]) + float64(tc.m[0])*pt[0] + float64(tc.m[1])*pt[1]
				py := float64(tc.rect[1]) + float64(tc.m[2])*pt[0] + float64(tc.m[3])*pt[1]
				if px < box.x0-slack || px > box.x1+slack || py < box.y0-slack || py > box.y1+slack {
					t.Fatalf("corner (%g,%g)->(%g,%g) escaped box=%+v slack=%g", pt[0], pt[1], px, py, box, slack)
				}
			}
			// All three legal IEEE-754 float32 determinant contractions must be bounded inside box.
			detNon := (tc.m[0] * tc.m[3]) - (tc.m[1] * tc.m[2])
			detFMA1 := float32(math.FMA(float64(tc.m[0]), float64(tc.m[3]), -float64(tc.m[1]*tc.m[2])))
			detFMA2 := float32(math.FMA(-float64(tc.m[1]), float64(tc.m[2]), float64(tc.m[0]*tc.m[3])))
			for _, det := range []float32{detNon, detFMA1, detFMA2} {
				r := evalAffineBoxF32(tc.rect, tc.local, tc.m, tc.mask, float32(tc.vpW), float32(tc.vpH), det)
				if !r.valid {
					continue
				}
				if r.box.x0 < box.x0 || r.box.y0 < box.y0 || r.box.x1 > box.x1 || r.box.y1 > box.y1 {
					t.Fatalf("union box %+v failed to cover candidate det=%g box=%+v", box, det, r.box)
				}
			}
		})
	}
	// Singular matrix is cleanly rejected.
	if _, _, _, ok := affineBoxAndSlack([4]float32{0, 0, 100, 100}, [4]float32{0, 0, 100, 100}, [4]float32{1, 2, 2, 4}, 0, 256, 256); ok {
		t.Fatal("expected singular matrix to be rejected")
	}
	// Non-positive viewport dimensions safely clamp t_max to 0 without panic.
	if _, _, _, ok := affineBoxAndSlack([4]float32{10, 10, 100, 100}, [4]float32{0, 0, 100, 100}, [4]float32{1, 0, 0, 1}, 0, 0, 0); !ok {
		t.Fatal("expected valid box with zero viewport")
	}
	// Non-positive local box with outer overflow hits safeAffineMarginF32 fallback via NaN-free clamp.
	if got := safeAffineMarginF32(float32(math.NaN()), 42); got != 42 {
		t.Fatalf("safeAffineMarginF32(NaN, 42) = %v, want 42", got)
	}
}

func TestWorkingSpaceColorConversionAndGlyphTone(t *testing.T) {
	// sRGB target must be exact identity passthrough.
	in := scene.Color{R: 1.0, G: 0.2, B: -0.5, A: 0.6}
	if got := colorForWorkingSpace(in, webgpu.SurfaceColorSpaceSRGB); got != in {
		t.Fatalf("sRGB colorForWorkingSpace modified input: got=%+v want=%+v", got, in)
	}
	pmIn := scene.Color{R: 0.5, G: 0.0, B: 0.0, A: 0.5}
	if got := premulColorForWorkingSpace(pmIn, webgpu.SurfaceColorSpaceSRGB); got != pmIn {
		t.Fatalf("sRGB premulColorForWorkingSpace modified input: got=%+v want=%+v", got, pmIn)
	}
	// Zero alpha premultiplied color is returned unchanged even in Display P3.
	zeroA := scene.Color{R: 0.3, G: 0.2, B: 0.1, A: 0}
	if got := premulColorForWorkingSpace(zeroA, webgpu.SurfaceColorSpaceDisplayP3); got != zeroA {
		t.Fatalf("Display P3 zero-alpha premul changed: got=%+v want=%+v", got, zeroA)
	}
	// Negative channel clamps to 0 before decode; > 1 input is not pre-clamped.
	neg := colorForWorkingSpace(scene.Color{R: -0.2, G: 0, B: 0, A: 1}, webgpu.SurfaceColorSpaceDisplayP3)
	if neg != (scene.Color{R: 0, G: 0, B: 0, A: 1}) {
		t.Fatalf("negative input P3 = %+v, want black", neg)
	}
	hdrRed := colorForWorkingSpace(scene.Color{R: 1.5, G: 0, B: 0, A: 1}, webgpu.SurfaceColorSpaceDisplayP3)
	unitRed := colorForWorkingSpace(scene.Color{R: 1.0, G: 0, B: 0, A: 1}, webgpu.SurfaceColorSpaceDisplayP3)
	if !(hdrRed.R > unitRed.R) {
		t.Fatalf("expected unclipped HDR input to remain above unit red before matrix clamp: hdr=%+v unit=%+v", hdrRed, unitRed)
	}
	// Linear segment below 0.04045 / 0.0031308.
	low := colorForWorkingSpace(scene.Color{R: 0.02, G: 0.02, B: 0.02, A: 1}, webgpu.SurfaceColorSpaceDisplayP3)
	if math.Abs(float64(low.R-0.02)) > 1e-4 || math.Abs(float64(low.G-0.02)) > 1e-4 {
		t.Fatalf("low gray P3 shifted unexpectedly: %+v", low)
	}
	// Straight red converted via premulColorForWorkingSpace matches colorForWorkingSpace * A.
	pmOut := premulColorForWorkingSpace(scene.Color{R: 0.5, G: 0, B: 0, A: 0.5}, webgpu.SurfaceColorSpaceDisplayP3)
	if math.Abs(float64(pmOut.R-unitRed.R*0.5)) > 1e-6 || math.Abs(float64(pmOut.G-unitRed.G*0.5)) > 1e-6 || pmOut.A != 0.5 {
		t.Fatalf("premul P3 red mismatch: got=%+v want=%+v", pmOut, unitRed)
	}

	// Verify glyphTone bucketization reads original sRGB g.Color before P3 conversion.
	red := scene.Color{R: 1, G: 0, B: 0, A: 1}
	p3Red := colorForWorkingSpace(red, webgpu.SurfaceColorSpaceDisplayP3)
	g := scene.Glyph{Key: scene.GlyphKey{Face: 1, Glyph: 65, Size: 16}, X: 10, Y: 20, Color: red}
	tb := &toneRecordingRaster{}
	k, _ := glyphKey(&g, tb)
	wantTone := glyphTone(red)
	// Confirm tone is derived from raw sRGB color (bucket 0: lum=0.2126 < 0.25)
	// while emitted P3 color changes luminance above 0.25 or differs visibly.
	if k.Tone != wantTone || wantTone != 0 {
		t.Fatalf("glyphKey tone = %d, want raw sRGB tone 0", k.Tone)
	}
	if p3Red == red {
		t.Fatal("expected Display P3 red to differ from sRGB red")
	}
	c, _ := recordingContext(t)
	var sc scene.Scene
	sc.Reset(64, 64, scene.Color{R: 1, G: 0, B: 0, A: 1})
	sc.AddGlyph(g)
	if err := c.prepare(&sc, tb, 64, 64, webgpu.TextureFormatRGBA8Unorm, webgpu.SurfaceColorSpaceDisplayP3); err != nil {
		t.Fatal(err)
	}
	if len(tb.keys) == 0 || tb.keys[0].Tone != 0 {
		t.Fatalf("glyph rasterizer saw keys=%+v, want Tone=0 from original sRGB color", tb.keys)
	}
	if len(c.glyphData) != 1 || math.Abs(float64(c.glyphData[0].color[0]-p3Red.R)) > 1e-6 || math.Abs(float64(c.glyphData[0].color[1]-p3Red.G)) > 1e-6 {
		t.Fatalf("emitted glyph color = %+v, want P3 red %+v", c.glyphData, p3Red)
	}
}

type toneRecordingRaster struct {
	keys []scene.GlyphKey
}

func (r *toneRecordingRaster) GlyphToneBuckets(uint32) bool { return true }

func (r *toneRecordingRaster) RasterizeGlyph(k scene.GlyphKey) (*image.Alpha, int, int, bool) {
	r.keys = append(r.keys, k)
	img := image.NewAlpha(image.Rect(0, 0, 4, 4))
	for i := range img.Pix {
		img.Pix[i] = 255
	}
	return img, 0, -4, true
}

func TestSurfaceConfigureColorDisplayP3PassedToPrepare(t *testing.T) {
	d := webgputest.New()
	d.Strict = true
	d.SurfaceColorSpaces = []webgpu.SurfaceColorSpace{webgpu.SurfaceColorSpaceSRGB, webgpu.SurfaceColorSpaceDisplayP3}
	c, err := NewContextWithQuota(d, NewAbandonedQuota())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	s, err := c.NewSurface(platform.SurfaceTarget{})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.ConfigureColor(webgpu.TextureFormatBGRA8Unorm, webgpu.SurfaceColorSpaceDisplayP3); err != nil {
		t.Fatal(err)
	}
	if err := s.Configure(32, 32); err != nil {
		t.Fatal(err)
	}
	var sc scene.Scene
	sc.Reset(32, 32, scene.Color{R: 1, G: 0, B: 0, A: 1})
	sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: 2, Y: 2, W: 10, H: 10}, Fill: scene.Color{R: 0, G: 1, B: 0, A: 1}})
	red4 := image.NewRGBA(image.Rect(0, 0, 4, 4))
	for i := 0; i < len(red4.Pix); i += 4 {
		red4.Pix[i], red4.Pix[i+3] = 255, 255
	}
	sc.AddImage(scene.Image{
		Bounds:     scene.Rect{X: 14, Y: 2, W: 8, H: 8},
		Src:        red4,
		Key:        7001,
		Version:    1,
		Opacity:    1,
		ColorSpace: scene.ColorSpaceSRGB,
	})
	if err := s.Render(&sc, nil); err != nil {
		t.Fatal(err)
	}
	wantClear := colorForWorkingSpace(sc.Clear, webgpu.SurfaceColorSpaceDisplayP3)
	if c.mainClear != wantClear {
		t.Fatalf("mainClear = %+v, want %+v", c.mainClear, wantClear)
	}
	wantGreen := colorForWorkingSpace(scene.Color{R: 0, G: 1, B: 0, A: 1}, webgpu.SurfaceColorSpaceDisplayP3)
	if len(c.quadData) != 1 || c.quadData[0].fill[0] != wantGreen.R || c.quadData[0].fill[1] != wantGreen.G {
		t.Fatalf("quad fill = %+v, want P3 green %+v", c.quadData, wantGreen)
	}
	wantFlags := encodeImageFlags(0, false, false, imageColorSRGBToP3)
	if len(c.imageData) != 1 || c.imageData[0].params[2] != wantFlags || c.imageData[0].params[3] != 0 {
		t.Fatalf("image params = %+v, want flags=%v params[3]=0", c.imageData[0].params, wantFlags)
	}
}
