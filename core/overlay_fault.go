package core

import (
	"maps"
	"slices"

	"github.com/linuxsong/ambi/internal/layout"
)

const faultCloseGap float32 = 8

var faultCloseBtnStyle = NewStyle().
	PaddingX(12).
	PaddingY(6).
	Radius(6).
	Background(ColorSurface).
	Border(1, ColorBorderStrong).
	TextColor(ColorText).
	Hover(NewStyle().Background(ColorSurfaceHover).Build()).
	Active(NewStyle().Background(ColorSurfaceActive).Build()).
	Build()

func faultCloseButtonStyle() Style {
	return faultCloseBtnStyle
}

func faultCloseClickHandler(ovID NodeID) func(*Cx) {
	return func(cx *Cx) {
		if cx == nil || cx.win == nil || cx.tree == nil {
			return
		}
		ovNode := cx.tree.arena.resolve(ovID)
		if ovNode == nil {
			return
		}
		r := &cx.win.input
		epoch := r.deactivateActionEpoch()
		prevEpoch := r.pushActionEpoch(epoch)
		defer r.popActionEpoch(prevEpoch)
		r.dismissFaultModal(cx.tree, ovNode, epoch)
	}
}

func faultCloseStyleCtx(base inheritedStyleCtx) inheritedStyleCtx {
	clean := base
	clean.hidden = false
	clean.disabled = false
	clean.focusExcluded = false
	clean.interactionFlags = 0
	clean.inErrorFallback = false
	return clean
}

func detachOverlayFaultClose(ovNode *RenderNode) *RenderNode {
	closeBtn := overlayFaultCloseChild(ovNode)
	if closeBtn == nil {
		return nil
	}
	ovNode.children = ovNode.children[:len(ovNode.children)-1]
	return closeBtn
}

func createFaultCloseNode(t *treeStore, ovNode *RenderNode) *RenderNode {
	btn := t.arena.alloc()
	btn.kind = kindDiv
	btn.parentPtr = ovNode
	lbl := t.arena.alloc()
	lbl.kind = kindText
	lbl.parentPtr = btn
	btn.children = []*RenderNode{lbl}
	syncFaultCloseNodeSpec(t, btn, ovNode.id)
	return btn
}

func syncFaultCloseNodeSpec(_ *treeStore, closeBtn *RenderNode, ovID NodeID) {
	if closeBtn == nil {
		return
	}
	closeBtn.declaredStyle = faultCloseButtonStyle()
	closeBtn.flags |= flagFocusable
	bc := closeBtn.ensureCold()
	bc.slotIndex = 1
	bc.hasSlotIndex = true
	bc.flowPath = flowTagFaultClose
	if bc.interact == nil {
		bc.interact = &interactCold{}
	}
	if bc.interact.onClick == nil {
		bc.interact.onClick = faultCloseClickHandler(ovID)
	}
	if len(closeBtn.children) > 0 && closeBtn.children[0] != nil {
		lbl := closeBtn.children[0]
		lc := lbl.ensureCold()
		lc.slotIndex = 0
		lc.hasSlotIndex = true
		if lc.text == nil {
			lc.text = &textCold{}
		}
		lc.text.content = "Close"
	}
}

func overlayContentHasFocusableRoot(ovNode *RenderNode) bool {
	if ovNode == nil {
		return false
	}
	return slices.ContainsFunc(overlayContentChildren(ovNode), subtreeHasUnblockedFocusable)
}

func subtreeHasUnblockedFocusable(n *RenderNode) bool {
	if skipFocusTraversalNode(n) {
		return false
	}
	if isTabStopUnblockedByModal(n) {
		return true
	}
	return slices.ContainsFunc(n.children, subtreeHasUnblockedFocusable)
}

func hasUsableOverlayContent(ovNode *RenderNode, ov *overlayCold) bool {
	if ovNode == nil || ov == nil {
		return false
	}
	visRoot := firstVisibleOverlayContentNode(ovNode)
	return visRoot != nil && visRoot.layoutID != invalidLayoutID && !ov.placed.PanelRect.Empty()
}

func snapFaultSafeAxis(size, lo, hi, scale float32, bias snapBias) (float32, bool) {
	minP, maxP, ok := resolveBoundSpan(lo, hi, size)
	if !ok {
		return 0, false
	}
	pos := maxP
	if bias == snapStart {
		pos = minP
	}
	sub := overlaySafeAxis{
		safeMin:     lo,
		safeMax:     hi,
		layoutAvail: hi - lo,
		viewLimit:   hi,
	}
	return snapAxisInBounds(pos, size, sub, scale, bias), true
}

