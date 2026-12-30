package layout

import (
	"math"
)

// PhysicalOverflowFlags reports which edges overflow a node's canonical
// Scrollport and what produced the overflow.
type PhysicalOverflowFlags uint16

const (
	PhysicalOverflowLeft PhysicalOverflowFlags = 1 << iota
	PhysicalOverflowRight
	PhysicalOverflowTop
	PhysicalOverflowBottom
	PhysicalOverflowSourceContent
	PhysicalOverflowSourceFlexViolation
)

// PhysicalOverflow describes a node's scrollable overflow relative to its
// canonical Scrollport in physical pixels.
type PhysicalOverflow struct {
	// Extent stores non-negative continuous float64 overflow past each
	// Scrollport edge in physical pixels. Aliased canonical edges yield 0.
	Extent Rect[float64]
	// Bounds stores the snapped viewport-relative union of the Scrollport and
	// overflowing content in integer physical pixels.
	Bounds PhysRect
	// PixelExtent stores non-negative quantized overflow past each snapped
	// Scrollport edge in integer physical pixels (saturating at math.MaxInt32).
	PixelExtent Rect[int32]
	// Flags reports the overflowing sides and their source classification.
	Flags PhysicalOverflowFlags
	// HasRealOverflow reports whether continuous overflow exceeds zero on any
	// side.
	HasRealOverflow bool
}

// PhysicalGeometry is the authoritative single-edge physical geometry of a
// node committed by the canonical float64 physical edge plan on rounded
// Computes (RoundingScale > 0).
type PhysicalGeometry struct {
	// BorderBox is the snapped outer border box in viewport-relative integer
	// physical pixels.
	BorderBox PhysRect
	// PaddingBox is BorderBox inset by BorderWidths (borders only).
	PaddingBox PhysRect
	// ContentBox is PaddingBox inset by resolved padding (borders and padding
	// only; scrollbar gutters are excluded separately in Scrollport).
	ContentBox PhysRect
	// Scrollport is ContentBox inset by any reserved scrollbar gutter
	// (inline-end for vertical scrolling, bottom for horizontal scrolling).
	Scrollport PhysRect
	// BorderWidths holds the quantized integer physical border widths
	// (ADR-137 Q5=A).
	BorderWidths Rect[int32]
	// Overflow reports continuous and quantized overflow against Scrollport.
	Overflow PhysicalOverflow
	// RoundingScale is the scale factor used to commit this geometry.
	RoundingScale float32
	// Generation is the per-node revision incremented whenever any committed
	// physical geometry field of this node changes.
	Generation uint64
}

// PhysicalGeometry returns id's committed canonical physical geometry.
// It returns (zero, false) for invalid, removed, hidden/collapsed, dirty
// (pending), unrounded (RoundingScale == 0), or coordinate-overflowed nodes.
func (t *Tree) PhysicalGeometry(id NodeID) (PhysicalGeometry, bool) {
	if !t.valid(id) || t.nodes[id].roundScale <= 0 || t.nodes[id].pending || int(id) >= len(t.physGeoms) {
		return PhysicalGeometry{}, false
	}
	e := &t.physGeoms[id]
	if !e.valid {
		return PhysicalGeometry{}, false
	}
	return e.geom, true
}

// PhysicalContentBox returns id's authoritative snapped ContentBox (inset by
// borders and padding only) and per-node commit Generation.
func (t *Tree) PhysicalContentBox(id NodeID) (PhysRect, uint64, bool) {
	g, ok := t.PhysicalGeometry(id)
	if !ok {
		return PhysRect{}, 0, false
	}
	return g.ContentBox, g.Generation, true
}

// edgeID identifies a canonical edge within a single physical commit pass.
// Zero is reserved as the invalid sentinel.
type edgeID uint32

const invalidEdgeID edgeID = 0

// physCoord represents a root-relative continuous edge coordinate without
// RoundingOrigin. Its exact physical pixel position is:
//
//	(origin + logic) * scale + phys
//
// Keeping logic (logical pixels) and phys (physical pixels, notably exact Q5=A
// integer border widths and fractional residuals) separate avoids
// phys -> phys/scale -> *scale round-trip drift at fractional DPIs.
type physCoord struct {
	logic float64
	phys  float64
}

func (c physCoord) bitEq(o physCoord) bool {
	return math.Float64bits(c.logic) == math.Float64bits(o.logic) &&
		math.Float64bits(c.phys) == math.Float64bits(o.phys)
}

func (c physCoord) toPhys(origin, scale float64) float64 {
	return (origin+c.logic)*scale + c.phys
}

type physSpan struct {
	logic float64
	phys  float64
}

func (s physSpan) toPhys(scale float64) float64 {
	return s.logic*scale + s.phys
}

func (s physSpan) scaleBy(factor float64) physSpan {
	return physSpan{logic: s.logic * factor, phys: s.phys * factor}
}

type edgeRecord struct {
	coord    physCoord
	pixel    int32
	overflow bool
}

type physBox struct {
	x0, y0, x1, y1 edgeID
}

type physEdgePlan struct {
	edges   []edgeRecord
	originX float64
	originY float64
	scale   float64
}

func (p *physEdgePlan) reset(buf []edgeRecord, origin Point[float32], scale float32) {
	buf = buf[:0]
	buf = append(buf, edgeRecord{})
	p.edges = buf
	p.originX = float64(origin.X)
	p.originY = float64(origin.Y)
	p.scale = float64(scale)
}

func (p *physEdgePlan) alias(id edgeID) edgeID {
	return id
}

func quantizePhysEdge(c physCoord, origin, scale float64) (int32, bool) {
	intPhys := math.Trunc(c.phys)
	fracPhys := c.phys - intPhys
	v := (origin+c.logic)*scale + fracPhys
	r := math.Floor(v+0.5) + intPhys
	if math.IsNaN(r) || math.IsInf(r, 0) || r < math.MinInt32 || r > math.MaxInt32 {
		return 0, true
	}
	return int32(r), false
}

func (p *physEdgePlan) newEdge(c physCoord, origin float64) edgeID {
	px, ovf := quantizePhysEdge(c, origin, p.scale)
	id := edgeID(len(p.edges))
	p.edges = append(p.edges, edgeRecord{coord: c, pixel: px, overflow: ovf})
	return id
}

func (p *physEdgePlan) newX(c physCoord) edgeID { return p.newEdge(c, p.originX) }
func (p *physEdgePlan) newY(c physCoord) edgeID { return p.newEdge(c, p.originY) }

func (p *physEdgePlan) addX(base edgeID, dLogic, dPhys float64) edgeID {
	if dLogic == 0 && dPhys == 0 {
		return p.alias(base)
	}
	bc := p.edges[base].coord
	return p.newX(physCoord{logic: bc.logic + dLogic, phys: bc.phys + dPhys})
}

func (p *physEdgePlan) addY(base edgeID, dLogic, dPhys float64) edgeID {
	if dLogic == 0 && dPhys == 0 {
		return p.alias(base)
	}
	bc := p.edges[base].coord
	return p.newY(physCoord{logic: bc.logic + dLogic, phys: bc.phys + dPhys})
}

func (p *physEdgePlan) addAxis(base edgeID, axis absoluteAxis, dLogic, dPhys float64) edgeID {
	if axis == absoluteAxisHorizontal {
		return p.addX(base, dLogic, dPhys)
	}
	return p.addY(base, dLogic, dPhys)
}

func (p *physEdgePlan) spanBetween(lo, hi edgeID) physSpan {
	a := p.edges[lo].coord
	b := p.edges[hi].coord
	return physSpan{logic: b.logic - a.logic, phys: b.phys - a.phys}
}

func (p *physEdgePlan) diffPhys(hi, lo edgeID) float64 {
	if hi == lo {
		return 0
	}
	a := p.edges[lo].coord
	b := p.edges[hi].coord
	return (b.logic-a.logic)*p.scale + (b.phys - a.phys)
}

func (p *physEdgePlan) coordLess(a, b edgeID) bool {
	if a == b {
		return false
	}
	return p.diffPhys(a, b) < 0
}

func (p *physEdgePlan) boxRect(b physBox) (PhysRect, bool) {
	ex0, ey0, ex1, ey1 := &p.edges[b.x0], &p.edges[b.y0], &p.edges[b.x1], &p.edges[b.y1]
	if ex0.overflow || ey0.overflow || ex1.overflow || ey1.overflow {
		return PhysRect{}, false
	}
	w := int64(ex1.pixel) - int64(ex0.pixel)
	h := int64(ey1.pixel) - int64(ey0.pixel)
	if w < 0 || h < 0 || w > math.MaxInt32 || h > math.MaxInt32 {
		return PhysRect{}, false
	}
	return PhysRect{X0: ex0.pixel, Y0: ey0.pixel, X1: ex1.pixel, Y1: ey1.pixel}, true
}

func (p *physEdgePlan) clampAxisPair(lo, hi edgeID, axis absoluteAxis) edgeID {
	_ = axis
	if p.edges[lo].overflow || p.edges[hi].overflow {
		return hi
	}
	if p.coordLess(hi, lo) || p.edges[hi].pixel < p.edges[lo].pixel {
		return p.alias(lo)
	}
	return hi
}

type physAxisExtents struct {
	hasX, hasY bool
	minX, maxX physCoord
	minY, maxY physCoord
	// When an extent equals the owning node's border-box edge, track it so
	// clean fits compare as exact zero even when a subtree commit is skipped.
	minXFromBox, maxXFromBox bool
	minYFromBox, maxYFromBox bool
}

type physGeomEntry struct {
	geom         PhysicalGeometry
	valid        bool
	committed    bool
	lastBox      [4]physCoord
	lastOrigin   Point[float64]
	lastScale    float32
	lastOverflow physAxisExtents
}

func physGeomPayloadEq(a, b PhysicalGeometry) bool {
	return a.BorderBox == b.BorderBox &&
		a.PaddingBox == b.PaddingBox &&
		a.ContentBox == b.ContentBox &&
		a.Scrollport == b.Scrollport &&
		a.BorderWidths == b.BorderWidths &&
		a.RoundingScale == b.RoundingScale &&
		a.Overflow.Bounds == b.Overflow.Bounds &&
		a.Overflow.PixelExtent == b.Overflow.PixelExtent &&
		a.Overflow.Flags == b.Overflow.Flags &&
		a.Overflow.HasRealOverflow == b.Overflow.HasRealOverflow &&
		math.Float64bits(a.Overflow.Extent.Left) == math.Float64bits(b.Overflow.Extent.Left) &&
		math.Float64bits(a.Overflow.Extent.Right) == math.Float64bits(b.Overflow.Extent.Right) &&
		math.Float64bits(a.Overflow.Extent.Top) == math.Float64bits(b.Overflow.Extent.Top) &&
		math.Float64bits(a.Overflow.Extent.Bottom) == math.Float64bits(b.Overflow.Extent.Bottom)
}

func physExtentsBitEq(a, b physAxisExtents) bool {
	return a.hasX == b.hasX && a.hasY == b.hasY &&
		a.minXFromBox == b.minXFromBox && a.maxXFromBox == b.maxXFromBox &&
		a.minYFromBox == b.minYFromBox && a.maxYFromBox == b.maxYFromBox &&
		a.minX.bitEq(b.minX) && a.maxX.bitEq(b.maxX) &&
		a.minY.bitEq(b.minY) && a.maxY.bitEq(b.maxY)
}

func physGeomEntryEq(a, b physGeomEntry) bool {
	return a.valid == b.valid &&
		a.committed == b.committed &&
		a.lastScale == b.lastScale &&
		a.lastOrigin == b.lastOrigin &&
		a.lastBox[0].bitEq(b.lastBox[0]) &&
		a.lastBox[1].bitEq(b.lastBox[1]) &&
		a.lastBox[2].bitEq(b.lastBox[2]) &&
		a.lastBox[3].bitEq(b.lastBox[3]) &&
		physExtentsBitEq(a.lastOverflow, b.lastOverflow) &&
		a.geom.Generation == b.geom.Generation &&
		physGeomPayloadEq(a.geom, b.geom)
}

type physGeomUndoEntry struct {
	id   NodeID
	prev physGeomEntry
}

type physPlanKind uint8

const (
	physPlanNone physPlanKind = iota
	physPlanHidden
	physPlanLeaf
	physPlanFlex
	physPlanGrid
)

type physSizeKind uint8

const (
	physSizeTarget physSizeKind = iota
	physSizeExactBorderBox
	physSizeExactContentBox
	physSizePercent
	physSizePaddingBorder
)

