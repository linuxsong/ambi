package core

import "slices"

const (
	reactiveTxInlineCap              = 8
	commitBarrierMainStyleLayoutMask = dirtyStyle | subDirtyStyle | dirtyLayout | subDirtyLayout
	ovBarrierBuildMask               = ovDirtySpec | ovDirtyContent | ovDirtySubReconcile
	ovBarrierStyleLayoutMask         = ovDirtyStyle | ovDirtyLayout
)

func (a *App) activeTx() *frameReactiveTx {
	if a == nil {
		return nil
	}
	return a.activeReactiveTx
}

func activeTxForApp(app *App) *frameReactiveTx {
	if app == nil {
		if act, ok := currentActiveUIApp(currentGoroutineID()); ok {
			app = act
		}
	}
	return app.activeTx()
}

func (t *treeStore) activeReactiveTx() *frameReactiveTx {
	if t == nil || t.arena.isVerifyArena || t.app == nil {
		return nil
	}
	return t.app.activeReactiveTx
}

func isLiveNode(n *RenderNode) bool {
	return n != nil && n.flags&flagDead == 0
}

func (w *Window) isFrameLinkPaused() bool {
	if w == nil || w.closed {
		return true
	}
	if w.effectiveHidden() {
		return true
	}
	if w.host != nil && (!w.host.platVisible || w.host.isOccluded()) {
		return true
	}
	return false
}

func (t *treeStore) isProducingFrame() bool {
	return t != nil && t.pipeline != nil && t.pipeline.producingFrame
}

func (t *treeStore) inBuildPhase() bool {
	return t != nil && t.app != nil && t.app.motion.activeBuildTree == t
}

func (t *treeStore) isInFrameMutation() bool {
	return t.isProducingFrame() || t.inBuildPhase()
}

func (t *treeStore) removeOverlayHostID(id NodeID) {
	if t == nil || len(t.overlayHostIDs) == 0 {
		return
	}
	idx := slices.Index(t.overlayHostIDs, id)
	if idx < 0 {
		return
	}
	last := len(t.overlayHostIDs) - 1
	t.overlayHostIDs[idx] = t.overlayHostIDs[last]
	t.overlayHostIDs = t.overlayHostIDs[:last]
}

func (t *treeStore) removeVirtualScrollID(id NodeID) {
	if t == nil || len(t.virtualScrollIDs) == 0 {
		return
	}
	idx := slices.Index(t.virtualScrollIDs, id)
	if idx < 0 {
		return
	}
	last := len(t.virtualScrollIDs) - 1
	t.virtualScrollIDs[idx] = t.virtualScrollIDs[last]
	t.virtualScrollIDs = t.virtualScrollIDs[:last]
}

func (t *treeStore) hasPendingCommitBarrier() bool {
	if t == nil || (t.win != nil && t.win.closed) {
		return false
	}
	// Layer 1a: main tree topology / props / build barrier (active in all host states).
	if t.isInFrameMutation() || (t.rootSub != nil && t.rootSub.state != computedClean) || t.ids.dirty {
		return true
	}
	root := t.rootNode()
	if root != nil && root.dirty&(dirtyReconcile|subDirtyReconcile) != 0 {
		return true
	}

	// Three-state host paused classification:
	// 1. Real/headless window (pipeline != nil && win != nil): paused = win.isFrameLinkPaused()
	// 2. Windowless pipeline (pipeline != nil && win == nil): paused = false (full Layer 1 + Layer 2)
	// 3. Bare tree without pipeline (pipeline == nil): paused = true (Layer 1 only)
	paused := t.pipeline == nil || (t.win != nil && t.win.isFrameLinkPaused())

	// Layer 2a: main tree style / layout / viewport barrier (active only when !paused).
	if !paused && t.hasMainStyleLayoutBarrier(root) {
		return true
	}

	// O(1) fast path when neither overlay nor post-layout folded dirty bits exist.
	hasOvFold := root != nil && root.dirty&subDirtyOverlay != 0
	hasVSFold := root != nil && root.dirty&(dirtyPostLayout|subDirtyPostLayout) != 0
	if !hasOvFold && !hasVSFold {
		return false
	}

	anyOvPostLayout := false
	if hasOvFold && len(t.overlayHostIDs) > 0 {
		var blocked bool
		blocked, anyOvPostLayout = t.hasOverlayCommitBarrier(paused)
		if blocked {
			return true
		}
	}

	if hasVSFold || anyOvPostLayout {
		return t.hasVirtualScrollCommitBarrier(paused, hasVSFold)
	}
	return false
}

func (t *treeStore) hasMainStyleLayoutBarrier(root *RenderNode) bool {
	if root != nil && (root.dirty&commitBarrierMainStyleLayoutMask != 0 || root.inhDirtyMask() != 0) {
		return true
	}
	return t.pipeline.viewportChanged() ||
		t.editableNeedsResolve ||
		t.imeNeedsResolve ||
		(t.win != nil && t.win.pendingInsets != nil)
}

