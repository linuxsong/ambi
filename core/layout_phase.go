package core

import (
	"github.com/linuxsong/ambi/internal/layout"
)

func (p *framePipeline) runLayoutPhase(root *RenderNode, width, height, scale float32, forceAll bool) {
	if root == nil {
		return
	}
	if !forceAll && root.dirty&(dirtyLayout|subDirtyLayout) == 0 && width == p.lastWidth && height == p.lastHeight && scale == p.lastScale {
		return
	}
	p.tree.scale = scale
	for round := 0; round <= maxErrorRecoveryRounds; round++ {
		rootLID := p.syncLayoutTree(root)
		if rootLID == invalidLayoutID {
			root.dirty &^= dirtyLayout | subDirtyLayout
			return
		}
		avail := layout.Size[layout.AvailableSpace]{
			Width:  layout.Definite(width),
			Height: layout.Definite(height),
		}
		errNodeID, caughtErr := p.computeLayoutSafe(rootLID, avail, scale)
		if caughtErr == nil {
			p.placeNode(root, 0, 0, true)
			p.lastWidth, p.lastHeight, p.lastScale = width, height, scale
			p.counters.Layouts++
			p.clearLayoutDirty(root)
			return
		}
		if round >= maxErrorRecoveryRounds {
			panic(caughtErr)
		}
		bn := p.findEnclosingBoundary(errNodeID)
		if bn == nil {
			panic(caughtErr)
		}
		p.recoverBoundaryFromError(bn, caughtErr, width, height, scale)
		root = p.tree.rootNode()
		if root == nil {
			return
		}
	}
}

func (p *framePipeline) computeLayoutSafe(rootLID layout.NodeID, avail layout.Size[layout.AvailableSpace], scale float32) (errNodeID NodeID, err error) {
	defer func() {
		if r := recover(); r != nil {
			if isUncatchablePanic(r) {
				panic(r)
			}
			if pep, ok := r.(phaseErrorPanic); ok {
				errNodeID = pep.nodeID
				err = pep.err
				return
			}
			err = recoveredToError(r)
		}
	}()
	if compErr := p.tree.layout.Compute(rootLID, avail, layout.Options{RoundingScale: scale}); compErr != nil {
		p.tree.nodeErrors = append(p.tree.nodeErrors, compErr)
	}
	return 0, nil
}

func (p *framePipeline) findEnclosingBoundary(id NodeID) *RenderNode {
	n := p.tree.resolve(id)
	for cur := n; cur != nil; cur = cur.parentPtr {
		if cur.flags&flagErrorBoundary != 0 && cur.cold != nil && cur.cold.boundary != nil && !cur.cold.boundary.failed {
			return cur
		}
	}
	return nil
}

func (p *framePipeline) recoverBoundaryFromError(bn *RenderNode, err error, width, height, scale float32) {
	_ = width
	_ = height
	_ = scale
	st := newPhase1State(p.tree, p.tape, p.rootSub)
	baseCx := &Cx{
		app:            p.app,
		theme:          p.effectiveTheme(),
		themeDep:       p.tree.themeDep,
		layoutDir:      p.effectiveLayoutDir(),
		defaultEnvDeps: p.tree.defaultEnvDeps,
		verify:         p.verifyCtx,
	}
	rc := reconcileEnv{
		cx:              baseCx,
		parent:          bn.parentPtr,
		boundary:        bn,
		inPrivate:       bn.flags&flagPrivate != 0,
		inErrorFallback: true,
	}
	bn.cold.boundary.recoveryRounds++
	oldChildren := bn.children
	st.enterBoundaryError(bn, rc, err, oldChildren)
	st.finalizeDetached()
	for _, un := range st.pendingUnmount {
		p.markSubtreeDead(un)
	}
	p.lifecycle.pendingUnmount = append(p.lifecycle.pendingUnmount, st.pendingUnmount...)
	p.lifecycle.pendingMount = append(p.lifecycle.pendingMount, st.pendingMount...)
	p.runStylePhase(bn, p.effectiveTheme(), p.effectiveLayoutDir(), true)
}

