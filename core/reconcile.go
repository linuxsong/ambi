package core

import (
	"errors"
	"fmt"
)

var (
	errDuplicateGlobalKey = errors.New("core: duplicate GlobalKey in the same frame")
	errDuplicateEachKey   = errors.New("core: duplicate key in Each/EachList")
)

type wrapperEnvSpec struct {
	keyID uint32
	val   any
	equal func(a, b any) bool
}

type wrapperMeta struct {
	key          string
	hasKey       bool
	globalKey    GlobalKey
	explicitID   string
	scopeID      string
	hasTheme     bool
	theme        *Theme
	hasEnv       bool
	envs         []wrapperEnvSpec
	inEachRow    bool
	eachRowKey   string
	isSingleSlot bool
}

type phase1State struct {
	tree           *treeStore
	tape           *verifyBuildTape
	claimedGlobal  map[GlobalKey]NodeID
	migratedGlobal map[GlobalKey]*RenderNode
	detachedGlobal map[GlobalKey]*RenderNode
	pendingUnmount []*RenderNode
	pendingMount   []*componentSlot
	activeNodes    map[NodeID]struct{}
	rootSub        *nodeSubscriber
	errRounds      map[NodeID]uint8
	errOnBoundary  map[NodeID]error
}

func newPhase1State(tree *treeStore, tape *verifyBuildTape, rootSub *nodeSubscriber) *phase1State {
	return &phase1State{
		tree:           tree,
		tape:           tape,
		claimedGlobal:  make(map[GlobalKey]NodeID),
		migratedGlobal: make(map[GlobalKey]*RenderNode),
		detachedGlobal: make(map[GlobalKey]*RenderNode),
		activeNodes:    make(map[NodeID]struct{}),
		rootSub:        rootSub,
		errRounds:      make(map[NodeID]uint8),
		errOnBoundary:  make(map[NodeID]error),
	}
}

type reconcileEnv struct {
	cx              *Cx
	parent          *RenderNode
	slotIndex       int32
	childIndex      int
	flowPath        uint64
	flowDepth       int
	boundary        *RenderNode
	inPrivate       bool
	inErrorFallback bool
	forceRun        bool
}

func (st *phase1State) runRoot(rootEl Element, baseCx *Cx, forceRun bool) *RenderNode {
	var oldRoot *RenderNode
	if st.tree.root != 0 {
		oldRoot = st.tree.resolve(st.tree.root)
	}
	rc := reconcileEnv{
		cx:        baseCx,
		slotIndex: 0,
		forceRun:  forceRun,
	}
	var rootNode *RenderNode
	if oldRoot != nil && !forceRun && st.rootSub != nil && !st.rootSub.needsRun(st.tree.app) && oldRoot.dirty&(dirtyReconcile|subDirtyReconcile) == 0 {
		rootNode = oldRoot
		st.markExistingActive(rootNode)
	} else {
		var recorder *readRecorder
		if st.rootSub != nil && baseCx.verify == nil {
			recorder = st.rootSub.beginRecord()
			cp := *baseCx
			cp.readTarget = recorder
			rc.cx = &cp
		}
		candidates := []*RenderNode(nil)
		if oldRoot != nil {
			candidates = []*RenderNode{oldRoot}
		}
		rootNode = st.reconcileSingleRoot(rootEl, rc, candidates, wrapperMeta{})
		if st.rootSub != nil && baseCx.verify == nil {
			st.rootSub.commitRecord()
		}
		if oldRoot != nil && oldRoot != rootNode {
			st.queueSubtreeDetach(oldRoot)
		}
	}
	if rootNode != nil {
		rootNode.parentPtr = nil
		st.tree.root = rootNode.id
	} else {
		st.tree.root = 0
	}
	st.finalizeDetached()
	return rootNode
}

func (st *phase1State) markExistingActive(n *RenderNode) {
	if n == nil || n.flags&flagDead != 0 {
		return
	}
	st.activeNodes[n.id] = struct{}{}
	if gk := n.globalKey(); gk.Valid() {
		st.claimedGlobal[gk] = n.id
	}
	for _, ch := range n.children {
		st.markExistingActive(ch)
	}
}

func (st *phase1State) finalizeDetached() {
	for gk, n := range st.detachedGlobal {
		if _, claimed := st.claimedGlobal[gk]; claimed {
			continue
		}
		if cur, ok := st.tree.globalKeys[gk]; ok && cur == n.id {
			delete(st.tree.globalKeys, gk)
		}
		st.pendingUnmount = append(st.pendingUnmount, n)
	}
	clear(st.detachedGlobal)
}

func (st *phase1State) queueSubtreeDetach(n *RenderNode) {
	if n == nil || n.flags&flagDead != 0 {
		return
	}
	if _, active := st.activeNodes[n.id]; active {
		return
	}
	if gk := n.globalKey(); gk.Valid() {
		if _, claimed := st.claimedGlobal[gk]; claimed {
			return
		}
		st.detachedGlobal[gk] = n
		return
	}
	st.pendingUnmount = append(st.pendingUnmount, n)
}

func (st *phase1State) reconcileSingleRoot(el Element, rc reconcileEnv, candidates []*RenderNode, meta wrapperMeta) *RenderNode {
	var envStack [4]wrapperEnvSpec
	envs := envStack[:0]
	if meta.hasEnv {
		envs = append(envs, meta.envs...)
	}
	cur := el
	for {
		if isEmptyElement(cur) {
			return nil
		}
		switch v := cur.(type) {
		case *branchSlot:
			if rc.flowDepth >= maxFlowDepth {
				return st.routeError(rc, errMaxFlowDepthExceeded)
			}
			rc.flowPath = mixFlowBranch(rc.flowPath, v.thenBranch)
			rc.flowDepth++
			cur = v.child
		case *singleSlotGuard:
			meta.isSingleSlot = true
			cur = v.child
		case *identityElement:
			if rc.flowDepth >= maxFlowDepth {
				return st.routeError(rc, errMaxFlowDepthExceeded)
			}
			rc.flowDepth++
			applyIdentityMeta(&meta, &rc, v)
			cur = v.child
		case *envElement:
			if rc.flowDepth >= maxFlowDepth {
				return st.routeError(rc, errMaxFlowDepthExceeded)
			}
			rc.flowDepth++
			envs = append(envs, wrapperEnvSpec{keyID: v.keyID, val: v.val, equal: v.equal})
			meta.hasEnv = true
			cur = v.child
		case *themeScopeElement:
			if rc.flowDepth >= maxFlowDepth {
				return st.routeError(rc, errMaxFlowDepthExceeded)
			}
			rc.flowDepth++
			meta.hasTheme = true
			meta.theme = v.theme
			cur = v.child
		case *fragmentElement, eachReconcileTarget:
			return st.routeError(rc, errMultiElementInSingleSlot)
		case *failElement:
			if v.err == nil {
				return nil
			}
			return st.routeError(rc, v.err)
		default:
			meta.envs = envs
			return st.reconcileConcreteNode(cur, rc, candidates, meta)
		}
	}
}

