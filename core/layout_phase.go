package core

import "github.com/linuxsong/ambi/internal/layout"

func (p *framePipeline) runLayoutPhase(root *RenderNode, width, height, scale float32, forceAll bool) {
	p.runLayoutPhaseTx(root, width, height, scale, forceAll, nil)
}

func (p *framePipeline) runLayoutPhaseTx(root *RenderNode, width, height, scale float32, forceAll bool, tx *presentRestartState) {
	p.checkWritablePhase("runLayoutPhase")
	if root == nil || p.tree == nil || p.tree.layout == nil {
		return
	}
	scale = normalizeScale(scale)
	if !forceAll && root.dirty&(dirtyLayout|subDirtyLayout) == 0 && width == p.lastWidth && height == p.lastHeight && scale == p.lastScale {
		return
	}
	p.tree.nodeErrors = p.tree.nodeErrors[:0]
	p.layoutScale = scale
	for {
		_, pep, compErr := p.computeLayoutSafe(root, width, height, scale)
		if pep == nil {
			if compErr != nil {
				p.tree.nodeErrors = append(p.tree.nodeErrors, compErr)
			}
			if !p.verifyOnly && p.win != nil && len(p.tree.overflowRowIDs) > 0 {
				p.win.input.ensurePreFrameSnapshots(p.tree, p.now, true)
				p.win.ensurePreFrameFocusSnapshot(p.tree)
			}
			p.placeNode(root, 0, 0, scale, false)
			p.lastWidth, p.lastHeight, p.lastScale = width, height, scale
			p.counters.Layouts++
			clearLayoutDirty(root)
			return
		}
		curNode := p.tree.arena.resolve(pep.nodeID)
		curErr := pep.err
		p.resetLayoutTreeForRecovery()
		for {
			bn, routedErr := p.findEnclosingBoundary(curNode, nil, curErr)
			if bn == nil {
				panic(routedErr)
			}
			if p.frameRecoveryRounds >= maxErrorRecoveryRounds {
				panic(p.collectFailedAncestors(bn.parentPtr, nil, routedErr))
			}
			p.frameRecoveryRounds++
			if fbErr := p.recoverBoundaryTx(bn, routedErr, p.tree.app.Theme(), p.tree.effectiveLayoutDir(), seedMainOnly, nil, tx); fbErr != nil {
				curNode = bn.parentPtr
				curErr = fbErr
				continue
			}
			if styleErr := p.runStylePhaseScoped(p.tree.rootNode(), nil, p.tree.app.Theme(), p.tree.effectiveLayoutDir(), false, seedMainOnly, tx); styleErr != nil {
				panic(styleErr)
			}
			root = p.tree.rootNode()
			if root == nil {
				return
			}
			break
		}
	}
}

func (p *framePipeline) computeLayoutSafe(root *RenderNode, width, height, scale float32) (rootLID layout.NodeID, pep *phaseErrorPanic, compErr error) {
	defer func() {
		if r := recover(); r != nil {
			if pErr, ok := r.(phaseErrorPanic); ok {
				pep = &pErr
				return
			}
			panic(r)
		}
	}()
	rootLID = p.syncLayoutTree(root)
	if rootLID == invalidLayoutID {
		return invalidLayoutID, nil, nil
	}
	avail := layout.Size[layout.AvailableSpace]{
		Width:  layout.Definite(width),
		Height: layout.Definite(height),
	}
	if err := p.tree.layout.Compute(rootLID, avail, layout.Options{RoundingScale: scale}); err != nil {
		return rootLID, nil, err
	}
	return rootLID, nil, nil
}

func (p *framePipeline) computeSubtreeLayoutSafe(fbLID layout.NodeID, targetRect Rect, scale float32) (pep *phaseErrorPanic, compErr error) {
	defer func() {
		if r := recover(); r != nil {
			if pErr, ok := r.(phaseErrorPanic); ok {
				pep = &pErr
				return
			}
			panic(r)
		}
	}()
	avail := layout.Size[layout.AvailableSpace]{
		Width:  layout.Definite(targetRect.Width),
		Height: layout.Definite(targetRect.Height),
	}
	opts := layout.Options{
		RoundingScale:  scale,
		RoundingOrigin: layout.Point[float32]{X: targetRect.X, Y: targetRect.Y},
	}
	if err := p.tree.layout.Compute(fbLID, avail, opts); err != nil {
		return nil, err
	}
	return nil, nil
}