func (t *treeStore) hasOverlayCommitBarrier(paused bool) (blocked bool, anyOvPostLayout bool) {
	for _, id := range t.overlayHostIDs {
		ovNode := t.arena.resolve(id)
		if !isLiveNode(ovNode) {
			continue
		}
		ov := ovNode.overlayCold()
		if ov == nil {
			continue
		}
		// Layer 1b: overlay build/spec/content/subReconcile barrier.
		if ov.ovDirty&ovBarrierBuildMask != 0 || ov.faultDismiss.isPendingOrRetrying() {
			return true, anyOvPostLayout
		}
		if ov.state == overlayActive && ovNode.cold != nil && ovNode.cold.buildSub != nil && ovNode.cold.buildSub.state != computedClean {
			return true, anyOvPostLayout
		}
		// Layer 2b: overlay style / layout / inherited style barrier.
		if !paused && (ov.ovDirty&ovBarrierStyleLayoutMask != 0 || ov.pendingInhMask != 0) {
			return true, anyOvPostLayout
		}
		if ov.ovDirty&ovDirtyPostLayout != 0 {
			anyOvPostLayout = true
		}
	}
	return false, anyOvPostLayout
}

func (t *treeStore) hasVirtualScrollCommitBarrier(paused, hasVSFold bool) bool {
	if len(t.virtualScrollIDs) == 0 {
		// Conservative fallback when non-VS nodes still carry post-layout dirt in a live window.
		return !paused && hasVSFold
	}
	for _, id := range t.virtualScrollIDs {
		vsNode := t.arena.resolve(id)
		if !isLiveNode(vsNode) {
			continue
		}
		vc := vsNode.virtualCold()
		if vc == nil {
			continue
		}
		// Layer 1c: check only vc.vsDirty&vsDirtyBuild != 0 (never || vc.specDirty).
		if vc.vsDirty&vsDirtyBuild != 0 {
			return true
		}
		// Layer 2c: virtual scroll style / layout / scroll / inherited / post-layout barrier.
		if !paused && (vc.vsDirty&vsDirtyStyleLayout != 0 || vc.pendingInhMask != 0 || vsNode.dirty&(dirtyPostLayout|subDirtyPostLayout) != 0) {
			return true
		}
	}
	return false
}

// --- Frame Reactive Rollback Transaction (11 Log Groups, 0 Steady-State Allocs) ---

type txLog[K comparable, E any] struct {
	entries []E
	keys    [reactiveTxInlineCap]K
	index   map[K]int
}

func (l *txLog[K, E]) find(key K) (int, bool) {
	if l.index != nil {
		idx, ok := l.index[key]
		return idx, ok
	}
	n := len(l.entries)
	for i := range n {
		if l.keys[i] == key {
			return i, true
		}
	}
	return -1, false
}

func (l *txLog[K, E]) add(key K, entry E) int {
	idx := len(l.entries)
	if l.index != nil {
		l.index[key] = idx
	} else if idx < reactiveTxInlineCap {
		l.keys[idx] = key
	} else {
		l.index = make(map[K]int, reactiveTxInlineCap*2)
		for i := range reactiveTxInlineCap {
			l.index[l.keys[i]] = i
		}
		l.index[key] = idx
	}
	l.entries = append(l.entries, entry)
	return idx
}

func (l *txLog[K, E]) resetKeepCap() {
	if len(l.entries) == 0 {
		return
	}
	clear(l.entries)
	l.entries = l.entries[:0]
	var zeroK K
	for i := range l.keys {
		l.keys[i] = zeroK
	}
	if len(l.index) > 0 {
		clear(l.index)
	}
}

func (l *txLog[K, E]) release() {
	l.resetKeepCap()
	l.entries = nil
	l.index = nil
}

type propsTxEntry struct {
	restoreVal func()
	notify     func(pass *notifyPass)
}

type envScopeSnap struct {
	scope       *envScope
	equal       func(a, b any) bool
	prevVal     any
	prevVersion uint64
}

type envTxEntry struct {
	nodeID          NodeID
	prevEntries     []envScopeSnap
	revertedNewDeps []*sourceCore
	affectedKeyIDs  []uint32
}

type envParentTxEntry struct {
	scope      *envScope
	prevParent *envScope
}

type themeTxEntry struct {
	nodeID         NodeID
	hadCold        bool
	prevOverride   *Theme
	prevPresented  *Theme
	prevDep        *sourceCore
	prevVersion    uint64
	revertedNewDep *sourceCore
}

type computedTxEntry struct {
	core         *computedCore
	prevOwnerApp *App
	prevState    computedState
	prevHasValue bool
	prevVersion  uint64
	hasValSnap   bool
	prevDeps     []depRecord
	restoreVal   func()
}

type selectorTxEntry struct {
	sel        *selectorCore
	prevState  computedState
	prevQueued bool
	hasValSnap bool
	restoreVal func()
}

type trackerTxEntry struct {
	tracker      *ReadTracker
	prevOwnerApp *App
	prevVersion  uint64
	prevState    computedState
	hasDepsSnap  bool
	prevDeps     []depRecord
}

type animatedTxEntry struct {
	restore func()
	notify  func(pass *notifyPass)
}

type resourceSubTxEntry struct {
	sub        *resourceSourceSub
	prevState  computedState
	prevQueued bool
}

type effectStateTxEntry struct {
	eff                   *effectNode
	prevState             computedState
	prevQueueKind         effectQueueKind
	prevDeferToNextCommit bool
}

