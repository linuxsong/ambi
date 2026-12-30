// Ported from Taffy (MIT), commit 0064bd5, src/util/math.rs,
// src/util/resolve.rs, src/geometry.rs and src/style/available_space.rs.

package layout

import "math"

// optF32 is Taffy's Option<f32>, encoded as a float32 where NaN means None.
// The layout algorithm never produces NaN from valid input, so the encoding
// is unambiguous; measure results are sanitized before they enter it.
type optF32 float32

var nan32 = float32(math.NaN())

// none is the empty option.
var none = optF32(nan32)

func some(v float32) optF32 { return optF32(v) }

func (o optF32) isSome() bool { return o == o } //nolint:gocritic // dupSubExpr: IEEE 754 NaN check for Option<f32>
func (o optF32) isNone() bool { return o != o } //nolint:gocritic // dupSubExpr: IEEE 754 NaN check for Option<f32>

func (o optF32) unwrapOr(d float32) float32 {
	if o.isNone() {
		return d
	}
	return float32(o)
}

func (o optF32) or(b optF32) optF32 {
	if o.isSome() {
		return o
	}
	return b
}

func optEq(a, b optF32) bool {
	return (a.isNone() && b.isNone()) || a == b
}

func optSizeEq(a, b Size[optF32]) bool {
	return optEq(a.Width, b.Width) && optEq(a.Height, b.Height)
}

// f32Max and f32Min follow Rust's f32::max/min (a NaN operand is ignored).
func f32Max(a, b float32) float32 {
	if a != a {
		return b
	}
	if b != b || a > b {
		return a
	}
	return b
}

func f32Min(a, b float32) float32 {
	if a != a {
		return b
	}
	if b != b || a < b {
		return a
	}
	return b
}

// MaybeMath for Option<f32> (self) and Option<f32> or f32 (rhs). A plain f32
// rhs behaves like Some(rhs).

func (o optF32) maybeMin(r optF32) optF32 {
	if o.isNone() || r.isNone() {
		return o
	}
	return some(f32Min(float32(o), float32(r)))
}

func (o optF32) maybeMax(r optF32) optF32 {
	if o.isNone() || r.isNone() {
		return o
	}
	return some(f32Max(float32(o), float32(r)))
}

func (o optF32) maybeClamp(lo, hi optF32) optF32 {
	if o.isNone() {
		return o
	}
	return some(maybeClampF(float32(o), lo, hi))
}

func (o optF32) maybeAdd(r optF32) optF32 {
	if o.isNone() || r.isNone() {
		return o
	}
	return o + r
}

func (o optF32) maybeSub(r optF32) optF32 {
	if o.isNone() || r.isNone() {
		return o
	}
	return o - r
}

// MaybeMath for f32 (self) and Option<f32> (rhs).

func maybeMinF(l float32, r optF32) float32 {
	if r.isNone() {
		return l
	}
	return f32Min(l, float32(r))
}

func maybeMaxF(l float32, r optF32) float32 {
	if r.isNone() {
		return l
	}
	return f32Max(l, float32(r))
}

func maybeClampF(v float32, lo, hi optF32) float32 {
	if hi.isSome() {
		v = f32Min(v, float32(hi))
	}
	if lo.isSome() {
		v = f32Max(v, float32(lo))
	}
	return v
}

// Size<Option<f32>> helpers.

var sizeNone = Size[optF32]{Width: none, Height: none}

func optSize(s Size[float32]) Size[optF32] {
	return Size[optF32]{Width: some(s.Width), Height: some(s.Height)}
}

func sizeOr(a, b Size[optF32]) Size[optF32] {
	return Size[optF32]{Width: a.Width.or(b.Width), Height: a.Height.or(b.Height)}
}

func sizeUnwrapOr(a Size[optF32], b Size[float32]) Size[float32] {
	return Size[float32]{Width: a.Width.unwrapOr(b.Width), Height: a.Height.unwrapOr(b.Height)}
}

