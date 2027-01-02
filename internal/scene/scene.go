// Package scene defines the ordered display list produced by the ui package
// and consumed by the GPU renderer. All coordinates are physical pixels with a
// top-left origin. A Scene is plain data: it holds no native resources.
package scene

import (
	"image"
	"math"
	"slices"
)

// Color is a straight-alpha sRGB or Extended sRGB color. Extended sRGB
// components may be negative or greater than one when the render target is
// ExtendedLinearSRGB; legacy 8-bit targets retain their [0, 1] contract.
type Color struct{ R, G, B, A float32 }

// Rect is an axis-aligned rectangle in physical pixels.
type Rect struct{ X, Y, W, H float32 }

// Intersect returns the overlap of r and o (zero size when disjoint).
func (r Rect) Intersect(o Rect) Rect {
	x0, y0 := max(r.X, o.X), max(r.Y, o.Y)
	x1, y1 := min(r.X+r.W, o.X+o.W), min(r.Y+r.H, o.Y+o.H)
	if !(x1 > x0 && y1 > y0) {
		if !finite32(x0) || !finite32(y0) {
			return Rect{}
		}
		return Rect{X: x0, Y: y0}
	}
	return Rect{X: x0, Y: y0, W: x1 - x0, H: y1 - y0}
}

// Empty reports whether r has no area.
func (r Rect) Empty() bool { return !(r.W > 0 && r.H > 0) }

// Inset returns r shrunk by d on every side (grown when d is negative).
func (r Rect) Inset(d float32) Rect {
	return Rect{X: r.X + d, Y: r.Y + d, W: r.W - 2*d, H: r.H - 2*d}
}

// UniformRadii returns four identical corner radii (top-left, top-right,
// bottom-right, bottom-left).
func UniformRadii(r float32) [4]float32 { return [4]float32{r, r, r, r} }

// ScaleRadii scales four corner radii by k, preserving +Inf when k > 0 and
// avoiding 0 * +Inf = NaN when k <= 0.
func ScaleRadii(radii [4]float32, k float32) [4]float32 {
	if !(k > 0) || math.IsInf(float64(k), 0) {
		return [4]float32{}
	}
	for i, r := range radii {
		if r > 0 {
			radii[i] = r * k
		} else {
			radii[i] = 0
		}
	}
	return radii
}

// NormalizeRadii clamps and scales four corner radii (top-left, top-right,
// bottom-right, bottom-left) for r using the CSS corner-overlap algorithm.
// Negative and NaN values become 0; +Inf becomes r.W + r.H before scaling,
// yielding a pill or circle. Scaling r and radii by the same positive factor
// commutes with normalization.
func NormalizeRadii(r Rect, radii [4]float32) [4]float32 {
	if !(r.W > 0) || !(r.H > 0) || math.IsInf(float64(r.W), 0) || math.IsInf(float64(r.H), 0) {
		return [4]float32{}
	}
	w, h := float64(r.W), float64(r.H)
	var c [4]float64
	anyPos := false
	for i, rv := range radii {
		v := float64(rv)
		switch {
		case math.IsNaN(v) || v <= 0:
			c[i] = 0
		case math.IsInf(v, 1):
			c[i] = w + h
			anyPos = true
		default:
			c[i] = v
			anyPos = true
		}
	}
	if !anyPos {
		return [4]float32{}
	}
	f := 1.0
	if sum := c[0] + c[1]; sum > w {
		f = min(f, w/sum)
	}
	if sum := c[1] + c[2]; sum > h {
		f = min(f, h/sum)
	}
	if sum := c[2] + c[3]; sum > w {
		f = min(f, w/sum)
	}
	if sum := c[3] + c[0]; sum > h {
		f = min(f, h/sum)
	}
	if f < 1 {
		for i := range c {
			c[i] *= f
		}
	}
	return [4]float32{float32(c[0]), float32(c[1]), float32(c[2]), float32(c[3])}
}

// sanitizePositiveRadii replaces non-positive and NaN corner radii with 0 and
// reports whether any corner remains positive.
func sanitizePositiveRadii(radii [4]float32) ([4]float32, bool) {
	anyPos := false
	for i, r := range radii {
		if r > 0 {
			anyPos = true
		} else {
			radii[i] = 0
		}
	}
	return radii, anyPos
}

// Quad is a filled rounded rectangle with an optional uniform inside border.
type Quad struct {
	Bounds      Rect
	Fill        Color
	BorderColor Color
	BorderWidth float32
	// Radii are the corner radii in top-left, top-right, bottom-right,
	// bottom-left order.
	Radii [4]float32
	// Redact marks a redaction placeholder: drawn as is (normally with a
	// transparent Fill, so invisible) except in the copy made by Redacted,
	// where its Fill is opaque.
	Redact bool
}

// Shadow is a Gaussian-blurred rounded rectangle, typically drawn before the
// box that casts it. The whole blurred shape is drawn, including the part
// under the box (unlike CSS box-shadow, which is clipped to the outside of
// the border box).
type Shadow struct {
	// Bounds is the shadow-casting rectangle; callers apply any offset.
	Bounds Rect
	// Radii are the corner radii of Bounds in top-left, top-right,
	// bottom-right, bottom-left order.
	Radii [4]float32
	// Blur is the blur radius as in CSS: the Gaussian standard deviation is
	// Blur/2, so the shadow fades out within about 1.5*Blur of the edge.
	Blur float32
	// Spread grows Bounds on every side before blurring (shrinks it when
	// negative); the corner radii grow or shrink with it as in CSS.
	Spread float32
	Color  Color
}

// Extent returns the area the shadow can touch: Bounds grown by Spread plus
// three standard deviations, including the renderer's minimum physical sigma.
func (s Shadow) Extent() Rect {
	const minShadowSigma = 0.2
	return s.Bounds.Inset(-(s.Spread + 3*max(s.Blur*0.5, minShadowSigma)))
}

// ColorSpace identifies the RGB color space of an image's pixels.
type ColorSpace uint8

const (
	// ColorSpaceSRGB is the default sRGB color space.
	ColorSpaceSRGB ColorSpace = iota
	// ColorSpaceDisplayP3 is Display P3 (P3 primaries, D65 white point, sRGB transfer function).
	ColorSpaceDisplayP3
)

// ImageFilter selects texel filtering when sampling an image.
type ImageFilter uint8

const (
	// FilterLinear uses bilinear filtering with half-texel source clamping.
	FilterLinear ImageFilter = iota
	// FilterNearest uses nearest-neighbor filtering without blending adjacent texels.
	FilterNearest
)

// Image draws an RGBA image scaled to Bounds with linear filtering by default.
type Image struct {
	// Bounds is the destination rectangle; when HasAffine is false the image
	// fills Bounds axis-aligned. When HasAffine is true, Bounds.X/Y is the
	// transformed origin of local (0, 0) and Bounds.W/H is the positive local
	// size before Affine is applied.
	Bounds Rect
	// SrcRect selects a sub-rectangle in source image pixel coordinates. Zero
	// samples the entire image.
	SrcRect Rect
	// Src holds the pixels, alpha-premultiplied as image.RGBA defines. It may
	// be nil on a cache hit for Key and Version. Supply pixels for each
	// version when the scene draws more than one version of an image.
	Src *image.RGBA
	// Key identifies the image and Version identifies its pixel content.
	// Keep Key stable across updates and change Version when the pixels
	// change. Immutable images can leave Version at zero.
	Key, Version uint64
	// Radii round the corners of Bounds with anti-aliased edges in top-left,
	// top-right, bottom-right, bottom-left order.
	Radii [4]float32
	// Affine holds the linear 2x2 matrix [a, b, c, d] used when HasAffine is
	// true, mapping local (lx, ly) in [0, Bounds.W] x [0, Bounds.H] to
	// (Bounds.X + a*lx + b*ly, Bounds.Y + c*lx + d*ly).
	Affine [4]float32
	// Opacity multiplies the image alpha; 0 draws nothing.
	Opacity float32
	// Filter selects linear (zero value) or nearest-neighbor sampling.
	Filter ImageFilter
	// HasAffine enables the 2x2 Affine transform on Bounds.
	HasAffine bool
	// Host marks native snapshots for explicit texture release. HostPrivate
	// is never included in Agent screenshots, including copied drag/exit imagery.
	Host, HostPrivate bool
	// ColorSpace identifies the RGB encoding of Src pixels; unknown values are
	// treated as ColorSpaceSRGB by renderers.
	ColorSpace ColorSpace
}

// Extent returns the axis-aligned bounding box enclosing the image in target coordinates.
func (img Image) Extent() Rect {
	if !img.HasAffine {
		return img.Bounds
	}
	return affineRectBounds(img.Bounds, img.Affine)
}

func affineRectBounds(b Rect, m [4]float32) Rect {
	if !ImageAffineSafe(b, m) {
		return Rect{}
	}
	bx, by, bw, bh := float64(b.X), float64(b.Y), float64(b.W), float64(b.H)
	a, c1, c2, d := float64(m[0]), float64(m[1]), float64(m[2]), float64(m[3])
	xs := [4]float64{bx, bx + a*bw, bx + c1*bh, bx + a*bw + c1*bh}
	ys := [4]float64{by, by + c2*bw, by + d*bh, by + c2*bw + d*bh}
	minX, maxX := xs[0], xs[0]
	minY, maxY := ys[0], ys[0]
	for i := 1; i < 4; i++ {
		if !finite64(xs[i]) || !finite64(ys[i]) {
			return Rect{}
		}
		minX, maxX = min(minX, xs[i]), max(maxX, xs[i])
		minY, maxY = min(minY, ys[i]), max(maxY, ys[i])
	}
	w, h := maxX-minX, maxY-minY
	rx, ry, rw, rh := float32(minX), float32(minY), float32(w), float32(h)
	if !finite64(float64(rx)) || !finite64(float64(ry)) || !finite64(float64(rw)) || !finite64(float64(rh)) || !(rw > 0 && rh > 0) {
		return Rect{}
	}
	return Rect{X: rx, Y: ry, W: rw, H: rh}
}

const (
	maxSafeImageCoord    float64 = 0x1p31
	minSafeImageSize     float32 = 0x1p-24
	maxSafeImageAffine   float32 = 1e4
	minSafeImageDetRatio float64 = 0x1p-21
)

// ImageRectSafe reports whether axis-aligned bounds b lie within the bidirectional
// safe numeric box for 32-bit WGSL vs_image/fs_image evaluation.
func ImageRectSafe(b Rect) bool {
	bx, by, bw, bh := float64(b.X), float64(b.Y), float64(b.W), float64(b.H)
	if !finite64(bx) || !finite64(by) || !finite64(bw) || !finite64(bh) {
		return false
	}
	if !(b.W >= minSafeImageSize && bw <= maxSafeImageCoord && b.H >= minSafeImageSize && bh <= maxSafeImageCoord) {
		return false
	}
	return math.Abs(bx) <= maxSafeImageCoord && math.Abs(by) <= maxSafeImageCoord &&
		math.Abs(bx+bw) <= maxSafeImageCoord && math.Abs(by+bh) <= maxSafeImageCoord
}

// ImageAffineSafe reports whether b under 2D affine matrix m satisfies the
// bidirectional coordinate, size, matrix, and relative determinant bounds.
func ImageAffineSafe(b Rect, m [4]float32) bool {
	bx, by, bw, bh := float64(b.X), float64(b.Y), float64(b.W), float64(b.H)
	if !finite64(bx) || !finite64(by) || !finite64(bw) || !finite64(bh) {
		return false
	}
	m0, m1, m2, m3 := float64(m[0]), float64(m[1]), float64(m[2]), float64(m[3])
	if !finite64(m0) || !finite64(m1) || !finite64(m2) || !finite64(m3) {
		return false
	}
	if !(b.W >= minSafeImageSize && bw <= maxSafeImageCoord && b.H >= minSafeImageSize && bh <= maxSafeImageCoord) {
		return false
	}
	if !(abs32(m[0]) <= maxSafeImageAffine && abs32(m[1]) <= maxSafeImageAffine &&
		abs32(m[2]) <= maxSafeImageAffine && abs32(m[3]) <= maxSafeImageAffine) {
		return false
	}
	x10, y10 := bx+m0*bw, by+m2*bw
	x01, y01 := bx+m1*bh, by+m3*bh
	x11, y11 := bx+m0*bw+m1*bh, by+m2*bw+m3*bh
	if math.Abs(bx) > maxSafeImageCoord || math.Abs(by) > maxSafeImageCoord ||
		math.Abs(x10) > maxSafeImageCoord || math.Abs(y10) > maxSafeImageCoord ||
		math.Abs(x01) > maxSafeImageCoord || math.Abs(y01) > maxSafeImageCoord ||
		math.Abs(x11) > maxSafeImageCoord || math.Abs(y11) > maxSafeImageCoord {
		return false
	}
	p := m0 * m3
	q := m1 * m2
	det := p - q
	scale := max(1.0, math.Abs(p), math.Abs(q))
	return math.Abs(det) >= minSafeImageDetRatio*scale
}

func abs32(v float32) float32 {
	if v < 0 {
		return -v
	}
	return v
}

