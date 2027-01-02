package gpu

import (
	"fmt"
	"math"
	"unsafe"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
	"github.com/linuxsong/ambi/internal/scene"
)

// Instance layouts shared by the shaders and the CPU encoder. All values are
// float32 in physical pixels (top-left origin) or straight-alpha colors.
// Every instance carries a float32 clipIndex (-1 when no rounded mask applies)
// indexing into the frame's 256-wide RGBA32Float clip-mask data texture.
type quadInstance struct {
	rect   [4]float32 // x, y, w, h
	fill   [4]float32
	border [4]float32
	radii  [4]float32 // top-left, top-right, bottom-right, bottom-left
	params [4]float32 // mode (0/1 quad, 2/3 analytic circle), clipIndex, cx, cy
	edges  [4]float32 // border widths (top, right, bottom, left)
}

type glyphInstance struct {
	rect  [4]float32 // x, y, w, h (whole pixels; also the atlas texel size)
	uv    [4]float32 // atlas x, y in texels, clipIndex, linearContrast (0 outside linear text)
	color [4]float32
}

type gradMaskInstance struct {
	rect [4]float32 // x, y, w, h (whole pixels; also the mask texel size)
	uv   [4]float32 // mask page x, y in texels, clipIndex, unused
	grad [4]float32 // tOrigin, gx, gy, opacity
	c0   [4]float32 // premultiplied RGBA stop 0
	c1   [4]float32 // premultiplied RGBA stop 1
}

type shadowInstance struct {
	rect   [4]float32 // casting rectangle after spread: x, y, w, h
	color  [4]float32
	radii  [4]float32 // corner radii after spread and normalization
	params [4]float32 // sigma, clipIndex, unused, unused
}

type imageInstance struct {
	rectOrBox [4]float32 // non-affine: [x, y, w, h]; affine: CPU certified tight tile screen box [minX, minY, maxX, maxY]
	edge0     [4]float32 // non-affine: radii; affine: [N0.x, N0.y, N1.x, N1.y] (inward unit normals)
	edge1     [4]float32 // affine: [d0, h0.lo, h0.hi, d1]
	edge2     [4]float32 // affine: [h1.lo, h1.hi, d2, h2.lo]
	edge3     [4]float32 // affine: [h2.hi, d3, h3.lo, h3.hi]
	params    [4]float32 // opacity, clipIndex, flags (exact integer float32), unused (0)
	uvAnchor  [4]float32 // non-affine: srcUV [u0, v0, u1, v1]; affine: [uA, vA, anchor.x, anchor.y]
	clampUV   [4]float32 // clampMinU, clampMinV, clampMaxU, clampMaxV
	uvGrad    [4]float32 // affine: [du/dx, du/dy, dv/dx, dv/dy]; non-affine: [0, 0, 0, 0]
}

const (
	imageClipLeft   uint8 = 1 << 0
	imageClipRight  uint8 = 1 << 1
	imageClipTop    uint8 = 1 << 2
	imageClipBottom uint8 = 1 << 3

	imageFlagNearestShift    = 4
	imageFlagAffineShift     = 5
	imageFlagColorShift      = 6
	imageFlagEdgeActiveShift = 10
	imageFlagDegenerateShift = 14

	imageColorPassthrough  uint8 = 0
	imageColorSRGBToP3     uint8 = 1
	imageColorP3ToSRGB     uint8 = 2
	imageColorSRGBToLinear uint8 = 3
	imageColorP3ToLinear   uint8 = 4
)

func resolveImageColorXform(src scene.ColorSpace, dst webgpu.SurfaceColorSpace) uint8 {
	if src != scene.ColorSpaceDisplayP3 {
		src = scene.ColorSpaceSRGB
	}
	if dst == webgpu.SurfaceColorSpaceExtendedLinearSRGB {
		if src == scene.ColorSpaceDisplayP3 {
			return imageColorP3ToLinear
		}
		return imageColorSRGBToLinear
	}
	if dst == webgpu.SurfaceColorSpaceDisplayP3 {
		if src == scene.ColorSpaceSRGB {
			return imageColorSRGBToP3
		}
		return imageColorPassthrough
	}
	if src == scene.ColorSpaceDisplayP3 {
		return imageColorP3ToSRGB
	}
	return imageColorPassthrough
}

// encodeImageFlags packs image sampling, geometry, seam-clip, and color-space
// opcodes into params[2] as an exact integer float32 (< 32768 < 2^24) to avoid
// denormal flush-to-zero across GPUs and compilers.
func encodeImageFlags(clipEdgeMask uint8, nearest, hasAffine bool, colorXform uint8) float32 {
	flags := uint32(clipEdgeMask & 0x0f)
	if nearest {
		flags |= 1 << imageFlagNearestShift
	}
	if hasAffine {
		flags |= 1 << imageFlagAffineShift
	}
	flags |= uint32(colorXform&0x0f) << imageFlagColorShift
	return float32(flags)
}

func encodeAffineImageFlags(clipEdgeMask uint8, nearest bool, colorXform, edgeActiveMask uint8, degenerate bool) float32 {
	flags := uint32(encodeImageFlags(clipEdgeMask, nearest, true, colorXform))
	flags |= uint32(edgeActiveMask&0x0f) << imageFlagEdgeActiveShift
	if degenerate {
		flags |= 1 << imageFlagDegenerateShift
	}
	return float32(flags)
}

func srgbChannelToLinear(c float32) float64 {
	x := max(float64(c), 0.0)
	if x <= 0.04045 {
		return x / 12.92
	}
	return math.Pow((x+0.055)/1.055, 2.4)
}

func linearChannelToSRGB(c float64) float32 {
	x := min(max(c, 0.0), 1.0)
	if x <= 0.0031308 {
		return float32(x * 12.92)
	}
	return float32(1.055*math.Pow(x, 1.0/2.4) - 0.055)
}

func extendedSRGBChannelToLinear(c float32) float64 {
	x := float64(c)
	a := math.Abs(x)
	if a <= 0.04045 {
		return math.Copysign(a/12.92, x)
	}
	return math.Copysign(math.Pow((a+0.055)/1.055, 2.4), x)
}

// srgbRGBToDisplayP3 matches apply_image_color_xform (color_xform == 1u) in
// shaderSource: no input upper clamp, D65 matrix, [0, 1] clamp before OETF.
func srgbRGBToDisplayP3(r, g, b float32) (float32, float32, float32) {
	lr := srgbChannelToLinear(r)
	lg := srgbChannelToLinear(g)
	lb := srgbChannelToLinear(b)
	pr := 0.82246197*lr + 0.17753803*lg
	pg := 0.03319420*lr + 0.96680580*lg
	pb := 0.01708263*lr + 0.07239744*lg + 0.91051993*lb
	return linearChannelToSRGB(pr), linearChannelToSRGB(pg), linearChannelToSRGB(pb)
}

// colorForWorkingSpace converts a straight-alpha sRGB color into ws.
// sRGB targets pass through unchanged.
func colorForWorkingSpace(col scene.Color, ws webgpu.SurfaceColorSpace) scene.Color {
	if ws == webgpu.SurfaceColorSpaceExtendedLinearSRGB {
		return scene.Color{
			R: float32(extendedSRGBChannelToLinear(col.R)),
			G: float32(extendedSRGBChannelToLinear(col.G)),
			B: float32(extendedSRGBChannelToLinear(col.B)),
			A: col.A,
		}
	}
	if ws == webgpu.SurfaceColorSpaceDisplayP3 {
		r, g, b := srgbRGBToDisplayP3(col.R, col.G, col.B)
		return scene.Color{R: r, G: g, B: b, A: col.A}
	}
	return col
}

// premulColorForWorkingSpace converts a premultiplied-alpha sRGB color into ws
// while preserving alpha; non-positive alpha values are returned unchanged.
func premulColorForWorkingSpace(col scene.Color, ws webgpu.SurfaceColorSpace) scene.Color {
	if !(col.A > 0) {
		return col
	}
	if ws == webgpu.SurfaceColorSpaceExtendedLinearSRGB {
		return scene.Color{
			R: float32(extendedSRGBChannelToLinear(col.R/col.A)) * col.A,
			G: float32(extendedSRGBChannelToLinear(col.G/col.A)) * col.A,
			B: float32(extendedSRGBChannelToLinear(col.B/col.A)) * col.A,
			A: col.A,
		}
	}
	if ws != webgpu.SurfaceColorSpaceDisplayP3 {
		return col
	}
	r, g, b := srgbRGBToDisplayP3(col.R/col.A, col.G/col.A, col.B/col.A)
	return scene.Color{R: r * col.A, G: g * col.A, B: b * col.A, A: col.A}
}