func sizeMaybeAdd(a, b Size[optF32]) Size[optF32] {
	return Size[optF32]{Width: a.Width.maybeAdd(b.Width), Height: a.Height.maybeAdd(b.Height)}
}

func sizeMaybeSub(a, b Size[optF32]) Size[optF32] {
	return Size[optF32]{Width: a.Width.maybeSub(b.Width), Height: a.Height.maybeSub(b.Height)}
}

func sizeMaybeMax(a, b Size[optF32]) Size[optF32] {
	return Size[optF32]{Width: a.Width.maybeMax(b.Width), Height: a.Height.maybeMax(b.Height)}
}

func sizeMaybeClamp(a, lo, hi Size[optF32]) Size[optF32] {
	return Size[optF32]{Width: a.Width.maybeClamp(lo.Width, hi.Width), Height: a.Height.maybeClamp(lo.Height, hi.Height)}
}

func sizeMaybeClampF(a Size[float32], lo, hi Size[optF32]) Size[float32] {
	return Size[float32]{Width: maybeClampF(a.Width, lo.Width, hi.Width), Height: maybeClampF(a.Height, lo.Height, hi.Height)}
}

// maybeApplyAspectRatio fills in a missing axis from the other axis and the
// aspect ratio (width / height). Non-finite results are discarded so extreme
// ratios cannot poison optF32 values or layout outputs.
func maybeApplyAspectRatio(s Size[optF32], aspectRatio optF32) Size[optF32] {
	if aspectRatio.isNone() {
		return s
	}
	ratio := float32(aspectRatio)
	switch {
	case s.Width.isSome() && s.Height.isNone():
		h := float32(s.Width) / ratio
		if !isFinite(h) {
			return s
		}
		return Size[optF32]{Width: s.Width, Height: some(h)}
	case s.Width.isNone() && s.Height.isSome():
		w := float32(s.Height) * ratio
		if !isFinite(w) {
			return s
		}
		return Size[optF32]{Width: some(w), Height: s.Height}
	}
	return s
}

// Size<f32> and Rect<f32> helpers.

func sizeAdd(a, b Size[float32]) Size[float32] {
	return Size[float32]{Width: a.Width + b.Width, Height: a.Height + b.Height}
}

func sizeSub(a, b Size[float32]) Size[float32] {
	return Size[float32]{Width: a.Width - b.Width, Height: a.Height - b.Height}
}

func rectAdd(a, b Rect[float32]) Rect[float32] {
	return Rect[float32]{Left: a.Left + b.Left, Right: a.Right + b.Right, Top: a.Top + b.Top, Bottom: a.Bottom + b.Bottom}
}

func horizontalAxisSum(r Rect[float32]) float32 { return r.Left + r.Right }
func verticalAxisSum(r Rect[float32]) float32   { return r.Top + r.Bottom }

func sumAxes(r Rect[float32]) Size[float32] {
	return Size[float32]{Width: r.Left + r.Right, Height: r.Top + r.Bottom}
}

func mainAxisSum(r Rect[float32], dir FlexDirection) float32 {
	if dir.isRow() {
		return r.Left + r.Right
	}
	return r.Top + r.Bottom
}

func crossAxisSum(r Rect[float32], dir FlexDirection) float32 {
	if dir.isRow() {
		return r.Top + r.Bottom
	}
	return r.Left + r.Right
}

// rectUnion returns the smallest rectangle containing a and b, interpreting
// the fields as edge coordinates.
func rectUnion(a, b Rect[float32]) Rect[float32] {
	return Rect[float32]{
		Left:   f32Min(a.Left, b.Left),
		Right:  f32Max(a.Right, b.Right),
		Top:    f32Min(a.Top, b.Top),
		Bottom: f32Max(a.Bottom, b.Bottom),
	}
}

// Flex-relative axis accessors.

func (s Size[T]) main(dir FlexDirection) T {
	if dir.isRow() {
		return s.Width
	}
	return s.Height
}