func finite64(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) }
func finite32(v float32) bool { return finite64(float64(v)) }

// MaskSize is the largest side of a Mask in pixels.
const MaskSize = 64

// Mask draws a coverage mask in Color, one mask pixel per target pixel:
// mask pixel (0, 0) lands on the pixel at (X, Y) rounded to whole pixels.
// Canvas paths draw solid fills and strokes as masks of up to MaskSize
// pixels a side.
type Mask struct {
	X, Y float32
	// Src holds the coverage, at most MaskSize pixels a side, and gives the
	// mask its size; AddMask skips masks without it. The renderer reads its
	// pixels only when Key is not cached.
	Src *image.Alpha
	// Key identifies the coverage in Src: two masks with the same Key have
	// the same pixels.
	Key uint64
	// Color is straight alpha; coverage multiplies Color.A.
	Color Color
}

// GradMask draws a coverage mask filled with a 2-stop linear gradient in
// premultiplied RGBA space, one mask pixel per target pixel: mask pixel (0, 0)
// lands on the pixel at (X, Y) rounded to whole pixels. T0 is the normalized
// gradient parameter at (X, Y), and (GX, GY) are its per-pixel steps.
type GradMask struct {
	X, Y float32
	// Src holds the coverage, at most MaskSize pixels a side, and gives the
	// mask its size; AddGradMask skips masks without it. The renderer reads
	// its pixels only when Key is not cached.
	Src *image.Alpha
	// Key identifies the coverage in Src, sharing cache space with Mask.
	Key uint64
	// T0, GX, GY define t(lx, ly) = T0 + lx*GX + ly*GY in tile-local pixels.
	T0, GX, GY float32
	// Opacity is straight alpha in [0, 1].
	Opacity float32
	// C0 and C1 are premultiplied RGBA endpoints (R, G, B multiplied by A).
	// ExtendedLinearSRGB targets accept Extended sRGB endpoints without
	// clamping RGB to alpha, preserving negative and HDR premultiplied color.
	C0, C1 Color
}

// GlyphKey identifies one rasterized glyph image. Face values are assigned by
// the text package and are stable for the lifetime of its FontSystem.
type GlyphKey struct {
	Face  uint32
	Glyph uint32
	// Size is the font size in physical pixels per em. Renderers quantize it
	// with SnapGlyphSize when indexing glyph caches.
	Size float32
	// SubX is the horizontal subpixel phase, 0..SubpixelPhases-1: the glyph
	// is rasterized with its pen SubX/SubpixelPhases px right of a whole
	// pixel. The renderer derives it from Glyph.X with SnapGlyphX (or fixes
	// it to 0 with SnapGlyphWholeX when the rasterizer implements
	// GlyphSubpixelPhaser and reports false for Face) and ignores the value
	// in Glyph.Key, so producers leave it 0.
	SubX uint8
	// Tone is the foreground luminance bucket (0..3) derived from Glyph.Color
	// when the rasterizer implements GlyphToneBucketizer and reports true;
	// producers leave it 0.
	Tone uint8
}

// SubpixelPhases is the number of horizontal glyph positions per pixel that
// get their own rasterization (GlyphKey.SubX).
const SubpixelPhases = 4

// glyphSizeStep is the 1/64 px quantization grid (matching 26.6 fixed-point
// font scaling) used by SnapGlyphSize.
const glyphSizeStep = 64

// SnapGlyphX quantizes a horizontal pen position to the nearest
// 1/SubpixelPhases px and splits it into a whole pixel and a phase, so the
// glyph is drawn at whole + sub/SubpixelPhases. Whole positions map to
// themselves with phase 0. Vertical positions are not split: renderers snap
// baselines to whole pixels.
func SnapGlyphX(x float32) (whole float32, sub uint8) {
	q := math.Floor(float64(x)*SubpixelPhases + 0.5)
	w := math.Floor(q / SubpixelPhases)
	s := q - w*SubpixelPhases
	if !(s > 0 && s < SubpixelPhases) { // phase 0, or NaN/Inf input
		return float32(w), 0
	}
	return float32(w), uint8(s)
}

// SnapGlyphWholeX snaps a horizontal pen position to the nearest whole pixel
// using floor(x + 0.5), which is translation-invariant over all finite reals
// with zero leftward bias (error x - snapped in [-0.5, +0.5)). Non-finite
// inputs (NaN, ±Inf) are returned unchanged for downstream renderer guards.
func SnapGlyphWholeX(x float32) float32 {
	f := float64(x)
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return x
	}
	return float32(math.Floor(f + 0.5))
}

// SnapGlyphSize quantizes a physical glyph size in pixels per em to the
// nearest 1/64 px, matching the text shaper's 26.6 precision so 1-ULP
// round-trip drift collapses to a single glyph cache key. Non-positive, NaN,
// and infinite inputs return 0; finite inputs >= 1<<24 are already exact
// integers in float32 and are returned unchanged.
func SnapGlyphSize(size float32) float32 {
	if !(size > 0) || math.IsInf(float64(size), 0) {
		return 0
	}
	if size >= 1<<24 {
		return size
	}
	return float32(math.Round(float64(size)*glyphSizeStep) / glyphSizeStep)
}

// Glyph places one glyph with its baseline origin at (X, Y).
type Glyph struct {
	Key   GlyphKey
	X, Y  float32
	Color Color
}

// GlyphRasterizer produces coverage masks for glyph keys. The mask is
// rendered with the pen at (key.SubX/SubpixelPhases, 0) relative to a
// whole-pixel origin; for a glyph whose X snaps to (whole, key.SubX) with
// SnapGlyphX (or (SnapGlyphWholeX(X), 0) when GlyphSubpixelPhaser reports
// false), mask pixel (0, 0) is drawn at (whole+offsetX,
// round(glyph.Y)+offsetY). ok is false for glyphs without ink (spaces); such
// glyphs are skipped.
type GlyphRasterizer interface {
	RasterizeGlyph(key GlyphKey) (mask *image.Alpha, offsetX, offsetY int, ok bool)
}

// GlyphSubpixelPhaser is optionally implemented by GlyphRasterizer values
// that report whether a face varies its rasterized coverage mask with
// GlyphKey.SubX. Rasterizers that do not implement it default to true for all
// faces. When GlyphSubpixelPhases returns false for a face, renderers snap
// Glyph.X with SnapGlyphWholeX and index caches with SubX = 0.
type GlyphSubpixelPhaser interface {
	GlyphSubpixelPhases(face uint32) bool
}

// GlyphToneBucketizer is optionally implemented by GlyphRasterizer values
// that apply foreground-luminance-aware pre-blending to linear coverage masks
// for specific faces.
type GlyphToneBucketizer interface {
	GlyphToneBuckets(face uint32) bool
}

// CmdKind identifies an entry of the ordered command list.
type CmdKind uint8

const (
	// CmdQuads draws Quads[Start:End].
	CmdQuads CmdKind = iota + 1
	// CmdGlyphs draws Glyphs[Start:End].
	CmdGlyphs
	// CmdClip sets the clip to Clips[Start] for following draws.
	CmdClip
	// CmdShadows draws Shadows[Start:End].
	CmdShadows
	// CmdImages draws Images[Start:End].
	CmdImages
	// CmdMasks draws Masks[Start:End].
	CmdMasks
	// CmdGradMasks draws GradMasks[Start:End].
	CmdGradMasks
	// CmdLayer begins layer Layers[Start]: the commands up to the matching
	// CmdLayerEnd draw into it, and it is composited at CmdLayerEnd under
	// the clip selected before the CmdLayer.
	CmdLayer
	// CmdLayerEnd ends the innermost open layer.
	CmdLayerEnd
)

// Cmd is one ordered drawing step.
type Cmd struct {
	Kind       CmdKind
	Start, End int
}

// MaxClipMaskDepth is the number of nested rounded or inset clip masks the
// renderer evaluates in one shader chain. A deeper PushRoundedClip or
// PushInsetClip starts a new chain inside an automatic segment layer (see
// Layer), whose composite applies the enclosing chain.
const MaxClipMaskDepth = 32

// ClipMask is one entry in Scene.ClipMasks forming an ancestor-linked chain of
// rounded or inset clip masks. Parent indexes the enclosing mask in
// Scene.ClipMasks, or -1 at the root of a chain, inside a new layer, or at the
// start of a segment layer.
type ClipMask struct {
	Rect   Rect
	Radii  [4]float32
	Insets [4]float32
	Parent int32
}

// Clip is the clip state selected by a CmdClip command. Rect is the scissor:
// the intersection of every active clip rectangle, rounded or not. MaskIndex
// indexes Scene.ClipMasks for the innermost active rounded or inset clip mask,
// or -1 when no rounded mask applies. A nested PushRoundedClip or PushInsetClip
// chains onto the enclosing mask (up to MaxClipMaskDepth masks, then in a new
// segment layer), and a nested PushClip keeps MaskIndex.
type Clip struct {
	Rect      Rect
	MaskIndex int32
}

// Point is a position in physical pixels.
type Point struct{ X, Y float32 }

// Transform is a uniform scale followed by a translation: it maps p to
// (p.X*Scale+X, p.Y*Scale+Y). Scale must be positive and finite; the zero
// Transform stands for the identity where a Scene takes one.
type Transform struct{ Scale, X, Y float32 }

// Identity is the Transform that moves nothing.
var Identity = Transform{Scale: 1}

// Apply returns where t maps p.
func (t Transform) Apply(p Point) Point { return Point{p.X*t.Scale + t.X, p.Y*t.Scale + t.Y} }

// Rect returns where t maps r.
func (t Transform) Rect(r Rect) Rect {
	return Rect{r.X*t.Scale + t.X, r.Y*t.Scale + t.Y, r.W * t.Scale, r.H * t.Scale}
}

// InverseRect returns the rect that t maps to r.
func (t Transform) InverseRect(r Rect) Rect {
	return Rect{(r.X - t.X) / t.Scale, (r.Y - t.Y) / t.Scale, r.W / t.Scale, r.H / t.Scale}
}

// Translate returns t preceded by a translation by (dx, dy).
func (t Transform) Translate(dx, dy float32) Transform {
	t.X, t.Y = t.X+t.Scale*dx, t.Y+t.Scale*dy
	return t
}

// ScaleAbout returns t preceded by a scale by k about o.
func (t Transform) ScaleAbout(k float32, o Point) Transform {
	return Transform{t.Scale * k, t.X + t.Scale*(1-k)*o.X, t.Y + t.Scale*(1-k)*o.Y}
}

// Valid reports whether t's Scale is positive and its fields finite.
func (t Transform) Valid() bool {
	inf := float32(math.Inf(1))
	return t.Scale > 0 && t.Scale < inf && t.X > -inf && t.X < inf && t.Y > -inf && t.Y < inf
}

// Layer is a group of commands drawn offscreen and composited as one image
// (see PushLayer). Its content is recorded in untransformed scene
// coordinates; compositing scales it by Scale and rotates it clockwise
// (y down) by Rotation radians, both about Origin, and multiplies every
// channel by Opacity. A layer whose Scale is not positive and finite, or
// whose Rotation is not finite, shows nothing. A layer pushed with
// PushTransformedLayer composites by a general plane transform instead (see
// LayerTransform).
type Layer struct {
	// Bounds is where the content is visible, before the transform; the
	// zero Rect leaves it to the clip. PopLayer shrinks it to what the
	// content draws.
	Bounds   Rect
	Opacity  float32
	Scale    float32 // 1 is unscaled
	Rotation float32
	Origin   Point
	// TransformPlusOne is one more than the index in Scene.LayerTransforms
	// of the layer's general plane transform, which then stands for Scale
	// and Rotation (both one and zero); zero means it has none.
	TransformPlusOne uint32
	// segment marks a layer the scene inserted to continue a clip mask chain
	// deeper than MaxClipMaskDepth. It is untransformed and opaque, its bounds
	// are the clip that opened it and do not shrink to the content, and
	// CopyFrom applies its alpha to the content instead of to the layer. One
	// closed without content stays, with empty bounds, so that marks taken
	// inside it stay valid as they do below MaxClipMaskDepth.
	segment bool
}

// Transformed reports whether compositing l moves its pixels.
func (l Layer) Transformed() bool { return l.TransformPlusOne != 0 || l.Scale != 1 || l.Rotation != 0 }

// IsClipSegment reports whether l is an automatic clip-mask segment layer.
func (l Layer) IsClipSegment() bool { return l.segment }

// Map returns where compositing l by its Scale and Rotation draws content
// point p. It ignores a general plane transform (see LayerTransform.Map).
func (l Layer) Map(p Point) Point {
	sin, cos := math.Sincos(float64(l.Rotation))
	x, y := float64(p.X-l.Origin.X)*float64(l.Scale), float64(p.Y-l.Origin.Y)*float64(l.Scale)
	return Point{l.Origin.X + float32(x*cos-y*sin), l.Origin.Y + float32(x*sin+y*cos)}
}

