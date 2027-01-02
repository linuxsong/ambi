package core

import (
	"slices"
	"time"
)

type framePublishStage uint8

const (
	publishStageNone framePublishStage = iota
	publishStagePaintStaged
	publishStageEmptyClearStaged
)

// framePublishScratch holds long-lived reusable staging buffers on framePipeline
// so steady-state 2PC frame publishing achieves 0 allocs/op.
type framePublishScratch struct {
	stagedRefs        map[*Ref]NodeID
	refsReady         bool
	refsChanged       bool
	stagedTextStates  map[*TextFieldState]NodeID
	nextTextHosts     map[*TextFieldState]textFieldHostEntry
	textChanged       bool
	stagedScrollCtrls map[*ScrollController]NodeID
	scrollChanged     bool
	idScratch         idIndexScratch
	semScratch        semExportScratch
	stagedSem         stagedSemExport
}

func (s *framePublishScratch) reset() {
	clear(s.stagedRefs)
	s.refsReady = false
	s.refsChanged = false
	clear(s.stagedTextStates)
	clear(s.nextTextHosts)
	s.textChanged = false
	clear(s.stagedScrollCtrls)
	s.scrollChanged = false
	s.idScratch.reset()
	s.semScratch.reset()
	s.stagedSem = stagedSemExport{}
}

// --- Lightweight Layer-2 Overlay Publish Transaction ---

type ovAnimOp struct {
	id        NodeID
	clearNode bool
	moving    bool
	delayAt   time.Time
}

// overlayPublishTx stages overlay tree.anim updates until PONR Step B.5.
// Build-sub dep clears and detached child stageSubtreeUnmount execute eagerly in place
// because Plan A (ADR-127:20) never rewinds live tree topology and eager flagging prevents
// same-frame restart GlobalKey/buildSub resurrection races.
type overlayPublishTx struct {
	active          bool
	deferredAnimOps []ovAnimOp
}

func (tx *overlayPublishTx) deferOverlayAnimClear(id NodeID) bool {
	if tx == nil || !tx.active {
		return false
	}
	tx.deferredAnimOps = append(tx.deferredAnimOps, ovAnimOp{
		id:        id,
		clearNode: true,
	})
	return true
}

func (tx *overlayPublishTx) deferOverlayAnimReconcile(id NodeID, moving bool, delayAt time.Time) bool {
	if tx == nil || !tx.active {
		return false
	}
	tx.deferredAnimOps = append(tx.deferredAnimOps, ovAnimOp{
		id:      id,
		moving:  moving,
		delayAt: delayAt,
	})
	return true
}

func (p *framePipeline) beginOverlayPublishTx() {
	if p == nil {
		return
	}
	p.overlayTx.active = true
}

func (p *framePipeline) resetOverlayPublishTx() {
	if p == nil {
		return
	}
	ov := &p.overlayTx
	ov.active = false
	clear(ov.deferredAnimOps)
	ov.deferredAnimOps = ov.deferredAnimOps[:0]
}

func isOverlayNodeLiveActive(t *treeStore, id NodeID) bool {
	ovNode := t.arena.resolve(id)
	return ovNode != nil && ovNode.flags&flagDead == 0 && ovNode.overlayCold() != nil && ovNode.overlayCold().state == overlayActive
}

// commitOverlayTx executes PONR Step B.5 (strictly AFTER B.4 finalizePresentedStyleTx).
func (p *framePipeline) commitOverlayTx() {
	if p == nil || !p.overlayTx.active {
		return
	}
	ov := &p.overlayTx
	if p.tree != nil && p.tree.canRecordAnimState() {
		for _, op := range ov.deferredAnimOps {
			if op.clearNode || !isOverlayNodeLiveActive(p.tree, op.id) {
				p.tree.anim.clearNode(op.id)
				continue
			}
			p.tree.anim.setReconcileMoving(op.id, op.moving)
			p.tree.anim.setDelayWake(op.id, delaySlotReconcile, op.delayAt)
		}
	}
}

