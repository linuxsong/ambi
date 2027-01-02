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
		if scale, scaleBits, tx, ty, ok := o.derivedDynamicEligible(); ok {
			slot, hit := c.lookup(id, scaleBits)
			if hit && slot.qual == derivedQualDisqualified {
				c.stats.BoundsFallbacks++
				return o.boundsUncached(growX, growY, c)
			}
			if hit && slot.qual == derivedQualOK && slot.hasBounds {
				c.stats.BoundsHits++
				// Keep equivalence order: local -> translate -> outset -> clip.
				lo = Pt{slot.rawLoX + tx, slot.rawLoY + ty}
				hi = Pt{slot.rawHiX + tx, slot.rawHiY + ty}
				return expandAndClipBounds(o.ClipPolys, lo, hi, growX, growY)
			}
			return o.boundsColdAndCache(c, id, scaleBits, scale, tx, ty, growX, growY, slot)
		}
		c.stats.BoundsFallbacks++
		return o.boundsUncached(growX, growY, c)
	}
	return o.boundsUncached(growX, growY, nil)
}

func (o *Operation) derivedDynamicEligible() (scale float64, scaleBits uint64, tx, ty float64, ok bool) {
	if o.ForceUncached || o.StrokeInUserSpace || len(o.ClipPolys) > 0 || !o.Transform.Finite() {
		return 0, 0, 0, 0, false
	}
	if o.Stroke != nil {
		if len(o.Stroke.Dash) > 0 {
			return 0, 0, 0, 0, false
		}
		outset, ok := o.Stroke.Outset()
		if !ok || math.Abs(outset) > derivedCacheMaxCoord || !onGrid2Neg32(outset) {
			return 0, 0, 0, 0, false
		}
	} else if o.FillRule != FillNonZero {
		return 0, 0, 0, 0, false
	}
	scale, tx, ty, ok = o.Transform.IsUniformScale()
	if !ok || !isSafeDerivedScale(scale) || !isSafeIntCoord(tx) || !isSafeIntCoord(ty) {
		return 0, 0, 0, 0, false
	}
	return scale, math.Float64bits(scale), tx, ty, true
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
			if !finite(float64(a[0])) || !finite(float64(a[1])) || !finite(float64(a[2])) ||
				!finite(float64(a[3])) || !finite(float64(a[4])) {
				return Pt{}, Pt{}, false
			}
			cPt := t.Apply(float64(a[0]), float64(a[1]))
			r := max(float64(a[2]), 0)
			add(cPt.X, cPt.Y, r*rx, r*ry)
			a = a[5:]
			continue
		}
		for i := 0; i < n; i += 2 {
			p := t.Apply(float64(a[i]), float64(a[i+1]))
			add(p.X, p.Y, 0, 0)
		}
		a = a[n:]
	}
	return expandAndClipBounds(o.ClipPolys, lo, hi, growX, growY)
}

func (o *Operation) boundsColdAndCache(c *PathDerivedCache, id, scaleBits uint64, scale, tx, ty, growX, growY float64, existingSlot *derivedPathSlot) (lo, hi Pt, ok bool) {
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
			if !finite(float64(a[0])) || !finite(float64(a[1])) || !finite(float64(a[2])) ||
				!finite(float64(a[3])) || !finite(float64(a[4])) {
				c.recordBounds(existingSlot, id, scaleBits, derivedQualDisqualified, Pt{}, Pt{})
				return Pt{}, Pt{}, false
			}
			cPt := t.Apply(float64(a[0]), float64(a[1]))
			r := max(float64(a[2]), 0)
			lo.X, lo.Y = min(lo.X, cPt.X-r*rx), min(lo.Y, cPt.Y-r*ry)
			hi.X, hi.Y = max(hi.X, cPt.X+r*rx), max(hi.Y, cPt.Y+r*ry)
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
		c.recordBounds(existingSlot, id, scaleBits, derivedQualDisqualified, Pt{}, Pt{})
		return Pt{}, Pt{}, false
	}
	if eligible {
		c.recordBounds(existingSlot, id, scaleBits, derivedQualOK, rawLo, rawHi)
		lo = Pt{rawLo.X + tx, rawLo.Y + ty}
		hi = Pt{rawHi.X + tx, rawHi.Y + ty}
	} else {
		c.recordBounds(existingSlot, id, scaleBits, derivedQualDisqualified, Pt{}, Pt{})
	}
	return expandAndClipBounds(o.ClipPolys, lo, hi, growX, growY)
}