const (
	quadStride     = uint64(unsafe.Sizeof(quadInstance{}))
	glyphStride    = uint64(unsafe.Sizeof(glyphInstance{}))
	gradMaskStride = uint64(unsafe.Sizeof(gradMaskInstance{}))
	shadowStride   = uint64(unsafe.Sizeof(shadowInstance{}))
	imageStride    = uint64(unsafe.Sizeof(imageInstance{}))
)

// shaderSource holds every pipeline. All rendering pipelines bind the viewport
// uniform at @group(0) @binding(0) and the clip mask chain RGBA32Float data
// texture at @group(0) @binding(1); fs_atlas does not evaluate clip masks and
// therefore uses an explicit @group(0) layout binding only @binding(0). Texture
// pipelines bind the sampled/loaded texture at @group(1) @binding(0) and, for
// image/layer pipelines, the linear sampler at @group(1) @binding(1). Splitting
// per-pass @group(0) from texture @group(1) allows material bind groups to be
// reused across main and offscreen layer passes.
//
// Quads: the instance rectangle is expanded by one pixel so anti-aliased edges
// are rasterized; the fragment shader evaluates a rounded-rectangle SDF for
// the outer edge and for the inner edge of the border, mixes border and fill
// in premultiplied space, and returns straight alpha for SrcAlpha blending.
// Pixel-aligned edges stay crisp: pixel centers are 0.5px from the edge.
//
// Glyphs: quads are already snapped to whole pixels and map 1:1 to atlas
// texels, so the atlas is read with textureLoad (no sampler, no filtering).
// The atlas pipeline reuses the glyph vertex shader to copy texels between
// atlas textures when glyphs are evicted.
//
// Shadows: the closed-form blurred rounded rectangle of Evan Wallace
// ("Fast Rounded Rectangle Shadows"): the Gaussian is integrated exactly
// along x with erf and sampled four times along y. The draw quad is the
// casting rectangle grown by three standard deviations plus one pixel.
//
// Images: premultiplied texels sampled with a linear sampler, masked by the
// same rounded-rectangle SDF as quads, and blended as premultiplied color.
//
// Layers: a page texture holding premultiplied layer content, composited
// as a quad mapped by p' = origin + M(p - origin). Each fragment maps its
// pixel center back through the inverse of M; an untransformed layer reads
// its texel exactly with textureLoad and nothing outside its pixels, a
// transformed one samples linearly, clamped to the transparent border texels
// around the layer. A layer with a general plane transform (ADR-091) is
// mapped by its homography H instead, in the same pipeline: the vertex
// shader emits homogeneous clip coordinates with w = w' and z = NEAR_PLANE
// (scene.NearPlane), so the GPU's depth clipping cuts off what lies behind
// the near plane, and passes the rows of the inverse of H, through which
// each fragment maps its pixel center back.
//
// Rounded clips: every rendering fragment shader multiplies its coverage by
// clip_mask_chain, walking up to MAX_CLIP_MASK_DEPTH (scene.MaxClipMaskDepth)
// masks stored as 4 vec4<f32> texels per mask in a 256-wide RGBA32Float data
// texture with plain float32 integer indices (-1.0 ends a chain). Each mask is
// sampled at four rotated-grid taps (an analytic ramp on straight edges), and
// the chain keeps the per-tap minimum.
const shaderSource = `
const MAX_CLIP_MASK_DEPTH: i32 = 32;
const NEAR_PLANE: f32 = 0.001;

struct Viewport { size: vec2<f32>, pad: vec2<f32> };
@group(0) @binding(0) var<uniform> viewport: Viewport;
@group(0) @binding(1) var mask_tex: texture_2d<f32>;

// Glyph/mask pipeline: the R8 coverage texture. Image/layer pipeline: texture + sampler.
@group(1) @binding(0) var tex: texture_2d<f32>;
@group(1) @binding(1) var samp: sampler;

fn corner(i: u32) -> vec2<f32> {
	var c = array<vec2<f32>, 6>(
		vec2<f32>(0.0, 0.0), vec2<f32>(1.0, 0.0), vec2<f32>(0.0, 1.0),
		vec2<f32>(0.0, 1.0), vec2<f32>(1.0, 0.0), vec2<f32>(1.0, 1.0));
	return c[i];
}

fn to_clip(p: vec2<f32>) -> vec4<f32> {
	return vec4<f32>(p.x / viewport.size.x * 2.0 - 1.0, 1.0 - p.y / viewport.size.y * 2.0, 0.0, 1.0);
}

// safe_length computes length(v) without intermediate x*x + y*y overflow
// (|v| > ~1.3e19) or underflow (|v| < ~1.4e-17) while preserving exact IEEE-754
// mantissa bits via power-of-two scaling and returning +Inf (never NaN) for
// infinite inputs.
fn safe_length(v: vec2<f32>) -> f32 {
	let a = abs(v);
	let m = max(a.x, a.y);
	let down = select(select(1.0, 0x1p-70, m > 0x1p56), 0x1p96, m < 0x1p-56);
	let up = select(select(1.0, 0x1p70, m > 0x1p56), 0x1p-96, m < 0x1p-56);
	return length(a * down) * up;
}

// Signed distance to a rounded rectangle [0, size.x] x [0, size.y] with four
// CSS-normalized corner radii (TL, TR, BR, BL). Evaluating each corner box and
// taking max with the four straight edges stays exact and continuous even for
// large asymmetric corners (e.g. 100x100 with TL=80, TR=20) without midline seams.
fn sd_round_rect4(pt: vec2<f32>, size: vec2<f32>, radii_in: vec4<f32>) -> f32 {
	let r = clamp(radii_in, vec4<f32>(0.0), vec4<f32>(max(min(size.x, size.y), 0.0)));
	let s = max(-pt, pt - size);
	var d = safe_length(max(s, vec2<f32>(0.0))) + min(max(s.x, s.y), 0.0);
	let q_tl = vec2<f32>(r.x) - pt;
	let hit_tl = all(vec3<f32>(r.x, q_tl.x, q_tl.y) > vec3<f32>(0.0));
	d = select(d, max(d, safe_length(q_tl) - r.x), hit_tl);
	let q_tr = vec2<f32>(pt.x - (size.x - r.y), r.y - pt.y);
	let hit_tr = all(vec3<f32>(r.y, q_tr.x, q_tr.y) > vec3<f32>(0.0));
	d = select(d, max(d, safe_length(q_tr) - r.y), hit_tr);
	let q_br = pt - (size - vec2<f32>(r.z));
	let hit_br = all(vec3<f32>(r.z, q_br.x, q_br.y) > vec3<f32>(0.0));
	d = select(d, max(d, safe_length(q_br) - r.z), hit_br);
	let q_bl = vec2<f32>(r.w - pt.x, pt.y - (size.y - r.w));
	let hit_bl = all(vec3<f32>(r.w, q_bl.x, q_bl.y) > vec3<f32>(0.0));
	d = select(d, max(d, safe_length(q_bl) - r.w), hit_bl);
	return d;
}

// First-order signed distance to an inner-border ellipse corner with semi-axes
// er and offset toward > 0 from the ellipse center. Evaluates q = toward / er
// directly (with per-axis power-of-two scaling only when toward/er would
// overflow f32) so toward.i == er.i stays exact without pre-rounded k*toward
// sign inversion, uses Sterbenz exact (toward - er) + rationalized b^2/(d+a)
// near the contour, and scales grad = ||q*k|| / r_min via safe_length to avoid
// squaring overflow or FTZ underflow across [1e-5, 3.4e38].
fn ellipse_corner_dist(toward: vec2<f32>, er: vec2<f32>, dist: f32) -> f32 {
	let valid = all(
		vec4<f32>(er.x, er.y, toward.x, toward.y) >
		vec4<f32>(1e-5, 1e-5, 0.0, 0.0)
	);
	let cap = vec2<f32>(3.4e38);
	let overflow_toward = any(toward > cap);
	let safe_er = select(vec2<f32>(1.0), min(er, cap), valid);
	let safe_toward = select(vec2<f32>(1.0), min(toward, cap), valid);
	let r_min = min(safe_er.x, safe_er.y);
	let use_q_scale = any((safe_toward > vec2<f32>(0x1p100)) & (safe_er < vec2<f32>(0x1p20)));
	let q_scale = select(1.0, 0x1p-32, use_q_scale);
	let q = (safe_toward * q_scale) / safe_er;
	let d_s = safe_length(q);
	let k = vec2<f32>(r_min) / safe_er;
	let g_s = safe_length(q * k);
	let take = select(false, g_s > 0.0, valid);
	let safe_g_s = select(1.0, g_s, take);
	let q_x_dom = q.x >= q.y;
	let a = select(q.y, q.x, q_x_dom);
	let b = select(q.x, q.y, q_x_dom);
	let dom_diff = select((safe_toward.y - safe_er.y) * k.y, (safe_toward.x - safe_er.x) * k.x, q_x_dom);
	let near = (!use_q_scale) & (a >= 0.5) & (a <= 2.0);
	let d_r_near = dom_diff + b * ((b / max(d_s + a, 1.0)) * r_min);
	let d_r_far = (d_s - q_scale) * (r_min / q_scale);
	let d_r = select(d_r_far, d_r_near, near);
	let delta_fin = select(d_r * (d_s / safe_g_s), 0.0, d_r == 0.0);
	let delta = select(delta_fin, 3.4e38, overflow_toward);
	let candidate = max(dist, delta);
	return select(dist, candidate, take);
}

// Signed distance to the inner border contour in clip-local coordinates
// pt = p - rect.xy. Empty inner boxes return 1e9 so analytic coverage clamps
// to 0.0 and RGSS samples evaluate outside.
fn inner_sdf_local(pt: vec2<f32>, size: vec2<f32>, radii_in: vec4<f32>, edges: vec4<f32>) -> f32 {
	let start = edges.wx;
	let end = size - edges.yz;
	let empty = any(end <= start);
	let r = clamp(radii_in, vec4<f32>(0.0), vec4<f32>(max(min(size.x, size.y), 0.0)));
	let straight = max(start - pt, pt - end);
	var distance = max(straight.x, straight.y);
	let er_tl = vec2<f32>(r.x) - edges.wx;
	distance = ellipse_corner_dist(start - pt + er_tl, er_tl, distance);
	let er_tr = vec2<f32>(r.y) - edges.yx;
	distance = ellipse_corner_dist(vec2<f32>(pt.x - end.x, start.y - pt.y) + er_tr, er_tr, distance);
	let er_br = vec2<f32>(r.z) - edges.yz;
	distance = ellipse_corner_dist(pt - end + er_br, er_br, distance);
	let er_bl = vec2<f32>(r.w) - edges.wz;
	distance = ellipse_corner_dist(vec2<f32>(start.x - pt.x, pt.y - end.y) + er_bl, er_bl, distance);
	return select(distance, 1e9, empty);
}

fn inner_sdf(p: vec2<f32>, rect: vec4<f32>, radii_in: vec4<f32>, edges: vec4<f32>) -> f32 {
	return inner_sdf_local(p - rect.xy, rect.zw, radii_in, edges);
}

// Coverage of the inner border contour. Outer corner centers stay fixed:
// each adjacent side reduces the matching ellipse radius. All four corner boxes
// are tested independently and combined with max to avoid midline seams on
// large asymmetric corners.
fn inner_mask(p: vec2<f32>, rect: vec4<f32>, radii_in: vec4<f32>, edges: vec4<f32>) -> f32 {
	return clamp(0.5 - inner_sdf(p, rect, radii_in, edges), 0.0, 1.0);
}

fn clip_mask_sample(p: vec2<f32>, clip: vec4<f32>, radii: vec4<f32>, insets: vec4<f32>) -> vec4<f32> {
	if (all(radii <= vec4<f32>(0.0))) {
		return vec4<f32>(1.0);
	}
	let o0 = vec2<f32>(-0.375, -0.125);
	let o1 = vec2<f32>(0.125, -0.375);
	let o2 = vec2<f32>(0.375, 0.125);
	let o3 = vec2<f32>(-0.125, 0.375);
	if (any(insets > vec4<f32>(0.0))) {
		let pt = p - clip.xy;
		let start = insets.wx;
		let end = clip.zw - insets.yz;
		if (any(end <= start)) {
			return vec4<f32>(0.0);
		}
		// inner_sdf is not globally 1-Lipschitz on high-eccentricity ellipses;
		// only pixels outside all straight inner edges by >= 0.55 px have every
		// RGSS tap >= +0.175 px (> +0.125 px ramp cutoff) -> 0.0.
		let straight = max(start - pt, pt - end);
		if (max(straight.x, straight.y) >= 0.55) {
			return vec4<f32>(0.0);
		}
		let dists = vec4<f32>(
			inner_sdf_local(pt + o0, clip.zw, radii, insets),
			inner_sdf_local(pt + o1, clip.zw, radii, insets),
			inner_sdf_local(pt + o2, clip.zw, radii, insets),
			inner_sdf_local(pt + o3, clip.zw, radii, insets),
		);
		return clamp(vec4<f32>(0.5) - 4.0 * dists, vec4<f32>(0.0), vec4<f32>(1.0));
	}
	let pt = p - clip.xy;
	let d = sd_round_rect4(pt, clip.zw, radii);
	// sd_round_rect4 is 1-Lipschitz, max ||o_k|| ~= 0.3953, and ramp saturates at |d_k| = 0.125;
	// 0.3953 + 0.125 = 0.5203 < 0.55.
	if (d <= -0.55) {
		return vec4<f32>(1.0);
	}
	if (d >= 0.55) {
		return vec4<f32>(0.0);
	}
	let dists = vec4<f32>(
		sd_round_rect4(pt + o0, clip.zw, radii),
		sd_round_rect4(pt + o1, clip.zw, radii),
		sd_round_rect4(pt + o2, clip.zw, radii),
		sd_round_rect4(pt + o3, clip.zw, radii),
	);
	return clamp(vec4<f32>(0.5) - 4.0 * dists, vec4<f32>(0.0), vec4<f32>(1.0));
}

// clip_mask_chain evaluates the clip mask chain starting at head_idx in the
// 256-wide RGBA32Float mask_tex (64 masks per row, 4 texels per mask): at most
// MAX_CLIP_MASK_DEPTH masks, ending at a -1.0 parent. Every mask is sampled at
// the same four RGSS taps and the chain keeps the per-tap minimum, so the
// coverage is that of the geometric intersection, not a product of edges.
fn clip_mask_chain(p: vec2<f32>, head_idx: f32) -> f32 {
	if (head_idx < -0.5) {
		return 1.0;
	}
	var acc = vec4<f32>(1.0);
	var idx = u32(head_idx + 0.5);
	for (var step: i32 = 0; step < MAX_CLIP_MASK_DEPTH; step += 1) {
		let row = i32(idx >> 6u);
		let base_x = i32((idx & 63u) << 2u);
		let rect = textureLoad(mask_tex, vec2<i32>(base_x, row), 0);
		let radii = textureLoad(mask_tex, vec2<i32>(base_x + 1, row), 0);
		let insets = textureLoad(mask_tex, vec2<i32>(base_x + 2, row), 0);
		let mask_meta = textureLoad(mask_tex, vec2<i32>(base_x + 3, row), 0);
		acc = min(acc, clip_mask_sample(p, rect, radii, insets));
		if (all(acc <= vec4<f32>(0.0))) {
			return 0.0;
		}
		if (mask_meta.x < -0.5) {
			break;
		}
		idx = u32(mask_meta.x + 0.5);
	}
	return dot(acc, vec4<f32>(0.25));
}

struct QuadOut {
	@builtin(position) pos: vec4<f32>,
	@location(0) local: vec2<f32>,
	@location(1) @interpolate(flat) half_size: vec2<f32>,
	@location(2) @interpolate(flat) fill: vec4<f32>,
	@location(3) @interpolate(flat) border: vec4<f32>,
	@location(4) @interpolate(flat) radii: vec4<f32>,
	@location(5) @interpolate(flat) params: vec4<f32>,
	@location(6) @interpolate(flat) edges: vec4<f32>,
};

@vertex
fn vs_quad(@builtin(vertex_index) vi: u32,
	@location(0) rect: vec4<f32>, @location(1) fill: vec4<f32>,
	@location(2) border: vec4<f32>, @location(3) radii: vec4<f32>,
	@location(4) params: vec4<f32>, @location(5) edges: vec4<f32>) -> QuadOut {
	var lo = rect.xy;
	var size = rect.zw;
	let full_half = size * 0.5;
	// Above twice maxSafeBatchCoord at least one edge is a barrier.
	// Plain, unmasked fills or exact circles (whose fragment shader uses
	// params.zw + full_half rather than rect edges) discard distant vertices.
	if (any(size > vec2<f32>(2097152.0)) && (params.x >= 2.0 || (params.x == 0.0 &&
		params.y < 0.0 && all(radii == vec4<f32>(0.0))))) {
		let lower = vec2<f32>(-1.0);
		let upper = viewport.size + vec2<f32>(1.0);
		lo = clamp(rect.xy, lower, upper);
		size = clamp(rect.xy + rect.zw, lower, upper) - lo;
	}
	let half = size * 0.5;
	let center = lo + half;
	let p = center + (corner(vi) * 2.0 - 1.0) * (half + vec2<f32>(1.0));
	var o: QuadOut;
	o.pos = to_clip(p);
	o.local = p - center;
	if (params.x >= 2.0) {
		o.half_size = full_half;
	} else {
		o.half_size = half;
	}
	o.fill = fill;
	o.border = border;
	o.radii = radii;
	o.params = params;
	o.edges = edges;
	return o;
}

@fragment
fn fs_quad(in: QuadOut) -> @location(0) vec4<f32> {
	var outer: f32;
	var inner = 1.0;
	if (in.params.x >= 2.0) {
		let r = in.half_size.x;
		let dxy = abs(in.pos.xy - in.params.zw);
		let a = max(dxy.x, dxy.y);
		let b = min(dxy.x, dxy.y);
		var outer_d = -r;
		if (a > 0.0) {
			outer_d = (a - r) + (b * b) / (sqrt(a * a + b * b) + a);
		}
		outer = clamp(0.5 - outer_d, 0.0, 1.0);
		if (in.params.x >= 3.0) {
			var covered = 0.0;
			if (r - in.edges.x > 0.0) {
				covered = clamp(0.5 - (outer_d + in.edges.x), 0.0, 1.0);
			}
			inner = min(outer, covered) / max(outer, 1e-8);
		}
	} else {
		let half = in.half_size;
		let size = half * 2.0;
		outer = clamp(0.5 - sd_round_rect4(in.local + half, size, in.radii), 0.0, 1.0);
		if (in.params.x > 0.0) {
			// Both uniform and nonuniform borders share the concentric 4-corner
			// inner contour so outer corner centers stay fixed even for large
			// asymmetric corners. Dividing by outer preserves fractional edges.
			let covered = inner_mask(in.local, vec4<f32>(-half, size), in.radii, in.edges);
			inner = min(outer, covered) / max(outer, 1e-8);
		}
	}
	let pm = mix(in.border.rgb * in.border.a, in.fill.rgb * in.fill.a, inner);
	let a = mix(in.border.a, in.fill.a, inner);
	let cover = outer * clip_mask_chain(in.pos.xy, in.params.y);
	if (a * cover <= 0.0) {
		return vec4<f32>(0.0);
	}
	return vec4<f32>(pm / a, a * cover);
}

struct GlyphOut {
	@builtin(position) pos: vec4<f32>,
	@location(0) uv: vec2<f32>,
	@location(1) @interpolate(flat) color: vec4<f32>,
	@location(2) @interpolate(flat) params: vec2<f32>,
};

@vertex
fn vs_glyph(@builtin(vertex_index) vi: u32,
	@location(0) rect: vec4<f32>, @location(1) uv: vec4<f32>,
	@location(2) color: vec4<f32>) -> GlyphOut {
	let c = corner(vi);
	var o: GlyphOut;
	o.pos = to_clip(rect.xy + c * rect.zw);
	o.uv = uv.xy + c * rect.zw;
	o.color = color;
	o.params = uv.zw;
	return o;
}

@fragment
fn fs_glyph(in: GlyphOut) -> @location(0) vec4<f32> {
	let raw_coverage = textureLoad(tex, vec2<i32>(floor(in.uv)), 0).r;
	let k = in.params.y;
	let coverage = (raw_coverage * (k + 1.0)) / (raw_coverage * k + 1.0);
	return vec4<f32>(in.color.rgb, in.color.a * coverage * clip_mask_chain(in.pos.xy, in.params.x));
}

// Atlas eviction: drawn with vs_glyph into a new R8 atlas, copies the old
// atlas texels at uv to the instance rectangle (opaque, so blending keeps
// the source value). It does not call clip_mask_chain, so @group(0) only
// binds viewport.
@fragment
fn fs_atlas(in: GlyphOut) -> @location(0) vec4<f32> {
	return vec4<f32>(textureLoad(tex, vec2<i32>(floor(in.uv)), 0).r, 0.0, 0.0, 1.0);
}

struct GradMaskOut {
	@builtin(position) pos: vec4<f32>,
	@location(0) uv: vec2<f32>,
	@location(1) local: vec2<f32>,
	@location(2) @interpolate(flat) grad: vec4<f32>,
	@location(3) @interpolate(flat) c0: vec4<f32>,
	@location(4) @interpolate(flat) c1: vec4<f32>,
	@location(5) @interpolate(flat) clip_idx: f32,
};

@vertex
fn vs_grad_mask(@builtin(vertex_index) vi: u32,
	@location(0) rect: vec4<f32>, @location(1) uv: vec4<f32>,
	@location(2) grad: vec4<f32>, @location(3) c0: vec4<f32>,
	@location(4) c1: vec4<f32>) -> GradMaskOut {
	let c = corner(vi);
	var o: GradMaskOut;
	o.local = c * rect.zw;
	o.pos = to_clip(rect.xy + o.local);
	o.uv = uv.xy + o.local;
	o.grad = grad;
	o.c0 = c0;
	o.c1 = c1;
	o.clip_idx = uv.z;
	return o;
}

@fragment
fn fs_grad_mask(in: GradMaskOut) -> @location(0) vec4<f32> {
	let coverage = textureLoad(tex, vec2<i32>(floor(in.uv)), 0).r;
	let t = clamp(in.grad.x + in.local.x * in.grad.y + in.local.y * in.grad.z, 0.0, 1.0);
	let pm = mix(in.c0, in.c1, t);
	let weight = coverage * in.grad.w * clip_mask_chain(in.pos.xy, in.clip_idx);
	return pm * weight;
}

struct ShadowOut {
	@builtin(position) pos: vec4<f32>,
	@location(0) @interpolate(flat) rect: vec4<f32>,
	@location(1) @interpolate(flat) color: vec4<f32>,
	@location(2) @interpolate(flat) radii: vec4<f32>,
	@location(3) @interpolate(flat) params: vec4<f32>,
};

@vertex
fn vs_shadow(@builtin(vertex_index) vi: u32,
	@location(0) rect: vec4<f32>, @location(1) color: vec4<f32>,
	@location(2) radii: vec4<f32>, @location(3) params: vec4<f32>) -> ShadowOut {
	let margin = vec2<f32>(3.0 * params.x + 1.0);
	var o: ShadowOut;
	o.pos = to_clip(rect.xy - margin + corner(vi) * (rect.zw + 2.0 * margin));
	o.rect = rect;
	o.color = color;
	o.radii = radii;
	o.params = params;
	return o;
}

fn gaussian(x: f32, sigma: f32) -> f32 {
	return exp(-(x * x) / (2.0 * sigma * sigma)) / (2.5066283 * sigma);
}

// erf2 approximates erf (Abramowitz and Stegun 7.1.27, error < 5e-4).
fn erf2(v: vec2<f32>) -> vec2<f32> {
	let s = sign(v);
	// At 8 the result already rounds to sign(v) in f32. Bound each
	// lane before evaluating the sixteenth-degree denominator.
	let a = min(abs(v), vec2<f32>(8.0));
	let r1 = 1.0 + (0.278393 + (0.230389 + (0.000972 + 0.078108 * a) * a) * a) * a;
	let r2 = r1 * r1;
	return s - s / (r2 * r2);
}

fn shadow_edge_inset(dy_top: f32, dy_bot: f32, r_top: f32, r_bot: f32) -> f32 {
	if (dy_top < r_top) {
		let d = r_top - dy_top;
		return r_top - sqrt(max(0.0, r_top * r_top - d * d));
	}
	if (dy_bot < r_bot) {
		let d = r_bot - dy_bot;
		return r_bot - sqrt(max(0.0, r_bot * r_bot - d * d));
	}
	return 0.0;
}

// shadow_x is the blurred coverage along x of the row row_y of a rounded
// rectangle with per-corner radii centered at the origin.
fn shadow_x(x: f32, row_y: f32, sigma: f32, radii: vec4<f32>, half: vec2<f32>) -> f32 {
	let dy_top = row_y + half.y;
	let dy_bot = half.y - row_y;
	let left = -half.x + shadow_edge_inset(dy_top, dy_bot, radii.x, radii.w);
	let right = half.x - shadow_edge_inset(dy_top, dy_bot, radii.y, radii.z);
	if (right <= left) {
		return 0.0;
	}
	let integral = 0.5 + 0.5 * erf2(vec2<f32>(x - right, x - left) * (0.70710678 / sigma));
	return integral.y - integral.x;
}

@fragment
fn fs_shadow(in: ShadowOut) -> @location(0) vec4<f32> {
	let half = in.rect.zw * 0.5;
	let p = in.pos.xy - (in.rect.xy + half);
	let sigma = in.params.x;
	let radii = clamp(in.radii, vec4<f32>(0.0), vec4<f32>(max(min(in.rect.z, in.rect.w), 0.0)));
	// The vertical Gaussian is only sampled where it overlaps the shape.
	let low = p.y - half.y;
	let high = p.y + half.y;
	let start = clamp(-3.0 * sigma, low, high);
	let end = clamp(3.0 * sigma, low, high);
	let step = (end - start) / 4.0;
	var y = start + step * 0.5;
	var a = 0.0;
	for (var i = 0; i < 4; i += 1) {
		a += shadow_x(p.x, p.y - y, sigma, radii, half) * gaussian(y, sigma) * step;
		y += step;
	}
	a = clamp(a, 0.0, 1.0) * clip_mask_chain(in.pos.xy, in.params.y);
	return vec4<f32>(in.color.rgb, in.color.a * a);
}

fn mul2(m: vec4<f32>, v: vec2<f32>) -> vec2<f32> {
	return vec2<f32>(m.x * v.x + m.y * v.y, m.z * v.x + m.w * v.y);
}

fn seg_edge_dist(s_in: f32, t: f32, h_lo: f32, h_hi: f32) -> f32 {
	let dt = max(max(h_lo - t, t - h_hi), 0.0);
	return length(vec2<f32>(s_in, dt));
}

fn affine_edge_dist(s_in: f32, t: f32, h: vec2<f32>, is_active: bool, is_seam: bool, inside: bool, in_other_pair: bool) -> f32 {
	if (!is_active) {
		return 1e9;
	}
	if (!is_seam) {
		return seg_edge_dist(s_in, t, h.x, h.y);
	}
	if (inside) {
		return s_in;
	}
	if (in_other_pair && s_in < 0.0) {
		return -s_in;
	}
	return 1e9;
}

fn srgb_to_linear_ch(c: f32) -> f32 {
	let x = max(c, 0.0);
	if (x <= 0.04045) {
		return x / 12.92;
	}
	return pow((x + 0.055) / 1.055, 2.4);
}

fn linear_to_srgb_ch(c: f32) -> f32 {
	let x = clamp(c, 0.0, 1.0);
	if (x <= 0.0031308) {
		return x * 12.92;
	}
	return 1.055 * pow(x, 1.0 / 2.4) - 0.055;
}

fn extended_srgb_eotf_ch(c: f32) -> f32 {
	let a = abs(c);
	if (a <= 0.04045) {
		return sign(c) * (a / 12.92);
	}
	return sign(c) * pow((a + 0.055) / 1.055, 2.4);
}

fn apply_image_color_xform(texel: vec4<f32>, color_xform: u32) -> vec4<f32> {
	if (color_xform == 0u) {
		return texel;
	}
	if (!(texel.a > 0.0)) {
		return vec4<f32>(0.0);
	}
	if (color_xform == 3u || color_xform == 4u) {
		let extended_straight = texel.rgb / texel.a;
		let extended_lin = vec3<f32>(
			extended_srgb_eotf_ch(extended_straight.r),
			extended_srgb_eotf_ch(extended_straight.g),
			extended_srgb_eotf_ch(extended_straight.b),
		);
		var extended_mapped = extended_lin;
		if (color_xform == 4u) {
			// Display P3 -> Linear sRGB (D65)
			extended_mapped = vec3<f32>(
				1.22494018 * extended_lin.r - 0.22494018 * extended_lin.g,
				-0.04205695 * extended_lin.r + 1.04205695 * extended_lin.g,
				-0.01963755 * extended_lin.r - 0.07863605 * extended_lin.g + 1.09827360 * extended_lin.b,
			);
		}
		return vec4<f32>(extended_mapped * texel.a, texel.a);
	}
	let straight = texel.rgb / texel.a;
	let lin = vec3<f32>(
		srgb_to_linear_ch(straight.r),
		srgb_to_linear_ch(straight.g),
		srgb_to_linear_ch(straight.b),
	);
	var mapped = lin;
	if (color_xform == 1u) {
		// sRGB -> Display P3 (D65)
		mapped = vec3<f32>(
			0.82246197 * lin.r + 0.17753803 * lin.g,
			0.03319420 * lin.r + 0.96680580 * lin.g,
			0.01708263 * lin.r + 0.07239744 * lin.g + 0.91051993 * lin.b,
		);
	} else if (color_xform == 2u) {
		// Display P3 -> sRGB (D65)
		mapped = vec3<f32>(
			1.22494018 * lin.r - 0.22494018 * lin.g,
			-0.04205695 * lin.r + 1.04205695 * lin.g,
			-0.01963755 * lin.r - 0.07863605 * lin.g + 1.09827360 * lin.b,
		);
	} else {
		return texel;
	}
	let out_rgb = vec3<f32>(
		linear_to_srgb_ch(mapped.r),
		linear_to_srgb_ch(mapped.g),
		linear_to_srgb_ch(mapped.b),
	);
	return vec4<f32>(out_rgb * texel.a, texel.a);
}

struct ImageOut {
	@builtin(position) pos: vec4<f32>,
	@location(0) @interpolate(flat) geo0: vec4<f32>,
	@location(1) @interpolate(flat) geo1: vec4<f32>,
	@location(2) @interpolate(flat) geo2: vec4<f32>,
	@location(3) @interpolate(flat) geo3: vec4<f32>,
	@location(4) @interpolate(flat) params: vec4<f32>,
	@location(5) @interpolate(flat) uv_anchor: vec4<f32>,
	@location(6) @interpolate(flat) clamp_uv: vec4<f32>,
	@location(7) @interpolate(flat) uv_grad: vec4<f32>,
};

@vertex
fn vs_image(@builtin(vertex_index) vi: u32,
	@location(0) rect_or_box: vec4<f32>, @location(1) edge0: vec4<f32>,
	@location(2) edge1: vec4<f32>, @location(3) edge2: vec4<f32>,
	@location(4) edge3: vec4<f32>, @location(5) params: vec4<f32>,
	@location(6) uv_anchor: vec4<f32>, @location(7) clamp_uv: vec4<f32>,
	@location(8) uv_grad: vec4<f32>) -> ImageOut {
	var o: ImageOut;
	let has_affine = (u32(params.z) & 32u) != 0u;
	let c = corner(vi);
	if (!has_affine) {
		// Grown by one pixel, like quads, so fractional edges are anti-aliased.
		o.pos = to_clip(rect_or_box.xy - vec2<f32>(1.0) + c * (rect_or_box.zw + vec2<f32>(2.0)));
		o.geo0 = rect_or_box;
		o.geo1 = edge0;
	} else {
		// CPU supplies the certified float64-clipped tight tile screen box [minX, minY, maxX, maxY].
		o.pos = to_clip(mix(rect_or_box.xy, rect_or_box.zw, c));
		o.geo0 = edge0;
		o.geo1 = edge1;
	}
	o.geo2 = edge2;
	o.geo3 = edge3;
	o.params = params;
	o.uv_anchor = uv_anchor;
	o.clamp_uv = clamp_uv;
	o.uv_grad = uv_grad;
	return o;
}

@fragment
fn fs_image(in: ImageOut) -> @location(0) vec4<f32> {
	let flags = u32(in.params.z);
	let has_affine = (flags & 32u) != 0u;
	let color_xform = (flags >> 6u) & 15u;
	var edge: f32;
	var raw_uv: vec2<f32>;
	if (!has_affine) {
		let local = in.pos.xy - in.geo0.xy;
		edge = clamp(0.5 - sd_round_rect4(local, in.geo0.zw, in.geo1), 0.0, 1.0);
		raw_uv = in.uv_anchor.xy + (local / in.geo0.zw) * (in.uv_anchor.zw - in.uv_anchor.xy);
	} else {
		if ((flags & 16384u) != 0u) {
			return vec4<f32>(0.0);
		}
		let m_mask = flags & 15u;
		let active_mask = (flags >> 10u) & 15u;
		let dp = in.pos.xy - in.uv_anchor.zw;
		let n0 = in.geo0.xy;
		let n1 = in.geo0.zw;
		let t0_vec = vec2<f32>(-n0.y, n0.x);
		let t1_vec = vec2<f32>(-n1.y, n1.x);
		let s0 = dot(n0, dp);
		let s1 = dot(n1, dp);
		let d0 = in.geo1.x;
		let h0 = in.geo1.yz;
		let d1 = in.geo1.w;
		let h1 = in.geo2.xy;
		let d2 = in.geo2.z;
		let h2 = vec2<f32>(in.geo2.w, in.geo3.x);
		let d3 = in.geo3.y;
		let h3 = in.geo3.zw;
		// Strict half-open seam ownership using shared (anchor, N, split).
		let owned =
			((m_mask & 1u) == 0u || s0 >= d0) &&
			((m_mask & 2u) == 0u || s0 < d1) &&
			((m_mask & 4u) == 0u || s1 >= d2) &&
			((m_mask & 8u) == 0u || s1 < d3);
		if (!owned) {
			return vec4<f32>(0.0);
		}
		let t0 = dot(t0_vec, dp);
		let t1 = dot(t1_vec, dp);
		let s0_in = s0 - select(h0.x, d0, (m_mask & 1u) == 0u);
		let s1_in = select(h1.x, d1, (m_mask & 2u) == 0u) - s0;
		let s2_in = s1 - select(h2.x, d2, (m_mask & 4u) == 0u);
		let s3_in = select(h3.x, d3, (m_mask & 8u) == 0u) - s1;
		let in0 = (active_mask & 1u) == 0u || s0_in >= 0.0;
		let in1 = (active_mask & 2u) == 0u || s1_in >= 0.0;
		let in2 = (active_mask & 4u) == 0u || s2_in >= 0.0;
		let in3 = (active_mask & 8u) == 0u || s3_in >= 0.0;
		let inside = in0 && in1 && in2 && in3;
		let in_pair0 = in0 && in1;
		let in_pair1 = in2 && in3;
		let de0 = affine_edge_dist(s0_in, t0, h0, (active_mask & 1u) != 0u, (m_mask & 1u) != 0u, inside, in_pair1);
		let de1 = affine_edge_dist(s1_in, t0, h1, (active_mask & 2u) != 0u, (m_mask & 2u) != 0u, inside, in_pair1);
		let de2 = affine_edge_dist(s2_in, t1, h2, (active_mask & 4u) != 0u, (m_mask & 4u) != 0u, inside, in_pair0);
		let de3 = affine_edge_dist(s3_in, t1, h3, (active_mask & 8u) != 0u, (m_mask & 8u) != 0u, inside, in_pair0);
		let d_edge = min(min(de0, de1), min(de2, de3));
		let signed_dist = select(d_edge, -d_edge, inside);
		edge = clamp(0.5 - signed_dist, 0.0, 1.0);
		raw_uv = in.uv_anchor.xy + vec2<f32>(
			dot(in.uv_grad.xy, dp),
			dot(in.uv_grad.zw, dp),
		);
	}
	// Texture coordinates clamped to the source region.
	let uv = clamp(raw_uv, in.clamp_uv.xy, in.clamp_uv.zw);
	var texel = textureSampleLevel(tex, samp, uv, 0.0);
	if (color_xform != 0u) {
		texel = apply_image_color_xform(texel, color_xform);
	}
	// Texels are premultiplied and so is the blending of this pipeline.
	return texel * (edge * in.params.x * clip_mask_chain(in.pos.xy, in.params.y));
}

struct LayerOut {
	@builtin(position) pos: vec4<f32>,
	@location(0) @interpolate(flat) rect: vec4<f32>,
	@location(1) @interpolate(flat) src: vec4<f32>,
	@location(2) @interpolate(flat) inv: vec4<f32>,
	@location(3) @interpolate(flat) params: vec4<f32>,
	// Rows of the inverse homography in the projective mode.
	@location(4) @interpolate(flat) inv0: vec3<f32>,
	@location(5) @interpolate(flat) inv1: vec3<f32>,
	@location(6) @interpolate(flat) inv2: vec3<f32>,
};

@vertex
fn vs_layer(@builtin(vertex_index) vi: u32,
	@location(0) rect: vec4<f32>, @location(1) src: vec4<f32>,
	@location(2) m: vec4<f32>, @location(3) params: vec4<f32>,
	@location(4) persp: vec4<f32>) -> LayerOut {
	// Grown by the border texels, which give transformed edges their
	// anti-aliasing.
	let p = rect.xy - vec2<f32>(1.0) + corner(vi) * (rect.zw + vec2<f32>(2.0));
	var o: LayerOut;
	o.rect = rect;
	o.src = src;
	o.params = params;
	if (src.w == 0.0) {
		o.pos = to_clip(params.xy + mul2(m, p - params.xy));
		o.inv = vec4<f32>(m.w, -m.y, -m.z, m.x) / (m.x * m.w - m.y * m.z);
		return o;
	}
	// Projective: (x', y', w') = H·(p - origin, 1) in homogeneous clip
	// coordinates, which equal to_clip(origin + (x', y')/w') times w'. With
	// z = NEAR_PLANE the GPU's 0 <= z <= w clipping cuts off w' < NEAR_PLANE,
	// exactly, as clip coordinates are linear in p.
	let r0 = vec3<f32>(m.x, m.y, persp.x);
	let r1 = vec3<f32>(m.z, m.w, persp.y);
	let r2 = vec3<f32>(persp.z, persp.w, src.z);
	let d = vec3<f32>(p - params.xy, 1.0);
	let h = vec3<f32>(dot(r0, d), dot(r1, d), dot(r2, d));
	o.pos = vec4<f32>(2.0 * (params.x * h.z + h.x) / viewport.size.x - h.z,
		h.z - 2.0 * (params.y * h.z + h.y) / viewport.size.y, NEAR_PLANE, h.z);
	// Scale only the inverse by a positive power of two. Keep entries
	// below 2^33 so even the cubic determinant fits in f32. The common
	// factor cancels in the fragment's quotient, preserving the sign of w.
	let peak = max(max(abs(r0), abs(r1)), abs(r2));
	let largest = max(max(peak.x, peak.y), peak.z);
	let divisor = bitcast<f32>(bitcast<u32>(max(1.0, largest * 0x1p-32)) & 0x7f800000u);
	let a = r0 / divisor;
	let b = r1 / divisor;
	let c = r2 / divisor;
	let c0 = cross(b, c);
	let c1 = cross(c, a);
	let c2 = cross(a, b);
	let det = dot(a, c0);
	o.inv0 = vec3<f32>(c0.x, c1.x, c2.x) / det;
	o.inv1 = vec3<f32>(c0.y, c1.y, c2.y) / det;
	o.inv2 = vec3<f32>(c0.z, c1.z, c2.z) / det;
	return o;
}

@fragment
fn fs_layer(in: LayerOut) -> @location(0) vec4<f32> {
	let d = in.pos.xy - in.params.xy;
	// The content point under the pixel, written so that it is exactly the
	// pixel center for an untransformed layer.
	var s = in.pos.xy + (mul2(in.inv, d) - d);
	if (in.src.w != 0.0) {
		// Evaluate inverse(H)·(d, 1) up to a positive common factor at the pixel center.
		let q = vec3<f32>(d, 1.0);
		let sw = dot(in.inv2, q);
		if (!(sw > 0.0)) {
			return vec4<f32>(0.0);
		}
		s = in.params.xy + vec2<f32>(dot(in.inv0, q), dot(in.inv1, q)) / sw;
	}
	let t = clamp(s - in.rect.xy + in.src.xy, in.src.xy - vec2<f32>(0.5), in.src.xy + in.rect.zw + vec2<f32>(0.5));
	var texel: vec4<f32>;
	if (in.src.w == 0.0 && all(in.inv == vec4<f32>(1.0, 0.0, 0.0, 1.0))) {
		// Untransformed layers have no border texels: pixels around them
		// read nothing.
		if (any(s < in.rect.xy) || any(s >= in.rect.xy + in.rect.zw)) {
			return vec4<f32>(0.0);
		}
		texel = textureLoad(tex, vec2<i32>(floor(t)), 0);
	} else {
		texel = textureSampleLevel(tex, samp, t / vec2<f32>(textureDimensions(tex)), 0.0);
	}
	// Pages hold premultiplied color and so is the blending of this pipeline.
	return texel * (in.params.z * clip_mask_chain(in.pos.xy, in.params.w));
}
`

