package paint

import (
	"image"
	"math"
)

// Operation is one fill or stroke of a path: the input of rasterization
// before any geometry is computed. Its Bounds and Key only walk the path's
// commands, so a painter can cull it and look up cached pixels without
// flattening or stroking; Shape computes the outline on a cache miss.
type Operation struct {
	Path      *Path
	Transform Transform
	// Stroke is the stroke style, or nil to fill the path.
	Stroke *StrokeStyle
	// StrokeInUserSpace indicates Stroke is in user coordinates before
	// Transform, so anisotropic scaling or skewing transforms the stroke shape.
	StrokeInUserSpace bool
	// FillRule selects how filled paths (when Stroke is nil) determine interior
	// pixels. Ignored when Stroke is non-nil.
	FillRule FillRule
	Paint    Paint
	// Tolerance is the flattening tolerance in pixels (see Flatten).
	Tolerance float64
	// ClipPolys optionally restricts rasterization to the intersection of
	// convex polygons in physical pixels.
	ClipPolys [][]Pt

	// DerivedCache optionally caches unexpanded local control-point bounds and
	// command-loop intermediate hashes for immutable paths identified by PathID.
	DerivedCache *PathDerivedCache
	PathID       uint64
	// ForceUncached bypasses cache lookup/storage while still recording fallback
	// and command scan statistics on DerivedCache when PathID != 0.
	ForceUncached bool
}

// Bounds returns a box, in physical pixels, containing every pixel the
// operation covers: the transformed end and control points (a Bézier curve
// lies within the convex hull of its control points), the bounding box of
// each arc's circle/ellipse, and for strokes that box grown by Outset. ok is
// false when the operation draws nothing: an empty path, a coordinate that is
// not finite, or a stroke width that is not positive and finite.
func (o *Operation) Bounds() (lo, hi Pt, ok bool) {
	if o.Path == nil || !o.Transform.Finite() {
		return Pt{}, Pt{}, false
	}
	growX, growY := 0.0, 0.0
	if o.Stroke != nil {
		outset, ok := o.Stroke.Outset()
		if !ok {
			return Pt{}, Pt{}, false
		}
		if o.StrokeInUserSpace {
			rx, ry := o.Transform.LinearRadii()
			growX, growY = outset*rx, outset*ry
		} else {
			growX, growY = outset, outset
		}
	}
	c := o.DerivedCache
	id := o.PathID
	if c != nil && !c.disabled && id != 0 && len(o.Path.verbs) >= c.threshold() {
		if scale, tx, ty, ok := o.derivedBoundsDynamicEligible(); ok {
			scaleTag := uint8(scale)
			slot, hit := c.lookup(id, scaleTag)
			if hit && slot.qual == derivedQualDisqualified {
				c.stats.BoundsFallbacks++
				return o.boundsUncached(growX, growY, c)
			}
			if hit && slot.qual == derivedQualOK && slot.hasBounds {
				c.stats.BoundsHits++
				// Strict P0-1 equivalence order: local -> translate -> outset -> clip.
				lo = Pt{slot.rawLoX + tx, slot.rawLoY + ty}
				hi = Pt{slot.rawHiX + tx, slot.rawHiY + ty}
				lo = Pt{lo.X - growX, lo.Y - growY}
				hi = Pt{hi.X + growX, hi.Y + growY}
				return ClipBounds(o.ClipPolys, lo, hi)
			}
			return o.boundsColdAndCache(c, id, scaleTag, scale, tx, ty, growX, growY, slot)
		}
		c.stats.BoundsFallbacks++
		return o.boundsUncached(growX, growY, c)
	}
	return o.boundsUncached(growX, growY, nil)
}

func (o *Operation) derivedBoundsDynamicEligible() (scale, tx, ty float64, ok bool) {
	if o.ForceUncached || o.StrokeInUserSpace || len(o.ClipPolys) > 0 {
		return 0, 0, 0, false
	}
	if o.Stroke != nil {
		if len(o.Stroke.Dash) > 0 {
			return 0, 0, 0, false
		}
		outset, ok := o.Stroke.Outset()
		if !ok || math.Abs(outset) > derivedCacheMaxCoord || !onGrid2Neg32(outset) {
			return 0, 0, 0, false
		}
	} else if o.FillRule != FillNonZero {
		return 0, 0, 0, false
	}
	scale, tx, ty, ok = o.Transform.IsUniformScale()
	if !ok || (scale != 1 && scale != 2) || !isSafeIntCoord(tx) || !isSafeIntCoord(ty) {
		return 0, 0, 0, false
	}
	return scale, tx, ty, true
}

