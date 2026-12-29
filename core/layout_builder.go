package core

import (
	"errors"
	"maps"
	"math"
	"slices"

	"github.com/linuxsong/ambi/internal/layout"
)

const (
	maxLayoutBuilderNodeRounds   uint8 = 2
	maxLayoutBuilderNestingDepth int   = 8
	maxLayoutBuilderScopeIters   uint8 = 16
	lbScratchRetainCap           int   = 64
)

var (
	errLayoutBuilderMaxDepthExceeded = errors.New("core: LayoutBuilder exceeded maximum nesting depth")
	errLayoutBuilderCycle            = errors.New("core: LayoutBuilder constraint feedback cycle")
	errLayoutBuilderIterationLimit   = errors.New("core: LayoutBuilder exceeded iteration limit")
)

// BoxConstraints describes the four-quadrant width and height bounds offered to
// a LayoutBuilder content box (Tight, Bounded Loose, Mixed, or Unbounded).
// MaxWidth and MaxHeight use +Inf when unbounded.
type BoxConstraints struct {
	MinWidth  float32
	MaxWidth  float32
	MinHeight float32
	MaxHeight float32
}

func normalizeConstraintAxis(lo, hi float32) (minV, maxV float32) {
	if lo != lo || lo <= 0 || math.IsInf(float64(lo), 1) {
		minV = 0
	} else {
		minV = lo
	}
	switch {
	case hi != hi || hi <= 0:
		maxV = 0
	case math.IsInf(float64(hi), 1):
		maxV = float32(math.Inf(1))
	default:
		maxV = hi
	}
	if maxV < minV {
		maxV = minV
	}
	return minV, maxV
}

func clampConstraintAxis(v, minV, maxV float32) float32 {
	if v != v || v <= 0 {
		v = 0
	}
	if v < minV {
		return minV
	}
	if v > maxV {
		return maxV
	}
	return v
}

// HasBoundedWidth reports whether MaxWidth is finite after normalization.
func (c BoxConstraints) HasBoundedWidth() bool {
	_, maxW := normalizeConstraintAxis(c.MinWidth, c.MaxWidth)
	return !math.IsInf(float64(maxW), 1)
}

// HasBoundedHeight reports whether MaxHeight is finite after normalization.
func (c BoxConstraints) HasBoundedHeight() bool {
	_, maxH := normalizeConstraintAxis(c.MinHeight, c.MaxHeight)
	return !math.IsInf(float64(maxH), 1)
}

// HasTightWidth reports whether MinWidth equals MaxWidth after normalization.
func (c BoxConstraints) HasTightWidth() bool {
	minW, maxW := normalizeConstraintAxis(c.MinWidth, c.MaxWidth)
	return minW == maxW
}

// HasTightHeight reports whether MinHeight equals MaxHeight after normalization.
func (c BoxConstraints) HasTightHeight() bool {
	minH, maxH := normalizeConstraintAxis(c.MinHeight, c.MaxHeight)
	return minH == maxH
}

// IsTight reports whether both width and height constraints are tight.
func (c BoxConstraints) IsTight() bool {
	return c.HasTightWidth() && c.HasTightHeight()
}

// Constrain clamps s into the normalized [Min, Max] bounds on both axes.
func (c BoxConstraints) Constrain(s Size) Size {
	minW, maxW := normalizeConstraintAxis(c.MinWidth, c.MaxWidth)
	minH, maxH := normalizeConstraintAxis(c.MinHeight, c.MaxHeight)
	return Size{
		Width:  clampConstraintAxis(s.Width, minW, maxW),
		Height: clampConstraintAxis(s.Height, minH, maxH),
	}
}

// Smallest returns the normalized minimum size permitted by c.
func (c BoxConstraints) Smallest() Size {
	minW, _ := normalizeConstraintAxis(c.MinWidth, c.MaxWidth)
	minH, _ := normalizeConstraintAxis(c.MinHeight, c.MaxHeight)
	return Size{Width: minW, Height: minH}
}

// Biggest returns the normalized maximum size permitted by c (+Inf when unbounded).
func (c BoxConstraints) Biggest() Size {
	_, maxW := normalizeConstraintAxis(c.MinWidth, c.MaxWidth)
	_, maxH := normalizeConstraintAxis(c.MinHeight, c.MaxHeight)
	return Size{Width: maxW, Height: maxH}
}

func boxConstraintsFromObserved(obs layout.ObservedConstraints) BoxConstraints {
	minW, maxW := normalizeConstraintAxis(obs.MinWidth, obs.MaxWidth)
	minH, maxH := normalizeConstraintAxis(obs.MinHeight, obs.MaxHeight)
	return BoxConstraints{
		MinWidth:  minW,
		MaxWidth:  maxW,
		MinHeight: minH,
		MaxHeight: maxH,
	}
}

// LayoutBuilderElement describes a deferred post-layout builder container whose
// single child is constructed from the container's observed BoxConstraints.
type LayoutBuilderElement struct {
	build     func(cx *Cx, constraints BoxConstraints) Element
	style     styleChain
	paint     *PaintBindings
	ref       *Ref
	id        string
	scopeID   string
	key       string
	globalKey GlobalKey
	hasKey    bool
	private   bool
	disabled  bool
}

func (*LayoutBuilderElement) isElement() {}

func (e *LayoutBuilderElement) isNilElem() bool { return e == nil }

// LayoutBuilder constructs a container that builds its single child from the
// layout constraints resolved for its content box.
func LayoutBuilder(build func(cx *Cx, constraints BoxConstraints) Element) *LayoutBuilderElement {
	return &LayoutBuilderElement{build: build}
}

// Style appends immutable styles left-to-right onto e, skipping zero styles.
func (e *LayoutBuilderElement) Style(styles ...Style) *LayoutBuilderElement {
	if e == nil {
		return nil
	}
	for _, s := range styles {
		e.style.appendStyle(s)
	}
	return e
}

// Paint attaches dynamic paint-only bindings; an empty PaintBindings clears them.
func (e *LayoutBuilderElement) Paint(b PaintBindings) *LayoutBuilderElement {
	if e == nil {
		return nil
	}
	if b.isEmpty() {
		e.paint = nil
		return e
	}
	cp := b
	e.paint = &cp
	return e
}

// Ref binds r to the reconciled NodeID of this container.
func (e *LayoutBuilderElement) Ref(r *Ref) *LayoutBuilderElement {
	if e == nil {
		return nil
	}
	e.ref = r
	return e
}

// ID assigns an explicit inspection identifier to this container.
func (e *LayoutBuilderElement) ID(id string) *LayoutBuilderElement {
	if e == nil {
		return nil
	}
	e.id = id
	return e
}

// ScopeID attaches a semantic scope segment to this container.
func (e *LayoutBuilderElement) ScopeID(scope string) *LayoutBuilderElement {
	if e == nil {
		return nil
	}
	e.scopeID = scope
	return e
}

// Key assigns a local reconciliation key to this container.
func (e *LayoutBuilderElement) Key(key string) *LayoutBuilderElement {
	if e == nil {
		return nil
	}
	e.key = key
	e.hasKey = true
	return e
}

// GlobalKey assigns a GlobalKey to this container.
func (e *LayoutBuilderElement) GlobalKey(key GlobalKey) *LayoutBuilderElement {
	if e == nil {
		return nil
	}
	e.globalKey = key
	return e
}

// Private marks this container and its descendants as privacy-sensitive.
func (e *LayoutBuilderElement) Private() *LayoutBuilderElement {
	if e == nil {
		return nil
	}
	e.private = true
	return e
}

// Disabled sets whether this container and its descendants are explicitly disabled.
func (e *LayoutBuilderElement) Disabled(disabled bool) *LayoutBuilderElement {
	if e == nil {
		return nil
	}
	e.disabled = disabled
	return e
}

type lbDiagKind uint8

const (
	lbDiagNone lbDiagKind = iota
	lbDiagMaxDepth
	lbDiagCycle
	lbDiagScopeLimit
)

type layoutBuilderCold struct {
	buildFn               func(cx *Cx, constraints BoxConstraints) Element
	needsBuild            bool
	subReconcileDirty     bool
	lastConstraints       BoxConstraints
	hasBuilt              bool
	pendingParentMigrated bool
	childStyleCtx         inheritedStyleCtx
	hasChildStyleCtx      bool
	lastFrameBlocked      lbDiagKind
	blockedConstraints    BoxConstraints
	lastDiagCode          lbDiagKind
}

type lbBlockedRecord struct {
	code            lbDiagKind
	constraints     BoxConstraints
	inheritedFreeze bool
}

type lbActionKind uint8

const (
	lbActionPath1 lbActionKind = iota + 1
	lbActionPath2
	lbActionNilUnmount
)

type lbWaveItem struct {
	node        *RenderNode
	constraints BoxConstraints
	depth       int
	action      lbActionKind
	allowPath1  bool
}

type lbFrameScratch struct {
	wave                 []lbWaveItem
	waveSet              map[NodeID]struct{}
	extGKs               map[GlobalKey]NodeID
	extRefs              map[*Ref]NodeID
	extOverflowStates    map[*OverflowState]NodeID
	extTextStates        map[*TextFieldState]NodeID
	extScrollControllers map[*ScrollController]NodeID
}

func resetOrDropMap[K comparable, V any](m *map[K]V) {
	if *m == nil {
		return
	}
	if len(*m) > lbScratchRetainCap {
		*m = nil
		return
	}
	clear(*m)
}

func (s *lbFrameScratch) resetWave() {
	if cap(s.wave) > lbScratchRetainCap {
		s.wave = nil
	} else {
		clear(s.wave)
		s.wave = s.wave[:0]
	}
	resetOrDropMap(&s.waveSet)
	resetOrDropMap(&s.extGKs)
	resetOrDropMap(&s.extRefs)
	resetOrDropMap(&s.extOverflowStates)
	resetOrDropMap(&s.extTextStates)
	resetOrDropMap(&s.extScrollControllers)
}

func (s *lbFrameScratch) purgeNode(n *RenderNode) {
	if n == nil {
		return
	}
	if gk := n.globalKey(); gk.Valid() && s.extGKs[gk] == n.id {
		delete(s.extGKs, gk)
	}
	if r := nodeRef(n); r != nil && s.extRefs[r] == n.id {
		delete(s.extRefs, r)
	}
	if os := nodeOverflowState(n); os != nil && s.extOverflowStates[os] == n.id {
		delete(s.extOverflowStates, os)
	}
	if ts := nodeTextFieldState(n); ts != nil && s.extTextStates[ts] == n.id {
		delete(s.extTextStates, ts)
	}
	if c := nodeScrollController(n); c != nil && s.extScrollControllers[c] == n.id {
		delete(s.extScrollControllers, c)
	}
}

func walkLiveSubtreeExcluding(roots []*RenderNode, excludeID NodeID, visit func(*RenderNode)) {
	var walk func(n *RenderNode)
	walk = func(n *RenderNode) {
		if n == nil || n.flags&flagDead != 0 || n.id == excludeID {
			return
		}
		visit(n)
		for _, ch := range n.children {
			if ch != nil && ch.parentPtr == n {
				walk(ch)
			}
		}
	}
	for _, r := range roots {
		walk(r)
	}
}

func (s *lbFrameScratch) purgeSubtree(roots []*RenderNode, excludeID NodeID) {
	walkLiveSubtreeExcluding(roots, excludeID, s.purgeNode)
}

func (t *treeStore) lookupGlobalKey(st *phase1State, sgk scopedGlobalKey) (NodeID, bool) {
	if st != nil && st.deferGlobalKeyCommits {
		if id, ok := st.stagedGKUpserts[sgk]; ok {
			return id, true
		}
		if _, deleted := st.stagedGKDeletes[sgk]; deleted {
			return 0, false
		}
	}
	id, ok := t.globalKeys[sgk]
	return id, ok
}

func (t *treeStore) stageOrWriteGlobalKey(st *phase1State, sgk scopedGlobalKey, id NodeID) {
	if st != nil && st.deferGlobalKeyCommits {
		st.recordStagedGKUndo(sgk)
		if st.stagedGKUpserts == nil {
			st.stagedGKUpserts = make(map[scopedGlobalKey]NodeID)
		}
		st.stagedGKUpserts[sgk] = id
		delete(st.stagedGKDeletes, sgk)
		return
	}
	t.globalKeys[sgk] = id
}

