package core

import (
	"maps"
	"slices"

	"github.com/linuxsong/ambi/internal/layout"
	"github.com/linuxsong/ambi/internal/scene"
)

const (
	maxOverlayRounds  = 8
	maxActiveOverlays = 64
)

type overlayMatchSig struct {
	enabled      bool
	triggerWidth float32
	viewWidth    float32
	visualRootID NodeID
	rawMinWidth  layout.Dimension
}

type overlayCold struct {
	state                 overlayState
	ovDirty               overlayDirtyFlags
	pendingInhMask        inheritedDirtyMask
	spec                  overlaySnapshot
	inheritedCtx          inheritedStyleCtx
	hasInheritedCtx       bool
	placed                PlacedOverlay
	flippedHorizontal     bool
	flippedVertical       bool
	lastMatchSig          overlayMatchSig
	layoutErr             error
	pendingParentMigrated bool
	anchorHostOverlay     NodeID
	lastAnchorDir         LayoutDirection
	lastInheritBesideFlip bool
	// Main-tree-only interaction and observation fields (excluded from Oracle comparison).
	openSeq             uint64
	dismissedEpoch      uint64
	dismissState        overlayDismissState
	lastDeliveredPlaced PlacedOverlay
	hasDeliveredPlaced  bool
	lastDiagSig         overlayDiagSig
	hasDiagSig          bool
}

type overlayScratch struct {
	queue                      []*RenderNode
	nextQueue                  []*RenderNode
	dfs                        []NodeID
	placedOrder                []NodeID
	deactivated                []NodeID
	frameGKs                   map[GlobalKey]NodeID
	frameRefs                  map[*Ref]NodeID
	frameOverflowStates        map[*OverflowState]NodeID
	ovPendingRefs              map[*Ref]NodeID
	seenTextStates             map[*TextFieldState]NodeID
	frameScrollControllers     map[*ScrollController]NodeID
	ovPendingScrollControllers map[*ScrollController]NodeID
	ovProcessed                map[NodeID]struct{}
	placedReady                map[NodeID]struct{}
	pendingSet                 map[NodeID]struct{}
	cleanVerified              map[NodeID]struct{}
}

func (s *overlayScratch) resetFast() {
	s.queue = s.queue[:0]
	s.nextQueue = s.nextQueue[:0]
	s.dfs = s.dfs[:0]
	s.placedOrder = s.placedOrder[:0]
	s.deactivated = s.deactivated[:0]
}

func (s *overlayScratch) ensureMaps() {
	if s.frameGKs == nil {
		s.frameGKs = make(map[GlobalKey]NodeID)
	}
	if s.frameRefs == nil {
		s.frameRefs = make(map[*Ref]NodeID)
	}
	if s.frameOverflowStates == nil {
		s.frameOverflowStates = make(map[*OverflowState]NodeID)
	}
	if s.ovPendingRefs == nil {
		s.ovPendingRefs = make(map[*Ref]NodeID)
	}
	if s.seenTextStates == nil {
		s.seenTextStates = make(map[*TextFieldState]NodeID)
	}
	if s.frameScrollControllers == nil {
		s.frameScrollControllers = make(map[*ScrollController]NodeID)
	}
	if s.ovPendingScrollControllers == nil {
		s.ovPendingScrollControllers = make(map[*ScrollController]NodeID)
	}
	if s.ovProcessed == nil {
		s.ovProcessed = make(map[NodeID]struct{})
	}
	if s.placedReady == nil {
		s.placedReady = make(map[NodeID]struct{})
	}
	if s.pendingSet == nil {
		s.pendingSet = make(map[NodeID]struct{})
	}
	if s.cleanVerified == nil {
		s.cleanVerified = make(map[NodeID]struct{})
	}
}

func (s *overlayScratch) clearAll() {
	clear(s.queue)
	s.queue = s.queue[:0]
	clear(s.nextQueue)
	s.nextQueue = s.nextQueue[:0]
	s.dfs = s.dfs[:0]
	s.placedOrder = s.placedOrder[:0]
	s.deactivated = s.deactivated[:0]
	clear(s.frameGKs)
	clear(s.frameRefs)
	if len(s.frameOverflowStates) > overflowScratchRetainCap {
		s.frameOverflowStates = nil
	} else {
		clear(s.frameOverflowStates)
	}
	clear(s.ovPendingRefs)
	clear(s.seenTextStates)
	clear(s.frameScrollControllers)
	clear(s.ovPendingScrollControllers)
	clear(s.ovProcessed)
	clear(s.placedReady)
	clear(s.pendingSet)
	clear(s.cleanVerified)
}

type overlayPhaseResult struct {
	layoutsChanged  bool
	mainRecovered   bool
	needMainRestart bool
	deactivated     []NodeID
}

type fastPathPanic struct {
	ovID     NodeID
	pep      phaseErrorPanic
	isLayout bool
}

type presentRestartState struct {
	forceStyleAndLayout      bool
	forceSummary             bool
	forceOverlays            bool
	phase1Ran                bool
	mainRecovered            bool
	vpChanged                bool
	skipPaint                bool
	width                    float32
	height                   float32
	scale                    float32
	baseTheme                *Theme
	baseDir                  LayoutDirection
	trackOracle              bool
	oracleStyleDone          bool
	oracleLayoutDone         bool
	oracleSummaryDone        bool
	builtOverlays            map[NodeID]struct{}
	tombstoneGKs             map[GlobalKey]struct{}
	phase1Refs               map[*Ref]NodeID
	phase1RefsPending        bool
	needLiveRefCommit        bool
	phase1TextStates         map[*TextFieldState]NodeID
	phase1TextPending        bool
	needLiveTextCommit       bool
	phase1ScrollControllers  map[*ScrollController]NodeID
	phase1ScrollPending      bool
	needLiveScrollCtrlCommit bool
	fastPathPanic            *fastPathPanic
	mainLayoutsChanged       bool
	overlayLayoutsChanged    bool
	deactivatedOverlays      []NodeID
	overlayPlacedOrder       [maxActiveOverlays]NodeID
	overlayPlacedLen         int
	overlayOrderPublished    bool
	relocatedOverlays        [maxActiveOverlays]NodeID
	relocatedLen             int
	frameCutoffSeq           uint64
	scrollBatch              scrollCmdBatch
	scrollUndo               scrollFrameUndo
	explicitBuf              [4]executedExplicitScroll
	explicitLen              int
	explicitExtra            []executedExplicitScroll
	hadExplicitScroll        bool
	suppressedFocusSeq       uint64
	consumedOwnersBuf        [4]scrollConsumedOwner
	consumedOwnersLen        int
	consumedOwnersExtra      []scrollConsumedOwner
}

func (st *presentRestartState) recordRelocatedOverlay(t *treeStore, id NodeID) {
	if st == nil || !id.Valid() {
		return
	}
	for i := range st.relocatedLen {
		if st.relocatedOverlays[i] == id {
			return
		}
	}
	if st.relocatedLen >= len(st.relocatedOverlays) {
		kept := 0
		for i := range st.relocatedLen {
			candID := st.relocatedOverlays[i]
			n := t.arena.resolve(candID)
			if n == nil || n.flags&flagDead != 0 {
				continue
			}
			if ov := n.overlayCold(); ov == nil || ov.state != overlayActive {
				continue
			}
			st.relocatedOverlays[kept] = candID
			kept++
		}
		st.relocatedLen = kept
		if st.relocatedLen >= len(st.relocatedOverlays) {
			st.overlayLayoutsChanged = true
			return
		}
	}
	st.relocatedOverlays[st.relocatedLen] = id
	st.relocatedLen++
}

func (st *presentRestartState) recordTombstone(gk GlobalKey) {
	if st == nil || !gk.Valid() {
		return
	}
	if st.tombstoneGKs == nil {
		st.tombstoneGKs = make(map[GlobalKey]struct{})
	}
	st.tombstoneGKs[gk] = struct{}{}
}

func (st *presentRestartState) importPhase1Tombstones(seen map[GlobalKey]NodeID) {
	if st == nil || len(seen) == 0 {
		return
	}
	for gk, id := range seen {
		if id == 0 {
			st.recordTombstone(gk)
		}
	}
}

func (st *presentRestartState) markBuiltOverlay(id NodeID) {
	if st == nil || !id.Valid() {
		return
	}
	if st.builtOverlays == nil {
		st.builtOverlays = make(map[NodeID]struct{})
	}
	st.builtOverlays[id] = struct{}{}
}

func (st *presentRestartState) hasBuiltOverlay(id NodeID) bool {
	if st == nil || len(st.builtOverlays) == 0 {
		return false
	}
	_, ok := st.builtOverlays[id]
	return ok
}

func (st *presentRestartState) purgeBuiltOverlay(id NodeID) {
	if st == nil || len(st.builtOverlays) == 0 {
		return
	}
	delete(st.builtOverlays, id)
}

func (st *presentRestartState) purgeBuiltOverlaysInSubtree(roots []*RenderNode) {
	if st == nil || len(st.builtOverlays) == 0 || len(roots) == 0 {
		return
	}
	var walk func(n *RenderNode)
	walk = func(n *RenderNode) {
		if n == nil || n.flags&flagDead != 0 {
			return
		}
		if n.isOverlayHost() {
			delete(st.builtOverlays, n.id)
		}
		for _, ch := range n.children {
			walk(ch)
		}
	}
	for _, r := range roots {
		walk(r)
	}
}

func (st *presentRestartState) markNeedLiveRefCommit() {
	if st == nil {
		return
	}
	st.needLiveRefCommit = true
	st.phase1RefsPending = false
	st.phase1Refs = nil
	st.needLiveTextCommit = true
	st.phase1TextPending = false
	st.phase1TextStates = nil
}

func (st *presentRestartState) markNeedLiveScrollCtrlCommit() {
	if st == nil {
		return
	}
	st.needLiveScrollCtrlCommit = true
	st.phase1ScrollPending = false
	st.phase1ScrollControllers = nil
}

func (st *presentRestartState) clearFastPathPanicForOverlay(ovID NodeID) {
	if st != nil && st.fastPathPanic != nil && st.fastPathPanic.ovID == ovID {
		st.fastPathPanic = nil
	}
}

type overlayRunCtx struct {
	baseTheme       *Theme
	baseDir         LayoutDirection
	width           float32
	height          float32
	scale           float32
	viewport        Rect
	forceAll        bool
	mainLayoutsRan  bool
	vpChanged       bool
	hasPendingBuild bool
	res             overlayPhaseResult
}

func (p *framePipeline) commitFinalFrameRefs(root *RenderNode, st *presentRestartState) {
	if st == nil {
		return
	}
	if st.needLiveRefCommit {
		p.tree.commitLiveRefs(root)
	} else if st.phase1RefsPending {
		p.tree.commitRefs(st.phase1Refs)
	}
	st.needLiveRefCommit = false
	st.phase1RefsPending = false
	st.phase1Refs = nil
}

func (p *framePipeline) commitFinalFrameTextHosts(root *RenderNode, st *presentRestartState) {
	if st == nil {
		return
	}
	if st.needLiveTextCommit {
		p.tree.commitLiveTextFieldHosts(root)
	} else if st.phase1TextPending {
		p.tree.commitTextFieldHosts(st.phase1TextStates)
	}
	st.needLiveTextCommit = false
	st.phase1TextPending = false
	st.phase1TextStates = nil
}

func (p *framePipeline) commitFinalFrameScrollControllers(root *RenderNode, st *presentRestartState) {
	if st == nil {
		return
	}
	if st.needLiveScrollCtrlCommit {
		p.tree.commitLiveScrollControllers(root)
	} else if st.phase1ScrollPending {
		p.tree.commitScrollControllers(st.phase1ScrollControllers)
	}
	st.needLiveScrollCtrlCommit = false
	st.phase1ScrollPending = false
	st.phase1ScrollControllers = nil
}

