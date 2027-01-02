package core

import (
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strconv"
	"unicode/utf8"
)

var (
	errInvalidControlledTextMode = errors.New("core: invalid controlled text mode")
	errDuplicateGlobalKey        = errors.New("core: duplicate GlobalKey within the same frame")
	errDuplicateRef              = errors.New("core: duplicate Ref within active UI trees")
	errDuplicateOverflowState    = errors.New("core: duplicate OverflowState within active UI trees")
)

type stagedBoundaryError struct {
	nodeID NodeID
	fn     func(error)
	err    error
}

type phase1State struct {
	tree                  *treeStore
	baseCx                *Cx
	oracle                *frameOracleRun
	onBoundaryError       func(fn func(error), err error)
	pendingBoundaryErrors []stagedBoundaryError
	claimedOrder          []*RenderNode
	activeNodes           map[NodeID]struct{}
	seenGlobalKeys        map[GlobalKey]NodeID
	seenRefs              map[*Ref]NodeID
	seenOverflowStates    map[*OverflowState]NodeID
	seenTextStates        map[*TextFieldState]NodeID
	seenScrollControllers map[*ScrollController]NodeID
	purgedRefHosts        map[*Ref]NodeID
	purgedNodeHosts       map[NodeID]NodeID
	detachedRoots         []*RenderNode
	pendingMount          []*RenderNode
	pendingUnmount        []*RenderNode
	cascadeDepth          uint8
	// scopeRoot limits a boundary recovery to its own subtree: a fallback never
	// migrates a GlobalKey node that lives elsewhere (D4727).
	scopeRoot *RenderNode
}

func newPhase1State(t *treeStore) *phase1State {
	return &phase1State{
		tree:           t,
		activeNodes:    make(map[NodeID]struct{}),
		seenGlobalKeys: make(map[GlobalKey]NodeID),
	}
}

func (st *phase1State) claimNode(n *RenderNode) {
	if n == nil {
		return
	}
	if _, exists := st.activeNodes[n.id]; exists {
		return
	}
	st.activeNodes[n.id] = struct{}{}
	st.claimedOrder = append(st.claimedOrder, n)
}

func (st *phase1State) allocNode(kind nodeKind) *RenderNode {
	n := st.tree.arena.alloc()
	n.kind = kind
	if kind == kindOverlay {
		st.tree.overlayHostIDs = append(st.tree.overlayHostIDs, n.id)
	}
	if kind == kindVirtualScroll {
		st.tree.virtualScrollIDs = append(st.tree.virtualScrollIDs, n.id)
	}
	if kind == kindEditableText {
		st.tree.editableNodeCount++
	}
	if kind == kindTextLink {
		st.tree.textLinkCount++
	}
	if kind == kindOverflowRow {
		st.tree.overflowRowIDs = append(st.tree.overflowRowIDs, n.id)
	}
	if kind == kindPinnedRow {
		st.tree.pinnedRowIDs = append(st.tree.pinnedRowIDs, n.id)
	}
	st.claimNode(n)
	return n
}

func (st *phase1State) checkGlobalKeyAvailable(gk GlobalKey, id NodeID) {
	if !gk.Valid() {
		return
	}
	if prevID, dup := st.seenGlobalKeys[gk]; dup && prevID != id {
		panic(errDuplicateGlobalKey)
	}
}

func (st *phase1State) recordSeenGlobalKey(gk GlobalKey, id NodeID) {
	if !gk.Valid() {
		return
	}
	if st.seenGlobalKeys == nil {
		st.seenGlobalKeys = make(map[GlobalKey]NodeID)
	}
	st.seenGlobalKeys[gk] = id
}

func (st *phase1State) recordGlobalKeyTombstone(gk GlobalKey) {
	if !gk.Valid() {
		return
	}
	if st.seenGlobalKeys == nil {
		st.seenGlobalKeys = make(map[GlobalKey]NodeID)
	}
	st.seenGlobalKeys[gk] = NodeID(0)
}

func (st *phase1State) removeSeenGlobalKeyIfMatch(gk GlobalKey, id NodeID) {
	if !gk.Valid() || !id.Valid() || st.seenGlobalKeys == nil {
		return
	}
	if st.seenGlobalKeys[gk] != id {
		return
	}
	delete(st.seenGlobalKeys, gk)
}

func (st *phase1State) checkOverflowStateAvailable(s *OverflowState, id NodeID) {
	if s == nil {
		return
	}
	checkOwnerMatch(s.ownerApp, st.tree.app, "OverflowRow")
	if prevID, dup := st.seenOverflowStates[s]; dup && prevID != id {
		panic(errDuplicateOverflowState)
	}
	if st.tree.overflowStateOwnerConflict(s) {
		panic(errDuplicateOverflowState)
	}
}

func (st *phase1State) recordSeenOverflowState(s *OverflowState, id NodeID) {
	if s == nil {
		return
	}
	if st.seenOverflowStates == nil {
		st.seenOverflowStates = make(map[*OverflowState]NodeID)
	}
	st.seenOverflowStates[s] = id
}

func (st *phase1State) removeSeenOverflowStateIfMatch(s *OverflowState, id NodeID) {
	if s == nil || !id.Valid() || st.seenOverflowStates == nil {
		return
	}
	if st.seenOverflowStates[s] != id {
		return
	}
	delete(st.seenOverflowStates, s)
}

func (st *phase1State) checkRefAvailable(r *Ref, id NodeID) {
	if r == nil {
		return
	}
	if prevID, dup := st.seenRefs[r]; dup && prevID != id {
		panic(errDuplicateRef)
	}
	if st.tree.refOwnerConflict(r) {
		panic(errDuplicateRef)
	}
}

func (st *phase1State) recordSeenRef(r *Ref, id NodeID) {
	if r == nil {
		return
	}
	if st.seenRefs == nil {
		st.seenRefs = make(map[*Ref]NodeID)
	}
	st.seenRefs[r] = id
}

func (st *phase1State) removeSeenRefIfMatch(r *Ref, id NodeID) {
	if r == nil || !id.Valid() || st.seenRefs == nil {
		return
	}
	if st.seenRefs[r] != id {
		return
	}
	delete(st.seenRefs, r)
}

func (st *phase1State) checkTextStateAvailable(s *TextFieldState, id NodeID) {
	if s == nil {
		return
	}
	if prevID, dup := st.seenTextStates[s]; dup && prevID != id {
		panic(errDupTextFieldState)
	}
	if st.tree.textFieldStateOwnerConflict(s) {
		panic(errDupTextFieldState)
	}
}

func (st *phase1State) recordSeenTextState(s *TextFieldState, id NodeID) {
	if s == nil {
		return
	}
	if st.seenTextStates == nil {
		st.seenTextStates = make(map[*TextFieldState]NodeID)
	}
	st.seenTextStates[s] = id
}

func (st *phase1State) removeSeenTextStateIfMatch(s *TextFieldState, id NodeID) {
	if s == nil || !id.Valid() || st.seenTextStates == nil {
		return
	}
	if st.seenTextStates[s] != id {
		return
	}
	delete(st.seenTextStates, s)
}

func (st *phase1State) claimExistingNode(n *RenderNode) {
	gk := n.globalKey()
	st.checkGlobalKeyAvailable(gk, n.id)
	ref := nodeRef(n)
	st.checkRefAvailable(ref, n.id)
	os := nodeOverflowState(n)
	st.checkOverflowStateAvailable(os, n.id)
	ts := nodeTextFieldState(n)
	st.checkTextStateAvailable(ts, n.id)
	ctrl := nodeScrollController(n)
	st.checkScrollControllerAvailable(ctrl, n.id)
	st.recordSeenGlobalKey(gk, n.id)
	st.recordSeenRef(ref, n.id)
	st.recordSeenOverflowState(os, n.id)
	st.recordSeenTextState(ts, n.id)
	st.recordSeenScrollController(ctrl, n.id)
	st.claimNode(n)
}

func (st *phase1State) queueSubtreeDetach(n *RenderNode) {
	if n == nil {
		return
	}
	st.detachedRoots = append(st.detachedRoots, n)
}

type envScopeSpec struct {
	keyID uint32
	val   any
	equal func(a, b any) bool
}

type selWrapMeta struct {
	outerExcluded bool
	innerScope    bool
}

type elemMeta struct {
	key                 string
	hasKey              bool
	globalKey           GlobalKey
	explicitID          string
	scopeIDs            []string
	theme               *Theme
	envScopes           []envScopeSpec
	pointerHandlers     []PointerHandler
	contextMenuHandlers []ContextMenuHandler
	keyDownHandlers     []KeyHandler
	wheelHandlers       []WheelHandler
	actionHandlers      []ActionHandler
	hasRoving           bool
	roving              RovingOptions
	ignorePointer       bool
	rovingActive        bool
	rovingExcluded      bool
	selWrap             selWrapMeta
	semantics           *semanticsSpec
}

type reconcileContext struct {
	cx                     *Cx
	parent                 *RenderNode
	candidates             []*RenderNode
	used                   []bool
	seenEach               map[eachSlotKey]struct{}
	slotIndex              int32
	childIndex             int
	flowPath               uint64
	flowDepth              int
	inEachRow              bool
	eachRowKey             string
	eachRowScopePos        int
	virtualRowKind         uint8
	virtualRowIdx          int
	virtualRowKey          string
	parentMigrated         bool
	parentPath             string
	nodePath               string
	siblingCounts          map[string]int
	prevInheritedTextColor Color
	prevPresentedTheme     *Theme
	meta                   elemMeta
}

func (rc reconcileContext) withFlowDepth() reconcileContext {
	if rc.flowDepth >= maxFlowDepth {
		panic(errMaxFlowDepthExceeded)
	}
	rc.flowDepth++
	return rc
}

func mergeElemMeta(outer elemMeta, key string, hasKey bool, gk GlobalKey, id, scopeID string) elemMeta {
	if !outer.hasKey && hasKey {
		outer.key = key
		outer.hasKey = true
	}
	if !outer.globalKey.Valid() && gk.Valid() {
		outer.globalKey = gk
	}
	if outer.explicitID == "" && id != "" {
		outer.explicitID = id
	}
	if scopeID != "" {
		outer.scopeIDs = append(slices.Clone(outer.scopeIDs), scopeID)
	}
	return outer
}

func childCxForNode(parentCx *Cx, n *RenderNode) *Cx {
	if n == nil || n.cold == nil {
		return parentCx
	}
	c := n.cold
	hasEnv := len(c.envScopes) > 0
	hasTheme := c.theme != nil && c.theme.override != nil
	if !hasEnv && !hasTheme {
		return parentCx
	}
	cp := *parentCx
	if hasEnv {
		// Re-link the outermost node scope whenever an ancestor environment may have changed.
		if c.envScopes[0].scope.parent != parentCx.env {
			if parentCx.tree == nil || !parentCx.tree.arena.isVerifyArena {
				if tx := parentCx.app.activeTx(); tx != nil {
					tx.recordEnvParent(c.envScopes[0].scope)
				}
			}
			c.envScopes[0].scope.parent = parentCx.env
		}
		cp.env = c.envScopes[len(c.envScopes)-1].scope
	}
	if hasTheme {
		cp.theme = c.theme.override
		cp.themeDep = c.theme.dep
	}
	return &cp
}

// runRootPhase1 executes Phase 1 reconciliation without an enclosing Batch so
// callers such as framePipeline.runFrame can wrap Phases 1 through 4b in one
// outer Batch. It uses the 3-way rootSub dispatch:
//  1. forceRun || rootSub.needsRun: record rootSub and run rootEl.
//  2. oldRoot == nil: return immediately without nil dereference.
//  3. oldRoot.dirty&(dirtyReconcile|subDirtyReconcile) != 0: walk dirty subtrees.
//  4. Otherwise: mark oldRoot active without re-running Build.
func (t *treeStore) runRootPhase1(rootEl Element, baseCx *Cx, forceRun bool, onBoundaryError func(func(error), error)) *phase1State {
	return t.runRootPhase1WithOracle(rootEl, baseCx, forceRun, onBoundaryError, nil, true)
}

func (t *treeStore) runRootPhase1WithOracle(rootEl Element, baseCx *Cx, forceRun bool, onBoundaryError func(func(error), error), oracle *frameOracleRun, commitRefsNow bool) *phase1State {
	return t.runRootPhase1Internal(nil, rootEl, baseCx, forceRun, onBoundaryError, oracle, commitRefsNow)
}

func (t *treeStore) runRootPhase1Internal(p *framePipeline, rootEl Element, baseCx *Cx, forceRun bool, onBoundaryError func(func(error), error), oracle *frameOracleRun, commitRefsNow bool) *phase1State {
	if t == nil {
		return nil
	}
	st := newPhase1State(t)
	st.baseCx = baseCx
	st.oracle = oracle
	st.onBoundaryError = onBoundaryError
	phase1Completed := false
	defer func() {
		if !phase1Completed {
			t.unwindPhase1Failure(p, st, commitRefsNow)
		}
	}()
	runBody := func() {
		oldRoot := t.rootNode()
		if forceRun || t.rootSub.needsRun(t.app) {
			t.ids.dirty = true
			t.runRootRebuild(st, baseCx, oldRoot, rootEl)
			return
		}
		if oldRoot == nil {
			return
		}
		var rootPath string
		if st.oracle != nil {
			rootPath = formatNodeCanonicalSegment(oldRoot, 0, 0)
		}
		if oldRoot.dirty&(dirtyReconcile|subDirtyReconcile) != 0 {
			skipCx := *baseCx
			skipCx.readTarget = nil
			t.ids.dirty = true
			t.reconcileExistingNode(st, oldRoot, &skipCx, rootPath, ColorText, t.presented.appTheme)
			return
		}
		t.markExistingActive(st, oldRoot, rootPath)
	}
	if t.app != nil && !t.app.isVerifyReadOnly() {
		t.app.withBuildPhase(t, runBody)
	} else {
		runBody()
	}
	t.finalizeDetached(st)
	st.flushPendingBoundaryErrors()
	if commitRefsNow {
		t.commitPhase1Refs(st)
		t.commitPhase1TextFieldHosts(st)
		t.commitPhase1ScrollControllers(st)
	}
	phase1Completed = true
	return st
}

func (st *phase1State) flushPendingBoundaryErrors() {
	if st == nil || len(st.pendingBoundaryErrors) == 0 {
		return
	}
	if st.onBoundaryError != nil {
		for _, entry := range st.pendingBoundaryErrors {
			if entry.fn == nil {
				continue
			}
			if st.tree != nil && entry.nodeID.Valid() {
				if n := st.tree.arena.resolve(entry.nodeID); n == nil || n.flags&flagDead != 0 {
					continue
				}
			}
			st.onBoundaryError(entry.fn, entry.err)
		}
	}
	clear(st.pendingBoundaryErrors)
	st.pendingBoundaryErrors = st.pendingBoundaryErrors[:0]
}

func (st *phase1State) flushReachableBoundaryErrors(t *treeStore, reachable map[NodeID]struct{}) {
	if st == nil || len(st.pendingBoundaryErrors) == 0 {
		return
	}
	if st.onBoundaryError != nil && t != nil {
		for _, entry := range st.pendingBoundaryErrors {
			if entry.fn == nil || !entry.nodeID.Valid() {
				continue
			}
			if _, live := reachable[entry.nodeID]; !live {
				continue
			}
			if n := t.arena.resolve(entry.nodeID); n != nil && n.flags&flagDead == 0 {
				st.onBoundaryError(entry.fn, entry.err)
			}
		}
	}
	clear(st.pendingBoundaryErrors)
	st.pendingBoundaryErrors = st.pendingBoundaryErrors[:0]
}

type parentChildMismatch struct {
	parent *RenderNode
	child  *RenderNode
}