type physSizeSpec struct {
	kind    physSizeKind
	value   float32 // target size, exact logical length, or percentage factor
	percent float32
}

type physRootSpec struct {
	root        NodeID
	isOOF       bool
	icbSize     Size[float32]
	oof         physOOFPlan
	location    Point[float32]
	widthSpec   physSizeSpec
	heightSpec  physSizeSpec
	padding     Rect[float32]
	physBorder  Rect[int32]
	isRTL       bool
	availWidth  optF32
	hasAvailW   bool
	availHeight optF32
	hasAvailH   bool
	relInset    Point[float32]
}

type physNodePlan struct {
	kind            physPlanKind
	valid           bool
	dirty           bool
	subtreeDirty    bool
	padding         Rect[float32]
	physBorder      Rect[int32]
	scrollbarGutter Point[float32]
	overflow        Point[Overflow]
	isRTL           bool
	// Leaf payload.
	measuredSize   Size[float32]
	widthFitsKnown bool
	heightFitsKwn  bool
	// Container index into Tree.physContainers (-1 when unused).
	containerIdx int32
}

type physContainerPlan struct {
	// Flex payload.
	dir               FlexDirection
	isWrap            bool
	isWrapReverse     bool
	justifyContent    AlignContent
	alignContent      AlignContent
	gap               Size[float32]
	crossDefinite     bool
	isScrollContainer bool
	flexLines         []physFlexLine
	flexItems         []physFlexItem
	// Grid payload.
	gridColCounts      trackCounts
	gridRowCounts      trackCounts
	gridJustifyContent AlignContent
	gridAlignContent   AlignContent
	gridColFreeSpace   float32
	gridRowFreeSpace   float32
	gridColEmptyOffset float32
	gridRowEmptyOffset float32
	gridColNumTracks   int
	gridRowNumTracks   int
	gridCols           []physTrackPlan
	gridRows           []physTrackPlan
	gridItems          []physGridItemPlan
	// Shared out-of-flow payload.
	oofItems []physOOFPlan
}

type physFlexLine struct {
	itemStart       int
	itemCount       int
	crossSize       float32
	offsetCross     float32
	gapMain         float32
	freeSpace       float32
	autoMarginCount int
	autoMarginValue float32
	closedFree      bool
	isGrowing       bool
	isShrinking     bool
	hadMinViolation bool
	hadMaxViolation bool
	factorSum       float64
	scaledShrinkSum float64
}

type physFlexItem struct {
	node            NodeID
	padding         Rect[float32]
	physBorder      Rect[int32]
	margin          Rect[float32]
	marginIsAuto    Rect[bool]
	relInset        Size[float32]
	flexBasis       float32
	innerFlexBasis  float32
	flexGrow        float32
	flexShrink      float32
	targetMain      float32
	targetCross     float32
	minMain         float32
	maxMain         float32
	hasMinMain      bool
	hasMaxMain      bool
	minMainIsPB     bool
	mainSpec        physSizeSpec
	crossSpec       physSizeSpec
	offsetMain      float32
	offsetCross     float32
	isStretched     bool
	finalPassFree   bool
	hadMinViolation bool
	hadMaxViolation bool
	overflow        Point[Overflow]
	reverseInline   bool
}

type physTrackPlan struct {
	baseSize    float32
	preFlexBase float32
	alignOffset float32
	flexFactor  float32
	isGutter    bool
	isCollapsed bool
	isFree      bool
}

type physGridItemPlan struct {
	node           NodeID
	padding        Rect[float32]
	physBorder     Rect[int32]
	margin         Rect[optF32]
	colIndexes     line[uint16]
	rowIndexes     line[uint16]
	horizAlign     AlignItems
	vertAlign      AlignItems
	widthSpec      physSizeSpec
	heightSpec     physSizeSpec
	stretchX       bool
	stretchY       bool
	targetSize     Size[float32]
	baselineShim   float32
	relInset       Point[float32]
	overflow       Point[Overflow]
	reverseInline  bool
	isBaselineItem bool
}

type physOOFPlan struct {
	node           NodeID
	isGrid         bool
	gridRow        Line[GridPlacement]
	gridColumn     Line[GridPlacement]
	inset          Rect[optF32]
	margin         Rect[optF32]
	size           Size[float32]
	widthSpec      physSizeSpec
	heightSpec     physSizeSpec
	stretchX       bool
	stretchY       bool
	staticPosition Point[axisStaticPosition]
	justifySelf    AlignItems
	alignSelf      AlignItems
	isScrollX      bool
	isScrollY      bool
	isRTL          bool
	overflow       Point[Overflow]
	reverseInline  bool
}

// physOverflowAcc accumulates continuous physical extents against a node's
// Scrollport (and inner padding-box scrollport for OOF children).
type physOverflowAcc struct {
	scrollport    physBox
	scrollInner   physBox
	minX          physCoord
	maxX          physCoord
	minY          physCoord
	maxY          physCoord
	minXEdge      edgeID
	maxXEdge      edgeID
	minYEdge      edgeID
	maxYEdge      edgeID
	minXFromSP    bool
	maxXFromSP    bool
	minYFromSP    bool
	maxYFromSP    bool
	childMinX     physCoord
	childMaxX     physCoord
	childMinY     physCoord
	childMaxY     physCoord
	childMinXEdge edgeID
	childMaxXEdge edgeID
	childMinYEdge edgeID
	childMaxYEdge edgeID
	childHasX     bool
	childHasY     bool
	// Track child overflow relative to scrollport (in-flow) vs scrollInner (OOF).
	leftOvf       float64
	rightOvf      float64
	topOvf        float64
	bottomOvf     float64
	flexViolation bool
}

func (a *physOverflowAcc) init(p *physEdgePlan, sp, scrollInner physBox) {
	*a = physOverflowAcc{
		scrollport:    sp,
		scrollInner:   scrollInner,
		minX:          p.edges[sp.x0].coord,
		maxX:          p.edges[sp.x1].coord,
		minY:          p.edges[sp.y0].coord,
		maxY:          p.edges[sp.y1].coord,
		minXEdge:      sp.x0,
		maxXEdge:      sp.x1,
		minYEdge:      sp.y0,
		maxYEdge:      sp.y1,
		minXFromSP:    true,
		maxXFromSP:    true,
		minYFromSP:    true,
		maxYFromSP:    true,
		childMinX:     p.edges[sp.x0].coord,
		childMaxX:     p.edges[sp.x1].coord,
		childMinY:     p.edges[sp.y0].coord,
		childMaxY:     p.edges[sp.y1].coord,
		childMinXEdge: sp.x0,
		childMaxXEdge: sp.x1,
		childMinYEdge: sp.y0,
		childMaxYEdge: sp.y1,
	}
}

func (a *physOverflowAcc) foldEdgeMin(p *physEdgePlan, refEdge edgeID, refCoord physCoord, candEdge edgeID, candCoord physCoord, cur *float64, boxMin *physCoord, boxMinEdge *edgeID, fromSP *bool) {
	if candEdge != invalidEdgeID && candEdge == refEdge {
		return
	}
	diff := (refCoord.logic-candCoord.logic)*p.scale + (refCoord.phys - candCoord.phys)
	if diff > 0 {
		if diff > *cur {
			*cur = diff
		}
		if candEdge != invalidEdgeID && candEdge == *boxMinEdge {
			return
		}
		bDiff := (boxMin.logic-candCoord.logic)*p.scale + (boxMin.phys - candCoord.phys)
		if bDiff > 0 {
			*boxMin = candCoord
			*boxMinEdge = candEdge
			*fromSP = false
		}
	}
}

func (a *physOverflowAcc) foldEdgeMax(p *physEdgePlan, refEdge edgeID, refCoord physCoord, candEdge edgeID, candCoord physCoord, cur *float64, boxMax *physCoord, boxMaxEdge *edgeID, fromSP *bool) {
	if candEdge != invalidEdgeID && candEdge == refEdge {
		return
	}
	diff := (candCoord.logic-refCoord.logic)*p.scale + (candCoord.phys - refCoord.phys)
	if diff > 0 {
		if diff > *cur {
			*cur = diff
		}
		if candEdge != invalidEdgeID && candEdge == *boxMaxEdge {
			return
		}
		bDiff := (candCoord.logic-boxMax.logic)*p.scale + (candCoord.phys - boxMax.phys)
		if bDiff > 0 {
			*boxMax = candCoord
			*boxMaxEdge = candEdge
			*fromSP = false
		}
	}
}

func (a *physOverflowAcc) foldChild(p *physEdgePlan, childBox physBox, childExt physAxisExtents, isOOF bool) {
	ref := a.scrollport
	if isOOF {
		ref = a.scrollInner
	}
	if childExt.hasX {
		minC, maxC := childExt.minX, childExt.maxX
		minE, maxE := invalidEdgeID, invalidEdgeID
		if childExt.minXFromBox {
			minE = childBox.x0
			minC = p.edges[childBox.x0].coord
		}
		if childExt.maxXFromBox {
			maxE = childBox.x1
			maxC = p.edges[childBox.x1].coord
		}
		a.foldEdgeMin(p, ref.x0, p.edges[ref.x0].coord, minE, minC, &a.leftOvf, &a.minX, &a.minXEdge, &a.minXFromSP)
		a.foldEdgeMax(p, ref.x1, p.edges[ref.x1].coord, maxE, maxC, &a.rightOvf, &a.maxX, &a.maxXEdge, &a.maxXFromSP)
		if !a.childHasX {
			a.childHasX = true
			a.childMinX, a.childMinXEdge = minC, minE
			a.childMaxX, a.childMaxXEdge = maxC, maxE
		} else {
			if (a.childMinX.logic-minC.logic)*p.scale+(a.childMinX.phys-minC.phys) > 0 {
				a.childMinX, a.childMinXEdge = minC, minE
			}
			if (maxC.logic-a.childMaxX.logic)*p.scale+(maxC.phys-a.childMaxX.phys) > 0 {
				a.childMaxX, a.childMaxXEdge = maxC, maxE
			}
		}
	}
	if childExt.hasY {
		minC, maxC := childExt.minY, childExt.maxY
		minE, maxE := invalidEdgeID, invalidEdgeID
		if childExt.minYFromBox {
			minE = childBox.y0
			minC = p.edges[childBox.y0].coord
		}
		if childExt.maxYFromBox {
			maxE = childBox.y1
			maxC = p.edges[childBox.y1].coord
		}
		a.foldEdgeMin(p, ref.y0, p.edges[ref.y0].coord, minE, minC, &a.topOvf, &a.minY, &a.minYEdge, &a.minYFromSP)
		a.foldEdgeMax(p, ref.y1, p.edges[ref.y1].coord, maxE, maxC, &a.bottomOvf, &a.maxY, &a.maxYEdge, &a.maxYFromSP)
		if !a.childHasY {
			a.childHasY = true
			a.childMinY, a.childMinYEdge = minC, minE
			a.childMaxY, a.childMaxYEdge = maxC, maxE
		} else {
			if (a.childMinY.logic-minC.logic)*p.scale+(a.childMinY.phys-minC.phys) > 0 {
				a.childMinY, a.childMinYEdge = minC, minE
			}
			if (maxC.logic-a.childMaxY.logic)*p.scale+(maxC.phys-a.childMaxY.phys) > 0 {
				a.childMaxY, a.childMaxYEdge = maxC, maxE
			}
		}
	}
}

