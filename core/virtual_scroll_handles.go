package core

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
// seedLayerLive, and preserving st.deferredHandleAuditNeeded for the
// end-of-frame full-tree scan).
func (p *framePipeline) validateMainDomainUniqueHandles(st *presentRestartState) bool {
	if p == nil || p.tree == nil || st == nil {
		return false
	}
	return p.runHandleUniquenessAudit(st, nil, 0, false)
}

// validateOverlayPrefixUniqueHandles arbitrates conflicts up through curOvID
// (Main + ready s.placedOrder + curOvID) immediately after an overlay layer
// detects a publish conflict, preventing polluted scratch maps from reaching
// downstream overlays while never peeking at unprocessed overlays.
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
	sc.clearAuditMaps()
	seedMode := seedAllLiveTree
	var cascadeScratch *overlayScratch
	if !fullTree {
		seedMode = seedLayerLive
		if curOvID.Valid() && s != nil {
			cascadeScratch = s
		}
	}
	p.recoverBoundaryCascadeTxWithMode(start, dupErr, st.baseTheme, st.baseDir, seedMode, cascadeScratch, st, nil)
	return true
}

func isFailedBoundary(n *RenderNode) bool {
	if n == nil || n.kind != kindErrorBoundary {
		return false
	}
	b := n.boundaryCold()
	return b != nil && b.failed
}

// scanLiveTreeHandlesOrder scans the live tree in canonical layer-end order
// (D4724 #2/#3): within each layer, healthy shells and healthy non-Overlay
// deferred host rows precede failed ErrorBoundary fallbacks.
func (p *framePipeline) scanLiveTreeHandlesOrder(root *RenderNode, sc *postLayoutScratch, s *overlayScratch, curOvID NodeID, fullTree bool) (*RenderNode, error) {
	mainRoots := [1]*RenderNode{root}
	if dupNode, err := p.scanLayerHandles(mainRoots[:], sc); err != nil {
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
		return p.scanLayerHandles(overlayContentChildren(ovNode), sc)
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
		if dupNode, err := p.scanLayerHandles(overlayContentChildren(ovNode), sc); err != nil {
			return dupNode, err
		}
	}
	return nil, nil
}

// scanLayerHandles arbitrates one layer in two phases: first all healthy
// non-deferred shells and healthy deferred-host (VirtualScroll) rows, deferring
// failed ErrorBoundaries into sc.auditFailed; then each failed boundary's
// fallback children in registration order.
func (p *framePipeline) scanLayerHandles(roots []*RenderNode, sc *postLayoutScratch) (*RenderNode, error) {
	failedStart := len(sc.auditFailed)
	defer func() {
		if failedStart < len(sc.auditFailed) {
			clear(sc.auditFailed[failedStart:])
			sc.auditFailed = sc.auditFailed[:failedStart]
		}
	}()
	if dupNode, err := p.scanLayerHealthyRoots(roots, sc); err != nil {
		return dupNode, err
	}
	for i := failedStart; i < len(sc.auditFailed); i++ {
		bn := sc.auditFailed[i]
		if bn == nil || bn.flags&flagDead != 0 {
			continue
		}
		if dupNode, err := p.scanLayerHealthyRoots(bn.children, sc); err != nil {
			return dupNode, err
		}
	}
	return nil, nil
}