type nodeSubTxEntry struct {
	sub       *nodeSubscriber
	prevDeps  []depRecord
	prevState computedState
	live      bool
}

type frameReactiveTx struct {
	active         bool
	prevActiveTx   *frameReactiveTx
	propsLog       txLog[any, propsTxEntry]
	envLog         txLog[NodeID, envTxEntry]
	envParentLog   txLog[*envScope, envParentTxEntry]
	themeLog       txLog[NodeID, themeTxEntry]
	computedLog    txLog[*computedCore, computedTxEntry]
	selectorLog    txLog[*selectorCore, selectorTxEntry]
	trackerLog     txLog[*ReadTracker, trackerTxEntry]
	animatedLog    txLog[any, animatedTxEntry]
	resourceLog    txLog[*resourceSourceSub, resourceSubTxEntry]
	effectStateLog txLog[*effectNode, effectStateTxEntry]
	nodeSubLog     txLog[*nodeSubscriber, nodeSubTxEntry]
}

func (tx *frameReactiveTx) resetKeepCap() {
	tx.propsLog.resetKeepCap()
	tx.envLog.resetKeepCap()
	tx.envParentLog.resetKeepCap()
	tx.themeLog.resetKeepCap()
	tx.computedLog.resetKeepCap()
	tx.selectorLog.resetKeepCap()
	tx.trackerLog.resetKeepCap()
	tx.animatedLog.resetKeepCap()
	tx.resourceLog.resetKeepCap()
	tx.effectStateLog.resetKeepCap()
	tx.nodeSubLog.resetKeepCap()
}

func (tx *frameReactiveTx) release() {
	tx.active = false
	tx.prevActiveTx = nil
	tx.propsLog.release()
	tx.envLog.release()
	tx.envParentLog.release()
	tx.themeLog.release()
	tx.computedLog.release()
	tx.selectorLog.release()
	tx.trackerLog.release()
	tx.animatedLog.release()
	tx.resourceLog.release()
	tx.effectStateLog.release()
	tx.nodeSubLog.release()
}

func (tx *frameReactiveTx) hasPropsKey(key any) bool {
	if tx == nil || !tx.active {
		return true
	}
	_, ok := tx.propsLog.find(key)
	return ok
}

func (tx *frameReactiveTx) addPropsEntry(key any, restoreVal func(), notify func(*notifyPass)) {
	if tx == nil || !tx.active {
		return
	}
	if _, ok := tx.propsLog.find(key); ok {
		return
	}
	tx.propsLog.add(key, propsTxEntry{
		restoreVal: restoreVal,
		notify:     notify,
	})
}

func (tx *frameReactiveTx) recordEnvScope(n *RenderNode) {
	if tx == nil || !tx.active || n == nil || !n.id.Valid() {
		return
	}
	if _, ok := tx.envLog.find(n.id); ok {
		return
	}
	var snaps []envScopeSnap
	if n.cold != nil && len(n.cold.envScopes) > 0 {
		snaps = make([]envScopeSnap, len(n.cold.envScopes))
		for i, entry := range n.cold.envScopes {
			var prevVer uint64
			if entry.scope != nil && entry.scope.dep != nil {
				prevVer = entry.scope.dep.version
			}
			snaps[i] = envScopeSnap{
				scope:       entry.scope,
				equal:       entry.equal,
				prevVal:     entry.scope.val,
				prevVersion: prevVer,
			}
		}
	}
	tx.envLog.add(n.id, envTxEntry{
		nodeID:      n.id,
		prevEntries: snaps,
	})
}

func (tx *frameReactiveTx) recordEnvParent(sc *envScope) {
	if tx == nil || !tx.active || sc == nil {
		return
	}
	if _, ok := tx.envParentLog.find(sc); ok {
		return
	}
	tx.envParentLog.add(sc, envParentTxEntry{
		scope:      sc,
		prevParent: sc.parent,
	})
}

func (tx *frameReactiveTx) recordThemeScope(n *RenderNode) {
	if tx == nil || !tx.active || n == nil || !n.id.Valid() {
		return
	}
	if _, ok := tx.themeLog.find(n.id); ok {
		return
	}
	entry := themeTxEntry{nodeID: n.id}
	if n.cold != nil && n.cold.theme != nil {
		entry.hadCold = true
		entry.prevOverride = n.cold.theme.override
		entry.prevPresented = n.cold.theme.presentedOverride
		entry.prevDep = n.cold.theme.dep
		if entry.prevDep != nil {
			entry.prevVersion = entry.prevDep.version
		}
	}
	tx.themeLog.add(n.id, entry)
}

func (tx *frameReactiveTx) recordComputedState(c *computedCore) {
	if tx == nil || !tx.active || c == nil {
		return
	}
	if _, ok := tx.computedLog.find(c); ok {
		return
	}
	tx.computedLog.add(c, computedTxEntry{
		core:         c,
		prevOwnerApp: c.ownerApp,
		prevState:    c.state,
		prevHasValue: c.hasValue,
		prevVersion:  c.version,
	})
}

func (tx *frameReactiveTx) needsComputedValSnap(c *computedCore) bool {
	if tx == nil || !tx.active || c == nil {
		return false
	}
	idx, ok := tx.computedLog.find(c)
	return !ok || !tx.computedLog.entries[idx].hasValSnap
}