// pipelineSet holds the pipelines for one target format.
type pipelineSet struct {
	format   webgpu.TextureFormat
	quad     webgpu.RenderPipeline
	glyph    webgpu.RenderPipeline
	gradMask webgpu.RenderPipeline
	shadow   webgpu.RenderPipeline
	image    webgpu.RenderPipeline
	layer    webgpu.RenderPipeline // composites layer pages
}

// shaderModule compiles shaderSource once.
func (c *Context) shaderModule() error {
	if c.shader != 0 {
		return nil
	}
	m := c.draw.CreateShaderModule(webgpu.ShaderModuleDescriptor{Label: "ambi", Code: shaderSource})
	if m == 0 {
		return c.faultOr("gpu: shader module creation failed")
	}
	if err := c.fault(); err != nil {
		c.draw.ReleaseShaderModule(m)
		return err
	}
	c.shader = m
	return nil
}

func (c *Context) ensureLayouts() error {
	if c.layoutAtlasCopy != 0 {
		return nil
	}
	if err := c.fault(); err != nil {
		return err
	}
	var (
		g0, g0Viewport, g1Tex, g1TexSamp webgpu.BindGroupLayout
		l0, l01Tex, l01Samp, lAtlasCopy  webgpu.PipelineLayout
	)
	ok := false
	defer func() {
		if ok {
			return
		}
		for _, pl := range []webgpu.PipelineLayout{lAtlasCopy, l01Samp, l01Tex, l0} {
			if pl != 0 {
				c.draw.ReleasePipelineLayout(pl)
			}
		}
		for _, bgl := range []webgpu.BindGroupLayout{g1TexSamp, g1Tex, g0Viewport, g0} {
			if bgl != 0 {
				c.draw.ReleaseBindGroupLayout(bgl)
			}
		}
	}()
	createBGL := func(desc webgpu.BindGroupLayoutDescriptor) (webgpu.BindGroupLayout, error) {
		h := c.draw.CreateBindGroupLayout(desc)
		if h == 0 {
			return 0, c.faultOr("gpu: bind group layout creation failed")
		}
		if err := c.fault(); err != nil {
			c.draw.ReleaseBindGroupLayout(h)
			return 0, err
		}
		return h, nil
	}
	createPL := func(desc webgpu.PipelineLayoutDescriptor) (webgpu.PipelineLayout, error) {
		h := c.draw.CreatePipelineLayout(desc)
		if h == 0 {
			return 0, c.faultOr("gpu: pipeline layout creation failed")
		}
		if err := c.fault(); err != nil {
			c.draw.ReleasePipelineLayout(h)
			return 0, err
		}
		return h, nil
	}
	var err error
	g0, err = createBGL(webgpu.BindGroupLayoutDescriptor{
		Label:      "group0",
		EntryCount: 2,
		Entries: [4]webgpu.BindGroupLayoutEntry{
			{Binding: 0, Visibility: webgpu.ShaderStageVertex, Buffer: webgpu.BufferBindingUniform},
			{Binding: 1, Visibility: webgpu.ShaderStageFragment, TextureSample: webgpu.TextureSampleUnfilterableFloat},
		},
	})
	if err != nil {
		return err
	}
	g0Viewport, err = createBGL(webgpu.BindGroupLayoutDescriptor{
		Label:      "group0Viewport",
		EntryCount: 1,
		Entries: [4]webgpu.BindGroupLayoutEntry{
			{Binding: 0, Visibility: webgpu.ShaderStageVertex, Buffer: webgpu.BufferBindingUniform},
		},
	})
	if err != nil {
		return err
	}
	g1Tex, err = createBGL(webgpu.BindGroupLayoutDescriptor{
		Label:      "group1Tex",
		EntryCount: 1,
		Entries: [4]webgpu.BindGroupLayoutEntry{
			{Binding: 0, Visibility: webgpu.ShaderStageFragment, TextureSample: webgpu.TextureSampleUnfilterableFloat},
		},
	})
	if err != nil {
		return err
	}
	g1TexSamp, err = createBGL(webgpu.BindGroupLayoutDescriptor{
		Label:      "group1TexSampler",
		EntryCount: 2,
		Entries: [4]webgpu.BindGroupLayoutEntry{
			{Binding: 0, Visibility: webgpu.ShaderStageFragment, TextureSample: webgpu.TextureSampleFloat},
			{Binding: 1, Visibility: webgpu.ShaderStageFragment, Sampler: webgpu.SamplerBindingFiltering},
		},
	})
	if err != nil {
		return err
	}
	l0, err = createPL(webgpu.PipelineLayoutDescriptor{
		Label:                "layout0",
		BindGroupLayoutCount: 1,
		BindGroupLayouts:     [2]webgpu.BindGroupLayout{g0},
	})
	if err != nil {
		return err
	}
	l01Tex, err = createPL(webgpu.PipelineLayoutDescriptor{
		Label:                "layout01Tex",
		BindGroupLayoutCount: 2,
		BindGroupLayouts:     [2]webgpu.BindGroupLayout{g0, g1Tex},
	})
	if err != nil {
		return err
	}
	l01Samp, err = createPL(webgpu.PipelineLayoutDescriptor{
		Label:                "layout01TexSampler",
		BindGroupLayoutCount: 2,
		BindGroupLayouts:     [2]webgpu.BindGroupLayout{g0, g1TexSamp},
	})
	if err != nil {
		return err
	}
	lAtlasCopy, err = createPL(webgpu.PipelineLayoutDescriptor{
		Label:                "layoutAtlasCopy",
		BindGroupLayoutCount: 2,
		BindGroupLayouts:     [2]webgpu.BindGroupLayout{g0Viewport, g1Tex},
	})
	if err != nil {
		return err
	}
	c.group0Layout, c.group0ViewportLayout, c.group1TexLayout, c.group1TexSamplerLayout = g0, g0Viewport, g1Tex, g1TexSamp
	c.layout0, c.layout01Tex, c.layout01TexSamp, c.layoutAtlasCopy = l0, l01Tex, l01Samp, lAtlasCopy
	ok = true
	return nil
}