func (a *physOverflowAcc) build(p *physEdgePlan, borderBox physBox, overflow Point[Overflow], spRect PhysRect, spValid bool) (PhysicalOverflow, physAxisExtents) {
	var ovf PhysicalOverflow
	ovf.Extent = Rect[float64]{
		Left:   a.leftOvf,
		Right:  a.rightOvf,
		Top:    a.topOvf,
		Bottom: a.bottomOvf,
	}
	if a.leftOvf > 0 {
		ovf.Flags |= PhysicalOverflowLeft
	}
	if a.rightOvf > 0 {
		ovf.Flags |= PhysicalOverflowRight
	}
	if a.topOvf > 0 {
		ovf.Flags |= PhysicalOverflowTop
	}
	if a.bottomOvf > 0 {
		ovf.Flags |= PhysicalOverflowBottom
	}
	if ovf.Flags != 0 {
		ovf.HasRealOverflow = true
		ovf.Flags |= PhysicalOverflowSourceContent
		if a.flexViolation {
			ovf.Flags |= PhysicalOverflowSourceFlexViolation
		}
	}

	if spValid {
		// Compute snapped bounds and non-negative integer pixel extents.
		bx0 := spRect.X0
		if !a.minXFromSP {
			px, over := quantizePhysEdge(a.minX, p.originX, p.scale)
			if over {
				if a.minX.toPhys(p.originX, p.scale) < 0 {
					bx0 = math.MinInt32
				}
			} else if px < bx0 {
				bx0 = px
			}
		}
		bx1 := spRect.X1
		if !a.maxXFromSP {
			px, over := quantizePhysEdge(a.maxX, p.originX, p.scale)
			if over {
				if a.maxX.toPhys(p.originX, p.scale) > 0 {
					bx1 = math.MaxInt32
				}
			} else if px > bx1 {
				bx1 = px
			}
		}
		by0 := spRect.Y0
		if !a.minYFromSP {
			px, over := quantizePhysEdge(a.minY, p.originY, p.scale)
			if over {
				if a.minY.toPhys(p.originY, p.scale) < 0 {
					by0 = math.MinInt32
				}
			} else if px < by0 {
				by0 = px
			}
		}
		by1 := spRect.Y1
		if !a.maxYFromSP {
			px, over := quantizePhysEdge(a.maxY, p.originY, p.scale)
			if over {
				if a.maxY.toPhys(p.originY, p.scale) > 0 {
					by1 = math.MaxInt32
				}
			} else if px > by1 {
				by1 = px
			}
		}
		ovf.Bounds = PhysRect{X0: bx0, Y0: by0, X1: bx1, Y1: by1}
		ovf.PixelExtent = Rect[int32]{
			Left:   satNonNegDiff(spRect.X0, bx0),
			Right:  satNonNegDiff(bx1, spRect.X1),
			Top:    satNonNegDiff(spRect.Y0, by0),
			Bottom: satNonNegDiff(by1, spRect.Y1),
		}
	}

	// Build the propagated extent in root-relative physical coordinates.
	bX0 := p.edges[borderBox.x0].coord
	bX1 := p.edges[borderBox.x1].coord
	bY0 := p.edges[borderBox.y0].coord
	bY1 := p.edges[borderBox.y1].coord

	isScrollContainer := overflow.X.isScrollContainer() || overflow.Y.isScrollContainer()
	propX := !isScrollContainer && overflow.X == OverflowVisible
	propY := !isScrollContainer && overflow.Y == OverflowVisible

	var ext physAxisExtents
	ext.hasX = (bX1.logic-bX0.logic)*p.scale+(bX1.phys-bX0.phys) > 0
	ext.hasY = (bY1.logic-bY0.logic)*p.scale+(bY1.phys-bY0.phys) > 0
	ext.minX, ext.maxX = bX0, bX1
	ext.minY, ext.maxY = bY0, bY1
	ext.minXFromBox, ext.maxXFromBox = true, true
	ext.minYFromBox, ext.maxYFromBox = true, true

	if propX && a.childHasX {
		ext.hasX = true
		if (ext.minX.logic-a.childMinX.logic)*p.scale+(ext.minX.phys-a.childMinX.phys) > 0 {
			ext.minX = a.childMinX
			ext.minXFromBox = false
		}
		if (a.childMaxX.logic-ext.maxX.logic)*p.scale+(a.childMaxX.phys-ext.maxX.phys) > 0 {
			ext.maxX = a.childMaxX
			ext.maxXFromBox = false
		}
	}
	if propY && a.childHasY {
		ext.hasY = true
		if (ext.minY.logic-a.childMinY.logic)*p.scale+(ext.minY.phys-a.childMinY.phys) > 0 {
			ext.minY = a.childMinY
			ext.minYFromBox = false
		}
		if (a.childMaxY.logic-ext.maxY.logic)*p.scale+(a.childMaxY.phys-ext.maxY.phys) > 0 {
			ext.maxY = a.childMaxY
			ext.maxYFromBox = false
		}
	}
	return ovf, ext
}

func satNonNegDiff(hi, lo int32) int32 {
	d := int64(hi) - int64(lo)
	if d <= 0 {
		return 0
	}
	if d > math.MaxInt32 {
		return math.MaxInt32
	}
	return int32(d)
}

func (t *Tree) ensurePhysPlansLen(n int) {
	if len(t.physPlans) >= n {
		return
	}
	old := len(t.physPlans)
	t.physPlans = ensureSliceLen(t.physPlans, n)
	for i := old; i < len(t.physPlans); i++ {
		t.physPlans[i].containerIdx = -1
	}
}

func (t *Tree) ensurePhysPlan(id NodeID) *physNodePlan {
	if int(id) >= len(t.physPlans) {
		t.ensurePhysPlansLen(len(t.nodes))
	}
	return &t.physPlans[id]
}

func (t *Tree) ensurePhysContainer(plan *physNodePlan) *physContainerPlan {
	if plan.containerIdx < 0 || int(plan.containerIdx) >= len(t.physContainers) {
		if len(t.physContainers) < cap(t.physContainers) {
			idx := len(t.physContainers)
			t.physContainers = t.physContainers[:idx+1]
			c := &t.physContainers[idx]
			c.flexLines = c.flexLines[:0]
			c.flexItems = c.flexItems[:0]
			c.gridCols = c.gridCols[:0]
			c.gridRows = c.gridRows[:0]
			c.gridItems = c.gridItems[:0]
			c.oofItems = c.oofItems[:0]
			plan.containerIdx = int32(idx)
		} else {
			plan.containerIdx = int32(len(t.physContainers))
			t.physContainers = append(t.physContainers, physContainerPlan{})
		}
	}
	return &t.physContainers[plan.containerIdx]
}

func (t *Tree) markPhysPlanDirty(id NodeID) {
	if int(id) >= len(t.physPlans) {
		return
	}
	t.physPlans[id].dirty = true
	for p := id; t.nodes[p].hasParent; {
		parent := t.nodes[p].parent
		if int(parent) >= len(t.physPlans) || t.physPlans[parent].subtreeDirty {
			break
		}
		t.physPlans[parent].subtreeDirty = true
		p = parent
	}
}

func (t *Tree) invalidatePhysSubtree(id NodeID) {
	if len(t.physGeoms) > 0 && int(id) < len(t.physGeoms) {
		t.physGeoms[id].valid = false
		t.physGeoms[id].committed = false
	}
	if len(t.physPlans) > 0 && int(id) < len(t.physPlans) {
		t.physPlans[id].valid = false
		t.physPlans[id].dirty = true
	}
	for _, c := range t.nodes[id].children {
		t.invalidatePhysSubtree(c)
	}
}

func (t *Tree) getPhysGridLines(n int) []edgeID {
	var s []edgeID
	if k := len(t.physGridLinePool); k > 0 {
		s = t.physGridLinePool[k-1]
		t.physGridLinePool = t.physGridLinePool[:k-1]
	}
	if cap(s) < n {
		s = make([]edgeID, n, max(n, cap(s)*2))
	} else {
		s = s[:n]
	}
	clear(s)
	return s
}

func (t *Tree) putPhysGridLines(s []edgeID) {
	t.physGridLinePool = append(t.physGridLinePool, s[:0])
}

func (t *Tree) shouldRecordPhysPlan() bool {
	return t.activeRoundingScale > 0 && (!t.checkActive() || t.allowCheckPhysPlan())
}

func (t *Tree) recordHiddenPhysPlan(id NodeID) {
	if !t.shouldRecordPhysPlan() {
		return
	}
	p := t.ensurePhysPlan(id)
	cIdx := p.containerIdx
	*p = physNodePlan{
		kind:         physPlanHidden,
		valid:        true,
		dirty:        true,
		containerIdx: cIdx,
	}
	t.markPhysPlanDirty(id)
}

func (t *Tree) recordLeafPhysPlan(
	id NodeID,
	padding Rect[float32],
	physBorder Rect[int32],
	scrollbarGutter Point[float32],
	overflow Point[Overflow],
	isRTL bool,
	measuredSize Size[float32],
	knownContent Size[optF32],
) {
	if !t.shouldRecordPhysPlan() {
		return
	}
	p := t.ensurePhysPlan(id)
	cIdx := p.containerIdx
	*p = physNodePlan{
		kind:            physPlanLeaf,
		valid:           true,
		dirty:           true,
		padding:         padding,
		physBorder:      physBorder,
		scrollbarGutter: scrollbarGutter,
		overflow:        overflow,
		isRTL:           isRTL,
		measuredSize:    measuredSize,
		widthFitsKnown:  knownContent.Width.isSome() && f32BitEq(measuredSize.Width, float32(knownContent.Width)),
		heightFitsKwn:   knownContent.Height.isSome() && f32BitEq(measuredSize.Height, float32(knownContent.Height)),
		containerIdx:    cIdx,
	}
	t.markPhysPlanDirty(id)
}

func (t *Tree) recordOOFPhysPlan(container NodeID, oof physOOFPlan) {
	if !t.shouldRecordPhysPlan() {
		return
	}
	p := t.ensurePhysPlan(container)
	c := t.ensurePhysContainer(p)
	c.oofItems = append(c.oofItems, oof)
	t.markPhysPlanDirty(container)
}

func (t *Tree) recordFlexPhysPlan(node NodeID, constants *algoConstants, padding Rect[float32], physBorder Rect[int32], lines []flexLine, nodeCrossDefinite bool) {
	if !t.shouldRecordPhysPlan() {
		return
	}
	p := t.ensurePhysPlan(node)
	c := t.ensurePhysContainer(p)
	c.dir = constants.dir
	c.isWrap = constants.isWrap
	c.isWrapReverse = constants.isWrapReverse
	c.justifyContent = constants.justifyContent
	c.alignContent = constants.alignContent
	c.gap = constants.gap
	c.crossDefinite = nodeCrossDefinite
	c.isScrollContainer = constants.isScrollContainer
	c.flexLines = c.flexLines[:0]
	c.flexItems = c.flexItems[:0]
	c.oofItems = c.oofItems[:0]

	dir := constants.dir
	for li := range lines {
		ln := &lines[li]
		itemStart := len(c.flexItems)
		for ii := range ln.items {
			it := &ln.items[ii]
			c.flexItems = append(c.flexItems, physFlexItem{
				node:            it.node,
				padding:         it.padding,
				physBorder:      it.physBorder,
				margin:          it.margin,
				marginIsAuto:    it.marginIsAuto,
				relInset:        it.relativeInset,
				flexBasis:       it.flexBasis,
				innerFlexBasis:  it.innerFlexBasis,
				flexGrow:        it.flexGrow,
				flexShrink:      it.flexShrink,
				targetMain:      it.targetSize.main(dir),
				targetCross:     it.targetSize.cross(dir),
				minMain:         it.resolvedMinimumMainSize,
				maxMain:         it.maxSize.main(dir).unwrapOr(0),
				hasMinMain:      !it.autoMinPending,
				hasMaxMain:      it.maxSize.main(dir).isSome(),
				minMainIsPB:     !it.autoMinPending && f32BitEq(it.resolvedMinimumMainSize, mainAxisSum(rectAdd(it.padding, it.border), dir)),
				mainSpec:        it.physMainSpec,
				crossSpec:       it.physCrossSpec,
				offsetMain:      it.offsetMain,
				offsetCross:     it.offsetCross,
				isStretched:     it.isStretched(dir) && !it.minSize.cross(dir).isSome() && !it.maxSize.cross(dir).isSome(),
				finalPassFree:   it.finalPassFree,
				hadMinViolation: it.hadMinViolation,
				hadMaxViolation: it.hadMaxViolation,
				overflow:        it.overflow,
				reverseInline:   t.nodes[it.node].style.Direction != constants.layoutDirection,
			})
		}
		c.flexLines = append(c.flexLines, physFlexLine{
			itemStart:       itemStart,
			itemCount:       len(ln.items),
			crossSize:       ln.crossSize,
			offsetCross:     ln.offsetCross,
			gapMain:         constants.gap.main(dir),
			freeSpace:       ln.freeSpace,
			autoMarginCount: ln.autoMarginCount,
			autoMarginValue: ln.autoMarginValue,
			closedFree:      ln.closedFree,
			isGrowing:       ln.isGrowing,
			isShrinking:     ln.isShrinking,
			hadMinViolation: ln.hadMinViolation,
			hadMaxViolation: ln.hadMaxViolation,
			factorSum:       ln.factorSum,
			scaledShrinkSum: ln.scaledShrinkSum,
		})
	}

	p.kind = physPlanFlex
	p.valid = true
	p.dirty = true
	p.padding = padding
	p.physBorder = physBorder
	p.scrollbarGutter = constants.scrollbarGutter
	p.overflow = t.nodes[node].style.Overflow
	p.isRTL = constants.layoutDirection.isRTL()
	t.markPhysPlanDirty(node)
}

