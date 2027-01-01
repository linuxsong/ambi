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
	kind       lbScopeKind
	scopeID    NodeID
	root       *RenderNode
	ovCtx      overlayRunCtx
	limitEpoch *uint64
	failure    **virtualRowStep2Failure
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

func rowSubtreeHasPendingLBWork(t *treeStore, rowNode *RenderNode) bool {
	if t == nil || t.layoutBuilderCount == 0 {
		return false
	}
	var walk func(n *RenderNode, depth int, allowPath1 bool) bool
	walk = func(n *RenderNode, depth int, allowPath1 bool) bool {
		if isNilDeadOrLayerBoundaryHost(n) {
			return false
		}
		effectiveAllow := allowPath1 && n.flags&flagStyleHidden == 0 && !isPausedFallbackBoundary(n)
		if effectiveAllow && n.layoutID != invalidLayoutID && t.layout.Collapsed(n.layoutID) {
			effectiveAllow = false
		}
		if n.isLayoutBuilder() {
			depth++
			if layoutBuilderRowNodeHasWork(t, n, depth, effectiveAllow) {
				return true
			}
		}
		for _, ch := range n.children {
			if walk(ch, depth, effectiveAllow) {
				return true
			}
		}
		return false
	}
	return walk(rowNode, 0, true)
}

func layoutBuilderRowNodeHasWork(t *treeStore, n *RenderNode, depth int, effectiveAllow bool) bool {
	lb := n.layoutBuilderCold()
	if lb == nil {
		return false
	}
	if lb.buildFn == nil && len(n.children) > 0 {
		return true
	}
	if len(n.children) > 0 && lb.subReconcileDirty {
		return true
	}
	if n.dirty&dirtyPostLayout != 0 {
		return true // a hidden builder still has to absorb its trigger
	}
	if !effectiveAllow {
		return false
	}
	if lb.needsBuild || lb.pendingParentMigrated {
		return true
	}
	if n.cold != nil && n.cold.buildSub != nil && n.cold.buildSub.state != computedClean {
		return true
	}
	// Like lbNeedsPath1, a frozen builder waits for the input that blocked it to change.
	settledConstraints := lb.lastConstraints
	if lb.lastFrameBlocked != lbDiagNone {
		if lb.lastFrameBlocked == lbDiagMaxDepth && depth <= maxLayoutBuilderNestingDepth {
			return true
		}
		settledConstraints = lb.blockedConstraints
	} else if !lb.hasBuilt {
		return true
	}
	if n.layoutID == invalidLayoutID {
		return false
	}
	obs := t.layout.ObservedConstraints(n.layoutID)
	return obs.Active && boxConstraintsFromObserved(obs) != settledConstraints
}

func rowSubtreeEvaluateLBChecks(t *treeStore, rowNode *RenderNode) {
	var walk func(n *RenderNode, allowPath1 bool)
	walk = func(n *RenderNode, allowPath1 bool) {
		if isNilDeadOrLayerBoundaryHost(n) {
			return
		}
		effectiveAllow := allowPath1 && n.flags&flagStyleHidden == 0 && !isPausedFallbackBoundary(n)
		if effectiveAllow && n.layoutID != invalidLayoutID && t.layout.Collapsed(n.layoutID) {
			effectiveAllow = false
		}
		if effectiveAllow && n.isLayoutBuilder() && n.cold != nil && n.cold.buildSub != nil && n.cold.buildSub.state == computedCheck {
			n.cold.buildSub.needsRun(t.app)
		}
		for _, ch := range n.children {
			walk(ch, effectiveAllow)
		}
	}
	walk(rowNode, true)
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
	effectiveAllow := allowPath1 && n.flags&flagStyleHidden == 0 && !isPausedFallbackBoundary(n)
	if effectiveAllow && n.layoutID != invalidLayoutID && p.tree.layout.Collapsed(n.layoutID) {
		effectiveAllow = false
	}
	if n.isLayoutBuilder() {
		if p.tryQueueLBNode(n, depth+1, effectiveAllow, scope, s, tx) {
			return
		}
		depth++
	}
	for _, ch := range n.children {
		p.collectLBWaveNode(ch, depth, effectiveAllow, scope, s, tx)
	}
}

