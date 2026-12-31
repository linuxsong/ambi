package core

import (
	"maps"
)

// handleTable maps every identity handle that must be unique across the live
// layers of one window to its owning node.
type handleTable struct {
	globalKeys map[GlobalKey]NodeID
	refs       map[*Ref]NodeID
	overflow   map[*OverflowState]NodeID
	text       map[*TextFieldState]NodeID
	scroll     map[*ScrollController]NodeID
}

func (h *handleTable) clear() {
	h.globalKeys = shrinkOrClearMap(h.globalKeys)
	h.refs = shrinkOrClearMap(h.refs)
	h.overflow = shrinkOrClearMap(h.overflow)
	h.text = shrinkOrClearMap(h.text)
	h.scroll = shrinkOrClearMap(h.scroll)
}

// frameHandleIndex is the single source of handle ownership inside a frame
// (D4727). While closed it is an alias of the committed treeStore tables. Any
// ownership change opens it for the rest of the frame; an open index answers
// only from the layer being walked (cur) and the layers already sealed in this
// pass, never from the committed tables.
type frameHandleIndex struct {
	open       bool
	mainSealed bool
	cur        handleTable
	sealed     handleTable
	layers     []NodeID
	failed     []*RenderNode
}

func (idx *frameHandleIndex) openFrame() {
	idx.open = true
}

func (idx *frameHandleIndex) resetLayers() {
	idx.cur.clear()
	idx.sealed.clear()
	idx.mainSealed = false
	idx.layers = idx.layers[:0]
}

// resetWalk prepares the index for walking layerID. Main always starts a new
// pass, so an open index forgets every layer sealed before it.
func (idx *frameHandleIndex) resetWalk(layerID NodeID) {
	if idx.open && !layerID.Valid() {
		idx.resetLayers()
		return
	}
	idx.cur.clear()
}

// closeFrame returns to the committed alias. The layer order survives because
// Phase 4a recovery and clean frames still need it.
func (idx *frameHandleIndex) closeFrame() {
	idx.cur.clear()
	idx.sealed.clear()
	idx.mainSealed = false
	idx.open = false
}

func liveHandleOwner[K comparable](t *treeStore, table map[K]NodeID, key K, handleOf func(*RenderNode) K) *RenderNode {
	id, ok := table[key]
	if !ok {
		return nil
	}
	n := t.arena.resolve(id)
	if n == nil || n.flags&flagDead != 0 || handleOf(n) != key {
		return nil
	}
	return n
}

func claimHandle[K comparable](t *treeStore, cur *map[K]NodeID, sealed map[K]NodeID, key K, id NodeID, handleOf func(*RenderNode) K) bool {
	if owner := liveHandleOwner(t, *cur, key, handleOf); owner != nil && owner.id != id {
		return false
	}
	if owner := liveHandleOwner(t, sealed, key, handleOf); owner != nil && owner.id != id {
		return false
	}
	if *cur == nil {
		*cur = make(map[K]NodeID, 8)
	}
	(*cur)[key] = id
	return true
}

func mergeHandles[K comparable](dst, src *map[K]NodeID) {
	if len(*dst) == 0 {
		*dst, *src = *src, *dst
		return
	}
	maps.Copy(*dst, *src)
}

func stageLiveHandles[K comparable](t *treeStore, dst *map[K]NodeID, src map[K]NodeID, handleOf func(*RenderNode) K) {
	for key, id := range src {
		if liveHandleOwner(t, src, key, handleOf) == nil {
			continue
		}
		if *dst == nil {
			*dst = make(map[K]NodeID, len(src))
		}
		(*dst)[key] = id
	}
}

// restoreKeyOwners re-asserts GlobalKey winners in treeStore.globalKeys, where
// reconciliation of a losing claimant may have overwritten or deleted them.
func restoreKeyOwners(t *treeStore, winners map[GlobalKey]NodeID) {
	for gk := range winners {
		if owner := liveHandleOwner(t, winners, gk, (*RenderNode).globalKey); owner != nil {
			t.globalKeys[scopedGlobalKey{hostID: nodeDeferredHostID(owner), key: gk}] = owner.id
		}
	}
}