func (c *Context) releaseLayouts() {
	for _, pl := range []webgpu.PipelineLayout{c.layoutAtlasCopy, c.layout01TexSamp, c.layout01Tex, c.layout0} {
		if pl != 0 {
			c.draw.ReleasePipelineLayout(pl)
		}
	}
	c.layout0, c.layout01Tex, c.layout01TexSamp, c.layoutAtlasCopy = 0, 0, 0, 0
	for _, bgl := range []webgpu.BindGroupLayout{c.group1TexSamplerLayout, c.group1TexLayout, c.group0ViewportLayout, c.group0Layout} {
		if bgl != 0 {
			c.draw.ReleaseBindGroupLayout(bgl)
		}
	}
	c.group0Layout, c.group0ViewportLayout, c.group1TexLayout, c.group1TexSamplerLayout = 0, 0, 0, 0
}

// atlasPipeline returns the pipeline that copies glyphs between atlas
// textures, creating it on first use.
func (c *Context) atlasPipeline() (webgpu.RenderPipeline, error) {
	if c.atlasCopy != 0 {
		return c.atlasCopy, nil
	}
	if err := c.shaderModule(); err != nil {
		return 0, err
	}
	if err := c.ensureLayouts(); err != nil {
		return 0, err
	}
	pipe := c.createPipeline(webgpu.TextureFormatR8Unorm, "vs_glyph", "fs_atlas", glyphStride, false, c.layoutAtlasCopy)
	if pipe == 0 {
		return 0, c.faultOr("gpu: atlas pipeline creation failed")
	}
	if err := c.fault(); err != nil {
		c.draw.ReleaseRenderPipeline(pipe)
		return 0, err
	}
	c.atlasCopy = pipe
	return c.atlasCopy, nil
}