func (p *framePipeline) computeFallbackLayoutScoped(bn *RenderNode, targetRect Rect, scale float32, seedMode boundarySeedMode, tx *presentRestartState) (fbLID layout.NodeID, didReset bool, err error) {
	prevScale := p.layoutScale
	p.layoutScale = normalizeScale(scale)
	defer func() {
		p.layoutScale = prevScale
	}()
	for {
		fbLID = p.syncLayoutTree(bn)
		if fbLID == invalidLayoutID || targetRect.Width <= 0 || targetRect.Height <= 0 {
			return fbLID, didReset, nil
		}
		pep, compErr := p.computeSubtreeLayoutSafe(fbLID, targetRect, scale)
		if pep == nil && compErr == nil {
			return fbLID, didReset, nil
		}
		if pep == nil {
			return invalidLayoutID, didReset, wrapBoundaryDoubleError(bn.boundaryCold().err, compErr)
		}
		p.resetLayoutTreeForRecovery()
		p.layoutResetInPaint = true
		didReset = true
		curNode := p.tree.arena.resolve(pep.nodeID)
		curErr := pep.err
		for {
			innerBN, routedErr := p.findEnclosingBoundary(curNode, bn, curErr)
			if innerBN == nil {
				return invalidLayoutID, didReset, routedErr
			}
			if p.frameRecoveryRounds >= maxErrorRecoveryRounds {
				return invalidLayoutID, didReset, p.collectFailedAncestors(innerBN.parentPtr, bn, routedErr)
			}
			p.frameRecoveryRounds++
			if fbErr := p.recoverBoundaryTx(innerBN, routedErr, p.tree.app.Theme(), p.tree.effectiveLayoutDir(), seedMode, nil, tx); fbErr != nil {
				curNode = innerBN.parentPtr
				curErr = fbErr
				continue
			}
			if ov := enclosingOverlay(bn); ov != nil {
				if styleErr := p.runOverlayStylePhaseScoped(ov, bn, overlayInheritedCtx(ov.overlayCold(), p.tree), seedMode, tx, false); styleErr != nil {
					return invalidLayoutID, didReset, styleErr
				}
			} else if styleErr := p.runStylePhaseScoped(p.tree.rootNode(), bn, p.tree.app.Theme(), p.tree.effectiveLayoutDir(), false, seedMode, tx); styleErr != nil {
				return invalidLayoutID, didReset, styleErr
			}
			break
		}
	}
}

func (p *framePipeline) resetLayoutTreeForRecovery() {
	if p == nil || p.tree == nil || p.tree.layout == nil {
		return
	}
	p.tree.layout.Reset()
	root := p.tree.rootNode()
	resetLayoutIDs(root)
	if root != nil {
		p.tree.markDirty(root, dirtyLayout|dirtyPaint|dirtySummary)
	}
}

func resetLayoutIDs(n *RenderNode) {
	if n == nil || n.flags&flagDead != 0 {
		return
	}
	n.layoutID = invalidLayoutID
	if ov := n.overlayCold(); ov != nil {
		ov.ovDirty |= ovDirtyLayout
		ov.lastMatchSig = overlayMatchSig{}
	}
	for _, ch := range n.children {
		resetLayoutIDs(ch)
	}
}

func (p *framePipeline) syncVisualParentChildren(vp *RenderNode) {
	if vp == nil || vp.layoutID == invalidLayoutID || p.tree == nil || p.tree.layout == nil {
		return
	}
	base := len(p.layoutScratch)
	defer func() { p.layoutScratch = p.layoutScratch[:base] }()
	for _, ch := range vp.children {
		p.appendExistingVisualChildIDs(ch)
	}
	p.tree.layout.SetChildren(vp.layoutID, p.layoutScratch[base:]...)
}