// unwindPhase1Failure settles live-tree reachability when Phase 1 unwinds via
// an uncaught panic without swallowing or masking the original panic.
func (t *treeStore) unwindPhase1Failure(p *framePipeline, st *phase1State, commitRefsNow bool) {
	if t == nil || st == nil {
		return
	}
	reachable, order := t.collectLiveReachableAndRepairTopology()
	unreachable := collectUnreachablePhase1Nodes(st, reachable)
	if len(unreachable) > 0 {
		if p != nil {
			p.stageUnmountNodes(unreachable)
		} else {
			for _, u := range unreachable {
				markNodeDead(t, u)
			}
		}
	}
	if p != nil && !p.verifyOnly {
		for _, n := range st.pendingMount {
			if n == nil || n.flags&(flagDead|flagMounted) != 0 || n.id == 0 {
				continue
			}
			if _, live := reachable[n.id]; live {
				p.lifecycle.pendingMount = append(p.lifecycle.pendingMount, n.id)
			}
		}
	}
	t.repairGlobalKeysAfterUnwind(st, reachable, order)
	if (p == nil || !p.verifyOnly) && !t.arena.isVerifyArena && (t.app == nil || !t.app.isVerifyReadOnly()) {
		st.flushReachableBoundaryErrors(t, reachable)
	} else {
		clear(st.pendingBoundaryErrors)
		st.pendingBoundaryErrors = st.pendingBoundaryErrors[:0]
	}
	if p == nil && commitRefsNow {
		t.pruneDeadRefs()
		t.pruneDeadNodeTextFieldHosts()
		t.pruneDeadScrollControllers()
	}
	clear(st.detachedRoots)
	st.detachedRoots = st.detachedRoots[:0]
	clear(st.pendingUnmount)
	st.pendingUnmount = st.pendingUnmount[:0]
	clear(st.pendingMount)
	st.pendingMount = st.pendingMount[:0]
}

func (t *treeStore) collectLiveReachableAndRepairTopology() (map[NodeID]struct{}, []*RenderNode) {
	root := t.rootNode()
	if root == nil {
		return nil, nil
	}
	rootRestored := false
	if root.parentPtr != nil {
		root.parentPtr = nil
		delete(t.migratedPrevOps, root.id)
		rootRestored = true
	}
	reachable := make(map[NodeID]struct{})
	var order []*RenderNode
	var mismatches []parentChildMismatch
	var walk func(n *RenderNode)
	walk = func(n *RenderNode) {
		if n == nil || n.flags&flagDead != 0 {
			return
		}
		if _, seen := reachable[n.id]; seen {
			return
		}
		reachable[n.id] = struct{}{}
		order = append(order, n)
		for _, ch := range n.children {
			if ch == nil || ch.flags&flagDead != 0 {
				continue
			}
			if ch.parentPtr != n {
				mismatches = append(mismatches, parentChildMismatch{parent: n, child: ch})
			}
			walk(ch)
		}
	}
	walk(root)
	if len(mismatches) > 0 {
		t.repairParentChildMismatches(reachable, mismatches)
	}
	if rootRestored {
		if t.rootSub != nil {
			t.rootSub.state = computedDirty
		}
		root.addInhDirtyMask(inhAll)
		t.markDirty(root, root.dirty|dirtyStyle|dirtyLayout|dirtyPaint|dirtySemantics|dirtySummary)
		t.markRestoredSubtreeReconcileDirty(root)
	}
	return reachable, order
}

func (t *treeStore) repairParentChildMismatches(reachable map[NodeID]struct{}, mismatches []parentChildMismatch) {
	var strippedParents []*RenderNode
	var restored []parentChildMismatch

	// Pass 1: converge single-parent topology before bubbling any dirty flags so
	// nested migrations never propagate dirty bits through a stale parentPtr.
	for _, m := range mismatches {
		ch := m.child
		curParent := ch.parentPtr
		if curParent != nil && curParent != m.parent {
			if _, curLive := reachable[curParent.id]; curLive && slices.Contains(curParent.children, ch) {
				if removeChildPtr(m.parent, ch) {
					strippedParents = append(strippedParents, m.parent)
				}
				continue
			}
		}
		ch.parentPtr = m.parent
		delete(t.migratedPrevOps, ch.id)
		restored = append(restored, m)
	}

	// Pass 2: now that every live parentPtr is settled, mark dirty and re-propagate
	// existing subDirty bits upward to restore the tree-wide subDirty invariant.
	const restoreDirtyFlags = dirtyStyle | dirtyLayout | dirtyPaint | dirtySemantics | dirtySummary
	for _, p := range strippedParents {
		t.markDirty(p, dirtyLayout|dirtyPaint|dirtySemantics|dirtySummary)
		t.markRebuildOwnerDirty(p)
	}
	for _, m := range restored {
		ch := m.child
		ch.addInhDirtyMask(inhAll)
		t.markDirty(ch, ch.dirty|restoreDirtyFlags)
		t.markRestoredSubtreeReconcileDirty(ch)
		t.markRebuildOwnerDirty(m.parent)
	}
}

// markRestoredSubtreeReconcileDirty invalidates same-layer build subscribers
// and deferred reconcile hosts within a node whose parentPtr was restored after
// a failed cross-parent migration, ensuring the next recovery frame re-reads
// restored Environment/Theme scopes instead of keeping stale failed-branch deps.
func (t *treeStore) markRestoredSubtreeReconcileDirty(n *RenderNode) {
	if n == nil || n.flags&flagDead != 0 {
		return
	}
	switch n.kind {
	case kindComponent, kindFunc, kindErrorBoundary:
		if n.cold != nil && n.cold.buildSub != nil {
			n.cold.buildSub.state = computedDirty
		}
		t.markDirty(n, dirtyReconcile)
		if n.kind == kindComponent {
			t.scheduleMigratedScopeEffects(n)
		}
	case kindOverlay:
		if ov := n.overlayCold(); ov != nil {
			ov.pendingParentMigrated = true
			ov.ovDirty |= ovDirtyContent
		}
		t.markOverlaySubDirty(n)
		return
	case kindVirtualScroll:
		if vc := n.virtualCold(); vc != nil {
			vc.specDirty = true
		}
		t.markVirtualScrollDirty(n, 0, vsDirtyBuild)
		return
	default:
	}
	for _, ch := range n.children {
		t.markRestoredSubtreeReconcileDirty(ch)
	}
}

func removeChildPtr(parent, child *RenderNode) bool {
	kept := parent.children[:0]
	removed := false
	for _, ch := range parent.children {
		if ch == child {
			removed = true
			continue
		}
		kept = append(kept, ch)
	}
	if !removed {
		return false
	}
	clear(parent.children[len(kept):])
	parent.children = kept
	return true
}

func (t *treeStore) markRebuildOwnerDirty(n *RenderNode) {
	for cur := n; cur != nil; cur = cur.parentPtr {
		if cur.kind == kindComponent || cur.kind == kindFunc || cur.kind == kindErrorBoundary {
			if cur.cold != nil && cur.cold.buildSub != nil {
				cur.cold.buildSub.state = computedDirty
			}
			t.markDirty(cur, dirtyReconcile)
			return
		}
	}
	if t.rootSub != nil {
		t.rootSub.state = computedDirty
	}
}

func collectUnreachablePhase1Nodes(st *phase1State, reachable map[NodeID]struct{}) []*RenderNode {
	total := len(st.detachedRoots) + len(st.pendingUnmount) + len(st.claimedOrder) + len(st.pendingMount)
	if total == 0 {
		return nil
	}
	visited := make(map[NodeID]struct{}, min(total, 64))
	var unreachable []*RenderNode
	var prune func(u *RenderNode)
	prune = func(u *RenderNode) {
		if u == nil || u.flags&flagDead != 0 {
			return
		}
		if _, live := reachable[u.id]; live {
			return
		}
		if _, seen := visited[u.id]; seen {
			return
		}
		visited[u.id] = struct{}{}
		hasLiveChild := false
		for i := len(u.children) - 1; i >= 0; i-- {
			ch := u.children[i]
			if ch == nil {
				continue
			}
			if _, live := reachable[ch.id]; live {
				u.children[i] = nil
				hasLiveChild = true
				continue
			}
			prune(ch)
		}
		if hasLiveChild {
			clear(u.children)
			u.children = u.children[:0]
		}
		unreachable = append(unreachable, u)
	}
	for _, root := range slices.Backward(st.detachedRoots) {
		prune(root)
	}
	for _, u := range st.pendingUnmount {
		prune(u)
	}
	for _, u := range slices.Backward(st.claimedOrder) {
		prune(u)
	}
	for _, u := range slices.Backward(st.pendingMount) {
		prune(u)
	}
	return unreachable
}

func chooseGlobalKeyUnwindWinner(st *phase1State, group []*RenderNode) *RenderNode {
	// Prefer a pre-existing live node not claimed/created during the failing frame
	// so reverting a conflicting newcomer preserves the original owner and state.
	for _, n := range group {
		if _, active := st.activeNodes[n.id]; !active {
			return n
		}
	}
	return group[0]
}

func (t *treeStore) repairGlobalKeysAfterUnwind(st *phase1State, reachable map[NodeID]struct{}, order []*RenderNode) {
	for sgk, id := range t.globalKeys {
		_, live := reachable[id]
		n := t.arena.resolve(id)
		if !live || n == nil || n.globalKey() != sgk.key || nodeDeferredHostID(n) != sgk.hostID {
			delete(t.globalKeys, sgk)
		}
	}
	var ownerByKey map[scopedGlobalKey]*RenderNode
	var conflicted map[scopedGlobalKey][]*RenderNode
	for _, n := range order {
		gk := n.globalKey()
		if !gk.Valid() {
			continue
		}
		sgk := scopedGlobalKey{hostID: nodeDeferredHostID(n), key: gk}
		if ownerByKey == nil {
			ownerByKey = make(map[scopedGlobalKey]*RenderNode)
		}
		prev, dup := ownerByKey[sgk]
		if !dup {
			ownerByKey[sgk] = n
			continue
		}
		if conflicted == nil {
			conflicted = make(map[scopedGlobalKey][]*RenderNode)
		}
		if len(conflicted[sgk]) == 0 {
			conflicted[sgk] = append(conflicted[sgk], prev)
		}
		conflicted[sgk] = append(conflicted[sgk], n)
	}
	for sgk, owner := range ownerByKey {
		if group := conflicted[sgk]; len(group) > 0 {
			winner := chooseGlobalKeyUnwindWinner(st, group)
			t.globalKeys[sgk] = winner.id
			for _, node := range group {
				t.markRebuildOwnerDirty(node.parentPtr)
			}
			continue
		}
		if existingID, ok := t.globalKeys[sgk]; !ok || existingID == 0 {
			t.globalKeys[sgk] = owner.id
		}
	}
}

func (t *treeStore) commitPhase1TextFieldHosts(st *phase1State) {
	if len(t.overlays) == 0 && len(t.virtualScrollIDs) == 0 {
		t.commitTextFieldHosts(st.seenTextStates)
		return
	}
	merged := make(map[*TextFieldState]NodeID, len(st.seenTextStates)+len(t.textFieldHosts))
	maps.Copy(merged, st.seenTextStates)
	for s, entry := range t.textFieldHosts {
		if _, already := merged[s]; already {
			continue
		}
		n := t.arena.resolve(entry.nodeID)
		if n == nil {
			continue
		}
		if isDeferredDescendantPreservedByPhase1(st, n) {
			merged[s] = entry.nodeID
		}
	}
	t.commitTextFieldHosts(merged)
}

func (t *treeStore) commitPhase1Refs(st *phase1State) {
	if len(t.overlays) == 0 && len(t.virtualScrollIDs) == 0 {
		t.commitRefs(st.seenRefs)
		return
	}
	merged := make(map[*Ref]NodeID, len(st.seenRefs)+len(t.refs))
	maps.Copy(merged, st.seenRefs)
	for r, id := range t.refs {
		if _, already := merged[r]; already {
			continue
		}
		n := t.arena.resolve(id)
		if n == nil {
			continue
		}
		// Use outermost deferred host membership in st.activeNodes (flagDead is not set yet).
		if isDeferredDescendantPreservedByPhase1(st, n) {
			merged[r] = id
		}
	}
	t.commitRefs(merged)
}

// runRoot executes Phase 1 reconciliation, lifecycle commits, and ID indexing
// inside a single Batch.
func (t *treeStore) runRoot(rootEl Element, forceRun bool) {
	if t == nil {
		return
	}
	baseCx := t.baseCx()

	t.app.Batch(func() {
		t.beginFrameReactiveTx()
		ponrReached := false
		defer func() {
			if !ponrReached {
				t.rollbackFrameReactiveTx()
			}
		}()
		st := t.runRootPhase1(rootEl, baseCx, forceRun, nil)
		t.commitFrameReactiveTx()
		ponrReached = true
		commitReconcileLifecycle(t, st, baseCx)
	})
}

func (t *treeStore) runRootRebuild(st *phase1State, baseCx *Cx, oldRoot *RenderNode, rootEl Element) {
	rec := t.rootSub.beginRecord()
	committed := false
	defer func() {
		if !committed {
			t.rootSub.abortRecord()
		}
	}()
	rootCx := *baseCx
	rootCx.readTarget = rec
	var cands []*RenderNode
	var used []bool
	if oldRoot != nil {
		cands = []*RenderNode{oldRoot}
		used = make([]bool, 1)
	}
	rootRC := reconcileContext{
		cx:                     &rootCx,
		candidates:             cands,
		used:                   used,
		prevInheritedTextColor: ColorText,
		prevPresentedTheme:     t.presented.appTheme,
	}
	newRoot := t.reconcileSingleRoot(st, rootEl, rootRC)
	if oldRoot != nil && oldRoot != newRoot {
		st.queueSubtreeDetach(oldRoot)
	}
	if newRoot != nil {
		newRoot.parentPtr = nil
		t.root = newRoot.id
	} else {
		t.root = 0
		t.clearOverlays()
	}
	t.rootSub.commitRecord()
	if t.canRecordAnimState() {
		t.anim.setRootMoving(rec.stillMoving)
		t.anim.setRootDelayWake(rec.delayWakeAt)
	}
	committed = true
}

func (t *treeStore) finalizeDetached(st *phase1State) {
	if len(st.detachedRoots) == 0 {
		return
	}
	visited := make(map[NodeID]struct{}, len(st.detachedRoots))
	var prune func(u *RenderNode)
	prune = func(u *RenderNode) {
		if u == nil {
			return
		}
		if _, active := st.activeNodes[u.id]; active {
			return
		}
		if _, seen := visited[u.id]; seen {
			return
		}
		visited[u.id] = struct{}{}
		hasLiveChild := false
		for i := len(u.children) - 1; i >= 0; i-- {
			ch := u.children[i]
			if ch == nil {
				continue
			}
			if _, active := st.activeNodes[ch.id]; active {
				u.children[i] = nil
				hasLiveChild = true
				continue
			}
			prune(ch)
		}
		if hasLiveChild {
			clear(u.children)
			u.children = u.children[:0]
		}
		if u.cold != nil && u.cold.globalKey.Valid() {
			sgk := scopedGlobalKey{hostID: nodeDeferredHostID(u), key: u.cold.globalKey}
			if t.globalKeys[sgk] == u.id {
				delete(t.globalKeys, sgk)
			}
		}
		st.pendingUnmount = append(st.pendingUnmount, u)
	}
	for _, root := range slices.Backward(st.detachedRoots) {
		prune(root)
	}
	st.detachedRoots = st.detachedRoots[:0]
}

func (t *treeStore) markExistingActive(st *phase1State, n *RenderNode, nodePath string) {
	if n == nil || n.flags&flagDead != 0 {
		return
	}
	st.claimExistingNode(n)
	if n.isDeferredReconcileHost() {
		return
	}
	if n.kind == kindErrorBoundary {
		t.callInBoundary(st, n, nil, nodePath, func() {
			t.markExistingChildrenActive(st, n, nodePath)
		})
		return
	}
	t.markExistingChildrenActive(st, n, nodePath)
}