// rollbackOverlayPublishTx discards staged tree.anim writes and marks affected
// live overlay hosts dirty so the next recovery frame recomputes their anim state.
func (p *framePipeline) rollbackOverlayPublishTx() {
	if p == nil || !p.overlayTx.active {
		return
	}
	ov := &p.overlayTx
	if p.tree != nil {
		for _, op := range ov.deferredAnimOps {
			if op.clearNode || !isOverlayNodeLiveActive(p.tree, op.id) {
				if p.tree.canRecordAnimState() {
					p.tree.anim.clearNode(op.id)
				}
				continue
			}
			ovNode := p.tree.arena.resolve(op.id)
			ovNode.overlayCold().ovDirty |= ovDirtyContent
			p.tree.markOverlaySubDirty(ovNode)
		}
	}
	p.resetOverlayPublishTx()
}

// --- Style & Animation Transaction Types (0 allocs/op steady state) ---

type dynStyleValueSnapshot struct {
	resolved         resolvedStyle
	hasResolved      bool
	hasEffOverride   bool
	effScale         float32
	effRotation      float32
	lastRawTextColor Color
	hasRawTextColor  bool
	lastStateFlags   nodeFlags
}

func snapshotDynStyleValues(d *dynamicStyleCold) dynStyleValueSnapshot {
	return dynStyleValueSnapshot{
		resolved:         d.resolved,
		hasResolved:      d.hasResolved,
		hasEffOverride:   d.hasEffOverride,
		effScale:         d.effScale,
		effRotation:      d.effRotation,
		lastRawTextColor: d.lastRawTextColor,
		hasRawTextColor:  d.hasRawTextColor,
		lastStateFlags:   d.lastStateFlags,
	}
}

func applyDynStyleValues(d *dynamicStyleCold, s dynStyleValueSnapshot) {
	d.resolved = s.resolved
	d.hasResolved = s.hasResolved
	d.hasEffOverride = s.hasEffOverride
	d.effScale = s.effScale
	d.effRotation = s.effRotation
	d.lastRawTextColor = s.lastRawTextColor
	d.hasRawTextColor = s.hasRawTextColor
	d.lastStateFlags = s.lastStateFlags
}

const styleRollbackHotFlags = flagOwnHidden | flagStyleHidden | flagDisabled | flagPrivate | flagClips | flagScrollable | flagOpaque | flagFocusExcluded

func recomputeStyleDerivedHotFlags(flags *nodeFlags) {
	updateFlag(flags, flagHidden, *flags&(flagStyleHidden|flagCollapsed) != 0)
	updateFlag(flags, flagRedacted, *flags&flagPrivate != 0 && *flags&flagInErrorFallback != 0)
}

type scrollRuntimeSnapshot struct {
	hadScrollCold  bool
	offset         Point
	min            Point
	max            Point
	viewport       Size
	contentSize    Size
	canScrollX     bool
	canScrollY     bool
	hasPrevMax     bool
	prevMaxY       float32
	wasScrollable  bool
	wasInDirtyPrev bool
}

type dynStyleTxEntry struct {
	node             *RenderNode
	hadDyn           bool
	prevSnap         dynStyleValueSnapshot
	prevOpacity      float32
	prevHotFlags     nodeFlags
	prevLayoutDir    LayoutDirection
	hasScrollSnap    bool
	scrollSnap       scrollRuntimeSnapshot
	hasTarget        bool
	targetResolved   resolvedStyle
	targetHasRawText bool
	targetRawText    Color
	targetOpacity    float32
	targetTheme      *Theme
	targetDir        LayoutDirection
	retiredToStatic  bool
}

type animTxEntry struct {
	id          NodeID
	node        *RenderNode
	hasNextAnim bool
	nextAnim    nodeAnimCold
	moving      bool
	delayAt     time.Time
	clearAnim   bool
}

type paintAnimTxEntry struct {
	moving  bool
	delayAt time.Time
}