func placeFaultCloseY(panel Rect, btnH float32, safeY overlaySafeAxis, scale float32) float32 {
	belowY := panel.Y + panel.Height + faultCloseGap
	aboveY := panel.Y - faultCloseGap - btnH
	belowLo := max(belowY, safeY.safeMin)
	if cand, ok := snapFaultSafeAxis(btnH, belowLo, safeY.safeMax, scale, snapStart); ok {
		return cand
	}
	aboveHi := min(panel.Y-faultCloseGap, safeY.safeMax)
	if cand, ok := snapFaultSafeAxis(btnH, safeY.safeMin, aboveHi, scale, snapEnd); ok {
		return cand
	}
	interLo := max(panel.Y, safeY.safeMin)
	interHi := min(panel.Y+panel.Height, safeY.safeMax)
	if cand, ok := snapFaultSafeAxis(btnH, interLo, interHi, scale, snapEnd); ok {
		return cand
	}
	fullY := overlaySafeAxis{safeMin: 0, safeMax: safeY.viewLimit, layoutAvail: safeY.viewLimit, viewLimit: safeY.viewLimit}
	y, flipped := placeVerticalWithFlip(belowY, aboveY, btnH, 0, safeY.viewLimit)
	bias := snapStart
	if flipped {
		bias = snapEnd
	}
	return snapAxisInBounds(y, btnH, fullY, scale, bias)
}

func (p *framePipeline) placeOverlayFaultClose(ovNode *RenderNode, ov *overlayCold, closeBtn *RenderNode, ctx *overlayRunCtx) bool {
	if ovNode == nil || ov == nil || closeBtn == nil || ctx == nil {
		return false
	}
	prevBtnBounds := closeBtn.bounds
	var lbl *RenderNode
	var prevLblBounds Rect
	if len(closeBtn.children) > 0 && closeBtn.children[0] != nil {
		lbl = closeBtn.children[0]
		prevLblBounds = lbl.bounds
	}
	prevScale := p.layoutScale
	p.layoutScale = ctx.scale
	defer func() {
		p.layoutScale = prevScale
	}()

	btnLID := p.syncLayoutTree(closeBtn)
	if btnLID == invalidLayoutID {
		clearOverlaySubtreeLayoutDirty(closeBtn)
		return false
	}
	avail := layout.Size[layout.AvailableSpace]{
		Width:  layout.MaxContent(),
		Height: layout.MaxContent(),
	}
	opts := layout.Options{RoundingScale: ctx.scale}
	_ = p.tree.layout.Compute(btnLID, avail, opts)
	l := p.tree.layout.Layout(btnLID)
	if ctx.width > 0 && l.Size.Width > ctx.width {
		avail.Width = layout.Definite(ctx.width)
		_ = p.tree.layout.Compute(btnLID, avail, opts)
		l = p.tree.layout.Layout(btnLID)
	}
	btnW, btnH := l.Size.Width, l.Size.Height

	safe := overlaySafeBoxForCtx(ctx, ov.spec.viewportInset)
	hasValidContent := hasUsableOverlayContent(ovNode, ov)
	var btnX, btnY float32
	if !hasValidContent {
		rect := computeViewportAlignedPlacement(OverlayViewportCenter, Size{Width: btnW, Height: btnH}, safe, ctx.baseDir, ctx.scale)
		btnX, btnY = rect.X, rect.Y
	} else {
		panel := ov.placed.PanelRect
		btnX = snapAxisInBounds(panel.X+(panel.Width-btnW)/2, btnW, safe.x, ctx.scale, snapCenter)
		btnY = placeFaultCloseY(panel, btnH, safe.y, ctx.scale)
	}

	p.placeNode(closeBtn, btnX-l.Location.X, btnY-l.Location.Y, ctx.scale, false)
	clearOverlaySubtreeLayoutDirty(closeBtn)
	if !hasValidContent {
		ovNode.bounds = closeBtn.bounds
	} else {
		ovNode.bounds = ov.placed.PanelRect.Union(closeBtn.bounds)
	}
	return closeBtn.bounds != prevBtnBounds || (lbl != nil && lbl.bounds != prevLblBounds)
}