// publish moves the walked handles into the sealed tables.
func (idx *frameHandleIndex) publish(t *treeStore) {
	restoreKeyOwners(t, idx.cur.globalKeys)
	mergeHandles(&idx.sealed.globalKeys, &idx.cur.globalKeys)
	mergeHandles(&idx.sealed.refs, &idx.cur.refs)
	mergeHandles(&idx.sealed.overflow, &idx.cur.overflow)
	mergeHandles(&idx.sealed.text, &idx.cur.text)
	mergeHandles(&idx.sealed.scroll, &idx.cur.scroll)
	idx.cur.clear()
}

func (idx *frameHandleIndex) seal(t *treeStore, layerID NodeID) {
	idx.publish(t)
	if layerID.Valid() {
		idx.layers = append(idx.layers, layerID)
		return
	}
	idx.layers = idx.layers[:0]
	idx.mainSealed = true
}

type layerVisit uint8

const (
	layerVisitNone layerVisit = iota
	layerVisitClaim
	layerVisitSeed
	layerVisitFindRef
)

// layerWalk is the only traversal that defines handle priority inside a layer.
//
//	Shell(X)   = document pre-order including VirtualScroll containers, Overlay
//	             hosts and failed boundaries themselves, but not their contents
//	Rows(v)    = Shell(v.children) ++ Rows(u) for each nested container u
//	Healthy(X) = Shell(X) ++ Rows(v) for each container v
//	Order(L)   = Healthy(roots) ++ Healthy(b.children) for each failed boundary b
//	             in discovery order
//
// With run set, every container executes right before its rows are visited, so
// the containers of a layer execute in the same order that ranks their handles.
// The transaction is a walk parameter instead of a field: a field would escape
// together with failed and cost one allocation per frame.
type layerWalk struct {
	p       *framePipeline
	idx     *frameHandleIndex
	visit   layerVisit
	gated   bool
	run     bool
	layerID NodeID
	failed  []*RenderNode
	rootBuf [1]*RenderNode

	pass          vsDFSPassState
	resumeAt      *RenderNode
	skipPendingLB bool

	tombstones map[GlobalKey]struct{}
	dupNode    *RenderNode
	dupErr     error

	seeds *phase1State

	wantRef *Ref
	found   *RenderNode
}

func isFailedBoundary(n *RenderNode) bool {
	if n == nil || n.kind != kindErrorBoundary {
		return false
	}
	b := n.boundaryCold()
	return b != nil && b.failed
}

func (w *layerWalk) layer(st *presentRestartState, roots []*RenderNode) bool {
	w.failed = w.failed[:0]
	if !w.healthy(st, roots, 0) {
		return false
	}
	for i := 0; i < len(w.failed); i++ {
		boundary := w.failed[i]
		if !w.healthy(st, boundary.children, virtualScrollNestDepth(boundary)) {
			return false
		}
	}
	return true
}

func (w *layerWalk) healthy(st *presentRestartState, roots []*RenderNode, depth int) bool {
	return w.shells(roots) && w.rows(st, roots, depth)
}

func (w *layerWalk) skipClean(n *RenderNode) bool {
	return w.gated && n.dirty&(dirtyPostLayout|subDirtyPostLayout) == 0
}

func (w *layerWalk) shells(nodes []*RenderNode) bool {
	for _, n := range nodes {
		if n == nil || n.flags&flagDead != 0 || w.skipClean(n) {
			continue
		}
		if !w.enter(n) {
			return false
		}
		if isFailedBoundary(n) {
			w.failed = append(w.failed, n)
			continue
		}
		if w.skipPendingLB && n.isLayoutBuilder() {
			lb := n.layoutBuilderCold()
			if lb != nil && (lb.needsBuild || n.dirty&dirtyPostLayout != 0) {
				continue
			}
		}
		if !n.isLayerBoundaryHost() && !w.shells(n.children) {
			return false
		}
	}
	return true
}

func (w *layerWalk) rows(st *presentRestartState, nodes []*RenderNode, depth int) bool {
	for _, n := range nodes {
		if isStoppedLayerNode(n) || isFailedBoundary(n) {
			continue
		}
		if n.kind != kindVirtualScroll {
			if !w.skipClean(n) && !w.rows(st, n.children, depth) {
				return false
			}
			continue
		}
		if w.skipClean(n) && !virtualScrollSelfNeedsWork(w.p.tree, n) {
			continue
		}
		if w.run && !w.runContainer(st, n, depth) {
			return false
		}
		if !w.healthy(st, n.children, depth+1) {
			return false
		}
	}
	return true
}