type pinnedRowTxEntry struct {
	row            *RenderNode
	prevSourceID   NodeID
	prevGeom       pinnedRowGeom
	wasInDirtyPrev bool
}

type virtualRowAnimTxEntry struct {
	moving  bool
	delayAt time.Time
}

type styleFrameTx struct {
	active               bool
	effectActiveChanged  bool
	dynEntries           []dynStyleTxEntry
	dynIndex             map[NodeID]int
	animEntries          []animTxEntry
	animIndex            map[NodeID]int
	paintAnimPool        map[NodeID]paintAnimTxEntry
	virtualRowSubEntries map[*nodeSubscriber]virtualRowAnimTxEntry
	pinnedEntries        []pinnedRowTxEntry
	pinnedIndex          map[NodeID]int
	presentedNodes       []NodeID
	presentedSeen        map[NodeID]struct{}
	themeShells          []*RenderNode
	overlayTextHosts     []*RenderNode
}

func (p *framePipeline) beforePublishStep(step int) {
	if p != nil && p.beforePublishStepHook != nil {
		p.beforePublishStepHook(step)
	}
}

func (p *framePipeline) beginStyleAnimTx() {
	if p == nil {
		return
	}
	tx := &p.styleTx
	if tx.active {
		return
	}
	tx.active = true
	if p.tree != nil {
		p.tree.styleTx = tx
	}
}

func (p *framePipeline) clearStyleAnimTx() {
	if p == nil {
		return
	}
	tx := &p.styleTx
	tx.active = false
	tx.effectActiveChanged = false
	clear(tx.dynEntries)
	tx.dynEntries = tx.dynEntries[:0]
	clear(tx.dynIndex)
	clear(tx.animEntries)
	tx.animEntries = tx.animEntries[:0]
	clear(tx.animIndex)
	clear(tx.paintAnimPool)
	clear(tx.virtualRowSubEntries)
	clear(tx.pinnedEntries)
	tx.pinnedEntries = tx.pinnedEntries[:0]
	clear(tx.pinnedIndex)
	tx.presentedNodes = tx.presentedNodes[:0]
	clear(tx.presentedSeen)
	clear(tx.themeShells)
	tx.themeShells = tx.themeShells[:0]
	clear(tx.overlayTextHosts)
	tx.overlayTextHosts = tx.overlayTextHosts[:0]
	if p.tree != nil {
		p.tree.styleTx = nil
	}
}

func (p *framePipeline) restoreRolledBackDynEntry(e *dynStyleTxEntry) bool {
	n := e.node
	if n == nil || n.flags&flagDead != 0 {
		return false
	}
	if e.hadDyn {
		if n.cold != nil && n.cold.dynStyle != nil {
			dyn := n.cold.dynStyle
			applyDynStyleValues(dyn, e.prevSnap)
			if dyn.paintSub != nil {
				dyn.paintSub.state = computedDirty
			}
		}
	} else if n.cold != nil && n.cold.dynStyle != nil {
		if liveSub := n.cold.dynStyle.paintSub; liveSub != nil {
			liveSub.clearDeps()
		}
		n.cold.dynStyle = nil
	}
	n.opacity = e.prevOpacity
	n.flags = (n.flags &^ styleRollbackHotFlags) | (e.prevHotFlags & styleRollbackHotFlags)
	recomputeStyleDerivedHotFlags(&n.flags)
	if n.kind == kindText && n.cold != nil && n.cold.text != nil {
		nextRedacted := n.flags&flagRedacted != 0
		if n.cold.text.redacted != nextRedacted {
			n.cold.text.redacted = nextRedacted
			n.cold.text.para = nil
			if n.layoutID != invalidLayoutID && p.tree != nil && p.tree.layout != nil {
				p.tree.layout.MarkDirty(n.layoutID)
			}
		}
	}
	n.setEffectiveLayoutDir(e.prevLayoutDir)
	if e.hasScrollSnap {
		p.restoreRolledBackScrollRuntime(n, e.scrollSnap)
		return true
	}
	return false
}