func (p *framePipeline) syncOverlayFaultCloseSlots(ctx *overlayRunCtx) {
	if p == nil || p.tree == nil || ctx == nil {
		return
	}
	for _, id := range p.tree.overlays {
		ovNode := p.tree.arena.resolve(id)
		if ovNode == nil || ovNode.flags&flagDead != 0 {
			continue
		}
		ov := ovNode.overlayCold()
		if ov == nil || (!ov.faultActive && !ov.faultCloseID.Valid()) {
			continue
		}
		wantClose := ov.faultActive && (!hasUsableOverlayContent(ovNode, ov) || !overlayContentHasFocusableRoot(ovNode))
		if !wantClose {
			p.removeOverlayFaultCloseSlot(ovNode, ov, ctx)
			continue
		}
		p.ensureOverlayFaultCloseSlot(ovNode, ov, ctx)
	}
}

func (p *framePipeline) removeOverlayFaultCloseSlot(ovNode *RenderNode, ov *overlayCold, ctx *overlayRunCtx) {
	closeBtn := detachOverlayFaultClose(ovNode)
	ov.faultCloseID = 0
	if closeBtn == nil {
		return
	}
	p.stageSubtreeUnmount([]*RenderNode{closeBtn})
	if visRoot := firstVisibleOverlayContentNode(ovNode); visRoot != nil && visRoot.layoutID != invalidLayoutID {
		ovNode.bounds = ov.placed.PanelRect
	} else {
		ovNode.bounds = Rect{}
	}
	p.summarizeOverlayLayer(ovNode, ctx.baseTheme, ctx.viewport, true)
	ov.ovDirty &^= ovDirtyStyle | ovDirtyLayout | ovDirtySummary | ovDirtyPaint
	p.render.visualStale = true
	ctx.res.layoutsChanged = true
	p.tree.ids.dirty = true
	p.tree.sem.dirty = true
	p.tree.actionsDirty = true
}

func (p *framePipeline) ensureOverlayFaultCloseSlot(ovNode *RenderNode, ov *overlayCold, ctx *overlayRunCtx) {
	closeBtn := overlayFaultCloseChild(ovNode)
	created := false
	if closeBtn == nil {
		closeBtn = createFaultCloseNode(p.tree, ovNode)
		ovNode.children = append(ovNode.children, closeBtn)
		ov.faultCloseID = closeBtn.id
		created = true
		p.tree.ids.dirty = true
		p.tree.sem.dirty = true
		p.tree.actionsDirty = true
	} else {
		syncFaultCloseNodeSpec(p.tree, closeBtn, ovNode.id)
	}
	cleanCtx := faultCloseStyleCtx(overlayInheritedCtxWithFallback(ov, ctx.baseTheme, ctx.baseDir))
	forceStyle := created || ctx.forceAll
	styleMask := inheritedDirtyMask(0)
	if forceStyle {
		styleMask = inhAll
	}
	p.resolveStyleNode(closeBtn, cleanCtx, styleMask, forceStyle)
	boundsChanged := p.placeOverlayFaultClose(ovNode, ov, closeBtn, ctx)
	p.summarizeOverlayLayer(ovNode, ctx.baseTheme, ctx.viewport, created || boundsChanged || ov.ovDirty&ovDirtySummary != 0)
	if created || boundsChanged || ov.ovDirty&ovDirtyPaint != 0 {
		p.render.visualStale = true
	}
	if created || boundsChanged {
		ctx.res.layoutsChanged = true
		p.tree.sem.dirty = true
	}
	ov.ovDirty &^= ovDirtyStyle | ovDirtyLayout | ovDirtySummary | ovDirtyPaint
}

func isOverlaySingleSlotEmpty(el Element) bool {
	_, hasContent, err := unwrapSingleSlot(el)
	return err == nil && !hasContent
}

func (p *framePipeline) ovHostSubNeedsRunSafe(ovNode *RenderNode) bool {
	return nodeBuildSubNeedsRunSafe(ovNode, p.tree.app)
}

