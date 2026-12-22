package core

// PaintStyleBuilder exposes only the 7 paint-safe properties allowed inside
// PaintBindings.Style callbacks, statically forbidding layout and state methods.
type PaintStyleBuilder struct {
	core resolvedStyle
}

// Background sets the background color (literal or semantic Theme Color).
func (p *PaintStyleBuilder) Background(c Color) *PaintStyleBuilder {
	p.core.setBg(c)
	return p
}

// BorderColor sets the border color (literal or semantic Theme Color).
func (p *PaintStyleBuilder) BorderColor(c Color) *PaintStyleBuilder {
	p.core.setBorderColor(c)
	return p
}

// TextColor sets the text color (literal or semantic Theme Color).
func (p *PaintStyleBuilder) TextColor(c Color) *PaintStyleBuilder {
	p.core.setTextColor(c)
	return p
}

// Opacity sets the group opacity clamped to [0, 1].
func (p *PaintStyleBuilder) Opacity(a float32) *PaintStyleBuilder {
	p.core.opacity = clamp01Finite(a)
	p.core.set[0] |= sOpacity
	return p
}

// ScaleEffect sets the paint-only scale factor; non-finite values normalize to 1 and negatives clamp to 0.
func (p *PaintStyleBuilder) ScaleEffect(scale float32) *PaintStyleBuilder {
	e := p.core.effects()
	e.scale = max(finiteOr(scale, 1), 0)
	p.core.setEffects(e)
	p.core.set[0] |= sScaleEffect
	return p
}

// RotationEffect sets the clockwise paint-only rotation angle in radians; non-finite values normalize to 0.
func (p *PaintStyleBuilder) RotationEffect(radians float32) *PaintStyleBuilder {
	e := p.core.effects()
	e.rotation = finiteOr(radians, 0)
	p.core.setEffects(e)
	p.core.set[0] |= sRotationEffect
	return p
}

// Underline sets the text underline style.
func (p *PaintStyleBuilder) Underline(u UnderlineStyle) *PaintStyleBuilder {
	p.core.underline = u
	p.core.set[0] |= sUnderline
	return p
}

// PaintBindings binds dynamic paint-only properties without rebuilding or laying out the tree.
type PaintBindings struct {
	Background     Source[Color]
	BorderColor    Source[Color]
	TextColor      Source[Color]
	Opacity        Source[float32]
	ScaleEffect    Source[float32]
	RotationEffect Source[float32]
	Style          func(at FrameClock, s *PaintStyleBuilder)
}

// isNilSource checks for untyped and typed-nil Source implementations without reflection.
func isNilSource[T any](src Source[T]) bool {
	return src == nil || src.isNilSource()
}

func (b PaintBindings) isEmpty() bool {
	return isNilSource(b.Background) &&
		isNilSource(b.BorderColor) &&
		isNilSource(b.TextColor) &&
		isNilSource(b.Opacity) &&
		isNilSource(b.ScaleEffect) &&
		isNilSource(b.RotationEffect) &&
		b.Style == nil
}

// evalPaintBindings reads all non-nil sources in b and applies materialized values onto dst.
// Any semantic Color values are resolved against th and stored with cleared colorTokens.
func evalPaintBindings(fc FrameClock, th *Theme, b PaintBindings, dst *resolvedStyle) {
	if dst == nil {
		return
	}
	if !isNilSource(b.Background) {
		dst.setBg(b.Background.readSource(fc).Resolve(th).Color())
	}
	if !isNilSource(b.BorderColor) {
		dst.setBorderColor(b.BorderColor.readSource(fc).Resolve(th).Color())
	}
	if !isNilSource(b.TextColor) {
		dst.setTextColor(b.TextColor.readSource(fc).Resolve(th).Color())
	}
	if !isNilSource(b.Opacity) {
		dst.opacity = clamp01Finite(b.Opacity.readSource(fc))
		dst.set[0] |= sOpacity
	}
	if !isNilSource(b.ScaleEffect) {
		e := dst.effects()
		e.scale = max(finiteOr(b.ScaleEffect.readSource(fc), 1), 0)
		dst.setEffects(e)
		dst.set[0] |= sScaleEffect
	}
	if !isNilSource(b.RotationEffect) {
		e := dst.effects()
		e.rotation = finiteOr(b.RotationEffect.readSource(fc), 0)
		dst.setEffects(e)
		dst.set[0] |= sRotationEffect
	}
	if b.Style != nil {
		var pb PaintStyleBuilder
		b.Style(fc, &pb)
		applyPaintStyleResult(th, &pb.core, dst)
	}
}

func applyPaintStyleResult(th *Theme, src, dst *resolvedStyle) {
	mask := src.set[0] & paintBindingAllowed
	if mask == 0 {
		return
	}
	if mask&sBg != 0 {
		dst.setBg(src.resolveBg(th).Color())
	}
	if mask&sBorderC != 0 {
		dst.setBorderColor(src.resolveBorderColor(th).Color())
	}
	if mask&sTextColor != 0 {
		dst.setTextColor(src.resolveTextColor(th).Color())
	}
	if mask&sOpacity != 0 {
		dst.opacity = src.opacity
		dst.set[0] |= sOpacity
	}
	if mask&(sScaleEffect|sRotationEffect) != 0 {
		e := dst.effects()
		se := src.effects()
		if mask&sScaleEffect != 0 {
			e.scale = se.scale
		}
		if mask&sRotationEffect != 0 {
			e.rotation = se.rotation
		}
		dst.setEffects(e)
		dst.set[0] |= mask & (sScaleEffect | sRotationEffect)
	}
	if mask&sUnderline != 0 {
		dst.underline = src.underline
		dst.set[0] |= sUnderline
	}
}