func (p *framePipeline) commitFinalFrameState(root *RenderNode, st *presentRestartState) {
	p.commitFinalFrameRefs(root, st)
	p.commitFinalFrameTextHosts(root, st)
	p.commitFinalFrameScrollControllers(root, st)
	if !p.verifyOnly && p.win != nil {
		p.commitFinalOverlayOpenSeqs(st)
	}
}

func (p *framePipeline) finishPresentStages(finalRoot *RenderNode, st *presentRestartState) {
	p.commitFinalFrameState(finalRoot, st)
	if !p.verifyOnly && p.win != nil {
		p.processRemainingScrollCommands(st)
		p.resolveFinalScrollFocusSuppression(st)
		p.finalizeScrollBatchBeforeOracle(st)
	}
}

func (p *framePipeline) commitFinalOverlayOpenSeqs(st *presentRestartState) {
	if p == nil || p.verifyOnly || p.win == nil || p.tree == nil || len(p.tree.overlays) == 0 {
		return
	}
	assignSeq := func(id NodeID) {
		ovNode := p.tree.arena.resolve(id)
		if ovNode == nil || ovNode.flags&flagDead != 0 {
			return
		}
		ov := ovNode.overlayCold()
		if ov == nil || ov.state != overlayActive || ov.openSeq != 0 {
			return
		}
		p.win.nextOverlayOpenSeq++
		ov.openSeq = p.win.nextOverlayOpenSeq
	}
	if st != nil && st.overlayOrderPublished {
		for _, id := range st.overlayPlacedOrder[:st.overlayPlacedLen] {
			assignSeq(id)
		}
	}
	for _, id := range p.tree.overlays {
		assignSeq(id)
	}
}

func (p *framePipeline) runPresentStagesWithRestart(st *presentRestartState) *RenderNode {
	p.tree.presentedScale = normalizeScale(st.scale)
	p.freezeScrollBatchForFrame(st)
	for {
		root := p.tree.rootNode()
		if root == nil {
			p.clearEmptyCanvasState()
			p.tree.clearOverlays()
			p.tree.sem.dirty = true
			st.overlayPlacedLen = 0
			st.overlayOrderPublished = false
			if st.skipPaint {
				if p.tree.canTrackAnim() {
					p.tree.anim.reset()
				}
				p.tree.nodeErrors = p.tree.nodeErrors[:0]
				p.render.visualStale = true
				p.lastWidth, p.lastHeight, p.lastScale = st.width, st.height, st.scale
			} else {
				p.clearEmptyFrame(st.baseTheme, st.width, st.height, st.scale)
			}
			p.finishPresentStages(nil, st)
			return nil
		}
		if st.vpChanged {
			p.render.visualStale = true
		}
		if !p.verifyOnly && p.win != nil && (root.dirty&(dirtyStyle|subDirtyStyle) != 0 || root.inhDirtyMask() != 0) {
			p.win.ensurePreFrameFocusSnapshot(p.tree)
		}
		forceStyle := st.forceStyleAndLayout && !st.oracleStyleDone
		prevRounds := p.frameRecoveryRounds
		p.runStylePhaseTx(root, st.baseTheme, st.baseDir, forceStyle, st)
		if p.frameRecoveryRounds != prevRounds {
			st.mainRecovered = true
		}
		if st.trackOracle {
			st.oracleStyleDone = true
		}
		root = p.tree.rootNode()
		if root == nil {
			continue
		}
		forceLayout := st.forceStyleAndLayout && !st.oracleLayoutDone
		layoutsBefore := p.counters.Layouts
		prevRounds = p.frameRecoveryRounds
		p.runLayoutPhaseTx(root, st.width, st.height, st.scale, forceLayout, st)
		if p.frameRecoveryRounds != prevRounds {
			st.mainRecovered = true
		}
		if st.trackOracle {
			st.oracleLayoutDone = true
		}
		mainLayoutsRan := p.counters.Layouts != layoutsBefore
		if mainLayoutsRan {
			st.mainLayoutsChanged = true
		}
		root = p.tree.rootNode()
		if root == nil {
			continue
		}
		p.processScrollCommandsForDomain(st, nil, 0)
		needOverlay := st.forceOverlays ||
			st.phase1Ran ||
			st.mainRecovered ||
			mainLayoutsRan ||
			st.vpChanged ||
			!st.scrollBatch.empty() ||
			(p.win != nil && !p.verifyOnly && p.win.scroll.offsetsDirty) ||
			root.dirty&subDirtyOverlay != 0
		if needOverlay {
			if p.tree.overlayHostCount == 0 && len(p.tree.overlays) == 0 {
				clearOverlaySubDirty(root)
				st.fastPathPanic = nil
				st.overlayPlacedLen = 0
				st.overlayOrderPublished = false
				st.phase1Ran = false
				st.mainRecovered = false
			} else {
				res := p.runOverlayPhase(root, st, mainLayoutsRan)
				if res.layoutsChanged {
					st.overlayLayoutsChanged = true
				}
				if res.mainRecovered {
					st.mainRecovered = true
				}
				if len(res.deactivated) > 0 {
					st.deactivatedOverlays = append(st.deactivatedOverlays, res.deactivated...)
				}
				if res.needMainRestart {
					st.phase1Ran = false
					st.mainRecovered = true
					continue
				}
				st.phase1Ran = false
				st.mainRecovered = false
			}
		}
		st.vpChanged = false
		viewport := Rect{Width: st.width, Height: st.height}
		forceSummary := st.forceSummary && !st.oracleSummaryDone
		p.runSummaryPhase(root, st.baseTheme, viewport, forceSummary)
		if st.trackOracle {
			st.oracleSummaryDone = true
		}
		p.resolveEditableFrames(root, st.scale)
		if st.skipPaint {
			p.render.visualStale = true
			finalRoot := p.tree.rootNode()
			p.finishPresentStages(finalRoot, st)
			return finalRoot
		}
		p.layoutResetInPaint = false
		if !p.runPaintPhaseTx(root, st.baseTheme, st.width, st.height, st.scale, st) {
			finalRoot := p.tree.rootNode()
			p.finishPresentStages(finalRoot, st)
			return finalRoot
		}
		st.mainRecovered = true
	}
}

func (p *framePipeline) runOverlayPhase(root *RenderNode, st *presentRestartState, mainLayoutsRan bool) overlayPhaseResult {
	p.checkWritablePhase("runOverlayPhase")
	ctx := &overlayRunCtx{
		baseTheme:      st.baseTheme,
		baseDir:        st.baseDir,
		width:          st.width,
		height:         st.height,
		scale:          normalizeScale(st.scale),
		viewport:       Rect{Width: st.width, Height: st.height},
		forceAll:       st.forceOverlays,
		mainLayoutsRan: mainLayoutsRan,
		vpChanged:      st.vpChanged,
	}
	if !st.forceOverlays && !st.phase1Ran && !st.mainRecovered && p.canRunOverlayFastPath(root, ctx) {
		done, res, fp := p.runOverlayFastPath(root, ctx, st)
		if fp != nil {
			st.fastPathPanic = fp
		}
		if done {
			return res
		}
	}
	return p.runOverlaySlowPath(root, ctx, st)
}

func (p *framePipeline) overlayTriggerAndFlip(ov *overlayCold, anchor anchorGeometry) (trigger Rect, inheritBesideFlip bool) {
	trigger = anchor.rect
	if anchor.kind == anchorRootFallback {
		trigger = Rect{}
	}
	if ov.spec.placement == OverlayBeside && anchor.hostOverlay != 0 {
		if hostNode := p.tree.arena.resolve(anchor.hostOverlay); hostNode != nil {
			if hostOv := hostNode.overlayCold(); hostOv != nil && hostOv.spec.placement == OverlayBeside && hostOv.flippedHorizontal {
				inheritBesideFlip = true
			}
		}
	}
	return trigger, inheritBesideFlip
}

func (p *framePipeline) overlayNeedsLayoutAndPlace(
	ovNode *RenderNode,
	ov *overlayCold,
	anchor anchorGeometry,
	visRoot *RenderNode,
	ctx *overlayRunCtx,
	st *presentRestartState,
	needBuild bool,
	prevActive bool,
) bool {
	if needBuild || !prevActive || ctx.forceAll || ctx.vpChanged ||
		ov.ovDirty&(ovDirtySpec|ovDirtyLayout) != 0 ||
		p.overlayNeedsMatchResync(ov, visRoot, ctx.width) ||
		(st != nil && st.fastPathPanic != nil && st.fastPathPanic.isLayout && st.fastPathPanic.ovID == ovNode.id) {
		return true
	}
	if ov.anchorHostOverlay != anchor.hostOverlay {
		return true
	}
	if visRoot == nil {
		return ov.placed != (PlacedOverlay{}) || ov.lastAnchorDir != 0 || ov.lastInheritBesideFlip
	}
	trigger, inheritBesideFlip := p.overlayTriggerAndFlip(ov, anchor)
	if trigger != ov.placed.TriggerRect || ov.lastAnchorDir != anchor.dir {
		return true
	}
	return ov.spec.placement == OverlayBeside && anchor.hostOverlay != 0 && inheritBesideFlip != ov.lastInheritBesideFlip
}

func (p *framePipeline) canRunOverlayFastPath(root *RenderNode, ctx *overlayRunCtx) bool {
	if root == nil {
		return true
	}
	if p.tree.overlayHostCount != len(p.tree.overlays) {
		return false
	}
	multiOverlay := len(p.tree.overlays) > 1
	if multiOverlay && (ctx.mainLayoutsRan || ctx.vpChanged) {
		return false
	}
	dirtyStyleCount := 0
	hasCrossLayerDep := false
	for i, id := range p.tree.overlays {
		ovNode := p.tree.arena.resolve(id)
		if ovNode == nil || ovNode.flags&flagHidden != 0 {
			return false
		}
		ov := ovNode.overlayCold()
		if ov == nil || ov.state != overlayActive {
			return false
		}
		if ov.ovDirty&(ovDirtySpec|ovDirtyContent|ovDirtySubReconcile) != 0 || p.ovHostSubNeedsRun(ovNode) {
			return false
		}
		if multiOverlay {
			visRoot := firstLayoutVisualChildNode(ovNode)
			if ov.ovDirty&ovDirtyLayout != 0 || ov.pendingInhMask != 0 || p.overlayNeedsMatchResync(ov, visRoot, ctx.width) {
				return false
			}
		}
		anchor := p.resolveVisibleAnchorGeometry(ovNode, ov, nil, nil, nil, false, false)
		if anchor.kind != anchorResolved && anchor.kind != anchorRootFallback {
			return false
		}
		// Allow forward-ordered multi-overlay pure scrolling on the fast path;
		// fall back to slow path when an overlay depends on a later sibling.
		if anchor.hostOverlay != 0 && indexOfNodeID(p.tree.overlays[:i], anchor.hostOverlay) < 0 {
			return false
		}
		if ov.ovDirty&ovDirtyStyle != 0 || ov.pendingInhMask != 0 {
			dirtyStyleCount++
		}
		if anchor.hostOverlay != 0 || enclosingOverlay(ovNode.parentPtr) != nil {
			hasCrossLayerDep = true
		}
	}
	if multiOverlay && dirtyStyleCount >= 2 && hasCrossLayerDep {
		return false
	}
	return true
}