func (p *framePipeline) appendExistingVisualChildIDs(n *RenderNode) {
	if n.skipMainLayer() {
		return
	}
	if n.isTransparentHost() {
		for _, ch := range n.children {
			p.appendExistingVisualChildIDs(ch)
		}
		return
	}
	if n.layoutID != invalidLayoutID {
		p.layoutScratch = append(p.layoutScratch, n.layoutID)
	}
}

func (p *framePipeline) syncLayoutTree(n *RenderNode) layout.NodeID {
	return p.syncLayoutTreeWithToolbar(n, -1, layout.ToolbarItemFixed, 0)
}

func (p *framePipeline) syncLayoutTreeWithMatchMin(n *RenderNode, matchMinWidth float32) layout.NodeID {
	return p.syncLayoutTreeWithToolbar(n, matchMinWidth, layout.ToolbarItemFixed, 0)
}

func (p *framePipeline) syncLayoutTreeWithToolbar(
	n *RenderNode,
	matchMinWidth float32,
	tbKind layout.ToolbarItemKind,
	tbPrio int32,
) layout.NodeID {
	if n.skipMainLayer() {
		return invalidLayoutID
	}
	if n.isTransparentHost() {
		for _, ch := range n.children {
			if lid := p.syncLayoutTreeWithToolbar(ch, matchMinWidth, tbKind, tbPrio); lid != invalidLayoutID {
				return lid
			}
		}
		return invalidLayoutID
	}
	rs, _ := n.effectiveResolvedStyle()
	styleHidden := n.flags&flagStyleHidden != 0
	ls := toLayoutStyle(rs, n.effectiveLayoutDir(), styleHidden)
	if !styleHidden {
		if matchMinWidth >= 0 {
			ls.MinSize.Width = layout.Length(matchMinWidth)
		}
		ls.ToolbarItemKind = tbKind
		ls.ToolbarPriority = tbPrio
		if n.kind == kindOverflowRow {
			if oc := n.overflowCold(); oc != nil {
				ls.Display = layout.DisplayFlex
				ls.FlexWrap = layout.FlexNoWrap
				ls.ToolbarOverflow = true
				ls.ToolbarAlwaysShowOverflow = oc.alwaysShow
			}
		}
	}
	if n.layoutID == invalidLayoutID {
		if n.kind == kindText {
			n.layoutID = p.tree.layout.NewLeaf(ls, p.ensureTextLeaf(n))
		} else {
			n.layoutID = p.tree.layout.NewNode(ls)
		}
	} else {
		p.tree.layout.SetStyle(n.layoutID, ls)
	}
	if n.kind == kindText {
		return n.layoutID
	}
	base := len(p.layoutScratch)
	defer func() { p.layoutScratch = p.layoutScratch[:base] }()
	if n.kind == kindOverflowRow {
		if oc := n.overflowCold(); oc != nil {
			for i, ch := range n.children {
				kind, prio := toLayoutToolbarItem(oc.slots[i])
				p.appendSyncedChildIDsWithToolbar(ch, kind, prio)
			}
			p.tree.layout.SetChildren(n.layoutID, p.layoutScratch[base:]...)
			return n.layoutID
		}
	}
	for _, ch := range n.children {
		p.appendSyncedChildIDs(ch)
	}
	p.tree.layout.SetChildren(n.layoutID, p.layoutScratch[base:]...)
	return n.layoutID
}

func (p *framePipeline) appendSyncedChildIDs(n *RenderNode) {
	p.appendSyncedChildIDsWithToolbar(n, layout.ToolbarItemFixed, 0)
}

func (p *framePipeline) appendSyncedChildIDsWithToolbar(n *RenderNode, tbKind layout.ToolbarItemKind, tbPrio int32) {
	if n.skipMainLayer() {
		return
	}
	if n.isTransparentHost() {
		for _, ch := range n.children {
			p.appendSyncedChildIDsWithToolbar(ch, tbKind, tbPrio)
		}
		return
	}
	lid := p.syncLayoutTreeWithToolbar(n, -1, tbKind, tbPrio)
	if lid != invalidLayoutID {
		p.layoutScratch = append(p.layoutScratch, lid)
	}
}

