package core

import "maps"

// markHandleOwnershipChanged records that node mount/unmount/replacement or
// 5-handle ownership may have changed during this frame, scheduling the single
// final live-tree uniqueness scan before summary/paint.
func markHandleOwnershipChanged(st *presentRestartState) {
	if st != nil {
		st.deferredHandleAuditNeeded = true
	}
}

func nodeHasAnyHandle(n *RenderNode) bool {
	if n == nil || n.flags&flagDead != 0 {
		return false
	}
	return n.globalKey().Valid() ||
		nodeRef(n) != nil ||
		nodeOverflowState(n) != nil ||
		nodeTextFieldState(n) != nil ||
		nodeScrollController(n) != nil
}

func subtreeHasAnyHandle(roots []*RenderNode) bool {
	for _, r := range roots {
		if r == nil || r.flags&flagDead != 0 {
			continue
		}
		if nodeHasAnyHandle(r) {
			return true
		}
		if !r.isOverlayHost() && subtreeHasAnyHandle(r.children) {
			return true
		}
	}
	return false
}

// --- Single Final Live-Tree Handle Uniqueness Scan ---

func (p *framePipeline) validateFinalLiveTreeUniqueHandles(st *presentRestartState) bool {
	if p == nil || p.tree == nil || st == nil || !st.deferredHandleAuditNeeded {
		return false
	}
	return p.runHandleUniquenessAudit(st, nil, 0, true)
}

// validateMainDomainUniqueHandles arbitrates conflicts inside the Main domain
// before Phase 3c runs overlays (stopping at Overlay hosts, seeding with
// seedMainDomainLive, and preserving st.deferredHandleAuditNeeded for the
// end-of-frame full-tree scan).
func (p *framePipeline) validateMainDomainUniqueHandles(st *presentRestartState) bool {
	if p == nil || p.tree == nil || st == nil {
		return false
	}
	return p.runHandleUniquenessAudit(st, nil, 0, false)
}

// validateOverlayPrefixUniqueHandles arbitrates conflicts up through curOvID
// (Main + s.placedOrder + curOvID) immediately after an overlay layer detects a
// publish conflict, preventing polluted scratch maps from reaching downstream
// overlays while never peeking at unprocessed overlays.
func (p *framePipeline) validateOverlayPrefixUniqueHandles(st *presentRestartState, s *overlayScratch, curOvID NodeID) bool {
	if p == nil || p.tree == nil || st == nil || s == nil || !curOvID.Valid() {
		return false
	}
	return p.runHandleUniquenessAudit(st, s, curOvID, false)
}

func (p *framePipeline) runHandleUniquenessAudit(st *presentRestartState, s *overlayScratch, curOvID NodeID, fullTree bool) bool {
	root := p.tree.rootNode()
	if root == nil || root.flags&flagDead != 0 {
		if fullTree {
			st.deferredHandleAuditNeeded = false
		}
		return false
	}
	sc := &p.postLayoutScratch
	sc.clearAuditMaps()
	defer sc.clearAuditMaps()

	if len(st.tombstoneGKs) > 0 {
		if sc.auditGKs == nil {
			sc.auditGKs = make(map[GlobalKey]NodeID, len(st.tombstoneGKs))
		}
		for gk := range st.tombstoneGKs {
			sc.auditGKs[gk] = 0
		}
	}

	dupNode, dupErr := p.scanLiveTreeHandlesOrder(root, sc, s, curOvID, fullTree)
	if dupErr == nil {
		if fullTree {
			st.deferredHandleAuditNeeded = false
		}
		return false
	}
	var start *RenderNode
	if dupNode != nil {
		start = dupNode.parentPtr
	}
	// Capture enclosingVS and visited auditGKs BEFORE the first unmount so
	// multi-level ErrorBoundary cascades record tombstones for every level's
	// visited GlobalKeys prior to unloading bn.children.
	enclosingVS := enclosingVirtualScrollInDomain(dupNode)
	visitedGKs := maps.Clone(sc.auditGKs)
	sc.clearAuditMaps()
	seedMode := seedAllLiveTree
	var cascadeScratch *overlayScratch
	var prefixHost *RenderNode
	if !fullTree {
		if curOvID.Valid() && s != nil {
			seedMode = seedOverlayLayerPrefix
			cascadeScratch = s
			prefixHost = p.tree.arena.resolve(curOvID)
		} else {
			seedMode = seedMainDomainLive
		}
	}
	onBeforeRecover := func(bn *RenderNode) {
		recordVisitedAuditBoundaryTombstones(bn, enclosingVS, visitedGKs, st, s, curOvID, fullTree)
	}
	p.recoverBoundaryCascadeTxWithHook(start, dupErr, st.baseTheme, st.baseDir, seedMode, cascadeScratch, st, nil, prefixHost, onBeforeRecover)
	return true
}

