package gpu

import (
	"image"
	"math"
	"strings"
	"testing"
	"unsafe"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
	"github.com/linuxsong/ambi/internal/gpu/webgputest"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/scene"
)

func TestImageInstanceLayout(t *testing.T) {
	if got := unsafe.Sizeof(imageInstance{}); got != 144 {
		t.Fatalf("unsafe.Sizeof(imageInstance{}) = %d, want 144", got)
	}
	if imageStride != 144 {
		t.Fatalf("imageStride = %d, want 144", imageStride)
	}
	var inst imageInstance
	offsets := []struct {
		name string
		got  uintptr
		want uintptr
	}{
		{"rectOrBox", unsafe.Offsetof(inst.rectOrBox), 0},
		{"edge0", unsafe.Offsetof(inst.edge0), 16},
		{"edge1", unsafe.Offsetof(inst.edge1), 32},
		{"edge2", unsafe.Offsetof(inst.edge2), 48},
		{"edge3", unsafe.Offsetof(inst.edge3), 64},
		{"params", unsafe.Offsetof(inst.params), 80},
		{"uvAnchor", unsafe.Offsetof(inst.uvAnchor), 96},
		{"clampUV", unsafe.Offsetof(inst.clampUV), 112},
		{"uvGrad", unsafe.Offsetof(inst.uvGrad), 128},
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
	for active := range uint8(16) {
		for _, deg := range []bool{false, true} {
			encoded := encodeAffineImageFlags(0x0a, true, imageColorSRGBToP3, active, deg)
			if encoded < 0 || encoded >= 32768 || float32(uint32(encoded)) != encoded {
				t.Fatalf("affine flags not exact integer float32: active=%d deg=%v -> %v", active, deg, encoded)
			}
			bits := uint32(encoded)
			if (bits>>imageFlagEdgeActiveShift)&0x0f != uint32(active) {
				t.Fatalf("edgeActiveMask mismatch: got %d want %d", (bits>>imageFlagEdgeActiveShift)&0x0f, active)
			}
			if ((bits & (1 << imageFlagDegenerateShift)) != 0) != deg {
				t.Fatalf("degenerate bit mismatch for bits=%d", bits)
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

	// Verify production colorForWorkingSpace matches CIE-derived basis vectors.
	basis := []struct {
		name string
		in   scene.Color
	}{
		{"red", scene.Color{R: 1, G: 0, B: 0, A: 1}},
		{"green", scene.Color{R: 0, G: 1, B: 0, A: 1}},
		{"blue", scene.Color{R: 0, G: 0, B: 1, A: 1}},
		{"white", scene.Color{R: 1, G: 1, B: 1, A: 1}},
	}
	for _, tc := range basis {
		lin := [3]float64{srgbChannelToLinear(tc.in.R), srgbChannelToLinear(tc.in.G), srgbChannelToLinear(tc.in.B)}
		wantR := linearChannelToSRGB(derivedS2P[0][0]*lin[0] + derivedS2P[0][1]*lin[1] + derivedS2P[0][2]*lin[2])
		wantG := linearChannelToSRGB(derivedS2P[1][0]*lin[0] + derivedS2P[1][1]*lin[1] + derivedS2P[1][2]*lin[2])
		wantB := linearChannelToSRGB(derivedS2P[2][0]*lin[0] + derivedS2P[2][1]*lin[1] + derivedS2P[2][2]*lin[2])
		got := colorForWorkingSpace(tc.in, webgpu.SurfaceColorSpaceDisplayP3)
		if math.Abs(float64(got.R-wantR)) > 1e-5 || math.Abs(float64(got.G-wantG)) > 1e-5 || math.Abs(float64(got.B-wantB)) > 1e-5 || got.A != 1 {
			t.Fatalf("colorForWorkingSpace(%s) = %+v, want CIE (%v,%v,%v,1)", tc.name, got, wantR, wantG, wantB)
		}
	}
}

func TestWGSLImageOutContractAndNoFlatFirst(t *testing.T) {
	if strings.Contains(shaderSource, "flat, first") || strings.Contains(shaderSource, "flat,first") {
		t.Fatal("shaderSource must not contain 'flat, first' interpolation modifier")
	}
	start := strings.Index(shaderSource, "struct ImageOut {")
	if start < 0 {
		t.Fatal("shaderSource missing struct ImageOut")
	}
	rest := shaderSource[start:]
	block, _, ok := strings.Cut(rest, "};")
	if !ok {
		t.Fatal("struct ImageOut missing closing brace")
	}
	flatVec4Count := strings.Count(block, "@interpolate(flat)")
	if flatVec4Count != 8 {
		t.Fatalf("ImageOut @interpolate(flat) count = %d, want 8", flatVec4Count)
	}
	for i := range 8 {
		want := "@location(" + string(rune('0'+i)) + ") @interpolate(flat)"
		if !strings.Contains(block, want) {
			t.Fatalf("ImageOut missing %q in:\n%s", want, block)
		}
		lineIdx := strings.Index(block, want)
		lineEnd := strings.IndexByte(block[lineIdx:], '\n')
		line := block[lineIdx:]
		if lineEnd >= 0 {
			line = line[:lineEnd]
		}
		if !strings.Contains(line, ": vec4<f32>,") {
			t.Fatalf("ImageOut location %d is not vec4<f32>: %q", i, line)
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

		// Verify actual seamSplits / encodeTile adjacent split scalars match bitwise.
		aff, ok := newAffineWholeGeom([4]float32{float32(grid.dstX), 10.25, grid.wholeW, grid.wholeH}, [4]float32{1, 0, 0, 1}, 4096, 4096)
		if !ok {
			t.Fatalf("cfg %d newAffineWholeGeom failed", idx)
		}
		byTile := make(map[int]tileDrawPlan, len(plans))
		for _, p := range plans {
			byTile[p.tileIndex] = p
		}
		for _, ys := range ySpans {
			for i := 0; i+1 < len(xSpans); i++ {
				lp := byTile[ys.gridIdx*grid.cols+xSpans[i].gridIdx]
				rp := byTile[ys.gridIdx*grid.cols+xSpans[i+1].gridIdx]
				ld := aff.seamSplits(lp.localBounds, lp.clipEdgeMask)
				rd := aff.seamSplits(rp.localBounds, rp.clipEdgeMask)
				if math.Float32bits(ld[1]) != math.Float32bits(rd[0]) {
					t.Fatalf("cfg %d vertical split bits mismatch: %x != %x", idx, math.Float32bits(ld[1]), math.Float32bits(rd[0]))
				}
			}
		}
		for _, xs := range xSpans {
			for i := 0; i+1 < len(ySpans); i++ {
				tp := byTile[ySpans[i].gridIdx*grid.cols+xs.gridIdx]
				bp := byTile[ySpans[i+1].gridIdx*grid.cols+xs.gridIdx]
				td := aff.seamSplits(tp.localBounds, tp.clipEdgeMask)
				bd := aff.seamSplits(bp.localBounds, bp.clipEdgeMask)
				if math.Float32bits(td[3]) != math.Float32bits(bd[2]) {
					t.Fatalf("cfg %d horizontal split bits mismatch: %x != %x", idx, math.Float32bits(td[3]), math.Float32bits(bd[2]))
				}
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

// evalAffineFSCPU mirrors fs_image's float32 anchored seam ownership and SDF
// coverage calculation for deterministic unit verification.
func evalAffineFSCPU(inst imageInstance, px, py float32) (owned bool, edge float32) {
	flags := uint32(inst.params[2])
	if flags&(1<<imageFlagDegenerateShift) != 0 {
		return false, 0
	}
	mMask := flags & 0x0f
	activeMask := (flags >> imageFlagEdgeActiveShift) & 0x0f
	dpX, dpY := px-inst.uvAnchor[2], py-inst.uvAnchor[3]
	n0x, n0y, n1x, n1y := inst.edge0[0], inst.edge0[1], inst.edge0[2], inst.edge0[3]
	s0 := n0x*dpX + n0y*dpY
	s1 := n1x*dpX + n1y*dpY
	d0, h0x, h0y, d1 := inst.edge1[0], inst.edge1[1], inst.edge1[2], inst.edge1[3]
	h1x, h1y, d2, h2x := inst.edge2[0], inst.edge2[1], inst.edge2[2], inst.edge2[3]
	h2y, d3, h3x, h3y := inst.edge3[0], inst.edge3[1], inst.edge3[2], inst.edge3[3]
	owned = (mMask&1 == 0 || s0 >= d0) &&
		(mMask&2 == 0 || s0 < d1) &&
		(mMask&4 == 0 || s1 >= d2) &&
		(mMask&8 == 0 || s1 < d3)
	if !owned {
		return false, 0
	}
	t0 := -n0y*dpX + n0x*dpY
	t1 := -n1y*dpX + n1x*dpY
	sel := func(a, b float32, cond bool) float32 {
		if cond {
			return a
		}
		return b
	}
	s0In := s0 - sel(d0, h0x, mMask&1 == 0)
	s1In := sel(d1, h1x, mMask&2 == 0) - s0
	s2In := s1 - sel(d2, h2x, mMask&4 == 0)
	s3In := sel(d3, h3x, mMask&8 == 0) - s1
	in0 := activeMask&1 == 0 || s0In >= 0
	in1 := activeMask&2 == 0 || s1In >= 0
	in2 := activeMask&4 == 0 || s2In >= 0
	in3 := activeMask&8 == 0 || s3In >= 0
	inside := in0 && in1 && in2 && in3
	segDist := func(sIn, t, lo, hi float32) float32 {
		dt := max(max(lo-t, t-hi), 0)
		return float32(math.Hypot(float64(sIn), float64(dt)))
	}
	edgeDist := func(sIn, t, lo, hi float32, active, seam, insideAll, inOther bool) float32 {
		if !active {
			return 1e9
		}
		if !seam {
			return segDist(sIn, t, lo, hi)
		}
		if insideAll {
			return sIn
		}
		if inOther && sIn < 0 {
			return -sIn
		}
		return 1e9
	}
	de0 := edgeDist(s0In, t0, h0x, h0y, activeMask&1 != 0, mMask&1 != 0, inside, in2 && in3)
	de1 := edgeDist(s1In, t0, h1x, h1y, activeMask&2 != 0, mMask&2 != 0, inside, in2 && in3)
	de2 := edgeDist(s2In, t1, h2x, h2y, activeMask&4 != 0, mMask&4 != 0, inside, in0 && in1)
	de3 := edgeDist(s3In, t1, h3x, h3y, activeMask&8 != 0, mMask&8 != 0, inside, in0 && in1)
	dEdge := min(min(de0, de1), min(de2, de3))
	sd := dEdge
	if inside {
		sd = -dEdge
	}
	edge = min(max(0.5-sd, 0), 1)
	return true, edge
}

func TestAffineCanonicalAnchorGeometryAndSeams(t *testing.T) {
	rotSkew := makeRotSkewMatrix(37, 89.90)
	cases := []struct {
		name  string
		rect  [4]float32
		local [4]float32
		m     [4]float32
		mask  uint8
		vpW   int
		vpH   int
	}{
		{"diag_1000_001", [4]float32{10, 20, 600, 300}, [4]float32{0, 0, 254, 254}, [4]float32{1000, 0, 0, 0.01}, imageClipRight | imageClipBottom, 800, 400},
		{"near_singular_w16000", [4]float32{5, 5, 16000, 128}, [4]float32{0, 0, 4000, 128}, [4]float32{0.72650236, 0.72512656, 0.68716395, 0.68861556}, imageClipRight, 1024, 1024},
		{"cond_1e6_params_w_det", [4]float32{20, 20, 512, 256}, [4]float32{254, 0, 508, 254}, [4]float32{1.37, 1.6303, 1.1371, 1.3531498}, imageClipLeft | imageClipRight | imageClipBottom, 1024, 1024},
		{"rot37_skew89_90", [4]float32{10, 10, 512, 200}, [4]float32{254, 0, 508, 200}, rotSkew, imageClipLeft | imageClipRight, 1024, 1024},
		{"three_contraction_same_sign_1", [4]float32{10, 10, 512, 256}, [4]float32{0, 0, 254, 254}, [4]float32{4.1041484, 4.3014035, 9.108707, 9.546533}, imageClipRight | imageClipBottom, 1024, 1024},
		{"three_contraction_same_sign_2", [4]float32{10, 10, 512, 256}, [4]float32{254, 0, 508, 254}, [4]float32{0.53770238, 1.0820836, 1.416487, 2.850586}, imageClipLeft | imageClipRight | imageClipBottom, 1024, 1024},
		{"rho1_fma_contraction", [4]float32{10, 10, 512, 256}, [4]float32{0, 0, 254, 254}, [4]float32{2.5376036, 4.8964205, 5.912582, 11.408692}, imageClipRight | imageClipBottom, 1024, 1024},
		{"whole_clip_large_neg_origin", [4]float32{-169999504, 100, 100000, 200}, [4]float32{99900, 0, 100000, 200}, [4]float32{1700, 0, 0, 1.7}, imageClipLeft, 512, 500},
		{"whole_clip_large_pos_origin", [4]float32{1073741824, -536869920, 536871232, 536870432}, [4]float32{536870400, 536869920, 536871232, 536870432}, [4]float32{-1, -1, 0, 1}, imageClipLeft | imageClipTop, 512, 512},
		{"regular_rot45_tight", [4]float32{100, 40, 600, 300}, [4]float32{254, 0, 508, 254}, [4]float32{0.70710677, -0.70710677, 0.70710677, 0.70710677}, imageClipLeft | imageClipRight | imageClipBottom, 1024, 1024},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			aff, ok := newAffineWholeGeom(tc.rect, tc.m, tc.vpW, tc.vpH)
			if !ok {
				t.Fatalf("newAffineWholeGeom rejected valid matrix %+v", tc.m)
			}
			if aff.anchor[0] < -4 || aff.anchor[0] > float32(tc.vpW+4) || aff.anchor[1] < -4 || aff.anchor[1] > float32(tc.vpH+4) {
				t.Fatalf("anchor %+v escaped viewport %dx%d", aff.anchor, tc.vpW, tc.vpH)
			}
			inst, box, slack, barrier, ok := aff.encodeTile(tc.local, tc.mask, [4]float32{0, 0, 1, 1}, [4]float32{0, 0, 1, 1}, 1, false, 0)
			if !ok {
				t.Fatalf("encodeTile rejected visible tile %+v", tc.local)
			}
			if barrier {
				t.Fatalf("unexpected barrier=true for viewport-anchored tile box=%+v slack=%g", box, slack)
			}
			for _, pt := range [4][2]float64{
				{float64(tc.local[0]), float64(tc.local[1])},
				{float64(tc.local[2]), float64(tc.local[1])},
				{float64(tc.local[0]), float64(tc.local[3])},
				{float64(tc.local[2]), float64(tc.local[3])},
			} {
				px := float64(tc.rect[0]) + float64(tc.m[0])*pt[0] + float64(tc.m[1])*pt[1]
				py := float64(tc.rect[1]) + float64(tc.m[2])*pt[0] + float64(tc.m[3])*pt[1]
				if px >= 0 && px <= float64(tc.vpW) && py >= 0 && py <= float64(tc.vpH) {
					if px < float64(inst.rectOrBox[0]) || px > float64(inst.rectOrBox[2]) || py < float64(inst.rectOrBox[1]) || py > float64(inst.rectOrBox[3]) {
						t.Fatalf("in-viewport corner (%g,%g)->(%g,%g) escaped rectOrBox=%+v", pt[0], pt[1], px, py, inst.rectOrBox)
					}
				}
			}
		})
	}

	// R3: 1e9 large-origin cancellation counterexample must produce zero coverage at (352.5, 543.5).
	t.Run("extreme_1e9_origin_cancel", func(t *testing.T) {
		rect := [4]float32{-1e9, -1.05e9, 2e6, 1246}
		m := [4]float32{1000, 33, 1050, 34.7}
		aff, ok := newAffineWholeGeom(rect, m, 1024, 1024)
		if !ok {
			t.Fatal("newAffineWholeGeom rejected valid 1e9 counterexample")
		}
		inst, _, _, barrier, ok := aff.encodeTile([4]float32{0, 0, rect[2], rect[3]}, 0, [4]float32{0, 0, 1, 1}, [4]float32{0, 0, 1, 1}, 1, false, 0)
		if !ok || barrier {
			t.Fatalf("encodeTile failed: ok=%v barrier=%v", ok, barrier)
		}
		if owned, edge := evalAffineFSCPU(inst, 352.5, 543.5); !owned || edge != 0 {
			t.Fatalf("1e9 counterexample at (352.5,543.5): owned=%v edge=%v, want edge=0", owned, edge)
		}
		if owned, edge := evalAffineFSCPU(inst, aff.anchor[0], aff.anchor[1]); !owned || edge != 1 {
			t.Fatalf("1e9 counterexample at anchor %+v: owned=%v edge=%v, want edge=1", aff.anchor, owned, edge)
		}
	})

	// R3: 1e-6 x 1e-6 tiny rect must keep a tight box and zero coverage at (100.5, 100.5).
	t.Run("tiny_1e-6_rect", func(t *testing.T) {
		rect := [4]float32{100, 100, 1e-6, 1e-6}
		aff, ok := newAffineWholeGeom(rect, [4]float32{1, 0, 0, 1}, 256, 256)
		if !ok {
			t.Fatal("newAffineWholeGeom rejected 1e-6 rect")
		}
		inst, _, _, _, ok := aff.encodeTile([4]float32{0, 0, 1e-6, 1e-6}, 0, [4]float32{0, 0, 1, 1}, [4]float32{0, 0, 1, 1}, 1, false, 0)
		if !ok {
			t.Fatal("encodeTile rejected 1e-6 rect")
		}
		if inst.rectOrBox[2]-inst.rectOrBox[0] > 8 || inst.rectOrBox[3]-inst.rectOrBox[1] > 8 {
			t.Fatalf("1e-6 rect bloated box: %+v", inst.rectOrBox)
		}
		if _, edge := evalAffineFSCPU(inst, 100.5, 100.5); edge != 0 {
			t.Fatalf("1e-6 rect at (100.5,100.5): edge=%v, want 0", edge)
		}
	})

	// R4: degenerate geometry is rejected upstream (0 uploads / 0 instances)
	// and clipTileScreenBox defensively returns visible=false if flagged.
	t.Run("degenerate_zero_thickness", func(t *testing.T) {
		if _, ok := newAffineWholeGeom([4]float32{100, 100, 1e-20, 1e-20}, [4]float32{1, 0, 0, 1}, 256, 256); ok {
			t.Fatal("expected sub-minSafeSize degenerate rect to be rejected")
		}
		// Underflowed analytic thickness: det != 0 in float64? Check with defensive flag too.
		aff, ok := newAffineWholeGeom([4]float32{100, 100, 10, 10}, [4]float32{1, 0, 0, 1}, 256, 256)
		if !ok {
			t.Fatal("setup failed")
		}
		aff.degenerate = true
		if _, vis := aff.clipTileScreenBox([4]float32{0, 0, 10, 10}, 0); vis {
			t.Fatal("expected clipTileScreenBox to reject degenerate geom")
		}
		if _, _, _, _, ok := aff.encodeTile([4]float32{0, 0, 10, 10}, 0, [4]float32{0, 0, 1, 1}, [4]float32{0, 0, 1, 1}, 1, false, 0); ok {
			t.Fatal("expected encodeTile to reject degenerate geom")
		}
	})

	// R4: exact centroid anchor avoids 40-texel UV drift on tiny 1e-5 rects.
	t.Run("tiny_1e-5_uv_precision", func(t *testing.T) {
		rect := [4]float32{100.49999237060547, 100.49999237060547, 9.999999747378752e-6, 9.999999747378752e-6}
		aff, ok := newAffineWholeGeom(rect, [4]float32{1, 0, 0, 1}, 256, 256)
		if !ok {
			t.Fatal("newAffineWholeGeom rejected tiny 1e-5 rect")
		}
		inst, _, _, _, ok := aff.encodeTile([4]float32{0, 0, rect[2], rect[3]}, 0, [4]float32{0, 0, 1, 1}, [4]float32{0, 0, 1, 1}, 1, false, 0)
		if !ok {
			t.Fatal("encodeTile rejected tiny 1e-5 rect")
		}
		dpX := float32(100.5) - inst.uvAnchor[2]
		dpY := float32(100.5) - inst.uvAnchor[3]
		gotU := float64(inst.uvAnchor[0] + inst.uvGrad[0]*dpX + inst.uvGrad[1]*dpY)
		gotV := float64(inst.uvAnchor[1] + inst.uvGrad[2]*dpX + inst.uvGrad[3]*dpY)
		wantU := (100.5 - float64(rect[0])) / float64(rect[2])
		wantV := (100.5 - float64(rect[1])) / float64(rect[3])
		if math.Abs(gotU-wantU) >= 1e-4 || math.Abs(gotV-wantV) >= 1e-4 {
			t.Fatalf("tiny 1e-5 UV drift: got=(%.6f,%.6f) want=(%.6f,%.6f)", gotU, gotV, wantU, wantV)
		}
		if math.Abs(gotU-wantU)*32767 >= 1 || math.Abs(gotV-wantV)*32767 >= 1 {
			t.Fatalf("tiny 1e-5 32767-texel drift >= 1: du=%.3f dv=%.3f", math.Abs(gotU-wantU)*32767, math.Abs(gotV-wantV)*32767)
		}
	})

	// R4: analytic positive thickness avoids float64 cancellation on 1e9 thin strips.
	t.Run("road_large_origin_thin_strips", func(t *testing.T) {
		roadCases := []struct {
			name string
			rect [4]float32
			m    [4]float32
		}{
			{"road1_ce1", [4]float32{-999999936, -999998912, 0x1p-24, 100000}, [4]float32{10000, 10000, 10000, 9999.990234375}},
			{"road2_ce1", [4]float32{-428570912, -999999488, 1e-7, 2574002.5}, [4]float32{1000, 333, 2333.3310546875, 777}},
			{"road2_ce2", [4]float32{-536870432, -536870432, 0x1p-15, 1073741.875}, [4]float32{1000, 1000, 999.9990234375, 1000}},
		}
		for _, tc := range roadCases {
			t.Run(tc.name, func(t *testing.T) {
				aff, ok := newAffineWholeGeom(tc.rect, tc.m, 1024, 1024)
				if !ok {
					t.Fatalf("%s unexpectedly rejected by newAffineWholeGeom", tc.name)
				}
				if !(aff.thick0 > 0 && aff.thick1 > 0) {
					t.Fatalf("%s non-positive analytic thickness: (%g, %g)", tc.name, aff.thick0, aff.thick1)
				}
				s0 := tc.rect[2] / 3
				s1 := (tc.rect[2] * 2) / 3
				d01 := aff.seamSplits([4]float32{0, 0, s0, tc.rect[3]}, imageClipRight)[1]
				d10 := aff.seamSplits([4]float32{s0, 0, s1, tc.rect[3]}, imageClipLeft|imageClipRight)[0]
				d12 := aff.seamSplits([4]float32{s0, 0, s1, tc.rect[3]}, imageClipLeft|imageClipRight)[1]
				d21 := aff.seamSplits([4]float32{s1, 0, tc.rect[2], tc.rect[3]}, imageClipLeft)[0]
				if math.Float32bits(d01) != math.Float32bits(d10) || math.Float32bits(d12) != math.Float32bits(d21) {
					t.Fatalf("%s split mismatch: (%x,%x) (%x,%x)", tc.name, math.Float32bits(d01), math.Float32bits(d10), math.Float32bits(d12), math.Float32bits(d21))
				}
				if !(aff.dWhole[0] <= d01 && d01 <= d12 && d12 <= aff.dWhole[1]) {
					t.Fatalf("%s non-monotone splits: %v <= %v <= %v <= %v", tc.name, aff.dWhole[0], d01, d12, aff.dWhole[1])
				}
				if tc.name == "road2_ce1" {
					t0, _, _, _, ok0 := aff.encodeTile([4]float32{0, 0, s0, tc.rect[3]}, imageClipRight, [4]float32{0, 0, 1, 1}, [4]float32{0, 0, 1, 1}, 1, false, 0)
					t1, _, _, _, ok1 := aff.encodeTile([4]float32{s0, 0, s1, tc.rect[3]}, imageClipLeft|imageClipRight, [4]float32{0, 0, 1, 1}, [4]float32{0, 0, 1, 1}, 1, false, 0)
					t2, _, _, _, ok2 := aff.encodeTile([4]float32{s1, 0, tc.rect[2], tc.rect[3]}, imageClipLeft, [4]float32{0, 0, 1, 1}, [4]float32{0, 0, 1, 1}, 1, false, 0)
					if !ok0 || !ok1 || !ok2 {
						t.Fatalf("road2_ce1 visible tiles rejected: (%v,%v,%v)", ok0, ok1, ok2)
					}
					tiles := [3]imageInstance{t0, t1, t2}
					for y := 0; y < 1024; y += 32 {
						for x := 0; x < 1024; x += 32 {
							pop := 0
							for i := range tiles {
								if owned, _ := evalAffineFSCPU(tiles[i], float32(x)+0.5, float32(y)+0.5); owned {
									pop++
								}
							}
							if pop != 1 {
								t.Fatalf("road2_ce1 popcount=%d at (%d.5,%d.5), want 1", pop, x, y)
							}
						}
					}
				}
			})
		}
	})

	// R3: high-condition 1x2 mixed mask shares exact split scalar and keeps tight boxes.
	t.Run("high_cond_1x2_mixed_mask", func(t *testing.T) {
		rect := [4]float32{10, 10, 512, 200}
		m := [4]float32{503.77896, -672.14044, 626.1136, -835.35846}
		aff, ok := newAffineWholeGeom(rect, m, 512, 512)
		if !ok {
			t.Fatal("newAffineWholeGeom rejected high-cond 1x2 matrix")
		}
		t0, _, _, b0, ok0 := aff.encodeTile([4]float32{0, 0, 254, 200}, imageClipRight, [4]float32{0, 0, 1, 1}, [4]float32{0, 0, 1, 1}, 1, false, 0)
		t1, _, _, b1, ok1 := aff.encodeTile([4]float32{254, 0, 512, 200}, imageClipLeft, [4]float32{0, 0, 1, 1}, [4]float32{0, 0, 1, 1}, 1, false, 0)
		if !ok0 || !ok1 || b0 || b1 {
			t.Fatalf("encodeTile failed: ok=(%v,%v) barrier=(%v,%v)", ok0, ok1, b0, b1)
		}
		if t0.edge0 != t1.edge0 || t0.uvAnchor[2] != t1.uvAnchor[2] || t0.uvAnchor[3] != t1.uvAnchor[3] {
			t.Fatalf("shared anchor/normals diverged: t0=(%v,%v) t1=(%v,%v)", t0.edge0, t0.uvAnchor, t1.edge0, t1.uvAnchor)
		}
		if math.Float32bits(t0.edge1[3]) != math.Float32bits(t1.edge1[0]) {
			t.Fatalf("shared split scalar mismatch: left.d1=%x right.d0=%x", math.Float32bits(t0.edge1[3]), math.Float32bits(t1.edge1[0]))
		}
		for y := 0; y < 512; y += 8 {
			for x := 0; x < 512; x += 8 {
				o0, _ := evalAffineFSCPU(t0, float32(x)+0.5, float32(y)+0.5)
				o1, _ := evalAffineFSCPU(t1, float32(x)+0.5, float32(y)+0.5)
				if o0 == o1 {
					t.Fatalf("high-cond 1x2 seam popcount != 1 at (%d.5,%d.5): o0=%v o1=%v", x, y, o0, o1)
				}
			}
		}
	})

	// R3: 4x4 tiled affine grid shares exact split scalars and enforces popcount==1.
	t.Run("tile_4x4_bitwise_popcount_one", func(t *testing.T) {
		rect := [4]float32{220, 40, 1000, 1000}
		m := [4]float32{0.3, -0.3, 0.3, 0.3}
		aff, ok := newAffineWholeGeom(rect, m, 640, 640)
		if !ok {
			t.Fatal("newAffineWholeGeom rejected 4x4 grid")
		}
		xs := [5]float32{0, 254, 508, 762, 1000}
		ys := [5]float32{0, 254, 508, 762, 1000}
		var tiles [4][4]imageInstance
		for row := range 4 {
			for col := range 4 {
				var mask uint8
				if col > 0 {
					mask |= imageClipLeft
				}
				if col < 3 {
					mask |= imageClipRight
				}
				if row > 0 {
					mask |= imageClipTop
				}
				if row < 3 {
					mask |= imageClipBottom
				}
				inst, _, _, _, valid := aff.encodeTile([4]float32{xs[col], ys[row], xs[col+1], ys[row+1]}, mask, [4]float32{0, 0, 1, 1}, [4]float32{0, 0, 1, 1}, 1, false, 0)
				if !valid {
					t.Fatalf("tile (%d,%d) unexpectedly invisible", row, col)
				}
				tiles[row][col] = inst
			}
		}
		for row := range 4 {
			for col := range 3 {
				if math.Float32bits(tiles[row][col].edge1[3]) != math.Float32bits(tiles[row][col+1].edge1[0]) {
					t.Fatalf("vertical seam mismatch at row=%d col=%d", row, col)
				}
			}
		}
		for row := range 3 {
			for col := range 4 {
				if math.Float32bits(tiles[row][col].edge3[1]) != math.Float32bits(tiles[row+1][col].edge2[2]) {
					t.Fatalf("horizontal seam mismatch at row=%d col=%d", row, col)
				}
			}
		}
		for y := 0; y < 640; y += 16 {
			for x := 0; x < 640; x += 16 {
				pop := 0
				for row := range 4 {
					for col := range 4 {
						if owned, _ := evalAffineFSCPU(tiles[row][col], float32(x)+0.5, float32(y)+0.5); owned {
							pop++
						}
					}
				}
				if pop != 1 {
					t.Fatalf("4x4 grid popcount=%d at (%d.5,%d.5), want 1", pop, x, y)
				}
			}
		}
	})

	// Singular matrix and completely offscreen image are cleanly rejected.
	if _, ok := newAffineWholeGeom([4]float32{0, 0, 100, 100}, [4]float32{1, 2, 2, 4}, 256, 256); ok {
		t.Fatal("expected singular matrix to be rejected")
	}
	if _, ok := newAffineWholeGeom([4]float32{5000, 5000, 100, 100}, [4]float32{1, 0, 0, 1}, 256, 256); ok {
		t.Fatal("expected offscreen image to be culled")
	}
	// Offscreen tile on an otherwise visible image is cleanly culled.
	aff, ok := newAffineWholeGeom([4]float32{-100, 10, 400, 100}, [4]float32{1, 0, 0, 1}, 256, 256)
	if !ok {
		t.Fatal("expected partially visible image to succeed")
	}
	if _, vis := aff.clipTileScreenBox([4]float32{0, 0, 50, 100}, imageClipRight); vis {
		t.Fatal("expected offscreen left tile to be culled")
	}
	// Non-positive viewport dimensions safely clamp around origin without panic.
	if _, ok := newAffineWholeGeom([4]float32{-10, -10, 100, 100}, [4]float32{1, 0, 0, 1}, 0, 0); !ok {
		t.Fatal("expected origin-covering image with zero viewport to remain valid")
	}
	// Non-finite UV rejects cleanly.
	if _, _, _, _, ok := aff.encodeTile([4]float32{100, 0, 200, 100}, 0, [4]float32{float32(math.NaN()), 0, 1, 1}, [4]float32{0, 0, 1, 1}, 1, false, 0); ok {
		t.Fatal("expected NaN srcUV to be rejected")
	}
	// Verify offscreen tiles from diag_1000_001 and near_singular_w16000 are accurately culled.
	diagAff, ok := newAffineWholeGeom([4]float32{10, 20, 600, 300}, [4]float32{1000, 0, 0, 0.01}, 800, 400)
	if !ok {
		t.Fatal("diag_1000_001 setup failed")
	}
	if _, _, _, _, ok := diagAff.encodeTile([4]float32{254, 0, 508, 254}, imageClipLeft|imageClipRight|imageClipBottom, [4]float32{0, 0, 1, 1}, [4]float32{0, 0, 1, 1}, 1, false, 0); ok {
		t.Fatal("expected offscreen diag_1000_001 tile [254..508] to be culled")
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
	k, _ := glyphKey(&g, tb, nil, webgpu.SurfaceColorSpaceDisplayP3)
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