func (p *framePipeline) restoreRolledBackScrollRuntime(n *RenderNode, snap scrollRuntimeSnapshot) {
	updateFlag(&n.flags, flagScrollable, snap.wasScrollable)
	if !snap.hadScrollCold {
		if sc := n.scrollCold(); sc != nil {
			sc.clearRuntimeState()
			p.removeDirtyScrollPrev(n, sc)
		}
		return
	}
	sc := n.ensureScrollCold()
	sc.offset = snap.offset
	sc.min = snap.min
	sc.max = snap.max
	sc.viewport = snap.viewport
	sc.contentSize = snap.contentSize
	sc.canScrollX = snap.canScrollX
	sc.canScrollY = snap.canScrollY
	sc.hasPrevMax = snap.hasPrevMax
	sc.prevMaxY = snap.prevMaxY
	sc.invalidateContentCache()
	if !snap.wasInDirtyPrev {
		p.removeDirtyScrollPrev(n, sc)
	}
}

func (p *framePipeline) removeDirtyScrollPrev(n *RenderNode, sc *scrollCold) {
	if !sc.inDirtyPrev {
		return
	}
	sc.inDirtyPrev = false
	for i := len(p.dirtyScrollPrev) - 1; i >= 0; i-- {
		if p.dirtyScrollPrev[i] == n.id {
			p.dirtyScrollPrev = slices.Delete(p.dirtyScrollPrev, i, i+1)
			break
		}
	}
}

func (p *framePipeline) removeDirtyPinnedPrev(row *RenderNode, pr *pinnedRowCold) {
	if !pr.inDirtyPrev {
		return
	}
	pr.inDirtyPrev = false
	for i := len(p.dirtyPinnedPrev) - 1; i >= 0; i-- {
		if p.dirtyPinnedPrev[i] == row.id {
			p.dirtyPinnedPrev = slices.Delete(p.dirtyPinnedPrev, i, i+1)
			break
		}
	}
}

func (p *framePipeline) rollbackPinnedRowEntries(tx *styleFrameTx) {
	if len(tx.pinnedEntries) == 0 {
		return
	}
	p.pendingBindingsSync = true
	for i := range tx.pinnedEntries {
		e := &tx.pinnedEntries[i]
		row := e.row
		if row == nil || row.flags&flagDead != 0 {
			continue
		}
		if pr := row.pinnedRowCold(); pr != nil {
			pr.sourceID = e.prevSourceID
			pr.geom = e.prevGeom
			if !e.wasInDirtyPrev {
				p.removeDirtyPinnedPrev(row, pr)
			}
		}
		if p.tree != nil {
			p.tree.markDirty(row, dirtySummary|dirtyPaint|dirtySemantics)
			p.tree.observers.dirty = true
		}
	}
}

func (p *framePipeline) rollbackStyleAnimTx(snapRestored []NodeID) []NodeID {
	if p == nil || !p.styleTx.active {
		return snapRestored
	}
	tx := &p.styleTx
	tx.active = false
	for i := range tx.dynEntries {
		if p.restoreRolledBackDynEntry(&tx.dynEntries[i]) {
			snapRestored = append(snapRestored, tx.dynEntries[i].node.id)
		}
	}
	p.rollbackPinnedRowEntries(tx)
	if p.tree != nil {
		for i := range tx.dynEntries {
			e := &tx.dynEntries[i]
			if n := e.node; n != nil && n.flags&flagDead == 0 {
				p.tree.markDirty(n, dirtyStyle|dirtyLayout|dirtySummary|dirtyPaint|dirtySemantics)
			}
		}
		for _, id := range tx.presentedNodes {
			if n := p.tree.arena.resolve(id); n != nil && n.flags&flagDead == 0 {
				p.tree.markDirty(n, dirtyStyle)
			}
		}
		for _, n := range tx.themeShells {
			if n != nil && n.flags&flagDead == 0 {
				n.addInhDirtyMask(inhTheme)
				p.tree.markDirty(n, dirtyStyle)
			}
		}
		for _, n := range tx.overlayTextHosts {
			if n != nil && n.flags&flagDead == 0 {
				p.tree.markDirty(n, dirtyStyle)
			}
		}
		if p.tree.canRecordAnimState() {
			commitVirtualRowAnimPool(p.tree, tx.virtualRowSubEntries)
		}
		// Always arm durable pendingSync on rollback so the next successful non-skipPaint
		// frame runs B.4 syncTreePresentedState to sweep stale theme shells and flags.
		p.tree.presented.pendingSync = true
	}
	p.clearStyleAnimTx()
	return snapRestored
}