func applyIdentityMeta(meta *wrapperMeta, rc *reconcileEnv, v *identityElement) {
	switch v.kind {
	case identityKey:
		if meta.hasKey {
			rc.flowPath = mixFlowKey(rc.flowPath, meta.key)
		}
		meta.key = v.text
		meta.hasKey = true
	case identityGlobalKey:
		if !v.globalKey.Valid() {
			return
		}
		meta.globalKey = v.globalKey
	case identityExplicitID:
		meta.explicitID = v.text
	case identityScopeID:
		if meta.scopeID == "" {
			meta.scopeID = v.text
		} else {
			meta.scopeID = meta.scopeID + "/" + v.text
		}
	default:
	}
}

func innerIsMultiElement(el Element, depth int) (bool, error) {
	cur := el
	for {
		if isEmptyElement(cur) {
			return false, nil
		}
		switch v := cur.(type) {
		case *fragmentElement, eachReconcileTarget:
			return true, nil
		case *branchSlot:
			if depth >= maxFlowDepth {
				return false, errMaxFlowDepthExceeded
			}
			depth++
			cur = v.child
		case *singleSlotGuard:
			return false, nil
		case transparentWrapper:
			if depth >= maxFlowDepth {
				return false, errMaxFlowDepthExceeded
			}
			depth++
			cur = v.wrappedChild()
		default:
			return false, nil
		}
	}
}

func (st *phase1State) reconcileConcreteNode(el Element, rc reconcileEnv, candidates []*RenderNode, meta wrapperMeta) *RenderNode {
	switch v := el.(type) {
	case *DivElement:
		return st.reconcileDiv(v, rc, candidates, meta)
	case *TextElement:
		return st.reconcileText(v, rc, candidates, meta)
	case *ErrorBoundaryElement:
		return st.reconcileErrorBoundary(v, rc, candidates, meta)
	case *funcElement:
		return st.reconcileFunc(v, rc, candidates, meta)
	case mountedElement:
		return st.reconcileComponent(v, rc, candidates, meta)
	default:
		return nil
	}
}

func (st *phase1State) claimGlobalKey(gk GlobalKey, n *RenderNode, rc reconcileEnv) error {
	if !gk.Valid() {
		return nil
	}
	if prev, ok := st.claimedGlobal[gk]; ok && prev != n.id {
		return fmt.Errorf("%w: %d", errDuplicateGlobalKey, gk.id)
	}
	st.claimedGlobal[gk] = n.id
	st.tree.globalKeys[gk] = n.id
	_ = rc
	return nil
}

func (st *phase1State) matchCandidate(kind nodeKind, rc reconcileEnv, candidates []*RenderNode, meta wrapperMeta, compType any) (matched *RenderNode, reused, migrated bool, err error) {
	if meta.globalKey.Valid() {
		if _, exists := st.claimedGlobal[meta.globalKey]; exists {
			return nil, false, false, fmt.Errorf("%w: %d", errDuplicateGlobalKey, meta.globalKey.id)
		}
		if existing := st.lookupGlobalNode(meta.globalKey); existing != nil && existing.kind == kind && matchesCompType(existing, compType) {
			if existing.parentPtr != rc.parent {
				migrated = true
				st.detachFromOldParent(existing)
				st.migratedGlobal[meta.globalKey] = existing
			}
			delete(st.detachedGlobal, meta.globalKey)
			return existing, true, migrated, nil
		}
	}
	for _, c := range candidates {
		if c == nil || c.flags&flagDead != 0 {
			continue
		}
		if _, used := st.activeNodes[c.id]; used {
			continue
		}
		if c.kind != kind || !matchesCompType(c, compType) {
			continue
		}
		if c.flowPath() != rc.flowPath {
			continue
		}
		if meta.hasKey || c.explicitKey() != "" {
			if c.explicitKey() != meta.key {
				continue
			}
		} else if c.logicalSlotIndex(childIndexFromNode(c)) != rc.slotIndex {
			continue
		}
		return c, true, false, nil
	}
	return st.tree.allocNode(kind), false, false, nil
}

func (st *phase1State) lookupGlobalNode(gk GlobalKey) *RenderNode {
	if n, ok := st.detachedGlobal[gk]; ok {
		return n
	}
	if id, ok := st.tree.globalKeys[gk]; ok {
		return st.tree.resolve(id)
	}
	return nil
}

func (st *phase1State) detachFromOldParent(n *RenderNode) {
	oldP := n.parentPtr
	if oldP == nil {
		return
	}
	for i, ch := range oldP.children {
		if ch == n {
			copy(oldP.children[i:], oldP.children[i+1:])
			oldP.children[len(oldP.children)-1] = nil
			oldP.children = oldP.children[:len(oldP.children)-1]
			break
		}
	}
	st.tree.markDirty(oldP, dirtyLayout|dirtyPaint|dirtySemantics)
}

func matchesCompType(n *RenderNode, compType any) bool {
	if compType == nil {
		return true
	}
	return n.cold != nil && n.cold.compType == compType
}

func childIndexFromNode(n *RenderNode) int {
	if n.cold != nil {
		return int(n.cold.inSlot)
	}
	return 0
}