func (tx *frameReactiveTx) recordComputedVal(
	c *computedCore,
	prevOwnerApp *App,
	prevState computedState,
	prevHasValue bool,
	prevVersion uint64,
	deps []depRecord,
	restoreVal func(),
) {
	if tx == nil || !tx.active || c == nil {
		return
	}
	if idx, ok := tx.computedLog.find(c); ok {
		e := &tx.computedLog.entries[idx]
		if e.hasValSnap {
			return
		}
		e.hasValSnap = true
		if len(deps) > 0 {
			e.prevDeps = slices.Clone(deps)
		}
		e.restoreVal = restoreVal
		return
	}
	var clonedDeps []depRecord
	if len(deps) > 0 {
		clonedDeps = slices.Clone(deps)
	}
	tx.computedLog.add(c, computedTxEntry{
		core:         c,
		prevOwnerApp: prevOwnerApp,
		prevState:    prevState,
		prevHasValue: prevHasValue,
		prevVersion:  prevVersion,
		hasValSnap:   true,
		prevDeps:     clonedDeps,
		restoreVal:   restoreVal,
	})
}

func (tx *frameReactiveTx) recordSelectorCore(s *selectorCore) {
	if tx == nil || !tx.active || s == nil {
		return
	}
	if _, ok := tx.selectorLog.find(s); ok {
		return
	}
	tx.selectorLog.add(s, selectorTxEntry{
		sel:        s,
		prevState:  s.core.state,
		prevQueued: s.queued,
	})
}

func (tx *frameReactiveTx) needsSelectorValSnap(s *selectorCore) bool {
	if tx == nil || !tx.active || s == nil {
		return false
	}
	idx, ok := tx.selectorLog.find(s)
	return !ok || !tx.selectorLog.entries[idx].hasValSnap
}

func (tx *frameReactiveTx) addSelectorValSnap(s *selectorCore, prevState computedState, prevQueued bool, restoreVal func()) {
	if tx == nil || !tx.active || s == nil {
		return
	}
	if idx, ok := tx.selectorLog.find(s); ok {
		e := &tx.selectorLog.entries[idx]
		if e.hasValSnap {
			return
		}
		e.hasValSnap = true
		e.restoreVal = restoreVal
		return
	}
	tx.selectorLog.add(s, selectorTxEntry{
		sel:        s,
		prevState:  prevState,
		prevQueued: prevQueued,
		hasValSnap: true,
		restoreVal: restoreVal,
	})
}

func (tx *frameReactiveTx) recordTrackerState(t *ReadTracker) {
	if tx == nil || !tx.active || t == nil {
		return
	}
	if _, ok := tx.trackerLog.find(t); ok {
		return
	}
	tx.trackerLog.add(t, trackerTxEntry{
		tracker:      t,
		prevOwnerApp: t.ownerApp,
		prevVersion:  t.version,
		prevState:    t.state,
	})
}

func (tx *frameReactiveTx) recordTracker(t *ReadTracker) {
	if tx == nil || !tx.active || t == nil {
		return
	}
	if idx, ok := tx.trackerLog.find(t); ok {
		e := &tx.trackerLog.entries[idx]
		if e.hasDepsSnap {
			return
		}
		e.hasDepsSnap = true
		if len(t.deps) > 0 {
			e.prevDeps = slices.Clone(t.deps)
		}
		return
	}
	var clonedDeps []depRecord
	if len(t.deps) > 0 {
		clonedDeps = slices.Clone(t.deps)
	}
	tx.trackerLog.add(t, trackerTxEntry{
		tracker:      t,
		prevOwnerApp: t.ownerApp,
		prevVersion:  t.version,
		prevState:    t.state,
		hasDepsSnap:  true,
		prevDeps:     clonedDeps,
	})
}

func (tx *frameReactiveTx) hasAnimatedKey(key any) bool {
	if tx == nil || !tx.active {
		return true
	}
	_, ok := tx.animatedLog.find(key)
	return ok
}

func (tx *frameReactiveTx) addAnimatedEntry(key any, restore func(), notify func(*notifyPass)) {
	if tx == nil || !tx.active {
		return
	}
	if _, ok := tx.animatedLog.find(key); ok {
		return
	}
	tx.animatedLog.add(key, animatedTxEntry{
		restore: restore,
		notify:  notify,
	})
}

func (tx *frameReactiveTx) recordResourceSub(s *resourceSourceSub) {
	if tx == nil || !tx.active || s == nil {
		return
	}
	if _, ok := tx.resourceLog.find(s); ok {
		return
	}
	tx.resourceLog.add(s, resourceSubTxEntry{
		sub:        s,
		prevState:  s.state,
		prevQueued: s.queued,
	})
}

func (tx *frameReactiveTx) recordEffectState(eff *effectNode) {
	if tx == nil || !tx.active || eff == nil {
		return
	}
	if _, ok := tx.effectStateLog.find(eff); ok {
		return
	}
	tx.effectStateLog.add(eff, effectStateTxEntry{
		eff:                   eff,
		prevState:             eff.state,
		prevQueueKind:         eff.queueKind,
		prevDeferToNextCommit: eff.deferToNextCommit,
	})
}