func (o *Operation) boundsUncached(growX, growY float64, c *PathDerivedCache) (lo, hi Pt, ok bool) {
	if c != nil && !c.disabled && o.PathID != 0 {
		c.stats.CommandScans += uint64(len(o.Path.verbs))
	}
	t := o.Transform
	rx, ry := t.LinearRadii()
	lo = Pt{math.Inf(1), math.Inf(1)}
	hi = Pt{math.Inf(-1), math.Inf(-1)}
	add := func(x, y, radX, radY float64) {
		lo.X, lo.Y = min(lo.X, x-radX), min(lo.Y, y-radY)
		hi.X, hi.Y = max(hi.X, x+radX), max(hi.Y, y+radY)
	}
	a := o.Path.args
	for _, v := range o.Path.verbs {
		n := 0
		switch v {
		case vMove, vLine:
			n = 2
		case vQuad:
			n = 4
		case vCubic:
			n = 6
		case vArc:
			cPt := t.Apply(float64(a[0]), float64(a[1]))
			r := max(float64(a[2]), 0)
			add(cPt.X, cPt.Y, r*rx, r*ry)
			if !finite(float64(a[3])) || !finite(float64(a[4])) {
				return Pt{}, Pt{}, false
			}
			a = a[5:]
			continue
		}
		for i := 0; i < n; i += 2 {
			p := t.Apply(float64(a[i]), float64(a[i+1]))
			add(p.X, p.Y, 0, 0)
		}
		a = a[n:]
	}
	if !(hi.X >= lo.X && hi.Y >= lo.Y) || !finite(lo.X) || !finite(lo.Y) || !finite(hi.X) || !finite(hi.Y) {
		return Pt{}, Pt{}, false
	}
	lo = Pt{lo.X - growX, lo.Y - growY}
	hi = Pt{hi.X + growX, hi.Y + growY}
	return ClipBounds(o.ClipPolys, lo, hi)
}

func (o *Operation) boundsColdAndCache(c *PathDerivedCache, id uint64, scaleTag uint8, scale, tx, ty, growX, growY float64, existingSlot *derivedPathSlot) (lo, hi Pt, ok bool) {
	c.stats.BoundsMisses++
	c.stats.CommandScans += uint64(len(o.Path.verbs))
	t := o.Transform
	rx, ry := t.LinearRadii()
	rawLo := Pt{math.Inf(1), math.Inf(1)}
	rawHi := Pt{math.Inf(-1), math.Inf(-1)}
	lo = Pt{math.Inf(1), math.Inf(1)}
	hi = Pt{math.Inf(-1), math.Inf(-1)}
	eligible := true
	a := o.Path.args
	for _, v := range o.Path.verbs {
		n := 0
		switch v {
		case vMove, vLine:
			n = 2
		case vQuad:
			n = 4
		case vCubic:
			n = 6
		case vArc:
			eligible = false
			cPt := t.Apply(float64(a[0]), float64(a[1]))
			r := max(float64(a[2]), 0)
			lo.X, lo.Y = min(lo.X, cPt.X-r*rx), min(lo.Y, cPt.Y-r*ry)
			hi.X, hi.Y = max(hi.X, cPt.X+r*rx), max(hi.Y, cPt.Y+r*ry)
			if !finite(float64(a[3])) || !finite(float64(a[4])) {
				c.recordBounds(existingSlot, id, scaleTag, derivedQualDisqualified, Pt{}, Pt{})
				return Pt{}, Pt{}, false
			}
			a = a[5:]
			continue
		}
		for i := 0; i < n; i += 2 {
			fx, fy := float64(a[i]), float64(a[i+1])
			if eligible {
				lx, ly := fx*scale, fy*scale
				if !coordInSafeGrid(fx, lx) || !coordInSafeGrid(fy, ly) {
					eligible = false
				} else {
					rawLo.X, rawLo.Y = min(rawLo.X, lx), min(rawLo.Y, ly)
					rawHi.X, rawHi.Y = max(rawHi.X, lx), max(rawHi.Y, ly)
				}
			}
			p := t.Apply(fx, fy)
			lo.X, lo.Y = min(lo.X, p.X), min(lo.Y, p.Y)
			hi.X, hi.Y = max(hi.X, p.X), max(hi.Y, p.Y)
		}
		a = a[n:]
	}
	if !(hi.X >= lo.X && hi.Y >= lo.Y) || !finite(lo.X) || !finite(lo.Y) || !finite(hi.X) || !finite(hi.Y) {
		c.recordBounds(existingSlot, id, scaleTag, derivedQualDisqualified, Pt{}, Pt{})
		return Pt{}, Pt{}, false
	}
	if eligible {
		c.recordBounds(existingSlot, id, scaleTag, derivedQualOK, rawLo, rawHi)
		lo = Pt{rawLo.X + tx, rawLo.Y + ty}
		hi = Pt{rawHi.X + tx, rawHi.Y + ty}
	} else {
		c.recordBounds(existingSlot, id, scaleTag, derivedQualDisqualified, Pt{}, Pt{})
	}
	lo = Pt{lo.X - growX, lo.Y - growY}
	hi = Pt{hi.X + growX, hi.Y + growY}
	return ClipBounds(o.ClipPolys, lo, hi)
}