func (p *framePipeline) ensureTextLeaf(n *RenderNode) layout.SizingLeaf {
	if n.cold != nil && n.cold.text != nil && n.cold.text.leaf != nil {
		return n.cold.text.leaf
	}
	leaf := &textLeaf{pipeline: p, nodeID: n.id}
	if n.cold != nil && n.cold.text != nil {
		n.cold.text.leaf = leaf
	}
	return leaf
}

func (p *framePipeline) syncNodeCollapsed(n *RenderNode, nextCollapsed bool) {
	prevFlags := n.flags
	updateFlag(&n.flags, flagCollapsed, nextCollapsed)
	updateFlag(&n.flags, flagHidden, n.flags&flagStyleHidden != 0 || nextCollapsed)
	if n.flags&flagHidden == prevFlags&flagHidden {
		return
	}
	p.tree.actionsDirty = true
	p.tree.ids.dirty = true
	if n.isOverlayHost() {
		if ov := n.overlayCold(); ov != nil {
			ov.ovDirty |= ovDirtySpec | ovDirtyStyle
		}
		p.tree.markOverlaySubDirty(n)
		p.render.visualStale = true
		return
	}
	p.tree.markDirty(n, dirtySummary|dirtyPaint|dirtySemantics)
}

func (p *framePipeline) setSubtreeCollapsed(n *RenderNode, collapsed bool) {
	if n == nil || n.flags&flagDead != 0 {
		return
	}
	p.syncNodeCollapsed(n, collapsed)
	if n.isOverlayHost() {
		return
	}
	if n.kind == kindOverflowRow {
		if oc := n.overflowCold(); oc != nil {
			oc.clearFrameCollapsed()
		}
	}
	for _, ch := range n.children {
		p.setSubtreeCollapsed(ch, collapsed)
	}
}

func (p *framePipeline) placeNode(n *RenderNode, parentX, parentY, scale float32, ancestorCollapsed bool) {
	if n == nil || n.flags&flagDead != 0 {
		return
	}
	if n.isOverlayHost() {
		p.syncNodeCollapsed(n, ancestorCollapsed)
		return
	}
	prevBounds := n.bounds
	prevContent := n.contentSize
	if n.isTransparentHost() {
		p.syncNodeCollapsed(n, ancestorCollapsed)
		for _, ch := range n.children {
			p.placeNode(ch, parentX, parentY, scale, ancestorCollapsed)
		}
		if len(n.children) == 1 && n.children[0] != nil && !n.children[0].isOverlayHost() {
			n.bounds = n.children[0].bounds
		} else {
			n.bounds = Rect{}
		}
		if n.bounds != prevBounds {
			p.tree.markDirty(n, dirtySummary)
		}
		return
	}
	p.syncNodeCollapsed(n, ancestorCollapsed)
	if n.layoutID == invalidLayoutID {
		n.bounds = Rect{}
		n.contentSize = Size{}
		if n.bounds != prevBounds || n.contentSize != prevContent {
			p.tree.markDirty(n, dirtySummary)
		}
		if n.kind == kindOverflowRow {
			p.collectOverflowRowFrameCollapsed(n, ancestorCollapsed)
		}
		return
	}
	if n.flags&flagHidden != 0 {
		n.bounds = Rect{}
		n.contentSize = Size{}
	} else {
		l := p.tree.layout.Layout(n.layoutID)
		n.bounds = Rect{
			X:      parentX + l.Location.X,
			Y:      parentY + l.Location.Y,
			Width:  l.Size.Width,
			Height: l.Size.Height,
		}
		n.contentSize = Size{
			Width:  l.ContentSize.Width,
			Height: l.ContentSize.Height,
		}
	}
	if n.bounds != prevBounds || n.contentSize != prevContent {
		p.tree.markDirty(n, dirtySummary)
	}
	if n.kind == kindText {
		if n.flags&flagHidden == 0 {
			p.ensureTextParagraphForBounds(n, scale)
		}
		return
	}
	if n.kind == kindOverflowRow {
		p.placeOverflowRowChildren(n, scale, ancestorCollapsed)
		return
	}
	for _, ch := range n.children {
		p.placeNode(ch, n.bounds.X, n.bounds.Y, scale, ancestorCollapsed)
	}
}