func (tx *frameReactiveTx) recordNodeSub(s *nodeSubscriber) {
	if tx == nil || !tx.active || s == nil {
		return
	}
	if _, ok := tx.nodeSubLog.find(s); ok {
		return
	}
	var prevDeps []depRecord
	if len(s.deps) > 0 {
		prevDeps = slices.Clone(s.deps)
	}
	tx.nodeSubLog.add(s, nodeSubTxEntry{
		sub:       s,
		prevDeps:  prevDeps,
		prevState: s.state,
	})
}

// --- Transaction Lifecycle (Begin / Commit / Two-Phase Rollback) ---

func (t *treeStore) beginFrameReactiveTx() {
	if t == nil || t.arena.isVerifyArena || t.app == nil || t.app.isVerifyReadOnly() {
		return
	}
	tx := &t.reactiveTx
	if tx.active {
		panic("core: nested beginFrameReactiveTx on the same tree")
	}
	tx.resetKeepCap()
	tx.prevActiveTx = t.app.activeReactiveTx
	tx.active = true
	t.app.activeReactiveTx = tx
}

func (t *treeStore) commitFrameReactiveTx() {
	if t == nil || !t.reactiveTx.active {
		return
	}
	tx := &t.reactiveTx
	if t.app != nil && t.app.activeReactiveTx == tx {
		t.app.activeReactiveTx = tx.prevActiveTx
	}
	tx.prevActiveTx = nil
	tx.active = false
	tx.resetKeepCap()
}

func (t *treeStore) rollbackFrameReactiveTx() {
	if t == nil {
		return
	}
	tx := &t.reactiveTx
	if !tx.active {
		t.discardFrameCandidateEffectsOnRollback()
		return
	}
	// Phase A.1: pop activeReactiveTx so rollback mutations never re-enter tx logs.
	if t.app != nil && t.app.activeReactiveTx == tx {
		t.app.activeReactiveTx = tx.prevActiveTx
	}
	tx.prevActiveTx = nil
	tx.active = false

	// Phase A.2: effects -> pure frame candidates -> resources -> compact queues.
	tx.rollbackPhaseAEffectsAndResources(t)
	// Phase A.3: pure leaf source values & versions (zero subscription traffic).
	tx.rollbackPhaseALeafSources(t)
	// Phase A.4: nodeSubscriber dependency sets & Selector bucket topology.
	tx.rollbackPhaseANodeSubscribers(t)
	// Phase A.5-A.7: computedCore, ReadTracker, and selectorCore values/states.
	tx.rollbackPhaseAComputedAndSelectors(t)
	// Phase B: silent rollback notifications (no user callbacks, zero Effect wakes).
	tx.rollbackPhaseBNotify(t)

	tx.resetKeepCap()
}

func (t *treeStore) discardFrameCandidateEffectsOnRollback() {
	if t == nil || len(t.frameCandidateEffects) == 0 {
		return
	}
	for _, eff := range t.frameCandidateEffects {
		if eff == nil || eff.disposed || eff.queueKind != effQueueFrameCandidate {
			continue
		}
		eff.state = eff.preFrameState
		eff.preFrameState = computedClean
		eff.queueKind = effQueueNone
		eff.deferToNextCommit = false
	}
	clear(t.frameCandidateEffects)
	t.frameCandidateEffects = t.frameCandidateEffects[:0]
}

func (tx *frameReactiveTx) rollbackPhaseAEffectsAndResources(t *treeStore) {
	compactAppEffects := false
	var compactTrees []*treeStore
	addCompactTree := func(ot *treeStore) {
		if ot == nil || slices.Contains(compactTrees, ot) {
			return
		}
		compactTrees = append(compactTrees, ot)
	}

	// Restore effectStateLog FIRST so pre-frame App/TreeCommit entries keep their queue membership.
	for i := len(tx.effectStateLog.entries) - 1; i >= 0; i-- {
		e := tx.effectStateLog.entries[i]
		eff := e.eff
		if eff == nil || eff.disposed {
			continue
		}
		eff.state = e.prevState
		eff.deferToNextCommit = e.prevDeferToNextCommit
		if eff.queueKind == e.prevQueueKind {
			continue
		}
		curKind := eff.queueKind
		if curKind == effQueueApp || e.prevQueueKind == effQueueApp {
			compactAppEffects = true
		}
		if curKind == effQueueTreeCommit || e.prevQueueKind == effQueueTreeCommit {
			addCompactTree(eff.ownerTree())
		}
		eff.queueKind = e.prevQueueKind
		if e.prevQueueKind == effQueueApp && t.app != nil && !slices.Contains(t.app.pendingEffects, pendingReaction(eff)) {
			t.app.pendingEffects = append(t.app.pendingEffects, eff)
		}
		if e.prevQueueKind == effQueueTreeCommit {
			if ot := eff.ownerTree(); ot != nil && !slices.Contains(ot.pendingCommitEffects, eff) {
				ot.pendingCommitEffects = append(ot.pendingCommitEffects, eff)
			}
		}
	}

	// Discard pure in-frame candidate effects AFTER effectStateLog restoration.
	t.discardFrameCandidateEffectsOnRollback()

	for i := len(tx.resourceLog.entries) - 1; i >= 0; i-- {
		e := tx.resourceLog.entries[i]
		if e.sub == nil || e.sub.disposed {
			continue
		}
		e.sub.state = e.prevState
		if !e.prevQueued && e.sub.queued {
			e.sub.queued = false
			compactAppEffects = true
		}
	}

	if compactAppEffects && t.app != nil {
		compactAppPendingEffects(t.app)
	}
	for _, ot := range compactTrees {
		compactTreePendingCommitEffects(ot)
	}
}