// ClipBounds intersects the axis-aligned box [lo, hi] with the bounding boxes
// of every polygon in clipPolys. ok is false when any polygon has fewer than 3
// vertices, contains a non-finite coordinate, or yields an empty intersection.
func ClipBounds(clipPolys [][]Pt, lo, hi Pt) (Pt, Pt, bool) {
	for _, poly := range clipPolys {
		if len(poly) < 3 {
			return Pt{}, Pt{}, false
		}
		pLo := Pt{math.Inf(1), math.Inf(1)}
		pHi := Pt{math.Inf(-1), math.Inf(-1)}
		for _, pt := range poly {
			if !finite(pt.X) || !finite(pt.Y) {
				return Pt{}, Pt{}, false
			}
			pLo.X, pLo.Y = min(pLo.X, pt.X), min(pLo.Y, pt.Y)
			pHi.X, pHi.Y = max(pHi.X, pt.X), max(pHi.Y, pt.Y)
		}
		lo.X, lo.Y = max(lo.X, pLo.X), max(lo.Y, pLo.Y)
		hi.X, hi.Y = min(hi.X, pHi.X), min(hi.Y, pHi.Y)
		if !(hi.X > lo.X && hi.Y > lo.Y) {
			return Pt{}, Pt{}, false
		}
	}
	return lo, hi, true
}

// Outset returns how far a stroke's outline reaches beyond the points of
// its contours: half the width, times MiterLimit for miter joins (a miter
// is cut where it would exceed that) and times √2 for square caps (the
// corners of the square). ok is false when the width is not positive and
// finite, so Stroke draws nothing.
func (st *StrokeStyle) Outset() (d float64, ok bool) {
	if !(st.Width > 0) || math.IsInf(st.Width, 0) {
		return 0, false
	}
	f := 1.0
	if st.Join == JoinMiter {
		f = max(1.0, st.effectiveMiterLimit())
	}
	if st.Cap == CapSquare {
		f = max(f, math.Sqrt2)
	}
	return st.Width / 2 * f, true
}

// Shape flattens the path and returns the area to rasterize: the fill
// area, or the stroke outline. ok is false when a coordinate is not
// finite.
func (o *Operation) Shape() (*Shape, bool) {
	if o.Stroke != nil && o.StrokeInUserSpace {
		if !o.Transform.Finite() {
			return nil, false
		}
		tol := o.Tolerance
		if !(tol > 0) {
			tol = 0.25
		}
		maxScale := o.Transform.MaxScale()
		userTol := tol
		if maxScale > 0 {
			// Keep the pixel tolerance even at high zoom. Flatten limits
			// work per curve, and a zero tolerance would reset it to 0.25.
			userTol = max(math.SmallestNonzeroFloat64, tol/maxScale)
		}
		cs, ok := flatten(o.Path, Transform{Scale: 1}, userTol, o.Stroke.Width/2)
		if !ok {
			return nil, false
		}
		s := strokePath(cs, *o.Stroke, userTol, o.strokeEps(maxScale))
		for i := range s.Pts {
			s.Pts[i] = o.Transform.Apply(s.Pts[i].X, s.Pts[i].Y)
			if !finite(s.Pts[i].X) || !finite(s.Pts[i].Y) {
				return nil, false
			}
		}
		return s, true
	}
	var hw float64
	if o.Stroke != nil {
		hw = o.Stroke.Width / 2
	}
	cs, ok := flatten(o.Path, o.Transform, o.Tolerance, hw)
	if !ok {
		return nil, false
	}
	if o.Stroke != nil {
		return strokePath(cs, *o.Stroke, o.Tolerance, o.strokeEps(1)), true
	}
	return FillShapeWithRule(cs, o.FillRule), true
}