// visible bounds the content sampled when compositing l inside r, in
// content coordinates. lt is l's general plane transform, or nil.
func (l Layer) visible(lt *LayerTransform, r Rect) Rect {
	if lt != nil {
		return lt.visible(l.Origin, l.Bounds, r)
	}
	if !l.Transformed() {
		return r
	}
	if r.Empty() || !l.invertible() {
		return Rect{}
	}
	inv := Layer{Scale: float32(1 / float64(l.Scale)), Rotation: -l.Rotation, Origin: l.Origin}
	x0, y0 := float32(math.Inf(1)), float32(math.Inf(1))
	x1, y1 := float32(math.Inf(-1)), float32(math.Inf(-1))
	for _, c := range [4]Point{{r.X, r.Y}, {r.X + r.W, r.Y}, {r.X, r.Y + r.H}, {r.X + r.W, r.Y + r.H}} {
		p := inv.Map(c)
		if !finite32(p.X) || !finite32(p.Y) {
			return Rect{}
		}
		x0, y0, x1, y1 = min(x0, p.X), min(y0, p.Y), max(x1, p.X), max(y1, p.Y)
	}
	// Linear filtering needs the neighboring texels drawn in full. Grow
	// in source units and round out before pushLayer intersects Bounds.
	x0, y0 = float32(math.Floor(float64(x0)-1)), float32(math.Floor(float64(y0)-1))
	x1, y1 = float32(math.Ceil(float64(x1)+1)), float32(math.Ceil(float64(y1)+1))
	w, h := x1-x0, y1-y0
	if !finite32(x0) || !finite32(y0) || !finite32(w) || !finite32(h) {
		return Rect{}
	}
	return Rect{x0, y0, w, h}
}

// invertible reports whether l's Scale is positive and finite and its
// Rotation finite.
func (l Layer) invertible() bool {
	s, r := float64(l.Scale), float64(l.Rotation)
	return s > 0 && !math.IsInf(s, 0) && !math.IsNaN(r) && !math.IsInf(r, 0)
}

// composited returns the bounding box of where compositing l draws (empty
// if it draws nothing). lt is l's general plane transform, or nil; the
// renderer draws such a layer's bounds grown by a pixel, which it bounds.
func (l Layer) composited(lt *LayerTransform) Rect {
	if !(l.Opacity > 0) || !l.invertible() {
		return Rect{}
	}
	if lt != nil {
		if lt.Hidden() || l.Bounds.Empty() {
			return Rect{}
		}
		return lt.ProjectRect(l.Origin, l.Bounds.Inset(-1))
	}
	b := l.Bounds
	if b.Empty() {
		return Rect{}
	}
	if !l.Transformed() {
		if !rectFinite(b) {
			return Rect{}
		}
		return b
	}
	x0, y0 := float32(math.Inf(1)), float32(math.Inf(1))
	x1, y1 := float32(math.Inf(-1)), float32(math.Inf(-1))
	for _, c := range [4]Point{{b.X, b.Y}, {b.X + b.W, b.Y}, {b.X, b.Y + b.H}, {b.X + b.W, b.Y + b.H}} {
		p := l.Map(c)
		if !finite32(p.X) || !finite32(p.Y) {
			return Rect{}
		}
		x0, y0, x1, y1 = min(x0, p.X), min(y0, p.Y), max(x1, p.X), max(y1, p.Y)
	}
	w, h := x1-x0, y1-y0
	if !finite32(w) || !finite32(h) {
		return Rect{}
	}
	return Rect{x0, y0, w, h}
}

// drawnExtent bounds what the commands from index i on draw: each
// primitive and nested layer within its clip, grown by a pixel for
// anti-aliasing and filtering. A glyph is taken to reach two font sizes
// from its origin, as far as the ui culls glyphs. It returns the zero Rect
// when nothing shows.
func (s *Scene) drawnExtent(i int) Rect {
	inf := float32(math.Inf(1))
	x0, y0, x1, y1 := inf, inf, -inf, -inf
	var clip Rect
	add := func(r Rect) {
		if r = r.Intersect(clip); !r.Empty() {
			x0, y0, x1, y1 = min(x0, r.X), min(y0, r.Y), max(x1, r.X+r.W), max(y1, r.Y+r.H)
		}
	}
	for ; i < len(s.Cmds); i++ {
		c := s.Cmds[i]
		switch c.Kind {
		case CmdClip:
			clip = s.Clips[c.Start].Rect
		case CmdQuads:
			for _, q := range s.Quads[c.Start:c.End] {
				add(q.Bounds)
			}
		case CmdGlyphs:
			for _, g := range s.Glyphs[c.Start:c.End] {
				m := 2 * g.Key.Size
				add(Rect{g.X - m, g.Y - m, 2 * m, 2 * m})
			}
		case CmdShadows:
			for _, sh := range s.Shadows[c.Start:c.End] {
				add(sh.Extent())
			}
		case CmdImages:
			for _, img := range s.Images[c.Start:c.End] {
				add(img.Extent())
			}
		case CmdMasks:
			for _, m := range s.Masks[c.Start:c.End] {
				if m.Src == nil {
					continue
				}
				add(Rect{m.X, m.Y, float32(m.Src.Rect.Dx()), float32(m.Src.Rect.Dy())})
			}
		case CmdGradMasks:
			for _, m := range s.GradMasks[c.Start:c.End] {
				if m.Src == nil {
					continue
				}
				add(Rect{m.X, m.Y, float32(m.Src.Rect.Dx()), float32(m.Src.Rect.Dy())})
			}
		case CmdLayer:
			add(s.Layers[c.Start].composited(s.layerTransform(c.Start)))
			for depth := 1; depth > 0; {
				i++
				switch s.Cmds[i].Kind {
				case CmdLayer:
					depth++
				case CmdLayerEnd:
					depth--
				}
			}
		}
	}
	if x0 > x1 {
		return Rect{}
	}
	return Rect{x0 - 1, y0 - 1, x1 - x0 + 2, y1 - y0 + 2}
}

// openLayer is a PushLayer waiting for its PopLayer.
type openLayer struct {
	mark     Mark   // before the CmdLayer
	clips    int    // clip stack depth before the layer's clip
	posCount uint64 // Scene.posCount when the layer opened; guards Pos/Mark inside
	// auto is set for the segment layers pushMaskClip opens; they end with
	// the clip that opened them.
	auto bool
}

type borderEdges struct {
	quad   int
	widths [4]float32
}

const maxElidePrimitives = 8

type elidePrimKind uint8

const (
	elideQuad elidePrimKind = iota
	elideImage
	elideMask
	elideGradMask
)

type elidePrim struct {
	kind  elidePrimKind
	index int
	box   Rect
}

// Scene is an ordered display list. Consecutive primitives of the same kind
// under the same clip are merged into one command, which is the batching
// unit for the renderer.
type Scene struct {
	Width, Height int // target size in physical pixels
	Clear         Color
	Quads         []Quad
	// borderEdges lists the quads with nonuniform borders in draw order.
	borderEdges []borderEdges
	Glyphs      []Glyph
	Shadows     []Shadow
	Images      []Image
	Masks       []Mask
	GradMasks   []GradMask
	Clips       []Clip
	ClipMasks   []ClipMask
	Layers      []Layer
	// LayerTransforms holds the general plane transforms of the layers
	// that have one (see Layer.TransformPlusOne), in push order.
	LayerTransforms []LayerTransform
	Cmds            []Cmd

	clipStack  []Clip
	layerStack []openLayer
	// Parallel to Layers. A position knows how many layers have started,
	// so only the last one's ancestry can enclose it.
	layerRanges []layerRange
	// mark is what positions and outstanding marks need: setClip does not
	// rewrite the clip entry the last one ends on, and pops of stack entries
	// the last mark saw are logged in clipUndo and layerUndo for Rewind.
	// Without marks nothing is logged.
	mark                      markState
	markSeq                   uint64
	activeMarkID              uint64
	extractedOuterMaskPlusOne uint32
	unbounded                 bool
	clipUndo                  []clipUndoEntry
	layerUndo                 []layerUndoEntry
	copyMaskMap               []copyMaskSlot
	copyEpoch                 uint32
	hasRedact                 bool // at least one retained quad has Quad.Redact == true
	hasPrivateCmds            bool // at least one retained command carries cmdPrivateContent or cmdPrivateMask
	hasHostPrivate            bool // at least one retained CmdImages carries cmdHostPrivate
	posCount                  uint64
	privateDepth              int
	cmdPrivacy                []cmdPrivacy
	// xf maps primitives, clips and layers as they are added (see
	// SetTransform); a zero Scale stands for the identity, so that the zero
	// Scene is untransformed.
	xf Transform
}

// clipUndoEntry is a clip popped from clipStack[at].
type clipUndoEntry struct {
	clip Clip
	at   int
}

type layerRange struct {
	parent int // enclosing layer index, -1 at the top level
	end    int // CmdLayerEnd index, zero while open
}

func (s *Scene) startLayer(l Layer) {
	parent := -1
	if n := len(s.layerStack); n > 0 {
		parent = s.layerStack[n-1].mark.pos.layers
	}
	s.layerRanges = append(s.layerRanges, layerRange{parent: parent})
	s.Layers = append(s.Layers, l)
}

// layerUndoEntry is a layer popped from layerStack[at] with its bounds
// before PopLayer shrank them.
type layerUndoEntry struct {
	layer  openLayer
	bounds Rect
	at     int
}

type copyMaskSlot struct {
	epoch  uint32
	dstIdx int32
	base   int32
}

// Clone copies a display list and its drawing state. Image and mask pixels
// are immutable content and stay shared. It is used by the frame verifier to
// replay application Canvas output without invoking application code twice.
func (s *Scene) Clone() *Scene {
	c := *s
	c.Quads = slices.Clone(s.Quads)
	c.borderEdges = slices.Clone(s.borderEdges)
	c.Glyphs = slices.Clone(s.Glyphs)
	c.Shadows = slices.Clone(s.Shadows)
	c.Images = slices.Clone(s.Images)
	c.Masks = slices.Clone(s.Masks)
	c.GradMasks = slices.Clone(s.GradMasks)
	c.Clips = slices.Clone(s.Clips)
	c.ClipMasks = slices.Clone(s.ClipMasks)
	c.Layers = slices.Clone(s.Layers)
	c.LayerTransforms = slices.Clone(s.LayerTransforms)
	c.Cmds = slices.Clone(s.Cmds)
	c.cmdPrivacy = slices.Clone(s.cmdPrivacy)
	c.clipStack = slices.Clone(s.clipStack)
	c.layerStack = slices.Clone(s.layerStack)
	c.layerRanges = slices.Clone(s.layerRanges)
	c.clipUndo = slices.Clone(s.clipUndo)
	c.layerUndo = slices.Clone(s.layerUndo)
	c.copyMaskMap = slices.Clone(s.copyMaskMap)
	return &c
}

// Reset clears the scene for reuse, keeping allocated storage.
func (s *Scene) Reset(width, height int, clearColor Color) {
	s.Width, s.Height, s.Clear = width, height, clearColor
	// Drop pixel references held by the reused storage.
	clear(s.Images)
	clear(s.Masks)
	clear(s.GradMasks)
	s.borderEdges = s.borderEdges[:0]
	s.Quads, s.Glyphs, s.Shadows, s.Images, s.Masks, s.GradMasks = s.Quads[:0], s.Glyphs[:0], s.Shadows[:0], s.Images[:0], s.Masks[:0], s.GradMasks[:0]
	s.Clips, s.ClipMasks, s.Layers = s.Clips[:0], s.ClipMasks[:0], s.Layers[:0]
	s.truncateCmds(0)
	s.LayerTransforms = s.LayerTransforms[:0]
	s.layerRanges = s.layerRanges[:0]
	s.clipStack, s.layerStack, s.clipUndo, s.layerUndo = s.clipStack[:0], s.layerStack[:0], s.clipUndo[:0], s.layerUndo[:0]
	s.mark = markState{}
	s.activeMarkID = 0
	s.extractedOuterMaskPlusOne = 0
	s.unbounded = false
	s.copyMaskMap = s.copyMaskMap[:0]
	s.copyEpoch = 0
	s.hasRedact = false
	s.hasPrivateCmds = false
	s.hasHostPrivate = false
	s.privateDepth = 0
	s.posCount = 0
	s.xf = Transform{}
}

// SetTransform maps everything added afterwards, primitives, pushed clips
// and layers alike, by t until it is set again. Callers paint a subtree at
// its layout position and size, and the scene moves and scales it
// (animated offsets, scale effects). Lengths scale with positions: quad
// borders and corner radii, glyph sizes, shadow blurs and spreads, clip
// radii. Masks only move, since a mask pixel is a target pixel: callers
// rasterize them at the scale. Culling happens after the transform.
// Identity is stored as the zero Transform, so that a scene whose
// transform was set and restored equals one where it never was; a zero
// Scale stands for 1, as Transform reports it. So xf is transformed exactly
// when its Scale is not zero, which is cheaper to test than the struct.
func (s *Scene) SetTransform(t Transform) {
	if t.Scale == 0 {
		t.Scale = 1
	}
	if t == Identity {
		t = Transform{}
	}
	s.xf = t
}