func expandAndClipBounds(clipPolys [][]Pt, lo, hi Pt, growX, growY float64) (Pt, Pt, bool) {
	if !(hi.X >= lo.X && hi.Y >= lo.Y) || !finite(lo.X) || !finite(lo.Y) || !finite(hi.X) || !finite(hi.Y) ||
		!finite(growX) || !finite(growY) || growX < 0 || growY < 0 {
		return Pt{}, Pt{}, false
	}
	lo = Pt{lo.X - growX, lo.Y - growY}
	hi = Pt{hi.X + growX, hi.Y + growY}
	if !finite(lo.X) || !finite(lo.Y) || !finite(hi.X) || !finite(hi.Y) {
		return Pt{}, Pt{}, false
	}
	return ClipBounds(clipPolys, lo, hi)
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
	d = st.Width / 2 * f
	if !finite(d) {
		return 0, false
	}
	return d, true
}

// Shape flattens the path and returns the area to rasterize: the fill
// area, or the stroke outline. When ClipPolys is set, oversized arcs may be
// clipped against the intersection of the clip polygon bounds. ok is false
// when a coordinate is not finite.
func (o *Operation) Shape() (*Shape, bool) {
	return o.shape(image.Rectangle{})
}

// ShapeClipped is like Shape, additionally clipping oversized arcs against an
// inflated view of r (in physical pixels) so rasterization inside r preserves
// chord tolerance, fill winding, and dash phase even for multi-million-pixel
// circles and ellipses.
//
// Callers sharing a cache keyed by Key(r) or CoverageKey(r) must consistently
// populate that cache with either Shape or ShapeClipped(r), rather than mixing
// both within the same cache domain.
func (o *Operation) ShapeClipped(r image.Rectangle) (*Shape, bool) {
	return o.shape(r)
}

func (o *Operation) shape(clipRect image.Rectangle) (*Shape, bool) {
	if o.Stroke != nil && o.StrokeInUserSpace {
		return o.shapeUserStroke(clipRect)
	}
	if o.Stroke != nil && !hasValidDash(o.Stroke.Dash) && isExactAxisAlignedRectPath(o.Path) {
		return o.strokeExactAxisAlignedRect()
	}
	var hw float64
	trackSmooth := false
	hasDash := false
	if o.Stroke != nil {
		hw = o.Stroke.Width / 2
		trackSmooth = o.Stroke.Join != JoinRound
		hasDash = hasValidDash(o.Stroke.Dash)
	}
	var clipPtr *box
	if clipBox, ok := o.computeFlattenClip(clipRect, false); ok {
		clipPtr = &clipBox
	}
	cs, dashSkips, ok := flattenClipped(o.Path, o.Transform, flattenOptions{
		tol:         o.Tolerance,
		hw:          hw,
		trackSmooth: trackSmooth,
		stroke:      o.Stroke != nil,
		trackDash:   hasDash,
	}, clipPtr)
	if !ok {
		return nil, false
	}
	if o.Stroke != nil {
		return strokePath(cs, dashSkips, *o.Stroke, o.Tolerance, o.strokeEps(1)), true
	}
	return FillShapeWithRule(cs, o.FillRule), true
}