func (s Size[T]) cross(dir FlexDirection) T {
	if dir.isRow() {
		return s.Height
	}
	return s.Width
}

func (s *Size[T]) setMain(dir FlexDirection, v T) {
	if dir.isRow() {
		s.Width = v
	} else {
		s.Height = v
	}
}

func (s *Size[T]) setCross(dir FlexDirection, v T) {
	if dir.isRow() {
		s.Height = v
	} else {
		s.Width = v
	}
}

func (s Size[T]) withMain(dir FlexDirection, v T) Size[T] {
	s.setMain(dir, v)
	return s
}

func (s Size[T]) withCross(dir FlexDirection, v T) Size[T] {
	s.setCross(dir, v)
	return s
}

func (s Size[T]) getAbs(axis absoluteAxis) T {
	if axis == absoluteAxisHorizontal {
		return s.Width
	}
	return s.Height
}

func (s *Size[T]) setAbs(axis absoluteAxis, v T) {
	if axis == absoluteAxisHorizontal {
		s.Width = v
	} else {
		s.Height = v
	}
}

func (s Size[T]) getAbstract(axis abstractAxis) T {
	return s.getAbs(axis.asAbsNaive())
}

func (s *Size[T]) setAbstract(axis abstractAxis, v T) {
	s.setAbs(axis.asAbsNaive(), v)
}

func (s Size[T]) withAbstract(axis abstractAxis, v T) Size[T] {
	s.setAbstract(axis, v)
	return s
}

func (r Rect[T]) mainStart(dir FlexDirection) T {
	if dir.isRow() {
		return r.Left
	}
	return r.Top
}

func (r Rect[T]) mainEnd(dir FlexDirection) T {
	if dir.isRow() {
		return r.Right
	}
	return r.Bottom
}

func (r Rect[T]) crossStart(dir FlexDirection) T {
	if dir.isRow() {
		return r.Top
	}
	return r.Left
}

func (r Rect[T]) crossEnd(dir FlexDirection) T {
	if dir.isRow() {
		return r.Bottom
	}
	return r.Right
}

func (p Point[T]) main(dir FlexDirection) T {
	if dir.isRow() {
		return p.X
	}
	return p.Y
}

func (p Point[T]) cross(dir FlexDirection) T {
	if dir.isRow() {
		return p.Y
	}
	return p.X
}

func (p Point[T]) getAbs(axis absoluteAxis) T {
	if axis == absoluteAxisHorizontal {
		return p.X
	}
	return p.Y
}

// line is Taffy's Line<T>: a start and an end value.
type line[T any] struct{ start, end T }

// AvailableSpace helpers.

func (a AvailableSpace) intoOption() optF32 {
	if a.Kind == AvailableDefinite {
		return some(a.Value)
	}
	return none
}

func (a AvailableSpace) maybeSet(v optF32) AvailableSpace {
	if v.isSome() {
		return Definite(float32(v))
	}
	return a
}

// mapDefinite applies f to a definite value.
func (a AvailableSpace) mapDefinite(f func(float32) float32) AvailableSpace {
	if a.Kind == AvailableDefinite {
		return Definite(f(a.Value))
	}
	return a
}

func (a AvailableSpace) maybeSubF(r float32) AvailableSpace {
	if a.Kind == AvailableDefinite {
		return Definite(a.Value - r)
	}
	return a
}

func (a AvailableSpace) maybeMaxF(r float32) AvailableSpace {
	if a.Kind == AvailableDefinite {
		return Definite(f32Max(a.Value, r))
	}
	return a
}

// maybeClamp clamps a definite value; min/max-content are unchanged.
func (a AvailableSpace) maybeClamp(lo, hi optF32) AvailableSpace {
	if a.Kind == AvailableDefinite {
		return Definite(maybeClampF(a.Value, lo, hi))
	}
	return a
}

// maybeMax with an optional rhs: definite values are floored by rhs.
func (a AvailableSpace) maybeMax(r optF32) AvailableSpace {
	if a.Kind == AvailableDefinite && r.isSome() {
		return Definite(f32Max(a.Value, float32(r)))
	}
	return a
}