// canEnterOverlayInAuditDomain is the single source of truth determining whether
// an overlay host's content belongs to the current handle-audit visibility domain.
func canEnterOverlayInAuditDomain(n *RenderNode, s *overlayScratch, curOvID NodeID, fullTree bool) bool {
	if fullTree {
		ov := n.overlayCold()
		return ov != nil && ov.state == overlayActive
	}
	if !curOvID.Valid() {
		return false
	}
	if n.id == curOvID {
		return true
	}
	if s == nil {
		return false
	}
	_, ready := s.placedReady[n.id]
	return ready
}

// scanLiveTreeHandlesOrder scans the live tree in exact materialization order
// matching Cold Oracle:
//  1. Main non-deferred shell -> Main VirtualScroll DFS (each VS scans all of
//     its own direct row shells before descending into nested VS hosts).
//  2. When fullTree is true, active overlays in tree.overlays order; when
//     curOvID is valid, ready s.placedOrder overlays followed by curOvID.
func (p *framePipeline) scanLiveTreeHandlesOrder(root *RenderNode, sc *postLayoutScratch, s *overlayScratch, curOvID NodeID, fullTree bool) (*RenderNode, error) {
	if dupNode, err := p.scanLayerNonDeferredShell(root, sc); err != nil {
		return dupNode, err
	}
	if dupNode, err := p.scanLayerVirtualScrollDFS(root, sc); err != nil {
		return dupNode, err
	}
	if fullTree {
		return p.scanOverlayListHandles(p.tree.overlays, sc, true, nil, 0)
	}
	if !curOvID.Valid() || s == nil {
		return nil, nil
	}
	if dupNode, err := p.scanOverlayListHandles(s.placedOrder, sc, false, s.placedReady, curOvID); err != nil {
		return dupNode, err
	}
	if ovNode := p.tree.arena.resolve(curOvID); ovNode != nil && ovNode.flags&flagDead == 0 {
		return p.scanOverlayLayerHandles(ovNode, sc)
	}
	return nil, nil
}

func (p *framePipeline) scanOverlayListHandles(ids []NodeID, sc *postLayoutScratch, requireActive bool, readySet map[NodeID]struct{}, skipID NodeID) (*RenderNode, error) {
	for _, ovID := range ids {
		if skipID.Valid() && ovID == skipID {
			continue
		}
		if readySet != nil {
			if _, ready := readySet[ovID]; !ready {
				continue
			}
		}
		ovNode := p.tree.arena.resolve(ovID)
		if ovNode == nil || ovNode.flags&flagDead != 0 {
			continue
		}
		if requireActive {
			if ov := ovNode.overlayCold(); ov == nil || ov.state != overlayActive {
				continue
			}
		}
		if dupNode, err := p.scanOverlayLayerHandles(ovNode, sc); err != nil {
			return dupNode, err
		}
	}
	return nil, nil
}

func (p *framePipeline) scanOverlayLayerHandles(ovNode *RenderNode, sc *postLayoutScratch) (*RenderNode, error) {
	children := overlayContentChildren(ovNode)
	for _, ch := range children {
		if dupNode, err := p.scanLayerNonDeferredShell(ch, sc); err != nil {
			return dupNode, err
		}
	}
	for _, ch := range children {
		if dupNode, err := p.scanLayerVirtualScrollDFS(ch, sc); err != nil {
			return dupNode, err
		}
	}
	return nil, nil
}

func (p *framePipeline) scanLayerNonDeferredShell(n *RenderNode, sc *postLayoutScratch) (*RenderNode, error) {
	if n == nil || n.flags&flagDead != 0 {
		return nil, nil
	}
	if err := p.auditSingleNodeHandles(n, sc); err != nil {
		return n, err
	}
	if n.isDeferredReconcileHost() {
		return nil, nil
	}
	for _, ch := range n.children {
		if dupNode, err := p.scanLayerNonDeferredShell(ch, sc); err != nil {
			return dupNode, err
		}
	}
	return nil, nil
}