func (st *phase1State) applyNodeCommon(n *RenderNode, rc reconcileEnv, meta wrapperMeta, ref *Ref, ownPrivate bool, needsCold bool) {
	n.parentPtr = rc.parent
	st.activeNodes[n.id] = struct{}{}
	updateFlag(&n.flags, flagInErrorFallback, rc.inErrorFallback)
	if ownPrivate {
		n.flags |= flagOwnPrivate
	} else {
		n.flags &^= flagOwnPrivate
	}
	if rc.inPrivate || ownPrivate {
		n.flags |= flagPrivate
	} else {
		n.flags &^= flagPrivate
	}
	needMetaCold := needsCold ||
		meta.explicitID != "" ||
		meta.scopeID != "" ||
		meta.key != "" ||
		meta.globalKey.Valid() ||
		meta.inEachRow ||
		ref != nil ||
		rc.flowPath != 0 ||
		rc.slotIndex != int32(rc.childIndex) ||
		meta.hasEnv ||
		meta.hasTheme ||
		n.cold != nil
	if !needMetaCold {
		return
	}
	c := n.ensureCold()
	changed := c.explicitID != meta.explicitID || c.scopeID != meta.scopeID || c.eachScope != meta.eachRowKey || c.isEachRow != meta.inEachRow
	c.explicitID = meta.explicitID
	c.scopeID = meta.scopeID
	c.key = meta.key
	c.globalKey = meta.globalKey
	c.flowPath = rc.flowPath
	c.slotIndex = rc.slotIndex
	c.inSlot = int32(rc.childIndex)
	c.isEachRow = meta.inEachRow
	c.eachScope = meta.eachRowKey
	if c.ref != ref {
		if c.ref != nil && c.ref.boundNode == n.id {
			c.ref.unbind()
		}
		c.ref = ref
	}
	if ref != nil {
		ref.bind(n.id)
	}
	if changed {
		st.tree.ids.dirty = true
	}
}

func (st *phase1State) applyWrapperScopes(n *RenderNode, rc reconcileEnv, meta wrapperMeta) *Cx {
	childCx := rc.cx
	if !meta.hasEnv && !meta.hasTheme && (n.cold == nil || (len(n.cold.envScopes) == 0 && n.cold.theme == nil)) {
		return childCx
	}
	c := n.ensureCold()
	cp := *rc.cx
	childCx = &cp
	if meta.hasEnv || len(c.envScopes) > 0 {
		childCx.env = st.reconcileEnvScopes(n, c, rc.cx.env, meta.envs)
	}
	if meta.hasTheme || c.theme != nil {
		childCx.theme = st.reconcileThemeScope(n, c, rc.cx.theme, meta.hasTheme, meta.theme)
	}
	return childCx
}

func (st *phase1State) reconcileEnvScopes(n *RenderNode, c *nodeCold, outerEnv *envScope, nextEnvs []wrapperEnvSpec) *envScope {
	oldScopes := c.envScopes
	if len(nextEnvs) == 0 {
		for _, old := range oldScopes {
			old.scope.dep.notifyChanged()
		}
		c.envScopes = nil
		st.tree.markSubtreeDirtyInh(n, inhEnv)
		return outerEnv
	}
	newEntries := make([]envScopeEntry, 0, len(nextEnvs))
	curParent := outerEnv
	anyChanged := len(oldScopes) != len(nextEnvs)
	matchedOld := make([]bool, len(oldScopes))
	for _, spec := range nextEnvs {
		oldIdx := findEnvScopeIndex(oldScopes, spec.keyID, matchedOld)
		if oldIdx >= 0 {
			matchedOld[oldIdx] = true
			entry := oldScopes[oldIdx]
			entry.scope.parent = curParent
			entry.equal = spec.equal
			if !spec.equal(entry.scope.val, spec.val) {
				entry.scope.val = spec.val
				entry.scope.dep.notifyChanged()
				anyChanged = true
			}
			newEntries = append(newEntries, entry)
			curParent = entry.scope
			continue
		}
		anyChanged = true
		st.notifyOverriddenEnvDep(outerEnv, spec.keyID, n)
		sc := &envScope{
			parent: curParent,
			keyID:  spec.keyID,
			val:    spec.val,
			dep:    &sourceCore{ownerApp: st.tree.app},
		}
		newEntries = append(newEntries, envScopeEntry{
			keyID: spec.keyID,
			scope: sc,
			equal: spec.equal,
		})
		curParent = sc
	}
	for i, old := range oldScopes {
		if !matchedOld[i] {
			old.scope.dep.notifyChanged()
			anyChanged = true
		}
	}
	c.envScopes = newEntries
	if anyChanged {
		st.tree.markSubtreeDirtyInh(n, inhEnv)
	}
	return curParent
}

func findEnvScopeIndex(list []envScopeEntry, keyID uint32, used []bool) int {
	for i, e := range list {
		if !used[i] && e.keyID == keyID {
			return i
		}
	}
	return -1
}

func (st *phase1State) notifyOverriddenEnvDep(outerEnv *envScope, keyID uint32, target *RenderNode) {
	for s := outerEnv; s != nil; s = s.parent {
		if s.keyID == keyID {
			st.tree.markDepSubscribersInSubtree(s.dep, target)
			return
		}
	}
	if dep, ok := st.tree.defaultEnvDeps[keyID]; ok {
		st.tree.markDepSubscribersInSubtree(dep, target)
	}
}

func (st *phase1State) reconcileThemeScope(n *RenderNode, c *nodeCold, outerTheme *Theme, hasTheme bool, th *Theme) *Theme {
	if !hasTheme || th == nil {
		if c.theme != nil && c.theme.hasTheme {
			c.theme = nil
			st.tree.markDepSubscribersInSubtree(st.tree.themeDep, n)
			st.tree.markSubtreeDirtyInh(n, inhTheme)
		}
		return outerTheme
	}
	norm := normalizeThemeValue(*th)
	if c.theme != nil && c.theme.hasTheme && c.theme.value == norm {
		return c.theme.themePtr
	}
	thCopy := norm
	c.theme = &themeScopeEntry{
		hasTheme: true,
		value:    norm,
		themePtr: &thCopy,
	}
	st.tree.markDepSubscribersInSubtree(st.tree.themeDep, n)
	st.tree.markSubtreeDirtyInh(n, inhTheme)
	return c.theme.themePtr
}

func mergeElemMeta(meta *wrapperMeta, id, scopeID, key string, gk GlobalKey) {
	if id != "" {
		meta.explicitID = id
	}
	if scopeID != "" {
		if meta.scopeID == "" {
			meta.scopeID = scopeID
		} else {
			meta.scopeID = meta.scopeID + "/" + scopeID
		}
	}
	if key != "" {
		meta.key = key
		meta.hasKey = true
	}
	if gk.Valid() {
		meta.globalKey = gk
	}
}

