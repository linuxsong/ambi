package core

import (
	"math"

	"github.com/linuxsong/ambi/internal/layout"
	"github.com/linuxsong/ambi/internal/text"
)

func (p *framePipeline) needsLayoutPreFrameSnapshots() bool {
	return !p.verifyOnly && p.win != nil && (len(p.tree.overflowRowIDs) > 0 || len(p.tree.pinnedRowIDs) > 0 || p.tree.textLinkCount > 0 || p.tree.layoutBuilderCount > 0)
}

func (p *framePipeline) runLayoutPhase(root *RenderNode, width, height, scale float32, forceAll bool) {
	p.runLayoutPhaseTx(root, width, height, scale, forceAll, nil)
}

func (p *framePipeline) runLayoutPhaseTx(root *RenderNode, width, height, scale float32, forceAll bool, tx *presentRestartState) {
	p.checkWritablePhase("runLayoutPhase")
	if root == nil || p.tree == nil || p.tree.layout == nil {
		return
	}
	scale = normalizeScale(scale)
	hasLBWork := p.tree.layoutBuilderCount > 0 && root.dirty&(dirtyPostLayout|subDirtyPostLayout) != 0
	if !forceAll && !hasLBWork && root.dirty&(dirtyLayout|subDirtyLayout) == 0 && width == p.lastWidth && height == p.lastHeight && scale == p.lastScale && p.physWidth == p.lastPhysW && p.physHeight == p.lastPhysH {
		return
	}
	if p.tree.layoutBuilderCount > 0 {
		p.runMainLayoutWithBuildersTx(root, width, height, scale, tx)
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
			p.resetFallbackPausedInScope()
			if p.needsLayoutPreFrameSnapshots() {
				p.win.input.ensurePreFrameSnapshots(p.tree, p.now, true)
				p.win.ensurePreFrameFocusSnapshot(p.tree)
			}
			p.placeNode(root, 0, 0, scale, false)
			p.lastWidth, p.lastHeight, p.lastScale = width, height, scale
			p.lastPhysW, p.lastPhysH = p.physWidth, p.physHeight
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
			if fbErr := p.recoverBoundaryTx(bn, routedErr, p.tree.app.Theme(), p.tree.effectiveLayoutDir(), tx, nil); fbErr != nil {
				curNode = bn.parentPtr
				curErr = fbErr
				continue
			}
			if styleErr := p.runStylePhaseScoped(p.tree.rootNode(), nil, p.tree.app.Theme(), p.tree.effectiveLayoutDir(), false, tx); styleErr != nil {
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

func (p *framePipeline) computeFallbackLayoutScoped(bn *RenderNode, targetRect Rect, scale float32, tx *presentRestartState) (fbLID layout.NodeID, didReset bool, err error) {
	prevScale := p.layoutScale
	p.layoutScale = normalizeScale(scale)
	defer func() {
		p.layoutScale = prevScale
	}()
	if targetRect.Width <= 0 || targetRect.Height <= 0 {
		if b := bn.boundaryCold(); b != nil {
			b.fallbackLayoutPaused = true
		}
		p.clearFallbackSubtreeLayoutIDs(bn)
		return invalidLayoutID, didReset, nil
	}
	if p.tree.layoutBuilderCount > 0 {
		return p.computeFallbackLayoutWithBuilders(bn, targetRect, scale, tx)
	}
	for {
		fbLID = p.syncLayoutTree(bn)
		if fbLID == invalidLayoutID {
			if b := bn.boundaryCold(); b != nil {
				b.fallbackLayoutPaused = true
			}
			p.clearFallbackSubtreeLayoutIDs(bn)
			return fbLID, didReset, nil
		}
		pep, compErr := p.computeSubtreeLayoutSafe(fbLID, targetRect, scale)
		if pep == nil && compErr == nil {
			if b := bn.boundaryCold(); b != nil {
				b.fallbackLayoutPaused = false
			}
			return fbLID, didReset, nil
		}
		if pep == nil {
			if b := bn.boundaryCold(); b != nil {
				b.fallbackLayoutPaused = true
			}
			p.clearFallbackSubtreeLayoutIDs(bn)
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
			if fbErr := p.recoverBoundaryTx(innerBN, routedErr, p.tree.app.Theme(), p.tree.effectiveLayoutDir(), tx, nil); fbErr != nil {
				curNode = innerBN.parentPtr
				curErr = fbErr
				continue
			}
			if ov := enclosingOverlay(bn); ov != nil {
				if styleErr := p.runOverlayStylePhaseScoped(ov, bn, overlayInheritedCtx(ov.overlayCold(), p.tree), tx, false); styleErr != nil {
					return invalidLayoutID, didReset, styleErr
				}
			} else if styleErr := p.runStylePhaseScoped(p.tree.rootNode(), bn, p.tree.app.Theme(), p.tree.effectiveLayoutDir(), false, tx); styleErr != nil {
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
	resetLayoutIDs(p.tree, root)
	if root != nil {
		p.tree.markDirty(root, dirtyLayout|dirtyPaint|dirtySummary)
	}
}

func resetLayoutIDs(t *treeStore, n *RenderNode) {
	if n == nil || n.flags&flagDead != 0 {
		return
	}
	n.layoutID = invalidLayoutID
	if sc := n.scrollCold(); sc != nil {
		sc.contentLayoutID = invalidLayoutID
	}
	if ov := n.overlayCold(); ov != nil {
		ov.ovDirty |= ovDirtyLayout
		ov.lastMatchSig = overlayMatchSig{}
	}
	resetVirtualScrollLayoutID(t, n)
	for _, ch := range n.children {
		resetLayoutIDs(t, ch)
	}
}

func resetVirtualScrollLayoutID(t *treeStore, n *RenderNode) {
	if n.kind != kindVirtualScroll {
		return
	}
	if vc := n.virtualCold(); vc != nil {
		vc.invalidatePlacedSnapshot()
	}
	if t != nil {
		t.markDirty(n, dirtyPostLayout)
	}
}

func layoutChildrenTargetID(vp *RenderNode) layout.NodeID {
	if vp == nil {
		return invalidLayoutID
	}
	if vp.kind == kindScrollView {
		if sc := vp.scrollCold(); sc != nil && sc.contentLayoutID != invalidLayoutID {
			return sc.contentLayoutID
		}
	}
	return vp.layoutID
}

func (p *framePipeline) syncVisualParentChildren(vp *RenderNode) {
	targetID := layoutChildrenTargetID(vp)
	if vp == nil || targetID == invalidLayoutID || p.tree == nil || p.tree.layout == nil {
		return
	}
	if vp.kind == kindVirtualScroll {
		p.tree.layout.SetChildren(targetID)
		return
	}
	base := len(p.layoutScratch)
	defer func() { p.layoutScratch = p.layoutScratch[:base] }()
	for _, ch := range vp.children {
		p.appendExistingVisualChildIDs(ch)
	}
	p.tree.layout.SetChildren(targetID, p.layoutScratch[base:]...)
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
	p.lb.syncedPausedBoundaries = p.lb.syncedPausedBoundaries[:0]
	p.lb.pausedSyncDepth = 0
	return p.syncLayoutTreeWithToolbar(n, -1, layout.ToolbarItemFixed, 0)
}

func (p *framePipeline) syncLayoutTreeWithMatchMin(n *RenderNode, matchMinWidth float32) layout.NodeID {
	p.lb.syncedPausedBoundaries = p.lb.syncedPausedBoundaries[:0]
	p.lb.pausedSyncDepth = 0
	// Overlay layout starts at the visual root n, so the sync below cannot visit a
	// paused boundary above it.
	var paused *RenderNode
	for host := n.parentPtr; host != nil && host.isTransparentHost(); host = host.parentPtr {
		if isPausedFallbackBoundary(host) {
			paused = host
		}
	}
	if paused != nil {
		p.lb.syncedPausedBoundaries = append(p.lb.syncedPausedBoundaries, paused)
		p.lb.pausedSyncDepth = 1
	}
	return p.syncLayoutTreeWithToolbar(n, matchMinWidth, layout.ToolbarItemFixed, 0)
}

func (p *framePipeline) syncLayoutTreeWithToolbar(
	n *RenderNode,
	matchMinWidth float32,
	tbKind layout.ToolbarItemKind,
	tbPrio int32,
) layout.NodeID {
	return p.syncLayoutTreeInternal(n, matchMinWidth, tbKind, tbPrio, false, 0, 0)
}

func (p *framePipeline) syncLayoutTreeWithTightBox(n *RenderNode, width, height float32) layout.NodeID {
	p.lb.syncedPausedBoundaries = p.lb.syncedPausedBoundaries[:0]
	p.lb.pausedSyncDepth = 0
	return p.syncLayoutTreeInternal(n, -1, layout.ToolbarItemFixed, 0, true, width, height)
}

func (p *framePipeline) syncLayoutTreeInternal(
	n *RenderNode,
	matchMinWidth float32,
	tbKind layout.ToolbarItemKind,
	tbPrio int32,
	tight bool,
	tightW float32,
	tightH float32,
) layout.NodeID {
	if n.skipMainLayer() {
		return invalidLayoutID
	}
	if n.isTransparentHost() {
		return p.syncTransparentHostLayout(n, matchMinWidth, tbKind, tbPrio, tight, tightW, tightH)
	}
	rs, _ := n.effectiveResolvedStyle()
	styleHidden := n.flags&flagStyleHidden != 0
	ls := toLayoutStyle(rs, n.effectiveLayoutDir(), styleHidden)
	if n.kind == kindLayoutBuilder && !styleHidden && (rs == nil || (rs.set[0]&lbLayoutOverrideSet0 == 0 && rs.set[1]&lbLayoutOverrideSet1 == 0)) {
		ls.Display = layout.DisplayGrid
	}
	if !styleHidden {
		ls.ToolbarItemKind = tbKind
		ls.ToolbarPriority = tbPrio
		if tight {
			applyTightBoxLayoutStyle(&ls, tightW, tightH)
		}
	}
	if n.kind == kindScrollView {
		return p.syncScrollViewLayoutTree(n, rs, ls, matchMinWidth)
	}
	if !styleHidden {
		if matchMinWidth >= 0 {
			ls.MinSize.Width = layout.Length(matchMinWidth)
		}
		if n.kind == kindVirtualScroll {
			ls.Overflow = virtualScrollOuterOverflow(n)
		}
		if editableMultiLineScrollEligible(n) {
			ls.Overflow = layout.Point[layout.Overflow]{X: layout.OverflowHidden, Y: layout.OverflowHidden}
		}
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
		switch n.kind {
		case kindText:
			n.layoutID = p.tree.layout.NewLeaf(ls, p.ensureTextLeaf(n))
		case kindEditableText:
			n.layoutID = p.tree.layout.NewLeaf(ls, p.ensureEditableLeaf(n))
		default:
			n.layoutID = p.tree.layout.NewNode(ls)
		}
	} else {
		p.tree.layout.SetStyle(n.layoutID, ls)
	}
	if n.kind == kindLayoutBuilder {
		p.tree.layout.ObserveConstraints(n.layoutID, true)
	}
	if n.kind == kindText || n.kind == kindEditableText {
		return n.layoutID
	}
	if n.kind == kindVirtualScroll {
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

func applyTightBoxLayoutStyle(ls *layout.Style, width, height float32) {
	zero := layout.Length(0)
	tightSize := layout.Size[layout.Dimension]{
		Width:  layout.Length(width),
		Height: layout.Length(height),
	}
	ls.Position = layout.PositionRelative
	ls.Inset = layout.Rect[layout.Dimension]{}
	ls.Margin = layout.Rect[layout.Dimension]{Left: zero, Right: zero, Top: zero, Bottom: zero}
	ls.AspectRatio = 0
	ls.Size = tightSize
	ls.MinSize = tightSize
	ls.MaxSize = tightSize
}

func (p *framePipeline) syncScrollViewLayoutTree(n *RenderNode, rs *resolvedStyle, ls layout.Style, matchMinWidth float32) layout.NodeID {
	sc := n.ensureScrollCold()
	hidden := n.flags&flagStyleHidden != 0
	var innerAlignItems layout.AlignItems
	innerAlignItems = layout.AlignItemsStretch
	innerGap := layout.Size[layout.Dimension]{Width: layout.Length(0), Height: layout.Length(0)}
	var innerJustify layout.JustifyContent
	var innerAlignContent layout.AlignContent
	if !hidden {
		// Move content-layout properties onto the inner box so the outer viewport
		// box only governs size, positioning, margin, border, padding, clip, and scroll.
		innerGap = ls.Gap
		innerJustify = ls.JustifyContent
		innerAlignContent = ls.AlignContent
		if rs != nil && rs.set[0]&sAlignItems != 0 {
			innerAlignItems = ls.AlignItems
		}
		ls.Gap = layout.Size[layout.Dimension]{Width: layout.Length(0), Height: layout.Length(0)}
		ls.JustifyContent = 0
		ls.AlignContent = 0
		ls.Display = layout.DisplayFlex
		ls.FlexWrap = layout.FlexNoWrap
		ls.AlignItems = layout.AlignItemsStretch
		switch sc.axis {
		case ScrollAxisHorizontal:
			ls.FlexDirection = layout.FlexDirectionRow
			ls.Overflow = layout.Point[layout.Overflow]{X: layout.OverflowScroll, Y: layout.OverflowHidden}
		case ScrollAxisBoth:
			ls.FlexDirection = layout.FlexDirectionColumn
			ls.Overflow = layout.Point[layout.Overflow]{X: layout.OverflowScroll, Y: layout.OverflowScroll}
		default:
			ls.FlexDirection = layout.FlexDirectionColumn
			ls.Overflow = layout.Point[layout.Overflow]{X: layout.OverflowHidden, Y: layout.OverflowScroll}
		}
		if matchMinWidth >= 0 {
			ls.MinSize.Width = layout.Length(matchMinWidth)
		}
	}
	if n.layoutID == invalidLayoutID {
		n.layoutID = p.tree.layout.NewNode(ls)
	} else {
		p.tree.layout.SetStyle(n.layoutID, ls)
	}
	inner := layout.DefaultStyle()
	inner.Direction = ls.Direction
	inner.FlexDirection = ls.FlexDirection
	if hidden {
		if sc.axis == ScrollAxisHorizontal {
			inner.FlexDirection = layout.FlexDirectionRow
		} else {
			inner.FlexDirection = layout.FlexDirectionColumn
		}
	}
	inner.Gap = innerGap
	inner.JustifyContent = innerJustify
	inner.AlignContent = innerAlignContent
	inner.AlignItems = innerAlignItems
	inner.FlexGrow = 1
	inner.FlexShrink = 0
	inner.Overflow = layout.Point[layout.Overflow]{X: layout.OverflowVisible, Y: layout.OverflowVisible}
	if sc.axis == ScrollAxisBoth {
		inner.MinSize.Width = layout.Percent(100)
	}
	if sc.contentLayoutID == invalidLayoutID {
		sc.contentLayoutID = p.tree.layout.NewNode(inner)
	} else {
		p.tree.layout.SetStyle(sc.contentLayoutID, inner)
	}
	base := len(p.layoutScratch)
	defer func() { p.layoutScratch = p.layoutScratch[:base] }()
	for _, ch := range n.children {
		p.appendSyncedChildIDs(ch)
	}
	// Preserve dual-box topology (outer -> [contentLayoutID] -> [visual children])
	// even when Hidden(true) so visibility flips never reconstruct handles.
	p.tree.layout.SetChildren(sc.contentLayoutID, p.layoutScratch[base:]...)
	p.tree.layout.SetChildren(n.layoutID, sc.contentLayoutID)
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
		p.appendSyncedTransparentChildren(n, tbKind, tbPrio)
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
	p.styleTx.recordPresentedCandidate(n)
	prevFlags := n.flags
	updateFlag(&n.flags, flagCollapsed, nextCollapsed)
	updateFlag(&n.flags, flagHidden, n.flags&flagStyleHidden != 0 || nextCollapsed)
	if n.flags&flagHidden == prevFlags&flagHidden {
		return
	}
	if n.flags&(flagHasFocus|flagHasFocusWithin) != 0 {
		p.tree.markFocusWithinAncestorsRingDirty(n.parentPtr)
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
	if n.kind == kindTextLink {
		p.clearTextLinkVisibility(n)
		if !collapsed {
			if par := n.parentPtr; par != nil && par.flags&(flagDead|flagStyleHidden) == 0 && !par.bounds.Empty() {
				p.tree.markDirty(par, dirtyLayout)
			}
		}
		return
	}
	p.syncNodeCollapsed(n, collapsed)
	if n.isLayerBoundaryHost() {
		if n.kind == kindVirtualScroll {
			p.tree.markDirty(n, dirtyPostLayout)
		}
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
			p.tree.markDirty(n, dirtySummary|dirtySemantics)
		}
		return
	}
	p.syncNodeCollapsed(n, ancestorCollapsed)
	if n.layoutID == invalidLayoutID {
		n.bounds = Rect{}
		if n.kind != kindVirtualScroll {
			n.contentSize = Size{}
		}
		if n.bounds != prevBounds || n.contentSize != prevContent {
			dirty := dirtySummary
			if prevBounds != (Rect{}) {
				dirty |= dirtySemantics
			}
			p.tree.markDirty(n, dirty)
		}
		if n.kind == kindVirtualScroll {
			p.markVirtualScrollPlaceDirty(n, scale)
			return
		}
		if n.kind == kindOverflowRow {
			p.collectOverflowRowFrameCollapsed(n, ancestorCollapsed)
		}
		if n.kind == kindText && len(n.children) > 0 {
			p.placeTextLinks(n, scale, ancestorCollapsed)
		}
		return
	}
	var l layout.Layout
	if n.flags&flagHidden != 0 {
		n.bounds = Rect{}
		if n.kind != kindVirtualScroll {
			n.contentSize = Size{}
		}
	} else {
		l = p.tree.layout.Layout(n.layoutID)
		n.bounds = Rect{
			X:      parentX + l.Location.X,
			Y:      parentY + l.Location.Y,
			Width:  l.Size.Width,
			Height: l.Size.Height,
		}
		if n.kind != kindVirtualScroll {
			n.contentSize = Size{
				Width:  l.ContentSize.Width,
				Height: l.ContentSize.Height,
			}
		}
	}
	if n.bounds != prevBounds || n.contentSize != prevContent {
		dirty := dirtySummary
		if n.bounds != prevBounds {
			dirty |= dirtySemantics
		}
		p.tree.markDirty(n, dirty)
		if sc := n.scrollCold(); sc != nil {
			sc.invalidateContentCache()
		}
	}
	if n.kind == kindVirtualScroll {
		p.markVirtualScrollPlaceDirty(n, scale)
		return
	}
	if n.flags&flagScrollable != 0 && n.flags&flagHidden == 0 && n.kind != kindEditableText {
		p.syncPlacedScrollMetrics(n, l, scale)
	}
	if n.kind == kindText {
		if n.flags&flagHidden == 0 {
			p.ensureTextParagraphForBounds(n, scale)
		}
		if len(n.children) > 0 {
			p.placeTextLinks(n, scale, ancestorCollapsed)
		}
		return
	}
	if n.kind == kindEditableText {
		return
	}
	if n.kind == kindOverflowRow {
		p.placeOverflowRowChildren(n, scale, ancestorCollapsed)
		return
	}
	childOriginX, childOriginY := n.bounds.X, n.bounds.Y
	if n.kind == kindScrollView {
		if sc := n.scrollCold(); sc != nil && sc.contentLayoutID != invalidLayoutID {
			cl := p.tree.layout.Layout(sc.contentLayoutID)
			childOriginX += cl.Location.X
			childOriginY += cl.Location.Y
		}
	}
	for _, ch := range n.children {
		p.placeNode(ch, childOriginX, childOriginY, scale, ancestorCollapsed)
	}
}

func (p *framePipeline) syncPlacedScrollMetrics(n *RenderNode, l layout.Layout, scale float32) {
	sc := n.ensureScrollCold()
	prevInfo := nodeScrollInfo(n)
	prevOffset := sc.offset
	rs, _ := n.effectiveResolvedStyle()
	borderW := resolvedBorderWidths(rs, n.effectiveLayoutDir())
	padBox := paddingBoxRect(n.bounds, borderW)
	sc.viewport = Size{Width: padBox.Width, Height: padBox.Height}
	sc.contentSize = Size{Width: l.ContentSize.Width, Height: l.ContentSize.Height}

	var nextMin, nextMax Point
	if sc.canScrollX {
		if n.effectiveLayoutDir() == LayoutDirectionRightToLeft {
			// Match CSSOM View scrollLeft <= 0 for RTL containers.
			nextMin.X = -l.ScrollWidth()
			nextMax.X = max(0, -l.OverflowInlineStart)
		} else {
			nextMin.X = min(0, l.OverflowInlineStart)
			nextMax.X = l.ScrollWidth()
		}
	}
	if sc.canScrollY {
		nextMin.Y = min(0, l.OverflowBlockStart)
		nextMax.Y = l.ScrollHeight()
	}
	sc.min = nextMin
	sc.max = nextMax

	if sc.stickToBottom && sc.canScrollY {
		wasAtBottom := !sc.hasPrevMax || sc.offset.Y >= sc.prevMaxY-1
		if wasAtBottom && (!sc.hasPrevMax || nextMax.Y > sc.prevMaxY) {
			sc.offset.Y = nextMax.Y
		}
	}
	sc.prevMaxY = nextMax.Y
	sc.hasPrevMax = true

	sc.offset = clampScrollPoint(sc.offset, nextMin, nextMax)
	if !sc.canScrollX {
		sc.offset.X = 0
	}
	if !sc.canScrollY {
		sc.offset.Y = 0
	}
	if sc.offset != prevOffset {
		p.tree.markScrollOffsetDirty(n)
	}
	nextInfo := nodeScrollInfo(n)
	if !sc.hasPrevOffset || sc.prevOffset != sc.offset || sc.prevScale != scale || prevInfo != nextInfo {
		p.markScrollPrevDirty(n)
	}
}

func (p *framePipeline) syncPlacedEditableScrollMetrics(n *RenderNode, scale float32) {
	ec := n.editableCold()
	scale = normalizeScale(scale)
	sc := n.ensureScrollCold()
	prevInfo := nodeScrollInfo(n)
	prevOffset := sc.offset
	padBox, contentRect, pad := editablePaddingAndContentRect(n)
	placedPx := editableWrapWidthPx(contentRect.Width, scale)
	rtl := n.effectiveLayoutDir() == LayoutDirectionRightToLeft
	blocks := ec.ensureMultiLineLayout(p.fonts, placedPx, scale, rtl, p.textLayoutEnv(ec.textScaleFixed))
	docLen := len(ec.frameDocView().text)
	if ec.preedit != nil && ec.preedit.blocks != nil {
		blocks = ec.preedit.blocks
		docLen = len(ec.preedit.doc)
	}

	var textHeightPx float32
	if blocks != nil {
		textHeightPx = blocks.Height()
		if _, _, virtual := blocks.LineOf(docLen, text.AffinityStrong); virtual {
			textHeightPx += blocks.LineHeight()
		}
	}
	contentH := float32(math.Round(float64(pad[0]+pad[2])*float64(scale)+float64(textHeightPx))) / scale
	rawMaxY := contentH - padBox.Height
	var maxY float32
	if rawMaxY > 0.5/scale {
		maxY = rawMaxY
	}
	sc.viewport = Size{Width: padBox.Width, Height: padBox.Height}
	sc.contentSize = Size{Width: padBox.Width, Height: contentH}
	sc.min = Point{}
	sc.max = Point{X: 0, Y: maxY}
	sc.prevMaxY = maxY
	sc.hasPrevMax = true

	sc.offset = clampScrollPoint(Point{X: 0, Y: sc.offset.Y}, sc.min, sc.max)
	if sc.offset != prevOffset {
		p.tree.markScrollOffsetDirty(n)
	}
	nextInfo := nodeScrollInfo(n)
	if !sc.hasPrevOffset || sc.prevOffset != sc.offset || sc.prevScale != scale || prevInfo != nextInfo {
		p.markScrollPrevDirty(n)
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

func isFailedErrorBoundary(n *RenderNode) bool {
	if n == nil || n.kind != kindErrorBoundary {
		return false
	}
	b := n.boundaryCold()
	return b != nil && b.failed
}

func isPausedFallbackBoundary(n *RenderNode) bool {
	if n == nil || n.kind != kindErrorBoundary {
		return false
	}
	b := n.boundaryCold()
	return b != nil && b.failed && b.fallbackLayoutPaused
}

func (p *framePipeline) syncTransparentHostLayout(
	n *RenderNode,
	matchMinWidth float32,
	tbKind layout.ToolbarItemKind,
	tbPrio int32,
	tight bool,
	tightW float32,
	tightH float32,
) layout.NodeID {
	if isPausedFallbackBoundary(n) {
		if p.lb.pausedSyncDepth == 0 {
			p.lb.syncedPausedBoundaries = append(p.lb.syncedPausedBoundaries, n)
		}
		p.lb.pausedSyncDepth++
		defer func() { p.lb.pausedSyncDepth-- }()
	}
	for _, ch := range n.children {
		if lid := p.syncLayoutTreeInternal(ch, matchMinWidth, tbKind, tbPrio, tight, tightW, tightH); lid != invalidLayoutID {
			return lid
		}
	}
	return invalidLayoutID
}

func (p *framePipeline) appendSyncedTransparentChildren(n *RenderNode, tbKind layout.ToolbarItemKind, tbPrio int32) {
	if isPausedFallbackBoundary(n) {
		if p.lb.pausedSyncDepth == 0 {
			p.lb.syncedPausedBoundaries = append(p.lb.syncedPausedBoundaries, n)
		}
		p.lb.pausedSyncDepth++
		defer func() { p.lb.pausedSyncDepth-- }()
	}
	for _, ch := range n.children {
		p.appendSyncedChildIDsWithToolbar(ch, tbKind, tbPrio)
	}
}

func (p *framePipeline) clearFallbackSubtreeLayoutIDs(bn *RenderNode) {
	if bn == nil || p.tree == nil {
		return
	}
	var walk func(n *RenderNode)
	walk = func(n *RenderNode) {
		if n == nil || n.flags&flagDead != 0 || n.isLayerBoundaryHost() {
			return
		}
		if n.layoutID != invalidLayoutID && p.tree.layout != nil {
			p.tree.layout.Remove(n.layoutID)
		}
		n.layoutID = invalidLayoutID
		if sc := n.scrollCold(); sc != nil && sc.contentLayoutID != invalidLayoutID {
			if p.tree.layout != nil {
				p.tree.layout.Remove(sc.contentLayoutID)
			}
			sc.contentLayoutID = invalidLayoutID
		}
		for _, ch := range n.children {
			walk(ch)
		}
	}
	for _, ch := range bn.children {
		walk(ch)
	}
}

func clearLayoutDirty(n *RenderNode) {
	if n.skipMainLayer() {
		return
	}
	n.dirty &^= dirtyLayout | subDirtyLayout
	if n.kind == kindVirtualScroll {
		return
	}
	for _, ch := range n.children {
		clearLayoutDirty(ch)
	}
}

func virtualScrollOuterOverflow(n *RenderNode) layout.Point[layout.Overflow] {
	if sc := n.scrollCold(); sc != nil && sc.axis == ScrollAxisHorizontal {
		return layout.Point[layout.Overflow]{X: layout.OverflowScroll, Y: layout.OverflowHidden}
	}
	return layout.Point[layout.Overflow]{X: layout.OverflowHidden, Y: layout.OverflowScroll}
}

func (p *framePipeline) markVirtualScrollPlaceDirty(n *RenderNode, scale float32) {
	vc := n.virtualCold()
	if vc == nil {
		p.tree.markDirty(n, dirtyPostLayout)
		return
	}
	cur := computeVirtualScrollPlacedSnapshot(n, n.scrollCold(), scale)
	if !vc.hasPlacedWindow || vc.placed != cur || (cur.hostHidden && (len(vc.mountedRows) > 0 || len(n.children) > 0)) {
		p.tree.markDirty(n, dirtyPostLayout)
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
	childClip := nodeEffectiveChildClip(n, parentClip)

	sc := n.scrollCold()
	isScrollable := sc != nil && n.flags&flagScrollable != 0
	if isScrollable && !forceAll && sc.cachedContentValid && sc.cachedGeomEpoch == sc.childrenGeomEpoch && n.dirty&subDirtySummary == 0 {
		p.aggregateNodeSummaryFromScrollCache(n, sc, nodeTheme, childClip)
		n.dirty &^= dirtySummary | subDirtySummary
		return
	}

	walkClip := childClip
	if isScrollable || isPinnedRowActive(n) {
		// Decouple descendant summary clips from scroll position so pure scrolling
		// never invalidates or re-walks off-screen rows.
		walkClip = unboundedClipRect
	}
	for _, ch := range n.children {
		if ch == nil {
			continue
		}
		if !forceAll && ch.dirty&(dirtySummary|subDirtySummary) == 0 &&
			(ch.clipRect == walkClip || ch.flags&flagHidden != 0) {
			continue
		}
		p.summarizeNode(ch, nodeTheme, walkClip, forceAll)
	}

	p.aggregateNodeSummary(n, nodeTheme, childClip)
	n.dirty &^= dirtySummary | subDirtySummary
}

func (p *framePipeline) aggregateNodeSummary(n *RenderNode, nodeTheme *Theme, childClip Rect) {
	if isPinnedRowActive(n) {
		p.aggregatePinnedRowSummary(n, nodeTheme, childClip)
		return
	}
	if sc := n.scrollCold(); sc != nil && n.flags&flagScrollable != 0 {
		var contentInk, contentHit Rect
		var below subtreeFlags
		for _, ch := range n.children {
			if ch == nil || ch.flags&flagDead != 0 || ch.flags&flagHidden != 0 || ch.isOverlayHost() {
				continue
			}
			below |= ch.sub
			contentInk = contentInk.Union(ch.inkBounds)
			contentHit = contentHit.Union(ch.hitExtent)
		}
		sc.cachedContentInk = contentInk
		sc.cachedContentHit = contentHit
		sc.cachedContentBelow = below
		sc.cachedGeomEpoch = sc.childrenGeomEpoch
		sc.cachedContentValid = true
		p.aggregateNodeSummaryFromScrollCache(n, sc, nodeTheme, childClip)
		return
	}
	ink, hit := p.nodeSelfSummaryBounds(n, nodeTheme)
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
	ink, hit, below = applyNodeSummaryEffect(n, ink, hit, below)
	p.storeNodeSummary(n, ink, hit, below)
}

func (p *framePipeline) aggregateNodeSummaryFromScrollCache(n *RenderNode, sc *scrollCold, nodeTheme *Theme, childClip Rect) {
	ink, hit := p.nodeSelfSummaryBounds(n, nodeTheme)
	var scale float32 = 1
	if p.tree != nil {
		scale = normalizeScale(p.tree.presentedScale)
	}
	shift := sc.presentedScrollShift(scale)
	shiftedInk := shiftRect(sc.cachedContentInk, -shift.X, -shift.Y)
	shiftedHit := shiftRect(sc.cachedContentHit, -shift.X, -shift.Y)
	ink = ink.Union(shiftedInk.Intersect(childClip))
	hit = hit.Union(shiftedHit.Intersect(childClip))
	ink, hit, below := applyNodeSummaryEffect(n, ink, hit, sc.cachedContentBelow)
	p.storeNodeSummary(n, ink, hit, below)
}

func (p *framePipeline) nodeSelfSummaryBounds(n *RenderNode, nodeTheme *Theme) (ink, hit Rect) {
	if n.kind == kindTextLink {
		return textLinkSummaryBounds(p.tree, p.focusNodeID(), p.focusVisible(), n, nodeTheme)
	}
	ink = n.bounds
	hit = n.bounds
	if rs, _ := n.effectiveResolvedStyle(); rs != nil {
		if elev := resolveElevation(rs, nodeTheme); elev.shadowSet {
			ink = ink.Union(shadowExtentRect(n.bounds, elev.shadow))
		}
	}
	if n.isTransparentHost() {
		if focusRingActiveFor(p.tree, p.focusNodeID(), p.focusVisible(), n, nodeTheme) {
			if u := nodeVisualUnionBounds(n); !u.Empty() {
				ink = ink.Union(expandRect(u, focusRingWidth))
			}
		}
	} else if focusRingVisibleFor(p.tree, p.focusNodeID(), p.focusVisible(), n, nodeTheme) {
		ink = ink.Union(expandRect(n.bounds, focusRingWidth))
	}
	if n.kind == kindText && n.cold != nil && n.cold.text != nil {
		if n.cold.text.rich != nil {
			ink = richTextSelfInkBounds(n, n.cold.text, ink)
		} else if n.cold.text.underline == UnderlineWavy {
			ink = plainTextWavyInkBounds(n, n.cold.text, ink)
		}
	}
	if n.kind != kindVirtualScroll && n.layoutID != invalidLayoutID && p.tree != nil && p.tree.layout != nil {
		cs := p.tree.layout.Layout(n.layoutID).ContentSize
		n.contentSize = Size{Width: cs.Width, Height: cs.Height}
	}
	return ink, hit
}

func (p *framePipeline) storeNodeSummary(n *RenderNode, ink, hit Rect, below subtreeFlags) {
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
	if n.flags&flagRovingActive != 0 {
		sub |= subRovingActive
	}
	if n.flags&flagRovingExcluded != 0 {
		sub |= subRovingExcluded
	}
	if n.flags&(flagSelectionScope|flagSelectableText) != 0 {
		sub |= subHasSelectionScope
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

func contentBoxRect(bounds Rect, border, pad [4]float32) Rect {
	left := border[3] + pad[3]
	right := border[1] + pad[1]
	top := border[0] + pad[0]
	bottom := border[2] + pad[2]
	return Rect{
		X:      bounds.X + left,
		Y:      bounds.Y + top,
		Width:  max(0, bounds.Width-left-right),
		Height: max(0, bounds.Height-top-bottom),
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

const maxShadowExtentCoord float64 = 1e18

func clampShadowExtentCoord(v float64) float64 {
	if v > maxShadowExtentCoord {
		return maxShadowExtentCoord
	}
	if v < -maxShadowExtentCoord {
		return -maxShadowExtentCoord
	}
	return v
}

func shadowExtentRect(bounds Rect, sh BoxShadow) Rect {
	if !isFinite(bounds.X) || !isFinite(bounds.Y) || !isFinite(bounds.Width) || !isFinite(bounds.Height) {
		return Rect{}
	}
	const minShadowSigma = 0.2
	expand := float64(sh.Spread) + 3*max(float64(sh.Blur)*0.5, minShadowSigma)
	x0 := float64(bounds.X) + float64(sh.Offset.X) - expand
	y0 := float64(bounds.Y) + float64(sh.Offset.Y) - expand
	x1 := float64(bounds.X) + float64(sh.Offset.X) + float64(bounds.Width) + expand
	y1 := float64(bounds.Y) + float64(sh.Offset.Y) + float64(bounds.Height) + expand
	if !isFinite64(x0) || !isFinite64(y0) || !isFinite64(x1) || !isFinite64(y1) || !(x1 > x0 && y1 > y0) {
		return Rect{}
	}
	x0 = clampShadowExtentCoord(x0)
	y0 = clampShadowExtentCoord(y0)
	x1 = clampShadowExtentCoord(x1)
	y1 = clampShadowExtentCoord(y1)
	if !(x1 > x0 && y1 > y0) {
		return Rect{}
	}
	// Note: nodeSelfSummaryBounds unions this rect with n.bounds so degenerate
	// shadow extents never shrink inkBounds below n.bounds.
	return Rect{
		X:      float32(x0),
		Y:      float32(y0),
		Width:  float32(x1 - x0),
		Height: float32(y1 - y0),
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

// resolvedQuantizedBorderWidths returns [top, right, bottom, left] border widths
// snapped to integer physical pixels under ADR-137 Q5=A via layout.QuantizeBorderWidth.
func resolvedQuantizedBorderWidths(rs *resolvedStyle, dir LayoutDirection, scale float32) [4]float32 {
	b := resolvedBorderWidths(rs, dir)
	if !(scale > 0) || math.IsInf(float64(scale), 0) {
		return b
	}
	for i := range b {
		b[i], _ = layout.QuantizeBorderWidth(b[i], scale)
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