func (p *framePipeline) scanLayerVirtualScrollDFS(n *RenderNode, sc *postLayoutScratch) (*RenderNode, error) {
	if n == nil || n.flags&flagDead != 0 || n.isOverlayHost() {
		return nil, nil
	}
	if n.kind == kindVirtualScroll {
		for _, ch := range n.children {
			if dupNode, err := p.scanLayerNonDeferredShell(ch, sc); err != nil {
				return dupNode, err
			}
		}
		for _, ch := range n.children {
			if dupNode, err := p.scanLayerVirtualScrollDFS(ch, sc); err != nil {
				return dupNode, err
			}
		}
		return nil, nil
	}
	for _, ch := range n.children {
		if dupNode, err := p.scanLayerVirtualScrollDFS(ch, sc); err != nil {
			return dupNode, err
		}
	}
	return nil, nil
}

func recordVisitedAuditBoundaryTombstones(
	bn, enclosingVS *RenderNode,
	visitedGKs map[GlobalKey]NodeID,
	st *presentRestartState,
	s *overlayScratch,
	curOvID NodeID,
	fullTree bool,
) {
	if bn == nil || st == nil {
		return
	}
	escapeWholeVS := enclosingVS != nil && bn != enclosingVS && !isDescendantOrSelf(bn, enclosingVS)
	if len(visitedGKs) == 0 && !escapeWholeVS {
		return
	}
	var walk func(n, expectedParent *RenderNode, insideEscapedVS bool)
	walk = func(n, expectedParent *RenderNode, insideEscapedVS bool) {
		if n == nil || n.flags&flagDead != 0 || n.parentPtr != expectedParent {
			return
		}
		if gk := n.globalKey(); gk.Valid() {
			owner, visited := visitedGKs[gk]
			if owner == n.id || (insideEscapedVS && !visited) {
				st.recordTombstone(gk)
			}
		}
		if n.isOverlayHost() && !canEnterOverlayInAuditDomain(n, s, curOvID, fullTree) {
			return
		}
		nextInside := insideEscapedVS || (escapeWholeVS && n == enclosingVS)
		for _, ch := range n.children {
			walk(ch, n, nextInside)
		}
	}
	for _, ch := range bn.children {
		walk(ch, bn, false)
	}
}

func (p *framePipeline) auditSingleNodeHandles(n *RenderNode, sc *postLayoutScratch) error {
	t := p.tree
	if gk := n.globalKey(); gk.Valid() {
		if prevID, dup := sc.auditGKs[gk]; dup && prevID != n.id {
			return errDuplicateGlobalKey
		}
		if sc.auditGKs == nil {
			sc.auditGKs = make(map[GlobalKey]NodeID, 8)
		}
		sc.auditGKs[gk] = n.id
	}
	if ref := nodeRef(n); ref != nil {
		if prevID, dup := sc.auditRefs[ref]; dup && prevID != n.id {
			return errDuplicateRef
		}
		if t.refOwnerConflict(ref) {
			return errDuplicateRef
		}
		if sc.auditRefs == nil {
			sc.auditRefs = make(map[*Ref]NodeID, 8)
		}
		sc.auditRefs[ref] = n.id
	}
	if os := nodeOverflowState(n); os != nil {
		checkOwnerMatch(os.ownerApp, t.app, "OverflowRow")
		if prevID, dup := sc.auditOverflowStates[os]; dup && prevID != n.id {
			return errDuplicateOverflowState
		}
		if t.overflowStateOwnerConflict(os) {
			return errDuplicateOverflowState
		}
		if sc.auditOverflowStates == nil {
			sc.auditOverflowStates = make(map[*OverflowState]NodeID, 4)
		}
		sc.auditOverflowStates[os] = n.id
	}
	if ts := nodeTextFieldState(n); ts != nil {
		if prevID, dup := sc.auditTextStates[ts]; dup && prevID != n.id {
			return errDupTextFieldState
		}
		if t.textFieldStateOwnerConflict(ts) {
			return errDupTextFieldState
		}
		if sc.auditTextStates == nil {
			sc.auditTextStates = make(map[*TextFieldState]NodeID, 4)
		}
		sc.auditTextStates[ts] = n.id
	}
	if ctrl := nodeScrollController(n); ctrl != nil {
		if prevID, dup := sc.auditScrollCtrls[ctrl]; dup && prevID != n.id {
			return errDuplicateScrollController
		}
		if t.scrollControllerOwnerConflict(ctrl) {
			return errDuplicateScrollController
		}
		if sc.auditScrollCtrls == nil {
			sc.auditScrollCtrls = make(map[*ScrollController]NodeID, 4)
		}
		sc.auditScrollCtrls[ctrl] = n.id
	}
	return nil
}