func (st *phase1State) reconcileDiv(el *DivElement, rc reconcileEnv, candidates []*RenderNode, meta wrapperMeta) *RenderNode {
	mergeElemMeta(&meta, el.id, el.scopeID, el.key, el.globalKey)
	n, reused, migrated, err := st.matchCandidate(kindDiv, rc, candidates, meta, nil)
	if err != nil {
		return st.routeError(rc, err)
	}
	if err := st.claimGlobalKey(meta.globalKey, n, rc); err != nil {
		return st.routeError(rc, err)
	}
	needsStyleCold := n.styleNeedsCold(el.style, el.paint)
	st.applyNodeCommon(n, rc, meta, el.ref, el.private, needsStyleCold)
	childCx := st.applyWrapperScopes(n, rc, meta)
	st.syncNodeStyle(n, el.style, el.paint, !reused)
	if migrated {
		st.markMigratedScopeDirty(n)
	}
	if !reused {
		st.tree.markDirty(n, dirtyStyle|dirtyLayout|dirtyPaint|dirtySemantics|dirtySummary)
		st.tree.ids.dirty = true
	}

	childRC := reconcileEnv{
		cx:              childCx,
		parent:          n,
		boundary:        rc.boundary,
		inPrivate:       rc.inPrivate || el.private,
		inErrorFallback: rc.inErrorFallback,
		forceRun:        rc.forceRun,
	}
	oldChildren := n.children
	newChildren := st.reconcileContainerChildren(n, el.children, childRC, oldChildren)
	if !sameNodeSlice(oldChildren, newChildren) {
		st.tree.markDirty(n, dirtyLayout|dirtyPaint|dirtySemantics|dirtySummary)
		st.tree.ids.dirty = true
	}
	n.children = newChildren
	for _, old := range oldChildren {
		if old != nil {
			st.queueSubtreeDetach(old)
		}
	}
	return n
}

func (st *phase1State) reconcileText(el *TextElement, rc reconcileEnv, candidates []*RenderNode, meta wrapperMeta) *RenderNode {
	mergeElemMeta(&meta, el.id, el.scopeID, el.key, el.globalKey)
	n, reused, migrated, err := st.matchCandidate(kindText, rc, candidates, meta, nil)
	if err != nil {
		return st.routeError(rc, err)
	}
	if err := st.claimGlobalKey(meta.globalKey, n, rc); err != nil {
		return st.routeError(rc, err)
	}
	st.applyNodeCommon(n, rc, meta, el.ref, el.private, true)
	st.applyWrapperScopes(n, rc, meta)
	c := n.ensureCold()
	if c.text == nil {
		c.text = &textCold{
			content: el.content,
			leaf:    &textLeaf{tree: st.tree, nodeID: n.id},
		}
		st.tree.markDirty(n, dirtyStyle|dirtyLayout|dirtyPaint|dirtySemantics|dirtySummary)
	} else if c.text.content != el.content {
		c.text.content = el.content
		c.text.para = nil
		if n.layoutID != invalidLayoutID {
			st.tree.layout.MarkDirty(n.layoutID)
		}
		st.tree.markDirty(n, dirtyLayout|dirtyPaint|dirtySemantics|dirtySummary)
	}
	if rc.inErrorFallback && rc.inPrivate {
		n.flags |= flagRedacted
		c.text.redacted = true
	} else {
		n.flags &^= flagRedacted
		c.text.redacted = false
	}
	st.syncNodeStyle(n, el.style, el.paint, !reused)
	if migrated {
		st.markMigratedScopeDirty(n)
	}
	if !reused {
		st.tree.markDirty(n, dirtyStyle|dirtyLayout|dirtyPaint|dirtySemantics|dirtySummary)
		st.tree.ids.dirty = true
	}
	return n
}

func (st *phase1State) syncNodeStyle(n *RenderNode, chain styleChain, paint *PaintBindings, isNew bool) {
	if !n.styleNeedsCold(chain, paint) && (n.cold == nil || n.cold.style == nil) {
		var nextStyle Style
		if chain.s0 != nil {
			nextStyle = Style{spec: chain.s0}
		}
		if isNew || n.declaredStyle != nextStyle {
			n.declaredStyle = nextStyle
			st.tree.markDirty(n, dirtyStyle)
		}
		return
	}
	c := n.ensureCold()
	if c.style == nil {
		c.style = &styleCold{}
	}
	sc := c.style
	changed := isNew || !sc.chain.equal(chain)
	sc.chain = chain
	if chain.s0 != nil && chain.s1 == nil && chain.more == nil {
		n.declaredStyle = Style{spec: chain.s0}
	} else {
		n.declaredStyle = Style{}
	}
	hadBindings := sc.bindings != nil
	hasBindings := paint != nil && !paint.isEmpty()
	if hasBindings {
		cp := *paint
		sc.bindings = &cp
		changed = true
	} else if hadBindings {
		sc.bindings = nil
		changed = true
	}
	if changed {
		st.tree.markDirty(n, dirtyStyle)
	}
}

func (st *phase1State) reconcileFunc(el *funcElement, rc reconcileEnv, candidates []*RenderNode, meta wrapperMeta) *RenderNode {
	n, reused, migrated, err := st.matchCandidate(kindFunc, rc, candidates, meta, nil)
	if err != nil {
		return st.routeError(rc, err)
	}
	if err := st.claimGlobalKey(meta.globalKey, n, rc); err != nil {
		return st.routeError(rc, err)
	}
	st.applyNodeCommon(n, rc, meta, nil, false, true)
	childCx := st.applyWrapperScopes(n, rc, meta)
	c := n.ensureCold()
	c.buildFn = el.fn
	if c.buildSub == nil {
		c.buildSub = newNodeSubscriber(st.tree, n.id, subReconcile)
	}
	if migrated {
		st.markMigratedScopeDirty(n)
	}
	if !reused {
		st.tree.markDirty(n, dirtyStyle|dirtyLayout|dirtyPaint|dirtySemantics|dirtySummary)
		st.tree.ids.dirty = true
	}
	childRC := reconcileEnv{
		cx:              childCx,
		parent:          n,
		boundary:        rc.boundary,
		inPrivate:       rc.inPrivate,
		inErrorFallback: rc.inErrorFallback,
		forceRun:        rc.forceRun,
	}
	// Re-evaluate Func when supplied inline by a rebuilding parent because Go closures
	// may capture changed locals without explicit props; skip-if-clean applies in reconcileExistingNode.
	oldChildren := n.children
	built, buildErr := st.invokeBuildSafe(n, childCx, c.buildSub, el.fn)
	if buildErr != nil {
		return st.routeError(rc, buildErr)
	}
	child := st.reconcileSingleRoot(built, childRC, oldChildren, wrapperMeta{})
	if child != nil {
		n.children = []*RenderNode{child}
	} else {
		n.children = nil
	}
	n.dirty &^= dirtyReconcile
	if !sameNodeSlice(oldChildren, n.children) {
		st.tree.markDirty(n, dirtyLayout|dirtyPaint|dirtySemantics|dirtySummary)
		st.tree.ids.dirty = true
	}
	for _, old := range oldChildren {
		if old != nil {
			st.queueSubtreeDetach(old)
		}
	}
	return n
}