func (p *framePipeline) ensureTextParagraphForBounds(n *RenderNode, scale float32) {
	if n.cold == nil || n.cold.text == nil || p.fonts == nil {
		return
	}
	rs, _ := n.effectiveResolvedStyle()
	dir := n.effectiveLayoutDir()
	pad := resolvedPadding(rs, dir)
	border := resolvedBorderWidths(rs, dir)
	contentW := n.bounds.Width - pad[3] - pad[1] - border[3] - border[1]
	p.layoutTextForWidth(n, contentW, scale)
}

func clearLayoutDirty(n *RenderNode) {
	if n.skipMainLayer() {
		return
	}
	n.dirty &^= dirtyLayout | subDirtyLayout
	for _, ch := range n.children {
		clearLayoutDirty(ch)
	}
}

func (p *framePipeline) runSummaryPhase(root *RenderNode, baseTheme *Theme, viewport Rect, forceAll bool) {
	p.checkWritablePhase("runSummaryPhase")
	if root == nil {
		return
	}
	if !forceAll && root.dirty&(dirtySummary|subDirtySummary) == 0 && viewport == root.clipRect {
		return
	}
	p.summarizeNode(root, baseTheme, viewport, forceAll)
}

func (p *framePipeline) summarizeNode(n *RenderNode, th *Theme, parentClip Rect, forceAll bool) {
	if n.skipMainLayer() {
		return
	}
	nodeTheme := th
	if ov := n.themeOverride(); ov != nil {
		nodeTheme = ov
	}
	if n.flags&flagHidden != 0 {
		clearSubtreeSummaryDirty(n)
		return
	}
	clipChanged := parentClip != n.clipRect
	selfDirty := forceAll || clipChanged || n.dirty&dirtySummary != 0
	subDirty := n.dirty&subDirtySummary != 0
	if !selfDirty && !subDirty {
		return
	}
	n.clipRect = parentClip
	childClip := nodeChildClip(n, parentClip)

	for _, ch := range n.children {
		if ch == nil {
			continue
		}
		if !forceAll && ch.dirty&(dirtySummary|subDirtySummary) == 0 &&
			(ch.clipRect == childClip || ch.flags&flagHidden != 0) {
			continue
		}
		p.summarizeNode(ch, nodeTheme, childClip, forceAll)
	}

	p.aggregateNodeSummary(n, nodeTheme, childClip)
	n.dirty &^= dirtySummary | subDirtySummary
}

func nodeChildClip(n *RenderNode, parentClip Rect) Rect {
	if n != nil && n.flags&flagClips != 0 {
		rs, _ := n.effectiveResolvedStyle()
		borderW := resolvedBorderWidths(rs, n.effectiveLayoutDir())
		return parentClip.Intersect(paddingBoxRect(n.bounds, borderW))
	}
	return parentClip
}

func (p *framePipeline) aggregateNodeSummary(n *RenderNode, nodeTheme *Theme, childClip Rect) {
	ink := n.bounds
	hit := n.bounds
	if rs, _ := n.effectiveResolvedStyle(); rs != nil && rs.set[1]&sShadow != 0 {
		sh := rs.resolveShadow(nodeTheme)
		if sh.Color.Resolve(nodeTheme).A > 0 {
			ink = ink.Union(shadowExtentRect(n.bounds, sh))
		}
	}
	if focusRingVisibleFor(n, nodeTheme, p.focusVisible()) {
		ink = ink.Union(expandRect(n.bounds, focusRingWidth))
	}
	if n.layoutID != invalidLayoutID && p.tree != nil && p.tree.layout != nil {
		cs := p.tree.layout.Layout(n.layoutID).ContentSize
		n.contentSize = Size{Width: cs.Width, Height: cs.Height}
	}
	clips := n.flags&flagClips != 0
	var below subtreeFlags
	for _, ch := range n.children {
		if ch == nil || ch.flags&flagDead != 0 || ch.flags&flagHidden != 0 || ch.isOverlayHost() {
			continue
		}
		below |= ch.sub
		if clips {
			ink = ink.Union(ch.inkBounds.Intersect(childClip))
			hit = hit.Union(ch.hitExtent.Intersect(childClip))
		} else {
			ink = ink.Union(ch.inkBounds)
			hit = hit.Union(ch.hitExtent)
		}
	}
	var sub subtreeFlags
	if n.flags&flagPrivate != 0 {
		sub |= subHasPrivate
	}
	if n.flags&flagOpaque != 0 {
		sub |= subHasOpaque
	}
	if n.flags&flagHasFocus != 0 {
		sub |= subHasFocus
	}
	n.inkBounds = ink
	n.hitExtent = hit
	n.below = below
	n.sub = sub | below
}