// --- Read/Write-Separated Overlay Scratch Map Primitives ---

// publishLiveSubtreeToOverlayMaps publishes handles of live non-deferred shell
// nodes whose hosting domain is ownerOverlayID into overlay scratch maps without
// overwriting tombstones or existing different live winners, stopping at deferred
// hosts (Overlay/VirtualScroll) after publishing the host node's own handles.
func publishLiveSubtreeToOverlayMaps(t *treeStore, s *overlayScratch, ownerOverlayID NodeID, roots []*RenderNode) bool {
	if t == nil || s == nil || len(roots) == 0 {
		return false
	}
	conflict := false
	var walk func(n *RenderNode)
	walk = func(n *RenderNode) {
		if n == nil || n.flags&flagDead != 0 || nodeDomainOverlayID(n) != ownerOverlayID {
			return
		}
		if publishSingleNodeToOverlayMaps(t, s, ownerOverlayID, n) {
			conflict = true
		}
		if n.isDeferredReconcileHost() {
			return
		}
		for _, ch := range n.children {
			walk(ch)
		}
	}
	for _, r := range roots {
		walk(r)
	}
	return conflict
}

// publishOverlayLayerFullToMaps publishes all live handles inside an overlay
// layer (non-deferred shell + surviving VirtualScroll rows, stopping at nested
// Overlay hosts after publishing the host node's own handles) once the overlay
// layer has finished post-layout.
func publishOverlayLayerFullToMaps(t *treeStore, s *overlayScratch, ownerOverlayID NodeID, roots []*RenderNode) bool {
	if t == nil || s == nil || len(roots) == 0 {
		return false
	}
	conflict := false
	var walk func(n *RenderNode)
	walk = func(n *RenderNode) {
		if n == nil || n.flags&flagDead != 0 || nodeDomainOverlayID(n) != ownerOverlayID {
			return
		}
		if publishSingleNodeToOverlayMaps(t, s, ownerOverlayID, n) {
			conflict = true
		}
		if n.isOverlayHost() {
			return
		}
		for _, ch := range n.children {
			walk(ch)
		}
	}
	for _, r := range roots {
		walk(r)
	}
	return conflict
}

// publishLiveVirtualRowsInOverlayDFS publishes committed VirtualScroll rows in
// a clean/pruned Overlay subtree in exact single-container DFS order so Hot
// clean prefixes match Cold full-rebuild s.frame* prefixes identically.
func publishLiveVirtualRowsInOverlayDFS(t *treeStore, s *overlayScratch, ownerOverlayID NodeID, n *RenderNode) bool {
	if t == nil || s == nil || n == nil || n.flags&flagDead != 0 || n.isOverlayHost() || nodeDomainOverlayID(n) != ownerOverlayID {
		return false
	}
	conflict := false
	if n.kind == kindVirtualScroll {
		if publishLiveSubtreeToOverlayMaps(t, s, ownerOverlayID, n.children) {
			conflict = true
		}
		for _, ch := range n.children {
			if publishLiveVirtualRowsInOverlayDFS(t, s, ownerOverlayID, ch) {
				conflict = true
			}
		}
		return conflict
	}
	for _, ch := range n.children {
		if publishLiveVirtualRowsInOverlayDFS(t, s, ownerOverlayID, ch) {
			conflict = true
		}
	}
	return conflict
}

func canWriteOverlayHandle(t *treeStore, prev NodeID, exists bool, curID NodeID, keepZero bool) (write bool, conflict bool) {
	if !exists {
		return true, false
	}
	if keepZero && !prev.Valid() {
		return false, true
	}
	if prev == curID {
		return true, false
	}
	if prevNode := t.arena.resolve(prev); prevNode != nil && prevNode.flags&flagDead == 0 {
		return false, true
	}
	return true, false
}