func (o *Operation) shapeUserStroke(clipRect image.Rectangle) (*Shape, bool) {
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
	var clipPtr *box
	if clipBox, ok := o.computeFlattenClip(clipRect, true); ok {
		clipPtr = &clipBox
	}
	cs, dashSkips, ok := flattenClipped(o.Path, Transform{Scale: 1}, flattenOptions{
		tol:         userTol,
		hw:          o.Stroke.Width / 2,
		trackSmooth: o.Stroke.Join != JoinRound,
		stroke:      true,
		trackDash:   hasValidDash(o.Stroke.Dash),
	}, clipPtr)
	if !ok {
		return nil, false
	}
	s := strokePath(cs, dashSkips, *o.Stroke, userTol, o.strokeEps(maxScale))
	for i := range s.Pts {
		s.Pts[i] = o.Transform.Apply(s.Pts[i].X, s.Pts[i].Y)
		if !finite(s.Pts[i].X) || !finite(s.Pts[i].Y) {
			return nil, false
		}
	}
	return s, true
}

// strokeExactAxisAlignedRect strokes a solid device-space axis-aligned
// rectangle in translation-free local coordinates anchored at Transform(x0, y0),
// then shifts the outline back so sub-ULP sides (e.g., 2^-48 px) are not
// swallowed by large translations before corner directions are computed.
func (o *Operation) strokeExactAxisAlignedRect() (*Shape, bool) {
	if !o.Transform.Finite() {
		return nil, false
	}
	x0, y0 := float64(o.Path.args[0]), float64(o.Path.args[1])
	anchor := o.Transform.Apply(x0, y0)
	if !finite(anchor.X) || !finite(anchor.Y) {
		return nil, false
	}
	lin := o.Transform
	lin.DX, lin.DY = 0, 0
	var pts [4]Pt
	pts[0] = Pt{0, 0}
	for i := 1; i < 4; i++ {
		q := lin.Apply(float64(o.Path.args[2*i])-x0, float64(o.Path.args[2*i+1])-y0)
		if !finite(q.X) || !finite(q.Y) || !finite(anchor.X+q.X) || !finite(anchor.Y+q.Y) {
			return nil, false
		}
		pts[i] = q
	}
	cs := [1]Contour{{Pts: pts[:], Closed: true}}
	s := strokeWithEps(cs[:], nil, *o.Stroke, o.Tolerance, math.SmallestNonzeroFloat64)
	for i := range s.Pts {
		s.Pts[i].X += anchor.X
		s.Pts[i].Y += anchor.Y
		if !finite(s.Pts[i].X) || !finite(s.Pts[i].Y) {
			return nil, false
		}
	}
	return s, true
}

func baseClipBox(r image.Rectangle, clipPolys [][]Pt) (box, bool) {
	if !r.Empty() {
		lo := Pt{float64(r.Min.X), float64(r.Min.Y)}
		hi := Pt{float64(r.Max.X), float64(r.Max.Y)}
		if len(clipPolys) > 0 {
			if cLo, cHi, ok := ClipBounds(clipPolys, lo, hi); ok {
				lo, hi = cLo, cHi
			}
		}
		b := box{lo.X, lo.Y, hi.X, hi.Y}
		return b, boxValid(b)
	}
	if len(clipPolys) == 0 {
		return box{}, false
	}
	lo, hi, ok := ClipBounds(clipPolys, Pt{-math.MaxFloat64, -math.MaxFloat64}, Pt{math.MaxFloat64, math.MaxFloat64})
	if !ok {
		return box{}, false
	}
	b := box{lo.X, lo.Y, hi.X, hi.Y}
	return b, boxValid(b)
}

func inverseTransformBox(t Transform, phys box) (box, bool) {
	a, b, c, d, tx, ty := t.Matrix()
	ux, uy, vx, vy, s1, s2, detUV, ok := normalizeMatrix2x2(a, b, c, d)
	if !ok {
		return box{}, false
	}
	corners := [4]Pt{
		{phys.x0, phys.y0},
		{phys.x1, phys.y0},
		{phys.x1, phys.y1},
		{phys.x0, phys.y1},
	}
	out := box{math.Inf(1), math.Inf(1), math.Inf(-1), math.Inf(-1)}
	for _, pt := range corners {
		dx, dy := pt.X-tx, pt.Y-ty
		qx := (vy*(dx/s1) - vx*(dy/s1)) / detUV
		qy := (-uy*(dx/s2) + ux*(dy/s2)) / detUV
		if !finite(qx) || !finite(qy) {
			return box{}, false
		}
		out.x0, out.y0 = min(out.x0, qx), min(out.y0, qy)
		out.x1, out.y1 = max(out.x1, qx), max(out.y1, qy)
	}
	return out, boxValid(out)
}