func clearSubtreeSummaryDirty(n *RenderNode) {
	if n == nil || n.flags&flagDead != 0 {
		return
	}
	n.clipRect = Rect{}
	n.inkBounds = Rect{}
	n.hitExtent = Rect{}
	n.contentSize = Size{}
	n.sub = 0
	n.below = 0
	n.dirty &^= dirtySummary | subDirtySummary
	for _, ch := range n.children {
		clearSubtreeSummaryDirty(ch)
	}
}

func paddingBoxRect(bounds Rect, border [4]float32) Rect {
	return Rect{
		X:      bounds.X + border[3],
		Y:      bounds.Y + border[0],
		Width:  max(0, bounds.Width-border[3]-border[1]),
		Height: max(0, bounds.Height-border[0]-border[2]),
	}
}

func commitPrevBounds(n *RenderNode) {
	if n.skipMainLayer() {
		return
	}
	n.prevBounds = n.bounds
	for _, ch := range n.children {
		commitPrevBounds(ch)
	}
}

func shadowExtentRect(bounds Rect, sh BoxShadow) Rect {
	const minShadowSigma = 0.2
	expand := sh.Spread + 3*max(sh.Blur*0.5, minShadowSigma)
	w := bounds.Width + 2*expand
	h := bounds.Height + 2*expand
	if !isFinite(w) || !isFinite(h) || w <= 0 || h <= 0 {
		return Rect{}
	}
	return Rect{
		X:      bounds.X + sh.Offset.X - expand,
		Y:      bounds.Y + sh.Offset.Y - expand,
		Width:  w,
		Height: h,
	}
}

// resolvedPadding returns [top, right, bottom, left] non-negative padding values
// with logical start/end resolved against dir.
func resolvedPadding(rs *resolvedStyle, dir LayoutDirection) [4]float32 {
	if rs == nil {
		return [4]float32{}
	}
	p := [4]float32{
		max(normFiniteZero(rs.padding[0]), 0),
		max(normFiniteZero(rs.padding[1]), 0),
		max(normFiniteZero(rs.padding[2]), 0),
		max(normFiniteZero(rs.padding[3]), 0),
	}
	if rs.set[1]&(sPadStart|sPadEnd) == 0 {
		return p
	}
	lr := rs.layoutRareValues()
	rtl := dir == LayoutDirectionRightToLeft
	if rs.set[1]&sPadStart != 0 {
		v := max(normFiniteZero(lr.paddingLogical[0]), 0)
		if rtl {
			p[1] = v
		} else {
			p[3] = v
		}
	}
	if rs.set[1]&sPadEnd != 0 {
		v := max(normFiniteZero(lr.paddingLogical[1]), 0)
		if rtl {
			p[3] = v
		} else {
			p[1] = v
		}
	}
	return p
}

// resolvedBorderWidths returns [top, right, bottom, left] non-negative border widths
// with logical start/end resolved against dir.
func resolvedBorderWidths(rs *resolvedStyle, dir LayoutDirection) [4]float32 {
	if rs == nil {
		return [4]float32{}
	}
	b := [4]float32{
		max(normFiniteZero(rs.borderW[0]), 0),
		max(normFiniteZero(rs.borderW[1]), 0),
		max(normFiniteZero(rs.borderW[2]), 0),
		max(normFiniteZero(rs.borderW[3]), 0),
	}
	if rs.set[1]&(sBorderStart|sBorderEnd) == 0 {
		return b
	}
	lr := rs.layoutRareValues()
	rtl := dir == LayoutDirectionRightToLeft
	if rs.set[1]&sBorderStart != 0 {
		v := max(normFiniteZero(lr.borderLogical[0]), 0)
		if rtl {
			b[1] = v
		} else {
			b[3] = v
		}
	}
	if rs.set[1]&sBorderEnd != 0 {
		v := max(normFiniteZero(lr.borderLogical[1]), 0)
		if rtl {
			b[3] = v
		} else {
			b[1] = v
		}
	}
	return b
}