func (t *treeStore) markExistingChildrenActive(st *phase1State, n *RenderNode, parentPath string) {
	var sibCounts map[string]int
	if st.oracle != nil && len(n.children) > 0 {
		sibCounts = make(map[string]int, len(n.children))
	}
	for ci, ch := range n.children {
		if ch == nil {
			continue
		}
		if ch.parentPtr != n {
			panic(errDuplicateGlobalKey)
		}
		var chPath string
		if st.oracle != nil {
			chPath = nextChildNodeCanonicalPath(parentPath, sibCounts, ch, ci)
		}
		t.markExistingActive(st, ch, chPath)
	}
}

func (t *treeStore) reconcileExistingNode(st *phase1State, n *RenderNode, parentCx *Cx, nodePath string, prevText Color, prevTheme *Theme) {
	if n == nil {
		return
	}
	st.claimExistingNode(n)
	if n.isDeferredReconcileHost() {
		return
	}
	childCx := childCxForNode(parentCx, n)
	childPrevText := prevNodeEffectiveRawTextColor(t, n, prevText)
	childPrevTheme := prevNodePresentedTheme(t, n, prevTheme)
	if b := n.boundaryCold(); b != nil {
		t.reconcileExistingBoundary(st, n, b, childCx, nodePath, childPrevText, childPrevTheme)
		return
	}
	if n.kind == kindComponent || n.kind == kindFunc {
		subNeeds := n.cold != nil && n.cold.buildSub != nil && n.cold.buildSub.needsRun(t.app)
		if n.dirty&dirtyReconcile != 0 || subNeeds {
			if n.kind == kindComponent {
				t.rebuildComponentBody(st, n, childCx, false, nodePath, childPrevText, childPrevTheme)
			} else {
				t.rebuildFuncBody(st, n, childCx, false, nodePath, childPrevText, childPrevTheme)
			}
			return
		}
	}
	if n.dirty&subDirtyReconcile != 0 {
		t.reconcileExistingSubtree(st, n, childCx, nodePath, childPrevText, childPrevTheme)
		n.dirty &^= dirtyReconcile | subDirtyReconcile
		return
	}
	t.markExistingActive(st, n, nodePath)
}

func (t *treeStore) reconcileExistingBoundary(st *phase1State, n *RenderNode, b *errorBoundaryCold, childCx *Cx, nodePath string, prevText Color, prevTheme *Theme) {
	if !b.failed {
		t.callInBoundary(st, n, childCx, nodePath, func() {
			subNeeds := n.cold.buildSub != nil && n.cold.buildSub.needsRun(t.app)
			if n.dirty&dirtyReconcile != 0 || subNeeds {
				t.rebuildBoundaryBodyInner(st, n, childCx, false, nodePath, prevText, prevTheme)
				return
			}
			if n.dirty&subDirtyReconcile != 0 {
				t.reconcileExistingSubtree(st, n, childCx, nodePath, prevText, prevTheme)
				n.dirty &^= dirtyReconcile | subDirtyReconcile
				return
			}
			t.markExistingChildrenActive(st, n, nodePath)
		})
		return
	}
	subNeeds := t.boundarySubNeedsRun(st, n, b)
	if n.dirty&dirtyReconcile != 0 || subNeeds {
		t.reconcileBoundaryFallback(st, n, childCx, b.err, false, nodePath, prevText, prevTheme)
		return
	}
	t.callInBoundary(st, n, childCx, nodePath, func() {
		if n.dirty&subDirtyReconcile != 0 {
			t.reconcileExistingSubtree(st, n, childCx, nodePath, prevText, prevTheme)
			n.dirty &^= dirtyReconcile | subDirtyReconcile
			return
		}
		t.markExistingChildrenActive(st, n, nodePath)
	})
}

func (t *treeStore) reconcileExistingSubtree(st *phase1State, n *RenderNode, childCx *Cx, parentPath string, prevText Color, prevTheme *Theme) {
	var sibCounts map[string]int
	if st.oracle != nil && len(n.children) > 0 {
		sibCounts = make(map[string]int, len(n.children))
	}
	for ci, ch := range n.children {
		if ch == nil {
			continue
		}
		if ch.parentPtr != n {
			panic(errDuplicateGlobalKey)
		}
		var chPath string
		if st.oracle != nil {
			chPath = nextChildNodeCanonicalPath(parentPath, sibCounts, ch, ci)
		}
		if ch.dirty&(dirtyReconcile|subDirtyReconcile) != 0 {
			t.reconcileExistingNode(st, ch, childCx, chPath, prevText, prevTheme)
			continue
		}
		t.markExistingActive(st, ch, chPath)
	}
}

func isMultiElementRoot(el Element) bool {
	cur := el
	depth := 0
	for {
		if isEmptyElement(cur) {
			return false
		}
		if g, isGuard := cur.(*singleSlotGuard); isGuard {
			cur = g.child
			continue
		}
		if next, ok := unwrapFlowStep(cur); ok {
			if depth >= maxFlowDepth {
				panic(errMaxFlowDepthExceeded)
			}
			cur = next
			depth++
			continue
		}
		switch cur.(type) {
		case *fragmentElement, eachReconcileTarget:
			return true
		default:
			return false
		}
	}
}

func (t *treeStore) reconcileSingleRoot(st *phase1State, el Element, rc reconcileContext) *RenderNode {
	for {
		if isEmptyElement(el) {
			return nil
		}
		switch v := el.(type) {
		case *branchSlot:
			rc = rc.withFlowDepth()
			rc.flowPath = mixFlowBranch(rc.flowPath, v.thenBranch)
			el = v.child
		case *singleSlotGuard:
			el = v.child
		case *identityElement:
			rc = t.applyIdentityWrapper(v, rc, true)
			el = v.child
		case *themeScopeElement:
			rc = rc.withFlowDepth()
			if v.theme != nil {
				rc.meta.theme = v.theme
			}
			el = v.child
		case *rovingGroupElement:
			rc = rc.withFlowDepth()
			rc.meta.hasRoving = true
			rc.meta.roving = v.opts
			el = v.child
		case *ignorePointerElement:
			rc = rc.withFlowDepth()
			rc.meta.ignorePointer = true
			el = v.child
		case *rovingActiveElement:
			rc = rc.withFlowDepth()
			rc.meta.rovingActive = true
			el = v.child
		case *rovingExcludeElement:
			rc = rc.withFlowDepth()
			rc.meta.hasRoving = false
			rc.meta.roving = RovingOptions{}
			rc.meta.rovingActive = false
			rc.meta.rovingExcluded = true
			el = v.child
		case *SelectionScopeElement:
			rc = rc.withFlowDepth()
			rc.meta.selWrap.innerScope = true
			el = v.child
		case *selectionExcludedElement:
			rc = rc.withFlowDepth()
			rc.meta.selWrap.outerExcluded = true
			rc.meta.selWrap.innerScope = false
			el = v.child
		case *envElement:
			rc = rc.withFlowDepth()
			rc.meta.envScopes = append(slices.Clone(rc.meta.envScopes), envScopeSpec{
				keyID: v.keyID,
				val:   v.val,
				equal: v.equal,
			})
			el = v.child
		case *pointerWrapperElement:
			rc = rc.withFlowDepth()
			if v.handler != nil {
				rc.meta.pointerHandlers = append(slices.Clone(rc.meta.pointerHandlers), v.handler)
			}
			el = v.child
		case *contextMenuWrapperElement:
			rc = rc.withFlowDepth()
			if v.handler != nil {
				rc.meta.contextMenuHandlers = append(slices.Clone(rc.meta.contextMenuHandlers), v.handler)
			}
			el = v.child
		case *keyDownWrapperElement:
			rc = rc.withFlowDepth()
			if v.handler != nil {
				rc.meta.keyDownHandlers = append(slices.Clone(rc.meta.keyDownHandlers), v.handler)
			}
			el = v.child
		case *wheelWrapperElement:
			rc = rc.withFlowDepth()
			if v.handler != nil {
				rc.meta.wheelHandlers = append(slices.Clone(rc.meta.wheelHandlers), v.handler)
			}
			el = v.child
		case *actionWrapperElement:
			rc = rc.withFlowDepth()
			if v.handler.valid() {
				rc.meta.actionHandlers = append(slices.Clone(rc.meta.actionHandlers), v.handler)
			}
			el = v.child
		case *semanticsWrapperElement:
			rc = rc.withFlowDepth()
			if !v.sem.IsZero() {
				if rc.meta.semantics == nil {
					rc.meta.semantics = v.sem.spec
				} else {
					merged := mergeSemanticsSpecs(rc.meta.semantics, v.sem.spec)
					rc.meta.semantics = &merged
				}
			}
			el = v.child
		case *fragmentElement, eachReconcileTarget:
			panic(errMultiElementInSingleSlot)
		default:
			return t.reconcileConcreteNode(st, el, rc)
		}
	}
}

func (t *treeStore) applyIdentityWrapper(v *identityElement, rc reconcileContext, singleRoot bool) reconcileContext {
	rc = rc.withFlowDepth()
	switch v.kind {
	case identityKey:
		if !singleRoot && isMultiElementRoot(v.child) {
			rc.flowPath = mixFlowKey(rc.flowPath, v.text)
			return rc
		}
		if !rc.meta.hasKey {
			rc.meta.key = v.text
			rc.meta.hasKey = true
		}
	case identityGlobalKey:
		if isMultiElementRoot(v.child) {
			panic(errMultiElementInSingleSlot)
		}
		if !rc.meta.globalKey.Valid() && v.globalKey.Valid() {
			rc.meta.globalKey = v.globalKey
		}
	case identityExplicitID:
		if isMultiElementRoot(v.child) {
			panic(errMultiElementInSingleSlot)
		}
		if rc.meta.explicitID == "" && v.text != "" {
			rc.meta.explicitID = v.text
		}
	case identityScopeID:
		if v.text != "" {
			rc.meta.scopeIDs = append(slices.Clone(rc.meta.scopeIDs), v.text)
		}
	default:
	}
	return rc
}

type pendingEachCommit struct {
	slotKey  eachSlotKey
	nextRows map[string]NodeID
}

type eachCommitList struct {
	inline [4]pendingEachCommit
	count  int
	extra  []pendingEachCommit
}

func (l *eachCommitList) add(item pendingEachCommit) {
	if l.count < len(l.inline) {
		l.inline[l.count] = item
		l.count++
		return
	}
	l.extra = append(l.extra, item)
}

func (l *eachCommitList) total() int {
	return l.count + len(l.extra)
}

func applyEachCommit(eachMap map[eachSlotKey]*eachState, item pendingEachCommit) {
	es := eachMap[item.slotKey]
	if es == nil {
		es = &eachState{}
		eachMap[item.slotKey] = es
	}
	es.rows = item.nextRows
}

func commitPendingEach(parent *RenderNode, seenEach map[eachSlotKey]struct{}, pending *eachCommitList) {
	if n := pending.total(); n > 0 {
		pc := parent.ensureCold()
		if pc.eachMap == nil {
			pc.eachMap = make(map[eachSlotKey]*eachState, n)
		}
		for i := range pending.count {
			applyEachCommit(pc.eachMap, pending.inline[i])
		}
		for _, item := range pending.extra {
			applyEachCommit(pc.eachMap, item)
		}
	}
	if seenEach != nil && parent.cold != nil {
		for k := range parent.cold.eachMap {
			if _, ok := seenEach[k]; !ok {
				delete(parent.cold.eachMap, k)
			}
		}
		if len(parent.cold.eachMap) == 0 {
			parent.cold.eachMap = nil
		}
	}
}

func (t *treeStore) reconcileContainerChildren(
	st *phase1State,
	parent *RenderNode,
	childCx *Cx,
	children []Element,
	oldChildren []*RenderNode,
	parentMigrated bool,
	parentPath string,
	prevText Color,
	prevTheme *Theme,
) []*RenderNode {
	var used []bool
	if len(oldChildren) > 0 {
		used = make([]bool, len(oldChildren))
	}
	var seenEach map[eachSlotKey]struct{}
	if parent.cold != nil && len(parent.cold.eachMap) > 0 {
		seenEach = make(map[eachSlotKey]struct{}, len(parent.cold.eachMap))
	}
	var sibCounts map[string]int
	if st.oracle != nil && len(children) > 0 {
		sibCounts = make(map[string]int, len(children))
	}
	var pendingEach eachCommitList
	var out []*RenderNode
	for i, child := range children {
		if isEmptyElement(child) {
			continue
		}
		childRC := reconcileContext{
			cx:                     childCx,
			parent:                 parent,
			candidates:             oldChildren,
			used:                   used,
			seenEach:               seenEach,
			slotIndex:              int32(i),
			childIndex:             len(out),
			parentMigrated:         parentMigrated,
			parentPath:             parentPath,
			siblingCounts:          sibCounts,
			prevInheritedTextColor: prevText,
			prevPresentedTheme:     prevTheme,
		}
		t.reconcileContainerChild(st, child, childRC, &out, &pendingEach)
	}
	commitPendingEach(parent, seenEach, &pendingEach)
	for ci, cand := range oldChildren {
		if cand == nil || used[ci] {
			continue
		}
		if _, active := st.activeNodes[cand.id]; active {
			continue
		}
		st.queueSubtreeDetach(cand)
	}
	return out
}

func (t *treeStore) reconcileContainerChild(st *phase1State, el Element, rc reconcileContext, out *[]*RenderNode, pendingEach *eachCommitList) {
	if isEmptyElement(el) {
		return
	}
	switch v := el.(type) {
	case *singleSlotGuard, *themeScopeElement, *rovingGroupElement, *ignorePointerElement, *rovingActiveElement, *rovingExcludeElement, *SelectionScopeElement, *selectionExcludedElement, *envElement, *pointerWrapperElement, *contextMenuWrapperElement, *keyDownWrapperElement, *wheelWrapperElement, *actionWrapperElement, *semanticsWrapperElement:
		rc.childIndex = len(*out)
		if node := t.reconcileSingleRoot(st, el, rc); node != nil {
			*out = append(*out, node)
		}
	case *branchSlot:
		rc = rc.withFlowDepth()
		rc.flowPath = mixFlowBranch(rc.flowPath, v.thenBranch)
		t.reconcileContainerChild(st, v.child, rc, out, pendingEach)
	case *identityElement:
		rc = t.applyIdentityWrapper(v, rc, false)
		t.reconcileContainerChild(st, v.child, rc, out, pendingEach)
	case *fragmentElement:
		rc = rc.withFlowDepth()
		baseFlow := rc.flowPath
		for k, sub := range v.children {
			subRC := rc
			subRC.flowPath = mixFlowFragment(baseFlow, k)
			subRC.childIndex = len(*out)
			t.reconcileContainerChild(st, sub, subRC, out, pendingEach)
		}
	case eachReconcileTarget:
		t.reconcileEach(st, v, rc, out, pendingEach)
	default:
		rc.childIndex = len(*out)
		if node := t.reconcileConcreteNode(st, el, rc); node != nil {
			*out = append(*out, node)
		}
	}
}