// computeFreeSpace returns the free space remaining beyond usedSpace.
func (a AvailableSpace) computeFreeSpace(usedSpace float32) float32 {
	switch a.Kind {
	case AvailableDefinite:
		return a.Value - usedSpace
	case AvailableMaxContent:
		return posInf32
	default:
		return 0
	}
}

func availSizeIntoOptions(s Size[AvailableSpace]) Size[optF32] {
	return Size[optF32]{Width: s.Width.intoOption(), Height: s.Height.intoOption()}
}

var maxContentSize = Size[AvailableSpace]{Width: MaxContent(), Height: MaxContent()}
var minContentSize = Size[AvailableSpace]{Width: MinContent(), Height: MinContent()}

// Dimension resolution (Taffy's MaybeResolve / ResolveOrZero).

// maybeResolve resolves d against ctx: auto is none, a percentage of an
// unknown context is none.
func (d Dimension) maybeResolve(ctx optF32) optF32 {
	switch d.Kind {
	case DimLength:
		return some(d.Value)
	case DimPercent:
		if ctx.isNone() {
			return none
		}
		return some(float32(ctx) * d.Value)
	}
	return none
}

func (d Dimension) resolveOrZero(ctx optF32) float32 { return d.maybeResolve(ctx).unwrapOr(0) }

// resolveToOption resolves d against a definite context (auto is none).
func (d Dimension) resolveToOption(ctx float32) optF32 { return d.maybeResolve(some(ctx)) }

func resolveSize(s Size[Dimension], ctx Size[optF32]) Size[optF32] {
	return Size[optF32]{Width: s.Width.maybeResolve(ctx.Width), Height: s.Height.maybeResolve(ctx.Height)}
}

func resolveSizeOrZero(s Size[Dimension], ctx Size[optF32]) Size[float32] {
	return Size[float32]{Width: s.Width.resolveOrZero(ctx.Width), Height: s.Height.resolveOrZero(ctx.Height)}
}

// resolveRectOrZero resolves all four edges against the same context (CSS
// resolves percentage padding/border/margin against the inline size).
func resolveRectOrZero(r Rect[Dimension], ctx optF32) Rect[float32] {
	return Rect[float32]{
		Left:   r.Left.resolveOrZero(ctx),
		Right:  r.Right.resolveOrZero(ctx),
		Top:    r.Top.resolveOrZero(ctx),
		Bottom: r.Bottom.resolveOrZero(ctx),
	}
}

// QuantizeBorderWidth snaps a resolved border width to integer physical pixels
// under ADR-137 Q5=A (CSS Values 4 / Blink Chrome 109+):
// w <= 0 -> 0; w > 0 -> max(1, floor(float64(w) * float64(scale))).
// It returns both the snapped logical width and the exact integer physical
// width so callers never suffer float32 round-trip truncation at non-power-of-two
// scales.
func QuantizeBorderWidth(w, scale float32) (logical float32, phys int32) {
	if !(w > 0) {
		if math.IsNaN(float64(w)) {
			return 0, 0
		}
		return w, 0
	}
	if !(scale > 0) || math.IsInf(float64(scale), 0) {
		return w, 0
	}
	s := float64(scale)
	scaled := math.Floor(float64(w) * s)
	switch {
	case scaled < 1:
		phys = 1
	case scaled > math.MaxInt32:
		phys = math.MaxInt32
	default:
		phys = int32(scaled)
	}
	return float32(float64(phys) / s), phys
}