// Transform returns the transform set by SetTransform (Identity for the
// zero Transform).
func (s *Scene) Transform() Transform {
	if s.xf.Scale == 0 {
		return Identity
	}
	return s.xf
}

// CurrentClip returns the effective clip rectangle (the scissor; an active
// rounded clip masks its corners further), in the coordinates of the
// current transform: what is added there is visible inside it.
func (s *Scene) CurrentClip() Rect {
	r := s.current().Rect
	if s.xf.Scale != 0 {
		r = s.xf.InverseRect(r)
	}
	return r
}

func (s *Scene) current() Clip {
	if n := len(s.clipStack); n > 0 {
		return s.clipStack[n-1]
	}
	return Clip{Rect: Rect{W: float32(s.Width), H: float32(s.Height)}, MaskIndex: -1}
}

// maskDepth counts the masks of masks' chain ending at idx, stopping at
// MaxClipMaskDepth+1, at indexes outside [start, end), or on a non-decreasing parent link.
func maskDepth(masks []ClipMask, idx int32, start, end int) int {
	d := 0
	for idx >= 0 && int(idx) >= start && int(idx) < end && d <= MaxClipMaskDepth {
		d++
		next := masks[idx].Parent
		if next >= idx {
			break
		}
		idx = next
	}
	return d
}

// ActiveMaskDepth reports the depth of active rounded clip masks in s.
func (s *Scene) ActiveMaskDepth() int {
	return maskDepth(s.ClipMasks, s.current().MaskIndex, 0, len(s.ClipMasks))
}

func (s *Scene) clippedOut(r Rect) bool {
	if s.unbounded {
		return false
	}
	return r.Intersect(s.current().Rect).Empty()
}

// AddQuad appends a quad, skipping quads that are fully clipped out.
func (s *Scene) AddQuad(q Quad) { s.addQuadWithPrivacy(q, s.currentContentPrivacy()) }

func (s *Scene) addQuadWithPrivacy(q Quad, priv cmdPrivacy) {
	// On the identity transform path (s.xf.Scale == 0), Radii pass through as-is;
	// the renderer's NormalizeRadii is the authoritative sanitization boundary.
	if t := s.xf; t.Scale != 0 {
		q.Bounds, q.BorderWidth, q.Radii = t.Rect(q.Bounds), q.BorderWidth*t.Scale, ScaleRadii(q.Radii, t.Scale)
	}
	if s.clippedOut(q.Bounds) {
		return
	}
	s.Quads = append(s.Quads, q)
	// Range copies (including exit ghosts) also append through addQuadWithPrivacy.
	s.hasRedact = s.hasRedact || q.Redact
	s.extendRangeWithPrivacy(CmdQuads, len(s.Quads)-1, len(s.Quads), priv)
}

// AddBorderQuad appends a quad with distinct inside border widths.
func (s *Scene) AddBorderQuad(q Quad, widths [4]float32) {
	s.addBorderQuadWithPrivacy(q, widths, s.currentContentPrivacy())
}

func (s *Scene) addBorderQuadWithPrivacy(q Quad, widths [4]float32, priv cmdPrivacy) {
	i := len(s.Quads)
	s.addQuadWithPrivacy(q, priv)
	if i == len(s.Quads) {
		return
	}
	if k := s.xf.Scale; k != 0 {
		for j := range widths {
			widths[j] *= k
		}
	}
	s.borderEdges = append(s.borderEdges, borderEdges{quad: i, widths: widths})
}

// BorderWidths returns the four widths when quad i has a nonuniform border.
func (s *Scene) BorderWidths(i int) ([4]float32, bool) {
	if len(s.borderEdges) != 0 {
		index, ok := slices.BinarySearchFunc(s.borderEdges, i, func(b borderEdges, i int) int { return b.quad - i })
		if ok {
			return s.borderEdges[index].widths, true
		}
	}
	return [4]float32{}, false
}

// AddGlyph appends a glyph.
func (s *Scene) AddGlyph(g Glyph) { s.addGlyphWithPrivacy(g, s.currentContentPrivacy()) }

func (s *Scene) addGlyphWithPrivacy(g Glyph, priv cmdPrivacy) {
	var one [1]Glyph
	one[0] = g
	s.addGlyphsWithPrivacy(one[:], priv)
}

// GlyphBuffer returns an empty slice with the spare capacity of Glyphs,
// growing Glyphs first, as appending a glyph would, when it has none. The
// slice is meant to be appended to within its capacity and passed to an
// immediately succeeding AddGlyphs, which then adds the glyphs in place; it
// is valid only until the next glyph is added. Text adds a line's glyphs
// this way: a call per glyph costs more than the glyph.
func (s *Scene) GlyphBuffer() []Glyph {
	if n := len(s.Glyphs); n == cap(s.Glyphs) {
		s.Glyphs = append(s.Glyphs, Glyph{})[:n]
	}
	return s.Glyphs[len(s.Glyphs):len(s.Glyphs)]
}

// GlyphBufferN returns an empty slice with spare capacity in Glyphs for at
// least n glyphs, growing Glyphs once if needed so a text line is emitted as
// a single AddGlyphs run even on a cold Scene.
func (s *Scene) GlyphBufferN(n int) []Glyph {
	cur := len(s.Glyphs)
	if cap(s.Glyphs)-cur < n {
		grown := make([]Glyph, cur, max(cur+n, cap(s.Glyphs)*2))
		copy(grown, s.Glyphs)
		s.Glyphs = grown
	}
	return s.Glyphs[cur:cur]
}

// AddGlyphs appends glyphs.
func (s *Scene) AddGlyphs(gs []Glyph) { s.addGlyphsWithPrivacy(gs, s.currentContentPrivacy()) }

func (s *Scene) addGlyphsWithPrivacy(gs []Glyph, priv cmdPrivacy) {
	if len(gs) == 0 {
		return
	}
	start := len(s.Glyphs)
	if spare := s.Glyphs[start:cap(s.Glyphs)]; len(spare) >= len(gs) && &spare[0] == &gs[0] {
		s.Glyphs = s.Glyphs[:start+len(gs)] // filled in place (GlyphBuffer)
	} else {
		s.Glyphs = append(s.Glyphs, gs...)
	}
	if t := s.xf; t.Scale != 0 {
		for i := start; i < len(s.Glyphs); i++ {
			p := &s.Glyphs[i]
			p.Key.Size *= t.Scale
			p.X, p.Y = p.X*t.Scale+t.X, p.Y*t.Scale+t.Y
		}
	}
	s.extendRangeWithPrivacy(CmdGlyphs, start, len(s.Glyphs), priv)
}

// AddShadow appends a shadow, skipping shadows whose spread shape is empty or
// whose blurred extent is fully clipped out.
func (s *Scene) AddShadow(sh Shadow) { s.addShadowWithPrivacy(sh, s.currentContentPrivacy()) }

func (s *Scene) addShadowWithPrivacy(sh Shadow, priv cmdPrivacy) {
	// On the identity transform path (s.xf.Scale == 0), Radii pass through as-is;
	// the renderer's NormalizeRadii is the authoritative sanitization boundary.
	if t := s.xf; t.Scale != 0 {
		sh.Bounds, sh.Radii = t.Rect(sh.Bounds), ScaleRadii(sh.Radii, t.Scale)
		sh.Blur, sh.Spread = sh.Blur*t.Scale, sh.Spread*t.Scale
	}
	if sh.Bounds.Inset(-sh.Spread).Empty() || s.clippedOut(sh.Extent()) {
		return
	}
	s.Shadows = append(s.Shadows, sh)
	s.extendRangeWithPrivacy(CmdShadows, len(s.Shadows)-1, len(s.Shadows), priv)
}

// AddImage appends an image, skipping invisible, degenerate, or fully clipped images.
func (s *Scene) AddImage(img Image) { s.addImageWithPrivacy(img, s.currentContentPrivacy()) }

func (s *Scene) addImageWithPrivacy(img Image, priv cmdPrivacy) {
	// On the identity transform path (s.xf.Scale == 0), Radii pass through as-is;
	// the renderer's NormalizeRadii is the authoritative sanitization boundary.
	if t := s.xf; t.Scale != 0 {
		img.Bounds, img.Radii = t.Rect(img.Bounds), ScaleRadii(img.Radii, t.Scale)
	}
	if !(img.Opacity > 0) || s.clippedOut(img.Extent()) {
		return
	}
	if img.HostPrivate {
		priv |= cmdHostPrivate
	}
	s.Images = append(s.Images, img)
	s.extendRangeWithPrivacy(CmdImages, len(s.Images)-1, len(s.Images), priv)
}

// AddMask appends a mask, skipping invisible, empty or fully clipped masks.
// The transform moves it without scaling its pixels.
func (s *Scene) AddMask(m Mask) { s.addMaskWithPrivacy(m, s.currentContentPrivacy()) }

func (s *Scene) addMaskWithPrivacy(m Mask, priv cmdPrivacy) {
	t := s.Transform()
	m.X, m.Y = m.X*t.Scale+t.X, m.Y*t.Scale+t.Y
	if !(m.Color.A > 0) || m.Src == nil {
		return
	}
	w, h := m.Src.Rect.Dx(), m.Src.Rect.Dy()
	if w <= 0 || h <= 0 || s.clippedOut(Rect{m.X, m.Y, float32(w), float32(h)}) {
		return
	}
	s.Masks = append(s.Masks, m)
	s.extendRangeWithPrivacy(CmdMasks, len(s.Masks)-1, len(s.Masks), priv)
}

// AddGradMask appends a linear-gradient mask, skipping invisible, empty,
// non-finite, or fully clipped masks. The transform moves it without scaling
// its pixels or altering its tile-local gradient parameters.
func (s *Scene) AddGradMask(m GradMask) { s.addGradMaskWithPrivacy(m, s.currentContentPrivacy()) }

func (s *Scene) addGradMaskWithPrivacy(m GradMask, priv cmdPrivacy) {
	t := s.Transform()
	m.X, m.Y = m.X*t.Scale+t.X, m.Y*t.Scale+t.Y
	if !(m.Opacity > 0) || m.Src == nil {
		return
	}
	if !(m.C0.A > 0 || m.C1.A > 0) {
		return
	}
	if !finite32(m.X) || !finite32(m.Y) ||
		!finite32(m.T0) || !finite32(m.GX) || !finite32(m.GY) || !finite32(m.Opacity) ||
		!finite32(m.C0.R) || !finite32(m.C0.G) || !finite32(m.C0.B) || !finite32(m.C0.A) ||
		!finite32(m.C1.R) || !finite32(m.C1.G) || !finite32(m.C1.B) || !finite32(m.C1.A) {
		return
	}
	w, h := m.Src.Rect.Dx(), m.Src.Rect.Dy()
	if w <= 0 || h <= 0 || s.clippedOut(Rect{m.X, m.Y, float32(w), float32(h)}) {
		return
	}
	s.GradMasks = append(s.GradMasks, m)
	s.extendRangeWithPrivacy(CmdGradMasks, len(s.GradMasks)-1, len(s.GradMasks), priv)
}

// PushClip intersects the current clip with r until the matching PopClip.
// An active rounded clip stays in effect.
func (s *Scene) PushClip(r Rect) {
	c := s.current()
	c.Rect = s.Transform().Rect(r).Intersect(c.Rect)
	s.push(c)
}

// PushRoundedClip intersects the current clip with r and masks drawing to r
// with corners of the given radii (top-left, top-right, bottom-right,
// bottom-left), anti-aliased, until the matching PopClip. Nested rounded clips
// chain onto enclosing rounded masks; past MaxClipMaskDepth the chain goes on
// in a segment layer bounded by the new clip rectangle. Non-positive radii on
// all four corners behave like PushClip.
func (s *Scene) PushRoundedClip(r Rect, radii [4]float32) {
	radii, ok := sanitizePositiveRadii(radii)
	if !ok {
		s.PushClip(r)
		return
	}
	if t := s.xf; t.Scale != 0 {
		r, radii = t.Rect(r), ScaleRadii(radii, t.Scale)
		if radii, ok = sanitizePositiveRadii(radii); !ok {
			s.push(Clip{Rect: r.Intersect(s.current().Rect), MaskIndex: s.current().MaskIndex})
			return
		}
	}
	s.pushMaskClip(r.Intersect(s.current().Rect), r, radii, [4]float32{})
}

// PushInsetClip clips to the inner contour of a rounded border box. Each
// corner's two inner radii subtract the insets on their respective axes.
func (s *Scene) PushInsetClip(inner Rect, radii [4]float32, widths [4]float32) {
	radii, ok := sanitizePositiveRadii(radii)
	if !ok {
		s.PushClip(inner)
		return
	}
	for i, w := range widths {
		if !(w > 0) {
			widths[i] = 0
		}
	}
	outer := Rect{inner.X - widths[3], inner.Y - widths[0], inner.W + widths[3] + widths[1], inner.H + widths[0] + widths[2]}
	if t := s.xf; t.Scale != 0 {
		for i := range widths {
			widths[i] *= t.Scale
		}
		inner, outer, radii = t.Rect(inner), t.Rect(outer), ScaleRadii(radii, t.Scale)
		if radii, ok = sanitizePositiveRadii(radii); !ok {
			s.push(Clip{Rect: inner.Intersect(s.current().Rect), MaskIndex: s.current().MaskIndex})
			return
		}
	}
	s.pushMaskClip(inner.Intersect(s.current().Rect), outer, radii, widths)
}