// runContainer executes one container. It stops the walk when the frame must
// restart, and when the execution opened the index underneath a walk that does
// not claim. The claiming walk that follows resumes after that container, so a
// pass never executes a container twice.
func (w *layerWalk) runContainer(st *presentRestartState, n *RenderNode, depth int) bool {
	if w.resumeAt != nil {
		if n == w.resumeAt {
			w.resumeAt = nil
		}
		return true
	}
	wasOpen := w.idx.open
	w.p.visitVirtualScrollContainer(st, &w.pass, n, depth)
	if w.pass.needMainRestart {
		return false
	}
	if w.idx.open != wasOpen {
		w.resumeAt = n
		return false
	}
	return true
}

func (w *layerWalk) enter(n *RenderNode) bool {
	switch w.visit {
	case layerVisitClaim:
		if err := w.claim(n); err != nil {
			w.dupNode, w.dupErr = n, err
			return false
		}
	case layerVisitSeed:
		recordNodeHandlesToPhase1Seed(w.seeds, n)
	case layerVisitFindRef:
		if nodeRef(n) == w.wantRef {
			w.found = n
			return false
		}
	default:
	}
	return true
}

func (w *layerWalk) claim(n *RenderNode) error {
	t, idx := w.p.tree, w.idx
	if gk := n.globalKey(); gk.Valid() {
		if _, dead := w.tombstones[gk]; dead {
			return errDuplicateGlobalKey
		}
		if !claimHandle(t, &idx.cur.globalKeys, idx.sealed.globalKeys, gk, n.id, (*RenderNode).globalKey) {
			return errDuplicateGlobalKey
		}
	}
	if ref := nodeRef(n); ref != nil {
		if t.refOwnerConflict(ref) || !claimHandle(t, &idx.cur.refs, idx.sealed.refs, ref, n.id, nodeRef) {
			return errDuplicateRef
		}
	}
	if state := nodeOverflowState(n); state != nil {
		checkOwnerMatch(state.ownerApp, t.app, "OverflowRow")
		if t.overflowStateOwnerConflict(state) || !claimHandle(t, &idx.cur.overflow, idx.sealed.overflow, state, n.id, nodeOverflowState) {
			return errDuplicateOverflowState
		}
	}
	if state := nodeTextFieldState(n); state != nil {
		if t.textFieldStateOwnerConflict(state) || !claimHandle(t, &idx.cur.text, idx.sealed.text, state, n.id, nodeTextFieldState) {
			return errDupTextFieldState
		}
	}
	if ctrl := nodeScrollController(n); ctrl != nil {
		if t.scrollControllerOwnerConflict(ctrl) || !claimHandle(t, &idx.cur.scroll, idx.sealed.scroll, ctrl, n.id, nodeScrollController) {
			return errDuplicateScrollController
		}
	}
	return nil
}

func (w *layerWalk) roots(layerID NodeID) []*RenderNode {
	if !layerID.Valid() {
		w.rootBuf[0] = w.p.tree.rootNode()
		return w.rootBuf[:]
	}
	host := w.p.tree.arena.resolve(layerID)
	if host == nil || host.flags&flagDead != 0 {
		return nil
	}
	return overlayContentChildren(host)
}

// claimLayer walks and seals one layer without executing its containers.
func (p *framePipeline) claimLayer(layerID NodeID) (*RenderNode, error) {
	idx := &p.handleIndex
	w := layerWalk{p: p, idx: idx, visit: layerVisitClaim, layerID: layerID, failed: idx.failed[:0]}
	defer func() { idx.failed = shrinkOrClearSlice(w.failed) }()
	if !w.layer(nil, w.roots(layerID)) {
		idx.cur.clear()
		return w.dupNode, w.dupErr
	}
	idx.seal(p.tree, layerID)
	return nil, nil
}

// reusedContentConflicts reports whether overlay content that nothing dirtied
// holds a handle owned by an earlier layer of this frame, or a GlobalKey rolled
// back in it. Such content must be rebuilt instead of reused, so reconciliation
// is the only place that resolves conflicts of an overlay shell. Rows are left
// to the layer walk, which ranks them for built content as well.
func (p *framePipeline) reusedContentConflicts(layerID NodeID, tx *presentRestartState) bool {
	idx := &p.handleIndex
	w := layerWalk{p: p, idx: idx, visit: layerVisitClaim, layerID: layerID, failed: idx.failed[:0]}
	if tx != nil {
		w.tombstones = tx.tombstoneGKs
	}
	claimed := w.shells(w.roots(layerID))
	for i := 0; claimed && i < len(w.failed); i++ {
		claimed = w.shells(w.failed[i].children)
	}
	idx.cur.clear()
	idx.failed = shrinkOrClearSlice(w.failed)
	return !claimed
}