func isExactAxisAlignedRectPath(p *Path) bool {
	if p == nil || len(p.verbs) != 5 || len(p.args) != 8 ||
		p.verbs[0] != vMove || p.verbs[1] != vLine || p.verbs[2] != vLine || p.verbs[3] != vLine || p.verbs[4] != vClose {
		return false
	}
	x0, y0 := float64(p.args[0]), float64(p.args[1])
	x1, y1 := float64(p.args[2]), float64(p.args[3])
	x2, y2 := float64(p.args[4]), float64(p.args[5])
	x3, y3 := float64(p.args[6]), float64(p.args[7])
	if !finite(x0) || !finite(y0) || !finite(x1) || !finite(y1) ||
		!finite(x2) || !finite(y2) || !finite(x3) || !finite(y3) {
		return false
	}
	return (y1 == y0 && x1 != x0 && x2 == x1 && y2 != y1 && x3 == x0 && y3 == y2) ||
		(x1 == x0 && y1 != y0 && y2 == y1 && x2 != x1 && x3 == x2 && y3 == y0)
}

func (o *Operation) strokeEps(maxScale float64) float64 {
	if dashPattern(o.Stroke.Dash) == nil && isExactAxisAlignedRectPath(o.Path) {
		return math.SmallestNonzeroFloat64
	}
	if o.StrokeInUserSpace {
		return max(math.SmallestNonzeroFloat64, 1e-9/max(1, maxScale))
	}
	return 1e-9
}

// strokePath owns the freshly flattened contours. Dash phase restarts
// at each move, but the budget for dashes and gaps spans the whole path.
func strokePath(cs []Contour, st StrokeStyle, tol, eps float64) *Shape {
	if len(cs) < 2 || len(st.Dash) == 0 {
		return strokeWithEps(cs, st, tol, eps)
	}
	st.Dash = dashPattern(st.Dash)
	if st.Dash == nil {
		return strokeWithEps(cs, st, tol, eps)
	}
	var period float64
	for _, d := range st.Dash {
		period += d
	}
	first, initial, _ := dashStart(st.Dash, period, st.DashOffset)
	left := maxDashes
	if !(eps > 0) {
		eps = 1e-9
	}
	for i, c := range cs {
		// Match the outliner's walk, including a closing edge and partial
		// periods. Compact in place so the preflight needs no scratch.
		o := outliner{pts: c.Pts, eps: eps}
		pts := o.dedup(c.Pts, c.Closed)
		cs[i].Pts = pts
		if len(pts) < 2 {
			continue
		}
		idx, remain := first, initial
		left--
		for j := 1; j < len(pts) || c.Closed && j == len(pts); j++ {
			length := segmentLength(pts[j-1], pts[j%len(pts)])
			pos := 0.0
			for length-pos > remain && left >= 0 {
				left--
				pos += remain
				idx = (idx + 1) % len(st.Dash)
				remain = st.Dash[idx]
			}
			if left < 0 {
				s := strokeWithEps(cs[:i], st, tol, eps)
				st.Dash = nil
				strokeOutline(s, cs[i:], st, tol, eps)
				return s
			}
			remain -= length - pos
		}
	}
	return strokeWithEps(cs, st, tol, eps)
}

// Key identifies the pixels Rasterize(o.Shape(), r, o.Paint) produces,
// from the operation's input: the path in physical pixels relative to
// r.Min (1/64 pixel) plus unquantized local deltas, r's size,
// the stroke style or fill rule, the tolerance and the paint. Capped
// strokes also retain subpixel segment directions. The same
// operation moved by whole pixels together with its region keys the same.
func (o *Operation) Key(r image.Rectangle) uint64 { return o.key(r, true) }

// CoverageKey is Key without the paint: it identifies the coverage of the
// operation's outline relative to r.Min, such as the Tiles of the outline
// anchored at r.
func (o *Operation) CoverageKey(r image.Rectangle) uint64 { return o.key(r, false) }