func (s *Scene) pushMaskClip(scissor, round Rect, radii, insets [4]float32) {
	cur := s.current()
	if maskDepth(s.ClipMasks, cur.MaskIndex, 0, len(s.ClipMasks)) >= MaxClipMaskDepth {
		// Everything inside is clipped to scissor anyway, so the segment
		// layer covers it without estimating what the content draws.
		s.pushSegment(scissor, true)
		cur = Clip{Rect: scissor, MaskIndex: -1}
	}
	maskIdx := int32(len(s.ClipMasks))
	s.ClipMasks = append(s.ClipMasks, ClipMask{
		Rect:   round,
		Radii:  radii,
		Insets: insets,
		Parent: cur.MaskIndex,
	})
	s.push(Clip{Rect: scissor, MaskIndex: maskIdx})
}

// PopClip restores the clip that was active before the last PushClip or
// PushRoundedClip, ending the segment layer that clip opened, if any.
func (s *Scene) PopClip() {
	n := len(s.clipStack)
	if n == 0 {
		return
	}
	s.popClip()
	if k := len(s.layerStack); k > 0 && s.layerStack[k-1].auto && len(s.clipStack) == s.layerStack[k-1].clips {
		s.popOneLayer(true)
		return
	}
	s.setClip(s.current())
}

// ClipDepth reports the number of active PushClip and PushRoundedClip calls.
func (s *Scene) ClipDepth() int { return len(s.clipStack) }

// pushSegment opens a segment layer with the given bounds. auto segments end
// with the clip pushed next (PopClip); the others are closed by their caller.
func (s *Scene) pushSegment(bounds Rect, auto bool) {
	m := s.position()
	s.startLayer(Layer{Bounds: bounds, Opacity: 1, Scale: 1, segment: true})
	s.appendCmdWithPrivacy(Cmd{Kind: CmdLayer, Start: m.pos.layers, End: m.pos.layers + 1}, cmdPublic)
	s.layerStack = append(s.layerStack, openLayer{mark: m, clips: len(s.clipStack), auto: auto})
}

// PushLayer begins a layer: what is added until the matching PopLayer is
// drawn offscreen and composited as one image (see Layer) under the clip
// active now, rounded corners included. l.Bounds and l.Origin are mapped
// by the transform like clips (the layer's own scale and rotation commute
// with it), and the bounds shrink to the content that can show
// inside the current clip once composited (the zero Bounds to exactly
// that). Inside the layer the clip is those bounds alone; enclosing clips
// apply when the layer is composited. Layers nest. l.TransformPlusOne is
// ignored: PushTransformedLayer sets it.
func (s *Scene) PushLayer(l Layer) {
	l.TransformPlusOne = 0
	s.pushLayerWithPrivacy(l, nil, s.currentContentPrivacy())
}

// PushTransformedLayer begins a layer like PushLayer that composites by the
// general plane transform t after its own Scale and Rotation, which t takes
// over, and records t in LayerTransforms. t's matrix is in the coordinates
// l.Bounds and l.Origin are given in, and is carried over the current
// transform with them. l.Bounds must not be empty: such a layer, one that
// is Hidden, and one whose Scale or Rotation shows nothing, get empty
// bounds and show nothing.
func (s *Scene) PushTransformedLayer(l Layer, t LayerTransform) {
	if l.Scale != 1 || l.Rotation != 0 {
		if l.invertible() {
			t.fold(l.Scale, l.Rotation)
		} else {
			t.Degenerate = true
		}
		l.Scale, l.Rotation = 1, 0
	}
	if k := s.Transform().Scale; k != 1 {
		t.conjugate(k)
	}
	t.Degenerate = t.Degenerate || !t.finite()
	if l.Bounds.Empty() {
		l.Bounds = Rect{}
	}
	s.pushLayerWithPrivacy(l, &t, s.currentContentPrivacy())
}

// pushLayerWithPrivacy pushes l, with the general plane transform lt in the
// scene's coordinates when it is not nil and explicit privacy tag priv.
func (s *Scene) pushLayerWithPrivacy(l Layer, lt *LayerTransform, priv cmdPrivacy) {
	m, t := s.position(), s.Transform()
	l.Origin = t.Apply(l.Origin)
	switch {
	case s.unbounded:
		if lt != nil {
			s.LayerTransforms = append(s.LayerTransforms, *lt)
			l.TransformPlusOne = uint32(len(s.LayerTransforms))
		}
	case lt != nil:
		if l.Bounds != (Rect{}) {
			l.Bounds = t.Rect(l.Bounds)
			l.Bounds = l.visible(lt, s.current().Rect)
		}
		s.LayerTransforms = append(s.LayerTransforms, *lt)
		l.TransformPlusOne = uint32(len(s.LayerTransforms))
	case l.Bounds == (Rect{}):
		l.Bounds = l.visible(nil, s.current().Rect)
	default:
		l.Bounds = t.Rect(l.Bounds).Intersect(l.visible(nil, s.current().Rect))
	}
	s.startLayer(l)
	s.appendCmdWithPrivacy(Cmd{Kind: CmdLayer, Start: m.pos.layers, End: m.pos.layers + 1}, priv)
	s.layerStack = append(s.layerStack, openLayer{mark: m, clips: len(s.clipStack), posCount: s.posCount})
	s.push(Clip{Rect: l.Bounds, MaskIndex: -1})
}

// PopLayer ends the layer begun by the last PushLayer, dropping clips still
// pushed inside it (and the segment layers deep rounded clips opened in it),
// and restores the clip that was active before it. The
// layer's bounds shrink to what its content draws, so that callers can
// leave them to the clip; they are empty when nothing shows, and the layer
// is not drawn. A layer that received no primitive is removed: the display
// list is as if it had not been pushed. One whose primitives are all
// hidden is kept, so that marks taken inside it stay valid.
func (s *Scene) PopLayer() {
	i := len(s.layerStack) - 1
	for i >= 0 && s.layerStack[i].auto {
		i--
	}
	if i < 0 {
		return
	}
	for len(s.layerStack) > i {
		s.popOneLayer(true)
	}
}

// popOneLayer ends the innermost open layer.
func (s *Scene) popOneLayer(elide bool) {
	n := len(s.layerStack)
	if n == 0 {
		return
	}
	o := s.layerStack[n-1]
	empty := !s.Drawn(o.mark.pos)
	if empty && !o.auto {
		// Like Rewind, this ends the marks taken inside the layer, while
		// preserving the live privateDepth across empty-layer elision.
		s.rewindWithPrivacy(o.mark, false)
		s.mark = o.mark.prev
		return
	}
	if elide && !empty && s.tryElideLayer(o) {
		return
	}
	s.layerStack = s.layerStack[:n-1]
	for len(s.clipStack) > o.clips {
		s.popClip()
	}
	l := &s.Layers[o.mark.pos.layers]
	if n-1 < s.mark.layerDepth {
		s.layerUndo = append(s.layerUndo, layerUndoEntry{layer: o, bounds: l.Bounds, at: n - 1})
		s.mark.layerDepth = n - 1
	}
	switch {
	case empty:
		// An empty segment layer stays, showing nothing, so that marks
		// taken inside it stay valid as below MaxClipMaskDepth.
		l.Bounds = Rect{}
	case !l.segment && !s.unbounded:
		l.Bounds = l.Bounds.Intersect(s.drawnExtent(o.mark.pos.cmds + 1))
	}
	s.layerRanges[o.mark.pos.layers].end = len(s.Cmds)
	s.appendCmdWithPrivacy(Cmd{Kind: CmdLayerEnd, Start: o.mark.pos.layers, End: o.mark.pos.layers + 1}, cmdPublic)
	s.setClip(s.current())
}

func rectFinite(r Rect) bool {
	return finite32(r.X) && finite32(r.Y) && finite32(r.W) && finite32(r.H)
}

// pixelFootprint expands a finite, non-empty rect to the whole-pixel span
// touched by fragment anti-aliasing (0.5 - sdf).
func pixelFootprint(r Rect) Rect {
	if !rectFinite(r) || r.Empty() {
		return r
	}
	x0 := float32(math.Floor(float64(r.X)))
	y0 := float32(math.Floor(float64(r.Y)))
	x1 := float32(math.Ceil(float64(r.X + r.W)))
	y1 := float32(math.Ceil(float64(r.Y + r.H)))
	return Rect{X: x0, Y: y0, W: x1 - x0, H: y1 - y0}
}

func snappedMaskBox(x, y float32, src *image.Alpha, activeClip Rect) Rect {
	// Match renderer whole-pixel rounding so abutting canvas tiles stay
	// disjoint while subpixel-rounded overlaps fall back to a layer.
	rx := float32(math.Floor(float64(x) + 0.5))
	ry := float32(math.Floor(float64(y) + 0.5))
	return (Rect{rx, ry, float32(src.Rect.Dx()), float32(src.Rect.Dy())}).Intersect(activeClip)
}

func (s *Scene) collectElidePrimitives(o openLayer, bounds Rect, prims *[maxElidePrimitives]elidePrim) (int, bool) {
	nPrims := 0
	addPrim := func(kind elidePrimKind, index int, box Rect) bool {
		if !rectFinite(box) || nPrims >= maxElidePrimitives {
			return false
		}
		if !box.Empty() {
			for i := range nPrims {
				if p := prims[i].box; !p.Empty() && !box.Intersect(p).Empty() {
					return false
				}
			}
		}
		prims[nPrims] = elidePrim{kind: kind, index: index, box: box}
		nPrims++
		return true
	}
	openStart := s.Cmds[o.mark.pos.cmds+1].Start
	activeClip := s.Clips[openStart].Rect.Intersect(bounds)
	for _, c := range s.Cmds[o.mark.pos.cmds+2:] {
		switch c.Kind {
		case CmdClip:
			if c.End != c.Start+1 || c.Start < openStart || c.Start >= len(s.Clips) {
				return 0, false
			}
			cl := s.Clips[c.Start]
			if cl.MaskIndex != -1 {
				return 0, false
			}
			activeClip = cl.Rect.Intersect(bounds)
		case CmdQuads:
			for qi := c.Start; qi < c.End; qi++ {
				q := s.Quads[qi]
				_, nonuniform := s.BorderWidths(qi)
				if q.Redact || nonuniform || !addPrim(elideQuad, qi, pixelFootprint(q.Bounds.Intersect(activeClip))) {
					return 0, false
				}
			}
		case CmdImages:
			for ii := c.Start; ii < c.End; ii++ {
				img := s.Images[ii]
				if img.HostPrivate || img.HasAffine || !(img.Opacity >= 0 && img.Opacity <= 1) ||
					!addPrim(elideImage, ii, pixelFootprint(img.Bounds.Intersect(activeClip))) {
					return 0, false
				}
			}
		case CmdMasks:
			for mi := c.Start; mi < c.End; mi++ {
				m := s.Masks[mi]
				if m.Src == nil || !addPrim(elideMask, mi, snappedMaskBox(m.X, m.Y, m.Src, activeClip)) {
					return 0, false
				}
			}
		case CmdGradMasks:
			for mi := c.Start; mi < c.End; mi++ {
				m := s.GradMasks[mi]
				if m.Src == nil || !(m.Opacity >= 0 && m.Opacity <= 1) ||
					!addPrim(elideGradMask, mi, snappedMaskBox(m.X, m.Y, m.Src, activeClip)) {
					return 0, false
				}
			}
		default:
			// CmdGlyphs (including overlapping or COLR text runs) always composites
			// offscreen to preserve glyph alpha coverage (D3212).
			return 0, false
		}
	}
	if nPrims == 0 {
		return 0, false
	}
	return nPrims, true
}