func toLayoutStyle(rs *resolvedStyle, dir LayoutDirection, hidden bool) layout.Style {
	ls := layout.DefaultStyle()
	if dir == LayoutDirectionRightToLeft {
		ls.Direction = layout.DirectionRTL
	}
	if hidden {
		ls.Display = layout.DisplayNone
		return ls
	}
	if rs == nil {
		return ls
	}
	applyHotLayoutStyle(&ls, rs, dir)
	if rs.set[1]&(sMarStart|sMarEnd|sInsetStart|sInsetEnd|sGridBits) != 0 {
		lr := rs.layoutRareValues()
		applyLogicalEdgesToLayout(&ls, &lr, rs.set[1], dir == LayoutDirectionRightToLeft)
		applyGridToLayout(&ls, &lr, rs.set[1])
	}
	return ls
}

func applyHotLayoutStyle(ls *layout.Style, rs *resolvedStyle, dir LayoutDirection) {
	m0 := rs.set[0]
	if m0&sDirection != 0 {
		switch rs.direction {
		case dirGrid:
			ls.Display = layout.DisplayGrid
		case dirColumn:
			ls.FlexDirection = layout.FlexDirectionColumn
		case dirRowReverse:
			ls.FlexDirection = layout.FlexDirectionRowReverse
		case dirColumnReverse:
			ls.FlexDirection = layout.FlexDirectionColumnReverse
		case dirRow:
			ls.FlexDirection = layout.FlexDirectionRow
		default:
			ls.FlexDirection = layout.FlexDirectionRow
		}
	}
	if m0&sWrap != 0 && rs.wrap {
		ls.FlexWrap = layout.FlexWrapWrap
	}
	if m0&sGapX != 0 {
		ls.Gap.Width = layout.Length(max(normFiniteZero(rs.gapX), 0))
	}
	if m0&sGapY != 0 {
		ls.Gap.Height = layout.Length(max(normFiniteZero(rs.gapY), 0))
	}
	ls.Padding = toLayoutNonNegEdges(resolvedPadding(rs, dir))
	ls.Border = toLayoutNonNegEdges(resolvedBorderWidths(rs, dir))
	if m0&sMargin != 0 {
		ls.Margin = toLayoutSignedEdges(rs.margin)
	}
	if m0&sWidth != 0 {
		ls.Size.Width = toLayoutNonNegDim(rs.width)
	}
	if m0&sHeight != 0 {
		ls.Size.Height = toLayoutNonNegDim(rs.height)
	}
	if m0&sMinW != 0 {
		ls.MinSize.Width = toLayoutNonNegDim(rs.minW)
	}
	if m0&sMinH != 0 {
		ls.MinSize.Height = toLayoutNonNegDim(rs.minH)
	}
	if m0&sMaxW != 0 {
		ls.MaxSize.Width = toLayoutNonNegDim(rs.maxW)
	}
	if m0&sMaxH != 0 {
		ls.MaxSize.Height = toLayoutNonNegDim(rs.maxH)
	}
	if m0&sGrow != 0 {
		ls.FlexGrow = max(normFiniteZero(rs.grow), 0)
	}
	if m0&sShrink != 0 {
		ls.FlexShrink = max(normFiniteZero(rs.shrink), 0)
	}
	if m0&sBasis != 0 {
		ls.FlexBasis = toLayoutNonNegDim(rs.basis)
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
		ls.JustifyContent = mapJustifyContent(rs.justify)
	}
	if m0&sAbsolute != 0 && rs.absolute {
		ls.Position = layout.PositionAbsolute
	}
	if m0&sInset != 0 {
		applyInsetEdges(&ls.Inset, rs.inset, m0)
	}
	if m0&sOverflowX != 0 {
		ls.Overflow.X = mapOverflow(rs.overflowX)
	}
	if m0&sOverflowY != 0 {
		ls.Overflow.Y = mapOverflow(rs.overflowY)
	}
}