func (c *Context) pipelines(format webgpu.TextureFormat) (*pipelineSet, error) {
	if p := c.sets[format]; p != nil {
		return p, nil
	}
	if err := c.prepareMaskTexture(0); err != nil {
		return nil, err
	}
	if err := c.shaderModule(); err != nil {
		return nil, err
	}
	if err := c.ensureLayouts(); err != nil {
		return nil, err
	}
	p := &pipelineSet{format: format}
	p.quad = c.createPipeline(format, "vs_quad", "fs_quad", quadStride, false, c.layout0)
	p.glyph = c.createPipeline(format, "vs_glyph", "fs_glyph", glyphStride, false, c.layout01Tex)
	p.gradMask = c.createPipeline(format, "vs_grad_mask", "fs_grad_mask", gradMaskStride, true, c.layout01Tex)
	p.shadow = c.createPipeline(format, "vs_shadow", "fs_shadow", shadowStride, false, c.layout0)
	p.image = c.createPipeline(format, "vs_image", "fs_image", imageStride, true, c.layout01TexSamp)
	p.layer = c.createPipeline(format, "vs_layer", "fs_layer", layerStride, true, c.layout01TexSamp)
	if p.quad == 0 || p.glyph == 0 || p.gradMask == 0 || p.shadow == 0 || p.image == 0 || p.layer == 0 {
		c.releaseSet(p)
		return nil, c.faultOr("gpu: render pipeline creation failed")
	}
	if _, err := c.mainGroup0(); err != nil {
		c.releaseSet(p)
		return nil, err
	}
	if err := c.fault(); err != nil {
		c.releaseSet(p)
		return nil, err
	}
	c.sets[format] = p
	return p, nil
}