func (t *treeStore) reconcileEach(st *phase1State, target eachReconcileTarget, rc reconcileContext, out *[]*RenderNode, pendingEach *eachCommitList) {
	rc = rc.withFlowDepth()
	slotKey := eachSlotKey{flowPath: rc.flowPath, slotIndex: rc.slotIndex}
	count := target.eachLen(rc.cx)
	if count == 0 {
		// Defer pruning this slot to commitPendingEach so a sibling panic keeps
		// parent.cold.eachMap consistent with the unchanged parent.children slice.
		return
	}

	var oldRows map[string]NodeID
	if rc.parent.cold != nil {
		if es := rc.parent.cold.eachMap[slotKey]; es != nil {
			oldRows = es.rows
		}
	}
	if rc.seenEach != nil {
		rc.seenEach[slotKey] = struct{}{}
	}

	// Mix the fixed container slot index before row keys so adjacent Each blocks never collide.
	eachFlow := mixFlowFragment(rc.flowPath, int(rc.slotIndex))
	effectiveKeys := buildEffectiveEachKeys(target, rc.cx, count)
	nextRows := make(map[string]NodeID, count)
	for i := range count {
		ek := effectiveKeys[i]
		rowFlow := mixFlowKey(eachFlow, ek)
		rowEl := t.invokeEachBuild(t.reconcileOwnerSubForEach(rc.parent, rc.cx), target, rc.cx, i)
		rowCands, rowUsed := lookupEachRowCandidate(t, rc.parent, oldRows, ek)
		rowRC := reconcileContext{
			cx:                     rc.cx,
			parent:                 rc.parent,
			candidates:             rowCands,
			used:                   rowUsed,
			slotIndex:              rc.slotIndex,
			childIndex:             len(*out),
			flowPath:               rowFlow,
			flowDepth:              rc.flowDepth,
			inEachRow:              true,
			eachRowKey:             ek,
			eachRowScopePos:        len(rc.meta.scopeIDs),
			parentMigrated:         rc.parentMigrated,
			parentPath:             rc.parentPath,
			siblingCounts:          rc.siblingCounts,
			prevInheritedTextColor: rc.prevInheritedTextColor,
			prevPresentedTheme:     rc.prevPresentedTheme,
			meta:                   elemMeta{scopeIDs: rc.meta.scopeIDs},
		}
		if node := t.reconcileSingleRoot(st, rowEl, rowRC); node != nil {
			nextRows[ek] = node.id
			*out = append(*out, node)
		}
	}
	pendingEach.add(pendingEachCommit{slotKey: slotKey, nextRows: nextRows})
}

func buildEffectiveEachKeys(target eachReconcileTarget, rc ReadContext, count int) []string {
	rawKeys := make([]string, count)
	literalKeys := make(map[string]struct{}, count)
	for i := range count {
		k := target.eachKeyAt(rc, i)
		rawKeys[i] = k
		literalKeys[k] = struct{}{}
	}
	out := make([]string, count)
	seen := make(map[string]struct{}, count)
	for i, raw := range rawKeys {
		if _, dup := seen[raw]; !dup {
			seen[raw] = struct{}{}
			out[i] = raw
			continue
		}
		for suffix := 2; ; suffix++ {
			cand := raw + "#dup" + strconv.Itoa(suffix)
			if _, used := seen[cand]; used {
				continue
			}
			if _, lit := literalKeys[cand]; lit {
				continue
			}
			seen[cand] = struct{}{}
			out[i] = cand
			break
		}
	}
	return out
}

func lookupEachRowCandidate(t *treeStore, parent *RenderNode, rows map[string]NodeID, ek string) ([]*RenderNode, []bool) {
	oldID, ok := rows[ek]
	if !ok {
		return nil, nil
	}
	old := t.arena.resolve(oldID)
	if old == nil || old.parentPtr != parent || old.cold == nil || !old.cold.inEachRow || old.cold.eachRowKey != ek {
		return nil, nil
	}
	return []*RenderNode{old}, make([]bool, 1)
}

func (t *treeStore) reconcileConcreteNode(st *phase1State, el Element, rc reconcileContext) *RenderNode {
	switch v := el.(type) {
	case *DivElement:
		rc.meta = mergeElemMeta(rc.meta, v.key, v.hasKey, v.globalKey, v.id, v.scopeID)
		if st.oracle != nil {
			rc.nodePath = computeChildCanonicalPath(rc, kindDiv)
		}
		return t.reconcileDiv(st, v, rc)
	case *ScrollViewElement:
		rc.meta = mergeElemMeta(rc.meta, v.key, v.hasKey, v.globalKey, v.id, v.scopeID)
		if st.oracle != nil {
			rc.nodePath = computeChildCanonicalPath(rc, kindScrollView)
		}
		return t.reconcileScrollView(st, v, rc)
	case *VirtualScrollElement:
		rc.meta = mergeElemMeta(rc.meta, v.key, v.hasKey, v.globalKey, v.id, v.scopeID)
		if st.oracle != nil {
			rc.nodePath = computeChildCanonicalPath(rc, kindVirtualScroll)
		}
		return t.reconcileVirtualScroll(st, v, rc)
	case *OverflowRowElement:
		rc.meta = mergeElemMeta(rc.meta, v.key, v.hasKey, v.globalKey, v.id, v.scopeID)
		if st.oracle != nil {
			rc.nodePath = computeChildCanonicalPath(rc, kindOverflowRow)
		}
		return t.reconcileOverflowRow(st, v, rc)
	case *PinnedRowElement:
		rc.meta = mergeElemMeta(rc.meta, v.key, v.hasKey, v.globalKey, v.id, v.scopeID)
		if st.oracle != nil {
			rc.nodePath = computeChildCanonicalPath(rc, kindPinnedRow)
		}
		return t.reconcilePinnedRow(st, v, rc)
	case *TextElement:
		rc.meta = mergeElemMeta(rc.meta, v.key, v.hasKey, v.globalKey, v.id, v.scopeID)
		if st.oracle != nil {
			rc.nodePath = computeChildCanonicalPath(rc, kindText)
		}
		return t.reconcileText(st, v, rc)
	case *EditableTextElement:
		rc.meta = mergeElemMeta(rc.meta, v.key, v.hasKey, v.globalKey, v.id, v.scopeID)
		if st.oracle != nil {
			rc.nodePath = computeChildCanonicalPath(rc, kindEditableText)
		}
		return t.reconcileEditableText(st, v, rc)
	case *CanvasElement:
		rc.meta = mergeElemMeta(rc.meta, v.key, v.hasKey, v.globalKey, v.id, v.scopeID)
		if st.oracle != nil {
			rc.nodePath = computeChildCanonicalPath(rc, kindCanvas)
		}
		return t.reconcileCanvas(st, v, rc)
	case *funcElement:
		if st.oracle != nil {
			rc.nodePath = computeChildCanonicalPath(rc, kindFunc)
		}
		return t.reconcileFunc(st, v, rc)
	case *failElement:
		if v.err == nil {
			return nil
		}
		panic(v.err)
	case *ErrorBoundaryElement:
		rc.meta = mergeElemMeta(rc.meta, v.key, v.hasKey, v.globalKey, v.id, "")
		if st.oracle != nil {
			rc.nodePath = computeChildCanonicalPath(rc, kindErrorBoundary)
		}
		return t.reconcileErrorBoundary(st, v, rc)
	case *overlayElement:
		if st.oracle != nil {
			rc.nodePath = computeChildCanonicalPath(rc, kindOverlay)
		}
		return t.reconcileOverlay(st, v, rc)
	case mountedElement:
		k, hasKey, gk, id, scopeID := v.mountedMeta()
		rc.meta = mergeElemMeta(rc.meta, k, hasKey, gk, id, scopeID)
		if st.oracle != nil {
			rc.nodePath = computeChildCanonicalPath(rc, kindComponent)
		}
		return t.reconcileComponent(st, v, rc)
	default:
		panic("core: unsupported Element type in reconciliation")
	}
}

func nodeMatchesSpec(cand *RenderNode, kind nodeKind, compType, propsType reflect.Type) bool {
	if cand == nil || cand.kind != kind {
		return false
	}
	if kind != kindComponent {
		return true
	}
	if cand.cold == nil || cand.cold.comp == nil {
		return false
	}
	return cand.cold.compType == compType && cand.cold.propsType == propsType
}

func (t *treeStore) matchCandidate(
	st *phase1State,
	rc *reconcileContext,
	kind nodeKind,
	compType reflect.Type,
	propsType reflect.Type,
) (existing *RenderNode, migrated bool) {
	if rc.meta.globalKey.Valid() {
		if _, dup := st.seenGlobalKeys[rc.meta.globalKey]; dup {
			panic(errDuplicateGlobalKey)
		}
		sgk := scopedGlobalKey{hostID: enclosingDeferredReconcileHostID(rc.parent), key: rc.meta.globalKey}
		if id, ok := t.globalKeys[sgk]; ok {
			cand := t.arena.resolve(id)
			if cand != nil && nodeMatchesSpec(cand, kind, compType, propsType) && (st.scopeRoot == nil || isDescendantOrSelf(cand, st.scopeRoot)) {
				markCandidateUsed(rc, cand)
				return cand, cand.parentPtr != rc.parent
			}
		}
		return nil, false
	}
	for ci, cand := range rc.candidates {
		if !t.localCandidateMatches(st, rc, ci, cand, kind, compType, propsType) {
			continue
		}
		if ci < len(rc.used) {
			rc.used[ci] = true
		}
		return cand, false
	}
	return nil, false
}

func markCandidateUsed(rc *reconcileContext, target *RenderNode) {
	for ci, cand := range rc.candidates {
		if cand == target && ci < len(rc.used) {
			rc.used[ci] = true
			return
		}
	}
}

func (t *treeStore) localCandidateMatches(
	st *phase1State,
	rc *reconcileContext,
	ci int,
	cand *RenderNode,
	kind nodeKind,
	compType reflect.Type,
	propsType reflect.Type,
) bool {
	if cand == nil || (ci < len(rc.used) && rc.used[ci]) {
		return false
	}
	if _, active := st.activeNodes[cand.id]; active {
		return false
	}
	if cand.parentPtr != rc.parent {
		return false
	}
	if cand.globalKey().Valid() {
		return false
	}
	if !nodeMatchesSpec(cand, kind, compType, propsType) {
		return false
	}
	if cand.nodeFlowPath() != rc.flowPath {
		return false
	}
	ck, cHasKey := cand.nodeKey()
	if cHasKey != rc.meta.hasKey {
		return false
	}
	if cHasKey {
		return ck == rc.meta.key
	}
	return cand.logicalSlotIndex(ci) == rc.slotIndex
}

func needMetaCold(rc reconcileContext) bool {
	return rc.flowPath != 0 ||
		rc.slotIndex != int32(rc.childIndex) ||
		rc.meta.hasKey ||
		rc.meta.globalKey.Valid() ||
		rc.meta.explicitID != "" ||
		len(rc.meta.scopeIDs) > 0 ||
		rc.inEachRow ||
		rc.virtualRowKind != vRowNone ||
		len(rc.meta.envScopes) > 0 ||
		rc.meta.theme != nil ||
		len(rc.meta.pointerHandlers) > 0 ||
		len(rc.meta.contextMenuHandlers) > 0 ||
		len(rc.meta.keyDownHandlers) > 0 ||
		len(rc.meta.wheelHandlers) > 0 ||
		len(rc.meta.actionHandlers) > 0 ||
		rc.meta.hasRoving ||
		rc.meta.semantics != nil
}

func interactSemanticCapBits(ic *interactCold) uint8 {
	if ic == nil {
		return 0
	}
	var bits uint8
	if ic.onClick != nil || !isEmptyActionCall(ic.actionCall) {
		bits |= 1 << 0
		bits |= (interactActivateCap(ic) & 0x3) << 2
	}
	if ic.onContextMenu != nil || len(ic.wrapContextMenus) > 0 {
		bits |= 1 << 1
	}
	if ic.focusDelegate != nil {
		bits |= 1 << 4
	}
	return bits
}

func syncExternalDnDSpec(t *treeStore, ic *interactCold, hasElem bool, elemInteract *divInteract) {
	if !hasElem || elemInteract.extDnd == nil || elemInteract.extDnd.isEmpty() {
		ic.extDnd = nil
		return
	}
	prevReported := ic.extDnd != nil && ic.extDnd.conflictReported
	dst := ic.extDnd
	if dst == nil {
		dst = &externalDnDSpec{}
		ic.extDnd = dst
	}
	*dst = *elemInteract.extDnd
	dst.conflictReported = prevReported
	if ic.onDrag == nil || dst.dragProvider == nil {
		dst.conflictReported = false
		return
	}
	if dst.conflictReported || t == nil || t.app == nil || t.app.isVerifyReadOnly() {
		return
	}
	dst.conflictReported = true
	if t.win != nil {
		t.win.reportWindowError(errConflictDragAndExternalDrag)
		return
	}
	t.app.recordAppError(errConflictDragAndExternalDrag)
}

func syncNodeInteract(
	t *treeStore,
	c *nodeCold,
	elemInteract *divInteract,
	wrapPointers []PointerHandler,
	wrapContextMenus []ContextMenuHandler,
	wrapKeyDowns []KeyHandler,
	wrapWheels []WheelHandler,
	wrapActionHandlers []ActionHandler,
) (actionsChanged, semChanged bool) {
	prevSemBits := interactSemanticCapBits(c.interact)
	hasElem := elemInteract.hasInteractCallbacks()
	if !hasElem &&
		len(wrapPointers) == 0 &&
		len(wrapContextMenus) == 0 &&
		len(wrapKeyDowns) == 0 &&
		len(wrapWheels) == 0 &&
		len(wrapActionHandlers) == 0 {
		changed := interactHasActions(c.interact)
		c.interact = nil
		return changed, prevSemBits != 0 || changed
	}
	ic := c.interact
	if ic == nil {
		ic = &interactCold{}
		c.interact = ic
	}
	prevCall := actionCallMeta(ic.actionCall)
	prevDeclared := ic.declaredAction
	var nextCall *actionMeta
	var nextDeclared *actionMeta
	var nextHandlers []ActionHandler
	if hasElem {
		nextCall = actionCallMeta(elemInteract.actionCall)
		nextDeclared = elemInteract.declaredAction
		nextHandlers = elemInteract.actionHandlers
	}
	actionsChanged = prevCall != nextCall ||
		prevDeclared != nextDeclared ||
		!actionHandlersMetaEqual(ic.actionHandlers, nextHandlers) ||
		!actionHandlersMetaEqual(ic.wrapActionHandlers, wrapActionHandlers)
	if hasElem {
		ic.onClick = elemInteract.onClick
		ic.onDoubleClick = elemInteract.onDoubleClick
		ic.onPointer = elemInteract.onPointer
		ic.onDrag = elemInteract.onDrag
		ic.onContextMenu = elemInteract.onContextMenu
		ic.onKeyDown = elemInteract.onKeyDown
		ic.onWheel = elemInteract.onWheel
		ic.onFocus = elemInteract.onFocus
		ic.onBlur = elemInteract.onBlur
		ic.focusDelegate = elemInteract.focusDelegate
		ic.onTextInput = elemInteract.onTextInput
		ic.onPaste = elemInteract.onPaste
		ic.actionCall = elemInteract.actionCall
		ic.declaredAction = elemInteract.declaredAction
		if len(elemInteract.actionHandlers) == 0 {
			ic.actionHandlers = nil
		} else {
			ic.actionHandlers = slices.Clone(elemInteract.actionHandlers)
		}
	} else {
		ic.onClick = nil
		ic.onDoubleClick = nil
		ic.onPointer = nil
		ic.onDrag = nil
		ic.onContextMenu = nil
		ic.onKeyDown = nil
		ic.onWheel = nil
		ic.onFocus = nil
		ic.onBlur = nil
		ic.focusDelegate = nil
		ic.onTextInput = nil
		ic.onPaste = nil
		ic.actionCall = nil
		ic.declaredAction = nil
		ic.actionHandlers = nil
	}
	syncExternalDnDSpec(t, ic, hasElem, elemInteract)
	if len(wrapPointers) == 0 {
		ic.wrapPointers = nil
	} else {
		ic.wrapPointers = slices.Clone(wrapPointers)
	}
	if len(wrapContextMenus) == 0 {
		ic.wrapContextMenus = nil
	} else {
		ic.wrapContextMenus = slices.Clone(wrapContextMenus)
	}
	if len(wrapKeyDowns) == 0 {
		ic.wrapKeyDowns = nil
	} else {
		ic.wrapKeyDowns = slices.Clone(wrapKeyDowns)
	}
	if len(wrapWheels) == 0 {
		ic.wrapWheels = nil
	} else {
		ic.wrapWheels = slices.Clone(wrapWheels)
	}
	if len(wrapActionHandlers) == 0 {
		ic.wrapActionHandlers = nil
	} else {
		ic.wrapActionHandlers = slices.Clone(wrapActionHandlers)
	}
	return actionsChanged, prevSemBits != interactSemanticCapBits(ic) || actionsChanged
}