func (tx *styleFrameTx) ensureDynEntry(n *RenderNode) *dynStyleTxEntry {
	if tx == nil || !tx.active || n == nil {
		return nil
	}
	if idx, ok := tx.dynIndex[n.id]; ok {
		return &tx.dynEntries[idx]
	}
	if tx.dynIndex == nil {
		tx.dynIndex = make(map[NodeID]int, 8)
	}
	e := dynStyleTxEntry{
		node:          n,
		prevOpacity:   n.opacity,
		prevHotFlags:  n.flags & styleRollbackHotFlags,
		prevLayoutDir: n.effectiveLayoutDir(),
	}
	if n.cold != nil && n.cold.dynStyle != nil {
		e.hadDyn = true
		e.prevSnap = snapshotDynStyleValues(n.cold.dynStyle)
	}
	idx := len(tx.dynEntries)
	tx.dynEntries = append(tx.dynEntries, e)
	tx.dynIndex[n.id] = idx
	return &tx.dynEntries[idx]
}

func (tx *styleFrameTx) hasAnimEntry(id NodeID) bool {
	if tx == nil || !tx.active {
		return false
	}
	_, ok := tx.animIndex[id]
	return ok
}

func (tx *styleFrameTx) recordPinnedRowBaseline(row *RenderNode, pr *pinnedRowCold) {
	if tx == nil || !tx.active || row == nil || pr == nil {
		return
	}
	if _, exists := tx.pinnedIndex[row.id]; exists {
		return
	}
	if tx.pinnedIndex == nil {
		tx.pinnedIndex = make(map[NodeID]int, 4)
	}
	tx.pinnedIndex[row.id] = len(tx.pinnedEntries)
	tx.pinnedEntries = append(tx.pinnedEntries, pinnedRowTxEntry{
		row:            row,
		prevSourceID:   pr.sourceID,
		prevGeom:       pr.geom,
		wasInDirtyPrev: pr.inDirtyPrev,
	})
}

func (tx *styleFrameTx) recordScrollRuntimeBaseline(n *RenderNode, sc *scrollCold, wasScrollable bool) {
	e := tx.ensureDynEntry(n)
	if e == nil || e.hasScrollSnap {
		return
	}
	e.hasScrollSnap = true
	snap := scrollRuntimeSnapshot{
		wasScrollable: wasScrollable,
	}
	if sc != nil {
		snap.hadScrollCold = true
		snap.offset = sc.offset
		snap.min = sc.min
		snap.max = sc.max
		snap.viewport = sc.viewport
		snap.contentSize = sc.contentSize
		snap.canScrollX = sc.canScrollX
		snap.canScrollY = sc.canScrollY
		snap.hasPrevMax = sc.hasPrevMax
		snap.prevMaxY = sc.prevMaxY
		snap.wasInDirtyPrev = sc.inDirtyPrev
	}
	e.scrollSnap = snap
}

func (tx *styleFrameTx) recordPaintAnim(id NodeID, moving bool, delayAt time.Time) bool {
	if tx == nil || !tx.active || id == 0 {
		return false
	}
	if tx.paintAnimPool == nil {
		tx.paintAnimPool = make(map[NodeID]paintAnimTxEntry, 8)
	}
	tx.paintAnimPool[id] = paintAnimTxEntry{moving: moving, delayAt: delayAt}
	return true
}