func (t *Tree) recordGridPhysPlan(
	node NodeID,
	c *gridContainerConstants,
	physBorder Rect[int32],
	finalColCounts, finalRowCounts trackCounts,
	columns, rows []gridTrack,
	colFree, rowFree float32,
	colEmptyOff, rowEmptyOff float32,
	colNumTracks, rowNumTracks int,
	colAlign, rowAlign AlignContent,
	boxes []physGridItemPlan,
) {
	if !t.shouldRecordPhysPlan() {
		return
	}
	p := t.ensurePhysPlan(node)
	cp := t.ensurePhysContainer(p)
	cp.gridColCounts = finalColCounts
	cp.gridRowCounts = finalRowCounts
	cp.gridJustifyContent = colAlign
	cp.gridAlignContent = rowAlign
	cp.gridColFreeSpace = colFree
	cp.gridRowFreeSpace = rowFree
	cp.gridColEmptyOffset = colEmptyOff
	cp.gridRowEmptyOffset = rowEmptyOff
	cp.gridColNumTracks = colNumTracks
	cp.gridRowNumTracks = rowNumTracks
	cp.oofItems = cp.oofItems[:0]

	cp.gridCols = cp.gridCols[:0]
	for i := range columns {
		tr := &columns[i]
		cp.gridCols = append(cp.gridCols, physTrackPlan{
			baseSize:    tr.baseSize,
			preFlexBase: tr.preFlexBaseSize,
			alignOffset: tr.alignOffset,
			flexFactor:  tr.flexFactor(),
			isGutter:    i%2 == 0,
			isCollapsed: tr.isCollapsed,
			isFree:      tr.isFree,
		})
	}
	cp.gridRows = cp.gridRows[:0]
	for i := range rows {
		tr := &rows[i]
		cp.gridRows = append(cp.gridRows, physTrackPlan{
			baseSize:    tr.baseSize,
			preFlexBase: tr.preFlexBaseSize,
			alignOffset: tr.alignOffset,
			flexFactor:  tr.flexFactor(),
			isGutter:    i%2 == 0,
			isCollapsed: tr.isCollapsed,
			isFree:      tr.isFree,
		})
	}
	cp.gridItems = append(cp.gridItems[:0], boxes...)

	p.kind = physPlanGrid
	p.valid = true
	p.dirty = true
	p.padding = c.padding
	p.physBorder = physBorder
	p.scrollbarGutter = c.scrollbarGutter
	p.overflow = t.nodes[node].style.Overflow
	p.isRTL = c.direction.isRTL()
	t.markPhysPlanDirty(node)
}

func resolvePhysSizeSpec(styleSize Dimension, boxSizing BoxSizing, target float32, paddingSum float32, parentInner optF32, hasClamp bool) physSizeSpec {
	if hasClamp {
		return physSizeSpec{kind: physSizeTarget, value: target}
	}
	switch styleSize.Kind {
	case DimAuto:
		return physSizeSpec{kind: physSizeTarget, value: target}
	case DimLength:
		if boxSizing == ContentBox {
			return physSizeSpec{kind: physSizeExactContentBox, value: styleSize.Value + paddingSum}
		}
		return physSizeSpec{kind: physSizeExactBorderBox, value: styleSize.Value}
	case DimPercent:
		if parentInner.isSome() {
			if boxSizing == ContentBox {
				return physSizeSpec{kind: physSizeTarget, value: target}
			}
			return physSizeSpec{kind: physSizePercent, value: target, percent: styleSize.Value}
		}
	}
	return physSizeSpec{kind: physSizeTarget, value: target}
}

func evalPhysSizeSpec(spec physSizeSpec, parentInner physSpan, paddingSum float64, physBorderSum int32) physSpan {
	switch spec.kind {
	case physSizeExactBorderBox:
		return physSpan{logic: float64(spec.value)}
	case physSizeExactContentBox:
		return physSpan{logic: float64(spec.value), phys: float64(physBorderSum)}
	case physSizePercent:
		return parentInner.scaleBy(float64(spec.percent))
	case physSizePaddingBorder:
		return physSpan{logic: paddingSum, phys: float64(physBorderSum)}
	default:
		return physSpan{logic: float64(spec.value)}
	}
}

func (t *Tree) setPhysGeomEntry(id NodeID, next physGeomEntry) {
	if int(id) >= len(t.physGeoms) {
		t.physGeoms = ensureSliceLen(t.physGeoms, len(t.nodes))
	}
	prev := t.physGeoms[id]
	if physGeomEntryEq(prev, next) {
		return
	}
	if !t.checkActive() {
		t.physGeomUndo = append(t.physGeomUndo, physGeomUndoEntry{id: id, prev: prev})
	}
	t.physGeoms[id] = next
}

// commitPhysicalGeometry executes the canonical float64 physical edge plan
// top-down from root after the float32 solver completes.
func (t *Tree) commitPhysicalGeometry(root NodeID, scale float32, origin Point[float32]) {
	t.physGeoms = ensureSliceLen(t.physGeoms, len(t.nodes))
	t.ensurePhysPlansLen(len(t.nodes))
	var ep physEdgePlan
	ep.reset(t.physEdgeScratch, origin, scale)
	defer func() {
		t.physEdgeScratch = ep.edges[:0]
	}()

	rootBox := t.resolveRootPhysBox(&ep, root)
	t.commitPhysNode(&ep, root, rootBox, scale, origin)
}

func (t *Tree) resolveRootPhysBox(ep *physEdgePlan, root NodeID) physBox {
	rs := &t.physRoot
	if rs.root != root {
		// Fallback for defensive safety (should never occur on valid Compute).
		u := &t.nodes[root].unrounded
		x0 := ep.newX(physCoord{logic: float64(u.location.X)})
		y0 := ep.newY(physCoord{logic: float64(u.location.Y)})
		x1 := ep.addX(x0, float64(u.size.Width), 0)
		y1 := ep.addY(y0, float64(u.size.Height), 0)
		return physBox{x0: x0, y0: y0, x1: x1, y1: y1}
	}
	if rs.isOOF {
		icbX0 := ep.newX(physCoord{})
		icbY0 := ep.newY(physCoord{})
		icbX1 := ep.addX(icbX0, float64(rs.icbSize.Width), 0)
		icbY1 := ep.addY(icbY0, float64(rs.icbSize.Height), 0)
		icb := physBox{x0: icbX0, y0: icbY0, x1: icbX1, y1: icbY1}
		return resolveOOFPhysBox(ep, &rs.oof, icb, icb)
	}
	padH := float64(rs.padding.Left) + float64(rs.padding.Right)
	padV := float64(rs.padding.Top) + float64(rs.padding.Bottom)
	bH := rs.physBorder.Left + rs.physBorder.Right
	bV := rs.physBorder.Top + rs.physBorder.Bottom
	var availW, availH physSpan
	if rs.hasAvailW {
		availW = physSpan{logic: float64(rs.availWidth)}
	}
	if rs.hasAvailH {
		availH = physSpan{logic: float64(rs.availHeight)}
	}
	wSpan := evalPhysSizeSpec(rs.widthSpec, availW, padH, bH)
	hSpan := evalPhysSizeSpec(rs.heightSpec, availH, padV, bV)

	var x0, x1 edgeID
	if rs.isRTL && rs.hasAvailW {
		x1 = ep.newX(physCoord{logic: float64(rs.availWidth) - float64(t.nodes[root].unrounded.margin.Right) + float64(rs.relInset.X)})
		x0 = ep.addX(x1, -wSpan.logic, -wSpan.phys)
	} else {
		x0 = ep.newX(physCoord{logic: float64(rs.location.X)})
		x1 = ep.addX(x0, wSpan.logic, wSpan.phys)
	}
	y0 := ep.newY(physCoord{logic: float64(rs.location.Y)})
	y1 := ep.addY(y0, hSpan.logic, hSpan.phys)
	return physBox{x0: x0, y0: y0, x1: x1, y1: y1}
}

func (t *Tree) invalidateHiddenPhysSubtree(id NodeID, scale float32, origin Point[float32]) {
	plan := &t.physPlans[id]
	plan.dirty = false
	plan.subtreeDirty = false
	prev := t.physGeoms[id]
	if prev.valid || !prev.committed {
		next := physGeomEntry{
			valid:      false,
			committed:  true,
			lastScale:  scale,
			lastOrigin: Point[float64]{X: float64(origin.X), Y: float64(origin.Y)},
			geom:       PhysicalGeometry{Generation: prev.geom.Generation},
		}
		if prev.valid {
			next.geom.Generation = t.generation + 1
		}
		t.setPhysGeomEntry(id, next)
	}
	for _, c := range t.nodes[id].children {
		t.invalidateHiddenPhysSubtree(c, scale, origin)
	}
}

func (t *Tree) commitPhysNode(ep *physEdgePlan, id NodeID, box physBox, scale float32, origin Point[float32]) physAxisExtents {
	plan := &t.physPlans[id]
	if !plan.valid || plan.kind == physPlanHidden || t.nodes[id].style.Display == DisplayNone {
		t.invalidateHiddenPhysSubtree(id, scale, origin)
		return physAxisExtents{}
	}

	origin64 := Point[float64]{X: float64(origin.X), Y: float64(origin.Y)}
	boxCoords := [4]physCoord{
		ep.edges[box.x0].coord,
		ep.edges[box.y0].coord,
		ep.edges[box.x1].coord,
		ep.edges[box.y1].coord,
	}
	prev := t.physGeoms[id]
	if !t.roundAll &&
		!plan.dirty &&
		!plan.subtreeDirty &&
		prev.committed &&
		prev.lastScale == scale &&
		prev.lastOrigin == origin64 &&
		prev.lastBox[0].bitEq(boxCoords[0]) &&
		prev.lastBox[1].bitEq(boxCoords[1]) &&
		prev.lastBox[2].bitEq(boxCoords[2]) &&
		prev.lastBox[3].bitEq(boxCoords[3]) {
		return prev.lastOverflow
	}

	plan.dirty = false
	plan.subtreeDirty = false

	// Derive PaddingBox -> ContentBox -> Scrollport using exact Q5=A integer
	// border widths and resolved logical padding / scrollbar gutters.
	px0 := ep.addX(box.x0, 0, float64(plan.physBorder.Left))
	px1 := ep.addX(box.x1, 0, -float64(plan.physBorder.Right))
	py0 := ep.addY(box.y0, 0, float64(plan.physBorder.Top))
	py1 := ep.addY(box.y1, 0, -float64(plan.physBorder.Bottom))
	px1 = ep.clampAxisPair(px0, px1, absoluteAxisHorizontal)
	py1 = ep.clampAxisPair(py0, py1, absoluteAxisVertical)
	padBox := physBox{x0: px0, y0: py0, x1: px1, y1: py1}

	cx0 := ep.addX(px0, float64(plan.padding.Left), 0)
	cx1 := ep.addX(px1, -float64(plan.padding.Right), 0)
	cy0 := ep.addY(py0, float64(plan.padding.Top), 0)
	cy1 := ep.addY(py1, -float64(plan.padding.Bottom), 0)
	cx1 = ep.clampAxisPair(cx0, cx1, absoluteAxisHorizontal)
	cy1 = ep.clampAxisPair(cy0, cy1, absoluteAxisVertical)
	contentBox := physBox{x0: cx0, y0: cy0, x1: cx1, y1: cy1}

	sx0, sx1 := cx0, cx1
	inX0, inX1 := px0, px1
	if plan.isRTL {
		sx0 = ep.addX(cx0, float64(plan.scrollbarGutter.X), 0)
		inX0 = ep.addX(px0, float64(plan.scrollbarGutter.X), 0)
	} else {
		sx1 = ep.addX(cx1, -float64(plan.scrollbarGutter.X), 0)
		inX1 = ep.addX(px1, -float64(plan.scrollbarGutter.X), 0)
	}
	sy0 := cy0
	sy1 := ep.addY(cy1, -float64(plan.scrollbarGutter.Y), 0)
	inY0 := py0
	inY1 := ep.addY(py1, -float64(plan.scrollbarGutter.Y), 0)
	sx1 = ep.clampAxisPair(sx0, sx1, absoluteAxisHorizontal)
	sy1 = ep.clampAxisPair(sy0, sy1, absoluteAxisVertical)
	inX1 = ep.clampAxisPair(inX0, inX1, absoluteAxisHorizontal)
	inY1 = ep.clampAxisPair(inY0, inY1, absoluteAxisVertical)
	scrollport := physBox{x0: sx0, y0: sy0, x1: sx1, y1: sy1}
	scrollInner := physBox{x0: inX0, y0: inY0, x1: inX1, y1: inY1}

	var acc physOverflowAcc
	acc.init(ep, scrollport, scrollInner)

	switch plan.kind {
	case physPlanLeaf:
		t.commitPhysLeafOverflow(ep, plan, contentBox, scrollport, &acc)
	case physPlanFlex:
		t.commitPhysFlex(ep, id, plan, contentBox, scrollport, scrollInner, scale, origin, &acc)
	case physPlanGrid:
		t.commitPhysGrid(ep, id, plan, contentBox, scrollport, scrollInner, scale, origin, &acc)
	case physPlanNone, physPlanHidden:
	}

	bRect, bOK := ep.boxRect(box)
	pRect, pOK := ep.boxRect(padBox)
	cRect, cOK := ep.boxRect(contentBox)
	sRect, sOK := ep.boxRect(scrollport)
	allOK := bOK && pOK && cOK && sOK

	ovf, ext := acc.build(ep, box, plan.overflow, sRect, sOK)
	if !allOK {
		next := physGeomEntry{
			valid:        false,
			committed:    true,
			lastBox:      boxCoords,
			lastOrigin:   origin64,
			lastScale:    scale,
			lastOverflow: ext,
		}
		if prev.valid {
			next.geom.Generation = t.generation + 1
		} else {
			next.geom.Generation = prev.geom.Generation
		}
		t.setPhysGeomEntry(id, next)
		return ext
	}

	geom := PhysicalGeometry{
		BorderBox:     bRect,
		PaddingBox:    pRect,
		ContentBox:    cRect,
		Scrollport:    sRect,
		BorderWidths:  plan.physBorder,
		Overflow:      ovf,
		RoundingScale: scale,
		Generation:    prev.geom.Generation,
	}
	if !prev.valid || !physGeomPayloadEq(prev.geom, geom) {
		geom.Generation = t.generation + 1
	}
	t.setPhysGeomEntry(id, physGeomEntry{
		geom:         geom,
		valid:        true,
		committed:    true,
		lastBox:      boxCoords,
		lastOrigin:   origin64,
		lastScale:    scale,
		lastOverflow: ext,
	})
	return ext
}