func (p *framePipeline) syncLayoutTree(n *RenderNode) layout.NodeID {
	if n == nil || n.flags&flagDead != 0 {
		return invalidLayoutID
	}
	if n.isTransparentHost() {
		for _, ch := range n.children {
			if lid := p.syncLayoutTree(ch); lid != invalidLayoutID {
				return lid
			}
		}
		return invalidLayoutID
	}
	rs, _ := n.effectiveResolvedStyle()
	ls := toLayoutStyle(rs, n.effectiveLayoutDir(), n.flags&flagHidden != 0)
	if n.layoutID == invalidLayoutID {
		if n.kind == kindText {
			leaf := p.wrapLeaf(n)
			n.layoutID = p.tree.layout.NewLeaf(ls, leaf)
		} else {
			n.layoutID = p.tree.layout.NewNode(ls)
		}
	} else {
		p.tree.layout.SetStyle(n.layoutID, ls)
	}
	if n.kind == kindText {
		return n.layoutID
	}
	var stackKids [16]layout.NodeID
	kids := stackKids[:0]
	if len(n.children) > len(stackKids) {
		if cap(p.tree.layoutScratch) < len(n.children) {
			p.tree.layoutScratch = make([]layout.NodeID, 0, len(n.children))
		}
		kids = p.tree.layoutScratch[:0]
	}
	for _, ch := range n.children {
		kids = p.appendSyncedChildIDs(kids, ch)
	}
	p.tree.layout.SetChildren(n.layoutID, kids...)
	return n.layoutID
}

func (p *framePipeline) appendSyncedChildIDs(dst []layout.NodeID, n *RenderNode) []layout.NodeID {
	if n == nil || n.flags&flagDead != 0 {
		return dst
	}
	if n.isTransparentHost() {
		for _, ch := range n.children {
			dst = p.appendSyncedChildIDs(dst, ch)
		}
		return dst
	}
	if lid := p.syncLayoutTree(n); lid != invalidLayoutID {
		dst = append(dst, lid)
	}
	return dst
}

func (p *framePipeline) wrapLeaf(n *RenderNode) layout.SizingLeaf {
	var base layout.SizingLeaf
	if n.cold != nil && n.cold.text != nil && n.cold.text.leaf != nil {
		base = n.cold.text.leaf
	}
	return &safeMeasureLeaf{
		tree:   p.tree,
		nodeID: n.id,
		inner:  base,
	}
}

type safeMeasureLeaf struct {
	tree   *treeStore
	nodeID NodeID
	inner  layout.SizingLeaf
}

func (l *safeMeasureLeaf) Sizing() layout.LeafSizing {
	if l.inner != nil {
		return l.inner.Sizing()
	}
	return layout.LeafSizingGeneral
}

func (l *safeMeasureLeaf) Measure(known layout.Size[float32], available layout.Size[layout.AvailableSpace]) (sz layout.Size[float32]) {
	defer func() {
		if r := recover(); r != nil {
			if isUncatchablePanic(r) {
				panic(r)
			}
			panic(phaseErrorPanic{nodeID: l.nodeID, err: recoveredToError(r)})
		}
	}()
	if l.tree != nil && l.tree.leafMeasureHook != nil {
		if res, ok := l.tree.leafMeasureHook(l.nodeID, known, available); ok {
			return res
		}
	}
	if l.inner == nil {
		return layout.Size[float32]{}
	}
	return l.inner.Measure(known, available)
}

func (l *safeMeasureLeaf) Baselines(content layout.Size[float32]) layout.LeafBaselines {
	if l.inner == nil {
		return layout.LeafBaselines{}
	}
	return l.inner.Baselines(content)
}

