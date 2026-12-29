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
	if canReceiveFocusUnblockedByModal(n) {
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

	hasValidContent := hasUsableOverlayContent(ovNode, ov)
	var btnX, btnY float32
	if !hasValidContent {
		btnX = snapOverlayCoord(clampAxis((ctx.width-btnW)/2, btnW, ctx.width), ctx.scale)
		btnY = snapOverlayCoord(clampAxis((ctx.height-btnH)/2, btnH, ctx.height), ctx.scale)
	} else {
		panel := ov.placed.PanelRect
		btnX = snapOverlayCoord(clampAxis(panel.X+(panel.Width-btnW)/2, btnW, ctx.width), ctx.scale)
		belowY := panel.Y + panel.Height + faultCloseGap
		aboveY := panel.Y - faultCloseGap - btnH
		y, _ := placeVerticalWithFlip(belowY, aboveY, btnH, ctx.height, true)
		btnY = snapOverlayCoord(y, ctx.scale)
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

type faultModalCaptureCtx struct {
	scratch         *overlayScratch
	failingOverlay  *RenderNode
	failingPrivate  bool
	preCaptured     []faultModalCandidate
	purgedRefs      []*Ref
	purgedNodeIDs   []NodeID
	deadBoundaryIDs []NodeID
	deadOverlayIDs  []NodeID
}

type purgedFaultMeta struct {
	refs            []*Ref
	nodeIDs         []NodeID
	deadBoundaryIDs []NodeID
	deadOverlayIDs  []NodeID
}

type pendingPurgedHostRemap struct {
	deadBoundaryIDs   []NodeID
	deadOverlayIDs    []NodeID
	survivingHostOvID NodeID
	newBoundaryID     NodeID
}

type faultModalCandidate struct {
	nodeID      NodeID
	isOverlay   bool
	tier        uint8 // 4: independent active, 3: placedReady, 2: failingOverlay, 1: sub-boundary, 0: self-retry
	priority    overlayPriorityKey
	state       faultModalState
	fromMigrate bool
}

type faultModalCollector struct {
	tree                *treeStore
	items               []faultModalCandidate
	hasRecoveryTrack    bool
	recoveredBoundaries []NodeID
}

func (c *faultModalCollector) boundaryFaultModalActive(bn *RenderNode) bool {
	if bn == nil || bn.flags&flagDead != 0 {
		return false
	}
	b := bn.boundaryCold()
	if b == nil || b.faultModal == nil {
		return false
	}
	if c.hasRecoveryTrack {
		return b.failed || !slices.Contains(c.recoveredBoundaries, bn.id)
	}
	return b.failed
}

func overlaySubtreeHasPrivate(ovNode *RenderNode) bool {
	if ovNode == nil || ovNode.flags&flagDead != 0 {
		return false
	}
	if ovNode.flags&(flagOwnPrivate|flagPrivate) != 0 {
		return true
	}
	return subtreeListHasPrivate(overlayContentChildren(ovNode))
}

func overlayFaultCaptureCtx(s *overlayScratch, ovNode *RenderNode) faultModalCaptureCtx {
	return faultModalCaptureCtx{
		scratch:        s,
		failingOverlay: ovNode,
		failingPrivate: overlaySubtreeHasPrivate(ovNode),
	}
}

func subtreeListHasPrivate(nodes []*RenderNode) bool {
	for _, n := range nodes {
		if n == nil || n.flags&flagDead != 0 || n.isOverlayHost() {
			continue
		}
		if n.flags&(flagOwnPrivate|flagPrivate) != 0 {
			return true
		}
		if subtreeListHasPrivate(n.children) {
			return true
		}
	}
	return false
}

func claimedNodesHavePrivate(claimed []*RenderNode, ovNode *RenderNode) bool {
	for _, n := range claimed {
		if n == nil || n == ovNode || n.flags&flagDead != 0 {
			continue
		}
		if n.isOverlayHost() {
			continue
		}
		if n.flags&(flagOwnPrivate|flagPrivate) != 0 {
			return true
		}
	}
	return false
}

func overlayHasEffectiveFaultAncestor(ovNode *RenderNode) bool {
	for cur := enclosingOverlay(ovNode.parentPtr); cur != nil; cur = enclosingOverlay(cur.parentPtr) {
		if ov := cur.overlayCold(); ov != nil && ov.faultActive {
			return true
		}
	}
	return false
}

func overlayPassedCaptureGates(ovNode *RenderNode, bn *RenderNode) bool {
	if ovNode == nil || bn == nil || ovNode.flags&(flagDead|flagHidden) != 0 || !ovNode.isOverlayHost() {
		return false
	}
	if !isDescendantOrSelf(ovNode, bn) {
		return false
	}
	ov := ovNode.overlayCold()
	if ov == nil || !ov.spec.modal || ov.spec.content == nil || ov.faultDismiss == faultDismissForced {
		return false
	}
	if _, err := validateOverlaySpec(ov.spec); err != nil {
		return false
	}
	return !overlayHasEffectiveFaultAncestor(ovNode)
}

func (c *faultModalCollector) mergeCandidate(cand faultModalCandidate) {
	for i := range c.items {
		it := &c.items[i]
		if it.isOverlay != cand.isOverlay || it.nodeID != cand.nodeID {
			continue
		}
		it.state.scrim = it.state.scrim || cand.state.scrim
		it.state.private = it.state.private || cand.state.private
		if cand.state.dismissPhase.isPendingOrRetrying() {
			it.state.dismissPhase = faultDismissPending
		}
		it.fromMigrate = it.fromMigrate || cand.fromMigrate
		if cand.tier > it.tier {
			it.tier = cand.tier
			it.priority = cand.priority
		}
		return
	}
	c.items = append(c.items, cand)
}

func (c *faultModalCollector) addOverlay(ovNode *RenderNode, tier uint8, extraPrivate bool) {
	if ovNode == nil || ovNode.flags&flagDead != 0 {
		return
	}
	ov := ovNode.overlayCold()
	if ov == nil || !ov.spec.modal {
		return
	}
	if ov.faultBoundaryID.Valid() && !c.boundaryFaultModalActive(c.tree.arena.resolve(ov.faultBoundaryID)) {
		return
	}
	phase := faultDismissPhaseOf(c.tree, ovNode)
	if phase == faultDismissForced {
		return
	}
	if phase == faultDismissRetrying {
		phase = faultDismissPending
	}
	priv := overlaySubtreeHasPrivate(ovNode) || extraPrivate
	fromMig := ov.faultBoundaryID.Valid() || phase.isPendingOrRetrying()
	c.mergeCandidate(faultModalCandidate{
		nodeID:    ovNode.id,
		isOverlay: true,
		tier:      tier,
		priority: overlayPriorityKey{
			modalRank: ov.modalRank,
			attached:  ov.isAttachedChild(),
			openSeq:   ov.openSeq,
			declIdx:   indexOfNodeID(c.tree.overlays, ovNode.id),
		},
		state: faultModalState{
			scrim:                 ov.spec.scrim,
			focusOnOpen:           ov.spec.focusOnOpen,
			restoreFocus:          ov.spec.restoreFocus,
			private:               priv,
			dismissOnOutsideClick: ov.spec.dismissOnOutsideClick,
			dismissOnEscape:       ov.spec.dismissOnEscape,
			dismissOnHidden:       ov.spec.dismissOnHidden,
			triggerRef:            ov.spec.triggerRef,
			triggerNode:           ov.spec.triggerNode,
			onDismiss:             ov.spec.onDismiss,
			dismissPhase:          phase,
		},
		fromMigrate: fromMig,
	})
}

func (c *faultModalCollector) addBoundary(bn *RenderNode, fm *faultModalState, tier uint8) {
	if bn == nil || fm == nil || fm.dismissPhase == faultDismissForced {
		return
	}
	cp := *fm
	if cp.dismissPhase == faultDismissRetrying {
		cp.dismissPhase = faultDismissPending
	}
	c.mergeCandidate(faultModalCandidate{
		nodeID:      bn.id,
		isOverlay:   false,
		tier:        tier,
		state:       cp,
		fromMigrate: true,
	})
}

func (c *faultModalCollector) scanSubtree(n *RenderNode, bn *RenderNode, scratch *overlayScratch) {
	if n == nil || n.flags&flagDead != 0 {
		return
	}
	if n.isOverlayHost() {
		ov := n.overlayCold()
		if ov != nil && ov.isIndependentModal() {
			c.addOverlay(n, 4, false)
		} else if scratch != nil && ov != nil && ov.spec.modal && !overlayHasEffectiveFaultAncestor(n) {
			if _, ready := scratch.placedReady[n.id]; ready {
				c.addOverlay(n, 3, false)
			}
		}
	}
	if n != bn && c.boundaryFaultModalActive(n) {
		c.addBoundary(n, n.boundaryCold().faultModal, 1)
	}
	for _, ch := range n.children {
		if ch != nil && ch.parentPtr == n {
			c.scanSubtree(ch, bn, scratch)
		}
	}
}

func candidateBetter(a, b faultModalCandidate) bool {
	if a.tier != b.tier {
		return a.tier > b.tier
	}
	if a.isOverlay && b.isOverlay {
		return overlayPriorityKeyHigher(a.priority, b.priority)
	}
	return a.isOverlay && !b.isOverlay
}

func (c *faultModalCollector) finalize() *faultModalState {
	if len(c.items) == 0 {
		return nil
	}
	bestIdx := 0
	for i := 1; i < len(c.items); i++ {
		if candidateBetter(c.items[i], c.items[bestIdx]) {
			bestIdx = i
		}
	}
	out := c.items[bestIdx].state
	out.dismissPhase = faultDismissIdle
	for i := range c.items {
		it := &c.items[i]
		out.scrim = out.scrim || it.state.scrim
		out.private = out.private || it.state.private
		if it.fromMigrate && it.state.dismissPhase.isPendingOrRetrying() {
			out.dismissPhase = faultDismissPending
		}
	}
	normalizeFaultModalState(&out)
	return &out
}

func (t *treeStore) captureFaultModalFromRoots(bn *RenderNode, roots []*RenderNode, extraRoots []*RenderNode, capCtx faultModalCaptureCtx, tx *presentRestartState) *faultModalState {
	hasTrack := tx != nil
	var recovered []NodeID
	if tx != nil {
		recovered = tx.recoveredFaultBoundaries
	}
	return t.captureFaultModalFromRootsWithRecovered(bn, roots, extraRoots, capCtx, hasTrack, recovered)
}

func (t *treeStore) captureFaultModalFromRootsWithRecovered(
	bn *RenderNode,
	roots []*RenderNode,
	extraRoots []*RenderNode,
	capCtx faultModalCaptureCtx,
	hasRecoveryTrack bool,
	recoveredBoundaries []NodeID,
) *faultModalState {
	if t == nil || bn == nil {
		return nil
	}
	col := faultModalCollector{
		tree:                t,
		hasRecoveryTrack:    hasRecoveryTrack,
		recoveredBoundaries: recoveredBoundaries,
	}
	for _, r := range roots {
		col.scanSubtree(r, bn, capCtx.scratch)
	}
	for _, r := range extraRoots {
		col.scanSubtree(r, bn, capCtx.scratch)
	}
	for _, cand := range capCtx.preCaptured {
		col.mergeCandidate(cand)
	}
	if capCtx.failingOverlay != nil && overlayPassedCaptureGates(capCtx.failingOverlay, bn) {
		col.addOverlay(capCtx.failingOverlay, 2, capCtx.failingPrivate)
	}
	if b := bn.boundaryCold(); b != nil && b.faultModal != nil {
		col.addBoundary(bn, b.faultModal, 0)
	}
	return col.finalize()
}

func (t *treeStore) captureFaultModalFromPhase1(bn *RenderNode, oldChildren []*RenderNode, st *phase1State, claimMark int) *faultModalState {
	if t == nil || bn == nil {
		return nil
	}
	col := faultModalCollector{tree: t}
	if st != nil {
		col.hasRecoveryTrack = true
		col.recoveredBoundaries = st.effectiveRecoveredFaultBoundaries()
	}
	for _, r := range oldChildren {
		if r != nil && r.parentPtr == bn {
			col.scanSubtree(r, bn, nil)
		}
	}
	for _, r := range bn.children {
		if r != nil && r.parentPtr == bn {
			col.scanSubtree(r, bn, nil)
		}
	}
	for _, ovID := range t.overlays {
		ovNode := t.arena.resolve(ovID)
		if ovNode == nil || ovNode.flags&flagDead != 0 || !isDescendantOrSelf(ovNode, bn) {
			continue
		}
		if ov := ovNode.overlayCold(); ov != nil && ov.isIndependentModal() {
			col.addOverlay(ovNode, 4, false)
		}
	}
	if st != nil {
		for _, u := range st.claimedOrder[claimMark:] {
			if u != nil && u != bn && isDescendantOrSelf(u, bn) {
				col.scanSubtree(u, bn, nil)
			}
		}
		for _, r := range st.detachedRoots {
			if r != nil && isDescendantOrSelf(r, bn) {
				col.scanSubtree(r, bn, nil)
			}
		}
	}
	if b := bn.boundaryCold(); b != nil && b.faultModal != nil {
		col.addBoundary(bn, b.faultModal, 0)
	}
	return col.finalize()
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
			if n.kind == kindErrorBoundary {
				dst.deadBoundaryIDs = appendUniqueNodeID(dst.deadBoundaryIDs, n.id)
			} else if n.isOverlayHost() {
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
	refsMap map[*Ref]purgedRefHost,
	nodesMap map[NodeID]purgedRefHost,
	dst *purgedFaultMeta,
) {
	if dst == nil {
		return
	}
	for r, h := range refsMap {
		if r != nil {
			dst.refs = append(dst.refs, r)
		}
		dst.deadBoundaryIDs = appendUniqueNodeID(dst.deadBoundaryIDs, h.hostBoundaryID)
	}
	for id, h := range nodesMap {
		if id.Valid() {
			dst.nodeIDs = append(dst.nodeIDs, id)
		}
		dst.deadBoundaryIDs = appendUniqueNodeID(dst.deadBoundaryIDs, h.hostBoundaryID)
	}
}

func mergeCapCtxPurgedIntoMeta(capCtx faultModalCaptureCtx, dst *purgedFaultMeta) {
	dst.refs = append(dst.refs, capCtx.purgedRefs...)
	dst.nodeIDs = append(dst.nodeIDs, capCtx.purgedNodeIDs...)
	for _, id := range capCtx.deadBoundaryIDs {
		dst.deadBoundaryIDs = appendUniqueNodeID(dst.deadBoundaryIDs, id)
	}
	for _, id := range capCtx.deadOverlayIDs {
		dst.deadOverlayIDs = appendUniqueNodeID(dst.deadOverlayIDs, id)
	}
}

func mergeFaultCaptureCtx(dst *faultModalCaptureCtx, src faultModalCaptureCtx) {
	if dst == nil {
		return
	}
	if src.failingOverlay != nil && (dst.failingOverlay == nil || dst.failingOverlay == src.failingOverlay) {
		dst.failingOverlay = src.failingOverlay
		dst.failingPrivate = dst.failingPrivate || src.failingPrivate
	}
	if len(src.purgedRefs) == 0 && len(src.purgedNodeIDs) == 0 && len(src.deadBoundaryIDs) == 0 && len(src.deadOverlayIDs) == 0 {
		return
	}
	var meta purgedFaultMeta
	mergeCapCtxPurgedIntoMeta(*dst, &meta)
	mergeCapCtxPurgedIntoMeta(src, &meta)
	dst.purgedRefs = meta.refs
	dst.purgedNodeIDs = meta.nodeIDs
	dst.deadBoundaryIDs = meta.deadBoundaryIDs
	dst.deadOverlayIDs = meta.deadOverlayIDs
}

func recordPurgedHostEntries(
	refs []*Ref,
	nodeIDs []NodeID,
	entry purgedRefHost,
	refsOut *map[*Ref]purgedRefHost,
	nodesOut *map[NodeID]purgedRefHost,
) {
	if !entry.hostOverlayID.Valid() && !entry.hostBoundaryID.Valid() {
		return
	}
	if len(refs) > 0 {
		if *refsOut == nil {
			*refsOut = make(map[*Ref]purgedRefHost, len(refs))
		}
		for _, r := range refs {
			if r != nil {
				(*refsOut)[r] = entry
			}
		}
	}
	if len(nodeIDs) > 0 {
		if *nodesOut == nil {
			*nodesOut = make(map[NodeID]purgedRefHost, len(nodeIDs))
		}
		for _, id := range nodeIDs {
			if id.Valid() {
				(*nodesOut)[id] = entry
			}
		}
	}
}

func purgedHostMatchesDead(h purgedRefHost, deadBoundaryIDs, deadOverlayIDs []NodeID) bool {
	if h.hostBoundaryID.Valid() && slices.Contains(deadBoundaryIDs, h.hostBoundaryID) {
		return true
	}
	return h.hostOverlayID.Valid() && slices.Contains(deadOverlayIDs, h.hostOverlayID)
}

func remapPurgedHosts(
	deadBoundaryIDs []NodeID,
	deadOverlayIDs []NodeID,
	survivingHostOvID NodeID,
	newBoundaryID NodeID,
	refsMap map[*Ref]purgedRefHost,
	nodesMap map[NodeID]purgedRefHost,
) {
	if len(deadBoundaryIDs) == 0 && len(deadOverlayIDs) == 0 {
		return
	}
	entry := purgedRefHost{
		hostOverlayID:  survivingHostOvID,
		hostBoundaryID: newBoundaryID,
	}
	for r, h := range refsMap {
		if purgedHostMatchesDead(h, deadBoundaryIDs, deadOverlayIDs) {
			refsMap[r] = entry
		}
	}
	for id, h := range nodesMap {
		if purgedHostMatchesDead(h, deadBoundaryIDs, deadOverlayIDs) {
			nodesMap[id] = entry
		}
	}
}

func recordAndRemapPurgedSubtree(
	roots []*RenderNode,
	bn *RenderNode,
	skipActive map[NodeID]struct{},
	extraRefs map[*Ref]purgedRefHost,
	extraNodes map[NodeID]purgedRefHost,
	dstRefs *map[*Ref]purgedRefHost,
	dstNodes *map[NodeID]purgedRefHost,
) {
	if bn == nil || len(roots) == 0 {
		return
	}
	var meta purgedFaultMeta
	collectPurgedFaultMeta(roots, bn.id, skipActive, &meta)
	survivingHostOvID := enclosingOverlayID(bn)
	remapPurgedHosts(meta.deadBoundaryIDs, meta.deadOverlayIDs, survivingHostOvID, bn.id, extraRefs, extraNodes)
	remapPurgedHosts(meta.deadBoundaryIDs, meta.deadOverlayIDs, survivingHostOvID, bn.id, *dstRefs, *dstNodes)
	recordPurgedHostEntries(meta.refs, meta.nodeIDs, purgedRefHost{
		hostOverlayID:  survivingHostOvID,
		hostBoundaryID: bn.id,
	}, dstRefs, dstNodes)
}

func mergePurgedHosts(
	dstRefs *map[*Ref]purgedRefHost,
	dstNodes *map[NodeID]purgedRefHost,
	srcRefs map[*Ref]purgedRefHost,
	srcNodes map[NodeID]purgedRefHost,
) {
	if len(srcRefs) > 0 {
		if *dstRefs == nil {
			*dstRefs = make(map[*Ref]purgedRefHost, len(srcRefs))
		}
		maps.Copy(*dstRefs, srcRefs)
	}
	if len(srcNodes) > 0 {
		if *dstNodes == nil {
			*dstNodes = make(map[NodeID]purgedRefHost, len(srcNodes))
		}
		maps.Copy(*dstNodes, srcNodes)
	}
}

func unionRecoveredFaultBoundaries(a, b []NodeID) []NodeID {
	if len(b) == 0 {
		return a
	}
	if len(a) == 0 {
		return b
	}
	out := make([]NodeID, len(a), len(a)+len(b))
	copy(out, a)
	for _, id := range b {
		if !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	return out
}

func (st *phase1State) effectiveRecoveredFaultBoundaries() []NodeID {
	if st == nil {
		return nil
	}
	return unionRecoveredFaultBoundaries(st.priorRecoveredFaultBoundaries, st.recoveredFaultBoundaries)
}

func (st *phase1State) recordPurgedHostRemap(deadBoundaryIDs, deadOverlayIDs []NodeID, survivingHostOvID, newBoundaryID NodeID) {
	if st == nil || (len(deadBoundaryIDs) == 0 && len(deadOverlayIDs) == 0) {
		return
	}
	st.purgedHostRemaps = append(st.purgedHostRemaps, pendingPurgedHostRemap{
		deadBoundaryIDs:   deadBoundaryIDs,
		deadOverlayIDs:    deadOverlayIDs,
		survivingHostOvID: survivingHostOvID,
		newBoundaryID:     newBoundaryID,
	})
}

func mergePurgedHostRemapsIntoMeta(remaps []pendingPurgedHostRemap, dst *purgedFaultMeta) {
	if dst == nil || len(remaps) == 0 {
		return
	}
	for _, r := range remaps {
		for _, id := range r.deadBoundaryIDs {
			dst.deadBoundaryIDs = appendUniqueNodeID(dst.deadBoundaryIDs, id)
		}
		for _, id := range r.deadOverlayIDs {
			dst.deadOverlayIDs = appendUniqueNodeID(dst.deadOverlayIDs, id)
		}
	}
}

func (st *phase1State) recordRecoveredFaultBoundary(id NodeID) {
	if st == nil || !id.Valid() || slices.Contains(st.recoveredFaultBoundaries, id) {
		return
	}
	st.recoveredFaultBoundaries = append(st.recoveredFaultBoundaries, id)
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
	for i := range p1.purgedHostRemaps {
		r := p1.purgedHostRemaps[i]
		remapPurgedHosts(r.deadBoundaryIDs, r.deadOverlayIDs, r.survivingHostOvID, r.newBoundaryID, st.purgedRefHosts, st.purgedNodeHosts)
	}
	mergePurgedHosts(&st.purgedRefHosts, &st.purgedNodeHosts, p1.purgedRefHosts, p1.purgedNodeHosts)
	for _, id := range p1.recoveredFaultBoundaries {
		if !slices.Contains(st.recoveredFaultBoundaries, id) {
			st.recoveredFaultBoundaries = append(st.recoveredFaultBoundaries, id)
		}
	}
}