func compactAppPendingEffects(app *App) {
	if app == nil || len(app.pendingEffects) == 0 {
		return
	}
	kept := app.pendingEffects[:0]
	for _, r := range app.pendingEffects {
		if r == nil || r.reactionDisposed() || !r.reactionQueued() {
			continue
		}
		if eff, ok := r.(*effectNode); ok && eff.queueKind != effQueueApp {
			continue
		}
		kept = append(kept, r)
	}
	clear(app.pendingEffects[len(kept):])
	app.pendingEffects = kept
}

func compactTreePendingCommitEffects(t *treeStore) {
	if t == nil || len(t.pendingCommitEffects) == 0 {
		return
	}
	kept := t.pendingCommitEffects[:0]
	for _, eff := range t.pendingCommitEffects {
		if !eff.isLiveInQueue(effQueueTreeCommit) {
			continue
		}
		kept = append(kept, eff)
	}
	clear(t.pendingCommitEffects[len(kept):])
	t.pendingCommitEffects = kept
}

func (tx *frameReactiveTx) rollbackPhaseALeafSources(t *treeStore) {
	for i := len(tx.propsLog.entries) - 1; i >= 0; i-- {
		if fn := tx.propsLog.entries[i].restoreVal; fn != nil {
			fn()
		}
	}
	for i := len(tx.animatedLog.entries) - 1; i >= 0; i-- {
		if fn := tx.animatedLog.entries[i].restore; fn != nil {
			fn()
		}
	}
	for i := len(tx.envLog.entries) - 1; i >= 0; i-- {
		tx.restoreEnvEntry(t, &tx.envLog.entries[i])
	}
	for i := len(tx.envParentLog.entries) - 1; i >= 0; i-- {
		e := tx.envParentLog.entries[i]
		if e.scope != nil {
			e.scope.parent = e.prevParent
		}
	}
	for i := len(tx.themeLog.entries) - 1; i >= 0; i-- {
		tx.restoreThemeEntry(t, &tx.themeLog.entries[i])
	}
}

func (tx *frameReactiveTx) restoreEnvEntry(t *treeStore, e *envTxEntry) {
	n := t.arena.resolve(e.nodeID)
	live := isLiveNode(n)
	var curScopes []nodeEnvScope
	if live && n.cold != nil {
		curScopes = n.cold.envScopes
	}
	addAffectedKey := func(keyID uint32) {
		if !slices.Contains(e.affectedKeyIDs, keyID) {
			e.affectedKeyIDs = append(e.affectedKeyIDs, keyID)
		}
	}
	isPrevScope := func(sc *envScope) bool {
		for _, snap := range e.prevEntries {
			if snap.scope == sc {
				return true
			}
		}
		return false
	}
	for _, cur := range curScopes {
		if cur.scope == nil {
			continue
		}
		addAffectedKey(cur.scope.keyID)
		if !isPrevScope(cur.scope) && cur.scope.dep != nil {
			e.revertedNewDeps = append(e.revertedNewDeps, cur.scope.dep)
		}
	}
	for _, snap := range e.prevEntries {
		if snap.scope == nil {
			continue
		}
		addAffectedKey(snap.scope.keyID)
		snap.scope.val = snap.prevVal
		if snap.scope.dep != nil {
			snap.scope.dep.version = snap.prevVersion
		}
	}
	if !live {
		return
	}
	if len(e.prevEntries) == 0 {
		if n.cold != nil {
			clear(n.cold.envScopes)
			n.cold.envScopes = nil
		}
		return
	}
	out := make([]nodeEnvScope, len(e.prevEntries))
	for i, snap := range e.prevEntries {
		out[i] = nodeEnvScope{scope: snap.scope, equal: snap.equal}
	}
	n.ensureCold().envScopes = out
}

func (tx *frameReactiveTx) restoreThemeEntry(t *treeStore, e *themeTxEntry) {
	n := t.arena.resolve(e.nodeID)
	live := isLiveNode(n)
	if live && n.cold != nil && n.cold.theme != nil && n.cold.theme.dep != nil && n.cold.theme.dep != e.prevDep {
		e.revertedNewDep = n.cold.theme.dep
	}
	if e.prevDep != nil {
		e.prevDep.version = e.prevVersion
	}
	if !live {
		return
	}
	if !e.hadCold {
		if n.cold != nil {
			n.cold.theme = nil
		}
		return
	}
	th := n.ensureCold().theme
	if th == nil {
		th = &themeScopeCold{}
		n.cold.theme = th
	}
	th.override = e.prevOverride
	th.presentedOverride = e.prevPresented
	th.dep = e.prevDep
}