func (p *framePipeline) runOverlayFastPath(root *RenderNode, ctx *overlayRunCtx, st *presentRestartState) (bool, overlayPhaseResult, *fastPathPanic) {
	p.ovScratch.resetFast()
	if len(p.tree.overlays) == 0 {
		clearOverlaySubDirty(root)
		return true, ctx.res, nil
	}
	multiOverlay := len(p.tree.overlays) > 1
	for _, id := range p.tree.overlays {
		ovNode := p.tree.arena.resolve(id)
		ov := ovNode.overlayCold()
		if ovNode == nil || ov == nil || ov.state != overlayActive || ovNode.flags&flagHidden != 0 {
			return false, overlayPhaseResult{}, nil
		}
		// Symmetric guard: an outer layer's paint-only inherited style update may populate a nested layer's pendingInhMask.
		if multiOverlay && ov.pendingInhMask != 0 {
			return false, overlayPhaseResult{}, nil
		}
		needStyle := ov.ovDirty&ovDirtyStyle != 0 || ov.pendingInhMask != 0
		if needStyle {
			if !p.verifyOnly && p.win != nil {
				p.win.ensurePreFrameFocusSnapshot(p.tree)
			}
			styleCtx := overlayInheritedCtxWithFallback(ov, ctx.baseTheme, ctx.baseDir)
			pep := p.resolveOverlayStyleChildrenSafe(ovNode, styleCtx, ov.pendingInhMask, false)
			if pep != nil {
				return false, overlayPhaseResult{}, &fastPathPanic{ovID: ovNode.id, pep: *pep, isLayout: false}
			}
			ov.pendingInhMask = 0
			ov.ovDirty &^= ovDirtyStyle
		}
		visRoot := firstLayoutVisualChildNode(ovNode)
		if multiOverlay && (ov.ovDirty&ovDirtyLayout != 0 || p.overlayNeedsMatchResync(ov, visRoot, ctx.width)) {
			return false, overlayPhaseResult{}, nil
		}
		anchor := p.resolveVisibleAnchorGeometry(ovNode, ov, nil, nil, nil, false, false)
		if anchor.kind != anchorResolved && anchor.kind != anchorRootFallback {
			return false, overlayPhaseResult{}, nil
		}
		needLayout := p.overlayNeedsLayoutAndPlace(ovNode, ov, anchor, visRoot, ctx, st, false, true)
		didLayout := false
		if needLayout {
			layoutRes, pep := p.layoutAndPlaceOverlayCore(ovNode, ov, anchor, ctx)
			if pep != nil {
				return false, overlayPhaseResult{}, &fastPathPanic{ovID: ovNode.id, pep: *pep, isLayout: true}
			}
			if layoutRes.layoutsChanged {
				st.recordRelocatedOverlay(p.tree, ovNode.id)
				didLayout = true
			}
		}
		p.processScrollCommandsForDomain(st, nil, ovNode.id)
		if didLayout || ctx.vpChanged || ov.ovDirty&ovDirtySummary != 0 {
			p.summarizeOverlayLayer(ovNode, ctx.baseTheme, ctx.viewport, false)
		}
		if ov.ovDirty&ovDirtyPaint != 0 {
			p.render.visualStale = true
		}
		ov.ovDirty &= ovDirtySemantics | ovDirtySubPaint
	}
	clearOverlaySubDirty(root)
	return true, ctx.res, nil
}

func (p *framePipeline) overlayNeedsMatchResync(ov *overlayCold, visRoot *RenderNode, viewWidth float32) bool {
	if visRoot == nil {
		return ov.lastMatchSig.visualRootID != 0
	}
	if visRoot.layoutID == invalidLayoutID {
		return true
	}
	if !ov.spec.matchWidth && !ov.lastMatchSig.enabled {
		return ov.lastMatchSig.visualRootID != visRoot.id
	}
	rs, _ := visRoot.effectiveResolvedStyle()
	raw := toLayoutStyle(rs, visRoot.effectiveLayoutDir(), visRoot.flags&flagStyleHidden != 0)
	return ov.lastMatchSig.enabled != ov.spec.matchWidth ||
		ov.lastMatchSig.visualRootID != visRoot.id ||
		ov.lastMatchSig.viewWidth != viewWidth ||
		ov.lastMatchSig.rawMinWidth != raw.MinSize.Width
}

func (p *framePipeline) runOverlaySlowPath(root *RenderNode, ctx *overlayRunCtx, tx *presentRestartState) overlayPhaseResult {
	tx.markNeedLiveRefCommit()
	tx.markNeedLiveScrollCtrlCommit()
	s := &p.ovScratch
	s.ensureMaps()
	defer s.clearAll()

	if !p.verifyOnly && p.win != nil {
		p.win.input.ensurePreFrameSnapshots(p.tree, p.now, true)
		p.win.ensurePreFrameFocusSnapshot(p.tree)
	}

	runBody := func() {
		// Seed tombstones accumulated across restarts in this frame before scanning live keys.
		for gk := range tx.tombstoneGKs {
			s.frameGKs[gk] = 0
		}
		// Seed main-tree GK/Ref baseline and discover direct top-level overlay hosts only.
		s.queue = s.queue[:0]
		p.scanLayerForOverlaySeed(root, s, true)

		// Process overlays in bounded layered rounds.
		for round := 0; round < maxOverlayRounds && len(s.queue) > 0; round++ {
			progress := p.runOverlayRound(s, ctx, tx)
			if ctx.res.needMainRestart {
				return
			}
			if !progress {
				break
			}
			s.queue, s.nextQueue = s.nextQueue, s.queue[:0]
			clear(s.pendingSet)
			for _, qn := range s.queue {
				s.pendingSet[qn.id] = struct{}{}
			}
		}

		// Monotonic pruning removes hidden/invalid/unbound overlays before reverse reachability classifies cycles vs max-rounds.
		if len(s.queue) > 0 {
			p.pruneUnresolvableOverlays(s, tx)
			p.classifyRemainingOverlays(s, tx)
		}

		// Single atomic publication of tree.overlays in declaration preorder DFS.
		p.publishOverlayOrder(root, s, tx)
		clearOverlaySubDirty(root)
		// Anti-swallow invariant: fail loud only if the target overlay stayed live and active.
		if tx.fastPathPanic != nil {
			if ovNode := p.tree.arena.resolve(tx.fastPathPanic.ovID); ovNode != nil && ovNode.flags&flagDead == 0 {
				if ov := ovNode.overlayCold(); ov != nil && ov.state == overlayActive {
					panic(tx.fastPathPanic.pep.err)
				}
			}
			tx.fastPathPanic = nil
		}
	}

	if p.shouldTrackPhase() {
		p.tree.app.withPhase(phaseBuild, runBody)
	} else {
		runBody()
	}
	if len(s.deactivated) > 0 {
		ctx.res.deactivated = append(ctx.res.deactivated, s.deactivated...)
	}
	return ctx.res
}

func (p *framePipeline) pruneUnresolvableOverlays(s *overlayScratch, tx *presentRestartState) {
	for {
		pruned := false
		for _, ovNode := range s.queue {
			if ovNode == nil || ovNode.flags&flagDead != 0 {
				continue
			}
			if _, done := s.ovProcessed[ovNode.id]; done {
				continue
			}
			ov := ovNode.overlayCold()
			if ov == nil {
				delete(s.pendingSet, ovNode.id)
				s.ovProcessed[ovNode.id] = struct{}{}
				pruned = true
				continue
			}
			if ovNode.flags&flagHidden != 0 || ov.spec.content == nil {
				p.deactivateOverlay(ovNode, overlayInactive, s, tx)
				delete(s.pendingSet, ovNode.id)
				s.ovProcessed[ovNode.id] = struct{}{}
				pruned = true
				continue
			}
			if sig, err := validateOverlaySpec(ov.spec); err != nil {
				p.rejectOverlay(ovNode, sig, err, s, tx)
				delete(s.pendingSet, ovNode.id)
				s.ovProcessed[ovNode.id] = struct{}{}
				pruned = true
				continue
			}
			anchor := p.resolveVisibleAnchorGeometry(ovNode, ov, s, s.frameRefs, s.ovPendingRefs, false, true)
			switch anchor.kind {
			case anchorSelfRejected:
				p.rejectOverlay(ovNode, overlayDiagSig{code: ovRejectSelfAnchor}, errOverlaySelfAnchor, s, tx)
			case anchorInvalid:
				p.deactivateOverlayPreservingReject(ovNode, s, tx)
			default:
				continue
			}
			delete(s.pendingSet, ovNode.id)
			s.ovProcessed[ovNode.id] = struct{}{}
			pruned = true
		}
		if !pruned {
			return
		}
	}
}

func (p *framePipeline) classifyRemainingOverlays(s *overlayScratch, tx *presentRestartState) {
	var rem []*RenderNode
	for _, ovNode := range s.queue {
		if ovNode == nil || ovNode.flags&flagDead != 0 {
			continue
		}
		if _, done := s.ovProcessed[ovNode.id]; done {
			continue
		}
		rem = append(rem, ovNode)
	}
	if len(rem) == 0 {
		return
	}
	maxRoundsSet := make(map[NodeID]struct{}, len(rem))
	for _, ovNode := range rem {
		ov := ovNode.overlayCold()
		anchor := p.resolveVisibleAnchorGeometry(ovNode, ov, s, s.frameRefs, s.ovPendingRefs, false, true)
		if anchor.kind == anchorResolved || anchor.kind == anchorRootFallback {
			maxRoundsSet[ovNode.id] = struct{}{}
		}
	}
	for {
		added := false
		for _, ovNode := range rem {
			if _, ok := maxRoundsSet[ovNode.id]; ok {
				continue
			}
			host := p.resolveOverlayDepHost(ovNode, ovNode.overlayCold(), s)
			for cur := host; cur != nil; cur = enclosingOverlay(cur.parentPtr) {
				if _, ok := maxRoundsSet[cur.id]; ok {
					maxRoundsSet[ovNode.id] = struct{}{}
					added = true
					break
				}
			}
		}
		if !added {
			break
		}
	}
	for _, ovNode := range rem {
		if _, isMax := maxRoundsSet[ovNode.id]; isMax {
			p.rejectOverlay(ovNode, overlayDiagSig{code: ovRejectMaxRounds}, errOverlayMaxRoundsExceeded, s, tx)
		} else {
			p.rejectOverlay(ovNode, overlayDiagSig{code: ovRejectAnchorCycle}, errOverlayAnchorCycle, s, tx)
		}
		delete(s.pendingSet, ovNode.id)
		s.ovProcessed[ovNode.id] = struct{}{}
	}
}

func (p *framePipeline) resolveOverlayDepHost(ovNode *RenderNode, ov *overlayCold, s *overlayScratch) *RenderNode {
	if ov == nil {
		return nil
	}
	spec := ov.spec
	if spec.hasPosition || spec.hasAnchorRect {
		return nil
	}
	if spec.anchorNode != 0 {
		targetID := spec.anchorNode
		if p.tree.arena.isVerifyArena {
			rid, ok := p.tree.verifyMainToRef[spec.anchorNode]
			if !ok {
				return nil
			}
			targetID = rid
		}
		return enclosingOverlay(p.tree.arena.resolve(targetID))
	}
	if spec.anchorRef != nil {
		targetID, _ := p.resolveAnchorRefReadOnly(spec.anchorRef, s.frameRefs, s.ovPendingRefs, s, false)
		if !targetID.Valid() {
			return nil
		}
		return enclosingOverlay(p.tree.arena.resolve(targetID))
	}
	for cur := ovNode.parentPtr; cur != nil; cur = cur.parentPtr {
		if cur.isOverlayHost() {
			return cur
		}
		if !cur.isTransparentHost() {
			return nil
		}
	}
	return nil
}