// keyOwnedOutsideScope reports whether a live node outside a boundary recovery
// scope owns sgk. Overwriting that entry would drop the owner's key when the
// fallback unwinds; the layer walk publishes the winner once the frame commits.
func (t *treeStore) keyOwnedOutsideScope(sgk scopedGlobalKey, scopeRoot *RenderNode) bool {
	if scopeRoot == nil {
		return false
	}
	existing := t.arena.resolve(t.globalKeys[sgk])
	return existing != nil && existing.flags&flagDead == 0 && !isDescendantOrSelf(existing, scopeRoot)
}

func (t *treeStore) applyNodeCommon(
	st *phase1State,
	n *RenderNode,
	rc reconcileContext,
	ref *Ref,
	ownPrivate bool,
	ownDisabled bool,
	ownFocusable bool,
	elemInteract *divInteract,
	migrated bool,
) (prevText Color, prevTheme *Theme) {
	// Pre-check GlobalKey and Ref conflicts before mutating any node or table state.
	st.checkGlobalKeyAvailable(rc.meta.globalKey, n.id)
	st.checkRefAvailable(ref, n.id)

	oldGK := n.globalKey()
	hostID := enclosingDeferredReconcileHostID(rc.parent)
	if oldGK.Valid() && oldGK != rc.meta.globalKey {
		oldSGK := scopedGlobalKey{hostID: hostID, key: oldGK}
		if t.globalKeys[oldSGK] == n.id {
			delete(t.globalKeys, oldSGK)
		}
		st.removeSeenGlobalKeyIfMatch(oldGK, n.id)
	}
	if rc.meta.globalKey.Valid() {
		st.recordSeenGlobalKey(rc.meta.globalKey, n.id)
		newSGK := scopedGlobalKey{hostID: hostID, key: rc.meta.globalKey}
		if !t.keyOwnedOutsideScope(newSGK, st.scopeRoot) {
			t.globalKeys[newSGK] = n.id
		}
	}
	prevText = rc.prevInheritedTextColor
	prevTheme = rc.prevPresentedTheme
	if migrated && n.flags&flagStylePresented != 0 {
		prevText = nodePresentedInheritedRawTextColor(t, n)
		prevTheme = nodePresentedTheme(t, n)
		t.recordPresentedPrevStyle(n, prevText, prevTheme)
	}
	st.claimNode(n)
	if migrated {
		t.captureMigratedPrevOps(n)
	}
	n.parentPtr = rc.parent

	if migrated {
		n.addInhDirtyMask(inhAll)
		flags := dirtyStyle | dirtyLayout | dirtyPaint | dirtySemantics | dirtySummary
		if n.dirty&subDirtyOverlay != 0 {
			flags |= subDirtyOverlay
		}
		if n.dirty&(dirtyPostLayout|subDirtyPostLayout) != 0 {
			flags |= subDirtyPostLayout
		}
		t.markDirty(n, flags)
		t.ids.dirty = true
	}
	wasPrivate := n.flags&flagOwnPrivate != 0
	if wasPrivate != ownPrivate {
		if ownPrivate {
			n.flags |= flagOwnPrivate
		} else {
			n.flags &^= flagOwnPrivate
		}
		n.addInhDirtyMask(inhPrivate)
		t.markDirty(n, dirtyStyle|dirtySemantics)
	}
	wasDisabled := n.flags&flagOwnDisabled != 0
	if wasDisabled != ownDisabled {
		if ownDisabled {
			n.flags |= flagOwnDisabled
		} else {
			n.flags &^= flagOwnDisabled
		}
		n.addInhDirtyMask(inhDisabled)
		t.markDirty(n, dirtyStyle|dirtySemantics)
	}
	wasFocusable := n.flags&flagFocusable != 0
	if wasFocusable != ownFocusable {
		if ownFocusable {
			n.flags |= flagFocusable
		} else {
			n.flags &^= flagFocusable
		}
		t.markDirty(n, dirtySemantics)
	}
	if (n.flags&flagIgnorePointer != 0) != rc.meta.ignorePointer {
		updateFlag(&n.flags, flagIgnorePointer, rc.meta.ignorePointer)
		t.markActiveScrollbarDirtyOnIgnorePointer(n)
	}
	if (n.flags&flagRovingActive != 0) != rc.meta.rovingActive {
		updateFlag(&n.flags, flagRovingActive, rc.meta.rovingActive)
		t.markDirty(n, dirtySummary)
	}
	if (n.flags&flagRovingExcluded != 0) != rc.meta.rovingExcluded {
		updateFlag(&n.flags, flagRovingExcluded, rc.meta.rovingExcluded)
		t.markDirty(n, dirtySummary)
	}
	if (n.flags&flagSelectionExcluded != 0) != rc.meta.selWrap.outerExcluded {
		updateFlag(&n.flags, flagSelectionExcluded, rc.meta.selWrap.outerExcluded)
		t.markDirty(n, dirtySummary|dirtyPaint|dirtySemantics)
	}
	if (n.flags&flagSelectionScope != 0) != rc.meta.selWrap.innerScope {
		updateFlag(&n.flags, flagSelectionScope, rc.meta.selWrap.innerScope)
		t.markDirty(n, dirtySummary|dirtyPaint|dirtySemantics)
	}

	hasElemInteract := elemInteract.hasInteractCallbacks()
	if n.cold == nil && !needMetaCold(rc) && ref == nil && !hasElemInteract {
		return prevText, prevTheme
	}
	c := n.ensureCold()
	c.slotIndex = rc.slotIndex
	c.hasSlotIndex = true
	c.flowPath = rc.flowPath
	c.key = rc.meta.key
	c.hasKey = rc.meta.hasKey
	c.globalKey = rc.meta.globalKey

	rowChanged := c.inEachRow != rc.inEachRow ||
		c.eachRowKey != rc.eachRowKey ||
		c.eachRowScopePos != rc.eachRowScopePos ||
		c.virtualRowKind != rc.virtualRowKind ||
		c.virtualRowIdx != rc.virtualRowIdx ||
		c.virtualRowKey != rc.virtualRowKey
	c.inEachRow = rc.inEachRow
	c.eachRowKey = rc.eachRowKey
	c.eachRowScopePos = rc.eachRowScopePos
	c.virtualRowKind = rc.virtualRowKind
	c.virtualRowIdx = rc.virtualRowIdx
	c.virtualRowKey = rc.virtualRowKey

	if rowChanged || c.explicitID != rc.meta.explicitID || !slices.Equal(c.scopeIDs, rc.meta.scopeIDs) {
		c.explicitID = rc.meta.explicitID
		c.scopeIDs = slices.Clone(rc.meta.scopeIDs)
		t.markDirty(n, dirtySemantics)
		t.ids.dirty = true
	}
	if c.ref != ref {
		if c.ref != nil {
			st.removeSeenRefIfMatch(c.ref, n.id)
		}
		c.ref = ref
		t.sem.dirty = true
	}
	st.recordSeenRef(ref, n.id)

	t.reconcileEnvScopes(n, rc.cx, rc.meta.envScopes)
	t.reconcileThemeScope(n, rc.cx, rc.meta.theme)
	syncNodeRoving(c, rc.meta)
	syncNodeSemantics(t, n, c, rc.meta.semantics)
	actionsChanged, semChanged := syncNodeInteract(
		t,
		c,
		elemInteract,
		rc.meta.pointerHandlers,
		rc.meta.contextMenuHandlers,
		rc.meta.keyDownHandlers,
		rc.meta.wheelHandlers,
		rc.meta.actionHandlers,
	)
	if actionsChanged {
		t.actionsDirty = true
	}
	if semChanged {
		t.markDirty(n, dirtySemantics)
	}
	return prevText, prevTheme
}

func (t *treeStore) markActiveScrollbarDirtyOnIgnorePointer(n *RenderNode) {
	if t.win == nil {
		return
	}
	var ids [2]NodeID
	ids[0] = t.win.scroll.hover.target.nodeID
	if t.win.scroll.drag.active() {
		ids[1] = t.win.scroll.drag.target.nodeID
	}
	for _, id := range ids {
		if !id.Valid() {
			continue
		}
		if target := t.arena.resolve(id); target != nil && target.flags&flagDead == 0 && isSameLayerDescendantOrSelf(target, n) {
			t.markDirty(target, dirtyPaint)
		}
	}
}

func envScopesUnchanged(old []nodeEnvScope, next []envScopeSpec) bool {
	if len(old) != len(next) {
		return false
	}
	for i, spec := range next {
		if old[i].scope.keyID != spec.keyID || !spec.equal(old[i].scope.val, spec.val) {
			return false
		}
	}
	return true
}

func (t *treeStore) reconcileEnvScopes(n *RenderNode, parentCx *Cx, next []envScopeSpec) {
	c := n.cold
	if c == nil && len(next) == 0 {
		return
	}
	var old []nodeEnvScope
	if c != nil {
		old = c.envScopes
	}
	tx := t.activeReactiveTx()
	if len(next) == 0 {
		if len(old) == 0 {
			return
		}
		if tx != nil {
			tx.recordEnvScope(n)
		}
		// Detach scopes before notifying so any observer inspecting the node sees the updated chain.
		c.envScopes = nil
		for _, entry := range old {
			entry.scope.dep.notifyChanged()
		}
		clear(old)
		return
	}

	curParent := parentCx.env
	if envScopesUnchanged(old, next) {
		for i := range old {
			sc := old[i].scope
			if sc.parent != curParent {
				if tx != nil {
					tx.recordEnvParent(sc)
				}
				sc.parent = curParent
			}
			old[i].equal = next[i].equal
			curParent = sc
		}
		return
	}

	if tx != nil {
		tx.recordEnvScope(n)
	}
	out := make([]nodeEnvScope, len(next))
	var removed []*sourceCore
	for i, spec := range next {
		if i < len(old) && old[i].scope.keyID == spec.keyID {
			sc := old[i].scope
			if sc.parent != curParent {
				if tx != nil {
					tx.recordEnvParent(sc)
				}
				sc.parent = curParent
			}
			if !spec.equal(sc.val, spec.val) {
				sc.val = spec.val
				sc.dep.notifyChanged()
			}
			out[i] = nodeEnvScope{scope: sc, equal: spec.equal}
			curParent = sc
			continue
		}
		if i < len(old) {
			removed = append(removed, old[i].scope.dep)
		}
		// Notify consumers reading the shadowed key from curParent (or App-level / defaultEnvDeps when unset).
		if shadowed := t.findEnvDep(curParent, spec.keyID); shadowed != nil {
			t.markDepSubscribersInSubtree(n, shadowed)
		}
		sc := &envScope{
			parent: curParent,
			keyID:  spec.keyID,
			val:    spec.val,
			dep:    &sourceCore{ownerApp: t.app},
		}
		out[i] = nodeEnvScope{scope: sc, equal: spec.equal}
		curParent = sc
	}
	for i := len(next); i < len(old); i++ {
		removed = append(removed, old[i].scope.dep)
	}
	c.envScopes = out
	for _, dep := range removed {
		dep.notifyChanged()
	}
}

func (t *treeStore) recordThemeShellTx(n *RenderNode) {
	if t != nil && t.styleTx != nil {
		t.styleTx.recordThemeShellCandidate(n)
	}
}

func (t *treeStore) reconcileThemeScope(n *RenderNode, parentCx *Cx, nextTheme *Theme) {
	c := n.cold
	if c == nil && nextTheme == nil {
		return
	}
	tx := t.activeReactiveTx()
	if nextTheme == nil {
		if c.theme == nil || c.theme.override == nil {
			return
		}
		if tx != nil {
			tx.recordThemeScope(n)
		}
		t.recordThemeShellTx(n)
		oldDep := c.theme.dep
		if c.theme.presentedOverride != nil {
			c.theme.override = nil
			c.theme.dep = nil
		} else {
			c.theme = nil
		}
		if oldDep != nil {
			oldDep.notifyChanged()
		}
		n.addInhDirtyMask(inhTheme)
		t.markDirty(n, dirtyStyle|dirtyPaint|dirtySummary)
		return
	}
	norm := normalizeTheme(nextTheme)
	if c.theme == nil {
		if tx != nil {
			tx.recordThemeScope(n)
		}
		t.recordThemeShellTx(n)
		c.theme = &themeScopeCold{
			override: norm,
			dep:      &sourceCore{ownerApp: t.app},
		}
		if parentCx != nil && parentCx.themeDep != nil {
			t.markDepSubscribersInSubtree(n, parentCx.themeDep)
		}
		n.addInhDirtyMask(inhTheme)
		t.markDirty(n, dirtyStyle|dirtyPaint|dirtySummary)
		return
	}
	if c.theme.override == nil {
		if tx != nil {
			tx.recordThemeScope(n)
		}
		t.recordThemeShellTx(n)
		c.theme.override = norm
		c.theme.dep = &sourceCore{ownerApp: t.app}
		if parentCx != nil && parentCx.themeDep != nil {
			t.markDepSubscribersInSubtree(n, parentCx.themeDep)
		}
		n.addInhDirtyMask(inhTheme)
		t.markDirty(n, dirtyStyle|dirtyPaint|dirtySummary)
		return
	}
	if *c.theme.override != *norm {
		if tx != nil {
			tx.recordThemeScope(n)
		}
		t.recordThemeShellTx(n)
		c.theme.override = norm
		if c.theme.dep != nil {
			c.theme.dep.notifyChanged()
		}
		n.addInhDirtyMask(inhTheme)
		t.markDirty(n, dirtyStyle|dirtyPaint|dirtySummary)
		return
	}
	if c.theme.presentedOverride == nil || *c.theme.presentedOverride != *c.theme.override {
		if t.styleTx != nil {
			t.styleTx.recordThemeShellCandidate(n)
		}
	}
}

func snapshotNodePrevStyle(n *RenderNode, scratch *resolvedStyle) (rs *resolvedStyle, hasRaw bool, raw Color) {
	if n == nil {
		return nil, false, Color{}
	}
	if n.hasResolvedDynStyle() {
		dyn := n.cold.dynStyle
		raw, hasRaw := presentedDynRawTextColor(n, &dyn.resolved, dyn.hasRawTextColor, dyn.lastRawTextColor)
		return &dyn.resolved, hasRaw, raw
	}
	if n.declaredStyle.spec != nil {
		rs = &n.declaredStyle.spec.core
	} else if n.cold != nil && n.cold.styleChain.s0 != nil {
		if n.cold.styleChain.s1 == nil && n.cold.styleChain.more == nil {
			rs = &n.cold.styleChain.s0.core
		} else {
			*scratch = resolvedStyle{}
			n.cold.styleChain.foldCore(scratch)
			rs = scratch
		}
	}
	if rs != nil && rs.set[0]&sTextColor != 0 {
		raw = rs.rawTextColor()
		return rs, true, raw
	}
	return rs, false, Color{}
}