func (p *framePipeline) placeNode(n *RenderNode, originX, originY float32, tightParent bool) {
	if n == nil || n.flags&flagDead != 0 {
		return
	}
	if n.isTransparentHost() {
		var union Rect
		has := false
		tight := tightParent
		for _, ch := range n.children {
			p.placeNode(ch, originX, originY, tightParent)
			if !has {
				union = ch.bounds
				has = true
			} else {
				union = union.Union(ch.bounds)
			}
			tight = tight && (ch.flags&flagTightBox != 0)
		}
		n.bounds = union
		updateFlag(&n.flags, flagTightBox, has && tight)
		return
	}
	if n.layoutID == invalidLayoutID {
		return
	}
	l := p.tree.layout.Layout(n.layoutID)
	absX := originX + l.Location.X
	absY := originY + l.Location.Y
	n.bounds = Rect{
		X:      absX,
		Y:      absY,
		Width:  l.Size.Width,
		Height: l.Size.Height,
	}
	n.contentSize = Size{
		Width:  l.ContentSize.Width,
		Height: l.ContentSize.Height,
	}
	rs, _ := n.effectiveResolvedStyle()
	hasFixedSize := rs != nil && rs.set[0]&sWidth != 0 && rs.width.kind == lenPx &&
		rs.set[0]&sHeight != 0 && rs.height.kind == lenPx
	updateFlag(&n.flags, flagTightBox, hasFixedSize || (tightParent && n.parentPtr == nil))
	if n.bounds != n.prevBounds {
		p.tree.markDirty(n, dirtyPaint|dirtySummary|dirtySemantics)
	}
	for _, ch := range n.children {
		p.placeNode(ch, absX, absY, hasFixedSize)
	}
}

func (p *framePipeline) clearLayoutDirty(n *RenderNode) {
	if n == nil || n.flags&flagDead != 0 {
		return
	}
	n.dirty &^= dirtyLayout | subDirtyLayout
	for _, ch := range n.children {
		p.clearLayoutDirty(ch)
	}
}

func (p *framePipeline) runSummaryPhase(root *RenderNode, viewport Rect, forceAll bool) {
	if root == nil {
		return
	}
	if !forceAll && root.dirty&(dirtySummary|subDirtySummary) == 0 {
		return
	}
	p.summarizeNode(root, viewport)
}

func (p *framePipeline) summarizeNode(n *RenderNode, parentClip Rect) {
	if n == nil || n.flags&flagDead != 0 {
		return
	}
	myClip := parentClip
	if n.flags&flagClips != 0 {
		myClip = parentClip.Intersect(n.bounds)
	}
	n.clipRect = myClip
	ink := n.bounds
	rs, _ := n.effectiveResolvedStyle()
	if rs != nil && rs.set[1]&sShadow != 0 {
		sh := rs.paintRareValues().shadow
		if sh.Blur > 0 || sh.Spread != 0 || sh.Offset.X != 0 || sh.Offset.Y != 0 {
			ext := sh.Blur*1.5 + sh.Spread
			if ext < 0 {
				ext = 0
			}
			shRect := Rect{
				X:      n.bounds.X + sh.Offset.X - ext,
				Y:      n.bounds.Y + sh.Offset.Y - ext,
				Width:  n.bounds.Width + 2*ext,
				Height: n.bounds.Height + 2*ext,
			}
			ink = ink.Union(shRect)
		}
	}
	hit := n.bounds
	var sub, below subtreeFlags
	if n.flags&flagErrorBoundary != 0 {
		sub |= subHasErrorBoundary
	}
	if n.flags&flagPrivate != 0 {
		sub |= subHasPrivate
	}
	if isNodeOpaque(n, rs, p.effectiveTheme()) {
		n.flags |= flagOpaque
		sub |= subHasOpaque
	} else {
		n.flags &^= flagOpaque
	}
	for _, ch := range n.children {
		if ch == nil || ch.flags&flagDead != 0 {
			continue
		}
		p.summarizeNode(ch, myClip)
		if ch.flags&flagHidden == 0 {
			if n.flags&flagClips != 0 {
				ink = ink.Union(ch.inkBounds.Intersect(myClip))
				hit = hit.Union(ch.hitExtent.Intersect(myClip))
			} else {
				ink = ink.Union(ch.inkBounds)
				hit = hit.Union(ch.hitExtent)
			}
		}
		below |= ch.sub | ch.below
	}
	n.inkBounds = ink
	n.hitExtent = hit
	n.sub = sub
	n.below = below
	n.dirty &^= dirtySummary | subDirtySummary
}