func (o *Operation) key(r image.Rectangle, withPaint bool) uint64 {
	// H0 prefix: region size, tolerance, stroke/fill rules, 2x2 linear matrix, verb count.
	h := hasher(0x3c6ef372fe94f82b)
	ox, oy := float64(r.Min.X), float64(r.Min.Y)
	h.word(uint64(r.Dx())<<32 | uint64(uint32(r.Dy())))
	h.word(math.Float64bits(o.Tolerance))
	if st := o.Stroke; st != nil {
		h.word(1)
		if o.StrokeInUserSpace {
			h.word(1)
		} else {
			h.word(0)
		}
		h.word(math.Float64bits(normZero(st.Width)))
		h.word(uint64(st.Cap)<<8 | uint64(st.Join))
		h.word(math.Float64bits(normZero(st.DashOffset)))
		h.word(math.Float64bits(normZero(st.MiterLimit)))
		h.word(uint64(len(st.Dash)))
		for _, d := range st.Dash {
			h.word(math.Float64bits(normZero(d)))
		}
	} else {
		h.word(2 | uint64(o.FillRule)<<8)
	}
	t := o.Transform
	ma, mb, mc, md, _, _ := t.Matrix()
	h.word(math.Float64bits(ma))
	h.word(math.Float64bits(mb))
	h.word(math.Float64bits(mc))
	h.word(math.Float64bits(md))
	h.word(uint64(len(o.Path.verbs)))
	h0 := uint64(h)

	c := o.DerivedCache
	id := o.PathID
	if c != nil && !c.disabled && id != 0 && len(o.Path.verbs) >= c.threshold() {
		if rel, scaleTag, scale, ok := o.derivedHashDynamicEligible(r); ok {
			slot, hit := c.lookup(id, scaleTag)
			if hit && slot.qual == derivedQualDisqualified {
				c.stats.KeyFallbacks++
				c.stats.CommandScans += uint64(len(o.Path.verbs))
				h = o.keyH1Uncached(h, t, ox, oy)
				return o.keyFinishH2(h, ox, oy, withPaint)
			}
			if hit && slot.qual == derivedQualOK && slot.hasHash && slot.h0 == h0 && slot.matchesRel(rel) {
				c.stats.KeyHits++
				h = hasher(slot.h1)
				return o.keyFinishH2(h, ox, oy, withPaint)
			}
			return o.keyColdAndCache(h, h0, rel, ox, oy, withPaint, c, id, scaleTag, scale, slot, hit)
		}
		c.stats.KeyFallbacks++
		c.stats.CommandScans += uint64(len(o.Path.verbs))
	}

	h = o.keyH1Uncached(h, t, ox, oy)
	return o.keyFinishH2(h, ox, oy, withPaint)
}

func (o *Operation) derivedHashDynamicEligible(r image.Rectangle) (rel image.Rectangle, scaleTag uint8, scale float64, ok bool) {
	if o.ForceUncached || o.StrokeInUserSpace || len(o.ClipPolys) > 0 || !o.Transform.Finite() {
		return image.Rectangle{}, 0, 0, false
	}
	if o.Stroke != nil {
		if len(o.Stroke.Dash) > 0 {
			return image.Rectangle{}, 0, 0, false
		}
		outset, ok := o.Stroke.Outset()
		if !ok || math.Abs(outset) > derivedCacheMaxCoord || !onGrid2Neg32(outset) {
			return image.Rectangle{}, 0, 0, false
		}
	} else if o.FillRule != FillNonZero {
		return image.Rectangle{}, 0, 0, false
	}
	scale, tx, ty, ok := o.Transform.IsUniformScale()
	if !ok || (scale != 1 && scale != 2) || !isSafeIntCoord(tx) || !isSafeIntCoord(ty) {
		return image.Rectangle{}, 0, 0, false
	}
	if !isSafeIntCoord(float64(r.Min.X)) || !isSafeIntCoord(float64(r.Min.Y)) ||
		!fitsInt32(r.Max.X) || !fitsInt32(r.Max.Y) {
		return image.Rectangle{}, 0, 0, false
	}
	rel = r.Sub(image.Pt(int(tx), int(ty)))
	if !isSafeIntCoord(float64(rel.Min.X)) || !isSafeIntCoord(float64(rel.Min.Y)) ||
		!fitsInt32(rel.Min.X) || !fitsInt32(rel.Min.Y) || !fitsInt32(rel.Dx()) || !fitsInt32(rel.Dy()) {
		return image.Rectangle{}, 0, 0, false
	}
	return rel, uint8(scale), scale, true
}