// createPipeline builds an instanced pipeline whose instance buffer is a
// sequence of vec4<f32> attributes at locations 0, 1, ... filling stride.
// Fragment outputs are straight alpha, or premultiplied when premultiplied is set.
func (c *Context) createPipeline(format webgpu.TextureFormat, vertex, fragment string, stride uint64, premultiplied bool, layout webgpu.PipelineLayout) webgpu.RenderPipeline {
	attributes := make([]webgpu.VertexAttribute, stride/16)
	for i := range attributes {
		attributes[i] = webgpu.VertexAttribute{Offset: uint64(i) * 16, ShaderLocation: uint32(i)}
	}
	source := webgpu.BlendFactorSourceAlpha
	if premultiplied {
		source = webgpu.BlendFactorOne
	}
	return c.draw.CreateRenderPipeline(webgpu.RenderPipelineDescriptor{Label: vertex, Layout: layout, Module: c.shader,
		VertexEntry: vertex, FragmentEntry: fragment, ArrayStride: stride, Attributes: attributes,
		Format: format, SourceFactor: source, WriteMask: webgpu.ColorWriteAll})
}

func (c *Context) sharedViewportBindGroup0(s *frameUploadSlot) (webgpu.BindGroup, error) {
	if err := c.ensureLayouts(); err != nil {
		return 0, err
	}
	group := webgpu.BindGroupDescriptor{Layout: c.group0ViewportLayout, EntryCount: 1}
	group.Entries[0] = webgpu.BindGroupEntry{Binding: 0, Buffer: s.viewport, Offset: 0, Size: 16}
	g := c.draw.CreateBindGroup(group)
	if g == 0 {
		return 0, c.faultOr("gpu: atlas bind group creation failed")
	}
	if err := c.fault(); err != nil {
		c.draw.ReleaseBindGroup(g)
		return 0, err
	}
	return g, nil
}