func (st *phase1State) reconcileComponent(m mountedElement, rc reconcileEnv, candidates []*RenderNode, meta wrapperMeta) *RenderNode {
	key, gk, id, scopeID := m.mountedMeta()
	mergeElemMeta(&meta, id, scopeID, key, gk)
	compType := m.componentType()
	n, reused, migrated, err := st.matchCandidate(kindComponent, rc, candidates, meta, compType)
	if err != nil {
		return st.routeError(rc, err)
	}
	if err := st.claimGlobalKey(meta.globalKey, n, rc); err != nil {
		return st.routeError(rc, err)
	}
	st.applyNodeCommon(n, rc, meta, nil, false, true)
	childCx := st.applyWrapperScopes(n, rc, meta)
	c := n.ensureCold()
	c.compType = compType
	if !reused || c.comp == nil {
		slot, initErr := st.initComponentSlot(n, m, rc, meta)
		if initErr != nil {
			return st.routeError(rc, initErr)
		}
		c.comp = slot
		c.buildSub = newNodeSubscriber(st.tree, n.id, subReconcile)
		st.pendingMount = append(st.pendingMount, slot)
		st.tree.markDirty(n, dirtyStyle|dirtyLayout|dirtyPaint|dirtySemantics|dirtySummary)
		st.tree.ids.dirty = true
	} else if childCx.verify != nil {
		m.applyVerifyProps(c.comp, childCx.verify)
	} else {
		_ = m.applyProps(c.comp)
	}
	if migrated {
		st.markMigratedScopeDirty(n)
	}
	needBuild := !reused || migrated || rc.forceRun || n.shouldRunBuildSub(c.buildSub, st.tree.app)
	childRC := reconcileEnv{
		cx:              childCx,
		parent:          n,
		boundary:        rc.boundary,
		inPrivate:       rc.inPrivate,
		inErrorFallback: rc.inErrorFallback,
		forceRun:        rc.forceRun,
	}
	oldChildren := n.children
	if needBuild {
		built, buildErr := st.invokeBuildSafe(n, childCx, c.buildSub, c.comp.comp.Build)
		if buildErr != nil {
			return st.routeError(rc, buildErr)
		}
		child := st.reconcileSingleRoot(built, childRC, oldChildren, wrapperMeta{})
		if child != nil {
			n.children = []*RenderNode{child}
		} else {
			n.children = nil
		}
		n.dirty &^= dirtyReconcile
	} else if n.dirty&subDirtyReconcile != 0 {
		st.reconcileExistingSubtree(n, childRC)
	} else {
		for _, ch := range oldChildren {
			st.markExistingActive(ch)
		}
	}
	if !sameNodeSlice(oldChildren, n.children) {
		st.tree.markDirty(n, dirtyLayout|dirtyPaint|dirtySemantics|dirtySummary)
		st.tree.ids.dirty = true
	}
	for _, old := range oldChildren {
		if old != nil {
			st.queueSubtreeDetach(old)
		}
	}
	return n
}

func (st *phase1State) initComponentSlot(n *RenderNode, m mountedElement, rc reconcileEnv, meta wrapperMeta) (*componentSlot, error) {
	if st.tape != nil && st.tape.verifyReadOnly {
		path := st.structuralPathOf(n, rc, meta)
		if comp := st.tape.lookupForVerify(meta.globalKey, path); comp != nil {
			slot := &componentSlot{comp: comp}
			if prevProps := st.tape.lookupPropsSlot(meta.globalKey, path); prevProps != nil {
				slot.propsSlot = prevProps
				m.applyVerifyProps(slot, rc.cx.verify)
			}
			return slot, nil
		}
	}
	var slot *componentSlot
	var initErr error
	func() {
		defer func() {
			if r := recover(); r != nil {
				if isUncatchablePanic(r) {
					panic(r)
				}
				initErr = recoveredToError(r)
			}
		}()
		slot = m.createSlot()
	}()
	if initErr != nil {
		return nil, initErr
	}
	if st.tape != nil && !st.tape.verifyReadOnly && slot != nil {
		path := st.structuralPathOf(n, rc, meta)
		st.tape.recordNewComponent(meta.globalKey, path, slot.comp, slot.propsSlot)
	}
	return slot, nil
}

func (st *phase1State) structuralPathOf(n *RenderNode, rc reconcileEnv, meta wrapperMeta) string {
	parentPath := ""
	if rc.parent != nil {
		parentPath = structuralPathForNode(rc.parent)
	}
	return buildStructuralPath(parentPath, rc.slotIndex, rc.flowPath, meta.key, n.kind)
}

func (n *RenderNode) shouldRunBuildSub(sub *nodeSubscriber, app *App) bool {
	if sub == nil {
		return true
	}
	if sub.state == computedDirty {
		return true
	}
	if sub.state == computedCheck {
		if sub.needsRun(app) {
			return true
		}
		n.dirty &^= dirtyReconcile
		return false
	}
	return n.dirty&dirtyReconcile != 0
}

func (st *phase1State) invokeBuildSafe(owner *RenderNode, baseCx *Cx, sub *nodeSubscriber, fn func(*Cx) Element) (el Element, err error) {
	if fn == nil {
		return nil, nil
	}
	buildCx := *baseCx
	buildCx.scope = nil
	if baseCx.verify == nil && sub != nil {
		buildCx.readTarget = sub.beginRecord()
	}
	defer func() {
		if baseCx.verify == nil && sub != nil && err == nil {
			sub.commitRecord()
		}
		if r := recover(); r != nil {
			if isUncatchablePanic(r) {
				panic(r)
			}
			err = recoveredToError(r)
		}
	}()
	el = fn(&buildCx)
	_ = owner
	return el, nil
}