func isLiveTrackedNodeSub(t *treeStore, s *nodeSubscriber) bool {
	if t == nil || s == nil || s.tree != t {
		return false
	}
	if s.isRoot {
		return t.rootSub == s
	}
	target := t.arena.resolve(s.nodeID)
	if !isLiveNode(target) || target.cold == nil {
		return false
	}
	switch s.kind {
	case subReconcile:
		return target.cold.buildSub == s
	case subPaint:
		return target.cold.dynStyle != nil && target.cold.dynStyle.paintSub == s
	case subCanvas:
		return target.cold.canvas != nil && target.cold.canvas.sub == s
	case subVirtualRow:
		vc := target.virtualCold()
		return vc != nil && slices.ContainsFunc(vc.mountedRows, func(e virtualRowEntry) bool {
			return e.rowSub == s
		})
	default:
		return false
	}
}

func (tx *frameReactiveTx) rollbackPhaseANodeSubscribers(t *treeStore) {
	for i := len(tx.nodeSubLog.entries) - 1; i >= 0; i-- {
		e := &tx.nodeSubLog.entries[i]
		s := e.sub
		if s == nil {
			continue
		}
		if !isLiveTrackedNodeSub(t, s) {
			if len(s.deps) > 0 {
				s.clearDeps()
			}
			e.live = false
			continue
		}
		curDeps := s.deps
		// Subscribe previous deps BEFORE unsubscribing current deps so hot Selector bucket
		// swaps keep activeSubs >= 1 (zero wasZero thrash) while cold buckets cleanly detach.
		for _, prevRec := range e.prevDeps {
			if !containsDep(curDeps, prevRec.dep) {
				prevRec.dep.depSubscribe(s)
			}
		}
		for _, curRec := range curDeps {
			if !containsDep(e.prevDeps, curRec.dep) {
				curRec.dep.depUnsubscribe(s)
			}
		}
		clear(curDeps)
		s.deps = e.prevDeps
		s.state = e.prevState
		e.live = true
	}
}

func rebuildTrackerDepIndex(deps []depRecord) map[depNode]int {
	if len(deps) <= linearDepCap {
		return nil
	}
	idx := make(map[depNode]int, len(deps))
	for i, rec := range deps {
		idx[rec.dep] = i
	}
	return idx
}

func (tx *frameReactiveTx) rollbackPhaseAComputedAndSelectors(t *treeStore) {
	for i := len(tx.computedLog.entries) - 1; i >= 0; i-- {
		e := tx.computedLog.entries[i]
		if e.core == nil {
			continue
		}
		if e.hasValSnap {
			if e.restoreVal != nil {
				e.restoreVal()
			}
			e.core.replaceDeps(e.prevDeps)
		}
		e.core.ownerApp = e.prevOwnerApp
		e.core.hasValue = e.prevHasValue
		e.core.version = e.prevVersion
		e.core.state = e.prevState
	}

	for i := len(tx.trackerLog.entries) - 1; i >= 0; i-- {
		e := tx.trackerLog.entries[i]
		if e.tracker == nil {
			continue
		}
		if e.hasDepsSnap {
			e.tracker.replaceDeps(e.prevDeps, rebuildTrackerDepIndex(e.prevDeps))
		}
		e.tracker.ownerApp = e.prevOwnerApp
		e.tracker.version = e.prevVersion
		e.tracker.state = e.prevState
	}

	compactPendingSel := false
	for i := len(tx.selectorLog.entries) - 1; i >= 0; i-- {
		e := tx.selectorLog.entries[i]
		if e.sel == nil {
			continue
		}
		if e.hasValSnap && e.restoreVal != nil {
			e.restoreVal()
		}
		e.sel.core.state = e.prevState
		if !e.prevQueued && e.sel.queued {
			e.sel.queued = false
			compactPendingSel = true
		}
	}
	if compactPendingSel && t.app != nil && len(t.app.pendingSel) > 0 {
		kept := t.app.pendingSel[:0]
		for _, sel := range t.app.pendingSel {
			if sel != nil && sel.queued {
				kept = append(kept, sel)
			}
		}
		clear(t.app.pendingSel[len(kept):])
		t.app.pendingSel = kept
	}
}

func (t *treeStore) markDepNodeSubscribersInSubtreeRollback(pass *notifyPass, ancestor *RenderNode, dep *sourceCore) {
	if t == nil || ancestor == nil || dep == nil {
		return
	}
	root := t.rootNode()
	dep.subs.forEach(func(sub subscriber) {
		s, ok := sub.(*nodeSubscriber)
		if !ok || s == nil || s.tree != t {
			return
		}
		if s.isRoot {
			if ancestor == root {
				s.onInvalidate(pass, true)
			}
			return
		}
		if target := t.arena.resolve(s.nodeID); isLiveNode(target) && isDescendantOrSelf(target, ancestor) {
			s.onInvalidate(pass, true)
		}
	})
}