func isNodeOpaque(n *RenderNode, rs *resolvedStyle, th *Theme) bool {
	if rs == nil || n.opacity < 1 || rs.set[0]&sBg == 0 {
		return false
	}
	if rs.radii != ([4]float32{}) {
		return false
	}
	return rs.resolveBg(th).A >= 1
}

func toLayoutStyle(rs *resolvedStyle, dir LayoutDirection, hidden bool) layout.Style {
	ls := layout.DefaultStyle()
	if dir == LayoutDirectionRightToLeft {
		ls.Direction = layout.DirectionRTL
	} else {
		ls.Direction = layout.DirectionLTR
	}
	if hidden {
		ls.Display = layout.DisplayNone
		return ls
	}
	if rs == nil {
		return ls
	}
	applyLayoutBoxProps(&ls, rs)
	applyLayoutFlexAndGridProps(&ls, rs, dir)
	return ls
}

func applyLayoutBoxProps(ls *layout.Style, rs *resolvedStyle) {
	m0 := rs.set[0]
	if m0&sDisplay != 0 && rs.hidden {
		ls.Display = layout.DisplayNone
	}
	if m0&sAbsolute != 0 && rs.absolute {
		ls.Position = layout.PositionAbsolute
	}
	if m0&sOverflowX != 0 {
		ls.Overflow.X = mapOverflow(rs.overflowX)
	}
	if m0&sOverflowY != 0 {
		ls.Overflow.Y = mapOverflow(rs.overflowY)
	}
	if m0&sWidth != 0 {
		ls.Size.Width = toLayoutDim(rs.width)
	}
	if m0&sHeight != 0 {
		ls.Size.Height = toLayoutDim(rs.height)
	}
	if m0&sMinW != 0 {
		ls.MinSize.Width = toLayoutDim(rs.minW)
	}
	if m0&sMinH != 0 {
		ls.MinSize.Height = toLayoutDim(rs.minH)
	}
	if m0&sMaxW != 0 {
		ls.MaxSize.Width = toLayoutDim(rs.maxW)
	}
	if m0&sMaxH != 0 {
		ls.MaxSize.Height = toLayoutDim(rs.maxH)
	}
	if m0&sGapX != 0 {
		ls.Gap.Width = layout.Length(max(rs.gapX, 0))
	}
	if m0&sGapY != 0 {
		ls.Gap.Height = layout.Length(max(rs.gapY, 0))
	}
	if m0&sPadding != 0 {
		ls.Padding = toLayoutEdges(rs.padding)
	}
	if m0&sMargin != 0 {
		ls.Margin = toLayoutEdges(rs.margin)
	}
	if rs.set[1]&sBorderSides != 0 {
		ls.Border = toLayoutEdges(rs.borderW)
	}
	if m0&sInset != 0 {
		ls.Inset = layout.Rect[layout.Dimension]{
			Top:    toLayoutDim(rs.inset[0]),
			Right:  toLayoutDim(rs.inset[1]),
			Bottom: toLayoutDim(rs.inset[2]),
			Left:   toLayoutDim(rs.inset[3]),
		}
	}
}