func (p *framePipeline) probeOverlayContentEmpty(ovNode *RenderNode, ov *overlayCold, ctx *overlayRunCtx) bool {
	if ov == nil || ov.spec.content == nil {
		return true
	}
	t := p.tree
	sub := ovNode.cold.buildSub
	if sub == nil {
		sub = &nodeSubscriber{
			tree:   t,
			nodeID: ovNode.id,
			state:  computedDirty,
		}
		ovNode.cold.buildSub = sub
	}
	baseCx := t.baseCx()
	baseCx.now = p.now
	baseCx.theme = ctx.baseTheme
	baseCx.layoutDir = ctx.baseDir
	rec := sub.beginRecord()
	done := false
	var caught any
	var el Element
	func() {
		defer func() {
			if r := recover(); r != nil {
				caught = r
			}
		}()
		bodyCx := t.buildNodeCx(ovNode, baseCx)
		bodyCx.readTarget = rec
		el = ov.spec.content(bodyCx)
		done = true
	}()
	if !done {
		if isUncatchablePanic(caught) {
			sub.abortRecord()
			panic(caught)
		}
		sub.commitRecordMergeOnPanic()
		return false
	}
	sub.commitRecord()
	return isOverlaySingleSlotEmpty(el)
}

func (p *framePipeline) forceDismissTopologyAOverlay(ovNode *RenderNode, ov *overlayCold, s *overlayScratch, ctx *overlayRunCtx, tx *presentRestartState) {
	ov.faultDismiss = faultDismissIdle
	p.deactivateOverlayCore(ovNode, overlayInactive, s, tx, true, true)
	if !p.probeOverlayContentEmpty(ovNode, ov, ctx) {
		ov.faultDismiss = faultDismissForced
	}
	ov.ovDirty = 0
	ov.pendingInhMask = 0
	s.ovProcessed[ovNode.id] = struct{}{}
}

type purgedFaultMeta struct {
	refs           []*Ref
	nodeIDs        []NodeID
	deadOverlayIDs []NodeID
}

func mergePurgedFaultMeta(dst, src *purgedFaultMeta) *purgedFaultMeta {
	if src == nil {
		return dst
	}
	if dst == nil {
		dst = &purgedFaultMeta{}
	}
	for _, ref := range src.refs {
		if ref != nil && !slices.Contains(dst.refs, ref) {
			dst.refs = append(dst.refs, ref)
		}
	}
	for _, id := range src.nodeIDs {
		dst.nodeIDs = appendUniqueNodeID(dst.nodeIDs, id)
	}
	for _, id := range src.deadOverlayIDs {
		dst.deadOverlayIDs = appendUniqueNodeID(dst.deadOverlayIDs, id)
	}
	return dst
}

func collectDirectOwnedPurgedFaultMeta(children []*RenderNode, owner *RenderNode, dst *purgedFaultMeta) {
	for _, r := range children {
		if r != nil && r.parentPtr == owner {
			collectPurgedFaultMeta([]*RenderNode{r}, owner.id, nil, dst)
		}
	}
}

func appendUniqueNodeID(dst []NodeID, id NodeID) []NodeID {
	if !id.Valid() || slices.Contains(dst, id) {
		return dst
	}
	return append(dst, id)
}

func collectPurgedFaultMeta(
	roots []*RenderNode,
	excludeID NodeID,
	skipActive map[NodeID]struct{},
	dst *purgedFaultMeta,
) {
	if dst == nil || len(roots) == 0 {
		return
	}
	var walk func(n *RenderNode)
	walk = func(n *RenderNode) {
		if n == nil || n.flags&flagDead != 0 {
			return
		}
		if skipActive != nil {
			if _, live := skipActive[n.id]; live {
				return
			}
		}
		if n.id != excludeID {
			if r := nodeRef(n); r != nil {
				dst.refs = append(dst.refs, r)
			}
			if n.id.Valid() {
				dst.nodeIDs = append(dst.nodeIDs, n.id)
			}
			if n.isOverlayHost() {
				dst.deadOverlayIDs = appendUniqueNodeID(dst.deadOverlayIDs, n.id)
			}
		}
		for _, ch := range n.children {
			if ch != nil && ch.parentPtr == n {
				walk(ch)
			}
		}
	}
	for _, r := range roots {
		walk(r)
	}
}

func mergePurgedHostMapsIntoMeta(
	refsMap map[*Ref]NodeID,
	nodesMap map[NodeID]NodeID,
	dst *purgedFaultMeta,
) {
	if dst == nil {
		return
	}
	for r, hostOvID := range refsMap {
		if r != nil {
			dst.refs = append(dst.refs, r)
		}
		dst.deadOverlayIDs = appendUniqueNodeID(dst.deadOverlayIDs, hostOvID)
	}
	for id, hostOvID := range nodesMap {
		if id.Valid() {
			dst.nodeIDs = append(dst.nodeIDs, id)
		}
		dst.deadOverlayIDs = appendUniqueNodeID(dst.deadOverlayIDs, hostOvID)
	}
}