// tryElideLayer folds l.Opacity directly into up to maxElidePrimitives
// non-overlapping linear primitives and drops the offscreen layer when all
// four safety invariants hold (D3205, D3380).
func (s *Scene) tryElideLayer(o openLayer) bool {
	n := len(s.layerStack)
	l := s.Layers[o.mark.pos.layers]
	// Guard 1: untransformed, non-segment, strictly translucent layers only.
	if l.TransformPlusOne != 0 || l.segment || o.auto || l.Rotation != 0 || l.Scale != 1 || !(l.Opacity > 0 && l.Opacity < 1) || l.Bounds.Empty() {
		return false
	}
	// Guard 4: preserve any Pos/Mark captured while the layer was open.
	if s.posCount != o.posCount || n-1 < s.mark.layerDepth {
		return false
	}
	// Guard 3 structural check: require balanced clips, no nested layers, and no inner rounded ClipMasks.
	cmdAt := o.mark.pos.cmds
	if s.privateDepth > 0 || s.hasNonPublicCmdFrom(cmdAt) {
		return false
	}
	if len(s.clipStack) != o.clips+1 || len(s.Layers) != o.mark.pos.layers+1 || len(s.ClipMasks) != o.mark.pos.clipMasks || len(s.Clips) <= o.mark.pos.clips || len(s.Cmds) <= cmdAt+1 {
		return false
	}
	openCmd := s.Cmds[cmdAt+1]
	openStart := openCmd.Start
	if s.Cmds[cmdAt].Kind != CmdLayer || openCmd.Kind != CmdClip || openStart < o.mark.pos.clips || openStart >= len(s.Clips) || openCmd.End != openStart+1 {
		return false
	}
	if s.Clips[openStart].MaskIndex != -1 {
		return false
	}
	// Guard 2: up to maxElidePrimitives non-overlapping primitives, no Redact/nonuniform borders/shadows/inner rounded masks.
	var prims [maxElidePrimitives]elidePrim
	nPrims, ok := s.collectElidePrimitives(o, l.Bounds, &prims)
	if !ok {
		return false
	}
	// Mutate only after all invariants pass.
	alpha := l.Opacity
	for i := range nPrims {
		p := prims[i]
		switch p.kind {
		case elideQuad:
			q := &s.Quads[p.index]
			q.Fill.A *= alpha
			q.BorderColor.A *= alpha
		case elideImage:
			s.Images[p.index].Opacity *= alpha
		case elideMask:
			s.Masks[p.index].Color.A *= alpha
		case elideGradMask:
			s.GradMasks[p.index].Opacity *= alpha
		}
	}
	outer := Clip{Rect: Rect{W: float32(s.Width), H: float32(s.Height)}, MaskIndex: -1}
	if o.clips > 0 {
		outer = s.clipStack[o.clips-1]
	}
	s.layerStack = s.layerStack[:n-1]
	s.clipStack = s.clipStack[:o.clips]
	s.Layers = s.Layers[:o.mark.pos.layers]
	s.layerRanges = s.layerRanges[:o.mark.pos.layers]
	// Strip all trailing drawless CmdClip(s) (e.g. from balanced PopClip calls
	// or dead slots left behind by released Marks), then compact surviving clip slots.
	for len(s.Cmds)-1 > cmdAt+1 && s.Cmds[len(s.Cmds)-1].Kind == CmdClip {
		s.truncateCmds(len(s.Cmds) - 1)
	}
	dstClip := o.mark.pos.clips
	for ci := cmdAt + 1; ci < len(s.Cmds); ci++ {
		if s.Cmds[ci].Kind != CmdClip {
			continue
		}
		s.Clips[dstClip] = s.Clips[s.Cmds[ci].Start]
		s.Cmds[ci].Start = dstClip
		s.Cmds[ci].End = dstClip + 1
		dstClip++
	}
	s.Clips = s.Clips[:dstClip]
	if len(s.Clips) == o.mark.pos.clips+1 && s.Clips[o.mark.pos.clips].Rect == outer.Rect {
		s.spliceCmds(cmdAt, cmdAt+2)
		s.Clips = s.Clips[:o.mark.pos.clips]
	} else {
		// Retain tighter or intermediate layer clips while inheriting outer's rounded clip mask chain.
		for ci := o.mark.pos.clips; ci < len(s.Clips); ci++ {
			s.Clips[ci].MaskIndex = outer.MaskIndex
		}
		s.spliceCmds(cmdAt, cmdAt+1)
		if s.Clips[len(s.Clips)-1] != outer {
			s.setClip(outer)
		}
	}
	return true
}

// LayerDepth reports the number of layers pushed and not yet popped.
func (s *Scene) LayerDepth() int { return len(s.layerStack) }

// ActiveLayerDepth reports the number of open non-segment layers.
func (s *Scene) ActiveLayerDepth() (n int) {
	if s != nil {
		for _, o := range s.layerStack {
			if !s.Layers[o.mark.pos.layers].segment {
				n++
			}
		}
	}
	return n
}

// EnclosingLayerOpacity reports non-segment layer opacity above outerDepth enclosing pos.
func (s *Scene) EnclosingLayerOpacity(pos Pos, outerDepth int) float32 {
	if s == nil || pos.layers > len(s.layerRanges) || pos.cmds > len(s.Cmds) {
		return 1
	}
	var inline [8]int32
	stack := inline[:0]
	for i := pos.layers - 1; i >= 0; i = s.layerRanges[i].parent {
		if end := s.layerRanges[i].end; end == 0 || end >= pos.cmds {
			stack = append(stack, int32(i))
		}
	}
	alpha, nonSeg := float32(1), 0
	for i := len(stack) - 1; i >= 0; i-- {
		idx := stack[i]
		if l := s.Layers[idx]; !l.segment {
			if nonSeg++; nonSeg > outerDepth && !l.Bounds.Empty() {
				alpha *= l.Opacity
			} else if nonSeg > outerDepth {
				return 0
			}
		}
	}
	return alpha
}

func (s *Scene) push(c Clip) {
	s.clipStack = append(s.clipStack, c)
	s.setClip(c)
}

// popClip pops the clip stack, logging the entry for Rewind when the last
// mark saw it.
func (s *Scene) popClip() {
	n := len(s.clipStack) - 1
	if n < s.mark.clipDepth {
		s.clipUndo = append(s.clipUndo, clipUndoEntry{clip: s.clipStack[n], at: n})
		s.mark.clipDepth = n
	}
	s.clipStack = s.clipStack[:n]
}

func (s *Scene) setClip(c Clip) {
	// Replace a trailing clip command that has no draws after it, unless the
	// last Pos or Mark ends on it: then the command takes a new entry, so
	// that the clip seen there stays and the new one is after it (CopyFrom).
	if n := len(s.Cmds); n > 0 && s.Cmds[n-1].Kind == CmdClip {
		if s.Cmds[n-1].Start+1 != s.mark.clip {
			s.Clips[s.Cmds[n-1].Start] = c
			return
		}
		s.Clips = append(s.Clips, c)
		s.Cmds[n-1].Start, s.Cmds[n-1].End = len(s.Clips)-1, len(s.Clips)
		return
	}
	s.Clips = append(s.Clips, c)
	s.appendCmdWithPrivacy(Cmd{Kind: CmdClip, Start: len(s.Clips) - 1, End: len(s.Clips)}, cmdPublic)
}

// Pos is a position in the display list: the start or end of a range for
// CopyFrom and CopyTranslated.
type Pos struct {
	cmds, quads, glyphs, shadows, images, masks, gradMasks, clips, clipMasks, layers int
}

// Mark is a position that Rewind can return to: Pos and what the scene
// needs to restore its clip and layer stacks.
type Mark struct {
	pos                                        Pos
	clipUndo, layerUndo, clipDepth, layerDepth int
	// layerTransforms is len(Scene.LayerTransforms). Only Rewind needs it:
	// a copied layer finds its transform by TransformPlusOne.
	layerTransforms int
	posCount        uint64
	id, prevID      uint64
	xf              Transform
	hasRedact       bool
	hasPrivateCmds  bool
	hasHostPrivate  bool
	privateDepth    int
	prev            markState // Scene.mark before this one
}

// markState is what the last Pos or Mark saw that is still there.
type markState struct {
	// clip is 1 + the index in Clips of the clip command's entry the last
	// Pos or Mark ends on, or 0. setClip does not rewrite that entry, so
	// CopyFrom tells the clips selected after a position by their index.
	clip int
	// clipDepth and layerDepth count the stack entries, from the bottom,
	// that the last outstanding mark saw and nothing has popped since.
	// Pops below them are logged.
	clipDepth, layerDepth int
}

// Pos returns the current end of the display list, which delimits a range
// for CopyFrom. Unlike Mark it starts no log: Rewind cannot return to it.
func (s *Scene) Pos() Pos {
	s.posCount++
	s.keepTailClip()
	return s.end()
}

// Mark returns the current end of the display list. From then on the scene
// logs what Rewind needs to return to it, until Rewind or ReleaseMark ends it.
func (s *Scene) Mark() Mark {
	m := s.position()
	s.markSeq++
	m.id = s.markSeq
	s.activeMarkID = m.id
	s.mark.clipDepth, s.mark.layerDepth = m.clipDepth, m.layerDepth
	s.keepTailClip()
	return m
}

// ReleaseMark ends mark m without rewinding, restoring undo truncation and
// layer elision when no Pos or inner Mark remains active. Marks must be
// released in LIFO order; zero, repeated, rewound, or out-of-order marks
// are ignored.
func (s *Scene) ReleaseMark(m Mark) {
	if m.id == 0 || s.activeMarkID != m.id {
		return
	}
	s.activeMarkID = m.prevID
	s.mark.clipDepth = min(s.mark.clipDepth, m.prev.clipDepth)
	s.mark.layerDepth = min(s.mark.layerDepth, m.prev.layerDepth)
	s.syncLayerStackForRelease(m)
	s.clipUndo = compactClipUndo(s.clipUndo, m.clipUndo, m.prev.clipDepth)
	s.layerUndo = compactLayerUndo(s.layerUndo, m.layerUndo, m.prev.layerDepth)
	if s.posCount == m.posCount {
		s.mark.clip = m.prev.clip
	}
}

func (s *Scene) syncLayerStackForRelease(m Mark) {
	compactClips := m.clipUndo <= len(s.clipUndo)
	compactLayers := m.layerUndo <= len(s.layerUndo)
	for i := range s.layerStack {
		o := &s.layerStack[i]
		if o.mark.prevID == m.id {
			o.mark.prevID = m.prevID
			o.mark.prev.clipDepth = min(o.mark.prev.clipDepth, m.prev.clipDepth)
			o.mark.prev.layerDepth = min(o.mark.prev.layerDepth, m.prev.layerDepth)
			if o.mark.posCount == m.posCount {
				o.mark.prev.clip = m.prev.clip
			}
		}
		if compactClips && o.mark.clipUndo > m.clipUndo {
			o.mark.clipUndo = countKeptClipUndo(s.clipUndo, m.clipUndo, o.mark.clipUndo, m.prev.clipDepth)
		}
		if compactLayers && o.mark.layerUndo > m.layerUndo {
			o.mark.layerUndo = countKeptLayerUndo(s.layerUndo, m.layerUndo, o.mark.layerUndo, m.prev.layerDepth)
		}
	}
}

func countKeptClipUndo(entries []clipUndoEntry, from, upto, maxDepth int) int {
	if maxDepth == 0 {
		return from
	}
	limit := min(upto, len(entries))
	kept := from
	for i := from; i < limit; i++ {
		if entries[i].at < maxDepth {
			kept++
		}
	}
	return kept
}

func countKeptLayerUndo(entries []layerUndoEntry, from, upto, maxDepth int) int {
	if maxDepth == 0 {
		return from
	}
	limit := min(upto, len(entries))
	kept := from
	for i := from; i < limit; i++ {
		if entries[i].at < maxDepth {
			kept++
		}
	}
	return kept
}

func compactClipUndo(entries []clipUndoEntry, from, maxDepth int) []clipUndoEntry {
	if from > len(entries) {
		return entries
	}
	if maxDepth == 0 {
		return entries[:from]
	}
	out := entries[:from]
	for _, e := range entries[from:] {
		if e.at < maxDepth {
			out = append(out, e)
		}
	}
	return out
}

func compactLayerUndo(entries []layerUndoEntry, from, maxDepth int) []layerUndoEntry {
	if from > len(entries) {
		return entries
	}
	if maxDepth == 0 {
		return entries[:from]
	}
	out := entries[:from]
	for i := from; i < len(entries); i++ {
		if entries[i].at < maxDepth {
			out = append(out, entries[i])
		}
	}
	return out
}

// Pos returns where m is in the display list.
func (m Mark) Pos() Pos { return m.pos }

// keepTailClip keeps the entry of a trailing clip command from being
// rewritten (see markState.clip).
func (s *Scene) keepTailClip() {
	s.mark.clip = 0
	if n := len(s.Cmds); n > 0 && s.Cmds[n-1].Kind == CmdClip {
		s.mark.clip = s.Cmds[n-1].Start + 1
	}
}

func (s *Scene) end() Pos {
	return Pos{
		cmds: len(s.Cmds), quads: len(s.Quads), glyphs: len(s.Glyphs),
		shadows: len(s.Shadows), images: len(s.Images), masks: len(s.Masks),
		gradMasks: len(s.GradMasks),
		clips:     len(s.Clips), clipMasks: len(s.ClipMasks), layers: len(s.Layers),
	}
}

// position returns a Mark at the current end of the display list without
// starting a log (layers use it to remove themselves when empty). Its prev
// is the current state, which Rewind to it restores.
func (s *Scene) position() Mark {
	return Mark{
		pos:      s.end(),
		clipUndo: len(s.clipUndo), layerUndo: len(s.layerUndo),
		clipDepth: len(s.clipStack), layerDepth: len(s.layerStack),
		layerTransforms: len(s.LayerTransforms),
		posCount:        s.posCount,
		prevID:          s.activeMarkID,
		xf:              s.xf,
		hasRedact:       s.hasRedact,
		hasPrivateCmds:  s.hasPrivateCmds,
		hasHostPrivate:  s.hasHostPrivate,
		privateDepth:    s.privateDepth,
		prev:            s.mark,
	}
}