func (p *framePipeline) runOverlayRound(s *overlayScratch, ctx *overlayRunCtx, tx *presentRestartState) bool {
	s.nextQueue = s.nextQueue[:0]
	clear(s.pendingSet)
	for _, qn := range s.queue {
		if qn != nil && qn.flags&flagDead == 0 {
			s.pendingSet[qn.id] = struct{}{}
		}
	}
	progress := false
	for idx, ovNode := range s.queue {
		if ovNode == nil || ovNode.flags&flagDead != 0 {
			continue
		}
		if _, alreadyDone := s.ovProcessed[ovNode.id]; alreadyDone {
			continue
		}
		ctx.hasPendingBuild = p.hasRemainingOverlayWork(s, idx+1)
		status := p.processSingleOverlay(ovNode, s, ctx, tx)
		if ctx.res.needMainRestart {
			return false
		}
		switch status {
		case ovStepDeferred:
			s.nextQueue = append(s.nextQueue, ovNode)
		case ovStepProgressed:
			progress = true
		case ovStepRejectedOrInactive:
			progress = true
		default:
		}
	}
	return progress
}

type overlayStepStatus uint8

const (
	ovStepProgressed overlayStepStatus = iota
	ovStepDeferred
	ovStepRejectedOrInactive
)

func (p *framePipeline) hasRemainingOverlayWork(s *overlayScratch, fromIdx int) bool {
	if len(s.nextQueue) > 0 {
		return true
	}
	for i := fromIdx; i < len(s.queue); i++ {
		n := s.queue[i]
		if n != nil && n.flags&flagDead == 0 {
			return true
		}
	}
	return false
}

func (p *framePipeline) processSingleOverlay(ovNode *RenderNode, s *overlayScratch, ctx *overlayRunCtx, tx *presentRestartState) overlayStepStatus {
	ov := ovNode.overlayCold()
	if ov == nil {
		return ovStepRejectedOrInactive
	}
	if ovNode.flags&flagHidden != 0 || ov.spec.content == nil {
		p.deactivateOverlay(ovNode, overlayInactive, s, tx)
		s.ovProcessed[ovNode.id] = struct{}{}
		return ovStepRejectedOrInactive
	}
	if sig, err := validateOverlaySpec(ov.spec); err != nil {
		p.rejectOverlay(ovNode, sig, err, s, tx)
		s.ovProcessed[ovNode.id] = struct{}{}
		return ovStepRejectedOrInactive
	}
	anchor := p.resolveVisibleAnchorGeometry(ovNode, ov, s, s.frameRefs, s.ovPendingRefs, ctx.hasPendingBuild, true)
	switch anchor.kind {
	case anchorDeferKnown, anchorDeferUnbound:
		return ovStepDeferred
	case anchorSelfRejected:
		p.rejectOverlay(ovNode, overlayDiagSig{code: ovRejectSelfAnchor}, errOverlaySelfAnchor, s, tx)
		s.ovProcessed[ovNode.id] = struct{}{}
		return ovStepRejectedOrInactive
	case anchorInvalid:
		p.deactivateOverlayPreservingReject(ovNode, s, tx)
		s.ovProcessed[ovNode.id] = struct{}{}
		return ovStepRejectedOrInactive
	default:
	}

	if len(s.placedReady) >= maxActiveOverlays {
		p.rejectOverlay(ovNode, overlayDiagSig{code: ovRejectMaxLayers, detail: maxActiveOverlays}, errOverlayMaxLayersExceeded, s, tx)
		s.ovProcessed[ovNode.id] = struct{}{}
		return ovStepRejectedOrInactive
	}

	needBuild := p.overlayNeedsContentBuild(ovNode, ov, ctx, tx)
	prevActive := ov.state == overlayActive
	if !prevActive {
		ov.openSeq = 0
	}
	if needBuild {
		builtOK, needRestart := p.reconcileOverlayContent(ovNode, ov, s, ctx, tx)
		if needRestart {
			ctx.res.mainRecovered = true
			ctx.res.needMainRestart = true
			return ovStepRejectedOrInactive
		}
		if !builtOK {
			s.ovProcessed[ovNode.id] = struct{}{}
			return ovStepRejectedOrInactive
		}
		if len(ovNode.children) == 0 {
			p.deactivateOverlay(ovNode, overlayInactive, s, tx)
			s.ovProcessed[ovNode.id] = struct{}{}
			return ovStepRejectedOrInactive
		}
		ov.hasDiagSig = false
		ov.lastDiagSig = overlayDiagSig{}
		p.tree.ids.dirty = true
		p.tree.actionsDirty = true
		tx.markBuiltOverlay(ovNode.id)
	} else {
		// Verify clean reused overlay descendants against frameGKs/frameRefs/frameOverflowStates for cross-domain collisions.
		if p.verifyCleanOverlayDescendants(ovNode, s, ctx, tx) {
			return ovStepRejectedOrInactive
		}
		if len(ovNode.children) == 0 {
			p.deactivateOverlay(ovNode, overlayInactive, s, tx)
			s.ovProcessed[ovNode.id] = struct{}{}
			return ovStepRejectedOrInactive
		}
		ov.hasDiagSig = false
		ov.lastDiagSig = overlayDiagSig{}
		if !prevActive {
			p.tree.ids.dirty = true
			p.tree.actionsDirty = true
		}
	}

	styleCtx := overlayInheritedCtxWithFallback(ov, ctx.baseTheme, ctx.baseDir)
	_, needRestart, styleErr := p.runOverlayStylePhase(ovNode, styleCtx, s, tx, needBuild && ctx.forceAll)
	if styleErr != nil {
		panic(styleErr)
	}
	if needRestart {
		ctx.res.mainRecovered = true
		ctx.res.needMainRestart = true
		return ovStepRejectedOrInactive
	}

	visRoot := firstVisibleVisualChildNode(ovNode)
	didLayout := false
	needLayout := p.overlayNeedsLayoutAndPlace(ovNode, ov, anchor, visRoot, ctx, tx, needBuild, prevActive) ||
		(visRoot != nil && visRoot.layoutID != invalidLayoutID && p.tree.layout.HasPendingInSubtree(visRoot.layoutID))
	if needLayout {
		layoutRes := p.layoutAndPlaceOverlay(ovNode, ov, anchor, s, ctx, tx)
		if layoutRes.needMainRestart {
			ctx.res.mainRecovered = true
			ctx.res.needMainRestart = true
			return ovStepRejectedOrInactive
		}
		if layoutRes.layoutsChanged {
			tx.recordRelocatedOverlay(p.tree, ovNode.id)
			didLayout = true
		}
	} else {
		ov.ovDirty &^= ovDirtyLayout
	}

	p.processScrollCommandsForDomain(tx, s, ovNode.id)
	p.summarizeOverlayLayer(ovNode, ctx.baseTheme, ctx.viewport, ctx.forceAll)
	if ov.ovDirty&ovDirtyPaint != 0 || needBuild || !prevActive || didLayout {
		p.render.visualStale = true
	}
	if needBuild || !prevActive {
		ov.ovDirty |= ovDirtySemantics
	}
	ov.ovDirty &= ovDirtySemantics | ovDirtySubPaint
	s.ovProcessed[ovNode.id] = struct{}{}
	s.placedReady[ovNode.id] = struct{}{}
	s.placedOrder = append(s.placedOrder, ovNode.id)

	// Discover direct nested overlays inside this layer only after this layer succeeds.
	for _, ch := range ovNode.children {
		p.discoverDirectNestedOverlays(ch, s)
	}
	return ovStepProgressed
}

func (p *framePipeline) verifyCleanOverlayDescendants(ovNode *RenderNode, s *overlayScratch, ctx *overlayRunCtx, tx *presentRestartState) (needRestart bool) {
	if _, dup := s.cleanVerified[ovNode.id]; dup {
		return false
	}
	caught := p.scanOverlayDescendantsConflictsSafe(ovNode, s)
	if caught == nil {
		s.cleanVerified[ovNode.id] = struct{}{}
		return false
	}
	if isUncatchablePanic(caught) {
		panic(caught)
	}
	p.recoverBoundaryCascadeTx(ovNode.parentPtr, recoveredToError(caught), ctx.baseTheme, ctx.baseDir, s, tx)
	ctx.res.mainRecovered = true
	ctx.res.needMainRestart = true
	return true
}

func (p *framePipeline) overlayNeedsContentBuild(ovNode *RenderNode, ov *overlayCold, ctx *overlayRunCtx, tx *presentRestartState) bool {
	if ov.ovDirty&(ovDirtyContent|ovDirtySubReconcile) != 0 || p.ovHostSubNeedsRun(ovNode) {
		return true
	}
	if tx != nil && tx.hasBuiltOverlay(ovNode.id) {
		return false
	}
	return ov.state != overlayActive || ctx.forceAll
}

func (p *framePipeline) ovHostSubNeedsRun(ovNode *RenderNode) bool {
	return nodeBuildSubNeedsRun(ovNode, p.tree.app)
}

func (p *framePipeline) reconcileOverlayContent(ovNode *RenderNode, ov *overlayCold, s *overlayScratch, ctx *overlayRunCtx, tx *presentRestartState) (builtOK, needRestart bool) {
	tx.clearFastPathPanicForOverlay(ovNode.id)
	t := p.tree
	if !p.verifyOnly && p.win != nil {
		p.win.input.ensurePreFrameSnapshots(t, p.now, true)
		p.win.ensurePreFrameFocusSnapshot(t)
	}
	oldChildren := slices.Clone(ovNode.children)
	localSt := newPhase1State(t)
	baseCx := t.baseCx()
	baseCx.now = p.now
	baseCx.theme = ctx.baseTheme
	baseCx.layoutDir = ctx.baseDir
	localSt.baseCx = baseCx
	localSt.oracle = p.oracle
	localSt.cascadeDepth = p.frameRecoveryRounds
	if p.shouldTrackPhase() {
		localSt.onBoundaryError = p.enqueueBoundaryError
	}
	maps.Copy(localSt.seenGlobalKeys, s.frameGKs)
	for r, id := range s.frameRefs {
		localSt.recordSeenRef(r, id)
	}
	for os, id := range s.frameOverflowStates {
		localSt.recordSeenOverflowState(os, id)
	}
	for ts, id := range s.seenTextStates {
		localSt.recordSeenTextState(ts, id)
	}
	for c, id := range s.frameScrollControllers {
		localSt.recordSeenScrollController(c, id)
	}
	sub := ovNode.cold.buildSub
	rec := sub.beginRecord()
	committed := false
	var caught any
	var ovPath string
	if localSt.oracle != nil {
		ovPath = canonicalPathOfNode(ovNode)
	}
	func() {
		defer func() {
			if !committed {
				sub.abortRecord()
			}
			if r := recover(); r != nil {
				caught = r
			}
		}()
		bodyCx := t.buildNodeCx(ovNode, baseCx)
		bodyCx.readTarget = rec
		el := ov.spec.content(bodyCx)
		parentMigrated := ov.pendingParentMigrated
		ov.pendingParentMigrated = false
		t.replaceSingleChild(localSt, ovNode, bodyCx, el, parentMigrated, ovPath)
		sub.commitRecord()
		if t.canTrackAnim() {
			t.anim.setReconcileMoving(ovNode.id, rec.stillMoving)
		}
		committed = true
	}()
	if caught != nil {
		if isUncatchablePanic(caught) {
			panic(caught)
		}
		err := recoveredToError(caught)
		p.rollbackOverlayBuild(localSt, ovNode, oldChildren, s, tx)
		p.recoverBoundaryCascadeTx(ovNode.parentPtr, err, ctx.baseTheme, ctx.baseDir, s, tx)
		return false, true
	}

	t.finalizeDetached(localSt)
	if !p.verifyOnly {
		p.appendLifecycleFromPhase1(localSt)
	} else if len(localSt.pendingUnmount) > 0 {
		p.stageUnmountNodes(localSt.pendingUnmount)
		localSt.pendingUnmount = localSt.pendingUnmount[:0]
	}

	// Propagate both live keys and NodeID(0) tombstones from localSt into frameGKs.
	for gk, id := range localSt.seenGlobalKeys {
		if id == 0 {
			p.recordOverlayTombstone(gk, s, tx)
			continue
		}
		if _, active := localSt.activeNodes[id]; active {
			s.frameGKs[gk] = id
		}
	}
	for r, id := range localSt.seenRefs {
		if t.arena.resolve(id) != nil {
			s.frameRefs[r] = id
			s.ovPendingRefs[r] = id
		}
	}
	for os, id := range localSt.seenOverflowStates {
		if t.arena.resolve(id) != nil {
			s.frameOverflowStates[os] = id
		}
	}
	for ts, id := range localSt.seenTextStates {
		if t.arena.resolve(id) != nil {
			s.seenTextStates[ts] = id
		}
	}
	for c, id := range localSt.seenScrollControllers {
		if t.arena.resolve(id) != nil {
			s.frameScrollControllers[c] = id
			s.ovPendingScrollControllers[c] = id
		}
	}
	ov.ovDirty &^= ovDirtySpec | ovDirtyContent | ovDirtySubReconcile
	return true, false
}