func (st *phase1State) reconcileExistingSubtree(n *RenderNode, rc reconcileEnv) {
	childCx := childCxForNode(n, rc.cx)
	n.dirty &^= subDirtyReconcile
	for _, ch := range n.children {
		if ch == nil || ch.flags&flagDead != 0 {
			continue
		}
		st.activeNodes[ch.id] = struct{}{}
		if gk := ch.globalKey(); gk.Valid() {
			st.claimedGlobal[gk] = ch.id
		}
		chRC := reconcileEnv{
			cx:              childCx,
			parent:          n,
			slotIndex:       ch.logicalSlotIndex(0),
			flowPath:        ch.flowPath(),
			boundary:        rc.boundary,
			inPrivate:       rc.inPrivate || ch.flags&flagPrivate != 0,
			inErrorFallback: rc.inErrorFallback || ch.flags&flagInErrorFallback != 0,
			forceRun:        rc.forceRun,
		}
		if ch.kind == kindErrorBoundary {
			chRC.boundary = ch
		}
		if ch.dirty&(dirtyReconcile|subDirtyReconcile) != 0 {
			st.reconcileExistingNode(ch, chRC)
		} else {
			st.markExistingActive(ch)
		}
	}
}

func childCxForNode(n *RenderNode, parentCx *Cx) *Cx {
	if n == nil || n.cold == nil {
		return parentCx
	}
	if len(n.cold.envScopes) == 0 && (n.cold.theme == nil || !n.cold.theme.hasTheme) {
		return parentCx
	}
	cp := *parentCx
	if l := len(n.cold.envScopes); l > 0 {
		cp.env = n.cold.envScopes[l-1].scope
	}
	if n.cold.theme != nil && n.cold.theme.hasTheme {
		cp.theme = n.cold.theme.themePtr
	}
	return &cp
}

func (st *phase1State) reconcileExistingNode(n *RenderNode, rc reconcileEnv) {
	c := n.cold
	oldChildren := n.children
	if n.kind == kindFunc && c != nil && c.buildFn != nil && n.shouldRunBuildSub(c.buildSub, st.tree.app) {
		childCx := childCxForNode(n, rc.cx)
		built, buildErr := st.invokeBuildSafe(n, childCx, c.buildSub, c.buildFn)
		if buildErr != nil {
			_ = st.routeError(rc, buildErr)
			return
		}
		childRC := reconcileEnv{
			cx: childCx, parent: n, boundary: rc.boundary,
			inPrivate: rc.inPrivate, inErrorFallback: rc.inErrorFallback, forceRun: rc.forceRun,
		}
		child := st.reconcileSingleRoot(built, childRC, oldChildren, wrapperMeta{})
		if child != nil {
			n.children = []*RenderNode{child}
		} else {
			n.children = nil
		}
		n.dirty &^= dirtyReconcile
		if !sameNodeSlice(oldChildren, n.children) {
			st.tree.markDirty(n, dirtyLayout|dirtyPaint|dirtySemantics|dirtySummary)
			st.tree.ids.dirty = true
		}
		for _, old := range oldChildren {
			st.queueSubtreeDetach(old)
		}
		return
	}
	if n.kind == kindComponent && c != nil && c.comp != nil {
		if n.cold.buildSub != nil && !n.shouldRunBuildSub(c.buildSub, st.tree.app) && !rc.forceRun {
			if n.dirty&subDirtyReconcile != 0 {
				st.reconcileExistingSubtree(n, rc)
			}
			return
		}
	}
	if n.kind == kindErrorBoundary && c != nil && c.boundary != nil && n.shouldRunBuildSub(c.buildSub, st.tree.app) {
		st.reconcileBoundaryBody(n, rc)
		return
	}
	st.reconcileExistingSubtree(n, rc)
}

func (st *phase1State) reconcileErrorBoundary(el *ErrorBoundaryElement, rc reconcileEnv, candidates []*RenderNode, meta wrapperMeta) *RenderNode {
	mergeElemMeta(&meta, el.id, "", el.key, el.globalKey)
	n, reused, migrated, err := st.matchCandidate(kindErrorBoundary, rc, candidates, meta, nil)
	if err != nil {
		return st.routeError(rc, err)
	}
	if err := st.claimGlobalKey(meta.globalKey, n, rc); err != nil {
		return st.routeError(rc, err)
	}
	n.flags |= flagErrorBoundary
	st.applyNodeCommon(n, rc, meta, nil, false, true)
	childCx := st.applyWrapperScopes(n, rc, meta)
	c := n.ensureCold()
	if c.boundary == nil {
		targetID := n.id
		tree := st.tree
		c.boundary = &errorBoundaryCold{
			retryFn: func() {
				bn := tree.resolve(targetID)
				if bn == nil || bn.cold == nil || bn.cold.boundary == nil {
					return
				}
				b := bn.cold.boundary
				b.failed = false
				b.err = nil
				b.errReported = false
				b.recoveryRounds = 0
				tree.markDirty(bn, dirtyReconcile|dirtyStyle|dirtyLayout|dirtyPaint|dirtySemantics|dirtySummary)
			},
		}
		if st.tape != nil && st.tape.verifyReadOnly && st.tape.pre != nil {
			path := st.structuralPathOf(n, rc, meta)
			if prev, ok := st.tape.pre.boundaryStates[path]; ok {
				c.boundary.failed = prev.failed
				c.boundary.err = prev.err
				c.boundary.hasResetKey = prev.hasResetKey
				c.boundary.resetKey = prev.resetKey
			}
		}
	}
	b := c.boundary
	b.build = el.build
	b.fallback = el.fallback
	b.onError = el.onError
	if el.hasResetKey {
		if b.hasResetKey && !valuesEqual(b.resetKey, el.resetKey) {
			if b.failed {
				b.failed = false
				b.err = nil
				b.errReported = false
				b.recoveryRounds = 0
				st.tree.markDirty(n, dirtyReconcile|dirtyStyle|dirtyLayout|dirtyPaint|dirtySemantics|dirtySummary)
			}
		}
		b.resetKey = el.resetKey
		b.hasResetKey = true
	} else {
		b.resetKey = nil
		b.hasResetKey = false
	}
	if c.buildSub == nil {
		c.buildSub = newNodeSubscriber(st.tree, n.id, subReconcile)
	}
	if migrated {
		st.markMigratedScopeDirty(n)
	}
	if !reused {
		st.tree.markDirty(n, dirtyStyle|dirtyLayout|dirtyPaint|dirtySemantics|dirtySummary)
		st.tree.ids.dirty = true
	}
	innerRC := reconcileEnv{
		cx:              childCx,
		parent:          n,
		boundary:        n,
		inPrivate:       rc.inPrivate,
		inErrorFallback: rc.inErrorFallback,
		forceRun:        rc.forceRun,
	}
	// Re-evaluate ErrorBoundary body when supplied inline by a rebuilding parent because
	// closures may capture changed locals; skip-if-clean applies in reconcileExistingNode.
	st.reconcileBoundaryBody(n, innerRC)
	return n
}

