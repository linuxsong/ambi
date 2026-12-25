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
	// Main-tree-only observation fields (excluded from Oracle comparison).
	lastDeliveredPlaced PlacedOverlay
	hasDeliveredPlaced  bool
	lastDiagSig         overlayDiagSig
	hasDiagSig          bool
}

type overlayScratch struct {
	queue         []*RenderNode
	nextQueue     []*RenderNode
	dfs           []NodeID
	deactivated   []NodeID
	frameGKs      map[GlobalKey]NodeID
	frameRefs     map[*Ref]NodeID
	ovPendingRefs map[*Ref]NodeID
	ovProcessed   map[NodeID]struct{}
	placedReady   map[NodeID]struct{}
	pendingSet    map[NodeID]struct{}
	cleanVerified map[NodeID]struct{}
	deferKinds    map[NodeID]anchorKind
}

func (s *overlayScratch) resetFast() {
	s.queue = s.queue[:0]
	s.nextQueue = s.nextQueue[:0]
	s.dfs = s.dfs[:0]
	s.deactivated = s.deactivated[:0]
}

func (s *overlayScratch) ensureMaps() {
	if s.frameGKs == nil {
		s.frameGKs = make(map[GlobalKey]NodeID)
	}
	if s.frameRefs == nil {
		s.frameRefs = make(map[*Ref]NodeID)
	}
	if s.ovPendingRefs == nil {
		s.ovPendingRefs = make(map[*Ref]NodeID)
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
	if s.deferKinds == nil {
		s.deferKinds = make(map[NodeID]anchorKind)
	}
}

func (s *overlayScratch) clearAll() {
	clear(s.queue)
	s.queue = s.queue[:0]
	clear(s.nextQueue)
	s.nextQueue = s.nextQueue[:0]
	s.dfs = s.dfs[:0]
	s.deactivated = s.deactivated[:0]
	clear(s.frameGKs)
	clear(s.frameRefs)
	clear(s.ovPendingRefs)
	clear(s.ovProcessed)
	clear(s.placedReady)
	clear(s.pendingSet)
	clear(s.cleanVerified)
	clear(s.deferKinds)
}

type overlayPhaseResult struct {
	layoutsChanged  bool
	mainRecovered   bool
	needMainRestart bool
	deactivated     []NodeID
}

type presentRestartState struct {
	forceStyleAndLayout    bool
	forceSummary           bool
	forceOverlays          bool
	phase1Ran              bool
	mainRecovered          bool
	vpChanged              bool
	skipPaint              bool
	width                  float32
	height                 float32
	scale                  float32
	baseTheme              *Theme
	baseDir                LayoutDirection
	trackOracle            bool
	oracleStyleDone        bool
	oracleLayoutDone       bool
	oracleSummaryDone      bool
	oracleOverlayBuildDone map[NodeID]struct{}
	tombstoneGKs           map[GlobalKey]struct{}
	mainLayoutsChanged     bool
	overlayLayoutsChanged  bool
	deactivatedOverlays    []NodeID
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
	oracleBuildDone map[NodeID]struct{}
	tombstoneGKs    map[GlobalKey]struct{}
	hasPendingBuild bool
	res             overlayPhaseResult
}

func (c *overlayRunCtx) recordTombstone(gk GlobalKey) {
	if c == nil || !gk.Valid() {
		return
	}
	if c.tombstoneGKs == nil {
		c.tombstoneGKs = make(map[GlobalKey]struct{})
	}
	c.tombstoneGKs[gk] = struct{}{}
}

func (p *framePipeline) runPresentStagesWithRestart(st *presentRestartState) *RenderNode {
	for {
		root := p.tree.rootNode()
		if root == nil {
			p.tree.clearOverlays()
			if st.skipPaint {
				p.tree.nodeErrors = p.tree.nodeErrors[:0]
				p.render.visualStale = true
				p.lastWidth, p.lastHeight, p.lastScale = st.width, st.height, st.scale
			} else {
				p.clearEmptyFrame(st.baseTheme, st.width, st.height, st.scale)
			}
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
		p.runStylePhase(root, st.baseTheme, st.baseDir, forceStyle)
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
		p.runLayoutPhase(root, st.width, st.height, st.scale, forceLayout)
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
		needOverlay := st.forceOverlays ||
			st.phase1Ran ||
			st.mainRecovered ||
			mainLayoutsRan ||
			st.vpChanged ||
			root.dirty&subDirtyOverlay != 0
		if needOverlay {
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
		st.vpChanged = false
		viewport := Rect{Width: st.width, Height: st.height}
		forceSummary := st.forceSummary && !st.oracleSummaryDone
		p.runSummaryPhase(root, st.baseTheme, viewport, forceSummary)
		if st.trackOracle {
			st.oracleSummaryDone = true
		}
		if st.skipPaint {
			p.render.visualStale = true
			return p.tree.rootNode()
		}
		p.layoutResetInPaint = false
		if !p.runPaintPhase(root, st.baseTheme, st.width, st.height, st.scale) {
			return p.tree.rootNode()
		}
		st.mainRecovered = true
	}
}

func (p *framePipeline) runOverlayPhase(root *RenderNode, st *presentRestartState, mainLayoutsRan bool) overlayPhaseResult {
	p.checkWritablePhase("runOverlayPhase")
	ctx := &overlayRunCtx{
		baseTheme:       st.baseTheme,
		baseDir:         st.baseDir,
		width:           st.width,
		height:          st.height,
		scale:           normalizeScale(st.scale),
		viewport:        Rect{Width: st.width, Height: st.height},
		forceAll:        st.forceOverlays,
		mainLayoutsRan:  mainLayoutsRan,
		vpChanged:       st.vpChanged,
		oracleBuildDone: st.oracleOverlayBuildDone,
		tombstoneGKs:    st.tombstoneGKs,
	}
	if !st.forceOverlays && !st.phase1Ran && !st.mainRecovered && p.canRunOverlayFastPath(root) {
		if done, res := p.runOverlayFastPath(root, ctx); done {
			return res
		}
	}
	res := p.runOverlaySlowPath(root, ctx)
	st.tombstoneGKs = ctx.tombstoneGKs
	return res
}

func (p *framePipeline) canRunOverlayFastPath(root *RenderNode) bool {
	if root == nil {
		return true
	}
	if root.dirty&subDirtyOverlay != 0 {
		if !p.checkSubDirtyOverlaysFastEligible(root) {
			return false
		}
	}
	for _, id := range p.tree.overlays {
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
	}
	return true
}

func (p *framePipeline) checkSubDirtyOverlaysFastEligible(n *RenderNode) bool {
	if n == nil || n.flags&flagDead != 0 {
		return true
	}
	if n.isOverlayHost() {
		ov := n.overlayCold()
		if ov == nil || ov.state != overlayActive || n.flags&flagHidden != 0 {
			return false
		}
		if ov.ovDirty&(ovDirtySpec|ovDirtyContent|ovDirtySubReconcile) != 0 || p.ovHostSubNeedsRun(n) {
			return false
		}
		for _, ch := range n.children {
			if ch != nil && ch.dirty&subDirtyOverlay != 0 {
				if !p.checkSubDirtyOverlaysFastEligible(ch) {
					return false
				}
			}
		}
		return true
	}
	for _, ch := range n.children {
		if ch != nil && ch.dirty&subDirtyOverlay != 0 {
			if !p.checkSubDirtyOverlaysFastEligible(ch) {
				return false
			}
		}
	}
	return true
}

func (p *framePipeline) runOverlayFastPath(root *RenderNode, ctx *overlayRunCtx) (bool, overlayPhaseResult) {
	p.ovScratch.resetFast()
	if len(p.tree.overlays) == 0 {
		clearOverlaySubDirty(root)
		return true, ctx.res
	}
	multiOverlay := len(p.tree.overlays) > 1
	if multiOverlay && (ctx.mainLayoutsRan || ctx.vpChanged) {
		return false, overlayPhaseResult{}
	}
	for _, id := range p.tree.overlays {
		ovNode := p.tree.arena.resolve(id)
		ov := ovNode.overlayCold()
		if ovNode == nil || ov == nil || ov.state != overlayActive || ovNode.flags&flagHidden != 0 {
			return false, overlayPhaseResult{}
		}
		visRoot := firstVisibleVisualChildNode(ovNode)
		if multiOverlay && (ov.ovDirty&ovDirtyLayout != 0 || ov.pendingInhMask != 0 || p.overlayNeedsMatchResync(ov, visRoot, ctx.width)) {
			return false, overlayPhaseResult{}
		}
		needStyle := ov.ovDirty&ovDirtyStyle != 0 || ov.pendingInhMask != 0
		if needStyle {
			if !p.verifyOnly && p.win != nil {
				p.win.ensurePreFrameFocusSnapshot(p.tree)
			}
			styleCtx := overlayInheritedCtxWithFallback(ov, ctx.baseTheme, ctx.baseDir)
			recovered, needRestart, err := p.runOverlayStylePhase(ovNode, styleCtx, nil, ctx, false)
			if err != nil {
				panic(err)
			}
			if needRestart || recovered {
				return true, overlayPhaseResult{
					layoutsChanged:  ctx.res.layoutsChanged,
					mainRecovered:   true,
					needMainRestart: true,
				}
			}
			if multiOverlay && ov.ovDirty&ovDirtyLayout != 0 {
				return false, overlayPhaseResult{}
			}
		}
		needLayout := ctx.mainLayoutsRan || ctx.vpChanged || ctx.res.layoutsChanged || ov.ovDirty&ovDirtyLayout != 0 || p.overlayNeedsMatchResync(ov, visRoot, ctx.width)
		didLayout := false
		if needLayout {
			anchor := p.resolveVisibleAnchorGeometry(ovNode, ov, nil, nil, nil, false, false)
			if anchor.kind != anchorResolved && anchor.kind != anchorRootFallback {
				return false, overlayPhaseResult{}
			}
			layoutRes := p.layoutAndPlaceOverlay(ovNode, ov, anchor, nil, ctx)
			if layoutRes.needMainRestart {
				ctx.res.mainRecovered = true
				ctx.res.needMainRestart = true
				return true, ctx.res
			}
			if layoutRes.layoutsChanged {
				ctx.res.layoutsChanged = true
				didLayout = true
			}
		}
		if didLayout || ctx.vpChanged || ov.ovDirty&ovDirtySummary != 0 {
			p.summarizeOverlayLayer(ovNode, ctx.baseTheme, ctx.viewport, didLayout || ctx.vpChanged)
		}
		if ov.ovDirty&ovDirtyPaint != 0 {
			p.render.visualStale = true
		}
		ov.ovDirty = 0
	}
	clearOverlaySubDirty(root)
	return true, ctx.res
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
	raw := toLayoutStyle(rs, visRoot.effectiveLayoutDir(), visRoot.flags&flagHidden != 0)
	return ov.lastMatchSig.enabled != ov.spec.matchWidth ||
		ov.lastMatchSig.visualRootID != visRoot.id ||
		ov.lastMatchSig.viewWidth != viewWidth ||
		ov.lastMatchSig.rawMinWidth != raw.MinSize.Width
}

func (p *framePipeline) runOverlaySlowPath(root *RenderNode, ctx *overlayRunCtx) overlayPhaseResult {
	s := &p.ovScratch
	s.ensureMaps()
	defer s.clearAll()

	if !p.verifyOnly && p.win != nil {
		p.win.input.ensurePreFrameSnapshots(p.tree, p.now, true)
		p.win.ensurePreFrameFocusSnapshot(p.tree)
	}

	runBody := func() {
		// Seed tombstones accumulated across restarts in this frame before scanning live keys.
		for gk := range ctx.tombstoneGKs {
			s.frameGKs[gk] = 0
		}
		// Seed main-tree GK/Ref baseline and discover direct top-level overlay hosts only.
		s.queue = s.queue[:0]
		p.scanLayerForOverlaySeed(root, s, true)

		// Process overlays in bounded layered rounds.
		cycled := false
		for round := 0; round < maxOverlayRounds && len(s.queue) > 0; round++ {
			progress := p.runOverlayRound(s, ctx)
			if ctx.res.needMainRestart {
				return
			}
			if !progress {
				cycled = true
				break
			}
			s.queue, s.nextQueue = s.nextQueue, s.queue[:0]
			clear(s.pendingSet)
			for _, qn := range s.queue {
				s.pendingSet[qn.id] = struct{}{}
			}
		}

		// Any overlays remaining queued after loop exit either exceeded maxOverlayRounds,
		// formed a deterministic dependency cycle, or waited solely on unbound Refs.
		if len(s.queue) > 0 {
			for _, ovNode := range s.queue {
				if ovNode == nil || ovNode.flags&flagDead != 0 {
					continue
				}
				if !cycled {
					p.rejectOverlay(ovNode, overlayDiagSig{code: ovRejectMaxRounds}, errOverlayMaxRoundsExceeded, s)
					continue
				}
				if s.deferKinds[ovNode.id] == anchorDeferKnown {
					p.rejectOverlay(ovNode, overlayDiagSig{code: ovRejectAnchorCycle}, errOverlayAnchorCycle, s)
					continue
				}
				p.deactivateOverlayPreservingReject(ovNode, s)
			}
		}

		// Single atomic publication of tree.overlays in declaration preorder DFS.
		p.publishOverlayOrder(root, s)
		clearOverlaySubDirty(root)

		// Commit Refs once on convergence with zero scratch aliasing.
		if !sameRefMap(p.tree.refs, s.frameRefs) {
			if len(s.frameRefs) == 0 {
				p.tree.commitRefs(nil)
			} else {
				p.tree.commitRefs(maps.Clone(s.frameRefs))
			}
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

func (p *framePipeline) runOverlayRound(s *overlayScratch, ctx *overlayRunCtx) bool {
	s.nextQueue = s.nextQueue[:0]
	clear(s.pendingSet)
	clear(s.deferKinds)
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
		status := p.processSingleOverlay(ovNode, s, ctx)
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

func (p *framePipeline) processSingleOverlay(ovNode *RenderNode, s *overlayScratch, ctx *overlayRunCtx) overlayStepStatus {
	ov := ovNode.overlayCold()
	if ov == nil {
		return ovStepRejectedOrInactive
	}
	if ovNode.flags&flagHidden != 0 || ov.spec.content == nil {
		p.deactivateOverlay(ovNode, overlayInactive, s)
		s.ovProcessed[ovNode.id] = struct{}{}
		return ovStepRejectedOrInactive
	}
	if sig, err := validateOverlaySpec(ov.spec); err != nil {
		p.rejectOverlay(ovNode, sig, err, s)
		s.ovProcessed[ovNode.id] = struct{}{}
		return ovStepRejectedOrInactive
	}
	anchor := p.resolveVisibleAnchorGeometry(ovNode, ov, s, s.frameRefs, s.ovPendingRefs, ctx.hasPendingBuild, true)
	switch anchor.kind {
	case anchorDeferKnown, anchorDeferUnbound:
		s.deferKinds[ovNode.id] = anchor.kind
		return ovStepDeferred
	case anchorSelfRejected:
		p.rejectOverlay(ovNode, overlayDiagSig{code: ovRejectSelfAnchor}, errOverlaySelfAnchor, s)
		s.ovProcessed[ovNode.id] = struct{}{}
		return ovStepRejectedOrInactive
	case anchorInvalid:
		p.deactivateOverlayPreservingReject(ovNode, s)
		s.ovProcessed[ovNode.id] = struct{}{}
		return ovStepRejectedOrInactive
	default:
	}

	if len(s.placedReady) >= maxActiveOverlays {
		p.rejectOverlay(ovNode, overlayDiagSig{code: ovRejectMaxLayers, detail: maxActiveOverlays}, errOverlayMaxLayersExceeded, s)
		s.ovProcessed[ovNode.id] = struct{}{}
		return ovStepRejectedOrInactive
	}

	needBuild := p.overlayNeedsContentBuild(ovNode, ov, ctx)
	prevActive := ov.state == overlayActive
	if needBuild {
		builtOK, needRestart := p.reconcileOverlayContent(ovNode, ov, s, ctx)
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
			p.deactivateOverlay(ovNode, overlayInactive, s)
			s.ovProcessed[ovNode.id] = struct{}{}
			return ovStepRejectedOrInactive
		}
		ov.hasDiagSig = false
		ov.lastDiagSig = overlayDiagSig{}
		p.tree.ids.dirty = true
		p.tree.actionsDirty = true
		if ctx.oracleBuildDone != nil {
			ctx.oracleBuildDone[ovNode.id] = struct{}{}
		}
	} else {
		// Verify clean reused overlay descendants against frameGKs/frameRefs for cross-domain collisions.
		if _, dup := s.cleanVerified[ovNode.id]; !dup {
			if caught := p.scanOverlayDescendantsConflictsSafe(ovNode, s); caught != nil {
				if isUncatchablePanic(caught) {
					panic(caught)
				}
				p.recoverInOverlayCascade(ovNode.parentPtr, recoveredToError(caught), s, ctx)
				ctx.res.mainRecovered = true
				ctx.res.needMainRestart = true
				return ovStepRejectedOrInactive
			}
			s.cleanVerified[ovNode.id] = struct{}{}
		}
		if len(ovNode.children) == 0 {
			p.deactivateOverlay(ovNode, overlayInactive, s)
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
	_, needRestart, styleErr := p.runOverlayStylePhase(ovNode, styleCtx, s, ctx, needBuild && ctx.forceAll)
	if styleErr != nil {
		panic(styleErr)
	}
	if needRestart {
		ctx.res.mainRecovered = true
		ctx.res.needMainRestart = true
		return ovStepRejectedOrInactive
	}

	layoutRes := p.layoutAndPlaceOverlay(ovNode, ov, anchor, s, ctx)
	if layoutRes.needMainRestart {
		ctx.res.mainRecovered = true
		ctx.res.needMainRestart = true
		return ovStepRejectedOrInactive
	}
	if layoutRes.layoutsChanged {
		ctx.res.layoutsChanged = true
	}

	p.summarizeOverlayLayer(ovNode, ctx.baseTheme, ctx.viewport, layoutRes.layoutsChanged || ctx.vpChanged || needBuild)
	if ov.ovDirty&ovDirtyPaint != 0 || needBuild || !prevActive {
		p.render.visualStale = true
	}
	ov.ovDirty = 0
	s.ovProcessed[ovNode.id] = struct{}{}
	s.placedReady[ovNode.id] = struct{}{}

	// Discover direct nested overlays inside this layer only after this layer succeeds.
	for _, ch := range ovNode.children {
		p.discoverDirectNestedOverlays(ch, s)
	}
	return ovStepProgressed
}

func (p *framePipeline) overlayNeedsContentBuild(ovNode *RenderNode, ov *overlayCold, ctx *overlayRunCtx) bool {
	if ctx.oracleBuildDone != nil {
		if _, builtOnce := ctx.oracleBuildDone[ovNode.id]; builtOnce {
			return ov.ovDirty&(ovDirtyContent|ovDirtySubReconcile) != 0 || p.ovHostSubNeedsRun(ovNode)
		}
		return true
	}
	if ov.state != overlayActive || ov.ovDirty&(ovDirtyContent|ovDirtySubReconcile) != 0 || p.ovHostSubNeedsRun(ovNode) {
		return true
	}
	return ctx.forceAll
}

func (p *framePipeline) ovHostSubNeedsRun(ovNode *RenderNode) bool {
	return nodeBuildSubNeedsRun(ovNode, p.tree.app)
}

func (p *framePipeline) reconcileOverlayContent(ovNode *RenderNode, ov *overlayCold, s *overlayScratch, ctx *overlayRunCtx) (builtOK, needRestart bool) {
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
		committed = true
	}()
	if caught != nil {
		if isUncatchablePanic(caught) {
			panic(caught)
		}
		err := recoveredToError(caught)
		p.rollbackOverlayBuild(localSt, ovNode, oldChildren, s, ctx)
		p.recoverInOverlayCascade(ovNode.parentPtr, err, s, ctx)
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
			s.frameGKs[gk] = 0
			ctx.recordTombstone(gk)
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
	ov.ovDirty &^= ovDirtySpec | ovDirtyContent | ovDirtySubReconcile
	return true, false
}

func (p *framePipeline) rollbackOverlayBuild(localSt *phase1State, ovNode *RenderNode, oldChildren []*RenderNode, s *overlayScratch, ctx *overlayRunCtx) {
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
			p.recordOverlayTombstone(gk, s, ctx)
		}
	}
	for _, u := range localSt.claimedOrder {
		if u != nil && u != ovNode {
			if gk := u.globalKey(); gk.Valid() {
				p.recordOverlayTombstone(gk, s, ctx)
			}
		}
	}
	ovNode.children = nil
}

func (p *framePipeline) recordOverlayTombstone(gk GlobalKey, s *overlayScratch, ctx *overlayRunCtx) {
	if !gk.Valid() {
		return
	}
	if s != nil {
		s.frameGKs[gk] = 0
	}
	ctx.recordTombstone(gk)
}

func (p *framePipeline) recoverBoundaryInOverlayPhase(bn *RenderNode, err error, s *overlayScratch, ctx *overlayRunCtx) error {
	b := bn.boundaryCold()
	if b == nil {
		return err
	}
	t := p.tree
	if !p.verifyOnly && p.win != nil {
		p.win.input.ensurePreFrameSnapshots(t, p.now, true)
		p.win.ensurePreFrameFocusSnapshot(t)
	}
	p.purgeSubtreeFromOverlayMaps(bn.children, s)
	p.stageSubtreeUnmount(bn.children)
	bn.children = nil
	b.failed = true
	b.err = err
	trackPhase := p.shouldTrackPhase()
	if trackPhase {
		p.enqueueBoundaryError(b.onError, err)
	}
	baseCx := t.baseCx()
	baseCx.now = p.now
	baseCx.theme = ctx.baseTheme
	baseCx.layoutDir = ctx.baseDir
	st := newPhase1State(t)
	st.baseCx = baseCx
	st.oracle = p.oracle
	st.cascadeDepth = p.frameRecoveryRounds
	if trackPhase {
		st.onBoundaryError = p.enqueueBoundaryError
	}
	maps.Copy(st.seenGlobalKeys, s.frameGKs)
	for r, id := range s.frameRefs {
		if t.arena.resolve(id) != nil {
			st.recordSeenRef(r, id)
		}
	}
	var nodePath string
	if st.oracle != nil {
		nodePath = canonicalPathOfNode(bn)
	}
	defer func() {
		t.finalizeDetached(st)
		if !p.verifyOnly {
			p.appendLifecycleFromPhase1(st)
		} else if len(st.pendingUnmount) > 0 {
			p.stageUnmountNodes(st.pendingUnmount)
			st.pendingUnmount = st.pendingUnmount[:0]
		}
		for gk, id := range st.seenGlobalKeys {
			if id == 0 {
				p.recordOverlayTombstone(gk, s, ctx)
				continue
			}
			if _, active := st.activeNodes[id]; active {
				s.frameGKs[gk] = id
			}
		}
		for r, id := range st.seenRefs {
			if t.arena.resolve(id) != nil {
				s.frameRefs[r] = id
				s.ovPendingRefs[r] = id
			}
		}
	}()
	if fbErr := p.runFallbackReconcile(st, bn, err, baseCx, nodePath); fbErr != nil {
		return fbErr
	}
	t.markDirty(bn, dirtyStyle|dirtyLayout|dirtyPaint|dirtySemantics|dirtySummary)
	bn.addInhDirtyMask(inhAll)
	t.ids.dirty = true
	t.actionsDirty = true
	return nil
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
	return anchorGeometry{
		kind:        anchorResolved,
		rect:        geom.bounds,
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
		return anchorGeometry{
			kind:        anchorResolved,
			rect:        cur.bounds,
			dir:         cur.effectiveLayoutDir(),
			hostOverlay: enclosingOverlayID(cur),
		}
	}
	return anchorGeometry{kind: anchorRootFallback, dir: fallbackDir}
}

func (p *framePipeline) deactivateOverlayPreservingReject(ovNode *RenderNode, s *overlayScratch) {
	ov := ovNode.overlayCold()
	if ov != nil && ov.state == overlayRejected && ov.ovDirty&ovDirtySpec == 0 {
		p.deactivateOverlay(ovNode, overlayRejected, s)
		return
	}
	p.deactivateOverlay(ovNode, overlayInactive, s)
}

func (p *framePipeline) rejectOverlay(ovNode *RenderNode, sig overlayDiagSig, err error, s *overlayScratch) {
	ov := ovNode.overlayCold()
	if ov == nil {
		return
	}
	p.deactivateOverlay(ovNode, overlayRejected, s)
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

func (p *framePipeline) deactivateOverlay(ovNode *RenderNode, state overlayState, s *overlayScratch) {
	if ovNode == nil {
		return
	}
	ov := ovNode.overlayCold()
	if ov == nil {
		return
	}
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
	if len(ovNode.children) > 0 {
		p.deactivateNestedOverlays(ovNode.children, state, s)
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

func (p *framePipeline) deactivateNestedOverlays(nodes []*RenderNode, state overlayState, s *overlayScratch) {
	for _, n := range nodes {
		if n == nil || n.flags&flagDead != 0 {
			continue
		}
		if n.isOverlayHost() {
			p.deactivateOverlay(n, state, s)
			continue
		}
		p.deactivateNestedOverlays(n.children, state, s)
	}
}

func (p *framePipeline) publishOverlayOrder(root *RenderNode, s *overlayScratch) {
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
				p.deactivateOverlay(oldNode, overlayInactive, s)
			}
		}
	}
	if len(s.dfs) == 0 {
		p.tree.overlays = nil
		return
	}
	if !slices.Equal(p.tree.overlays, s.dfs) {
		p.tree.overlays = append(p.tree.overlays[:0], s.dfs...)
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
	effHidden := n.flags&flagOwnHidden != 0 || childCtx.hidden
	updateFlag(&n.flags, flagPrivate, effPrivate)
	updateFlag(&n.flags, flagDisabled, effDisabled)
	updateFlag(&n.flags, flagHidden, effHidden)
	childCtx.private = effPrivate
	childCtx.disabled = effDisabled
	childCtx.hidden = effHidden
	childCtx, fbInh := p.applyFallbackAndRedaction(n, childCtx)
	childInh |= fbInh
	if n.flags&flagPrivate != prevFlags&flagPrivate {
		childInh |= inhPrivate
	}
	if n.flags&flagDisabled != prevFlags&flagDisabled {
		childInh |= inhDisabled
	}
	hiddenChanged := n.flags&flagHidden != prevFlags&flagHidden
	if hiddenChanged {
		childInh |= inhHidden
		p.tree.actionsDirty = true
	}
	n.opacity = 1
	n.setEffectiveLayoutDir(childCtx.layoutDir)

	ctxDiff := diffInheritedStyleCtx(ov.inheritedCtx, childCtx, ov.hasInheritedCtx)
	if childInh != 0 || ctxDiff != 0 || hiddenChanged {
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

func (p *framePipeline) recoverInOverlayCascade(start *RenderNode, err error, s *overlayScratch, ctx *overlayRunCtx) {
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
		var fbErr error
		if s != nil && enclosingOverlay(bn) != nil {
			fbErr = p.recoverBoundaryInOverlayPhase(bn, routedErr, s, ctx)
		} else if s != nil {
			p.purgeSubtreeFromOverlayMaps(bn.children, s)
			fbErr = p.recoverBoundaryDeferred(bn, routedErr, ctx.baseTheme, ctx.baseDir, s.frameGKs, s.frameRefs, false, ctx.recordTombstone)
			if fbErr == nil {
				p.tree.actionsDirty = true
			}
		} else {
			fbErr = p.recoverBoundarySingle(bn, routedErr, ctx.baseTheme, ctx.baseDir)
		}
		if fbErr != nil {
			curNode = bn.parentPtr
			curErr = fbErr
			continue
		}
		return
	}
}

func (p *framePipeline) runOverlayStylePhase(ovNode *RenderNode, ctx inheritedStyleCtx, s *overlayScratch, runCtx *overlayRunCtx, forceAll bool) (recovered, needMainRestart bool, err error) {
	return p.runOverlayStylePhaseInternal(ovNode, nil, ctx, s, runCtx, forceAll)
}

func (p *framePipeline) runOverlayStylePhaseScoped(ovNode, stopAt *RenderNode, ctx inheritedStyleCtx, forceAll bool) error {
	_, _, err := p.runOverlayStylePhaseInternal(ovNode, stopAt, ctx, nil, nil, forceAll)
	return err
}

func (p *framePipeline) runOverlayStylePhaseInternal(ovNode, stopAt *RenderNode, ctx inheritedStyleCtx, s *overlayScratch, runCtx *overlayRunCtx, forceAll bool) (recovered, needMainRestart bool, err error) {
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
		pep := p.resolveOverlayStyleChildrenSafe(ovNode, ctx, inhMask, forceAll)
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
			var fbErr error
			if s != nil && runCtx != nil && enclosingOverlay(bn) != nil {
				fbErr = p.recoverBoundaryInOverlayPhase(bn, routedErr, s, runCtx)
			} else if s != nil && runCtx != nil {
				p.purgeSubtreeFromOverlayMaps(bn.children, s)
				fbErr = p.recoverBoundaryDeferred(bn, routedErr, ctx.theme, ctx.layoutDir, s.frameGKs, s.frameRefs, false, runCtx.recordTombstone)
				if fbErr == nil {
					p.tree.actionsDirty = true
				}
			} else {
				fbErr = p.recoverBoundarySingle(bn, routedErr, ctx.theme, ctx.layoutDir)
			}
			if fbErr != nil {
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

func (p *framePipeline) layoutAndPlaceOverlay(ovNode *RenderNode, ov *overlayCold, anchor anchorGeometry, s *overlayScratch, ctx *overlayRunCtx) overlayLayoutResult {
	var res overlayLayoutResult
	visRoot := firstVisibleVisualChildNode(ovNode)
	if visRoot == nil {
		prevPlaced := ov.placed
		prevBounds := ovNode.bounds
		for _, ch := range ovNode.children {
			clearOverlaySubtreeLayoutDirty(ch)
			clearOverlaySubtreeBounds(ch)
		}
		ov.layoutErr = nil
		ov.lastMatchSig = overlayMatchSig{}
		ov.placed = PlacedOverlay{}
		ov.flippedHorizontal = false
		ov.flippedVertical = false
		ov.ovDirty &^= ovDirtyLayout
		ovNode.bounds = Rect{}
		if prevPlaced != (PlacedOverlay{}) || prevBounds != (Rect{}) {
			ov.ovDirty |= ovDirtySummary | ovDirtyPaint
			res.layoutsChanged = true
		}
		return res
	}
	trigger := anchor.rect
	if anchor.kind == anchorRootFallback {
		trigger = Rect{}
	}
	matchMinW := float32(-1)
	rs, _ := visRoot.effectiveResolvedStyle()
	rawStyle := toLayoutStyle(rs, visRoot.effectiveLayoutDir(), visRoot.flags&flagHidden != 0)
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
		// Unique t.layout was reset: recover boundary and escalate to rerun main Phase 3a + 3c.
		p.resetLayoutTreeForRecovery()
		p.recoverInOverlayCascade(p.tree.arena.resolve(pep.nodeID), pep.err, s, ctx)
		res.needMainRestart = true
		return res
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
		ov.placed = PlacedOverlay{TriggerRect: trigger}
		ovNode.bounds = Rect{}
		return res
	}

	l := p.tree.layout.Layout(rootLID)
	inheritBesideFlip := false
	if ov.spec.placement == OverlayBeside && anchor.hostOverlay != 0 {
		if hostNode := p.tree.arena.resolve(anchor.hostOverlay); hostNode != nil {
			if hostOv := hostNode.overlayCold(); hostOv != nil && hostOv.spec.placement == OverlayBeside && hostOv.flippedHorizontal {
				inheritBesideFlip = true
			}
		}
	}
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
	p.placeNode(visRoot, panelRect.X-l.Location.X, panelRect.Y-l.Location.Y, ctx.scale)
	ovNode.bounds = panelRect
	for cur := visRoot.parentPtr; cur != nil && cur != ovNode; cur = cur.parentPtr {
		cur.bounds = panelRect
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
	ov.ovDirty &^= ovDirtyLayout
	if ov.placed != prevPlaced {
		ov.ovDirty |= ovDirtySummary | ovDirtyPaint
	}
	res.layoutsChanged = true
	return res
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

func clearOverlaySubtreeBounds(n *RenderNode) {
	if isOverlaySubtreeBoundary(n) {
		return
	}
	n.bounds = Rect{}
	for _, ch := range n.children {
		clearOverlaySubtreeBounds(ch)
	}
}

func clearOverlayPaintDirty(ovNode *RenderNode) {
	if ovNode == nil || ovNode.flags&flagDead != 0 {
		return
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

func (p *framePipeline) commitOverlayBoundsAfterOracle(root *RenderNode, overlayLayoutsChanged bool, deactivated []NodeID) {
	for _, id := range deactivated {
		if n := p.tree.arena.resolve(id); n != nil && n.isOverlayHost() {
			n.prevBounds = n.bounds
		}
	}
	if root != nil && overlayLayoutsChanged {
		for _, id := range p.tree.overlays {
			if ovNode := p.tree.arena.resolve(id); ovNode != nil {
				commitOverlayPrevBounds(ovNode)
			}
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
		p.enqueuePostEvent(func() {
			n := t.arena.resolve(ovID)
			curOv := n.overlayCold()
			if curOv == nil || curOv.state != overlayActive {
				return
			}
			fn(placed)
		})
	}
}

func (p *framePipeline) paintOverlayLayer(sc *scene.Scene, ovNode *RenderNode, baseTheme *Theme, viewport Rect, scale float32) bool {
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
	var panicVal any
	func() {
		defer func() {
			if r := recover(); r != nil {
				panicVal = r
			}
		}()
		for _, ch := range ovNode.children {
			p.paintNode(sc, ch, ovTheme, 1, viewport, scale)
		}
	}()
	if panicVal == nil {
		sc.ReleaseMark(m)
		return false
	}
	sc.Rewind(m)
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
		if fbErr := p.recoverBoundarySingle(bn, routedErr, baseTheme, p.tree.effectiveLayoutDir()); fbErr != nil {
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

func sameRefMap(a, b map[*Ref]NodeID) bool {
	if len(a) != len(b) {
		return false
	}
	for r, id := range a {
		if bid, ok := b[r]; !ok || bid != id {
			return false
		}
	}
	return true
}