func (p *framePipeline) rollbackOverlayBuild(localSt *phase1State, ovNode *RenderNode, oldChildren []*RenderNode, s *overlayScratch, tx *presentRestartState) {
	tx.purgeBuiltOverlay(ovNode.id)
	tx.clearFastPathPanicForOverlay(ovNode.id)
	tx.purgeBuiltOverlaysInSubtree(oldChildren)
	for _, u := range localSt.claimedOrder {
		if u != nil && u != ovNode {
			tx.purgeBuiltOverlaysInSubtree([]*RenderNode{u})
		}
	}
	if len(localSt.pendingMount) > 0 {
		clear(localSt.pendingMount)
		localSt.pendingMount = localSt.pendingMount[:0]
	}
	if s != nil {
		p.purgeSubtreeFromOverlayMaps(oldChildren, s)
		for _, u := range localSt.claimedOrder {
			if u != nil && u != ovNode {
				p.purgeSubtreeFromOverlayMaps([]*RenderNode{u}, s)
			}
		}
	}
	for _, u := range slices.Backward(localSt.claimedOrder) {
		if u == nil || u == ovNode {
			continue
		}
		p.stageSubtreeUnmount([]*RenderNode{u})
	}
	if len(oldChildren) > 0 {
		p.stageSubtreeUnmount(oldChildren)
	}
	// Preserve tombstones after purging dead nodes so sibling layers/fallbacks still detect collisions.
	for gk, id := range localSt.seenGlobalKeys {
		if id == 0 {
			p.recordOverlayTombstone(gk, s, tx)
		}
	}
	for _, u := range localSt.claimedOrder {
		if u != nil && u != ovNode {
			if gk := u.globalKey(); gk.Valid() {
				p.recordOverlayTombstone(gk, s, tx)
			}
		}
	}
	ovNode.children = nil
}

func (p *framePipeline) recordOverlayTombstone(gk GlobalKey, s *overlayScratch, tx *presentRestartState) {
	if !gk.Valid() {
		return
	}
	if s != nil {
		s.frameGKs[gk] = 0
	}
	tx.recordTombstone(gk)
}

func (p *framePipeline) purgeSubtreeFromOverlayMaps(roots []*RenderNode, s *overlayScratch) {
	var walk func(n *RenderNode)
	walk = func(n *RenderNode) {
		if n == nil || n.flags&flagDead != 0 {
			return
		}
		if gk := n.globalKey(); gk.Valid() && s.frameGKs[gk] == n.id {
			delete(s.frameGKs, gk)
		}
		if r := nodeRef(n); r != nil {
			if s.frameRefs[r] == n.id {
				delete(s.frameRefs, r)
			}
			if s.ovPendingRefs[r] == n.id {
				delete(s.ovPendingRefs, r)
			}
		}
		if os := nodeOverflowState(n); os != nil && s.frameOverflowStates[os] == n.id {
			delete(s.frameOverflowStates, os)
		}
		if ts := nodeTextFieldState(n); ts != nil && s.seenTextStates[ts] == n.id {
			delete(s.seenTextStates, ts)
		}
		if c := nodeScrollController(n); c != nil {
			if s.frameScrollControllers[c] == n.id {
				delete(s.frameScrollControllers, c)
			}
			if s.ovPendingScrollControllers[c] == n.id {
				delete(s.ovPendingScrollControllers, c)
			}
		}
		if n.isOverlayHost() {
			delete(s.placedReady, n.id)
			delete(s.ovProcessed, n.id)
			delete(s.cleanVerified, n.id)
		}
		for _, ch := range n.children {
			walk(ch)
		}
	}
	for _, r := range roots {
		walk(r)
	}
}

func (p *framePipeline) scanLayerForOverlaySeed(n *RenderNode, s *overlayScratch, queueOverlays bool) {
	if n == nil || n.flags&flagDead != 0 {
		return
	}
	if gk := n.globalKey(); gk.Valid() {
		if prev, dup := s.frameGKs[gk]; dup && prev != n.id {
			panic(errDuplicateGlobalKey)
		}
		s.frameGKs[gk] = n.id
	}
	if r := nodeRef(n); r != nil {
		if prev, dup := s.frameRefs[r]; dup && prev != n.id {
			panic(errDuplicateRef)
		}
		if p.tree.refOwnerConflict(r) {
			panic(errDuplicateRef)
		}
		s.frameRefs[r] = n.id
	}
	if os := nodeOverflowState(n); os != nil {
		checkOwnerMatch(os.ownerApp, p.tree.app, "OverflowRow")
		if prevID, dup := s.frameOverflowStates[os]; dup && prevID != n.id {
			panic(errDuplicateOverflowState)
		}
		if p.tree.overflowStateOwnerConflict(os) {
			panic(errDuplicateOverflowState)
		}
		s.frameOverflowStates[os] = n.id
	}
	if ts := nodeTextFieldState(n); ts != nil {
		if prev, dup := s.seenTextStates[ts]; dup && prev != n.id {
			panic(errDupTextFieldState)
		}
		if p.tree.textFieldStateOwnerConflict(ts) {
			panic(errDupTextFieldState)
		}
		s.seenTextStates[ts] = n.id
	}
	if c := nodeScrollController(n); c != nil {
		if prev, dup := s.frameScrollControllers[c]; dup && prev != n.id {
			panic(errDuplicateScrollController)
		}
		if p.tree.scrollControllerOwnerConflict(c) {
			panic(errDuplicateScrollController)
		}
		s.frameScrollControllers[c] = n.id
	}
	if n.isOverlayHost() {
		if queueOverlays {
			s.queue = append(s.queue, n)
			s.pendingSet[n.id] = struct{}{}
		}
		return
	}
	for _, ch := range n.children {
		p.scanLayerForOverlaySeed(ch, s, queueOverlays)
	}
}

func (p *framePipeline) scanOverlayDescendantsConflicts(ovNode *RenderNode, s *overlayScratch) {
	for _, ch := range ovNode.children {
		p.scanLayerForOverlaySeed(ch, s, false)
	}
}

func (p *framePipeline) scanOverlayDescendantsConflictsSafe(ovNode *RenderNode, s *overlayScratch) (caught any) {
	defer func() {
		if r := recover(); r != nil {
			caught = r
		}
	}()
	p.scanOverlayDescendantsConflicts(ovNode, s)
	return nil
}

func (p *framePipeline) discoverDirectNestedOverlays(n *RenderNode, s *overlayScratch) {
	if n == nil || n.flags&flagDead != 0 {
		return
	}
	if n.isOverlayHost() {
		if _, done := s.ovProcessed[n.id]; done {
			return
		}
		if _, queued := s.pendingSet[n.id]; queued {
			return
		}
		s.nextQueue = append(s.nextQueue, n)
		s.pendingSet[n.id] = struct{}{}
		return
	}
	for _, ch := range n.children {
		p.discoverDirectNestedOverlays(ch, s)
	}
}

func (p *framePipeline) resolveVisibleAnchorGeometry(
	ovNode *RenderNode,
	ov *overlayCold,
	s *overlayScratch,
	frameRefs map[*Ref]NodeID,
	ovPendingRefs map[*Ref]NodeID,
	hasPendingBuild bool,
	allowDefer bool,
) anchorGeometry {
	spec := ov.spec
	dir := ov.inheritedCtx.layoutDir
	if !ov.hasInheritedCtx {
		dir = p.tree.effectiveLayoutDir()
	}
	if spec.hasPosition {
		return anchorGeometry{kind: anchorResolved, rect: Rect{X: spec.position.X, Y: spec.position.Y}, dir: dir}
	}
	if spec.hasAnchorRect {
		return anchorGeometry{kind: anchorResolved, rect: clampAnchorRect(spec.anchorRect), dir: dir}
	}
	if spec.anchorNode != 0 {
		targetID := spec.anchorNode
		if p.tree.arena.isVerifyArena {
			rid, ok := p.tree.verifyMainToRef[spec.anchorNode]
			if !ok {
				return anchorGeometry{kind: anchorInvalid}
			}
			targetID = rid
		}
		return p.resolveExplicitAnchorNode(targetID, ovNode, s, allowDefer)
	}
	if spec.anchorRef != nil {
		targetID, refKind := p.resolveAnchorRefReadOnly(spec.anchorRef, frameRefs, ovPendingRefs, s, hasPendingBuild)
		if refKind == anchorDeferUnbound && allowDefer {
			return anchorGeometry{kind: anchorDeferUnbound}
		}
		if !targetID.Valid() {
			return anchorGeometry{kind: anchorInvalid}
		}
		return p.resolveExplicitAnchorNode(targetID, ovNode, s, allowDefer)
	}
	return p.resolveImplicitAncestorAnchor(ovNode, s, allowDefer)
}

func (p *framePipeline) resolveAnchorRefReadOnly(
	ref *Ref,
	frameRefs map[*Ref]NodeID,
	ovPendingRefs map[*Ref]NodeID,
	s *overlayScratch,
	hasPendingBuild bool,
) (NodeID, anchorKind) {
	if ref == nil {
		return 0, anchorInvalid
	}
	if s == nil {
		if id, ok := p.tree.refs[ref]; ok {
			if p.tree.arena.resolve(id) != nil {
				return id, anchorResolved
			}
		}
		return 0, anchorInvalid
	}
	if id, ok := ovPendingRefs[ref]; ok {
		return id, anchorResolved
	}
	if id, ok := frameRefs[ref]; ok {
		return id, anchorResolved
	}
	if id, ok := p.tree.refs[ref]; ok {
		if n := p.tree.arena.resolve(id); n != nil {
			host := enclosingOverlay(n)
			if host != nil {
				if _, processed := s.ovProcessed[host.id]; !processed {
					return id, anchorResolved
				}
			}
		}
	}
	if hasPendingBuild {
		return 0, anchorDeferUnbound
	}
	return 0, anchorInvalid
}

func (p *framePipeline) resolveExplicitAnchorNode(targetID NodeID, ovNode *RenderNode, s *overlayScratch, allowDefer bool) anchorGeometry {
	n := p.tree.arena.resolve(targetID)
	if n == nil {
		return anchorGeometry{kind: anchorInvalid}
	}
	if isDescendantOrSelf(n, ovNode) {
		return anchorGeometry{kind: anchorSelfRejected}
	}
	if n.isOverlayHost() {
		return anchorGeometry{kind: anchorInvalid}
	}
	if host := enclosingOverlay(n); host != nil {
		if status := checkExplicitAnchorHostReady(host, s, allowDefer); status != anchorResolved {
			return anchorGeometry{kind: status}
		}
	}
	if n.flags&(flagDead|flagHidden) != 0 {
		return anchorGeometry{kind: anchorInvalid}
	}
	geom := firstVisibleVisualChild(n)
	if geom == nil {
		return anchorGeometry{kind: anchorInvalid}
	}
	rect, valid := nodeWindowBounds(p.tree, geom)
	if !valid {
		return anchorGeometry{kind: anchorInvalid}
	}
	return anchorGeometry{
		kind:        anchorResolved,
		rect:        rect,
		dir:         geom.effectiveLayoutDir(),
		hostOverlay: enclosingOverlayID(geom),
	}
}