func (o *Operation) computeFlattenClip(r image.Rectangle, userSpace bool) (box, bool) {
	b, ok := baseClipBox(r, o.ClipPolys)
	if !ok {
		return box{}, false
	}
	const aaPad = 2.0
	var outset float64
	if o.Stroke != nil {
		d, okOut := o.Stroke.Outset()
		if !okOut {
			// Never clip arcs with a zeroed outset when stroke width/miter overflows.
			return box{}, false
		}
		outset = d
	}
	if !userSpace {
		pad := outset + aaPad
		b = box{b.x0 - pad, b.y0 - pad, b.x1 + pad, b.y1 + pad}
		return b, boxValid(b)
	}
	phys := box{b.x0 - aaPad, b.y0 - aaPad, b.x1 + aaPad, b.y1 + aaPad}
	if !boxValid(phys) {
		return box{}, false
	}
	ub, ok := inverseTransformBox(o.Transform, phys)
	if !ok {
		return box{}, false
	}
	ub = box{ub.x0 - outset, ub.y0 - outset, ub.x1 + outset, ub.y1 + outset}
	return ub, boxValid(ub)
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
	if !hasValidDash(o.Stroke.Dash) && isExactAxisAlignedRectPath(o.Path) {
		return math.SmallestNonzeroFloat64
	}
	if o.StrokeInUserSpace {
		return max(math.SmallestNonzeroFloat64, 1e-9/max(1, maxScale))
	}
	return 1e-9
}

// strokePath owns the freshly flattened contours. Dash phase restarts
// at each move, but the budget for dashes and gaps spans the whole path.
func strokePath(cs []Contour, dashSkips []float64, st StrokeStyle, tol, eps float64) *Shape {
	if len(cs) < 2 || len(st.Dash) == 0 {
		return strokeWithEps(cs, dashSkips, st, tol, eps)
	}
	var dashInline [inlineDashEntries]float64
	st.Dash = dashPattern(st.Dash, &dashInline)
	if st.Dash == nil {
		return strokeWithEps(cs, dashSkips, st, tol, eps)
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
		o := outliner{pts: c.Pts, smooth: c.Smooth, eps: eps}
		pts, smooth := o.dedup(c.Pts, c.Smooth, c.Closed)
		cs[i].Pts, cs[i].Smooth = pts, smooth
		if len(pts) < 2 {
			continue
		}
		idx, remain := first, initial
		if i < len(dashSkips) && dashSkips[i] != 0 {
			idx, remain, _ = dashStartWithSkip(st.Dash, period, st.DashOffset, dashSkips[i])
		}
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
				var prefixSkips []float64
				if len(dashSkips) > 0 {
					prefixSkips = dashSkips[:min(i, len(dashSkips))]
				}
				s := strokeWithEps(cs[:i], prefixSkips, st, tol, eps)
				st.Dash = nil
				strokeOutline(s, cs[i:], nil, st, tol, eps)
				return s
			}
			remain -= length - pos
		}
	}
	return strokeWithEps(cs, dashSkips, st, tol, eps)
}

// Key identifies the pixels Rasterize(o.Shape(), r, o.Paint) produces,
// from the operation's input: the path in physical pixels anchored at the
// floor of its first finite transformed point (1/64 pixel) plus unquantized
// local deltas, r's size and offset from that anchor, the stroke style or
// fill rule, the tolerance, clip polygons and the paint. Capped strokes also
// retain subpixel segment directions. The same operation moved by whole pixels
// together with its region keys the same.
func (o *Operation) Key(r image.Rectangle) uint64 { return o.key(r, true) }

// CoverageKey is Key without the paint: it identifies the coverage of the
// operation's outline relative to r.Min, such as the Tiles of the outline
// anchored at r.
func (o *Operation) CoverageKey(r image.Rectangle) uint64 { return o.key(r, false) }