// Drawn reports whether a primitive was added since p.
func (s *Scene) Drawn(p Pos) bool {
	return len(s.Quads) != p.quads || len(s.Glyphs) != p.glyphs || len(s.Shadows) != p.shadows ||
		len(s.Images) != p.images || len(s.Masks) != p.masks || len(s.GradMasks) != p.gradMasks
}

// Rewind drops what was added since mark m and restores the display list,
// transform, active clip stack, and layer stack (including any bounds shrunk
// by PopLayer) to their state at m. It ends m and the marks taken after it:
// to return to the same position again, take a new Mark.
func (s *Scene) Rewind(m Mark) {
	s.rewindWithPrivacy(m, true)
	s.mark = m.prev
	s.xf = m.xf
}

func (s *Scene) rewindWithPrivacy(m Mark, restorePrivateDepth bool) {
	s.posCount = m.posCount
	s.activeMarkID = m.prevID
	s.hasRedact = m.hasRedact
	s.hasPrivateCmds = m.hasPrivateCmds
	s.hasHostPrivate = m.hasHostPrivate
	if restorePrivateDepth {
		s.privateDepth = m.privateDepth
	}
	p := m.pos
	for n := len(s.borderEdges); n > 0 && s.borderEdges[n-1].quad >= p.quads; n-- {
		s.borderEdges = s.borderEdges[:n-1]
	}
	clear(s.Images[p.images:])
	clear(s.Masks[p.masks:])
	clear(s.GradMasks[p.gradMasks:])
	// Entries popped since m are logged when a mark saw them, the first pop
	// of each at least; restoring the log backwards leaves the oldest. Layer
	// bounds are restored before Layers is cut.
	if m.layerUndo <= len(s.layerUndo) {
		for i := len(s.layerUndo) - 1; i >= m.layerUndo; i-- {
			e := s.layerUndo[i]
			for len(s.layerStack) <= e.at {
				s.layerStack = append(s.layerStack, openLayer{})
			}
			s.layerStack[e.at] = e.layer
			s.Layers[e.layer.mark.pos.layers].Bounds = e.bounds
			s.layerRanges[e.layer.mark.pos.layers].end = 0
		}
		s.layerUndo = s.layerUndo[:m.layerUndo]
	}
	s.layerStack = s.layerStack[:min(m.layerDepth, len(s.layerStack))]
	if m.clipUndo <= len(s.clipUndo) {
		for i := len(s.clipUndo) - 1; i >= m.clipUndo; i-- {
			e := s.clipUndo[i]
			for len(s.clipStack) <= e.at {
				s.clipStack = append(s.clipStack, Clip{})
			}
			s.clipStack[e.at] = e.clip
		}
		s.clipUndo = s.clipUndo[:m.clipUndo]
	}
	s.clipStack = s.clipStack[:min(m.clipDepth, len(s.clipStack))]
	s.truncateCmds(p.cmds)
	if !s.hasPrivateCmds && !s.hasHostPrivate {
		s.cmdPrivacy = s.cmdPrivacy[:0]
	}
	s.Clips, s.ClipMasks, s.Layers = s.Clips[:p.clips], s.ClipMasks[:p.clipMasks], s.Layers[:p.layers]
	s.LayerTransforms = s.LayerTransforms[:m.layerTransforms]
	s.layerRanges = s.layerRanges[:p.layers]
	s.Quads, s.Glyphs, s.Shadows = s.Quads[:p.quads], s.Glyphs[:p.glyphs], s.Shadows[:p.shadows]
	s.Images, s.Masks, s.GradMasks = s.Images[:p.images], s.Masks[:p.masks], s.GradMasks[:p.gradMasks]
	// A trailing primitive command may have been extended in place by
	// extendRange, and a trailing CmdClip pointed at a newer entry by
	// setClip; its entry at m is the last one (setClip keeps it).
	if n := len(s.Cmds); n > 0 {
		last := &s.Cmds[n-1]
		switch last.Kind {
		case CmdQuads:
			last.End = min(last.End, len(s.Quads))
		case CmdGlyphs:
			last.End = min(last.End, len(s.Glyphs))
		case CmdShadows:
			last.End = min(last.End, len(s.Shadows))
		case CmdImages:
			last.End = min(last.End, len(s.Images))
		case CmdMasks:
			last.End = min(last.End, len(s.Masks))
		case CmdGradMasks:
			last.End = min(last.End, len(s.GradMasks))
		case CmdClip:
			last.Start, last.End = p.clips-1, p.clips
		}
	}
}

// CopyTranslated draws what was added between positions from and to again,
// moved by (dx, dy) and with every alpha multiplied by alpha (clamped to
// 1), above everything drawn so far (see CopyFrom). Drag previews use it.
func (s *Scene) CopyTranslated(from, to Pos, dx, dy, alpha float32) {
	s.CopyFrom(s, from, to, dx, dy, alpha)
}

// CopyFrom draws what was added to src between positions from and to (src may
// be s, or the scene of an earlier frame) into s, moved by (dx, dy) and
// with every alpha multiplied by alpha (clamped to 1). The copied draws are
// in scene coordinates already: the current transform does not apply. Clips selected in the range move with the draws, within the current
// clip, so the copy looks like the original did; draws before the range's
// first clip use the current clip. Layers in the range are copied too,
// except those that show nothing; alpha multiplies the primitives and
// layers outside them only, since a layer's opacity applies to its content
// as a whole. Segment layers are not opacity groups: alpha passes through
// them to their content. When a copied clip mask chain would be deeper than
// MaxClipMaskDepth on top of the current one, the rest of the copy goes into
// a segment layer bounded by the current clip. Exit animations repaint
// removed elements from the previous frame with it.
type copyOptions struct {
	outerMaskDepth int
	extract        bool
	outerMask      int32
	maxClipMasks   int
	maxLayers      int
}

func validPos(p Pos, s *Scene) bool {
	return p.cmds >= 0 && p.cmds <= len(s.Cmds) &&
		p.quads >= 0 && p.quads <= len(s.Quads) &&
		p.glyphs >= 0 && p.glyphs <= len(s.Glyphs) &&
		p.shadows >= 0 && p.shadows <= len(s.Shadows) &&
		p.images >= 0 && p.images <= len(s.Images) &&
		p.masks >= 0 && p.masks <= len(s.Masks) &&
		p.gradMasks >= 0 && p.gradMasks <= len(s.GradMasks) &&
		p.clips >= 0 && p.clips <= len(s.Clips) &&
		p.clipMasks >= 0 && p.clipMasks <= len(s.ClipMasks) &&
		p.layers >= 0 && p.layers <= len(s.Layers)
}

func posOrdered(from, to Pos) bool {
	return to.cmds >= from.cmds &&
		to.quads >= from.quads &&
		to.glyphs >= from.glyphs &&
		to.shadows >= from.shadows &&
		to.images >= from.images &&
		to.masks >= from.masks &&
		to.gradMasks >= from.gradMasks &&
		to.clips >= from.clips &&
		to.clipMasks >= from.clipMasks &&
		to.layers >= from.layers
}

func (s *Scene) extractStartClip(from Pos) (Clip, bool) {
	full := Clip{Rect: Rect{W: float32(s.Width), H: float32(s.Height)}, MaskIndex: -1}
	if s.extractedOuterMaskPlusOne != 0 {
		full.MaskIndex = int32(s.extractedOuterMaskPlusOne - 1)
	}
	if from.cmds == 0 {
		return full, true
	}
	if last := s.Cmds[from.cmds-1]; last.Kind == CmdClip && last.Start >= from.clips {
		if from.clips <= 0 || from.clips > len(s.Clips) {
			return Clip{}, false
		}
		return s.Clips[from.clips-1], true
	}
	for i := from.cmds - 1; i >= 0; i-- {
		c := s.Cmds[i]
		if c.Kind == CmdClip {
			if c.Start < 0 || c.Start >= len(s.Clips) {
				return Clip{}, false
			}
			return s.Clips[c.Start], true
		}
	}
	return full, true
}

// ExtractRange copies [from, to] into a standalone Scene that preserves
// Width, Height, and any enclosing outer clip mask chain referenced by clips
// in [from, to] without retaining s's slice backing arrays or out-of-range
// pixel references. Replaying the result via CopyFrom or CopyInOuterClip at
// Pos{} matches copying [from, to] directly from s. It returns an empty Scene
// when s is nil, the range is empty or invalid, or nothing is drawn in the
// range.
func (s *Scene) ExtractRange(from, to Pos) *Scene {
	if s == nil {
		return &Scene{}
	}
	dst := &Scene{Width: s.Width, Height: s.Height}
	if !validPos(from, s) || !validPos(to, s) || !posOrdered(from, to) {
		return dst
	}
	startClip, ok := s.extractStartClip(from)
	if !ok || startClip.MaskIndex < -1 || int(startClip.MaskIndex) >= to.clipMasks ||
		(from.clips > 0 && int(startClip.MaskIndex) >= from.clipMasks) {
		return dst
	}
	dst.unbounded = true
	dst.copyFrom(s, from, to, 0, 0, 1, copyOptions{
		extract:      true,
		outerMask:    startClip.MaskIndex,
		maxClipMasks: to.clipMasks,
		maxLayers:    to.layers,
	})
	dst.unbounded = false
	for n := len(dst.Cmds); n > 0 && dst.Cmds[n-1].Kind == CmdClip; n-- {
		last := dst.Cmds[n-1]
		dst.truncateCmds(n - 1)
		if last.Start == len(dst.Clips)-1 && last.End == len(dst.Clips) {
			dst.Clips = dst.Clips[:last.Start]
		}
	}
	dst.copyMaskMap = nil
	dst.copyEpoch = 0
	if !dst.Drawn(Pos{}) {
		return &Scene{Width: s.Width, Height: s.Height}
	}
	dst.recomputePrivacyFlags()
	hasMask := false
	for _, cl := range dst.Clips {
		if cl.MaskIndex >= 0 {
			hasMask = true
			break
		}
	}
	if !hasMask {
		dst.ClipMasks = nil
		dst.extractedOuterMaskPlusOne = 0
	}
	return dst
}

func (s *Scene) CopyFrom(src *Scene, from, to Pos, dx, dy, alpha float32) {
	s.copyFrom(src, from, to, dx, dy, alpha, copyOptions{})
}

// CopyInOuterClip copies [from, to], skipping outerMaskDepth active outer masks.
func (s *Scene) CopyInOuterClip(src *Scene, from, to Pos, dx, dy, alpha float32, outerMaskDepth int) {
	s.copyFrom(src, from, to, dx, dy, alpha, copyOptions{outerMaskDepth: outerMaskDepth})
}

