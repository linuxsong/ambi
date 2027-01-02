package core

import (
	"slices"
	"time"

	"github.com/linuxsong/ambi/internal/layout"
)

type lbScopeKind uint8

const (
	lbScopeMain lbScopeKind = iota
	lbScopeOverlay
	lbScopeFallback
	lbScopeVirtualRow
)

type lbScopeSpec struct {
	kind    lbScopeKind
	scopeID NodeID
	root    *RenderNode
	ovCtx   overlayRunCtx
	failure **virtualRowStep2Failure
	// noLayout mirrors lbComputeOutcome.noLayout for the current round. layoutFailed
	// tells a layout error apart from hidden content.
	noLayout     bool
	layoutFailed bool
}

type lbWaveResult struct {
	ranWave         bool
	mutatedLayout   bool
	recoveredRetry  bool
	needMainRestart bool
	fatalErr        error
}

type lbComputeOutcome struct {
	recovered       bool
	didReset        bool
	hitLayoutPanic  bool
	compErr         error
	fbLID           layout.NodeID
	computedVisible bool
	// noLayout marks a scope with no usable layout this round. Without compErr its
	// builders settle like hidden ones. With compErr, visible builders can still
	// rebuild from their last constraints, because they may have caused the error.
	noLayout bool
}

type lbLoopResult struct {
	didReset                   bool
	compErr                    error
	fbLID                      layout.NodeID
	anyComputed                bool
	needMainRestart            bool
	hasUnsettledLayoutMutation bool
	fatalErr                   error
}

func rowSubtreeHasLB(rowNode *RenderNode) bool {
	if rowNode == nil {
		return false
	}
	var walk func(n *RenderNode) bool
	walk = func(n *RenderNode) bool {
		if isNilDeadOrLayerBoundaryHost(n) {
			return false
		}
		if n.isLayoutBuilder() {
			return true
		}
		return slices.ContainsFunc(n.children, walk)
	}
	return walk(rowNode)
}

// rowSubtreeHasPendingLBWork reports whether a builder in the row has work. With
// evaluate it runs Computed checks to find out; without, an open check counts as work.
func rowSubtreeHasPendingLBWork(t *treeStore, rowNode *RenderNode, evaluate bool) bool {
	if t == nil || t.layoutBuilderCount == 0 {
		return false
	}
	var walk func(n *RenderNode, depth int, allowPath1 bool) bool
	walk = func(n *RenderNode, depth int, allowPath1 bool) bool {
		if isNilDeadOrLayerBoundaryHost(n) {
			return false
		}
		allowPath1 = lbPath1Allowed(t, n, allowPath1)
		if n.isLayoutBuilder() {
			depth++
			subNeedsRun := allowPath1 && n.cold.buildSub != nil && n.cold.buildSub.state != computedClean
			if subNeedsRun && evaluate {
				subNeedsRun = nodeBuildSubNeedsRunSafe(n, t.app)
			}
			if probeLBNodeWork(t, n, depth, allowPath1, subNeedsRun, n.layoutBuilderCold().subReconcileDirty) != lbWorkNone {
				return true
			}
		}
		for _, ch := range n.children {
			if walk(ch, depth, allowPath1) {
				return true
			}
		}
		return false
	}
	return walk(rowNode, 0, true)
}

func countAncestorLayoutBuildersInLayer(n *RenderNode) int {
	depth := 0
	for cur := n; cur != nil; cur = cur.parentPtr {
		if cur.isLayerBoundaryHost() {
			break
		}
		if cur.isLayoutBuilder() {
			depth++
		}
	}
	return depth
}

func (p *framePipeline) collectScopeLBWave(scope lbScopeSpec, s *lbPipelineState, tx *presentRestartState) {
	switch scope.kind {
	case lbScopeOverlay:
		for _, ch := range overlayContentChildren(scope.root) {
			p.collectLBWaveNode(ch, 0, !scope.noLayout || scope.layoutFailed, scope, s, tx)
		}
	case lbScopeFallback:
		baseDepth := countAncestorLayoutBuildersInLayer(scope.root.parentPtr)
		for _, ch := range scope.root.children {
			p.collectLBWaveNode(ch, baseDepth, true, scope, s, tx)
		}
	default:
		p.collectLBWaveNode(scope.root, 0, !scope.noLayout || scope.layoutFailed, scope, s, tx)
	}
}

func (p *framePipeline) queueLBWaveItem(s *lbPipelineState, item lbWaveItem) {
	s.wave = append(s.wave, item)
}

