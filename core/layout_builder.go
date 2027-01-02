package core

import (
	"errors"
	"math"
	"slices"
	"time"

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

// BoxConstraints describes the width and height bounds offered to a
// LayoutBuilder content box, in logical pixels.
//
// An axis is tight when Min == Max. Its size is then set from outside: the
// content box has that size, and larger content overflows it. Otherwise Max is
// the space left by the limits of the ancestors and by the siblings that cannot
// flex. It is a soft limit, as an automatic minimum size lets content exceed it.
// MaxWidth and MaxHeight are +Inf when nothing limits the axis.
//
// When no space is left, Max equals Min, which is zero unless the builder's
// style sets a minimum. Such an axis counts as tight although content can still
// enlarge the box, so handle a Max of zero before dividing by it.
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
	minW, maxW := normalizeConstraintAxis(float32(obs.MinWidth), float32(obs.MaxWidth))
	minH, maxH := normalizeConstraintAxis(float32(obs.MinHeight), float32(obs.MaxHeight))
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

// lbWork is what one LayoutBuilder has to do next.
type lbWork uint8

const (
	lbWorkNone       lbWork = iota
	lbWorkAbsorb            // nothing can run, but dirtyPostLayout has to be cleared
	lbWorkNilUnmount        // the builder is gone, its children are not
	lbWorkPath2             // reconcile the existing children
	lbWorkResize            // Path 1 only because the constraints changed
	lbWorkPath1             // Path 1 with new input
)

// lbWorkInput holds what classifyLBNodeWork cannot read from the builder itself.
type lbWorkInput struct {
	allowPath1     bool
	layoutFailed   bool
	hasConstraints bool
	constraints    BoxConstraints
	subNeedsRun    bool
	subReconcile   bool
	reconciled     bool
	depth          int
	block          lbBlockedRecord
}

type lbWaveItem struct {
	node        *RenderNode
	constraints BoxConstraints
	depth       int
	work        lbWork
	allowPath1  bool
}

type lbPipelineState struct {
	wave      []lbWaveItem
	styleSkip map[NodeID]struct{}
	// limitEpochs records the latest frame in which each scope hit
	// maxLayoutBuilderScopeIters, keyed by lbScopeSpec.scopeID (0 is the main tree).
	limitEpochs map[NodeID]uint64
	frameEpoch  uint64
}

// advanceFrameEpoch starts a frame and drops limit records too old to silence a
// repeated diagnostic.
func (s *lbPipelineState) advanceFrameEpoch() {
	s.frameEpoch++
	for id, epoch := range s.limitEpochs {
		if epoch+1 < s.frameEpoch {
			delete(s.limitEpochs, id)
		}
	}
}

func (s *lbPipelineState) resetWave() {
	if cap(s.wave) > lbWaveScratchRetainCap {
		s.wave = nil
	} else {
		clear(s.wave)
		s.wave = s.wave[:0]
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
	if childCtx.hidden {
		lb.needsBuild = true
		n.dirty &^= dirtyPostLayout
	}
	if (!wasReady && !lb.hasBuilt) || (wasHidden && !childCtx.hidden) {
		lb.needsBuild = true
		p.tree.markDirty(n, dirtyPostLayout)
	}
}

func isNilDeadOrLayerBoundaryHost(n *RenderNode) bool {
	return n == nil || n.flags&flagDead != 0 || n.isLayerBoundaryHost()
}

// lbPath1Allowed narrows allow to content that is neither hidden nor collapsed.
func lbPath1Allowed(t *treeStore, n *RenderNode, allow bool) bool {
	return allow && n.flags&flagStyleHidden == 0 &&
		(n.layoutID == invalidLayoutID || !t.layout.Collapsed(n.layoutID))
}

func observedBoxConstraints(t *treeStore, n *RenderNode) (BoxConstraints, bool) {
	if n.layoutID == invalidLayoutID {
		return BoxConstraints{}, false
	}
	obs := t.layout.ObservedConstraints(n.layoutID)
	return boxConstraintsFromObserved(obs), obs.Active
}

// classifyLBNodeWork is the one place that decides what a LayoutBuilder has to do. It
// only reads; callers evaluate subscriptions first and apply the side effects.
func classifyLBNodeWork(n *RenderNode, lb *layoutBuilderCold, in lbWorkInput) lbWork {
	if lb.buildFn == nil && len(n.children) > 0 {
		return lbWorkNilUnmount
	}
	triggered := n.dirty&dirtyPostLayout != 0
	if in.allowPath1 {
		newInput := in.subNeedsRun || lb.pendingParentMigrated
		settled := lb.lastConstraints
		switch {
		case in.block.inheritedFreeze:
			// Blocked in an earlier frame: wait for the input that blocked it to change.
			newInput = newInput || in.subReconcile || in.reconciled || lb.needsBuild ||
				in.block.code == lbDiagMaxDepth && in.depth <= maxLayoutBuilderNestingDepth
			settled = in.block.constraints
		case in.layoutFailed || in.block.code != lbDiagNone:
			// needsBuild may only record that this frame could not build, so it must not
			// cause another attempt here.
			newInput = newInput || triggered
			settled = in.constraints
		default:
			newInput = newInput || triggered || lb.needsBuild || !lb.hasBuilt
		}
		if newInput {
			return lbWorkPath1
		}
		if in.hasConstraints && in.constraints != settled {
			return lbWorkResize
		}
	}
	if in.subReconcile && len(n.children) > 0 {
		return lbWorkPath2
	}
	if triggered {
		return lbWorkAbsorb
	}
	return lbWorkNone
}

// probeLBNodeWork classifies n outside a wave, where only the state kept from earlier
// frames matters.
func probeLBNodeWork(t *treeStore, n *RenderNode, depth int, allowPath1, subNeedsRun, subReconcile bool) lbWork {
	lb := n.layoutBuilderCold()
	in := lbWorkInput{
		allowPath1:   allowPath1,
		subNeedsRun:  subNeedsRun,
		subReconcile: subReconcile,
		depth:        depth,
	}
	if lb.lastFrameBlocked != lbDiagNone {
		in.block = lbBlockedRecord{code: lb.lastFrameBlocked, constraints: lb.blockedConstraints, inheritedFreeze: true}
	}
	if allowPath1 {
		in.constraints, in.hasConstraints = observedBoxConstraints(t, n)
	}
	return classifyLBNodeWork(n, lb, in)
}

func resolvePostLayoutLogicalWorkScoped(t *treeStore, n *RenderNode, depth int, allowPath1 bool) bool {
	if n == nil || n.flags&flagDead != 0 || n.isOverlayHost() {
		return false
	}
	if n.kind == kindErrorBoundary {
		return true
	}
	if n.kind == kindVirtualScroll {
		return n.dirty&dirtyPostLayout != 0 || resolveVirtualScrollRowsLogicalWork(t, n)
	}
	allowPath1 = lbPath1Allowed(t, n, allowPath1)
	if n.isLayoutBuilder() {
		depth++
		subNeedsRun := allowPath1 && nodeBuildSubNeedsRunSafe(n, t.app)
		if probeLBNodeWork(t, n, depth, allowPath1, subNeedsRun, false) != lbWorkNone {
			return true
		}
		if lb := n.layoutBuilderCold(); lb.subReconcileDirty {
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
		if ch.skipMainLayer() {
			continue
		}
		if ch.dirty&(dirtyPostLayout|subDirtyPostLayout) != 0 && resolvePostLayoutLogicalWorkScoped(t, ch, depth, allowPath1) {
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
	if lb == nil || lb.lastDiagCode == code {
		return
	}
	lb.lastDiagCode = code
	if p.verifyOnly {
		return
	}
	p.reportLBDiagnostic(err)
}

func (p *framePipeline) reportLBScopeLimitDiagnostic(scope lbScopeSpec) {
	prev := p.lb.limitEpochs[scope.scopeID]
	if p.lb.limitEpochs == nil {
		p.lb.limitEpochs = make(map[NodeID]uint64)
	}
	p.lb.limitEpochs[scope.scopeID] = p.lb.frameEpoch
	if p.verifyOnly {
		return
	}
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
	if n.isLayerBoundaryHost() {
		return
	}
	if isNestedFailedFallbackBoundary(n, scope) {
		return
	}
	if n.flags&(flagStyleHidden|flagCollapsed) != 0 {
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
				lb.lastDiagCode = lbDiagNone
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

// lbActiveBlock returns the block that still holds n. A block set in this frame ends
// once the constraints differ from the blocked ones.
func (p *framePipeline) lbActiveBlock(n *RenderNode, lb *layoutBuilderCold, constraints BoxConstraints, scope lbScopeSpec, tx *presentRestartState) lbBlockedRecord {
	if rec, blocked := tx.getLBBlocked(n.id, scope.scopeID); blocked {
		if rec.inheritedFreeze || rec.constraints == constraints {
			return rec
		}
		tx.clearLBBlocked(n.id, scope.scopeID)
		return lbBlockedRecord{}
	}
	if lb.lastFrameBlocked != lbDiagNone && tx.lbNodeRoundCount(n.id) == 0 {
		return lbBlockedRecord{code: lb.lastFrameBlocked, constraints: lb.blockedConstraints, inheritedFreeze: true}
	}
	return lbBlockedRecord{}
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
	defer func() {
		if r := recover(); r != nil {
			if scope.kind != lbScopeVirtualRow || !isUncatchablePanic(r) || scope.failure == nil {
				panic(r)
			}
			extraPurged := p.rollbackLayoutBuilderBuild(localSt, lbNode, oldChildren, scope, tx)
			*scope.failure = &virtualRowStep2Failure{failedNodeID: lbNode.id, caught: r, extraPurged: extraPurged}
			builtOK, recoveredRetry, needMainRestart, fatalErr = false, false, true, nil
		}
	}()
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
	p.setLBReconcileAnimation(lbNode.id, rec.stillMoving, rec.delayWakeAt)
	var extraPurged *purgedFaultMeta
	if len(pendingInner) > 0 {
		extraPurged = collectLBBuildPurgedFaultMeta(localSt, lbNode, oldChildren, true)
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
		if postErr := p.resolveLBChildrenPostCommitRecovery(lbNode, childStyleCtx, baseTheme, baseDir, tx, pendingInner); postErr != nil {
			recRetry, restart, fErr := p.routeLBFailure(lbNode, postErr, scope, tx, extraPurged)
			return false, recRetry, restart, fErr
		}
	}
	clearSubDirtyStyleUpward(lbNode)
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
	defer func() {
		if r := recover(); r != nil {
			if scope.kind != lbScopeVirtualRow || !isUncatchablePanic(r) || scope.failure == nil {
				panic(r)
			}
			extraPurged := p.rollbackLayoutBuilderBuild(localSt, lbNode, oldChildren, scope, tx)
			*scope.failure = &virtualRowStep2Failure{failedNodeID: lbNode.id, caught: r, extraPurged: extraPurged}
			mutatedLayout, recoveredRetry, needMainRestart, fatalErr = false, false, true, nil
		}
	}()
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

	var extraPurged *purgedFaultMeta
	if len(pendingInner) > 0 {
		extraPurged = collectLBBuildPurgedFaultMeta(localSt, lbNode, oldChildren, true)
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
		if postErr := p.resolveLBChildrenPostCommitRecovery(lbNode, childStyleCtx, baseTheme, baseDir, tx, pendingInner); postErr != nil {
			recRetry, restart, fErr := p.routeLBFailure(lbNode, postErr, scope, tx, extraPurged)
			return false, recRetry, restart, fErr
		}
	}
	clearSubDirtyStyleUpward(lbNode)
	return item.allowPath1 || slices.ContainsFunc(lbNode.children, rowSubtreeHasLB), false, false, nil
}

func (p *framePipeline) setLBReconcileAnimation(id NodeID, moving bool, delayWakeAt time.Time) {
	if !p.tree.canRecordAnimState() {
		return
	}
	p.tree.anim.setReconcileMoving(id, moving)
	p.tree.anim.setDelayWake(id, delaySlotReconcile, delayWakeAt)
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
		if cur.isLayerBoundaryHost() {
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
	p.setLBReconcileAnimation(lbNode.id, false, time.Time{})
	p.commitLayoutBuilderLocalState(localSt, lbNode, tx)
	if item.allowPath1 {
		lb.lastConstraints = item.constraints
		lb.hasBuilt = true
	}
	lb.needsBuild = !item.allowPath1 // a hidden builder stays pending until it is shown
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
	tx *presentRestartState,
) error {
	curBN := startBN
	curErr := startErr
	for {
		if curBN == nil {
			return curErr
		}
		if p.frameRecoveryRounds >= maxErrorRecoveryRounds {
			return p.collectFailedAncestors(curBN.parentPtr, lbNode, curErr)
		}
		p.frameRecoveryRounds++
		fbErr := p.recoverBoundaryTx(curBN, curErr, baseTheme, baseDir, tx, nil)
		if fbErr == nil {
			return nil
		}
		curBN, curErr = p.findEnclosingBoundary(curBN.parentPtr, lbNode, fbErr)
	}
}

func (p *framePipeline) resolveLBChildrenPostCommitRecovery(
	lbNode *RenderNode,
	childStyleCtx inheritedStyleCtx,
	baseTheme *Theme,
	baseDir LayoutDirection,
	tx *presentRestartState,
	pending []pendingLBStyleRecovery,
) error {
	for _, pr := range pending {
		if pr.bn == nil || pr.bn.flags&flagDead != 0 || isFailedErrorBoundary(pr.bn) {
			continue
		}
		escapeErr := p.recoverLBInnerBoundaryChain(lbNode, pr.bn, pr.err, baseTheme, baseDir, tx)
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
		escapeErr := p.recoverLBInnerBoundaryChain(lbNode, innerBN, routedErr, baseTheme, baseDir, tx)
		if escapeErr != nil {
			return escapeErr
		}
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
	p.layoutScale = scale
	scope := lbScopeSpec{
		kind:    lbScopeMain,
		scopeID: 0,
		root:    root,
	}
	res := p.runLayoutBuilderScopeLoop(scope, tx, func() lbComputeOutcome {
		p.tree.nodeErrors = p.tree.nodeErrors[:0]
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
		return lbComputeOutcome{compErr: compErr, computedVisible: true, noLayout: compErr != nil}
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
		kind:    lbScopeFallback,
		scopeID: bn.id,
		root:    bn,
	}
	var fatalErr error
	res := p.runLayoutBuilderScopeLoop(scope, tx, func() lbComputeOutcome {
		lid := p.syncLayoutTree(bn)
		if lid == invalidLayoutID {
			return lbComputeOutcome{fbLID: invalidLayoutID}
		}
		pep, compErr := p.computeSubtreeLayoutSafe(lid, targetRect, scale)
		if pep == nil && compErr == nil {
			return lbComputeOutcome{fbLID: lid, computedVisible: true}
		}
		if pep == nil {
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
	// Builders that stop at the scope limit leave fbLID out of date. The caller restarts
	// the frame for it exactly as it does after a reset.
	return res.fbLID, res.didReset || res.hasUnsettledLayoutMutation, nil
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
		v64 := (float64(rawStyle.MinSize.Width.Value) * float64(viewWidth)) / 100
		rawMinW = float32(min(v64, math.MaxFloat32))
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
		return slices.ContainsFunc(n.children, walk)
	}
	return slices.ContainsFunc(overlayContentChildren(ovNode), walk)
}

func (p *framePipeline) layoutAndPlaceOverlayWithBuilders(
	ovNode *RenderNode,
	ov *overlayCold,
	anchor anchorGeometry,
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
		kind:    lbScopeOverlay,
		scopeID: ovNode.id,
		root:    ovNode,
		ovCtx:   ctx,
	}
	var lastVisRoot *RenderNode
	var lastRawStyle layout.Style
	res := p.runLayoutBuilderScopeLoop(scope, tx, func() lbComputeOutcome {
		visRoot := firstLayoutVisualChildNode(ovNode)
		lastVisRoot = visRoot
		if visRoot == nil {
			return lbComputeOutcome{fbLID: invalidLayoutID, noLayout: true}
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
			noLayout:        rootLID == invalidLayoutID || compErr != nil,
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