func (c *Context) sharedBindGroup0(s *frameUploadSlot, buffer webgpu.Buffer, offset uint64) (webgpu.BindGroup, error) {
	if err := c.ensureLayouts(); err != nil {
		return 0, err
	}
	group := webgpu.BindGroupDescriptor{Layout: c.group0Layout, EntryCount: 2}
	group.Entries[0] = webgpu.BindGroupEntry{Binding: 0, Buffer: buffer, Offset: offset, Size: 16}
	group.Entries[1] = webgpu.BindGroupEntry{Binding: 1, TextureView: s.maskTexView}
	g := c.draw.CreateBindGroup(group)
	if g == 0 {
		return 0, c.faultOr("gpu: viewport bind group creation failed")
	}
	if err := c.fault(); err != nil {
		c.draw.ReleaseBindGroup(g)
		return 0, err
	}
	return g, nil
}

func (c *Context) sharedBindGroup1(layout webgpu.BindGroupLayout, view webgpu.TextureView, sampler webgpu.Sampler, failMsg string) (webgpu.BindGroup, error) {
	group := webgpu.BindGroupDescriptor{Layout: layout}
	if view != 0 {
		group.Entries[group.EntryCount] = webgpu.BindGroupEntry{Binding: 0, TextureView: view}
		group.EntryCount++
	}
	if sampler != 0 {
		group.Entries[group.EntryCount] = webgpu.BindGroupEntry{Binding: 1, Sampler: sampler}
		group.EntryCount++
	}
	g := c.draw.CreateBindGroup(group)
	if g == 0 {
		return 0, c.faultOr(failMsg)
	}
	if err := c.fault(); err != nil {
		c.draw.ReleaseBindGroup(g)
		return 0, err
	}
	return g, nil
}