func (o *Operation) keyColdAndCache(
	h hasher, h0 uint64, rel image.Rectangle, ox, oy float64, withPaint bool,
	c *PathDerivedCache, id uint64, scaleTag uint8, scale float64,
	existing *derivedPathSlot, hit bool,
) uint64 {
	c.stats.KeyMisses++
	c.stats.CommandScans += uint64(len(o.Path.verbs))
	if hit && existing.qual == derivedQualOK {
		h = o.keyH1Uncached(h, o.Transform, ox, oy)
		c.recordHash(existing, id, scaleTag, derivedQualOK, h0, uint64(h), rel)
		return o.keyFinishH2(h, ox, oy, withPaint)
	}
	var eligible bool
	h, eligible = o.keyH1Validated(h, o.Transform, ox, oy, scale)
	if eligible {
		c.recordHash(existing, id, scaleTag, derivedQualOK, h0, uint64(h), rel)
	} else {
		c.recordHash(existing, id, scaleTag, derivedQualDisqualified, 0, 0, image.Rectangle{})
	}
	return o.keyFinishH2(h, ox, oy, withPaint)
}

func (o *Operation) keyH1Uncached(h hasher, t Transform, ox, oy float64) hasher {
	a := o.Path.args
	var lastX, lastY float32
	havePoint := false
	for _, v := range o.Path.verbs {
		h.word(uint64(v))
		n := 0
		switch v {
		case vMove, vLine, vArc:
			n = 2
		case vQuad:
			n = 4
		case vCubic:
			n = 6
		}
		if v == vMove {
			havePoint = false
		}
		for i := 0; i < n; i += 2 {
			x, y := a[i], a[i+1]
			p := t.Apply(float64(x), float64(y))
			h.q(p.X, ox)
			h.q(p.Y, oy)
			// The linear transform is already in the key. Keep adjacent
			// vectors at path precision before applying the translation:
			// even a sub-grid segment determines a square cap's direction.
			if havePoint {
				dx, dy := x-lastX, y-lastY
				if dx == 0 {
					dx = 0
				}
				if dy == 0 {
					dy = 0
				}
				h.word(uint64(math.Float32bits(dx))<<32 | uint64(math.Float32bits(dy)))
			}
			lastX, lastY, havePoint = x, y, true
		}
		a = a[n:]
		if v == vArc {
			h.f32(a[0])
			h.f32(a[1])
			h.f32(a[2])
			a = a[3:]
		}
	}
	return h
}

func (o *Operation) keyH1Validated(h hasher, t Transform, ox, oy, scale float64) (hasher, bool) {
	a := o.Path.args
	var lastX, lastY float32
	havePoint := false
	anyPoint := false
	eligible := true
	for _, v := range o.Path.verbs {
		h.word(uint64(v))
		n := 0
		switch v {
		case vMove, vLine:
			n = 2
		case vQuad:
			n = 4
		case vCubic:
			n = 6
		case vArc:
			n = 2
			eligible = false
		}
		if v == vMove {
			havePoint = false
		}
		for i := 0; i < n; i += 2 {
			x, y := a[i], a[i+1]
			anyPoint = true
			if eligible {
				fx, fy := float64(x), float64(y)
				if !coordInSafeGrid(fx, fx*scale) || !coordInSafeGrid(fy, fy*scale) {
					eligible = false
				}
			}
			p := t.Apply(float64(x), float64(y))
			h.q(p.X, ox)
			h.q(p.Y, oy)
			if havePoint {
				dx, dy := x-lastX, y-lastY
				if dx == 0 {
					dx = 0
				}
				if dy == 0 {
					dy = 0
				}
				h.word(uint64(math.Float32bits(dx))<<32 | uint64(math.Float32bits(dy)))
			}
			lastX, lastY, havePoint = x, y, true
		}
		a = a[n:]
		if v == vArc {
			h.f32(a[0])
			h.f32(a[1])
			h.f32(a[2])
			a = a[3:]
		}
	}
	return h, eligible && anyPoint
}

func (o *Operation) keyFinishH2(h hasher, ox, oy float64, withPaint bool) uint64 {
	// H2 suffix: ClipPolys and Paint/coverage tag.
	h.word(uint64(len(o.ClipPolys)))
	for _, poly := range o.ClipPolys {
		h.word(uint64(len(poly)))
		for _, pt := range poly {
			h.q(pt.X, ox)
			h.q(pt.Y, oy)
		}
	}
	if withPaint {
		h.paint(o.Paint, ox, oy)
	} else {
		h.word(3)
	}
	return h.sum()
}