// claimLiveLayers rebuilds every sealed layer from the live tree in the layer
// order of the last overlay pass. A conflict leaves that order untouched, so the
// rebuild that follows an outer recovery still visits every active overlay.
func (p *framePipeline) claimLiveLayers() error {
	idx := &p.handleIndex
	var orderBuf [maxActiveOverlays]NodeID
	order := append(orderBuf[:0], idx.layers...)
	idx.openFrame()
	idx.resetLayers()
	if err := p.claimLayersInOrder(order); err != nil {
		idx.layers = append(idx.layers[:0], order...)
		return err
	}
	return nil
}

func (p *framePipeline) claimLayersInOrder(order []NodeID) error {
	if _, err := p.claimLayer(0); err != nil {
		return err
	}
	for _, id := range order {
		if ov := p.tree.arena.resolve(id).overlayCold(); ov == nil || ov.state != overlayActive {
			continue
		}
		if _, err := p.claimLayer(id); err != nil {
			return err
		}
	}
	return nil
}

// absorbPaintFallback merges a fallback mounted by Phase 4a into the sealed
// layers. It reports false when a handle already has a live owner, in which
// case the caller restarts and the layer walk decides which claimant loses.
// Fallbacks that failed earlier in the same cascade never reach a layer walk, so
// every sealed GlobalKey owner is restored here.
func (p *framePipeline) absorbPaintFallback(boundary *RenderNode) bool {
	idx := &p.handleIndex
	if !idx.mainSealed {
		return p.claimLiveLayers() == nil
	}
	w := layerWalk{p: p, idx: idx, visit: layerVisitClaim, layerID: enclosingOverlayID(boundary)}
	if !w.layer(nil, boundary.children) {
		idx.cur.clear()
		return false
	}
	idx.publish(p.tree)
	restoreKeyOwners(p.tree, idx.sealed.globalKeys)
	return true
}

// commitLiveHandles rebuilds the index and commits it outside a frame
// transaction.
func (p *framePipeline) commitLiveHandles() error {
	t, idx := p.tree, &p.handleIndex
	oldRefs, oldScroll := t.refs, t.scrollControllers
	if err := p.claimLiveLayers(); err != nil {
		t.pruneDeadRefs()
		t.pruneDeadTextFieldHosts()
		t.pruneDeadScrollControllers()
		idx.closeFrame()
		return err
	}
	t.commitRefs(idx.sealed.refs)
	t.commitTextFieldHosts(idx.sealed.text)
	t.commitScrollControllers(idx.sealed.scroll)
	idx.sealed.refs, idx.sealed.scroll = nil, nil
	idx.closeFrame()
	if oldRefs != nil {
		idx.cur.refs = shrinkOrClearMap(oldRefs)
	}
	if oldScroll != nil {
		idx.cur.scroll = shrinkOrClearMap(oldScroll)
	}
	return nil
}

// seedRecovery records the handles that outrank bn's fallback: every layer
// before bn's own and the healthy shell of its own layer. Rows and sibling
// fallbacks of the same layer are ranked by the layer walk instead.
func (p *framePipeline) seedRecovery(st *phase1State, bn *RenderNode) {
	layerID := enclosingOverlayID(bn)
	w := layerWalk{p: p, visit: layerVisitSeed, seeds: st}
	if layerID.Valid() {
		w.layer(nil, w.roots(0))
		for _, id := range p.handleIndex.layers {
			if id == layerID {
				break
			}
			w.layer(nil, w.roots(id))
		}
	}
	w.shells(w.roots(layerID))
}

// seedSealed copies the sealed layers into a Phase 1 seed.
func (idx *frameHandleIndex) seedSealed(t *treeStore, st *phase1State) {
	stageLiveHandles(t, &st.seenGlobalKeys, idx.sealed.globalKeys, (*RenderNode).globalKey)
	stageLiveHandles(t, &st.seenRefs, idx.sealed.refs, nodeRef)
	stageLiveHandles(t, &st.seenOverflowStates, idx.sealed.overflow, nodeOverflowState)
	stageLiveHandles(t, &st.seenTextStates, idx.sealed.text, nodeTextFieldState)
	stageLiveHandles(t, &st.seenScrollControllers, idx.sealed.scroll, nodeScrollController)
}