func (p *framePipeline) collectLBWaveNode(n *RenderNode, depth int, allowPath1 bool, scope lbScopeSpec, s *lbPipelineState, tx *presentRestartState) {
	if isNilDeadOrLayerBoundaryHost(n) {
		return
	}
	if isNestedFailedFallbackBoundary(n, scope) {
		return
	}
	allowPath1 = lbPath1Allowed(p.tree, n, allowPath1)
	if n.isLayoutBuilder() {
		if p.tryQueueLBNode(n, depth+1, allowPath1, scope, s, tx) {
			return
		}
		depth++
	}
	for _, ch := range n.children {
		p.collectLBWaveNode(ch, depth, allowPath1, scope, s, tx)
	}
}

// tryQueueLBNode queues the work of one builder for this wave and reports whether it
// did. The work of a queued builder decides what its subtree looks like, so the caller
// does not descend into it.
func (p *framePipeline) tryQueueLBNode(n *RenderNode, depth int, visible bool, scope lbScopeSpec, s *lbPipelineState, tx *presentRestartState) bool {
	lb := n.layoutBuilderCold()
	in := lbWorkInput{depth: depth, layoutFailed: scope.layoutFailed}
	switch {
	case !visible:
	case scope.layoutFailed:
		in.constraints, in.hasConstraints = lb.lastConstraints, lb.hasBuilt
	default:
		in.constraints, in.hasConstraints = observedBoxConstraints(p.tree, n)
	}
	in.allowPath1 = in.hasConstraints
	item := lbWaveItem{node: n, constraints: in.constraints, depth: depth, allowPath1: in.allowPath1}
	if lb.buildFn == nil && len(n.children) > 0 {
		item.work = lbWorkNilUnmount
		p.queueLBWaveItem(s, item)
		return true
	}
	if in.allowPath1 {
		in.subNeedsRun = p.lbSubNeedsRun(n)
		if !scope.layoutFailed {
			in.block = p.lbActiveBlock(n, lb, in.constraints, scope, tx)
			in.reconciled = tx.hasLBReconciled(n.id)
		}
	} else {
		lb.needsBuild = true // build once it is shown or laid out
	}
	if len(n.children) > 0 || in.block.inheritedFreeze {
		in.subReconcile = p.lbHasSubReconcileDirty(n, lb, in.block.inheritedFreeze)
	}
	item.work = classifyLBNodeWork(n, lb, in)
	if item.work == lbWorkPath1 || item.work == lbWorkResize {
		tx.clearLBBlocked(n.id, scope.scopeID)
		if !p.blockLBPath1IfLimited(n, lb, in.constraints, depth, scope, tx) {
			p.queueLBWaveItem(s, item)
			return true
		}
		item.work = lbWorkNone
		if in.subReconcile && len(n.children) > 0 {
			item.work = lbWorkPath2
		}
	} else if in.block.inheritedFreeze {
		tx.setLBBlocked(n.id, scope.scopeID, in.block)
	}
	n.dirty &^= dirtyPostLayout
	if item.work != lbWorkPath2 {
		return false
	}
	item.allowPath1 = visible
	p.queueLBWaveItem(s, item)
	return true
}

func clearBlockedLBStaleTriggers(n *RenderNode, lb *layoutBuilderCold) {
	n.dirty &^= dirtyPostLayout
	lb.needsBuild = false
	lb.pendingParentMigrated = false
	if n.cold != nil && n.cold.buildSub != nil {
		n.cold.buildSub.state = computedClean
	}
}

func (p *framePipeline) blockLBPath1IfLimited(n *RenderNode, lb *layoutBuilderCold, nextC BoxConstraints, nextDepth int, scope lbScopeSpec, tx *presentRestartState) bool {
	if nextDepth > maxLayoutBuilderNestingDepth {
		tx.setLBBlocked(n.id, scope.scopeID, lbBlockedRecord{code: lbDiagMaxDepth, constraints: nextC})
		p.setLBReconcileAnimation(n.id, false, time.Time{})
		p.reportLBNodeDiagnostic(lb, lbDiagMaxDepth, errLayoutBuilderMaxDepthExceeded)
		clearBlockedLBStaleTriggers(n, lb)
		return true
	}
	if tx.lbNodeRoundCount(n.id) >= maxLayoutBuilderNodeRounds {
		tx.setLBBlocked(n.id, scope.scopeID, lbBlockedRecord{code: lbDiagCycle, constraints: nextC})
		p.setLBReconcileAnimation(n.id, false, time.Time{})
		p.reportLBNodeDiagnostic(lb, lbDiagCycle, errLayoutBuilderCycle)
		clearBlockedLBStaleTriggers(n, lb)
		return true
	}
	if tx.lbScopeIterCount(scope.scopeID) >= maxLayoutBuilderScopeIters {
		tx.setLBBlocked(n.id, scope.scopeID, lbBlockedRecord{code: lbDiagScopeLimit, constraints: nextC})
		p.setLBReconcileAnimation(n.id, false, time.Time{})
		p.reportLBScopeLimitDiagnostic(scope)
		clearBlockedLBStaleTriggers(n, lb)
		return true
	}
	return false
}