func (tx *styleFrameTx) clearVirtualRowAnim(sub *nodeSubscriber) {
	if tx == nil || sub == nil || len(tx.virtualRowSubEntries) == 0 {
		return
	}
	delete(tx.virtualRowSubEntries, sub)
}

func (p *framePipeline) stageVirtualRowAnim(sub *nodeSubscriber, moving bool, delayAt time.Time) {
	if p == nil || p.tree == nil || sub == nil {
		return
	}
	tx := &p.styleTx
	if !tx.active {
		if p.tree.canRecordAnimState() {
			p.tree.anim.setVirtualRowMoving(sub, moving)
			p.tree.anim.setVirtualRowDelayWake(sub, delayAt)
		}
		return
	}
	if !moving && delayAt.IsZero() {
		_, staged := tx.virtualRowSubEntries[sub]
		_, trackedMoving := p.tree.anim.virtualRowSubs[sub]
		_, trackedDelay := p.tree.anim.virtualRowDelayWakes[sub]
		if !staged && !trackedMoving && !trackedDelay {
			return
		}
	}
	if tx.virtualRowSubEntries == nil {
		tx.virtualRowSubEntries = make(map[*nodeSubscriber]virtualRowAnimTxEntry, 4)
	}
	tx.virtualRowSubEntries[sub] = virtualRowAnimTxEntry{moving: moving, delayAt: delayAt}
}

func (tx *styleFrameTx) recordPresentedCandidate(n *RenderNode) {
	if tx == nil || !tx.active || n == nil || n.flags&flagDead != 0 || n.isOverlayHost() {
		return
	}
	if tx.presentedSeen == nil {
		tx.presentedSeen = make(map[NodeID]struct{}, 16)
	}
	if _, ok := tx.presentedSeen[n.id]; ok {
		return
	}
	tx.presentedSeen[n.id] = struct{}{}
	tx.presentedNodes = append(tx.presentedNodes, n.id)
}

func (tx *styleFrameTx) recordThemeShellCandidate(n *RenderNode) {
	if tx == nil || !tx.active || n == nil {
		return
	}
	if !slices.Contains(tx.themeShells, n) {
		tx.themeShells = append(tx.themeShells, n)
	}
}

func (tx *styleFrameTx) recordOverlayTextHost(ovNode *RenderNode) {
	if tx == nil || !tx.active || ovNode == nil {
		return
	}
	if !slices.Contains(tx.overlayTextHosts, ovNode) {
		tx.overlayTextHosts = append(tx.overlayTextHosts, ovNode)
	}
}

// --- PONR Atomic Publish (Steps B.1 through B.6) & Symmetric Unwind ---

func (p *framePipeline) commitFramePublish(root *RenderNode, st *presentRestartState, commitIDAndSem bool) {
	// PONR gate line 1 (strictly before B.1 render.swap / empty clear):
	// commit frame reactive tx and latch ponrReached so post-PONR panics
	// never roll back reactive state that matches the published scene.
	if p.tree != nil {
		p.tree.commitFrameReactiveTx()
	}
	if st != nil {
		st.ponrReached = true
	}
	sc := &p.publishScratch

	// B.1: Scene & Canvas commit.
	switch st.publishStage {
	case publishStagePaintStaged:
		p.render.swap()
		p.lastPaintedFocusRing = st.resolvedFocusRing.target
		p.lastPaintedFocusRingSuppressed = p.suppressesLegacyFocusRing(st.resolvedFocusRing)
		if !p.verifyOnly {
			p.scrollbar.lastPaintNow = p.now
			p.scrollbar.hasLastPaintNow = true
			if st != nil && st.resolvedTextSel != nil {
				p.lastPaintedSelSig = st.resolvedTextSel.paintSig
			}
		}
		p.render.hasPresented = true
		p.counters.Paints++
		p.commitCanvasPaintTx()
	case publishStageEmptyClearStaged:
		p.commitEmptyRootPublish(st)
	default:
		if st.emptyRootStaged {
			p.commitEmptyRootPublish(st)
		} else if st.skipPaint {
			p.render.visualStale = true
			if p.tree != nil && len(p.tree.pinnedRowIDs) > 0 && len(p.dirtyScrollPrev) > 0 {
				p.tree.sem.pinnedScrollPending = true
			}
		}
	}

	// Post-PONR boundary between B.1 (scene swap) and B.2 (ID/semantics swap).
	p.beforePublishStep(5)

	// B.2: ID index & Semantics atomic swap.
	if commitIDAndSem {
		p.tree.commitIDIndexRebuild(&sc.idScratch)
		p.commitSemanticsExport(&sc.stagedSem, &sc.semScratch)
	}

	// B.3: External bindings double-buffer swap (with writeExternal guard & post-PONR st.initDeps) + scroll tail.
	p.commitStagedFinalFrameState(root, st)

	// B.4: Finalize presented style state (strictly BEFORE B.5 overlay anim commit).
	p.finalizePresentedStyleTx(root, st.skipPaint, st.baseTheme)

	// B.5: Deferred overlay anim clock operations.
	p.commitOverlayTx()

	// B.6: Reset all frame transaction buffers.
	p.clearStyleAnimTx()
	p.resetOverlayPublishTx()
	sc.reset()
}