func (t *Tree) commitPhysLeafOverflow(ep *physEdgePlan, plan *physNodePlan, contentBox, scrollport physBox, acc *physOverflowAcc) {
	if plan.measuredSize.Width <= 0 && plan.measuredSize.Height <= 0 {
		return
	}
	var cx0, cx1 edgeID
	if plan.widthFitsKnown {
		cx0 = ep.alias(scrollport.x0)
		cx1 = ep.alias(scrollport.x1)
	} else if plan.isRTL {
		cx1 = ep.alias(contentBox.x1)
		cx0 = ep.addX(cx1, -float64(plan.measuredSize.Width), 0)
	} else {
		cx0 = ep.alias(contentBox.x0)
		cx1 = ep.addX(cx0, float64(plan.measuredSize.Width), 0)
	}
	cy0 := ep.alias(contentBox.y0)
	var cy1 edgeID
	if plan.heightFitsKwn {
		cy1 = ep.alias(scrollport.y1)
	} else {
		cy1 = ep.addY(cy0, float64(plan.measuredSize.Height), 0)
	}
	mBox := physBox{x0: cx0, y0: cy0, x1: cx1, y1: cy1}
	ext := physAxisExtents{
		hasX:        plan.measuredSize.Width > 0,
		hasY:        plan.measuredSize.Height > 0,
		minX:        ep.edges[mBox.x0].coord,
		maxX:        ep.edges[mBox.x1].coord,
		minY:        ep.edges[mBox.y0].coord,
		maxY:        ep.edges[mBox.y1].coord,
		minXFromBox: true,
		maxXFromBox: true,
		minYFromBox: true,
		maxYFromBox: true,
	}
	acc.foldChild(ep, mBox, ext, false)
}

func (t *Tree) invalidateHiddenChildren(id NodeID, placedCount int, scale float32, origin Point[float32]) {
	children := t.nodes[id].children
	if len(children) == placedCount {
		return
	}
	for _, child := range children {
		cp := &t.physPlans[child]
		if !cp.valid || cp.kind == physPlanHidden || t.nodes[child].style.Display == DisplayNone || t.nodes[child].unroundedCollapsed {
			t.invalidateHiddenPhysSubtree(child, scale, origin)
		}
	}
}

func (t *Tree) commitPhysFlex(
	ep *physEdgePlan,
	id NodeID,
	plan *physNodePlan,
	contentBox, scrollport, scrollInner physBox,
	scale float32,
	origin Point[float32],
	acc *physOverflowAcc,
) {
	if plan.containerIdx < 0 || int(plan.containerIdx) >= len(t.physContainers) {
		return
	}
	cp := &t.physContainers[plan.containerIdx]
	dir := cp.dir
	isRow := dir.isRow()
	isRTLRow := isRow && plan.isRTL
	isRTLCol := !isRow && plan.isRTL

	mainStart, mainEnd := scrollport.x0, scrollport.x1
	crossStart, crossEnd := scrollport.y0, scrollport.y1
	mainAxis, crossAxis := absoluteAxisHorizontal, absoluteAxisVertical
	if !isRow {
		mainStart, mainEnd = scrollport.y0, scrollport.y1
		crossStart, crossEnd = scrollport.x0, scrollport.x1
		mainAxis, crossAxis = absoluteAxisVertical, absoluteAxisHorizontal
	}
	innerMainSpan := ep.spanBetween(mainStart, mainEnd)
	innerCrossSpan := ep.spanBetween(crossStart, crossEnd)

	crossOrigin := crossStart
	if isRTLCol {
		crossOrigin = crossEnd
	}

	lineCursor := crossOrigin
	numLines := len(cp.flexLines)
	for li := range numLines {
		lnIdx := li
		if cp.isWrapReverse {
			lnIdx = numLines - 1 - li
		}
		ln := &cp.flexLines[lnIdx]
		var lineStart, lineEnd edgeID
		lineCrossSpan := physSpan{logic: float64(ln.crossSize)}
		if numLines == 1 && cp.crossDefinite {
			lineStart = ep.alias(crossStart)
			lineEnd = ep.alias(crossEnd)
			lineCrossSpan = innerCrossSpan
		} else {
			off := float64(ln.offsetCross)
			if isRTLCol {
				lineEnd = ep.addAxis(lineCursor, crossAxis, -off, 0)
				lineStart = ep.addAxis(lineEnd, crossAxis, -lineCrossSpan.logic, -lineCrossSpan.phys)
				lineCursor = lineStart
			} else {
				lineStart = ep.addAxis(lineCursor, crossAxis, off, 0)
				lineEnd = ep.addAxis(lineStart, crossAxis, lineCrossSpan.logic, lineCrossSpan.phys)
				lineCursor = lineEnd
			}
		}
		beforeLeft, beforeRight, beforeTop, beforeBottom := acc.leftOvf, acc.rightOvf, acc.topOvf, acc.bottomOvf
		t.commitPhysFlexLine(ep, cp, ln, mainStart, mainEnd, lineStart, lineEnd, mainAxis, crossAxis, innerMainSpan, lineCrossSpan, isRTLRow, scale, origin, acc)
		if ln.hadMinViolation {
			if (isRow && (acc.leftOvf > beforeLeft || acc.rightOvf > beforeRight)) ||
				(!isRow && (acc.topOvf > beforeTop || acc.bottomOvf > beforeBottom)) {
				acc.flexViolation = true
			}
		}
	}

	// Commit out-of-flow children.
	for i := range cp.oofItems {
		oof := &cp.oofItems[i]
		childBox := resolveOOFPhysBox(ep, oof, scrollInner, contentBox)
		ext := t.commitPhysNode(ep, oof.node, childBox, scale, origin)
		acc.foldChild(ep, childBox, ext, true)
	}
	t.invalidateHiddenChildren(id, len(cp.flexItems)+len(cp.oofItems), scale, origin)
}

func flexItemMarginSpan(m Rect[float32], dir FlexDirection) (start, end float64) {
	if dir.isRow() {
		return float64(m.Left), float64(m.Right)
	}
	return float64(m.Top), float64(m.Bottom)
}

func flexItemCrossMarginSpan(m Rect[float32], dir FlexDirection) (start, end float64) {
	if dir.isRow() {
		return float64(m.Top), float64(m.Bottom)
	}
	return float64(m.Left), float64(m.Right)
}

func flexItemMainPaddingBorder(it *physFlexItem, dir FlexDirection) (float64, int32) {
	if dir.isRow() {
		return float64(it.padding.Left) + float64(it.padding.Right), it.physBorder.Left + it.physBorder.Right
	}
	return float64(it.padding.Top) + float64(it.padding.Bottom), it.physBorder.Top + it.physBorder.Bottom
}

func flexItemCrossPaddingBorder(it *physFlexItem, dir FlexDirection) (float64, int32) {
	if dir.isRow() {
		return float64(it.padding.Top) + float64(it.padding.Bottom), it.physBorder.Top + it.physBorder.Bottom
	}
	return float64(it.padding.Left) + float64(it.padding.Right), it.physBorder.Left + it.physBorder.Right
}

