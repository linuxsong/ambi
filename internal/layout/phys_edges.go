package layout

import "math"

// PhysicalOverflowFlags reports which edges overflow a node's canonical
// Scrollport and what produced the overflow.
type PhysicalOverflowFlags uint16

const (
	// PhysicalOverflowLeft marks continuous overflow past Scrollport.X0.
	PhysicalOverflowLeft PhysicalOverflowFlags = 1 << iota
	// PhysicalOverflowRight marks continuous overflow past Scrollport.X1.
	PhysicalOverflowRight
	// PhysicalOverflowTop marks continuous overflow past Scrollport.Y0.
	PhysicalOverflowTop
	// PhysicalOverflowBottom marks continuous overflow past Scrollport.Y1.
	PhysicalOverflowBottom
	// PhysicalOverflowSourceContent marks that the node has real overflow past
	// its canonical Scrollport.
	PhysicalOverflowSourceContent
	// PhysicalOverflowSourceFlexViolation is a node-level orthogonal diagnostic
	// flag set only when a direct flex item of this node experienced a minimum
	// constraint violation and contributed to this node's final overflow. It is
	// never set without final overflow, never propagated to ancestors (which
	// only receive subtree extent with PhysicalOverflowSourceContent), and
	// does not affect clipping or scrolling behavior.
	PhysicalOverflowSourceFlexViolation
)

// PhysicalOverflow describes a node's scrollable overflow relative to its
// canonical Scrollport (PaddingBox inset by reserved scrollbar gutters) in
// physical pixels.
type PhysicalOverflow struct {
	// Extent stores non-negative continuous float64 overflow past each
	// Scrollport edge in physical pixels. Certified aliased edges yield 0.
	Extent Rect[float64]
	// Bounds stores the snapped viewport-relative union of Scrollport and
	// adjusted overflowing contributions in integer physical pixels.
	Bounds PhysRect
	// PixelExtent stores non-negative quantized overflow past each snapped
	// Scrollport edge in integer physical pixels (derived via int64 diff and
	// saturated at math.MaxInt32).
	PixelExtent Rect[int32]
	// Flags reports overflowing sides and their source classification.
	Flags PhysicalOverflowFlags
	// HasRealOverflow reports whether continuous overflow exceeds zero on any
	// side.
	HasRealOverflow bool
}

// PhysicalGeometry is the authoritative single-edge physical layout of a node
// committed by the canonical float64 physical edge plan on rounded Computes
// (RoundingScale > 0).
//
// Containment invariants guaranteed on every valid geometry:
//
//	ContentBox ⊆ PaddingBox ⊆ BorderBox
//	Scrollport ⊆ PaddingBox ⊆ BorderBox
//
// ContentBox and Scrollport are derived independently from PaddingBox.
type PhysicalGeometry struct {
	// BorderBox is the snapped outer border box in viewport-relative integer
	// physical pixels.
	BorderBox PhysRect
	// PaddingBox is BorderBox boundedly inset by BorderWidths (Q5=A).
	PaddingBox PhysRect
	// ContentBox is PaddingBox boundedly inset by resolved padding (borders
	// and padding only; scrollbar gutters are excluded separately in
	// Scrollport).
	ContentBox PhysRect
	// Scrollport is PaddingBox boundedly inset by any reserved scrollbar gutter
	// (inline-end for vertical scrolling, bottom for horizontal scrolling).
	Scrollport PhysRect
	// BorderWidths holds the quantized integer physical border widths
	// (ADR-137 Q5=A).
	BorderWidths Rect[int32]
	// Overflow reports continuous and quantized overflow against Scrollport.
	Overflow PhysicalOverflow
	// RoundingScale is the scale factor used to commit this geometry.
	RoundingScale float32
	// Generation is the per-node revision incremented whenever any observable
	// field of this node's committed geometry changes.
	Generation uint64
}