func (p *framePipeline) commitEmptyRootPublish(st *presentRestartState) {
	p.lastPaintedFocusRing = paintedFocusRingTarget{}
	p.lastPaintedFocusRingSuppressed = false
	p.clearEmptyCanvasState()
	p.tree.clearOverlays()
	p.handleIndex.layers = p.handleIndex.layers[:0]
	if p.tree.canRecordAnimState() {
		p.tree.anim.reset()
	}
	clear(p.tree.nodeErrors)
	p.tree.nodeErrors = p.tree.nodeErrors[:0]
	if st.skipPaint {
		p.render.visualStale = true
		p.lastWidth, p.lastHeight, p.lastScale = st.width, st.height, st.scale
		p.lastPhysW, p.lastPhysH = p.physWidth, p.physHeight
		p.tree.sem.dirty = true
		return
	}
	p.publishEmptyFrameClear(st.baseTheme, st.width, st.height, st.scale)
	if !p.verifyOnly {
		p.lastPaintedSelSig = 0
	}
}

func (p *framePipeline) unwindPresentFailure(st *presentRestartState) {
	if p == nil || (st != nil && st.ponrReached) {
		return
	}
	if p.canvasPaintTxActive {
		p.rollbackCanvasPaintTx()
	}
	if p.handleIndex.open || (st != nil && (st.hadPhase1 || st.phase1Started)) {
		p.pendingBindingsSync = true
	}
	p.publishScratch.reset()
	var snapBuf [4]NodeID
	snapRestored := p.rollbackStyleAnimTx(snapBuf[:0])
	p.rollbackScrollFrameMutations(st, snapRestored)
	p.rollbackOverlayPublishTx()
	if p.tree != nil {
		p.tree.rollbackFrameReactiveTx()
	}
	p.handleIndex.closeFrame()
	if p.tree != nil {
		p.handleIndex.layers = append(p.handleIndex.layers[:0], p.tree.overlayPlacedOrder...)
		p.tree.pruneDeadRefs()
		p.clearEditableProjectionsOnUnwind()
		p.tree.pruneDeadNodeTextFieldHosts()
		p.tree.pruneDeadScrollControllers()
		p.tree.pruneOrphanObservers()
		p.tree.sem.dirty = true
		p.tree.ids.dirty = true
		p.syncFocusWithinChainIfNeeded()
	}
	p.render.abortWork()
	p.render.visualStale = true
	p.unbindDeadOverflowStatesOnUnwind()
	p.enqueueOverlayHiddenDismissEvents(st, false)
	p.flushPostFrameReconcileDirty()
	if !p.verifyOnly && p.tree != nil && p.tree.isLiveAnimTree() {
		p.tree.reconcileAnimatingState(p.tree.rootNode())
		if p.win != nil {
			p.win.syncDelayWakeTimer()
		}
	}
}