func checkExplicitAnchorHostReady(host *RenderNode, s *overlayScratch, allowDefer bool) anchorKind {
	if s == nil {
		if hostOv := host.overlayCold(); hostOv == nil || hostOv.state != overlayActive {
			return anchorInvalid
		}
		return anchorResolved
	}
	if _, ready := s.placedReady[host.id]; ready {
		return anchorResolved
	}
	if !allowDefer {
		return anchorInvalid
	}
	if _, queued := s.pendingSet[host.id]; queued {
		return anchorDeferKnown
	}
	if _, done := s.ovProcessed[host.id]; !done {
		return anchorDeferKnown
	}
	return anchorInvalid
}

func (p *framePipeline) resolveImplicitAncestorAnchor(ovNode *RenderNode, s *overlayScratch, allowDefer bool) anchorGeometry {
	fallbackDir := overlayInheritedCtx(ovNode.overlayCold(), p.tree).layoutDir
	for cur := ovNode.parentPtr; cur != nil; cur = cur.parentPtr {
		if cur.isOverlayHost() {
			if allowDefer && s != nil {
				if _, ready := s.placedReady[cur.id]; !ready {
					return anchorGeometry{kind: anchorDeferKnown}
				}
			}
			return anchorGeometry{kind: anchorRootFallback, dir: fallbackDir}
		}
		if cur.isTransparentHost() {
			continue
		}
		if cur.flags&(flagDead|flagHidden) != 0 {
			return anchorGeometry{kind: anchorInvalid}
		}
		rect, valid := nodeWindowBounds(p.tree, cur)
		if !valid {
			return anchorGeometry{kind: anchorInvalid}
		}
		return anchorGeometry{
			kind:        anchorResolved,
			rect:        rect,
			dir:         cur.effectiveLayoutDir(),
			hostOverlay: enclosingOverlayID(cur),
		}
	}
	return anchorGeometry{kind: anchorRootFallback, dir: fallbackDir}
}

func (p *framePipeline) deactivateOverlayPreservingReject(ovNode *RenderNode, s *overlayScratch, tx *presentRestartState) {
	ov := ovNode.overlayCold()
	if ov != nil && ov.state == overlayRejected && ov.ovDirty&ovDirtySpec == 0 {
		p.deactivateOverlay(ovNode, overlayRejected, s, tx)
		return
	}
	p.deactivateOverlay(ovNode, overlayInactive, s, tx)
}

func (p *framePipeline) rejectOverlay(ovNode *RenderNode, sig overlayDiagSig, err error, s *overlayScratch, tx *presentRestartState) {
	ov := ovNode.overlayCold()
	if ov == nil {
		return
	}
	p.deactivateOverlay(ovNode, overlayRejected, s, tx)
	if !ov.hasDiagSig || ov.lastDiagSig != sig {
		ov.lastDiagSig = sig
		ov.hasDiagSig = true
		p.reportOverlayError(err)
	}
}

func (p *framePipeline) reportOverlayError(err error) {
	if p == nil || err == nil || p.verifyOnly {
		return
	}
	if p.tree != nil && p.tree.app != nil && p.tree.app.isVerifyReadOnly() {
		return
	}
	if p.win != nil {
		p.win.reportWindowError(err)
		return
	}
	if p.tree != nil && p.tree.app != nil {
		p.tree.app.recordAppError(err)
	}
}

func (p *framePipeline) deactivateOverlay(ovNode *RenderNode, state overlayState, s *overlayScratch, tx *presentRestartState) {
	if ovNode == nil {
		return
	}
	ov := ovNode.overlayCold()
	if ov == nil {
		return
	}
	tx.purgeBuiltOverlay(ovNode.id)
	tx.clearFastPathPanicForOverlay(ovNode.id)
	wasActive := ov.state == overlayActive
	wasReady := false
	if s != nil {
		if _, ready := s.placedReady[ovNode.id]; ready {
			delete(s.placedReady, ovNode.id)
			wasReady = true
		}
	}
	if (wasActive || wasReady) && s != nil {
		s.deactivated = append(s.deactivated, ovNode.id)
	}
	ov.state = state
	ov.ovDirty = 0
	ov.pendingInhMask = 0
	ov.placed = PlacedOverlay{}
	ov.flippedHorizontal = false
	ov.flippedVertical = false
	ov.lastMatchSig = overlayMatchSig{}
	ov.layoutErr = nil
	ov.anchorHostOverlay = 0
	ov.lastAnchorDir = 0
	ov.lastInheritBesideFlip = false
	ov.openSeq = 0
	ov.dismissedEpoch = 0
	ov.dismissState = overlayDismissIdle
	ov.hasDeliveredPlaced = false
	ov.lastDeliveredPlaced = PlacedOverlay{}
	if state != overlayRejected {
		ov.hasDiagSig = false
		ov.lastDiagSig = overlayDiagSig{}
	}
	ovNode.bounds = Rect{}
	ovNode.clipRect = Rect{}
	ovNode.inkBounds = Rect{}
	ovNode.hitExtent = Rect{}
	ovNode.contentSize = Size{}
	ovNode.sub = 0
	ovNode.below = 0
	if ovNode.cold != nil && ovNode.cold.buildSub != nil {
		ovNode.cold.buildSub.clearDeps()
	}
	if p.tree.canTrackAnim() {
		p.tree.anim.clearNode(ovNode.id)
	}
	if len(ovNode.children) > 0 {
		p.deactivateNestedOverlays(ovNode.children, state, s, tx)
		if s != nil {
			p.purgeSubtreeFromOverlayMaps(ovNode.children, s)
		}
		p.stageSubtreeUnmount(ovNode.children)
		ovNode.children = nil
		p.tree.ids.dirty = true
		p.tree.actionsDirty = true
	}
	if wasActive || wasReady {
		p.tree.removeOverlayID(ovNode.id)
		p.tree.ids.dirty = true
		p.tree.actionsDirty = true
		p.render.visualStale = true
	}
}

func (p *framePipeline) deactivateNestedOverlays(nodes []*RenderNode, state overlayState, s *overlayScratch, tx *presentRestartState) {
	for _, n := range nodes {
		if n == nil || n.flags&flagDead != 0 {
			continue
		}
		if n.isOverlayHost() {
			p.deactivateOverlay(n, state, s, tx)
			continue
		}
		p.deactivateNestedOverlays(n.children, state, s, tx)
	}
}

func (p *framePipeline) publishOverlayOrder(root *RenderNode, s *overlayScratch, tx *presentRestartState) {
	s.dfs = s.dfs[:0]
	var walk func(n *RenderNode)
	walk = func(n *RenderNode) {
		if n == nil || n.flags&flagDead != 0 {
			return
		}
		if n.isOverlayHost() {
			if _, ready := s.placedReady[n.id]; !ready {
				return
			}
			ov := n.overlayCold()
			if ov == nil {
				return
			}
			ov.state = overlayActive
			ov.hasDiagSig = false
			ov.lastDiagSig = overlayDiagSig{}
			s.dfs = append(s.dfs, n.id)
		}
		for _, ch := range n.children {
			walk(ch)
		}
	}
	walk(root)
	// Deactivate any previously published overlays excluded from the converged preorder DFS.
	for _, oldID := range slices.Backward(p.tree.overlays) {
		if slices.Contains(s.dfs, oldID) {
			continue
		}
		if oldNode := p.tree.arena.resolve(oldID); oldNode != nil {
			if oldOv := oldNode.overlayCold(); oldOv != nil && oldOv.state == overlayActive {
				p.deactivateOverlay(oldNode, overlayInactive, s, tx)
			}
		}
	}
	if len(s.dfs) == 0 {
		if len(p.tree.overlays) > 0 {
			p.tree.sem.dirty = true
			p.tree.ids.dirty = true
		}
		p.tree.overlays = nil
		if tx != nil {
			tx.overlayPlacedLen = 0
			tx.overlayOrderPublished = false
		}
		return
	}
	if !slices.Equal(p.tree.overlays, s.dfs) {
		p.tree.overlays = append(p.tree.overlays[:0], s.dfs...)
		p.tree.sem.dirty = true
		p.tree.ids.dirty = true
	}
	if tx != nil {
		n := 0
		for _, id := range s.placedOrder {
			if _, ready := s.placedReady[id]; !ready {
				continue
			}
			if slices.Contains(tx.overlayPlacedOrder[:n], id) {
				continue
			}
			if n < len(tx.overlayPlacedOrder) {
				tx.overlayPlacedOrder[n] = id
				n++
			}
		}
		tx.overlayPlacedLen = n
		tx.overlayOrderPublished = true
	}
}

func (p *framePipeline) resolveOverlayHostStyle(n *RenderNode, parentCtx inheritedStyleCtx, inhMask inheritedDirtyMask, forceAll bool) {
	if n == nil || n.flags&flagDead != 0 {
		return
	}
	ov := n.overlayCold()
	if ov == nil {
		return
	}
	effMask := inhMask | n.inhDirtyMask()
	hadSelfDirty := n.dirty&dirtyStyle != 0
	hadSubDirty := n.dirty&subDirtyStyle != 0
	if !forceAll && !hadSelfDirty && !hadSubDirty && effMask == 0 && ov.hasInheritedCtx {
		return
	}
	prevFlags := n.flags
	childCtx := parentCtx
	childInh := effMask
	if thOv := n.themeOverride(); thOv != nil {
		childCtx.theme = thOv
		themeChanged := effMask&inhTheme != 0 || forceAll
		if !childCtx.hasExplicitFontSize {
			nextSize := resolveThemeFontSize(thOv)
			if nextSize != childCtx.fontSize {
				childCtx.fontSize = nextSize
				if themeChanged {
					childInh |= inhTextStyle
				}
			}
		}
		if !childCtx.hasExplicitFamily && thOv.FontFamily.id != childCtx.family {
			childCtx.family = thOv.FontFamily.id
			if themeChanged {
				childInh |= inhTextStyle
			}
		}
	}
	effPrivate := n.flags&flagOwnPrivate != 0 || childCtx.private
	effDisabled := n.flags&flagOwnDisabled != 0 || childCtx.disabled
	effStyleHidden := n.flags&flagOwnHidden != 0 || childCtx.hidden
	effHidden := effStyleHidden || n.flags&flagCollapsed != 0
	updateFlag(&n.flags, flagPrivate, effPrivate)
	updateFlag(&n.flags, flagDisabled, effDisabled)
	updateFlag(&n.flags, flagStyleHidden, effStyleHidden)
	updateFlag(&n.flags, flagHidden, effHidden)
	childCtx.private = effPrivate
	childCtx.disabled = effDisabled
	childCtx.hidden = effStyleHidden
	childCtx, fbInh := p.applyFallbackAndRedaction(n, childCtx)
	childInh |= fbInh
	if n.flags&flagPrivate != prevFlags&flagPrivate {
		childInh |= inhPrivate
	}
	if n.flags&flagDisabled != prevFlags&flagDisabled {
		childInh |= inhDisabled
	}
	styleHiddenChanged := n.flags&flagStyleHidden != prevFlags&flagStyleHidden
	hiddenChanged := n.flags&flagHidden != prevFlags&flagHidden
	if styleHiddenChanged {
		childInh |= inhHidden
		p.tree.actionsDirty = true
		p.tree.ids.dirty = true
	}
	if hiddenChanged {
		p.tree.actionsDirty = true
	}
	n.opacity = 1
	n.setEffectiveLayoutDir(childCtx.layoutDir)

	ctxDiff := diffInheritedStyleCtx(ov.inheritedCtx, childCtx, ov.hasInheritedCtx)
	if childInh != 0 || ctxDiff != 0 || hiddenChanged || styleHiddenChanged {
		ov.pendingInhMask |= childInh | ctxDiff
		ov.ovDirty |= ovDirtyStyle
		if hiddenChanged {
			ov.ovDirty |= ovDirtySpec
		}
		p.tree.markOverlaySubDirty(n)
	}
	ov.inheritedCtx = childCtx
	ov.hasInheritedCtx = true
	n.dirty &^= dirtyStyle | subDirtyStyle
	n.setInhDirtyMask(0)
}