func (c *Context) mainGroup0() (webgpu.BindGroup, error) {
	s := c.activeSlot()
	if s.mainGroup != 0 && s.mainGen == s.maskTexGen {
		return s.mainGroup, nil
	}
	g, err := c.sharedBindGroup0(s, s.viewport, 0)
	if err != nil {
		return 0, err
	}
	if s.mainGroup != 0 {
		c.draw.ReleaseBindGroup(s.mainGroup)
	}
	s.mainGroup, s.mainGen = g, s.maskTexGen
	return s.mainGroup, nil
}

// glyphBindGroup returns the shared @group(1) glyph bind group for the current
// atlas texture, rebuilding it after the atlas texture was replaced.
func (c *Context) glyphBindGroup() (webgpu.BindGroup, error) {
	if c.glyphTex != 0 && c.glyphGen == c.atlas.gen {
		return c.glyphTex, nil
	}
	if err := c.ensureLayouts(); err != nil {
		return 0, err
	}
	g, err := c.sharedBindGroup1(c.group1TexLayout, c.atlas.view, 0, "gpu: atlas bind group creation failed")
	if err != nil {
		return 0, err
	}
	if c.glyphTex != 0 {
		c.draw.ReleaseBindGroup(c.glyphTex)
	}
	c.glyphTex, c.glyphGen = g, c.atlas.gen
	return c.glyphTex, nil
}

func (c *Context) releaseGlyphBindGroup() {
	if c.glyphTex != 0 {
		c.draw.ReleaseBindGroup(c.glyphTex)
		c.glyphTex = 0
	}
	c.glyphGen = 0
}

func (c *Context) releaseSet(p *pipelineSet) {
	for _, pl := range []webgpu.RenderPipeline{p.quad, p.glyph, p.gradMask, p.shadow, p.image, p.layer} {
		if pl != 0 {
			c.draw.ReleaseRenderPipeline(pl)
		}
	}
	*p = pipelineSet{}
}

// faultOr returns the recorded device error, which explains most creation
// failures, or a generic error.
func (c *Context) faultOr(msg string) error {
	if err := c.fault(); err != nil {
		return fmt.Errorf("%s: %w", msg, err)
	}
	return fmt.Errorf("%s", msg)
}