func foldChainPreview(chain styleChain, scratch *resolvedStyle) (rs *resolvedStyle, hasRaw bool, raw Color) {
	if chain.s0 == nil {
		return nil, false, Color{}
	}
	if chain.s1 == nil && chain.more == nil {
		rs = &chain.s0.core
	} else {
		*scratch = resolvedStyle{}
		chain.foldCore(scratch)
		rs = scratch
	}
	if rs.set[0]&sTextColor != 0 {
		raw = rs.rawTextColor()
		return rs, true, raw
	}
	return rs, false, Color{}
}

func clearNodePaintSub(t *treeStore, n *RenderNode) {
	if sub := n.paintSubscriber(); sub != nil {
		sub.clearDeps()
	}
	if t != nil && t.styleTx != nil && t.styleTx.active && n != nil {
		delete(t.styleTx.paintAnimPool, n.id)
	}
	if t.canRecordAnimState() && n != nil {
		t.anim.clearPaintNode(n.id)
	}
}

func markNodePaintSubDirty(n *RenderNode) {
	if sub := n.paintSubscriber(); sub != nil {
		sub.state = computedDirty
	}
}

func eqResolvedStylePtr(a, b *resolvedStyle) bool {
	if a == b {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	return *a == *b
}

func (t *treeStore) markStyleDiffDirty(n *RenderNode, oldRS *resolvedStyle, oldHasRaw bool, oldRaw Color, newRS *resolvedStyle, newHasRaw bool, newRaw Color, paintRemoved bool) {
	if inh := diffInheritedMask(oldRS, oldHasRaw, oldRaw, newRS, newHasRaw, newRaw); inh != 0 {
		n.addInhDirtyMask(inh)
	}
	if paintRemoved {
		t.markDirty(n, dirtyStyle|dirtyLayout|dirtyPaint|dirtySummary)
		return
	}
	switch classifyStyleDiff(oldRS, newRS, nodeEffectiveTheme(n, t.app.Theme())) {
	case styleDiffNone, styleDiffPaintOnly:
		t.markDirty(n, dirtyStyle|dirtyPaint)
	case styleDiffSummary:
		t.markDirty(n, dirtyStyle|dirtyPaint|dirtySummary)
	default:
		t.markDirty(n, dirtyStyle|dirtyLayout|dirtyPaint|dirtySummary)
	}
}

func (t *treeStore) syncNodeStyle(n *RenderNode, chain styleChain, paint *PaintBindings, prevText Color, prevTheme *Theme) {
	selfPrevTheme := prevNodePresentedTheme(t, n, prevTheme)
	// Single-style static nodes (including semantic Theme colors) keep cold == nil.
	if chainIsStaticOnly(chain, paint) {
		nextDecl := Style{spec: chain.s0}
		hadExtra := n.cold != nil && (n.cold.styleChain.s0 != nil || n.cold.paintBindings != nil)
		if n.declaredStyle == nextDecl && !hadExtra {
			return
		}
		var oldScratch, newScratch resolvedStyle
		oldRS, oldHasRaw, oldRaw := snapshotNodePrevStyle(n, &oldScratch)
		newRS, newHasRaw, newRaw := foldChainPreview(chain, &newScratch)
		paintRemoved := n.cold != nil && n.cold.paintBindings != nil
		if paintRemoved || oldHasRaw != newHasRaw || oldRaw != newRaw || !eqResolvedStylePtr(oldRS, newRS) {
			t.recordPresentedPrevStyle(n, prevText, selfPrevTheme)
		}
		prevRingMode := oldRS.focusRingMode()
		n.declaredStyle = nextDecl
		if n.cold != nil {
			n.cold.styleChain = styleChain{}
			n.cold.paintBindings = nil
			clearNodePaintSub(t, n)
		}
		if prevRingMode != newRS.focusRingMode() && n.flags&(flagHasFocus|flagHasFocusWithin) != 0 {
			t.markFocusWithinAncestorsRingDirty(n.parentPtr)
		}
		t.markStyleDiffDirty(n, oldRS, oldHasRaw, oldRaw, newRS, newHasRaw, newRaw, paintRemoved)
		return
	}
	c := n.ensureCold()
	declChanged := n.declaredStyle != (Style{})
	chainChanged := !c.styleChain.equal(chain)
	paintChanged := paintBindingsChanged(c.paintBindings, paint)
	if !declChanged && !chainChanged && !paintChanged {
		return
	}
	var oldScratch, newScratch resolvedStyle
	oldRS, oldHasRaw, oldRaw := snapshotNodePrevStyle(n, &oldScratch)
	newRS, newHasRaw, newRaw := foldChainPreview(chain, &newScratch)
	paintRemoved := c.paintBindings != nil && paint == nil
	// Nodes with a resolved dynStyle already hold their presented baseline in
	// cold.dynStyle (untouched by replacing paintBindings), so only static-to-
	// dynamic transitions need an eager Phase-1 COW snapshot in prevMap; dynamic
	// nodes promote lazily on real visual changes via promoteSkipPaintDynEntryToPrevMap.
	paintNeedsPrev := paintChanged && !n.hasResolvedDynStyle()
	if paintNeedsPrev || declChanged || (!styleChainValueEqual(c.styleChain, chain) && (oldHasRaw != newHasRaw || oldRaw != newRaw || !eqResolvedStylePtr(oldRS, newRS))) {
		t.recordPresentedPrevStyle(n, prevText, selfPrevTheme)
	}

	n.declaredStyle = Style{}
	c.styleChain = chain
	if paintChanged {
		if paint == nil {
			c.paintBindings = nil
			clearNodePaintSub(t, n)
		} else {
			cp := *paint
			c.paintBindings = &cp
			markNodePaintSubDirty(n)
		}
	} else if declChanged || chainChanged {
		markNodePaintSubDirty(n)
	}
	if declChanged || chainChanged || paintRemoved {
		if oldRS.focusRingMode() != newRS.focusRingMode() && n.flags&(flagHasFocus|flagHasFocusWithin) != 0 {
			t.markFocusWithinAncestorsRingDirty(n.parentPtr)
		}
		t.markStyleDiffDirty(n, oldRS, oldHasRaw, oldRaw, newRS, newHasRaw, newRaw, paintRemoved)
		return
	}
	t.markDirty(n, dirtyStyle|dirtyPaint)
}

func paintBindingsChanged(a, b *PaintBindings) bool {
	if a == nil || b == nil {
		return a != b
	}
	if a.Style != nil || b.Style != nil {
		return true
	}
	return !sameSource(a.Background, b.Background) ||
		!sameSource(a.BorderColor, b.BorderColor) ||
		!sameSource(a.TextColor, b.TextColor) ||
		!sameSource(a.Opacity, b.Opacity) ||
		!sameSource(a.ScaleEffect, b.ScaleEffect) ||
		!sameSource(a.RotationEffect, b.RotationEffect)
}

func sameSource[T any](a, b Source[T]) bool {
	aNil, bNil := isNilSource(a), isNilSource(b)
	if aNil || bNil {
		return aNil && bNil
	}
	ta, tb := reflect.TypeOf(a), reflect.TypeOf(b)
	if ta != tb || !ta.Comparable() {
		return false
	}
	return any(a) == any(b)
}

func (t *treeStore) syncDivFlags(n *RenderNode, df divFlag) {
	wantScope := df&divFlagInteractionScope != 0
	if (n.flags&flagInteractionScope != 0) != wantScope {
		updateFlag(&n.flags, flagInteractionScope, wantScope)
		n.addInhDirtyMask(inhInteraction)
		t.markDirty(n, dirtyStyle)
	}
	wantInherit := df&divFlagInheritInteraction != 0
	if (n.flags&flagInheritInteraction != 0) != wantInherit {
		updateFlag(&n.flags, flagInheritInteraction, wantInherit)
		if n.flags&flagInteractionScope != 0 {
			n.addInhDirtyMask(inhInteraction)
		}
		t.markDirty(n, dirtyStyle)
	}
	wantBlock := df&divFlagBlockActivation != 0
	if (n.flags&flagBlockActivation != 0) != wantBlock {
		updateFlag(&n.flags, flagBlockActivation, wantBlock)
		t.markDirty(n, dirtySemantics)
	}
	wantExclude := df&divFlagExcludeFocus != 0
	if (n.flags&flagOwnFocusExcluded != 0) != wantExclude {
		updateFlag(&n.flags, flagOwnFocusExcluded, wantExclude)
		n.addInhDirtyMask(inhFocusExcluded)
		t.markDirty(n, dirtyStyle)
	}
}

func (t *treeStore) reconcileDiv(st *phase1State, elem *DivElement, rc reconcileContext) *RenderNode {
	node, migrated := t.matchCandidate(st, &rc, kindDiv, nil, nil)
	created := node == nil
	if created {
		node = st.allocNode(kindDiv)
	}
	nodePrevText, nodePrevTheme := t.applyNodeCommon(st, node, rc, elem.ref, elem.private, elem.disabled, elem.focusable, elem.interact, migrated)
	childPrevText := prevNodeEffectiveRawTextColor(t, node, nodePrevText)
	childPrevTheme := prevNodePresentedTheme(t, node, nodePrevTheme)
	t.syncDivFlags(node, elem.flags)
	t.syncDivScrollConfig(st, node, elem.interact)
	t.syncDivObserverConfig(node, elem.interact)
	if created {
		t.markDirty(node, dirtyStyle|dirtyLayout|dirtyPaint|dirtySemantics|dirtySummary)
	}
	t.syncNodeStyle(node, elem.style, elem.paint, nodePrevText, nodePrevTheme)
	oldChildren := node.children
	if len(elem.children) > 0 || len(oldChildren) > 0 {
		childCx := childCxForNode(rc.cx, node)
		newChildren := t.reconcileContainerChildren(st, node, childCx, elem.children, oldChildren, migrated || rc.parentMigrated, rc.nodePath, childPrevText, childPrevTheme)
		if !slices.Equal(oldChildren, newChildren) {
			t.markDirty(node, dirtyLayout|dirtyPaint|dirtySemantics|dirtySummary)
		}
		node.children = newChildren
	} else if node.cold != nil && len(node.cold.eachMap) > 0 {
		clear(node.cold.eachMap)
		node.cold.eachMap = nil
	}
	node.dirty &^= dirtyReconcile | subDirtyReconcile
	return node
}

func (t *treeStore) reconcileCanvas(st *phase1State, elem *CanvasElement, rc reconcileContext) *RenderNode {
	node, migrated := t.matchCandidate(st, &rc, kindCanvas, nil, nil)
	created := node == nil
	if created {
		node = st.allocNode(kindCanvas)
	}
	nodePrevText, nodePrevTheme := t.applyNodeCommon(st, node, rc, elem.ref, elem.private, elem.disabled, elem.focusable, elem.interact, migrated)
	if created {
		t.markDirty(node, dirtyStyle|dirtyLayout|dirtyPaint|dirtySemantics|dirtySummary)
	}
	t.syncNodeStyle(node, elem.style, elem.paint, nodePrevText, nodePrevTheme)

	c := node.ensureCold()
	cc := c.canvas
	if cc == nil {
		cc = &canvasCold{}
		c.canvas = cc
	}
	oldHadFn := cc.paintFn != nil
	newHasFn := elem.paintFn != nil
	cc.paintFn = elem.paintFn
	if !created {
		if oldHadFn || newHasFn {
			t.markDirty(node, dirtyPaint)
			if cc.sub != nil {
				cc.sub.state = computedDirty
			}
		}
		if !newHasFn {
			if cc.sub != nil {
				cc.sub.clearDeps()
			}
			if t.canRecordAnimState() {
				t.anim.clearCanvasNode(node.id)
			}
		}
	}
	node.dirty &^= dirtyReconcile | subDirtyReconcile
	return node
}

func (t *treeStore) syncDivScrollConfig(st *phase1State, node *RenderNode, di *divInteract) {
	var cfg *divScrollConfig
	if di != nil {
		cfg = di.scroll
	}
	if cfg.isEmpty() {
		if sc := node.scrollCold(); sc != nil {
			st.setNodeScrollController(sc, node.id, nil)
			sc.onScroll = nil
			sc.stickToBottom = false
			sc.chain = ScrollChainPropagate
		}
		return
	}
	st.checkScrollControllerAvailable(cfg.controller, node.id)
	sc := node.ensureScrollCold()
	st.setNodeScrollController(sc, node.id, cfg.controller)
	sc.onScroll = cfg.onScroll
	sc.stickToBottom = cfg.stickToBottom
	if cfg.hasScrollChain {
		sc.chain = cfg.chain
	} else {
		sc.chain = ScrollChainPropagate
	}
}

func (t *treeStore) reconcileScrollView(st *phase1State, elem *ScrollViewElement, rc reconcileContext) *RenderNode {
	node, migrated := t.matchCandidate(st, &rc, kindScrollView, nil, nil)
	created := node == nil
	if created {
		node = st.allocNode(kindScrollView)
	}
	st.checkScrollControllerAvailable(elem.spec.Controller, node.id)
	var di *divInteract
	if elem.onWheel != nil {
		local := divInteract{onWheel: elem.onWheel}
		di = &local
	}
	nodePrevText, nodePrevTheme := t.applyNodeCommon(st, node, rc, elem.ref, elem.private, elem.disabled, elem.focusable, di, migrated)
	childPrevText := prevNodeEffectiveRawTextColor(t, node, nodePrevText)
	childPrevTheme := prevNodePresentedTheme(t, node, nodePrevTheme)
	sc := node.ensureScrollCold()
	axisChanged := sc.axis != elem.spec.Axis
	normNewX := normalizeScrollbarVisibility(elem.spec.ScrollbarX)
	normNewY := normalizeScrollbarVisibility(elem.spec.ScrollbarY)
	visChanged := normalizeScrollbarVisibility(sc.scrollbarX) != normNewX ||
		normalizeScrollbarVisibility(sc.scrollbarY) != normNewY
	sc.axis = elem.spec.Axis
	st.setNodeScrollController(sc, node.id, elem.spec.Controller)
	sc.chain = elem.spec.Chain
	sc.scrollbarX = normNewX
	sc.scrollbarY = normNewY
	sc.stickToBottom = elem.spec.StickToBottom
	sc.onScroll = elem.spec.OnScroll
	if created {
		t.markDirty(node, dirtyStyle|dirtyLayout|dirtyPaint|dirtySemantics|dirtySummary)
	} else if axisChanged {
		t.markDirty(node, dirtyStyle|dirtyLayout|dirtyPaint|dirtySummary)
	} else if visChanged {
		t.markDirty(node, dirtyPaint)
	}
	t.syncNodeStyle(node, elem.style, elem.paint, nodePrevText, nodePrevTheme)
	childCx := childCxForNode(rc.cx, node)
	t.replaceSingleChild(st, node, childCx, elem.spec.Child, migrated || rc.parentMigrated, rc.nodePath, childPrevText, childPrevTheme)
	node.dirty &^= dirtyReconcile | subDirtyReconcile
	return node
}

func (t *treeStore) reconcileVirtualScroll(st *phase1State, elem *VirtualScrollElement, rc reconcileContext) *RenderNode {
	node, migrated := t.matchCandidate(st, &rc, kindVirtualScroll, nil, nil)
	created := node == nil
	if created {
		node = st.allocNode(kindVirtualScroll)
	}
	st.checkScrollControllerAvailable(elem.spec.Controller, node.id)
	var di *divInteract
	if elem.onWheel != nil {
		local := divInteract{onWheel: elem.onWheel}
		di = &local
	}
	nodePrevText, nodePrevTheme := t.applyNodeCommon(st, node, rc, elem.ref, elem.private, elem.disabled, elem.focusable, di, migrated)
	sc := node.ensureScrollCold()
	vc := node.ensureVirtualCold()
	normAxis, rawAxisInvalid := normalizeVirtualScrollAxis(elem.spec.Axis)
	axisChanged := sc.axis != normAxis
	normNewX := normalizeScrollbarVisibility(elem.spec.ScrollbarX)
	normNewY := normalizeScrollbarVisibility(elem.spec.ScrollbarY)
	visChanged := normalizeScrollbarVisibility(sc.scrollbarX) != normNewX ||
		normalizeScrollbarVisibility(sc.scrollbarY) != normNewY
	sc.axis = normAxis
	st.setNodeScrollController(sc, node.id, elem.spec.Controller)
	sc.chain = elem.spec.Chain
	sc.scrollbarX = normNewX
	sc.scrollbarY = normNewY
	sc.stickToBottom = elem.spec.StickToBottom
	sc.onScroll = elem.spec.OnScroll

	vc.itemCount = elem.spec.ItemCount
	vc.itemExtent = elem.spec.ItemExtent
	vc.itemExtentAt = elem.spec.ItemExtentAt
	vc.dataVersion = elem.spec.DataVersion
	vc.overscan = clampVirtualOverscan(elem.spec.Overscan)
	vc.itemKey = elem.spec.ItemKey
	vc.buildItem = elem.spec.BuildItem
	vc.pinFocused = elem.spec.PinFocused
	vc.rawAxisInvalid = rawAxisInvalid
	vc.specDirty = true

	var extraDirty dirtyFlags
	if created {
		extraDirty = dirtyStyle | dirtyLayout | dirtyPaint | dirtySemantics | dirtySummary
	} else if axisChanged {
		extraDirty = dirtyStyle | dirtyLayout | dirtyPaint | dirtySummary
	} else if visChanged {
		extraDirty = dirtyPaint
	}
	t.markVirtualScrollDirty(node, extraDirty, vsDirtyBuild)
	t.syncNodeStyle(node, elem.style, elem.paint, nodePrevText, nodePrevTheme)
	node.dirty &^= dirtyReconcile | subDirtyReconcile
	return node
}

func (t *treeStore) reconcileText(st *phase1State, elem *TextElement, rc reconcileContext) *RenderNode {
	node, migrated := t.matchCandidate(st, &rc, kindText, nil, nil)
	if node == nil {
		node = st.allocNode(kindText)
	}
	nodePrevText, nodePrevTheme := t.applyNodeCommon(st, node, rc, elem.ref, elem.private, false, false, nil, migrated)
	if (node.flags&flagSelectableText != 0) != elem.selectable {
		updateFlag(&node.flags, flagSelectableText, elem.selectable)
		t.markDirty(node, dirtySummary|dirtyPaint|dirtySemantics)
	}
	c := node.ensureCold()
	if len(elem.spans) == 0 {
		t.reconcilePlainTextCold(st, node, c, elem.content)
	} else {
		t.reconcileRichTextCold(st, node, c, elem.content, elem.spans)
	}
	t.syncNodeStyle(node, elem.style, elem.paint, nodePrevText, nodePrevTheme)
	node.dirty &^= dirtyReconcile | subDirtyReconcile
	return node
}

func (t *treeStore) syncEditableScrollConfig(st *phase1State, node *RenderNode, spec EditableTextSpec) {
	if spec.ScrollController == nil && spec.OnScroll == nil && spec.ScrollChain == ScrollChainPropagate {
		if sc := node.scrollCold(); sc != nil {
			st.setNodeScrollController(sc, node.id, nil)
			sc.onScroll = nil
			sc.chain = ScrollChainPropagate
		}
		return
	}
	sc := node.ensureScrollCold()
	st.setNodeScrollController(sc, node.id, spec.ScrollController)
	sc.onScroll = spec.OnScroll
	sc.chain = spec.ScrollChain
}

func (t *treeStore) reconcileEditableText(st *phase1State, elem *EditableTextElement, rc reconcileContext) *RenderNode {
	if elem.spec.State == nil {
		panic(errNilTextFieldState)
	}
	checkOwnerMatch(elem.spec.State.ownerApp, t.app, "EditableText")
	if t.textFieldStateOwnerConflict(elem.spec.State) {
		panic(errDupTextFieldState)
	}
	if elem.spec.Controlled.Mode > ControlledTextExternal {
		panic(errInvalidControlledTextMode)
	}
	if elem.spec.Controlled.Mode != ControlledTextNone && !utf8.ValidString(elem.spec.Controlled.Text) {
		panic(errInvalidUTF8Text)
	}
	if elem.spec.LineLimits.isMulti() && (elem.spec.Secure || (rc.meta.semantics != nil && rc.meta.semantics.secure)) {
		panic(errSecureMultiLine)
	}
	node, migrated := t.matchCandidate(st, &rc, kindEditableText, nil, nil)
	if node == nil {
		st.checkTextStateAvailable(elem.spec.State, 0)
		node = st.allocNode(kindEditableText)
	}
	st.checkTextStateAvailable(elem.spec.State, node.id)
	st.checkScrollControllerAvailable(elem.spec.ScrollController, node.id)
	nodePrevText, nodePrevTheme := t.applyNodeCommon(st, node, rc, elem.ref, elem.private, elem.disabled, true, elem.interact, migrated)
	st.recordSeenTextState(elem.spec.State, node.id)
	t.syncEditableScrollConfig(st, node, elem.spec)
	c := node.ensureCold()
	if c.editable == nil {
		c.editable = &editableCold{state: elem.spec.State, spec: elem.spec}
		t.editableNeedsResolve = true
		t.markDirty(node, dirtyStyle|dirtyLayout|dirtyPaint|dirtySemantics|dirtySummary)
	} else {
		ec := c.editable
		stateSwapped := ec.state != elem.spec.State
		prevMulti := ec.effectiveMultiLine()
		limitsChanged := ec.spec.LineLimits != elem.spec.LineLimits
		placeholderChanged := ec.spec.Placeholder != elem.spec.Placeholder
		readOnlyChanged := ec.spec.ReadOnly != elem.spec.ReadOnly
		ec.spec = elem.spec
		if stateSwapped {
			st.removeSeenTextStateIfMatch(ec.state, node.id)
			ec.state = elem.spec.State
			ec.proj = editableFrameProjection{}
			// Symmetrically reset committedScrollX, preferredX, and vertical scroll offset on both main and Oracle trees.
			ec.committedScrollX = 0
			ec.frameScrollX = 0
			ec.clearPreferredX()
			if sc := node.scrollCold(); sc != nil && sc.offset != (Point{}) {
				sc.offset = Point{}
				t.markScrollOffsetDirty(node)
			}
			ec.clearLayoutCache()
			ec.resolved = false
			ec.resolvedSig = editableResolvedSig{}
			if t.layout != nil && node.layoutID != invalidLayoutID {
				t.layout.MarkDirty(node.layoutID)
			}
			t.editableNeedsResolve = true
			t.markDirty(node, dirtyStyle|dirtyLayout|dirtyPaint|dirtySemantics|dirtySummary)
			if !t.arena.isVerifyArena && t.win != nil {
				t.win.ime.queryCache.clear()
				t.win.markIMESyncDirty()
			}
		} else if limitsChanged {
			ec.clearPreferredX()
			if elem.spec.LineLimits.isMulti() {
				ec.committedScrollX = 0
				ec.frameScrollX = 0
			}
			ec.clearLayoutCache()
			ec.resolved = false
			if t.layout != nil && node.layoutID != invalidLayoutID {
				t.layout.MarkDirty(node.layoutID)
			}
			t.editableNeedsResolve = true
			t.markDirty(node, dirtyStyle|dirtyLayout|dirtyPaint|dirtySemantics|dirtySummary)
			if !t.arena.isVerifyArena && t.win != nil && prevMulti != ec.effectiveMultiLine() {
				t.win.invalidateIMEForNodeConfigChange(t, node.id)
			}
		} else if placeholderChanged {
			ec.clearLayoutCache()
			ec.resolved = false
			if t.layout != nil && node.layoutID != invalidLayoutID {
				t.layout.MarkDirty(node.layoutID)
			}
			t.editableNeedsResolve = true
			t.markDirty(node, dirtyLayout|dirtyPaint|dirtySemantics|dirtySummary)
		} else if readOnlyChanged {
			t.imeNeedsResolve = true
			t.markDirty(node, dirtyPaint|dirtySemantics)
		}
	}
	c.editable.syncSecureDeclaration(t, node)
	c.editable.refreshControlledProjection(t, node)
	t.syncNodeStyle(node, elem.style, elem.paint, nodePrevText, nodePrevTheme)
	node.dirty &^= dirtyReconcile | subDirtyReconcile
	return node
}

func (t *treeStore) scheduleMigratedScopeEffects(n *RenderNode) {
	if n == nil || n.cold == nil || n.cold.comp == nil || (t.app != nil && t.app.isVerifyReadOnly()) {
		return
	}
	for _, eff := range n.cold.comp.effects {
		if !eff.isEligibleForInvalidation() || !eff.readsScope {
			continue
		}
		t.invalidateTreeEffect(eff)
	}
}

func (t *treeStore) createSlotRecordingOracle(st *phase1State, elem mountedElement, gk GlobalKey, nodePath string, compType, propsType reflect.Type) *componentSlot {
	record := t.app != nil && !t.app.isVerifyReadOnly() && st.oracle != nil && st.oracle.tape != nil && !st.oracle.tape.replayOnly
	if !record {
		return elem.createSlot(t.app)
	}
	var slot *componentSlot
	var initPanic any
	func() {
		defer func() {
			if r := recover(); r != nil {
				initPanic = r
			}
		}()
		slot = elem.createSlot(t.app)
	}()
	if initPanic != nil {
		if !isUncatchablePanic(initPanic) {
			st.oracle.tape.recordComponent(gk, nodePath, oracleCompEntry{
				compType:  compType,
				propsType: propsType,
				initPanic: initPanic,
			})
		}
		panic(initPanic)
	}
	st.oracle.tape.recordComponent(gk, nodePath, oracleCompEntry{
		compType:  compType,
		propsType: propsType,
		slot:      slot,
	})
	return slot
}

func (t *treeStore) reconcileComponent(st *phase1State, elem mountedElement, rc reconcileContext) *RenderNode {
	compType := elem.mountedType()
	propsType := elem.mountedPropsType()
	node, migrated := t.matchCandidate(st, &rc, kindComponent, compType, propsType)
	verifyRO := t.app != nil && t.app.isVerifyReadOnly()
	created := false
	if node == nil {
		var slot *componentSlot
		if verifyRO && st.oracle != nil {
			entry, ok := consumeOracleCompEntry(st.oracle.tape, rc.meta.globalKey, rc.nodePath, compType, propsType)
			if !ok {
				panic(oracleMismatchError{msg: fmt.Sprintf("missing or mismatched recorded component slot at path %q (globalKey=%v, comp=%v, props=%v)", rc.nodePath, rc.meta.globalKey, compType, propsType)})
			}
			if entry.initPanic != nil {
				panic(entry.initPanic)
			}
			slot = &componentSlot{
				comp:      entry.slot.comp,
				propsSlot: entry.slot.propsSlot,
				origin:    entry.slot,
			}
		} else {
			// Initialize slot before allocating RenderNode so Init panics leave zero arena orphans.
			slot = t.createSlotRecordingOracle(st, elem, rc.meta.globalKey, rc.nodePath, compType, propsType)
		}
		node = st.allocNode(kindComponent)
		c := node.ensureCold()
		c.comp = slot
		c.comp.ownerTree = t
		c.comp.ownerNodeID = node.id
		c.compType = compType
		c.propsType = propsType
		c.buildSub = &nodeSubscriber{
			tree:   t,
			nodeID: node.id,
			state:  computedDirty,
		}
		st.pendingMount = append(st.pendingMount, node)
		created = true
	}
	nodePrevText, nodePrevTheme := t.applyNodeCommon(st, node, rc, nil, false, false, false, nil, migrated)
	childPrevText := prevNodeEffectiveRawTextColor(t, node, nodePrevText)
	childPrevTheme := prevNodePresentedTheme(t, node, nodePrevTheme)
	if created {
		t.markDirty(node, dirtyStyle|dirtyLayout|dirtyPaint|dirtySemantics|dirtySummary)
	}
	if verifyRO {
		if node.cold.comp.propsSlot != nil {
			elem.applyVerifyProps(node.cold.comp, t.app.verifyCtx)
		}
	} else if !created {
		if elem.updateSlotProps(node.cold.comp) {
			if tx := t.activeReactiveTx(); tx != nil {
				tx.recordPropsOwnerNode(node.cold.comp.propsSlot, node.id)
			}
		}
		if migrated || rc.parentMigrated {
			t.scheduleMigratedScopeEffects(node)
		}
	}
	childCx := childCxForNode(rc.cx, node)
	if t.needsBodyRebuild(node, created, migrated, rc.parentMigrated) {
		t.rebuildComponentBody(st, node, childCx, migrated || rc.parentMigrated, rc.nodePath, childPrevText, childPrevTheme)
		return node
	}
	if node.dirty&subDirtyReconcile != 0 {
		skipCx := *childCx
		skipCx.readTarget = nil
		t.reconcileExistingSubtree(st, node, &skipCx, rc.nodePath, childPrevText, childPrevTheme)
		node.dirty &^= dirtyReconcile | subDirtyReconcile
		return node
	}
	t.markExistingActive(st, node, rc.nodePath)
	return node
}

func (t *treeStore) rebuildComponentBody(st *phase1State, n *RenderNode, childCx *Cx, parentMigrated bool, nodePath string, prevText Color, prevTheme *Theme) {
	c := n.cold
	sub := c.buildSub
	rec := sub.beginRecord()
	committed := false
	defer func() {
		if !committed {
			sub.abortRecord()
		}
	}()
	compCx := *childCx
	compCx.readTarget = rec
	compCx.scope = c.comp
	el := t.invokeComponentBuild(sub, c.comp.comp, &compCx)
	t.replaceSingleChild(st, n, &compCx, el, parentMigrated, nodePath, prevText, prevTheme)
	sub.commitRecord()
	if t.canRecordAnimState() {
		t.anim.setReconcileMoving(n.id, rec.stillMoving)
		t.anim.setDelayWake(n.id, delaySlotReconcile, rec.delayWakeAt)
	}
	committed = true
	n.dirty &^= dirtyReconcile | subDirtyReconcile
}

func (t *treeStore) reconcileFunc(st *phase1State, elem *funcElement, rc reconcileContext) *RenderNode {
	node, migrated := t.matchCandidate(st, &rc, kindFunc, nil, nil)
	created := node == nil
	if created {
		node = st.allocNode(kindFunc)
		c := node.ensureCold()
		c.buildSub = &nodeSubscriber{
			tree:   t,
			nodeID: node.id,
			state:  computedDirty,
		}
	}
	nodePrevText, nodePrevTheme := t.applyNodeCommon(st, node, rc, nil, false, false, false, nil, migrated)
	childPrevText := prevNodeEffectiveRawTextColor(t, node, nodePrevText)
	childPrevTheme := prevNodePresentedTheme(t, node, nodePrevTheme)
	if created {
		t.markDirty(node, dirtyStyle|dirtyLayout|dirtyPaint|dirtySemantics|dirtySummary)
	}
	node.ensureCold().buildFn = elem.fn
	childCx := childCxForNode(rc.cx, node)
	t.rebuildFuncBody(st, node, childCx, migrated || rc.parentMigrated, rc.nodePath, childPrevText, childPrevTheme)
	return node
}

func (t *treeStore) needsBodyRebuild(n *RenderNode, created, migrated, parentMigrated bool) bool {
	if created || migrated || parentMigrated || n.dirty&dirtyReconcile != 0 {
		return true
	}
	return n.cold.buildSub.needsRun(t.app)
}

func (t *treeStore) rebuildFuncBody(st *phase1State, n *RenderNode, childCx *Cx, parentMigrated bool, nodePath string, prevText Color, prevTheme *Theme) {
	c := n.cold
	sub := c.buildSub
	rec := sub.beginRecord()
	committed := false
	defer func() {
		if !committed {
			sub.abortRecord()
		}
	}()
	fnCx := *childCx
	fnCx.readTarget = rec
	el := t.invokeFuncBuild(sub, c.buildFn, &fnCx)
	t.replaceSingleChild(st, n, &fnCx, el, parentMigrated, nodePath, prevText, prevTheme)
	sub.commitRecord()
	if t.canRecordAnimState() {
		t.anim.setReconcileMoving(n.id, rec.stillMoving)
		t.anim.setDelayWake(n.id, delaySlotReconcile, rec.delayWakeAt)
	}
	committed = true
	n.dirty &^= dirtyReconcile | subDirtyReconcile
}

func (t *treeStore) replaceSingleChild(st *phase1State, parent *RenderNode, bodyCx *Cx, el Element, parentMigrated bool, parentPath string, prevText Color, prevTheme *Theme) {
	oldChildren := parent.children
	var used []bool
	if len(oldChildren) > 0 {
		used = make([]bool, len(oldChildren))
	}
	childRC := reconcileContext{
		cx:                     bodyCx,
		parent:                 parent,
		candidates:             oldChildren,
		used:                   used,
		parentMigrated:         parentMigrated,
		parentPath:             parentPath,
		prevInheritedTextColor: prevText,
		prevPresentedTheme:     prevTheme,
	}
	newChild := t.reconcileSingleRoot(st, el, childRC)
	for ci, cand := range oldChildren {
		if cand == nil || used[ci] {
			continue
		}
		if _, active := st.activeNodes[cand.id]; active {
			continue
		}
		st.queueSubtreeDetach(cand)
	}
	changed := (newChild == nil && len(oldChildren) != 0) ||
		(newChild != nil && (len(oldChildren) != 1 || oldChildren[0] != newChild))
	if newChild != nil {
		newChild.parentPtr = parent
		if changed {
			parent.children = []*RenderNode{newChild}
		}
	} else {
		parent.children = nil
	}
	if changed {
		t.markDirty(parent, dirtyLayout|dirtyPaint|dirtySemantics|dirtySummary)
	}
}

func (t *treeStore) reconcileErrorBoundary(st *phase1State, elem *ErrorBoundaryElement, rc reconcileContext) *RenderNode {
	node, migrated := t.matchCandidate(st, &rc, kindErrorBoundary, nil, nil)
	created := node == nil
	if created {
		node = st.allocNode(kindErrorBoundary)
		c := node.ensureCold()
		c.boundary = &errorBoundaryCold{}
		c.buildSub = &nodeSubscriber{
			tree:   t,
			nodeID: node.id,
			state:  computedDirty,
		}
	}
	nodePrevText, nodePrevTheme := t.applyNodeCommon(st, node, rc, nil, false, false, false, nil, migrated)
	childPrevText := prevNodeEffectiveRawTextColor(t, node, nodePrevText)
	childPrevTheme := prevNodePresentedTheme(t, node, nodePrevTheme)
	if created {
		t.markDirty(node, dirtyStyle|dirtyLayout|dirtyPaint|dirtySemantics|dirtySummary)
	}
	b := node.boundaryCold()
	b.build = elem.build
	b.fallback = elem.fallback
	b.onError = elem.onError
	resetChanged := resolveBoundaryResetChanged(t, st, b, elem, created, rc.meta.globalKey, rc.nodePath)
	b.resetKey = elem.resetKey
	b.hasResetKey = elem.hasResetKey
	if resetChanged && b.failed {
		b.failed = false
		b.err = nil
		if node.cold.buildSub != nil {
			node.cold.buildSub.state = computedDirty
		}
		t.markDirty(node, dirtyReconcile|dirtyStyle|dirtyLayout|dirtyPaint|dirtySemantics|dirtySummary)
		node.addInhDirtyMask(inhFallback)
		t.ids.dirty = true
	}
	childCx := childCxForNode(rc.cx, node)
	propMigrated := migrated || rc.parentMigrated
	if !b.failed {
		t.rebuildBoundaryBody(st, node, childCx, propMigrated, rc.nodePath, childPrevText, childPrevTheme)
		return node
	}
	t.reconcileBoundaryFallback(st, node, childCx, b.err, propMigrated, rc.nodePath, childPrevText, childPrevTheme)
	return node
}

func resolveBoundaryResetChanged(
	t *treeStore,
	st *phase1State,
	b *errorBoundaryCold,
	elem *ErrorBoundaryElement,
	created bool,
	gk GlobalKey,
	nodePath string,
) bool {
	if created {
		return false
	}
	verifyRO := t.app != nil && t.app.isVerifyReadOnly()
	if verifyRO {
		changed := b.hasResetKey != elem.hasResetKey || (elem.hasResetKey && !oracleValuesEqual(b.resetKey, elem.resetKey))
		if !changed && b.failed && elem.hasResetKey && b.hasResetKey &&
			st.oracle != nil && st.oracle.tape != nil && st.oracle.tape.consumeForcedReset(gk, nodePath) {
			return true
		}
		return changed
	}
	changed := b.hasResetKey != elem.hasResetKey || (elem.hasResetKey && !valuesEqual(b.resetKey, elem.resetKey))
	if changed && b.failed && elem.hasResetKey && b.hasResetKey &&
		oracleValuesEqual(b.resetKey, elem.resetKey) &&
		st.oracle != nil && st.oracle.tape != nil && !st.oracle.tape.replayOnly {
		st.oracle.tape.recordForcedReset(gk, nodePath)
	}
	return changed
}

func (t *treeStore) rebuildBoundaryBody(st *phase1State, n *RenderNode, childCx *Cx, parentMigrated bool, nodePath string, prevText Color, prevTheme *Theme) {
	t.callInBoundary(st, n, childCx, nodePath, func() {
		t.rebuildBoundaryBodyInner(st, n, childCx, parentMigrated, nodePath, prevText, prevTheme)
	})
}

func (t *treeStore) rebuildBoundaryBodyInner(st *phase1State, n *RenderNode, childCx *Cx, parentMigrated bool, nodePath string, prevText Color, prevTheme *Theme) {
	b := n.boundaryCold()
	sub := n.cold.buildSub
	rec := sub.beginRecord()
	committed := false
	defer func() {
		if !committed {
			sub.abortRecord()
		}
	}()
	bodyCx := *childCx
	bodyCx.readTarget = rec
	var el Element
	if b.build != nil {
		el = t.invokeFuncBuild(sub, b.build, &bodyCx)
	}
	t.replaceSingleChild(st, n, &bodyCx, el, parentMigrated, nodePath, prevText, prevTheme)
	sub.commitRecord()
	if t.canRecordAnimState() {
		t.anim.setReconcileMoving(n.id, rec.stillMoving)
		t.anim.setDelayWake(n.id, delaySlotReconcile, rec.delayWakeAt)
	}
	committed = true
	n.dirty &^= dirtyReconcile | subDirtyReconcile
}

func (t *treeStore) boundarySubNeedsRun(st *phase1State, n *RenderNode, b *errorBoundaryCold) (needs bool) {
	if n.dirty&dirtyReconcile != 0 || n.cold.buildSub == nil {
		return false
	}
	oldChildren := slices.Clone(n.children)
	claimMark := len(st.claimedOrder)
	mountMark := len(st.pendingMount)
	errMark := len(st.pendingBoundaryErrors)
	defer func() {
		if r := recover(); r != nil {
			t.rollbackBoundarySubtree(st, n, oldChildren, claimMark, mountMark, errMark)
			if isUncatchablePanic(r) {
				panic(r)
			}
			panic(wrapBoundaryDoubleError(b.err, recoveredToError(r)))
		}
	}()
	return n.cold.buildSub.needsRun(t.app)
}

func (t *treeStore) reconcileBoundaryFallback(st *phase1State, bn *RenderNode, childCx *Cx, err error, parentMigrated bool, nodePath string, prevText Color, prevTheme *Theme) {
	b := bn.boundaryCold()
	sub := bn.cold.buildSub
	oldChildren := slices.Clone(bn.children)
	claimMark := len(st.claimedOrder)
	mountMark := len(st.pendingMount)
	errMark := len(st.pendingBoundaryErrors)
	rec := sub.beginRecord()
	committed := false
	defer func() {
		r := recover()
		if !committed {
			sub.abortRecord()
		}
		if r != nil {
			t.rollbackBoundarySubtree(st, bn, oldChildren, claimMark, mountMark, errMark)
			if isUncatchablePanic(r) {
				panic(r)
			}
			panic(wrapBoundaryDoubleError(err, recoveredToError(r)))
		}
	}()
	fbCx := *childCx
	fbCx.readTarget = rec
	var el Element
	if b.fallback != nil {
		el = t.invokeBoundaryFallback(sub, b.fallback, err, bn.ensureRetryFn(t))
	}
	t.replaceSingleChild(st, bn, &fbCx, el, parentMigrated, nodePath, prevText, prevTheme)
	sub.commitRecord()
	if t.canRecordAnimState() {
		t.anim.setReconcileMoving(bn.id, rec.stillMoving)
		t.anim.setDelayWake(bn.id, delaySlotReconcile, rec.delayWakeAt)
	}
	committed = true
	bn.dirty &^= dirtyReconcile | subDirtyReconcile
}

func (t *treeStore) callInBoundary(st *phase1State, bn *RenderNode, childCx *Cx, nodePath string, fn func()) {
	oldChildren := slices.Clone(bn.children)
	claimMark := len(st.claimedOrder)
	mountMark := len(st.pendingMount)
	detachMark := len(st.detachedRoots)
	errMark := len(st.pendingBoundaryErrors)
	prevCascade := st.cascadeDepth
	var caught any
	failed := false
	func() {
		defer func() {
			if r := recover(); r != nil {
				caught = r
				failed = true
			}
		}()
		fn()
	}()
	if !failed {
		return
	}
	if isUncatchablePanic(caught) {
		panic(caught)
	}
	err := recoveredToError(caught)
	b := bn.boundaryCold()
	var meta purgedFaultMeta
	var survivingHostOvID NodeID
	if !b.failed && enclosingOverlay(bn) != nil {
		survivingHostOvID = enclosingOverlayID(bn)
		collectDirectOwnedPurgedFaultMeta(oldChildren, bn, &meta)
		collectDirectOwnedPurgedFaultMeta(bn.children, bn, &meta)
		collectPurgedFaultMeta(st.claimedOrder[claimMark:], bn.id, nil, &meta)
		for _, r := range st.detachedRoots[detachMark:] {
			if r != nil && r != bn && isDescendantOrSelf(r, bn) {
				collectPurgedFaultMeta([]*RenderNode{r}, bn.id, st.activeNodes, &meta)
			}
		}
	}
	t.rollbackBoundarySubtree(st, bn, oldChildren, claimMark, mountMark, errMark)
	if b.failed {
		panic(wrapBoundaryDoubleError(b.err, err))
	}
	if st.cascadeDepth >= maxErrorRecoveryRounds {
		panic(err)
	}
	b.failed = true
	b.err = err
	if survivingHostOvID.Valid() {
		remapPurgedHosts(meta.deadOverlayIDs, survivingHostOvID, st.purgedRefHosts, st.purgedNodeHosts)
		recordPurgedHostEntries(meta.refs, meta.nodeIDs, survivingHostOvID, &st.purgedRefHosts, &st.purgedNodeHosts)
	}
	if st.onBoundaryError != nil && b.onError != nil {
		st.pendingBoundaryErrors = append(st.pendingBoundaryErrors, stagedBoundaryError{
			nodeID: bn.id,
			fn:     b.onError,
			err:    err,
		})
	}
	t.markDirty(bn, dirtyStyle|dirtyLayout|dirtyPaint|dirtySemantics|dirtySummary)
	bn.addInhDirtyMask(inhAll)
	t.ids.dirty = true
	if childCx == nil {
		base := st.baseCx
		if base == nil {
			base = t.baseCx()
		}
		childCx = t.buildNodeCx(bn, base)
	}
	st.cascadeDepth++
	fbPrevText := prevNodeEffectiveRawTextColor(t, bn, nodePresentedInheritedRawTextColor(t, bn))
	fbPrevTheme := nodePresentedTheme(t, bn)
	t.reconcileBoundaryFallback(st, bn, childCx, err, false, nodePath, fbPrevText, fbPrevTheme)
	st.cascadeDepth = prevCascade
}

func (t *treeStore) rollbackBoundarySubtree(st *phase1State, bn *RenderNode, oldChildren []*RenderNode, claimMark, mountMark, errMark int) {
	if errMark < len(st.pendingBoundaryErrors) {
		clear(st.pendingBoundaryErrors[errMark:])
		st.pendingBoundaryErrors = st.pendingBoundaryErrors[:errMark]
	}
	if mountMark < len(st.pendingMount) {
		clear(st.pendingMount[mountMark:])
		st.pendingMount = st.pendingMount[:mountMark]
	}
	if claimMark < len(st.claimedOrder) {
		for i := len(st.claimedOrder) - 1; i >= claimMark; i-- {
			u := st.claimedOrder[i]
			if u == nil || u == bn {
				continue
			}
			rollbackBoundaryClaimedNode(st, u)
		}
		clear(st.claimedOrder[claimMark:])
		st.claimedOrder = st.claimedOrder[:claimMark]
	}
	for _, old := range oldChildren {
		t.releaseFailedSubtree(st, old, bn)
	}
	bn.children = nil
}

func rollbackBoundaryClaimedNode(st *phase1State, u *RenderNode) {
	delete(st.activeNodes, u.id)
	if gk := u.globalKey(); gk.Valid() {
		st.recordGlobalKeyTombstone(gk)
	}
	if u.cold != nil && u.cold.ref != nil {
		st.removeSeenRefIfMatch(u.cold.ref, u.id)
	}
	if os := nodeOverflowState(u); os != nil {
		st.removeSeenOverflowStateIfMatch(os, u.id)
	}
	if s := nodeTextFieldState(u); s != nil {
		st.removeSeenTextStateIfMatch(s, u.id)
	}
	if ctrl := nodeScrollController(u); ctrl != nil {
		st.removeSeenScrollControllerIfMatch(ctrl, u.id)
	}
	st.queueSubtreeDetach(u)
}

func (t *treeStore) releaseFailedSubtree(st *phase1State, u, expectedParent *RenderNode) {
	if u == nil || u.parentPtr != expectedParent {
		return
	}
	if !u.isDeferredReconcileHost() {
		for i := range u.children {
			ch := u.children[i]
			if ch == nil {
				continue
			}
			if ch.parentPtr != u {
				u.children[i] = nil
				continue
			}
			t.releaseFailedSubtree(st, ch, u)
		}
	}
	delete(st.activeNodes, u.id)
	st.queueSubtreeDetach(u)
}

func (n *RenderNode) ensureRetryFn(t *treeStore) func() {
	b := n.boundaryCold()
	if b == nil {
		return nil
	}
	if b.retryFn != nil {
		return b.retryFn
	}
	bnID := n.id
	b.retryFn = func() {
		checkWriteAllowed(t.app, "ErrorBoundary.retry")
		bn := t.arena.resolve(bnID)
		bc := bn.boundaryCold()
		if bc == nil || !bc.failed {
			return
		}
		bc.failed = false
		bc.err = nil
		if ovHost := enclosingOverlay(bn); ovHost != nil {
			if ov := ovHost.overlayCold(); ov != nil && ov.faultDismiss == faultDismissPending {
				ov.faultDismiss = faultDismissRetrying
			}
		}
		if bn.cold.buildSub != nil {
			bn.cold.buildSub.state = computedDirty
		}
		t.markDirty(bn, dirtyReconcile|dirtyStyle|dirtyLayout|dirtyPaint|dirtySemantics|dirtySummary)
		bn.addInhDirtyMask(inhFallback)
		t.ids.dirty = true
	}
	return b.retryFn
}