// resolveBorder resolves all four border edges against ctx and, when scale > 0,
// quantizes each edge to integer physical pixels (ADR-137 Q5=A).
// It returns the resolved logical border and the exact integer physical border
// widths (zero when scale <= 0).
func resolveBorder(r Rect[Dimension], ctx optF32, scale float32) (Rect[float32], Rect[int32]) {
	raw := resolveRectOrZero(r, ctx)
	if !(scale > 0) || math.IsInf(float64(scale), 0) {
		return raw, Rect[int32]{}
	}
	var logical Rect[float32]
	var physical Rect[int32]
	logical.Left, physical.Left = QuantizeBorderWidth(raw.Left, scale)
	logical.Right, physical.Right = QuantizeBorderWidth(raw.Right, scale)
	logical.Top, physical.Top = QuantizeBorderWidth(raw.Top, scale)
	logical.Bottom, physical.Bottom = QuantizeBorderWidth(raw.Bottom, scale)
	return logical, physical
}

// roundPhysCoord rounds a viewport-relative coordinate in float64 to the
// nearest integer physical pixel, rounding halves toward +inf to match roundf.
func roundPhysCoord(v, scale float64) int32 {
	r := math.Floor(v*scale + 0.5)
	if math.IsNaN(r) {
		return 0
	}
	if r < math.MinInt32 {
		return math.MinInt32
	}
	if r > math.MaxInt32 {
		return math.MaxInt32
	}
	return int32(r)
}

// ensureSliceLen extends s to at least n elements while reusing capacity and
// zeroing newly exposed elements so stale values never leak across Reset.
func ensureSliceLen[T any](s []T, n int) []T {
	if len(s) >= n {
		return s
	}
	if cap(s) >= n {
		old := len(s)
		s = s[:n]
		clear(s[old:])
		return s
	}
	next := make([]T, n, max(n, cap(s)*2))
	copy(next, s)
	return next
}

// roundf rounds to the nearest integer, rounding halves up (towards +inf),
// like Taffy's util::sys::round: `(value + 0.5).floor()` in f32 arithmetic.
func roundf(v float32) float32 { return float32(math.Floor(float64(v + 0.5))) }

var (
	posInf32 = float32(math.Inf(1))
	negInf32 = float32(math.Inf(-1))
)

func absf(v float32) float32 {
	if v < 0 {
		return -v
	}
	return v
}

func isFinite(v float32) bool {
	return !math.IsNaN(float64(v)) && !math.IsInf(float64(v), 0)
}

func f32BitEq(a, b float32) bool {
	if a != a && b != b {
		return true
	}
	return math.Float32bits(a) == math.Float32bits(b)
}

func optBitEq(a, b optF32) bool {
	if a.isNone() && b.isNone() {
		return true
	}
	if a.isNone() || b.isNone() {
		return false
	}
	return math.Float32bits(float32(a)) == math.Float32bits(float32(b))
}

func sizeBitEq(a, b Size[float32]) bool {
	return f32BitEq(a.Width, b.Width) && f32BitEq(a.Height, b.Height)
}

func pointBitEq(a, b Point[float32]) bool {
	return f32BitEq(a.X, b.X) && f32BitEq(a.Y, b.Y)
}

func rectBitEq(a, b Rect[float32]) bool {
	return f32BitEq(a.Left, b.Left) &&
		f32BitEq(a.Right, b.Right) &&
		f32BitEq(a.Top, b.Top) &&
		f32BitEq(a.Bottom, b.Bottom)
}

func nodeLayoutBitEq(a, b nodeLayout) bool {
	return a.order == b.order &&
		pointBitEq(a.location, b.location) &&
		sizeBitEq(a.size, b.size) &&
		rectBitEq(a.scrollableOverflowRect, b.scrollableOverflowRect) &&
		sizeBitEq(a.scrollbarSize, b.scrollbarSize) &&
		rectBitEq(a.border, b.border) &&
		rectBitEq(a.padding, b.padding) &&
		rectBitEq(a.margin, b.margin)
}

func availBitEq(a, b AvailableSpace) bool {
	return a.Kind == b.Kind && (a.Kind != AvailableDefinite || f32BitEq(a.Value, b.Value))
}

func availSizeBitEq(a, b Size[AvailableSpace]) bool {
	return availBitEq(a.Width, b.Width) && availBitEq(a.Height, b.Height)
}
