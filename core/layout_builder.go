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

var errLayoutBuilderIterationLimit = errors.New("core: LayoutBuilder exceeded iteration limit")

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
	lastConstraints       BoxConstraints
	hasBuilt              bool
	pendingParentMigrated bool
	childStyleCtx         inheritedStyleCtx
	hasChildStyleCtx      bool
	lastFrameBlocked      bool
	blockedConstraints    BoxConstraints
	diag                  lbDiagKind
}

type lbWaveItem struct {
	node        *RenderNode
	constraints BoxConstraints
	depth       int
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

func (s *lbFrameScratch) purgeSubtree(roots []*RenderNode, excludeID NodeID) {
	var walk func(n *RenderNode)
	walk = func(n *RenderNode) {
		if n == nil || n.flags&flagDead != 0 || n.id == excludeID {
			return
		}
		s.purgeNode(n)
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
		if t.arena.resolve(id) != nil {
			t.globalKeys[sgk] = id
		}
	}
	clear(st.stagedGKDeletes)
	clear(st.stagedGKUpserts)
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

	t.applyNodeCommon(st, node, rc, elem.ref, elem.private, elem.disabled, false, nil, migrated)
	if created {
		t.markDirty(node, dirtyStyle|dirtyLayout|dirtyPaint|dirtySemantics|dirtySummary|dirtyPostLayout)
	} else if hadPrevFn || elem.build != nil || migrated || rc.parentMigrated {
		t.markDirty(node, dirtyPostLayout)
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
	if !wasReady || (wasHidden && !childCtx.hidden) {
		p.tree.markDirty(n, dirtyPostLayout)
	}
}

func resolvePostLayoutLogicalWork(t *treeStore, n *RenderNode) bool {
	if n == nil || n.flags&flagDead != 0 || n.isOverlayHost() {
		return false
	}
	if n.isLayoutBuilder() && n.flags&(flagStyleHidden|flagCollapsed) == 0 {
		lb := n.layoutBuilderCold()
		if n.dirty&dirtyPostLayout != 0 || lb == nil || !lb.hasBuilt || lb.pendingParentMigrated || nodeBuildSubNeedsRunSafe(n, t.app) {
			return true
		}
	}
	if n.dirty&subDirtyPostLayout == 0 {
		return false
	}
	for _, ch := range n.children {
		if ch == nil || ch.flags&flagDead != 0 || ch.isOverlayHost() {
			continue
		}
		if ch.dirty&(dirtyPostLayout|subDirtyPostLayout) != 0 && resolvePostLayoutLogicalWork(t, ch) {
			return true
		}
	}
	n.dirty &^= subDirtyPostLayout
	return false
}

func (st *presentRestartState) recordLBBlocked(id NodeID, c BoxConstraints) {
	if st == nil || !id.Valid() {
		return
	}
	if st.lbBlocked == nil {
		st.lbBlocked = make(map[NodeID]BoxConstraints)
	}
	st.lbBlocked[id] = c
}

func (st *presentRestartState) recordLBUnfrozen(id NodeID) {
	if st == nil || !id.Valid() {
		return
	}
	if st.lbUnfrozen == nil {
		st.lbUnfrozen = make(map[NodeID]struct{})
	}
	st.lbUnfrozen[id] = struct{}{}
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

func (p *framePipeline) projectLBBlockedState(tx *presentRestartState) {
	if tx == nil || p.tree == nil {
		return
	}
	for id, bc := range tx.lbBlocked {
		n := p.tree.arena.resolve(id)
		if n == nil || n.flags&(flagStyleHidden|flagCollapsed) != 0 {
			continue
		}
		if lb := n.layoutBuilderCold(); lb != nil {
			lb.lastFrameBlocked = true
			lb.blockedConstraints = bc
		}
	}
	for id := range tx.lbUnfrozen {
		if _, stillBlocked := tx.lbBlocked[id]; stillBlocked {
			continue
		}
		n := p.tree.arena.resolve(id)
		if n == nil || n.flags&(flagStyleHidden|flagCollapsed) != 0 {
			continue
		}
		if lb := n.layoutBuilderCold(); lb != nil {
			lb.lastFrameBlocked = false
			lb.blockedConstraints = BoxConstraints{}
		}
	}
	if tx.lbBlocked != nil {
		clear(tx.lbBlocked)
	}
	if tx.lbUnfrozen != nil {
		clear(tx.lbUnfrozen)
	}
}

func lbNeedsBuild(n *RenderNode, lb *layoutBuilderCold, nextC BoxConstraints, app *App) bool {
	if lb == nil {
		return false
	}
	explicitTrigger := n.dirty&dirtyPostLayout != 0 || lb.pendingParentMigrated || nodeBuildSubNeedsRunSafe(n, app)
	if lb.lastFrameBlocked {
		return explicitTrigger || nextC != lb.blockedConstraints
	}
	return explicitTrigger || !lb.hasBuilt || lb.lastConstraints != nextC
}

type lbWaveResult struct {
	rebuilt        bool
	recoveredRetry bool
}

func (p *framePipeline) collectMainLBWave(n *RenderNode, depth int, s *lbFrameScratch) {
	if n == nil || n.flags&(flagDead|flagStyleHidden|flagCollapsed) != 0 || n.isOverlayHost() {
		return
	}
	if n.isLayoutBuilder() {
		lb := n.layoutBuilderCold()
		if lb == nil || n.layoutID == invalidLayoutID || p.tree.layout.Collapsed(n.layoutID) {
			return
		}
		obs := p.tree.layout.ObservedConstraints(n.layoutID)
		if !obs.Active {
			return
		}
		nextC := boxConstraintsFromObserved(obs)
		nextDepth := depth + 1
		if lbNeedsBuild(n, lb, nextC, p.tree.app) {
			s.wave = append(s.wave, lbWaveItem{node: n, constraints: nextC, depth: nextDepth})
			if s.waveSet == nil {
				s.waveSet = make(map[NodeID]struct{})
			}
			s.waveSet[n.id] = struct{}{}
			return
		}
		n.dirty &^= dirtyPostLayout
		depth = nextDepth
	}
	for _, ch := range n.children {
		p.collectMainLBWave(ch, depth, s)
	}
}

func (p *framePipeline) collectExternalMainOwnership(root *RenderNode, s *lbFrameScratch, tx *presentRestartState) {
	if tx != nil {
		for gk := range tx.tombstoneGKs {
			if s.extGKs == nil {
				s.extGKs = make(map[GlobalKey]NodeID)
			}
			s.extGKs[gk] = 0
		}
	}
	var walk func(n *RenderNode)
	walk = func(n *RenderNode) {
		if n == nil || n.flags&flagDead != 0 || n.isOverlayHost() {
			return
		}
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
		if _, inWave := s.waveSet[n.id]; inWave {
			return
		}
		for _, ch := range n.children {
			walk(ch)
		}
	}
	walk(root)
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

func (p *framePipeline) recordLBExternalOwnership(localSt *phase1State, s *lbFrameScratch, tx *presentRestartState) {
	t := p.tree
	for gk, id := range localSt.seenGlobalKeys {
		if id == 0 {
			tx.recordTombstone(gk)
			if s.extGKs == nil {
				s.extGKs = make(map[GlobalKey]NodeID)
			}
			s.extGKs[gk] = 0
			continue
		}
		if _, active := localSt.activeNodes[id]; active {
			if s.extGKs == nil {
				s.extGKs = make(map[GlobalKey]NodeID)
			}
			s.extGKs[gk] = id
		}
	}
	for r, id := range localSt.seenRefs {
		if t.arena.resolve(id) != nil {
			if s.extRefs == nil {
				s.extRefs = make(map[*Ref]NodeID)
			}
			s.extRefs[r] = id
		}
	}
	for os, id := range localSt.seenOverflowStates {
		if t.arena.resolve(id) != nil {
			if s.extOverflowStates == nil {
				s.extOverflowStates = make(map[*OverflowState]NodeID)
			}
			s.extOverflowStates[os] = id
		}
	}
	for ts, id := range localSt.seenTextStates {
		if t.arena.resolve(id) != nil {
			if s.extTextStates == nil {
				s.extTextStates = make(map[*TextFieldState]NodeID)
			}
			s.extTextStates[ts] = id
		}
	}
	for c, id := range localSt.seenScrollControllers {
		if t.arena.resolve(id) != nil {
			if s.extScrollControllers == nil {
				s.extScrollControllers = make(map[*ScrollController]NodeID)
			}
			s.extScrollControllers[c] = id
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

func (p *framePipeline) rollbackLayoutBuilderBuild(localSt *phase1State, lbNode *RenderNode, oldChildren []*RenderNode, s *lbFrameScratch, tx *presentRestartState) {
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
	if s != nil {
		s.purgeSubtree(oldChildren, lbNode.id)
		s.purgeSubtree(inactiveDetached, lbNode.id)
		s.purgeSubtree(localSt.claimedOrder, lbNode.id)
	}
	for gk, id := range localSt.seenGlobalKeys {
		if id == 0 {
			tx.recordTombstone(gk)
		}
	}
	recordLBSubtreeTombstones(oldChildren, lbNode.id, tx)
	recordLBSubtreeTombstones(inactiveDetached, lbNode.id, tx)
	recordLBSubtreeTombstones(localSt.claimedOrder, lbNode.id, tx)

	clear(localSt.stagedGKUpserts)
	clear(localSt.stagedGKDeletes)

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
	tx.markNeedLiveRefCommit()
	tx.markNeedLiveScrollCtrlCommit()
}

func recordLBSubtreeTombstones(roots []*RenderNode, excludeID NodeID, tx *presentRestartState) {
	if tx == nil || len(roots) == 0 {
		return
	}
	var walk func(n *RenderNode)
	walk = func(n *RenderNode) {
		if n == nil || n.flags&flagDead != 0 || n.id == excludeID {
			return
		}
		if gk := n.globalKey(); gk.Valid() {
			tx.recordTombstone(gk)
		}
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

func (p *framePipeline) buildSingleMainLB(item lbWaveItem, s *lbFrameScratch, tx *presentRestartState) (builtOK, recoveredRetry bool) {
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
	if tx != nil && tx.baseTheme != nil {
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
	committed := false
	var caught any
	var lbPath string
	if localSt.oracle != nil {
		lbPath = canonicalPathOfNode(lbNode)
	}
	parentMigrated := lb.pendingParentMigrated
	runBuild := func() {
		defer func() {
			if !committed {
				sub.abortRecord()
			}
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
		sub.commitRecord()
		if t.canTrackAnim() {
			t.anim.setReconcileMoving(lbNode.id, rec.stillMoving)
		}
		committed = true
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
		p.rollbackLayoutBuilderBuild(localSt, lbNode, oldChildren, s, tx)
		p.routeLBFailureMain(lbNode, recoveredToError(caught), tx)
		return false, true
	}

	childStyleCtx := lb.childStyleCtx
	if !lb.hasChildStyleCtx {
		childStyleCtx = baseInheritedStyleCtx(baseTheme, baseDir)
	}
	var inhMask inheritedDirtyMask
	if parentMigrated {
		inhMask = inhAll
	}
	if styleErr := p.resolveLBChildrenWithInnerRecovery(lbNode, childStyleCtx, inhMask, baseTheme, baseDir, tx); styleErr != nil {
		p.rollbackLayoutBuilderBuild(localSt, lbNode, oldChildren, s, tx)
		p.routeLBFailureMain(lbNode, styleErr, tx)
		return false, true
	}

	t.finalizeDetached(localSt)
	t.commitStagedGlobalKeys(localSt)
	tx.importPhase1FaultTracking(localSt)
	if !p.verifyOnly {
		p.appendLifecycleFromPhase1(localSt)
	} else if len(localSt.pendingUnmount) > 0 {
		p.stageUnmountNodes(localSt.pendingUnmount)
		localSt.pendingUnmount = localSt.pendingUnmount[:0]
	}
	p.recordLBExternalOwnership(localSt, s, tx)

	wasBlocked := lb.lastFrameBlocked
	lb.lastConstraints = item.constraints
	lb.hasBuilt = true
	lb.pendingParentMigrated = false
	lb.diag = lbDiagNone
	if wasBlocked {
		tx.recordLBUnfrozen(lbNode.id)
	}
	tx.markNeedLiveRefCommit()
	tx.markNeedLiveScrollCtrlCommit()
	t.ids.dirty = true
	t.markDirty(lbNode, dirtyLayout|dirtyPaint|dirtySemantics|dirtySummary)
	lbNode.dirty &^= dirtyPostLayout
	return true, false
}

func (p *framePipeline) resolveLBChildrenWithInnerRecovery(
	lbNode *RenderNode,
	childStyleCtx inheritedStyleCtx,
	inhMask inheritedDirtyMask,
	baseTheme *Theme,
	baseDir LayoutDirection,
	tx *presentRestartState,
) error {
	for {
		pep := p.resolveLBChildrenStyleSafe(lbNode.children, childStyleCtx, inhMask)
		if pep == nil {
			return nil
		}
		curNode := p.tree.arena.resolve(pep.nodeID)
		curErr := pep.err
		for {
			innerBN, routedErr := p.findEnclosingBoundary(curNode, lbNode, curErr)
			if innerBN == nil {
				return routedErr
			}
			if p.frameRecoveryRounds >= maxErrorRecoveryRounds {
				return p.collectFailedAncestors(innerBN.parentPtr, lbNode, routedErr)
			}
			p.frameRecoveryRounds++
			if fbErr := p.recoverBoundaryTx(innerBN, routedErr, baseTheme, baseDir, seedMainOnly, nil, tx, faultModalCaptureCtx{}); fbErr != nil {
				curNode = innerBN.parentPtr
				curErr = fbErr
				continue
			}
			break
		}
		inhMask = 0
	}
}

func (p *framePipeline) runMainLBWave(root *RenderNode, tx *presentRestartState) lbWaveResult {
	s := &p.lbScratch
	s.resetWave()
	p.collectMainLBWave(root, 0, s)
	if len(s.wave) == 0 {
		return lbWaveResult{}
	}

	if tx.lbScopeIterCount(0) >= maxLayoutBuilderScopeIters {
		for _, item := range s.wave {
			lb := item.node.layoutBuilderCold()
			lb.diag = lbDiagScopeLimit
			tx.recordLBBlocked(item.node.id, item.constraints)
			item.node.dirty &^= dirtyPostLayout
		}
		if p.mainLBLimitEpoch != p.frameEpoch {
			p.mainLBLimitEpoch = p.frameEpoch
			p.tree.nodeErrors = append(p.tree.nodeErrors, errLayoutBuilderIterationLimit)
		}
		s.resetWave()
		return lbWaveResult{}
	}

	runnable := 0
	for _, item := range s.wave {
		lb := item.node.layoutBuilderCold()
		if item.depth > maxLayoutBuilderNestingDepth {
			lb.diag = lbDiagMaxDepth
			tx.recordLBBlocked(item.node.id, item.constraints)
			item.node.dirty &^= dirtyPostLayout
			delete(s.waveSet, item.node.id)
			continue
		}
		if tx.lbNodeRoundCount(item.node.id) >= maxLayoutBuilderNodeRounds {
			lb.diag = lbDiagCycle
			tx.recordLBBlocked(item.node.id, item.constraints)
			item.node.dirty &^= dirtyPostLayout
			delete(s.waveSet, item.node.id)
			continue
		}
		s.wave[runnable] = item
		runnable++
	}
	s.wave = s.wave[:runnable]
	if runnable == 0 {
		s.resetWave()
		return lbWaveResult{}
	}

	p.collectExternalMainOwnership(root, s, tx)
	tx.incLBScopeIter(0)

	var res lbWaveResult
	for _, item := range s.wave {
		if item.node.flags&flagDead != 0 {
			continue
		}
		tx.incLBNodeRound(item.node.id)
		builtOK, recoveredRetry := p.buildSingleMainLB(item, s, tx)
		if recoveredRetry {
			res.recoveredRetry = true
			break
		}
		if builtOK {
			res.rebuilt = true
		}
	}
	s.resetWave()
	return res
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
	defer p.projectLBBlockedState(tx)

	p.tree.nodeErrors = p.tree.nodeErrors[:0]
	p.layoutScale = scale
	for {
		_, pep, compErr := p.computeLayoutSafe(root, width, height, scale)
		if pep != nil {
			p.recoverMainLayoutPanic(pep, tx)
			root = p.tree.rootNode()
			if root == nil {
				return
			}
			continue
		}
		if compErr != nil {
			p.tree.nodeErrors = append(p.tree.nodeErrors, compErr)
		}
		if p.tree.layoutBuilderCount > 0 {
			waveRes := p.runMainLBWave(root, tx)
			if waveRes.rebuilt || waveRes.recoveredRetry {
				root = p.tree.rootNode()
				if root == nil {
					return
				}
				continue
			}
		}
		if p.needsLayoutPreFrameSnapshots() {
			p.win.input.ensurePreFrameSnapshots(p.tree, p.now, true)
			p.win.ensurePreFrameFocusSnapshot(p.tree)
		}
		p.placeNode(root, 0, 0, scale, false)
		p.lastWidth, p.lastHeight, p.lastScale = width, height, scale
		p.counters.Layouts++
		clearLayoutDirty(root)
		return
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