func diffInheritedStyleCtx(oldCtx, nextCtx inheritedStyleCtx, hadOld bool) inheritedDirtyMask {
	if !hadOld {
		return inhAll
	}
	var m inheritedDirtyMask
	if oldCtx.theme != nextCtx.theme && (oldCtx.theme == nil || nextCtx.theme == nil || *oldCtx.theme != *nextCtx.theme) {
		m |= inhTheme
	}
	if oldCtx.layoutDir != nextCtx.layoutDir {
		m |= inhLayoutDir
	}
	if oldCtx.textColor != nextCtx.textColor {
		m |= inhTextColor
	}
	if oldCtx.fontSize != nextCtx.fontSize ||
		oldCtx.hasExplicitFontSize != nextCtx.hasExplicitFontSize ||
		oldCtx.lineHeight != nextCtx.lineHeight ||
		oldCtx.weight != nextCtx.weight ||
		oldCtx.textAlign != nextCtx.textAlign ||
		oldCtx.maxLines != nextCtx.maxLines ||
		oldCtx.truncate != nextCtx.truncate ||
		oldCtx.overflowW != nextCtx.overflowW ||
		oldCtx.lang != nextCtx.lang ||
		oldCtx.family != nextCtx.family ||
		oldCtx.hasExplicitFamily != nextCtx.hasExplicitFamily {
		m |= inhTextStyle
	}
	if oldCtx.hidden != nextCtx.hidden {
		m |= inhHidden
	}
	if oldCtx.disabled != nextCtx.disabled {
		m |= inhDisabled
	}
	if oldCtx.private != nextCtx.private {
		m |= inhPrivate
	}
	if oldCtx.inErrorFallback != nextCtx.inErrorFallback {
		m |= inhFallback
	}
	if oldCtx.controlSize != nextCtx.controlSize {
		m |= inhControlSize
	}
	return m
}

func overlayInheritedCtx(ov *overlayCold, tree *treeStore) inheritedStyleCtx {
	var th *Theme
	var dir LayoutDirection
	if tree != nil {
		if tree.app != nil {
			th = tree.app.Theme()
		}
		dir = tree.effectiveLayoutDir()
	}
	return overlayInheritedCtxWithFallback(ov, th, dir)
}

func overlayInheritedCtxWithFallback(ov *overlayCold, baseTheme *Theme, baseDir LayoutDirection) inheritedStyleCtx {
	if ov != nil && ov.hasInheritedCtx {
		return ov.inheritedCtx
	}
	return baseInheritedStyleCtx(baseTheme, baseDir)
}

func (p *framePipeline) recoverBoundaryCascadeTx(start *RenderNode, err error, baseTheme *Theme, baseDir LayoutDirection, s *overlayScratch, tx *presentRestartState) {
	curNode := start
	curErr := err
	for {
		bn, routedErr := p.findEnclosingBoundary(curNode, nil, curErr)
		if bn == nil {
			panic(routedErr)
		}
		if p.frameRecoveryRounds >= maxErrorRecoveryRounds {
			panic(p.collectFailedAncestors(bn.parentPtr, nil, routedErr))
		}
		p.frameRecoveryRounds++
		if fbErr := p.recoverBoundaryTx(bn, routedErr, baseTheme, baseDir, seedMainOnly, s, tx); fbErr != nil {
			curNode = bn.parentPtr
			curErr = fbErr
			continue
		}
		return
	}
}

func (p *framePipeline) runOverlayStylePhase(ovNode *RenderNode, ctx inheritedStyleCtx, s *overlayScratch, tx *presentRestartState, forceAll bool) (recovered, needMainRestart bool, err error) {
	return p.runOverlayStylePhaseInternal(ovNode, nil, ctx, seedMainOnly, s, tx, forceAll)
}

func (p *framePipeline) runOverlayStylePhaseScoped(ovNode, stopAt *RenderNode, ctx inheritedStyleCtx, seedMode boundarySeedMode, tx *presentRestartState, forceAll bool) error {
	_, _, err := p.runOverlayStylePhaseInternal(ovNode, stopAt, ctx, seedMode, nil, tx, forceAll)
	return err
}

func (p *framePipeline) consumeFastPathPanic(tx *presentRestartState, ovNode *RenderNode, isLayout bool) (*RenderNode, phaseErrorPanic, bool) {
	if tx == nil || tx.fastPathPanic == nil || tx.fastPathPanic.isLayout != isLayout || tx.fastPathPanic.ovID != ovNode.id {
		return nil, phaseErrorPanic{}, false
	}
	fp := tx.fastPathPanic
	tx.fastPathPanic = nil
	target := p.tree.arena.resolve(fp.pep.nodeID)
	if target == nil || target.flags&flagDead != 0 || enclosingOverlay(target) != ovNode {
		return nil, phaseErrorPanic{}, false
	}
	// Only skip layout handoff for style-hidden (display:none) targets;
	// collapsed items still participate in layout measurement this frame, and
	// resolveStyleNode still evaluates paint bindings on hidden nodes.
	if isLayout && target.flags&flagStyleHidden != 0 {
		return nil, phaseErrorPanic{}, false
	}
	return target, fp.pep, true
}

func (p *framePipeline) runOverlayStylePhaseInternal(ovNode, stopAt *RenderNode, ctx inheritedStyleCtx, seedMode boundarySeedMode, s *overlayScratch, tx *presentRestartState, forceAll bool) (recovered, needMainRestart bool, err error) {
	if ovNode == nil {
		return false, false, nil
	}
	ov := ovNode.overlayCold()
	if ov == nil {
		return false, false, nil
	}
	inhMask := ov.pendingInhMask
	if forceAll {
		inhMask = inhAll
	}
	ov.pendingInhMask = 0
	for {
		var pep *phaseErrorPanic
		if stopAt == nil {
			if _, fpPep, ok := p.consumeFastPathPanic(tx, ovNode, false); ok {
				pep = &fpPep
			}
		}
		if pep == nil {
			pep = p.resolveOverlayStyleChildrenSafe(ovNode, ctx, inhMask, forceAll)
		}
		if pep == nil {
			ov.ovDirty &^= ovDirtyStyle
			return recovered, false, nil
		}
		curNode := p.tree.arena.resolve(pep.nodeID)
		curErr := pep.err
		for {
			bn, routedErr := p.findEnclosingBoundary(curNode, stopAt, curErr)
			if bn == nil {
				return recovered, false, routedErr
			}
			if p.frameRecoveryRounds >= maxErrorRecoveryRounds {
				return recovered, false, p.collectFailedAncestors(bn.parentPtr, stopAt, routedErr)
			}
			p.frameRecoveryRounds++
			recovered = true
			if fbErr := p.recoverBoundaryTx(bn, routedErr, p.tree.app.Theme(), p.tree.effectiveLayoutDir(), seedMode, s, tx); fbErr != nil {
				curNode = bn.parentPtr
				curErr = fbErr
				continue
			}
			if enclosingOverlay(bn) != ovNode {
				return true, true, nil
			}
			break
		}
	}
}

func (p *framePipeline) resolveOverlayStyleChildrenSafe(ovNode *RenderNode, ctx inheritedStyleCtx, inhMask inheritedDirtyMask, forceAll bool) (pep *phaseErrorPanic) {
	defer func() {
		if r := recover(); r != nil {
			if pErr, ok := r.(phaseErrorPanic); ok {
				pep = &pErr
				return
			}
			panic(r)
		}
	}()
	for _, ch := range ovNode.children {
		p.resolveStyleNode(ch, ctx, inhMask, forceAll)
	}
	return nil
}

type overlayLayoutResult struct {
	layoutsChanged  bool
	needMainRestart bool
}

func (p *framePipeline) layoutAndPlaceOverlay(ovNode *RenderNode, ov *overlayCold, anchor anchorGeometry, s *overlayScratch, ctx *overlayRunCtx, tx *presentRestartState) overlayLayoutResult {
	// Consume any layout panic handed off from fast path before re-running one-shot Measure hooks.
	if target, fpPep, ok := p.consumeFastPathPanic(tx, ovNode, true); ok {
		p.resetLayoutTreeForRecovery()
		p.recoverBoundaryCascadeTx(target, fpPep.err, ctx.baseTheme, ctx.baseDir, s, tx)
		return overlayLayoutResult{needMainRestart: true}
	}
	res, pep := p.layoutAndPlaceOverlayCore(ovNode, ov, anchor, ctx)
	if pep != nil {
		// Unique t.layout was reset: recover boundary and escalate to rerun main Phase 3a + 3c.
		p.resetLayoutTreeForRecovery()
		p.recoverBoundaryCascadeTx(p.tree.arena.resolve(pep.nodeID), pep.err, ctx.baseTheme, ctx.baseDir, s, tx)
		return overlayLayoutResult{needMainRestart: true}
	}
	return res
}