func applyLayoutFlexAndGridProps(ls *layout.Style, rs *resolvedStyle, dir LayoutDirection) {
	m0, m1 := rs.set[0], rs.set[1]
	if m0&sDirection != 0 {
		switch rs.direction {
		case dirRow:
			ls.FlexDirection = layout.FlexDirectionRow
		case dirColumn:
			ls.FlexDirection = layout.FlexDirectionColumn
		case dirRowReverse:
			ls.FlexDirection = layout.FlexDirectionRowReverse
		case dirColumnReverse:
			ls.FlexDirection = layout.FlexDirectionColumnReverse
		case dirGrid:
			ls.Display = layout.DisplayGrid
		default:
		}
	}
	if m0&sWrap != 0 && rs.wrap {
		ls.FlexWrap = layout.FlexWrapWrap
	}
	if m0&sGrow != 0 {
		ls.FlexGrow = max(rs.grow, 0)
	}
	if m0&sShrink != 0 {
		ls.FlexShrink = max(rs.shrink, 0)
	}
	if m0&sBasis != 0 {
		ls.FlexBasis = toLayoutDim(rs.basis)
	}
	if m0&sAlignItems != 0 {
		ls.AlignItems = mapAlignItems(rs.alignItems)
	}
	if m0&sAlignSelf != 0 {
		ls.AlignSelf = mapAlignSelf(rs.alignSelf)
	}
	if m0&sAlignContent != 0 {
		ls.AlignContent = mapAlignContent(rs.alignCont)
	}
	if m0&sJustify != 0 {
		ls.JustifyContent = mapAlignContent(rs.justify)
	}
	if m1&layoutRareBits == 0 {
		return
	}
	lr := rs.layoutRareValues()
	applyLogicalEdgesToLayout(ls, &lr, m1, dir == LayoutDirectionRightToLeft)
	applyGridToLayout(ls, &lr, m1)
}

func applyLogicalEdgesToLayout(ls *layout.Style, lr *layoutRareStyle, m1 uint64, rtl bool) {
	if m1&sPadStart != 0 {
		if rtl {
			ls.Padding.Right = layout.Length(max(lr.paddingLogical[0], 0))
		} else {
			ls.Padding.Left = layout.Length(max(lr.paddingLogical[0], 0))
		}
	}
	if m1&sPadEnd != 0 {
		if rtl {
			ls.Padding.Left = layout.Length(max(lr.paddingLogical[1], 0))
		} else {
			ls.Padding.Right = layout.Length(max(lr.paddingLogical[1], 0))
		}
	}
	if m1&sMarStart != 0 {
		if rtl {
			ls.Margin.Right = layout.Length(lr.marginLogical[0])
		} else {
			ls.Margin.Left = layout.Length(lr.marginLogical[0])
		}
	}
	if m1&sMarEnd != 0 {
		if rtl {
			ls.Margin.Left = layout.Length(lr.marginLogical[1])
		} else {
			ls.Margin.Right = layout.Length(lr.marginLogical[1])
		}
	}
	if m1&sBorderStart != 0 {
		if rtl {
			ls.Border.Right = layout.Length(max(lr.borderLogical[0], 0))
		} else {
			ls.Border.Left = layout.Length(max(lr.borderLogical[0], 0))
		}
	}
	if m1&sBorderEnd != 0 {
		if rtl {
			ls.Border.Left = layout.Length(max(lr.borderLogical[1], 0))
		} else {
			ls.Border.Right = layout.Length(max(lr.borderLogical[1], 0))
		}
	}
	if m1&sInsetStart != 0 {
		if rtl {
			ls.Inset.Right = toLayoutDim(lr.insetLogical[0])
		} else {
			ls.Inset.Left = toLayoutDim(lr.insetLogical[0])
		}
	}
	if m1&sInsetEnd != 0 {
		if rtl {
			ls.Inset.Left = toLayoutDim(lr.insetLogical[1])
		} else {
			ls.Inset.Right = toLayoutDim(lr.insetLogical[1])
		}
	}
}