func (o *Operation) key(r image.Rectangle, withPaint bool) uint64 {
	// H0 prefix: tolerance, stroke/fill rules, 2x2 linear matrix, verb count.
	h := hasher(0x3c6ef372fe94f82b)
	ox, oy := float64(r.Min.X), float64(r.Min.Y)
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
		h.dash(st.Dash)
	} else {
		h.word(2 | uint64(o.FillRule)<<8)
	}
	t := o.Transform
	ma, mb, mc, md, _, _ := t.Matrix()
	h.word(math.Float64bits(ma))
	h.word(math.Float64bits(mb))
	h.word(math.Float64bits(mc))
	h.word(math.Float64bits(md))
	if o.Path == nil {
		h.word(0)
		return o.keyFinishH2(h, r, ox, oy, ox, oy, withPaint)
	}
	h.word(uint64(len(o.Path.verbs)))
	h0 := uint64(h)

	c := o.DerivedCache
	id := o.PathID
	if c != nil && !c.disabled && id != 0 && len(o.Path.verbs) >= c.threshold() {
		if k, done := o.keyWithDerivedCache(h, h0, r, ox, oy, withPaint, c, id); done {
			return k
		}
	}

	anchorX, anchorY := o.resolveKeyAnchor(t, ox, oy)
	h, _ = o.hashPathH1(h, t, anchorX, anchorY, 0)
	return o.keyFinishH2(h, r, anchorX, anchorY, ox, oy, withPaint)
}

const maxKeyRefSpan = 1e9

func keyAnchorNearOrigin(refX, refY, ox, oy float64) bool {
	return math.Abs(refX-ox) <= maxKeyRefSpan && math.Abs(refY-oy) <= maxKeyRefSpan
}

func (o *Operation) resolveKeyAnchor(t Transform, ox, oy float64) (float64, float64) {
	refX, refY, _, _, _ := o.firstFinitePointRef(t)
	if !keyAnchorNearOrigin(refX, refY, ox, oy) {
		return ox, oy
	}
	return refX, refY
}

func (o *Operation) keyWithDerivedCache(
	h hasher, h0 uint64, r image.Rectangle, ox, oy float64, withPaint bool,
	c *PathDerivedCache, id uint64,
) (uint64, bool) {
	scale, scaleBits, tx, ty, ok := o.derivedDynamicEligible()
	if !ok {
		c.stats.KeyFallbacks++
		c.stats.CommandScans += uint64(len(o.Path.verbs))
		return 0, false
	}
	slot, hit := c.lookup(id, scaleBits)
	if hit && slot.qual == derivedQualDisqualified {
		c.stats.KeyFallbacks++
		c.stats.CommandScans += uint64(len(o.Path.verbs))
		return 0, false
	}
	if hit && slot.qual == derivedQualOK && slot.hasHash && slot.h0 == h0 {
		refX := float64(slot.localRefX) + tx
		refY := float64(slot.localRefY) + ty
		if keyAnchorNearOrigin(refX, refY, ox, oy) {
			c.stats.KeyHits++
			return o.keyFinishH2(hasher(slot.h1), r, refX, refY, ox, oy, withPaint), true
		}
		c.stats.KeyFallbacks++
		c.stats.CommandScans += uint64(len(o.Path.verbs))
		return 0, false
	}
	return o.keyColdAndCache(h, h0, r, ox, oy, withPaint, c, id, scaleBits, scale, slot, hit)
}