func recordPurgedHostEntries(
	refs []*Ref,
	nodeIDs []NodeID,
	hostOverlayID NodeID,
	refsOut *map[*Ref]NodeID,
	nodesOut *map[NodeID]NodeID,
) {
	if !hostOverlayID.Valid() {
		return
	}
	if len(refs) > 0 {
		if *refsOut == nil {
			*refsOut = make(map[*Ref]NodeID, len(refs))
		}
		for _, r := range refs {
			if r != nil {
				(*refsOut)[r] = hostOverlayID
			}
		}
	}
	if len(nodeIDs) > 0 {
		if *nodesOut == nil {
			*nodesOut = make(map[NodeID]NodeID, len(nodeIDs))
		}
		for _, id := range nodeIDs {
			if id.Valid() {
				(*nodesOut)[id] = hostOverlayID
			}
		}
	}
}

func remapPurgedHosts(
	deadOverlayIDs []NodeID,
	survivingHostOvID NodeID,
	refsMap map[*Ref]NodeID,
	nodesMap map[NodeID]NodeID,
) {
	if len(deadOverlayIDs) == 0 || !survivingHostOvID.Valid() {
		return
	}
	for r, hostOvID := range refsMap {
		if hostOvID.Valid() && slices.Contains(deadOverlayIDs, hostOvID) {
			refsMap[r] = survivingHostOvID
		}
	}
	for id, hostOvID := range nodesMap {
		if hostOvID.Valid() && slices.Contains(deadOverlayIDs, hostOvID) {
			nodesMap[id] = survivingHostOvID
		}
	}
}

func recordAndRemapPurgedSubtree(
	roots []*RenderNode,
	bn *RenderNode,
	skipActive map[NodeID]struct{},
	extraRefs map[*Ref]NodeID,
	extraNodes map[NodeID]NodeID,
	dstRefs *map[*Ref]NodeID,
	dstNodes *map[NodeID]NodeID,
) {
	if bn == nil || len(roots) == 0 {
		return
	}
	survivingHostOvID := enclosingOverlayID(bn)
	if !survivingHostOvID.Valid() {
		return
	}
	var meta purgedFaultMeta
	collectPurgedFaultMeta(roots, bn.id, skipActive, &meta)
	remapPurgedHosts(meta.deadOverlayIDs, survivingHostOvID, extraRefs, extraNodes)
	remapPurgedHosts(meta.deadOverlayIDs, survivingHostOvID, *dstRefs, *dstNodes)
	recordPurgedHostEntries(meta.refs, meta.nodeIDs, survivingHostOvID, dstRefs, dstNodes)
}

func mergePurgedHosts(
	dstRefs *map[*Ref]NodeID,
	dstNodes *map[NodeID]NodeID,
	srcRefs map[*Ref]NodeID,
	srcNodes map[NodeID]NodeID,
) {
	if len(srcRefs) > 0 {
		if *dstRefs == nil {
			*dstRefs = make(map[*Ref]NodeID, len(srcRefs))
		}
		maps.Copy(*dstRefs, srcRefs)
	}
	if len(srcNodes) > 0 {
		if *dstNodes == nil {
			*dstNodes = make(map[NodeID]NodeID, len(srcNodes))
		}
		maps.Copy(*dstNodes, srcNodes)
	}
}

func (st *presentRestartState) hasRetriedFaultOverlay(id NodeID) bool {
	return st != nil && id.Valid() && slices.Contains(st.retriedFaultOverlays, id)
}

func (st *presentRestartState) recordRetriedFaultOverlay(id NodeID) {
	if st == nil || !id.Valid() || slices.Contains(st.retriedFaultOverlays, id) {
		return
	}
	st.retriedFaultOverlays = append(st.retriedFaultOverlays, id)
}

func (st *presentRestartState) importPhase1FaultTracking(p1 *phase1State) {
	if st == nil || p1 == nil {
		return
	}
	mergePurgedHosts(&st.purgedRefHosts, &st.purgedNodeHosts, p1.purgedRefHosts, p1.purgedNodeHosts)
	st.markLBReconciled(p1.lbReconciled)
}