func publishSingleNodeToOverlayMaps(t *treeStore, s *overlayScratch, ownerOverlayID NodeID, n *RenderNode) bool {
	inOverlay := ownerOverlayID.Valid()
	conflict := false
	if gk := n.globalKey(); gk.Valid() {
		prev, exists := s.frameGKs[gk]
		write, c := canWriteOverlayHandle(t, prev, exists, n.id, true)
		if c {
			conflict = true
		}
		if write {
			s.frameGKs[gk] = n.id
		}
	}
	if r := nodeRef(n); r != nil {
		prev, exists := s.frameRefs[r]
		write, c := canWriteOverlayHandle(t, prev, exists, n.id, false)
		if c || t.refOwnerConflict(r) {
			conflict = true
			write = false
		}
		if write {
			s.frameRefs[r] = n.id
			if inOverlay {
				s.ovPendingRefs[r] = n.id
			}
		}
	}
	if os := nodeOverflowState(n); os != nil {
		prev, exists := s.frameOverflowStates[os]
		write, c := canWriteOverlayHandle(t, prev, exists, n.id, false)
		if c || t.overflowStateOwnerConflict(os) {
			conflict = true
			write = false
		}
		if write {
			s.frameOverflowStates[os] = n.id
		}
	}
	if ts := nodeTextFieldState(n); ts != nil {
		prev, exists := s.seenTextStates[ts]
		write, c := canWriteOverlayHandle(t, prev, exists, n.id, false)
		if c || t.textFieldStateOwnerConflict(ts) {
			conflict = true
			write = false
		}
		if write {
			s.seenTextStates[ts] = n.id
		}
	}
	if c := nodeScrollController(n); c != nil {
		prev, exists := s.frameScrollControllers[c]
		write, dup := canWriteOverlayHandle(t, prev, exists, n.id, false)
		if dup || t.scrollControllerOwnerConflict(c) {
			conflict = true
			write = false
		}
		if write {
			s.frameScrollControllers[c] = n.id
			if inOverlay {
				s.ovPendingScrollControllers[c] = n.id
			}
		}
	}
	return conflict
}

// purgeDeadOrUnmountedFromOverlayMaps deletes entries from overlay scratch maps
// solely when their current stored target ID belongs to actuallyUnmounted or
// resolves to nil/dead. Valid mappings already transferred to another live
// Overlay (e.g. r -> N_B) and GlobalKey tombstones (NodeID(0)) are preserved.
func purgeDeadOrUnmountedFromOverlayMaps(t *treeStore, s *overlayScratch, actuallyUnmounted []*RenderNode) {
	if t == nil || s == nil {
		return
	}
	var unmountedSet map[NodeID]struct{}
	if len(actuallyUnmounted) > 0 {
		unmountedSet = make(map[NodeID]struct{}, len(actuallyUnmounted))
		for _, u := range actuallyUnmounted {
			if u != nil && u.id.Valid() {
				unmountedSet[u.id] = struct{}{}
			}
		}
	}
	purgeOverlayHandleMap(t, s.frameGKs, unmountedSet, true)
	purgeOverlayHandleMap(t, s.frameRefs, unmountedSet, false)
	purgeOverlayHandleMap(t, s.ovPendingRefs, unmountedSet, false)
	purgeOverlayHandleMap(t, s.frameOverflowStates, unmountedSet, false)
	purgeOverlayHandleMap(t, s.seenTextStates, unmountedSet, false)
	purgeOverlayHandleMap(t, s.frameScrollControllers, unmountedSet, false)
	purgeOverlayHandleMap(t, s.ovPendingScrollControllers, unmountedSet, false)
	purgeOverlayIDSet(t, s.placedReady, unmountedSet)
	purgeOverlayIDSet(t, s.ovProcessed, unmountedSet)
	purgeOverlayIDSet(t, s.cleanVerified, unmountedSet)
}

func shouldPurgeOverlayMapID(t *treeStore, id NodeID, unmounted map[NodeID]struct{}) bool {
	if !id.Valid() {
		return true
	}
	if unmounted != nil {
		if _, ok := unmounted[id]; ok {
			return true
		}
	}
	n := t.arena.resolve(id)
	return n == nil || n.flags&flagDead != 0
}

func purgeOverlayHandleMap[K comparable](t *treeStore, m map[K]NodeID, unmounted map[NodeID]struct{}, keepZero bool) {
	for k, id := range m {
		if keepZero && !id.Valid() {
			continue
		}
		if shouldPurgeOverlayMapID(t, id, unmounted) {
			delete(m, k)
		}
	}
}

func purgeOverlayIDSet(t *treeStore, m map[NodeID]struct{}, unmounted map[NodeID]struct{}) {
	for id := range m {
		if shouldPurgeOverlayMapID(t, id, unmounted) {
			delete(m, id)
		}
	}
}

func collectLiveSubtreeNodes(roots []*RenderNode) []*RenderNode {
	if len(roots) == 0 {
		return nil
	}
	var out []*RenderNode
	var walk func(n *RenderNode)
	walk = func(n *RenderNode) {
		if n == nil || n.flags&flagDead != 0 {
			return
		}
		out = append(out, n)
		for _, ch := range n.children {
			walk(ch)
		}
	}
	for _, r := range roots {
		walk(r)
	}
	return out
}