func (t *Tree) commitPhysFlexLine(
	ep *physEdgePlan,
	cp *physContainerPlan,
	ln *physFlexLine,
	mainStart, mainEnd, lineStart, lineEnd edgeID,
	mainAxis, crossAxis absoluteAxis,
	innerMainSpan, lineCrossSpan physSpan,
	isRTLRow bool,
	scale float32,
	origin Point[float32],
	acc *physOverflowAcc,
) {
	n := ln.itemCount
	if n == 0 {
		return
	}
	dir := cp.dir
	isRow := dir.isRow()
	isReverse := dir.isReverse()
	items := cp.flexItems[ln.itemStart : ln.itemStart+n]

	visualItem := func(k int) *physFlexItem {
		if isReverse {
			return &items[n-1-k]
		}
		return &items[k]
	}

	itemMainSpan := func(it *physFlexItem) physSpan {
		padSum, bSum := flexItemMainPaddingBorder(it, dir)
		return evalPhysSizeSpec(it.mainSpec, innerMainSpan, padSum, bSum)
	}
	itemCrossSpan := func(it *physFlexItem) physSpan {
		padSum, bSum := flexItemCrossPaddingBorder(it, dir)
		return evalPhysSizeSpec(it.crossSpec, lineCrossSpan, padSum, bSum)
	}

	// Main-axis visual direction: LTR/column advance +1 from mainStart to mainEnd;
	// RTL rows advance -1 from mainEnd to mainStart.
	startEdge, endEdge := mainStart, mainEnd
	sign := 1.0
	if isRTLRow {
		startEdge, endEdge = mainEnd, mainStart
		sign = -1.0
	}

	// Determine whether we can bridge the last unconstrained flexible item
	// directly between the forward prefix and the reverse-anchored suffix.
	lastFreeVisual := -1
	if ln.closedFree && ln.autoMarginCount == 0 {
		for k := n - 1; k >= 0; k-- {
			if visualItem(k).finalPassFree {
				lastFreeVisual = k
				break
			}
		}
	}

	placeItem := func(it *physFlexItem, boxStart, boxEnd edgeID) {
		relMain := float64(it.relInset.main(dir))
		relCross := float64(it.relInset.cross(dir))
		// Apply relative main offset without disturbing sibling cursor.
		bxMain0, bxMain1 := boxStart, boxEnd
		if isRTLRow {
			bxMain0, bxMain1 = boxEnd, boxStart
			if relMain != 0 {
				bxMain0 = ep.addAxis(bxMain0, mainAxis, -relMain, 0)
				bxMain1 = ep.addAxis(bxMain1, mainAxis, -relMain, 0)
			}
		} else if relMain != 0 {
			bxMain0 = ep.addAxis(bxMain0, mainAxis, relMain, 0)
			bxMain1 = ep.addAxis(bxMain1, mainAxis, relMain, 0)
		}

		// Compute cross-axis edges from the line's canonical edges.
		cmStart, cmEnd := flexItemCrossMarginSpan(it.margin, dir)
		var bxCross0, bxCross1 edgeID
		if it.isStretched {
			bxCross0 = ep.addAxis(lineStart, crossAxis, cmStart, 0)
			bxCross1 = ep.addAxis(lineEnd, crossAxis, -cmEnd, 0)
			bxCross1 = ep.clampAxisPair(bxCross0, bxCross1, crossAxis)
		} else {
			cSpan := itemCrossSpan(it)
			bxCross0 = ep.addAxis(lineStart, crossAxis, float64(it.offsetCross)+cmStart, 0)
			bxCross1 = ep.addAxis(bxCross0, crossAxis, cSpan.logic, cSpan.phys)
		}
		if relCross != 0 {
			bxCross0 = ep.addAxis(bxCross0, crossAxis, relCross, 0)
			bxCross1 = ep.addAxis(bxCross1, crossAxis, relCross, 0)
		}

		var childBox physBox
		if isRow {
			childBox = physBox{x0: bxMain0, x1: bxMain1, y0: bxCross0, y1: bxCross1}
		} else {
			childBox = physBox{x0: bxCross0, x1: bxCross1, y0: bxMain0, y1: bxMain1}
		}
		ext := t.commitPhysNode(ep, it.node, childBox, scale, origin)
		acc.foldChild(ep, childBox, ext, false)
	}

	// Recompute continuous main-axis free space for exact auto-margin and
	// flexible-length distribution when closing against endEdge.
	innerMainPhys := innerMainSpan.toPhys(ep.scale)
	gapPhys := float64(ln.gapMain) * ep.scale
	totalGapPhys := 0.0
	if n > 1 {
		totalGapPhys = gapPhys * float64(n-1)
	}

	// Handle positive auto-margin distribution in float64.
	autoMarginPhys := 0.0
	useAutoMargin := ln.autoMarginCount > 0 && ln.freeSpace > 0
	if useAutoMargin {
		usedNonAuto := totalGapPhys
		for k := range n {
			it := visualItem(k)
			usedNonAuto += itemMainSpan(it).toPhys(ep.scale)
			ms, me := flexItemMarginSpan(it.margin, dir)
			if !it.marginIsAuto.mainStart(dir) {
				usedNonAuto += ms * ep.scale
			}
			if !it.marginIsAuto.mainEnd(dir) {
				usedNonAuto += me * ep.scale
			}
		}
		rem := innerMainPhys - usedNonAuto
		if rem > 0 {
			autoMarginPhys = rem / float64(ln.autoMarginCount)
		} else {
			useAutoMargin = false
		}
	}

	// Compute free-item continuous delta in float64 when closedFree is active.
	freePhysSpace := 0.0
	if lastFreeVisual >= 0 {
		usedBase := totalGapPhys
		for k := range n {
			it := visualItem(k)
			ms, me := flexItemMarginSpan(it.margin, dir)
			usedBase += (ms + me) * ep.scale
			if it.finalPassFree {
				usedBase += float64(it.flexBasis) * ep.scale
			} else {
				usedBase += itemMainSpan(it).toPhys(ep.scale)
			}
		}
		freePhysSpace = innerMainPhys - usedBase
	}

	freeItemSpan := func(it *physFlexItem) physSpan {
		if !it.finalPassFree || lastFreeVisual < 0 {
			return itemMainSpan(it)
		}
		basisPhys := float64(it.flexBasis) * ep.scale
		var delta float64
		if ln.isGrowing && ln.factorSum > 0 {
			delta = freePhysSpace * (float64(it.flexGrow) / ln.factorSum)
		} else if ln.isShrinking && ln.scaledShrinkSum > 0 {
			delta = freePhysSpace * (float64(it.innerFlexBasis) * float64(it.flexShrink) / ln.scaledShrinkSum)
		}
		return physSpan{phys: basisPhys + delta}
	}

	if lastFreeVisual >= 0 {
		commitPhysFlexLineClosedFree(ep, ln, lastFreeVisual, startEdge, endEdge, mainAxis, dir, sign, visualItem, itemMainSpan, freeItemSpan, placeItem)
		return
	}

	// Non-bridged justification: alias endEdge for exact flush-end/space-between
	// when there is non-negative free space and no auto margins.
	if ln.freeSpace > 0 && !useAutoMargin {
		justify := applyAlignmentFallback(ln.freeSpace, n, cp.justifyContent)
		if commitPhysFlexLineJustified(ep, justify, n, ln.gapMain, totalGapPhys, innerMainPhys, gapPhys, startEdge, endEdge, mainAxis, dir, sign, isReverse, isRTLRow, visualItem, itemMainSpan, placeItem) {
			return
		}
	}

	// Standard forward flow (handles overflow, underflow, auto margins, and gaps).
	commitPhysFlexLineForward(ep, ln, n, startEdge, endEdge, mainAxis, dir, sign, useAutoMargin, autoMarginPhys, visualItem, itemMainSpan, placeItem)
}

func commitPhysFlexLineClosedFree(
	ep *physEdgePlan,
	ln *physFlexLine,
	lastFreeVisual int,
	startEdge, endEdge edgeID,
	mainAxis absoluteAxis,
	dir FlexDirection,
	sign float64,
	visualItem func(int) *physFlexItem,
	itemMainSpan func(*physFlexItem) physSpan,
	freeItemSpan func(*physFlexItem) physSpan,
	placeItem func(*physFlexItem, edgeID, edgeID),
) {
	n := ln.itemCount
	cursor := startEdge
	for k := range lastFreeVisual {
		it := visualItem(k)
		ms, me := flexItemMarginSpan(it.margin, dir)
		mStartEdge := ep.addAxis(cursor, mainAxis, sign*float64(it.offsetMain), 0)
		boxStart := ep.addAxis(mStartEdge, mainAxis, sign*ms, 0)
		sp := freeItemSpan(it)
		boxEnd := ep.addAxis(boxStart, mainAxis, sign*sp.logic, sign*sp.phys)
		placeItem(it, boxStart, boxEnd)
		cursor = ep.addAxis(boxEnd, mainAxis, sign*me, 0)
	}

	tailCursor := endEdge
	for k := n - 1; k > lastFreeVisual; k-- {
		it := visualItem(k)
		ms, me := flexItemMarginSpan(it.margin, dir)
		boxEnd := ep.addAxis(tailCursor, mainAxis, -sign*me, 0)
		sp := freeItemSpan(it)
		boxStart := ep.addAxis(boxEnd, mainAxis, -sign*sp.logic, -sign*sp.phys)
		mStartEdge := ep.addAxis(boxStart, mainAxis, -sign*ms, 0)
		tailCursor = ep.addAxis(mStartEdge, mainAxis, -sign*float64(it.offsetMain), 0)
	}

	bridge := visualItem(lastFreeVisual)
	bms, bme := flexItemMarginSpan(bridge.margin, dir)
	bMStart := ep.addAxis(cursor, mainAxis, sign*float64(bridge.offsetMain), 0)
	bStart := ep.addAxis(bMStart, mainAxis, sign*bms, 0)
	bEnd := ep.addAxis(tailCursor, mainAxis, -sign*bme, 0)
	if flexBridgeWithinLimits(ep.scale, bridge, dir, sign*ep.diffPhys(bEnd, bStart)) {
		placeItem(bridge, bStart, bEnd)
		tail := endEdge
		for k := n - 1; k > lastFreeVisual; k-- {
			it := visualItem(k)
			ms, me := flexItemMarginSpan(it.margin, dir)
			boxEnd := ep.addAxis(tail, mainAxis, -sign*me, 0)
			sp := freeItemSpan(it)
			boxStart := ep.addAxis(boxEnd, mainAxis, -sign*sp.logic, -sign*sp.phys)
			placeItem(it, boxStart, boxEnd)
			mStartEdge := ep.addAxis(boxStart, mainAxis, -sign*ms, 0)
			tail = ep.addAxis(mStartEdge, mainAxis, -sign*float64(it.offsetMain), 0)
		}
		return
	}

	// Bridge failed float64 min/max verification: continue forward from cursor.
	for k := lastFreeVisual; k < n; k++ {
		it := visualItem(k)
		ms, me := flexItemMarginSpan(it.margin, dir)
		mStartEdge := ep.addAxis(cursor, mainAxis, sign*float64(it.offsetMain), 0)
		boxStart := ep.addAxis(mStartEdge, mainAxis, sign*ms, 0)
		sp := itemMainSpan(it)
		boxEnd := ep.addAxis(boxStart, mainAxis, sign*sp.logic, sign*sp.phys)
		placeItem(it, boxStart, boxEnd)
		cursor = ep.addAxis(boxEnd, mainAxis, sign*me, 0)
	}
}

func flexBridgeWithinLimits(scale float64, bridge *physFlexItem, dir FlexDirection, bridgePhys float64) bool {
	if bridgePhys < 0 {
		return false
	}
	if bridge.hasMinMain {
		minPhys := float64(bridge.minMain) * scale
		if bridge.minMainIsPB {
			padSum, bSum := flexItemMainPaddingBorder(bridge, dir)
			minPhys = padSum*scale + float64(bSum)
		}
		eps := 1e-6 * max(1.0, math.Abs(minPhys), math.Abs(bridgePhys))
		if bridgePhys < minPhys-eps {
			return false
		}
	}
	if bridge.hasMaxMain {
		maxPhys := float64(bridge.maxMain) * scale
		eps := 1e-6 * max(1.0, math.Abs(maxPhys), math.Abs(bridgePhys))
		if bridgePhys > maxPhys+eps {
			return false
		}
	}
	return true
}

func commitPhysFlexLineJustified(
	ep *physEdgePlan,
	justify AlignContent,
	n int,
	gapMain float32,
	totalGapPhys, innerMainPhys, gapPhys float64,
	startEdge, endEdge edgeID,
	mainAxis absoluteAxis,
	dir FlexDirection,
	sign float64,
	isReverse, isRTLRow bool,
	visualItem func(int) *physFlexItem,
	itemMainSpan func(*physFlexItem) physSpan,
	placeItem func(*physFlexItem, edgeID, edgeID),
) bool {
	switch justify {
	case AlignContentEnd:
		if isRTLRow {
			return false
		}
		placePhysFlexLineReverse(ep, n, gapMain, endEdge, mainAxis, dir, sign, visualItem, itemMainSpan, placeItem)
		return true
	case AlignContentFlexEnd:
		if isReverse || isRTLRow {
			return false
		}
		placePhysFlexLineReverse(ep, n, gapMain, endEdge, mainAxis, dir, sign, visualItem, itemMainSpan, placeItem)
		return true
	case AlignContentSpaceBetween:
		if n < 2 {
			return false
		}
		used := totalGapPhys
		for k := range n {
			it := visualItem(k)
			ms, me := flexItemMarginSpan(it.margin, dir)
			used += itemMainSpan(it).toPhys(ep.scale) + (ms+me)*ep.scale
		}
		freePhys := innerMainPhys - used
		if freePhys < 0 {
			return false
		}
		stepPhys := gapPhys + freePhys/float64(n-1)
		cursor := startEdge
		for k := range n {
			it := visualItem(k)
			ms, me := flexItemMarginSpan(it.margin, dir)
			sp := itemMainSpan(it)
			var boxStart, boxEnd edgeID
			if k == n-1 {
				boxEnd = ep.addAxis(endEdge, mainAxis, -sign*me, 0)
				boxStart = ep.addAxis(boxEnd, mainAxis, -sign*sp.logic, -sign*sp.phys)
			} else {
				boxStart = ep.addAxis(cursor, mainAxis, sign*ms, 0)
				boxEnd = ep.addAxis(boxStart, mainAxis, sign*sp.logic, sign*sp.phys)
			}
			placeItem(it, boxStart, boxEnd)
			cursor = ep.addAxis(boxEnd, mainAxis, sign*me, sign*stepPhys)
		}
		return true
	default:
		return false
	}
}

func placePhysFlexLineReverse(
	ep *physEdgePlan,
	n int,
	gapMain float32,
	endEdge edgeID,
	mainAxis absoluteAxis,
	dir FlexDirection,
	sign float64,
	visualItem func(int) *physFlexItem,
	itemMainSpan func(*physFlexItem) physSpan,
	placeItem func(*physFlexItem, edgeID, edgeID),
) {
	tail := endEdge
	for k := n - 1; k >= 0; k-- {
		it := visualItem(k)
		ms, me := flexItemMarginSpan(it.margin, dir)
		sp := itemMainSpan(it)
		boxEnd := ep.addAxis(tail, mainAxis, -sign*me, 0)
		boxStart := ep.addAxis(boxEnd, mainAxis, -sign*sp.logic, -sign*sp.phys)
		placeItem(it, boxStart, boxEnd)
		mStart := ep.addAxis(boxStart, mainAxis, -sign*ms, 0)
		if k > 0 {
			tail = ep.addAxis(mStart, mainAxis, -sign*float64(gapMain), 0)
		} else {
			tail = mStart
		}
	}
}