func applyInsetEdges(dst *layout.Rect[layout.Dimension], inset [4]length, m0 uint64) {
	if m0&sInsetTop != 0 {
		dst.Top = toLayoutDim(inset[0])
	}
	if m0&sInsetRight != 0 {
		dst.Right = toLayoutDim(inset[1])
	}
	if m0&sInsetBottom != 0 {
		dst.Bottom = toLayoutDim(inset[2])
	}
	if m0&sInsetLeft != 0 {
		dst.Left = toLayoutDim(inset[3])
	}
}

func applyLogicalEdgesToLayout(ls *layout.Style, lr *layoutRareStyle, m1 uint64, rtl bool) {
	if m1&sMarStart != 0 {
		v := layout.Length(normFiniteZero(lr.marginLogical[0]))
		if rtl {
			ls.Margin.Right = v
		} else {
			ls.Margin.Left = v
		}
	}
	if m1&sMarEnd != 0 {
		v := layout.Length(normFiniteZero(lr.marginLogical[1]))
		if rtl {
			ls.Margin.Left = v
		} else {
			ls.Margin.Right = v
		}
	}
	if m1&sInsetStart != 0 {
		v := toLayoutDim(lr.insetLogical[0])
		if rtl {
			ls.Inset.Right = v
		} else {
			ls.Inset.Left = v
		}
	}
	if m1&sInsetEnd != 0 {
		v := toLayoutDim(lr.insetLogical[1])
		if rtl {
			ls.Inset.Left = v
		} else {
			ls.Inset.Right = v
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
		case GridAutoFlowRow:
			ls.GridAutoFlow = layout.GridAutoFlowRow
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
	case overflowVisible:
		return layout.OverflowVisible
	default:
		return layout.OverflowVisible
	}
}

func toLayoutDim(l length) layout.Dimension {
	switch l.kind {
	case lenPx:
		return layout.Length(normFiniteZero(l.v))
	case lenPercent:
		return layout.Percent(normFiniteZero(l.v))
	case lenAuto:
		return layout.Auto()
	default:
		return layout.Auto()
	}
}

func toLayoutNonNegDim(l length) layout.Dimension {
	switch l.kind {
	case lenPx:
		return layout.Length(max(normFiniteZero(l.v), 0))
	case lenPercent:
		return layout.Percent(max(normFiniteZero(l.v), 0))
	case lenAuto:
		return layout.Auto()
	default:
		return layout.Auto()
	}
}

func toLayoutNonNegEdges(e [4]float32) layout.Rect[layout.Dimension] {
	return layout.Rect[layout.Dimension]{
		Top:    layout.Length(max(normFiniteZero(e[0]), 0)),
		Right:  layout.Length(max(normFiniteZero(e[1]), 0)),
		Bottom: layout.Length(max(normFiniteZero(e[2]), 0)),
		Left:   layout.Length(max(normFiniteZero(e[3]), 0)),
	}
}

func toLayoutSignedEdges(e [4]float32) layout.Rect[layout.Dimension] {
	return layout.Rect[layout.Dimension]{
		Top:    layout.Length(normFiniteZero(e[0])),
		Right:  layout.Length(normFiniteZero(e[1])),
		Bottom: layout.Length(normFiniteZero(e[2])),
		Left:   layout.Length(normFiniteZero(e[3])),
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

func mapJustifyContent(a Align) layout.JustifyContent {
	switch a {
	case Start:
		return layout.JustifyContentStart
	case End:
		return layout.JustifyContentEnd
	case Center:
		return layout.JustifyContentCenter
	case Stretch:
		return layout.JustifyContentStretch
	case SpaceBetween:
		return layout.JustifyContentSpaceBetween
	case SpaceAround:
		return layout.JustifyContentSpaceAround
	case SpaceEvenly:
		return layout.JustifyContentSpaceEvenly
	default:
		return layout.JustifyContentNormal
	}
}
