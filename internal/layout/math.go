// Ported from Taffy (MIT), commit 0064bd5, src/util/math.rs,
// src/util/resolve.rs, src/geometry.rs and src/style/available_space.rs.

package layout

import "math"

// optF64 is Taffy's Option<f64>, encoded as a float64 where NaN means None.
// The layout algorithm never produces NaN from valid input, so the encoding
// is unambiguous; measure results are sanitized before they enter it.
type optF64 float64

var (
	nan32 = float32(math.NaN())
	nan64 = math.NaN()
)

// none is the empty option.
var none = optF64(nan64)

func some(v float64) optF64 { return optF64(v) }

func (o optF64) isSome() bool { return o == o } //nolint:gocritic // dupSubExpr: IEEE 754 NaN check for Option<f64>
func (o optF64) isNone() bool { return o != o } //nolint:gocritic // dupSubExpr: IEEE 754 NaN check for Option<f64>

func (o optF64) unwrapOr(d float64) float64 {
	if o.isNone() {
		return d
	}
	return float64(o)
}

func (o optF64) or(b optF64) optF64 {
	if o.isSome() {
		return o
	}
	return b
}

func optEq(a, b optF64) bool {
	return (a.isNone() && b.isNone()) || a == b
}

func optSizeEq(a, b Size[optF64]) bool {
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

// f64Max and f64Min follow Rust's f64::max/min (a NaN operand is ignored).
func f64Max(a, b float64) float64 {
	if a != a {
		return b
	}
	if b != b || a > b {
		return a
	}
	return b
}

func f64Min(a, b float64) float64 {
	if a != a {
		return b
	}
	if b != b || a < b {
		return a
	}
	return b
}

// MaybeMath for Option<f64> (self) and Option<f64> or f64 (rhs). A plain f64
// rhs behaves like Some(rhs).

func (o optF64) maybeMin(r optF64) optF64 {
	if o.isNone() || r.isNone() {
		return o
	}
	return some(f64Min(float64(o), float64(r)))
}

func (o optF64) maybeMax(r optF64) optF64 {
	if o.isNone() || r.isNone() {
		return o
	}
	return some(f64Max(float64(o), float64(r)))
}

func (o optF64) maybeClamp(lo, hi optF64) optF64 {
	if o.isNone() {
		return o
	}
	return some(maybeClampF(float64(o), lo, hi))
}

func (o optF64) maybeAdd(r optF64) optF64 {
	if o.isNone() || r.isNone() {
		return o
	}
	return o + r
}

func (o optF64) maybeSub(r optF64) optF64 {
	if o.isNone() || r.isNone() {
		return o
	}
	return o - r
}

// MaybeMath for f64 (self) and Option<f64> (rhs).

func maybeMinF(l float64, r optF64) float64 {
	if r.isNone() {
		return l
	}
	return f64Min(l, float64(r))
}

func maybeMaxF(l float64, r optF64) float64 {
	if r.isNone() {
		return l
	}
	return f64Max(l, float64(r))
}

func maybeClampF(v float64, lo, hi optF64) float64 {
	if hi.isSome() && !(v < float64(hi)) {
		v = float64(hi)
	}
	if lo.isSome() && !(v > float64(lo)) {
		v = float64(lo)
	}
	return v
}

// Size<Option<f64>> helpers.

var sizeNone = Size[optF64]{Width: none, Height: none}

func optSize(s Size[float64]) Size[optF64] {
	return Size[optF64]{Width: some(s.Width), Height: some(s.Height)}
}

func sizeOr(a, b Size[optF64]) Size[optF64] {
	return Size[optF64]{Width: a.Width.or(b.Width), Height: a.Height.or(b.Height)}
}

func sizeUnwrapOr(a Size[optF64], b Size[float64]) Size[float64] {
	return Size[float64]{Width: a.Width.unwrapOr(b.Width), Height: a.Height.unwrapOr(b.Height)}
}

func sizeMaybeAdd(a, b Size[optF64]) Size[optF64] {
	return Size[optF64]{Width: a.Width.maybeAdd(b.Width), Height: a.Height.maybeAdd(b.Height)}
}

func sizeMaybeSub(a, b Size[optF64]) Size[optF64] {
	return Size[optF64]{Width: a.Width.maybeSub(b.Width), Height: a.Height.maybeSub(b.Height)}
}

func sizeMaybeMax(a, b Size[optF64]) Size[optF64] {
	return Size[optF64]{Width: a.Width.maybeMax(b.Width), Height: a.Height.maybeMax(b.Height)}
}

func sizeMaybeClamp(a, lo, hi Size[optF64]) Size[optF64] {
	return Size[optF64]{Width: a.Width.maybeClamp(lo.Width, hi.Width), Height: a.Height.maybeClamp(lo.Height, hi.Height)}
}

func sizeMaybeClampF(a Size[float64], lo, hi Size[optF64]) Size[float64] {
	return Size[float64]{Width: maybeClampF(a.Width, lo.Width, hi.Width), Height: maybeClampF(a.Height, lo.Height, hi.Height)}
}

// isAspectRatioFinite reports whether an aspect-ratio-transferred dimension v
// stays finite in both float64 and logical float32 (scaled by effScale >= 1).
func isAspectRatioFinite(v, effScale float64) bool {
	if !isFinite64(v) {
		return false
	}
	limit := float64(math.MaxFloat32)
	if effScale > 1 {
		limit *= effScale
	}
	return math.Abs(v) <= limit
}

// maybeApplyAspectRatio fills in a missing axis from the other axis and the
// aspect ratio (width / height). Non-finite results or values overflowing
// logical float32 range are discarded so extreme ratios cannot poison optF64
// values or layout outputs.
func maybeApplyAspectRatio(s Size[optF64], aspectRatio optF64, effScale float64) Size[optF64] {
	if aspectRatio.isNone() {
		return s
	}
	ratio := float64(aspectRatio)
	switch {
	case s.Width.isSome() && s.Height.isNone():
		h := float64(s.Width) / ratio
		if !isAspectRatioFinite(h, effScale) {
			return s
		}
		return Size[optF64]{Width: s.Width, Height: some(h)}
	case s.Width.isNone() && s.Height.isSome():
		w := float64(s.Height) * ratio
		if !isAspectRatioFinite(w, effScale) {
			return s
		}
		return Size[optF64]{Width: some(w), Height: s.Height}
	}
	return s
}

// Size<f64> and Rect<f64> helpers.

func sizeAdd(a, b Size[float64]) Size[float64] {
	return Size[float64]{Width: a.Width + b.Width, Height: a.Height + b.Height}
}

func sizeSub(a, b Size[float64]) Size[float64] {
	return Size[float64]{Width: a.Width - b.Width, Height: a.Height - b.Height}
}

func rectAdd(a, b Rect[float64]) Rect[float64] {
	return Rect[float64]{Left: a.Left + b.Left, Right: a.Right + b.Right, Top: a.Top + b.Top, Bottom: a.Bottom + b.Bottom}
}

func horizontalAxisSum(r Rect[float64]) float64 { return r.Left + r.Right }
func verticalAxisSum(r Rect[float64]) float64   { return r.Top + r.Bottom }

func sumAxes(r Rect[float64]) Size[float64] {
	return Size[float64]{Width: r.Left + r.Right, Height: r.Top + r.Bottom}
}

func mainAxisSum(r Rect[float64], dir FlexDirection) float64 {
	if dir.isRow() {
		return r.Left + r.Right
	}
	return r.Top + r.Bottom
}

func crossAxisSum(r Rect[float64], dir FlexDirection) float64 {
	if dir.isRow() {
		return r.Top + r.Bottom
	}
	return r.Left + r.Right
}

// rectUnion returns the smallest rectangle containing a and b, interpreting
// the fields as edge coordinates.
func rectUnion(a, b Rect[float64]) Rect[float64] {
	return Rect[float64]{
		Left:   f64Min(a.Left, b.Left),
		Right:  f64Max(a.Right, b.Right),
		Top:    f64Min(a.Top, b.Top),
		Bottom: f64Max(a.Bottom, b.Bottom),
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

// availableSpace64 is the internal float64 representation of AvailableSpace
// used throughout the continuous physical/logical solver.
type availableSpace64 struct {
	Kind  AvailableKind
	Value float64
}

func definite64(v float64) availableSpace64 {
	return availableSpace64{Kind: AvailableDefinite, Value: v}
}

func minContent64() availableSpace64 { return availableSpace64{Kind: AvailableMinContent} }
func maxContent64() availableSpace64 { return availableSpace64{Kind: AvailableMaxContent} }

func (a availableSpace64) isDefinite() bool { return a.Kind == AvailableDefinite }

func availSpaceFromPublic(a AvailableSpace, scale float64) availableSpace64 {
	if a.Kind == AvailableDefinite {
		return availableSpace64{Kind: AvailableDefinite, Value: float64(a.Value) * scale}
	}
	return availableSpace64{Kind: a.Kind}
}

func availSizeFromPublic(s Size[AvailableSpace], scale float64) Size[availableSpace64] {
	return Size[availableSpace64]{
		Width:  availSpaceFromPublic(s.Width, scale),
		Height: availSpaceFromPublic(s.Height, scale),
	}
}

func availSpaceToPublic(a availableSpace64, scale float64) AvailableSpace {
	if a.Kind == AvailableDefinite {
		return AvailableSpace{Kind: AvailableDefinite, Value: float32(a.Value / scale)}
	}
	return AvailableSpace{Kind: a.Kind, Value: float32(a.Value)}
}

func (a availableSpace64) intoOption() optF64 {
	if a.Kind == AvailableDefinite {
		return some(a.Value)
	}
	return none
}

func (a availableSpace64) maybeSet(v optF64) availableSpace64 {
	if v.isSome() {
		return definite64(float64(v))
	}
	return a
}

// mapDefinite applies f to a definite value.
func (a availableSpace64) mapDefinite(f func(float64) float64) availableSpace64 {
	if a.Kind == AvailableDefinite {
		return definite64(f(a.Value))
	}
	return a
}

func (a availableSpace64) maybeSubF(r float64) availableSpace64 {
	if a.Kind == AvailableDefinite {
		return definite64(a.Value - r)
	}
	return a
}

func (a availableSpace64) maybeMaxF(r float64) availableSpace64 {
	if a.Kind == AvailableDefinite {
		return definite64(f64Max(a.Value, r))
	}
	return a
}

// maybeClamp clamps a definite value; min/max-content are unchanged.
func (a availableSpace64) maybeClamp(lo, hi optF64) availableSpace64 {
	if a.Kind == AvailableDefinite {
		return definite64(maybeClampF(a.Value, lo, hi))
	}
	return a
}

// maybeMax with an optional rhs: definite values are floored by rhs.
func (a availableSpace64) maybeMax(r optF64) availableSpace64 {
	if a.Kind == AvailableDefinite && r.isSome() {
		return definite64(f64Max(a.Value, float64(r)))
	}
	return a
}

// computeFreeSpace returns the free space remaining beyond usedSpace.
func (a availableSpace64) computeFreeSpace(usedSpace float64) float64 {
	switch a.Kind {
	case AvailableDefinite:
		return a.Value - usedSpace
	case AvailableMaxContent:
		return posInf64
	default:
		return 0
	}
}

func availSizeIntoOptions(s Size[availableSpace64]) Size[optF64] {
	return Size[optF64]{Width: s.Width.intoOption(), Height: s.Height.intoOption()}
}

var (
	maxContentSize   = Size[AvailableSpace]{Width: MaxContent(), Height: MaxContent()}
	maxContentSize64 = Size[availableSpace64]{Width: maxContent64(), Height: maxContent64()}
	minContentSize64 = Size[availableSpace64]{Width: minContent64(), Height: minContent64()}
)

// Dimension resolution (Taffy's MaybeResolve / ResolveOrZero).

// maybeResolve resolves d against ctx in the solver's continuous coordinate
// domain (scaled by effScale for DimLength): auto is none, a percentage of an
// unknown context is none. Percentages are stored in 0..100 CSS form.
func (d Dimension) maybeResolve(ctx optF64, effScale float64) optF64 {
	switch d.Kind {
	case DimLength:
		return some(float64(d.Value) * effScale)
	case DimPercent:
		if ctx.isNone() {
			return none
		}
		return some((float64(ctx) * float64(d.Value)) / 100)
	}
	return none
}

func (d Dimension) resolveOrZero(ctx optF64, effScale float64) float64 {
	return d.maybeResolve(ctx, effScale).unwrapOr(0)
}

// resolveToOption resolves d against a definite context (auto is none).
func (d Dimension) resolveToOption(ctx, effScale float64) optF64 {
	return d.maybeResolve(some(ctx), effScale)
}

func resolveSize(s Size[Dimension], ctx Size[optF64], effScale float64) Size[optF64] {
	return Size[optF64]{
		Width:  s.Width.maybeResolve(ctx.Width, effScale),
		Height: s.Height.maybeResolve(ctx.Height, effScale),
	}
}

func resolveSizeOrZero(s Size[Dimension], ctx Size[optF64], effScale float64) Size[float64] {
	return Size[float64]{
		Width:  s.Width.resolveOrZero(ctx.Width, effScale),
		Height: s.Height.resolveOrZero(ctx.Height, effScale),
	}
}

// resolveRectOrZero resolves all four edges against the same context (CSS
// resolves percentage padding/border/margin against the inline size).
func resolveRectOrZero(r Rect[Dimension], ctx optF64, effScale float64) Rect[float64] {
	return Rect[float64]{
		Left:   r.Left.resolveOrZero(ctx, effScale),
		Right:  r.Right.resolveOrZero(ctx, effScale),
		Top:    r.Top.resolveOrZero(ctx, effScale),
		Bottom: r.Bottom.resolveOrZero(ctx, effScale),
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

func quantizePhysBorderEdge(wPhys float64) (float64, int32) {
	if !(wPhys > 0) {
		if math.IsNaN(wPhys) {
			return 0, 0
		}
		return wPhys, 0
	}
	scaled := math.Floor(wPhys)
	var phys int32
	switch {
	case scaled < 1:
		phys = 1
	case scaled > math.MaxInt32:
		phys = math.MaxInt32
	default:
		phys = int32(scaled)
	}
	return float64(phys), phys
}

// resolveBorder resolves all four border edges against ctx and, when scale > 0,
// quantizes each edge directly to integer physical pixels (ADR-137 Q5=A)
// without dividing back through float32. When scale <= 0 (or non-finite), it
// resolves unquantized continuous logical widths with effScale = 1 and zero
// physical border widths.
func resolveBorder(r Rect[Dimension], ctx optF64, scale float32) (Rect[float64], Rect[int32]) {
	if !(scale > 0) || math.IsInf(float64(scale), 0) {
		return resolveRectOrZero(r, ctx, 1), Rect[int32]{}
	}
	raw := resolveRectOrZero(r, ctx, float64(scale))
	var solver Rect[float64]
	var physical Rect[int32]
	solver.Left, physical.Left = quantizePhysBorderEdge(raw.Left)
	solver.Right, physical.Right = quantizePhysBorderEdge(raw.Right)
	solver.Top, physical.Top = quantizePhysBorderEdge(raw.Top)
	solver.Bottom, physical.Bottom = quantizePhysBorderEdge(raw.Bottom)
	return solver, physical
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
	posInf64 = math.Inf(1)
	negInf64 = math.Inf(-1)
)

func absf(v float32) float32 {
	if v < 0 {
		return -v
	}
	return v
}

func abs64(v float64) float64 {
	if v < 0 {
		return -v
	}
	return v
}

func isFinite(v float32) bool {
	return !math.IsNaN(float64(v)) && !math.IsInf(float64(v), 0)
}

func isFinite64(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0)
}

func f32BitEq(a, b float32) bool {
	if a != a && b != b {
		return true
	}
	return math.Float32bits(a) == math.Float32bits(b)
}

func f64BitEq(a, b float64) bool {
	if a != a && b != b {
		return true
	}
	return math.Float64bits(a) == math.Float64bits(b)
}

func optBitEq(a, b optF64) bool {
	if a.isNone() && b.isNone() {
		return true
	}
	if a.isNone() || b.isNone() {
		return false
	}
	return math.Float64bits(float64(a)) == math.Float64bits(float64(b))
}

func sizeBitEq(a, b Size[float32]) bool {
	return f32BitEq(a.Width, b.Width) && f32BitEq(a.Height, b.Height)
}

func size64BitEq(a, b Size[float64]) bool {
	return f64BitEq(a.Width, b.Width) && f64BitEq(a.Height, b.Height)
}

func pointBitEq(a, b Point[float32]) bool {
	return f32BitEq(a.X, b.X) && f32BitEq(a.Y, b.Y)
}

func point64BitEq(a, b Point[float64]) bool {
	return f64BitEq(a.X, b.X) && f64BitEq(a.Y, b.Y)
}

func rectBitEq(a, b Rect[float32]) bool {
	return f32BitEq(a.Left, b.Left) &&
		f32BitEq(a.Right, b.Right) &&
		f32BitEq(a.Top, b.Top) &&
		f32BitEq(a.Bottom, b.Bottom)
}

func rect64BitEq(a, b Rect[float64]) bool {
	return f64BitEq(a.Left, b.Left) &&
		f64BitEq(a.Right, b.Right) &&
		f64BitEq(a.Top, b.Top) &&
		f64BitEq(a.Bottom, b.Bottom)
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

func nodeLayout64BitEq(a, b *nodeLayout64) bool {
	return a.order == b.order &&
		point64BitEq(a.location, b.location) &&
		size64BitEq(a.size, b.size) &&
		rect64BitEq(a.scrollableOverflowRect, b.scrollableOverflowRect) &&
		size64BitEq(a.scrollbarSize, b.scrollbarSize) &&
		rect64BitEq(a.border, b.border) &&
		rect64BitEq(a.padding, b.padding) &&
		rect64BitEq(a.margin, b.margin)
}

func availBitEq(a, b AvailableSpace) bool {
	return a.Kind == b.Kind && (a.Kind != AvailableDefinite || f32BitEq(a.Value, b.Value))
}

func availSizeBitEq(a, b Size[AvailableSpace]) bool {
	return availBitEq(a.Width, b.Width) && availBitEq(a.Height, b.Height)
}