func commitPhysFlexLineForward(
	ep *physEdgePlan,
	ln *physFlexLine,
	n int,
	startEdge, endEdge edgeID,
	mainAxis absoluteAxis,
	dir FlexDirection,
	sign float64,
	useAutoMargin bool,
	autoMarginPhys float64,
	visualItem func(int) *physFlexItem,
	itemMainSpan func(*physFlexItem) physSpan,
	placeItem func(*physFlexItem, edgeID, edgeID),
) {
	cursor := startEdge
	seenAuto := 0
	for k := range n {
		it := visualItem(k)
		ms, me := flexItemMarginSpan(it.margin, dir)
		msPhys, mePhys := 0.0, 0.0
		if useAutoMargin && it.marginIsAuto.mainStart(dir) {
			seenAuto++
			ms, msPhys = 0, autoMarginPhys
		}
		if useAutoMargin && it.marginIsAuto.mainEnd(dir) {
			seenAuto++
			me, mePhys = 0, autoMarginPhys
		}
		mStartEdge := ep.addAxis(cursor, mainAxis, sign*float64(it.offsetMain), 0)
		boxStart := ep.addAxis(mStartEdge, mainAxis, sign*ms, sign*msPhys)
		sp := itemMainSpan(it)
		var boxEnd edgeID
		if useAutoMargin && k == n-1 && it.marginIsAuto.mainEnd(dir) && seenAuto == ln.autoMarginCount {
			boxEnd = ep.addAxis(endEdge, mainAxis, 0, -sign*autoMarginPhys)
			boxStart = ep.addAxis(boxEnd, mainAxis, -sign*sp.logic, -sign*sp.phys)
		} else {
			boxEnd = ep.addAxis(boxStart, mainAxis, sign*sp.logic, sign*sp.phys)
		}
		placeItem(it, boxStart, boxEnd)
		cursor = ep.addAxis(boxEnd, mainAxis, sign*me, sign*mePhys)
	}
}

func (t *Tree) commitPhysGrid(
	ep *physEdgePlan,
	id NodeID,
	plan *physNodePlan,
	contentBox, scrollport, scrollInner physBox,
	scale float32,
	origin Point[float32],
	acc *physOverflowAcc,
) {
	if plan.containerIdx < 0 || int(plan.containerIdx) >= len(t.physContainers) {
		return
	}
	cp := &t.physContainers[plan.containerIdx]

	colLines := t.getPhysGridLines(len(cp.gridCols) * 2)
	rowLines := t.getPhysGridLines(len(cp.gridRows) * 2)
	defer func() {
		t.putPhysGridLines(colLines)
		t.putPhysGridLines(rowLines)
	}()

	buildGridAxisEdges(ep, scrollport.x0, scrollport.x1, absoluteAxisHorizontal, cp.gridCols, cp.gridJustifyContent, cp.gridColFreeSpace, cp.gridColEmptyOffset, cp.gridColNumTracks, plan.isRTL, colLines)
	buildGridAxisEdges(ep, scrollport.y0, scrollport.y1, absoluteAxisVertical, cp.gridRows, cp.gridAlignContent, cp.gridRowFreeSpace, cp.gridRowEmptyOffset, cp.gridRowNumTracks, false, rowLines)

	// Commit in-flow items (baseline shims are already resolved in cp.gridItems).
	for i := range cp.gridItems {
		it := &cp.gridItems[i]
		var areaLeft, areaRight edgeID
		if plan.isRTL {
			areaLeft = colLines[2*(int(it.colIndexes.end)-1)]
			areaRight = colLines[2*int(it.colIndexes.start)]
		} else {
			areaLeft = colLines[2*(int(it.colIndexes.start)+1)]
			areaRight = colLines[2*int(it.colIndexes.end)]
		}
		areaTop := rowLines[2*(int(it.rowIndexes.start)+1)]
		areaBottom := rowLines[2*int(it.rowIndexes.end)]

		x0, x1 := alignGridItemPhysAxis(ep, areaLeft, areaRight, absoluteAxisHorizontal, it.horizAlign, it.widthSpec, it.stretchX, it.margin.Left, it.margin.Right, float64(it.padding.Left)+float64(it.padding.Right), it.physBorder.Left+it.physBorder.Right, plan.isRTL)
		y0, y1 := alignGridItemPhysAxis(ep, areaTop, areaBottom, absoluteAxisVertical, it.vertAlign, it.heightSpec, it.stretchY, it.margin.Top, it.margin.Bottom, float64(it.padding.Top)+float64(it.padding.Bottom), it.physBorder.Top+it.physBorder.Bottom, false)
		if it.baselineShim != 0 {
			y0 = ep.addY(y0, float64(it.baselineShim), 0)
			y1 = ep.addY(y1, float64(it.baselineShim), 0)
		}
		if it.relInset.X != 0 {
			x0 = ep.addX(x0, float64(it.relInset.X), 0)
			x1 = ep.addX(x1, float64(it.relInset.X), 0)
		}
		if it.relInset.Y != 0 {
			y0 = ep.addY(y0, float64(it.relInset.Y), 0)
			y1 = ep.addY(y1, float64(it.relInset.Y), 0)
		}
		childBox := physBox{x0: x0, y0: y0, x1: x1, y1: y1}
		ext := t.commitPhysNode(ep, it.node, childBox, scale, origin)
		acc.foldChild(ep, childBox, ext, false)
	}

	// Commit Grid out-of-flow items against canonical grid-line edges.
	for i := range cp.oofItems {
		oof := &cp.oofItems[i]
		area := scrollInner
		if oof.isGrid {
			cStart, cEnd := resolveAbsoluteGridAxisEdges(ep, oof.gridColumn, cp.gridColCounts, cp.gridCols, colLines, scrollInner.x0, scrollInner.x1, plan.isRTL)
			rStart, rEnd := resolveAbsoluteGridAxisEdges(ep, oof.gridRow, cp.gridRowCounts, cp.gridRows, rowLines, scrollInner.y0, scrollInner.y1, false)
			area = physBox{x0: cStart, y0: rStart, x1: cEnd, y1: rEnd}
		}
		childBox := resolveOOFPhysBox(ep, oof, area, contentBox)
		ext := t.commitPhysNode(ep, oof.node, childBox, scale, origin)
		acc.foldChild(ep, childBox, ext, true)
	}
	t.invalidateHiddenChildren(id, len(cp.gridItems)+len(cp.oofItems), scale, origin)
}

func buildGridAxisEdges(
	ep *physEdgePlan,
	startEdge, endEdge edgeID,
	axis absoluteAxis,
	tracks []physTrackPlan,
	align AlignContent,
	freeSpace, emptyOffset float32,
	numNonCollapsed int,
	reversed bool,
	out []edgeID,
) {
	n := len(tracks)
	if n == 0 {
		return
	}
	axisSpan := ep.spanBetween(startEdge, endEdge)
	axisPhys := axisSpan.toPhys(ep.scale)

	// Find the last unconstrained flexible track (if any) when free space was
	// consumed exactly without real track overflow.
	lastFreeVis := -1
	freeFactorSum := 0.0
	usedNonFree := 0.0
	hasFree := false
	for vis := range n {
		idx := vis
		if reversed {
			idx = n - 1 - vis
		}
		tr := &tracks[idx]
		if tr.isFree && tr.flexFactor > 0 {
			hasFree = true
			lastFreeVis = vis
			freeFactorSum += float64(tr.flexFactor)
		} else {
			usedNonFree += float64(tr.baseSize) * ep.scale
		}
	}
	// Close free fr tracks when remaining space fits without dropping below
	// any free track's pre-flex base size. Ignore tiny float32 residual
	// alignOffset (e.g. RTL stretch->end reversing a 1e-5 rounding leftover).
	closeFr := hasFree && freeFactorSum >= 1.0 && axisPhys >= usedNonFree-1e-6*max(1.0, axisPhys)
	freeAvail := axisPhys - usedNonFree
	if closeFr {
		buildGridAxisClosedFr(ep, startEdge, endEdge, axis, tracks, lastFreeVis, freeAvail, freeFactorSum, reversed, out)
		return
	}

	// Non-fr alignment closure for space-between / end when freeSpace > 0.
	if freeSpace > 0 && numNonCollapsed > 0 && buildGridAxisAligned(ep, startEdge, endEdge, axis, tracks, align, axisPhys, numNonCollapsed, reversed, out) {
		return
	}

	// General forward emission sharing adjacent line edgeIDs.
	buildGridAxisForward(ep, startEdge, axis, tracks, emptyOffset, reversed, out)
}

func gridTrackVisualIdx(vis, n int, reversed bool) int {
	if reversed {
		return n - 1 - vis
	}
	return vis
}

func buildGridAxisClosedFr(
	ep *physEdgePlan,
	startEdge, endEdge edgeID,
	axis absoluteAxis,
	tracks []physTrackPlan,
	lastFreeVis int,
	freeAvail, freeFactorSum float64,
	reversed bool,
	out []edgeID,
) {
	n := len(tracks)
	cursor := startEdge
	for vis := range lastFreeVis {
		idx := gridTrackVisualIdx(vis, n, reversed)
		tr := &tracks[idx]
		s := cursor
		e := ep.addAxis(s, axis, float64(tr.baseSize), 0)
		if tr.isFree {
			e = ep.addAxis(s, axis, 0, freeAvail*(float64(tr.flexFactor)/freeFactorSum))
		}
		out[2*idx] = s
		out[2*idx+1] = e
		cursor = e
	}
	tail := endEdge
	for vis := n - 1; vis > lastFreeVis; vis-- {
		idx := gridTrackVisualIdx(vis, n, reversed)
		tr := &tracks[idx]
		e := tail
		s := ep.addAxis(e, axis, -float64(tr.baseSize), 0)
		if tr.isFree {
			s = ep.addAxis(e, axis, 0, -freeAvail*(float64(tr.flexFactor)/freeFactorSum))
		}
		out[2*idx] = s
		out[2*idx+1] = e
		tail = s
	}
	idx := gridTrackVisualIdx(lastFreeVis, n, reversed)
	out[2*idx] = ep.alias(cursor)
	out[2*idx+1] = ep.alias(tail)
}

func buildGridAxisAligned(
	ep *physEdgePlan,
	startEdge, endEdge edgeID,
	axis absoluteAxis,
	tracks []physTrackPlan,
	align AlignContent,
	axisPhys float64,
	numNonCollapsed int,
	reversed bool,
	out []edgeID,
) bool {
	n := len(tracks)
	switch align {
	case AlignContentEnd, AlignContentFlexEnd:
		tail := endEdge
		for vis := n - 1; vis >= 0; vis-- {
			idx := gridTrackVisualIdx(vis, n, reversed)
			e := tail
			s := ep.addAxis(e, axis, -float64(tracks[idx].baseSize), 0)
			out[2*idx] = s
			out[2*idx+1] = e
			tail = s
		}
		return true
	case AlignContentSpaceBetween:
		if numNonCollapsed < 2 {
			return false
		}
		used := 0.0
		for i := range n {
			used += float64(tracks[i].baseSize) * ep.scale
		}
		rem := axisPhys - used
		if rem < 0 {
			return false
		}
		step := rem / float64(numNonCollapsed-1)
		cursor := startEdge
		seen := 0
		for vis := range n {
			idx := gridTrackVisualIdx(vis, n, reversed)
			tr := &tracks[idx]
			isActive := !tr.isGutter && !tr.isCollapsed
			s := cursor
			if isActive && seen > 0 {
				s = ep.addAxis(cursor, axis, 0, step)
			}
			var e edgeID
			if isActive && seen == numNonCollapsed-1 {
				e = ep.alias(endEdge)
				s = ep.addAxis(e, axis, -float64(tr.baseSize), 0)
			} else {
				e = ep.addAxis(s, axis, float64(tr.baseSize), 0)
			}
			out[2*idx] = s
			out[2*idx+1] = e
			cursor = e
			if isActive {
				seen++
			}
		}
		return true
	default:
		return false
	}
}

func buildGridAxisForward(
	ep *physEdgePlan,
	startEdge edgeID,
	axis absoluteAxis,
	tracks []physTrackPlan,
	emptyOffset float32,
	reversed bool,
	out []edgeID,
) {
	n := len(tracks)
	cursor := ep.addAxis(startEdge, axis, float64(emptyOffset), 0)
	for vis := range n {
		idx := gridTrackVisualIdx(vis, n, reversed)
		tr := &tracks[idx]
		s := ep.addAxis(cursor, axis, float64(tr.alignOffset), 0)
		e := ep.addAxis(s, axis, float64(tr.baseSize), 0)
		out[2*idx] = s
		out[2*idx+1] = e
		cursor = e
	}
}

