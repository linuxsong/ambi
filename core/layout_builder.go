package core

import (
	"errors"
	"math"
	"slices"

	"github.com/linuxsong/ambi/internal/layout"
)

const (
	maxLayoutBuilderNodeRounds   uint8 = 2
	maxLayoutBuilderNestingDepth int   = 8
	maxLayoutBuilderScopeIters   uint8 = 16
	lbWaveScratchRetainCap       int   = 64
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

type lbBlockedKey struct {
	nodeID  NodeID
	scopeID NodeID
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

type lbPipelineState struct {
	wave                   []lbWaveItem
	waveSet                map[NodeID]struct{}
	styleSkip              map[NodeID]struct{}
	syncedPausedBoundaries []*RenderNode
	frameEpoch             uint64
	mainLBLimitEpoch       uint64
	pausedSyncDepth        int32
	wavePendingActive      bool
}

func resetOrDropMap[K comparable, V any](m *map[K]V) {
	if *m == nil {
		return
	}
	if len(*m) > lbWaveScratchRetainCap {
		*m = nil
		return
	}
	clear(*m)
}

func (s *lbPipelineState) resetWave() {
	if cap(s.wave) > lbWaveScratchRetainCap {
		s.wave = nil
	} else {
		clear(s.wave)
		s.wave = s.wave[:0]
	}
	resetOrDropMap(&s.waveSet)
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

	prevText, prevTheme := t.applyNodeCommon(st, node, rc, elem.ref, elem.private, elem.disabled, false, nil, migrated)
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
	t.syncNodeStyle(node, elem.style, elem.paint, prevText, prevTheme)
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

func isNilDeadOrLayerBoundaryHost(n *RenderNode) bool {
	return n == nil || n.flags&flagDead != 0 || n.isLayerBoundaryHost()
}

func lbHasPath1LogicalWork(t *treeStore, n *RenderNode, lb *layoutBuilderCold) bool {
	subNeeds := nodeBuildSubNeedsRunSafe(n, t.app)
	if lb.lastFrameBlocked != lbDiagNone {
		return subNeeds || lb.needsBuild || lb.pendingParentMigrated
	}
	return n.dirty&dirtyPostLayout != 0 || lb.needsBuild || !lb.hasBuilt || lb.pendingParentMigrated || subNeeds
}

func resolvePostLayoutLogicalWorkScoped(t *treeStore, n *RenderNode, allowPath1 bool) bool {
	if n == nil || n.flags&flagDead != 0 || n.isOverlayHost() {
		return false
	}
	if n.kind == kindErrorBoundary {
		return true
	}
	if n.kind == kindVirtualScroll {
		return n.dirty&dirtyPostLayout != 0 || resolveVirtualScrollRowsLogicalWork(t, n)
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
		if isNilDeadOrLayerBoundaryHost(ch) {
			continue
		}
		if ch.dirty&(dirtyPostLayout|subDirtyPostLayout) != 0 && resolvePostLayoutLogicalWorkScoped(t, ch, effectiveAllow) {
			return true
		}
	}
	n.dirty &^= subDirtyPostLayout
	return false
}

func resolveLBSubReconcileDirty(t *treeStore, n *RenderNode) bool {
	for _, ch := range n.children {
		if isNilDeadOrLayerBoundaryHost(ch) {
			continue
		}
		if ch.dirty&(dirtyReconcile|subDirtyReconcile) != 0 && resolveCheckOnlyDirtySubtree(t, ch) {
			return true
		}
	}
	return false
}

func (st *presentRestartState) setLBBlocked(id, scopeID NodeID, rec lbBlockedRecord) {
	if st == nil || !id.Valid() {
		return
	}
	if st.lbBlocked == nil {
		st.lbBlocked = make(map[lbBlockedKey]lbBlockedRecord)
	}
	st.lbBlocked[lbBlockedKey{nodeID: id, scopeID: scopeID}] = rec
}

func (st *presentRestartState) getLBBlocked(id, scopeID NodeID) (lbBlockedRecord, bool) {
	if st == nil || st.lbBlocked == nil {
		return lbBlockedRecord{}, false
	}
	rec, ok := st.lbBlocked[lbBlockedKey{nodeID: id, scopeID: scopeID}]
	return rec, ok
}

func (st *presentRestartState) clearLBBlocked(id, scopeID NodeID) {
	if st == nil || st.lbBlocked == nil {
		return
	}
	delete(st.lbBlocked, lbBlockedKey{nodeID: id, scopeID: scopeID})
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

func (st *presentRestartState) purgeLBSubtreeState(roots []*RenderNode, excludeID, scopeID NodeID) {
	if st == nil || (len(st.lbBlocked) == 0 && len(st.lbReconciled) == 0) {
		return
	}
	walkLiveSubtreeExcluding(roots, excludeID, func(n *RenderNode) {
		delete(st.lbBlocked, lbBlockedKey{nodeID: n.id, scopeID: scopeID})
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
	*scope.limitEpoch = p.lb.frameEpoch
	if prev == 0 || prev+1 < p.lb.frameEpoch {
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
			if rec, blocked := tx.getLBBlocked(n.id, scope.scopeID); blocked {
				lb.lastFrameBlocked = rec.code
				lb.blockedConstraints = rec.constraints
				delete(tx.lbBlocked, lbBlockedKey{nodeID: n.id, scopeID: scope.scopeID})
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
	if len(p.lb.syncedPausedBoundaries) == 0 {
		return
	}
	boundaries := p.lb.syncedPausedBoundaries
	p.lb.syncedPausedBoundaries = p.lb.syncedPausedBoundaries[:0]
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
	return enclosingDeferredReconcileHost(n)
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

func (p *framePipeline) lbNeedsPath1(n *RenderNode, lb *layoutBuilderCold, nextC BoxConstraints, depth int, scopeID NodeID, tx *presentRestartState) bool {
	if lb == nil {
		return false
	}
	subNeeds := p.lbSubNeedsRun(n)
	if rec, blockedThisFrame := tx.getLBBlocked(n.id, scopeID); blockedThisFrame {
		if rec.inheritedFreeze {
			subRec := p.lbHasSubReconcileDirty(n, lb, true)
			unfreeze := subNeeds || subRec || lb.pendingParentMigrated ||
				(rec.code == lbDiagMaxDepth && depth <= maxLayoutBuilderNestingDepth) ||
				nextC != rec.constraints || tx.hasLBReconciled(n.id) || lb.needsBuild
			if !unfreeze {
				return false
			}
			tx.clearLBBlocked(n.id, scopeID)
			return true
		}
		if nextC == rec.constraints && !subNeeds && !lb.pendingParentMigrated && n.dirty&dirtyPostLayout == 0 {
			return false
		}
		tx.clearLBBlocked(n.id, scopeID)
	} else if lb.lastFrameBlocked != lbDiagNone && tx.lbNodeRoundCount(n.id) == 0 {
		subRec := p.lbHasSubReconcileDirty(n, lb, true)
		unfreeze := subNeeds || subRec || lb.pendingParentMigrated ||
			(lb.lastFrameBlocked == lbDiagMaxDepth && depth <= maxLayoutBuilderNestingDepth) ||
			nextC != lb.blockedConstraints || tx.hasLBReconciled(n.id) || lb.needsBuild
		if !unfreeze {
			tx.setLBBlocked(n.id, scopeID, lbBlockedRecord{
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

func (p *framePipeline) commitLayoutBuilderLocalState(localSt *phase1State, lbNode *RenderNode, tx *presentRestartState) {
	t := p.tree
	t.finalizeDetached(localSt)
	tx.importPhase1FaultTracking(localSt)
	tx.markLBReconciled(localSt.lbReconciled)
	if !p.verifyOnly {
		p.appendLifecycleFromPhase1(localSt)
	} else if len(localSt.pendingUnmount) > 0 {
		p.stageUnmountNodes(localSt.pendingUnmount)
		localSt.pendingUnmount = localSt.pendingUnmount[:0]
	}
	if !isInsideOwnLayerVirtualScroll(lbNode, enclosingOverlayID(lbNode)) {
		tx.importPhase1Tombstones(localSt.seenGlobalKeys)
	}
	p.handleIndex.openFrame()
	p.syncFocusWithinChainIfNeeded()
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
	ovCtx      overlayRunCtx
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

func (p *framePipeline) collectScopeLBWave(scope lbScopeSpec, s *lbPipelineState, tx *presentRestartState) {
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

func (p *framePipeline) queueLBWaveItem(s *lbPipelineState, item lbWaveItem) {
	s.wave = append(s.wave, item)
	if s.waveSet == nil {
		s.waveSet = make(map[NodeID]struct{})
	}
	s.waveSet[item.node.id] = struct{}{}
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
	if !effectiveAllow {
		if n.dirty&dirtyPostLayout != 0 || !lb.hasBuilt {
			lb.needsBuild = true
		}
		n.dirty &^= dirtyPostLayout
		return p.tryQueueLBPath2(n, lb, nextDepth, false, s)
	}
	if obs.Active {
		nextC := boxConstraintsFromObserved(obs)
		if p.lbNeedsPath1(n, lb, nextC, nextDepth, scope.scopeID, tx) {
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
		tx.setLBBlocked(n.id, scope.scopeID, lbBlockedRecord{code: lbDiagMaxDepth, constraints: nextC})
		p.reportLBNodeDiagnostic(lb, lbDiagMaxDepth, errLayoutBuilderMaxDepthExceeded)
		clearBlockedLBStaleTriggers(n, lb)
		return true
	}
	if tx.lbNodeRoundCount(n.id) >= maxLayoutBuilderNodeRounds {
		tx.setLBBlocked(n.id, scope.scopeID, lbBlockedRecord{code: lbDiagCycle, constraints: nextC})
		p.reportLBNodeDiagnostic(lb, lbDiagCycle, errLayoutBuilderCycle)
		clearBlockedLBStaleTriggers(n, lb)
		return true
	}
	if tx.lbScopeIterCount(scope.scopeID) >= maxLayoutBuilderScopeIters {
		tx.setLBBlocked(n.id, scope.scopeID, lbBlockedRecord{code: lbDiagScopeLimit, constraints: nextC})
		if p.tree.canRecordAnimState() {
			p.tree.anim.setReconcileMoving(n.id, false)
		}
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

func (p *framePipeline) seedLBPhase1State(localSt *phase1State, lbNode *RenderNode, tx *presentRestartState) {
	p.handleIndex.seedSealed(p.tree, localSt)
	t := p.tree
	cur := &p.handleIndex.cur
	stageLiveHandles(t, &localSt.seenGlobalKeys, cur.globalKeys, (*RenderNode).globalKey)
	stageLiveHandles(t, &localSt.seenRefs, cur.refs, nodeRef)
	stageLiveHandles(t, &localSt.seenOverflowStates, cur.overflow, nodeOverflowState)
	stageLiveHandles(t, &localSt.seenTextStates, cur.text, nodeTextFieldState)
	stageLiveHandles(t, &localSt.seenScrollControllers, cur.scroll, nodeScrollController)
	maskLBLocalSeed(t, &localSt.seenGlobalKeys, lbNode)
	maskLBLocalSeed(t, &localSt.seenRefs, lbNode)
	maskLBLocalSeed(t, &localSt.seenOverflowStates, lbNode)
	maskLBLocalSeed(t, &localSt.seenTextStates, lbNode)
	maskLBLocalSeed(t, &localSt.seenScrollControllers, lbNode)
	if !isInsideOwnLayerVirtualScroll(lbNode, enclosingOverlayID(lbNode)) {
		seedBoundaryTombstones(localSt, tx)
	}
}

func maskLBLocalSeed[K comparable](t *treeStore, seed *map[K]NodeID, lbNode *RenderNode) {
	for key, id := range *seed {
		owner := t.arena.resolve(id)
		if owner != nil && owner != lbNode && isDescendantOrSelf(owner, lbNode) {
			delete(*seed, key)
		}
	}
}

func (p *framePipeline) claimLayoutBuilderHandles(lbNode *RenderNode, tx *presentRestartState) (*RenderNode, error) {
	idx := &p.handleIndex
	purgeLBLocalHandleMap(p.tree, &idx.cur.globalKeys, lbNode)
	purgeLBLocalHandleMap(p.tree, &idx.cur.refs, lbNode)
	purgeLBLocalHandleMap(p.tree, &idx.cur.overflow, lbNode)
	purgeLBLocalHandleMap(p.tree, &idx.cur.text, lbNode)
	purgeLBLocalHandleMap(p.tree, &idx.cur.scroll, lbNode)
	purgeLBLocalHandleMap(p.tree, &idx.sealed.globalKeys, lbNode)
	purgeLBLocalHandleMap(p.tree, &idx.sealed.refs, lbNode)
	purgeLBLocalHandleMap(p.tree, &idx.sealed.overflow, lbNode)
	purgeLBLocalHandleMap(p.tree, &idx.sealed.text, lbNode)
	purgeLBLocalHandleMap(p.tree, &idx.sealed.scroll, lbNode)
	w := layerWalk{p: p, idx: idx, visit: layerVisitClaim, skipPendingLB: true}
	if tx != nil && !isInsideOwnLayerVirtualScroll(lbNode, enclosingOverlayID(lbNode)) {
		w.tombstones = tx.tombstoneGKs
	}
	if !w.layer(nil, lbNode.children) {
		idx.cur.clear()
		return w.dupNode, w.dupErr
	}
	idx.publish(p.tree)
	return nil, nil
}

func purgeLBLocalHandleMap[K comparable](t *treeStore, handles *map[K]NodeID, lbNode *RenderNode) {
	for key, id := range *handles {
		owner := t.arena.resolve(id)
		if owner != nil && owner != lbNode && isDescendantOrSelf(owner, lbNode) {
			delete(*handles, key)
		}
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

func (p *framePipeline) stageLBUnmountRoots(roots []*RenderNode, excludeID NodeID, skipActive map[NodeID]struct{}) bool {
	focusChanged := false
	var walk func(n *RenderNode)
	walk = func(n *RenderNode) {
		if n == nil || n.flags&flagDead != 0 || n.id == excludeID {
			return
		}
		if _, active := skipActive[n.id]; active {
			return
		}
		for _, ch := range slices.Backward(n.children) {
			if ch != nil && ch.parentPtr == n {
				walk(ch)
			}
		}
		if n.flags&(flagHasFocus|flagHasFocusWithin) != 0 {
			focusChanged = true
		}
		if !p.verifyOnly {
			classifyUnmountSlot(n, &p.lifecycle.unmountSlots, &p.lifecycle.discardSlots)
		}
		markNodeDead(p.tree, n)
	}
	for _, root := range slices.Backward(roots) {
		walk(root)
	}
	return focusChanged
}

func (p *framePipeline) rollbackLayoutBuilderBuild(localSt *phase1State, lbNode *RenderNode, oldChildren []*RenderNode, scope lbScopeSpec, tx *presentRestartState) *purgedFaultMeta {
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
	var meta purgedFaultMeta
	collectPurgedFaultMeta(oldChildren, lbNode.id, nil, &meta)
	collectPurgedFaultMeta(localSt.claimedOrder, lbNode.id, nil, &meta)
	collectPurgedFaultMeta(inactiveDetached, lbNode.id, nil, &meta)
	collectPurgedFaultMeta(localSt.detachedRoots, lbNode.id, localSt.activeNodes, &meta)
	mergePurgedHostMapsIntoMeta(localSt.purgedRefHosts, localSt.purgedNodeHosts, &meta)

	p.handleIndex.openFrame()
	if !isInsideOwnLayerVirtualScroll(lbNode, enclosingOverlayID(lbNode)) {
		tx.importPhase1Tombstones(localSt.seenGlobalKeys)
		visited := make(map[NodeID]struct{}, len(oldChildren)+len(inactiveDetached)+len(localSt.claimedOrder))
		p.recordSubtreeOverlayTombstones(oldChildren, lbNode.id, visited, tx)
		p.recordSubtreeOverlayTombstones(inactiveDetached, lbNode.id, visited, tx)
		p.recordSubtreeOverlayTombstones(localSt.claimedOrder, lbNode.id, visited, tx)
	}
	sets := [5][]*RenderNode{oldChildren, localSt.claimedOrder, inactiveDetached, localSt.pendingUnmount, localSt.detachedRoots}
	focusChanged := false
	for i, roots := range sets {
		tx.purgeBuiltOverlaysInSubtree(roots)
		tx.purgeLBSubtreeState(roots, lbNode.id, scope.scopeID)
		var skipActive map[NodeID]struct{}
		if i == 4 {
			skipActive = localSt.activeNodes
		}
		if p.stageLBUnmountRoots(roots, lbNode.id, skipActive) {
			focusChanged = true
		}
	}
	localSt.pendingUnmount = localSt.pendingUnmount[:0]
	lbNode.children = nil
	clearSubDirtyStyleUpward(lbNode)
	if p.tree.canRecordAnimState() {
		p.tree.anim.setReconcileMoving(lbNode.id, false)
	}
	if focusChanged {
		p.syncFocusWithinChainIfNeeded()
	}
	return &meta
}

func (p *framePipeline) routeLBFailureMain(lbNode *RenderNode, err error, tx *presentRestartState, extraPurged *purgedFaultMeta) {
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
		if fbErr := p.recoverBoundaryTx(bn, routedErr, baseTheme, baseDir, tx, extraPurged); fbErr != nil {
			curNode = bn.parentPtr
			curErr = fbErr
			continue
		}
		if styleErr := p.runStylePhaseScoped(p.tree.rootNode(), nil, baseTheme, baseDir, false, tx); styleErr != nil {
			panic(styleErr)
		}
		return
	}
}

func (p *framePipeline) routeLBFailure(lbNode *RenderNode, err error, scope lbScopeSpec, tx *presentRestartState, extraPurged *purgedFaultMeta) (recoveredRetry, needMainRestart bool, fatalErr error) {
	switch scope.kind {
	case lbScopeOverlay:
		return p.routeLBFailureOverlay(lbNode, err, scope, tx, extraPurged)
	case lbScopeFallback:
		return p.routeLBFailureFallback(lbNode, err, scope, tx, extraPurged)
	default:
		p.routeLBFailureMain(lbNode, err, tx, extraPurged)
		return true, false, nil
	}
}

func (p *framePipeline) routeLBFailureOverlay(lbNode *RenderNode, err error, scope lbScopeSpec, tx *presentRestartState, extraPurged *purgedFaultMeta) (recoveredRetry, needMainRestart bool, fatalErr error) {
	ovNode := scope.root
	ctx := scope.ovCtx
	curNode := lbNode.parentPtr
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
		if fbErr := p.recoverBoundaryTx(bn, routedErr, ctx.baseTheme, ctx.baseDir, tx, extraPurged); fbErr != nil {
			curNode = bn.parentPtr
			curErr = fbErr
			continue
		}
		if enclosingOverlay(bn) != ovNode {
			return false, true, nil
		}
		styleCtx := overlayInheritedCtxWithFallback(ovNode.overlayCold(), ctx.baseTheme, ctx.baseDir)
		_, needRestart, styleErr := p.runOverlayStylePhase(ovNode, styleCtx, tx, false)
		if styleErr != nil {
			panic(styleErr)
		}
		if needRestart {
			return false, true, nil
		}
		return true, false, nil
	}
}

func (p *framePipeline) routeLBFailureFallback(lbNode *RenderNode, err error, scope lbScopeSpec, tx *presentRestartState, extraPurged *purgedFaultMeta) (recoveredRetry, needMainRestart bool, fatalErr error) {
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
		if fbErr := p.recoverBoundaryTx(innerBN, routedErr, baseTheme, baseDir, tx, extraPurged); fbErr != nil {
			curNode = innerBN.parentPtr
			curErr = fbErr
			continue
		}
		if ov := enclosingOverlay(bn); ov != nil {
			if styleErr := p.runOverlayStylePhaseScoped(ov, bn, overlayInheritedCtx(ov.overlayCold(), p.tree), tx, false); styleErr != nil {
				return false, false, styleErr
			}
		} else if styleErr := p.runStylePhaseScoped(p.tree.rootNode(), bn, baseTheme, baseDir, false, tx); styleErr != nil {
			return false, false, styleErr
		}
		return true, false, nil
	}
}

func (p *framePipeline) buildSingleScopeLB(item lbWaveItem, scope lbScopeSpec, tx *presentRestartState) (builtOK, recoveredRetry, needMainRestart bool, fatalErr error) {
	lbNode := item.node
	lb := lbNode.layoutBuilderCold()
	t := p.tree
	if !p.verifyOnly && p.win != nil {
		p.win.input.ensurePreFrameSnapshots(t, p.now, true)
		p.win.ensurePreFrameFocusSnapshot(t)
	}
	oldChildren := slices.Clone(lbNode.children)
	localSt := newPhase1State(t)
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
	p.seedLBPhase1State(localSt, lbNode, tx)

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
	prevText := lb.childStyleCtx.textColor
	prevTheme := lb.childStyleCtx.theme
	if !lb.hasChildStyleCtx {
		prevText = ColorText
		prevTheme = baseTheme
	}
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
		t.replaceSingleChild(localSt, lbNode, bodyCx, el, parentMigrated, lbPath, prevText, prevTheme)
	}
	if t.app != nil && !t.app.isVerifyReadOnly() {
		t.app.withBuildPhase(t, runBuild)
	} else {
		runBuild()
	}
	if caught != nil {
		if isUncatchablePanic(caught) {
			panic(caught)
		}
		extraPurged := p.rollbackLayoutBuilderBuild(localSt, lbNode, oldChildren, scope, tx)
		recRetry, restart, fErr := p.routeLBFailure(lbNode, recoveredToError(caught), scope, tx, extraPurged)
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
		extraPurged := p.rollbackLayoutBuilderBuild(localSt, lbNode, oldChildren, scope, tx)
		recRetry, restart, fErr := p.routeLBFailure(lbNode, styleErr, scope, tx, extraPurged)
		return false, recRetry, restart, fErr
	}
	sub.commitRecord()
	subCommitted = true
	if p.verifyOnly && p.oracle != nil && p.oracle.tape != nil {
		p.oracle.tape.clearLBVerifyPending(t.makeNodeOracleLBKey(p.oracle, lbNode, ""))
	}
	if t.canRecordAnimState() {
		t.anim.setReconcileMoving(lbNode.id, rec.stillMoving)
	}

	p.commitLayoutBuilderLocalState(localSt, lbNode, tx)

	lb.lastConstraints = item.constraints
	lb.hasBuilt = true
	lb.needsBuild = false
	lb.subReconcileDirty = false
	lb.pendingParentMigrated = false
	tx.clearLBBlocked(lbNode.id, scope.scopeID)
	if scope.kind == lbScopeMain {
		tx.mainPostLayoutChanged = true
	}
	t.ids.dirty = true
	t.markDirty(lbNode, dirtyLayout|dirtyPaint|dirtySemantics|dirtySummary)
	lbNode.dirty &^= dirtyPostLayout | dirtyReconcile | subDirtyReconcile
	if len(pendingInner) > 0 {
		if postErr := p.resolveLBChildrenPostCommitRecovery(lbNode, childStyleCtx, baseTheme, baseDir, scope, tx, pendingInner); postErr != nil {
			recRetry, restart, fErr := p.routeLBFailure(lbNode, postErr, scope, tx, nil)
			return false, recRetry, restart, fErr
		}
	}
	clearSubDirtyStyleUpward(lbNode)
	if badNode, badErr := p.claimLayoutBuilderHandles(lbNode, tx); badErr != nil {
		recRetry, restart, fErr := p.routeLBFailure(badNode, badErr, scope, tx, nil)
		return false, recRetry, restart, fErr
	}
	return true, false, false, nil
}

func (p *framePipeline) buildPath2ScopeLB(item lbWaveItem, scope lbScopeSpec, tx *presentRestartState) (mutatedLayout, recoveredRetry, needMainRestart bool, fatalErr error) {
	lbNode := item.node
	lb := lbNode.layoutBuilderCold()
	t := p.tree
	if !p.verifyOnly && p.win != nil {
		p.win.input.ensurePreFrameSnapshots(t, p.now, true)
		p.win.ensurePreFrameFocusSnapshot(t)
	}
	oldChildren := slices.Clone(lbNode.children)
	localSt := newPhase1State(t)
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
	p.seedLBPhase1State(localSt, lbNode, tx)

	var caught any
	var lbPath string
	if localSt.oracle != nil {
		lbPath = canonicalPathOfNode(lbNode)
	}
	prevText := lb.childStyleCtx.textColor
	prevTheme := lb.childStyleCtx.theme
	if !lb.hasChildStyleCtx {
		prevText = ColorText
		prevTheme = baseTheme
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
		t.reconcileExistingSubtree(localSt, lbNode, bodyCx, lbPath, prevText, prevTheme)
	}
	if t.app != nil && !t.app.isVerifyReadOnly() {
		t.app.withBuildPhase(t, runPath2)
	} else {
		runPath2()
	}
	if caught != nil {
		if isUncatchablePanic(caught) {
			panic(caught)
		}
		extraPurged := p.rollbackLayoutBuilderBuild(localSt, lbNode, oldChildren, scope, tx)
		recRetry, restart, fErr := p.routeLBFailure(lbNode, recoveredToError(caught), scope, tx, extraPurged)
		return false, recRetry, restart, fErr
	}

	childStyleCtx := lb.childStyleCtx
	if !lb.hasChildStyleCtx {
		childStyleCtx = baseInheritedStyleCtx(baseTheme, baseDir)
	}
	pendingInner, styleErr := p.resolveLBChildrenStylePreCommit(lbNode, childStyleCtx, 0)
	if styleErr != nil {
		extraPurged := p.rollbackLayoutBuilderBuild(localSt, lbNode, oldChildren, scope, tx)
		recRetry, restart, fErr := p.routeLBFailure(lbNode, styleErr, scope, tx, extraPurged)
		return false, recRetry, restart, fErr
	}

	p.commitLayoutBuilderLocalState(localSt, lbNode, tx)
	lb.subReconcileDirty = false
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
		if postErr := p.resolveLBChildrenPostCommitRecovery(lbNode, childStyleCtx, baseTheme, baseDir, scope, tx, pendingInner); postErr != nil {
			recRetry, restart, fErr := p.routeLBFailure(lbNode, postErr, scope, tx, nil)
			return false, recRetry, restart, fErr
		}
	}
	clearSubDirtyStyleUpward(lbNode)
	if badNode, badErr := p.claimLayoutBuilderHandles(lbNode, tx); badErr != nil {
		recRetry, restart, fErr := p.routeLBFailure(badNode, badErr, scope, tx, nil)
		return false, recRetry, restart, fErr
	}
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

func (p *framePipeline) unmountNilLBChildren(item lbWaveItem, scope lbScopeSpec, tx *presentRestartState) bool {
	lbNode := item.node
	lb := lbNode.layoutBuilderCold()
	t := p.tree
	if !p.verifyOnly && p.win != nil {
		p.win.input.ensurePreFrameSnapshots(t, p.now, true)
		p.win.ensurePreFrameFocusSnapshot(t)
	}
	oldChildren := slices.Clone(lbNode.children)
	localSt := newPhase1State(t)
	for _, ch := range oldChildren {
		localSt.queueSubtreeDetach(ch)
	}
	lbNode.children = nil
	if lbNode.cold != nil && lbNode.cold.buildSub != nil {
		lbNode.cold.buildSub.clearDeps()
		lbNode.cold.buildSub.state = computedClean
	}
	if t.canRecordAnimState() {
		t.anim.setReconcileMoving(lbNode.id, false)
	}
	p.commitLayoutBuilderLocalState(localSt, lbNode, tx)
	if item.allowPath1 {
		lb.lastConstraints = item.constraints
		lb.hasBuilt = true
	}
	lb.needsBuild = false
	lb.subReconcileDirty = false
	lb.pendingParentMigrated = false
	lb.lastDiagCode = lbDiagNone
	tx.clearLBBlocked(lbNode.id, scope.scopeID)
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
		if len(p.lb.styleSkip) > 0 {
			clear(p.lb.styleSkip)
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
		if p.lb.styleSkip == nil {
			p.lb.styleSkip = make(map[NodeID]struct{})
		}
		p.lb.styleSkip[innerBN.id] = struct{}{}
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
		fbErr := p.recoverBoundaryTx(curBN, curErr, baseTheme, baseDir, tx, nil)
		if fbErr == nil {
			return curBN, nil
		}
		curBN, curErr = p.findEnclosingBoundary(curBN.parentPtr, lbNode, fbErr)
	}
}

func (p *framePipeline) resolveLBChildrenPostCommitRecovery(
	lbNode *RenderNode,
	childStyleCtx inheritedStyleCtx,
	baseTheme *Theme,
	baseDir LayoutDirection,
	scope lbScopeSpec,
	tx *presentRestartState,
	pending []pendingLBStyleRecovery,
) error {
	for _, pr := range pending {
		if pr.bn == nil || pr.bn.flags&flagDead != 0 || isFailedErrorBoundary(pr.bn) {
			continue
		}
		_, escapeErr := p.recoverLBInnerBoundaryChain(lbNode, pr.bn, pr.err, baseTheme, baseDir, scope, tx)
		if escapeErr != nil {
			return escapeErr
		}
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
		_, escapeErr := p.recoverLBInnerBoundaryChain(lbNode, innerBN, routedErr, baseTheme, baseDir, scope, tx)
		if escapeErr != nil {
			return escapeErr
		}
	}
}

func (p *framePipeline) settleLayoutBuildersInScope(scope lbScopeSpec, tx *presentRestartState) lbWaveResult {
	s := &p.lb
	s.resetWave()
	s.wavePendingActive = true
	defer func() { s.wavePendingActive = false }()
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
		settled = true
		return res
	}
}

func (p *framePipeline) runMainLayoutWithBuildersTx(root *RenderNode, width, height, scale float32, tx *presentRestartState) {
	localTx := false
	if tx == nil {
		localTx = true
		tx = &presentRestartState{
			width:     width,
			height:    height,
			scale:     scale,
			baseTheme: p.tree.app.Theme(),
			baseDir:   p.tree.effectiveLayoutDir(),
		}
	}
	defer func() {
		if localTx {
			if err := p.commitLiveHandles(); err != nil {
				panic(err)
			}
		}
	}()
	if p.handleIndex.open {
		p.handleIndex.cur.clear()
		p.handleIndex.sealed.clear()
		p.handleIndex.mainSealed = false
	}
	p.tree.nodeErrors = p.tree.nodeErrors[:0]
	p.layoutScale = scale
	scope := lbScopeSpec{
		kind:       lbScopeMain,
		scopeID:    0,
		root:       root,
		limitEpoch: &p.lb.mainLBLimitEpoch,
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
	p.lastPhysW, p.lastPhysH = p.physWidth, p.physHeight
	p.counters.Layouts++
	if !res.hasUnsettledLayoutMutation {
		clearLayoutDirty(root)
	}
}

func (p *framePipeline) computeFallbackLayoutWithBuilders(
	bn *RenderNode,
	targetRect Rect,
	scale float32,
	tx *presentRestartState,
) (fbLID layout.NodeID, didReset bool, err error) {
	localTx := false
	if tx == nil {
		localTx = true
		tx = &presentRestartState{
			width:     targetRect.Width,
			height:    targetRect.Height,
			scale:     p.layoutScale,
			baseTheme: p.tree.app.Theme(),
			baseDir:   p.tree.effectiveLayoutDir(),
		}
	}
	defer func() {
		if !localTx {
			return
		}
		if commitErr := p.commitLiveHandles(); err == nil && commitErr != nil {
			err = commitErr
		}
	}()
	scope := lbScopeSpec{
		kind:       lbScopeFallback,
		scopeID:    bn.id,
		root:       bn,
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
		if rErr := p.recoverFallbackLayoutPanic(bn, pep, tx); rErr != nil {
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

func (p *framePipeline) recoverFallbackLayoutPanic(bn *RenderNode, pep *phaseErrorPanic, tx *presentRestartState) error {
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
		if fbErr := p.recoverBoundaryTx(innerBN, routedErr, p.tree.app.Theme(), p.tree.effectiveLayoutDir(), tx, nil); fbErr != nil {
			curNode = innerBN.parentPtr
			curErr = fbErr
			continue
		}
		if ov := enclosingOverlay(bn); ov != nil {
			if styleErr := p.runOverlayStylePhaseScoped(ov, bn, overlayInheritedCtx(ov.overlayCold(), p.tree), tx, false); styleErr != nil {
				return styleErr
			}
		} else if styleErr := p.runStylePhaseScoped(p.tree.rootNode(), bn, p.tree.app.Theme(), p.tree.effectiveLayoutDir(), false, tx); styleErr != nil {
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
		if fbErr := p.recoverBoundaryTx(bn, routedErr, p.tree.app.Theme(), p.tree.effectiveLayoutDir(), tx, nil); fbErr != nil {
			curNode = bn.parentPtr
			curErr = fbErr
			continue
		}
		if styleErr := p.runStylePhaseScoped(p.tree.rootNode(), nil, p.tree.app.Theme(), p.tree.effectiveLayoutDir(), false, tx); styleErr != nil {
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

func overlaySubtreeHasLB(ovNode *RenderNode) bool {
	if ovNode == nil {
		return false
	}
	var walk func(n *RenderNode) bool
	walk = func(n *RenderNode) bool {
		if n == nil || n.flags&flagDead != 0 || n.isLayerBoundaryHost() {
			return false
		}
		if n.isLayoutBuilder() {
			return true
		}
		for _, ch := range n.children {
			if walk(ch) {
				return true
			}
		}
		return false
	}
	for _, ch := range overlayContentChildren(ovNode) {
		if walk(ch) {
			return true
		}
	}
	return false
}

func (p *framePipeline) layoutAndPlaceOverlayWithBuilders(
	ovNode *RenderNode,
	ov *overlayCold,
	anchor anchorGeometry,
	s *overlayScratch,
	ctx overlayRunCtx,
	tx *presentRestartState,
) overlayLayoutResult {
	localTx := false
	if tx == nil {
		localTx = true
		tx = &presentRestartState{
			width:     ctx.width,
			height:    ctx.height,
			scale:     ctx.scale,
			baseTheme: ctx.baseTheme,
			baseDir:   ctx.baseDir,
		}
	}
	defer func() {
		if localTx {
			if err := p.commitLiveHandles(); err != nil {
				panic(err)
			}
		}
	}()
	prevScale := p.layoutScale
	p.layoutScale = ctx.scale
	defer func() {
		p.layoutScale = prevScale
	}()
	ov.anchorHostOverlay = anchor.hostOverlay
	trigger, inheritBesideFlip := p.overlayTriggerAndFlip(ov, anchor)
	safeBox := overlaySafeBoxForCtx(&ctx, ov.spec.viewportInset)
	scope := lbScopeSpec{
		kind:       lbScopeOverlay,
		scopeID:    ovNode.id,
		root:       ovNode,
		ovCtx:      ctx,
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
		matchMinW, rawStyle := p.computeOverlayMatchMinWidth(ov, visRoot, safeBox.x.layoutAvail, trigger)
		lastRawStyle = rawStyle
		rootLID, pep, compErr := p.computeOverlayLayoutSafe(visRoot, matchMinW, safeBox.x.layoutAvail, safeBox.y.layoutAvail, ctx.scale)
		if pep != nil {
			p.resetLayoutTreeForRecovery()
			p.recoverBoundaryCascadeTx(p.tree.arena.resolve(pep.nodeID), pep.err, ctx.baseTheme, ctx.baseDir, tx, nil)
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
	return p.finishComputedOverlayPlacement(ovNode, ov, anchor, lastVisRoot, res.fbLID, trigger, inheritBesideFlip, lastRawStyle, res.compErr, ctx, safeBox, res.hasUnsettledLayoutMutation)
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
	safeBox overlaySafeBox,
	keepLayoutDirty bool,
) overlayLayoutResult {
	var res overlayLayoutResult
	ov.layoutErr = compErr
	ov.lastMatchSig = overlayMatchSig{
		enabled:      ov.spec.matchWidth,
		triggerWidth: trigger.Width,
		safeWidth:    safeBox.x.layoutAvail,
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
	switch anchor.kind {
	case anchorViewportAlign:
		panelRect = computeViewportAlignedPlacement(ov.spec.viewportAlign, panelSize, safeBox, anchor.dir, ctx.scale)
	case anchorModalViewportCenter:
		panelRect = computeViewportAlignedPlacement(OverlayViewportCenter, panelSize, safeBox, anchor.dir, ctx.scale)
	default:
		panelRect, flipH, flipV = computeOverlayPlacement(
			ov.spec.placement,
			trigger,
			panelSize,
			ov.spec.gap,
			anchor.dir,
			safeBox,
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