func (st *phase1State) reconcileBoundaryBody(n *RenderNode, rc reconcileEnv) {
	c := n.cold
	b := c.boundary
	oldChildren := n.children
	if b.failed {
		st.reconcileBoundaryFallback(n, rc, oldChildren)
		return
	}
	built, buildErr := st.invokeBuildSafe(n, rc.cx, c.buildSub, b.build)
	if buildErr != nil {
		st.enterBoundaryError(n, rc, buildErr, oldChildren)
		return
	}
	child := st.reconcileSingleRoot(built, rc, oldChildren, wrapperMeta{})
	if caughtErr, hasErr := st.errOnBoundary[n.id]; hasErr {
		delete(st.errOnBoundary, n.id)
		st.releaseFailedSubtree(child)
		st.enterBoundaryError(n, rc, caughtErr, oldChildren)
		return
	}
	if child != nil {
		n.children = []*RenderNode{child}
	} else {
		n.children = nil
	}
	n.dirty &^= dirtyReconcile
	if !sameNodeSlice(oldChildren, n.children) {
		st.tree.markDirty(n, dirtyLayout|dirtyPaint|dirtySemantics|dirtySummary)
		st.tree.ids.dirty = true
	}
	for _, old := range oldChildren {
		st.queueSubtreeDetach(old)
	}
}

func (st *phase1State) releaseFailedSubtree(n *RenderNode) {
	if n == nil || n.flags&flagDead != 0 {
		return
	}
	for _, ch := range n.children {
		st.releaseFailedSubtree(ch)
	}
	n.children = nil
	delete(st.activeNodes, n.id)
	if gk := n.globalKey(); gk.Valid() {
		if cur, ok := st.claimedGlobal[gk]; ok && cur == n.id {
			delete(st.claimedGlobal, gk)
		}
		if n.flags&flagMounted != 0 {
			st.detachedGlobal[gk] = n
			return
		}
	}
	st.pendingUnmount = append(st.pendingUnmount, n)
}

func (st *phase1State) enterBoundaryError(n *RenderNode, rc reconcileEnv, err error, oldChildren []*RenderNode) {
	b := n.cold.boundary
	b.failed = true
	b.err = err
	b.errReported = false
	for _, old := range oldChildren {
		st.queueSubtreeDetach(old)
	}
	n.children = nil
	st.reconcileBoundaryFallback(n, rc, nil)
	st.tree.markDirty(n, dirtyStyle|dirtyLayout|dirtyPaint|dirtySemantics|dirtySummary)
	st.tree.ids.dirty = true
}

func (st *phase1State) reconcileBoundaryFallback(n *RenderNode, rc reconcileEnv, oldChildren []*RenderNode) {
	b := n.cold.boundary
	if b.fallback == nil {
		n.children = nil
		n.dirty &^= dirtyReconcile
		return
	}
	retry := b.retryFn
	if rc.cx.verify != nil {
		retry = func() {}
	}
	var fbEl Element
	var fbErr error
	func() {
		defer func() {
			if r := recover(); r != nil {
				if isUncatchablePanic(r) {
					panic(r)
				}
				fbErr = recoveredToError(r)
			}
		}()
		fbEl = b.fallback(b.err, retry)
	}()
	if fbErr != nil {
		panic(boundaryDoubleError{original: b.err, fallback: fbErr})
	}
	fbRC := rc
	fbRC.inErrorFallback = true
	fbRC.boundary = nil // fallback errors propagate upward to outer boundary or fail-fast
	child := st.reconcileSingleRoot(fbEl, fbRC, oldChildren, wrapperMeta{})
	if child != nil {
		n.children = []*RenderNode{child}
	} else {
		n.children = nil
	}
	n.dirty &^= dirtyReconcile
}

func (st *phase1State) routeError(rc reconcileEnv, err error) *RenderNode {
	if rc.boundary != nil && rc.boundary.cold != nil && rc.boundary.cold.boundary != nil {
		st.errOnBoundary[rc.boundary.id] = err
		return nil
	}
	panic(err)
}

func (st *phase1State) reconcileContainerChildren(parent *RenderNode, elements []Element, rc reconcileEnv, oldChildren []*RenderNode) []*RenderNode {
	var out []*RenderNode
	var seenEach map[eachSlotKey]struct{}
	for i, el := range elements {
		if rc.boundary != nil {
			if _, failed := st.errOnBoundary[rc.boundary.id]; failed {
				break
			}
		}
		childRC := rc
		childRC.slotIndex = int32(i)
		childRC.childIndex = i
		childRC.flowPath = 0
		childRC.flowDepth = 0
		out = st.reconcileContainerChild(parent, el, childRC, oldChildren, wrapperMeta{}, out, &seenEach)
	}
	if parent.cold != nil && len(parent.cold.eachMap) > 0 {
		for k, es := range parent.cold.eachMap {
			if !es.seenInFrame {
				for _, entry := range es.entries {
					st.queueSubtreeDetach(entry.node)
				}
				delete(parent.cold.eachMap, k)
			} else {
				es.seenInFrame = false
			}
		}
	}
	return out
}