func alignGridItemPhysAxis(
	ep *physEdgePlan,
	areaStart, areaEnd edgeID,
	axis absoluteAxis,
	align AlignItems,
	sizeSpec physSizeSpec,
	allowStretch bool,
	marginStart, marginEnd optF32,
	padSum float64,
	bSum int32,
	isRTL bool,
) (edgeID, edgeID) {
	areaSpan := ep.spanBetween(areaStart, areaEnd)
	areaPhys := max(areaSpan.toPhys(ep.scale), 0)

	mStart := marginStart.unwrapOr(0)
	mEnd := marginEnd.unwrapOr(0)
	itemSpan := evalPhysSizeSpec(sizeSpec, areaSpan, padSum, bSum)
	itemPhys := itemSpan.toPhys(ep.scale)
	nonAutoSum := (float64(mStart) + float64(mEnd)) * ep.scale

	// Stretch with no auto margins or clamps bridges directly between canonical grid lines.
	keyword := resolveSelfAlignmentSafety(align, itemPhys+nonAutoSum > areaPhys)
	if allowStretch && keyword == AlignItemsStretch && marginStart.isSome() && marginEnd.isSome() {
		s := ep.addAxis(areaStart, axis, float64(mStart), 0)
		e := ep.addAxis(areaEnd, axis, -float64(mEnd), 0)
		e = ep.clampAxisPair(s, e, axis)
		return s, e
	}

	autoCount := 0
	if marginStart.isNone() {
		autoCount++
	}
	if marginEnd.isNone() {
		autoCount++
	}
	autoPhys := 0.0
	if autoCount > 0 {
		autoPhys = max(areaPhys-itemPhys-nonAutoSum, 0) / float64(autoCount)
	}
	rmStartPhys := float64(mStart) * ep.scale
	if marginStart.isNone() {
		rmStartPhys = autoPhys
	}
	rmEndPhys := float64(mEnd) * ep.scale
	if marginEnd.isNone() {
		rmEndPhys = autoPhys
	}

	// Anchor end-aligned items directly to areaEnd so zero gap/overflow occurs.
	endAligned := (keyword == AlignItemsEnd || keyword == AlignItemsFlexEnd) != isRTL
	switch keyword {
	case AlignItemsCenter:
		offsetPhys := (areaPhys - itemPhys + rmStartPhys - rmEndPhys) / 2
		s := ep.addAxis(areaStart, axis, 0, offsetPhys)
		e := ep.addAxis(s, axis, itemSpan.logic, itemSpan.phys)
		return s, e
	default:
		if endAligned {
			e := ep.addAxis(areaEnd, axis, 0, -rmEndPhys)
			s := ep.addAxis(e, axis, -itemSpan.logic, -itemSpan.phys)
			return s, e
		}
		s := ep.addAxis(areaStart, axis, 0, rmStartPhys)
		e := ep.addAxis(s, axis, itemSpan.logic, itemSpan.phys)
		return s, e
	}
}

func resolveAbsoluteGridAxisEdges(
	ep *physEdgePlan,
	placement Line[GridPlacement],
	counts trackCounts,
	tracks []physTrackPlan,
	trackEdges []edgeID,
	fallbackStart, fallbackEnd edgeID,
	isReversed bool,
) (edgeID, edgeID) {
	minLine := -int16(counts.negativeImplicit)
	maxLine := int16(counts.explicit + counts.positiveImplicit)
	oz := resolveAbsolutelyPositionedGridTracks(lineIntoOriginZero(placement, counts.explicit))

	mapTrackIdx := func(l optOZLine) (int, bool) {
		if !l.ok || int16(l.val) < minLine || int16(l.val) > maxLine {
			return 0, false
		}
		idx, ok := l.val.tryIntoTrackVecIndex(counts)
		if !ok {
			return 0, false
		}
		return idx, true
	}

	collapsedEdge := func(trackVecIdx int, wantStart bool) edgeID {
		// trackVecIdx points to a gutter line (even index). Map to neighboring
		// non-collapsed track edge when possible.
		if wantStart {
			for i := trackVecIdx + 1; i < len(tracks); i += 2 {
				if !tracks[i].isCollapsed {
					if isReversed {
						return trackEdges[2*i+1]
					}
					return trackEdges[2*i]
				}
			}
		} else {
			for i := trackVecIdx - 1; i >= 0; i -= 2 {
				if !tracks[i].isCollapsed {
					if isReversed {
						return trackEdges[2*i]
					}
					return trackEdges[2*i+1]
				}
			}
		}
		if len(tracks) == 0 {
			if wantStart != isReversed {
				return fallbackStart
			}
			return fallbackEnd
		}
		if trackVecIdx < len(tracks) {
			return trackEdges[2*trackVecIdx]
		}
		return trackEdges[2*(len(tracks)-1)+1]
	}

	var startEdge, endEdge edgeID
	if idx, ok := mapTrackIdx(oz.start); ok {
		startEdge = collapsedEdge(idx, true)
	} else if isReversed {
		startEdge = fallbackEnd
	} else {
		startEdge = fallbackStart
	}
	if idx, ok := mapTrackIdx(oz.end); ok {
		endEdge = collapsedEdge(idx, false)
	} else if isReversed {
		endEdge = fallbackStart
	} else {
		endEdge = fallbackEnd
	}

	if isReversed {
		if ep.coordLess(startEdge, endEdge) {
			return startEdge, startEdge
		}
		return endEdge, startEdge
	}
	if ep.coordLess(endEdge, startEdge) {
		return startEdge, startEdge
	}
	return startEdge, endEdge
}

func resolveOOFPhysBox(ep *physEdgePlan, oof *physOOFPlan, area, contentBox physBox) physBox {
	x0, x1 := resolveOOFPhysAxis(ep, area.x0, area.x1, contentBox.x0, contentBox.x1, absoluteAxisHorizontal,
		oof.inset.Left, oof.inset.Right, oof.margin.Left, oof.margin.Right,
		oof.widthSpec, oof.stretchX, oof.size.Width, oof.staticPosition.X, oof.justifySelf, true, oof.isRTL, oof.isScrollX)
	y0, y1 := resolveOOFPhysAxis(ep, area.y0, area.y1, contentBox.y0, contentBox.y1, absoluteAxisVertical,
		oof.inset.Top, oof.inset.Bottom, oof.margin.Top, oof.margin.Bottom,
		oof.heightSpec, oof.stretchY, oof.size.Height, oof.staticPosition.Y, oof.alignSelf, false, false, oof.isScrollY)
	return physBox{x0: x0, y0: y0, x1: x1, y1: y1}
}

func resolveOOFPhysAxis(
	ep *physEdgePlan,
	areaStart, areaEnd, cbContentStart, cbContentEnd edgeID,
	axis absoluteAxis,
	insetStart, insetEnd optF32,
	marginStart, marginEnd optF32,
	sizeSpec physSizeSpec,
	allowStretch bool,
	finalSize float32,
	sp axisStaticPosition,
	align AlignItems,
	isInline, reversed, isScrollAxis bool,
) (edgeID, edgeID) {
	areaSpan := ep.spanBetween(areaStart, areaEnd)
	cbSize := areaSpan.toPhys(ep.scale)
	startSome, endSome := insetStart.isSome(), insetEnd.isSome()
	inS := float64(insetStart.unwrapOr(0))
	inE := float64(insetEnd.unwrapOr(0))
	mS := float64(marginStart.unwrapOr(0))
	mE := float64(marginEnd.unwrapOr(0))
	szSpan := evalPhysSizeSpec(sizeSpec, areaSpan, 0, 0)
	szPhys := szSpan.toPhys(ep.scale)
	if sizeSpec.kind == physSizeTarget {
		szSpan = physSpan{logic: float64(finalSize)}
		szPhys = float64(finalSize) * ep.scale
	}

	switch {
	case startSome && !endSome:
		s := ep.addAxis(areaStart, axis, inS+mS, 0)
		e := ep.addAxis(s, axis, szSpan.logic, szSpan.phys)
		return s, e
	case !startSome && endSome:
		e := ep.addAxis(areaEnd, axis, -(inE + mE), 0)
		s := ep.addAxis(e, axis, -szSpan.logic, -szSpan.phys)
		return s, e
	case startSome && endSome:
		imcbStart := ep.addAxis(areaStart, axis, inS, 0)
		imcbEnd := ep.addAxis(areaEnd, axis, -inE, 0)
		imcbEnd = ep.clampAxisPair(imcbStart, imcbEnd, axis)
		// Exact stretch bridging when both insets are set, stretch alignment, no auto margins or clamps.
		oofAlign := oofAlignmentFromResolved(align)
		if allowStretch && marginStart.isSome() && marginEnd.isSome() && (oofAlign == oofAlignmentStretch || oofAlign == oofAlignmentNormal) {
			s := ep.addAxis(imcbStart, axis, mS, 0)
			e := ep.addAxis(imcbEnd, axis, -mE, 0)
			return s, ep.clampAxisPair(s, e, axis)
		}
		imcbSize := max(ep.diffPhys(imcbEnd, imcbStart), 0)
		freePhys := imcbSize - szPhys
		var rmS, rmE float64
		switch {
		case marginStart.isSome() && marginEnd.isSome():
			rmS, rmE = mS*ep.scale, mE*ep.scale
		case marginStart.isSome():
			rmS = mS * ep.scale
			rmE = freePhys - rmS
		case marginEnd.isSome():
			rmE = mE * ep.scale
			rmS = freePhys - rmE
		default:
			if freePhys < 0 && isInline {
				if reversed {
					rmS, rmE = freePhys, 0
				} else {
					rmS, rmE = 0, freePhys
				}
			} else {
				rmS, rmE = freePhys/2, freePhys/2
			}
		}
		if marginStart.isNone() || marginEnd.isNone() {
			s := ep.addAxis(imcbStart, axis, 0, rmS)
			e := ep.addAxis(s, axis, szSpan.logic, szSpan.phys)
			return s, e
		}
		marginBoxSize := szPhys + rmS + rmE
		edge := oofAlign.physicalEdge(reversed)
		startEdgeKind := axisStaticEdgeStart
		if reversed {
			startEdgeKind = axisStaticEdgeEnd
		}
		if align.Safety() == SafetySafe && marginBoxSize > imcbSize {
			edge = startEdgeKind
		} else if align.Safety() == SafetyDefault && marginBoxSize > imcbSize && oofAlign != oofAlignmentNormal {
			inSPhys := inS * ep.scale
			inEPhys := cbSize - inE*ep.scale
			limS := min(inSPhys, 0)
			limE := max(inEPhys, cbSize)
			if isScrollAxis {
				if reversed {
					limS = math.Inf(-1)
				} else {
					limE = math.Inf(1)
				}
			}
			if marginBoxSize <= limE-limS {
				var startPos float64
				switch edge {
				case axisStaticEdgeEnd:
					startPos = inEPhys - marginBoxSize
				case axisStaticEdgeCenter:
					startPos = (inSPhys + inEPhys - marginBoxSize) / 2
				default:
					startPos = inSPhys
				}
				clamped := max(min(startPos, limE-marginBoxSize), limS)
				s := ep.addAxis(areaStart, axis, 0, clamped+rmS)
				e := ep.addAxis(s, axis, szSpan.logic, szSpan.phys)
				return s, e
			}
			edge = startEdgeKind
		}
		switch edge {
		case axisStaticEdgeEnd:
			e := ep.addAxis(imcbEnd, axis, 0, -rmE)
			s := ep.addAxis(e, axis, -szSpan.logic, -szSpan.phys)
			return s, e
		case axisStaticEdgeCenter:
			offset := (imcbSize-marginBoxSize)/2 + rmS
			s := ep.addAxis(imcbStart, axis, 0, offset)
			e := ep.addAxis(s, axis, szSpan.logic, szSpan.phys)
			return s, e
		default:
			s := ep.addAxis(imcbStart, axis, 0, rmS)
			e := ep.addAxis(s, axis, szSpan.logic, szSpan.phys)
			return s, e
		}
	default:
		// Both insets are auto: position via static position relative to the container's border box.
		_ = cbContentStart
		_ = cbContentEnd
		oa := oofAxis{
			cbSize:         float32(cbSize / ep.scale),
			staticPosition: sp,
			alignment:      oofAlignmentFromResolved(align),
			safety:         align.Safety(),
			isInline:       isInline,
			reversed:       reversed,
			isScrollAxis:   isScrollAxis,
		}
		pos := oa.position(finalSize, line[float32]{start: float32(mS), end: float32(mE)})
		s := ep.addAxis(areaStart, axis, float64(pos), 0)
		e := ep.addAxis(s, axis, szSpan.logic, szSpan.phys)
		return s, e
	}
}