func (p *framePipeline) frameRefNode(r *Ref) *RenderNode {
	if r == nil || p.tree == nil {
		return nil
	}
	idx := &p.handleIndex
	if !idx.open {
		return liveHandleOwner(p.tree, p.tree.refs, r, nodeRef)
	}
	if n := liveHandleOwner(p.tree, idx.cur.refs, r, nodeRef); n != nil {
		return n
	}
	return liveHandleOwner(p.tree, idx.sealed.refs, r, nodeRef)
}

func (p *framePipeline) frameRefID(r *Ref) NodeID {
	if n := p.frameRefNode(r); n != nil {
		return n.id
	}
	return 0
}

func (p *framePipeline) frameScrollNode(c *ScrollController) *RenderNode {
	if c == nil || p.tree == nil {
		return nil
	}
	idx := &p.handleIndex
	if !idx.open {
		return liveHandleOwner(p.tree, p.tree.scrollControllers, c, nodeScrollController)
	}
	if n := liveHandleOwner(p.tree, idx.cur.scroll, c, nodeScrollController); n != nil {
		return n
	}
	return liveHandleOwner(p.tree, idx.sealed.scroll, c, nodeScrollController)
}

// frameRefNodeWithin resolves r inside container. An open index has not claimed
// the rows of a container that is about to execute, so they are walked directly.
func (p *framePipeline) frameRefNodeWithin(container *RenderNode, r *Ref) *RenderNode {
	if r == nil || !p.handleIndex.open {
		return p.frameRefNode(r)
	}
	w := layerWalk{p: p, visit: layerVisitFindRef, wantRef: r}
	w.layer(nil, container.children)
	return w.found
}

// overlayDepHint returns the not yet processed overlay that hosted r in the
// committed frame. It only orders overlays and never resolves the handle.
func (p *framePipeline) overlayDepHint(r *Ref, s *overlayScratch) *RenderNode {
	n := p.tree.arena.resolve(p.tree.refs[r])
	if n == nil {
		return nil
	}
	host := enclosingOverlay(n)
	if host == nil {
		return nil
	}
	if _, processed := s.ovProcessed[host.id]; processed {
		return nil
	}
	return host
}

// verifyCommittedAlias asserts that the committed tables equal an index rebuilt
// from the live tree, so a missed openFrame cannot survive verification.
func (p *framePipeline) verifyCommittedAlias() error {
	t := p.tree
	if p.handleIndex.open {
		return mismatchf("handle index still open after commit")
	}
	var live frameHandleIndex
	w := layerWalk{p: p, idx: &live, visit: layerVisitClaim}
	claimed := w.layer(nil, w.roots(0))
	for _, id := range t.overlays {
		claimed = claimed && w.layer(nil, w.roots(id))
	}
	if !claimed {
		return mismatchf("committed tree has a live handle conflict at node %d: %v", w.dupNode.id, w.dupErr)
	}
	committedKeys := make(map[GlobalKey]NodeID, len(live.cur.globalKeys))
	for gk, id := range live.cur.globalKeys {
		if committed, ok := t.globalKeys[scopedGlobalKey{hostID: nodeDeferredHostID(t.arena.resolve(id)), key: gk}]; ok {
			committedKeys[gk] = committed
		}
	}
	if len(t.globalKeys) != len(live.cur.globalKeys) || !maps.Equal(committedKeys, live.cur.globalKeys) {
		return mismatchf("committed globalKeys %v differ from live tree %v", t.globalKeys, live.cur.globalKeys)
	}
	if !maps.Equal(t.refs, live.cur.refs) {
		return mismatchf("committed refs %v differ from live tree %v", t.refs, live.cur.refs)
	}
	if !t.textFieldHostsEqual(live.cur.text) {
		return mismatchf("committed textFieldHosts %v differ from live tree %v", t.textFieldHosts, live.cur.text)
	}
	if !maps.Equal(t.scrollControllers, live.cur.scroll) {
		return mismatchf("committed scrollControllers %v differ from live tree %v", t.scrollControllers, live.cur.scroll)
	}
	if !p.producingFrame && !maps.Equal(t.overflowStates, live.cur.overflow) {
		return mismatchf("committed overflowStates %v differ from live tree %v", t.overflowStates, live.cur.overflow)
	}
	return nil
}