func (o *Operation) keyColdAndCache(
	h hasher, h0 uint64, r image.Rectangle, ox, oy float64, withPaint bool,
	c *PathDerivedCache, id, scaleBits uint64, scale float64,
	existing *derivedPathSlot, hit bool,
) (uint64, bool) {
	refX, refY, p0LocalX, p0LocalY, hasRef := o.firstFinitePointRef(o.Transform)
	if !keyAnchorNearOrigin(refX, refY, ox, oy) {
		c.stats.KeyFallbacks++
		c.stats.CommandScans += uint64(len(o.Path.verbs))
		return 0, false
	}
	c.stats.KeyMisses++
	c.stats.CommandScans += uint64(len(o.Path.verbs))
	var eligible bool
	if hit && existing.qual == derivedQualOK {
		h, _ = o.hashPathH1(h, o.Transform, refX, refY, 0)
		eligible = true
	} else {
		h, eligible = o.hashPathH1(h, o.Transform, refX, refY, scale)
	}
	if eligible && hasRef {
		if localRefX, localRefY, ok := computeLocalRef(p0LocalX, p0LocalY, scale); ok {
			c.recordHash(existing, id, scaleBits, derivedQualOK, h0, uint64(h), localRefX, localRefY)
			return o.keyFinishH2(h, r, refX, refY, ox, oy, withPaint), true
		}
	}
	c.recordHash(existing, id, scaleBits, derivedQualDisqualified, 0, 0, 0, 0)
	return o.keyFinishH2(h, r, refX, refY, ox, oy, withPaint), true
}

func verbPointCount(v verb) int {
	switch v {
	case vMove, vLine, vArc:
		return 2
	case vQuad:
		return 4
	case vCubic:
		return 6
	default:
		return 0
	}
}

// firstFinitePointRef locates the first finite transformed vertex in path
// command order and returns floor(p) together with its local user coordinates.
func (o *Operation) firstFinitePointRef(t Transform) (refX, refY, localX, localY float64, ok bool) {
	a := o.Path.args
	for _, v := range o.Path.verbs {
		n := verbPointCount(v)
		for i := 0; i < n; i += 2 {
			fx, fy := float64(a[i]), float64(a[i+1])
			p := t.Apply(fx, fy)
			if finite(p.X) && finite(p.Y) {
				return math.Floor(p.X), math.Floor(p.Y), fx, fy, true
			}
		}
		a = a[n:]
		if v == vArc {
			a = a[3:]
		}
	}
	return 0, 0, 0, 0, false
}

func computeLocalRef(p0LocalX, p0LocalY, scale float64) (int32, int32, bool) {
	lx, ly := p0LocalX*scale, p0LocalY*scale
	if !coordInSafeGrid(p0LocalX, lx) || !coordInSafeGrid(p0LocalY, ly) {
		return 0, 0, false
	}
	fx, fy := math.Floor(lx), math.Floor(ly)
	if !finite(fx) || !finite(fy) || fx < math.MinInt32 || fx > math.MaxInt32 || fy < math.MinInt32 || fy > math.MaxInt32 {
		return 0, 0, false
	}
	return int32(fx), int32(fy), true
}

func feedH1Point(h hasher, t Transform, refX, refY, validateScale float64, x, y, lastX, lastY float32, havePoint, eligible bool) (hasher, bool) {
	if validateScale > 0 && eligible {
		fx, fy := float64(x), float64(y)
		eligible = coordInSafeGrid(fx, fx*validateScale) && coordInSafeGrid(fy, fy*validateScale)
	}
	p := t.Apply(float64(x), float64(y))
	h.q(p.X, refX)
	h.q(p.Y, refY)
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
	return h, eligible
}

func (o *Operation) hashPathH1(h hasher, t Transform, refX, refY, validateScale float64) (hasher, bool) {
	a := o.Path.args
	var lastX, lastY float32
	havePoint := false
	anyPoint := false
	eligible := true
	for _, v := range o.Path.verbs {
		h.word(uint64(v))
		if v == vArc {
			eligible = false
		}
		if v == vMove {
			havePoint = false
		}
		n := verbPointCount(v)
		for i := 0; i < n; i += 2 {
			x, y := a[i], a[i+1]
			anyPoint = true
			h, eligible = feedH1Point(h, t, refX, refY, validateScale, x, y, lastX, lastY, havePoint, eligible)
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

func (o *Operation) keyFinishH2(h hasher, r image.Rectangle, refX, refY, ox, oy float64, withPaint bool) uint64 {
	// H2 suffix: region size, offset relative to the floor(p0) anchor,
	// ClipPolys (relative to r.Min) and Paint/coverage tag.
	h.word(uint64(r.Dx()))
	h.word(uint64(r.Dy()))
	h.q(ox, refX)
	h.q(oy, refY)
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