func (s *Scene) copyFrom(src *Scene, from, to Pos, dx, dy, alpha float32, opts copyOptions) {
	outerMaskDepth := opts.outerMaskDepth
	if to.cmds < from.cmds {
		return
	}
	base := s.current()
	xf := s.xf
	s.xf = Transform{}
	defer func() { s.xf = xf }()
	move := func(r Rect) Rect { return Rect{r.X + dx, r.Y + dy, r.W, r.H} }
	depth := 0       // layers opened by the copy
	groups := 0      // those that are opacity groups (not segments)
	wrapped := false // the copy continues in a segment layer
	mul := func(c Color) Color {
		if groups == 0 {
			c.A = min(1, c.A*alpha)
		}
		return c
	}
	// Primitives merge into the command before from, and a clip selected
	// right after from may rewrite a trailing clip command before it: start
	// one command early and filter primitives by index.
	// Snapshot first, since setClip below may rewrite a trailing command and
	// a trailing clip command at to may point at a newer entry.
	first := max(0, from.cmds-1)
	last := min(to.cmds, len(src.Cmds))
	if first >= last {
		return
	}
	nCmds := last - first
	var cmdStack [16]Cmd
	var clipStack [16]Clip
	var privStack [16]cmdPrivacy
	var cmds []Cmd
	var clips []Clip
	var srcPrivs []cmdPrivacy
	if nCmds <= len(cmdStack) {
		cmds = cmdStack[:nCmds]
		clips = clipStack[:nCmds]
		srcPrivs = privStack[:nCmds]
		copy(cmds, src.Cmds[first:last])
	} else {
		cmds = append([]Cmd(nil), src.Cmds[first:last]...)
		clips = make([]Clip, nCmds)
		srcPrivs = make([]cmdPrivacy, nCmds)
	}
	if len(src.cmdPrivacy) == len(src.Cmds) {
		copy(srcPrivs, src.cmdPrivacy[first:last])
	}
	// A clip command a position ends on keeps its entry, the last one at
	// the position; a clip selected after it is a newer entry (setClip). So
	// the command before from is in the range only if rewritten after from,
	// and the one before to, if rewritten after to, is taken as it was at to.
	hasMaskedClip, ok := snapshotCopyClips(src, cmds, clips, first, from, to, opts)
	if !ok {
		return
	}
	maskEnd, stopMask := min(to.clipMasks, len(src.ClipMasks)), 0
	if outerMaskDepth > 0 {
		mIdx, fromEnd := int32(-1), maskEnd
		if from.clips > 0 && from.clips <= len(src.Clips) {
			mIdx, fromEnd = src.Clips[from.clips-1].MaskIndex, min(from.clipMasks, maskEnd)
		} else if src.extractedOuterMaskPlusOne != 0 {
			mIdx = int32(src.extractedOuterMaskPlusOne - 1)
		}
		if mIdx >= 0 && int(mIdx) < fromEnd {
			for range max(0, maskDepth(src.ClipMasks, mIdx, 0, fromEnd)-outerMaskDepth) {
				mIdx = src.ClipMasks[mIdx].Parent
			}
			stopMask = max(0, int(mIdx)+1)
		}
	}
	var copyEpoch uint32
	mapMask := func(srcIdx, curBase int32) int32 {
		if int(srcIdx) < stopMask || int(srcIdx) >= maskEnd {
			return curBase
		}
		if copyEpoch == 0 {
			s.copyEpoch++
			if s.copyEpoch == 0 {
				clear(s.copyMaskMap)
				s.copyEpoch = 1
			}
			copyEpoch = s.copyEpoch
		}
		need := int(srcIdx) + 1
		if need > len(s.copyMaskMap) {
			if need > cap(s.copyMaskMap) {
				grown := make([]copyMaskSlot, need, max(need, cap(s.copyMaskMap)*2+8))
				copy(grown, s.copyMaskMap)
				s.copyMaskMap = grown
			} else {
				clear(s.copyMaskMap[len(s.copyMaskMap):need])
				s.copyMaskMap = s.copyMaskMap[:need]
			}
		}
		var chain [MaxClipMaskDepth]int32
		n := 0
		parent := curBase
		cur := srcIdx
		for {
			if e := s.copyMaskMap[cur]; e.epoch == copyEpoch && e.dstIdx >= 0 && e.base == curBase {
				parent = e.dstIdx
				break
			}
			if n == MaxClipMaskDepth {
				break
			}
			chain[n] = cur
			n++
			next := src.ClipMasks[cur].Parent
			if int(next) < stopMask || next >= cur {
				break
			}
			cur = next
		}
		for i := n - 1; i >= 0; i-- {
			idx := chain[i]
			m := src.ClipMasks[idx]
			dstIdx := int32(len(s.ClipMasks))
			s.ClipMasks = append(s.ClipMasks, ClipMask{
				Rect:   move(m.Rect),
				Radii:  m.Radii,
				Insets: m.Insets,
				Parent: parent,
			})
			s.copyMaskMap[idx] = copyMaskSlot{epoch: copyEpoch, dstIdx: dstIdx, base: curBase}
			parent = dstIdx
		}
		return parent
	}
	if opts.extract && hasMaskedClip {
		mappedOuter, ok := premapExtractMasks(src, cmds, clips, first, from, opts.outerMask, maskEnd, mapMask)
		if !ok {
			return
		}
		if mappedOuter >= 0 {
			s.extractedOuterMaskPlusOne = uint32(mappedOuter + 1)
		}
	}
	var hasPendingClip bool
	var pendingClip Clip
	flushClip := func() {
		if !hasPendingClip {
			return
		}
		hasPendingClip = false
		curBase := base.MaskIndex
		if depth > 0 || wrapped {
			curBase = -1
		} else if curBase >= 0 && int(pendingClip.MaskIndex) >= stopMask &&
			maskDepth(s.ClipMasks, curBase, 0, len(s.ClipMasks))+maskDepth(src.ClipMasks, pendingClip.MaskIndex, stopMask, maskEnd) > MaxClipMaskDepth {
			// The copied chain restarts inside a segment layer whose
			// composite applies the current chain, selected again in case
			// an earlier copied clip is selected.
			s.setClip(base)
			s.pushSegment(base.Rect, false)
			s.push(Clip{Rect: base.Rect, MaskIndex: -1})
			wrapped, curBase = true, -1
		}
		// Inside a copied layer the layer's bounds are the base.
		cl := pendingClip
		cl.Rect = move(cl.Rect)
		if !s.unbounded {
			cl.Rect = cl.Rect.Intersect(s.current().Rect)
		}
		cl.MaskIndex = mapMask(cl.MaskIndex, curBase)
		s.setClip(cl)
	}
	span := func(c Cmd, lo, hi int) (int, int) { return max(c.Start, lo), min(c.End, hi) }
	for i := 0; i < len(cmds); i++ {
		c := cmds[i]
		srcPriv := srcPrivs[i]
		switch c.Kind {
		case CmdQuads:
			a, b := span(c, from.quads, to.quads)
			if a >= b {
				continue
			}
			if srcPriv == cmdPrivateMask {
				if groups > 0 || alpha > 0 {
					flushClip()
					s.copyPrivateMasks(src.Quads[a:b], move)
				}
				continue
			}
			flushClip()
			priv := s.currentContentPrivacy() | (srcPriv & cmdPrivateContent)
			for j := a; j < b; j++ {
				q := src.Quads[j]
				q.Bounds, q.Fill, q.BorderColor = move(q.Bounds), mul(q.Fill), mul(q.BorderColor)
				if edges, ok := src.BorderWidths(j); ok {
					s.addBorderQuadWithPrivacy(q, edges, priv)
				} else {
					s.addQuadWithPrivacy(q, priv)
				}
			}
		case CmdGlyphs:
			a, b := span(c, from.glyphs, to.glyphs)
			if a < b {
				flushClip()
			}
			priv := s.currentContentPrivacy() | (srcPriv & cmdPrivateContent)
			for j := a; j < b; j++ {
				g := src.Glyphs[j]
				g.X, g.Y, g.Color = g.X+dx, g.Y+dy, mul(g.Color)
				s.addGlyphWithPrivacy(g, priv)
			}
		case CmdShadows:
			a, b := span(c, from.shadows, to.shadows)
			if a < b {
				flushClip()
			}
			priv := s.currentContentPrivacy() | (srcPriv & cmdPrivateContent)
			for j := a; j < b; j++ {
				sh := src.Shadows[j]
				sh.Bounds, sh.Color = move(sh.Bounds), mul(sh.Color)
				s.addShadowWithPrivacy(sh, priv)
			}
		case CmdImages:
			a, b := span(c, from.images, to.images)
			if a < b {
				flushClip()
			}
			priv := s.currentContentPrivacy() | (srcPriv & cmdPrivateContent)
			for j := a; j < b; j++ {
				img := src.Images[j]
				img.Bounds = move(img.Bounds)
				if groups == 0 {
					img.Opacity = min(1, img.Opacity*alpha)
				}
				s.addImageWithPrivacy(img, priv)
			}
		case CmdMasks:
			a, b := span(c, from.masks, to.masks)
			if a < b {
				flushClip()
			}
			priv := s.currentContentPrivacy() | (srcPriv & cmdPrivateContent)
			for j := a; j < b; j++ {
				m := src.Masks[j]
				m.X, m.Y, m.Color = m.X+dx, m.Y+dy, mul(m.Color)
				s.addMaskWithPrivacy(m, priv)
			}
		case CmdGradMasks:
			a, b := span(c, from.gradMasks, to.gradMasks)
			if a < b {
				flushClip()
			}
			priv := s.currentContentPrivacy() | (srcPriv & cmdPrivateContent)
			for j := a; j < b; j++ {
				m := src.GradMasks[j]
				m.X, m.Y = m.X+dx, m.Y+dy
				if groups == 0 {
					m.Opacity = min(1, m.Opacity*alpha)
				}
				s.addGradMaskWithPrivacy(m, priv)
			}
		case CmdClip:
			if first+i < from.cmds && c.Start < from.clips {
				// Selected before from and not overwritten by a clip in
				// the range: not part of the copy.
				hasPendingClip = false
				continue
			}
			pendingClip = clips[i]
			hasPendingClip = true
		case CmdLayer:
			if first+i < from.cmds {
				continue
			}
			l := src.Layers[c.Start]
			if l.Bounds.Empty() {
				// Shows nothing (PopLayer): skip its content.
				for d := 1; d > 0 && i+1 < len(cmds); {
					i++
					switch cmds[i].Kind {
					case CmdLayer:
						d++
					case CmdLayerEnd:
						d--
					}
				}
				continue
			}
			flushClip()
			l.Bounds, l.Origin = move(l.Bounds), Point{l.Origin.X + dx, l.Origin.Y + dy}
			depth++
			if l.segment {
				b := l.Bounds
				if !s.unbounded {
					b = b.Intersect(s.current().Rect)
				}
				s.pushSegment(b, false)
				s.push(Clip{Rect: b, MaskIndex: -1})
				continue
			}
			if groups == 0 {
				l.Opacity = min(1, l.Opacity*alpha)
			}
			priv := s.currentContentPrivacy() | (srcPriv & cmdPrivateContent)
			if l.TransformPlusOne != 0 {
				// The transform is relative to the origin: moving both
				// leaves it. Copy it before s's table may grow (src may be
				// s).
				lt := src.LayerTransforms[l.TransformPlusOne-1]
				s.pushLayerWithPrivacy(l, &lt, priv)
			} else {
				l.TransformPlusOne = 0
				s.pushLayerWithPrivacy(l, nil, priv)
			}
			groups++
		case CmdLayerEnd:
			// A range that began inside a layer ends it without opening it.
			if depth > 0 && first+i >= from.cmds {
				hasPendingClip = false
				if s.popCopiedLayer() {
					groups--
				}
				depth--
			}
		}
	}
	hasPendingClip = false
	for ; depth > 0; depth-- {
		s.popCopiedLayer()
	}
	if wrapped {
		s.popOneLayer(true)
	}
	if !opts.extract {
		s.setClip(base)
	}
}

func snapshotCopyClips(src *Scene, cmds []Cmd, clips []Clip, first int, from, to Pos, opts copyOptions) (hasMaskedClip, ok bool) {
	for i, c := range cmds {
		if c.Kind == CmdClip {
			if first+i == to.cmds-1 && c.Start >= to.clips {
				if to.clips <= 0 || to.clips > len(src.Clips) {
					return false, false
				}
				clips[i] = src.Clips[to.clips-1]
			} else {
				if c.Start < 0 || c.Start >= len(src.Clips) {
					return false, false
				}
				clips[i] = src.Clips[c.Start]
			}
			if opts.extract && !(first+i < from.cmds && c.Start < from.clips) {
				if c.Start >= to.clips && first+i != to.cmds-1 {
					return false, false
				}
				if clips[i].MaskIndex < -1 || int(clips[i].MaskIndex) >= opts.maxClipMasks {
					return false, false
				}
				if clips[i].MaskIndex >= 0 {
					hasMaskedClip = true
				}
			}
		} else if c.Kind == CmdLayer && first+i >= from.cmds {
			if c.Start < 0 || c.Start >= len(src.Layers) ||
				uint64(src.Layers[c.Start].TransformPlusOne) > uint64(len(src.LayerTransforms)) {
				return false, false
			}
			if opts.extract && c.Start >= opts.maxLayers {
				return false, false
			}
		}
	}
	return hasMaskedClip, true
}

func premapExtractMasks(src *Scene, cmds []Cmd, clips []Clip, first int, from Pos, outerMask int32, maskEnd int, mapMask func(int32, int32) int32) (int32, bool) {
	seen := make(map[int32]uint8)
	var path [MaxClipMaskDepth]int32
	addChain := func(idx int32) bool {
		if idx < -1 || int(idx) >= maskEnd {
			return false
		}
		n := 0
		var baseDepth uint8
		for idx >= 0 {
			if d, ok := seen[idx]; ok {
				baseDepth = d
				break
			}
			if n == MaxClipMaskDepth {
				return false
			}
			p := src.ClipMasks[idx].Parent
			if p < -1 || p >= idx {
				return false
			}
			path[n] = idx
			n++
			idx = p
		}
		if int(baseDepth)+n > MaxClipMaskDepth {
			return false
		}
		for i := n - 1; i >= 0; i-- {
			baseDepth++
			seen[path[i]] = baseDepth
		}
		return true
	}
	if !addChain(outerMask) {
		return -1, false
	}
	for i, c := range cmds {
		if c.Kind == CmdClip && !(first+i < from.cmds && c.Start < from.clips) {
			if !addChain(clips[i].MaskIndex) {
				return -1, false
			}
		}
	}
	if len(seen) == 0 {
		return -1, true
	}
	idxs := make([]int32, 0, len(seen))
	for idx := range seen {
		idxs = append(idxs, idx)
	}
	slices.Sort(idxs)
	for _, idx := range idxs {
		mapMask(idx, -1)
	}
	if outerMask >= 0 {
		return mapMask(outerMask, -1), true
	}
	return -1, true
}

// popCopiedLayer ends the innermost layer CopyFrom opened and reports whether
// it was an opacity group rather than a segment.
func (s *Scene) popCopiedLayer() bool {
	n := len(s.layerStack)
	if n == 0 {
		return false
	}
	group := !s.Layers[s.layerStack[n-1].mark.pos.layers].segment
	s.popOneLayer(false)
	return group
}

// layerTransform returns the general plane transform of Layers[i], or nil.
func (s *Scene) layerTransform(i int) *LayerTransform {
	if k := s.Layers[i].TransformPlusOne; k != 0 {
		return &s.LayerTransforms[k-1]
	}
	return nil
}