func (tx *frameReactiveTx) rollbackPhaseBNotify(t *treeStore) {
	pass := newNotifyPass(t.app)
	pass.unwindRollback = true

	for _, e := range tx.propsLog.entries {
		if e.notify != nil {
			e.notify(&pass)
		}
	}
	for _, e := range tx.animatedLog.entries {
		if e.notify != nil {
			e.notify(&pass)
		}
	}
	for i := range tx.envLog.entries {
		tx.notifyEnvRollback(t, &pass, &tx.envLog.entries[i])
	}
	for i := range tx.themeLog.entries {
		tx.notifyThemeRollback(t, &pass, &tx.themeLog.entries[i])
	}
	for _, e := range tx.computedLog.entries {
		if e.core != nil {
			e.core.subs.notify(&pass, true)
		}
	}
	for _, e := range tx.trackerLog.entries {
		if e.tracker != nil {
			e.tracker.subs.notify(&pass, true)
		}
	}
	for _, e := range tx.selectorLog.entries {
		if e.hasValSnap && e.sel != nil && e.sel.reconcileFn != nil {
			e.sel.reconcileFn(&pass, nil)
		}
	}
	for _, e := range tx.nodeSubLog.entries {
		if e.live && e.sub != nil {
			e.sub.onInvalidate(&pass, true)
		}
	}
}

func (t *treeStore) markNodeReconcileOwnerDirty(n *RenderNode) {
	if t == nil || n == nil {
		return
	}
	for cur := n.parentPtr; cur != nil; cur = cur.parentPtr {
		switch cur.kind {
		case kindComponent, kindFunc, kindErrorBoundary:
			if cur.cold != nil && cur.cold.buildSub != nil {
				cur.cold.buildSub.state = computedDirty
			}
			t.markDirty(cur, dirtyReconcile)
			return
		case kindOverlay:
			if ov := cur.overlayCold(); ov != nil {
				ov.ovDirty |= ovDirtyContent
			}
			t.markOverlaySubDirty(cur)
			return
		case kindVirtualScroll:
			t.markVirtualScrollDirty(cur, 0, vsDirtyBuild)
			return
		default:
		}
	}
	if t.rootSub != nil {
		t.rootSub.state = computedDirty
	}
	t.fullDirtySeq++
}

func (tx *frameReactiveTx) notifyEnvRollback(t *treeStore, pass *notifyPass, e *envTxEntry) {
	n := t.arena.resolve(e.nodeID)
	if !isLiveNode(n) {
		return
	}
	for _, dep := range e.revertedNewDeps {
		dep.notifyRollback(pass)
	}
	for _, snap := range e.prevEntries {
		if snap.scope != nil && snap.scope.dep != nil {
			snap.scope.dep.notifyRollback(pass)
		}
	}
	for _, keyID := range e.affectedKeyIDs {
		for anc := n.parentPtr; anc != nil; anc = anc.parentPtr {
			if anc.cold == nil {
				continue
			}
			for _, ancScope := range anc.cold.envScopes {
				if ancScope.scope != nil && ancScope.scope.keyID == keyID {
					t.markDepNodeSubscribersInSubtreeRollback(pass, n, ancScope.scope.dep)
				}
			}
		}
		if t.app != nil {
			switch keyID {
			case controlSizeEnvKey.id:
				t.markDepNodeSubscribersInSubtreeRollback(pass, n, &t.app.controlSizeDep)
			case componentStylesEnvKey.id:
				t.markDepNodeSubscribersInSubtreeRollback(pass, n, &t.app.componentStylesDep)
			}
		}
		if defDep := t.defaultEnvDeps[keyID]; defDep != nil {
			t.markDepNodeSubscribersInSubtreeRollback(pass, n, defDep)
		}
	}
	t.markNodeReconcileOwnerDirty(n)
}

func (tx *frameReactiveTx) notifyThemeRollback(t *treeStore, pass *notifyPass, e *themeTxEntry) {
	n := t.arena.resolve(e.nodeID)
	if !isLiveNode(n) {
		return
	}
	if e.revertedNewDep != nil {
		e.revertedNewDep.notifyRollback(pass)
	}
	if e.prevDep != nil {
		e.prevDep.notifyRollback(pass)
	}
	for anc := n.parentPtr; anc != nil; anc = anc.parentPtr {
		if anc.cold != nil && anc.cold.theme != nil && anc.cold.theme.dep != nil {
			t.markDepNodeSubscribersInSubtreeRollback(pass, n, anc.cold.theme.dep)
		}
	}
	if t.themeDep != nil {
		t.markDepNodeSubscribersInSubtreeRollback(pass, n, t.themeDep)
	}
	n.addInhDirtyMask(inhTheme)
	t.markDirty(n, dirtyStyle|dirtyPaint|dirtySummary)
	t.markNodeReconcileOwnerDirty(n)
}

func (t *treeStore) clearEffectsOnClose() {
	if t == nil {
		return
	}
	if t.reactiveTx.active && t.app != nil && t.app.activeReactiveTx == &t.reactiveTx {
		t.app.activeReactiveTx = t.reactiveTx.prevActiveTx
	}
	t.reactiveTx.release()
	for _, eff := range t.pendingCommitEffects {
		if eff != nil && eff.queueKind == effQueueTreeCommit {
			eff.queueKind = effQueueNone
			eff.deferToNextCommit = false
		}
	}
	clear(t.pendingCommitEffects)
	t.pendingCommitEffects = nil
	for _, eff := range t.frameCandidateEffects {
		if eff != nil && eff.queueKind == effQueueFrameCandidate {
			eff.queueKind = effQueueNone
			eff.preFrameState = computedClean
			eff.deferToNextCommit = false
		}
	}
	clear(t.frameCandidateEffects)
	t.frameCandidateEffects = nil
	t.drainingCommitEffects = false
}