func applyGridToLayout(ls *layout.Style, lr *layoutRareStyle, m1 uint64) {
	if m1&sGridColumns != 0 {
		ls.GridTemplateColumns = lr.gridColumns
	}
	if m1&sGridRows != 0 {
		ls.GridTemplateRows = lr.gridRows
	}
	if m1&sGridAutoRows != 0 {
		ls.GridAutoRows = lr.gridAutoRows
	}
	if m1&sGridAutoColumns != 0 {
		ls.GridAutoColumns = lr.gridAutoColumns
	}
	if m1&sGridAutoFlow != 0 {
		switch lr.gridAutoFlow {
		case GridAutoFlowColumn:
			ls.GridAutoFlow = layout.GridAutoFlowColumn
		case GridAutoFlowRowDense:
			ls.GridAutoFlow = layout.GridAutoFlowRowDense
		case GridAutoFlowColumnDense:
			ls.GridAutoFlow = layout.GridAutoFlowColumnDense
		default:
			ls.GridAutoFlow = layout.GridAutoFlowRow
		}
	}
	if m1&sJustifyItems != 0 {
		ls.JustifyItems = mapAlignItems(lr.justifyItems)
	}
	if m1&sJustifySelf != 0 {
		ls.JustifySelf = mapAlignSelf(lr.justifySelf)
	}
	if m1&(sGridColumn|sGridColumnSpan) != 0 {
		ls.GridColumn = buildGridLine(lr.gridColumn, lr.gridColumnSpan)
	}
	if m1&(sGridRow|sGridRowSpan) != 0 {
		ls.GridRow = buildGridLine(lr.gridRow, lr.gridRowSpan)
	}
}

func buildGridLine(start, span int16) layout.Line[layout.GridPlacement] {
	var line layout.Line[layout.GridPlacement]
	if start > 0 {
		line.Start = layout.GridPlacementLine(start)
	}
	if span > 0 {
		line.End = layout.GridPlacementSpan(uint16(span))
	}
	return line
}

func mapOverflow(m overflowMode) layout.Overflow {
	switch m {
	case overflowHidden:
		return layout.OverflowHidden
	case overflowScroll:
		return layout.OverflowScroll
	default:
		return layout.OverflowVisible
	}
}

func toLayoutDim(l length) layout.Dimension {
	switch l.kind {
	case lenPx:
		return layout.Length(l.v)
	case lenPercent:
		return layout.Percent(l.v)
	default:
		return layout.Auto()
	}
}

func toLayoutEdges(e [4]float32) layout.Rect[layout.Dimension] {
	return layout.Rect[layout.Dimension]{
		Top:    layout.Length(max(e[0], 0)),
		Right:  layout.Length(max(e[1], 0)),
		Bottom: layout.Length(max(e[2], 0)),
		Left:   layout.Length(max(e[3], 0)),
	}
}

func mapAlignItems(a Align) layout.AlignItems {
	switch a {
	case Start:
		return layout.AlignItemsStart
	case End:
		return layout.AlignItemsEnd
	case Center:
		return layout.AlignItemsCenter
	case Stretch:
		return layout.AlignItemsStretch
	case Baseline:
		return layout.AlignItemsBaseline
	default:
		return layout.AlignItemsNormal
	}
}

func mapAlignSelf(a Align) layout.AlignSelf {
	switch a {
	case Start:
		return layout.AlignSelfStart
	case End:
		return layout.AlignSelfEnd
	case Center:
		return layout.AlignSelfCenter
	case Stretch:
		return layout.AlignSelfStretch
	case Baseline:
		return layout.AlignSelfBaseline
	default:
		return layout.AlignSelfAuto
	}
}

func mapAlignContent(a Align) layout.AlignContent {
	switch a {
	case Start:
		return layout.AlignContentStart
	case End:
		return layout.AlignContentEnd
	case Center:
		return layout.AlignContentCenter
	case Stretch:
		return layout.AlignContentStretch
	case SpaceBetween:
		return layout.AlignContentSpaceBetween
	case SpaceAround:
		return layout.AlignContentSpaceAround
	case SpaceEvenly:
		return layout.AlignContentSpaceEvenly
	default:
		return layout.AlignContentNormal
	}
}