func (t *treeStore) stageOrDeleteGlobalKey(st *phase1State, sgk scopedGlobalKey, expectedID NodeID) {
	if st != nil && st.deferGlobalKeyCommits {
		st.recordStagedGKUndo(sgk)
		if cur, ok := st.stagedGKUpserts[sgk]; ok && cur == expectedID {
			delete(st.stagedGKUpserts, sgk)
		}
		if cur, ok := t.globalKeys[sgk]; ok && cur == expectedID {
			if st.stagedGKDeletes == nil {
				st.stagedGKDeletes = make(map[scopedGlobalKey]NodeID)
			}
			st.stagedGKDeletes[sgk] = expectedID
		}
		return
	}
	if t.globalKeys[sgk] == expectedID {
		delete(t.globalKeys, sgk)
	}
}

func (st *phase1State) recordStagedGKUndo(sgk scopedGlobalKey) {
	prevUp, hadPrevUp := st.stagedGKUpserts[sgk]
	prevDel, hadPrevDel := st.stagedGKDeletes[sgk]
	st.stagedGKLog = append(st.stagedGKLog, stagedGKUndo{
		sgk:        sgk,
		hadPrevUp:  hadPrevUp,
		prevUp:     prevUp,
		hadPrevDel: hadPrevDel,
		prevDel:    prevDel,
	})
}

func (st *phase1State) rollbackStagedGlobalKeys(mark int) {
	if st == nil || !st.deferGlobalKeyCommits || mark >= len(st.stagedGKLog) {
		return
	}
	for i := len(st.stagedGKLog) - 1; i >= mark; i-- {
		e := st.stagedGKLog[i]
		if e.hadPrevUp {
			st.stagedGKUpserts[e.sgk] = e.prevUp
		} else {
			delete(st.stagedGKUpserts, e.sgk)
		}
		if e.hadPrevDel {
			st.stagedGKDeletes[e.sgk] = e.prevDel
		} else {
			delete(st.stagedGKDeletes, e.sgk)
		}
	}
	st.stagedGKLog = st.stagedGKLog[:mark]
}

func (t *treeStore) commitStagedGlobalKeys(st *phase1State) {
	if st == nil || !st.deferGlobalKeyCommits {
		return
	}
	for sgk, expectedID := range st.stagedGKDeletes {
		if t.globalKeys[sgk] == expectedID {
			delete(t.globalKeys, sgk)
		}
	}
	for sgk, id := range st.stagedGKUpserts {
		if n := t.arena.resolve(id); n != nil && n.flags&flagDead == 0 {
			t.globalKeys[sgk] = id
		}
	}
	clear(st.stagedGKDeletes)
	clear(st.stagedGKUpserts)
	st.stagedGKLog = st.stagedGKLog[:0]
}

func (t *treeStore) reconcileLayoutBuilder(st *phase1State, elem *LayoutBuilderElement, rc reconcileContext) *RenderNode {
	node, migrated := t.matchCandidate(st, &rc, kindLayoutBuilder, nil, nil)
	created := node == nil
	if created {
		node = st.allocNode(kindLayoutBuilder)
		c := node.ensureCold()
		c.buildSub = &nodeSubscriber{
			tree:   t,
			nodeID: node.id,
			kind:   subPostLayout,
			state:  computedDirty,
		}
		c.layoutBuilder = &layoutBuilderCold{}
	}
	c := node.ensureCold()
	if c.buildSub == nil {
		c.buildSub = &nodeSubscriber{
			tree:   t,
			nodeID: node.id,
			kind:   subPostLayout,
			state:  computedDirty,
		}
	}
	if c.layoutBuilder == nil {
		c.layoutBuilder = &layoutBuilderCold{}
	}
	lb := c.layoutBuilder
	hadPrevFn := lb.buildFn != nil
	lb.buildFn = elem.build
	lb.pendingParentMigrated = lb.pendingParentMigrated || migrated || rc.parentMigrated
	if !created && len(node.children) > 0 {
		st.retainedChildLBs = append(st.retainedChildLBs, node)
	}

	t.applyNodeCommon(st, node, rc, elem.ref, elem.private, elem.disabled, false, nil, migrated)
	verifyRO := t.app != nil && t.app.isVerifyReadOnly()
	if created {
		lb.needsBuild = true
		t.markDirty(node, dirtyStyle|dirtyLayout|dirtyPaint|dirtySemantics|dirtySummary|dirtyPostLayout)
	} else if !verifyRO {
		if hadPrevFn || elem.build != nil || migrated || rc.parentMigrated {
			lb.needsBuild = true
			st.lbReconciled = append(st.lbReconciled, node.id)
			if st.oracle != nil && st.oracle.tape != nil {
				st.oracle.tape.recordLBReconciled(t.makeNodeOracleLBKey(st.oracle, node, rc.nodePath), lb.lastFrameBlocked != lbDiagNone)
			}
			t.markDirty(node, dirtyPostLayout)
		}
	} else {
		reconciled := st.oracle != nil && st.oracle.tape != nil && st.oracle.tape.consumeLBReconciled(t.makeNodeOracleLBKey(st.oracle, node, rc.nodePath))
		if reconciled || migrated || rc.parentMigrated || (hadPrevFn != (elem.build != nil)) {
			lb.needsBuild = true
			st.lbReconciled = append(st.lbReconciled, node.id)
			t.markDirty(node, dirtyPostLayout)
		}
	}
	t.syncNodeStyle(node, elem.style, elem.paint)
	node.dirty &^= dirtyReconcile | subDirtyReconcile
	return node
}

func (p *framePipeline) syncLayoutBuilderStyleCtx(n *RenderNode, childCtx inheritedStyleCtx) {
	lb := n.layoutBuilderCold()
	if lb == nil {
		return
	}
	wasReady := lb.hasChildStyleCtx
	wasHidden := wasReady && lb.childStyleCtx.hidden
	lb.childStyleCtx = childCtx
	lb.hasChildStyleCtx = true
	if (!wasReady && !lb.hasBuilt) || (wasHidden && !childCtx.hidden) {
		lb.needsBuild = true
		p.tree.markDirty(n, dirtyPostLayout)
	}
}

func isNilDeadOrOverlayHost(n *RenderNode) bool {
	return n == nil || n.flags&flagDead != 0 || n.isOverlayHost()
}

func lbHasPath1LogicalWork(t *treeStore, n *RenderNode, lb *layoutBuilderCold) bool {
	subNeeds := nodeBuildSubNeedsRunSafe(n, t.app)
	if lb.lastFrameBlocked != lbDiagNone {
		return subNeeds || lb.needsBuild || lb.pendingParentMigrated
	}
	return n.dirty&dirtyPostLayout != 0 || lb.needsBuild || !lb.hasBuilt || lb.pendingParentMigrated || subNeeds
}

func resolvePostLayoutLogicalWork(t *treeStore, n *RenderNode, allowPath1 bool) bool {
	if isNilDeadOrOverlayHost(n) {
		return false
	}
	effectiveAllow := allowPath1 && n.flags&(flagStyleHidden|flagCollapsed) == 0 && !isPausedFallbackBoundary(n)
	if n.isLayoutBuilder() {
		lb := n.layoutBuilderCold()
		if lb == nil || (lb.buildFn == nil && len(n.children) > 0) {
			return true
		}
		if effectiveAllow && lbHasPath1LogicalWork(t, n, lb) {
			return true
		}
		if lb.subReconcileDirty {
			if resolveLBSubReconcileDirty(t, n) {
				return true
			}
			lb.subReconcileDirty = false
		}
	}
	if n.dirty&subDirtyPostLayout == 0 {
		return false
	}
	for _, ch := range n.children {
		if isNilDeadOrOverlayHost(ch) {
			continue
		}
		if ch.dirty&(dirtyPostLayout|subDirtyPostLayout) != 0 && resolvePostLayoutLogicalWork(t, ch, effectiveAllow) {
			return true
		}
	}
	n.dirty &^= subDirtyPostLayout
	return false
}

func resolveLBSubReconcileDirty(t *treeStore, n *RenderNode) bool {
	for _, ch := range n.children {
		if isNilDeadOrOverlayHost(ch) {
			continue
		}
		if ch.dirty&(dirtyReconcile|subDirtyReconcile) != 0 && resolveCheckOnlyDirtySubtree(t, ch) {
			return true
		}
	}
	return false
}

func (st *presentRestartState) setLBBlocked(id NodeID, rec lbBlockedRecord) {
	if st == nil || !id.Valid() {
		return
	}
	if st.lbBlocked == nil {
		st.lbBlocked = make(map[NodeID]lbBlockedRecord)
	}
	st.lbBlocked[id] = rec
}

func (st *presentRestartState) getLBBlocked(id NodeID) (lbBlockedRecord, bool) {
	if st == nil || st.lbBlocked == nil {
		return lbBlockedRecord{}, false
	}
	rec, ok := st.lbBlocked[id]
	return rec, ok
}

func (st *presentRestartState) clearLBBlocked(id NodeID) {
	if st == nil || st.lbBlocked == nil {
		return
	}
	delete(st.lbBlocked, id)
}

func (st *presentRestartState) markLBReconciled(ids []NodeID) {
	if st == nil || len(ids) == 0 {
		return
	}
	if st.lbReconciled == nil {
		st.lbReconciled = make(map[NodeID]struct{}, len(ids))
	}
	for _, id := range ids {
		if id.Valid() {
			st.lbReconciled[id] = struct{}{}
		}
	}
}

func (st *presentRestartState) hasLBReconciled(id NodeID) bool {
	if st == nil || st.lbReconciled == nil {
		return false
	}
	_, ok := st.lbReconciled[id]
	return ok
}

func (st *presentRestartState) lbScopeIterCount(scopeID NodeID) uint8 {
	if st == nil || st.lbScopeIters == nil {
		return 0
	}
	return st.lbScopeIters[scopeID]
}

func (st *presentRestartState) incLBScopeIter(scopeID NodeID) {
	if st == nil {
		return
	}
	if st.lbScopeIters == nil {
		st.lbScopeIters = make(map[NodeID]uint8)
	}
	st.lbScopeIters[scopeID]++
}

func (st *presentRestartState) lbNodeRoundCount(id NodeID) uint8 {
	if st == nil || st.lbNodeRounds == nil {
		return 0
	}
	return st.lbNodeRounds[id]
}

func (st *presentRestartState) incLBNodeRound(id NodeID) {
	if st == nil {
		return
	}
	if st.lbNodeRounds == nil {
		st.lbNodeRounds = make(map[NodeID]uint8)
	}
	st.lbNodeRounds[id]++
}

func (st *presentRestartState) purgeLBSubtreeState(roots []*RenderNode, excludeID NodeID) {
	if st == nil || (len(st.lbBlocked) == 0 && len(st.lbReconciled) == 0) {
		return
	}
	walkLiveSubtreeExcluding(roots, excludeID, func(n *RenderNode) {
		delete(st.lbBlocked, n.id)
		delete(st.lbReconciled, n.id)
	})
}