func (p *framePipeline) layoutAndPlaceOverlayCore(ovNode *RenderNode, ov *overlayCold, anchor anchorGeometry, ctx *overlayRunCtx) (overlayLayoutResult, *phaseErrorPanic) {
	var res overlayLayoutResult
	ov.anchorHostOverlay = anchor.hostOverlay
	visRoot := firstLayoutVisualChildNode(ovNode)
	if visRoot == nil {
		prevPlaced := ov.placed
		prevBounds := ovNode.bounds
		for _, ch := range ovNode.children {
			clearOverlaySubtreeLayoutDirty(ch)
			p.clearOverlaySubtreeBounds(ch)
			p.setSubtreeCollapsed(ch, false)
		}
		ov.layoutErr = nil
		ov.lastMatchSig = overlayMatchSig{}
		ov.placed = PlacedOverlay{}
		ov.flippedHorizontal = false
		ov.flippedVertical = false
		ov.lastAnchorDir = 0
		ov.lastInheritBesideFlip = false
		ov.ovDirty &^= ovDirtyLayout
		ovNode.bounds = Rect{}
		if prevPlaced != (PlacedOverlay{}) || prevBounds != (Rect{}) {
			ov.ovDirty |= ovDirtySummary | ovDirtyPaint | ovDirtySemantics
			res.layoutsChanged = true
		}
		return res, nil
	}
	trigger, inheritBesideFlip := p.overlayTriggerAndFlip(ov, anchor)
	matchMinW := float32(-1)
	rs, _ := visRoot.effectiveResolvedStyle()
	rawStyle := toLayoutStyle(rs, visRoot.effectiveLayoutDir(), visRoot.flags&flagStyleHidden != 0)
	if ov.spec.matchWidth {
		rawMinW := float32(0)
		switch rawStyle.MinSize.Width.Kind {
		case layout.DimLength:
			rawMinW = rawStyle.MinSize.Width.Value
		case layout.DimPercent:
			rawMinW = rawStyle.MinSize.Width.Value * ctx.width
		default:
		}
		matchMinW = max(clampNonNegFloat32(trigger.Width), rawMinW)
	}
	prevScale := p.layoutScale
	p.layoutScale = ctx.scale
	defer func() {
		p.layoutScale = prevScale
	}()

	rootLID, pep, compErr := p.computeOverlayLayoutSafe(visRoot, matchMinW, ctx.width, ctx.height, ctx.scale)
	if pep != nil {
		return res, pep
	}
	if rootLID != invalidLayoutID {
		p.counters.Layouts++
	}
	ov.layoutErr = compErr
	ov.lastMatchSig = overlayMatchSig{
		enabled:      ov.spec.matchWidth,
		triggerWidth: trigger.Width,
		viewWidth:    ctx.width,
		visualRootID: visRoot.id,
		rawMinWidth:  rawStyle.MinSize.Width,
	}
	if rootLID == invalidLayoutID {
		for _, ch := range ovNode.children {
			p.setSubtreeCollapsed(ch, false)
		}
		ov.placed = PlacedOverlay{TriggerRect: trigger}
		ov.lastAnchorDir = 0
		ov.lastInheritBesideFlip = false
		ovNode.bounds = Rect{}
		return res, nil
	}

	l := p.tree.layout.Layout(rootLID)
	panelSize := Size{Width: l.Size.Width, Height: l.Size.Height}
	panelRect, flipH, flipV := computeOverlayPlacement(
		ov.spec.placement,
		trigger,
		panelSize,
		ov.spec.gap,
		anchor.dir,
		ctx.width,
		ctx.height,
		inheritBesideFlip,
		ctx.scale,
	)

	prevPlaced := ov.placed
	if !p.verifyOnly && p.win != nil && len(p.tree.overflowRowIDs) > 0 {
		p.win.input.ensurePreFrameSnapshots(p.tree, p.now, true)
		p.win.ensurePreFrameFocusSnapshot(p.tree)
	}
	p.placeNode(visRoot, panelRect.X-l.Location.X, panelRect.Y-l.Location.Y, ctx.scale, false)
	ovNode.bounds = panelRect
	for cur := visRoot.parentPtr; cur != nil && cur != ovNode; cur = cur.parentPtr {
		p.syncNodeCollapsed(cur, false)
		if cur.bounds != panelRect {
			cur.bounds = panelRect
			p.tree.markSemanticsDirtyOnly(cur)
		}
	}
	for _, ch := range ovNode.children {
		clearOverlaySubtreeLayoutDirty(ch)
	}
	ov.placed = PlacedOverlay{
		PanelRect:   panelRect,
		TriggerRect: trigger,
		Flipped:     flipH || flipV,
	}
	ov.flippedHorizontal = flipH
	ov.flippedVertical = flipV
	ov.lastAnchorDir = anchor.dir
	ov.lastInheritBesideFlip = inheritBesideFlip
	ov.ovDirty &^= ovDirtyLayout
	if ov.placed != prevPlaced {
		ov.ovDirty |= ovDirtySummary | ovDirtyPaint | ovDirtySemantics
	}
	res.layoutsChanged = true
	return res, nil
}

func (p *framePipeline) computeOverlayLayoutSafe(visRoot *RenderNode, matchMinW, viewW, viewH, scale float32) (rootLID layout.NodeID, pep *phaseErrorPanic, compErr error) {
	defer func() {
		if r := recover(); r != nil {
			if pErr, ok := r.(phaseErrorPanic); ok {
				pep = &pErr
				return
			}
			panic(r)
		}
	}()
	rootLID = p.syncLayoutTreeWithMatchMin(visRoot, matchMinW)
	if rootLID == invalidLayoutID {
		return invalidLayoutID, nil, nil
	}
	avail := layout.Size[layout.AvailableSpace]{
		Width:  layout.Definite(viewW),
		Height: layout.Definite(viewH),
	}
	if err := p.tree.layout.Compute(rootLID, avail, layout.Options{RoundingScale: scale}); err != nil {
		return rootLID, nil, err
	}
	return rootLID, nil, nil
}

func (p *framePipeline) summarizeOverlayLayer(ovNode *RenderNode, baseTheme *Theme, viewport Rect, forceAll bool) {
	ov := ovNode.overlayCold()
	if ov == nil {
		return
	}
	th := ov.inheritedCtx.theme
	if th == nil {
		th = baseTheme
	}
	ovNode.clipRect = viewport
	for _, ch := range ovNode.children {
		if ch != nil && !ch.isOverlayHost() {
			p.summarizeNode(ch, th, viewport, forceAll)
		}
	}
	p.aggregateNodeSummary(ovNode, th, viewport)
	ov.ovDirty &^= ovDirtySummary
}

func isOverlaySubtreeBoundary(n *RenderNode) bool {
	return n == nil || n.flags&flagDead != 0 || n.isOverlayHost()
}

func clearOverlaySubtreeLayoutDirty(n *RenderNode) {
	if isOverlaySubtreeBoundary(n) {
		return
	}
	n.dirty &^= dirtyLayout | subDirtyLayout
	for _, ch := range n.children {
		clearOverlaySubtreeLayoutDirty(ch)
	}
}

func (p *framePipeline) clearOverlaySubtreeBounds(n *RenderNode) {
	if isOverlaySubtreeBoundary(n) {
		return
	}
	if n.bounds != (Rect{}) {
		n.bounds = Rect{}
		p.tree.markSemanticsDirtyOnly(n)
	}
	for _, ch := range n.children {
		p.clearOverlaySubtreeBounds(ch)
	}
}

func clearOverlayPaintDirty(ovNode *RenderNode) {
	if ovNode == nil || ovNode.flags&flagDead != 0 {
		return
	}
	if ov := ovNode.overlayCold(); ov != nil {
		ov.ovDirty &^= ovDirtyPaint | ovDirtySubPaint
	}
	for _, ch := range ovNode.children {
		clearPaintDirty(ch)
	}
}

func clearOverlaySubDirty(n *RenderNode) {
	if n == nil || n.flags&flagDead != 0 || n.dirty&subDirtyOverlay == 0 {
		return
	}
	n.dirty &^= subDirtyOverlay
	for _, ch := range n.children {
		clearOverlaySubDirty(ch)
	}
}

func commitOverlayPrevBounds(ovNode *RenderNode) {
	if ovNode == nil || ovNode.flags&flagDead != 0 {
		return
	}
	ovNode.prevBounds = ovNode.bounds
	for _, ch := range ovNode.children {
		commitPrevBounds(ch)
	}
}

func (p *framePipeline) commitOverlayBoundsAfterOracle(root *RenderNode, st *presentRestartState) {
	if st == nil {
		return
	}
	for _, id := range st.deactivatedOverlays {
		if n := p.tree.arena.resolve(id); n != nil && n.isOverlayHost() {
			n.prevBounds = n.bounds
		}
	}
	if root == nil {
		return
	}
	if st.overlayLayoutsChanged {
		for _, id := range p.tree.overlays {
			if ovNode := p.tree.arena.resolve(id); ovNode != nil {
				commitOverlayPrevBounds(ovNode)
			}
		}
		return
	}
	for _, id := range st.relocatedOverlays[:st.relocatedLen] {
		if ovNode := p.tree.arena.resolve(id); ovNode != nil {
			commitOverlayPrevBounds(ovNode)
		}
	}
}

func (p *framePipeline) enqueueOverlayPlacedEvents() {
	if p == nil || p.verifyOnly || p.tree == nil {
		return
	}
	for _, id := range p.tree.overlays {
		ovNode := p.tree.arena.resolve(id)
		ov := ovNode.overlayCold()
		if ov == nil || ov.state != overlayActive {
			continue
		}
		if ov.spec.onPlaced == nil {
			ov.hasDeliveredPlaced = false
			ov.lastDeliveredPlaced = PlacedOverlay{}
			continue
		}
		if ov.hasDeliveredPlaced && ov.lastDeliveredPlaced == ov.placed {
			continue
		}
		placed := ov.placed
		fn := ov.spec.onPlaced
		ov.lastDeliveredPlaced = placed
		ov.hasDeliveredPlaced = true
		ovID := ovNode.id
		t := p.tree
		now := p.now
		p.enqueuePostEvent(func() {
			if p.win != nil && p.win.closed {
				return
			}
			n := t.arena.resolve(ovID)
			curOv := n.overlayCold()
			if curOv == nil || curOv.state != overlayActive {
				return
			}
			var cx Cx
			populateNodeCx(&cx, nil, t, n, now)
			cx.scope = nil
			ih := overlayInheritedCtx(curOv, t)
			cx.theme = ih.theme
			cx.layoutDir = ih.layoutDir
			fn(&cx, placed)
		})
	}
}

func (p *framePipeline) paintOverlayLayerTx(sc *scene.Scene, ovNode *RenderNode, baseTheme *Theme, viewport Rect, scale float32, tx *presentRestartState) bool {
	if ovNode == nil || ovNode.flags&(flagDead|flagHidden) != 0 {
		return false
	}
	ov := ovNode.overlayCold()
	if ov == nil || ov.state != overlayActive {
		return false
	}
	ovTheme := ov.inheritedCtx.theme
	if ovTheme == nil {
		ovTheme = baseTheme
	}
	m := sc.Mark()
	txMark := p.markCanvasPaintTx()
	var panicVal any
	func() {
		defer func() {
			if r := recover(); r != nil {
				panicVal = r
			}
		}()
		for _, ch := range ovNode.children {
			p.paintNodeTx(sc, ch, ovTheme, 1, viewport, scale, tx)
		}
	}()
	if panicVal == nil {
		sc.ReleaseMark(m)
		return false
	}
	sc.Rewind(m)
	p.rewindCanvasPaintTx(txMark)
	if isOverlayTopologyRestart(panicVal) || isUncatchablePanic(panicVal) {
		panic(panicVal)
	}
	err := recoveredToError(panicVal)
	curNode := ovNode.parentPtr
	curErr := err
	for {
		bn, routedErr := p.findEnclosingBoundary(curNode, nil, curErr)
		if bn == nil {
			panic(routedErr)
		}
		if p.frameRecoveryRounds >= maxErrorRecoveryRounds {
			panic(p.collectFailedAncestors(bn.parentPtr, nil, routedErr))
		}
		p.frameRecoveryRounds++
		if fbErr := p.recoverBoundaryTx(bn, routedErr, baseTheme, p.tree.effectiveLayoutDir(), seedAllActiveOverlays, nil, tx); fbErr != nil {
			curNode = bn.parentPtr
			curErr = fbErr
			continue
		}
		return true
	}
}

func firstVisibleVisualChildNode(ovNode *RenderNode) *RenderNode {
	if ovNode == nil {
		return nil
	}
	for _, ch := range ovNode.children {
		if vis := firstVisibleVisualChild(ch); vis != nil {
			return vis
		}
	}
	return nil
}

func firstLayoutVisualChild(n *RenderNode) *RenderNode {
	if n == nil || n.flags&(flagDead|flagStyleHidden) != 0 || n.isOverlayHost() {
		return nil
	}
	if !n.isTransparentHost() {
		return n
	}
	for _, ch := range n.children {
		if vis := firstLayoutVisualChild(ch); vis != nil {
			return vis
		}
	}
	return nil
}

func firstLayoutVisualChildNode(ovNode *RenderNode) *RenderNode {
	if ovNode == nil {
		return nil
	}
	for _, ch := range ovNode.children {
		if vis := firstLayoutVisualChild(ch); vis != nil {
			return vis
		}
	}
	return nil
}

func subtreeContainsOverlay(n *RenderNode) bool {
	if n == nil {
		return false
	}
	for _, ch := range n.children {
		if ch == nil || ch.flags&flagDead != 0 {
			continue
		}
		if ch.isOverlayHost() || subtreeContainsOverlay(ch) {
			return true
		}
	}
	return false
}