func (p *framePipeline) tryQueueLBNode(n *RenderNode, nextDepth int, effectiveAllow bool, scope lbScopeSpec, s *lbPipelineState, tx *presentRestartState) bool {
	lb := n.layoutBuilderCold()
	if lb == nil {
		return false
	}
	var nextC BoxConstraints
	hasConstraints := false
	switch {
	case !effectiveAllow:
	case scope.layoutFailed:
		nextC, hasConstraints = lb.lastConstraints, lb.hasBuilt
	case n.layoutID != invalidLayoutID:
		if obs := p.tree.layout.ObservedConstraints(n.layoutID); obs.Active {
			nextC, hasConstraints = boxConstraintsFromObserved(obs), true
		}
	}
	if lb.buildFn == nil && len(n.children) > 0 {
		p.queueLBWaveItem(s, lbWaveItem{
			node:        n,
			constraints: nextC,
			depth:       nextDepth,
			action:      lbActionNilUnmount,
			allowPath1:  hasConstraints,
		})
		return true
	}
	if !effectiveAllow {
		lb.needsBuild = true
		n.dirty &^= dirtyPostLayout
		return p.tryQueueLBPath2(n, lb, nextDepth, false, s)
	}
	if hasConstraints {
		var needsPath1 bool
		if scope.layoutFailed {
			needsPath1 = p.lbHasNewTrigger(n, lb)
		} else {
			needsPath1 = p.lbNeedsPath1(n, lb, nextC, nextDepth, scope, tx)
		}
		if needsPath1 {
			if p.blockLBPath1IfLimited(n, lb, nextC, nextDepth, scope, tx) {
				return p.tryQueueLBPath2(n, lb, nextDepth, effectiveAllow, s)
			}
			p.queueLBWaveItem(s, lbWaveItem{
				node:        n,
				constraints: nextC,
				depth:       nextDepth,
				action:      lbActionPath1,
				allowPath1:  true,
			})
			return true
		}
		n.dirty &^= dirtyPostLayout
	} else if scope.layoutFailed {
		n.dirty &^= dirtyPostLayout // never built, so !hasBuilt keeps the build pending
	}
	return p.tryQueueLBPath2(n, lb, nextDepth, effectiveAllow, s)
}

// lbHasNewTrigger reports a trigger that arrived since the last build. Unlike
// lbNeedsPath1 it ignores needsBuild, which also records that an earlier frame had no
// constraints. That keeps a rebuild under a layout error to one attempt per trigger.
func (p *framePipeline) lbHasNewTrigger(n *RenderNode, lb *layoutBuilderCold) bool {
	subNeeds := p.lbSubNeedsRun(n)
	return subNeeds || n.dirty&dirtyPostLayout != 0 || lb.pendingParentMigrated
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

func (p *framePipeline) tryQueueLBPath2(n *RenderNode, lb *layoutBuilderCold, nextDepth int, effectiveAllow bool, s *lbPipelineState) bool {
	if len(n.children) == 0 {
		return false
	}
	if !p.lbHasSubReconcileDirty(n, lb, false) {
		return false
	}
	p.queueLBWaveItem(s, lbWaveItem{
		node:       n,
		depth:      nextDepth,
		action:     lbActionPath2,
		allowPath1: effectiveAllow,
	})
	return true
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
	for _, item := range s.wave {
		if item.node.flags&flagDead != 0 {
			continue
		}
		if stop := p.runLBWaveItem(item, scope, tx, &res); stop {
			break
		}
	}
	return res
}

func (p *framePipeline) runLBWaveItem(item lbWaveItem, scope lbScopeSpec, tx *presentRestartState, res *lbWaveResult) bool {
	switch item.action {
	case lbActionNilUnmount:
		if p.unmountNilLBChildren(item, scope, tx) {
			res.mutatedLayout = true
		}
		return false
	case lbActionPath1:
		tx.incLBNodeRound(item.node.id)
		builtOK, recoveredRetry, needMainRestart, fatalErr := p.buildSingleScopeLB(item, scope, tx)
		return recordLBStepResult(builtOK, recoveredRetry, needMainRestart, fatalErr, res)
	case lbActionPath2:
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
		if scope.kind != lbScopeFallback {
			p.resetFallbackPausedInScope()
		}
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