func (p *framePipeline) settleLayoutBuildersInScope(scope lbScopeSpec, tx *presentRestartState) lbWaveResult {
	s := &p.lb
	s.resetWave()
	defer s.resetWave()
	p.collectScopeLBWave(scope, s, tx)
	if len(s.wave) == 0 {
		return lbWaveResult{}
	}
	res := lbWaveResult{ranWave: true}
	// A builder that only follows its constraints waits until the wave has no other
	// layout change left to make. Such a change can move the constraints again, and every
	// rebuild counts against maxLayoutBuilderNodeRounds.
	for _, resize := range [...]bool{false, true} {
		for _, item := range s.wave {
			if (item.work == lbWorkResize) != resize || item.node.flags&flagDead != 0 {
				continue
			}
			if stop := p.runLBWaveItem(item, scope, tx, &res); stop {
				return res
			}
		}
		if res.mutatedLayout {
			break
		}
	}
	return res
}

func (p *framePipeline) runLBWaveItem(item lbWaveItem, scope lbScopeSpec, tx *presentRestartState, res *lbWaveResult) bool {
	switch item.work {
	case lbWorkNilUnmount:
		if p.unmountNilLBChildren(item, scope, tx) {
			res.mutatedLayout = true
		}
		return false
	case lbWorkPath1, lbWorkResize:
		tx.incLBNodeRound(item.node.id)
		builtOK, recoveredRetry, needMainRestart, fatalErr := p.buildSingleScopeLB(item, scope, tx)
		return recordLBStepResult(builtOK, recoveredRetry, needMainRestart, fatalErr, res)
	case lbWorkPath2:
		mutated, recoveredRetry, needMainRestart, fatalErr := p.buildPath2ScopeLB(item, scope, tx)
		return recordLBStepResult(mutated, recoveredRetry, needMainRestart, fatalErr, res)
	default:
		return false
	}
}

func recordLBStepResult(mutated, recoveredRetry, needMainRestart bool, fatalErr error, res *lbWaveResult) bool {
	if fatalErr != nil {
		res.fatalErr = fatalErr
		return true
	}
	if needMainRestart {
		res.needMainRestart = true
		return true
	}
	if recoveredRetry {
		res.recoveredRetry = true
		return true
	}
	if mutated {
		res.mutatedLayout = true
	}
	return false
}

func (p *framePipeline) runLayoutBuilderScopeLoop(
	scope lbScopeSpec,
	tx *presentRestartState,
	computeFn func() lbComputeOutcome,
) (res lbLoopResult) {
	settled := false
	defer func() {
		if settled {
			if scope.kind == lbScopeMain {
				scope.root = p.tree.rootNode()
			}
			p.projectBlockedLBStateInScope(scope, tx)
		}
	}()
	for {
		out := computeFn()
		if out.didReset {
			res.didReset = true
		}
		if out.recovered {
			continue
		}
		res.fbLID = out.fbLID
		res.compErr = out.compErr
		if out.hitLayoutPanic {
			res.needMainRestart = true
			return res
		}
		if out.computedVisible {
			res.anyComputed = true
		}
		if !out.noLayout && (out.compErr != nil || !out.computedVisible) {
			return res
		}
		scope.noLayout = out.noLayout
		scope.layoutFailed = out.noLayout && out.compErr != nil
		if p.tree.layoutBuilderCount == 0 {
			return res
		}
		if scope.kind == lbScopeMain {
			scope.root = p.tree.rootNode()
			if scope.root == nil {
				return res
			}
		}
		waveRes := p.settleLayoutBuildersInScope(scope, tx)
		if waveRes.fatalErr != nil {
			res.fatalErr = waveRes.fatalErr
			return res
		}
		if waveRes.needMainRestart {
			res.needMainRestart = true
			return res
		}
		if waveRes.recoveredRetry || waveRes.mutatedLayout {
			if tx.lbScopeIterCount(scope.scopeID) >= maxLayoutBuilderScopeIters {
				res.hasUnsettledLayoutMutation = true
				p.reportLBScopeLimitDiagnostic(scope)
				return res
			}
			tx.incLBScopeIter(scope.scopeID)
			continue
		}
		settled = true
		return res
	}
}