func (p *framePipeline) scanLayerHealthyRoots(roots []*RenderNode, sc *postLayoutScratch) (*RenderNode, error) {
	for _, r := range roots {
		if dupNode, err := p.scanLayerNonDeferredShell(r, sc); err != nil {
			return dupNode, err
		}
	}
	for _, r := range roots {
		if dupNode, err := p.scanLayerDeferredHostsDFS(r, sc); err != nil {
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
	if isFailedBoundary(n) {
		sc.auditFailed = append(sc.auditFailed, n)
		return nil, nil
	}
	for _, ch := range n.children {
		if dupNode, err := p.scanLayerNonDeferredShell(ch, sc); err != nil {
			return dupNode, err
		}
	}
	return nil, nil
}

func (p *framePipeline) scanLayerDeferredHostsDFS(n *RenderNode, sc *postLayoutScratch) (*RenderNode, error) {
	if n == nil || n.flags&flagDead != 0 || n.isOverlayHost() || isFailedBoundary(n) {
		return nil, nil
	}
	if n.isDeferredReconcileHost() {
		for _, ch := range n.children {
			if dupNode, err := p.scanLayerNonDeferredShell(ch, sc); err != nil {
				return dupNode, err
			}
		}
		for _, ch := range n.children {
			if dupNode, err := p.scanLayerDeferredHostsDFS(ch, sc); err != nil {
				return dupNode, err
			}
		}
		return nil, nil
	}
	for _, ch := range n.children {
		if dupNode, err := p.scanLayerDeferredHostsDFS(ch, sc); err != nil {
			return dupNode, err
		}
	}
	return nil, nil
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

func isInsideFailedBoundaryInLayer(n *RenderNode) bool {
	if n == nil {
		return false
	}
	for cur := n.parentPtr; cur != nil && !cur.isOverlayHost(); cur = cur.parentPtr {
		if isFailedBoundary(cur) {
			return true
		}
	}
	return false
}

func isOverlayPublishNodeActive(n *RenderNode, ownerOverlayID NodeID) bool {
	return n != nil && n.flags&flagDead == 0 && nodeDomainOverlayID(n) == ownerOverlayID
}

func publishOverlaySubtreePhase(
	t *treeStore,
	s *overlayScratch,
	ownerOverlayID NodeID,
	n *RenderNode,
	stopAtDeferred bool,
	failed []*RenderNode,
	collectFailed bool,
) ([]*RenderNode, bool) {
	if !isOverlayPublishNodeActive(n, ownerOverlayID) {
		return failed, false
	}
	conflict := publishSingleNodeToOverlayMaps(t, s, ownerOverlayID, n)
	if isFailedBoundary(n) {
		if collectFailed {
			failed = append(failed, n)
		}
		return failed, conflict
	}
	if (stopAtDeferred && n.isDeferredReconcileHost()) || (!stopAtDeferred && n.isOverlayHost()) {
		return failed, conflict
	}
	for _, ch := range n.children {
		var c bool
		failed, c = publishOverlaySubtreePhase(t, s, ownerOverlayID, ch, stopAtDeferred, failed, collectFailed)
		if c {
			conflict = true
		}
	}
	return failed, conflict
}

// publishLiveSubtreeRootToOverlayMaps publishes handles of live healthy
// non-deferred shell nodes in root's subtree whose hosting domain is
// ownerOverlayID into overlay scratch maps without overwriting tombstones or
// existing live owners, stopping at deferred hosts (Overlay/VirtualScroll) and
// failed ErrorBoundaries after publishing the host/boundary node's own handles.
func publishLiveSubtreeRootToOverlayMaps(t *treeStore, s *overlayScratch, ownerOverlayID NodeID, root *RenderNode) {
	if t == nil || s == nil || root == nil {
		return
	}
	_, _ = publishOverlaySubtreePhase(t, s, ownerOverlayID, root, true, nil, false)
}

// publishLiveSubtreeToOverlayMaps publishes handles of live non-deferred shell
// nodes whose hosting domain is ownerOverlayID into overlay scratch maps.
// When VirtualScroll containers exist, only phase-1 healthy shells are published
// (deferring failed ErrorBoundary fallbacks to two-phase publishOverlayLayerFullToMaps
// so fallback handles cannot preempt healthy VirtualScroll rows during DFS);
// when no VirtualScroll exists, a two-phase healthy-then-fallback pass runs immediately.
func publishLiveSubtreeToOverlayMaps(t *treeStore, s *overlayScratch, ownerOverlayID NodeID, roots []*RenderNode) {
	if t == nil || s == nil || len(roots) == 0 {
		return
	}
	if t.virtualScrollCount > 0 {
		for _, r := range roots {
			if isInsideFailedBoundaryInLayer(r) {
				continue
			}
			_, _ = publishOverlaySubtreePhase(t, s, ownerOverlayID, r, true, nil, false)
		}
		return
	}
	var failedBuf [8]*RenderNode
	failed := failedBuf[:0]
	for _, r := range roots {
		failed, _ = publishOverlaySubtreePhase(t, s, ownerOverlayID, r, true, failed, true)
	}
	for i := 0; i < len(failed); i++ {
		for _, ch := range failed[i].children {
			failed, _ = publishOverlaySubtreePhase(t, s, ownerOverlayID, ch, true, failed, true)
		}
	}
}

// publishOverlayLayerFullToMaps publishes all live handles inside an overlay
// layer in two phases matching scanLayerHandles (D4724 #3): phase 1 publishes
// all healthy shells and VirtualScroll rows while deferring failed
// ErrorBoundaries; phase 2 publishes failed fallback subtrees in registration
// order, stopping at nested Overlay hosts.
func publishOverlayLayerFullToMaps(t *treeStore, s *overlayScratch, ownerOverlayID NodeID, roots []*RenderNode) bool {
	if t == nil || s == nil || len(roots) == 0 {
		return false
	}
	purgeDeadOrUnmountedFromOverlayMaps(t, s, nil)
	var failedBuf [8]*RenderNode
	failed := failedBuf[:0]
	conflict := false
	for _, r := range roots {
		var c bool
		failed, c = publishOverlaySubtreePhase(t, s, ownerOverlayID, r, false, failed, true)
		if c {
			conflict = true
		}
	}
	for i := 0; i < len(failed); i++ {
		for _, ch := range failed[i].children {
			var c bool
			failed, c = publishOverlaySubtreePhase(t, s, ownerOverlayID, ch, false, failed, true)
			if c {
				conflict = true
			}
		}
	}
	return conflict
}

func canWriteOverlayHandle[K comparable](
	t *treeStore,
	prev NodeID,
	exists bool,
	curNode *RenderNode,
	key K,
	ownerKey func(*RenderNode) K,
	keepZero bool,
) (write bool, conflict bool) {
	if !exists {
		return true, false
	}
	if keepZero && !prev.Valid() {
		return false, true
	}
	if prev == curNode.id {
		return true, false
	}
	prevNode := t.arena.resolve(prev)
	if prevNode == nil || prevNode.flags&flagDead != 0 || ownerKey(prevNode) != key {
		return true, false
	}
	if nodeDomainOverlayID(prevNode) == nodeDomainOverlayID(curNode) &&
		isInsideFailedBoundaryInLayer(prevNode) &&
		!isInsideFailedBoundaryInLayer(curNode) {
		return true, true
	}
	return false, true
}

func publishSingleNodeToOverlayMaps(t *treeStore, s *overlayScratch, ownerOverlayID NodeID, n *RenderNode) bool {
	inOverlay := ownerOverlayID.Valid()
	conflict := false
	if gk := n.globalKey(); gk.Valid() {
		prev, exists := s.frameGKs[gk]
		write, c := canWriteOverlayHandle(t, prev, exists, n, gk, (*RenderNode).globalKey, true)
		if c {
			conflict = true
		}
		if write {
			s.frameGKs[gk] = n.id
		}
	}
	if r := nodeRef(n); r != nil {
		prev, exists := s.frameRefs[r]
		write, c := canWriteOverlayHandle(t, prev, exists, n, r, nodeRef, false)
		if c {
			conflict = true
		}
		if t.refOwnerConflict(r) {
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
		write, c := canWriteOverlayHandle(t, prev, exists, n, os, nodeOverflowState, false)
		if c {
			conflict = true
		}
		if t.overflowStateOwnerConflict(os) {
			conflict = true
			write = false
		}
		if write {
			s.frameOverflowStates[os] = n.id
		}
	}
	if ts := nodeTextFieldState(n); ts != nil {
		prev, exists := s.seenTextStates[ts]
		write, c := canWriteOverlayHandle(t, prev, exists, n, ts, nodeTextFieldState, false)
		if c {
			conflict = true
		}
		if t.textFieldStateOwnerConflict(ts) {
			conflict = true
			write = false
		}
		if write {
			s.seenTextStates[ts] = n.id
		}
	}
	if c := nodeScrollController(n); c != nil {
		prev, exists := s.frameScrollControllers[c]
		write, dup := canWriteOverlayHandle(t, prev, exists, n, c, nodeScrollController, false)
		if dup {
			conflict = true
		}
		if t.scrollControllerOwnerConflict(c) {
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
// when their current stored target ID belongs to actuallyUnmounted, resolves to
// nil/dead, or (for handle maps) points to a live node that no longer owns that
// handle. Valid live owners and GlobalKey tombstones (NodeID(0)) are preserved.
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
	purgeOverlayHandleMap(t, s.frameGKs, unmountedSet, (*RenderNode).globalKey, true)
	purgeOverlayHandleMap(t, s.frameRefs, unmountedSet, nodeRef, false)
	purgeOverlayHandleMap(t, s.ovPendingRefs, unmountedSet, nodeRef, false)
	purgeOverlayHandleMap(t, s.frameOverflowStates, unmountedSet, nodeOverflowState, false)
	purgeOverlayHandleMap(t, s.seenTextStates, unmountedSet, nodeTextFieldState, false)
	purgeOverlayHandleMap(t, s.frameScrollControllers, unmountedSet, nodeScrollController, false)
	purgeOverlayHandleMap(t, s.ovPendingScrollControllers, unmountedSet, nodeScrollController, false)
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

func shouldPurgeOverlayHandleEntry[K comparable](
	t *treeStore,
	id NodeID,
	unmounted map[NodeID]struct{},
	key K,
	ownerKey func(*RenderNode) K,
) bool {
	if shouldPurgeOverlayMapID(t, id, unmounted) {
		return true
	}
	return ownerKey(t.arena.resolve(id)) != key
}

func purgeOverlayHandleMap[K comparable](
	t *treeStore,
	m map[K]NodeID,
	unmounted map[NodeID]struct{},
	ownerKey func(*RenderNode) K,
	keepZero bool,
) {
	for k, id := range m {
		if keepZero && !id.Valid() {
			continue
		}
		if shouldPurgeOverlayHandleEntry(t, id, unmounted, k, ownerKey) {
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