// PhysicalGeometry returns id's committed canonical physical geometry.
// It returns (zero, false) for invalid, removed, hidden/collapsed, unrounded
// (RoundingScale == 0), coordinate-overflowed nodes, or nodes invalidated by a
// newer pending mutation on id or any ancestor.
func (t *Tree) PhysicalGeometry(id NodeID) (PhysicalGeometry, bool) {
	if !t.valid(id) || t.nodes[id].roundScale <= 0 || int(id) >= len(t.physGeoms) {
		return PhysicalGeometry{}, false
	}
	e := &t.physGeoms[id]
	if !e.valid || t.hasPendingSince(id, e.commitGen) {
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

// hasPendingSince reports whether id or any ancestor has an uncomputed pending
// mark recorded strictly after refGen.
func (t *Tree) hasPendingSince(id NodeID, refGen uint64) bool {
	for p := id; ; {
		n := &t.nodes[p]
		if n.pending && (int(p) >= len(t.physPendingGen) || t.physPendingGen[p] > refGen) {
			return true
		}
		if !n.hasParent {
			return false
		}
		p = n.parent
	}
}

// edgeID identifies a canonical edge within a single physical commit pass.
// Zero is reserved as the invalid sentinel.
type edgeID uint32

const invalidEdgeID edgeID = 0

// physCoord represents a root-relative continuous edge coordinate without
// RoundingOrigin. Its exact physical pixel position is:
//
//	(origin + logic) * scale + phys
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

func (p *physEdgePlan) alias(id edgeID) edgeID { return id }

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

// quantizeGutterThickness snaps a positive scrollbar gutter width to an integer
// physical pixel thickness symmetrically for LTR and RTL scrollports.
func quantizeGutterThickness(g float32, scale float64) int64 {
	if !(g > 0) {
		return 0
	}
	r := math.Floor(float64(g)*scale + 0.5)
	if math.IsNaN(r) || math.IsInf(r, 0) || r <= 0 {
		return 0
	}
	if r > math.MaxInt32 {
		return math.MaxInt32
	}
	return int64(r)
}

func (p *physEdgePlan) newEdge(c physCoord, origin float64) edgeID {
	px, ovf := quantizePhysEdge(c, origin, p.scale)
	id := edgeID(len(p.edges))
	p.edges = append(p.edges, edgeRecord{coord: c, pixel: px, overflow: ovf})
	return id
}

func (p *physEdgePlan) newX(c physCoord) edgeID { return p.newEdge(c, p.originX) }
func (p *physEdgePlan) newY(c physCoord) edgeID { return p.newEdge(c, p.originY) }

func (p *physEdgePlan) addAxis(base edgeID, axis absoluteAxis, dLogic, dPhys float64) edgeID {
	if dLogic == 0 && dPhys == 0 {
		return p.alias(base)
	}
	bc := p.edges[base].coord
	c := physCoord{logic: bc.logic + dLogic, phys: bc.phys + dPhys}
	if axis == absoluteAxisHorizontal {
		return p.newX(c)
	}
	return p.newY(c)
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

// insetAxis implements bounded inner-box derivation:
//
//	L  = max(0, hi - lo)
//	s' = clamp(s, 0, L)
//	e' = clamp(e, 0, L - s')
//	return [lo + s', lo + L - e']
//
// Preserves exact alias edgeIDs for zero insets and guarantees result ⊆ [lo, hi].
func (p *physEdgePlan) insetAxis(lo, hi edgeID, axis absoluteAxis, sLogic, sPhys, eLogic, ePhys float64) (edgeID, edgeID) {
	if p.edges[lo].overflow || p.edges[hi].overflow {
		return lo, hi
	}
	lPhys := max(0.0, p.diffPhys(hi, lo))
	sRaw := sLogic*p.scale + sPhys
	eRaw := eLogic*p.scale + ePhys

	var outLo edgeID
	var sClamped float64
	switch {
	case sRaw <= 0:
		outLo = p.alias(lo)
	case sRaw >= lPhys:
		outLo = p.addAxis(lo, axis, 0, lPhys)
		sClamped = lPhys
	default:
		outLo = p.addAxis(lo, axis, sLogic, sPhys)
		sClamped = sRaw
	}

	rem := max(0.0, lPhys-sClamped)
	var outHi edgeID
	switch {
	case eRaw <= 0:
		if p.diffPhys(hi, lo) <= 0 {
			outHi = p.alias(outLo)
		} else {
			outHi = p.alias(hi)
		}
	case eRaw >= rem:
		outHi = p.alias(outLo)
	default:
		outHi = p.addAxis(hi, axis, -eLogic, -ePhys)
	}
	return outLo, outHi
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

// clampPhysRectInside enforces pixel-level containment inner ⊆ outer after
// rounding when fractional-DPI ties produce a 1-px inversion on tiny boxes.
func clampPhysRectInside(inner, outer PhysRect) PhysRect {
	x0 := min(max(inner.X0, outer.X0), outer.X1)
	y0 := min(max(inner.Y0, outer.Y0), outer.Y1)
	x1 := max(min(inner.X1, outer.X1), x0)
	y1 := max(min(inner.Y1, outer.Y1), y0)
	return PhysRect{X0: x0, Y0: y0, X1: x1, Y1: y1}
}

type physAxisExtents struct {
	hasX, hasY               bool
	minX, maxX               physCoord
	minY, maxY               physCoord
	minXFromBox, maxXFromBox bool
	minYFromBox, maxYFromBox bool
}

type physGeomEntry struct {
	geom         PhysicalGeometry
	commitGen    uint64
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

// physGeomObservableEq compares only caller-visible geometry fields (excluding
// internal replay cache keys such as lastOrigin).
func physGeomObservableEq(a, b physGeomEntry) bool {
	if a.valid != b.valid {
		return false
	}
	if !a.valid {
		return true
	}
	return physGeomPayloadEq(a.geom, b.geom)
}

func physExtentsBitEq(a, b physAxisExtents) bool {
	return a.hasX == b.hasX && a.hasY == b.hasY &&
		a.minXFromBox == b.minXFromBox && a.maxXFromBox == b.maxXFromBox &&
		a.minYFromBox == b.minYFromBox && a.maxYFromBox == b.maxYFromBox &&
		a.minX.bitEq(b.minX) && a.maxX.bitEq(b.maxX) &&
		a.minY.bitEq(b.minY) && a.maxY.bitEq(b.maxY)
}

// physGeomCacheKeyEq compares both observable geometry and subtree-skip replay
// keys (including lastOrigin and lastOverflow).
func physGeomCacheKeyEq(a, b physGeomEntry) bool {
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

// physSizeKind is emitted directly by the solver branch that produced a size
// (never inferred retroactively from the final float32 value).
type physSizeKind uint8

const (
	physSizeTargetLiteral physSizeKind = iota
	physSizeExactBorderBox
	physSizeExactContentBox
	physSizeFrozenPercent
	physSizeCertifiedPaddingBorder
)

type physSizeDecision struct {
	kind    physSizeKind
	value   float32
	percent float32
}

func evalPhysSizeDecision(d physSizeDecision, parentInner physSpan, padSum float64, physBorderSum int64) physSpan {
	switch d.kind {
	case physSizeExactBorderBox:
		return physSpan{logic: float64(d.value)}
	case physSizeExactContentBox:
		return physSpan{logic: float64(d.value), phys: float64(physBorderSum)}
	case physSizeFrozenPercent:
		return parentInner.scaleBy(float64(d.percent))
	case physSizeCertifiedPaddingBorder:
		return physSpan{logic: padSum, phys: float64(physBorderSum)}
	default:
		return physSpan{logic: float64(d.value)}
	}
}

func makePhysSizeDecision(dim Dimension, boxSizing BoxSizing, actual, padSum float32, ctx optF32, pbFloor, modified bool) physSizeDecision {
	if pbFloor {
		return physSizeDecision{kind: physSizeCertifiedPaddingBorder, value: actual}
	}
	if modified {
		return physSizeDecision{kind: physSizeTargetLiteral, value: actual}
	}
	switch dim.Kind {
	case DimLength:
		if boxSizing == ContentBox {
			return physSizeDecision{kind: physSizeExactContentBox, value: dim.Value + padSum}
		}
		return physSizeDecision{kind: physSizeExactBorderBox, value: dim.Value}
	case DimPercent:
		if boxSizing == BorderBox && ctx.isSome() {
			return physSizeDecision{kind: physSizeFrozenPercent, value: actual, percent: dim.Value}
		}
	default:
	}
	return physSizeDecision{kind: physSizeTargetLiteral, value: actual}
}

func borderSumH(b Rect[int32]) int64 { return int64(b.Left) + int64(b.Right) }
func borderSumV(b Rect[int32]) int64 { return int64(b.Top) + int64(b.Bottom) }

// gridOOFLineRef freezes a Grid OOF positioning-area edge to either a resolved
// track edge or a container Scrollport fallback edge.
type gridOOFLineRef struct {
	fromTrack bool
	useEnd    bool
	trackIdx  int32
	fbEnd     bool
}

type oofAxisMode uint8

const (
	oofModeStatic oofAxisMode = iota
	oofModeStartOnly
	oofModeEndOnly
	oofModeBothStretch
	oofModeBothAutoMargin
	oofModeBothAlignIMCB
	oofModeBothAlignLimit
)

// oofAxisDecision records the exact solver branch chosen for one axis of an
// out-of-flow box so physical projection never re-evaluates CSS rules.
type oofAxisDecision struct {
	mode          oofAxisMode
	imcbCollapsed bool
	collapseStart bool
	alignEdge     axisStaticEdge
	clampLimit    bool
	staticOffset  float32
	insetStart    optF32
	insetEnd      optF32
	marginStart   optF32
	marginEnd     optF32
	size          physSizeDecision
	limitUnbStart bool
	limitUnbEnd   bool
	isInline      bool
	reversed      bool
}

type physOOFPlan struct {
	node       NodeID
	isGrid     bool
	colRefs    [2]gridOOFLineRef
	rowRefs    [2]gridOOFLineRef
	x          oofAxisDecision
	y          oofAxisDecision
	padding    Rect[float32]
	physBorder Rect[int32]
}

type physRootSpec struct {
	root        NodeID
	isOOF       bool
	icbSize     Size[float32]
	oof         physOOFPlan
	location    Point[float32]
	width       physSizeDecision
	height      physSizeDecision
	padding     Rect[float32]
	physBorder  Rect[int32]
	isRTL       bool
	availWidth  optF32
	hasAvailW   bool
	availHeight optF32
	hasAvailH   bool
	relInsetX   float32
}

type physNodePlan struct {
	kind            physPlanKind
	valid           bool
	dirty           bool
	subtreeDirty    bool
	answerRev       uint64
	roundScale      float32
	padding         Rect[float32]
	physBorder      Rect[int32]
	scrollbarGutter Point[float32]
	overflow        Point[Overflow]
	isRTL           bool
	tailPadClosesX  bool
	tailPadClosesY  bool
	pbFloorW        bool
	pbFloorH        bool
	// Leaf payload.
	measuredSize     Size[float32]
	contentFitsFlowX bool
	contentFitsFlowY bool
	// Container index into Tree.physContainers (-1 when unused).
	containerIdx int32
}

type physContainerPlan struct {
	// Flex payload.
	dir           FlexDirection
	isWrapReverse bool
	justify       AlignContent
	crossDefinite bool
	flexLines     []physFlexLine
	flexItems     []physFlexItem
	// Grid payload.
	gridColAxis physGridAxisPlan
	gridRowAxis physGridAxisPlan
	gridCols    []physTrackPlan
	gridRows    []physTrackPlan
	gridItems   []physGridItemPlan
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
	closedFree      bool
	isGrowing       bool
	isShrinking     bool
	hadMinViolation bool
	factorSum       float64
	scaledShrinkSum float64
}

type physFlexItem struct {
	node           NodeID
	padding        Rect[float32]
	physBorder     Rect[int32]
	margin         Rect[float32]
	marginIsAuto   Rect[bool]
	relInset       Size[float32]
	flexBasis      float32
	innerFlexBasis float32
	flexGrow       float32
	flexShrink     float32
	mainDec        physSizeDecision
	crossDec       physSizeDecision
	offsetMain     float32
	offsetCross    float32
	stretchCross   bool
	finalPassFree  bool
}

type physGridAxisPlan struct {
	align           AlignContent
	freeSpace       float32
	emptyOffset     float32
	numNonCollapsed int
	closedFr        bool
	freeFactorSum   float64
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
	node         NodeID
	padding      Rect[float32]
	physBorder   Rect[int32]
	margin       Rect[optF32]
	colIndexes   line[uint16]
	rowIndexes   line[uint16]
	horizAlign   AlignItems
	vertAlign    AlignItems
	widthDec     physSizeDecision
	heightDec    physSizeDecision
	stretchX     bool
	stretchY     bool
	baselineShim float32
	relInset     Point[float32]
}

// physStageFrame tracks staged recipe state written during one PerformLayout
// invocation before atomic publication at cache.store.
type physStageFrame struct {
	kind             physPlanKind
	hasPlan          bool
	padding          Rect[float32]
	physBorder       Rect[int32]
	scrollbarGutter  Point[float32]
	overflow         Point[Overflow]
	isRTL            bool
	tailPadClosesX   bool
	tailPadClosesY   bool
	pbFloorW         bool
	pbFloorH         bool
	measuredSize     Size[float32]
	contentFitsFlowX bool
	contentFitsFlowY bool
	dir              FlexDirection
	isWrapReverse    bool
	justify          AlignContent
	crossDefinite    bool
	gridColAxis      physGridAxisPlan
	gridRowAxis      physGridAxisPlan
	flexLineStart    int
	flexItemStart    int
	gridColStart     int
	gridRowStart     int
	gridItemStart    int
	oofStart         int
}

type physStageBuffers struct {
	flexLines []physFlexLine
	flexItems []physFlexItem
	gridCols  []physTrackPlan
	gridRows  []physTrackPlan
	gridItems []physGridItemPlan
	oofItems  []physOOFPlan
}

func (s *physStageBuffers) reset() {
	s.flexLines = s.flexLines[:0]
	s.flexItems = s.flexItems[:0]
	s.gridCols = s.gridCols[:0]
	s.gridRows = s.gridRows[:0]
	s.gridItems = s.gridItems[:0]
	s.oofItems = s.oofItems[:0]
}

// physOverflowAcc accumulates unique adjusted contributions against Scrollport.
type physOverflowAcc struct {
	scrollport    physBox
	flowBox       physBox
	isScroll      bool
	isRTL         bool
	tailPadX      float32
	tailPadBottom float32
	tailClosesX   bool
	tailClosesY   bool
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
	childHasX     bool
	childHasY     bool
	leftOvf       float64
	rightOvf      float64
	topOvf        float64
	bottomOvf     float64
	flexViolation bool
}

func (a *physOverflowAcc) init(p *physEdgePlan, plan *physNodePlan, sp, flowBox physBox) {
	isScroll := plan.overflow.X.isScrollContainer() || plan.overflow.Y.isScrollContainer()
	tailPadX := plan.padding.Right
	if plan.isRTL {
		tailPadX = plan.padding.Left
	}
	*a = physOverflowAcc{
		scrollport:    sp,
		flowBox:       flowBox,
		isScroll:      isScroll,
		isRTL:         plan.isRTL,
		tailPadX:      tailPadX,
		tailPadBottom: plan.padding.Bottom,
		tailClosesX:   plan.tailPadClosesX,
		tailClosesY:   plan.tailPadClosesY,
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
	}
}

func (a *physOverflowAcc) foldEdgeMin(p *physEdgePlan, refEdge edgeID, refCoord physCoord, candEdge edgeID, candCoord physCoord, cur *float64, boxMin *physCoord, boxMinEdge *edgeID, fromSP *bool) {
	if candEdge != invalidEdgeID && candEdge == refEdge {
		return
	}
	diff := (refCoord.logic-candCoord.logic)*p.scale + (refCoord.phys - candCoord.phys)
	if diff <= 0 {
		return
	}
	if diff > *cur {
		*cur = diff
	}
	if candEdge != invalidEdgeID && candEdge == *boxMinEdge {
		return
	}
	if (boxMin.logic-candCoord.logic)*p.scale+(boxMin.phys-candCoord.phys) > 0 {
		*boxMin = candCoord
		*boxMinEdge = candEdge
		*fromSP = false
	}
}

func (a *physOverflowAcc) foldEdgeMax(p *physEdgePlan, refEdge edgeID, refCoord physCoord, candEdge edgeID, candCoord physCoord, cur *float64, boxMax *physCoord, boxMaxEdge *edgeID, fromSP *bool) {
	if candEdge != invalidEdgeID && candEdge == refEdge {
		return
	}
	diff := (candCoord.logic-refCoord.logic)*p.scale + (candCoord.phys - refCoord.phys)
	if diff <= 0 {
		return
	}
	if diff > *cur {
		*cur = diff
	}
	if candEdge != invalidEdgeID && candEdge == *boxMaxEdge {
		return
	}
	if (candCoord.logic-boxMax.logic)*p.scale+(candCoord.phys-boxMax.phys) > 0 {
		*boxMax = candCoord
		*boxMaxEdge = candEdge
		*fromSP = false
	}
}

// foldChild computes one adjusted contribution (adding the writing-direction
// end padding once for in-flow children of scroll containers, and using the
// solver TailPadClosesScrollport certificate to alias full-span ends to
// Scrollport) and updates Extent, Bounds, and propagated child extents from it.
func (a *physOverflowAcc) foldChild(p *physEdgePlan, childBox physBox, childExt physAxisExtents, isOOF bool) {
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
		a.updatePropagatedX(p.scale, minC, maxC)

		adjMinE, adjMinC := minE, minC
		adjMaxE, adjMaxC := maxE, maxC
		if a.isScroll && !isOOF {
			adjMinE, adjMinC, adjMaxE, adjMaxC = a.adjustScrollEndX(p, minE, minC, maxE, maxC)
		}
		a.foldEdgeMin(p, a.scrollport.x0, p.edges[a.scrollport.x0].coord, adjMinE, adjMinC, &a.leftOvf, &a.minX, &a.minXEdge, &a.minXFromSP)
		a.foldEdgeMax(p, a.scrollport.x1, p.edges[a.scrollport.x1].coord, adjMaxE, adjMaxC, &a.rightOvf, &a.maxX, &a.maxXEdge, &a.maxXFromSP)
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
		a.updatePropagatedY(p.scale, minC, maxC)

		adjMaxE, adjMaxC := maxE, maxC
		if a.isScroll && !isOOF {
			adjMaxE, adjMaxC = a.adjustScrollEndY(p, maxE, maxC)
		}
		a.foldEdgeMin(p, a.scrollport.y0, p.edges[a.scrollport.y0].coord, minE, minC, &a.topOvf, &a.minY, &a.minYEdge, &a.minYFromSP)
		a.foldEdgeMax(p, a.scrollport.y1, p.edges[a.scrollport.y1].coord, adjMaxE, adjMaxC, &a.bottomOvf, &a.maxY, &a.maxYEdge, &a.maxYFromSP)
	}
}

func (a *physOverflowAcc) adjustScrollEndX(p *physEdgePlan, minE edgeID, minC physCoord, maxE edgeID, maxC physCoord) (edgeID, physCoord, edgeID, physCoord) {
	if a.isRTL {
		if a.tailClosesX && minE != invalidEdgeID && minE == a.flowBox.x0 {
			return p.alias(a.scrollport.x0), p.edges[a.scrollport.x0].coord, maxE, maxC
		}
		if a.tailPadX != 0 {
			return invalidEdgeID, physCoord{logic: minC.logic - float64(a.tailPadX), phys: minC.phys}, maxE, maxC
		}
		return minE, minC, maxE, maxC
	}
	if a.tailClosesX && maxE != invalidEdgeID && maxE == a.flowBox.x1 {
		return minE, minC, p.alias(a.scrollport.x1), p.edges[a.scrollport.x1].coord
	}
	if a.tailPadX != 0 {
		return minE, minC, invalidEdgeID, physCoord{logic: maxC.logic + float64(a.tailPadX), phys: maxC.phys}
	}
	return minE, minC, maxE, maxC
}

func (a *physOverflowAcc) adjustScrollEndY(p *physEdgePlan, maxE edgeID, maxC physCoord) (edgeID, physCoord) {
	if a.tailClosesY && maxE != invalidEdgeID && maxE == a.flowBox.y1 {
		return p.alias(a.scrollport.y1), p.edges[a.scrollport.y1].coord
	}
	if a.tailPadBottom != 0 {
		return invalidEdgeID, physCoord{logic: maxC.logic + float64(a.tailPadBottom), phys: maxC.phys}
	}
	return maxE, maxC
}

func (a *physOverflowAcc) updatePropagatedX(scale float64, minC, maxC physCoord) {
	if !a.childHasX {
		a.childHasX = true
		a.childMinX, a.childMaxX = minC, maxC
		return
	}
	if (a.childMinX.logic-minC.logic)*scale+(a.childMinX.phys-minC.phys) > 0 {
		a.childMinX = minC
	}
	if (maxC.logic-a.childMaxX.logic)*scale+(maxC.phys-a.childMaxX.phys) > 0 {
		a.childMaxX = maxC
	}
}

func (a *physOverflowAcc) updatePropagatedY(scale float64, minC, maxC physCoord) {
	if !a.childHasY {
		a.childHasY = true
		a.childMinY, a.childMaxY = minC, maxC
		return
	}
	if (a.childMinY.logic-minC.logic)*scale+(a.childMinY.phys-minC.phys) > 0 {
		a.childMinY = minC
	}
	if (maxC.logic-a.childMaxY.logic)*scale+(maxC.phys-a.childMaxY.phys) > 0 {
		a.childMaxY = maxC
	}
}

func expandBoundEdge(base int32, fromSP bool, coord physCoord, origin, scale float64, isMax bool) int32 {
	if fromSP {
		return base
	}
	px, over := quantizePhysEdge(coord, origin, scale)
	if over {
		if isMax && coord.toPhys(origin, scale) > 0 {
			return math.MaxInt32
		}
		if !isMax && coord.toPhys(origin, scale) < 0 {
			return math.MinInt32
		}
		return base
	}
	if (isMax && px > base) || (!isMax && px < base) {
		return px
	}
	return base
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

func (a *physOverflowAcc) build(p *physEdgePlan, borderBox physBox, overflow Point[Overflow], spRect PhysRect, spValid bool) (PhysicalOverflow, physAxisExtents) {
	ovf := PhysicalOverflow{
		Extent: Rect[float64]{Left: a.leftOvf, Right: a.rightOvf, Top: a.topOvf, Bottom: a.bottomOvf},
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
		bx0 := expandBoundEdge(spRect.X0, a.minXFromSP, a.minX, p.originX, p.scale, false)
		bx1 := expandBoundEdge(spRect.X1, a.maxXFromSP, a.maxX, p.originX, p.scale, true)
		by0 := expandBoundEdge(spRect.Y0, a.minYFromSP, a.minY, p.originY, p.scale, false)
		by1 := expandBoundEdge(spRect.Y1, a.maxYFromSP, a.maxY, p.originY, p.scale, true)
		ovf.Bounds = PhysRect{X0: bx0, Y0: by0, X1: bx1, Y1: by1}
		ovf.PixelExtent = Rect[int32]{
			Left:   satNonNegDiff(spRect.X0, bx0),
			Right:  satNonNegDiff(bx1, spRect.X1),
			Top:    satNonNegDiff(spRect.Y0, by0),
			Bottom: satNonNegDiff(by1, spRect.Y1),
		}
	}

	bX0 := p.edges[borderBox.x0].coord
	bX1 := p.edges[borderBox.x1].coord
	bY0 := p.edges[borderBox.y0].coord
	bY1 := p.edges[borderBox.y1].coord

	isScroll := overflow.X.isScrollContainer() || overflow.Y.isScrollContainer()
	ext := physAxisExtents{
		hasX:        (bX1.logic-bX0.logic)*p.scale+(bX1.phys-bX0.phys) > 0,
		hasY:        (bY1.logic-bY0.logic)*p.scale+(bY1.phys-bY0.phys) > 0,
		minX:        bX0,
		maxX:        bX1,
		minY:        bY0,
		maxY:        bY1,
		minXFromBox: true,
		maxXFromBox: true,
		minYFromBox: true,
		maxYFromBox: true,
	}
	if !isScroll && overflow.X == OverflowVisible && a.childHasX {
		ext.hasX = true
		if (ext.minX.logic-a.childMinX.logic)*p.scale+(ext.minX.phys-a.childMinX.phys) > 0 {
			ext.minX, ext.minXFromBox = a.childMinX, false
		}
		if (a.childMaxX.logic-ext.maxX.logic)*p.scale+(a.childMaxX.phys-ext.maxX.phys) > 0 {
			ext.maxX, ext.maxXFromBox = a.childMaxX, false
		}
	}
	if !isScroll && overflow.Y == OverflowVisible && a.childHasY {
		ext.hasY = true
		if (ext.minY.logic-a.childMinY.logic)*p.scale+(ext.minY.phys-a.childMinY.phys) > 0 {
			ext.minY, ext.minYFromBox = a.childMinY, false
		}
		if (a.childMaxY.logic-ext.maxY.logic)*p.scale+(a.childMaxY.phys-ext.maxY.phys) > 0 {
			ext.maxY, ext.maxYFromBox = a.childMaxY, false
		}
	}
	return ovf, ext
}

// --- Side-table lifecycle and Answer-Bound publication ---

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

func (t *Tree) ensurePhysTablesLen(n int) {
	t.physRects = ensureSliceLen(t.physRects, n)
	t.physBorders = ensureSliceLen(t.physBorders, n)
	t.physGeoms = ensureSliceLen(t.physGeoms, n)
	t.physAnswerRev = ensureSliceLen(t.physAnswerRev, n)
	t.physPendingGen = ensureSliceLen(t.physPendingGen, n)
	t.ensurePhysPlansLen(n)
}

func (t *Tree) ensurePhysContainer(plan *physNodePlan) *physContainerPlan {
	if plan.containerIdx >= 0 && int(plan.containerIdx) < len(t.physContainers) {
		return &t.physContainers[plan.containerIdx]
	}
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
		return c
	}
	plan.containerIdx = int32(len(t.physContainers))
	t.physContainers = append(t.physContainers, physContainerPlan{})
	return &t.physContainers[plan.containerIdx]
}

func (t *Tree) hasValidPhysPlan(id NodeID, scale float32) bool {
	if int(id) >= len(t.physAnswerRev) || int(id) >= len(t.physPlans) {
		return false
	}
	rev := t.physAnswerRev[id]
	p := &t.physPlans[id]
	return rev != 0 && p.valid && p.answerRev == rev && f32BitEq(p.roundScale, scale)
}

func (t *Tree) invalidatePhysAnswer(id NodeID) {
	if int(id) < len(t.physAnswerRev) {
		t.physAnswerRev[id] = 0
	}
	if int(id) < len(t.physPlans) {
		t.physPlans[id].valid = false
		t.physPlans[id].dirty = true
	}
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
	if int(id) < len(t.physGeoms) {
		t.physGeoms[id].valid = false
		t.physGeoms[id].committed = false
	}
	t.invalidatePhysAnswer(id)
	for _, c := range t.nodes[id].children {
		t.invalidatePhysSubtree(c)
	}
}

func (t *Tree) invalidatePhysPlanSubtree(id NodeID) {
	t.invalidatePhysAnswer(id)
	for _, c := range t.nodes[id].children {
		t.invalidatePhysPlanSubtree(c)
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

// --- Staged recipe builder (published atomically with n.cache.store) ---

func (t *Tree) beginPhysStage() int {
	idx := len(t.physStageFrames)
	t.physStageFrames = append(t.physStageFrames, physStageFrame{
		flexLineStart: len(t.physStageBufs.flexLines),
		flexItemStart: len(t.physStageBufs.flexItems),
		gridColStart:  len(t.physStageBufs.gridCols),
		gridRowStart:  len(t.physStageBufs.gridRows),
		gridItemStart: len(t.physStageBufs.gridItems),
		oofStart:      len(t.physStageBufs.oofItems),
	})
	return idx
}

func (t *Tree) endPhysStage(idx int) {
	f := &t.physStageFrames[idx]
	t.physStageBufs.flexLines = t.physStageBufs.flexLines[:f.flexLineStart]
	t.physStageBufs.flexItems = t.physStageBufs.flexItems[:f.flexItemStart]
	t.physStageBufs.gridCols = t.physStageBufs.gridCols[:f.gridColStart]
	t.physStageBufs.gridRows = t.physStageBufs.gridRows[:f.gridRowStart]
	t.physStageBufs.gridItems = t.physStageBufs.gridItems[:f.gridItemStart]
	t.physStageBufs.oofItems = t.physStageBufs.oofItems[:f.oofStart]
	t.physStageFrames = t.physStageFrames[:idx]
}

func (t *Tree) stageHiddenPhysPlan(id NodeID) {
	if !t.shouldRecordPhysPlan() {
		return
	}
	t.ensurePhysPlansLen(len(t.nodes))
	t.physAnswerRev = ensureSliceLen(t.physAnswerRev, len(t.nodes))
	t.physAnswerRev[id] = 0
	p := &t.physPlans[id]
	cIdx := p.containerIdx
	*p = physNodePlan{
		kind:         physPlanHidden,
		valid:        true,
		dirty:        true,
		containerIdx: cIdx,
	}
	t.markPhysPlanDirty(id)
}

func (t *Tree) stageLeafPhysPlan(
	padding Rect[float32],
	physBorder Rect[int32],
	scrollbarGutter Point[float32],
	overflow Point[Overflow],
	isRTL bool,
	tailClosesX, tailClosesY bool,
	pbFloorW, pbFloorH bool,
	measuredSize Size[float32],
	contentFitsX, contentFitsY bool,
) {
	if len(t.physStageFrames) == 0 {
		return
	}
	f := &t.physStageFrames[len(t.physStageFrames)-1]
	f.kind = physPlanLeaf
	f.hasPlan = true
	f.padding = padding
	f.physBorder = physBorder
	f.scrollbarGutter = scrollbarGutter
	f.overflow = overflow
	f.isRTL = isRTL
	f.tailPadClosesX = tailClosesX
	f.tailPadClosesY = tailClosesY
	f.pbFloorW = pbFloorW
	f.pbFloorH = pbFloorH
	f.measuredSize = measuredSize
	f.contentFitsFlowX = contentFitsX
	f.contentFitsFlowY = contentFitsY
}

func (t *Tree) stageFlexPhysPlan(
	node NodeID,
	constants *algoConstants,
	padding Rect[float32],
	physBorder Rect[int32],
	lines []flexLine,
	crossDefinite bool,
	pbFloorW, pbFloorH bool,
) {
	if len(t.physStageFrames) == 0 {
		return
	}
	f := &t.physStageFrames[len(t.physStageFrames)-1]
	f.kind = physPlanFlex
	f.hasPlan = true
	f.padding = padding
	f.physBorder = physBorder
	f.scrollbarGutter = constants.scrollbarGutter
	f.overflow = t.nodes[node].style.Overflow
	f.isRTL = constants.layoutDirection.isRTL()
	f.tailPadClosesX = constants.containerSize.Width-horizontalAxisSum(constants.contentBoxInset) >= 0
	f.tailPadClosesY = constants.containerSize.Height-verticalAxisSum(constants.contentBoxInset) >= 0
	f.pbFloorW = pbFloorW
	f.pbFloorH = pbFloorH
	f.dir = constants.dir
	f.isWrapReverse = constants.isWrapReverse
	f.justify = constants.justifyContent
	f.crossDefinite = crossDefinite
	f.flexLineStart = len(t.physStageBufs.flexLines)
	f.flexItemStart = len(t.physStageBufs.flexItems)

	dir := constants.dir
	for li := range lines {
		ln := &lines[li]
		itemOff := len(t.physStageBufs.flexItems) - f.flexItemStart
		for ii := range ln.items {
			it := &ln.items[ii]
			t.physStageBufs.flexItems = append(t.physStageBufs.flexItems, physFlexItem{
				node:           it.node,
				padding:        it.padding,
				physBorder:     it.physBorder,
				margin:         it.margin,
				marginIsAuto:   it.marginIsAuto,
				relInset:       it.relativeInset,
				flexBasis:      it.flexBasis,
				innerFlexBasis: it.innerFlexBasis,
				flexGrow:       it.flexGrow,
				flexShrink:     it.flexShrink,
				mainDec:        it.physMainDec,
				crossDec:       it.physCrossDec,
				offsetMain:     it.offsetMain,
				offsetCross:    it.offsetCross,
				stretchCross:   it.physStretchApplied,
				finalPassFree:  it.finalPassFree,
			})
		}
		t.physStageBufs.flexLines = append(t.physStageBufs.flexLines, physFlexLine{
			itemStart:       itemOff,
			itemCount:       len(ln.items),
			crossSize:       ln.crossSize,
			offsetCross:     ln.offsetCross,
			gapMain:         constants.gap.main(dir),
			freeSpace:       ln.freeSpace,
			autoMarginCount: ln.autoMarginCount,
			closedFree:      ln.closedFree,
			isGrowing:       ln.isGrowing,
			isShrinking:     ln.isShrinking,
			hadMinViolation: ln.hadMinViolation,
			factorSum:       ln.factorSum,
			scaledShrinkSum: ln.scaledShrinkSum,
		})
	}
}

func (t *Tree) stageGridPhysPlan(
	node NodeID,
	c *gridContainerConstants,
	containerBorderBox Size[float32],
	columns, rows []gridTrack,
	colAxis, rowAxis physGridAxisPlan,
	boxes []physGridItemPlan,
	pbFloorW, pbFloorH bool,
) {
	if len(t.physStageFrames) == 0 {
		return
	}
	f := &t.physStageFrames[len(t.physStageFrames)-1]
	f.kind = physPlanGrid
	f.hasPlan = true
	f.padding = c.padding
	f.physBorder = c.physBorder
	f.scrollbarGutter = c.scrollbarGutter
	f.overflow = t.nodes[node].style.Overflow
	f.isRTL = c.direction.isRTL()
	f.tailPadClosesX = containerBorderBox.Width-horizontalAxisSum(c.contentBoxInset) >= 0
	f.tailPadClosesY = containerBorderBox.Height-verticalAxisSum(c.contentBoxInset) >= 0
	f.pbFloorW = pbFloorW
	f.pbFloorH = pbFloorH
	f.gridColAxis = colAxis
	f.gridRowAxis = rowAxis
	f.gridColStart = len(t.physStageBufs.gridCols)
	f.gridRowStart = len(t.physStageBufs.gridRows)
	f.gridItemStart = len(t.physStageBufs.gridItems)

	for i := range columns {
		tr := &columns[i]
		t.physStageBufs.gridCols = append(t.physStageBufs.gridCols, physTrackPlan{
			baseSize:    tr.baseSize,
			preFlexBase: tr.preFlexBaseSize,
			alignOffset: tr.alignOffset,
			flexFactor:  tr.flexFactor(),
			isGutter:    i%2 == 0,
			isCollapsed: tr.isCollapsed,
			isFree:      tr.isFree,
		})
	}
	for i := range rows {
		tr := &rows[i]
		t.physStageBufs.gridRows = append(t.physStageBufs.gridRows, physTrackPlan{
			baseSize:    tr.baseSize,
			preFlexBase: tr.preFlexBaseSize,
			alignOffset: tr.alignOffset,
			flexFactor:  tr.flexFactor(),
			isGutter:    i%2 == 0,
			isCollapsed: tr.isCollapsed,
			isFree:      tr.isFree,
		})
	}
	t.physStageBufs.gridItems = append(t.physStageBufs.gridItems, boxes...)
}

func (t *Tree) stageOOFPhysPlan(oof physOOFPlan) {
	if len(t.physStageFrames) == 0 {
		return
	}
	t.physStageBufs.oofItems = append(t.physStageBufs.oofItems, oof)
}

func (t *Tree) publishPhysPlan(id NodeID, scale float32, stageIdx int) {
	f := &t.physStageFrames[stageIdx]
	if !f.hasPlan {
		t.invalidatePhysAnswer(id)
		return
	}
	t.ensurePhysPlansLen(len(t.nodes))
	t.physAnswerRev = ensureSliceLen(t.physAnswerRev, len(t.nodes))
	t.nextAnswerRev++
	rev := t.nextAnswerRev

	p := &t.physPlans[id]
	cIdx := p.containerIdx
	*p = physNodePlan{
		kind:             f.kind,
		valid:            true,
		dirty:            true,
		answerRev:        rev,
		roundScale:       scale,
		padding:          f.padding,
		physBorder:       f.physBorder,
		scrollbarGutter:  f.scrollbarGutter,
		overflow:         f.overflow,
		isRTL:            f.isRTL,
		tailPadClosesX:   f.tailPadClosesX,
		tailPadClosesY:   f.tailPadClosesY,
		pbFloorW:         f.pbFloorW,
		pbFloorH:         f.pbFloorH,
		measuredSize:     f.measuredSize,
		contentFitsFlowX: f.contentFitsFlowX,
		contentFitsFlowY: f.contentFitsFlowY,
		containerIdx:     cIdx,
	}

	if f.kind == physPlanFlex || f.kind == physPlanGrid {
		c := t.ensurePhysContainer(p)
		c.oofItems = append(c.oofItems[:0], t.physStageBufs.oofItems[f.oofStart:]...)
		if f.kind == physPlanFlex {
			c.dir = f.dir
			c.isWrapReverse = f.isWrapReverse
			c.justify = f.justify
			c.crossDefinite = f.crossDefinite
			c.flexLines = append(c.flexLines[:0], t.physStageBufs.flexLines[f.flexLineStart:]...)
			c.flexItems = append(c.flexItems[:0], t.physStageBufs.flexItems[f.flexItemStart:]...)
			c.gridCols = c.gridCols[:0]
			c.gridRows = c.gridRows[:0]
			c.gridItems = c.gridItems[:0]
		} else {
			c.gridColAxis = f.gridColAxis
			c.gridRowAxis = f.gridRowAxis
			c.gridCols = append(c.gridCols[:0], t.physStageBufs.gridCols[f.gridColStart:]...)
			c.gridRows = append(c.gridRows[:0], t.physStageBufs.gridRows[f.gridRowStart:]...)
			c.gridItems = append(c.gridItems[:0], t.physStageBufs.gridItems[f.gridItemStart:]...)
			c.flexLines = c.flexLines[:0]
			c.flexItems = c.flexItems[:0]
		}
	}
	t.physAnswerRev[id] = rev
	t.markPhysPlanDirty(id)
}

// --- Physical commit engine ---

func (t *Tree) setPhysGeomEntry(id NodeID, next physGeomEntry) {
	if int(id) >= len(t.physGeoms) {
		t.physGeoms = ensureSliceLen(t.physGeoms, len(t.nodes))
	}
	prev := t.physGeoms[id]
	if physGeomCacheKeyEq(prev, next) {
		if prev.commitGen != next.commitGen {
			if !t.checkActive() {
				t.physGeomUndo = append(t.physGeomUndo, physGeomUndoEntry{id: id, prev: prev})
			}
			t.physGeoms[id].commitGen = next.commitGen
		}
		return
	}
	if !t.checkActive() {
		t.physGeomUndo = append(t.physGeomUndo, physGeomUndoEntry{id: id, prev: prev})
	}
	t.physGeoms[id] = next
}

// commitPhysicalGeometry projects the frozen solver recipes into the canonical
// float64 edge graph top-down from root.
func (t *Tree) commitPhysicalGeometry(root NodeID, scale float32, origin Point[float32], fullPass bool) {
	t.physGeoms = ensureSliceLen(t.physGeoms, len(t.nodes))
	t.ensurePhysPlansLen(len(t.nodes))
	var ep physEdgePlan
	ep.reset(t.physEdgeScratch, origin, scale)
	defer func() {
		t.physEdgeScratch = ep.edges[:0]
	}()

	rootBox := t.resolveRootPhysBox(&ep, root)
	t.commitPhysNode(&ep, root, rootBox, scale, origin, fullPass)
}

func (t *Tree) resolveRootPhysBox(ep *physEdgePlan, root NodeID) physBox {
	rs := &t.physRoot
	if rs.root != root {
		u := &t.nodes[root].unrounded
		x0 := ep.newX(physCoord{logic: float64(u.location.X)})
		y0 := ep.newY(physCoord{logic: float64(u.location.Y)})
		return physBox{
			x0: x0,
			y0: y0,
			x1: ep.addAxis(x0, absoluteAxisHorizontal, float64(u.size.Width), 0),
			y1: ep.addAxis(y0, absoluteAxisVertical, float64(u.size.Height), 0),
		}
	}
	if rs.isOOF {
		icbX0 := ep.newX(physCoord{})
		icbY0 := ep.newY(physCoord{})
		icb := physBox{
			x0: icbX0,
			y0: icbY0,
			x1: ep.addAxis(icbX0, absoluteAxisHorizontal, float64(rs.icbSize.Width), 0),
			y1: ep.addAxis(icbY0, absoluteAxisVertical, float64(rs.icbSize.Height), 0),
		}
		return resolveOOFPhysBox(ep, &rs.oof, icb)
	}
	padH := float64(rs.padding.Left) + float64(rs.padding.Right)
	padV := float64(rs.padding.Top) + float64(rs.padding.Bottom)
	bH := borderSumH(rs.physBorder)
	bV := borderSumV(rs.physBorder)
	var availW, availH physSpan
	if rs.hasAvailW {
		availW = physSpan{logic: float64(rs.availWidth)}
	}
	if rs.hasAvailH {
		availH = physSpan{logic: float64(rs.availHeight)}
	}
	wSpan := evalPhysSizeDecision(rs.width, availW, padH, bH)
	hSpan := evalPhysSizeDecision(rs.height, availH, padV, bV)

	var x0, x1 edgeID
	if rs.isRTL && rs.hasAvailW {
		x1 = ep.newX(physCoord{logic: float64(rs.availWidth) - float64(t.nodes[root].unrounded.margin.Right) + float64(rs.relInsetX)})
		x0 = ep.addAxis(x1, absoluteAxisHorizontal, -wSpan.logic, -wSpan.phys)
	} else {
		x0 = ep.newX(physCoord{logic: float64(rs.location.X)})
		x1 = ep.addAxis(x0, absoluteAxisHorizontal, wSpan.logic, wSpan.phys)
	}
	y0 := ep.newY(physCoord{logic: float64(rs.location.Y)})
	y1 := ep.addAxis(y0, absoluteAxisVertical, hSpan.logic, hSpan.phys)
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
			commitGen:  t.generation + 1,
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

func (t *Tree) deriveInnerBoxes(ep *physEdgePlan, plan *physNodePlan, box physBox) (padBox, contentBox, scrollport, flowBox physBox) {
	px0, px1 := ep.insetAxis(box.x0, box.x1, absoluteAxisHorizontal, 0, float64(plan.physBorder.Left), 0, float64(plan.physBorder.Right))
	py0, py1 := ep.insetAxis(box.y0, box.y1, absoluteAxisVertical, 0, float64(plan.physBorder.Top), 0, float64(plan.physBorder.Bottom))
	padBox = physBox{x0: px0, y0: py0, x1: px1, y1: py1}

	cx0, cx1 := ep.insetAxis(px0, px1, absoluteAxisHorizontal, float64(plan.padding.Left), 0, float64(plan.padding.Right), 0)
	cy0, cy1 := ep.insetAxis(py0, py1, absoluteAxisVertical, float64(plan.padding.Top), 0, float64(plan.padding.Bottom), 0)
	contentBox = physBox{x0: cx0, y0: cy0, x1: cx1, y1: cy1}

	gX := quantizeGutterThickness(plan.scrollbarGutter.X, ep.scale)
	gY := quantizeGutterThickness(plan.scrollbarGutter.Y, ep.scale)
	var gL, gR float64
	if plan.isRTL {
		gL = float64(gX)
	} else {
		gR = float64(gX)
	}
	sx0, sx1 := ep.insetAxis(px0, px1, absoluteAxisHorizontal, 0, gL, 0, gR)
	sy0, sy1 := ep.insetAxis(py0, py1, absoluteAxisVertical, 0, 0, 0, float64(gY))
	scrollport = physBox{x0: sx0, y0: sy0, x1: sx1, y1: sy1}

	var fx0, fx1, fy0, fy1 edgeID
	if plan.tailPadClosesX {
		fx0 = ep.addAxis(sx0, absoluteAxisHorizontal, float64(plan.padding.Left), 0)
		fx1 = ep.addAxis(sx1, absoluteAxisHorizontal, -float64(plan.padding.Right), 0)
	} else {
		pSpanX := ep.diffPhys(px1, px0)
		fSpanX := max(0.0, pSpanX-float64(gX)-(float64(plan.padding.Left)+float64(plan.padding.Right))*ep.scale)
		// Anchor at Scrollport start so an oversized gutter (g > Pspan) is
		// clamped identically to PaddingBox (matching flexbox.go and grid.go).
		fx0 = ep.addAxis(sx0, absoluteAxisHorizontal, float64(plan.padding.Left), 0)
		fx1 = ep.addAxis(fx0, absoluteAxisHorizontal, 0, fSpanX)
	}
	if plan.tailPadClosesY {
		fy0 = ep.addAxis(sy0, absoluteAxisVertical, float64(plan.padding.Top), 0)
		fy1 = ep.addAxis(sy1, absoluteAxisVertical, -float64(plan.padding.Bottom), 0)
	} else {
		pSpanY := ep.diffPhys(py1, py0)
		fSpanY := max(0.0, pSpanY-float64(gY)-(float64(plan.padding.Top)+float64(plan.padding.Bottom))*ep.scale)
		fy0 = ep.addAxis(sy0, absoluteAxisVertical, float64(plan.padding.Top), 0)
		fy1 = ep.addAxis(fy0, absoluteAxisVertical, 0, fSpanY)
	}
	flowBox = physBox{x0: fx0, y0: fy0, x1: fx1, y1: fy1}
	return padBox, contentBox, scrollport, flowBox
}

func (t *Tree) commitPhysNode(ep *physEdgePlan, id NodeID, box physBox, scale float32, origin Point[float32], fullPass bool) physAxisExtents {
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
	if !fullPass &&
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

	padBox, contentBox, scrollport, flowBox := t.deriveInnerBoxes(ep, plan, box)
	var acc physOverflowAcc
	acc.init(ep, plan, scrollport, flowBox)

	switch plan.kind {
	case physPlanLeaf:
		t.commitPhysLeafOverflow(ep, plan, flowBox, &acc)
	case physPlanFlex:
		t.commitPhysFlex(ep, id, plan, flowBox, scrollport, scale, origin, fullPass, &acc)
	case physPlanGrid:
		t.commitPhysGrid(ep, id, plan, flowBox, scrollport, scale, origin, fullPass, &acc)
	case physPlanNone, physPlanHidden:
	}

	bRect, bOK := ep.boxRect(box)
	pRect, pOK := ep.boxRect(padBox)
	cRect, cOK := ep.boxRect(contentBox)
	sRect, sOK := ep.boxRect(scrollport)
	allOK := bOK && pOK && cOK && sOK
	if allOK {
		pRect = clampPhysRectInside(pRect, bRect)
		cRect = clampPhysRectInside(cRect, pRect)
		sRect = clampPhysRectInside(sRect, pRect)
	}

	ovf, ext := acc.build(ep, box, plan.overflow, sRect, sOK)
	if !allOK {
		next := physGeomEntry{
			valid:        false,
			committed:    true,
			commitGen:    t.generation + 1,
			lastBox:      boxCoords,
			lastOrigin:   origin64,
			lastScale:    scale,
			lastOverflow: ext,
			geom:         PhysicalGeometry{Generation: prev.geom.Generation},
		}
		if prev.valid {
			next.geom.Generation = t.generation + 1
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
		commitGen:    t.generation + 1,
		valid:        true,
		committed:    true,
		lastBox:      boxCoords,
		lastOrigin:   origin64,
		lastScale:    scale,
		lastOverflow: ext,
	})
	return ext
}

func (t *Tree) commitPhysLeafOverflow(ep *physEdgePlan, plan *physNodePlan, flowBox physBox, acc *physOverflowAcc) {
	if plan.measuredSize.Width <= 0 && plan.measuredSize.Height <= 0 {
		return
	}
	var cx0, cx1 edgeID
	if plan.contentFitsFlowX {
		cx0 = ep.alias(flowBox.x0)
		cx1 = ep.alias(flowBox.x1)
	} else if plan.isRTL {
		cx1 = ep.alias(flowBox.x1)
		cx0 = ep.addAxis(cx1, absoluteAxisHorizontal, -float64(plan.measuredSize.Width), 0)
	} else {
		cx0 = ep.alias(flowBox.x0)
		cx1 = ep.addAxis(cx0, absoluteAxisHorizontal, float64(plan.measuredSize.Width), 0)
	}
	cy0 := ep.alias(flowBox.y0)
	var cy1 edgeID
	if plan.contentFitsFlowY {
		cy1 = ep.alias(flowBox.y1)
	} else {
		cy1 = ep.addAxis(cy0, absoluteAxisVertical, float64(plan.measuredSize.Height), 0)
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

// --- Flexbox physical projection ---

func flexVisualMainMargins(m Rect[float32], isRTLRow bool, dir FlexDirection) (lead, trail float64) {
	if isRTLRow {
		return float64(m.Right), float64(m.Left)
	}
	if dir.isRow() {
		return float64(m.Left), float64(m.Right)
	}
	return float64(m.Top), float64(m.Bottom)
}

func flexVisualMainAuto(m Rect[bool], isRTLRow bool, dir FlexDirection) (lead, trail bool) {
	if isRTLRow {
		return m.Right, m.Left
	}
	if dir.isRow() {
		return m.Left, m.Right
	}
	return m.Top, m.Bottom
}

func flexCrossMargins(m Rect[float32], dir FlexDirection) (start, end float64) {
	if dir.isRow() {
		return float64(m.Top), float64(m.Bottom)
	}
	return float64(m.Left), float64(m.Right)
}

func flexItemMainPadBorder(it *physFlexItem, dir FlexDirection) (float64, int64) {
	if dir.isRow() {
		return float64(it.padding.Left) + float64(it.padding.Right), borderSumH(it.physBorder)
	}
	return float64(it.padding.Top) + float64(it.padding.Bottom), borderSumV(it.physBorder)
}

func flexItemCrossPadBorder(it *physFlexItem, dir FlexDirection) (float64, int64) {
	if dir.isRow() {
		return float64(it.padding.Top) + float64(it.padding.Bottom), borderSumV(it.physBorder)
	}
	return float64(it.padding.Left) + float64(it.padding.Right), borderSumH(it.physBorder)
}

func (t *Tree) commitPhysFlex(
	ep *physEdgePlan,
	id NodeID,
	plan *physNodePlan,
	flowBox, scrollport physBox,
	scale float32,
	origin Point[float32],
	fullPass bool,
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

	mainStart, mainEnd := flowBox.x0, flowBox.x1
	crossStart, crossEnd := flowBox.y0, flowBox.y1
	mainAxis, crossAxis := absoluteAxisHorizontal, absoluteAxisVertical
	if !isRow {
		mainStart, mainEnd = flowBox.y0, flowBox.y1
		crossStart, crossEnd = flowBox.x0, flowBox.x1
		mainAxis, crossAxis = absoluteAxisVertical, absoluteAxisHorizontal
	}
	innerMainSpan := ep.spanBetween(mainStart, mainEnd)
	innerCrossSpan := ep.spanBetween(crossStart, crossEnd)

	lineCursor := crossStart
	if isRTLCol {
		lineCursor = crossEnd
	}
	numLines := len(cp.flexLines)
	for li := range numLines {
		lnIdx := li
		if cp.isWrapReverse {
			lnIdx = numLines - 1 - li
		}
		ln := &cp.flexLines[lnIdx]
		lineCrossSpan := physSpan{logic: float64(ln.crossSize)}
		var lineStart, lineEnd edgeID
		if numLines == 1 && cp.crossDefinite {
			lineStart = ep.alias(crossStart)
			lineEnd = ep.alias(crossEnd)
		} else if isRTLCol {
			lineEnd = ep.addAxis(lineCursor, crossAxis, -float64(ln.offsetCross), 0)
			lineStart = ep.addAxis(lineEnd, crossAxis, -lineCrossSpan.logic, -lineCrossSpan.phys)
			lineCursor = lineStart
		} else {
			lineStart = ep.addAxis(lineCursor, crossAxis, float64(ln.offsetCross), 0)
			lineEnd = ep.addAxis(lineStart, crossAxis, lineCrossSpan.logic, lineCrossSpan.phys)
			lineCursor = lineEnd
		}
		beforeL, beforeR, beforeT, beforeB := acc.leftOvf, acc.rightOvf, acc.topOvf, acc.bottomOvf
		t.commitPhysFlexLine(ep, cp, ln, mainStart, mainEnd, lineStart, lineEnd, mainAxis, crossAxis, innerMainSpan, innerCrossSpan, isRTLRow, scale, origin, fullPass, acc)
		// DE3: direct flex item min violation flag only when this line caused final main-axis overflow.
		if ln.hadMinViolation && flexMainOverflowIncreased(isRow, beforeL, beforeR, beforeT, beforeB, acc) {
			acc.flexViolation = true
		}
	}

	for i := range cp.oofItems {
		childBox := resolveOOFPhysBox(ep, &cp.oofItems[i], scrollport)
		ext := t.commitPhysNode(ep, cp.oofItems[i].node, childBox, scale, origin, fullPass)
		acc.foldChild(ep, childBox, ext, true)
	}
	t.invalidateHiddenChildren(id, len(cp.flexItems)+len(cp.oofItems), scale, origin)
}

func flexMainOverflowIncreased(isRow bool, bl, br, bt, bb float64, acc *physOverflowAcc) bool {
	if isRow {
		return acc.leftOvf > bl || acc.rightOvf > br
	}
	return acc.topOvf > bt || acc.bottomOvf > bb
}

type flexLineEmitter struct {
	tree           *Tree
	ep             *physEdgePlan
	dir            FlexDirection
	isRow          bool
	isRTLRow       bool
	mainAxis       absoluteAxis
	crossAxis      absoluteAxis
	startEdge      edgeID
	endEdge        edgeID
	lineStart      edgeID
	lineEnd        edgeID
	sign           float64
	innerMainSpan  physSpan
	innerCrossSpan physSpan
	items          []physFlexItem
	isReverse      bool
	scale          float32
	origin         Point[float32]
	fullPass       bool
	acc            *physOverflowAcc
	freePhysSpace  float64
	ln             *physFlexLine
	hasClosedFree  bool
}

func (em *flexLineEmitter) visual(k int) *physFlexItem {
	if em.isReverse {
		return &em.items[len(em.items)-1-k]
	}
	return &em.items[k]
}

func (em *flexLineEmitter) mainSpan(it *physFlexItem) physSpan {
	padSum, bSum := flexItemMainPadBorder(it, em.dir)
	return evalPhysSizeDecision(it.mainDec, em.innerMainSpan, padSum, bSum)
}

func (em *flexLineEmitter) crossSpan(it *physFlexItem) physSpan {
	padSum, bSum := flexItemCrossPadBorder(it, em.dir)
	return evalPhysSizeDecision(it.crossDec, em.innerCrossSpan, padSum, bSum)
}

func (em *flexLineEmitter) freeSpan(it *physFlexItem) physSpan {
	if !it.finalPassFree || !em.hasClosedFree {
		return em.mainSpan(it)
	}
	basisPhys := float64(it.flexBasis) * em.ep.scale
	var delta float64
	if em.ln.isGrowing && em.ln.factorSum > 0 {
		delta = em.freePhysSpace * (float64(it.flexGrow) / em.ln.factorSum)
	} else if em.ln.isShrinking && em.ln.scaledShrinkSum > 0 {
		delta = em.freePhysSpace * (float64(it.innerFlexBasis) * float64(it.flexShrink) / em.ln.scaledShrinkSum)
	}
	return physSpan{phys: basisPhys + delta}
}

func (em *flexLineEmitter) place(it *physFlexItem, boxStart, boxEnd edgeID) {
	relMain := float64(it.relInset.main(em.dir))
	relCross := float64(it.relInset.cross(em.dir))
	bxMain0, bxMain1 := boxStart, boxEnd
	if em.isRTLRow {
		bxMain0, bxMain1 = boxEnd, boxStart
		if relMain != 0 {
			bxMain0 = em.ep.addAxis(bxMain0, em.mainAxis, -relMain, 0)
			bxMain1 = em.ep.addAxis(bxMain1, em.mainAxis, -relMain, 0)
		}
	} else if relMain != 0 {
		bxMain0 = em.ep.addAxis(bxMain0, em.mainAxis, relMain, 0)
		bxMain1 = em.ep.addAxis(bxMain1, em.mainAxis, relMain, 0)
	}

	cmStart, cmEnd := flexCrossMargins(it.margin, em.dir)
	var bxCross0, bxCross1 edgeID
	if it.stretchCross {
		bxCross0, bxCross1 = em.ep.insetAxis(em.lineStart, em.lineEnd, em.crossAxis, cmStart, 0, cmEnd, 0)
	} else {
		cSpan := em.crossSpan(it)
		bxCross0 = em.ep.addAxis(em.lineStart, em.crossAxis, float64(it.offsetCross)+cmStart, 0)
		bxCross1 = em.ep.addAxis(bxCross0, em.crossAxis, cSpan.logic, cSpan.phys)
	}
	if relCross != 0 {
		bxCross0 = em.ep.addAxis(bxCross0, em.crossAxis, relCross, 0)
		bxCross1 = em.ep.addAxis(bxCross1, em.crossAxis, relCross, 0)
	}

	childBox := physBox{x0: bxCross0, x1: bxCross1, y0: bxMain0, y1: bxMain1}
	if em.isRow {
		childBox = physBox{x0: bxMain0, x1: bxMain1, y0: bxCross0, y1: bxCross1}
	}
	ext := em.tree.commitPhysNode(em.ep, it.node, childBox, em.scale, em.origin, em.fullPass)
	em.acc.foldChild(em.ep, childBox, ext, false)
}

func (em *flexLineEmitter) emitClosedFree(lastFree int) {
	n := len(em.items)
	ep, sign, ax := em.ep, em.sign, em.mainAxis
	cursor := em.startEdge
	for k := range lastFree {
		it := em.visual(k)
		lead, trail := flexVisualMainMargins(it.margin, em.isRTLRow, em.dir)
		mStart := ep.addAxis(cursor, ax, sign*float64(it.offsetMain), 0)
		boxStart := ep.addAxis(mStart, ax, sign*lead, 0)
		sp := em.freeSpan(it)
		boxEnd := ep.addAxis(boxStart, ax, sign*sp.logic, sign*sp.phys)
		em.place(it, boxStart, boxEnd)
		cursor = ep.addAxis(boxEnd, ax, sign*trail, 0)
	}

	tail := em.endEdge
	for k := n - 1; k > lastFree; k-- {
		it := em.visual(k)
		lead, trail := flexVisualMainMargins(it.margin, em.isRTLRow, em.dir)
		boxEnd := ep.addAxis(tail, ax, -sign*trail, 0)
		sp := em.freeSpan(it)
		boxStart := ep.addAxis(boxEnd, ax, -sign*sp.logic, -sign*sp.phys)
		mStart := ep.addAxis(boxStart, ax, -sign*lead, 0)
		tail = ep.addAxis(mStart, ax, -sign*float64(it.offsetMain), 0)
	}

	bridge := em.visual(lastFree)
	bLead, bTrail := flexVisualMainMargins(bridge.margin, em.isRTLRow, em.dir)
	bMStart := ep.addAxis(cursor, ax, sign*float64(bridge.offsetMain), 0)
	bStart := ep.addAxis(bMStart, ax, sign*bLead, 0)
	bEnd := ep.addAxis(tail, ax, -sign*bTrail, 0)
	em.place(bridge, bStart, bEnd)

	tail = em.endEdge
	for k := n - 1; k > lastFree; k-- {
		it := em.visual(k)
		lead, trail := flexVisualMainMargins(it.margin, em.isRTLRow, em.dir)
		boxEnd := ep.addAxis(tail, ax, -sign*trail, 0)
		sp := em.freeSpan(it)
		boxStart := ep.addAxis(boxEnd, ax, -sign*sp.logic, -sign*sp.phys)
		em.place(it, boxStart, boxEnd)
		mStart := ep.addAxis(boxStart, ax, -sign*lead, 0)
		tail = ep.addAxis(mStart, ax, -sign*float64(it.offsetMain), 0)
	}
}

func (em *flexLineEmitter) emitReverse() {
	n := len(em.items)
	ep, sign, ax := em.ep, em.sign, em.mainAxis
	tail := em.endEdge
	for k := n - 1; k >= 0; k-- {
		it := em.visual(k)
		lead, trail := flexVisualMainMargins(it.margin, em.isRTLRow, em.dir)
		sp := em.mainSpan(it)
		boxEnd := ep.addAxis(tail, ax, -sign*trail, 0)
		boxStart := ep.addAxis(boxEnd, ax, -sign*sp.logic, -sign*sp.phys)
		em.place(it, boxStart, boxEnd)
		mStart := ep.addAxis(boxStart, ax, -sign*lead, 0)
		if k > 0 {
			tail = ep.addAxis(mStart, ax, -sign*float64(em.ln.gapMain), 0)
		} else {
			tail = mStart
		}
	}
}

func (em *flexLineEmitter) emitJustified(justify AlignContent, totalGapPhys, innerMainPhys, gapPhys float64) bool {
	n := len(em.items)
	flushEnd := justify == AlignContentEnd ||
		(justify == AlignContentFlexEnd && !em.isReverse) ||
		(justify == AlignContentFlexStart && em.isReverse)
	if flushEnd {
		em.emitReverse()
		return true
	}
	if justify != AlignContentSpaceBetween && justify != AlignContentCenter && justify != AlignContentSpaceAround && justify != AlignContentSpaceEvenly {
		return false
	}
	used := totalGapPhys
	for k := range n {
		it := em.visual(k)
		lead, trail := flexVisualMainMargins(it.margin, em.isRTLRow, em.dir)
		used += em.mainSpan(it).toPhys(em.ep.scale) + (lead+trail)*em.ep.scale
	}
	freePhys := innerMainPhys - used
	if freePhys < 0 {
		return false
	}
	var startOffPhys, stepPhys float64
	switch justify {
	case AlignContentSpaceBetween:
		if n < 2 {
			return false
		}
		stepPhys = gapPhys + freePhys/float64(n-1)
	case AlignContentCenter:
		startOffPhys = freePhys / 2
		stepPhys = gapPhys
	case AlignContentSpaceAround:
		unit := freePhys / float64(n)
		startOffPhys = unit / 2
		stepPhys = gapPhys + unit
	case AlignContentSpaceEvenly:
		unit := freePhys / float64(n+1)
		startOffPhys = unit
		stepPhys = gapPhys + unit
	default:
		return false
	}
	ep, sign, ax := em.ep, em.sign, em.mainAxis
	cursor := ep.addAxis(em.startEdge, ax, 0, sign*startOffPhys)
	for k := range n {
		it := em.visual(k)
		lead, trail := flexVisualMainMargins(it.margin, em.isRTLRow, em.dir)
		sp := em.mainSpan(it)
		var boxStart, boxEnd edgeID
		if justify == AlignContentSpaceBetween && k == n-1 {
			boxEnd = ep.addAxis(em.endEdge, ax, -sign*trail, 0)
			boxStart = ep.addAxis(boxEnd, ax, -sign*sp.logic, -sign*sp.phys)
		} else {
			boxStart = ep.addAxis(cursor, ax, sign*lead, 0)
			boxEnd = ep.addAxis(boxStart, ax, sign*sp.logic, sign*sp.phys)
		}
		em.place(it, boxStart, boxEnd)
		cursor = ep.addAxis(boxEnd, ax, sign*trail, sign*stepPhys)
	}
	return true
}

func (em *flexLineEmitter) emitForward(useAutoMargin bool, autoMarginPhys float64) {
	n := len(em.items)
	ep, sign, ax := em.ep, em.sign, em.mainAxis
	cursor := em.startEdge
	seenAuto := 0
	for k := range n {
		it := em.visual(k)
		lead, trail := flexVisualMainMargins(it.margin, em.isRTLRow, em.dir)
		leadAuto, trailAuto := flexVisualMainAuto(it.marginIsAuto, em.isRTLRow, em.dir)
		leadPhys, trailPhys := 0.0, 0.0
		if useAutoMargin && leadAuto {
			seenAuto++
			lead, leadPhys = 0, autoMarginPhys
		}
		if useAutoMargin && trailAuto {
			seenAuto++
			trail, trailPhys = 0, autoMarginPhys
		}
		mStart := ep.addAxis(cursor, ax, sign*float64(it.offsetMain), 0)
		boxStart := ep.addAxis(mStart, ax, sign*lead, sign*leadPhys)
		sp := em.mainSpan(it)
		var boxEnd edgeID
		if useAutoMargin && k == n-1 && trailAuto && seenAuto == em.ln.autoMarginCount {
			boxEnd = ep.addAxis(em.endEdge, ax, 0, -sign*autoMarginPhys)
			boxStart = ep.addAxis(boxEnd, ax, -sign*sp.logic, -sign*sp.phys)
		} else {
			boxEnd = ep.addAxis(boxStart, ax, sign*sp.logic, sign*sp.phys)
		}
		em.place(it, boxStart, boxEnd)
		cursor = ep.addAxis(boxEnd, ax, sign*trail, sign*trailPhys)
	}
}

func (t *Tree) commitPhysFlexLine(
	ep *physEdgePlan,
	cp *physContainerPlan,
	ln *physFlexLine,
	mainStart, mainEnd, lineStart, lineEnd edgeID,
	mainAxis, crossAxis absoluteAxis,
	innerMainSpan, innerCrossSpan physSpan,
	isRTLRow bool,
	scale float32,
	origin Point[float32],
	fullPass bool,
	acc *physOverflowAcc,
) {
	n := ln.itemCount
	if n == 0 {
		return
	}
	dir := cp.dir
	startEdge, endEdge, sign := mainStart, mainEnd, 1.0
	if isRTLRow {
		startEdge, endEdge, sign = mainEnd, mainStart, -1.0
	}
	em := flexLineEmitter{
		tree:           t,
		ep:             ep,
		dir:            dir,
		isRow:          dir.isRow(),
		isRTLRow:       isRTLRow,
		mainAxis:       mainAxis,
		crossAxis:      crossAxis,
		startEdge:      startEdge,
		endEdge:        endEdge,
		lineStart:      lineStart,
		lineEnd:        lineEnd,
		sign:           sign,
		innerMainSpan:  innerMainSpan,
		innerCrossSpan: innerCrossSpan,
		items:          cp.flexItems[ln.itemStart : ln.itemStart+n],
		isReverse:      dir.isReverse(),
		scale:          scale,
		origin:         origin,
		fullPass:       fullPass,
		acc:            acc,
		ln:             ln,
	}

	lastFree := -1
	if ln.closedFree && ln.autoMarginCount == 0 {
		for k := n - 1; k >= 0; k-- {
			if em.visual(k).finalPassFree {
				lastFree = k
				break
			}
		}
	}

	innerMainPhys := innerMainSpan.toPhys(ep.scale)
	gapPhys := float64(ln.gapMain) * ep.scale
	totalGapPhys := 0.0
	if n > 1 {
		totalGapPhys = gapPhys * float64(n-1)
	}

	if lastFree >= 0 {
		usedBase := totalGapPhys
		for k := range n {
			it := em.visual(k)
			lead, trail := flexVisualMainMargins(it.margin, isRTLRow, dir)
			usedBase += (lead + trail) * ep.scale
			if it.finalPassFree {
				usedBase += float64(it.flexBasis) * ep.scale
			} else {
				usedBase += em.mainSpan(it).toPhys(ep.scale)
			}
		}
		em.hasClosedFree = true
		em.freePhysSpace = innerMainPhys - usedBase
		em.emitClosedFree(lastFree)
		return
	}

	useAutoMargin := ln.autoMarginCount > 0 && ln.freeSpace > 0
	autoMarginPhys := 0.0
	if useAutoMargin {
		usedNonAuto := totalGapPhys
		for k := range n {
			it := em.visual(k)
			lead, trail := flexVisualMainMargins(it.margin, isRTLRow, dir)
			leadAuto, trailAuto := flexVisualMainAuto(it.marginIsAuto, isRTLRow, dir)
			usedNonAuto += em.mainSpan(it).toPhys(ep.scale)
			if !leadAuto {
				usedNonAuto += lead * ep.scale
			}
			if !trailAuto {
				usedNonAuto += trail * ep.scale
			}
		}
		if rem := innerMainPhys - usedNonAuto; rem > 0 {
			autoMarginPhys = rem / float64(ln.autoMarginCount)
		} else {
			useAutoMargin = false
		}
	}

	if ln.freeSpace > 0 && !useAutoMargin {
		justify := applyAlignmentFallback(ln.freeSpace, n, cp.justify)
		if em.emitJustified(justify, totalGapPhys, innerMainPhys, gapPhys) {
			return
		}
	}
	em.emitForward(useAutoMargin, autoMarginPhys)
}

// --- Grid physical projection ---

func (t *Tree) commitPhysGrid(
	ep *physEdgePlan,
	id NodeID,
	plan *physNodePlan,
	flowBox, scrollport physBox,
	scale float32,
	origin Point[float32],
	fullPass bool,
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

	// Grid tracks always originate at the internal FlowBox F (after padding and gutter).
	buildGridAxisEdges(ep, flowBox.x0, flowBox.x1, absoluteAxisHorizontal, cp.gridCols, &cp.gridColAxis, plan.isRTL, colLines)
	buildGridAxisEdges(ep, flowBox.y0, flowBox.y1, absoluteAxisVertical, cp.gridRows, &cp.gridRowAxis, false, rowLines)

	for i := range cp.gridItems {
		it := &cp.gridItems[i]
		areaLeft := colLines[2*(int(it.colIndexes.start)+1)]
		areaRight := colLines[2*int(it.colIndexes.end)]
		if plan.isRTL {
			areaLeft = colLines[2*(int(it.colIndexes.end)-1)]
			areaRight = colLines[2*int(it.colIndexes.start)]
		}
		areaTop := rowLines[2*(int(it.rowIndexes.start)+1)]
		areaBottom := rowLines[2*int(it.rowIndexes.end)]

		x0, x1 := alignGridItemPhysAxis(ep, areaLeft, areaRight, absoluteAxisHorizontal, it.horizAlign, it.widthDec, it.stretchX, it.margin.Left, it.margin.Right, float64(it.padding.Left)+float64(it.padding.Right), borderSumH(it.physBorder), plan.isRTL)
		y0, y1 := alignGridItemPhysAxis(ep, areaTop, areaBottom, absoluteAxisVertical, it.vertAlign, it.heightDec, it.stretchY, it.margin.Top, it.margin.Bottom, float64(it.padding.Top)+float64(it.padding.Bottom), borderSumV(it.physBorder), false)
		if it.baselineShim != 0 {
			y0 = ep.addAxis(y0, absoluteAxisVertical, float64(it.baselineShim), 0)
			y1 = ep.addAxis(y1, absoluteAxisVertical, float64(it.baselineShim), 0)
		}
		if it.relInset.X != 0 {
			x0 = ep.addAxis(x0, absoluteAxisHorizontal, float64(it.relInset.X), 0)
			x1 = ep.addAxis(x1, absoluteAxisHorizontal, float64(it.relInset.X), 0)
		}
		if it.relInset.Y != 0 {
			y0 = ep.addAxis(y0, absoluteAxisVertical, float64(it.relInset.Y), 0)
			y1 = ep.addAxis(y1, absoluteAxisVertical, float64(it.relInset.Y), 0)
		}
		childBox := physBox{x0: x0, y0: y0, x1: x1, y1: y1}
		ext := t.commitPhysNode(ep, it.node, childBox, scale, origin, fullPass)
		acc.foldChild(ep, childBox, ext, false)
	}

	for i := range cp.oofItems {
		oof := &cp.oofItems[i]
		area := scrollport
		if oof.isGrid {
			area = physBox{
				x0: resolveGridOOFLineEdge(oof.colRefs[0], colLines, scrollport.x0, scrollport.x1),
				x1: resolveGridOOFLineEdge(oof.colRefs[1], colLines, scrollport.x0, scrollport.x1),
				y0: resolveGridOOFLineEdge(oof.rowRefs[0], rowLines, scrollport.y0, scrollport.y1),
				y1: resolveGridOOFLineEdge(oof.rowRefs[1], rowLines, scrollport.y0, scrollport.y1),
			}
			// Match grid.go resolveAbsoluteGridAxis: spanning a collapsed track
			// with adjacent gutters may invert start/end; clamp to zero span.
			if ep.diffPhys(area.x1, area.x0) < 0 {
				if plan.isRTL {
					area.x0 = ep.alias(area.x1)
				} else {
					area.x1 = ep.alias(area.x0)
				}
			}
			if ep.diffPhys(area.y1, area.y0) < 0 {
				area.y1 = ep.alias(area.y0)
			}
		}
		childBox := resolveOOFPhysBox(ep, oof, area)
		ext := t.commitPhysNode(ep, oof.node, childBox, scale, origin, fullPass)
		acc.foldChild(ep, childBox, ext, true)
	}
	t.invalidateHiddenChildren(id, len(cp.gridItems)+len(cp.oofItems), scale, origin)
}

func resolveGridOOFLineEdge(ref gridOOFLineRef, edges []edgeID, fbStart, fbEnd edgeID) edgeID {
	if !ref.fromTrack {
		if ref.fbEnd {
			return fbEnd
		}
		return fbStart
	}
	idx := int(ref.trackIdx) * 2
	if ref.useEnd {
		idx++
	}
	return edges[idx]
}

func gridTrackVisualIdx(vis, n int, reversed bool) int {
	if reversed {
		return n - 1 - vis
	}
	return vis
}

func buildGridAxisEdges(
	ep *physEdgePlan,
	startEdge, endEdge edgeID,
	axis absoluteAxis,
	tracks []physTrackPlan,
	axPlan *physGridAxisPlan,
	reversed bool,
	out []edgeID,
) {
	n := len(tracks)
	if n == 0 {
		return
	}
	axisPhys := ep.spanBetween(startEdge, endEdge).toPhys(ep.scale)
	if axPlan.closedFr && axPlan.freeFactorSum >= 1.0 {
		if buildGridAxisClosedFr(ep, startEdge, endEdge, axis, tracks, axPlan.freeFactorSum, axisPhys, reversed, out) {
			return
		}
	}
	if axPlan.freeSpace > 0 && axPlan.numNonCollapsed > 0 &&
		buildGridAxisAligned(ep, startEdge, endEdge, axis, tracks, axPlan.align, axisPhys, axPlan.numNonCollapsed, reversed, out) {
		return
	}
	buildGridAxisForward(ep, startEdge, axis, tracks, axPlan.emptyOffset, reversed, out)
}

func buildGridAxisClosedFr(
	ep *physEdgePlan,
	startEdge, endEdge edgeID,
	axis absoluteAxis,
	tracks []physTrackPlan,
	freeFactorSum, axisPhys float64,
	reversed bool,
	out []edgeID,
) bool {
	n := len(tracks)
	lastFreeVis := -1
	usedNonFree := 0.0
	for vis := range n {
		idx := gridTrackVisualIdx(vis, n, reversed)
		tr := &tracks[idx]
		if tr.isFree && tr.flexFactor > 0 {
			lastFreeVis = vis
		} else {
			usedNonFree += float64(tr.baseSize) * ep.scale
		}
	}
	freeAvail := axisPhys - usedNonFree
	if lastFreeVis < 0 || freeAvail < -1e-6*max(1.0, axisPhys) {
		return false
	}
	// Verify solver-frozen pre-flex lower bounds before closing free tracks.
	for vis := range n {
		tr := &tracks[gridTrackVisualIdx(vis, n, reversed)]
		if !tr.isFree {
			continue
		}
		share := freeAvail * (float64(tr.flexFactor) / freeFactorSum)
		minPhys := float64(tr.preFlexBase) * ep.scale
		if share < minPhys-1e-6*max(1.0, minPhys, math.Abs(share)) {
			return false
		}
	}

	cursor := startEdge
	for vis := range lastFreeVis {
		idx := gridTrackVisualIdx(vis, n, reversed)
		tr := &tracks[idx]
		s := cursor
		e := ep.addAxis(s, axis, float64(tr.baseSize), 0)
		if tr.isFree {
			e = ep.addAxis(s, axis, 0, freeAvail*(float64(tr.flexFactor)/freeFactorSum))
		}
		out[2*idx], out[2*idx+1] = s, e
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
		out[2*idx], out[2*idx+1] = s, e
		tail = s
	}
	idx := gridTrackVisualIdx(lastFreeVis, n, reversed)
	out[2*idx], out[2*idx+1] = ep.alias(cursor), ep.alias(tail)
	return true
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
	if align == AlignContentEnd || align == AlignContentFlexEnd {
		tail := endEdge
		for vis := n - 1; vis >= 0; vis-- {
			idx := gridTrackVisualIdx(vis, n, reversed)
			e := tail
			s := ep.addAxis(e, axis, -float64(tracks[idx].baseSize), 0)
			out[2*idx], out[2*idx+1] = s, e
			tail = s
		}
		return true
	}
	if align != AlignContentSpaceBetween || numNonCollapsed < 2 {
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
		e := ep.addAxis(s, axis, float64(tr.baseSize), 0)
		if isActive && seen == numNonCollapsed-1 {
			e = ep.alias(endEdge)
			s = ep.addAxis(e, axis, -float64(tr.baseSize), 0)
		}
		out[2*idx], out[2*idx+1] = s, e
		cursor = e
		if isActive {
			seen++
		}
	}
	return true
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
		out[2*idx], out[2*idx+1] = s, e
		cursor = e
	}
}

func alignGridItemPhysAxis(
	ep *physEdgePlan,
	areaStart, areaEnd edgeID,
	axis absoluteAxis,
	align AlignItems,
	sizeDec physSizeDecision,
	stretchApplied bool,
	marginStart, marginEnd optF32,
	padSum float64,
	bSum int64,
	isRTL bool,
) (edgeID, edgeID) {
	areaSpan := ep.spanBetween(areaStart, areaEnd)
	areaPhys := max(areaSpan.toPhys(ep.scale), 0)

	mStart := marginStart.unwrapOr(0)
	mEnd := marginEnd.unwrapOr(0)
	if stretchApplied {
		return ep.insetAxis(areaStart, areaEnd, axis, float64(mStart), 0, float64(mEnd), 0)
	}

	itemSpan := evalPhysSizeDecision(sizeDec, areaSpan, padSum, bSum)
	itemPhys := itemSpan.toPhys(ep.scale)
	nonAutoSum := (float64(mStart) + float64(mEnd)) * ep.scale
	keyword := resolveSelfAlignmentSafety(align, itemPhys+nonAutoSum > areaPhys)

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

	if keyword == AlignItemsCenter {
		s := ep.addAxis(areaStart, axis, 0, (areaPhys-itemPhys+rmStartPhys-rmEndPhys)/2)
		return s, ep.addAxis(s, axis, itemSpan.logic, itemSpan.phys)
	}
	if (keyword == AlignItemsEnd || keyword == AlignItemsFlexEnd) != isRTL {
		e := ep.addAxis(areaEnd, axis, 0, -rmEndPhys)
		return ep.addAxis(e, axis, -itemSpan.logic, -itemSpan.phys), e
	}
	s := ep.addAxis(areaStart, axis, 0, rmStartPhys)
	return s, ep.addAxis(s, axis, itemSpan.logic, itemSpan.phys)
}

// --- Out-of-flow physical projection (strictly follows solver oofAxisDecision) ---

func resolveOOFPhysBox(ep *physEdgePlan, oof *physOOFPlan, area physBox) physBox {
	padH := float64(oof.padding.Left) + float64(oof.padding.Right)
	padV := float64(oof.padding.Top) + float64(oof.padding.Bottom)
	bH := borderSumH(oof.physBorder)
	bV := borderSumV(oof.physBorder)
	x0, x1 := resolveOOFPhysAxis(ep, area.x0, area.x1, absoluteAxisHorizontal, &oof.x, padH, bH)
	y0, y1 := resolveOOFPhysAxis(ep, area.y0, area.y1, absoluteAxisVertical, &oof.y, padV, bV)
	return physBox{x0: x0, y0: y0, x1: x1, y1: y1}
}

func resolveOOFPhysAxis(ep *physEdgePlan, areaStart, areaEnd edgeID, axis absoluteAxis, dec *oofAxisDecision, padSum float64, bSum int64) (edgeID, edgeID) {
	areaSpan := ep.spanBetween(areaStart, areaEnd)
	szSpan := evalPhysSizeDecision(dec.size, areaSpan, padSum, bSum)
	inS := float64(dec.insetStart.unwrapOr(0))
	inE := float64(dec.insetEnd.unwrapOr(0))
	mS := float64(dec.marginStart.unwrapOr(0))
	mE := float64(dec.marginEnd.unwrapOr(0))

	if dec.mode == oofModeStatic {
		s := ep.addAxis(areaStart, axis, float64(dec.staticOffset), 0)
		return s, ep.addAxis(s, axis, szSpan.logic, szSpan.phys)
	}
	if dec.mode == oofModeStartOnly {
		s := ep.addAxis(areaStart, axis, inS+mS, 0)
		return s, ep.addAxis(s, axis, szSpan.logic, szSpan.phys)
	}
	if dec.mode == oofModeEndOnly {
		e := ep.addAxis(areaEnd, axis, -(inE + mE), 0)
		return ep.addAxis(e, axis, -szSpan.logic, -szSpan.phys), e
	}

	// Both insets are definite: collapse the solver-selected weaker edge when overconstrained.
	imcbStart := ep.addAxis(areaStart, axis, inS, 0)
	imcbEnd := ep.addAxis(areaEnd, axis, -inE, 0)
	if dec.imcbCollapsed {
		if dec.collapseStart {
			imcbStart = ep.alias(imcbEnd)
		} else {
			imcbEnd = ep.alias(imcbStart)
		}
	}

	switch dec.mode {
	case oofModeBothStretch:
		s := ep.addAxis(imcbStart, axis, mS, 0)
		e := ep.addAxis(imcbEnd, axis, -mE, 0)
		return s, e
	case oofModeBothAutoMargin:
		return resolveOOFAutoMargin(ep, imcbStart, imcbEnd, axis, dec, szSpan, mS, mE)
	case oofModeBothAlignLimit:
		return resolveOOFAlignLimit(ep, areaStart, areaEnd, imcbStart, imcbEnd, axis, dec, szSpan, mS, mE)
	case oofModeBothAlignIMCB:
		return alignOOFWithinEdges(ep, imcbStart, imcbEnd, axis, dec.alignEdge, szSpan, mS*ep.scale, mE*ep.scale)
	default:
		s := ep.addAxis(imcbStart, axis, mS, 0)
		return s, ep.addAxis(s, axis, szSpan.logic, szSpan.phys)
	}
}

func resolveOOFAutoMargin(ep *physEdgePlan, imcbStart, imcbEnd edgeID, axis absoluteAxis, dec *oofAxisDecision, szSpan physSpan, mS, mE float64) (edgeID, edgeID) {
	freePhys := ep.diffPhys(imcbEnd, imcbStart) - szSpan.toPhys(ep.scale)
	var rmS float64
	switch {
	case dec.marginStart.isSome():
		rmS = mS * ep.scale
	case dec.marginEnd.isSome():
		rmS = freePhys - mE*ep.scale
	case freePhys < 0 && dec.isInline:
		if dec.reversed {
			rmS = freePhys
		}
	default:
		rmS = freePhys / 2
	}
	s := ep.addAxis(imcbStart, axis, 0, rmS)
	return s, ep.addAxis(s, axis, szSpan.logic, szSpan.phys)
}

func resolveOOFAlignLimit(ep *physEdgePlan, areaStart, areaEnd, imcbStart, imcbEnd edgeID, axis absoluteAxis, dec *oofAxisDecision, szSpan physSpan, mS, mE float64) (edgeID, edgeID) {
	cbPhys := ep.diffPhys(areaEnd, areaStart)
	imcbS := ep.diffPhys(imcbStart, areaStart)
	imcbE := ep.diffPhys(imcbEnd, areaStart)
	limS := min(imcbS, 0)
	limE := max(imcbE, cbPhys)
	if dec.limitUnbStart {
		limS = math.Inf(-1)
	}
	if dec.limitUnbEnd {
		limE = math.Inf(1)
	}
	rmS, rmE := mS*ep.scale, mE*ep.scale
	marginBoxSize := szSpan.toPhys(ep.scale) + rmS + rmE
	if dec.clampLimit {
		var pos float64
		switch dec.alignEdge {
		case axisStaticEdgeEnd:
			pos = imcbE - marginBoxSize
		case axisStaticEdgeCenter:
			pos = (imcbS + imcbE - marginBoxSize) / 2
		default:
			pos = imcbS
		}
		clamped := max(min(pos, limE-marginBoxSize), limS)
		s := ep.addAxis(areaStart, axis, 0, clamped+rmS)
		return s, ep.addAxis(s, axis, szSpan.logic, szSpan.phys)
	}
	// Step 3: align directly to the overflow limit rect (not imcb).
	if dec.alignEdge == axisStaticEdgeEnd {
		e := ep.addAxis(areaStart, axis, 0, limE-rmE)
		return ep.addAxis(e, axis, -szSpan.logic, -szSpan.phys), e
	}
	s := ep.addAxis(areaStart, axis, 0, limS+rmS)
	return s, ep.addAxis(s, axis, szSpan.logic, szSpan.phys)
}

func alignOOFWithinEdges(ep *physEdgePlan, lo, hi edgeID, axis absoluteAxis, edge axisStaticEdge, szSpan physSpan, rmS, rmE float64) (edgeID, edgeID) {
	switch edge {
	case axisStaticEdgeEnd:
		e := ep.addAxis(hi, axis, 0, -rmE)
		return ep.addAxis(e, axis, -szSpan.logic, -szSpan.phys), e
	case axisStaticEdgeCenter:
		spanPhys := ep.diffPhys(hi, lo)
		marginBoxSize := szSpan.toPhys(ep.scale) + rmS + rmE
		s := ep.addAxis(lo, axis, 0, (spanPhys-marginBoxSize)/2+rmS)
		return s, ep.addAxis(s, axis, szSpan.logic, szSpan.phys)
	default:
		s := ep.addAxis(lo, axis, 0, rmS)
		return s, ep.addAxis(s, axis, szSpan.logic, szSpan.phys)
	}
}