func (p *framePipeline) reportLBDiagnostic(err error) {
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

func (p *framePipeline) reportLBNodeDiagnostic(lb *layoutBuilderCold, code lbDiagKind, err error) {
	if p.verifyOnly || lb == nil || lb.lastDiagCode == code {
		return
	}
	lb.lastDiagCode = code
	p.reportLBDiagnostic(err)
}

func (p *framePipeline) reportLBScopeLimitDiagnostic(scope lbScopeSpec) {
	if p.verifyOnly || scope.limitEpoch == nil {
		return
	}
	prev := *scope.limitEpoch
	*scope.limitEpoch = p.frameEpoch
	if prev == 0 || prev+1 < p.frameEpoch {
		p.reportLBDiagnostic(errLayoutBuilderIterationLimit)
	}
}

func isNestedFailedFallbackBoundary(n *RenderNode, scope lbScopeSpec) bool {
	return scope.kind == lbScopeFallback && n != scope.root && isFailedErrorBoundary(n)
}

func (p *framePipeline) projectBlockedLBNode(n *RenderNode, scope lbScopeSpec, tx *presentRestartState) {
	if n == nil || n.flags&flagDead != 0 {
		return
	}
	if n != scope.root && n.isOverlayHost() {
		return
	}
	if isNestedFailedFallbackBoundary(n, scope) {
		return
	}
	if n.flags&(flagStyleHidden|flagCollapsed) != 0 || isPausedFallbackBoundary(n) {
		return
	}
	if n.isLayoutBuilder() {
		if lb := n.layoutBuilderCold(); lb != nil {
			if rec, blocked := tx.getLBBlocked(n.id); blocked {
				lb.lastFrameBlocked = rec.code
				lb.blockedConstraints = rec.constraints
				delete(tx.lbBlocked, n.id)
			} else {
				if lb.lastFrameBlocked != lbDiagNone {
					lb.lastFrameBlocked = lbDiagNone
					lb.blockedConstraints = BoxConstraints{}
				}
				if !p.verifyOnly {
					lb.lastDiagCode = lbDiagNone
				}
			}
		}
	}
	for _, ch := range n.children {
		p.projectBlockedLBNode(ch, scope, tx)
	}
}

func (p *framePipeline) projectBlockedLBStateInScope(scope lbScopeSpec, tx *presentRestartState) {
	if tx == nil || p.tree == nil || scope.root == nil {
		return
	}
	switch scope.kind {
	case lbScopeOverlay:
		for _, ch := range overlayContentChildren(scope.root) {
			p.projectBlockedLBNode(ch, scope, tx)
		}
	case lbScopeFallback:
		for _, ch := range scope.root.children {
			p.projectBlockedLBNode(ch, scope, tx)
		}
	default:
		p.projectBlockedLBNode(scope.root, scope, tx)
	}
}

func (p *framePipeline) resetFallbackPausedInScope() {
	if len(p.syncedPausedBoundaries) == 0 {
		return
	}
	boundaries := p.syncedPausedBoundaries
	p.syncedPausedBoundaries = p.syncedPausedBoundaries[:0]
	for _, bn := range boundaries {
		p.tryUnpauseFallbackBoundary(bn)
	}
}

func (p *framePipeline) tryUnpauseFallbackBoundary(bn *RenderNode) {
	if !isPausedFallbackBoundary(bn) || bn.flags&(flagDead|flagStyleHidden) != 0 {
		return
	}
	vis := firstLayoutVisualChild(bn)
	if vis == nil || vis.layoutID == invalidLayoutID || p.tree.layout.Collapsed(vis.layoutID) {
		return
	}
	l := p.tree.layout.Layout(vis.layoutID)
	if l.Size.Width <= 0 || l.Size.Height <= 0 {
		return
	}
	bn.boundaryCold().fallbackLayoutPaused = false
}

func enclosingDeferredReconcileHostNode(n *RenderNode) *RenderNode {
	for cur := n; cur != nil; cur = cur.parentPtr {
		if cur.isOverlayHost() || cur.isLayoutBuilder() {
			return cur
		}
	}
	return nil
}

func (t *treeStore) oracleLBHostKey(oracle *frameOracleRun, n *RenderNode) (NodeID, string) {
	host := enclosingDeferredReconcileHostNode(n.parentPtr)
	if host == nil {
		return 0, ""
	}
	if t != nil && t.arena.isVerifyArena {
		if mainID, ok := t.verifyRefToMain[host.id]; ok {
			return mainID, ""
		}
		return ^NodeID(0), canonicalPathOfNode(host)
	}
	if oracle != nil && oracle.preFrameMainToRef[host.id].Valid() {
		return host.id, ""
	}
	return ^NodeID(0), canonicalPathOfNode(host)
}

func (t *treeStore) makeNodeOracleLBKey(oracle *frameOracleRun, n *RenderNode, knownPath string) oracleLBKey {
	gk := n.globalKey()
	hostID, hostPath := t.oracleLBHostKey(oracle, n)
	if gk.Valid() {
		if hostPath != "" {
			return oracleLBKey{hostID: hostID, gk: gk, path: hostPath}
		}
		return makeOracleLBKey(hostID, gk, "")
	}
	path := knownPath
	if path == "" {
		path = canonicalPathOfNode(n)
	}
	return makeOracleLBKey(hostID, gk, path)
}

func (p *framePipeline) lbSubNeedsRun(n *RenderNode) bool {
	if p.oracle == nil || p.oracle.tape == nil {
		return nodeBuildSubNeedsRunSafe(n, p.tree.app)
	}
	key := p.tree.makeNodeOracleLBKey(p.oracle, n, "")
	if p.verifyOnly {
		return p.oracle.tape.consumeLBSubNeedsRun(key)
	}
	needs := nodeBuildSubNeedsRunSafe(n, p.tree.app)
	p.oracle.tape.recordLBSubNeedsRun(key, needs)
	if needs {
		p.oracle.tape.recordLBVerifyPending(key)
	}
	return needs
}

func (p *framePipeline) lbHasSubReconcileDirty(n *RenderNode, lb *layoutBuilderCold, checkBlockedUnfreeze bool) bool {
	if lb == nil {
		return false
	}
	if p.oracle == nil || p.oracle.tape == nil {
		return lb.subReconcileDirty
	}
	key := p.tree.makeNodeOracleLBKey(p.oracle, n, "")
	if p.verifyOnly {
		dirty := p.oracle.tape.consumeLBSubReconcile(key)
		if checkBlockedUnfreeze {
			unfrozen := p.oracle.tape.consumeUnfrozenBlockedLBBit(key, lbUnfreezeSubReconcile)
			dirty = dirty || unfrozen
		}
		return dirty
	}
	dirty := lb.subReconcileDirty
	p.oracle.tape.recordLBSubReconcile(key, dirty)
	if checkBlockedUnfreeze && dirty {
		p.oracle.tape.recordUnfrozenBlockedLBBit(key, lbUnfreezeSubReconcile)
	}
	return dirty
}

func (p *framePipeline) lbNeedsPath1(n *RenderNode, lb *layoutBuilderCold, nextC BoxConstraints, depth int, tx *presentRestartState) bool {
	if lb == nil {
		return false
	}
	subNeeds := p.lbSubNeedsRun(n)
	if rec, blockedThisFrame := tx.getLBBlocked(n.id); blockedThisFrame {
		if rec.inheritedFreeze {
			subRec := p.lbHasSubReconcileDirty(n, lb, true)
			unfreeze := subNeeds || subRec || lb.pendingParentMigrated ||
				(rec.code == lbDiagMaxDepth && depth <= maxLayoutBuilderNestingDepth) ||
				nextC != rec.constraints || tx.hasLBReconciled(n.id) || lb.needsBuild
			if !unfreeze {
				return false
			}
			tx.clearLBBlocked(n.id)
			return true
		}
		if nextC == rec.constraints && !subNeeds && !lb.pendingParentMigrated && n.dirty&dirtyPostLayout == 0 {
			return false
		}
		tx.clearLBBlocked(n.id)
	} else if lb.lastFrameBlocked != lbDiagNone && tx.lbNodeRoundCount(n.id) == 0 {
		subRec := p.lbHasSubReconcileDirty(n, lb, true)
		unfreeze := subNeeds || subRec || lb.pendingParentMigrated ||
			(lb.lastFrameBlocked == lbDiagMaxDepth && depth <= maxLayoutBuilderNestingDepth) ||
			nextC != lb.blockedConstraints || tx.hasLBReconciled(n.id) || lb.needsBuild
		if !unfreeze {
			tx.setLBBlocked(n.id, lbBlockedRecord{
				code:            lb.lastFrameBlocked,
				constraints:     lb.blockedConstraints,
				inheritedFreeze: true,
			})
			return false
		}
		return true
	}
	return n.dirty&dirtyPostLayout != 0 || lb.needsBuild || lb.pendingParentMigrated || subNeeds || !lb.hasBuilt || lb.lastConstraints != nextC
}

func (t *treeStore) retainedLBHasPendingRebuild(oracle *frameOracleRun, lbNode *RenderNode) bool {
	if lb := lbNode.layoutBuilderCold(); lb != nil && (lb.needsBuild || lbNode.dirty&dirtyPostLayout != 0) {
		return true
	}
	if oracle != nil && oracle.tape != nil {
		key := t.makeNodeOracleLBKey(oracle, lbNode, "")
		if t.arena.isVerifyArena {
			return oracle.tape.isLBVerifyPending(key)
		}
		pending := nodeBuildSubNeedsRunSafe(lbNode, t.app)
		if pending {
			oracle.tape.recordLBVerifyPending(key)
		}
		return pending
	}
	return nodeBuildSubNeedsRunSafe(lbNode, t.app)
}

func (t *treeStore) verifyRetainedChildLBs(st *phase1State) {
	if st == nil || len(st.retainedChildLBs) == 0 {
		return
	}
	for _, lbNode := range st.retainedChildLBs {
		if lbNode == nil || lbNode.flags&flagDead != 0 || len(lbNode.children) == 0 {
			continue
		}
		if t.retainedLBHasPendingRebuild(st.oracle, lbNode) {
			continue
		}
		t.verifyRetainedLBDescendants(st, lbNode.children)
	}
}

func (t *treeStore) verifyRetainedLBNode(st *phase1State, n *RenderNode) {
	if isNilDeadOrOverlayHost(n) {
		return
	}
	if st.retainedDescendantIDs == nil {
		st.retainedDescendantIDs = make(map[NodeID]struct{})
	}
	st.retainedDescendantIDs[n.id] = struct{}{}
	if gk := n.globalKey(); gk.Valid() {
		if prev, dup := st.seenGlobalKeys[gk]; dup && prev != n.id {
			panic(errDuplicateGlobalKey)
		}
		st.seenGlobalKeys[gk] = n.id
	}
	if r := nodeRef(n); r != nil {
		st.checkRefAvailable(r, n.id)
		st.recordSeenRef(r, n.id)
	}
	if os := nodeOverflowState(n); os != nil {
		checkOwnerMatch(os.ownerApp, t.app, "OverflowRow")
		if prev, dup := st.seenOverflowStates[os]; (dup && prev != n.id) || t.overflowStateOwnerConflict(os) {
			panic(errDuplicateOverflowState)
		}
		st.recordSeenOverflowState(os, n.id)
	}
	if ts := nodeTextFieldState(n); ts != nil {
		if prev, dup := st.seenTextStates[ts]; (dup && prev != n.id) || t.textFieldStateOwnerConflict(ts) {
			panic(errDupTextFieldState)
		}
		st.recordSeenTextState(ts, n.id)
	}
	if c := nodeScrollController(n); c != nil {
		if prev, dup := st.seenScrollControllers[c]; (dup && prev != n.id) || t.scrollControllerOwnerConflict(c) {
			panic(errDuplicateScrollController)
		}
		st.recordSeenScrollController(c, n.id)
	}
	if n.isLayoutBuilder() && len(n.children) > 0 && t.retainedLBHasPendingRebuild(st.oracle, n) {
		return
	}
	for _, ch := range n.children {
		t.verifyRetainedLBNode(st, ch)
	}
}

func (t *treeStore) verifyRetainedLBDescendants(st *phase1State, roots []*RenderNode) {
	for _, r := range roots {
		t.verifyRetainedLBNode(st, r)
	}
}

func isLocalOwnershipLive(st *phase1State, id NodeID) bool {
	if _, active := st.activeNodes[id]; active {
		return true
	}
	_, retained := st.retainedDescendantIDs[id]
	return retained
}

func (p *framePipeline) purgeEvictedOwnership(localSt *phase1State, hostNode *RenderNode, roots []*RenderNode, s *lbFrameScratch, ovS *overlayScratch, tx *presentRestartState) {
	if len(roots) == 0 {
		return
	}
	walkLiveSubtreeExcluding(roots, hostNode.id, func(n *RenderNode) {
		if isLocalOwnershipLive(localSt, n.id) {
			return
		}
		if s != nil {
			s.purgeNode(n)
		}
		if ovS != nil {
			p.purgeSingleNodeFromOverlayMaps(n, ovS)
		}
		if tx != nil {
			delete(tx.lbBlocked, n.id)
			delete(tx.lbReconciled, n.id)
		}
	})
}

func (p *framePipeline) purgeSingleNodeFromOverlayMaps(n *RenderNode, s *overlayScratch) {
	if n == nil || s == nil {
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
}

func (p *framePipeline) commitVerifiedOwnership(
	localSt *phase1State,
	hostNode *RenderNode,
	oldChildren []*RenderNode,
	s *lbFrameScratch,
	ovS *overlayScratch,
	tx *presentRestartState,
) {
	t := p.tree
	p.purgeEvictedOwnership(localSt, hostNode, oldChildren, s, ovS, tx)
	p.purgeEvictedOwnership(localSt, hostNode, localSt.detachedRoots, s, ovS, tx)
	t.finalizeDetached(localSt)
	t.commitStagedGlobalKeys(localSt)
	tx.importPhase1FaultTracking(localSt)
	if !p.verifyOnly {
		p.appendLifecycleFromPhase1(localSt)
	} else if len(localSt.pendingUnmount) > 0 {
		p.stageUnmountNodes(localSt.pendingUnmount)
		localSt.pendingUnmount = localSt.pendingUnmount[:0]
	}
	p.writeBackVerifiedGlobalKeys(localSt, s, ovS, tx)
	p.writeBackVerifiedHandles(localSt, s, ovS)
}

func (p *framePipeline) writeBackVerifiedGlobalKeys(localSt *phase1State, s *lbFrameScratch, ovS *overlayScratch, tx *presentRestartState) {
	for gk, id := range localSt.seenGlobalKeys {
		if id == 0 {
			p.recordOverlayTombstone(gk, ovS, tx)
			if s != nil {
				s.setExtGK(gk, 0)
			}
			continue
		}
		n := p.tree.arena.resolve(id)
		if !isLocalOwnershipLive(localSt, id) || n == nil || n.flags&flagDead != 0 {
			continue
		}
		if s != nil {
			s.setExtGK(gk, id)
		}
		if ovS != nil {
			ovS.frameGKs[gk] = id
		}
	}
}

func (s *lbFrameScratch) setExtGK(gk GlobalKey, id NodeID) {
	if s.extGKs == nil {
		s.extGKs = make(map[GlobalKey]NodeID)
	}
	s.extGKs[gk] = id
}

func (p *framePipeline) writeBackVerifiedHandles(localSt *phase1State, s *lbFrameScratch, ovS *overlayScratch) {
	t := p.tree
	for r, id := range localSt.seenRefs {
		if t.arena.resolve(id) == nil {
			continue
		}
		if s != nil {
			if s.extRefs == nil {
				s.extRefs = make(map[*Ref]NodeID)
			}
			s.extRefs[r] = id
		}
		if ovS != nil {
			ovS.frameRefs[r] = id
			if isLocalOwnershipLive(localSt, id) {
				ovS.ovPendingRefs[r] = id
			}
		}
	}
	for os, id := range localSt.seenOverflowStates {
		if t.arena.resolve(id) == nil {
			continue
		}
		if s != nil {
			if s.extOverflowStates == nil {
				s.extOverflowStates = make(map[*OverflowState]NodeID)
			}
			s.extOverflowStates[os] = id
		}
		if ovS != nil {
			ovS.frameOverflowStates[os] = id
		}
	}
	for ts, id := range localSt.seenTextStates {
		if t.arena.resolve(id) == nil {
			continue
		}
		if s != nil {
			if s.extTextStates == nil {
				s.extTextStates = make(map[*TextFieldState]NodeID)
			}
			s.extTextStates[ts] = id
		}
		if ovS != nil {
			ovS.seenTextStates[ts] = id
		}
	}
	for c, id := range localSt.seenScrollControllers {
		if t.arena.resolve(id) == nil {
			continue
		}
		if s != nil {
			if s.extScrollControllers == nil {
				s.extScrollControllers = make(map[*ScrollController]NodeID)
			}
			s.extScrollControllers[c] = id
		}
		if ovS != nil {
			ovS.frameScrollControllers[c] = id
			if isLocalOwnershipLive(localSt, id) {
				ovS.ovPendingScrollControllers[c] = id
			}
		}
	}
}

type lbScopeKind uint8

const (
	lbScopeMain lbScopeKind = iota
	lbScopeOverlay
	lbScopeFallback
)

type lbScopeSpec struct {
	kind       lbScopeKind
	scopeID    NodeID
	root       *RenderNode
	ovScratch  *overlayScratch
	ovCtx      overlayRunCtx
	seedMode   boundarySeedMode
	limitEpoch *uint64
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

func countAncestorLayoutBuildersInLayer(n *RenderNode) int {
	depth := 0
	for cur := n; cur != nil; cur = cur.parentPtr {
		if cur.isOverlayHost() {
			break
		}
		if cur.isLayoutBuilder() {
			depth++
		}
	}
	return depth
}

func (p *framePipeline) collectScopeLBWave(scope lbScopeSpec, s *lbFrameScratch, tx *presentRestartState) {
	switch scope.kind {
	case lbScopeOverlay:
		for _, ch := range overlayContentChildren(scope.root) {
			p.collectLBWaveNode(ch, 0, true, scope, s, tx)
		}
	case lbScopeFallback:
		baseDepth := countAncestorLayoutBuildersInLayer(scope.root.parentPtr)
		for _, ch := range scope.root.children {
			p.collectLBWaveNode(ch, baseDepth, true, scope, s, tx)
		}
	default:
		p.collectLBWaveNode(scope.root, 0, true, scope, s, tx)
	}
}

func (p *framePipeline) queueLBWaveItem(s *lbFrameScratch, item lbWaveItem) {
	s.wave = append(s.wave, item)
	if s.waveSet == nil {
		s.waveSet = make(map[NodeID]struct{})
	}
	s.waveSet[item.node.id] = struct{}{}
}

func (p *framePipeline) collectLBWaveNode(n *RenderNode, depth int, allowPath1 bool, scope lbScopeSpec, s *lbFrameScratch, tx *presentRestartState) {
	if isNilDeadOrOverlayHost(n) {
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

func (p *framePipeline) tryQueueLBNode(n *RenderNode, nextDepth int, effectiveAllow bool, scope lbScopeSpec, s *lbFrameScratch, tx *presentRestartState) bool {
	lb := n.layoutBuilderCold()
	if lb == nil {
		return false
	}
	var obs layout.ObservedConstraints
	if effectiveAllow && n.layoutID != invalidLayoutID {
		obs = p.tree.layout.ObservedConstraints(n.layoutID)
	}
	if lb.buildFn == nil && len(n.children) > 0 {
		var nextC BoxConstraints
		if obs.Active {
			nextC = boxConstraintsFromObserved(obs)
		}
		p.queueLBWaveItem(s, lbWaveItem{
			node:        n,
			constraints: nextC,
			depth:       nextDepth,
			action:      lbActionNilUnmount,
			allowPath1:  obs.Active,
		})
		return true
	}
	if effectiveAllow && obs.Active {
		nextC := boxConstraintsFromObserved(obs)
		if p.lbNeedsPath1(n, lb, nextC, nextDepth, tx) {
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
	}
	return p.tryQueueLBPath2(n, lb, nextDepth, effectiveAllow, s)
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
		tx.setLBBlocked(n.id, lbBlockedRecord{code: lbDiagMaxDepth, constraints: nextC})
		p.reportLBNodeDiagnostic(lb, lbDiagMaxDepth, errLayoutBuilderMaxDepthExceeded)
		clearBlockedLBStaleTriggers(n, lb)
		return true
	}
	if tx.lbNodeRoundCount(n.id) >= maxLayoutBuilderNodeRounds {
		tx.setLBBlocked(n.id, lbBlockedRecord{code: lbDiagCycle, constraints: nextC})
		p.reportLBNodeDiagnostic(lb, lbDiagCycle, errLayoutBuilderCycle)
		clearBlockedLBStaleTriggers(n, lb)
		return true
	}
	if tx.lbScopeIterCount(scope.scopeID) >= maxLayoutBuilderScopeIters {
		tx.setLBBlocked(n.id, lbBlockedRecord{code: lbDiagScopeLimit, constraints: nextC})
		if p.tree.canTrackAnim() {
			p.tree.anim.setReconcileMoving(n.id, false)
		}
		p.reportLBScopeLimitDiagnostic(scope)
		clearBlockedLBStaleTriggers(n, lb)
		return true
	}
	return false
}

func (p *framePipeline) tryQueueLBPath2(n *RenderNode, lb *layoutBuilderCold, nextDepth int, effectiveAllow bool, s *lbFrameScratch) bool {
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

func recordExtNodeOwnership(s *lbFrameScratch, n *RenderNode) {
	if gk := n.globalKey(); gk.Valid() {
		if s.extGKs == nil {
			s.extGKs = make(map[GlobalKey]NodeID)
		}
		s.extGKs[gk] = n.id
	}
	if r := nodeRef(n); r != nil {
		if s.extRefs == nil {
			s.extRefs = make(map[*Ref]NodeID)
		}
		s.extRefs[r] = n.id
	}
	if os := nodeOverflowState(n); os != nil {
		if s.extOverflowStates == nil {
			s.extOverflowStates = make(map[*OverflowState]NodeID)
		}
		s.extOverflowStates[os] = n.id
	}
	if ts := nodeTextFieldState(n); ts != nil {
		if s.extTextStates == nil {
			s.extTextStates = make(map[*TextFieldState]NodeID)
		}
		s.extTextStates[ts] = n.id
	}
	if c := nodeScrollController(n); c != nil {
		if s.extScrollControllers == nil {
			s.extScrollControllers = make(map[*ScrollController]NodeID)
		}
		s.extScrollControllers[c] = n.id
	}
}

func (p *framePipeline) seedExtFromOverlayScratch(s *lbFrameScratch, ovS *overlayScratch) {
	if len(ovS.frameGKs) > 0 {
		if s.extGKs == nil {
			s.extGKs = make(map[GlobalKey]NodeID, len(ovS.frameGKs))
		}
		maps.Copy(s.extGKs, ovS.frameGKs)
	}
	for r, id := range ovS.frameRefs {
		if p.tree.arena.resolve(id) != nil {
			if s.extRefs == nil {
				s.extRefs = make(map[*Ref]NodeID, len(ovS.frameRefs))
			}
			s.extRefs[r] = id
		}
	}
	for os, id := range ovS.frameOverflowStates {
		if p.tree.arena.resolve(id) != nil {
			if s.extOverflowStates == nil {
				s.extOverflowStates = make(map[*OverflowState]NodeID, len(ovS.frameOverflowStates))
			}
			s.extOverflowStates[os] = id
		}
	}
	for ts, id := range ovS.seenTextStates {
		if p.tree.arena.resolve(id) != nil {
			if s.extTextStates == nil {
				s.extTextStates = make(map[*TextFieldState]NodeID, len(ovS.seenTextStates))
			}
			s.extTextStates[ts] = id
		}
	}
	for c, id := range ovS.frameScrollControllers {
		if p.tree.arena.resolve(id) != nil {
			if s.extScrollControllers == nil {
				s.extScrollControllers = make(map[*ScrollController]NodeID, len(ovS.frameScrollControllers))
			}
			s.extScrollControllers[c] = id
		}
	}
}

func (p *framePipeline) collectExternalScopeOwnership(scope lbScopeSpec, s *lbFrameScratch, tx *presentRestartState) {
	if tx != nil {
		for gk := range tx.tombstoneGKs {
			if s.extGKs == nil {
				s.extGKs = make(map[GlobalKey]NodeID)
			}
			s.extGKs[gk] = 0
		}
	}
	if scope.ovScratch != nil {
		p.seedExtFromOverlayScratch(s, scope.ovScratch)
		for _, ch := range overlayContentChildren(scope.root) {
			p.walkExternalOwnership(ch, s, false)
		}
		for _, item := range s.wave {
			s.purgeSubtree(item.node.children, item.node.id)
		}
		return
	}
	includeActiveOverlays := scope.seedMode == seedAllActiveOverlays
	p.walkExternalOwnership(p.tree.rootNode(), s, includeActiveOverlays)
	if !includeActiveOverlays {
		for hostOv := enclosingOverlay(scope.root); hostOv != nil; hostOv = enclosingOverlay(hostOv.parentPtr) {
			for _, ch := range overlayContentChildren(hostOv) {
				p.walkExternalOwnership(ch, s, false)
			}
		}
	}
}

func (p *framePipeline) walkExternalOwnership(n *RenderNode, s *lbFrameScratch, includeActiveOverlays bool) {
	if n == nil || n.flags&flagDead != 0 {
		return
	}
	recordExtNodeOwnership(s, n)
	if n.isOverlayHost() {
		if !includeActiveOverlays {
			return
		}
		if ov := n.overlayCold(); ov == nil || ov.state != overlayActive {
			return
		}
	}
	if _, inWave := s.waveSet[n.id]; inWave {
		return
	}
	for _, ch := range n.children {
		p.walkExternalOwnership(ch, s, includeActiveOverlays)
	}
}

func (p *framePipeline) checkSingleNodeOwnershipConflict(n *RenderNode, s *lbFrameScratch) error {
	if gk := n.globalKey(); gk.Valid() {
		if prev, dup := s.extGKs[gk]; dup && prev != n.id {
			return errDuplicateGlobalKey
		}
		if s.extGKs == nil {
			s.extGKs = make(map[GlobalKey]NodeID)
		}
		s.extGKs[gk] = n.id
	}
	if r := nodeRef(n); r != nil {
		if prev, dup := s.extRefs[r]; (dup && prev != n.id) || p.tree.refOwnerConflict(r) {
			return errDuplicateRef
		}
		if s.extRefs == nil {
			s.extRefs = make(map[*Ref]NodeID)
		}
		s.extRefs[r] = n.id
	}
	if os := nodeOverflowState(n); os != nil {
		checkOwnerMatch(os.ownerApp, p.tree.app, "OverflowRow")
		if prev, dup := s.extOverflowStates[os]; (dup && prev != n.id) || p.tree.overflowStateOwnerConflict(os) {
			return errDuplicateOverflowState
		}
		if s.extOverflowStates == nil {
			s.extOverflowStates = make(map[*OverflowState]NodeID)
		}
		s.extOverflowStates[os] = n.id
	}
	if ts := nodeTextFieldState(n); ts != nil {
		if prev, dup := s.extTextStates[ts]; (dup && prev != n.id) || p.tree.textFieldStateOwnerConflict(ts) {
			return errDupTextFieldState
		}
		if s.extTextStates == nil {
			s.extTextStates = make(map[*TextFieldState]NodeID)
		}
		s.extTextStates[ts] = n.id
	}
	if c := nodeScrollController(n); c != nil {
		if prev, dup := s.extScrollControllers[c]; (dup && prev != n.id) || p.tree.scrollControllerOwnerConflict(c) {
			return errDuplicateScrollController
		}
		if s.extScrollControllers == nil {
			s.extScrollControllers = make(map[*ScrollController]NodeID)
		}
		s.extScrollControllers[c] = n.id
	}
	return nil
}

func (p *framePipeline) findFirstOwnershipConflict(roots []*RenderNode, s *lbFrameScratch) (*RenderNode, error) {
	var badNode *RenderNode
	var badErr error
	var walk func(n *RenderNode)
	walk = func(n *RenderNode) {
		if badErr != nil || n == nil || n.flags&flagDead != 0 {
			return
		}
		if err := p.checkSingleNodeOwnershipConflict(n, s); err != nil {
			badNode = n
			badErr = err
			return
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
	return badNode, badErr
}

func (p *framePipeline) verifyMainDomainLBConflicts(root *RenderNode, tx *presentRestartState) (recovered bool) {
	s := &p.lbScratch
	s.resetWave()
	defer s.resetWave()
	if tx != nil {
		for gk := range tx.tombstoneGKs {
			s.setExtGK(gk, 0)
		}
	}
	badNode, badErr := p.findFirstOwnershipConflict([]*RenderNode{root}, s)
	if badErr == nil {
		return false
	}
	s.resetWave()
	p.routeLBFailureMain(badNode, badErr, tx)
	return true
}

func (p *framePipeline) seedLBPhase1State(localSt *phase1State, s *lbFrameScratch) {
	if len(s.extGKs) > 0 {
		maps.Copy(localSt.seenGlobalKeys, s.extGKs)
	}
	for r, id := range s.extRefs {
		localSt.recordSeenRef(r, id)
	}
	for os, id := range s.extOverflowStates {
		localSt.recordSeenOverflowState(os, id)
	}
	for ts, id := range s.extTextStates {
		localSt.recordSeenTextState(ts, id)
	}
	for c, id := range s.extScrollControllers {
		localSt.recordSeenScrollController(c, id)
	}
}

func (p *framePipeline) resolveLBChildrenStyleSafe(children []*RenderNode, childCtx inheritedStyleCtx, inhMask inheritedDirtyMask) (pep *phaseErrorPanic) {
	defer func() {
		if r := recover(); r != nil {
			if pErr, ok := r.(phaseErrorPanic); ok {
				pep = &pErr
				return
			}
			panic(r)
		}
	}()
	for _, ch := range children {
		p.resolveStyleNode(ch, childCtx, inhMask, false)
	}
	return nil
}

func (p *framePipeline) rollbackLayoutBuilderBuild(localSt *phase1State, lbNode *RenderNode, oldChildren []*RenderNode, scope lbScopeSpec, s *lbFrameScratch, tx *presentRestartState) {
	var inactiveDetached []*RenderNode
	for _, r := range localSt.detachedRoots {
		if r == nil || r == lbNode || r.flags&flagDead != 0 {
			continue
		}
		if _, live := localSt.activeNodes[r.id]; !live {
			inactiveDetached = append(inactiveDetached, r)
		}
	}
	if len(localSt.pendingMount) > 0 {
		clear(localSt.pendingMount)
		localSt.pendingMount = localSt.pendingMount[:0]
	}
	tx.purgeBuiltOverlaysInSubtree(oldChildren)
	tx.purgeBuiltOverlaysInSubtree(inactiveDetached)
	tx.purgeBuiltOverlaysInSubtree(localSt.claimedOrder)
	if s != nil {
		s.purgeSubtree(oldChildren, lbNode.id)
		s.purgeSubtree(inactiveDetached, lbNode.id)
		s.purgeSubtree(localSt.claimedOrder, lbNode.id)
	}
	if scope.ovScratch != nil {
		p.purgeSubtreeFromOverlayMaps(oldChildren, scope.ovScratch)
		p.purgeSubtreeFromOverlayMaps(inactiveDetached, scope.ovScratch)
		for _, u := range localSt.claimedOrder {
			if u != nil && u != lbNode {
				p.purgeSubtreeFromOverlayMaps([]*RenderNode{u}, scope.ovScratch)
			}
		}
	}
	tx.purgeLBSubtreeState(oldChildren, lbNode.id)
	tx.purgeLBSubtreeState(inactiveDetached, lbNode.id)
	tx.purgeLBSubtreeState(localSt.claimedOrder, lbNode.id)
	for gk, id := range localSt.seenGlobalKeys {
		if id == 0 {
			p.recordOverlayTombstone(gk, scope.ovScratch, tx)
		}
	}
	p.recordLBSubtreeTombstones(oldChildren, lbNode.id, scope.ovScratch, s, tx)
	p.recordLBSubtreeTombstones(inactiveDetached, lbNode.id, scope.ovScratch, s, tx)
	p.recordLBSubtreeTombstones(localSt.claimedOrder, lbNode.id, scope.ovScratch, s, tx)

	clear(localSt.stagedGKUpserts)
	clear(localSt.stagedGKDeletes)
	localSt.stagedGKLog = localSt.stagedGKLog[:0]

	for _, u := range slices.Backward(localSt.claimedOrder) {
		if u == nil || u == lbNode {
			continue
		}
		p.stageSubtreeUnmount([]*RenderNode{u})
	}
	if len(inactiveDetached) > 0 {
		p.stageSubtreeUnmount(inactiveDetached)
	}
	if len(localSt.pendingUnmount) > 0 {
		p.stageUnmountNodes(localSt.pendingUnmount)
		localSt.pendingUnmount = localSt.pendingUnmount[:0]
	}
	if len(oldChildren) > 0 {
		p.stageSubtreeUnmount(oldChildren)
	}
	lbNode.children = nil
	clearSubDirtyStyleUpward(lbNode)
	if p.tree.canTrackAnim() {
		p.tree.anim.setReconcileMoving(lbNode.id, false)
	}
	tx.markNeedLiveRefCommit()
	tx.markNeedLiveScrollCtrlCommit()
}

func (p *framePipeline) recordLBSubtreeTombstones(roots []*RenderNode, excludeID NodeID, ovS *overlayScratch, s *lbFrameScratch, tx *presentRestartState) {
	if (tx == nil && ovS == nil) || len(roots) == 0 {
		return
	}
	walkLiveSubtreeExcluding(roots, excludeID, func(n *RenderNode) {
		if gk := n.globalKey(); gk.Valid() {
			if s != nil {
				if owner := s.extGKs[gk]; owner.Valid() && owner != n.id {
					return
				}
			}
			p.recordOverlayTombstone(gk, ovS, tx)
		}
	})
}

func (p *framePipeline) routeLBFailureMain(lbNode *RenderNode, err error, tx *presentRestartState) {
	curNode := lbNode.parentPtr
	curErr := err
	baseTheme := p.tree.app.Theme()
	baseDir := p.tree.effectiveLayoutDir()
	if tx != nil && tx.baseTheme != nil {
		baseTheme = tx.baseTheme
		baseDir = tx.baseDir
	}
	for {
		bn, routedErr := p.findEnclosingBoundary(curNode, nil, curErr)
		if bn == nil {
			panic(routedErr)
		}
		if p.frameRecoveryRounds >= maxErrorRecoveryRounds {
			panic(p.collectFailedAncestors(bn.parentPtr, nil, routedErr))
		}
		p.frameRecoveryRounds++
		if fbErr := p.recoverBoundaryTx(bn, routedErr, baseTheme, baseDir, seedMainOnly, nil, tx, faultModalCaptureCtx{}); fbErr != nil {
			curNode = bn.parentPtr
			curErr = fbErr
			continue
		}
		if styleErr := p.runStylePhaseScoped(p.tree.rootNode(), nil, baseTheme, baseDir, false, seedMainOnly, tx); styleErr != nil {
			panic(styleErr)
		}
		return
	}
}

func (p *framePipeline) routeLBFailure(lbNode *RenderNode, err error, scope lbScopeSpec, tx *presentRestartState) (recoveredRetry, needMainRestart bool, fatalErr error) {
	switch scope.kind {
	case lbScopeOverlay:
		return p.routeLBFailureOverlay(lbNode, err, scope, tx)
	case lbScopeFallback:
		return p.routeLBFailureFallback(lbNode, err, scope, tx)
	default:
		p.routeLBFailureMain(lbNode, err, tx)
		return true, false, nil
	}
}

func (p *framePipeline) routeLBFailureOverlay(lbNode *RenderNode, err error, scope lbScopeSpec, tx *presentRestartState) (recoveredRetry, needMainRestart bool, fatalErr error) {
	ovNode := scope.root
	ctx := scope.ovCtx
	curNode := lbNode.parentPtr
	curErr := err
	capCtx := faultModalCaptureCtx{scratch: scope.ovScratch, failingOverlay: ovNode}
	for {
		bn, routedErr := p.findEnclosingBoundary(curNode, nil, curErr)
		if bn == nil {
			panic(routedErr)
		}
		if p.frameRecoveryRounds >= maxErrorRecoveryRounds {
			panic(p.collectFailedAncestors(bn.parentPtr, nil, routedErr))
		}
		p.frameRecoveryRounds++
		if fbErr := p.recoverBoundaryTx(bn, routedErr, ctx.baseTheme, ctx.baseDir, seedMainOnly, scope.ovScratch, tx, capCtx); fbErr != nil {
			capCtx = faultModalCaptureCtx{scratch: scope.ovScratch}
			curNode = bn.parentPtr
			curErr = fbErr
			continue
		}
		if enclosingOverlay(bn) != ovNode {
			return false, true, nil
		}
		styleCtx := overlayInheritedCtxWithFallback(ovNode.overlayCold(), ctx.baseTheme, ctx.baseDir)
		_, needRestart, styleErr := p.runOverlayStylePhase(ovNode, styleCtx, scope.ovScratch, tx, false)
		if styleErr != nil {
			panic(styleErr)
		}
		if needRestart {
			return false, true, nil
		}
		return true, false, nil
	}
}

func (p *framePipeline) routeLBFailureFallback(lbNode *RenderNode, err error, scope lbScopeSpec, tx *presentRestartState) (recoveredRetry, needMainRestart bool, fatalErr error) {
	bn := scope.root
	curNode := lbNode.parentPtr
	curErr := err
	baseTheme := p.tree.app.Theme()
	baseDir := p.tree.effectiveLayoutDir()
	if tx != nil && tx.baseTheme != nil {
		baseTheme = tx.baseTheme
		baseDir = tx.baseDir
	}
	for {
		innerBN, routedErr := p.findEnclosingBoundary(curNode, bn, curErr)
		if innerBN == nil {
			return false, false, wrapBoundaryDoubleError(bn.boundaryCold().err, routedErr)
		}
		if p.frameRecoveryRounds >= maxErrorRecoveryRounds {
			return false, false, p.collectFailedAncestors(innerBN.parentPtr, bn, routedErr)
		}
		p.frameRecoveryRounds++
		if fbErr := p.recoverBoundaryTx(innerBN, routedErr, baseTheme, baseDir, scope.seedMode, nil, tx, faultModalCaptureCtx{}); fbErr != nil {
			curNode = innerBN.parentPtr
			curErr = fbErr
			continue
		}
		if ov := enclosingOverlay(bn); ov != nil {
			if styleErr := p.runOverlayStylePhaseScoped(ov, bn, overlayInheritedCtx(ov.overlayCold(), p.tree), scope.seedMode, tx, false); styleErr != nil {
				return false, false, styleErr
			}
		} else if styleErr := p.runStylePhaseScoped(p.tree.rootNode(), bn, baseTheme, baseDir, false, scope.seedMode, tx); styleErr != nil {
			return false, false, styleErr
		}
		return true, false, nil
	}
}

func (p *framePipeline) buildSingleScopeLB(item lbWaveItem, scope lbScopeSpec, s *lbFrameScratch, tx *presentRestartState) (builtOK, recoveredRetry, needMainRestart bool, fatalErr error) {
	lbNode := item.node
	lb := lbNode.layoutBuilderCold()
	t := p.tree
	if !p.verifyOnly && p.win != nil {
		p.win.input.ensurePreFrameSnapshots(t, p.now, true)
		p.win.ensurePreFrameFocusSnapshot(t)
	}
	oldChildren := slices.Clone(lbNode.children)
	localSt := newPhase1State(t)
	localSt.deferGlobalKeyCommits = true
	baseTheme := t.app.Theme()
	baseDir := t.effectiveLayoutDir()
	if scope.ovCtx.baseTheme != nil {
		baseTheme = scope.ovCtx.baseTheme
		baseDir = scope.ovCtx.baseDir
	} else if tx != nil && tx.baseTheme != nil {
		baseTheme = tx.baseTheme
		baseDir = tx.baseDir
	}
	baseCx := t.baseCx()
	baseCx.now = p.now
	baseCx.theme = baseTheme
	baseCx.layoutDir = baseDir
	localSt.baseCx = baseCx
	localSt.oracle = p.oracle
	localSt.cascadeDepth = p.frameRecoveryRounds
	if p.shouldTrackPhase() {
		localSt.onBoundaryError = p.enqueueBoundaryError
	}
	p.seedLBPhase1State(localSt, s)

	sub := lbNode.cold.buildSub
	rec := sub.beginRecord()
	subCommitted := false
	defer func() {
		if !subCommitted {
			sub.abortRecord()
		}
	}()
	var caught any
	var lbPath string
	if localSt.oracle != nil {
		lbPath = canonicalPathOfNode(lbNode)
	}
	parentMigrated := lb.pendingParentMigrated
	runBuild := func() {
		defer func() {
			if r := recover(); r != nil {
				caught = r
			}
		}()
		bodyCx := t.buildNodeCx(lbNode, baseCx)
		bodyCx.scope = nil
		bodyCx.readTarget = rec
		var el Element
		if lb.buildFn != nil {
			el = lb.buildFn(bodyCx, item.constraints)
		}
		t.replaceSingleChild(localSt, lbNode, bodyCx, el, parentMigrated, lbPath)
		t.verifyRetainedChildLBs(localSt)
	}
	if t.app != nil && !t.app.isVerifyReadOnly() {
		t.app.withPhase(phaseBuild, runBuild)
	} else {
		runBuild()
	}
	if caught != nil {
		if isUncatchablePanic(caught) {
			panic(caught)
		}
		p.rollbackLayoutBuilderBuild(localSt, lbNode, oldChildren, scope, s, tx)
		recRetry, restart, fErr := p.routeLBFailure(lbNode, recoveredToError(caught), scope, tx)
		return false, recRetry, restart, fErr
	}

	childStyleCtx := lb.childStyleCtx
	if !lb.hasChildStyleCtx {
		childStyleCtx = baseInheritedStyleCtx(baseTheme, baseDir)
	}
	var inhMask inheritedDirtyMask
	if parentMigrated {
		inhMask = inhAll
	}
	pendingInner, styleErr := p.resolveLBChildrenStylePreCommit(lbNode, childStyleCtx, inhMask)
	if styleErr != nil {
		p.rollbackLayoutBuilderBuild(localSt, lbNode, oldChildren, scope, s, tx)
		recRetry, restart, fErr := p.routeLBFailure(lbNode, styleErr, scope, tx)
		return false, recRetry, restart, fErr
	}
	sub.commitRecord()
	subCommitted = true
	if p.verifyOnly && p.oracle != nil && p.oracle.tape != nil {
		p.oracle.tape.clearLBVerifyPending(t.makeNodeOracleLBKey(p.oracle, lbNode, ""))
	}
	if t.canTrackAnim() {
		t.anim.setReconcileMoving(lbNode.id, rec.stillMoving)
	}

	p.commitVerifiedOwnership(localSt, lbNode, oldChildren, s, scope.ovScratch, tx)

	lb.lastConstraints = item.constraints
	lb.hasBuilt = true
	lb.needsBuild = false
	lb.subReconcileDirty = false
	lb.pendingParentMigrated = false
	tx.clearLBBlocked(lbNode.id)
	tx.markNeedLiveRefCommit()
	tx.markNeedLiveScrollCtrlCommit()
	if scope.kind == lbScopeMain {
		tx.mainPostLayoutChanged = true
	}
	t.ids.dirty = true
	t.markDirty(lbNode, dirtyLayout|dirtyPaint|dirtySemantics|dirtySummary)
	lbNode.dirty &^= dirtyPostLayout | dirtyReconcile | subDirtyReconcile
	if len(pendingInner) > 0 {
		if postErr := p.resolveLBChildrenPostCommitRecovery(lbNode, childStyleCtx, baseTheme, baseDir, scope, s, tx, pendingInner); postErr != nil {
			recRetry, restart, fErr := p.routeLBFailure(lbNode, postErr, scope, tx)
			return false, recRetry, restart, fErr
		}
	}
	clearSubDirtyStyleUpward(lbNode)
	return true, false, false, nil
}

func (p *framePipeline) buildPath2ScopeLB(item lbWaveItem, scope lbScopeSpec, s *lbFrameScratch, tx *presentRestartState) (mutatedLayout, recoveredRetry, needMainRestart bool, fatalErr error) {
	lbNode := item.node
	lb := lbNode.layoutBuilderCold()
	t := p.tree
	if !p.verifyOnly && p.win != nil {
		p.win.input.ensurePreFrameSnapshots(t, p.now, true)
		p.win.ensurePreFrameFocusSnapshot(t)
	}
	oldChildren := slices.Clone(lbNode.children)
	localSt := newPhase1State(t)
	localSt.deferGlobalKeyCommits = true
	baseTheme, baseDir := p.lbScopeBaseThemeDir(scope, tx)
	baseCx := t.baseCx()
	baseCx.now = p.now
	baseCx.theme = baseTheme
	baseCx.layoutDir = baseDir
	localSt.baseCx = baseCx
	localSt.oracle = p.oracle
	localSt.cascadeDepth = p.frameRecoveryRounds
	if p.shouldTrackPhase() {
		localSt.onBoundaryError = p.enqueueBoundaryError
	}
	p.seedLBPhase1State(localSt, s)

	var caught any
	var lbPath string
	if localSt.oracle != nil {
		lbPath = canonicalPathOfNode(lbNode)
	}
	runPath2 := func() {
		defer func() {
			if r := recover(); r != nil {
				caught = r
			}
		}()
		bodyCx := t.buildNodeCx(lbNode, baseCx)
		bodyCx.scope = nil
		bodyCx.readTarget = nil
		t.reconcileExistingSubtree(localSt, lbNode, bodyCx, lbPath)
		t.verifyRetainedChildLBs(localSt)
	}
	if t.app != nil && !t.app.isVerifyReadOnly() {
		t.app.withPhase(phaseBuild, runPath2)
	} else {
		runPath2()
	}
	if caught != nil {
		if isUncatchablePanic(caught) {
			panic(caught)
		}
		p.rollbackLayoutBuilderBuild(localSt, lbNode, oldChildren, scope, s, tx)
		recRetry, restart, fErr := p.routeLBFailure(lbNode, recoveredToError(caught), scope, tx)
		return false, recRetry, restart, fErr
	}

	childStyleCtx := lb.childStyleCtx
	if !lb.hasChildStyleCtx {
		childStyleCtx = baseInheritedStyleCtx(baseTheme, baseDir)
	}
	pendingInner, styleErr := p.resolveLBChildrenStylePreCommit(lbNode, childStyleCtx, 0)
	if styleErr != nil {
		p.rollbackLayoutBuilderBuild(localSt, lbNode, oldChildren, scope, s, tx)
		recRetry, restart, fErr := p.routeLBFailure(lbNode, styleErr, scope, tx)
		return false, recRetry, restart, fErr
	}

	p.commitVerifiedOwnership(localSt, lbNode, oldChildren, s, scope.ovScratch, tx)
	lb.subReconcileDirty = false
	tx.markNeedLiveRefCommit()
	tx.markNeedLiveScrollCtrlCommit()
	if scope.kind == lbScopeMain {
		tx.mainPostLayoutChanged = true
	}
	t.ids.dirty = true
	if item.allowPath1 {
		t.markDirty(lbNode, dirtyLayout|dirtyPaint|dirtySemantics|dirtySummary)
	} else {
		t.markDirty(lbNode, dirtyPaint|dirtySemantics|dirtySummary)
	}
	lbNode.dirty &^= dirtyReconcile | subDirtyReconcile
	if len(pendingInner) > 0 {
		if postErr := p.resolveLBChildrenPostCommitRecovery(lbNode, childStyleCtx, baseTheme, baseDir, scope, s, tx, pendingInner); postErr != nil {
			recRetry, restart, fErr := p.routeLBFailure(lbNode, postErr, scope, tx)
			return false, recRetry, restart, fErr
		}
	}
	clearSubDirtyStyleUpward(lbNode)
	return item.allowPath1 || lbNode.dirty&subDirtyPostLayout != 0, false, false, nil
}

func nodeChildrenHaveStyleDirty(n *RenderNode) bool {
	for _, ch := range n.children {
		if ch != nil && ch.flags&flagDead == 0 && (ch.dirty&(dirtyStyle|subDirtyStyle) != 0 || ch.inhDirtyMask() != 0) {
			return true
		}
	}
	return false
}

func clearSubDirtyStyleUpward(n *RenderNode) {
	for cur := n; cur != nil && cur.flags&flagDead == 0; cur = cur.parentPtr {
		if cur.isOverlayHost() {
			if ov := cur.overlayCold(); ov != nil && !nodeChildrenHaveStyleDirty(cur) {
				ov.ovDirty &^= ovDirtyStyle
			}
			return
		}
		if cur.dirty&subDirtyStyle == 0 || nodeChildrenHaveStyleDirty(cur) {
			return
		}
		cur.dirty &^= subDirtyStyle
	}
}

func (p *framePipeline) unmountNilLBChildren(item lbWaveItem, scope lbScopeSpec, s *lbFrameScratch, tx *presentRestartState) bool {
	lbNode := item.node
	lb := lbNode.layoutBuilderCold()
	t := p.tree
	if !p.verifyOnly && p.win != nil {
		p.win.input.ensurePreFrameSnapshots(t, p.now, true)
		p.win.ensurePreFrameFocusSnapshot(t)
	}
	oldChildren := slices.Clone(lbNode.children)
	localSt := newPhase1State(t)
	localSt.deferGlobalKeyCommits = true
	for _, ch := range oldChildren {
		localSt.queueSubtreeDetach(ch)
	}
	lbNode.children = nil
	if lbNode.cold != nil && lbNode.cold.buildSub != nil {
		lbNode.cold.buildSub.clearDeps()
		lbNode.cold.buildSub.state = computedClean
	}
	if t.canTrackAnim() {
		t.anim.setReconcileMoving(lbNode.id, false)
	}
	p.commitVerifiedOwnership(localSt, lbNode, oldChildren, s, scope.ovScratch, tx)
	if item.allowPath1 {
		lb.lastConstraints = item.constraints
		lb.hasBuilt = true
	}
	lb.needsBuild = false
	lb.subReconcileDirty = false
	lb.pendingParentMigrated = false
	lb.lastDiagCode = lbDiagNone
	tx.clearLBBlocked(lbNode.id)
	tx.markNeedLiveRefCommit()
	tx.markNeedLiveScrollCtrlCommit()
	if scope.kind == lbScopeMain {
		tx.mainPostLayoutChanged = true
	}
	t.ids.dirty = true
	if item.allowPath1 {
		t.markDirty(lbNode, dirtyLayout|dirtyPaint|dirtySemantics|dirtySummary)
	} else {
		t.markDirty(lbNode, dirtyPaint|dirtySemantics|dirtySummary)
	}
	lbNode.dirty &^= dirtyPostLayout | subDirtyPostLayout | dirtyReconcile | subDirtyReconcile
	return item.allowPath1
}

func (p *framePipeline) lbScopeBaseThemeDir(scope lbScopeSpec, tx *presentRestartState) (*Theme, LayoutDirection) {
	baseTheme := p.tree.app.Theme()
	baseDir := p.tree.effectiveLayoutDir()
	if scope.ovCtx.baseTheme != nil {
		return scope.ovCtx.baseTheme, scope.ovCtx.baseDir
	}
	if tx != nil && tx.baseTheme != nil {
		return tx.baseTheme, tx.baseDir
	}
	return baseTheme, baseDir
}

type pendingLBStyleRecovery struct {
	bn  *RenderNode
	err error
}

func (p *framePipeline) resolveLBChildrenStylePreCommit(
	lbNode *RenderNode,
	childStyleCtx inheritedStyleCtx,
	inhMask inheritedDirtyMask,
) ([]pendingLBStyleRecovery, error) {
	var pending []pendingLBStyleRecovery
	defer func() {
		if len(p.lbStyleSkip) > 0 {
			clear(p.lbStyleSkip)
		}
	}()
	for {
		pep := p.resolveLBChildrenStyleSafe(lbNode.children, childStyleCtx, inhMask)
		if pep == nil {
			return pending, nil
		}
		curNode := p.tree.arena.resolve(pep.nodeID)
		innerBN, routedErr := p.findEnclosingBoundary(curNode, lbNode, pep.err)
		if innerBN == nil {
			return nil, routedErr
		}
		if p.lbStyleSkip == nil {
			p.lbStyleSkip = make(map[NodeID]struct{})
		}
		p.lbStyleSkip[innerBN.id] = struct{}{}
		pending = append(pending, pendingLBStyleRecovery{bn: innerBN, err: routedErr})
	}
}

func (p *framePipeline) recoverLBInnerBoundaryChain(
	lbNode *RenderNode,
	startBN *RenderNode,
	startErr error,
	baseTheme *Theme,
	baseDir LayoutDirection,
	scope lbScopeSpec,
	tx *presentRestartState,
	capCtx faultModalCaptureCtx,
) (*RenderNode, error) {
	curBN := startBN
	curErr := startErr
	for {
		if curBN == nil {
			return nil, curErr
		}
		if p.frameRecoveryRounds >= maxErrorRecoveryRounds {
			return nil, p.collectFailedAncestors(curBN.parentPtr, lbNode, curErr)
		}
		p.frameRecoveryRounds++
		fbErr := p.recoverBoundaryTx(curBN, curErr, baseTheme, baseDir, scope.seedMode, scope.ovScratch, tx, capCtx)
		if fbErr == nil {
			return curBN, nil
		}
		curBN, curErr = p.findEnclosingBoundary(curBN.parentPtr, lbNode, fbErr)
	}
}

func recordOverlayScratchRecoveredNode(ovS *overlayScratch, n *RenderNode) {
	if gk := n.globalKey(); gk.Valid() {
		ovS.frameGKs[gk] = n.id
	}
	if r := nodeRef(n); r != nil {
		ovS.frameRefs[r] = n.id
		ovS.ovPendingRefs[r] = n.id
	}
	if os := nodeOverflowState(n); os != nil {
		ovS.frameOverflowStates[os] = n.id
	}
	if ts := nodeTextFieldState(n); ts != nil {
		ovS.seenTextStates[ts] = n.id
	}
	if c := nodeScrollController(n); c != nil {
		ovS.frameScrollControllers[c] = n.id
		ovS.ovPendingScrollControllers[c] = n.id
	}
}

func (p *framePipeline) refreshRecoveredLBSubtreeOwnership(roots []*RenderNode, s *lbFrameScratch, ovS *overlayScratch, tx *presentRestartState) {
	if s != nil && tx != nil {
		for gk := range tx.tombstoneGKs {
			s.setExtGK(gk, 0)
		}
	}
	var walk func(n *RenderNode)
	walk = func(n *RenderNode) {
		if s != nil {
			recordExtNodeOwnership(s, n)
		}
		if ovS != nil {
			recordOverlayScratchRecoveredNode(ovS, n)
		}
		if n.isOverlayHost() {
			return
		}
		for _, ch := range n.children {
			if ch != nil && ch.flags&flagDead == 0 {
				walk(ch)
			}
		}
	}
	for _, r := range roots {
		if r != nil && r.flags&flagDead == 0 {
			walk(r)
		}
	}
}

func (p *framePipeline) resolveLBChildrenPostCommitRecovery(
	lbNode *RenderNode,
	childStyleCtx inheritedStyleCtx,
	baseTheme *Theme,
	baseDir LayoutDirection,
	scope lbScopeSpec,
	s *lbFrameScratch,
	tx *presentRestartState,
	pending []pendingLBStyleRecovery,
) error {
	var capCtx faultModalCaptureCtx
	if scope.kind == lbScopeOverlay {
		capCtx = faultModalCaptureCtx{scratch: scope.ovScratch, failingOverlay: scope.root}
	}
	for _, pr := range pending {
		if pr.bn == nil || pr.bn.flags&flagDead != 0 || isFailedErrorBoundary(pr.bn) {
			continue
		}
		recoveredBN, escapeErr := p.recoverLBInnerBoundaryChain(lbNode, pr.bn, pr.err, baseTheme, baseDir, scope, tx, capCtx)
		if escapeErr != nil {
			return escapeErr
		}
		p.refreshRecoveredLBSubtreeOwnership(recoveredBN.children, s, scope.ovScratch, tx)
	}
	for {
		pep := p.resolveLBChildrenStyleSafe(lbNode.children, childStyleCtx, 0)
		if pep == nil {
			return nil
		}
		curNode := p.tree.arena.resolve(pep.nodeID)
		innerBN, routedErr := p.findEnclosingBoundary(curNode, lbNode, pep.err)
		if innerBN == nil {
			return routedErr
		}
		recoveredBN, escapeErr := p.recoverLBInnerBoundaryChain(lbNode, innerBN, routedErr, baseTheme, baseDir, scope, tx, capCtx)
		if escapeErr != nil {
			return escapeErr
		}
		p.refreshRecoveredLBSubtreeOwnership(recoveredBN.children, s, scope.ovScratch, tx)
	}
}

func (p *framePipeline) settleLayoutBuildersInScope(scope lbScopeSpec, tx *presentRestartState) lbWaveResult {
	s := &p.lbScratch
	s.resetWave()
	defer s.resetWave()
	p.collectScopeLBWave(scope, s, tx)
	if len(s.wave) == 0 {
		return lbWaveResult{}
	}
	p.collectExternalScopeOwnership(scope, s, tx)

	res := lbWaveResult{ranWave: true}
	if scope.ovScratch != nil && scope.root != nil {
		delete(scope.ovScratch.cleanVerified, scope.root.id)
	}
	for _, item := range s.wave {
		if item.node.flags&flagDead != 0 {
			continue
		}
		if stop := p.runLBWaveItem(item, scope, s, tx, &res); stop {
			break
		}
	}
	return res
}

func (p *framePipeline) runLBWaveItem(item lbWaveItem, scope lbScopeSpec, s *lbFrameScratch, tx *presentRestartState, res *lbWaveResult) bool {
	switch item.action {
	case lbActionNilUnmount:
		if p.unmountNilLBChildren(item, scope, s, tx) {
			res.mutatedLayout = true
		}
		return false
	case lbActionPath1:
		tx.incLBNodeRound(item.node.id)
		builtOK, recoveredRetry, needMainRestart, fatalErr := p.buildSingleScopeLB(item, scope, s, tx)
		return recordLBStepResult(builtOK, recoveredRetry, needMainRestart, fatalErr, res)
	case lbActionPath2:
		mutated, recoveredRetry, needMainRestart, fatalErr := p.buildPath2ScopeLB(item, scope, s, tx)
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

func (p *framePipeline) findFallbackLBConflict(scope lbScopeSpec, tx *presentRestartState) (*RenderNode, error) {
	s := &p.lbScratch
	s.resetWave()
	defer s.resetWave()
	if s.waveSet == nil {
		s.waveSet = make(map[NodeID]struct{})
	}
	s.waveSet[scope.root.id] = struct{}{}
	p.collectExternalScopeOwnership(scope, s, tx)
	return p.findFirstOwnershipConflict(scope.root.children, s)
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
		if out.compErr != nil || !out.computedVisible {
			return res
		}
		if scope.kind != lbScopeFallback && p.tree.layoutBuilderCount > 0 {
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
		if scope.kind == lbScopeFallback {
			if badNode, badErr := p.findFallbackLBConflict(scope, tx); badErr != nil {
				recRetry, _, fErr := p.routeLBFailureFallback(badNode, badErr, scope, tx)
				if fErr != nil {
					res.fatalErr = fErr
					return res
				}
				if recRetry {
					continue
				}
			}
		}
		settled = true
		return res
	}
}

func (p *framePipeline) runMainLayoutWithBuildersTx(root *RenderNode, width, height, scale float32, tx *presentRestartState) {
	if tx == nil {
		localTx := presentRestartState{
			width:     width,
			height:    height,
			scale:     scale,
			baseTheme: p.tree.app.Theme(),
			baseDir:   p.tree.effectiveLayoutDir(),
		}
		tx = &localTx
	}
	p.tree.nodeErrors = p.tree.nodeErrors[:0]
	p.layoutScale = scale
	scope := lbScopeSpec{
		kind:       lbScopeMain,
		scopeID:    0,
		root:       root,
		seedMode:   seedMainOnly,
		limitEpoch: &p.mainLBLimitEpoch,
	}
	res := p.runLayoutBuilderScopeLoop(scope, tx, func() lbComputeOutcome {
		root = p.tree.rootNode()
		if root == nil {
			return lbComputeOutcome{}
		}
		_, pep, compErr := p.computeLayoutSafe(root, width, height, scale)
		if pep != nil {
			p.recoverMainLayoutPanic(pep, tx)
			return lbComputeOutcome{recovered: true}
		}
		if compErr != nil {
			p.tree.nodeErrors = append(p.tree.nodeErrors, compErr)
		}
		return lbComputeOutcome{compErr: compErr, computedVisible: true}
	})
	root = p.tree.rootNode()
	if root == nil {
		return
	}
	if p.needsLayoutPreFrameSnapshots() {
		p.win.input.ensurePreFrameSnapshots(p.tree, p.now, true)
		p.win.ensurePreFrameFocusSnapshot(p.tree)
	}
	p.placeNode(root, 0, 0, scale, false)
	p.lastWidth, p.lastHeight, p.lastScale = width, height, scale
	p.counters.Layouts++
	if !res.hasUnsettledLayoutMutation {
		clearLayoutDirty(root)
	}
}

func (p *framePipeline) computeFallbackLayoutWithBuilders(
	bn *RenderNode,
	targetRect Rect,
	scale float32,
	seedMode boundarySeedMode,
	tx *presentRestartState,
) (fbLID layout.NodeID, didReset bool, err error) {
	if tx == nil {
		localTx := presentRestartState{
			width:     targetRect.Width,
			height:    targetRect.Height,
			scale:     p.layoutScale,
			baseTheme: p.tree.app.Theme(),
			baseDir:   p.tree.effectiveLayoutDir(),
		}
		tx = &localTx
	}
	scope := lbScopeSpec{
		kind:       lbScopeFallback,
		scopeID:    bn.id,
		root:       bn,
		seedMode:   seedMode,
		limitEpoch: &bn.boundaryCold().lbLimitEpoch,
	}
	var fatalErr error
	res := p.runLayoutBuilderScopeLoop(scope, tx, func() lbComputeOutcome {
		lid := p.syncLayoutTree(bn)
		if lid == invalidLayoutID {
			if b := bn.boundaryCold(); b != nil {
				b.fallbackLayoutPaused = true
			}
			p.clearFallbackSubtreeLayoutIDs(bn)
			return lbComputeOutcome{fbLID: invalidLayoutID}
		}
		pep, compErr := p.computeSubtreeLayoutSafe(lid, targetRect, scale)
		if pep == nil && compErr == nil {
			if b := bn.boundaryCold(); b != nil {
				b.fallbackLayoutPaused = false
			}
			return lbComputeOutcome{fbLID: lid, computedVisible: true}
		}
		if pep == nil {
			if b := bn.boundaryCold(); b != nil {
				b.fallbackLayoutPaused = true
			}
			p.clearFallbackSubtreeLayoutIDs(bn)
			fatalErr = wrapBoundaryDoubleError(bn.boundaryCold().err, compErr)
			return lbComputeOutcome{fbLID: invalidLayoutID, compErr: compErr}
		}
		p.resetLayoutTreeForRecovery()
		p.layoutResetInPaint = true
		if rErr := p.recoverFallbackLayoutPanic(bn, pep, seedMode, tx); rErr != nil {
			fatalErr = rErr
			return lbComputeOutcome{didReset: true, fbLID: invalidLayoutID, compErr: rErr}
		}
		return lbComputeOutcome{recovered: true, didReset: true}
	})
	if res.fatalErr != nil {
		return invalidLayoutID, res.didReset, res.fatalErr
	}
	if fatalErr != nil {
		return invalidLayoutID, res.didReset, fatalErr
	}
	return res.fbLID, res.didReset, nil
}

func (p *framePipeline) recoverFallbackLayoutPanic(bn *RenderNode, pep *phaseErrorPanic, seedMode boundarySeedMode, tx *presentRestartState) error {
	curNode := p.tree.arena.resolve(pep.nodeID)
	curErr := pep.err
	for {
		innerBN, routedErr := p.findEnclosingBoundary(curNode, bn, curErr)
		if innerBN == nil {
			return routedErr
		}
		if p.frameRecoveryRounds >= maxErrorRecoveryRounds {
			return p.collectFailedAncestors(innerBN.parentPtr, bn, routedErr)
		}
		p.frameRecoveryRounds++
		if fbErr := p.recoverBoundaryTx(innerBN, routedErr, p.tree.app.Theme(), p.tree.effectiveLayoutDir(), seedMode, nil, tx, faultModalCaptureCtx{}); fbErr != nil {
			curNode = innerBN.parentPtr
			curErr = fbErr
			continue
		}
		if ov := enclosingOverlay(bn); ov != nil {
			if styleErr := p.runOverlayStylePhaseScoped(ov, bn, overlayInheritedCtx(ov.overlayCold(), p.tree), seedMode, tx, false); styleErr != nil {
				return styleErr
			}
		} else if styleErr := p.runStylePhaseScoped(p.tree.rootNode(), bn, p.tree.app.Theme(), p.tree.effectiveLayoutDir(), false, seedMode, tx); styleErr != nil {
			return styleErr
		}
		return nil
	}
}

func (p *framePipeline) recoverMainLayoutPanic(pep *phaseErrorPanic, tx *presentRestartState) {
	curNode := p.tree.arena.resolve(pep.nodeID)
	curErr := pep.err
	p.resetLayoutTreeForRecovery()
	for {
		bn, routedErr := p.findEnclosingBoundary(curNode, nil, curErr)
		if bn == nil {
			panic(routedErr)
		}
		if p.frameRecoveryRounds >= maxErrorRecoveryRounds {
			panic(p.collectFailedAncestors(bn.parentPtr, nil, routedErr))
		}
		p.frameRecoveryRounds++
		if fbErr := p.recoverBoundaryTx(bn, routedErr, p.tree.app.Theme(), p.tree.effectiveLayoutDir(), seedMainOnly, nil, tx, faultModalCaptureCtx{}); fbErr != nil {
			curNode = bn.parentPtr
			curErr = fbErr
			continue
		}
		if styleErr := p.runStylePhaseScoped(p.tree.rootNode(), nil, p.tree.app.Theme(), p.tree.effectiveLayoutDir(), false, seedMainOnly, tx); styleErr != nil {
			panic(styleErr)
		}
		return
	}
}

func (p *framePipeline) computeOverlayMatchMinWidth(ov *overlayCold, visRoot *RenderNode, viewWidth float32, trigger Rect) (float32, layout.Style) {
	rs, _ := visRoot.effectiveResolvedStyle()
	rawStyle := toLayoutStyle(rs, visRoot.effectiveLayoutDir(), visRoot.flags&flagStyleHidden != 0)
	if !ov.spec.matchWidth {
		return -1, rawStyle
	}
	rawMinW := float32(0)
	switch rawStyle.MinSize.Width.Kind {
	case layout.DimLength:
		rawMinW = rawStyle.MinSize.Width.Value
	case layout.DimPercent:
		rawMinW = rawStyle.MinSize.Width.Value * viewWidth
	default:
	}
	return max(clampNonNegFloat32(trigger.Width), rawMinW), rawStyle
}

func (p *framePipeline) layoutAndPlaceOverlayWithBuilders(
	ovNode *RenderNode,
	ov *overlayCold,
	anchor anchorGeometry,
	s *overlayScratch,
	ctx overlayRunCtx,
	tx *presentRestartState,
) overlayLayoutResult {
	prevScale := p.layoutScale
	p.layoutScale = ctx.scale
	defer func() {
		p.layoutScale = prevScale
	}()
	ov.anchorHostOverlay = anchor.hostOverlay
	trigger, inheritBesideFlip := p.overlayTriggerAndFlip(ov, anchor)
	scope := lbScopeSpec{
		kind:       lbScopeOverlay,
		scopeID:    ovNode.id,
		root:       ovNode,
		ovScratch:  s,
		ovCtx:      ctx,
		seedMode:   seedMainOnly,
		limitEpoch: &ov.lbLimitEpoch,
	}
	var lastVisRoot *RenderNode
	var lastRawStyle layout.Style
	res := p.runLayoutBuilderScopeLoop(scope, tx, func() lbComputeOutcome {
		visRoot := firstLayoutVisualChildNode(ovNode)
		lastVisRoot = visRoot
		if visRoot == nil {
			return lbComputeOutcome{fbLID: invalidLayoutID}
		}
		matchMinW, rawStyle := p.computeOverlayMatchMinWidth(ov, visRoot, ctx.width, trigger)
		lastRawStyle = rawStyle
		rootLID, pep, compErr := p.computeOverlayLayoutSafe(visRoot, matchMinW, ctx.width, ctx.height, ctx.scale)
		if pep != nil {
			p.resetLayoutTreeForRecovery()
			p.recoverBoundaryCascadeTx(p.tree.arena.resolve(pep.nodeID), pep.err, ctx.baseTheme, ctx.baseDir, s, tx, faultModalCaptureCtx{scratch: s, failingOverlay: ovNode})
			return lbComputeOutcome{fbLID: invalidLayoutID, hitLayoutPanic: true}
		}
		return lbComputeOutcome{
			fbLID:           rootLID,
			compErr:         compErr,
			computedVisible: rootLID != invalidLayoutID,
		}
	})
	if res.needMainRestart {
		return overlayLayoutResult{needMainRestart: true}
	}
	if res.anyComputed {
		p.counters.Layouts++
	}
	if lastVisRoot == nil {
		return p.finishEmptyOverlayPlacement(ovNode, ov, res.hasUnsettledLayoutMutation)
	}
	return p.finishComputedOverlayPlacement(ovNode, ov, anchor, lastVisRoot, res.fbLID, trigger, inheritBesideFlip, lastRawStyle, res.compErr, ctx, res.hasUnsettledLayoutMutation)
}

func (p *framePipeline) finishEmptyOverlayPlacement(ovNode *RenderNode, ov *overlayCold, keepLayoutDirty bool) overlayLayoutResult {
	var res overlayLayoutResult
	prevPlaced := ov.placed
	prevBounds := ovNode.bounds
	for _, ch := range overlayContentChildren(ovNode) {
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
	if !keepLayoutDirty {
		ov.ovDirty &^= ovDirtyLayoutGroup
	}
	ovNode.bounds = Rect{}
	hadBusinessBounds := prevBounds != (Rect{}) && !ov.faultCloseID.Valid()
	if prevPlaced != (PlacedOverlay{}) || hadBusinessBounds {
		ov.ovDirty |= ovDirtySummary | ovDirtyPaint | ovDirtySemantics
		res.layoutsChanged = true
	}
	return res
}

func (p *framePipeline) finishComputedOverlayPlacement(
	ovNode *RenderNode,
	ov *overlayCold,
	anchor anchorGeometry,
	visRoot *RenderNode,
	rootLID layout.NodeID,
	trigger Rect,
	inheritBesideFlip bool,
	rawStyle layout.Style,
	compErr error,
	ctx overlayRunCtx,
	keepLayoutDirty bool,
) overlayLayoutResult {
	var res overlayLayoutResult
	ov.layoutErr = compErr
	ov.lastMatchSig = overlayMatchSig{
		enabled:      ov.spec.matchWidth,
		triggerWidth: trigger.Width,
		viewWidth:    ctx.width,
		visualRootID: visRoot.id,
		rawMinWidth:  rawStyle.MinSize.Width,
	}
	if rootLID == invalidLayoutID || compErr != nil {
		prevPlaced := ov.placed
		prevBounds := ovNode.bounds
		for _, ch := range overlayContentChildren(ovNode) {
			clearOverlaySubtreeLayoutDirty(ch)
			p.clearOverlaySubtreeBounds(ch)
			p.setSubtreeCollapsed(ch, false)
			if compErr != nil {
				clearOverlaySubtreeTextCache(p.tree, ch)
			}
		}
		ov.placed = PlacedOverlay{TriggerRect: trigger}
		ov.flippedHorizontal = false
		ov.flippedVertical = false
		ov.lastAnchorDir = 0
		ov.lastInheritBesideFlip = false
		if !keepLayoutDirty {
			ov.ovDirty &^= ovDirtyLayoutGroup
		}
		ovNode.bounds = Rect{}
		hadBusinessBounds := prevBounds != (Rect{}) && !ov.faultCloseID.Valid()
		if ov.placed != prevPlaced || hadBusinessBounds {
			ov.ovDirty |= ovDirtySummary | ovDirtyPaint | ovDirtySemantics
			res.layoutsChanged = true
		}
		return res
	}

	l := p.tree.layout.Layout(rootLID)
	panelSize := Size{Width: l.Size.Width, Height: l.Size.Height}
	var panelRect Rect
	var flipH, flipV bool
	if anchor.kind == anchorModalViewportCenter {
		x := snapOverlayCoord(clampAxis((ctx.width-panelSize.Width)/2, panelSize.Width, ctx.width), ctx.scale)
		y := snapOverlayCoord(clampAxis((ctx.height-panelSize.Height)/2, panelSize.Height, ctx.height), ctx.scale)
		panelRect = Rect{X: x, Y: y, Width: panelSize.Width, Height: panelSize.Height}
	} else {
		panelRect, flipH, flipV = computeOverlayPlacement(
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
	}

	prevPlaced := ov.placed
	if p.needsLayoutPreFrameSnapshots() {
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
	if !keepLayoutDirty {
		for _, ch := range overlayContentChildren(ovNode) {
			clearOverlaySubtreeLayoutDirty(ch)
		}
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
	if !keepLayoutDirty {
		ov.ovDirty &^= ovDirtyLayoutGroup
	}
	if ov.placed != prevPlaced {
		ov.ovDirty |= ovDirtySummary | ovDirtyPaint | ovDirtySemantics
	}
	res.layoutsChanged = true
	return res
}