func (st *phase1State) reconcileContainerChild(
	parent *RenderNode,
	el Element,
	rc reconcileEnv,
	oldChildren []*RenderNode,
	meta wrapperMeta,
	out []*RenderNode,
	seenEach *map[eachSlotKey]struct{},
) []*RenderNode {
	if isEmptyElement(el) {
		return out
	}
	var envStack [4]wrapperEnvSpec
	envs := envStack[:0]
	if meta.hasEnv {
		envs = append(envs, meta.envs...)
	}
	cur := el
	for {
		if isEmptyElement(cur) {
			return out
		}
		switch v := cur.(type) {
		case *singleSlotGuard:
			meta.envs = envs
			if n := st.reconcileSingleRoot(v.child, rc, oldChildren, meta); n != nil {
				out = append(out, n)
			}
			return out
		case *branchSlot:
			if rc.flowDepth >= maxFlowDepth {
				_ = st.routeError(rc, errMaxFlowDepthExceeded)
				return out
			}
			rc.flowPath = mixFlowBranch(rc.flowPath, v.thenBranch)
			rc.flowDepth++
			cur = v.child
		case *fragmentElement:
			if rc.flowDepth >= maxFlowDepth {
				_ = st.routeError(rc, errMaxFlowDepthExceeded)
				return out
			}
			for k, sub := range v.children {
				subRC := rc
				subRC.flowPath = mixFlowFragment(rc.flowPath, k)
				subRC.flowDepth++
				subMeta := meta
				subMeta.envs = envs
				out = st.reconcileContainerChild(parent, sub, subRC, oldChildren, subMeta, out, seenEach)
			}
			return out
		case eachReconcileTarget:
			meta.envs = envs
			return st.reconcileEach(parent, v, rc, meta, out, seenEach)
		case *identityElement:
			if rc.flowDepth >= maxFlowDepth {
				_ = st.routeError(rc, errMaxFlowDepthExceeded)
				return out
			}
			rc.flowDepth++
			if v.kind == identityGlobalKey || v.kind == identityExplicitID {
				multi, err := innerIsMultiElement(v.child, rc.flowDepth)
				if err != nil {
					_ = st.routeError(rc, err)
					return out
				}
				if multi {
					_ = st.routeError(rc, errMultiElementInSingleSlot)
					return out
				}
			}
			if v.kind == identityKey {
				multi, err := innerIsMultiElement(v.child, rc.flowDepth)
				if err != nil {
					_ = st.routeError(rc, err)
					return out
				}
				if multi {
					rc.flowPath = mixFlowKey(rc.flowPath, v.text)
					cur = v.child
					continue
				}
			}
			applyIdentityMeta(&meta, &rc, v)
			cur = v.child
		case *envElement:
			if rc.flowDepth >= maxFlowDepth {
				_ = st.routeError(rc, errMaxFlowDepthExceeded)
				return out
			}
			rc.flowDepth++
			multi, err := innerIsMultiElement(v.child, rc.flowDepth)
			if err != nil {
				_ = st.routeError(rc, err)
				return out
			}
			if multi {
				_ = st.routeError(rc, errMultiElementInSingleSlot)
				return out
			}
			envs = append(envs, wrapperEnvSpec{keyID: v.keyID, val: v.val, equal: v.equal})
			meta.hasEnv = true
			cur = v.child
		case *themeScopeElement:
			if rc.flowDepth >= maxFlowDepth {
				_ = st.routeError(rc, errMaxFlowDepthExceeded)
				return out
			}
			rc.flowDepth++
			multi, err := innerIsMultiElement(v.child, rc.flowDepth)
			if err != nil {
				_ = st.routeError(rc, err)
				return out
			}
			if multi {
				_ = st.routeError(rc, errMultiElementInSingleSlot)
				return out
			}
			meta.hasTheme = true
			meta.theme = v.theme
			cur = v.child
		case *failElement:
			if v.err != nil {
				_ = st.routeError(rc, v.err)
			}
			return out
		default:
			meta.envs = envs
			if n := st.reconcileConcreteNode(cur, rc, oldChildren, meta); n != nil {
				out = append(out, n)
			}
			return out
		}
	}
}

func (st *phase1State) reconcileEach(
	parent *RenderNode,
	target eachReconcileTarget,
	rc reconcileEnv,
	meta wrapperMeta,
	out []*RenderNode,
	seenEach *map[eachSlotKey]struct{},
) []*RenderNode {
	c := parent.ensureCold()
	if c.eachMap == nil {
		c.eachMap = make(map[eachSlotKey]*eachState)
	}
	ek := eachSlotKey{slotIndex: rc.slotIndex, flowPath: rc.flowPath}
	if *seenEach == nil {
		*seenEach = make(map[eachSlotKey]struct{})
	}
	(*seenEach)[ek] = struct{}{}
	es := c.eachMap[ek]
	if es == nil {
		es = &eachState{indexByKey: make(map[string]int)}
		c.eachMap[ek] = es
	}
	es.seenInFrame = true

	var readRC ReadContext = rc.cx
	if rc.cx.verify != nil {
		readRC = rc.cx.verify
	}
	length := target.eachLen(readRC)
	ver, isReactive := target.eachVersion(readRC)
	es.isReactive = isReactive
	if isReactive {
		_, curVer, ok := target.eachSplicesSince(es.lastListVer)
		if ok && es.hasListVer {
			es.lastListVer = curVer
		} else {
			es.lastListVer = ver
			es.hasListVer = true
		}
	}

	oldNodes := make(map[string]*RenderNode, len(es.entries))
	for _, e := range es.entries {
		if e.node != nil && e.node.flags&flagDead == 0 {
			oldNodes[e.key] = e.node
		}
	}
	nextEntries := make([]eachEntry, 0, length)
	clear(es.indexByKey)
	seenKeys := make(map[string]int, length)
	for i := range length {
		k := target.eachKeyAt(readRC, i)
		dupCount := seenKeys[k]
		seenKeys[k] = dupCount + 1
		effectiveKey := k
		if dupCount > 0 {
			st.tree.nodeErrors = append(st.tree.nodeErrors, fmt.Errorf("%w: %q", errDuplicateEachKey, k))
			effectiveKey = fmt.Sprintf("%s#dup%d", k, dupCount)
		}
		rowEl := target.eachBuildAt(rc.cx, i)
		var cands []*RenderNode
		if dupCount == 0 {
			if prev, ok := oldNodes[k]; ok {
				cands = []*RenderNode{prev}
			}
		}
		rowRC := rc
		rowRC.slotIndex = int32(i)
		rowRC.childIndex = len(out)
		rowRC.flowPath = mixFlowKey(rc.flowPath, effectiveKey)
		rowMeta := meta
		rowMeta.key = effectiveKey
		rowMeta.hasKey = true
		rowMeta.inEachRow = true
		rowMeta.eachRowKey = effectiveKey
		node := st.reconcileSingleRoot(rowEl, rowRC, cands, rowMeta)
		if node != nil {
			es.indexByKey[effectiveKey] = len(nextEntries)
			nextEntries = append(nextEntries, eachEntry{key: effectiveKey, node: node})
			out = append(out, node)
		}
	}
	es.entries = nextEntries
	return out
}

func (st *phase1State) markMigratedScopeDirty(n *RenderNode) {
	st.tree.markSubtreeDirtyInh(n, inhTheme|inhEnv)
	st.markEnvSubscribersRecursive(n)
}

func (st *phase1State) markEnvSubscribersRecursive(n *RenderNode) {
	if n == nil || n.flags&flagDead != 0 {
		return
	}
	if n.cold != nil && n.cold.buildSub != nil {
		n.cold.buildSub.state = computedDirty
		st.tree.markDirty(n, dirtyReconcile)
	}
	for _, ch := range n.children {
		st.markEnvSubscribersRecursive(ch)
	}
}

func sameNodeSlice(a, b []*RenderNode) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
